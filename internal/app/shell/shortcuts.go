// shortcuts.go 集中处理主窗口全局快捷键与导航键位仲裁，避免与弹窗、设置页及面板内快捷键冲突。
package shell

import (
	"cmp"
	"context"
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
	for _, e := range b.listCommands() {
		item := e
		out = append(out, stateplugins.PluginCmdKEntry{
			ID:       "ext-cmd:" + item.PluginID + ":" + item.FullName(),
			Group:    item.PluginID,
			Title:    cmp.Or(item.Title, item.FullName()),
			Subtitle: cmp.Or(item.Description, item.Usage, item.PluginID),
			Keywords: []string{item.Name, item.FullName(), item.PluginID},
			Icon:     icons.Terminal,
			Run:      func() { b.executeExternalCommand(sessionID, item.FullName(), "") },
		})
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
	cwd, cmds := b.app.SessionCWD(sid), b.listCommands()
	var cmdPluginID, cmdName string
	bare := !strings.ContainsAny(fullName, "/$")
	for _, e := range cmds {
		if strings.EqualFold(e.FullName(), fullName) {
			cmdPluginID, cmdName = e.PluginID, e.Name
			break
		}
		if bare && cmdPluginID == "" && strings.EqualFold(e.Name, fullName) {
			cmdPluginID, cmdName = e.PluginID, e.Name
		}
	}
	rt.Spawn(func() {
		cmdCtx, cancel := context.WithTimeout(cmp.Or(rt.LifeCtx, context.Background()), 15*time.Second)
		revokeGesture := b.app.pluginUIMgr.BeginCommandGesture(cmdPluginID, cmdName)
		resp, _, err := hub.Execute(cmdCtx, fullName, args, sid, cwd)
		revokeGesture()
		cancel()
		rt.Dispatch(func() {
			if err != nil {
				b.app.PushToast(ui.Toast{Title: fmt.Sprintf("%s: %v", fullName, err), Type: "error"})
				return
			}
			if p := strings.TrimSpace(resp.Prompt); p != "" {
				b.app.sessions.ApplyComposerDraft(sid, p, false, nil)
			}
			b.app.applyExternalCommandData(b.listCommands(), fullName, resp.Data)
			if out := strings.TrimSpace(resp.Output); out != "" {
				b.app.PushToast(ui.Toast{Title: out, Type: "info"})
			}
		})
	})
	return true
}
