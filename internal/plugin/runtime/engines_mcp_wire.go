// engines_mcp_wire.go 将按会话隔离的本地回环 HTTP MCP 工具桥（mcpbridge.Server）接入插件运行时，
// 在外部引擎回合期间按需绑定/解绑活跃工具上下文，并在会话删除或应用退出时同步回收路由与端口。
package pluginruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/mcp/oauth"
	"plume/internal/core/agent/runtime/mcp/store"
	"plume/internal/core/agent/runtime/mcp/transport"
	"plume/internal/infra/netguard"
	"plume/internal/plugin/host/capgate"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/plugin/runtime/mcpbridge"
)

func (rt *Runtime) initMCPBridge() {
	if rt == nil {
		return
	}
	rt.mcpBridge = mcpbridge.NewServer(mcpbridge.ServerConfig{
		OnTurnActivity: func(pluginID, turnID string) func() {
			if rt == nil || rt.host == nil {
				return nil
			}
			return rt.host.HoldEngineTurnActivity(pluginID, turnID)
		},
	})
}

func (rt *Runtime) closeMCPBridge() {
	if rt == nil || rt.mcpBridge == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := rt.mcpBridge.Close(ctx); err != nil {
		rt.reportError("mcpbridge:close", err)
	}
}

// BindMCPBridgeAgent 将主 Agent 的注册表、会话级工具过滤器与单工具执行管线绑定到本地 HTTP MCP 工具桥，
// 供所有外部执行引擎复用 Plume 协作、记忆、文档、插件及已鉴权 MCP 工具。
func (rt *Runtime) BindMCPBridgeAgent(ag *agent.Kernel) {
	if rt == nil || rt.mcpBridge == nil || ag == nil {
		return
	}
	rt.mcpBridge.SetAgent(ag.Registry(), ag.SessionToolFilter)
	rt.mcpBridge.SetExecutor(ag.ExecuteExternalTool)
}

// BindTurnMCPBridge 为外部引擎活跃回合分配或复用按会话与插件代际鉴权的回环 HTTP MCP 端点。
// 若调用方未传入 instanceGen（0）且宿主已挂载，自动查询 rt.host.InstanceGen(pluginID) 兜底；
// 若经 8 组 NativeTools 差集、会话过滤器与只读/计划门控裁剪后既无可用工具也无可读资源，返回 ok=false 且不启动监听。
func (rt *Runtime) BindTurnMCPBridge(
	sessionID, turnID, pluginID string,
	instanceGen uint64,
	isTopLevel, readOnly, planMode bool,
	nativeTools []string,
	tc *agent.ToolContext,
) (pluginapi.EngineMCPServer, bool, error) {
	if rt == nil || rt.mcpBridge == nil {
		return pluginapi.EngineMCPServer{}, false, nil
	}
	pid := strings.TrimSpace(pluginID)
	if instanceGen == 0 && pid != "" && rt.host != nil {
		if gen, ok := rt.host.InstanceGen(pid); ok {
			instanceGen = gen
		}
	}
	if pid != "" && instanceGen > 0 {
		// 先校验并绑定运行实例租约再触碰 mcpBridge，避免已撤销旧代际抢先轮换新代际会话令牌或踢掉活跃回合。
		if !rt.registerLeaseCleanupUnique(pid, instanceGen, "mcpbridge", func() {
			if rt.mcpBridge != nil {
				rt.mcpBridge.CloseInstance(pid, instanceGen)
			}
		}) {
			return pluginapi.EngineMCPServer{}, false, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance already stopped")
		}
	}
	ep, ok, err := rt.mcpBridge.BindTurn(mcpbridge.TurnBinding{
		SessionID:   sessionID,
		TurnID:      turnID,
		PluginID:    pid,
		InstanceGen: instanceGen,
		NativeTools: nativeTools,
		IsTopLevel:  isTopLevel,
		ReadOnly:    readOnly,
		PlanMode:    planMode,
		ToolCtx:     tc,
	})
	if err != nil || !ok {
		return pluginapi.EngineMCPServer{}, false, err
	}
	if pid != "" && instanceGen > 0 && rt.isLeaseRevoked(pid, instanceGen) {
		// 若目标代际恰好在 BindTurn 窗口内停止撤销，仅按精确 (pid, instanceGen) 回收本代残留路由，绝不误伤更新代际。
		rt.mcpBridge.CloseInstance(pid, instanceGen)
		return pluginapi.EngineMCPServer{}, false, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance already stopped")
	}
	return pluginapi.EngineMCPServer{
		Name:    ep.Name,
		URL:     ep.URL,
		Headers: ep.Headers,
	}, true, nil
}

