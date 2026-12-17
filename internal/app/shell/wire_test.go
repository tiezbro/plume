// wire_test.go 验证 newApp 装配的控制器、全部垂直业务域 Host、OverlayBuilders 与 turnhost.Host 零空函数槽。
package shell

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/pluginops/actions"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	turnengine "plume/internal/plugin/engine"
	"plume/internal/plugin/runtime/extproviders"
)

func collectUnwiredHostFields(label string, v reflect.Value, seen map[uintptr]bool) (int, []string) {
	typ := v.Type()
	checked := 0
	var errs []string
	for i := 0; i < v.NumField(); i++ {
		sf := typ.Field(i)
		if !sf.IsExported() {
			continue
		}
		f := v.Field(i)
		fieldName := sf.Name
		switch f.Kind() {
		case reflect.Func:
			checked++
			if f.IsNil() {
				errs = append(errs, fmt.Sprintf("%s.%s 未在 wireHosts() 中绑定", label, fieldName))
			}
		case reflect.Interface:
			checked++
			if f.IsNil() {
				errs = append(errs, fmt.Sprintf("%s.%s 接口为 nil（未在 wireHosts() 中装配）", label, fieldName))
				continue
			}
			elem := f.Elem()
			switch elem.Kind() {
			case reflect.Ptr, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
				if elem.IsNil() {
					errs = append(errs, fmt.Sprintf("%s.%s 接口持有 typed nil (%s)", label, fieldName, elem.Type()))
				}
			}
		case reflect.Struct:
			if !sf.Anonymous {
				continue
			}
			checked++
			subChecked, subErrs := collectUnwiredHostFields(label+"."+fieldName, f, seen)
			if subChecked == 0 {
				errs = append(errs, fmt.Sprintf("未检测到任何 %s.%s 函数、接口或嵌套 Host 字段", label, fieldName))
			}
			errs = append(errs, subErrs...)
		case reflect.Ptr:
			if f.Type().Elem().Kind() != reflect.Struct {
				continue
			}
			checked++
			if f.IsNil() {
				errs = append(errs, fmt.Sprintf("%s.%s 嵌套 Host 指针为 nil（未在 wireHosts() 中装配）", label, fieldName))
				continue
			}
			elemType := f.Type().Elem()
			hasExported := false
			for j := 0; j < elemType.NumField(); j++ {
				if elemType.Field(j).IsExported() {
					hasExported = true
					break
				}
			}
			if !hasExported {
				continue
			}
			ptr := f.Pointer()
			if !seen[ptr] {
				seen[ptr] = true
				subChecked, subErrs := collectUnwiredHostFields(label+"."+fieldName, f.Elem(), seen)
				if subChecked == 0 {
					errs = append(errs, fmt.Sprintf("未检测到任何 %s.%s 函数、接口或嵌套 Host 字段", label, fieldName))
				}
				errs = append(errs, subErrs...)
			}
		}
	}
	return checked, errs
}

func assertAllHostFieldsWired(t *testing.T, label string, v reflect.Value, seen map[uintptr]bool) {
	t.Helper()
	checked, errs := collectUnwiredHostFields(label, v, seen)
	if checked == 0 {
		t.Fatalf("未检测到任何 %s 函数、接口或嵌套 Host 字段", label)
	}
	for _, msg := range errs {
		t.Error(msg)
	}
}

func assertAllFuncFieldsWired(t *testing.T, label string, v reflect.Value) {
	t.Helper()
	assertAllHostFieldsWired(t, label, v, map[uintptr]bool{})
}

