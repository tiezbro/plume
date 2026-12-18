// lsp_section.go 实现 5 大语言（TS/JS、Python、Go、Rust、C/C++）LSP 探测、
// Satin 方案 A 状态列表（纵向对齐状态列、一键复制路径）与渐进折叠安装命令抽屉。
package searchindex

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	corelsp "plume/internal/core/agent/runtime/lsp"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/theme"
)

const copyFeedbackDuration = 1600 * time.Millisecond

// AllLSPLanguages 列出设置页「语言服务（LSP）」卡片展示的 5 大语言顺序。
var AllLSPLanguages = []corelsp.Language{
	corelsp.LangTypeScript,
	corelsp.LangPython,
	corelsp.LangGo,
	corelsp.LangRust,
	corelsp.LangCPP,
}

// ProbeLSPServers 探测指定工作区下 5 大语言的 LSP 服务器可用路径与缺失安装指引。
func ProbeLSPServers(workspaceRoot string, host IndexHost) []LSPProbeStatus {
	if host.ProbeLSP != nil {
		return host.ProbeLSP(workspaceRoot)
	}
	activePID := map[corelsp.Language]int{}
	if host.ActiveLSPServers != nil {
		for _, srv := range host.ActiveLSPServers() {
			if srv.PID > 0 {
				activePID[srv.Language] = srv.PID
			}
		}
	}
	out := make([]LSPProbeStatus, 0, len(AllLSPLanguages))
	for _, lang := range AllLSPLanguages {
		item := LSPProbeStatus{
			Language:    lang,
			DisplayName: corelsp.LanguageDisplayName(lang),
			RunningPID:  activePID[lang],
		}
		spec, err := corelsp.ResolveServerSpec(workspaceRoot, lang, host.LSPOverrides, host.LSPEnvFunc, host.LSPLookPath)
		if err == nil {
			item.Found = true
			item.ServerName = spec.Name
			item.BinaryPath = spec.Command
		} else {
			item.Found = false
			item.InstallHint = corelsp.InstallHint(lang)
		}
		out = append(out, item)
	}
	return out
}

// RefreshLSPProbe 刷新工作区 5 大语言 LSP 探测结果；当 Host 提供 Update/RunAsync 时异步探测防卡顿，为 nil 时同步执行兼容无头单测。
func RefreshLSPProbe(st *IndexState, host IndexHost, wsRoot string) {
	refreshLSPProbe(st, host, wsRoot, true)
}

func refreshLSPProbe(st *IndexState, host IndexHost, wsRoot string, notifyStart bool) {
	if st == nil {
		return
	}
	if st.lspCancel != nil {
		st.lspCancel()
		st.lspCancel = nil
	}
	st.lspGen++
	gen := st.lspGen
	st.LSPLoaded = true
	if !shouldRunAsync(host) {
		st.LSPProbing = false
		st.LSPStatuses = ProbeLSPServers(wsRoot, host)
		if notifyStart {
			st.notifyLSP()
		}
		return
	}
	st.LSPProbing = true
	if notifyStart {
		st.notifyLSP()
	}
	ctx, cancel := context.WithCancel(hostBaseCtx(host))
	st.lspCancel = cancel
	dispatchAsync(host, func() {
		defer cancel()
		statuses := ProbeLSPServers(wsRoot, host)
		if ctx.Err() != nil {
			return
		}
		applyOnHostUI(host, func() {
			if st.lspGen != gen {
				return
			}
			st.LSPStatuses = statuses
			st.LSPProbing = false
			st.lspCancel = nil
			st.notifyLSP()
		})
	})
}

func ensureLSPProbed(st *IndexState, host IndexHost, wsRoot string) {
	if st == nil || st.LSPLoaded {
		return
	}
	refreshLSPProbe(st, host, wsRoot, false)
}

func copyIndexText(st *IndexState, host IndexHost, text, toastMsg string) {
	c := ui.Current()
	if text == "" {
		return
	}
	if host.OnCopyTextWithToast != nil {
		host.OnCopyTextWithToast(text, toastMsg)
	} else if c != nil {
		c.WriteClipboard(text)
	}
	if st != nil {
		st.markCopied(c, text)
	}
}

