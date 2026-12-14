// page_reactive_test.go 复刻并强化 c9e681b7 的前端保焦与零重建回归断言：
// 后台 scheduled.changed 新增任务与更新状态期间保持聚焦输入框与脏草稿完整连续、
// 双主题与中英文热切换零重建且零信号违规，以及 Shown 恢复重查与卸载后迟到回调安全丢弃。
package scheduled

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func TestScheduledPageBackgroundChangedPreservesFocusAndDirtyDraft(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 9, 30, 0, 0, loc)
	b := newFakeBridge(now, pluginapi.ScheduledTask{
		ID: "t-1", Name: "巡检一", Prompt: "检查构建", Enabled: false,
		Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00", IntervalMinutes: 60,
	})
	builds := 0
	tt := newTestPageTester(t, b.view(nil, nil, nil), nil, &builds)
	if builds != 1 {
		t.Fatalf("期望首帧构建 1 次，got=%d", builds)
	}

	// 1. 聚焦第一张卡片名称输入框并键入未提交的脏草稿。
	if err := tt.Click(zhCopy.NameAriaLabel); err != nil {
		t.Fatalf("聚焦第一张卡片名称输入框失败: %v", err)
	}
	tt.Frame()
	tt.Type("·编辑中")
	tt.Frame()

	// 2. 聚焦输入期间后台推送 scheduled.changed：新增第二条任务并更新第一条任务运行态。
	b.tasks[0].LastRunAt = now.Add(time.Minute).UnixMilli()
	b.tasks[0].LastStatus = pluginapi.ScheduledTaskStatusDone
	b.tasks = append(b.tasks, pluginapi.ScheduledTask{
		ID: "t-2", Name: "巡检二", Prompt: "检查日志", Enabled: true,
		Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 30,
	})
	b.emitChanged()
	tt.Frame()

	// 3. 页面绝不重建，第一张卡片焦点未丢，继续键入内容无缝拼接在原脏草稿之后。
	if builds != 1 {
		t.Fatalf("后台 scheduled.changed 刷新绝不得重建页面，got builds=%d", builds)
	}
	if !tt.Focused(zhCopy.NameAriaLabel) {
		t.Fatalf("后台刷新后第一张卡片名称输入框必须仍保持聚焦")
	}
	if !tt.HasText(zhCopy.Minutes) {
		t.Fatalf("后台新增的第二条间隔任务应已渲染: %q", tt.Texts())
	}
	tt.Type("续写")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	if b.tasks[0].Name != "巡检一·编辑中续写" {
		t.Fatalf("后台刷新期间聚焦中的输入焦点或脏草稿丢失: got=%q want=%q", b.tasks[0].Name, "巡检一·编辑中续写")
	}
	assertReactiveClean(t, tt)
}

func TestScheduledPageDualThemeAndLocaleZeroRebuild(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 9, 30, 0, 0, loc)
	b := newFakeBridge(now, pluginapi.ScheduledTask{
		ID: "t-theme", Name: "主题巡检", Prompt: "验证明暗切换", Enabled: true,
		Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00", IntervalMinutes: 60,
		LastRunAt: now.Add(-time.Hour).UnixMilli(), LastStatus: pluginapi.ScheduledTaskStatusDone,
	})
	darkSig := ui.NewSignal(false)
	builds := 0
	tt := newTestPageTester(t, b.view(nil, nil, nil), darkSig, &builds)

	if builds != 1 {
		t.Fatalf("期望 BuildPage 仅构建 1 次，got=%d", builds)
	}
	if !tt.HasText(zhCopy.Title) || !tt.HasText(zhCopy.PromptLabel) {
		t.Fatalf("中文初始文案缺失: %q", tt.Texts())
	}

	// 聚焦任务名称输入框以验证明暗与语言热切不踢焦。
	if err := tt.Click(zhCopy.NameAriaLabel); err != nil {
		t.Fatalf("聚焦任务名称失败: %v", err)
	}
	tt.Frame()
	tt.Type("A")
	tt.Frame()

	lightPx := tt.Image().RGBAAt(4, 4)

	// 热切暗黑主题 + 英文语言：页面零重建、底色像素变化、文案原地切英文（对齐 c9e681b7 "Scheduled"/"Prompt"）且焦点保持。
	darkSig.Set(true)
	tt.SetDark(true)
	tt.SetLocale("en")
	tt.Frame()

	if builds != 1 {
		t.Fatalf("主题/语言热切绝不得重建 BuildPage，got builds=%d", builds)
	}
	if tt.Image().RGBAAt(4, 4) == lightPx {
		t.Fatal("响应式暗黑切换必须即时更新页面背景像素")
	}
	if !tt.HasText(enCopy.Title) || !tt.HasText(enCopy.PromptLabel) || !tt.HasText(enCopy.NewBtn) {
		t.Fatalf("语言热切后应即时更新为英文文案: %q", tt.Texts())
	}

	tt.Type("B")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if b.tasks[0].Name != "主题巡检AB" {
		t.Fatalf("主题/语言热切期间聚焦输入连续性受损: got=%q want=%q", b.tasks[0].Name, "主题巡检AB")
	}
	assertReactiveClean(t, tt)
}

