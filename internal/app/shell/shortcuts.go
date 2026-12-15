// shortcuts.go 集中处理主窗口全局快捷键与导航键位仲裁，避免与弹窗、设置页及面板内快捷键冲突。
package shell

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chattools "plume/internal/app/chat/tools"
	deskbridge "plume/internal/app/desktop/bridge"
	deskoverlays "plume/internal/app/desktop/overlays"
	panelfiles "plume/internal/app/panel/files"
	panelframe "plume/internal/app/panel/frame"
	panelpreview "plume/internal/app/panel/preview"
	panelterminal "plume/internal/app/panel/terminal"
	"plume/internal/app/shell/turnhost"
	sidebarrail "plume/internal/app/sidebar/rail"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/extproviders"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *app) resolvePageToolbarFn(_ ui.Reader[theme.Palette]) func() {
	if a.AgentRuntime.SidebarNav.IsExtensions() {
		return func() { turnhost.BuildExtensionsTopBar(&a.App, &a.turnHost) }
	}
	return nil
}

func (a *app) buildMainSessionToolbar(palRes ui.Reader[theme.Palette], stageW float32) {
	if a.extUI != nil && a.CurrentID != "" {
		a.extUI.BuildSessionToolbar(a.CurrentID)
	}
	if a.CurrentID != "" && a.CurrentProject() == nil {
		if chatCWD := a.CurrentSessionCWD(); a.IsChatWorkspacePath(chatCWD) {
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:              "chat-ws-top-btn",
				Label:            func() string { return "临时工作区" },
				Tooltip:          func() string { return "临时工作区：" + chatCWD + " · 点击查看文件" },
				TooltipPlacement: theme.TooltipBottom,
				Tone:             primitive.ToneBare,
				Radius:           primitive.RadiusBtn,
				Height:           24,
				Padding:          s.Padding(0, 8),
				Align:            s.Center,
				ExtraStyle: []s.Attr{
					theme.StyleOf(palRes, func(cur theme.Palette) s.Attr {
						return s.Of(
							s.Background(cur.Ink.Alpha(theme.Lerp(0.04, 0.06, cur.DarkMix))),
							s.Hover(s.Background(cur.CardHover)),
							s.Pressed(s.Background(cur.Elevated)),
							theme.HoverAttr(cur.Animating),
						)
					}),
				},
				OnClick: func() { panelfiles.OpenFilesPanel(&a.App, &a.panels.files) },
				Children: func(_ primitive.InteractiveState) {
					ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
						ui.Icon(icons.FolderOpen).Style(
							s.Width(12.5),
							s.Height(12.5),
							s.TextColor(theme.ColorOf(palRes, func(cur theme.Palette) s.Color { return cur.Icon })),
							s.NoShrink(true),
						)
						ui.Text("临时工作区").Style(
							s.FontSize(11.5),
							s.FontWeight(theme.WeightMedium),
							s.TextColor(theme.ColorOf(palRes, func(cur theme.Palette) s.Color { return cur.InkMuted })),
							s.SingleLine(true),
						)
					})
				},
			})
		}
	}
	sidebarrail.BuildTopRightMetersInline(&a.App, &a.sidebar.rail, stageW, false)
	deskoverlays.BuildEnvironmentToggle(&a.App, &a.desktop.overlays)
}