func buildLSPSection(st *IndexState, host IndexHost, wsRoot string, ic Icons) {
	r := theme.Reader()
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.InkMuted })
	reducedFn := func() bool { return host.Reduced || theme.ReducedOf(r)() }

	ui.Column().Key("index-lsp-section").Style(style.Width(style.Fill), style.Gap(theme.Space8)).Children(func() {
		ui.DynamicOn(st.lspRev.Get, func(_ uint64) {
			readyCount := 0
			for _, item := range st.LSPStatuses {
				if item.Found {
					readyCount++
				}
			}
			totalCount := len(st.LSPStatuses)
			if totalCount == 0 {
				totalCount = len(AllLSPLanguages)
			}

			ui.Row().Key("index-lsp-head").Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(theme.Space8), style.Padding(0, theme.Space2)).Children(func() {
				ui.Text(locales.SidxLSPTitle).Style(style.FontSize(theme.FontSmall), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(inkMuted), style.SingleLine(true))
				display.Badge(display.BadgeSpec{
					Key:      "index-lsp-ready-summary",
					Text:     func() string { return locales.SidxLSPReadySummary(readyCount, totalCount) },
					Tone:     display.BadgeNeutral,
					FontSize: theme.FontMicro,
				})
				ui.Spacer()
				refreshLabel := locales.SidxLSPRefresh
				if st.LSPProbing {
					refreshLabel = locales.SidxLSPProbingText
				}
				action.Button(action.ButtonSpec{
					Key:      "index-lsp-refresh",
					Label:    refreshLabel,
					Icon:     ic.Refresh,
					Tone:     action.ToneGhost,
					Size:     action.SizeSM,
					Disabled: func() bool { return st.LSPProbing },
					OnClick:  func() { RefreshLSPProbe(st, host, wsRoot) },
				})
			})

			ui.Column().Key("index-lsp-card").Style(
				style.Width(style.Fill), style.BorderWidth(1), style.Gap(1), style.Overflow(style.Clip),
				theme.StyleOf(r, func(cur theme.Palette) style.Attr {
					return style.Of(style.Radius(cur.RCard), style.Background(cur.Card), style.BorderColor(cur.LineSoft))
				}),
			).Dividers(style.Rule{Width: 1, Color: style.Palette.Border}).Children(func() {
				for _, raw := range st.LSPStatuses {
					item := raw
					buildLSPRow(st, host, item, reducedFn, ic)
				}
			})
		})
	})
}

func buildLSPRow(st *IndexState, host IndexHost, item LSPProbeStatus, reducedFn func() bool, ic Icons) {
	c := ui.Current()
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.InkFaint })
	meta := lspMetaFor(item.Language)
	langColFn := theme.ColorOf(r, func(cur theme.Palette) style.Color { return lspLangColor(item.Language, cur) })
	expSig := st.lspExpandedSignal(item.Language)
	winSize := c.Size()
	narrow := func() bool {
		w := winSize.Get().Width
		return w > 0 && w < 560
	}

	ui.Column().Key("index-lsp-row-" + string(item.Language)).Style(style.Width(style.Fill)).Children(func() {
		ui.Row().Key("index-lsp-main-"+string(item.Language)).Style(
			style.Width(style.Fill), style.Wrap(true), style.Padding(theme.Space10, theme.Space16),
			style.GapX(theme.Space12), style.GapY(theme.Space8), style.Align(style.Center),
			style.Background(style.Transparent),
			theme.StyleOf(r, func(cur theme.Palette) style.Attr {
				hoverBg := cur.CardHover.Alpha(theme.Lerp(0.60, 0.48, cur.DarkMix))
				return style.Of(style.Hover(style.Background(hoverBg)), theme.HoverAttr(cur.Animating))
			}),
		).Children(func() {
			ui.Row().Style(style.Grow(1), style.Basis(180), style.MinWidth(0), style.MaxWidth(style.Percent(100)), style.Align(style.Center), style.Gap(theme.Space12)).Children(func() {
				ui.Box().Style(
					style.Width(26), style.Height(26), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true),
					theme.StyleOf(r, func(cur theme.Palette) style.Attr {
						chipBg := lspLangColor(item.Language, cur).Alpha(theme.Lerp(0.12, 0.18, cur.DarkMix))
						return style.Of(style.Radius(cur.RSM), style.Background(chipBg))
					}),
				).Children(func() {
					ui.Text(meta.Abbr).Style(
						style.Font("monospace"), style.FontSize(theme.FontMicro),
						style.FontWeight(style.Weight(theme.WeightSemibold)),
						style.TextColor(langColFn), style.SingleLine(true),
					)
				})

				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(theme.Space2)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.GapX(theme.Space6), style.GapY(2), style.Wrap(true)).Children(func() {
						ui.Text(item.DisplayName).Style(style.FontSize(theme.FontControl), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(ink), style.SingleLine(true))
						if item.Found && item.ServerName != "" {
							ui.Box().Style(
								style.Padding(1, theme.Space6), style.NoShrink(true),
								theme.StyleOf(r, func(cur theme.Palette) style.Attr {
									return style.Of(style.Radius(cur.RXS), style.Background(cur.Elevated))
								}),
							).Children(func() {
								ui.Text(item.ServerName).Style(style.Font("monospace"), style.FontSize(theme.FontMicro), style.TextColor(inkMuted), style.SingleLine(true))
							})
						}
						if item.Found && item.RunningPID > 0 {
							pid := item.RunningPID
							ui.Text(func() string { return locales.SidxLSPRunningBadge(pid) }).Style(
								style.Font("monospace"), style.FontFeatures("tnum"),
								style.FontSize(theme.FontMicro), style.TextColor(inkFaint), style.SingleLine(true),
							)
						}
					})

					if item.Found {
						pathEl := ui.Text(item.BinaryPath).Style(style.Font("monospace"), style.FontSize(theme.FontLabel), style.TextColor(inkFaint), style.SingleLine(true), style.Ellipsis("…"))
						if item.BinaryPath != "" {
							pathEl.Tooltip(item.BinaryPath)
						}
					} else if meta.Expected != "" {
						exp := meta.Expected
						ui.Text(func() string {
							return locales.SidxLSPNeedsPrefix() + exp
						}).Style(style.FontSize(theme.FontLabel), style.TextColor(inkFaint), style.SingleLine(true), style.Ellipsis("…"))
					}
				})
			})

			buildLSPRowRight(st, host, item, expSig, narrow, ic)
		})

		if !item.Found {
			display.CollapseDynamic("index-lsp-collapse-"+string(item.Language), expSig, reducedFn, func() {
				buildLSPInstallDrawer(st, host, item, meta, narrow, ic)
			})
		}
	})
}

