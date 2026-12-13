// state.go 定义提案状态机、200 条 FIFO 已忽略存储、派生回传关联模型、工具回执载荷及纯标准库文本与校验辅助函数。
package spawnsession

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// InitiationKind 标识 spawn_session 的三种发起方式。
type InitiationKind string

// InitiationOffer 等常量定义 spawn_session 允许的发起方式枚举。
const (
	InitiationOffer         InitiationKind = "offer"
	InitiationUserAsked     InitiationKind = "user_asked"
	InitiationOwnInitiative InitiationKind = "own_initiative"
)

// ContextMode 标识新顶层会话的上下文初始化方式。
type ContextMode string

// ContextFresh 与 ContextFork 定义新会话上下文模式枚举。
const (
	ContextFresh ContextMode = "fresh"
	ContextFork  ContextMode = "fork"
)

// ProposalStatus 标识建议卡与询问卡的生命周期状态。
type ProposalStatus string

// ProposalPending 等常量定义提案与询问卡的全部派生状态值。
const (
	ProposalPending       ProposalStatus = "pending"
	ProposalStarted       ProposalStatus = "started"
	ProposalDismissed     ProposalStatus = "dismissed"
	ProposalWithdrawn     ProposalStatus = "withdrawn"
	ProposalExpired       ProposalStatus = "expired"
	ProposalInherited     ProposalStatus = "inherited"
	ProposalOfferAccepted ProposalStatus = "offer_accepted"
	ProposalOfferDeclined ProposalStatus = "offer_declined"
)

// OfferAction 标识用户在审批询问卡上做出的决策。
type OfferAction string

// OfferAccept 等常量定义用户在 initiation="offer" 审批卡上的全部合法动作。
const (
	OfferAccept   OfferAction = "accept"
	OfferDecline  OfferAction = "decline"
	OfferNeverAsk OfferAction = "never_ask"
	OfferDismiss  OfferAction = "dismiss"
)

// Proposal 描述一条已登记或推导出的会话建议卡完整状态。
type Proposal struct {
	ID               string         `json:"id"`
	ToolCallID       string         `json:"toolCallId,omitempty"`
	OriginSessionID  string         `json:"originSessionId"`
	Initiation       InitiationKind `json:"initiation"`
	Title            string         `json:"title"`
	Prompt           string         `json:"prompt,omitempty"`
	Background       string         `json:"background,omitempty"`
	Summary          string         `json:"summary,omitempty"`
	Context          ContextMode    `json:"context,omitempty"`
	Name             string         `json:"name,omitempty"`
	UseWorktree      bool           `json:"useWorktree,omitempty"`
	Model            string         `json:"model,omitempty"`
	ThinkingEffort   string         `json:"thinkingEffort,omitempty"`
	CreatedAt        int64          `json:"createdAt"`
	Status           ProposalStatus `json:"status"`
	StartedSessionID string         `json:"startedSessionId,omitempty"`
	WorktreePath     string         `json:"worktreePath,omitempty"`
	WorktreeBranch   string         `json:"worktreeBranch,omitempty"`
	LastError        string         `json:"lastError,omitempty"`
}

// CanStart 报告该提案当前是否允许批准启动。
func (p Proposal) CanStart() bool { return p.Status == ProposalPending }

// IsExpired 报告该未开启提案相对当前时间 now 是否已超过 7 天 TTL。
func (p Proposal) IsExpired(now time.Time) bool {
	if p.CreatedAt <= 0 {
		return false
	}
	return now.Sub(time.UnixMilli(p.CreatedAt)) >= ProposalTTL
}

// PendingOffer 描述挂起等待用户决策的 initiation="offer" 审批请求。
type PendingOffer struct {
	ID             string      `json:"id"`
	ToolCallID     string      `json:"toolCallId,omitempty"`
	SessionID      string      `json:"sessionId"`
	Title          string      `json:"title"`
	Prompt         string      `json:"prompt,omitempty"`
	Background     string      `json:"background,omitempty"`
	Summary        string      `json:"summary,omitempty"`
	Context        ContextMode `json:"context,omitempty"`
	Name           string      `json:"name,omitempty"`
	UseWorktree    bool        `json:"useWorktree,omitempty"`
	Model          string      `json:"model,omitempty"`
	ThinkingEffort string      `json:"thinkingEffort,omitempty"`
	CreatedAt      int64       `json:"createdAt"`
	ExpiresAt      int64       `json:"expiresAt,omitempty"`
}

// OfferDecision 携带用户在审批请求卡上的选择与可选工作树/模型/思考档位覆写项。
type OfferDecision struct {
	Action         OfferAction `json:"action"`
	Model          string      `json:"model,omitempty"`
	ThinkingEffort string      `json:"thinkingEffort,omitempty"`
	UseWorktree    *bool       `json:"useWorktree,omitempty"`
}

