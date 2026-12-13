// handed_off_strip.go 实现主输入框上方的已交出关联会话进度条（对齐 Electron HandedOffStrip）与工具卡片底行「由 X 代答」。
package cards

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// HandedOffStatus 描述关联会话在主输入框上方进度条中的当前执行态。
type HandedOffStatus string

const (
	HandedOffRunning HandedOffStatus = "running"
	HandedOffWaiting HandedOffStatus = "waiting"
	HandedOffDone    HandedOffStatus = "done"
	HandedOffFailed  HandedOffStatus = "failed"
)

// HandedOffItem 描述单条正在运行或等待审批的已交出关联会话快照。
type HandedOffItem struct {
	SessionID   string
	Title       string
	Status      HandedOffStatus
	CurrentStep string
	Role        string
	WaitingText string
	UseSpinner  bool
	Reduced     bool
}

// HasHandedOffStripForSession 报告指定会话当前是否存在活跃派生会话接管条，供底部辅助条槽零延迟计算底距。
func HasHandedOffStripForSession(a *state.App, sessionID string) bool {
	if a == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	return len(collectHandedOffItems(a, strings.TrimSpace(sessionID), true)) > 0
}

// BuildHandedOffStripForSession 统一扫描当前会话派生的全部活跃顶层会话（spawn-session / side-chat / plan handoff），
// 仅在存在运行中或等待审批会话时于待办卡片上方渲染 HandedOffStrip（对齐 Electron Composer.tsx）。
func BuildHandedOffStripForSession(a *state.App, h *Host, m locales.Messages, paneID, sessionID string) {
	if a == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	oid, pal := strings.TrimSpace(sessionID), theme.Reader()
	readRed := reducedReader(a, pal, false)
	itemsMemo := ui.NewMemoFunc(func() []HandedOffItem {
		_ = a.Signals.Watch(kit.DomainChat)
		_ = a.Signals.Watch(kit.DomainOverlays)
		_ = a.Signals.Watch(kit.DomainSidebar)
		return collectHandedOffItems(a, oid, readRed())
	}, slices.Equal)
	idsMemo := ui.NewMemoFunc(func() []string {
		items := itemsMemo.Get()
		ids := make([]string, len(items))
		for i, it := range items {
			ids[i] = it.SessionID
		}
		return ids
	}, slices.Equal)
	ui.Show(func() bool { return len(idsMemo.Get()) > 0 }, func() {
		buildHandedOffStripLive(pal, m, paneID, itemsMemo, idsMemo, readRed, h.orEmpty().OpenSession)
	})
}

func buildHandedOffStripLive(
	pal ui.Reader[theme.Palette],
	m locales.Messages,
	keyPrefix string,
	itemsMemo *ui.Memo[[]HandedOffItem],
	idsMemo *ui.Memo[[]string],
	readRed func() bool,
	onOpen func(sessionID string),
) {
	readMsgs := localeMsgsReader(ui.Current(), m)
	pfx := ""
	if trimmed := strings.TrimSpace(keyPrefix); trimmed != "" {
		pfx = trimmed + "-"
	}
	ui.Column().Key(pfx+"handed-off-strip").Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.For(idsMemo, func(id string) string { return id }, func(itemID string) {
			rowMemo := ui.NewMemo(func() struct {
				idx  int
				item HandedOffItem
			} {
				for i, it := range itemsMemo.Get() {
					if it.SessionID == itemID {
						return struct {
							idx  int
							item HandedOffItem
						}{i, it}
					}
				}
				return struct {
					idx  int
					item HandedOffItem
				}{idx: -1}
			})
			buildHandedOffStripRow(pal, readMsgs, pfx, itemID, rowMemo, readRed, onOpen)
		})
	})
}

func resolveHandedOffRowDisplay(it HandedOffItem, m locales.Messages) (title, step, aria string) {
	sid := strings.TrimSpace(it.SessionID)
	title = cmp.Or(strings.TrimSpace(it.Title), sid, m.TrayNewSessionFallback())
	step = strings.TrimSpace(it.CurrentStep)
	if it.Status == HandedOffWaiting {
		if wt := strings.TrimSpace(it.WaitingText); wt != "" {
			step = wt
		} else if step == "" {
			step = m.SidebarStatusApproval()
		}
	}
	if step == "" && it.Status == HandedOffFailed {
		step = m.HandedOffStoppedShort()
	}
	aria = title
	if step != "" {
		aria = title + " · " + step
	}
	return title, step, aria
}

