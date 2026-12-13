// page.go 编排「SSH 主机」主舞台（中栏多连接终端/监控/SFTP + 右栏 childchat 运维助手）、
// 顶层模态弹窗与 MyGo 1.0 细粒度响应式信号管理。
package ssh

import (
	"fmt"
	"sync/atomic"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chattranscript "plume/internal/app/chat/transcript"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/ssh"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type sshUISignals struct {
	mounted     atomic.Bool
	hostsRev    *ui.Signal[uint64]
	hostSearch  *ui.Signal[string]
	tabsRev     *ui.Signal[uint64]
	metricsRev  *ui.Signal[uint64]
	rightOpen   *ui.Signal[bool]
	sftpOpen    *ui.Signal[bool]
	sftpRev     *ui.Signal[uint64]
	approvalRev *ui.Signal[uint64]
	modalRev    *ui.Signal[uint64]
}

func (u *sshUISignals) reset() {
	u.mounted.Store(false)
	u.hostsRev = nil
	u.hostSearch = nil
	u.tabsRev = nil
	u.metricsRev = nil
	u.rightOpen = nil
	u.sftpOpen = nil
	u.sftpRev = nil
	u.approvalRev = nil
	u.modalRev = nil
}

func ensureRev(sig **ui.Signal[uint64]) {
	if *sig == nil {
		*sig = ui.NewSignal[uint64](0)
	}
}

func (p *Plugin) ensureUISignals() {
	if p == nil {
		return
	}
	ensureRev(&p.ui.hostsRev)
	ensureRev(&p.ui.tabsRev)
	ensureRev(&p.ui.metricsRev)
	ensureRev(&p.ui.sftpRev)
	ensureRev(&p.ui.approvalRev)
	ensureRev(&p.ui.modalRev)
	if p.ui.hostSearch == nil {
		p.ui.hostSearch = ui.NewSignal(p.hostSearch)
	}
	if p.ui.rightOpen == nil {
		p.ui.rightOpen = ui.NewSignal(p.rightOpen)
	}
	if p.ui.sftpOpen == nil {
		p.ui.sftpOpen = ui.NewSignal(p.sftpOpen)
	}
}

func bumpRev(sig *ui.Signal[uint64]) {
	if sig != nil {
		sig.Set(sig.Peek() + 1)
	}
}

func (p *Plugin) watchRev(sig **ui.Signal[uint64]) uint64 {
	p.ensureUISignals()
	p.ui.mounted.Store(true)
	return (*sig).Get()
}

func (p *Plugin) notifyRev(sig *ui.Signal[uint64]) {
	if p != nil && p.ui.mounted.Load() {
		bumpRev(sig)
	}
}

func (p *Plugin) watchHosts() uint64     { return p.watchRev(&p.ui.hostsRev) }
func (p *Plugin) watchTabs() uint64      { return p.watchRev(&p.ui.tabsRev) }
func (p *Plugin) watchMetrics() uint64   { return p.watchRev(&p.ui.metricsRev) }
func (p *Plugin) watchSFTP() uint64      { return p.watchRev(&p.ui.sftpRev) }
func (p *Plugin) watchApprovals() uint64 { return p.watchRev(&p.ui.approvalRev) }
func (p *Plugin) watchModals() uint64    { return p.watchRev(&p.ui.modalRev) }

func (p *Plugin) notifyHosts()     { p.notifyRev(p.ui.hostsRev) }
func (p *Plugin) notifyTabs()      { p.notifyRev(p.ui.tabsRev) }
func (p *Plugin) notifyMetrics()   { p.notifyRev(p.ui.metricsRev) }
func (p *Plugin) notifySFTP()      { p.notifyRev(p.ui.sftpRev) }
func (p *Plugin) notifyApprovals() { p.notifyRev(p.ui.approvalRev) }
func (p *Plugin) notifyModals()    { p.notifyRev(p.ui.modalRev) }

func (p *Plugin) setRightOpen(open bool) {
	if p == nil {
		return
	}
	p.rightOpen = open
	if p.ui.mounted.Load() && p.ui.rightOpen != nil && p.ui.rightOpen.Peek() != open {
		p.ui.rightOpen.Set(open)
	}
}

func (p *Plugin) setSFTPOpen(open bool) {
	if p == nil {
		return
	}
	p.sftpOpen = open
	if p.ui.mounted.Load() && p.ui.sftpOpen != nil && p.ui.sftpOpen.Peek() != open {
		p.ui.sftpOpen.Set(open)
	}
}