// TestWiringCompleteOnNewApp 断言 newApp 返回后控制器、全部 26 个域 Host（含插件槽位）、OverlayBuilders 与 turnhost.Host 全部函数槽均非 nil。
func TestWiringCompleteOnNewApp(t *testing.T) {
	a := newApp(t.TempDir(), nil, state.DefaultPreferences(), nil)
	t.Cleanup(a.close)

	if a.sessions == nil || a.turns == nil || a.stage == nil {
		t.Fatalf("期望 newApp 初始化 sessions/turns/stage 控制器：sessions=%v turns=%v stage=%v", a.sessions != nil, a.turns != nil, a.stage != nil)
	}
	assertAllFuncFieldsWired(t, "overlays.OverlayBuilders", reflect.ValueOf(a.overlayBuilders))
	assertAllFuncFieldsWired(t, "settings.providers.Host", reflect.ValueOf(a.settings.providers))
	assertAllFuncFieldsWired(t, "settings.models.Host", reflect.ValueOf(a.settings.models))
	assertAllFuncFieldsWired(t, "settings.appearance.Host", reflect.ValueOf(a.settings.appearance))
	assertAllFuncFieldsWired(t, "settings.storage.Host", reflect.ValueOf(a.settings.storage))
	assertAllFuncFieldsWired(t, "settings.dialog.Host", reflect.ValueOf(a.settings.dialog))
	assertAllFuncFieldsWired(t, "panel.files.Host", reflect.ValueOf(a.panels.files))
	assertAllFuncFieldsWired(t, "panel.preview.Host", reflect.ValueOf(a.panels.preview))
	assertAllFuncFieldsWired(t, "panel.git.Host", reflect.ValueOf(a.panels.git))
	assertAllFuncFieldsWired(t, "panel.plan.Host", reflect.ValueOf(a.panels.plan))
	assertAllFuncFieldsWired(t, "panel.terminal.Host", reflect.ValueOf(a.panels.terminal))
	assertAllFuncFieldsWired(t, "appearancehost.Host", reflect.ValueOf(a.appearanceHost))
	assertAllFuncFieldsWired(t, "panel.frame.Host", reflect.ValueOf(a.panels.frame))
	assertAllFuncFieldsWired(t, "sidebar.sessions.Host", reflect.ValueOf(a.sidebar.sessions))
	assertAllFuncFieldsWired(t, "sidebar.projects.Host", reflect.ValueOf(a.sidebar.projects))
	assertAllFuncFieldsWired(t, "sidebar.rail.Host", reflect.ValueOf(a.sidebar.rail))
	assertAllFuncFieldsWired(t, "desktop.annotate.Host", reflect.ValueOf(a.desktop.annotate))
	assertAllFuncFieldsWired(t, "desktop.updater.Host", reflect.ValueOf(a.desktop.updater))
	assertAllFuncFieldsWired(t, "desktop.bridge.Host", reflect.ValueOf(a.desktop.bridge))
	assertAllFuncFieldsWired(t, "desktop.overlays.Host", reflect.ValueOf(a.desktop.overlays))
	assertAllFuncFieldsWired(t, "desktop.stage.Host", reflect.ValueOf(a.desktop.stage))
	assertAllFuncFieldsWired(t, "desktop.windows.Host", reflect.ValueOf(a.desktop.windows))
	assertAllFuncFieldsWired(t, "chat.filelink.Host", reflect.ValueOf(a.chat.filelink))
	assertAllFuncFieldsWired(t, "chat.modelmenu.Host", reflect.ValueOf(a.chat.modelmenu))
	assertAllFuncFieldsWired(t, "chat.markdown.Host", reflect.ValueOf(a.chat.markdown))
	assertAllFuncFieldsWired(t, "chat.cards.Host", reflect.ValueOf(a.chat.cards))
	assertAllFuncFieldsWired(t, "chat.tools.Host", reflect.ValueOf(a.chat.tools))
	assertAllFuncFieldsWired(t, "chat.running.Host", reflect.ValueOf(a.chat.running))
	assertAllFuncFieldsWired(t, "chat.composer.Host", reflect.ValueOf(a.chat.composer))
	assertAllFuncFieldsWired(t, "chat.transcript.Host", reflect.ValueOf(a.chat.transcript))
	assertAllFuncFieldsWired(t, "turnhost.Host", reflect.ValueOf(a.turnHost))

	if a.sessions.PublishLifecycleHook == nil || a.sessions.PublishObservation == nil || a.turns.OnTurnStarted == nil ||
		a.turns.OnTurnFinished == nil || a.turns.OnSessionOpened == nil ||
		a.turns.HasPluginSlashCommand == nil || a.turns.ExecutePluginSlashCommand == nil ||
		a.turns.HasPluginDollarCommand == nil || a.turns.ExecutePluginDollarCommand == nil ||
		a.turns.AdoptDraftPanel == nil || a.turns.SnapshotWorkspacePanelState == nil ||
		a.turns.SnapshotBrowserPanelContext == nil || a.turns.NotifyPopoutWindows == nil {
		t.Fatalf("newApp 必须装配 sessions/turns 全部生命周期、命令与面板上下文回调: adoptDraft=%v panelSnap=%v browserSnap=%v popout=%v",
			a.turns.AdoptDraftPanel != nil, a.turns.SnapshotWorkspacePanelState != nil,
			a.turns.SnapshotBrowserPanelContext != nil, a.turns.NotifyPopoutWindows != nil)
	}

	if a.Host.ReadClipboardImage == nil || a.Host.ReadClipboardFiles == nil ||
		a.Host.WriteClipboardText == nil || a.Host.WriteClipboardImage == nil {
		t.Fatalf("newApp 必须装配全部剪贴板宿主桥接：readImg=%v readFiles=%v writeText=%v writeImg=%v",
			a.Host.ReadClipboardImage != nil, a.Host.ReadClipboardFiles != nil,
			a.Host.WriteClipboardText != nil, a.Host.WriteClipboardImage != nil)
	}
}

