// draft_codec.go 实现流式草稿增量计算（take/merge/assemble）、崩溃重启恢复与 WAL 检查点转发。
package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"plume/internal/core/llm"
	"plume/internal/infra/storage/sqlitedb"
)

// DraftHead 保存正在流式生成中的助手消息元信息（存入 drafts.head）。
type DraftHead struct {
	TurnID     string `json:"turnId,omitempty"`
	CWD        string `json:"cwd,omitempty"`
	Permission string `json:"permission,omitempty"`
	Model      string `json:"model,omitempty"`
	Provider   string `json:"provider,omitempty"`
	Timestamp  int64  `json:"timestamp,omitempty"`
}

// DraftPiece 表示单个增量块片段（与旧版 {i, type, text, reset?} 语义一致）。
type DraftPiece struct {
	Index int    `json:"i"`
	Type  string `json:"type"`
	Text  string `json:"text"`
	Reset bool   `json:"reset,omitempty"`
}

// draftBlock 为内部规范化草稿块快照（统一承接 text.Text 与 thinking.Thinking，彻底杜绝字段混用）。
type draftBlock struct {
	Type string
	Text string
}

// CheckpointIfNeeded 在 WAL 文件达到阈值（默认 16MiB）时执行 PRAGMA wal_checkpoint(TRUNCATE)，返回是否触发。
func (s *Store) CheckpointIfNeeded(ctx context.Context) (bool, error) {
	if s == nil || s.eng == nil {
		return false, nil
	}
	triggered, err := s.eng.CheckpointIfNeeded(ctx)
	if errors.Is(err, sqlitedb.ErrClosed) {
		return false, nil
	}
	return triggered, err
}

func filterDraftBlocks(content []llm.Content) []draftBlock {
	out := make([]draftBlock, 0, len(content))
	for _, c := range content {
		switch c.Type {
		case "text":
			out = append(out, draftBlock{Type: "text", Text: c.Text})
		case "thinking":
			// 思考块正文固定保存在 llm.Content.Thinking，单轨直读不再回退读取 Text。
			out = append(out, draftBlock{Type: "thinking", Text: c.Thinking})
		}
	}
	return out
}

func cloneDraftBlocks(src []draftBlock) []draftBlock {
	if len(src) == 0 {
		return nil
	}
	out := make([]draftBlock, len(src))
	copy(out, src)
	return out
}

func takeDraftPieces(prev, cur []draftBlock) []DraftPiece {
	var out []DraftPiece
	for i, c := range cur {
		if i >= len(prev) {
			if c.Text != "" {
				out = append(out, DraftPiece{Index: i, Type: c.Type, Text: c.Text})
			}
			continue
		}
		p := prev[i]
		if p.Type != c.Type {
			out = append(out, DraftPiece{Index: i, Type: c.Type, Text: c.Text, Reset: true})
			continue
		}
		if c.Text == p.Text {
			continue
		}
		if len(c.Text) > len(p.Text) && matchesPrefixWithTailCheck(p.Text, c.Text) {
			out = append(out, DraftPiece{Index: i, Type: c.Type, Text: c.Text[len(p.Text):]})
		} else {
			out = append(out, DraftPiece{Index: i, Type: c.Type, Text: c.Text, Reset: true})
		}
	}
	// 当块数量缩减（如重试清屏或块被移除）时，显式清空尾部旧块，防止崩溃恢复残留幽灵块。
	for i := len(cur); i < len(prev); i++ {
		out = append(out, DraftPiece{Index: i, Type: prev[i].Type, Text: "", Reset: true})
	}
	return out
}

func matchesPrefixWithTailCheck(prev, cur string) bool {
	if len(prev) == 0 {
		return true
	}
	start := len(prev) - DraftGrowthTail
	if start < 0 {
		start = 0
	}
	if cur[start:len(prev)] != prev[start:] {
		return false
	}
	return strings.HasPrefix(cur, prev)
}

