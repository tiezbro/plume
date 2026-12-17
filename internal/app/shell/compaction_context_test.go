// compaction_context_test.go 端到端验证 P3-05：/compact 校验与手动压缩、CompactionRow/ModelSwitchRow 分隔线与多色上下文重估。
package shell

import (
	"context"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	chatcomposer "plume/internal/app/chat/composer"
	chattranscript "plume/internal/app/chat/transcript"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
)

type compactStubModel struct{}

func (compactStubModel) Stream(ctx context.Context, history []llm.Message, onText func(string)) (llm.Message, error) {
	return (compactStubModel{}).StreamWithOptions(ctx, history, llm.StreamOptions{}, llm.StreamCallbacks{OnText: onText})
}

func (compactStubModel) StreamWithOptions(_ context.Context, _ []llm.Message, _ llm.StreamOptions, cb llm.StreamCallbacks) (llm.Message, error) {
	summary := "## Goal\nCompacted summary\n## Progress\nDone\n## Decisions\nKept\n## Open Items\nNone\n## Important Context\nRefs\n## Next Steps\nContinue"
	if cb.OnText != nil {
		cb.OnText(summary)
	}
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: summary}},
		StopReason: llm.StopDone,
	}, nil
}

func TestPhase3DCompactSlashGuardsExecutionDividersAndMultiColorContext(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.NewModel = func(magpie.Gateway, string) agent.Model { return compactStubModel{} }
	h.app.Models = []state.ComposerModel{
		{Id: "magpie/m1", ProviderID: "magpie", ModelID: "m1", Name: "Model A", ContextTokens: 32_000},
	}

	ctx := context.Background()
	s, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i := 0; i < 10; i++ {
		role := llm.RoleUser
		mdl := ""
		if i%2 == 1 {
			role = llm.RoleAssistant
			mdl = "m1"
			if i >= 5 {
				mdl = "m2"
			}
		}
		_ = h.store.Append(ctx, s.ID, llm.Message{
			Role:      role,
			Model:     mdl,
			Content:   []llm.Content{{Type: "text", Text: strings.Repeat("详细上下文内容 ", 400)}},
			Timestamp: now.Add(time.Duration(i) * time.Second).UnixMilli(),
		})
	}

	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载长会话", func() bool {
		v := h.app.Views[s.ID]
		return v != nil && !v.Loading && len(v.Messages) == 10
	})
	view := h.app.Views[s.ID]

	// 1. 忙时拒绝 /compact。
	view.Cancel = func() {}
	h.app.PendingToasts = nil
	h.app.turns.SubmitComposer("/compact 保留架构", false, nil)
	if len(h.app.PendingToasts) == 0 || h.app.PendingToasts[0].Type != "error" {
		t.Fatalf("运行中 /compact 应弹错拒绝，got=%+v", h.app.PendingToasts)
	}
	view.Cancel = nil

	// 2. 带附件拒绝 /compact。
	h.app.Composer.Attachments = []state.PendingAttachment{{Id: "a1", Name: "doc.txt"}}
	h.app.PendingToasts = nil
	h.app.turns.SubmitComposer("/compact", false, nil)
	if len(h.app.PendingToasts) == 0 || h.app.PendingToasts[0].Type != "error" {
		t.Fatalf("带附件 /compact 应弹错拒绝，got=%+v", h.app.PendingToasts)
	}
	h.app.Composer.Attachments = nil

	// 3. 正常提交 `@compact 保留重点`：后台压缩、持久化、刷新 ContextEstimate 与转录 CompactionRow。
	h.app.turns.SubmitComposer("@compact 保留重点", false, nil)
	h.applyUntil("等待手动压缩完成", func() bool {
		for _, r := range view.CompactionRuns {
			if r.Status == "done" {
				return true
			}
		}
		return false
	})
	if view.ContextEstimate == nil {
		t.Fatal("压缩完成后应立即重估 ContextEstimate")
	}
	info, ok := chatcomposer.CurrentContextUsage(&h.app.App, &h.app.chat.composer)
	if !ok || len(info.Segments) == 0 || info.WindowTotal != 32_000 {
		t.Fatalf("压缩后上下文用量应返回多色分段并以当前模型窗口作分母：ok=%v info=%+v", ok, info)
	}

	// 4. 转录流同时包含 CompactionRow 与相邻不同模型的 ModelSwitchRow。
	items := chattranscript.BuildTranscriptItemsForView(view, false, false)
	hasCompact, hasSwitch := false, false
	for _, it := range items {
		if it.Kind == state.ItemCompaction {
			hasCompact = true
		}
		if it.Kind == state.ItemModelSwitch && it.FromModel == "m1" && it.ToModel == "m2" {
			hasSwitch = true
		}
	}
	if !hasCompact || !hasSwitch {
		t.Fatalf("转录应同时渲染压缩分隔行与模型切换分隔行：hasCompact=%v hasSwitch=%v", hasCompact, hasSwitch)
	}
}

