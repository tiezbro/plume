// worktree_collab_scheduled_rules_test.go 验证宿主常驻调度器作为唯一调度规则权威的完整边界行为：
// 时间表达与计划校验、固定时区时钟下每日/间隔任务展示与 CheckDue 执行对齐、重启补跑、停用保持停止及忙碌去重。
package capext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/runtime/capext/scheduled"
	"plume/internal/plugin/runtime/capimpl"
)

func TestParseScheduledDailyTimeAndValidateScheduledTask(t *testing.T) {
	for _, raw := range []string{"00:00", "09:30", "23:59", " 07:05 "} {
		h, m, norm, err := scheduled.ParseDailyTime(raw)
		if err != nil {
			t.Fatalf("scheduled.ParseDailyTime(%q) 意外失败: %v", raw, err)
		}
		if norm != fmt.Sprintf("%02d:%02d", h, m) {
			t.Fatalf("scheduled.ParseDailyTime(%q) normalized=%q 与 %02d:%02d 不一致", raw, norm, h, m)
		}
	}
	for _, bad := range []string{"", "9:00", "24:00", "12:60", "-1:00", "ab:cd", "12:30:00", "12-30"} {
		if _, _, _, err := scheduled.ParseDailyTime(bad); !errors.Is(err, scheduled.ErrInvalidDailyTime) {
			t.Fatalf("scheduled.ParseDailyTime(%q) 期望 scheduled.ErrInvalidDailyTime，实际 %v", bad, err)
		}
	}

	if err := scheduled.ValidateTask(nil); !errors.Is(err, scheduled.ErrEmptyName) {
		t.Fatalf("scheduled.ValidateTask(nil) 期望 scheduled.ErrEmptyName，实际 %v", err)
	}

	cases := []struct {
		name string
		task pluginapi.ScheduledTask
		want error
	}{
		{
			name: "empty name",
			task: pluginapi.ScheduledTask{Prompt: "hi", Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00"},
			want: scheduled.ErrEmptyName,
		},
		{
			name: "empty prompt",
			task: pluginapi.ScheduledTask{Name: "t", Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00"},
			want: scheduled.ErrEmptyPrompt,
		},
		{
			name: "invalid kind",
			task: pluginapi.ScheduledTask{Name: "t", Prompt: "hi", Kind: "weekly"},
			want: scheduled.ErrInvalidKind,
		},
		{
			name: "invalid daily time",
			task: pluginapi.ScheduledTask{Name: "t", Prompt: "hi", Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "25:00"},
			want: scheduled.ErrInvalidDailyTime,
		},
		{
			name: "zero interval",
			task: pluginapi.ScheduledTask{Name: "t", Prompt: "hi", Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 0},
			want: scheduled.ErrInvalidInterval,
		},
		{
			name: "negative interval",
			task: pluginapi.ScheduledTask{Name: "t", Prompt: "hi", Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: -5},
			want: scheduled.ErrInvalidInterval,
		},
	}
	for _, tc := range cases {
		task := tc.task
		if err := scheduled.ValidateTask(&task); !errors.Is(err, tc.want) {
			t.Fatalf("%s: got err=%v, want %v", tc.name, err, tc.want)
		}
	}

	valid := pluginapi.ScheduledTask{
		ID:         "  t-1  ",
		Name:       "  晨间巡检  ",
		Prompt:     "  检查构建状态  ",
		CWD:        "  /workspace/app  ",
		Kind:       " daily ",
		DailyTime:  " 08:15 ",
		LastStatus: " done ",
	}
	if err := scheduled.ValidateTask(&valid); err != nil {
		t.Fatalf("合法任务校验失败: %v", err)
	}
	if valid.ID != "t-1" || valid.Name != "晨间巡检" || valid.Prompt != "检查构建状态" ||
		valid.CWD != "/workspace/app" || valid.DailyTime != "08:15" || valid.LastStatus != pluginapi.ScheduledTaskStatusDone {
		t.Fatalf("归一化结果异常: %+v", valid)
	}

	weird := valid
	weird.LastStatus = "weird-status"
	if err := scheduled.ValidateTask(&weird); err != nil || weird.LastStatus != pluginapi.ScheduledTaskStatusIdle {
		t.Fatalf("非法 LastStatus 应归一化为 idle: err=%v status=%q", err, weird.LastStatus)
	}

	// 宿主校验维持 IntervalMinutes >= 1，允许超过表单 1440 分钟编辑范围的既有或长周期计划。
	longInterval := pluginapi.ScheduledTask{
		Name:            "每两日归档",
		Prompt:          "整理日志",
		Kind:            pluginapi.ScheduledTaskKindInterval,
		IntervalMinutes: 2880,
	}
	if err := scheduled.ValidateTask(&longInterval); err != nil {
		t.Fatalf("宿主应接受 IntervalMinutes > 1440 的计划: %v", err)
	}
}

func TestScheduledDailyAndIntervalDisplayExecutionParity(t *testing.T) {
	for _, tz := range []*time.Location{
		time.FixedZone("UTC+8", 8*3600),
		time.FixedZone("UTC-5", -5*3600),
	} {
		t.Run(tz.String(), func(t *testing.T) {
			var clockMu sync.Mutex
			now := time.Date(2026, 5, 1, 8, 0, 0, 0, tz)
			setNow := func(ts time.Time) {
				clockMu.Lock()
				now = ts
				clockMu.Unlock()
			}
			clock := func() time.Time {
				clockMu.Lock()
				defer clockMu.Unlock()
				return now
			}

			host := &stubScheduledHost{busy: map[string]bool{}}
			sched, err := scheduled.NewScheduler(t.TempDir(), host, scheduled.SchedulerOptions{Clock: clock})
			if err != nil {
				t.Fatalf("scheduled.NewScheduler: %v", err)
			}

			// 1. 每日 09:00 任务：触发前、正好到点、跨日后、跨年边界。
			dailyRes, err := sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
				Task: pluginapi.ScheduledTask{
					Name:      "日报",
					Prompt:    "总结昨日提交",
					Enabled:   true,
					Kind:      pluginapi.ScheduledTaskKindDaily,
					DailyTime: "09:00",
				},
			})
			if err != nil {
				t.Fatalf("SaveTask daily: %v", err)
			}
			day1Due := time.Date(2026, 5, 1, 9, 0, 0, 0, tz)
			day2Due := time.Date(2026, 5, 2, 9, 0, 0, 0, tz)
			day3Due := time.Date(2026, 5, 3, 9, 0, 0, 0, tz)

			if dailyRes.Task.NextRunAt != day1Due.UnixMilli() {
				t.Fatalf("创建每日任务返回 NextRunAt 异常: got=%v want=%v", time.UnixMilli(dailyRes.Task.NextRunAt).In(tz), day1Due)
			}

			// 触发前（08:30 与 08:59:59）：不触发且展示仍为当日 09:00。
			for _, before := range []time.Time{
				time.Date(2026, 5, 1, 8, 30, 0, 0, tz),
				time.Date(2026, 5, 1, 8, 59, 59, 0, tz),
			} {
				setNow(before)
				if got := sched.CheckDue(context.Background()); got != 0 {
					t.Fatalf("触发前 %v 不应执行，got=%d", before, got)
				}
				gotTask, ok := sched.Get(dailyRes.Task.ID)
				if !ok || gotTask.NextRunAt != day1Due.UnixMilli() {
					t.Fatalf("触发前 %v 展示 NextRunAt 异常: got=%v want=%v", before, time.UnixMilli(gotTask.NextRunAt).In(tz), day1Due)
				}
			}

			// 正好到点 09:00:00：精准触发 1 次，触发后展示推进到次日 09:00。
			setNow(day1Due)
			if got := sched.CheckDue(context.Background()); got != 1 {
				t.Fatalf("正好到点 09:00 应触发 1 次，got=%d", got)
			}
			afterDay1, _ := sched.Get(dailyRes.Task.ID)
			if afterDay1.LastRunAt != day1Due.UnixMilli() || afterDay1.NextRunAt != day2Due.UnixMilli() {
				t.Fatalf("到点触发后状态异常: last=%v next=%v", time.UnixMilli(afterDay1.LastRunAt).In(tz), time.UnixMilli(afterDay1.NextRunAt).In(tz))
			}

			// 同日后续时刻（09:01、14:00、23:59）不再触发，展示稳定为次日 09:00。
			for _, later := range []time.Time{
				time.Date(2026, 5, 1, 9, 1, 0, 0, tz),
				time.Date(2026, 5, 1, 14, 0, 0, 0, tz),
				time.Date(2026, 5, 1, 23, 59, 0, 0, tz),
			} {
				setNow(later)
				if got := sched.CheckDue(context.Background()); got != 0 {
					t.Fatalf("同日已执行后 %v 不应重跑，got=%d", later, got)
				}
				list := sched.ListTasks()
				if list[0].NextRunAt != day2Due.UnixMilli() {
					t.Fatalf("同日 %v 展示 NextRunAt 异常: got=%v want=%v", later, time.UnixMilli(list[0].NextRunAt).In(tz), day2Due)
				}
			}

			// 跨日后次日 08:59:59 尚未到点，09:00:00 准时触发并推进至第三日 09:00。
			setNow(time.Date(2026, 5, 2, 8, 59, 59, 0, tz))
			if got := sched.CheckDue(context.Background()); got != 0 {
				t.Fatalf("跨日触发前不应执行，got=%d", got)
			}
			setNow(day2Due)
			if got := sched.CheckDue(context.Background()); got != 1 {
				t.Fatalf("跨日到点应触发 1 次，got=%d", got)
			}
			afterDay2, _ := sched.Get(dailyRes.Task.ID)
			if afterDay2.NextRunAt != day3Due.UnixMilli() {
				t.Fatalf("跨日执行后 NextRunAt 异常: got=%v want=%v", time.UnixMilli(afterDay2.NextRunAt).In(tz), day3Due)
			}

			// 晚于当日时刻创建（10:00 创建 09:00 任务）：当日不误补跑，展示并等待次日 09:00。
			setNow(time.Date(2026, 5, 2, 10, 0, 0, 0, tz))
			lateRes, err := sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
				Task: pluginapi.ScheduledTask{
					Name:      "晚建日报",
					Prompt:    "检查变更",
					Enabled:   true,
					Kind:      pluginapi.ScheduledTaskKindDaily,
					DailyTime: "09:00",
				},
			})
			if err != nil {
				t.Fatalf("SaveTask late daily: %v", err)
			}
			if lateRes.Task.NextRunAt != day3Due.UnixMilli() {
				t.Fatalf("晚于当日点创建应展示次日 09:00: got=%v want=%v", time.UnixMilli(lateRes.Task.NextRunAt).In(tz), day3Due)
			}
			setNow(time.Date(2026, 5, 2, 10, 5, 0, 0, tz))
			if got := sched.CheckDue(context.Background()); got != 0 {
				t.Fatalf("晚于当日点创建的任务不应在当日补跑，got=%d", got)
			}

			// 跨年边界（12/31 23:30 -> 次年 01/01 09:00）。
			dec31 := time.Date(2026, 12, 31, 23, 30, 0, 0, tz)
			wantJan1 := time.Date(2027, 1, 1, 9, 0, 0, 0, tz)
			gotDec, ok := scheduled.NextRunAt(dailyRes.Task, dec31)
			if !ok || !gotDec.Equal(wantJan1) {
				t.Fatalf("跨年边界计算异常: got=%v ok=%v want=%v", gotDec, ok, wantJan1)
			}
			if _, ok := scheduled.NextRunAt(dailyRes.Task, time.Time{}); ok {
				t.Fatal("零值参考时刻应返回 false")
			}

			// 2. 间隔任务：首次创建、上次执行后锁定锚点、错过多个周期仅补跑一次。
			if err := sched.RemoveTask(dailyRes.Task.ID); err != nil {
				t.Fatal(err)
			}
			if err := sched.RemoveTask(lateRes.Task.ID); err != nil {
				t.Fatal(err)
			}
			ivBase := time.Date(2026, 5, 10, 8, 0, 0, 0, tz)
			setNow(ivBase)
			ivRes, err := sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
				Task: pluginapi.ScheduledTask{
					Name:            "每15分钟巡检",
					Prompt:          "检查服务",
					Enabled:         true,
					Kind:            pluginapi.ScheduledTaskKindInterval,
					IntervalMinutes: 15,
				},
			})
			if err != nil {
				t.Fatalf("SaveTask interval: %v", err)
			}
			ivDue1 := ivBase.Add(15 * time.Minute)
			ivDue2 := ivBase.Add(30 * time.Minute)
			if ivRes.Task.NextRunAt != ivDue1.UnixMilli() {
				t.Fatalf("首次创建间隔任务 NextRunAt 异常: got=%v want=%v", time.UnixMilli(ivRes.Task.NextRunAt).In(tz), ivDue1)
			}

			// 未到期时展示锁定锚点 08:15，不随查询时刻漂移。
			setNow(ivBase.Add(10 * time.Minute))
			if got := sched.CheckDue(context.Background()); got != 0 {
				t.Fatalf("间隔未到期不应触发，got=%d", got)
			}
			midTask, _ := sched.Get(ivRes.Task.ID)
			if midTask.NextRunAt != ivDue1.UnixMilli() {
				t.Fatalf("间隔触发前展示应锁定 08:15，实际=%v", time.UnixMilli(midTask.NextRunAt).In(tz))
			}

			// 到点 08:15 执行一次；08:20 查询时仍锁定上次执行锚点 08:30（而非 08:20+15m=08:35）。
			setNow(ivDue1)
			if got := sched.CheckDue(context.Background()); got != 1 {
				t.Fatalf("间隔到点应触发 1 次，got=%d", got)
			}
			setNow(ivBase.Add(20 * time.Minute))
			afterFirst, _ := sched.Get(ivRes.Task.ID)
			if afterFirst.NextRunAt != ivDue2.UnixMilli() {
				t.Fatalf("上次执行后 08:20 展示应为 08:30，实际=%v", time.UnixMilli(afterFirst.NextRunAt).In(tz))
			}

			// 错过多个周期（从 08:15 跳到 09:05，跳过 3 个周期）：仅补跑 1 次，并推进下次至 09:20。
			catchupAt := ivBase.Add(65 * time.Minute)
			setNow(catchupAt)
			if got := sched.CheckDue(context.Background()); got != 1 {
				t.Fatalf("错过多个周期应只补跑 1 次，got=%d", got)
			}
			afterCatchup, _ := sched.Get(ivRes.Task.ID)
			wantAfterCatchup := catchupAt.Add(15 * time.Minute)
			if afterCatchup.LastRunAt != catchupAt.UnixMilli() || afterCatchup.NextRunAt != wantAfterCatchup.UnixMilli() {
				t.Fatalf("多周期补跑后状态异常: last=%v next=%v wantNext=%v",
					time.UnixMilli(afterCatchup.LastRunAt).In(tz),
					time.UnixMilli(afterCatchup.NextRunAt).In(tz),
					wantAfterCatchup,
				)
			}
			if got := sched.CheckDue(context.Background()); got != 0 {
				t.Fatalf("补跑后同周期不应连发，got=%d", got)
			}
		})
	}
}

