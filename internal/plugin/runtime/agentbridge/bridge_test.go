// bridge_test.go 验证外部插件工具接入 agent.Registry 的可见性、上下文绑定、流式进度、富结果映射、
// 只读/顶层隔离、动态 tools.sync 热重载、热启停与多协程并发安全。
package agentbridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/llm"
	"plume/internal/core/workspace"
)

type stubCoreTool struct {
	name     string
	readOnly bool
}

func (t stubCoreTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        t.name,
		Description: "core tool " + t.name,
		InputSchema: map[string]any{"type": "object"},
	}
}

func (t stubCoreTool) ReadOnly() bool { return t.readOnly }

func (t stubCoreTool) Meta() prompt.ToolMeta {
	return prompt.ToolMeta{Name: t.name, Plugin: "plume.tools", Builtin: true}
}

func (t stubCoreTool) Execute(_ context.Context, _ *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
	return agent.ToolOutput{Content: "core:" + t.name}
}

type fakeBinder struct {
	mu           sync.Mutex
	active       map[string]*agent.ToolContext
	boundPlugins map[string]string
	bindEvents   []string
	unbindEvents []string
}

func newFakeBinder() *fakeBinder {
	return &fakeBinder{
		active:       make(map[string]*agent.ToolContext),
		boundPlugins: make(map[string]string),
	}
}

func (f *fakeBinder) BindCall(callID, pluginID, _ string, _ uint64, tc *agent.ToolContext) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.active[callID] = tc
	f.boundPlugins[callID] = pluginID
	f.bindEvents = append(f.bindEvents, callID)
}

func (f *fakeBinder) UnbindCall(callID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.active, callID)
	f.unbindEvents = append(f.unbindEvents, callID)
}

func (f *fakeBinder) isBound(callID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.active[callID]
	return ok
}

func (f *fakeBinder) counts() (activeCount, binds, unbinds int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.active), len(f.bindEvents), len(f.unbindEvents)
}

type fakeInvoker struct {
	mu    sync.Mutex
	calls int
	fn    func(ctx context.Context, qualifiedTool string, call pluginapi.ToolCall, onProgress func(pluginapi.ToolProgress)) (pluginapi.ToolResult, error)
}

func (f *fakeInvoker) CallToolWithContext(
	ctx context.Context,
	qualifiedTool string,
	call pluginapi.ToolCall,
	onProgress func(pluginapi.ToolProgress),
) (pluginapi.ToolResult, error) {
	f.mu.Lock()
	f.calls++
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, qualifiedTool, call, onProgress)
	}
	return pluginapi.ToolResult{Content: "ok"}, nil
}

func (f *fakeInvoker) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func toolNames(defs []llm.ToolDefinition) []string {
	names := make([]string, 0, len(defs))
	for _, d := range defs {
		names = append(names, d.Name)
	}
	return names
}

