// extproviders_test.go 验证外部插件模型供应商源闭环、动态 / 与 $ 命令路由降级及 @ 提及 200ms 硬超时聚合。
package extproviders

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/llm"
	"plume/internal/core/providers"
)

type fakeProviderInvoker struct {
	mu           sync.Mutex
	providers    map[string][]pluginapi.ProviderInfo
	listErr      map[string]error
	savedReqs    []pluginapi.ProviderSaveRequest
	removedIDs   []string
	failedReqs   []pluginapi.ProviderFailedRequest
	failErr      map[string]error
	tokens       map[string]string
	tokenErr     map[string]error
	tokenReqs    []pluginapi.ProviderTokenRequest
	disableOnErr bool
}

func newFakeProviderInvoker() *fakeProviderInvoker {
	return &fakeProviderInvoker{
		providers: make(map[string][]pluginapi.ProviderInfo),
		listErr:   make(map[string]error),
		failErr:   make(map[string]error),
		tokens:    make(map[string]string),
		tokenErr:  make(map[string]error),
	}
}

func (f *fakeProviderInvoker) ListProviders(_ context.Context, pluginID string) (pluginapi.ProviderListResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.listErr[pluginID]; err != nil {
		return pluginapi.ProviderListResponse{}, err
	}
	list := append([]pluginapi.ProviderInfo(nil), f.providers[pluginID]...)
	return pluginapi.ProviderListResponse{Providers: list}, nil
}

func (f *fakeProviderInvoker) SaveProvider(_ context.Context, pluginID string, req pluginapi.ProviderSaveRequest) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.savedReqs = append(f.savedReqs, req)
	list := f.providers[pluginID]
	updated := false
	for i := range list {
		if list[i].ID == req.Provider.ID {
			list[i] = req.Provider
			updated = true
			break
		}
	}
	if !updated {
		list = append(list, req.Provider)
	}
	f.providers[pluginID] = list
	return json.RawMessage(`{"saved":true}`), nil
}

func (f *fakeProviderInvoker) RemoveProvider(_ context.Context, pluginID string, req pluginapi.ProviderRemoveRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removedIDs = append(f.removedIDs, req.ProviderID)
	list := f.providers[pluginID]
	kept := make([]pluginapi.ProviderInfo, 0, len(list))
	for _, p := range list {
		if p.ID != req.ProviderID {
			kept = append(kept, p)
		}
	}
	f.providers[pluginID] = kept
	return nil
}

func (f *fakeProviderInvoker) NotifyProviderFailed(_ context.Context, pluginID string, req pluginapi.ProviderFailedRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failedReqs = append(f.failedReqs, req)
	if err := f.failErr[pluginID]; err != nil {
		return err
	}
	if f.disableOnErr {
		list := f.providers[pluginID]
		for i := range list {
			if list[i].ID == req.ProviderID {
				var cfg map[string]any
				_ = json.Unmarshal(list[i].Config, &cfg)
				if cfg == nil {
					cfg = map[string]any{}
				}
				cfg["enabled"] = false
				raw, _ := json.Marshal(cfg)
				list[i].Config = raw
			}
		}
		f.providers[pluginID] = list
	}
	return nil
}

func (f *fakeProviderInvoker) FetchProviderToken(_ context.Context, pluginID string, req pluginapi.ProviderTokenRequest) (pluginapi.ProviderTokenResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokenReqs = append(f.tokenReqs, req)
	if err := f.tokenErr[req.ProviderID]; err != nil {
		return pluginapi.ProviderTokenResponse{}, err
	}
	if err := f.tokenErr[pluginID]; err != nil {
		return pluginapi.ProviderTokenResponse{}, err
	}
	return pluginapi.ProviderTokenResponse{Token: f.tokens[req.ProviderID]}, nil
}

