// router.go 实现跨插件 op: service.call 路由转发、inject 显式声明鉴权、自调用死锁拦截与依赖缺失错误映射。
package services

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/plugin/host/capgate"
)

// ServiceInvoker 抽象向目标插件进程投递 op: service.call 请求的下层调用器。
type ServiceInvoker interface {
	CallService(ctx context.Context, targetPluginID string, req pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error)
}

// Router 结合命名服务注册表与调用器，执行跨插件 service.call 的参数校验、inject 鉴权与目标路由。
type Router struct {
	reg          *Registry
	invoker      ServiceInvoker
	mu           sync.RWMutex
	hostHandlers map[string]HostHandler
}

// NewRouter 构造跨插件命名服务调用路由器。
func NewRouter(reg *Registry, invoker ServiceInvoker) *Router {
	return &Router{
		reg:     reg,
		invoker: invoker,
	}
}

// HostHandler 处理由宿主直接提供的服务，接收路由已校验的实时调用方身份。
type HostHandler func(context.Context, capgate.CallerIdentity, pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error)

// RegisterHost 将宿主服务接入同一 inject 鉴权与依赖图路由。
func (rt *Router) RegisterHost(service string, handler HostHandler) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.hostHandlers == nil {
		rt.hostHandlers = make(map[string]HostHandler)
	}
	rt.hostHandlers[service] = handler
}

// Route 校验请求参数、调用方 inject 显式依赖与防自调用约束，查找就绪提供方后转发至 ServiceInvoker。
func (rt *Router) Route(
	ctx context.Context,
	caller capgate.CallerIdentity,
	callerInject []string,
	req pluginapi.ServiceCallRequest,
) (pluginapi.ServiceCallResponse, error) {
	if rt == nil {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "service router is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if req.Service == "" || strings.TrimSpace(req.Service) != req.Service {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(
			pluginapi.CodeInvalidArgument,
			"service name is required and must not contain surrounding whitespace",
		)
	}
	if req.Method == "" || strings.TrimSpace(req.Method) != req.Method {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(
			pluginapi.CodeInvalidArgument,
			"service method is required and must not contain surrounding whitespace",
		)
	}
	if len(req.Payload) > pluginapi.MaxPayloadBytes {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(
			pluginapi.CodeInvalidArgument,
			"service.call payload exceeds 256 KiB limit",
		)
	}

	if !slices.Contains(callerInject, req.Service) {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(
			pluginapi.CodePermissionDenied,
			fmt.Sprintf("plugin %q did not declare inject dependency on service %q", caller.PluginID, req.Service),
		)
	}

	if rt.reg == nil {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(
			pluginapi.CodeDependencyMissing,
			fmt.Sprintf("service %q is unavailable: registry is nil", req.Service),
		)
	}
	providerID, _, ok := rt.reg.ProviderOf(req.Service)
	if !ok {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(
			pluginapi.CodeDependencyMissing,
			fmt.Sprintf("service %q has no ready provider", req.Service),
		)
	}

	if caller.PluginID != "" && providerID == caller.PluginID {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(
			pluginapi.CodeInvalidArgument,
			fmt.Sprintf("plugin %q must not invoke its own service %q", caller.PluginID, req.Service),
		)
	}

	rt.mu.RLock()
	hostHandler := rt.hostHandlers[req.Service]
	rt.mu.RUnlock()
	if providerID == "plume.host" && hostHandler != nil {
		return hostHandler(ctx, caller, req)
	}
	if rt.invoker == nil {
		return pluginapi.ServiceCallResponse{}, pluginapi.NewError(
			pluginapi.CodeUnsupported,
			"service invoker is not configured",
		)
	}

	return rt.invoker.CallService(ctx, providerID, req)
}
