// render_nodes.go 实现 13 类 uischema.NodeKind 的稳定键递归分发与展示/容器类节点零重建响应式渲染。
package pluginsurface

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/theme"
)

// BuildPopoverBody 在宿主提供的浮层容器内直接渲染插件声明式文档节点（不重复包裹卡片外框与插件卡片头）。
// 进度条节点的 Tooltip 会内联展示为次级说明行，按钮采用紧凑尺寸以贴合窄浮层排版。
func (st *State) BuildPopoverBody(surf Surface) {
	ms := st.mountDirectSurface("popover-direct", surf)
	st.buildPopoverBodyReactive(ms)
}

func (st *State) buildPopoverBodyReactive(ms *mountedSurface) {
	r := theme.Reader()
	initSurf := ms.surfPeek()
	kp := surfaceKeyPrefix(initSurf)

	col := ui.Column().Key(kp+"-popover-body").Style(
		s.Width(s.Fill),
		s.Padding(8, 12, 10, 12),
		s.Gap(theme.Space8),
		s.Dynamic(func() s.Attr {
			if ms.surf().Document.Disabled {
				return s.Opacity(0.55)
			}
			return s.Of()
		}),
	)
	col.Children(func() {
		ui.Show(func() bool { return len(ms.surf().Document.Nodes) > 0 }, func() {
			st.buildNodesReactive(kp, ms, func() []uischema.Node { return ms.surf().Document.Nodes }, nodeRenderMode{popover: true})
		}, func() {
			ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Tooltip) != "" }, func() {
				ui.Text(func() string { return strings.TrimSpace(ms.surf().Document.Tooltip) }).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(theme.ColorOf(r, colorInkMuted)),
				)
			})
		})
		st.buildValidationSummary(ms)
	})
	bindDisplayedSurface(col, ms)
}

type nodeRenderMode struct {
	compact bool
	popover bool
	inRow   bool
}

type keyedNode struct {
	key  string
	node uischema.Node
}

func nodeStructuralKey(n uischema.Node, pos int) string {
	switch n.Kind {
	case uischema.NodeInput:
		variant := "s"
		if n.Secret {
			variant = "p"
		} else if n.Multiline {
			variant = "m"
		}
		return "in:" + variant + ":" + n.ID
	case uischema.NodeSelect:
		return "select:" + n.Presentation + ":" + n.ID
	case uischema.NodeButton, uischema.NodeToggle, uischema.NodeShortcut:
		return string(n.Kind) + ":" + n.ID
	case uischema.NodeCardGrid:
		layout := "card"
		if n.CardGrid != nil {
			layout = n.CardGrid.EffectiveLayout()
		}
		return fmt.Sprintf("card_grid:%s:p%d", layout, pos)
	case uischema.NodeFileDrop:
		if n.FileDrop != nil {
			return "file_drop:" + n.FileDrop.ID
		}
		return fmt.Sprintf("file_drop:p%d", pos)
	case uischema.NodeImage:
		return fmt.Sprintf("image:p%d", pos)
	default:
		if n.ID != "" {
			return string(n.Kind) + ":id:" + n.ID
		}
		if n.Key != "" {
			return string(n.Kind) + ":k:" + n.Key
		}
		return fmt.Sprintf("%s:p%d", n.Kind, pos)
	}
}

func buildKeyedNodes(nodes []uischema.Node) []keyedNode {
	if len(nodes) == 0 {
		return nil
	}
	out := make([]keyedNode, len(nodes))
	counts := make(map[string]int, len(nodes))
	for i, n := range nodes {
		base := nodeStructuralKey(n, i)
		counts[base]++
		key := base
		if counts[base] > 1 {
			key = fmt.Sprintf("%s#%d", base, counts[base])
		}
		out[i] = keyedNode{key: key, node: n}
	}
	return out
}

func keyedNodesEqual(a, b []keyedNode) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].key != b[i].key || !reflect.DeepEqual(a[i].node, b[i].node) {
			return false
		}
	}
	return true
}