func buildHandedOffStripRow(pal ui.Reader[theme.Palette], readMsgs func() locales.Messages, pfx, itemID string, rowMemo *ui.Memo[struct {
	idx  int
	item HandedOffItem
}], readRed func() bool, onOpen func(sessionID string)) {
	sid := strings.TrimSpace(itemID)
	clickable := onOpen != nil && sid != ""
	titleFn := func() string {
		t, _, _ := resolveHandedOffRowDisplay(rowMemo.Get().item, readMsgs())
		return t
	}
	stepFn := func() string {
		_, st, _ := resolveHandedOffRowDisplay(rowMemo.Get().item, readMsgs())
		return st
	}
	ariaFn := func() string {
		_, _, a := resolveHandedOffRowDisplay(rowMemo.Get().item, readMsgs())
		return a
	}
	extra := []s.Attr{
		theme.HoverOf(pal),
		s.Dynamic(func() s.Attr {
			if rowMemo.Get().idx > 0 {
				return s.Of(s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.Get().LineSoft))
			}
			return s.BorderWidth(0)
		}),
	}
	if clickable {
		extra = append(extra, theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Hover(s.Background(cur.CardHover)), s.Focused(s.Background(cur.CardHover)), s.Pressed(s.Background(cur.Elevated)))
		}))
	}
	spec := primitive.ClickableBoxSpec{
		Key:        pfx + "handed-off-row-" + sid,
		Label:      ariaFn,
		Tone:       primitive.ToneBare,
		FillWidth:  true,
		Height:     36,
		Padding:    s.Padding(0, 12),
		Disabled:   func() bool { return !clickable },
		ExtraStyle: extra,
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
				statusKeyMemo := ui.NewMemo(func() struct {
					st         HandedOffStatus
					useSpinner bool
				} {
					it := rowMemo.Get().item
					return struct {
						st         HandedOffStatus
						useSpinner bool
					}{it.Status, it.UseSpinner}
				})
				ui.DynamicOn(statusKeyMemo.Get, func(k struct {
					st         HandedOffStatus
					useSpinner bool
				}) {
					buildHandedOffStatusSlot(k.st, k.useSpinner, ui.Untrack(readRed), pal)
				})
				ui.Text(titleFn).Style(
					s.FontSize(13), s.TextColor(palMuted(pal)),
					s.MaxWidth(s.Percent(45)), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(0),
				)
				ui.Show(func() bool { return stepFn() != "" }, func() {
					ui.Show(func() bool { return rowMemo.Get().item.Status == HandedOffRunning }, func() {
						ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip)).Children(func() {
							primitive.Text(primitive.TextSpec{
								Value:         stepFn,
								FontSize:      13,
								Color:         palFaint(pal),
								GlideLitColor: palInk(pal),
								TabularNums:   true,
								SingleLine:    true,
								Glide:         func() bool { return !readRed() },
							})
						})
					}, func() {
						ui.Text(stepFn).Style(
							s.FontSize(13), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
							s.TextColor(func() s.Color {
								cur := pal.Get()
								switch rowMemo.Get().item.Status {
								case HandedOffWaiting:
									return cur.Warning
								case HandedOffFailed:
									return cur.Danger
								default:
									return cur.InkFaint
								}
							}),
						)
					})
				}, func() {
					ui.Spacer().Style(s.MinWidth(4))
				})
				if clickable {
					ui.Icon(icons.Chevron).Style(s.Width(12), s.Height(12), s.TextColor(palFaint(pal)), s.Shrink(0))
				}
			})
		},
	}
	if clickable {
		spec.OnClick = func() { onOpen(sid) }
	}
	primitive.ClickableBox(spec)
}

func collectHandedOffItems(a *state.App, oid string, paletteReduced bool) []HandedOffItem {
	var children []session.Summary
	for _, sum := range a.Sessions {
		if sum.Archived || sum.IsChild() || sum.IsSubsession() {
			continue
		}
		if sum.SpawnOriginID() == oid {
			children = append(children, sum)
		}
	}
	if len(children) == 0 {
		return nil
	}
	slices.SortStableFunc(children, func(x, y session.Summary) int {
		if d := cmp.Compare(x.CreatedAt, y.CreatedAt); d != 0 {
			return d
		}
		return cmp.Compare(x.ID, y.ID)
	})
	reduced := paletteReduced || a.ReduceMotion()
	useSpinner := a.Prefs.RunningIndicatorStyle() == "spinner"
	items := make([]HandedOffItem, 0, len(children))
	for _, ch := range children {
		waiting := false
		waitingTitle := ""
		for _, pa := range a.AgentRuntime.Approvals {
			if pa != nil && pa.Req.SessionID == ch.ID {
				waiting = true
				waitingTitle = strings.TrimSpace(pa.Req.Title)
				break
			}
		}
		running := false
		step := ""
		if v := a.Views[ch.ID]; v != nil {
			if v.Cancel != nil {
				running = true
			}
			step = strings.TrimSpace(v.ActiveToolStep)
			if step == "" {
				step = strings.TrimSpace(v.LastToolSummary)
			}
		}
		if !running && HasBlockingBackgroundWork(a, ch.ID) {
			running = true
		}
		if !waiting && !running {
			continue
		}
		status := HandedOffRunning
		if waiting {
			status = HandedOffWaiting
		}
		items = append(items, HandedOffItem{
			SessionID:   ch.ID,
			Title:       ch.Title,
			Status:      status,
			CurrentStep: step,
			WaitingText: waitingTitle,
			UseSpinner:  useSpinner,
			Reduced:     reduced,
		})
	}
	return items
}