func buildLSPRowRight(st *IndexState, host IndexHost, item LSPProbeStatus, expSig *ui.Signal[bool], narrow func() bool, ic Icons) {
	r := theme.Reader()
	ui.Row().Key("index-lsp-right-"+string(item.Language)).Style(style.Align(style.Center), style.Gap(theme.Space10), style.NoShrink(true)).Children(func() {
		statusText := locales.SidxLSPMissingBadge
		dotCol := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.Warning })
		statusFg := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.InkMuted })
		if item.Found {
			statusText = locales.SidxLSPFoundBadge
			dotCol = theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.Ok })
			statusFg = theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.Ink })
		}
		ui.Row().Style(style.Align(style.Center), style.Gap(theme.Space4), style.NoShrink(true)).Children(func() {
			ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(dotCol), style.NoShrink(true))
			ui.Text(statusText).Style(style.FontSize(theme.FontCaption), style.TextColor(statusFg), style.SingleLine(true))
		})

		ui.Row().Style(
			style.Justify(style.End), style.Align(style.Center), style.NoShrink(true),
			style.When(func() bool { return !narrow() }, style.MinWidth(84)),
		).Children(func() {
			if item.Found {
				copiedMemo := ui.NewMemo(func() bool {
					return item.BinaryPath != "" && st.copiedTextSig.Get() == item.BinaryPath
				})
				ui.DynamicOn(copiedMemo.Get, func(copied bool) {
					btnLabel, btnIcon := locales.SidxCopyPathAction, ic.Copy
					if copied {
						btnLabel, btnIcon = locales.SidxCopiedStatus, ic.CheckBold
					}
					dispName := item.DisplayName
					action.Button(action.ButtonSpec{
						Key:      "index-lsp-copypath-" + string(item.Language),
						Label:    btnLabel,
						Icon:     btnIcon,
						IconSize: 11,
						Tone:     action.ToneGhost,
						Size:     action.SizeSM,
						Disabled: func() bool { return item.BinaryPath == "" },
						OnClick:  func() { copyIndexText(st, host, item.BinaryPath, locales.SidxCopyPathToast()) },
					}).Label(func() string { return fmt.Sprintf("%s · %s", locales.SidxCopyPathAction(), dispName) })
				})
				return
			}

			ui.DynamicOn(expSig.Get, func(expanded bool) {
				btnLabel, btnIcon, tone := locales.SidxLSPInstallGuideAction, ic.ChevronDown, action.ToneOutline
				if expanded {
					btnLabel, btnIcon, tone = locales.SidxLSPCollapseGuideAction, ic.ChevronUp, action.ToneSecondary
				}
				dispName := item.DisplayName
				action.Button(action.ButtonSpec{
					Key:      "index-lsp-toggle-" + string(item.Language),
					Label:    btnLabel,
					Icon:     btnIcon,
					IconSize: 11,
					Tone:     tone,
					Size:     action.SizeSM,
					OnClick:  func() { st.ToggleLSPExpanded(item.Language) },
				}).Label(func() string { return fmt.Sprintf("%s · %s", locales.SidxLSPInstallGuideAction(), dispName) }).Expanded(expanded)
			})
		})
	})
}

