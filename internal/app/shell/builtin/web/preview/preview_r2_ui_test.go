// preview_r2_ui_test.go 覆盖 Round 2 交互网页预览 L3 壳层先红后绿回归测试：
// R2-L2-02(静帧激活后 onload 零点击调 OnBridgeSend 被拒、单次真实手势原子一次性消费连发仅第 1 次成功、2s 窗口收紧)、
// R2-L4-01(弹出预览窗存在时 openInRightPanel 复用弹出窗不向主窗 a.Panels.PanelTabs 克隆重复标签)、
// R2-L4-02(独立会话窗对话流交互卡片通过 ToolCardReq.NewWebView / RenderPane+SessionWindows 兜底跨窗重建 chatWV) 与
// R2-L2-07(WindowID 区分共享同一闭包代码指针的跨窗工厂切换)。
package preview

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/preview"
	"plume/internal/ui/tokens/theme"
)

type stubPreviewPopoutWin struct {
	mu          sync.Mutex
	focused     bool
	focusCalls  int
	updateCalls int
	newWVCalls  int
}

func (w *stubPreviewPopoutWin) Focus() {
	w.mu.Lock()
	w.focusCalls++
	w.focused = true
	w.mu.Unlock()
}
func (w *stubPreviewPopoutWin) IsFocused() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.focused
}
func (w *stubPreviewPopoutWin) Close()              {}
func (w *stubPreviewPopoutWin) SetAlwaysOnTop(bool) {}
func (w *stubPreviewPopoutWin) Update(fn func()) {
	w.mu.Lock()
	w.updateCalls++
	w.mu.Unlock()
	if fn != nil {
		fn()
	}
}
func (w *stubPreviewPopoutWin) Bounds() mygo.Rectangle                { return mygo.Rectangle{} }
func (w *stubPreviewPopoutWin) OnClose(func(*mygo.CloseEvent)) func() { return func() {} }
func (w *stubPreviewPopoutWin) OnClosed(func()) func()                { return func() {} }
func (w *stubPreviewPopoutWin) NewWebView(mygo.WebViewOptions) (*mygo.WebView, error) {
	w.mu.Lock()
	w.newWVCalls++
	w.mu.Unlock()
	return nil, nil
}

func TestR2PosterActivationNoGestureAndSingleUseSend(t *testing.T) {
	_, p, sent, _ := newPreviewTestHarness(t)
	snap, err := p.Store().Upsert(domain.Snapshot{
		SessionID:  "sess-p1",
		Title:      "Poster Card",
		SourceKind: domain.SourceHTML,
		HTML:       "<script>plume.send('auto')</script>",
		Published:  true,
		Height:     340,
	})
	if err != nil {
		t.Fatal(err)
	}
	detailsRaw, _ := json.Marshal(domain.CardDetails{SnapshotID: snap.ID, Title: snap.Title, Published: true, Height: 340})
	mZH := locales.In("zh-Hans")
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true

	// 1. 点击静帧激活卡片 -> 严禁授予用户手势，模拟 WebView onload 立即调 OnBridgeSend 必须被拒！
	tester := ui.NewTester(func() {
		p.BuildToolCard(mZH, stateplugins.ToolCardReq{
			PaneID: "main", SessionID: "sess-p1", CallID: "call-poster", ToolName: domain.ToolName,
			Details: detailsRaw, Done: true, Width: 520,
		})
	}, 600, 500)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	if err := tester.Click(mZH.PreviewWebClickToActivate()); err != nil {
		t.Fatalf("failed to click poster activate button: %v", err)
	}
	tester.Frame()
	assertCleanPreviewSignals(t, tester)

	if err := p.OnBridgeSend(snap.ID, "onload-injected-message"); err == nil {
		t.Fatal("OnBridgeSend immediately after poster click activation MUST be rejected")
	}
	if len(*sent) != 0 {
		t.Fatalf("expected 0 messages sent on poster activation onload, got %v", *sent)
	}

	// 2. 活 WebView 内发生 1 次真实用户手势 -> 连发两次 OnBridgeSend 仅第 1 次成功，第 2 次必须被拒。
	p.HostManager().MarkUserGesture(snap.ID)
	if err := p.OnBridgeSend(snap.ID, "first-legit-msg"); err != nil {
		t.Fatalf("first OnBridgeSend after real gesture should succeed, got %v", err)
	}
	if err := p.OnBridgeSend(snap.ID, "second-replayed-msg"); err == nil {
		t.Fatal("second OnBridgeSend reusing single gesture MUST be rejected")
	}
	if len(*sent) != 1 || (*sent)[0] != "first-legit-msg" {
		t.Fatalf("expected exactly 1 message delivered, got %v", *sent)
	}
}

