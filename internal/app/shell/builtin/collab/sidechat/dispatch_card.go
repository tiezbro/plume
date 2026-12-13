// dispatch_card.go 实现对齐 Electron DispatchCard 的交办提案卡：待选态为一列 34px 整行去处（含开新会话行尾内联送回开关与模型选择），选定后收束为单行过程行。
package sidechat

import (
	"context"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	sidechatdomain "plume/internal/plugin/builtin/collab/sidechat"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// MatchToolCard 声明接管 dispatch_task 工具调用卡片的原生交互渲染。
func (p *Plugin) MatchToolCard(req stateplugins.ToolCardReq) bool {
	return p.enabled.Load() && req.ToolName == sidechatdomain.ToolDispatchTask
}

// MatchDeliveryRow 侧边聊天不接管通用后台投递行。
func (p *Plugin) MatchDeliveryRow(_ stateplugins.DeliveryRowReq) bool { return false }

// BuildDeliveryRow 保持空实现。
func (p *Plugin) BuildDeliveryRow(_ locales.Messages, _ stateplugins.DeliveryRowReq) {
}

type dispatchViewPhase struct {
	enabled     bool
	dest        string
	targetID    string
	targetTitle string
	running     bool
	failed      bool
	errText     string
}

type dispatchModeKey struct {
	mode     uint8 // 0=disabled, 1=pending, 2=resolved-jump, 3=resolved-static
	targetID string
}

type peerRowItem struct {
	id    string
	title string
}

// BuildToolCard 在侧边聊天转录中渲染对齐 Electron 的提案卡（待选为整行列表，选定后收束为单行过程行）。
func (p *Plugin) BuildToolCard(m locales.Messages, req stateplugins.ToolCardReq) {
	if !p.enabled.Load() {
		return
	}
	r := theme.Reader()
	c := currentUIContext()
	readM := kit.ReadLocalesForUI(c, m)
	readTr := readSideMessages(c, m)
	payload := parseDispatchPayload(req)
	if payload.ParentID == "" {
		payload.ParentID = p.resolveTopParentID(req.SessionID)
	}
	stateKey := "dispatch-" + req.SessionID + "-" + req.CallID
	cardKey := stateKey
	if pid := strings.TrimSpace(req.PaneID); pid != "" {
		cardKey = "dispatch-" + pid + "-" + req.SessionID + "-" + req.CallID
	}
	st := p.dispatchCardState(stateKey, payload)
	stRev := st.ensureRev()
	revSig := p.mountUISignal()

	phaseMemo := ui.NewMemo(func() dispatchViewPhase {
		_ = revSig.Get()
		_ = stRev.Get()
		if p.app != nil {
			_ = p.app.Signals.Watch(kit.DomainChat)
		}
		if !p.enabled.Load() {
			return dispatchViewPhase{}
		}
		ph := dispatchViewPhase{
			enabled:     true,
			dest:        st.Destination,
			targetID:    st.TargetSessionID,
			targetTitle: st.TargetTitle,
		}
		if st.Destination == "new" {
			ph.running, ph.failed, ph.errText = p.inspectDispatchedNewSession(st)
		}
		return ph
	})

	ui.DynamicOn(func() dispatchModeKey {
		ph := phaseMemo.Get()
		if !ph.enabled {
			return dispatchModeKey{}
		}
		if ph.dest == "" {
			return dispatchModeKey{mode: 1}
		}
		if ph.targetID != "" && (ph.dest == "new" || ph.dest == "existing") {
			return dispatchModeKey{mode: 2, targetID: ph.targetID}
		}
		return dispatchModeKey{mode: 3}
	}, func(mk dispatchModeKey) {
		switch mk.mode {
		case 1:
			p.buildPendingDispatchCard(r, readM, readTr, cardKey, payload.Title, payload, st, revSig, stRev)
		case 2:
			p.buildResolvedDispatchRow(r, readTr, cardKey, payload.Title, st, phaseMemo, mk.targetID, true)
		case 3:
			p.buildResolvedDispatchRow(r, readTr, cardKey, payload.Title, st, phaseMemo, "", false)
		}
	})
}

func (p *Plugin) buildPendingDispatchCard(
	r ui.Reader[theme.Palette],
	readM func() locales.Messages,
	readTr func() sideMessages,
	cardKey, rawTitle string,
	payload sidechatdomain.DispatchCardPayload,
	st *dispatchCardUIState,
	revSig, stRev *ui.Signal[uint64],
) {
	ui.Column().Key(cardKey).Style(
		s.Width(s.Fill), s.MaxWidth(420), s.BorderWidth(1), s.Padding(10, 12),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card.Alpha(0.30)), s.BorderColor(cur.Line))
		}),
	).Children(func() {
		ui.Row().Key(cardKey+"-hdr").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			ui.Icon(icons.Forward).Style(s.Width(14), s.Height(14), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.NoShrink(true))
			titleStyle := s.Of(
				s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			)
			if rawTitle != "" {
				ui.Text(rawTitle).Style(titleStyle)
			} else {
				ui.Text(func() string { return readTr().DispatchCardBadge() }).Style(titleStyle)
			}
		})
		if inst := strings.TrimSpace(payload.Instruction); inst != "" {
			ui.Text(inst).Style(
				s.Margin(2, 0, 0, 0), s.FontSize(theme.FontCaption),
				s.LineHeight(1.45), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.MaxLines(3),
			).Tooltip(inst)
		}
		p.buildDispatchDestinations(r, readM, readTr, cardKey, payload, st, revSig, stRev)
	})

	p.buildModelPickerPopover(cardKey+"-model-pop", &st.mp, func() string {
		_ = stRev.Get()
		return st.ModelID
	}, func() string { return readTr().DispatchModelInherit() }, func(id string) {
		st.ModelID = id
		st.bump()
	}, func() {
		st.bump()
	})

	overlay.PopoverHost(func() bool {
		_ = stRev.Get()
		return st.EffortMenuOpen
	}, overlay.PopoverHostOptions{}, func() {
		p.buildEffortPickerPopover(readM, cardKey+"-effort-pop", st.effortAnchor, st.ThinkingEffort, ui.Untrack(readTr).DispatchEffortInherit(), func(eff string) {
			st.ThinkingEffort = eff
			st.EffortMenuOpen = false
			st.bump()
		}, func() {
			st.EffortMenuOpen = false
			st.bump()
		})
	})
}

