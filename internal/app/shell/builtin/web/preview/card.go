// card.go 实现 plume.preview 的 ChatCardContributor：
// 流式参数生成期显示无脚本静态草稿、预检诊断卡、已发布交互卡（静帧→点击激活、移入右侧面板停对话流、
// 应用失焦停帧、0.14s 拖宽防抖重排、旋钮栏与复制整页）。
package preview

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/preview"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type previewCardSnap struct {
	snap                                                                  domain.Snapshot
	blurred, movedToPanel, activeInChat, tweakOpen, hasTweaks, debouncing bool
	chatWV                                                                wvHandle
	liveWV                                                                *mygo.WebView
	posterBmp                                                             *ui.Bitmap
	lastErr                                                               string
	cardH, effW                                                           float32
}

type previewCardStageKey struct {
	snapID                                          string
	movedToPanel, blurred, activeInChat, debouncing bool
	liveWV                                          *mygo.WebView
	posterBmp                                       *ui.Bitmap
	cardH, effW                                     float32
}

// MatchToolCard 声明接管对话流内 preview 工具调用卡片渲染。
func (p *Plugin) MatchToolCard(req stateplugins.ToolCardReq) bool {
	return p.enabled.Load() && req.ToolName == domain.ToolName
}

// MatchDeliveryRow 本插件不覆盖投递行。
func (*Plugin) MatchDeliveryRow(_ stateplugins.DeliveryRowReq) bool { return false }

// BuildDeliveryRow 无操作。
func (*Plugin) BuildDeliveryRow(_ locales.Messages, _ stateplugins.DeliveryRowReq) {}

// BuildToolCard 根据流式草稿 / 离屏预检 / 已发布交互卡片三种阶段渲染对应原生卡片。
func (p *Plugin) BuildToolCard(_ locales.Messages, req stateplugins.ToolCardReq) {
	if !p.enabled.Load() {
		return
	}
	p.ensureSignals()
	p.RefreshSessionStatesOnMain()
	cardKey := fmt.Sprintf("preview-card-%s-%s", req.PaneID, req.CallID)

	// 1. 流式参数生成期：展示无脚本静态草稿，绝不执行任何脚本或拉起 WebView。
	if req.Pending && !req.Done {
		p.buildStreamingDraftCard(cardKey, req)
		return
	}

	var details domain.CardDetails
	_ = json.Unmarshal(req.Details, &details)
	if details.Check {
		p.buildCheckDiagnosticCard(cardKey, details, req)
		return
	}
	snap, ok := p.store.Get(details.SnapshotID)
	if !ok {
		p.buildFallbackSummaryCard(cardKey, details.Title, req.Summary, req.IsError)
		return
	}
	p.buildPublishedCard(cardKey, snap, req)
}

func (p *Plugin) buildStreamingDraftCard(cardKey string, req stateplugins.ToolCardReq) {
	r := theme.Reader()
	raw := strings.TrimSpace(req.Partial)
	if raw == "" {
		raw = strings.TrimSpace(string(req.Input))
	}
	title, htmlFrag := extractPartialStringField(raw, "title"), extractPartialStringField(raw, "html")
	if htmlFrag == "" {
		htmlFrag = raw
	}
	safeText := domain.StripScriptsForDraft(htmlFrag, 320)

	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })

	ui.Column().Key(cardKey+"-draft").Style(s.Width(s.Fill), s.Padding(theme.Space12), s.Gap(theme.Space8), s.BorderWidth(1), cardChromeAttr(r)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			ui.Icon(icons.LayoutGrid).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(accent))
			ui.Text(func() string {
				if title != "" {
					return title
				}
				return locales.PreviewWebPanelTitle()
			}).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.Grow(1), s.MinWidth(0))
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

