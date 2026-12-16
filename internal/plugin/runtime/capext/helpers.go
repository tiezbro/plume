// helpers.go 统一 capext 包内请求载荷编解码、错误映射、标识符安全校验、软链拒绝、通用分页、sessions.peer 扩展及定时任务唯一调度规则辅助。
package capext

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/guard"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/infra/redact"
	"plume/internal/plugin/host/capgate"
)

var (
	posixLocalPathRe = regexp.MustCompile(`(^|[\s"'(\[=])(/(?:Users|home|private|var|tmp|etc|opt|Applications|Volumes|root|srv|mnt)/[^\s"'()\[\]{},;<>:]+|~/[^\s"'()\[\]{},;<>:]+)`)
	winLocalPathRe   = regexp.MustCompile(`(?i)(^|[\s"'(\[=])([a-z]:[\\/][^\s"'()\[\]{},;<>]+|\\\\[^\s"'()\[\]{},;<>]+)`)
)

// DecodePayload 校验并解码标准能力请求的 JSON 对象载荷（遵循 pluginapi.MaxPayloadBytes 上限）。
func DecodePayload(raw json.RawMessage, dst any) error {
	return decodePayloadMax(raw, dst, pluginapi.MaxPayloadBytes)
}

func decodePayloadMax(raw json.RawMessage, dst any, maxBytes int) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		trimmed = []byte("{}")
	}
	if maxBytes > 0 && len(trimmed) > maxBytes {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "capability payload exceeds maximum size")
	}
	if trimmed[0] != '{' {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "capability payload must be a JSON object")
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid capability payload: "+err.Error())
	}
	return nil
}

// MarshalJSON 将能力处理器响应编码为 JSON 原始字节。
func MarshalJSON(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "failed to encode capability response")
	}
	return json.RawMessage(b), nil
}

func marshalResult(ctx context.Context, res any, empty string, err error) (json.RawMessage, error) {
	if err != nil {
		return nil, MapErr(ctx, err)
	}
	if res == nil {
		return json.RawMessage(empty), nil
	}
	return MarshalJSON(res)
}

// MapErr 将底层会话、文件系统与上下文错误统一映射为结构化 *pluginapi.Error。
func MapErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	var pe *pluginapi.Error
	if errors.As(err, &pe) && pe != nil {
		if redacted := redact.Text(pe.Message); redacted != pe.Message {
			cp := *pe
			cp.Message = redacted
			return &cp
		}
		return pe
	}
	if errors.Is(err, context.DeadlineExceeded) || (ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)) {
		return pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "capability operation timed out")
	}
	if errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled)) {
		return pluginapi.NewError(pluginapi.CodeCancelled, "capability operation cancelled")
	}
	msg := redact.Text(err.Error())
	if errors.Is(err, os.ErrNotExist) {
		return pluginapi.NewError(pluginapi.CodeNotFound, msg)
	}
	if errors.Is(err, os.ErrPermission) {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, msg)
	}
	if errors.Is(err, session.ErrNestedChild) ||
		errors.Is(err, session.ErrBadSpawnName) ||
		errors.Is(err, session.ErrBadSpawnCallIn) ||
		errors.Is(err, session.ErrReportNeedsCall) ||
		errors.Is(err, session.ErrArchivedSender) {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, msg)
	}
	if strings.Contains(strings.ToLower(msg), "not found") || strings.Contains(msg, "没有会话") {
		return pluginapi.NewError(pluginapi.CodeNotFound, msg)
	}
	return pluginapi.NewError(pluginapi.CodeHandlerError, msg)
}

// sanitizeEngineText 对暴露给外部插件的智能体描述、名称或错误摘要执行凭据脱敏与本地私有路径抹除。
func sanitizeEngineText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = redact.Text(s)
	s = posixLocalPathRe.ReplaceAllString(s, "${1}[path]")
	s = winLocalPathRe.ReplaceAllString(s, "${1}[path]")
	return pluginapi.SanitizeMessage(s)
}

func sanitizeAuditField(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	return pluginapi.SanitizeMessage(redact.Text(s))
}

