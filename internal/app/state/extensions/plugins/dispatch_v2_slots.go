// dispatch_v2_slots.go 提供 Plugin v2 扩展槽（code_block、document_viewer、request_card、conversation_card、
// composer_item/hint、turn_footer/reply_action、rail_meter 与 terminal_opener/runner）在 Registry 上的统一聚合与派发方法。
package plugins

import (
	"cmp"
	"slices"

	"plume/internal/infra/locales"
)

// CodeBlockContributors 返回全部已启用的围栏代码块贡献者（含内置与外部）。
func (r *Registry) CodeBlockContributors() []CodeBlockContributor {
	return collectMergedContributors[CodeBlockContributor](r, false)
}

// FindCodeBlockContributor 返回首个声明接管目标围栏代码块的贡献者。
func (r *Registry) FindCodeBlockContributor(req CodeBlockReq) CodeBlockContributor {
	for _, cb := range r.CodeBlockContributors() {
		if cb.MatchCodeBlock(req) {
			return cb
		}
	}
	return nil
}

// DocumentViewerContributors 返回全部已启用的文档查看器贡献者（含内置与外部）。
func (r *Registry) DocumentViewerContributors() []DocumentViewerContributor {
	return collectMergedContributors[DocumentViewerContributor](r, false)
}

// FindDocumentViewerContributor 返回首个声明接管目标文件只读预览的贡献者。
func (r *Registry) FindDocumentViewerContributor(req DocumentViewerReq) DocumentViewerContributor {
	for _, dv := range r.DocumentViewerContributors() {
		if dv.MatchDocumentViewer(req) {
			return dv
		}
	}
	return nil
}

// CleanupDocumentViewer 通知全部文档查看器贡献者（含已热停用外部适配器）主动卸载指定 viewerID 关联的视图资源。
func (r *Registry) CleanupDocumentViewer(viewerID string) {
	if r == nil || viewerID == "" {
		return
	}
	r.mu.RLock()
	var builtins []DocumentViewerCleanupContributor
	for _, e := range r.sorted {
		if dc, ok := e.plugin.(DocumentViewerCleanupContributor); ok {
			builtins = append(builtins, dc)
		}
	}
	r.mu.RUnlock()
	for _, dc := range builtins {
		dc.CleanupDocumentViewer(viewerID)
	}
	for _, entry := range snapshotExternalEntries(r) {
		if dc, ok := entry.contributor.(DocumentViewerCleanupContributor); ok {
			dc.CleanupDocumentViewer(viewerID)
		}
	}
}

// RequestCardContributors 返回全部已启用的人工审批/提问卡片贡献者（含内置与外部）。
func (r *Registry) RequestCardContributors() []RequestCardContributor {
	return collectMergedContributors[RequestCardContributor](r, false)
}

// FindRequestCardContributor 返回首个声明接管目标审批/提问请求的贡献者。
func (r *Registry) FindRequestCardContributor(req RequestCardReq) RequestCardContributor {
	for _, rc := range r.RequestCardContributors() {
		if rc.MatchRequestCard(req) {
			return rc
		}
	}
	return nil
}

// CleanupRequestCard 通知全部请求卡片贡献者（含已热停用外部适配器）在审批/提问结算或取消时立即卸载对应视图。
func (r *Registry) CleanupRequestCard(requestID string) {
	if r == nil || requestID == "" {
		return
	}
	r.mu.RLock()
	var builtins []RequestCardCleanupContributor
	for _, e := range r.sorted {
		if rc, ok := e.plugin.(RequestCardCleanupContributor); ok {
			builtins = append(builtins, rc)
		}
	}
	r.mu.RUnlock()
	for _, rc := range builtins {
		rc.CleanupRequestCard(requestID)
	}
	for _, entry := range snapshotExternalEntries(r) {
		if rc, ok := entry.contributor.(RequestCardCleanupContributor); ok {
			rc.CleanupRequestCard(requestID)
		}
	}
}

// ConversationCardContributors 返回全部已启用的对话流富卡片贡献者（含内置与外部）。
func (r *Registry) ConversationCardContributors() []ConversationCardContributor {
	return collectMergedContributors[ConversationCardContributor](r, false)
}

// HasConversationCards 报告当前是否存在至少一个面向目标会话的对话流富卡片。
func (r *Registry) HasConversationCards(sessionID string) bool {
	for _, cc := range r.ConversationCardContributors() {
		if cc.HasConversationCards(sessionID) {
			return true
		}
	}
	return false
}

