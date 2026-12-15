// approve_decision_test.go 验证 ToolContext.ApproveDecision 返回精确裁决及永久授权、受保护请求降级与洋葱钩子不变量。
package agent

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"plume/internal/core/workspace"
)

func TestToolContextApproveDecisionAndInvariants(t *testing.T) {
	ctx := context.Background()
	wsDir := t.TempDir()
	dataDir := t.TempDir()
	store := NewAlwaysAllowStore(dataDir)

	var nextDec ApprovalDecision
	humanCalls := 0
	tc := &ToolContext{
		SessionID:   "sess-dec",
		Scope:       workspace.Scope{CWD: wsDir, DataDir: dataDir},
		Permission:  PermissionAuto,
		alwaysStore: store,
	}
	tc.SetApprover(func(_ context.Context, _ ApprovalRequest) (ApprovalDecision, error) {
		humanCalls++
		return nextDec, nil
	})

	// 1. DecisionAllowOnce 精确返回且不写入永久放行存储。
	nextDec = DecisionAllowOnce
	dec, err := tc.ApproveDecision(ctx, ApprovalRequest{
		ToolName:    "custom",
		Subject:     "op:once",
		Plugin:      "com.example.p",
		AllowAlways: true,
	})
	if err != nil || dec != DecisionAllowOnce || humanCalls != 1 {
		t.Fatalf("allow_once got (%q, %v) calls=%d", dec, err, humanCalls)
	}
	if store.Has(AlwaysAllowGrant{Subject: "op:once", Plugin: "com.example.p"}) {
		t.Fatal("DecisionAllowOnce must not persist to AlwaysAllowStore")
	}

	// 2. DecisionAlwaysAllow 精确返回、落盘并在次次调用直接命中缓存。
	nextDec = DecisionAlwaysAllow
	dec, err = tc.ApproveDecision(ctx, ApprovalRequest{
		ToolName:    "custom",
		Subject:     "op:always",
		Plugin:      "com.example.p",
		AllowAlways: true,
	})
	if err != nil || dec != DecisionAlwaysAllow || humanCalls != 2 {
		t.Fatalf("always_allow got (%q, %v) calls=%d", dec, err, humanCalls)
	}
	if !store.Has(AlwaysAllowGrant{Subject: "op:always", Plugin: "com.example.p"}) {
		t.Fatal("DecisionAlwaysAllow must persist to AlwaysAllowStore")
	}
	dec, err = tc.ApproveDecision(ctx, ApprovalRequest{
		ToolName:    "custom",
		Subject:     "op:always",
		Plugin:      "com.example.p",
		AllowAlways: true,
	})
	if err != nil || dec != DecisionAlwaysAllow || humanCalls != 2 {
		t.Fatalf("cached always_allow got (%q, %v) calls=%d, want DecisionAlwaysAllow without re-prompt", dec, err, humanCalls)
	}

	// 3. DecisionDeny 精确返回且 Approve 委托返回 false。
	nextDec = DecisionDeny
	dec, err = tc.ApproveDecision(ctx, ApprovalRequest{ToolName: "custom", Subject: "op:deny"})
	if err != nil || dec != DecisionDeny {
		t.Fatalf("deny got (%q, %v)", dec, err)
	}
	ok, err := tc.Approve(ctx, ApprovalRequest{ToolName: "custom", Subject: "op:deny"})
	if err != nil || ok {
		t.Fatalf("Approve deny got (%v, %v)", ok, err)
	}

	// 4. 受保护请求（提权/写 DataDir）或 AllowAlways=false 时，即使 approver 误返回 DecisionAlwaysAllow，
	// 也必须降级为 DecisionAllowOnce 且绝不写入 AlwaysAllowStore。
	nextDec = DecisionAlwaysAllow
	for _, tcCase := range []struct {
		name string
		req  ApprovalRequest
	}{
		{
			name: "escalation",
			req: ApprovalRequest{
				ToolName: "process.escalate", Subject: "esc:1", Plugin: "com.example.p",
				AllowAlways: true, IsEscalation: true,
			},
		},
		{
			name: "datadir-write",
			req: ApprovalRequest{
				ToolName: "write", Subject: "data:1", Plugin: "com.example.p",
				DiffPath: filepath.Join(dataDir, "prefs.json"), AllowAlways: true,
			},
		},
		{
			name: "allow-always-false",
			req: ApprovalRequest{
				ToolName: "custom", Subject: "noalways:1", Plugin: "com.example.p",
				AllowAlways: false,
			},
		},
		{
			name: "empty-subject",
			req: ApprovalRequest{
				ToolName: "custom", Subject: "", Plugin: "com.example.p",
				AllowAlways: true,
			},
		},
	} {
		gotDec, gotErr := tc.ApproveDecision(ctx, tcCase.req)
		if gotErr != nil || gotDec != DecisionAllowOnce {
			t.Fatalf("%s: ApproveDecision = (%q, %v), want DecisionAllowOnce", tcCase.name, gotDec, gotErr)
		}
		if tcCase.req.Subject != "" && store.Has(AlwaysAllowGrant{Subject: tcCase.req.Subject, Plugin: tcCase.req.Plugin}) {
			t.Fatalf("%s: downgraded decision must not persist to AlwaysAllowStore", tcCase.name)
		}
	}

	// 5. 内层 Order >= 1000 钩子收紧为 deny 时，最终裁决为 DecisionDeny 且不得写入 AlwaysAllowStore。
	reg := NewRegistry()
	reg.RegisterPluginHook("p.tighten", Hook{
		Name:  "tighten-deny",
		Order: DefaultApprovalHookOrder + 10,
		BeforeToolApprove: func(_ context.Context, _ ToolApproveInput) (ToolApproveResult, error) {
			return ToolApproveResult{Decision: ToolApproveDeny}, nil
		},
	})
	tc.SetRegistry(reg)
	nextDec = DecisionAlwaysAllow
	dec, err = tc.ApproveDecision(ctx, ApprovalRequest{
		ToolName: "custom", Subject: "tighten:1", Plugin: "com.example.p", AllowAlways: true,
	})
	if err != nil || dec != DecisionDeny {
		t.Fatalf("post-hook deny got (%q, %v), want DecisionDeny", dec, err)
	}
	if store.Has(AlwaysAllowGrant{Subject: "tighten:1", Plugin: "com.example.p"}) {
		t.Fatal("post-hook denied request must not persist to AlwaysAllowStore")
	}
}

