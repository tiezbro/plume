// providers_actions_test.go 验证共享 providers.Host 持有 activeTests 后的连接探测取消、清理防旧结果回填及 LifeCtx 级联中止。
package providers_test

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/core/llm"
)

func newProbeTestApp(t *testing.T, lifeCtx context.Context, transport http.RoundTripper) (*state.App, *setproviders.Host, func(), <-chan struct{}) {
	t.Helper()
	var mu sync.Mutex
	var pending []func()
	dispatched := make(chan struct{}, 16)
	drain := func() {
		for {
			mu.Lock()
			if len(pending) == 0 {
				mu.Unlock()
				return
			}
			batch := pending
			pending = nil
			mu.Unlock()
			for _, fn := range batch {
				fn()
			}
		}
	}
	rt := &state.Runtime{LifeCtx: lifeCtx}
	rt.BindDispatch(func(fn func()) {
		mu.Lock()
		pending = append(pending, fn)
		mu.Unlock()
		select {
		case dispatched <- struct{}{}:
		default:
		}
	})
	a := &state.App{
		DataDir: t.TempDir(),
		RT:      rt,
		Prefs:   state.DefaultPreferences(),
		Providers: []llm.ProviderConfig{{
			ID:      "prov-1",
			Name:    "OpenAI",
			API:     llm.APIOpenAIChat,
			BaseURL: "https://api.example.com/v1",
			APIKey:  "sk-test",
			Enabled: true,
			Models:  []llm.ProviderModel{{ModelID: "gpt-5", Name: "GPT-5", ContextWindow: 128000}},
		}},
		ProviderHTTPClient: &http.Client{Transport: transport},
	}
	return a, &setproviders.Host{}, drain, dispatched
}

func TestProviderTestSharedHostCancelAndClearPreventStaleWriteback(t *testing.T) {
	started := make(chan string, 4)
	canceled := make(chan string, 4)
	a, host, drain, dispatched := newProbeTestApp(t, context.Background(), roundTripFunc(func(r *http.Request) (*http.Response, error) {
		started <- r.URL.Path
		<-r.Context().Done()
		canceled <- r.URL.Path
		return nil, r.Context().Err()
	}))

	// 1. 同一 Host 下启动并取消，底层请求立即中止，旧回调经 seq 校验丢弃、不回填结果也不弹 Toast。
	setproviders.RunProviderTest(a, host, "prov-1", "")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("供应商探测请求未启动")
	}
	setproviders.CancelProviderTest(a, host, "prov-1", "")
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("取消后底层请求未中止")
	}
	select {
	case <-dispatched:
	case <-time.After(2 * time.Second):
		t.Fatal("等待取消后旧探测回调入队超时")
	}
	drain()
	if a.Settings.SettingsModels.TestingProviders["prov-1"] {
		t.Fatal("取消后 TestingProviders 应清空")
	}
	if _, ok := a.Settings.SettingsModels.ProviderTestResults["prov-1"]; ok {
		t.Fatal("取消后的旧回调不得写入 ProviderTestResults")
	}
	if len(a.PendingToasts) != 0 {
		t.Fatalf("取消探测不应弹出 Toast，实际=%+v", a.PendingToasts)
	}

	// 2. 同时存在供应商探测与单模型探测时，ClearProviderTestResult 经同一 Host 一并中止并清理结果。
	a.Settings.SettingsModels.ProviderTestResults = map[string]llm.ProviderTestResult{"prov-1": {OK: true}}
	a.Settings.SettingsModels.ModelTestResults = map[string]llm.ProviderTestResult{"prov-1/gpt-5": {OK: true}}
	setproviders.RunProviderTest(a, host, "prov-1", "")
	setproviders.RunProviderTest(a, host, "prov-1", "gpt-5")
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatalf("第 %d 个探测请求未启动", i+1)
		}
	}
	setproviders.ClearProviderTestResult(a, host, "prov-1")
	for i := 0; i < 2; i++ {
		select {
		case <-canceled:
		case <-time.After(2 * time.Second):
			t.Fatalf("ClearProviderTestResult 未中止第 %d 个进行中探测", i+1)
		}
	}
	for i := 0; i < 2; i++ {
		select {
		case <-dispatched:
		case <-time.After(2 * time.Second):
			t.Fatalf("等待第 %d 个清理后旧回调入队超时", i+1)
		}
	}
	drain()
	if len(a.Settings.SettingsModels.ProviderTestResults) != 0 || len(a.Settings.SettingsModels.ModelTestResults) != 0 {
		t.Fatalf("清理后测试结果应为空：prov=%+v model=%+v", a.Settings.SettingsModels.ProviderTestResults, a.Settings.SettingsModels.ModelTestResults)
	}
	if len(a.PendingToasts) != 0 {
		t.Fatalf("清理探测不应弹出 Toast，实际=%+v", a.PendingToasts)
	}
}

func TestProviderTestCancelsAutomaticallyOnLifeCtxCancel(t *testing.T) {
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	defer lifeCancel()

	started := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	a, host, drain, _ := newProbeTestApp(t, lifeCtx, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		started <- struct{}{}
		<-r.Context().Done()
		canceled <- struct{}{}
		return nil, r.Context().Err()
	}))

	setproviders.RunProviderTest(a, host, "prov-1", "")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("探测请求未启动")
	}

	lifeCancel()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("LifeCtx 取消后未自动中止进行中的探测请求")
	}
	drain()
	if _, ok := a.Settings.SettingsModels.ProviderTestResults["prov-1"]; ok {
		t.Fatal("LifeCtx 退出取消不应回填 ProviderTestResults")
	}
	if len(a.PendingToasts) != 0 {
		t.Fatalf("LifeCtx 退出取消不应弹出 Toast，实际=%+v", a.PendingToasts)
	}
}
