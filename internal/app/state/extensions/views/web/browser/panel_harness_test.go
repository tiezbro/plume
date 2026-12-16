// panel_harness_test.go 提供浏览器主面板 V23 无头单测共享的模拟 RPC 宿主、事件注入与可访问性断言辅助。
package browser

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
)

type panelTestRPCCall struct {
	Method string
	Args   json.RawMessage
}

type panelTestHarness struct {
	state            pluginapi.WebSurfaceStateResponse
	bookmarks        []browserBookmark
	calls            []panelTestRPCCall
	gestures         []string
	gestureErr       error
	nilGesture       bool
	reloadNeeded     bool
	focused          bool
	viewportBuilds   []string
	buildViewportNil bool
	emit             func(topic string, payload json.RawMessage)
}

func newPanelTestHarness(initState pluginapi.WebSurfaceStateResponse) *panelTestHarness {
	if initState.Mode == "" {
		initState.Mode = "browser"
	}
	return &panelTestHarness{
		state:   initState,
		focused: true,
	}
}

func (h *panelTestHarness) buildView(
	surfaceID, sessionID, windowID string,
	mountSeq uint64,
	popout bool,
	shown *ui.Signal[bool],
	initCtx json.RawMessage,
) (pluginsurface.View, Deps) {
	v := pluginsurface.View{
		PluginID:           "plume.browser",
		SlotID:             "browser-panel",
		SurfaceID:          surfaceID,
		InstanceGeneration: "gen-1",
		SessionID:          sessionID,
		OwnerSessionID:     sessionID,
		WindowID:           windowID,
		MountSeq:           mountSeq,
		TabID:              1,
		Popout:             popout,
		InitialContext:     initCtx,
		Call:               h.handleCall,
		Subscribe: func(receive func(topic string, payload json.RawMessage)) func() {
			h.emit = receive
			return func() { h.emit = nil }
		},
	}
	if shown != nil {
		v.Shown = shown
	}
	if !h.nilGesture {
		v.Gesture = func(actionID, targetID string) (string, error) {
			h.gestures = append(h.gestures, actionID+":"+targetID)
			if h.gestureErr != nil {
				return "", h.gestureErr
			}
			return fmt.Sprintf("gest-%d", len(h.gestures)), nil
		}
	}
	deps := Deps{
		Focused: func() bool { return h.focused },
	}
	if !h.buildViewportNil {
		deps.BuildViewport = func(resourceID string) {
			h.viewportBuilds = append(h.viewportBuilds, resourceID)
			ui.Box().Key("fake-viewport-"+panelSanitizeKey(resourceID)).Style(s.Grow(1), s.Width(s.Fill)).Children(func() {
				ui.Text("VIEWPORT:" + resourceID)
			})
		}
	}
	return v, deps
}

func (h *panelTestHarness) handleCall(method string, args json.RawMessage, done func(json.RawMessage, error)) {
	h.calls = append(h.calls, panelTestRPCCall{Method: method, Args: append(json.RawMessage(nil), args...)})
	switch method {
	case panelRPCState:
		if done != nil {
			done(panelMarshalJSON(h.state), nil)
		}
	case panelRPCBookmarks:
		var req struct {
			Op       string           `json:"op"`
			Bookmark *browserBookmark `json:"bookmark,omitempty"`
		}
		_ = panelDecodeJSON(args, &req)
		if req.Op == "toggle" && req.Bookmark != nil {
			u := req.Bookmark.URL
			found := -1
			for i, bm := range h.bookmarks {
				if strings.EqualFold(bm.URL, u) {
					found = i
					break
				}
			}
			if found >= 0 {
				h.bookmarks = append(h.bookmarks[:found], h.bookmarks[found+1:]...)
			} else {
				h.bookmarks = append(h.bookmarks, browserBookmark{
					ID:    fmt.Sprintf("bm-%d", len(h.bookmarks)+1),
					Title: panelFirstNonEmpty(req.Bookmark.Title, u),
					URL:   u,
				})
			}
		}
		if done != nil {
			done(panelMarshalJSON(map[string]any{"bookmarks": h.bookmarks}), nil)
		}
	case panelRPCSyncMount:
		var req pluginapi.WebSurfaceSyncMountRequest
		_ = panelDecodeJSON(args, &req)
		resp := pluginapi.WebSurfaceSyncMountResponse{
			OK:           true,
			MountSeq:     req.MountSeq,
			ResourceID:   req.ResourceID,
			ReloadNeeded: h.reloadNeeded,
		}
		h.reloadNeeded = false
		if done != nil {
			done(panelMarshalJSON(resp), nil)
		}
	case panelRPCNavigate:
		var req pluginapi.WebSurfaceNavigateRequest
		_ = panelDecodeJSON(args, &req)
		switch req.Op {
		case "switch_tab":
			h.state.ActiveID = req.ResourceID
			for i := range h.state.Tabs {
				h.state.Tabs[i].ActiveForUser = h.state.Tabs[i].ID == req.ResourceID
			}
		case "close_tab":
			kept := h.state.Tabs[:0]
			for _, tab := range h.state.Tabs {
				if tab.ID != req.ResourceID {
					kept = append(kept, tab)
				}
			}
			h.state.Tabs = kept
			if len(kept) > 0 {
				h.state.ActiveID = kept[0].ID
				h.state.Tabs[0].ActiveForUser = true
			} else {
				h.state.ActiveID = ""
			}
		}
		if done != nil {
			done(panelMarshalJSON(pluginapi.WebSurfaceActionResponse{
				OK:       true,
				Refresh:  true,
				ActiveID: h.state.ActiveID,
			}), nil)
		}
	case panelRPCAction:
		var req pluginapi.WebSurfaceActionRequest
		_ = panelDecodeJSON(args, &req)
		h.applyActionMutation(req)
		if done != nil {
			done(panelMarshalJSON(pluginapi.WebSurfaceActionResponse{
				OK:       true,
				Refresh:  true,
				ActiveID: h.state.ActiveID,
			}), nil)
		}
	default:
		if done != nil {
			done(json.RawMessage(`{"ok":true}`), nil)
		}
	}
}