// TestR2PosterKeepsClearCenterAndPlacesBadgeAtBottomRight 覆盖 ISS-11：
// 有静帧海报缓存时，静帧铺满画布不偏位、中心画面零遮挡，且轻量激活胶囊克制停靠在右下角。
func TestR2PosterKeepsClearCenterAndPlacesBadgeAtBottomRight(t *testing.T) {
	_, p, _, _ := newPreviewTestHarness(t)
	snap, err := p.Store().Upsert(domain.Snapshot{
		SessionID:  "sess-poster-corner",
		Title:      "Animation Preview",
		SourceKind: domain.SourceHTML,
		HTML:       "<div>ok</div>",
		Published:  true,
		Height:     300,
	})
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 520, 300))
	for y := 0; y < 300; y++ {
		for x := 0; x < 520; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 30, G: 180, B: 110, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	p.HostManager().StorePoster(snap.ID, pngBuf.Bytes())

	detailsRaw, _ := json.Marshal(domain.CardDetails{SnapshotID: snap.ID, Title: snap.Title, Published: true, Height: 300})
	mZH := locales.In("zh-Hans")
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true

	tester := ui.NewTester(func() {
		p.BuildToolCard(mZH, stateplugins.ToolCardReq{
			PaneID: "main", SessionID: "sess-poster-corner", CallID: "call-poster-corner", ToolName: domain.ToolName,
			Details: detailsRaw, Done: true, Width: 520,
		})
	}, 600, 420)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	assertCleanPreviewSignals(t, tester)

	// 验证卡片画布正中心呈现真实绿色海报像素，未被居中遮罩挡住。
	stageRect, ok := tester.Find(mZH.PreviewWebClickToActivate())
	if !ok || stageRect.W < 400 || stageRect.H < 200 {
		t.Fatalf("未找到静帧画布区域：rect=%+v ok=%v", stageRect, ok)
	}
	cx, cy := int(stageRect.X+stageRect.W/2), int(stageRect.Y+stageRect.H/2)
	centerPix := tester.Image().RGBAAt(cx, cy)
	if !(centerPix.G > 150 && centerPix.R < 60 && centerPix.B < 140) {
		t.Fatalf("有静帧海报时画布中心不应被遮罩挡住，期望呈现绿色海报，got=%+v at (%d,%d)", centerPix, cx, cy)
	}
	// 验证右下角叠放的浅色胶囊存在于画布右下象限。
	badgePix := tester.Image().RGBAAt(int(stageRect.X+stageRect.W-32), int(stageRect.Y+stageRect.H-20))
	if badgePix.R < 150 || badgePix.G < 150 {
		t.Fatalf("右下角应渲染轻量浅色激活胶囊，got=%+v", badgePix)
	}
}

