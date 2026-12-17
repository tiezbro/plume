// Package extproviders 实现外部插件模型供应商源适配、动态 / 与 $ 命令路由及 200ms 硬超时 @ 提及聚合。
// providers.go 将外部插件的 provider.* 协议适配为 internal/core/providers.ProviderSource 及 ProviderHub。
package extproviders

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/llm"
	"plume/internal/core/llm/catalog"
	"plume/internal/core/providers"
)

const (
	defaultProviderRPCTimeout       = 5 * time.Second
	defaultProviderRemoveRPCTimeout = 25 * time.Second
	defaultProviderTokenRPCTimeout  = 30 * time.Second
)

// transientTokenError 将跨进程插件返回的可重试错误映射为带 HTTP 瞬态状态码的错误，
// 使下游 core/llm 在不引入 pluginapi 依赖的前提下正确识别可重试故障而非误判 401 终局失效。
type transientTokenError struct {
	status int
	err    error
}

func (e *transientTokenError) Error() string       { return e.err.Error() }
func (e *transientTokenError) Unwrap() error       { return e.err }
func (e *transientTokenError) HTTPStatusCode() int { return e.status }

func wrapTransientTokenError(ctx context.Context, err error) error {
	if err == nil || (ctx != nil && ctx.Err() != nil) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &transientTokenError{status: http.StatusGatewayTimeout, err: err}
	}
	var perr *pluginapi.Error
	if errors.As(err, &perr) {
		switch {
		case perr.Code == pluginapi.CodeDeadlineExceeded:
			return &transientTokenError{status: http.StatusGatewayTimeout, err: err}
		case perr.Retryable || perr.Code == pluginapi.CodeBusy || perr.Code == pluginapi.CodeCircuitOpen:
			return &transientTokenError{status: http.StatusServiceUnavailable, err: err}
		}
	}
	return err
}

// ProviderInvoker 是外部插件模型供应商源 RPC 的解耦执行后端（与 pluginhost.Host 签名精确对齐）。
type ProviderInvoker interface {
	ListProviders(ctx context.Context, pluginID string) (pluginapi.ProviderListResponse, error)
	SaveProvider(ctx context.Context, pluginID string, req pluginapi.ProviderSaveRequest) (json.RawMessage, error)
	RemoveProvider(ctx context.Context, pluginID string, req pluginapi.ProviderRemoveRequest) error
	NotifyProviderFailed(ctx context.Context, pluginID string, req pluginapi.ProviderFailedRequest) error
	FetchProviderToken(ctx context.Context, pluginID string, req pluginapi.ProviderTokenRequest) (pluginapi.ProviderTokenResponse, error)
}

// 编译期断言 PluginProviderSource 实现本体托管供应商源及终局暂停回调契约。
var _ providers.ProviderSource = (*PluginProviderSource)(nil)
var _ providers.FailureCapableSource = (*PluginProviderSource)(nil)

type changedHub struct {
	mu  sync.RWMutex
	fns []*func(pluginID string)
}

// OnChanged 订阅供应商变化，返回幂等的解绑函数。正在分发的快照可能已取得本次回调。
func (c *changedHub) OnChanged(fn func(pluginID string)) func() {
	if c == nil || fn == nil {
		return func() {}
	}
	c.mu.Lock()
	c.fns = append(c.fns, &fn)
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		if i := slices.Index(c.fns, &fn); i >= 0 {
			c.fns = slices.Delete(c.fns, i, i+1)
		}
		c.mu.Unlock()
	}
}

func (c *changedHub) emit(pluginID string) {
	c.mu.RLock()
	cbs := slices.Clone(c.fns)
	c.mu.RUnlock()
	for _, cb := range cbs {
		(*cb)(pluginID)
	}
}

// PluginProviderSource 将单个外部插件的 provider.* 协议适配为 core/providers.ProviderSource。
type PluginProviderSource struct {
	pluginID string
	invoker  ProviderInvoker
	changedHub
}

// NewPluginProviderSource 创建绑定指定插件 ID 与执行后端的外部模型供应商源适配器。
func NewPluginProviderSource(pluginID string, invoker ProviderInvoker) *PluginProviderSource {
	return &PluginProviderSource{pluginID: strings.TrimSpace(pluginID), invoker: invoker}
}

// ID 返回托管源标识（即所属外部插件 ID）。
func (s *PluginProviderSource) ID() string {
	if s == nil {
		return ""
	}
	return s.pluginID
}

