// plugin_capext_ops_test.go 集成验证 shell 层的 AgentRegistry 模型单向合成、capext model.complete 直连 API 守卫以及 Force:true 强刷探测链路。
package shell

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/pluginops/capabilities"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/plugin/runtime/extproviders"
)

type stubCapextEngineInvoker struct {
	mu       sync.Mutex
	requests []pluginapi.EngineModelsRequest
	resp     pluginapi.EngineModelsResponse
	err      error
}

func (s *stubCapextEngineInvoker) ListEngineModels(_ context.Context, _ string, req pluginapi.EngineModelsRequest) (pluginapi.EngineModelsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, req)
	if s.err != nil {
		return pluginapi.EngineModelsResponse{}, s.err
	}
	return s.resp, nil
}

func (s *stubCapextEngineInvoker) StartEngineTurn(context.Context, string, pluginapi.EngineTurnRequest, func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
	return pluginapi.EngineTurnResult{}, nil
}

func (s *stubCapextEngineInvoker) SteerEngineTurn(context.Context, string, pluginapi.EngineTurnSteerRequest) (pluginapi.EngineTurnSteerResponse, error) {
	return pluginapi.EngineTurnSteerResponse{}, nil
}

func (s *stubCapextEngineInvoker) CancelEngineTurn(string, pluginapi.EngineTurnCancelBody) error {
	return nil
}

type stubDirectCompleteModel struct {
	label string
}

func (m stubDirectCompleteModel) Stream(_ context.Context, _ []llm.Message, _ func(string)) (llm.Message, error) {
	return llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.Content{{Type: "text", Text: "reply-from:" + m.label}},
	}, nil
}

func mustFindAgentID(t *testing.T, reg *extproviders.AgentRegistry, pluginID, engineID string) string {
	t.Helper()
	for _, ag := range reg.ListAgents() {
		if !ag.Builtin && ag.PluginID == pluginID && ag.EngineID == engineID {
			return ag.ID
		}
	}
	t.Fatalf("agent not found for plugin=%q engine=%q", pluginID, engineID)
	return ""
}

