// extensions_hub_modals.go 定义扩展中心的技能遮蔽对比、技能编辑/删除确认、连接器工具展开/OAuth 进行中、
// Magpie 资源库同步摘要以及插件配置段预留提取方法。
package extensions

import (
	"context"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/commands/skills"
)

// MagpieSummary 汇总 Magpie 资源库接管后的只读资源同步状态，供连接器与扩展页卡片展示。
type MagpieSummary struct {
	Connected                bool
	RootDir                  string
	SkillCount               int
	GlobalInstructionPresent bool
	GlobalInstructionPath    string
	GlobalInstructionTrunc   bool
	MCPServerCount           int
	MCPSyncStatus            string
}

// PluginReserveEntry 汇总 servers.json 中预留 `plugins` 配置段的单条记录，供 P10 插件预留页只读展示。
type PluginReserveEntry struct {
	PluginID  string
	Enabled   *bool
	EnvCount  int
	ExtraKeys []string
}

// SkillConflictDiffState 记录同名技能遮蔽对比卡片当前展开的对比对与逐行差异结果。
type SkillConflictDiffState struct {
	SkillName          string
	Winner             skills.Skill
	Shadowed           skills.Skill
	Lines              []skills.DiffLine
	LoadError          string
	SwitchingPreferred bool
}

// SkillEditorState 维护单条 SKILL.md 编辑模态弹窗的草稿、焦点与保存状态。
type SkillEditorState struct {
	Open          bool
	SkillName     string
	SkillPath     string
	Scope         skills.SkillScope
	Content       string
	Original      string
	Saving        bool
	Error         string
	FocusField    string
	ContentHandle ui.Element
}

// Dirty 报告编辑弹窗内容是否相对打开时发生变化。
func (e *SkillEditorState) Dirty() bool {
	if e == nil {
		return false
	}
	return e.Content != e.Original
}

// Close 关闭技能编辑弹窗并清空草稿与焦点。
func (e *SkillEditorState) Close() {
	if e == nil {
		return
	}
	e.Open = false
	e.SkillName = ""
	e.SkillPath = ""
	e.Content = ""
	e.Original = ""
	e.Saving = false
	e.Error = ""
	e.FocusField = ""
}

func ensureScroll(dst **ui.ScrollState) *ui.ScrollState {
	if *dst == nil {
		*dst = ui.NewScrollState()
	}
	return *dst
}

func resetScroll(dst **ui.ScrollState) {
	ensureScroll(dst).ScrollTo(0, 0)
}

// HubScrollState 返回扩展中心主滚动容器的非空滚动状态（首次访问时惰性创建）。
func (s *HubState) HubScrollState() *ui.ScrollState {
	if s == nil {
		return ui.NewScrollState()
	}
	return ensureScroll(&s.HubScroll)
}

// ToggleServerToolsExpanded 切换指定 MCP 服务器卡片下方的单工具审批列表展开状态。
func (s *HubState) ToggleServerToolsExpanded(serverID string) {
	if s == nil || strings.TrimSpace(serverID) == "" {
		return
	}
	s.EnsureInit()
	s.ExpandedServerTools[serverID] = !s.ExpandedServerTools[serverID]
}

// SetOAuthInFlight 标记指定远程 MCP 服务器是否正在进行 OAuth 2.0 授权登录。
func (s *HubState) SetOAuthInFlight(serverID string, busy bool) {
	if s == nil || strings.TrimSpace(serverID) == "" {
		return
	}
	s.EnsureInit()
	if !busy {
		delete(s.OAuthInFlight, serverID)
		return
	}
	s.OAuthInFlight[serverID] = true
}

// IsOAuthInFlight 返回指定服务器是否处于 OAuth 授权等待中。
func (s *HubState) IsOAuthInFlight(serverID string) bool {
	if s == nil || len(s.OAuthInFlight) == 0 {
		return false
	}
	return s.OAuthInFlight[serverID]
}

// BeginOAuth 在主线程开启新一代 OAuth 授权流，登记取消句柄并返回单调递增世代号（零锁）。
func (s *HubState) BeginOAuth(serverID string, cancel context.CancelFunc) uint64 {
	if s == nil || strings.TrimSpace(serverID) == "" {
		return 0
	}
	s.EnsureInit()
	s.oauthGenSeq++
	gen := s.oauthGenSeq
	s.OAuthGen[serverID] = gen
	s.OAuthInFlight[serverID] = true
	if cancel != nil {
		s.OAuthCancels[serverID] = cancel
	} else {
		delete(s.OAuthCancels, serverID)
	}
	return gen
}