func TestR2PopoutPreviewOpenInRightPanelDoesNotCloneMainTab(t *testing.T) {
	a, p, _, _ := newPreviewTestHarness(t)
	snap, err := p.Store().Upsert(domain.Snapshot{
		SessionID:  "sess-p1",
		Title:      "Updated Popout Preview",
		SourceKind: domain.SourceHTML,
		HTML:       "<div>preview</div>",
		Published:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	popWin := &stubPreviewPopoutWin{focused: false}
	popTab := &state.PanelTab{
		Id:    77,
		Kind:  state.PanelTabKind(domain.PanelKind),
		Title: "Old Title",
	}
	a.Panels.PanelWindows = []*state.PanelPopoutWindow{{
		Id:             2,
		OwnerSessionID: "sess-p1",
		Tab:            popTab,
		Win:            popWin,
	}}
	a.Panels.PanelTabs = nil
	a.Panels.PanelOpen = false

	p.openInRightPanel(snap)

	if len(a.Panels.PanelTabs) != 0 {
		t.Fatalf("openInRightPanel must NOT clone duplicate tab into main a.Panels.PanelTabs when popout exists, got %d", len(a.Panels.PanelTabs))
	}
	if a.Panels.PanelOpen {
		t.Fatal("main a.Panels.PanelOpen must remain false when popout preview window already exists")
	}
	if popTab.Title != "Updated Popout Preview" {
		t.Fatalf("expected popout tab title updated, got %q", popTab.Title)
	}
	popWin.mu.Lock()
	fCalls, uCalls := popWin.focusCalls, popWin.updateCalls
	popWin.mu.Unlock()
	if fCalls != 1 || uCalls != 1 {
		t.Fatalf("expected popout window focused & updated once, focus=%d update=%d", fCalls, uCalls)
	}
}

func makeSharedClosurePreviewFactory(tag string, counter *atomic.Int32) func(mygo.WebViewOptions) *mygo.WebView {
	// 相同代码地址、不同捕获变量的闭包工厂，用于覆盖 R2-L2-07 闭包指针碰撞问题。
	return func(mygo.WebViewOptions) *mygo.WebView {
		_ = tag
		if counter != nil {
			counter.Add(1)
		}
		return nil
	}
}

func TestR2ChatCardCrossWindowRebuildAndSessionPopoutFallback(t *testing.T) {
	a, p, _, _ := newPreviewTestHarness(t)
	var mainCalls, popCalls atomic.Int32
	a.Host.NewWebView = func(mygo.WebViewOptions) (*mygo.WebView, error) {
		mainCalls.Add(1)
		return nil, nil
	}
	snap, err := p.Store().Upsert(domain.Snapshot{
		SessionID:  "sess-p1",
		Title:      "Cross Window Chat Card",
		SourceKind: domain.SourceHTML,
		HTML:       "<div>hello</div>",
		Published:  true,
		Height:     340,
	})
	if err != nil {
		t.Fatal(err)
	}
	detailsRaw, _ := json.Marshal(domain.CardDetails{SnapshotID: snap.ID, Title: snap.Title, Published: true, Height: 340})
	mZH := locales.In("zh-Hans")
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true

	var mu sync.Mutex
	var created []*fakeLiveWV
	p.HostManager().testCreateHandle = func(_ string, _ bool, factory func(mygo.WebViewOptions) (*mygo.WebView, error)) (wvHandle, error) {
		if factory != nil {
			_, _ = factory(mygo.WebViewOptions{})
		}
		fh := &fakeLiveWV{pg: new(mygo.Page)}
		mu.Lock()
		created = append(created, fh)
		mu.Unlock()
		return fh, nil
	}

	// 1. 主窗激活卡片 -> 使用主窗工厂创建 chatWV #1。
	tMain := ui.NewTester(func() {
		p.BuildToolCard(mZH, stateplugins.ToolCardReq{
			PaneID: "main", SessionID: "sess-p1", CallID: "call-xw", ToolName: domain.ToolName,
			Details: detailsRaw, Done: true, Width: 520, Popout: false, WindowID: "main",
		})
	}, 600, 500)
	tMain.SetLocale("zh-Hans")
	tMain.Frame()
	if err := tMain.Click(mZH.PreviewWebClickToActivate()); err != nil {
		t.Fatalf("click activate in main window failed: %v", err)
	}
	tMain.Frame()
	assertCleanPreviewSignals(t, tMain)

	mu.Lock()
	if len(created) != 1 || created[0].IsDestroyed() {
		t.Fatalf("expected 1 live chatWV in main window, got %d", len(created))
	}
	firstWV := created[0]
	mu.Unlock()
	if mainCalls.Load() != 1 {
		t.Fatalf("expected main NewWebView called once, got %d", mainCalls.Load())
	}

	// 2. 切到独立会话窗（通过 ToolCardReq.Popout/WindowID/NewWebView）：销毁旧 chatWV 并用弹出窗工厂重建 chatWV #2。
	popFactory1 := makeSharedClosurePreviewFactory("pop-1", &popCalls)
	tPop := ui.NewTester(func() {
		p.BuildToolCard(mZH, stateplugins.ToolCardReq{
			PaneID: "pop-1", SessionID: "sess-p1", CallID: "call-xw", ToolName: domain.ToolName,
			Details: detailsRaw, Done: true, Width: 520, Popout: true, WindowID: "session-win-1", NewWebView: popFactory1,
		})
	}, 600, 500)
	tPop.SetLocale("zh-Hans")
	tPop.Frame()
	assertCleanPreviewSignals(t, tPop)

	if !firstWV.IsDestroyed() {
		t.Fatal("old main-window chatWV must be destroyed when moving to session popout window")
	}
	if popCalls.Load() != 1 {
		t.Fatalf("expected session popout NewWebView called once, got %d", popCalls.Load())
	}
	mu.Lock()
	secondWV := created[1]
	mu.Unlock()

	// 3. R2-L2-07: 同闭包代码指针、同 Popout=true，仅 WindowID 变为 session-win-2 -> 仍必须识别切换并重建 chatWV #3。
	var popCalls2 atomic.Int32
	popFactory2 := makeSharedClosurePreviewFactory("pop-2", &popCalls2)
	tPop2 := ui.NewTester(func() {
		p.BuildToolCard(mZH, stateplugins.ToolCardReq{
			PaneID: "pop-2", SessionID: "sess-p1", CallID: "call-xw", ToolName: domain.ToolName,
			Details: detailsRaw, Done: true, Width: 520, Popout: true, WindowID: "session-win-2", NewWebView: popFactory2,
		})
	}, 600, 500)
	tPop2.SetLocale("zh-Hans")
	tPop2.Frame()
	assertCleanPreviewSignals(t, tPop2)

	if !secondWV.IsDestroyed() {
		t.Fatal("chatWV must be destroyed when WindowID changes even if closure code pointer matches")
	}
	if popCalls2.Load() != 1 {
		t.Fatalf("expected second popout window factory invoked once, got %d", popCalls2.Load())
	}
	mu.Lock()
	thirdWV := created[2]
	mu.Unlock()

	// 4. R2-L4-02 兜底路径：req.NewWebView == nil 但当前窗口 RenderPane.IsPopout() 且 a.Panels.SessionWindows[sid].Win 非空 -> 兜底使用独立会话窗工厂重建 chatWV #4。
	renderPopWin := &stubPreviewPopoutWin{focused: true}
	popWinRec := &state.SessionPopoutWindow{
		SessionID: "sess-p1",
		Win:       renderPopWin,
	}
	a.Panels.SessionWindows = map[string]*state.SessionPopoutWindow{
		"sess-p1": popWinRec,
	}
	a.MainWindow().RenderPane = popWinRec.EnsurePane()
	tFallback := ui.NewTester(func() {
		p.BuildToolCard(mZH, stateplugins.ToolCardReq{
			PaneID: "pop-fb", SessionID: "sess-p1", CallID: "call-xw", ToolName: domain.ToolName,
			Details: detailsRaw, Done: true, Width: 520,
		})
	}, 600, 500)
	tFallback.SetLocale("zh-Hans")
	tFallback.Frame()
	assertCleanPreviewSignals(t, tFallback)

	if !thirdWV.IsDestroyed() {
		t.Fatal("previous chatWV must be destroyed when switching to session popout fallback window")
	}
	renderPopWin.mu.Lock()
	fbCalls := renderPopWin.newWVCalls
	renderPopWin.mu.Unlock()
	if fbCalls != 1 {
		t.Fatalf("expected session popout Win.NewWebView fallback called once, got %d", fbCalls)
	}
	mu.Lock()
	fourthWV := created[3]
	mu.Unlock()

	// 5. 收回主窗（RenderPane 与 SessionWindows 清空、Popout=false、WindowID="main"）：销毁弹出窗 chatWV 并用主窗工厂重建 chatWV #5。
	a.MainWindow().RenderPane = nil
	a.Panels.SessionWindows = nil
	tBackMain := ui.NewTester(func() {
		p.BuildToolCard(mZH, stateplugins.ToolCardReq{
			PaneID: "main", SessionID: "sess-p1", CallID: "call-xw", ToolName: domain.ToolName,
			Details: detailsRaw, Done: true, Width: 520, Popout: false, WindowID: "main",
		})
	}, 600, 500)
	tBackMain.SetLocale("zh-Hans")
	tBackMain.Frame()
	assertCleanPreviewSignals(t, tBackMain)

	if !fourthWV.IsDestroyed() {
		t.Fatal("popout chatWV must be destroyed when returning to main window")
	}
	if mainCalls.Load() != 2 {
		t.Fatalf("expected main NewWebView invoked again on return, got %d", mainCalls.Load())
	}
}

func TestR2GestureWindow2sAndPanelWindowIDSwitch(t *testing.T) {
	_, p, _, _ := newPreviewTestHarness(t)
	host := p.HostManager()
	t0 := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	// 1. 2s 内首次消费成功，二次复用立即失败。
	host.MarkUserGestureAt("snap-g1", t0)
	if !host.ConsumeRecentUserGesture("snap-g1", t0.Add(1500*time.Millisecond)) {
		t.Fatal("gesture within 2s window should be consumed once")
	}
	if host.ConsumeRecentUserGesture("snap-g1", t0.Add(1600*time.Millisecond)) {
		t.Fatal("gesture must be atomic single-use and fail on second consume")
	}

	// 2. 超过 2s 窗口（2.1s）必须拒绝。
	host.MarkUserGestureAt("snap-g1", t0)
	if host.ConsumeRecentUserGesture("snap-g1", t0.Add(2100*time.Millisecond)) {
		t.Fatal("gesture older than 2s window must be rejected")
	}

	// 3. SyncPanelFactory 用 WindowID 替代闭包代码指针判定同 Popout 切换。
	f1 := makeSharedClosurePreviewFactory("panel-1", nil)
	f2 := makeSharedClosurePreviewFactory("panel-2", nil)
	if host.SyncPanelFactory("sess-p1", true, "panel-win-A", f1, nil) {
		t.Fatal("initial SyncPanelFactory should report changed=false")
	}
	if host.SyncPanelFactory("sess-p1", true, "panel-win-A", f2, nil) {
		t.Fatal("same WindowID must NOT trigger panel factory rebuild")
	}
	if !host.SyncPanelFactory("sess-p1", true, "panel-win-B", f2, nil) {
		t.Fatal("different WindowID with same closure pointer MUST trigger panel factory switch")
	}
}
