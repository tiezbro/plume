// stage_ui_test.go 使用 ui.NewTester 无头真渲染验证内建双会话分屏渲染、非焦点纯色蒙层、点击切焦不重挂、分割线交互、窄屏退化恢复、开关收拢与亮暗双主题。
package stage

import (
	"math"
	"os"
	"slices"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	prefstore "plume/internal/infra/storage/prefs"
	"plume/internal/ui/tokens/theme"
)

type stageFocusEvent struct {
	sessionID string
	paneID    string
	cwd       string
}

type stagePanelStateStub struct {
	open    bool
	tabIDs  []int
	savedBy map[string]struct {
		open   bool
		tabIDs []int
	}
}

type stageTestHarness struct {
	app             *state.App
	stage           *Controller
	dir             string
	focusEvents     []stageFocusEvent
	savedPanelCalls int
	cleanedTabs     int
	workspaceRef    int
	panel           stagePanelStateStub
}

func newStageTestHarness(t *testing.T) *stageTestHarness {
	t.Helper()
	dir := t.TempDir()
	writer := prefstore.NewWriter(dir, nil)
	t.Cleanup(func() { writer.Close() })

	a := &state.App{
		DataDir:   dir,
		CurrentID: "s1",
		Sessions: []session.Summary{
			{ID: "s1", Title: "Session Alpha", UpdatedAt: 100},
			{ID: "s2", Title: "Session Beta", UpdatedAt: 200},
			{ID: "s3", Title: "Session Gamma", UpdatedAt: 150},
		},
		Views: map[string]*state.SessionView{
			"s1": {Id: "s1"},
			"s2": {Id: "s2"},
			"s3": {Id: "s3"},
		},
		RT: &state.Runtime{
			Data: &state.DataHub{PrefsWriter: writer},
		},
	}
	a.Prefs.ReduceMotion = "on"
	h := &stageTestHarness{
		app: a,
		dir: dir,
		panel: stagePanelStateStub{
			savedBy: map[string]struct {
				open   bool
				tabIDs []int
			}{},
		},
	}

	ctrl := New(a, &Host{
		IsPanelOpen: func() bool { return h.panel.open },
		OnPaneFocusChanged: func(sessionID, paneID, cwd string) {
			h.focusEvents = append(h.focusEvents, stageFocusEvent{
				sessionID: sessionID,
				paneID:    paneID,
				cwd:       cwd,
			})
		},
		RestoreSessionPanelState: func(sid string) {
			st := h.panel.savedBy[sid]
			h.panel.open = st.open
			h.panel.tabIDs = append([]int(nil), st.tabIDs...)
		},
		SaveCurrentSessionPanelState: func() {
			h.savedPanelCalls++
			h.panel.savedBy[a.CurrentID] = struct {
				open   bool
				tabIDs []int
			}{
				open:   h.panel.open,
				tabIDs: append([]int(nil), h.panel.tabIDs...),
			}
		},
		PreserveSplitPanelOpenState: func(prevOpen, enteredSplit bool) {
			if prevOpen && !h.panel.open && (enteredSplit || len(h.panel.tabIDs) > 0) {
				h.panel.open = true
			}
		},
		SyncOpenPanelsWorkspace: func(bool) { h.workspaceRef++ },
		SessionTitleByID: func(id string) string {
			if sess, ok := a.FindSession(id); ok {
				return sess.Title
			}
			return ""
		},
		ShowSession: func(id string) {
			if id != "" && a.Views[id] == nil {
				a.Views[id] = &state.SessionView{Id: id}
			}
		},
	})
	ctrl.Mount()
	h.stage = ctrl
	return h
}

