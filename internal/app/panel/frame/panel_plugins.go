// panel_plugins.go 提供面板可用性上下文过滤、动态插件面板目录/渲染/元信息、关闭拦截、浮层与焦点安全辅助。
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
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// currentUIContext 返回当前渲染/事件回调绑定的窗口上下文，在无头纯逻辑或外部快捷键调用中无活跃窗口时安全返回 nil。
func currentUIContext() (c *ui.Context) {
	defer func() { _ = recover() }()
	return ui.Current()
}

func currentLocale() string {
	if uiCtx := currentUIContext(); uiCtx != nil {
		return uiCtx.Locale()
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
	if uiCtx := currentUIContext(); uiCtx != nil {
		uiCtx.Post(func() {
			if ref.Valid() {
				ref.Focus()
			}
		})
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

func isBuiltinPanelKind(kind state.PanelTabKind) bool {
	switch kind {
	case "", state.PanelStart, state.PanelTerminal, state.PanelFiles, state.PanelPreview,
		state.PanelGit, state.PanelReview, state.PanelPlan,
		state.PanelTasks, state.PanelTrace:
		return true
	default:
		return false
	}
}

// formatPanelShortcutHint 规整面板快捷键提示，统一 macOS 符号快捷键为紧凑无空格样式（如 ⌘⇧B、⌥⌘S、⌃`）。
func formatPanelShortcutHint(hint string) string {
	trimmed := strings.TrimSpace(hint)
	if trimmed == "" {
		return ""
	}
	if strings.ContainsAny(trimmed, "⌘⇧⌥⌃") {
		return strings.Join(strings.Fields(trimmed), "")
	}
	return trimmed
}

func (c *Controller) currentPanelSessionID() string {
	if c == nil || !c.bound {
		return ""
	}
	if win := c.currentWindow(); win != nil && win.RenderPane != nil {
		return strings.TrimSpace(win.RenderPane.SessionID)
	}
	if sid := strings.TrimSpace(c.activeStageSessionID()); sid != "" {
		return sid
	}
	if sid := strings.TrimSpace(c.activeScope.SessionID); sid != "" {
		return sid
	}
	return strings.TrimSpace(c.activeSessionID())
}

func (c *Controller) panelAvailabilityContextFor(sid string) stateplugins.PanelAvailabilityContext {
	cleanID := strings.TrimSpace(sid)
	cwd := ""
	if c != nil && c.bound {
		cwd = strings.TrimSpace(c.sessionCWD(cleanID))
	}
	return stateplugins.PanelAvailabilityContext{
		Session: cleanID != "",
		CWD:     cwd,
	}
}

func (c *Controller) isChatWorkspaceWithoutGit(cwd string) bool {
	if c == nil || !c.bound || cwd == "" || !c.isChatWorkspacePath(cwd) {
		return false
	}
	if c.workspace != nil && c.workspace.WorkspaceCache != nil {
		if entry := c.workspace.WorkspaceCache[cwd]; entry != nil && entry.GitStatus.IsRepo {
			return false
		}
	}
	return true
}

func (c *Controller) availablePanelCatalog(sid string, m locales.Messages) []panelCatalogEntry {
	ctx := c.panelAvailabilityContextFor(sid)
	all := c.listedPanelCatalog(m)
	out := make([]panelCatalogEntry, 0, len(all))
	for _, entry := range all {
		if entry.kind == state.PanelGit && c.isChatWorkspaceWithoutGit(ctx.CWD) {
			continue
		}
		if entry.isAvailable(ctx) {
			out = append(out, entry)
		}
	}
	return out
}

func (c *Controller) isPanelKindAvailable(sid string, kind state.PanelTabKind, m locales.Messages) bool {
	ctx := c.panelAvailabilityContextFor(sid)
	if kind == state.PanelGit && c.isChatWorkspaceWithoutGit(ctx.CWD) {
		return false
	}
	for _, entry := range c.listedPanelCatalog(m) {
		if entry.kind == kind {
			return entry.isAvailable(ctx)
		}
	}
	return true
}

func (c *Controller) canOpenPanelKind(kind state.PanelTabKind) bool {
	if c.hasDockedTabOfKind(kind) {
		return true
	}
	return c.isPanelKindAvailable(c.currentPanelSessionID(), kind, locales.In(currentLocale()))
}

func (c *Controller) rememberPluginPanelMeta(spec stateplugins.PluginPanelSpec) {
	if c == nil || spec.Kind == "" {
		return
	}
	if c.pluginMeta == nil {
		c.pluginMeta = map[string]PluginPanelMeta{}
	}
	cur := c.pluginMeta[spec.Kind]
	if strings.TrimSpace(spec.Title) != "" {
		cur.Title = strings.TrimSpace(spec.Title)
	}
	if spec.Icon != nil {
		cur.Icon = spec.Icon
	}
	c.pluginMeta[spec.Kind] = cur
}

func (c *Controller) cachedPluginPanelMeta(kind string) (PluginPanelMeta, bool) {
	if c == nil || c.pluginMeta == nil {
		return PluginPanelMeta{}, false
	}
	meta, ok := c.pluginMeta[kind]
	return meta, ok
}

func (c *Controller) fallbackPluginPanelLabel(ref statewf.PanelTabRef) string {
	if c != nil {
		if dt := c.detached[ref.ID]; dt != nil && strings.TrimSpace(dt.Title) != "" {
			return strings.TrimSpace(dt.Title)
		}
		if meta := c.tabShell[ref.ID]; meta != nil && strings.TrimSpace(meta.Title) != "" {
			return strings.TrimSpace(meta.Title)
		}
		if cached, ok := c.cachedPluginPanelMeta(ref.Kind); ok && cached.Title != "" {
			return cached.Title
		}
	}
	return ref.Kind
}

func (c *Controller) fallbackPluginPanelIcon(ref statewf.PanelTabRef) *ui.SVG {
	if c != nil {
		if dt := c.detached[ref.ID]; dt != nil && dt.Icon != nil {
			return dt.Icon
		}
		if meta := c.tabShell[ref.ID]; meta != nil && meta.Icon != nil {
			return meta.Icon
		}
		if cached, ok := c.cachedPluginPanelMeta(ref.Kind); ok && cached.Icon != nil {
			return cached.Icon
		}
	}
	return icons.Puzzle
}

func (c *Controller) listedPanelCatalog(m locales.Messages) []panelCatalogEntry {
	entries := listedPanelCatalog(m)
	if c == nil || !c.bound || c.host == nil || c.host.PluginPanelSpecs == nil {
		return entries
	}
	seen := make(map[state.PanelTabKind]struct{}, len(entries))
	for _, e := range entries {
		seen[e.kind] = struct{}{}
	}
	for _, spec := range c.host.PluginPanelSpecs(m) {
		kind := state.PanelTabKind(strings.TrimSpace(spec.Kind))
		if kind == "" {
			continue
		}
		if _, dup := seen[kind]; dup {
			continue
		}
		seen[kind] = struct{}{}
		c.rememberPluginPanelMeta(spec)
		icon := spec.Icon
		if icon == nil {
			icon = icons.Puzzle
		}
		title := strings.TrimSpace(spec.Title)
		if title == "" {
			title = string(kind)
		}
		entries = append(entries, panelCatalogEntry{
			kind:         kind,
			title:        title,
			description:  strings.TrimSpace(spec.Description),
			icon:         icon,
			shortcutHint: formatPanelShortcutHint(spec.ShortcutHint),
			tailKey:      spec.TailKey,
			multiple:     spec.Multiple,
			available:    spec.Available,
		})
	}
	return entries
}

func (c *Controller) findPluginPanelSpec(kind string, m locales.Messages) (stateplugins.PluginPanelSpec, bool) {
	if c == nil || !c.bound || c.host == nil || c.host.PluginPanelSpecs == nil || strings.TrimSpace(kind) == "" {
		return stateplugins.PluginPanelSpec{}, false
	}
	for _, spec := range c.host.PluginPanelSpecs(m) {
		if spec.Kind == kind {
			c.rememberPluginPanelMeta(spec)
			return spec, true
		}
	}
	return stateplugins.PluginPanelSpec{}, false
}

func (c *Controller) hasPluginPanelKind(kind string) bool {
	if c == nil || !c.bound || strings.TrimSpace(kind) == "" {
		return false
	}
	if c.host != nil && c.host.HasPluginPanelKind != nil {
		return c.host.HasPluginPanelKind(kind)
	}
	_, ok := c.findPluginPanelSpec(kind, locales.Messages{})
	return ok
}

func (c *Controller) panelTabMeta(ref statewf.PanelTabRef, m locales.Messages) (stateplugins.PanelTabMeta, bool) {
	if !ref.Valid() || isBuiltinPanelKind(state.PanelTabKind(ref.Kind)) || c == nil || !c.bound || c.host == nil || c.host.PanelTabMeta == nil {
		return stateplugins.PanelTabMeta{}, false
	}
	return c.host.PanelTabMeta(ref.ID, ref.Kind, m)
}

func (c *Controller) panelTabUnread(ref statewf.PanelTabRef, m locales.Messages) bool {
	if meta, ok := c.panelTabMeta(ref, m); ok {
		return meta.Unread
	}
	return false
}

func (c *Controller) pluginTabLabelFor(ref statewf.PanelTabRef, m locales.Messages) string {
	if meta, ok := c.panelTabMeta(ref, m); ok && strings.TrimSpace(meta.Title) != "" {
		title := strings.TrimSpace(meta.Title)
		c.updateTabShellMeta(ref.ID, title, nil)
		return title
	}
	if spec, ok := c.findPluginPanelSpec(ref.Kind, m); ok && strings.TrimSpace(spec.Title) != "" {
		title := strings.TrimSpace(spec.Title)
		c.updateTabShellMeta(ref.ID, title, nil)
		return title
	}
	return c.fallbackPluginPanelLabel(ref)
}

func (c *Controller) pluginTabIcon(ref statewf.PanelTabRef) *ui.SVG {
	if spec, ok := c.findPluginPanelSpec(ref.Kind, locales.Messages{}); ok && spec.Icon != nil {
		c.updateTabShellMeta(ref.ID, "", spec.Icon)
		return spec.Icon
	}
	return c.fallbackPluginPanelIcon(ref)
}

func (c *Controller) pluginTabTooltipFor(ref statewf.PanelTabRef, m locales.Messages) string {
	if meta, ok := c.panelTabMeta(ref, m); ok {
		if tip := strings.TrimSpace(meta.Tooltip); tip != "" {
			return tip
		}
		if title := strings.TrimSpace(meta.Title); title != "" {
			return title
		}
	}
	if spec, ok := c.findPluginPanelSpec(ref.Kind, m); ok {
		if desc := strings.TrimSpace(spec.Description); desc != "" {
			return desc
		}
		if title := strings.TrimSpace(spec.Title); title != "" {
			return title
		}
	}
	return c.fallbackPluginPanelLabel(ref)
}

// buildPanelTabIconWithBadge 绘制面板标签图标并在存在未读状态时于左上角叠加 6px 强调色圆点。
func (c *Controller) buildPanelTabIconWithBadge(ref statewf.PanelTabRef, fg s.Color, unreadFn func() bool, hovered *ui.Signal[bool]) {
	pal := theme.Reader()
	icon := c.TabIconFor(ref)
	icoKey := fmt.Sprintf("panel-tab-ico-%d", ref.ID)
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

func (c *Controller) interceptPluginPanelClose(ref statewf.PanelTabRef) bool {
	if !ref.Valid() || isBuiltinPanelKind(state.PanelTabKind(ref.Kind)) || c == nil || !c.bound || c.host == nil || c.host.InterceptClosePanelTab == nil {
		return false
	}
	tabID := ref.ID
	intercepted := c.host.InterceptClosePanelTab(tabID, ref.Kind, func() {
		c.Close(tabID, true)
		c.notifyPlugins()
	})
	if intercepted {
		c.notifyPlugins()
	}
	return intercepted
}

func (c *Controller) buildPluginPanelOverlays() {
	if c == nil || !c.bound || c.host == nil || c.host.BuildPluginPanelOverlays == nil {
		return
	}
	type overlayKey struct {
		pluginVer uint64
		locale    string
	}
	ui.DynamicOn(func() overlayKey {
		return overlayKey{
			pluginVer: c.signals.Watch(kit.DomainPlugins),
			locale:    locales.ActiveLocale(),
		}
	}, func(k overlayKey) {
		c.host.BuildPluginPanelOverlays(locales.In(k.locale))
	})
}

// focusActivePaneComposer 将焦点归还当前激活窗格的输入框。
func (c *Controller) focusActivePaneComposer() {
	if cp := c.activePane(); cp != nil {
		if h := cp.EnsureComposer().InputHandle; h.Valid() {
			h.Focus()
		}
		return
	}
	if c.composer != nil && c.composer.InputHandle.Valid() {
		c.composer.InputHandle.Focus()
	}
}

func (c *Controller) resolvePanelSessionContext(ref statewf.PanelTabRef) (
	sessionID, ownerSessionID string,
	popout bool,
	windowID string,
	newWebView func(mygo.WebViewOptions) *mygo.WebView,
) {
	popout, windowID, ownerSessionID, newWebView = c.ResolveWebViewTarget(ref.ID, nil)
	sessionID = ownerSessionID
	if !popout {
		if win := c.currentWindow(); win != nil && win.RenderPane != nil && strings.TrimSpace(win.RenderPane.SessionID) != "" {
			sessionID = strings.TrimSpace(win.RenderPane.SessionID)
		}
		if sessionID == "" {
			sessionID = c.currentPanelSessionID()
		}
		ownerSessionID = sessionID
	} else if sessionID == "" {
		if sid := strings.TrimSpace(ref.Owner.SessionID); sid != "" {
			sessionID = sid
			ownerSessionID = sid
		} else {
			sessionID = c.currentPanelSessionID()
		}
	}
	return sessionID, ownerSessionID, popout, windowID, newWebView
}

func (c *Controller) launchPluginPanelKind(kind state.PanelTabKind) {
	m := locales.In(currentLocale())
	spec, ok := c.findPluginPanelSpec(string(kind), m)
	if !ok {
		return
	}
	title := strings.TrimSpace(spec.Title)
	if title == "" {
		title = string(kind)
	}
	_, _ = c.Open(OpenRequest{
		Kind:      kind,
		Title:     title,
		Icon:      spec.Icon,
		Multiple:  spec.Multiple,
		OpenPanel: true,
	})
}

func (c *Controller) buildPluginPanelTabContent(ref statewf.PanelTabRef, bodyW func() float32) {
	sessionID, ownerSessionID, popout, windowID, newWebView := c.resolvePanelSessionContext(ref)
	cwd := c.sessionCWD(sessionID)

	host := ui.Column().Key(fmt.Sprintf("panel-plugin-host-%d", ref.ID)).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.MinWidth(0),
	)
	hostSize := host.Size()
	readWinSize := func() (float32, float32) { return 0, 0 }
	if uiCtx := currentUIContext(); uiCtx != nil {
		winSizeSig := uiCtx.Size()
		readWinSize = func() (float32, float32) {
			sz := winSizeSig.Get()
			return sz.Width, sz.Height
		}
	}
	fallbackSize := func() (float32, float32) {
		winW, winH := readWinSize()
		var panelW, panelH float32
		if bodyW != nil && !popout {
			panelW = bodyW()
		}
		if panelW <= 0 {
			if popout {
				panelW = winW
			} else if c.panelLastBodyW > 0 {
				panelW = c.panelLastBodyW
			} else if c.panelHandle.Valid() && c.panelHandle.Bounds().W > 0 {
				panelW = max(float32(0), c.panelHandle.Bounds().W-1)
			} else {
				panelW = state.NormalizePanelWidth(c.prefs.PanelWidth)
			}
		}
		if popout {
			panelH = max(float32(0), winH-40)
		} else if c.panelHandle.Valid() && c.panelHandle.Bounds().H > kit.MainToolbarHeight {
			panelH = c.panelHandle.Bounds().H - kit.MainToolbarHeight
		} else if winH > kit.MainToolbarHeight+kit.CardInset*2 {
			panelH = winH - kit.MainToolbarHeight - kit.CardInset*2
		}
		return panelW, panelH
	}
	liveSize := ui.NewMemo(func() ui.Size {
		sz := hostSize.Get()
		fw, fh := fallbackSize()
		if sz.Width <= 0 {
			sz.Width = fw
		}
		if sz.Height <= 0 {
			sz.Height = fh
		}
		return sz
	})
	host.Children(func() {
		// 插件面板体接口接收 locales.Messages，语言作为 DynamicOn 键传入，避免构建体直接读语言。
		ui.DynamicOn(locales.ActiveLocale, func(locale string) {
			m := locales.In(locale)
			spec, specOK := c.findPluginPanelSpec(ref.Kind, m)
			hasKind := specOK || c.hasPluginPanelKind(ref.Kind)
			initSize := liveSize.Peek()
			if !hasKind || c.host == nil || c.host.BuildPluginPanelBody == nil {
				ui.Box().Key(fmt.Sprintf("panel-plugin-disabled-%d", ref.ID)).Style(
					s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
				)
				return
			}
			if title := strings.TrimSpace(spec.Title); title != "" {
				c.updateTabShellMeta(ref.ID, title, nil)
			}
			curWin := c.currentWindow()
			req := stateplugins.PanelBodyReq{
				TabID:          ref.ID,
				TabKey:         ref.Key,
				Kind:           ref.Kind,
				SessionID:      sessionID,
				OwnerSessionID: ownerSessionID,
				CWD:            cwd,
				PanelW:         initSize.Width,
				PanelH:         initSize.Height,
				Popout:         popout,
				Shown:          popout || c.IsPanelOpen() || (curWin != nil && curWin.RenderPane != nil),
				WindowID:       windowID,
				NewWebView:     newWebView,
			}
			c.host.BuildPluginPanelBody(m, req)
		})
	})
}