func TestPhase3DContextUsageMeasuredVsCompactedAndPopoutCompact(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.NewModel = func(magpie.Gateway, string) agent.Model { return compactStubModel{} }
	h.app.Models = []state.ComposerModel{
		{Id: "magpie/m1", ProviderID: "magpie", ModelID: "m1", Name: "Model A", ContextTokens: 32_000},
	}

	ctx := context.Background()
	s, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i := 0; i < 10; i++ {
		role := llm.RoleUser
		if i%2 == 1 {
			role = llm.RoleAssistant
		}
		_ = h.store.Append(ctx, s.ID, llm.Message{
			Role:      role,
			Content:   []llm.Content{{Type: "text", Text: strings.Repeat("历史详情文本 ", 350)}},
			Timestamp: now.Add(time.Duration(i) * time.Second).UnixMilli(),
		})
	}
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话", func() bool {
		v := h.app.Views[s.ID]
		return v != nil && !v.Loading && len(v.Messages) == 10
	})
	view := h.app.Views[s.ID]

	// 1. 正常未压缩回合：即使 ContextEstimate.At 略晚于 FinishedAt，仍必须保持实测 Usage 口径与 Measured=true。
	lastMsg := view.Messages[len(view.Messages)-1]
	lastMsg.FinishedAt = now.Add(20 * time.Second)
	lastMsg.Usage = &llm.Usage{Input: 12_000, Output: 3_000, Total: 15_000}
	view.ContextEstimate = &session.ContextEstimate{
		SystemPrompt: 400,
		Messages:     2_000,
		At:           lastMsg.FinishedAt.Add(50 * time.Millisecond).UnixMilli(),
		Compacted:    false,
	}
	infoMeasured, ok := chatcomposer.CurrentContextUsage(&h.app.App, &h.app.chat.composer)
	if !ok || !infoMeasured.Measured || infoMeasured.UsedTokens != 15_000 || infoMeasured.Input != 12_000 || infoMeasured.Output != 3_000 {
		t.Fatalf("正常未压缩回合必须保留实测 Usage 而不被普通估算覆盖：ok=%v info=%+v", ok, infoMeasured)
	}

	// 2. 即使旧消息无 FinishedAt（零值），经独立窗 ExecuteCompactForSession 压缩后（Compacted=true）圆环应立刻切到压缩后估算。
	lastMsg.FinishedAt = time.Time{}
	lastMsg.CreatedAt = time.Time{}
	draftCleared := false
	h.app.turns.ExecuteCompactForSession(s.ID, "独立窗压缩", func() { draftCleared = true }, nil)
	if !draftCleared {
		t.Fatal("独立窗执行 /compact 校验通过后应清空独立窗草稿")
	}
	h.applyUntil("独立窗压缩完成", func() bool {
		return !view.Compacting && view.ContextEstimate != nil && view.ContextEstimate.Compacted
	})
	infoCompacted, ok := chatcomposer.CurrentContextUsage(&h.app.App, &h.app.chat.composer)
	if !ok || infoCompacted.Measured || infoCompacted.UsedTokens >= 15_000 {
		t.Fatalf("压缩完成后圆环应立即切回压缩估算并显著瘦身：ok=%v info=%+v", ok, infoCompacted)
	}

	// 3. 空白草稿会话（Id==""）执行 RunManualCompaction 不得清空草稿，且 Update==nil 同步路径零 DATA RACE。
	blankCleared := false
	ran := turnhost.RunManualCompaction(turnhost.ManualCompactDeps{
		App:        &h.app.App,
		View:       &state.SessionView{},
		Agent:      h.app.RT.Agent,
		ClearDraft: func() { blankCleared = true },
		Update:     nil,
	})
	if ran || blankCleared {
		t.Fatalf("空白未落库会话不得启动压缩或清空用户输入草稿：ran=%v cleared=%v", ran, blankCleared)
	}
}