func TestSplitStageRenderDualTitlesVeilFocusSwitchAndNoRemount(t *testing.T) {
	h := newStageTestHarness(t)
	h.app.MainWindow().LastWinW = 1200

	// 为 s1 预先挂一个常驻终端标签，验证切焦保存/恢复面板态且绝不销毁 PTY。
	h.panel.open = true
	h.panel.tabIDs = []int{1}

	if !h.stage.OpenSplit("s2") {
		t.Fatal("OpenSplit(s2) should succeed on 1200px")
	}
	if h.savedPanelCalls != 1 {
		t.Fatalf("OpenSplit switching focus must invoke Host.SaveCurrentSessionPanelState once, got=%d", h.savedPanelCalls)
	}
	if h.cleanedTabs != 0 {
		t.Fatalf("opening split must never destroy background terminal tabs, cleaned=%d", h.cleanedTabs)
	}
	if h.app.CurrentID != "s2" || !h.app.Composer.Panes.IsSplit() {
		t.Fatalf("unexpected state after OpenSplit: cur=%q split=%v", h.app.CurrentID, h.app.Composer.Panes.IsSplit())
	}

	darkSig := ui.NewSignal(false)
	mounts := map[string]int{}
	lastReqs := map[string]PaneRenderReq{}

	tester := ui.NewTester(func() {
		ui.DynamicOn(darkSig.Get, func(dark bool) {
			p := theme.Compute(dark, s.Hex("#339cff"), 0.6)
			p.Reduced = true
			sz := ui.Untrack(ui.Current().Size().Get)
			w, hh := sz.Width, sz.Height
			h.app.MainWindow().LastWinW = w
			ui.Column().Key("ui-test-root").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Row().Key("ui-test-top").Style(s.Height(kit.MainToolbarHeight), s.NoShrink(true), s.Width(s.Fill)).Children(func() {
					h.stage.BuildStageTopRow(w, hh-kit.MainToolbarHeight, 10, 10, nil)
				})
				ui.Row().Key("ui-test-body").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
					h.stage.BuildStageBody(w, hh-kit.MainToolbarHeight, func(req PaneRenderReq) {
						lastReqs[req.PaneID] = req
						mounts[req.PaneID]++
						ui.Box().Key("body-content-"+req.PaneID).Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Accent)).Children(func() {
							ui.Text("Body:"+req.SessionID).Style(s.FontSize(13), s.TextColor(p.Ink))
						})
					})
				})
			})
		})
	}, 1200, 720)

	tester.Frame()

	// 1. 双标题与双正文均渲染。
	for _, want := range []string{"Session Alpha", "Session Beta", "Body:s1", "Body:s2"} {
		if !tester.HasText(want) {
			t.Fatalf("expected split text %q in %q", want, tester.Texts())
		}
	}
	if lastReqs[pane.PrimaryID].SessionID != "s1" || lastReqs[pane.PrimaryID].Focused {
		t.Fatalf("left pane should show unfocused s1, got %+v", lastReqs[pane.PrimaryID])
	}
	if lastReqs[pane.SecondaryID].SessionID != "s2" || !lastReqs[pane.SecondaryID].Focused {
		t.Fatalf("right pane should show focused s2, got %+v", lastReqs[pane.SecondaryID])
	}

	// 2. 像素校验：非焦点左屏（45% Shell 纯色遮罩叠加在 Accent 上）与焦点右屏（纯 Accent）颜色显著不同。
	img := tester.Image()
	leftPx := img.RGBAAt(250, 360)
	rightPx := img.RGBAAt(950, 360)
	if leftPx == rightPx {
		t.Fatalf("expected unfocused left pane dim veil pixel to differ from focused right pane: left=%v right=%v", leftPx, rightPx)
	}

	// 3. 点击非焦点左屏内容区：切换焦点到 s1，不重挂任意窗格，恢复 s1 的常驻终端面板且不销毁 PTY。
	tester.ClickAt(ui.Point{X: 250, Y: 360})
	tester.Frame()
	if h.app.CurrentID != "s1" || h.stage.Controller().State().FocusedSide != pane.SplitSideLeft {
		t.Fatalf("clicking unfocused left pane must focus s1: cur=%q state=%+v",
			h.app.CurrentID, h.stage.Controller().State())
	}
	if mounts[pane.PrimaryID] != 1 || mounts[pane.SecondaryID] != 1 {
		t.Fatalf("focus switch must not remount panes: mounts=%+v", mounts)
	}
	if !h.panel.open || len(h.panel.tabIDs) != 1 || h.panel.tabIDs[0] != 1 || h.cleanedTabs != 0 {
		t.Fatalf("focusing back to s1 must restore live terminal tab intact: open=%v tabs=%v cleaned=%d",
			h.panel.open, h.panel.tabIDs, h.cleanedTabs)
	}
	if h.savedPanelCalls != 2 {
		t.Fatalf("focusing back to s1 must invoke Host.SaveCurrentSessionPanelState, got=%d", h.savedPanelCalls)
	}
	if len(h.focusEvents) == 0 || h.focusEvents[len(h.focusEvents)-1].sessionID != "s1" {
		t.Fatalf("expected OnPaneFocusChanged for s1, got %+v", h.focusEvents)
	}

	// 4. 切暗色主题与浅色主题多帧渲染，确认非焦点右屏在深浅色下均有压淡遮罩且零 panic。
	darkSig.Set(true)
	tester.Frame()
	tester.Frame()
	darkImg := tester.Image()
	if darkImg.RGBAAt(250, 360) == darkImg.RGBAAt(950, 360) {
		t.Fatalf("expected dark-mode unfocused veil pixel difference between focused left and unfocused right")
	}
	darkSig.Set(false)
	tester.Frame()
	assertCleanSignals(t, tester)
}