func TestPluginProviderSourceLifecycleAndRegistryValidation(t *testing.T) {
	inv := newFakeProviderInvoker()
	inv.disableOnErr = true
	const pluginID = "com.example.providers"

	// 包含 1 条普通供应商（附恶意敏感字段测试剥离）、1 条非法 chatgpt-plan（应被 Registry 拒收）
	// 以及 1 条合法 chatgpt-plan 专用路由。
	inv.providers[pluginID] = []pluginapi.ProviderInfo{
		{
			ID:      "ext-openai",
			Name:    "Ext OpenAI",
			Kind:    string(llm.APIOpenAIResponses),
			BaseURL: "https://api.openai.com/v1",
			Models:  []string{"gpt-4.1"},
			Config:  json.RawMessage(`{"enabled":true,"hasKey":true,"apiKey":"sk-secret-must-strip","accessToken":"tok-secret"}`),
		},
		{
			ID:      "bad-plan",
			Name:    "Bad Plan",
			Kind:    string(llm.APIOpenAIResponses),
			BaseURL: "https://evil.example/v1",
			Models:  []string{"gpt-5.4"},
			Config:  json.RawMessage(`{"route":"chatgpt-plan","enabled":true}`),
		},
		{
			ID:      "ext-plan",
			Name:    "Ext Plan",
			Kind:    string(llm.APIOpenAIResponses),
			BaseURL: providers.ChatGPTBaseURL,
			Models:  []string{"gpt-5.4"},
			Config:  json.RawMessage(`{"route":"chatgpt-plan","enabled":true,"apiKey":"sk-plan-secret"}`),
		},
	}

	reg := providers.NewRegistry(nil)
	hub := NewProviderHub(reg, inv)
	src, err := hub.RegisterPlugin(pluginID)
	if err != nil {
		t.Fatalf("RegisterPlugin failed: %v", err)
	}

	// 验证非法 chatgpt-plan 被 Registry 拒收，合法条目保留且无敏感字段泄露。
	list := reg.Providers()
	if len(list) != 2 {
		t.Fatalf("expected 2 valid providers, got %d (%+v)", len(list), list)
	}
	if len(reg.Warnings()) == 0 {
		t.Fatalf("expected registry warning for invalid chatgpt-plan baseUrl")
	}

	var normalCfg, planCfg llm.ProviderConfig
	for _, p := range list {
		if p.APIKey != "" {
			t.Fatalf("sensitive apiKey must never leak into ProviderConfig: %+v", p)
		}
		if p.ManagedBy != pluginID {
			t.Fatalf("expected ManagedBy=%q, got %q", pluginID, p.ManagedBy)
		}
		switch p.ID {
		case "ext-openai":
			normalCfg = p
		case "ext-plan":
			planCfg = p
		}
	}
	if normalCfg.ID == "" || planCfg.ID == "" {
		t.Fatalf("missing expected providers: %+v", list)
	}
	if planCfg.Route != llm.ProviderRouteChatGPTPlan || !planCfg.ReadOnlyConnection {
		t.Fatalf("expected read-only chatgpt-plan route, got %+v", planCfg)
	}
	if !planCfg.HasKey || planCfg.TokenSource == nil {
		t.Fatalf("expected chatgpt-plan provider to retain HasKey and TokenSource: %+v", planCfg)
	}
	if !normalCfg.HasKey || normalCfg.TokenSource == nil {
		t.Fatalf("expected hasKey plugin provider to retain HasKey and TokenSource: %+v", normalCfg)
	}
	inv.mu.Lock()
	inv.tokens["ext-plan"] = "oauth-bearer-1"
	inv.mu.Unlock()
	lookedUp, ok := reg.Provider("ext-plan")
	if !ok || lookedUp.TokenSource == nil {
		t.Fatalf("Registry.Provider(ext-plan) missing TokenSource: ok=%v cfg=%+v", ok, lookedUp)
	}
	tok, err := lookedUp.TokenSource(context.Background())
	if err != nil || tok != "oauth-bearer-1" {
		t.Fatalf("TokenSource failed: tok=%q err=%v", tok, err)
	}
	if _, err := normalCfg.TokenSource(context.Background()); err == nil {
		t.Fatal("expected empty token response from provider.token to fail")
	}
	if len(planCfg.Models) != 1 || planCfg.Models[0].Pricing == nil || planCfg.Models[0].Pricing.Input != 0 {
		t.Fatalf("expected zero pricing for chatgpt-plan model, got %+v", planCfg.Models)
	}

	// Save 转发与脱敏检查：即便传入 APIKey，写回插件的 Config 也不应包含明文密钥。
	edited := normalCfg
	edited.Name = "Ext OpenAI Renamed"
	edited.APIKey = "sk-should-not-serialize"
	if err := reg.SaveProvider(edited); err != nil {
		t.Fatalf("SaveProvider failed: %v", err)
	}
	inv.mu.Lock()
	if len(inv.savedReqs) != 1 {
		inv.mu.Unlock()
		t.Fatalf("expected 1 SaveProvider call, got %d", len(inv.savedReqs))
	}
	savedReq := inv.savedReqs[0]
	inv.mu.Unlock()
	if savedReq.Provider.Name != "Ext OpenAI Renamed" {
		t.Fatalf("unexpected saved provider name: %+v", savedReq.Provider)
	}
	if strings.Contains(string(savedReq.Provider.Config), "sk-should-not-serialize") {
		t.Fatalf("SaveProvider config must not expose plaintext apiKey: %s", string(savedReq.Provider.Config))
	}

	// 非终局失败不应触发暂停；终局失败经 Registry.NotifyFailure 触发 provider.failed 并暂停供应商。
	handled, err := reg.NotifyFailure("ext-plan", llm.Failure{Kind: llm.FailureUpstream, Detail: "temporary 503"})
	if err != nil || handled {
		t.Fatalf("non-fatal failure should not pause provider: handled=%v err=%v", handled, err)
	}
	handled, err = reg.NotifyFailure("ext-plan", llm.Failure{
		Kind:   llm.FailureFatal,
		Code:   llm.FailureCodeProviderUsageLimit,
		Detail: "quota exceeded",
	})
	if err != nil || !handled {
		t.Fatalf("fatal usage-limit failure should be handled: handled=%v err=%v", handled, err)
	}
	for _, p := range reg.Providers() {
		if p.ID == "ext-plan" && p.Enabled {
			t.Fatalf("expected ext-plan to be paused after NotifyFailure")
		}
	}

	// 直接调用 NotifyFailed 传递具体模型名与失败原因。
	if err := src.NotifyFailed(context.Background(), "ext-plan", "gpt-5.4", "model route suspended"); err != nil {
		t.Fatalf("NotifyFailed failed: %v", err)
	}
	inv.mu.Lock()
	lastFail := inv.failedReqs[len(inv.failedReqs)-1]
	inv.mu.Unlock()
	if lastFail.ProviderID != "ext-plan" || lastFail.Model != "gpt-5.4" || lastFail.Message != "model route suspended" {
		t.Fatalf("unexpected NotifyFailed payload: %+v", lastFail)
	}

	// 监听 OnProviderChanged 通知：触发 source 与 hub 刷新回调，并重载最新列表。
	var srcChanged, hubChanged []string
	src.OnChanged(func(id string) { srcChanged = append(srcChanged, id) })
	hub.OnChanged(func(id string) { hubChanged = append(hubChanged, id) })

	inv.mu.Lock()
	inv.providers[pluginID] = append(inv.providers[pluginID], pluginapi.ProviderInfo{
		ID:      "ext-anthropic",
		Name:    "Ext Anthropic",
		Kind:    string(llm.APIAnthropicMessages),
		BaseURL: "https://api.anthropic.com",
		Models:  []string{"claude-sonnet-4-5"},
	})
	inv.mu.Unlock()

	hub.OnProviderChanged(pluginID, pluginapi.ProviderChangedBody{Reason: "oauth_refreshed"})
	if len(srcChanged) != 1 || srcChanged[0] != pluginID || len(hubChanged) != 1 || hubChanged[0] != pluginID {
		t.Fatalf("expected OnChanged callbacks for %q, got src=%v hub=%v", pluginID, srcChanged, hubChanged)
	}
	if len(reg.Providers()) != 3 {
		t.Fatalf("expected 3 providers after OnProviderChanged reload, got %d", len(reg.Providers()))
	}

	// Remove 转发与 UnregisterPlugin 热注销验证。
	if err := reg.RemoveProvider("ext-openai"); err != nil {
		t.Fatalf("RemoveProvider failed: %v", err)
	}
	inv.mu.Lock()
	removed := append([]string(nil), inv.removedIDs...)
	inv.mu.Unlock()
	if len(removed) != 1 || removed[0] != "ext-openai" {
		t.Fatalf("expected RemoveProvider forwarded for ext-openai, got %v", removed)
	}
	if err := hub.UnregisterPlugin(pluginID); err != nil {
		t.Fatalf("UnregisterPlugin failed: %v", err)
	}
	if len(reg.Providers()) != 0 {
		t.Fatalf("expected 0 providers after UnregisterPlugin, got %+v", reg.Providers())
	}
	// 注销后的晚到通知必须被静默忽略。
	hub.OnProviderChanged(pluginID, pluginapi.ProviderChangedBody{Reason: "late"})
	if len(hubChanged) != 1 {
		t.Fatalf("unregistered plugin notification must be ignored, got %v", hubChanged)
	}
}

