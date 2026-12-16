package engine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/storage/sqlitedb"
)

func execEngineTriggerSQL(t *testing.T, dbPath, ddl string) {
	t.Helper()
	eng, err := sqlitedb.Open(context.Background(), sqlitedb.Config{Path: dbPath})
	if err != nil {
		t.Fatalf("open sqlitedb for trigger failed: %v", err)
	}
	defer func() { _ = eng.Close() }()
	if err := eng.ExecWrite(context.Background(), func(rw *sqlitedb.DB) error {
		_, execErr := rw.Execute(context.Background(), ddl)
		return execErr
	}); err != nil {
		t.Fatalf("execute trigger ddl failed: %v", err)
	}
}

func TestAcceptSteerDistinguishesEngineAcceptAndLocalPersistAndAnchorsAfterToolPair(t *testing.T) {
	ctx := context.Background()
	st, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sum, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	userSeq, err := st.AppendReturningSeq(ctx, sum.ID, llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.Content{{Type: "text", Text: "主任务"}},
	})
	if err != nil || userSeq != 0 {
		t.Fatalf("append initial user message failed: seq=%d err=%v", userSeq, err)
	}

	var steeredCallbacks []int
	acc := NewTurnAcc(TurnAccConfig{
		Store:             st,
		TurnID:            "turn-1",
		SessionID:         sum.ID,
		AgentID:           "ext-agent",
		InitialLastSeq:    userSeq,
		HasInitialLastSeq: true,
		Callbacks: agent.TurnCallbacks{
			OnSteered: func(_ session.QueueItem, seq int) {
				steeredCallbacks = append(steeredCallbacks, seq)
			},
		},
	})

	// 1. 首段回复前写消息失败：应返回 Handled=false、UserSeq=-1、PersistErr!=nil、AnchorAfterSeq=0。
	execEngineTriggerSQL(t, st.Path(), `
		CREATE TRIGGER block_engine_steer
		BEFORE INSERT ON records
		WHEN NEW.body LIKE '%"steered":true%'
		BEGIN
			SELECT RAISE(ABORT, 'disk_err_steer');
		END;
	`)
	preRes := acc.AcceptSteer(ctx, st, sum.ID, session.QueueItem{ID: "q-pre", Text: "首段前插话", Steered: true})
	if preRes.Handled || preRes.UserSeq >= 0 || preRes.PersistErr == nil || preRes.AnchorAfterSeq != 0 {
		t.Fatalf("首段前写败结果异常: %+v", preRes)
	}

	// 2. 产生一段带已结清工具调用的助手输出（AppendRecords 将占用 seq=1 assistant 与 seq=2 tool_result）。
	acc.HandleEvent(ctx, pluginapi.EngineTurnEvent{Kind: "text", Text: "正在检查代码"})
	acc.HandleEvent(ctx, pluginapi.EngineTurnEvent{Kind: "tool_start", ToolCallID: "call-1", ToolName: "read", ToolInput: json.RawMessage(`{"path":"a.go"}`)})
	acc.HandleEvent(ctx, pluginapi.EngineTurnEvent{Kind: "tool_done", ToolCallID: "call-1", ToolName: "read", ToolOutput: "package a"})

	midRes := acc.AcceptSteer(ctx, st, sum.ID, session.QueueItem{ID: "q-mid", Text: "中途插话", Steered: true})
	if !midRes.Handled || midRes.UserSeq >= 0 || midRes.PersistErr == nil || midRes.PostFn == nil {
		t.Fatalf("中途插话写败结果异常: %+v", midRes)
	}
	// 锚点必须落在配对 tool_result（seq=2）之后，绝不能落在 assistant(seq=1) 与 tool_result(seq=2) 之间。
	if midRes.AnchorAfterSeq != 2 {
		t.Fatalf("工具配对落盘后的插话锚点应为 2，got=%d", midRes.AnchorAfterSeq)
	}
	midRes.PostFn()
	if len(steeredCallbacks) != 1 || steeredCallbacks[0] != -1 {
		t.Fatalf("写败时 OnSteered 应收到 seq=-1，got=%+v", steeredCallbacks)
	}

	// 3. 解除触发器后正常插话写入应返回有效 seq 并写入 ClientID。
	execEngineTriggerSQL(t, st.Path(), `DROP TRIGGER block_engine_steer;`)
	okRes := acc.AcceptSteer(ctx, st, sum.ID, session.QueueItem{ID: "q-ok", Text: "正常插话", Steered: true})
	if okRes.PersistErr != nil || okRes.UserSeq != 3 {
		t.Fatalf("恢复写入后插话落盘异常: %+v", okRes)
	}
	recs, err := st.Records(ctx, sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 4 || recs[3].ClientID != "q-ok" || !recs[3].Message.Steered {
		t.Fatalf("正常插话落盘应保留 ClientID 与 Steered 标记: recs=%+v", recs)
	}
}
