// bridge.go 嵌入隔离插件 HTML 运行时垫片 bridge.js，提供脚本字面量防逃逸转义、
// 首次 HTML 的主题变量与 Bridge 头部安全注入、运行期主题/事件派发脚本构造、
// 路径与标识安全校验，以及 POST /__plume_bridge 与 POST /__plume_gesture 限体解码与错误映射。
package pluginui

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state/kit"
)

//go:embed bridge.js
var pluginBridgeJS string

//go:embed primitives.css
var pluginUIPrimitivesCSS string

// scriptLiteralReplacer 将内联脚本中的危险闭合/注释与 JS 行终止符转为在 JS 与 JSON 中均等价的 Unicode 转义。
var scriptLiteralReplacer = strings.NewReplacer(
	"<!--", `\u003c!\u002d\u002d`,
	"-->", `--\u003e`,
	"</", `\u003c/`,
	"\u2028", `\u2028`,
	"\u2029", `\u2029`,
)

// styleContentReplacer 防止外部 CSS 内容提前闭合 <style> 标签或触发 HTML 注释状态逃逸。
var styleContentReplacer = strings.NewReplacer(
	"</", `\3c /`,
	"<!--", `\3c !--`,
)

// EscapeScriptLiteral 对准备嵌入 <script> 或 Eval 的字面量做完整逃逸转义，
// 阻断 </script>、<!--、--> 闭合注入与 U+2028/U+2029 行分隔符截断，且保持 JSON/JS 语义无损。
func EscapeScriptLiteral(s string) string {
	return scriptLiteralReplacer.Replace(s)
}

// InjectBridgeAndThemeHTML 将实时 :root 主题样式块与 window.plume 沙箱垫片注入 HTML 文档头部。
// 扫描标签采用纯 ASCII 大小写无关匹配，避免 Unicode 变长折叠（如 'İ'）引起字节切片漂移。
func InjectBridgeAndThemeHTML(rawHTML, pluginID, surfaceID, themeCSS string) string {
	bootRaw, err := json.Marshal(struct {
		PluginID  string `json:"pluginId"`
		SurfaceID string `json:"surfaceId"`
	}{PluginID: pluginID, SurfaceID: surfaceID})
	if err != nil {
		bootRaw = []byte(`{"pluginId":"","surfaceId":""}`)
	}
	styleTag := `<style id="plume-theme-vars">` + styleContentReplacer.Replace(themeCSS) + `</style>` +
		`<style id="plume-ui-primitives">` + styleContentReplacer.Replace(pluginUIPrimitivesCSS) + `</style>`
	scriptTag := `<script>window.__PLUME_PLUGIN_BOOT__=` + EscapeScriptLiteral(string(bootRaw)) + ";\n" + pluginBridgeJS + "\n</script>"
	inject := styleTag + scriptTag
	if pos, ok := kit.FindTagEndFoldASCII(rawHTML, "<head"); ok {
		return rawHTML[:pos] + inject + rawHTML[pos:]
	}
	if pos, ok := kit.FindTagEndFoldASCII(rawHTML, "<html"); ok {
		return rawHTML[:pos] + "<head>" + inject + "</head>" + rawHTML[pos:]
	}
	return "<!doctype html><html><head>" + inject + "</head><body>" + rawHTML + "</body></html>"
}

// BuildThemeUpdateJS 生成供宿主经 WebView.Eval 实时刷新 :root 主题 CSS 变量的脚本。
func BuildThemeUpdateJS(themeCSS string) string {
	encoded, err := json.Marshal(themeCSS)
	if err != nil {
		encoded = []byte(`""`)
	}
	literal := EscapeScriptLiteral(string(encoded))
	return `(function(c){` +
		`if(typeof window.__plumeDispatch==="function"){window.__plumeDispatch({topic:"theme",payload:{css:c}});return;}` +
		`var s=document.getElementById("plume-theme-vars");` +
		`if(!s){s=document.createElement("style");s.id="plume-theme-vars";(document.head||document.documentElement).appendChild(s);}` +
		`s.textContent=c;` +
		`})(` + literal + `);`
}

// BuildEventDispatchJS 生成供宿主经 WebView.Eval 向隔离页面推送订阅事件（settings/store/session 等）的脚本。
func BuildEventDispatchJS(topic string, payload any) (string, error) {
	trimmed := strings.TrimSpace(topic)
	if trimmed == "" {
		return "", fmt.Errorf("event topic must not be empty")
	}
	encoded, err := json.Marshal(struct {
		Topic   string `json:"topic"`
		Payload any    `json:"payload,omitempty"`
	}{Topic: trimmed, Payload: payload})
	if err != nil {
		return "", fmt.Errorf("marshal dispatch event %q: %w", trimmed, err)
	}
	return `(function(e){if(typeof window.__plumeDispatch==="function"){window.__plumeDispatch(e);}})(` + EscapeScriptLiteral(string(encoded)) + `);`, nil
}

