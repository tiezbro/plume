// state_resources.go 实现默认 capext.ResourceBridge 委托、清单 resources 自动注册/注销与双向 state.sync 状态同步通道。
package pluginruntime

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capext"
)

const stateSyncSendTimeout = 3 * time.Second

type stateSyncSender interface {
	SendStateSync(ctx context.Context, pluginID string, body pluginapi.StateSyncBody) error
}

// hostResourceBridge 是 BindExtendedCapabilities 的默认 capext.ResourceBridge 实现，
// 将只读 scheme:// 资源列举与读取透明委托至 pluginhost.Host。
type hostResourceBridge struct {
	host *pluginhost.Host
}

var _ capext.ResourceBridge = hostResourceBridge{}

func (b hostResourceBridge) ListResources(ctx context.Context, pluginID, scheme, prefix string) (json.RawMessage, error) {
	if b.host == nil {
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin host unavailable")
	}
	resp, err := b.host.ListResources(ctx, pluginID, pluginapi.ResourceListRequest{
		Scheme: strings.TrimSpace(scheme),
		Prefix: strings.TrimSpace(prefix),
	})
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "failed to encode resource list response")
	}
	return json.RawMessage(raw), nil
}

func (b hostResourceBridge) ReadResource(ctx context.Context, pluginID, uri string) (string, []byte, error) {
	if b.host == nil {
		return "", nil, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin host unavailable")
	}
	resp, err := b.host.ReadResource(ctx, pluginID, pluginapi.ResourceReadRequest{
		URI: strings.TrimSpace(uri),
	})
	if err != nil {
		return "", nil, err
	}
	content := []byte(resp.Text)
	if len(content) == 0 && strings.TrimSpace(resp.MediaURI) != "" {
		content = []byte(strings.TrimSpace(resp.MediaURI))
	}
	return strings.TrimSpace(resp.MimeType), content, nil
}

func (rt *Runtime) syncManifestResources(cat pluginhost.Catalog) []syncDeferredError {
	if rt == nil || rt.capRouter == nil {
		return nil
	}
	rt.manifestResMu.Lock()
	defer rt.manifestResMu.Unlock()

	rt.mu.Lock()
	if !rt.resourceRouterBound {
		rt.mu.Unlock()
		return nil
	}
	prev := make(map[string]map[string]string, len(rt.manifestResources))
	for pid, schemes := range rt.manifestResources {
		prev[pid] = maps.Clone(schemes)
	}
	rt.mu.Unlock()

	desired := make(map[string]map[string]string)
	for _, p := range cat.Plugins {
		if isUntrustedBuiltinNamespaceSpoof(p) || p.Status != pluginhost.StatusEnabled || p.UserDisabled || len(p.Resources) == 0 {
			continue
		}
		for _, decl := range p.Resources {
			scheme := strings.ToLower(strings.TrimSpace(decl.Scheme))
			if scheme == "" {
				continue
			}
			if desired[p.ID] == nil {
				desired[p.ID] = make(map[string]string, len(p.Resources))
			}
			desired[p.ID][scheme] = strings.TrimSpace(decl.Description)
		}
	}

	var deferredErrs []syncDeferredError
	// 先注销已停用、已移除或从清单删除的 scheme，确保接管方随后注册不会触发归属冲突。
	for _, pid := range slices.Sorted(maps.Keys(prev)) {
		for _, scheme := range slices.Sorted(maps.Keys(prev[pid])) {
			if _, stillWanted := desired[pid][scheme]; stillWanted {
				continue
			}
			err := rt.invokeResourceRegister(pid, "unregister", scheme, "")
			if err != nil {
				var perr *pluginapi.Error
				if !errors.As(err, &perr) || perr.Code != pluginapi.CodeNotFound {
					// 因为持有 manifestResMu（以及调用方可能持有 syncMu），错误推迟至锁外统一上报。
					deferredErrs = append(deferredErrs, syncDeferredError{op: "resource unregister:" + pid, err: err})
				}
			}
			delete(prev[pid], scheme)
		}
		if len(prev[pid]) == 0 {
			delete(prev, pid)
		}
	}

	for _, pid := range slices.Sorted(maps.Keys(desired)) {
		for _, scheme := range slices.Sorted(maps.Keys(desired[pid])) {
			desc := desired[pid][scheme]
			if existingDesc, exists := prev[pid][scheme]; exists && existingDesc == desc {
				continue
			}
			if err := rt.invokeResourceRegister(pid, "register", scheme, desc); err != nil {
				deferredErrs = append(deferredErrs, syncDeferredError{op: "resource register:" + pid, err: err})
				continue
			}
			if prev[pid] == nil {
				prev[pid] = make(map[string]string)
			}
			prev[pid][scheme] = desc
		}
	}

	rt.mu.Lock()
	if rt.resourceRouterBound {
		rt.manifestResources = prev
	}
	rt.mu.Unlock()
	return deferredErrs
}