func TestPluginProviderSourceTransientTokenErrorAndOnFailurePauseAccuracy(t *testing.T) {
	inv := newFakeProviderInvoker()
	const pluginID = "com.example.chatgpt"
	inv.providers[pluginID] = []pluginapi.ProviderInfo{{
		ID:      "chatgpt",
		Name:    "ChatGPT",
		Kind:    string(llm.APIOpenAIResponses),
		BaseURL: providers.ChatGPTBaseURL,
		Models:  []string{"gpt-5.4"},
		Config:  json.RawMessage(`{"route":"chatgpt-plan","enabled":true,"hasKey":true}`),
	}}

	src := NewPluginProviderSource(pluginID, inv)

	// 1. 插件返回 CodeBusy（可重试）或 CodeDeadlineExceeded 时，FetchToken 必须包装出 HTTP 5xx 接口供下游识别可重试，而非被误判为 401。
	for _, tc := range []struct {
		name     string
		err      error
		wantCode int
	}{
		{"busy", pluginapi.NewError(pluginapi.CodeBusy, "jwks temporarily unavailable"), http.StatusServiceUnavailable},
		{"deadline", pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "rpc deadline"), http.StatusGatewayTimeout},
		{"ctx-deadline", context.DeadlineExceeded, http.StatusGatewayTimeout},
	} {
		inv.mu.Lock()
		inv.tokenErr["chatgpt"] = tc.err
		inv.mu.Unlock()
		_, err := src.FetchToken(context.Background(), "chatgpt")
		var statusErr interface{ HTTPStatusCode() int }
		if !errors.As(err, &statusErr) || statusErr.HTTPStatusCode() != tc.wantCode {
			t.Fatalf("%s: expected HTTPStatusCode()==%d, got %T (%v)", tc.name, tc.wantCode, err, err)
		}
	}

	// CodePermissionDenied 不可重试，不得包装为 5xx。
	inv.mu.Lock()
	inv.tokenErr["chatgpt"] = pluginapi.NewError(pluginapi.CodePermissionDenied, "reauth required")
	inv.mu.Unlock()
	_, err := src.FetchToken(context.Background(), "chatgpt")
	var statusErr interface{ HTTPStatusCode() int }
	if errors.As(err, &statusErr) {
		t.Fatalf("permission_denied must not wrap transient HTTPStatusCode: %v", err)
	}

	// 2. 插件忽略 provider.failed（保持 enabled=true）时，OnFailure 必须返回 handled=false，绝不误报已自动暂停。
	inv.disableOnErr = false
	handled, err := src.OnFailure("chatgpt", llm.Failure{
		Kind:   llm.FailureFatal,
		Code:   "subscription_sharing_unsupported_capability",
		Detail: "unsupported tool",
	})
	if err != nil || handled {
		t.Fatalf("ignored provider.failed must return handled=false, got handled=%v err=%v", handled, err)
	}

	// 仅当插件实际将供应商暂停（enabled=false）后，OnFailure 才返回 handled=true；再次触发已暂停供应商返回 false。
	inv.disableOnErr = true
	handled, err = src.OnFailure("chatgpt", llm.Failure{
		Kind:   llm.FailureFatal,
		Code:   llm.FailureCodeProviderUsageLimit,
		Detail: "usage limit exceeded",
	})
	if err != nil || !handled {
		t.Fatalf("paused provider.failed must return handled=true, got handled=%v err=%v", handled, err)
	}
	handled, err = src.OnFailure("chatgpt", llm.Failure{
		Kind:   llm.FailureFatal,
		Code:   llm.FailureCodeProviderUsageLimit,
		Detail: "already paused",
	})
	if err != nil || handled {
		t.Fatalf("already-paused provider must not report newly handled pause, got handled=%v err=%v", handled, err)
	}
}

