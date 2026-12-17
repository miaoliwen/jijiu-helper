package jijiu

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEncryptPasswordVectors(t *testing.T) {
	cases := map[string]string{
		"13800000000": "iwkjXQCqhxHmvvEOpgRKqw==",
		"Test1234!":   "JQTgOYXGbISFBTCh9S+Ckg==",
		"admin":       "q7P/ssPxHkDd2s2XERbMpQ==",
		"abc":         "9BUQTbUAH4XVf5zBZdNrGg==",
	}
	for plain, want := range cases {
		if got := EncryptPassword(plain); got != want {
			t.Errorf("EncryptPassword(%q) = %q, want %q", plain, got, want)
		}
	}
}

func TestParseAccounts(t *testing.T) {
	input := "\uFEFF# comment\r\n" +
		"13800000000,pass1\r\n" +
		"13800000000,duplicate\n" +
		"13800000001\tpass2\n" +
		"13800000002----pass3\n" +
		"13800000003 pass with space\n" +
		"13800000004，中文逗号密码\n" +
		"// another comment\n" +
		"\n" +
		"onlyuser\n" +
		",nouser\n" +
		"user5,\n"
	got, issues := ParseAccounts(input)
	want := []Account{
		{"13800000000", "pass1"},
		{"13800000001", "pass2"},
		{"13800000002", "pass3"},
		{"13800000003", "pass with space"},
		{"13800000004", "中文逗号密码"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("accounts = %#v, want %#v", got, want)
	}
	if len(issues) != 4 {
		t.Fatalf("issues = %d (%v), want 4", len(issues), issues)
	}
	for _, wantSub := range []string{"账号重复", "无法识别分隔符", "账号为空", "密码为空"} {
		found := false
		for _, is := range issues {
			if strings.Contains(is.Reason, wantSub) {
				found = true
			}
		}
		if !found {
			t.Errorf("missing issue containing %q in %v", wantSub, issues)
		}
	}
}

func TestParseAccountsEmpty(t *testing.T) {
	accounts, issues := ParseAccounts("  \n# nothing\n")
	if len(accounts) != 0 || len(issues) != 0 {
		t.Fatalf("accounts=%v issues=%v, want empty", accounts, issues)
	}
}

func TestValidatePaper(t *testing.T) {
	paper := Paper{ID: "212892", Questions: []Question{
		{ID: FlexID{Value: "1014"}, TypeID: 1, Question: "q1", Answer: "正确&错误", TrueAnswer: " a "},
		{ID: FlexID{Value: "1015"}, TypeID: 1, Question: "q2", Answer: "A&B&C&D", TrueAnswer: "C"},
		{ID: FlexID{Value: "1016"}, TypeID: 2, Question: "q3", Answer: "A&B&C&D", TrueAnswer: "ab"},
	}}
	plan, problems := ValidatePaper(paper)
	if len(problems) != 0 {
		t.Fatalf("unexpected problems: %v", problems)
	}
	if len(plan) != 3 {
		t.Fatalf("plan len = %d", len(plan))
	}
	if plan[0].Answer != "A" || plan[2].Answer != "AB" || plan[0].OptionCount != 2 || plan[2].Index != 3 || plan[2].TypeID != 2 {
		t.Errorf("unexpected plan: %+v", plan)
	}
	if _, err := json.Marshal(plan[0]); err != nil {
		t.Errorf("marshal plan item: %v", err)
	} else if b, _ := json.Marshal(plan[0]); !strings.Contains(string(b), `"Id":1014`) {
		t.Errorf("numeric Id should stay numeric: %s", b)
	}
}

func TestValidatePaperProblems(t *testing.T) {
	tests := []struct {
		name string
		p    Paper
		want string
	}{
		{"empty answer", Paper{ID: "1", Questions: []Question{{ID: FlexID{Value: "1"}, TypeID: 1, Answer: "A&B", TrueAnswer: " "}}}, "为空"},
		{"illegal char", Paper{ID: "1", Questions: []Question{{ID: FlexID{Value: "1"}, TypeID: 1, Answer: "A&B", TrueAnswer: "A1"}}}, "非法字符"},
		{"out of range", Paper{ID: "1", Questions: []Question{{ID: FlexID{Value: "1"}, TypeID: 1, Answer: "A&B", TrueAnswer: "C"}}}, "越界"},
		{"duplicate", Paper{ID: "1", Questions: []Question{{ID: FlexID{Value: "1"}, TypeID: 2, Answer: "A&B&C", TrueAnswer: "AA"}}}, "重复字母"},
		{"no questions", Paper{ID: "1"}, "没有题目"},
		{"no id", Paper{Questions: []Question{{ID: FlexID{Value: "1"}, TypeID: 1, Answer: "A&B", TrueAnswer: "A"}}}, "试卷 Id 为空"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, problems := ValidatePaper(tc.p)
			if len(problems) == 0 {
				t.Fatalf("want a problem containing %q, got none", tc.want)
			}
			if !strings.Contains(strings.Join(problems, "；"), tc.want) {
				t.Errorf("problems = %v, want containing %q", problems, tc.want)
			}
		})
	}
}

