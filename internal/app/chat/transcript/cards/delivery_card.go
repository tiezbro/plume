// Package cards 承载对话流内的结构化交付卡片（文件交付卡、待办浮卡与计划审批卡）。
package cards

import (
	"fmt"
	"path/filepath"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const deliveryDefaultRows = 5

type deliveryRenderKey struct {
	sig        string
	fileCount  int
	undoing    bool
	allCanUndo bool
	undoCount  int
}

// BuildDeliveryCard 在最末已结算回合底部渲染「文件交付卡」，默认收起为单行摘要栏，
// 点击顶栏平滑展开/收起列表；文件超过 5 个时列表内默认展示前 5 行并提供二级展开。
func BuildDeliveryCard(a *state.App, h *Host, view *state.SessionView, turnKey string, turnMsgs []*state.ChatMessage) {
	host := h.orEmpty()
	if a == nil || view == nil || len(turnMsgs) == 0 {
		return
	}
	a.AgentRuntime.Workflow.EnsureInit()
	mgr := a.AgentRuntime.Workflow.FileChanges
	if mgr == nil {
		return
	}
	cacheKey := view.UiKey() + ":" + turnKey

	resolveKey := func() deliveryRenderKey {
		_ = a.Signals.Watch(kit.DomainChat)
		refs, rawSig := collectTurnChangeRefs(turnMsgs, a.AgentRuntime.Workflow.Delivery.Revision)
		if len(refs) == 0 {
			return deliveryRenderKey{}
		}
		cwd := a.SessionCWD(view.Id)
		sig := view.Id + "|" + cwd + "|" + rawSig
		entry := a.AgentRuntime.Workflow.Delivery.Entry(cacheKey)
		if entry.Signature != sig {
			if !a.RT.HasDispatch() {
				entry.Summary, entry.Signature, entry.PendingSig = mgr.CollectTurnSummary(view.Id, cwd, refs), sig, ""
				entry.SessionID, entry.CWD, entry.PreviewDiff = view.Id, cwd, nil
				hydrateRestoredReviewPanels(a, h, cacheKey, entry)
			} else if entry.PendingSig != sig {
				// 在后台协程异步采集文件快照摘要，严禁在 UI 渲染主线程同步读盘。
				entry.PendingSig, entry.SessionID, entry.CWD = sig, view.Id, cwd
				sid, rt := view.Id, a.RT
				refsCopy := append([]*llm.FileChangeRef(nil), refs...)
				rt.Spawn(func() {
					collected := mgr.CollectTurnSummary(sid, cwd, refsCopy)
					rt.Dispatch(func() {
						if entry.PendingSig != sig {
							return
						}
						entry.Summary, entry.Signature, entry.PendingSig = collected, sig, ""
						entry.SessionID, entry.CWD, entry.PreviewDiff = sid, cwd, nil
						hydrateRestoredReviewPanels(a, h, cacheKey, entry)
						a.Signals.Notify(kit.DomainChat)
					})
				})
			}
		}
		sum := entry.Summary
		if len(sum.Files) == 0 {
			return deliveryRenderKey{}
		}
		allCanUndo, undoCount := true, 0
		for _, f := range sum.Files {
			if f.CanUndo {
				undoCount += len(f.ChangeIDs)
			} else {
				allCanUndo = false
			}
		}
		return deliveryRenderKey{
			sig:        entry.Signature,
			fileCount:  len(sum.Files),
			undoing:    entry.Undoing,
			allCanUndo: allCanUndo,
			undoCount:  undoCount,
		}
	}

	ui.DynamicOn(resolveKey, func(rk deliveryRenderKey) {
		if rk.fileCount == 0 {
			return
		}
		entry := a.AgentRuntime.Workflow.Delivery.Entry(cacheKey)
		sum := entry.Summary
		if len(sum.Files) == 0 {
			return
		}
		buildDeliveryCardContent(a, host, view, entry, cacheKey, sum, rk.allCanUndo)
	})
}

type deliveryCardCtx struct {
	host              *Host
	view              *state.SessionView
	ctrl              *deliveryHoverCtrl
	entry             *statewf.DeliveryEntry
	prefs             *state.Preferences
	cacheKey          string
	detailSize        float32
	captionSize       float32
	pal               ui.Reader[theme.Palette]
	readRed           func() bool
	readMsgs          func() locales.Messages
	resolvedCodeFont  func() string
	windowPopoutPane  func() *state.ChatPane
	currentWindow     func() *state.WindowScope
	markConfirmTarget func(popoutPane *state.ChatPane, sessionID string)
	focusMain         func(popoutPane *state.ChatPane)
	holdTranscript    func(popoutPane *state.ChatPane, v *state.SessionView, now time.Time, shrinking float32)
}

func buildDeliveryCardContent(a *state.App, host *Host, view *state.SessionView, entry *statewf.DeliveryEntry, cacheKey string, sum filechanges.Summary, allCanUndo bool) {
	c, pal := ui.Current(), theme.Reader()
	uiSize := a.Prefs.FontSizeValue()
	ctrl := newDeliveryHoverCtrl(c, entry)
	ui.OnCleanup(ctrl.dispose)

	ctx := &deliveryCardCtx{
		host:             host,
		view:             view,
		ctrl:             ctrl,
		entry:            entry,
		prefs:            &a.Prefs,
		cacheKey:         cacheKey,
		detailSize:       max(float32(11.5), uiSize-1),
		captionSize:      max(float32(10.5), uiSize-2),
		pal:              pal,
		readRed:          reducedReader(a, pal, false),
		readMsgs:         localeMsgsReader(c, locales.Messages{}),
		resolvedCodeFont: a.ResolvedCodeFont,
		windowPopoutPane: a.WindowPopoutPane,
		currentWindow:    a.CurrentWindow,
		markConfirmTarget: func(popoutPane *state.ChatPane, sessionID string) {
			markConfirmTargetForPane(a, popoutPane, sessionID)
		},
		focusMain: func(popoutPane *state.ChatPane) {
			focusMainFromPopoutPane(a, popoutPane)
		},
		holdTranscript: a.HoldTranscriptFor,
	}

	var undoableIDs []string
	for _, f := range sum.Files {
		if f.CanUndo {
			undoableIDs = append(undoableIDs, f.ChangeIDs...)
		}
	}

	expandedSig := ui.NewSignal(entry.Expanded)
	showAllSig := ui.NewSignal(entry.ShowAll)
	diffCacheKey := ""
	popoutPane := ctx.windowPopoutPane()
	var bodyShown ui.Reader[float32]

	onToggle := func() {
		ctrl.clear()
		next := !expandedSig.Peek()
		shrinking := float32(0)
		if !next && bodyShown != nil {
			shrinking = bodyShown.Peek()
		}
		if view != nil {
			ctx.holdTranscript(popoutPane, view, ui.Current().Now(), shrinking)
		}
		entry.Expanded = next
		expandedSig.Set(next)
	}

	ui.Column().Key("delivery-card-"+cacheKey).Style(
		s.Width(s.Fill), s.NoShrink(true), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card.Alpha(0.30)), s.BorderColor(cur.Line))
		}),
	).Children(func() {
		buildDeliveryHeader(ctx, sum, allCanUndo, undoableIDs, expandedSig, onToggle)

		bodyShown = anim.PlumeCollapseDynamic("delivery-body-"+cacheKey, expandedSig, ctx.readRed, func() {
			// 分割线放在折叠列表顶缘，确保默认收起态呈现干净的单行摘要卡片且展开时随内容平滑露出。
			ui.Column().Key("delivery-list-"+cacheKey).Style(
				s.Width(s.Fill), s.Padding(3), s.BorderWidth(1, 0, 0, 0),
				s.BorderColor(palLineSoft(pal)),
			).Children(func() {
				baseCount := min(len(sum.Files), deliveryDefaultRows)
				for idx, item := range sum.Files[:baseCount] {
					buildDeliveryFileRow(ctx, idx, item)
				}
				if len(sum.Files) > deliveryDefaultRows {
					extraShown := anim.PlumeCollapseDynamic("delivery-extra-"+cacheKey, showAllSig, ctx.readRed, func() {
						for idx, item := range sum.Files[deliveryDefaultRows:] {
							buildDeliveryFileRow(ctx, deliveryDefaultRows+idx, item)
						}
					})
					buildDeliveryExpandFooter(ctx, showAllSig, len(sum.Files)-deliveryDefaultRows, extraShown)
				}
			})
		})
	})

	ui.DynamicOn(ctrl.previewPathSig.Get, func(previewPath string) {
		if previewPath == "" {
			return
		}
		target, ok := findChangedFile(sum.Files, previewPath)
		if !ok {
			entry.PreviewPath = ""
			return
		}
		buildDeliveryDiffPopover(ctx, target, &diffCacheKey, ui.Untrack(ctx.readMsgs))
	})
}

