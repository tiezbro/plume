// offer_view.go 实现 V06（BuildOffer）及与 V08（BuildComposer）回退态共用的磨砂可折叠 OfferCard 渲染体，
// 1:1 还原整宽 Padding(10,16) 可折叠顶栏、倒计时、+N 排队角标、ModelPicker + 思考档位与 HostManagedMotion 单驱契约。
package spawnsession

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type offerViewState struct {
	offerSig     *ui.Signal[offerCardPayload]
	collapsedSig *ui.Signal[bool]
	modelSig     *ui.Signal[string]
	effortSig    *ui.Signal[string]
	effortOpen   *ui.Signal[bool]
	busySig      *ui.Signal[bool]
	settledSig   *ui.Signal[bool]
	expiredSig   *ui.Signal[bool]
	statusSig    *ui.Signal[string]
	errSig       *ui.Signal[string]
	expiresAtSig *ui.Signal[time.Time]
	modelDirty   bool
	claimID      uint64
	disposed     bool
}

// frostedOfferCardSpec 描述 V06 与 V08 回退态共用的磨砂可折叠 OfferCard 渲染输入。
type frostedOfferCardSpec struct {
	key               string
	sessionID         string
	hostManagedMotion bool
	extraCount        func() int
	titleFn           func() string
	collapsedSig      *ui.Signal[bool]
	modelSig          *ui.Signal[string]
	effortSig         *ui.Signal[string]
	effortOpen        *ui.Signal[bool]
	expiredSig        *ui.Signal[bool]
	errSig            *ui.Signal[string]
	expiryMemo        *ui.Memo[string]
	disabledFn        func() bool
	reducedFn         func() bool
	deps              Deps
	onModelChoose     func(string)
	onDecision        func(method string)
}

