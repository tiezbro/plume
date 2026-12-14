// preferences_panel_upgrade.go 负责 preferences.json 面板会话与标签的单轨化升级、稳定 Key/Owner 补齐及 RestoreBlob 解码。
package prefs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	// LegacyPanelKindSideChat 是旧版内建侧边聊天面板在 preferences.json 中落盘的历史标签键。
	LegacyPanelKindSideChat = "side-chat"
	// CanonicalPanelKindSideChat 是纯契约插件 plume.side-chat 的右侧面板槽位键。
	CanonicalPanelKindSideChat = "ext:plume.side-chat:side-chat"
	// LegacyPanelKindSubagents 是旧版内建子智能体面板在 preferences.json 中落盘的历史标签键。
	LegacyPanelKindSubagents = "subagents"
	// CanonicalPanelKindSubagents 是纯契约插件 plume.subagents 的右侧面板槽位键。
	CanonicalPanelKindSubagents = "ext:plume.subagents:subagents"
	// BuiltinPanelOwner 标识 Plume 内建原生面板标签的归属方。
	BuiltinPanelOwner = "builtin"
	// PanelRestoreBlobVersionV1 是现行内建叶子面板 RestoreBlob v1 载荷版本号。
	PanelRestoreBlobVersionV1 = 1
)

// NormalizeLegacyPanelKind 将历史已落盘的协作面板标签（"side-chat"、"subagents"）
// 归一化为纯契约插件槽位键（"ext:plume.side-chat:side-chat"、"ext:plume.subagents:subagents"）。
// 非目标标签原样返回且 changed 为 false，确保不误改轨道二或其他插件标签。
func NormalizeLegacyPanelKind(raw string) (string, bool) {
	switch strings.TrimSpace(raw) {
	case LegacyPanelKindSideChat:
		return CanonicalPanelKindSideChat, true
	case LegacyPanelKindSubagents:
		return CanonicalPanelKindSubagents, true
	default:
		return raw, false
	}
}

// DecodePanelRestoreBlob 将 SavedPanelTab.RestoreBlob 反序列化到 dst。
// raw 为空、纯空白或 JSON null 时返回 nil 且不改动 dst；dst 为 nil 或 JSON 无效时返回错误。
func DecodePanelRestoreBlob(raw json.RawMessage, dst any) error {
	if dst == nil {
		return errors.New("prefs: panel restore blob destination must not be nil")
	}
	cleaned := trimPanelRestoreBlob(raw)
	if len(cleaned) == 0 {
		return nil
	}
	return json.Unmarshal(cleaned, dst)
}

// NormalizeLegacyPanelSessions 扫描并就地归一化内存 PanelSessions 中各会话的面板种类、稳定 Key、Owner、
// ActiveKey 与 RestoreBlob；命中任意需归一化项时返回 true，重复调用严格幂等。
func (p *Preferences) NormalizeLegacyPanelSessions() bool {
	if p == nil || len(p.PanelSessions) == 0 {
		return false
	}
	return upgradeLegacyPanelSessions(nil, p)
}

// legacySavedPanelStateOverlay 仅在加载反序列化边界短暂承接历史 preferences.json 中的面板会话字段（含 activeIdx 与旧标签字段）。
type legacySavedPanelStateOverlay struct {
	ActiveIdx json.RawMessage              `json:"activeIdx,omitempty"`
	ActiveKey string                       `json:"activeKey,omitempty"`
	Tabs      []legacySavedPanelTabOverlay `json:"tabs,omitempty"`
}

