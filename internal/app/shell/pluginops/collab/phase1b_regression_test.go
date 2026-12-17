package collab

import (
	"context"
	"path/filepath"
	"testing"

	"plume/internal/core/session"
	"plume/internal/plugin/runtime/capext"
)

func TestRolePolicyStoreStrictEmptyAndRestrictedFailClosed(t *testing.T) {
	ctx := context.Background()
	st, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	restricted, err := st.CreateWithOptions(ctx, session.CreateOptions{
		Owner: "dev.example.bots", Restricted: true, IsolatedContext: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	normal, err := st.CreateWithOptions(ctx, session.CreateOptions{Title: "normal"})
	if err != nil {
		t.Fatal(err)
	}

	roles := NewRolePolicyStore()
	filter := roles.WrapToolFilter(nil, st)
	hook := roles.AgentHookWithStore(st)
	readTool := stubRoleTool{name: "read", readOnly: true}
	writeTool := stubRoleTool{name: "write", readOnly: false}

	// 1. 策略缺失时受限会话必须 fail-closed（拒全部工具且强制只读），普通会话不受影响。
	if filter(restricted.ID, readTool) || !hook.SessionReadOnly(restricted.ID) {
		t.Fatal("restricted session without policy must deny all tools and stay read-only")
	}
	if !filter(normal.ID, readTool) || hook.SessionReadOnly(normal.ID) {
		t.Fatal("normal session without policy must keep default behavior")
	}

	// 2. StrictAllowlist=true 且空切片拒绝全部工具（包括 read）。
	if err := roles.Apply(ctx, capext.RoleToolPolicy{
		SessionID: restricted.ID, ReadOnly: true, StrictAllowlist: true, ToolAllowlist: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	if filter(restricted.ID, readTool) || filter(restricted.ID, writeTool) {
		t.Fatal("strict empty allowlist must reject all tools including read-only")
	}

	// 3. 显式白名单放行 read 但仍阻断 write；ClearAll 后再次 fail-closed。
	_ = roles.Apply(ctx, capext.RoleToolPolicy{
		SessionID: restricted.ID, ReadOnly: true, StrictAllowlist: true, ToolAllowlist: []string{"read", "write"},
	})
	if !filter(restricted.ID, readTool) || filter(restricted.ID, writeTool) {
		t.Fatal("read-only allowlist should permit read and deny write")
	}
	roles.ClearAll()
	if filter(restricted.ID, readTool) || !hook.SessionReadOnly(restricted.ID) {
		t.Fatal("ClearAll must return restricted session to fail-closed")
	}
}