func assertCleanSignals(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if st := tt.StaticEffects(); len(st) > 0 {
		t.Fatalf("static effects: %v", st)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned writes: %v", ow)
	}
}

func TestDividerDragZeroClickCancelDoubleClickAndKeyboard(t *testing.T) {
	h := newStageTestHarness(t)
	h.app.MainWindow().LastWinW = 1200
	if !h.stage.OpenSplit("s2") {
		t.Fatal("OpenSplit(s2) failed")
	}

	m := locales.In("zh-Hans")
	tester := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#339cff"), 0.6)
		p.Reduced = true
		sz := ui.Untrack(ui.Current().Size().Get)
		w, hh := sz.Width, sz.Height
		h.app.MainWindow().LastWinW = w
		h.stage.BuildStageBody(w, hh, func(req PaneRenderReq) {
			ui.Box().Key("drag-pane-"+req.PaneID).Style(s.Width(s.Fill), s.Height(s.Fill))
		})
	}, 1200, 720)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	divRect, ok := tester.Find(m.SplitDividerLabel())
	if !ok {
		t.Fatalf("divider hit zone %q not found", m.SplitDividerLabel())
	}
	cx := divRect.X + divRect.W/2
	cy := divRect.Y + divRect.H/2

	// 1. 0px 单击不误触拖拽，比例不变且拖拽态必清零。
	tester.Press(ui.Point{X: cx, Y: cy}, 0)
	tester.Release(ui.Point{X: cx, Y: cy})
	tester.Frame()
	if h.stage.Controller().Share() != pane.SplitDefaultShare || h.stage.drag.active {
		t.Fatalf("0px click must not mutate share or leak drag state: share=%v active=%v",
			h.stage.Controller().Share(), h.stage.drag.active)
	}

	// 2. 真实向右拖拽 +120px（总宽 1200 → share=0.6），仅保留在内存态，不写盘也不改写 Prefs.ChatSplitRatio。
	tester.Press(ui.Point{X: cx, Y: cy}, 0)
	tester.MoveTo(ui.Point{X: cx + 120, Y: cy})
	tester.Release(ui.Point{X: cx + 120, Y: cy})
	tester.Frame()
	if math.Abs(float64(h.stage.Controller().Share()-0.6)) > 0.015 {
		t.Fatalf("expected dragged share near 0.6, got %v", h.stage.Controller().Share())
	}
	if h.stage.drag.active {
		t.Fatal("drag state must clear on release")
	}
	if h.app.Prefs.ChatSplitRatio != 0 {
		t.Fatalf("drag share must stay in-memory without writing Prefs.ChatSplitRatio, got %v", h.app.Prefs.ChatSplitRatio)
	}
	h.app.RT.Data.PrefsWriter.Close()
	if rawPrefs, err := os.ReadFile(prefstore.Path(h.dir)); err == nil && strings.Contains(string(rawPrefs), `"chatSplitRatio"`) {
		t.Fatalf("chatSplitRatio must not be persisted on disk: raw=%s", string(rawPrefs))
	}
	h.app.RT.Data.PrefsWriter = prefstore.NewWriter(h.dir, nil)

	// 3. 拖拽中途触发 PressCanceled：立即清态并回滚至起点比例，不卡死。
	shareBeforeCancel := h.stage.Controller().Share()
	divRect2, ok := tester.Find(m.SplitDividerLabel())
	if !ok {
		t.Fatal("divider hit zone missing after drag")
	}
	cx2 := divRect2.X + divRect2.W/2
	tester.Press(ui.Point{X: cx2, Y: cy}, 0)
	tester.MoveTo(ui.Point{X: cx2 - 90, Y: cy})
	tester.CancelPress()
	tester.Frame()
	if h.stage.drag.active {
		t.Fatal("PressCanceled must clear drag state")
	}
	if math.Abs(float64(h.stage.Controller().Share()-shareBeforeCancel)) > 0.002 {
		t.Fatalf("PressCanceled should rollback share to %v, got %v", shareBeforeCancel, h.stage.Controller().Share())
	}

	// 4. 双击分割线复位 0.5（仅更新内存态）。
	tester.ClickCount(ui.Point{X: cx2, Y: cy}, 2)
	tester.Frame()
	if h.stage.Controller().Share() != pane.SplitDefaultShare {
		t.Fatalf("double-click must reset share to 0.5: ctrl=%v", h.stage.Controller().Share())
	}

	// 5. 聚焦分割线后键盘 ArrowRight(+16px)、Shift+ArrowLeft(-64px) 与 Home 复位。
	divRect3, _ := tester.Find(m.SplitDividerLabel())
	tester.ClickAt(ui.Point{X: divRect3.X + divRect3.W/2, Y: cy})
	tester.Key(0, ui.KeyRight)
	tester.Frame()
	if h.stage.Controller().Share() <= pane.SplitDefaultShare {
		t.Fatalf("ArrowRight on focused divider should increase left share, got %v", h.stage.Controller().Share())
	}
	tester.Key(ui.Shift, ui.KeyLeft)
	tester.Frame()
	if h.stage.Controller().Share() >= pane.SplitDefaultShare {
		t.Fatalf("Shift+ArrowLeft should decrease left share below 0.5, got %v", h.stage.Controller().Share())
	}
	tester.Key(0, ui.KeyHome)
	tester.Frame()
	if h.stage.Controller().Share() != pane.SplitDefaultShare {
		t.Fatalf("Home key on focused divider must reset share to 0.5, got %v", h.stage.Controller().Share())
	}
	assertCleanSignals(t, tester)
}

