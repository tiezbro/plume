// model_menu.go 管理模型元数据分组、收藏过滤、检索逻辑以及输入框/设置页模型触发器（MyGo 1.0 Retained Mode）。
package modelmenu

import (
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

// 对齐 Plume ModelMenu.tsx + Popover.tsx + theme.css 的常量。
const (
	modelMenuWideWidth          = overlay.PopoverWidthWide // MENU_WIDTH.wide
	modelMenuRailWidth  float32 = 380                      // MODEL_MENU_RAIL_WIDTH
	modelMenuMaxHeight  float32 = 420                      // MODEL_MENU_MAX_HEIGHT
	modelMenuSearchFrom         = 8                        // SEARCH_FROM
	modelMenuShortcuts          = 4                        // SHORTCUTS
	modelMenuInset              = overlay.PopoverMenuInset
	modelMenuRowHeight          = overlay.PopoverMenuRowH
)

// modelMenuSection 是菜单里画出来的一块：收藏列表，或一个供应商。
type modelMenuSection struct {
	key      string
	title    string
	models   []int // a.models 的下标
	foldable bool  // 收藏列表不能折：它已经是短的那版了
}

// syncAllModelMenuSignals 差量同步主窗口与所有独立会话副窗已注册窗格的模型目录信号，避免广播粗粒度 DomainOverlays。
func (a *view) syncAllModelMenuSignals() {
	syncWin := func(w *state.WindowScope) {
		if w == nil {
			return
		}
		for _, id := range w.ActiveOverlayPaneIDs() {
			if ps := w.Pane(id); ps != nil {
				ps.SyncModelMenuSignals()
			}
		}
	}
	syncWin(a.mainWindow())
	for _, sw := range a.panels.SessionWindows {
		if sw != nil && sw.Scope != nil {
			syncWin(sw.Scope)
		}
	}
}

// toggleModelStar 对齐 Plume toggleFavourite：加在末尾、取消保序，避免重排常用列表。
func (a *view) toggleModelStar(id string) {
	for i, st := range a.prefs.StarredModels {
		if st == id {
			a.prefs.StarredModels = append(a.prefs.StarredModels[:i], a.prefs.StarredModels[i+1:]...)
			a.savePreferences()
			a.syncAllModelMenuSignals()
			return
		}
	}
	a.prefs.StarredModels = append(a.prefs.StarredModels, id)
	a.savePreferences()
	a.syncAllModelMenuSignals()
}

// filterModelGroupsFor 对齐 Plume model-grouping.ts filterGroups：
// 不分大小写、忽略空格/下划线/连字符；供应商名命中保留整组，否则匹配模型显示名或 modelID。
func (a *view) filterModelGroupsFor(ps *state.PaneScope, groups []state.ModelGroup, query string) []state.ModelGroup {
	needle := kit.NormalizeModelSearch(query)
	if needle == "" {
		return groups
	}
	search := a.ensureModelMenuCacheFor(ps).Search
	var out []state.ModelGroup
	for _, g := range groups {
		normProv := g.NormProvider
		if normProv == "" && g.Provider != "" {
			normProv = kit.NormalizeModelSearch(g.Provider)
		}
		if strings.Contains(normProv, needle) {
			out = append(out, g)
			continue
		}
		var matched []int
		for _, idx := range g.Models {
			entry := search[idx]
			if strings.Contains(entry.NormName, needle) || strings.Contains(entry.NormModelID, needle) {
				matched = append(matched, idx)
			}
		}
		if len(matched) > 0 {
			out = append(out, state.ModelGroup{Provider: g.Provider, NormProvider: normProv, Models: matched})
		}
	}
	return out
}

func (a *view) favouriteIndices(groups []state.ModelGroup, starred []string) []int {
	if len(starred) == 0 {
		return nil
	}
	models := a.models()
	inGroups := map[string]int{}
	for _, g := range groups {
		for _, idx := range g.Models {
			inGroups[models[idx].Id] = idx
		}
	}
	var rows []int
	for _, id := range starred {
		if idx, ok := inGroups[id]; ok {
			rows = append(rows, idx)
		}
	}
	return rows
}

func (a *view) openModelMenuFor(cp *state.ChatPane) {
	win := a.windowForPane(cp)
	ps := win.EnsurePane(cp)
	if ps == nil {
		return
	}
	// 因为左右分屏与独立副窗模型菜单相互独立，所以这里仅关闭本窗格自身的旧弹层，绝不误关兄弟分屏或他窗。
	ps.CloseTransientPopovers()
	ps.ModelMenu.Open = true
	win.SetAnchorPane(cp)
	ps.ModelMenu.Query = ""
	ps.ModelMenu.PrevQuery = ""
	ps.ModelMenu.Pick = state.RailPickAll
	ps.ModelMenu.Active = 0
	ps.ModelMenu.Keyed = false
	kit.EnsureScroll(&ps.ModelMenu.Scroll).ScrollTo(0, 0)
	ps.ModelMenu.PtrInit = false
	ps.ModelMenu.LastPtr = ui.Point{X: -1, Y: -1}
	ps.SyncModelMenuSignals()
}

func (a *view) closeModelMenuFor(ps *state.PaneScope) {
	if ps == nil || !ps.ModelMenu.Open {
		return
	}
	ps.ModelMenu.Open = false
	if win := ps.Window(); win != nil && win.AnchorPaneID == ps.PaneID {
		win.ClearAnchorPane()
	}
	ps.SyncModelMenuSignals()
}

// composerModelTriggerLabel 返回当前激活窗格生效模型及其展示名称（重名时带供应商前缀）。
func (a *view) composerModelTriggerLabel() (state.ComposerModel, string) {
	return a.composerModelTriggerLabelFor(a.activePane())
}

// composerModelTriggerLabelFor 返回目标 ChatPane 生效模型及其展示名称（重名时带供应商前缀）。
func (a *view) composerModelTriggerLabelFor(cp *state.ChatPane) (state.ComposerModel, string) {
	cache := a.ensureModelMenuCache()
	model, ok := a.modelForPane(cp)
	if !ok {
		model = a.currentComposerModel()
	}
	label := model.Name
	if cache.Clashes[strings.ToLower(strings.TrimSpace(model.Name))] {
		label = model.Provider + " · " + model.Name
	}
	return model, label
}

func modelTriggerTooltip(m locales.Messages, model state.ComposerModel) string {
	if strings.TrimSpace(model.Window) != "" {
		return m.ModelTooltipWithWindow(model.Provider, model.Name, model.Window)
	}
	if strings.TrimSpace(model.Provider) != "" {
		return model.Provider + " · " + model.Name
	}
	return model.Name
}

// sessionMotionScopeFor 返回触发器槽位的会话隔离键：切换会话或切换空白页项目时换新槽位跳过翻落与宽度弹簧，
// 同会话内手动切换模型时保持不变以保留原有切换动效。
func (a *view) sessionMotionScopeFor(cp *state.ChatPane) string {
	if sid := a.paneSessionID(cp); sid != "" {
		return sid
	}
	return "blank:" + a.prefs.SelectedProjectID
}

func paneScopedKey(cp *state.ChatPane, name string) string {
	if cp != nil {
		return cp.ScopedKey(name)
	}
	return name
}

type triggerModelSnap struct {
	id    string
	label string
	brand kit.ModelBrand
}

// buildModelTriggerFor 为指定 ChatPane 画模型切换触发器并隔离按钮 Key 与锚点元素引用。
func (a *view) buildModelTriggerFor(compact bool, cp *state.ChatPane) {
	c := ui.Current()
	pal := theme.Reader()
	palRed := theme.ReducedOf(pal)
	readMsgs := func() locales.Messages { return locales.In(c.Locale()) }

	scopeMemo := ui.NewMemo(func() string {
		_ = a.signals.Watch(kit.DomainComposer)
		_ = a.signals.Watch(kit.DomainOverlays)
		_ = a.signals.Watch(kit.DomainChat)
		_ = a.signals.Watch(kit.DomainSettings)
		return a.sessionMotionScopeFor(cp)
	})
	modelSnapMemo := ui.NewMemo(func() triggerModelSnap {
		_ = a.signals.Watch(kit.DomainComposer)
		_ = a.signals.Watch(kit.DomainOverlays)
		model, label := a.composerModelTriggerLabelFor(cp)
		return triggerModelSnap{id: model.Id, label: label, brand: kit.BrandOfModel(model.ModelID, model.Name)}
	})
	tipMemo := ui.NewMemo(func() string {
		_ = a.signals.Watch(kit.DomainComposer)
		_ = a.signals.Watch(kit.DomainOverlays)
		model, _ := a.composerModelTriggerLabelFor(cp)
		return modelTriggerTooltip(readMsgs(), model)
	})
	// 因为 openModelMenuFor/closeModelMenuFor 仅差量同步本窗格 PaneSignals，所以直接订阅窗格信号，避免跨分屏争抢全局锚点。
	ps := a.paneScopeFor(cp)
	paneSig := ps.PaneSignals()
	openHereMemo := ui.NewMemo(func() bool {
		return paneSig != nil && paneSig.ModelMenuOpen.Get()
	})
	isReduced := func() bool {
		_ = a.signals.Watch(kit.DomainOverlays)
		_ = a.signals.Watch(kit.DomainComposer)
		return a.reduceMotion() || palRed()
	}

	padEdges := s.Edges{Left: 7, Right: 6}
	outerGap, innerGap, padH := float32(4), float32(5), float32(13)
	if compact {
		padEdges = s.Edges{Left: 4, Right: 4}
		outerGap, innerGap, padH = 3, 3, 8
	}

	btn := ui.ButtonBase().Key(paneScopedKey(cp, "composer-model-btn")).Style(
		s.Height(28), s.Shrink(1), s.MinWidth(0), s.MaxWidth(260), s.Overflow(s.Clip),
		s.Padding(padEdges), s.Gap(outerGap),
		s.Align(s.Center), s.Cursor(theme.ControlCursor()),
		s.Background(s.Transparent),
		theme.HoverOf(pal),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn),
				s.Hover(s.Background(cur.CardHover)),
				s.When(openHereMemo, s.Background(cur.CardHover)),
			)
		}),
	).Tooltip(tipMemo)
	if cp != nil {
		cp.ModelBtnHandle = btn
	}

	// 厂商标和名字按模型换 key：外层宽度以无过冲临界阻尼弹簧平滑伸缩，内部先轻快退旧再接力落新，丝滑且零重影。
	roll := anim.VerticalRollTransition()
	textStyle := s.Of(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium))
	maxSlotW := float32(260) - padH - outerGap - 12
	targetSlotWMemo := ui.NewMemo(func() float32 {
		lbl := modelSnapMemo.Get().label
		textW := c.ShapeText(lbl, textStyle, 0).Width
		return min(maxSlotW, 14+innerGap+textW+2)
	})

	chevKey := "composer-model-chev"
	if cp != nil && cp.ID != "" {
		chevKey = cp.ID + ":" + chevKey
	}
	inkCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })
	iconMutedCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.IconMuted })

	lastScope := ui.Untrack(scopeMemo.Get)
	lastModelLabel := ui.Untrack(modelSnapMemo.Get).label
	slotMounted := false
	ui.Watch(modelSnapMemo.Get, func(ms, _ triggerModelSnap) {
		if scopeMemo.Peek() == lastScope {
			lastModelLabel = ms.label
		}
	})
	fadeSpec := ui.Animation{Duration: 110 * time.Millisecond, Ease: anim.EasePlumeOut, NonMotion: true}
	btn.Children(func() {
		ui.DynamicOn(scopeMemo.Get, func(scope string) {
			curLabel := ui.Untrack(modelSnapMemo.Get).label
			fadeCross := slotMounted && scope != lastScope && curLabel != lastModelLabel && !ui.Untrack(isReduced)
			slotMounted, lastScope, lastModelLabel = true, scope, curLabel
			animW := anim.AnimateToOrJump(targetSlotWMemo.Get, ui.Animation{
				Spring: ui.SpringOptions{Duration: 240 * time.Millisecond, Bounce: 0},
			}, isReduced)
			slot := ui.Box().Key(paneScopedKey(cp, "composer-model-slot:"+scope)).Style(
				s.Height(24), s.Shrink(1), s.MinWidth(0), s.Justify(s.Center), s.Align(s.Start), s.Overflow(s.Clip),
				s.Width(func() s.Length { return s.Px(animW.Get()) }),
			)
			if fadeCross {
				fadeAnim := ui.NewAnimated(float32(0.25), fadeSpec)
				fadeAnim.Animate(1, fadeSpec)
				slot.Style(ui.LiveOpacity(fadeAnim))
			}
			slot.Children(func() {
				ui.DynamicOn(modelSnapMemo.Get, func(ms triggerModelSnap) {
					row := ui.Row().Key(paneScopedKey(cp, "composer-model-"+ms.id)).Style(
						s.Width(s.Fill), s.Height(24), s.Gap(innerGap), s.Align(s.Center),
						s.Dynamic(func() s.Attr {
							if isReduced() {
								return ui.Animate(nil)
							}
							return theme.MotionAttr(roll)
						}),
					)
					row.Children(func() {
						kit.BuildModelBrandIcon(ms.brand, 14)
						ui.Text(ms.label).Style(
							s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(inkCol),
							s.Dynamic(func() s.Attr {
								movingW := !isReduced() && math.Abs(float64(animW.Get()-targetSlotWMemo.Get())) > 0.5
								if movingW {
									return s.NoWrap(true)
								}
								return s.Of(s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
							}),
						)
					})
				})
			})
		})
		kit.DropdownChevron(chevKey, openHereMemo, 12, iconMutedCol)
	})

	btn.OnClick(func() {
		if openHereMemo.Peek() {
			a.closeModelMenuFor(ps)
		} else {
			a.openModelMenuFor(cp)
		}
	})
}