func (p *Plugin) setHostSearch(q string) {
	if p == nil {
		return
	}
	p.hostSearch = q
	if p.ui.mounted.Load() && p.ui.hostSearch != nil && p.ui.hostSearch.Peek() != q {
		p.ui.hostSearch.Set(q)
	}
}

func (p *Plugin) reduceMotion() bool {
	if r, ok := theme.BoundReader(); ok && r.Peek().Reduced {
		return true
	}
	if p != nil && p.app != nil {
		return p.app.ReduceMotion()
	}
	if c := ui.Current(); c != nil {
		return ui.Untrack(c.Preferences).ReduceMotion
	}
	return false
}

type importModalKey struct {
	gen    uint64
	loaded bool
}

type batchModalKey struct {
	open     bool
	hasSnap  bool
	running  bool
	resCount int
}

type sshSettingsKey struct {
	hosts   int
	conns   int
	enabled bool
	loc     string
}

// BuildRailPage 渲染「SSH 主机」独立主舞台（中栏终端/监控/SFTP + 右栏 AI 运维助手）；
// 主机库由 BuildRailPageSidebar 渲染在宿主左侧主侧边栏中。
func (p *Plugin) BuildRailPage(m locales.Messages, pageID string, width, height float32) {
	if !p.enabled.Load() || pageID != domain.RailPageID {
		return
	}
	// UI 主线程同步页态与原子窗口焦点快照，供后台 5s 监控探针无锁读取（不写 Signal，零 OwnedWrites）。
	p.syncMetricsActive()
	p.ensureUISignals()
	p.ui.mounted.Store(true)

	r := theme.Reader()
	shellBg := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })
	rightW := float32(340)
	if width > 0 && width < 1080 {
		rightW = 290
	}

	ui.Row().Key("ssh-rail-page").Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Background(shellBg),
		s.Align(s.Stretch), s.Overflow(s.Clip),
	).Children(func() {
		// 1. 中栏：多连接终端 + 5s 资源监控条 + 可展开 SFTP 抽屉
		ui.Column().Key("ssh-center-col").Style(
			s.Grow(1), s.MinWidth(260), s.Height(s.Fill),
			s.Background(shellBg), s.Overflow(s.Clip),
		).Children(func() {
			p.buildCenterTerminalPane(m)
			ui.Show(p.ui.sftpOpen, func() {
				p.buildSFTPDrawer(m, height)
			})
		})

		// 2. 右栏：独立 AI 运维助手（复用 childchat，输入框上方挂 ssh_run 强制审批卡）
		ui.Show(p.ui.rightOpen, func() {
			p.buildRightAssistantColumn(m, rightW)
		})
	})

	// 统一在顶层 Overlay 按各自独立条件挂载模态弹窗（零粗粒度整包重建）。
	ui.Show(p.modalsBool(func() bool { return p.hostModal != nil }), func() {
		p.buildHostFormModal(m)
	})
	ui.Show(p.modalsBool(func() bool { return p.tofuModal != nil }), func() {
		p.buildTofuModal(m)
	})
	ui.DynamicOn(func() importModalKey {
		_ = p.watchModals()
		if p.importModal == nil {
			return importModalKey{}
		}
		return importModalKey{gen: p.importModal.Gen, loaded: p.importModal.Loaded}
	}, func(k importModalKey) {
		if k.gen != 0 {
			p.buildImportModal(m)
		}
	})
	ui.DynamicOn(func() batchModalKey {
		_ = p.watchModals()
		if p.batchModal == nil {
			return batchModalKey{}
		}
		return batchModalKey{
			open:     true,
			hasSnap:  p.batchModal.Snapshot != nil,
			running:  p.batchModal.Running,
			resCount: len(p.batchModal.Results),
		}
	}, func(k batchModalKey) {
		if k.open {
			p.buildBatchModal(m)
		}
	})
	ui.Show(p.modalsBool(func() bool { return p.sftpState.pendingDelete != nil }), func() {
		p.buildSFTPDeleteModal(m)
	})
}

func (p *Plugin) modalsBool(read func() bool) func() bool {
	return func() bool {
		_ = p.watchModals()
		return read()
	}
}

func (p *Plugin) tabsBool(read func() bool) func() bool {
	return func() bool {
		_ = p.watchTabs()
		return read()
	}
}

