// render.go 实现 12 类原生轻槽位的稳定结构 Retained 渲染入口（紧凑行、轻条幅、轻徽标、轻卡片与侧栏）。
package pluginsurface

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

func (st *State) mountScopedSurfaceList(
	scopeKey string,
	fetch func() []Surface,
	container func(children func()),
	renderOne func(*mountedSurface),
) {
	scopeRev := st.watchScope(scopeKey, fetch)
	docKeys := ui.NewMemoFunc(func() []string {
		_ = scopeRev.Get()
		cur := fetch()
		if len(cur) == 0 {
			return nil
		}
		out := make([]string, len(cur))
		for i, surf := range cur {
			out[i] = surfaceDocKey(surf)
		}
		return out
	}, slices.Equal)

	ui.Show(func() bool { return len(docKeys.Get()) > 0 }, func() {
		container(func() {
			ui.For(docKeys, func(k string) string { return k }, func(dk string) {
				initial, ok := findSurfaceByDocKey(fetch(), dk)
				if !ok {
					return
				}
				ms := st.mountSurface(scopeKey, initial, func() (Surface, bool) {
					return findSurfaceByDocKey(fetch(), dk)
				})
				renderOne(ms)
			})
		})
	})
}

// BuildSlot 按原生轻槽位类型挂载全局作用域响应式 Retained 渲染器，并在 SetSurfaces 更新时自动增量更新属性；
// 返回挂载时刻该槽位是否已有活跃快照，空槽位时不产出任何可见元素。
func (st *State) BuildSlot(slot uischema.SlotKind) bool {
	return st.BuildSlotForSession(slot, "")
}

// BuildSlotForSession 按原生轻槽位类型与可选会话作用域挂载响应式 Retained 渲染器，
// 全局文档（SessionID == ""）与匹配 sessionID 的会话私有文档同时可见。
func (st *State) BuildSlotForSession(slot uischema.SlotKind, sessionID string) bool {
	return st.BuildSlotForSessionFiltered(slot, sessionID, nil)
}

// BuildSlotForSessionFiltered 按原生轻槽位类型、可选会话作用域与自定义过滤谓词挂载响应式 Retained 渲染器；
// filter 为空时等价于 BuildSlotForSession，常用于混排槽位中排除已由原生视图接管或当前作用域不应展示的声明式表面。
func (st *State) BuildSlotForSessionFiltered(slot uischema.SlotKind, sessionID string, filter func(Surface) bool) bool {
	if st == nil || !slot.IsNativeSlot() {
		return false
	}
	isInline := slot == uischema.SlotComposerChip ||
		slot == uischema.SlotComposerItem ||
		slot == uischema.SlotSessionToolbar ||
		slot == uischema.SlotTurnFooter ||
		slot == uischema.SlotReplyAction
	fetch := func() []Surface {
		cur := st.slotSurfacesForSession(slot, sessionID)
		return visibleSlotSurfaces(slot, cur, filter)
	}
	has := len(fetch()) > 0
	scopeKey := "slot:" + string(slot) + "\x00" + sessionID
	if filter != nil {
		// 因为不同调用方可能在同一 slot+sessionID 上挂载不同过滤谓词，所以为带过滤的挂载分配独立 scopeKey，避免 watchScope 互相覆盖 fetch。
		st.mountSeq++
		scopeKey = fmt.Sprintf("%s\x00f#%d", scopeKey, st.mountSeq)
	}
	switch {
	case isInline:
		st.mountScopedSurfaceList(scopeKey, fetch, func(children func()) {
			ui.Row().Key("pslot-"+string(slot)).Style(s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space6)).Children(children)
		}, func(ms *mountedSurface) { st.buildInlineSurfaceReactive(ms) })
	case slot == uischema.SlotSessionMark:
		st.mountScopedSurfaceList(scopeKey, fetch, func(children func()) {
			ui.Row().Key("pslot-"+string(slot)).Style(s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space4)).Children(children)
		}, func(ms *mountedSurface) { st.buildMarkSurfaceReactive(ms) })
	case slot == uischema.SlotComposerAbove:
		st.mountCollapsibleBannerList(scopeKey, fetch, func(ms *mountedSurface) {
			st.buildComposerAboveBannerReactive(ms)
		})
	case slot == uischema.SlotWelcomeLine || slot == uischema.SlotComposerHint || slot == uischema.SlotDeleteNote:
		st.mountScopedSurfaceList(scopeKey, fetch, func(children func()) {
			ui.Column().Key("pslot-"+string(slot)).Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(children)
		}, func(ms *mountedSurface) { st.buildBannerSurfaceReactive(ms) })
	case slot == uischema.SlotPageSidebar:
		st.mountScopedSurfaceList(scopeKey, fetch, func(children func()) {
			ui.Column().Key("pslot-"+string(slot)).Style(s.Width(s.Fill), s.Gap(theme.Space10)).Children(children)
		}, func(ms *mountedSurface) { st.buildPageSidebarReactive("", ms) })
	case slot == uischema.SlotGeneralSettings:
		st.mountScopedSurfaceList(scopeKey, fetch, func(children func()) {
			ui.Column().Key("pslot-"+string(slot)).Style(s.Width(s.Fill), s.Gap(theme.Space2)).Children(children)
		}, func(ms *mountedSurface) { st.buildGeneralSettingsSurfaceReactive(ms) })
	default:
		st.mountScopedSurfaceList(scopeKey, fetch, func(children func()) {
			ui.Column().Key("pslot-"+string(slot)).Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(children)
		}, func(ms *mountedSurface) { st.buildSurfaceCardReactive(ms) })
	}
	return has
}

