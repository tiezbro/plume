// terminal_pane.go 1:1 复刻 c9e681b7 中栏多连接标签条、5s 资源监控条（按连接隔离与失焦暂停）、
// 受管终端画布（deps.BuildTerminal）、连接失败恢复与断连重连条。
package ssh

import (
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func buildCenterTerminalPane(ctrl *pageCtrl) {
	c := ui.Current()
	r := theme.Reader()
	controlCursor := theme.ControlCursor()

	tabIDsMemo := ui.NewMemoFunc(func() []string {
		sessions := ctrl.ws.SessionsSnapshot()
		out := make([]string, len(sessions))
		for i, ss := range sessions {
			out[i] = ss.ConnectionID
		}
		return out
	}, slices.Equal)

	// 1. 顶部标签条 + 右侧快捷动作（SFTP 开关 / 问 AI）
	ui.Row().Key("ssh-term-topbar").Style(
		s.Width(s.Fill), s.Height(38), s.Padding(0, theme.Space10), s.Gap(theme.Space6),
		s.Align(s.Center), s.BorderWidth(0, 0, 1, 0), s.NoShrink(true),
		s.BorderColor(themeLineSoft(r)),
	).Children(func() {
		// 多连接会话标签（ui.For 按 ConnectionID 保活，多标签横向平滑滚动防止右侧截断）
		layout.NativeScrollHorizontal("ssh-tab-strip-scroll", nil, layout.NativeScrollHorizontalOptions{}, func(sc ui.Element) {
			sc.Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill))
		}, func() {
			ui.Row().Key("ssh-tab-strip").Style(
				s.Height(s.Fill), s.Gap(theme.Space4), s.Align(s.Center),
			).Children(func() {
				ui.For(tabIDsMemo, func(id string) string { return id }, func(connID string) {
					buildSessionTabPill(ctrl, c, r, controlCursor, connID)
				})
			})
		})

		// 右侧快捷操作组（1:1 对齐 c9e681b7：SFTP 开关 + 问 AI + 右侧 AI 运维助手开关；严禁塞入主机侧栏按钮）
		ui.Row().Key("ssh-term-actions").Style(s.Gap(theme.Space6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.DynamicOn(ctrl.sftpOpenSig.Get, func(sftpOpen bool) {
				action.Button(action.ButtonSpec{
					Key:   "ssh-sftp-toggle-btn",
					Label: locales.SshTermSFTP,
					Icon:  icons.FolderOpen,
					Tone:  toggleTone(sftpOpen),
					Size:  action.SizeSM,
					Disabled: func() bool {
						_ = ctrl.ws.sessionsRev.Get()
						ss, ok := ctrl.ws.ActiveConnection()
						return !ok || !ss.Connected
					},
					OnClick: func() {
						next := !ctrl.sftpOpenSig.Peek()
						ctrl.sftpOpenSig.Set(next)
						if next {
							ctrl.openSFTPForActive()
						}
					},
				})
			})
			action.Button(action.ButtonSpec{
				Key:   "ssh-ask-ai-btn",
				Label: locales.SshTermAskAI,
				Icon:  icons.Sparkles,
				Tone:  action.ToneOutline,
				Size:  action.SizeSM,
				Disabled: func() bool {
					_ = ctrl.ws.sessionsRev.Get()
					_, ok := ctrl.ws.ActiveConnection()
					return !ok
				},
				OnClick: ctrl.askAI,
			})
			ui.DynamicOn(ctrl.assistantOpenSig.Get, func(rightOpen bool) {
				action.Button(action.ButtonSpec{
					Key: "ssh-assistant-toggle-btn",
					Label: func() string {
						base := liveMessages(c).SshTermAssistant()
						if !rightOpen {
							if n := len(ctrl.ws.ApprovalsSnapshot()); n > 0 {
								return fmt.Sprintf("%s (%d)", base, n)
							}
						}
						return base
					},
					Icon:    icons.Bot,
					Tone:    toggleTone(rightOpen),
					Size:    action.SizeSM,
					OnClick: func() { ctrl.assistantOpenSig.Set(!ctrl.assistantOpenSig.Peek()) },
				})
			})
		})
	})

	// 2. 连接失败/指纹变更错误恢复横幅与轻量提示条（常态零占位）
	buildConnectErrorBanner(ctrl, c)
	buildInfoNoticeBanner(ctrl, c)

	// 3. 首屏骨架屏 + 空态 / 5s 监控条 + 受管终端主画布（仅按活跃 connectionID 保活，监控心跳绝不重建终端）
	feedback.SkeletonCrossFade(feedback.SkeletonCrossFadeSpec{
		Key:        "ssh-term-cf",
		FillHeight: true,
		Loading: func() bool {
			_ = ctrl.ws.sessionsRev.Get()
			return ctrl.v.Call != nil && !ctrl.ws.initialLoaded && len(ctrl.ws.sessions) == 0
		},
		Skeleton: func() {
			ui.Column().Key("ssh-term-sk").Style(s.Grow(1), s.Width(s.Fill), s.Height(s.Fill), s.Padding(theme.Space20), s.Gap(theme.Space12)).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: "ssh-term-sk-bar", Shape: feedback.SkeletonRect, Width: s.Fill, Height: 28, Radius: 6})
				feedback.Skeleton(feedback.SkeletonSpec{Key: "ssh-term-sk-body", Shape: feedback.SkeletonRect, Width: s.Fill, Height: 180, FillHeight: true, Radius: 10})
			})
		},
		Content: func() {
			ui.DynamicOn(func() string {
				_ = ctrl.ws.sessionsRev.Get()
				ss, ok := ctrl.ws.ActiveConnection()
				if !ok {
					return ""
				}
				return ss.ConnectionID
			}, func(connID string) {
				if connID == "" {
					ui.Box().Key("ssh-term-empty-wrap").Style(
						s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
						s.Align(s.Center), s.Justify(s.Center), s.Padding(theme.Space24),
					).Children(func() {
						feedback.EmptyState(feedback.EmptySpec{
							Key:      "ssh-term-empty",
							Icon:     icons.SquareTerminal,
							Title:    locales.SshRailTitle,
							Subtitle: locales.SshTermEmpty,
						})
					})
					return
				}

				// 5s 资源监控条（严格读取当前 connID 的独立指标，跨连接绝不串投）
				buildMetricsBar(ctrl, connID)

				// 交互式受管终端画布（由宿主经 Deps.BuildTerminal 渲染；拖入本地文件直接触发 SFTP 上传并展开抽屉）
				ui.Column().Key("ssh-term-body-"+connID).Style(
					s.Grow(1), s.MinHeight(120), s.Width(s.Fill), s.Overflow(s.Clip),
				).OnFileDrop(func(files []string) {
					if len(files) == 0 {
						return
					}
					if !ctrl.sftpOpenSig.Peek() {
						ctrl.sftpOpenSig.Set(true)
						ctrl.openSFTPForActive()
					}
					ctrl.uploadDroppedPaths(files)
				}).Children(func() {
					ui.Box().Key("ssh-term-view-"+connID).Style(
						s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip),
					).Children(func() {
						if ctrl.deps.BuildTerminal != nil {
							ctrl.deps.BuildTerminal(connID)
							return
						}
						ui.Box().Key("ssh-term-placeholder-"+connID).Style(
							s.Grow(1), s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center),
						).Children(func() {
							ui.Text(func() string {
								_ = ctrl.ws.sessionsRev.Get()
								if ss, ok := ctrl.ws.FindSession(connID); ok {
									return fmt.Sprintf("%s@%s", ss.User, ss.Addr)
								}
								return connID
							}).Style(s.FontSize(theme.FontCaption), s.TextColor(themeFaint(r)))
						})
					})

					// 断连恢复底条（保留标签与终端输出以便操作员查看并一键重连）
					ui.Show(func() bool {
						_ = ctrl.ws.sessionsRev.Get()
						ss, ok := ctrl.ws.FindSession(connID)
						return ok && !ss.Connected
					}, func() {
						ui.Row().Key("ssh-term-disc-"+connID).Style(
							s.NoShrink(true), s.Width(s.Fill), s.Padding(theme.Space6, theme.Space12),
							s.Gap(theme.Space8), s.Align(s.Center), s.BorderWidth(1, 0, 0, 0),
							s.BorderColor(themeLineSoft(r)),
						).Children(func() {
							ui.Text(func() string {
								_ = ctrl.ws.sessionsRev.Get()
								if ss, ok := ctrl.ws.FindSession(connID); ok {
									if code, hasCode := ctrl.ws.DisconnectedExitCode(connID); hasCode {
										return fmt.Sprintf("%s@%s %s (code %d)", ss.User, ss.Addr, liveMessages(c).SshHostDisconnect(), code)
									}
									return fmt.Sprintf("%s@%s %s", ss.User, ss.Addr, liveMessages(c).SshHostDisconnect())
								}
								return liveMessages(c).SshHostDisconnect()
							}).Style(
								s.FontSize(theme.FontCaption), s.Grow(1), s.MinWidth(0),
								s.TextColor(themeDanger(r)),
							)
							action.Button(action.ButtonSpec{
								Key:   "ssh-reconnect-" + connID,
								Label: locales.SshHostReconnect,
								Icon:  icons.RefreshCw,
								Tone:  action.ToneOutline,
								Size:  action.SizeXS,
								OnClick: func() {
									if ss, ok := ctrl.ws.FindSession(connID); ok {
										ctrl.reconnectSession(ss)
									}
								},
							})
						})
					})
				})
			})
		},
	})
}

