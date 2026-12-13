// cards.go 实现 ChatCardContributor：按 Electron SpawnCard / HandOffCard 状态机渲染对话流内的过程行与轻建议卡。
package spawnsession

import (
	"encoding/json"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/collab/spawnsession"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// MatchToolCard 声明接管 spawn_session 与 hand_off_to_session 的对话流工具卡片渲染。
func (p *Plugin) MatchToolCard(req stateplugins.ToolCardReq) bool {
	if !p.enabled.Load() {
		return false
	}
	return req.ToolName == domain.ToolSpawnSession || req.ToolName == domain.ToolHandOffToSession
}

// MatchDeliveryRow 本插件不覆盖通用关联会话汇报折叠行，由宿主 cards.BuildDeliveryRow 统一渲染。
func (*Plugin) MatchDeliveryRow(_ stateplugins.DeliveryRowReq) bool { return false }

// BuildDeliveryRow 无操作（MatchDeliveryRow 恒为 false）。
func (*Plugin) BuildDeliveryRow(_ locales.Messages, _ stateplugins.DeliveryRowReq) {
}

// BuildToolCard 根据工具名分发渲染 SpawnCard 或 HandOffCard。
func (p *Plugin) BuildToolCard(m locales.Messages, req stateplugins.ToolCardReq) {
	if !p.enabled.Load() {
		return
	}
	r := theme.Reader()
	readTxt := readStringsForUI(currentUIContext(), m)
	switch req.ToolName {
	case domain.ToolSpawnSession:
		p.buildSpawnCard(r, m, readTxt, req)
	case domain.ToolHandOffToSession:
		p.buildHandOffCard(r, readTxt, req)
	}
}

type spawnCardPhaseKey struct {
	enabled        bool
	status         domain.ProposalStatus
	startedID      string
	startedRunning bool
	startedFailed  bool
	title          string
	propID         string
}

func (p *Plugin) buildSpawnCard(r ui.Reader[theme.Palette], m locales.Messages, readTxt func() uiStrings, req stateplugins.ToolCardReq) {
	if req.Done && req.IsError {
		if req.BuildFallback != nil {
			req.BuildFallback()
		}
		return
	}
	panePfx := ""
	if pid := strings.TrimSpace(req.PaneID); pid != "" {
		panePfx = pid + "-"
	}
	cardKey := "spawn-card-" + panePfx + req.SessionID + "-" + req.CallID

	if !req.Done || req.Pending {
		title := domain.ExtractStreamedTitle(req.Input, req.Partial)
		p.buildWritingSpawnRow(r, readTxt, cardKey, title)
		return
	}

	revSig := p.mountUISignal()
	ui.DynamicOn(func() spawnCardPhaseKey {
		_ = revSig.Get()
		if !p.enabled.Load() {
			return spawnCardPhaseKey{}
		}
		prop := p.resolveCardProposal(req)
		key := spawnCardPhaseKey{
			enabled:   true,
			status:    prop.Status,
			startedID: prop.StartedSessionID,
			title:     strings.TrimSpace(prop.Title),
			propID:    prop.ID,
		}
		if prop.Status == domain.ProposalStarted {
			st := p.inspectStartedRowStatus(prop.StartedSessionID)
			key.startedRunning, key.startedFailed = st.running, st.failed
		}
		return key
	}, func(pk spawnCardPhaseKey) {
		if !pk.enabled {
			return
		}
		prop := p.resolveCardProposal(req)
		title := strings.TrimSpace(prop.Title)
		if title == "" {
			title = ui.Untrack(readTxt).cardWritingPrefix
		}

		switch prop.Status {
		case domain.ProposalStarted:
			p.buildStartedFlowRow(r, readTxt, cardKey, func() string { return readTxt().cardStartedPrefix }, title, prop.StartedSessionID)
		case domain.ProposalOfferAccepted:
			p.buildNotedFlowRow(r, cardKey, func() string { return readTxt().offerOfferedPrefix }, title, func() string { return readTxt().offerChoiceNew })
		case domain.ProposalOfferDeclined:
			p.buildNotedFlowRow(r, cardKey, func() string { return readTxt().offerOfferedPrefix }, title, func() string { return readTxt().offerChoiceHere })
		case domain.ProposalInherited:
			p.buildNotedFlowRow(r, cardKey, func() string { return readTxt().cardNotedPrefix }, title, func() string { return readTxt().cardInheritedNote })
		case domain.ProposalWithdrawn:
			p.buildNotedFlowRow(r, cardKey, func() string { return readTxt().cardNotedPrefix }, title, func() string { return readTxt().cardWithdrawnBadge })
		case domain.ProposalDismissed:
			p.buildNotedFlowRow(r, cardKey, func() string { return readTxt().cardNotedPrefix }, title, func() string { return readTxt().cardDismissedBadge })
		case domain.ProposalExpired:
			p.buildNotedFlowRow(r, cardKey, func() string { return readTxt().cardNotedPrefix }, title, func() string { return readTxt().cardExpiredBadge })
		default:
			if len(req.Details) == 0 && prop.Initiation != domain.InitiationOwnInitiative {
				if req.BuildFallback != nil {
					req.BuildFallback()
				}
				return
			}
			p.buildPendingSpawnCard(r, m, readTxt, cardKey, req.SessionID, prop)
		}
	})
}

// buildPendingSpawnCard 对齐 Electron proposal.frame + plume-spawn-card：最大 420px 宽、30% 卡底、右上角收起 X 与底部单排动作。
func (p *Plugin) buildPendingSpawnCard(r ui.Reader[theme.Palette], m locales.Messages, readTxt func() uiStrings, cardKey, sessionID string, prop domain.Proposal) {
	draft := p.ensureCardDraft(sessionID+":"+prop.ToolCallID, prop.UseWorktree)
	draftRev := draft.ensureRev()
	appReduced := !theme.IsBound() && p.app != nil && p.app.ReduceMotion()
	showWT := p.canShowWorktreeOption(sessionID)
	if !showWT {
		draft.useWorktree = false
	}

	rawTitle := strings.TrimSpace(prop.Title)
	desc := strings.TrimSpace(prop.Summary)
	startingFn := func() bool {
		_ = draftRev.Get()
		return draft.starting
	}

	ui.Box().Key(cardKey).Style(
		s.Width(s.Fill), s.MaxWidth(420), s.BorderWidth(1), s.Padding(10, 12),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card.Alpha(0.30)), s.BorderColor(cur.Line))
		}),
	).Children(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
			// 1. 头部：SquarePen 图标 + 标题（右侧让出 24px 给右上角收起图标按钮）。
			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 24, 0, 0), s.Align(s.Start), s.Gap(6)).Children(func() {
				ui.Icon(icons.SquarePen).Style(s.Width(14), s.Height(14), s.Margin(3, 0, 0, 0), s.TextColor(inkMuted), s.NoShrink(true))
				titleStyle := s.Of(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })), s.Grow(1), s.MinWidth(0),
				)
				if rawTitle != "" {
					ui.Text(rawTitle).Style(titleStyle)
				} else {
					ui.Text(func() string { return readTxt().cardWritingPrefix }).Style(titleStyle)
				}
			})

			// 2. 说明文字（至多三行）。
			if desc != "" {
				ui.Text(desc).Style(
					s.Margin(2, 0, 0, 0), s.FontSize(theme.FontCaption), s.LineHeight(1.45),
					s.TextColor(inkMuted), s.MaxLines(3),
				)
			}

			// 3. 内联启动错误提示（绝不静默吞错）。
			ui.Show(func() bool {
				_ = draftRev.Get()
				return draft.errText != ""
			}, func() {
				ui.Text(func() string {
					_ = draftRev.Get()
					return draft.errText
				}).Style(s.Margin(4, 0, 0, 0), s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })))
			})

			// 4. 底部单排动作：左为图标态 Worktree 开关，右为紧凑 ModelControls + 无图标「开始」主按钮。
			ui.Row().Style(s.Width(s.Fill), s.Margin(8, 0, 0, 0), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				if showWT {
					buildWorktreeIconToggle(r, readTxt, cardKey+"-wt", func() bool {
						_ = draftRev.Get()
						return draft.useWorktree
					}, startingFn, func(on bool) {
						draft.useWorktree = on
						draft.bump()
					})
				}
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Justify(s.End), s.Align(s.Center), s.Gap(4)).Children(func() {
					p.buildCompactModelControls(r, m, readTxt, cardKey, draft, appReduced, false)
					canStart := prop.CanStart()
					buildSpawnActionBtn(r, spawnBtnSpec{
						key: cardKey + "-start",
						label: func() string {
							txt := readTxt()
							if startingFn() {
								return txt.cardStartingBtn
							}
							return txt.cardStartBtn
						},
						tooltip:  func() string { return readTxt().cardStartTip },
						height:   26,
						fontSize: 13,
						primary:  true,
						disabled: func() bool { return startingFn() || !canStart },
						onClick: func() {
							p.startProposalFromCard(sessionID, prop, draft)
						},
					})
				})
			})
		})

		// 右上角绝对定位收起 X 按钮（对齐 Electron spawn-session.css top:10px right:8px）。
		ui.Box().Style(s.Position(s.Absolute), s.Top(10), s.Right(8)).Children(func() {
			action.IconButton(action.IconSpec{
				Key:        cardKey + "-dismiss",
				Icon:       icons.Close,
				Label:      func() string { return readTxt().cardDismissTip },
				Tooltip:    func() string { return readTxt().cardDismissTip },
				Size:       20,
				IconSize:   12,
				Disabled:   startingFn,
				ShrinkZero: true,
				OnClick: func() {
					p.svc.Dismissed().Add(prop.ID)
					if prop.ToolCallID != "" && prop.ToolCallID != prop.ID {
						p.svc.Dismissed().Add(prop.ToolCallID)
					}
					p.requestRepaint()
				},
			})
		})
	})
}

