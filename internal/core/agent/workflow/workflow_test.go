// workflow_test.go 全面验证待办三态与压缩头、ask_user 后端二次校验、choices 解析/状态机与计划模式落盘及继承。
package workflow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func TestValidateTodosAndBlocks(t *testing.T) {
	items, stats, err := ValidateTodos([]TodoItem{
		{ID: "1", Content: "读代码", Status: TodoCompleted},
		{ID: "2", Content: "写实现", Status: TodoInProgress},
		{ID: "3", Content: "跑测试", Status: TodoPending},
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if stats.Total != 3 || stats.Completed != 1 || stats.InProgress != 1 || stats.Pending != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if !HasOpenTodos(items) || !HasInProgressTodo(items) || AllCompleted(items) {
		t.Fatalf("unexpected open/in_progress flags")
	}

	// 严禁超过 1 条 in_progress。
	if _, _, err := ValidateTodos([]TodoItem{
		{ID: "1", Content: "a", Status: TodoInProgress},
		{ID: "2", Content: "b", Status: TodoInProgress},
	}); err == nil {
		t.Fatalf("expected error for >1 in_progress")
	}
	// 严禁非法状态或重复 ID。
	if _, _, err := ValidateTodos([]TodoItem{{ID: "1", Content: "a", Status: "blocked"}}); err == nil {
		t.Fatalf("expected error for invalid status")
	}
	if _, _, err := ValidateTodos([]TodoItem{{ID: "1", Content: "a", Status: TodoPending}, {ID: "1", Content: "b", Status: TodoPending}}); err == nil {
		t.Fatalf("expected error for duplicate id")
	}

	block := FormatTodoBlock(items)
	parsed, ok := ParseTodoBlock("prefix\n\n" + block + "\n\nsuffix")
	if !ok || len(parsed) != 3 || parsed[1].Status != TodoInProgress {
		t.Fatalf("ParseTodoBlock failed: ok=%v parsed=%+v", ok, parsed)
	}
	stripped := StripTodoBlock("prefix\n\n" + block + "\n\nsuffix")
	if strings.Contains(stripped, "<todo-list>") || stripped != "prefix\n\nsuffix" {
		t.Fatalf("StripTodoBlock unexpected: %q", stripped)
	}

	// 验证 LatestTodoList 优先取最近一次成功 tool_result.details。
	detRaw, _ := json.Marshal(TodoDetails{Todos: items, Stats: stats})
	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "tool_result", Name: "todo_write", Details: detRaw}}},
	}
	got := LatestTodoList(msgs)
	if len(got) != 3 || got[1].ID != "2" {
		t.Fatalf("LatestTodoList unexpected: %+v", got)
	}
}

