// context.go 管理 sessions.context 列的持久化读写（Prompt 冻结快照、上下文压缩记录与估算分段）及撤回/分叉裁剪。
package session

import (
	"context"
	"encoding/json"
	"strings"

	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/infra/storage/sqlitedb"
)

// TurnStopReason 标识一轮对话结束的精确原因，供停机恢复条（ResumeRow）与诊断使用。
type TurnStopReason string

// 单轮对话停机原因常量。
const (
	StopReasonDone        TurnStopReason = "done"        // 正常完成
	StopReasonAborted     TurnStopReason = "aborted"     // 用户手动停止
	StopReasonError       TurnStopReason = "error"       // 上游或执行出错
	StopReasonMaxTurns    TurnStopReason = "max_turns"   // 达到单轮最大步数上限
	StopReasonStalled     TurnStopReason = "stalled"     // 重复操作或空回复停滞
	StopReasonInterrupted TurnStopReason = "interrupted" // 进程意外中断后恢复
)

// TurnStop 持久化最近一轮对话的停下原因与可选错误说明；PreStart 标记错误发生在引擎尚未受理产出之前。
type TurnStop struct {
	Reason   TurnStopReason `json:"reason"`
	Error    string         `json:"error,omitempty"`
	PreStart bool           `json:"preStart,omitempty"`
}

// RecoveredStopFailure 保存进程重启后需要派发一次的中断回合元数据。
type RecoveredStopFailure struct {
	SessionID  string `json:"sessionId"`
	TurnID     string `json:"turnId"`
	CWD        string `json:"cwd,omitempty"`
	Permission string `json:"permission,omitempty"`
}

// MemoryFileToken 记录单份项目指令或记忆文件在上下文中的字符与 token 估算。
type MemoryFileToken struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"` // "conventions" | "memory"
	Chars  int    `json:"chars"`
	Tokens int    `json:"tokens"`
}

// ContextEstimate 持久化最近一次主请求各组成段落的 token 估算，供重开应用后立即展示多色用量条。
type ContextEstimate struct {
	SystemPrompt int               `json:"systemPrompt,omitempty"`
	Conventions  int               `json:"conventions,omitempty"`
	Memory       int               `json:"memory,omitempty"`
	Tools        int               `json:"tools,omitempty"`
	MCPTools     int               `json:"mcpTools,omitempty"`
	Subagents    int               `json:"subagents,omitempty"`
	Plugins      int               `json:"plugins,omitempty"`
	Skills       int               `json:"skills,omitempty"`
	Messages     int               `json:"messages,omitempty"`
	Overhead     int               `json:"overhead,omitempty"`
	WindowTokens int               `json:"windowTokens,omitempty"`
	MemoryFiles  []MemoryFileToken `json:"memoryFiles,omitempty"`
	At           int64             `json:"at,omitempty"`
	Compacted    bool              `json:"compacted,omitempty"`
}

// CompactionEntry 记录一次已生效的上下文压缩边界与替换头部消息。
type CompactionEntry struct {
	At              int64         `json:"at"`
	KeptFrom        int           `json:"keptFrom"`
	KeptStamp       int64         `json:"keptStamp"`
	RetiredCount    int           `json:"retiredCount"`
	Head            []llm.Message `json:"head"`
	Via             string        `json:"via,omitempty"` // "fork" | "independent" | "fallback" | "dropped"
	Summary         string        `json:"summary,omitempty"`
	ReadFiles       []string      `json:"readFiles,omitempty"`
	WrittenFiles    []string      `json:"writtenFiles,omitempty"`
	PreviousHeadLen int           `json:"previousHeadLen,omitempty"`
}

// CompactionRun 记录展示在转录流中的压缩执行状态行。
type CompactionRun struct {
	ID         string `json:"id"`
	At         int64  `json:"at"`
	AfterSeq   int    `json:"afterSeq"`
	AfterStamp int64  `json:"afterStamp,omitempty"`
	Manual     bool   `json:"manual,omitempty"`
	Note       string `json:"note,omitempty"`
	Status     string `json:"status"` // "running" | "done" | "failed" | "cancelled"
	Via        string `json:"via,omitempty"`
	Code       string `json:"code,omitempty"`
	Error      string `json:"error,omitempty"`
	BeforeMsgs int    `json:"beforeMsgs,omitempty"`
	AfterMsgs  int    `json:"afterMsgs,omitempty"`
	Retries    int    `json:"retries,omitempty"`
}

