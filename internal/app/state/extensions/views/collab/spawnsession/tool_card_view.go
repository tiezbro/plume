// tool_card_view.go 实现 V07（BuildToolCard）：spawn_session 与 hand_off_to_session 原生工具卡片，
// 直接消费 SpawnToolDetails / HandOffToolDetails 与按 ProposalID 过滤的 card.updated，
// 覆盖流式标题、提案卡片（工作树/模型/思考强度/启动重试/忽略）与无框 24px 过程行回跳。
package spawnsession

import (
	"encoding/json"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type spawnCardViewState struct {
	callID         string
	detSig         *ui.Signal[spawnToolDetails]
	statusSig      *ui.Signal[string]
	streamingSig   *ui.Signal[bool]
	useWorktreeSig *ui.Signal[bool]
	modelSig       *ui.Signal[string]
	effortSig      *ui.Signal[string]
	effortOpen     *ui.Signal[bool]
	busySig        *ui.Signal[bool]
	busyActionSig  *ui.Signal[string]
	errSig         *ui.Signal[string]
	openErrSig     *ui.Signal[string]
	wtDirty        bool
	modelDirty     bool
	effortDirty    bool
	disposed       bool
}

func (st *spawnCardViewState) proposalID() string {
	return firstNonEmpty(st.detSig.Peek().ProposalID, st.callID)
}

func (st *spawnCardViewState) originOrViewSession(v pluginsurface.View) string {
	return firstNonEmpty(st.detSig.Peek().OriginSessionID, v.SessionID)
}

func (st *spawnCardViewState) worktreeAllowed() bool {
	sup := st.detSig.Peek().WorktreeSupported
	return sup == nil || *sup
}

// BuildToolCard 渲染 spawn_session 与 hand_off_to_session 的原生对话流工具卡片（V07：tool_card / spawn-tool-card）。
// 直接消费 SpawnToolDetails 与 HandOffToolDetails，按 ProposalID 精确订阅 card.updated，
// 并统一调用 proposal.update_options / proposal.approve / proposal.dismiss / open_session。
func BuildToolCard(v pluginsurface.View, deps Deps) {
	r := theme.Reader()
	ctx := parseToolCardContext(v.InitialContext, v.SessionID, v.PaneID)
	tool := normalizeToolName(ctx.ToolName)

	panePfx := ""
	if pid := firstNonEmpty(ctx.PaneID, v.PaneID); pid != "" {
		panePfx = pid + "-"
	}
	baseID := firstNonEmpty(ctx.CallID, v.SurfaceID, "card")

	if tool == toolHandOffToSession {
		buildHandOffToolCard(r, v, ctx, "handoff-card-"+panePfx+firstNonEmpty(ctx.SessionID, v.SessionID)+"-"+baseID)
		return
	}
	buildSpawnToolCard(r, v, deps, ctx, "spawn-card-"+panePfx+firstNonEmpty(ctx.SessionID, v.SessionID)+"-"+baseID)
}

func buildSpawnToolCard(
	r ui.Reader[theme.Palette],
	v pluginsurface.View,
	deps Deps,
	ctx toolCardContext,
	cardKey string,
) {
	if ctx.Done && ctx.IsError {
		buildToolErrorRow(r, cardKey, textCardWriting, extractStreamedTitle(ctx.Input, ctx.Partial), firstNonEmpty(ctx.Result, ctx.Summary))
		return
	}

	initDet := parseSpawnDetails(ctx)
	initStreaming := !ctx.Done || ctx.Pending
	initStatus := resolveEffectiveProposalStatus(initDet, firstNonEmpty(v.SessionID, ctx.SessionID), currentWallTime())
	initWT := initDet.UseWorktree
	if initDet.WorktreeSupported != nil && !*initDet.WorktreeSupported {
		initWT = false
	}

	st := &spawnCardViewState{
		callID:         strings.TrimSpace(ctx.CallID),
		detSig:         ui.NewSignal(initDet),
		statusSig:      ui.NewSignal(initStatus),
		streamingSig:   ui.NewSignal(initStreaming),
		useWorktreeSig: ui.NewSignal(initWT),
		modelSig:       ui.NewSignal(strings.TrimSpace(initDet.Model)),
		effortSig:      ui.NewSignal(normalizeEffort(initDet.ThinkingEffort)),
		effortOpen:     ui.NewSignal(false),
		busySig:        ui.NewSignal(false),
		busyActionSig:  ui.NewSignal(""),
		errSig:         ui.NewSignal(strings.TrimSpace(initDet.ErrorText)),
		openErrSig:     ui.NewSignal(""),
	}

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(func(topic string, payload json.RawMessage) {
			if st.disposed || strings.TrimSpace(topic) != topicCardUpdated {
				return
			}
			applySpawnCardUpdate(v, st, payload)
		})
	}
	ui.OnCleanup(func() {
		st.disposed = true
		if unsub != nil {
			unsub()
		}
	})

	type phaseKey struct {
		streaming bool
		status    string
		startedID string
		title     string
		running   bool
		failed    bool
	}

	ui.DynamicOn(func() phaseKey {
		det := st.detSig.Get()
		status := st.statusSig.Get()
		running, failed := inspectStartedStatus(det.StartedStatus)
		keyTitle := ""
		if status != statusPending {
			keyTitle = strings.TrimSpace(det.Title)
		}
		return phaseKey{
			streaming: st.streamingSig.Get(),
			status:    status,
			startedID: strings.TrimSpace(det.StartedSessionID),
			title:     keyTitle,
			running:   running,
			failed:    failed,
		}
	}, func(pk phaseKey) {
		if pk.streaming {
			title := firstNonEmpty(extractStreamedTitle(ctx.Input, ctx.Partial), pk.title)
			buildFlowRow(r, spawnFlowRowSpec{
				key:     cardKey + "-writing",
				verb:    textCardWriting,
				summary: title,
				running: true,
			})
			return
		}

		det := st.detSig.Peek()
		title := strings.TrimSpace(det.Title)
		switch pk.status {
		case statusStarted:
			buildStartedSpawnRow(
				r, v, cardKey, textCardStarted, title,
				det.StartedSessionID, det.ProposalID, pk.running, pk.failed, st.openErrSig, &st.disposed,
			)
		case statusOfferAccepted:
			buildFlowRow(r, spawnFlowRowSpec{key: cardKey + "-noted", verb: textOfferOffered, summary: title, trailing: textOfferChoiceNew})
		case statusOfferDeclined:
			buildFlowRow(r, spawnFlowRowSpec{key: cardKey + "-noted", verb: textOfferOffered, summary: title, trailing: textOfferChoiceHere})
		case statusInherited:
			buildFlowRow(r, spawnFlowRowSpec{key: cardKey + "-noted", verb: textCardNoted, summary: title, trailing: textCardInherited})
		case statusWithdrawn:
			buildFlowRow(r, spawnFlowRowSpec{key: cardKey + "-noted", verb: textCardNoted, summary: title, trailing: textCardWithdrawn})
		case statusDismissed:
			buildFlowRow(r, spawnFlowRowSpec{key: cardKey + "-noted", verb: textCardNoted, summary: title, trailing: textCardDismissed})
		case statusExpired:
			buildFlowRow(r, spawnFlowRowSpec{key: cardKey + "-noted", verb: textCardNoted, summary: title, trailing: textCardExpired})
		default:
			buildPendingSpawnCard(r, v, deps, st, cardKey)
		}
	})
}