func (p *Plugin) buildCheckDiagnosticCard(cardKey string, details domain.CardDetails, req stateplugins.ToolCardReq) {
	r := theme.Reader()
	tone, badgeTextFn := display.BadgeSuccess, locales.PreviewWebCheckPassed
	if !details.CheckedOK || req.IsError {
		tone, badgeTextFn = display.BadgeDanger, locales.PreviewWebCheckFailed
	}
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	ui.Column().Key(cardKey+"-check").Style(s.Width(s.Fill), s.Padding(theme.Space10, theme.Space12), s.Gap(theme.Space6), s.BorderWidth(1), cardChromeAttr(r)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			ui.Icon(icons.LayoutGrid).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(inkMuted))
			title := strings.TrimSpace(details.Title)
			if title == "" {
				title = details.SnapshotID
			}
			ui.Text(title).Style(s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.Grow(1), s.MinWidth(0))
			display.Badge(display.BadgeSpec{Key: cardKey + "-chk-badge", Text: badgeTextFn, Tone: tone, Dot: true})
		})
		for i, errMsg := range append(append([]string(nil), details.Exceptions...), details.ConsoleErrors...) {
			if i >= 4 {
				break
			}
			ui.Text("• "+errMsg).Style(s.FontSize(theme.FontCaption), s.TextColor(danger))
		}
	})
}

func (p *Plugin) samplePublishedCardSnap(c *ui.Context, sid string, initialSnap domain.Snapshot, reqW float32, pendingFactoryRebuild *bool) *previewCardSnap {
	p.inBuild = true
	defer func() { p.inBuild = false }()

	snap := initialSnap
	if latest, ok := p.store.Get(initialSnap.ID); ok {
		snap = latest
	}
	blurred, rt := p.hostMgr.IsAppBlurred(), p.hostMgr.cardSnapshot(snap.ID)
	chatWV := rt.chatWV
	factoryChanged := *pendingFactoryRebuild
	*pendingFactoryRebuild = false
	if blurred && chatWV != nil && !chatWV.IsDestroyed() {
		p.hostMgr.DeactivateChatToPoster(snap.ID, true)
		chatWV = nil
	} else if !blurred && rt.activeInChat && !rt.movedToPanel && (factoryChanged || chatWV == nil || chatWV.IsDestroyed()) {
		p.hostMgr.ActivateInChatForSession(sid, snap.ID)
		rt = p.hostMgr.cardSnapshot(snap.ID)
		chatWV = rt.chatWV
	}

	var liveWV *mygo.WebView
	if rt.activeInChat && !blurred && !rt.movedToPanel && chatWV != nil && !chatWV.IsDestroyed() {
		liveWV = chatWV.WebView()
	}
	var effW float32
	var debouncing bool
	if liveWV != nil {
		now := time.Now()
		if c != nil {
			now = c.Now()
		}
		effW, debouncing = p.hostMgr.ResolveDebouncedWidth(snap.ID, false, reqW, now)
		if debouncing && c != nil {
			ui.OnCleanup(c.After(domain.ResizeDebounce, func() { p.bumpUI() }))
		}
	} else {
		p.hostMgr.CommitWidth(snap.ID, false, reqW)
	}

	cardH := min(float32(max(snap.Height, 320)), float32(640))
	return &previewCardSnap{
		snap: snap, blurred: blurred, movedToPanel: rt.movedToPanel, activeInChat: rt.activeInChat,
		chatWV: chatWV, liveWV: liveWV, posterBmp: rt.posterBmp,
		tweakOpen: rt.tweakOpen, hasTweaks: snap.Tweak != nil && len(snap.Tweak.Groups) > 0,
		lastErr: rt.lastErr, cardH: cardH, effW: effW, debouncing: debouncing,
	}
}

