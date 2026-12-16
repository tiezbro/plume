// server_test.go 通过 plugintest 端到端验证 plume.ssh 纯契约插件的：
// 清单校验与仓库外独立发行兼容、ContractSpec 热重启收敛、零内部/第三方导入自检、
// ssh_sessions/ssh_run 工具、InterceptModelContext 注入以及 native_settings 持久化与中英文切换。
package ssh

import (
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func allSSHCapabilities() []pluginapi.Capability {
	return []pluginapi.Capability{
		pluginapi.CapSSH,
		pluginapi.CapSessionsRead,
		pluginapi.CapStoreRead,
		pluginapi.CapStoreWrite,
		pluginapi.CapSettingsRead,
		pluginapi.CapSettingsWrite,
		pluginapi.CapUIPublish,
		pluginapi.CapUIHostAction,
	}
}

func marshalCapData(t *testing.T, v any) pluginapi.CapabilityResult {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal capability result: %v", err)
	}
	return pluginapi.CapabilityResult{Data: b}
}

func waitForPublishedDoc(
	t *testing.T,
	h *plugintest.Harness,
	desc string,
	match func(pub pluginapi.UIPublishBody, doc uischema.Document) bool,
) (pluginapi.UIPublishBody, uischema.Document) {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()

	for {
		pubs := h.PublishedUIs()
		for i := len(pubs) - 1; i >= 0; i-- {
			if len(pubs[i].Document) == 0 {
				continue
			}
			doc, err := uischema.DecodeDocument(pubs[i].Document)
			if err != nil {
				t.Fatalf("invalid published document (%s): %v raw=%s", desc, err, string(pubs[i].Document))
			}
			if match(pubs[i], doc) {
				return pubs[i], doc
			}
		}
		select {
		case <-timer.C:
			t.Fatalf("timed out waiting for published doc (%s), total pubs=%d", desc, len(h.PublishedUIs()))
			return pluginapi.UIPublishBody{}, uischema.Document{}
		case <-ticker.C:
		}
	}
}

func waitForPublishedEvent(
	t *testing.T,
	h *plugintest.Harness,
	desc string,
	match func(pub pluginapi.UIPublishBody) bool,
) pluginapi.UIPublishBody {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()

	for {
		pubs := h.PublishedUIs()
		for i := len(pubs) - 1; i >= 0; i-- {
			if pubs[i].Event != "" && match(pubs[i]) {
				return pubs[i]
			}
		}
		select {
		case <-timer.C:
			t.Fatalf("timed out waiting for published event (%s), total pubs=%d", desc, len(h.PublishedUIs()))
			return pluginapi.UIPublishBody{}
		case <-ticker.C:
		}
	}
}

func makeUIActionReq(
	t *testing.T,
	doc uischema.Document,
	rev uint64,
	actionID string,
	values map[string]any,
) pluginapi.UIActionRequest {
	t.Helper()
	rawVals := make(map[string]json.RawMessage, len(values))
	for k, v := range values {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal action value %s: %v", k, err)
		}
		rawVals[k] = b
	}
	ev := uischema.ActionEvent{
		DocumentID: doc.ID,
		Slot:       doc.Slot,
		Revision:   rev,
		ActionID:   actionID,
		Values:     rawVals,
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal ActionEvent: %v", err)
	}
	return pluginapi.UIActionRequest{
		SurfaceID: doc.ID,
		SlotID:    doc.ID,
		ActionID:  actionID,
		Payload:   payload,
	}
}