func (p *Plugin) buildDispatchDestinations(
	r ui.Reader[theme.Palette],
	readM func() locales.Messages,
	readTr func() sideMessages,
	cardKey string,
	payload sidechatdomain.DispatchCardPayload,
	st *dispatchCardUIState,
	revSig, stRev *ui.Signal[uint64],
) {
	appReduced := !theme.IsBound() && p.app != nil && p.app.ReduceMotion()
	anyBusy := func() bool {
		_ = stRev.Get()
		return st.BusyDest != ""
	}
	isBusy := func(dest string) func() bool {
		return func() bool {
			_ = stRev.Get()
			return st.BusyDest == dest
		}
	}
	peersMemo := ui.NewMemoFunc(func() []peerRowItem {
		_ = revSig.Get()
		if p.app != nil {
			_ = p.app.Signals.Watch(kit.DomainChat)
		}
		peers := p.listSideChatSpawnedSessions(context.Background(), payload.ChildID)
		if len(peers) == 0 {
			return nil
		}
		items := make([]peerRowItem, len(peers))
		for i, peer := range peers {
			title := strings.TrimSpace(peer.Title)
			if title == "" {
				title = peer.ID
			}
			items[i] = peerRowItem{id: peer.ID, title: title}
		}
		return items
	}, slices.Equal)

	ui.Column().Key(cardKey+"-dests").Style(
		s.Width(s.Fill), s.Margin(theme.Space10, 0, 0, 0), s.Gap(theme.Space4),
	).Children(func() {
		// 1. 交给主会话
		buildDispatchDestRow(r, cardKey+"-to-main", icons.Forward,
			func() string { return readTr().DispatchToMain() },
			func() string { return readTr().DispatchToMainTip() },
			isBusy("main"), anyBusy, appReduced, nil, func() {
				p.dispatchToMain(payload, st)
			})

		// 2. 仅列出由当前这段侧边聊天打开且未归档的会话；点击向当前侧边聊天发消息触发 send_to_session。
		ui.For(peersMemo, func(it peerRowItem) string { return it.id }, func(it peerRowItem) {
			target := session.Summary{ID: it.id, Title: it.title}
			buildDispatchDestRow(r, cardKey+"-peer-"+it.id, icons.Repeat,
				func() string { return readTr().DispatchContinue(it.title) },
				func() string { return readTr().DispatchContinueTip() },
				isBusy("existing:"+it.id), anyBusy, appReduced, nil, func() {
					p.dispatchToExistingPeer(target, payload, st, ui.Untrack(readTr))
				})
		})

		// 3. 开新会话（行尾内联「做完送回」、模型选择与思考档位选择）
		p.buildNewSessionDestRow(r, readM, readTr, cardKey, payload, st, stRev, anyBusy, appReduced)

		// 4. 在这里做
		buildDispatchDestRow(r, cardKey+"-do-here", icons.MessageCircle,
			func() string { return readTr().DispatchDoHere() },
			func() string { return readTr().DispatchDoHereTip() },
			isBusy("here"), anyBusy, appReduced, nil, func() {
				p.dispatchDoHere(payload, st)
			})
	})
}