func findKeyedNode(list []keyedNode, key string) (uischema.Node, bool) {
	for i := range list {
		if list[i].key == key {
			return list[i].node, true
		}
	}
	return uischema.Node{}, false
}

func forKeyedNodes(nodesFn func() []uischema.Node, render func(nk string, initNode uischema.Node, nodeFn func() uischema.Node, isFirst func() bool)) {
	nodeList := ui.NewMemoFunc(func() []keyedNode {
		return buildKeyedNodes(nodesFn())
	}, keyedNodesEqual)
	keysMemo := ui.NewMemoFunc(func() []string {
		return keyedNodeKeys(nodeList.Get())
	}, slices.Equal)

	ui.For(keysMemo, func(k string) string { return k }, func(nk string) {
		initNode, ok := findKeyedNode(nodeList.Peek(), nk)
		if !ok {
			return
		}
		nodeMemo := ui.NewMemoFunc(func() uischema.Node {
			if cur, found := findKeyedNode(nodeList.Get(), nk); found {
				return cur
			}
			return initNode
		}, func(a, b uischema.Node) bool { return reflect.DeepEqual(a, b) })
		isFirst := func() bool {
			ks := keysMemo.Get()
			return len(ks) > 0 && ks[0] == nk
		}
		render(nk, initNode, nodeMemo.Get, isFirst)
	})
}

func (st *State) buildNodesReactive(keyPrefix string, ms *mountedSurface, nodesFn func() []uischema.Node, mode nodeRenderMode) {
	forKeyedNodes(nodesFn, func(nk string, initNode uischema.Node, nodeFn func() uischema.Node, _ func() bool) {
		st.renderKeyedNode(keyPrefix+"-"+nk, ms, initNode, nodeFn, mode)
	})
}

func (st *State) renderKeyedNode(nKey string, ms *mountedSurface, initNode uischema.Node, nodeFn func() uischema.Node, mode nodeRenderMode) {
	switch initNode.Kind {
	case uischema.NodeText:
		renderTextNodeReactive(nKey, nodeFn, mode.compact)
	case uischema.NodeBadge:
		renderBadgeNodeReactive(nKey, nodeFn)
	case uischema.NodeButton:
		st.renderButtonNodeReactive(nKey, ms, initNode, nodeFn, mode.compact || mode.popover)
	case uischema.NodeToggle:
		st.renderToggleNodeReactive(nKey, ms, initNode, nodeFn, mode)
	case uischema.NodeInput:
		renderInputNodeReactive(nKey, ms, initNode, nodeFn)
	case uischema.NodeSelect:
		st.renderSelectNodeReactive(nKey, ms, initNode, nodeFn, mode)
	case uischema.NodeShortcut:
		st.renderShortcutNodeReactive(nKey, ms, initNode, nodeFn)
	case uischema.NodeRow:
		st.renderRowNodeReactive(nKey, ms, nodeFn, mode)
	case uischema.NodeStack:
		st.renderStackNodeReactive(nKey, ms, nodeFn, mode)
	case uischema.NodeProgress:
		renderProgressNodeReactive(nKey, nodeFn, mode.popover)
	case uischema.NodeCallout:
		st.renderCalloutNodeReactive(nKey, ms, nodeFn, mode)
	case uischema.NodeDivider:
		renderDividerNodeReactive(nKey, nodeFn)
	case uischema.NodeKV:
		renderKVNodeReactive(nKey, nodeFn)
	case uischema.NodeCardGrid:
		st.renderCardGridNodeReactive(nKey, ms, initNode, nodeFn, mode)
	case uischema.NodeImage:
		st.renderImageNodeReactive(nKey, ms, nodeFn)
	case uischema.NodeFileDrop:
		st.renderFileDropNodeReactive(nKey, ms, initNode, nodeFn, mode)
	}
}