func (rt *Runtime) invokeResourceRegister(pluginID, action, scheme, desc string) error {
	if rt == nil || rt.capRouter == nil {
		return nil
	}
	payload, err := json.Marshal(struct {
		Action      string `json:"action"`
		Scheme      string `json:"scheme"`
		Description string `json:"description,omitempty"`
	}{
		Action:      action,
		Scheme:      scheme,
		Description: desc,
	})
	if err != nil {
		return err
	}
	_, err = rt.capRouter.Invoke(rt.workerBaseCtx(), capgate.Request{
		Caller: capgate.CallerIdentity{
			PluginID:     pluginID,
			Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapResourcesRegister}},
		},
		Capability: pluginapi.CapResourcesRegister,
		Action:     action,
		Payload:    payload,
	})
	return err
}

func normalizeStateSyncScope(scope string) string {
	switch strings.TrimSpace(scope) {
	case "settings":
		return "settings"
	case "store":
		return "store"
	case "session_store", "sessionStore":
		return "sessionStore"
	default:
		return ""
	}
}

func (rt *Runtime) onCapStateChanged(pluginID, scope, sessionID, key string) {
	if rt == nil || rt.host == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	wireScope := normalizeStateSyncScope(scope)
	if pid == "" || wireScope == "" {
		return
	}
	parent := rt.workerBaseCtx()
	if parent.Err() != nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	k := strings.TrimSpace(key)
	rev := rt.stateSyncSeq.Add(1)

	go func() {
		if parent.Err() != nil {
			return
		}
		sctx, cancel := context.WithTimeout(parent, stateSyncSendTimeout)
		defer cancel()

		dataRaw, eventPayload := rt.buildStateChangedPayload(sctx, pid, wireScope, sid, k, rev)
		if _, running := rt.host.InstanceGen(pid); running {
			body := pluginapi.StateSyncBody{
				Scope:     wireScope,
				SessionID: sid,
				Revision:  rev,
				Data:      dataRaw,
			}
			if err := rt.sendStateSyncToPlugin(sctx, pid, body); err != nil {
				rt.reportError("state.sync:"+pid, err)
			}
		}
		rt.dispatchHTMLStateSync(pid, wireScope, eventPayload)
	}()
}

