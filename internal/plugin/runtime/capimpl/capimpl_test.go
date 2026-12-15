// capimpl_test.go 覆盖能力实现包公共测试夹具、插件配置/KV/会话存储、Vault 密钥隔离与状态变更回调测试。
package capimpl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/core/workspace/scratch"
	"plume/internal/infra/storage/vault"
	"plume/internal/plugin/harness"
	"plume/internal/plugin/host/capgate"
)

func assertPluginErrCode(t *testing.T, err error, want pluginapi.Code) *pluginapi.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with code %q, got nil", want)
	}
	var pe *pluginapi.Error
	if !errors.As(err, &pe) {
		t.Fatalf("expected *pluginapi.Error(%q), got %T: %v", want, err, err)
	}
	if pe.Code != want {
		t.Fatalf("error code = %q, want %q (msg=%q)", pe.Code, want, pe.Message)
	}
	return pe
}

func mustRaw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return b
}

// singleCallModel 首轮触发单次测试工具调用以进入真实 Agent.newTurnToolContext，次轮结束回合。
type singleCallModel struct {
	step atomic.Int32
}

func (m *singleCallModel) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	return m.StreamWithOptions(ctx, history, llm.StreamOptions{}, llm.StreamCallbacks{OnText: onText})
}

func (m *singleCallModel) StreamWithOptions(_ context.Context, _ []llm.Message, _ llm.StreamOptions, _ llm.StreamCallbacks) (llm.Message, error) {
	if m.step.Add(1) == 1 {
		return llm.Message{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "tool_use", ID: "call-live-1", Name: "capimpl_probe", Input: json.RawMessage(`{}`)}},
			StopReason: llm.StopToolUse,
		}, nil
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: "ok"}},
		StopReason: llm.StopDone,
	}, nil
}

type probeTool struct {
	run func(ctx context.Context, tc *agent.ToolContext)
}

func (probeTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{Name: "capimpl_probe", Description: "test probe"}
}
func (probeTool) ReadOnly() bool { return true }
func (p probeTool) Execute(ctx context.Context, tc *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
	p.run(ctx, tc)
	return agent.ToolOutput{Content: "done"}
}