// FormatAuditEntry 将脱敏后的能力审计记录格式化为单行日志字符串（仅含元数据与脱敏标识，不含明文载荷）。
func FormatAuditEntry(e AuditEntry) string {
	return fmt.Sprintf("capext plugin=%s cap=%s action=%s turnId=%s rootSessionId=%s ok=%t errCode=%s err=%s",
		sanitizeAuditField(e.PluginID),
		sanitizeAuditField(e.Capability),
		sanitizeAuditField(e.Action),
		sanitizeAuditField(e.TurnID),
		sanitizeAuditField(e.RootSessionID),
		e.OK,
		sanitizeAuditField(e.ErrorCode),
		sanitizeAuditField(e.ErrorSummary),
	)
}

// IsSafeID 校验会话 ID、任务 ID、唤醒 ID、审批 ID 与插件 ID 是否为安全的单段标识符（无控制字符、路径分隔符与目录穿越）。
func IsSafeID(id string) bool {
	if len(id) == 0 || len(id) > 128 || !utf8.ValidString(id) || id == "." || id == ".." {
		return false
	}
	if last := id[len(id)-1]; last == '.' || last == ' ' {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`/\:<>|?*"`, r) {
			return false
		}
	}
	return filepath.Base(id) == id
}

// RejectSymlinks 检查目标路径及工作区根下逐级祖先目录是否包含符号链接，防止经软链越界篡改文件。
func RejectSymlinks(root, rawPath, abs string) error {
	lexical := strings.TrimSpace(rawPath)
	if !filepath.IsAbs(lexical) && root != "" {
		lexical = filepath.Join(root, lexical)
	}
	lexical = filepath.Clean(lexical)
	for _, p := range []string{lexical, abs} {
		if err := capgate.RejectSymlinkNode(p); err != nil {
			return err
		}
	}
	canonRoot := workspace.Canonical(root)
	for _, base := range []string{filepath.Clean(root), canonRoot} {
		rel, err := filepath.Rel(base, lexical)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		cur := canonRoot
		for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
			if seg != "" && seg != "." {
				cur = filepath.Join(cur, seg)
				if err := capgate.RejectSymlinkNode(cur); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return nil
}

func pickFirst(a, b string) string {
	if s := strings.TrimSpace(a); s != "" {
		return s
	}
	return strings.TrimSpace(b)
}

func isLowerAlnum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

func resolvePayloadSessionID(raw json.RawMessage, fallback string) (string, error) {
	var in struct {
		SessionID *string `json:"sessionId,omitempty"`
	}
	if err := DecodePayload(raw, &in); err != nil {
		return "", err
	}
	return resolveSessionID(in.SessionID, fallback)
}

func resolveSessionID(explicit *string, fallback string) (string, error) {
	if explicit != nil {
		id := strings.TrimSpace(*explicit)
		if !IsSafeID(id) {
			return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid or empty sessionId")
		}
		return id, nil
	}
	id := strings.TrimSpace(fallback)
	if !IsSafeID(id) {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessionId is required")
	}
	return id, nil
}

func validateText(raw, op string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, op+" requires non-empty text")
	}
	if !utf8.ValidString(trimmed) || strings.ContainsRune(trimmed, 0) || len(trimmed) > pluginapi.MaxPayloadBytes {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, op+" text is invalid or exceeds size limit")
	}
	return trimmed, nil
}

func clampPage(limit, offset, defLimit, maxLimit int) (int, int, error) {
	if limit < 0 || offset < 0 {
		return 0, 0, pluginapi.NewError(pluginapi.CodeInvalidArgument, "limit and offset must be non-negative")
	}
	if limit == 0 {
		limit = defLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	return limit, offset, nil
}

func validateTitle(title string) error {
	if title == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "title is required")
	}
	if !utf8.ValidString(title) || utf8.RuneCountInString(title) > sessMaxTitleRunes {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "title is invalid or exceeds 256 runes")
	}
	for _, r := range title {
		if r < 0x20 || r == 0x7f {
			return pluginapi.NewError(pluginapi.CodeInvalidArgument, "title contains control character")
		}
	}
	return nil
}

func slicePage[T any](all []T, offset, limit int) []T {
	if offset >= len(all) {
		return []T{}
	}
	end := offset + limit
	if end > len(all) {
		end = len(all)
	}
	out := make([]T, end-offset)
	copy(out, all[offset:end])
	return out
}

