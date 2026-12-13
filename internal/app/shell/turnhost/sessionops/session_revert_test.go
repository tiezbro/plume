// session_revert_test.go 回归验证撤回写库失败时草稿回滚同时核对正文、附件与引用，避免覆盖用户新编辑的附件或引用。
package sessionops

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
)

func TestRollbackRevertedDraftProtectsModifiedAttachmentsAndQuotes(t *testing.T) {
	prev := state.SessionDraft{
		Text:        "old draft",
		Attachments: []state.PendingAttachment{{Id: "prev-a", Name: "prev.png", IsImage: true}},
		Quotes:      []state.DraftQuote{{Id: "prev-q", Text: "prev quote", From: "assistant"}},
	}
	restored := state.SessionDraft{
		Text:        "reverted message",
		Attachments: []state.PendingAttachment{{Id: "rev-a", Name: "rev.png", IsImage: true}},
		Quotes:      []state.DraftQuote{{Id: "prev-q", Text: "prev quote", From: "assistant"}},
	}

	// 1. 当前激活会话：仅附件被用户改过（正文未变）-> 不得回滚覆盖新附件。
	a1 := &state.App{CurrentID: "s1"}
	a1.Composer.Input = restored.Text
	a1.Composer.Attachments = []state.PendingAttachment{{Id: "user-new-a", Name: "new.png", IsImage: true}}
	a1.Composer.Quotes = append([]state.DraftQuote(nil), restored.Quotes...)
	rollbackRevertedDraft(a1, "s1", restored, prev)
	if a1.Composer.Input != restored.Text || len(a1.Composer.Attachments) != 1 || a1.Composer.Attachments[0].Id != "user-new-a" {
		t.Fatalf("用户改过附件后不得被撤回失败回滚覆盖：input=%q atts=%+v", a1.Composer.Input, a1.Composer.Attachments)
	}

	// 2. 当前激活会话：仅引用被用户改过（正文未变）-> 不得回滚覆盖新引用。
	a2 := &state.App{CurrentID: "s1"}
	a2.Composer.Input = restored.Text
	a2.Composer.Attachments = append([]state.PendingAttachment(nil), restored.Attachments...)
	a2.Composer.Quotes = []state.DraftQuote{{Id: "user-new-q", Text: "new quote", From: "user"}}
	rollbackRevertedDraft(a2, "s1", restored, prev)
	if a2.Composer.Input != restored.Text || len(a2.Composer.Quotes) != 1 || a2.Composer.Quotes[0].Id != "user-new-q" {
		t.Fatalf("用户改过引用后不得被撤回失败回滚覆盖：input=%q quotes=%+v", a2.Composer.Input, a2.Composer.Quotes)
	}

	// 3. 当前激活会话：正文、附件、引用均未改 -> 安全回滚至 prev（含 Quotes）。
	a3 := &state.App{CurrentID: "s1"}
	a3.Composer.Input = restored.Text
	a3.Composer.Attachments = append([]state.PendingAttachment(nil), restored.Attachments...)
	a3.Composer.Quotes = append([]state.DraftQuote(nil), restored.Quotes...)
	rollbackRevertedDraft(a3, "s1", restored, prev)
	if a3.Composer.Input != prev.Text || len(a3.Composer.Attachments) != 1 || a3.Composer.Attachments[0].Id != "prev-a" ||
		len(a3.Composer.Quotes) != 1 || a3.Composer.Quotes[0].Id != "prev-q" {
		t.Fatalf("未修改草稿时应完整回滚正文/附件/引用：input=%q atts=%+v quotes=%+v", a3.Composer.Input, a3.Composer.Attachments, a3.Composer.Quotes)
	}

	// 4. 非激活会话：通过 ConfirmRevertMessage 真实触发写库失败（已关闭 store），验证仅附件变更时草稿受保护。
	ctx := context.Background()
	st, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	s2, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close() // 令 TruncateFrom 确定性失败

	uiCh := make(chan func(), 4)
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  t.TempDir(),
		Store:    st,
		Dispatch: func(fn func()) { uiCh <- fn },
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a4 := &state.App{
		RT:        rt,
		CurrentID: "other-active",
		Views: map[string]*state.SessionView{
			s2.ID: {
				Id:       s2.ID,
				Messages: []*state.ChatMessage{{Id: 1, Seq: 0, Mine: true, Text: "msg-to-revert", Done: true}},
			},
		},
	}
	a4.SaveSessionDraft(s2.ID, prev)
	chatSig := a4.Signals.Signal(kit.DomainChat)
	overlaySig := a4.Signals.Signal(kit.DomainOverlays)
	beforeChat, beforeOverlay := chatSig.Peek(), overlaySig.Peek()
	a4.MainWindow().Confirms.Revert = &state.RevertConfirmState{SessionID: s2.ID, Seq: 0, Restore: "msg-to-revert"}
	ConfirmRevertMessage(a4)
	if chatSig.Peek() <= beforeChat || overlaySig.Peek() <= beforeOverlay {
		t.Fatalf("ConfirmRevertMessage 应触发 Chat/Overlays 信号更新: chat=%d->%d overlay=%d->%d", beforeChat, chatSig.Peek(), beforeOverlay, overlaySig.Peek())
	}

	// 在异步写库失败回流前，用户修改了 s2 的草稿引用（正文仍为 msg-to-revert）。
	d := a4.SavedSessionDraft(s2.ID)
	d.Quotes = []state.DraftQuote{{Id: "edited-q", Text: "fresh quote", From: "user"}}
	a4.SaveSessionDraft(s2.ID, d)

	select {
	case apply := <-uiCh:
		apply()
	case <-time.After(3 * time.Second):
		t.Fatal("等待撤回失败回流超时")
	}
	if len(a4.SavedSessionDraft(s2.ID).Quotes) != 1 || a4.SavedSessionDraft(s2.ID).Quotes[0].Id != "edited-q" {
		t.Fatalf("非激活会话撤回失败时不得覆盖已修改的引用：got=%+v", a4.SavedSessionDraft(s2.ID))
	}
}