func buildPendingSpawnCard(
	r ui.Reader[theme.Palette],
	v pluginsurface.View,
	deps Deps,
	st *spawnCardViewState,
	cardKey string,
) {
	inkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	dangerCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	ui.Box().Key(cardKey).Style(
		s.Width(s.Fill), s.MaxWidth(420), s.BorderWidth(1), s.Padding(10, 12),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card.Alpha(0.30)), s.BorderColor(cur.Line))
		}),
	).Children(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			// 1. 头部：SquarePen 图标 + 标题（右侧让出 24px 给右上角收起图标按钮）。
			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 24, 0, 0), s.Align(s.Start), s.Gap(theme.Space6)).Children(func() {
				ui.Icon(icons.SquarePen).Style(s.Width(14), s.Height(14), s.Margin(3, 0, 0, 0), s.TextColor(mutedCol), s.NoShrink(true))
				ui.Text(func() string {
					if t := strings.TrimSpace(st.detSig.Get().Title); t != "" {
						return t
					}
					return textCardWriting()
				}).Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
					s.TextColor(inkCol), s.Grow(1), s.MinWidth(0),
				)
			})

			// 2. 说明文字（至多三行）。
			ui.Show(func() bool { return strings.TrimSpace(st.detSig.Get().Summary) != "" }, func() {
				ui.Text(func() string { return strings.TrimSpace(st.detSig.Get().Summary) }).Style(
					s.Margin(theme.Space2, 0, 0, 0), s.FontSize(theme.FontCaption), s.LineHeight(1.45),
					s.TextColor(mutedCol), s.MaxLines(3),
				)
			})

			// 3. 内联启动/操作错误提示（绝不静默吞错）。
			ui.Show(func() bool { return st.errSig.Get() != "" }, func() {
				ui.Text(st.errSig.Get).Style(
					s.Margin(theme.Space4, 0, 0, 0), s.FontSize(theme.FontCaption), s.TextColor(dangerCol),
				)
			})

			// 4. 底部单排动作：左为图标态工作树开关，右为模型选择器 + 思考档位 + 「开始/重试」主按钮。
			ui.Row().Style(s.Width(s.Fill), s.Margin(theme.Space8, 0, 0, 0), s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true)).Children(func() {
				ui.Show(func() bool {
					sup := st.detSig.Get().WorktreeSupported
					return sup == nil || *sup
				}, func() {
					buildWorktreeIconToggle(r, cardKey+"-wt", st.useWorktreeSig.Get, st.busySig.Get, func(next bool) {
						if st.disposed || st.busySig.Peek() || st.statusSig.Peek() != statusPending {
							return
						}
						st.wtDirty = true
						st.useWorktreeSig.Set(next)
						wt := next
						sendProposalOptions(v, st, cardActionMeta{
							ProposalID:  st.proposalID(),
							SessionID:   st.originOrViewSession(v),
							UseWorktree: &wt,
						})
					})
				})

				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Justify(s.End), s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
					if deps.ModelPicker != nil {
						ui.DynamicOn(st.modelSig.Get, func(sel string) {
							buildSpawnModelPicker(deps, cardKey+"-model", st.originOrViewSession(v), sel, st.busySig.Get, false, st.effortOpen, func(chosen string) {
								if st.disposed || st.busySig.Peek() || st.statusSig.Peek() != statusPending {
									return
								}
								next := strings.TrimSpace(chosen)
								st.modelDirty = true
								st.modelSig.Set(next)
								meta := cardActionMeta{
									ProposalID: st.proposalID(),
									SessionID:  st.originOrViewSession(v),
									Model:      strPtr(next),
								}
								if clamped, changed := clampEffortForModel(st.effortSig.Peek(), deps.ResolveThinking, st.originOrViewSession(v), next); changed {
									st.effortDirty = true
									st.effortSig.Set(clamped)
									meta.ThinkingEffort = strPtr(clamped)
								}
								sendProposalOptions(v, st, meta)
							})
						})
					} else {
						ui.Text(func() string {
							if m := strings.TrimSpace(st.modelSig.Get()); m != "" {
								return m
							}
							return textModelDefault()
						}).Style(
							s.FontSize(theme.FontSmall), s.TextColor(mutedCol),
							s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
						)
					}

					buildEffortSelector(r, cardKey, st.originOrViewSession(v), st.modelSig, st.effortSig, st.effortOpen, st.busySig.Get, false, deps.ResolveThinking, func(val string) {
						if st.disposed || st.busySig.Peek() || st.statusSig.Peek() != statusPending {
							return
						}
						st.effortDirty = true
						sendProposalOptions(v, st, cardActionMeta{
							ProposalID:     st.proposalID(),
							SessionID:      st.originOrViewSession(v),
							ThinkingEffort: strPtr(val),
						})
					})

					buildSpawnActionBtn(r, spawnBtnSpec{
						key: cardKey + "-start",
						label: func() string {
							if st.busySig.Get() && st.busyActionSig.Get() == rpcProposalApprove {
								return textCardStarting()
							}
							if st.errSig.Get() != "" {
								return textCardRetry()
							}
							return textCardStart()
						},
						tooltip:  textCardStartTip,
						height:   theme.HeightCompact,
						fontSize: theme.FontControl,
						primary:  true,
						disabled: func() bool {
							return st.busySig.Get() || st.statusSig.Get() != statusPending
						},
						onClick: func() {
							approveProposal(v, st)
						},
					})
				})
			})
		})

		// 右上角绝对定位收起 X 按钮（调用 proposal.dismiss 持久化忽略并折叠为已收起过程行）。
		ui.Box().Style(s.Position(s.Absolute), s.Top(10), s.Right(8)).Children(func() {
			action.IconButton(action.IconSpec{
				Key:        cardKey + "-dismiss",
				Icon:       icons.Close,
				Label:      textCardDismissTip,
				Tooltip:    textCardDismissTip,
				Size:       20,
				IconSize:   12,
				Disabled:   st.busySig.Get,
				ShrinkZero: true,
				OnClick: func() {
					dismissProposal(v, st)
				},
			})
		})
	})
}