func (g *extGateway) resolveWorkspaceScope(ctx context.Context, req capgate.Request) (workspace.Scope, bool) {
	if tc, ok := g.r.LookupCall(req.CallID); ok && tc != nil {
		return tc.Scope, tc.EffectiveReadOnly
	}
	if g.deps.Store != nil && strings.TrimSpace(req.SessionID) != "" {
		if sess, err := g.deps.Store.Get(ctx, strings.TrimSpace(req.SessionID)); err == nil && strings.TrimSpace(sess.CWD) != "" {
			return workspace.Scope{CWD: sess.CWD, DataDir: g.deps.DataDir}, false
		}
	}
	return workspace.Scope{DataDir: g.deps.DataDir}, false
}

func extValidateWorkspaceMutationPath(scope workspace.Scope, depsDataDir string, readOnly bool, rawPath string) (string, error) {
	if readOnly {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "workspace session is read-only")
	}
	if strings.TrimSpace(scope.CWD) == "" {
		if (filepath.IsAbs(rawPath) || strings.HasPrefix(rawPath, "~")) && extTouchesDataDir(scope.DataDir, depsDataDir, workspace.ExpandAndAbs("", rawPath)) {
			return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "operation on Plume data directory is forbidden")
		}
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "active workspace boundary is required")
	}
	if _, escaped := workspace.CheckSymlinkWriteEscape(scope, rawPath); escaped {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "symlink escapes workspace boundary")
	}
	abs := workspace.ExpandAndAbs(scope.CWD, rawPath)
	if abs == "" {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid workspace path")
	}
	if err := RejectSymlinks(scope.CWD, rawPath, abs); err != nil {
		return "", err
	}
	if extTouchesDataDir(scope.DataDir, depsDataDir, abs) || workspace.IsSecretPath(abs) || workspace.IsSensitiveWritePathForRoots([]string{scope.CWD}, abs) {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "operation on protected path is forbidden")
	}
	if !workspace.WithinOrIs(scope.CWD, abs) || workspace.IsProtectedRoot([]string{scope.CWD}, abs) {
		return "", pluginapi.NewError(pluginapi.CodePermissionDenied, "path is outside workspace boundary")
	}
	return abs, nil
}

func extTouchesDataDir(scopeDataDir, depsDataDir, abs string) bool {
	for _, dir := range []string{scopeDataDir, depsDataDir} {
		if strings.TrimSpace(dir) != "" && (workspace.IsDataDirPath(dir, abs) || workspace.WithinOrIs(abs, dir)) {
			return true
		}
	}
	return false
}

const (
	// PeerActionMarkReplied 标识 sessions.peer 将指定来源发往当前会话的未终结来信结清为已回复的动作名。
	PeerActionMarkReplied = "mark_replied"
	// PeerActionStats 标识 sessions.peer 查询限流定向会话对数量与配额上限的动作名。
	PeerActionStats = "stats"
	// PeerLetterChangedRPCMethod 是宿主在 LetterLedger 状态变化时通知 plume.sessions 实时刷新回执卡的 UI RPC 方法名。
	PeerLetterChangedRPCMethod = "receipts.changed"
)

// PeerLetterChangedPayload 描述 LetterLedger 单条回执状态变更后推送给 plume.sessions 的实时刷新载荷。
type PeerLetterChangedPayload struct {
	LetterID      string `json:"letterId"`
	FromSession   string `json:"fromSession"`
	ToSession     string `json:"toSession"`
	ToLabel       string `json:"toLabel,omitempty"`
	ToName        string `json:"toName,omitempty"`
	Preview       string `json:"preview,omitempty"`
	Fate          string `json:"fate"`
	Reason        string `json:"reason,omitempty"`
	UpdatedAtUnix int64  `json:"updatedAtUnix,omitempty"`
}

// PeerStatsResponse 描述 sessions.peer/stats 返回的定向会话对限流计数与容量上限。
type PeerStatsResponse struct {
	ActivePairs int `json:"activePairs"`
	MaxPairs    int `json:"maxPairs"`
}

type peerMarkRepliedRequest struct {
	SessionID       string `json:"sessionId,omitempty"`
	TargetSessionID string `json:"targetSessionId,omitempty"`
	PeerTo          string `json:"peerTo,omitempty"`
	ReportTo        string `json:"reportTo,omitempty"`
	LetterID        string `json:"letterId,omitempty"`
	ReplyRef        string `json:"replyRef,omitempty"`
	Outcome         string `json:"outcome,omitempty"`
}

