// catalog_meta.go 承载插件目录与引擎投影、本地插件检查、启停/刷新/卸载收尾、
// 通知与 Cmd+K 聚合、起始页插件快照与工作树删除告警汇聚。
package actions

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/delivery"
	"plume/internal/infra/locales"
	vcsworktree "plume/internal/plugin/builtin/vcs/worktree"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/extproviders"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type builtinPluginPresentation struct {
	category stateplugins.PluginCategory
	icon     *ui.SVG
}

var builtinPluginMeta = map[string]builtinPluginPresentation{
	"plume.session-status-cards": {category: stateplugins.CategoryAppearance, icon: icons.Sparkles},
	"plume.usage":                {category: stateplugins.CategoryWorkspace, icon: icons.BarChart3},
	"plume.review":               {category: stateplugins.CategoryWorkflow, icon: icons.FileSearch},
	"plume.sessions":             {category: stateplugins.CategoryCollaboration, icon: icons.MessagesSquare},
	"plume.worktree":             {category: stateplugins.CategoryWorkspace, icon: icons.GitFork},
	"plume.scheduled":            {category: stateplugins.CategoryWorkflow, icon: icons.Clock},
	"plume.spawn-session":        {category: stateplugins.CategoryCollaboration, icon: icons.GitFork},
	"plume.side-chat":            {category: stateplugins.CategoryCollaboration, icon: icons.MessagesSquare},
	"plume.subagents":            {category: stateplugins.CategoryCollaboration, icon: icons.Bot},
	"plume.pull-requests":        {category: stateplugins.CategoryWorkflow, icon: icons.GitPullRequest},
	"plume.image":                {category: stateplugins.CategoryWorkspace, icon: icons.Images},
	"plume.ssh":                  {category: stateplugins.CategoryWorkspace, icon: icons.Server},
	"plume.preview":              {category: stateplugins.CategoryWorkspace, icon: icons.LayoutGrid},
	"plume.browser":              {category: stateplugins.CategoryWorkspace, icon: icons.Globe},
}

func mapPluginStatus(raw string) stateplugins.PluginStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "enabled":
		return stateplugins.StatusEnabled
	case "disabled":
		return stateplugins.StatusDisabled
	default:
		return stateplugins.StatusUnavailable
	}
}

func mapPluginOverview(
	e pluginruntime.PluginEntry,
	engines []stateplugins.PluginEngineOverview,
	hasInlineSettings bool,
) stateplugins.PluginOverview {
	name := cmp.Or(strings.TrimSpace(e.Name), e.ID)
	src := stateplugins.SourceExternal
	cat := stateplugins.CategoryExtension
	var icon *ui.SVG
	if e.Origin == "builtin" {
		src = stateplugins.SourceBuiltin
		if meta, ok := builtinPluginMeta[e.ID]; ok {
			cat = meta.category
			icon = meta.icon
		}
	} else if icon == nil {
		if spec, ok := kit.BrandMarks[kit.BrandOfModel(e.ID, name)]; ok {
			icon = spec.SVG
		}
	}
	return stateplugins.PluginOverview{
		ID:             e.ID,
		Name:           name,
		Desc:           e.Description,
		Version:        e.Version,
		Origin:         e.Origin,
		Runtime:        e.Runtime,
		Source:         src,
		Category:       cat,
		Icon:           icon,
		Status:         mapPluginStatus(e.Status),
		DesiredEnabled: e.DesiredEnabled,
		Phase:          e.Phase,
		Reason:         e.Reason,
		CanDisable:     e.CanDisable,
		HasSettings:    e.HasSettings || hasInlineSettings,
		ToolCount:      e.ToolCount,
		Capabilities:   append([]string(nil), e.Capabilities...),
		Engines:        engines,
	}
}

// PluginCatalog 聚合当前运行时插件目录快照、外部引擎状态与内联设置页可用性（须在 UI 主线程调用）。
func (h *Host) PluginCatalog(_ locales.Messages) []stateplugins.PluginOverview {
	rt := h.pluginRT()
	if rt == nil {
		return nil
	}
	entries := rt.CatalogSnapshot()
	if len(entries) == 0 {
		return nil
	}
	reg := rt.AgentRegistry()
	byPlugin := reg.AgentsByPlugin()
	cwd := h.currentSessionCWDOnUI()
	extUI := h.extUI()
	out := make([]stateplugins.PluginOverview, 0, len(entries))
	for _, entry := range entries {
		hasInline := extUI != nil && extUI.HasPluginSettings(entry.ID)
		out = append(out, mapPluginOverview(entry, h.PluginEnginesFrom(reg, byPlugin[entry.ID], cwd), hasInline))
	}
	return out
}