// ContextRecord 对应 sessions.context 列内的统一 JSON 结构，同时承载 Prompt 冻结、停机原因与上下文压缩状态。
type ContextRecord struct {
	Prompt              json.RawMessage       `json:"prompt,omitempty"`
	PendingStopFailure  *RecoveredStopFailure `json:"pendingStopFailure,omitempty"`
	Stop                *TurnStop             `json:"stop,omitempty"`
	Compactions         []CompactionEntry     `json:"compactions,omitempty"`
	Withheld            []string              `json:"withheld,omitempty"`
	Views               map[string][]string   `json:"views,omitempty"`
	ViewsAt             int64                 `json:"viewsAt,omitempty"`
	Runs                []CompactionRun       `json:"runs,omitempty"`
	Estimate            *ContextEstimate      `json:"estimate,omitempty"`
	PlanMode            bool                  `json:"planMode,omitempty"`
	DismissedChoiceCard string                `json:"dismissedChoiceCard,omitempty"`
}

// IsEmpty 报告上下文记录是否不含任何需要落盘的数据。
func (r ContextRecord) IsEmpty() bool {
	return len(r.Prompt) == 0 &&
		r.Stop == nil &&
		r.PendingStopFailure == nil &&
		len(r.Compactions) == 0 &&
		len(r.Withheld) == 0 &&
		len(r.Views) == 0 &&
		len(r.Runs) == 0 &&
		r.Estimate == nil &&
		!r.PlanMode &&
		r.DismissedChoiceCard == ""
}

// Context 经无锁只读 WAL 句柄读取会话的 sessions.context 记录并在锁外解码；为空或损坏时安全回退空记录。
func (s *Store) Context(ctx context.Context, sessionID string) (ContextRecord, error) {
	row, ok, err := s.eng.QueryRowRO(ctx, "SELECT COALESCE(context, '') FROM sessions WHERE id = ?", sessionID)
	if err != nil {
		return ContextRecord{}, locales.Wrap(locales.SessionErrRead(sessionID, err.Error()), err)
	}
	if !ok {
		return ContextRecord{}, nil
	}
	return parseContextRecord(row.String(0)), nil
}

// SaveContext 将更新后的上下文记录原子写回 sessions.context 列。
func (s *Store) SaveContext(ctx context.Context, sessionID string, rec ContextRecord) error {
	return s.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		return saveContextOn(ctx, rw, sessionID, rec)
	})
}

// UpdateContext 在持有写锁的前提下原子读取、修改并写回 sessions.context，杜绝多协程并发覆盖局部字段。
func (s *Store) UpdateContext(ctx context.Context, sessionID string, mutate func(*ContextRecord)) error {
	if mutate == nil {
		return nil
	}
	return s.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		raw, err := readContextRawOn(ctx, rw, sessionID)
		if err != nil {
			return err
		}
		rec := parseContextRecord(raw)
		mutate(&rec)
		return saveContextOn(ctx, rw, sessionID, rec)
	})
}

func saveContextOn(ctx context.Context, rw *sqlitedb.DB, sessionID string, rec ContextRecord) error {
	if rec.IsEmpty() {
		if _, err := rw.Execute(ctx, "UPDATE sessions SET context = NULL WHERE id = ?", sessionID); err != nil {
			return locales.Wrap(locales.SessionErrUpdate(sessionID, err.Error()), err)
		}
		return nil
	}
	body, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if _, err := rw.Execute(ctx, "UPDATE sessions SET context = ? WHERE id = ?", string(body), sessionID); err != nil {
		return locales.Wrap(locales.SessionErrUpdate(sessionID, err.Error()), err)
	}
	return nil
}

