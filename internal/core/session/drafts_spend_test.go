package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"

	"plume/internal/core/llm"
	"plume/internal/infra/storage/sqlitedb"
)

func waitUntilSession(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.After(timeout)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if cond() {
			return
		}
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatalf("条件在 %v 内未满足", timeout)
		}
	}
}

func TestDraftsAppendOnlyDeltaFlushAndCrashRecovery(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}

	s1, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("Create s1 失败：%v", err)
	}
	sEmpty, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("Create sEmpty 失败：%v", err)
	}
	head := DraftHead{Model: "claude-sonnet-4", Provider: "anthropic"}

	// 1. 首包立即落盘（思考块使用真实生产字段 Thinking）。
	if err := store.UpdateDraft(ctx, s1.ID, head, []llm.Content{
		{Type: "thinking", Thinking: "思考A"},
		{Type: "text", Text: "你好"},
		{Type: "tool_use", ID: "t1", Name: "bash"}, // 未完成工具调用应被草稿忽略
	}); err != nil {
		t.Fatalf("首包 UpdateDraft 失败：%v", err)
	}
	if store.HasPendingDraft(s1.ID) {
		t.Fatalf("首包应立即落盘，不应残留 pending")
	}

	// 2. 后续小增量进入 80ms 批缓冲，等待 80ms 定时器自动落盘，且磁盘仅存增量 delta 而非全量。
	if err := store.UpdateDraft(ctx, s1.ID, head, []llm.Content{
		{Type: "thinking", Thinking: "思考A->B"},
		{Type: "text", Text: "你好，世界"},
	}); err != nil {
		t.Fatalf("第二包 UpdateDraft 失败：%v", err)
	}
	waitUntilSession(t, 2*time.Second, func() bool {
		return !store.HasPendingDraft(s1.ID)
	})

	// 3. 单次增量 >= 8KB 字符应立即同步刷盘，无需等 80ms。
	bigDelta := strings.Repeat("字", DraftBatchChars)
	if err := store.UpdateDraft(ctx, s1.ID, head, []llm.Content{
		{Type: "thinking", Thinking: "思考A->B"},
		{Type: "text", Text: "你好，世界" + bigDelta},
	}); err != nil {
		t.Fatalf("8KB 增量 UpdateDraft 失败：%v", err)
	}
	if store.HasPendingDraft(s1.ID) {
		t.Fatalf("达到 8KB 阈值应立即同步刷盘")
	}

	// 验证磁盘 draft_chunks 中第 1 条 chunk 仅保存增量 "，世界" 而非重复存前缀 "你好"。
	rows, err := store.eng.QueryRowsRO(ctx, "SELECT n, body FROM draft_chunks WHERE session_id = ? ORDER BY n ASC", s1.ID)
	if err != nil {
		t.Fatalf("查询 draft_chunks 失败：%v", err)
	}
	if len(rows.Values) != 3 {
		t.Fatalf("应写入 3 个增量 chunk，got=%d", len(rows.Values))
	}
	chunk1Body, _ := rows.Values[1][1].(string)
	var pcs1 []DraftPiece
	if err := json.Unmarshal([]byte(chunk1Body), &pcs1); err != nil {
		t.Fatalf("解析 chunk1 失败：%v", err)
	}
	foundDelta := false
	for _, p := range pcs1 {
		if p.Type == "text" && p.Text == "，世界" && !p.Reset {
			foundDelta = true
		}
	}
	if !foundDelta {
		t.Fatalf("chunk1 应仅含追加 delta '，世界'，got=%+v", pcs1)
	}

	// 空内容草稿在崩溃恢复时应被直接丢弃，不生成空消息。
	if err := store.UpdateDraft(ctx, sEmpty.ID, head, []llm.Content{{Type: "text", Text: "   "}}); err != nil {
		t.Fatalf("空草稿 UpdateDraft 失败：%v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close 失败：%v", err)
	}

	// 4. 模拟崩溃后重启 Open：s1 恢复为 StopAborted 助手消息，sEmpty 无垃圾消息且 drafts 表已清空。
	reopened, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重启 Open 失败：%v", err)
	}
	defer func() { _ = reopened.Close() }()

	msgs1, err := reopened.Messages(ctx, s1.ID)
	if err != nil {
		t.Fatalf("读取恢复消息失败：%v", err)
	}
	if len(msgs1) != 1 {
		t.Fatalf("重启后应恢复 1 条 StopAborted 助手消息，got=%d", len(msgs1))
	}
	if msgs1[0].StopReason != llm.StopAborted || msgs1[0].Model != "claude-sonnet-4" || msgs1[0].Provider != "anthropic" {
		t.Fatalf("恢复消息头或停止原因不符：%+v", msgs1[0])
	}
	if got := msgs1[0].Text(); got != "你好，世界"+bigDelta {
		t.Fatalf("恢复文本长度不符：want=%d got=%d", len("你好，世界"+bigDelta), len(got))
	}
	if got := msgs1[0].ThinkingText(); got != "思考A->B" {
		t.Fatalf("恢复思考内容（Content.Thinking）不符：got=%q content=%+v", got, msgs1[0].Content)
	}

	msgsEmpty, err := reopened.Messages(ctx, sEmpty.ID)
	if err != nil || len(msgsEmpty) != 0 {
		t.Fatalf("空白草稿重启后不应写入消息，got=%d err=%v", len(msgsEmpty), err)
	}
	remDrafts, err := reopened.eng.QueryRowsRO(ctx, "SELECT COUNT(*) FROM drafts")
	if err != nil || sqlitedb.RowOf(remDrafts.Values[0]).Int(0) != 0 {
		t.Fatalf("恢复后 drafts 表应已清空，rows=%+v err=%v", remDrafts, err)
	}
}

