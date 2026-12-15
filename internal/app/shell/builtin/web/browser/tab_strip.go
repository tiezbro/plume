// tab_strip.go 将浏览器多网页标签平级投影到外层面板顶栏与独立弹出窗顶栏，并渲染工具栏底部 2dp 零遮挡加载进度条，
// 提供真实网页标题清洗、站点首字母彩色徽章、多 Agent 标签区分、末页关闭联动与 ReducedMotion/0fps 加载进度动效。
package browser

import (
	"net"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// browserAgentColor 从当前主题色板中按确定性色槽取柔和语义色（零硬编码 hex，明暗主题自动适配）。
func browserAgentColor(cur theme.Palette, idx int) s.Color {
	palette := [6]s.Color{
		cur.Accent,
		cur.Violet,
		cur.Ok,
		cur.Warning,
		cur.Chart5,
		cur.Chart2,
	}
	if idx < 0 {
		idx = -idx
	}
	return palette[idx%len(palette)]
}

func (p *Plugin) resolveSessionForPanelTab(tabID int) string {
	if p == nil || p.app == nil {
		return ""
	}
	kind := state.PanelTabKind(domain.PanelKind)
	for _, pw := range p.app.Panels.PanelWindows {
		if pw != nil && !pw.Closing && pw.Tab != nil && pw.Tab.Id == tabID && pw.Tab.Kind == kind {
			if owner := strings.TrimSpace(pw.OwnerSessionID); owner != "" {
				return owner
			}
		}
	}
	if sid := strings.TrimSpace(p.panelTabSessions[tabID]); sid != "" {
		return sid
	}
	return strings.TrimSpace(p.app.ActiveSessionID())
}

func (p *Plugin) tabFaviconBitmap(sessionID, tabID string) *ui.Bitmap {
	if p == nil || p.mgr == nil || tabID == "" {
		return nil
	}
	_, handle, _, ok := p.mgr.TryResolveHandle(sessionID, tabID)
	if !ok || handle == nil {
		return nil
	}
	if mp, ok := handle.(*mygoPage); ok {
		return mp.Favicon()
	}
	return nil
}

// buildInlineTabsMeta 生成单行一体化顶栏所需的 PanelTabMeta：
// 有网页标签时全部展平为平级顶栏芯片（带真实页面标题、Favicon 或首字母徽章、多 Agent 专属色点与区分标签名），
// 零标签时回落为单一「浏览器」入口标签。
func (p *Plugin) buildInlineTabsMeta(panelTabID int, sessionID string, m locales.Messages) stateplugins.PanelTabMeta {
	poolSID := strings.TrimSpace(sessionID)
	if poolSID != "" && p.mgr != nil {
		poolSID, _ = p.mgr.ResolveActor(poolSID, "", "")
	}
	meta := stateplugins.PanelTabMeta{
		Title:          m.BrowserPanelTitle(),
		OnNewInlineTab: func() { p.startNewBlankTab(poolSID) },
		Watch:          p.uiNotif.Watch,
	}
	if p.mgr == nil {
		return meta
	}
	tabs := p.mgr.ListTabs(poolSID)
	if len(tabs) == 0 {
		return meta
	}

	activeID := ""
	for _, t := range tabs {
		if t.ActiveForUser {
			activeID = t.ID
			break
		}
	}
	if activeID == "" {
		activeID = tabs[0].ID
	}

	inline := make([]stateplugins.PanelInlineTab, 0, len(tabs))
	for _, tab := range tabs {
		t := tab
		title := formatInlineTabLabel(t, m.BrowserPanelTitle())
		if t.ID == activeID {
			meta.Title = title
		}
		icon := icons.Globe
		if t.LocalPath != "" {
			icon = icons.FileCode
		}
		fav := p.tabFaviconBitmap(poolSID, t.ID)
		badgeText, badgeColorIdx := "", 0
		if fav == nil && t.LocalPath == "" {
			badgeText, badgeColorIdx = formatTabBadge(t.URL)
		}
		var agColors []int
		var agQueued []bool
		for _, ag := range t.ActiveAgents {
			agColors = append(agColors, ag.ColorIndex)
			agQueued = append(agQueued, ag.Phase == domain.LockPhaseQueued)
		}
		tid, tabURL := t.ID, t.URL
		inline = append(inline, stateplugins.PanelInlineTab{
			ID:            tid,
			Title:         title,
			Tooltip:       formatTabTooltip(t),
			Icon:          icon,
			Favicon:       fav,
			BadgeText:     badgeText,
			BadgeColorIdx: badgeColorIdx,
			Active:        tid == activeID,
			Closable:      len(t.ActiveAgents) == 0,
			Audible:       t.Audible,
			AudioMuted:    t.AudioMuted,
			AgentColors:   agColors,
			AgentQueued:   agQueued,
			AgentCount:    len(t.ActiveAgents),
			OnSelect: func() {
				p.userPinnedTab[poolSID] = true
				_, _ = p.mgr.SwitchTab(poolSID, tid, false)
				p.setAddrDraft(poolSID, tabURL)
				delete(p.pendingNewTab, poolSID)
				p.bumpSignal(p.panelRev)
				p.notifyLocalUI()
			},
			OnClose: func() {
				p.closeInlineBrowserTab(panelTabID, poolSID, tid)
			},
			OnToggleMute: func() {
				p.mgr.ToggleTabAudioMute(poolSID, tid)
				p.notifyLocalUI()
			},
		})
	}
	meta.InlineTabs = inline
	return meta
}

// closeInlineBrowserTab 关闭单张浏览器子标签；若关闭的是主窗面板内最后一张网页标签，则联动关闭外层浏览器面板标签页。
func (p *Plugin) closeInlineBrowserTab(panelTabID int, sessionID, tabID string) {
	if p == nil || p.mgr == nil {
		return
	}
	for _, t := range p.mgr.ListTabs(sessionID) {
		if t.ID == tabID && len(t.ActiveAgents) > 0 {
			return
		}
	}
	_ = p.mgr.CloseTab(sessionID, tabID)
	remaining := p.mgr.ListTabs(sessionID)
	if len(remaining) > 0 {
		for _, t := range remaining {
			if t.ActiveForUser {
				p.setAddrDraft(sessionID, t.URL)
				break
			}
		}
		p.bumpSignal(p.panelRev)
		p.notifyLocalUI()
		return
	}
	// 主窗内关闭最后一张网页标签时同步移除外层浏览器 PanelTab，避免留下空壳；独立弹出窗保持打开显示空起始页。
	if p.app != nil && panelTabID > 0 {
		idx := -1
		for i, tab := range p.app.Panels.PanelTabs {
			if tab != nil && tab.Id == panelTabID && string(tab.Kind) == domain.PanelKind {
				idx = i
				break
			}
		}
		if idx >= 0 {
			p.app.Panels.PanelTabs = slices.Delete(p.app.Panels.PanelTabs, idx, idx+1)
			if p.app.Panels.ActivePanelTabID == panelTabID {
				switch {
				case len(p.app.Panels.PanelTabs) == 0:
					p.app.Panels.ActivePanelTabID = 0
					p.app.Panels.PanelOpen = false
				case idx < len(p.app.Panels.PanelTabs):
					p.app.Panels.ActivePanelTabID = p.app.Panels.PanelTabs[idx].Id
				default:
					p.app.Panels.ActivePanelTabID = p.app.Panels.PanelTabs[len(p.app.Panels.PanelTabs)-1].Id
				}
			}
			p.CleanupPanelTab(panelTabID, domain.PanelKind)
			if p.shellHost.SyncCurrentSessionPanelPersistence != nil {
				p.shellHost.SyncCurrentSessionPanelPersistence()
			}
			p.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
			return
		}
	}
	p.setAddrDraft(sessionID, "")
	p.bumpSignal(p.panelRev)
	p.notifyLocalUI()
}

func isBareHTTPURL(raw string) bool {
	low := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://")
}

// cleanBrowserHost 提取去除协议与 www. 前缀的干净站点主机名/端口（本地文件取文件名）。
func cleanBrowserHost(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	if u.Scheme == "file" {
		if base := path.Base(u.Path); base != "" && base != "." && base != "/" {
			return base
		}
	}
	host := strings.TrimSpace(u.Host)
	if host == "" {
		return trimmed
	}
	if len(host) > 4 && strings.EqualFold(host[:4], "www.") {
		host = host[4:]
	}
	return host
}

// formatTabDisplayTitle 优先展示真实网页标题；若标题缺失或仍为裸 URL，则清洗为简洁主机名（去 https:// 与 www.）。
func formatTabDisplayTitle(t domain.TabInfo) string {
	if lbl := strings.TrimSpace(t.Title); lbl != "" && !isBareHTTPURL(lbl) {
		return lbl
	}
	if host := cleanBrowserHost(t.URL); host != "" {
		return host
	}
	if lbl := strings.TrimSpace(t.Title); lbl != "" {
		return cleanBrowserHost(lbl)
	}
	return ""
}

// formatInlineTabLabel 生成顶栏一体化标签文字：始终干净展示真实网页标题（或清洗后的主机名），
// 不在标题前后强行拼接 Agent 名称挤占空间；具体协作 Agent 与动作由悬停 Tooltip 与柔和胶囊底色自然承载。
func formatInlineTabLabel(t domain.TabInfo, fallback string) string {
	pageTitle := formatTabDisplayTitle(t)
	if pageTitle == "" {
		return fallback
	}
	return pageTitle
}

// formatTabBadge 根据访问地址提取站点品牌首字母（如 bing.com -> B、docs.github.com -> G、localhost -> L）与稳定主题色槽。
func formatTabBadge(rawURL string) (string, int) {
	hostPort := cleanBrowserHost(rawURL)
	if hostPort == "" {
		return "", 0
	}
	host := hostPort
	if h, _, err := net.SplitHostPort(hostPort); err == nil && h != "" {
		host = h
	}
	lowHost := strings.ToLower(strings.Trim(host, "[]"))
	colorIdx := int(kit.FnvMixString(14695981039346656037, strings.ToLower(hostPort)) % 6)
	if lowHost == "localhost" || lowHost == "127.0.0.1" || lowHost == "::1" || lowHost == "0.0.0.0" {
		return "L", colorIdx
	}
	if net.ParseIP(lowHost) != nil {
		return "H", colorIdx
	}
	parts := strings.Split(lowHost, ".")
	brand := parts[0]
	if len(parts) >= 2 {
		candidate := parts[len(parts)-2]
		if len(parts) >= 3 && (candidate == "co" || candidate == "com" || candidate == "org" || candidate == "net" || candidate == "gov" || candidate == "edu") {
			candidate = parts[len(parts)-3]
		}
		if candidate != "" {
			brand = candidate
		}
	}
	for _, r := range brand {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return string(unicode.ToUpper(r)), colorIdx
		}
	}
	return "", 0
}

