// context_personalization_visual_test.go 对 Phase 3 全套新增 UI（上下文 7 色弹层、个性化设置与子浮层 Esc 隔离、常规页项目配置卡、转录分隔行/recall/插话队列条与独立会话窗）执行真渲染与交互点击回归测试。
package shell

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	chattools "plume/internal/app/chat/tools"
	chattranscript "plume/internal/app/chat/transcript"
	deskwin "plume/internal/app/desktop/windows"
	setdialog "plume/internal/app/settings/dialog"
	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func TestPhase3VisualContextPopoverNoFileExpansion(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	ctx := context.Background()
	s, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	memPath := filepath.Join(t.TempDir(), "AGENTS.md")
	if err := os.WriteFile(memPath, []byte("# Project Rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	view := &state.SessionView{
		Id:            s.ID,
		GroupExpanded: map[string]bool{},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请分析项目规范", Done: true, CreatedAt: time.Now()},
			{
				Id: 2, Seq: 1, Mine: false, Text: "已阅读项目规范。", Done: true,
				CreatedAt: time.Now(), FinishedAt: time.Now(),
				Usage: &llm.Usage{Input: 4000, Output: 500, Total: 4500},
			},
		},
		ContextEstimate: &session.ContextEstimate{
			SystemPrompt: 900,
			Conventions:  1200,
			Tools:        800,
			MCPTools:     300,
			Skills:       200,
			Messages:     1100,
			MemoryFiles:  []session.MemoryFileToken{{Path: memPath, Kind: "conventions", Chars: 1600, Tokens: 450}},
		},
	}
	h.app.Views[s.ID] = view
	h.app.CurrentID = s.ID
	h.app.ModelIdx = 0 // 选中带 ContextTokens=400_000 的模型 A
	h.notifyAll()
	h.tester.Frame()
	h.app.ActivePaneScope().ContextOpen = true
	h.notifyAll()
	h.tester.Frame()

	m := locales.In("zh")
	if !h.tester.HasText(m.ContextWindowTitle()) || !h.tester.HasText(m.ContextSegMemoryFiles()) {
		t.Fatalf("上下文弹层应渲染标题与规则图例，画面文本：%v", h.tester.Texts())
	}
	if h.tester.HasText("AGENTS.md") || h.tester.HasText(m.ContextMemoryFileCount(1)) {
		t.Fatalf("上下文弹层不应渲染记忆文件展开行或裸文件路径，画面文本：%v", h.tester.Texts())
	}
}

func TestPhase3VisualPersonalizationPageAndNestedOverlayEsc(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecPersonalization
	h.notifyAll()
	h.tester.Frame()

	m := locales.In("zh")
	if !h.tester.HasText(m.PromptPresetsTitle()) || !h.tester.HasText(m.PromptPresetCoding()) {
		t.Fatalf("设置 › 个性化页应渲染身份预设分区与内置预设名，画面文本：%v", h.tester.Texts())
	}

	// 1. 点击切换到「编程」预设（校验 L191 Label 修复生效且持久化）。
	if err := h.tester.Click(m.PromptPresetCoding()); err != nil {
		t.Fatalf("点击切换编程预设失败: %v", err)
	}
	h.tester.Frame()
	st := setdialog.PersonalizationState(&h.app.App, &h.app.settings.dialog)
	if st.PresetsView.Selected != "coding" {
		t.Fatalf("点击后应选中 coding 预设，got=%q", st.PresetsView.Selected)
	}

	// 2. 点击语气下拉当前值按钮并切换到「简洁」语气（页面新增顶栏头后需滚动使底部的语气卡片进入视口）。
	h.tester.Scroll(ui.Point{X: 600, Y: 400}, 0, 280)
	h.tester.Frame()
	if err := h.tester.Click(m.ToneWarm()); err != nil {
		t.Fatalf("点击打开语气下拉失败: %v", err)
	}
	h.tester.Frame()
	if !st.ToneMenuOpen {
		t.Fatal("点击语气下拉后 ToneMenuOpen 应为 true")
	}
	if err := h.tester.Click(m.ToneTerse()); err != nil {
		t.Fatalf("点击选择简洁语气失败: %v", err)
	}
	h.tester.Frame()
	if h.app.Prefs.Personalization == nil || h.app.Prefs.Personalization.Tone != "concise" {
		t.Fatalf("选择简洁语气后偏好应保存 concise，got=%+v", h.app.Prefs.Personalization)
	}

	// 滚回顶部以操作全局自定义指令保存与新建预设按钮。
	h.tester.Scroll(ui.Point{X: 600, Y: 400}, 0, -280)
	h.tester.Frame()

	// 3. 保存全局自定义指令触发 2s「已保存」反馈。
	st.InstructionsDraft = "始终用中文并附验证输出"
	st.Notify()
	h.tester.Frame()
	if err := h.tester.Click(m.CommonSave()); err != nil {
		t.Fatalf("点击保存全局指令失败: %v", err)
	}
	h.tester.Frame()
	if !h.tester.HasText(m.CommonSaved()) {
		t.Fatalf("保存全局指令后应展示已保存反馈，画面文本：%v", h.tester.Texts())
	}

	// 4. 打开新建预设子弹窗后按 Esc：必须仅关闭子浮层，绝不误关外层主设置窗！
	if err := h.tester.Click(m.PromptPresetCreate()); err != nil {
		t.Fatalf("点击新建预设失败: %v", err)
	}
	h.tester.Frame()
	if st.Editor == nil {
		t.Fatal("点击新建预设后应打开编辑器子弹窗")
	}
	h.tester.Key(0, ui.KeyEscape)
	h.tester.Frame()
	if st.Editor != nil {
		t.Fatal("按 Esc 后新建预设子弹窗应关闭")
	}
	if !h.app.Settings.SettingsOpen {
		t.Fatal("按 Esc 关闭个性化子浮层时绝不能误关外层主设置窗口")
	}
}