func TestNewAppMigratesLegacySplitViewPref(t *testing.T) {
	pref := state.DefaultPreferences()
	pref.SetPluginEnabled("plume.split-view", false)
	pref.SetPluginEnabled("plume.side-chat", false)

	a := newApp(t.TempDir(), nil, pref, nil)
	t.Cleanup(a.close)

	if a.Prefs.IsSplitViewEnabled() {
		t.Fatal("newApp 应将历史 plugins[\"plume.split-view\"].enabled=false 迁移为内建分屏关闭")
	}
	if _, exists := a.Prefs.Plugins["plume.split-view"]; exists {
		t.Fatal("newApp 迁移后应移除旧 plume.split-view 插件偏好键")
	}
	if a.Prefs.PluginEnabled("plume.side-chat", true) {
		t.Fatal("迁移分屏偏好不应破坏其他插件偏好")
	}
	if a.Host.ExtraSessionVisible != nil {
		t.Fatal("分屏被迁移为关闭态时不应挂载分屏额外可见性钩子")
	}
}

type fakePluginEngineBackend struct {
	lastPluginID     string
	lastInput        pluginapi.EngineTurnRequest
	clearedIDs       []string
	clearedPluginIDs []string
	deletedMCPIDs    []string
	boundMCP         bool
	unboundMCP       bool
	emitEvents       []pluginapi.EngineTurnEvent
	turnRes          *pluginapi.EngineTurnResult
}