func buildDeliveryHeader(
	ctx *deliveryCardCtx,
	sum filechanges.Summary,
	allCanUndo bool,
	undoableIDs []string,
	expandedSig *ui.Signal[bool],
	onToggle func(),
) {
	h := ctx.host
	ctrl := ctx.ctrl
	entry := ctx.entry
	pal := ctx.pal
	readMsgs := ctx.readMsgs
	detailSize := ctx.detailSize
	captionSize := ctx.captionSize
	popoutPane := ctx.windowPopoutPane()

	hotSig := ui.NewSignal(false)
	onHover, onFocus := makeHotStateHandlers(hotSig)
	chevCol := anim.ChevronHoverColor(
		pal,
		hotSig,
		func(cur theme.Palette) s.Color { return cur.InkMuted },
		func(cur theme.Palette) s.Color { return cur.Ink },
	)
	chevDeg := theme.AnimateToOrJump(func() float32 {
		if expandedSig.Get() {
			return 90
		}
		return 0
	}, ui.Animation{Duration: anim.PlumeDurationBase, Ease: anim.EasePlumeOut}, ctx.readRed)

	titleFn := func() string { return readMsgs().DeliveryCardTitle(len(sum.Files)) }

	// 外层左内边距 3px 配合左侧触发区 8px 内边距，使标题文字与下方文件行 3+8=11px 左缘严格光学齐平。
	ui.Row().Key("delivery-hd-"+entry.TurnKey).Style(
		s.Width(s.Fill), s.MinHeight(36), s.Padding(4, 6, 4, 3),
		s.Gap(6), s.Align(s.Center),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Background(cur.Ink.Alpha(0.025))
		}),
	).Children(func() {
		toggle := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        "delivery-toggle-" + ctx.cacheKey,
			Label:      titleFn,
			Tone:       primitive.ToneBare,
			Radius:     primitive.RadiusSM,
			MinHeight:  theme.HeightCompact,
			Padding:    s.Padding(0, theme.Space8),
			Justify:    s.Start,
			Expanded:   expandedSig.Get,
			ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0)},
			OnHover:    onHover,
			OnClick:    onToggle,
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0), s.MaxWidth(s.Percent(100))).Children(func() {
					ui.Text(titleFn).Style(
						s.FontSize(detailSize), s.FontWeight(theme.WeightMedium), s.TextColor(palInk(pal)),
						s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
					)
					ui.Row().Style(s.Shrink(0), s.Align(s.Center), s.Gap(6)).Children(func() {
						buildDeliveryCounts(pal, sum.TotalAdded, sum.TotalRemoved, captionSize)
						ui.Icon(icons.Chevron).Key("delivery-chev-"+ctx.cacheKey).Style(
							s.Width(12), s.Height(12), s.Shrink(0), s.TextColor(chevCol.Get),
							ui.LivePose(func() s.Transform {
								return s.Transform{Rotate: chevDeg.Get(), OriginX: s.Frac(0.5), OriginY: s.Frac(0.5)}
							}),
						)
					})
				})
			},
		})
		toggle.OnFocus(onFocus)
		ui.Row().Style(s.Shrink(0), s.Align(s.Center), s.Gap(4)).Children(func() {
			if allCanUndo && len(undoableIDs) > 0 && h.RequestDeliveryUndo != nil {
				buildDeliveryHeadButton(pal, deliveryHeadBtnSpec{
					Key:      "delivery-undo-all-" + entry.TurnKey,
					Label:    func() string { return readMsgs().DeliveryUndoButton() },
					Tooltip:  func() string { return readMsgs().DeliveryUndoAllTip() },
					Icon:     icons.Undo2,
					FontSize: captionSize,
					Loading:  entry.Undoing,
					OnClick: func() {
						ctrl.clear()
						ctx.markConfirmTarget(popoutPane, entry.SessionID)
						h.RequestDeliveryUndo(entry.SessionID, entry.CWD, entry.TurnKey, "", undoableIDs)
					},
				})
			}
			if h.OpenReviewPanel != nil {
				buildDeliveryHeadButton(pal, deliveryHeadBtnSpec{
					Key:      "delivery-review-" + entry.TurnKey,
					Label:    func() string { return readMsgs().DeliveryReviewButton() },
					Tooltip:  func() string { return readMsgs().DeliveryReviewTab() },
					Icon:     icons.Files,
					FontSize: captionSize,
					Soft:     true,
					OnClick: func() {
						ctrl.clear()
						h.OpenReviewPanel(entry.SessionID, entry.CWD, entry.TurnKey, ui.Untrack(readMsgs).DeliveryReviewTab(), "", sum)
						ctx.focusMain(popoutPane)
					},
				})
			}
		})
	})
}