// PluginEnginesFrom 将指定引擎元数据列表投影为设置页展示项，并挂接注入的外部引擎探测回调。
func (h *Host) PluginEnginesFrom(
	reg *extproviders.AgentRegistry,
	agents []extproviders.AgentInfo,
	cwd string,
) []stateplugins.PluginEngineOverview {
	if reg == nil || len(agents) == 0 {
		return nil
	}
	out := make([]stateplugins.PluginEngineOverview, 0, len(agents))
	for _, ag := range agents {
		agentItem := ag
		var refreshFn func(onDone func(error))
		if h != nil && h.deps.NewExternalEngineProbeAction != nil {
			refreshFn = h.deps.NewExternalEngineProbeAction(agentItem.DisplayName, func(ctx context.Context, pCWD string) (int, error) {
				m, err := reg.RefreshAgent(ctx, agentItem.ID, pCWD)
				return len(m), err
			})
		}
		out = append(out, stateplugins.PluginEngineOverview{
			AgentID:      agentItem.ID,
			EngineID:     agentItem.EngineID,
			DisplayName:  agentItem.DisplayName,
			ModelMode:    string(agentItem.ModelMode),
			Status:       string(agentItem.Status),
			ModelCount:   agentItem.ModelCount,
			CommandCount: len(reg.SlashCommands(agentItem.ID, agentItem.CommandLookupCWD(cwd))),
			FromCache:    agentItem.FromCache,
			LastError:    agentItem.LastError,
			Refresh:      refreshFn,
		})
	}
	return out
}

// IsPluginEnabled 报告目标插件当前在运行时中是否处于启用态。
func (h *Host) IsPluginEnabled(pluginID string) bool {
	if h == nil || strings.TrimSpace(pluginID) == "" {
		return false
	}
	if rt := h.pluginRT(); rt != nil {
		return rt.IsPluginEnabled(pluginID)
	}
	return false
}

// SetPluginEnabled 切换目标插件的启停态；运行时不可用时返回错误。
func (h *Host) SetPluginEnabled(pluginID string, enabled bool) error {
	if h != nil {
		if rt := h.pluginRT(); rt != nil {
			return rt.SetPluginEnabled(h.workCtx(), pluginID, enabled)
		}
	}
	return errors.New("plugin runtime unavailable")
}

// RefreshPlugins 触发插件运行时重新扫描与同步目录；运行时未初始化时返回 nil。
func (h *Host) RefreshPlugins(ctx context.Context) error {
	if rt := h.pluginRT(); rt != nil {
		return rt.RefreshAndSync(ctx)
	}
	return nil
}

// OnPluginUninstalled 在插件卸载后按当前挂载序列截断并卸载残留的原生与 HTML 表面。
// 可在任意线程调用；存在 UI 调度器时切回主线程清理。
func (h *Host) OnPluginUninstalled(pluginID string) {
	if h == nil || pluginID == "" {
		return
	}
	mgr := h.pluginUIMgr()
	if mgr == nil {
		return
	}
	cutoffSeq := mgr.CurrentMountSeq()
	cleanup := func() {
		if extUI := h.extUI(); extUI != nil {
			extUI.CleanupPlugin(pluginID, cutoffSeq)
			return
		}
		mgr.UnmountPlugin(pluginID, cutoffSeq)
	}
	if rt := h.rt; rt != nil && rt.HasDispatch() {
		rt.Dispatch(cleanup)
		return
	}
	cleanup()
}

// InspectLocalPluginDir 校验并读取本地待上传插件目录的清单摘要与哈希信息（纯文件只读，无 UI 状态访问）。
func InspectLocalPluginDir(dir string) (turnhost.LocalInspectInfo, error) {
	res, err := pluginruntime.InspectLocalDir(dir)
	if err != nil {
		return turnhost.LocalInspectInfo{}, err
	}
	return turnhost.LocalInspectInfo{
		Dir:             res.Dir,
		ID:              res.ID,
		DisplayName:     res.DisplayName,
		Version:         res.Version,
		Description:     res.Description,
		Runtime:         res.Runtime,
		ProtocolVersion: res.ProtocolVersion,
		Observe:         res.Observe,
		Manage:          res.Manage,
		Capabilities:    append([]string(nil), res.Capabilities...),
		Domains:         append([]string(nil), res.Domains...),
		Engines:         append([]string(nil), res.Engines...),
		ProcessBinaries: append([]string(nil), res.ProcessBinaries...),
		ManifestSHA256:  res.ManifestSHA256,
		ArtifactPath:    res.ArtifactPath,
		ArtifactSHA256:  res.ArtifactSHA256,
		UIAssetsDigest:  res.UIAssetsDigest,
		HasSettings:     res.HasSettings,
	}, nil
}

