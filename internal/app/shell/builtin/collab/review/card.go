// card.go 实现 plume.review 的 ChatCardContributor，在对话流中渲染 ReviewBriefCard 并经 Bus.OpenFilePreview 预览 intent.md。
package review

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	reviewdomain "plume/internal/plugin/builtin/collab/review"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	briefCardMaxFilesShown = 4
	briefCardMaxBgRunes    = 220
	briefCardMaxFocusRunes = 180
)

// MatchToolCard 声明接管 review_brief 工具调用的对话流卡片渲染；插件停用时退回宿主默认渲染。
func (p *Plugin) MatchToolCard(req stateplugins.ToolCardReq) bool {
	return p.enabled.Load() && req.ToolName == reviewdomain.BriefToolName
}

// BuildToolCard 渲染 ReviewBriefCard：展示审阅简报背景、关注点、涉及文件数与已批准计划标签，并支持一键打开右侧预览。
func (p *Plugin) BuildToolCard(m locales.Messages, req stateplugins.ToolCardReq) {
	controlCursor := theme.ControlCursor()

	r := theme.Reader()
	readT := readTextForUI(currentUIContext(), m)
	det := parseBriefDetails(req)
	if det.Path != "" && req.Done && !req.IsError {
		p.recordSessionBrief(req.SessionID, det)
	}

	panePfx := ""
	if pid := strings.TrimSpace(req.PaneID); pid != "" {
		panePfx = pid + "-"
	}
	cardKey := "review-brief-card-" + panePfx + strings.TrimSpace(req.CallID)
	if strings.TrimSpace(req.CallID) == "" {
		cardKey = "review-brief-card-" + panePfx + strings.TrimSpace(req.SessionID)
	}

	canPreview := !req.IsError && strings.TrimSpace(det.Path) != ""
	statusTone, leadIcon, iconColFn := briefCardVisualMeta(req)

	ui.Column().Key(cardKey).Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		// 1. 头部行：图标 + 标题 + 状态/文件数/计划标签 + 预览按钮。
		ui.Row().Key(cardKey+"-hdr").Style(
			s.Width(s.Fill), s.Padding(theme.Space8, theme.Space12),
			s.Align(s.Center), s.Gap(theme.Space8),
		).Children(func() {
			ui.Box().Style(
				s.Width(24), s.Height(24), s.BorderWidth(1),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RSM), s.Background(cur.Elevated), s.BorderColor(cur.LineSoft))
				}),
			).Children(func() {
				ui.Icon(leadIcon).Style(s.Width(13.5), s.Height(13.5), s.TextColor(theme.ColorOf(r, iconColFn)))
			})

			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true)).Children(func() {
				ui.Text(func() string { return readT().BriefTitle }).Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })), s.SingleLine(true),
				)
				buildBriefBadge(r, cardKey+"-status", func() string { return briefStatusText(readT(), req) }, statusTone, true)
				if det.FileCount > 0 {
					fileCount := det.FileCount
					buildBriefBadge(r, cardKey+"-files-cnt", func() string { return fileCountLabel(readT(), fileCount) }, display.BadgeNeutral, false)
				}
				if det.HasApprovedPlan {
					buildBriefBadge(r, cardKey+"-plan", func() string { return readT().BriefPlanBadge }, display.BadgeInfo, false)
				}
			})

			if canPreview {
				intentPath := det.Path
				btn := action.Button(action.ButtonSpec{
					Key:   cardKey + "-preview",
					Label: func() string { return readT().PreviewIntentBtn },
					Icon:  icons.Eye,
					Tone:  action.ToneOutline,
					Size:  action.SizeSM,
					OnClick: func() {
						p.openIntentPreview(intentPath)
					},
				})
				theme.AttachTooltip(btn, func() string { return readT().PreviewIntentTip }, theme.TooltipTop)
			}
		})

		// 2. 正文区：错误提示 或 背景/关注点/文件清单/可点路径脚标。
		if req.IsError {
			errText := strings.TrimSpace(req.Result)
			if errText == "" {
				errText = strings.TrimSpace(req.Summary)
			}
			if errText != "" {
				ui.Column().Key(cardKey+"-err").Style(
					s.Width(s.Fill), s.Padding(theme.Space8, theme.Space12),
					s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
				).Children(func() {
					ui.Text(errText).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })))
				})
			}
			return
		}

		hasBody := det.Background != "" || det.Focus != "" || len(det.Files) > 0 || canPreview
		if !hasBody {
			return
		}
		ui.Column().Key(cardKey+"-body").Style(
			s.Width(s.Fill), s.Padding(theme.Space8, theme.Space12), s.Gap(theme.Space8),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			if det.Background != "" {
				buildBriefFieldRow(r, cardKey+"-bg", func() string { return readT().BriefBackground }, clipRunes(det.Background, briefCardMaxBgRunes))
			}
			if det.Focus != "" {
				buildBriefFieldRow(r, cardKey+"-focus", func() string { return readT().BriefFocus }, clipRunes(det.Focus, briefCardMaxFocusRunes))
			}
			if len(det.Files) > 0 {
				buildBriefFilesRow(r, cardKey+"-files", func() string { return readT().BriefFiles }, det.Files)
			}
			if canPreview {
				intentPath := det.Path
				relLabel := det.RelPath
				if strings.TrimSpace(relLabel) == "" {
					relLabel = reviewdomain.IntentRelPath
				}
				faintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
				link := ui.ButtonBase().Key(cardKey+"-path-link").Style(
					s.Width(s.Fill), s.Padding(theme.Space4, theme.Space6),
					s.Align(s.Center), s.Cursor(controlCursor), s.Background(s.Transparent),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(
							s.Radius(cur.RSM),
							s.Hover(s.Background(cur.CardHover)),
							s.Focused(s.Background(cur.CardHover)),
							s.Pressed(s.Background(cur.Elevated)),
						)
					}),
					theme.HoverOf(r),
				).Label(relLabel)
				link.Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
						ui.Icon(icons.FileText).Style(s.Width(12), s.Height(12), s.TextColor(faintCol), s.NoShrink(true))
						ui.Text(relLabel).Style(
							s.Font("monospace"), s.FontSize(theme.FontLabel),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
						)
						ui.Icon(icons.ArrowUpRight).Style(s.Width(12), s.Height(12), s.TextColor(faintCol), s.NoShrink(true))
					})
				})
				link.OnClick(func() {
					p.openIntentPreview(intentPath)
				})
			}
		})
	})
}