func visibleSlotSurfaces(slot uischema.SlotKind, items []Surface, filter func(Surface) bool) []Surface {
	if len(items) == 0 {
		return nil
	}
	var out []Surface
	for _, item := range items {
		if isHiddenSlotSurface(slot, item) {
			continue
		}
		if filter != nil && !filter(item) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func isHiddenSlotSurface(slot uischema.SlotKind, surf Surface) bool {
	doc := surf.Document
	switch slot {
	case uischema.SlotComposerItem:
		return doc.Disabled && isIconOnlySurface(doc)
	case uischema.SlotComposerAbove, uischema.SlotWelcomeLine, uischema.SlotComposerHint, uischema.SlotDeleteNote, uischema.SlotGeneralSettings:
		// 横幅、提醒与常规页嵌入行槽位发布 Disabled 且空 Nodes 视作显式清空，不渲染空占位。
		return doc.Disabled && len(doc.Nodes) == 0
	default:
		return false
	}
}

// BuildEnvSections 挂载指定会话环境卡片位置（EnvPosition）的响应式环境区块渲染器；
// 返回挂载时刻是否存在文档，空态时零节点输出并在快照更新后自动呈现。
func (st *State) BuildEnvSections(pos uischema.EnvPosition) bool {
	if st == nil || !pos.Valid() {
		return false
	}
	fetch := func() []Surface { return st.envSectionSurfaces(pos) }
	has := len(fetch()) > 0
	st.mountScopedSurfaceList("env:"+string(pos), fetch, func(children func()) {
		ui.Column().Key("pslot-env-"+string(pos)).Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(children)
	}, func(ms *mountedSurface) { st.buildSurfaceCardReactive(ms) })
	return has
}

// BuildNativeSettings 挂载指定纯 Go 插件的 native_settings 原生配置表单响应式渲染器；
// 返回挂载时刻是否存在文档，空态时零节点输出并在快照更新后自动呈现。
func (st *State) BuildNativeSettings(owner string) bool {
	if st == nil || owner == "" {
		return false
	}
	fetch := func() []Surface { return st.nativeSettingsSurfaces(owner) }
	has := len(fetch()) > 0
	st.mountScopedSurfaceList("settings:"+owner, fetch, func(children func()) {
		ui.Column().Key("pslot-settings-"+owner).Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(children)
	}, func(ms *mountedSurface) { st.buildNativeSettingsSurfaceReactive(ms) })
	return has
}

// BuildSurfaceCard 渲染单份原生轻文档卡片，完整呈现来源标识、标题副标题、声明式节点及校验反馈。
func (st *State) BuildSurfaceCard(surf Surface) {
	ms := st.mountDirectSurface("card-direct", surf)
	st.buildSurfaceCardReactive(ms)
}

func (st *State) buildSurfaceCardReactive(ms *mountedSurface) {
	r := theme.Reader()
	initSurf := ms.surfPeek()
	keyPrefix := surfaceKeyPrefix(initSurf)

	variant := display.CardSurface
	if initSurf.Document.Slot == uischema.SlotNativeSettings || initSurf.Document.Slot == uischema.SlotEnvSection {
		variant = display.CardElevated
	}

	card := display.Card(display.CardSpec{
		Key:     keyPrefix,
		Variant: variant,
		PadY:    theme.Space10,
		PadX:    theme.Space12,
		Gap:     theme.Space8,
	}, func() {
		ui.Row().Key(keyPrefix+"-meta").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			ui.Text(func() string { return "插件 · " + surfaceOwnerLabel(ms.surf()) }).Style(
				s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium),
				s.TextColor(theme.ColorOf(r, colorInkMuted)), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			)
			ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Badge) != "" }, func() {
				display.Badge(display.BadgeSpec{
					Key:      keyPrefix + "-badge",
					Text:     func() string { return strings.TrimSpace(ms.surf().Document.Badge) },
					Tone:     display.BadgeNeutral,
					FontSize: theme.FontMicro,
				})
			})
		})
		ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Title) != "" }, func() {
			ui.Text(func() string { return strings.TrimSpace(ms.surf().Document.Title) }).Style(
				s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold), s.TextColor(theme.ColorOf(r, colorInk)),
			)
		})
		ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Subtitle) != "" }, func() {
			ui.Text(func() string { return strings.TrimSpace(ms.surf().Document.Subtitle) }).Style(
				s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(theme.ColorOf(r, colorInkMuted)),
			)
		})
		st.buildNodesReactive(keyPrefix, ms, func() []uischema.Node { return ms.surf().Document.Nodes }, nodeRenderMode{})
		st.buildValidationSummary(ms)
	})
	card.Style(s.Dynamic(func() s.Attr {
		if ms.surf().Document.Disabled {
			return s.Opacity(0.55)
		}
		return s.Of()
	}))
	card.Tooltip(func() string { return strings.TrimSpace(ms.surf().Document.Tooltip) })
	bindDisplayedSurface(card, ms)
}

