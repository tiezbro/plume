package services

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/plugin/host/capgate"
)

type invokerFunc func(ctx context.Context, targetPluginID string, req pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error)

func (f invokerFunc) CallService(ctx context.Context, targetPluginID string, req pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error) {
	return f(ctx, targetPluginID, req)
}

func assertPluginError(t *testing.T, err error, want pluginapi.Code) *pluginapi.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %q, got nil", want)
	}
	var perr *pluginapi.Error
	if !errors.As(err, &perr) {
		t.Fatalf("expected *pluginapi.Error(%q), got %T: %v", want, err, err)
	}
	if perr.Code != want {
		t.Fatalf("error code = %q, want %q (msg=%q)", perr.Code, want, perr.Message)
	}
	return perr
}

func indexOf(list []string, target string) int {
	for i, v := range list {
		if v == target {
			return i
		}
	}
	return -1
}

func TestReconcileChainActivationOrder(t *testing.T) {
	reg := NewRegistry()

	// 刻意打乱输入顺序：A -> B -> C（A 注入 svc.b，B 提供 svc.b 并注入 svc.c，C 提供 svc.c）。
	plan := reg.Reconcile([]PluginSpec{
		{PluginID: "com.example.a", Enabled: true, Inject: []string{"svc.b"}},
		{
			PluginID: "com.example.b",
			Enabled:  true,
			Provides: []pluginapi.ServiceDecl{{Name: "svc.b", Version: "1.0.0"}},
			Inject:   []string{"svc.c"},
		},
		{
			PluginID: "com.example.c",
			Enabled:  true,
			Provides: []pluginapi.ServiceDecl{{Name: "svc.c", Version: "1.0.0", Description: "core"}},
		},
		{PluginID: "com.example.off", Enabled: false, Provides: []pluginapi.ServiceDecl{{Name: "svc.off"}}},
	})

	wantReady := []string{"com.example.c", "com.example.b", "com.example.a"}
	if !reflect.DeepEqual(plan.Ready, wantReady) {
		t.Fatalf("Ready = %v, want %v", plan.Ready, wantReady)
	}
	if len(plan.WaitingDeps) != 0 || len(plan.CycleErrors) != 0 || len(plan.RestartOrder) != 0 || len(plan.Conflicts) != 0 {
		t.Fatalf("unexpected diagnostics: waiting=%v cycles=%v restart=%v conflicts=%v",
			plan.WaitingDeps, plan.CycleErrors, plan.RestartOrder, plan.Conflicts)
	}

	prov, decl, ok := reg.ProviderOf("svc.c")
	if !ok || prov != "com.example.c" || decl.Version != "1.0.0" || decl.Description != "core" {
		t.Fatalf("ProviderOf(svc.c) = (%q, %+v, %v), want com.example.c v1.0.0", prov, decl, ok)
	}
	if _, _, ok := reg.ProviderOf("svc.off"); ok {
		t.Fatalf("disabled plugin service must not be exposed by ProviderOf")
	}

	snap := reg.Snapshot()
	wantSnap := map[string]string{"svc.b": "com.example.b", "svc.c": "com.example.c"}
	if !reflect.DeepEqual(snap, wantSnap) {
		t.Fatalf("Snapshot() = %v, want %v", snap, wantSnap)
	}
	snap["svc.c"] = "tampered"
	if got, _, _ := reg.ProviderOf("svc.c"); got != "com.example.c" {
		t.Fatalf("Snapshot mutation leaked into Registry: got %q", got)
	}

	if got := reg.DependentsOf("com.example.c"); !reflect.DeepEqual(got, []string{"com.example.a", "com.example.b"}) {
		t.Fatalf("DependentsOf(c) = %v, want [com.example.a com.example.b]", got)
	}
	if got := reg.DependentsOf("com.example.b"); !reflect.DeepEqual(got, []string{"com.example.a"}) {
		t.Fatalf("DependentsOf(b) = %v, want [com.example.a]", got)
	}
	if got := reg.DependentsOf("com.example.a"); len(got) != 0 {
		t.Fatalf("DependentsOf(a) = %v, want empty", got)
	}
}

