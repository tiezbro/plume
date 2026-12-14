// rpc.go 实现交互网页预览视图的 web_surface.{state,sync_mount,action} 异步 RPC 调度、
// MountSeq 代际围栏、错误回滚以及 web_surface.{updated,tweaks_updated,captured} 订阅事件处理。
package preview

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

const (
	previewPanelSlotID  = "preview-panel"
	hostActionOpenPanel = "openPanel"
)

func (sc *surfaceController) callRPC(method string, req any, onDone func(json.RawMessage, error)) {
	if sc.disposed || sc.view.Call == nil {
		return
	}
	raw, err := json.Marshal(req)
	if err != nil {
		if onDone != nil {
			onDone(nil, err)
		}
		return
	}
	seq := sc.mountSeq
	sc.view.Call(method, raw, func(res json.RawMessage, callErr error) {
		// 因为挂载切换或卸载后迟到回调必须静默丢弃，所以在此核验 disposed 与 mountSeq。
		if sc.disposed || sc.mountSeq != seq {
			return
		}
		if onDone != nil {
			onDone(res, callErr)
		}
	})
}

func (sc *surfaceController) postSyncMount(vis, foc bool) {
	req := pluginapi.WebSurfaceSyncMountRequest{
		ResourceID: sc.currentSnapID(),
		MountSeq:   sc.mountSeq,
		WindowID:   strings.TrimSpace(sc.view.WindowID),
		Popout:     sc.view.Popout,
		IsPanel:    sc.isPanel,
		Visible:    vis,
		Focused:    foc,
		Width:      max(0, int(sc.peekWidth())),
		Height:     max(0, int(sc.peekHeight())),
	}
	sc.callRPC(pluginapi.WebSurfaceRPCSyncMount, req, func(res json.RawMessage, err error) {
		if err != nil {
			return
		}
		var out pluginapi.WebSurfaceSyncMountResponse
		if json.Unmarshal(res, &out) != nil {
			return
		}
		if out.MountSeq > 0 && sc.mountSeq > 0 && out.MountSeq < sc.mountSeq {
			return
		}
		if sc.fixedSnapID == "" && strings.TrimSpace(out.ResourceID) != "" && sc.lastState.ActiveID == "" {
			sc.lastState.ActiveID = strings.TrimSpace(out.ResourceID)
		}
		if out.ReloadNeeded {
			sc.viewportGen++
			sc.loadState()
			if snapID := sc.currentSnapID(); snapID != "" && sc.isViewportActiveNow() {
				if sc.isPanel {
					sc.sendAction(actionReload, snapID, nil, false)
				} else {
					sc.sendAction(actionActivate, snapID, nil, false)
				}
			}
			sc.bump()
		}
	})
}

func (sc *surfaceController) loadState() {
	sc.stateGen++
	gen := sc.stateGen
	req := pluginapi.WebSurfaceStateRequest{
		ResourceID: sc.currentSnapID(),
		MountSeq:   sc.mountSeq,
		Limit:      pluginapi.MaxViewListLimit,
	}
	sc.callRPC(pluginapi.WebSurfaceRPCState, req, func(res json.RawMessage, err error) {
		if sc.disposed || sc.stateGen != gen {
			return
		}
		if err != nil {
			sc.setErrorMessage(err.Error())
			sc.bump()
			return
		}
		var out pluginapi.WebSurfaceStateResponse
		if decErr := json.Unmarshal(res, &out); decErr != nil {
			sc.setErrorMessage(decErr.Error())
			sc.bump()
			return
		}
		if out.MountSeq > 0 && sc.mountSeq > 0 && out.MountSeq < sc.mountSeq {
			return
		}
		sc.applyStateResponse(out)
	})
}

