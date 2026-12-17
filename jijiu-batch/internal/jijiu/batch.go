package jijiu

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Stage is the step an account is on during a batch run.
type Stage string

const (
	StageQueued    Stage = "queued"
	StageLogin     Stage = "login"
	StageQuota     Stage = "quota"
	StagePaper     Stage = "paper"
	StageValidate  Stage = "validate"
	StageCache     Stage = "cache"
	StageSubmit    Stage = "submit"
	StageDone      Stage = "done"
	StageValidated Stage = "validated" // dry run: paper fetched and validated, not submitted
	StageFailed    Stage = "failed"
	StageSkipped   Stage = "skipped"
	StageCanceled  Stage = "canceled"
)

// Label is the Chinese status text shown in the table and CSV.
func (s Stage) Label() string {
	switch s {
	case StageQueued:
		return "等待中"
	case StageLogin:
		return "登录中"
	case StageQuota:
		return "查询次数"
	case StagePaper:
		return "取卷中"
	case StageValidate:
		return "校验答案"
	case StageCache:
		return "暂存答案"
	case StageSubmit:
		return "交卷中"
	case StageDone:
		return "完成"
	case StageValidated:
		return "已校验"
	case StageFailed:
		return "失败"
	case StageSkipped:
		return "跳过"
	case StageCanceled:
		return "已取消"
	default:
		return string(s)
	}
}

// Options configures a batch run. Go zero values work; Delay 0 means no
// pause between cached answers.
type Options struct {
	BaseURL     string
	Timeout     time.Duration
	Delay       time.Duration // pause after each cached answer
	Submit      bool          // false caches nothing, only fetches and validates the paper
	RecordsDir  string        // "" disables writing records
	Concurrency int
}

func (o Options) withDefaults() Options {
	if o.BaseURL == "" {
		o.BaseURL = DefaultBaseURL
	}
	if o.Timeout <= 0 {
		o.Timeout = 30 * time.Second
	}
	if o.Concurrency <= 0 {
		o.Concurrency = 2
	}
	if o.Delay < 0 {
		o.Delay = 0
	}
	return o
}

// Update is a progress event for one account.
type Update struct {
	Stage      Stage
	RealName   string
	SchoolName string
	PaperID    string
	Current    int
	Total      int
	Score      string
	Correct    int
	Wrong      int
	Message    string
}

// AccountResult is the final outcome for one account.
type AccountResult struct {
	Account    Account
	Stage      Stage
	RealName   string
	SchoolName string
	PaperID    string
	Total      int
	Score      string
	Correct    int
	Wrong      int
	Message    string
	StartedAt  time.Time
	FinishedAt time.Time
	PaperPath  string
	ResultPath string
}

