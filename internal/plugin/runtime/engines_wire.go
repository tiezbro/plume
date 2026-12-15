// engines_wire.go 负责将 procstdio.Manager 代际路由、实例停止子进程精确回收与一等公民 AgentRegistry
// 总装进 Runtime，并直接基于 pkg/pluginapi 零依赖值类型暴露外部引擎回合执行门面。
package pluginruntime

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent"
	"plume/internal/plugin/runtime/extproviders"
	"plume/internal/plugin/runtime/procstdio"
)

func (rt *Runtime) initEngineAndProcSubsystems() {
	rt.procMgr = procstdio.New(procstdio.Config{
		DataDir: rt.dataDir,
		OnInstanceEvent: func(pluginID string, instanceGen uint64, ev pluginapi.ProcessStdioEvent) {
			if rt.host == nil {
				return
			}
			if err := rt.host.SendProcessStdioEventToGeneration(pluginID, instanceGen, ev); err != nil {
				var perr *pluginapi.Error
				if !errors.As(err, &perr) || (perr.Code != pluginapi.CodeNotFound && perr.Code != pluginapi.CodeProcessExited) {
					rt.reportError("process.stdio:"+pluginID, err)
				}
			}
		},
	})
	if rt.capRouter != nil {
		rt.capRouter.RegisterExtra(pluginapi.CapProcessStdio, rt.procMgr.HandleCapability)
	}
	rt.initMCPBridge()
}

func (rt *Runtime) wireEngineHostCallbacks() {
	if rt.host == nil {
		return
	}
	rt.agentReg = extproviders.NewAgentRegistry(extproviders.AgentRegistryConfig{
		Invoker: rt.host,
		DataDir: rt.dataDir,
		BaseCtx: rt.workerBaseCtx(),
	})
	rt.agentReg.OnCWDCommandsChanged(rt.notifyEngineCommandsChanged)
	rt.host.SetInstanceStoppedCallback(rt.handleInstanceStopped)
}

func (rt *Runtime) closeEngineAndProcSubsystems() {
	rt.closeMCPBridge()
	if rt.procMgr != nil {
		rt.procMgr.CloseAll()
	}
}

func (rt *Runtime) syncPluginEngine(pluginID string, active bool, runtimeKind pluginapi.RuntimeKind, meta extproviders.EnginePluginMeta, engines []pluginapi.EngineDecl) {
	if !active && rt.procMgr != nil {
		rt.procMgr.ClosePlugin(pluginID)
	}
	if rt.agentReg == nil {
		return
	}
	if active && len(engines) > 0 {
		if runtimeKind == pluginapi.RuntimeNode {
			rt.maybePrewarmManagedNode()
		}
		changed, err := rt.agentReg.SyncPlugin(pluginID, meta, engines)
		if err != nil {
			rt.reportError("engine register", err)
		} else if changed {
			rt.notifyProvidersChanged(pluginID)
		}
		return
	}
	rt.removePluginEngine(pluginID)
}

// maybePrewarmManagedNode 在首次启用托管 Node 引擎插件且本地尚无锁定运行时时，以应用生命周期上下文后台单飞预热下载，
// 避免首次下载被 5s/10s 短 RPC 超时反复掐断，并在落位后自动刷新 AgentRegistry 使模型立即出现在会话页。
func (rt *Runtime) maybePrewarmManagedNode() {
	if rt == nil || !rt.managedNodeActive || rt.nodeRT == nil {
		return
	}
	if _, ok := rt.nodeRT.InstalledPath(); ok {
		return
	}
	if !rt.nodePrewarming.CompareAndSwap(false, true) {
		return
	}
	ctx := rt.workerBaseCtx()
	go func() {
		defer rt.nodePrewarming.Store(false)
		if _, err := rt.nodeRT.EnsureInstalled(ctx); err != nil {
			if !errors.Is(err, context.Canceled) {
				rt.reportError("noderuntime", err)
			}
			return
		}
		if rt.agentReg == nil || ctx.Err() != nil {
			return
		}
		for _, pid := range rt.agentReg.RefreshAll() {
			rt.notifyProvidersChanged(pid)
		}
	}()
}

