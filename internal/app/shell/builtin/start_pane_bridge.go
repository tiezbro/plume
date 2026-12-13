// start_pane_bridge.go 为右侧面板「开始」页提供内置/扩展插件数据聚合与定位打开门面。
package builtin

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	opsimage "plume/internal/app/shell/builtin/ops/image"
	vcspullrequests "plume/internal/app/shell/builtin/vcs/pullrequests"
	webbrowser "plume/internal/app/shell/builtin/web/browser"
	webpreview "plume/internal/app/shell/builtin/web/preview"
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

	if prp, ok := enabledPlugin[*vcspullrequests.Plugin](a, "plume.pull-requests"); ok {
		snap.PullRequests = prp.ListStartPanePRs(cwd)
	}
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
	if pvp, ok := enabledPlugin[*webpreview.Plugin](a, "plume.preview"); ok && sid != "" {
		snap.PreviewArtifacts = pvp.ListStartPaneArtifacts(sid)
	}
	if imp, ok := enabledPlugin[*opsimage.Plugin](a, "plume.image"); ok && sid != "" {
		snap.ImageArtifacts = imp.ListStartPaneImages(sid)
	}
	if bp, ok := enabledPlugin[*webbrowser.Plugin](a, "plume.browser"); ok && sid != "" {
		snap.BrowserLinks = bp.SessionTabLinks(sid)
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

// OpenBrowserPanel 在内置浏览器插件启用时展开或聚焦指定会话的右侧内置浏览器面板（须在 UI 主线程调用）。
func OpenBrowserPanel(a *state.App, sessionID string) {
	if bp, ok := enabledPlugin[*webbrowser.Plugin](a, "plume.browser"); ok {
		bp.OpenPanelForSession(sessionID)
	}
}

// OpenBrowserOmnibox 将开始页搜索/网址输入交给内置浏览器打开或搜索，失败时通过 Toast 反馈。
func OpenBrowserOmnibox(a *state.App, sessionID, cwd, raw string) {
	if bp, ok := enabledPlugin[*webbrowser.Plugin](a, "plume.browser"); ok {
		if err := bp.OpenOmniboxInPanel(sessionID, cwd, raw); err != nil && a != nil {
			a.PushToast(ui.Toast{Title: fmt.Sprintf("%v", err), Type: "error"})
		}
		if a != nil {
			a.Signals.Notify(kit.DomainPanel)
		}
	}
}

// OpenPullRequest 从开始页直达拉取请求页并选中指定 PR。
func OpenPullRequest(a *state.App, prKey string) {
	if prp, ok := enabledPlugin[*vcspullrequests.Plugin](a, "plume.pull-requests"); ok {
		prp.OpenPullRequestsPage(prKey)
	}
}

// OpenPreviewArtifact 从开始页在右侧交互预览面板中激活指定快照产物。
func OpenPreviewArtifact(a *state.App, sessionID, snapID string) {
	if pvp, ok := enabledPlugin[*webpreview.Plugin](a, "plume.preview"); ok {
		pvp.OpenSnapshotInPanel(sessionID, snapID)
	}
}

// OpenRailPage 从开始页「插件 >」菜单导航到指定插件独立工作区页。
func OpenRailPage(a *state.App, pageID string) {
	if a == nil || strings.TrimSpace(pageID) == "" {
		return
	}
	a.OpenPluginRailPage(strings.TrimSpace(pageID))
	a.Signals.Notify(kit.DomainLayout)
}