// HandleLetterLedgerChange 在新来信入队时同步结清收件方此前寄往发件方的未终结来信，覆盖经账本发信的非 send 路径。
func HandleLetterLedgerChange(ledger *delivery.LetterLedger, rec delivery.LetterReceipt) int {
	if ledger == nil || rec.Fate != delivery.LetterQueued {
		return 0
	}
	return peerMarkLettersReplied(ledger, rec.Letter.FromSessionID, rec.Letter.ToSessionID, rec.Letter.ID)
}

// BuildPeerLetterChangedPayload 将 LetterLedger 变更回调收到的单条回执转换为推送给 plume.sessions 的实时载荷。
func BuildPeerLetterChangedPayload(ctx context.Context, store *session.Store, rec delivery.LetterReceipt) PeerLetterChangedPayload {
	toID := strings.TrimSpace(rec.Letter.ToSessionID)
	toLabel, toName := toID, ""
	if store != nil && toID != "" {
		if sum, err := store.Get(ctx, toID); err == nil && sum.ID != "" {
			toLabel = peerSessionLabel(sum)
			toName = peerSpawnName(sum)
		}
	}
	return PeerLetterChangedPayload{
		LetterID:      strings.TrimSpace(rec.Letter.ID),
		FromSession:   strings.TrimSpace(rec.Letter.FromSessionID),
		ToSession:     toID,
		ToLabel:       toLabel,
		ToName:        toName,
		Preview:       truncatePeerRunes(firstPeerLine(rec.Letter.Text), peerPreviewMaxRunes),
		Fate:          string(rec.Fate),
		Reason:        strings.TrimSpace(rec.Reason),
		UpdatedAtUnix: rec.UpdatedAt.Unix(),
	}
}

func (h *peerSessionHandler) peerMarkReplied(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	var in peerMarkRepliedRequest
	if err := DecodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	outcome := strings.ToLower(strings.TrimSpace(in.Outcome))
	if outcome != "" && outcome != "completed" && outcome != "done" {
		return MarshalJSON(map[string]any{"ok": true, "marked": 0})
	}
	replierID := cmp.Or(strings.TrimSpace(in.SessionID), strings.TrimSpace(req.SessionID))
	if replierID == "" || h.deps.LetterLedger == nil {
		return MarshalJSON(map[string]any{"ok": true, "marked": 0})
	}
	marked := 0
	replyRef := strings.TrimSpace(in.ReplyRef)
	if target := strings.TrimSpace(in.TargetSessionID); target != "" {
		marked += peerMarkLettersReplied(h.deps.LetterLedger, replierID, target, cmp.Or(strings.TrimSpace(in.LetterID), replyRef))
	}
	if h.deps.Store != nil {
		if sum, err := h.deps.Store.Get(ctx, replierID); err == nil {
			if originID := peerReportsTo(sum); originID != "" {
				marked += peerMarkLettersReplied(h.deps.LetterLedger, replierID, originID, replyRef)
			}
		}
	}
	if peerTo := strings.TrimSpace(in.PeerTo); peerTo != "" {
		marked += peerMarkLettersReplied(h.deps.LetterLedger, replierID, peerTo, cmp.Or(strings.TrimSpace(in.LetterID), replyRef))
	}
	if reportTo := strings.TrimSpace(in.ReportTo); reportTo != "" {
		marked += peerMarkLettersReplied(h.deps.LetterLedger, replierID, reportTo, replyRef)
	}
	return MarshalJSON(map[string]any{"ok": true, "marked": marked})
}

func (h *peerSessionHandler) peerStats(_ context.Context, _ capgate.Request) (json.RawMessage, error) {
	active := 0
	if h.deps.PeerPacer != nil {
		active = h.deps.PeerPacer.PairCount()
	}
	return MarshalJSON(PeerStatsResponse{
		ActivePairs: active,
		MaxPairs:    guard.PeerPairLRULimit,
	})
}

func peerReportsTo(sum session.Summary) string {
	if sum.SpawnedFromMeta == nil || !sum.SpawnedFromMeta.ReportBack {
		return ""
	}
	return cmp.Or(strings.TrimSpace(sum.SpawnedFromMeta.CallIn), strings.TrimSpace(sum.SpawnedFromMeta.SessionID))
}