// SupportsFailureCallback 报告本源是否具备向插件发送 provider.failed 终局暂停通知的能力。
func (s *PluginProviderSource) SupportsFailureCallback() bool {
	return s != nil && s.invoker != nil && s.pluginID != ""
}

// OnProviderChanged 处理插件侧推送的 provider.changed 通知，并触发已注册的宿主刷新回调。
func (s *PluginProviderSource) OnProviderChanged(pluginID string, _ pluginapi.ProviderChangedBody) {
	if s != nil && s.pluginID != "" && strings.TrimSpace(pluginID) == s.pluginID {
		s.emit(s.pluginID)
	}
}

// List 实现 providers.ProviderSource，同步拉取插件供应商并映射为脱敏后的本体 ProviderConfig 列表。
func (s *PluginProviderSource) List() ([]llm.ProviderConfig, error) {
	return s.list(context.Background())
}

func (s *PluginProviderSource) list(ctx context.Context) ([]llm.ProviderConfig, error) {
	var resp pluginapi.ProviderListResponse
	err := s.withCall(ctx, func(c context.Context) (e error) {
		resp, e = s.invoker.ListProviders(c, s.pluginID)
		return e
	})
	if err != nil || len(resp.Providers) == 0 {
		return nil, err
	}
	out := make([]llm.ProviderConfig, len(resp.Providers))
	for i, info := range resp.Providers {
		cfg := providerInfoToConfig(s.pluginID, info)
		if cfg.ID != "" && (cfg.HasKey || cfg.Route == llm.ProviderRouteChatGPTPlan) {
			pid := cfg.ID
			cfg.TokenSource = func(c context.Context) (string, error) {
				return s.FetchToken(c, pid)
			}
		}
		out[i] = cfg
	}
	return out, nil
}

// FetchToken 经 provider.token 向外部插件按需拉取运行期有效认证令牌（不缓存、不落盘）。
func (s *PluginProviderSource) FetchToken(ctx context.Context, providerID string) (string, error) {
	id := strings.TrimSpace(providerID)
	if id == "" {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "providerId is required")
	}
	var resp pluginapi.ProviderTokenResponse
	err := s.withCallTimeout(ctx, defaultProviderTokenRPCTimeout, func(c context.Context) error {
		var callErr error
		resp, callErr = s.invoker.FetchProviderToken(c, s.pluginID, pluginapi.ProviderTokenRequest{ProviderID: id})
		return callErr
	})
	if err != nil {
		return "", wrapTransientTokenError(ctx, err)
	}
	tok := strings.TrimSpace(resp.Token)
	if tok == "" {
		return "", pluginapi.NewError(pluginapi.CodeInvalidResult, "provider.token returned empty token")
	}
	return tok, nil
}

// Save 实现 providers.ProviderSource，将宿主侧配置修改脱敏后转发给插件后端持久化。
func (s *PluginProviderSource) Save(p llm.ProviderConfig) error {
	info, err := configToProviderInfo(p)
	if err != nil {
		return err
	}
	return s.withCall(context.Background(), func(c context.Context) error {
		_, e := s.invoker.SaveProvider(c, s.pluginID, pluginapi.ProviderSaveRequest{Provider: info})
		return e
	})
}

// Remove 实现 providers.ProviderSource，请求插件后端移除或断开指定供应商。
func (s *PluginProviderSource) Remove(providerID string) error {
	id := strings.TrimSpace(providerID)
	if id == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "providerId is required")
	}
	return s.withCallTimeout(context.Background(), defaultProviderRemoveRPCTimeout, func(c context.Context) error {
		return s.invoker.RemoveProvider(c, s.pluginID, pluginapi.ProviderRemoveRequest{ProviderID: id})
	})
}

// NotifyFailed 在专用路由发生不可恢复终局错误时通知插件暂停指定供应商或模型路由。
func (s *PluginProviderSource) NotifyFailed(ctx context.Context, providerID, model, reason string) error {
	id := strings.TrimSpace(providerID)
	if id == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "providerId is required")
	}
	req := pluginapi.ProviderFailedRequest{ProviderID: id, Model: strings.TrimSpace(model), Message: sanitizeReason(reason)}
	return s.withCall(ctx, func(c context.Context) error { return s.invoker.NotifyProviderFailed(c, s.pluginID, req) })
}

