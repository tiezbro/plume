package collab

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/sessionctl"
	"plume/internal/app/shell/turnctl"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	collabsidechat "plume/internal/plugin/builtin/collab/sidechat"
	collabsubagents "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/plugin/runtime/capext"
)

type stubRoleTool struct {
	name     string
	pluginID string
	readOnly bool
}

func (s stubRoleTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{Name: s.name}
}

func (s stubRoleTool) ReadOnly() bool {
	return s.readOnly
}

func (s stubRoleTool) Execute(context.Context, *agent.ToolContext, json.RawMessage) agent.ToolOutput {
	return agent.ToolOutput{}
}

func (s stubRoleTool) Meta() prompt.ToolMeta {
	return prompt.ToolMeta{Name: s.name, Plugin: s.pluginID}
}

func newCollabTestStore(t *testing.T) *session.Store {
	t.Helper()
	store, err := session.Open(context.Background(), filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func newCollabTestState(t *testing.T, store *session.Store) (*state.App, *state.Runtime, *agent.Registry) {
	t.Helper()
	dataDir := t.TempDir()
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir: dataDir,
		Store:   store,
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	reg := agent.NewRegistry()
	rt.Agent = agent.NewKernel(store, reg)
	a := &state.App{
		RT:      rt,
		DataDir: dataDir,
		Views:   map[string]*state.SessionView{},
		Models: []state.ComposerModel{
			{Id: "openai/gpt-5", ProviderID: "openai", ModelID: "gpt-5", Name: "GPT-5"},
		},
		ModelIdx: 0,
	}
	return a, rt, reg
}

func TestRolePolicyStoreMatchDenyPriorityAndReadOnlyExceptions(t *testing.T) {
	store := newCollabTestStore(t)
	roles := NewRolePolicyStore()
	sid := "sess-a008"

	// A008：验证完整名、短名匹配，拒绝列表优先于允许列表，以及只读模式下的 yield / todo_write 例外。
	if err := roles.Apply(context.Background(), capext.RoleToolPolicy{
		SessionID:          " " + sid + " ",
		Role:               "reviewer",
		ReadOnly:           true,
		ToolAllowlist:      []string{"plume.custom/read_file", "edit_file", "bash", collabsubagents.ToolYield, "todo_write"},
		ToolDenylist:       []string{"plume.custom/read_file", "bash"},
		SystemPromptAppend: "  Focus on audit safety.  ",
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	readFull := stubRoleTool{name: "plume.custom/read_file", readOnly: true}
	readShort := stubRoleTool{name: "read_file", readOnly: true}
	bashTool := stubRoleTool{name: "plume.core/bash", readOnly: true}
	editTool := stubRoleTool{name: "plume.fs/edit_file", readOnly: false}
	yieldTool := stubRoleTool{name: collabsubagents.PluginID + "/" + collabsubagents.ToolYield, readOnly: false}
	todoTool := stubRoleTool{name: "todo_write", readOnly: false}
	unlistedTool := stubRoleTool{name: "grep", readOnly: true}

	filter := roles.WrapToolFilter(nil, store)
	if filter(sid, readFull) {
		t.Fatal("完整名命中 Denylist 时应优先拒绝")
	}
	if filter(sid, bashTool) {
		t.Fatal("短名命中 Denylist 时应优先于 Allowlist 拒绝")
	}
	if filter(sid, editTool) {
		t.Fatal("ReadOnly 策略下写工具即使在 Allowlist 也必须被拒绝")
	}
	if !filter(sid, yieldTool) {
		t.Fatal("ReadOnly 策略下 yield 例外应放行")
	}
	if !filter(sid, todoTool) {
		t.Fatal("ReadOnly 策略下 todo_write 例外应放行")
	}
	if filter(sid, unlistedTool) {
		t.Fatal("未出现在 Allowlist 的工具应被拒绝")
	}
	if filter(sid, readShort) {
		t.Fatal("未命中 Allowlist（Allowlist 为完整名）时短名不应误放行")
	}

	// 验证允许列表短名放行且 Prompt Hook 返回只读状态与角色静态段。
	_ = roles.Apply(context.Background(), capext.RoleToolPolicy{
		SessionID:          sid,
		Role:               "auditor",
		ReadOnly:           true,
		ToolAllowlist:      []string{"read_file"},
		SystemPromptAppend: "Strict auditor mode",
	})
	if !filter(sid, stubRoleTool{name: "plume.fs/read_file", readOnly: true}) {
		t.Fatal("Allowlist 中的短名应匹配带命名空间前缀的只读工具")
	}
	hook := roles.AgentHook(nil)
	if hook.Name != RolePolicyHookName || !hook.SessionReadOnly(sid) || hook.SessionReadOnly("other") {
		t.Fatalf("AgentHook 只读态不符合预期: name=%q ro=%v", hook.Name, hook.SessionReadOnly(sid))
	}
	secs := hook.PromptHook.StaticPromptSections(agent.PromptHookContext{SessionID: sid})
	if len(secs) != 1 || secs[0].ID != "collab:role-policy:auditor" || secs[0].Category != "role" || secs[0].Text != "Strict auditor mode" {
		t.Fatalf("StaticPromptSections 不符合预期: %+v", secs)
	}
	if dyn := hook.PromptHook.DynamicPromptSections(agent.PromptHookContext{SessionID: sid}); dyn != nil {
		t.Fatalf("DynamicPromptSections 应为 nil，实际 %+v", dyn)
	}
}

func TestRolePolicyStoreOwnerScopedToolsFailClosed(t *testing.T) {
	ctx := context.Background()
	store := newCollabTestStore(t)
	roles := NewRolePolicyStore()

	parent, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Main"})
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	sideChatSess, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: parent.ID,
		Owner:    collabsidechat.PluginID,
		Title:    "SideChat",
	})
	if err != nil {
		t.Fatalf("create sidechat session: %v", err)
	}
	sshSess, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: parent.ID,
		Owner:    "plume.ssh",
		Title:    "SSH",
	})
	if err != nil {
		t.Fatalf("create ssh session: %v", err)
	}
	subagentSess, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: parent.ID,
		Owner:    collabsubagents.PluginID,
		Title:    "Subagent",
	})
	if err != nil {
		t.Fatalf("create subagent session: %v", err)
	}

	sideToolByPlugin := stubRoleTool{name: "custom_side", pluginID: collabsidechat.PluginID, readOnly: true}
	sideToolByShort := stubRoleTool{name: collabsidechat.ToolDispatchTask, readOnly: false}
	sshToolByName := stubRoleTool{name: "plume.ssh/ssh_run", readOnly: false}
	sshToolByShort := stubRoleTool{name: "ssh_connect", readOnly: false}
	localBash := stubRoleTool{name: "bash", readOnly: false}
	localPS := stubRoleTool{name: "powershell", readOnly: false}

	// A009：store 为 nil、sessionID 为空、Owner 缺失或不匹配时，专属工具均须 fail-closed 拒绝。
	nilStoreFilter := roles.WrapToolFilter(nil, nil)
	if nilStoreFilter(sideChatSess.ID, sideToolByPlugin) || nilStoreFilter(sshSess.ID, sshToolByName) {
		t.Fatal("store 为 nil 时专属工具必须拒绝")
	}

	filter := roles.WrapToolFilter(nil, store)
	for _, tc := range []struct {
		name string
		sid  string
		tool agent.Tool
		want bool
	}{
		{"empty_sid_sidechat", "", sideToolByPlugin, false},
		{"missing_session_sidechat", "non-existent-sid", sideToolByShort, false},
		{"owner_missing_parent_sidechat", parent.ID, sideToolByPlugin, false},
		{"wrong_owner_subagent_sidechat", subagentSess.ID, sideToolByShort, false},
		{"matching_owner_sidechat", sideChatSess.ID, sideToolByPlugin, true},
		{"matching_owner_sidechat_short", sideChatSess.ID, sideToolByShort, true},
		{"wrong_owner_sidechat_ssh", sideChatSess.ID, sshToolByName, false},
		{"matching_owner_ssh", sshSess.ID, sshToolByName, true},
		{"matching_owner_ssh_short", sshSess.ID, sshToolByShort, true},
		{"ssh_blocks_local_bash", sshSess.ID, localBash, false},
		{"ssh_blocks_local_powershell", sshSess.ID, localPS, false},
		{"normal_allows_local_bash", parent.ID, localBash, true},
	} {
		if got := filter(tc.sid, tc.tool); got != tc.want {
			t.Fatalf("%s: got=%v want=%v", tc.name, got, tc.want)
		}
	}

	// A009：模拟 store 查询失败（已关闭库），专属工具必须 fail-closed 拒绝。
	closedStore, err := session.Open(ctx, filepath.Join(t.TempDir(), "closed.db"))
	if err != nil {
		t.Fatalf("open closed store: %v", err)
	}
	closedSess, err := closedStore.CreateWithOptions(ctx, session.CreateOptions{
		Owner: collabsidechat.PluginID,
		Title: "ClosedSide",
	})
	if err != nil {
		t.Fatalf("create closed session: %v", err)
	}
	if err := closedStore.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	closedFilter := roles.WrapToolFilter(nil, closedStore)
	if closedFilter(closedSess.ID, sideToolByPlugin) {
		t.Fatal("store 查询失败时专属工具必须 fail-closed 拒绝")
	}
	if closedFilter(closedSess.ID, sshToolByName) {
		t.Fatal("store 查询失败时 SSH 专属工具必须 fail-closed 拒绝")
	}
}

