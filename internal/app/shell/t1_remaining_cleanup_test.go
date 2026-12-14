package shell

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
)

// TestT1ApplyComposerDraftToPopoutNotifiesComposerWhenMainDiffers 验证当主窗显示会话 A、
// 独立会话窗显示会话 B（SyncSessionWindowDraftByID 中 updatedMain == false）时，
// ApplyComposerDraft 仍必须触发 kit.DomainComposer 与 kit.DomainSidebar 通知，确保独立会话窗输入框同步刷新。
func TestT1ApplyComposerDraftToPopoutNotifiesComposerWhenMainDiffers(t *testing.T) {
	h := newHarness(t)
	h.app.Sessions = []session.Summary{
		{ID: "sess-main", Title: "Main Session"},
		{ID: "sess-popout", Title: "Popout Session"},
	}
	h.app.CurrentID = "sess-main"
	h.app.Views["sess-main"] = &state.SessionView{Id: "sess-main"}
	h.app.Views["sess-popout"] = &state.SessionView{Id: "sess-popout"}

	sw := &state.SessionPopoutWindow{
		SessionID: "sess-popout",
		Viewport:  state.TranscriptViewport{QnavHovered: -1},
	}
	cp := sw.EnsurePane()
	h.app.SessionWindows = map[string]*state.SessionPopoutWindow{"sess-popout": sw}
	h.app.Signals.Notify()
	h.settle()

	var composerNotifies, sidebarNotifies int
	popTester := ui.NewTester(func() {
		ui.Text(func() string {
			h.app.Signals.Watch(kit.DomainComposer)
			composerNotifies++
			return cp.Composer.Input
		})
		ui.Text(func() string {
			h.app.Signals.Watch(kit.DomainSidebar)
			sidebarNotifies++
			return h.app.SavedSessionDraft("sess-popout").Text
		})
	}, 360, 100)
	defer popTester.Close()
	popTester.Frame()

	beforeComposer := composerNotifies
	beforeSidebar := sidebarNotifies

	h.app.sessions.ApplyComposerDraft("sess-popout", "draft for popout", false, nil)
	h.applyUntil("等待 ApplyComposerDraft 派发 DomainComposer 通知", func() bool {
		popTester.Frame()
		return composerNotifies > beforeComposer && sidebarNotifies > beforeSidebar
	})
	h.settle()
	popTester.Frame()

	if cp.Composer.Input != "draft for popout" || !cp.Composer.PendingDraftSet || cp.Composer.PendingFocus {
		t.Fatalf("独立会话窗草稿状态未写入：input=%q pendingSet=%v pendingFocus=%v",
			cp.Composer.Input, cp.Composer.PendingDraftSet, cp.Composer.PendingFocus)
	}
	if h.app.SavedSessionDraft("sess-popout").Text != "draft for popout" {
		t.Fatalf("共享草稿池未同步：got=%q", h.app.SavedSessionDraft("sess-popout").Text)
	}
	if composerNotifies <= beforeComposer {
		t.Fatalf("updatedMain==false 时漏发 kit.DomainComposer 通知：%d -> %d", beforeComposer, composerNotifies)
	}
	if sidebarNotifies <= beforeSidebar {
		t.Fatalf("updatedMain==false 时漏发 kit.DomainSidebar 通知：%d -> %d", beforeSidebar, sidebarNotifies)
	}
	if !popTester.HasText("draft for popout") {
		t.Fatalf("独立会话窗订阅视图未原位刷新草稿文本，texts=%v", popTester.Texts())
	}
}
