// start_pane_bridge.go 为右侧面板「开始」页提供内置/扩展插件数据聚合与定位打开门面。
package builtin

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	collabsidechat "plume/internal/app/shell/builtin/collab/sidechat"
	collabsubagents "plume/internal/app/shell/builtin/collab/subagents"
	opsimage "plume/internal/app/shell/builtin/ops/image"
	vcspullrequests "plume/internal/app/shell/builtin/vcs/pullrequests"
	webbrowser "plume/internal/app/shell/builtin/web/browser"
	webpreview "plume/internal/app/shell/builtin/web/preview"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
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
	if sap, ok := enabledPlugin[*collabsubagents.Plugin](a, "plume.subagents"); ok && sid != "" {
		if reg := sap.Registry(); reg != nil {
			tasks := reg.Store().ListTasks(sid)
			for _, t := range tasks {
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
					SessionID: t.SessionID,
					Agent:     strings.TrimSpace(t.Agent),
					Title:     title,
					Running:   t.State.IsActive(),
					Status:    string(t.State),
					Elapsed:   elapsed,
				})
			}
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

// MigrateDraftSession 在欢迎页草稿转正为首个正式会话时，将内置浏览器草稿池（"" / "_default"）
// 已打开的网页标签与原生 WebView 句柄零重建过继给新会话，确保 Agent 与右侧面板看到同一套标签页。
func MigrateDraftSession(a *state.App, newSessionID string) {
	if a == nil || strings.TrimSpace(newSessionID) == "" {
		return
	}
	if bp, ok := enabledPlugin[*webbrowser.Plugin](a, "plume.browser"); ok {
		bp.MigrateSession("", newSessionID)
	}
}

// BrowserPanelTabSnapshot 是暴露给 turnctl 的内置浏览器网页标签只读值快照（解耦 web/browser 内部包依赖）。
type BrowserPanelTabSnapshot struct {
	TabID         string
	Title         string
	URL           string
	LocalPath     string
	Active        bool
	Loading       bool
	ViewportLabel string
	AgentCount    int
}

// SnapshotBrowserPanelContext 返回指定会话（含空串草稿池）当前内置浏览器全部网页标签的只读快照。
func SnapshotBrowserPanelContext(a *state.App, sessionID string) []BrowserPanelTabSnapshot {
	if a == nil {
		return nil
	}
	bp, ok := enabledPlugin[*webbrowser.Plugin](a, "plume.browser")
	if !ok {
		return nil
	}
	raw := bp.SnapshotSessionTabs(sessionID)
	if len(raw) == 0 {
		return nil
	}
	out := make([]BrowserPanelTabSnapshot, 0, len(raw))
	for _, item := range raw {
		out = append(out, BrowserPanelTabSnapshot{
			TabID:         item.TabID,
			Title:         item.Title,
			URL:           item.URL,
			LocalPath:     item.LocalPath,
			Active:        item.Active,
			Loading:       item.Loading,
			ViewportLabel: item.ViewportLabel,
			AgentCount:    item.AgentCount,
		})
	}
	return out
}

// OpenPullRequest 从开始页直达拉取请求页并选中指定 PR。
func OpenPullRequest(a *state.App, prKey string) {
	if prp, ok := enabledPlugin[*vcspullrequests.Plugin](a, "plume.pull-requests"); ok {
		prp.OpenPullRequestsPage(prKey)
	}
}

// OpenSubagentTask 从开始页或计划节点执行档案直达子 Agent 面板并定位选中指定子任务；
// 兼容传入 TaskRecord.ID、子会话 SessionID、工具调用 ToolCallID 或角色名自动反查精确 TaskID。
func OpenSubagentTask(a *state.App, sessionID, taskID string) {
	sap, ok := enabledPlugin[*collabsubagents.Plugin](a, "plume.subagents")
	if !ok {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" && a != nil {
		sid = strings.TrimSpace(a.ActiveSessionID())
	}
	resolved := strings.TrimSpace(taskID)
	if resolved != "" && sap.Registry() != nil && sap.Registry().Store() != nil {
		var roleMatch string
		for _, t := range sap.Registry().Store().ListTasks(sid) {
			if t.ID == resolved {
				roleMatch = t.ID
				break
			}
			if t.SessionID == resolved || t.ToolCallID == resolved {
				roleMatch = t.ID
				break
			}
			if strings.EqualFold(t.Agent, resolved) {
				roleMatch = t.ID
			}
		}
		if roleMatch != "" {
			resolved = roleMatch
		}
	}
	sap.OpenPanelForTask(sid, resolved)
}

// OpenSideChatSession 从开始页激活或恢复打开绑定到指定侧边子会话 ID 的侧边聊天标签。
func OpenSideChatSession(a *state.App, parentID, sideID string) {
	if scp, ok := enabledPlugin[*collabsidechat.Plugin](a, "plume.side-chat"); ok {
		scp.OpenSideSession(parentID, sideID)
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
