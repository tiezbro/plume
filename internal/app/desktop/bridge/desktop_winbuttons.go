// desktop_winbuttons.go 在 Windows 隐去原生标题栏按钮后自绘三枚原生风控制钮，支持模态遮罩打开时同步压暗。
package bridge

import (
	"runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) hasModalBackdropOpen() bool {
	mainWin := a.app.MainWindow()
	mainWorkflowConfirm := (a.app.AgentRuntime.Workflow.RevertModal != nil && mainWin.OwnsSharedConfirm(a.app.AgentRuntime.Workflow.RevertModal.WindowID)) ||
		(a.app.AgentRuntime.Workflow.UndoConfirm != nil && mainWin.OwnsSharedConfirm(a.app.AgentRuntime.Workflow.UndoConfirm.WindowID))
	return mainWin.OnboardingOpen || a.app.Settings.SettingsOpen || mainWin.Lightbox.Active != nil || mainWin.CmdK.Open ||
		mainWin.HasSessionDialog() || a.app.HasProjectDialog() || callBool(a.host.HasPluginModalOpen) || callBool(a.host.HasMainGitDialog) ||
		mainWin.EnvCard.GitWork.ConfirmDefault != nil ||
		(a.app.Settings.SettingsOpen && a.app.Settings.SettingsSection == state.SecModels && a.app.HasSettingsModelsOverlay()) ||
		callBool(a.host.HasSettingsCommandsOverlay) ||
		mainWin.Confirms.FullAccess || mainWin.Confirms.Revert != nil || a.app.RetryConfirmationInWindow(mainWin.Confirms.Retry, "") ||
		mainWorkflowConfirm ||
		a.app.Settings.ArchivedClearConfirm || mainWin.Confirms.StoragePurge != nil || len(mainWin.Confirms.ArchivedBatchDeleteIDs) > 0 ||
		mainWin.Confirms.TerminalClose != nil || mainWin.Confirms.TerminalRename != nil ||
		mainWin.Confirms.FileDelete != nil || mainWin.Confirms.FileConflict != nil ||
		mainWin.FileCandidates != nil || mainWin.Confirms.ModelSwitch != nil ||
		callBool(a.host.HasExtensionsModalOpen) ||
		callBool(a.host.HasDiagnosticsModalOpen) ||
		a.app.HostRuntime.Upd.DialogOpen || a.app.HostRuntime.Upd.RelaunchConfirmOpen
}

// hasBlockingNavModal 判定是否存在不可被菜单/托盘导航动作直接顶掉的阻塞模态弹窗；
// 若设置页正开着子弹窗/确认框，同样视为阻塞，杜绝 !a.settingsOpen 短路穿透造成双模态叠层。
func (a *view) hasBlockingNavModal(allowSettings, allowCmdK bool) bool {
	mainWin := a.app.MainWindow()
	if mainWin.OnboardingOpen {
		return true
	}
	if a.app.Settings.SettingsOpen && callBool(a.host.HasSettingsChildOverlay) {
		return true
	}
	mainWorkflowConfirm := (a.app.AgentRuntime.Workflow.RevertModal != nil && mainWin.OwnsSharedConfirm(a.app.AgentRuntime.Workflow.RevertModal.WindowID)) ||
		(a.app.AgentRuntime.Workflow.UndoConfirm != nil && mainWin.OwnsSharedConfirm(a.app.AgentRuntime.Workflow.UndoConfirm.WindowID))
	if mainWin.Lightbox.Active != nil || mainWin.HasSessionDialog() || a.app.HasProjectDialog() ||
		callBool(a.host.HasPluginModalOpen) || callBool(a.host.HasMainGitDialog) ||
		mainWin.EnvCard.GitWork.ConfirmDefault != nil ||
		mainWin.Confirms.FullAccess || mainWin.Confirms.Revert != nil || a.app.RetryConfirmationInWindow(mainWin.Confirms.Retry, "") ||
		mainWorkflowConfirm ||
		a.app.Settings.ArchivedClearConfirm || mainWin.Confirms.StoragePurge != nil || len(mainWin.Confirms.ArchivedBatchDeleteIDs) > 0 ||
		mainWin.Confirms.TerminalClose != nil || mainWin.Confirms.TerminalRename != nil ||
		mainWin.Confirms.FileDelete != nil || mainWin.Confirms.FileConflict != nil ||
		mainWin.FileCandidates != nil || mainWin.Confirms.ModelSwitch != nil ||
		callBool(a.host.HasExtensionsModalOpen) ||
		callBool(a.host.HasDiagnosticsModalOpen) ||
		a.app.HostRuntime.Upd.DialogOpen || a.app.HostRuntime.Upd.RelaunchConfirmOpen {
		return true
	}
	if a.app.Settings.SettingsOpen && !allowSettings {
		return true
	}
	if mainWin.CmdK.Open && !allowCmdK {
		return true
	}
	return false
}

func (a *view) toggleSidebarClean() {
	a.app.MainWindow().CloseTransientPopovers()
	a.app.SidebarOpen = !a.app.SidebarOpen
	if !a.app.SidebarOpen {
		a.app.SessionList.ProjDrag = state.SidebarProjectDragState{}
		a.app.SessionList.SessDrag = state.SidebarSessionDragState{}
	}
	a.app.Signals.Notify(kit.DomainLayout, kit.DomainSidebar)
}