// OnFailure 实现 providers.ProviderSource，将不可恢复终局故障经 provider.failed 投递给插件执行暂停。
// 仅当目标供应商在回调后确实从启用转为停用或下线时才返回 handled=true，避免插件忽略非额度类错误时误报「已自动暂停」。
func (s *PluginProviderSource) OnFailure(providerID string, failure llm.Failure) (bool, error) {
	id := strings.TrimSpace(providerID)
	if id == "" || (failure.Kind != llm.FailureFatal && failure.Code != llm.FailureCodeProviderUsageLimit && failure.Code != llm.FailureCodeProviderNotEligible) {
		return false, nil
	}
	beforeEnabled, beforeKnown := s.lookupProviderEnabled(context.Background(), id)
	req := pluginapi.ProviderFailedRequest{ProviderID: id, Code: strings.TrimSpace(failure.Code), Message: sanitizeReason(failure.Detail, failure.Summary, failure.Code)}
	err := s.withCall(context.Background(), func(c context.Context) error { return s.invoker.NotifyProviderFailed(c, s.pluginID, req) })
	var perr *pluginapi.Error
	if errors.As(err, &perr) && perr.Code == pluginapi.CodeUnsupported {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	afterEnabled, afterKnown := s.lookupProviderEnabled(context.Background(), id)
	if !afterKnown {
		return false, nil
	}
	if beforeKnown && !beforeEnabled {
		return false, nil
	}
	return !afterEnabled, nil
}

func (s *PluginProviderSource) lookupProviderEnabled(ctx context.Context, providerID string) (enabled bool, known bool) {
	items, err := s.list(ctx)
	if err != nil {
		return false, false
	}
	for _, item := range items {
		if item.ID == providerID {
			return item.Enabled, true
		}
	}
	// 插件已将目标供应商从列表下线时按未启用（已生效）处理。
	return false, true
}

func (s *PluginProviderSource) withCall(ctx context.Context, fn func(context.Context) error) error {
	return s.withCallTimeout(ctx, defaultProviderRPCTimeout, fn)
}

func (s *PluginProviderSource) withCallTimeout(ctx context.Context, timeout time.Duration, fn func(context.Context) error) error {
	if s == nil || s.invoker == nil || s.pluginID == "" {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "provider invoker unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return fn(callCtx)
}

// ProviderHub 统一管理全部声明 providers:true 的外部插件源的动态注册、停用注销、变更刷新与聚合查询。
type ProviderHub struct {
	registry *providers.Registry
	invoker  ProviderInvoker
	mu       sync.RWMutex
	sources  map[string]*PluginProviderSource
	order    []string
	changedHub
}

// NewProviderHub 创建外部插件模型供应商中心；registry 可为 nil（解耦使用或延迟接入）。
func NewProviderHub(registry *providers.Registry, invoker ProviderInvoker) *ProviderHub {
	return &ProviderHub{registry: registry, invoker: invoker, sources: make(map[string]*PluginProviderSource)}
}

// RegisterPlugin 注册（或热替换）声明了 providers:true 的外部插件并同步接入本体 providers.Registry。
func (h *ProviderHub) RegisterPlugin(pluginID string) (*PluginProviderSource, error) {
	if h == nil {
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "provider hub unavailable")
	}
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "plugin id is required")
	}
	h.mu.Lock()
	src := h.sources[pid]
	if src == nil {
		src = NewPluginProviderSource(pid, h.invoker)
		h.sources[pid], h.order = src, append(h.order, pid)
	}
	h.mu.Unlock()
	if h.registry != nil {
		return src, h.registry.RegisterSource(src)
	}
	return src, nil
}

// UnregisterPlugin 停用并注销指定外部插件的供应商源，立即从本体 Registry 合并视图中移除。
func (h *ProviderHub) UnregisterPlugin(pluginID string) error {
	_, err := h.unregisterPlugin(pluginID, nil, false)
	return err
}

// UnregisterPluginIfSource 仅当当前登记的供应商源仍精确等于 expected 指针时才执行注销，
// 消除锁外延后注销与并发重新注册之间的 TOCTOU 误删。
func (h *ProviderHub) UnregisterPluginIfSource(pluginID string, expected *PluginProviderSource) (bool, error) {
	return h.unregisterPlugin(pluginID, expected, true)
}

func (h *ProviderHub) unregisterPlugin(pluginID string, expected *PluginProviderSource, checkExpected bool) (bool, error) {
	pid := strings.TrimSpace(pluginID)
	if h == nil || pid == "" {
		return false, nil
	}
	h.mu.Lock()
	cur, existed := h.sources[pid]
	if checkExpected && (!existed || cur != expected) {
		h.mu.Unlock()
		return false, nil
	}
	delete(h.sources, pid)
	h.order = slices.DeleteFunc(h.order, func(id string) bool { return id == pid })
	h.mu.Unlock()
	if h.registry != nil {
		_, err := h.registry.UnregisterSource(pid)
		return existed, err
	}
	return existed, nil
}