func formatTabTooltip(t domain.TabInfo) string {
	title := formatTabDisplayTitle(t)
	host := cleanBrowserHost(t.URL)
	var parts []string
	if title != "" {
		parts = append(parts, title)
	}
	if host != "" && host != title {
		parts = append(parts, host)
	}
	if len(t.ActiveAgents) > 0 {
		var agParts []string
		for _, ag := range t.ActiveAgents {
			name := firstNonEmptyString(ag.AgentLabel, "Agent")
			if ag.ActionLabel != "" {
				agParts = append(agParts, name+" · "+ag.ActionLabel)
			} else {
				agParts = append(agParts, name+" · "+agentPhaseText(ag.Phase))
			}
		}
		parts = append(parts, strings.Join(agParts, " / "))
	}
	return strings.Join(parts, "\n")
}

func agentPhaseText(phase string) string {
	switch phase {
	case domain.LockPhaseActing:
		return locales.BrowserAgentPhaseActing()
	case domain.LockPhaseThinking:
		return locales.BrowserAgentPhaseThinking()
	case domain.LockPhaseQueued:
		return locales.BrowserAgentPhaseQueued()
	default:
		return locales.BrowserAgentPhaseActing()
	}
}

const (
	loadingBarHeight     float32 = 2
	loadingBarRadius     float32 = 1
	loadingBarStartPct   float32 = 14
	loadingBarFastPct    float32 = 78
	loadingBarCreepPct   float32 = 92
	loadingBarReducedPct float32 = 68
	loadingBarFastDur            = 1400 * time.Millisecond
	loadingBarCreepDelay         = 1350 * time.Millisecond
	loadingBarCreepDur           = 3800 * time.Millisecond
	loadingBarStepDur            = 260 * time.Millisecond
	loadingBarFinishDur          = 180 * time.Millisecond
	loadingBarFadeDelay          = 160 * time.Millisecond
	loadingBarFadeInDur          = 120 * time.Millisecond
	loadingBarFadeOutDur         = 220 * time.Millisecond
)