// SpawnLink 描述已启动派生顶层会话与其源会话之间的关联、工作树与回传/自动归档绑定关系。
type SpawnLink struct {
	ChildSessionID  string `json:"childSessionId"`
	OriginSessionID string `json:"originSessionId"`
	CallIn          string `json:"callIn,omitempty"`
	ProposalID      string `json:"proposalId,omitempty"`
	ToolCallID      string `json:"toolCallId,omitempty"`
	Name            string `json:"name,omitempty"`
	Title           string `json:"title,omitempty"`
	ReportBack      bool   `json:"reportBack,omitempty"`
	AutoArchive     bool   `json:"autoArchive,omitempty"`
	UseWorktree     bool   `json:"useWorktree,omitempty"`
	WorktreePath    string `json:"worktreePath,omitempty"`
	WorktreeBranch  string `json:"worktreeBranch,omitempty"`
	Model           string `json:"model,omitempty"`
	ThinkingEffort  string `json:"thinkingEffort,omitempty"`
	CreatedAt       int64  `json:"createdAt,omitempty"`
	Status          string `json:"status,omitempty"`
	LastReportAt    int64  `json:"lastReportAt,omitempty"`
}

// SummaryCardBadge 描述宿主通用 NativeViewSummaryCard 卡片上的状态徽章。
type SummaryCardBadge struct {
	Label string `json:"label"`
	Tone  string `json:"tone,omitempty"`
}

// SummaryCardField 描述宿主通用 NativeViewSummaryCard 卡片上的键值信息行。
type SummaryCardField struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// SummaryCardAction 描述宿主通用 NativeViewSummaryCard 卡片上的主操作或链接按钮。
type SummaryCardAction struct {
	ID              string         `json:"id"`
	Label           string         `json:"label"`
	Icon            string         `json:"icon,omitempty"`
	Tooltip         string         `json:"tooltip,omitempty"`
	RPCMethod       string         `json:"rpcMethod,omitempty"`
	RPCArgs         map[string]any `json:"rpcArgs,omitempty"`
	HostAction      string         `json:"hostAction,omitempty"`
	Target          string         `json:"target,omitempty"`
	TargetKind      string         `json:"targetKind,omitempty"`
	TargetSessionID string         `json:"targetSessionId,omitempty"`
	Payload         map[string]any `json:"payload,omitempty"`
}

// SummaryCard 描述供宿主通用 NativeViewSummaryCard 原生渲染器消费的卡片协议载荷。
type SummaryCard struct {
	Title         string             `json:"title"`
	Icon          string             `json:"icon,omitempty"`
	Status        string             `json:"status,omitempty"`
	StatusTone    string             `json:"statusTone,omitempty"`
	Badges        []SummaryCardBadge `json:"badges,omitempty"`
	Fields        []SummaryCardField `json:"fields,omitempty"`
	Preview       string             `json:"preview,omitempty"`
	Body          string             `json:"body,omitempty"`
	ErrorText     string             `json:"errorText,omitempty"`
	PrimaryAction *SummaryCardAction `json:"primaryAction,omitempty"`
	LinkAction    *SummaryCardAction `json:"linkAction,omitempty"`
}

// SpawnToolDetails 序列化写入 spawn_session 的 ToolResult.Details 与卡片实时载荷。
type SpawnToolDetails struct {
	ProposalID       string         `json:"proposalId,omitempty"`
	Initiation       InitiationKind `json:"initiation,omitempty"`
	Title            string         `json:"title,omitempty"`
	Prompt           string         `json:"prompt,omitempty"`
	Background       string         `json:"background,omitempty"`
	Summary          string         `json:"summary,omitempty"`
	Context          ContextMode    `json:"context,omitempty"`
	Name             string         `json:"name,omitempty"`
	UseWorktree      bool           `json:"useWorktree,omitempty"`
	Model            string         `json:"model,omitempty"`
	ThinkingEffort   string         `json:"thinkingEffort,omitempty"`
	OriginSessionID  string         `json:"originSessionId,omitempty"`
	StartedSessionID string         `json:"startedSessionId,omitempty"`
	WorktreePath     string         `json:"worktreePath,omitempty"`
	WorktreeBranch   string         `json:"worktreeBranch,omitempty"`
	CreatedAt        int64          `json:"createdAt,omitempty"`
	Status           string         `json:"status,omitempty"`
	ErrorText        string         `json:"errorText,omitempty"`
	SummaryCard      *SummaryCard   `json:"summaryCard,omitempty"`
}