// BuildOffer 渲染另开会话审批询问卡（V06：request_card / offer-request）。
// 消费 v.InitialContext 与 card.updated 订阅、v.ExtraCount 排队计数、v.ExpiresAt 倒计时与 v.HostManagedMotion 单驱契约；
// 底行右侧组合 deps.ModelPicker 与思考档位，所有决策经 offer.accept / offer.decline / offer.never_ask 提交并与 V08 排他防重。
func BuildOffer(v pluginsurface.View, deps Deps) {
	r := theme.Reader()
	uiCtx := currentUIContext()
	reducedFn := theme.ReducedOf(r)

	initOffer := parseInitialOffer(v.InitialContext, v.SessionID)
	initExpires := resolveOfferExpiry(v.ExpiresAt, initOffer.ExpiresAt)
	initExpired := isTimestampExpiredFor(uiCtx, initExpires)
	initSettled := !initOffer.isPending() || offerCoord.isOfferSettled(initOffer.SessionID, initOffer.id())

	st := &offerViewState{
		offerSig:     ui.NewSignal(initOffer),
		collapsedSig: ui.NewSignal(false),
		modelSig:     ui.NewSignal(strings.TrimSpace(initOffer.Model)),
		effortSig:    ui.NewSignal(normalizeEffort(initOffer.ThinkingEffort)),
		effortOpen:   ui.NewSignal(false),
		busySig:      ui.NewSignal(false),
		settledSig:   ui.NewSignal(initSettled),
		expiredSig:   ui.NewSignal(initExpired),
		statusSig:    ui.NewSignal(initialOfferStatus(initOffer)),
		errSig:       ui.NewSignal(""),
		expiresAtSig: ui.NewSignal(initExpires),
	}

	if !initSettled && !initExpired && initOffer.id() != "" {
		st.claimID = offerCoord.registerClaim(v.WindowID, v.PaneID, initOffer.SessionID, initOffer.id())
		offerCoord.scheduleNotify()
	}

	unsubCoord := offerCoord.subscribe(func() {
		if st.disposed {
			return
		}
		cur := st.offerSig.Peek()
		if cur.id() != "" && offerCoord.isOfferSettled(cur.SessionID, cur.id()) {
			st.settledSig.Set(true)
			st.effortOpen.Set(false)
		}
	})

	var unsubEvents func()
	if v.Subscribe != nil {
		unsubEvents = v.Subscribe(func(topic string, payload json.RawMessage) {
			if st.disposed || strings.TrimSpace(topic) != topicCardUpdated {
				return
			}
			applyOfferCardUpdate(v, uiCtx, st, payload)
		})
	}

	ui.OnCleanup(func() {
		st.disposed = true
		if unsubEvents != nil {
			unsubEvents()
		}
		unsubCoord()
		offerCoord.releaseClaim(st.claimID)
		st.claimID = 0
	})

	onOfferExpired := func() {
		if st.disposed {
			return
		}
		cur := st.offerSig.Peek()
		offerCoord.markSettled(firstNonEmpty(cur.SessionID, v.SessionID), cur.id())
		offerCoord.releaseClaim(st.claimID)
		st.claimID = 0
		st.effortOpen.Set(false)
	}
	expiryMemo := mountOfferExpiryMemo(st.expiresAtSig, st.expiredSig, &st.disposed, onOfferExpired)

	panePfx := ""
	if pid := strings.TrimSpace(v.PaneID); pid != "" {
		panePfx = pid + "-"
	}
	barKey := "spawn-offer-bar-" + panePfx + firstNonEmpty(initOffer.id(), v.SurfaceID, "offer")

	controlsDisabled := func() bool {
		return st.busySig.Get() || st.settledSig.Get() || st.expiredSig.Get()
	}

	submitDecision := func(method string) {
		if st.disposed || st.busySig.Peek() || st.settledSig.Peek() || st.expiredSig.Peek() || v.Call == nil {
			return
		}
		cur := st.offerSig.Peek()
		oid := firstNonEmpty(cur.id(), v.SurfaceID)
		sid := firstNonEmpty(cur.SessionID, v.SessionID)

		st.busySig.Set(true)
		st.errSig.Set("")
		st.effortOpen.Set(false)
		if !offerCoord.beginDecision(sid, oid) {
			st.busySig.Set(false)
			if offerCoord.isOfferSettled(sid, oid) {
				st.settledSig.Set(true)
			}
			return
		}

		meta := cardActionMeta{
			OfferID:    oid,
			ProposalID: firstNonEmpty(cur.ProposalID, oid),
			SessionID:  sid,
		}
		if method == rpcOfferAccept {
			wt := cur.UseWorktree
			meta.UseWorktree = &wt
			meta.Model = strPtr(strings.TrimSpace(st.modelSig.Peek()))
			meta.ThinkingEffort = strPtr(normalizeEffort(st.effortSig.Peek()))
		}

		v.Call(method, marshalArgs(meta), func(_ json.RawMessage, err error) {
			if err != nil {
				offerCoord.finishDecision(sid, oid, false)
				if !st.disposed {
					st.busySig.Set(false)
					st.errSig.Set(err.Error())
				}
				return
			}
			offerCoord.finishDecision(sid, oid, true)
			offerCoord.releaseClaim(st.claimID)
			st.claimID = 0
			if !st.disposed {
				st.busySig.Set(false)
				st.settledSig.Set(true)
				st.statusSig.Set(settledStatusForMethod(method))
			}
		})
	}

	renderCard := func() {
		renderFrostedOfferCard(r, frostedOfferCardSpec{
			key:               barKey,
			sessionID:         firstNonEmpty(initOffer.SessionID, v.SessionID),
			hostManagedMotion: v.HostManagedMotion,
			extraCount:        v.ExtraCount,
			titleFn:           func() string { return strings.TrimSpace(st.offerSig.Get().Title) },
			collapsedSig:      st.collapsedSig,
			modelSig:          st.modelSig,
			effortSig:         st.effortSig,
			effortOpen:        st.effortOpen,
			expiredSig:        st.expiredSig,
			errSig:            st.errSig,
			expiryMemo:        expiryMemo,
			disabledFn:        controlsDisabled,
			reducedFn:         reducedFn,
			deps:              deps,
			onModelChoose: func(chosen string) {
				if st.disposed || st.busySig.Peek() || st.settledSig.Peek() || st.expiredSig.Peek() {
					return
				}
				next := strings.TrimSpace(chosen)
				st.modelDirty = true
				st.modelSig.Set(next)
				if clamped, changed := clampEffortForModel(st.effortSig.Peek(), deps.ResolveThinking, firstNonEmpty(st.offerSig.Peek().SessionID, v.SessionID), next); changed {
					st.effortSig.Set(clamped)
				}
			},
			onDecision: submitDecision,
		})
	}

	// 当 HostManagedMotion 为真时由宿主 FloatCardPresence 唯一驱动出入场，严禁内部重复挂过渡或提前卸载坍塌父槽高度。
	if v.HostManagedMotion {
		renderCard()
		return
	}
	ui.Show(func() bool { return !st.settledSig.Get() }, renderCard)
}