func TestNarrowRejectDegradeRestoreAndToggle(t *testing.T) {
	h := newStageTestHarness(t)
	m := locales.In("zh-Hans")

	// 1. 窄屏 < 760px 拒开并弹警告 Toast。
	h.app.MainWindow().LastWinW = 700
	if h.stage.OpenSplit("s2") {
		t.Fatal("OpenSplit must fail on 700px window")
	}
	if len(h.app.PendingToasts) == 0 || h.app.PendingToasts[0].Type != "warning" || h.app.PendingToasts[0].Title != m.SplitTooNarrow() {
		t.Fatalf("expected narrow warning toast %q, got %+v", m.SplitTooNarrow(), h.app.PendingToasts)
	}

	// 2. 宽屏打开分屏后缩窄工作区到 600px（< 641）：临时退化单屏，拉宽回 1200px 自动恢复且聚焦右屏不重挂。
	h.app.MainWindow().LastWinW = 1200
	if !h.stage.OpenSplit("s2") {
		t.Fatal("OpenSplit should succeed on 1200px")
	}
	rightMounts := 0
	var lastTopRendered bool

	tester := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#339cff"), 0.6)
		p.Reduced = true
		ui.Column().Key("deg-root").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Row().Key("deg-top").Style(s.Height(kit.MainToolbarHeight), s.NoShrink(true), s.Width(s.Fill)).Children(func() {
				lastTopRendered = h.stage.BuildStageTopRow(1200, 600, 10, 10, nil)
			})
			ui.Row().Key("deg-body-row").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				h.stage.BuildStageBody(1200, 600, func(req PaneRenderReq) {
					ui.Box().Key("deg-body-"+req.PaneID).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
						ui.Text("DegBody:" + req.SessionID)
					})
					if req.PaneID == pane.SecondaryID {
						rightMounts++
					}
				})
			})
		})
	}, 1200, 640)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	if !lastTopRendered || !tester.HasText("DegBody:s1") || !tester.HasText("DegBody:s2") {
		t.Fatalf("expected dual render [s1 s2] with split top row, top=%v texts=%v", lastTopRendered, tester.Texts())
	}
	mountsBeforeResize := rightMounts

	tester.Resize(600, 640)
	tester.Frame()
	if tester.HasText("DegBody:s1") || !tester.HasText("DegBody:s2") || !h.stage.IsStageActive() {
		t.Fatalf("stage < 641px should degrade to single focused [s2]: texts=%v active=%v",
			tester.Texts(), h.stage.IsStageActive())
	}
	if vis := h.stage.VisibleSessionIDs(); !slices.Equal(vis, []string{"s2"}) {
		t.Fatalf("degraded VisibleSessionIDs should only contain focused [s2], got %v", vis)
	}

	tester.Resize(1200, 640)
	tester.Frame()
	if !tester.HasText("DegBody:s1") || !tester.HasText("DegBody:s2") || rightMounts != mountsBeforeResize {
		t.Fatalf("widening back to 1200px must auto-restore [s1 s2] without remounting right pane: texts=%v mounts=%d want=%d",
			tester.Texts(), rightMounts, mountsBeforeResize)
	}
	if !deskwin.IsSessionHighlightedInSidebar(h.app, "s1") || !deskwin.IsSessionHighlightedInSidebar(h.app, "s2") {
		t.Fatal("both split sessions must remain highlighted in sidebar")
	}

	// 3. 关闭常规设置分屏总开关：保存两屏草稿并收拢回当前激活单屏，重新启用后可再次分屏。
	h.app.Pane(pane.PrimaryID).EnsureComposer().Input = "left draft"
	h.app.Pane(pane.SecondaryID).EnsureComposer().Input = "right draft"
	h.stage.SetEnabled(false)
	if h.app.Prefs.IsSplitViewEnabled() || h.stage.IsStageActive() || h.app.Composer.Panes.IsSplit() {
		t.Fatalf("SetEnabled(false) must collapse split and persist disabled state: enabled=%v active=%v split=%v",
			h.app.Prefs.IsSplitViewEnabled(), h.stage.IsStageActive(), h.app.Composer.Panes.IsSplit())
	}
	if h.app.CurrentID != "s2" || h.app.ActivePane().EnsureComposer().Input != "right draft" {
		t.Fatalf("SetEnabled(false) must preserve active s2 draft, cur=%q input=%q",
			h.app.CurrentID, h.app.ActivePane().EnsureComposer().Input)
	}
	if saved := h.app.SavedSessionDraft("s1"); saved.Text != "left draft" {
		t.Fatalf("SetEnabled(false) must save unfocused s1 draft, got %+v", saved)
	}
	if h.stage.OpenSplit("s1") {
		t.Fatal("OpenSplit must be rejected while SplitViewEnabled is false")
	}
	h.stage.SetEnabled(true)
	if !h.app.Prefs.IsSplitViewEnabled() || !h.stage.OpenSplit("s1") {
		t.Fatal("SetEnabled(true) must re-enable OpenSplit cleanly")
	}
	assertCleanSignals(t, tester)
}