// BuildConversationCards 依次渲染全部已启用贡献者提供的对话流富卡片，任一渲染成功返回 true。
func (r *Registry) BuildConversationCards(req ConversationCardReq) bool {
	rendered := false
	for _, cc := range r.ConversationCardContributors() {
		if cc.BuildConversationCards(req) {
			rendered = true
		}
	}
	return rendered
}

// ComposerSlotContributors 返回全部已启用的输入框工具项与提示条贡献者（含内置与外部）。
func (r *Registry) ComposerSlotContributors() []ComposerSlotContributor {
	return collectMergedContributors[ComposerSlotContributor](r, false)
}

// BuildComposerItems 依次渲染输入框工具区中的扩展项，任一有内容输出返回 true。
func (r *Registry) BuildComposerItems(sessionID string) bool {
	rendered := false
	for _, cs := range r.ComposerSlotContributors() {
		if cs.BuildComposerItems(sessionID) {
			rendered = true
		}
	}
	return rendered
}

// HasComposerHint 报告当前是否存在至少一个面向输入框提示区的原生轻槽位贡献。
func (r *Registry) HasComposerHint(sessionID string) bool {
	for _, cs := range r.ComposerSlotContributors() {
		if cs.HasComposerHint(sessionID) {
			return true
		}
	}
	return false
}

// BuildComposerHint 依次渲染输入框提示区中的扩展提示，任一有内容输出返回 true。
func (r *Registry) BuildComposerHint(sessionID string) bool {
	rendered := false
	for _, cs := range r.ComposerSlotContributors() {
		if cs.BuildComposerHint(sessionID) {
			rendered = true
		}
	}
	return rendered
}

// TurnSlotContributors 返回全部已启用的助手回复页脚与操作条贡献者（含内置与外部）。
func (r *Registry) TurnSlotContributors() []TurnSlotContributor {
	return collectMergedContributors[TurnSlotContributor](r, false)
}

// HasTurnFooter 报告当前是否存在至少一个面向助手回复页脚的原生轻槽位贡献。
func (r *Registry) HasTurnFooter(sessionID string) bool {
	for _, ts := range r.TurnSlotContributors() {
		if ts.HasTurnFooter(sessionID) {
			return true
		}
	}
	return false
}

// BuildTurnFooter 依次渲染助手回复页脚扩展槽，任一有内容输出返回 true。
func (r *Registry) BuildTurnFooter(sessionID string) bool {
	rendered := false
	for _, ts := range r.TurnSlotContributors() {
		if ts.BuildTurnFooter(sessionID) {
			rendered = true
		}
	}
	return rendered
}

// BuildReplyActions 依次渲染助手回复操作条扩展槽，任一有内容输出返回 true。
func (r *Registry) BuildReplyActions(sessionID string) bool {
	rendered := false
	for _, ts := range r.TurnSlotContributors() {
		if ts.BuildReplyActions(sessionID) {
			rendered = true
		}
	}
	return rendered
}

// TerminalOpeners 返回全部已启用的终端打开接管贡献者（含内置与外部）；同优先级下外部优先且后注册者优先。
func (r *Registry) TerminalOpeners() []TerminalOpenerContributor {
	return collectMergedContributors[TerminalOpenerContributor](r, true)
}

// OpenTerminal 依次询问已启用的 terminal_opener 贡献者接管新建终端动作；首个返回 handled=true 即短路。
func (r *Registry) OpenTerminal(req TerminalOpenReq) (bool, error) {
	for _, opener := range r.TerminalOpeners() {
		if handled, err := opener.OpenTerminal(req); handled {
			return true, err
		}
	}
	return false, nil
}

// TerminalRunners 返回全部已启用的终端运行接管贡献者（含内置与外部）；同优先级下外部优先且后注册者优先。
func (r *Registry) TerminalRunners() []TerminalRunnerContributor {
	return collectMergedContributors[TerminalRunnerContributor](r, true)
}

// RunInTerminal 依次询问已启用的 terminal_runner 贡献者接管在终端运行命令；首个返回 handled=true 即短路。
func (r *Registry) RunInTerminal(req TerminalRunReq) (bool, error) {
	for _, runner := range r.TerminalRunners() {
		if handled, err := runner.RunInTerminal(req); handled {
			return true, err
		}
	}
	return false, nil
}

// RailMeterContributors 返回全部已启用的左侧栏环形指标贡献者（含内置与外部）。
func (r *Registry) RailMeterContributors() []RailMeterContributor {
	return collectMergedContributors[RailMeterContributor](r, false)
}