func TestAskUserValidationAndReplyChecks(t *testing.T) {
	defIdx := 0
	in, err := ValidateAskUserInput(AskUserInput{
		Question:           "选哪种缓存策略？",
		Options:            []AskOption{{Label: "LRU", Recommended: true}, {Label: "LFU"}},
		SelectionMode:      "single",
		AllowCustomInput:   false,
		AllowSkip:          true,
		DefaultOptionIndex: &defIdx,
	})
	if err != nil {
		t.Fatalf("valid input failed: %v", err)
	}
	// 越界/未开放自定义输入必须拒收。
	if _, _, _, err := CheckAskReply(in, AskUserReply{Answer: "自定义值"}); err == nil {
		t.Fatalf("expected custom input rejection")
	}
	// 合法单选通过。
	sum, text, status, err := CheckAskReply(in, AskUserReply{Answer: "LFU"})
	if err != nil || status != "" || !strings.Contains(text, "LFU") || !strings.Contains(sum, "LFU") {
		t.Fatalf("single select failed: sum=%q text=%q status=%q err=%v", sum, text, status, err)
	}
	// 跳过采用默认项。
	_, text, status, err = CheckAskReply(in, AskUserReply{Skipped: true})
	if err != nil || status != "" || !strings.Contains(text, "LRU") {
		t.Fatalf("skip default failed: text=%q status=%q err=%v", text, status, err)
	}
	// 取消返回 denied（「已取消」），超时返回 unanswered：有默认/推荐项时自动回传推荐项，无推荐项时回退「没人回答」。
	sum, _, status, err = CheckAskReply(in, AskUserReply{Declined: true})
	if err != nil || status != "denied" || sum != "已取消" {
		t.Fatalf("declined expected denied/已取消: sum=%q status=%q err=%v", sum, status, err)
	}
	sum, text, status, err = CheckAskReply(in, AskUserReply{Expired: true})
	if err != nil || status != "unanswered" || sum != "超时未作答（按推荐：LRU）" || !strings.Contains(text, "5 minutes") || !strings.Contains(text, "LRU") {
		t.Fatalf("expired with default/recommended expected auto-adopt LRU: sum=%q text=%q status=%q err=%v", sum, text, status, err)
	}
	recOnlyIn, err := ValidateAskUserInput(AskUserInput{
		Question: "选哪种压缩算法？",
		Options:  []AskOption{{Label: "gzip"}, {Label: "zstd", Recommended: true}},
	})
	if err != nil {
		t.Fatalf("recOnlyIn failed: %v", err)
	}
	sum, text, status, err = CheckAskReply(recOnlyIn, AskUserReply{Expired: true})
	if err != nil || status != "unanswered" || sum != "超时未作答（按推荐：zstd）" || !strings.Contains(text, "zstd") {
		t.Fatalf("expired with recommended only expected auto-adopt zstd: sum=%q text=%q status=%q err=%v", sum, text, status, err)
	}

	// 多选允许自定义输入（无默认且无推荐项时，超时回退「没人回答」）。
	multiIn, err := ValidateAskUserInput(AskUserInput{
		Question:         "勾选目标平台",
		Options:          []AskOption{{Label: "macOS"}, {Label: "Windows"}},
		SelectionMode:    "multi",
		AllowCustomInput: true,
	})
	if err != nil {
		t.Fatalf("multi input failed: %v", err)
	}
	sum, text, status, err = CheckAskReply(multiIn, AskUserReply{Expired: true})
	if err != nil || status != "unanswered" || sum != "没人回答" || !strings.Contains(text, "5 minutes") {
		t.Fatalf("expired without recommended expected unanswered/没人回答: sum=%q text=%q status=%q err=%v", sum, text, status, err)
	}
	_, text, _, err = CheckAskReply(multiIn, AskUserReply{Answer: []any{"macOS", "Linux"}})
	if err != nil || !strings.Contains(text, "macOS, Linux") {
		t.Fatalf("multi reply failed: text=%q err=%v", text, err)
	}
}

