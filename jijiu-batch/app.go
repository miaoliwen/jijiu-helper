package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"jijiu-batch/internal/jijiu"
)

// task is one row in the account table. Every changing cell is its own
// signal so one account's progress updates without rebuilding other rows.
type task struct {
	ID      int
	Account jijiu.Account

	Status   *ui.Signal[string]
	Tone     *ui.Signal[string] // muted | ok | warn | danger
	Who      *ui.Signal[string]
	PaperID  *ui.Signal[string]
	Progress *ui.Signal[string]
	Score    *ui.Signal[string]
	Note     *ui.Signal[string]

	lastStage jijiu.Stage
}

func newTask(id int, acct jijiu.Account) *task {
	return &task{
		ID: id, Account: acct,
		Status: ui.NewSignal("等待中"), Tone: ui.NewSignal("muted"),
		Who: ui.NewSignal("—"), PaperID: ui.NewSignal("—"),
		Progress: ui.NewSignal("—"), Score: ui.NewSignal("—"),
		Note:      ui.NewSignal(""),
		lastStage: jijiu.StageQueued,
	}
}

type logLine struct {
	ID   int
	Text string
}

type app struct {
	// Form inputs.
	accountsText *ui.Signal[string]
	baseURL      *ui.Signal[string]
	concurrency  *ui.Signal[float64]
	delaySeconds *ui.Signal[float64]
	dryRun       *ui.Signal[bool]

	// Run state.
	tasks       *ui.Signal[[]*task]
	logs        *ui.Signal[[]logLine]
	running     *ui.Signal[bool]
	status      *ui.Signal[string]
	progress    *ui.Signal[float64]
	done        *ui.Signal[int]
	okCount     *ui.Signal[int]
	failCount   *ui.Signal[int]
	skipCount   *ui.Signal[int]
	confirmOpen *ui.Signal[bool]
	exportable  *ui.Signal[bool]

	// Set by the view once it is mounted.
	post func(func())
	win  *mygo.Window

	// runner is jijiu.RunBatch; tests replace it.
	runner func(ctx context.Context, accounts []jijiu.Account, opts jijiu.Options, cb func(int, jijiu.Update)) []jijiu.AccountResult

	// Main-thread state (handlers and posted callbacks only).
	cancel       context.CancelFunc
	pending      []jijiu.Account
	pendingCount *ui.Signal[int]
	total        int
	logSeq       int
	results      []jijiu.AccountResult
}

func newApp() *app {
	return &app{
		accountsText: ui.NewSignal(""),
		baseURL:      ui.NewSignal(jijiu.DefaultBaseURL),
		concurrency:  ui.NewSignal(2.0),
		delaySeconds: ui.NewSignal(0.25),
		dryRun:       ui.NewSignal(false),

		tasks:        ui.NewSignalFunc([]*task(nil), nil),
		logs:         ui.NewSignalFunc([]logLine(nil), nil),
		running:      ui.NewSignal(false),
		status:       ui.NewSignal("就绪"),
		progress:     ui.NewSignal(0.0),
		done:         ui.NewSignal(0),
		okCount:      ui.NewSignal(0),
		failCount:    ui.NewSignal(0),
		skipCount:    ui.NewSignal(0),
		confirmOpen:  ui.NewSignal(false),
		exportable:   ui.NewSignal(false),
		pendingCount: ui.NewSignal(0),

		runner: jijiu.RunBatch,
	}
}

// defaultRecordsDir keeps records beside the packaged executable, matching
// the original helper's records folder. Under go run the executable lives in
// a temporary build directory, so it falls back to the working directory.
func defaultRecordsDir() string {
	if d := strings.TrimSpace(os.Getenv("JIJIU_RECORDS_DIR")); d != "" {
		return d
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		if !strings.Contains(dir, "go-build") && !strings.HasPrefix(dir, os.TempDir()) {
			return filepath.Join(dir, "records")
		}
	}
	if wd, err := os.Getwd(); err == nil {
		return filepath.Join(wd, "records")
	}
	return "records"
}