type deliveryHeadBtnSpec struct {
	Key      string
	Label    func() string
	Tooltip  func() string
	Icon     *ui.SVG
	FontSize float32
	Soft     bool
	Loading  bool
	OnClick  func()
}

// buildDeliveryHeadButton 对齐旧版 Electron Button size="sm"（26px 高、RBtn 圆角、12px 水平内边距、13px 图标与 caption 字号）。
func buildDeliveryHeadButton(pal ui.Reader[theme.Palette], spec deliveryHeadBtnSpec) {
	boxSpec := primitive.ClickableBoxSpec{
		Key:      spec.Key,
		Label:    spec.Label,
		Tooltip:  spec.Tooltip,
		Tone:     primitive.ToneBare,
		Radius:   primitive.RadiusBtn,
		Height:   theme.HeightCompact,
		Padding:  s.Padding(0, theme.Space12),
		Justify:  s.Center,
		Disabled: func() bool { return spec.Loading },
		ExtraStyle: []s.Attr{
			theme.HoverOf(pal),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				bg, fg := s.Transparent, cur.InkMuted
				if spec.Soft {
					bg, fg = cur.Card, cur.Ink
				}
				if spec.Loading {
					return s.Of(s.Background(bg), s.TextColor(fg), s.Opacity(0.6))
				}
				return s.Of(
					s.Background(bg), s.TextColor(fg),
					s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
					s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.Ink)),
				)
			}),
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				if spec.Icon != nil {
					ui.Icon(spec.Icon).Style(s.Width(13), s.Height(13), s.Shrink(0))
				}
				ui.Text(spec.Label).Style(s.FontSize(spec.FontSize), s.SingleLine(true))
			})
		},
	}
	if !spec.Loading {
		boxSpec.OnClick = spec.OnClick
	}
	primitive.ClickableBox(boxSpec)
}

