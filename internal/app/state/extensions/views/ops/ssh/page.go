// page.go 暴露 SSH 独立页主舞台唯一导出入口 BuildPage(v pluginsurface.View, deps Deps)（V19），
// 严格仅绘制主舞台（多连接终端、监控条、审批卡、SFTP 抽屉与页内模态弹窗），严禁自绘重复主机侧栏。
package ssh

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	assistantWideWidth   float32 = 340
	assistantNarrowWidth float32 = 290
	assistantCompactAt   float32 = 1080
)

// BuildPage 渲染「SSH 主机」独立主舞台（V19），通过 pluginsurface.View 绑定宿主 RPC、订阅与受控回调。
// 左侧单列主机树由同包 BuildSidebar 接管并与本页经无锁工作区状态同步选中主机与活跃连接。
// 须在 MyGo UI 主线程调用，所有局部状态归属本次挂载实例并在卸载时释放。
func BuildPage(v pluginsurface.View, deps Deps) {
	c := ui.Current()
	r := theme.Reader()
	ws, releaseWS := acquireWorkspace(v)
	ws.pageMounted = true
	ws.notifyToast = deps.NotifyToast

	ctrl := newPageCtrl(v, deps, c, ws)

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(ctrl.handleEvent)
	}
	ui.OnCleanup(func() {
		if unsub != nil {
			unsub()
		}
		ctrl.dispose()
		ws.notifyToast = nil
		releaseWS()
	})

	// 监听侧栏通过共享工作区发出的刷新、导入弹窗与主机连接请求（跳过首帧同步回调，防构建期写信号）。
	watchCrossViewRequests(ctrl)

	// 监听窗口/页面可见性与活跃连接变更，向后端同步远端 5s 指标探针启停状态。
	watchPageVisibility(ctrl, v, c)

	// 因为构建体内直接触发同步回调写 Signal 会触发 OwnedWrites，所以首屏状态拉取经 c.Post 延迟到首帧后执行。
	if c != nil {
		c.Post(func() {
			if !ctrl.disposed {
				ctrl.loadState()
				ctrl.flushPendingWorkspaceRequests()
			}
		})
	}

	shellBg := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })
	widthFn := func() float32 {
		if v.Width != nil {
			return v.Width.Get()
		}
		if c != nil {
			return c.Size().Get().Width
		}
		return 0
	}
	heightFn := func() float32 {
		if v.Height != nil {
			return v.Height.Get()
		}
		if c != nil {
			return c.Size().Get().Height
		}
		return 0
	}

	ui.Row().Key("ssh-rail-page").Style(
		s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0),
		s.Background(shellBg), s.Align(s.Stretch), s.Overflow(s.Clip),
	).Children(func() {
		// 中栏主舞台：多连接终端 + 5s 资源监控条 + 可展开 SFTP 抽屉（零重复主机侧栏；审批卡归属右侧助手输入框上方）
		ui.Column().Key("ssh-center-col").Style(
			s.Grow(1), s.MinWidth(260), s.Height(s.Fill),
			s.Background(shellBg), s.Overflow(s.Clip),
		).Children(func() {
			buildCenterTerminalPane(ctrl)
			ui.Show(ctrl.sftpOpenSig, func() {
				buildSFTPDrawer(ctrl, heightFn)
			})
		})

		// 右栏：可折叠独立 AI 运维助手（1:1 复刻 c9e681b7，宽 340 / 窄屏 290；输入框正上方挂强制审批卡）
		ui.Show(ctrl.assistantOpenSig, func() {
			buildRightAssistantPane(ctrl, widthFn)
		})
	})

	// 顶层 Overlay 模态弹窗按各自独立信号细粒度门控（零整页重建）
	ui.Show(func() bool { return ctrl.ws.PendingTofu() != nil }, func() {
		buildTofuModal(ctrl)
	})
	buildImportModalOverlay(ctrl)
	buildBatchModalOverlay(ctrl)
	ui.Show(func() bool {
		_ = ctrl.sftp.rev.Get()
		return ctrl.sftp.pendingDelete != nil
	}, func() {
		buildSFTPDeleteModal(ctrl)
	})
}

func watchCrossViewRequests(ctrl *pageCtrl) {
	firstRefresh := true
	ui.Watch(ctrl.ws.refreshReqRev.Get, func(_, _ uint64) {
		if firstRefresh {
			firstRefresh = false
			return
		}
		if !ctrl.disposed {
			ctrl.loadState()
		}
	})

	firstImport := true
	ui.Watch(ctrl.ws.importReqRev.Get, func(_, _ uint64) {
		if firstImport {
			firstImport = false
			return
		}
		if !ctrl.disposed && ctrl.ws.ConsumeImportModalRequest() {
			ctrl.openImportModal()
		}
	})

	firstBatch := true
	ui.Watch(ctrl.ws.batchReqRev.Get, func(_, _ uint64) {
		if firstBatch {
			firstBatch = false
			return
		}
		if !ctrl.disposed && ctrl.ws.ConsumeBatchModalRequest() {
			ctrl.openBatchModal()
		}
	})

	firstExport := true
	ui.Watch(ctrl.ws.exportTplReqRev.Get, func(_, _ uint64) {
		if firstExport {
			firstExport = false
			return
		}
		if !ctrl.disposed && ctrl.ws.ConsumeExportTemplateRequest() {
			ctrl.exportTemplate()
		}
	})

	firstConnect := true
	ui.Watch(ctrl.ws.connectReqRev.Get, func(_, _ uint64) {
		if firstConnect {
			firstConnect = false
			return
		}
		if ctrl.disposed {
			return
		}
		if hid, forceNew, ok := ctrl.ws.ConsumeConnectRequest(); ok {
			ctrl.selectOrConnectHost(hid, forceNew)
		}
	})
}