func TestPhase3VisualGeneralProjectLayerCards(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	projDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projDir, ".plume"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgJSON := `{"defaultModel":"p/proj","apiKey":"sk-secret","alwaysAllow":["bash"]}`
	if err := os.WriteFile(filepath.Join(projDir, ".plume", "config.json"), []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	h.app.Projects = []project.Project{{ID: "proj-1", Name: "DemoRepo", Path: projDir}}
	h.app.Prefs.SelectedProjectID = "proj-1"
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecGeneral
	h.notifyAll()
	h.tester.Frame()
	h.applyUntil("等待项目配置层加载完成", func() bool {
		return h.app.Settings.ProjectLayers.Loaded && len(h.app.Settings.ProjectLayers.Items) == 1
	})
	h.tester.Frame()

	if !h.tester.HasText("defaultModel") || !h.tester.HasText("apiKey") || !h.tester.HasText("alwaysAllow") {
		t.Fatalf("常规页顶部项目配置卡应真渲染 Overrides/Refused/Loosened 键名，画面文本：%v", h.tester.Texts())
	}
	if h.tester.HasText("sk-secret") {
		t.Fatal("项目配置卡绝不得泄露被拒敏感键的明文值")
	}
}

func TestPhase3VisualTranscriptDividersRecallAndQueue(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	ctx := context.Background()
	s, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	recallTC := &state.ToolCallEntry{
		Id:    "rc-1",
		Name:  "recall",
		Input: json.RawMessage(`{"query":"JWT 密钥"}`),
		Done:  true,
	}
	m := locales.In("zh")
	lbl := chattools.FormatToolCallLabelFor(m, recallTC, false, "")
	if lbl.Verb != m.ToolVerbRecall() || lbl.Subject != "JWT 密钥" {
		t.Fatalf("recall 工具标签应显示本地化动词与 query，got=%+v", lbl)
	}
	headline := chattools.ToolGroupHeadlineWithThoughtsFor(m, []*state.ToolCallEntry{recallTC}, 0, false)
	if headline != m.ToolGroupRecall(1) {
		t.Fatalf("recall 分组标题应使用 ToolGroupRecall，got=%q want=%q", headline, m.ToolGroupRecall(1))
	}

	view := &state.SessionView{
		Id:            s.ID,
		GroupExpanded: map[string]bool{},
		Cancel:        func() {}, // 模拟运行态以展示「插进这一轮」按钮
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "第一问", Done: true, CreatedAt: now},
			{
				Id: 2, Seq: 1, Mine: false, ModelID: "m1", Text: "先查一下工具", Done: true,
				CreatedAt: now, FinishedAt: now,
				ToolCalls: []*state.ToolCallEntry{recallTC},
			},
			// 模拟 Seq=2 为隐藏 tool_result，Seq=3 为下一条模型切换后的回复。
			{Id: 3, Seq: 3, Mine: false, ModelID: "m2", Text: "换模型后继续总结", Done: true, CreatedAt: now, FinishedAt: now},
		},
		CompactionRuns: []session.CompactionRun{
			{ID: "cmp-mid", Status: "done", Via: "fork", BeforeMsgs: 12, AfterMsgs: 4, AfterSeq: 2, Note: "保留鉴权"},
			{ID: "cmp-run", Status: "running", AfterSeq: 3},
		},
		Queue: []session.QueueItem{
			{ID: "q-st", Text: "已插话内容", Steered: true},
			{ID: "q-nm", Text: "普通待发内容", Steered: false},
		},
	}
	// 验证隐藏 tool_result(seq=2) 上的压缩行精准落在 msg(seq=1) 与 msg(seq=3) 之间，且模型切换在 m1 -> m2 间触发。
	items := chattranscript.BuildTranscriptItemsForView(view, false, false)
	cmpIdx, mswIdx, reply2Idx := -1, -1, -1
	for idx, it := range items {
		if it.Kind == state.ItemCompaction && it.Compaction != nil && it.Compaction.ID == "cmp-mid" {
			cmpIdx = idx
		}
		if it.Kind == state.ItemModelSwitch && it.FromModel == "m1" && it.ToModel == "m2" {
			mswIdx = idx
		}
		if it.Kind == state.ItemReply && it.Msg != nil && it.Msg.Id == 3 {
			reply2Idx = idx
		}
	}
	if cmpIdx < 0 || mswIdx < 0 || reply2Idx < 0 || !(cmpIdx < reply2Idx && mswIdx < reply2Idx) {
		t.Fatalf("压缩行(seq=2)与模型切换行应精准位于第二条助手回复之前：cmp=%d msw=%d reply2=%d", cmpIdx, mswIdx, reply2Idx)
	}

	h.app.Views[s.ID] = view
	h.app.CurrentID = s.ID
	h.app.EnsurePanes().Primary.SessionID = s.ID
	h.notifyAll()
	h.tester.Frame()

	if !h.tester.HasText(m.QueueSteerBadge()) || !h.tester.HasText(m.CompactRunning()) || !h.tester.HasText(m.ModelSwitchDivider("m1", "m2")) {
		t.Fatalf("转录与队列条应真渲染插话徽标、压缩分隔行与模型切换行，画面文本：%v", h.tester.Texts())
	}
	// 点击运行态普通排队项的「插进这一轮」按钮，验证真实交互提升为 Steered。
	if err := h.tester.Click(m.QueuePromoteSteer()); err != nil {
		t.Fatalf("点击插进这一轮按钮失败: %v", err)
	}
	h.tester.Frame()
	if len(view.Queue) != 2 || !view.Queue[1].Steered {
		t.Fatalf("点击插进这一轮后该项应升为 Steered，got=%+v", view.Queue)
	}
}