// runWithAgentToolContext 借真实 Agent.SendTurn 构造带完整 Approver / HumanRequester / Scratch / FileChanges 的 ToolContext。
func runWithAgentToolContext(
	t *testing.T,
	scope workspace.Scope,
	perm agent.PermissionMode,
	readOnly bool,
	approver agent.Approver,
	humanReq workflow.HumanRequester,
	fn func(ctx context.Context, tc *agent.ToolContext),
) {
	t.Helper()
	ctx := context.Background()
	dbDir := t.TempDir()
	store, err := session.Open(ctx, filepath.Join(dbDir, "sessions.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer store.Close()
	sess, err := store.CreateInProject(ctx, "proj-1", scope.CWD)
	if err != nil {
		t.Fatalf("CreateInProject: %v", err)
	}

	scratchMgr := scratch.NewManager(scope.DataDir)
	fcMgr := filechanges.NewManager(scope.DataDir)

	var invoked atomic.Bool
	reg := agent.NewRegistry()
	reg.RegisterTool(probeTool{run: func(callCtx context.Context, tc *agent.ToolContext) {
		invoked.Store(true)
		if tc.Scratch == nil {
			tc.Scratch = scratchMgr
		}
		if tc.Artifacts == nil {
			tc.Artifacts = scratchMgr.Artifacts()
		}
		if tc.FileChanges == nil {
			tc.FileChanges = fcMgr
		}
		fn(callCtx, tc)
	}})
	ag := agent.NewKernel(store, reg)
	ag.SetScratchManager(scratchMgr)

	_, err = harness.NewDefaultHarness(ag).RunTurn(ctx, &singleCallModel{}, agent.TurnRequest{
		SessionID:      sess.ID,
		Text:           "run probe",
		Scope:          scope,
		Permission:     perm,
		Approver:       approver,
		HumanRequester: humanReq,
		Prompt:         agent.PromptConfig{ReadOnly: readOnly},
	}, agent.TurnCallbacks{})
	if err != nil {
		t.Fatalf("SendTurn: %v", err)
	}
	if !invoked.Load() {
		t.Fatal("probe tool was not invoked")
	}
}

func TestStorageSettingsStoreSessionAndCleanup(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	r := New(Config{DataDir: dataDir})
	callerA := capgate.CallerIdentity{PluginID: "com.example.alpha"}
	callerB := capgate.CallerIdentity{PluginID: "com.example.beta"}

	// settings: set / get / all / delete + 0600 权限 + 越权动作拒绝 + pluginID 防穿越。
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: callerA, Capability: pluginapi.CapSettingsWrite, Action: "set",
		Payload: mustRaw(t, map[string]any{"key": "theme", "value": "warm"}),
	}); err != nil {
		t.Fatalf("settings.set: %v", err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(dataDir, "plugin-data", callerA.PluginID, "settings.json"))
		if err != nil {
			t.Fatalf("stat settings.json: %v", err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("settings.json mode = %o, want 0600", st.Mode().Perm())
		}
	}
	raw, err := r.Invoke(ctx, capgate.Request{
		Caller: callerA, Capability: pluginapi.CapSettingsRead, Action: "get",
		Payload: mustRaw(t, map[string]string{"key": "theme"}),
	})
	if err != nil {
		t.Fatalf("settings.get: %v", err)
	}
	var gotKV struct {
		Found bool   `json:"found"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &gotKV); err != nil || !gotKV.Found || gotKV.Value != "warm" {
		t.Fatalf("unexpected settings.get: %s err=%v", raw, err)
	}
	rawAll, err := r.Invoke(ctx, capgate.Request{Caller: callerA, Capability: pluginapi.CapSettingsRead, Action: "all"})
	if err != nil || !strings.Contains(string(rawAll), `"theme"`) {
		t.Fatalf("unexpected settings.all: %s err=%v", rawAll, err)
	}
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: callerA, Capability: pluginapi.CapSettingsRead, Action: "set",
		Payload: mustRaw(t, map[string]any{"key": "x", "value": 1}),
	}); err == nil {
		t.Fatal("settings.read must reject set")
	} else {
		assertPluginErrCode(t, err, pluginapi.CodePermissionDenied)
	}
	for _, badID := range []string{"", "../escape", "a/b", "com..evil"} {
		_, err := r.Invoke(ctx, capgate.Request{
			Caller: capgate.CallerIdentity{PluginID: badID}, Capability: pluginapi.CapSettingsRead, Action: "all",
		})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument)
	}
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: callerA, Capability: pluginapi.CapSettingsWrite, Action: "delete",
		Payload: mustRaw(t, map[string]string{"key": "theme"}),
	}); err != nil {
		t.Fatalf("settings.delete: %v", err)
	}

	// store: set / list(prefix) / delete。
	for k, v := range map[string]any{"p:1": 1, "p:2": 2, "q:1": 3} {
		if _, err := r.Invoke(ctx, capgate.Request{
			Caller: callerA, Capability: pluginapi.CapStoreWrite, Action: "set",
			Payload: mustRaw(t, map[string]any{"key": k, "value": v}),
		}); err != nil {
			t.Fatalf("store.set %s: %v", k, err)
		}
	}
	rawList, err := r.Invoke(ctx, capgate.Request{
		Caller: callerA, Capability: pluginapi.CapStoreRead, Action: "list",
		Payload: mustRaw(t, map[string]string{"prefix": "p:"}),
	})
	if err != nil {
		t.Fatalf("store.list: %v", err)
	}
	var listRes struct {
		Keys []string `json:"keys"`
	}
	if err := json.Unmarshal(rawList, &listRes); err != nil || len(listRes.Keys) != 2 {
		t.Fatalf("unexpected store.list: %s err=%v", rawList, err)
	}

	// session_store + DeleteSessionData 跨插件清理与非法 sessionID 拒绝。
	for _, c := range []capgate.CallerIdentity{callerA, callerB} {
		for _, sid := range []string{"sess-1", "sess-2"} {
			if _, err := r.Invoke(ctx, capgate.Request{
				Caller: c, Capability: pluginapi.CapSessionStoreWrite, Action: "set", SessionID: sid,
				Payload: mustRaw(t, map[string]any{"key": "cursor", "value": sid}),
			}); err != nil {
				t.Fatalf("session_store.set: %v", err)
			}
		}
	}
	_, badSessErr := r.Invoke(ctx, capgate.Request{
		Caller: callerA, Capability: pluginapi.CapSessionStoreRead, Action: "list", SessionID: "../escape",
	})
	assertPluginErrCode(t, badSessErr, pluginapi.CodeInvalidArgument)

	if err := r.DeleteSessionData("sess-1"); err != nil {
		t.Fatalf("DeleteSessionData: %v", err)
	}
	for _, c := range []capgate.CallerIdentity{callerA, callerB} {
		if _, err := os.Stat(filepath.Join(dataDir, "plugin-data", c.PluginID, "session-store", "sess-1.json")); !os.IsNotExist(err) {
			t.Fatalf("expected sess-1.json deleted for %s, err=%v", c.PluginID, err)
		}
		if _, err := os.Stat(filepath.Join(dataDir, "plugin-data", c.PluginID, "session-store", "sess-2.json")); err != nil {
			t.Fatalf("expected sess-2.json preserved for %s, err=%v", c.PluginID, err)
		}
	}
}

func TestSecretsVaultPluginIsolationAndNilVault(t *testing.T) {
	ctx := context.Background()
	rNil := New(Config{DataDir: t.TempDir()})
	_, err := rNil.Invoke(ctx, capgate.Request{
		Caller: capgate.CallerIdentity{PluginID: "com.example.a"}, Capability: pluginapi.CapSecretsSeal, Action: "seal",
		Payload: mustRaw(t, map[string]string{"plaintext": "tok"}),
	})
	assertPluginErrCode(t, err, pluginapi.CodeUnsupported)

	dataDir := t.TempDir()
	r := New(Config{DataDir: dataDir, Vault: vault.New(dataDir)})
	callerA := capgate.CallerIdentity{PluginID: "com.example.alpha"}
	callerB := capgate.CallerIdentity{PluginID: "com.example.beta"}

	rawSeal, err := r.Invoke(ctx, capgate.Request{
		Caller: callerA, Capability: pluginapi.CapSecretsSeal, Action: "seal",
		Payload: mustRaw(t, map[string]string{"plaintext": "super-secret-token"}),
	})
	if err != nil {
		t.Fatalf("secrets.seal: %v", err)
	}
	var sealed struct {
		Sealed string `json:"sealed"`
	}
	if err := json.Unmarshal(rawSeal, &sealed); err != nil || sealed.Sealed == "" {
		t.Fatalf("unexpected seal response: %s", rawSeal)
	}

	rawPlain, err := r.Invoke(ctx, capgate.Request{
		Caller: callerA, Capability: pluginapi.CapSecretsUnseal, Action: "unseal",
		Payload: mustRaw(t, map[string]string{"sealed": sealed.Sealed}),
	})
	if err != nil {
		t.Fatalf("secrets.unseal by owner: %v", err)
	}
	var unsealed struct {
		Plaintext string `json:"plaintext"`
	}
	if err := json.Unmarshal(rawPlain, &unsealed); err != nil || unsealed.Plaintext != "super-secret-token" {
		t.Fatalf("unexpected unseal: %s err=%v", rawPlain, err)
	}

	// 插件 B 不得解密插件 A 加密的密文。
	_, crossErr := r.Invoke(ctx, capgate.Request{
		Caller: callerB, Capability: pluginapi.CapSecretsUnseal, Action: "unseal",
		Payload: mustRaw(t, map[string]string{"sealed": sealed.Sealed}),
	})
	assertPluginErrCode(t, crossErr, pluginapi.CodePermissionDenied)
}

func TestStorageOnStateChangedCallback(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	type stateEvent struct {
		pluginID, scope, sessionID, key string
	}
	var events []stateEvent
	var r *Router
	r = New(Config{
		DataDir: dataDir,
		OnStateChanged: func(pluginID, scope, sessionID, key string) {
			events = append(events, stateEvent{pluginID: pluginID, scope: scope, sessionID: sessionID, key: key})
			// 验证回调在文件锁释放后触发：重入读取同一插件 settings 不死锁。
			if scope == "settings" {
				_, _ = r.Invoke(ctx, capgate.Request{
					Caller: capgate.CallerIdentity{PluginID: pluginID}, Capability: pluginapi.CapSettingsRead, Action: "all",
				})
			}
		},
	})
	caller := capgate.CallerIdentity{PluginID: "com.example.sync"}

	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapSettingsWrite, Action: "set",
		Payload: mustRaw(t, map[string]any{"key": "theme", "value": "dark"}),
	}); err != nil {
		t.Fatalf("settings.set: %v", err)
	}
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapStoreWrite, Action: "set",
		Payload: mustRaw(t, map[string]any{"key": "cursor", "value": 42}),
	}); err != nil {
		t.Fatalf("store.set: %v", err)
	}
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapSessionStoreWrite, Action: "set", SessionID: "sess-sync",
		Payload: mustRaw(t, map[string]any{"key": "draft", "value": "hi"}),
	}); err != nil {
		t.Fatalf("session_store.set: %v", err)
	}
	// 删除不存在键不应触发，删除存在键应触发。
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapStoreWrite, Action: "delete",
		Payload: mustRaw(t, map[string]string{"key": "missing"}),
	}); err != nil {
		t.Fatalf("store.delete missing: %v", err)
	}
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapSessionStoreWrite, Action: "delete", SessionID: "sess-sync",
		Payload: mustRaw(t, map[string]string{"key": "draft"}),
	}); err != nil {
		t.Fatalf("session_store.delete: %v", err)
	}
	// 只读操作不应触发。
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapStoreRead, Action: "list",
	}); err != nil {
		t.Fatalf("store.list: %v", err)
	}

	want := []stateEvent{
		{pluginID: "com.example.sync", scope: "settings", sessionID: "", key: "theme"},
		{pluginID: "com.example.sync", scope: "store", sessionID: "", key: "cursor"},
		{pluginID: "com.example.sync", scope: "session_store", sessionID: "sess-sync", key: "draft"},
		{pluginID: "com.example.sync", scope: "session_store", sessionID: "sess-sync", key: "draft"},
	}
	if len(events) != len(want) {
		t.Fatalf("OnStateChanged events = %+v, want %+v", events, want)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Fatalf("OnStateChanged[%d] = %+v, want %+v", i, events[i], want[i])
		}
	}
}

func TestClearSessionStoreMultiPluginAndStateSync(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	type stateEvent struct {
		pluginID, scope, sessionID, key string
	}
	var events []stateEvent
	var r *Router
	r = New(Config{
		DataDir: dataDir,
		OnStateChanged: func(pluginID, scope, sessionID, key string) {
			events = append(events, stateEvent{pluginID: pluginID, scope: scope, sessionID: sessionID, key: key})
			// 验证回调在文件锁释放后触发：重入查询 session_store 不会死锁。
			if scope == "sessionStore" {
				_, _ = r.Invoke(ctx, capgate.Request{
					Caller: capgate.CallerIdentity{PluginID: pluginID}, Capability: pluginapi.CapSessionStoreRead, Action: "list", SessionID: sessionID,
				})
			}
		},
	})
	callerA := capgate.CallerIdentity{PluginID: "com.example.alpha"}
	callerB := capgate.CallerIdentity{PluginID: "com.example.beta"}
	callerC := capgate.CallerIdentity{PluginID: "com.example.gamma"}

	for _, req := range []struct {
		caller capgate.CallerIdentity
		sid    string
		key    string
	}{
		{callerA, "sess-target", "cursor"},
		{callerA, "sess-keep", "cursor"},
		{callerB, "sess-target", "thread"},
		{callerC, "sess-keep", "other"},
	} {
		if _, err := r.Invoke(ctx, capgate.Request{
			Caller: req.caller, Capability: pluginapi.CapSessionStoreWrite, Action: "set", SessionID: req.sid,
			Payload: mustRaw(t, map[string]any{"key": req.key, "value": "v1"}),
		}); err != nil {
			t.Fatalf("session_store.set %s/%s: %v", req.caller.PluginID, req.sid, err)
		}
	}
	events = nil

	affected, err := r.ClearSessionStore(ctx, "sess-target")
	if err != nil {
		t.Fatalf("ClearSessionStore: %v", err)
	}
	if len(affected) != 2 || affected[0] != callerA.PluginID || affected[1] != callerB.PluginID {
		t.Fatalf("affected = %v, want [%s %s]", affected, callerA.PluginID, callerB.PluginID)
	}
	wantEvents := []stateEvent{
		{pluginID: callerA.PluginID, scope: "sessionStore", sessionID: "sess-target", key: ""},
		{pluginID: callerB.PluginID, scope: "sessionStore", sessionID: "sess-target", key: ""},
	}
	if len(events) != len(wantEvents) || events[0] != wantEvents[0] || events[1] != wantEvents[1] {
		t.Fatalf("OnStateChanged events = %+v, want %+v", events, wantEvents)
	}
	for _, pid := range []string{callerA.PluginID, callerB.PluginID} {
		if _, err := os.Stat(filepath.Join(dataDir, "plugin-data", pid, "session-store", "sess-target.json")); !os.IsNotExist(err) {
			t.Fatalf("expected sess-target.json removed for %s, err=%v", pid, err)
		}
	}
	for _, pid := range []string{callerA.PluginID, callerC.PluginID} {
		if _, err := os.Stat(filepath.Join(dataDir, "plugin-data", pid, "session-store", "sess-keep.json")); err != nil {
			t.Fatalf("expected sess-keep.json preserved for %s, err=%v", pid, err)
		}
	}

	// 二次清理同一会话应幂等返回空列表且不重复触发回调。
	events = nil
	affectedAgain, err := r.ClearSessionStore(ctx, "sess-target")
	if err != nil || len(affectedAgain) != 0 || len(events) != 0 {
		t.Fatalf("second ClearSessionStore = (%v, %v) events=%+v, want empty", affectedAgain, err, events)
	}

	if _, err := r.ClearSessionStore(ctx, "../escape"); err == nil {
		t.Fatal("expected invalid sessionId rejected")
	} else {
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := r.ClearSessionStore(cancelCtx, "sess-keep"); err == nil {
		t.Fatal("expected cancelled context rejected")
	} else {
		assertPluginErrCode(t, err, pluginapi.CodeCancelled)
	}
}

func TestHumanRequestActionURLAndLabelValidation(t *testing.T) {
	ctx := context.Background()
	r := New(Config{DataDir: t.TempDir()})
	caller := capgate.CallerIdentity{PluginID: "com.example.verify"}

	var seenReqs []workflow.HumanRequest
	tc := &agent.ToolContext{
		SessionID: "sess-human",
		CallID:    "call-human",
		HumanRequester: func(_ context.Context, req workflow.HumanRequest) (workflow.HumanResponse, error) {
			seenReqs = append(seenReqs, req)
			return workflow.HumanResponse{Payload: mustRaw(t, map[string]any{"answer": "done"})}, nil
		},
	}
	r.BindCall(tc.CallID, caller.PluginID, "", 0, tc)
	defer r.UnbindCall(tc.CallID)

	// 1. 顶层合法 actionUrl + actionLabel 与字符串选项一起规范化写入 AskUserPayload JSON。
	raw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapHumanRequest, Action: "ask", CallID: tc.CallID,
		Payload: mustRaw(t, map[string]any{
			"question":    "Complete browser sign-in",
			"options":     []string{"Completed", "Cancel"},
			"actionUrl":   "https://auth.example.com/device?code=ABCD",
			"actionLabel": "Open verification page",
		}),
	})
	if err != nil || !strings.Contains(string(raw), `"answered":true`) {
		t.Fatalf("human.request valid action failed: %s err=%v", raw, err)
	}
	if len(seenReqs) != 1 {
		t.Fatalf("expected 1 human request, got %d", len(seenReqs))
	}
	var gotPayload struct {
		Question    string `json:"question"`
		ActionURL   string `json:"actionUrl"`
		ActionLabel string `json:"actionLabel"`
		Options     []struct {
			Label string `json:"label"`
		} `json:"options"`
	}
	if err := json.Unmarshal(seenReqs[0].Payload, &gotPayload); err != nil {
		t.Fatalf("unmarshal forwarded payload: %v raw=%s", err, seenReqs[0].Payload)
	}
	if gotPayload.Question != "Complete browser sign-in" ||
		gotPayload.ActionURL != "https://auth.example.com/device?code=ABCD" ||
		gotPayload.ActionLabel != "Open verification page" ||
		len(gotPayload.Options) != 2 || gotPayload.Options[0].Label != "Completed" {
		t.Fatalf("unexpected forwarded AskUserPayload: %+v", gotPayload)
	}

	// 2. 顶层 actionUrl/actionLabel 写入嵌套 payload 对象。
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapHumanRequest, Action: "ask", CallID: tc.CallID,
		Payload: mustRaw(t, map[string]any{
			"question":    "Verify account",
			"actionUrl":   "https://example.com/verify",
			"actionLabel": "Verify",
			"payload": map[string]any{
				"question":      "Verify account",
				"selectionMode": "single",
				"options":       []map[string]any{{"label": "Done"}},
			},
		}),
	}); err != nil {
		t.Fatalf("human.request nested payload merge failed: %v", err)
	}
	var merged struct {
		SelectionMode string `json:"selectionMode"`
		ActionURL     string `json:"actionUrl"`
		ActionLabel   string `json:"actionLabel"`
	}
	if err := json.Unmarshal(seenReqs[1].Payload, &merged); err != nil ||
		merged.SelectionMode != "single" || merged.ActionURL != "https://example.com/verify" || merged.ActionLabel != "Verify" {
		t.Fatalf("unexpected merged payload: %+v raw=%s err=%v", merged, seenReqs[1].Payload, err)
	}

	// 3. 顶层或嵌套非法 actionUrl / actionLabel 必须在进入 HumanRequester 前拒绝。
	beforeBad := len(seenReqs)
	badPayloads := []map[string]any{
		{"question": "q", "actionUrl": "http://example.com/auth"},
		{"question": "q", "actionUrl": "https://user:pass@example.com/auth"},
		{"question": "q", "actionUrl": "https:///no-host"},
		{"question": "q", "actionUrl": "https://example.com/a\r\nb"},
		{"question": "q", "actionUrl": "https://example.com/" + strings.Repeat("a", 2040)},
		{"question": "q", "actionLabel": strings.Repeat("x", 81)},
		{"question": "q", "actionLabel": "bad\nlabel"},
		{"question": "q", "payload": map[string]any{"question": "q", "actionUrl": "javascript:alert(1)"}},
		{"question": "q", "payload": map[string]any{"question": "q", "actionUrl": 123}},
		{"question": "q", "payload": map[string]any{"question": "q", "actionLabel": strings.Repeat("y", 81)}},
	}
	for i, bp := range badPayloads {
		_, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapHumanRequest, Action: "ask", CallID: tc.CallID,
			Payload: mustRaw(t, bp),
		})
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument)
		if len(seenReqs) != beforeBad {
			t.Fatalf("invalid payload #%d must not reach HumanRequester", i)
		}
	}
}

func TestClearSessionStoreForPluginSharesLockAndIsolatesOtherPlugins(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	var notifiedMu sync.Mutex
	var notified []string
	r := New(Config{
		DataDir: dataDir,
		OnStateChanged: func(pluginID, scope, sessionID, _ string) {
			notifiedMu.Lock()
			notified = append(notified, pluginID+":"+scope+":"+sessionID)
			notifiedMu.Unlock()
		},
	})

	callerA := capgate.CallerIdentity{PluginID: "com.example.eng-a"}
	callerB := capgate.CallerIdentity{PluginID: "com.example.notes"}
	setKV := func(c capgate.CallerIdentity, sid, k, v string) {
		t.Helper()
		_, err := r.Invoke(ctx, capgate.Request{
			Caller:     c,
			Capability: pluginapi.CapSessionStoreWrite,
			Action:     "set",
			SessionID:  sid,
			Payload:    mustRaw(t, map[string]any{"key": k, "value": v}),
		})
		if err != nil {
			t.Fatalf("set %s/%s failed: %v", c.PluginID, k, err)
		}
	}
	setKV(callerA, "sess-1", "thread", "t-1")
	setKV(callerB, "sess-1", "note", "keep-me")

	// 仅清理 com.example.eng-a，不得误删 com.example.notes 的 session_store。
	removed, err := r.ClearSessionStoreForPlugin(ctx, callerA.PluginID, "sess-1")
	if err != nil || !removed {
		t.Fatalf("ClearSessionStoreForPlugin failed: removed=%v err=%v", removed, err)
	}
	getB, err := r.Invoke(ctx, capgate.Request{
		Caller:     callerB,
		Capability: pluginapi.CapSessionStoreRead,
		Action:     "get",
		SessionID:  "sess-1",
		Payload:    mustRaw(t, map[string]any{"key": "note"}),
	})
	if err != nil || !strings.Contains(string(getB), "keep-me") {
		t.Fatalf("other plugin session_store was damaged: %s err=%v", string(getB), err)
	}

	// 并发写入与定向删除共用文件锁，验证在 -race 下无竞态。
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 15; j++ {
				_, _ = r.Invoke(ctx, capgate.Request{
					Caller:     callerA,
					Capability: pluginapi.CapSessionStoreWrite,
					Action:     "set",
					SessionID:  "sess-race",
					Payload:    mustRaw(t, map[string]any{"key": "k", "value": idx*100 + j}),
				})
			}
		}(i)
		go func() {
			defer wg.Done()
			for j := 0; j < 15; j++ {
				_, _ = r.ClearSessionStoreForPlugin(ctx, callerA.PluginID, "sess-race")
			}
		}()
	}
	wg.Wait()
}

func TestRouterStoreKeyReadWriteAndImportLegacySettings(t *testing.T) {
	dataDir := t.TempDir()
	var (
		notifiedMu sync.Mutex
		notified   []string
	)
	var r *Router
	r = New(Config{
		DataDir: dataDir,
		OnStateChanged: func(pluginID, scope, sessionID, key string) {
			// 在回调内重入读取同一 store 文件，验证通知确实在文件锁外触发，不会死锁。
			if _, ok, err := r.ReadStoreKey(pluginID, key); err != nil || !ok {
				t.Errorf("reentrant ReadStoreKey(%s,%s) failed: ok=%v err=%v", pluginID, key, ok, err)
			}
			notifiedMu.Lock()
			notified = append(notified, pluginID+":"+scope+":"+sessionID+":"+key)
			notifiedMu.Unlock()
		},
	})

	if err := r.WriteStoreKey("plume.keep", "settings", json.RawMessage(`{"v":1}`)); err != nil {
		t.Fatalf("WriteStoreKey: %v", err)
	}
	if err := r.WriteStoreKey("../bad", "settings", json.RawMessage(`{}`)); err == nil {
		t.Fatal("WriteStoreKey must reject unsafe pluginID")
	} else {
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument)
	}
	if err := r.WriteStoreKey("plume.keep", "settings", json.RawMessage(`{bad`)); err == nil {
		t.Fatal("WriteStoreKey must reject invalid JSON")
	} else {
		assertPluginErrCode(t, err, pluginapi.CodeInvalidArgument)
	}

	imported, err := r.ImportLegacySettings(map[string]json.RawMessage{
		"plume.zeta":  json.RawMessage(`{"z":2}`),
		"plume.alpha": json.RawMessage(`{"a":1}`),
		"plume.keep":  json.RawMessage(`{"v":999}`),
		"../escape":   json.RawMessage(`{"bad":true}`),
		"plume.nil":   nil,
		"plume.null":  json.RawMessage(` null `),
		"plume.bad":   json.RawMessage(`not-json`),
	})
	if err != nil || imported != 2 {
		t.Fatalf("ImportLegacySettings got imported=%d err=%v, want 2, nil", imported, err)
	}

	compact := func(raw json.RawMessage) string {
		t.Helper()
		var buf bytes.Buffer
		if err := json.Compact(&buf, raw); err != nil {
			t.Fatalf("compact json %q: %v", string(raw), err)
		}
		return buf.String()
	}
	gotKeep, ok, err := r.ReadStoreKey("plume.keep", "settings")
	if err != nil || !ok || compact(gotKeep) != `{"v":1}` {
		t.Fatalf("existing settings overwritten: got=%s ok=%v err=%v", gotKeep, ok, err)
	}
	gotAlpha, ok, err := r.ReadStoreKey("plume.alpha", "settings")
	if err != nil || !ok || compact(gotAlpha) != `{"a":1}` {
		t.Fatalf("plume.alpha not imported: got=%s ok=%v err=%v", gotAlpha, ok, err)
	}
	gotZeta, ok, err := r.ReadStoreKey("plume.zeta", "settings")
	if err != nil || !ok || compact(gotZeta) != `{"z":2}` {
		t.Fatalf("plume.zeta not imported: got=%s ok=%v err=%v", gotZeta, ok, err)
	}
	if _, ok, err := r.ReadStoreKey("plume.null", "settings"); err != nil || ok {
		t.Fatalf("JSON null legacy setting must be skipped, got ok=%v err=%v", ok, err)
	}

	// 验证按排序顺序触发了 onStateChanged（先 WriteStoreKey 的 plume.keep，再排序后的 alpha、zeta）。
	notifiedMu.Lock()
	gotNotified := append([]string(nil), notified...)
	notifiedMu.Unlock()
	wantNotified := []string{
		"plume.keep:store::settings",
		"plume.alpha:store::settings",
		"plume.zeta:store::settings",
	}
	if strings.Join(gotNotified, ",") != strings.Join(wantNotified, ",") {
		t.Fatalf("unexpected OnStateChanged order: got=%v want=%v", gotNotified, wantNotified)
	}

	// 再次导入不覆盖且不触发多余通知。
	imported2, err := r.ImportLegacySettings(map[string]json.RawMessage{
		"plume.alpha": json.RawMessage(`{"a":99}`),
		"plume.zeta":  json.RawMessage(`{"z":99}`),
	})
	if err != nil || imported2 != 0 {
		t.Fatalf("second ImportLegacySettings got imported=%d err=%v, want 0, nil", imported2, err)
	}
}
