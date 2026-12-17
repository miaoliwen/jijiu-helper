package jijiu

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"
)

const (
	// DefaultBaseURL is the platform the original helper talked to.
	DefaultBaseURL = "https://jijiu.jshvc.edu.cn"

	defaultUserAgent = "Mozilla/5.0 (iPhone; CPU iPhone OS 16_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/16.0 Mobile/15E148 Safari/604.1"
	maxResponseBytes = 32 << 20
)

// ErrSessionExpired is returned when the platform answers code 407.
var ErrSessionExpired = errors.New("登录已过期（407）")

// APIError is a non-success business code returned by the platform.
type APIError struct {
	Path string
	Code string
	Msg  string
}

func (e *APIError) Error() string {
	if e.Msg != "" {
		return fmt.Sprintf("%s 返回 code=%s：%s", e.Path, e.Code, e.Msg)
	}
	return fmt.Sprintf("%s 返回 code=%s", e.Path, e.Code)
}

// Client is one account's HTTP session with its own cookie jar.
type Client struct {
	baseURL string
	referer string
	http    *http.Client
}

// NewClient builds a client for baseURL. The platform serves a certificate
// the system store does not trust, so certificate verification is disabled
// as in the original helper.
func NewClient(baseURL string, timeout time.Duration) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // platform certificate is not in the system store
	jar, _ := cookiejar.New(nil)
	return &Client{
		baseURL: baseURL,
		referer: baseURL + "/MobileHome/theoryTest",
		http:    &http.Client{Transport: tr, Jar: jar, Timeout: timeout},
	}
}

type envelope struct {
	Status    json.RawMessage `json:"status"`
	Code      json.RawMessage `json:"code"`
	Msg       string          `json:"msg"`
	Data      json.RawMessage `json:"data"`
	OtherData json.RawMessage `json:"otherdata"`
}

func (e *envelope) code() string { return rawScalar(e.Code) }

func rawScalar(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	if s[0] == '"' {
		var v string
		if err := json.Unmarshal(raw, &v); err == nil {
			return v
		}
	}
	return s
}

func (c *Client) do(ctx context.Context, method, path string, body io.Reader, contentType string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Referer", c.referer)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return raw, resp.StatusCode, nil
}

func (c *Client) api(ctx context.Context, method, path string, form url.Values, jsonBody []byte) (*envelope, []byte, error) {
	var body io.Reader
	var contentType string
	switch {
	case form != nil:
		body = strings.NewReader(form.Encode())
		contentType = "application/x-www-form-urlencoded"
	case jsonBody != nil:
		body = bytes.NewReader(jsonBody)
		contentType = "application/json"
	}
	raw, status, err := c.do(ctx, method, path, body, contentType)
	if err != nil {
		return nil, nil, err
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, raw, fmt.Errorf("%s 返回非 JSON（HTTP %d）: %.120s", path, status, strings.TrimSpace(string(raw)))
	}
	if env.code() == "407" {
		return nil, raw, ErrSessionExpired
	}
	return &env, raw, nil
}

// WarmUp visits the login page so the session has its initial cookie,
// matching what a browser does before signing in.
func (c *Client) WarmUp(ctx context.Context) error {
	_, status, err := c.do(ctx, http.MethodGet, "/MobileHome/testOnline", nil, "")
	if err != nil {
		return err
	}
	if status >= 400 {
		return fmt.Errorf("/MobileHome/testOnline 返回 HTTP %d", status)
	}
	return nil
}

// LoginInfo is what the platform returns for a successful login.
type LoginInfo struct {
	RealName   string `json:"RealName"`
	SchoolName string `json:"SchoolName"`
}

// Login signs in with credentials encrypted the platform's way.
func (c *Client) Login(ctx context.Context, username, password string) (LoginInfo, error) {
	form := url.Values{}
	form.Set("UserName", EncryptPassword(username))
	form.Set("UserPwd", EncryptPassword(password))
	env, _, err := c.api(ctx, http.MethodPost, "/ApiTheory/UserCheckLogin", form, nil)
	if err != nil {
		return LoginInfo{}, err
	}
	if env.code() != "200" {
		return LoginInfo{}, &APIError{Path: "/ApiTheory/UserCheckLogin", Code: env.code(), Msg: env.Msg}
	}
	var info LoginInfo
	if data := strings.TrimSpace(string(env.Data)); data != "" && data != "null" {
		if err := json.Unmarshal(env.Data, &info); err != nil {
			return LoginInfo{}, fmt.Errorf("解析登录结果失败: %w", err)
		}
	}
	return info, nil
}