// log appends one line to the log panel. Call it on the main thread.
func (a *app) log(msg string) {
	line := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), msg)
	a.logSeq++
	lines := a.logs.Peek()
	next := make([]logLine, 0, len(lines)+1)
	next = append(next, lines...)
	next = append(next, logLine{ID: a.logSeq, Text: line})
	if len(next) > 1000 {
		next = next[len(next)-1000:]
	}
	a.logs.Set(next)
}

func (a *app) refreshStatus() {
	if total := a.total; total > 0 {
		prefix := "已结束"
		if a.running.Peek() {
			prefix = "运行中"
		}
		a.status.Set(fmt.Sprintf("%s %d/%d · 成功 %d · 失败 %d · 跳过 %d",
			prefix, a.done.Peek(), total, a.okCount.Peek(), a.failCount.Peek(), a.skipCount.Peek()))
		return
	}
	if a.running.Peek() {
		a.status.Set("运行中")
		return
	}
	a.status.Set("就绪")
}

func (a *app) setProgress() {
	if a.total <= 0 {
		a.progress.Set(0)
		return
	}
	a.progress.Set(float64(a.done.Peek()) / float64(a.total))
}

// requestStart parses the account list and asks for confirmation before
// touching the platform.
func (a *app) requestStart() {
	if a.running.Peek() {
		return
	}
	accounts, issues := jijiu.ParseAccounts(a.accountsText.Peek())
	for i, issue := range issues {
		if i >= 8 {
			a.log(fmt.Sprintf("…还有 %d 行账号格式问题未列出", len(issues)-i))
			break
		}
		a.log("账号格式：" + issue.String())
	}
	if len(accounts) == 0 {
		a.status.Set("没有可用账号")
		a.log("未解析到账号：请按“账号,密码”每行一个填写")
		ui.Current().Toast("请先填入账号（账号,密码）")
		return
	}
	a.pending = accounts
	a.pendingCount.Set(len(accounts))
	a.status.Set(fmt.Sprintf("已解析 %d 个账号，等待确认", len(accounts)))
	a.confirmOpen.Set(true)
}

func (a *app) startPending() {
	a.confirmOpen.Set(false)
	accounts := a.pending
	a.pending = nil
	if len(accounts) == 0 {
		return
	}
	a.startBatch(accounts, "批量任务")
}

func (a *app) startBatch(accounts []jijiu.Account, reason string) {
	if a.running.Peek() || len(accounts) == 0 {
		return
	}
	tasks := make([]*task, len(accounts))
	for i, acct := range accounts {
		tasks[i] = newTask(i+1, acct)
	}
	a.tasks.Set(tasks)
	a.total = len(accounts)
	a.results = nil
	a.done.Set(0)
	a.okCount.Set(0)
	a.failCount.Set(0)
	a.skipCount.Set(0)
	a.progress.Set(0)
	a.exportable.Set(false)
	a.running.Set(true)

	base := strings.TrimSpace(a.baseURL.Peek())
	if base == "" {
		base = jijiu.DefaultBaseURL
	}
	base = strings.TrimRight(base, "/")
	conc := int(a.concurrency.Peek())
	if conc < 1 {
		conc = 1
	}
	if conc > 8 {
		conc = 8
	}
	delayMS := a.delaySeconds.Peek() * 1000
	if delayMS < 0 {
		delayMS = 0
	}
	delay := time.Duration(delayMS * float64(time.Millisecond))
	dry := a.dryRun.Peek()
	mode := "取卷并自动交卷"
	if dry {
		mode = "仅取卷校验（不交卷）"
	}
	opts := jijiu.Options{
		BaseURL: base, Timeout: 30 * time.Second, Delay: delay,
		Submit: !dry, RecordsDir: defaultRecordsDir(), Concurrency: conc,
	}
	a.log(fmt.Sprintf("开始%s：%d 个账号，并发 %d，间隔 %.2f 秒，%s，平台 %s",
		reason, len(accounts), conc, delay.Seconds(), mode, base))

	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.refreshStatus()
	a.setProgress()

	runner := a.runner
	post := a.post
	go func() {
		results := runner(ctx, accounts, opts, func(idx int, u jijiu.Update) {
			if post != nil {
				post(func() { a.onUpdate(idx, u) })
			}
		})
		if post != nil {
			post(func() { a.finishBatch(results) })
		}
	}()
}

