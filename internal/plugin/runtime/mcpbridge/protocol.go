// protocol.go 实现 Streamable HTTP MCP JSON-RPC 2.0 协议分发与 agent.ToolOutput 到 MCP 结果的转换。
package mcpbridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"plume/internal/core/agent"
	"plume/internal/core/llm"
)

const (
	jsonRPCVersion      = "2.0"
	mcpProtocol20241105 = "2024-11-05"
	mcpProtocol20250326 = "2025-03-26"
	headerMCPSessionID  = "Mcp-Session-Id"

	rpcCodeParseError     = -32700
	rpcCodeInvalidRequest = -32600
	rpcCodeMethodNotFound = -32601
	rpcCodeInvalidParams  = -32602
	rpcCodeNoActiveTurn   = -32000
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type mcpServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type mcpToolsCapability struct {
	ListChanged bool `json:"listChanged"`
}

type mcpCapabilities struct {
	Tools     mcpToolsCapability      `json:"tools"`
	Resources *mcpResourcesCapability `json:"resources,omitempty"`
}

type mcpInitializeResult struct {
	ProtocolVersion string          `json:"protocolVersion"`
	Capabilities    mcpCapabilities `json:"capabilities"`
	ServerInfo      mcpServerInfo   `json:"serverInfo"`
	Instructions    string          `json:"instructions,omitempty"`
}

type mcpToolAnnotations struct {
	ReadOnlyHint bool `json:"readOnlyHint,omitempty"`
}

type mcpTool struct {
	Name        string              `json:"name"`
	Description string              `json:"description,omitempty"`
	InputSchema map[string]any      `json:"inputSchema"`
	Annotations *mcpToolAnnotations `json:"annotations,omitempty"`
}

type mcpToolsListResult struct {
	Tools []mcpTool `json:"tools"`
}

type mcpTextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type mcpImageContent struct {
	Type     string `json:"type"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

type mcpCallToolResult struct {
	Content []any `json:"content"`
	IsError bool  `json:"isError,omitempty"`
}

func (s *Server) handleJSONRPC(w http.ResponseWriter, r *http.Request, rc requestContext, body []byte) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		writeRPCError(w, rc.routeID, nil, rpcCodeParseError, "empty JSON-RPC body")
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(trimmed, &req); err != nil {
		writeRPCError(w, rc.routeID, nil, rpcCodeParseError, "invalid JSON payload")
		return
	}
	method := strings.TrimSpace(req.Method)
	if req.JSONRPC != jsonRPCVersion || method == "" {
		writeRPCError(w, rc.routeID, req.ID, rpcCodeInvalidRequest, "invalid JSON-RPC 2.0 request")
		return
	}

	if method == "notifications/initialized" || isRPCNotification(req.ID) {
		w.Header().Set(headerMCPSessionID, rc.routeID)
		w.WriteHeader(http.StatusAccepted)
		return
	}

	switch method {
	case "initialize":
		s.handleInitialize(w, rc, req)
	case "ping":
		writeRPCResult(w, rc.routeID, req.ID, map[string]any{})
	case "tools/list":
		s.handleToolsList(w, rc, req)
	case "tools/call":
		s.handleToolsCall(w, r, rc, req)
	case "resources/list":
		s.handleResourcesList(w, r, rc, req)
	case "resources/templates/list":
		s.handleResourceTemplatesList(w, rc, req)
	case "resources/read":
		s.handleResourcesRead(w, r, rc, req)
	default:
		writeRPCError(w, rc.routeID, req.ID, rpcCodeMethodNotFound, fmt.Sprintf("method not found: %s", method))
	}
}

func (s *Server) handleInitialize(w http.ResponseWriter, rc requestContext, req rpcRequest) {
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(bytes.TrimSpace(req.Params)) > 0 {
		_ = json.Unmarshal(req.Params, &params) // 可选握手参数解析失败时回落默认协议版本
	}
	protoVersion := mcpProtocol20250326
	switch strings.TrimSpace(params.ProtocolVersion) {
	case mcpProtocol20241105, mcpProtocol20250326:
		protoVersion = strings.TrimSpace(params.ProtocolVersion)
	}
	writeRPCResult(w, rc.routeID, req.ID, mcpInitializeResult{
		ProtocolVersion: protoVersion,
		Capabilities: mcpCapabilities{
			Tools:     mcpToolsCapability{ListChanged: false},
			Resources: &mcpResourcesCapability{Subscribe: false, ListChanged: false},
		},
		ServerInfo: mcpServerInfo{
			Name:    rc.serverName,
			Version: rc.serverVersion,
		},
		Instructions: buildInitializeInstructions(rc),
	})
}

func (s *Server) handleToolsList(w http.ResponseWriter, rc requestContext, req rpcRequest) {
	if rc.active == nil || rc.reg == nil {
		writeRPCResult(w, rc.routeID, req.ID, mcpToolsListResult{Tools: []mcpTool{}})
		return
	}
	opts := rc.active.filterOptions(resolveBaseFilter(rc.filterFn), rc.active.effectiveReadOnly())
	defs := CollectAllowedToolsWithOptions(rc.reg, rc.sessionID, opts)
	codec := llm.NewToolNameCodec(defs, nil)
	tools := make([]mcpTool, 0, len(defs))
	for _, def := range defs {
		schema := def.InputSchema
		if len(schema) == 0 {
			schema = map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			}
		}
		var annotations *mcpToolAnnotations
		if isToolListReadOnlyHint(rc.reg, def.Name, rc.active) {
			annotations = &mcpToolAnnotations{ReadOnlyHint: true}
		}
		tools = append(tools, mcpTool{
			Name:        codec.Encode(def.Name),
			Description: def.Description,
			InputSchema: schema,
			Annotations: annotations,
		})
	}
	writeRPCResult(w, rc.routeID, req.ID, mcpToolsListResult{Tools: tools})
}

// isToolListReadOnlyHint 判断工具在 MCP tools/list 中是否应标注 readOnlyHint=true：
// 仅对静态只读工具或顶层 Plan 模式下明确放行的 submit_plan 返回 true，避免普通写工具被误放行。
func isToolListReadOnlyHint(reg *agent.Registry, toolName string, active *activeTurn) bool {
	if active != nil && isPlanModeSubmitAllowed(toolName, active.isTopLevel, active.planMode) {
		return true
	}
	if reg == nil {
		return false
	}
	tool, ok := reg.Lookup(toolName)
	return ok && tool != nil && tool.ReadOnly()
}

func (s *Server) handleToolsCall(w http.ResponseWriter, r *http.Request, rc requestContext, req rpcRequest) {
	if rc.active == nil {
		writeRPCError(w, rc.routeID, req.ID, rpcCodeNoActiveTurn, "no active turn for session")
		return
	}
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if len(bytes.TrimSpace(req.Params)) == 0 || json.Unmarshal(req.Params, &params) != nil {
		writeRPCError(w, rc.routeID, req.ID, rpcCodeInvalidParams, "invalid tools/call params")
		return
	}
	name := strings.TrimSpace(params.Name)
	if name == "" {
		writeRPCError(w, rc.routeID, req.ID, rpcCodeInvalidParams, "tool name is required")
		return
	}
	argsRaw, ok := normalizeToolArguments(params.Arguments)
	if !ok {
		writeRPCError(w, rc.routeID, req.ID, rpcCodeInvalidParams, "tool arguments must be a JSON object")
		return
	}
	if rc.reg == nil {
		writeRPCError(w, rc.routeID, req.ID, rpcCodeInvalidParams, fmt.Sprintf("tool not available: %s", name))
		return
	}

	effectiveReadOnly := rc.active.effectiveReadOnly()
	callOpts := rc.active.filterOptions(resolveBaseFilter(rc.filterFn), effectiveReadOnly)
	defs := CollectAllowedToolsWithOptions(rc.reg, rc.sessionID, callOpts)
	codec := llm.NewToolNameCodec(defs, nil)
	canonicalName := codec.Decode(name)

	// 编码与 tools/list 共用实际可见范围：仅在启动只读且当前仍未解锁时过滤写工具；
	// 初始可写但运行期收紧只读时保留按入参返回拒绝结果的语义，同会话 Plan 获批解锁后放行写工具。
	callOpts.ReadOnly = rc.active.readOnly && effectiveReadOnly
	tool, found := rc.reg.LookupFor(rc.sessionID, canonicalName, BuildToolFilterWithOptions(callOpts))
	if !found || tool == nil {
		writeRPCError(w, rc.routeID, req.ID, rpcCodeInvalidParams, fmt.Sprintf("tool not available: %s", canonicalName))
		return
	}
	if !rc.active.isTopLevel {
		if tl, isTL := tool.(agent.TopLevelOnlyTool); isTL && tl.TopLevelOnly() {
			writeRPCError(w, rc.routeID, req.ID, rpcCodeInvalidParams, fmt.Sprintf("tool not available in subsession: %s", canonicalName))
			return
		}
	}

	planSubmitAllowed := isPlanModeSubmitAllowed(canonicalName, rc.active.isTopLevel, rc.active.planMode)
	if effectiveReadOnly && !isToolCallReadOnlyAllowed(tool, argsRaw) && !planSubmitAllowed {
		writeRPCResult(w, rc.routeID, req.ID, mcpCallToolResult{
			Content: []any{mcpTextContent{
				Type: "text",
				Text: fmt.Sprintf("tool %q is denied in read-only mode", canonicalName),
			}},
			IsError: true,
		})
		return
	}

	// 浅拷贝活跃回合的 ToolContext，保证审批回调与人工提问通道透传且并发调用互不覆盖 CallID/入参。
	var tcCopy agent.ToolContext
	if rc.active.toolCtx != nil {
		tcCopy = *rc.active.toolCtx
	} else {
		tcCopy.IsTopLevel = rc.active.isTopLevel
	}
	if tcCopy.SessionID == "" {
		tcCopy.SessionID = rc.sessionID
	}
	if tcCopy.TurnID == "" {
		tcCopy.TurnID = rc.active.turnID
	}
	tcCopy.CallID = s.nextCallID()
	tcCopy.CurrentToolInput = argsRaw
	tcCopy.UpdatedToolInput = nil
	tcCopy.EffectiveReadOnly = effectiveReadOnly
	if rc.active.planAutoPerm.Load() && !tcCopy.PermissionTightened && !tcCopy.DisableAlwaysAllow && tcCopy.Permission == agent.PermissionAsk {
		tcCopy.Permission = agent.PermissionAuto
	}

	execCtx, execCancel := deriveTurnExecContext(r.Context(), rc.active.turnCtx)
	defer execCancel()

	if rc.onTurnActivity != nil {
		if release := rc.onTurnActivity(rc.active.pluginID, rc.active.turnID); release != nil {
			defer release()
		}
	}

	wasPlanReadOnly := planSubmitAllowed && effectiveReadOnly
	var out agent.ToolOutput
	if rc.execFn != nil {
		out = rc.execFn(execCtx, &tcCopy, canonicalName, argsRaw)
	} else {
		out = executeDirectWithHooks(execCtx, rc.reg, tool, &tcCopy, canonicalName, argsRaw, planSubmitAllowed)
	}
	if wasPlanReadOnly && !out.IsError && out.Terminate == "" && !rc.active.effectiveReadOnly() {
		out.Content = appendExternalPlanApprovedNote(out.Content)
	}
	writeRPCResult(w, rc.routeID, req.ID, toolOutputToMCPResult(out))
}

func isRPCNotification(id json.RawMessage) bool {
	trimmed := bytes.TrimSpace(id)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func idOrNull(id json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(id)
	if len(trimmed) == 0 {
		return json.RawMessage("null")
	}
	return trimmed
}

func writeRPCResult(w http.ResponseWriter, routeID string, id json.RawMessage, result any) {
	writeJSONRPC(w, routeID, rpcResponse{
		JSONRPC: jsonRPCVersion,
		ID:      idOrNull(id),
		Result:  result,
	})
}

func writeRPCError(w http.ResponseWriter, routeID string, id json.RawMessage, code int, msg string) {
	writeJSONRPC(w, routeID, rpcResponse{
		JSONRPC: jsonRPCVersion,
		ID:      idOrNull(id),
		Error: &rpcError{
			Code:    code,
			Message: msg,
		},
	})
}

func writeJSONRPC(w http.ResponseWriter, routeID string, resp rpcResponse) {
	payload, err := json.Marshal(resp)
	if err != nil {
		w.Header().Set(headerMCPSessionID, routeID)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(headerMCPSessionID, routeID)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload) // 响应写入失败表示客户端已断开连接，无需回退重试
}
