// panel.go 实现 V22 右侧交互预览面板 BuildPanel：
// 1:1 还原 c9e681b7 面板空态、38px 顶栏（标题/参数调优/复制整页/返回对话流）、受控视口挂载、
// 失焦与隐藏态暂停恢复、弹出副窗移交（v.Popout/WindowID/MountSeq）、参数旋钮栏与错误恢复。
package preview

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type panelStageKey struct {
	snapID      string
	viewportGen uint64
	visible     bool
	blurred     bool
	hasViewport bool
	posterBmp   *ui.Bitmap
}

// BuildPanel 渲染右侧或独立副窗中的交互网页预览面板（V22）。
// 面板经 web_surface.{state,sync_mount,tweaks,action} 与插件服务端同步状态，
// 通过 deps.BuildViewport(resourceID) 绘制受控网页视口，失焦或隐藏自动暂停并在恢复后继续渲染。
func BuildPanel(v pluginsurface.View, deps Deps) {
	sid := firstNonEmpty(v.SessionID, v.OwnerSessionID)
	panelKey := buildPanelViewKey(v, sid)
	initResID, initTitle := parsePanelInitContext(v.InitialContext)

	var seedArt *pluginapi.PreviewArtifactView
	if initResID != "" {
		seedArt = &pluginapi.PreviewArtifactView{
			SnapshotID: initResID,
			SessionID:  sid,
			Title:      firstNonEmpty(initTitle, initResID),
			Published:  true,
			InPanel:    true,
		}
	}

	sc := newSurfaceController(v, deps, panelKey, true, seedArt, "", initTitle)
	sc.bindLifecycle()
	buildPanelRoot(sc, panelKey)
}

func buildPanelViewKey(v pluginsurface.View, sid string) string {
	sidSeg := sanitizeKey(sid)
	if v.TabID > 0 {
		return fmt.Sprintf("preview-panel-%d-%s", v.TabID, sidSeg)
	}
	if surf := strings.TrimSpace(v.SurfaceID); surf != "" {
		return "preview-panel-" + sanitizeKey(surf)
	}
	return "preview-panel-" + sidSeg
}

