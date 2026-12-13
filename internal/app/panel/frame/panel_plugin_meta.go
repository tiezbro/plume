// panel_plugin_meta.go 提供面板可用性上下文过滤、插件标签动态标题/未读点查询、焦点安全读写与关闭确认浮层桥接。
package frame

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

// currentUIContext 返回当前渲染/事件回调绑定的窗口上下文，在无头纯逻辑或外部快捷键调用中无活跃窗口时安全返回 nil。
func currentUIContext() (c *ui.Context) {
	defer func() { _ = recover() }()
	return ui.Current()
}

func currentLocale() string {
	if c := currentUIContext(); c != nil {
		return c.Locale()
	}
	return ""
}

func isElementFocused(el ui.Element) bool {
	if !el.Valid() {
		return false
	}
	return ui.Untrack(el.Focused)
}

func isElementFocusWithin(el ui.Element) bool {
	if !el.Valid() {
		return false
	}
	return ui.Untrack(el.FocusWithin)
}

func focusElementDeferred(ref *ui.Element) {
	if ref == nil {
		return
	}
	if ref.Valid() {
		ref.Focus()
		return
	}
	if c := currentUIContext(); c != nil {
		c.Post(func() {
			if ref.Valid() {
				ref.Focus()
			}
		})
	}
}

func (a *view) currentPanelSessionID() string {
	if a == nil || !a.bound {
		return ""
	}
	if win := a.currentWindow(); win != nil && win.RenderPane != nil {
		return strings.TrimSpace(win.RenderPane.SessionID)
	}
	if sid := strings.TrimSpace(a.activeStageSessionID()); sid != "" {
		return sid
	}
	return strings.TrimSpace(a.activeSessionID())
}

func (a *view) panelAvailabilityContextFor(sid string) stateplugins.PanelAvailabilityContext {
	cleanID := strings.TrimSpace(sid)
	cwd := ""
	if a != nil && a.bound {
		cwd = strings.TrimSpace(a.sessionCWD(cleanID))
	}
	return stateplugins.PanelAvailabilityContext{
		Session: cleanID != "",
		CWD:     cwd,
	}
}

func (a *view) isChatWorkspaceWithoutGit(cwd string) bool {
	if a == nil || !a.bound || cwd == "" || !a.isChatWorkspacePath(cwd) {
		return false
	}
	if a.workspace.WorkspaceCache != nil {
		if entry := a.workspace.WorkspaceCache[cwd]; entry != nil && entry.GitStatus.IsRepo {
			return false
		}
	}
	return true
}

// availablePanelCatalog 按当前会话与工作目录过滤出允许新开的面板目录（对齐 Electron listPanels(cwd, hasSession)）。
func (a *view) availablePanelCatalog(sid string, m locales.Messages) []panelCatalogEntry {
	ctx := a.panelAvailabilityContextFor(sid)
	all := a.listedPanelCatalog(m)
	out := make([]panelCatalogEntry, 0, len(all))
	for _, entry := range all {
		if entry.kind == state.PanelGit && a.isChatWorkspaceWithoutGit(ctx.CWD) {
			continue
		}
		if entry.isAvailable(ctx) {
			out = append(out, entry)
		}
	}
	return out
}

func (a *view) isPanelKindAvailable(sid string, kind state.PanelTabKind, m locales.Messages) bool {
	ctx := a.panelAvailabilityContextFor(sid)
	if kind == state.PanelGit && a.isChatWorkspaceWithoutGit(ctx.CWD) {
		return false
	}
	for _, entry := range a.listedPanelCatalog(m) {
		if entry.kind == kind {
			return entry.isAvailable(ctx)
		}
	}
	return true
}

func (a *view) canOpenPanelKind(kind state.PanelTabKind) bool {
	if a.findPanelTabByKind(kind) != nil {
		return true
	}
	return a.isPanelKindAvailable(a.currentPanelSessionID(), kind, locales.In(currentLocale()))
}

