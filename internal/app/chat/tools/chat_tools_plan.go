// chat_tools_plan.go 渲染消息流末尾的 submit_plan 30 分钟计划审批卡（左对齐 ≤600px、无毛玻璃/投影、窄窗 Markdown 正文、分体模型选择与键帽）。
package tools

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chatmd "plume/internal/app/chat/markdown"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/modelpicker"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	planCardMaxWidth, planCardMaxHeight, planCardHideKeysWidth float32 = 600, 560, 520
	planCardMainPadX, planCardViewportMargin                   float32 = 14, 224 // 对齐 Electron calc(100dvh - 14rem)
)

type planMetrics struct {
	actionsW float32
	showKeys bool
}
type planRevSnap struct{ editing, hasFeedback bool }
type planActionsKey struct {
	rs                               planRevSnap
	showKeys, answering, autoAllowed bool
	handoffModel, locale             string
	commentCount                     int
}
type planVP struct {
	compact          bool
	maxCardH, stageW float32
}
type planCardState struct {
	cp                      *state.ChatPane
	pa                      *state.PendingApproval
	rev                     *statewf.PlanReviewState
	reqID, subject          string
	readExtra               func() int
	showAutoAccept, reduced bool
	pal                     ui.Reader[theme.Palette]
	readMsgs                func() locales.Messages
	revTick                 *ui.Signal[uint64]
	fbSig, fbFocusSig       *ui.Signal[string]
	fbFocusedSig            *ui.Signal[bool]
	mp                      *modelpicker.State
	expiryReader            ui.Reader[string]
	revMemo                 *ui.Memo[planRevSnap]
	metricsMemo             *ui.Memo[planMetrics]
}

