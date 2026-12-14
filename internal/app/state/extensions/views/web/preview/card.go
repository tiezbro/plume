// card.go 实现 V21 交互网页对话流工具卡片 BuildCard：
// 1:1 还原 c9e681b7 四态（流式无脚本静态草稿、离屏预检诊断卡、异常回退摘要卡、已发布交互卡），
// 覆盖静帧海报居中展示、右下角激活胶囊、点击激活与真手势分离、移入右侧面板释放原挂载、宽度自适应与防抖及错态恢复。
package preview

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type cardStageKey struct {
	snapID       string
	viewportGen  uint64
	movedToPanel bool
	blurred      bool
	visible      bool
	activeInChat bool
	hasViewport  bool
	posterBmp    *ui.Bitmap
	cardH        float32
}

// BuildCard 渲染对话流内 plume.preview 工具卡片视图（V21）。
// 流式草稿阶段（pending && !done）严禁挂载任何网页视口实例或发起 RPC；
// 已发布阶段以静帧海报与点击激活承载，移入右侧面板后立即卸载本卡片视口挂载，失焦自动暂停并在复焦后恢复。
func BuildCard(v pluginsurface.View, deps Deps) {
	initCtx := parseCardInitContext(v.InitialContext)
	paneSeg := sanitizeKey(firstNonEmpty(v.PaneID, initCtx.PaneID, "main"))
	idSeg := sanitizeKey(firstNonEmpty(initCtx.CallID, v.SurfaceID, initCtx.Details.SnapshotID))
	cardKey := "preview-card-" + paneSeg + "-" + idSeg

	// 1. 流式参数生成期：仅渲染无脚本静态草稿，严禁触发 deps.BuildViewport 或任何 web_surface RPC。
	if initCtx.Pending && !initCtx.Done {
		buildStreamingDraftCard(cardKey, initCtx)
		return
	}

	// 2. 离屏预检（check=true）诊断卡：只呈现通过/失败徽标与最多 4 条诊断错误，不挂载网页视口。
	if initCtx.Details.Check {
		buildCheckDiagnosticCard(cardKey, initCtx)
		return
	}

	// 3. 缺少有效快照 ID 或工具调用失败且未发布：呈现克制摘要/错误回退卡片。
	snapID := strings.TrimSpace(initCtx.Details.SnapshotID)
	if !pluginapi.IsValidWebPreviewSnapshotID(snapID) || (initCtx.IsError && !initCtx.Details.Published) {
		buildFallbackSummaryCard(
			cardKey,
			initCtx.Details.Title,
			firstNonEmpty(initCtx.Summary, initCtx.Result),
			initCtx.IsError,
		)
		return
	}

	// 4. 已发布交互网页卡片。
	seedArt := pluginapi.PreviewArtifactView{
		SnapshotID:     snapID,
		SessionID:      firstNonEmpty(v.SessionID, v.OwnerSessionID, initCtx.SessionID),
		Title:          firstNonEmpty(initCtx.Details.Title, snapID),
		SourceKind:     initCtx.Details.SourceKind,
		Height:         initCtx.Details.Height,
		CheckedOK:      initCtx.Details.CheckedOK,
		Published:      initCtx.Details.Published || !initCtx.IsError,
		PosterMediaRef: initCtx.Details.ScreenshotRef,
	}
	sc := newSurfaceController(v, deps, cardKey, false, &seedArt, snapID, seedArt.Title)
	sc.bindLifecycle()
	buildPublishedCard(sc, cardKey, snapID)
}

