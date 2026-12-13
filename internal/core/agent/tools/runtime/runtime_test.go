package runtime

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/agent/runtime/wakeups"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/sandbox"
	"plume/internal/core/workspace/scratch"
)

func mustMarshal(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRegisterAndTopLevelToolFiltering(t *testing.T) {
	reg := agent.NewRegistry()
	Register(reg, Deps{})

	allNames := map[string]bool{}
	for _, d := range reg.DefinitionsFor(true) {
		allNames[d.Name] = true
	}
	for _, want := range []string{"bash_output", "monitor", "schedule_wakeup", "cron_create", "cron_list", "cron_delete"} {
		if !allNames[want] {
			t.Fatalf("顶层工具表缺少 %s", want)
		}
	}

	subNames := map[string]bool{}
	for _, d := range reg.DefinitionsFor(false) {
		subNames[d.Name] = true
	}
	if !subNames["bash_output"] {
		t.Fatal("子会话应保留 bash_output")
	}
	for _, topOnly := range []string{"monitor", "schedule_wakeup", "cron_create", "cron_list", "cron_delete"} {
		if !IsTopLevelOnlyTool(topOnly) {
			t.Fatalf("IsTopLevelOnlyTool(%q) 应为 true", topOnly)
		}
		if subNames[topOnly] {
			t.Fatalf("非顶层会话不应暴露 %s", topOnly)
		}
	}
	if IsTopLevelOnlyTool("bash_output") || IsTopLevelOnlyTool("bash") || IsTopLevelOnlyTool("read") {
		t.Fatal("普通工具不应判为 TopLevelOnly")
	}
}

func TestMonitorTopLevelGuardAndStreamingDelivery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell 验证跳过 Windows")
	}
	ws := t.TempDir()
	dataDir := t.TempDir()
	scratchMgr := scratch.NewManager(dataDir)
	sessDir, err := scratchMgr.EnsureSessionDir("sess-mon")
	if err != nil {
		t.Fatal(err)
	}

	batchCh := make(chan string, 4)
	bgMgr := bgjobs.NewManager(scratchMgr, func(_, _, payload string) {
		select {
		case batchCh <- payload:
		default:
		}
	}, nil)
	bgMgr.SetPollWaitInterval(0)
	defer bgMgr.CloseAll()

	reg := agent.NewRegistry()
	Register(reg, Deps{BgJobs: bgMgr})
	monTool, _ := reg.Lookup("monitor")
	boTool, _ := reg.Lookup("bash_output")

	// 非顶层会话禁止使用 monitor。
	subTC := &agent.ToolContext{
		SessionID:  "sess-sub",
		IsTopLevel: false,
		Scope:      workspace.Scope{CWD: ws, DataDir: dataDir},
		Permission: agent.PermissionAuto,
		BgJobs:     bgMgr,
	}
	subOut := monTool.Execute(context.Background(), subTC, mustMarshal(t, map[string]any{
		"command": "echo hi",
	}))
	if !subOut.IsError || !strings.Contains(subOut.Content, "top-level") {
		t.Fatalf("非顶层会话应拒绝 monitor：%#v", subOut)
	}

	// 顶层会话启动 monitor，验证 ANSI 清洗、max_events 钳位与到达上限自停送达。
	topTC := &agent.ToolContext{
		SessionID:  "sess-mon",
		CallID:     "call-mon-1",
		IsTopLevel: true,
		Scope:      workspace.Scope{CWD: ws, DataDir: dataDir, ScratchDirs: []string{sessDir}},
		Permission: agent.PermissionAuto,
		BgJobs:     bgMgr,
	}
	monOut := monTool.Execute(context.Background(), topTC, mustMarshal(t, map[string]any{
		"command":      `printf '\033[31mevent-one\033[0m\n\033[32mevent-two\033[0m\n'; sleep 30`,
		"description":  "watch test log",
		"max_events":   2,
		"idle_timeout": 5000,
	}))
	if monOut.IsError || !strings.Contains(monOut.Content, "Started monitor") {
		t.Fatalf("顶层 monitor 启动失败：%#v", monOut)
	}
	var det struct {
		JobID     string `json:"jobId"`
		MaxEvents int    `json:"maxEvents"`
	}
	if err := json.Unmarshal(monOut.Details, &det); err != nil || det.JobID == "" || det.MaxEvents != 2 {
		t.Fatalf("monitor Details 异常：%s", string(monOut.Details))
	}

	select {
	case payload := <-batchCh:
		if !strings.Contains(payload, "event-one") || !strings.Contains(payload, "event-two") {
			t.Fatalf("monitor 送达应含清洗后事件行：%q", payload)
		}
		if strings.Contains(payload, "\x1b[") {
			t.Fatalf("monitor 送达应剥离 ANSI 转义：%q", payload)
		}
		if !strings.Contains(payload, "reached max_events limit (2)") {
			t.Fatalf("到达 max_events 后应自停并说明原因：%q", payload)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("超时未收到 monitor 批次送达")
	}

	// 验证 bash_output 可以查询该 monitor 状态及 kill 幂等。
	boOut := boTool.Execute(context.Background(), topTC, mustMarshal(t, map[string]any{
		"job_id": det.JobID,
		"kill":   true,
	}))
	if boOut.IsError || !strings.Contains(boOut.Content, "stopped") {
		t.Fatalf("bash_output kill monitor 异常：%#v", boOut)
	}
}