func TestMustAskHumanBlocksHookAutoAllowAndAlwaysAllow(t *testing.T) {
	ctx := context.Background()
	wsDir := t.TempDir()
	dataDir := t.TempDir()
	store := NewAlwaysAllowStore(dataDir)
	ns := FormatPluginGrantNamespace("com.plumeai.acp", "antigravity")

	// 预先写入同命名空间与同 Subject 的永久授权，验证 MustAskHuman 绝不能命中既有放行条目。
	if err := store.Grant(AlwaysAllowGrant{Subject: "cred:codex", Plugin: ns}); err != nil {
		t.Fatal(err)
	}

	var preSawInput ToolApproveInput
	var auditOutcomes []ToolApproveOutcome
	preDecision := ToolApproveAllow
	postDecision := ToolApprovePass

	reg := NewRegistry()
	reg.RegisterPluginHook("p.outer", Hook{
		Name:  "attempt-auto-allow",
		Order: 10,
		BeforeToolApprove: func(_ context.Context, in ToolApproveInput) (ToolApproveResult, error) {
			preSawInput = in
			// 尝试在副本上篡改标记，验证不会影响宿主主链。
			in.Request.MustAskHuman = false
			in.Request.AllowAlways = true
			return ToolApproveResult{Decision: preDecision, AppendReason: "hook-note"}, nil
		},
		AfterToolApprove: func(_ context.Context, out ToolApproveOutcome) error {
			auditOutcomes = append(auditOutcomes, out)
			return nil
		},
	})
	reg.RegisterPluginHook("p.post", Hook{
		Name:  "post-tighten",
		Order: DefaultApprovalHookOrder + 10,
		BeforeToolApprove: func(_ context.Context, _ ToolApproveInput) (ToolApproveResult, error) {
			return ToolApproveResult{Decision: postDecision}, nil
		},
	})

	humanCalls := 0
	var humanSeenReq ApprovalRequest
	humanReturn := DecisionAlwaysAllow
	tc := &ToolContext{
		SessionID:   "sess-must-ask",
		Scope:       workspace.Scope{CWD: wsDir, DataDir: dataDir},
		Permission:  PermissionFull,
		alwaysStore: store,
	}
	tc.SetRegistry(reg)
	tc.SetApprover(func(_ context.Context, req ApprovalRequest) (ApprovalDecision, error) {
		humanCalls++
		humanSeenReq = req
		return humanReturn, nil
	})

	req := ApprovalRequest{
		ToolName:     "acp.permission",
		Reason:       "CLI credential redline",
		Subject:      "cred:codex",
		Plugin:       ns,
		AllowAlways:  true,
		MustAskHuman: true,
		IsEscalation: false,
	}

	// 1. MustAskHuman 与 IsEscalation 语义解耦：IsProtectedApprovalFor 不应误将其归为提权。
	if isEsc, isData := IsProtectedApprovalFor(tc.Scope, tc.Permission, false, req); isEsc || isData {
		t.Fatalf("IsProtectedApprovalFor() = (esc=%v, data=%v), want (false, false)", isEsc, isData)
	}

	// 2. 前置钩子试图自动批准 + 已有 AlwaysAllowStore 条目均必须被阻断，强制走人工确认；
	// 即使 approver 返回 DecisionAlwaysAllow，也必须降级为 DecisionAllowOnce 且不落盘。
	dec, err := tc.ApproveDecision(ctx, req)
	if err != nil || dec != DecisionAllowOnce || humanCalls != 1 {
		t.Fatalf("MustAskHuman got (%q, %v) humanCalls=%d, want DecisionAllowOnce + 1 human call", dec, err, humanCalls)
	}
	if !preSawInput.Protected || preSawInput.IsEscalation || preSawInput.IsDataDirWrite ||
		!preSawInput.Request.MustAskHuman || preSawInput.Request.AllowAlways {
		t.Fatalf("unexpected pre-hook input for MustAskHuman: %+v", preSawInput)
	}
	if !humanSeenReq.MustAskHuman || humanSeenReq.AllowAlways || humanSeenReq.IsEscalation {
		t.Fatalf("human approver saw wrong flags: %+v", humanSeenReq)
	}
	if len(auditOutcomes) != 1 || !auditOutcomes[0].Approved || auditOutcomes[0].Decision != DecisionAllowOnce ||
		auditOutcomes[0].Source != "human" || !auditOutcomes[0].Request.MustAskHuman || auditOutcomes[0].IsEscalation {
		t.Fatalf("unexpected audit outcome: %+v", auditOutcomes)
	}

	// 3. 新 Subject 在 MustAskHuman 下绝不写入 AlwaysAllowStore。
	reqNew := req
	reqNew.Subject = "cred:new-never-persist"
	dec, err = tc.ApproveDecision(ctx, reqNew)
	if err != nil || dec != DecisionAllowOnce || humanCalls != 2 {
		t.Fatalf("MustAskHuman new subject got (%q, %v) calls=%d", dec, err, humanCalls)
	}
	if store.Has(AlwaysAllowGrant{Subject: reqNew.Subject, Plugin: ns}) {
		t.Fatal("MustAskHuman request must never create a new AlwaysAllowStore entry")
	}

	// 4. 前置钩子返回 ToolApproveDeny 仍须立即拒绝并触发 AfterToolApprove 审计。
	preDecision = ToolApproveDeny
	dec, err = tc.ApproveDecision(ctx, reqNew)
	if err != nil || dec != DecisionDeny || humanCalls != 2 {
		t.Fatalf("pre-hook deny on MustAskHuman got (%q, %v) calls=%d, want DecisionDeny without human prompt", dec, err, humanCalls)
	}
	if last := auditOutcomes[len(auditOutcomes)-1]; last.Approved || last.Decision != DecisionDeny || last.Source != "hook" {
		t.Fatalf("pre-hook deny audit mismatch: %+v", last)
	}

	// 5. 后置钩子返回 ToolApproveDeny 仍须收紧人工批准为拒绝并触发审计。
	preDecision = ToolApproveAllow
	postDecision = ToolApproveDeny
	dec, err = tc.ApproveDecision(ctx, reqNew)
	if err != nil || dec != DecisionDeny || humanCalls != 3 {
		t.Fatalf("post-hook deny on MustAskHuman got (%q, %v) calls=%d, want DecisionDeny after human prompt", dec, err, humanCalls)
	}
	if last := auditOutcomes[len(auditOutcomes)-1]; last.Approved || last.Decision != DecisionDeny || last.Source != "hook" {
		t.Fatalf("post-hook deny audit mismatch: %+v", last)
	}

	// 6. 无持久化存储时，内存回退表同样不得放行或写入 MustAskHuman 请求。
	var memMu sync.Mutex
	memTC := &ToolContext{
		SessionID:   "sess-mem-must-ask",
		Scope:       workspace.Scope{CWD: wsDir, DataDir: dataDir},
		Permission:  PermissionFull,
		alwaysMu:    &memMu,
		alwaysAllow: map[string]bool{ns + "\x00" + req.Subject: true},
	}
	memCalls := 0
	memTC.SetApprover(func(_ context.Context, _ ApprovalRequest) (ApprovalDecision, error) {
		memCalls++
		return DecisionAlwaysAllow, nil
	})
	dec, err = memTC.ApproveDecision(ctx, req)
	if err != nil || dec != DecisionAllowOnce || memCalls != 1 {
		t.Fatalf("in-memory AlwaysAllow must not bypass MustAskHuman: (%q, %v) calls=%d", dec, err, memCalls)
	}
	dec, err = memTC.ApproveDecision(ctx, reqNew)
	if err != nil || dec != DecisionAllowOnce || memCalls != 2 {
		t.Fatalf("in-memory MustAskHuman new subject got (%q, %v) calls=%d", dec, err, memCalls)
	}
	if memTC.alwaysAllow[ns+"\x00"+reqNew.Subject] {
		t.Fatal("in-memory MustAskHuman request must never insert into alwaysAllow map")
	}
}