func buildStreamingDraftCard(cardKey string, initCtx cardInitContext) {
	r := theme.Reader()
	raw := strings.TrimSpace(initCtx.Partial)
	if raw == "" {
		raw = strings.TrimSpace(string(initCtx.Input))
	}
	title := extractPartialJSONString(raw, "title")
	htmlFrag := extractPartialJSONString(raw, "html")
	if htmlFrag == "" {
		htmlFrag = raw
	}
	safeText := stripScriptsForDraft(htmlFrag, 320)

	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })

	ui.Column().Key(cardKey+"-draft").Style(
		s.Width(s.Fill), s.Padding(theme.Space12), s.Gap(theme.Space8),
		s.BorderWidth(1), cardChromeAttr(r),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			ui.Icon(icons.LayoutGrid).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(accent))
			ui.Text(func() string {
				if title != "" {
					return title
				}
				return locales.PreviewWebPanelTitle()
			}).Style(
				s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium),
				s.TextColor(ink), s.Grow(1), s.MinWidth(0),
			)
			display.Badge(display.BadgeSpec{
				Key:  cardKey + "-draft-badge",
				Text: locales.PreviewWebDraftBadge,
				Tone: display.BadgeInfo,
				Dot:  true,
			})
		})
		if safeText != "" {
			ui.Text(safeText).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted))
		}
	})
}

func buildCheckDiagnosticCard(cardKey string, initCtx cardInitContext) {
	r := theme.Reader()
	details := initCtx.Details
	tone := display.BadgeSuccess
	badgeTextFn := locales.PreviewWebCheckPassed
	if !details.CheckedOK || initCtx.IsError {
		tone = display.BadgeDanger
		badgeTextFn = locales.PreviewWebCheckFailed
	}

	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	ui.Column().Key(cardKey+"-check").Style(
		s.Width(s.Fill), s.Padding(theme.Space10, theme.Space12), s.Gap(theme.Space6),
		s.BorderWidth(1), cardChromeAttr(r),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			ui.Icon(icons.LayoutGrid).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(inkMuted))
			title := firstNonEmpty(details.Title, details.SnapshotID)
			ui.Text(func() string {
				if title != "" {
					return title
				}
				return locales.PreviewWebPanelTitle()
			}).Style(
				s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
				s.TextColor(ink), s.Grow(1), s.MinWidth(0),
			)
			display.Badge(display.BadgeSpec{
				Key:  cardKey + "-chk-badge",
				Text: badgeTextFn,
				Tone: tone,
				Dot:  true,
			})
		})
		allErrs := make([]string, 0, len(details.Exceptions)+len(details.ConsoleErrors))
		allErrs = append(allErrs, details.Exceptions...)
		allErrs = append(allErrs, details.ConsoleErrors...)
		for i, errMsg := range allErrs {
			if i >= 4 {
				break
			}
			ui.Text("• "+errMsg).Style(s.FontSize(theme.FontCaption), s.TextColor(danger))
		}
	})
}

func buildFallbackSummaryCard(cardKey, title, summary string, isErr bool) {
	r := theme.Reader()
	trimmedTitle := strings.TrimSpace(title)
	trimmedSummary := strings.TrimSpace(summary)

	ui.Column().Key(cardKey+"-fb").Style(
		s.Width(s.Fill), s.Padding(theme.Space10, theme.Space12), s.Gap(theme.Space4),
		s.BorderWidth(1), cardChromeAttr(r),
	).Children(func() {
		ui.Text(func() string {
			if trimmedTitle != "" {
				return trimmedTitle
			}
			return locales.PreviewWebPanelTitle()
		}).Style(
			s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
		)
		if trimmedSummary != "" {
			ui.Text(trimmedSummary).Style(
				s.FontSize(theme.FontCaption),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
					if isErr {
						return cur.Danger
					}
					return cur.InkMuted
				})),
			)
		}
	})
}

