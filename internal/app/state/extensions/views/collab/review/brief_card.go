// brief_card.go 实现 V04 审阅简报原生工具卡片 BuildBrief：
// 1:1 还原 c9e681b7 简洁简报卡（头行图标/标题/状态/文件数/已批准计划徽标/预览钮 + 正文背景/关注点/静态文件胶囊与+N/底部路径预览链接），
// 并在预览失败时显式展示局部错误。
package review

import (
	"encoding/json"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type briefVisualKind uint8

const (
	briefVisualReady briefVisualKind = iota
	briefVisualPending
	briefVisualError
)

type previewErrState struct {
	msg         string
	unavailable bool
}

func (e previewErrState) hasError() bool {
	return e.unavailable || e.msg != ""
}

func (e previewErrState) text(en bool) string {
	if e.unavailable {
		return briefText(en, "当前环境未提供文件预览能力", "File preview is unavailable")
	}
	return e.msg
}

// BuildBrief 渲染 plume.review 的 review_brief 原生工具卡片（V04）。
// 从 v.InitialContext 直接解析 BriefDetails（不依赖旧摘要卡片字段），监听 card.updated 按卡片实体身份增量更新，
// 仅当收到非空落盘路径 path 时展示预览按钮与路径行，点击经 deps.Preview(sessionID, relPath) 触发受控预览并在失败时局部报错。
func BuildBrief(v pluginsurface.View, deps Deps) {
	r := theme.Reader()
	uiCtx := currentUIContext()
	readEn := func() bool { return isEnglishLocale(uiCtx) }

	fallbackSID := firstNonEmpty(v.SessionID, v.OwnerSessionID)
	initState := parseInitialBriefState(v.InitialContext, fallbackSID)
	stateSig := ui.NewSignal(&initState)
	previewErrSig := ui.NewSignal(previewErrState{})

	if v.Subscribe != nil {
		unsub := v.Subscribe(func(topic string, payload json.RawMessage) {
			if topic != cardUpdatedTopic {
				return
			}
			cur := *stateSig.Peek()
			if next, ok := applyBriefCardUpdate(cur, v.SurfaceID, payload); ok {
				stateSig.Set(&next)
			}
		})
		if unsub != nil {
			ui.OnCleanup(unsub)
		}
	}

	cardKey := buildBriefCardKey(v, initState)
	triggerPreview := func(relPath string) {
		target := normalizeSlashPath(relPath)
		if target == "" {
			return
		}
		if deps.Preview == nil {
			previewErrSig.Set(previewErrState{unavailable: true})
			return
		}
		cur := stateSig.Peek()
		sid := firstNonEmpty(cur.sessionID, fallbackSID)
		if err := deps.Preview(sid, target); err != nil {
			errMsg := strings.TrimSpace(err.Error())
			if errMsg == "" {
				previewErrSig.Set(previewErrState{unavailable: true})
				return
			}
			previewErrSig.Set(previewErrState{msg: errMsg})
			return
		}
		previewErrSig.Set(previewErrState{})
	}

	ui.Column().Key(cardKey).Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		buildBriefHeader(r, cardKey, stateSig, readEn, triggerPreview)
		buildBriefBody(r, cardKey, stateSig, previewErrSig, readEn, triggerPreview)
	})
}

func buildBriefCardKey(v pluginsurface.View, st briefCardState) string {
	panePfx := ""
	if pid := strings.TrimSpace(v.PaneID); pid != "" {
		panePfx = pid + "-"
	}
	idSeg := firstNonEmpty(v.SurfaceID, st.callID, st.sessionID, "brief")
	return "review-brief-card-" + panePfx + idSeg
}

func briefVisualOf(st briefCardState) briefVisualKind {
	if st.isError {
		return briefVisualError
	}
	if st.isPending() {
		return briefVisualPending
	}
	return briefVisualReady
}

func briefVisualMeta(kind briefVisualKind) (display.BadgeTone, *ui.SVG, func(theme.Palette) s.Color) {
	switch kind {
	case briefVisualError:
		return display.BadgeDanger, icons.CircleAlert, func(cur theme.Palette) s.Color { return cur.Danger }
	case briefVisualPending:
		return display.BadgeInfo, icons.FileSearch, func(cur theme.Palette) s.Color { return cur.Accent }
	default:
		return display.BadgeSuccess, icons.FileSearch, func(cur theme.Palette) s.Color { return cur.InkMuted }
	}
}

func briefStatusLabel(en bool, st briefCardState) string {
	switch briefVisualOf(st) {
	case briefVisualError:
		return briefText(en, "写入失败", "Failed")
	case briefVisualPending:
		return briefText(en, "正在写入简报…", "Writing brief…")
	default:
		return briefText(en, "已就绪", "Ready")
	}
}

