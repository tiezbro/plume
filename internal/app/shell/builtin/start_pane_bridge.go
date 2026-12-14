// start_pane_bridge.go 为右侧面板「开始」页提供内置/扩展插件数据聚合与定位打开门面。
package builtin

import (
	"strings"
	"time"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/delivery"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
)

// CollectStartPanePlugins 汇总当前会话全部已启用内置与外部插件向开始页贡献的数据快照（零阻塞、零锁）。
func CollectStartPanePlugins(a *state.App, sessionID, cwd string, m locales.Messages) state.StartPanePluginSnapshot {
	var snap state.StartPanePluginSnapshot
	if a == nil || a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return snap
	}
	sid := strings.TrimSpace(sessionID)

	if a.RT.Ext.Plugins.IsEnabled("plume.subagents") && a.RT.Collab != nil && a.RT.Collab.Tasks() != nil && sid != "" {
		for _, t := range a.RT.Collab.Tasks().ListForParent(sid) {
			if t.Origin != "" && t.Origin != delivery.TaskOriginLocal && t.Origin != delivery.TaskOriginProviderNative {
				continue
			}
			title := strings.TrimSpace(t.Description)
			if title == "" {
				title = "@" + strings.TrimSpace(t.Agent)
			}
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
	// 聚合全部已启用插件声明的独立工作区页（如画廊、拉取请求、定时任务、SSH 连接及第三方扩展页），供「插件 >」菜单展示。
	seenPage := map[string]struct{}{}
	for _, rc := range a.RT.Ext.Plugins.RailPageContributors() {
		if rc == nil {
			continue
		}
		for _, spec := range rc.RailPages(m) {
			id := strings.TrimSpace(spec.ID)
			if id == "" {
				continue
			}
			if _, dup := seenPage[id]; dup {
				continue
			}
			seenPage[id] = struct{}{}
			ic := spec.Icon
			if ic == nil {
				ic = icons.Puzzle
			}
			title := strings.TrimSpace(spec.Title)
			if title == "" {
				title = id
			}
			snap.RailPages = append(snap.RailPages, state.StartPaneRailPageItem{
				ID:    id,
				Title: title,
				Icon:  ic,
			})
		}
	}
	// CollectStartPanePlugins 汇总当前会话的内置与外部插件起始页信息。
	return snap
}

// OpenRailPage 从开始页「插件 >」菜单导航到指定插件独立工作区页。
func OpenRailPage(a *state.App, pageID string) {
	if a == nil || strings.TrimSpace(pageID) == "" {
		return
	}
	a.OpenPluginRailPage(strings.TrimSpace(pageID))
	a.Signals.Notify(kit.DomainLayout)
}