func buildPublishedCard(sc *surfaceController, cardKey, snapID string) {
	r := sc.r
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	lineSoft := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })

	stageMemo := ui.NewMemo(func() cardStageKey {
		_ = sc.revSig.Get()
		vis := sc.readVisible()
		foc := sc.readFocused()
		blurred := sc.lastState.Blurred || !foc
		art := sc.activeArtifact()
		moved := art != nil && art.InPanel
		hasVP := sc.deps.BuildViewport != nil
		showLive := !moved && sc.activeInChat && vis && !blurred && hasVP
		var posterBmp *ui.Bitmap
		if !showLive && !moved && sc.deps.Poster != nil {
			posterBmp = sc.deps.Poster(snapID)
		}
		h := 320
		if art != nil && art.Height > h {
			h = art.Height
		}
		return cardStageKey{
			snapID:       snapID,
			viewportGen:  sc.viewportGen,
			movedToPanel: moved,
			blurred:      blurred,
			visible:      vis,
			activeInChat: sc.activeInChat,
			hasViewport:  hasVP,
			posterBmp:    posterBmp,
			cardH:        min(float32(h), float32(640)),
		}
	})

	ui.Column().Key(cardKey).Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip), cardChromeAttr(r),
	).Children(func() {
		// 卡片顶栏常驻挂载，不因旋钮开关或值变化重建。
		ui.Row().Key(cardKey+"-hdr").Style(
			s.Width(s.Fill), s.Height(36), s.Padding(0, theme.Space10), s.Gap(theme.Space6),
			s.Align(s.Center), s.BorderWidth(0, 0, 1, 0), s.BorderColor(lineSoft),
		).Children(func() {
			ui.Icon(icons.LayoutGrid).Style(s.Width(14), s.Height(14), s.TextColor(accent), s.NoShrink(true))
			ui.Text(func() string {
				_ = sc.revSig.Get()
				if art := sc.activeArtifact(); art != nil && strings.TrimSpace(art.Title) != "" {
					return art.Title
				}
				if sc.fallbackTtl != "" {
					return sc.fallbackTtl
				}
				return locales.PreviewWebPanelTitle()
			}).Style(
				s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
				s.TextColor(ink), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
			)

			ui.Show(func() bool {
				_ = sc.revSig.Get()
				art := sc.activeArtifact()
				return art != nil && art.Tweak != nil && len(art.Tweak.Groups) > 0
			}, func() {
				action.Button(action.ButtonSpec{
					Key:     cardKey + "-tweak-btn",
					Label:   locales.PreviewWebTweakToggle,
					Icon:    icons.Sliders,
					Tone:    action.ToneGhost,
					Size:    action.SizeXS,
					OnClick: sc.toggleTweaks,
				})
			})

			action.IconButton(action.IconSpec{
				Key:        cardKey + "-copy-png",
				Icon:       icons.Copy,
				Label:      locales.PreviewWebCopyFullPage,
				Tooltip:    locales.PreviewWebCopyFullPage,
				Size:       theme.HeightSM,
				IconSize:   13,
				ShrinkZero: true,
				Disabled: func() bool {
					_ = sc.revSig.Get()
					return sc.busyAction == actionCaptureCopy
				},
				OnClick: func() {
					sc.sendAction(actionCaptureCopy, snapID, nil, false)
				},
			})

			action.IconButton(action.IconSpec{
				Key:        cardKey + "-move-panel",
				Icon:       icons.SquareArrowOutUpRight,
				Label:      locales.PreviewWebMoveToPanel,
				Tooltip:    locales.PreviewWebMoveToPanel,
				Size:       theme.HeightSM,
				IconSize:   13,
				ShrinkZero: true,
				Disabled: func() bool {
					_ = sc.revSig.Get()
					return sc.busyAction == actionMoveToPanel
				},
				OnClick: func() {
					sc.sendAction(actionMoveToPanel, snapID, nil, true)
				},
			})
		})

		ui.DynamicOn(stageMemo.Get, func(sk cardStageKey) {
			buildCardStage(sc, cardKey, sk)
		})

		sc.buildErrorBar(cardKey)

		ui.DynamicOn(func() string {
			_ = sc.revSig.Get()
			art := sc.activeArtifact()
			if art == nil || art.InPanel || !sc.lastState.TweakOpen {
				return ""
			}
			return tweakSchemaKey(art.SnapshotID, art.Tweak)
		}, func(schemaKey string) {
			if schemaKey == "" {
				return
			}
			if art := sc.activeArtifact(); art != nil && art.Tweak != nil {
				sc.buildTweakBar(cardKey, art.SnapshotID, art.Tweak)
			}
		})
	})
}

