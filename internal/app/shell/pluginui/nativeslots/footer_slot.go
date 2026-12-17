// footer_slot.go 实现侧栏底栏右侧插件图标渲染（零启动拉起）、120ms 悬停预热防抖、200ms 跨隙保活、冷启动直开与关闭后延迟卸载。
package nativeslots

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

// BuildFooterButtons 仅凭已启用插件清单在侧栏底栏右侧渲染最多 4 个插件图标按钮（启动期间绝不拉起任何插件进程）。
func (c *Controller) BuildFooterButtons(keyPrefix string) {
	if c == nil || c.host.FooterSlots == nil {
		return
	}
	itemsMemo := ui.NewMemoFunc(func() []FooterSlotItem {
		if c.host.CatalogVersion != nil {
			_ = c.host.CatalogVersion()
		}
		if c.host.WatchOverlayVersion != nil {
			_ = c.host.WatchOverlayVersion()
		}
		_ = c.rev.Get()
		raw := c.host.FooterSlots()
		if len(raw) > MaxFooterItems {
			raw = raw[:MaxFooterItems]
		}
		return slices.Clone(raw)
	}, slices.Equal)

	keysMemo := ui.NewMemoFunc(func() []string {
		items := itemsMemo.Get()
		if len(items) == 0 {
			return nil
		}
		out := make([]string, len(items))
		for i, it := range items {
			out[i] = it.SurfaceID()
		}
		return out
	}, slices.Equal)

	ui.Show(func() bool { return len(keysMemo.Get()) > 0 }, func() {
		ui.Row().Key(keyPrefix+"plugin-footer-slots").Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
			ui.For(keysMemo, func(k string) string { return k }, func(surfID string) {
				c.buildFooterButton(keyPrefix, surfID, itemsMemo)
			})
		})
	})
}

func (c *Controller) buildFooterButton(keyPrefix, surfID string, itemsMemo *ui.Memo[[]FooterSlotItem]) {
	r := theme.Reader()
	ctx := ui.Current()
	itemFn := func() FooterSlotItem {
		for _, it := range itemsMemo.Get() {
			if it.SurfaceID() == surfID {
				return it
			}
		}
		return FooterSlotItem{}
	}
	initItem := ui.Untrack(itemFn)
	isActive := func() bool {
		_ = c.rev.Get()
		if c.popoverOpenKey == surfID {
			return true
		}
		if m := c.activeModal; m != nil && m.PluginID == initItem.PluginID {
			return initItem.ModalSlotID == "" || m.SlotID == initItem.ModalSlotID
		}
		return false
	}
	labelFn := func() string {
		it := itemFn()
		return firstNonEmpty(it.Title, it.DisplayName, it.PluginID)
	}

	var anchor ui.Element
	btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     keyPrefix + "footer-plug-" + surfID,
		Label:   labelFn,
		Tone:    primitive.ToneGhost,
		Radius:  primitive.RadiusBtn,
		Width:   30,
		Height:  30,
		Justify: s.Center,
		Active:  isActive,
		Ref:     &anchor,
		ExtraStyle: []s.Attr{theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			fg := cur.Icon
			if isActive() {
				fg = cur.Ink
			}
			return s.Of(s.TextColor(fg), s.Hover(s.TextColor(cur.Ink)), s.Pressed(s.TextColor(cur.Ink)))
		})},
	})
	theme.ApplyPressMotion(btn)
	c.anchors[surfID] = btn
	ui.OnCleanup(func() {
		if c.anchors[surfID] == btn {
			delete(c.anchors, surfID)
		}
	})

	iconMemo := ui.NewMemo(func() string { return itemFn().Icon })
	btn.Children(func() {
		ui.DynamicOn(iconMemo.Get, func(iconName string) {
			ui.Icon(pluginsurface.ResolveSurfaceIcon(iconName)).Style(s.Width(15.5), s.Height(15.5))
		})
	})
	btn.OnHover(func(in bool) {
		c.popoverCtx = ctx
		c.onFooterButtonHover(ctx, ui.Untrack(itemFn), surfID, in)
	})
	btn.OnPress(func(down bool) {
		if down {
			c.onFooterButtonPress(surfID)
		}
	})
	btn.OnClick(func() {
		c.onFooterButtonClick(ui.Untrack(itemFn), surfID)
	})
}