func buildBriefHeader(
	r ui.Reader[theme.Palette],
	cardKey string,
	stateSig *ui.Signal[*briefCardState],
	readEn func() bool,
	triggerPreview func(relPath string),
) {
	ui.Row().Key(cardKey+"-hdr").Style(
		s.Width(s.Fill), s.Padding(theme.Space8, theme.Space12),
		s.Align(s.Center), s.Gap(theme.Space8),
	).Children(func() {
		ui.DynamicOn(func() briefVisualKind {
			return briefVisualOf(*stateSig.Get())
		}, func(kind briefVisualKind) {
			_, leadIcon, iconColFn := briefVisualMeta(kind)
			ui.Box().Key(cardKey+"-lead-icon").Style(
				s.Width(24), s.Height(24), s.BorderWidth(1),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RSM), s.Background(cur.Elevated), s.BorderColor(cur.LineSoft))
				}),
			).Children(func() {
				ui.Icon(leadIcon).Style(s.Width(13.5), s.Height(13.5), s.TextColor(theme.ColorOf(r, iconColFn)))
			})
		})

		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true)).Children(func() {
			ui.Text(func() string { return briefText(readEn(), "审阅简报", "Review Brief") }).Style(
				s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })), s.SingleLine(true),
			)
			ui.DynamicOn(func() briefVisualKind {
				return briefVisualOf(*stateSig.Get())
			}, func(kind briefVisualKind) {
				tone, _, _ := briefVisualMeta(kind)
				display.Badge(display.BadgeSpec{
					Key:  cardKey + "-status",
					Text: func() string { return briefStatusLabel(readEn(), *stateSig.Get()) },
					Tone: tone,
					Dot:  true,
				})
			})
			ui.Show(func() bool { return stateSig.Get().fileCount > 0 }, func() {
				display.Badge(display.BadgeSpec{
					Key:  cardKey + "-files-cnt",
					Text: func() string { return formatFileCount(readEn(), stateSig.Get().fileCount) },
					Tone: display.BadgeNeutral,
				})
			})
			ui.Show(func() bool { return stateSig.Get().hasApprovedPlan }, func() {
				display.Badge(display.BadgeSpec{
					Key:  cardKey + "-plan",
					Text: func() string { return briefText(readEn(), "含已批准计划", "Approved Plan") },
					Tone: display.BadgeInfo,
				})
			})
		})

		ui.Show(func() bool { return stateSig.Get().canPreviewIntent() }, func() {
			action.Button(action.ButtonSpec{
				Key:   cardKey + "-preview",
				Label: func() string { return briefText(readEn(), "预览 intent.md", "Preview intent.md") },
				Tooltip: func() string {
					return briefText(readEn(), "在右侧预览面板打开审阅简报 intent.md", "Open review brief intent.md in the preview panel")
				},
				Icon: icons.Eye,
				Tone: action.ToneOutline,
				Size: action.SizeSM,
				OnClick: func() {
					triggerPreview(stateSig.Peek().effectiveRelPath())
				},
			})
		})
	})
}

func buildBriefBody(
	r ui.Reader[theme.Palette],
	cardKey string,
	stateSig *ui.Signal[*briefCardState],
	previewErrSig *ui.Signal[previewErrState],
	readEn func() bool,
	triggerPreview func(relPath string),
) {
	// 错误态：直接渲染工具错误文本。
	ui.Show(func() bool {
		st := stateSig.Get()
		return st.isError && st.errorText != ""
	}, func() {
		ui.Column().Key(cardKey+"-err").Style(
			s.Width(s.Fill), s.Padding(theme.Space8, theme.Space12),
			s.BorderWidth(1, 0, 0, 0),
			s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			ui.Text(func() string { return stateSig.Get().errorText }).Style(
				s.FontSize(theme.FontCaption), s.LineHeight(1.45),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
			)
		})
	})

	// 正常/进行中态：背景、关注点、静态文件胶囊（4+N）与底部可点击路径预览行。
	ui.Show(func() bool {
		st := stateSig.Get()
		return !st.isError && st.hasBody()
	}, func() {
		ui.Column().Key(cardKey+"-body").Style(
			s.Width(s.Fill), s.Padding(theme.Space8, theme.Space12), s.Gap(theme.Space8),
			s.BorderWidth(1, 0, 0, 0),
			s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			ui.Show(func() bool { return stateSig.Get().background != "" }, func() {
				buildBriefFieldRow(r, cardKey+"-bg",
					func() string { return briefText(readEn(), "背景", "Background") },
					func() string { return clipRunes(stateSig.Get().background, briefCardMaxBgRunes) },
				)
			})

			ui.Show(func() bool { return stateSig.Get().focus != "" }, func() {
				buildBriefFieldRow(r, cardKey+"-focus",
					func() string { return briefText(readEn(), "关注点", "Focus") },
					func() string { return clipRunes(stateSig.Get().focus, briefCardMaxFocusRunes) },
				)
			})

			ui.Show(func() bool { return len(stateSig.Get().files) > 0 }, func() {
				buildBriefFilesSection(r, cardKey+"-files", stateSig, readEn)
			})

			ui.Show(func() bool { return stateSig.Get().canPreviewIntent() }, func() {
				buildBriefPathLink(r, cardKey+"-path-link", stateSig, triggerPreview)
			})
		})
	})

	// 局部预览错误提示：不覆盖卡片主体，便于用户直接看到失败原因并在下次成功预览后自动清除。
	ui.Show(func() bool { return previewErrSig.Get().hasError() }, func() {
		ui.Row().Key(cardKey+"-preview-err").Style(
			s.Width(s.Fill), s.Padding(theme.Space6, theme.Space12), s.Align(s.Center), s.Gap(theme.Space6),
			s.BorderWidth(1, 0, 0, 0),
			s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			ui.Icon(icons.CircleAlert).Style(
				s.Width(12), s.Height(12), s.NoShrink(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
			)
			ui.Text(func() string { return previewErrSig.Get().text(readEn()) }).Style(
				s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.Grow(1), s.MinWidth(0),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
			)
		})
	})
}