func TestBridgeSyncAndRegistryVisibility(t *testing.T) {
	reg := agent.NewRegistry()
	reg.RegisterTool(stubCoreTool{name: "read", readOnly: true})

	bridge := New(reg, &fakeInvoker{}, newFakeBinder())
	bridge.SyncPluginTools("com.acme.jira", []pluginapi.ToolDef{
		{
			Name:        "issue_get",
			Description: "Fetch Jira issue detail",
			Kind:        "view",
			Category:    "tracker",
			Aliases:     []string{"read", "jira_get", "jira_get"},
			ReadOnly:    true,
			InputSchema: json.RawMessage(`{"type":"object","properties":{"key":{"type":"string"}},"required":["key"]}`),
		},
	})

	if got := bridge.ToolCount("com.acme.jira"); got != 1 {
		t.Fatalf("ToolCount = %d, want 1", got)
	}

	filter := bridge.ToolFilter()
	defs := reg.DefinitionsForSession("sess-1", true, filter)
	names := toolNames(defs)
	if !slices.Contains(names, "com.acme.jira/issue_get") || !slices.Contains(names, "read") {
		t.Fatalf("unexpected definitions: %v", names)
	}

	var jiraDef llm.ToolDefinition
	for _, d := range defs {
		if d.Name == "com.acme.jira/issue_get" {
			jiraDef = d
		}
	}
	if jiraDef.Description != "Fetch Jira issue detail" || jiraDef.InputSchema["type"] != "object" {
		t.Fatalf("unexpected definition: desc=%q schema=%#v", jiraDef.Description, jiraDef.InputSchema)
	}

	metas := reg.ToolMetasForSession("sess-1", true, filter)
	var foundMeta bool
	for _, m := range metas {
		if m.Name == "com.acme.jira/issue_get" {
			foundMeta = true
			if m.Plugin != "com.acme.jira" || m.Builtin || m.Category != "tracker" || m.Kind != prompt.ToolKindView {
				t.Fatalf("unexpected tool meta: %+v", m)
			}
		}
	}
	if !foundMeta {
		t.Fatal("expected com.acme.jira/issue_get in ToolMetasForSession")
	}

	tool, ok := reg.LookupFor("sess-1", "com.acme.jira/issue_get", filter)
	if !ok {
		t.Fatal("expected LookupFor to find com.acme.jira/issue_get")
	}
	if !tool.ReadOnly() {
		t.Fatal("expected external tool ReadOnly() == true")
	}
	ext, ok := tool.(*externalTool)
	if !ok {
		t.Fatalf("expected *externalTool, got %T", tool)
	}
	if gotAliases := ext.Aliases(); !slices.Equal(gotAliases, []string{"jira_get"}) {
		t.Fatalf("expected non-conflicting aliases [jira_get], got %v", gotAliases)
	}
}