// UnbindTurnMCPBridge 在外部引擎回合结束后立即清空该会话的活跃回合槽，空闲期所有工具调用一律 fail-closed。
func (rt *Runtime) UnbindTurnMCPBridge(sessionID, turnID string) {
	if rt == nil || rt.mcpBridge == nil {
		return
	}
	rt.mcpBridge.UnbindTurn(sessionID, turnID)
}

// DeleteSessionMCPBridge 在 Plume 会话删除时立即移除该会话路由并使旧 Bearer 令牌失效。
func (rt *Runtime) DeleteSessionMCPBridge(sessionID string) {
	if rt == nil || rt.mcpBridge == nil {
		return
	}
	rt.mcpBridge.DeleteSession(sessionID)
}

// PluginMCPTransport 为插件声明或动态登记的连接器复用受控进程通道与域名/SSRF 网络护栏。
func (rt *Runtime) PluginMCPTransport(server store.ServerConfig, _ []string, _ []string, _ func(string), auth *oauth.Authorizer) (transport.Transport, error) {
	var caller capgate.CallerIdentity
	found := false
	for _, entry := range rt.host.List().Plugins {
		if entry.ID == server.Plugin && !entry.UserDisabled && string(entry.Status) == "enabled" {
			caller = capgate.CallerIdentity{PluginID: entry.ID, Capabilities: entry.Capabilities}
			found = true
			break
		}
	}
	if !found && pluginapi.IsBuiltinNamespace(server.Plugin) {
		rt.mu.RLock()
		enabled := rt.hostServices.BuiltinEnabled
		var original store.ServerConfig
		for _, entry := range rt.dynamicMCP[server.Plugin] {
			if entry.config.ID == server.ID {
				original = entry.config
				break
			}
		}
		rt.mu.RUnlock()
		if original.ID != "" && enabled != nil && enabled(server.Plugin) {
			caller = capgate.CallerIdentity{PluginID: server.Plugin, Capabilities: []pluginapi.CapabilityGrant{builtinConnectorGrant(original)}}
			found = true
		}
	}
	if !found {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "connector owner is disabled or unavailable")
	}
	if server.Transport == mcp.TransportStdio {
		body, _ := json.Marshal(map[string]string{"binary": filepath.Base(server.Command)})
		if err := capgate.CheckAccess(caller, pluginapi.CapProcessStdio, "spawn", body); err != nil {
			return nil, err
		}
		return mcpbridge.NewManagedTransport(rt.procMgr, caller.PluginID, server), nil
	}
	body, _ := json.Marshal(map[string]string{"url": server.URL})
	if err := capgate.CheckAccess(caller, pluginapi.CapNetFetch, "fetch", body); err != nil {
		return nil, err
	}
	client := netguard.NewClient(netguard.Options{AllowHTTP: true, HostValidator: func(host string) error {
		for _, grant := range caller.Capabilities {
			if grant.Name == pluginapi.CapNetFetch && capgate.MatchDomain(host, grant.Domains) {
				return nil
			}
		}
		return fmt.Errorf("connector domain is not granted")
	}})
	if auth != nil {
		guarded := client
		client = auth.HTTPClientWithTransport(guarded.Transport)
		client.CheckRedirect = guarded.CheckRedirect
	}
	if server.Transport == mcp.TransportSSE {
		return transport.NewSSETransport(transport.SSEOptions{URL: server.URL, Headers: server.Headers, HTTPClient: client}), nil
	}
	return transport.NewStreamableHTTPTransport(transport.StreamableHTTPOptions{URL: server.URL, Headers: server.Headers, HTTPClient: client}), nil
}