func buildCardStage(sc *surfaceController, cardKey string, sk cardStageKey) {
	r := sc.r
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	sidebarBg := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Sidebar })

	if sk.movedToPanel {
		ui.Row().Key(cardKey+"-moved").Style(
			s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space10),
			s.Align(s.Center), s.Background(sidebarBg),
		).Children(func() {
			ui.Icon(icons.Columns).Style(s.Width(16), s.Height(16), s.TextColor(accent), s.NoShrink(true))
			ui.Text(locales.PreviewWebMovedToPanelNotice).Style(
				s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.Grow(1), s.MinWidth(0),
			)
			action.Button(action.ButtonSpec{
				Key:   cardKey + "-return",
				Label: locales.PreviewWebReturnToChat,
				Tone:  action.ToneOutline,
				Size:  action.SizeXS,
				Disabled: func() bool {
					_ = sc.revSig.Get()
					return sc.busyAction == actionReturnFromPanel
				},
				OnClick: func() {
					sc.sendAction(actionReturnFromPanel, sk.snapID, nil, false)
				},
			})
		})
		return
	}

	if sk.activeInChat && sk.visible && !sk.blurred && sk.hasViewport {
		markGesture := sc.observeLiveGesture(sk.snapID)
		wvWidthFn := func() s.Length {
			ws := sc.widthSig.Get()
			if ws.debouncing && ws.effectiveW > 0 {
				return s.Px(ws.effectiveW)
			}
			return s.Fill
		}
		ui.Column().Key(fmt.Sprintf("%s-wv-wrap-%d", cardKey, sk.viewportGen)).Style(
			s.Width(s.Fill), s.Height(sk.cardH), s.Overflow(s.Clip),
		).Children(func() {
			ui.Column().Key(fmt.Sprintf("%s-wv-%d", cardKey, sk.viewportGen)).Style(
				s.Width(wvWidthFn), s.Height(sk.cardH),
			).ObserveInput(markGesture).Children(func() {
				sc.deps.BuildViewport(sk.snapID)
			})
		})
		return
	}

	// 未激活、窗口失焦或视口不可用：有静帧海报时全幅居中铺底、右下角叠放轻量悬浮激活胶囊。
	// 点击静帧仅发 web_surface.action("activate")，绝不提前调用 deps.MarkGesture 授予页面发送权限。
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        cardKey + "-poster",
		Label:      locales.PreviewWebClickToActivate,
		Tone:       primitive.ToneBare,
		FillWidth:  true,
		Height:     min(sk.cardH, 300),
		Justify:    s.Center,
		Align:      s.Center,
		ExtraStyle: []s.Attr{s.Overflow(s.Clip), s.Background(sidebarBg), theme.HoverOf(r)},
		OnClick: func() {
			sc.sendAction(actionActivate, sk.snapID, nil, false)
		},
		Children: func(st primitive.InteractiveState) {
			if sk.posterBmp != nil {
				bmp := sk.posterBmp
				ui.Image(func() ui.ImageSource { return bmp }).Fit(ui.Contain).Style(
					s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0), s.ZIndex(-1),
				).IgnoreInput(true)
			}
			labelFn := func() string {
				if sk.blurred && sk.activeInChat {
					return locales.PreviewWebPausedBlur()
				}
				if !sk.hasViewport {
					return locales.PreviewWebUnavailable()
				}
				return locales.PreviewWebClickToActivate()
			}
			pillAttrs := []s.Attr{
				s.ZIndex(1), s.Align(s.Center), s.Gap(theme.Space6),
				s.Padding(theme.Space4, theme.Space10), s.BorderWidth(1),
				s.Dynamic(func() s.Attr {
					cur := r.Get()
					bg := cur.Card.Alpha(0.84)
					if st.Hovered() {
						bg = cur.Card.Alpha(0.96)
					}
					return s.Of(
						s.Radius(min(cur.RPill, float32(14))),
						s.BorderColor(cur.LineSoft),
						s.Background(bg),
						theme.HoverAttr(cur.Animating),
					)
				}),
			}
			if sk.posterBmp != nil {
				pillAttrs = append(pillAttrs, s.Position(s.Absolute), s.Right(10), s.Bottom(10))
			}
			ui.Row().Key(cardKey + "-poster-badge").Style(pillAttrs...).IgnoreInput(true).Children(func() {
				ui.Icon(icons.Play).Style(s.Width(12), s.Height(12), s.TextColor(accent), s.NoShrink(true))
				ui.Text(labelFn).Style(
					s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium),
					s.TextColor(ink), s.SingleLine(true),
				)
			})
		},
	})
}
