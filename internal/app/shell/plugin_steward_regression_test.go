// plugin_steward_regression_test.go 验证单会话代管来源显示、停止隔离和落盘。
package shell

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"

	"plume/internal/app/shell/pluginops/capabilities"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/plugin/host/capgate"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
)

func TestSessionStewardUIAndStopIsolation(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	first, err := h.store.CreateWithOptions(ctx, session.CreateOptions{Title: "managed first", Steward: "com.example.fixture"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.store.CreateWithOptions(ctx, session.CreateOptions{Title: "managed second", Steward: "com.example.fixture"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.store.AppendRecord(ctx, first.ID, session.Record{FromPlugin: "com.example.fixture", Delivery: &session.RecordDeliveryMeta{Kind: "steward", FromPlugin: "com.example.fixture"}, Message: llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "relayed prompt"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.Append(ctx, first.ID, llm.Message{Role: llm.RoleAssistant, StopReason: llm.StopToolUse, Content: []llm.Content{{Type: "tool_use", ID: "answered-question", Name: "ask_user", Input: json.RawMessage(`{"question":"synthetic question"}`)}}}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.Append(ctx, first.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "tool_result", ToolUseID: "answered-question", Name: "ask_user", Result: "ok", AnsweredBy: "com.example.fixture"}}}); err != nil {
		t.Fatal(err)
	}
	h.app.Sessions, err = h.store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.app.sessions.OpenSession(first.ID)
	h.applyUntil("managed session loaded", func() bool { return !h.app.CurrentView().Loading })
	h.settle()
	if !h.tester.HasText("由 com.example.fixture 转话，来源未经本机用户核实") {
		t.Fatalf("转话未渲染来源 %q", h.tester.Texts())
	}
	if !h.tester.HasText("由 com.example.fixture 代答") {
		t.Fatalf("历史代答注脚缺失 %q", h.tester.Texts())
	}
	if !h.tester.HasText("停止代管") || !h.tester.HasText("com.example.fixture") {
		t.Fatalf("单会话代管标记缺失 %q", h.tester.Texts())
	}
	sessions.StopSessionSteward(&h.app.App, &h.app.sidebar.sessions, first.ID)
	h.applyUntil("single stewardship cleared", func() bool { sum, ok := h.app.FindSession(first.ID); return ok && sum.Steward == "" })
	saved, err := h.store.Get(ctx, first.ID)
	if err != nil || saved.Steward != "" {
		t.Fatalf("停止未落盘 %+v %v", saved, err)
	}
	other, err := h.store.Get(ctx, second.ID)
	if err != nil || other.Steward != "com.example.fixture" {
		t.Fatalf("影响其他会话 %+v %v", other, err)
	}
}

func TestSessionStewardGateAndTrustedPersistence(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	runtime := pluginruntime.New(h.app.DataDir, nil)
	t.Cleanup(func() {
		if err := runtime.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	backend := capabilities.NewBackend(capabilities.BackendDeps{
		RT:       h.app.RT,
		PluginRT: runtime,
		Store:    h.store,
		DataDir:  h.app.DataDir,
	})
	desktop := capabilities.NewDesktop(backend, capabilities.DesktopDeps{
		App:            &h.app.App,
		Steward:        h.app.steward,
		SendToSession:  h.app.turns.SendToSession,
		StopSession:    h.app.turns.StopSession,
		ReloadSessions: h.app.sessions.ReloadSessions,
	})
	unregCap, err := capabilities.Bind(capabilities.BindOptions{
		Backend: backend,
		Desktop: desktop,
		Steward: h.app.steward,
	})
	if err != nil {
		t.Fatalf("capabilities.Bind failed: %v", err)
	}
	t.Cleanup(unregCap)
	caller := capgate.CallerIdentity{PluginID: "com.example.fixture", Manage: pluginapi.StewardManageSessions, Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapSessionsSubsession}, {Name: pluginapi.CapSessionManage}}}
	gate := capgate.NewGate(runtime.CapRouter(), capgate.QuotaConfig{})
	gate.SetSessionSteward(func(ctx context.Context, pid, sid string) bool {
		summary, err := h.store.Get(ctx, sid)
		return err == nil && summary.Steward == pid
	})
	invoke := func(request capgate.Request) (json.RawMessage, error) {
		type outcome struct {
			data json.RawMessage
			err  error
		}
		done := make(chan outcome, 1)
		go func() { data, err := gate.Invoke(ctx, request); done <- outcome{data: data, err: err} }()
		var result outcome
		h.applyUntil("capability completed", func() bool {
			select {
			case result = <-done:
				return true
			default:
				return false
			}
		})
		return result.data, result.err
	}
	raw, err := invoke(capgate.Request{Caller: caller, Capability: pluginapi.CapSessionsSubsession, Action: "launch", Payload: json.RawMessage(`{"Title":"trusted managed","Steward":"com.example.forged"}`)})
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	summary, err := h.store.Get(ctx, result.SessionID)
	if err != nil || summary.Steward != caller.PluginID {
		t.Fatalf("可信归属未落盘 %+v %v %s", summary, err, raw)
	}
	decisions := make(chan agent.ApprovalDecision, 1)
	answerer := ""
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{{Kind: statewf.RequestKindApproval, Req: agent.ApprovalRequest{ID: "approval-1", SessionID: summary.ID, ToolName: "bash", RecordAnswerer: func(pid string) { answerer = pid }}, RespCh: decisions}}
	request := capgate.Request{Caller: caller, Capability: pluginapi.CapSessionManage, Action: "respond", SessionID: summary.ID, Payload: json.RawMessage(`{"approvalId":"approval-1","decision":"allow_once"}`)}
	if _, err := invoke(request); err != nil {
		t.Fatal(err)
	}
	if answerer != caller.PluginID {
		t.Fatalf("审批缺失代答来源 %q", answerer)
	}
	other := request
	other.Caller.PluginID = "com.example.other"
	if _, err := invoke(other); err == nil {
		t.Fatal("跨插件代答被放行")
	}
	if _, err := h.store.StopSteward(ctx, summary.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(request); err == nil {
		t.Fatal("停止单会话代管后仍可代答")
	}
}

func TestHostPlanServiceUsesStoredPlanAndOpensPanel(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	summary, err := h.store.CreateWithOptions(ctx, session.CreateOptions{Title: "plan fixture"})
	if err != nil {
		t.Fatal(err)
	}
	details, _ := json.Marshal(workflow.PlanDetails{PlanID: "plan-fixture", Title: "Stored fixture plan", Plan: "# Stored fixture plan\n\n- Verify host service", Status: "approved"})
	if err := h.store.Append(ctx, summary.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "tool_result", Name: "submit_plan", ToolUseID: "plan-call", Details: details}}}); err != nil {
		t.Fatal(err)
	}
	rt := pluginruntime.New(h.app.DataDir, h.app.RT.Dispatch)
	t.Cleanup(func() {
		if err := rt.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	backend := capabilities.NewBackend(capabilities.BackendDeps{
		RT:       h.app.RT,
		PluginRT: rt,
		Store:    h.store,
		DataDir:  h.app.DataDir,
	})
	desktop := capabilities.NewDesktop(backend, capabilities.DesktopDeps{
		App:     &h.app.App,
		Steward: h.app.steward,
		OpenPlanPanel: func(sid, reqID, title, filePath, md string) {
			turnhost.OpenPlanPanel(&h.app.App, h.app.panelCtrl, &h.app.panels.plan, sid, reqID, title, filePath, md)
		},
	})
	unregCap, err := capabilities.Bind(capabilities.BindOptions{
		Backend: backend,
		Desktop: desktop,
		Steward: h.app.steward,
	})
	if err != nil {
		t.Fatalf("capabilities.Bind failed: %v", err)
	}
	t.Cleanup(unregCap)
	if err := rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              "plume.plan-probe",
			Version:         "1.0.0",
			DisplayName:     "Plan Probe",
			API:             pluginapi.V2_2Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
			Capabilities: []pluginapi.CapabilityGrant{
				{Name: pluginapi.CapSessionsRead, Reason: "open stored session plan"},
			},
			Inject: []string{"plume.plan"},
		},
		RunStream: func(runCtx context.Context, r io.Reader, w io.Writer) error {
			srv := pluginsdk.New(pluginapi.Identity{ID: "plume.plan-probe", Version: "1.0.0"})
			_ = srv.OnUIMount(func(context.Context, pluginapi.UIMountRequest, *pluginsdk.Host) error {
				return nil
			})
			_ = srv.OnUIRPC(func(rpcCtx context.Context, req pluginapi.UIRPCRequest, host *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
				resp, callErr := host.CallService(rpcCtx, pluginapi.ServiceCallRequest{
					Service:   "plume.plan",
					Method:    "open",
					SessionID: req.SessionID,
					Payload:   json.RawMessage(`{}`),
				})
				if callErr != nil {
					return pluginapi.UIRPCResponse{}, callErr
				}
				return pluginapi.UIRPCResponse{Result: resp.Data}, nil
			})
			return srv.RunStream(runCtx, r, w)
		},
	}); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		raw json.RawMessage
		err error
	}
	result := make(chan outcome, 1)
	go func() {
		_, instGen, mountErr := rt.MountUI(ctx, "plume.plan-probe", pluginapi.UIMountRequest{
			SurfaceID: "probe",
			SlotID:    "probe",
			Kind:      pluginapi.UISlotPanel,
			SessionID: summary.ID,
			MountSeq:  1,
		})
		if mountErr != nil {
			result <- outcome{err: mountErr}
			return
		}
		resp, callErr := rt.InvokeUIRPC(ctx, "plume.plan-probe", instGen, 1, pluginapi.UIRPCRequest{
			SurfaceID: "probe",
			SessionID: summary.ID,
			Method:    "open_plan",
		})
		result <- outcome{raw: resp.Result, err: callErr}
	}()
	var out outcome
	h.applyUntil("host plan opened", func() bool {
		select {
		case out = <-result:
			return true
		default:
			return false
		}
	})
	if out.err != nil {
		t.Fatal(out.err)
	}
	var response struct {
		Opened bool
		Plan   *workflow.UnifiedPlan
	}
	if err := json.Unmarshal(out.raw, &response); err != nil || !response.Opened || response.Plan == nil || response.Plan.Title != "Stored fixture plan" {
		t.Fatalf("计划响应错误 %s %v", out.raw, err)
	}
	snap := h.app.panelCtrl.LayoutSnapshot(summary.ID)
	var found bool
	for _, ref := range snap.Tabs {
		if ref.Kind == string(state.PanelPlan) && ref.Owner.SessionID == summary.ID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("计划面板未打开 open=%v tabs=%+v", snap.Open, snap.Tabs)
	}
}

