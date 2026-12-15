// engines_cwd_commands_test.go 验证 AgentRegistry.CommandsForCWD 按工作目录异步缓存、特性门控、负缓存退避与并发失效隔离。
package extproviders

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

type featureFakeInvoker struct {
	*fakeEngineInvoker
	mu       sync.Mutex
	features map[string]map[string]bool
	known    map[string]bool
}

func (f *featureFakeInvoker) PluginHasFeature(pluginID, feature string) (bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.known[pluginID] {
		return false, false
	}
	return f.features[pluginID][feature], true
}

func TestAgentRegistryCommandsForCWDAndInvalidation(t *testing.T) {
	var (
		mu      sync.Mutex
		reqCWDs []string
		notify  = make(chan string, 8)
	)
	inv := newFakeEngineInvoker()
	inv.listFn = func(_ context.Context, _ string, req pluginapi.EngineModelsRequest) (pluginapi.EngineModelsResponse, error) {
		mu.Lock()
		reqCWDs = append(reqCWDs, req.CWD)
		mu.Unlock()
		cmds := []pluginapi.EngineSlashCommand{{EngineID: "codex", Name: "global-cmd", Description: "global"}}
		if req.CWD == "/ws/proj-a" {
			cmds = append(cmds, pluginapi.EngineSlashCommand{EngineID: "codex", Name: "proj-a-skill", Description: "local"})
		}
		return pluginapi.EngineModelsResponse{
			Models:   []pluginapi.EngineModel{{EngineID: "codex", ModelID: "m1", Name: "M1"}},
			Commands: cmds,
		}, nil
	}

	hub := NewAgentRegistry(AgentRegistryConfig{Invoker: inv})
	hub.SetBaseContext(t.Context())
	hub.OnCWDCommandsChanged(func(pid string) {
		select {
		case notify <- pid:
		default:
		}
	})

	if _, err := hub.SyncPlugin("com.plumeai.codex", EnginePluginMeta{}, []pluginapi.EngineDecl{{
		ID:           "codex",
		DisplayName:  "Codex",
		Capabilities: pluginapi.EngineCapabilities{CWDCommands: true},
	}}); err != nil {
		t.Fatal(err)
	}
	_ = hub.AllEngineModels()

	provID := AgentID("com.plumeai.codex", "codex")
	initial := hub.SlashCommands(provID, "/ws/proj-a")
	if len(initial) != 1 || initial[0].Name != "global-cmd" {
		t.Fatalf("expected non-blocking global fallback on first miss, got %+v", initial)
	}

	select {
	case <-notify:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async cwd commands fetch")
	}

	cached := hub.SlashCommands(provID, "/ws/proj-a")
	if len(cached) != 2 || cached[1].Name != "proj-a-skill" {
		t.Fatalf("expected project-local command after async fetch, got %+v", cached)
	}

	hub.OnProviderChanged("com.plumeai.codex")
	// OnProviderChanged 会清空就绪态；重新加载就绪后再查 CWD 命令应重新拉取最新目录命令。
	_ = hub.AllEngineModels()
	_ = hub.SlashCommands(provID, "/ws/proj-a")
	select {
	case <-notify:
	case <-time.After(2 * time.Second):
		t.Fatal("expected cache invalidated after OnProviderChanged")
	}

	mu.Lock()
	sawProjA := 0
	for _, c := range reqCWDs {
		if c == "/ws/proj-a" {
			sawProjA++
		}
	}
	mu.Unlock()
	if sawProjA < 2 {
		t.Fatalf("expected >=2 engine.models calls with cwd=/ws/proj-a, got %v", reqCWDs)
	}
}