func TestFlexID(t *testing.T) {
	for _, raw := range []string{`1014`, `"1014"`, `""`, `null`} {
		var id FlexID
		if err := json.Unmarshal([]byte(raw), &id); err != nil {
			t.Fatalf("unmarshal %s: %v", raw, err)
		}
		out, err := json.Marshal(id)
		if err != nil {
			t.Fatalf("marshal %s: %v", raw, err)
		}
		switch raw {
		case `1014`:
			if string(out) != "1014" {
				t.Errorf("numeric FlexID mutated to %s", out)
			}
		case `"1014"`:
			if string(out) != `"1014"` {
				t.Errorf("string FlexID mutated to %s", out)
			}
		case `""`, `null`:
			if string(out) != "null" {
				t.Errorf("empty FlexID marshalled to %s", out)
			}
		}
	}
}

func TestClientFullFlow(t *testing.T) {
	p := newFakePlatform(t, map[string]*fakeAccount{
		"13800000000": {password: "secret", name: "张三", school: "测试学校", quota: true},
	})
	c := NewClient(p.url(), 5*time.Second)
	ctx := context.Background()
	if err := c.WarmUp(ctx); err != nil {
		t.Fatal(err)
	}
	info, err := c.Login(ctx, "13800000000", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if info.RealName != "张三" || info.SchoolName != "测试学校" {
		t.Errorf("login info = %+v", info)
	}
	ok, err := c.DailyQuota(ctx)
	if err != nil || !ok {
		t.Fatalf("quota = %v, err=%v", ok, err)
	}
	paper, raw, err := c.FetchPaper(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if paper.ID != "212892" || len(paper.Questions) != 3 || len(raw) == 0 {
		t.Fatalf("paper = %+v", paper)
	}
	plan, problems := ValidatePaper(paper)
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	for _, item := range plan {
		if err := c.CacheAnswer(ctx, paper.ID, item.ID, item.Answer); err != nil {
			t.Fatalf("cache %d: %v", item.Index, err)
		}
	}
	res, rawResult, err := c.Submit(ctx, paper.ID, plan)
	if err != nil {
		t.Fatal(err)
	}
	if res.Score != "100" || res.TrueCount != 3 || res.ErrorCount != 0 || res.TheoryTestID != "212892" {
		t.Errorf("submit result = %+v, raw=%s", res, rawResult)
	}
	p.mu.Lock()
	cached := p.cached["13800000000"]
	submits := slices.Clone(p.submits)
	p.mu.Unlock()
	if cached["1014"] != "A" || cached["1015"] != "B" || cached["1016"] != "AB" {
		t.Errorf("cached answers = %v", cached)
	}
	if len(submits) != 1 || submits[0].Answers["1016"] != "AB" || submits[0].Indexes["1016"] != 3 {
		t.Errorf("submission = %+v", submits)
	}
}

func TestRunAccountSuccessWithRecords(t *testing.T) {
	p := newFakePlatform(t, map[string]*fakeAccount{
		"u1": {password: "p1", name: "李四", school: "一职校", quota: true},
	})
	dir := t.TempDir()
	var stages []Stage
	res := RunAccount(context.Background(), Account{"u1", "p1"}, Options{
		BaseURL: p.url(), Delay: 0, Submit: true, RecordsDir: dir,
	}, func(u Update) { stages = append(stages, u.Stage) })

	if res.Stage != StageDone {
		t.Fatalf("stage = %s, msg = %s", res.Stage, res.Message)
	}
	if res.Score != "100" || res.Correct != 3 || res.Wrong != 0 || res.Total != 3 || res.PaperID != "212892" {
		t.Errorf("result = %+v", res)
	}
	if res.RealName != "李四" || res.SchoolName != "一职校" {
		t.Errorf("identity = %q / %q", res.RealName, res.SchoolName)
	}
	if p.requestCount("POST /ApiTheory/CacheTheoryPractice") != 3 {
		t.Errorf("cache requests = %d, want 3", p.requestCount("POST /ApiTheory/CacheTheoryPractice"))
	}
	if p.requestCount("POST /ApiTheory/TheoryPracticeSubmit") != 1 {
		t.Errorf("submit requests = %d, want 1", p.requestCount("POST /ApiTheory/TheoryPracticeSubmit"))
	}
	for _, want := range []Stage{StageLogin, StageQuota, StagePaper, StageValidate, StageCache, StageSubmit, StageDone} {
		if !slices.Contains(stages, want) {
			t.Errorf("missing stage %s in %v", want, stages)
		}
	}
	if res.PaperPath == "" || res.ResultPath == "" {
		t.Fatalf("record paths missing: %+v", res)
	}
	for _, path := range []string{res.PaperPath, res.ResultPath} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("record %s: %v", path, err)
		}
	}
	if !strings.HasPrefix(filepath.Base(res.PaperPath), "paper_u1_") || !strings.HasPrefix(filepath.Base(res.ResultPath), "result_u1_") {
		t.Errorf("record names: %s, %s", res.PaperPath, res.ResultPath)
	}
	raw, err := os.ReadFile(res.PaperPath)
	if err != nil || !strings.Contains(string(raw), `"TrueAnswer"`) {
		t.Errorf("paper record content invalid: %v", err)
	}
}