func (f *fakePluginEngineBackend) ResolveEngineProvider(agentID string) (string, string, bool) {
	return "plug." + agentID, "eng." + agentID, true
}
func (f *fakePluginEngineBackend) BindTurnToolContext(string, string, string, uint64, *agent.ToolContext) {
}
func (f *fakePluginEngineBackend) UnbindTurnToolContext(string) {}
func (f *fakePluginEngineBackend) RunEngineTurn(_ context.Context, pid string, in pluginapi.EngineTurnRequest, onEv func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
	f.lastPluginID = pid
	f.lastInput = in
	for _, ev := range f.emitEvents {
		if onEv != nil {
			onEv(ev)
		}
	}
	if f.turnRes != nil {
		return *f.turnRes, nil
	}
	return pluginapi.EngineTurnResult{StopReason: "done", Text: "forwarded"}, nil
}
func (f *fakePluginEngineBackend) SteerEngineTurn(context.Context, string, pluginapi.EngineTurnSteerRequest) (bool, string, error) {
	return true, "ok", nil
}
func (f *fakePluginEngineBackend) CancelEngineTurn(string, string, string, string) error { return nil }
func (f *fakePluginEngineBackend) BindTurnMCPBridge(string, string, string, uint64, bool, bool, bool, []string, *agent.ToolContext) (pluginapi.EngineMCPServer, bool, error) {
	f.boundMCP = true
	return pluginapi.EngineMCPServer{Name: "host", URL: "http://127.0.0.1:1234/mcp"}, true, nil
}
func (f *fakePluginEngineBackend) UnbindTurnMCPBridge(string, string) { f.unboundMCP = true }
func (f *fakePluginEngineBackend) DeleteSessionMCPBridge(sid string) {
	f.deletedMCPIDs = append(f.deletedMCPIDs, sid)
}
func (f *fakePluginEngineBackend) ClearPluginSessionStore(_ context.Context, sid string) error {
	f.clearedIDs = append(f.clearedIDs, sid)
	return nil
}
func (f *fakePluginEngineBackend) ClearPluginSessionStoreForPlugin(_ context.Context, pid, sid string) error {
	f.clearedPluginIDs = append(f.clearedPluginIDs, pid+":"+sid)
	return nil
}
func (f *fakePluginEngineBackend) InstanceGen(string) uint64                  { return 7 }
func (f *fakePluginEngineBackend) AgentRegistry() *extproviders.AgentRegistry { return nil }

func TestPluginEngineRunnerAndSlashCommandsWiring(t *testing.T) {
	backend := &fakePluginEngineBackend{
		emitEvents: []pluginapi.EngineTurnEvent{
			{
				Kind: "tool_done", ToolCallID: "c1", ToolName: "edit", ToolOutput: "ok",
				DiffPath: "a.go", DiffOld: "old", DiffNew: "new",
				PreImageState: pluginapi.EngineFilePreImagePresent,
			},
			{Kind: "context_estimate", UsedTokens: 1024, WindowTokens: 1048576},
		},
	}
	var runner turnengine.Runner = turnengine.NewRuntimeRunnerFromBackend(backend)
	resetter, ok := runner.(turnengine.SessionResetter)
	if !ok {
		t.Fatal("pluginEngineRunner 必须实现 turnengine.SessionResetter")
	}
	mcpBridge, ok := runner.(turnengine.MCPBridge)
	if !ok {
		t.Fatal("pluginEngineRunner 必须实现 turnengine.MCPBridge")
	}

	var gotEvents []pluginapi.EngineTurnEvent
	res, err := runner.RunEngineTurn(context.Background(), "demo.plug", pluginapi.EngineTurnRequest{
		TurnID: "t1", SessionID: "s1", EngineID: "e1", ModelID: "m1",
		Text: "/compact", Action: "compact", ResetSession: true, SystemPromptAppend: "sys", Briefing: "brief",
		Attachments: []pluginapi.MediaRef{{URI: "/tmp/a.png", MediaURI: "media://_session/a.png"}},
		MCPServers:  []pluginapi.EngineMCPServer{{Name: "host", URL: "http://127.0.0.1:9999"}},
	}, func(ev pluginapi.EngineTurnEvent) {
		gotEvents = append(gotEvents, ev)
	})
	if err != nil || res.Text != "forwarded" {
		t.Fatalf("RunEngineTurn 转发失败: res=%+v err=%v", res, err)
	}
	if backend.lastPluginID != "demo.plug" || backend.lastInput.Action != "compact" || !backend.lastInput.ResetSession {
		t.Fatalf("Action 或 ResetSession 未正确透传: pid=%q in=%+v", backend.lastPluginID, backend.lastInput)
	}
	if backend.lastInput.SystemPromptAppend != "sys" || backend.lastInput.Briefing != "brief" || len(backend.lastInput.Attachments) != 1 || len(backend.lastInput.MCPServers) != 1 {
		t.Fatalf("侧边会话扩展上下文未保留: in=%+v", backend.lastInput)
	}
	if len(gotEvents) != 2 || gotEvents[0].DiffPath != "a.go" || gotEvents[0].PreImageState != pluginapi.EngineFilePreImagePresent || gotEvents[1].WindowTokens != 1048576 {
		t.Fatalf("事件回调未完整透传 Diff、PreImageState 与 WindowTokens: %+v", gotEvents)
	}

	if err := resetter.ClearPluginSessionStore(context.Background(), "s1"); err != nil {
		t.Fatalf("ClearPluginSessionStore 失败: %v", err)
	}
	if len(backend.clearedIDs) != 1 || backend.clearedIDs[0] != "s1" {
		t.Fatalf("ClearPluginSessionStore 未转发 sessionID: %v", backend.clearedIDs)
	}
	if srv, ok, err := mcpBridge.BindTurnMCPBridge("s1", "t1", "demo.plug", 7, true, false, false, nil, nil); err != nil || !ok || srv.URL == "" {
		t.Fatalf("BindTurnMCPBridge 转发异常: srv=%+v ok=%v err=%v", srv, ok, err)
	}
	mcpBridge.UnbindTurnMCPBridge("s1", "t1")
	if !backend.boundMCP || !backend.unboundMCP {
		t.Fatalf("MCP Bridge 绑定/解绑未转发: bound=%v unbound=%v", backend.boundMCP, backend.unboundMCP)
	}

	a := newApp(t.TempDir(), nil, state.DefaultPreferences(), nil)
	t.Cleanup(a.close)
	if a.chat.composer.EngineSlashCommands == nil {
		t.Fatal("composer.Host.EngineSlashCommands 未装配")
	}
	if got := a.chat.composer.EngineSlashCommands("prov", "/ws"); len(got) != 0 {
		t.Fatalf("无 pluginRT 时 EngineSlashCommands 应返回空切片，got=%+v", got)
	}
	mapped := actions.MapEngineSlashCommands([]pluginapi.EngineSlashCommand{
		{EngineID: "e1", Name: "review", Description: "Code review", ArgumentHint: "<path>"},
	})
	if len(mapped) != 1 || mapped[0].Name != "review" || mapped[0].Description != "Code review" || mapped[0].ArgumentHint != "<path>" {
		t.Fatalf("mapEngineSlashCommands 字段映射异常: %+v", mapped)
	}
}

