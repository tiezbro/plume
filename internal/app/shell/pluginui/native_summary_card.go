// native_summary_card.go 实现内置注册的通用 (UISlotToolCard, NativeViewSummaryCard) 宿主原生 MyGo 卡片渲染器，
// 零 PluginID 硬编码，完整遵循 theme.Reader() 明暗色板绑定、ui.publish 实时增量更新与受控动作派发契约。
package pluginui

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const summaryCardMaxItemsShown = 6

func renderNativeSummaryCard(nvCtx NativeViewContext) {
	r := theme.Reader()
	cardKey := "native-summary-" + sanitizeSurfaceSegment(nvCtx.SurfaceID)
	if pid := strings.TrimSpace(nvCtx.PaneID); pid != "" {
		cardKey = sanitizeSurfaceSegment(pid) + "-" + cardKey
	}

	var initSeq uint64
	if nvCtx.Manager != nil {
		initSeq = nvCtx.Manager.NativeViewPayloadSeq(nvCtx.SurfaceID)
	}
	payloadSeq := ui.NewSignal(initSeq)
	if nvCtx.Manager != nil {
		mgr := nvCtx.Manager
		sid := nvCtx.SurfaceID
		ui.OnCleanup(mgr.watchUI(ui.Current(), func() {
			// 仅当当前表面自身的实时载荷序号递增时才更新本地信号，零分配跳过其他卡片推送。
			if seq := mgr.NativeViewPayloadSeq(sid); seq != 0 && seq != payloadSeq.Peek() {
				payloadSeq.Set(seq)
			}
		}))
	}

	openSig := ui.NewSignal(false)
	snapMemo := ui.NewMemoFunc(func() summaryCardData {
		_ = payloadSeq.Get()
		return resolveSummaryCardData(nvCtx)
	}, summaryCardEqual)

	ui.Column().Key(cardKey).Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		buildSummaryCardHeader(r, cardKey, nvCtx, snapMemo, openSig)
		buildSummaryCardBody(r, cardKey, nvCtx, snapMemo, openSig, payloadSeq)
	})
}