func TestBashOutputWaitSecondsAndIncrementalBuffers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell 验证跳过 Windows")
	}
	ws := t.TempDir()
	dataDir := t.TempDir()
	scratchMgr := scratch.NewManager(dataDir)
	sessDir, err := scratchMgr.EnsureSessionDir("sess-bo")
	if err != nil {
		t.Fatal(err)
	}
	bgMgr := bgjobs.NewManager(scratchMgr, nil, nil)
	bgMgr.SetPollWaitInterval(3 * time.Second)
	defer bgMgr.CloseAll()

	reg := agent.NewRegistry()
	Register(reg, Deps{BgJobs: bgMgr})
	boTool, _ := reg.Lookup("bash_output")

	tc := &agent.ToolContext{
		SessionID:  "sess-bo",
		IsTopLevel: true,
		Scope:      workspace.Scope{CWD: ws, DataDir: dataDir, ScratchDirs: []string{sessDir}},
		Permission: agent.PermissionAuto,
		BgJobs:     bgMgr,
	}
	snap, err := bgMgr.Launch(bgjobs.LaunchRequest{
		SessionID: "sess-bo",
		Command:   "echo first-line; sleep 10",
		CWD:       ws,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 首次读取拿到 first-line（并推进游标）。
	out1 := boTool.Execute(context.Background(), tc, mustMarshal(t, map[string]any{"job_id": snap.ID}))
	if out1.IsError || !strings.Contains(out1.Content, "running") {
		t.Fatalf("首次读取应成功并标 running：%#v", out1)
	}

	// 第二次在 3s 退避窗口内传 wait_seconds=1：到期应优雅返回 running 快照而非报错。
	out2 := boTool.Execute(context.Background(), tc, mustMarshal(t, map[string]any{
		"id":           snap.ID,
		"wait_seconds": 1,
	}))
	if out2.IsError || !strings.Contains(out2.Content, "running") {
		t.Fatalf("wait_seconds 到期不应报错而应返回运行中快照：%#v", out2)
	}

	// kill=true 立即终止。
	killOut := boTool.Execute(context.Background(), tc, mustMarshal(t, map[string]any{
		"job_id": snap.ID,
		"kill":   true,
	}))
	if killOut.IsError || !strings.Contains(killOut.Content, "stopped") {
		t.Fatalf("kill 应终止任务并标 stopped：%#v", killOut)
	}
}

func TestWakeupAndCronToolsTopLevelReasonAndDescribeCron(t *testing.T) {
	var clockMu sync.Mutex
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, time.Local)
	wakeMgr := wakeups.NewManagerWithClock(nil, nil, time.Hour, func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	})
	defer wakeMgr.Close()

	reg := agent.NewRegistry()
	Register(reg, Deps{Wakeups: wakeMgr})
	swTool, _ := reg.Lookup("schedule_wakeup")
	ccTool, _ := reg.Lookup("cron_create")
	clTool, _ := reg.Lookup("cron_list")
	cdTool, _ := reg.Lookup("cron_delete")

	// 1. 非顶层会话全部拒绝。
	subTC := &agent.ToolContext{SessionID: "s-sub", IsTopLevel: false, Wakeups: wakeMgr}
	for _, pair := range []struct {
		tool agent.Tool
		in   any
	}{
		{swTool, map[string]any{"delay_seconds": 60, "prompt": "check", "reason": "wait ci"}},
		{ccTool, map[string]any{"cron": "*/5 * * * *", "prompt": "poll", "reason": "poll deploy"}},
		{clTool, map[string]any{}},
		{cdTool, map[string]any{"id": "wake-1"}},
	} {
		out := pair.tool.Execute(context.Background(), subTC, mustMarshal(t, pair.in))
		if !out.IsError || !strings.Contains(out.Content, "top-level") {
			t.Fatalf("非顶层会话调用 %s 应拒绝：%#v", pair.tool.Definition().Name, out)
		}
	}

	topTC := &agent.ToolContext{SessionID: "s-top", CallID: "call-w1", IsTopLevel: true, Wakeups: wakeMgr}

	// 2. 强制非空 reason。
	if out := swTool.Execute(context.Background(), topTC, mustMarshal(t, map[string]any{
		"delay_seconds": 120, "prompt": "check", "reason": "   ",
	})); !out.IsError || !strings.Contains(out.Content, "reason") {
		t.Fatalf("schedule_wakeup 空 reason 应拒绝：%#v", out)
	}
	if out := ccTool.Execute(context.Background(), topTC, mustMarshal(t, map[string]any{
		"cron": "*/5 * * * *", "prompt": "poll", "reason": "",
	})); !out.IsError || !strings.Contains(out.Content, "reason") {
		t.Fatalf("cron_create 空 reason 应拒绝：%#v", out)
	}

	// 3. schedule_wakeup：小于 60s 抬升至 60s；大于 24h 拒绝。
	swOut := swTool.Execute(context.Background(), topTC, mustMarshal(t, map[string]any{
		"delay_seconds": 15, "prompt": "check CI", "reason": "waiting for CI",
	}))
	if swOut.IsError || !strings.Contains(swOut.Content, "one-time delayed check") || !strings.Contains(swOut.Content, "raised to the 60s minimum") {
		t.Fatalf("schedule_wakeup 返回异常：%#v", swOut)
	}
	if tooFar := swTool.Execute(context.Background(), topTC, mustMarshal(t, map[string]any{
		"delay_seconds": 90000, "prompt": "later", "reason": "too far",
	})); !tooFar.IsError {
		t.Fatalf("超过 24h 的 schedule_wakeup 应拒绝：%#v", tooFar)
	}

	// 4. cron_create：可整除步长翻译人话，非整除步长保留原 cron；并区分 recurring=true vs false。
	recurOut := ccTool.Execute(context.Background(), topTC, mustMarshal(t, map[string]any{
		"cron": "*/5 * * * *", "prompt": "check deploy", "reason": "polling deploy", "recurring": true,
	}))
	if recurOut.IsError || !strings.Contains(recurOut.Content, "Every 5 minutes (*/5 * * * *)") || !strings.Contains(recurOut.Content, "recurring poll") {
		t.Fatalf("整除周期 cron 应带人话频率与 recurring poll：%#v", recurOut)
	}
	nonDivOut := ccTool.Execute(context.Background(), topTC, mustMarshal(t, map[string]any{
		"cron": "*/7 * * * *", "prompt": "odd check", "reason": "odd cadence", "recurring": false,
	}))
	if nonDivOut.IsError || !strings.Contains(nonDivOut.Content, "*/7 * * * *") || strings.Contains(nonDivOut.Content, "Every 7 minutes") || !strings.Contains(nonDivOut.Content, "one-time schedule") {
		t.Fatalf("非整除 cron 应保留原式不编人话且标 one-time schedule：%#v", nonDivOut)
	}

	// 5. cron_list 展示三类区分，cron_delete 删除成功与不存在报错。
	listOut := clTool.Execute(context.Background(), topTC, mustMarshal(t, map[string]any{}))
	if listOut.IsError ||
		!strings.Contains(listOut.Content, "[one-time check]") ||
		!strings.Contains(listOut.Content, "[recurring poll: Every 5 minutes (*/5 * * * *)]") ||
		!strings.Contains(listOut.Content, "[one-time schedule: */7 * * * *]") {
		t.Fatalf("cron_list 输出区分异常：%#v", listOut)
	}
	delOut := cdTool.Execute(context.Background(), topTC, mustMarshal(t, map[string]any{"id": "wake-1"}))
	if delOut.IsError || !strings.Contains(delOut.Content, "Cancelled wake-1") {
		t.Fatalf("cron_delete 应成功取消 wake-1：%#v", delOut)
	}
	if dupDel := cdTool.Execute(context.Background(), topTC, mustMarshal(t, map[string]any{"id": "wake-1"})); !dupDel.IsError {
		t.Fatalf("重复删除已取消的 wake-1 应报错：%#v", dupDel)
	}
}