func TestPhase3VisualPopoutWindowPhase3Parity(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	ctx := context.Background()
	s, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow { return &fakePopoutWindow{opts: opts} }
	now := time.Now()
	view := &state.SessionView{
		Id:            s.ID,
		GroupExpanded: map[string]bool{},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "独立窗问题", Done: true, CreatedAt: now},
			{Id: 2, Seq: 1, Mine: false, ModelID: "m1", Text: "模型一回答", Done: true, CreatedAt: now, FinishedAt: now, Usage: &llm.Usage{Input: 8000, Output: 2000, Total: 10000}},
			{Id: 3, Seq: 2, Mine: false, ModelID: "m2", Text: "模型二回答", Done: true, CreatedAt: now, FinishedAt: now},
		},
		CompactionRuns: []session.CompactionRun{
			{ID: "sw-cmp-1", Status: "done", Via: "fork", BeforeMsgs: 8, AfterMsgs: 3, AfterSeq: 1},
		},
		ContextEstimate: &session.ContextEstimate{SystemPrompt: 800, Messages: 9200},
		LastStop:        &session.TurnStop{Reason: session.StopReasonAborted},
		Queue: []session.QueueItem{
			{ID: "sw-q1", Text: "独立窗插话", Steered: true},
		},
	}
	h.app.Views[s.ID] = view
	h.app.Models = []state.ComposerModel{
		{Id: "magpie/m1", ProviderID: "magpie", ModelID: "m1", Name: "M1", ContextTokens: 32_000},
	}

	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, s.ID)
	sw := h.app.SessionWindows[s.ID]
	if sw == nil {
		t.Fatal("应创建独立会话窗实例")
	}
	swTester := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 780, 640)
	swTester.SetPreferences(ui.Preferences{ReduceMotion: true})
	swTester.Frame()

	m := locales.In("zh")
	for _, want := range []string{
		m.CompactDoneSummary(8, 3),
		m.ModelSwitchDivider("m1", "m2"),
		m.ResumeStoppedUser(),
		m.QueueSteerBadge(),
	} {
		if !swTester.HasText(want) {
			t.Fatalf("独立会话窗应真渲染 %q，实际文本：%v", want, swTester.Texts())
		}
	}
	// 上下文用量通过完整工具栏圆环触发器呈现，点击后在独立窗弹出详情卡显示 31.3% 及压缩次数。
	if err := swTester.Click(m.ChatContextUsageLabel()); err != nil {
		t.Fatalf("独立会话窗应渲染上下文圆环按钮并可点击，err=%v，texts=%v", err, swTester.Texts())
	}
	swTester.Frame()
	if !swTester.HasText(m.ContextUsedPercentDecimal("31.3")) {
		t.Fatalf("点击独立窗上下文圆环应在本窗弹出 31.3%% 详情卡，实际文本：%v", swTester.Texts())
	}
	if !swTester.HasText(m.ContextCompactedCount(1)) {
		t.Fatalf("独立窗上下文详情卡应展示已完成压缩次数徽章，实际文本：%v", swTester.Texts())
	}
	swWin := sw.EnsureScope(&h.app.App)
	swWin.CloseTransientPopovers()
	swWin.ClearAnchorPane()

	// 无可用模型时，独立窗输入 @compact 后发送按钮仍必须可用；对无可压缩短会话点击后，提示 Toast 落在独立窗而非主窗。
	h.app.Models = nil
	sw.EnsurePane().Composer.Input = "@compact"
	h.app.PendingToasts = nil
	sw.PendingToasts = nil
	h.notifyAll()
	swTester.Frame()
	if err := swTester.Click(m.CommonSend()); err != nil {
		t.Fatalf("无模型时独立窗 @compact 发送按钮应可点击，err=%v", err)
	}
	h.applyUntil("等待短会话压缩校验回写", func() bool { return !view.Compacting && len(sw.PendingToasts) > 0 })
	if len(h.app.PendingToasts) != 0 {
		t.Fatalf("独立窗 /compact 提示 Toast 不得跑偏到主窗，got main toasts=%+v", h.app.PendingToasts)
	}
}