type inlineSurfaceShape uint8

const (
	inlineShapeEmpty inlineSurfaceShape = iota
	inlineShapeIconOnly
	inlineShapeChipOnly
	inlineShapeNodes
)

func classifyInlineShape(doc uischema.Document) inlineSurfaceShape {
	if len(doc.Nodes) > 0 {
		return inlineShapeNodes
	}
	if isIconOnlySurface(doc) {
		return inlineShapeIconOnly
	}
	if inlineLabel(doc) != "" {
		return inlineShapeChipOnly
	}
	return inlineShapeEmpty
}

func (st *State) buildInlineSurfaceReactive(ms *mountedSurface) {
	initSurf := ms.surfPeek()
	keyPrefix := surfaceKeyPrefix(initSurf)
	shapeMemo := ui.NewMemo(func() inlineSurfaceShape {
		return classifyInlineShape(ms.surf().Document)
	})
	ui.DynamicOn(shapeMemo.Get, func(shape inlineSurfaceShape) {
		switch shape {
		case inlineShapeIconOnly:
			st.renderIconOnlyComposerButtonReactive(keyPrefix, ms)
		case inlineShapeChipOnly:
			st.renderInlineChipReactive(keyPrefix, ms)
		case inlineShapeNodes:
			st.renderInlineNodesRowReactive(keyPrefix, ms)
		}
	})
}

