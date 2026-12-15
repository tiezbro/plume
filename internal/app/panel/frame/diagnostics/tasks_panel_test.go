// tasks_panel_test.go 无头测试右侧「后台任务」面板：按需端口发现、停止/红 X 强停二次确认、256KiB 尾窗与 ≤2MiB 完整日志及外部定位高亮。
package diagnostics

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	statediag "plume/internal/app/state/diagnostics"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/ui/tokens/theme"
)

func assertNoReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现绑定/视图内非法写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

func TestTasksPanelDiscoverPortsStopForceKillAndFullLog(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "job.log")
	// 写入超过 256KiB 的日志以触发尾窗截断与完整日志按钮。
	bigContent := "HEAD-START-MARKER\n" + strings.Repeat("line-payload-0123456789\n", 13000) + "TAIL-END-MARKER\n"
	if err := os.WriteFile(logPath, []byte(bigContent), 0o600); err != nil {
		t.Fatalf("写入测试日志失败：%v", err)
	}

	now := time.Date(2026, 12, 4, 18, 0, 0, 0, time.UTC)
	st := &statediag.JobsPanelState{}
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	jobs := []bgjobs.JobSnapshot{
		{
			ID:          "job-dev",
			SessionID:   "s1",
			Kind:        bgjobs.KindCommand,
			Command:     "pnpm dev",
			Description: "本地开发服务",
			Status:      bgjobs.StatusRunning,
			LogPath:     logPath,
			StartedAt:   now.Add(-65 * time.Second),
		},
	}

	discoverCalls := 0
	var openedURL, copiedText string
	var stopCalls []bool

	host := TasksHost{
		SessionID:   func() string { return "s1" },
		Shown:       true,
		Reduced:     true,
		Now:         now,
		ScratchRoot: dir,
		Jobs:        func() []bgjobs.JobSnapshot { return jobs },
		OnDiscoverEndpoints: func(sid string, _ []bgjobs.JobSnapshot) {
			discoverCalls++
			st.SetEndpoints(sid, map[string][]bgjobs.ServiceEndpoint{
				"job-dev": {{Host: "127.0.0.1", Port: 5173, URL: "http://127.0.0.1:5173/", IsHTTP: true}},
			}, "", now)
		},
		OnStopJob: func(_ string, jobID string, force bool) error {
			stopCalls = append(stopCalls, force)
			for i := range jobs {
				if jobs[i].ID == jobID {
					if force {
						fin := now
						jobs[i].Status = bgjobs.StatusStopped
						jobs[i].FinishedAt = &fin
					} else {
						jobs[i].Status = bgjobs.StatusStopping
					}
				}
			}
			return nil
		},
		OnOpenURL:  func(rawURL, _ string) { openedURL = rawURL },
		OnCopyText: func(text string) { copiedText = text },
	}

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildTasksPanel(st, host)
		BuildTasksOverlays(st, host)
	}, 520, 720)

	// 1. 首帧打开面板：按需触发一次端口发现，展示整秒计时 1m05s 与端口签 127.0.0.1:5173。
	tester.Frame()
	if discoverCalls != 1 {
		t.Fatalf("面板首次打开应按需触发 1 次端口发现，got=%d", discoverCalls)
	}
	tester.Frame()
	if discoverCalls != 1 {
		t.Fatalf("后续帧不应重复触发端口发现，got=%d", discoverCalls)
	}
	if _, ok := tester.Find("1m05s"); !ok {
		t.Fatalf("应展示整秒耗时 1m05s，texts=%v", tester.Texts())
	}
	if err := tester.Click("127.0.0.1:5173"); err != nil {
		t.Fatalf("点击端口签失败：%v", err)
	}
	if openedURL != "http://127.0.0.1:5173/" {
		t.Fatalf("点击端口签应打开 URL，got=%q", openedURL)
	}
	if err := tester.Click("复制服务地址"); err != nil {
		t.Fatalf("点击复制地址失败：%v", err)
	}
	if copiedText != "http://127.0.0.1:5173/" {
		t.Fatalf("点击复制地址应复制 URL，got=%q", copiedText)
	}

	// 2. 展开卡片读取 256KiB 尾窗（truncated=true）-> 点击「查看完整日志」读取开头 ≤2MiB 内容。
	if err := tester.Click("本地开发服务"); err != nil {
		t.Fatalf("展开任务卡片失败：%v", err)
	}
	tester.Frame()
	cache := st.OutputCacheFor("job-dev")
	if !cache.Truncated || !strings.Contains(cache.Text, "TAIL-END-MARKER") {
		t.Fatalf("超过 256KiB 日志应截断并显示尾部标记：trunc=%v len=%d", cache.Truncated, len(cache.Text))
	}
	if err := tester.Click("查看完整日志"); err != nil {
		t.Fatalf("点击查看完整日志失败：%v", err)
	}
	tester.Frame()
	if !st.FullLogDrawerOpen || !strings.Contains(st.FullLogText, "HEAD-START-MARKER") {
		t.Fatalf("完整日志抽屉应打开并包含开头内容：open=%v len=%d err=%q", st.FullLogDrawerOpen, len(st.FullLogText), st.FullLogError)
	}
	st.CloseFullLog()
	SyncTasksState(st)
	tester.Frame()

	// 3. 软停 -> 进入 StatusStopping 显露红 X 强停按钮 -> 点击红 X 弹二次确认 -> 确认强停。
	if err := tester.Click("停止"); err != nil {
		t.Fatalf("点击停止失败：%v", err)
	}
	tester.Frame()
	if len(stopCalls) != 1 || stopCalls[0] != false {
		t.Fatalf("首次停止应为 force=false，got=%v", stopCalls)
	}
	if err := tester.Click("强制结束"); err != nil {
		t.Fatalf("点击停止中红色 X 强停按钮失败：%v", err)
	}
	tester.Frame()
	if st.ConfirmForceKill == nil || st.ConfirmForceKill.JobID != "job-dev" {
		t.Fatalf("点击强停按钮应弹出二次确认框，got=%+v", st.ConfirmForceKill)
	}
	if _, ok := tester.Find("强制结束这个任务？"); !ok {
		t.Fatalf("二次确认弹窗标题缺失，texts=%v", tester.Texts())
	}
	if err := tester.Click("强制结束"); err != nil {
		t.Fatalf("点击确认强停按钮失败：%v", err)
	}
	tester.Frame()
	if len(stopCalls) != 2 || stopCalls[1] != true {
		t.Fatalf("二次确认后应调用 force=true 强停，got=%v", stopCalls)
	}
	if jobs[0].Status != bgjobs.StatusStopped || st.ConfirmForceKill != nil {
		t.Fatalf("强停完成后应更新状态并关闭确认框：status=%v confirm=%+v", jobs[0].Status, st.ConfirmForceKill)
	}

	// 4. 筛选切换（运行中为空态 -> 切回已结束显示已停止任务）验证 1.0 Segmented 信号驱动。
	if err := tester.Click("运行中"); err != nil {
		t.Fatalf("切换筛选至运行中失败：%v", err)
	}
	tester.Frame()
	if st.Filter != statediag.JobFilterRunning {
		t.Fatalf("筛选应切换为 JobFilterRunning，got=%v", st.Filter)
	}
	if _, ok := tester.Find("还没有后台任务或子智能体"); !ok {
		t.Fatalf("全部任务已结束后筛选「运行中」应展示空态，texts=%v", tester.Texts())
	}
	if err := tester.Click("已结束"); err != nil {
		t.Fatalf("切换筛选至已结束失败：%v", err)
	}
	tester.Frame()
	if _, ok := tester.Find("本地开发服务"); !ok {
		t.Fatalf("切换至「已结束」应展示已停止任务卡片，texts=%v", tester.Texts())
	}
	assertNoReactiveIssues(t, tester)
}