func buildSummaryCardHeader(
	r ui.Reader[theme.Palette],
	cardKey string,
	nvCtx NativeViewContext,
	snapMemo ui.Reader[summaryCardData],
	openSig *ui.Signal[bool],
) {
	canExpand := func() bool { return strings.TrimSpace(snapMemo.Get().Body) != "" }
	ui.Row().Key(cardKey+"-hdr").Style(
		s.Width(s.Fill), s.MinHeight(32), s.Padding(theme.Space4, theme.Space8),
		s.Align(s.Center), s.Gap(theme.Space6),
	).Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:       cardKey + "-toggle",
			Label:     func() string { return snapMemo.Get().Title },
			Tone:      primitive.ToneGhost,
			Radius:    primitive.RadiusSM,
			MinHeight: theme.HeightXS,
			Padding:   s.Padding(theme.Space2, theme.Space4),
			Align:     s.Center,
			Expanded:  openSig.Get,
			Disabled:  func() bool { return !canExpand() },
			ExtraStyle: []s.Attr{
				s.Grow(1),
				s.MinWidth(0),
			},
			OnClick: func() {
				if strings.TrimSpace(snapMemo.Peek().Body) != "" {
					openSig.Set(!openSig.Peek())
				}
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
					ui.Show(canExpand, func() {
						ui.DynamicOn(openSig.Get, func(open bool) {
							chev := icons.Chevron
							if open {
								chev = icons.ChevronDown
							}
							ui.Icon(chev).Key(cardKey+"-chev").Style(
								s.Width(12), s.Height(12), s.NoShrink(true),
								s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
							)
						})
					})

					ui.DynamicOn(func() string {
						d := snapMemo.Get()
						return d.Icon + "\x00" + d.StatusTone
					}, func(_ string) {
						d := snapMemo.Peek()
						icon := resolveSlotIcon(firstNonEmptyStr(d.Icon, nvCtx.Icon))
						tone := parseSummaryBadgeTone(d.StatusTone)
						ui.Box().Style(
							s.Width(22), s.Height(22), s.BorderWidth(1),
							s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								return s.Of(s.Radius(cur.RSM), s.Background(cur.Elevated), s.BorderColor(cur.LineSoft))
							}),
						).Children(func() {
							ui.Icon(icon).Style(
								s.Width(12.5), s.Height(12.5),
								s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
									return summaryIconColor(cur, tone)
								})),
							)
						})
					})

					ui.Text(func() string { return snapMemo.Get().Title }).Style(
						s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
						s.SingleLine(true), s.NoShrink(true),
					)

					ui.Show(func() bool { return strings.TrimSpace(snapMemo.Get().Status) != "" }, func() {
						buildSummaryStatusPill(r, cardKey+"-status", snapMemo)
					})

					ui.Show(func() bool {
						return !openSig.Get() && strings.TrimSpace(snapMemo.Get().Preview) != ""
					}, func() {
						ui.Text(func() string { return snapMemo.Get().Preview }).Style(
							s.FontSize(theme.FontCaption),
							s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
							s.SingleLine(true), s.Grow(1), s.MinWidth(0),
						)
					})

					ui.DynamicOn(func() string {
						return summaryBadgesSignature(snapMemo.Get().Badges)
					}, func(sig string) {
						if sig == "" {
							return
						}
						badges := snapMemo.Peek().Badges
						for idx, b := range badges {
							lbl := b.displayLabel()
							if lbl == "" {
								continue
							}
							text := lbl
							display.Badge(display.BadgeSpec{
								Key:      fmt.Sprintf("%s-badge-%d", cardKey, idx),
								Text:     func() string { return text },
								Tone:     parseSummaryBadgeTone(b.Tone),
								FontSize: theme.FontMicro,
							})
						}
					})
				})
			},
		})

		ui.DynamicOn(func() string {
			act := snapMemo.Get().PrimaryAction
			if act == nil {
				return ""
			}
			return strings.Join([]string{
				act.ID, act.Label, act.Icon, act.HostAction,
				act.RPCMethod, act.Target, act.TargetPath, act.TargetSessionID,
			}, "\x00")
		}, func(sig string) {
			if sig == "" {
				return
			}
			actPtr := snapMemo.Peek().PrimaryAction
			if actPtr == nil {
				return
			}
			act := *actPtr
			btnKey := cardKey + "-primary-action"
			icon := resolveActionIcon(act.Icon)
			if label := strings.TrimSpace(act.Label); label != "" {
				btn := action.Button(action.ButtonSpec{
					Key:   btnKey,
					Label: func() string { return label },
					Icon:  icon,
					Tone:  action.ToneOutline,
					Size:  action.SizeSM,
					OnClick: func() {
						dispatchSummaryCardAction(nvCtx, act)
					},
				})
				if tip := strings.TrimSpace(act.Tooltip); tip != "" {
					theme.AttachTooltip(btn, func() string { return tip }, theme.TooltipTop)
				}
				return
			}
			if icon != nil {
				tip := firstNonEmptyStr(act.Tooltip, act.ID, nvCtx.Title)
				action.IconButton(action.IconSpec{
					Key:        btnKey,
					Icon:       icon,
					Label:      func() string { return tip },
					Tooltip:    func() string { return tip },
					Size:       theme.HeightXS,
					IconSize:   12.5,
					ShrinkZero: true,
					OnClick: func() {
						dispatchSummaryCardAction(nvCtx, act)
					},
				})
			}
		})
	})
}