// SetTurnStop 原子更新 sessions.context 中的最近一轮停机原因（传入 nil 清空）。
func (s *Store) SetTurnStop(ctx context.Context, sessionID string, stop *TurnStop) error {
	return s.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		raw, err := readContextRawOn(ctx, rw, sessionID)
		if err != nil {
			return err
		}
		rec := parseContextRecord(raw)
		if stop == nil {
			rec.Stop = nil
		} else {
			cp := *stop
			rec.Stop = &cp
		}
		if rec.IsEmpty() {
			_, err = rw.Execute(ctx, "UPDATE sessions SET context = NULL WHERE id = ?", sessionID)
			return err
		}
		body, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		_, err = rw.Execute(ctx, "UPDATE sessions SET context = ? WHERE id = ?", string(body), sessionID)
		return err
	})
}

// TakeRecoveredStopFailures 在单写事务中认领并清除重启恢复通知，防止再次启动或重复绑定时重新派发。
func (s *Store) TakeRecoveredStopFailures(ctx context.Context) ([]RecoveredStopFailure, error) {
	if s == nil || s.eng == nil {
		return nil, nil
	}
	var claimed []RecoveredStopFailure
	err := s.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		rows, err := rw.Query(ctx, `SELECT id, context FROM sessions WHERE context LIKE '%"pendingStopFailure"%'`)
		if err != nil {
			return err
		}
		var statements []sqlitedb.Statement
		for _, raw := range rows.Values {
			row := sqlitedb.RowOf(raw)
			rec := parseContextRecord(row.String(1))
			if rec.PendingStopFailure == nil {
				continue
			}
			failure := *rec.PendingStopFailure
			failure.SessionID = row.String(0)
			claimed = append(claimed, failure)
			rec.PendingStopFailure = nil
			body, err := json.Marshal(rec)
			if err != nil {
				return err
			}
			statements = append(statements, sqlitedb.Statement{
				SQL:  "UPDATE sessions SET context = ? WHERE id = ?",
				Args: []any{string(body), failure.SessionID},
			})
		}
		if len(statements) == 0 {
			return nil
		}
		_, err = rw.Transaction(ctx, statements)
		return err
	})
	if err != nil {
		return nil, err
	}
	return claimed, nil
}

// TurnStop 返回指定会话持久化保存的最近一轮停机原因。
func (s *Store) TurnStop(ctx context.Context, sessionID string) (*TurnStop, error) {
	rec, err := s.Context(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if rec.Stop == nil {
		return nil, nil
	}
	cp := *rec.Stop
	return &cp, nil
}

// SettleStaleCompactionRuns 在冷启动时将所有遗留在磁盘上 status=="running" 的压缩行收敛为 cancelled。
func (s *Store) SettleStaleCompactionRuns(ctx context.Context) error {
	return s.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		rows, err := rw.Query(ctx, "SELECT id, context FROM sessions WHERE context IS NOT NULL AND context != ''")
		if err != nil {
			return err
		}
		for _, r := range rows.Values {
			row := sqlitedb.RowOf(r)
			if row.Len() < 2 {
				continue
			}
			sid := row.String(0)
			raw := row.String(1)
			if sid == "" || !strings.Contains(raw, `"running"`) {
				continue
			}
			rec := parseContextRecord(raw)
			changed := false
			for i := range rec.Runs {
				if rec.Runs[i].Status == "running" {
					rec.Runs[i].Status = "cancelled"
					if rec.Runs[i].Code == "" {
						rec.Runs[i].Code = "cancelled"
					}
					changed = true
				}
			}
			if !changed {
				continue
			}
			body, err := json.Marshal(rec)
			if err != nil {
				return err
			}
			if _, err := rw.Execute(ctx, "UPDATE sessions SET context = ? WHERE id = ?", string(body), sid); err != nil {
				return err
			}
		}
		return nil
	})
}

func readContextRawOn(ctx context.Context, db *sqlitedb.DB, sessionID string) (string, error) {
	rows, err := db.Query(ctx, "SELECT COALESCE(context, '') FROM sessions WHERE id = ?", sessionID)
	if err != nil {
		return "", locales.Wrap(locales.SessionErrRead(sessionID, err.Error()), err)
	}
	if len(rows.Values) == 0 {
		return "", nil
	}
	return sqlitedb.RowOf(rows.Values[0]).String(0), nil
}