func (p *Plugin) buildPublishedCard(cardKey string, initialSnap domain.Snapshot, req stateplugins.ToolCardReq) {
	c, r := ui.Current(), theme.Reader()
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		sid = strings.TrimSpace(initialSnap.SessionID)
	}
	if sid == "" && p.app != nil {
		sid = p.app.ActiveSessionID()
	}
	sessionSnaps := p.store.ListForSession(sid)
	snapIDs, seenSelf := make([]string, 0, len(sessionSnaps)+1), false
	for _, sn := range sessionSnaps {
		snapIDs = append(snapIDs, sn.ID)
		if sn.ID == initialSnap.ID {
			seenSelf = true
		}
	}
	if !seenSelf {
		snapIDs = append(snapIDs, initialSnap.ID)
	}
	popout, windowID, reqFactory := resolveChatWebViewTarget(p.app, req)
	pendingFactoryRebuild := p.hostMgr.SyncChatFactory(sid, popout, windowID, reqFactory, snapIDs)

	notifVer := ui.NewSignal(p.uiNotif.Version())
	ui.OnCleanup(p.uiNotif.Watch(c, func() { notifVer.Set(p.uiNotif.Version()) }))
	revFn := func() [2]uint64 { return [2]uint64{p.uiRev.Get(), notifVer.Get()} }

	stateMemo := ui.NewMemo(func() *previewCardSnap {
		_ = revFn()
		return p.samplePublishedCardSnap(c, sid, initialSnap, req.Width, &pendingFactoryRebuild)
	})
	stageMemo := ui.NewMemo(func() previewCardStageKey {
		st := stateMemo.Get()
		return previewCardStageKey{
			snapID: st.snap.ID, movedToPanel: st.movedToPanel, blurred: st.blurred, activeInChat: st.activeInChat,
			liveWV: st.liveWV, posterBmp: st.posterBmp, cardH: st.cardH, effW: st.effW, debouncing: st.debouncing,
		}
	})

	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	ui.Column().Key(cardKey).Style(s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip), cardChromeAttr(r)).Children(func() {
		// 卡片顶栏（常驻挂载，不因旋钮开关或值变化重建）。
		ui.Row().Key(cardKey+"-hdr").Style(
			s.Width(s.Fill), s.Height(36), s.Padding(0, theme.Space10), s.Gap(theme.Space6),
			s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
			s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			ui.Icon(icons.LayoutGrid).Style(s.Width(14), s.Height(14), s.TextColor(accent), s.NoShrink(true))
			ui.Text(func() string { return stateMemo.Get().snap.Title }).Style(
				s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
			)
			ui.Show(func() bool { return stateMemo.Get().hasTweaks }, func() {
				action.Button(action.ButtonSpec{
					Key:   cardKey + "-tweak-btn",
					Label: locFn(locales.Messages.PreviewWebTweakToggle),
					Icon:  icons.Sliders,
					Tone:  action.ToneGhost,
					Size:  action.SizeXS,
					OnClick: func() {
						st := stateMemo.Peek()
						p.hostMgr.setTweakOpen(st.snap.ID, !st.tweakOpen)
						p.bumpUI()
					},
				})
			})
			action.IconButton(action.IconSpec{
				Key:        cardKey + "-copy-png",
				Icon:       icons.Copy,
				Label:      locFn(locales.Messages.PreviewWebCopyFullPage),
				Tooltip:    locFn(locales.Messages.PreviewWebCopyFullPage),
				Size:       theme.HeightSM,
				IconSize:   13,
				ShrinkZero: true,
				OnClick:    func() { p.copyFullPageAsync(stateMemo.Peek().snap.ID, locNow()) },
			})
			action.IconButton(action.IconSpec{
				Key:        cardKey + "-move-panel",
				Icon:       icons.SquareArrowOutUpRight,
				Label:      locFn(locales.Messages.PreviewWebMoveToPanel),
				Tooltip:    locFn(locales.Messages.PreviewWebMoveToPanel),
				Size:       theme.HeightSM,
				IconSize:   13,
				ShrinkZero: true,
				OnClick:    func() { p.openInRightPanel(stateMemo.Peek().snap) },
			})
		})

		ui.DynamicOn(stageMemo.Get, func(sk previewCardStageKey) { p.buildCardStage(r, cardKey, sid, sk) })

		ui.DynamicOn(func() string { return stateMemo.Get().lastErr }, func(errText string) {
			if errText == "" {
				return
			}
			ui.Row().Key(cardKey+"-err").Style(
				s.Width(s.Fill), s.Padding(theme.Space6, theme.Space10),
				s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger.Alpha(0.10) })),
			).Children(func() { ui.Text(errText).Style(s.FontSize(theme.FontCaption), s.TextColor(danger)) })
		})

		showTweakBar := func() bool {
			st := stateMemo.Get()
			return st.hasTweaks && st.tweakOpen && !st.movedToPanel
		}
		ui.Show(showTweakBar, func() {
			p.buildTweakBar(r, cardKey, stateMemo.Peek().snap, revFn)
		})
	})
}

