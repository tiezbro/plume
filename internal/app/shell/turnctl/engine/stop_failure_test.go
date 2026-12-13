// stop_failure_test.go 验证外部引擎所有异常终态按规范原因派发一次 StopFailure。
package engine

import (
	"context"
	"errors"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"testing"
)

func TestPluginEngineStopFailureCanonicalReasons(t *testing.T) {
	for _, kind := range []string{"error", "aborted", "interrupted", "max_turns", "stalled", "done", "missing-runner"} {
		t.Run(kind, func(t *testing.T) {
			st := openTestStore(t)
			sum, err := st.Create(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			k := agent.NewKernel(st, agent.NewRegistry())
			calls := 0
			k.SetTurnLifecycle(agent.TurnLifecycle{OnStopFailure: func(ctx context.Context, sid, tid, cwd, perm, reason string) {
				if ctx.Err() != nil || tid == "" || sid != sum.ID || reason != kind && !(kind == "missing-runner" && reason == "error") {
					t.Errorf("错误通知元数据：sid=%q tid=%q reason=%q ctx=%v", sid, tid, reason, ctx.Err())
				}
				calls++
			}})
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			runner := newTestRunner()
			runner.onRun = func(context.Context, string, pluginapi.EngineTurnRequest, func(pluginapi.EngineTurnEvent)) (pluginapi.EngineTurnResult, error) {
				if kind == "aborted" {
					cancel(context.Canceled)
					return pluginapi.EngineTurnResult{}, context.Canceled
				}
				if kind == "interrupted" {
					cancel(agent.ErrTurnInterrupted)
					return pluginapi.EngineTurnResult{}, context.Canceled
				}
				if kind == "error" {
					return pluginapi.EngineTurnResult{}, errors.New("external engine failure")
				}
				return pluginapi.EngineTurnResult{StopReason: kind, Text: "response"}, nil
			}
			cfg := PluginEngineConfig{Runner: runner, Store: st, Model: state.ComposerModel{AgentID: "eng-a", ProviderID: "eng-a", ModelID: "sample"}}
			if kind == "missing-runner" {
				cfg.Runner = nil
			}
			res, _ := NewPluginTurnEngine(cfg).RunTurn(ctx, k, agent.TurnRequest{SessionID: sum.ID, Text: "test", Permission: agent.PermissionAuto, Scope: workspace.Scope{CWD: t.TempDir()}}, agent.TurnCallbacks{})
			want := 1
			if kind == "done" {
				want = 0
			}
			if calls != want {
				t.Fatalf("StopFailure 次数=%d want=%d stop=%+v", calls, want, res.Stop)
			}
			if kind == "interrupted" && res.Stop.Reason != session.StopReasonInterrupted {
				t.Fatalf("中断原因未保存：%+v", res.Stop)
			}
		})
	}
}