func TestProviderHubMultiPluginIsolation(t *testing.T) {
	inv := newFakeProviderInvoker()
	inv.providers["com.good.prov"] = []pluginapi.ProviderInfo{{
		ID:      "good-gw",
		Name:    "Good Gateway",
		Kind:    "openai",
		BaseURL: "https://good.example/v1",
		Models:  []string{"gpt-4.1"},
	}}
	inv.listErr["com.bad.prov"] = errors.New("plugin crashed")

	hub := NewProviderHub(nil, inv)
	if _, err := hub.RegisterPlugin("com.bad.prov"); err != nil {
		t.Fatalf("register bad plugin failed: %v", err)
	}
	if _, err := hub.RegisterPlugin("com.good.prov"); err != nil {
		t.Fatalf("register good plugin failed: %v", err)
	}
	ids := hub.PluginIDs()
	if len(ids) != 2 || ids[0] != "com.bad.prov" || ids[1] != "com.good.prov" {
		t.Fatalf("unexpected registered plugin order: %v", ids)
	}

	all := hub.ListAll(context.Background())
	if len(all) != 1 || all[0].ID != "good-gw" || all[0].API != llm.APIOpenAIChat {
		t.Fatalf("expected healthy plugin isolated from failing plugin, got %+v", all)
	}
}

