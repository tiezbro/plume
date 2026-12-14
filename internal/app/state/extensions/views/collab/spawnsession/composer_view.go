// composer_view.go 实现 V08（BuildComposer）：主输入框上方关联会话联动条（composer_above / spawn-composer-above），
// 消费 composer.updated 完整业务状态，回退询问态复用共用磨砂可折叠 OfferCard，并按 v.SessionID 严格隔离且与 V06 排他决策。
package spawnsession

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const maxComposerChildLinks = 4

type composerViewState struct {
	offerSig          *ui.Signal[offerCardPayload]
	linkSig           *ui.Signal[spawnLinkPayload]
	childrenSig       *ui.Signal[[]spawnLinkPayload]
	worktreeSig       *ui.Signal[*pluginapi.WorktreeStatusResponse]
	coordRevSig       *ui.Signal[uint64]
	busyOfferIDSig    *ui.Signal[string]
	offerCollapsedSig *ui.Signal[bool]
	offerModelSig     *ui.Signal[string]
	offerEffortSig    *ui.Signal[string]
	offerEffortOpen   *ui.Signal[bool]
	offerExpiresAtSig *ui.Signal[time.Time]
	offerExpiredSig   *ui.Signal[bool]
	offerErrSig       *ui.Signal[string]
	linkErrSig        *ui.Signal[string]
	offerModelDirty   bool
	disposed          bool
}