func buildPanelRoot(sc *surfaceController, panelKey string) {
	r := sc.r
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	lineSoft := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })
	shellBg := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })

	hasActiveMemo := ui.NewMemo(func() bool {
		_ = sc.revSig.Get()
		return !sc.returnedToChat && sc.activeArtifact() != nil
	})

	stageMemo := ui.NewMemo(func() panelStageKey {
		_ = sc.revSig.Get()
		art := sc.activeArtifact()
		if art == nil || sc.returnedToChat {
			return panelStageKey{}
		}
		vis := sc.readVisible()
		foc := sc.readFocused()
		blurred := sc.lastState.Blurred || !foc
		hasVP := sc.deps.BuildViewport != nil
		showLive := vis && !blurred && hasVP
		var posterBmp *ui.Bitmap
		if !showLive && sc.deps.Poster != nil {
			posterBmp = sc.deps.Poster(art.SnapshotID)
		}
		return panelStageKey{
			snapID:      art.SnapshotID,
			viewportGen: sc.viewportGen,
			visible:     vis,
			blurred:     blurred,
			hasViewport: hasVP,
			posterBmp:   posterBmp,
		}
	})

	ui.Column().Key(panelKey).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
		s.Background(shellBg), s.Overflow(s.Clip),
	).Children(func() {
		ui.Show(func() bool { return !hasActiveMemo.Get() }, func() {
			sc.buildErrorBar(panelKey + "-empty")
			feedback.EmptyState(feedback.EmptySpec{
				Key:      panelKey + "-empty",
				Icon:     icons.LayoutGrid,
				Title:    locales.PreviewWebPanelTitle,
				Subtitle: locales.PreviewWebPanelDesc,
			})
		})

		ui.Show(hasActiveMemo.Get, func() {
			// 面板顶栏常驻挂载，不因旋钮开关或值变化重建。
			ui.Row().Key(panelKey+"-hdr").Style(
				s.Width(s.Fill), s.Height(38), s.NoShrink(true),
				s.Padding(0, theme.Space10), s.Gap(theme.Space6), s.Align(s.Center),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(lineSoft),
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
						Key:     panelKey + "-tweak",
						Label:   locales.PreviewWebTweakToggle,
						Icon:    icons.Sliders,
						Tone:    action.ToneGhost,
						Size:    action.SizeXS,
						OnClick: sc.toggleTweaks,
					})
				})

				action.IconButton(action.IconSpec{
					Key:        panelKey + "-copy",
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
						sc.sendAction(actionCaptureCopy, "", nil, false)
					},
				})

				action.Button(action.ButtonSpec{
					Key:   panelKey + "-return",
					Label: locales.PreviewWebReturnToChat,
					Tone:  action.ToneOutline,
					Size:  action.SizeXS,
					Disabled: func() bool {
						_ = sc.revSig.Get()
						return sc.busyAction == actionReturnFromPanel
					},
					OnClick: func() {
						sc.sendAction(actionReturnFromPanel, "", nil, false)
					},
				})
			})

			sc.buildErrorBar(panelKey)

			ui.DynamicOn(stageMemo.Get, func(sk panelStageKey) {
				if sk.snapID == "" {
					return
				}
				buildPanelStage(sc, panelKey, sk, inkMuted)
			})

			ui.DynamicOn(func() string {
				_ = sc.revSig.Get()
				art := sc.activeArtifact()
				if art == nil || sc.returnedToChat || !sc.lastState.TweakOpen {
					return ""
				}
				return tweakSchemaKey(art.SnapshotID, art.Tweak)
			}, func(schemaKey string) {
				if schemaKey == "" {
					return
				}
				if art := sc.activeArtifact(); art != nil && art.Tweak != nil {
					sc.buildTweakBar(panelKey+"-"+sanitizeKey(art.SnapshotID), art.SnapshotID, art.Tweak)
				}
			})
		})
	})
}

func buildPanelStage(
	sc *surfaceController,
	panelKey string,
	sk panelStageKey,
	inkMuted func() s.Color,
) {
	seg := sanitizeKey(sk.snapID)
	if sk.visible && !sk.blurred && sk.hasViewport {
		markGesture := sc.observeLiveGesture(sk.snapID)
		wvWidthFn := func() s.Length {
			ws := sc.widthSig.Get()
			if ws.debouncing && ws.effectiveW > 0 {
				return s.Px(ws.effectiveW)
			}
			return s.Fill
		}
		ui.Column().Key(fmt.Sprintf("%s-wv-wrap-%s-%d", panelKey, seg, sk.viewportGen)).Style(
			s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip),
		).Children(func() {
			ui.Column().Key(fmt.Sprintf("%s-wv-%s-%d", panelKey, seg, sk.viewportGen)).Style(
				s.Grow(1), s.MinHeight(0), s.Width(wvWidthFn),
			).ObserveInput(markGesture).Children(func() {
				sc.deps.BuildViewport(sk.snapID)
			})
		})
		return
	}

	ui.Column().Key(panelKey+"-fb-"+seg).Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
		s.Justify(s.Center), s.Align(s.Center), s.Padding(theme.Space20), s.Gap(theme.Space8),
	).Children(func() {
		if sk.posterBmp != nil {
			bmp := sk.posterBmp
			ui.Image(func() ui.ImageSource { return bmp }).Fit(ui.Contain).Style(
				s.MaxWidth(func() s.Length {
					return s.Px(max(sc.readWidth()-32, 240))
				}),
			)
		}
		ui.Text(func() string {
			if sk.blurred {
				return locales.PreviewWebPausedBlur()
			}
			return locales.PreviewWebUnavailable()
		}).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMuted))
	})
}
