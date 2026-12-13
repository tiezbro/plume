// notify_anchor_regression_test.go 回归验证隐藏子会话桌面通知折回父会话、独立插件会话跳过与 CloseTransientPopovers 清理 AnchorPane。
package state

import (
	"testing"

	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
)

func TestResolveDesktopNotifySessionIDAndAnchorCleanup(t *testing.T) {
	a := &App{
		Sessions: []session.Summary{
			{ID: "top-1", Title: "Main"},
			{ID: "sub-1", ParentSessionID: "top-1", Owner: "plume.side-chat"},
			{ID: "top-arch", Title: "Old", Archived: true},
			{ID: "sub-arch", ParentSessionID: "top-arch", Owner: "plume.subagents"},
			{ID: "owned-top", Owner: "plume.internal"},
		},
	}

	if target, ok := a.ResolveDesktopNotifySessionID("sub-1"); !ok || target != "top-1" {
		t.Fatalf("expected hidden child to fold back to top-1, got target=%q ok=%v", target, ok)
	}
	if _, ok := a.ResolveDesktopNotifySessionID("sub-arch"); ok {
		t.Fatal("expected archived parent child notification suppressed")
	}
	if _, ok := a.ResolveDesktopNotifySessionID("owned-top"); ok {
		t.Fatal("expected plugin-owned standalone session notification suppressed")
	}

	cp := pane.NewChatPane("child-99", pane.ModeChild)
	mainWin := a.MainWindow()
	mainWin.SetAnchorPane(cp)
	if mainWin.AnchorPaneID != "child-99" || mainWin.AnchorPaneRef != cp {
		t.Fatalf("SetAnchorPane did not record pane")
	}
	mainWin.CloseTransientPopovers()
	if mainWin.AnchorPaneID != "" || mainWin.AnchorPaneRef != nil {
		t.Fatalf("CloseTransientPopovers must clear AnchorPane, got id=%q ref=%v", mainWin.AnchorPaneID, mainWin.AnchorPaneRef)
	}
}