func TestAgentRegistryCommandsForCWDLegacyGateNegativeCacheAndABAGuard(t *testing.T) {
	// 1. 旧版插件握手已知不支持 engine.ext.v1：零 CWD RPC。
	var legacyCWDCalls atomic.Int32
	base := newFakeEngineInvoker()
	base.listFn = func(_ context.Context, _ string, req pluginapi.EngineModelsRequest) (pluginapi.EngineModelsResponse, error) {
		if req.CWD != "" {
			legacyCWDCalls.Add(1)
		}
		return pluginapi.EngineModelsResponse{
			Models:   []pluginapi.EngineModel{{EngineID: "codex", ModelID: "m1", Name: "M1"}},
			Commands: []pluginapi.EngineSlashCommand{{EngineID: "codex", Name: "global"}},
		}, nil
	}
	fInv := &featureFakeInvoker{
		fakeEngineInvoker: base,
		features:          map[string]map[string]bool{"legacy.plug": {}},
		known:             map[string]bool{"legacy.plug": true},
	}
	hub := NewAgentRegistry(AgentRegistryConfig{Invoker: fInv})
	_, _ = hub.SyncPlugin("legacy.plug", EnginePluginMeta{}, []pluginapi.EngineDecl{{
		ID:           "codex",
		DisplayName:  "Codex",
		Capabilities: pluginapi.EngineCapabilities{CWDCommands: true},
	}})
	_ = hub.AllEngineModels()
	provID := AgentID("legacy.plug", "codex")
	for range 5 {
		got := hub.SlashCommands(provID, "/ws/p1")
		if len(got) != 1 || got[0].Name != "global" {
			t.Fatalf("expected global fallback, got %+v", got)
		}
	}
	if legacyCWDCalls.Load() != 0 {
		t.Fatalf("known legacy plugin must receive 0 cwd RPCs, got %d", legacyCWDCalls.Load())
	}

	// 2. 未知特性插件首次返回 CodeInvalidArgument（unknown field cwd）：写入负缓存停止后续 RPC 风暴。
	var invalidCalls atomic.Int32
	invDone := make(chan struct{}, 2)
	inv2 := newFakeEngineInvoker()
	inv2.listFn = func(_ context.Context, _ string, req pluginapi.EngineModelsRequest) (pluginapi.EngineModelsResponse, error) {
		if req.CWD != "" {
			invalidCalls.Add(1)
			select {
			case invDone <- struct{}{}:
			default:
			}
			return pluginapi.EngineModelsResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, `engine.models: unknown field "cwd"`)
		}
		return pluginapi.EngineModelsResponse{
			Models:   []pluginapi.EngineModel{{EngineID: "codex", ModelID: "m1", Name: "M1"}},
			Commands: []pluginapi.EngineSlashCommand{{EngineID: "codex", Name: "global"}},
		}, nil
	}
	hub2 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv2})
	_, _ = hub2.SyncPlugin("old.plug", EnginePluginMeta{}, []pluginapi.EngineDecl{{
		ID:           "codex",
		DisplayName:  "Codex",
		Capabilities: pluginapi.EngineCapabilities{CWDCommands: true},
	}})
	_ = hub2.AllEngineModels()
	prov2 := AgentID("old.plug", "codex")
	_ = hub2.SlashCommands(prov2, "/ws/p2")
	<-invDone
	// 等待 goroutine 落入负缓存。
	deadline := time.After(time.Second)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		hub2.cwdCache.mu.Lock()
		marked := hub2.cwdCache.unsupported[prov2] && !hub2.cwdCache.inflight[prov2+"\x00/ws/p2"]
		hub2.cwdCache.mu.Unlock()
		if marked {
			break
		}
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatal("timed out waiting for unsupported cwd negative cache")
		}
	}
	for range 10 {
		_ = hub2.SlashCommands(prov2, "/ws/p2")
	}
	if invalidCalls.Load() != 1 {
		t.Fatalf("CodeInvalidArgument must stop retries after 1 attempt, got %d", invalidCalls.Load())
	}

	// 3. 在途请求期间触发 OnProviderChanged：世代号拦截陈旧结果回写，且不误伤其他插件。
	inFlightEntered := make(chan struct{}, 1)
	releaseInFlight := make(chan struct{})
	inv3 := newFakeEngineInvoker()
	inv3.listFn = func(_ context.Context, pid string, req pluginapi.EngineModelsRequest) (pluginapi.EngineModelsResponse, error) {
		if pid == "plug.a" && req.CWD == "/ws/aba" {
			select {
			case inFlightEntered <- struct{}{}:
			default:
			}
			<-releaseInFlight
			return pluginapi.EngineModelsResponse{
				Models:   []pluginapi.EngineModel{{EngineID: "codex", ModelID: "m1", Name: "M1"}},
				Commands: []pluginapi.EngineSlashCommand{{EngineID: "codex", Name: "stale-skill"}},
			}, nil
		}
		if req.CWD == "/ws/err" {
			return pluginapi.EngineModelsResponse{}, errors.New("transient rpc timeout")
		}
		return pluginapi.EngineModelsResponse{
			Models:   []pluginapi.EngineModel{{EngineID: "codex", ModelID: "m1", Name: "M1"}},
			Commands: []pluginapi.EngineSlashCommand{{EngineID: "codex", Name: "fresh"}},
		}, nil
	}
	hub3 := NewAgentRegistry(AgentRegistryConfig{Invoker: inv3})
	_, _ = hub3.SyncPlugin("plug.a", EnginePluginMeta{}, []pluginapi.EngineDecl{{
		ID:           "codex",
		DisplayName:  "A",
		Capabilities: pluginapi.EngineCapabilities{CWDCommands: true},
	}})
	_, _ = hub3.SyncPlugin("plug.b", EnginePluginMeta{}, []pluginapi.EngineDecl{{
		ID:           "codex",
		DisplayName:  "B",
		Capabilities: pluginapi.EngineCapabilities{CWDCommands: true},
	}})
	_ = hub3.AllEngineModels()
	provA := AgentID("plug.a", "codex")
	provB := AgentID("plug.b", "codex")
	bReady := make(chan struct{}, 2)
	hub3.OnCWDCommandsChanged(func(pid string) {
		if pid == "plug.b" {
			select {
			case bReady <- struct{}{}:
			default:
			}
		}
	})
	_ = hub3.SlashCommands(provB, "/ws/keep-b")
	select {
	case <-bReady:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for plug.b cwd cache")
	}

	_ = hub3.SlashCommands(provA, "/ws/aba")
	<-inFlightEntered
	hub3.OnProviderChanged("plug.a")
	close(releaseInFlight)
	deadline2 := time.After(time.Second)
	tick2 := time.NewTicker(5 * time.Millisecond)
	defer tick2.Stop()
	for {
		hub3.cwdCache.mu.Lock()
		done := !hub3.cwdCache.inflight[provA+"\x00/ws/aba"]
		hub3.cwdCache.mu.Unlock()
		if done {
			break
		}
		select {
		case <-tick2.C:
		case <-deadline2:
			t.Fatal("timed out waiting for stale in-flight cwd fetch to settle")
		}
	}
	hub3.cwdCache.mu.Lock()
	_, hasStaleA := hub3.cwdCache.entries[provA+"\x00/ws/aba"]
	_, hasKeptB := hub3.cwdCache.entries[provB+"\x00/ws/keep-b"]
	hub3.cwdCache.mu.Unlock()
	if hasStaleA {
		t.Fatal("in-flight fetch started before OnProviderChanged must not write stale entry")
	}
	if !hasKeptB {
		t.Fatal("OnProviderChanged(plug.a) must not wipe plug.b cwd cache")
	}

	// RemovePlugin 必须清理对应插件缓存。
	_, _ = hub3.RemovePlugin("plug.b")
	hub3.cwdCache.mu.Lock()
	_, hasAfterRemoveB := hub3.cwdCache.entries[provB+"\x00/ws/keep-b"]
	hub3.cwdCache.mu.Unlock()
	if hasAfterRemoveB {
		t.Fatal("RemovePlugin must clear cwd cache for removed plugin")
	}
}

