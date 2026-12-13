// terminal_pane.go 渲染中栏多连接标签条、5s 资源监控条（失焦暂停提示）、原生 terminal.View 与「问 AI」/SFTP 动作栏。
package ssh

import (
	"fmt"
	"slices"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type sshTermSlotKey struct {
	sessionID string
	hasTerm   bool
	initErr   string
}

type termAppearanceKey struct {
	darkMix  float32
	bg       s.Color
	fg       s.Color
	okCol    s.Color
	errCol   s.Color
	fontFam  string
	fontSize float32
}

func (p *Plugin) findTab(sessionID string) *sshTab {
	for _, t := range p.tabs {
		if t.SessionID == sessionID {
			return t
		}
	}
	return nil
}

func (p *Plugin) buildCenterTerminalPane(m locales.Messages) {
	controlCursor := theme.ControlCursor()

	c := ui.Current()
	r := theme.Reader()

	tabIDsMemo := ui.NewMemoFunc(func() []string {
		_ = p.watchTabs()
		out := make([]string, len(p.tabs))
		for i, t := range p.tabs {
			out[i] = t.SessionID
		}
		return out
	}, slices.Equal)

	// 1. 顶部标签条 + 操作按钮（SFTP / 问 AI / AI 助手开关）
	ui.Row().Key("ssh-term-topbar").Style(
		s.Width(s.Fill), s.Height(38), s.Padding(0, theme.Space10), s.Gap(theme.Space6),
		s.Align(s.Center), s.BorderWidth(0, 0, 1, 0), s.NoShrink(true),
		s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
	).Children(func() {
		// 多连接标签页（ui.For 按 SessionID 保活，切标签不重建标签条）
		ui.Row().Key("ssh-tab-strip").Style(
			s.Grow(1), s.MinWidth(0), s.Gap(theme.Space4), s.Align(s.Center), s.Overflow(s.Clip),
		).Children(func() {
			ui.For(tabIDsMemo, func(id string) string { return id }, func(sid string) {
				pill := ui.Row().Key("ssh-tab-"+sid).Style(
					s.Height(theme.HeightCompact), s.Padding(0, theme.Space8),
					s.Gap(theme.Space6), s.Align(s.Center), s.MinWidth(0), s.Cursor(controlCursor),
					s.Dynamic(func() s.Attr {
						_ = p.watchTabs()
						cur := r.Get()
						if p.activeTabID == sid {
							return s.Of(s.Radius(cur.RSM), s.Background(cur.Card), s.BorderWidth(1), s.BorderColor(cur.LineSoft))
						}
						return s.Of(s.Radius(cur.RSM), s.Background(s.Transparent), s.BorderWidth(0), s.Hover(s.Background(cur.CardHover)))
					}),
					theme.HoverOf(r),
				)
				pill.OnClick(func() {
					p.activeTabID = sid
					p.syncMetricsTarget()
					if p.sftpOpen {
						p.openSFTPForActiveTab()
					}
					p.notifyTabs()
					p.notifyHosts()
					p.notifyMetrics()
				})
				pill.Children(func() {
					ui.Box().Style(
						s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
						s.Background(func() s.Color {
							_ = p.watchTabs()
							cur := r.Get()
							if t := p.findTab(sid); t != nil && t.Disconnected {
								return cur.Danger
							}
							return cur.Ok
						}),
					)
					ui.Text(func() string {
						_ = p.watchTabs()
						if t := p.findTab(sid); t != nil {
							return t.Name
						}
						return ""
					}).Style(
						s.FontSize(theme.FontLabel), s.SingleLine(true), s.MinWidth(0),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					)
					action.IconButton(action.IconSpec{
						Key:      "ssh-tab-close-" + sid,
						Icon:     icons.Close,
						Label:    func() string { return liveMessages(c, m).SshHostDisconnect() },
						Size:     16,
						IconSize: 10,
						OnClick:  func() { p.closeTab(sid) },
					})
				})
			})
		})

		// 右侧快捷操作组
		ui.Row().Key("ssh-term-actions").Style(s.Gap(theme.Space6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.DynamicOn(p.ui.sftpOpen.Get, func(sftpOpen bool) {
				action.Button(action.ButtonSpec{
					Key:   "ssh-sftp-toggle-btn",
					Label: func() string { return liveMessages(c, m).SshTermSFTP() },
					Icon:  icons.FolderOpen,
					Tone:  toggleTone(sftpOpen),
					Size:  action.SizeSM,
					Disabled: func() bool {
						_ = p.watchTabs()
						tab := p.activeTab()
						return tab == nil || tab.Disconnected
					},
					OnClick: func() {
						next := !p.sftpOpen
						p.setSFTPOpen(next)
						if next {
							p.openSFTPForActiveTab()
						}
					},
				})
			})
			action.Button(action.ButtonSpec{
				Key:   "ssh-ask-ai-btn",
				Label: func() string { return liveMessages(c, m).SshTermAskAI() },
				Icon:  icons.Sparkles,
				Tone:  action.ToneOutline,
				Size:  action.SizeSM,
				Disabled: func() bool {
					_ = p.watchTabs()
					return p.activeTab() == nil
				},
				OnClick: func() { p.AskAIFromActiveTerminal("") },
			})
			ui.DynamicOn(p.ui.rightOpen.Get, func(rightOpen bool) {
				action.Button(action.ButtonSpec{
					Key:     "ssh-assistant-toggle-btn",
					Label:   func() string { return liveMessages(c, m).SshTermAssistant() },
					Icon:    icons.Bot,
					Tone:    toggleTone(rightOpen),
					Size:    action.SizeSM,
					OnClick: func() { p.setRightOpen(!p.rightOpen) },
				})
			})
		})
	})

	// 2. 空态 / 5s 监控条 + 原生终端主画布（按活跃会话身份结构化保活，监控心跳绝不重建 terminal.View）
	slotKey := func() sshTermSlotKey {
		_ = p.watchTabs()
		tab := p.activeTab()
		if tab == nil {
			return sshTermSlotKey{}
		}
		return sshTermSlotKey{
			sessionID: tab.SessionID,
			hasTerm:   tab.Term != nil,
			initErr:   tab.InitErr,
		}
	}

	ui.DynamicOn(slotKey, func(k sshTermSlotKey) {
		tab := p.activeTab()
		if k.sessionID == "" || tab == nil {
			ui.Box().Key("ssh-term-empty-wrap").Style(
				s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
				s.Align(s.Center), s.Justify(s.Center), s.Padding(theme.Space24),
			).Children(func() {
				ui.DynamicOn(c.Locale, func(loc string) {
					lm := locales.In(loc)
					feedback.EmptyState(feedback.EmptySpec{
						Key:      "ssh-term-empty",
						Icon:     icons.SquareTerminal,
						Title:    func() string { return lm.SshRailTitle() },
						Subtitle: func() string { return lm.SshTermEmpty() },
					})
				})
			})
			return
		}

		// 3. 5s 资源监控条（CPU / 内存 / 磁盘 / 上下行网速；失焦时展示暂停状态）
		p.buildMetricsBar(m, tab)

		// 4. 交互式终端主画布（严格使用 SetTheme(th, th) 与 SetFont 响应 r + DomainSettings 热更新，严禁 UseTheme）
		p.syncTabTerminalTheme(tab, r.Peek())
		if tab.Term != nil && (theme.IsBound() || p.app != nil) {
			ui.Watch(func() termAppearanceKey {
				cur := r.Get()
				if p.app != nil {
					_ = p.app.Signals.Watch(kit.DomainSettings)
				}
				fam, sz := p.resolvedTerminalFont()
				return termAppearanceKey{
					darkMix:  kit.QuantizedDarkMix(cur.DarkMix),
					bg:       cur.Shell,
					fg:       cur.Ink,
					okCol:    cur.Ok,
					errCol:   cur.Danger,
					fontFam:  fam,
					fontSize: sz,
				}
			}, func(_, _ termAppearanceKey) {
				p.syncTabTerminalTheme(tab, r.Peek())
			})
		}

		ui.Column().Key("ssh-term-body-"+tab.SessionID).Style(
			s.Grow(1), s.MinHeight(120), s.Width(s.Fill), s.Overflow(s.Clip),
		).Children(func() {
			if tab.InitErr != "" {
				ui.Box().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(tab.InitErr).Style(
						s.FontSize(theme.FontSmall),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
					)
				})
				return
			}
			if tab.Term != nil {
				terminal.View(tab.Term).Key("ssh-term-view-"+tab.SessionID).Style(
					s.Grow(1), s.Width(s.Fill), s.Height(s.Fill),
				).Ref(&tab.TermEl)
			}
			ui.Show(func() bool {
				_ = p.watchTabs()
				return tab.Disconnected
			}, func() {
				ui.Row().Key("ssh-term-disc-"+tab.SessionID).Style(
					s.NoShrink(true), s.Width(s.Fill), s.Padding(theme.Space6, theme.Space12),
					s.Gap(theme.Space8), s.Align(s.Center), s.BorderWidth(1, 0, 0, 0),
					s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
				).Children(func() {
					ui.Text(func() string {
						_ = p.watchTabs()
						return fmt.Sprintf("%s@%s disconnected (code %d)", tab.User, tab.Addr, tab.ExitCode)
					}).Style(
						s.FontSize(theme.FontCaption), s.Grow(1), s.MinWidth(0),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
					)
					action.Button(action.ButtonSpec{
						Key:   "ssh-reconnect-" + tab.SessionID,
						Label: func() string { return liveMessages(c, m).SshHostReconnect() },
						Icon:  icons.RefreshCw,
						Tone:  action.ToneOutline,
						Size:  action.SizeXS,
						OnClick: func() {
							hid := tab.HostID
							p.closeTab(tab.SessionID)
							p.connectHostAsync(hid)
						},
					})
				})
			})
		})
	})
}