func TestExternalToolExecuteBindProgressAndRichResult(t *testing.T) {
	reg := agent.NewRegistry()
	binder := newFakeBinder()

	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	dataURI := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)

	var (
		gotQualified string
		gotCall      pluginapi.ToolCall
		boundInCall  bool
	)
	invoker := &fakeInvoker{
		fn: func(_ context.Context, qualifiedTool string, call pluginapi.ToolCall, onProgress func(pluginapi.ToolProgress)) (pluginapi.ToolResult, error) {
			gotQualified = qualifiedTool
			gotCall = call
			boundInCall = binder.isBound(call.CallID)

			onProgress(pluginapi.ToolProgress{CallID: call.CallID, Stage: "fetch", Message: "querying", Percent: 50})
			onProgress(pluginapi.ToolProgress{CallID: call.CallID, Stream: "stdout", Chunk: "line1\n"})

			return pluginapi.ToolResult{
				Output:  json.RawMessage(`{"issue":"PROJ-42","ok":true}`),
				Summary: "Loaded PROJ-42",
				Details: json.RawMessage(`{"kind":"tracker","id":"PROJ-42"}`),
				Images: []pluginapi.MediaRef{
					{URI: "media://diagram.png", MimeType: "image/png", Alt: "Architecture"},
					{URI: dataURI, Alt: "InlineBadge"},
					{URI: "https://example.com/chart.png", Alt: "RemoteChart"},
				},
				ShownImages: []pluginapi.MediaRef{
					{URI: "artifact://preview-1", Alt: "Preview"},
				},
				Terminate:    "done",
				Instructions: "Present the summary concisely to the user.",
			}, nil
		},
	}

	bridge := New(reg, invoker, binder)
	bridge.SyncPluginTools("com.acme.jira", []pluginapi.ToolDef{
		{
			Name:        "issue_get",
			Description: "Get issue",
			ReadOnly:    true,
			InputSchema: json.RawMessage(`{"type":"object"}`),
		},
	})

	tool, ok := reg.LookupFor("sess-9", "com.acme.jira/issue_get", bridge.ToolFilter())
	if !ok {
		t.Fatal("tool not found")
	}

	var chunks []string
	tc := &agent.ToolContext{
		SessionID:         "sess-9",
		CallID:            "call-explicit-1",
		Scope:             workspace.Scope{CWD: "/work/repo"},
		Permission:        agent.PermissionAuto,
		EffectiveReadOnly: false,
		OnOutput: func(chunk string) {
			chunks = append(chunks, chunk)
		},
	}

	out := tool.Execute(context.Background(), tc, json.RawMessage(`{"key":"PROJ-42"}`))
	if out.IsError {
		t.Fatalf("unexpected error output: %+v", out)
	}
	if gotQualified != "com.acme.jira/issue_get" {
		t.Fatalf("qualifiedTool = %q, want com.acme.jira/issue_get", gotQualified)
	}
	if !boundInCall {
		t.Fatal("expected CallBinder to have callID bound during invoker execution")
	}
	if gotPID := binder.boundPlugins["call-explicit-1"]; gotPID != "com.acme.jira" {
		t.Fatalf("CallBinder pluginID = %q, want com.acme.jira", gotPID)
	}
	active, binds, unbinds := binder.counts()
	if active != 0 || binds != 1 || unbinds != 1 {
		t.Fatalf("unexpected binder state: active=%d binds=%d unbinds=%d", active, binds, unbinds)
	}
	if gotCall.CallID != "call-explicit-1" || gotCall.Tool != "issue_get" || gotCall.SessionID != "sess-9" ||
		gotCall.CWD != "/work/repo" || gotCall.PermissionMode != "auto" || gotCall.ReadOnly {
		t.Fatalf("unexpected ToolCall payload: %+v", gotCall)
	}
	if string(gotCall.Input) != `{"key":"PROJ-42"}` {
		t.Fatalf("unexpected ToolCall input: %s", string(gotCall.Input))
	}

	joinedChunks := strings.Join(chunks, "")
	if !strings.Contains(joinedChunks, "[fetch] querying (50%)\n") || !strings.Contains(joinedChunks, "line1\n") {
		t.Fatalf("unexpected streamed progress output: %q", joinedChunks)
	}

	if !strings.Contains(out.Content, `{"issue":"PROJ-42","ok":true}`) {
		t.Fatalf("expected fallback Output JSON in Content, got %q", out.Content)
	}
	if !strings.Contains(out.Content, "[image: RemoteChart (https://example.com/chart.png)]") {
		t.Fatalf("expected external image URL note in Content, got %q", out.Content)
	}
	if !strings.Contains(out.Content, "[shown image: Preview (artifact://preview-1)]") {
		t.Fatalf("expected shown image note in Content, got %q", out.Content)
	}
	if !strings.HasSuffix(out.Content, "Present the summary concisely to the user.") {
		t.Fatalf("expected Instructions appended to Content tail, got %q", out.Content)
	}
	if out.Summary != "Loaded PROJ-42" || out.Terminate != "done" || string(out.Details) != `{"kind":"tracker","id":"PROJ-42"}` {
		t.Fatalf("unexpected rich output fields: %+v", out)
	}
	if len(out.Images) != 2 {
		t.Fatalf("expected 2 llm image blocks (media:// + data:), got %d: %+v", len(out.Images), out.Images)
	}
	if out.Images[0].Type != "image" || out.Images[0].Path != "diagram.png" || out.Images[0].MediaType != "image/png" {
		t.Fatalf("unexpected media:// image block: %+v", out.Images[0])
	}
	if out.Images[1].Type != "image" || out.Images[1].Data == "" || out.Images[1].MediaType != "image/png" {
		t.Fatalf("unexpected data: image block: %+v", out.Images[1])
	}

	// 空 CallID 与空 Input 时自动生成唯一 CallID 并将 Input 兜底为 {}。
	_ = tool.Execute(context.Background(), &agent.ToolContext{SessionID: "sess-9"}, nil)
	if !strings.HasPrefix(gotCall.CallID, "extcall-") {
		t.Fatalf("expected generated extcall-* CallID, got %q", gotCall.CallID)
	}
	if string(gotCall.Input) != `{}` {
		t.Fatalf("expected empty input fallback {}, got %s", string(gotCall.Input))
	}
}