func TestRunAccountDryRun(t *testing.T) {
	p := newFakePlatform(t, map[string]*fakeAccount{
		"u1": {password: "p1", name: "李四", school: "一职校", quota: true},
	})
	var stages []Stage
	res := RunAccount(context.Background(), Account{"u1", "p1"}, Options{
		BaseURL: p.url(), Delay: 0, Submit: false, RecordsDir: t.TempDir(),
	}, func(u Update) { stages = append(stages, u.Stage) })

	if res.Stage != StageValidated {
		t.Fatalf("stage = %s, msg = %s", res.Stage, res.Message)
	}
	if !strings.Contains(res.Message, "未交卷") {
		t.Errorf("message = %q", res.Message)
	}
	if p.requestCount("POST /ApiTheory/CacheTheoryPractice") != 0 || p.requestCount("POST /ApiTheory/TheoryPracticeSubmit") != 0 {
		t.Errorf("dry run sent cache/submit requests: %v", p.requests)
	}
	if !slices.Contains(stages, StageValidated) {
		t.Errorf("missing StageValidated in %v", stages)
	}
	if res.ResultPath != "" || res.PaperPath == "" {
		t.Errorf("paths = %q / %q", res.PaperPath, res.ResultPath)
	}
}

func TestRunAccountFailures(t *testing.T) {
	p := newFakePlatform(t, map[string]*fakeAccount{
		"wrongpass": {password: "right", name: "A", quota: true},
		"noquota":   {password: "p", name: "B", quota: false},
		"badpaper":  {password: "p", name: "C", quota: true, badPaper: true},
		"expired":   {password: "p", name: "D", quota: true, expire: true},
	})
	cases := []struct {
		name     string
		acct     Account
		stage    Stage
		contains string
		noSubmit bool
	}{
		{"wrong password", Account{"wrongpass", "bad"}, StageFailed, "账号或密码错误", true},
		{"quota exhausted", Account{"noquota", "p"}, StageSkipped, "次数已用完", true},
		{"bad answer key", Account{"badpaper", "p"}, StageFailed, "答案键校验未通过", true},
		{"session expired", Account{"expired", "p"}, StageFailed, "登录已过期", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p.clearRequests()
			res := RunAccount(context.Background(), tc.acct, Options{BaseURL: p.url(), Submit: true}, nil)
			if res.Stage != tc.stage {
				t.Fatalf("stage = %s, want %s (msg=%s)", res.Stage, tc.stage, res.Message)
			}
			if !strings.Contains(res.Message, tc.contains) {
				t.Errorf("message = %q, want containing %q", res.Message, tc.contains)
			}
			if tc.noSubmit && p.requestCount("POST /ApiTheory/TheoryPracticeSubmit") != 0 {
				t.Errorf("unexpected submit request")
			}
		})
	}
}

func TestRunBatchConcurrencyAndOrder(t *testing.T) {
	accounts := map[string]*fakeAccount{}
	var batch []Account
	for i := 0; i < 8; i++ {
		user := "user" + string(rune('a'+i))
		accounts[user] = &fakeAccount{password: "pw", name: "名字" + user, school: "学校", quota: true}
		batch = append(batch, Account{user, "pw"})
	}
	p := newFakePlatform(t, accounts)
	p.requestGap = 15 * time.Millisecond

	var mu sync.Mutex
	updates := map[int][]Stage{}
	results := RunBatch(context.Background(), batch, Options{
		BaseURL: p.url(), Concurrency: 2, Delay: 0, Submit: true,
	}, func(idx int, u Update) {
		mu.Lock()
		updates[idx] = append(updates[idx], u.Stage)
		mu.Unlock()
	})
	if len(results) != len(batch) {
		t.Fatalf("results len = %d", len(results))
	}
	for i, r := range results {
		if r.Account != batch[i] {
			t.Errorf("result %d account = %v, want %v", i, r.Account, batch[i])
		}
		if r.Stage != StageDone || r.Score != "100" {
			t.Errorf("result %d = %s %q %s", i, r.Stage, r.Score, r.Message)
		}
		if len(updates[i]) == 0 {
			t.Errorf("no updates for idx %d", i)
		}
	}
	p.mu.Lock()
	maxFlight := p.maxFlight
	submits := len(p.submits)
	p.mu.Unlock()
	if maxFlight > 2 {
		t.Errorf("max concurrent requests = %d, want <= 2", maxFlight)
	}
	if maxFlight < 2 {
		t.Errorf("max concurrent requests = %d, want 2 (accounts should run concurrently)", maxFlight)
	}
	if submits != len(batch) {
		t.Errorf("submits = %d, want %d", submits, len(batch))
	}
}