func TestSessionAndGlobalStewardStopIndependently(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	summary, err := h.store.CreateWithOptions(ctx, session.CreateOptions{Title: "dual stewardship", Steward: "com.example.session"})
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions, err = h.store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.app.sessions.OpenSession(summary.ID)
	h.applyUntil("dual session loaded", func() bool { return !h.app.CurrentView().Loading })
	h.app.AgentRuntime.Steward = state.StewardBannerState{Active: true, PluginID: "com.example.global", DisplayName: "Global fixture", RelayNotice: "global stewardship fixture"}
	stoppedGlobal := 0
	h.app.chat.transcript.StopSteward = func() {
		stoppedGlobal++
		h.app.AgentRuntime.Steward = state.StewardBannerState{}
		h.app.Signals.Notify()
	}
	h.app.Signals.Notify()
	h.settle()
	if !h.tester.HasText("global stewardship fixture") || !h.tester.HasText("此会话由 com.example.session 代管") {
		t.Fatalf("双态来源缺失 %q", h.tester.Texts())
	}
	if err := h.tester.Click("停止代管"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	saved, err := h.store.Get(ctx, summary.ID)
	if err != nil || saved.Steward != "com.example.session" || stoppedGlobal != 1 {
		t.Fatalf("全局停止影响单会话 %+v %v global=%d", saved, err, stoppedGlobal)
	}
	h.app.AgentRuntime.Steward = state.StewardBannerState{Active: true, PluginID: "com.example.global", DisplayName: "Global fixture", RelayNotice: "global stewardship fixture"}
	h.app.Signals.Notify()
	h.settle()
	if err := h.tester.Click("此会话由 com.example.session 代管"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("single state cleared", func() bool { saved, _ := h.store.Get(ctx, summary.ID); return saved.Steward == "" })
	if !h.app.AgentRuntime.Steward.Active || stoppedGlobal != 1 {
		t.Fatalf("单会话停止影响全局 %+v calls=%d", h.app.AgentRuntime.Steward, stoppedGlobal)
	}
}

func TestProtectedApprovalAndStewardBlockMustAskHuman(t *testing.T) {
	h := newHarness(t)
	h.app.RT.BindDispatch(func(fn func()) { fn() })
	steward := h.app.steward
	ctx := context.Background()

	mustAskCh := make(chan agent.ApprovalDecision, 1)
	mustAskPA := &state.PendingApproval{
		Kind: statewf.RequestKindApproval,
		Req: agent.ApprovalRequest{
			ID:           "req-must-ask-1",
			SessionID:    "s1",
			ToolName:     "acp.permission",
			Title:        "外部 CLI 凭据红线",
			AllowAlways:  true,
			MustAskHuman: true,
			IsEscalation: false,
		},
		RespCh: mustAskCh,
	}
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{mustAskPA}

	err := steward.RespondApproval(ctx, "com.plume.steward", "s1", "req-must-ask-1", "allow_once")
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Steward 代答 MustAskHuman 应返回 os.ErrPermission，got=%v", err)
	}
	var pe *pluginapi.Error
	if !errors.As(capext.MapErr(ctx, err), &pe) || pe.Code != pluginapi.CodePermissionDenied {
		t.Fatalf("Steward 拦截错误应映射为 CodePermissionDenied，got=%v", capext.MapErr(ctx, err))
	}
	if len(mustAskCh) != 0 || len(h.app.AgentRuntime.Approvals) != 1 {
		t.Fatalf("被拦截的 MustAskHuman 审批绝不可被结算：respLen=%d pending=%d", len(mustAskCh), len(h.app.AgentRuntime.Approvals))
	}

	if !h.app.steward.IsProtectedPluginApproval(mustAskPA) {
		t.Fatal("IsProtectedPluginApproval 必须拦截 MustAskHuman=true 的非提权审批")
	}
	for _, dec := range []string{"allow_once", "always_allow"} {
		if _, rErr := h.app.steward.ResolvePluginApprovalDecision(mustAskPA, dec, nil); !errors.Is(rErr, os.ErrPermission) {
			t.Fatalf("ResolvePluginApprovalDecision(%q) on MustAskHuman got err=%v, want os.ErrPermission", dec, rErr)
		}
	}
	if got, rErr := h.app.steward.ResolvePluginApprovalDecision(mustAskPA, "deny", nil); rErr != nil || got != agent.DecisionDeny {
		t.Fatalf("ResolvePluginApprovalDecision(deny) on MustAskHuman got (%q, %v), want DecisionDeny", got, rErr)
	}

	normalPA := &state.PendingApproval{
		Kind: statewf.RequestKindApproval,
		Req: agent.ApprovalRequest{
			ID:          "req-normal-2",
			SessionID:   "s1",
			ToolName:    "bash",
			Summary:     "echo ok",
			AllowAlways: true,
		},
	}
	if h.app.steward.IsProtectedPluginApproval(normalPA) {
		t.Fatal("普通非受保护审批不应被 IsProtectedPluginApproval 误拦")
	}
}