// MatchDeliveryRow 代码审阅插件不自定义后台投递行。
func (p *Plugin) MatchDeliveryRow(_ stateplugins.DeliveryRowReq) bool {
	return false
}

// BuildDeliveryRow 代码审阅插件不自定义后台投递行。
func (p *Plugin) BuildDeliveryRow(_ locales.Messages, _ stateplugins.DeliveryRowReq) {
}

func (p *Plugin) openIntentPreview(intentPath string) {
	clean := filepath.FromSlash(strings.TrimSpace(intentPath))
	if clean == "" || p.app == nil || p.shellHost.OpenFilePreview == nil {
		return
	}
	p.shellHost.OpenFilePreview(clean)
}

func briefStatusText(t uiText, req stateplugins.ToolCardReq) string {
	if req.IsError {
		return t.BriefFailed
	}
	if req.Pending && !req.Done {
		return t.BriefPending
	}
	return t.BriefReady
}

func briefCardVisualMeta(req stateplugins.ToolCardReq) (display.BadgeTone, *ui.SVG, func(theme.Palette) s.Color) {
	if req.IsError {
		return display.BadgeDanger, icons.CircleAlert, func(cur theme.Palette) s.Color { return cur.Danger }
	}
	if req.Pending && !req.Done {
		return display.BadgeInfo, icons.FileSearch, func(cur theme.Palette) s.Color { return cur.Accent }
	}
	return display.BadgeSuccess, icons.FileSearch, func(cur theme.Palette) s.Color { return cur.InkMuted }
}

func briefBadgeColors(cur theme.Palette, tone display.BadgeTone, dot bool) (dotCol, bg, fg s.Color) {
	switch tone {
	case display.BadgeInfo:
		dotCol, bg, fg = cur.Accent, cur.AccentDim, cur.Accent
	case display.BadgeSuccess:
		dotCol, bg, fg = cur.Ok, cur.Ok.Alpha(0.14), cur.Ok
	case display.BadgeWarning:
		dotCol, bg, fg = cur.Warning, cur.Warning.Alpha(0.16), cur.Warning
	case display.BadgeDanger:
		dotCol, bg, fg = cur.Danger, cur.Danger.Alpha(0.14), cur.Danger
	default:
		dotCol, bg, fg = cur.InkFaint, cur.Elevated, cur.InkMuted
	}
	if dot {
		bg, fg = cur.Elevated, cur.Ink
		if tone == display.BadgeNeutral {
			fg = cur.InkMuted
		}
	}
	return dotCol, bg, fg
}