func TestSubsessionLaunchFailureRollbackAndAttachRuntimeDetach(t *testing.T) {
	ctx := context.Background()

	t.Run("launch_failure_revokes_policy_task_and_session", func(t *testing.T) {
		store := newCollabTestStore(t)
		a, rt, _ := newCollabTestState(t, store)
		parent, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Parent"})
		if err != nil {
			t.Fatalf("create parent: %v", err)
		}
		a.Sessions = []session.Summary{parent}

		sessCtl := sessionctl.New(a)
		turnCtl := turnctl.New(a, sessCtl)
		var startCalls atomic.Int32
		host := New(Deps{
			App:      a,
			Runtime:  rt,
			Sessions: sessCtl,
			Turns:    turnCtl,
			StartTurn: func(_ *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
				startCalls.Add(1)
				return false
			},
		})
		t.Cleanup(host.Close)

		var capDeps capext.Deps
		host.BindCapextDeps(&capDeps, store)
		detach := host.AttachRuntime(nil, store)
		t.Cleanup(detach)

		// A007：子会话 StartTurn 失败时，会话、角色策略与任务账本引用必须全部按 LIFO 撤销。
		_, launchErr := capDeps.CollabSubsessionOps.Launch(ctx, pluginapi.SubsessionLaunchRequest{
			ParentSessionID:    parent.ID,
			Owner:              collabsubagents.PluginID,
			Kind:               "subagent",
			Role:               "reviewer",
			ReadOnly:           true,
			ToolDenylist:       []string{"bash"},
			SystemPromptAppend: "Audit only",
			TaskID:             "task-a007-fail",
			StartTurn:          true,
			Prompt:             "inspect repo",
		})
		if launchErr == nil {
			t.Fatal("StartTurn 返回 false 时 Launch 必须返回错误")
		}
		if startCalls.Load() != 1 {
			t.Fatalf("期望 StartTurn 恰好调用 1 次，实际 %d", startCalls.Load())
		}
		allSessions, err := store.List(ctx)
		if err != nil {
			t.Fatalf("list sessions: %v", err)
		}
		if len(allSessions) != 1 || allSessions[0].ID != parent.ID {
			t.Fatalf("启动失败后新建子会话应被彻底删除，实际保留: %+v", allSessions)
		}
		if _, exists := rt.Collab.Tasks().Get("task-a007-fail"); exists {
			t.Fatal("启动失败后任务账本引用应被撤销")
		}
		remainingPolicies := 0
		host.RolePolicies().policies.Range(func(_, _ any) bool {
			remainingPolicies++
			return true
		})
		if remainingPolicies != 0 {
			t.Fatalf("启动失败后 RolePolicyStore 不应残留策略，实际 %d 条", remainingPolicies)
		}
	})

	t.Run("detach_clears_policies_restores_filter_and_unregisters_hook", func(t *testing.T) {
		store := newCollabTestStore(t)
		a, rt, reg := newCollabTestState(t, store)

		var prevFilterCalls atomic.Int32
		prevFilter := func(_ string, tool agent.Tool) bool {
			prevFilterCalls.Add(1)
			return tool == nil || tool.Definition().Name != "blocked_by_prev"
		}
		rt.Agent.SetSessionToolFilter(prevFilter)

		var autoRevealSubCalls, autoRevealUnsubCalls atomic.Int32
		host := New(Deps{
			App:     a,
			Runtime: rt,
			Panels: PanelBridge{
				AttachSubagentAutoReveal: func(_ func() bool, _ func(string, string)) func() {
					autoRevealSubCalls.Add(1)
					return func() { autoRevealUnsubCalls.Add(1) }
				},
			},
		})
		t.Cleanup(host.Close)

		detach1 := host.AttachRuntime(nil, store)
		// 重复 AttachRuntime 应先释放旧订阅，避免 Hook 重复叠加或订阅泄漏。
		detach2 := host.AttachRuntime(nil, store)

		if autoRevealSubCalls.Load() != 2 || autoRevealUnsubCalls.Load() != 1 {
			t.Fatalf("重复 AttachRuntime 应先撤销旧订阅: sub=%d unsub=%d", autoRevealSubCalls.Load(), autoRevealUnsubCalls.Load())
		}
		hookCount := 0
		for _, hk := range reg.Hooks() {
			if hk.Name == RolePolicyHookName {
				hookCount++
			}
		}
		if hookCount != 1 {
			t.Fatalf("重复 AttachRuntime 后同名 Hook 只应生效 1 次，实际 %d", hookCount)
		}

		sid := "sess-detach"
		_ = host.RolePolicies().Apply(ctx, capext.RoleToolPolicy{
			SessionID:    sid,
			Role:         "reviewer",
			ToolDenylist: []string{"bash"},
		})
		if rt.Agent.SessionToolFilter()(sid, stubRoleTool{name: "bash"}) {
			t.Fatal("挂载期间角色 Denylist 应生效拦截 bash")
		}

		// 旧 detach 已被替换清理，再调用应幂等无副作用。
		detach1()
		if _, ok := host.RolePolicies().Lookup(sid); !ok {
			t.Fatal("已失效的旧 detach 闭包不应清空新挂载的策略")
		}

		// A007：执行当前 detach（并重复调用验证幂等）后清空策略、恢复 prevFilter、卸载 Hook 并退订监听。
		detach2()
		detach2()
		if _, ok := host.RolePolicies().Lookup(sid); ok {
			t.Fatal("detach 后当前实例角色策略必须清空")
		}
		if autoRevealUnsubCalls.Load() != 2 {
			t.Fatalf("detach 应幂等注销自动展板监听，实际 unsub=%d", autoRevealUnsubCalls.Load())
		}
		if slices.ContainsFunc(reg.Hooks(), func(hk agent.Hook) bool { return hk.Name == RolePolicyHookName }) {
			t.Fatal("detach 后 RolePolicyHookName 必须从 agent.Registry 卸载")
		}
		restored := rt.Agent.SessionToolFilter()
		if restored == nil || !restored(sid, stubRoleTool{name: "bash"}) || restored(sid, stubRoleTool{name: "blocked_by_prev"}) {
			t.Fatal("detach 后应精确恢复先前的 prevFilter")
		}
		if prevFilterCalls.Load() == 0 {
			t.Fatal("恢复后的过滤器应实际调用 prevFilter")
		}
	})

	t.Run("detach_restores_nil_previous_filter", func(t *testing.T) {
		store := newCollabTestStore(t)
		a, rt, reg := newCollabTestState(t, store)
		rt.Agent.SetSessionToolFilter(nil)

		host := New(Deps{App: a, Runtime: rt})
		t.Cleanup(host.Close)

		detach := host.AttachRuntime(nil, store)
		if rt.Agent.SessionToolFilter() == nil {
			t.Fatal("AttachRuntime 应安装角色工具过滤器")
		}
		detach()
		if rt.Agent.SessionToolFilter() != nil {
			t.Fatal("先前过滤器为 nil 时，detach 必须将其恢复为 nil")
		}
		if slices.ContainsFunc(reg.Hooks(), func(hk agent.Hook) bool { return hk.Name == RolePolicyHookName }) {
			t.Fatal("detach 后 Hook 必须卸载")
		}
	})
}

func TestModelHarnessIDAndAttachedSessionToolFilter(t *testing.T) {
	if got := ModelHarnessID(state.ComposerModel{ProviderID: "openai", ModelID: "gpt-5"}); got != "" {
		t.Fatalf("原生模型不应返回外部引擎 ID，实际 %q", got)
	}
	ext := state.ComposerModel{
		ProviderID: "claude-code",
		PluginID:   "ext.claude",
		AgentID:    "claude-agent",
	}
	if got := ModelHarnessID(ext); got != "claude-agent" {
		t.Fatalf("期望优先返回 AgentID，实际 %q", got)
	}

	store := newCollabTestStore(t)
	a, rt, _ := newCollabTestState(t, store)
	host := New(Deps{App: a, Runtime: rt})
	t.Cleanup(host.Close)

	detach := host.AttachRuntime(nil, store)
	defer detach()
	combined := rt.Agent.SessionToolFilter()
	if !combined("top-session", stubRoleTool{name: "read_file", readOnly: true}) {
		t.Fatal("装配后应允许普通工具")
	}
	if !strings.Contains(RolePolicyHookName, "role-policy") {
		t.Fatalf("unexpected hook name: %q", RolePolicyHookName)
	}
}