func renderTextNodeReactive(key string, nodeFn func() uischema.Node, compact bool) {
	r := theme.Reader()
	fontSize := theme.FontControl
	if compact {
		fontSize = theme.FontSmall
	}
	el := ui.Text(func() string { return nodeFn().Text }).Key(key).Style(
		s.FontSize(fontSize),
		s.LineHeight(1.45),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			n := nodeFn()
			col := nodeTextColor(cur, n.Tone, n.Muted)
			if n.Href != "" && n.Tone == "" && !n.Muted {
				col = cur.Accent
			}
			if n.Mono {
				return s.Of(s.TextColor(col), s.Font("monospace"))
			}
			return s.TextColor(col)
		}),
	)
	el.Tooltip(func() string {
		n := nodeFn()
		if n.Tooltip != "" {
			return n.Tooltip
		}
		return n.Href
	})
}

func renderBadgeNodeReactive(key string, nodeFn func() uischema.Node) {
	toneMemo := ui.NewMemo(func() uischema.Tone { return nodeFn().EffectiveTone() })
	ui.DynamicOn(toneMemo.Get, func(tone uischema.Tone) {
		el := display.Badge(display.BadgeSpec{
			Key:  key,
			Text: func() string { return nodeFn().Text },
			Tone: mapBadgeTone(tone),
			Dot:  true,
		})
		el.Tooltip(func() string { return nodeFn().Tooltip })
	})
}

func (st *State) renderRowNodeReactive(key string, ms *mountedSurface, nodeFn func() uischema.Node, mode nodeRenderMode) {
	ui.Row().Key(key).Style(s.Dynamic(func() s.Attr {
		n := nodeFn()
		gap := theme.Space8
		if mode.compact {
			gap = theme.Space6
		}
		if n.Gap > 0 {
			gap = float32(n.Gap)
		}
		attrs := []s.Attr{s.Gap(gap), rowAlignAttr(n.Align)}
		if !mode.compact && !mode.inRow {
			attrs = append(attrs, s.Width(s.Fill))
		} else if mode.inRow && !n.Wrap {
			attrs = append(attrs, s.NoShrink(true))
		}
		if n.Wrap {
			attrs = append(attrs, s.Wrap(true))
		}
		return s.Of(attrs...)
	})).Children(func() {
		childMode := mode
		childMode.inRow = true
		st.buildNodesReactive(key, ms, func() []uischema.Node { return nodeFn().Children }, childMode)
	})
}

func (st *State) renderStackNodeReactive(key string, ms *mountedSurface, nodeFn func() uischema.Node, mode nodeRenderMode) {
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Dynamic(func() s.Attr {
		n := nodeFn()
		gap := theme.Space6
		if n.Gap > 0 {
			gap = float32(n.Gap)
		}
		return s.Of(s.Gap(gap), stackAlignAttr(n.Align))
	})).Children(func() {
		childMode := mode
		childMode.inRow = false
		st.buildNodesReactive(key, ms, func() []uischema.Node { return nodeFn().Children }, childMode)
	})
}

func renderProgressNodeReactive(key string, nodeFn func() uischema.Node, inlineCaption bool) {
	r := theme.Reader()
	col := ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(theme.Space4))
	if !inlineCaption {
		col.Tooltip(func() string { return nodeFn().Tooltip })
	}
	col.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space6)).Children(func() {
			ui.Show(func() bool { return nodeFn().Label != "" }, func() {
				ui.Text(func() string { return nodeFn().Label }).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorInkMuted)))
			})
			ui.Text(func() string {
				n := nodeFn()
				if n.Indeterminate {
					return "进行中"
				}
				return fmt.Sprintf("%d%%", int(progressRatioClamped(n)*100+0.5))
			}).Style(
				s.FontSize(theme.FontCaption),
				s.FontFeatures("tnum"),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					if nodeFn().Indeterminate {
						return s.TextColor(cur.InkFaint)
					}
					return s.TextColor(cur.InkMuted)
				}),
			)
		})
		ui.Box().Key(key+"-track").Style(
			s.Width(s.Fill), s.Height(6), s.Radius(3), s.Background(theme.ColorOf(r, colorLine)), s.Overflow(s.Clip),
		).Children(func() {
			ui.Box().Key(key+"-fill").Style(
				s.Height(6),
				s.Radius(3),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					n := nodeFn()
					widthPct := float32(36)
					fc := progressToneColor(cur, n.Tone)
					if n.Indeterminate {
						fc = fc.Alpha(theme.Lerp(0.55, 0.70, cur.DarkMix))
					} else {
						widthPct = progressRatioClamped(n) * 100
					}
					return s.Of(s.Width(s.Percent(widthPct)), s.Background(fc))
				}),
			)
		})
		if inlineCaption {
			ui.Show(func() bool { return strings.TrimSpace(nodeFn().Tooltip) != "" }, func() {
				ui.Text(func() string { return strings.TrimSpace(nodeFn().Tooltip) }).Style(
					s.FontSize(theme.FontMicro), s.LineHeight(1.35), s.TextColor(theme.ColorOf(r, colorInkFaint)),
				)
			})
		}
	})
}