func TestPackageImportsAndPureDocGo(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	fset := token.NewFileSet()
	docFound := false

	for _, ent := range entries {
		if ent.IsDir() || filepath.Ext(ent.Name()) != ".go" {
			continue
		}
		isTest := strings.HasSuffix(ent.Name(), "_test.go")
		parsed, err := parser.ParseFile(fset, ent.Name(), nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse %s: %v", ent.Name(), err)
		}
		if ent.Name() == "doc.go" {
			docFound = true
			if len(parsed.Decls) != 0 {
				t.Fatalf("doc.go must have zero declarations, got %d", len(parsed.Decls))
			}
			if parsed.Doc == nil || strings.TrimSpace(parsed.Doc.Text()) == "" {
				t.Fatal("doc.go must carry package GoDoc comment")
			}
		}
		for _, imp := range parsed.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if strings.HasPrefix(p, "plume/internal/") {
				t.Fatalf("forbidden plume/internal import %q in %s", p, ent.Name())
			}
			if strings.Contains(p, ".") {
				allowed := p == "github.com/wJiaaa/plume/pkg/pluginapi" ||
					p == "github.com/wJiaaa/plume/pkg/pluginsdk" ||
					p == "github.com/wJiaaa/plume/pkg/uischema" ||
					(isTest && p == "github.com/wJiaaa/plume/pkg/pluginsdk/plugintest")
				if !allowed {
					t.Fatalf("forbidden third-party import %q in %s", p, ent.Name())
				}
			}
		}
	}
	if !docFound {
		t.Fatal("missing doc.go")
	}
}