func buildBriefFieldRow(r ui.Reader[theme.Palette], key string, labelFn, valueFn func() string) {
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(theme.Space2)).Children(func() {
		ui.Text(labelFn).Style(
			s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
		)
		ui.Text(valueFn).Style(
			s.FontSize(theme.FontCaption), s.LineHeight(1.45),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
		)
	})
}

func buildBriefFilesSection(
	r ui.Reader[theme.Palette],
	key string,
	stateSig *ui.Signal[*briefCardState],
	readEn func() bool,
) {
	faintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	chipStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.Radius(cur.RXS), s.Background(cur.Elevated), s.BorderColor(cur.LineSoft))
	})
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
		ui.Text(func() string { return briefText(readEn(), "涉及文件", "Files") }).Style(
			s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.TextColor(faintCol),
		)
		ui.DynamicOn(func() uint64 {
			return stateSig.Get().rev
		}, func(_ uint64) {
			shown := stateSig.Peek().files
			overflow := 0
			if len(shown) > briefCardMaxFilesShown {
				overflow = len(shown) - briefCardMaxFilesShown
				shown = shown[:briefCardMaxFilesShown]
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space4), s.Wrap(true)).Children(func() {
				for idx, rawFile := range shown {
					ui.Box().Key(fmt.Sprintf("%s-item-%d", key, idx)).Style(
						s.Padding(theme.Space2, theme.Space6), s.BorderWidth(1), s.NoShrink(true), chipStyle,
					).Children(func() {
						ui.Text(fileBaseName(rawFile)).Style(
							s.Font("monospace"), s.FontSize(theme.FontMicro),
							s.TextColor(mutedCol), s.SingleLine(true),
						)
					})
				}
				if overflow > 0 {
					ui.Box().Key(key+"-more").Style(
						s.Padding(theme.Space2, theme.Space6), s.NoShrink(true),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RXS), s.Background(cur.Elevated))
						}),
					).Children(func() {
						ui.Text(fmt.Sprintf("+%d", overflow)).Style(
							s.Font("monospace"), s.FontSize(theme.FontMicro),
							s.TextColor(faintCol), s.SingleLine(true),
						)
					})
				}
			})
		})
	})
}

func buildBriefPathLink(
	r ui.Reader[theme.Palette],
	key string,
	stateSig *ui.Signal[*briefCardState],
	triggerPreview func(relPath string),
) {
	faintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	action.RowSurface(primitive.ClickableBoxSpec{
		Key:     key,
		Label:   func() string { return stateSig.Get().effectiveRelPath() },
		Tone:    primitive.ToneGhost,
		Radius:  primitive.RadiusSM,
		Padding: s.Padding(theme.Space4, theme.Space6),
		ExtraStyle: []s.Attr{
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Focused(s.Background(cur.CardHover))
			}),
		},
		OnClick: func() {
			triggerPreview(stateSig.Peek().effectiveRelPath())
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				ui.Icon(icons.FileText).Style(s.Width(12), s.Height(12), s.TextColor(faintCol), s.NoShrink(true))
				ui.Text(func() string { return stateSig.Get().effectiveRelPath() }).Style(
					s.Font("monospace"), s.FontSize(theme.FontLabel), s.TextColor(mutedCol),
					s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				)
				ui.Icon(icons.ArrowUpRight).Style(s.Width(12), s.Height(12), s.TextColor(faintCol), s.NoShrink(true))
			})
		},
	})
}