func (st *planCardState) notify(a *view) {
	st.revTick.Set(st.revTick.Peek() + 1)
	a.app.Signals.Notify(kit.DomainOverlays)
}
func (a *view) buildPlanApprovalCardFor(cp *state.ChatPane, pa *state.PendingApproval, readExtra func() int, withMotion bool) {
	if pa.PlanPayload == nil {
		return
	}
	pp, c, pal, reqID := pa.PlanPayload, ui.Current(), theme.Reader(), pa.Req.ID
	readMsgs := func() locales.Messages { return locales.In(c.Locale()) }
	a.app.AgentRuntime.Workflow.EnsureInit()
	if a.app.AgentRuntime.Workflow.PlanReviews[reqID] == nil {
		a.app.AgentRuntime.Workflow.PlanReviews[reqID] = &statewf.PlanReviewState{SessionID: pa.Req.SessionID, RequestID: reqID}
	}
	rev := a.app.AgentRuntime.Workflow.PlanReviews[reqID]
	effMode, tightened, _ := a.effectivePermissionForCWD(a.app.SessionCWD(cmp.Or(pa.Req.SessionID, a.paneSessionID(cp))))
	st := &planCardState{
		cp: cp, pa: pa, rev: rev, reqID: reqID, subject: pp.DisplayTitle(), readExtra: readExtra,
		reduced: a.app.ReduceMotion() || ui.Untrack(theme.ReducedOf(pal)), pal: pal, readMsgs: readMsgs,
		showAutoAccept: !tightened && effMode == agent.PermissionAsk, revTick: ui.NewSignal(uint64(0)),
		fbSig: ui.NewSignal(rev.Feedback), fbFocusSig: ui.NewSignal(rev.FeedbackFocus), fbFocusedSig: ui.NewSignal(false),
		mp: &modelpicker.State{}, expiryReader: approvalExpirySignal(pa.ExpiresAt),
	}
	if rev.ModelMenuOpen {
		st.mp.Toggle()
	}
	watchPlanReview := func() [2]any {
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return [2]any{rev.ModelMenuOpen, rev.Feedback}
	}
	ui.Watch(watchPlanReview, func(_, _ [2]any) {
		if !rev.ModelMenuOpen && st.mp.Open {
			st.mp.Close()
		}
		if rev.Feedback != st.fbSig.Peek() {
			st.fbSig.Set(rev.Feedback)
		}
	})
	ui.Watch(st.fbSig.Get, func(next, _ string) { rev.Feedback = next })
	st.revMemo = ui.NewMemo(func() planRevSnap {
		_, _ = st.revTick.Get(), a.app.Signals.Watch(kit.DomainOverlays)
		return planRevSnap{rev.Revising || len(rev.Comments) > 0 || strings.TrimSpace(st.fbSig.Get()) != "" || strings.TrimSpace(rev.Feedback) != "", rev.CombineNotes() != ""}
	})
	winSize := c.Size()
	vpMemo := ui.NewMemo(func() planVP {
		compact, maxH, stageW := a.planCardViewportCompactAndHeight(cp, winSize.Get())
		return planVP{compact, maxH, stageW}
	})
	// 对齐 Electron .plume-plan-card：非浮层内联卡（无毛玻璃、无投影），左对齐于消息正文列，最宽 600px。
	card := ui.Column().Key(paneScopedKey(cp, "plan-card-"+reqID)).Style(
		s.Width(s.Fill),
		s.MaxWidth(planCardMaxWidth),
		s.MaxHeight(func() s.Length { return s.Px(vpMemo.Get().maxCardH) }),
		s.AlignSelf(s.Start),
		s.BorderWidth(1),
		s.Overflow(s.Clip),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RDialog), s.BorderColor(cur.LineSoft), s.Background(cur.Float))
		}),
	).Unselectable().Role(ui.RoleDialog).Label(func() string { return readMsgs().PlanApprovalHeading() })
	if withMotion {
		theme.ApplyMotion(card, anim.FloatCardTransition(st.reduced))
	}
	cardSize := card.Size()
	st.metricsMemo = ui.NewMemo(func() planMetrics {
		aw, sk := a.planCardActionMetrics(winSize.Get().Width, cardSize.Get().Width, vpMemo.Get().stageW)
		return planMetrics{aw, sk}
	})
	card.Children(func() {
		a.buildPlanCardHeader(st)
		ui.Column().Key(paneScopedKey(cp, "plan-main-"+reqID)).Style(
			s.Width(s.Fill), s.Shrink(1), s.MinHeight(0),
			s.Padding(10, planCardMainPadX, 12, planCardMainPadX), s.Gap(10),
		).Children(func() {
			ui.Show(func() bool { return vpMemo.Get().compact }, func() {
				layout.NativeScroll(paneScopedKey(cp, "plan-body-"+reqID), nil, layout.NativeScrollOptions{
					MaxHeight: 260, Shrink: true, GuardNested: true, TopInset: 2, BottomInset: func() float32 { return 2 },
				}, func() {
					docDir := ""
					if pp.File != "" {
						docDir = filepath.Dir(pp.File)
					}
					chatmd.BuildDocumentMarkdown(a.app, a.host.Markdown, paneScopedKey(cp, "plan-md-"+reqID), pp.Plan, docDir)
				})
			})
			ui.Show(func() bool {
				_, _ = st.revTick.Get(), a.app.Signals.Watch(kit.DomainOverlays)
				return len(rev.Comments) > 0
			}, func() { a.buildPlanCommentsList(st) })
			ui.Show(func() bool { return st.revMemo.Get().editing }, func() { a.buildPlanReviseInput(st) })
			a.buildPlanActions(st)
		})
		if len(a.app.Models) > 0 {
			a.buildPlanHandoffModelMenu(st)
		}
		a.registerPlanCardShortcuts(st, card)
	})
}

