package ops

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"plume/internal/core/llm"
	"plume/internal/core/llm/openai"
	"strings"
	"testing"
)

func TestChatGPTPlanResponsesWireAndNamespace(t *testing.T) {
	var captured map[string]any
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &captured); err != nil {
			t.Fatalf("unmarshal request: %v", err)
		}
		sse := strings.Join([]string{
			`event: response.output_text.delta`,
			`data: {"type":"response.output_text.delta","delta":"ok"}`,
			``,
			`event: response.completed`,
			`data: {"type":"response.completed","response":{"status":"completed"}}`,
			``,
		}, "\n")
		return fakeResponse(http.StatusOK, sse), nil
	})}

	history := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "check"}}},
		{Role: llm.RoleAssistant, Content: []llm.Content{
			{Type: "tool_use", ID: "call_1", Name: "read", Input: json.RawMessage(`{"path":"a.go"}`)},
		}},
		{Role: llm.RoleUser, Content: []llm.Content{
			{Type: "tool_result", ToolUseID: "call_1", Result: "content"},
		}},
	}
	model := NewProviderClient(llm.ProviderConfig{
		ID:      "chatgpt",
		API:     llm.APIOpenAIResponses,
		BaseURL: "https://api.openai.com/v1",
		APIKey:  "tok",
		Route:   llm.ProviderRouteChatGPTPlan,
	}, "gpt-5.4", 4096, client)

	_, err := model.StreamWithOptions(context.Background(), history, llm.StreamOptions{
		MaxTokens: 4096,
		Tools: []llm.ToolDefinition{{
			Name:        "read",
			Description: "read file",
			InputSchema: map[string]any{"type": "object"},
		}},
	}, llm.StreamCallbacks{})
	if err != nil {
		t.Fatalf("stream failed: %v", err)
	}

	for _, forbidden := range []string{"max_output_tokens", "temperature", "top_p"} {
		if _, exists := captured[forbidden]; exists {
			t.Fatalf("chatgpt-plan 不得发送 %s：%#v", forbidden, captured)
		}
	}
	tools, ok := captured["tools"].([]any)
	if !ok || len(tools) != 1 {
		t.Fatalf("chatgpt-plan 工具应包装成单一 namespace：%#v", captured["tools"])
	}
	ns := tools[0].(map[string]any)
	if ns["type"] != "namespace" || ns["name"] != "plume" {
		t.Fatalf("namespace 元数据不正确：%#v", ns)
	}
	inner, ok := ns["tools"].([]any)
	if !ok || len(inner) != 1 || inner[0].(map[string]any)["name"] != "read" {
		t.Fatalf("namespace 内部工具不匹配：%#v", ns["tools"])
	}

	inputs := captured["input"].([]any)
	foundCall := false
	for _, rawItem := range inputs {
		item := rawItem.(map[string]any)
		if item["type"] == "function_call" {
			foundCall = true
			if item["namespace"] != "plume" {
				t.Fatalf("chatgpt-plan 回放 function_call 必须携带 namespace=plume：%#v", item)
			}
		}
	}
	if !foundCall {
		t.Fatalf("未找到回放的 function_call：%#v", inputs)
	}
}