func TestExternalToolErrorMapping(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantStatus string
		wantSubstr string
	}{
		{
			name:       "plugin cancelled",
			err:        pluginapi.NewError(pluginapi.CodeCancelled, "aborted by user"),
			wantStatus: "stopped",
			wantSubstr: "aborted by user",
		},
		{
			name:       "plugin permission denied",
			err:        pluginapi.NewError(pluginapi.CodePermissionDenied, "capability denied"),
			wantStatus: "denied",
			wantSubstr: "capability denied",
		},
		{
			name:       "plugin retryable busy",
			err:        pluginapi.NewRetryableError(pluginapi.CodeBusy, "pool full", 250),
			wantStatus: "",
			wantSubstr: "250ms",
		},
		{
			name:       "context canceled",
			err:        context.Canceled,
			wantStatus: "stopped",
			wantSubstr: "context canceled",
		},
		{
			name:       "generic failure",
			err:        errors.New("unexpected transport crash"),
			wantStatus: "",
			wantSubstr: "unexpected transport crash",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := agent.NewRegistry()
			binder := newFakeBinder()
			invoker := &fakeInvoker{
				fn: func(_ context.Context, _ string, _ pluginapi.ToolCall, _ func(pluginapi.ToolProgress)) (pluginapi.ToolResult, error) {
					return pluginapi.ToolResult{}, tc.err
				},
			}
			bridge := New(reg, invoker, binder)
			bridge.SyncPluginTools("com.acme.err", []pluginapi.ToolDef{
				{Name: "run", Description: "Run op", ReadOnly: true},
			})

			tool, ok := reg.LookupFor("s1", "com.acme.err/run", bridge.ToolFilter())
			if !ok {
				t.Fatal("tool missing")
			}
			out := tool.Execute(context.Background(), &agent.ToolContext{CallID: "c1"}, json.RawMessage(`{}`))
			if !out.IsError || out.Status != tc.wantStatus || !strings.Contains(out.Content, tc.wantSubstr) {
				t.Fatalf("unexpected error output: got=%+v wantStatus=%q wantSubstr=%q", out, tc.wantStatus, tc.wantSubstr)
			}
			active, binds, unbinds := binder.counts()
			if active != 0 || binds != 1 || unbinds != 1 {
				t.Fatalf("binder leaked on error: active=%d binds=%d unbinds=%d", active, binds, unbinds)
			}
		})
	}
}

func TestExternalToolTopLevelOnlyIsolation(t *testing.T) {
	reg := agent.NewRegistry()
	bridge := New(reg, &fakeInvoker{}, nil)
	bridge.SyncPluginTools("com.acme.admin", []pluginapi.ToolDef{
		{Name: "deploy", Description: "Deploy prod", TopLevelOnly: true},
		{Name: "status", Description: "Check status", ReadOnly: true, TopLevelOnly: false},
	})

	filter := bridge.ToolFilter()
	topNames := toolNames(reg.DefinitionsForSession("top-1", true, filter))
	if !slices.Contains(topNames, "com.acme.admin/deploy") || !slices.Contains(topNames, "com.acme.admin/status") {
		t.Fatalf("top-level session should see both tools, got %v", topNames)
	}

	childNames := toolNames(reg.DefinitionsForSession("child-1", false, filter))
	if slices.Contains(childNames, "com.acme.admin/deploy") {
		t.Fatalf("subsession must hide TopLevelOnly tool, got %v", childNames)
	}
	if !slices.Contains(childNames, "com.acme.admin/status") {
		t.Fatalf("subsession should keep normal tool, got %v", childNames)
	}
}