// ScheduledTimerStopper 抽象可停止的延迟定时器句柄，便于单测注入虚拟时钟零等待触发。
type ScheduledTimerStopper interface{ Stop() bool }

// ScheduledTurnHost 抽象宿主执行定时唤醒任务、判断会话忙碌态与通知变更所需的最小契约。
type ScheduledTurnHost interface {
	IsSessionBusy(ctx context.Context, sessionID string) bool
	LaunchScheduledTask(ctx context.Context, task pluginapi.ScheduledTask) (sessionID, agentID string, err error)
	OnTasksChanged()
}

// ScheduledSchedulerOptions 配置 ScheduledTaskScheduler 的时钟、扫描周期、启动补跑延迟、新建环境捕获与实时会话态探测。
type ScheduledSchedulerOptions struct {
	Clock               func() time.Time
	TickInterval        time.Duration
	StartupCatchupDelay time.Duration
	AfterFunc           func(d time.Duration, fn func()) ScheduledTimerStopper
	TickCh              <-chan time.Time
	OnCheckDone         func(int)
	CaptureNewTaskEnv   func() (projectID, cwd, agentID string)
	InspectTaskSessions func(ctx context.Context, sessionIDs []string) map[string]pluginapi.ScheduledTaskSessionStatus
}

// ScheduledTasksStorePath 返回持久化定时任务文件的规范路径（<dataDir>/plugins/plume.scheduled/tasks.json）。
func ScheduledTasksStorePath(dataDir string) string {
	if dir := strings.TrimSpace(dataDir); dir != "" {
		return filepath.Join(filepath.Clean(dir), "plugins", ScheduledPluginID, "tasks.json")
	}
	return ""
}

// storedScheduledTask 在持久化任务配置上附带宿主私有周期起算锚点 AnchorAt 与仅内存态的未结算执行代次 activeRunSeq。
// activeRunSeq 不落盘，重启归零，用于确保只有本进程当前调度发起且仍在运行中的那一轮能结算任务状态。
type storedScheduledTask struct {
	pluginapi.ScheduledTask
	AnchorAt     int64 `json:"anchorAt,omitempty"`
	activeRunSeq uint64
}

// scheduledLaunchRecord 追踪单次 triggerTask 飞行中是否已通过 RecordRunStarted 预登记本轮会话。
type scheduledLaunchRecord struct {
	preRecorded bool
	sessionID   string
}

func mergeSavedScheduledEntry(
	prev storedScheduledTask,
	exists bool,
	task pluginapi.ScheduledTask,
	newID func() string,
	nowMs int64,
) storedScheduledTask {
	entry := storedScheduledTask{ScheduledTask: task}
	if entry.ID != "" && exists {
		scheduleChanged := prev.Kind != entry.Kind || prev.DailyTime != entry.DailyTime || prev.IntervalMinutes != entry.IntervalMinutes
		entry.CreatedAt, entry.LastRunAt, entry.LastSessionID = prev.CreatedAt, prev.LastRunAt, prev.LastSessionID
		entry.LastStatus, entry.LastError, entry.UnseenFailure = prev.LastStatus, prev.LastError, prev.UnseenFailure
		entry.activeRunSeq = prev.activeRunSeq
		entry.AgentID = cmp.Or(entry.AgentID, prev.AgentID)
		if entry.ProjectID == "" && entry.CWD == prev.CWD {
			entry.ProjectID = prev.ProjectID
		}
		switch {
		case !entry.Enabled:
			entry.AnchorAt = 0
		case !prev.Enabled || scheduleChanged:
			// 停用转启用或修改调度周期后从当前时刻重新起算下一周期，消除展示与执行分裂。
			entry.AnchorAt = nowMs
		default:
			entry.AnchorAt = prev.AnchorAt
		}
	} else {
		if entry.ID == "" {
			entry.ID = newID()
		}
		entry.CreatedAt = cmp.Or(entry.CreatedAt, nowMs)
		if entry.Enabled {
			entry.AnchorAt = cmp.Or(entry.LastRunAt, entry.CreatedAt)
		}
	}
	entry.CreatedAt, entry.UpdatedAt, entry.NextRunAt = cmp.Or(entry.CreatedAt, nowMs), nowMs, 0
	return entry
}

