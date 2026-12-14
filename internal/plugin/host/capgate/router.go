// router.go 实现能力网关 Gate，串联鉴权策略、滑动窗口限流、局部 Handler 与下游 Router 转发。
package capgate

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

var _ Router = (*Gate)(nil)

// Gate 是宿主传输层与能力实装层之间的统一能力网关，负责鉴权、限流与分发路由。
type Gate struct {
	mu                     sync.RWMutex
	handlers               map[pluginapi.Capability]Handler
	downstream             Router
	limiter                *QuotaLimiter
	sessionSteward         func(context.Context, string, string) bool
	dynamicNetFetchDomains func(pluginID string) []string
}

// NewGate 构造能力网关，按 quota 配置初始化每插件限流器并绑定可选下游路由器。
func NewGate(downstream Router, quota QuotaConfig) *Gate {
	return &Gate{
		handlers:   make(map[pluginapi.Capability]Handler),
		downstream: downstream,
		limiter:    NewQuotaLimiter(quota),
	}
}

// Register 为单个能力域注册或替换局部处理器；传入 nil 时移除该局部处理器。
func (g *Gate) Register(cap pluginapi.Capability, h Handler) {
	if g == nil {
		return
	}
	g.mu.Lock()
	if h == nil {
		delete(g.handlers, cap)
	} else {
		g.handlers[cap] = h
	}
	g.mu.Unlock()
}

// SetDownstream 动态更新未命中局部 Handler 时的下游兜底路由器。
func (g *Gate) SetDownstream(downstream Router) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.downstream = downstream
	g.mu.Unlock()
}

// SetSessionSteward 绑定可信会话归属查询，用于将管理权限严格限制在调用方拥有的单会话。
func (g *Gate) SetSessionSteward(lookup func(context.Context, string, string) bool) {
	g.mu.Lock()
	g.sessionSteward = lookup
	g.mu.Unlock()
}

// SetDynamicNetFetchDomains 绑定宿主受控的按插件 ID 隔离动态域名查询，仅对已静态声明 CapNetFetch 的插件追加精确主机名。
func (g *Gate) SetDynamicNetFetchDomains(lookup func(pluginID string) []string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.dynamicNetFetchDomains = lookup
	g.mu.Unlock()
}

// Invoke 按固定顺序执行鉴权 -> 限流 -> 局部 Handler -> 下游 Router；两者均未注册时返回 CodeUnsupported。
func (g *Gate) Invoke(ctx context.Context, req Request) (json.RawMessage, error) {
	if g == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "capability gate is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if req.Caller.InstanceGen > 0 {
		ctx = WithInstanceGen(ctx, req.Caller.InstanceGen)
	}
	if req.Capability == pluginapi.CapSessionManage && !req.Caller.StewardActive {
		g.mu.RLock()
		lookup := g.sessionSteward
		g.mu.RUnlock()
		sid := req.SessionID
		var payload struct {
			SessionID *string `json:"sessionId"`
		}
		if len(req.Payload) > 0 && json.Unmarshal(req.Payload, &payload) != nil {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid session.manage payload")
		}
		if payload.SessionID != nil {
			sid = *payload.SessionID
		}
		if lookup != nil && sid != "" {
			req.Caller.StewardActive = lookup(ctx, req.Caller.PluginID, sid)
		}
	}
	if req.Capability == pluginapi.CapNetFetch {
		g.mu.RLock()
		lookup := g.dynamicNetFetchDomains
		g.mu.RUnlock()
		if lookup != nil {
			req.Caller = mergeDynamicNetFetchDomains(req.Caller, lookup(req.Caller.PluginID))
		}
	}
	if err := CheckAccess(req.Caller, req.Capability, req.Action, req.Payload); err != nil {
		return nil, err
	}
	if g.limiter != nil {
		if err := g.limiter.AllowCapability(req.Caller.PluginID, req.Capability, req.Action); err != nil {
			return nil, err
		}
	}

	g.mu.RLock()
	h := g.handlers[req.Capability]
	downstream := g.downstream
	g.mu.RUnlock()

	if h != nil {
		return h(ctx, req)
	}
	if downstream != nil {
		return downstream.Invoke(ctx, req)
	}
	return nil, pluginapi.NewError(pluginapi.CodeUnsupported, fmt.Sprintf("capability %q is not supported", req.Capability))
}

func mergeDynamicNetFetchDomains(caller CallerIdentity, extra []string) CallerIdentity {
	if len(extra) == 0 {
		return caller
	}
	idx := -1
	for i, grant := range caller.Capabilities {
		if grant.Name == pluginapi.CapNetFetch {
			if len(grant.Domains) == 0 {
				return caller
			}
			idx = i
			break
		}
	}
	if idx < 0 {
		return caller
	}
	seen := make(map[string]struct{}, len(caller.Capabilities[idx].Domains)+len(extra))
	merged := make([]string, 0, len(caller.Capabilities[idx].Domains)+len(extra))
	for _, d := range caller.Capabilities[idx].Domains {
		seen[d] = struct{}{}
		merged = append(merged, d)
	}
	added := false
	for _, raw := range extra {
		host, ok := normalizeHost(raw)
		if !ok {
			continue
		}
		if _, dup := seen[host]; dup {
			continue
		}
		seen[host] = struct{}{}
		merged = append(merged, host)
		added = true
	}
	if !added {
		return caller
	}
	caps := make([]pluginapi.CapabilityGrant, len(caller.Capabilities))
	copy(caps, caller.Capabilities)
	caps[idx].Domains = merged
	caller.Capabilities = caps
	return caller
}