func TestChatGPTPlanErrorClassification(t *testing.T) {
	fatalCases := []struct {
		status   int
		rawCode  string
		wantCode string
	}{
		{http.StatusTooManyRequests, "subscription_sharing_usage_limit_exceeded", llm.FailureCodeProviderUsageLimit},
		{http.StatusForbidden, "subscription_sharing_user_not_eligible", llm.FailureCodeProviderNotEligible},
		{http.StatusForbidden, "subscription_sharing_v2_user_not_eligible", llm.FailureCodeProviderNotEligible},
		{http.StatusBadRequest, "subscription_sharing_unsupported_capability", "subscription_sharing_unsupported_capability"},
		{http.StatusBadRequest, "subscription_sharing_route_not_supported", "subscription_sharing_route_not_supported"},
		{http.StatusBadRequest, "subscription_sharing_v2_route_not_supported", "subscription_sharing_route_not_supported"},
		{http.StatusUnauthorized, "subscription_sharing_invalid_user", "subscription_sharing_invalid_user"},
		{http.StatusUnauthorized, "subscription_sharing_v2_invalid_user", "subscription_sharing_invalid_user"},
		{http.StatusForbidden, "subscription_sharing_v2_client_not_enabled", "subscription_sharing_v2_client_not_enabled"},
		{http.StatusForbidden, "chatpass_v2_scope_not_authorized", "chatpass_v2_scope_not_authorized"},
		{http.StatusUnauthorized, "chatpass_v2_invalid_authorization_context", "chatpass_v2_invalid_authorization_context"},
	}
	for _, tc := range fatalCases {
		body := `{"error":{"code":"` + tc.rawCode + `","message":"plan blocked"}}`
		f := llm.ClassifyHTTPFailure(tc.status, "err", nil, body)
		if f.Kind != llm.FailureFatal || f.Code != tc.wantCode {
			t.Fatalf("HTTP %d %s: got kind=%s code=%q, want fatal/%q", tc.status, tc.rawCode, f.Kind, f.Code, tc.wantCode)
		}
		sseF := llm.ClassifyStreamEventError(tc.rawCode, "plan blocked")
		if sseF.Kind != llm.FailureFatal || sseF.Code != tc.wantCode {
			t.Fatalf("SSE %s: got kind=%s code=%q, want fatal/%q", tc.rawCode, sseF.Kind, sseF.Code, tc.wantCode)
		}
	}

	// 503 usage_unavailable / user_unavailable 及 v2 别名保持可重试。
	for _, retryCode := range []string{
		"subscription_sharing_usage_unavailable",
		"subscription_sharing_user_unavailable",
		"subscription_sharing_v2_user_unavailable",
	} {
		unavail := llm.ClassifyHTTPFailure(http.StatusServiceUnavailable, "503", nil, `{"error":{"code":"`+retryCode+`","message":"try later"}}`)
		if unavail.Kind != llm.FailureUpstream || !unavail.Retryable() {
			t.Fatalf("503 %s 应保持可重试：%+v", retryCode, unavail)
		}
	}

	// 端到端验证：HTTP 429 + usage_limit_exceeded 不会重试，且返回 FailureCodeProviderUsageLimit。
	calls := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Status:     "429 Too Many Requests",
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"subscription_sharing_usage_limit_exceeded","message":"limit reached"}}`)),
		}, nil
	})}
	_, err := openai.NewOpenAIResponses(openai.OpenAIResponsesConfig{
		BaseURL: "https://api.openai.com/v1", APIKey: "tok", Model: "gpt-5.4", Route: llm.ProviderRouteChatGPTPlan, Client: client,
	}).StreamWithOptions(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}}, llm.StreamOptions{}, llm.StreamCallbacks{})
	var fail llm.Failure
	if !errors.As(err, &fail) || fail.Kind != llm.FailureFatal || fail.Code != llm.FailureCodeProviderUsageLimit {
		t.Fatalf("期望立即返回 provider-usage-limit 终局错，实际 err=%v", err)
	}
	if calls != 1 {
		t.Fatalf("终局错误不应触发重试，实际请求 %d 次", calls)
	}
}

func TestChatGPTPlanDisablesHTTPRedirect(t *testing.T) {
	thirdPartyHits := 0
	thirdParty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		thirdPartyHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer thirdParty.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, thirdParty.URL+"/steal", http.StatusFound)
	}))
	defer origin.Close()

	_, err := openai.NewOpenAIResponses(openai.OpenAIResponsesConfig{
		BaseURL: origin.URL,
		APIKey:  "oauth-secret-token",
		Model:   "gpt-5.4",
		Route:   llm.ProviderRouteChatGPTPlan,
		Client:  origin.Client(),
	}).StreamWithOptions(context.Background(), []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "secret prompt"}}},
	}, llm.StreamOptions{}, llm.StreamCallbacks{})
	if err == nil {
		t.Fatal("chatgpt-plan 遇到 302 重定向必须报错而非静默跟随")
	}
	if thirdPartyHits != 0 {
		t.Fatalf("chatgpt-plan 绝不可把令牌和对话正文重定向到第三方主机，实际命中 %d 次", thirdPartyHits)
	}
}

func TestProvidersStrippingSecretsAndPricingSanitize(t *testing.T) {
	dir := t.TempDir()
	// 先模拟旧明文文件，验证 LoadProvidersStrippingSecrets 忽略明文并统计条数。
	raw := `{"version":1,"providers":[{"id":"openai","name":"OpenAI","api":"openai-responses","baseUrl":"https://api.openai.com/v1","apiKey":"sk-plain","enabled":true,"models":[]}]}`
	if err := os.WriteFile(llm.ProvidersPath(dir), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, stripped, err := llm.LoadProvidersStrippingSecrets(dir)
	if err != nil || len(loaded) != 1 || stripped != 1 || loaded[0].APIKey != "" {
		t.Fatalf("加载应剥离明文 key：loaded=%+v stripped=%d err=%v", loaded, stripped, err)
	}

	// 保存时同时包含托管源与明文 Key，落盘文件不得含托管源也不得含明文 Key。
	if err := llm.SaveProvidersStrippingSecrets(dir, []llm.ProviderConfig{
		{ID: "openai", Name: "OpenAI", API: llm.APIOpenAIResponses, BaseURL: "https://api.openai.com/v1", APIKey: "sk-secret", Enabled: true},
		{ID: "magpie", Name: "Magpie", API: llm.APIOpenAIResponses, BaseURL: "http://127.0.0.1:9", APIKey: "m-key", Enabled: true, ManagedBy: "magpie"},
	}); err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(llm.ProvidersPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(disk), "sk-secret") || strings.Contains(string(disk), "magpie") {
		t.Fatalf("providers.json 绝不应含明文密钥或托管源：%s", string(disk))
	}

	if llm.SanitizePricing(&llm.ModelPricing{Input: math.NaN(), Output: 1}) != nil {
		t.Fatalf("NaN 价格必须被丢弃")
	}
	if llm.SanitizePricing(&llm.ModelPricing{Input: -1, Output: 1}) != nil {
		t.Fatalf("负价格必须被丢弃")
	}
	zp := llm.ZeroPricing()
	if zp.Input != 0 || zp.Output != 0 || zp.CacheRead == nil || *zp.CacheRead != 0 || zp.CacheWrite == nil || *zp.CacheWrite != 0 || zp.Source != llm.PricingSourceManual {
		t.Fatalf("ZeroPricing 不符合契约：%+v", zp)
	}
}

func TestProviderConnectionUsesDefaultThinkingAndImageProbeFallback(t *testing.T) {
	// 1. 对话模型测试应按默认思考档位发送 reasoning，而非写死 off。
	var gotBody map[string]any
	chatClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		sse := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"
		return fakeResponse(http.StatusOK, sse), nil
	})}
	p := llm.ProviderConfig{
		ID: "p1", Name: "P1", API: llm.APIOpenAIResponses, BaseURL: "https://example.test/v1", APIKey: "k", Enabled: true,
		Models: []llm.ProviderModel{{
			ModelID:          "gpt-5.4",
			SupportsThinking: true,
			ThinkingOptions:  llm.EncodeThinkingOptions([]llm.ThinkingOption{{ID: llm.ThinkingLow}, {ID: llm.ThinkingHigh, IsDefault: true}}),
		}},
	}
	res := TestProviderConnection(context.Background(), p, "gpt-5.4", chatClient)
	if !res.OK {
		t.Fatalf("连接测试失败：%+v", res)
	}
	reasoning, _ := gotBody["reasoning"].(map[string]any)
	if reasoning == nil || reasoning["effort"] != "high" {
		t.Fatalf("应按模型默认思考档位 high 探测，实际 payload=%#v", gotBody)
	}

	// 2. 生图探测：验证 quality=low + PNG 尺寸解析，以及 404 回退 /v1/chat/completions。
	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 16, 12))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	pngB64 := base64.StdEncoding.EncodeToString(pngBuf.Bytes())

	var seenQuality string
	genClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var req map[string]any
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &req)
		seenQuality, _ = req["quality"].(string)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"data":[{"b64_json":"` + pngB64 + `"}]}`)),
		}, nil
	})}
	imgTrue := true
	imgProvider := llm.ProviderConfig{
		ID: "img", Name: "Img", API: llm.APIOpenAIChat, BaseURL: "https://img.test", APIKey: "k", Enabled: true,
		Models: []llm.ProviderModel{{ModelID: "gpt-image-1", ImageOutput: &imgTrue}},
	}
	genRes := TestProviderConnection(context.Background(), imgProvider, "gpt-image-1", genClient)
	if !genRes.OK || seenQuality != "low" || !strings.Contains(genRes.Message, "16×12") {
		t.Fatalf("images/generations 探测不符预期：quality=%q res=%+v", seenQuality, genRes)
	}

	// 404 回退到 /v1/chat/completions 生图。
	var paths []string
	fallbackClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		paths = append(paths, r.URL.Path)
		if strings.HasSuffix(r.URL.Path, "/images/generations") {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":"not found"}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"images":[{"image_url":{"url":"data:image/png;base64,` + pngB64 + `"}}]}}]} `)),
		}, nil
	})}
	fbRes := TestProviderConnection(context.Background(), imgProvider, "gpt-image-1", fallbackClient)
	if !fbRes.OK || len(paths) != 2 || !strings.HasSuffix(paths[1], "/chat/completions") || !strings.Contains(fbRes.Message, "16×12") {
		t.Fatalf("404 回退 chat-images 探测不符预期：paths=%v res=%+v", paths, fbRes)
	}

	// 3. HTTP 200 空 data、200 错误 JSON、非 JSON HTML 必须全部判失败（防误报 OK）。
	for _, badBody := range []string{`{"data":[]}`, `{"data":[{}]}`, `{"error":{"message":"quota"}}`, `<html>502</html>`} {
		badClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(badBody)),
			}, nil
		})}
		badRes := TestProviderConnection(context.Background(), imgProvider, "gpt-image-1", badClient)
		if badRes.OK {
			t.Fatalf("异常 200 响应 %q 绝不可误报 OK：%+v", badBody, badRes)
		}
	}

	// 4. 小上限 Anthropic 思考模型探活不得因默认 high 档位超过模型 maxOutputTokens。
	var antPayload map[string]any
	antClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &antPayload)
		sse := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\n"
		return fakeResponse(http.StatusOK, sse), nil
	})}
	antProv := llm.ProviderConfig{
		ID: "ant", Name: "Anthropic", API: llm.APIAnthropicMessages, BaseURL: "https://api.anthropic.com", APIKey: "k", Enabled: true,
		Models: []llm.ProviderModel{{
			ModelID:          "claude-small",
			ContextWindow:    32000,
			MaxOutputTokens:  4096,
			SupportsThinking: true,
			ThinkingOptions:  llm.EncodeThinkingOptions([]llm.ThinkingOption{{ID: llm.ThinkingHigh, IsDefault: true}}),
		}},
	}
	if res := TestProviderConnection(context.Background(), antProv, "claude-small", antClient); !res.OK {
		t.Fatalf("小上限 Anthropic 探活失败：%+v", res)
	}
	if mt, _ := antPayload["max_tokens"].(float64); mt > 4096 {
		t.Fatalf("小上限 Anthropic 探活 max_tokens=%v 超过模型上限 4096：%#v", mt, antPayload)
	}
}

