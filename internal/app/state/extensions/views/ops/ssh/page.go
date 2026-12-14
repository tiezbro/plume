// page.go 暴露 SSH 独立页主舞台唯一导出入口 BuildPage(v pluginsurface.View, deps Deps)（V19），
// 严格仅绘制主舞台（多连接终端、监控条、审批卡、SFTP 抽屉与页内模态弹窗），严禁自绘重复主机侧栏。
package ssh

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

// BuildPage 渲染「SSH 主机」独立主舞台（V19），通过 pluginsurface.View 绑定宿主 RPC、订阅与受控回调。
// 左侧单列主机树由同包 BuildSidebar 接管并与本页经无锁工作区状态同步选中主机与活跃连接。
// 须在 MyGo UI 主线程调用，所有局部状态归属本次挂载实例并在卸载时释放。
func BuildPage(v pluginsurface.View, deps Deps) {
	c := ui.Current()
	r := theme.Reader()
	ws, releaseWS := acquireWorkspace(v)
	ws.pageMounted = true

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
		// 主舞台单列：多连接终端 + 5s 资源监控条 + 待批命令卡 + 可展开 SFTP 抽屉（零重复主机侧栏）
		ui.Column().Key("ssh-center-col").Style(
			s.Grow(1), s.MinWidth(260), s.Height(s.Fill),
			s.Background(shellBg), s.Overflow(s.Clip),
		).Children(func() {
			buildCenterTerminalPane(ctrl)
			buildRunApprovalCards(ctrl)
			ui.Show(ctrl.sftpOpenSig, func() {
				buildSFTPDrawer(ctrl, heightFn)
			})
		})
	})

	// 顶层 Overlay 模态弹窗按各自独立信号细粒度门控（零整页重建）
	ui.Show(func() bool { return ctrl.ws.PendingTofu() != nil }, func() {
		buildTofuModal(ctrl)
	})
	buildImportModalOverlay(ctrl)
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