func TestSpendLedger34ColumnsSurvivesDeleteAndTruncate(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "spend.db"))
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	defer func() { _ = store.Close() }()

	s, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("Create 失败：%v", err)
	}
	if err := store.Append(ctx, s.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}); err != nil {
		t.Fatalf("Append 失败：%v", err)
	}

	intPtr := func(v int) *int { return &v }
	i64Ptr := func(v int64) *int64 { return &v }
	f64Ptr := func(v float64) *float64 { return &v }
	cause := MissCauseTools

	hourBase := time.Date(2026, 12, 3, 10, 15, 0, 0, time.UTC).UnixMilli()
	// 写入完整 34 列主请求账本。
	if _, err := store.RecordSpend(ctx, SpendRecord{
		SessionID:     s.ID,
		Timestamp:     hourBase,
		Provider:      "anthropic",
		Model:         "claude-sonnet-4",
		Input:         1200,
		Output:        340,
		CacheRead:     800,
		CacheWrite:    400,
		Cost:          0.025,
		Priced:        true,
		AttemptOutput: 340,
		StreamMS:      i64Ptr(1500),
		FirstTokenMS:  i64Ptr(210),
		DurationMS:    i64Ptr(1800),
		ThinkingMS:    i64Ptr(420),
		Prompt:        intPtr(2400),
		Parts: SpendParts{
			System:         f64Ptr(300.5),
			Instructions:   f64Ptr(120.0),
			Skills:         f64Ptr(80.0),
			ToolDefs:       f64Ptr(500.0),
			User:           f64Ptr(200.0),
			Injected:       f64Ptr(50.0),
			Assistant:      f64Ptr(600.0),
			ToolResults:    f64Ptr(549.5),
			OutputThinking: f64Ptr(110.0),
			OutputReply:    f64Ptr(230.0),
		},
		Turns:      intPtr(2),
		Tools:      intPtr(3),
		ToolErrors: intPtr(1),
		ToolMS:     i64Ptr(950),
		MissTokens: intPtr(2048),
		MissCost:   f64Ptr(0.006),
		MissCause:  &cause,
	}); err != nil {
		t.Fatalf("RecordSpend 主请求失败：%v", err)
	}

	// 写入非会话插件调用（SessionID 为空存 NULL，StreamMS < 100 归 NULL）。
	if _, err := store.RecordSpend(ctx, SpendRecord{
		Timestamp: hourBase + 60_000,
		Provider:  "openai",
		Model:     "gpt-4o-mini",
		Input:     100,
		Output:    20,
		Cost:      0,
		Priced:    false,
		StreamMS:  i64Ptr(50),
	}); err != nil {
		t.Fatalf("RecordSpend 插件调用失败：%v", err)
	}

	// 截断消息与删除会话均不可删除 spend 账本！
	if _, err := store.TruncateFrom(ctx, s.ID, 0); err != nil {
		t.Fatalf("TruncateFrom 失败：%v", err)
	}
	if err := store.Delete(ctx, s.ID); err != nil {
		t.Fatalf("Delete 失败：%v", err)
	}

	all, err := store.QuerySpend(ctx, 0, 0)
	if err != nil {
		t.Fatalf("QuerySpend 失败：%v", err)
	}
	if len(all) != 2 {
		t.Fatalf("删除会话后账本应完整保留 2 条，got=%d", len(all))
	}
	if all[0].MissCause == nil || *all[0].MissCause != MissCauseTools || all[0].Parts.System == nil || *all[0].Parts.System != 300.5 {
		t.Fatalf("34 列可空字段回读不符：%+v", all[0])
	}
	if all[1].SessionID != "" || all[1].StreamMS != nil {
		t.Fatalf("无会话调用应存 NULL 且短流 <100ms 应归 NULL：%+v", all[1])
	}

	buckets, err := store.UsageHourly(ctx, hourBase-1000, hourBase+120_000)
	if err != nil || len(buckets) != 1 || buckets[0].Entries != 2 || buckets[0].Usage.Input != 1300 {
		t.Fatalf("UsageHourly 聚合不符：%+v err=%v", buckets, err)
	}
}