func TestReconcileWaitingDepsAndUnlockOnProviderOnline(t *testing.T) {
	reg := NewRegistry()

	specA := PluginSpec{PluginID: "com.example.a", Enabled: true, Inject: []string{"svc.b"}}
	specB := PluginSpec{
		PluginID: "com.example.b",
		Enabled:  true,
		Provides: []pluginapi.ServiceDecl{{Name: "svc.b", Version: "1.0.0"}},
		Inject:   []string{"svc.c"},
	}
	specC := PluginSpec{
		PluginID: "com.example.c",
		Enabled:  true,
		Provides: []pluginapi.ServiceDecl{{Name: "svc.c", Version: "1.0.0"}},
	}

	plan1 := reg.Reconcile([]PluginSpec{specA, specB})
	if len(plan1.Ready) != 0 || len(plan1.RestartOrder) != 0 {
		t.Fatalf("initial missing-dep plan: Ready=%v RestartOrder=%v, want empty", plan1.Ready, plan1.RestartOrder)
	}
	if !reflect.DeepEqual(plan1.WaitingDeps["com.example.b"], []string{"svc.c"}) {
		t.Fatalf("WaitingDeps[b] = %v, want [svc.c]", plan1.WaitingDeps["com.example.b"])
	}
	if !reflect.DeepEqual(plan1.WaitingDeps["com.example.a"], []string{"svc.b"}) {
		t.Fatalf("WaitingDeps[a] = %v, want [svc.b]", plan1.WaitingDeps["com.example.a"])
	}
	if _, _, ok := reg.ProviderOf("svc.b"); ok {
		t.Fatalf("unready plugin B must not expose svc.b via ProviderOf")
	}

	missingB := reg.MissingDeps("com.example.b")
	if !reflect.DeepEqual(missingB, []string{"svc.c"}) {
		t.Fatalf("MissingDeps(b) = %v, want [svc.c]", missingB)
	}
	missingB[0] = "mutated"
	if got := reg.MissingDeps("com.example.b"); !reflect.DeepEqual(got, []string{"svc.c"}) {
		t.Fatalf("MissingDeps mutation leaked: got %v", got)
	}

	// 提供方 C 上线后自动按拓扑序解锁全链路，且不应产生 RestartOrder。
	plan2 := reg.Reconcile([]PluginSpec{specA, specB, specC})
	wantReady := []string{"com.example.c", "com.example.b", "com.example.a"}
	if !reflect.DeepEqual(plan2.Ready, wantReady) {
		t.Fatalf("Ready after C online = %v, want %v", plan2.Ready, wantReady)
	}
	if len(plan2.WaitingDeps) != 0 || len(plan2.RestartOrder) != 0 || len(reg.MissingDeps("com.example.b")) != 0 {
		t.Fatalf("unexpected residual waiting/restart state: waiting=%v restart=%v", plan2.WaitingDeps, plan2.RestartOrder)
	}
}

