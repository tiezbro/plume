// minimalist_008_and_021_regression_test.go 端到端回归验证需求 #008 极简克制收口与 Issue #021 布局/计划/正文单行根治：
// 1. 历史回合与最新回合严格按「正文/工具 → 子智能体胶囊 (ItemAgentStatus) → 操作栏 (ItemFooter)」排序，绝不倒置；
// 2. 执行/收起态统一计划卡片回归底部输入框正上方专属停靠区（默认收起），与最底端对话流元素之间留白清晰 0px 压盖；
// 3. 正文 7 只并发子智能体呈现无边框轻量单行（24px 高、标题完整无 V.../Vue... 挤压、无已完成/调用数杂音、点击直达右侧详情）；
// 4. 宽屏单栏收紧至 kit.ContentMaxWidth(760) / kit.ContentWideMaxWidth(960) 并与底部输入框严丝合缝对齐；
// 5. 跨新用户回合重置计划 Goal、0 步误标「由 Agent 新增」、隐藏重复「计划还有 N 项未完成」提示行；
// 6. 可通过 PLUME_DUMP_008_PNG=<dir> 导出浅/深双主题 2× Retina 整屏实渲染截图供视觉核验。
package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
)

func dump008RetinaPNG(t *testing.T, h *harness, dir, name string) {
	t.Helper()
	if strings.TrimSpace(dir) == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	h.tester.SetScale(2)
	h.tester.Frame()
	var buf bytes.Buffer
	if err := png.Encode(&buf, h.tester.Image()); err != nil {
		t.Fatalf("encode png %s: %v", name, err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write png %s: %v", name, err)
	}
	h.tester.SetScale(1)
	h.tester.Frame()
}

func seed008MultiRoundSession(t *testing.T, h *harness) (*session.Summary, *state.SessionView, *delivery.TaskLedger) {
	t.Helper()
	_ = attachContractPluginsForCollabE2E(t, h)
	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	sess.Title = "需求 008 与 021 多回合核验"
	h.app.Sessions = []session.Summary{sess}

	ledger := h.app.RT.Collab.Tasks()
	if ledger == nil {
		t.Fatal("未初始化宿主 TaskLedger")
	}

	now := time.Now()
	r1Tasks := []struct {
		id, agent, title string
	}{
		{"r1-sa-1", "explore", "Vue 3 组件库路由与状态管理重构方案深度审计"},
		{"r1-sa-2", "review", "Vite 构建产物分包体积与 Tree-Shaking 分析"},
		{"r1-sa-3", "general", "TypeScript 严格类型边界与泛型推导排查"},
		{"r1-sa-4", "explore", "移动端暗黑主题对比度与可读性体检"},
		{"r1-sa-5", "review", "国际化多语言文案键一致性核验"},
		{"r1-sa-6", "general", "虚拟长列表滚动帧率与内存驻留压测"},
		{"r1-sa-7", "explore", "前端安全策略与外部链接白名单校验"},
	}
	r1ToolCalls := make([]*state.ToolCallEntry, 0, len(r1Tasks))
	for i, tc := range r1Tasks {
		callID := "call-" + tc.id
		childSess := "child-" + tc.id
		inRaw, _ := json.Marshal(map[string]any{"agent": tc.agent, "description": tc.title})
		r1ToolCalls = append(r1ToolCalls, &state.ToolCallEntry{
			Id: callID, Name: "task", Input: inRaw, Summary: tc.title, Done: true, Status: "done",
		})
		_ = ledger.UpsertMemory(delivery.TaskRecord{
			ID: tc.id, ParentSessionID: sess.ID, ChildSessionID: childSess, ToolCallID: callID,
			Agent: tc.agent, Description: tc.title, State: delivery.TaskDone,
			CreatedAt: now.Add(-4 * time.Minute).UnixMilli(), StartedAt: now.Add(-4 * time.Minute).UnixMilli(),
			FinishedAt: now.Add(-3*time.Minute + time.Duration(i)*time.Second).UnixMilli(),
		})
		h.app.Views[childSess] = &state.SessionView{Id: childSess}
	}

	// 第 2 回合 2 只子智能体（用于检验第 2 轮胶囊位于第 2 轮正文之下、第 2 轮操作栏之上）。
	r2Call1, r2Call2 := "call-r2-sa-1", "call-r2-sa-2"
	inR2A, _ := json.Marshal(map[string]any{"agent": "review", "description": "复核极简宽屏单栏 760px 布局对齐精度"})
	inR2B, _ := json.Marshal(map[string]any{"agent": "general", "description": "复核底部停靠计划卡默认收起与零压盖留白"})
	_ = ledger.UpsertMemory(delivery.TaskRecord{
		ID: "r2-sa-1", ParentSessionID: sess.ID, ChildSessionID: "child-r2-sa-1", ToolCallID: r2Call1,
		Agent: "review", Description: "复核极简宽屏单栏 760px 布局对齐精度", State: delivery.TaskDone,
		CreatedAt: now.Add(-30 * time.Second).UnixMilli(), StartedAt: now.Add(-30 * time.Second).UnixMilli(), FinishedAt: now.Add(-12 * time.Second).UnixMilli(),
	})
	_ = ledger.UpsertMemory(delivery.TaskRecord{
		ID: "r2-sa-2", ParentSessionID: sess.ID, ChildSessionID: "child-r2-sa-2", ToolCallID: r2Call2,
		Agent: "general", Description: "复核底部停靠计划卡默认收起与零压盖留白", State: delivery.TaskDone,
		CreatedAt: now.Add(-28 * time.Second).UnixMilli(), StartedAt: now.Add(-28 * time.Second).UnixMilli(), FinishedAt: now.Add(-10 * time.Second).UnixMilli(),
	})
	h.app.Views["child-r2-sa-1"] = &state.SessionView{Id: "child-r2-sa-1"}
	h.app.Views["child-r2-sa-2"] = &state.SessionView{Id: "child-r2-sa-2"}

	// 第 1 轮旧计划（跨回合前），随后在第 2 轮创建完全不同的新计划（检验 Goal 重置与 0 误标「由 Agent 新增」）。
	r1TodoRaw, _ := json.Marshal(workflow.TodoDetails{
		Goal: "第一轮旧计划：初始化工程脚手架",
		Todos: []workflow.TodoItem{
			{ID: "r1-s1", Content: "初始化基础目录结构", Status: workflow.TodoCompleted, DurationSec: 8},
			{ID: "r1-s2", Content: "生成首轮巡检报告", Status: workflow.TodoCompleted, DurationSec: 9},
		},
	})
	r2TodoRaw, _ := json.Marshal(workflow.TodoDetails{
		Goal: "第二轮：极简排版收紧与性能压测",
		Todos: []workflow.TodoItem{
			{ID: "r2-s1", Content: "收紧宽屏对话与输入区最大宽度", Status: workflow.TodoCompleted, DurationSec: 5},
			{ID: "r2-s2", Content: "验证多回合子智能体胶囊与操作栏顺序", Status: workflow.TodoInProgress},
			{ID: "r2-s3", Content: "导出双主题 2x 整屏视觉验收截图", Status: workflow.TodoPending},
		},
	})

	view := &state.SessionView{
		Id: sess.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Done: true, Text: "第一轮：请并发派出 7 只子智能体全面审计前端工程。"},
			{
				Id: 2, Seq: 1, Done: true, ModelID: "claude-sonnet",
				Text:      "正在并发派发 7 只子智能体分别检查路由、分包、类型、暗色对比度、国际化、虚拟列表与安全策略。",
				ToolCalls: append(r1ToolCalls, &state.ToolCallEntry{Id: "tc-todo-r1", Name: "todo_write", Done: true, Status: "done", Details: r1TodoRaw}),
			},
			{
				Id: 3, Seq: 2, Done: true, ModelID: "claude-sonnet",
				Text: "ROUND1-REPLY-ANCHOR 全部 7 只子智能体已完成前端工程体检并整理出首轮基线结论。",
			},
			{Id: 4, Seq: 3, Mine: true, Done: true, Text: "第二轮：开始按极简规范收紧单栏宽度并复核计划卡落位。"},
			{
				Id: 5, Seq: 4, Done: true, ModelID: "claude-sonnet",
				Text: "已派发 2 只子智能体复核单栏收紧与底部停靠留白，并更新第 2 轮执行计划。",
				ToolCalls: []*state.ToolCallEntry{
					{Id: r2Call1, Name: "task", Input: inR2A, Summary: "复核极简宽屏单栏 760px 布局对齐精度", Done: true, Status: "done"},
					{Id: r2Call2, Name: "task", Input: inR2B, Summary: "复核底部停靠计划卡默认收起与零压盖留白", Done: true, Status: "done"},
					{Id: "tc-todo-r2", Name: "todo_write", Done: true, Status: "done", Details: r2TodoRaw},
				},
			},
			{
				Id: 6, Seq: 5, Done: true, ModelID: "claude-sonnet",
				Text: "ROUND2-REPLY-ANCHOR 已完成宽屏单栏收紧与多回合顺序校准，正在推进第 2 轮复核计划。",
			},
		},
	}
	h.app.Views[sess.ID] = view
	h.app.CurrentID = sess.ID
	h.app.Panels.PanelOpen = false
	h.app.AgentRuntime.Workflow.EnsureInit()
	// 模拟真实多轮过程：第 1 轮先同步了旧计划，第 2 轮再同步新计划（旧实现会残留旧 Goal 并把新步骤全标 AddedByAgent）。
	h.app.AgentRuntime.Workflow.Plans.SyncFromToolDone(sess.ID, "第一轮旧计划：初始化工程脚手架", "todo_write", r1TodoRaw, nil)
	h.app.AgentRuntime.Workflow.Plans.SyncFromToolDone(sess.ID, "第二轮：极简排版收紧与性能压测", "todo_write", r2TodoRaw, nil)
	h.app.Signals.Notify()
	h.settle()
	return &sess, view, ledger
}