func (a *app) stopBatch() {
	if a.cancel == nil {
		return
	}
	a.log("正在停止批量任务…")
	a.status.Set("正在停止…")
	a.cancel()
}

func (a *app) finishBatch(results []jijiu.AccountResult) {
	a.running.Set(false)
	a.cancel = nil
	a.results = results
	a.exportable.Set(len(results) > 0)

	done, ok, fail, skip := 0, 0, 0, 0
	for _, r := range results {
		switch r.Stage {
		case jijiu.StageDone, jijiu.StageValidated:
			ok++
			done++
		case jijiu.StageFailed:
			fail++
			done++
		case jijiu.StageSkipped:
			skip++
			done++
		case jijiu.StageCanceled:
			done++
		case jijiu.StageQueued:
			done++
		}
	}
	a.done.Set(done)
	a.okCount.Set(ok)
	a.failCount.Set(fail)
	a.skipCount.Set(skip)
	a.total = len(results)
	a.setProgress()
	a.refreshStatus()
	a.log(fmt.Sprintf("批量任务结束：共 %d 个账号，成功 %d，失败 %d，跳过 %d", len(results), ok, fail, skip))
}

func formatWho(name, school string) string {
	name = strings.TrimSpace(name)
	school = strings.TrimSpace(school)
	switch {
	case name == "" && school == "":
		return "—"
	case school == "":
		return name
	case name == "":
		return school
	default:
		return name + " · " + school
	}
}

// onUpdate applies one progress event on the main thread.
func (a *app) onUpdate(idx int, u jijiu.Update) {
	tasks := a.tasks.Peek()
	if idx < 0 || idx >= len(tasks) {
		return
	}
	t := tasks[idx]
	t.lastStage = u.Stage
	user := t.Account.Username

	if u.RealName != "" || u.SchoolName != "" {
		t.Who.Set(formatWho(u.RealName, u.SchoolName))
	}
	if u.PaperID != "" {
		t.PaperID.Set(u.PaperID)
	}

	switch u.Stage {
	case jijiu.StageLogin:
		t.Status.Set("登录中")
		t.Tone.Set("muted")
		t.Note.Set("")

	case jijiu.StageQuota:
		t.Status.Set("查询次数")
		t.Tone.Set("muted")
		if u.RealName != "" {
			a.log(fmt.Sprintf("[%s] 登录成功：%s", user, formatWho(u.RealName, u.SchoolName)))
		}

	case jijiu.StagePaper:
		t.Status.Set("取卷中")
		t.Tone.Set("muted")

	case jijiu.StageValidate:
		t.Status.Set("校验答案")
		t.Tone.Set("muted")
		if u.Total > 0 {
			t.Progress.Set(fmt.Sprintf("0/%d", u.Total))
		}
		t.Note.Set(u.Message)
		if u.Message != "" {
			a.log(fmt.Sprintf("[%s] %s", user, u.Message))
		}

	case jijiu.StageCache:
		t.Status.Set("暂存答案")
		t.Tone.Set("muted")
		if u.Total > 0 {
			t.Progress.Set(fmt.Sprintf("%d/%d", u.Current, u.Total))
		}
		t.Note.Set(u.Message)
		if u.Current == 1 || u.Current == u.Total || u.Current%10 == 0 {
			a.log(fmt.Sprintf("[%s] %s", user, u.Message))
		}

	case jijiu.StageSubmit:
		t.Status.Set("交卷中")
		t.Tone.Set("muted")
		t.Note.Set(u.Message)
		if u.Total > 0 {
			t.Progress.Set(fmt.Sprintf("%d/%d", u.Total, u.Total))
		}
		a.log(fmt.Sprintf("[%s] %s", user, u.Message))

	case jijiu.StageDone, jijiu.StageValidated:
		if u.Stage == jijiu.StageDone {
			t.Status.Set("完成")
			if u.Score != "" {
				t.Score.Set(u.Score)
			}
		} else {
			t.Status.Set("已校验")
			t.Score.Set("—")
		}
		t.Tone.Set("ok")
		if u.Total > 0 {
			t.Progress.Set(fmt.Sprintf("%d/%d", u.Total, u.Total))
		}
		t.Note.Set(u.Message)
		a.okCount.Update(func(n int) int { return n + 1 })
		a.done.Update(func(n int) int { return n + 1 })
		a.log(fmt.Sprintf("[%s] %s", user, u.Message))

	case jijiu.StageFailed:
		t.Status.Set("失败")
		t.Tone.Set("danger")
		t.Note.Set(u.Message)
		a.failCount.Update(func(n int) int { return n + 1 })
		a.done.Update(func(n int) int { return n + 1 })
		a.log(fmt.Sprintf("[%s] 失败：%s", user, u.Message))

	case jijiu.StageSkipped:
		t.Status.Set("跳过")
		t.Tone.Set("warn")
		t.Note.Set(u.Message)
		a.skipCount.Update(func(n int) int { return n + 1 })
		a.done.Update(func(n int) int { return n + 1 })
		a.log(fmt.Sprintf("[%s] 跳过：%s", user, u.Message))

	case jijiu.StageCanceled:
		t.Status.Set("已取消")
		t.Tone.Set("muted")
		t.Note.Set(u.Message)
		a.done.Update(func(n int) int { return n + 1 })
		a.log(fmt.Sprintf("[%s] %s", user, u.Message))
	}
	a.refreshStatus()
	a.setProgress()
}

