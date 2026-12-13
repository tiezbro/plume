// delivery_row.go 实现关联会话投递行的插件扩展派发、对齐 Electron DeliveryRow 的无框过程行与对话流插件工具卡片派发入口。
package cards

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// DeliveryRowSpec 描述对话流中关联会话投递/汇报行的纯值上下文、展示信息与跳转回调。
type DeliveryRowSpec struct {
	Key           string
	PaneID        string
	SessionID     string
	MessageSeq    int
	DeliveryKind  string
	SourceSession string
	TargetSession string
	ToolCallID    string
	Title         string
	Status        string
	Summary       string
	Body          string
	Details       json.RawMessage
	Width         float32
	DefaultOpen   bool
	Reduced       bool
	OnOpenSource  func(sessionID string)
}

// TryBuildPluginToolCard 查询已启用 ChatCardContributor 是否声明接管目标工具调用卡片；
// 命中时交由插件自绘并返回 true，未命中返回 false 由宿主回落默认工具组渲染。
func TryBuildPluginToolCard(a *state.App, m locales.Messages, req stateplugins.ToolCardReq) bool {
	if a == nil || a.RT == nil || a.RT.Ext == nil || a.RT.Ext.Plugins == nil {
		return false
	}
	cc := a.RT.Ext.Plugins.FindToolCardContributor(req)
	if cc == nil {
		return false
	}
	cc.BuildToolCard(m, req)
	return true
}

// BuildDeliveryRow 渲染关联会话投递/汇报行：优先委托匹配的 ChatCardContributor 自绘，
// 未命中插件时回落为对齐 Electron DefaultDelivery 的无框过程行与右侧跳转按钮。
func BuildDeliveryRow(a *state.App, h *Host, m locales.Messages, spec DeliveryRowSpec) {
	summary := strings.TrimSpace(spec.Summary)
	if summary == "" {
		summary = strings.TrimSpace(spec.Title)
	}
	req := stateplugins.DeliveryRowReq{
		PaneID:        spec.PaneID,
		SessionID:     spec.SessionID,
		MessageSeq:    spec.MessageSeq,
		DeliveryKind:  spec.DeliveryKind,
		SourceSession: spec.SourceSession,
		TargetSession: spec.TargetSession,
		ToolCallID:    spec.ToolCallID,
		Status:        spec.Status,
		Summary:       summary,
		Body:          spec.Body,
		Details:       spec.Details,
		Width:         spec.Width,
	}
	render := func() {
		if a != nil && a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil {
			if cc := a.RT.Ext.Plugins.FindDeliveryRowContributor(req); cc != nil {
				cc.BuildDeliveryRow(m, req)
				return
			}
		}
		buildFallbackDeliveryRow(a, h.orEmpty(), spec)
	}
	if a != nil {
		ui.DynamicOn(func() uint64 { return a.Signals.Watch(kit.DomainPlugins) }, func(uint64) { render() })
		return
	}
	render()
}

func deliveryHasOutcome(status string) (hasOutcome, failed bool) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "failed", "error":
		return true, true
	case "aborted", "stopped", "cancelled", "canceled", "incomplete":
		return true, false
	}
	return false, false
}

func deliveryOutcomeLabel(status string, m locales.Messages) (label string, failed bool) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "failed", "error":
		return m.ToolStatusFailed(), true
	case "aborted", "stopped", "cancelled", "canceled", "incomplete":
		return m.DeliveryOutcomeIncomplete(), false
	}
	return "", false
}

func resolveDeliveryTitle(a *state.App, spec DeliveryRowSpec) string {
	for _, cand := range []string{spec.Title, spec.Summary} {
		if t := strings.TrimSpace(cand); t != "" {
			return t
		}
	}
	targetID := strings.TrimSpace(spec.SourceSession)
	if targetID == "" {
		targetID = strings.TrimSpace(spec.TargetSession)
	}
	if a != nil && targetID != "" {
		if sum, ok := a.FindSession(targetID); ok && strings.TrimSpace(sum.Title) != "" {
			return strings.TrimSpace(sum.Title)
		}
	}
	return targetID
}

