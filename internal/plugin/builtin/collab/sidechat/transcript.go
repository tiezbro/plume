// transcript.go 定义纯标准库会话元信息与消息镜像，实现主会话 12,000 字分页扫描（ScanMainChat）、
// 增量水位提取（ExtractMainDelta）及侧聊净文件变动收集（collectSideFileChanges）。
package sidechat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

type spawnedFromMeta struct {
	SessionID  string `json:"sessionId,omitempty"`
	ToolCallID string `json:"toolCallId,omitempty"`
	CallIn     string `json:"callIn,omitempty"`
	Name       string `json:"name,omitempty"`
	ReportBack bool   `json:"reportBack,omitempty"`
}

// sessionMeta 镜像宿主 sessions.read/{get,list} 返回的会话摘要关键字段，零 plume/internal 依赖。
type sessionMeta struct {
	ID              string           `json:"id"`
	Title           string           `json:"title,omitempty"`
	ProjectID       string           `json:"projectId,omitempty"`
	CWD             string           `json:"cwd,omitempty"`
	ParentID        string           `json:"parentId,omitempty"`
	ParentSessionID string           `json:"parentSessionId,omitempty"`
	Owner           string           `json:"owner,omitempty"`
	SpawnedFrom     string           `json:"spawnedFrom,omitempty"`
	SpawnedFromMeta *spawnedFromMeta `json:"spawnedFromMeta,omitempty"`
	Archived        bool             `json:"archived,omitempty"`
	Model           string           `json:"model,omitempty"`
	HarnessID       string           `json:"harnessId,omitempty"`
	ThinkingEffort  string           `json:"thinkingEffort,omitempty"`
	Status          string           `json:"status,omitempty"`
	PlanMode        bool             `json:"planMode,omitempty"`
	Running         bool             `json:"running,omitempty"`
	MessageCount    int              `json:"messageCount,omitempty"`
	IsTopLevel      bool             `json:"isTopLevel,omitempty"`
	CreatedAt       int64            `json:"createdAt,omitempty"`
	UpdatedAt       int64            `json:"updatedAt,omitempty"`
}

func (m sessionMeta) resolvedParentID() string {
	if pid := strings.TrimSpace(m.ParentID); pid != "" {
		return pid
	}
	return strings.TrimSpace(m.ParentSessionID)
}

func (m sessionMeta) spawnOriginID() string {
	if m.SpawnedFromMeta != nil && strings.TrimSpace(m.SpawnedFromMeta.SessionID) != "" {
		return strings.TrimSpace(m.SpawnedFromMeta.SessionID)
	}
	return strings.TrimSpace(m.SpawnedFrom)
}

func (m sessionMeta) spawnCallIn() string {
	if m.SpawnedFromMeta != nil {
		return strings.TrimSpace(m.SpawnedFromMeta.CallIn)
	}
	return ""
}

func (m sessionMeta) isSideChatChild(ownerID string) bool {
	if m.resolvedParentID() == "" {
		return false
	}
	owner := strings.TrimSpace(m.Owner)
	want := strings.TrimSpace(ownerID)
	if owner == "" || want == "" {
		return false
	}
	return owner == want
}

func (m sessionMeta) isTopLevelSession() bool {
	if m.resolvedParentID() != "" || strings.TrimSpace(m.Owner) != "" {
		return false
	}
	return true
}

type chatFileChangeRef struct {
	Paths []string `json:"paths,omitempty"`
}

type chatContent struct {
	Type      string             `json:"type"`
	Text      string             `json:"text,omitempty"`
	Name      string             `json:"name,omitempty"`
	ID        string             `json:"id,omitempty"`
	Input     json.RawMessage    `json:"input,omitempty"`
	ToolUseID string             `json:"toolUseId,omitempty"`
	Result    string             `json:"content,omitempty"`
	IsError   bool               `json:"isError,omitempty"`
	Status    string             `json:"status,omitempty"`
	Summary   string             `json:"summary,omitempty"`
	DiffPath  string             `json:"diffPath,omitempty"`
	Changes   *chatFileChangeRef `json:"changes,omitempty"`
}

type chatMessage struct {
	Seq         int           `json:"seq,omitempty"`
	Role        string        `json:"role"`
	Content     []chatContent `json:"content,omitempty"`
	TextField   string        `json:"text,omitempty"`
	DisplayText string        `json:"displayText,omitempty"`
	Synthetic   bool          `json:"synthetic,omitempty"`
	Timestamp   int64         `json:"timestamp,omitempty"`
}