func buildSessionTabPill(
	ctrl *pageCtrl,
	c *ui.Context,
	r ui.Reader[theme.Palette],
	controlCursor func() s.CursorShape,
	connID string,
) {
	pill := ui.Row().Key("ssh-tab-"+connID).Style(
		s.Height(theme.HeightCompact), s.Padding(0, theme.Space8),
		s.Gap(theme.Space6), s.Align(s.Center), s.MinWidth(0), s.Cursor(controlCursor),
		s.Dynamic(func() s.Attr {
			activeID := ctrl.ws.ActiveConnectionID()
			cur := r.Get()
			if activeID == connID {
				return s.Of(s.Radius(cur.RSM), s.Background(cur.Card), s.BorderWidth(1), s.BorderColor(cur.LineSoft))
			}
			return s.Of(s.Radius(cur.RSM), s.Background(s.Transparent), s.BorderWidth(0), s.Hover(s.Background(cur.CardHover)))
		}),
		theme.HoverOf(r),
	)
	pill.OnClick(func() {
		ctrl.selectSession(connID)
	})
	pill.Children(func() {
		ui.Box().Style(
			s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
			s.Background(func() s.Color {
				_ = ctrl.ws.sessionsRev.Get()
				cur := r.Get()
				if ss, ok := ctrl.ws.FindSession(connID); ok && !ss.Connected {
					return cur.Danger
				}
				return cur.Ok
			}),
		)
		ui.Text(func() string {
			_ = ctrl.ws.sessionsRev.Get()
			if ss, ok := ctrl.ws.FindSession(connID); ok {
				return firstNonEmpty(ss.HostName, ss.Addr, ss.ConnectionID)
			}
			return ""
		}).Style(
			s.FontSize(theme.FontLabel), s.SingleLine(true), s.MinWidth(0),
			s.TextColor(themeInk(r)),
		)
		action.IconButton(action.IconSpec{
			Key:      "ssh-tab-close-" + connID,
			Icon:     icons.Close,
			Label:    func() string { return liveMessages(c).SshHostDisconnect() },
			Size:     16,
			IconSize: 10,
			OnClick:  func() { ctrl.closeSession(connID) },
		})
	})
}

