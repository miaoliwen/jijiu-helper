package jijiu

import (
	"crypto/aes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeAccount struct {
	password string
	name     string
	school   string
	quota    bool
	badPaper bool
	expire   bool
}

type fakeQuestion struct {
	ID         int    `json:"Id"`
	TypeID     int    `json:"TypeId"`
	Question   string `json:"Question"`
	Answer     string `json:"Answer"`
	TrueAnswer string `json:"TrueAnswer"`
	UserAnswer string `json:"UserAnswer"`
}

type fakeSubmission struct {
	Username string
	PaperID  string
	Answers  map[string]string
	Indexes  map[string]int
}

type fakePlatform struct {
	t        *testing.T
	mu       sync.Mutex
	accounts map[string]*fakeAccount
	sessions map[string]string
	seq      int
	cached   map[string]map[string]string
	submits  []fakeSubmission

	requests   []string
	inFlight   int
	maxFlight  int
	requestGap time.Duration
	srv        *httptest.Server
}

func newFakePlatform(t *testing.T, accounts map[string]*fakeAccount) *fakePlatform {
	t.Helper()
	p := &fakePlatform{
		t:        t,
		accounts: accounts,
		sessions: map[string]string{},
		cached:   map[string]map[string]string{},
	}
	p.srv = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *fakePlatform) url() string { return p.srv.URL }