func buildFallbackDeliveryRow(a *state.App, h *Host, spec DeliveryRowSpec) {
	c, pal := ui.Current(), theme.Reader()
	readMsgs := localeMsgsReader(c, locales.Messages{})
	readRed := reducedReader(a, pal, spec.Reduced)
	title := resolveDeliveryTitle(a, spec)
	fromPrefixFn := func() string { return readMsgs().DeliveryFromLinkedSession() }
	openTipFn := func() string { return readMsgs().DeliveryOpenLinkedSession() }
	targetID := strings.TrimSpace(spec.SourceSession)
	if targetID == "" {
		targetID = strings.TrimSpace(spec.TargetSession)
	}
	var onJump func()
	if targetID != "" && spec.OnOpenSource != nil {
		onJump = func() { spec.OnOpenSource(targetID) }
	} else if targetID != "" && h.OpenSession != nil {
		onJump = func() { h.OpenSession(targetID) }
	}
	rowKey := strings.TrimSpace(spec.Key)
	if rowKey == "" {
		rowKey = "delivery-row-" + spec.SessionID + "-" + targetID + "-" + spec.ToolCallID
	}
	bodyText := strings.TrimSpace(spec.Body)
	hasBody := bodyText != ""
	// 结果标签是否为空只取决于状态，构建体内用语言无关的结果判断，避免读语言触发整窗重建。
	hasOutcome, failed := deliveryHasOutcome(spec.Status)
	outcomeTextFn := func() string {
		lbl, _ := deliveryOutcomeLabel(spec.Status, readMsgs())
		return lbl
	}
	ariaLabelFn := func() string {
		if targetID != "" {
			pf := fromPrefixFn()
			if title != "" {
				return pf + " " + title
			}
			return pf
		}
		return title
	}

	openSig, hotSig := ui.NewSignal(spec.DefaultOpen), ui.NewSignal(false)
	fgAnim := faintToMutedHoverColor(pal, hotSig)
	chevDeg := anim.AnimateToOrJump(func() float32 {
		if openSig.Get() {
			return 90
		}
		return 0
	}, ui.Animation{Duration: collabChevronAnimDur, Ease: theme.EasePlumeOut}, readRed)

	leadIcon := icons.Inbox
	if failed {
		leadIcon = icons.CircleAlert
	} else if targetID != "" {
		leadIcon = icons.SquarePen
	}

	ui.Column().Key(rowKey).Style(s.Width(s.Fill)).Children(func() {
		ui.Row().Key(rowKey+"-hdr").Style(
			s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), s.Height(24), s.Align(s.Center), s.Gap(4),
		).Children(func() {
			toggleSpec := primitive.ClickableBoxSpec{
				Key:        rowKey + "-toggle",
				Label:      ariaLabelFn,
				Tone:       primitive.ToneBare,
				Radius:     primitive.RadiusSM,
				Height:     24,
				Padding:    s.Padding(0),
				Expanded:   openSig.Get,
				Disabled:   func() bool { return !hasBody },
				ExtraStyle: []s.Attr{s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), theme.HoverOf(pal)},
				Children: func(_ primitive.InteractiveState) {
					ui.Row().Style(s.Align(s.Center), s.Gap(6), s.MaxWidth(s.Percent(100))).Children(func() {
						leadColAttr := s.TextColor(fgAnim.Get)
						if failed {
							leadColAttr = s.TextColor(palDanger(pal))
						}
						ui.Icon(leadIcon).Style(s.Width(13), s.Height(13), leadColAttr, s.Shrink(0))
						if targetID != "" {
							ui.RichText(func() {
								ui.Spans(func() []ui.Span {
									cur := pal.Get()
									prefixCol := cur.InkMuted
									if openSig.Get() {
										prefixCol = cur.Ink
									}
									spans := []ui.Span{{Text: fromPrefixFn(), Style: s.Of(s.FontSize(13), s.TextColor(prefixCol))}}
									if title != "" {
										spans = append(spans, ui.Span{Text: " " + title, Style: s.Of(s.FontSize(13), s.TextColor(cur.Ink))})
									}
									return spans
								})
							}).Style(s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
						} else {
							ui.Text(title).Style(
								s.FontSize(13), s.TextColor(fgAnim.Get), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
							)
						}
						if hasOutcome {
							outColAttr := s.TextColor(fgAnim.Get)
							if failed {
								outColAttr = s.TextColor(palDanger(pal))
							}
							ui.Text(outcomeTextFn).Style(
								s.FontSize(13), outColAttr, s.Margin(0, 0, 0, 2), s.SingleLine(true), s.Shrink(0),
							)
						}
						if hasBody {
							ui.Icon(icons.Chevron).Key(rowKey+"-chev").Style(
								s.Width(12), s.Height(12), s.Shrink(0),
								s.TextColor(func() s.Color { return fgAnim.Get().Alpha(0.80) }),
								ui.LivePose(func() s.Transform { return s.Transform{Rotate: chevDeg.Get()} }),
							)
						}
					})
				},
			}
			var onFocus func(bool)
			if hasBody {
				toggleSpec.OnHover, onFocus = makeHotStateHandlers(hotSig)
				toggleSpec.OnClick = func() { openSig.Set(!openSig.Peek()) }
			}
			toggle := primitive.ClickableBox(toggleSpec)
			if onFocus != nil {
				toggle.OnFocus(onFocus)
			}

			if onJump != nil {
				curP := pal.Peek()
				action.IconButton(action.IconSpec{
					Key:      rowKey + "-jump",
					Icon:     icons.ArrowUpRight,
					Label:    openTipFn,
					Tooltip:  openTipFn,
					Size:     20,
					IconSize: 12,
					Radius:   curP.RSM,
					OnClick:  onJump,
				})
			}
		})

		if hasBody {
			anim.PlumeCollapseDynamic(rowKey+"-body", openSig, readRed, func() {
				ui.Box().Key(rowKey+"-body-inner").Style(
					s.Width(s.Fill), s.Margin(6, 0, 0, 0),
					s.BorderWidth(0, 0, 0, 2), s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Line })), s.Padding(0, 0, 0, 12),
				).Children(func() {
					if h.BuildMarkdown != nil {
						docDir := ""
						if a != nil {
							docDir = a.SessionCWD(spec.SessionID)
						}
						h.BuildMarkdown(rowKey+"-md", bodyText, docDir)
						return
					}
					ui.Text(bodyText).Style(s.FontSize(13), s.LineHeight(1.5), s.TextColor(palMuted(pal))).Selectable()
				})
			})
		}
	})
}