func TestPluginProviderCatalogEnrichmentPreservesExplicitSpecs(t *testing.T) {
	inv := newFakeProviderInvoker()
	const pluginID = "com.plumeai.chatgpt"
	inv.providers[pluginID] = []pluginapi.ProviderInfo{{
		ID:      "chatgpt",
		Name:    "ChatGPT",
		Kind:    string(llm.APIOpenAIResponses),
		BaseURL: providers.ChatGPTBaseURL,
		Models:  []string{"gpt-6-astra", "gpt-4.1", "gpt-5.4", "future-unlisted-model", "gpt-5.3-codex"},
		Config: json.RawMessage(`{
			"api": "openai-responses",
			"route": "chatgpt-plan",
			"enabled": true,
			"hasKey": true,
			"models": [
				{"modelId": "gpt-6-astra", "name": "GPT-6 Astra"},
				{"modelId": "gpt-4.1", "name": "GPT-4.1"},
				{"modelId": "gpt-5.4", "name": "GPT-5.4 Custom", "contextWindow": 500000, "maxOutputTokens": 64000, "supportsThinking": false},
				{"modelId": "future-unlisted-model", "name": "Future Model"}
			]
		}`),
	}}

	reg := providers.NewRegistry(nil)
	hub := NewProviderHub(reg, inv)
	if _, err := hub.RegisterPlugin(pluginID); err != nil {
		t.Fatalf("RegisterPlugin failed: %v", err)
	}
	cfg, ok := reg.Provider("chatgpt")
	if !ok {
		t.Fatal("expected chatgpt provider registered")
	}
	byID := make(map[string]llm.ProviderModel, len(cfg.Models))
	for _, m := range cfg.Models {
		byID[m.ModelID] = m
	}

	// 1. 插件未提供上下文时，按宿主模型目录补齐真实上下文、最大输出、能力位与思考档位，并保持订阅全 0 定价。
	if m := byID["gpt-6-astra"]; m.ContextWindow != 272000 || m.MaxOutputTokens != 128000 || !m.SupportsThinking || !m.SupportsTools || m.Name != "GPT-6 Astra" || m.Pricing == nil || m.Pricing.Input != 0 {
		t.Fatalf("gpt-6-astra should inherit catalog specs with zero pricing: %+v", m)
	}
	if m := byID["gpt-4.1"]; m.ContextWindow != 1047576 || m.MaxOutputTokens != 32768 || m.SupportsThinking || !m.SupportsTools {
		t.Fatalf("gpt-4.1 should inherit 1M context window from catalog: %+v", m)
	}
	// 2. 仅出现在 ProviderInfo.Models 裸 ID 列表里的模型同样走目录补齐。
	if m := byID["gpt-5.3-codex"]; m.ContextWindow != 400000 || m.MaxOutputTokens != 128000 || !m.SupportsThinking {
		t.Fatalf("gpt-5.3-codex from bare ids should inherit 400k context from catalog: %+v", m)
	}
	// 3. 目录未收录的新模型回退 DefaultModelLimits（200k/32k），而非 128k。
	if m := byID["future-unlisted-model"]; m.ContextWindow != llm.DefaultModelLimits.ContextWindow || m.MaxOutputTokens != llm.DefaultModelLimits.MaxOutputTokens || !m.SupportsTools {
		t.Fatalf("unlisted model should fall back to DefaultModelLimits (200k): %+v", m)
	}
	// 4. 插件显式传回完整上限（上游明确值或用户手工保存）必须原样尊重，绝不被目录覆盖。
	if m := byID["gpt-5.4"]; m.ContextWindow != 500000 || m.MaxOutputTokens != 64000 || m.SupportsThinking || m.Name != "GPT-5.4 Custom" {
		t.Fatalf("explicit plugin/user model specs must be preserved: %+v", m)
	}
}

