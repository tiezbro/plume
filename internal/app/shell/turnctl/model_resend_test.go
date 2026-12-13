// model_resend_test.go 验证切模型重发在选择落盘、旧轮收敛和截断回包间的边界。
package turnctl

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func TestNewSessionPersistsEngineWithFirstModel(t *testing.T) {
	tc, _, a, store, updates, model := newEngineTestHarness(t, newMockEngineRunner())
	view := &state.SessionView{}
	a.Draft = view
	tc.StartTurn(view, "首次使用外部引擎", nil, false, model)
	waitCond(t, updates, "创建会话并完成首轮", func() bool { return view.Id != "" && view.Cancel == nil })
	stored, err := store.Get(context.Background(), view.Id)
	if err != nil || stored.Model != model.Id || stored.HarnessID != model.AgentID {
		t.Fatalf("首轮模型与引擎绑定应一起落盘，model=%q engine=%q err=%v", stored.Model, stored.HarnessID, err)
	}
	a.Models = []state.ComposerModel{{Id: "direct/replacement"}}
	if _, ok := a.ModelForSession(view.Id); ok {
		t.Fatal("首次发轮后移除引擎，不能静默改用其他模型")
	}
}

func TestRevertPreservesNewerSessionFields(t *testing.T) {
	for _, entry := range []string{"普通撤回", "文件预演后仅撤回消息"} {
		t.Run(entry, func(t *testing.T) {
			ctx := context.Background()
			tc, _, a, store, updates, model := newEngineTestHarness(t, newMockEngineRunner())
			s, err := store.Create(ctx)
			if err != nil {
				t.Fatal(err)
			}
			seq, err := store.AppendReturningSeq(ctx, s.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "撤回这条"}}})
			if err != nil {
				t.Fatal(err)
			}
			view := &state.SessionView{Id: s.ID, Messages: []*state.ChatMessage{{Id: 1, Seq: seq, Mine: true, Text: "撤回这条"}}}
			s.MessageCount = 1
			a.Sessions, a.Views[s.ID] = []session.Summary{s}, view
			if entry == "普通撤回" {
				a.MainWindow().Confirms.Revert = &state.RevertConfirmState{SessionID: s.ID, Seq: seq}
				sessionops.ConfirmRevertMessage(a)
			} else {
				a.AgentRuntime.Workflow.RevertModal = &statewf.RevertWithFilesState{SessionID: s.ID, Seq: seq}
				turnhost.ExecuteRevertWithFiles(a, tc.TurnHost, false, nil)
			}
			select {
			case apply := <-updates:
				a.Sessions[0].Title = "后改的标题"
				a.Sessions[0].Model = model.Id
				a.Sessions[0].HarnessID = model.AgentID
				apply()
			case <-time.After(5 * time.Second):
				t.Fatal("等待撤回回包超时")
			}
			got := a.Sessions[0]
			if view.Truncating || got.MessageCount != 0 || got.Title != "后改的标题" || got.Model != model.Id || got.HarnessID != model.AgentID {
				t.Fatalf("撤回应只更新历史字段，count=%d title=%q model=%q engine=%q", got.MessageCount, got.Title, got.Model, got.HarnessID)
			}
		})
	}
}