func (p *Plugin) buildNewSessionDestRow(
	r ui.Reader[theme.Palette],
	readM func() locales.Messages,
	readTr func() sideMessages,
	cardKey string,
	payload sidechatdomain.DispatchCardPayload,
	st *dispatchCardUIState,
	stRev *ui.Signal[uint64],
	disabledFn func() bool,
	appReduced bool,
) {
	enabledFn := func() bool { return !disabledFn() }
	reportOn := func() bool {
		_ = stRev.Get()
		return st.ReportBack
	}
	mdlOpenSig := st.mp.OpenSignal()

	buildDispatchDestRow(r, cardKey+"-to-new", icons.SquarePen,
		func() string { return readTr().DispatchToNew() },
		func() string { return readTr().DispatchToNewTip() },
		func() bool {
			_ = stRev.Get()
			return st.BusyDest == "new"
		}, disabledFn, appReduced, func() {
			ui.Row().Key(cardKey+"-new-controls").Style(s.NoShrink(true), s.Align(s.Center), s.Gap(2)).Children(func() {
				// 做完送回开关（图标按钮，对齐 Electron ComposerToggle size="sm" 26×26 iconOnly）
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:   cardKey + "-report-back",
					Label: func() string { return readTr().DispatchReportBack() },
					Tooltip: func() string {
						tr := readTr()
						if reportOn() {
							return tr.DispatchReportBackOnTip()
						}
						return tr.DispatchReportBackOffTip()
					},
					Tone:       primitive.ToneBare,
					Radius:     primitive.RadiusBtn,
					Width:      26,
					Height:     26,
					Justify:    s.Center,
					ShrinkZero: true,
					Disabled:   disabledFn,
					ExtraStyle: []s.Attr{
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							on := reportOn()
							en := enabledFn()
							attrs := make([]s.Attr, 0, 2)
							if on {
								attrs = append(attrs, s.Background(cur.AccentDim))
							}
							if en {
								hoverBg := cur.Elevated
								if on {
									hoverBg = cur.Accent.Alpha(0.15)
								}
								attrs = append(attrs, s.Hover(s.Background(hoverBg)))
							}
							return s.Of(attrs...)
						}),
						theme.HoverOf(r),
						s.Disabled(s.Opacity(0.42)),
					},
					OnClick: func() {
						st.ReportBack = !st.ReportBack
						st.bump()
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Icon(icons.CornerDownLeft).Style(
							s.Width(16), s.Height(16),
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								if reportOn() {
									return s.TextColor(cur.Accent)
								}
								if enabledFn() {
									return s.Of(s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.Ink)))
								}
								return s.TextColor(cur.InkFaint)
							}),
							theme.HoverOf(r),
						)
					},
				})

				p.buildNewSessionModelAndEffortControls(r, readM, readTr, cardKey, st, stRev, enabledFn, disabledFn, mdlOpenSig)
			})
		}, func() {
			p.dispatchToNewSession(payload, st)
		})
}