func (p *Plugin) buildCardStage(r ui.Reader[theme.Palette], cardKey, sessionID string, sk previewCardStageKey) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	sidebarBg := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Sidebar })

	if sk.movedToPanel {
		ui.Row().Key(cardKey+"-moved").Style(s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space10), s.Align(s.Center), s.Background(sidebarBg)).Children(func() {
			ui.Icon(icons.Columns).Style(s.Width(16), s.Height(16), s.TextColor(accent), s.NoShrink(true))
			ui.Text(locFn(locales.Messages.PreviewWebMovedToPanelNotice)).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.Grow(1), s.MinWidth(0))
			action.Button(action.ButtonSpec{
				Key:   cardKey + "-return",
				Label: locFn(locales.Messages.PreviewWebReturnToChat),
				Tone:  action.ToneOutline,
				Size:  action.SizeXS,
				OnClick: func() {
					p.hostMgr.ReturnFromPanel(sk.snapID)
					p.bumpUI()
				},
			})
		})
		return
	}
	if sk.liveWV != nil {
		markGesture := func(ev ui.InputEvent) {
			if isRealGestureEvent(ev) {
				p.hostMgr.MarkUserGesture(sk.snapID)
			}
		}
		wvWidthAttr := s.Width(s.Fill)
		if sk.effW > 0 && sk.debouncing {
			wvWidthAttr = s.Width(sk.effW)
		}
		ui.Column().Key(cardKey+"-wv-wrap").Style(s.Width(s.Fill), s.Height(sk.cardH), s.Overflow(s.Clip)).ObserveInput(markGesture).Children(func() {
			ui.WebView(sk.liveWV).Key(cardKey+"-wv").Style(wvWidthAttr, s.Height(sk.cardH)).ObserveInput(markGesture)
		})
		return
	}

	// 未激活、窗口失焦或无原生 WebView：有静帧海报时全幅居中铺底、右下角叠放轻量悬浮激活胶囊。
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        cardKey + "-poster",
		Label:      locFn(locales.Messages.PreviewWebClickToActivate),
		Tone:       primitive.ToneBare,
		FillWidth:  true,
		Height:     min(sk.cardH, 300),
		Justify:    s.Center,
		Align:      s.Center,
		ExtraStyle: []s.Attr{s.Overflow(s.Clip), s.Background(sidebarBg), theme.HoverOf(r)},
		OnClick: func() {
			p.hostMgr.ActivateInChatForSession(sessionID, sk.snapID)
			p.bumpUI()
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
				if !mygo.WebViewAvailable() {
					return locales.PreviewWebUnavailable()
				}
				return locales.PreviewWebClickToActivate()
			}
			pillAttrs := []s.Attr{
				s.ZIndex(1), s.Align(s.Center), s.Gap(theme.Space6), s.Padding(theme.Space4, theme.Space10), s.BorderWidth(1),
				s.Dynamic(func() s.Attr {
					cur := r.Get()
					bg := cur.Card.Alpha(0.84)
					if st.Hovered() {
						bg = cur.Card.Alpha(0.96)
					}
					return s.Of(s.Radius(min(cur.RPill, float32(14))), s.BorderColor(cur.LineSoft), s.Background(bg), theme.HoverAttr(cur.Animating))
				}),
			}
			if sk.posterBmp != nil {
				pillAttrs = append(pillAttrs, s.Position(s.Absolute), s.Right(10), s.Bottom(10))
			}
			ui.Row().Key(cardKey + "-poster-badge").Style(pillAttrs...).IgnoreInput(true).Children(func() {
				ui.Icon(icons.Play).Style(s.Width(12), s.Height(12), s.TextColor(accent), s.NoShrink(true))
				ui.Text(labelFn).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true))
			})
		},
	})
}

func isRealGestureEvent(ev ui.InputEvent) bool {
	switch ev.Kind {
	case ui.InputPointerDown, ui.InputKeyDown:
		return true
	case ui.InputPointerUp:
		return !ev.Canceled
	default:
		return false
	}
}

func (p *Plugin) buildFallbackSummaryCard(cardKey, title, summary string, isErr bool) {
	r := theme.Reader()
	ui.Column().Key(cardKey+"-fb").Style(s.Width(s.Fill), s.Padding(theme.Space10, theme.Space12), s.Gap(theme.Space4), s.BorderWidth(1), cardChromeAttr(r)).Children(func() {
		ui.Text(func() string {
			if strings.TrimSpace(title) != "" {
				return title
			}
			return locales.PreviewWebPanelTitle()
		}).Style(s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })))
		if summary != "" {
			ui.Text(summary).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				if isErr {
					return cur.Danger
				}
				return cur.InkMuted
			})))
		}
	})
}