func TestChoicesParseOutcomeAndCopyText(t *testing.T) {
	raw := `{"summary":"两条路都查过了，还没有改文件。","question":"下一步？","options":[{"label":"执行重构","send":"开始重构","recommended":true},{"label":"先补测试","send":"先补测试","recommended":true}]}`
	block, ok := ParseChoicesBlock(raw)
	if !ok || len(block.Items) != 2 || block.Summary != "两条路都查过了，还没有改文件。" {
		t.Fatalf("ParseChoicesBlock failed: ok=%v block=%+v", ok, block)
	}
	// 至多首个推荐。
	if !block.Items[0].Recommended || block.Items[1].Recommended {
		t.Fatalf("only first item may be recommended: %+v", block.Items)
	}
	// 兼容历史 choices 键名。
	legacyRaw := `{"question":"下一步？","choices":[{"label":"A","send":"a"},{"label":"B","send":"b"}]}`
	if legacy, ok := ParseChoicesBlock(legacyRaw); !ok || len(legacy.Items) != 2 {
		t.Fatalf("expected legacy choices key to parse: ok=%v block=%+v", ok, legacy)
	}
	// 空 question 必须拒收（对齐 Electron readChoices）。
	if _, ok := ParseChoicesBlock(`{"options":[{"label":"A","send":"a"},{"label":"B","send":"b"}]}`); ok {
		t.Fatalf("expected empty question to fail")
	}
	// send 重复必须拒收。
	dupRaw := `{"question":"选哪个？","options":[{"label":"A","send":"same"},{"label":"B","send":"same"}]}`
	if _, ok := ParseChoicesBlock(dupRaw); ok {
		t.Fatalf("expected duplicate send to fail")
	}
	// 少于 2 项必须拒收。
	if _, ok := ParseChoicesBlock(`{"question":"选哪个？","options":[{"label":"A","send":"a"}]}`); ok {
		t.Fatalf("expected <2 items to fail")
	}

	if out, idx := OutcomeOf(block, nil); out != ChoicePending || idx != -1 {
		t.Fatalf("expected pending, got %v %d", out, idx)
	}
	if out, idx := OutcomeOf(block, []string{"先补测试"}); out != ChoicePicked || idx != 1 {
		t.Fatalf("expected picked idx=1, got %v %d", out, idx)
	}
	if out, _ := OutcomeOf(block, []string{"我改主意了"}); out != ChoiceSuperseded {
		t.Fatalf("expected superseded, got %v", out)
	}
	// 对齐 Electron outcomeOf：只看回复后的第一条非空人类消息，第一条不是选项则已取代，即使更后面凑巧出现相同文案。
	if out, _ := OutcomeOf(block, []string{"我改主意了", "先补测试"}); out != ChoiceSuperseded {
		t.Fatalf("expected superseded when first human reply differs, got %v", out)
	}

	copied := RenderChoicesForCopy("说明如下：\n```choices\n" + raw + "\n```")
	wantCopy := "说明如下：\n两条路都查过了，还没有改文件。\n\n下一步？\n- 执行重构\n- 先补测试"
	if copied != wantCopy {
		t.Fatalf("RenderChoicesForCopy unexpected:\ngot:  %q\nwant: %q", copied, wantCopy)
	}
}

func TestPlanWriteEffectiveReadOnlyAndCompactionExtract(t *testing.T) {
	scratch := t.TempDir()
	ts := time.Date(2026, 12, 4, 18, 0, 0, 0, time.UTC)
	path, err := WritePlanFile(scratch, "", "架构升级计划", "## Goal\n完成迁移", "", ts)
	if err != nil {
		t.Fatalf("WritePlanFile: %v", err)
	}
	if !strings.HasSuffix(filepath.ToSlash(path), "/plans/plan-20261204-180000.md") {
		t.Fatalf("unexpected plan path: %s", path)
	}
	// 带 notes 批准重写同文件。
	path2, err := WritePlanFile(scratch, path, "架构升级计划", "## Goal\n完成迁移", "保留原有快捷键", ts)
	if err != nil || path2 != path {
		t.Fatalf("rewrite same file failed: path2=%q err=%v", path2, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), "## Approval Notes") || !strings.Contains(string(raw), "保留原有快捷键") {
		t.Fatalf("notes missing in rewritten plan: %q err=%v", string(raw), err)
	}

	// 验证祖先只读继承。
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	parent, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	if err := store.UpdateContext(ctx, parent.ID, func(rec *session.ContextRecord) {
		rec.PlanMode = true
	}); err != nil {
		t.Fatalf("set parent plan mode: %v", err)
	}
	if err := store.Append(ctx, parent.ID, llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.Content{{Type: "text", Text: "seed"}},
	}); err != nil {
		t.Fatalf("append parent msg: %v", err)
	}
	child, err := store.Fork(ctx, parent.ID, 0)
	if err != nil {
		t.Fatalf("fork child: %v", err)
	}
	if !EffectiveReadOnly(ctx, store, child.ID, false) {
		t.Fatalf("child session should inherit EffectiveReadOnly from plan-mode parent")
	}

	// 验证压缩摘要提取最后一份已批准计划。
	detRaw, _ := json.Marshal(PlanDetails{Title: "架构升级计划", Plan: "## Goal\n完成迁移", File: path, Status: "approved", Notes: "ok"})
	retired := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "tool_result", Name: "submit_plan", Details: detRaw}}},
	}
	gotPlan, ok := ExtractLastApprovedPlan(retired)
	if !ok || gotPlan.Title != "架构升级计划" {
		t.Fatalf("ExtractLastApprovedPlan failed: ok=%v got=%+v", ok, gotPlan)
	}
	blk := FormatApprovedPlanBlock(gotPlan)
	if !strings.Contains(blk, "<approved-plan>") || !strings.Contains(blk, "## Goal") {
		t.Fatalf("FormatApprovedPlanBlock unexpected: %q", blk)
	}
}