func mergeDraftPieces(base, incoming []DraftPiece) []DraftPiece {
	if len(incoming) == 0 {
		return base
	}
	out := make([]DraftPiece, len(base), len(base)+len(incoming))
	copy(out, base)
	for _, p := range incoming {
		if p.Reset {
			// 重置该块时剔除内存中未落盘的同块旧碎片，并基于过滤后的 kept 切片追加，绝不污染其它块。
			kept := out[:0]
			for _, existing := range out {
				if existing.Index != p.Index {
					kept = append(kept, existing)
				}
			}
			out = append(kept, p)
			continue
		}
		if n := len(out); n > 0 && out[n-1].Index == p.Index && out[n-1].Type == p.Type {
			out[n-1].Text += p.Text
			continue
		}
		out = append(out, p)
	}
	return out
}

func pendingRuneCount(pieces []DraftPiece) int {
	total := 0
	for _, p := range pieces {
		total += utf8.RuneCountInString(p.Text)
	}
	return total
}

func assembleDraftContent(chunks [][]DraftPiece) []llm.Content {
	var blocks []draftBlock
	for _, chunk := range chunks {
		for _, p := range chunk {
			if p.Index < 0 {
				continue
			}
			for len(blocks) <= p.Index {
				blocks = append(blocks, draftBlock{})
			}
			if p.Reset || blocks[p.Index].Type == "" || blocks[p.Index].Type != p.Type {
				blocks[p.Index] = draftBlock{Type: p.Type, Text: p.Text}
			} else {
				blocks[p.Index].Text += p.Text
			}
		}
	}
	out := make([]llm.Content, 0, len(blocks))
	for _, b := range blocks {
		if strings.TrimSpace(b.Text) == "" {
			continue
		}
		switch b.Type {
		case "thinking":
			out = append(out, llm.Content{Type: "thinking", Thinking: b.Text})
		case "text":
			out = append(out, llm.Content{Type: "text", Text: b.Text})
		}
	}
	return out
}