func scheduledWasMissedWithAnchor(task pluginapi.ScheduledTask, anchorMs int64, now time.Time) bool {
	if !task.Enabled || now.IsZero() {
		return false
	}
	anchor, ok := scheduledTaskAnchor(task, anchorMs, now.Location())
	if !ok {
		return false
	}
	due, ok := ScheduledNextRunAt(task, anchor)
	return ok && !now.Before(due)
}

func computeScheduledNextRunWithAnchor(task pluginapi.ScheduledTask, anchorMs int64, now time.Time) (time.Time, bool) {
	if !task.Enabled || now.IsZero() {
		return time.Time{}, false
	}
	if anchor, ok := scheduledTaskAnchor(task, anchorMs, now.Location()); ok {
		if due, ok := ScheduledNextRunAt(task, anchor); ok && due.After(now) {
			return due, true
		}
	}
	return ScheduledNextRunAt(task, now)
}

func scheduledTaskAnchor(task pluginapi.ScheduledTask, anchorMs int64, loc *time.Location) (time.Time, bool) {
	ts := anchorMs
	if ts <= 0 {
		ts = cmp.Or(task.LastRunAt, task.CreatedAt)
	}
	if ts <= 0 {
		return time.Time{}, false
	}
	if loc == nil {
		loc = time.Local
	}
	return time.UnixMilli(ts).In(loc), true
}

func withScheduledNextRunAt(entry storedScheduledTask, now time.Time) pluginapi.ScheduledTask {
	task := entry.ScheduledTask
	task.NextRunAt = 0
	if next, ok := computeScheduledNextRunWithAnchor(task, entry.AnchorAt, now); ok {
		task.NextRunAt = next.UnixMilli()
	}
	return task
}

func nonNilScheduledTasks(tasks []pluginapi.ScheduledTask) []pluginapi.ScheduledTask {
	if tasks == nil {
		return []pluginapi.ScheduledTask{}
	}
	return tasks
}

func countScheduledUnseenFailures(tasks []pluginapi.ScheduledTask) int {
	unseen := 0
	for _, t := range tasks {
		if t.UnseenFailure {
			unseen++
		}
	}
	return unseen
}

func applyScheduledRunStart(e *storedScheduledTask, sid, aid string, ts int64, keepPreRecorded bool, runSeq uint64) bool {
	// 因为宿主已在启动 Turn 前预登记本轮会话，所以保留分支只补齐新增 AgentID，
	// 严禁把快失败已结算的状态覆写回 running 或重新激活 activeRunSeq。
	if keepPreRecorded {
		if aid != "" && e.AgentID != aid {
			e.AgentID = aid
			return true
		}
		return false
	}
	e.LastRunAt = ts
	e.AnchorAt = ts
	e.LastSessionID = sid
	e.LastStatus = pluginapi.ScheduledTaskStatusRunning
	e.LastError = ""
	e.activeRunSeq = runSeq
	e.AgentID = cmp.Or(aid, e.AgentID)
	return true
}

func applyScheduledTurnFinish(e *storedScheduledTask, sid string, failed bool, errMsg string) bool {
	// 仅允许当前调度绑定且仍在运行中的未结算代次完成单次结算，
	// 拦截同会话普通追问、重复通知、旧轮迟到结果与重启残留 running 态。
	if e.LastSessionID != sid || e.activeRunSeq == 0 || e.LastStatus != pluginapi.ScheduledTaskStatusRunning {
		return false
	}
	e.activeRunSeq = 0
	e.LastStatus = pluginapi.ScheduledTaskStatusDone
	e.LastError = ""
	e.UnseenFailure = failed
	if failed {
		e.LastStatus = pluginapi.ScheduledTaskStatusFailed
		e.LastError = strings.TrimSpace(errMsg)
	}
	return true
}

func applyScheduledSessionDelete(e *storedScheduledTask, sid string) bool {
	if e.LastSessionID != sid {
		return false
	}
	e.LastSessionID = ""
	e.activeRunSeq = 0
	if e.LastStatus == pluginapi.ScheduledTaskStatusRunning {
		e.LastStatus = pluginapi.ScheduledTaskStatusIdle
	}
	return true
}