func buildSummaryCardBody(
	r ui.Reader[theme.Palette],
	cardKey string,
	nvCtx NativeViewContext,
	snapMemo ui.Reader[summaryCardData],
	openSig *ui.Signal[bool],
	payloadSeq *ui.Signal[uint64],
) {
	hasVisibleBody := func() bool {
		d := snapMemo.Get()
		return d.ErrorText != "" || len(d.Fields) > 0 || len(d.Items) > 0 || d.LinkAction != nil || (openSig.Get() && d.Body != "")
	}
	ui.Show(hasVisibleBody, func() {
		ui.DynamicOn(func() [2]uint64 {
			var openBit uint64
			if openSig.Get() {
				openBit = 1
			}
			return [2]uint64{payloadSeq.Get(), openBit}
		}, func(stateKey [2]uint64) {
			d := snapMemo.Peek()
			open := stateKey[1] == 1
			ui.Column().Key(cardKey+"-body").Style(
				s.Width(s.Fill), s.Padding(theme.Space8, theme.Space12), s.Gap(theme.Space8),
				s.BorderWidth(1, 0, 0, 0),
				s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
			).Children(func() {
				if d.ErrorText != "" {
					ui.Text(d.ErrorText).Key(cardKey+"-error").Style(
						s.FontSize(theme.FontCaption), s.LineHeight(1.45),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
					)
				}
				for idx, f := range d.Fields {
					lbl, val := f.displayLabel(), strings.TrimSpace(f.Value)
					if lbl == "" && val == "" {
						continue
					}
					ui.Column().Key(fmt.Sprintf("%s-field-%d", cardKey, idx)).Style(s.Width(s.Fill), s.Gap(theme.Space2)).Children(func() {
						if lbl != "" {
							ui.Text(lbl).Style(
								s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium),
								s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
							)
						}
						if val != "" {
							ui.Text(val).Style(
								s.FontSize(theme.FontCaption), s.LineHeight(1.45),
								s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
							)
						}
					})
				}
				if len(d.Items) > 0 {
					buildSummaryItemsChips(r, cardKey+"-items", d.Items)
				}
				if open && d.Body != "" {
					ui.Text(d.Body).Key(cardKey+"-expanded-body").Style(
						s.FontSize(theme.FontSmall), s.LineHeight(1.5),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					).Selectable()
				}
				if d.LinkAction != nil {
					act := *d.LinkAction
					lbl := firstNonEmptyStr(act.Label, d.Preview, act.TargetPath, act.Path, act.Target)
					if lbl != "" {
						faintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
						leadIcon := resolveActionIcon(act.Icon)
						if leadIcon == nil {
							leadIcon = icons.FileText
						}
						action.RowSurface(primitive.ClickableBoxSpec{
							Key:     cardKey + "-link-action",
							Label:   func() string { return lbl },
							Tone:    primitive.ToneGhost,
							Radius:  primitive.RadiusSM,
							Padding: s.Padding(theme.Space4, theme.Space6),
							OnClick: func() {
								dispatchSummaryCardAction(nvCtx, act)
							},
							Children: func(_ primitive.InteractiveState) {
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
									ui.Icon(leadIcon).Style(s.Width(12), s.Height(12), s.TextColor(faintCol), s.NoShrink(true))
									ui.Text(lbl).Style(
										s.Font("monospace"), s.FontSize(theme.FontLabel),
										s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
										s.SingleLine(true), s.Grow(1), s.MinWidth(0),
									)
									ui.Icon(icons.ArrowUpRight).Style(s.Width(12), s.Height(12), s.TextColor(faintCol), s.NoShrink(true))
								})
							},
						})
					}
				}
			})
		})
	})
}

func buildSummaryStatusPill(r ui.Reader[theme.Palette], key string, snapMemo ui.Reader[summaryCardData]) {
	ui.Row().Key(key).Style(
		s.NoShrink(true), s.Padding(theme.Space2, theme.Space8), s.Gap(theme.Space6), s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RSM), s.Background(cur.Elevated))
		}),
	).Children(func() {
		ui.Box().Style(
			s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
			s.Background(func() s.Color {
				cur := r.Get()
				return summaryToneColor(cur, parseSummaryBadgeTone(snapMemo.Get().StatusTone))
			}),
		)
		ui.Text(func() string { return snapMemo.Get().Status }).Style(
			s.FontSize(theme.FontMicro), s.FontWeight(theme.WeightMedium), s.SingleLine(true),
			s.TextColor(func() s.Color {
				cur := r.Get()
				if parseSummaryBadgeTone(snapMemo.Get().StatusTone) == display.BadgeNeutral {
					return cur.InkMuted
				}
				return cur.Ink
			}),
		)
	})
}

func buildSummaryItemsChips(r ui.Reader[theme.Palette], key string, items []string) {
	shown := items
	overflow := 0
	if len(shown) > summaryCardMaxItemsShown {
		overflow = len(shown) - summaryCardMaxItemsShown
		shown = shown[:summaryCardMaxItemsShown]
	}
	faintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	chipStyle := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.Radius(cur.RXS), s.Background(cur.Elevated), s.BorderColor(cur.LineSoft))
	})
	ui.Row().Key(key).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space4), s.Wrap(true)).Children(func() {
		for idx, item := range shown {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				continue
			}
			label := trimmed
			if strings.Contains(trimmed, "/") || strings.Contains(trimmed, `\`) {
				label = filepath.Base(trimmed)
			}
			ui.Box().Key(fmt.Sprintf("%s-%d", key, idx)).Style(
				s.Padding(theme.Space2, theme.Space6), s.BorderWidth(1), s.NoShrink(true), chipStyle,
			).Children(func() {
				ui.Text(label).Style(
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
}