func (a *app) retryFailed() {
	if a.running.Peek() {
		return
	}
	var failed []jijiu.Account
	for _, t := range a.tasks.Peek() {
		if t.lastStage == jijiu.StageFailed {
			failed = append(failed, t.Account)
		}
	}
	if len(failed) == 0 {
		a.log("没有失败的账号需要重试")
		return
	}
	a.startBatch(failed, "重试失败账号")
}

func (a *app) clearTasks() {
	if a.running.Peek() {
		return
	}
	a.tasks.Set(nil)
	a.results = nil
	a.total = 0
	a.done.Set(0)
	a.okCount.Set(0)
	a.failCount.Set(0)
	a.skipCount.Set(0)
	a.progress.Set(0)
	a.exportable.Set(false)
	a.refreshStatus()
}

func (a *app) exportResults() {
	if a.running.Peek() {
		return
	}
	if len(a.results) == 0 {
		a.log("还没有可导出的结果")
		return
	}
	dir := defaultRecordsDir()
	csvPath, jsonPath, err := jijiu.ExportResults(dir, a.results, time.Now())
	if err != nil {
		a.log("导出失败：" + err.Error())
		return
	}
	a.log("已导出 CSV：" + csvPath)
	a.log("已导出 JSON：" + jsonPath)
	ui.Current().Toast("已导出 CSV 和 JSON 到 " + dir)
}

// importFile opens a text file dialog and appends its contents to the
// account box. The dialog blocks, so it runs on its own goroutine.
func (a *app) importFile() {
	if a.running.Peek() {
		return
	}
	post := a.post
	win := a.win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:  win,
			Title:   "导入账号文件",
			Filters: []mygo.FileFilter{{Name: "账号文本", Extensions: []string{"txt", "csv", "tsv"}}},
		})
		if err != nil {
			if post != nil {
				post(func() { a.log("打开文件对话框失败：" + err.Error()) })
			}
			return
		}
		if len(paths) == 0 {
			return
		}
		raw, err := os.ReadFile(paths[0])
		if err != nil {
			if post != nil {
				post(func() { a.log("读取账号文件失败：" + err.Error()) })
			}
			return
		}
		text := strings.TrimSpace(strings.TrimPrefix(string(raw), "\uFEFF"))
		if post == nil {
			return
		}
		post(func() {
			existing := strings.TrimSpace(a.accountsText.Peek())
			if existing != "" && text != "" {
				a.accountsText.Set(existing + "\n" + text)
			} else if text != "" {
				a.accountsText.Set(text)
			}
			accounts, issues := jijiu.ParseAccounts(a.accountsText.Peek())
			a.log(fmt.Sprintf("从 %s 导入完成：当前共 %d 个有效账号，%d 行格式问题",
				filepath.Base(paths[0]), len(accounts), len(issues)))
			if !utf8.ValidString(string(raw)) {
				a.log("提示：文件不是有效的 UTF-8 文本，非 UTF-8 部分可能显示异常")
			}
		})
	}()
}