func TestUpgradeFromSchemaV2CreatesVacuumIntoBackupAndWALCheckpoint(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy-v2.db")

	// 手工构造一个 schema v2 数据库。
	raw, err := sqlite.Open(ctx, dbPath, sqlite.OpenOptions{})
	if err != nil {
		t.Fatalf("打开旧库失败：%v", err)
	}
	for _, stmt := range []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA journal_mode = WAL",
		`CREATE TABLE sessions (id TEXT PRIMARY KEY, updated_at INTEGER NOT NULL, summary TEXT NOT NULL, context TEXT)`,
		`CREATE TABLE records (id INTEGER PRIMARY KEY, session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE, seq INTEGER NOT NULL, body TEXT NOT NULL, UNIQUE (session_id, seq))`,
		`CREATE TABLE queue (id TEXT PRIMARY KEY, session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE, seq INTEGER NOT NULL, body TEXT NOT NULL, created_at INTEGER NOT NULL)`,
		`CREATE TABLE media_refs (session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE, media_path TEXT NOT NULL, PRIMARY KEY (session_id, media_path))`,
		`INSERT INTO sessions (id, updated_at, summary) VALUES ('s-old', 1000, '{"id":"s-old","title":"老会话","createdAt":1000,"updatedAt":1000}')`,
		"PRAGMA user_version = 2",
	} {
		if _, err := raw.Query(ctx, stmt); err != nil {
			t.Fatalf("初始化旧库失败：%v", err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("关闭旧库失败：%v", err)
	}

	// Open 升级至 v3：必须自动产出 .v2.bak 热备份，且原库升至 v3 保留数据。
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("升级 Open 失败：%v", err)
	}
	defer func() { _ = store.Close() }()

	ver, err := store.SchemaVersion(ctx)
	if err != nil || ver != CurrentSchemaVersion {
		t.Fatalf("升级后版本应为 %d，got=%d err=%v", CurrentSchemaVersion, ver, err)
	}
	bakPath := dbPath + ".v2.bak"
	if _, err := os.Stat(bakPath); err != nil {
		t.Fatalf("升级前未生成 VACUUM INTO 热备份 %s：%v", bakPath, err)
	}
	bakDB, err := sqlite.Open(ctx, bakPath, sqlite.OpenOptions{})
	if err != nil {
		t.Fatalf("热备份无法独立打开：%v", err)
	}
	bakRows, err := bakDB.Query(ctx, "SELECT id FROM sessions")
	_ = bakDB.Close()
	if err != nil || len(bakRows.Values) != 1 || bakRows.Values[0][0] != "s-old" {
		t.Fatalf("热备份内容不符：%+v err=%v", bakRows, err)
	}

	// 验证 WAL 阈值检查点（以 1KB 测试阈值验证 TRUNCATE 触发）。
	store.eng.SetWALCheckpointThresholdBytes(1024)
	if err := store.Append(ctx, "s-old", llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.Content{{Type: "text", Text: strings.Repeat("x", 4096)}},
	}); err != nil {
		t.Fatalf("写入测试数据失败：%v", err)
	}
	if info, serr := os.Stat(dbPath + "-wal"); serr == nil && info.Size() >= 4096 {
		t.Fatalf("达到 WAL 阈值后应已自动 TRUNCATE，当前 WAL=%d bytes", info.Size())
	}
}