func TestScheduledPageFocusTaskConsumeShownRecoveryAndCleanup(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 9, 30, 0, 0, loc)
	b := newFakeBridge(now, pluginapi.ScheduledTask{
		ID: "t-1", Name: "可见恢复测试", Prompt: "检查状态", Enabled: true,
		Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00",
	})
	b.focusTaskID = "t-1"
	shownSig := ui.NewSignal(true)
	mountedSig := ui.NewSignal(true)
	v := b.view(nil, shownSig, nil)

	tt := ui.NewTester(func() {
		ui.Show(mountedSig.Get, func() {
			BuildPage(v)
		})
	}, 900, 720)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if b.callCount(rpcList) != 1 || b.focusTaskID != "" {
		t.Fatalf("首屏挂载期望调用 scheduled.list 1 次并消费 focusTaskId: list=%d focus=%q", b.callCount(rpcList), b.focusTaskID)
	}
	// 推进时钟越过 1200ms 高亮周期，确保定时器干净熄灭。
	tt.Advance(1300 * time.Millisecond)
	tt.Frame()

	// 页面隐藏后切回可见（false -> true）：重查列表并对离页期间产生的新未看失败执行进页已读。
	shownSig.Set(false)
	tt.Frame()
	b.tasks[0].LastStatus = pluginapi.ScheduledTaskStatusFailed
	b.tasks[0].LastError = "off-page failure"
	b.tasks[0].UnseenFailure = true
	shownSig.Set(true)
	tt.Frame()

	if b.callCount(rpcList) != 2 || b.callCount(rpcMarkAllSeen) != 1 {
		t.Fatalf("重新切回可见应重查并触发进页已读: list=%d markAllSeen=%d", b.callCount(rpcList), b.callCount(rpcMarkAllSeen))
	}

	// 发起挂起中的 list 请求后立刻卸载页面：清理订阅，且迟到回调与事件零 panic 零写入。
	b.deferMethod = rpcList
	b.emitChanged()
	tt.Frame()

	mountedSig.Set(false)
	tt.Frame()
	if b.unsubCount != 1 {
		t.Fatalf("页面卸载必须注销 Subscribe 订阅，got unsubCount=%d", b.unsubCount)
	}
	b.flushPending()
	b.emitChanged()
	if _, err := json.Marshal(b.tasks); err != nil {
		t.Fatalf("unexpected marshal err: %v", err)
	}
	assertReactiveClean(t, tt)
}

func TestScheduledPageHiddenMountDoesNotClearUnseenUntilShown(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 10, 0, 0, 0, loc)
	b := newFakeBridge(now, pluginapi.ScheduledTask{
		ID: "t-hidden-fail", Name: "后台失败巡检", Prompt: "检查服务", Enabled: true,
		Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "08:00",
		LastRunAt: now.Add(-time.Hour).UnixMilli(), LastStatus: pluginapi.ScheduledTaskStatusFailed,
		LastError: "timeout 504", UnseenFailure: true,
	})
	shownSig := ui.NewSignal(false)
	tt := newTestPageTester(t, b.view(nil, shownSig, nil), nil, nil)

	// 1. 宿主以 Shown=false 预挂载时，首屏仅拉取列表，绝不提前清空未看失败角标。
	if b.callCount(rpcList) != 1 || b.callCount(rpcMarkAllSeen) != 0 || !b.tasks[0].UnseenFailure {
		t.Fatalf("隐藏预挂载绝不应调用 mark_all_seen: list=%d markAllSeen=%d unseen=%v",
			b.callCount(rpcList), b.callCount(rpcMarkAllSeen), b.tasks[0].UnseenFailure)
	}

	// 2. 隐藏期间后台推送 scheduled.changed 重查，依然不得提前消费未看角标。
	b.emitChanged()
	tt.Frame()
	if b.callCount(rpcMarkAllSeen) != 0 || !b.tasks[0].UnseenFailure {
		t.Fatalf("隐藏期间后台刷新绝不应调用 mark_all_seen: markAllSeen=%d unseen=%v",
			b.callCount(rpcMarkAllSeen), b.tasks[0].UnseenFailure)
	}

	// 3. 页面切换为可见（false -> true）后才执行进页已读，并保留卡片失败原文。
	shownSig.Set(true)
	tt.Frame()
	if b.callCount(rpcMarkAllSeen) != 1 || b.tasks[0].UnseenFailure {
		t.Fatalf("切回可见后应调用 1 次 mark_all_seen 清角标: markAllSeen=%d unseen=%v",
			b.callCount(rpcMarkAllSeen), b.tasks[0].UnseenFailure)
	}
	if !tt.HasText("失败：timeout 504") {
		t.Fatalf("进页已读后卡片必须保留失败原文: %q", tt.Texts())
	}
	assertReactiveClean(t, tt)
}
