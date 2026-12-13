// dispatch.go 提供面向全部 14 类 Contributor 扩展槽的确定性 (Priority, ID) 派发与聚合查询方法。
package plugins

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/environment"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
)

// collectContributors 按注册表内既定的 (Priority, Manifest.ID) 顺序提取所有已启用且实现 T 的插件快照。
func collectContributors[T any](r *Registry) []T {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []T
	for _, e := range r.sorted {
		if !e.enabled {
			continue
		}
		if c, ok := e.plugin.(T); ok {
			out = append(out, c)
		}
	}
	return out
}

// AgentContributors 返回所有已启用的 AgentContributor。
func (r *Registry) AgentContributors() []AgentContributor {
	return collectContributors[AgentContributor](r)
}

// SessionToolFilter 组合全部已启用 AgentContributor 的会话级过滤规则，任一贡献者拒绝即隐藏该工具。
func (r *Registry) SessionToolFilter() agent.SessionToolFilter {
	return func(sessionID string, t agent.Tool) bool {
		if r == nil || t == nil {
			return true
		}
		name := t.Definition().Name
		for _, ac := range r.AgentContributors() {
			if !ac.AllowToolForSession(sessionID, name) {
				return false
			}
		}
		return true
	}
}

// StageLayoutContributors 返回所有已启用的 StageLayoutContributor。
func (r *Registry) StageLayoutContributors() []StageLayoutContributor {
	return collectContributors[StageLayoutContributor](r)
}

// ActiveStageLayout 返回首个处于激活状态（IsStageActive 为真）的舞台布局贡献者。
func (r *Registry) ActiveStageLayout() StageLayoutContributor {
	for _, sl := range r.StageLayoutContributors() {
		if sl.IsStageActive() {
			return sl
		}
	}
	return nil
}

// ActiveStageSessionID 返回当前激活舞台布局贡献者解析出的焦点会话 ID；无激活贡献者时返回空串。
func (r *Registry) ActiveStageSessionID() string {
	if sl := r.ActiveStageLayout(); sl != nil {
		return sl.ActiveSessionID()
	}
	return ""
}

// VisibleStageSessionIDs 返回当前激活舞台布局贡献者报告的所有屏上可见会话 ID；无激活贡献者时返回 nil。
func (r *Registry) VisibleStageSessionIDs() []string {
	if sl := r.ActiveStageLayout(); sl != nil {
		return sl.VisibleSessionIDs()
	}
	return nil
}

// SidebarContributors 返回所有已启用的 SidebarContributor（含内置与外部）。
func (r *Registry) SidebarContributors() []SidebarContributor {
	return collectMergedContributors[SidebarContributor](r, false)
}

// SidebarBadges 按确定性顺序聚合全部侧栏贡献者为目标会话提供的角标。
func (r *Registry) SidebarBadges(req SidebarSessionReq, m locales.Messages) []SidebarBadge {
	var out []SidebarBadge
	for _, sc := range r.SidebarContributors() {
		out = append(out, sc.SessionBadges(req, m)...)
	}
	return out
}

// SidebarMenuItems 按确定性顺序聚合全部侧栏贡献者为目标会话提供的上下文菜单项。
func (r *Registry) SidebarMenuItems(req SidebarSessionReq, m locales.Messages) []SidebarMenuItem {
	var out []SidebarMenuItem
	for _, sc := range r.SidebarContributors() {
		out = append(out, sc.SessionMenuItems(req, m)...)
	}
	return out
}

// InterceptSidebarClick 依次询问侧栏贡献者是否接管本次会话行点击，首个返回 true 即短路。
func (r *Registry) InterceptSidebarClick(sessionID string, mods ui.Modifiers) bool {
	for _, sc := range r.SidebarContributors() {
		if sc.InterceptSessionClick(sessionID, mods) {
			return true
		}
	}
	return false
}

// ChatCardContributors 返回所有已启用的 ChatCardContributor（含内置与外部）。
func (r *Registry) ChatCardContributors() []ChatCardContributor {
	return collectMergedContributors[ChatCardContributor](r, false)
}

// FindToolCardContributor 返回首个声明接管目标工具调用卡片渲染的贡献者。
func (r *Registry) FindToolCardContributor(req ToolCardReq) ChatCardContributor {
	for _, cc := range r.ChatCardContributors() {
		if cc.MatchToolCard(req) {
			return cc
		}
	}
	return nil
}

// FindDeliveryRowContributor 返回首个声明接管目标后台投递行渲染的贡献者。
func (r *Registry) FindDeliveryRowContributor(req DeliveryRowReq) ChatCardContributor {
	for _, cc := range r.ChatCardContributors() {
		if cc.MatchDeliveryRow(req) {
			return cc
		}
	}
	return nil
}