// buildWindowsCaptionButtons 仅在 Windows 顶带右侧绘制最小化、最大化/还原、关闭三枚按钮；
// 当全局弹窗/灯箱/设置遮罩打开时按浅色 40% / 深色 50% 压暗，避免系统亮钮浮在暗幕上方突兀刺眼。
func (a *view) buildWindowsCaptionButtons(h float32) {
	a.buildWindowsCaptionButtonsForLive(h, "win", func() bool {
		a.app.Signals.Watch(kit.DomainOverlays)
		a.app.Signals.Watch(kit.DomainSettings)
		a.app.Signals.Watch(kit.DomainSidebar)
		a.app.Signals.Watch(kit.DomainPanel)
		return a.hasModalBackdropOpen()
	}, a.app.Host.MinimizeMainWindow, a.app.Host.ToggleMaximizeMainWindow, a.app.Host.CloseMainWindow)
}

func (a *view) buildWindowsCaptionButtonsFor(
	h float32, keyPrefix string, dimmed bool,
	onMin, onMax, onClose func(),
) {
	a.buildWindowsCaptionButtonsForLive(h, keyPrefix, func() bool { return dimmed }, onMin, onMax, onClose)
}

func (a *view) buildWindowsCaptionButtonsForLive(
	h float32, keyPrefix string, dimmedFn func() bool,
	onMin, onMax, onClose func(),
) {
	if runtime.GOOS != "windows" {
		return
	}
	a.buildWindowsCaptionButtonsContentLive(h, keyPrefix, dimmedFn, onMin, onMax, onClose)
}

func (a *view) buildWindowsCaptionButtonsContent(
	h float32, keyPrefix string, dimmed bool,
	onMin, onMax, onClose func(),
) {
	a.buildWindowsCaptionButtonsContentLive(h, keyPrefix, func() bool { return dimmed }, onMin, onMax, onClose)
}

func (a *view) buildWindowsCaptionButtonsContentLive(
	h float32, keyPrefix string, dimmedFn func() bool,
	onMin, onMax, onClose func(),
) {
	r := theme.Reader()
	heightAttr := s.Height(s.Fill)
	if h > 0 {
		heightAttr = s.Height(h)
	}
	ui.Row().Key(keyPrefix+"-caption-buttons").
		Style(
			heightAttr, s.NoShrink(true), s.Align(s.Stretch),
			s.Opacity(func() float32 {
				if dimmedFn != nil && dimmedFn() {
					return kit.LerpFloat32(0.6, 0.5, r.Get().DarkMix)
				}
				return 1
			}),
		).
		Children(func() {
			a.winCaptionBtn(keyPrefix+"-btn-min", locales.WindowMinimizeLabel, icons.Minus, false, false, r, func() {
				if onMin != nil {
					onMin()
				}
			})
			a.winCaptionBtn(keyPrefix+"-btn-max", locales.WindowMaximizeLabel, icons.Maximize2, false, true, r, func() {
				if onMax != nil {
					onMax()
				}
			})
			a.winCaptionBtn(keyPrefix+"-btn-close", locales.WindowCloseLabel, icons.Close, true, false, r, func() {
				if onClose != nil {
					onClose()
				}
			})
		})
}

func (a *view) winCaptionBtn(key string, labelFn func() string, icon *ui.SVG, danger, maximize bool, r ui.Reader[theme.Palette], onClick func()) {
	btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     key,
		Label:   labelFn,
		Tooltip: labelFn,
		Tone:    primitive.ToneBare,
		Width:   44,
		Justify: s.Center,
		ExtraStyle: []s.Attr{
			s.Height(s.Fill),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				hoverBg, hoverFg := cur.CardHover, cur.Ink
				if danger {
					hoverBg = cur.Danger
					hoverFg = s.RGB(255, 255, 255)
				}
				return s.Of(
					s.TextColor(cur.InkMuted),
					s.Hover(s.Background(hoverBg), s.TextColor(hoverFg)),
					theme.HoverAttr(cur.Animating),
				)
			}),
		},
		OnClick: onClick,
		Children: func(_ primitive.InteractiveState) {
			action.AnimatedIconGroup(key+"-ico", icon, 12.5, s.Color{})
		},
	})
	if maximize {
		btn.MaximizeButton()
	}
}

// bindPopoutWindowCaptionActions 为独立弹出窗口按可选接口绑定 Windows 自绘三钮回调，零破坏测试替身。
func BindPopoutWindowCaptionActions(win state.PopoutWindow) (onMin, onMax, onClose func()) {
	if win == nil {
		return nil, nil, nil
	}
	onMin = func() {
		if w, ok := win.(interface{ Minimize() }); ok {
			w.Minimize()
		}
	}
	onMax = func() {
		if w, ok := win.(interface {
			IsMaximized() bool
			Restore()
			Maximize()
		}); ok {
			if w.IsMaximized() {
				w.Restore()
			} else {
				w.Maximize()
			}
		}
	}
	onClose = func() { win.Close() }
	return onMin, onMax, onClose
}