func TestAgentRegistrySlashCommandsGatedByCapabilityAndReadiness(t *testing.T) {
	var cwdCalls atomic.Int32
	inv := newFakeEngineInvoker()
	inv.listFn = func(_ context.Context, _ string, req pluginapi.EngineModelsRequest) (pluginapi.EngineModelsResponse, error) {
		if req.CWD != "" {
			cwdCalls.Add(1)
			return pluginapi.EngineModelsResponse{
				Commands: []pluginapi.EngineSlashCommand{{EngineID: req.EngineID, Name: "cwd-only"}},
			}, nil
		}
		if req.EngineID == "broken" {
			return pluginapi.EngineModelsResponse{}, errors.New("cli not installed")
		}
		return pluginapi.EngineModelsResponse{
			Models: []pluginapi.EngineModel{
				{EngineID: "no-cwd", ModelID: "m-no-cwd", Name: "NoCWD"},
			},
			Commands: []pluginapi.EngineSlashCommand{
				{EngineID: "no-cwd", Name: "global-help", Description: "cached global"},
			},
		}, nil
	}

	hub := NewAgentRegistry(AgentRegistryConfig{Invoker: inv})
	hub.SetBaseContext(t.Context())
	_, err := hub.SyncPlugin("com.plumeai.acp", EnginePluginMeta{}, []pluginapi.EngineDecl{
		{ID: "no-cwd", DisplayName: "NoCWD", Capabilities: pluginapi.EngineCapabilities{CWDCommands: false}},
		{ID: "idle-cwd", DisplayName: "IdleCWD", Capabilities: pluginapi.EngineCapabilities{CWDCommands: true}},
		{ID: "broken", DisplayName: "BrokenCWD", Capabilities: pluginapi.EngineCapabilities{CWDCommands: true}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 声明 CWDCommands=false 的已就绪引擎：仅返回全局缓存命令，绝不发 ListEngineModels(CWD) RPC。
	noCWDID := AgentID("com.plumeai.acp", "no-cwd")
	_, _ = hub.RefreshAgent(context.Background(), noCWDID, "")
	for range 5 {
		got := hub.SlashCommands(noCWDID, "/ws/project")
		if len(got) != 1 || got[0].Name != "global-help" {
			t.Fatalf("CWDCommands=false 应直接返回全局缓存命令，got=%+v", got)
		}
	}

	// 2. 未就绪（idle）与失败（error）引擎即使声明 CWDCommands=true，也不得触发后台自动 CWD 探测。
	idleID := AgentID("com.plumeai.acp", "idle-cwd")
	brokenID := AgentID("com.plumeai.acp", "broken")
	_, _ = hub.RefreshAgent(context.Background(), brokenID, "")
	for range 5 {
		if got := hub.SlashCommands(idleID, "/ws/project"); len(got) != 0 {
			t.Fatalf("未就绪 idle 引擎不应触发 CWD 探测或编造命令，got=%+v", got)
		}
		if got := hub.SlashCommands(brokenID, "/ws/project"); len(got) != 0 {
			t.Fatalf("错误态 error 引擎不应触发 CWD 探测，got=%+v", got)
		}
	}

	hub.cwdCache.mu.Lock()
	inflightCount := len(hub.cwdCache.inflight)
	hub.cwdCache.mu.Unlock()
	if cwdCalls.Load() != 0 || inflightCount != 0 {
		t.Fatalf("门控拒绝路径不得发起任何 CWD RPC：calls=%d inflight=%d", cwdCalls.Load(), inflightCount)
	}

	// 3. 验证 AgentInfo.CommandLookupCWD 仅在 Ready && CWDCommands 时放行工作目录。
	if got := (AgentInfo{Status: AgentStatusReady, Capabilities: pluginapi.EngineCapabilities{CWDCommands: true}}).CommandLookupCWD("/ws/p"); got != "/ws/p" {
		t.Fatalf("Ready+CWDCommands 应返回原目录，got=%q", got)
	}
	if got := (AgentInfo{Status: AgentStatusIdle, Capabilities: pluginapi.EngineCapabilities{CWDCommands: true}}).CommandLookupCWD("/ws/p"); got != "" {
		t.Fatalf("Idle 引擎 CommandLookupCWD 应返回空串，got=%q", got)
	}
	if got := (AgentInfo{Status: AgentStatusReady, Capabilities: pluginapi.EngineCapabilities{CWDCommands: false}}).CommandLookupCWD("/ws/p"); got != "" {
		t.Fatalf("不支持 CWDCommands 时 CommandLookupCWD 应返回空串，got=%q", got)
	}
}