// recoverDrafts 在启动打开数据库时把未收尾的流式草稿拼装为 StopAborted 助手消息并原子写回 records。
func (s *Store) recoverDrafts(ctx context.Context) error {
	return s.eng.ExecWrite(ctx, func(rw *sqlitedb.DB) error {
		rows, err := rw.Query(ctx, `
			SELECT d.session_id, d.head, d.updated_at, s.summary, s.context
			FROM drafts d
			JOIN sessions s ON s.id = d.session_id
		`)
		if err != nil {
			return err
		}
		for _, r := range rows.Values {
			row := sqlitedb.RowOf(r)
			sid := row.String(0)
			rawHead := row.String(1)
			draftUpdated := row.Int64(2)
			rawSummary := row.String(3)
			if sid == "" {
				continue
			}
			chunkRows, err := rw.Query(ctx, "SELECT body FROM draft_chunks WHERE session_id = ? ORDER BY n ASC", sid)
			if err != nil {
				return err
			}
			chunks := make([][]DraftPiece, 0, len(chunkRows.Values))
			for _, cr := range chunkRows.Values {
				var pcs []DraftPiece
				if json.Unmarshal([]byte(sqlitedb.RowOf(cr).String(0)), &pcs) == nil && len(pcs) > 0 {
					chunks = append(chunks, pcs)
				}
			}
			var head DraftHead
			if err := json.Unmarshal([]byte(rawHead), &head); err != nil {
				// 保留旧草稿头损坏时仍恢复正文的行为，缺少的通知标识由会话与时间戳补齐。
				head = DraftHead{}
			}
			if head.Timestamp == 0 {
				head.Timestamp = draftUpdated
			}
			var summary Summary
			if err := json.Unmarshal([]byte(rawSummary), &summary); err != nil {
				summary = Summary{ID: sid, CreatedAt: draftUpdated, UpdatedAt: draftUpdated}
			}
			if head.TurnID == "" {
				head.TurnID = fmt.Sprintf("recovered-%s-%d", sid, head.Timestamp)
			}
			if head.CWD == "" {
				head.CWD = summary.CWD
			}
			contextRecord := parseContextRecord(row.String(4))
			contextRecord.Stop = &TurnStop{Reason: StopReasonInterrupted}
			contextRecord.PendingStopFailure = &RecoveredStopFailure{
				SessionID: sid, TurnID: head.TurnID, CWD: head.CWD, Permission: head.Permission,
			}
			contextJSON, err := json.Marshal(contextRecord)
			if err != nil {
				return err
			}
			contextStatement := sqlitedb.Statement{
				SQL:  "UPDATE sessions SET context = ? WHERE id = ?",
				Args: []any{string(contextJSON), sid},
			}
			content := assembleDraftContent(chunks)
			if len(content) == 0 {
				_, err := rw.Transaction(ctx, []sqlitedb.Statement{
					contextStatement,
					{SQL: "DELETE FROM drafts WHERE session_id = ?", Args: []any{sid}},
				})
				if err != nil {
					return err
				}
				continue
			}

			msg := llm.Message{
				Role:       llm.RoleAssistant,
				Content:    content,
				Model:      head.Model,
				Provider:   head.Provider,
				Timestamp:  head.Timestamp,
				StopReason: llm.StopAborted,
			}
			msgJSON, err := json.Marshal(msg)
			if err != nil {
				return err
			}

			seqRows, err := rw.Query(ctx, "SELECT COALESCE(MAX(seq), -1) + 1, COUNT(*) FROM records WHERE session_id = ?", sid)
			if err != nil {
				return err
			}
			nextSeq := 0
			count := 0
			if len(seqRows.Values) > 0 {
				sr := sqlitedb.RowOf(seqRows.Values[0])
				nextSeq = sr.Int(0)
				count = sr.Int(1)
			}

			if summary.ID == "" {
				summary.ID = sid
			}
			if draftUpdated > summary.UpdatedAt {
				summary.UpdatedAt = draftUpdated
			}
			summary.MessageCount = count + 1
			update, err := updateSummaryStatement(sid, summary)
			if err != nil {
				return err
			}
			stmts := []sqlitedb.Statement{
				contextStatement,
				{
					SQL:  "INSERT INTO records (session_id, seq, body) VALUES (?, ?, ?)",
					Args: []any{sid, nextSeq, string(msgJSON)},
				},
				update,
				{
					SQL:  "DELETE FROM drafts WHERE session_id = ?",
					Args: []any{sid},
				},
			}
			if _, err := rw.Transaction(ctx, stmts); err != nil {
				return err
			}
		}
		return nil
	})
}

type rawDraftRow struct {
	head      string
	updatedAt int64
	chunks    []rawDraftChunk
}

type rawDraftChunk struct {
	n    int
	body string
}

func readRawDraftOn(ctx context.Context, db *sqlitedb.DB, sessionID string) (*rawDraftRow, error) {
	rows, err := db.Query(ctx, "SELECT head, updated_at FROM drafts WHERE session_id = ?", sessionID)
	if err != nil {
		return nil, err
	}
	if len(rows.Values) == 0 {
		return nil, nil
	}
	row := sqlitedb.RowOf(rows.Values[0])
	head := row.String(0)
	updatedAt := row.Int64(1)
	cRows, err := db.Query(ctx, "SELECT n, body FROM draft_chunks WHERE session_id = ? ORDER BY n ASC", sessionID)
	if err != nil {
		return nil, err
	}
	chunks := make([]rawDraftChunk, 0, len(cRows.Values))
	for _, r := range cRows.Values {
		cr := sqlitedb.RowOf(r)
		chunks = append(chunks, rawDraftChunk{n: cr.Int(0), body: cr.String(1)})
	}
	return &rawDraftRow{head: head, updatedAt: updatedAt, chunks: chunks}, nil
}