func serveGestureIssue(w http.ResponseWriter, r *http.Request, recv BridgeReceiver, pluginID, surfaceID string, caller *mygo.Page) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.Body == nil {
		writeBridgeError(w, http.StatusBadRequest, pluginapi.NewError(pluginapi.CodeInvalidArgument, "missing gesture request body"))
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, MaxGestureRequestBytes+1))
	if err != nil {
		writeBridgeError(w, http.StatusBadRequest, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to read gesture request body"))
		return
	}
	if len(raw) > MaxGestureRequestBytes {
		writeBridgeError(w, http.StatusRequestEntityTooLarge, pluginapi.NewError(pluginapi.CodeInvalidArgument, "gesture request exceeds 4 KiB limit"))
		return
	}
	var req struct {
		EventType string `json:"eventType"`
		Trusted   bool   `json:"trusted"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var trailing any
	if err := dec.Decode(&req); err != nil || dec.Decode(&trailing) != io.EOF {
		writeBridgeError(w, http.StatusBadRequest, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid gesture request payload"))
		return
	}
	if !req.Trusted {
		writeBridgeError(w, http.StatusForbidden, pluginapi.NewError(pluginapi.CodePermissionDenied, "untrusted gesture event rejected"))
		return
	}
	token, err := recv.IssueGestureToken(pluginID, surfaceID, caller, req.EventType)
	if err != nil {
		status, apiErr := mapBridgeError(err)
		writeBridgeError(w, status, apiErr)
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"data": map[string]any{"gestureToken": token, "expiresInMs": int64(gestureTokenTTL / time.Millisecond)},
	})
}

func serveBridgeCall(w http.ResponseWriter, r *http.Request, recv BridgeReceiver, pluginID, surfaceID string, caller *mygo.Page) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.Body == nil {
		writeBridgeError(w, http.StatusBadRequest, pluginapi.NewError(pluginapi.CodeInvalidArgument, "missing bridge request body"))
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, MaxBridgeRequestBytes+1))
	if err != nil {
		writeBridgeError(w, http.StatusBadRequest, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to read bridge request body"))
		return
	}
	if len(raw) > MaxBridgeRequestBytes {
		writeBridgeError(w, http.StatusRequestEntityTooLarge, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bridge request exceeds 256 KiB limit"))
		return
	}
	req, ok := decodeStrictBridgeRequest(raw)
	if !ok {
		writeBridgeError(w, http.StatusBadRequest, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid bridge request payload"))
		return
	}
	data, err := recv.HandleBridgeCall(r.Context(), pluginID, surfaceID, caller, req)
	if err != nil {
		status, apiErr := mapBridgeError(err)
		writeBridgeError(w, status, apiErr)
		return
	}
	payload := bytes.TrimSpace(data)
	if len(payload) == 0 || !json.Valid(payload) {
		payload = []byte("null")
	}
	writeBridgeJSON(w, http.StatusOK, struct {
		OK   bool            `json:"ok"`
		Data json.RawMessage `json:"data"`
	}{OK: true, Data: json.RawMessage(payload)})
}

func decodeStrictBridgeRequest(raw []byte) (BridgeRequest, bool) {
	var req BridgeRequest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return BridgeRequest{}, false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF || strings.TrimSpace(req.Kind) == "" {
		return BridgeRequest{}, false
	}
	return req, true
}

func writeBridgeError(w http.ResponseWriter, status int, apiErr *pluginapi.Error) {
	if apiErr == nil {
		apiErr = pluginapi.NewError(pluginapi.CodeHandlerError, http.StatusText(status))
	}
	writeBridgeJSON(w, status, struct {
		OK    bool             `json:"ok"`
		Error *pluginapi.Error `json:"error"`
	}{OK: false, Error: apiErr})
}

func writeBridgeJSON(w http.ResponseWriter, status int, body any) {
	raw, err := json.Marshal(body)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func mapBridgeError(err error) (int, *pluginapi.Error) {
	var apiErr *pluginapi.Error
	if errors.As(err, &apiErr) && apiErr != nil {
		switch apiErr.Code {
		case pluginapi.CodePermissionDenied, pluginapi.CodeUntrusted:
			return http.StatusForbidden, apiErr
		case pluginapi.CodeNotFound:
			return http.StatusNotFound, apiErr
		case pluginapi.CodeInvalidArgument, pluginapi.CodeInvalidManifest, pluginapi.CodeProtocolError:
			return http.StatusBadRequest, apiErr
		case pluginapi.CodeUnsupported:
			return http.StatusNotImplemented, apiErr
		case pluginapi.CodeQuotaExceeded:
			return http.StatusTooManyRequests, apiErr
		case pluginapi.CodeDeadlineExceeded:
			return http.StatusGatewayTimeout, apiErr
		case pluginapi.CodeCancelled:
			return http.StatusRequestTimeout, apiErr
		case pluginapi.CodeBusy, pluginapi.CodeCircuitOpen, pluginapi.CodeDependencyMissing,
			pluginapi.CodeIsolationUnavailable, pluginapi.CodeProcessExited:
			return http.StatusServiceUnavailable, apiErr
		default:
			return http.StatusInternalServerError, apiErr
		}
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "bridge call timed out")
	case errors.Is(err, context.Canceled):
		return http.StatusRequestTimeout, pluginapi.NewError(pluginapi.CodeCancelled, "bridge call cancelled")
	case errors.Is(err, os.ErrPermission):
		return http.StatusForbidden, pluginapi.NewError(pluginapi.CodePermissionDenied, err.Error())
	case errors.Is(err, os.ErrNotExist):
		return http.StatusNotFound, pluginapi.NewError(pluginapi.CodeNotFound, err.Error())
	default:
		return http.StatusInternalServerError, pluginapi.NewError(pluginapi.CodeHandlerError, err.Error())
	}
}

func isValidPluginID(s string) bool {
	return (pluginapi.Identity{ID: s, Version: "1.0.0", API: pluginapi.V2_0Range}).Validate() == nil
}

func isValidSurfaceID(s string) bool {
	if len(s) == 0 || len(s) > 128 || s == "." || s == ".." || strings.Contains(s, "..") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == ':' || c == '-') {
			return false
		}
	}
	return true
}

func isCleanAbsolutePath(p string) bool {
	return p != "" && utf8.ValidString(p) && !hasControlChar(p) && filepath.IsAbs(p)
}

func hasUnsafeRawPath(rawPath string) bool {
	if rawPath == "" {
		return false
	}
	if hasControlOrBackslash(rawPath) {
		return true
	}
	lower := strings.ToLower(rawPath)
	return strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") || strings.Contains(lower, "%00")
}

func hasControlOrBackslash(s string) bool {
	return !utf8.ValidString(s) || strings.ContainsRune(s, '\\') || hasControlChar(s)
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

const lruFlushHandshakeTimeout = 120 * time.Millisecond

func (m *Manager) handleSurfaceLifecycleSignal(kind, surfaceID, target string) (json.RawMessage, error) {
	if strings.TrimSpace(kind) == "surface.flush_ack" {
		m.ackSurfaceFlush(target)
	} else {
		m.MarkSurfaceReady(surfaceID)
	}
	return marshalRaw(map[string]any{"ok": true})
}

func (m *Manager) ackSurfaceFlush(token string) {
	tok := strings.TrimSpace(token)
	if m == nil || m.st == nil || tok == "" {
		return
	}
	m.mu.Lock()
	ch := m.st.flushWaiters[tok]
	delete(m.st.flushWaiters, tok)
	m.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

// evictAfterFlushAsync 在受控后台协程中等待已就绪的被驱逐页面完成 beforeUnmount 落盘握手后再回收，
// 避免阻塞 UI 主线程渲染帧与 WebView RunLoop；仅回收仍留在 flushingPages 中的原实例，防止与 Close 或重挂载冲突。
func (m *Manager) evictAfterFlushAsync(list []*surfaceInstance) {
	if m == nil || len(list) == 0 {
		return
	}
	go func() {
		m.flushBeforeEvict(list)
		if m.st == nil {
			return
		}
		var evicted []*surfaceInstance
		m.mu.Lock()
		if !m.st.closed {
			for _, inst := range list {
				if inst == nil || inst.page == nil {
					continue
				}
				if m.st.flushingPages[inst.page] == inst {
					delete(m.st.flushingPages, inst.page)
					delete(m.st.boundPages, inst.page)
					evicted = append(evicted, inst)
				}
			}
		}
		m.mu.Unlock()
		m.teardownAll(evicted, "lru_evicted")
	}()
}

func (m *Manager) flushBeforeEvict(list []*surfaceInstance) {
	var lifeDone <-chan struct{}
	if m.lifeCtx != nil {
		lifeDone = m.lifeCtx.Done()
	}
	for _, inst := range list {
		if m.lifeCtx != nil && m.lifeCtx.Err() != nil {
			return
		}
		if inst == nil || inst.handle == nil || inst.handle.IsDestroyed() {
			continue
		}
		tok, err := generateHostGestureToken()
		if err != nil {
			continue
		}
		js, err := BuildEventDispatchJS("beforeUnmount", map[string]any{
			"surfaceId": inst.desc.SurfaceID, "reason": "lru_evicted", "token": tok,
		})
		if err != nil {
			continue
		}
		ch := make(chan struct{})
		m.mu.Lock()
		if m.st == nil || m.st.closed {
			m.mu.Unlock()
			return
		}
		if m.st.flushWaiters == nil {
			m.st.flushWaiters = make(map[string]chan struct{})
		}
		m.st.flushWaiters[tok] = ch
		m.mu.Unlock()
		if inst.handle.Eval(js) != nil {
			m.ackSurfaceFlush(tok)
			continue
		}
		timer := time.NewTimer(lruFlushHandshakeTimeout)
		select {
		case <-ch:
		case <-lifeDone:
			m.mu.Lock()
			if m.st != nil {
				delete(m.st.flushWaiters, tok)
			}
			m.mu.Unlock()
			timer.Stop()
			return
		case <-timer.C:
			m.mu.Lock()
			if m.st != nil {
				delete(m.st.flushWaiters, tok)
			}
			m.mu.Unlock()
		}
		timer.Stop()
	}
}