func (st *State) renderInlineChipReactive(keyPrefix string, ms *mountedSurface) {
	r := theme.Reader()
	guard := newActionPressGuard()
	actionIDFn := func() string { return ms.surfPeek().Document.ID }
	disabledFn := func() bool { return ms.surf().Document.Disabled }
	labelFn := func() string { return inlineLabel(ms.surf().Document) }
	tipFn := func() string { return inlineTooltip(ms.surf()) }

	el := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:      keyPrefix + "-chip",
		Label:    labelFn,
		Tooltip:  tipFn,
		Tone:     primitive.ToneCard,
		Radius:   primitive.RadiusSM,
		Height:   theme.HeightXS,
		Padding:  s.Padding(0, theme.Space8),
		Justify:  s.Center,
		Disabled: disabledFn,
		ExtraStyle: []s.Attr{
			s.BorderWidth(1),
			s.Dynamic(func() s.Attr {
				cur := r.Get()
				attrs := []s.Attr{
					s.Background(cur.Input),
					s.BorderColor(cur.LineSoft),
					s.TextColor(cur.InkMuted),
					s.FontWeight(theme.WeightRegular),
				}
				if disabledFn() {
					attrs = append(attrs, s.Opacity(0.45))
				}
				return s.Of(attrs...)
			}),
		},
		OnClick: func() { guard.submitClick(ms, actionIDFn) },
		Children: func(_ primitive.InteractiveState) {
			ui.Text(labelFn).Style(s.FontSize(theme.FontLabel), s.SingleLine(true))
		},
	})
	guard.attachPress(el, ms, actionIDFn)
	bindDisplayedSurface(el, ms)
}

func (st *State) renderInlineNodesRowReactive(keyPrefix string, ms *mountedSurface) {
	r := theme.Reader()
	row := ui.Row().Key(keyPrefix).Style(
		s.Align(s.Center),
		s.Wrap(true),
		s.Gap(theme.Space6),
		s.Dynamic(func() s.Attr {
			if ms.surf().Document.Disabled {
				return s.Opacity(0.55)
			}
			return s.Of()
		}),
	).Tooltip(func() string { return inlineTooltip(ms.surf()) })

	row.Children(func() {
		ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Title) != "" }, func() {
			ui.Text(func() string { return strings.TrimSpace(ms.surf().Document.Title) }).Style(
				s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium),
				s.TextColor(theme.ColorOf(r, colorInkMuted)), s.SingleLine(true),
			)
		})
		ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Badge) != "" }, func() {
			display.Badge(display.BadgeSpec{
				Key:      keyPrefix + "-badge",
				Text:     func() string { return strings.TrimSpace(ms.surf().Document.Badge) },
				Tone:     display.BadgeNeutral,
				FontSize: theme.FontMicro,
			})
		})
		st.buildNodesReactive(keyPrefix, ms, func() []uischema.Node { return ms.surf().Document.Nodes }, nodeRenderMode{compact: true})
		st.buildValidationSummary(ms)
	})
	bindDisplayedSurface(row, ms)
}

func (st *State) buildMarkSurfaceReactive(ms *mountedSurface) {
	initSurf := ms.surfPeek()
	keyPrefix := surfaceKeyPrefix(initSurf)
	row := ui.Row().Key(keyPrefix).Style(s.Align(s.Center), s.Wrap(true), s.Gap(theme.Space4)).Tooltip(func() string {
		return inlineTooltip(ms.surf())
	})
	row.Children(func() {
		ui.Show(func() bool { return inlineLabel(ms.surf().Document) != "" }, func() {
			display.Badge(display.BadgeSpec{
				Key:      keyPrefix + "-mark",
				Text:     func() string { return inlineLabel(ms.surf().Document) },
				Tone:     display.BadgeInfo,
				Dot:      true,
				FontSize: theme.FontMicro,
			})
		})
		st.buildNodesReactive(keyPrefix, ms, func() []uischema.Node { return ms.surf().Document.Nodes }, nodeRenderMode{compact: true})
	})
	bindDisplayedSurface(row, ms)
}