// HandOffToolDetails 序列化写入 hand_off_to_session 的 ToolResult.Details 与卡片载荷。
type HandOffToolDetails struct {
	Title            string       `json:"title,omitempty"`
	Prompt           string       `json:"prompt,omitempty"`
	Name             string       `json:"name,omitempty"`
	UseWorktree      bool         `json:"useWorktree,omitempty"`
	OriginSessionID  string       `json:"originSessionId,omitempty"`
	StartedSessionID string       `json:"startedSessionId,omitempty"`
	WorktreePath     string       `json:"worktreePath,omitempty"`
	WorktreeBranch   string       `json:"worktreeBranch,omitempty"`
	CreatedAt        int64        `json:"createdAt,omitempty"`
	SummaryCard      *SummaryCard `json:"summaryCard,omitempty"`
}

// persistedState 落盘至插件 KV（kvKeyState），在重启后恢复提案状态、防重启动映射与派生回传关系。
type persistedState struct {
	Proposals         []Proposal        `json:"proposals,omitempty"`
	Links             []SpawnLink       `json:"links,omitempty"`
	StartedByProposal map[string]string `json:"startedByProposal,omitempty"`
	WithdrawnIDs      []string          `json:"withdrawnIds,omitempty"`
}

// DismissedStore 线程安全地维护上限 MaxDismissedIDs（200）条的已忽略建议卡 ID 集合。
type DismissedStore struct {
	mu    sync.RWMutex
	order []string
	set   map[string]struct{}
}

// NewDismissedStore 创建已忽略建议卡存储，去重并保留最新 MaxDismissedIDs 条记录。
func NewDismissedStore(initial []string) *DismissedStore {
	s := &DismissedStore{set: make(map[string]struct{})}
	s.Load(initial)
	return s
}

// Load 用指定 ID 切片重置集合，自动去重并按 FIFO 保留最新 MaxDismissedIDs 条。
func (s *DismissedStore) Load(ids []string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.order = s.order[:0]
	clear(s.set)
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := s.set[id]; dup {
			continue
		}
		s.set[id] = struct{}{}
		s.order = append(s.order, id)
	}
	s.trimLocked()
}

// Add 将建议卡 ID 加入已忽略集合；超限时按 FIFO 淘汰最旧项，返回是否实际新增。
func (s *DismissedStore) Add(id string) bool {
	if s == nil {
		return false
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.set[id]; exists {
		return false
	}
	s.set[id] = struct{}{}
	s.order = append(s.order, id)
	s.trimLocked()
	return true
}

// Has 报告 id 是否已存在于忽略集合中。
func (s *DismissedStore) Has(id string) bool {
	if s == nil {
		return false
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.set[id]
	return ok
}

// Clear 清空全部已忽略记录，返回之前是否存在条目。
func (s *DismissedStore) Clear() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	had := len(s.order) > 0
	s.order = s.order[:0]
	clear(s.set)
	return had
}

// Len 返回当前已忽略建议卡条目数。
func (s *DismissedStore) Len() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.order)
}

// Snapshot 返回按写入顺序排列的已忽略 ID 副本（最多 MaxDismissedIDs 条）。
func (s *DismissedStore) Snapshot() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.order) == 0 {
		return nil
	}
	return append([]string(nil), s.order...)
}

func (s *DismissedStore) trimLocked() {
	if len(s.order) <= MaxDismissedIDs {
		return
	}
	drop := len(s.order) - MaxDismissedIDs
	for _, old := range s.order[:drop] {
		delete(s.set, old)
	}
	s.order = append([]string(nil), s.order[drop:]...)
}

// IsValidSpawnName 校验派生会话短名是否仅含小写 ASCII 字母、数字与连字符，首尾为字母数字且长度 <= 24。
func IsValidSpawnName(name string) bool {
	if len(name) == 0 || len(name) > 24 {
		return false
	}
	prevDash := false
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if isAlphaNum {
			prevDash = false
			continue
		}
		if c == '-' && i > 0 && i < len(name)-1 && !prevDash {
			prevDash = true
			continue
		}
		return false
	}
	return true
}