func (sc *surfaceController) applyStateResponse(out pluginapi.WebSurfaceStateResponse) {
	prevMoved := sc.isMovedToPanel()
	if out.Mode == "" {
		out.Mode = "preview"
	}
	// 卡片固定绑定自身快照 ID：若服务端列表未含本快照则保留既有本地快照元数据，避免标题闪烁丢失。
	if sc.fixedSnapID != "" && !slices.ContainsFunc(out.Artifacts, func(a pluginapi.PreviewArtifactView) bool {
		return a.SnapshotID == sc.fixedSnapID
	}) {
		if prev := sc.activeArtifact(); prev != nil {
			out.Artifacts = append(out.Artifacts, *prev)
		}
	}
	if sc.fixedSnapID != "" {
		out.ActiveID = sc.fixedSnapID
	}
	sc.lastState = out
	sc.clearError()
	if sc.isPanel {
		nextID := strings.TrimSpace(out.ActiveID)
		art := sc.activeArtifact()
		if nextID != "" && (nextID != sc.returnedSnapID || (art != nil && art.InPanel)) {
			sc.returnedToChat = false
			sc.returnedSnapID = ""
		}
	}
	if !sc.isPanel {
		nowMoved := sc.isMovedToPanel()
		if nowMoved {
			sc.activeInChat = false
			sc.pausedByBlur = false
			sc.commitWidthImmediate(sc.peekWidth())
		} else if prevMoved {
			// 从右侧面板切回对话流静帧态时立刻贴合当前对话列宽，避免残留防抖旧宽。
			sc.activeInChat = false
			sc.pausedByBlur = false
			sc.commitWidthImmediate(sc.peekWidth())
		}
	}
	if art := sc.activeArtifact(); art != nil && art.Tweak != nil {
		sc.captureTweakDefaults(art.SnapshotID, art.Tweak, false)
		sc.syncTweakSignals(art.SnapshotID, art.Tweak, false)
		if out.TweakDirty || art.TweakDirty {
			sc.tweakDirtySig.Set(true)
		}
	} else if out.TweakDirty {
		sc.tweakDirtySig.Set(true)
	}
	sc.bump()
	if sc.isPanel {
		sc.maybeAutoActivatePanel()
	}
}

func (sc *surfaceController) sendAction(
	actionID string,
	snapID string,
	params map[string]string,
	withGesture bool,
) {
	targetID := firstNonEmpty(snapID, sc.currentSnapID())
	if targetID == "" {
		return
	}
	if sc.busyAction == actionID && actionID != actionDeactivate {
		return
	}
	var gestureToken string
	if withGesture {
		// 需要真实手势令牌的敏感宿主动作严格 fail-closed：未注入、签发报错或空令牌均直接报错拦截，绝不发 RPC。
		if sc.view.Gesture == nil {
			sc.setErrorMessage("")
			sc.bump()
			return
		}
		gestureAction, gestureTarget := actionID, targetID
		if actionID == actionMoveToPanel {
			// move_to_panel 在后端触发 HostActionOpenPanel(preview-panel)；按分层规范不引入 pkg/uischema，直接使用契约动作名 "openPanel"。
			gestureAction, gestureTarget = hostActionOpenPanel, previewPanelSlotID
		}
		tok, err := sc.view.Gesture(gestureAction, gestureTarget)
		if err != nil {
			sc.setErrorMessage(err.Error())
			sc.bump()
			return
		}
		gestureToken = strings.TrimSpace(tok)
		if gestureToken == "" {
			sc.setErrorMessage("")
			sc.bump()
			return
		}
	}
	fromBlur := actionID == actionDeactivate && sc.blurDeactPending
	sc.busyAction = actionID
	sc.bump()

	req := pluginapi.WebSurfaceActionRequest{
		ActionID:     actionID,
		ResourceID:   targetID,
		MountSeq:     sc.mountSeq,
		GestureToken: gestureToken,
		Params:       params,
	}
	sc.callRPC(pluginapi.WebSurfaceRPCAction, req, func(res json.RawMessage, err error) {
		if sc.busyAction == actionID {
			sc.busyAction = ""
		}
		if err != nil {
			sc.revertFailedAction(actionID, fromBlur, params)
			sc.setErrorMessage(err.Error())
			sc.bump()
			return
		}
		var out pluginapi.WebSurfaceActionResponse
		if len(bytes.TrimSpace(res)) > 0 {
			if decErr := json.Unmarshal(res, &out); decErr != nil {
				sc.revertFailedAction(actionID, fromBlur, params)
				sc.setErrorMessage(decErr.Error())
				sc.bump()
				return
			}
		} else {
			out.OK = true
		}
		if !out.OK {
			sc.revertFailedAction(actionID, fromBlur, params)
			sc.setErrorMessage(out.Message)
			sc.bump()
			return
		}
		sc.clearError()
		sc.applyActionSuccess(actionID, targetID, fromBlur, out)
		sc.bump()
		if out.Refresh {
			sc.loadState()
		}
	})
}