func (rt *Runtime) prunePluginEngine(pluginID string) {
	if rt.procMgr != nil {
		rt.procMgr.ClosePlugin(pluginID)
	}
	rt.removePluginEngine(pluginID)
}

func (rt *Runtime) removePluginEngine(pluginID string) {
	if rt.agentReg == nil {
		return
	}
	changed, err := rt.agentReg.RemovePlugin(pluginID)
	if err != nil {
		rt.reportError("engine unregister", err)
	} else if changed {
		rt.notifyProvidersChanged(pluginID)
	}
}

// AgentRegistry 返回一等公民智能体引擎注册表。
func (rt *Runtime) AgentRegistry() *extproviders.AgentRegistry {
	if rt == nil {
		return nil
	}
	return rt.agentReg
}

// InstanceGen 返回指定插件当前活跃实例的单调代际号（未运行或不存在时返回 0）。
func (rt *Runtime) InstanceGen(pluginID string) uint64 {
	if rt == nil || rt.host == nil {
		return 0
	}
	gen, ok := rt.host.InstanceGen(strings.TrimSpace(pluginID))
	if !ok {
		return 0
	}
	return gen
}

// ProcStdio 返回受控子进程管道管理器。
func (rt *Runtime) ProcStdio() *procstdio.Manager {
	if rt == nil {
		return nil
	}
	return rt.procMgr
}

// ResolveEngineProvider 根据规范 AgentID 解析对应的外部引擎插件与引擎标识。
func (rt *Runtime) ResolveEngineProvider(agentID string) (pluginID, engineID string, ok bool) {
	if rt == nil || rt.agentReg == nil {
		return "", "", false
	}
	return rt.agentReg.ResolveProvider(agentID)
}

// RunEngineTurn 直接使用 pkg/pluginapi 值类型发起外部执行引擎流式回合，零中间镜像拷贝。
func (rt *Runtime) RunEngineTurn(
	ctx context.Context,
	pluginID string,
	req pluginapi.EngineTurnRequest,
	onEvent func(pluginapi.EngineTurnEvent),
) (pluginapi.EngineTurnResult, error) {
	if rt == nil || rt.agentReg == nil {
		return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeProcessExited, "engine runtime unavailable")
	}
	req.TurnID = strings.TrimSpace(req.TurnID)
	req.SessionID = strings.TrimSpace(req.SessionID)
	req.EngineID = strings.TrimSpace(req.EngineID)
	req.ModelID = strings.TrimSpace(req.ModelID)
	req.Action = strings.TrimSpace(req.Action)
	req.SourceSessionID = strings.TrimSpace(req.SourceSessionID)
	req.ExtraRoots = sanitizeEngineExtraRoots(req.ExtraRoots)
	if len(req.Attachments) > 0 {
		atts := make([]pluginapi.MediaRef, 0, len(req.Attachments))
		for _, a := range req.Attachments {
			uri := strings.TrimSpace(a.URI)
			if uri == "" {
				continue
			}
			atts = append(atts, pluginapi.MediaRef{
				URI:      uri,
				MediaURI: strings.TrimSpace(a.MediaURI),
				MimeType: strings.TrimSpace(a.MimeType),
				Alt:      strings.TrimSpace(a.Alt),
			})
		}
		req.Attachments = atts
	}
	if len(req.MCPServers) > 0 {
		srvs := make([]pluginapi.EngineMCPServer, 0, len(req.MCPServers))
		for _, s := range req.MCPServers {
			var hdrs map[string]string
			if len(s.Headers) > 0 {
				hdrs = maps.Clone(s.Headers)
			}
			srvs = append(srvs, pluginapi.EngineMCPServer{
				Name:    strings.TrimSpace(s.Name),
				URL:     strings.TrimSpace(s.URL),
				Headers: hdrs,
			})
		}
		req.MCPServers = srvs
	}
	var wireEvent func(pluginapi.EngineTurnEvent)
	if onEvent != nil {
		wireEvent = func(ev pluginapi.EngineTurnEvent) {
			if len(ev.ToolInput) > 0 {
				ev.ToolInput = bytes.Clone(ev.ToolInput)
			}
			onEvent(ev)
		}
	}
	extKnown := false
	if rt.host != nil {
		supported, known := rt.host.PluginHasFeature(pluginID, pluginapi.FeatureEngineExtV1)
		extKnown = known
		if known && !supported {
			if req.Action == "revert" || req.Action == "fork" {
				return pluginapi.EngineTurnResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "engine plugin does not advertise engine.ext.v1")
			}
			req.ExtraRoots = nil
		}
	}
	res, err := rt.agentReg.RunTurn(ctx, pluginID, req, wireEvent)
	if err != nil && !extKnown && len(req.ExtraRoots) > 0 && isUnknownExtraRootsErr(err) {
		req.ExtraRoots = nil
		res, err = rt.agentReg.RunTurn(ctx, pluginID, req, wireEvent)
	}
	if err != nil {
		return pluginapi.EngineTurnResult{}, normalizeEngineTurnErr(ctx, err)
	}
	return res, nil
}