func TestPhase3VisualInFlightSeqNegativeKeepsCompactionAboveNewMessages(t *testing.T) {
	now := time.Now()
	view := &state.SessionView{
		Id:            "s-inflight",
		GroupExpanded: map[string]bool{},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "第1轮问题", Done: true, CreatedAt: now},
			{Id: 2, Seq: 1, Mine: false, Text: "第1轮回答", Done: true, CreatedAt: now, FinishedAt: now},
			// 第 2 轮在途新消息（Seq == -1，尚未落盘回填序号）
			{Id: 3, Seq: -1, Mine: true, Text: "第2轮新问题", Done: true, CreatedAt: now},
			{Id: 4, Seq: -1, Mine: false, Text: "正在流式输出...", Done: false, CreatedAt: now},
		},
		// 压缩落在隐藏 tool_result(seq=2) 上
		CompactionRuns: []session.CompactionRun{
			{ID: "cmp-seq2", Status: "done", Via: "fork", BeforeMsgs: 10, AfterMsgs: 4, AfterSeq: 2},
		},
	}
	items := chattranscript.BuildTranscriptItemsForView(view, true, false)
	cmpIdx, user2Idx, reply2Idx := -1, -1, -1
	for i, it := range items {
		if it.Kind == state.ItemCompaction && it.Compaction != nil && it.Compaction.ID == "cmp-seq2" {
			cmpIdx = i
		}
		if it.Kind == state.ItemUser && it.Msg != nil && it.Msg.Id == 3 {
			user2Idx = i
		}
		if it.Kind == state.ItemReply && it.Msg != nil && it.Msg.Id == 4 {
			reply2Idx = i
		}
	}
	if cmpIdx < 0 || user2Idx < 0 || reply2Idx < 0 || !(cmpIdx < user2Idx && user2Idx < reply2Idx) {
		t.Fatalf("流式在途(Seq=-1)期间，历史压缩行(AfterSeq=2)必须留在新问题上方不掉底：cmp=%d user2=%d reply2=%d", cmpIdx, user2Idx, reply2Idx)
	}
	if !items[len(items)-1].HasTail || items[len(items)-1].Kind != state.ItemReply {
		t.Fatalf("末尾在途回复必须保持嵌入式 HasTail 以便平滑跟随，last=%+v", items[len(items)-1])
	}
}