type toolbarLoadingState struct {
	active      bool
	tabID       string
	agentLocked bool
	colorIndex  int
	stepIndex   int
	stepTotal   int
}

func sampleToolbarLoadingState(st *browserPanelSnap, shown bool) toolbarLoadingState {
	if st == nil || st.activeTab == nil {
		return toolbarLoadingState{}
	}
	active := st.loading || st.activeTab.Creating || (!st.activeTab.Loaded && shown) ||
		(st.activeTabLock.Locked && st.activeTabLock.Phase == domain.LockPhaseActing)
	if !active {
		return toolbarLoadingState{tabID: st.activeTab.ID}
	}
	return toolbarLoadingState{
		active:      true,
		tabID:       st.activeTab.ID,
		agentLocked: st.activeTabLock.Locked,
		colorIndex:  st.activeTabLock.ColorIndex,
		stepIndex:   st.activeTabLock.StepIndex,
		stepTotal:   st.activeTabLock.StepTotal,
	}
}

func agentLoadingTargetPct(stepIndex, stepTotal int) float32 {
	if stepTotal <= 0 {
		return loadingBarReducedPct
	}
	ratio := float32(stepIndex) / float32(stepTotal)
	return min(float32(88), max(float32(26), 24+62*ratio))
}

// buildToolbarLoadingBar 在浏览器工具栏容器底部内缘绝对定位渲染 2dp 进度条，与原生 WKWebView 零像素重叠。
func (p *Plugin) buildToolbarLoadingBar(
	r ui.Reader[theme.Palette], c *ui.Context,
	sessionID string, shown bool, stateMemo *ui.Memo[*browserPanelSnap],
) {
	reducedFn := theme.ReducedOf(r)
	loadMemo := ui.NewMemo(func() toolbarLoadingState {
		return sampleToolbarLoadingState(stateMemo.Get(), shown)
	})

	initSt := ui.Untrack(loadMemo.Get)
	initReduced := ui.Untrack(reducedFn)
	initPct := float32(0)
	initOp := float32(0)
	if initSt.active {
		initOp = 1
		if initSt.agentLocked && initSt.stepTotal > 0 {
			initPct = agentLoadingTargetPct(initSt.stepIndex, initSt.stepTotal)
		} else if initReduced {
			initPct = loadingBarReducedPct
		} else {
			initPct = loadingBarStartPct
		}
	}

	pctAnim := ui.NewAnimated(initPct, ui.Animation{Duration: loadingBarFastDur, Ease: theme.EasePlumeOut})
	opAnim := ui.NewAnimated(initOp, ui.Animation{Duration: loadingBarFadeOutDur, Ease: theme.EasePlumeOut, NonMotion: true})

	lastLocked := initSt.agentLocked
	lastColorIdx := initSt.colorIndex

	var cancelCreep, cancelHide func()
	stopTimers := func() {
		if cancelCreep != nil {
			cancelCreep()
			cancelCreep = nil
		}
		if cancelHide != nil {
			cancelHide()
			cancelHide = nil
		}
	}
	ui.OnCleanup(stopTimers)

	startLoadingMotion := func(st toolbarLoadingState, restart bool) {
		stopTimers()
		lastLocked = st.agentLocked
		lastColorIdx = st.colorIndex
		reduced := ui.Untrack(reducedFn)

		if st.agentLocked && st.stepTotal > 0 {
			target := agentLoadingTargetPct(st.stepIndex, st.stepTotal)
			if restart && !reduced {
				pctAnim.Jump(min(target, loadingBarStartPct))
			}
			theme.JumpOrAnimate(opAnim, 1, ui.Animation{Duration: loadingBarFadeInDur, Ease: theme.EasePlumeOut, NonMotion: true}, reduced)
			theme.JumpOrAnimate(pctAnim, target, ui.Animation{Duration: loadingBarStepDur, Ease: theme.EasePlumeOut}, reduced)
			return
		}

		if reduced {
			opAnim.Jump(1)
			pctAnim.Jump(loadingBarReducedPct)
			return
		}
		if restart {
			pctAnim.Jump(loadingBarStartPct)
		}
		theme.JumpOrAnimate(opAnim, 1, ui.Animation{Duration: loadingBarFadeInDur, Ease: theme.EasePlumeOut, NonMotion: true}, false)
		theme.JumpOrAnimate(pctAnim, loadingBarFastPct, ui.Animation{Duration: loadingBarFastDur, Ease: theme.EasePlumeOut}, false)
		tabID := st.tabID
		cancelCreep = c.After(loadingBarCreepDelay, func() {
			cancelCreep = nil
			cur := ui.Untrack(loadMemo.Get)
			if !cur.active || cur.tabID != tabID || (cur.agentLocked && cur.stepTotal > 0) {
				return
			}
			theme.JumpOrAnimate(pctAnim, loadingBarCreepPct, ui.Animation{Duration: loadingBarCreepDur, Ease: theme.EasePlumeOut}, ui.Untrack(reducedFn))
		})
	}

	if initSt.active && !initReduced && !(initSt.agentLocked && initSt.stepTotal > 0) {
		c.Post(func() {
			cur := ui.Untrack(loadMemo.Get)
			if cur.active {
				startLoadingMotion(cur, false)
			}
		})
	}

	firstWatch := true
	ui.Watch(loadMemo.Get, func(cur, prev toolbarLoadingState) {
		if firstWatch {
			firstWatch = false
			return
		}
		if cur.active {
			restart := !prev.active || cur.tabID != prev.tabID
			startLoadingMotion(cur, restart)
			return
		}
		stopTimers()
		reduced := ui.Untrack(reducedFn)
		if reduced {
			opAnim.Jump(0)
			pctAnim.Jump(0)
			return
		}
		theme.JumpOrAnimate(pctAnim, 100, ui.Animation{Duration: loadingBarFinishDur, Ease: theme.EasePlumeOut}, false)
		cancelHide = c.After(loadingBarFadeDelay, func() {
			cancelHide = nil
			if ui.Untrack(loadMemo.Get).active {
				return
			}
			theme.JumpOrAnimate(opAnim, 0, ui.Animation{Duration: loadingBarFadeOutDur, Ease: theme.EasePlumeOut, NonMotion: true}, ui.Untrack(reducedFn))
		})
	})

	ui.Show(func() bool {
		return opAnim.Get() > 0.01 && pctAnim.Get() > 0.5
	}, func() {
		ui.Row().Key("browser-loading-"+sessionID).Style(
			s.Position(s.Absolute), s.Bottom(0), s.Left(0),
			s.Height(loadingBarHeight), s.Radius(loadingBarRadius), s.ZIndex(12),
			s.Width(func() s.Length { return s.Percent(pctAnim.Get()) }),
			s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				st := loadMemo.Get()
				locked, colorIdx := lastLocked, lastColorIdx
				if st.active {
					locked, colorIdx = st.agentLocked, st.colorIndex
				}
				base := cur.Accent
				if locked {
					base = browserAgentColor(cur, colorIdx)
				}
				return base.Alpha(0.92 * opAnim.Get())
			})),
		).IgnoreInput(true)
	})
}