func (st *State) mountCollapsibleBannerList(
	scopeKey string,
	fetch func() []Surface,
	renderOne func(*mountedSurface),
) {
	scopeRev := st.watchScope(scopeKey, fetch)
	var lastSnap []Surface
	var lastKeys []string
	syncSnap := func() bool {
		cur := fetch()
		if len(cur) > 0 {
			lastSnap = cur
			keys := make([]string, len(cur))
			for i, surf := range cur {
				keys[i] = surfaceDocKey(surf)
			}
			lastKeys = keys
			return true
		}
		return false
	}
	openMemo := ui.NewMemo(func() bool {
		_ = scopeRev.Get()
		return syncSnap()
	})
	docKeys := ui.NewMemoFunc(func() []string {
		// 直接依赖 scopeRev，保证活跃状态同为 true 时替换文档（card_a -> card_b）立即刷新键切片。
		_ = scopeRev.Get()
		syncSnap()
		return lastKeys
	}, slices.Equal)

	display.CollapseDynamic("pslot-collapse-"+scopeKey, openMemo.Get, theme.Reduced(), func() {
		ui.Show(func() bool { return len(docKeys.Get()) > 0 }, func() {
			ui.Column().Key("pslot-composer_above").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
				ui.For(docKeys, func(k string) string { return k }, func(dk string) {
					lookup := func() (Surface, bool) {
						if surf, ok := findSurfaceByDocKey(fetch(), dk); ok {
							return surf, true
						}
						// 收起动效完成前保留最近快照，避免横幅内容提前清空导致空白塌陷。
						return findSurfaceByDocKey(lastSnap, dk)
					}
					initial, ok := lookup()
					if !ok {
						return
					}
					ms := st.mountSurface(scopeKey, initial, lookup)
					renderOne(ms)
				})
			})
		})
	})
}

func hasDangerToneNodes(nodes []uischema.Node) bool {
	for _, n := range nodes {
		if n.Tone == uischema.ToneDanger {
			return true
		}
		if len(n.Children) > 0 && hasDangerToneNodes(n.Children) {
			return true
		}
	}
	return false
}

func (st *State) buildComposerAboveBannerReactive(ms *mountedSurface) {
	r := theme.Reader()
	initSurf := ms.surfPeek()
	keyPrefix := surfaceKeyPrefix(initSurf)

	banner := ui.Row().Key(keyPrefix).Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Gap(theme.Space8),
		s.Padding(theme.Space2, theme.Space8),
		s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			attrs := []s.Attr{
				s.Radius(cur.RBtn),
				s.Background(cur.Shell.MixOklab(cur.Card, 0.60)),
				s.BorderColor(cur.LineSoft),
			}
			if ms.surf().Document.Disabled {
				attrs = append(attrs, s.Opacity(0.55))
			}
			return s.Of(attrs...)
		}),
	).Tooltip(func() string { return strings.TrimSpace(ms.surf().Document.Tooltip) })

	banner.Children(func() {
		ui.DynamicOn(func() string { return strings.TrimSpace(ms.surf().Document.Icon) }, func(iconName string) {
			if iconName == "" {
				return
			}
			ic := resolveSurfaceIcon(iconName)
			if ic == nil {
				return
			}
			ui.Icon(ic).Style(
				s.Width(13), s.Height(13), s.NoShrink(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
					if strings.EqualFold(iconName, "clock") || hasDangerToneNodes(ms.surf().Document.Nodes) {
						return cur.Danger
					}
					return cur.InkMuted
				})),
			)
		})
		ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Title) != "" }, func() {
			ui.Text(func() string { return strings.TrimSpace(ms.surf().Document.Title) }).Style(
				s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
				s.TextColor(theme.ColorOf(r, colorInk)), s.SingleLine(true), s.NoShrink(true),
			)
		})
		ui.Column().Key(keyPrefix+"-body").Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2), s.Padding(theme.Space2, 0)).Children(func() {
			ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Subtitle) != "" }, func() {
				ui.Text(func() string { return strings.TrimSpace(ms.surf().Document.Subtitle) }).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.35), s.TextColor(theme.ColorOf(r, colorInkMuted)), s.SingleLine(true),
				)
			})
			st.buildNodesReactive(keyPrefix, ms, func() []uischema.Node { return ms.surf().Document.Nodes }, nodeRenderMode{compact: true})
			st.buildValidationSummary(ms)
		})
		ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Badge) != "" }, func() {
			display.Badge(display.BadgeSpec{
				Key:      keyPrefix + "-badge",
				Text:     func() string { return strings.TrimSpace(ms.surf().Document.Badge) },
				Tone:     display.BadgeNeutral,
				FontSize: theme.FontMicro,
			})
		})
	})
	bindDisplayedSurface(banner, ms)
}