func TestReconcileProviderChangeRestartOrder(t *testing.T) {
	specA := PluginSpec{PluginID: "com.example.a", Enabled: true, Inject: []string{"svc.b"}}
	specB := PluginSpec{
		PluginID: "com.example.b",
		Enabled:  true,
		Provides: []pluginapi.ServiceDecl{{Name: "svc.b", Version: "1.0.0"}},
		Inject:   []string{"svc.c"},
	}
	specC := PluginSpec{
		PluginID: "com.example.c",
		Enabled:  true,
		Provides: []pluginapi.ServiceDecl{{Name: "svc.c", Version: "1.0.0"}},
	}

	t.Run("provider replaced and idempotent reconcile", func(t *testing.T) {
		reg := NewRegistry()
		reg.Reconcile([]PluginSpec{specA, specB, specC})
		prevDeps := reg.DependentsOf("com.example.c")

		specC2 := PluginSpec{
			PluginID: "com.example.c2",
			Enabled:  true,
			Provides: []pluginapi.ServiceDecl{{Name: "svc.c", Version: "1.0.0"}},
		}
		plan := reg.Reconcile([]PluginSpec{specA, specB, specC2})

		wantRestart := []string{"com.example.a", "com.example.b"}
		if !reflect.DeepEqual(plan.RestartOrder, wantRestart) || !reflect.DeepEqual(plan.RestartOrder, prevDeps) {
			t.Fatalf("RestartOrder = %v, want %v (prevDeps=%v)", plan.RestartOrder, wantRestart, prevDeps)
		}
		if prov, _, ok := reg.ProviderOf("svc.c"); !ok || prov != "com.example.c2" {
			t.Fatalf("ProviderOf(svc.c) = (%q, %v), want com.example.c2", prov, ok)
		}
		if idem := reg.Reconcile([]PluginSpec{specA, specB, specC2}); len(idem.RestartOrder) != 0 {
			t.Fatalf("idempotent reconcile produced RestartOrder = %v, want empty", idem.RestartOrder)
		}
	})

	t.Run("provider disabled goes offline", func(t *testing.T) {
		reg := NewRegistry()
		reg.Reconcile([]PluginSpec{specA, specB, specC})

		offC := specC
		offC.Enabled = false
		plan := reg.Reconcile([]PluginSpec{specA, specB, offC})

		if !reflect.DeepEqual(plan.RestartOrder, []string{"com.example.a", "com.example.b"}) {
			t.Fatalf("RestartOrder = %v, want [com.example.a com.example.b]", plan.RestartOrder)
		}
		if len(plan.Ready) != 0 ||
			!reflect.DeepEqual(plan.WaitingDeps["com.example.b"], []string{"svc.c"}) ||
			!reflect.DeepEqual(plan.WaitingDeps["com.example.a"], []string{"svc.b"}) {
			t.Fatalf("unexpected state after provider disabled: ready=%v waiting=%v", plan.Ready, plan.WaitingDeps)
		}
	})

	t.Run("provider service version reloaded", func(t *testing.T) {
		reg := NewRegistry()
		reg.Reconcile([]PluginSpec{specA, specB, specC})

		upgradedC := PluginSpec{
			PluginID: "com.example.c",
			Enabled:  true,
			Provides: []pluginapi.ServiceDecl{{Name: "svc.c", Version: "2.0.0"}},
		}
		plan := reg.Reconcile([]PluginSpec{specA, specB, upgradedC})
		if !reflect.DeepEqual(plan.RestartOrder, []string{"com.example.a", "com.example.b"}) {
			t.Fatalf("RestartOrder on version reload = %v, want [com.example.a com.example.b]", plan.RestartOrder)
		}
	})

	t.Run("provider in-place generation upgrade restarts transitive dependents", func(t *testing.T) {
		reg := NewRegistry()
		genA := PluginSpec{PluginID: "com.example.a", Generation: "gen-a-1", Enabled: true, Inject: []string{"svc.b"}}
		genB := PluginSpec{
			PluginID:   "com.example.b",
			Generation: "gen-b-1",
			Enabled:    true,
			Provides:   []pluginapi.ServiceDecl{{Name: "svc.b", Version: "1.0.0"}},
			Inject:     []string{"svc.c"},
		}
		genC1 := PluginSpec{
			PluginID:   "com.example.c",
			Generation: "gen-c-1",
			Enabled:    true,
			Provides:   []pluginapi.ServiceDecl{{Name: "svc.c", Version: "1.0.0"}},
		}
		initPlan := reg.Reconcile([]PluginSpec{genA, genB, genC1})
		if len(initPlan.RestartOrder) != 0 {
			t.Fatalf("initial reconcile RestartOrder = %v, want empty", initPlan.RestartOrder)
		}

		// 提供方 com.example.c 原地换代（PluginID 与 ServiceDecl 完全不变，仅 Generation 变更）：
		// 全部传递依赖方必须按拓扑逆序（外层消费方在前）纳入 RestartOrder。
		genC2 := genC1
		genC2.Generation = "gen-c-2"
		upgradePlan := reg.Reconcile([]PluginSpec{genA, genB, genC2})
		wantRestart := []string{"com.example.a", "com.example.b"}
		if !reflect.DeepEqual(upgradePlan.RestartOrder, wantRestart) {
			t.Fatalf("RestartOrder on in-place generation upgrade = %v, want %v", upgradePlan.RestartOrder, wantRestart)
		}
		wantReady := []string{"com.example.c", "com.example.b", "com.example.a"}
		if !reflect.DeepEqual(upgradePlan.Ready, wantReady) {
			t.Fatalf("Ready after in-place generation upgrade = %v, want %v", upgradePlan.Ready, wantReady)
		}
		if idem := reg.Reconcile([]PluginSpec{genA, genB, genC2}); len(idem.RestartOrder) != 0 {
			t.Fatalf("idempotent reconcile after generation upgrade produced RestartOrder = %v, want empty", idem.RestartOrder)
		}
	})

	t.Run("diamond reverse topological order", func(t *testing.T) {
		reg := NewRegistry()
		base := PluginSpec{PluginID: "p.base", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.base"}}}
		left := PluginSpec{PluginID: "p.left", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.left"}}, Inject: []string{"svc.base"}}
		right := PluginSpec{PluginID: "p.right", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.right"}}, Inject: []string{"svc.base"}}
		top := PluginSpec{PluginID: "p.top", Enabled: true, Inject: []string{"svc.left", "svc.right"}}

		initPlan := reg.Reconcile([]PluginSpec{top, right, left, base})
		if indexOf(initPlan.Ready, "p.base") > indexOf(initPlan.Ready, "p.left") ||
			indexOf(initPlan.Ready, "p.base") > indexOf(initPlan.Ready, "p.right") ||
			indexOf(initPlan.Ready, "p.left") > indexOf(initPlan.Ready, "p.top") ||
			indexOf(initPlan.Ready, "p.right") > indexOf(initPlan.Ready, "p.top") {
			t.Fatalf("invalid diamond activation order: %v", initPlan.Ready)
		}

		downPlan := reg.Reconcile([]PluginSpec{top, right, left})
		if len(downPlan.RestartOrder) != 3 || downPlan.RestartOrder[0] != "p.top" {
			t.Fatalf("diamond RestartOrder = %v, want p.top first among 3 items", downPlan.RestartOrder)
		}
	})
}

func TestReconcileCycleDetection(t *testing.T) {
	t.Run("two-node cycle A <-> B", func(t *testing.T) {
		reg := NewRegistry()
		plan := reg.Reconcile([]PluginSpec{
			{PluginID: "com.example.a", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.a"}}, Inject: []string{"svc.b"}},
			{PluginID: "com.example.b", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.b"}}, Inject: []string{"svc.a"}},
		})

		if len(plan.Ready) != 0 || len(plan.WaitingDeps) != 0 {
			t.Fatalf("cyclic plugins must only appear in CycleErrors: ready=%v waiting=%v", plan.Ready, plan.WaitingDeps)
		}
		for _, id := range []string{"com.example.a", "com.example.b"} {
			if msg := plan.CycleErrors[id]; !strings.Contains(msg, "->") {
				t.Fatalf("expected CycleErrors[%q] with cycle path, got %q", id, msg)
			}
		}
		if _, _, ok := reg.ProviderOf("svc.a"); ok {
			t.Fatalf("cyclic provider svc.a must not be registered")
		}
	})

	t.Run("three-node cycle A -> B -> C -> A with consumer and healthy sibling", func(t *testing.T) {
		reg := NewRegistry()
		plan := reg.Reconcile([]PluginSpec{
			{PluginID: "com.example.a", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.a"}}, Inject: []string{"svc.b"}},
			{PluginID: "com.example.b", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.b"}}, Inject: []string{"svc.c"}},
			{PluginID: "com.example.c", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.c"}}, Inject: []string{"svc.a"}},
			{PluginID: "com.example.consumer", Enabled: true, Inject: []string{"svc.a"}},
			{PluginID: "com.example.healthy", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.healthy"}}},
		})

		if !reflect.DeepEqual(plan.Ready, []string{"com.example.healthy"}) {
			t.Fatalf("Ready = %v, want [com.example.healthy]", plan.Ready)
		}
		for _, id := range []string{"com.example.a", "com.example.b", "com.example.c"} {
			if msg := plan.CycleErrors[id]; !strings.Contains(msg, "->") {
				t.Fatalf("expected CycleErrors[%q], got %q", id, msg)
			}
		}
		if _, cyclic := plan.CycleErrors["com.example.consumer"]; cyclic {
			t.Fatalf("non-cyclic downstream consumer must not be marked cyclic")
		}
		if !reflect.DeepEqual(plan.WaitingDeps["com.example.consumer"], []string{"svc.a"}) {
			t.Fatalf("WaitingDeps[consumer] = %v, want [svc.a]", plan.WaitingDeps["com.example.consumer"])
		}
	})

	t.Run("self-loop and overlapping cycles", func(t *testing.T) {
		reg := NewRegistry()
		plan := reg.Reconcile([]PluginSpec{
			{PluginID: "p.self", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.self"}}, Inject: []string{"svc.self"}},
			{PluginID: "p.a", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.a"}}, Inject: []string{"svc.b", "svc.d"}},
			{PluginID: "p.b", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.b"}}, Inject: []string{"svc.c"}},
			{PluginID: "p.c", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.c"}}, Inject: []string{"svc.a"}},
			{PluginID: "p.d", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.d"}}, Inject: []string{"svc.c"}},
		})

		for _, id := range []string{"p.self", "p.a", "p.b", "p.c", "p.d"} {
			if _, ok := plan.CycleErrors[id]; !ok {
				t.Fatalf("expected %q in CycleErrors, got %v", id, plan.CycleErrors)
			}
		}
		if len(plan.Ready) != 0 {
			t.Fatalf("Ready = %v, want empty", plan.Ready)
		}
	})
}

func TestReconcileServiceConflictDeterministic(t *testing.T) {
	reg := NewRegistry()

	// 逆序传入 beta 与 alpha，验证字典序最小者 alpha 胜出并报告冲突诊断，不静默覆盖。
	plan := reg.Reconcile([]PluginSpec{
		{PluginID: "com.example.beta", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.shared", Version: "2.0.0"}}},
		{PluginID: "com.example.alpha", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.shared", Version: "1.0.0"}}},
	})

	prov, decl, ok := reg.ProviderOf("svc.shared")
	if !ok || prov != "com.example.alpha" || decl.Version != "1.0.0" {
		t.Fatalf("ProviderOf(svc.shared) = (%q, %+v, %v), want com.example.alpha v1.0.0", prov, decl, ok)
	}
	if diag := plan.Conflicts["svc.shared"]; !strings.Contains(diag, "com.example.alpha") || !strings.Contains(diag, "com.example.beta") {
		t.Fatalf("expected conflict diagnostic mentioning both providers, got %q", diag)
	}

	// 若胜出者 alpha 未就绪，冲突次选 beta 不得静默接管服务。
	plan2 := reg.Reconcile([]PluginSpec{
		{PluginID: "com.example.beta", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.shared", Version: "2.0.0"}}},
		{PluginID: "com.example.alpha", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.shared", Version: "1.0.0"}}, Inject: []string{"svc.missing"}},
	})
	if _, _, ok := reg.ProviderOf("svc.shared"); ok {
		t.Fatalf("unready winning provider must not be silently hijacked by conflicting beta")
	}
	if plan2.Conflicts["svc.shared"] == "" {
		t.Fatalf("expected conflict diagnostic to persist")
	}

	// 同名服务存在冲突时，仅胜出方 alpha 原地升级触发下游逆拓扑重启，落选方 beta 换代不误伤下游且冲突报告持续保留。
	reg2 := NewRegistry()
	alpha := PluginSpec{PluginID: "com.example.alpha", Generation: "g1", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.shared", Version: "1.0.0"}}}
	beta := PluginSpec{PluginID: "com.example.beta", Generation: "g1", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.shared", Version: "1.0.0"}}}
	mid := PluginSpec{PluginID: "com.example.mid", Generation: "m1", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.mid"}}, Inject: []string{"svc.shared"}}
	leaf := PluginSpec{PluginID: "com.example.leaf", Generation: "l1", Enabled: true, Inject: []string{"svc.mid"}}

	initConflict := reg2.Reconcile([]PluginSpec{beta, leaf, mid, alpha})
	if diag := initConflict.Conflicts["svc.shared"]; !strings.Contains(diag, "com.example.alpha") || !strings.Contains(diag, "com.example.beta") {
		t.Fatalf("expected initial conflict diagnostic, got %q", diag)
	}

	betaUp := beta
	betaUp.Generation = "g2"
	loserPlan := reg2.Reconcile([]PluginSpec{betaUp, leaf, mid, alpha})
	if len(loserPlan.RestartOrder) != 0 {
		t.Fatalf("non-winning conflicting provider upgrade must not trigger RestartOrder, got %v", loserPlan.RestartOrder)
	}
	if loserPlan.Conflicts["svc.shared"] == "" {
		t.Fatalf("expected conflict diagnostic to remain after loser upgrade")
	}

	alphaUp := alpha
	alphaUp.Generation = "g2"
	winnerPlan := reg2.Reconcile([]PluginSpec{betaUp, leaf, mid, alphaUp})
	if !reflect.DeepEqual(winnerPlan.RestartOrder, []string{"com.example.leaf", "com.example.mid"}) {
		t.Fatalf("winning provider in-place upgrade RestartOrder = %v, want [com.example.leaf com.example.mid]", winnerPlan.RestartOrder)
	}
	if diag := winnerPlan.Conflicts["svc.shared"]; !strings.Contains(diag, "com.example.alpha") || !strings.Contains(diag, "com.example.beta") {
		t.Fatalf("expected conflict diagnostic to persist after winner upgrade, got %q", diag)
	}
	gotConflicts := reg2.Conflicts()
	wantConflicts := []ServiceConflict{{
		Service:        "svc.shared",
		WinnerPluginID: "com.example.alpha",
		Claimants:      []string{"com.example.alpha", "com.example.beta"},
	}}
	if !reflect.DeepEqual(gotConflicts, wantConflicts) {
		t.Fatalf("Registry.Conflicts() = %+v, want %+v", gotConflicts, wantConflicts)
	}
	// 停用冲突次选 beta 后，冲突快照应立即清空。
	betaOff := betaUp
	betaOff.Enabled = false
	reg2.Reconcile([]PluginSpec{betaOff, leaf, mid, alphaUp})
	if cleared := reg2.Conflicts(); len(cleared) != 0 {
		t.Fatalf("disabling conflicting provider must clear Conflicts(), got %+v", cleared)
	}
}

func TestRouterRouteAuthorizationAndErrors(t *testing.T) {
	reg := NewRegistry()
	reg.Reconcile([]PluginSpec{
		{PluginID: "com.example.provider", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.math", Version: "1.0.0"}}},
		{PluginID: "com.example.consumer", Enabled: true, Inject: []string{"svc.math"}},
		{PluginID: "com.example.waiting", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.unready"}}, Inject: []string{"svc.missing"}},
	})

	var calls atomic.Int32
	var gotTarget string
	var gotReq pluginapi.ServiceCallRequest
	var invokeErr error

	rt := NewRouter(reg, invokerFunc(func(_ context.Context, targetPluginID string, req pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error) {
		calls.Add(1)
		gotTarget, gotReq = targetPluginID, req
		if invokeErr != nil {
			return pluginapi.ServiceCallResponse{}, invokeErr
		}
		return pluginapi.ServiceCallResponse{Data: json.RawMessage(`{"sum":3}`)}, nil
	}))

	consumer := capgate.CallerIdentity{PluginID: "com.example.consumer"}
	provider := capgate.CallerIdentity{PluginID: "com.example.provider"}

	// 1. Service / Method 为空或含空白 -> CodeInvalidArgument
	_, err := rt.Route(context.Background(), consumer, []string{"svc.math"}, pluginapi.ServiceCallRequest{Service: "", Method: "add"})
	assertPluginError(t, err, pluginapi.CodeInvalidArgument)
	_, err = rt.Route(context.Background(), consumer, []string{"svc.math"}, pluginapi.ServiceCallRequest{Service: "svc.math", Method: "  "})
	assertPluginError(t, err, pluginapi.CodeInvalidArgument)

	// 2. 未声明 inject -> CodePermissionDenied
	_, err = rt.Route(context.Background(), consumer, []string{"svc.other"}, pluginapi.ServiceCallRequest{Service: "svc.math", Method: "add"})
	assertPluginError(t, err, pluginapi.CodePermissionDenied)

	// 3. 提供方未就绪或离线 -> 不可重试 CodeDependencyMissing
	_, err = rt.Route(context.Background(), consumer, []string{"svc.unready"}, pluginapi.ServiceCallRequest{Service: "svc.unready", Method: "run"})
	if perr := assertPluginError(t, err, pluginapi.CodeDependencyMissing); perr.Retryable {
		t.Fatalf("CodeDependencyMissing must be non-retryable")
	}
	_, err = rt.Route(context.Background(), consumer, []string{"svc.offline"}, pluginapi.ServiceCallRequest{Service: "svc.offline", Method: "run"})
	if perr := assertPluginError(t, err, pluginapi.CodeDependencyMissing); perr.Retryable {
		t.Fatalf("CodeDependencyMissing for offline service must be non-retryable")
	}

	// 4. 自调用拦截 -> CodeInvalidArgument
	_, err = rt.Route(context.Background(), provider, []string{"svc.math"}, pluginapi.ServiceCallRequest{Service: "svc.math", Method: "add"})
	assertPluginError(t, err, pluginapi.CodeInvalidArgument)
	if calls.Load() != 0 {
		t.Fatalf("rejected calls must never invoke ServiceInvoker, got %d calls", calls.Load())
	}

	// 5. 合法调用转发并透传结果与下游错误
	req := pluginapi.ServiceCallRequest{Service: "svc.math", Method: "add", SessionID: "sess-1", Payload: json.RawMessage(`{"a":1,"b":2}`)}
	resp, err := rt.Route(context.Background(), consumer, []string{"svc.math"}, req)
	if err != nil {
		t.Fatalf("expected valid Route to succeed, got %v", err)
	}
	if gotTarget != "com.example.provider" || gotReq.Method != "add" || string(resp.Data) != `{"sum":3}` {
		t.Fatalf("unexpected forward result: target=%q req=%+v resp=%s", gotTarget, gotReq, string(resp.Data))
	}

	invokeErr = pluginapi.NewError(pluginapi.CodeHandlerError, "math overflow")
	_, err = rt.Route(context.Background(), consumer, []string{"svc.math"}, req)
	assertPluginError(t, err, pluginapi.CodeHandlerError)
}

func TestRegistryAndRouterConcurrency(t *testing.T) {
	reg := NewRegistry()
	rt := NewRouter(reg, invokerFunc(func(_ context.Context, _ string, _ pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error) {
		return pluginapi.ServiceCallResponse{Data: json.RawMessage(`{"ok":true}`)}, nil
	}))

	online := []PluginSpec{
		{PluginID: "com.example.c", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.c", Version: "1.0.0"}}},
		{PluginID: "com.example.b", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.b", Version: "1.0.0"}}, Inject: []string{"svc.c"}},
		{PluginID: "com.example.a", Enabled: true, Inject: []string{"svc.b"}},
	}
	offline := []PluginSpec{
		{PluginID: "com.example.c", Enabled: false, Provides: []pluginapi.ServiceDecl{{Name: "svc.c", Version: "1.0.0"}}},
		{PluginID: "com.example.b", Enabled: true, Provides: []pluginapi.ServiceDecl{{Name: "svc.b", Version: "1.0.0"}}, Inject: []string{"svc.c"}},
		{PluginID: "com.example.a", Enabled: true, Inject: []string{"svc.b"}},
	}
	reg.Reconcile(online)

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				if (i+id)%2 == 0 {
					reg.Reconcile(online)
				} else {
					reg.Reconcile(offline)
				}
			}
		}(g)
	}

	callerA := capgate.CallerIdentity{PluginID: "com.example.a"}
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				_, _, _ = reg.ProviderOf("svc.b")
				_ = reg.DependentsOf("com.example.c")
				_ = reg.MissingDeps("com.example.a")
				snap := reg.Snapshot()
				snap["mutate"] = "safe"

				_, err := rt.Route(context.Background(), callerA, []string{"svc.b"}, pluginapi.ServiceCallRequest{
					Service: "svc.b",
					Method:  "ping",
					Payload: json.RawMessage(`{}`),
				})
				if err != nil {
					var perr *pluginapi.Error
					if !errors.As(err, &perr) || perr.Code != pluginapi.CodeDependencyMissing {
						t.Errorf("unexpected concurrent Route error: %v", err)
						return
					}
				}
			}
		}()
	}

	wg.Wait()
}