func (m chatMessage) plainText() string {
	if len(m.Content) == 0 {
		return m.TextField
	}
	var b strings.Builder
	for _, p := range m.Content {
		if p.Type == "text" || p.Type == "" {
			b.WriteString(p.Text)
		}
	}
	if b.Len() == 0 {
		return m.TextField
	}
	return b.String()
}

func (m chatMessage) spokenText() string {
	if strings.TrimSpace(m.DisplayText) != "" {
		return m.DisplayText
	}
	return m.plainText()
}

// ReadMark 记录单个侧聊子会话上次已读取到的父会话水位与前缀校验摘要。
type ReadMark struct {
	ParentID   string `json:"parentId"`
	LastSeq    int    `json:"lastSeq"`
	LastCount  int    `json:"lastCount"`
	LastDigest string `json:"lastDigest,omitempty"`
}

// DeltaResult 描述一次主会话增量提取结果与推进后的新水位。
type DeltaResult struct {
	Text         string
	NextMark     ReadMark
	HasDelta     bool
	Rewound      bool
	Truncated    bool
	OmittedCount int
}

// ScanRequest 描述 read_main_chat 的分页只读扫描与关键词过滤参数。
type ScanRequest struct {
	Start    string `json:"start,omitempty"`
	Offset   int    `json:"offset,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	MaxChars int    `json:"maxChars,omitempty"`
	Query    string `json:"query,omitempty"`
}

// ScanPage 描述 read_main_chat 单页扫描输出与翻页游标。
type ScanPage struct {
	Content      string `json:"content"`
	TotalMatches int    `json:"totalMatches"`
	Returned     int    `json:"returned"`
	Offset       int    `json:"offset"`
	NextOffset   int    `json:"nextOffset"`
	HasMore      bool   `json:"hasMore"`
	Truncated    bool   `json:"truncated"`
}

func effectiveSeq(idx int, m chatMessage) int {
	if m.Seq > 0 {
		return m.Seq
	}
	return idx + 1
}

func computeMessagesDigest(messages []chatMessage, upToSeq int) string {
	if upToSeq < 0 {
		return ""
	}
	h := sha256.New()
	matched := 0
	for i, msg := range messages {
		seq := effectiveSeq(i, msg)
		if seq > upToSeq {
			break
		}
		matched++
		_, _ = fmt.Fprintf(h, "%d|%s|%t|%s\n", seq, msg.Role, msg.Synthetic, messageDigestText(msg))
	}
	if matched == 0 {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func messageDigestText(msg chatMessage) string {
	var b strings.Builder
	b.WriteString(msg.spokenText())
	for _, p := range msg.Content {
		switch p.Type {
		case "tool_use":
			b.WriteString("|tu:")
			b.WriteString(p.ID)
			b.WriteByte(':')
			b.WriteString(p.Name)
		case "tool_result":
			b.WriteString("|tr:")
			b.WriteString(p.ToolUseID)
			b.WriteByte(':')
			b.WriteString(p.Name)
			if p.Changes != nil {
				for _, path := range p.Changes.Paths {
					b.WriteByte(':')
					b.WriteString(path)
				}
			}
		}
	}
	return b.String()
}

func formatMessageForTranscript(seq int, msg chatMessage) string {
	if msg.Synthetic && strings.TrimSpace(msg.plainText()) == "" {
		return ""
	}
	var parts []string
	switch strings.ToLower(strings.TrimSpace(msg.Role)) {
	case "user":
		if txt := strings.TrimSpace(msg.spokenText()); txt != "" {
			prefix := fmt.Sprintf("[#%d User]", seq)
			if msg.Synthetic {
				prefix = fmt.Sprintf("[#%d SystemNote]", seq)
			}
			parts = append(parts, prefix+" "+txt)
		}
		for _, p := range msg.Content {
			if p.Type != "tool_result" {
				continue
			}
			summary := strings.TrimSpace(p.Summary)
			if summary == "" {
				summary = truncateRunes(strings.TrimSpace(p.Result), 300)
			}
			if summary == "" && p.DiffPath != "" {
				summary = p.DiffPath
			}
			tag := "ok"
			if p.IsError {
				tag = "error"
			}
			if p.Status != "" {
				tag = p.Status
			}
			line := fmt.Sprintf("[#%d ToolResult %s (%s)] %s", seq, p.Name, tag, summary)
			parts = append(parts, strings.TrimSpace(line))
		}
	case "assistant":
		if txt := strings.TrimSpace(msg.plainText()); txt != "" {
			parts = append(parts, fmt.Sprintf("[#%d Assistant] %s", seq, txt))
		}
		for _, p := range msg.Content {
			if p.Type != "tool_use" {
				continue
			}
			preview := truncateRunes(strings.TrimSpace(string(p.Input)), 180)
			if preview != "" {
				parts = append(parts, fmt.Sprintf("[#%d ToolCall %s] %s", seq, p.Name, preview))
			} else {
				parts = append(parts, fmt.Sprintf("[#%d ToolCall %s]", seq, p.Name))
			}
		}
	default:
		if txt := strings.TrimSpace(msg.plainText()); txt != "" {
			parts = append(parts, fmt.Sprintf("[#%d %s] %s", seq, firstNonEmpty(msg.Role, "Message"), txt))
		}
	}
	return strings.Join(parts, "\n")
}

// extractMainDelta 提取父会话自上次阅读水位以来的新增对话片段，严格控制在 budget（默认 12,000 字）以内。
func extractMainDelta(messages []chatMessage, mark ReadMark, budget int) DeltaResult {
	if budget <= 0 {
		budget = MaxDeltaChars
	}
	maxSeq := -1
	for i, msg := range messages {
		if seq := effectiveSeq(i, msg); seq > maxSeq {
			maxSeq = seq
		}
	}
	nextMark := ReadMark{
		ParentID:   mark.ParentID,
		LastSeq:    maxSeq,
		LastCount:  len(messages),
		LastDigest: computeMessagesDigest(messages, maxSeq),
	}

	effectiveLastSeq := mark.LastSeq
	rewound := false
	if mark.LastSeq >= 0 {
		curDigest := computeMessagesDigest(messages, mark.LastSeq)
		if maxSeq < mark.LastSeq || (mark.LastDigest != "" && curDigest != mark.LastDigest) {
			rewound = true
			effectiveLastSeq = -1
		}
	}

	var entries []string
	for i, msg := range messages {
		seq := effectiveSeq(i, msg)
		if seq <= effectiveLastSeq {
			continue
		}
		if formatted := formatMessageForTranscript(seq, msg); formatted != "" {
			entries = append(entries, formatted)
		}
	}
	if len(entries) == 0 && !rewound {
		return DeltaResult{NextMark: nextMark}
	}

	header := ""
	if rewound {
		header = "[Main chat history was reverted or edited; showing latest timeline]\n"
	}
	avail := budget - runeLen(header)
	if avail < 64 {
		avail = budget
		header = ""
	}

	// 从尾部优先保留最新主会话动态，超预算时省略更早条目并提示模型按需调用 read_main_chat。
	kept := make([]string, 0, len(entries))
	used := 0
	omitted := 0
	truncated := false
	for i := len(entries) - 1; i >= 0; i-- {
		chunk := entries[i]
		sep := 0
		if len(kept) > 0 {
			sep = 2
		}
		need := runeLen(chunk) + sep
		if used+need > avail {
			if len(kept) == 0 {
				kept = append(kept, truncateRunesTail(chunk, avail))
				omitted = i
				truncated = true
			} else {
				omitted = i + 1
				truncated = true
			}
			break
		}
		kept = append(kept, chunk)
		used += need
	}
	for l, r := 0, len(kept)-1; l < r; l, r = l+1, r-1 {
		kept[l], kept[r] = kept[r], kept[l]
	}

	var out strings.Builder
	out.WriteString(header)
	if truncated {
		fmt.Fprintf(&out, "[... %d earlier main-chat entries omitted to fit %d-char budget; use read_main_chat to inspect older history ...]\n", omitted, budget)
	}
	out.WriteString(strings.Join(kept, "\n\n"))
	body := truncateRunesTail(out.String(), budget)

	return DeltaResult{
		Text:         body,
		NextMark:     nextMark,
		HasDelta:     strings.TrimSpace(body) != "",
		Rewound:      rewound,
		Truncated:    truncated,
		OmittedCount: omitted,
	}
}

// scanMainChat 分页只读扫描或搜索父会话消息历史，严格遵守 12,000 字/页硬上限。
func scanMainChat(messages []chatMessage, req ScanRequest) ScanPage {
	maxChars := req.MaxChars
	if maxChars <= 0 || maxChars > DefaultPageChars {
		maxChars = DefaultPageChars
	}
	offset := max(0, req.Offset)
	limit := req.Limit
	if limit <= 0 {
		limit = 50
	}
	query := strings.ToLower(strings.TrimSpace(req.Query))
	startNorm := strings.ToLower(strings.TrimSpace(req.Start))
	startLatest := startNorm == "latest" || startNorm == "tail"

	matched := make([]string, 0, len(messages))
	for i, msg := range messages {
		entry := formatMessageForTranscript(effectiveSeq(i, msg), msg)
		if entry == "" {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(entry), query) {
			continue
		}
		matched = append(matched, entry)
	}
	total := len(matched)
	if total == 0 || offset >= total {
		return ScanPage{TotalMatches: total, Offset: offset, NextOffset: offset}
	}

	var window []string
	if startLatest {
		end := total - offset
		begin := max(0, end-limit)
		window = matched[begin:end]
	} else {
		end := min(total, offset+limit)
		window = matched[offset:end]
	}

	picked, truncated := fitScanWindow(window, maxChars, startLatest)
	returned := len(picked)
	nextOffset := offset + returned
	return ScanPage{
		Content:      strings.Join(picked, "\n\n"),
		TotalMatches: total,
		Returned:     returned,
		Offset:       offset,
		NextOffset:   nextOffset,
		HasMore:      nextOffset < total,
		Truncated:    truncated,
	}
}

func fitScanWindow(window []string, maxChars int, fromTail bool) ([]string, bool) {
	var picked []string
	used := 0
	truncated := false
	if fromTail {
		for i := len(window) - 1; i >= 0; i-- {
			item := window[i]
			sep := 0
			if len(picked) > 0 {
				sep = 2
			}
			if used+runeLen(item)+sep > maxChars {
				if len(picked) == 0 {
					picked = append(picked, truncateRunesTail(item, maxChars))
				}
				truncated = true
				break
			}
			picked = append(picked, item)
			used += runeLen(item) + sep
		}
		for l, r := 0, len(picked)-1; l < r; l, r = l+1, r-1 {
			picked[l], picked[r] = picked[r], picked[l]
		}
		return picked, truncated
	}
	for _, item := range window {
		sep := 0
		if len(picked) > 0 {
			sep = 2
		}
		if used+runeLen(item)+sep > maxChars {
			if len(picked) == 0 {
				picked = append(picked, truncateRunes(item, maxChars))
			}
			truncated = true
			break
		}
		picked = append(picked, item)
		used += runeLen(item) + sep
	}
	return picked, truncated
}

type sideChangeState struct {
	MaxSeq int
	Paths  []string
	Sig    string
}

func collectSideFileChanges(messages []chatMessage) sideChangeState {
	maxSeq := -1
	pathSet := map[string]struct{}{}
	h := sha256.New()
	for i, msg := range messages {
		seq := effectiveSeq(i, msg)
		if seq > maxSeq {
			maxSeq = seq
		}
		for _, p := range msg.Content {
			if p.Type != "tool_result" || p.IsError || p.Status == "stopped" || p.Status == "denied" {
				continue
			}
			var found []string
			if p.Changes != nil {
				for _, raw := range p.Changes.Paths {
					if clean := cleanChangePath(raw); clean != "" {
						found = append(found, clean)
					}
				}
			}
			if clean := cleanChangePath(p.DiffPath); clean != "" {
				found = append(found, clean)
			}
			if len(found) == 0 {
				continue
			}
			sort.Strings(found)
			for _, fp := range found {
				pathSet[fp] = struct{}{}
				_, _ = fmt.Fprintf(h, "%d|%s|%s\n", seq, p.ToolUseID, fp)
			}
		}
	}
	paths := make([]string, 0, len(pathSet))
	for fp := range pathSet {
		paths = append(paths, fp)
	}
	sort.Strings(paths)
	sig := ""
	if len(paths) > 0 {
		sig = hex.EncodeToString(h.Sum(nil))[:16]
	}
	return sideChangeState{MaxSeq: maxSeq, Paths: paths, Sig: sig}
}

func cleanChangePath(raw string) string {
	t := strings.TrimSpace(raw)
	if t == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(t))
}

func runeLen(s string) int {
	return len([]rune(s))
}

func truncateRunes(s string, maxChars int) string {
	if maxChars <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxChars {
		return s
	}
	if maxChars <= 1 {
		return "…"
	}
	return string(r[:maxChars-1]) + "…"
}

func truncateRunesTail(s string, maxChars int) string {
	if maxChars <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxChars {
		return s
	}
	if maxChars <= 1 {
		return "…"
	}
	return "…" + string(r[len(r)-(maxChars-1):])
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
