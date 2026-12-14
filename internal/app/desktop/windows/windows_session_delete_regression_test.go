// windows_session_delete_regression_test.go 验证侧栏删除脏副窗时丢弃草稿，普通关闭与归档继续保存输入。
package windows

import (
	"testing"

	"github.com/egoist/mygo"

	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
)

func TestSidebarDeleteDiscardsDirtyPopoutBeforeClosing(t *testing.T) {
	const sid = "delete-dirty-popout"
	a := &state.App{
		CurrentID: sid,
		Sessions:  []session.Summary{{ID: sid}},
	}
	a.SaveSessionDraft(sid, state.SessionDraft{Text: "旧快照"})
	win := &racePopoutWin{}
	a.Host.NewPopoutWindow = func(mygo.WindowOptions) state.PopoutWindow { return win }
	h := &Host{SessionPopoutHost: SessionPopoutHost{
		ShowSession:      func(string) {},
		SessionTitleByID: func(string) string { return "会话" },
	}}
	OpenSessionWindow(a, h, sid)
	sw := a.SessionWindows[sid]
	sw.EnsurePane().Composer.Input = "副窗尚未提交的输入"
	sw.Pane.Composer.Attachments = []state.PendingAttachment{{Id: "att-deleted", MediaPath: "deleted.png"}}
	sw.Pane.Composer.Quotes = []state.DraftQuote{{Id: "q-deleted", Text: "待删引用"}}
	sw.InputDirty = true
	a.Composer.Input = "主窗现有输入"
	composerVersion := a.Signals.Signal(kit.DomainComposer).Peek()
	closed := 0
	win.OnClosed(func() { closed++ })
	sidebarHost := &sidebarsess.Host{
		OnSessionArchivedOrDeleted: func(id string, deleted, wasArchived bool) {
			OnSessionArchivedOrDeleted(a, h, id, deleted, wasArchived)
		},
	}

	sidebarsess.DeleteSession(a, sidebarHost, sid)
	if a.SavedSessionDraft(sid).HasContent() {
		t.Error("侧栏删除会话后，关闭脏副窗重新保存了已删草稿")
	}
	if a.Composer.Input != "主窗现有输入" || a.Composer.PendingDraftSet || len(a.Composer.Attachments) != 0 || len(a.Composer.Quotes) != 0 {
		t.Errorf("删除副窗不应把脏草稿同步到同会话主窗，实际正文=%q pending=%v 附件=%d 引用=%d", a.Composer.Input, a.Composer.PendingDraftSet, len(a.Composer.Attachments), len(a.Composer.Quotes))
	}
	if got := a.Signals.Signal(kit.DomainComposer).Peek(); got != composerVersion {
		t.Errorf("删除副窗不应唤醒其它输入框同步脏稿，版本从 %d 变为 %d", composerVersion, got)
	}
	if closed != 1 || !sw.Closing || a.SessionWindows[sid] != nil {
		t.Errorf("删除后副窗应关闭且移出登记表，closed=%d closing=%v window=%v", closed, sw.Closing, a.SessionWindows[sid])
	}

	// 原窗口的在途同步回调仍可能持有 sw，关闭后也不能再次保存或广播草稿。
	SyncSessionWindowDraft(a, sw)
	if a.SavedSessionDraft(sid).HasContent() {
		t.Error("关闭窗口的在途同步回调重新创建了已删草稿")
	}
	if got := a.Signals.Signal(kit.DomainComposer).Peek(); got != composerVersion {
		t.Errorf("关闭窗口的在途回调仍发出了输入通知，版本=%d", got)
	}
}

func TestSessionPopoutCloseAndArchiveKeepDirtyDraft(t *testing.T) {
	for _, action := range []string{"close", "native-close", "archive"} {
		t.Run(action, func(t *testing.T) {
			const sid = "keep-dirty-popout"
			a := &state.App{CurrentID: "other-session", Sessions: []session.Summary{{ID: sid}}}
			win := &racePopoutWin{}
			a.Host.NewPopoutWindow = func(mygo.WindowOptions) state.PopoutWindow { return win }
			h := &Host{SessionPopoutHost: SessionPopoutHost{
				ShowSession:      func(string) {},
				SessionTitleByID: func(string) string { return "会话" },
			}}
			OpenSessionWindow(a, h, sid)
			sw := a.SessionWindows[sid]
			sw.Pane.Composer.Input = "保留未发送输入"
			sw.Pane.Composer.Attachments = []state.PendingAttachment{{Id: "att-keep", MediaPath: "keep.png"}}
			sw.Pane.Composer.Quotes = []state.DraftQuote{{Id: "q-keep", Text: "保留引用"}}
			sw.InputDirty = true
			switch action {
			case "close":
				CloseSessionWindow(a, sid)
			case "native-close":
				win.Close()
			case "archive":
				sidebarsess.SetSessionArchived(a, &sidebarsess.Host{
					OnSessionArchivedOrDeleted: func(id string, deleted, wasArchived bool) {
						OnSessionArchivedOrDeleted(a, h, id, deleted, wasArchived)
					},
				}, sid, true)
			}
			d := a.SavedSessionDraft(sid)
			if d.Text != "保留未发送输入" || len(d.Attachments) != 1 || d.Attachments[0].Id != "att-keep" || len(d.Quotes) != 1 || d.Quotes[0].Id != "q-keep" {
				t.Errorf("关闭或归档应保留正文、附件与引用，实际=%+v", d)
			}
			if !sw.Closing || a.SessionWindows[sid] != nil {
				t.Error("关闭或归档后副窗仍在登记表中")
			}
		})
	}
}