// legacySavedPanelTabOverlay 仅在加载反序列化边界短暂承接历史 preferences.json 中扁平存储的面板标签字段。
// 历史扁平字段使用 json.RawMessage 而非值类型，确保即使旧文件写入 ""、0、false 或 null 也能准确检出并触发回写剥离。
type legacySavedPanelTabOverlay struct {
	Key            string          `json:"key,omitempty"`
	Kind           string          `json:"kind"`
	Owner          string          `json:"owner,omitempty"`
	Title          string          `json:"title,omitempty"`
	RestoreVersion int             `json:"restoreVersion,omitempty"`
	RestoreBlob    json.RawMessage `json:"restoreBlob,omitempty"`

	FilePath    json.RawMessage `json:"filePath,omitempty"`
	Dir         json.RawMessage `json:"dir,omitempty"`
	CustomTitle json.RawMessage `json:"customTitle,omitempty"`
	RequestID   json.RawMessage `json:"requestId,omitempty"`
	TurnKey     json.RawMessage `json:"turnKey,omitempty"`
	SingleFile  json.RawMessage `json:"singleFile,omitempty"`
	ScrollY     json.RawMessage `json:"scrollY,omitempty"`
	ShowSource  json.RawMessage `json:"showSource,omitempty"`
	Wrap        json.RawMessage `json:"wrap,omitempty"`
}

func (l *legacySavedPanelTabOverlay) hasLegacyFlatKeys() bool {
	if l == nil {
		return false
	}
	return len(l.FilePath) > 0 ||
		len(l.Dir) > 0 ||
		len(l.CustomTitle) > 0 ||
		len(l.RequestID) > 0 ||
		len(l.TurnKey) > 0 ||
		len(l.SingleFile) > 0 ||
		len(l.ScrollY) > 0 ||
		len(l.ShowSource) > 0 ||
		len(l.Wrap) > 0
}

type legacyDirRestoreBlobV1 struct {
	Dir string `json:"dir,omitempty"`
}

type legacyTerminalRestoreBlobV1 struct {
	Dir         string `json:"dir,omitempty"`
	CustomTitle string `json:"customTitle,omitempty"`
}

type legacyPreviewRestoreBlobV1 struct {
	FilePath   string  `json:"filePath,omitempty"`
	ScrollY    float32 `json:"scrollY,omitempty"`
	ShowSource bool    `json:"showSource,omitempty"`
	Wrap       *bool   `json:"wrap,omitempty"`
}

type legacyPlanRestoreBlobV1 struct {
	Title      string `json:"title,omitempty"`
	FilePath   string `json:"filePath,omitempty"`
	RequestID  string `json:"requestId,omitempty"`
	ShowSource bool   `json:"showSource,omitempty"`
}

type legacyReviewRestoreBlobV1 struct {
	Dir        string `json:"dir,omitempty"`
	Title      string `json:"title,omitempty"`
	TurnKey    string `json:"turnKey,omitempty"`
	SingleFile string `json:"singleFile,omitempty"`
}

func upgradeLegacyPanelSessions(oldSessions map[string]legacySavedPanelStateOverlay, prefs *Preferences) bool {
	if prefs == nil || len(prefs.PanelSessions) == 0 {
		return false
	}
	upgraded := false
	for sid, sess := range prefs.PanelSessions {
		var legacyPtr *legacySavedPanelStateOverlay
		if oldSess, ok := oldSessions[sid]; ok {
			legacyPtr = &oldSess
		}
		normSess, sessChanged, touched := normalizePanelSession(sess, legacyPtr)
		if touched {
			prefs.PanelSessions[sid] = normSess
		}
		if sessChanged {
			upgraded = true
		}
	}
	return upgraded
}

func normalizePanelSession(sess SavedPanelState, legacy *legacySavedPanelStateOverlay) (SavedPanelState, bool, bool) {
	changed := false
	touched := false
	tabs := slices.Clone(sess.Tabs)

	// 预先收集每个首次出现的显式非空 Key，避免前面缺失 Key 的标签自动编号时抢占后面已显式声明的 Key。
	reservedExplicit := collectReservedExplicitTabKeys(tabs)
	usedKeys := make(map[string]struct{}, len(tabs))

	for i := range tabs {
		var legacyTab *legacySavedPanelTabOverlay
		if legacy != nil && i < len(legacy.Tabs) {
			legacyTab = &legacy.Tabs[i]
		}
		normTab, tabChanged, tabTouched := normalizePanelTab(tabs[i], legacyTab, usedKeys, reservedExplicit)
		tabs[i] = normTab
		if tabChanged {
			changed = true
		}
		if tabTouched {
			touched = true
		}
	}
	if len(tabs) == 0 {
		// 因为回写 JSON 时 tabs 带 omitempty 会省略空切片，这里在内存中统一归一化为 nil，
		// 保持首/二次加载 DeepEqual 一致，且不因纯 "tabs":[] 误置 changed=true 触发写盘。
		if sess.Tabs != nil {
			sess.Tabs = nil
			touched = true
		}
	} else if touched {
		sess.Tabs = tabs
	}

	activeChanged := normalizePanelActiveKey(&sess, legacy)
	if activeChanged {
		changed = true
		touched = true
	}
	return sess, changed, touched
}