// PluginDetailMeta 返回扩展中心详情弹窗所需的单个插件只读元数据快照。
func (h *Host) PluginDetailMeta(pluginID string) (turnhost.PluginDetailInfo, bool) {
	rt := h.pluginRT()
	if rt == nil || pluginID == "" {
		return turnhost.PluginDetailInfo{}, false
	}
	extUI := h.extUI()
	for _, e := range rt.CatalogSnapshot() {
		if e.ID == pluginID {
			hasInline := extUI != nil && extUI.HasPluginSettings(e.ID)
			return turnhost.PluginDetailInfo{
				ID:                e.ID,
				Name:              e.Name,
				Description:       e.Description,
				Version:           e.Version,
				Runtime:           e.Runtime,
				Observe:           e.Observe,
				Manage:            e.Manage,
				Permissions:       append([]string(nil), e.Capabilities...),
				Dir:               e.Dir,
				HasSettings:       e.HasSettings || hasInline,
				HasInlineSettings: hasInline,
			}, true
		}
	}
	return turnhost.PluginDetailInfo{}, false
}

// InstalledPluginMetaMap 将当前运行时全部已发现插件投影为按 ID 索引的元数据字典，供扩展市场页核对安装态与服务冲突。
func (h *Host) InstalledPluginMetaMap() map[string]turnhost.InstalledPluginMeta {
	rt := h.pluginRT()
	if rt == nil {
		return nil
	}
	entries := rt.CatalogSnapshot()
	if len(entries) == 0 {
		return nil
	}
	out := make(map[string]turnhost.InstalledPluginMeta, len(entries))
	for _, e := range entries {
		var conflicts []turnhost.PluginServiceConflict
		if len(e.ServiceConflicts) > 0 {
			conflicts = make([]turnhost.PluginServiceConflict, len(e.ServiceConflicts))
			for i, c := range e.ServiceConflicts {
				conflicts[i] = turnhost.PluginServiceConflict{
					Service:        c.Service,
					WinnerPluginID: c.WinnerPluginID,
					IsWinner:       c.IsWinner,
					Others:         append([]string(nil), c.Others...),
				}
			}
		}
		out[e.ID] = turnhost.InstalledPluginMeta{
			ID:               e.ID,
			Dir:              e.Dir,
			Origin:           e.Origin,
			Runtime:          e.Runtime,
			Status:           e.Status,
			DesiredEnabled:   e.DesiredEnabled,
			Phase:            e.Phase,
			Reason:           e.Reason,
			Observe:          e.Observe,
			Manage:           e.Manage,
			Capabilities:     append([]string(nil), e.Capabilities...),
			HasSettings:      e.HasSettings,
			ServiceConflicts: conflicts,
		}
	}
	return out
}

// MergedCmdKEntries 合并外部 UI 槽位与外部命令中心提供的 Cmd+K 条目（须在 UI 主线程调用）。
func (h *Host) MergedCmdKEntries(sessionID string, m locales.Messages) []stateplugins.PluginCmdKEntry {
	if h == nil {
		return nil
	}
	var uiEntries, cmdEntries []stateplugins.PluginCmdKEntry
	if extUI := h.extUI(); extUI != nil {
		uiEntries = extUI.CmdKEntries(sessionID, m)
	}
	if h.cmds != nil {
		cmdEntries = h.cmds.CmdKEntries(sessionID, m)
	}
	if len(cmdEntries) == 0 {
		return uiEntries
	}
	if len(uiEntries) == 0 {
		return cmdEntries
	}
	out := make([]stateplugins.PluginCmdKEntry, 0, len(uiEntries)+len(cmdEntries))
	out = append(out, uiEntries...)
	out = append(out, cmdEntries...)
	return out
}

// NotificationItems 聚合定时任务失败通知与启用态 SSH 待审批命令通知（须在 UI 主线程调用）。
func (h *Host) NotificationItems(m locales.Messages) []stateplugins.NotificationItem {
	if h == nil {
		return nil
	}
	var items []stateplugins.NotificationItem
	if h.deps.ScheduledNotifications != nil {
		items = h.deps.ScheduledNotifications(m)
	}
	if !h.IsPluginEnabled("plume.ssh") || h.deps.PendingSSHApprovals == nil {
		return items
	}
	rawPageID, pending := h.deps.PendingSSHApprovals()
	if len(pending) == 0 {
		return items
	}
	pageID := strings.TrimSpace(rawPageID)
	// 仅在 pageID 非空且与当前独立页一致时判为已读，避免主窗位于普通对话视图（ActivePluginRailPage==""）且 pageID 为空时误判为已读。
	onSSHPage := pageID != "" && h.deps.App != nil && h.deps.App.MainWindow().ActivePluginRailPage == pageID
	status := m.SshNotifyPendingStatus()
	col := theme.Peek().Danger
	for _, req := range pending {
		item := req
		item.Status = status
		item.Color = col
		item.Unread = !onSSHPage
		item.Priority = 1
		item.OnClick = func() {
			// 因为 overlays_popovers 在 OnClick==nil 时会回退打开原始 SessionID，所以保留非空闭包并在空 pageID 时安全短路。
			if pageID == "" {
				return
			}
			if h.deps.App != nil {
				h.deps.App.MainWindow().NotifyOpen = false
			}
			h.OpenRailPage(pageID)
			h.notifySignalsOnUI(kit.DomainOverlays, kit.DomainPlugins, kit.DomainSidebar)
		}
		items = append(items, item)
	}
	return items
}