type fakeCommandMentionInvoker struct {
	mu           sync.Mutex
	cmdListFn    func(ctx context.Context, pluginID string) (pluginapi.CommandListResponse, error)
	cmdExecFn    func(ctx context.Context, pluginID string, req pluginapi.CommandExecRequest) (pluginapi.CommandExecResponse, error)
	mentionFn    func(ctx context.Context, pluginID string, req pluginapi.MentionQueryRequest) (pluginapi.MentionQueryResponse, error)
	execCalls    []string
	mentionCalls []string
}

func (f *fakeCommandMentionInvoker) ListCommands(ctx context.Context, pluginID string) (pluginapi.CommandListResponse, error) {
	if f.cmdListFn == nil {
		return pluginapi.CommandListResponse{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported")
	}
	return f.cmdListFn(ctx, pluginID)
}

func (f *fakeCommandMentionInvoker) ExecCommand(ctx context.Context, pluginID string, req pluginapi.CommandExecRequest) (pluginapi.CommandExecResponse, error) {
	f.mu.Lock()
	f.execCalls = append(f.execCalls, pluginID+":"+req.Prefix+req.Command)
	f.mu.Unlock()
	if f.cmdExecFn == nil {
		return pluginapi.CommandExecResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, "not found")
	}
	return f.cmdExecFn(ctx, pluginID, req)
}

func (f *fakeCommandMentionInvoker) QueryMention(ctx context.Context, pluginID string, req pluginapi.MentionQueryRequest) (pluginapi.MentionQueryResponse, error) {
	f.mu.Lock()
	f.mentionCalls = append(f.mentionCalls, pluginID)
	f.mu.Unlock()
	if f.mentionFn == nil {
		return pluginapi.MentionQueryResponse{}, nil
	}
	return f.mentionFn(ctx, pluginID, req)
}