// registerGlobalShortcuts 在主窗口根视图挂载时一次性声明式注册全局快捷键与插件/条件键位仲裁。
// 与原生菜单栏对齐：仅在设置页开启且无子模态阻塞时，允许 Cmd/Ctrl+K 与 Cmd/Ctrl+N 切出设置页。
func (a *app) registerGlobalShortcuts() {
	mainWin := a.MainWindow()
	leaveStandalonePages := func() {
		a.AgentRuntime.LeaveExtensions()
		a.LeavePluginRailPage()
		a.Signals.Notify(kit.DomainLayout, kit.DomainSidebar)
	}
	modalOpen := func() bool { return deskbridge.HasModalBackdropOpen(&a.App, &a.desktop.bridge) }
	canLeaveSettingsModal := func() bool {
		return a.Settings.SettingsOpen && !deskbridge.HasBlockingNavModal(&a.App, &a.desktop.bridge, true, true)
	}
	runPanelAction := func(fn func()) {
		if modalOpen() || mainWin.CmdK.Open {
			return
		}
		mainWin.CloseTransientPopovers()
		leaveStandalonePages()
		fn()
	}
	bindPanelToggle := func(mods ui.Modifiers, key ui.Key, kind state.PanelTabKind) {
		ui.Shortcut(mods, key, func() { runPanelAction(func() { panelframe.TogglePanelKindShortcut(&a.App, &a.panels.frame, kind) }) })
	}

	ui.Show(func() bool {
		a.watchDomains(kit.DomainOverlays, kit.DomainLayout, kit.DomainSettings)
		mainWin.OverlaySignals().WatchModalSignals()
		return !modalOpen() && mainWin.ActivePluginRailPage == ""
	}, func() {
		ui.DynamicOn(a.Signals.Signal(kit.DomainPlugins).Get, func(uint64) {
			if a.desktop.windows.HandlePluginGlobalShortcut != nil {
				a.desktop.windows.HandlePluginGlobalShortcut(a.ActiveSessionID())
			}
		})
	})

	ui.Shortcut(ui.Cmd, ui.KeyK, a.triggerCmdKShortcut)
	ui.Shortcut(ui.Cmd, ui.KeyN, func() {
		if modalOpen() {
			if canLeaveSettingsModal() {
				a.CloseSettings()
				mainWin.CmdK.Open = false
				mainWin.CloseTransientPopovers()
				leaveStandalonePages()
				a.sessions.OpenLooseNewChat()
				a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			}
			return
		}
		if !mainWin.CmdK.Open {
			leaveStandalonePages()
			a.sessions.OpenLooseNewChat()
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyComma, func() {
		if !modalOpen() {
			a.OpenSettings("")
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyB, a.triggerToggleSidebarShortcut)
	bindPanelToggle(ui.Ctrl, ui.KeyBackquote, state.PanelTerminal)
	ui.Shortcut(ui.Cmd|ui.Alt, ui.KeyP, func() { runPanelAction(func() { panelpreview.FocusPreviewPanel(&a.App, &a.panels.preview) }) })
	bindPanelToggle(ui.Cmd, ui.KeyP, state.PanelFiles)
	registerGitPanelToggleShortcut(runtime.GOOS, func() {
		runPanelAction(func() { panelframe.TogglePanelKindShortcut(&a.App, &a.panels.frame, state.PanelGit) })
	})
	bindPanelToggle(ui.Cmd, ui.KeyJ, state.PanelTasks)
	bindPanelToggle(ui.Cmd, ui.KeyL, state.PanelTrace)

	// 终端搜索：仅当终端面板打开且当前标签页为终端、无遮罩时挂载，避免抢占编辑器/网页查找。
	ui.Show(func() bool {
		a.watchDomains(kit.DomainPanel, kit.DomainOverlays, kit.DomainLayout)
		if modalOpen() || mainWin.CmdK.Open || a.AgentRuntime.SidebarNav.IsExtensions() || mainWin.ActivePluginRailPage != "" || !a.panelCtrl.IsPanelOpen() {
			return false
		}
		ref, ok := a.panelCtrl.ActiveTab()
		return ok && ref.Kind == string(state.PanelTerminal) && panelterminal.HasLiveTerminal(&a.panels.terminal, ref.ID)
	}, func() {
		mods := ui.Cmd
		if runtime.GOOS != "darwin" {
			mods = ui.Ctrl | ui.Shift
		}
		ui.Shortcut(mods, ui.KeyF, func() {
			if ref, ok := a.panelCtrl.ActiveTab(); ok && ref.Kind == string(state.PanelTerminal) && panelterminal.HasLiveTerminal(&a.panels.terminal, ref.ID) {
				panelterminal.OpenSearch(&a.App, &a.panels.terminal, ref.ID)
			}
		})
	})

	// 会话前后历史导航：无浮层遮罩且不在插件独立页时挂载。
	ui.Show(func() bool {
		a.watchDomains(kit.DomainOverlays, kit.DomainLayout)
		return !a.hasAnyOverlayOpen() && mainWin.ActivePluginRailPage == ""
	}, func() {
		step := func(delta int) {
			if !a.hasAnyOverlayOpen() && mainWin.ActivePluginRailPage == "" && !panelframe.PanelFocusWithin(&a.App, &a.panels.frame) {
				a.sessions.StepHistory(delta)
			}
		}
		ui.Shortcut(0, ui.KeyBack, func() { step(-1) })
		ui.Shortcut(0, ui.KeyForward, func() { step(1) })
		if runtime.GOOS == "darwin" {
			ui.Shortcut(ui.Cmd, ui.KeyBracketLeft, func() { step(-1) })
			ui.Shortcut(ui.Cmd, ui.KeyBracketRight, func() { step(1) })
		} else {
			ui.Shortcut(ui.Alt, ui.KeyLeft, func() { step(-1) })
			ui.Shortcut(ui.Alt, ui.KeyRight, func() { step(1) })
		}
	})

	// 全局 Escape 仲裁：按 编辑态退出 → 退出插件独立页 → 取消面板全屏 → 停止当前对话 依次生效；无处理目标时不挂载。
	ui.Show(func() bool {
		a.watchDomains(kit.DomainOverlays, kit.DomainLayout, kit.DomainPanel, kit.DomainSidebar, kit.DomainChat)
		_ = mainWin.EnvCard.Version()
		if a.hasAnyOverlayOpen() {
			return false
		}
		inExt, inPlugin := a.AgentRuntime.SidebarNav.IsExtensions(), mainWin.ActivePluginRailPage != ""
		return a.SessionList.Shortcuts.HasAnyEditMode() || inPlugin ||
			(!inExt && a.panelCtrl.IsPanelOpen() && a.panelCtrl.IsMaximized()) ||
			(!inExt && a.Composer.InputHistoryCursor < 0 && !chattools.HasActiveHumanCardForCurrent(&a.App))
	}, func() {
		ui.Shortcut(0, ui.KeyEscape, func() {
			if a.hasAnyOverlayOpen() {
				return
			}
			inExt, inPlugin := a.AgentRuntime.SidebarNav.IsExtensions(), mainWin.ActivePluginRailPage != ""
			switch {
			case a.SessionList.Shortcuts.HasAnyEditMode():
				a.SessionList.Shortcuts.ExitAllEditModes()
				a.Signals.Notify(kit.DomainSidebar)
			case inPlugin:
				a.LeavePluginRailPage()
				a.Signals.Notify(kit.DomainLayout, kit.DomainSidebar)
			case !inExt && a.panelCtrl.IsPanelOpen() && a.panelCtrl.IsMaximized() && !panelframe.PanelConsumesEscapeWithHost(&a.App, &a.panels.frame):
				panelframe.SetPanelMaximized(&a.App, &a.panels.frame, false)
			case !inExt && !panelframe.PanelFocusWithin(&a.App, &a.panels.frame) && a.Composer.InputHistoryCursor < 0 && !chattools.HasActiveHumanCardForCurrent(&a.App):
				a.turns.StopCurrent()
			}
		})
	})
}

// registerGitPanelToggleShortcut 注册 Git 面板切换快捷键（macOS 为 ⌘⇧R，Windows/Linux 兼容 Cmd/Ctrl+Shift+R）。
func registerGitPanelToggleShortcut(goos string, onTrigger func()) {
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyR, onTrigger)
	if goos != "darwin" {
		ui.Shortcut(ui.Ctrl|ui.Shift, ui.KeyR, onTrigger)
	}
}

func (a *app) triggerCmdKShortcut() {
	mainWin := a.MainWindow()
	if deskbridge.HasModalBackdropOpen(&a.App, &a.desktop.bridge) {
		if mainWin.CmdK.Open {
			deskoverlays.ToggleCmdK(&a.App)
		} else if a.Settings.SettingsOpen && !deskbridge.HasBlockingNavModal(&a.App, &a.desktop.bridge, true, true) {
			a.CloseSettings()
			deskoverlays.ToggleCmdK(&a.App)
		}
		return
	}
	deskoverlays.ToggleCmdK(&a.App)
}

func (a *app) triggerToggleSidebarShortcut() {
	if !deskbridge.HasModalBackdropOpen(&a.App, &a.desktop.bridge) && !a.MainWindow().CmdK.Open && !a.Settings.SettingsOpen {
		deskbridge.ToggleSidebarClean(&a.App)
	}
}

func (a *app) handleRichInputConflictShortcut(mods ui.Modifiers, key ui.Key) bool {
	if mods != ui.Cmd {
		return false
	}
	mainWin := a.MainWindow()
	switch key {
	case ui.KeyB:
		a.triggerToggleSidebarShortcut()
		return true
	case ui.KeyK:
		a.triggerCmdKShortcut()
		return true
	case ui.KeyBracketLeft, ui.KeyBracketRight:
		if runtime.GOOS == "darwin" && !a.hasAnyOverlayOpen() && mainWin.ActivePluginRailPage == "" && !panelframe.PanelFocusWithin(&a.App, &a.panels.frame) {
			delta := 1
			if key == ui.KeyBracketLeft {
				delta = -1
			}
			a.sessions.StepHistory(delta)
			return true
		}
	case ui.KeyL:
		if runtime.GOOS != "darwin" && !deskbridge.HasModalBackdropOpen(&a.App, &a.desktop.bridge) && !mainWin.CmdK.Open {
			mainWin.CloseTransientPopovers()
			a.AgentRuntime.LeaveExtensions()
			a.LeavePluginRailPage()
			a.Signals.Notify(kit.DomainLayout, kit.DomainSidebar)
			panelframe.TogglePanelKindShortcut(&a.App, &a.panels.frame, state.PanelTrace)
			return true
		}
	}
	return false
}

type (
	extCmdSnapshot struct {
		at      time.Time
		epoch   uint64
		entries []extproviders.CommandEntry
	}
	extMentionSnapshot struct {
		key   string
		at    time.Time
		items []stateplugins.MentionItem
	}
	extMentionReq struct {
		key string
		at  time.Time
	}
)

// externalCommandMentionBridge 无锁非阻塞桥接外部插件 CommandHub 与 MentionHub 至桌面壳层命令与补全扩展槽。
type externalCommandMentionBridge struct {
	app           *app
	rt            *state.Runtime
	pluginRT      *pluginruntime.Runtime
	cmdCache      atomic.Pointer[extCmdSnapshot]
	cmdEpoch      atomic.Uint64
	cmdFetching   atomic.Bool
	mentionCache  atomic.Pointer[extMentionSnapshot]
	mentionIssued atomic.Pointer[extMentionReq]
	mentionSeq    atomic.Uint64
	mentionVer    atomic.Uint64
}

func (b *externalCommandMentionBridge) invalidate() {
	if b != nil {
		b.cmdEpoch.Add(1)
		b.mentionCache.Store(nil)
		b.mentionIssued.Store(nil)
		b.mentionVer.Add(1)
	}
}

func (b *externalCommandMentionBridge) hasCommandProviders() bool {
	return b != nil && b.pluginRT != nil && b.pluginRT.CommandHub() != nil
}

func (b *externalCommandMentionBridge) hasMentionProviders() bool {
	return b != nil && b.pluginRT != nil && b.pluginRT.MentionHub() != nil
}

func (b *externalCommandMentionBridge) mentionRevision() uint64 {
	if b == nil {
		return 0
	}
	return b.mentionVer.Load()
}

func (b *externalCommandMentionBridge) hasCommand(prefix, name string) bool {
	raw, clean := strings.TrimSpace(name), strings.TrimLeft(strings.TrimSpace(name), "/$")
	if clean == "" {
		return false
	}
	for _, e := range b.listCommands() {
		if strings.EqualFold(e.FullName(), raw) || (e.Prefix == prefix && strings.EqualFold(e.Name, clean)) {
			return true
		}
	}
	return false
}

func (b *externalCommandMentionBridge) listCommands() []extproviders.CommandEntry {
	if b == nil || b.pluginRT == nil || b.pluginRT.CommandHub() == nil {
		return nil
	}
	epoch, snap := b.cmdEpoch.Load(), b.cmdCache.Load()
	if snap != nil && snap.epoch == epoch && time.Since(snap.at) < 2*time.Second {
		return snap.entries
	}
	if b.rt != nil && b.cmdFetching.CompareAndSwap(false, true) {
		hub, rt := b.pluginRT.CommandHub(), b.rt
		rt.Spawn(func() {
			defer b.cmdFetching.Store(false)
			ctx, cancel := context.WithTimeout(cmp.Or(rt.LifeCtx, context.Background()), 2*time.Second)
			defer cancel()
			list := hub.ListAll(ctx)
			b.cmdCache.Store(&extCmdSnapshot{at: time.Now(), epoch: epoch, entries: list})
			rt.Dispatch(func() { b.app.Signals.Notify(kit.DomainComposer, kit.DomainPlugins) })
		})
	}
	if snap != nil {
		return snap.entries
	}
	return nil
}

func (b *externalCommandMentionBridge) filterCommands(prefix string) (out []commands.Entry) {
	for _, e := range b.listCommands() {
		if e.Prefix == prefix {
			out = append(out, commands.Entry{Name: e.Name, Description: cmp.Or(e.Description, e.Title), ArgumentHint: e.Usage, Source: e.PluginID})
		}
	}
	return out
}
func (b *externalCommandMentionBridge) SlashCommands(_ locales.Messages) []commands.Entry {
	return b.filterCommands("/")
}
func (b *externalCommandMentionBridge) DollarCommands(_ locales.Messages) []commands.Entry {
	return b.filterCommands("$")
}

func (b *externalCommandMentionBridge) CmdKEntries(sessionID string, _ locales.Messages) (out []stateplugins.PluginCmdKEntry) {
	names := map[string]string{}
	if b.pluginRT != nil {
		for _, cat := range b.pluginRT.CatalogSnapshot() {
			names[cat.ID] = cmp.Or(strings.TrimSpace(cat.Name), cat.ID)
		}
	}
	for _, e := range b.listCommands() {
		item := e
		out = append(out, buildExternalCmdKEntry(item, names[item.PluginID], func() {
			b.executeExternalCommand(sessionID, item.FullName(), "")
		}))
	}
	return out
}
func (*externalCommandMentionBridge) HandleGlobalShortcut(_ string) bool { return false }
func (b *externalCommandMentionBridge) ExecuteSlashCommand(s, n, a string) bool {
	return b.matchAndExecute(s, "/", n, a)
}
func (b *externalCommandMentionBridge) ExecuteDollarCommand(s, n, a string) bool {
	return b.matchAndExecute(s, "$", n, a)
}

func (b *externalCommandMentionBridge) matchAndExecute(sessionID, prefix, name, args string) bool {
	raw, clean := strings.TrimSpace(name), strings.TrimLeft(strings.TrimSpace(name), "/$")
	for _, e := range b.listCommands() {
		if clean != "" && (strings.EqualFold(e.FullName(), raw) || (e.Prefix == prefix && strings.EqualFold(e.Name, clean))) {
			return b.executeExternalCommand(sessionID, e.FullName(), args)
		}
	}
	return false
}

func (b *externalCommandMentionBridge) executeExternalCommand(sessionID, fullName, args string) bool {
	if fullName == "" || b.rt == nil || b.pluginRT == nil || b.pluginRT.CommandHub() == nil {
		return false
	}
	sid := cmp.Or(strings.TrimSpace(sessionID), b.app.ActiveSessionID())
	hub, rt := b.pluginRT.CommandHub(), b.rt
	cwd := b.app.SessionCWD(sid)
	rt.Spawn(func() {
		cmdCtx, cancel := context.WithTimeout(cmp.Or(rt.LifeCtx, context.Background()), 15*time.Second)
		execPluginID, resp, _, err := hub.ExecuteWithPlugin(cmdCtx, fullName, args, sid, cwd)
		cancel()
		rt.Dispatch(func() {
			if err != nil {
				b.app.PushToast(ui.Toast{Title: fmt.Sprintf("%s: %v", fullName, err), Type: "error"})
				return
			}
			var cmdMeta struct {
				AutoSubmit bool   `json:"autoSubmit"`
				ToastType  string `json:"toastType"`
			}
			if len(resp.Data) > 0 {
				_ = json.Unmarshal(resp.Data, &cmdMeta)
			}
			if p := strings.TrimSpace(resp.Prompt); p != "" {
				if cmdMeta.AutoSubmit && b.isBuiltinPlugin(execPluginID) {
					if _, sendErr := b.app.sendToSessionOnUI(sid, p, commands.DeliveryDefault); sendErr != nil {
						b.app.PushToast(ui.Toast{Title: fmt.Sprintf("%s: %v", fullName, sendErr), Type: "error"})
						return
					}
				} else {
					b.app.sessions.ApplyComposerDraft(sid, p, false, nil)
				}
			}
			b.app.applyExternalCommandData(execPluginID, resp.Data)
			b.app.applyExternalCommandOpenPage(execPluginID, resp.Data)
			if out := strings.TrimSpace(resp.Output); out != "" {
				b.app.PushToast(ui.Toast{Title: out, Type: normalizeCommandToastType(cmdMeta.ToastType)})
			}
		})
	})
	return true
}

// applyExternalCommandOpenPage 处理插件命令响应中显式声明的 pageId（action=open_page），
// 仅放行命令实际执行插件自身已注册的活动栏独立页，杜绝跨插件跳转越权。
func (a *app) applyExternalCommandOpenPage(pluginID string, raw json.RawMessage) {
	pid := strings.TrimSpace(pluginID)
	if a == nil || pid == "" || len(raw) == 0 {
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return
	}
	action, _ := payload["action"].(string)
	if !strings.EqualFold(strings.TrimSpace(action), "open_page") {
		return
	}
	pageID, _ := payload["pageId"].(string)
	if pageID = strings.TrimSpace(pageID); pageID == "" {
		return
	}
	if a.openHostRailPageIfRegistered(pid, pageID) {
		a.CloseSettings()
		mainWin := a.MainWindow()
		mainWin.CmdK.Open, mainWin.NotifyOpen = false, false
		mainWin.CloseTransientPopovers()
		a.Signals.Notify(kit.DomainSettings, kit.DomainOverlays, kit.DomainPlugins)
	}
}

func (b *externalCommandMentionBridge) MentionItems(req stateplugins.MentionQuery, _ locales.Messages) []stateplugins.MentionItem {
	if b == nil || b.pluginRT == nil || b.pluginRT.MentionHub() == nil {
		return nil
	}
	key, snap := req.Query+"\x00"+req.SessionID+"\x00"+req.CWD, b.mentionCache.Load()
	if snap != nil && snap.key == key && time.Since(snap.at) < 2*time.Second {
		return snap.items
	}
	if issued := b.mentionIssued.Load(); b.rt != nil && (issued == nil || issued.key != key || time.Since(issued.at) >= 2*time.Second) {
		b.mentionIssued.Store(&extMentionReq{key: key, at: time.Now()})
		seq := b.mentionSeq.Add(1)
		hub := b.pluginRT.MentionHub()
		rt := b.rt
		q, sid, cwd := req.Query, req.SessionID, req.CWD
		rt.Spawn(func() {
			timer, parent := time.NewTimer(60*time.Millisecond), cmp.Or(rt.LifeCtx, context.Background())
			defer timer.Stop()
			select {
			case <-parent.Done():
				return
			case <-timer.C:
			}
			if b.mentionSeq.Load() != seq {
				return
			}
			ctx, cancel := context.WithTimeout(parent, 500*time.Millisecond)
			raw := hub.Query(ctx, q, sid, cwd, 25)
			cancel()
			if b.mentionSeq.Load() != seq {
				return
			}
			items := make([]stateplugins.MentionItem, 0, len(raw))
			for _, r := range raw {
				items = append(items, stateplugins.MentionItem{
					ID:         "ext:" + r.PluginID + ":" + cmp.Or(r.ID, r.Label),
					InsertText: cmp.Or(r.InsertText, "@"+r.Label),
					Title:      r.Label,
					Subtitle:   cmp.Or(r.Description, r.PluginID),
					Category:   cmp.Or(r.Kind, r.PluginID),
					Icon:       icons.Puzzle,
					Priority:   100,
				})
			}
			b.mentionCache.Store(&extMentionSnapshot{key: key, at: time.Now(), items: items})
			b.mentionVer.Add(1)
			rt.Dispatch(func() { b.app.Signals.Notify(kit.DomainComposer) })
		})
	}
	if snap != nil && snap.key == key {
		return snap.items
	}
	return nil
}

func (a *app) inspectLocalPluginDir(dir string) (turnhost.LocalInspectInfo, error) {
	res, err := pluginruntime.InspectLocalDir(dir)
	if err != nil {
		return turnhost.LocalInspectInfo{}, err
	}
	return turnhost.LocalInspectInfo{
		Dir: res.Dir, ID: res.ID, DisplayName: res.DisplayName, Version: res.Version,
		Description: res.Description, Runtime: res.Runtime, Execution: res.Execution, ProtocolVersion: res.ProtocolVersion,
		Observe: res.Observe, Manage: res.Manage,
		Capabilities: append([]string(nil), res.Capabilities...), Domains: append([]string(nil), res.Domains...),
		Engines: append([]string(nil), res.Engines...), ProcessBinaries: append([]string(nil), res.ProcessBinaries...),
		ManifestSHA256: res.ManifestSHA256, ArtifactPath: res.ArtifactPath,
		ArtifactSHA256: res.ArtifactSHA256, UIAssetsDigest: res.UIAssetsDigest, HasSettings: res.HasSettings,
	}, nil
}

func (a *app) pluginDetailMeta(pluginID string) (turnhost.PluginDetailInfo, bool) {
	rt := a.pluginRT.Load()
	if rt == nil || pluginID == "" {
		return turnhost.PluginDetailInfo{}, false
	}
	for _, e := range rt.CatalogSnapshot() {
		if e.ID == pluginID {
			hasInline := a.hasPluginSettings(e.ID)
			return turnhost.PluginDetailInfo{
				ID: e.ID, Name: e.Name, Description: e.Description, Version: e.Version,
				Runtime: e.Runtime, Observe: e.Observe, Manage: e.Manage,
				Permissions: append([]string(nil), e.Capabilities...), Dir: e.Dir,
				HasSettings: e.HasSettings || hasInline, HasInlineSettings: hasInline,
			}, true
		}
	}
	return turnhost.PluginDetailInfo{}, false
}

func (a *app) installedPluginMetaMap() map[string]turnhost.InstalledPluginMeta {
	rt := a.pluginRT.Load()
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
			ID: e.ID, Dir: e.Dir, Origin: e.Origin, Runtime: e.Runtime,
			Status: e.Status, DesiredEnabled: e.DesiredEnabled, Phase: e.Phase,
			Reason: e.Reason, Observe: e.Observe, Manage: e.Manage,
			Capabilities: append([]string(nil), e.Capabilities...), HasSettings: e.HasSettings,
			LocalTrustPending: e.LocalTrustPending, ServiceConflicts: conflicts,
		}
	}
	return out
}

type sendViewSnap struct {
	msgs, queue int
	queueGen    uint64
	active      bool
}

func snapshotSendView(v *state.SessionView) sendViewSnap {
	if v == nil {
		return sendViewSnap{}
	}
	return sendViewSnap{msgs: len(v.Messages), queue: len(v.Queue), queueGen: v.QueueOpGen, active: v.Cancel != nil}
}
func (s sendViewSnap) accepted(v *state.SessionView) bool {
	return v != nil && (len(v.Messages) > s.msgs || len(v.Queue) > s.queue || v.QueueOpGen != s.queueGen || (!s.active && v.Cancel != nil))
}