func (st *State) buildBannerSurfaceReactive(ms *mountedSurface) {
	r := theme.Reader()
	initSurf := ms.surfPeek()
	keyPrefix := surfaceKeyPrefix(initSurf)
	isDelete := initSurf.Document.Slot == uischema.SlotDeleteNote

	banner := ui.Column().Key(keyPrefix).Style(
		s.Width(s.Fill),
		s.Padding(theme.Space8, theme.Space10),
		s.Gap(theme.Space4),
		s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg, border := cur.Card, cur.LineSoft
			if isDelete {
				bg = cur.Danger.Alpha(theme.Lerp(0.06, 0.10, cur.DarkMix))
				border = cur.Danger.Alpha(theme.Lerp(0.24, 0.34, cur.DarkMix))
			}
			attrs := []s.Attr{s.Radius(cur.RBtn), s.Background(bg), s.BorderColor(border)}
			if ms.surf().Document.Disabled {
				attrs = append(attrs, s.Opacity(0.55))
			}
			return s.Of(attrs...)
		}),
	).Tooltip(func() string { return strings.TrimSpace(ms.surf().Document.Tooltip) })

	banner.Children(func() {
		ui.Show(func() bool {
			doc := ms.surf().Document
			return strings.TrimSpace(doc.Title) != "" || strings.TrimSpace(doc.Badge) != ""
		}, func() {
			ui.Row().Key(keyPrefix+"-hd").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Title) != "" }, func() {
					titleColFn := colorInk
					if isDelete {
						titleColFn = colorDanger
					}
					ui.Text(func() string { return strings.TrimSpace(ms.surf().Document.Title) }).Style(
						s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
						s.TextColor(theme.ColorOf(r, titleColFn)), s.Grow(1), s.MinWidth(0),
					)
				})
				ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Badge) != "" }, func() {
					tone := display.BadgeNeutral
					if isDelete {
						tone = display.BadgeDanger
					}
					display.Badge(display.BadgeSpec{
						Key:      keyPrefix + "-badge",
						Text:     func() string { return strings.TrimSpace(ms.surf().Document.Badge) },
						Tone:     tone,
						FontSize: theme.FontMicro,
					})
				})
			})
		})
		ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Subtitle) != "" }, func() {
			ui.Text(func() string { return strings.TrimSpace(ms.surf().Document.Subtitle) }).Style(
				s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(theme.ColorOf(r, colorInkMuted)),
			)
		})
		st.buildNodesReactive(keyPrefix, ms, func() []uischema.Node { return ms.surf().Document.Nodes }, nodeRenderMode{})
		st.buildValidationSummary(ms)
	})
	bindDisplayedSurface(banner, ms)
}

func (st *State) buildValidationSummary(ms *mountedSurface) {
	if ms == nil || ms.draft == nil || ms.draft.validationError == nil {
		return
	}
	r := theme.Reader()
	errSig := ms.draft.validationError
	ui.Show(func() bool { return errSig.Get() != "" }, func() {
		ui.Text(errSig).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorDanger)))
	})
}

// surfaceKeyPrefix 为表面生成不含数据修订号的稳定键前缀，避免数据刷新导致子树重建。
func surfaceKeyPrefix(surf Surface) string {
	var b strings.Builder
	b.WriteString("psurf-")
	b.WriteString(surf.Owner)
	b.WriteByte('-')
	b.WriteString(surf.Generation)
	if surf.SurfaceID != "" {
		b.WriteByte('-')
		b.WriteString(surf.SurfaceID)
	}
	if surf.SessionID != "" {
		b.WriteByte('-')
		b.WriteString(surf.SessionID)
	}
	b.WriteByte('-')
	b.WriteString(surf.Document.ID)
	return b.String()
}

func surfaceOwnerLabel(surf Surface) string {
	if label := strings.TrimSpace(surf.OwnerName); label != "" {
		return label
	}
	return surf.Owner
}

func inlineLabel(doc uischema.Document) string {
	title := strings.TrimSpace(doc.Title)
	badge := strings.TrimSpace(doc.Badge)
	switch {
	case title != "" && badge != "":
		return title + " · " + badge
	case title != "":
		return title
	default:
		return badge
	}
}

func inlineTooltip(surf Surface) string {
	if tip := strings.TrimSpace(surf.Document.Tooltip); tip != "" {
		return tip
	}
	if owner := surfaceOwnerLabel(surf); owner != "" {
		return "插件 · " + owner
	}
	return ""
}