func buildBriefBadge(r ui.Reader[theme.Palette], key string, textFn func() string, tone display.BadgeTone, dot bool) {
	ui.Row().Key(key).Style(
		s.NoShrink(true), s.Padding(theme.Space2, theme.Space8), s.Gap(theme.Space6), s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			_, bg, _ := briefBadgeColors(cur, tone, dot)
			return s.Of(s.Radius(cur.RSM), s.Background(bg))
		}),
	).Children(func() {
		if dot {
			ui.Box().Style(
				s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
				s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color {
					dotCol, _, _ := briefBadgeColors(cur, tone, dot)
					return dotCol
				})),
			)
		}
		ui.Text(textFn).Style(
			s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.SingleLine(true),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				_, _, fg := briefBadgeColors(cur, tone, dot)
				return fg
			})),
		)
	})
}

func buildBriefFieldRow(r ui.Reader[theme.Palette], key string, labelFn func() string, value string) {
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(theme.Space2)).Children(func() {
		ui.Text(labelFn).Style(s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })))
		ui.Text(value).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })))
	})
}

func buildBriefFilesRow(r ui.Reader[theme.Palette], key string, labelFn func() string, files []string) {
	shown := files
	overflow := 0
	if len(shown) > briefCardMaxFilesShown {
		overflow = len(shown) - briefCardMaxFilesShown
		shown = shown[:briefCardMaxFilesShown]
	}
	faintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	chipStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.Radius(cur.RXS), s.Background(cur.Elevated), s.BorderColor(cur.LineSoft))
	})
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
		ui.Text(labelFn).Style(s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.TextColor(faintCol))
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space4), s.Wrap(true)).Children(func() {
			for idx, f := range shown {
				ui.Box().Key(fmt.Sprintf("%s-item-%d", key, idx)).Style(
					s.Padding(theme.Space2, theme.Space6), s.BorderWidth(1), s.NoShrink(true), chipStyle,
				).Children(func() {
					ui.Text(filepath.Base(f)).Style(
						s.Font("monospace"), s.FontSize(theme.FontMicro),
						s.TextColor(mutedCol), s.SingleLine(true),
					)
				})
			}
			if overflow > 0 {
				ui.Box().Key(key+"-more").Style(
					s.Padding(theme.Space2, theme.Space6), s.NoShrink(true),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RXS), s.Background(cur.Elevated)) }),
				).Children(func() {
					ui.Text(fmt.Sprintf("+%d", overflow)).Style(
						s.Font("monospace"), s.FontSize(theme.FontMicro),
						s.TextColor(faintCol), s.SingleLine(true),
					)
				})
			}
		})
	})
}

func parseBriefDetails(req stateplugins.ToolCardReq) reviewdomain.BriefDetails {
	var det reviewdomain.BriefDetails
	if len(req.Details) > 0 && json.Unmarshal(req.Details, &det) == nil {
		if det.FileCount == 0 && len(det.Files) > 0 {
			det.FileCount = len(det.Files)
		}
		if det.RelPath == "" {
			det.RelPath = reviewdomain.IntentRelPath
		}
		return det
	}
	if len(req.Input) > 0 {
		if in, err := reviewdomain.ParseBriefInput(req.Input); err == nil {
			det.Background = in.Background
			det.Decisions = in.Decisions
			det.Implementation = in.Implementation
			det.Files = in.Files
			det.FileCount = len(in.Files)
			det.OutOfScope = in.OutOfScope
			det.Unverified = in.Unverified
			det.Focus = in.Focus
			det.RelPath = reviewdomain.IntentRelPath
		}
	}
	return det
}

func clipRunes(s string, maxRunes int) string {
	trimmed := strings.TrimSpace(s)
	r := []rune(trimmed)
	if len(r) <= maxRunes {
		return trimmed
	}
	return strings.TrimSpace(string(r[:maxRunes])) + "…"
}