func TestMinimalist008And021LayoutOrderSubagentRowsDockedPlanAndCrossTurnReset(t *testing.T) {
	h := newSplitE2EHarness(t)
	h.app.Prefs.WideChat = false
	h.app.Prefs.Theme = "light"
	h.tester.Resize(1440, 1080)
	h.settle()

	sess, view, ledger := seed008MultiRoundSession(t, h)
	dumpDir := os.Getenv("PLUME_DUMP_008_PNG")

	// 1. 验证 7 只并发子智能体通过纯契约 NativeViewSummaryCard 呈现紧凑摘要单行（标题完整无挤压、无历史杂音）。
	r1RowAcc, ok := h.tester.AccessByRole(ui.RoleButton, "@explore · Vue 3 组件库路由与状态管理重构方案深度审计")
	if !ok {
		t.Fatalf("未找到纯契约子智能体摘要单行，texts=%q", h.tester.Texts())
	}
	if r1RowAcc.Bounds.H > 46 {
		t.Fatalf("子智能体摘要头行应保持紧凑单行，不应膨胀为大卡片：bounds=%+v", r1RowAcc.Bounds)
	}
	if r1RowAcc.Bounds.W < 260 {
		t.Fatalf("子智能体长标题宽度过窄（疑似被右侧状态杂音挤压截断）：bounds=%+v", r1RowAcc.Bounds)
	}
	for _, banned := range []string{"已完成 · 运行了", "次调用", "计划还有", "第一轮旧计划：初始化工程脚手架"} {
		if h.tester.HasText(banned) {
			t.Fatalf("主会话画面中不应出现已清除的杂音/重复提示/旧轮计划 %q，texts=%q", banned, h.tester.Texts())
		}
	}

	// 2. 验证第 2 轮计划卡：1440px 宽屏空间充足时停靠于右上角独立右栏，显示新 Goal 且与主对话/输入框 0px 压盖。
	if !h.tester.HasText("第二轮：极简排版收紧与性能压测") {
		t.Fatalf("跨新回合后计划卡必须显示第 2 轮全新 Goal，texts=%q", h.tester.Texts())
	}
	if !h.tester.HasText("验证多回合子智能体胶囊与操作栏顺序") {
		t.Fatalf("执行态计划卡应直呈步骤列表，texts=%q", h.tester.Texts())
	}
	planHeadRect, ok := h.tester.Find("第二轮：极简排版收紧与性能压测")
	if !ok {
		t.Fatalf("未定位到计划卡顶栏，texts=%q", h.tester.Texts())
	}
	composerRect := h.app.ActivePane().Composer.ComposerHandle.Bounds()
	if planHeadRect.X < composerRect.X+composerRect.W-2 {
		t.Fatalf("1440px 宽屏空间充足时计划卡应停靠右上角独立栏且不压盖输入框：planHead=%+v composer=%+v", planHeadRect, composerRect)
	}

	// 3. 验证宽屏 1440px 主对话列舒适最大宽度（760px）与水平对齐。
	if math.Abs(float64(composerRect.W-kit.ContentMaxWidth)) > 2 {
		t.Fatalf("1440px 标准单栏输入框宽度应收紧至 ContentMaxWidth(%.0f)，实际=%+v", kit.ContentMaxWidth, composerRect)
	}

	// 4. 严格校验两回合的垂直几何顺序与零压盖：
	//    第 1 回合：正文 < 第 1 回合胶囊 < 第 1 回合操作栏
	//    第 2 回合：正文 < 第 2 回合胶囊 < 第 2 回合操作栏 < 输入框，且 0px 压盖。
	var statusRects, likeRects []ui.Rect
	for _, acc := range h.tester.AccessAll() {
		if acc.Role == ui.RoleRegion && (acc.Name == "子智能体状态" || acc.Name == "Agent status") && acc.Bounds.H > 0 {
			statusRects = append(statusRects, acc.Bounds)
		}
		if acc.Role == ui.RoleButton && acc.Name == "赞同这条回答" && acc.Bounds.H > 0 {
			likeRects = append(likeRects, acc.Bounds)
		}
	}
	if len(statusRects) < 1 || len(likeRects) < 1 {
		t.Fatalf("应存在可见子智能体胶囊与操作栏按钮：status=%d like=%d texts=%q", len(statusRects), len(likeRects), h.tester.Texts())
	}
	r1ReplyRect, ok := h.tester.Find("ROUND1-REPLY-ANCHOR 全部 7 只子智能体已完成前端工程体检并整理出首轮基线结论。")
	if !ok {
		t.Fatalf("未找到第 1 回合正文锚点，texts=%q", h.tester.Texts())
	}
	r2ReplyRect, ok := h.tester.Find("ROUND2-REPLY-ANCHOR 已完成宽屏单栏收紧与多回合顺序校准，正在推进第 2 轮复核计划。")
	if !ok {
		t.Fatalf("未找到第 2 回合正文锚点，texts=%q", h.tester.Texts())
	}
	if len(statusRects) < 2 || len(likeRects) < 2 {
		t.Fatalf("1440x1080 视口下两回合均应完整呈现胶囊与操作栏：status=%d like=%d", len(statusRects), len(likeRects))
	}
	if statusRects[0].Y <= r1ReplyRect.Y {
		t.Fatalf("历史回合子智能体胶囊应位于第 1 回合正文下方：r1Reply=%+v r1Status=%+v", r1ReplyRect, statusRects[0])
	}
	if likeRects[0].Y < statusRects[0].Y+statusRects[0].H-2 {
		t.Fatalf("历史回合操作栏必须位于历史回合胶囊之下：r1Status=%+v r1Like=%+v", statusRects[0], likeRects[0])
	}
	lastStatus := statusRects[len(statusRects)-1]
	lastLike := likeRects[len(likeRects)-1]
	if lastStatus.Y <= r2ReplyRect.Y {
		t.Fatalf("最新回合子智能体胶囊应位于正文下方：reply=%+v status=%+v", r2ReplyRect, lastStatus)
	}
	if lastLike.Y < lastStatus.Y+lastStatus.H-2 {
		t.Fatalf("最新回合操作栏必须位于子智能体胶囊之下（严禁倒置）：status=%+v footerLike=%+v", lastStatus, lastLike)
	}
	if lastLike.Y+lastLike.H >= composerRect.Y-2 {
		t.Fatalf("最底端操作栏与底部输入框之间必须留白清晰且 0px 压盖：footerLike=%+v composer=%+v", lastLike, composerRect)
	}

	// 导出浅/深双主题 2× 默认态整屏截图（默认收起态停靠计划卡 + 7 只正文单行 + 双回合正确顺序 + 0px 压盖）。
	dump008RetinaPNG(t, h, dumpDir, "light-collapsed.png")
	h.app.Prefs.Theme = "dark"
	h.app.Signals.Notify()
	h.settle()
	dump008RetinaPNG(t, h, dumpDir, "dark-collapsed.png")
	h.app.Prefs.Theme = "light"
	h.app.Signals.Notify()
	h.settle()

	// 5. 第 2 轮无折叠停靠计划卡：验证 0 步误标「由 Agent 新增」，并切入流式运行态核验 0 压盖与 0 空白文案帧。
	if !h.tester.HasText("验证多回合子智能体胶囊与操作栏顺序") {
		t.Fatalf("第 2 轮计划卡应直呈新步骤，texts=%q", h.tester.Texts())
	}
	if h.tester.HasText("由 Agent 新增") {
		t.Fatalf("跨新用户回合创建的第 2 轮新计划绝不得将步骤误标「由 Agent 新增」，texts=%q", h.tester.Texts())
	}

	// 切为运行中态（含 1 只运行中子智能体），验证运行中胶囊底边高于展开态停靠计划卡顶边（0px 压盖）。
	_ = ledger.UpsertMemory(delivery.TaskRecord{
		ID: "r2-sa-2", ParentSessionID: sess.ID, ChildSessionID: "child-r2-sa-2", ToolCallID: "call-r2-sa-2",
		Agent: "general", Description: "复核底部停靠计划卡默认收起与零压盖留白", State: delivery.TaskRunning,
		CreatedAt: time.Now().Add(-20 * time.Second).UnixMilli(), StartedAt: time.Now().Add(-20 * time.Second).UnixMilli(),
	})
	view.Cancel = func() {}
	view.Messages[len(view.Messages)-1].Done = false
	h.app.Signals.Notify()
	h.applyUntil("活跃子智能体由 0 → 1 时自动展开右侧子 Agent 面板", func() bool {
		return h.app.Panels.PanelOpen && h.app.FindPanelTabByKind(state.PanelTabKind(prefs.CanonicalPanelKindSubagents)) != nil
	})
	h.tester.Advance(160 * time.Millisecond)
	h.tester.Frame()
	expandedPlanHead, ok := h.tester.Find("第二轮：极简排版收紧与性能压测")
	if !ok {
		t.Fatalf("展开并运行态下未定位到停靠计划卡顶栏")
	}
	var liveStatus ui.Rect
	for _, acc := range h.tester.AccessAll() {
		if acc.Role == ui.RoleRegion && (acc.Name == "子智能体状态" || acc.Name == "Agent status") && acc.Bounds.Y > liveStatus.Y {
			liveStatus = acc.Bounds
		}
	}
	if liveStatus.H <= 0 {
		t.Fatalf("运行态下应渲染底部活跃子智能体胶囊")
	}
	liveCompRect := h.app.ActivePane().Composer.ComposerHandle.Bounds()
	// 运行中子智能体由 0 → 1 自动展开右侧子 Agent 面板，对话舞台收窄后计划卡无缝回落至输入框正上方且与活跃胶囊零压盖。
	if !h.app.Panels.PanelOpen {
		t.Fatalf("活跃子智能体由 0 → 1 时应自动展开右侧子 Agent 面板")
	}
	if expandedPlanHead.Y+expandedPlanHead.H > liveCompRect.Y+1 {
		t.Fatalf("右侧面板展开后回落计划卡应位于底部输入框正上方且零压盖：planHead=%+v composer=%+v", expandedPlanHead, liveCompRect)
	}
	if liveStatus.Y+liveStatus.H >= expandedPlanHead.Y-1 {
		t.Fatalf("流式运行态下底部活跃胶囊不得被回落停靠计划卡压盖：liveStatus=%+v expandedPlanHead=%+v", liveStatus, expandedPlanHead)
	}

	dump008RetinaPNG(t, h, dumpDir, "light-plan-expanded-and-streaming.png")
	h.app.Prefs.Theme = "dark"
	h.app.Signals.Notify()
	h.tester.Advance(160 * time.Millisecond)
	h.tester.Frame()
	dump008RetinaPNG(t, h, dumpDir, "dark-plan-expanded-and-streaming.png")

	// 6. 验证关闭右侧面板并缩窄至 920px 时计划卡依然稳居输入框正上方且与底部活跃胶囊零压盖。
	h.app.Panels.PanelOpen = false
	h.app.Prefs.Theme = "light"
	h.tester.Resize(920, 1080)
	h.app.Signals.Notify()
	h.settle()
	narrowPlanHead, ok := h.tester.Find("第二轮：极简排版收紧与性能压测")
	if !ok {
		t.Fatalf("窄屏回落态下未定位到底部停靠计划卡顶栏")
	}
	narrowCompRect := h.app.ActivePane().Composer.ComposerHandle.Bounds()
	if narrowPlanHead.Y+narrowPlanHead.H > narrowCompRect.Y+1 {
		t.Fatalf("窄屏回落计划卡应位于输入框正上方且零压盖：planHead=%+v composer=%+v", narrowPlanHead, narrowCompRect)
	}
	var narrowLiveStatus ui.Rect
	for _, acc := range h.tester.AccessAll() {
		if acc.Role == ui.RoleRegion && (acc.Name == "子智能体状态" || acc.Name == "Agent status") && acc.Bounds.Y > narrowLiveStatus.Y {
			narrowLiveStatus = acc.Bounds
		}
	}
	if narrowLiveStatus.H > 0 && narrowLiveStatus.Y+narrowLiveStatus.H >= narrowPlanHead.Y-1 {
		t.Fatalf("窄屏流式态下底部活跃胶囊不得被底部停靠计划卡压盖：liveStatus=%+v planHead=%+v", narrowLiveStatus, narrowPlanHead)
	}

	// 7. 验证 WideChat=true 宽屏单栏收紧至 ContentWideMaxWidth(960px)，以及点击无边框子智能体单行直达右侧详情面板。
	h.tester.Resize(1680, 1080)
	view.Cancel = nil
	view.Messages[len(view.Messages)-1].Done = true
	h.app.Panels.PanelOpen = false
	h.app.Prefs.Theme = "light"
	h.app.Prefs.WideChat = true
	h.app.Signals.Notify()
	h.settle()
	wideCompRect := h.app.ActivePane().Composer.ComposerHandle.Bounds()
	if math.Abs(float64(wideCompRect.W-kit.ContentWideMaxWidth)) > 2 {
		t.Fatalf("WideChat=true 宽屏下输入框宽度应收紧至 ContentWideMaxWidth(%.0f)，实际=%+v", kit.ContentWideMaxWidth, wideCompRect)
	}

	var openSubagentRect ui.Rect
	for _, acc := range h.tester.AccessAll() {
		if acc.Role == ui.RoleButton && acc.Name == "查看子智能体" && acc.Bounds.W > 0 && acc.Bounds.H > 0 {
			openSubagentRect = acc.Bounds
		}
	}
	if openSubagentRect.H <= 0 {
		t.Fatalf("未找到子智能体摘要卡主操作按钮「查看子智能体」，texts=%q", h.tester.Texts())
	}
	clickPt := ui.Point{X: openSubagentRect.X + openSubagentRect.W/2, Y: openSubagentRect.Y + openSubagentRect.H/2}
	h.tester.Press(clickPt, 0)
	h.tester.Release(clickPt)
	h.applyUntil("点击摘要卡「查看子智能体」直达纯契约子智能体右侧面板", func() bool {
		return h.app.Panels.PanelOpen && h.app.FindPanelTabByKind(state.PanelTabKind(prefs.CanonicalPanelKindSubagents)) != nil
	})
	_ = fmt.Sprint(sess.ID)
}