// PanelTabContributor 派发方法定义于 dispatch_panel.go。

// CommandContributors 返回所有已启用的 CommandContributor（含内置与外部）。
func (r *Registry) CommandContributors() []CommandContributor {
	return collectMergedContributors[CommandContributor](r, false)
}

// CmdKEntries 聚合全部已启用插件贡献的 Cmd+K 动作条目。
func (r *Registry) CmdKEntries(sessionID string, m locales.Messages) []PluginCmdKEntry {
	var out []PluginCmdKEntry
	for _, cc := range r.CommandContributors() {
		out = append(out, cc.CmdKEntries(sessionID, m)...)
	}
	return out
}

// SlashCommands 聚合全部已启用插件贡献的斜杠命令菜单条目。
func (r *Registry) SlashCommands(m locales.Messages) []commands.Entry {
	var out []commands.Entry
	for _, cc := range r.CommandContributors() {
		out = append(out, cc.SlashCommands(m)...)
	}
	return out
}

// HandleGlobalShortcut 按确定性顺序派发全局快捷键，首个返回 true 的贡献者消费该快捷键。
func (r *Registry) HandleGlobalShortcut(activeSessionID string) bool {
	for _, cc := range r.CommandContributors() {
		if cc.HandleGlobalShortcut(activeSessionID) {
			return true
		}
	}
	return false
}

// HasSlashCommand 报告任意已启用插件是否声明了指定名称的斜杠命令（忽略大小写与前导 /）。
func (r *Registry) HasSlashCommand(name string) bool {
	target := strings.TrimPrefix(strings.TrimSpace(name), "/")
	if target == "" {
		return false
	}
	for _, entry := range r.SlashCommands(locales.Messages{}) {
		if strings.EqualFold(strings.TrimSpace(entry.Name), target) {
			return true
		}
	}
	return false
}

// ExecuteSlashCommand 按确定性顺序询问实现了 SlashCommandExecutor 的已启用插件（含外部贡献者）执行斜杠命令。
func (r *Registry) ExecuteSlashCommand(sessionID, name, args string) bool {
	for _, ex := range collectMergedContributors[SlashCommandExecutor](r, false) {
		if ex.ExecuteSlashCommand(sessionID, name, args) {
			return true
		}
	}
	return false
}

// MentionContributors 返回所有已启用的 MentionContributor（含内置与外部）。
func (r *Registry) MentionContributors() []MentionContributor {
	return collectMergedContributors[MentionContributor](r, false)
}

// MentionRevision 汇总已启用 MentionContributor 数量及各贡献者动态版本号，供输入框 @ 补全缓存判重。
func (r *Registry) MentionRevision() uint64 {
	contribs := r.MentionContributors()
	var h uint64 = 14695981039346656037
	const prime uint64 = 1099511628211
	h = (h ^ uint64(len(contribs))) * prime
	for _, mc := range contribs {
		if vp, ok := mc.(MentionVersionProvider); ok {
			h = (h ^ vp.MentionVersion()) * prime
		}
	}
	return h
}

