// t1_toast_ownership_test.go 覆盖 #011 T1 主窗与独立会话窗/面板窗 Toast 所有权全场景回归。
package windows

import (
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/desktop/overlays"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

type t1FakePopoutWin struct {
	focused  bool
	closed   bool
	updates  int
	onClosed []func()
}

func (w *t1FakePopoutWin) Focus()              { w.focused = true }
func (w *t1FakePopoutWin) IsFocused() bool     { return w.focused }
func (w *t1FakePopoutWin) Close()              { w.closed = true }
func (w *t1FakePopoutWin) SetAlwaysOnTop(bool) {}
func (w *t1FakePopoutWin) Update(fn func()) {
	w.updates++
	if fn != nil {
		fn()
	}
}
func (w *t1FakePopoutWin) Bounds() mygo.Rectangle                { return mygo.Rectangle{} }
func (w *t1FakePopoutWin) OnClose(func(*mygo.CloseEvent)) func() { return func() {} }
func (w *t1FakePopoutWin) OnClosed(fn func()) func() {
	w.onClosed = append(w.onClosed, fn)
	return func() {}
}

func t1MountMainToastWindow(a *state.App) *ui.Tester {
	tt := ui.NewTester(func() {
		c := ui.Current()
		a.MountPendingToastConsumer(c, nil, &a.PendingToasts, func() bool { return !a.MainWindow().OnboardingOpen })
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
		overlays.BuildToastViewportAt(a, 12)
	}, 640, 320)
	tt.Frame()
	return tt
}

func t1CountToastCards(tt *ui.Tester) int {
	n := 0
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleStatus {
			n++
		}
	}
	return n
}

