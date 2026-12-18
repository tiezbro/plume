// drafts.go 实现追加式流式草稿（drafts/draft_chunks，80ms 或 8KB 刷盘）与原生界面块状态持久化。
package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"plume/internal/core/llm"
	"plume/internal/infra/storage/sqlitedb"
)

const (
	// DraftFlushInterval 为流式草稿增量合并落盘的最大等待间隔（与旧版 DRAFT_FLUSH_MS 对齐）。
	DraftFlushInterval = 80 * time.Millisecond
	// DraftMaxFlushRetries 限制非外键持久化错误下的自动退避重试次数，防止磁盘满/只读时无限争锁。
	DraftMaxFlushRetries = 5
	// DraftMaxRetryBackoff 限制自动重试的最大退避间隔。
	DraftMaxRetryBackoff = 2 * time.Second
	// DraftBatchChars 为流式草稿缓冲达到该字符数时提前触发落盘（与旧版 DRAFT_BATCH_CHARS 对齐）。
	DraftBatchChars = 8192
	// DraftGrowthTail 为快速判定文本追加而非中途改写的尾部比对窗口。
	DraftGrowthTail = 64
	// WALCheckpointThresholdBytes 为 WAL 文件达到 16MiB 时自动执行 TRUNCATE checkpoint 的阈值。
	WALCheckpointThresholdBytes int64 = sqlitedb.DefaultWALCheckpointThresholdBytes
)

type sessionDraft struct {
	head        DraftHead
	headWritten bool
	nextN       int
	lastSnap    []draftBlock
	pending     []DraftPiece
	updatedAt   int64
	timer       *time.Timer
	retryCount  int
}

type draftManager struct {
	mu      sync.Mutex
	closed  bool
	entries map[string]*sessionDraft
}

func newDraftManager() *draftManager {
	return &draftManager{entries: make(map[string]*sessionDraft)}
}

func (m *draftManager) dropMem(sessionID string) {
	m.mu.Lock()
	if d, ok := m.entries[sessionID]; ok {
		if d.timer != nil {
			d.timer.Stop()
			d.timer = nil
		}
		delete(m.entries, sessionID)
	}
	m.mu.Unlock()
}

func (m *draftManager) markClosing() { m.stopTimers(false) }

func (m *draftManager) stopAll() { m.stopTimers(true) }

func (m *draftManager) stopTimers(clearEntries bool) {
	m.mu.Lock()
	m.closed = true
	for id, d := range m.entries {
		if d.timer != nil {
			d.timer.Stop()
			d.timer = nil
		}
		if clearEntries {
			delete(m.entries, id)
		}
	}
	m.mu.Unlock()
}

// UpdateDraft 接收流式内容快照，仅计算相对上次快照的 text/thinking 增量片段并按首包立即、后续 80ms 或 8KB 批量追加写入。
func (s *Store) UpdateDraft(ctx context.Context, sessionID string, head DraftHead, content []llm.Content) error {
	if s.drafts == nil || sessionID == "" {
		return nil
	}
	filtered := filterDraftBlocks(content)
	now := time.Now().UnixMilli()
	if head.Timestamp == 0 {
		head.Timestamp = now
	}

	s.drafts.mu.Lock()
	if s.drafts.closed {
		s.drafts.mu.Unlock()
		return nil
	}
	d, ok := s.drafts.entries[sessionID]
	if !ok {
		d = &sessionDraft{head: head}
		s.drafts.entries[sessionID] = d
	} else {
		if head.Model != "" {
			d.head.Model = head.Model
		}
		if head.Provider != "" {
			d.head.Provider = head.Provider
		}
		if d.head.Timestamp == 0 {
			d.head.Timestamp = head.Timestamp
		}
	}

	pieces := takeDraftPieces(d.lastSnap, filtered)
	d.lastSnap = cloneDraftBlocks(filtered)
	d.updatedAt = now
	if len(pieces) > 0 {
		d.pending = mergeDraftPieces(d.pending, pieces)
		d.retryCount = 0
	}

	needFlushNow := !d.headWritten || pendingRuneCount(d.pending) >= DraftBatchChars
	if needFlushNow {
		if d.timer != nil {
			d.timer.Stop()
			d.timer = nil
		}
		s.drafts.mu.Unlock()
		return s.FlushDraft(ctx, sessionID)
	}
	if len(d.pending) > 0 && d.timer == nil {
		sid := sessionID
		d.timer = time.AfterFunc(DraftFlushInterval, func() {
			_ = s.FlushDraft(context.Background(), sid)
		})
	}
	s.drafts.mu.Unlock()
	return nil
}

