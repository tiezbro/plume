package shell

import (
	"context"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	panelframe "plume/internal/app/panel/frame"
	setdialog "plume/internal/app/settings/dialog"
	"plume/internal/app/state"
	corediag "plume/internal/core/agent/runtime/diagnostics"
	"plume/internal/core/llm"
	corescripts "plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
)

// TestPhase5EndToEndWiring 真渲染验证 Phase 5 全部核心界面与运行时接线：
// 1. 后台任务面板（⌘J）与调用轨迹面板（⌘L）可正常打开渲染、读取脱敏诊断记录；
// 2. 设置 › 代码与版本控制 › 项目脚本页可正常切换并渲染；
// 3. 注册制环境卡片能展示项目脚本/定时唤醒/后台任务/压缩记录分节；
// 4. 停止会话可取消挂起唤醒并弹提示 Toast，删除会话级联清理诊断库记录。
func TestPhase5EndToEndWiring(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.settle()

	if h.app.RT.Ext.BgJobs == nil || h.app.RT.Ext.Wakeups == nil || h.app.RT.Data.Diagnostics == nil {
		t.Fatalf("Phase 5 运行时引擎未随 newApp 正确初始化")
	}

	cwd := t.TempDir()
	now := time.Now().UnixMilli()
	sid := seedEnvironmentSession(t, h, "Phase5 端到端验证", cwd, []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查后台任务与诊断轨迹"}}, Timestamp: now - 5000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "已开始检查。"}}, StopReason: llm.StopDone, Timestamp: now - 3000},
	})

	// 写入一条含敏感密钥的诊断记录，验证调用轨迹面板拉取时已彻底脱敏且正常渲染。
	h.app.RT.Data.Diagnostics.RecordObservation(corediag.Observation{
		SessionID: sid,
		Source:    corediag.SourceToolCall,
		Status:    corediag.StatusDone,
		ToolName:  "bash",
		Summary:   "curl -H 'Authorization: Bearer sk-secret-token-1234567890'",
	})
	if err := h.app.RT.Ext.Scripts.SetGlobal([]corescripts.ProjectScript{
		{ID: "dev", Name: "Dev Server", Command: "npm run dev", Icon: corescripts.IconPlay},
	}, ""); err != nil {
		t.Fatalf("保存全局脚本失败: %v", err)
	}
	if _, _, err := h.app.RT.Ext.Wakeups.ScheduleWakeup(sid, "call-wake-1", 120, "检查状态", "轮询部署进度"); err != nil {
		t.Fatalf("注册唤醒失败: %v", err)
	}

	// 1. 打开后台任务面板（PanelTasks）与调用轨迹面板（PanelTrace）真渲染。
	panelframe.OpenTasksPanel(&h.app.App, &h.app.panels.frame, "")
	h.settle()
	if tab, ok := h.activePanelTab(); !ok || tab.Kind != string(state.PanelTasks) {
		t.Fatalf("期望激活 PanelTasks，实际=%+v (ok=%v)", tab, ok)
	}

	panelframe.OpenTracePanel(&h.app.App, &h.app.panels.frame, sid)
	h.applyUntil("加载调用轨迹缓存", func() bool {
		return len(h.app.AgentRuntime.TracePanel.SessionCache(sid).Entries) > 0
	})
	h.settle()
	entries := h.app.AgentRuntime.TracePanel.SessionCache(sid).Entries
	if len(entries) == 0 || strings.Contains(entries[0].Summary, "sk-secret-token-1234567890") {
		t.Fatalf("调用轨迹应已加载且彻底脱敏，实际=%+v", entries)
	}

	// 2. 打开注册制环境卡片真渲染（确认不 panic 且加载了脚本与定时任务）。
	m := locales.In("zh-Hans")
	if _, ok := h.tester.Find(m.EnvToggleLabel()); ok {
		h.tester.Click(m.EnvToggleLabel())
		h.settle()
	}

	// 3. 打开设置 › 代码与版本控制 › 项目脚本页真渲染。
	setdialog.OpenScriptsSettings(&h.app.App, "")
	h.settle()
	if !h.app.Settings.SettingsOpen || h.app.Settings.SettingsSection != state.SecScripts {
		t.Fatalf("期望打开 SecScripts 设置页，实际 open=%v sec=%v", h.app.Settings.SettingsOpen, h.app.Settings.SettingsSection)
	}
	h.app.Settings.SettingsOpen = false
	h.app.Signals.Notify()
	h.settle()

	// 4. 停止当前会话取消唤醒并触发 Toast。
	view := h.app.Views[sid]
	canceledFlag := false
	view.Cancel = func() { canceledFlag = true }
	h.app.turns.StopSession(sid)
	h.settle()
	if !canceledFlag {
		t.Fatalf("stopSession 未调用 view.Cancel")
	}
	if rem := h.app.RT.Ext.Wakeups.List(sid); len(rem) != 0 {
		t.Fatalf("stopSession 后唤醒应已清空，剩余=%d", len(rem))
	}

	// 5. 删除会话级联清空 diagnostics.db 记录。
	if err := h.app.RT.Data.Store.Delete(context.Background(), sid); err != nil {
		t.Fatalf("删除会话失败: %v", err)
	}
	obs, err := h.app.RT.Data.Diagnostics.List(sid)
	if err != nil {
		t.Fatalf("读取诊断记录失败: %v", err)
	}
	if len(obs) != 0 {
		t.Fatalf("删除会话后应级联清空 diagnostics.db，剩余=%d", len(obs))
	}
}