func buildWorktreeIconToggle(r ui.Reader[theme.Palette], readTxt func() uiStrings, key string, onFn, disabledFn func() bool, onChange func(bool)) {
	enabledFn := func() bool { return !disabledFn() }
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:   key,
		Label: func() string { return readTxt().cardWorktreeLabel },
		Tooltip: func() string {
			txt := readTxt()
			if onFn() {
				return txt.worktreeOnTip
			}
			return txt.worktreeOffTip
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
				on := onFn()
				bg, hoverBg := s.Transparent, cur.CardHover
				if on {
					bg, hoverBg = cur.AccentDim, cur.Accent.Alpha(0.15)
				}
				return s.Of(
					s.Background(bg),
					s.When(enabledFn,
						s.Hover(s.Background(hoverBg)),
						s.Focused(s.Background(hoverBg)),
						s.Pressed(s.Background(cur.Elevated)),
					),
				)
			}),
			theme.HoverOf(r),
			s.Disabled(s.Opacity(0.42)),
		},
		OnClick: func() {
			onChange(!onFn())
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Icon(icons.GitFork).Style(
				s.Width(16), s.Height(16),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					if onFn() {
						return s.TextColor(cur.Accent)
					}
					return s.Of(
						s.TextColor(cur.InkFaint),
						s.When(enabledFn, s.GroupHover(s.TextColor(cur.Ink)), s.GroupFocusWithin(s.TextColor(cur.Ink))),
					)
				}),
				theme.HoverOf(r),
			)
		},
	})
}