func (h *panelTestHarness) applyActionMutation(req pluginapi.WebSurfaceActionRequest) {
	switch req.ActionID {
	case "set_viewport":
		targetIdx := -1
		for i, tab := range h.state.Tabs {
			if tab.ID == req.ResourceID || (req.ResourceID == "" && tab.ID == h.state.ActiveID) {
				targetIdx = i
				break
			}
		}
		if targetIdx >= 0 {
			var w, ht int
			var z float64
			_, _ = fmt.Sscanf(req.Params["width"], "%d", &w)
			_, _ = fmt.Sscanf(req.Params["height"], "%d", &ht)
			_, _ = fmt.Sscanf(req.Params["zoom"], "%f", &z)
			h.state.Tabs[targetIdx].Viewport = panelNormalizeViewport(pluginapi.BrowserViewportSpec{
				Preset: req.Params["preset"],
				Width:  w,
				Height: ht,
				Zoom:   z,
			})
		}
	case "stop_takeover":
		h.state.AgentLock = &pluginapi.BrowserAgentLockView{Locked: false}
	case "approve_origin", "deny_approval":
		kept := h.state.Approvals[:0]
		for _, item := range h.state.Approvals {
			if item.ApprovalID != req.Params["approvalId"] && item.ApprovalID != req.ResourceID {
				kept = append(kept, item)
			}
		}
		h.state.Approvals = kept
	case "toggle_inspect":
		if req.Params["active"] == "false" {
			h.state.InspectActive = false
			h.state.Inspect = nil
		} else if req.Params["active"] == "true" {
			h.state.InspectActive = true
		} else {
			h.state.InspectActive = !h.state.InspectActive
			if !h.state.InspectActive {
				h.state.Inspect = nil
			}
		}
	case "inspect_send", "inspect_dismiss":
		h.state.InspectActive = false
		h.state.Inspect = nil
	case "recover_crash":
		h.state.Notice = ""
	}
}

func (h *panelTestHarness) lastActionReq(actionID string) (pluginapi.WebSurfaceActionRequest, bool) {
	for i := len(h.calls) - 1; i >= 0; i-- {
		if h.calls[i].Method != panelRPCAction {
			continue
		}
		var req pluginapi.WebSurfaceActionRequest
		if panelDecodeJSON(h.calls[i].Args, &req) && req.ActionID == actionID {
			return req, true
		}
	}
	return pluginapi.WebSurfaceActionRequest{}, false
}

func (h *panelTestHarness) lastNavigateReq(op string) (pluginapi.WebSurfaceNavigateRequest, bool) {
	for i := len(h.calls) - 1; i >= 0; i-- {
		if h.calls[i].Method != panelRPCNavigate {
			continue
		}
		var req pluginapi.WebSurfaceNavigateRequest
		if panelDecodeJSON(h.calls[i].Args, &req) && req.Op == op {
			return req, true
		}
	}
	return pluginapi.WebSurfaceNavigateRequest{}, false
}

func panelTestAccessMatches(tt *ui.Tester, name string) []ui.AccessInfo {
	var out []ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Name == name && info.Bounds.W > 0 && info.Bounds.H > 0 {
			out = append(out, info)
		}
	}
	return out
}

func panelTestClickNth(t *testing.T, tt *ui.Tester, name string, idx int) {
	t.Helper()
	matches := panelTestAccessMatches(tt, name)
	if idx < 0 || idx >= len(matches) {
		t.Fatalf("未找到第 %d 个可点击控件 %q（匹配数=%d）", idx, name, len(matches))
	}
	b := matches[idx].Bounds
	tt.ClickAt(ui.Point{X: b.X + b.W/2, Y: b.Y + b.H/2})
}

func assertPanelCleanSignals(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在未跟踪信号读取 Untracked=%v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在静态无依赖 Effect StaticEffects=%v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("存在构建期/OwnedWrites 违规 OwnedWrites=%v", ow)
	}
}
