// windows_focus_race_test.go 验证 R2-L2-04：
// 弹出窗聚焦状态通过原子态同步，跨线程并发调用 HasFocusedPopoutAtomic 与主线程增删窗口绝不触发 map/slice 竞态。
package windows

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

type racePopoutWin struct {
	mu       sync.Mutex
	focused  bool
	onFocus  []func()
	onBlur   []func()
	onClosed []func()
}

func (w *racePopoutWin) Focus() {
	w.SetFocused(true)
}

func (w *racePopoutWin) SetFocused(v bool) {
	w.mu.Lock()
	w.focused = v
	var cbs []func()
	if v {
		cbs = append(cbs, w.onFocus...)
	} else {
		cbs = append(cbs, w.onBlur...)
	}
	w.mu.Unlock()
	for _, fn := range cbs {
		fn()
	}
}

func (w *racePopoutWin) IsFocused() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.focused
}

func (w *racePopoutWin) Close() {
	w.mu.Lock()
	w.focused = false
	cbs := append([]func(){}, w.onClosed...)
	w.mu.Unlock()
	for _, fn := range cbs {
		fn()
	}
}

func (w *racePopoutWin) SetAlwaysOnTop(bool) {}
func (w *racePopoutWin) Update(fn func()) {
	if fn != nil {
		fn()
	}
}
func (w *racePopoutWin) Bounds() mygo.Rectangle                { return mygo.Rectangle{} }
func (w *racePopoutWin) OnClose(func(*mygo.CloseEvent)) func() { return func() {} }
func (w *racePopoutWin) OnClosed(fn func()) func() {
	w.mu.Lock()
	w.onClosed = append(w.onClosed, fn)
	w.mu.Unlock()
	return func() {}
}
func (w *racePopoutWin) OnFocus(fn func()) func() {
	w.mu.Lock()
	w.onFocus = append(w.onFocus, fn)
	w.mu.Unlock()
	return func() {}
}
func (w *racePopoutWin) OnBlur(fn func()) func() {
	w.mu.Lock()
	w.onBlur = append(w.onBlur, fn)
	w.mu.Unlock()
	return func() {}
}

func TestHasFocusedPopoutAtomic_ConcurrentLifecycleZeroRace(t *testing.T) {
	var createdMu sync.Mutex
	var created []*racePopoutWin

	rt := state.NewRuntime(state.RuntimeOptions{
		Dispatch: func(fn func()) {
			if fn != nil {
				fn()
			}
		},
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	a := &state.App{
		RT:             rt,
		CurrentID:      "s-main",
		SessionWindows: map[string]*state.SessionPopoutWindow{},
		Host: state.HostBridgeState{
			NewPopoutWindow: func(opts mygo.WindowOptions) state.PopoutWindow {
				w := &racePopoutWin{}
				createdMu.Lock()
				created = append(created, w)
				createdMu.Unlock()
				return w
			},
		},
	}
	h := &Host{
		SessionPopoutHost: SessionPopoutHost{
			ShowSession:      func(string) {},
			SessionTitleByID: func(id string) string { return id },
		},
		PanelPopoutMetaHost: PanelPopoutMetaHost{
			DetachPanelTab: func(tabID int, targetWindowID string) (statewf.PanelTabRef, bool) {
				return statewf.PanelTabRef{
					ID:    tabID,
					Kind:  string(state.PanelTerminal),
					Owner: statewf.PanelOwnerKey{WindowID: targetWindowID, SessionID: "s-main"},
				}, true
			},
			PanelTabLabel:             func(statewf.PanelTabRef, locales.Messages) string { return "Tab" },
			PanelTabIcon:              func(statewf.PanelTabRef) *ui.SVG { return icons.Terminal },
			PanelTabNeedsCloseConfirm: func(int) bool { return false },
			ClosePanelTab:             func(int, bool) {},
		},
	}

	// 1. 验证精确的状态同步：打开 -> 获焦 -> 失焦 -> 再次获焦 -> 关闭清空。
	OpenSessionWindow(a, h, "s1")
	if a.HasFocusedPopoutAtomic() {
		t.Fatal("未获焦的新独立会话窗不应报告 HasFocusedPopoutAtomic=true")
	}
	sw1 := a.SessionWindows["s1"].Win.(*racePopoutWin)
	sw1.SetFocused(true)
	sw1.SetFocused(true) // 重复 OnFocus 必须幂等
	if !a.HasFocusedPopoutAtomic() {
		t.Fatal("独立会话窗获焦后 HasFocusedPopoutAtomic 必须返回 true")
	}
	sw1.SetFocused(false)
	if a.HasFocusedPopoutAtomic() {
		t.Fatal("独立会话窗失焦后 HasFocusedPopoutAtomic 必须返回 false")
	}
	sw1.SetFocused(true)
	CloseSessionWindow(a, "s1")
	if a.HasFocusedPopoutAtomic() {
		t.Fatal("关闭聚焦中的独立会话窗后 HasFocusedPopoutAtomic 必须归零返回 false")
	}

	// 2. 验证面板弹出窗获焦/失焦/关闭同步。
	PopoutPanelTab(a, h, 10)
	popWins := PopoutPanelWindows(h)
	if len(popWins) != 1 {
		t.Fatalf("期望 1 个弹出面板窗，got=%d", len(popWins))
	}
	pw1 := popWins[0]
	pwWin := pw1.Win.(*racePopoutWin)
	pwWin.SetFocused(true)
	if !a.HasFocusedPopoutAtomic() {
		t.Fatal("独立面板窗获焦后 HasFocusedPopoutAtomic 必须返回 true")
	}
	ClosePanelWindow(a, h, pw1, true)
	if a.HasFocusedPopoutAtomic() {
		t.Fatal("关闭聚焦中的独立面板窗后 HasFocusedPopoutAtomic 必须归零返回 false")
	}

	// 3. 跨线程并发压力测试：后台高频轮询 HasFocusedPopoutAtomic，主线程持续增删会话窗/面板窗并切焦点。
	stop := make(chan struct{})
	var readers sync.WaitGroup
	for range 4 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_ = a.HasFocusedPopoutAtomic()
				}
			}
		}()
	}

	for i := range 80 {
		sid := fmt.Sprintf("s-conc-%d", i)
		OpenSessionWindow(a, h, sid)
		if sw := a.SessionWindows[sid]; sw != nil {
			sw.Win.(*racePopoutWin).SetFocused(true)
			sw.Win.(*racePopoutWin).SetFocused(false)
		}
		CloseSessionWindow(a, sid)

		tabID := 100 + i
		PopoutPanelTab(a, h, tabID)
		if pw := FindPanelWindowByTabID(h, tabID); pw != nil {
			pw.Win.(*racePopoutWin).SetFocused(true)
			ClosePanelWindow(a, h, pw, true)
		}
	}

	close(stop)
	readers.Wait()
	if a.HasFocusedPopoutAtomic() {
		t.Fatal("所有弹出窗全部关闭后 HasFocusedPopoutAtomic 必须为 false")
	}
}
