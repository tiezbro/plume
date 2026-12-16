package session

import (
	"context"
	"path/filepath"
	"testing"

	"plume/internal/core/llm"
	"plume/internal/infra/storage/sqlitedb"
)

func execSessionTriggerSQL(t *testing.T, dbPath, ddl string) {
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

func TestAcceptedPendingSteerIsolationAndInPlaceRecovery(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sum, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// 初始会话：U0(seq=0), A1(seq=1), A2(seq=2)，同时存在一条挂在 seq=1 之后的压缩记录。
	seq0, err := st.AppendReturningSeq(ctx, sum.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "U0"}}, Timestamp: 100})
	if err != nil || seq0 != 0 {
		t.Fatalf("append U0 failed: seq=%d err=%v", seq0, err)
	}
	seq1, err := st.AppendReturningSeq(ctx, sum.ID, llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "A1"}}, Timestamp: 200})
	if err != nil || seq1 != 1 {
		t.Fatalf("append A1 failed: seq=%d err=%v", seq1, err)
	}
	seq2, err := st.AppendReturningSeq(ctx, sum.ID, llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "A2"}}, Timestamp: 300})
	if err != nil || seq2 != 2 {
		t.Fatalf("append A2 failed: seq=%d err=%v", seq2, err)
	}
	if err := st.UpdateContext(ctx, sum.ID, func(cur *ContextRecord) {
		cur.Runs = []CompactionRun{{ID: "cmp-1", Status: "done", AfterSeq: 1, AfterStamp: 200}}
		cur.Compactions = []CompactionEntry{{At: 250, KeptFrom: 1, KeptStamp: 200}}
	}); err != nil {
		t.Fatal(err)
	}

	// 两条插话先后入队：s1 锚点为 seq=0（首段前），s2 锚点为 seq=1（A1 与 A2 之间）；另有一条普通排队项 n1 和未受理插话 u1。
	s1 := QueueItem{ID: "steer-s1", Text: "S1-首段前", Steered: true, CreatedAt: 110}
	s2 := QueueItem{ID: "steer-s2", Text: "S2-回复中途", Steered: true, CreatedAt: 210}
	u1 := QueueItem{ID: "steer-unaccepted", Text: "未受理插话", Steered: true, CreatedAt: 220}
	n1 := QueueItem{ID: "normal-n1", Text: "普通排队", CreatedAt: 230}

	if _, err := st.PushSteered(ctx, sum.ID, s1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PushSteered(ctx, sum.ID, s2); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PushSteered(ctx, sum.ID, u1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Enqueue(ctx, sum.ID, n1); err != nil {
		t.Fatal(err)
	}

	// 标记 s1 与 s2 为已受理待补存。
	if err := st.MarkQueueItemAccepted(ctx, sum.ID, s1, 0); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkQueueItemAccepted(ctx, sum.ID, s2, 1); err != nil {
		t.Fatal(err)
	}

	// 验证 ListQueue、DemoteSteered、Dequeue 均严格隔离 AcceptedPendingPersist 项。
	visible, err := st.ListQueue(ctx, sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(visible) != 2 || visible[0].ID != u1.ID || visible[1].ID != n1.ID {
		t.Fatalf("ListQueue 应过滤掉已受理待补存项，实际=%+v", visible)
	}
	pending, err := st.ListAcceptedPendingSteers(ctx, sum.ID)
	if err != nil || len(pending) != 2 || pending[0].ID != s1.ID || pending[1].ID != s2.ID {
		t.Fatalf("ListAcceptedPendingSteers 异常: pending=%+v err=%v", pending, err)
	}
	if err := st.DemoteSteered(ctx, sum.ID, false); err != nil {
		t.Fatal(err)
	}
	visibleAfterDemote, err := st.ListQueue(ctx, sum.ID)
	if err != nil || len(visibleAfterDemote) != 2 || visibleAfterDemote[0].Steered {
		t.Fatalf("DemoteSteered 应仅洗白未受理插话项，实际=%+v err=%v", visibleAfterDemote, err)
	}
	pendingAfterDemote, err := st.ListAcceptedPendingSteers(ctx, sum.ID)
	if err != nil || len(pendingAfterDemote) != 2 {
		t.Fatalf("DemoteSteered 不得洗白或丢失待补存项，实际=%+v err=%v", pendingAfterDemote, err)
	}

	// 拦截 records 写入期间运行 ReconcileAcceptedQueue：必须事务回滚，待补存项原样保留。
	execSessionTriggerSQL(t, st.Path(), `
		CREATE TRIGGER block_steer_recover
		BEFORE INSERT ON records
		WHEN NEW.body LIKE '%"steered":true%'
		BEGIN
			SELECT RAISE(ABORT, 'still_readonly');
		END;
	`)
	failRes, failErr := st.ReconcileAcceptedQueue(ctx, sum.ID)
	if failErr == nil || failRes.Pending != 2 || failRes.Recovered != 0 {
		t.Fatalf("写入仍被拦截时应报错并保留 2 条 Pending，got res=%+v err=%v", failRes, failErr)
	}
	recsStill, err := st.Records(ctx, sum.ID)
	if err != nil || len(recsStill) != 3 || recsStill[0].Seq != 0 || recsStill[1].Seq != 1 || recsStill[2].Seq != 2 {
		t.Fatalf("补存失败事务回滚后原 records 序号不应受损，got=%+v err=%v", recsStill, err)
	}

	// 恢复写入并执行 ReconcileAcceptedQueue：两条混合锚点插话必须按 [U0, S1, A1, S2, A2] 原位插入，且压缩边界同步顺延。
	execSessionTriggerSQL(t, st.Path(), `DROP TRIGGER block_steer_recover;`)
	okRes, err := st.ReconcileAcceptedQueue(ctx, sum.ID)
	if err != nil || okRes.Recovered != 2 || okRes.Pending != 0 {
		t.Fatalf("恢复写入后应补存 2 条，got res=%+v err=%v", okRes, err)
	}

	recs, err := st.Records(ctx, sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantTexts := []string{"U0", "S1-首段前", "A1", "S2-回复中途", "A2"}
	if len(recs) != len(wantTexts) {
		t.Fatalf("补存后消息条数错误: want=%d got=%d recs=%+v", len(wantTexts), len(recs), recs)
	}
	for i, want := range wantTexts {
		if recs[i].Seq != i || recs[i].Message.Text() != want {
			t.Fatalf("第 %d 条位置或文本错误: want=(seq=%d text=%q) got=(seq=%d text=%q)", i, i, want, recs[i].Seq, recs[i].Message.Text())
		}
	}
	if recs[1].ClientID != s1.ID || !recs[1].Message.Steered || recs[3].ClientID != s2.ID || !recs[3].Message.Steered {
		t.Fatalf("补存记录应保留 ClientID 与 Steered 标记: r1=%+v r3=%+v", recs[1], recs[3])
	}
	ctxRec, err := st.Context(ctx, sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	// A1 从 seq=1 顺延为 seq=2，索引从 1 顺延为 2。
	if len(ctxRec.Runs) != 1 || ctxRec.Runs[0].AfterSeq != 2 {
		t.Fatalf("原位插在 seq=1 之前后，CompactionRun.AfterSeq 应顺延为 2，got=%+v", ctxRec.Runs)
	}
	if len(ctxRec.Compactions) != 1 || ctxRec.Compactions[0].KeptFrom != 2 {
		t.Fatalf("原位插在 idx=1 之前后，CompactionEntry.KeptFrom 应顺延为 2，got=%+v", ctxRec.Compactions)
	}

	// 普通队列项仍可通过 Dequeue 正常顺序弹出，不受影响。
	deq1, ok1, err := st.Dequeue(ctx, sum.ID)
	if err != nil || !ok1 || deq1.ID != u1.ID {
		t.Fatalf("Dequeue 第 1 项应为 u1，got=(%+v, %v, %v)", deq1, ok1, err)
	}
	deq2, ok2, err := st.Dequeue(ctx, sum.ID)
	if err != nil || !ok2 || deq2.ID != n1.ID {
		t.Fatalf("Dequeue 第 2 项应为 n1，got=(%+v, %v, %v)", deq2, ok2, err)
	}
}

func TestUnsteerAllPrunesAlreadyPersistedQueueItems(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sum, err := st.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// 模拟消息已保存（带 ClientID），但 queue 里的同名项因删队列失败而残留，同时还存在一条未受理的普通插话。
	persistedItem := QueueItem{ID: "q-saved-1", Text: "已落盘插话", Steered: true}
	unacceptedItem := QueueItem{ID: "q-unaccepted-2", Text: "未受理插话", Steered: true}
	if _, err := st.PushSteered(ctx, sum.ID, persistedItem); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PushSteered(ctx, sum.ID, unacceptedItem); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendRecord(ctx, sum.ID, Record{
		ClientID: persistedItem.ID,
		Message:  llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: persistedItem.Text}}, Steered: true},
	}); err != nil {
		t.Fatal(err)
	}

	if err := st.UnsteerAll(ctx); err != nil {
		t.Fatalf("UnsteerAll 失败: %v", err)
	}
	rows, err := st.ListQueue(ctx, sum.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != unacceptedItem.ID || rows[0].Steered {
		t.Fatalf("UnsteerAll 应清理已落盘残留项并仅洗白未受理插话，实际=%+v", rows)
	}
}
