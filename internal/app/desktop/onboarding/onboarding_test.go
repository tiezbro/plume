package onboarding

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/ui/engines/backdrop/liquidglass"
)

func TestShouldAutoShowRules(t *testing.T) {
	t.Setenv("PLUME_SHOW_ONBOARDING", "")
	t.Setenv("PLUME_SKIP_ONBOARDING", "")

	if !ShouldAutoShow(false) {
		t.Fatal("首次未完成开始页时应自动显示")
	}
	if ShouldAutoShow(true) {
		t.Fatal("已完成开始页后默认不应再次显示")
	}

	t.Setenv("PLUME_SHOW_ONBOARDING", "1")
	if !ShouldAutoShow(true) {
		t.Fatal("设置 PLUME_SHOW_ONBOARDING=1 时应强制显示")
	}

	t.Setenv("PLUME_SHOW_ONBOARDING", "")
	t.Setenv("PLUME_SKIP_ONBOARDING", "true")
	if ShouldAutoShow(false) {
		t.Fatal("设置 PLUME_SKIP_ONBOARDING=true 时应跳过显示")
	}
}

func TestPureLiquidGlassLaunchFlowAndShortcutsRestore(t *testing.T) {
	now := time.Date(2026, 12, 6, 13, 0, 0, 0, time.UTC)
	var signals kit.UISignals
	open := false
	completed := false
	shortcutsSuspended := true
	host := &Host{
		Signals:                     &signals,
		SetGlobalShortcutsSuspended: func(s bool) { shortcutsSuspended = s },
		IsOpen:                      func() bool { return open },
		SetOpen:                     func(v bool) { open = v },
		CompleteOnboarding:          func() { completed = true },
	}
	var st State
	Open(host, &st, now)
	if !open || st.Phase != PhaseLaunch {
		t.Fatalf("Open 应直接进入 PhaseLaunch: open=%v phase=%v", open, st.Phase)
	}

	var ctx *ui.Context
	tester := ui.NewTester(func() {
		ctx = ui.Current()
		BuildOnboardingLayer(host, &st)
	}, 1160, 740)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 确认画面极致纯粹：存在寓意标题与滑动开启控件，绝无多余引导按钮或介绍文字
	if _, ok := tester.Find("思绪，就此起风。"); !ok {
		t.Fatal("开始页应渲染寓意标题「思绪，就此起风。」")
	}
	if _, ok := tester.Find("滑动开启"); !ok {
		t.Fatal("开始页应渲染液态玻璃滑动开启控件")
	}
	for _, forbidden := range []string{"跳过设置", "继续", "返回设置", "直接进入", "外观", "连接模型"} {
		if _, ok := tester.Find(forbidden); ok {
			t.Fatalf("纯开始页不应再出现多余引导文案 %q", forbidden)
		}
	}

	// 触发自动滑入 -> Opening -> 亮蓝 ✓ -> 全屏液态玻璃波面横扫 -> 完成并恢复全局热键
	st.Slide.TriggerAutoSlide(ctx.Now())
	for range 260 {
		tester.Advance(25 * time.Millisecond)
		tester.Frame()
		if !IsActive(host, &st) {
			break
		}
	}
	if IsActive(host, &st) {
		t.Fatalf("滑块确认与波面转场完成后开始页应退出: open=%v wave=%v slide=%v", open, st.Wave.Active, st.Slide.Phase)
	}
	if !completed {
		t.Fatal("完成开始页后应触发 CompleteOnboarding 回调")
	}
	if shortcutsSuspended {
		t.Fatal("开始页关闭后应恢复全局热键挂起状态为 false")
	}
	if st.Slide.Phase != liquidglass.SlideSweepTriggered {
		t.Fatalf("期望滑块达到 SlideSweepTriggered，实际 %v", st.Slide.Phase)
	}
	if _, ok := tester.Find("思绪，就此起风。"); ok {
		t.Fatal("开始页退出后 Retained 子树应自动卸载")
	}
	assertNoReactiveViolations(t, tester)
}

func TestReducedMotionAndNarrowViewportLaunch(t *testing.T) {
	var signals kit.UISignals
	open := false
	completed := false
	host := &Host{
		Signals:            &signals,
		WatchReduceMotion:  func() bool { return true },
		IsOpen:             func() bool { return open },
		SetOpen:            func(v bool) { open = v },
		CompleteOnboarding: func() { completed = true },
	}
	var st State
	Open(host, &st, time.Date(2026, 12, 6, 13, 0, 0, 0, time.UTC))

	tester := ui.NewTester(func() {
		BuildOnboardingLayer(host, &st)
	}, 760, 500)
	tester.SetDark(true)
	tester.SetLocale("en")
	tester.Frame()

	if _, ok := tester.Find("Let thoughts take flight."); !ok {
		t.Fatal("英文环境开始页应渲染「Let thoughts take flight.」")
	}
	if _, ok := tester.Find("Slide to begin"); !ok {
		t.Fatal("英文环境开始页应渲染「Slide to begin」")
	}

	// 通过 Enter 快捷键触发自动滑入，验证 1.0 ui.Shortcut 正常响应
	tester.Key(0, ui.KeyEnter)
	for range 40 {
		tester.Advance(25 * time.Millisecond)
		tester.Frame()
		if !IsActive(host, &st) {
			break
		}
	}
	if IsActive(host, &st) || !completed {
		t.Fatalf("减弱动效模式下自动滑入应快速完成进入主界面: active=%v completed=%v", IsActive(host, &st), completed)
	}
	assertNoReactiveViolations(t, tester)
}

func assertNoReactiveViolations(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("检测到 Untracked 信号读取: %v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("检测到 OwnedWrites 违规写入: %v", w)
	}
	if sf := tester.StaticEffects(); len(sf) > 0 {
		t.Fatalf("检测到 StaticEffects 死监听: %v", sf)
	}
}