// DeriveSpawnName 在未显式提供短名时从标题提取合规 ASCII 短名（小写字母、数字与连字符，至多 24 字符）。
func DeriveSpawnName(explicit, title string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	var b strings.Builder
	prevDash := true
	for _, r := range strings.ToLower(title) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if unicode.IsLetter(r) || unicode.IsDigit(r) || !prevDash {
			if !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 24 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 24 {
		out = strings.TrimRight(out[:24], "-")
	}
	return out
}

// FreshMessage 按背景在前、任务在后的约定拼接 fresh 模式派生会话首条提示词。
func FreshMessage(background, task string) string {
	bg := strings.TrimSpace(background)
	t := strings.TrimSpace(task)
	if bg == "" {
		return t
	}
	if t == "" {
		return bg
	}
	return "Background (from the session that started this one):\n" + bg + "\n\nTask:\n" + t
}

// HandOffMessage 包装移交新会话的首条提示词，明确告知忽略源会话最新跑题消息并延续剩余计划。
func HandOffMessage(plan string) string {
	p := strings.TrimSpace(plan)
	return strings.Join([]string{
		"The conversation above was handed off to you: the person has moved on to something else in the original session, and you carry on the task that was in progress.",
		"Remaining plan:\n" + p,
		"Continue from where it stopped; do not answer the person's latest message there, it is being handled in the original session.",
	}, "\n\n")
}

// ExcerptRunes 将文本规范化并截断至 maxRunes 个 Unicode 码点以内（超限时末尾补省略号）。
func ExcerptRunes(s string, maxRunes int) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(trimmed) <= maxRunes {
		return trimmed
	}
	runes := []rune(trimmed)
	if maxRunes == 1 {
		return "…"
	}
	return strings.TrimSpace(string(runes[:maxRunes-1])) + "…"
}

// ExtractStreamedTitle 在 spawn_session 参数流式输出期间安全提取已写出的 title 字段。
func ExtractStreamedTitle(input json.RawMessage, partial string) string {
	if len(input) > 0 {
		var obj struct {
			Title string `json:"title"`
		}
		if json.Unmarshal(input, &obj) == nil {
			if t := strings.TrimSpace(obj.Title); t != "" {
				return t
			}
		}
	}
	return extractPartialJSONString(partial, "title")
}

func extractPartialJSONString(raw, key string) string {
	if strings.TrimSpace(raw) == "" || key == "" {
		return ""
	}
	needle := `"` + key + `"`
	for off := 0; off < len(raw); {
		idx := strings.Index(raw[off:], needle)
		if idx < 0 {
			return ""
		}
		pos := off + idx
		if precededByOddBackslashes(raw, pos) {
			off = pos + len(needle)
			continue
		}
		rest := strings.TrimLeft(raw[pos+len(needle):], " \t\r\n")
		if len(rest) == 0 || rest[0] != ':' {
			off = pos + len(needle)
			continue
		}
		rest = strings.TrimLeft(rest[1:], " \t\r\n")
		if len(rest) == 0 || rest[0] != '"' {
			off = pos + len(needle)
			continue
		}
		return unescapePartialJSONString(rest[1:])
	}
	return ""
}

func precededByOddBackslashes(s string, pos int) bool {
	count := 0
	for i := pos - 1; i >= 0 && s[i] == '\\'; i-- {
		count++
	}
	return count%2 == 1
}

func unescapePartialJSONString(body string) string {
	end := len(body)
	for i := 0; i < len(body); i++ {
		if body[i] == '\\' {
			i++
			continue
		}
		if body[i] == '"' {
			end = i
			break
		}
	}
	chunk := trimTrailingIncompleteEscape(body[:end])
	if chunk == "" {
		return ""
	}
	var decoded string
	if err := json.Unmarshal([]byte(`"`+chunk+`"`), &decoded); err == nil {
		return strings.TrimSpace(decoded)
	}
	return strings.TrimSpace(chunk)
}

func trimTrailingIncompleteEscape(s string) string {
	if s == "" {
		return ""
	}
	if idx := strings.LastIndex(s, `\u`); idx >= 0 && len(s)-idx < 6 && !precededByOddBackslashes(s, idx) {
		hexPart := s[idx+2:]
		allHex := true
		for i := 0; i < len(hexPart); i++ {
			c := hexPart[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				allHex = false
				break
			}
		}
		if allHex {
			s = s[:idx]
		}
	}
	if len(s) > 0 && s[len(s)-1] == '\\' && !precededByOddBackslashes(s, len(s)-1) {
		s = s[:len(s)-1]
	}
	return s
}

func formatSessionHandle(name, sessionID string) string {
	name = strings.TrimSpace(name)
	sessionID = strings.TrimSpace(sessionID)
	if name != "" && sessionID != "" && name != sessionID {
		return fmt.Sprintf("%s (%s)", name, sessionID)
	}
	return firstNonEmpty(name, sessionID)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func newShortID(prefix string) string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		hexFallback := fmt.Sprintf("%x", time.Now().UnixNano())
		if prefix == "" {
			return hexFallback
		}
		return prefix + "-" + hexFallback
	}
	hexID := hex.EncodeToString(b[:])
	if prefix == "" {
		return hexID
	}
	return prefix + "-" + hexID
}

func sanitizeSingleLine(s string, maxRunes int) string {
	var b strings.Builder
	prevSpace := true
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == ' ' || r == '\t' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return ExcerptRunes(strings.TrimSpace(b.String()), maxRunes)
}