func (a *view) registerPlanCardShortcuts(st *planCardState, card ui.Element) {
	c := ui.Current()
	canConsumeMemo := ui.NewMemo(func() bool {
		_, _ = a.app.Signals.Watch(kit.DomainLayout), a.app.Signals.Watch(kit.DomainOverlays)
		_, _ = card.FocusWithin(), c.Root().FocusWithin()
		fbFocused := st.fbFocusedSig.Get() || st.fbFocusSig.Get() == "feedback" || (st.rev.FeedbackInputHandle != (ui.Element{}) && st.rev.FeedbackInputHandle.Focused())
		return !fbFocused && a.canConsumeHumanCardShortcutForPane(st.cp) && !c.FocusTakesText()
	})
	ui.Show(canConsumeMemo, func() {
		ui.Shortcut(ui.Cmd, ui.KeyEnter, func() {
			if st.revMemo.Peek().editing {
				a.submitPlanRevision(st)
			} else {
				a.acceptPlanApproval(st, false, false)
			}
		})
		ui.Shortcut(0, ui.KeyEscape, func() {
			if st.revMemo.Peek().editing && len(st.rev.Comments) == 0 {
				a.setPlanRevising(st, false)
			} else if !st.revMemo.Peek().editing {
				a.setPlanRevising(st, true)
			}
		})
	})
	ui.Show(func() bool {
		_ = a.app.Signals.Watch(kit.DomainPlugins)
		return canConsumeMemo.Get() && !st.revMemo.Get().editing && st.showAutoAccept && !a.app.IsSessionStewardActive(st.pa.Req.SessionID)
	}, func() { ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyEnter, func() { a.acceptPlanApproval(st, true, false) }) })
}

func (a *view) setPlanRevising(st *planCardState, on bool) {
	if on {
		st.rev.StartRevise()
	} else {
		st.rev.CancelRevise()
		st.fbSig.Set(st.rev.Feedback)
	}
	st.fbFocusSig.Set(st.rev.FeedbackFocus)
	st.notify(a)
}
func (a *view) resolvePlan(st *planCardState, reply statewf.PlanReply) {
	if st.pa.Answering || a.host.ResolvePlanApproval == nil {
		return
	}
	st.rev.ModelMenuOpen = false
	st.mp.Close()
	a.host.ResolvePlanApproval(st.reqID, reply)
}
func (a *view) acceptPlanApproval(st *planCardState, enableAuto, handoff bool) {
	a.resolvePlan(st, statewf.PlanReply{Accept: true, EnableAuto: enableAuto, Handoff: handoff, HandoffModel: st.rev.HandoffModel, Note: st.rev.CommentNotes()})
}
func (a *view) submitPlanRevision(st *planCardState) {
	if fb := st.rev.CombineNotes(); fb != "" {
		a.resolvePlan(st, statewf.PlanReply{Accept: false, Feedback: fb})
	} else {
		a.setPlanRevising(st, true)
	}
}

func (a *view) buildPlanCardHeader(st *planCardState) {
	pp := st.pa.PlanPayload
	meta := approvalCardMetaStyle(st.pal)
	ui.Row().Key(paneScopedKey(st.cp, "plan-head-"+st.reqID)).Style(
		s.Width(s.Fill), s.NoShrink(true), s.Padding(10, 14, 4, 14), s.Gap(8), s.Align(s.Center),
	).Children(func() {
		ui.Icon(icons.ListOrdered).Style(s.Width(15), s.Height(15), s.TextColor(palIcon(st.pal)), s.NoShrink(true))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(func() string { return st.readMsgs().PlanApprovalHeading() }).Style(
				s.FontSize(theme.FontControl), s.FontWeight(theme.WeightSemibold),
				s.TextColor(palInk(st.pal)), s.SingleLine(true),
			)
			if st.subject != "" {
				ui.Text(st.subject).Style(s.FontSize(theme.FontLabel), s.TextColor(palMuted(st.pal)), s.SingleLine(true)).Tooltip(st.subject)
			}
		})
		renderExpiryMetaText(st.expiryReader, meta)
		renderExtraCountMetaText(st.readExtra, func(n int) string { return fmt.Sprintf("+%d", n) }, meta)
		if a.host.OpenPlanPanel != nil {
			openLbl := func() string { return st.readMsgs().PlanOpenPanelButton() }
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:        paneScopedKey(st.cp, "plan-open-panel-"+st.reqID),
				Label:      openLbl,
				Tone:       primitive.ToneBare,
				Radius:     primitive.RadiusSM,
				Padding:    s.Padding(2, 4),
				ShrinkZero: true,
				ExtraStyle: []s.Attr{
					theme.StyleOf(st.pal, func(cur theme.Palette) s.Attr {
						return s.Of(s.Hover(s.Background(cur.AccentDim)), theme.HoverAttr(cur.Animating))
					}),
				},
				OnClick: func() { a.host.OpenPlanPanel(st.pa.Req.SessionID, st.reqID, st.subject, pp.File, pp.Plan) },
				Children: func(_ primitive.InteractiveState) {
					ui.Text(openLbl).Style(s.FontSize(theme.FontSmall), s.TextColor(palAccent(st.pal)), s.SingleLine(true))
				},
			})
		}
	})
}

