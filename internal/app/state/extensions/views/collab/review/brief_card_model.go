// brief_card_model.go 定义 V04 审阅简报卡片的宿主回调契约 Deps、InitialContext/card.updated 严格解析、
// 卡片实体身份过滤与双语只读文案辅助（不依赖旧摘要卡片结构）。
package review

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/egoist/mygo/ui"
)

const (
	intentRelPath          = "review/intent.md"
	cardUpdatedTopic       = "card.updated"
	briefCardMaxFilesShown = 4
	briefCardMaxBgRunes    = 220
	briefCardMaxFocusRunes = 180
)

// Deps 封装宿主在装配期向代码审阅工具卡片注入的受控文件预览回调。
type Deps struct {
	// Preview 在宿主受控预览面板中打开指定会话作用域下的相对路径文件。
	Preview func(sessionID, relPath string) error
}

type briefCardState struct {
	rev             uint64
	callID          string
	sessionID       string
	path            string
	relPath         string
	background      string
	focus           string
	files           []string
	fileCount       int
	hasApprovedPlan bool
	pending         bool
	done            bool
	isError         bool
	errorText       string
}

func (st briefCardState) isPending() bool {
	return !st.isError && st.pending && !st.done
}

func (st briefCardState) canPreviewIntent() bool {
	return !st.isError && !st.isPending() && strings.TrimSpace(st.path) != ""
}

func (st briefCardState) effectiveRelPath() string {
	if rel := normalizeSlashPath(st.relPath); rel != "" {
		return rel
	}
	return intentRelPath
}

func (st briefCardState) hasBody() bool {
	return st.background != "" || st.focus != "" || len(st.files) > 0 || st.canPreviewIntent()
}

type toolCardContextWire struct {
	PaneID    string          `json:"paneId"`
	SessionID string          `json:"sessionId"`
	CallID    string          `json:"callId"`
	ToolName  string          `json:"toolName"`
	Status    string          `json:"status"`
	Summary   string          `json:"summary"`
	Result    string          `json:"result"`
	Pending   bool            `json:"pending"`
	Done      bool            `json:"done"`
	IsError   bool            `json:"isError"`
	Input     json.RawMessage `json:"input"`
	Details   json.RawMessage `json:"details"`
}

type briefDetailsWire struct {
	SurfaceID         string          `json:"surfaceId,omitempty"`
	CallID            string          `json:"callId,omitempty"`
	Path              string          `json:"path,omitempty"`
	RelPath           string          `json:"relPath,omitempty"`
	SessionID         string          `json:"sessionId,omitempty"`
	Background        string          `json:"background,omitempty"`
	Files             []string        `json:"files,omitempty"`
	FileCount         int             `json:"fileCount,omitempty"`
	Focus             string          `json:"focus,omitempty"`
	HasApprovedPlan   bool            `json:"hasApprovedPlan,omitempty"`
	ApprovedPlanTitle string          `json:"approvedPlanTitle,omitempty"`
	ApprovedPlanFile  string          `json:"approvedPlanFile,omitempty"`
	Pending           *bool           `json:"pending,omitempty"`
	Done              *bool           `json:"done,omitempty"`
	IsError           bool            `json:"isError,omitempty"`
	ErrorText         string          `json:"errorText,omitempty"`
	Result            string          `json:"result,omitempty"`
	Summary           string          `json:"summary,omitempty"`
	Details           json.RawMessage `json:"details,omitempty"`
}

func parseInitialBriefState(raw json.RawMessage, fallbackSessionID string) briefCardState {
	st := briefCardState{
		sessionID: strings.TrimSpace(fallbackSessionID),
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return st
	}

	var env toolCardContextWire
	if json.Unmarshal(trimmed, &env) != nil {
		return st
	}
	st.callID = strings.TrimSpace(env.CallID)
	st.sessionID = firstNonEmpty(env.SessionID, st.sessionID)
	st.pending = env.Pending
	st.done = env.Done
	st.isError = env.IsError
	if env.IsError {
		st.errorText = firstNonEmpty(env.Result, env.Summary)
	}
	if !st.done && !st.isError && strings.EqualFold(strings.TrimSpace(env.Status), "running") {
		st.pending = true
	}

	if det, ok := decodeBriefDetails(env.Details); ok {
		applyBriefFields(&st, det)
	} else if det, ok := decodeBriefDetails(trimmed); ok && hasBriefPayloadData(det) {
		applyBriefFields(&st, det)
	}

	if len(bytes.TrimSpace(env.Input)) > 0 {
		mergeFlexInput(&st, env.Input)
	}
	normalizeBriefState(&st)
	return st
}