func normalizePanelTab(
	tab SavedPanelTab,
	legacy *legacySavedPanelTabOverlay,
	usedKeys map[string]struct{},
	reservedExplicit map[string]int,
) (SavedPanelTab, bool, bool) {
	changed := false
	touched := false
	unmigrated := strings.TrimSpace(tab.Key) == "" && strings.TrimSpace(tab.Owner) == "" && tab.RestoreVersion == 0

	// 1. 归一化历史协作面板种类（side-chat / subagents -> ext:plume.*:*）。
	if normKind, ok := NormalizeLegacyPanelKind(tab.Kind); ok {
		tab.Kind = normKind
		changed = true
		touched = true
	}
	kind := strings.TrimSpace(tab.Kind)

	// 2. 先归一化 RestoreBlob，确保后续为 preview 生成 Key 时能优先读取新 RestoreBlob 中的 filePath。
	blobChanged, blobTouched := normalizePanelTabRestoreBlob(&tab, kind, unmigrated, legacy)
	if blobChanged {
		changed = true
	}
	if blobTouched {
		touched = true
	}

	// 3. 补齐并去重稳定 Key（保留不冲突的显式 Key，缺失或冲突时按确定规则生成）。
	if normalizePanelTabKey(&tab, kind, usedKeys, reservedExplicit) {
		changed = true
		touched = true
	}

	// 4. 补齐 Owner（已有保留；ext:<pluginID>:* 取插件 ID；内建原生面板设为 builtin）。
	if normalizePanelTabOwner(&tab, kind) {
		changed = true
		touched = true
	}

	return tab, changed, touched
}

func normalizePanelTabRestoreBlob(
	tab *SavedPanelTab,
	kind string,
	unmigrated bool,
	legacy *legacySavedPanelTabOverlay,
) (bool, bool) {
	changed := false
	touched := false
	hasFlat := legacy.hasLegacyFlatKeys()

	if cleaned := trimPanelRestoreBlob(tab.RestoreBlob); len(cleaned) > 0 {
		// 因为 LoadPreferences 回写磁盘时使用 MarshalIndent，二次读入的 RestoreBlob 含有缩进空白；
		// 这里在内存中将其统一压缩为紧凑 JSON 以保持 DeepEqual 一致，但不因纯空白差异置 changed=true。
		compacted := compactJSONBytes(cleaned)
		if !bytes.Equal(tab.RestoreBlob, compacted) {
			tab.RestoreBlob = compacted
			touched = true
		}
		if tab.RestoreVersion <= 0 {
			tab.RestoreVersion = PanelRestoreBlobVersionV1
			changed = true
			touched = true
		}
		if hasFlat {
			changed = true
		}
		return changed, touched
	}

	if len(tab.RestoreBlob) > 0 {
		tab.RestoreBlob = nil
		changed = true
		touched = true
	}

	if hasFlat {
		changed = true
	}
	shouldPackTitleOnly := unmigrated && (kind == "plan" || kind == "review") && tab.Title != ""
	if hasFlat || shouldPackTitleOnly {
		if blob := buildLegacyPanelRestoreBlob(kind, tab.Title, legacy); len(blob) > 0 {
			tab.RestoreBlob = blob
			tab.RestoreVersion = PanelRestoreBlobVersionV1
			changed = true
			touched = true
		}
	}
	if len(tab.RestoreBlob) == 0 && tab.RestoreVersion != 0 {
		tab.RestoreVersion = 0
		changed = true
		touched = true
	}
	return changed, touched
}

