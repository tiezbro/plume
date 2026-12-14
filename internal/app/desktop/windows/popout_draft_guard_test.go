// popout_draft_guard_test.go 验证未编辑独立会话窗关闭不覆写主窗草稿，且编辑同步保留附件与引用。
package windows_test

import (
	"testing"

	deskwin "plume/internal/app/desktop/windows"
	"plume/internal/app/state"
)

func TestSessionPopoutCloseDoesNotClobberMainDraft(t *testing.T) {
	a := &state.App{
		CurrentID:      "s-draft-guard",
		SessionWindows: map[string]*state.SessionPopoutWindow{},
	}
	sid := a.CurrentID
	a.Composer.Input = "主窗口正在写的草稿"
	a.Composer.Attachments = []state.PendingAttachment{{Name: "spec.png"}}
	a.Composer.Quotes = []state.DraftQuote{{Id: "q1", Text: "引用片段"}}

	// 模拟独立窗打开时捕获了旧空文本，且用户并未在独立窗内编辑，随后主窗写了新草稿、独立窗关闭。
	sw := &state.SessionPopoutWindow{
		SessionID:  sid,
		InputDirty: false,
	}
	sw.EnsurePane().Composer.Input = ""
	a.SessionWindows[sid] = sw
	deskwin.CloseSessionWindow(a, sid)
	if a.Composer.Input != "主窗口正在写的草稿" {
		t.Fatalf("未编辑的独立窗关闭不应覆写主窗草稿，实际 %q", a.Composer.Input)
	}

	// 一旦在独立窗确实编辑了文本，同步应保留主窗的附件与引用。
	sw = &state.SessionPopoutWindow{SessionID: sid}
	a.SessionWindows[sid] = sw
	sw.EnsurePane().Composer.Input = "独立窗修改后的草稿"
	sw.InputDirty = true
	deskwin.SyncSessionWindowDraft(a, sw)
	if a.Composer.Input != "独立窗修改后的草稿" {
		t.Fatalf("独立窗编辑应同步到主窗，实际 %q", a.Composer.Input)
	}
	d := a.SavedSessionDraft(sid)
	if len(d.Attachments) != 1 || len(d.Quotes) != 1 {
		t.Fatalf("独立窗同步草稿不应丢失主窗附件或引用：atts=%d quotes=%d", len(d.Attachments), len(d.Quotes))
	}
}