func progressRatioClamped(n uischema.Node) float32 {
	val, _ := n.NumberValue()
	maxV := n.EffectiveMax()
	if math.IsNaN(val) || math.IsInf(val, 0) || maxV <= 0 {
		return 0
	}
	rv := val / maxV
	if rv < 0 {
		return 0
	}
	if rv > 1 {
		return 1
	}
	return float32(rv)
}

func (st *State) renderCalloutNodeReactive(key string, ms *mountedSurface, nodeFn func() uischema.Node, mode nodeRenderMode) {
	isCardMemo := ui.NewMemo(func() bool {
		n := nodeFn()
		return n.EffectiveTone() == uischema.ToneNeutral && strings.TrimSpace(n.Text) == "" && len(n.Children) > 0
	})
	ui.DynamicOn(isCardMemo.Get, func(isCard bool) {
		if isCard {
			st.renderNeutralSectionCardReactive(key, ms, nodeFn, mode)
			return
		}
		st.renderAlertCalloutNodeReactive(key, ms, nodeFn, mode)
	})
}

func (st *State) renderAlertCalloutNodeReactive(key string, ms *mountedSurface, nodeFn func() uischema.Node, mode nodeRenderMode) {
	r := theme.Reader()
	iconMemo := ui.NewMemo(func() string { return strings.TrimSpace(nodeFn().Icon) })
	ui.Row().Key(key).Style(
		s.Width(s.Fill), s.Padding(theme.Space8, theme.Space10), s.Gap(theme.Space8),
		s.Align(s.Start), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			_, bg, border := calloutColors(cur, nodeFn().EffectiveTone())
			return s.Of(s.Radius(cur.RBtn), s.Background(bg), s.BorderColor(border))
		}),
	).Children(func() {
		accentFn := theme.ColorOf(r, func(cur theme.Palette) s.Color {
			accent, _, _ := calloutColors(cur, nodeFn().EffectiveTone())
			return accent
		})
		ui.DynamicOn(iconMemo.Get, func(iconName string) {
			if iconName != "" {
				ui.Icon(resolveSurfaceIcon(iconName)).Style(
					s.Width(14), s.Height(14), s.Margin(2, 0, 0, 0), s.NoShrink(true),
					s.TextColor(accentFn),
				)
				return
			}
			ui.Box().Style(
				s.Width(6), s.Height(6), s.Radius(3), s.Margin(5, 0, 0, 0), s.NoShrink(true),
				s.Background(accentFn),
			)
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space4)).Children(func() {
			ui.Show(func() bool { return nodeFn().Title != "" }, func() {
				ui.Text(func() string { return nodeFn().Title }).Style(
					s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightSemibold), s.TextColor(theme.ColorOf(r, colorInk)),
				)
			})
			ui.Show(func() bool { return nodeFn().Text != "" }, func() {
				ui.Text(func() string { return nodeFn().Text }).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(theme.ColorOf(r, colorInkMuted)),
				)
			})
			childMode := mode
			childMode.inRow = false
			st.buildNodesReactive(key, ms, func() []uischema.Node { return nodeFn().Children }, childMode)
		})
	})
}

