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
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const deliveryDefaultRows = 3

type deliveryCtxMenuState struct {
	Open        bool
	Path        string
	DisplayPath string
	IsDeleted   bool
	Point       ui.Point
}

type deliveryRenderKey struct {
	sig        string
	fileCount  int
	undoing    bool
	allCanUndo bool
	undoCount  int
}

// BuildDeliveryCard 在最末已结算回合底部渲染「文件交付卡」（样式与交互对齐旧版 plume.delivery）。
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
				hydrateRestoredReviewPanels(a, cacheKey, entry)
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
						hydrateRestoredReviewPanels(a, cacheKey, entry)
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
	diffCacheKey := ""

	ui.Column().Key("delivery-card-"+cacheKey).Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card.Alpha(0.30)), s.BorderColor(cur.Line))
		}),
	).Children(func() {
		buildDeliveryHeader(ctx, sum, allCanUndo, undoableIDs)

		ui.Column().Style(s.Width(s.Fill), s.Padding(3)).Children(func() {
			baseCount := min(len(sum.Files), deliveryDefaultRows)
			for idx, item := range sum.Files[:baseCount] {
				buildDeliveryFileRow(ctx, idx, item)
			}
			if len(sum.Files) > deliveryDefaultRows {
				extraShown := anim.PlumeCollapseDynamic("delivery-extra-"+cacheKey, expandedSig, ctx.readRed, func() {
					for idx, item := range sum.Files[deliveryDefaultRows:] {
						buildDeliveryFileRow(ctx, deliveryDefaultRows+idx, item)
					}
				})
				buildDeliveryExpandFooter(ctx, expandedSig, len(sum.Files)-deliveryDefaultRows, extraShown)
			}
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

	var lastCtxMenu deliveryCtxMenuState
	overlay.PopoverHostKeyed(func() string {
		st := ctrl.ctxMenuSig.Get()
		if !st.Open {
			return ""
		}
		lastCtxMenu = st
		return fmt.Sprintf("%s@%.0f,%.0f", st.Path, st.Point.X, st.Point.Y)
	}, overlay.PopoverHostOptions{}, func(string) {
		buildDeliveryContextMenu(host, ctrl, cacheKey, lastCtxMenu, ui.Untrack(ctx.readMsgs))
	})
}

func buildDeliveryHeader(ctx *deliveryCardCtx, sum filechanges.Summary, allCanUndo bool, undoableIDs []string) {
	h := ctx.host
	ctrl := ctx.ctrl
	entry := ctx.entry
	pal := ctx.pal
	readMsgs := ctx.readMsgs
	detailSize := ctx.detailSize
	captionSize := ctx.captionSize
	popoutPane := ctx.windowPopoutPane()
	// 左内边距 9px 配合 15px FileDiff SVG 内缩 ~1.9px，与下方文件行 3+8=11px 文字左缘严格光学齐平。
	ui.Row().Key("delivery-hd-"+entry.TurnKey).Style(
		s.Width(s.Fill), s.MinHeight(36), s.Padding(4, 6, 4, 9),
		s.Gap(8), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Ink.Alpha(0.025)), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Icon(icons.FileDiff).Style(s.Width(15), s.Height(15), s.TextColor(palMuted(pal)), s.Shrink(0))
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(func() string { return readMsgs().DeliveryCardTitle(len(sum.Files)) }).Style(
				s.FontSize(detailSize), s.FontWeight(theme.WeightMedium), s.TextColor(palInk(pal)),
				s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
			)
			buildDeliveryCounts(sum.TotalAdded, sum.TotalRemoved, captionSize)
		})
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
	attrs := []s.Attr{
		s.Height(theme.HeightCompact), s.Padding(0, theme.Space12),
		s.Align(s.Center), s.Justify(s.Center), theme.HoverOf(pal),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			bg, fg := s.Transparent, cur.InkMuted
			if spec.Soft {
				bg, fg = cur.Card, cur.Ink
			}
			if spec.Loading {
				return s.Of(s.Radius(cur.RBtn), s.Background(bg), s.TextColor(fg), s.Opacity(0.6))
			}
			return s.Of(
				s.Radius(cur.RBtn), s.Background(bg), s.TextColor(fg),
				s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
				s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.Ink)),
			)
		}),
	}
	if !spec.Loading {
		attrs = append(attrs, s.Cursor(theme.ControlCursor()))
	}
	btn := ui.ButtonBase().Key(spec.Key).Style(attrs...).Label(spec.Label).Disabled(spec.Loading)
	if spec.Tooltip != nil {
		btn.Tooltip(spec.Tooltip)
	}
	btn.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			if spec.Icon != nil {
				ui.Icon(spec.Icon).Style(s.Width(13), s.Height(13), s.Shrink(0))
			}
			ui.Text(spec.Label).Style(s.FontSize(spec.FontSize), s.SingleLine(true))
		})
	})
	if !spec.Loading && spec.OnClick != nil {
		btn.OnClick(spec.OnClick)
	}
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
		if ev.Kind == ui.PointerPress && ev.Button == 0 {
			ctrl.clear()
		}
	})
	row.OnMenuPress(func(at ui.Point) {
		if at.X == 0 && at.Y == 0 {
			b := row.Bounds()
			at = ui.Point{X: b.X + 16, Y: b.Y + b.H}
		}
		ctrl.openContextMenu(f, at)
	})
	if h.OpenReviewPanel != nil {
		row.OnClick(func() {
			ctrl.clear()
			h.OpenReviewPanel(entry.SessionID, entry.CWD, entry.TurnKey, filepath.Base(f.DisplayPath), f.Path, entry.Summary)
			ctx.focusMain(popoutPane)
		})
	}

	row.Children(func() {
		buildDeliveryFileName(f.DisplayPath, detailSize)
		buildDeliveryCounts(f.Added, f.Removed, captionSize)
	})
}