func TestCapextCompleteAndAgentRegistrySynthesisGuard(t *testing.T) {
	inv := &stubCapextEngineInvoker{
		resp: pluginapi.EngineModelsResponse{
			Models: []pluginapi.EngineModel{{
				ModelID:          "gpt-5.3-codex",
				Name:             "GPT-5.3 Codex",
				ContextWindow:    256000,
				MaxOutputTokens:  16384,
				SupportsThinking: true,
				SupportsTools:    true,
			}},
			Commands: []pluginapi.EngineSlashCommand{{Name: "review", Description: "Review diff"}},
		},
	}
	reg := extproviders.NewAgentRegistry(extproviders.AgentRegistryConfig{
		Invoker: inv,
		DataDir: t.TempDir(),
	})
	_, err := reg.SyncPlugin("com.plume.codex", extproviders.EnginePluginMeta{Version: "1.0.0"}, []pluginapi.EngineDecl{{
		ID:          "codex",
		DisplayName: "Codex CLI",
		Icon:        "codex",
		ModelMode:   pluginapi.EngineModelModeOwnModels,
		NativeTools: []string{"shell"},
		Capabilities: pluginapi.EngineCapabilities{
			MCPBridge:   true,
			SessionLock: true,
			CWDCommands: true,
		},
	}})
	if err != nil {
		t.Fatalf("SyncPlugin failed: %v", err)
	}

	a := &app{
		App: state.App{
			RT:      &state.Runtime{},
			Prefs:   state.DefaultPreferences(),
			DataDir: t.TempDir(),
		},
	}
	a.RT.BindDispatch(func(fn func()) { fn() })
	a.CurrentID = "sess-1"
	a.Sessions = []session.Summary{{ID: "sess-1", CWD: "/tmp/proj-codex"}}
	a.Providers = []llm.ProviderConfig{{
		ID:      "openai",
		Name:    "OpenAI",
		API:     llm.APIOpenAIResponses,
		BaseURL: "https://api.openai.com/v1",
		APIKey:  "sk-test",
		Enabled: true,
		Models:  []llm.ProviderModel{{ModelID: "gpt-5", Name: "GPT-5"}},
	}}
	a.Gateway = magpie.Gateway{
		Connected: true,
		Name:      "Magpie",
		API:       string(llm.APIAnthropicMessages),
		BaseURL:   "https://magpie.local/v1",
		APIKey:    "sk-magpie",
		Models:    []magpie.Model{{ID: "claude-sonnet", Name: "Claude Sonnet", Context: 200000}},
	}
	a.NewModel = func(_ magpie.Gateway, modelID string) agent.Model {
		return stubDirectCompleteModel{label: "magpie/" + modelID}
	}
	a.NewProviderModel = func(cm state.ComposerModel) agent.Model {
		return stubDirectCompleteModel{label: cm.Id}
	}

	codexAgentID := mustFindAgentID(t, reg, "com.plume.codex", "codex")
	codexModelID := codexAgentID + "/gpt-5.3-codex"

	var catVer uint64 = 1
	bridge, stopModels, ok := capabilities.BindAgentRegistryModels(a.RT, reg, func() uint64 { return catVer }, func() {
		setproviders.OnExternalEnginesChanged(&a.App, &a.settings.providers)
	})
	if !ok {
		t.Fatal("BindAgentRegistryModels failed")
	}
	t.Cleanup(stopModels)
	a.applyExternalEngineBridge(bridge)

	// 1. 强制探测（Force:true）穿透缓存、写入命令与模型并同步刷新 a.Models。
	probeAction := setproviders.NewExternalEngineProbeAction(&a.App, &a.settings.providers, "Codex CLI", func(ctx context.Context, cwd string) (int, error) {
		m, probeErr := reg.RefreshAgent(ctx, codexAgentID, cwd)
		return len(m), probeErr
	})
	doneCh := make(chan error, 1)
	probeAction(func(err error) { doneCh <- err })
	var probeErr error
	select {
	case probeErr = <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("Force probe timed out")
	}
	if probeErr != nil {
		t.Fatalf("Force probe failed: %v", probeErr)
	}
	inv.mu.Lock()
	reqs := append([]pluginapi.EngineModelsRequest(nil), inv.requests...)
	inv.mu.Unlock()
	if len(reqs) == 0 || !reqs[len(reqs)-1].Force || reqs[len(reqs)-1].CWD != "/tmp/proj-codex" {
		t.Fatalf("强刷探测必须携带 Force=true 与会话 CWD，实际请求：%#v", reqs)
	}
	if gotCmds := reg.SlashCommands(codexAgentID, "/tmp/proj-codex"); len(gotCmds) != 1 || gotCmds[0].Name != "review" {
		t.Fatalf("探测后应缓存该目录斜杠命令，实际：%#v", gotCmds)
	}

	// 2. 验证 a.Models 已单向合成直连 API + Magpie + AgentRegistry 外部模型。
	var hasDirect, hasMagpie, hasCodex bool
	for _, m := range a.Models {
		switch m.Id {
		case "openai/gpt-5":
			hasDirect = m.EngineMeta().CanDirectAPI()
		case "magpie/claude-sonnet":
			hasMagpie = m.EngineMeta().CanDirectAPI() && m.EngineModelMode == pluginapi.EngineModelModeHostModels
		case codexModelID:
			hasCodex = !m.EngineMeta().CanDirectAPI() && m.AgentID == codexAgentID && m.PluginID == "com.plume.codex" && m.EngineIcon == "codex"
		}
	}
	if !hasDirect || !hasMagpie || !hasCodex {
		t.Fatalf("合成模型集合不完整: direct=%v magpie=%v codex=%v models=%+v", hasDirect, hasMagpie, hasCodex, a.Models)
	}

	// 3. capabilities.Desktop.Complete 严格拒绝外部 CLI 引擎，仅放行 host_models 真 API 与 Magpie。
	userMsgs := []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}}
	ch := capabilities.NewDesktop(
		capabilities.NewBackend(capabilities.BackendDeps{RT: a.RT, DataDir: a.DataDir}),
		capabilities.DesktopDeps{
			App:               &a.App,
			ResolveTurnModel:  func(want string) (agent.Model, string) { return setproviders.ResolveTurnModel(&a.App, want) },
			RunTextCompletion: setproviders.RunTextCompletion,
		},
	)
	if _, err := ch.Complete(context.Background(), capext.ModelCompleteRequest{
		Model:    codexModelID,
		Messages: userMsgs,
	}); err == nil {
		t.Fatal("capextHost.Complete 不得对外部 CLI 引擎模型成功返回")
	}
	respDirect, err := ch.Complete(context.Background(), capext.ModelCompleteRequest{
		Model:    "openai/gpt-5",
		Messages: userMsgs,
	})
	if err != nil || respDirect.Model != "openai/gpt-5" || !strings.Contains(respDirect.Text, "reply-from:openai/gpt-5") {
		t.Fatalf("capextHost.Complete 应支持真 API 模型，got resp=%+v err=%v", respDirect, err)
	}
	respMagpie, err := ch.Complete(context.Background(), capext.ModelCompleteRequest{
		Model:    "magpie/claude-sonnet",
		Messages: userMsgs,
	})
	if err != nil || respMagpie.Model != "magpie/claude-sonnet" || !strings.Contains(respMagpie.Text, "reply-from:magpie/claude-sonnet") {
		t.Fatalf("capextHost.Complete 应支持 Magpie 模型，got resp=%+v err=%v", respMagpie, err)
	}

	// 4. 探测失败时真实错误直达 Toast 与 onDone 回调，绝不吞错。
	a.PendingToasts = nil
	inv.mu.Lock()
	inv.err = errors.New("codex cli auth expired")
	inv.mu.Unlock()
	probeAction(func(err error) { doneCh <- err })
	select {
	case probeErr = <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("Failed probe timed out")
	}
	if probeErr == nil || !strings.Contains(probeErr.Error(), "codex cli auth expired") {
		t.Fatalf("探测失败必须透传真实错误，实际 %v", probeErr)
	}
	if len(a.PendingToasts) == 0 || a.PendingToasts[0].Type != "error" || !strings.Contains(a.PendingToasts[0].Title, "codex cli auth expired") {
		t.Fatalf("探测失败必须展示错误 Toast，实际 %+v", a.PendingToasts)
	}
}

