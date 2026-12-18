package turnctl

import (
	"fmt"
	"sync"
	"testing"

	"plume/internal/app/state"
	"plume/internal/core/workspace"
)

func TestEngineSyncBarrierShutdownDoesNotRaceOnUIWorkspaceDirty(t *testing.T) {
	rt := state.NewRuntime(state.RuntimeOptions{})
	rt.ExpectAsyncDispatch()
	rt.BindDispatch(func(fn func()) { fn() })

	app := &state.App{RT: rt}
	ctrl := &Controller{App: app}
	ctrl.ensureEngineState()
	barrier := ctrl.barrier

	ws := t.TempDir()
	barrier.OnWorkspaceMutated(ws, "a.go", "b.go")
	snap1 := barrier.PeekDirtyForSession(ws, "s1")
	snap2 := barrier.PeekDirtyForSession(ws, "s2")
	if len(snap1.Paths) == 0 || len(snap2.Paths) == 0 {
		t.Fatalf("expected non-empty dirty snapshots before close, got %+v / %+v", snap1, snap2)
	}

	// 模拟应用进入关闭阶段：UI 派发器关闭后，多个在途外部引擎回合结束并尝试回写脏消费水位。
	rt.UI.Close()

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		sid := fmt.Sprintf("s%d", i+1)
		snap := workspace.DirtySnapshot{Version: snap1.Version, Paths: append([]string(nil), snap1.Paths...)}
		go func() {
			defer wg.Done()
			for range 20 {
				_ = barrier.PeekDirtyForSession(ws, sid)
				_ = barrier.ConsumeDirtyIfAcceptedForSession(ws, sid, snap)
			}
		}()
	}
	wg.Wait()
}