func TestManifestValidationAndContractSpec(t *testing.T) {
	srv, m := NewServer(pluginapi.Identity{})
	if srv.Identity().ID != PluginID || srv.Identity().Version != "1.0.0" || srv.Identity().API != pluginapi.V2_2Range {
		t.Fatalf("unexpected default server identity: %+v", srv.Identity())
	}
	if m.ManifestVersion != pluginapi.ManifestVersion || m.ID != PluginID ||
		m.Runtime != pluginapi.RuntimeNativeBin || m.API != pluginapi.V2_2Range ||
		m.Activation.Mode != pluginapi.ActivationOnStartup {
		t.Fatalf("unexpected manifest header: %+v", m)
	}
	if AssistantOwnerID != PluginID || RailPageID != "ssh" || ToolNameSessions != "ssh_sessions" || ToolNameRun != "ssh_run" {
		t.Fatalf("unexpected exported contract constants")
	}

	// 严格核验能力集：仅声明规定的 8 项能力（含 CapSessionsRead 用于会话归属隔离），严禁包含 CapNetFetch。
	wantCaps := make(map[pluginapi.Capability]bool)
	for _, c := range allSSHCapabilities() {
		wantCaps[c] = false
	}
	if len(m.Capabilities) != len(wantCaps) {
		t.Fatalf("expected exactly %d capabilities, got %d: %+v", len(wantCaps), len(m.Capabilities), m.Capabilities)
	}
	for _, cg := range m.Capabilities {
		if cg.Name == pluginapi.CapNetFetch {
			t.Fatal("manifest must never declare CapNetFetch")
		}
		if _, ok := wantCaps[cg.Name]; !ok {
			t.Fatalf("unexpected capability declared: %q", cg.Name)
		}
		wantCaps[cg.Name] = true
	}
	for c, seen := range wantCaps {
		if !seen {
			t.Fatalf("manifest missing capability %q", c)
		}
	}

	// 核验工具定义与 JSON Schema。
	if len(m.Tools) != 3 {
		t.Fatalf("expected 3 tools, got %d", len(m.Tools))
	}
	toolMap := make(map[string]pluginapi.ToolDef, len(m.Tools))
	for _, td := range m.Tools {
		toolMap[td.Name] = td
		if err := pluginapi.ValidateJSONSchema(td.InputSchema); err != nil {
			t.Fatalf("tool %q invalid input schema: %v", td.Name, err)
		}
	}
	if !toolMap[ToolNameSessions].ReadOnly || toolMap[ToolNameConnect].ReadOnly || toolMap[ToolNameRun].ReadOnly {
		t.Fatalf("unexpected ReadOnly flags: sessions=%v connect=%v run=%v", toolMap[ToolNameSessions].ReadOnly, toolMap[ToolNameConnect].ReadOnly, toolMap[ToolNameRun].ReadOnly)
	}

	// 核验 InterceptModelContext PhaseBefore。
	if len(m.Interceptors) != 1 ||
		m.Interceptors[0].Hook != pluginapi.InterceptModelContext ||
		m.Interceptors[0].Phase != pluginapi.PhaseBefore {
		t.Fatalf("unexpected interceptors: %+v", m.Interceptors)
	}

	// 核验 3 个 UI 槽位声明且无废弃 Presentation/NativeView 字段。
	slotByID := make(map[string]pluginapi.UISlotDecl, len(m.UISlots))
	for _, sl := range m.UISlots {
		slotByID[sl.ID] = sl
	}
	pageSlot, ok := slotByID[RailPageID]
	if !ok || pageSlot.Kind != pluginapi.UISlotPage ||
		pageSlot.Entry != "" ||
		pageSlot.Icon != "server" || pageSlot.Order != 40 {
		t.Fatalf("unexpected page slot: %+v", pageSlot)
	}
	sidebarSlot, ok := slotByID[SidebarSlotID]
	if !ok || sidebarSlot.Kind != pluginapi.UISlotPageSidebar || sidebarSlot.PageID != RailPageID ||
		sidebarSlot.Entry != "" {
		t.Fatalf("unexpected page_sidebar slot: %+v", sidebarSlot)
	}
	settingsSlot, ok := slotByID[settingsSlotID]
	if !ok || settingsSlot.Kind != pluginapi.UISlotNativeSettings || settingsSlot.Order != 40 || settingsSlot.Entry != "" {
		t.Fatalf("unexpected native_settings slot: %+v", settingsSlot)
	}

	// 注入非保留外部发行 ID 与二进制产物后，Manifest.Validate() 必须严格通过。
	extID := pluginapi.Identity{ID: "com.example.ssh-ops", Version: "1.2.3", API: pluginapi.V2_2Range}
	extManifest, runStream := ContractSpec(extID)
	if runStream == nil {
		t.Fatal("ContractSpec returned nil runner")
	}
	extManifest.Artifacts = map[string]pluginapi.Artifact{
		"darwin-arm64": {
			Path:   "bin/darwin-arm64/plugin",
			SHA256: strings.Repeat("a", 64),
			Size:   2048,
		},
	}
	if err := extManifest.Validate(); err != nil {
		t.Fatalf("external manifest validation failed: %v", err)
	}

	// 验证 ContractSpec 每次调用构造独立 Server 实例，可重复启动并干净退出（热重启收敛）。
	for i := 0; i < 2; i++ {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- runStream(ctx, inR, outW)
			_ = outW.Close()
		}()
		_ = inW.Close()
		_ = outR.Close()
		select {
		case err := <-done:
			cancel()
			if err != nil {
				t.Fatalf("ContractSpec run #%d returned error: %v", i+1, err)
			}
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatalf("ContractSpec run #%d timed out", i+1)
		}
	}
}