func (a *view) buildPlanCommentsList(st *planCardState) {
	scrollOpts := layout.NativeScrollOptions{MaxHeight: 240, Shrink: true, GuardNested: true, TopInset: 2, BottomInset: func() float32 { return 2 }}
	layout.NativeScroll(paneScopedKey(st.cp, "plan-comments-"+st.reqID), nil, scrollOpts, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			idsMemo := ui.NewMemoFunc(func() []string {
				_, _ = st.revTick.Get(), a.app.Signals.Watch(kit.DomainOverlays)
				ids := make([]string, len(st.rev.Comments))
				for i, cm := range st.rev.Comments {
					ids[i] = planCommentKey(i, cm)
				}
				return ids
			}, slices.Equal)
			ui.For(idsMemo.Get, func(id string) string { return id }, func(cmKey string) {
				initIdx, initCm, ok := findPlanComment(st.rev.Comments, cmKey)
				if !ok {
					return
				}
				delTip := func() string { return st.readMsgs().PlanDeleteCommentTip() }
				ui.Row().Key(paneScopedKey(st.cp, "plan-cm-"+st.reqID+"-"+cmKey)).Style(s.Width(s.Fill), s.Padding(8, 6, 8, 10), s.Gap(10), s.Align(s.Start),
					theme.StyleOf(st.pal, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card)) })).Children(func() {
					ui.Box().Style(s.Padding(2, 0, 0, 0), s.NoShrink(true)).Children(func() { kit.MarkNumber(initIdx + 1) })
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						if q := strings.Join(strings.Fields(initCm.Quote), " "); q != "" {
							faintCol := palFaint(st.pal)
							ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
								ui.Icon(icons.MessageSquare).Style(s.Width(12), s.Height(12), s.TextColor(faintCol), s.NoShrink(true))
								ui.Text(q).Style(s.FontSize(theme.FontCaption), s.TextColor(faintCol), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
							})
						}
						ui.Text(func() string {
							_, _ = st.revTick.Get(), a.app.Signals.Watch(kit.DomainOverlays)
							if _, cm, found := findPlanComment(st.rev.Comments, cmKey); found {
								return cm.Note
							}
							return initCm.Note
						}).Style(s.FontSize(theme.FontControl), s.LineHeight(1.45), s.TextColor(palInk(st.pal)))
					})
					action.IconButton(action.IconSpec{
						Key:      paneScopedKey(st.cp, "plan-cm-rm-"+st.reqID+"-"+cmKey),
						Icon:     icons.Close,
						Label:    delTip,
						Tooltip:  delTip,
						Size:     22,
						IconSize: 13,
						OnClick: func() {
							if idx, cm, found := findPlanComment(st.rev.Comments, cmKey); found {
								st.rev.RemoveComment(cm.ID, idx)
								st.notify(a)
							}
						},
					})
				})
			})
		})
	})
}

func (a *view) buildPlanReviseInput(st *planCardState) {
	ui.Box().Key(paneScopedKey(st.cp, "plan-fb-wrap-"+st.reqID)).Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 12),
		theme.StyleOf(st.pal, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card)) })).Children(func() {
		ta := ui.TextAreaBase(st.fbSig).Lines(2, 6).Placeholder(func() string {
			_, _ = st.revTick.Get(), a.app.Signals.Watch(kit.DomainOverlays)
			if len(st.rev.Comments) > 0 {
				return st.readMsgs().PlanAddMorePlaceholder()
			}
			return st.readMsgs().PlanRevisePlaceholder()
		}).OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEnter && (k.Mods == 0 || k.Mods == ui.Cmd) {
				st.rev.Feedback = k.Text()
				st.fbSig.Set(k.Text())
				a.submitPlanRevision(st)
				return true
			}
			if k.Key == ui.KeyEscape && k.Mods == 0 {
				a.setPlanRevising(st, false)
				return true
			}
			return false
		})
		ta.Key(paneScopedKey(st.cp, "plan-fb-in-"+st.reqID)).Style(s.Width(s.Fill), s.FontSize(theme.FontBody), s.LineHeight(1.5), theme.StyleOf(st.pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.TextColor(cur.Ink), s.CaretColor(cur.Ink), s.PlaceholderColor(cur.InkFaint))
		})).Ref(&st.rev.FeedbackInputHandle).FocusBind(st.fbFocusSig, "feedback").Label(func() string { return st.readMsgs().PlanReviseButton() }).
			Disabled(st.pa.Answering).ContextMenu(func(menu *ui.Menu) { menu.EditItems() }).OnFocus(st.fbFocusedSig.Set)
		ui.OnCleanup(func() { st.fbFocusedSig.Set(false) })
	})
}

