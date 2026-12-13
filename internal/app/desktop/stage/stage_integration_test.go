// stage_integration_test.go 验证顶行关闭按钮、删除/归档回退、外部切焦同步与常规开关热停用清理。
package stage

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/ui/tokens/theme"
)

func TestCloseLeftRightDeleteArchiveAndDisable(t *testing.T) {
	h := newStageTestHarness(t)
	h.app.MainWindow().LastWinW = 1200

	// 1. 打开分屏（s1 左非焦点、s2 右焦点），确认双屏侧栏高亮，再通过窗口顶行关闭按钮关闭左屏，保留右屏 s2 且光标回到输入框。
	if !h.stage.OpenSplit("s2") {
		t.Fatal("OpenSplit(s2) failed")
	}
	if !deskwin.IsSessionHighlightedInSidebar(h.app, "s1") || !deskwin.IsSessionHighlightedInSidebar(h.app, "s2") || deskwin.IsSessionHighlightedInSidebar(h.app, "s3") {
		t.Fatalf("expected double highlight for s1 & s2 only: s1=%v s2=%v s3=%v",
			deskwin.IsSessionHighlightedInSidebar(h.app, "s1"),
			deskwin.IsSessionHighlightedInSidebar(h.app, "s2"),
			deskwin.IsSessionHighlightedInSidebar(h.app, "s3"))
	}

	tester := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#339cff"), 0.6)
		p.Reduced = true
		ui.Column().Key("test-shell").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Row().Key("test-top").Style(s.Height(kit.MainToolbarHeight), s.NoShrink(true), s.Width(s.Fill)).Children(func() {
				ui.Show(func() bool {
					h.stage.ensureRev().Get()
					return h.stage.IsStageActive()
				}, func() {
					h.stage.BuildStageTopRow(1200, 600, 10, 10, nil)
				})
			})
			ui.Row().Key("test-body").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				ui.Show(func() bool {
					h.stage.ensureRev().Get()
					return h.stage.IsStageActive()
				}, func() {
					h.stage.BuildStageBody(1200, 600, func(req PaneRenderReq) {
						ui.Box().Key("close-pane-"+req.PaneID).Style(s.Width(s.Fill), s.Height(s.Fill))
					})
				})
			})
		})
	}, 1200, 640)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 点击左屏顶行关闭按钮（X 在左屏右端，靠近 x=576, y=20）。
	tester.ClickAt(ui.Point{X: 576, Y: 20})
	tester.Frame()
	if h.stage.IsStageActive() || h.app.Composer.Panes.IsSplit() || h.app.CurrentID != "s2" {
		t.Fatalf("closing unfocused left pane must keep s2 single-pane: active=%v split=%v cur=%q",
			h.stage.IsStageActive(), h.app.Composer.Panes.IsSplit(), h.app.CurrentID)
	}
	if !h.app.Composer.ComposerDraftState.PendingFocus {
		t.Fatal("closing pane must restore composer focus")
	}

	// 2. 重开分屏（s2 左非焦点、s1 右焦点），点击右屏顶行关闭按钮关闭焦点屏，扶正左屏 s2。
	h.app.Composer.ComposerDraftState.PendingFocus = false
	h.stage.OpenSplit("s1")
	tester.Frame()
	tester.ClickAt(ui.Point{X: 1176, Y: 20})
	tester.Frame()
	if h.stage.IsStageActive() || h.app.Composer.Panes.IsSplit() || h.app.CurrentID != "s2" {
		t.Fatalf("closing focused right pane must promote s2: active=%v split=%v cur=%q",
			h.stage.IsStageActive(), h.app.Composer.Panes.IsSplit(), h.app.CurrentID)
	}
	if !h.app.Composer.ComposerDraftState.PendingFocus {
		t.Fatal("closing focused pane must restore composer focus on surviving session")
	}

	// 3. 删除/归档非焦点屏：自动收起分屏；删除/归档焦点屏：焦点屏置空保留另一屏。
	h.stage.OpenSplit("s1") // s2 left unfocused, s1 right focused
	h.stage.OnSessionArchived("s2", true)
	if h.stage.IsStageActive() || h.app.Composer.Panes.IsSplit() || h.app.CurrentID != "s1" {
		t.Fatalf("archiving unfocused s2 must collapse split keeping s1: active=%v split=%v cur=%q",
			h.stage.IsStageActive(), h.app.Composer.Panes.IsSplit(), h.app.CurrentID)
	}

	h.stage.OpenSplit("s3") // s1 left unfocused, s3 right focused
	h.stage.OnSessionDeleted("s3")
	if !h.stage.IsStageActive() || h.app.Composer.Panes.Active().SessionID != "" || h.stage.Controller().State().OtherSessionID != "s1" {
		t.Fatalf("deleting focused s3 must clear active pane and preserve s1: active=%v paneSess=%q state=%+v",
			h.stage.IsStageActive(), h.app.Composer.Panes.Active().SessionID, h.stage.Controller().State())
	}

	// 4. 模拟宿主 openSession 直接切焦到另一屏（回调 OnPaneFocusChanged）：控制器同步切焦且不双开同会话。
	h.stage.CloseScreen("s1")
	h.app.CurrentID = "s1"
	h.stage.OpenSplit("s2") // s1 left unfocused, s2 right focused
	h.app.CurrentID = "s1"
	h.app.Composer.Panes.SetActive(pane.PrimaryID)
	h.stage.OnPaneFocusChanged("s1")
	if st := h.stage.Controller().State(); !st.Active || st.FocusedSide != pane.SplitSideLeft || st.OtherSessionID != "s2" {
		t.Fatalf("external OnPaneFocusChanged must sync controller cleanly: %+v", st)
	}

	// 5. 关闭分屏开关：优雅收拢回当前激活单屏、注销扩展可见性、多帧渲染零 panic。
	h.stage.SetEnabled(false)
	if h.stage.IsStageActive() || h.app.Composer.Panes.IsSplit() || h.app.CurrentID != "s1" || h.app.Composer.Panes.Primary.SessionID != "s1" {
		t.Fatalf("SetEnabled(false) must collapse to active s1 cleanly: stage=%v split=%v cur=%q primary=%q",
			h.stage.IsStageActive(), h.app.Composer.Panes.IsSplit(), h.app.CurrentID, h.app.Composer.Panes.Primary.SessionID)
	}
	if deskwin.IsSessionHighlightedInSidebar(h.app, "s2") {
		t.Fatal("SetEnabled(false) must unregister extra visibility check for s2")
	}
	tester.Frame()
	if h.stage.BuildStageBody(1200, 640, nil) {
		t.Fatal("disabled stage BuildStageBody must return false")
	}
	assertCleanSignals(t, tester)
}