func TestExportSingleAndAllCopyDraftsSpendAndProtectSource(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "main.db")
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	defer func() { _ = store.Close() }()

	s1, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("Create s1 失败：%v", err)
	}
	sDel, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("Create sDel 失败：%v", err)
	}
	if err := store.UpdateDraft(ctx, s1.ID, DraftHead{Model: "gpt-4o", Provider: "openai"}, []llm.Content{{Type: "text", Text: "流式草稿正文"}}); err != nil {
		t.Fatalf("UpdateDraft 失败：%v", err)
	}
	if _, err := store.RecordSpend(ctx, SpendRecord{SessionID: s1.ID, Provider: "openai", Model: "gpt-4o", Input: 50, Output: 10, Cost: 0.01, Priced: true}); err != nil {
		t.Fatalf("RecordSpend s1 失败：%v", err)
	}
	if _, err := store.RecordSpend(ctx, SpendRecord{SessionID: sDel.ID, Provider: "openai", Model: "gpt-4o", Input: 99, Output: 11, Cost: 0.02, Priced: true}); err != nil {
		t.Fatalf("RecordSpend sDel 失败：%v", err)
	}
	if err := store.Delete(ctx, sDel.ID); err != nil {
		t.Fatalf("Delete sDel 失败：%v", err)
	}

	// 1. 禁止覆盖源库及 WAL 辅助文件。
	for _, badDst := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if err := store.ExportAllSQLite(ctx, badDst); !errors.Is(err, ErrExportOverwriteSource) {
			t.Fatalf("导出覆盖源库 %s 必须返回 ErrExportOverwriteSource，got=%v", badDst, err)
		}
		if err := store.ExportSessionSQLite(ctx, s1.ID, badDst); !errors.Is(err, ErrExportOverwriteSource) {
			t.Fatalf("单会话导出覆盖源库 %s 必须返回 ErrExportOverwriteSource，got=%v", badDst, err)
		}
	}

	// 2. 单会话导出必须同步复制 drafts/draft_chunks 与 spend。
	singlePath := filepath.Join(dir, "single.db")
	if err := store.ExportSessionSQLite(ctx, s1.ID, singlePath); err != nil {
		t.Fatalf("ExportSessionSQLite 失败：%v", err)
	}
	rawSingle, err := sqlite.Open(ctx, singlePath, sqlite.OpenOptions{})
	if err != nil {
		t.Fatalf("打开单会话导出库失败：%v", err)
	}
	dCnt, _ := rawSingle.Query(ctx, "SELECT COUNT(*) FROM drafts WHERE session_id = ?", s1.ID)
	cCnt, _ := rawSingle.Query(ctx, "SELECT COUNT(*) FROM draft_chunks WHERE session_id = ?", s1.ID)
	spCnt, _ := rawSingle.Query(ctx, "SELECT COUNT(*) FROM spend WHERE session_id = ?", s1.ID)
	_ = rawSingle.Close()
	if sqlitedb.RowOf(dCnt.Values[0]).Int(0) != 1 || sqlitedb.RowOf(cCnt.Values[0]).Int(0) != 1 || sqlitedb.RowOf(spCnt.Values[0]).Int(0) != 1 {
		t.Fatalf("单会话导出未完整复制 drafts/draft_chunks/spend：d=%v c=%v sp=%v", dCnt.Values, cCnt.Values, spCnt.Values)
	}

	// 3. 全库 VACUUM INTO 导出必须保留活跃草稿与已删会话的 spend 账本。
	fullPath := filepath.Join(dir, "full.db")
	if err := store.ExportAllSQLite(ctx, fullPath); err != nil {
		t.Fatalf("ExportAllSQLite 失败：%v", err)
	}
	fullStore, err := Open(ctx, fullPath)
	if err != nil {
		t.Fatalf("打开全库导出失败：%v", err)
	}
	defer func() { _ = fullStore.Close() }()
	allSpends, err := fullStore.QuerySpend(ctx, 0, 0)
	if err != nil || len(allSpends) != 2 {
		t.Fatalf("全库导出应完整保留含已删会话在内的 2 条 spend，got=%d err=%v", len(allSpends), err)
	}
	recovered, err := fullStore.Messages(ctx, s1.ID)
	if err != nil || len(recovered) != 1 || recovered[0].Text() != "流式草稿正文" {
		t.Fatalf("全库导出的草稿打开后应恢复为 StopAborted 消息：%+v err=%v", recovered, err)
	}
}

