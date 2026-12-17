// viewport_popover.go 实现内置浏览器工具栏的零间隔线视口预设/自定义分辨率/缩放浮层，
// 以及锚定在工具栏底部内缘的 2dp 零遮挡渐进式加载进度条（支持 Agent 分步色彩与 ReducedMotion 瞬切）。
package browser

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	vpMenuWidth    float32 = 256
	vpMenuIconSlot float32 = 18
	vpMenuIconSize float32 = 15
	vpInputHeight  float32 = 26

	loadingBarHeight     float32 = 2
	loadingBarRadius     float32 = 1
	loadingBarStartPct   float32 = 14
	loadingBarFastPct    float32 = 78
	loadingBarCreepPct   float32 = 92
	loadingBarReducedPct float32 = 68
	loadingBarFastDur            = 1400 * time.Millisecond
	loadingBarCreepDelay         = 1350 * time.Millisecond
	loadingBarCreepDur           = 3800 * time.Millisecond
	loadingBarStepDur            = 260 * time.Millisecond
	loadingBarFinishDur          = 180 * time.Millisecond
	loadingBarFadeDelay          = 160 * time.Millisecond
	loadingBarFadeInDur          = 120 * time.Millisecond
	loadingBarFadeOutDur         = 220 * time.Millisecond
)

// browserAgentColor 从当前主题色板中按确定性色槽取柔和语义色（零硬编码 hex，明暗主题自动适配）。
func browserAgentColor(cur theme.Palette, idx int) s.Color {
	palette := [6]s.Color{
		cur.Accent,
		cur.Violet,
		cur.Ok,
		cur.Warning,
		cur.Chart5,
		cur.Chart2,
	}
	if idx < 0 {
		idx = -idx
	}
	return palette[idx%len(palette)]
}

// splitViewportPresetTitle 从本地化词条（如「桌面 1280×800」或「Desktop 1280×800」）剥离尾部分辨率，
// 使左侧名称保持精炼，右侧分辨率统一交由 MenuItem.TrailingText 垂直右对齐展示。
func splitViewportPresetTitle(raw, dims string) string {
	trimmed := strings.TrimSpace(raw)
	if dims != "" && strings.HasSuffix(trimmed, dims) {
		if base := strings.TrimSpace(strings.TrimSuffix(trimmed, dims)); base != "" {
			return base
		}
	}
	return trimmed
}