func parseContextRecord(raw string) ContextRecord {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ContextRecord{}
	}
	var rec ContextRecord
	if err := json.Unmarshal([]byte(trimmed), &rec); err != nil {
		return ContextRecord{}
	}
	return rec
}

// AppendCompactionAtomic 在单写锁内校验历史消息边界与压缩基线未被并发撤回或覆盖后，原子追加压缩条目与运行记录。
func (s *Store) AppendCompactionAtomic(
	ctx context.Context,
	sessionID string,
	baseCount int,
	baseLastAt int64,
	entry CompactionEntry,
	run CompactionRun,
	est *ContextEstimate,
) (bool, error) {
	appended := false
	err := s.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		recs, err := recordsOn(ctx, rw, sessionID)
		if err != nil {
			return err
		}
		if entry.KeptFrom < 0 || entry.KeptFrom >= len(recs) {
			return nil
		}
		if entry.KeptStamp > 0 && recs[entry.KeptFrom].Message.Timestamp != entry.KeptStamp {
			return nil
		}
		raw, err := readContextRawOn(ctx, rw, sessionID)
		if err != nil {
			return err
		}
		cur := parseContextRecord(raw)
		if len(cur.Compactions) != baseCount {
			return nil
		}
		if baseCount > 0 && cur.Compactions[baseCount-1].At != baseLastAt {
			return nil
		}
		cur.Compactions = append(cur.Compactions, entry)
		cur.Runs = append(cur.Runs, run)
		cur.Withheld = nil
		if est != nil {
			cp := *est
			cur.Estimate = &cp
		}
		if err := saveContextOn(ctx, rw, sessionID, cur); err != nil {
			return err
		}
		appended = true
		return nil
	})
	return appended, err
}

// KeptContextRecordForRecords 根据仍存活的真实 Record 列表裁剪压缩边界、剪枝视图、拒收列表与运行记录。
// remapSeq=true（分叉重编号为 0..N-1）时将存活 CompactionRun.AfterSeq 精确重映射到新序号。
func KeptContextRecordForRecords(rec ContextRecord, remaining []Record, remapSeq bool) ContextRecord {
	if len(remaining) == 0 {
		// 即使消息被全部截断，仍保留会话级的计划模式开关与已关闭选择卡记录。
		return ContextRecord{
			PlanMode:            rec.PlanMode,
			DismissedChoiceCard: rec.DismissedChoiceCard,
		}
	}
	out := ContextRecord{
		Prompt:              rec.Prompt,
		ViewsAt:             rec.ViewsAt,
		PlanMode:            rec.PlanMode,
		DismissedChoiceCard: rec.DismissedChoiceCard,
	}
	aliveTools := map[string]bool{}
	seqToIdx := make(map[int]int, len(remaining))
	for i, r := range remaining {
		seqToIdx[r.Seq] = i
		for _, part := range r.Message.Content {
			if part.Type == "tool_result" && part.ToolUseID != "" {
				aliveTools[part.ToolUseID] = true
			}
		}
	}
	for _, entry := range rec.Compactions {
		if entry.KeptFrom >= 0 && entry.KeptFrom < len(remaining) && remaining[entry.KeptFrom].Message.Timestamp == entry.KeptStamp {
			out.Compactions = append(out.Compactions, entry)
		}
	}
	for _, id := range rec.Withheld {
		if aliveTools[id] {
			out.Withheld = append(out.Withheld, id)
		}
	}
	if len(rec.Views) > 0 {
		for id, texts := range rec.Views {
			if aliveTools[id] {
				if out.Views == nil {
					out.Views = map[string][]string{}
				}
				out.Views[id] = texts
			}
		}
	}
	for _, run := range rec.Runs {
		if run.AfterSeq < 0 {
			out.Runs = append(out.Runs, run)
			continue
		}
		idx, ok := seqToIdx[run.AfterSeq]
		if !ok {
			continue
		}
		if run.AfterStamp != 0 && remaining[idx].Message.Timestamp != run.AfterStamp {
			continue
		}
		if remapSeq {
			run.AfterSeq = idx
		}
		out.Runs = append(out.Runs, run)
	}
	return out
}