// BuildComposer 渲染主输入框上方联动条（V08：composer_above / spawn-composer-above）。
// 消费 composer.updated 完整业务状态 {offer?, link?, worktree?}（空对象时隐藏），按 v.SessionID 严格隔离，
// 回退态复用与 V06 一致的磨砂可折叠 OfferCard（经 deps.ModelPicker 选模型），并与 V06 保持同请求排他决策。
func BuildComposer(v pluginsurface.View, deps Deps) {
	r := theme.Reader()
	uiCtx := currentUIContext()
	reducedFn := theme.ReducedOf(r)
	st := &composerViewState{
		offerSig:          ui.NewSignal(offerCardPayload{}),
		linkSig:           ui.NewSignal(spawnLinkPayload{}),
		childrenSig:       ui.NewSignalFunc([]spawnLinkPayload(nil), slices.Equal),
		worktreeSig:       ui.NewSignal[*pluginapi.WorktreeStatusResponse](nil),
		coordRevSig:       ui.NewSignal[uint64](0),
		busyOfferIDSig:    ui.NewSignal(""),
		offerCollapsedSig: ui.NewSignal(false),
		offerModelSig:     ui.NewSignal(""),
		offerEffortSig:    ui.NewSignal(""),
		offerEffortOpen:   ui.NewSignal(false),
		offerExpiresAtSig: ui.NewSignal(time.Time{}),
		offerExpiredSig:   ui.NewSignal(false),
		offerErrSig:       ui.NewSignal(""),
		linkErrSig:        ui.NewSignal(""),
	}

	if initPayload, ok := parseComposerPayload(v.InitialContext); ok {
		applyComposerStateInitial(v.SessionID, uiCtx, st, initPayload)
	}

	unsubCoord := offerCoord.subscribe(func() {
		if st.disposed {
			return
		}
		st.coordRevSig.Update(func(n uint64) uint64 { return n + 1 })
	})

	var unsubEvents func()
	if v.Subscribe != nil {
		unsubEvents = v.Subscribe(func(topic string, payload json.RawMessage) {
			if st.disposed || strings.TrimSpace(topic) != topicComposerUpdated {
				return
			}
			parsed, ok := parseComposerPayload(payload)
			if !ok {
				return
			}
			applyComposerStateLive(v.SessionID, uiCtx, st, parsed)
		})
	}

	ui.OnCleanup(func() {
		st.disposed = true
		if unsubEvents != nil {
			unsubEvents()
		}
		unsubCoord()
	})

	onOfferExpired := func() {
		if st.disposed {
			return
		}
		cur := st.offerSig.Peek()
		offerCoord.markSettled(firstNonEmpty(cur.SessionID, v.SessionID), cur.id())
		st.offerEffortOpen.Set(false)
	}
	expiryMemo := mountOfferExpiryMemo(st.offerExpiresAtSig, st.offerExpiredSig, &st.disposed, onOfferExpired)

	panePfx := ""
	if pid := strings.TrimSpace(v.PaneID); pid != "" {
		panePfx = pid + "-"
	}
	stripKey := "spawn-composer-" + panePfx + firstNonEmpty(v.SessionID, v.SurfaceID, "above")

	visibleOffer := func() (offerCardPayload, bool) {
		_ = st.coordRevSig.Get()
		offer := st.offerSig.Get()
		oid := offer.id()
		if oid == "" || !offer.isPending() {
			return offerCardPayload{}, false
		}
		if st.offerExpiredSig.Get() || isTimestampExpiredFor(uiCtx, st.offerExpiresAtSig.Get()) {
			return offerCardPayload{}, false
		}
		sid := firstNonEmpty(offer.SessionID, v.SessionID)
		if offerCoord.isHostedByOfferView(v.WindowID, v.PaneID, sid, oid) {
			return offerCardPayload{}, false
		}
		if st.busyOfferIDSig.Get() != oid && offerCoord.isOfferBusyOrSettled(sid, oid) {
			return offerCardPayload{}, false
		}
		return offer, true
	}

	hasLinkStrip := func() bool {
		link := st.linkSig.Get()
		children := st.childrenSig.Get()
		wt := st.worktreeSig.Get()
		if hasOriginTarget(v.SessionID, link) {
			return true
		}
		if len(collectVisibleChildren(v.SessionID, link, children)) > 0 {
			return true
		}
		wtText, _ := formatWorktreeBadge(wt, link.WorktreeBranch)
		return wtText != ""
	}

	submitOffer := func(method string) {
		if st.disposed || st.busyOfferIDSig.Peek() != "" || v.Call == nil {
			return
		}
		offer := st.offerSig.Peek()
		oid := offer.id()
		if oid == "" || !offer.isPending() {
			return
		}
		if st.offerExpiredSig.Peek() || isTimestampExpiredFor(uiCtx, st.offerExpiresAtSig.Peek()) {
			st.offerSig.Set(offerCardPayload{})
			return
		}
		sid := firstNonEmpty(offer.SessionID, v.SessionID)
		if offerCoord.isHostedByOfferView(v.WindowID, v.PaneID, sid, oid) {
			return
		}

		st.busyOfferIDSig.Set(oid)
		st.offerErrSig.Set("")
		st.offerEffortOpen.Set(false)
		if !offerCoord.beginDecision(sid, oid) {
			st.busyOfferIDSig.Set("")
			if offerCoord.isOfferSettled(sid, oid) {
				st.offerSig.Set(offerCardPayload{})
			}
			return
		}

		meta := cardActionMeta{
			OfferID:    oid,
			ProposalID: firstNonEmpty(offer.ProposalID, oid),
			SessionID:  sid,
		}
		if method == rpcOfferAccept {
			wt := offer.UseWorktree
			meta.UseWorktree = &wt
			meta.Model = strPtr(strings.TrimSpace(st.offerModelSig.Peek()))
			meta.ThinkingEffort = strPtr(normalizeEffort(st.offerEffortSig.Peek()))
		}

		v.Call(method, marshalArgs(meta), func(_ json.RawMessage, err error) {
			if err != nil {
				offerCoord.finishDecision(sid, oid, false)
				if !st.disposed {
					st.busyOfferIDSig.Set("")
					st.offerErrSig.Set(err.Error())
				}
				return
			}
			offerCoord.finishDecision(sid, oid, true)
			if !st.disposed {
				st.busyOfferIDSig.Set("")
				st.offerSig.Set(offerCardPayload{})
				st.offerExpiresAtSig.Set(time.Time{})
				st.offerErrSig.Set("")
			}
		})
	}

	offerDisabled := func() bool {
		return st.busyOfferIDSig.Get() != "" || st.offerExpiredSig.Get()
	}

	ui.Show(func() bool {
		_, hasOffer := visibleOffer()
		return hasOffer || hasLinkStrip() || st.linkErrSig.Get() != ""
	}, func() {
		ui.Column().Key(stripKey).Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
			ui.Show(func() bool {
				_, ok := visibleOffer()
				return ok
			}, func() {
				renderFrostedOfferCard(r, frostedOfferCardSpec{
					key:               stripKey + "-offer",
					sessionID:         v.SessionID,
					hostManagedMotion: false,
					titleFn:           func() string { return strings.TrimSpace(st.offerSig.Get().Title) },
					collapsedSig:      st.offerCollapsedSig,
					modelSig:          st.offerModelSig,
					effortSig:         st.offerEffortSig,
					effortOpen:        st.offerEffortOpen,
					expiredSig:        st.offerExpiredSig,
					errSig:            st.offerErrSig,
					expiryMemo:        expiryMemo,
					disabledFn:        offerDisabled,
					reducedFn:         reducedFn,
					deps:              deps,
					onModelChoose: func(chosen string) {
						if st.disposed || st.busyOfferIDSig.Peek() != "" || st.offerExpiredSig.Peek() {
							return
						}
						next := strings.TrimSpace(chosen)
						st.offerModelDirty = true
						st.offerModelSig.Set(next)
						if clamped, changed := clampEffortForModel(st.offerEffortSig.Peek(), deps.ResolveThinking, v.SessionID, next); changed {
							st.offerEffortSig.Set(clamped)
						}
					},
					onDecision: submitOffer,
				})
			})

			ui.Show(hasLinkStrip, func() {
				renderComposerLinkStrip(r, v, st, stripKey+"-link")
			})

			ui.Show(func() bool { return st.linkErrSig.Get() != "" }, func() {
				ui.Text(st.linkErrSig.Get).Style(
					s.FontSize(theme.FontCaption),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
				)
			})
		})
	})
}