func TestRunOneshotTextAndPricingHostWiring(t *testing.T) {
	a := newApp(t.TempDir(), nil, state.DefaultPreferences(), nil)
	t.Cleanup(a.close)

	backend := &fakePluginEngineBackend{
		turnRes: &pluginapi.EngineTurnResult{
			StopReason:      "done",
			Text:            "feat(shell): wire oneshot",
			InputTokens:     120,
			OutputTokens:    45,
			CacheReadTokens: 10,
		},
	}
	a.turns.EngineRunner = turnengine.NewRuntimeRunnerFromBackend(backend)

	extModel := state.ComposerModel{
		Id:              "ext-agent/m1",
		AgentID:         "ext-agent",
		PluginID:        "com.example.ext",
		ProviderID:      "ext-agent",
		ModelID:         "m1",
		EngineModelMode: pluginapi.EngineModelModeOwnModels,
		EngineCaps:      pluginapi.EngineCapabilities{OneshotText: true},
	}

	out, usage, err := a.panels.git.RunOneshotText(context.Background(), extModel, "sess-git", "/repo", "git-sys", "git-diff")
	if err != nil || out != "feat(shell): wire oneshot" {
		t.Fatalf("panelgit.Host.RunOneshotText 失败: out=%q err=%v", out, err)
	}
	if usage.InputTokens != 120 || usage.OutputTokens != 45 || usage.CacheReadTokens != 10 {
		t.Fatalf("panelgit.Host.RunOneshotText 未透传真实用量: %+v", usage)
	}
	if backend.lastInput.Action != "oneshot" || !backend.lastInput.ReadOnly ||
		backend.lastInput.SystemPromptAppend != "git-sys" || backend.lastInput.Text != "git-diff" || backend.lastInput.CWD != "/repo" {
		t.Fatalf("panelgit oneshot 请求参数未完整透传: %+v", backend.lastInput)
	}

	out, usage, err = a.turnHost.RunOneshotText(context.Background(), extModel, "sess-mem", "/ws", "mem-sys", "mem-transcript")
	if err != nil || out != "feat(shell): wire oneshot" || usage.InputTokens != 120 {
		t.Fatalf("turnhost.Host.RunOneshotText 失败: out=%q usage=%+v err=%v", out, usage, err)
	}
	if backend.lastInput.Action != "oneshot" || !backend.lastInput.ReadOnly ||
		backend.lastInput.SystemPromptAppend != "mem-sys" || backend.lastInput.Text != "mem-transcript" || backend.lastInput.CWD != "/ws" {
		t.Fatalf("turnhost oneshot 请求参数未完整透传: %+v", backend.lastInput)
	}

	a.Providers = []llm.ProviderConfig{{
		ID:      "demo",
		Name:    "Demo",
		API:     llm.APIOpenAIChat,
		BaseURL: "https://api.example.com/v1",
		Enabled: true,
		Models: []llm.ProviderModel{{
			ModelID: "demo-1",
			Pricing: &llm.ModelPricing{Input: 3, Output: 15, Source: llm.PricingSourceManual},
		}},
	}}
	directModel := state.ComposerModel{Id: "demo/demo-1", ProviderID: "demo", ModelID: "demo-1"}
	gotTurnPricing := a.turnHost.ResolveComposerModelPricing(directModel)
	gotGitPricing := a.panels.git.ResolveComposerModelPricing(directModel)
	if gotTurnPricing == nil || gotGitPricing == nil || gotTurnPricing.Input != 3 || gotTurnPricing.Output != 15 || gotGitPricing.Output != 15 {
		t.Fatalf("ResolveComposerModelPricing 接线异常: turn=%+v git=%+v", gotTurnPricing, gotGitPricing)
	}
}