// Source 按插件 ID 查询已注册的外部供应商源适配器。
func (h *ProviderHub) Source(pluginID string) (*PluginProviderSource, bool) {
	if h == nil {
		return nil, false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	src, ok := h.sources[strings.TrimSpace(pluginID)]
	return src, ok
}

// PluginIDs 按注册顺序返回全部已启用外部供应商插件 ID 快照。
func (h *ProviderHub) PluginIDs() []string {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return slices.Clone(h.order)
}

// ListAll 统一查询全部已注册外部插件提供的模型供应商，单插件故障自动隔离降级且按供应商 ID 去重。
func (h *ProviderHub) ListAll(ctx context.Context) []llm.ProviderConfig {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	sources := make([]*PluginProviderSource, len(h.order))
	for i, pid := range h.order {
		sources[i] = h.sources[pid]
	}
	h.mu.RUnlock()
	out, seen := []llm.ProviderConfig(nil), make(map[string]struct{})
	for _, src := range sources {
		items, err := src.list(ctx)
		if err != nil {
			continue
		}
		for _, item := range items {
			if id := strings.TrimSpace(item.ID); id != "" {
				if _, dup := seen[id]; !dup {
					seen[id], out = struct{}{}, append(out, item)
				}
			}
		}
	}
	return out
}

// NotifyFailed 将指定插件模型路由的终局失败通知转发到对应的外部供应商源。
func (h *ProviderHub) NotifyFailed(ctx context.Context, pluginID, providerID, model, reason string) error {
	if src, ok := h.Source(pluginID); ok {
		return src.NotifyFailed(ctx, providerID, model, reason)
	}
	return pluginapi.NewError(pluginapi.CodeNotFound, "provider plugin not registered")
}

// OnProviderChanged 接入 pluginhost.Host.SetProviderChangedCallback，刷新本体 Registry 并派发宿主回调。
func (h *ProviderHub) OnProviderChanged(pluginID string, body pluginapi.ProviderChangedBody) {
	pid := strings.TrimSpace(pluginID)
	if src, ok := h.Source(pid); ok {
		if h.registry != nil {
			_, _ = h.registry.Reload() // 尽力刷新合并视图，单源加载异常由 Registry.Warnings 留痕
		}
		src.OnProviderChanged(pid, body)
		h.emit(pid)
	}
}

type providerConfigMeta struct {
	API                string              `json:"api,omitempty"`
	Route              string              `json:"route,omitempty"`
	Enabled            *bool               `json:"enabled,omitempty"`
	ReadOnlyConnection bool                `json:"readOnlyConnection,omitempty"`
	HasKey             bool                `json:"hasKey,omitempty"`
	Models             []llm.ProviderModel `json:"models,omitempty"`
}

func providerInfoToConfig(pluginID string, info pluginapi.ProviderInfo) llm.ProviderConfig {
	var meta providerConfigMeta
	if trimmed := bytes.TrimSpace(info.Config); len(trimmed) > 0 && trimmed[0] == '{' {
		_ = json.Unmarshal(trimmed, &meta) // 仅解包白名单非敏感字段；显式屏蔽 apiKey/token/secret 等敏感键
	}
	id, route := strings.TrimSpace(info.ID), strings.TrimSpace(meta.Route)
	if route == "" && strings.EqualFold(strings.TrimSpace(info.Kind), llm.ProviderRouteChatGPTPlan) {
		route = llm.ProviderRouteChatGPTPlan
	}
	isPlan := route == llm.ProviderRouteChatGPTPlan
	baseURL := strings.TrimSpace(info.BaseURL)
	return llm.ProviderConfig{
		ID: id, Name: cmp.Or(strings.TrimSpace(info.Name), id), API: resolveAPIFormat(meta.API, info.Kind, isPlan),
		BaseURL: baseURL, APIKey: "", Enabled: meta.Enabled == nil || *meta.Enabled,
		Models: mergeProviderModels(baseURL, meta.Models, info.Models, isPlan), Route: route,
		ManagedBy: pluginID, ReadOnlyConnection: meta.ReadOnlyConnection || isPlan, HasKey: meta.HasKey,
	}
}

func configToProviderInfo(p llm.ProviderConfig) (pluginapi.ProviderInfo, error) {
	id, name := strings.TrimSpace(p.ID), strings.TrimSpace(p.Name)
	if id == "" || name == "" {
		return pluginapi.ProviderInfo{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "provider id and name are required")
	}
	modelIDs := make([]string, 0, len(p.Models))
	for _, m := range p.Models {
		if mid := strings.TrimSpace(m.ModelID); mid != "" {
			modelIDs = append(modelIDs, mid)
		}
	}
	rawCfg, err := json.Marshal(providerConfigMeta{
		API: string(p.API), Route: strings.TrimSpace(p.Route), Enabled: &p.Enabled,
		ReadOnlyConnection: p.ReadOnlyConnection, HasKey: p.HasKey || strings.TrimSpace(p.APIKey) != "", Models: p.Models,
	})
	if err != nil {
		return pluginapi.ProviderInfo{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "failed to encode provider config")
	}
	return pluginapi.ProviderInfo{ID: id, Name: name, Kind: string(p.API), BaseURL: strings.TrimSpace(p.BaseURL), Models: modelIDs, Config: rawCfg}, nil
}

func resolveAPIFormat(metaAPI, kind string, isPlan bool) llm.APIFormat {
	if strings.EqualFold(strings.TrimSpace(kind), llm.ProviderRouteChatGPTPlan) {
		kind = ""
	}
	raw := cmp.Or(strings.TrimSpace(metaAPI), strings.TrimSpace(kind))
	switch strings.ToLower(raw) {
	case string(llm.APIOpenAIResponses), "responses":
		return llm.APIOpenAIResponses
	case string(llm.APIOpenAIChat), "openai", "openai-chat":
		return llm.APIOpenAIChat
	case string(llm.APIAnthropicMessages), "anthropic":
		return llm.APIAnthropicMessages
	case "":
		if isPlan {
			return llm.APIOpenAIResponses
		}
		return llm.APIOpenAIChat
	}
	return llm.APIFormat(raw)
}

func mergeProviderModels(baseURL string, detailed []llm.ProviderModel, ids []string, zeroPricing bool) []llm.ProviderModel {
	out, seen := make([]llm.ProviderModel, 0, len(detailed)+len(ids)), make(map[string]struct{}, len(detailed)+len(ids))
	add := func(m llm.ProviderModel) {
		mid := strings.TrimSpace(m.ModelID)
		if _, dup := seen[mid]; mid == "" || dup {
			return
		}
		seen[mid] = struct{}{}
		m.ModelID = mid
		m.Name = cmp.Or(strings.TrimSpace(m.Name), mid)
		m = enrichProviderModelFromCatalog(baseURL, m)
		if zeroPricing {
			m.Pricing = llm.ZeroPricing()
		}
		out = append(out, m)
	}
	for _, m := range detailed {
		add(m)
	}
	for _, rawID := range ids {
		base := catalog.DefaultProviderModel(baseURL, rawID)
		add(base)
	}
	return out
}

// enrichProviderModelFromCatalog 对插件未声明上下文窗口或输出上限的模型，从宿主模型目录一次性补齐参考规格；
// 已具备完整正数上限的条目（含用户在设置页手工保存的配置）直接原样保留，不覆盖上游返回值或用户自定义值。
func enrichProviderModelFromCatalog(baseURL string, m llm.ProviderModel) llm.ProviderModel {
	if m.ContextWindow > 0 && m.MaxOutputTokens > 0 {
		return m
	}
	ref := catalog.DefaultProviderModel(baseURL, m.ModelID)
	if m.ContextWindow <= 0 {
		m.ContextWindow = ref.ContextWindow
		if !m.SupportsTools {
			m.SupportsTools = ref.SupportsTools
		}
		if !m.SupportsImages {
			m.SupportsImages = ref.SupportsImages
		}
	}
	if !m.SupportsThinking && len(m.ThinkingOptions) == 0 {
		m.SupportsThinking = ref.SupportsThinking
		m.ThinkingOptions = ref.ThinkingOptions
	} else if m.SupportsThinking && len(m.ThinkingOptions) == 0 && len(ref.ThinkingOptions) > 0 {
		m.ThinkingOptions = ref.ThinkingOptions
	}
	if m.MaxOutputTokens <= 0 {
		m.MaxOutputTokens = min(ref.MaxOutputTokens, m.ContextWindow)
	}
	if m.ContextWindow > 0 && m.MaxOutputTokens > m.ContextWindow {
		m.MaxOutputTokens = m.ContextWindow
	}
	return m
}

func sanitizeReason(candidates ...string) string {
	for _, c := range candidates {
		if msg := pluginapi.SanitizeMessage(strings.TrimSpace(c)); msg != "" {
			return msg
		}
	}
	return "provider fatal failure"
}
