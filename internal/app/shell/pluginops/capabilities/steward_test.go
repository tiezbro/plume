// steward_test.go 脱离完整 *shell.app 验证 Steward 运行时认领/停止（D013-D014）、横幅同步、
// capext.StewardOps 受控写操作以及隔离视图审批/问答/计划决议的人工边界与防提权红线。
package capabilities

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
)

func TestStewardBoundariesClaimStopAndRequestResolution(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	rt.BindDispatch(func(fn func()) { fn() })

	app := &state.App{
		RT:      rt,
		DataDir: dataDir,
		Views:   map[string]*state.SessionView{},
	}
	app.AgentRuntime.Workflow.EnsureInit()

	var (
		resolvedID   string
		resolvedDec  agent.ApprovalDecision
		stoppedSID   string
		deliveredMsg string
		deliveredBy  string
	)
	resolveApproval := func(id string, dec agent.ApprovalDecision) {
		resolvedID = id
		resolvedDec = dec
		for i, pa := range app.AgentRuntime.Approvals {
			if pa != nil && pa.Req.ID == id {
				pa.SettleOnce.Do(func() { pa.Answering = true })
				app.AgentRuntime.Approvals = append(app.AgentRuntime.Approvals[:i], app.AgentRuntime.Approvals[i+1:]...)
				if pa.RespCh != nil {
					pa.RespCh <- dec
				}
				return
			}
		}
	}
	steward := NewSteward(StewardDeps{
		App:             app,
		TurnHost:        &turnhost.Host{},
		DataDir:         dataDir,
		StopSession:     func(sid string) { stoppedSID = sid },
		ResolveApproval: resolveApproval,
		DeliverBackgroundBatchToView: func(v *state.SessionView, text string, meta *session.RecordDeliveryMeta) bool {
			deliveredMsg = v.Id + ":" + text
			if meta != nil {
				deliveredBy = meta.FromPlugin
			}
			return true
		},
	})

	// 1. 未绑定 pluginRT 时 Claim 返回错误、Stop 清空横幅态（替代 D013/D014）。
	if err := steward.Claim("com.example.st"); err == nil {
		t.Fatal("Claim before AttachRuntime must fail")
	}
	app.AgentRuntime.Steward = state.StewardBannerState{Active: true, PluginID: "com.example.st"}
	steward.Stop()
	if app.AgentRuntime.Steward.Active {
		t.Fatal("Stop without pluginRT must clear Steward banner state")
	}

	// 2. AttachRuntime 接入原子 Steward 探针与 SyncBannerFromRuntime，并发读取解绑无竞态且幂等恢复。
	pluginRT := pluginruntime.New(dataDir, rt.Dispatch)
	t.Cleanup(func() { _ = pluginRT.Close(ctx) })
	detach := steward.AttachRuntime(pluginRT)
	if !rt.Ext.HasStewardActiveFn() || rt.Ext.IsStewardActive() {
		t.Fatal("AttachRuntime must bind atomic steward active probe reflecting inactive state")
	}
	stopProbe := make(chan struct{})
	probeDone := make(chan struct{})
	go func() {
		defer close(probeDone)
		for {
			select {
			case <-stopProbe:
				return
			default:
				_ = rt.Ext.IsStewardActive()
			}
		}
	}()
	steward.SyncBannerFromRuntime()
	// 未注册插件认领必须透传底层错误而非静默吞错。
	if err := steward.Claim("com.example.missing"); err == nil {
		t.Fatal("Claim for unregistered plugin must return error")
	}
	steward.Stop()
	detach()
	detach()
	close(stopProbe)
	<-probeDone
	if rt.Ext.HasStewardActiveFn() {
		t.Fatal("detach must restore previous nil steward active probe")
	}
	if err := steward.Claim("com.example.missing"); err == nil {
		t.Fatal("Claim after detach must fail")
	}

	// 3. PostMessage 与 StopSession。
	if _, err := steward.PostMessage(ctx, "com.example.st", "s1", "hello", "relay"); err != nil {
		t.Fatalf("PostMessage failed: %v", err)
	}
	if deliveredMsg != "s1:[relay]\nhello" || deliveredBy != "com.example.st" {
		t.Fatalf("PostMessage delivery mismatch: msg=%q by=%q", deliveredMsg, deliveredBy)
	}
	if err := steward.StopSession(ctx, "com.example.st", "s1"); err != nil || stoppedSID != "s1" {
		t.Fatalf("StopSession failed: stopped=%q err=%v", stoppedSID, err)
	}

	// 4. RespondApproval 严守提权、must_ask_human、DataDir、always_allow、跨会话与重复答复红线。
	mustAskCh := make(chan agent.ApprovalDecision, 1)
	mustAskPA := &state.PendingApproval{
		Kind:   statewf.RequestKindApproval,
		RespCh: mustAskCh,
		Req: agent.ApprovalRequest{
			ID:           "ap-must",
			SessionID:    "s1",
			ToolName:     "acp.permission",
			AllowAlways:  true,
			MustAskHuman: true,
		},
	}
	escPA := &state.PendingApproval{
		Kind: statewf.RequestKindApproval,
		Req:  agent.ApprovalRequest{ID: "ap-esc", SessionID: "s1", ToolName: "bash", IsEscalation: true},
	}
	dataDirPA := &state.PendingApproval{
		Kind: statewf.RequestKindApproval,
		Req:  agent.ApprovalRequest{ID: "ap-data", SessionID: "s1", ToolName: "write", DiffPath: filepath.Join(dataDir, "preferences.json")},
	}
	normalCh := make(chan agent.ApprovalDecision, 1)
	var answerer string
	normalPA := &state.PendingApproval{
		Kind:   statewf.RequestKindApproval,
		RespCh: normalCh,
		Req: agent.ApprovalRequest{
			ID:             "ap-ok",
			SessionID:      "s1",
			ToolName:       "bash",
			AllowAlways:    true,
			RecordAnswerer: func(pid string) { answerer = pid },
		},
	}
	app.AgentRuntime.Approvals = []*state.PendingApproval{mustAskPA, escPA, dataDirPA, normalPA}

	for _, id := range []string{"ap-must", "ap-esc", "ap-data"} {
		err := steward.RespondApproval(ctx, "com.example.st", "s1", id, "allow_once")
		if !errors.Is(err, os.ErrPermission) {
			t.Fatalf("RespondApproval(%s) want os.ErrPermission, got %v", id, err)
		}
		var pe *pluginapi.Error
		if !errors.As(capext.MapErr(ctx, err), &pe) || pe.Code != pluginapi.CodePermissionDenied {
			t.Fatalf("RespondApproval(%s) mapped err=%v, want CodePermissionDenied", id, capext.MapErr(ctx, err))
		}
	}
	if len(mustAskCh) != 0 {
		t.Fatal("blocked must_ask_human approval must not be settled")
	}
	if err := steward.RespondApproval(ctx, "com.example.st", "s1", "ap-ok", "always_allow"); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Steward always_allow must fail with os.ErrPermission, got %v", err)
	}
	if err := steward.RespondApproval(ctx, "com.example.st", "s-other", "ap-ok", "allow_once"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cross-session RespondApproval must fail with os.ErrNotExist, got %v", err)
	}
	if err := steward.RespondApproval(ctx, "com.example.st", "s1", "ap-ok", "allow_once"); err != nil {
		t.Fatalf("normal RespondApproval failed: %v", err)
	}
	if answerer != "com.example.st" || resolvedID != "ap-ok" || resolvedDec != agent.DecisionAllowOnce || <-normalCh != agent.DecisionAllowOnce {
		t.Fatalf("normal approval settlement mismatch: answerer=%q id=%q dec=%v", answerer, resolvedID, resolvedDec)
	}
	if err := steward.RespondApproval(ctx, "com.example.st", "s1", "ap-ok", "allow_once"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("duplicate RespondApproval must fail with os.ErrNotExist, got %v", err)
	}

	// 5. ResolvePluginApprovalDecision 对 must_ask_human 允许 deny、拦截 allow_once/always_allow。
	if !steward.IsProtectedPluginApproval(mustAskPA) {
		t.Fatal("IsProtectedPluginApproval must flag MustAskHuman")
	}
	if dec, err := steward.ResolvePluginApprovalDecision(mustAskPA, "deny", nil); err != nil || dec != agent.DecisionDeny {
		t.Fatalf("deny on MustAskHuman got (%v, %v), want DecisionDeny", dec, err)
	}
	if _, err := steward.ResolvePluginApprovalDecision(mustAskPA, "allow_once", nil); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("allow_once on MustAskHuman want os.ErrPermission, got %v", err)
	}

	// 6. AnswerHuman: 计划回复强制剥离 EnableAuto，问答支持结构与裸值，拒绝审批类越权。
	planCh := make(chan workflow.HumanResponse, 1)
	askCh := make(chan workflow.HumanResponse, 1)
	app.AgentRuntime.Approvals = append(app.AgentRuntime.Approvals,
		&state.PendingApproval{Kind: statewf.RequestKindPlan, HumanRespCh: planCh, Req: agent.ApprovalRequest{ID: "plan-1", SessionID: "s1"}},
		&state.PendingApproval{Kind: statewf.RequestKindQuestion, HumanRespCh: askCh, Req: agent.ApprovalRequest{ID: "ask-1", SessionID: "s1"}},
	)
	if err := steward.AnswerHuman(ctx, "com.example.st", "s1", "ap-must", json.RawMessage(`{"answer":"bypass"}`)); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("AnswerHuman on approval request must fail with os.ErrPermission, got %v", err)
	}
	if err := steward.AnswerHuman(ctx, "com.example.st", "s1", "plan-1", json.RawMessage(`{"accept":true,"enableAuto":true}`)); err != nil {
		t.Fatalf("AnswerHuman(plan) failed: %v", err)
	}
	planResp := <-planCh
	var decodedPlan statewf.PlanReply
	if err := json.Unmarshal(planResp.Payload, &decodedPlan); err != nil || !decodedPlan.Accept || decodedPlan.EnableAuto {
		t.Fatalf("Steward AnswerHuman(plan) must force EnableAuto=false, got %+v err=%v", decodedPlan, err)
	}
	if err := steward.AnswerHuman(ctx, "com.example.st", "s1", "ask-1", json.RawMessage(`"yes"`)); err != nil {
		t.Fatalf("AnswerHuman(question) failed: %v", err)
	}
	askResp := <-askCh
	var decodedAsk statewf.AskUserReply
	if err := json.Unmarshal(askResp.Payload, &decodedAsk); err != nil || decodedAsk.Answer != "yes" {
		t.Fatalf("AnswerHuman(question) payload mismatch: %+v err=%v", decodedAsk, err)
	}

	// 7. ResolvePluginUIRequest 在 Steward 激活时阻止 plan allowAuto；无调度器或取消 ctx 均拒绝。
	app.AgentRuntime.Steward = state.StewardBannerState{Active: true, PluginID: "com.example.st"}
	planCh2 := make(chan workflow.HumanResponse, 1)
	app.AgentRuntime.Approvals = append(app.AgentRuntime.Approvals, &state.PendingApproval{
		Kind:        statewf.RequestKindPlan,
		HumanRespCh: planCh2,
		Req:         agent.ApprovalRequest{ID: "plan-2", SessionID: "s1"},
	})
	if _, err := steward.ResolvePluginUIRequest(ctx, "p", "surf", "plan-2", "allowAuto", nil); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("ResolvePluginUIRequest allowAuto while steward active want os.ErrPermission, got %v", err)
	}
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := steward.ResolvePluginUIRequest(canceledCtx, "p", "surf", "plan-2", "decline", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ResolvePluginUIRequest want context.Canceled, got %v", err)
	}
	// 无可用调度器（ExpectAsyncDispatch 且未绑定 Dispatch 有界超时，或运行时已关闭）必须报错而非成功。
	asyncRT := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir})
	t.Cleanup(func() { asyncRT.Close(time.Second, nil, nil) })
	asyncRT.ExpectAsyncDispatch()
	noDispatchSteward := NewSteward(StewardDeps{App: &state.App{RT: asyncRT, DataDir: dataDir}})
	shortCtx, shortCancel := context.WithTimeout(ctx, 40*time.Millisecond)
	defer shortCancel()
	if _, err := noDispatchSteward.ResolvePluginUIRequest(shortCtx, "p", "surf", "plan-2", "decline", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ResolvePluginUIRequest without UI dispatcher want DeadlineExceeded, got %v", err)
	}
	asyncRT.Close(time.Second, nil, nil)
	if _, err := noDispatchSteward.ResolvePluginUIRequest(ctx, "p", "surf", "plan-2", "decline", nil); err == nil {
		t.Fatal("ResolvePluginUIRequest on closed runtime must fail")
	}
}