func TestStartupNoNetworkAndToolsAndModelContext(t *testing.T) {
	const secretPwd = "TopSecret#VaultPwd!99"

	var (
		mu             sync.Mutex
		sshCallCount   int
		lastRunReq     pluginapi.SSHRunRequest
		sessionsReturn []pluginapi.SSHConnectionRef
		runHandler     func(pluginapi.SSHRunRequest) pluginapi.SSHRunResponse
	)
	sessionsReturn = []pluginapi.SSHConnectionRef{
		{
			ConnectionID: "conn-prod-1",
			HostID:       "host-1",
			HostName:     "prod-web-01",
			Group:        "prod",
			User:         "ops",
			Addr:         "198.51.100.10:22",
			Fingerprint:  "SHA256:prodkey01",
			Connected:    true,
			ConnectedAt:  1700000100,
		},
	}

	const (
		sshAssistantSessID = "sess-ssh-assistant"
		normalChatSessID   = "sess-normal-chat"
	)

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allSSHCapabilities()...),
		plugintest.WithStore(map[string]any{
			SettingsKVKey: Settings{
				DefaultTimeoutSec:      120,
				AutoPauseMetricsOnBlur: true,
				TerminalFontSize:       15,
			},
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			var in struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(req.Payload, &in)
			sid := strings.TrimSpace(in.SessionID)
			if sid == "" {
				sid = strings.TrimSpace(req.SessionID)
			}
			switch sid {
			case sshAssistantSessID:
				return marshalCapData(t, map[string]any{
					"session": map[string]any{"id": sid, "owner": AssistantOwnerID},
				}), nil
			case normalChatSessID:
				return marshalCapData(t, map[string]any{
					"session": map[string]any{"id": sid, "owner": ""},
				}), nil
			default:
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "session not found")
			}
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSSH, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			mu.Lock()
			sshCallCount++
			curSessions := append([]pluginapi.SSHConnectionRef(nil), sessionsReturn...)
			fn := runHandler
			mu.Unlock()

			switch req.Action {
			case pluginapi.SSHActionListSessions:
				return marshalCapData(t, pluginapi.SSHSessionListResponse{Sessions: curSessions}), nil
			case pluginapi.SSHActionListHosts:
				return marshalCapData(t, pluginapi.SSHHostListResponse{
					Items: []pluginapi.SSHHostView{
						{
							ID: "host-1", Name: "prod-web-01", Group: "prod",
							Address: "198.51.100.10", Port: 22, User: "ops",
							HasPassword: true, Favorite: true, Fingerprint: "SHA256:prodkey01",
						},
					},
					Groups: []string{"prod"},
					Total:  1,
					Limit:  50,
				}), nil
			case pluginapi.SSHActionRun:
				var in pluginapi.SSHRunRequest
				if err := json.Unmarshal(req.Payload, &in); err != nil {
					return pluginapi.CapabilityResult{}, err
				}
				mu.Lock()
				lastRunReq = in
				mu.Unlock()
				if fn == nil {
					return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeHandlerError, "run handler unset")
				}
				return marshalCapData(t, fn(in)), nil
			default:
				return pluginapi.CapabilityResult{Data: json.RawMessage(`{}`)}, nil
			}
		}),
	)

	// 1. 等待启动期初始设置文档发布完成，核验启动期零 CapSSH 外部调用。
	waitForPublishedDoc(t, h, "startup settings doc", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotNativeSettings
	})
	mu.Lock()
	callsAtStartup := sshCallCount
	mu.Unlock()
	if callsAtStartup != 0 {
		t.Fatalf("startup must not invoke CapSSH network/engine actions, got %d calls", callsAtStartup)
	}

	// 1b. 普通聊天会话与空会话严禁执行 ssh_sessions / ssh_run，也不得触发 CapSSH。
	for _, tc := range []struct {
		name string
		sid  string
	}{
		{"empty_session", ""},
		{"normal_chat_session", normalChatSessID},
	} {
		outSess, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
			CallID:    "call-deny-sess-" + tc.name,
			Tool:      ToolNameSessions,
			SessionID: tc.sid,
			Input:     json.RawMessage(`{}`),
		})
		if err != nil || !outSess.Result.IsError {
			t.Fatalf("%s: expected ssh_sessions rejected for non-SSH session, err=%v res=%+v", tc.name, err, outSess.Result)
		}
		outRun, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
			CallID:    "call-deny-run-" + tc.name,
			Tool:      ToolNameRun,
			SessionID: tc.sid,
			Input:     json.RawMessage(`{"session_id":"conn-prod-1","command":"uptime"}`),
		})
		if err != nil || !outRun.Result.IsError {
			t.Fatalf("%s: expected ssh_run rejected for non-SSH session, err=%v res=%+v", tc.name, err, outRun.Result)
		}
		icDenied, err := h.Intercept(pluginapi.HookInterceptRequest{
			Hook:      pluginapi.InterceptModelContext,
			Phase:     pluginapi.PhaseBefore,
			SessionID: tc.sid,
			Payload:   json.RawMessage(`{"sections":[]}`),
		})
		if err != nil {
			t.Fatalf("%s: InterceptModelContext failed: %v", tc.name, err)
		}
		if len(icDenied.Patch) != 0 {
			t.Fatalf("%s: non-SSH session must receive empty InterceptModelContext patch, got %s", tc.name, string(icDenied.Patch))
		}
	}
	mu.Lock()
	callsAfterDenied := sshCallCount
	mu.Unlock()
	if callsAfterDenied != 0 {
		t.Fatalf("denied normal/empty session calls must not touch CapSSH, got %d calls", callsAfterDenied)
	}

	// 2. 测试 ssh_sessions 工具：仅 plume.ssh 专属会话放行，返回脱敏活跃会话与主机摘要，绝不含密码。
	sessOutcome, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		CallID:    "call-ssh-sessions-1",
		Tool:      ToolNameSessions,
		SessionID: sshAssistantSessID,
		Input:     json.RawMessage(`{"group":"prod","limit":20}`),
	})
	if err != nil {
		t.Fatalf("CallTool ssh_sessions failed: %v", err)
	}
	if sessOutcome.Result.IsError {
		t.Fatalf("ssh_sessions returned error result: %s", sessOutcome.Result.Content)
	}
	if strings.Contains(sessOutcome.Result.Content, secretPwd) || strings.Contains(strings.ToLower(sessOutcome.Result.Content), `"password"`) {
		t.Fatalf("ssh_sessions output must never expose password: %s", sessOutcome.Result.Content)
	}
	var parsedSessions sshSessionsToolOutput
	if err := json.Unmarshal([]byte(sessOutcome.Result.Content), &parsedSessions); err != nil {
		t.Fatalf("decode ssh_sessions JSON failed: %v", err)
	}
	if len(parsedSessions.ActiveSessions) != 1 || parsedSessions.ActiveSessions[0].ConnectionID != "conn-prod-1" ||
		len(parsedSessions.SavedHosts) != 1 || parsedSessions.SavedHosts[0].ID != "host-1" {
		t.Fatalf("unexpected ssh_sessions payload: %+v", parsedSessions)
	}

	// 3. 测试 ssh_run：操作员编辑命令后执行，验证默认超时读取 KV 配置（120s）、CallID 透传与字段完整。
	mu.Lock()
	runHandler = func(in pluginapi.SSHRunRequest) pluginapi.SSHRunResponse {
		return pluginapi.SSHRunResponse{
			ConnectionID:    in.ConnectionID,
			HostName:        "prod-web-01",
			User:            "ops",
			Addr:            "198.51.100.10:22",
			ProposedCommand: in.Command,
			ExecutedCommand: "systemctl status nginx --no-pager",
			Output:          "active (running)\n",
			ExitCode:        0,
			DurationMs:      42,
		}
	}
	mu.Unlock()

	runOutcome, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		CallID:    "call-ssh-run-1",
		Tool:      ToolNameRun,
		SessionID: sshAssistantSessID,
		Input:     json.RawMessage(`{"session_id":"conn-prod-1","command":"systemctl restart nginx"}`),
	})
	if err != nil || runOutcome.Result.IsError {
		t.Fatalf("ssh_run edited command failed: err=%v res=%+v", err, runOutcome.Result)
	}
	mu.Lock()
	gotReq := lastRunReq
	mu.Unlock()
	if gotReq.ConnectionID != "conn-prod-1" || gotReq.TimeoutSec != 120 || gotReq.CallID == "" {
		t.Fatalf("unexpected SSHRunRequest forwarded to host: %+v", gotReq)
	}
	var editedOut sshRunToolOutput
	if err := json.Unmarshal([]byte(runOutcome.Result.Content), &editedOut); err != nil {
		t.Fatalf("unmarshal ssh_run result: %v", err)
	}
	if editedOut.ProposedCommand != "systemctl restart nginx" ||
		editedOut.ExecutedCommand != "systemctl status nginx --no-pager" ||
		!editedOut.Edited || editedOut.ExitCode != 0 || editedOut.DurationMs != 42 ||
		!strings.Contains(editedOut.Output, "active (running)") {
		t.Fatalf("unexpected edited ssh_run output: %+v", editedOut)
	}

	// 4. 测试 ssh_run 兼容 connection_id 参数与拒绝场景。
	mu.Lock()
	runHandler = func(in pluginapi.SSHRunRequest) pluginapi.SSHRunResponse {
		return pluginapi.SSHRunResponse{
			ConnectionID:    in.ConnectionID,
			HostName:        "prod-web-01",
			ProposedCommand: in.Command,
			Denied:          true,
			DenyReason:      "operator rejected dangerous command",
		}
	}
	mu.Unlock()

	deniedOutcome, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		CallID:    "call-ssh-run-2",
		Tool:      ToolNameRun,
		SessionID: sshAssistantSessID,
		Input:     json.RawMessage(`{"connection_id":"conn-prod-1","command":"rm -rf /tmp/cache","timeout_sec":30}`),
	})
	if err != nil {
		t.Fatalf("ssh_run denied call failed: %v", err)
	}
	if !deniedOutcome.Result.IsError {
		t.Fatalf("expected denied ssh_run to set IsError=true")
	}
	var deniedOut sshRunToolOutput
	if err := json.Unmarshal([]byte(deniedOutcome.Result.Content), &deniedOut); err != nil {
		t.Fatalf("unmarshal denied result: %v", err)
	}
	if !deniedOut.Denied || deniedOut.DenyReason != "operator rejected dangerous command" {
		t.Fatalf("unexpected denied output: %+v", deniedOut)
	}

	// 5. 测试 ssh_run unknown 标志（超时/截断）：必须包含禁止自动重试警告。
	mu.Lock()
	runHandler = func(in pluginapi.SSHRunRequest) pluginapi.SSHRunResponse {
		return pluginapi.SSHRunResponse{
			ConnectionID:    in.ConnectionID,
			HostName:        "prod-web-01",
			ProposedCommand: in.Command,
			ExecutedCommand: in.Command,
			Output:          "partial output...",
			Unknown:         true,
			UnknownWhy:      "timeout",
			Truncated:       true,
			DurationMs:      30000,
		}
	}
	mu.Unlock()

	unkOutcome, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		CallID:    "call-ssh-run-3",
		Tool:      ToolNameRun,
		SessionID: sshAssistantSessID,
		Input:     json.RawMessage(`{"session_id":"conn-prod-1","command":"deploy.sh"}`),
	})
	if err != nil {
		t.Fatalf("ssh_run unknown call failed: %v", err)
	}
	if !unkOutcome.Result.IsError {
		t.Fatal("expected unknown ssh_run to set IsError=true")
	}
	var unkOut sshRunToolOutput
	if err := json.Unmarshal([]byte(unkOutcome.Result.Content), &unkOut); err != nil {
		t.Fatalf("unmarshal unknown result: %v", err)
	}
	if !unkOut.Unknown || unkOut.UnknownWhy != "timeout" || !unkOut.Truncated ||
		!strings.Contains(strings.ToUpper(unkOut.Warning), "NEVER") ||
		!strings.Contains(strings.ToLower(unkOut.Warning), "retry") {
		t.Fatalf("unexpected unknown ssh_run output: %+v", unkOut)
	}

	// 6. 测试 InterceptModelContext：仅 plume.ssh 会话注入运维角色约束与脱敏活跃会话列表，绝不含密码。
	icResp, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: sshAssistantSessID,
		Payload:   json.RawMessage(`{"sections":[]}`),
	})
	if err != nil {
		t.Fatalf("InterceptModelContext failed: %v", err)
	}
	var patch ModelContextPatch
	if err := json.Unmarshal(icResp.Patch, &patch); err != nil {
		t.Fatalf("decode model.context patch: %v", err)
	}
	if len(patch.AddSections) != 2 {
		t.Fatalf("expected 2 injected sections (role + active sessions), got %d: %+v", len(patch.AddSections), patch.AddSections)
	}
	roleText := patch.AddSections[0].Text
	for _, want := range []string{"ssh_sessions", "ssh_run", "password", "approval", "edit", "unknown", "retry"} {
		if !strings.Contains(strings.ToLower(roleText), want) {
			t.Fatalf("role section missing %q guidance: %s", want, roleText)
		}
	}
	liveText := patch.AddSections[1].Text
	if !strings.Contains(liveText, "conn-prod-1") || !strings.Contains(liveText, "prod-web-01") ||
		strings.Contains(liveText, secretPwd) {
		t.Fatalf("unexpected live sessions section: %s", liveText)
	}

	// 无活跃会话时仅注入静态角色段，并通过 RemoveSections 清理旧会话段。
	mu.Lock()
	sessionsReturn = nil
	mu.Unlock()
	icEmpty, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:      pluginapi.InterceptModelContext,
		Phase:     pluginapi.PhaseBefore,
		SessionID: sshAssistantSessID,
		Payload:   json.RawMessage(`{"sections":[]}`),
	})
	if err != nil {
		t.Fatalf("InterceptModelContext (empty) failed: %v", err)
	}
	var patchEmpty ModelContextPatch
	if err := json.Unmarshal(icEmpty.Patch, &patchEmpty); err != nil {
		t.Fatalf("decode empty model.context patch: %v", err)
	}
	if len(patchEmpty.AddSections) != 1 || patchEmpty.AddSections[0].ID != promptSectionRoleID {
		t.Fatalf("expected only role section when no live sessions, got %+v", patchEmpty)
	}
}

