// surface_events.go 负责 web_surface.* 事件发布校验与分发、宿主原生事件定向投递、
// 异步挂载等待 RPC 派发、RPC 响应宿主副作用回流、挂起浏览器审批联动与负载解析辅助。
package web

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	"plume/internal/plugin/runtime/capext"
)

// WebPayloadMap 解析 web_surface 负载 JSON 对象，空串或非法 JSON 返回 nil。
func WebPayloadMap(raw json.RawMessage) map[string]any {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var out map[string]any
	// 协议扩展负载允许非对象或缺失字段，解析失败按空映射安全回退。
	_ = json.Unmarshal(raw, &out)
	return out
}

// WebPayloadStr 读取负载字典中的字符串字段并去除首尾空白。
func WebPayloadStr(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}

// WebPayloadBool 读取负载字典中的布尔字段。
func WebPayloadBool(m map[string]any, key string) bool {
	b, _ := m[key].(bool)
	return b
}

// DispatchWebHostNativeEvent 将桌面 Web 宿主刷新信号定向投递到匹配插件、槽位与会话的已挂载表面（未挂载不缓存）。
func (h *Host) DispatchWebHostNativeEvent(pluginID, sessionID, slotID, event string, payload map[string]any) {
	uiMgr := h.pluginUIMgrRef()
	if h == nil || uiMgr == nil {
		return
	}
	surfs := uiMgr.ActiveNativeSurfaces(pluginID)
	if len(surfs) == 0 {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	wantSID := strings.TrimSpace(sessionID)
	wantSlot := strings.TrimSpace(slotID)
	var expectedGen string
	if rt := h.pluginRT(); rt != nil {
		if gen := rt.InstanceGen(pluginID); gen > 0 {
			expectedGen = fmt.Sprintf("inst:%s:%d", strings.TrimSpace(pluginID), gen)
		}
	}
	for _, surf := range surfs {
		if wantSlot != "" && surf.SlotID != wantSlot {
			continue
		}
		if expectedGen != "" && surf.MountCommitted &&
			strings.HasPrefix(surf.InstanceGeneration, "inst:") &&
			surf.InstanceGeneration != expectedGen {
			continue
		}
		if wantSID != "" {
			surfSID := cmp.Or(strings.TrimSpace(surf.SessionID), strings.TrimSpace(surf.OwnerSessionID))
			if surfSID != "" && surfSID != wantSID {
				continue
			}
		}
		uiMgr.DispatchHostNativeViewEvent(surf.SurfaceID, surf.SlotID, event, raw)
	}
}

// HandlePublishedBrowserSurface 在外层完成实例代际核验与通用视图分发后，校验浏览器能力与未挂载放行集合并处理 web_surface.* 事件。
func (h *Host) HandlePublishedBrowserSurface(
	pluginID string,
	instanceGen uint64,
	body pluginapi.UIPublishBody,
	nativeMatched bool,
) {
	if h == nil {
		return
	}
	trimmedTopic := strings.TrimSpace(body.Event)
	if !strings.HasPrefix(trimmedTopic, "web_surface.") || !h.hasEnabledPluginCapability(pluginID, pluginapi.CapBrowser) {
		return
	}
	if !nativeMatched && !h.allowUnmountedBrowserControlEvent(pluginID, trimmedTopic, body) {
		return
	}
	h.HandleBrowserSurfacePublishEvent(pluginID, instanceGen, body.SurfaceID, body.MountSeq, trimmedTopic, body.Payload)
}

func (h *Host) hasMountedPluginSurface(pluginID, surfaceID, slotID string) bool {
	uiMgr := h.pluginUIMgrRef()
	if h == nil || uiMgr == nil {
		return false
	}
	wantSurf := strings.TrimSpace(surfaceID)
	wantSlot := strings.TrimSpace(slotID)
	for _, surf := range uiMgr.ActiveNativeSurfaces(pluginID) {
		if (wantSurf != "" && surf.SurfaceID == wantSurf) || (wantSlot != "" && surf.SlotID == wantSlot) {
			return true
		}
	}
	return false
}

// allowUnmountedBrowserControlEvent 仅在面板尚未挂载且无过期 MountSeq 时放行会话级控制事件，
// 仍严拦旧代际与错 MountSeq 的已挂载事件。
func (h *Host) allowUnmountedBrowserControlEvent(pluginID, topic string, body pluginapi.UIPublishBody) bool {
	if body.MountSeq > 0 || h.hasMountedPluginSurface(pluginID, body.SurfaceID, body.SlotID) {
		return false
	}
	switch topic {
	case "web_surface.turn_finished", "web_surface.open_settings", "web_surface.open_devtools":
		return true
	case "web_surface.updated":
		m := WebPayloadMap(body.Payload)
		return WebPayloadBool(m, "revealPanel") || WebPayloadBool(m, "startNewBlankTab")
	default:
		return false
	}
}

// HandleBrowserSurfacePublishEvent 执行受控浏览器的审批联动、接管停止、开发者工具、检视轮询启停与面板展开动作。
func (h *Host) HandleBrowserSurfacePublishEvent(
	pluginID string,
	instanceGen uint64,
	surfaceID string,
	mountSeq uint64,
	topic string,
	payload json.RawMessage,
) {
	svc := h.Service()
	if svc == nil {
		return
	}
	m := WebPayloadMap(payload)
	sid := WebPayloadStr(m, "sessionId")
	if sid == "" && h.deps.RT != nil {
		sid = strings.TrimSpace(h.deps.RT.CurrentSessionID())
	}
	tabID := WebPayloadStr(m, "tabId")
	mgr := svc.BrowserManager()

	switch topic {
	case "web_surface.approval_resolved":
		approved := WebPayloadBool(m, "approved")
		if approved {
			mgr.ApproveByKind(sid, WebPayloadStr(m, "origin"), WebPayloadStr(m, "kind"), deskweb.PolicyOptions{
				CWD:     h.ResolveSessionCWD(sid),
				DataDir: h.dataDir(),
			})
		}
		if !WebPayloadBool(m, "fromTool") {
			h.ResolveBrowserPendingApproval(
				pluginID,
				sid,
				WebPayloadStr(m, "subject"),
				WebPayloadStr(m, "title"),
				approved,
				WebPayloadBool(m, "always"),
			)
		}
	case "web_surface.stop_takeover":
		agents := mgr.ActiveAgentSessions(sid)
		mgr.ReleaseAgentLock(sid, cmp.Or(WebPayloadStr(m, "reason"), "user_stop"))
		if h.deps.StopSession != nil {
			h.callWebUISync(func() {
				stopped := map[string]struct{}{}
				if sid != "" {
					h.deps.StopSession(sid)
					stopped[sid] = struct{}{}
				}
				for _, ag := range agents {
					if ag.AgentID != "" {
						if _, ok := stopped[ag.AgentID]; !ok {
							h.deps.StopSession(ag.AgentID)
							stopped[ag.AgentID] = struct{}{}
						}
					}
				}
			})
		}
	case "web_surface.turn_finished":
		mgr.OnTurnFinished(sid)
	case "web_surface.open_devtools":
		if ctrlHandle, _ := mgr.ResolveControlHandle(sid, tabID); ctrlHandle != nil {
			if dt, ok := ctrlHandle.(interface{ ToggleDevTools() }); ok && dt != nil {
				h.runWebControlUI(dt.ToggleDevTools)
			}
		}
	case "web_surface.open_settings":
		if h.deps.OpenSettings != nil {
			h.runWebControlUI(func() { h.deps.OpenSettings(state.SecBrowser) })
		}
	case "web_surface.stop_loading":
		if ctrlHandle, _ := mgr.ResolveControlHandle(sid, tabID); ctrlHandle != nil {
			if sl, ok := ctrlHandle.(interface{ StopLoading() }); ok && sl != nil {
				h.runWebControlUI(sl.StopLoading)
			}
		}
	case "web_surface.inspect_changed":
		active := WebPayloadBool(m, "inspectActive")
		if ctrlHandle, _ := mgr.ResolveControlHandle(sid, tabID); ctrlHandle != nil {
			if im, ok := ctrlHandle.(interface{ SetInspectMode(bool) }); ok && im != nil {
				h.runWebControlUI(func() { im.SetInspectMode(active) })
			}
		}
		if active {
			h.StartInspectPoller(pluginID, instanceGen, surfaceID, mountSeq, sid, tabID)
		} else {
			h.CancelInspectPollerIfMatching(sid, pluginID, instanceGen, mountSeq)
		}
	case "web_surface.updated":
		if WebPayloadBool(m, "revealPanel") && h.deps.RT != nil {
			startBlank := WebPayloadBool(m, "startNewBlankTab")
			h.deps.RT.Dispatch(func() { h.OpenBrowserPanel(sid) })
			if startBlank && !h.hasMountedPluginSurface(pluginID, surfaceID, webbrowser.PanelSlotID) {
				h.DispatchWebSurfaceActionAsync(
					pluginID,
					h.PanelSurfaceID(pluginID, webbrowser.PanelSlotID),
					sid,
					pluginapi.WebSurfaceActionRequest{ActionID: "new_blank_tab"},
				)
			}
		}
	}
}

// ResolveBrowserPendingApproval 在主线程查找匹配的挂起浏览器审批并通过注入的 ResolveApproval 回调提交裁决。
func (h *Host) ResolveBrowserPendingApproval(pluginID, sid, subject, title string, approved, always bool) {
	if h == nil || sid == "" || h.deps.App == nil || h.deps.ResolveApproval == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	subj := strings.TrimSpace(subject)
	ttl := strings.TrimSpace(title)
	h.callWebUISync(func() {
		var target *state.PendingApproval
		for _, pa := range h.deps.App.AgentRuntime.Approvals {
			if pa == nil || pa.Req.SessionID != sid || (pid != "" && pa.Req.Plugin != pid) {
				continue
			}
			if subj != "" && strings.TrimSpace(pa.Req.Subject) == subj {
				target = pa
				break
			}
			if ttl != "" && strings.TrimSpace(pa.Req.Title) == ttl {
				target = pa
			}
		}
		if target == nil {
			return
		}
		allowAlways := approved && always && target.Req.AllowAlways
		h.deps.ResolveApproval(target.Req.ID, approved, allowAlways)
	})
}

// ApplyWebSurfaceActionEffects 在 UI 主线程回流预览/浏览器 RPC 响应的草稿、受权媒体附加、受控外链与 Toast 副作用。
func (h *Host) ApplyWebSurfaceActionEffects(
	sessionID, mode, actionID string,
	out pluginapi.WebSurfaceActionResponse,
) {
	if h == nil {
		return
	}
	targetSID := cmp.Or(strings.TrimSpace(sessionID), h.uiActiveSessionID())
	draft := strings.TrimSpace(out.DraftText)
	refs := make([]string, 0, len(out.AttachMediaRefs))
	for _, ref := range out.AttachMediaRefs {
		if t := strings.TrimSpace(ref); t != "" {
			refs = append(refs, t)
		}
	}
	if (draft != "" || len(refs) > 0) && h.deps.ApplyComposerDraft != nil {
		store := sessionops.PluginMediaStore{DataDir: h.dataDir()}
		attachPaths := capext.ResolveAuthorizedAttachMediaPaths(targetSID, refs, store.ResolveMediaFile)
		h.deps.ApplyComposerDraft(targetSID, draft, out.AppendDraft, attachPaths)
	}
	if u := strings.TrimSpace(out.OpenURL); u != "" && h.deps.OpenURL != nil {
		// 外链打开失败由 OpenURL 内部自行回报或拦截提示，此处不中断后续 Toast 反馈。
		_ = h.deps.OpenURL(u, targetSID, true)
	}
	if openSID := strings.TrimSpace(out.OpenSessionID); openSID != "" && h.deps.OpenSession != nil {
		h.deps.OpenSession(openSID)
	}
	if actionID == "open_settings" && out.OK && h.deps.OpenSettings != nil {
		sec := state.SecPlugins
		if strings.EqualFold(strings.TrimSpace(mode), "browser") {
			sec = state.SecBrowser
		}
		h.deps.OpenSettings(sec)
	}
	if msg := strings.TrimSpace(out.Message); msg != "" {
		toastType := "info"
		if !out.OK {
			toastType = "error"
		}
		h.pushToast(ui.Toast{Title: msg, Type: toastType})
	}
}

// DispatchWebSurfaceActionAsync 在受生命周期约束的后台协程等待面板挂载提交后发起 web_surface.action RPC，
// 绑定真实 (instanceGeneration, mountSeq)，严禁早于挂载提交发 RPC 或在 UI 线程阻塞。
func (h *Host) DispatchWebSurfaceActionAsync(
	pluginID, surfaceID, sessionID string,
	req pluginapi.WebSurfaceActionRequest,
) {
	uiMgr := h.pluginUIMgrRef()
	if h == nil || h.deps.RT == nil || uiMgr == nil {
		return
	}
	rt := h.deps.RT
	app := h.deps.App
	rt.Spawn(func() {
		ctx, cancel := context.WithTimeout(cmp.Or(rt.LifeCtx, context.Background()), WebPanelRPCTimeout)
		defer cancel()
		instGen, mountSeq, err := uiMgr.WaitSurfaceMounted(ctx, pluginID, surfaceID)
		if err != nil {
			return
		}
		req.MountSeq = mountSeq
		args, err := json.Marshal(req)
		if err != nil {
			return
		}
		rpcResp, rpcErr := uiMgr.InvokeUIRPCSync(ctx, pluginID, instGen, mountSeq, pluginapi.UIRPCRequest{
			SurfaceID: surfaceID,
			Method:    pluginapi.WebSurfaceRPCAction,
			SessionID: sessionID,
			Args:      args,
		})
		var toastMsg string
		if rpcErr != nil {
			toastMsg = rpcErr.Error()
		} else {
			var res pluginapi.WebSurfaceActionResponse
			if json.Unmarshal(rpcResp.Result, &res) == nil && !res.OK && strings.TrimSpace(res.Message) != "" {
				toastMsg = strings.TrimSpace(res.Message)
			}
		}
		if toastMsg != "" && app != nil {
			rt.Dispatch(func() { app.PushToast(ui.Toast{Title: toastMsg, Type: "error"}) })
		}
	})
}
