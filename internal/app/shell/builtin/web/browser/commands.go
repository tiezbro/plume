// commands.go 实现 plume.browser 的 CommandContributor（⌘T / Win Ctrl+T 新建浏览器标签页与 Cmd+K 快捷命令）
// 以及展开或切换右侧内置浏览器面板的宿主辅助方法。
package browser

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/tokens/icons"
)

type browserUIWatcher struct {
	id  uint64
	ctx *ui.Context
	fn  func()
}

// browserUINotifier 提供零互斥锁跨线程 UI 版本通知，通过 ui.Context.Post 安全切回主线程刷新 Retained 视图。
type browserUINotifier struct {
	rev      atomic.Uint64
	seq      atomic.Uint64
	watchers atomic.Pointer[[]browserUIWatcher]
}

func (n *browserUINotifier) Version() uint64 {
	if n == nil {
		return 0
	}
	return n.rev.Load()
}

func (n *browserUINotifier) Watch(c *ui.Context, fn func()) func() {
	if n == nil || c == nil || fn == nil {
		return func() {}
	}
	id := n.seq.Add(1)
	for {
		cur := n.watchers.Load()
		var next []browserUIWatcher
		if cur != nil {
			next = make([]browserUIWatcher, len(*cur)+1)
			copy(next, *cur)
			next[len(*cur)] = browserUIWatcher{id: id, ctx: c, fn: fn}
		} else {
			next = []browserUIWatcher{{id: id, ctx: c, fn: fn}}
		}
		if n.watchers.CompareAndSwap(cur, &next) {
			break
		}
	}
	return func() {
		for {
			cur := n.watchers.Load()
			if cur == nil || len(*cur) == 0 {
				return
			}
			next := make([]browserUIWatcher, 0, len(*cur))
			removed := false
			for _, w := range *cur {
				if w.id == id {
					removed = true
					continue
				}
				next = append(next, w)
			}
			if !removed || n.watchers.CompareAndSwap(cur, &next) {
				return
			}
		}
	}
}

func (n *browserUINotifier) Notify() {
	if n == nil {
		return
	}
	n.rev.Add(1)
	if cur := n.watchers.Load(); cur != nil {
		for _, w := range *cur {
			if w.ctx != nil && w.fn != nil {
				w.ctx.Post(w.fn)
			}
		}
	}
}

func (n *browserUINotifier) Clear() {
	if n != nil {
		n.watchers.Store(nil)
	}
}

func (p *Plugin) ensureSignals() {
	if p == nil {
		return
	}
	for _, dst := range []**ui.Signal[uint64]{
		&p.panelRev, &p.settingsRev, &p.bookmarkRev, &p.inspectRev, &p.overlayRev, &p.focusRev,
	} {
		if *dst == nil {
			*dst = ui.NewSignal[uint64](0)
		}
	}
	if p.vpCustomWSig == nil {
		p.vpCustomWSig = ui.NewSignal("1280")
	}
	if p.vpCustomHSig == nil {
		p.vpCustomHSig = ui.NewSignal("800")
	}
}

func (p *Plugin) bumpSignal(sig *ui.Signal[uint64]) {
	if p == nil || p.inBuild || sig == nil {
		return
	}
	sig.Set(sig.Peek() + 1)
}

func (p *Plugin) bumpAndNotify(sig *ui.Signal[uint64], domains ...kit.UIDomain) {
	if p == nil || p.inBuild {
		return
	}
	p.bumpSignal(sig)
	if p.app != nil && len(domains) > 0 {
		p.app.Signals.Notify(domains...)
	}
}

// bumpPanel 仅刷新浏览器面板内部信号与外层面板域，不广播 kit.DomainPlugins，避免连带失效聊天区快照。
func (p *Plugin) bumpPanel()    { p.bumpAndNotify(p.panelRev, kit.DomainPanel) }
func (p *Plugin) bumpBookmark() { p.bumpAndNotify(p.bookmarkRev, kit.DomainSettings) }
func (p *Plugin) bumpInspect()  { p.bumpSignal(p.inspectRev) }
func (p *Plugin) bumpOverlay()  { p.bumpSignal(p.overlayRev) }
func (p *Plugin) bumpFocus()    { p.bumpSignal(p.focusRev) }
func (p *Plugin) bumpSettings() {
	p.bumpAndNotify(p.settingsRev, kit.DomainSettings, kit.DomainOverlays)
}