// RailMeters 汇总全部已启用贡献者发布的左侧栏环形指标，按 Order 升序稳定排列。
func (r *Registry) RailMeters() []RailMeterItem {
	contribs := r.RailMeterContributors()
	if len(contribs) == 0 {
		return nil
	}
	var out []RailMeterItem
	for _, c := range contribs {
		out = append(out, c.RailMeters()...)
	}
	slices.SortStableFunc(out, func(a, b RailMeterItem) int {
		if c := cmp.Compare(a.Order, b.Order); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

// RailPageSidebarContributors 返回全部已启用的自定义页面左侧栏贡献者（含内置与外部）。
func (r *Registry) RailPageSidebarContributors() []RailPageSidebarContributor {
	return collectMergedContributors[RailPageSidebarContributor](r, false)
}

// RailPageSidebarContributorFor 返回为目标独立页 pageID 提供自定义左侧主侧边栏的已启用贡献者；
// 优先复用声明该 pageID 的 RailPageContributor，未命中时再按确定性顺序回落查找。
func (r *Registry) RailPageSidebarContributorFor(pageID string, m locales.Messages) RailPageSidebarContributor {
	if r == nil || pageID == "" {
		return nil
	}
	if rc := r.RailPageContributorFor(pageID, m); rc != nil {
		if sc, ok := rc.(RailPageSidebarContributor); ok && sc.HasRailPageSidebar(pageID) {
			return sc
		}
	}
	for _, sc := range r.RailPageSidebarContributors() {
		if sc.HasRailPageSidebar(pageID) {
			return sc
		}
	}
	return nil
}

// TranscriptStatusContributors 返回全部已启用的对话流上下文尾部状态贡献者（含内置与外部）。
func (r *Registry) TranscriptStatusContributors() []TranscriptStatusContributor {
	return collectMergedContributors[TranscriptStatusContributor](r, false)
}

// HasTranscriptStatus 报告当前会话是否存在需要在对话流上下文尾部渲染的独立状态行。
func (r *Registry) HasTranscriptStatus(sessionID string, isChild bool) bool {
	for _, tc := range r.TranscriptStatusContributors() {
		if tc.HasTranscriptStatus(sessionID, isChild) {
			return true
		}
	}
	return false
}

// TranscriptStatusGroups 按对话回合收集全部状态胶囊挂载锚点；未实现按回合分组的旧贡献者自动回退到末尾分组（RoundIdx=-1）。
func (r *Registry) TranscriptStatusGroups(sessionID string, isChild bool, rounds []TranscriptRoundRef) []TranscriptStatusGroup {
	type groupID struct {
		roundIdx int
		key      string
	}
	var groups []TranscriptStatusGroup
	byKey := map[groupID]int{}
	for _, tc := range r.TranscriptStatusContributors() {
		if rc, ok := tc.(RoundTranscriptStatusContributor); ok {
			for _, g := range rc.TranscriptStatusGroups(sessionID, isChild, rounds) {
				k := groupID{roundIdx: g.RoundIdx, key: g.GroupKey}
				if idx, exists := byKey[k]; exists {
					groups[idx].TaskIDs = append(groups[idx].TaskIDs, g.TaskIDs...)
				} else {
					byKey[k] = len(groups)
					cp := g
					cp.TaskIDs = append([]string(nil), g.TaskIDs...)
					groups = append(groups, cp)
				}
			}
			continue
		}
		if tc.HasTranscriptStatus(sessionID, isChild) {
			k := groupID{roundIdx: -1}
			if _, exists := byKey[k]; !exists {
				byKey[k] = len(groups)
				groups = append(groups, TranscriptStatusGroup{RoundIdx: -1})
			}
		}
	}
	return groups
}

// BuildTranscriptStatus 按确定性顺序在对话流上下文中渲染全部插件状态胶囊。
func (r *Registry) BuildTranscriptStatus(m locales.Messages, req TranscriptStatusReq) {
	for _, tc := range r.TranscriptStatusContributors() {
		tc.BuildTranscriptStatus(m, req)
	}
}

// ComposerAboveSignature 返回当前已启用 ComposerAboveContributor 集合的轻量结构签名，供宿主收敛重建订阅。
func (r *Registry) ComposerAboveSignature() uint64 {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	const fnvPrime uint64 = 1099511628211
	h := uint64(14695981039346656037)
	mixStr := func(s string) {
		for i := 0; i < len(s); i++ {
			h = (h ^ uint64(s[i])) * fnvPrime
		}
		h = (h ^ 0xff) * fnvPrime
	}
	for _, e := range r.sorted {
		if e.enabled {
			if _, ok := e.plugin.(ComposerAboveContributor); ok {
				mixStr(e.manifest.ID)
			}
		}
	}
	h = (h ^ r.extContribToken) * fnvPrime
	for _, ext := range r.extContribs {
		if _, ok := ext.contributor.(ComposerAboveContributor); ok {
			mixStr(ext.id)
		}
	}
	return h
}