// HasPendingDraft 返回指定会话是否存在尚未成功刷入 SQLite 的待写草稿增量。
func (s *Store) HasPendingDraft(sessionID string) bool {
	if s.drafts == nil {
		return false
	}
	s.drafts.mu.Lock()
	defer s.drafts.mu.Unlock()
	d, ok := s.drafts.entries[sessionID]
	return ok && (!d.headWritten || len(d.pending) > 0)
}

// FlushDraft 将指定会话内存中积攒的增量草稿原子追加写入 drafts / draft_chunks。
// 若写入失败，已摘出的 pending 片段会原样回滚至队首待后续重试，绝不静默丢失流式进度。
func (s *Store) FlushDraft(ctx context.Context, sessionID string) error {
	if s.drafts == nil || s.eng == nil || sessionID == "" {
		return nil
	}
	err := s.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		return s.flushDraftLocked(ctx, rw, sessionID)
	})
	if errors.Is(err, sqlitedb.ErrClosed) {
		return nil
	}
	return err
}

// FlushAllDrafts 刷盘全部会话尚未落盘的流式草稿（用于导出或 Close 前收尾）。
func (s *Store) FlushAllDrafts(ctx context.Context) error {
	if s.drafts == nil || s.eng == nil {
		return nil
	}
	err := s.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		return s.flushAllDraftsLocked(ctx, rw)
	})
	if errors.Is(err, sqlitedb.ErrClosed) {
		return nil
	}
	return err
}

func (s *Store) flushAllDraftsLocked(ctx context.Context, rw *sqlitedb.DB) error {
	if s.drafts == nil {
		return nil
	}
	s.drafts.mu.Lock()
	ids := make([]string, 0, len(s.drafts.entries))
	for id := range s.drafts.entries {
		ids = append(ids, id)
	}
	s.drafts.mu.Unlock()

	var firstErr error
	for _, id := range ids {
		if err := s.flushDraftLocked(ctx, rw, id); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// DropDraft 同步清除指定会话的内存缓冲与磁盘 drafts / draft_chunks 记录。
func (s *Store) DropDraft(ctx context.Context, sessionID string) error {
	if s == nil || s.eng == nil {
		return nil
	}
	err := s.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		if s.drafts != nil {
			s.drafts.dropMem(sessionID)
		}
		_, err := rw.Execute(ctx, "DELETE FROM drafts WHERE session_id = ?", sessionID)
		return err
	})
	if errors.Is(err, sqlitedb.ErrClosed) {
		return nil
	}
	return err
}