// renderFrostedOfferCard 渲染对齐 c9e681b7 OfferCard 的共用磨砂浮层询问卡（供 V06 与 V08 回退态复用）。
func renderFrostedOfferCard(r ui.Reader[theme.Palette], spec frostedOfferCardSpec) {
	inkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	faintCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	accentCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	dangerCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	card := ui.Column().Key(spec.key).Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			d := cur.DarkMix
			return s.Of(
				s.Radius(cur.RCard),
				s.BorderColor(cur.Line),
				s.Shadow(
					s.BoxShadow{Y: 8, Blur: 24, Spread: -6, Color: s.RGBA(0, 0, 0, theme.Lerp(0.14, 0.50, d))},
					s.BoxShadow{Y: 1, Blur: 6, Spread: -2, Color: s.RGBA(0, 0, 0, theme.Lerp(0.08, 0.38, d))},
				),
			)
		}),
	).Role(ui.RoleDialog).Label(textOfferHeadline)

	if !spec.hostManagedMotion {
		theme.ApplyMotion(card, floatCardTransition(ui.Untrack(spec.reducedFn)))
	}
	theme.RepaintOn(card, r)
	card.Draw(func(painter *ui.Painter, rect ui.Rect) {
		cur := r.Peek()
		d := cur.DarkMix
		theme.DrawFrostedSurface(painter, rect, 12, cur.Float.Alpha(0.92), cur.Float.Alpha(0.96), cur.RCard)
		if topGlow := 0.45 * (1 - d); topGlow > 0.005 {
			painter.Fill(ui.Rect{X: rect.X + 1, Y: rect.Y + 1, W: max(0, rect.W-2), H: 1}, s.RGBA(255, 255, 255, topGlow), 0)
		}
	})

	card.Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: spec.key + "-head",
			Label: func() string {
				if spec.collapsedSig.Get() {
					return textOfferExpandTip()
				}
				return textOfferCollapseTip()
			},
			Tone:      primitive.ToneBare,
			FillWidth: true,
			Padding:   s.Padding(10, 16),
			Align:     s.Center,
			Expanded:  func() bool { return !spec.collapsedSig.Get() },
			OnClick: func() {
				next := !spec.collapsedSig.Peek()
				spec.collapsedSig.Set(next)
				if next {
					spec.effortOpen.Set(false)
				}
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
					ui.Icon(icons.SquarePen).Style(s.Width(15), s.Height(15), s.TextColor(accentCol), s.NoShrink(true))
					ui.Text(textOfferHeadline).Style(
						s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightMedium), s.TextColor(inkCol),
						s.MaxLines(2), s.Grow(1), s.MinWidth(0),
					)
					ui.Show(func() bool { return spec.expiredSig != nil && spec.expiredSig.Get() }, func() {
						ui.Text(textCardExpired).Style(
							s.FontSize(theme.FontCaption), s.TextColor(faintCol), s.SingleLine(true), s.NoShrink(true),
						)
					})
					ui.Show(func() bool {
						if spec.expiredSig != nil && spec.expiredSig.Get() {
							return false
						}
						return spec.expiryMemo != nil && spec.expiryMemo.Get() != ""
					}, func() {
						ui.Text(func() string { return spec.expiryMemo.Get() }).Style(
							s.FontSize(theme.FontCaption), s.TextColor(faintCol), s.FontFeatures("tnum"),
							s.SingleLine(true), s.NoShrink(true),
						)
					})
					ui.Show(func() bool { return spec.extraCount != nil && spec.extraCount() > 0 }, func() {
						ui.Text(func() string { return fmt.Sprintf("+%d", spec.extraCount()) }).Style(
							s.FontSize(theme.FontCaption), s.TextColor(faintCol), s.FontFeatures("tnum"),
							s.SingleLine(true), s.NoShrink(true),
						)
					})
					ui.Box().Style(
						s.Width(26), s.Height(26), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					).Children(func() {
						buildOfferChevron(r, spec.key+"-chev", func() bool { return !spec.collapsedSig.Get() }, spec.reducedFn)
					})
				})
			},
		})

		display.CollapseDynamic(spec.key+"-collapse", func() bool { return !spec.collapsedSig.Get() }, spec.reducedFn, func() {
			ui.Show(func() bool { return spec.titleFn != nil && spec.titleFn() != "" }, func() {
				ui.Box().Style(s.Width(s.Fill), s.Padding(theme.Space8, theme.Space16)).Children(func() {
					ui.Text(spec.titleFn).Style(s.FontSize(theme.FontTitle), s.LineHeight(1.5), s.TextColor(inkCol))
				})
			})

			ui.Show(func() bool { return spec.errSig != nil && spec.errSig.Get() != "" }, func() {
				ui.Box().Style(s.Width(s.Fill), s.Padding(0, theme.Space16, theme.Space4, theme.Space16)).Children(func() {
					ui.Text(spec.errSig.Get).Style(s.FontSize(theme.FontCaption), s.TextColor(dangerCol))
				})
			})

			ui.Row().Style(
				s.Width(s.Fill), s.Padding(theme.Space4, theme.Space16, theme.Space12, theme.Space16),
				s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true),
			).Children(func() {
				buildSpawnActionBtn(r, spawnBtnSpec{
					key:      spec.key + "-never",
					label:    textOfferNeverAsk,
					tooltip:  textOfferNeverTip,
					icon:     icons.BellOff,
					iconSize: 14,
					height:   theme.HeightForm,
					disabled: spec.disabledFn,
					onClick:  func() { spec.onDecision(rpcOfferNeverAsk) },
				})
				ui.Spacer()
				buildSpawnActionBtn(r, spawnBtnSpec{
					key:      spec.key + "-stay",
					label:    textOfferStayHere,
					icon:     icons.MessageCircle,
					iconSize: 14,
					height:   theme.HeightForm,
					disabled: spec.disabledFn,
					onClick:  func() { spec.onDecision(rpcOfferDecline) },
				})
				ui.Row().Style(s.Margin(0, 0, 0, theme.Space6), s.MinWidth(0), s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
					if spec.deps.ModelPicker != nil && spec.modelSig != nil {
						ui.DynamicOn(spec.modelSig.Get, func(sel string) {
							buildSpawnModelPicker(spec.deps, spec.key+"-model", spec.sessionID, sel, spec.disabledFn, true, spec.effortOpen, func(chosen string) {
								if spec.onModelChoose != nil {
									spec.onModelChoose(chosen)
								}
							})
						})
					}
					buildEffortSelector(r, spec.key, spec.sessionID, spec.modelSig, spec.effortSig, spec.effortOpen, spec.disabledFn, true, spec.deps.ResolveThinking, nil)
					buildSpawnActionBtn(r, spawnBtnSpec{
						key:      spec.key + "-open",
						label:    textOfferOpenNew,
						tooltip:  textOfferNewTip,
						icon:     icons.SquarePen,
						iconSize: 14,
						height:   theme.HeightForm,
						primary:  true,
						disabled: spec.disabledFn,
						onClick:  func() { spec.onDecision(rpcOfferAccept) },
					})
				})
			})
		})
	})
}