func TestPhase3VisualPopoutResumeNoCrossTurnAndAtCompactCaseInsensitive(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.app.Host.NewPopoutWindow = func(opts mygo.WindowOptions) state.PopoutWindow { return &fakePopoutWindow{opts: opts} }
	ctx := context.Background()
	s, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// 1. 第 1 轮助手回复曾被停止，第 2 轮已发出普通用户消息且 LastStop==nil：独立窗绝不能跨轮误报「已由你停止」。
	view := &state.SessionView{
		Id:            s.ID,
		GroupExpanded: map[string]bool{},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "第一轮", Done: true, CreatedAt: now},
			{Id: 2, Seq: 1, Mine: false, Text: "被停下的回复", Done: true, Stopped: true, CreatedAt: now},
			{Id: 3, Seq: 2, Mine: true, Text: "第二轮普通新问题", Done: true, CreatedAt: now},
		},
	}
	h.app.Views[s.ID] = view
	deskwin.OpenSessionWindow(&h.app.App, &h.app.desktop.windows, s.ID)
	sw := h.app.SessionWindows[s.ID]
	swTester := ui.NewTester(func() { deskwin.BuildSessionWindowView(&h.app.App, &h.app.desktop.windows, sw) }, 780, 640)
	swTester.SetPreferences(ui.Preferences{ReduceMotion: true})
	swTester.Frame()

	m := locales.In("zh")
	if swTester.HasText(m.ResumeStoppedUser()) {
		t.Fatalf("进入第二轮普通用户消息后，独立窗不得跨轮误报上一轮停止状态：%v", swTester.Texts())
	}

	// 2. 末条助手回复失败（Failed != "" 且 LastStop == nil）：独立窗应展示失败文案与继续入口。
	view.Messages = append(view.Messages, &state.ChatMessage{
		Id: 4, Seq: 3, Mine: false, Text: "", Done: true, Failed: "upstream 503", CreatedAt: now,
	})
	h.notifyAll()
	swTester.Frame()
	if !swTester.HasText("upstream 503") {
		t.Fatalf("独立窗末条失败回复（LastStop==nil）应渲染失败原因，got=%v", swTester.Texts())
	}

	// 3. 主窗与独立窗对 `@Compact　保留重点`（大写 + 全角空格）离线状态一致触发本地压缩校验，绝不静默失效。
	h.app.CurrentID = s.ID
	h.app.Models = nil
	h.app.PendingToasts = nil
	h.app.turns.SubmitComposer("@Compact\u3000保留重点", false, nil)
	h.applyUntil("主窗 @Compact 全角空格触发压缩校验", func() bool { return !view.Compacting && len(h.app.PendingToasts) > 0 })

	sw.PendingToasts = nil
	sw.EnsurePane().Composer.Input = "@Compact\u3000保留重点"
	h.notifyAll()
	swTester.Frame()
	if err := swTester.Click(m.CommonSend()); err != nil {
		t.Fatalf("无模型时独立窗 @Compact（大写+全角空格）发送按钮应可用：%v", err)
	}
	h.applyUntil("独立窗 @Compact 全角空格触发压缩校验", func() bool { return !view.Compacting && len(sw.PendingToasts) > 0 })
}

