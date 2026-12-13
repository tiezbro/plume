// offer_card.go 实现对齐 Electron ApprovalFrame + OfferCard 的磨砂浮层询问卡（折叠顶栏、倒计时、+N 排队计数与操作行）。
package spawnsession

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/collab/spawnsession"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// buildOfferCard 渲染输入框上方毛玻璃阴影询问卡（可折叠顶栏、倒计时、+N 排队计数、左侧「以后不再问」、右侧同款模型/档位 + 32px「开新会话」）。
// 当 hostManagedMotion 为 true（由宿主 FloatCardPresence 统一托管入退场生命周期）时，避免内部抢先卸载触发 flagExiting 导致父槽坍塌下坠。
func (p *Plugin) buildOfferCard(m locales.Messages, paneID string, offer domain.PendingOffer, readExtra func() int, hostManagedMotion bool) {
	r := theme.Reader()
	c := currentUIContext()
	readM := kit.ReadLocalesForUI(c, m)
	readTxt := readStringsForUI(c, m)
	palRed := theme.ReducedOf(r)
	readReduced := func() bool {
		if theme.IsBound() {
			return palRed()
		}
		return palRed() || (p.app != nil && p.app.ReduceMotion())
	}
	appReduced := !theme.IsBound() && p.app != nil && p.app.ReduceMotion()
	draft := p.ensureOfferDraft(offer)
	revSig := p.mountUISignal()

	panePfx := ""
	if pid := strings.TrimSpace(paneID); pid != "" {
		panePfx = pid + "-"
	}
	barKey := "spawn-offer-bar-" + panePfx + offer.ID
	collapsedSig := ui.NewSignal(p.collapsedOfferID == offer.ID)
	expirySig := mountOfferExpirySignal(readM, offer.ExpiresAt)
	inkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	faintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	renderCard := func() {
		card := ui.Column().Key(barKey).Style(
			s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				d := cur.DarkMix
				return s.Of(
					s.Radius(cur.RCard), s.BorderColor(cur.Line),
					s.Shadow(
						s.BoxShadow{Y: 8, Blur: 24, Spread: -6, Color: s.RGBA(0, 0, 0, kit.LerpFloat32(0.14, 0.50, d))},
						s.BoxShadow{Y: 1, Blur: 6, Spread: -2, Color: s.RGBA(0, 0, 0, kit.LerpFloat32(0.08, 0.38, d))},
					),
				)
			}),
		).Role(ui.RoleDialog).Label(func() string { return readTxt().offerHeadline })
		if !hostManagedMotion {
			theme.ApplyMotion(card, anim.FloatCardTransition(ui.Untrack(readReduced)))
		}
		theme.RepaintOn(card, r)
		card.Draw(func(painter *ui.Painter, rect ui.Rect) {
			cur := r.Peek()
			d := cur.DarkMix
			kit.DrawFrostedSurface(painter, rect, 12, cur.Float.Alpha(0.92), cur.Float.Alpha(0.96), cur.RCard)
			if topGlow := 0.45 * (1 - d); topGlow > 0.005 {
				painter.Fill(ui.Rect{X: rect.X + 1, Y: rect.Y + 1, W: max(0, rect.W-2), H: 1}, s.RGBA(255, 255, 255, topGlow), 0)
			}
		})

		card.Children(func() {
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key: barKey + "-head",
				Label: func() string {
					txt := readTxt()
					if collapsedSig.Get() {
						return txt.offerExpandTip
					}
					return txt.offerCollapseTip
				},
				Tone:      primitive.ToneBare,
				FillWidth: true,
				Padding:   s.Padding(10, 16),
				Align:     s.Center,
				Expanded:  func() bool { return !collapsedSig.Get() },
				OnClick: func() {
					if p.collapsedOfferID == offer.ID {
						p.collapsedOfferID = ""
						collapsedSig.Set(false)
					} else {
						p.collapsedOfferID = offer.ID
						collapsedSig.Set(true)
					}
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Icon(icons.SquarePen).Style(s.Width(15), s.Height(15), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })), s.NoShrink(true))
						ui.Text(func() string { return readTxt().offerHeadline }).Style(
							s.FontSize(14), s.FontWeight(theme.WeightMedium), s.TextColor(inkCol),
							s.MaxLines(2), s.Grow(1), s.MinWidth(0),
						)
						ui.Show(func() bool { return expirySig != nil && expirySig.Get() != "" }, func() {
							ui.Text(func() string { return expirySig.Get() }).Style(
								s.FontSize(12), s.TextColor(faintCol), s.FontFeatures("tnum"),
								s.SingleLine(true), s.NoShrink(true),
							)
						})
						ui.Show(func() bool { return readExtra != nil && readExtra() > 0 }, func() {
							ui.Text(func() string { return fmt.Sprintf("+%d", readExtra()) }).Style(
								s.FontSize(12), s.TextColor(faintCol), s.FontFeatures("tnum"),
								s.SingleLine(true), s.NoShrink(true),
							)
						})
						ui.Box().Style(
							s.Width(26), s.Height(26), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						).Children(func() {
							anim.RotatingChevron(func() bool { return !collapsedSig.Get() }, 15, faintCol, 0, appReduced).Style(
								theme.StyleOf(r, func(cur theme.Palette) s.Attr {
									return s.Of(s.GroupHover(s.TextColor(cur.Ink)), s.GroupFocusWithin(s.TextColor(cur.Ink)))
								}),
								theme.HoverOf(r),
							)
						})
					})
				},
			})

			display.CollapseDynamic(barKey+"-collapse", func() bool { return !collapsedSig.Get() }, readReduced, func() {
				if t := strings.TrimSpace(offer.Title); t != "" {
					ui.Box().Style(s.Width(s.Fill), s.Padding(8, 16)).Children(func() {
						ui.Text(t).Style(s.FontSize(14), s.LineHeight(1.5), s.TextColor(inkCol))
					})
				}

				ui.Row().Style(
					s.Width(s.Fill), s.Padding(4, 16, 12, 16), s.Align(s.Center), s.Gap(6), s.Wrap(true),
				).Children(func() {
					buildSpawnActionBtn(r, spawnBtnSpec{
						key:      barKey + "-never",
						label:    func() string { return readTxt().offerNeverAskBtn },
						tooltip:  func() string { return readTxt().offerNeverTip },
						icon:     icons.BellOff,
						iconSize: 14,
						height:   32,
						onClick: func() {
							p.svc.ResolveOffer(offer.ID, domain.OfferDecision{Action: domain.OfferNeverAsk})
						},
					})
					ui.Spacer()
					buildSpawnActionBtn(r, spawnBtnSpec{
						key:      barKey + "-stay",
						label:    func() string { return readTxt().offerStayHereBtn },
						icon:     icons.MessageCircle,
						iconSize: 14,
						height:   32,
						onClick: func() {
							p.svc.ResolveOffer(offer.ID, domain.OfferDecision{Action: domain.OfferDecline})
						},
					})
					ui.Row().Style(s.Margin(0, 0, 0, 6), s.MinWidth(0), s.Align(s.Center), s.Gap(4)).Children(func() {
						p.buildCompactModelControls(r, m, readTxt, barKey, draft, appReduced, true)
						buildSpawnActionBtn(r, spawnBtnSpec{
							key:      barKey + "-open",
							label:    func() string { return readTxt().offerOpenNewBtn },
							tooltip:  func() string { return readTxt().offerNewTip },
							icon:     icons.SquarePen,
							iconSize: 14,
							height:   32,
							primary:  true,
							onClick: func() {
								p.svc.ResolveOffer(offer.ID, domain.OfferDecision{
									Action:         domain.OfferAccept,
									Model:          draft.modelID,
									ThinkingEffort: draft.thinkingEffort,
								})
							},
						})
					})
				})
			})
		})
	}
	if hostManagedMotion {
		renderCard()
		return
	}
	ui.Show(func() bool {
		_ = revSig.Get()
		if !p.enabled.Load() {
			return false
		}
		_, ok := p.svc.PendingOfferByID(offer.ID)
		return ok
	}, renderCard)
}