func sendProposalOptions(v pluginsurface.View, st *spawnCardViewState, meta cardActionMeta) {
	if v.Call == nil || strings.TrimSpace(meta.ProposalID) == "" {
		return
	}
	v.Call(rpcProposalUpdateOptions, marshalArgs(meta), func(_ json.RawMessage, err error) {
		if err != nil && !st.disposed {
			st.errSig.Set(err.Error())
		}
	})
}

func approveProposal(v pluginsurface.View, st *spawnCardViewState) {
	if st.disposed || st.busySig.Peek() || st.statusSig.Peek() != statusPending || v.Call == nil {
		return
	}
	pid := st.proposalID()
	if pid == "" {
		return
	}
	st.busySig.Set(true)
	st.busyActionSig.Set(rpcProposalApprove)
	st.errSig.Set("")
	st.effortOpen.Set(false)

	wt := st.useWorktreeSig.Peek() && st.worktreeAllowed()
	meta := cardActionMeta{
		ProposalID:     pid,
		SessionID:      st.originOrViewSession(v),
		UseWorktree:    &wt,
		Model:          strPtr(strings.TrimSpace(st.modelSig.Peek())),
		ThinkingEffort: strPtr(normalizeEffort(st.effortSig.Peek())),
	}
	v.Call(rpcProposalApprove, marshalArgs(meta), func(raw json.RawMessage, err error) {
		if st.disposed {
			return
		}
		st.busySig.Set(false)
		st.busyActionSig.Set("")
		if err != nil {
			st.errSig.Set(err.Error())
			return
		}
		var resp proposalApproveResp
		_ = decodeJSON(raw, &resp)
		cur := st.detSig.Peek()
		if sid := strings.TrimSpace(resp.SessionID); sid != "" {
			cur.StartedSessionID = sid
		}
		if wp := strings.TrimSpace(resp.WorktreePath); wp != "" {
			cur.WorktreePath = wp
		}
		if wb := strings.TrimSpace(resp.WorktreeBranch); wb != "" {
			cur.WorktreeBranch = wb
		}
		cur.Status = statusStarted
		cur.ErrorText = ""
		st.detSig.Set(cur)
		st.statusSig.Set(statusStarted)
	})
}