func renderComposerLinkStrip(
	r ui.Reader[theme.Palette],
	v pluginsurface.View,
	st *composerViewState,
	keyPrefix string,
) {
	openTarget := func(targetSID, propID string) {
		if st.disposed {
			return
		}
		st.linkErrSig.Set("")
		invokeOpenSession(v, targetSID, propID, func(msg string) {
			if !st.disposed {
				st.linkErrSig.Set(msg)
			}
		})
	}

	ui.Row().Key(keyPrefix).Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Padding(theme.Space6, theme.Space10),
		s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Show(func() bool { return hasOriginTarget(v.SessionID, st.linkSig.Get()) }, func() {
			display.Badge(display.BadgeSpec{
				Key:  keyPrefix + "-origin-badge",
				Text: textOriginBadge,
				Tone: display.BadgeInfo,
				Dot:  true,
			})
			buildSpawnActionBtn(r, spawnBtnSpec{
				key:      keyPrefix + "-back-origin",
				label:    textBackToOrigin,
				tooltip:  textOpenSessionTip,
				icon:     icons.CornerLeftUp,
				iconSize: 13,
				height:   theme.HeightSM,
				fontSize: theme.FontCaption,
				onClick: func() {
					link := st.linkSig.Peek()
					target := firstNonEmpty(link.CallIn, link.OriginSessionID)
					openTarget(target, firstNonEmpty(link.ProposalID, link.ToolCallID))
				},
			})
		})

		ui.DynamicOn(func() struct {
			text string
			tone display.BadgeTone
		} {
			link := st.linkSig.Get()
			wt := st.worktreeSig.Get()
			txt, tone := formatWorktreeBadge(wt, link.WorktreeBranch)
			return struct {
				text string
				tone display.BadgeTone
			}{text: txt, tone: tone}
		}, func(wb struct {
			text string
			tone display.BadgeTone
		}) {
			if wb.text == "" {
				return
			}
			display.Badge(display.BadgeSpec{
				Key:  keyPrefix + "-wt-badge",
				Text: func() string { return wb.text },
				Tone: wb.tone,
				Dot:  true,
			})
		})

		ui.DynamicOn(func() string {
			kids := collectVisibleChildren(v.SessionID, st.linkSig.Get(), st.childrenSig.Get())
			if len(kids) == 0 {
				return ""
			}
			var b strings.Builder
			for _, ch := range kids {
				b.WriteString(ch.ChildSessionID)
				b.WriteByte('|')
				b.WriteString(ch.Title)
				b.WriteByte('|')
				b.WriteString(ch.Status)
				b.WriteByte(';')
			}
			return b.String()
		}, func(_ string) {
			kids := collectVisibleChildren(v.SessionID, st.linkSig.Peek(), st.childrenSig.Peek())
			if len(kids) == 0 {
				return
			}
			if len(kids) > 1 {
				cnt := len(kids)
				display.Badge(display.BadgeSpec{
					Key:  keyPrefix + "-count",
					Text: func() string { return textLinkedCount(cnt) },
					Tone: display.BadgeNeutral,
				})
			}
			limit := min(len(kids), maxComposerChildLinks)
			for i := 0; i < limit; i++ {
				ch := kids[i]
				labelText := firstNonEmpty(ch.Title, ch.Name, ch.ChildSessionID)
				statusRaw := ch.Status
				propID := firstNonEmpty(ch.ProposalID, ch.ToolCallID)
				childSID := ch.ChildSessionID
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:     keyPrefix + "-child-" + childSID,
					Label:   func() string { return labelText + " · " + linkStatusLabel(statusRaw) },
					Tooltip: textOpenSessionTip,
					Tone:    primitive.ToneSoft,
					Radius:  primitive.RadiusBtn,
					Height:  theme.HeightSM,
					Padding: s.Padding(0, theme.Space8),
					Align:   s.Center,
					OnClick: func() {
						openTarget(childSID, propID)
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
							ui.Text(func() string { return labelText + " · " + linkStatusLabel(statusRaw) }).Style(
								s.FontSize(theme.FontCaption),
								s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
								s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(220),
							)
							ui.Icon(icons.ArrowUpRight).Style(
								s.Width(12), s.Height(12), s.NoShrink(true),
								s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
							)
						})
					},
				})
			}
		})
	})
}