func TestPhase3VisualContextPopoverDetailedMetricsAndCacheReuse(t *testing.T) {
	h := newHarness(t)
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	s, err := h.store.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	view := &state.SessionView{
		Id:            s.ID,
		GroupExpanded: map[string]bool{},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请分析上下文分布", Done: true, CreatedAt: now},
			{
				Id: 2, Seq: 1, Mine: false, Text: "已完成分析。", Done: true,
				CreatedAt: now, FinishedAt: now,
				Usage: &llm.Usage{Input: 3100, Output: 0, CacheRead: 481700, CacheWrite: 0, Total: 484800},
			},
		},
		CompactionRuns: []session.CompactionRun{
			{ID: "c1", Status: "done"},
			{ID: "c2", Status: "done"},
			{ID: "c3", Status: "failed"},
			{ID: "c4", Status: "done"},
			{ID: "c5", Status: "done"},
		},
		ContextEstimate: &session.ContextEstimate{
			Messages:     449300,
			Tools:        13500,
			Conventions:  9000,
			Skills:       3700,
			SystemPrompt: 3600,
			Subagents:    3100,
			Plugins:      1800,
			MCPTools:     722,
		},
	}
	h.app.Views[s.ID] = view
	h.app.CurrentID = s.ID
	h.app.Models = []state.ComposerModel{
		{Id: "magpie/big", ProviderID: "magpie", ModelID: "big", Name: "Big", ContextTokens: 512_000},
	}
	h.app.ModelIdx = 0
	h.app.Prefs.Theme = string(mygo.ThemeDark)
	h.tester.SetDark(true)
	h.notifyAll()
	h.tester.Frame()
	h.app.ActivePaneScope().ContextOpen = true
	h.notifyAll()
	h.tester.Frame()

	m := locales.In("zh")
	for _, want := range []string{
		m.ContextWindowTitle(),
		m.ContextCompactedCount(4),
		m.ContextUsedPercentDecimal("94.7"),
		"484.8k / 512.0k",
		m.ContextSegMessages(),
		m.ContextSegTools(),
		m.ContextSegMemoryFiles(),
		m.ContextSegSkills(),
		m.ContextSegSystem(),
		m.ContextSegSubagents(),
		m.ContextSegPlugins(),
		m.ContextSegMCPTools(),
		m.ContextSegFree(),
		"87.8%",
		"5.3%",
		m.ContextCacheReuse(),
		m.ContextNewInput(),
		"99.4%",
		"0.6%",
	} {
		if !h.tester.HasText(want) {
			t.Fatalf("上下文详情卡缺少预期文案 %q，实际文本：%v", want, h.tester.Texts())
		}
	}

	// 验证分段按 token 降序排列且行距完全一致（无任何文件展开子行）。
	msgRect, ok1 := h.tester.Find(m.ContextSegMessages())
	toolsRect, okTools := h.tester.Find(m.ContextSegTools())
	memRect, ok3 := h.tester.Find(m.ContextSegMemoryFiles())
	skillsRect, okSkills := h.tester.Find(m.ContextSegSkills())
	mcpRect, ok2 := h.tester.Find(m.ContextSegMCPTools())
	newInRect, okNewIn := h.tester.Find(m.ContextNewInput())
	if !ok1 || !okTools || !ok2 || !ok3 || !okSkills || !okNewIn {
		t.Fatalf("未能定位关键图例坐标：ok=%v/%v/%v/%v/%v/%v", ok1, okTools, ok2, ok3, okSkills, okNewIn)
	}
	if !(msgRect.Y < toolsRect.Y && toolsRect.Y < memRect.Y && memRect.Y < skillsRect.Y && skillsRect.Y < mcpRect.Y) {
		t.Fatalf("分段应按 token 降序排列：msg=%.1f tools=%.1f mem=%.1f skills=%.1f mcp=%.1f", msgRect.Y, toolsRect.Y, memRect.Y, skillsRect.Y, mcpRect.Y)
	}
	if diff := (skillsRect.Y - memRect.Y) - (memRect.Y - toolsRect.Y); diff < -2 || diff > 2 {
		t.Fatalf("「规则」行距应与相邻行保持一致：tools->mem=%.1f mem->skills=%.1f", memRect.Y-toolsRect.Y, skillsRect.Y-memRect.Y)
	}

	// 验证双列数字垂直对齐：主图例与底部缓存区百分比列右边界一致。
	pctTop, okTop := h.tester.Find("87.8%")
	pctFree, okFree := h.tester.Find("5.3%")
	pctCache, okCache := h.tester.Find("99.4%")
	if !okTop || !okFree || !okCache {
		t.Fatalf("未能定位百分比列坐标：ok=%v/%v/%v", okTop, okFree, okCache)
	}
	rightTop := pctTop.X + pctTop.W
	rightFree := pctFree.X + pctFree.W
	rightCache := pctCache.X + pctCache.W
	if diff := rightTop - rightFree; diff < -2 || diff > 2 {
		t.Fatalf("分段百分比列右边缘应垂直对齐：top=%.1f free=%.1f", rightTop, rightFree)
	}
	if diff := rightTop - rightCache; diff < -2 || diff > 2 {
		t.Fatalf("主图例与缓存复用区百分比列右边缘应垂直对齐：top=%.1f cache=%.1f", rightTop, rightCache)
	}

	// 按需输出与参考视频一致的深浅色及悬停联动聚焦真渲染截图供像素验收。
	if snapDir := os.Getenv("PLUME_CTX_SNAPSHOT_DIR"); snapDir != "" {
		_ = os.MkdirAll(snapDir, 0o755)
		settleVisual := func() {
			for range 25 {
				h.tester.Advance(20 * time.Millisecond)
				h.tester.Frame()
			}
		}
		settleVisual()
		_ = writeSnapshotPNG(filepath.Join(snapDir, "vid_dark_rest.png"), h.tester.Image())

		h.tester.MoveTo(ui.Point{X: msgRect.X + msgRect.W/2, Y: msgRect.Y + msgRect.H/2})
		settleVisual()
		_ = writeSnapshotPNG(filepath.Join(snapDir, "vid_dark_hover_messages.png"), h.tester.Image())

		h.tester.MoveTo(ui.Point{X: memRect.X + memRect.W/2, Y: memRect.Y + memRect.H/2})
		settleVisual()
		_ = writeSnapshotPNG(filepath.Join(snapDir, "vid_dark_hover_rules.png"), h.tester.Image())

		h.tester.MoveTo(ui.Point{X: newInRect.X + newInRect.W/2, Y: newInRect.Y + newInRect.H/2})
		settleVisual()
		_ = writeSnapshotPNG(filepath.Join(snapDir, "vid_dark_hover_new_input.png"), h.tester.Image())

		h.app.Prefs.Theme = string(mygo.ThemeLight)
		h.tester.SetDark(false)
		h.tester.MoveTo(ui.Point{X: memRect.X + memRect.W/2, Y: memRect.Y + memRect.H/2})
		settleVisual()
		_ = writeSnapshotPNG(filepath.Join(snapDir, "vid_light_hover_rules.png"), h.tester.Image())

		h.app.Prefs.Theme = string(mygo.ThemeDark)
		h.tester.SetDark(true)
		h.tester.MoveTo(ui.Point{X: 2, Y: 2})
	}

	// 验证极低用量（0.0%，119 / 1.0M）下 100.0% 完整展示不截断。
	h.app.Models[0].ContextTokens = 1_000_000
	view.CompactionRuns = nil
	view.Messages[1].Usage = &llm.Usage{Input: 119, Output: 0, CacheRead: 0, Total: 119}
	view.ContextEstimate = &session.ContextEstimate{Tools: 50, SystemPrompt: 30, Conventions: 25, Messages: 14}
	h.notifyAll()
	h.tester.Frame()
	if !h.tester.HasText("100.0%") {
		t.Fatalf("极低用量场景下剩余空间与本步新增输入应完整展示 100.0%%，不得截断：%v", h.tester.Texts())
	}
	if snapDir := os.Getenv("PLUME_CTX_SNAPSHOT_DIR"); snapDir != "" {
		for range 25 {
			h.tester.Advance(20 * time.Millisecond)
			h.tester.Frame()
		}
		_ = writeSnapshotPNG(filepath.Join(snapDir, "vid_dark_low_usage.png"), h.tester.Image())
	}
}