func (sc *surfaceController) revertFailedAction(actionID string, fromBlur bool, params map[string]string) {
	if actionID == actionToggleTweaks {
		if params != nil && params["open"] == "true" {
			sc.lastState.TweakOpen = false
		} else if params != nil && params["open"] == "false" {
			sc.lastState.TweakOpen = true
		}
	}
	if actionID == actionDeactivate && fromBlur {
		sc.blurDeactPending = false
	}
}

func (sc *surfaceController) applyActionSuccess(
	actionID string,
	targetID string,
	fromBlur bool,
	out pluginapi.WebSurfaceActionResponse,
) {
	switch actionID {
	case actionActivate:
		if !sc.isPanel {
			sc.activeInChat = true
			sc.pausedByBlur = false
			sc.setArtifactInPanel(targetID, false)
		}
	case actionDeactivate:
		// 仅非失焦触发的停用才清除 activeInChat；因为广播可能先于 RPC 回包到达，所以仅在此回调中清零 blurDeactPending。
		if !sc.isPanel && !fromBlur && !sc.blurDeactPending && !sc.pausedByBlur {
			sc.activeInChat = false
		}
		if fromBlur {
			sc.blurDeactPending = false
		}
		sc.commitWidthImmediate(sc.peekWidth())
	case actionMoveToPanel:
		if !sc.isPanel {
			sc.activeInChat = false
			sc.pausedByBlur = false
			sc.setArtifactInPanel(targetID, true)
			sc.commitWidthImmediate(sc.peekWidth())
		} else {
			sc.returnedToChat = false
			sc.returnedSnapID = ""
			sc.panelAutoActSnapID = ""
			sc.viewportGen++
		}
	case actionReturnFromPanel:
		sc.setArtifactInPanel(targetID, false)
		sc.commitWidthImmediate(sc.peekWidth())
		if sc.isPanel {
			sc.returnedToChat = true
			sc.returnedSnapID = targetID
		} else {
			sc.activeInChat = false
			sc.pausedByBlur = false
		}
	case actionReload:
		sc.viewportGen++
		if sc.isPanel {
			sc.returnedToChat = false
			sc.returnedSnapID = ""
		}
	case actionClose:
		sc.activeInChat = false
		sc.commitWidthImmediate(sc.peekWidth())
		if sc.isPanel {
			sc.returnedToChat = true
			sc.returnedSnapID = targetID
		}
	}
	if sc.fixedSnapID == "" && strings.TrimSpace(out.ActiveID) != "" && actionID != actionReturnFromPanel {
		sc.lastState.ActiveID = strings.TrimSpace(out.ActiveID)
	}
}

func (sc *surfaceController) setArtifactInPanel(snapID string, inPanel bool) {
	for i := range sc.lastState.Artifacts {
		if sc.lastState.Artifacts[i].SnapshotID == snapID {
			sc.lastState.Artifacts[i].InPanel = inPanel
		}
	}
}

