// task53_review_steward_memory_regression_test.go 端到端回归验证云舟子任务 #53：
// 插件代管会话下隐藏选择卡（提示词+UI+发送防御）与项目记忆后台总结后在最近会话给出轻提示。
package shell

import (
	"context"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"sync"
	"testing"
	"time"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/core/workspace/resources"
	"plume/internal/infra/locales"
)

type systemPromptCaptureModel struct {
	mu      sync.Mutex
	systems []string
}

func (m *systemPromptCaptureModel) Stream(_ context.Context, _ []llm.Message, onText func(string)) (llm.Message, error) {
	if onText != nil {
		onText("ok")
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "ok"}}, StopReason: llm.StopDone}, nil
}

func (m *systemPromptCaptureModel) StreamWithOptions(_ context.Context, _ []llm.Message, opts llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
	m.mu.Lock()
	m.systems = append(m.systems, opts.System)
	m.mu.Unlock()
	if cb.OnText != nil {
		cb.OnText("ok")
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "ok"}}, StopReason: llm.StopDone}, nil
}

func TestTask53StewardHidesChoicesPromptUIAndSend(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.tester.Resize(1080, 760)
	ctx := context.Background()

	// 1. 提示词层：代管会话不注入 ChoicesPrompt。
	capModel := &systemPromptCaptureModel{}
	h.app.NewModel = func(magpie.Gateway, string) agent.Model { return capModel }
	sPrompt, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = append(h.app.Sessions, session.Summary{ID: sPrompt.ID, Steward: "plume.steward-demo"})
	h.app.sessions.OpenSession(sPrompt.ID)
	h.applyUntil("加载代管会话", func() bool { return h.app.Views[sPrompt.ID] != nil && !h.app.Views[sPrompt.ID].Loading })
	h.app.turns.SendMessageToView(h.app.Views[sPrompt.ID], false, "帮我看看状态", nil, nil)
	h.applyUntil("等待代管轮次完成", func() bool {
		capModel.mu.Lock()
		n := len(capModel.systems)
		capModel.mu.Unlock()
		return n >= 1 && h.app.Views[sPrompt.ID].Cancel == nil
	})
	capModel.mu.Lock()
	sysText := capModel.systems[0]
	capModel.mu.Unlock()
	if strings.Contains(sysText, workflow.ChoicesPrompt) {
		t.Fatalf("插件代管会话不应向模型注入 ChoicesPrompt")
	}

	// 2. UI 渲染层 + 发送防御层：普通会话显示选择卡，开启单会话/全局代管立即隐藏，停代管恢复。
	choicesMD := "请选一种方案：\n\n```choices\n{\"summary\":\"已准备好两种发布方案\",\"question\":\"本次采用哪种发布方式？\",\"options\":[{\"label\":\"蓝绿发布\",\"send\":\"用蓝绿发布\",\"recommended\":true},{\"label\":\"灰度发布\",\"send\":\"用灰度发布\"}]}\n```\n"
	sUI := seedTestSession(t, h, "代管隐藏选择卡", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "怎么发布"}}, Timestamp: time.Now().UnixMilli() - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: choicesMD}}, StopReason: llm.StopDone, Timestamp: time.Now().UnixMilli() - 1000},
	})
	h.app.sessions.OpenSession(sUI.ID)
	h.applyUntil("加载选择卡会话", func() bool {
		v := h.app.Views[sUI.ID]
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	h.settle()
	initialJoined := strings.Join(h.tester.Texts(), "\n")
	if !strings.Contains(initialJoined, "蓝绿发布") || strings.Contains(initialJoined, "复制代码") {
		t.Fatalf("非代管会话应正常渲染交互选择卡而非普通代码块，texts=%q", h.tester.Texts())
	}

	// 开启单会话代管：立即隐藏选择卡且不回退暴露 JSON 文本。
	foundUI := false
	for i := range h.app.Sessions {
		if h.app.Sessions[i].ID == sUI.ID {
			h.app.Sessions[i].Steward = "plume.steward-demo"
			foundUI = true
		}
	}
	if !foundUI {
		h.app.Sessions = append(h.app.Sessions, session.Summary{ID: sUI.ID, Steward: "plume.steward-demo"})
	}
	h.app.Signals.Notify(kit.DomainPlugins)
	h.settle()
	joined := strings.Join(h.tester.Texts(), "\n")
	if strings.Contains(joined, "蓝绿发布") || strings.Contains(joined, `"summary":"已准备好两种发布方案"`) {
		t.Fatalf("单会话代管下应隐藏选择卡且不暴露原始 JSON，texts=%q", h.tester.Texts())
	}

	// 发送防御：全局/单会话代管期间 SendChoiceCardMessageFor 拒绝发送。
	sent := false
	h.app.AgentRuntime.Steward = state.StewardBannerState{Active: true, PluginID: "plume.steward-demo", DisplayName: "Steward"}
	turnhost.SendChoiceCardMessageFor(&h.app.App, &turnhost.Host{
		SendMessageToViewWithDelivery: func(*state.SessionView, bool, string, []state.PendingAttachment, []state.DraftQuote, commands.Delivery, bool) bool {
			sent = true
			return true
		},
	}, sUI.ID, sUI.ID+":seq:1:idx:2", "用蓝绿发布")
	if sent {
		t.Fatal("插件代管状态下 SendChoiceCardMessageFor 必须拦截发送")
	}

	// 停止全部代管后响应式恢复显示选择卡。
	h.app.AgentRuntime.Steward = state.StewardBannerState{}
	for i := range h.app.Sessions {
		if h.app.Sessions[i].ID == sUI.ID {
			h.app.Sessions[i].Steward = ""
		}
	}
	h.app.Signals.Notify(kit.DomainPlugins)
	h.settle()
	if !strings.Contains(strings.Join(h.tester.Texts(), "\n"), "蓝绿发布") {
		t.Fatalf("解除代管后选择卡应自动恢复渲染，texts=%q", h.tester.Texts())
	}
}

func TestTask53MemorySummaryHintShowsInLatestSessionAndOpensPreview(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.tester.Resize(1080, 760)

	s1 := seedTestSession(t, h, "最近会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "讨论架构"}}, Timestamp: time.Now().UnixMilli() - 3000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "好的"}}, StopReason: llm.StopDone, Timestamp: time.Now().UnixMilli() - 2000},
	})
	s2 := seedTestSession(t, h, "其他会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "另一件事"}}, Timestamp: time.Now().UnixMilli() - 1000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "收到"}}, StopReason: llm.StopDone, Timestamp: time.Now().UnixMilli() - 500},
	})

	memPath := filepath.Join(t.TempDir(), "MEMORY.md")
	if err := os.WriteFile(memPath, []byte("# Project Memory\n\n- 关键架构决策"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 当前停留在 s2，后台总结完成后向 s1 挂载轻提示。
	h.app.sessions.OpenSession(s2.ID)
	h.applyUntil("加载 s2", func() bool { return h.app.Views[s2.ID] != nil && !h.app.Views[s2.ID].Loading })
	h.app.AgentRuntime.MemoryPreview.SetSessionHint(s1.ID, stateext.MemoryUpdateHint{
		SummaryPath:     memPath,
		FileName:        "MEMORY.md",
		SummarizedCount: 2,
		WrittenAt:       time.Now().UnixMilli(),
	})
	h.app.Signals.Notify(kit.DomainChat, kit.DomainPlugins)
	h.settle()
	wantText := locales.MemoryUpdatedBanner("MEMORY.md")
	if strings.Contains(strings.Join(h.tester.Texts(), "\n"), wantText) {
		t.Fatalf("非最近会话 s2 不应显示记忆更新轻提示，texts=%q", h.tester.Texts())
	}

	// 切回最近会话 s1：顶部展示轻提示，点击「查看」打开记忆预览弹窗。
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("加载 s1", func() bool { return h.app.Views[s1.ID] != nil && !h.app.Views[s1.ID].Loading })
	h.settle()
	if !strings.Contains(strings.Join(h.tester.Texts(), "\n"), wantText) {
		t.Fatalf("最近会话 s1 应展示项目记忆更新轻提示 %q，texts=%q", wantText, h.tester.Texts())
	}
	if err := h.tester.Click(locales.MemoryUpdatedViewAction()); err != nil {
		t.Fatalf("点击记忆轻提示查看按钮失败：%v，texts=%q", err, h.tester.Texts())
	}
	h.settle()
	if !h.app.AgentRuntime.MemoryPreview.Open || !strings.Contains(h.app.AgentRuntime.MemoryPreview.Content, "关键架构决策") {
		t.Fatalf("点击查看应打开记忆文件预览：open=%v content=%q", h.app.AgentRuntime.MemoryPreview.Open, h.app.AgentRuntime.MemoryPreview.Content)
	}

	// 删除会话同步清理残留轻提示。
	h.app.sessions.CleanupDeletedSessions([]string{s1.ID}, nil)
	if _, exists := h.app.AgentRuntime.MemoryPreview.SessionHint(s1.ID); exists {
		t.Fatal("删除会话后必须清理其记忆更新轻提示")
	}

	// 验证 session:// 资源列表过滤隐藏独立子会话（standalone）。
	hiddenStandalone, err := h.store.CreateWithOptions(context.Background(), session.CreateOptions{Owner: "plume.subagents"})
	if err != nil {
		t.Fatal(err)
	}
	if h.app.RT.Ext.ExtBundle == nil {
		turnhost.InitExtensionsRuntime(&h.app.App, &h.app.turnHost, nil)
	}
	resList, err := h.app.RT.Agent.ResourceRouter().Resolve(context.Background(), "session://", resources.Scope{SessionID: s2.ID})
	if err != nil {
		t.Fatalf("列举 session:// 失败：%v", err)
	}
	if strings.Contains(resList.Content, hiddenStandalone.ID) {
		t.Fatalf("session:// 资源列表不应暴露隐藏独立子会话：%s", resList.Content)
	}
}