func (s *Store) flushDraftLocked(ctx context.Context, rw *sqlitedb.DB, sessionID string) error {
	s.drafts.mu.Lock()
	d, ok := s.drafts.entries[sessionID]
	if !ok {
		s.drafts.mu.Unlock()
		return nil
	}
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	if d.headWritten && len(d.pending) == 0 {
		s.drafts.mu.Unlock()
		return nil
	}
	head := d.head
	headWritten := d.headWritten
	chunkN := d.nextN
	updatedAt := d.updatedAt
	if updatedAt == 0 {
		updatedAt = time.Now().UnixMilli()
	}
	inflight := d.pending
	d.pending = nil
	s.drafts.mu.Unlock()

	headJSON, err := json.Marshal(head)
	if err != nil {
		s.restorePending(sessionID, d, inflight)
		return err
	}
	var stmts []sqlitedb.Statement
	if !headWritten {
		stmts = append(stmts, sqlitedb.Statement{
			SQL:  "INSERT OR REPLACE INTO drafts (session_id, head, updated_at) VALUES (?, ?, ?)",
			Args: []any{sessionID, string(headJSON), updatedAt},
		})
	} else {
		stmts = append(stmts, sqlitedb.Statement{
			SQL:  "UPDATE drafts SET head = ?, updated_at = ? WHERE session_id = ?",
			Args: []any{string(headJSON), updatedAt, sessionID},
		})
	}
	if len(inflight) > 0 {
		bodyJSON, merr := json.Marshal(inflight)
		if merr != nil {
			s.restorePending(sessionID, d, inflight)
			return merr
		}
		stmts = append(stmts, sqlitedb.Statement{
			SQL:  "INSERT INTO draft_chunks (session_id, n, body) VALUES (?, ?, ?)",
			Args: []any{sessionID, chunkN, string(bodyJSON)},
		})
	}
	if _, err := rw.Transaction(ctx, stmts); err != nil {
		if sqlitedb.IsForeignKeyError(err) {
			// 目标会话已被外部删除：丢弃该会话内存草稿，避免永久重试泄漏。
			s.drafts.dropMem(sessionID)
		} else {
			s.restorePending(sessionID, d, inflight)
		}
		return err
	}

	s.drafts.mu.Lock()
	if cur, exists := s.drafts.entries[sessionID]; exists && cur == d {
		d.headWritten = true
		d.retryCount = 0
		if len(inflight) > 0 {
			d.nextN = chunkN + 1
		}
	}
	s.drafts.mu.Unlock()
	return nil
}

func (s *Store) restorePending(sessionID string, target *sessionDraft, inflight []DraftPiece) {
	if len(inflight) == 0 {
		return
	}
	s.drafts.mu.Lock()
	if cur, ok := s.drafts.entries[sessionID]; ok && cur == target {
		cur.pending = mergeDraftPieces(inflight, cur.pending)
		cur.retryCount++
		// 因为持久磁盘故障（如磁盘满/只读）下反复 80ms 刷盘会造成写锁风暴，超过重试上限后停止自动重排，
		// 保留内存 pending 供后续显式 UpdateDraft / FlushDraft 恢复。
		if !s.drafts.closed && cur.timer == nil && cur.retryCount <= DraftMaxFlushRetries {
			sid := sessionID
			delay := draftRetryDelay(cur.retryCount)
			cur.timer = time.AfterFunc(delay, func() {
				// 后台退避重试失败由下次退避或上限兜底收敛，避免无界错误刷屏。
				_ = s.FlushDraft(context.Background(), sid)
			})
		}
	}
	s.drafts.mu.Unlock()
}

func draftRetryDelay(attempt int) time.Duration {
	if attempt <= 1 {
		return DraftFlushInterval
	}
	shift := min(attempt-1, 6)
	delay := DraftFlushInterval << shift
	if delay > DraftMaxRetryBackoff {
		return DraftMaxRetryBackoff
	}
	return delay
}

const (
	// MaxNativeUIStatesPerSession 限制单会话持久化的原生界面块状态最大条目数（按最近更新淘汰）。
	MaxNativeUIStatesPerSession = 200
	// MaxNativeUIStateBytes 限制单块原生界面状态 JSON 载荷的最大字节数（512 KiB）。
	MaxNativeUIStateBytes = 512 * 1024
)

// ErrNativeUIStateTooLarge 在单块原生界面状态载荷超过 MaxNativeUIStateBytes 时返回。
var ErrNativeUIStateTooLarge = errors.New("session: native ui state payload too large")

