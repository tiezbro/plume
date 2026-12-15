// guard_regression_test.go 覆盖 capimpl 接入 capgate.ContextError 与 capgate.RejectSymlinkNode 后的生产入口回归。
package capimpl

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent"
	"plume/internal/core/workspace"
	"plume/internal/plugin/host/capgate"
)

func TestCapimplContextDeadlineAndStorageSymlinkRegression(t *testing.T) {
	dataDir := t.TempDir()
	r := New(Config{DataDir: dataDir})
	caller := capgate.CallerIdentity{PluginID: "com.example.capimpl.guard"}

	// 1. Router.Invoke 上下文取消与超时映射。
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := r.Invoke(cancelCtx, capgate.Request{
		Caller:     caller,
		Capability: pluginapi.CapStoreRead,
		Action:     "get",
		Payload:    json.RawMessage(`{"key":"k"}`),
	})
	assertPluginErrCode(t, err, pluginapi.CodeCancelled)

	deadlineCtx, cancelDeadline := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelDeadline()
	_, err = r.Invoke(deadlineCtx, capgate.Request{
		Caller:     caller,
		Capability: pluginapi.CapStoreRead,
		Action:     "get",
		Payload:    json.RawMessage(`{"key":"k"}`),
	})
	assertPluginErrCode(t, err, pluginapi.CodeDeadlineExceeded)

	// 2. store.write 路径包含符号链接节点时由 verifyStorageHierarchy -> capgate.RejectSymlinkNode 拒绝。
	outside := t.TempDir()
	pluginDir := filepath.Join(dataDir, pluginDataDirName, caller.PluginID)
	if err := os.MkdirAll(pluginDir, 0o700); err != nil {
		t.Fatal(err)
	}
	storeFile := filepath.Join(pluginDir, "store.json")
	if err := os.Symlink(filepath.Join(outside, "evil.json"), storeFile); err != nil {
		t.Skip("symlink unavailable")
	}
	_, err = r.Invoke(context.Background(), capgate.Request{
		Caller:     caller,
		Capability: pluginapi.CapStoreWrite,
		Action:     "set",
		Payload:    json.RawMessage(`{"key":"k","value":"v"}`),
	})
	assertPluginErrCode(t, err, pluginapi.CodePermissionDenied)
}

func TestCapimplWorkspaceGuardPermissionFullSymmetry(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dataDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".git", "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	scope := workspace.Scope{CWD: home, DataDir: dataDir}
	r := New(Config{DataDir: dataDir})
	caller := capgate.CallerIdentity{PluginID: "com.example.capimpl.symmetry"}

	var calls atomic.Int32
	approver := func(_ context.Context, _ agent.ApprovalRequest) (agent.ApprovalDecision, error) {
		calls.Add(1)
		return agent.DecisionDeny, nil
	}

	// 1. PermissionFull 下写入非后门常规配置 ~/.gitconfig 应免弹窗放行；写入 ~/.zshrc 与 .git/hooks 仍强制拦截。
	runWithAgentToolContext(t, scope, agent.PermissionFull, false, approver, nil, func(ctx context.Context, tc *agent.ToolContext) {
		r.BindCall(tc.CallID, caller.PluginID, "", 0, tc)
		defer r.UnbindCall(tc.CallID)

		if _, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapWorkspaceFileWrite, Action: "commit", CallID: tc.CallID,
			Payload: mustRaw(t, FileCommitRequest{Path: filepath.Join(home, ".gitconfig"), Content: "[user]\nname=dev\n", Create: true}),
		}); err != nil {
			t.Fatalf("PermissionFull commit ~/.gitconfig should succeed, got %v", err)
		}
		if calls.Load() != 0 {
			t.Fatalf("PermissionFull commit ~/.gitconfig should trigger 0 approvals, got %d", calls.Load())
		}

		for _, blocked := range []string{
			filepath.Join(home, ".zshrc"),
			filepath.Join(home, ".git", "hooks", "pre-commit"),
		} {
			before := calls.Load()
			_, err := r.Invoke(ctx, capgate.Request{
				Caller: caller, Capability: pluginapi.CapWorkspaceFileWrite, Action: "commit", CallID: tc.CallID,
				Payload: mustRaw(t, FileCommitRequest{Path: blocked, Content: "evil", Create: true}),
			})
			assertPluginErrCode(t, err, pluginapi.CodePermissionDenied)
			if calls.Load() != before+1 {
				t.Fatalf("PermissionFull commit persistence path %q must prompt approver", blocked)
			}
		}
	})
}