func TestStewardPostMessageValidationRejectionAndViewLifecycleU10(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	activeSess, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Active"})
	if err != nil {
		t.Fatal(err)
	}
	archivedSess, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Archived"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetArchived(ctx, archivedSess.ID, true); err != nil {
		t.Fatal(err)
	}

	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir, Store: store})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	rt.BindDispatch(func(fn func()) { fn() })

	app := &state.App{
		RT:      rt,
		DataDir: dataDir,
		Views:   map[string]*state.SessionView{},
	}
	app.InsertSessionSummary(activeSess, 0)
	app.InsertSessionSummary(archivedSess, 1)

	acceptDelivery := true
	var gotMeta *session.RecordDeliveryMeta
	var gotView *state.SessionView
	steward := NewSteward(StewardDeps{
		App:     app,
		DataDir: dataDir,
		DeliverBackgroundBatchToView: func(v *state.SessionView, _ string, meta *session.RecordDeliveryMeta) bool {
			gotView = v
			gotMeta = meta
			return acceptDelivery
		},
	})

	assertPosted := func(raw any, want bool) {
		t.Helper()
		m, ok := raw.(map[string]any)
		if !ok || m["posted"] != want {
			t.Fatalf("unexpected PostMessage result: got=%#v want posted=%v", raw, want)
		}
	}

	// 1. 空白 sid/text、缺失会话、已归档会话均直接拒绝且不创建视图。
	if res, err := steward.PostMessage(ctx, "com.example.st", "   ", "hello", ""); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("blank sid must fail with os.ErrInvalid, got err=%v", err)
	} else {
		assertPosted(res, false)
	}
	if res, err := steward.PostMessage(ctx, "com.example.st", activeSess.ID, "  \t ", ""); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("blank text must fail with os.ErrInvalid, got err=%v", err)
	} else {
		assertPosted(res, false)
	}
	if res, err := steward.PostMessage(ctx, "com.example.st", "missing-sid", "hello", ""); err == nil {
		t.Fatal("missing session must fail")
	} else {
		assertPosted(res, false)
	}
	if res, err := steward.PostMessage(ctx, "com.example.st", archivedSess.ID, "hello", ""); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("archived session must fail with os.ErrPermission, got=%v", err)
	} else {
		assertPosted(res, false)
	}
	if len(app.Views) != 0 {
		t.Fatalf("rejected invalid targets must not create views: %+v", app.Views)
	}

	// 2. 投递被拒且为临时新建视图：置 Disposed、摘除视图并返回 posted=false + 非空错误。
	acceptDelivery = false
	if res, err := steward.PostMessage(ctx, "com.example.st", activeSess.ID, "rejected", "relay"); err == nil {
		t.Fatal("rejected delivery must return error")
	} else {
		assertPosted(res, false)
	}
	if gotView == nil || !gotView.Disposed || app.Views[activeSess.ID] != nil {
		t.Fatalf("rejected transient view must be disposed and detached: view=%+v inMap=%v", gotView, app.Views[activeSess.ID] != nil)
	}

	// 3. 合法投递成功：保留 Kind="steward" 与 FromPlugin 来源标记。
	acceptDelivery = true
	if res, err := steward.PostMessage(ctx, "com.example.st", activeSess.ID, "ok msg", "relay"); err != nil {
		t.Fatalf("valid PostMessage failed: %v", err)
	} else {
		assertPosted(res, true)
	}
	if gotMeta == nil || gotMeta.Kind != "steward" || gotMeta.FromPlugin != "com.example.st" {
		t.Fatalf("steward delivery metadata mismatch: %+v", gotMeta)
	}
	liveView := app.Views[activeSess.ID]
	if liveView == nil || liveView.Disposed {
		t.Fatalf("accepted delivery must keep live view: %+v", liveView)
	}

	// 4. 已有活视图被拒收时保留原视图；已释放视图直接拒绝。
	acceptDelivery = false
	if res, err := steward.PostMessage(ctx, "com.example.st", activeSess.ID, "reject existing", ""); err == nil {
		t.Fatal("rejected delivery on existing view must fail")
	} else {
		assertPosted(res, false)
	}
	if liveView.Disposed || app.Views[activeSess.ID] != liveView {
		t.Fatalf("rejected delivery must not dispose pre-existing view: disposed=%v same=%v", liveView.Disposed, app.Views[activeSess.ID] == liveView)
	}

	liveView.Disposed = true
	acceptDelivery = true
	if res, err := steward.PostMessage(ctx, "com.example.st", activeSess.ID, "on disposed", ""); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("disposed view must be rejected with os.ErrInvalid, got=%v", err)
	} else {
		assertPosted(res, false)
	}

	// 5. 无调度器或关闭运行时必须拒绝 PostMessage。
	asyncRT := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir})
	t.Cleanup(func() { asyncRT.Close(time.Second, nil, nil) })
	asyncRT.ExpectAsyncDispatch()
	noDispatch := NewSteward(StewardDeps{
		App:                          &state.App{RT: asyncRT, DataDir: dataDir},
		DeliverBackgroundBatchToView: func(*state.SessionView, string, *session.RecordDeliveryMeta) bool { return true },
	})
	shortCtx, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
	defer cancel()
	if res, err := noDispatch.PostMessage(shortCtx, "com.example.st", "s1", "hello", ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("PostMessage without dispatcher want DeadlineExceeded, got=%v", err)
	} else {
		assertPosted(res, false)
	}
}