func TestExternalToolReadOnlySessionBlocksWrite(t *testing.T) {
	reg := agent.NewRegistry()
	binder := newFakeBinder()
	invoker := &fakeInvoker{}
	bridge := New(reg, invoker, binder)
	bridge.SyncPluginTools("com.acme.fs", []pluginapi.ToolDef{
		{Name: "mutate", Description: "Mutate remote state", ReadOnly: false},
		{Name: "inspect", Description: "Read remote state", ReadOnly: true},
	})

	filter := bridge.ToolFilter()
	writeTool, ok := reg.LookupFor("s1", "com.acme.fs/mutate", filter)
	if !ok {
		t.Fatal("mutate tool missing")
	}
	readTool, ok := reg.LookupFor("s1", "com.acme.fs/inspect", filter)
	if !ok {
		t.Fatal("inspect tool missing")
	}

	roCtx := &agent.ToolContext{SessionID: "s1", EffectiveReadOnly: true}
	deniedOut := writeTool.Execute(context.Background(), roCtx, json.RawMessage(`{}`))
	if !deniedOut.IsError || deniedOut.Status != "denied" {
		t.Fatalf("expected read-only mode to deny write tool, got %+v", deniedOut)
	}
	if invoker.callCount() != 0 {
		t.Fatalf("denied write tool must not invoke backend, calls=%d", invoker.callCount())
	}
	if _, binds, _ := binder.counts(); binds != 0 {
		t.Fatalf("denied write tool must not bind call, binds=%d", binds)
	}

	okOut := readTool.Execute(context.Background(), roCtx, json.RawMessage(`{}`))
	if okOut.IsError || invoker.callCount() != 1 {
		t.Fatalf("read-only tool should succeed in read-only session: out=%+v calls=%d", okOut, invoker.callCount())
	}
}