func TestRollbackRevertedDraftQuoteComparisonContracts(t *testing.T) {
	q1 := state.DraftQuote{Id: "q-1", Text: "quote 1", From: "assistant"}
	q2 := state.DraftQuote{Id: "q-2", Text: "quote 2", From: "user"}
	prev := state.SessionDraft{Text: "prev-text", Quotes: []state.DraftQuote{q1}}

	// 1. nil 与空切片等价：允许安全回滚到 prev。
	aNil := &state.App{CurrentID: "s1"}
	aNil.Composer.Input = "restored"
	aNil.Composer.Quotes = []state.DraftQuote{}
	rollbackRevertedDraft(aNil, "s1", state.SessionDraft{Text: "restored", Quotes: nil}, prev)
	if aNil.Composer.Input != prev.Text || !state.DraftQuotesEqual(aNil.Composer.Quotes, prev.Quotes) {
		t.Fatalf("nil 与空 Quotes 等价时应回滚到 prev：input=%q quotes=%+v", aNil.Composer.Input, aNil.Composer.Quotes)
	}

	// 2. 多元素顺序互换：不得回滚覆盖。
	restoredMulti := state.SessionDraft{Text: "restored", Quotes: []state.DraftQuote{q1, q2}}
	aOrder := &state.App{CurrentID: "s1"}
	aOrder.Composer.Input = restoredMulti.Text
	aOrder.Composer.Quotes = []state.DraftQuote{q2, q1}
	rollbackRevertedDraft(aOrder, "s1", restoredMulti, prev)
	if aOrder.Composer.Input != restoredMulti.Text || aOrder.Composer.Quotes[0].Id != q2.Id {
		t.Fatalf("多元素引用顺序变化后不得被回滚覆盖：input=%q quotes=%+v", aOrder.Composer.Input, aOrder.Composer.Quotes)
	}

	// 3. 非激活会话：仅 From 字段改变 -> 不得回滚覆盖；仅瞬态 PendingInsert 改变 -> 安全回滚。
	aFrom := &state.App{
		CurrentID: "other",
	}
	aFrom.SaveSessionDraft("s2", state.SessionDraft{Text: restoredMulti.Text, Quotes: []state.DraftQuote{{Id: q1.Id, Text: q1.Text, From: "user"}, q2}})
	rollbackRevertedDraft(aFrom, "s2", restoredMulti, prev)
	if aFrom.SavedSessionDraft("s2").Text != restoredMulti.Text || aFrom.SavedSessionDraft("s2").Quotes[0].From != "user" {
		t.Fatalf("非激活会话仅 From 变更时不得被回滚覆盖：got=%+v", aFrom.SavedSessionDraft("s2"))
	}

	aTransient := &state.App{
		CurrentID: "other",
	}
	aTransient.SaveSessionDraft("s2", state.SessionDraft{Text: restoredMulti.Text, Quotes: []state.DraftQuote{{Id: q1.Id, Text: q1.Text, From: q1.From, PendingInsert: true}, q2}})
	rollbackRevertedDraft(aTransient, "s2", restoredMulti, prev)
	if aTransient.SavedSessionDraft("s2").Text != prev.Text || !state.DraftQuotesEqual(aTransient.SavedSessionDraft("s2").Quotes, prev.Quotes) {
		t.Fatalf("非激活会话仅瞬态字段不同时应判定未改动并回滚：got=%+v", aTransient.SavedSessionDraft("s2"))
	}
}