func TestEffectiveReadOnlyTrueChildInheritsButTopLevelSpawnedIsIndependent(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "plan-ro.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()

	parent, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	if err := store.UpdateContext(ctx, parent.ID, func(rec *session.ContextRecord) {
		rec.PlanMode = true
	}); err != nil {
		t.Fatalf("enable parent plan mode: %v", err)
	}

	// 1. 真子会话（ParentID + Owner）必须继承父会话 Plan 只读锁。
	trueChild, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: parent.ID,
		Owner:    "subagents",
		Title:    "explore-child",
	})
	if err != nil {
		t.Fatalf("create true child: %v", err)
	}
	if !EffectiveReadOnly(ctx, store, trueChild.ID, false) {
		t.Fatal("真子会话（IsChild()）应继承父会话的 Plan 只读锁")
	}

	// 2. 顶层 SpawnedFrom 派生会话拥有独立 Plan 状态，绝不得被父会话误锁！
	spawnedTop, err := store.CreateWithOptions(ctx, session.CreateOptions{
		SpawnedFrom: &session.SpawnedFromInfo{
			SessionID:  parent.ID,
			ToolCallID: "call-spawn-1",
			Name:       "worker-1",
			ReportBack: true,
		},
		Title: "independent-worker",
	})
	if err != nil {
		t.Fatalf("create spawned top session: %v", err)
	}
	if EffectiveReadOnly(ctx, store, spawnedTop.ID, false) {
		t.Fatal("顶层 SpawnedFrom 派生会话不应继承来源会话的 Plan 只读锁")
	}

	// 3. 顶层派生会话自身开启 PlanMode 时生效，且仅影响其自身及它的直接真子会话。
	if err := store.UpdateContext(ctx, spawnedTop.ID, func(rec *session.ContextRecord) {
		rec.PlanMode = true
	}); err != nil {
		t.Fatalf("enable spawned plan mode: %v", err)
	}
	if !EffectiveReadOnly(ctx, store, spawnedTop.ID, false) {
		t.Fatal("顶层派生会话自身开启 PlanMode 后应返回只读")
	}
	spawnedChild, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: spawnedTop.ID,
		Owner:    "side-chat",
	})
	if err != nil {
		t.Fatalf("create child of spawned top: %v", err)
	}
	if !EffectiveReadOnly(ctx, store, spawnedChild.ID, false) {
		t.Fatal("顶层派生会话的直接真子会话应继承其 PlanMode 只读锁")
	}

	// 4. 父会话关闭 PlanMode 后，真子会话同步解除继承只读态。
	if err := store.UpdateContext(ctx, parent.ID, func(rec *session.ContextRecord) {
		rec.PlanMode = false
	}); err != nil {
		t.Fatalf("disable parent plan mode: %v", err)
	}
	if EffectiveReadOnly(ctx, store, trueChild.ID, false) {
		t.Fatal("父会话关闭 PlanMode 后，真子会话不应继续保持只读态")
	}
}