func (a *view) panelTabMeta(tab *state.PanelTab, m locales.Messages) (stateplugins.PanelTabMeta, bool) {
	if tab == nil || isBuiltinPanelKind(tab.Kind) || a == nil || !a.bound || (a.rt == nil || a.rt.Ext == nil || a.rt.Ext.Plugins == nil) {
		return stateplugins.PanelTabMeta{}, false
	}
	return a.rt.Ext.Plugins.PanelTabMeta(tab.Id, string(tab.Kind), m)
}

func (a *view) panelTabUnread(tab *state.PanelTab, m locales.Messages) bool {
	if meta, ok := a.panelTabMeta(tab, m); ok {
		return meta.Unread
	}
	return false
}

// buildPanelTabIconWithBadge 绘制面板标签图标并在存在未读状态时于左上角叠加 6px 强调色圆点（对齐 Electron TabIcon）。
func (a *view) buildPanelTabIconWithBadge(tab *state.PanelTab, fg s.Color, unreadFn func() bool, hovered *ui.Signal[bool]) {
	pal := theme.Reader()
	icon := a.panelTabIcon(tab)
	icoKey := fmt.Sprintf("panel-tab-ico-%d", tab.Id)
	ui.Box().Style(s.Width(13), s.Height(13), s.NoShrink(true)).Children(func() {
		kit.AnimatedIcon(icoKey, icon, 13, fg, hovered)
		if unreadFn != nil {
			ui.Show(unreadFn, func() {
				ui.Box().Style(
					s.Position(s.Absolute), s.Top(s.Offset(-2)), s.Left(s.Offset(-2)),
					s.Width(6), s.Height(6), s.Radius(3),
					s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Accent })),
				)
			})
		}
	})
}

func (a *view) interceptPluginPanelClose(tab *state.PanelTab) bool {
	if tab == nil || isBuiltinPanelKind(tab.Kind) || a == nil || !a.bound || (a.rt == nil || a.rt.Ext == nil || a.rt.Ext.Plugins == nil) {
		return false
	}
	tabID := tab.Id
	intercepted := a.rt.Ext.Plugins.InterceptClosePanelTab(tabID, string(tab.Kind), func() {
		a.forceClosePanelTab(tabID)
		a.signals.Notify(kit.DomainPlugins)
	})
	if intercepted {
		a.signals.Notify(kit.DomainPlugins)
	}
	return intercepted
}

func (a *view) buildPluginPanelOverlays() {
	if a == nil || !a.bound || (a.rt == nil || a.rt.Ext == nil || a.rt.Ext.Plugins == nil) {
		return
	}
	type overlayKey struct {
		pluginVer uint64
		locale    string
	}
	ui.DynamicOn(func() overlayKey {
		return overlayKey{
			pluginVer: a.signals.Watch(kit.DomainPlugins),
			locale:    locales.ActiveLocale(),
		}
	}, func(k overlayKey) {
		a.rt.Ext.Plugins.BuildPanelTabOverlays(locales.In(k.locale))
	})
}

// focusActivePaneComposer 将焦点归还当前激活窗格的输入框。
func (a *view) focusActivePaneComposer() {
	if cp := a.activePane(); cp != nil {
		if h := cp.EnsureComposer().InputHandle; h.Valid() {
			h.Focus()
		}
		return
	}
	if a.composer.InputHandle.Valid() {
		a.composer.InputHandle.Focus()
	}
}

// pruneDisabledSessionPanelTabs 同步清理全部历史会话持久化面板态中已停用插件的残余标签，防止切回会话时幽灵标签复现。
func (a *view) pruneDisabledSessionPanelTabs() {
	if a == nil || !a.bound || len(a.panels.SessionPanels) == 0 {
		return
	}
	for _, st := range a.panels.SessionPanels {
		if st == nil || len(st.Tabs) == 0 {
			continue
		}
		kept := st.Tabs[:0]
		removedActive := false
		for _, tab := range st.Tabs {
			if tab == nil || isBuiltinPanelKind(tab.Kind) ||
				(a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil && a.rt.Ext.Plugins.PanelTabContributorFor(string(tab.Kind), locales.Messages{}) != nil) {
				kept = append(kept, tab)
				continue
			}
			if tab.Id == st.ActiveTabID {
				removedActive = true
			}
		}
		st.Tabs = kept
		if len(st.Tabs) == 0 {
			st.ActiveTabID = 0
			st.Open = false
		} else if removedActive {
			st.ActiveTabID = st.Tabs[0].Id
		}
	}
}