func TestBridgeDynamicSyncAndRemoveWithFilter(t *testing.T) {
	reg := agent.NewRegistry()
	reg.RegisterTool(stubCoreTool{name: "read", readOnly: true})

	invoker := &fakeInvoker{}
	bridge := New(reg, invoker, nil)
	filter := bridge.ToolFilter()

	bridge.SyncPluginTools("com.acme.mcp", []pluginapi.ToolDef{
		{Name: "alpha", Description: "alpha v1", ReadOnly: true},
		{Name: "beta", Description: "beta v1", ReadOnly: true},
	})
	if bridge.ToolCount("com.acme.mcp") != 2 {
		t.Fatalf("ToolCount = %d, want 2", bridge.ToolCount("com.acme.mcp"))
	}

	oldBeta, ok := reg.LookupFor("s1", "com.acme.mcp/beta", filter)
	if !ok {
		t.Fatal("expected beta visible before sync removal")
	}

	// tools.sync 推送更新：保留更新 alpha，移除 beta，新增 gamma。
	bridge.SyncPluginTools("com.acme.mcp", []pluginapi.ToolDef{
		{Name: "alpha", Description: "alpha v2", ReadOnly: true},
		{Name: "gamma", Description: "gamma v1", ReadOnly: true},
	})
	if bridge.ToolCount("com.acme.mcp") != 2 {
		t.Fatalf("ToolCount after sync = %d, want 2", bridge.ToolCount("com.acme.mcp"))
	}

	names := toolNames(reg.DefinitionsForSession("s1", true, filter))
	if slices.Contains(names, "com.acme.mcp/beta") {
		t.Fatalf("removed tool beta must be hidden by ToolFilter, got %v", names)
	}
	if !slices.Contains(names, "com.acme.mcp/alpha") || !slices.Contains(names, "com.acme.mcp/gamma") || !slices.Contains(names, "read") {
		t.Fatalf("expected alpha, gamma and core read visible, got %v", names)
	}
	if _, visible := reg.LookupFor("s1", "com.acme.mcp/beta", filter); visible {
		t.Fatal("LookupFor must reject removed tool beta")
	}

	// 验证 alpha 已原地覆盖为 v2 描述。
	alphaTool, ok := reg.LookupFor("s1", "com.acme.mcp/alpha", filter)
	if !ok || alphaTool.Definition().Description != "alpha v2" {
		t.Fatalf("expected alpha updated in place to v2, got ok=%v desc=%q", ok, alphaTool.Definition().Description)
	}

	// 即使绕过 filter 直接调用旧 beta 适配器，也必须返回已移除错误且绝不触发后端。
	staleOut := oldBeta.Execute(context.Background(), &agent.ToolContext{SessionID: "s1"}, json.RawMessage(`{}`))
	if !staleOut.IsError || invoker.callCount() != 0 {
		t.Fatalf("stale adapter must return error without invoking backend: out=%+v calls=%d", staleOut, invoker.callCount())
	}

	// 卸载整个插件：全部工具隐藏，核心工具保持可见。
	bridge.RemovePluginTools("com.acme.mcp")
	if bridge.ToolCount("com.acme.mcp") != 0 {
		t.Fatalf("ToolCount after remove = %d, want 0", bridge.ToolCount("com.acme.mcp"))
	}
	afterRemove := toolNames(reg.DefinitionsForSession("s1", true, filter))
	if slices.Contains(afterRemove, "com.acme.mcp/alpha") || slices.Contains(afterRemove, "com.acme.mcp/gamma") {
		t.Fatalf("removed plugin tools must be hidden, got %v", afterRemove)
	}
	if !slices.Contains(afterRemove, "read") {
		t.Fatalf("core tool read must remain visible, got %v", afterRemove)
	}

	// 卸载后重新同步同插件的 beta：热重载原地覆盖并立刻恢复可用。
	bridge.SyncPluginTools("com.acme.mcp", []pluginapi.ToolDef{
		{Name: "beta", Description: "beta v2", ReadOnly: true},
	})
	if bridge.ToolCount("com.acme.mcp") != 1 {
		t.Fatalf("ToolCount after reload = %d, want 1", bridge.ToolCount("com.acme.mcp"))
	}
	reloadedBeta, ok := reg.LookupFor("s1", "com.acme.mcp/beta", filter)
	if !ok || reloadedBeta.Definition().Description != "beta v2" {
		t.Fatalf("reloaded beta should be visible with v2 description")
	}
	reloadOut := reloadedBeta.Execute(context.Background(), &agent.ToolContext{SessionID: "s1"}, json.RawMessage(`{}`))
	if reloadOut.IsError || invoker.callCount() != 1 {
		t.Fatalf("reloaded beta should execute cleanly: out=%+v calls=%d", reloadOut, invoker.callCount())
	}
}

func TestBridgeSetPluginEnabled(t *testing.T) {
	reg := agent.NewRegistry()
	bridge := New(reg, &fakeInvoker{}, nil)
	filter := bridge.ToolFilter()

	bridge.SyncPluginTools("com.acme.notes", []pluginapi.ToolDef{
		{Name: "search", Description: "Search notes", ReadOnly: true},
	})

	bridge.SetPluginEnabled("com.acme.notes", false)
	if reg.IsPluginEnabled("com.acme.notes") {
		t.Fatal("expected registry plugin state disabled")
	}
	if names := toolNames(reg.DefinitionsForSession("s1", true, filter)); slices.Contains(names, "com.acme.notes/search") {
		t.Fatalf("disabled plugin tool must be hidden, got %v", names)
	}

	// 用户停用期间收到新同步列表，也不得擅自恢复启用。
	bridge.SyncPluginTools("com.acme.notes", []pluginapi.ToolDef{
		{Name: "search", Description: "Search notes v2", ReadOnly: true},
	})
	if names := toolNames(reg.DefinitionsForSession("s1", true, filter)); slices.Contains(names, "com.acme.notes/search") {
		t.Fatalf("sync must not re-enable user-disabled plugin, got %v", names)
	}

	// 重新热启用后立即恢复最新定义。
	bridge.SetPluginEnabled("com.acme.notes", true)
	tool, ok := reg.LookupFor("s1", "com.acme.notes/search", filter)
	if !ok || tool.Definition().Description != "Search notes v2" {
		t.Fatalf("re-enabled plugin tool should expose latest v2 definition")
	}
}