// MentionItems 聚合全部 @ 提及候选项并按 (Priority, ID) 稳定排序。
func (r *Registry) MentionItems(req MentionQuery, m locales.Messages) []MentionItem {
	var out []MentionItem
	for _, mc := range r.MentionContributors() {
		out = append(out, mc.MentionItems(req, m)...)
	}
	slices.SortStableFunc(out, func(a, b MentionItem) int {
		if c := cmp.Compare(a.Priority, b.Priority); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

// SelectionActionContributors 返回所有已启用的 SelectionActionContributor（含内置与外部）。
func (r *Registry) SelectionActionContributors() []SelectionActionContributor {
	return collectMergedContributors[SelectionActionContributor](r, false)
}

// SelectionActions 聚合划选文本悬浮工具栏中的全部插件动作按钮。
func (r *Registry) SelectionActions(req SelectionActionReq, m locales.Messages) []SelectionActionItem {
	var out []SelectionActionItem
	for _, sc := range r.SelectionActionContributors() {
		out = append(out, sc.SelectionActions(req, m)...)
	}
	return out
}

// QueueActionContributors 返回所有已启用的 QueueActionContributor（含内置与外部）。
func (r *Registry) QueueActionContributors() []QueueActionContributor {
	return collectMergedContributors[QueueActionContributor](r, false)
}

// QueueActions 聚合排队消息条「更多」菜单中的全部插件扩展动作。
func (r *Registry) QueueActions(req QueueActionReq, m locales.Messages) []QueueActionItem {
	var out []QueueActionItem
	for _, qc := range r.QueueActionContributors() {
		out = append(out, qc.QueueActions(req, m)...)
	}
	return out
}

// ComposerAboveContributors 返回所有已启用的 ComposerAboveContributor（含内置与外部）。
func (r *Registry) ComposerAboveContributors() []ComposerAboveContributor {
	return collectMergedContributors[ComposerAboveContributor](r, false)
}

// BuildComposerAbove 按确定性顺序渲染聊天输入框上方的全部插件扩展条。
func (r *Registry) BuildComposerAbove(m locales.Messages, req ComposerAboveReq) {
	for _, cc := range r.ComposerAboveContributors() {
		cc.BuildComposerAbove(m, req)
	}
}

// EnvironmentSectionContributors 返回所有已启用的 EnvironmentSectionContributor（含内置与外部）。
func (r *Registry) EnvironmentSectionContributors() []EnvironmentSectionContributor {
	return collectMergedContributors[EnvironmentSectionContributor](r, false)
}

// EnvironmentSections 聚合全部插件向会话环境卡片贡献的扩展分区快照。
func (r *Registry) EnvironmentSections(req EnvironmentSectionReq, m locales.Messages) []environment.SectionSnapshot {
	var out []environment.SectionSnapshot
	for _, ec := range r.EnvironmentSectionContributors() {
		out = append(out, ec.EnvironmentSections(req, m)...)
	}
	return out
}

// RailPageContributors 返回所有已启用的 RailPageContributor（含内置与外部）。
func (r *Registry) RailPageContributors() []RailPageContributor {
	return collectMergedContributors[RailPageContributor](r, false)
}

// RailPages 聚合全部插件注册的活动栏顶层页面并按 (Order, ID) 稳定排序。
func (r *Registry) RailPages(m locales.Messages) []RailPageSpec {
	var out []RailPageSpec
	for _, rc := range r.RailPageContributors() {
		out = append(out, rc.RailPages(m)...)
	}
	slices.SortStableFunc(out, func(a, b RailPageSpec) int {
		if c := cmp.Compare(a.Order, b.Order); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

// RailPageContributorFor 返回声明了指定活动栏页面 pageID 的首个已启用贡献者。
func (r *Registry) RailPageContributorFor(pageID string, m locales.Messages) RailPageContributor {
	if pageID == "" {
		return nil
	}
	for _, rc := range r.RailPageContributors() {
		for _, spec := range rc.RailPages(m) {
			if spec.ID == pageID {
				return rc
			}
		}
	}
	return nil
}

// NotificationContributors 返回所有已启用的 NotificationContributor（含内置与外部）。
func (r *Registry) NotificationContributors() []NotificationContributor {
	return collectMergedContributors[NotificationContributor](r, false)
}

// NotificationItems 聚合全部插件通知条目并按 (Priority, ID) 稳定排序。
func (r *Registry) NotificationItems(m locales.Messages) []NotificationItem {
	var out []NotificationItem
	for _, nc := range r.NotificationContributors() {
		out = append(out, nc.NotificationItems(m)...)
	}
	slices.SortStableFunc(out, func(a, b NotificationItem) int {
		if c := cmp.Compare(a.Priority, b.Priority); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

// SettingsContributorFor 返回指定插件的设置表单贡献者（优先查内置插件，未命中时回落至外部设置页提供者）。
func (r *Registry) SettingsContributorFor(pluginID string) SettingsContributor {
	if p, ok := r.Plugin(pluginID); ok {
		sc, _ := p.(SettingsContributor)
		return sc
	}
	return findExternalSettingsContributor(r, pluginID)
}

// GeneralSettingsContributors 返回所有已启用且向「设置 › 常规」贡献配置行的内置插件。
func (r *Registry) GeneralSettingsContributors() []GeneralSettingsContributor {
	return collectContributors[GeneralSettingsContributor](r)
}

// SettingsOverlayContributors 返回所有已启用且实现 SettingsOverlayContributor 的插件贡献者。
func (r *Registry) SettingsOverlayContributors() []SettingsOverlayContributor {
	return collectContributors[SettingsOverlayContributor](r)
}

// AllSettingsOverlayContributors 返回全部已注册（含已禁用）实现 SettingsOverlayContributor 的插件，供关闭/切换设置页时彻底清态。
func (r *Registry) AllSettingsOverlayContributors() []SettingsOverlayContributor {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []SettingsOverlayContributor
	for _, e := range r.sorted {
		if soc, ok := e.plugin.(SettingsOverlayContributor); ok {
			out = append(out, soc)
		}
	}
	return out
}

// SettingsOverlayContributorFor 返回指定插件的设置浮层贡献者。
func (r *Registry) SettingsOverlayContributorFor(pluginID string) SettingsOverlayContributor {
	p, ok := r.Plugin(pluginID)
	if !ok {
		return nil
	}
	soc, _ := p.(SettingsOverlayContributor)
	return soc
}