func TestT1PopoutToastOwnershipLifecycleAllCases(t *testing.T) {
	a := &state.App{
		CurrentID: "sess-a",
		RT:        &state.Runtime{},
	}
	h := &Host{
		SessionPopoutHost: SessionPopoutHost{
			SessionTitleByID: func(string) string { return "会话 A" },
		},
		PanelPopoutMetaHost: PanelPopoutMetaHost{
			PanelTabIcon:         func(statewf.PanelTabRef) *ui.SVG { return icons.Folder },
			PanelTabLabel:        func(statewf.PanelTabRef, locales.Messages) string { return "文件" },
			PanelTabHasGitDialog: func(int) bool { return false },
			BuildSinglePanelTabContent: func(*state.WindowScope, statewf.PanelTabRef, float32) {
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill))
			},
		},
	}
	v := newView(a, h)

	mainTT := t1MountMainToastWindow(a)
	defer mainTT.Close()

	// 场景 1：无副窗聚焦 -> 落入主窗，仅展示 1 次。
	a.PushToast(ui.Toast{Title: "主窗直达提示", Type: "info"})
	mainTT.Frame()
	mainTT.Frame()
	if got := t1CountToastCards(mainTT); got != 1 || !mainTT.HasText("主窗直达提示") {
		t.Fatalf("无副窗聚焦时主窗应展示 1 条提示：count=%d texts=%q", got, mainTT.Texts())
	}
	mainTT.Advance(5 * time.Second)
	mainTT.Frame()

	// 场景 2：挂载前入队（聚焦会话窗尚未执行 view 挂载）-> 挂载后在副窗消费 1 次，主窗 0 条。
	swWin := &t1FakePopoutWin{focused: true}
	sw := &state.SessionPopoutWindow{SessionID: "sess-a", Win: swWin}
	a.SessionWindows = map[string]*state.SessionPopoutWindow{"sess-a": sw}

	preCloseCount := 0
	a.PushToast(ui.Toast{
		ID:      "pre-mount",
		Title:   "挂载前提示",
		Type:    "info",
		OnClose: func() { preCloseCount++ },
	})
	mainTT.Frame()
	if got := t1CountToastCards(mainTT); got != 0 {
		t.Fatalf("挂载前入队给聚焦副窗的提示不得落入主窗：mainCount=%d", got)
	}

	swTT := ui.NewTester(func() { v.buildSessionWindowView(sw) }, 640, 360)
	swTT.Frame()
	swTT.Frame()
	if got := t1CountToastCards(swTT); got != 1 || !swTT.HasText("挂载前提示") {
		t.Fatalf("副窗挂载后应消费挂载前入队的提示：count=%d texts=%q", got, swTT.Texts())
	}
	if got := a.ToastCounts["pre-mount"]; got != 1 {
		t.Fatalf("副窗带 ID 提示应维护 ToastCounts=1，got=%d", got)
	}

	// 场景 3：已挂载投递 + 同 ID 连续更新（同帧更新 + 已展示后更新）。
	var closeCalls1, closeCalls2, closeCalls3 int
	a.PushToast(ui.Toast{ID: "sync-id", Title: "同步 V1", Type: "info", OnClose: func() { closeCalls1++ }})
	a.PushToast(ui.Toast{ID: "sync-id", Title: "同步 V2", Type: "info", OnClose: func() { closeCalls2++ }})
	if len(sw.PendingToasts) != 1 {
		t.Fatalf("副窗同 ID 连续入队应原地合并为 1 条，got=%d", len(sw.PendingToasts))
	}
	if got := a.ToastCounts["sync-id"]; got != 2 {
		t.Fatalf("副窗同 ID 连续入队计数应为 2，got=%d", got)
	}
	swTT.Frame()
	swTT.Frame()
	if !swTT.HasText("同步 V2") || swTT.HasText("同步 V1") {
		t.Fatalf("副窗已挂载投递应展示最新合并文案「同步 V2」：texts=%q", swTT.Texts())
	}
	if got := t1CountToastCards(mainTT); got != 0 {
		t.Fatalf("聚焦副窗已消费提示不得出现在主窗：mainCount=%d", got)
	}
	a.PushToast(ui.Toast{ID: "sync-id", Title: "同步 V3", Type: "info", OnClose: func() { closeCalls3++ }})
	swTT.Frame()
	swTT.Frame()
	if !swTT.HasText("同步 V3") || a.ToastCounts["sync-id"] != 3 {
		t.Fatalf("已展示后同 ID 再次更新应原地刷新文案并累计计数为 3：count=%d texts=%q", a.ToastCounts["sync-id"], swTT.Texts())
	}
	// 到期自动关闭后应清理计数并仅触发最新一条 OnClose。
	swTT.Advance(5 * time.Second)
	swTT.Frame()
	if a.ToastCounts["sync-id"] != 0 || closeCalls3 != 1 || closeCalls1 != 0 || closeCalls2 != 0 {
		t.Fatalf("同 ID 更新后关闭应清零计数并仅调最新回调：count=%d c1=%d c2=%d c3=%d",
			a.ToastCounts["sync-id"], closeCalls1, closeCalls2, closeCalls3)
	}

	// 场景 4：投递后下一帧前立即关窗 -> 未消费项完整回投主窗，计数不翻倍，仅在主窗展示 1 次且回调正常执行 1 次。
	handoffClose := 0
	a.PushToast(ui.Toast{ID: "handoff-id", Title: "关窗回投 V1", Type: "warning"})
	a.PushToast(ui.Toast{ID: "handoff-id", Title: "关窗回投 V2", Type: "warning", OnClose: func() { handoffClose++ }})
	// 尚未推进 swTT 下一帧，立即关闭独立会话窗。
	v.closeSessionWindow("sess-a")
	swTT.Frame() // 即使副窗残余帧运行也不得消费已接管项。
	if got := t1CountToastCards(swTT); got != 0 {
		t.Fatalf("关窗前已被接管的未消费项不得在副窗展示：swCount=%d", got)
	}
	swTT.Close()

	if got := a.ToastCounts["handoff-id"]; got != 2 {
		t.Fatalf("关窗回投主窗不得重复累加同 ID 计数，want=2 got=%d", got)
	}
	mainTT.Frame()
	mainTT.Frame()
	if got := t1CountToastCards(mainTT); got != 1 || !mainTT.HasText("关窗回投 V2") {
		t.Fatalf("回投主窗后应精确展示 1 条「关窗回投 V2」：count=%d texts=%q", got, mainTT.Texts())
	}
	mainTT.Advance(5 * time.Second)
	mainTT.Frame()
	if handoffClose != 1 || a.ToastCounts["handoff-id"] != 0 {
		t.Fatalf("回投主窗展示后正常关闭应触发 1 次回调并清零计数：close=%d count=%d", handoffClose, a.ToastCounts["handoff-id"])
	}

	// 场景 5：独立面板窗挂载后投递 + 投递后下一帧前关窗回投主窗 + 关闭后到达的过期 OnClose 回调被窗口生命周期拦截。
	pwWin := &t1FakePopoutWin{focused: true}
	pw := &PanelPopoutWindow{
		ID:       42,
		WindowID: state.PanelWindowID(42),
		TabRef: statewf.PanelTabRef{
			ID:    1,
			Kind:  string(state.PanelFiles),
			Owner: statewf.PanelOwnerKey{WindowID: state.PanelWindowID(42), SessionID: "sess-a"},
		},
		Win: pwWin,
	}
	h.panelWindows = []*PanelPopoutWindow{pw}
	pwTT := ui.NewTester(func() { v.buildPanelWindowView(pw) }, 640, 360)
	pwTT.Frame()

	staleClose := 0
	if !PushToastToFocusedPanelWindow(a, h, ui.Toast{
		ID:      "stale-panel-toast",
		Title:   "面板旧提示",
		Type:    "info",
		OnClose: func() { staleClose++ },
	}) {
		t.Fatal("获焦面板窗应接管 PushToastToFocusedPanelWindow 路由")
	}
	// 捕获包装后的 OnClose 模拟关窗后迟到的过期回调。
	if len(pw.PendingToasts) != 1 || pw.PendingToasts[0].OnClose == nil {
		t.Fatalf("面板窗入队应带有生命周期包装后的 OnClose：pending=%+v", pw.PendingToasts)
	}
	capturedOnClose := pw.PendingToasts[0].OnClose
	pwTT.Frame()
	pwTT.Frame()
	if !pwTT.HasText("面板旧提示") {
		t.Fatalf("面板窗应展示「面板旧提示」：texts=%q", pwTT.Texts())
	}

	// 再向面板窗投递一条提示并在下一帧消费前立即关闭面板窗，验证完整回投主窗且旧窗口残余帧不消费。
	panelHandoffClose := 0
	if !PushToastToFocusedPanelWindow(a, h, ui.Toast{
		ID:      "panel-handoff",
		Title:   "面板回投主窗",
		Type:    "warning",
		OnClose: func() { panelHandoffClose++ },
	}) {
		t.Fatal("获焦面板窗应接管回投测试提示")
	}
	v.closePanelWindow(pw, true)
	pwTT.Frame()
	if pwTT.HasText("面板回投主窗") {
		t.Fatalf("面板窗关闭后残余帧不得消费已被接管的提示：texts=%q", pwTT.Texts())
	}
	pwTT.Close()

	// 面板窗关闭后迟到的过期 OnClose 回调不得触发旧窗口业务回调。
	capturedOnClose()
	if staleClose != 0 {
		t.Fatalf("关闭面板窗后迟到的过期 OnClose 回调应被拦截，got staleClose=%d", staleClose)
	}
	if a.ToastCounts["stale-panel-toast"] != 0 {
		t.Fatalf("过期回调到达后已孤立计数应清理归零，got=%d", a.ToastCounts["stale-panel-toast"])
	}

	// 主窗仅展示一次回投项，关闭后触发 1 次回调并清零计数。
	mainTT.Frame()
	mainTT.Frame()
	if got := t1CountToastCards(mainTT); got != 1 || !mainTT.HasText("面板回投主窗") {
		t.Fatalf("面板窗关窗回投主窗应精确展示 1 条「面板回投主窗」：count=%d texts=%q", got, mainTT.Texts())
	}
	mainTT.Advance(5 * time.Second)
	mainTT.Frame()
	if panelHandoffClose != 1 || a.ToastCounts["panel-handoff"] != 0 {
		t.Fatalf("面板窗回投项在主窗关闭后应触发 1 次回调并清零计数：close=%d count=%d",
			panelHandoffClose, a.ToastCounts["panel-handoff"])
	}
	// 移除无用 kit 引用检查。
	_ = kit.DomainOverlays
}