func buildMetricsBar(ctrl *pageCtrl, connID string) {
	r := theme.Reader()
	mutedCol := themeMuted(r)
	pausedFn := func() bool {
		return ctrl.ws.MetricsPaused()
	}

	ui.Row().Key("ssh-metrics-bar").Style(
		s.Width(s.Fill), s.Height(28), s.NoShrink(true), s.Padding(0, theme.Space12), s.Gap(theme.Space12),
		s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Text(func() string {
			_ = ctrl.ws.sessionsRev.Get()
			if ss, ok := ctrl.ws.FindSession(connID); ok {
				return fmt.Sprintf("%s@%s", ss.User, ss.Addr)
			}
			return connID
		}).Style(
			s.FontSize(theme.FontMicro), s.FontWeight(theme.WeightMedium), s.SingleLine(true), s.MinWidth(0),
			s.TextColor(themeInk(r)),
		)
		ui.Show(pausedFn, func() {
			ui.Text(locales.SshMetricsPaused).Style(
				s.FontSize(theme.FontMicro), s.SingleLine(true),
				s.TextColor(themeFaint(r)),
			)
		})
		ui.Show(func() bool { return !pausedFn() }, func() {
			hasValidMetrics := func() (*pluginapi.SSHMetricsSnapshot, bool) {
				_ = ctrl.ws.metricsRev.Get()
				ss, ok := ctrl.ws.FindSession(connID)
				if !ok || ss.Metrics == nil || ss.Metrics.Err != "" {
					return nil, false
				}
				if ss.Metrics.MemTotalBytes == 0 && ss.Metrics.DiskTotalBytes == 0 && ss.Metrics.CPUPercent == 0 {
					return nil, false
				}
				return ss.Metrics, true
			}
			ui.Row().Key("ssh-metrics-values").Style(s.Gap(theme.Space12), s.Align(s.Center)).Children(func() {
				ui.Text(func() string {
					if m, ok := hasValidMetrics(); ok {
						return fmt.Sprintf("CPU %.1f%%", m.CPUPercent)
					}
					return "CPU --"
				}).Style(s.FontSize(theme.FontMicro), s.TextColor(mutedCol), s.SingleLine(true))
				ui.Text(func() string {
					if m, ok := hasValidMetrics(); ok && m.MemTotalBytes > 0 {
						return fmt.Sprintf("MEM %s/%s", formatBytes(m.MemUsedBytes), formatBytes(m.MemTotalBytes))
					}
					return "MEM --"
				}).Style(s.FontSize(theme.FontMicro), s.TextColor(mutedCol), s.SingleLine(true))
				ui.Text(func() string {
					if m, ok := hasValidMetrics(); ok && m.DiskTotalBytes > 0 {
						return fmt.Sprintf("DISK %s/%s", formatBytes(m.DiskUsedBytes), formatBytes(m.DiskTotalBytes))
					}
					return "DISK --"
				}).Style(s.FontSize(theme.FontMicro), s.TextColor(mutedCol), s.SingleLine(true))
				ui.Text(func() string {
					if m, ok := hasValidMetrics(); ok {
						return fmt.Sprintf("NET ↓%s/s ↑%s/s",
							formatBytes(uint64(max(0.0, m.NetRxBps))),
							formatBytes(uint64(max(0.0, m.NetTxBps))),
						)
					}
					return "NET --"
				}).Style(s.FontSize(theme.FontMicro), s.TextColor(mutedCol), s.SingleLine(true))
			})
		})
	})
}