func collectTurnChangeRefs(turnMsgs []*state.ChatMessage, rev int) ([]*llm.FileChangeRef, string) {
	var refs []*llm.FileChangeRef
	var parts []string
	for _, m := range turnMsgs {
		if m == nil {
			continue
		}
		if m.FileChanges != nil {
			refs = append(refs, m.FileChanges)
			parts = append(parts, strings.Join(m.FileChanges.IDs, "+"), m.FileChanges.Warning)
		}
		for _, tc := range m.ToolCalls {
			if tc == nil || tc.Changes == nil {
				continue
			}
			refs = append(refs, tc.Changes)
			parts = append(parts, strings.Join(tc.Changes.IDs, "+"), tc.Changes.Warning)
		}
	}
	if len(refs) == 0 {
		return nil, ""
	}
	return refs, fmt.Sprintf("r%d:%s", rev, strings.Join(parts, "|"))
}

// FormatTurnStatsBadge 按当前默认语言格式化轮次耗时与吞吐角标。
func FormatTurnStatsBadge(stats *state.TurnFooterStats) (badge, tip string) {
	return FormatTurnStatsBadgeFor(locales.In(i18n.Locale()), stats)
}

// FormatTurnStatsBadgeFor 按指定语言格式化轮次耗时、吞吐与悬停明细。
func FormatTurnStatsBadgeFor(m locales.Messages, stats *state.TurnFooterStats) (badge, tip string) {
	if stats == nil || stats.TotalDuration <= 0 {
		return "", ""
	}
	decode := stats.DecodeDuration
	if decode <= 0 {
		decode = stats.TotalDuration
	}
	if stats.OutputTokens > 0 && decode > 0 {
		badge = fmt.Sprintf("%s · %.1f tok/s", kit.FormatSpan(stats.TotalDuration), float64(stats.OutputTokens)/decode.Seconds())
	} else {
		badge = kit.FormatSpan(stats.TotalDuration)
	}
	var lines []string
	if stats.ModelDuration > 0 && stats.RequestCount > 0 {
		lines = append(lines, m.ChatTurnMetaSummary(kit.FormatSpan(stats.TotalDuration), kit.FormatSpan(stats.ModelDuration), stats.RequestCount))
	}
	if stats.OutputTokens > 0 && decode > 0 {
		lines = append(lines, m.ChatTurnMetaDecode(stats.OutputTokens, kit.FormatSpan(decode)))
	}
	return badge, strings.Join(lines, "\n")
}