func (p *Plugin) buildMetricsBar(m locales.Messages, tab *sshTab) {
	c := ui.Current()
	r := theme.Reader()
	mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	pausedFn := func() bool {
		_ = p.watchMetrics()
		poller := p.metricsPoller()
		return poller != nil && !poller.IsActive()
	}

	ui.Row().Key("ssh-metrics-bar").Style(
		s.Width(s.Fill), s.Height(28), s.NoShrink(true), s.Padding(0, theme.Space12), s.Gap(theme.Space12),
		s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Text(fmt.Sprintf("%s@%s", tab.User, tab.Addr)).Style(
			s.FontSize(theme.FontMicro), s.FontWeight(theme.WeightMedium), s.SingleLine(true), s.MinWidth(0),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
		)
		ui.Show(pausedFn, func() {
			ui.Text(func() string { return liveMessages(c, m).SshMetricsPaused() }).Style(
				s.FontSize(theme.FontMicro), s.SingleLine(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			)
		})
		ui.Show(func() bool { return !pausedFn() }, func() {
			ui.Row().Key("ssh-metrics-values").Style(s.Gap(theme.Space12), s.Align(s.Center)).Children(func() {
				ui.Text(func() string {
					_ = p.watchMetrics()
					return fmt.Sprintf("CPU %.1f%%", tab.Metrics.CPUPercent)
				}).Style(s.FontSize(theme.FontMicro), s.TextColor(mutedCol), s.SingleLine(true))
				ui.Text(func() string {
					_ = p.watchMetrics()
					return fmt.Sprintf("MEM %s/%s", formatBytes(tab.Metrics.MemUsedBytes), formatBytes(tab.Metrics.MemTotalBytes))
				}).Style(s.FontSize(theme.FontMicro), s.TextColor(mutedCol), s.SingleLine(true))
				ui.Text(func() string {
					_ = p.watchMetrics()
					return fmt.Sprintf("DISK %s/%s", formatBytes(tab.Metrics.DiskUsedBytes), formatBytes(tab.Metrics.DiskTotalBytes))
				}).Style(s.FontSize(theme.FontMicro), s.TextColor(mutedCol), s.SingleLine(true))
				ui.Text(func() string {
					_ = p.watchMetrics()
					return fmt.Sprintf("NET ↓%s/s ↑%s/s", formatBytes(uint64(max(0.0, tab.Metrics.NetRxBps))), formatBytes(uint64(max(0.0, tab.Metrics.NetTxBps))))
				}).Style(s.FontSize(theme.FontMicro), s.TextColor(mutedCol), s.SingleLine(true))
			})
		})
	})
}

func toggleTone(active bool) action.ButtonTone {
	if active {
		return action.ToneSecondary
	}
	return action.ToneOutline
}

func formatBytes(b uint64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1fG", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1fM", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1fK", float64(b)/(1<<10))
	default:
		return fmt.Sprintf("%dB", b)
	}
}