// DismissPopover 立即关闭当前活跃的声明式底槽悬停浮层，并取消未触发的 120ms 悬停计时器。
func (c *Controller) DismissPopover() {
	if c == nil {
		return
	}
	if c.popoverOpenKey == "" && c.waitingDocKey == "" && c.openCancel == nil && c.closeCancel == nil {
		return
	}
	c.closePopoverNow(true)
	c.bump()
}

func (c *Controller) stopOpenTimer() {
	if c.openCancel != nil {
		c.openCancel()
		c.openCancel = nil
	}
}

func (c *Controller) stopCloseTimer() {
	if c.closeCancel != nil {
		c.closeCancel()
		c.closeCancel = nil
	}
}

func (c *Controller) ensureFooterMounted(item FooterSlotItem) {
	surfID := item.SurfaceID()
	if rec, ok := c.mountedFooters[surfID]; ok {
		if rec.unmountCnl != nil {
			rec.unmountCnl()
			rec.unmountCnl = nil
		}
		if rec.generation == item.Generation {
			return
		}
	}
	c.mountedFooters[surfID] = &footerMountRec{
		pluginID:   item.PluginID,
		generation: item.Generation,
		slotID:     item.SlotID,
		surfaceID:  surfID,
	}
	if c.host.MountSlot != nil {
		c.host.MountSlot(item.PluginID, item.Generation, item.SlotID, surfID, pluginapi.UISlotSidebarFooter)
	}
}

func (c *Controller) scheduleFooterUnmount(ctx *ui.Context, surfID, reason string) {
	rec, ok := c.mountedFooters[surfID]
	if !ok || rec == nil {
		return
	}
	if rec.unmountCnl != nil {
		rec.unmountCnl()
		rec.unmountCnl = nil
	}
	doUnmount := func() {
		cur, still := c.mountedFooters[surfID]
		if !still || cur != rec {
			return
		}
		if c.hoveredKey == surfID || c.popoverOpenKey == surfID || c.waitingDocKey == surfID {
			return
		}
		delete(c.mountedFooters, surfID)
		if c.host.UnmountSlot != nil {
			c.host.UnmountSlot(rec.pluginID, rec.surfaceID, reason)
		}
	}
	if ctx == nil {
		doUnmount()
		return
	}
	rec.unmountCnl = ctx.After(FooterUnmountGraceDelay, func() {
		rec.unmountCnl = nil
		doUnmount()
	})
}

func (c *Controller) hasValidAnchor(surfID string) bool {
	if el, ok := c.anchors[surfID]; ok && el.Valid() {
		if b := el.Bounds(); b.W > 0 && b.H > 0 {
			c.lastAnchorRect[surfID] = b
		}
		return true
	}
	if r, ok := c.lastAnchorRect[surfID]; ok && r.W > 0 && r.H > 0 {
		return c.popoverOpenKey == surfID
	}
	return false
}

func (c *Controller) onFooterButtonHover(ctx *ui.Context, item FooterSlotItem, surfID string, in bool) {
	if in {
		if c.popoverSuppressedKey != "" && c.popoverSuppressedKey != surfID {
			c.popoverSuppressedKey = ""
		}
		if c.popoverOpenKey != "" && c.popoverOpenKey != surfID {
			c.closePopoverNow(false)
		}
		c.hoveredKey = surfID
		c.hoveredItem = item
		c.stopCloseTimer()
		if c.popoverSuppressedKey == surfID || c.isPopoverBlocked() {
			return
		}
		// 悬停第 0ms 立即并行预热 onDemand 插件，让进程启动与 120ms 防抖窗口重叠。
		c.ensureFooterMounted(item)
		if c.popoverOpenKey == surfID {
			return
		}
		c.stopOpenTimer()
		if ctx == nil {
			c.tryOpenPopoverAfterDelay(item, surfID)
			return
		}
		c.openCancel = ctx.After(FooterHoverOpenDelay, func() {
			c.openCancel = nil
			c.tryOpenPopoverAfterDelay(item, surfID)
		})
		return
	}

	// 离开按钮：若尚未弹出则立即取消 120ms 计时器与等待态，确保晚到首帧绝不回弹。
	if c.popoverSuppressedKey == surfID {
		c.popoverSuppressedKey = ""
	}
	if c.hoveredKey == surfID {
		c.hoveredKey = ""
	}
	if c.waitingDocKey == surfID {
		c.waitingDocKey = ""
	}
	c.stopOpenTimer()
	if c.popoverOpenKey == surfID {
		c.schedulePopoverClose(ctx, surfID)
		return
	}
	c.scheduleFooterUnmount(ctx, surfID, "hover_cancelled")
}