// HoverColor 返回随悬停信号动态切换的响应式颜色函数。
func HoverColor(hovered *ui.Signal[bool], idle, hover s.Color) func() s.Color {
	return func() s.Color {
		if hovered.Get() {
			return hover
		}
		return idle
	}
}

func palInk(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Ink })
}
func palMuted(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.InkMuted })
}
func palFaint(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.InkFaint })
}
func palIcon(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Icon })
}
func palIconMuted(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.IconMuted })
}
func palAccent(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Accent })
}
func palDanger(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Danger })
}
func palOk(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Ok })
}
func palLineSoft(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.LineSoft })
}
func reducedReader(a *state.App, r ui.Reader[theme.Palette], extra bool) func() bool {
	pr := theme.ReducedOf(r)
	return func() bool { return extra || (a != nil && a.ReduceMotion()) || pr() }
}

func localeMsgsReader(c *ui.Context, fallback locales.Messages) func() locales.Messages {
	return func() locales.Messages {
		if c != nil {
			return locales.In(c.Locale())
		}
		return fallback
	}
}

func watchAppDomains(a *state.App, domains ...kit.UIDomain) {
	if a == nil {
		return
	}
	for _, d := range domains {
		_ = a.Signals.Watch(d)
	}
}

func makeHotStateHandlers(hotSig *ui.Signal[bool]) (onHover func(bool), onFocus func(bool)) {
	var hovered, focused bool
	syncHot := func() {
		hotSig.Set(hovered || focused)
	}
	return func(in bool) {
			hovered = in
			syncHot()
		}, func(in bool) {
			focused = in
			syncHot()
		}
}

func faintToMutedHoverColor[H ui.BoolValue](pal ui.Reader[theme.Palette], hot H) *ui.AnimatedColor {
	return anim.ChevronHoverColor(
		pal,
		hot,
		func(cur theme.Palette) s.Color { return cur.InkFaint },
		func(cur theme.Palette) s.Color { return cur.InkMuted },
	)
}

func todoMsgStartMs(m *state.ChatMessage) int64 {
	if !m.CreatedAt.IsZero() {
		return m.CreatedAt.UnixMilli()
	}
	if !m.StartedAt.IsZero() {
		return m.StartedAt.UnixMilli()
	}
	for _, tc := range m.ToolCalls {
		if tc != nil && !tc.StartedAt.IsZero() {
			return tc.StartedAt.UnixMilli()
		}
	}
	return 0
}