func TestDraftsAndSpendConcurrentRace(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "race.db"))
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	defer func() { _ = store.Close() }()

	const workers = 4
	sids := make([]string, workers)
	for i := range workers {
		s, err := store.Create(ctx)
		if err != nil {
			t.Fatalf("Create[%d] 失败：%v", i, err)
		}
		sids[i] = s.ID
	}

	var wg sync.WaitGroup
	errCh := make(chan error, workers*4)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sid := sids[idx]
			var acc strings.Builder
			for step := range 12 {
				fmt.Fprintf(&acc, "chunk-%d ", step)
				if err := store.UpdateDraft(ctx, sid, DraftHead{Model: "m", Provider: "p"}, []llm.Content{{Type: "text", Text: acc.String()}}); err != nil {
					errCh <- err
					return
				}
				if step%4 == 0 {
					if _, err := store.RecordSpend(ctx, SpendRecord{SessionID: sid, Provider: "p", Model: "m", Input: 10, Output: 5}); err != nil {
						errCh <- err
						return
					}
				}
			}
			if err := store.FlushDraft(ctx, sid); err != nil {
				errCh <- err
				return
			}
			if _, err := store.AppendReturningSeq(ctx, sid, llm.Message{
				Role:    llm.RoleAssistant,
				Content: []llm.Content{{Type: "text", Text: acc.String()}},
			}); err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("并发写草稿/账本失败：%v", err)
	}
}