// SteerEngineTurn 向运行中的外部引擎回合追加指令并返回插件受理状态。
func (rt *Runtime) SteerEngineTurn(ctx context.Context, pluginID string, req pluginapi.EngineTurnSteerRequest) (accepted bool, message string, err error) {
	if rt == nil || rt.agentReg == nil {
		return false, "", pluginapi.NewError(pluginapi.CodeProcessExited, "engine runtime unavailable")
	}
	req.TurnID = strings.TrimSpace(req.TurnID)
	req.SessionID = strings.TrimSpace(req.SessionID)
	req.EngineID = strings.TrimSpace(req.EngineID)
	req.PermissionMode = strings.TrimSpace(req.PermissionMode)
	resp, err := rt.agentReg.SteerTurn(ctx, pluginID, req)
	if err != nil {
		return false, "", err
	}
	return resp.Accepted, resp.Message, nil
}

// CancelEngineTurn 请求取消正在运行的外部引擎回合。
func (rt *Runtime) CancelEngineTurn(pluginID, turnID, sessionID, reason string) error {
	if rt == nil || rt.agentReg == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "engine runtime unavailable")
	}
	return rt.agentReg.CancelTurn(pluginID, pluginapi.EngineTurnCancelBody{
		TurnID:    strings.TrimSpace(turnID),
		SessionID: strings.TrimSpace(sessionID),
		Reason:    strings.TrimSpace(reason),
	})
}

// BindTurnToolContext 将外部引擎回合的 *agent.ToolContext 及权威身份上下文登记到能力路由器，
// 使审批与人工提问路由可按 turnID 严格核验插件归属、引擎级命名空间与实例代际。
func (rt *Runtime) BindTurnToolContext(turnID, pluginID, engineID string, instanceGen uint64, tc *agent.ToolContext) {
	if rt == nil || rt.capRouter == nil {
		return
	}
	pid := strings.TrimSpace(pluginID)
	if instanceGen == 0 && pid != "" && rt.host != nil {
		if gen, ok := rt.host.InstanceGen(pid); ok {
			instanceGen = gen
		}
	}
	rt.capRouter.BindCall(turnID, pid, engineID, instanceGen, tc)
}

// UnbindTurnToolContext 在外部引擎回合结束时解除对应的 *agent.ToolContext 绑定。
func (rt *Runtime) UnbindTurnToolContext(turnID string) {
	if rt == nil || rt.capRouter == nil {
		return
	}
	rt.capRouter.UnbindCall(turnID)
}

type engineTurnCauseError struct {
	err   error
	cause error
}

func (e *engineTurnCauseError) Error() string   { return e.err.Error() }
func (e *engineTurnCauseError) Unwrap() []error { return []error{e.err, e.cause} }

// normalizeEngineTurnErr 将跨进程传输层的取消/调用方超时错误补齐标准 context 哨兵，
// 既保留原始 *pluginapi.Error 语义，又让桌面壳层准确区分用户中止（StopReasonAborted）与异常失败。
func normalizeEngineTurnErr(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	var perr *pluginapi.Error
	if !errors.As(err, &perr) {
		return err
	}
	if perr.Code == pluginapi.CodeCancelled {
		return &engineTurnCauseError{err: err, cause: context.Canceled}
	}
	if perr.Code == pluginapi.CodeDeadlineExceeded && ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &engineTurnCauseError{err: err, cause: context.DeadlineExceeded}
	}
	return err
}