func (c *Controller) onFooterButtonPress(surfID string) {
	c.stopOpenTimer()
	if c.hoveredKey == surfID {
		c.hoveredKey = ""
	}
	if c.waitingDocKey == surfID {
		c.waitingDocKey = ""
	}
}

func (c *Controller) onFooterButtonClick(item FooterSlotItem, surfID string) {
	c.stopOpenTimer()
	c.stopCloseTimer()
	c.hoveredKey = ""
	c.waitingDocKey = ""
	c.popoverSuppressedKey = surfID
	if c.popoverOpenKey != "" {
		c.closePopoverNow(false)
	}
	if item.ModalSlotID != "" {
		c.OpenModal(item.PluginID, item.ModalSlotID)
		return
	}
	if c.host.Surfaces != nil {
		if surf, ok := c.host.Surfaces.FooterSurface(item.PluginID, item.SlotID); ok &&
			surf.Document.Footer != nil && surf.Document.Footer.ClickActionID != "" {
			_ = c.host.Surfaces.SubmitActionForRevision(surf, "", surf.Document.Footer.ClickActionID)
			c.bump()
			return
		}
	}
	c.ensureFooterMounted(item)
	c.bump()
}

func (c *Controller) tryOpenPopoverAfterDelay(item FooterSlotItem, surfID string) {
	if c.hoveredKey != surfID || c.popoverSuppressedKey == surfID || c.isPopoverBlocked() || !c.hasValidAnchor(surfID) {
		return
	}
	if !c.isGenerationAlive(item.PluginID, item.Generation) {
		return
	}
	if c.host.Surfaces == nil {
		return
	}
	if _, ok := c.host.Surfaces.FooterSurface(item.PluginID, item.SlotID); ok {
		c.openPopoverImmediate(item, surfID)
		return
	}
	// 插件冷启动超过 120ms：登记等待首帧；若离开前抵达则立即弹出，若用户已离开则彻底丢弃。
	c.waitingDocKey = surfID
	c.waitingDocItem = item
}

func (c *Controller) openPopoverImmediate(item FooterSlotItem, surfID string) {
	if c.host.CloseTransientPopovers != nil {
		c.host.CloseTransientPopovers()
	}
	c.waitingDocKey = ""
	c.popoverOpenKey = surfID
	c.popoverOpenItem = item
	c.cardHovered = false
	c.stopCloseTimer()
	c.bump()
}

func (c *Controller) schedulePopoverClose(ctx *ui.Context, surfID string) {
	if c.popoverOpenKey != surfID || c.hoveredKey == surfID || c.cardHovered {
		return
	}
	if c.closeCancel != nil {
		return
	}
	if ctx == nil {
		c.closePopoverNow(false)
		c.bump()
		return
	}
	c.closeCancel = ctx.After(FooterHoverCloseDelay, func() {
		c.closeCancel = nil
		if c.popoverOpenKey != surfID || c.hoveredKey == surfID || c.cardHovered {
			return
		}
		c.closePopoverNow(false)
		c.bump()
	})
}

func (c *Controller) closePopoverNow(suppressIfHovered bool) {
	prevKey := c.popoverOpenKey
	c.stopOpenTimer()
	c.stopCloseTimer()
	c.cardHovered = false
	c.waitingDocKey = ""
	c.popoverOpenKey = ""
	if suppressIfHovered && prevKey != "" && c.hoveredKey == prevKey {
		c.popoverSuppressedKey = prevKey
	}
	if prevKey != "" {
		c.scheduleFooterUnmount(c.popoverCtx, prevKey, "popover_closed")
	}
}