// RunAccount runs the full self-test for one account. emit may be nil and
// is called from the calling goroutine.
func RunAccount(ctx context.Context, acct Account, opts Options, emit func(Update)) AccountResult {
	opts = opts.withDefaults()
	res := AccountResult{Account: acct, Stage: StageQueued, StartedAt: time.Now()}
	send := func(u Update) {
		if emit != nil {
			emit(u)
		}
	}

	finish := func(stage Stage, msg string) AccountResult {
		res.Stage = stage
		res.Message = msg
		res.FinishedAt = time.Now()
		send(Update{
			Stage: stage, RealName: res.RealName, SchoolName: res.SchoolName,
			PaperID: res.PaperID, Total: res.Total, Score: res.Score,
			Correct: res.Correct, Wrong: res.Wrong, Message: msg,
		})
		return res
	}
	fail := func(err error) AccountResult {
		if ctx.Err() != nil {
			return finish(StageCanceled, "已取消")
		}
		return finish(StageFailed, err.Error())
	}
	checkCtx := func() bool { return ctx.Err() == nil }

	if !checkCtx() {
		return finish(StageCanceled, "已取消")
	}
	client := NewClient(opts.BaseURL, opts.Timeout)

	send(Update{Stage: StageLogin, Message: "登录中"})
	if err := client.WarmUp(ctx); err != nil {
		return fail(err)
	}
	info, err := client.Login(ctx, acct.Username, acct.Password)
	if err != nil {
		return fail(err)
	}
	res.RealName, res.SchoolName = info.RealName, info.SchoolName
	send(Update{Stage: StageQuota, RealName: res.RealName, SchoolName: res.SchoolName, Message: "检查今日答题次数"})

	quota, err := client.DailyQuota(ctx)
	if err != nil {
		return fail(err)
	}
	if !quota {
		return finish(StageSkipped, "今日答题次数已用完")
	}

	send(Update{Stage: StagePaper, RealName: res.RealName, SchoolName: res.SchoolName, Message: "获取试卷"})
	paper, rawPaper, err := client.FetchPaper(ctx)
	if err != nil {
		return fail(err)
	}
	res.PaperID = paper.ID
	res.Total = len(paper.Questions)

	var recordErr string
	if p, err := SaveRecord(opts.RecordsDir, "paper", acct.Username, rawPaper); err != nil {
		recordErr = "保存试卷记录失败: " + err.Error()
	} else {
		res.PaperPath = p
	}

	send(Update{
		Stage: StageValidate, RealName: res.RealName, SchoolName: res.SchoolName,
		PaperID: res.PaperID, Total: res.Total,
		Message: fmt.Sprintf("获取试卷 %s：%d 题", res.PaperID, res.Total),
	})
	plan, problems := ValidatePaper(paper)
	if len(problems) > 0 {
		return finish(StageFailed, "答案键校验未通过："+SummarizeProblems(problems, 5))
	}
	send(Update{
		Stage: StageValidate, RealName: res.RealName, SchoolName: res.SchoolName,
		PaperID: res.PaperID, Total: res.Total,
		Message: fmt.Sprintf("答案键校验通过（%d 题）", res.Total),
	})

	if !opts.Submit {
		msg := "仅取卷校验完成（未交卷）"
		if recordErr != "" {
			msg += "；" + recordErr
		}
		return finish(StageValidated, msg)
	}

	for i, p := range plan {
		if !checkCtx() {
			return finish(StageCanceled, "已取消")
		}
		send(Update{
			Stage: StageCache, RealName: res.RealName, SchoolName: res.SchoolName,
			PaperID: res.PaperID, Current: i + 1, Total: res.Total,
			Message: fmt.Sprintf("暂存 %d/%d", i+1, res.Total),
		})
		if err := client.CacheAnswer(ctx, paper.ID, p.ID, p.Answer); err != nil {
			if ctx.Err() != nil {
				return finish(StageCanceled, "已取消")
			}
			return finish(StageFailed, fmt.Sprintf("第%d题暂存失败：%v", i+1, err))
		}
		if opts.Delay > 0 {
			timer := time.NewTimer(opts.Delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return finish(StageCanceled, "已取消")
			case <-timer.C:
			}
		}
	}

	if !checkCtx() {
		return finish(StageCanceled, "已取消")
	}
	send(Update{
		Stage: StageSubmit, RealName: res.RealName, SchoolName: res.SchoolName,
		PaperID: res.PaperID, Total: res.Total, Message: "暂存完成，提交试卷",
	})
	result, rawResult, err := client.Submit(ctx, paper.ID, plan)
	if err != nil {
		if ctx.Err() != nil {
			return finish(StageCanceled, "已取消")
		}
		return finish(StageFailed, fmt.Sprintf("交卷失败：%v", err))
	}
	res.Score = result.Score
	res.Correct = result.TrueCount
	res.Wrong = result.ErrorCount
	if p, err := SaveRecord(opts.RecordsDir, "result", acct.Username, rawResult); err != nil {
		recordErr = "保存交卷记录失败: " + err.Error()
	} else {
		res.ResultPath = p
	}
	msg := fmt.Sprintf("交卷成功：得分 %s，对 %d 题，错 %d 题（Theory_TestId=%s）", res.Score, res.Correct, res.Wrong, result.TheoryTestID)
	if recordErr != "" {
		msg += "；" + recordErr
	}
	return finish(StageDone, msg)
}

// RunBatch runs accounts with at most opts.Concurrency at once. cb may be
// called from several goroutines; idx is the account's index in accounts.
// Accounts that never start because ctx was canceled finish as StageCanceled.
func RunBatch(ctx context.Context, accounts []Account, opts Options, cb func(idx int, u Update)) []AccountResult {
	opts = opts.withDefaults()
	results := make([]AccountResult, len(accounts))
	for i, a := range accounts {
		results[i] = AccountResult{Account: a, Stage: StageQueued, Message: "等待中"}
	}
	if len(accounts) == 0 {
		return results
	}

	sem := make(chan struct{}, opts.Concurrency)
	var wg sync.WaitGroup
	for i := range accounts {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			if ctx.Err() != nil {
				return
			}
			results[i] = RunAccount(ctx, accounts[i], opts, func(u Update) {
				if cb != nil {
					cb(i, u)
				}
			})
		}()
	}
	wg.Wait()

	now := time.Now()
	for i := range results {
		if results[i].StartedAt.IsZero() {
			results[i].Stage = StageCanceled
			results[i].Message = "已取消"
			results[i].FinishedAt = now
			if cb != nil {
				cb(i, Update{Stage: StageCanceled, Message: "已取消"})
			}
		}
	}
	return results
}