func (p *Plugin) addrDraftSig(sessionID, fallback string) *ui.Signal[string] {
	if sig, ok := p.addrDraftSigs[sessionID]; ok && sig != nil {
		return sig
	}
	initVal, has := p.addrDrafts[sessionID]
	if !has {
		initVal = fallback
		p.addrDrafts[sessionID] = initVal
	}
	sig := ui.NewSignal(initVal)
	p.addrDraftSigs[sessionID] = sig
	return sig
}

func (p *Plugin) setAddrDraft(sessionID, val string) {
	p.addrDrafts[sessionID] = val
	if sig, ok := p.addrDraftSigs[sessionID]; ok && sig != nil && !p.inBuild {
		sig.Set(val)
	}
}

// CmdKEntries 向 Cmd+K 命令面板贡献内置浏览器相关快捷动作。
func (p *Plugin) CmdKEntries(sessionID string, m locales.Messages) []stateplugins.PluginCmdKEntry {
	if !p.enabled.Load() {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" && p.app != nil {
		sid = p.app.ActiveSessionID()
	}
	return []stateplugins.PluginCmdKEntry{
		{
			ID: "browser.open", Group: m.BrowserPanelTitle(), Title: m.BrowserCmdOpen(),
			Keywords: []string{"browser", "web", "url", "浏览器"}, Icon: icons.Compass,
			Run: func() {
				p.ensurePanelOpen(sid)
				p.bumpPanel()
			},
		},
		{
			ID: "browser.new-tab", Group: m.BrowserPanelTitle(), Title: m.BrowserCmdNewTab(),
			Keywords: []string{"browser", "tab", "new tab", "标签页"}, Icon: icons.Plus,
			Run: func() { p.startNewBlankTab(sid) },
		},
		{
			ID: "browser.devtools", Group: m.BrowserPanelTitle(), Title: m.BrowserCmdToggleDevTools(),
			Keywords: []string{"devtools", "inspector", "开发者工具"}, Icon: icons.Code2,
			Run: func() { p.toggleActiveDevTools(sid) },
		},
		{
			ID: "browser.settings", Group: m.BrowserPanelTitle(), Title: m.BrowserCmdOpenSettings(),
			Keywords: []string{"browser", "settings", "bookmarks", "cookies", "浏览器设置"}, Icon: icons.Settings,
			Run: func() {
				if p.app != nil {
					p.app.OpenSettings(state.SecBrowser)
				}
			},
		},
	}
}

// SlashCommands 内置浏览器不注册斜杠命令。
func (*Plugin) SlashCommands(locales.Messages) []commands.Entry { return nil }

// HandleGlobalShortcut 在 MyGo 1.0 下由 BuildPanelBody 挂载的窗口级 ui.Shortcut(⌘T / Ctrl+T) 声明式接管，此处返回 false。
func (p *Plugin) HandleGlobalShortcut(_ string) bool { return false }

func focusedBrowserPopout(a *state.App) *state.PanelPopoutWindow {
	if a == nil {
		return nil
	}
	for _, pw := range a.Panels.PanelWindows {
		if pw != nil && !pw.Closing && pw.Tab != nil && string(pw.Tab.Kind) == domain.PanelKind && pw.Win != nil && pw.Win.IsFocused() {
			return pw
		}
	}
	return nil
}

func (p *Plugin) isBrowserPanelFocusedOrActive() bool {
	if p.app == nil {
		return false
	}
	if p.app.Panels.PanelOpen {
		if active := p.app.ActivePanelTab(); active != nil && string(active.Kind) == domain.PanelKind {
			return true
		}
	}
	return focusedBrowserPopout(p.app) != nil
}

func (p *Plugin) focusedBrowserPopoutSession() string {
	if pw := focusedBrowserPopout(p.app); pw != nil {
		return strings.TrimSpace(pw.OwnerSessionID)
	}
	return ""
}

func (p *Plugin) startNewBlankTab(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" && p.app != nil {
		sid = p.app.ActiveSessionID()
	}
	if p.mgr.AgentLock(sid).Locked {
		return
	}
	p.ensurePanelOpen(sid)
	p.setAddrDraft(sid, "")
	p.addrFocused[sid] = true
	p.pendingNewTab[sid] = true
	p.bumpFocus()
}

func (p *Plugin) toggleActiveDevTools(sessionID string) {
	tabs := p.mgr.ListTabs(sessionID)
	for _, t := range tabs {
		if t.ActiveForUser {
			if mp, ok := p.mgr.HandleByID(sessionID, t.ID).(*mygoPage); ok {
				mp.ToggleDevTools()
			}
			return
		}
	}
}

