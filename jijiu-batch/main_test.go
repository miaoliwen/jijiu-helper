package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijiu-batch/internal/jijiu"
)

func waitIdle(t *testing.T, tt *ui.Tester, a *app) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if !a.running.Peek() {
			for i := 0; i < 5; i++ {
				tt.Frame()
				time.Sleep(time.Millisecond)
			}
			if a.total == 0 || a.done.Peek() == a.total {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("batch did not finish: running=%v done=%d total=%d", a.running.Peek(), a.done.Peek(), a.total)
}

func successResult(acct jijiu.Account) jijiu.AccountResult {
	return jijiu.AccountResult{
		Account: acct, Stage: jijiu.StageDone, RealName: "张三", SchoolName: "测试学校",
		PaperID: "212892", Total: 3, Score: "100", Correct: 3, Wrong: 0,
		Message: "交卷成功：得分 100，对 3 题，错 0 题（Theory_TestId=212892）",
	}
}

func emitSuccess(cb func(int, jijiu.Update), i int) {
	cb(i, jijiu.Update{Stage: jijiu.StageLogin, Message: "登录中"})
	cb(i, jijiu.Update{Stage: jijiu.StageQuota, RealName: "张三", SchoolName: "测试学校", Message: "检查今日答题次数"})
	cb(i, jijiu.Update{Stage: jijiu.StagePaper, RealName: "张三", SchoolName: "测试学校", Message: "获取试卷"})
	cb(i, jijiu.Update{Stage: jijiu.StageValidate, RealName: "张三", SchoolName: "测试学校", PaperID: "212892", Total: 3, Message: "获取试卷 212892：3 题"})
	cb(i, jijiu.Update{Stage: jijiu.StageValidate, RealName: "张三", SchoolName: "测试学校", PaperID: "212892", Total: 3, Message: "答案键校验通过（3 题）"})
	for n := 1; n <= 3; n++ {
		cb(i, jijiu.Update{Stage: jijiu.StageCache, PaperID: "212892", Current: n, Total: 3, Message: fmt.Sprintf("暂存 %d/3", n)})
	}
	cb(i, jijiu.Update{Stage: jijiu.StageSubmit, PaperID: "212892", Total: 3, Message: "暂存完成，提交试卷"})
	cb(i, jijiu.Update{
		Stage: jijiu.StageDone, PaperID: "212892", Total: 3, Score: "100", Correct: 3, Wrong: 0,
		Message: "交卷成功：得分 100，对 3 题，错 0 题（Theory_TestId=212892）",
	})
}

func TestViewCancelConfirmation(t *testing.T) {
	a := newApp()
	a.accountsText.Set("u1,p1\nu2,p2")
	tt := ui.NewTester(a.view, 1180, 840)
	if !tt.HasText("已解析 2 个有效账号") {
		t.Fatalf("parsed count not shown: %v", tt.Texts())
	}
	if err := tt.Click("开始批量"); err != nil {
		t.Fatal(err)
	}
	if !a.confirmOpen.Peek() {
		t.Fatalf("confirmation did not open")
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	if a.confirmOpen.Peek() || a.running.Peek() {
		t.Fatalf("cancel left state open=%v running=%v", a.confirmOpen.Peek(), a.running.Peek())
	}
	if len(a.tasks.Peek()) != 0 {
		t.Fatalf("cancel created tasks: %v", a.tasks.Peek())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once outside a binding: %v", u)
	}
}

func TestViewBatchFlowAndExport(t *testing.T) {
	records := t.TempDir()
	t.Setenv("JIJIU_RECORDS_DIR", records)

	a := newApp()
	a.accountsText.Set("u1,p1\nu2,p2\nu2,dup\nbadline")
	optsCh := make(chan jijiu.Options, 1)
	a.runner = func(ctx context.Context, accounts []jijiu.Account, opts jijiu.Options, cb func(int, jijiu.Update)) []jijiu.AccountResult {
		optsCh <- opts
		results := make([]jijiu.AccountResult, len(accounts))
		for i, acct := range accounts {
			if i == 0 {
				emitSuccess(cb, i)
				results[i] = successResult(acct)
			} else {
				cb(i, jijiu.Update{Stage: jijiu.StageQuota, RealName: "李四", SchoolName: "测试学校", Message: "检查今日答题次数"})
				cb(i, jijiu.Update{Stage: jijiu.StageFailed, Message: "账号或密码错误"})
				results[i] = jijiu.AccountResult{Account: acct, Stage: jijiu.StageFailed, RealName: "李四", SchoolName: "测试学校", Message: "账号或密码错误"}
			}
		}
		return results
	}

	tt := ui.NewTester(a.view, 1180, 840)
	if err := tt.Click("开始批量"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("即将对 2 个账号执行") {
		t.Errorf("confirmation message missing: %v", tt.Texts())
	}
	if err := tt.Click("确认开始"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)

	opts := <-optsCh
	if !opts.Submit || opts.Concurrency != 2 || opts.Delay != 250*time.Millisecond || opts.RecordsDir != records {
		t.Errorf("options = %+v", opts)
	}
	if opts.BaseURL != jijiu.DefaultBaseURL {
		t.Errorf("base URL = %q", opts.BaseURL)
	}

	tasks := a.tasks.Peek()
	if len(tasks) != 2 {
		t.Fatalf("tasks = %d, want 2", len(tasks))
	}
	if tasks[0].Status.Peek() != "完成" || tasks[0].Score.Peek() != "100" || tasks[0].Who.Peek() != "张三 · 测试学校" || tasks[0].PaperID.Peek() != "212892" || tasks[0].Progress.Peek() != "3/3" {
		t.Errorf("task 0 = status %q score %q who %q paper %q progress %q", tasks[0].Status.Peek(), tasks[0].Score.Peek(), tasks[0].Who.Peek(), tasks[0].PaperID.Peek(), tasks[0].Progress.Peek())
	}
	if tasks[1].Status.Peek() != "失败" || tasks[1].Note.Peek() != "账号或密码错误" {
		t.Errorf("task 1 = status %q note %q", tasks[1].Status.Peek(), tasks[1].Note.Peek())
	}
	if a.done.Peek() != 2 || a.okCount.Peek() != 1 || a.failCount.Peek() != 1 || a.skipCount.Peek() != 0 {
		t.Errorf("counters done=%d ok=%d fail=%d skip=%d", a.done.Peek(), a.okCount.Peek(), a.failCount.Peek(), a.skipCount.Peek())
	}
	if a.progress.Peek() != 1 || !a.exportable.Peek() || a.running.Peek() {
		t.Errorf("progress=%v exportable=%v running=%v", a.progress.Peek(), a.exportable.Peek(), a.running.Peek())
	}
	if !tt.HasText("完成") || !tt.HasText("失败") || !tt.HasText("交卷成功：得分 100") {
		t.Errorf("table texts missing: %v", tt.Texts())
	}
	logs := a.logs.Peek()
	var joined strings.Builder
	for _, l := range logs {
		joined.WriteString(l.Text)
		joined.WriteString("\n")
	}
	for _, want := range []string{"开始批量任务", "登录成功：张三 · 测试学校", "暂存 1/3", "交卷成功：得分 100", "失败：账号或密码错误", "批量任务结束"} {
		if !strings.Contains(joined.String(), want) {
			t.Errorf("log missing %q:\n%s", want, joined.String())
		}
	}

	if err := tt.Click("导出结果"); err != nil {
		t.Fatal(err)
	}
	matches, err := filepath.Glob(filepath.Join(records, "batch_*.csv"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("exported CSV files = %v (err=%v)", matches, err)
	}
	raw, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "13800000000") && !strings.Contains(string(raw), "u1") {
		t.Errorf("CSV missing account: %s", raw)
	}
	if strings.Contains(string(raw), ",p1") || strings.Contains(string(raw), ",p2") {
		t.Errorf("CSV leaked password: %s", raw)
	}
	if jm, _ := filepath.Glob(filepath.Join(records, "batch_*.json")); len(jm) != 1 {
		t.Errorf("exported JSON files = %v", jm)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("signals read once outside a binding: %v", u)
	}
	if e := tt.StaticEffects(); len(e) > 0 {
		t.Errorf("static effects: %v", e)
	}
}

func TestViewDryRunOptions(t *testing.T) {
	records := t.TempDir()
	t.Setenv("JIJIU_RECORDS_DIR", records)

	a := newApp()
	a.accountsText.Set("u1,p1")
	a.dryRun.Set(true)
	a.concurrency.Set(4)
	a.delaySeconds.Set(0.5)
	a.baseURL.Set("http://127.0.0.1:9999/")
	optsCh := make(chan jijiu.Options, 1)

	a.runner = func(ctx context.Context, accounts []jijiu.Account, opts jijiu.Options, cb func(int, jijiu.Update)) []jijiu.AccountResult {
		optsCh <- opts
		results := make([]jijiu.AccountResult, len(accounts))
		for i, acct := range accounts {
			cb(i, jijiu.Update{Stage: jijiu.StageValidated, PaperID: "212892", Total: 3, Message: "仅取卷校验完成（未交卷）"})
			results[i] = jijiu.AccountResult{Account: acct, Stage: jijiu.StageValidated, PaperID: "212892", Total: 3, Message: "仅取卷校验完成（未交卷）"}
		}
		return results
	}

	tt := ui.NewTester(a.view, 1180, 840)
	if err := tt.Click("开始批量"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("仅取卷并校验答案键") {
		t.Errorf("confirmation missing dry-run wording: %v", tt.Texts())
	}
	if err := tt.Click("确认开始"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	opts := <-optsCh
	if opts.Submit || opts.Concurrency != 4 || opts.Delay != 500*time.Millisecond || opts.BaseURL != "http://127.0.0.1:9999" {
		t.Errorf("options = %+v", opts)
	}
	tasks := a.tasks.Peek()
	if len(tasks) != 1 || tasks[0].Status.Peek() != "已校验" || tasks[0].Score.Peek() != "—" {
		t.Errorf("task = %+v", tasks[0])
	}
	if a.okCount.Peek() != 1 || a.done.Peek() != 1 {
		t.Errorf("counters ok=%d done=%d", a.okCount.Peek(), a.done.Peek())
	}
	if !tt.HasText("已校验") {
		t.Errorf("validated status missing: %v", tt.Texts())
	}
}

func TestViewRetryFailed(t *testing.T) {
	t.Setenv("JIJIU_RECORDS_DIR", t.TempDir())
	a := newApp()
	a.accountsText.Set("u1,p1\nu2,p2")
	var calls int
	a.runner = func(ctx context.Context, accounts []jijiu.Account, opts jijiu.Options, cb func(int, jijiu.Update)) []jijiu.AccountResult {
		calls++
		results := make([]jijiu.AccountResult, len(accounts))
		for i, acct := range accounts {
			if calls == 1 && i == 1 {
				cb(i, jijiu.Update{Stage: jijiu.StageFailed, Message: "临时网络错误"})
				results[i] = jijiu.AccountResult{Account: acct, Stage: jijiu.StageFailed, Message: "临时网络错误"}
				continue
			}
			emitSuccess(cb, i)
			results[i] = successResult(acct)
		}
		return results
	}
	tt := ui.NewTester(a.view, 1180, 840)
	if err := tt.Click("开始批量"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("确认开始"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	if a.failCount.Peek() != 1 || len(a.tasks.Peek()) != 2 {
		t.Fatalf("first run: fail=%d tasks=%d", a.failCount.Peek(), len(a.tasks.Peek()))
	}
	if err := tt.Click("重试失败"); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, tt, a)
	// Retry runs only the failed account, without another confirmation.
	tt.Frame()
	if calls != 2 {
		t.Errorf("runner calls = %d, want 2", calls)
	}
	tasks := a.tasks.Peek()
	if len(tasks) != 1 || tasks[0].Account.Username != "u2" || tasks[0].Status.Peek() != "完成" {
		t.Errorf("retry tasks = %+v", tasks)
	}
	if a.okCount.Peek() != 1 || a.failCount.Peek() != 0 || a.done.Peek() != 1 {
		t.Errorf("retry counters ok=%d fail=%d done=%d", a.okCount.Peek(), a.failCount.Peek(), a.done.Peek())
	}
	if !tt.HasText("完成") {
		t.Errorf("retry did not complete: %v", tt.Texts())
	}
}

func TestViewEmptyInput(t *testing.T) {
	a := newApp()
	a.accountsText.Set("# no accounts here\nbad")
	tt := ui.NewTester(a.view, 1180, 840)
	if err := tt.Click("开始批量"); err != nil {
		t.Fatal(err)
	}
	if a.confirmOpen.Peek() {
		t.Errorf("confirmation opened with no usable accounts")
	}
	if a.status.Peek() != "没有可用账号" {
		t.Errorf("status = %q", a.status.Peek())
	}
}