func (st *browserPanelState) buildViewportPopover(
	compactMemo *ui.Memo[bool],
	stateMemo *ui.Memo[*browserPanelSnap],
) {
	r := st.r
	ink := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	iconCol := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Icon })
	accentCol := panelColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	anchor := st.viewportAnchor
	if compactMemo != nil && compactMemo.Peek() && st.moreAnchor.Valid() {
		anchor = st.moreAnchor
	}

	// 因为原生视图架构已移除旧壳 PanelConsumesEscape，此处保持 HandleEscape=false，
	// 交由 overlay.Popover 默认注册 OverlayShortcut(KeyEscape) 消费 Esc 并与 OnPressOutside 共享 closeOnce。
	overlay.Popover(overlay.PopoverSpec{
		Key:       st.kp + "-vp-popover",
		Anchor:    anchor,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignEnd,
		Width:     vpMenuWidth,
		Label:     locales.BrowserViewportLabel,
		OnClose: func() {
			st.viewportMenuOpen = false
			st.bumpOverlay()
		},
		Body: func(_ ui.Element) {
			curM := panelLocNow()
			presets := []struct {
				preset string
				icon   *ui.SVG
				title  string
				dims   string
			}{
				{panelViewportResponsive, icons.Maximize2, curM.BrowserViewportResponsive(), ""},
				{panelViewportDesktop, icons.Monitor, splitViewportPresetTitle(curM.BrowserViewportDesktop(), "1280×800"), "1280×800"},
				{panelViewportTablet, icons.Tablet, splitViewportPresetTitle(curM.BrowserViewportTablet(), "768×1024"), "768×1024"},
				{panelViewportMobile, icons.Smartphone, splitViewportPresetTitle(curM.BrowserViewportMobile(), "390×844"), "390×844"},
			}
			for _, item := range presets {
				pr := item.preset
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:              st.kp + "-vp-" + pr,
					Icon:             item.icon,
					IconSize:         vpMenuIconSize,
					IconSlotWidth:    vpMenuIconSlot,
					Title:            item.title,
					TrailingText:     item.dims,
					ReserveCheckSlot: true,
					Selected:         func() bool { return stateMemo.Get().curVP.Preset == pr },
					OnClick: func() {
						if snap := stateMemo.Peek(); snap.activeTab != nil {
							st.applyViewport(pluginapi.BrowserViewportSpec{
								Preset: pr,
								Zoom:   snap.curVP.Zoom,
							})
						}
						st.viewportMenuOpen = false
						st.bumpOverlay()
					},
				})
			}

			applyCustom := func() {
				w, wErr := strconv.Atoi(strings.TrimSpace(st.vpCustomWSig.Peek()))
				h, hErr := strconv.Atoi(strings.TrimSpace(st.vpCustomHSig.Peek()))
				if wErr != nil || hErr != nil || w <= 0 || h <= 0 {
					return
				}
				snap := stateMemo.Peek()
				if snap.activeTab == nil {
					return
				}
				norm := panelNormalizeViewport(pluginapi.BrowserViewportSpec{
					Preset: panelViewportCustom,
					Width:  w,
					Height: h,
					Zoom:   snap.curVP.Zoom,
				})
				st.vpCustomWSig.Set(strconv.Itoa(norm.Width))
				st.vpCustomHSig.Set(strconv.Itoa(norm.Height))
				st.applyViewport(norm)
				st.viewportMenuOpen = false
				st.bumpOverlay()
			}
			isCustomFn := func() bool { return stateMemo.Get().curVP.Preset == panelViewportCustom }

			// 自定义尺寸区：采用柔和微表面容器替代生硬间隔线，左图标槽与右勾选槽均严格对齐预设菜单列。
			ui.Column().Key(st.kp+"-vp-custom-box").Style(
				s.Width(s.Fill),
				s.Margin(theme.Space6, 0, 0, 0),
				s.Padding(theme.Space6, theme.Space8, theme.Space8, theme.Space8),
				s.Gap(theme.Space6),
				s.Radius(overlay.PopoverRowRadius()),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Background(cur.CardHover.Alpha(0.58))
				}),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
					ui.Box().Style(s.Width(vpMenuIconSlot), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Icon(icons.Sliders).Style(
							s.Width(vpMenuIconSize), s.Height(vpMenuIconSize),
							s.TextColor(func() s.Color {
								if isCustomFn() {
									return ink()
								}
								return iconCol()
							}),
						)
					})
					ui.Text(panelLocFn(locales.Messages.BrowserViewportCustom)).Style(
						s.FontSize(theme.FontTitle), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
						s.FontWeight(func() s.Weight {
							if isCustomFn() {
								return theme.WeightMedium
							}
							return theme.WeightRegular
						}),
						s.TextColor(func() s.Color {
							if isCustomFn() {
								return ink()
							}
							return inkMuted()
						}),
					)
					ui.Text(func() string {
						vp := stateMemo.Get().curVP
						if vp.Preset == panelViewportCustom && vp.Width > 0 && vp.Height > 0 {
							return fmt.Sprintf("%d×%d", vp.Width, vp.Height)
						}
						return ""
					}).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true))
					ui.Box().Style(
						s.Width(overlay.MenuCheckSlotWidth), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
					).Children(func() {
						ui.Show(isCustomFn, func() {
							ui.Icon(icons.Check).Style(s.Width(13.5), s.Height(13.5), s.TextColor(accentCol))
						})
					})
				})

				softDimFieldStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.Radius(cur.RSM),
						s.Background(cur.Shell),
						s.BorderWidth(0.5),
						s.BorderColor(cur.LineSoft.Alpha(0.45)),
						s.Hover(s.BorderColor(cur.InkFaint.Alpha(0.45))),
						s.FocusWithin(s.BorderWidth(1), s.BorderColor(cur.Accent.Alpha(0.75))),
					)
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
					ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
						box, in := form.TextField(form.TextFieldSpec{
							BoxKey:      st.kp + "-vp-w-box",
							InputKey:    st.kp + "-vp-w-in",
							Value:       st.vpCustomWSig,
							Label:       func() string { return "W" },
							Placeholder: func() string { return "1280" },
							Height:      vpInputHeight,
							FontSize:    theme.FontCaption,
							PadX:        theme.Space6,
							BorderWidth: 0.5,
							CardBg:      true,
							FocusAccent: true,
							OnTextKey: func(k ui.TextKey) bool {
								if k.Key == ui.KeyEnter {
									applyCustom()
									return true
								}
								return false
							},
						})
						box.Style(softDimFieldStyle)
						in.Style(s.TextAlign(s.Center), s.Font("monospace"))
					})
					ui.Text("×").Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.NoShrink(true))
					ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
						box, in := form.TextField(form.TextFieldSpec{
							BoxKey:      st.kp + "-vp-h-box",
							InputKey:    st.kp + "-vp-h-in",
							Value:       st.vpCustomHSig,
							Label:       func() string { return "H" },
							Placeholder: func() string { return "800" },
							Height:      vpInputHeight,
							FontSize:    theme.FontCaption,
							PadX:        theme.Space6,
							BorderWidth: 0.5,
							CardBg:      true,
							FocusAccent: true,
							OnTextKey: func(k ui.TextKey) bool {
								if k.Key == ui.KeyEnter {
									applyCustom()
									return true
								}
								return false
							},
						})
						box.Style(softDimFieldStyle)
						in.Style(s.TextAlign(s.Center), s.Font("monospace"))
					})
					primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:        st.kp + "-vp-apply",
						Label:      panelLocFn(locales.Messages.BrowserViewportApply),
						Tooltip:    panelLocFn(locales.Messages.BrowserViewportApply),
						Tone:       primitive.ToneBare,
						Radius:     primitive.RadiusBtn,
						Width:      vpInputHeight,
						Height:     vpInputHeight,
						ShrinkZero: true,
						ExtraStyle: []s.Attr{
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								return s.Of(
									s.Radius(cur.RSM),
									s.Background(cur.Shell),
									s.BorderWidth(0.5),
									s.BorderColor(cur.LineSoft.Alpha(0.50)),
									s.TextColor(cur.InkMuted),
									theme.HoverAttr(cur.Animating),
									s.Hover(s.Background(cur.Accent.Alpha(0.18)), s.BorderColor(cur.Accent.Alpha(0.42)), s.TextColor(cur.Accent)),
									s.Pressed(s.Background(cur.Accent.Alpha(0.26)), s.TextColor(cur.Accent)),
								)
							}),
						},
						OnClick: applyCustom,
						Children: func(primitive.InteractiveState) {
							ui.Icon(icons.Check).Style(s.Width(13.5), s.Height(13.5))
						},
					})
				})
			})

			// 缩放控制行：左侧图标与文案严格对齐预设列，右侧柔和胶囊步进组且支持点击百分比一键重置 100%。
			ui.Row().Key(st.kp+"-zoom-row").Style(
				s.Width(s.Fill),
				s.Margin(theme.Space6, 0, 0, 0),
				s.Padding(theme.Space4, theme.Space8),
				s.Align(s.Center),
				s.Gap(theme.Space8),
			).Children(func() {
				ui.Box().Style(s.Width(vpMenuIconSlot), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Icon(icons.ZoomIn).Style(s.Width(vpMenuIconSize), s.Height(vpMenuIconSize), s.TextColor(iconCol))
				})
				ui.Text(panelLocFn(locales.Messages.BrowserZoomLabel)).Style(
					s.FontSize(theme.FontTitle), s.TextColor(ink), s.Grow(1), s.MinWidth(0), s.SingleLine(true),
				)
				setZoom := func(next float64) {
					if snap := stateMemo.Peek(); snap.activeTab != nil {
						st.applyViewport(pluginapi.BrowserViewportSpec{
							Preset: snap.curVP.Preset,
							Width:  snap.curVP.Width,
							Height: snap.curVP.Height,
							Zoom:   next,
						})
					}
				}
				updateZoom := func(delta float64) {
					if snap := stateMemo.Peek(); snap.activeTab != nil {
						setZoom(snap.curVP.Zoom + delta)
					}
				}
				// 缩放加减采用稳重静态图标，避免 Plus 悬停 90° 旋转动画在中间帧被误看成斜叉 ×。
				ui.Row().Key(st.kp+"-zoom-stepper").Style(
					s.Height(vpInputHeight), s.Padding(2, 2), s.Align(s.Center), s.Gap(2), s.NoShrink(true),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RPill), s.Background(cur.CardHover.Alpha(0.75)))
					}),
				).Children(func() {
					primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:        st.kp + "-zoom-out",
						Label:      func() string { return "-" },
						Tone:       primitive.ToneGhost,
						Radius:     primitive.RadiusPill,
						Width:      22,
						Height:     22,
						ShrinkZero: true,
						OnClick:    func() { updateZoom(-0.1) },
						Children: func(ist primitive.InteractiveState) {
							ui.Icon(icons.Minus).Style(s.Width(12), s.Height(12), s.TextColor(ist.Fg))
						},
					})
					primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:        st.kp + "-zoom-reset",
						Label:      func() string { return panelLocNow().BrowserZoomLabel() + " " + panelZoomPercent(stateMemo.Get().curVP) },
						Tooltip:    func() string { return panelLocNow().BrowserZoomLabel() + " 100%" },
						Tone:       primitive.ToneGhost,
						Radius:     primitive.RadiusPill,
						Height:     22,
						Padding:    s.Padding(0, theme.Space6),
						ShrinkZero: true,
						ExtraStyle: []s.Attr{s.MinWidth(44)},
						OnClick:    func() { setZoom(1.0) },
						Children: func(primitive.InteractiveState) {
							ui.Text(func() string {
								return panelZoomPercent(stateMemo.Get().curVP)
							}).Style(
								s.FontSize(theme.FontCaption),
								s.FontWeight(theme.WeightMedium),
								s.Font("monospace"),
								s.SingleLine(true),
								s.TextColor(func() s.Color {
									if math.Abs(stateMemo.Get().curVP.Zoom-1.0) > 0.005 {
										return accentCol()
									}
									return ink()
								}),
							)
						},
					})
					primitive.ClickableBox(primitive.ClickableBoxSpec{
						Key:        st.kp + "-zoom-in",
						Label:      func() string { return "+" },
						Tone:       primitive.ToneGhost,
						Radius:     primitive.RadiusPill,
						Width:      22,
						Height:     22,
						ShrinkZero: true,
						OnClick:    func() { updateZoom(0.1) },
						Children: func(ist primitive.InteractiveState) {
							ui.Icon(icons.Plus).Style(s.Width(12), s.Height(12), s.TextColor(ist.Fg))
						},
					})
				})
			})
		},
	})
}