func findOpenBrowserPopout(a *state.App, kind state.PanelTabKind, sid string) *state.PanelPopoutWindow {
	if a == nil {
		return nil
	}
	sid = strings.TrimSpace(sid)
	var fallback *state.PanelPopoutWindow
	for _, pw := range a.Panels.PanelWindows {
		if pw == nil || pw.Closing || pw.Tab == nil || pw.Tab.Kind != kind {
			continue
		}
		if sid != "" && strings.TrimSpace(pw.OwnerSessionID) == sid {
			return pw
		}
		if fallback == nil {
			fallback = pw
		}
	}
	return fallback
}

func (p *Plugin) ensurePanelOpen(sessionID string) {
	if p.app == nil {
		return
	}
	a := p.app
	kind := state.PanelTabKind(domain.PanelKind)
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = a.ActiveSessionID()
	}
	// 若同类型浏览器独立弹出窗已存在且未关闭，直接聚焦并刷新该弹出窗，严禁在主窗克隆重复标签引发双窗乒乓。
	if pw := findOpenBrowserPopout(a, kind, sid); pw != nil {
		title := locales.In("").BrowserPanelTitle()
		for _, t := range p.mgr.ListTabs(sid) {
			if t.ActiveForUser && strings.TrimSpace(t.Title) != "" {
				title = t.Title
				break
			}
		}
		pw.Tab.Title = title
		a.Signals.Notify(kit.DomainPanel)
		if pw.Win != nil {
			pw.Win.Focus()
			pw.Win.Update(func() {})
		}
		return
	}
	if existing := a.FindPanelTabByKind(kind); existing != nil {
		a.DropActiveStartTab()
		a.Panels.PanelOpen = true
		a.Panels.ActivePanelTabID = existing.Id
	} else {
		a.Panels.NextPanelTabID++
		a.Panels.PanelOpen = true
		a.InsertPanelTab(&state.PanelTab{
			Id: a.Panels.NextPanelTabID, Kind: kind, Title: locales.In("").BrowserPanelTitle(),
		})
	}
	if p.shellHost.SyncCurrentSessionPanelPersistence != nil {
		p.shellHost.SyncCurrentSessionPanelPersistence()
	}
	a.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
}

// closeAllBrowserPanels 在插件热停用时收敛关闭主窗与弹出窗中全部内置浏览器面板标签（须在 UI 主线程调用）。
func (p *Plugin) closeAllBrowserPanels() {
	if p.app == nil {
		return
	}
	a := p.app
	kind := state.PanelTabKind(domain.PanelKind)
	removed := false
	kept := a.Panels.PanelTabs[:0]
	for _, tab := range a.Panels.PanelTabs {
		if tab != nil && tab.Kind == kind {
			removed = true
			delete(p.popoutState, tab.Id)
			continue
		}
		kept = append(kept, tab)
	}
	if removed {
		a.Panels.PanelTabs = kept
		if a.ActivePanelTab() == nil {
			a.Panels.ActivePanelTabID = 0
			a.Panels.PanelOpen = false
		}
	}
	for _, pw := range a.Panels.PanelWindows {
		if pw != nil && !pw.Closing && pw.Tab != nil && pw.Tab.Kind == kind && pw.Win != nil {
			pw.Closing = true
			pw.Win.Close()
			removed = true
		}
	}
	if removed {
		if p.shellHost.SyncCurrentSessionPanelPersistence != nil {
			p.shellHost.SyncCurrentSessionPanelPersistence()
		}
		a.Signals.Notify(kit.DomainPanel, kit.DomainLayout, kit.DomainPlugins)
	}
}

const browserAsyncOpTimeout = 30 * time.Second

func (p *Plugin) runTabAsyncOp(onDone func(), fn func(ctx context.Context) error) {
	baseCtx := p.lifeCtx()
	go func() {
		if onDone != nil {
			defer onDone()
		}
		if !p.enabled.Load() || baseCtx.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(baseCtx, browserAsyncOpTimeout)
		defer cancel()
		if err := fn(ctx); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, domain.ErrTabNotFound) && p.enabled.Load() && baseCtx.Err() == nil {
			p.notifyToast(err.Error(), true)
		}
		if p.enabled.Load() && baseCtx.Err() == nil {
			p.requestRepaint()
		}
	}()
}