func TestBridgeConcurrentSafety(t *testing.T) {
	reg := agent.NewRegistry()
	bridge := New(reg, &fakeInvoker{}, newFakeBinder())
	filter := bridge.ToolFilter()

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				if (i+id)%3 == 0 {
					bridge.SyncPluginTools("com.acme.race", []pluginapi.ToolDef{
						{Name: "ping", Description: "ping", ReadOnly: true, Aliases: []string{"p"}},
						{Name: "pong", Description: "pong", ReadOnly: true},
					})
				} else {
					bridge.SyncPluginTools("com.acme.race", []pluginapi.ToolDef{
						{Name: "ping", Description: "ping-only", ReadOnly: true, Aliases: []string{"p"}},
					})
				}
				bridge.SetPluginEnabled("com.acme.race", i%2 == 0)
				_ = bridge.ToolCount("com.acme.race")
				_ = reg.DefinitionsForSession("s1", true, filter)
				if tl, ok := reg.LookupFor("s1", "com.acme.race/ping", filter); ok {
					_ = tl.Execute(context.Background(), &agent.ToolContext{SessionID: "s1"}, json.RawMessage(`{}`))
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestMapToolResultMediaSessionURIAndUneventful(t *testing.T) {
	out := mapToolResult(pluginapi.ToolResult{
		Content:    "generated",
		Uneventful: true,
		Images: []pluginapi.MediaRef{
			{URI: "media://sess-1/abc.png", Alt: "Chart"},
			{URI: "media://_imagegen/render-01.webp", MimeType: "image/webp", Alt: "Render"},
			{URI: "media://single.jpg"},
			{URI: "media://../escape.png", Alt: "BadDotDot"},
			{URI: "media://sess-1/../escape.png"},
			{URI: "media:///leading.png"},
			{URI: "media://sess-1/trailing.png/"},
			{URI: "media://sess-1//double.png"},
			{URI: "media://a/b/c.png"},
			{URI: `media://sess-1\bs.png`},
			{URI: "media://sess-1:colon.png"},
		},
	})
	if !out.SkipRepetition {
		t.Fatal("expected Uneventful=true to set SkipRepetition=true")
	}
	if len(out.Images) != 3 {
		t.Fatalf("expected exactly 3 safe image blocks, got %d: %+v", len(out.Images), out.Images)
	}
	if out.Images[0].Type != "image" || out.Images[0].Path != "sess-1/abc.png" || out.Images[0].MediaType != "image/png" || out.Images[0].Name != "Chart" {
		t.Fatalf("unexpected media://sess-1/abc.png block: %+v", out.Images[0])
	}
	if out.Images[1].Type != "image" || out.Images[1].Path != "_imagegen/render-01.webp" || out.Images[1].MediaType != "image/webp" {
		t.Fatalf("unexpected media://_imagegen/render-01.webp block: %+v", out.Images[1])
	}
	if out.Images[2].Type != "image" || out.Images[2].Path != "single.jpg" || out.Images[2].MediaType != "image/jpeg" {
		t.Fatalf("unexpected single-segment media:// block: %+v", out.Images[2])
	}
	if strings.Contains(out.Content, "media://sess-1/abc.png") {
		t.Fatalf("valid media://<sid>/<file> must not fall back to plain text note: %q", out.Content)
	}
	if !strings.Contains(out.Content, "[image: BadDotDot (media://../escape.png)]") {
		t.Fatalf("rejected traversal URI should degrade to note instead of image block: %q", out.Content)
	}

	normalOut := mapToolResult(pluginapi.ToolResult{Content: "eventful", Uneventful: false})
	if normalOut.SkipRepetition {
		t.Fatal("expected Uneventful=false to keep SkipRepetition=false")
	}
}