func buildDeliveryExpandFooter(
	ctx *deliveryCardCtx,
	expandedSig *ui.Signal[bool],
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
		if expandedSig.Get() {
			return readMsgs().DeliveryCollapseFiles()
		}
		return readMsgs().DeliveryShowMoreFiles(hiddenCount)
	}
	btn := ui.ButtonBase().Key("delivery-expand-"+cacheKey).Style(
		s.Width(s.Fill), s.Height(theme.HeightSM), s.Padding(0, theme.Space8), s.Gap(theme.Space4),
		s.Justify(s.Center), s.Align(s.Center), s.Cursor(theme.ControlCursor()), theme.HoverOf(pal),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RSM), s.Background(s.Transparent), s.TextColor(cur.InkMuted),
				s.Hover(s.Background(cur.CardHover), s.TextColor(cur.Ink)),
				s.Pressed(s.Background(cur.Elevated), s.TextColor(cur.Ink)),
			)
		}),
	).Label(labelFn).Expanded(expandedSig)
	btn.Children(func() {
		ui.Text(labelFn).Style(s.FontSize(captionSize), s.SingleLine(true))
		anim.RotatingDropdownChevron(expandedSig, 13, palMuted(pal), ui.Untrack(readRed))
	})
	btn.OnClick(func() {
		ctrl.clear()
		next := !expandedSig.Peek()
		shrinking := float32(0)
		if !next && extraShown != nil {
			shrinking = extraShown.Peek()
		}
		if view != nil {
			ctx.holdTranscript(popoutPane, view, ui.Current().Now(), shrinking)
		}
		entry.Expanded = next
		expandedSig.Set(next)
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

// hydrateRestoredReviewPanels 将异步水合完成的交付摘要同步回重启恢复的空审核面板标签。
func hydrateRestoredReviewPanels(a *state.App, turnKey string, entry *statewf.DeliveryEntry) {
	if a == nil || entry == nil || turnKey == "" || len(entry.Summary.Files) == 0 {
		return
	}
	livePrefix := state.DeliveryTurnPrefix(turnKey)
	updated := false
	fill := func(tabs []*state.PanelTab) {
		for _, tab := range tabs {
			if tab == nil || tab.Kind != state.PanelReview || tab.Review == nil {
				continue
			}
			rst := tab.Review
			if len(rst.Summary.Files) > 0 {
				continue
			}
			matched := rst.TurnKey == turnKey
			if !matched && rst.SessionID == entry.SessionID {
				savedPrefix := state.DeliveryTurnPrefix(rst.TurnKey)
				matched = rst.TurnKey == "" || (livePrefix != "" && savedPrefix == livePrefix)
			}
			if !matched {
				continue
			}
			rst.TurnKey = turnKey
			rst.Summary = entry.Summary
			rst.Undoing = entry.Undoing
			if rst.OpenFiles == nil {
				rst.OpenFiles = map[string]bool{}
			}
			for _, f := range entry.Summary.Files {
				if rst.SingleFile == "" || f.Path == rst.SingleFile || f.DisplayPath == rst.SingleFile {
					rst.OpenFiles[f.Path] = true
				}
			}
			updated = true
		}
	}
	fill(a.Panels.PanelTabs)
	for _, sp := range a.Panels.SessionPanels {
		if sp != nil {
			fill(sp.Tabs)
		}
	}
	if updated {
		a.Signals.Notify(kit.DomainPanel)
	}
}
