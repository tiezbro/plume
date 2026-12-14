// t1_toast_owner_gc_test.go 验证独立弹出窗（会话窗/面板窗）关闭与卸载后 toastOwners.popouts 立即释放零泄漏，并保持过期 OnClose 拦截契约。
package state

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func popoutOwnerEntryCount(a *App) int {
	if a == nil || a.toastOwners == nil {
		return 0
	}
	return len(a.toastOwners.popouts)
}

func pendingTicketEntryCount(a *App) int {
	if a == nil || a.toastOwners == nil {
		return 0
	}
	return len(a.toastOwners.pending)
}

type testPanelToastOwner struct {
	id            int
	closing       bool
	pendingToasts []ui.Toast
}

func enqueueTestPanelOwnerToast(a *App, pw *testPanelToastOwner, t ui.Toast) {
	if pw == nil || pw.closing {
		a.EnqueueToast(t)
		return
	}
	a.enqueueToastInto(&pw.pendingToasts, a.toastOwnerFor(pw), t, nil)
}

func TestT1ToastPopoutOwnerGCReleasesEntriesAcrossAllCloseOrders(t *testing.T) {
	t.Run("先关后卸_会话窗与面板窗均释放且拦截过期OnClose", func(t *testing.T) {
		a := &App{}
		sw := &SessionPopoutWindow{SessionID: "sess-close-first"}
		pw := &testPanelToastOwner{id: 1}

		swClosedFired := 0
		pwClosedFired := 0
		var swCloseFn, pwCloseFn func()

		swTester := ui.NewTester(func() {
			c := ui.Current()
			a.MountPendingToastConsumer(c, sw, &sw.PendingToasts, nil)
		}, 320, 200)
		pwTester := ui.NewTester(func() {
			c := ui.Current()
			a.MountPendingToastConsumer(c, pw, &pw.pendingToasts, nil)
		}, 320, 200)
		swTester.Frame()
		pwTester.Frame()

		// 先投递并消费一条带 OnClose 的 Toast，再入队一条待消费 Toast。
		a.EnqueueSessionWindowToast(sw, ui.Toast{
			ID:      "sw-delivered",
			Title:   "会话已投递",
			OnClose: func() { swClosedFired++ },
		})
		enqueueTestPanelOwnerToast(a, pw, ui.Toast{
			ID:      "pw-delivered",
			Title:   "面板已投递",
			OnClose: func() { pwClosedFired++ },
		})
		swCloseFn = sw.PendingToasts[0].OnClose
		pwCloseFn = pw.pendingToasts[0].OnClose
		swTester.Frame()
		swTester.Frame()
		pwTester.Frame()
		pwTester.Frame()

		if popoutOwnerEntryCount(a) != 2 {
			t.Fatalf("两副窗挂载后应登记 2 条 popouts 所有者，got=%d", popoutOwnerEntryCount(a))
		}

		// 再各入队一条尚未被副窗消费的 Toast，然后先关闭再卸载 UI。
		a.EnqueueSessionWindowToast(sw, ui.Toast{ID: "sw-handoff", Title: "会话待迁移"})
		enqueueTestPanelOwnerToast(a, pw, ui.Toast{ID: "pw-handoff", Title: "面板待迁移"})
		sw.Closing = true
		pw.closing = true
		a.DrainPopoutToasts(sw, &sw.PendingToasts)
		a.DrainPopoutToasts(pw, &pw.pendingToasts)

		// 卸载两副窗后，popouts 表项必须彻底清零，不能残留任何强引用。
		swTester.Close()
		pwTester.Close()
		if got := popoutOwnerEntryCount(a); got != 0 {
			t.Fatalf("先关后卸后 toastOwners.popouts 必须清空防止泄漏，got=%d", got)
		}

		// 已关闭副窗的过期 OnClose 到达时，仍应被拦截且清除对应 ToastCounts。
		swCloseFn()
		pwCloseFn()
		if swClosedFired != 0 || pwClosedFired != 0 {
			t.Fatalf("已关闭副窗的过期 OnClose 不得触发业务回调，got sw=%d pw=%d", swClosedFired, pwClosedFired)
		}
		if a.ToastCounts["sw-delivered"] != 0 || a.ToastCounts["pw-delivered"] != 0 {
			t.Fatalf("过期 OnClose 后对应计数应清理，got=%+v", a.ToastCounts)
		}

		// 待迁移的 2 条 Toast 应完整回投到主窗且不重复累加计数。
		if len(a.PendingToasts) != 2 {
			t.Fatalf("两副窗未消费 Toast 应回投主窗，got=%d", len(a.PendingToasts))
		}
		if a.ToastCounts["sw-handoff"] != 1 || a.ToastCounts["pw-handoff"] != 1 {
			t.Fatalf("回投主窗不得重复累加计数，got=%+v", a.ToastCounts)
		}
	})

	t.Run("先卸后关_会话窗与面板窗均释放且拦截过期OnClose", func(t *testing.T) {
		a := &App{}
		sw := &SessionPopoutWindow{SessionID: "sess-unmount-first"}
		pw := &testPanelToastOwner{id: 2}

		swClosedFired := 0
		pwClosedFired := 0

		swTester := ui.NewTester(func() {
			a.MountPendingToastConsumer(ui.Current(), sw, &sw.PendingToasts, nil)
		}, 320, 200)
		pwTester := ui.NewTester(func() {
			a.MountPendingToastConsumer(ui.Current(), pw, &pw.pendingToasts, nil)
		}, 320, 200)
		swTester.Frame()
		pwTester.Frame()

		a.EnqueueSessionWindowToast(sw, ui.Toast{
			ID:      "sw-uf",
			Title:   "先卸会话提示",
			OnClose: func() { swClosedFired++ },
		})
		enqueueTestPanelOwnerToast(a, pw, ui.Toast{
			ID:      "pw-uf",
			Title:   "先卸面板提示",
			OnClose: func() { pwClosedFired++ },
		})
		swCloseFn := sw.PendingToasts[0].OnClose
		pwCloseFn := pw.pendingToasts[0].OnClose
		swTester.Frame()
		swTester.Frame()
		pwTester.Frame()
		pwTester.Frame()

		// 先卸载 UI，再调关窗 DrainPopoutToasts。
		swTester.Close()
		pwTester.Close()
		sw.Closing = true
		pw.closing = true
		a.DrainPopoutToasts(sw, &sw.PendingToasts)
		a.DrainPopoutToasts(pw, &pw.pendingToasts)

		if got := popoutOwnerEntryCount(a); got != 0 {
			t.Fatalf("先卸后关后 toastOwners.popouts 必须立即清空，got=%d", got)
		}
		if got := pendingTicketEntryCount(a); got != 0 {
			t.Fatalf("先卸后关且无主窗待发时 pending 应为 0，got=%d", got)
		}

		// 过期 OnClose 到达仍被拦截。
		swCloseFn()
		pwCloseFn()
		if swClosedFired != 0 || pwClosedFired != 0 {
			t.Fatalf("先卸后关的副窗过期 OnClose 不得触发业务回调，got sw=%d pw=%d", swClosedFired, pwClosedFired)
		}
	})

	t.Run("未挂载即关_含入队与零入队均不残留表项", func(t *testing.T) {
		a := &App{}
		swQueued := &SessionPopoutWindow{SessionID: "sess-unmounted-queued"}
		pwQueued := &testPanelToastOwner{id: 3}
		swEmpty := &SessionPopoutWindow{SessionID: "sess-unmounted-empty"}
		pwEmpty := &testPanelToastOwner{id: 4}

		// 未挂载前先入队再关闭：回投主窗并删除 popouts 表项。
		handoffFired := 0
		a.EnqueueSessionWindowToast(swQueued, ui.Toast{
			ID:      "uq-s",
			Title:   "未挂载会话提示",
			OnClose: func() { handoffFired++ },
		})
		enqueueTestPanelOwnerToast(a, pwQueued, ui.Toast{
			ID:    "uq-p",
			Title: "未挂载面板提示",
		})
		swQueued.Closing = true
		pwQueued.closing = true
		a.DrainPopoutToasts(swQueued, &swQueued.PendingToasts)
		a.DrainPopoutToasts(pwQueued, &pwQueued.pendingToasts)

		// 从未挂载且从未入队 Toast 直接关闭：不得向 popouts 写入死条目。
		swEmpty.Closing = true
		pwEmpty.closing = true
		a.DrainPopoutToasts(swEmpty, &swEmpty.PendingToasts)
		a.DrainPopoutToasts(pwEmpty, &pwEmpty.pendingToasts)

		if got := popoutOwnerEntryCount(a); got != 0 {
			t.Fatalf("未挂载即关（含入队与零入队）后 toastOwners.popouts 必须为 0，got=%d", got)
		}
		if len(a.PendingToasts) != 2 {
			t.Fatalf("未挂载入队的 2 条 Toast 应完整回投主窗，got=%d", len(a.PendingToasts))
		}

		// 回投到主窗的 Toast 在主窗挂载消费并关闭时，应正常触发原 OnClose 回调。
		mainCloseFn := a.PendingToasts[0].OnClose
		mainTester := ui.NewTester(func() {
			a.MountPendingToastConsumer(ui.Current(), nil, &a.PendingToasts, nil)
		}, 320, 200)
		defer mainTester.Close()
		mainTester.Frame()
		mainTester.Frame()
		mainCloseFn()
		if handoffFired != 1 {
			t.Fatalf("回投主窗的 Toast 过期回调在主窗存活时应执行 1 次，got=%d", handoffFired)
		}
	})
}