type toolbarLoadingState struct {
	active      bool
	tabID       string
	agentLocked bool
	colorIndex  int
	stepIndex   int
	stepTotal   int
}

func sampleToolbarLoadingState(snap *browserPanelSnap, shown bool) toolbarLoadingState {
	if snap == nil || snap.activeTab == nil {
		return toolbarLoadingState{}
	}
	active := snap.loading || snap.creating || (!snap.loaded && shown) ||
		(snap.activeTabLock.Locked && snap.activeTabLock.Phase == "acting")
	if !active {
		return toolbarLoadingState{tabID: snap.activeTab.ID}
	}
	return toolbarLoadingState{
		active:      true,
		tabID:       snap.activeTab.ID,
		agentLocked: snap.activeTabLock.Locked,
		colorIndex:  snap.activeTabLock.ColorIndex,
		stepIndex:   snap.activeTabLock.StepIndex,
		stepTotal:   snap.activeTabLock.StepTotal,
	}
}

func agentLoadingTargetPct(stepIndex, stepTotal int) float32 {
	if stepTotal <= 0 {
		return loadingBarReducedPct
	}
	ratio := float32(stepIndex) / float32(stepTotal)
	return min(float32(88), max(float32(26), 24+62*ratio))
}

// buildToolbarLoadingBar 在浏览器工具栏容器底部内缘绝对定位渲染 2dp 进度条，与原生 WKWebView 零像素重叠。
func (st *browserPanelState) buildToolbarLoadingBar(stateMemo *ui.Memo[*browserPanelSnap]) {
	r, c := st.r, st.ctx
	reducedFn := theme.ReducedOf(r)
	loadMemo := ui.NewMemo(func() toolbarLoadingState {
		return sampleToolbarLoadingState(stateMemo.Get(), panelReadShown(st.view))
	})

	initSt := ui.Untrack(loadMemo.Get)
	initReduced := ui.Untrack(reducedFn)
	initPct := float32(0)
	initOp := float32(0)
	if initSt.active {
		initOp = 1
		if initSt.agentLocked && initSt.stepTotal > 0 {
			initPct = agentLoadingTargetPct(initSt.stepIndex, initSt.stepTotal)
		} else if initReduced {
			initPct = loadingBarReducedPct
		} else {
			initPct = loadingBarStartPct
		}
	}

	pctAnim := ui.NewAnimated(initPct, ui.Animation{Duration: loadingBarFastDur, Ease: theme.EasePlumeOut})
	opAnim := ui.NewAnimated(initOp, ui.Animation{Duration: loadingBarFadeOutDur, Ease: theme.EasePlumeOut, NonMotion: true})

	lastLocked := initSt.agentLocked
	lastColorIdx := initSt.colorIndex

	var cancelCreep, cancelHide func()
	stopTimers := func() {
		if cancelCreep != nil {
			cancelCreep()
			cancelCreep = nil
		}
		if cancelHide != nil {
			cancelHide()
			cancelHide = nil
		}
	}
	ui.OnCleanup(stopTimers)

	startLoadingMotion := func(ls toolbarLoadingState, restart bool) {
		stopTimers()
		lastLocked = ls.agentLocked
		lastColorIdx = ls.colorIndex
		reduced := ui.Untrack(reducedFn)

		if ls.agentLocked && ls.stepTotal > 0 {
			target := agentLoadingTargetPct(ls.stepIndex, ls.stepTotal)
			if restart && !reduced {
				pctAnim.Jump(min(target, loadingBarStartPct))
			}
			theme.JumpOrAnimate(opAnim, 1, ui.Animation{Duration: loadingBarFadeInDur, Ease: theme.EasePlumeOut, NonMotion: true}, reduced)
			theme.JumpOrAnimate(pctAnim, target, ui.Animation{Duration: loadingBarStepDur, Ease: theme.EasePlumeOut}, reduced)
			return
		}

		if reduced {
			opAnim.Jump(1)
			pctAnim.Jump(loadingBarReducedPct)
			return
		}
		if restart {
			pctAnim.Jump(loadingBarStartPct)
		}
		theme.JumpOrAnimate(opAnim, 1, ui.Animation{Duration: loadingBarFadeInDur, Ease: theme.EasePlumeOut, NonMotion: true}, false)
		theme.JumpOrAnimate(pctAnim, loadingBarFastPct, ui.Animation{Duration: loadingBarFastDur, Ease: theme.EasePlumeOut}, false)
		if c == nil {
			return
		}
		tabID := ls.tabID
		cancelCreep = c.After(loadingBarCreepDelay, func() {
			cancelCreep = nil
			cur := ui.Untrack(loadMemo.Get)
			if !cur.active || cur.tabID != tabID || (cur.agentLocked && cur.stepTotal > 0) {
				return
			}
			theme.JumpOrAnimate(pctAnim, loadingBarCreepPct, ui.Animation{Duration: loadingBarCreepDur, Ease: theme.EasePlumeOut}, ui.Untrack(reducedFn))
		})
	}

	if initSt.active && !initReduced && !(initSt.agentLocked && initSt.stepTotal > 0) && c != nil {
		c.Post(func() {
			cur := ui.Untrack(loadMemo.Get)
			if cur.active {
				startLoadingMotion(cur, false)
			}
		})
	}

	firstWatch := true
	ui.Watch(loadMemo.Get, func(cur, prev toolbarLoadingState) {
		if firstWatch {
			firstWatch = false
			return
		}
		if cur.active {
			restart := !prev.active || cur.tabID != prev.tabID
			startLoadingMotion(cur, restart)
			return
		}
		stopTimers()
		reduced := ui.Untrack(reducedFn)
		if reduced || c == nil {
			opAnim.Jump(0)
			pctAnim.Jump(0)
			return
		}
		theme.JumpOrAnimate(pctAnim, 100, ui.Animation{Duration: loadingBarFinishDur, Ease: theme.EasePlumeOut}, false)
		cancelHide = c.After(loadingBarFadeDelay, func() {
			cancelHide = nil
			if ui.Untrack(loadMemo.Get).active {
				return
			}
			theme.JumpOrAnimate(opAnim, 0, ui.Animation{Duration: loadingBarFadeOutDur, Ease: theme.EasePlumeOut, NonMotion: true}, ui.Untrack(reducedFn))
		})
	})

	ui.Show(func() bool {
		return opAnim.Get() > 0.01 && pctAnim.Get() > 0.5
	}, func() {
		ui.Row().Key(st.kp+"-loading").Style(
			s.Position(s.Absolute), s.Bottom(0), s.Left(0),
			s.Height(loadingBarHeight), s.Radius(loadingBarRadius), s.ZIndex(12),
			s.Width(func() s.Length { return s.Percent(pctAnim.Get()) }),
			s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				ls := loadMemo.Get()
				locked, colorIdx := lastLocked, lastColorIdx
				if ls.active {
					locked, colorIdx = ls.agentLocked, ls.colorIndex
				}
				base := cur.Accent
				if locked {
					base = browserAgentColor(cur, colorIdx)
				}
				return base.Alpha(0.92 * opAnim.Get())
			})),
		).IgnoreInput(true)
	})
}