func applyComposerStateInitial(viewSessionID string, uiCtx *ui.Context, st *composerViewState, payload composerStatePayload) {
	if !acceptsComposerPayload(viewSessionID, payload) {
		return
	}
	offer, link, children, wt := filterComposerPayload(viewSessionID, payload)
	exp := resolveOfferExpiry(time.Time{}, offer.ExpiresAt)
	st.offerSig = ui.NewSignal(offer)
	st.linkSig = ui.NewSignal(link)
	st.childrenSig = ui.NewSignalFunc(children, slices.Equal)
	st.worktreeSig = ui.NewSignal(wt)
	st.offerModelSig = ui.NewSignal(strings.TrimSpace(offer.Model))
	st.offerEffortSig = ui.NewSignal(normalizeEffort(offer.ThinkingEffort))
	st.offerExpiresAtSig = ui.NewSignal(exp)
	st.offerExpiredSig = ui.NewSignal(isTimestampExpiredFor(uiCtx, exp))
}

func applyComposerStateLive(viewSessionID string, uiCtx *ui.Context, st *composerViewState, payload composerStatePayload) {
	if !acceptsComposerPayload(viewSessionID, payload) {
		return
	}
	offer, link, children, wt := filterComposerPayload(viewSessionID, payload)
	prevOffer := st.offerSig.Peek()
	exp := resolveOfferExpiry(time.Time{}, offer.ExpiresAt)

	st.offerSig.Set(offer)
	st.linkSig.Set(link)
	st.childrenSig.Set(children)
	st.worktreeSig.Set(wt)
	st.offerExpiresAtSig.Set(exp)
	st.offerExpiredSig.Set(isTimestampExpiredFor(uiCtx, exp))

	if offer.id() != prevOffer.id() {
		st.offerCollapsedSig.Set(false)
		st.offerModelDirty = false
		st.offerModelSig.Set(strings.TrimSpace(offer.Model))
		st.offerEffortSig.Set(normalizeEffort(offer.ThinkingEffort))
		st.offerEffortOpen.Set(false)
		st.offerErrSig.Set("")
	} else if !st.offerModelDirty && strings.TrimSpace(offer.Model) != "" {
		st.offerModelSig.Set(strings.TrimSpace(offer.Model))
	}
	if offer.id() == "" || !offer.isPending() {
		st.busyOfferIDSig.Set("")
		st.offerEffortOpen.Set(false)
	}
}

