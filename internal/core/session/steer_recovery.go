// steer_recovery.go 实现外部引擎已受理插话的恢复依据持久化、跨表幂等去重清理与原位原子补存。
package session

import (
	"cmp"
	"context"
	"encoding/json"
	"strings"
	"time"

	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/infra/storage/sqlitedb"
)

// ReconcileQueueResult 报告单次会话队列对账恢复的补存、清理与仍待补存计数。
type ReconcileQueueResult struct {
	Recovered int
	Pruned    int
	Pending   int
}

// LatestRecordSeq 无锁只读返回会话当前已落盘的最大记录序号；无记录时返回 -1。
func (s *Store) LatestRecordSeq(ctx context.Context, sessionID string) (int, error) {
	if s == nil || sessionID == "" {
		return -1, nil
	}
	row, ok, err := s.eng.QueryRowRO(ctx, "SELECT COALESCE(MAX(seq), -1) FROM records WHERE session_id = ?", sessionID)
	if err != nil {
		return -1, locales.Wrap(locales.SessionErrReadSeq(sessionID, err.Error()), err)
	}
	if !ok {
		return -1, nil
	}
	return row.Int(0), nil
}

// ListAcceptedPendingSteers 无锁只读返回会话内所有已由外部引擎受理但尚未落盘到 records 的插话恢复项。
func (s *Store) ListAcceptedPendingSteers(ctx context.Context, sessionID string) ([]QueueItem, error) {
	rows, err := s.eng.QueryRowsRO(ctx, "SELECT body FROM queue WHERE session_id = ? ORDER BY seq", sessionID)
	if err != nil {
		return nil, locales.Wrap(locales.SessionErrReadQueue(sessionID, err.Error()), err)
	}
	all, err := decodeQueueRows(rows.Values)
	if err != nil {
		return nil, err
	}
	var pending []QueueItem
	for _, it := range all {
		if it.AcceptedPendingPersist {
			pending = append(pending, it)
		}
	}
	return pending, nil
}

// MarkQueueItemAccepted 在外部引擎已受理插话但 records 写盘失败时，将原队列项标记并落盘为待补存恢复依据。
// 若同会话 records 中已存在相同 ClientID，则直接幂等删除残留 queue 行而不再保留待补存项。
func (s *Store) MarkQueueItemAccepted(ctx context.Context, sessionID string, item QueueItem, anchorAfterSeq int) error {
	if s == nil || sessionID == "" || item.ID == "" {
		return nil
	}
	nowMs := time.Now().UnixMilli()
	item.Steered = true
	item.AcceptedPendingPersist = true
	item.AcceptedAnchorSeq = anchorAfterSeq
	item.AcceptedAt = cmp.Or(item.AcceptedAt, nowMs)
	item.CreatedAt = cmp.Or(item.CreatedAt, item.AcceptedAt)
	body, err := json.Marshal(item)
	if err != nil {
		return err
	}
	return s.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		recs, err := recordsOn(ctx, rw, sessionID)
		if err != nil {
			return err
		}
		for _, r := range recs {
			if r.ClientID == item.ID {
				_, delErr := rw.Execute(ctx, "DELETE FROM queue WHERE id = ? AND session_id = ?", item.ID, sessionID)
				return delErr
			}
		}
		rows, err := rw.Query(ctx, "SELECT 1 FROM queue WHERE id = ? AND session_id = ? LIMIT 1", item.ID, sessionID)
		if err != nil {
			return locales.Wrap(locales.SessionErrWriteQueue(err.Error()), err)
		}
		if len(rows.Values) > 0 {
			if _, err := rw.Execute(ctx, "UPDATE queue SET body = ? WHERE id = ? AND session_id = ?", string(body), item.ID, sessionID); err != nil {
				return locales.Wrap(locales.SessionErrWriteQueue(err.Error()), err)
			}
			return nil
		}
		_, err = rw.Execute(ctx, `
			INSERT INTO queue (id, session_id, seq, body, created_at)
			VALUES (?, ?, (SELECT COALESCE(MAX(seq), -1) + 1 FROM queue WHERE session_id = ?), ?, ?)
		`, item.ID, sessionID, sessionID, string(body), item.CreatedAt)
		if err != nil {
			return locales.Wrap(locales.SessionErrWriteQueue(err.Error()), err)
		}
		return nil
	})
}

