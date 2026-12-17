package main

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijiu-batch/internal/jijiu"
)

var (
	pageStyle     = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(10), s.Background(s.Palette.Background))
	headerStyle   = s.Of(s.FontSize(22), s.FontWeight(s.Bold))
	subtitleStyle = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	sectionStyle  = s.Of(s.Padding(12), s.Gap(8), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(8), s.Background(s.Palette.Surface))
	sectionTitle  = s.Of(s.FontSize(13), s.FontWeight(s.Semibold))
	mutedStyle    = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	monoStyle     = s.Of(s.Font("monospace"), s.FontSize(12))
	toolbarRow    = s.Of(s.Direction(s.Horizontal), s.Gap(8), s.Align(s.Center))
	accountsArea  = s.Of(s.Width(s.Fill), s.Height(84), s.Font("monospace"), s.FontSize(12))
	tableFill     = s.Of(s.Grow(1), s.Height(0))
	logList       = s.Of(s.Height(148), s.MinHeight(80))
)

func tableColumns() []ui.TableColumn {
	return []ui.TableColumn{
		{Title: "#", Width: 44, Align: s.Center},
		{Title: "账号", Width: 138},
		{Title: "状态", Width: 92},
		{Title: "姓名 / 学校", Width: 180},
		{Title: "试卷", Width: 88, Align: s.End},
		{Title: "进度", Width: 72, Align: s.Center},
		{Title: "得分", Width: 64, Align: s.End},
		{Title: "说明", MinWidth: 200},
	}
}

func (a *app) cell(t *task, col int) {
	switch col {
	case 0:
		ui.Textf("%d", t.ID).Style(s.TextColor(s.Palette.TextMuted))
	case 1:
		ui.Text(t.Account.Username).Style(s.NoWrap(true))
	case 2:
		ui.Text(t.Status).Style(s.NoWrap(true), s.Dynamic(func() s.Attr {
			switch t.Tone.Get() {
			case "ok":
				return s.TextColor(s.Palette.Success)
			case "warn":
				return s.TextColor(s.Palette.Warning)
			case "danger":
				return s.TextColor(s.Palette.Danger)
			default:
				return s.TextColor(s.Palette.TextMuted)
			}
		}))
	case 3:
		ui.Text(t.Who).Style(s.NoWrap(true), s.SingleLine(true))
	case 4:
		ui.Text(t.PaperID).Style(s.NoWrap(true))
	case 5:
		ui.Text(t.Progress).Style(s.NoWrap(true))
	case 6:
		ui.Text(t.Score).Style(s.NoWrap(true), s.FontWeight(s.Semibold))
	case 7:
		ui.Text(t.Note).Style(s.NoWrap(true), s.SingleLine(true), s.TextColor(s.Palette.TextMuted))
	}
}