func acceptsComposerPayload(viewSessionID string, payload composerStatePayload) bool {
	vSID := strings.TrimSpace(viewSessionID)
	pSID := strings.TrimSpace(payload.SessionID)
	if vSID != "" && pSID != "" && vSID != pSID {
		return false
	}
	return true
}

func filterComposerPayload(
	viewSessionID string,
	payload composerStatePayload,
) (offerCardPayload, spawnLinkPayload, []spawnLinkPayload, *pluginapi.WorktreeStatusResponse) {
	vSID := strings.TrimSpace(viewSessionID)

	var offer offerCardPayload
	if payload.Offer != nil {
		o := *payload.Offer
		if vSID == "" || o.SessionID == "" || o.SessionID == vSID {
			offer = o
		}
	}

	var link spawnLinkPayload
	if payload.Link != nil {
		l := *payload.Link
		cSID := strings.TrimSpace(l.ChildSessionID)
		oSID := strings.TrimSpace(l.OriginSessionID)
		if vSID == "" || (cSID == "" && oSID == "") || cSID == vSID || oSID == vSID {
			link = l
		}
	}

	var children []spawnLinkPayload
	for _, ch := range payload.Children {
		cSID := strings.TrimSpace(ch.ChildSessionID)
		oSID := strings.TrimSpace(ch.OriginSessionID)
		if cSID == "" {
			continue
		}
		if vSID != "" && oSID != "" && oSID != vSID {
			continue
		}
		children = append(children, ch)
	}

	var wt *pluginapi.WorktreeStatusResponse
	if payload.Worktree != nil {
		w := *payload.Worktree
		if vSID == "" || w.SessionID == "" || w.SessionID == vSID {
			wt = &w
		}
	}
	return offer, link, children, wt
}

func hasOriginTarget(viewSessionID string, link spawnLinkPayload) bool {
	origin := firstNonEmpty(link.CallIn, link.OriginSessionID)
	if origin == "" {
		return false
	}
	vSID := strings.TrimSpace(viewSessionID)
	if vSID == "" {
		return strings.TrimSpace(link.ChildSessionID) == "" || link.ChildSessionID != origin
	}
	return origin != vSID && (link.ChildSessionID == "" || link.ChildSessionID == vSID)
}

func isHostHandedOffActiveStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "running", "working", "active", "waiting", "waiting_approval":
		return true
	default:
		return false
	}
}

func collectVisibleChildren(viewSessionID string, link spawnLinkPayload, children []spawnLinkPayload) []spawnLinkPayload {
	vSID := strings.TrimSpace(viewSessionID)
	seen := make(map[string]struct{}, len(children)+1)
	out := make([]spawnLinkPayload, 0, len(children)+1)

	add := func(item spawnLinkPayload) {
		cid := strings.TrimSpace(item.ChildSessionID)
		if cid == "" || (vSID != "" && cid == vSID) {
			return
		}
		// 运行中或等待审批的派生子会话已由宿主 HandedOffStrip 在待办卡片上方统一渲染，
		// 此处主动去重跳过，避免主输入框上方双条叠现。
		if isHostHandedOffActiveStatus(item.Status) {
			return
		}
		if _, dup := seen[cid]; dup {
			return
		}
		seen[cid] = struct{}{}
		out = append(out, item)
	}

	if link.ChildSessionID != "" && (vSID == "" || link.OriginSessionID == vSID) && !hasOriginTarget(vSID, link) {
		add(link)
	}
	for _, ch := range children {
		add(ch)
	}
	return out
}