func TestScheduledRestartCatchupDisabledBusyAndCapRouteConsistency(t *testing.T) {
	tz := time.FixedZone("UTC+8", 8*3600)
	dataDir := t.TempDir()
	storePath := scheduled.StorePath(dataDir)
	if err := os.MkdirAll(filepath.Dir(storePath), 0o755); err != nil {
		t.Fatal(err)
	}

	// 写入无 nextRunAt 字段的旧格式任务文件，覆盖到期、停用与运行/待审批忙碌三类任务。
	day1At8 := time.Date(2026, 6, 1, 8, 0, 0, 0, tz).UnixMilli()
	legacyJSON := fmt.Sprintf(`{
  "version": 1,
  "tasks": [
    {
      "id": "legacy-daily-due",
      "name": "旧每日任务",
      "prompt": "跑日报",
      "kind": "daily",
      "dailyTime": "09:00",
      "enabled": true,
      "createdAt": %d,
      "updatedAt": %d,
      "lastStatus": "idle"
    },
    {
      "id": "legacy-disabled",
      "name": "旧停用任务",
      "prompt": "不要运行",
      "kind": "interval",
      "intervalMinutes": 10,
      "enabled": false,
      "createdAt": %d,
      "updatedAt": %d,
      "lastStatus": "idle"
    },
    {
      "id": "legacy-busy",
      "name": "旧忙碌任务",
      "prompt": "等审批时勿重跑",
      "kind": "interval",
      "intervalMinutes": 15,
      "enabled": true,
      "createdAt": %d,
      "updatedAt": %d,
      "lastRunAt": %d,
      "lastSessionId": "sess-waiting-approval",
      "lastStatus": "running"
    }
  ]
}`, day1At8, day1At8, day1At8, day1At8, day1At8, day1At8, day1At8)
	if err := os.WriteFile(storePath, []byte(legacyJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// 模拟应用在当日 11:00 重启恢复：旧每日任务错过 09:00，旧忙碌任务会话仍在等待审批。
	var clockMu sync.Mutex
	curNow := time.Date(2026, 6, 1, 11, 0, 0, 0, tz)
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curNow
	}
	host := &stubScheduledHost{
		busy: map[string]bool{"sess-waiting-approval": true},
	}
	sched, err := scheduled.NewScheduler(dataDir, host, scheduled.SchedulerOptions{Clock: clock})
	if err != nil {
		t.Fatalf("重启加载 scheduled.Scheduler 失败: %v", err)
	}

	loaded := sched.ListTasks()
	if len(loaded) != 3 {
		t.Fatalf("应无损加载 3 条旧任务，got=%d", len(loaded))
	}
	byID := make(map[string]pluginapi.ScheduledTask, len(loaded))
	for _, item := range loaded {
		byID[item.ID] = item
	}
	if byID["legacy-disabled"].NextRunAt != 0 {
		t.Fatalf("停用旧任务 NextRunAt 必须为 0，got=%d", byID["legacy-disabled"].NextRunAt)
	}
	wantTomorrow9 := time.Date(2026, 6, 2, 9, 0, 0, 0, tz).UnixMilli()
	if byID["legacy-daily-due"].NextRunAt != wantTomorrow9 {
		t.Fatalf("重启加载每日任务 NextRunAt 异常: got=%v want=%v",
			time.UnixMilli(byID["legacy-daily-due"].NextRunAt).In(tz),
			time.UnixMilli(wantTomorrow9).In(tz),
		)
	}

	// 重启补跑：仅 legacy-daily-due 触发 1 次；停用与等待审批任务均不触发。
	if got := sched.CheckDue(context.Background()); got != 1 {
		t.Fatalf("重启补跑应仅触发 1 个空闲到期任务，got=%d", got)
	}
	host.mu.Lock()
	launches := append([]string(nil), host.launches...)
	host.mu.Unlock()
	if len(launches) != 1 || launches[0] != "legacy-daily-due" {
		t.Fatalf("重启补跑目标异常: %v", launches)
	}

	// 等待审批会话释放空闲后，下一轮扫描才补跑 legacy-busy；停用任务始终保持停止。
	host.mu.Lock()
	host.busy["sess-waiting-approval"] = false
	host.mu.Unlock()
	if got := sched.CheckDue(context.Background()); got != 1 {
		t.Fatalf("忙碌解除后应补跑 legacy-busy 1 次，got=%d", got)
	}
	disabledSnap, _ := sched.Get("legacy-disabled")
	if disabledSnap.LastRunAt != 0 || disabledSnap.NextRunAt != 0 {
		t.Fatalf("停用任务应始终保持停止: %+v", disabledSnap)
	}

	// 验证 wakeups.schedule 路由各动作返回的 NextRunAt 与 UnseenFailureCount 一致。
	router := capimpl.New(capimpl.Config{})
	RegisterAll(router, Deps{ScheduledOps: sched})
	caller := testWorktreeCollabCaller(scheduled.PluginID)

	toggleOn := true
	rawToggle, err := invokeSess(t, router, caller, pluginapi.CapWakeupsSchedule, pluginapi.WakeupActionSave, "", pluginapi.ScheduledTaskSaveRequest{
		Task:          pluginapi.ScheduledTask{ID: "legacy-disabled"},
		ToggleEnabled: &toggleOn,
	})
	if err != nil {
		t.Fatalf("wakeups save toggleOn 失败: %v", err)
	}
	var saveResp pluginapi.ScheduledTaskSaveResponse
	if err := json.Unmarshal(rawToggle, &saveResp); err != nil {
		t.Fatal(err)
	}
	wantEnabledNext := curNow.Add(10 * time.Minute).UnixMilli()
	if !saveResp.Task.Enabled || saveResp.Task.NextRunAt != wantEnabledNext {
		t.Fatalf("启用后 save 返回 NextRunAt 异常: task=%+v want=%d", saveResp.Task, wantEnabledNext)
	}
	// 停用→启用后从当前时刻重新起算周期，立刻扫描不得因停用期间旧 CreatedAt 偷跑。
	if got := sched.CheckDue(context.Background()); got != 0 {
		t.Fatalf("停用转启用后立刻 CheckDue 不得偷跑，got=%d", got)
	}

	rawList, err := invokeSess(t, router, caller, pluginapi.CapWakeupsSchedule, pluginapi.WakeupActionList, "", pluginapi.ScheduledTaskListRequest{
		Scope: pluginapi.WakeupScopeTasks,
	})
	if err != nil {
		t.Fatalf("wakeups list 失败: %v", err)
	}
	var listResp pluginapi.ScheduledTaskListResponse
	if err := json.Unmarshal(rawList, &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp.ServerNowUnixMs != curNow.UnixMilli() || listResp.UnseenFailureCount != 0 {
		t.Fatalf("list 响应元信息异常: %+v", listResp)
	}
	foundEnabled := false
	for _, item := range listResp.Tasks {
		if item.ID == "legacy-disabled" {
			foundEnabled = true
			if item.NextRunAt != saveResp.Task.NextRunAt {
				t.Fatalf("list 与 save 返回 NextRunAt 不一致: list=%d save=%d", item.NextRunAt, saveResp.Task.NextRunAt)
			}
		}
	}
	if !foundEnabled {
		t.Fatal("list 中未找到 legacy-disabled")
	}

	// 模拟立即运行后 NextRunAt 同步推进。
	clockMu.Lock()
	curNow = curNow.Add(3 * time.Minute)
	runAt := curNow
	clockMu.Unlock()
	rawRun, err := invokeSess(t, router, caller, pluginapi.CapWakeupsSchedule, pluginapi.WakeupActionRunNow, "", pluginapi.ScheduledTaskRunNowRequest{
		TaskID: "legacy-disabled",
	})
	if err != nil {
		t.Fatalf("wakeups run_now 失败: %v", err)
	}
	var runResp pluginapi.ScheduledTaskRunNowResponse
	if err := json.Unmarshal(rawRun, &runResp); err != nil {
		t.Fatal(err)
	}
	wantAfterRun := runAt.Add(10 * time.Minute).UnixMilli()
	if runResp.Task.LastRunAt != runAt.UnixMilli() || runResp.Task.NextRunAt != wantAfterRun {
		t.Fatalf("run_now 返回时间异常: last=%d next=%d wantNext=%d", runResp.Task.LastRunAt, runResp.Task.NextRunAt, wantAfterRun)
	}
}

func TestScheduledAnchorResetOnEnableAndPlanEditPreservedOnRenameAndRestart(t *testing.T) {
	tz := time.FixedZone("UTC+8", 8*3600)
	dataDir := t.TempDir()
	var clockMu sync.Mutex
	curNow := time.Date(2026, 6, 10, 8, 0, 0, 0, tz)
	setNow := func(ts time.Time) {
		clockMu.Lock()
		curNow = ts
		clockMu.Unlock()
	}
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curNow
	}

	host := &stubScheduledHost{busy: map[string]bool{}}
	sched, err := scheduled.NewScheduler(dataDir, host, scheduled.SchedulerOptions{Clock: clock})
	if err != nil {
		t.Fatalf("scheduled.NewScheduler: %v", err)
	}

	// 1. 08:00 新建默认停用的每日 09:00 任务，11:00 才启用：展示次日 09:00，11:00:15 绝不偷跑，重启后仍不偷跑。
	created, err := sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			Name:      "晨报草稿",
			Prompt:    "汇总进展",
			Enabled:   false,
			Kind:      pluginapi.ScheduledTaskKindDaily,
			DailyTime: "09:00",
		},
	})
	if err != nil {
		t.Fatalf("SaveTask draft: %v", err)
	}
	taskID := created.Task.ID

	setNow(time.Date(2026, 6, 10, 11, 0, 0, 0, tz))
	toggleOn := true
	enabledRes, err := sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task:          pluginapi.ScheduledTask{ID: taskID},
		ToggleEnabled: &toggleOn,
	})
	if err != nil {
		t.Fatalf("SaveTask toggleOn: %v", err)
	}
	wantDay2At9 := time.Date(2026, 6, 11, 9, 0, 0, 0, tz)
	if enabledRes.Task.NextRunAt != wantDay2At9.UnixMilli() {
		t.Fatalf("11:00 启用每日 09:00 任务应展示次日 09:00，got=%v", time.UnixMilli(enabledRes.Task.NextRunAt).In(tz))
	}
	setNow(time.Date(2026, 6, 10, 11, 0, 15, 0, tz))
	if got := sched.CheckDue(context.Background()); got != 0 {
		t.Fatalf("11:00 启用后 15s 不得因旧 CreatedAt 偷跑，got=%d", got)
	}

	// 仅改名不重置锚点，重启后持久化 anchorAt 依然阻止偷跑，并在次日 09:00 准时触发。
	setNow(time.Date(2026, 6, 10, 11, 5, 0, 0, tz))
	if _, err := sched.SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			ID:        taskID,
			Name:      "晨报正式版",
			Prompt:    "汇总进展",
			Enabled:   true,
			Kind:      pluginapi.ScheduledTaskKindDaily,
			DailyTime: "09:00",
		},
	}); err != nil {
		t.Fatalf("rename task: %v", err)
	}
	restarted, err := scheduled.NewScheduler(dataDir, host, scheduled.SchedulerOptions{Clock: clock})
	if err != nil {
		t.Fatalf("restart scheduler: %v", err)
	}
	setNow(time.Date(2026, 6, 10, 11, 6, 0, 0, tz))
	if got := restarted.CheckDue(context.Background()); got != 0 {
		t.Fatalf("重启后应保留 anchorAt，11:06 不得误补跑，got=%d", got)
	}
	setNow(wantDay2At9)
	if got := restarted.CheckDue(context.Background()); got != 1 {
		t.Fatalf("次日 09:00 应准时触发 1 次，got=%d", got)
	}

	// 2. 次日 09:00 跑完后，12:00 把计划改为每日 11:00：展示第三日 11:00，12:00:15 绝不按旧 LastRunAt(09:00) 偷跑。
	setNow(time.Date(2026, 6, 11, 12, 0, 0, 0, tz))
	editedDaily, err := restarted.SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			ID:        taskID,
			Name:      "晨报正式版",
			Prompt:    "汇总进展",
			Enabled:   true,
			Kind:      pluginapi.ScheduledTaskKindDaily,
			DailyTime: "11:00",
		},
	})
	if err != nil {
		t.Fatalf("edit daily time: %v", err)
	}
	wantDay3At11 := time.Date(2026, 6, 12, 11, 0, 0, 0, tz)
	if editedDaily.Task.NextRunAt != wantDay3At11.UnixMilli() {
		t.Fatalf("12:00 改为每日 11:00 应展示次日 11:00，got=%v", time.UnixMilli(editedDaily.Task.NextRunAt).In(tz))
	}
	setNow(time.Date(2026, 6, 11, 12, 0, 15, 0, tz))
	if got := restarted.CheckDue(context.Background()); got != 0 {
		t.Fatalf("12:00 改为每日 11:00 后 15s 不得偷跑，got=%d", got)
	}

	// 3. 12:30 改为每 10 分钟间隔任务（上次运行在 09:00）：展示 12:40，12:30:15 绝不偷跑，12:40 准时触发。
	setNow(time.Date(2026, 6, 11, 12, 30, 0, 0, tz))
	editedIV, err := restarted.SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			ID:              taskID,
			Name:            "晨报正式版",
			Prompt:          "汇总进展",
			Enabled:         true,
			Kind:            pluginapi.ScheduledTaskKindInterval,
			IntervalMinutes: 10,
		},
	})
	if err != nil {
		t.Fatalf("edit to interval: %v", err)
	}
	wantIVAt1240 := time.Date(2026, 6, 11, 12, 40, 0, 0, tz)
	if editedIV.Task.NextRunAt != wantIVAt1240.UnixMilli() {
		t.Fatalf("12:30 改为每 10 分钟应展示 12:40，got=%v", time.UnixMilli(editedIV.Task.NextRunAt).In(tz))
	}
	setNow(time.Date(2026, 6, 11, 12, 30, 15, 0, tz))
	if got := restarted.CheckDue(context.Background()); got != 0 {
		t.Fatalf("改为间隔计划后 15s 不得因旧 LastRunAt 偷跑，got=%d", got)
	}
	// 12:35 仅改提示词，不重置 12:30 锚点：展示仍为 12:40，12:40 准时触发。
	setNow(time.Date(2026, 6, 11, 12, 35, 0, 0, tz))
	renamedIV, err := restarted.SaveTask(pluginapi.ScheduledTaskSaveRequest{
		Task: pluginapi.ScheduledTask{
			ID:              taskID,
			Name:            "晨报正式版",
			Prompt:          "汇总进展与风险",
			Enabled:         true,
			Kind:            pluginapi.ScheduledTaskKindInterval,
			IntervalMinutes: 10,
		},
	})
	if err != nil {
		t.Fatalf("edit prompt only: %v", err)
	}
	if renamedIV.Task.NextRunAt != wantIVAt1240.UnixMilli() {
		t.Fatalf("仅改提示词不得重置周期锚点: got=%v want=%v", time.UnixMilli(renamedIV.Task.NextRunAt).In(tz), wantIVAt1240)
	}
	setNow(wantIVAt1240)
	if got := restarted.CheckDue(context.Background()); got != 1 {
		t.Fatalf("12:40 到点应准时触发 1 次，got=%d", got)
	}
}
