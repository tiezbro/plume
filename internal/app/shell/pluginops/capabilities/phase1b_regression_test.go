package capabilities

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/session"
)

func TestResolvePluginUIRequestOwnershipAndRestrictedGuard(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	app := &state.App{
		RT:      rt,
		DataDir: dataDir,
		Sessions: []session.Summary{
			{ID: "s-bots", Owner: "dev.example.bots", Restricted: true},
			{ID: "s-ssh", Owner: "plume.ssh"},
		},
	}
	app.AgentRuntime.Approvals = []*state.PendingApproval{
		{Kind: statewf.RequestKindApproval, Req: agent.ApprovalRequest{ID: "req-bots", SessionID: "s-bots"}},
		{Kind: statewf.RequestKindApproval, Req: agent.ApprovalRequest{ID: "req-ssh", SessionID: "s-ssh"}},
	}
	steward := NewSteward(StewardDeps{
		App:             app,
		DataDir:         dataDir,
		ResolveApproval: func(string, agent.ApprovalDecision) {},
	})

	// 1. 即使同插件自身，也不得经外部 Bridge 裁决受限/外部归属会话审批。
	if _, err := steward.ResolvePluginUIRequest(ctx, "dev.example.bots", "ext:dev.example.bots:main", "req-bots", "decline", nil); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("restricted session approval must reject bridge resolution, got %v", err)
	}
	// 2. 跨插件 surface 前缀伪造与空槽位后缀拒绝。
	if _, err := steward.ResolvePluginUIRequest(ctx, "dev.evil", "ext:plume.ssh:card", "req-ssh", "decline", nil); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("mismatched surface prefix must be rejected, got %v", err)
	}
	if _, err := steward.ResolvePluginUIRequest(ctx, "plume.ssh", "ext:plume.ssh:", "req-ssh", "decline", nil); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("empty surface slot suffix must be rejected, got %v", err)
	}
	// 3. 跨插件裁决 plume.ssh 会话拒绝；plume.ssh 自身表面允许 decline。
	if _, err := steward.ResolvePluginUIRequest(ctx, "plume.other", "ext:plume.other:card", "req-ssh", "decline", nil); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("cross-plugin approval resolution must be rejected, got %v", err)
	}
	if _, err := steward.ResolvePluginUIRequest(ctx, "plume.ssh", "ext:plume.ssh:card", "req-ssh", "decline", nil); err != nil {
		t.Fatalf("owning builtin plugin decline should succeed, got %v", err)
	}
}