func TestResponsesTokenSourceAndFlatSSEErrorEvents(t *testing.T) {
	// 1. 验证 TokenSource 每次请求动态注入新 Bearer 令牌。
	var seenAuth []string
	tokSeq := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		seenAuth = append(seenAuth, r.Header.Get("authorization"))
		sse := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"
		return fakeResponse(http.StatusOK, sse), nil
	})}
	prov := llm.ProviderConfig{
		ID: "chatgpt", API: llm.APIOpenAIResponses, BaseURL: "https://api.openai.com/v1", Route: llm.ProviderRouteChatGPTPlan,
		TokenSource: func(context.Context) (string, error) {
			tokSeq++
			if tokSeq == 1 {
				return "fresh-tok-1", nil
			}
			return "fresh-tok-2", nil
		},
		Models: []llm.ProviderModel{{ModelID: "gpt-5.4"}},
	}
	streamClient := NewProviderClient(prov, "gpt-5.4", 256, client)
	for range 2 {
		if _, err := streamClient.StreamWithOptions(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}}, llm.StreamOptions{}, llm.StreamCallbacks{}); err != nil {
			t.Fatal(err)
		}
	}
	if len(seenAuth) != 2 || seenAuth[0] != "Bearer fresh-tok-1" || seenAuth[1] != "Bearer fresh-tok-2" {
		t.Fatalf("TokenSource 未动态注入最新令牌：%v", seenAuth)
	}

	// 2. 验证扁平 ResponseErrorEvent 与空 message 的 response.failed 均直接判 FailureFatal + provider-usage-limit。
	ssePayloads := []string{
		"event: error\ndata: {\"type\":\"error\",\"code\":\"subscription_sharing_usage_limit_exceeded\",\"message\":\"limit reached\"}\n\n",
		"event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"subscription_sharing_usage_limit_exceeded\"}}}\n\n",
	}
	for i, sse := range ssePayloads {
		errClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return fakeResponse(http.StatusOK, sse), nil
		})}
		_, err := openai.NewOpenAIResponses(openai.OpenAIResponsesConfig{
			BaseURL: "https://api.openai.com/v1", APIKey: "tok", Model: "gpt-5.4", Route: llm.ProviderRouteChatGPTPlan, Client: errClient,
		}).StreamWithOptions(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}}, llm.StreamOptions{}, llm.StreamCallbacks{})
		var fail llm.Failure
		if !errors.As(err, &fail) || fail.Kind != llm.FailureFatal || fail.Code != llm.FailureCodeProviderUsageLimit {
			t.Fatalf("用例 %d 应归 FailureFatal/provider-usage-limit，实际 err=%v", i, err)
		}
	}
}

