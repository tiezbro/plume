// scheduled_schedule_parity_test.go 在真实桌面壳层（宿主 ScheduledTaskScheduler + 内置 plume.scheduled 插件 + 原生管理页）中，
// 以固定时区与虚拟时钟端到端验证：创建/修改/启停/立即运行/列表刷新的界面展示与宿主 NextRunAt 完全一致，
// 以及关闭管理页后后台准时触发、运行中与待审批时不重复触发。
package shell

import (
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/plugin/runtime/capext"
)

func formatScheduledLocalDisplay(ms int64) string {
	return "下次运行：" + time.UnixMilli(ms).In(time.Local).Format("2006/1/2 15:04:05")
}

func TestScheduledUnifiedRulesDisplayExecutionAndClosedPageRun(t *testing.T) {
	baseTime := time.Date(2026, 6, 1, 8, 0, 0, 0, time.Local)
	var nowUnixNano atomic.Int64
	nowUnixNano.Store(baseTime.UnixNano())
	clock := func() time.Time { return time.Unix(0, nowUnixNano.Load()).In(time.Local) }
	setClock := func(ts time.Time) { nowUnixNano.Store(ts.UnixNano()) }

	tickCh := make(chan time.Time, 8)
	checkDoneCh := make(chan int, 8)

	h, pluginRT := setupPlan09Harness(t, func(a *app) *capext.ScheduledTaskScheduler {
		sched, err := capext.NewScheduledTaskScheduler(a.DataDir, &shellScheduledTurnHost{app: a}, capext.ScheduledSchedulerOptions{
			Clock:               clock,
			StartupCatchupDelay: -1,
			AfterFunc:           func(time.Duration, func()) capext.ScheduledTimerStopper { return noopTimerStopper{} },
			TickCh:              tickCh,
			OnCheckDone:         func(n int) { checkDoneCh <- n },
		})
		if err != nil {
			t.Fatalf("NewScheduledTaskScheduler 失败: %v", err)
		}
		return sched
	})

	// 消耗启动即刻触发的首次空检查（StartupCatchupDelay < 0）。
	select {
	case <-checkDoneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待调度器启动补跑检查超时")
	}

	var turnMu sync.Mutex
	var launchedSIDs []string
	h.app.startTurnFn = func(view *state.SessionView, _ string, _ []llm.Content, _ bool, _ state.ComposerModel, _ ...llm.FileAttachment) bool {
		turnMu.Lock()
		launchedSIDs = append(launchedSIDs, view.Id)
		turnMu.Unlock()
		return true
	}

	// 1. 打开原生「定时任务」独立管理页。
	h.app.OpenPluginRailPage(scheduledRailPageKey)
	h.app.Signals.Notify()
	h.applyUntil("定时任务原生独立页已打开", func() bool {
		h.tester.Frame()
		return h.app.MainWindow().ActivePluginRailPage == scheduledRailPageKey && h.tester.HasText("定时任务")
	})

	// 2. 创建每日 09:00 启用任务：验证插件 RPC 与界面展示均与宿主权威 NextRunAt 完全一致。
	createResp := invokeScheduledRPCWithHarness(t, h, pluginRT, "scheduled.save", pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			Name:      "统一规则验证任务",
			Prompt:    "检查构建状态",
			Enabled:   true,
			Kind:      pluginapi.ScheduledTaskKindDaily,
			DailyTime: "09:00",
		},
	})
	var created struct {
		Task  pluginapi.ScheduledTask   `json:"task"`
		Tasks []pluginapi.ScheduledTask `json:"tasks"`
	}
	if err := json.Unmarshal(createResp.Result, &created); err != nil || created.Task.ID == "" {
		t.Fatalf("解码创建响应失败: err=%v raw=%s", err, string(createResp.Result))
	}
	taskID := created.Task.ID
	wantDaily9 := time.Date(2026, 6, 1, 9, 0, 0, 0, time.Local).UnixMilli()
	if created.Task.NextRunAt != wantDaily9 || len(created.Tasks) != 1 || created.Tasks[0].NextRunAt != wantDaily9 {
		t.Fatalf("创建响应 NextRunAt 与宿主预期不一致: task=%d list=%+v want=%d", created.Task.NextRunAt, created.Tasks, wantDaily9)
	}
	h.applyUntil("创建后管理页展示宿主确认的 09:00 下次运行时间", func() bool {
		h.tester.Frame()
		return h.tester.HasText(formatScheduledLocalDisplay(wantDaily9))
	})

	// 3. 修改计划为每日 10:30：界面即时拿到并展示同一份新 NextRunAt。
	_ = invokeScheduledRPCWithHarness(t, h, pluginRT, "scheduled.save", pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			ID:        taskID,
			Name:      "统一规则验证任务",
			Prompt:    "检查构建状态",
			Enabled:   true,
			Kind:      pluginapi.ScheduledTaskKindDaily,
			DailyTime: "10:30",
		},
	})
	wantDaily1030 := time.Date(2026, 6, 1, 10, 30, 0, 0, time.Local).UnixMilli()
	h.applyUntil("修改每日时刻后管理页即时展示 10:30", func() bool {
		h.tester.Frame()
		return h.tester.HasText(formatScheduledLocalDisplay(wantDaily1030))
	})

	// 4. 停用与重新启用：停用展示「已停用」且宿主 NextRunAt==0；重启用后恢复展示 10:30。
	toggleOff := false
	_ = invokeScheduledRPCWithHarness(t, h, pluginRT, "scheduled.save", pluginapi.ScheduledTaskSaveRequest{
		Task:          pluginapi.ScheduledTask{ID: taskID},
		ToggleEnabled: &toggleOff,
	})
	if hostTasks := h.app.scheduledSched.ListTasks(); len(hostTasks) != 1 || hostTasks[0].NextRunAt != 0 {
		t.Fatalf("停用后宿主 NextRunAt 应为 0，got=%+v", hostTasks)
	}
	h.applyUntil("停用后管理页展示下次运行：已停用", func() bool {
		h.tester.Frame()
		return h.tester.HasText("下次运行：已停用")
	})

	toggleOn := true
	_ = invokeScheduledRPCWithHarness(t, h, pluginRT, "scheduled.save", pluginapi.ScheduledTaskSaveRequest{
		Task:          pluginapi.ScheduledTask{ID: taskID},
		ToggleEnabled: &toggleOn,
	})
	h.applyUntil("重新启用后管理页恢复展示宿主 NextRunAt", func() bool {
		h.tester.Frame()
		return h.tester.HasText(formatScheduledLocalDisplay(wantDaily1030))
	})

	// 5. 改为每 20 分钟间隔任务并在 08:05 立即运行：界面与宿主同时更新到 08:25。
	_ = invokeScheduledRPCWithHarness(t, h, pluginRT, "scheduled.save", pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			ID:              taskID,
			Name:            "统一规则验证任务",
			Prompt:          "检查构建状态",
			Enabled:         true,
			Kind:            pluginapi.ScheduledTaskKindInterval,
			IntervalMinutes: 20,
		},
	})
	runNowAt := time.Date(2026, 6, 1, 8, 5, 0, 0, time.Local)
	setClock(runNowAt)
	runResp := invokeScheduledRPCWithHarness(t, h, pluginRT, "scheduled.run_now", map[string]any{"taskId": taskID})
	var runData struct {
		Task      pluginapi.ScheduledTask   `json:"task"`
		Tasks     []pluginapi.ScheduledTask `json:"tasks"`
		SessionID string                    `json:"sessionId"`
	}
	if err := json.Unmarshal(runResp.Result, &runData); err != nil || runData.SessionID == "" {
		t.Fatalf("解码 run_now 响应失败: err=%v raw=%s", err, string(runResp.Result))
	}
	wantNext825 := time.Date(2026, 6, 1, 8, 25, 0, 0, time.Local).UnixMilli()
	if runData.Task.NextRunAt != wantNext825 || len(runData.Tasks) != 1 || runData.Tasks[0].NextRunAt != wantNext825 {
		t.Fatalf("立即运行后 NextRunAt 与宿主不一致: task=%d tasks=%+v want=%d", runData.Task.NextRunAt, runData.Tasks, wantNext825)
	}
	h.applyUntil("立即运行后管理页展示 08:25 下次运行时间", func() bool {
		h.tester.Frame()
		return h.tester.HasText(formatScheduledLocalDisplay(wantNext825))
	})

	// 6. 推进到 08:12 刷新列表：展示必须锁定上次执行锚点 08:25（不得偏成 08:32）。
	setClock(time.Date(2026, 6, 1, 8, 12, 0, 0, time.Local))
	listResp := invokeScheduledRPCWithHarness(t, h, pluginRT, "scheduled.list", map[string]any{})
	var listed struct {
		Tasks []pluginapi.ScheduledTask `json:"tasks"`
	}
	if err := json.Unmarshal(listResp.Result, &listed); err != nil || len(listed.Tasks) != 1 {
		t.Fatalf("解码 list 响应失败: err=%v", err)
	}
	if listed.Tasks[0].NextRunAt != wantNext825 {
		t.Fatalf("08:12 列表刷新必须锁定锚点 08:25，got=%v", time.UnixMilli(listed.Tasks[0].NextRunAt).In(time.Local))
	}

	// 7. 关闭管理页：后台常驻调度器仍在展示的精确时刻 08:25:00 触发，08:24:59 不提前触发。
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if h.app.MainWindow().ActivePluginRailPage != "" {
		t.Fatalf("按 Esc 应关闭管理页，当前页=%q", h.app.MainWindow().ActivePluginRailPage)
	}

	runTick := func(ts time.Time, label string) int {
		t.Helper()
		setClock(ts)
		tickCh <- ts
		var triggered int
		h.applyUntil(label, func() bool {
			select {
			case triggered = <-checkDoneCh:
				return true
			default:
				return false
			}
		})
		return triggered
	}

	if got := runTick(time.Date(2026, 6, 1, 8, 24, 59, 0, time.Local), "关页后到点前检查完成"); got != 0 {
		t.Fatalf("08:24:59 未到点不应触发，got=%d", got)
	}
	if got := runTick(time.Date(2026, 6, 1, 8, 25, 0, 0, time.Local), "关页后正好到点 08:25 触发"); got != 1 {
		t.Fatalf("关页后正好到点 08:25 应触发 1 次，got=%d", got)
	}

	turnMu.Lock()
	lastSID := launchedSIDs[len(launchedSIDs)-1]
	turnMu.Unlock()

	// 8. 重新打开管理页：拿到的仍是宿主最新确认的 08:45 下次运行时间。
	wantNext845 := time.Date(2026, 6, 1, 8, 45, 0, 0, time.Local).UnixMilli()
	h.app.OpenPluginRailPage(scheduledRailPageKey)
	h.app.Signals.Notify(kit.DomainPlugins)
	h.applyUntil("重开管理页展示关页运行后推进的 08:45", func() bool {
		h.tester.Frame()
		return h.app.MainWindow().ActivePluginRailPage == scheduledRailPageKey &&
			h.tester.HasText(formatScheduledLocalDisplay(wantNext845))
	})

	// 9. 会话正在运行或等待审批时，即使跨过下一周期 08:45 也严格避免重复触发；释放后才补跑 1 次。
	if v := h.app.Views[lastSID]; v != nil {
		v.Cancel = func() {}
	}
	if got := runTick(time.Date(2026, 6, 1, 8, 46, 0, 0, time.Local), "运行中跳过重叠触发"); got != 0 {
		t.Fatalf("会话运行中不应重复触发，got=%d", got)
	}
	if v := h.app.Views[lastSID]; v != nil {
		v.Cancel = nil
	}
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Req: agent.ApprovalRequest{SessionID: lastSID, ToolName: "bash", Title: "定时任务命令审批"},
	})
	if got := runTick(time.Date(2026, 6, 1, 8, 47, 0, 0, time.Local), "待审批跳过重叠触发"); got != 0 {
		t.Fatalf("会话待审批时不应重复触发，got=%d", got)
	}
	h.app.AgentRuntime.Approvals = nil
	if got := runTick(time.Date(2026, 6, 1, 8, 48, 0, 0, time.Local), "解除忙碌后补跑 1 次"); got != 1 {
		t.Fatalf("解除忙碌后应补跑 1 次，got=%d", got)
	}

	// 10. 09:05 将已运行任务的间隔缩短为 10 分钟（旧 LastRunAt=08:48）：展示 09:15，15 秒后扫描绝不按旧锚点偷跑。
	editAt := time.Date(2026, 6, 1, 9, 5, 0, 0, time.Local)
	setClock(editAt)
	_ = invokeScheduledRPCWithHarness(t, h, pluginRT, "scheduled.save", pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			ID:              taskID,
			Name:            "统一规则验证任务",
			Prompt:          "检查构建状态",
			Enabled:         true,
			Kind:            pluginapi.ScheduledTaskKindInterval,
			IntervalMinutes: 10,
		},
	})
	wantNext915 := time.Date(2026, 6, 1, 9, 15, 0, 0, time.Local).UnixMilli()
	h.applyUntil("缩短间隔后管理页展示 09:15", func() bool {
		h.tester.Frame()
		return h.tester.HasText(formatScheduledLocalDisplay(wantNext915))
	})
	if got := runTick(time.Date(2026, 6, 1, 9, 5, 15, 0, time.Local), "改计划后 15s 不得偷跑"); got != 0 {
		t.Fatalf("改计划后 15s 不得按旧 LastRunAt 偷跑，got=%d", got)
	}
	if got := runTick(time.Date(2026, 6, 1, 9, 15, 0, 0, time.Local), "新计划 09:15 准时触发"); got != 1 {
		t.Fatalf("新计划 09:15 应准时触发 1 次，got=%d", got)
	}
	assertTesterDiagnosticsClean(t, h.tester)
}