// applyBriefCardUpdate 按表面、调用与会话实体身份校验 card.updated 载荷，
// 匹配时返回更新后的不可变快照并递增版本号，失配或无效载荷严格忽略。
func applyBriefCardUpdate(cur briefCardState, surfaceID string, payload json.RawMessage) (briefCardState, bool) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return briefCardState{}, false
	}
	var env briefDetailsWire
	if json.Unmarshal(trimmed, &env) != nil {
		return briefCardState{}, false
	}

	// 支持 card.updated 直接携带平铺 BriefDetails，亦兼容包裹一层 details 的增量事件。
	det := env
	if nested, ok := decodeBriefDetails(env.Details); ok {
		det = mergeBriefWire(env, nested)
	}

	// 按卡片实体身份严格过滤，避免多张同名 review_brief 工具卡相互串态。
	incSurf := strings.TrimSpace(det.SurfaceID)
	wantSurf := strings.TrimSpace(surfaceID)
	if incSurf != "" && wantSurf != "" && incSurf != wantSurf {
		return briefCardState{}, false
	}
	if incCall := strings.TrimSpace(det.CallID); incCall != "" && cur.callID != "" && incCall != cur.callID {
		return briefCardState{}, false
	}
	if incSID := strings.TrimSpace(det.SessionID); incSID != "" && cur.sessionID != "" && incSID != cur.sessionID {
		return briefCardState{}, false
	}
	if !hasBriefUpdateSignal(det) {
		return briefCardState{}, false
	}

	next := cur
	next.rev = cur.rev + 1
	if next.callID == "" {
		next.callID = strings.TrimSpace(det.CallID)
	}
	if next.sessionID == "" {
		next.sessionID = strings.TrimSpace(det.SessionID)
	}
	applyBriefFields(&next, det)

	if det.IsError {
		next.isError = true
		next.pending = false
		next.done = true
		next.errorText = firstNonEmpty(det.ErrorText, det.Result, det.Summary, next.errorText)
	} else {
		if det.Pending != nil {
			next.pending = *det.Pending
		}
		if det.Done != nil {
			next.done = *det.Done
		}
		// 收到完整落盘路径且无显式 pending=true 时，自动收敛为已就绪态。
		if strings.TrimSpace(det.Path) != "" && (det.Pending == nil || !*det.Pending) {
			next.pending = false
			next.done = true
			next.isError = false
			next.errorText = ""
		}
	}
	normalizeBriefState(&next)
	return next, true
}

func decodeBriefDetails(raw json.RawMessage) (briefDetailsWire, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return briefDetailsWire{}, false
	}
	var det briefDetailsWire
	if json.Unmarshal(trimmed, &det) != nil {
		return briefDetailsWire{}, false
	}
	return det, true
}

func mergeBriefWire(outer, inner briefDetailsWire) briefDetailsWire {
	out := inner
	out.SurfaceID = firstNonEmpty(inner.SurfaceID, outer.SurfaceID)
	out.CallID = firstNonEmpty(inner.CallID, outer.CallID)
	out.SessionID = firstNonEmpty(inner.SessionID, outer.SessionID)
	out.ErrorText = firstNonEmpty(inner.ErrorText, outer.ErrorText)
	out.Result = firstNonEmpty(inner.Result, outer.Result)
	out.Summary = firstNonEmpty(inner.Summary, outer.Summary)
	if !out.IsError && outer.IsError {
		out.IsError = true
	}
	if out.Pending == nil {
		out.Pending = outer.Pending
	}
	if out.Done == nil {
		out.Done = outer.Done
	}
	return out
}

func hasBriefPayloadData(det briefDetailsWire) bool {
	return strings.TrimSpace(det.Path) != "" ||
		strings.TrimSpace(det.Background) != "" ||
		strings.TrimSpace(det.Focus) != "" ||
		len(det.Files) > 0 ||
		det.FileCount > 0 ||
		det.HasApprovedPlan ||
		strings.TrimSpace(det.ApprovedPlanTitle) != "" ||
		strings.TrimSpace(det.ApprovedPlanFile) != ""
}