func (p *fakePlatform) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.inFlight++
	if p.inFlight > p.maxFlight {
		p.maxFlight = p.inFlight
	}
	p.requests = append(p.requests, r.Method+" "+r.URL.Path)
	gap := p.requestGap
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.inFlight--
		p.mu.Unlock()
	}()
	if gap > 0 {
		time.Sleep(gap)
	}

	switch r.URL.Path {
	case "/MobileHome/testOnline":
		p.mu.Lock()
		p.seq++
		token := fmt.Sprintf("s%d", p.seq)
		p.sessions[token] = ""
		p.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "JSESSIONID", Value: token, Path: "/"})
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html>login</html>")

	case "/ApiTheory/UserCheckLogin":
		if r.Method != http.MethodPost {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		user := decryptPassword(p.t, r.PostForm.Get("UserName"))
		pass := decryptPassword(p.t, r.PostForm.Get("UserPwd"))
		p.mu.Lock()
		acct := p.accounts[user]
		token := p.sessionToken(r)
		if acct == nil || acct.password != pass {
			p.mu.Unlock()
			writeJSON(w, map[string]any{"status": 200, "code": 400, "msg": "账号或密码错误", "data": nil})
			return
		}
		if token == "" {
			p.mu.Unlock()
			writeJSON(w, map[string]any{"status": 200, "code": 407, "msg": "会话不存在", "data": nil})
			return
		}
		p.sessions[token] = user
		p.mu.Unlock()
		writeJSON(w, map[string]any{
			"status": 200, "code": 200, "msg": "",
			"data": map[string]any{"RealName": acct.name, "SchoolName": acct.school},
		})

	case "/ApiTheory/VerifyDailyAnswerNumber":
		_, acct, ok := p.sessionAccount(r)
		if !ok {
			writeJSON(w, map[string]any{"status": 200, "code": 407, "msg": "未登录", "data": nil})
			return
		}
		if acct.expire {
			writeJSON(w, map[string]any{"status": 200, "code": 407, "msg": "登录过期", "data": nil})
			return
		}
		val := "yes"
		if !acct.quota {
			val = "no"
		}
		writeJSON(w, map[string]any{"status": 200, "code": 200, "msg": "", "data": val})

	case "/ApiTheory/getTheoryPractice":
		_, acct, ok := p.sessionAccount(r)
		if !ok {
			writeJSON(w, map[string]any{"status": 200, "code": 407, "msg": "未登录"})
			return
		}
		qs := fakeQuestions()
		if acct.badPaper {
			qs[1].TrueAnswer = "Z"
		}
		writeJSON(w, map[string]any{
			"status": 200, "code": 200, "msg": "", "data": qs, "otherdata": 212892, "othermsg": "",
		})

	case "/ApiTheory/CacheTheoryPractice":
		user, _, ok := p.sessionAccount(r)
		if !ok {
			writeJSON(w, map[string]any{"code": 407, "msg": "未登录"})
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		pid := r.PostForm.Get("TheoryTestId")
		if pid != "212892" {
			writeJSON(w, map[string]any{"code": 500, "msg": "试卷 Id 不匹配"})
			return
		}
		qid := r.PostForm.Get("QuestionsId")
		p.mu.Lock()
		if p.cached[user] == nil {
			p.cached[user] = map[string]string{}
		}
		p.cached[user][qid] = r.PostForm.Get("Answer")
		p.mu.Unlock()
		writeJSON(w, map[string]any{"code": 200, "msg": "ok"})

	case "/ApiTheory/TheoryPracticeSubmit":
		user, _, ok := p.sessionAccount(r)
		if !ok {
			writeJSON(w, map[string]any{"code": 407, "msg": "未登录"})
			return
		}
		var body struct {
			ID          json.RawMessage `json:"Id"`
			SubmitPaper []struct {
				ID     json.RawMessage `json:"Id"`
				Index  int             `json:"index"`
				Answer string          `json:"Answer"`
			} `json:"submitPaper"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(string(body.ID)) != "212892" {
			writeJSON(w, map[string]any{"code": 500, "msg": "试卷 Id 不匹配"})
			return
		}
		sub := fakeSubmission{
			Username: user,
			PaperID:  "212892",
			Answers:  map[string]string{},
			Indexes:  map[string]int{},
		}
		for _, it := range body.SubmitPaper {
			qid := strings.Trim(string(it.ID), "\"")
			sub.Answers[qid] = it.Answer
			sub.Indexes[qid] = it.Index
		}
		correct, wrong := 0, 0
		for _, q := range fakeQuestions() {
			if sub.Answers[strconv.Itoa(q.ID)] == q.TrueAnswer {
				correct++
			} else {
				wrong++
			}
		}
		p.mu.Lock()
		p.submits = append(p.submits, sub)
		p.mu.Unlock()
		writeJSON(w, map[string]any{
			"status": 200, "code": 1, "msg": "保存成功",
			"data": map[string]any{"Theory_TestId": 212892, "Score": 100, "TrueCount": correct, "ErrorCount": wrong},
		})

	default:
		http.NotFound(w, r)
	}
}

func (p *fakePlatform) sessionToken(r *http.Request) string {
	c, err := r.Cookie("JSESSIONID")
	if err != nil {
		return ""
	}
	return c.Value
}

func (p *fakePlatform) sessionAccount(r *http.Request) (string, *fakeAccount, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	user := p.sessions[p.sessionToken(r)]
	if user == "" {
		return "", nil, false
	}
	return user, p.accounts[user], true
}

func (p *fakePlatform) requestCount(methodPath string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, r := range p.requests {
		if r == methodPath {
			n++
		}
	}
	return n
}

func (p *fakePlatform) clearRequests() {
	p.mu.Lock()
	p.requests = nil
	p.mu.Unlock()
}

func fakeQuestions() []fakeQuestion {
	return []fakeQuestion{
		{ID: 1014, TypeID: 1, Question: "呼吸的基本中枢是延髓", Answer: "正确&错误", TrueAnswer: "A"},
		{ID: 1015, TypeID: 1, Question: "成人心肺复苏按压深度", Answer: "3-4cm&5-6cm&7-8cm&无关", TrueAnswer: "B"},
		{ID: 1016, TypeID: 2, Question: "以下属于急救措施的是", Answer: "A&B&C&D", TrueAnswer: "AB"},
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func decryptPassword(t *testing.T, enc string) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		t.Fatalf("decode password %q: %v", enc, err)
	}
	block, err := aes.NewCipher([]byte("B5B40C6EF9B9187D"))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 || len(raw)%block.BlockSize() != 0 {
		t.Fatalf("bad ciphertext length %d", len(raw))
	}
	out := make([]byte, len(raw))
	for i := 0; i < len(raw); i += block.BlockSize() {
		block.Decrypt(out[i:i+block.BlockSize()], raw[i:i+block.BlockSize()])
	}
	pad := int(out[len(out)-1])
	if pad <= 0 || pad > block.BlockSize() || pad > len(out) {
		t.Fatalf("bad pkcs7 pad %d", pad)
	}
	return string(out[:len(out)-pad])
}