func (ctrl *pageCtrl) flushPendingWorkspaceRequests() {
	if ctrl.ws.ConsumeImportModalRequest() {
		ctrl.openImportModal()
	}
	if ctrl.ws.ConsumeBatchModalRequest() {
		ctrl.openBatchModal()
	}
	if ctrl.ws.ConsumeExportTemplateRequest() {
		ctrl.exportTemplate()
	}
	if hid, forceNew, ok := ctrl.ws.ConsumeConnectRequest(); ok {
		ctrl.selectOrConnectHost(hid, forceNew)
	}
}

func watchPageVisibility(ctrl *pageCtrl, v pluginsurface.View, c *ui.Context) {
	firstVis := true
	ui.Watch(func() termVisKey {
		shown := true
		if v.Shown != nil {
			shown = v.Shown.Get()
		}
		winVisible := true
		winFocused := true
		if c != nil {
			winVisible = !c.WindowHidden().Get()
			winFocused = c.WindowActive().Get()
		}
		vis := shown && winVisible
		cid := ctrl.ws.ActiveConnectionID()
		return termVisKey{
			visible: vis,
			focused: vis && winFocused,
			connID:  cid,
		}
	}, func(cur, _ termVisKey) {
		// 因为首帧同步触发可能在构建体期间回调，所以延迟至首帧后或仅响应实际变更。
		if firstVis {
			firstVis = false
			if c != nil {
				c.Post(func() {
					if !ctrl.disposed {
						ctrl.syncVisibility(cur.visible, cur.focused, cur.connID)
					}
				})
				return
			}
		}
		ctrl.syncVisibility(cur.visible, cur.focused, cur.connID)
	})
}

func sshAssistantColumnWidth(pageWidth float32) float32 {
	if pageWidth > 0 && pageWidth < assistantCompactAt {
		return assistantNarrowWidth
	}
	return assistantWideWidth
}

func buildRightAssistantPane(ctrl *pageCtrl, widthFn func() float32) {
	c := ui.Current()
	r := theme.Reader()
	shellBg := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })
	rightWidth := func() float32 { return sshAssistantColumnWidth(widthFn()) }

	headerSlot := func() {
		ui.Row().Key("ssh-assistant-hdr").Style(
			s.Width(s.Fill), s.Height(38), s.Padding(0, theme.Space12), s.Gap(theme.Space8),
			s.Align(s.Center), s.BorderWidth(0, 0, 1, 0), s.NoShrink(true),
			s.BorderColor(themeLineSoft(r)),
		).Children(func() {
			ui.Icon(icons.Bot).Style(
				s.Width(15), s.Height(15), s.NoShrink(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
			)
			ui.Text(locales.SshAssistantTitle).Style(
				s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightSemibold),
				s.Grow(1), s.MinWidth(0), s.SingleLine(true),
				s.TextColor(themeInk(r)),
			)
			action.IconButton(action.IconSpec{
				Key:      "ssh-assistant-close",
				Icon:     icons.Close,
				Label:    func() string { return liveMessages(c).SshTermAssistant() },
				Size:     24,
				IconSize: 13,
				OnClick:  func() { ctrl.assistantOpenSig.Set(false) },
			})
		})
	}
	emptySlot := func() {
		ui.Box().Key("ssh-assistant-empty-wrap").Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
			s.Align(s.Center), s.Justify(s.Center), s.Padding(theme.Space16),
		).Children(func() {
			feedback.EmptyState(feedback.EmptySpec{
				Key:      "ssh-assistant-empty",
				Icon:     icons.Bot,
				Title:    locales.SshAssistantTitle,
				Subtitle: locales.SshAssistantEmpty,
			})
		})
	}

	aboveComposerSlot := func() {
		buildRunApprovalCards(ctrl)
	}

	ui.Column().Key("ssh-right-col").Style(
		s.Width(rightWidth), s.Height(s.Fill), s.NoShrink(true),
		s.BorderWidth(0, 0, 0, 1), s.BorderColor(themeLineSoft(r)),
		s.Background(shellBg), s.Overflow(s.Clip),
	).Children(func() {
		if ctrl.deps.BuildAssistant != nil {
			ctrl.deps.BuildAssistant(headerSlot, emptySlot, aboveComposerSlot)
			return
		}
		headerSlot()
		emptySlot()
		aboveComposerSlot()
	})
}