// DailyQuota reports whether today's attempt is still available.
func (c *Client) DailyQuota(ctx context.Context) (bool, error) {
	env, _, err := c.api(ctx, http.MethodGet, "/ApiTheory/VerifyDailyAnswerNumber", nil, nil)
	if err != nil {
		return false, err
	}
	return rawScalar(env.Data) == "yes", nil
}

// FetchPaper downloads the next theory practice paper. The raw response is
// returned for the records.
func (c *Client) FetchPaper(ctx context.Context) (Paper, []byte, error) {
	env, raw, err := c.api(ctx, http.MethodGet, "/ApiTheory/getTheoryPractice", nil, nil)
	if err != nil {
		return Paper{}, raw, err
	}
	if env.code() != "200" {
		return Paper{}, raw, &APIError{Path: "/ApiTheory/getTheoryPractice", Code: env.code(), Msg: env.Msg}
	}
	var questions []Question
	if data := strings.TrimSpace(string(env.Data)); data != "" && data != "null" {
		if err := json.Unmarshal(env.Data, &questions); err != nil {
			return Paper{}, raw, fmt.Errorf("解析试卷失败: %w", err)
		}
	}
	return Paper{ID: rawScalar(env.OtherData), Questions: questions}, raw, nil
}

// CacheAnswer stores one answer, as the page does before submitting.
func (c *Client) CacheAnswer(ctx context.Context, paperID string, questionID FlexID, answer string) error {
	form := url.Values{}
	form.Set("TheoryTestId", paperID)
	form.Set("QuestionsId", questionID.String())
	form.Set("Answer", answer)
	env, _, err := c.api(ctx, http.MethodPost, "/ApiTheory/CacheTheoryPractice", form, nil)
	if err != nil {
		return err
	}
	if env.code() != "200" {
		return &APIError{Path: "/ApiTheory/CacheTheoryPractice", Code: env.code(), Msg: env.Msg}
	}
	return nil
}

// SubmitResult is the graded receipt of a submitted paper.
type SubmitResult struct {
	TheoryTestID string
	Score        string
	TrueCount    int
	ErrorCount   int
}

// Submit sends the whole paper for grading.
func (c *Client) Submit(ctx context.Context, paperID string, plan []PlanItem) (SubmitResult, []byte, error) {
	type submitItem struct {
		ID     FlexID `json:"Id"`
		Index  int    `json:"index"`
		Answer string `json:"Answer"`
	}
	body := struct {
		ID          FlexID       `json:"Id"`
		SubmitPaper []submitItem `json:"submitPaper"`
	}{ID: FlexID{Value: paperID}}
	body.SubmitPaper = make([]submitItem, 0, len(plan))
	for _, p := range plan {
		body.SubmitPaper = append(body.SubmitPaper, submitItem{ID: p.ID, Index: p.Index, Answer: p.Answer})
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return SubmitResult{}, nil, err
	}
	env, raw, err := c.api(ctx, http.MethodPost, "/ApiTheory/TheoryPracticeSubmit", nil, payload)
	if err != nil {
		return SubmitResult{}, raw, err
	}
	if env.code() != "1" {
		return SubmitResult{}, raw, &APIError{Path: "/ApiTheory/TheoryPracticeSubmit", Code: env.code(), Msg: env.Msg}
	}
	res := SubmitResult{}
	if data := strings.TrimSpace(string(env.Data)); data != "" && data != "null" {
		dec := json.NewDecoder(strings.NewReader(data))
		dec.UseNumber()
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			return SubmitResult{}, raw, fmt.Errorf("解析交卷结果失败: %w", err)
		}
		res.TheoryTestID = valueString(m["Theory_TestId"])
		res.Score = valueString(m["Score"])
		res.TrueCount = valueInt(m["TrueCount"])
		res.ErrorCount = valueInt(m["ErrorCount"])
	}
	return res, raw, nil
}

func valueString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case json.Number:
		return string(x)
	case string:
		return x
	case float64:
		return fmt.Sprintf("%g", x)
	case bool:
		return fmt.Sprintf("%t", x)
	default:
		return fmt.Sprintf("%v", x)
	}
}

func valueInt(v any) int {
	switch x := v.(type) {
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case float64:
		return int(x)
	case string:
		var n int
		fmt.Sscanf(x, "%d", &n)
		return n
	default:
		return 0
	}
}
