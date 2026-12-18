// human_request_test.go 回归验证计划审批在空 CWD 与项目权限锁下的空安全与权限覆写边界。
package turnhost

import (
	"testing"

	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
)

func TestResolvePlanApprovalHandoffEnableAutoEmptyCWDAndProjectLock(t *testing.T) {
	t.Run("empty_cwd_no_panic_and_applies_auto_override", func(t *testing.T) {
		a := &state.App{
			CurrentID: "sess-empty-cwd",
			Prefs:     state.Preferences{PermissionMode: string(agent.PermissionAsk)},
			Sessions:  []session.Summary{{ID: "sess-empty-cwd", CWD: ""}},
			Views:     map[string]*state.SessionView{"sess-empty-cwd": {Id: "sess-empty-cwd"}},
		}
		respCh := make(chan workflow.HumanResponse, 1)
		a.AgentRuntime.Approvals = []*state.PendingApproval{{
			Kind:        statewf.RequestKindPlan,
			Req:         agent.ApprovalRequest{ID: "plan-empty-cwd", SessionID: "sess-empty-cwd"},
			HumanRespCh: respCh,
		}}

		ResolvePlanApproval(a, nil, "plan-empty-cwd", statewf.PlanReply{
			Accept:     true,
			Handoff:    true,
			EnableAuto: true,
		})

		select {
		case <-respCh:
		default:
			t.Fatal("ResolvePlanApproval 应将结果写入 HumanRespCh")
		}
		if len(a.Workspace.WorkspaceCache) != 0 {
			t.Fatalf("空 cwd 查询项目配置不得污染 WorkspaceCache，got=%+v", a.Workspace.WorkspaceCache)
		}
		if got := sessionops.ResolveSessionBasePermission(a, "sess-empty-cwd"); got != agent.PermissionAuto {
			t.Fatalf("空 cwd 会话批准自动执行交接后应升档为 auto，got=%q", got)
		}
	})

	t.Run("project_ask_lock_blocks_auto_override", func(t *testing.T) {
		cwd := t.TempDir()
		a := &state.App{
			CurrentID: "sess-locked",
			Prefs:     state.Preferences{PermissionMode: string(agent.PermissionAsk)},
			Sessions:  []session.Summary{{ID: "sess-locked", CWD: cwd}},
			Views:     map[string]*state.SessionView{"sess-locked": {Id: "sess-locked"}},
		}
		e := a.WorkspaceCacheEntryFor(cwd)
		e.HasCfg = true
		e.ProjectCfg = project.ProjectConfig{PermissionMode: string(agent.PermissionAsk)}

		respCh := make(chan workflow.HumanResponse, 1)
		a.AgentRuntime.Approvals = []*state.PendingApproval{{
			Kind:        statewf.RequestKindPlan,
			Req:         agent.ApprovalRequest{ID: "plan-locked", SessionID: "sess-locked"},
			HumanRespCh: respCh,
		}}

		ResolvePlanApproval(a, nil, "plan-locked", statewf.PlanReply{
			Accept:     true,
			Handoff:    true,
			EnableAuto: true,
		})
		<-respCh

		if got := sessionops.ResolveSessionBasePermission(a, "sess-locked"); got != agent.PermissionAsk {
			t.Fatalf("项目级 ask 锁生效时不得覆写为 auto，got=%q", got)
		}
	})
}