func wrapWebViewFactory(fn func(mygo.WebViewOptions) (*mygo.WebView, error)) func(mygo.WebViewOptions) *mygo.WebView {
	if fn == nil {
		return nil
	}
	return func(opts mygo.WebViewOptions) *mygo.WebView {
		wv, err := fn(opts)
		if err != nil {
			return nil
		}
		return wv
	}
}

func extractPopoutWebViewFactory(win state.PopoutWindow) func(mygo.WebViewOptions) *mygo.WebView {
	if win == nil {
		return nil
	}
	if f, ok := win.(interface {
		NewWebView(mygo.WebViewOptions) *mygo.WebView
	}); ok {
		return f.NewWebView
	}
	if f, ok := win.(interface {
		NewWebView(mygo.WebViewOptions) (*mygo.WebView, error)
	}); ok {
		return wrapWebViewFactory(f.NewWebView)
	}
	return nil
}

func (a *view) resolvePanelSessionContext(tab *state.PanelTab) (
	sessionID, ownerSessionID string,
	popout bool,
	windowID string,
	newWebView func(mygo.WebViewOptions) *mygo.WebView,
) {
	var matchedPW *state.PanelPopoutWindow
	for _, pw := range a.panels.PanelWindows {
		if pw != nil && pw.Tab == tab {
			matchedPW = pw
			break
		}
	}
	if matchedPW != nil {
		popout = true
		ownerSessionID = matchedPW.OwnerSessionID
		sessionID = matchedPW.OwnerSessionID
		newWebView = extractPopoutWebViewFactory(matchedPW.Win)
		if matchedPW.Win != nil {
			windowID = fmt.Sprintf("panel-%p", matchedPW.Win)
		} else {
			tabID := 0
			if matchedPW.Tab != nil {
				tabID = matchedPW.Tab.Id
			} else if tab != nil {
				tabID = tab.Id
			}
			windowID = fmt.Sprintf("panel-tab-%d", tabID)
		}
	}
	if sessionID == "" {
		if win := a.currentWindow(); win != nil && win.RenderPane != nil && win.RenderPane.SessionID != "" {
			sessionID = win.RenderPane.SessionID
		}
	}
	if sessionID == "" {
		sessionID = a.activeStageSessionID()
	}
	if sessionID == "" {
		sessionID = a.activeSessionID()
	}
	if !popout {
		ownerSessionID = sessionID
		windowID = "main"
		newWebView = wrapWebViewFactory(a.hostBridge.NewWebView)
	}
	return sessionID, ownerSessionID, popout, windowID, newWebView
}

// pruneDisabledPopoutPanelWindows 遍历关闭已停用插件对应的独立弹出面板窗并清理其句柄与标签资源。
func (a *view) pruneDisabledPopoutPanelWindows() bool {
	if a == nil || !a.bound || len(a.panels.PanelWindows) == 0 {
		return false
	}
	var stale []*state.PanelPopoutWindow
	for _, pw := range a.panels.PanelWindows {
		if pw == nil || pw.Closing || pw.Tab == nil || isBuiltinPanelKind(pw.Tab.Kind) {
			continue
		}
		if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil && a.rt.Ext.Plugins.PanelTabContributorFor(string(pw.Tab.Kind), locales.Messages{}) != nil {
			continue
		}
		stale = append(stale, pw)
	}
	if len(stale) == 0 {
		return false
	}
	for _, pw := range stale {
		if pw.Tab != nil {
			pw.Tab.Handle = ui.Element{}
		}
		if a.host != nil && a.host.ClosePanelWindow != nil {
			a.host.ClosePanelWindow(pw, true)
			continue
		}
		next := a.panels.PanelWindows[:0]
		for _, cur := range a.panels.PanelWindows {
			if cur != pw {
				next = append(next, cur)
			}
		}
		a.panels.PanelWindows = next
		pw.Closing = true
		if pw.Win != nil {
			pw.Win.Close()
		}
		a.cleanupPanelTab(pw.Tab)
	}
	return true
}
