// session_migrate.go 实现欢迎页草稿浏览器（"" / "_default"）转正为新正式会话时的全链路状态过继，
// 零销毁原生 WKWebView、同步过继地址栏信号/元素/面板会话映射并触发顶栏与视口无缝衔接。
package browser

import (
	"fmt"
	"strings"

	"plume/internal/app/state/kit"
	domain "plume/internal/plugin/builtin/web/browser"
)

// BrowserPanelTabSnap 描述内置浏览器单个网页标签的只读快照，供每轮 <workspace_panel_state> 动态上下文采样。
type BrowserPanelTabSnap struct {
	TabID         string
	Title         string
	URL           string
	LocalPath     string
	Active        bool
	Loading       bool
	ViewportLabel string
	AgentCount    int
}

func formatViewportSnapLabel(vp domain.ViewportSpec) string {
	norm := domain.NormalizeViewport(vp)
	if norm.Preset == domain.ViewportResponsive || norm.Width <= 0 {
		if norm.Zoom > 0 && norm.Zoom != 1.0 {
			return fmt.Sprintf("responsive %.0f%%", norm.Zoom*100)
		}
		return "responsive"
	}
	base := fmt.Sprintf("%s %dx%d", norm.Preset, norm.Width, norm.Height)
	if norm.Zoom > 0 && norm.Zoom != 1.0 {
		return fmt.Sprintf("%s %.0f%%", base, norm.Zoom*100)
	}
	return base
}

// SnapshotSessionTabs 返回指定会话池下全部内置浏览器网页标签的只读快照（并发安全，零跨原生桥阻塞）。
func (p *Plugin) SnapshotSessionTabs(sessionID string) []BrowserPanelTabSnap {
	if p == nil || !p.enabled.Load() || p.mgr == nil {
		return nil
	}
	tabs := p.mgr.ListTabs(sessionID)
	if len(tabs) == 0 {
		return nil
	}
	out := make([]BrowserPanelTabSnap, 0, len(tabs))
	for _, t := range tabs {
		out = append(out, BrowserPanelTabSnap{
			TabID:         t.ID,
			Title:         strings.TrimSpace(t.Title),
			URL:           strings.TrimSpace(t.URL),
			LocalPath:     strings.TrimSpace(t.LocalPath),
			Active:        t.ActiveForUser,
			Loading:       t.Loading || t.Creating,
			ViewportLabel: formatViewportSnapLabel(t.Viewport),
			AgentCount:    len(t.ActiveAgents),
		})
	}
	return out
}

func migrateMapEntry[V any](m map[string]V, fromKeys []string, toKey string) {
	if m == nil || toKey == "" {
		return
	}
	for _, fk := range fromKeys {
		if fk == toKey {
			continue
		}
		if v, ok := m[fk]; ok {
			if _, exists := m[toKey]; !exists {
				m[toKey] = v
			}
			delete(m, fk)
		}
	}
}

// MigrateSession 须在 UI 主线程调用：在草稿会话转正为首个正式会话时，将草稿池内的浏览器标签、
// 原生句柄、工厂、本地 HTML 令牌、地址栏信号与面板标签映射完整过继给 toSID，实现零闪烁无缝承接。
func (p *Plugin) MigrateSession(fromSID, toSID string) {
	if p == nil || !p.enabled.Load() || p.mgr == nil {
		return
	}
	toTrim := strings.TrimSpace(toSID)
	if toTrim == "" {
		return
	}
	fromTrim := strings.TrimSpace(fromSID)
	fromPool, _ := p.mgr.ResolveActor(fromTrim, "", "")
	toPool, _ := p.mgr.ResolveActor(toTrim, "", "")
	if fromPool == toPool {
		return
	}

	p.mgr.MigrateSession(fromTrim, toPool)
	if p.driver != nil {
		p.driver.MigrateSessionFactory(fromTrim, toPool)
		if fromPool != fromTrim {
			p.driver.MigrateSessionFactory(fromPool, toPool)
		}
	}
	MigrateLocalHTMLTokens(fromTrim, toPool)
	if fromPool != fromTrim {
		MigrateLocalHTMLTokens(fromPool, toPool)
	}

	fromKeys := []string{fromPool}
	if fromTrim != fromPool {
		fromKeys = append(fromKeys, fromTrim)
	}
	migrateMapEntry(p.addrDrafts, fromKeys, toPool)
	migrateMapEntry(p.addrDraftSigs, fromKeys, toPool)
	migrateMapEntry(p.addrFocused, fromKeys, toPool)
	migrateMapEntry(p.pendingNewTab, fromKeys, toPool)
	migrateMapEntry(p.addrEls, fromKeys, toPool)
	migrateMapEntry(p.emptyAddrEls, fromKeys, toPool)
	migrateMapEntry(p.userPinnedTab, fromKeys, toPool)
	migrateMapEntry(p.userDismissedPanel, fromKeys, toPool)
	migrateMapEntry(p.lastPanelTabTitle, fromKeys, toPool)

	for tabID, owner := range p.panelTabSessions {
		trimmed := strings.TrimSpace(owner)
		if trimmed == fromPool || trimmed == fromTrim || (fromTrim == "" && trimmed == "") {
			p.panelTabSessions[tabID] = toPool
		}
	}
	if p.inspectSession == fromPool || p.inspectSession == fromTrim {
		p.inspectSession = toPool
	}

	p.bumpPanel()
	p.uiNotif.Notify()
	if p.app != nil {
		p.app.Signals.Notify(kit.DomainPanel)
	}
}