func buildConnectErrorBanner(ctrl *pageCtrl, c *ui.Context) {
	type errBannerKey struct {
		hasErr     bool
		keyChanged bool
		hostID     string
	}
	ui.DynamicOn(func() errBannerKey {
		hasErr := ctrl.connectErrSig.Get() != ""
		if !hasErr {
			return errBannerKey{}
		}
		return errBannerKey{
			hasErr:     true,
			keyChanged: ctrl.connectErrKeyChanged,
			hostID:     ctrl.connectErrHostID,
		}
	}, func(k errBannerKey) {
		if !k.hasErr {
			return
		}
		ui.Box().Key("ssh-connect-err-wrap").Style(s.Width(s.Fill), s.Padding(theme.Space6, theme.Space10), s.NoShrink(true)).Children(func() {
			icon := icons.TriangleAlert
			if k.keyChanged {
				icon = icons.ShieldAlert
			}
			feedback.Banner(feedback.BannerSpec{
				Key:    "ssh-connect-err-banner",
				Tone:   feedback.BannerDanger,
				Icon:   icon,
				Detail: ctrl.connectErrSig.Get,
				Actions: func() {
					if ctrl.deps.CopyText != nil {
						action.IconButton(action.IconSpec{
							Key:      "ssh-connect-err-copy",
							Icon:     icons.Copy,
							Label:    func() string { return liveMessages(c).CommonCopy() },
							Size:     22,
							IconSize: 12,
							OnClick:  func() { ctrl.copyText(ctrl.connectErrSig.Peek()) },
						})
					}
					if k.keyChanged && k.hostID != "" {
						hid := k.hostID
						action.Button(action.ButtonSpec{
							Key:     "ssh-connect-err-replace-key",
							Label:   locales.SshHostReplaceKeyReconnect,
							Icon:    icons.ShieldCheck,
							Tone:    action.ToneDangerOutline,
							Size:    action.SizeXS,
							OnClick: func() { ctrl.replaceChangedHostKeyAndReconnect(hid) },
						})
					}
					if k.hostID != "" {
						hid := k.hostID
						action.Button(action.ButtonSpec{
							Key:     "ssh-connect-err-retry",
							Label:   locales.CommonRetry,
							Icon:    icons.RefreshCw,
							Tone:    action.ToneOutline,
							Size:    action.SizeXS,
							OnClick: func() { ctrl.connectHost(hid) },
						})
					}
					action.IconButton(action.IconSpec{
						Key:      "ssh-connect-err-dismiss",
						Icon:     icons.Close,
						Label:    func() string { return liveMessages(c).CommonDismissToast() },
						Size:     22,
						IconSize: 12,
						OnClick:  ctrl.clearConnectError,
					})
				},
			})
		})
	})
}

func buildInfoNoticeBanner(ctrl *pageCtrl, c *ui.Context) {
	ui.Show(func() bool { return ctrl.infoNoticeSig.Get() != "" }, func() {
		ui.Box().Key("ssh-info-notice-wrap").Style(s.Width(s.Fill), s.Padding(theme.Space4, theme.Space10), s.NoShrink(true)).Children(func() {
			feedback.Banner(feedback.BannerSpec{
				Key:    "ssh-info-notice-banner",
				Tone:   feedback.BannerInfo,
				Icon:   icons.Check,
				Detail: ctrl.infoNoticeSig.Get,
				Actions: func() {
					action.IconButton(action.IconSpec{
						Key:      "ssh-info-notice-dismiss",
						Icon:     icons.Close,
						Label:    func() string { return liveMessages(c).CommonDismissToast() },
						Size:     22,
						IconSize: 12,
						OnClick:  func() { ctrl.setInfoNotice("") },
					})
				},
			})
		})
	})
}
