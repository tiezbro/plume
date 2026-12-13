package workflow

import "testing"

func TestRuntimeEnsureInitCreatesWorkspaceDirtyTracker(t *testing.T) {
	var rt Runtime
	rt.EnsureInit()
	if rt.WorkspaceDirty == nil {
		t.Fatal("Runtime.EnsureInit 应初始化 WorkspaceDirty")
	}
	ptr := rt.WorkspaceDirty
	rt.EnsureInit()
	if rt.WorkspaceDirty != ptr {
		t.Fatal("Runtime.EnsureInit 应保持 WorkspaceDirty 幂等不覆写")
	}
}