func TestCommandHubSlashDollarConflictAndIsolation(t *testing.T) {
	slowRelease := make(chan struct{})
	t.Cleanup(func() { close(slowRelease) })

	inv := &fakeCommandMentionInvoker{
		cmdListFn: func(ctx context.Context, pluginID string) (pluginapi.CommandListResponse, error) {
			switch pluginID {
			case "com.alpha.cmd":
				return pluginapi.CommandListResponse{
					Commands: []pluginapi.CommandDecl{
						{Name: "review", Prefix: "/", Description: "Dynamic review"},
						{Name: "status", Prefix: "$", Description: "Dynamic status skill"},
					},
				}, nil
			case "com.beta.cmd":
				return pluginapi.CommandListResponse{}, errors.New("temporary rpc error")
			case "com.slow.cmd":
				select {
				case <-ctx.Done():
					return pluginapi.CommandListResponse{}, ctx.Err()
				case <-slowRelease:
					return pluginapi.CommandListResponse{}, nil
				}
			default:
				return pluginapi.CommandListResponse{}, nil
			}
		},
		cmdExecFn: func(_ context.Context, pluginID string, req pluginapi.CommandExecRequest) (pluginapi.CommandExecResponse, error) {
			return pluginapi.CommandExecResponse{
				Handled: true,
				Output:  pluginID + "|" + req.Prefix + req.Command + "|" + req.Args + "|" + req.SessionID + "|" + req.CWD,
			}, nil
		},
	}

	hub := NewCommandHub(inv)
	hub.SetListTimeout(60 * time.Millisecond)

	// 故意按逆序注册，验证同名冲突完全按 PluginID 字典序确定性解析。
	hub.SyncPluginCommands("com.beta.cmd", []pluginapi.CommandDecl{
		{Name: "ping", Prefix: "/", Description: "Beta ping"},
		{Name: "lint", Prefix: "$", Description: "Beta lint"},
	})
	hub.SyncPluginCommands("com.alpha.cmd", []pluginapi.CommandDecl{
		{Name: "ping", Prefix: "/", Description: "Alpha ping"},
		{Name: "review", Prefix: "/", Description: "Static review"},
		{Name: "deploy", Prefix: "$", Description: "Alpha deploy"},
	})
	hub.SyncPluginCommands("com.slow.cmd", []pluginapi.CommandDecl{
		{Name: "offline", Prefix: "/", Description: "Static fallback when dynamic times out"},
	})

	entries := hub.ListAll(context.Background())
	byFull := make(map[string]CommandEntry, len(entries))
	for _, e := range entries {
		byFull[e.FullName()] = e
	}
	if len(byFull) != 6 {
		t.Fatalf("expected 6 merged commands, got %d: %+v", len(byFull), entries)
	}
	if got := byFull["/review"]; got.Description != "Dynamic review" || !got.Dynamic {
		t.Fatalf("dynamic command should override static declaration: %+v", got)
	}
	if got := byFull["$status"]; got.PluginID != "com.alpha.cmd" || !got.Dynamic {
		t.Fatalf("expected dynamic $status command: %+v", got)
	}
	if got := byFull["/offline"]; got.PluginID != "com.slow.cmd" || got.Dynamic {
		t.Fatalf("timed-out plugin should isolate and fall back to static declaration: %+v", got)
	}
	if got := byFull["/ping"]; got.PluginID != "com.alpha.cmd" {
		t.Fatalf("expected deterministic conflict winner com.alpha.cmd, got %+v", got)
	}

	// 验证 / 命令、$ 命令与裸名匹配执行，同时验证 ExecuteWithPlugin 返回实际执行命令的 PluginID。
	execPID, resp, matched, err := hub.ExecuteWithPlugin(context.Background(), "/ping", "now", "s1", "/work")
	if err != nil || !matched || execPID != "com.alpha.cmd" || !resp.Handled || resp.Output != "com.alpha.cmd|/ping|now|s1|/work" {
		t.Fatalf("unexpected /ping ExecuteWithPlugin result: pid=%q resp=%+v matched=%v err=%v", execPID, resp, matched, err)
	}
	resp, matched, err = hub.Execute(context.Background(), "$status", "--short", "s1", "/work")
	if err != nil || !matched || resp.Output != "com.alpha.cmd|$status|--short|s1|/work" {
		t.Fatalf("unexpected $status execution result: resp=%+v matched=%v err=%v", resp, matched, err)
	}
	execPID, resp, matched, err = hub.ExecuteWithPlugin(context.Background(), "lint", "pkg", "s2", "/repo")
	if err != nil || !matched || execPID != "com.beta.cmd" || resp.Output != "com.beta.cmd|$lint|pkg|s2|/repo" {
		t.Fatalf("bare name should match $lint when /lint absent: pid=%q resp=%+v matched=%v err=%v", execPID, resp, matched, err)
	}
	if execPID, _, matched, err := hub.ExecuteWithPlugin(context.Background(), "/missing", "", "s1", "/work"); err != nil || matched || execPID != "" {
		t.Fatalf("unknown command should return empty pid, matched=false, err=nil; got pid=%q matched=%v err=%v", execPID, matched, err)
	}

	// 注销高优先级插件后，同名 /ping 必须确定性回落到 com.beta.cmd。
	hub.RemovePlugin("com.alpha.cmd")
	execPID, resp, matched, err = hub.ExecuteWithPlugin(context.Background(), "/ping", "fallback", "s1", "/work")
	if err != nil || !matched || execPID != "com.beta.cmd" || resp.Output != "com.beta.cmd|/ping|fallback|s1|/work" {
		t.Fatalf("expected fallback to com.beta.cmd after removal: pid=%q resp=%+v matched=%v err=%v", execPID, resp, matched, err)
	}
}