func (p *Plugin) buildHandOffCard(r ui.Reader[theme.Palette], readTxt func() uiStrings, req stateplugins.ToolCardReq) {
	if !req.Done || req.Pending || req.IsError {
		if req.BuildFallback != nil {
			req.BuildFallback()
		}
		return
	}
	var det domain.HandOffToolDetails
	if len(req.Details) > 0 {
		_ = json.Unmarshal(req.Details, &det)
	}
	if det.Title == "" && len(req.Input) > 0 {
		var in struct {
			Title string `json:"title"`
		}
		_ = json.Unmarshal(req.Input, &in)
		det.Title = strings.TrimSpace(in.Title)
	}
	targetID := strings.TrimSpace(det.StartedSessionID)
	if targetID == "" && p.app != nil && req.CallID != "" {
		for _, s := range p.app.Sessions {
			if s.SpawnedFromMeta != nil && s.SpawnedFromMeta.ToolCallID == req.CallID {
				targetID = s.ID
				if det.Title == "" {
					det.Title = s.Title
				}
				break
			}
		}
	}
	if targetID == "" {
		if req.BuildFallback != nil {
			req.BuildFallback()
		}
		return
	}
	if det.Title == "" {
		det.Title = ui.Untrack(readTxt).handOffTitle
	}
	panePfx := ""
	if pid := strings.TrimSpace(req.PaneID); pid != "" {
		panePfx = pid + "-"
	}
	cardKey := "handoff-card-" + panePfx + req.SessionID + "-" + req.CallID
	p.buildStartedFlowRow(r, readTxt, cardKey, func() string { return readTxt().handOffTitle }, det.Title, targetID)
}