func (rt *Runtime) buildStateChangedPayload(ctx context.Context, pluginID, wireScope, sessionID, key string, rev uint64) (json.RawMessage, map[string]any) {
	payload := map[string]any{
		"scope":    wireScope,
		"revision": rev,
		"key":      key,
	}
	if sessionID != "" {
		payload["sessionId"] = sessionID
	}
	if key != "" && rt.capRouter != nil {
		if raw, err := rt.readStateSyncKey(ctx, pluginID, wireScope, sessionID, key); err == nil {
			var box struct {
				Found bool            `json:"found"`
				Value json.RawMessage `json:"value"`
			}
			if json.Unmarshal(raw, &box) == nil {
				payload["found"] = box.Found
				if box.Found && len(box.Value) > 0 {
					var val any
					if json.Unmarshal(box.Value, &val) == nil {
						payload["value"] = val
					}
				}
			}
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil || len(raw) > pluginapi.MaxPayloadBytes {
		fallback := map[string]any{"scope": wireScope, "revision": rev, "key": key, "truncated": true}
		if sessionID != "" {
			fallback["sessionId"] = sessionID
		}
		raw, _ = json.Marshal(fallback)
		return json.RawMessage(raw), fallback
	}
	return json.RawMessage(raw), payload
}

func (rt *Runtime) readStateSyncKey(ctx context.Context, pluginID, wireScope, sessionID, key string) (json.RawMessage, error) {
	var readCap pluginapi.Capability
	body := map[string]any{"key": key}
	switch wireScope {
	case "settings":
		readCap = pluginapi.CapSettingsRead
	case "store":
		readCap = pluginapi.CapStoreRead
	case "sessionStore":
		readCap = pluginapi.CapSessionStoreRead
		body["sessionId"] = sessionID
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "unsupported state sync scope")
	}
	rawReq, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return rt.capRouter.Invoke(ctx, capgate.Request{
		Caller: capgate.CallerIdentity{
			PluginID:     pluginID,
			Capabilities: []pluginapi.CapabilityGrant{{Name: readCap}},
		},
		Capability: readCap,
		Action:     "get",
		SessionID:  sessionID,
		Payload:    rawReq,
	})
}

func (rt *Runtime) sendStateSyncToPlugin(ctx context.Context, pluginID string, body pluginapi.StateSyncBody) error {
	rt.mu.RLock()
	customFn := rt.stateSyncFn
	rt.mu.RUnlock()
	if customFn != nil {
		return customFn(ctx, pluginID, body)
	}
	if sender, ok := any(rt.host).(stateSyncSender); ok && sender != nil {
		return sender.SendStateSync(ctx, pluginID, body)
	}
	return nil
}

// SetLocale 更新外部插件宿主当前解析后的界面语言，并在后台向已运行的外部插件广播语言切换通知。
func (rt *Runtime) SetLocale(locale string) {
	if rt == nil || rt.host == nil {
		return
	}
	parent := rt.workerBaseCtx()
	go func() {
		ctx, cancel := context.WithTimeout(parent, stateSyncSendTimeout)
		defer cancel()
		rt.host.SetLocale(ctx, locale)
	}()
}

// SendShortcutTriggered 在后台向指定已运行的外部插件单向投递全局快捷键触发通知（绝不阻塞主线程或热键回调）。
func (rt *Runtime) SendShortcutTriggered(pluginID string, ev pluginapi.ShortcutTriggeredEvent) {
	if rt == nil || strings.TrimSpace(pluginID) == "" || strings.TrimSpace(ev.ID) == "" {
		return
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	parent := rt.workerBaseCtx()
	pid := strings.TrimSpace(pluginID)
	body := pluginapi.StateSyncBody{
		Scope: pluginapi.StateScopeShortcut,
		Data:  raw,
	}
	go func() {
		ctx, cancel := context.WithTimeout(parent, stateSyncSendTimeout)
		defer cancel()
		if err := rt.sendStateSyncToPlugin(ctx, pid, body); err != nil {
			rt.reportError("shortcut.sync:"+pid, err)
		}
	}()
}

// handlePluginStateSync 接收插件主动推送的 state.sync 通知并单向同步至前端 HTML 视图事件回调，
// 绝不回写 capimpl 存储，从而避免触发 OnStateChanged 形成死循环回环。
func (rt *Runtime) handlePluginStateSync(pluginID string, body pluginapi.StateSyncBody) {
	if rt == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	topic := normalizeStateSyncScope(body.Scope)
	if pid == "" || topic == "" {
		return
	}
	payload := map[string]any{
		"scope":    topic,
		"revision": body.Revision,
	}
	if sid := strings.TrimSpace(body.SessionID); sid != "" {
		payload["sessionId"] = sid
	}
	if len(body.Data) > 0 {
		var data any
		if err := json.Unmarshal(body.Data, &data); err != nil {
			rt.reportError("state.sync decode", err)
			return
		}
		payload["data"] = data
	}
	rt.dispatchHTMLStateSync(pid, topic, payload)
}

func (rt *Runtime) dispatchHTMLStateSync(pluginID, topic string, payload any) {
	if rt == nil {
		return
	}
	rt.mu.RLock()
	fn := rt.htmlStateSyncCb
	rt.mu.RUnlock()
	if fn != nil {
		fn(pluginID, topic, payload)
	}
}

// ReadPluginStoreKey 从指定插件的持久 KV 存储（store.json）读取单个键值，委托给能力路由器执行路径校验与文件锁保护。
func (rt *Runtime) ReadPluginStoreKey(pluginID, key string) (json.RawMessage, bool, error) {
	if rt == nil || rt.capRouter == nil {
		return nil, false, pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	return rt.capRouter.ReadStoreKey(pluginID, key)
}

// WritePluginStoreKey 向指定插件的持久 KV 存储（store.json）原子写入单个键值，并在落盘后触发 state.sync 通知。
func (rt *Runtime) WritePluginStoreKey(pluginID, key string, value json.RawMessage) error {
	if rt == nil || rt.capRouter == nil {
		return pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	return rt.capRouter.WriteStoreKey(pluginID, key, value)
}

// ImportLegacyPluginSettings 将历史偏好中的插件配置一次性导入对应插件的 store.json（"settings" 键），
// 绝不覆盖插件 KV 中已存在的配置，返回实际导入条数。
func (rt *Runtime) ImportLegacyPluginSettings(legacy map[string]json.RawMessage) (int, error) {
	if rt == nil || rt.capRouter == nil {
		return 0, pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	return rt.capRouter.ImportLegacySettings(legacy)
}