func buildLegacyPanelRestoreBlob(kind string, title string, legacy *legacySavedPanelTabOverlay) json.RawMessage {
	var flat legacySavedPanelTabOverlay
	if legacy != nil {
		flat = *legacy
	}
	switch kind {
	case "files", "git":
		dir, _ := decodeLegacyValue[string](flat.Dir)
		if dir == "" {
			return nil
		}
		return mustMarshalCompactBlob(legacyDirRestoreBlobV1{Dir: dir})
	case "terminal":
		dir, _ := decodeLegacyValue[string](flat.Dir)
		customTitle, _ := decodeLegacyValue[string](flat.CustomTitle)
		if dir == "" && customTitle == "" {
			return nil
		}
		return mustMarshalCompactBlob(legacyTerminalRestoreBlobV1{
			Dir:         dir,
			CustomTitle: customTitle,
		})
	case "preview":
		filePath, _ := decodeLegacyValue[string](flat.FilePath)
		scrollY, _ := decodeLegacyValue[float32](flat.ScrollY)
		showSource, _ := decodeLegacyValue[bool](flat.ShowSource)
		wrap := decodeLegacyPtr[bool](flat.Wrap)
		if filePath == "" && scrollY == 0 && !showSource && wrap == nil {
			return nil
		}
		return mustMarshalCompactBlob(legacyPreviewRestoreBlobV1{
			FilePath:   filePath,
			ScrollY:    scrollY,
			ShowSource: showSource,
			Wrap:       wrap,
		})
	case "plan":
		filePath, _ := decodeLegacyValue[string](flat.FilePath)
		requestID, _ := decodeLegacyValue[string](flat.RequestID)
		showSource, _ := decodeLegacyValue[bool](flat.ShowSource)
		if title == "" && filePath == "" && requestID == "" && !showSource {
			return nil
		}
		return mustMarshalCompactBlob(legacyPlanRestoreBlobV1{
			Title:      title,
			FilePath:   filePath,
			RequestID:  requestID,
			ShowSource: showSource,
		})
	case "review":
		dir, _ := decodeLegacyValue[string](flat.Dir)
		turnKey, _ := decodeLegacyValue[string](flat.TurnKey)
		singleFile, _ := decodeLegacyValue[string](flat.SingleFile)
		if dir == "" && title == "" && turnKey == "" && singleFile == "" {
			return nil
		}
		return mustMarshalCompactBlob(legacyReviewRestoreBlobV1{
			Dir:        dir,
			Title:      title,
			TurnKey:    turnKey,
			SingleFile: singleFile,
		})
	default:
		return nil
	}
}

func collectReservedExplicitTabKeys(tabs []SavedPanelTab) map[string]int {
	reserved := make(map[string]int, len(tabs))
	for i := range tabs {
		key := canonicalTabKey(tabs[i].Key)
		if key == "" {
			continue
		}
		if _, exists := reserved[key]; !exists {
			reserved[key] = i
		}
	}
	return reserved
}

func normalizePanelTabKey(
	tab *SavedPanelTab,
	kind string,
	usedKeys map[string]struct{},
	reservedExplicit map[string]int,
) bool {
	if explicit := canonicalTabKey(tab.Key); explicit != "" {
		if _, exists := usedKeys[explicit]; !exists {
			usedKeys[explicit] = struct{}{}
			if explicit != tab.Key {
				tab.Key = explicit
				return true
			}
			return false
		}
	}

	generated := allocatePanelTabKey(kind, tab.RestoreBlob, usedKeys, reservedExplicit)
	usedKeys[generated] = struct{}{}
	if generated != tab.Key {
		tab.Key = generated
		return true
	}
	return false
}