func renderDividerNodeReactive(key string, nodeFn func() uischema.Node) {
	r := theme.Reader()
	ui.Show(func() bool { return nodeFn().Label != "" }, func() {
		display.DividerRow(display.DividerRowSpec{Key: key, Text: func() string { return nodeFn().Label }})
	}, func() {
		ui.Box().Key(key).Style(s.Width(s.Fill), s.Height(1), s.Background(theme.ColorOf(r, colorLineSoft)))
	})
}

func renderKVNodeReactive(key string, nodeFn func() uischema.Node) {
	r := theme.Reader()
	row := ui.Row().Key(key).Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space8))
	row.Tooltip(func() string {
		n := nodeFn()
		if n.Tooltip != "" {
			return n.Tooltip
		}
		return n.Href
	})
	row.Children(func() {
		ui.Text(func() string { return nodeFn().Key }).Style(
			s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorInkMuted)), s.NoShrink(true),
		)
		ui.Text(func() string {
			val, _ := nodeFn().StringValue()
			return val
		}).Style(
			s.FontSize(theme.FontCaption),
			s.Grow(1),
			s.MinWidth(0),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				n := nodeFn()
				col := nodeTextColor(cur, n.Tone, false)
				if n.Mono {
					return s.Of(s.TextColor(col), s.Font("monospace"))
				}
				return s.TextColor(col)
			}),
		)
	})
}

func rowAlignAttr(align string) s.Attr {
	switch align {
	case "start":
		return s.Align(s.Start)
	case "end":
		return s.Align(s.End)
	case "stretch":
		return s.Align(s.Stretch)
	case "between":
		return s.Of(s.Align(s.Center), s.Justify(s.SpaceBetween))
	default:
		return s.Align(s.Center)
	}
}

func stackAlignAttr(align string) s.Attr {
	switch align {
	case "start":
		return s.Align(s.Start)
	case "center":
		return s.Align(s.Center)
	case "end":
		return s.Align(s.End)
	case "between":
		return s.Justify(s.SpaceBetween)
	default:
		return s.Align(s.Stretch)
	}
}

func mapBadgeTone(tone uischema.Tone) display.BadgeTone {
	switch tone {
	case uischema.ToneInfo:
		return display.BadgeInfo
	case uischema.ToneSuccess:
		return display.BadgeSuccess
	case uischema.ToneWarning:
		return display.BadgeWarning
	case uischema.ToneDanger:
		return display.BadgeDanger
	default:
		return display.BadgeNeutral
	}
}

func nodeTextColor(p theme.Palette, tone uischema.Tone, muted bool) s.Color {
	switch tone {
	case uischema.ToneInfo:
		return p.Accent
	case uischema.ToneSuccess:
		return p.Ok
	case uischema.ToneWarning:
		return p.Warning
	case uischema.ToneDanger:
		return p.Danger
	default:
		if muted {
			return p.InkMuted
		}
		return p.Ink
	}
}

func progressToneColor(p theme.Palette, tone uischema.Tone) s.Color {
	switch tone {
	case uischema.ToneSuccess:
		return p.Ok
	case uischema.ToneWarning:
		return p.Warning
	case uischema.ToneDanger:
		return p.Danger
	case uischema.ToneNeutral:
		return p.InkMuted
	default:
		return p.Accent
	}
}

func calloutColors(p theme.Palette, tone uischema.Tone) (accent, bg, border s.Color) {
	switch tone {
	case uischema.ToneInfo:
		accent = p.Accent
	case uischema.ToneSuccess:
		accent = p.Ok
	case uischema.ToneWarning:
		accent = p.Warning
	case uischema.ToneDanger:
		accent = p.Danger
	default:
		return p.InkMuted, p.Elevated, p.LineSoft
	}
	bg = accent.Alpha(theme.Lerp(0.08, 0.12, p.DarkMix))
	border = accent.Alpha(theme.Lerp(0.22, 0.30, p.DarkMix))
	return accent, bg, border
}