type planActionBtnFunc func(
	key, label, tip, keyKind string,
	tone action.ButtonTone,
	disabled bool,
	onClick func(),
) ui.Element

func (a *view) buildPlanActions(st *planCardState) {
	c := ui.Current()
	// 仅订阅离散断点 showKeys，移出连续变化的浮点 actionsW，防止拖窗宽每 1px 重建按钮条与模型菜单锚点。
	actionsMemo := ui.NewMemo(func() planActionsKey {
		_, _, _ = st.revTick.Get(), a.app.Signals.Watch(kit.DomainOverlays), a.app.Signals.Watch(kit.DomainPlugins)
		return planActionsKey{
			rs:           st.revMemo.Get(),
			showKeys:     st.metricsMemo.Get().showKeys,
			answering:    st.pa.Answering,
			autoAllowed:  st.showAutoAccept && !a.app.IsSessionStewardActive(st.pa.Req.SessionID),
			handoffModel: st.rev.HandoffModel,
			locale:       c.Locale(),
			commentCount: len(st.rev.Comments),
		}
	})
	ui.Row().Key(paneScopedKey(st.cp, "plan-actions-"+st.reqID)).Style(
		s.Width(s.Fill), s.NoShrink(true), s.Wrap(true), s.Gap(8), s.Align(s.Center), s.Justify(s.End),
	).Children(func() {
		ui.DynamicOn(actionsMemo.Get, func(ak planActionsKey) {
			m, rs := locales.In(ak.locale), ak.rs
			planBtn := func(key, label, tip, keyKind string, tone action.ButtonTone, disabled bool, onClick func()) ui.Element {
				return action.Button(action.ButtonSpec{
					Key:        paneScopedKey(st.cp, key),
					Label:      func() string { return label },
					Tooltip:    func() string { return tip },
					Tone:       tone,
					Size:       action.SizeMD,
					Pill:       true,
					FontWeight: theme.WeightMedium,
					Keycaps:    kit.ShortcutKeycaps(ak.showKeys, keyKind),
					Disabled:   func() bool { return disabled },
					OnClick:    onClick,
				})
			}
			ui.Row().Style(s.NoShrink(true), s.Gap(8), s.Align(s.Center)).Children(func() {
				if rs.editing && ak.commentCount == 0 {
					planBtn("plan-cancel-revise-"+st.reqID, m.CommonCancel(), "", "esc", action.ToneOutline, ak.answering, func() { a.setPlanRevising(st, false) })
				} else {
					planBtn("plan-decline-"+st.reqID, m.PlanDeclineButton(), "", "", action.ToneOutline, ak.answering, func() { a.resolvePlan(st, statewf.PlanReply{Declined: true}) })
				}
				if !rs.editing {
					planBtn("plan-revise-"+st.reqID, m.PlanReviseButton(), "", "esc", action.ToneOutline, ak.answering, func() { a.setPlanRevising(st, true) })
				}
			})
			ui.Spacer().Style(s.MinWidth(0))
			a.buildPlanHandoffSplit(st, m, planBtn)
			ui.Row().Key(paneScopedKey(st.cp, "plan-main-actions-"+st.reqID)).Style(s.NoShrink(true), s.Gap(8), s.Align(s.Center)).Children(func() {
				if rs.editing {
					notesTip := ""
					if ak.commentCount > 0 {
						notesTip = m.PlanNotesOnAcceptTip(ak.commentCount)
					}
					planBtn(
						"plan-accept-"+st.reqID, m.PlanAcceptButton(), notesTip, "",
						action.ToneOutline, ak.answering,
						func() { a.acceptPlanApproval(st, false, false) },
					)
					planBtn(
						"plan-send-revision-"+st.reqID, m.PlanSendRevisionButton(), "", "cmd-enter",
						action.TonePrimary, ak.answering || !rs.hasFeedback,
						func() { a.submitPlanRevision(st) },
					)
					return
				}
				if ak.autoAllowed {
					planBtn(
						"plan-accept-auto-"+st.reqID, m.PlanAcceptAutoButton(), "", "shift-cmd-enter",
						action.ToneOutline, ak.answering,
						func() { a.acceptPlanApproval(st, true, false) },
					)
				}
				planBtn(
					"plan-accept-"+st.reqID, m.PlanAcceptButton(), "", "cmd-enter",
					action.TonePrimary, ak.answering,
					func() { a.acceptPlanApproval(st, false, false) },
				)
			})
		})
	})
}