type readOnlyBadgeSnap struct {
	label      string
	brand      kit.ModelBrand
	tip        string
	thinkLabel string
	disabled   bool
}

// buildReadOnlyModelBadgeFor 渲染子智能体插话输入框右下角的只读模型徽章（对齐 Electron ChildComposer ModelBadge）。
func (a *view) buildReadOnlyModelBadgeFor(cp *state.ChatPane, tip string) {
	c := ui.Current()
	pal := theme.Reader()
	readMsgs := func() locales.Messages { return locales.In(c.Locale()) }
	inkMutedCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaintCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	badgeMemo := ui.NewMemo(func() readOnlyBadgeSnap {
		_ = a.signals.Watch(kit.DomainComposer)
		_ = a.signals.Watch(kit.DomainOverlays)
		m := readMsgs()
		model, label := a.composerModelTriggerLabelFor(cp)
		if strings.TrimSpace(label) == "" {
			return readOnlyBadgeSnap{}
		}
		t := strings.TrimSpace(tip)
		if t == "" {
			t = modelTriggerTooltip(m, model)
		}
		var thinkLabel string
		if model.SupportsThinking {
			effort := a.thinkingEffortForPane(cp)
			options := kit.ThinkingOptionsForModel(model.SupportsThinking, model.ThinkingOptions)
			if idx := kit.ThinkingOptionIndex(effort, options); idx >= 0 && idx < len(options) && effort != "" && effort != "off" {
				thinkLabel = options[idx].Label(m)
			}
		}
		return readOnlyBadgeSnap{
			label:      label,
			brand:      kit.BrandOfModel(model.ModelID, model.Name),
			tip:        t,
			thinkLabel: thinkLabel,
			disabled:   cp != nil && cp.Child.ComposerDisabled,
		}
	})

	ui.DynamicOn(badgeMemo.Get, func(snap readOnlyBadgeSnap) {
		if snap.label == "" {
			return
		}
		attrs := []s.Attr{
			s.Height(28), s.Shrink(1), s.MinWidth(0), s.MaxWidth(240),
			s.Padding(0, 8), s.Gap(5), s.Align(s.Center), s.Overflow(s.Clip),
		}
		labelCol := inkMutedCol
		if snap.disabled {
			attrs = append(attrs, s.Opacity(0.65))
			labelCol = inkFaintCol
		}
		ui.Row().Key(paneScopedKey(cp, "composer-model-readonly")).Style(attrs...).Tooltip(snap.tip).Children(func() {
			if snap.disabled {
				kit.BuildModelBrandIconMuted(snap.brand, 13)
			} else {
				kit.BuildModelBrandIcon(snap.brand, 13)
			}
			ui.Text(snap.label).Style(s.FontSize(13), s.FontWeight(400), s.TextColor(labelCol), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
			if snap.thinkLabel != "" {
				ui.Text("·").Style(s.FontSize(12), s.TextColor(inkFaintCol), s.SingleLine(true), s.NoShrink(true))
				ui.Text(snap.thinkLabel).Style(s.FontSize(12), s.TextColor(inkFaintCol), s.SingleLine(true), s.NoShrink(true))
			}
		})
	})
}