// FinishOAuth 在主线程按世代号收尾 OAuth 授权流；若已启动更新一代流程则返回 false 防止旧回调误清状态。
func (s *HubState) FinishOAuth(serverID string, gen uint64) bool {
	if s == nil || strings.TrimSpace(serverID) == "" {
		return false
	}
	if cur, ok := s.OAuthGen[serverID]; ok && cur != gen {
		return false
	}
	delete(s.OAuthCancels, serverID)
	s.SetOAuthInFlight(serverID, false)
	return true
}

// CancelOAuth 取消并清理指定服务器的在途 OAuth 授权流程（主线程调用）。
func (s *HubState) CancelOAuth(serverID string) {
	if s == nil || strings.TrimSpace(serverID) == "" {
		return
	}
	if cancel := s.OAuthCancels[serverID]; cancel != nil {
		delete(s.OAuthCancels, serverID)
		cancel()
	}
	s.SetOAuthInFlight(serverID, false)
}

// CancelAllOAuth 取消全部在途 OAuth 授权流程（应用退出时由主线程调用）。
func (s *HubState) CancelAllOAuth() {
	if s == nil {
		return
	}
	for id, cancel := range s.OAuthCancels {
		delete(s.OAuthCancels, id)
		if cancel != nil {
			cancel()
		}
	}
	clear(s.OAuthInFlight)
}

// OpenConflictDiff 选中某对同名冲突技能并记录其逐行差异结果，供虚线框遮蔽对比卡片展示。
func (s *HubState) OpenConflictDiff(group skills.ConflictGroup, shadowed skills.Skill, lines []skills.DiffLine, errText string) {
	if s == nil {
		return
	}
	s.DiffConflict = &SkillConflictDiffState{
		SkillName: group.Name,
		Winner:    group.Winner,
		Shadowed:  shadowed,
		Lines:     append([]skills.DiffLine(nil), lines...),
		LoadError: strings.TrimSpace(errText),
	}
}

// CloseConflictDiff 关闭当前展开的同名冲突差异对比详情。
func (s *HubState) CloseConflictDiff() {
	if s == nil {
		return
	}
	s.DiffConflict = nil
}

// OpenTrashConfirm 打开单条技能移至废纸篓的二次确认弹窗。
func (s *HubState) OpenTrashConfirm(skill skills.Skill) {
	if s == nil {
		return
	}
	cp := skill
	s.TrashTarget = &cp
}

// CloseTrashConfirm 关闭技能删除二次确认弹窗。
func (s *HubState) CloseTrashConfirm() {
	if s == nil {
		return
	}
	s.TrashTarget = nil
}

// OpenSkillEditor 打开单条技能 SKILL.md 的内容编辑弹窗。
func (s *HubState) OpenSkillEditor(skill skills.Skill, rawContent string) {
	if s == nil {
		return
	}
	s.SkillEditor = SkillEditorState{
		Open:       true,
		SkillName:  skill.Name,
		SkillPath:  skill.Path,
		Scope:      skill.Scope,
		Content:    rawContent,
		Original:   rawContent,
		FocusField: "content",
	}
}

// OpenDeleteServerConfirm 打开删除 MCP 服务器的二次确认弹窗。
func (s *HubState) OpenDeleteServerConfirm(cfg mcp.ServerConfig) {
	if s == nil {
		return
	}
	cp := cfg.Clone()
	s.DeleteServerTarget = &cp
}

// CloseDeleteServerConfirm 关闭删除 MCP 服务器二次确认弹窗。
func (s *HubState) CloseDeleteServerConfirm() {
	if s == nil {
		return
	}
	s.DeleteServerTarget = nil
}

// PluginEntriesFromConfig 从用户级 MCP ConfigFile 中提取已无损保留的 `plugins` 配置段摘要，按插件键名排序。
func PluginEntriesFromConfig(cfg mcp.ConfigFile) []PluginReserveEntry {
	if len(cfg.Plugins) == 0 {
		return nil
	}
	keys := make([]string, 0, len(cfg.Plugins))
	for k := range cfg.Plugins {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]PluginReserveEntry, 0, len(keys))
	for _, k := range keys {
		st := cfg.Plugins[k]
		var enabled *bool
		if st.Enabled != nil {
			v := *st.Enabled
			enabled = &v
		}
		var extraKeys []string
		for ek := range st.Extra {
			extraKeys = append(extraKeys, ek)
		}
		sort.Strings(extraKeys)
		out = append(out, PluginReserveEntry{
			PluginID:  k,
			Enabled:   enabled,
			EnvCount:  len(st.Env),
			ExtraKeys: extraKeys,
		})
	}
	return out
}
