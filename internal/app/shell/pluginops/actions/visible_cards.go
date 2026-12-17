// visible_cards.go 接管各窗格对话流可见插件卡片与代码块表（零互斥锁、主线程独占），驱动离屏 WebView 回收。
package actions

import (
	"cmp"

	"plume/internal/app/shell/pluginui"
)

// RecordVisiblePluginCodeBlock 记录本帧指定窗格内已渲染的插件代码块标识，
// 供随后的 SyncVisiblePluginCards 合并消费并自动清空本帧暂存集合（须在 UI 主线程调用）。
func (h *Host) RecordVisiblePluginCodeBlock(paneID, blockID string) {
	if h == nil || h.closed.Load() || blockID == "" {
		return
	}
	paneKey := cmp.Or(paneID, "primary")
	if h.frameCodeBlocks == nil {
		h.frameCodeBlocks = map[string]map[string]struct{}{}
	}
	if h.frameCodeBlocks[paneKey] == nil {
		h.frameCodeBlocks[paneKey] = map[string]struct{}{}
	}
	h.frameCodeBlocks[paneKey][blockID] = struct{}{}
}

// SyncVisiblePluginCards 根据本帧对话流虚拟列表实际渲染的调用、投递、对话富卡与代码块集合，
// 同步 pluginui.Manager 卡片视口可见态，并在卡片离开全部窗格视口后触发离屏回收（须在 UI 主线程调用）。
func (h *Host) SyncVisiblePluginCards(paneID, sessionID string, visible VisibleCards) {
	if h == nil || h.closed.Load() {
		return
	}
	mgr := h.pluginUIMgr()
	if mgr == nil {
		return
	}
	paneKey := cmp.Or(paneID, "primary")
	var codeBlocks map[string]struct{}
	if h.frameCodeBlocks != nil {
		codeBlocks = h.frameCodeBlocks[paneKey]
		delete(h.frameCodeBlocks, paneKey)
	}
	cur := map[string]struct{}{}
	hasAny := len(visible.CallIDs) > 0 ||
		len(visible.DeliverySeqs) > 0 ||
		len(visible.ConversationCardIDs) > 0 ||
		len(codeBlocks) > 0
	if rt := h.pluginRT(); rt != nil && hasAny {
		for _, e := range rt.CatalogSnapshot() {
			if e.Status == "enabled" {
				pluginui.CollectVisibleCardSurfaceIDs(
					e.ID, e.UISlots, sessionID,
					visible.CallIDs, visible.DeliverySeqs, visible.ConversationCardIDs, codeBlocks,
					cur,
				)
			}
		}
	}
	for sid := range cur {
		mgr.MarkCardVisible(sid, true)
	}
	if h.visibleCards == nil && len(cur) == 0 {
		return
	}
	if h.visibleCards == nil {
		h.visibleCards = map[string]map[string]struct{}{}
	}
	prev := h.visibleCards[paneKey]
	if len(cur) == 0 {
		delete(h.visibleCards, paneKey)
	} else {
		h.visibleCards[paneKey] = cur
	}
	for oldID := range prev {
		if _, still := cur[oldID]; still {
			continue
		}
		if !hasVisibleCardElsewhere(h.visibleCards, paneKey, oldID) {
			mgr.MarkCardVisible(oldID, false)
		}
	}
}

func hasVisibleCardElsewhere(all map[string]map[string]struct{}, skipPane, surfaceID string) bool {
	for pane, set := range all {
		if _, ok := set[surfaceID]; pane != skipPane && ok {
			return true
		}
	}
	return false
}