// BuildFooterPopover 在顶层浮层宿主挂载侧栏底槽的 120ms 悬停快捷浮层，支持 200ms 跨隙保活与零重建皮肤切换。
func (c *Controller) BuildFooterPopover() {
	if c == nil || c.host.Surfaces == nil {
		return
	}
	ctx := ui.Current()
	c.popoverCtx = ctx
	pal := theme.Reader()
	winSize := ctx.Size()
	ui.OnCleanup(func() {
		c.stopOpenTimer()
		c.stopCloseTimer()
	})

	// 监听表面快照与遮挡状态变化：满足等待首帧条件时自动弹出，出现遮挡或失焦时立刻关闭。
	firstSurfWatch := true
	ui.Watch(func() [2]uint64 {
		ov := uint64(0)
		if c.host.WatchOverlayVersion != nil {
			ov = c.host.WatchOverlayVersion()
		}
		return [2]uint64{c.host.Surfaces.Rev(), ov}
	}, func(_, _ [2]uint64) {
		if firstSurfWatch {
			firstSurfWatch = false
			return
		}
		if c.popoverOpenKey != "" && (c.isPopoverBlocked() || !c.hasValidAnchor(c.popoverOpenKey)) {
			c.closePopoverNow(false)
			c.bump()
			return
		}
		if wk := c.waitingDocKey; wk != "" {
			if c.hoveredKey != wk || c.isPopoverBlocked() || !c.hasValidAnchor(wk) || !c.isGenerationAlive(c.waitingDocItem.PluginID, c.waitingDocItem.Generation) {
				c.waitingDocKey = ""
				return
			}
			if _, ok := c.host.Surfaces.FooterSurface(c.waitingDocItem.PluginID, c.waitingDocItem.SlotID); ok {
				c.openPopoverImmediate(c.waitingDocItem, wk)
			}
		}
	})

	openFn := func() bool {
		_ = c.rev.Get()
		_ = c.host.Surfaces.Rev()
		if c.popoverOpenKey == "" || c.isPopoverBlocked() {
			return false
		}
		_, ok := c.host.Surfaces.FooterSurface(c.popoverOpenItem.PluginID, c.popoverOpenItem.SlotID)
		return ok
	}

	readAnchorRect := func() ui.Rect {
		_ = winSize.Get()
		_ = c.rev.Get()
		_ = pal.Get()
		k := c.popoverOpenKey
		if el, ok := c.anchors[k]; ok && el.Valid() {
			if b := el.Bounds(); b.W > 0 && b.H > 0 {
				c.lastAnchorRect[k] = b
				return b
			}
		}
		return c.lastAnchorRect[k]
	}

	overlay.PopoverHost(openFn, overlay.PopoverHostOptions{}, func() {
		item := c.popoverOpenItem
		surf, ok := c.host.Surfaces.FooterSurface(item.PluginID, item.SlotID)
		if !ok {
			return
		}
		popW := float32(overlay.PopoverWidthPanel)
		popMaxH := float32(420)
		if f := surf.Document.Footer; f != nil {
			if f.PopoverWidth > 0 {
				popW = float32(f.PopoverWidth)
			}
			if f.PopoverMaxHeight > 0 {
				popMaxH = float32(f.PopoverMaxHeight)
			}
		}
		surfKey := item.SurfaceID()
		overlay.Popover(overlay.PopoverSpec{
			Key:        "plugin-footer-popover-" + surfKey,
			AnchorRect: readAnchorRect,
			Placement:  overlay.PlacementRight,
			Align:      overlay.AlignEnd,
			Width:      popW,
			MaxHeight:  popMaxH,
			Surface:    overlay.SurfacePanel,
			NoScroll:   true,
			Role:       ui.RoleDialog,
			Label:      func() string { return firstNonEmpty(item.Title, item.DisplayName, item.PluginID) },
			OnClose:    c.DismissPopover,
			OnCard: func(card ui.Element) {
				card.OnHover(func(in bool) {
					c.cardHovered = in
					if in {
						c.stopCloseTimer()
					} else if c.popoverOpenKey == surfKey {
						c.schedulePopoverClose(ctx, surfKey)
					}
				})
			},
			Body: func(_ ui.Element) {
				c.host.Surfaces.BuildFooterPopoverBody(surf, c.DismissPopover)
			},
		})
	})
}