func dismissProposal(v pluginsurface.View, st *spawnCardViewState) {
	if st.disposed || st.busySig.Peek() || st.statusSig.Peek() != statusPending || v.Call == nil {
		return
	}
	pid := st.proposalID()
	if pid == "" {
		return
	}
	st.busySig.Set(true)
	st.busyActionSig.Set(rpcProposalDismiss)
	st.errSig.Set("")
	st.effortOpen.Set(false)

	meta := cardActionMeta{
		ProposalID: pid,
		SessionID:  st.originOrViewSession(v),
	}
	v.Call(rpcProposalDismiss, marshalArgs(meta), func(_ json.RawMessage, err error) {
		if st.disposed {
			return
		}
		st.busySig.Set(false)
		st.busyActionSig.Set("")
		if err != nil {
			st.errSig.Set(err.Error())
			return
		}
		cur := st.detSig.Peek()
		cur.Status = statusDismissed
		cur.ErrorText = ""
		st.detSig.Set(cur)
		st.statusSig.Set(statusDismissed)
	})
}

func applySpawnCardUpdate(v pluginsurface.View, st *spawnCardViewState, raw json.RawMessage) {
	var incoming spawnToolDetails
	if !decodeJSON(raw, &incoming) {
		return
	}
	incID := strings.TrimSpace(incoming.ProposalID)
	if incID == "" {
		return
	}
	cur := st.detSig.Peek()
	curPropID := strings.TrimSpace(cur.ProposalID)
	if curPropID != "" && incID != curPropID && (st.callID == "" || incID != st.callID) {
		return
	}
	if curPropID == "" && st.callID != "" && incID != st.callID {
		return
	}
	if incoming.OriginSessionID != "" && cur.OriginSessionID != "" && incoming.OriginSessionID != cur.OriginSessionID {
		return
	}

	merged := mergeSpawnDetails(cur, incoming)
	nextStatus := resolveEffectiveProposalStatus(merged, firstNonEmpty(v.SessionID, merged.OriginSessionID), currentWallTime())
	st.detSig.Set(merged)
	st.streamingSig.Set(false)
	st.statusSig.Set(nextStatus)

	if merged.WorktreeSupported != nil && !*merged.WorktreeSupported {
		st.useWorktreeSig.Set(false)
	} else if !st.wtDirty && nextStatus == statusPending {
		st.useWorktreeSig.Set(merged.UseWorktree)
	}
	if !st.modelDirty && nextStatus == statusPending && strings.TrimSpace(incoming.Model) != "" {
		st.modelSig.Set(strings.TrimSpace(incoming.Model))
	}
	if !st.effortDirty && nextStatus == statusPending && strings.TrimSpace(incoming.ThinkingEffort) != "" {
		st.effortSig.Set(normalizeEffort(incoming.ThinkingEffort))
	}
	if nextStatus != statusPending {
		st.busySig.Set(false)
		st.busyActionSig.Set("")
		st.effortOpen.Set(false)
		st.errSig.Set("")
	} else if !st.busySig.Peek() && strings.TrimSpace(incoming.ErrorText) != "" {
		st.errSig.Set(strings.TrimSpace(incoming.ErrorText))
	}
}