func hasBriefUpdateSignal(det briefDetailsWire) bool {
	return hasBriefPayloadData(det) ||
		det.IsError ||
		det.Pending != nil ||
		det.Done != nil ||
		strings.TrimSpace(det.ErrorText) != "" ||
		strings.TrimSpace(det.Result) != ""
}

func applyBriefFields(st *briefCardState, det briefDetailsWire) {
	st.sessionID = firstNonEmpty(det.SessionID, st.sessionID)
	if p := normalizeSlashPath(det.Path); p != "" {
		st.path = p
	}
	if rp := normalizeSlashPath(det.RelPath); rp != "" {
		st.relPath = rp
	}
	if v := strings.TrimSpace(det.Background); v != "" {
		st.background = v
	}
	if len(det.Files) > 0 {
		st.files = normalizeFileList(det.Files)
		st.fileCount = len(st.files)
	}
	if det.FileCount > st.fileCount {
		st.fileCount = det.FileCount
	}
	if v := strings.TrimSpace(det.Focus); v != "" {
		st.focus = v
	}
	if det.HasApprovedPlan || strings.TrimSpace(det.ApprovedPlanTitle) != "" || strings.TrimSpace(det.ApprovedPlanFile) != "" {
		st.hasApprovedPlan = true
	}
}

func mergeFlexInput(st *briefCardState, raw json.RawMessage) {
	var wire map[string]json.RawMessage
	if json.Unmarshal(raw, &wire) != nil {
		return
	}
	if st.background == "" {
		st.background = decodeFlexText(wire["background"])
	}
	if len(st.files) == 0 {
		if files := decodeFlexList(wire["files"]); len(files) > 0 {
			st.files = files
		}
	}
	if st.focus == "" {
		st.focus = decodeFlexText(wire["focus"])
	}
}

func normalizeBriefState(st *briefCardState) {
	if st.fileCount < len(st.files) {
		st.fileCount = len(st.files)
	}
}

func decodeFlexText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var single string
	if json.Unmarshal(raw, &single) == nil {
		return strings.TrimSpace(single)
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		lines := make([]string, 0, len(list))
		for _, item := range list {
			if t := strings.TrimSpace(item); t != "" {
				lines = append(lines, "- "+t)
			}
		}
		return strings.Join(lines, "\n")
	}
	return ""
}

func decodeFlexList(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return normalizeFileList(list)
	}
	var single string
	if json.Unmarshal(raw, &single) == nil {
		parts := strings.FieldsFunc(single, func(r rune) bool {
			return r == '\n' || r == ','
		})
		return normalizeFileList(parts)
	}
	return nil
}

func normalizeFileList(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		clean := normalizeSlashPath(raw)
		if clean == "" {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out
}

func normalizeSlashPath(raw string) string {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return ""
	}
	return strings.ReplaceAll(clean, "\\", "/")
}

func fileBaseName(raw string) string {
	clean := normalizeSlashPath(raw)
	if clean == "" {
		return ""
	}
	return path.Base(clean)
}

func clipRunes(raw string, maxRunes int) string {
	trimmed := strings.TrimSpace(raw)
	runes := []rune(trimmed)
	if len(runes) <= maxRunes {
		return trimmed
	}
	return strings.TrimSpace(string(runes[:maxRunes])) + "…"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func currentUIContext() (c *ui.Context) {
	defer func() { _ = recover() }()
	return ui.Current()
}

func isEnglishLocale(c *ui.Context) bool {
	if c != nil {
		if loc := strings.TrimSpace(c.Locale()); loc != "" {
			return strings.HasPrefix(strings.ToLower(loc), "en")
		}
	}
	return false
}

// briefText 根据当前界面语言返回简报卡片的响应式文案（在响应式闭包内求值，零整树重建）。
func briefText(en bool, zhStr, enStr string) string {
	if en {
		return enStr
	}
	return zhStr
}

func formatFileCount(en bool, n int) string {
	if en {
		if n == 1 {
			return "1 file"
		}
		return fmt.Sprintf("%d files", n)
	}
	return fmt.Sprintf("%d 个文件", n)
}