// LoadNativeUIStates 经无锁只读 WAL 句柄读取指定会话已保存的全部原生界面块状态快照（key -> JSON）。
func (s *Store) LoadNativeUIStates(ctx context.Context, sessionID string) (map[string]json.RawMessage, error) {
	if s == nil || s.eng == nil || strings.TrimSpace(sessionID) == "" {
		return nil, nil
	}
	rows, err := s.eng.QueryRowsRO(
		ctx,
		"SELECT block_key, state_json, updated_at FROM native_ui_states WHERE session_id = ? ORDER BY updated_at DESC, rowid DESC",
		sessionID,
	)
	if err != nil {
		if errors.Is(err, sqlitedb.ErrClosed) {
			return nil, errors.New("session: store is closed")
		}
		return nil, err
	}
	items := scanRawNativeUIStateRows(rows.Values)
	if len(items) > MaxNativeUIStatesPerSession {
		items = items[:MaxNativeUIStatesPerSession]
	}
	out := make(map[string]json.RawMessage, len(items))
	for _, item := range items {
		out[item.blockKey] = json.RawMessage(item.stateJSON)
	}
	return out, nil
}

// SaveNativeUIState 原子写入单块原生界面状态并保持单会话最新 200 条上限（带体积限制、单调时间戳保护与稳定淘汰）。
func (s *Store) SaveNativeUIState(ctx context.Context, sessionID, blockKey string, stateJSON json.RawMessage) error {
	return s.saveNativeUIStateAt(ctx, sessionID, blockKey, stateJSON, time.Now().UnixMilli())
}

func (s *Store) saveNativeUIStateAt(ctx context.Context, sessionID, blockKey string, stateJSON json.RawMessage, now int64) error {
	if s == nil || s.eng == nil || strings.TrimSpace(sessionID) == "" || strings.TrimSpace(blockKey) == "" {
		return nil
	}
	if len(stateJSON) > MaxNativeUIStateBytes {
		return fmt.Errorf("%w: %d > %d", ErrNativeUIStateTooLarge, len(stateJSON), MaxNativeUIStateBytes)
	}
	err := s.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		cntRows, err := rw.Query(ctx, "SELECT COUNT(*) FROM native_ui_states WHERE session_id = ?", sessionID)
		if err != nil {
			return err
		}
		curCount := 0
		if len(cntRows.Values) > 0 {
			curCount = sqlitedb.RowOf(cntRows.Values[0]).Int(0)
		}
		stmts := []sqlitedb.Statement{{
			SQL: "INSERT INTO native_ui_states (session_id, block_key, state_json, updated_at) VALUES (?, ?, ?, ?) " +
				"ON CONFLICT(session_id, block_key) DO UPDATE SET state_json = excluded.state_json, updated_at = excluded.updated_at " +
				"WHERE excluded.updated_at >= native_ui_states.updated_at",
			Args: []any{sessionID, blockKey, string(stateJSON), now},
		}}
		if curCount >= MaxNativeUIStatesPerSession {
			stmts = append(stmts, sqlitedb.Statement{
				SQL: "DELETE FROM native_ui_states WHERE session_id = ? AND (SELECT COUNT(*) FROM native_ui_states WHERE session_id = ?) > ? " +
					"AND rowid NOT IN (SELECT rowid FROM native_ui_states WHERE session_id = ? ORDER BY updated_at DESC, rowid DESC LIMIT ?)",
				Args: []any{sessionID, sessionID, MaxNativeUIStatesPerSession, sessionID, MaxNativeUIStatesPerSession},
			})
		}
		_, err = rw.Transaction(ctx, stmts)
		return err
	})
	if errors.Is(err, sqlitedb.ErrClosed) {
		return errors.New("session: store is closed")
	}
	return err
}

// ClearNativeUIStates 删除指定会话下全部原生界面块持久化状态。
func (s *Store) ClearNativeUIStates(ctx context.Context, sessionID string) error {
	if s == nil || s.eng == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	err := s.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		_, err := rw.Execute(ctx, "DELETE FROM native_ui_states WHERE session_id = ?", sessionID)
		return err
	})
	if errors.Is(err, sqlitedb.ErrClosed) {
		return errors.New("session: store is closed")
	}
	return err
}