func TestRunBatchCancel(t *testing.T) {
	accounts := map[string]*fakeAccount{}
	var batch []Account
	for i := 0; i < 6; i++ {
		user := "user" + string(rune('a'+i))
		accounts[user] = &fakeAccount{password: "pw", name: user, quota: true}
		batch = append(batch, Account{user, "pw"})
	}
	p := newFakePlatform(t, accounts)
	p.requestGap = 30 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	var canceledUpdates int
	go func() {
		time.Sleep(60 * time.Millisecond)
		cancel()
	}()
	results := RunBatch(ctx, batch, Options{
		BaseURL: p.url(), Concurrency: 1, Delay: 0, Submit: true,
	}, func(idx int, u Update) {
		if u.Stage == StageCanceled {
			mu.Lock()
			canceledUpdates++
			mu.Unlock()
		}
	})
	if len(results) != len(batch) {
		t.Fatalf("results len = %d", len(results))
	}
	canceled := 0
	for _, r := range results {
		if r.Stage == StageCanceled {
			canceled++
		} else if r.Stage != StageDone {
			t.Errorf("unexpected stage %s: %s", r.Stage, r.Message)
		}
	}
	if canceled == 0 {
		t.Fatalf("no accounts canceled")
	}
	if canceled != canceledUpdates {
		t.Errorf("canceled results = %d, canceled updates = %d", canceled, canceledUpdates)
	}
	if canceled == len(batch) {
		// With 30ms requests and cancellation at 60ms, at least the first
		// account should have finished, but allow slow CI: only check that
		// some work was attempted.
		t.Logf("all accounts canceled (slow machine)")
	}
}

func TestRunBatchEmpty(t *testing.T) {
	results := RunBatch(context.Background(), nil, Options{}, nil)
	if len(results) != 0 {
		t.Fatalf("results = %v", results)
	}
}

func TestExportResults(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 17, 15, 30, 0, 0, time.Local)
	results := []AccountResult{
		{
			Account: Account{"13800000000", "SUPER-SECRET"}, Stage: StageDone,
			RealName: "张三", SchoolName: "测试学校", PaperID: "212892", Total: 45,
			Score: "100", Correct: 45, Wrong: 0, Message: "交卷成功",
			StartedAt: now.Add(-2 * time.Second), FinishedAt: now,
		},
		{
			Account: Account{"bad,user", "pw2"}, Stage: StageFailed,
			Message: "账号或密码错误",
		},
	}
	csvPath, jsonPath, err := ExportResults(dir, results, now)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(csvPath) != "batch_20261217_153000.csv" || filepath.Base(jsonPath) != "batch_20261217_153000.json" {
		t.Errorf("paths = %s, %s", csvPath, jsonPath)
	}
	raw, err := os.ReadFile(csvPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "\uFEFF") {
		t.Errorf("CSV missing BOM")
	}
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(raw), "\uFEFF"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0][0] != "序号" || rows[1][1] != "13800000000" || rows[1][4] != "完成" || rows[1][7] != "100" || rows[2][4] != "失败" {
		t.Errorf("unexpected csv rows: %v", rows)
	}
	if strings.Contains(string(raw), "SUPER-SECRET") || strings.Contains(string(raw), "pw2") {
		t.Errorf("CSV leaked password")
	}
	summaryRaw, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(summaryRaw), "SUPER-SECRET") || strings.Contains(string(summaryRaw), "pw2") {
		t.Errorf("JSON summary leaked password")
	}
	var summary []ResultSummary
	if err := json.Unmarshal(summaryRaw, &summary); err != nil {
		t.Fatal(err)
	}
	if len(summary) != 2 || summary[0].Username != "13800000000" || summary[0].Score != "100" || summary[0].Status != "完成" {
		t.Errorf("summary = %+v", summary)
	}
}

func TestSafeUsername(t *testing.T) {
	if got := SafeUsername("13800000000"); got != "13800000000" {
		t.Errorf("got %q", got)
	}
	if got := SafeUsername("a/b:c d"); got != "a_b_c_d" {
		t.Errorf("got %q", got)
	}
	if got := SafeUsername(""); got != "account" {
		t.Errorf("got %q", got)
	}
}