type failAfterBody struct {
	data []byte
	pos  int
}

func (b *failAfterBody) Read(p []byte) (int, error) {
	if b.pos < len(b.data) {
		n := copy(p, b.data[b.pos:])
		b.pos += n
		return n, nil
	}
	return 0, errors.New("connection reset after completion")
}

func (b *failAfterBody) Close() error { return nil }

func TestChatGPTPlanCodexRegressionSSEIncompleteUnavailableAndEmptyInput(t *testing.T) {
	// 1. usage_unavailable / user_unavailable 即使携带 HTTP 400/403 也必须归类为可重试 FailureUpstream。
	for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusServiceUnavailable} {
		for _, code := range []string{
			"subscription_sharing_usage_unavailable",
			"subscription_sharing_user_unavailable",
			"subscription_sharing_v2_user_unavailable",
		} {
			f := llm.ClassifyHTTPFailure(status, "err", http.Header{"Retry-After": []string{"3"}}, `{"error":{"code":"`+code+`","message":"temporarily unavailable"}}`)
			if f.Kind != llm.FailureUpstream || !f.Retryable() || f.Code != code || f.RetryAfter == 0 {
				t.Fatalf("HTTP %d %s 应归 FailureUpstream 且保留 Retry-After：%+v", status, code, f)
			}
		}
	}

	// 2. 空历史必须编码为 input:[] 而非 input:null。
	var rawReq string
	emptyHistClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		rawReq = string(b)
		return fakeResponse(http.StatusOK, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"), nil
	})}
	if _, err := openai.NewOpenAIResponses(openai.OpenAIResponsesConfig{
		BaseURL: "https://api.openai.com/v1", APIKey: "tok", Model: "gpt-5.4", Route: llm.ProviderRouteChatGPTPlan, Client: emptyHistClient,
	}).StreamWithOptions(context.Background(), nil, llm.StreamOptions{}, llm.StreamCallbacks{}); err != nil {
		t.Fatalf("empty history request failed: %v", err)
	}
	if !strings.Contains(rawReq, `"input":[]`) {
		t.Fatalf("empty history must serialize input as [], got: %s", rawReq)
	}

	noRetry := &llm.RetryPolicy{
		Network:  llm.RetryRule{Retries: llm.RetryInt(0)},
		Upstream: llm.RetryRule{Retries: llm.RetryInt(0)},
	}

	// 3. HTTP 200 但显式返回非 text/event-stream 的 Content-Type 必须判上游错误。
	badCTClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"resp_1"}`)),
		}, nil
	})}
	if _, err := openai.NewOpenAIResponses(openai.OpenAIResponsesConfig{
		BaseURL: "https://api.openai.com/v1", APIKey: "tok", Model: "gpt-5.4", Route: llm.ProviderRouteChatGPTPlan, Client: badCTClient,
		Retry: noRetry,
	}).StreamWithOptions(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}}, llm.StreamOptions{}, llm.StreamCallbacks{}); err == nil {
		t.Fatal("HTTP 200 application/json 必须被拒绝而非当成 SSE")
	}

	// 4. 非法 JSON SSE 事件必须报错而非静默丢弃。
	badJSONClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return fakeResponse(http.StatusOK, "event: response.output_text.delta\ndata: {broken-json\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"), nil
	})}
	if _, err := openai.NewOpenAIResponses(openai.OpenAIResponsesConfig{
		BaseURL: "https://api.openai.com/v1", APIKey: "tok", Model: "gpt-5.4", Route: llm.ProviderRouteChatGPTPlan, Client: badJSONClient,
		Retry: noRetry,
	}).StreamWithOptions(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}}, llm.StreamOptions{}, llm.StreamCallbacks{}); err == nil {
		t.Fatal("畸形 JSON SSE 事件必须返回失败")
	}

	// 5. response.incomplete 未给原因或给未知原因时，必须报错并保留已输出的半截文本，绝不判 StopDone。
	incompleteClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		sse := strings.Join([]string{
			`event: response.output_text.delta`,
			`data: {"type":"response.output_text.delta","delta":"partial text"}`,
			``,
			`event: response.incomplete`,
			`data: {"type":"response.incomplete","response":{"status":"incomplete"}}`,
			``,
		}, "\n")
		return fakeResponse(http.StatusOK, sse), nil
	})}
	incMsg, err := openai.NewOpenAIResponses(openai.OpenAIResponsesConfig{
		BaseURL: "https://api.openai.com/v1", APIKey: "tok", Model: "gpt-5.4", Route: llm.ProviderRouteChatGPTPlan, Client: incompleteClient,
		Retry: noRetry,
	}).StreamWithOptions(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}}, llm.StreamOptions{}, llm.StreamCallbacks{})
	var incFail llm.Failure
	if !errors.As(err, &incFail) || incFail.Kind != llm.FailureUpstream || incFail.Code != "response_incomplete" {
		t.Fatalf("无原因 response.incomplete 应归可重试 FailureUpstream(response_incomplete)，实际 err=%v", err)
	}
	if incMsg.StopReason != llm.StopError || incMsg.Text() != "partial text" {
		t.Fatalf("response.incomplete 应保留半截文本并标 StopError，实际 msg=%+v", incMsg)
	}

	// 6. 收到 response.completed 后立即停止读流，后续底层连接重置不得把成功回复翻转为失败。
	resetAfterDoneClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		sse := strings.Join([]string{
			`event: response.output_text.delta`,
			`data: {"type":"response.output_text.delta","delta":"all done"}`,
			``,
			`event: response.completed`,
			`data: {"type":"response.completed","response":{"status":"completed"}}`,
			``,
			``,
		}, "\n")
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       &failAfterBody{data: []byte(sse)},
		}, nil
	})}
	doneMsg, err := openai.NewOpenAIResponses(openai.OpenAIResponsesConfig{
		BaseURL: "https://api.openai.com/v1", APIKey: "tok", Model: "gpt-5.4", Route: llm.ProviderRouteChatGPTPlan, Client: resetAfterDoneClient,
		Retry: noRetry,
	}).StreamWithOptions(context.Background(), []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}}, llm.StreamOptions{}, llm.StreamCallbacks{})
	if err != nil || doneMsg.StopReason != llm.StopDone || doneMsg.Text() != "all done" {
		t.Fatalf("response.completed 后连接重置不应翻转成功态：msg=%+v err=%v", doneMsg, err)
	}
}
