// panel_sync.go 承载浏览器主面板与宿主间的 web_surface.sync_mount/state RPC 同步、状态快照应用与休眠标签唤醒。
package browser

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func (st *browserPanelState) postUI(fn func()) {
	if st.disposed || fn == nil {
		return
	}
	if st.ctx != nil {
		st.ctx.Post(func() {
			if !st.disposed {
				fn()
			}
		})
		return
	}
	fn()
}

func (st *browserPanelState) callRPC(method string, payload any, done func(json.RawMessage, error)) {
	if st.disposed || st.view.Call == nil {
		return
	}
	reqSeq := st.mountSeq
	st.view.Call(method, panelMarshalJSON(payload), func(raw json.RawMessage, err error) {
		if st.disposed || reqSeq != st.mountSeq {
			return
		}
		if done != nil {
			done(raw, err)
		}
	})
}

func (st *browserPanelState) syncMount(visible, focused bool) {
	if st.disposed || st.view.Call == nil {
		return
	}
	req := pluginapi.WebSurfaceSyncMountRequest{
		ResourceID: st.activeResourceID(),
		MountSeq:   st.mountSeq,
		WindowID:   strings.TrimSpace(st.view.WindowID),
		Popout:     st.view.Popout,
		IsPanel:    true,
		Visible:    visible,
		Focused:    focused,
		Width:      panelPeekFloat(st.view.Width),
		Height:     panelPeekFloat(st.view.Height),
	}
	st.callRPC(panelRPCSyncMount, req, func(raw json.RawMessage, err error) {
		if err != nil {
			return
		}
		var resp pluginapi.WebSurfaceSyncMountResponse
		if !panelDecodeJSON(raw, &resp) {
			return
		}
		if resp.MountSeq > 0 && resp.MountSeq != st.mountSeq {
			return
		}
		if resp.ResourceID != "" && st.surfaceState.ActiveID == "" {
			st.surfaceState.ActiveID = resp.ResourceID
			st.bumpPanel()
		}
		if resp.ReloadNeeded {
			st.loadState()
		}
	})
}

func (st *browserPanelState) loadState() {
	if st.disposed || st.view.Call == nil {
		return
	}
	st.stateGen++
	gen := st.stateGen
	req := pluginapi.WebSurfaceStateRequest{
		ResourceID: st.activeResourceID(),
		MountSeq:   st.mountSeq,
		Limit:      pluginapi.MaxViewListLimit,
	}
	st.callRPC(panelRPCState, req, func(raw json.RawMessage, err error) {
		if gen != st.stateGen {
			return
		}
		if err != nil {
			st.lastErr = err.Error()
			st.bumpPanel()
			return
		}
		var next pluginapi.WebSurfaceStateResponse
		if !panelDecodeJSON(raw, &next) {
			return
		}
		if next.MountSeq > 0 && next.MountSeq != st.mountSeq {
			return
		}
		st.applyStateSnapshot(next)
	})
}

func (st *browserPanelState) applyStateSnapshot(next pluginapi.WebSurfaceStateResponse) {
	prevSettings := st.surfaceState.Settings
	prevInspectActive := st.surfaceState.InspectActive
	prevInspect := st.surfaceState.Inspect
	prevLocked := st.isLocked()

	if next.Mode == "" {
		next.Mode = "browser"
	}
	if next.Settings == nil && prevSettings != nil {
		next.Settings = prevSettings
	}
	st.lastErr = ""
	st.surfaceState = next
	active := st.resolveActiveTab()
	st.crashed = isCrashNotice(next.Notice) || (active != nil && active.IsCrashed)

	for _, tab := range next.Tabs {
		if tab.Loaded {
			delete(st.reloadingTabs, tab.ID)
		}
		st.recordHistory(tab.Title, tab.URL)
	}

	curLocked := st.isLocked()
	// 刚进入 Agent 锁定时强制把地址栏对齐为当前页，收起冲突的视口/更多浮层并退出元素检视模式。
	if !prevLocked && curLocked {
		st.syncAddrFromState(true)
		if st.viewportMenuOpen || st.moreMenuOpen {
			st.viewportMenuOpen = false
			st.moreMenuOpen = false
			st.bumpOverlay()
		}
		if st.surfaceState.InspectActive || st.surfaceState.Inspect != nil {
			st.surfaceState.InspectActive = false
			st.surfaceState.Inspect = nil
			st.bumpInspect()
			st.sendAction("toggle_inspect", "", "", map[string]string{"active": "false"}, false, nil)
		}
	} else {
		st.syncAddrFromState(false)
	}
	if active == nil && (st.viewportMenuOpen || st.moreMenuOpen) {
		st.viewportMenuOpen = false
		st.moreMenuOpen = false
		st.bumpOverlay()
	}

	if !panelSettingsBookmarksEqual(prevSettings, next.Settings) {
		st.bumpBookmark()
	}
	if prevInspectActive != next.InspectActive || !panelInspectEqual(prevInspect, next.Inspect) {
		st.bumpInspect()
	}
	st.bumpPanel()
	st.ensureDormantActiveTabWakeup()
}

// ensureDormantActiveTabWakeup 对 LRU 淘汰休眠的当前可见标签去重派发异步重载，主线程零阻塞。
func (st *browserPanelState) ensureDormantActiveTabWakeup() {
	if st.disposed || st.view.Call == nil || !panelPeekShown(st.view) || st.crashed {
		return
	}
	if st.deps.WebViewAvailable != nil && !st.deps.WebViewAvailable() {
		return
	}
	active := st.resolveActiveTab()
	if active == nil || active.Loaded || active.Loading || active.Creating {
		return
	}
	if st.reloadingTabs[active.ID] {
		return
	}
	tabID := active.ID
	st.reloadingTabs[tabID] = true
	req := pluginapi.WebSurfaceNavigateRequest{
		ResourceID: tabID,
		MountSeq:   st.mountSeq,
		Op:         "reload",
	}
	st.callRPC(panelRPCNavigate, req, func(raw json.RawMessage, err error) {
		delete(st.reloadingTabs, tabID)
		if err != nil {
			st.lastErr = err.Error()
			st.bumpPanel()
			return
		}
		var resp pluginapi.WebSurfaceActionResponse
		if panelDecodeJSON(raw, &resp) && resp.Refresh {
			st.loadState()
		}
	})
}

func panelSettingsBookmarksEqual(a, b *pluginapi.BrowserSettingsView) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return slices.Equal(a.Bookmarks, b.Bookmarks)
}

func panelInspectEqual(a, b *pluginapi.BrowserInspectCaptureView) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.TabID == b.TabID &&
		a.URL == b.URL &&
		a.Selector == b.Selector &&
		a.Tag == b.Tag &&
		a.MediaRef == b.MediaRef &&
		panelFormatInspectDimensions(a.Styles) == panelFormatInspectDimensions(b.Styles)
}