func TestMentionHubConcurrentQueryAndStrict200msTimeout(t *testing.T) {
	slowCancelled := make(chan struct{}, 1)
	slowRelease := make(chan struct{})
	t.Cleanup(func() { close(slowRelease) })

	inv := &fakeCommandMentionInvoker{
		mentionFn: func(ctx context.Context, pluginID string, req pluginapi.MentionQueryRequest) (pluginapi.MentionQueryResponse, error) {
			switch pluginID {
			case "com.fast.one":
				return pluginapi.MentionQueryResponse{
					Items: []pluginapi.MentionCandidate{
						{ID: "doc-guide", Label: "doc-guide", Description: "Plugin guide", InsertText: "@doc-guide", Kind: "doc"},
						{ID: "other", Label: "readme", Description: "contains doc word", InsertText: "@readme", Kind: "file"},
					},
				}, nil
			case "com.fast.two":
				return pluginapi.MentionQueryResponse{
					Items: []pluginapi.MentionCandidate{
						{ID: "doc", Label: "doc", Description: "Exact match", InsertText: "@doc", Kind: "doc"},
						{ID: "doc-api", Label: "doc-api", Description: "API spec", InsertText: "@doc-api", Kind: "doc"},
					},
				}, nil
			case "com.slow.hang":
				// 故意阻塞等待上下文取消或测试收尾释放，验证 200ms 硬超时会取消并丢弃慢插件。
				select {
				case <-ctx.Done():
					select {
					case slowCancelled <- struct{}{}:
					default:
					}
					return pluginapi.MentionQueryResponse{
						Items: []pluginapi.MentionCandidate{{ID: "late", Label: "doc-late"}},
					}, ctx.Err()
				case <-slowRelease:
					return pluginapi.MentionQueryResponse{
						Items: []pluginapi.MentionCandidate{{ID: "late", Label: "doc-late"}},
					}, nil
				}
			default:
				return pluginapi.MentionQueryResponse{}, nil
			}
		},
	}

	hub := NewMentionHub(inv)
	hub.RegisterPlugin("com.fast.one")
	hub.RegisterPlugin("com.fast.two")
	hub.RegisterPlugin("com.slow.hang")

	start := time.Now()
	results := hub.Query(context.Background(), "doc", "sess-1", "/repo", 3)
	elapsed := time.Since(start)

	if elapsed > 450*time.Millisecond {
		t.Fatalf("Query must enforce 200ms hard timeout without blocking on slow plugin, elapsed=%v", elapsed)
	}
	select {
	case <-slowCancelled:
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("expected slow plugin context to be cancelled at 200ms hard timeout")
	}

	if len(results) != 3 {
		t.Fatalf("expected results truncated to limit 3, got %d: %+v", len(results), results)
	}
	// 精确匹配 "doc" 排首位，随后按前缀匹配及字典序排 "doc-api"、"doc-guide"。
	if results[0].Label != "doc" || results[1].Label != "doc-api" || results[2].Label != "doc-guide" {
		t.Fatalf("unexpected mention ranking order: %+v", results)
	}
	for _, r := range results {
		if r.PluginID == "com.slow.hang" {
			t.Fatalf("slow plugin result must be discarded: %+v", r)
		}
	}

	// 注销慢插件后应迅速完成查询且不再调用已注销插件。
	hub.UnregisterPlugin("com.slow.hang")
	inv.mu.Lock()
	inv.mentionCalls = nil
	inv.mu.Unlock()

	fastStart := time.Now()
	fastResults := hub.Query(context.Background(), "doc", "sess-1", "/repo", 10)
	if time.Since(fastStart) >= 150*time.Millisecond {
		t.Fatalf("query with only fast plugins should return immediately, elapsed=%v", time.Since(fastStart))
	}
	if len(fastResults) != 4 {
		t.Fatalf("expected 4 results from fast plugins, got %d", len(fastResults))
	}
	inv.mu.Lock()
	calls := append([]string(nil), inv.mentionCalls...)
	inv.mu.Unlock()
	for _, pid := range calls {
		if pid == "com.slow.hang" {
			t.Fatalf("unregistered plugin must not be queried: %v", calls)
		}
	}
}