func TestBindPluginExtendedCapabilitiesEnrichesCatalogEnginesAndSurfacesErrors(t *testing.T) {
	dataDir := t.TempDir()
	pluginDir := filepath.Join(dataDir, "local-plugins", "com.plume.agy")
	if err := os.MkdirAll(filepath.Join(pluginDir, "dist"), 0o700); err != nil {
		t.Fatalf("mkdir local plugin dir: %v", err)
	}
	jsBytes := []byte("export default {};\n")
	if err := os.WriteFile(filepath.Join(pluginDir, "dist", "index.mjs"), jsBytes, 0o600); err != nil {
		t.Fatalf("write local plugin entry: %v", err)
	}
	sum := sha256.Sum256(jsBytes)
	rawManifest, err := json.Marshal(pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              "com.plume.agy",
		Version:         "1.0.0",
		DisplayName:     "AGY Plugin",
		Description:     "验证外部引擎目录聚合与强刷报错",
		API:             pluginapi.V2_0Range,
		Runtime:         pluginapi.RuntimeNode,
		Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
		Artifacts: map[string]pluginapi.Artifact{
			"any": {Path: "dist/index.mjs", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(jsBytes))},
		},
	})
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), rawManifest, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	pluginRT := pluginruntime.NewWithOptions(dataDir, func(fn func()) { fn() }, nil)
	t.Cleanup(func() { _ = pluginRT.Close(context.Background()) })
	if err := pluginRT.RefreshAndSync(context.Background()); err != nil {
		t.Fatalf("RefreshAndSync failed: %v", err)
	}

	_, err = pluginRT.AgentRegistry().SyncPlugin("com.plume.agy", extproviders.EnginePluginMeta{Version: "1.0.0"}, []pluginapi.EngineDecl{{
		ID:          "agy",
		DisplayName: "AGY CLI",
		ModelMode:   pluginapi.EngineModelModeOwnModels,
	}})
	if err != nil {
		t.Fatalf("SyncPlugin failed: %v", err)
	}

	a := newApp(dataDir, nil, state.DefaultPreferences(), func(fn func()) { fn() })
	t.Cleanup(a.close)
	a.pluginRT.Store(pluginRT)

	backend := capabilities.NewBackend(capabilities.BackendDeps{
		RT:       a.RT,
		PluginRT: pluginRT,
		DataDir:  dataDir,
	})
	desktop := capabilities.NewDesktop(backend, capabilities.DesktopDeps{App: &a.App})
	unreg, err := capabilities.Bind(capabilities.BindOptions{
		Backend: backend,
		Desktop: desktop,
		OnExternalEnginesBound: func(bridge capabilities.ExternalEngineBridge) error {
			a.applyExternalEngineBridge(bridge)
			return nil
		},
		OnExternalEnginesChanged: func() {
			setproviders.OnExternalEnginesChanged(&a.App, &a.settings.providers)
		},
	})
	if err != nil {
		t.Fatalf("capabilities.Bind failed: %v", err)
	}
	t.Cleanup(unreg)

	if gotDirect := a.actions.PluginEnginesFrom(pluginRT.AgentRegistry(), pluginRT.AgentRegistry().AgentsByPlugin()["com.plume.agy"], a.CurrentSessionCWD()); len(gotDirect) != 1 {
		t.Fatalf("期望 PluginEnginesFrom 返回 1 个引擎摘要，实际 %+v", gotDirect)
	}
	cat := a.actions.PluginCatalog(locales.In("zh-Hans"))
	var target *stateplugins.PluginOverview
	for i := range cat {
		if cat[i].ID == "com.plume.agy" {
			target = &cat[i]
			break
		}
	}
	if target == nil || len(target.Engines) != 1 {
		t.Fatalf("期望目录条目附带 1 个外部引擎摘要，实际 %+v", cat)
	}
	wantAgyID := mustFindAgentID(t, pluginRT.AgentRegistry(), "com.plume.agy", "agy")
	eng := target.Engines[0]
	if eng.AgentID != wantAgyID || eng.EngineID != "agy" || eng.DisplayName != "AGY CLI" || eng.Refresh == nil {
		t.Fatalf("外部引擎摘要字段异常：%+v", eng)
	}

	doneCh := make(chan error, 1)
	eng.Refresh(func(err error) { doneCh <- err })
	var doneErr error
	select {
	case doneErr = <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("Catalog engine refresh timed out")
	}
	if doneErr == nil {
		t.Fatal("未运行子进程时强刷探测应返回真实错误而非静默吞错")
	}
	if len(a.PendingToasts) == 0 || a.PendingToasts[0].Type != "error" {
		t.Fatalf("强刷探测失败应弹出 error Toast，实际 %+v", a.PendingToasts)
	}
}

func TestBuildCapextDepsInjectsSanitizedAuditLog(t *testing.T) {
	backend := capabilities.NewBackend(capabilities.BackendDeps{
		RT:      &state.Runtime{},
		DataDir: t.TempDir(),
	})
	deps, err := capabilities.BuildCapextDeps(capabilities.BindOptions{Backend: backend})
	if err != nil {
		t.Fatalf("capabilities.BuildCapextDeps failed: %v", err)
	}
	if deps.AuditLog == nil {
		t.Fatal("production capext.Deps.AuditLog must be non-nil")
	}
	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	entry := capext.AuditEntry{
		PluginID:   "com.vendor.audit",
		Capability: string(pluginapi.CapEngineList),
		Action:     "list",
		SessionID:  "sess-audit-1",
		TurnID:     "turn-1",
		OK:         true,
	}
	deps.AuditLog(entry)
	got := buf.String()
	want := capext.FormatAuditEntry(entry)
	if !strings.Contains(got, want) {
		t.Fatalf("AuditLog must emit sanitized FormatAuditEntry %q, got %q", want, got)
	}
}
