package state

import (
	"fmt"
	"testing"

	envview "plume/internal/app/state/environment"
	stateprefs "plume/internal/app/state/prefs"
	"plume/internal/core/session"
)

func TestNotifyApprovalDesktopDeduplicatesByCallKey(t *testing.T) {
	var hits []string
	a := &App{
		Sessions: []session.Summary{{ID: "s-1", Title: "测试会话"}},
		Host: HostBridgeState{
			NotifyDesktop: func(sid, title, body string) {
				hits = append(hits, sid+"|"+title+"|"+body)
			},
		},
	}
	a.NotifyApprovalDesktop("s-1", "call-abc", "需要确认", "执行命令")
	a.NotifyApprovalDesktop("s-1", "call-abc", "需要确认", "执行命令")
	a.NotifyApprovalDesktop("s-1", "call-def", "需要确认", "另一次调用")
	if len(hits) != 2 {
		t.Fatalf("同一次调用标识应严格去重，期望 2 次通知，实际=%d (%v)", len(hits), hits)
	}
}

func TestSyncKeepAwakeRespectsPolicyAndBackgroundScripts(t *testing.T) {
	type call struct {
		active  bool
		display bool
	}
	var calls []call
	a := &App{
		Prefs: Preferences{
			KeepAwake:       BoolPtr(true),
			KeepAwakePolicy: stateprefs.KeepAwakePolicySystem,
		},
		AgentRuntime: AgentRuntimeState{
			RunningScripts: map[string]*envview.RunningScriptInfo{
				"s-1": {ScriptID: "dev", Name: "dev", JobID: "tab-1"},
			},
		},
		Host: HostBridgeState{
			SetKeepAwake: func(active, keepDisplay bool) {
				calls = append(calls, call{active: active, display: keepDisplay})
			},
		},
	}

	// 1. 仅存在运行中托管脚本时即应触发 system 防休眠。
	a.SyncKeepAwake()
	if len(calls) != 1 || !calls[0].active || calls[0].display {
		t.Fatalf("system 策略覆盖后台脚本应启用 display=false，实际=%+v", calls)
	}

	// 2. 切换为 display 策略时应热切换为保持亮屏。
	a.Prefs.KeepAwakePolicy = stateprefs.KeepAwakePolicyDisplay
	a.SyncKeepAwake()
	if len(calls) != 2 || !calls[1].active || !calls[1].display {
		t.Fatalf("切换 display 策略应更新为 display=true，实际=%+v", calls)
	}

	// 3. 关闭策略时立即释放防休眠。
	a.Prefs.KeepAwakePolicy = stateprefs.KeepAwakePolicyOff
	a.SyncKeepAwake()
	if len(calls) != 3 || calls[2].active || calls[2].display {
		t.Fatalf("off 策略应立即释放防休眠锁，实际=%+v", calls)
	}
}

func TestNotifyApprovalDesktopNamespacesSessionAndFIFOEvicts(t *testing.T) {
	var hits []string
	a := &App{
		Sessions: []session.Summary{
			{ID: "s-1", Title: "会话一"},
			{ID: "s-2", Title: "会话二"},
		},
		Host: HostBridgeState{
			NotifyDesktop: func(sid, title, body string) {
				hits = append(hits, sid+"|"+title+"|"+body)
			},
		},
	}
	// 相同 callKey 在不同会话间应各自独立通知，互不误吞。
	a.NotifyApprovalDesktop("s-1", "shared-call", "需要确认", "命令一")
	a.NotifyApprovalDesktop("s-2", "shared-call", "需要确认", "命令一")
	if len(hits) != 2 {
		t.Fatalf("跨会话同 callKey 不应互相去重，期望 2 次通知，实际=%d (%v)", len(hits), hits)
	}

	// 写入超过 256 条后应仅 FIFO 淘汰最旧批次，保留近期键的去重状态（不整表清空）。
	for i := range 260 {
		a.NotifyApprovalDesktop("s-1", fmt.Sprintf("call-%03d", i), "需要确认", "批量")
	}
	before := len(hits)
	a.NotifyApprovalDesktop("s-1", "call-259", "需要确认", "批量")
	if len(hits) != before {
		t.Fatalf("FIFO 淘汰后近期活跃 callKey 仍应去重，before=%d after=%d", before, len(hits))
	}
}

func TestPendingDoneNotifyFlushesOrClearsOnLifecycleTransitions(t *testing.T) {
	var hits []string
	a := &App{
		Sessions: []session.Summary{{ID: "s-bg", Title: "后台会话"}},
		Views:    map[string]*SessionView{"s-bg": {Id: "s-bg"}},
		Host: HostBridgeState{
			NotifyDesktop: func(sid, title, body string) {
				hits = append(hits, sid+"|"+title+"|"+body)
			},
		},
	}

	// 1. 标记待补发且后台任务全部结束、无新回合运行时，应补发一次完成通知并消费标记。
	a.MarkPendingDoneNotify("s-bg")
	if !a.TryFlushPendingDoneNotify("s-bg", "后台会话", "回复完成") {
		t.Fatal("后台任务全部收束后 TryFlushPendingDoneNotify 应返回 true")
	}
	if len(hits) != 1 || hits[0] != "s-bg|后台会话|回复完成" {
		t.Fatalf("补发完成通知内容异常：%v", hits)
	}
	if a.TryFlushPendingDoneNotify("s-bg", "后台会话", "回复完成") {
		t.Fatal("同一待补发标记消费后不应重复发送")
	}

	// 2. 新回合已启动（v.Cancel != nil）时应放弃补发并清理旧标记。
	a.MarkPendingDoneNotify("s-bg")
	a.Views["s-bg"].Cancel = func() {}
	if a.TryFlushPendingDoneNotify("s-bg", "后台会话", "回复完成") {
		t.Fatal("新回合已启动时不应补发旧回合完成通知")
	}
	a.Views["s-bg"].Cancel = nil
	if a.TryFlushPendingDoneNotify("s-bg", "后台会话", "回复完成") {
		t.Fatal("被新回合清理后的旧标记不应残留补发")
	}

	// 3. 显式 ClearPendingDoneNotify 后不触发补发。
	a.MarkPendingDoneNotify("s-bg")
	a.ClearPendingDoneNotify("s-bg")
	if a.TryFlushPendingDoneNotify("s-bg", "后台会话", "回复完成") || len(hits) != 1 {
		t.Fatalf("ClearPendingDoneNotify 后不应补发，hits=%v", hits)
	}
}