func (p *Plugin) buildRightAssistantColumn(m locales.Messages, width float32) {
	c := ui.Current()
	r := theme.Reader()
	sid := p.EnsureAssistantSession()
	ui.Column().Key("ssh-right-col").Style(
		s.Width(width), s.NoShrink(true), s.Height(s.Fill),
		s.BorderWidth(0, 0, 0, 1), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Shell), s.BorderColor(cur.Line))
		}),
	).Children(func() {
		if p.app == nil || p.childPane == nil {
			return
		}
		p.childPane.Build(p.app, chattranscript.ChildPaneOptions{
			PaneID:      sshChildPaneID,
			SessionID:   sid,
			Width:       width,
			Placeholder: peekMessages(c, m).SshAssistantPlaceholder(),
			HeaderSlot: func() {
				hr := theme.Reader()
				ui.Row().Key("ssh-assistant-hdr").Style(
					s.Width(s.Fill), s.Height(38), s.Padding(0, theme.Space12),
					s.Gap(theme.Space8), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
					s.BorderColor(theme.ColorOf(hr, func(cur theme.Palette) s.Color { return cur.LineSoft })),
				).Children(func() {
					ui.Icon(icons.Bot).Style(
						s.Width(15), s.Height(15), s.NoShrink(true),
						s.TextColor(theme.ColorOf(hr, func(cur theme.Palette) s.Color { return cur.Accent })),
					)
					ui.Text(func() string { return liveMessages(c, m).SshAssistantTitle() }).Style(
						s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightSemibold),
						s.TextColor(theme.ColorOf(hr, func(cur theme.Palette) s.Color { return cur.Ink })),
						s.Grow(1), s.MinWidth(0), s.SingleLine(true),
					)
					action.IconButton(action.IconSpec{
						Key:      "ssh-assistant-close",
						Icon:     icons.Close,
						Label:    func() string { return liveMessages(c, m).SshTermAssistant() },
						Size:     24,
						IconSize: 13,
						OnClick:  func() { p.setRightOpen(false) },
					})
				})
			},
			EmptySlot: func() {
				ui.Box().Key("ssh-assistant-empty-wrap").Style(
					s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
					s.Align(s.Center), s.Justify(s.Center), s.Padding(theme.Space16),
				).Children(func() {
					ui.DynamicOn(c.Locale, func(loc string) {
						lm := locales.In(loc)
						feedback.EmptyState(feedback.EmptySpec{
							Key:      "ssh-assistant-empty",
							Icon:     icons.Bot,
							Title:    func() string { return lm.SshAssistantTitle() },
							Subtitle: func() string { return lm.SshAssistantEmpty() },
						})
					})
				})
			},
			AboveComposerSlot: func() {
				p.buildRunApprovalCards(m)
			},
		})
	})
}

// BuildSettingsBody 在「设置 › 插件 › SSH 运维台」展示加密主机库数量、活跃连接数与快捷入口。
func (p *Plugin) BuildSettingsBody(m locales.Messages) {
	p.ensureUISignals()
	p.ui.mounted.Store(true)
	c := ui.Current()
	ui.Column().Key("ssh-settings-summary").Style(s.Width(s.Fill), s.Gap(theme.Space10)).Children(func() {
		ui.DynamicOn(func() sshSettingsKey {
			_ = p.watchHosts()
			_ = p.watchTabs()
			loc := ""
			if c != nil {
				loc = c.Locale()
			}
			hostCount := 0
			if st := p.Store(); st != nil {
				hostCount = len(st.ListPublic("", ""))
			}
			return sshSettingsKey{hosts: hostCount, conns: p.ActiveTabCount(), enabled: p.enabled.Load(), loc: loc}
		}, func(k sshSettingsKey) {
			lm := locales.In(k.loc)
			if k.loc == "" {
				lm = m
			}
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
				display.Badge(display.BadgeSpec{
					Key:  "ssh-set-hosts",
					Text: func() string { return fmt.Sprintf("%s %d", lm.SshHostsTitle(), k.hosts) },
					Tone: display.BadgeNeutral,
				})
				tone := display.BadgeNeutral
				if k.conns > 0 {
					tone = display.BadgeSuccess
				}
				display.Badge(display.BadgeSpec{
					Key:  "ssh-set-conns",
					Text: func() string { return fmt.Sprintf("SSH %d", k.conns) },
					Tone: tone,
					Dot:  k.conns > 0,
				})
			})
		})
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			action.Button(action.ButtonSpec{
				Key:   "ssh-set-open-btn",
				Label: func() string { return liveMessages(c, m).SshRailTooltip() },
				Icon:  icons.Server,
				Tone:  action.ToneOutline,
				Size:  action.SizeSM,
				Disabled: func() bool {
					_ = p.watchHosts()
					return !p.enabled.Load()
				},
				OnClick: func() {
					if p.app != nil {
						p.app.OpenPluginRailPage(domain.RailPageID)
						p.app.Signals.Notify(kit.DomainOverlays, kit.DomainPlugins, kit.DomainSidebar, kit.DomainSettings)
					}
				},
			})
		})
	})
}