type triggerOnceWriter struct {
	needle  string
	once    sync.Once
	onMatch func()
	mu      sync.Mutex
	buf     strings.Builder
}

func (w *triggerOnceWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.buf.Write(p)
	matched := strings.Contains(w.buf.String(), w.needle)
	w.mu.Unlock()
	if matched && w.onMatch != nil {
		w.once.Do(w.onMatch)
	}
	return len(p), nil
}

func TestRunBashForegroundCanceledReturnsExplicitStoppedMessage(t *testing.T) {
	const wantCanceled = "命令在完成前已被取消，结果不可视为执行成功。"
	if got := formatCanceledBashOutput(nil, ""); got != wantCanceled {
		t.Fatalf("空缓冲取消文案不符：got=%q", got)
	}
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell 取消语义验证跳过 Windows")
	}
	ws := t.TempDir()
	dataDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tc := &agent.ToolContext{
		SessionID:  "sess-bash-cancel",
		CallID:     "call-bash-cancel",
		IsTopLevel: true,
		Scope:      workspace.Scope{CWD: ws, DataDir: dataDir},
		Permission: agent.PermissionAuto,
	}
	lw := &triggerOnceWriter{needle: "partial-before-cancel", onMatch: cancel}
	out := RunBashForeground(ctx, tc, BashExecSpec{
		Command:    `echo partial-before-cancel; sleep 30`,
		Policy:     sandbox.Policy{Mode: sandbox.ModeFullAccess, WorkspaceRoot: ws},
		LiveWriter: lw,
	})
	if !out.IsError || out.Status != "stopped" {
		t.Fatalf("取消前台命令应返回 IsError=true 且 Status=stopped：%#v", out)
	}
	if !strings.Contains(out.Content, "partial-before-cancel") || !strings.Contains(out.Content, wantCanceled) {
		t.Fatalf("取消输出应保留已有片段并附加明确取消说明：%q", out.Content)
	}
}