// view builds the window's native UI. It runs once when the window opens.
func (a *app) view() {
	c := ui.Current()
	a.post = c.Post

	ui.Column().Style(pageStyle).Children(func() {
		// Title row.
		ui.Row().Style(s.Of(s.Width(s.Fill), s.Gap(12), s.Align(s.Center))).Children(func() {
			ui.Column().Style(s.Of(s.Gap(2), s.Grow(1), s.MinWidth(0))).Children(func() {
				ui.Text("急救教育平台 · 批量自测助手").Style(headerStyle)
				ui.Text("MyGo 原生 UI · 多账号批量登录 / 取卷 / 校验答案键 / 逐题暂存 / 交卷").Style(subtitleStyle)
			})
			ui.Badge(func() string {
				if a.running.Get() {
					return "运行中"
				}
				return "就绪"
			}).Style(s.Dynamic(func() s.Attr {
				if a.running.Get() {
					return s.Of(s.Background(s.Palette.Accent), s.TextColor(s.Palette.AccentText))
				}
				return s.Of(s.Background(s.Palette.Border), s.TextColor(s.Palette.Text))
			}))
		})

		// Settings row.
		ui.Row().Style(s.Of(
			s.Direction(s.Horizontal), s.Wrap(true), s.GapX(12), s.GapY(6), s.Align(s.Center),
			s.Padding(10, 12), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
			s.Radius(8), s.Background(s.Palette.Surface),
		)).Children(func() {
			ui.Text("平台").Style(mutedStyle)
			ui.TextInput(a.baseURL).Label("平台地址").Disabled(func() bool { return a.running.Get() }).Style(s.Width(260))
			ui.Text("并发").Style(mutedStyle)
			ui.NumberInput(a.concurrency, 1, 8, 1).Label("并发数").Disabled(func() bool { return a.running.Get() })
			ui.Text("暂存间隔(秒)").Style(mutedStyle)
			ui.NumberInput(a.delaySeconds, 0, 2, 0.05).Label("暂存间隔").Disabled(func() bool { return a.running.Get() })
			ui.Checkbox(a.dryRun, "仅取卷校验（不交卷）").Disabled(func() bool { return a.running.Get() })
		})

		// Accounts section.
		ui.Column().Style(sectionStyle).Children(func() {
			ui.Row().Style(toolbarRow).Children(func() {
				ui.Text("账号列表").Style(sectionTitle)
				ui.Spacer()
				ui.Button("导入文件").Disabled(func() bool { return a.running.Get() }).OnClick(a.importFile)
				ui.Button("清空输入").Disabled(func() bool { return a.running.Get() }).OnClick(func() {
					a.accountsText.Set("")
				})
			})
			ui.TextArea(a.accountsText).
				Placeholder("每行一个账号：账号,密码\n也支持制表符、---- 或空格分隔；# 和 // 开头的行会被忽略").
				Label("账号列表").
				Disabled(func() bool { return a.running.Get() }).
				Style(accountsArea)
			ui.Text(func() string {
				accounts, issues := jijiu.ParseAccounts(a.accountsText.Get())
				if len(issues) > 0 {
					return fmt.Sprintf("已解析 %d 个有效账号，另有 %d 行将被跳过", len(accounts), len(issues))
				}
				return fmt.Sprintf("已解析 %d 个有效账号", len(accounts))
			}).Style(mutedStyle)
		})

		// Controls.
		ui.Row().Style(s.Of(s.Direction(s.Horizontal), s.Wrap(true), s.GapX(8), s.GapY(6), s.Align(s.Center))).Children(func() {
			ui.PrimaryButton("开始批量").Disabled(func() bool { return a.running.Get() }).OnClick(a.requestStart)
			ui.Button("停止").Disabled(func() bool { return !a.running.Get() }).OnClick(a.stopBatch)
			ui.Button("重试失败").Disabled(func() bool { return a.running.Get() }).OnClick(a.retryFailed)
			ui.Button("导出结果").Disabled(func() bool { return a.running.Get() || !a.exportable.Get() }).OnClick(a.exportResults)
			ui.Button("清空列表").Disabled(func() bool { return a.running.Get() }).OnClick(a.clearTasks)
			ui.Spacer()
			ui.Text(a.status).Style(mutedStyle)
		})
		ui.ProgressBar(a.progress).Style(s.Height(8), s.Radius(4)).Label("批量进度")

		// Results table.
		ui.Column().Style(s.Of(
			s.Grow(1), s.MinHeight(150), s.Padding(4),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(8), s.Background(s.Palette.Surface),
		)).Children(func() {
			ui.Table(a.tasks, func(t *task) int { return t.ID }, tableColumns(), a.cell).
				RowHeight(30).
				Label("账号结果").
				Style(tableFill)
		})

		// Log panel.
		ui.Column().Style(s.Of(
			s.Padding(8), s.Gap(4),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(8), s.Background(s.Palette.Surface),
		)).Children(func() {
			ui.Text("运行日志").Style(sectionTitle)
			ui.List(a.logs, func(l logLine) int { return l.ID }, func(l logLine, _ ui.ListRow) {
				ui.Text(l.Text).Style(monoStyle)
			}).RowHeight(20).FollowEnd().Label("运行日志").Style(logList)
		})

		// Confirmation before any account touches the platform.
		ui.AlertDialog(a.confirmOpen, "开始批量自测？", func() string {
			mode := "取卷、校验答案键、逐题暂存并交卷"
			if a.dryRun.Get() {
				mode = "仅取卷并校验答案键（不暂存、不交卷）"
			}
			return fmt.Sprintf("即将对 %d 个账号执行：%s。\n并发 %d，暂存间隔 %.2f 秒，平台 %s。",
				a.pendingCount.Get(), mode, int(a.concurrency.Get()), a.delaySeconds.Get(), a.baseURL.Get())
		},
			ui.AlertButton{Label: "取消"},
			ui.AlertButton{Label: "确认开始", OnClick: a.startPending},
		)
	})
}