func applyOfferCardUpdate(v pluginsurface.View, uiCtx *ui.Context, st *offerViewState, raw json.RawMessage) {
	var incoming offerCardPayload
	if !decodeJSON(raw, &incoming) {
		return
	}
	cur := st.offerSig.Peek()
	curID := cur.id()
	incID := incoming.id()
	if curID != "" && incID != "" && curID != incID {
		return
	}
	curSID := firstNonEmpty(cur.SessionID, v.SessionID)
	if curSID != "" && incoming.SessionID != "" && curSID != incoming.SessionID {
		return
	}

	merged := mergeOfferPayload(cur, incoming)
	st.offerSig.Set(merged)
	if !st.modelDirty && strings.TrimSpace(incoming.Model) != "" {
		st.modelSig.Set(strings.TrimSpace(incoming.Model))
	}
	if incoming.ExpiresAt > 0 {
		exp := time.UnixMilli(incoming.ExpiresAt)
		st.expiresAtSig.Set(exp)
		if isTimestampExpiredFor(uiCtx, exp) {
			st.expiredSig.Set(true)
		}
	}

	if st.claimID == 0 && merged.isPending() && !st.settledSig.Peek() && !st.expiredSig.Peek() && merged.id() != "" {
		st.claimID = offerCoord.registerClaim(v.WindowID, v.PaneID, firstNonEmpty(merged.SessionID, v.SessionID), merged.id())
		offerCoord.scheduleNotify()
	}

	if !merged.isPending() {
		st.busySig.Set(false)
		st.settledSig.Set(true)
		st.effortOpen.Set(false)
		if strings.EqualFold(strings.TrimSpace(incoming.Status), statusExpired) {
			st.expiredSig.Set(true)
		}
		st.statusSig.Set(initialOfferStatus(merged))
		offerCoord.markSettled(firstNonEmpty(merged.SessionID, v.SessionID), merged.id())
		offerCoord.releaseClaim(st.claimID)
		st.claimID = 0
	}
}