func TestNativeSettingsPersistenceAndLocaleSwitch(t *testing.T) {
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allSSHCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapSSH, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			switch req.Action {
			case pluginapi.SSHActionListHosts:
				return marshalCapData(t, pluginapi.SSHHostListResponse{
					Items: []pluginapi.SSHHostView{
						{ID: "h1", Name: "alpha", Group: "ops", Address: "198.51.100.1", Port: 22, User: "root"},
					},
					Groups: []string{"ops"},
					Total:  1,
					Limit:  50,
				}), nil
			case pluginapi.SSHActionListSessions:
				return marshalCapData(t, pluginapi.SSHSessionListResponse{Sessions: []pluginapi.SSHConnectionRef{}}), nil
			default:
				return pluginapi.CapabilityResult{Data: json.RawMessage(`{}`)}, nil
			}
		}),
	)

	// 1. 挂载设置页与原生侧栏槽位，默认语言为 zh-Hans；侧栏不再发布旧声明式文档。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: settingsSlotID,
		SlotID:    settingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI settings: %v", err)
	}
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: SidebarSlotID,
		SlotID:    SidebarSlotID,
		Kind:      pluginapi.UISlotPageSidebar,
		MountSeq:  1,
	}); err != nil {
		t.Fatalf("MountUI sidebar: %v", err)
	}
	pubSettings, docSettings := waitForPublishedDoc(t, h, "zh settings", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotNativeSettings && strings.Contains(doc.Title, "SSH")
	})

	// 2. 提交非法超时输入，应展示告警且不污染存储。
	if err := h.TriggerUIAction(makeUIActionReq(t, docSettings, pubSettings.Revision, actionSaveSettings, map[string]any{
		ctrlDefaultTimeoutSec: "9999",
	})); err != nil {
		t.Fatalf("TriggerUIAction invalid timeout: %v", err)
	}
	pubErr, docErr := waitForPublishedDoc(t, h, "invalid timeout callout", func(pub pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotNativeSettings && pub.Revision > pubSettings.Revision
	})
	if len(docErr.Nodes) == 0 || docErr.Nodes[0].Kind != uischema.NodeCallout || docErr.Nodes[0].Tone != uischema.ToneDanger {
		t.Fatalf("expected danger callout on invalid timeout, got %+v", docErr.Nodes)
	}

	// 3. 提交合法设置变更并验证写入插件 KV（CapStoreWrite）。
	if err := h.TriggerUIAction(makeUIActionReq(t, docErr, pubErr.Revision, actionSaveSettings, map[string]any{
		ctrlDefaultTimeoutSec: "180",
		ctrlAutoPauseMetrics:  false,
		ctrlTerminalFontSize:  "font_16",
	})); err != nil {
		t.Fatalf("TriggerUIAction save settings: %v", err)
	}
	rawStored, found := h.StoreValue(SettingsKVKey)
	if !found {
		t.Fatal("expected settings persisted in plugin KV store")
	}
	var savedCfg Settings
	if err := json.Unmarshal(rawStored, &savedCfg); err != nil {
		t.Fatalf("unmarshal stored settings: %v", err)
	}
	if savedCfg.DefaultTimeoutSec != 180 || savedCfg.AutoPauseMetricsOnBlur || savedCfg.TerminalFontSize != 16 {
		t.Fatalf("unexpected persisted settings: %+v", savedCfg)
	}

	// 4. 切换语言至 en，验证 native_settings 同步重推英文文档且绝不发布旧 page_sidebar 文档。
	if err := h.EmitStateSync(pluginapi.StateSyncBody{
		Scope: pluginapi.StateScopeLocale,
		Data:  json.RawMessage(`{"locale":"en"}`),
	}); err != nil {
		t.Fatalf("EmitStateSync en: %v", err)
	}
	waitForPublishedDoc(t, h, "en settings", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotNativeSettings && doc.Title == "SSH" && strings.Contains(doc.Subtitle, "Configure")
	})

	// 5. 切回 zh-Hans，验证中文文档恢复。
	if err := h.EmitStateSync(pluginapi.StateSyncBody{
		Scope: pluginapi.StateScopeLocale,
		Data:  json.RawMessage(`{"locale":"zh-Hans"}`),
	}); err != nil {
		t.Fatalf("EmitStateSync zh-Hans: %v", err)
	}
	waitForPublishedDoc(t, h, "zh settings restored", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotNativeSettings && doc.Title == "SSH 运维台"
	})
	for _, pub := range h.PublishedUIs() {
		if len(pub.Document) == 0 {
			continue
		}
		doc, err := uischema.DecodeDocument(pub.Document)
		if err != nil {
			t.Fatalf("DecodeDocument failed: %v", err)
		}
		if doc.Slot == uischema.SlotPageSidebar {
			t.Fatalf("page_sidebar 已切为原生视图，不得再发布声明式文档: %s", string(pub.Document))
		}
	}

	// 6. 重置默认设置并校验 KV 同步更新。
	pubCur, docCur := waitForPublishedDoc(t, h, "latest zh settings", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotNativeSettings && doc.Title == "SSH 运维台"
	})
	if err := h.TriggerUIAction(makeUIActionReq(t, docCur, pubCur.Revision, actionResetSettings, nil)); err != nil {
		t.Fatalf("TriggerUIAction reset settings: %v", err)
	}
	rawReset, ok := h.StoreValue(SettingsKVKey)
	if !ok {
		t.Fatal("expected reset settings in KV")
	}
	var resetCfg Settings
	if err := json.Unmarshal(rawReset, &resetCfg); err != nil {
		t.Fatalf("unmarshal reset settings: %v", err)
	}
	if resetCfg != DefaultSettings() {
		t.Fatalf("expected DefaultSettings after reset, got %+v", resetCfg)
	}
}