func TestDraftResetNoDuplicationBlockShrinkAndPurgeCleanup(t *testing.T) {
	// 1. P0-2 回归：多块 pending 交错触发某块 Reset，绝不可复制其它无辜块正文。
	base := []DraftPiece{
		{Index: 0, Type: "thinking", Text: "old"},
		{Index: 1, Type: "text", Text: "hello"},
	}
	merged := mergeDraftPieces(base, []DraftPiece{{Index: 0, Type: "thinking", Text: "new", Reset: true}})
	assembled := assembleDraftContent([][]DraftPiece{merged})
	if len(assembled) != 2 || assembled[0].Thinking != "new" || assembled[1].Text != "hello" {
		t.Fatalf("P0-2 回归：重置块导致无辜块损坏：%+v", assembled)
	}

	// 2. P1-1 回归：块数量缩减后崩溃恢复不可残留已移除的旧块。
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "shrink.db")
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	s, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("Create 失败：%v", err)
	}
	if err := store.UpdateDraft(ctx, s.ID, DraftHead{Model: "m"}, []llm.Content{
		{Type: "thinking", Thinking: "t1"},
		{Type: "text", Text: "ghost"},
	}); err != nil {
		t.Fatalf("首包失败：%v", err)
	}
	if err := store.UpdateDraft(ctx, s.ID, DraftHead{Model: "m"}, []llm.Content{
		{Type: "thinking", Thinking: "t1-only"},
	}); err != nil {
		t.Fatalf("缩减块失败：%v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close 失败：%v", err)
	}
	reopened, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重启 Open 失败：%v", err)
	}
	defer func() { _ = reopened.Close() }()
	msgs, err := reopened.Messages(ctx, s.ID)
	if err != nil || len(msgs) != 1 || msgs[0].Text() != "" || msgs[0].ThinkingText() != "t1-only" {
		t.Fatalf("P1-1 回归：块缩减后残留幽灵块：%+v err=%v", msgs, err)
	}

	// 3. P1-3 回归：批量清理归档会话同步清理内存草稿，Close 不应撞外键报错；SessionSpend 不重复拼 provider/。
	sArch, err := reopened.Create(ctx)
	if err != nil {
		t.Fatalf("Create archived 失败：%v", err)
	}
	if _, err := reopened.SetArchived(ctx, sArch.ID, true); err != nil {
		t.Fatalf("SetArchived 失败：%v", err)
	}
	if err := reopened.UpdateDraft(ctx, sArch.ID, DraftHead{Model: "openai/gpt-5"}, []llm.Content{{Type: "text", Text: "pending"}}); err != nil {
		t.Fatalf("UpdateDraft 失败：%v", err)
	}
	if err := reopened.UpdateDraft(ctx, sArch.ID, DraftHead{Model: "openai/gpt-5"}, []llm.Content{{Type: "text", Text: "pending2"}}); err != nil {
		t.Fatalf("UpdateDraft 2 失败：%v", err)
	}
	if _, err := reopened.DeleteAllArchived(ctx); err != nil {
		t.Fatalf("DeleteAllArchived 失败：%v", err)
	}
	if reopened.HasPendingDraft(sArch.ID) {
		t.Fatalf("批量删除归档会话后应已同步清除内存草稿")
	}
	if _, err := reopened.RecordSpend(ctx, SpendRecord{SessionID: s.ID, Provider: "openai", Model: "openai/gpt-5", Input: 10, Output: 5}); err != nil {
		t.Fatalf("RecordSpend 失败：%v", err)
	}
	sum, err := reopened.SessionSpend(ctx, s.ID)
	if err != nil || sum.ByModel["openai/gpt-5"].Input != 10 {
		t.Fatalf("SessionSpend 不应重复拼接 provider/ 前缀：%+v err=%v", sum.ByModel, err)
	}
}

func TestPushSteeredAtomicOrderAndDraftRetryCap(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	sess, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := store.Enqueue(ctx, sess.ID, QueueItem{ID: "n1", Text: "normal-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Enqueue(ctx, sess.ID, QueueItem{ID: "n2", Text: "normal-2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PushSteered(ctx, sess.ID, QueueItem{ID: "s1", Text: "steer-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PushSteered(ctx, sess.ID, QueueItem{ID: "s2", Text: "steer-2"}); err != nil {
		t.Fatal(err)
	}
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.PushSteered(canceledCtx, sess.ID, QueueItem{ID: "s3", Text: "steer-canceled"}); err == nil {
		t.Fatal("expected canceled PushSteered to fail")
	}

	items, err := store.ListQueue(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	gotIDs := make([]string, len(items))
	for i, it := range items {
		gotIDs[i] = it.ID
	}
	wantIDs := []string{"s1", "s2", "n1", "n2"}
	if strings.Join(gotIDs, ",") != strings.Join(wantIDs, ",") {
		t.Fatalf("queue order = %v, want %v", gotIDs, wantIDs)
	}

	// 验证退避间隔单调递增且封顶，超过 DraftMaxFlushRetries 后停止重排 timer。
	if draftRetryDelay(1) != DraftFlushInterval || draftRetryDelay(2) != 2*DraftFlushInterval || draftRetryDelay(10) != DraftMaxRetryBackoff {
		t.Fatalf("unexpected retry delays: %v %v %v", draftRetryDelay(1), draftRetryDelay(2), draftRetryDelay(10))
	}
	d := &sessionDraft{retryCount: DraftMaxFlushRetries}
	store.drafts.mu.Lock()
	store.drafts.entries["cap-sid"] = d
	store.drafts.mu.Unlock()
	store.restorePending("cap-sid", d, []DraftPiece{{Type: "text", Text: "x"}})
	store.drafts.mu.Lock()
	timerAfterCap := d.timer
	retries := d.retryCount
	store.drafts.mu.Unlock()
	if timerAfterCap != nil || retries != DraftMaxFlushRetries+1 {
		t.Fatalf("expected no timer after retry cap: timer=%v retries=%d", timerAfterCap, retries)
	}
}
