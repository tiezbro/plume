// Plume v2 线协议各通道载荷的严格解码与边界校验器。
package pluginapi

import (
	"encoding/json"

	"github.com/wJiaaa/plume/pkg/internal/manifestcheck"
	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

func parseWireObject(raw json.RawMessage, errCode Code, label string, req, opt []string) (*strictjson.Node, error) {
	if len(raw) == 0 || len(raw) > MaxFrameBytes {
		return nil, NewError(errCode, "invalid "+label+" payload")
	}
	root, err := strictjson.Parse(raw, MaxJSONDepth)
	if err != nil {
		return nil, NewError(errCode, label+": "+err.Error())
	}
	if err := root.CheckObjectFields(req, opt); err != nil {
		return nil, NewError(errCode, label+": "+err.Error())
	}
	return root, nil
}

// DecodeEmptyObject 确认 raw 是严格空 JSON 对象 {}。
func DecodeEmptyObject(raw json.RawMessage) error {
	_, err := parseWireObject(raw, CodeProtocolError, "empty object", nil, nil)
	return err
}

type helloCommon struct {
	pid, pver, sha, nonce string
	concurrency           int
	features              []string
}

func decodeHelloCommon(root *strictjson.Node) (helloCommon, error) {
	r := strictjson.FieldReader{Node: root}
	h := helloCommon{
		pid: r.ReqStr("pluginId"), pver: r.ReqStr("pluginVersion"),
		sha: r.ReqStr("manifestSha256"), nonce: r.ReqStr("nonce"),
		features: r.OptStrs("features"),
	}
	if r.Err != nil {
		return helloCommon{}, NewError(CodeProtocolError, "hello: "+r.Err.Error())
	}
	if !manifestcheck.IsValidPluginID(h.pid) || !manifestcheck.IsValidSemverRelease(h.pver) || !manifestcheck.IsLowerHex(h.sha, 64) || !manifestcheck.IsLowerHex(h.nonce, 32) {
		return helloCommon{}, NewError(CodeProtocolError, "invalid hello identity or nonce fields")
	}
	if v, ok, err := root.OptInt64("concurrency"); err != nil || (ok && (v < MinToolConcurrency || v > MaxToolConcurrency)) {
		return helloCommon{}, NewError(CodeProtocolError, "hello concurrency must be in 1..8")
	} else if ok {
		h.concurrency = int(v)
	}
	if len(h.features) > 32 {
		return helloCommon{}, NewError(CodeProtocolError, "hello features exceeds 32 items")
	}
	for _, f := range h.features {
		if !manifestcheck.IsValidDisplayText(f, 1, 64) {
			return helloCommon{}, NewError(CodeProtocolError, "invalid hello feature entry")
		}
	}
	return h, nil
}

// DecodeHelloRequest 严格解码并校验 v2 hello 请求载荷。
func DecodeHelloRequest(raw json.RawMessage) (HelloRequest, error) {
	req := []string{"pluginId", "pluginVersion", "manifestSha256", "api", "nonce"}
	root, err := parseWireObject(raw, CodeProtocolError, "hello request", req, []string{"concurrency", "features"})
	if err != nil {
		return HelloRequest{}, err
	}
	h, err := decodeHelloCommon(root)
	if err != nil {
		return HelloRequest{}, err
	}
	apiRange, err := decodeVersionRangeNode(root.Get("api"))
	if err != nil || apiRange.Validate() != nil {
		return HelloRequest{}, NewError(CodeIncompatible, "hello api must be valid v2 version range")
	}
	return HelloRequest{
		PluginID: h.pid, PluginVersion: h.pver, ManifestSHA256: h.sha,
		API: apiRange, Nonce: h.nonce, Concurrency: h.concurrency, Features: h.features,
	}, nil
}

// DecodeHelloResponse 严格解码并校验 v2 hello 应答载荷。
func DecodeHelloResponse(raw json.RawMessage) (HelloResponse, error) {
	req := []string{"pluginId", "pluginVersion", "manifestSha256", "selected", "nonce"}
	root, err := parseWireObject(raw, CodeProtocolError, "hello response", req, []string{"concurrency", "features"})
	if err != nil {
		return HelloResponse{}, err
	}
	h, err := decodeHelloCommon(root)
	if err != nil {
		return HelloResponse{}, err
	}
	sel, err := decodeVersionNode(root.Get("selected"))
	if err != nil || sel.Major != ProtocolVersion {
		return HelloResponse{}, NewError(CodeIncompatible, "hello response selected major must be 2")
	}
	return HelloResponse{
		PluginID: h.pid, PluginVersion: h.pver, ManifestSHA256: h.sha,
		Selected: sel, Nonce: h.nonce, Concurrency: h.concurrency, Features: h.features,
	}, nil
}

// DecodeCancelBody 严格解码 cancel 通知载荷。
func DecodeCancelBody(raw json.RawMessage) (CancelBody, error) {
	root, err := parseWireObject(raw, CodeProtocolError, "cancel", []string{"requestId"}, nil)
	if err != nil {
		return CancelBody{}, err
	}
	reqID, err := root.ReqString("requestId")
	if err != nil {
		return CancelBody{}, NewError(CodeProtocolError, "cancel requestId must be a string")
	}
	if _, _, ok := ParseRequestID(reqID); !ok {
		return CancelBody{}, NewError(CodeProtocolError, "invalid cancel requestId format")
	}
	return CancelBody{RequestID: reqID}, nil
}

// DecodeToolCall 严格解码 v2 tool.call 请求载荷。
func DecodeToolCall(raw json.RawMessage) (ToolCall, error) {
	req := []string{"callId", "tool", "input"}
	opt := []string{"sessionId", "cwd", "readOnly", "permissionMode", "shell"}
	root, err := parseWireObject(raw, CodeProtocolError, "tool.call", req, opt)
	if err != nil {
		return ToolCall{}, err
	}
	callID, err := root.ReqString("callId")
	if err != nil || !manifestcheck.IsValidOpaqueRef(callID) {
		return ToolCall{}, NewError(CodeProtocolError, "invalid tool.call callId")
	}
	r := strictjson.FieldReader{Node: root}
	tc := ToolCall{
		CallID: callID, Tool: r.ReqStr("tool"), SessionID: r.OptStr("sessionId"),
		CWD: r.OptStr("cwd"), ReadOnly: r.OptBool("readOnly"),
		PermissionMode: r.OptStr("permissionMode"), Shell: r.OptStr("shell"),
		Input: r.RawMax("input", true, true, MaxPayloadBytes),
	}
	if r.Err != nil {
		return ToolCall{}, NewError(CodeInvalidArgument, "tool.call: "+r.Err.Error())
	}
	if !IsValidLocalName(tc.Tool) {
		return ToolCall{}, NewError(CodeInvalidArgument, "invalid tool local name")
	}
	return tc, nil
}

// DecodeToolProgress 严格解码 tool.progress 通知载荷。
func DecodeToolProgress(raw json.RawMessage) (ToolProgress, error) {
	opt := []string{"message", "stage", "percent", "stream", "chunk"}
	root, err := parseWireObject(raw, CodeInvalidArgument, "tool.progress", []string{"callId"}, opt)
	if err != nil {
		return ToolProgress{}, err
	}
	r := strictjson.FieldReader{Node: root}
	tp := ToolProgress{
		CallID: r.ReqStr("callId"), Message: r.OptStr("message"), Stage: r.OptStr("stage"),
		Stream: r.OptStr("stream"), Chunk: r.OptStr("chunk"),
	}
	if r.Err != nil {
		return ToolProgress{}, NewError(CodeInvalidArgument, "tool.progress: "+r.Err.Error())
	}
	if !manifestcheck.IsValidOpaqueRef(tp.CallID) || (tp.Stream != "" && tp.Stream != "stdout" && tp.Stream != "stderr") || len(tp.Chunk) > MaxPayloadBytes {
		return ToolProgress{}, NewError(CodeInvalidArgument, "invalid tool.progress callId, stream, or chunk")
	}
	if pn := root.Get("percent"); pn != nil {
		pct, err := pn.AsFloat64()
		if err != nil || pct < 0 || pct > 100 {
			return ToolProgress{}, NewError(CodeInvalidArgument, "tool.progress percent must be in 0..100")
		}
		tp.Percent = pct
	}
	return tp, nil
}

// DecodeToolsSync 严格解码 tools.sync 动态工具列表通知载荷。
func DecodeToolsSync(raw json.RawMessage) (ToolsSyncBody, error) {
	root, err := parseWireObject(raw, CodeInvalidArgument, "tools.sync", []string{"tools"}, nil)
	if err != nil {
		return ToolsSyncBody{}, err
	}
	tools, err := strictjson.DecodeArrayField(root, "tools", decodeToolDefNode)
	if err != nil {
		return ToolsSyncBody{}, NewError(CodeInvalidArgument, err.Error())
	}
	if err := validateManifestTools(tools); err != nil {
		return ToolsSyncBody{}, NewError(CodeInvalidArgument, err.Error())
	}
	return ToolsSyncBody{Tools: tools}, nil
}

// DecodeToolResult 严格解码 v2 富工具结果 ToolResult。
func DecodeToolResult(raw json.RawMessage) (ToolResult, error) {
	opt := []string{"content", "output", "images", "shownImages", "summary", "details", "terminate", "uneventful", "instructions", "isError"}
	root, err := parseWireObject(raw, CodeInvalidResult, "tool result", nil, opt)
	if err != nil {
		return ToolResult{}, err
	}
	r := strictjson.FieldReader{Node: root}
	tr := ToolResult{
		Content: r.OptStr("content"), Output: r.RawMax("output", false, false, MaxPayloadBytes),
		Summary: r.OptStr("summary"), Details: r.RawMax("details", false, true, MaxPayloadBytes),
		Terminate: r.OptStr("terminate"), Uneventful: r.OptBool("uneventful"),
		Instructions: r.OptStr("instructions"), IsError: r.OptBool("isError"),
	}
	if r.Err != nil {
		return ToolResult{}, NewError(CodeInvalidResult, "tool result: "+r.Err.Error())
	}
	if len(tr.Content) > MaxPayloadBytes || (tr.Terminate != "" && tr.Terminate != "done" && tr.Terminate != "stop") {
		return ToolResult{}, NewError(CodeInvalidResult, "invalid tool result content or terminate value")
	}
	if tr.Images, err = strictjson.DecodeArrayField(root, "images", decodeMediaRefNode); err != nil || len(tr.Images) > 16 {
		return ToolResult{}, NewError(CodeInvalidResult, "invalid tool result images")
	}
	if tr.ShownImages, err = strictjson.DecodeArrayField(root, "shownImages", decodeMediaRefNode); err != nil || len(tr.ShownImages) > 16 {
		return ToolResult{}, NewError(CodeInvalidResult, "invalid tool result shownImages")
	}
	return tr, nil
}

// DecodeHookEvent 严格解码并校验 v2 hook.event 通知载荷。
func DecodeHookEvent(raw json.RawMessage) (HookEvent, error) {
	root, err := parseWireObject(raw, CodeInvalidArgument, "hook.event", []string{"name", "eventId", "sessionId"}, []string{"turnId", "outcome", "payload"})
	if err != nil {
		return HookEvent{}, err
	}
	r := strictjson.FieldReader{Node: root}
	ev := HookEvent{
		Name: EventHook(r.ReqStr("name")), EventID: r.ReqStr("eventId"), SessionID: r.ReqStr("sessionId"),
		TurnID: r.OptStr("turnId"), Outcome: HookOutcome(r.OptStr("outcome")),
		Payload: r.RawMax("payload", false, false, MaxPayloadBytes),
	}
	if r.Err != nil {
		return HookEvent{}, NewError(CodeInvalidArgument, "hook.event: "+r.Err.Error())
	}
	if err := ev.Validate(); err != nil {
		return HookEvent{}, err
	}
	return ev, nil
}

// DecodeHookInterceptRequest 严格解码 hook.intercept 请求载荷。
func DecodeHookInterceptRequest(raw json.RawMessage) (HookInterceptRequest, error) {
	root, err := parseWireObject(raw, CodeInvalidArgument, "hook.intercept", []string{"hook", "phase", "payload"}, []string{"sessionId"})
	if err != nil {
		return HookInterceptRequest{}, err
	}
	r := strictjson.FieldReader{Node: root}
	out := HookInterceptRequest{
		Hook: InterceptorHook(r.ReqStr("hook")), Phase: InterceptorPhase(r.ReqStr("phase")),
		SessionID: r.OptStr("sessionId"), Payload: r.RawMax("payload", true, true, MaxPayloadBytes),
	}
	if r.Err != nil {
		return HookInterceptRequest{}, NewError(CodeInvalidArgument, "hook.intercept: "+r.Err.Error())
	}
	if !ValidInterceptorHook(out.Hook) || (out.Phase != PhaseBefore && out.Phase != PhaseAfter) {
		return HookInterceptRequest{}, NewError(CodeInvalidArgument, "invalid hook.intercept hook or phase")
	}
	return out, nil
}

// DecodeHookInterceptResponse 严格解码 hook.intercept 响应载荷。
func DecodeHookInterceptResponse(raw json.RawMessage) (HookInterceptResponse, error) {
	root, err := parseWireObject(raw, CodeInvalidResult, "hook.intercept response", nil, []string{"action", "patch", "block", "reason", "shortCircuit"})
	if err != nil {
		return HookInterceptResponse{}, err
	}
	r := strictjson.FieldReader{Node: root}
	res := HookInterceptResponse{
		Action: r.OptStr("action"), Patch: r.RawMax("patch", false, false, MaxPayloadBytes),
		Block: r.OptBool("block"), Reason: r.OptStr("reason"),
		ShortCircuit: r.RawMax("shortCircuit", false, false, MaxPayloadBytes),
	}
	if r.Err != nil {
		return HookInterceptResponse{}, NewError(CodeInvalidResult, "hook.intercept response: "+r.Err.Error())
	}
	return res, nil
}

// DecodeCapabilityRequest 严格解码 v2 capability.request 载荷。
func DecodeCapabilityRequest(raw json.RawMessage) (CapabilityRequest, error) {
	root, err := parseWireObject(raw, CodeProtocolError, "capability.request", []string{"capability", "payload"}, []string{"action", "callId", "sessionId"})
	if err != nil {
		return CapabilityRequest{}, err
	}
	r := strictjson.FieldReader{Node: root}
	out := CapabilityRequest{
		Capability: Capability(r.ReqStr("capability")), Action: r.OptStr("action"),
		CallID: r.OptStr("callId"), SessionID: r.OptStr("sessionId"),
		Payload: r.RawMax("payload", true, true, MaxPayloadBytes),
	}
	if r.Err != nil {
		return CapabilityRequest{}, NewError(CodeInvalidArgument, "capability.request: "+r.Err.Error())
	}
	if out.Capability == "" || (out.CallID != "" && !manifestcheck.IsValidOpaqueRef(out.CallID)) || (out.SessionID != "" && !manifestcheck.IsValidOpaqueRef(out.SessionID)) {
		return CapabilityRequest{}, NewError(CodeInvalidArgument, "invalid capability.request identity fields")
	}
	return out, nil
}

// DecodeCapabilityResult 严格解码 capability.request 响应载荷。
func DecodeCapabilityResult(raw json.RawMessage) (CapabilityResult, error) {
	root, err := parseWireObject(raw, CodeProtocolError, "capability result", []string{"data"}, nil)
	if err != nil {
		return CapabilityResult{}, err
	}
	r := strictjson.FieldReader{Node: root}
	data := r.RawMax("data", true, false, MaxPayloadBytes)
	if r.Err != nil {
		return CapabilityResult{}, NewError(CodeProtocolError, "capability result: "+r.Err.Error())
	}
	return CapabilityResult{Data: data}, nil
}

// DecodeUIPublishBody 严格解码 v2 ui.publish 通知载荷，校验字段白名单、可选 mountSeq（1..2^53-1）与 revision。
func DecodeUIPublishBody(raw json.RawMessage) (UIPublishBody, error) {
	root, err := parseWireObject(raw, CodeProtocolError, "ui.publish", []string{"surfaceId"}, []string{"slotId", "mountSeq", "revision", "document", "event", "payload"})
	if err != nil {
		return UIPublishBody{}, err
	}
	r := strictjson.FieldReader{Node: root}
	out := UIPublishBody{
		SurfaceID: r.ReqStr("surfaceId"), SlotID: r.OptStr("slotId"),
		Document: r.RawMax("document", false, true, MaxPayloadBytes),
		Event:    r.OptStr("event"), Payload: r.RawMax("payload", false, false, MaxPayloadBytes),
	}
	if r.Err != nil {
		return UIPublishBody{}, NewError(CodeInvalidArgument, "ui.publish: "+r.Err.Error())
	}
	if !manifestcheck.IsValidOpaqueRef(out.SurfaceID) || (len(out.Document) == 0 && out.Event == "") {
		return UIPublishBody{}, NewError(CodeInvalidArgument, "ui.publish requires valid surfaceId and document or event")
	}
	if mn := root.Get("mountSeq"); mn != nil {
		seq, err := mn.AsUint64()
		if err != nil || seq < 1 || seq > uint64(MaxSafeInt) {
			return UIPublishBody{}, NewError(CodeInvalidArgument, "ui.publish mountSeq must be in 1..2^53-1")
		}
		out.MountSeq = seq
	}
	if rn := root.Get("revision"); rn != nil {
		rev, err := rn.AsUint64()
		if err != nil || rev < 1 || rev > uint64(MaxSafeInt) {
			return UIPublishBody{}, NewError(CodeInvalidArgument, "ui.publish revision must be in 1..2^53-1")
		}
		out.Revision = rev
	}
	if len(out.Document) > 0 && out.Revision == 0 {
		return UIPublishBody{}, NewError(CodeInvalidArgument, "ui.publish document requires revision >= 1")
	}
	return out, nil
}

// DecodeUIMountRequest 严格解码并校验 v2 ui.mount 载荷，校验字段白名单、槽位类型与可选 mountSeq（1..2^53-1）。
func DecodeUIMountRequest(raw json.RawMessage) (UIMountRequest, error) {
	req := []string{"surfaceId", "slotId", "kind"}
	opt := []string{"sessionId", "context", "mountSeq"}
	root, err := parseWireObject(raw, CodeInvalidArgument, "ui.mount", req, opt)
	if err != nil {
		return UIMountRequest{}, err
	}
	r := strictjson.FieldReader{Node: root}
	out := UIMountRequest{
		SurfaceID: r.ReqStr("surfaceId"),
		SlotID:    r.ReqStr("slotId"),
		Kind:      UISlotKind(r.ReqStr("kind")),
		SessionID: r.OptStr("sessionId"),
		Context:   r.RawMax("context", false, false, MaxPayloadBytes),
	}
	if r.Err != nil {
		return UIMountRequest{}, NewError(CodeInvalidArgument, "ui.mount: "+r.Err.Error())
	}
	if !manifestcheck.IsValidDisplayText(out.SurfaceID, 1, 256) || !manifestcheck.IsValidDisplayText(out.SlotID, 1, 128) {
		return UIMountRequest{}, NewError(CodeInvalidArgument, "invalid ui.mount surfaceId or slotId")
	}
	if !ValidUISlotKind(out.Kind) {
		return UIMountRequest{}, NewError(CodeInvalidArgument, "invalid ui.mount kind")
	}
	if out.SessionID != "" && !manifestcheck.IsValidOpaqueRef(out.SessionID) {
		return UIMountRequest{}, NewError(CodeInvalidArgument, "invalid ui.mount sessionId")
	}
	if mn := root.Get("mountSeq"); mn != nil {
		seq, err := mn.AsUint64()
		if err != nil || seq < 1 || seq > uint64(MaxSafeInt) {
			return UIMountRequest{}, NewError(CodeInvalidArgument, "ui.mount mountSeq must be in 1..2^53-1")
		}
		out.MountSeq = seq
	}
	return out, nil
}

// DecodeUIUnmountBody 严格解码并校验 v2 ui.unmount 载荷，校验字段白名单与可选 mountSeq（1..2^53-1）。
func DecodeUIUnmountBody(raw json.RawMessage) (UIUnmountBody, error) {
	root, err := parseWireObject(raw, CodeInvalidArgument, "ui.unmount", []string{"surfaceId"}, []string{"reason", "mountSeq"})
	if err != nil {
		return UIUnmountBody{}, err
	}
	r := strictjson.FieldReader{Node: root}
	out := UIUnmountBody{
		SurfaceID: r.ReqStr("surfaceId"),
		Reason:    r.OptStr("reason"),
	}
	if r.Err != nil {
		return UIUnmountBody{}, NewError(CodeInvalidArgument, "ui.unmount: "+r.Err.Error())
	}
	if !manifestcheck.IsValidDisplayText(out.SurfaceID, 1, 256) {
		return UIUnmountBody{}, NewError(CodeInvalidArgument, "invalid ui.unmount surfaceId")
	}
	if out.Reason != "" && !manifestcheck.IsValidDisplayText(out.Reason, 1, 256) {
		return UIUnmountBody{}, NewError(CodeInvalidArgument, "invalid ui.unmount reason")
	}
	if mn := root.Get("mountSeq"); mn != nil {
		seq, err := mn.AsUint64()
		if err != nil || seq < 1 || seq > uint64(MaxSafeInt) {
			return UIUnmountBody{}, NewError(CodeInvalidArgument, "ui.unmount mountSeq must be in 1..2^53-1")
		}
		out.MountSeq = seq
	}
	return out, nil
}