func allocatePanelTabKey(
	kind string,
	restoreBlob json.RawMessage,
	usedKeys map[string]struct{},
	reservedExplicit map[string]int,
) string {
	isTaken := func(candidate string) bool {
		if _, used := usedKeys[candidate]; used {
			return true
		}
		_, reserved := reservedExplicit[candidate]
		return reserved
	}

	switch kind {
	case "terminal":
		for n := 1; ; n++ {
			candidate := fmt.Sprintf("terminal:%d", n)
			if !isTaken(candidate) {
				return candidate
			}
		}
	case "preview":
		if fp := extractPreviewFilePath(restoreBlob); fp != "" {
			base := "preview:" + fp
			if !isTaken(base) {
				return base
			}
			for n := 2; ; n++ {
				candidate := fmt.Sprintf("%s#%d", base, n)
				if !isTaken(candidate) {
					return candidate
				}
			}
		}
		for n := 1; ; n++ {
			candidate := fmt.Sprintf("preview:%d", n)
			if !isTaken(candidate) {
				return candidate
			}
		}
	default:
		base := kind
		if base == "" {
			base = "tab"
		}
		if !isTaken(base) {
			return base
		}
		for n := 2; ; n++ {
			candidate := fmt.Sprintf("%s:%d", base, n)
			if !isTaken(candidate) {
				return candidate
			}
		}
	}
}

func extractPreviewFilePath(restoreBlob json.RawMessage) string {
	var blob struct {
		FilePath string `json:"filePath"`
	}
	if err := DecodePanelRestoreBlob(restoreBlob, &blob); err != nil {
		return ""
	}
	return strings.TrimSpace(blob.FilePath)
}

func normalizePanelTabOwner(tab *SavedPanelTab, kind string) bool {
	if trimmed := strings.TrimSpace(tab.Owner); trimmed != "" {
		if trimmed != tab.Owner {
			tab.Owner = trimmed
			return true
		}
		return false
	}
	inferred := inferPanelTabOwner(kind)
	if inferred == "" {
		return false
	}
	tab.Owner = inferred
	return true
}

func inferPanelTabOwner(kind string) string {
	if strings.HasPrefix(kind, "ext:") {
		rest := strings.TrimPrefix(kind, "ext:")
		pluginID, _, _ := strings.Cut(rest, ":")
		return strings.TrimSpace(pluginID)
	}
	switch kind {
	case "files", "git", "terminal", "preview", "plan", "review", "tasks", "trace", "skinstudio":
		return BuiltinPanelOwner
	default:
		return ""
	}
}

func normalizePanelActiveKey(sess *SavedPanelState, legacy *legacySavedPanelStateOverlay) bool {
	changed := false
	if legacy != nil && len(bytes.TrimSpace(legacy.ActiveIdx)) > 0 {
		changed = true
	}

	if len(sess.Tabs) == 0 {
		if sess.ActiveKey != "" {
			sess.ActiveKey = ""
			changed = true
		}
		return changed
	}

	if explicit := canonicalTabKey(sess.ActiveKey); explicit != "" && hasPanelTabKey(sess.Tabs, explicit) {
		if explicit != sess.ActiveKey {
			sess.ActiveKey = explicit
			changed = true
		}
		return changed
	}

	targetIdx := 0
	if legacy != nil {
		if idx := decodeLegacyPtr[int](legacy.ActiveIdx); idx != nil && *idx >= 0 && *idx < len(sess.Tabs) {
			targetIdx = *idx
		}
	}
	sess.ActiveKey = sess.Tabs[targetIdx].Key
	return true
}

func hasPanelTabKey(tabs []SavedPanelTab, key string) bool {
	for i := range tabs {
		if tabs[i].Key == key {
			return true
		}
	}
	return false
}

func canonicalTabKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if norm, ok := NormalizeLegacyPanelKind(trimmed); ok {
		return norm
	}
	return trimmed
}

func trimPanelRestoreBlob(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return trimmed
}

func compactJSONBytes(raw json.RawMessage) json.RawMessage {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return bytes.Clone(raw)
	}
	return buf.Bytes()
}

func mustMarshalCompactBlob(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return data
}

func decodeLegacyValue[T any](raw json.RawMessage) (T, bool) {
	var zero T
	cleaned := trimPanelRestoreBlob(raw)
	if len(cleaned) == 0 {
		return zero, false
	}
	var v T
	if err := json.Unmarshal(cleaned, &v); err != nil {
		return zero, false
	}
	return v, true
}

func decodeLegacyPtr[T any](raw json.RawMessage) *T {
	v, ok := decodeLegacyValue[T](raw)
	if !ok {
		return nil
	}
	return &v
}