// BuildHandedOffStrip 在主输入框上方渲染在跑或等审批的关联会话进度条与当前步，点击可跳转对应会话。
func BuildHandedOffStrip(m locales.Messages, items []HandedOffItem, onOpen func(sessionID string)) {
	BuildHandedOffStripScoped(m, "", items, onOpen)
}

// BuildHandedOffStripScoped 按 keyPrefix 隔离多窗格键命名渲染已交出关联会话进度条（36px 行高、步骤扫光、Chevron 箭头）。
func BuildHandedOffStripScoped(m locales.Messages, keyPrefix string, items []HandedOffItem, onOpen func(sessionID string)) {
	if len(items) == 0 {
		return
	}
	c, pal := ui.Current(), theme.Reader()
	readMsgs := localeMsgsReader(c, m)
	pfx := ""
	if trimmed := strings.TrimSpace(keyPrefix); trimmed != "" {
		pfx = trimmed + "-"
	}
	ui.Column().Key(pfx+"handed-off-strip").Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		for idx, item := range items {
			it, rowIdx := item, idx
			sid := strings.TrimSpace(it.SessionID)
			rowMemo := ui.NewMemo(func() struct {
				idx  int
				item HandedOffItem
			} {
				return struct {
					idx  int
					item HandedOffItem
				}{rowIdx, it}
			})
			buildHandedOffStripRow(pal, readMsgs, pfx, cmp.Or(sid, fmt.Sprintf("%d", rowIdx)), rowMemo, reducedReader(nil, pal, it.Reduced), func(target string) {
				if onOpen != nil && sid != "" {
					onOpen(sid)
				}
			})
		}
	})
}

func buildHandedOffStatusSlot(status HandedOffStatus, useSpinner, reduced bool, pal ui.Reader[theme.Palette]) {
	ui.Box().Style(s.Width(14), s.Height(14), s.Shrink(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		switch status {
		case HandedOffWaiting:
			ui.Box().Style(s.Width(7), s.Height(7), s.Radius(3.5), s.Background(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Warning })))
		case HandedOffFailed:
			ui.Icon(icons.TriangleAlert).Style(s.Width(12), s.Height(12), s.TextColor(palDanger(pal)))
		case HandedOffDone:
			ui.Icon(icons.Check).Style(s.Width(12), s.Height(12), s.TextColor(palOk(pal)))
		default:
			if useSpinner {
				anim.DrawActionSpinner(12, palAccent(pal), reduced)
				return
			}
			anim.DrawPlumeBreathe(12, palAccent(pal), theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Violet }), reduced)
		}
	})
}

// BuildAnsweredBy 在工具卡片底部渲染轻量的「由 X 代答」归属注脚行。
func BuildAnsweredBy(_ locales.Messages, byLabel string) {
	who := strings.TrimSpace(byLabel)
	if who == "" {
		return
	}
	c, pal := ui.Current(), theme.Reader()
	textFn := func() string {
		return locales.In(c.Locale()).CollabAnsweredBy(who)
	}
	ui.Row().Key("answered-by-"+who).Style(
		s.Width(s.Fill), s.Padding(5, 10), s.Gap(5), s.Align(s.Center),
		s.BorderWidth(1, 0, 0, 0), s.BorderColor(palLineSoft(pal)),
	).Children(func() {
		ui.Icon(icons.CornerDownLeft).Style(s.Width(11), s.Height(11), s.TextColor(palFaint(pal)), s.Shrink(0))
		ui.Text(textFn).Style(s.FontSize(11.5), s.TextColor(palMuted(pal)), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
	})
}

// CollectTranscriptRoundRefs 按与对话流切轮一致的规则提取每个回合的工具调用集合与起止时间窗。
func CollectTranscriptRoundRefs(messages []*state.ChatMessage) []stateplugins.TranscriptRoundRef {
	return stateplugins.BuildTranscriptRoundRefs(len(messages), func(i int) (bool, int64, []string) {
		m := messages[i]
		if m == nil {
			return false, 0, nil
		}
		reg, startMs := m.Mine && !m.Steered && m.Delivery == nil && !IsBackgroundCommandDelivery(m) && !IsSpawnedReportDelivery(m), todoMsgStartMs(m)
		var ids []string
		for _, tc := range m.ToolCalls {
			if tc != nil && strings.TrimSpace(tc.Id) != "" {
				ids = append(ids, strings.TrimSpace(tc.Id))
			}
		}
		return reg, startMs, ids
	})
}