func buildDeliveryFileRow(ctx *deliveryCardCtx, idx int, f filechanges.ChangedFile) {
	h := ctx.host
	ctrl := ctx.ctrl
	entry := ctx.entry
	cacheKey := ctx.cacheKey
	detailSize := ctx.detailSize
	captionSize := ctx.captionSize
	pal := ctx.pal
	popoutPane := ctx.windowPopoutPane()
	if entry.RowHandles == nil {
		entry.RowHandles = map[string]*ui.Element{}
	}
	rowKey := fmt.Sprintf("delivery-row-%s-%d", cacheKey, idx)
	row := ui.Row().Key(rowKey).Focusable().Style(
		s.Width(s.Fill), s.Height(theme.HeightMD), s.Padding(0, theme.Space8),
		s.Gap(theme.Space10), s.Align(s.Center), s.Cursor(theme.ControlCursor()), theme.HoverOf(pal),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			bg := s.Transparent
			if ctrl.previewPathSig.Get() == f.Path {
				bg = cur.CardHover
			}
			return s.Of(
				s.Radius(cur.RSM), s.Background(bg),
				s.Hover(s.Background(cur.CardHover)),
				s.Focused(s.Background(cur.CardHover)),
				s.Pressed(s.Background(cur.Elevated)),
			)
		}),
	)
	anchor := row
	entry.RowHandles[f.Path] = &anchor

	row.OnHover(func(in bool) { ctrl.setRowHover(f.Path, in) })
	row.OnFocus(func(in bool) { ctrl.setRowFocus(f.Path, in) })
	row.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && (ev.Button == 0 || ev.Button == 1) {
			ctrl.clear()
		}
	})
	attachDeliveryRowContextMenu(ctx, row, f)
	if h.OpenReviewPanel != nil {
		row.OnClick(func() {
			ctrl.clear()
			h.OpenReviewPanel(entry.SessionID, entry.CWD, entry.TurnKey, filepath.Base(f.DisplayPath), f.Path, entry.Summary)
			ctx.focusMain(popoutPane)
		})
	}

	row.Children(func() {
		buildDeliveryFileName(pal, f.DisplayPath, detailSize)
		buildDeliveryCounts(pal, f.Added, f.Removed, captionSize)
	})
}