func (a *view) buildPlanHandoffSplit(st *planCardState, m locales.Messages, planBtn planActionBtnFunc) {
	handoffLabel, tip := m.PlanHandoffButton(), m.PlanHandoffModelDetail()
	models := a.app.Models
	var chosen *state.ComposerModel
	for i := range models {
		if st.rev.HandoffModel != "" && (models[i].Id == st.rev.HandoffModel || models[i].ModelID == st.rev.HandoffModel) {
			chosen, handoffLabel = &models[i], m.PlanHandoffWithModel(models[i].Name)
			break
		}
	}
	ui.Row().Key(paneScopedKey(st.cp, "plan-handoff-wrap-"+st.reqID)).Style(s.NoShrink(true), s.MaxWidth(s.Percent(100)), s.Gap(2), s.Align(s.Center)).Children(func() {
		planBtn("plan-handoff-"+st.reqID, handoffLabel, m.PlanHandoffTip(), "", action.ToneOutline, st.pa.Answering, func() { a.acceptPlanApproval(st, false, true) }).Style(
			s.Shrink(1), s.MinWidth(0), s.Overflow(s.Clip), s.Dynamic(func() s.Attr {
				if aw := st.metricsMemo.Get().actionsW; aw > 0 {
					return s.MaxWidth(max(float32(140), aw-34))
				}
				return s.Attr{}
			}))
		if len(models) == 0 {
			return
		}
		if chosen != nil {
			tip = chosen.Provider + " · " + chosen.Name
		} else if def, ok := a.app.ActiveModel(); ok {
			tip = def.Provider + " · " + def.Name + " · " + tip
		}
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        paneScopedKey(st.cp, "plan-model-btn-"+st.reqID),
			Label:      func() string { return m.PlanHandoffModelAria() },
			Tooltip:    func() string { return tip },
			Tone:       primitive.ToneBare,
			Radius:     primitive.RadiusBtn,
			Height:     theme.HeightMD,
			Padding:    s.Padding(0, 6),
			Justify:    s.Center,
			ShrinkZero: true,
			Disabled:   func() bool { return st.pa.Answering },
			Ref:        &st.rev.ModelBtnHandle,
			ExtraStyle: []s.Attr{
				s.Dynamic(func() s.Attr {
					cur := st.pal.Get()
					if st.pa.Answering {
						return s.Of(s.Opacity(0.42), s.Background(cur.Card))
					}
					bg, hover := cur.Card, s.Hover(s.Background(cur.CardHover))
					if st.mp.OpenSignal().Get() {
						bg, hover = cur.Elevated, s.Attr{}
					}
					return s.Of(theme.HoverAttr(cur.Animating), s.Background(bg), hover)
				}),
			},
			OnClick: func() {
				want := !st.rev.ModelMenuOpen
				if want {
					a.app.PaneScopeFor(st.cp).CloseTransientPopovers()
				}
				st.rev.ModelMenuOpen = want
				st.mp.SetOpen(want)
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Icon(icons.ChevronDown).Style(s.Width(12), s.Height(12), s.TextColor(palFaint(st.pal)))
			},
		})
	})
}