// ReconcileAcceptedQueue 在单写锁内对账指定会话的 queue 与 records 表：
// 1. 删除 ID 已存在于 records.ClientID 的残留队列项（防止删队列写败后重开复活重发）；
// 2. 将 AcceptedPendingPersist 项按原锚点顺序原子原位插入 records 并同事务移除 queue 恢复项。
func (s *Store) ReconcileAcceptedQueue(ctx context.Context, sessionID string) (ReconcileQueueResult, error) {
	if s == nil || sessionID == "" {
		return ReconcileQueueResult{}, nil
	}
	var res ReconcileQueueResult
	err := s.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		var rErr error
		res, rErr = reconcileAcceptedQueueOn(ctx, rw, sessionID)
		return rErr
	})
	return res, err
}

func reconcileAllAcceptedQueuesOn(ctx context.Context, rw *sqlitedb.DB) error {
	rows, err := rw.Query(ctx, "SELECT DISTINCT session_id FROM queue")
	if err != nil {
		return err
	}
	var firstErr error
	for _, r := range rows.Values {
		sid := sqlitedb.RowOf(r).String(0)
		if sid == "" {
			continue
		}
		if _, rErr := reconcileAcceptedQueueOn(ctx, rw, sid); rErr != nil && firstErr == nil {
			firstErr = rErr
		}
	}
	return firstErr
}

func reconcileAcceptedQueueOn(ctx context.Context, rw *sqlitedb.DB, sessionID string) (ReconcileQueueResult, error) {
	var res ReconcileQueueResult
	qRows, err := rw.Query(ctx, "SELECT id, body FROM queue WHERE session_id = ? ORDER BY seq", sessionID)
	if err != nil {
		return res, locales.Wrap(locales.SessionErrReadQueue(sessionID, err.Error()), err)
	}
	if len(qRows.Values) == 0 {
		return res, nil
	}
	recs, err := recordsOn(ctx, rw, sessionID)
	if err != nil {
		return res, err
	}
	existingIDs := make(map[string]bool, len(recs))
	for _, r := range recs {
		if r.ClientID != "" {
			existingIDs[r.ClientID] = true
		}
	}

	var (
		pruneStmts []sqlitedb.Statement
		pending    []QueueItem
	)
	for _, rawRow := range qRows.Values {
		row := sqlitedb.RowOf(rawRow)
		id := row.String(0)
		if id != "" && existingIDs[id] {
			pruneStmts = append(pruneStmts, sqlitedb.Statement{
				SQL:  "DELETE FROM queue WHERE id = ? AND session_id = ?",
				Args: []any{id, sessionID},
			})
			continue
		}
		var item QueueItem
		if err := json.Unmarshal([]byte(row.String(1)), &item); err != nil || !item.AcceptedPendingPersist {
			continue
		}
		if item.ID == "" {
			item.ID = id
		}
		pending = append(pending, item)
	}

	var firstErr error
	if len(pruneStmts) > 0 {
		if _, err := rw.Transaction(ctx, pruneStmts); err != nil {
			firstErr = locales.Wrap(locales.SessionErrDeleteQueue(err.Error()), err)
		} else {
			res.Pruned += len(pruneStmts)
		}
	}

	for i := range pending {
		pruned, recErr := recoverOneAcceptedSteerOn(ctx, rw, sessionID, pending[i])
		if recErr != nil {
			res.Pending++
			if firstErr == nil {
				firstErr = recErr
			}
			continue
		}
		if pruned {
			res.Pruned++
			continue
		}
		res.Recovered++
		// 因为当前待补存项已插入在原锚点之后并令后续 records.seq 顺延 +1，
		// 所以同批尚未处理的同锚点或更晚锚点项需同步顺延 +1，确保多条连续插话保序。
		for j := i + 1; j < len(pending); j++ {
			if pending[j].AcceptedAnchorSeq >= pending[i].AcceptedAnchorSeq {
				pending[j].AcceptedAnchorSeq++
			}
		}
	}
	return res, firstErr
}