// TestAssertAllHostFieldsWiredRejectsNilAndTypedNilInterface 断言反射装配校验拦截 nil 与 typed nil 接口字段。
func TestAssertAllHostFieldsWiredRejectsNilAndTypedNilInterface(t *testing.T) {
	type sampleSyncer interface{ sync() }
	type sampleRefresher interface{ refresh() }
	type sampleHost struct {
		Syncer    sampleSyncer
		Refresher sampleRefresher
		Callback  func()
	}

	var nilSyncer *stubWiredSyncer
	var nilRefresher *stubWiredRefresher
	checked, errs := collectUnwiredHostFields("sampleHost", reflect.ValueOf(sampleHost{
		Syncer:    nil,
		Refresher: nilRefresher,
		Callback:  func() {},
	}), map[uintptr]bool{})
	if checked != 3 {
		t.Fatalf("期望检测 3 个字段，实际 %d", checked)
	}
	if len(errs) != 2 {
		t.Fatalf("期望拦截 nil 与 typed nil 2 处错误，实际 %d: %v", len(errs), errs)
	}
	if !strings.Contains(errs[0], "sampleHost.Syncer") || !strings.Contains(errs[0], "nil") {
		t.Fatalf("期望首条错误指向 Syncer nil，实际: %s", errs[0])
	}
	if !strings.Contains(errs[1], "sampleHost.Refresher") || !strings.Contains(errs[1], "typed nil") {
		t.Fatalf("期望次条错误指向 Refresher typed nil，实际: %s", errs[1])
	}

	checked, errs = collectUnwiredHostFields("sampleHost", reflect.ValueOf(sampleHost{
		Syncer:    nilSyncer,
		Refresher: &stubWiredRefresher{},
		Callback:  func() {},
	}), map[uintptr]bool{})
	if checked != 3 || len(errs) != 1 || !strings.Contains(errs[0], "typed nil") {
		t.Fatalf("期望拦截 Syncer typed nil 且放行有效 Refresher，实际 checked=%d errs=%v", checked, errs)
	}
}

type stubWiredSyncer struct{}

func (*stubWiredSyncer) sync() {}

type stubWiredRefresher struct{}

func (*stubWiredRefresher) refresh() {}