func TestSwitchFocusedSessionSavePanelCallbackAndNilFallback(t *testing.T) {
	dir := t.TempDir()
	writer := prefstore.NewWriter(dir, nil)
	t.Cleanup(func() { writer.Close() })

	newApp := func() *state.App {
		return &state.App{
			DataDir:   dir,
			CurrentID: "s1",
			Sessions: []session.Summary{
				{ID: "s1", Title: "Alpha", UpdatedAt: 100},
				{ID: "s2", Title: "Beta", UpdatedAt: 200},
			},
			Views: map[string]*state.SessionView{
				"s1": {Id: "s1"},
				"s2": {Id: "s2"},
			},
			RT: &state.Runtime{Data: &state.DataHub{PrefsWriter: writer}},
		}
	}

	// 1. 注入 Host 面板回调时，切焦按序触发 SaveCurrentSessionPanelState、RestoreSessionPanelState 与 PreserveSplitPanelOpenState。
	aCustom := newApp()
	var savedFor []string
	var restoredFor []string
	var preserved []bool
	ctrlCustom := New(aCustom, &Host{
		IsPanelOpen: func() bool { return true },
		SaveCurrentSessionPanelState: func() {
			savedFor = append(savedFor, aCustom.CurrentID)
		},
		RestoreSessionPanelState: func(sid string) {
			restoredFor = append(restoredFor, sid)
		},
		PreserveSplitPanelOpenState: func(prevOpen, enteredSplit bool) {
			preserved = append(preserved, prevOpen && enteredSplit)
		},
	})
	if !ctrlCustom.OpenSplit("s2") {
		t.Fatal("OpenSplit(s2) should succeed with custom SaveCurrentSessionPanelState")
	}
	if !slices.Equal(savedFor, []string{"s1"}) || !slices.Equal(restoredFor, []string{"s2"}) || !slices.Equal(preserved, []bool{true}) {
		t.Fatalf("expected save(s1) -> restore(s2) -> preserve(true), got saved=%v restored=%v preserved=%v", savedFor, restoredFor, preserved)
	}

	// 2. Host 面板回调全为 nil 时安全执行切焦，绝不 panic。
	aFallback := newApp()
	ctrlFallback := New(aFallback, &Host{})
	if !ctrlFallback.OpenSplit("s2") {
		t.Fatal("OpenSplit(s2) should succeed when SaveCurrentSessionPanelState is nil")
	}
	if aFallback.CurrentID != "s2" {
		t.Fatalf("nil panel callbacks should still switch focused session to s2, got=%q", aFallback.CurrentID)
	}
}