func mergeSpawnDetails(base, patch spawnToolDetails) spawnToolDetails {
	out := base
	out.ProposalID = firstNonEmpty(patch.ProposalID, base.ProposalID)
	out.Initiation = firstNonEmpty(patch.Initiation, base.Initiation)
	out.Title = firstNonEmpty(patch.Title, base.Title)
	out.Prompt = firstNonEmpty(patch.Prompt, base.Prompt)
	out.Background = firstNonEmpty(patch.Background, base.Background)
	out.Summary = firstNonEmpty(patch.Summary, base.Summary)
	out.Context = firstNonEmpty(patch.Context, base.Context)
	out.Name = firstNonEmpty(patch.Name, base.Name)
	out.OriginSessionID = firstNonEmpty(patch.OriginSessionID, base.OriginSessionID)
	out.StartedSessionID = firstNonEmpty(patch.StartedSessionID, base.StartedSessionID)
	out.WorktreePath = firstNonEmpty(patch.WorktreePath, base.WorktreePath)
	out.WorktreeBranch = firstNonEmpty(patch.WorktreeBranch, base.WorktreeBranch)
	if patch.CreatedAt > 0 {
		out.CreatedAt = patch.CreatedAt
	}
	if strings.TrimSpace(patch.Status) != "" {
		out.Status = patch.Status
	}
	out.UseWorktree = patch.UseWorktree
	if strings.TrimSpace(patch.Model) != "" {
		out.Model = strings.TrimSpace(patch.Model)
	}
	if strings.TrimSpace(patch.ThinkingEffort) != "" {
		out.ThinkingEffort = normalizeEffort(patch.ThinkingEffort)
	}
	if patch.WorktreeSupported != nil {
		b := *patch.WorktreeSupported
		out.WorktreeSupported = &b
	}
	out.ErrorText = strings.TrimSpace(patch.ErrorText)
	out.StartedStatus = strings.TrimSpace(patch.StartedStatus)
	return out
}