func resolveOfferExpiry(viewExpiry time.Time, payloadMs int64) time.Time {
	if !viewExpiry.IsZero() {
		return viewExpiry
	}
	if payloadMs > 0 {
		return time.UnixMilli(payloadMs)
	}
	return time.Time{}
}

func isTimestampExpiredFor(c *ui.Context, ts time.Time) bool {
	if ts.IsZero() {
		return false
	}
	if c == nil {
		c = currentUIContext()
	}
	if c != nil {
		now := c.Now()
		if (now.Year() < 2020) == (ts.Year() < 2020) {
			return !now.Before(ts)
		}
	}
	return !time.Now().Before(ts)
}

func initialOfferStatus(o offerCardPayload) string {
	st := normalizeProposalStatus(o.Status)
	if st != "" && st != statusPending {
		return st
	}
	if o.Pending != nil && !*o.Pending {
		return statusWithdrawn
	}
	return ""
}

func settledStatusForMethod(method string) string {
	switch method {
	case rpcOfferAccept:
		return statusOfferAccepted
	case rpcOfferDecline, rpcOfferNeverAsk:
		return statusOfferDeclined
	default:
		return statusWithdrawn
	}
}

func formatOfferExpiry(now, expiresAt time.Time) (string, time.Duration) {
	if expiresAt.IsZero() {
		return "", 0
	}
	rem := expiresAt.Sub(now)
	if rem <= 0 {
		return "", 0
	}
	secs := int(rem.Seconds())
	wait := rem % time.Second
	if wait <= 0 {
		wait = time.Second
	}
	return locales.ApprovalExpiresIn(fmt.Sprintf("%d:%02d", secs/60, secs%60)), wait
}

func mountOfferExpiryMemo(
	expiresAtSig *ui.Signal[time.Time],
	expiredSig *ui.Signal[bool],
	disposed *bool,
	onExpired func(),
) *ui.Memo[string] {
	c := currentUIContext()
	if c == nil {
		return nil
	}
	tickSig := ui.NewSignal[uint64](0)
	var cancel func()
	stopTimer := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	var arm func(time.Time)
	arm = func(target time.Time) {
		stopTimer()
		if target.IsZero() || (disposed != nil && *disposed) {
			return
		}
		rem := target.Sub(c.Now())
		if rem <= 0 {
			return
		}
		wait := rem % time.Second
		if wait <= 0 {
			wait = time.Second
		}
		cancel = c.After(wait, func() {
			if disposed != nil && *disposed {
				return
			}
			tickSig.Update(func(v uint64) uint64 { return v + 1 })
			if !c.Now().Before(target) {
				expiredSig.Set(true)
				stopTimer()
				if onExpired != nil {
					onExpired()
				}
				return
			}
			arm(target)
		})
	}

	arm(ui.Untrack(expiresAtSig.Get))
	first := true
	ui.Watch(expiresAtSig.Get, func(next, _ time.Time) {
		// 跳过 ui.Watch 挂载期首帧同步触发，仅响应后续到期时间变更。
		if first {
			first = false
			return
		}
		if next.IsZero() {
			stopTimer()
			return
		}
		if !c.Now().Before(next) {
			stopTimer()
			expiredSig.Set(true)
			if onExpired != nil {
				onExpired()
			}
			return
		}
		expiredSig.Set(false)
		arm(next)
	})
	ui.OnCleanup(stopTimer)

	return ui.NewMemo(func() string {
		_ = tickSig.Get()
		exp := expiresAtSig.Get()
		text, _ := formatOfferExpiry(c.Now(), exp)
		return text
	})
}