func buildDeliveryExpandFooter(
	ctx *deliveryCardCtx,
	showAllSig *ui.Signal[bool],
	hiddenCount int,
	extraShown ui.Reader[float32],
) {
	view := ctx.view
	ctrl := ctx.ctrl
	entry := ctx.entry
	cacheKey := ctx.cacheKey
	captionSize := ctx.captionSize
	readRed := ctx.readRed
	pal := ctx.pal
	readMsgs := ctx.readMsgs
	popoutPane := ctx.windowPopoutPane()
	labelFn := func() string {
		if showAllSig.Get() {
			return readMsgs().DeliveryCollapseFiles()
		}
		return readMsgs().DeliveryShowMoreFiles(hiddenCount)
	}
	action.RowSurface(primitive.ClickableBoxSpec{
		Key:      "delivery-expand-" + cacheKey,
		Label:    labelFn,
		Tone:     primitive.ToneSubtle,
		Radius:   primitive.RadiusSM,
		Height:   theme.HeightSM,
		Padding:  s.Padding(0, theme.Space8),
		Gap:      theme.Space4,
		Justify:  s.Center,
		Expanded: showAllSig.Get,
		OnClick: func() {
			ctrl.clear()
			next := !showAllSig.Peek()
			shrinking := float32(0)
			if !next && extraShown != nil {
				shrinking = extraShown.Peek()
			}
			if view != nil {
				ctx.holdTranscript(popoutPane, view, ui.Current().Now(), shrinking)
			}
			entry.ShowAll = next
			showAllSig.Set(next)
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Text(labelFn).Style(s.FontSize(captionSize), s.SingleLine(true))
			anim.RotatingDropdownChevron(showAllSig, 13, palMuted(pal), ui.Untrack(readRed))
		},
	})
}

// SpliceAgentStatusGroups 将按回合归属的状态胶囊插入各回合正文/工具之后、思考/运行状态行与操作栏/交付卡/计划卡之前。
func SpliceAgentStatusGroups(
	items []state.TranscriptItem,
	sessionKey string,
	startRound, endRound int,
	hasLater bool,
	groups []stateplugins.TranscriptStatusGroup,
) ([]state.TranscriptItem, map[string][]string) {
	return stateplugins.SpliceTranscriptStatusRows(items, sessionKey, startRound, endRound, hasLater, groups,
		func(it state.TranscriptItem) int { return it.RoundIdx },
		func(it state.TranscriptItem) bool {
			return it.Kind == state.ItemTail || it.Kind == state.ItemFooter || it.Kind == state.ItemDelivery ||
				it.Kind == state.ItemTodoCard || it.Kind == state.ItemConversationCard ||
				it.Kind == state.ItemSlack
		},
		func(rowKey, groupKey string, roundIdx int) state.TranscriptItem {
			return state.TranscriptItem{Kind: state.ItemAgentStatus, Key: rowKey, GroupKey: groupKey, TopGap: 8, Turn: -1, RoundIdx: roundIdx}
		})
}

// hydrateRestoredReviewPanels 将异步水合完成的交付摘要通过宿主回调同步回已恢复的审核面板标签。
func hydrateRestoredReviewPanels(a *state.App, h *Host, turnKey string, entry *statewf.DeliveryEntry) {
	if a == nil || h == nil || h.SyncDeliveryReviewSummary == nil || entry == nil || turnKey == "" || len(entry.Summary.Files) == 0 {
		return
	}
	h.SyncDeliveryReviewSummary(entry.SessionID, turnKey, entry.Summary, entry.Undoing)
}