func buildLSPInstallDrawer(st *IndexState, host IndexHost, item LSPProbeStatus, meta lspDisplayMeta, narrow func() bool, ic Icons) {
	r := theme.Reader()
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.InkMuted })
	ui.Column().Key("index-lsp-drawer-"+string(item.Language)).Style(
		style.Width(style.Fill),
		style.Padding(theme.Space10, theme.Space16, theme.Space12, 54),
		style.When(narrow, style.Padding(theme.Space10, theme.Space16, theme.Space12, theme.Space16)),
		style.Gap(theme.Space6), style.BorderWidth(1, 0, 0, 0),
		theme.StyleOf(r, func(cur theme.Palette) style.Attr {
			return style.Of(style.Background(cur.Elevated.Alpha(theme.Lerp(0.36, 0.32, cur.DarkMix))), style.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		if len(meta.Commands) == 0 {
			if item.InstallHint != "" {
				ui.Text(item.InstallHint).Style(style.FontSize(theme.FontLabel), style.LineHeight(1.45), style.TextColor(inkMuted))
			}
			return
		}
		ui.Text(locales.SidxLSPInstallGuideHint).Style(style.FontSize(theme.FontLabel), style.LineHeight(1.45), style.TextColor(inkMuted))
		for idx, raw := range meta.Commands {
			cmd := raw
			buildLSPCommandLine(st, host, item.Language, idx, cmd, ic)
		}
	})
}

func buildLSPCommandLine(st *IndexState, host IndexHost, lang corelsp.Language, idx int, cmd lspInstallCmd, ic Icons) {
	r := theme.Reader()
	copiedMemo := ui.NewMemo(func() bool {
		return cmd.Command != "" && st.copiedTextSig.Get() == cmd.Command
	})
	ui.Row().Key(fmt.Sprintf("index-lsp-cmd-%s-%d", lang, idx)).Style(
		style.Width(style.Fill), style.Padding(theme.Space6, theme.Space8, theme.Space6, theme.Space10),
		style.Gap(theme.Space8), style.BorderWidth(1), style.Align(style.Center),
		theme.StyleOf(r, func(cur theme.Palette) style.Attr {
			return style.Of(style.Radius(cur.RSM), style.Background(cur.Shell), style.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		if cmd.Tag != "" {
			ui.Box().Style(
				style.Padding(1, theme.Space6), style.NoShrink(true),
				theme.StyleOf(r, func(cur theme.Palette) style.Attr {
					return style.Of(style.Radius(cur.RXS), style.Background(cur.Elevated))
				}),
			).Children(func() {
				ui.Text(cmd.Tag).Style(style.FontSize(theme.FontMicro), style.TextColor(theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.InkFaint })), style.SingleLine(true))
			})
		}
		ui.Text(cmd.Command).Style(
			style.Font("monospace"), style.FontSize(theme.FontLabel),
			style.TextColor(theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.Ink })),
			style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0),
		).Tooltip(cmd.Command)
		ui.DynamicOn(copiedMemo.Get, func(copied bool) {
			btnLabel, btnIcon := locales.SidxCopyAction, ic.Copy
			if copied {
				btnLabel, btnIcon = locales.SidxCopiedStatus, ic.CheckBold
			}
			cmdText := cmd.Command
			action.Button(action.ButtonSpec{
				Key:      fmt.Sprintf("index-lsp-copy-%s-%d", lang, idx),
				Label:    btnLabel,
				Icon:     btnIcon,
				IconSize: 11,
				Tone:     action.ToneGhost,
				Size:     action.SizeXS,
				OnClick:  func() { copyIndexText(st, host, cmdText, locales.SidxCopyCmdToast()) },
			}).Label(func() string { return fmt.Sprintf("%s · %s", locales.SidxCopyAction(), cmdText) })
		})
	})
}