func recoverOneAcceptedSteerOn(ctx context.Context, rw *sqlitedb.DB, sessionID string, item QueueItem) (pruned bool, err error) {
	summary, _, err := readSummaryOn(ctx, rw, sessionID)
	if err != nil {
		return false, err
	}
	recs, err := recordsOn(ctx, rw, sessionID)
	if err != nil {
		return false, err
	}
	for _, r := range recs {
		if item.ID != "" && r.ClientID == item.ID {
			if _, delErr := rw.Execute(ctx, "DELETE FROM queue WHERE id = ? AND session_id = ?", item.ID, sessionID); delErr != nil {
				return false, locales.Wrap(locales.SessionErrDeleteQueue(delErr.Error()), delErr)
			}
			return true, nil
		}
	}

	insertSeq := 0
	if len(recs) > 0 {
		maxSeq := recs[len(recs)-1].Seq
		if item.AcceptedAnchorSeq >= 0 {
			insertSeq = min(item.AcceptedAnchorSeq+1, maxSeq+1)
		}
	}
	insertIdx := len(recs)
	needShift := false
	for idx, r := range recs {
		if r.Seq >= insertSeq {
			insertIdx = idx
			needShift = true
			break
		}
	}

	content := append([]llm.Content(nil), item.Attachments...)
	if item.Text != "" || len(content) == 0 {
		content = append(content, llm.Content{Type: "text", Text: item.Text})
	}
	nowMs := time.Now().UnixMilli()
	msg := llm.Message{
		Role:        llm.RoleUser,
		Content:     content,
		DisplayText: item.DisplayText,
		Attachments: append([]llm.FileAttachment(nil), item.FileRefs...),
		Timestamp:   cmp.Or(item.AcceptedAt, item.CreatedAt, nowMs),
		Steered:     true,
	}
	rec := Record{
		Seq:        insertSeq,
		ClientID:   item.ID,
		Message:    msg,
		Origin:     item.Origin,
		FromPlugin: item.FromPlugin,
	}
	msgBody, err := marshalRecordBody(rec)
	if err != nil {
		return false, err
	}

	stmts := make([]sqlitedb.Statement, 0, 8)
	if needShift {
		// 因为 records 有 UNIQUE(session_id, seq) 约束且 SQLite 逐行校验，
		// 所以先映射至严格负区间再翻回正数，避免顺延 +1 时与尚未更新的相邻行冲突。
		stmts = append(stmts,
			sqlitedb.Statement{
				SQL:  "UPDATE records SET seq = -(seq + 1) WHERE session_id = ? AND seq >= ?",
				Args: []any{sessionID, insertSeq},
			},
			sqlitedb.Statement{
				SQL:  "UPDATE records SET seq = -seq WHERE session_id = ? AND seq < 0",
				Args: []any{sessionID},
			},
		)
	}
	stmts = append(stmts, sqlitedb.Statement{
		SQL:  "INSERT INTO records (session_id, seq, body) VALUES (?, ?, ?)",
		Args: []any{sessionID, insertSeq, string(msgBody)},
	})
	for _, media := range extractMediaPaths(msg) {
		stmts = append(stmts, sqlitedb.Statement{
			SQL:  "INSERT OR IGNORE INTO media_refs (session_id, media_path) VALUES (?, ?)",
			Args: []any{sessionID, media},
		})
	}
	summary.UpdatedAt = nowMs
	summary.MessageCount = len(recs) + 1
	updateSum, err := updateSummaryStatement(sessionID, summary)
	if err != nil {
		return false, err
	}
	stmts = append(stmts, updateSum)
	if needShift {
		if ctxStmt, cErr := shiftedContextStatementOn(ctx, rw, sessionID, insertSeq, insertIdx); cErr != nil {
			return false, cErr
		} else if ctxStmt != nil {
			stmts = append(stmts, *ctxStmt)
		}
	}
	stmts = append(stmts, sqlitedb.Statement{
		SQL:  "DELETE FROM queue WHERE id = ? AND session_id = ?",
		Args: []any{item.ID, sessionID},
	})
	if _, err := rw.Transaction(ctx, stmts); err != nil {
		return false, locales.Wrap(locales.SessionErrAppendMessage(sessionID, err.Error()), err)
	}
	return false, nil
}

func shiftedContextStatementOn(ctx context.Context, rw *sqlitedb.DB, sessionID string, insertSeq, insertIdx int) (*sqlitedb.Statement, error) {
	rawCtx, err := readContextRawOn(ctx, rw, sessionID)
	if err != nil || strings.TrimSpace(rawCtx) == "" {
		return nil, err
	}
	cur := parseContextRecord(rawCtx)
	changed := false
	for i := range cur.Runs {
		if cur.Runs[i].AfterSeq >= insertSeq {
			cur.Runs[i].AfterSeq++
			changed = true
		}
	}
	for i := range cur.Compactions {
		if cur.Compactions[i].KeptFrom >= insertIdx {
			cur.Compactions[i].KeptFrom++
			changed = true
		}
	}
	if !changed {
		return nil, nil
	}
	body, err := json.Marshal(cur)
	if err != nil {
		return nil, err
	}
	return &sqlitedb.Statement{
		SQL:  "UPDATE sessions SET context = ? WHERE id = ?",
		Args: []any{string(body), sessionID},
	}, nil
}