// CollectStartPanePlugins 汇总起始面板展示所需的当前会话子代理任务列表与已注册活动栏独立页（须在 UI 主线程调用）。
func (h *Host) CollectStartPanePlugins(sessionID, _ string, m locales.Messages) state.StartPanePluginSnapshot {
	var snap state.StartPanePluginSnapshot
	rt := h.rt
	if h == nil || rt == nil {
		return snap
	}
	sid := strings.TrimSpace(sessionID)
	if h.IsPluginEnabled("plume.subagents") && rt.Collab != nil && rt.Collab.Tasks() != nil && sid != "" {
		for _, t := range rt.Collab.Tasks().ListForParent(sid) {
			if !isSubagentStartPaneRecord(t) {
				continue
			}
			title := cmp.Or(strings.TrimSpace(t.Description), "@"+strings.TrimSpace(t.Agent))
			elapsed := ""
			if t.StartedAt > 0 {
				endMs := time.Now().UnixMilli()
				if t.FinishedAt > 0 {
					endMs = t.FinishedAt
				}
				if diffMs := endMs - t.StartedAt; diffMs >= 1000 {
					elapsed = (time.Duration(diffMs) * time.Millisecond).Round(time.Second).String()
				}
			}
			snap.Subagents = append(snap.Subagents, state.StartPaneSubagentItem{
				TaskID:    t.ID,
				SessionID: t.ChildSessionID,
				Agent:     strings.TrimSpace(t.Agent),
				Title:     title,
				Running:   t.State.IsActive(),
				Status:    string(t.State),
				Elapsed:   elapsed,
			})
		}
	}
	if extUI := h.extUI(); extUI != nil {
		seen := map[string]struct{}{}
		for _, spec := range extUI.RailPages(m) {
			id := strings.TrimSpace(spec.ID)
			if id == "" {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			ic := spec.Icon
			if ic == nil {
				ic = icons.Puzzle
			}
			snap.RailPages = append(snap.RailPages, state.StartPaneRailPageItem{
				ID:    id,
				Title: cmp.Or(strings.TrimSpace(spec.Title), id),
				Icon:  ic,
			})
		}
	}
	return snap
}

func isSubagentStartPaneRecord(rec delivery.TaskRecord) bool {
	return rec.Origin == "" || rec.Origin == delivery.TaskOriginLocal || rec.Origin == delivery.TaskOriginProviderNative
}

// WorktreeDeleteWarning 汇总外部插件对目标会话附加的删除风险提示；
// 当宿主已存在权威 worktree 协调器时跳过 plume.worktree 来源以避免重复探测（须在 UI 主线程调用）。
func (h *Host) WorktreeDeleteWarning(sessionID string) (uncommitted []string, unmerged int, branch string, ok bool) {
	extUI := h.extUI()
	if extUI == nil {
		return nil, 0, "", false
	}
	var (
		note    stateplugins.SessionDeleteNote
		hasNote bool
	)
	if h.deps.HasWorktreeCoordinator != nil && h.deps.HasWorktreeCoordinator() {
		note, hasNote = extUI.SessionDeleteNoteExcluding(sessionID, vcsworktree.PluginID)
	} else {
		note, hasNote = extUI.SessionDeleteNote(sessionID)
	}
	if !hasNote {
		return nil, 0, "", false
	}
	if len(note.Uncommitted) > 0 || note.Unmerged > 0 || strings.TrimSpace(note.Branch) != "" {
		seen := map[string]bool{}
		for _, f := range note.Uncommitted {
			if f != "" && !seen[f] {
				seen[f] = true
				uncommitted = append(uncommitted, f)
			}
		}
		return uncommitted, note.Unmerged, strings.TrimSpace(note.Branch), true
	}
	label := cmp.Or(strings.TrimSpace(note.Title), strings.TrimSpace(note.PluginID))
	detail := strings.TrimSpace(note.Detail)
	if label != "" || detail != "" {
		if detail != "" {
			uncommitted = []string{detail}
		}
		return uncommitted, 0, label, true
	}
	return nil, 0, "", false
}