func (sc *surfaceController) handleEvent(topic string, payload json.RawMessage) {
	if sc.disposed {
		return
	}
	norm := strings.TrimSpace(topic)
	if norm != eventSurfaceUpdated && norm != eventSurfaceTweaks && norm != eventSurfaceCapture {
		return
	}
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return
	}
	var ev struct {
		MountSeq   uint64                         `json:"mountSeq"`
		SessionID  string                         `json:"sessionId"`
		SnapshotID string                         `json:"snapshotId"`
		Reason     string                         `json:"reason"`
		TweakOpen  *bool                          `json:"tweakOpen"`
		Reset      bool                           `json:"reset"`
		Sent       bool                           `json:"sent"`
		Refresh    bool                           `json:"refresh"`
		Error      string                         `json:"error"`
		Notice     string                         `json:"notice"`
		Blurred    *bool                          `json:"blurred"`
		Artifact   *pluginapi.PreviewArtifactView `json:"artifact"`
		Artifacts  json.RawMessage                `json:"artifacts"`
	}
	if json.Unmarshal(trimmed, &ev) != nil {
		return
	}
	// 严格丢弃旧 MountSeq 与其他会话的串台事件。
	if ev.MountSeq > 0 && sc.mountSeq > 0 && ev.MountSeq < sc.mountSeq {
		return
	}
	if evSID := strings.TrimSpace(ev.SessionID); evSID != "" {
		ownSID := firstNonEmpty(sc.view.SessionID, sc.view.OwnerSessionID)
		if ownSID != "" && evSID != ownSID {
			return
		}
	}

	if len(bytes.TrimSpace(ev.Artifacts)) > 0 && bytes.TrimSpace(ev.Artifacts)[0] == '[' {
		var full pluginapi.WebSurfaceStateResponse
		if json.Unmarshal(trimmed, &full) == nil {
			sc.applyStateResponse(full)
		}
	}

	targetSnap := strings.TrimSpace(ev.SnapshotID)
	if targetSnap == "" && ev.Artifact != nil {
		targetSnap = strings.TrimSpace(ev.Artifact.SnapshotID)
	}
	if sc.fixedSnapID != "" && targetSnap != "" && targetSnap != sc.fixedSnapID {
		return
	}

	if ev.Artifact != nil {
		sc.upsertArtifact(*ev.Artifact)
	}
	if ev.TweakOpen != nil {
		sc.lastState.TweakOpen = *ev.TweakOpen
	}
	if ev.Blurred != nil {
		sc.lastState.Blurred = *ev.Blurred
	}
	if msg := strings.TrimSpace(ev.Error); msg != "" {
		sc.setErrorMessage(msg)
	}
	if note := strings.TrimSpace(ev.Notice); note != "" {
		sc.lastState.Notice = note
	}

	switch strings.TrimSpace(ev.Reason) {
	case actionMoveToPanel:
		if !sc.isPanel {
			sc.activeInChat = false
			sc.pausedByBlur = false
			sc.setArtifactInPanel(targetSnap, true)
			sc.commitWidthImmediate(sc.peekWidth())
		} else if targetSnap != "" {
			sc.lastState.ActiveID = targetSnap
			sc.returnedToChat = false
			sc.returnedSnapID = ""
		}
	case actionReturnFromPanel:
		sc.setArtifactInPanel(targetSnap, false)
		sc.commitWidthImmediate(sc.peekWidth())
		if sc.isPanel {
			sc.returnedToChat = true
			sc.returnedSnapID = targetSnap
		} else {
			sc.activeInChat = false
			sc.pausedByBlur = false
		}
	case actionActivate:
		if !sc.isPanel {
			sc.activeInChat = true
			sc.pausedByBlur = false
			sc.setArtifactInPanel(targetSnap, false)
		}
	case actionDeactivate:
		// 不在广播事件中提前清零 blurDeactPending，避免真实后端先发事件再回 RPC 时误清 activeInChat。
		if !sc.isPanel && !sc.blurDeactPending && !sc.pausedByBlur {
			sc.activeInChat = false
		}
	case actionClose:
		sc.activeInChat = false
		if sc.isPanel {
			sc.returnedToChat = true
			sc.returnedSnapID = targetSnap
		}
	}

	if norm == eventSurfaceTweaks {
		if ev.Reset {
			sc.cancelTweakTimer()
			clear(sc.tweakPending)
			clear(sc.tweakValues)
			sc.tweakDirtySig.Set(false)
			if art := sc.activeArtifact(); art != nil && art.Tweak != nil {
				sc.captureTweakDefaults(art.SnapshotID, art.Tweak, true)
				sc.syncTweakSignals(art.SnapshotID, art.Tweak, true)
			}
		} else if ev.Sent {
			sc.tweakDirtySig.Set(false)
		}
	}

	sc.bump()
	if ev.Refresh {
		sc.loadState()
	}
}

func (sc *surfaceController) upsertArtifact(art pluginapi.PreviewArtifactView) {
	if strings.TrimSpace(art.SnapshotID) == "" {
		return
	}
	idx := slices.IndexFunc(sc.lastState.Artifacts, func(a pluginapi.PreviewArtifactView) bool {
		return a.SnapshotID == art.SnapshotID
	})
	if idx >= 0 {
		sc.lastState.Artifacts[idx] = art
	} else {
		sc.lastState.Artifacts = append(sc.lastState.Artifacts, art)
	}
	if art.Tweak != nil {
		sc.captureTweakDefaults(art.SnapshotID, art.Tweak, false)
		sc.syncTweakSignals(art.SnapshotID, art.Tweak, false)
	}
}