func (p *Plugin) openTargetFromUI(sessionID string, target domain.ResolvedTarget, newTab bool, openPanel bool) (domain.TabInfo, error) {
	prep, err := p.mgr.PrepareOpenTab(sessionID, target, newTab, false)
	if err != nil {
		return domain.TabInfo{}, err
	}
	p.setAddrDraft(sessionID, prep.Info.URL)
	if openPanel {
		p.ensurePanelOpen(sessionID)
	}
	p.bumpPanel()
	p.requestRepaint()
	p.runTabAsyncOp(nil, func(ctx context.Context) error {
		_, _, cErr := p.mgr.CompleteOpenTab(ctx, prep)
		return cErr
	})
	return prep.Info, nil
}

func (p *Plugin) scheduleTabReload(sessionID, tabID string) {
	if p == nil || !p.enabled.Load() || strings.TrimSpace(tabID) == "" {
		return
	}
	key := sessionID + "\x00" + tabID
	if _, loaded := p.reloadingTabs.LoadOrStore(key, struct{}{}); loaded {
		return
	}
	p.runTabAsyncOp(func() { p.reloadingTabs.Delete(key) }, func(ctx context.Context) error {
		_, _, err := p.mgr.ResolveHandle(ctx, sessionID, tabID, false)
		return err
	})
}

func (p *Plugin) runAsyncIfEnabled(fn func(context.Context)) {
	runCtx := p.lifeCtx()
	go func() {
		if !p.enabled.Load() || runCtx.Err() != nil {
			return
		}
		fn(runCtx)
		p.requestRepaint()
	}()
}

func (p *Plugin) consumePendingNewTab(sessionID string) bool {
	openNew := p.pendingNewTab[sessionID]
	delete(p.pendingNewTab, sessionID)
	return openNew
}

func (p *Plugin) runToolbarNavAction(handle domain.PageHandle, actionName string) {
	if handle == nil {
		return
	}
	if mp, ok := handle.(*mygoPage); ok {
		switch actionName {
		case "back":
			mp.GoBackNonBlocking()
		case "forward":
			mp.GoForwardNonBlocking()
		case "reload":
			mp.ReloadNonBlocking()
		}
		return
	}
	p.runAsyncIfEnabled(func(runCtx context.Context) {
		ctx, cancel := context.WithTimeout(runCtx, browserAsyncOpTimeout)
		defer cancel()
		_, _ = handle.Act(ctx, domain.ActRequest{Action: actionName})
	})
}

func (p *Plugin) applyViewportFromUI(sessionID, tabID string, vp domain.ViewportSpec) {
	info, h, ok := p.mgr.UpdateViewportNonBlocking(sessionID, tabID, vp)
	if !ok || h == nil {
		return
	}
	norm := info.Viewport
	p.runAsyncIfEnabled(func(runCtx context.Context) {
		ctx, cancel := context.WithTimeout(runCtx, browserAsyncOpTimeout)
		defer cancel()
		_ = h.SetViewport(ctx, norm)
	})
}

func (p *Plugin) navigateFromOmnibox(m locales.Messages, sessionID, cwd, raw string, newTab bool) {
	dataDir := ""
	if p.app != nil {
		dataDir = p.app.DataDir
	}
	target, err := domain.ResolveOmniboxInput(raw, p.settings.Get(), domain.PolicyOptions{CWD: cwd, DataDir: dataDir})
	if err != nil {
		var sb *domain.SchemeBlockedError
		if errors.As(err, &sb) {
			p.notifyToast(m.BrowserSchemeBlocked(), true)
			return
		}
		p.notifyToast(err.Error(), true)
		return
	}
	if _, err := p.openTargetFromUI(sessionID, target, newTab, false); err != nil {
		p.notifyToast(err.Error(), true)
	}
}

func (p *Plugin) openExternalFromToolbar(st *browserPanelSnap) {
	if st == nil || st.agentLock.Locked || st.curURL == "" {
		return
	}
	if _, isLocal, vErr := domain.ValidateOpenURLScheme(st.curURL); vErr != nil || isLocal {
		p.notifyToast(locNow().BrowserSchemeBlocked(), true)
		return
	}
	if err := mygo.Shell.OpenExternal(st.curURL); err != nil {
		p.notifyToast(err.Error(), true)
	}
}

func (p *Plugin) toggleInspectMode(sessionID string, handle domain.PageHandle) {
	next := !p.inspectActive
	p.inspectActive, p.inspectSession = next, sessionID
	if !next {
		p.inspectCard = nil
		p.stopInspectPoller()
	}
	if mp, ok := handle.(*mygoPage); ok {
		mp.SetInspectMode(next)
		if next {
			p.startInspectPoller(sessionID, mp)
		}
	}
	p.bumpInspect()
}