func TestTodoSkippedAndOptionalMetadataCompat(t *testing.T) {
	// 1. 旧版三态 JSON 反序列化 100% 向后兼容。
	legacyJSON := `{"todos":[{"id":"1","content":"旧任务","status":"completed"},{"id":"2","content":"执行中","status":"in_progress","activeForm":"处理中"}]}`
	var det TodoDetails
	if err := json.Unmarshal([]byte(legacyJSON), &det); err != nil {
		t.Fatalf("旧版 TodoDetails 反序列化失败: %v", err)
	}
	if len(det.Todos) != 2 || det.Todos[0].Status != TodoCompleted || det.Todos[1].ActiveForm != "处理中" {
		t.Fatalf("旧版 TodoDetails 内容异常: %+v", det.Todos)
	}

	// 2. 新版支持 skipped 状态及全 omitempty 可选元数据字段，并裁剪清洗空白。
	items, stats, err := ValidateTodos([]TodoItem{
		{ID: "1", Content: "完成步", Status: TodoCompleted, DurationSec: 21, Note: "  由 Agent 新增  "},
		{ID: "2", Content: "跳过步", Status: TodoSkipped, DurationSec: -3},
		{ID: "3", Content: "当前步", Status: TodoInProgress, Error: "  timeout  ", Substeps: []string{"  读取 a.go ", "", " 运行测试 "}},
	})
	if err != nil {
		t.Fatalf("ValidateTodos 应接受 skipped 与扩展字段: %v", err)
	}
	if stats.Total != 3 || stats.Completed != 1 || stats.Skipped != 1 || stats.InProgress != 1 || stats.Pending != 0 {
		t.Fatalf("stats 统计错误: %+v", stats)
	}
	if items[0].Note != "由 Agent 新增" || items[1].DurationSec != 0 || items[2].Error != "timeout" || len(items[2].Substeps) != 2 {
		t.Fatalf("扩展字段清洗异常: %+v", items)
	}
	if !HasOpenTodos(items) || AllCompleted(items) {
		t.Fatalf("仍有 in_progress 时应为未完结")
	}

	// 3. 仅剩 completed + skipped 时视为全部完结，HasOpenTodos=false, AllCompleted=true, FormatTodoBlock 返回空串。
	settled := []TodoItem{
		{ID: "1", Content: "完成步", Status: TodoCompleted},
		{ID: "2", Content: "跳过步", Status: TodoSkipped},
	}
	if HasOpenTodos(settled) || !AllCompleted(settled) {
		t.Fatalf("全部为 completed/skipped 时应视为已完结")
	}
	if blk := FormatTodoBlock(settled); blk != "" {
		t.Fatalf("全部完结时 FormatTodoBlock 应返回空串，实际=%q", blk)
	}

	// 4. 含 skipped 的未完结清单经 FormatTodoBlock / ParseTodoBlock 往返保留全部扩展元数据。
	blk := FormatTodoBlock(items)
	if !strings.Contains(blk, "- [-] (2) 跳过步") {
		t.Fatalf("FormatTodoBlock 应使用 [-] 标记 skipped，实际=%q", blk)
	}
	parsed, ok := ParseTodoBlock(blk)
	if !ok || len(parsed) != 3 || parsed[1].Status != TodoSkipped || parsed[2].Error != "timeout" || len(parsed[2].Substeps) != 2 {
		t.Fatalf("ParseTodoBlock 往返丢失状态或元数据: ok=%v parsed=%+v", ok, parsed)
	}

	// 5. IncompleteTodoFollowUpNote 不把 skipped 计入未完成数。
	note := IncompleteTodoFollowUpNote(items)
	if !strings.Contains(note, "1 incomplete item") {
		t.Fatalf("IncompleteTodoFollowUpNote 应仅计 1 条未完结，实际=%q", note)
	}
}