func TestModelResendPreservesPayloadWhenTargetDisappearsAfterTruncate(t *testing.T) {
	ctx := context.Background()
	tc, _, a, store, updates, model := newEngineTestHarness(t, newMockActionResetEngineRunner())
	s, err := store.CreateWithOptions(ctx, session.CreateOptions{Model: model.Id, HarnessID: model.AgentID})
	if err != nil {
		t.Fatal(err)
	}
	seq, err := store.AppendReturningSeq(ctx, s.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "需要重发"}}})
	if err != nil {
		t.Fatal(err)
	}
	msg := &state.ChatMessage{Id: 1, Mine: true, Seq: seq, Text: "需要重发", FileRefs: []llm.FileAttachment{{Name: "note.txt"}}}
	view := &state.SessionView{Id: s.ID, Messages: []*state.ChatMessage{msg}}
	a.Sessions, a.Views[s.ID] = []session.Summary{s}, view
	tc.ExecuteModelResend(view, &state.PendingModelResend{MsgID: msg.Id, Seq: seq, Text: msg.Text, ModelID: model.Id})
	a.RT.FlushDB()
	a.Models = nil
	drainUpdates(updates)
	a.RT.FlushDB()
	items, err := store.ListQueue(ctx, s.ID)
	if err != nil || len(items) != 1 || len(view.Queue) != 1 || len(view.Messages) != 0 || view.Cancel != nil || view.Truncating {
		t.Fatalf("引擎已移除时应保留待发消息，queued=%d running=%v err=%v", len(items), view.Cancel != nil, err)
	}
	if items[0].Text != msg.Text || len(items[0].FileRefs) != 1 || items[0].FileRefs[0].Name != "note.txt" {
		t.Fatal("待发消息丢失正文或附件")
	}
}

func TestModelResendWaitsForCommittedSelection(t *testing.T) {
	for _, scenario := range []string{"写入回包先到", "旧轮先结束", "用户已另选模型"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			runner := newMockActionResetEngineRunner()
			tc, sc, a, store, updates, old := newEngineTestHarness(t, runner)
			tc.BindSessionSync()
			next := old
			next.Id, next.ModelID = "eng-prov/coder-v2", "coder-v2"
			a.Models = append(a.Models, next)
			s, err := store.CreateWithOptions(ctx, session.CreateOptions{Model: old.Id, HarnessID: old.AgentID})
			if err != nil {
				t.Fatal(err)
			}
			seq, err := store.AppendReturningSeq(ctx, s.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "保留原消息"}}})
			if err != nil {
				t.Fatal(err)
			}
			msg := &state.ChatMessage{Id: 1, Mine: true, Seq: seq, Text: "保留原消息"}
			view := &state.SessionView{Id: s.ID, Messages: []*state.ChatMessage{msg}}
			a.Sessions, a.Views[s.ID] = []session.Summary{s}, view
			if scenario != "用户已另选模型" {
				// 只拒绝模型变更，让错误实现后续的截断仍有机会成功。
				db, err := sqlite.Open(ctx, store.Path(), sqlite.OpenOptions{})
				if err != nil {
					t.Fatal(err)
				}
				_, err = db.Execute(ctx, `CREATE TRIGGER reject_selection BEFORE UPDATE ON sessions
					WHEN NEW.summary LIKE '%coder-v2%' BEGIN SELECT RAISE(ABORT, 'rejected model'); END`)
				_ = db.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			if !sc.SaveSelection(s.ID, session.ModelChange{Model: next.Id, HarnessID: next.AgentID, UpdateHarness: true}) {
				t.Fatal("选择应先入队")
			}
			if scenario == "用户已另选模型" {
				sc.SaveSelection(s.ID, session.ModelChange{Model: old.Id, HarnessID: old.AgentID, UpdateHarness: true})
			}
			if scenario != "旧轮先结束" {
				a.RT.FlushDB()
				drainUpdates(updates)
			}
			tc.ExecuteModelResend(view, &state.PendingModelResend{MsgID: msg.Id, Seq: seq, Text: msg.Text, ModelID: next.Id})
			a.RT.FlushDB()
			drainUpdates(updates)
			a.RT.FlushDB()
			records, err := store.Records(ctx, s.ID)
			if err != nil || len(records) != 1 || len(runner.snapshotClearedIDs()) != 0 || view.Cancel != nil || view.Truncating {
				t.Fatalf("无效选择仍触发截断或重发，records=%d resets=%d running=%v err=%v", len(records), len(runner.snapshotClearedIDs()), view.Cancel != nil, err)
			}
			if len(view.Messages) != 1 || view.Messages[0] != msg || a.Sessions[0].Model != old.Id {
				t.Fatal("旧消息和最后成功提交的模型应保留")
			}
			if scenario != "用户已另选模型" && len(a.PendingToasts) == 0 {
				t.Fatal("模型写入失败应提示用户")
			}
		})
	}
}
