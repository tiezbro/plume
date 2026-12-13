package compaction

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"plume/internal/core/llm"
	"plume/internal/core/workspace/scratch"
)

func TestPruneForCompactionFourRulesAndTailOnlyArtifactSpill(t *testing.T) {
	mgr := scratch.NewManager(t.TempDir())
	artStore := mgr.Artifacts()
	now := time.Now()

	// 构造会被摘要替换的前段（含 >8 KiB 超大工具输出，绝不应落盘 artifact://）。
	retiredBig := strings.Repeat("RETIRED_BIG_LINE_\n", 700)
	// 构造保留尾部中的四类定向规则样本 + 末尾一条未消费的超大工具输出（绝不应被剪枝）。
	tailConsumedBig := strings.Repeat("TAIL_CONSUMED_BIG_\n", 700)
	tailFreshBig := strings.Repeat("TAIL_FRESH_UNCONSUMED_\n", 700)

	msgs := []llm.Message{
		// 前段（会被压缩退休）
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "早期需求一：初始化项目骨架"}}, Timestamp: now.UnixMilli()},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "tool_use", ID: "ret-big", Name: "bash", Input: json.RawMessage(`{"cmd":"cat huge.log"}`)}}, Timestamp: now.Add(1 * time.Second).UnixMilli()},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "tool_result", ToolUseID: "ret-big", Name: "bash", Result: retiredBig}}, Timestamp: now.Add(2 * time.Second).UnixMilli()},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: strings.Repeat("早期详细排查分析说明。", 350)}}, Timestamp: now.Add(3 * time.Second).UnixMilli()},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "最新需求原话：请严格保留这一句原始要求"}}, Timestamp: now.Add(4 * time.Second).UnixMilli()},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: strings.Repeat("中间长回复。", 350)}}, Timestamp: now.Add(5 * time.Second).UnixMilli()},

		// 尾部保留区起点
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "进入尾部排查"}}, Timestamp: now.Add(6 * time.Second).UnixMilli()},
		// 规则 ① 空搜索/空目录 + 规则 ② 同路径被后续覆盖 + 规则 ③ 同参数同输出重复 + 规则 ④ 超过 8 KiB 已消费
		{Role: llm.RoleAssistant, Content: []llm.Content{
			{Type: "tool_use", ID: "t-empty", Name: "grep", Input: json.RawMessage(`{"pattern":"nope"}`)},
			{Type: "tool_use", ID: "t-read-old", Name: "read", Input: json.RawMessage(`{"path":"./src/app.go"}`)},
			{Type: "tool_use", ID: "t-dup-1", Name: "bash", Input: json.RawMessage(`{"b":2,"a":1}`)},
			{Type: "tool_use", ID: "t-big-old", Name: "bash", Input: json.RawMessage(`{"cmd":"dump"}`)},
		}, Timestamp: now.Add(7 * time.Second).UnixMilli()},
		{Role: llm.RoleUser, Content: []llm.Content{
			{Type: "tool_result", ToolUseID: "t-empty", Name: "grep", Result: "未找到匹配内容。"},
			{Type: "tool_result", ToolUseID: "t-read-old", Name: "read", Result: "old file snapshot v1"},
			{Type: "tool_result", ToolUseID: "t-dup-1", Name: "bash", Result: "same output 42"},
			{Type: "tool_result", ToolUseID: "t-big-old", Name: "bash", Result: tailConsumedBig, Images: []llm.Content{{Type: "image", MediaType: "image/png", Data: "abc"}}},
		}, Timestamp: now.Add(8 * time.Second).UnixMilli()},
		{Role: llm.RoleAssistant, Content: []llm.Content{
			{Type: "tool_use", ID: "t-edit-new", Name: "edit", Input: json.RawMessage(`{"path":"src/app.go"}`)},
			{Type: "tool_use", ID: "t-dup-2", Name: "bash", Input: json.RawMessage(`{"a":1,"b":2}`)},
			{Type: "tool_use", ID: "t-fresh-big", Name: "bash", Input: json.RawMessage(`{"cmd":"fresh"}`)},
		}, Timestamp: now.Add(9 * time.Second).UnixMilli()},
		{Role: llm.RoleUser, Content: []llm.Content{
			{Type: "tool_result", ToolUseID: "t-edit-new", Name: "edit", Result: "edited src/app.go"},
			{Type: "tool_result", ToolUseID: "t-dup-2", Name: "bash", Result: "same output 42"},
			{Type: "tool_result", ToolUseID: "t-fresh-big", Name: "bash", Result: tailFreshBig},
		}, Timestamp: now.Add(10 * time.Second).UnixMilli()},
	}

	res, err := Compact(context.Background(), CompactRequest{
		SessionID:     "sess-prune",
		Manual:        false,
		WindowTokens:  24_000,
		LastRequestAt: now.Add(-1 * time.Minute),
		Now:           now,
		Messages:      msgs,
		Artifacts:     artStore,
		Summarize: func(context.Context, string, []llm.Message, int) (string, error) {
			return "## Goal\nSummary", nil
		},
	})
	if err != nil || !res.Compacted {
		t.Fatalf("Compact 应成功：compacted=%v err=%v", res.Compacted, err)
	}
	if !res.ViewsChanged {
		t.Fatal("压缩尾部定向剪枝应产生新的 Views 变更")
	}

	// 验证四类规则全部生效且未消费大结果保留原样。
	views := res.Record.Views
	if len(views["t-empty"]) == 0 || !strings.Contains(views["t-empty"][0], "Cleared empty") {
		t.Fatalf("规则 ① 空搜索应被定向清空，got=%v", views["t-empty"])
	}
	if len(views["t-read-old"]) == 0 || !strings.Contains(views["t-read-old"][0], "Superseded") {
		t.Fatalf("规则 ② 被后续同路径 edit 覆盖的旧 read 应被清空，got=%v", views["t-read-old"])
	}
	if len(views["t-dup-1"]) == 0 || !strings.Contains(views["t-dup-1"][0], "Duplicate") {
		t.Fatalf("规则 ③ 规范化参数相同的更早重复输出应被清空，got=%v", views["t-dup-1"])
	}
	if len(views["t-dup-2"]) != 0 {
		t.Fatalf("规则 ③ 最后一份重复输出应保留，got=%v", views["t-dup-2"])
	}
	if len(views["t-big-old"]) == 0 || !strings.Contains(views["t-big-old"][0], "artifact://") {
		t.Fatalf("规则 ④ 尾部已消费 >8 KiB 结果应落盘 artifact://，got=%v", views["t-big-old"])
	}
	if len(views["t-fresh-big"]) != 0 {
		t.Fatalf("末尾未消费的新鲜大结果绝不应被剪枝，got=%v", views["t-fresh-big"])
	}
	if len(views["ret-big"]) != 0 {
		t.Fatalf("被摘要退休的前段结果不应写入 Views，got=%v", views["ret-big"])
	}

	// 验证只给保留尾部落盘了 1 份 artifact（被退休前段 ret-big 不占 30 份配额）。
	arts, err := artStore.List("sess-prune")
	if err != nil {
		t.Fatal(err)
	}
	if len(arts) != 1 {
		t.Fatalf("应仅给压缩保留尾部的 t-big-old 落盘 1 份 artifact，实际=%d (%+v)", len(arts), arts)
	}

	// 验证 ApplyViews 只读投影保留图片块。
	applied := ApplyViews(msgs[res.Entry.KeptFrom:], views)
	var foundImg bool
	for _, m := range applied {
		for _, c := range m.Content {
			if c.ToolUseID == "t-big-old" {
				foundImg = len(c.Images) == 1 && strings.Contains(c.Result, "artifact://")
			}
		}
	}
	if !foundImg {
		t.Fatal("ApplyViews 必须替换正文并完整保留图片块")
	}

	// 验证正常 L1 摘要头附带用户最新请求原话及更早请求要点。
	headTxt := res.Entry.Head[0].Text()
	if !strings.Contains(headTxt, "<user-requests>") || !strings.Contains(headTxt, "最新需求原话：请严格保留这一句原始要求") || !strings.Contains(headTxt, "早期需求一：初始化项目骨架") {
		t.Fatalf("正常压缩摘要头应附带最新用户请求原话与更早请求要点，got:\n%s", headTxt)
	}
}

func TestComputeBudgetWithTiersFloorAt128K(t *testing.T) {
	base1M := ComputeBudget(1_000_000)
	base200k := ComputeBudget(200_000)
	base128k := ComputeBudget(128_000)

	// 1. 存在 >= 128k 的多个分档时取最低分档线（200k）。
	b200 := ComputeBudgetWithTiers(1_000_000, []llm.PricingTier{
		{AboveTokens: 500_000, Input: 12, Output: 40},
		{AboveTokens: 200_000, Input: 6, Output: 22.5},
	})
	if b200.TriggerThreshold != base200k.TriggerThreshold || b200.TriggerThreshold >= base1M.TriggerThreshold {
		t.Fatalf("200k 分档应按 200k 收敛触发线：want=%d got=%d (1M=%d)", base200k.TriggerThreshold, b200.TriggerThreshold, base1M.TriggerThreshold)
	}

	// 2. 低于 128k 的分档线被忽略，同时保留 >=128k 的最低分档线。
	bFloor := ComputeBudgetWithTiers(1_000_000, []llm.PricingTier{
		{AboveTokens: 32_000, Input: 2, Output: 6},
		{AboveTokens: 128_000, Input: 4, Output: 12},
	})
	if bFloor.TriggerThreshold != base128k.TriggerThreshold {
		t.Fatalf("低于 128k 分档应忽略，取不低于 128k 的最低分档线：want=%d got=%d", base128k.TriggerThreshold, bFloor.TriggerThreshold)
	}

	// 3. 仅有低于 128k 分档时不压低常规窗口触发线。
	bLowOnly := ComputeBudgetWithTiers(200_000, []llm.PricingTier{{AboveTokens: 64_000, Input: 2, Output: 6}})
	if bLowOnly.TriggerThreshold != base200k.TriggerThreshold {
		t.Fatalf("仅有 <128k 分档时应保持原窗口触发线：want=%d got=%d", base200k.TriggerThreshold, bLowOnly.TriggerThreshold)
	}
}

func TestIdleCompactionBudgetWithPricingTiers(t *testing.T) {
	base32k := ComputeBudget(32_000)
	if base32k.IdleTriggerThreshold != 19_200 {
		t.Fatalf("32k 无分档空闲水位应保持 19200，got=%d", base32k.IdleTriggerThreshold)
	}

	b200 := ComputeBudgetWithTiers(1_000_000, []llm.PricingTier{
		{AboveTokens: 200_000, Input: 6, Output: 22.5},
	})
	base200k := ComputeBudget(200_000)
	if b200.IdleTriggerThreshold != base200k.IdleTriggerThreshold || b200.IdleTriggerThreshold >= b200.TriggerThreshold {
		t.Fatalf("1M+200k 分档空闲水位应按 200k 75%% 收敛且早于自动压缩：idle=%d auto=%d base200kIdle=%d",
			b200.IdleTriggerThreshold, b200.TriggerThreshold, base200k.IdleTriggerThreshold)
	}
	if ShouldIdleCompact(b200.IdleTriggerThreshold-1, b200) {
		t.Fatal("未达分档空闲水位前不应触发")
	}
	if !ShouldIdleCompact(b200.IdleTriggerThreshold, b200) {
		t.Fatal("跨过分档空闲水位后应触发")
	}

	b272 := ComputeBudgetWithTiers(1_050_000, []llm.PricingTier{
		{AboveTokens: 272_000, Input: 5, Output: 20},
	})
	if b272.IdleTriggerThreshold != 191_712 || b272.IdleTriggerThreshold >= b272.TriggerThreshold {
		t.Fatalf("1.05M+272k 分档空闲水位应为 191712 且早于自动压缩：idle=%d auto=%d", b272.IdleTriggerThreshold, b272.TriggerThreshold)
	}
}

func TestSummaryPromptSystemSectionsAndL2HeadTail2000Runes(t *testing.T) {
	// 验证固定 6 节及三条核心规则。
	for _, want := range []string{
		"## Goal", "## Constraints", "## Progress", "## Decisions", "## Next Steps", "## Important Context",
		"per option", "actual tool results", "corrected facts",
	} {
		if !strings.Contains(SummaryPromptSystem, want) {
			t.Fatalf("SummaryPromptSystem 缺少必备内容 %q", want)
		}
	}
	if strings.Contains(SummaryPromptSystem, "## Open Items") {
		t.Fatal("SummaryPromptSystem 不应再包含旧的 ## Open Items 标题")
	}

	// 验证独立分段总结保留每条工具结果头尾各约 2000 字符。
	headPart := "HEAD_MARKER_" + strings.Repeat("H", 1988)
	midPart := "MIDDLE_OMIT_MARKER_" + strings.Repeat("M", 2000)
	tailPart := strings.Repeat("T", 1988) + "_TAIL_MARKER"
	fullResult := headPart + midPart + tailPart

	var b strings.Builder
	appendMessageSummaryLines(&b, llm.Message{
		Role: llm.RoleUser,
		Content: []llm.Content{{
			Type:      "tool_result",
			ToolUseID: "tr-1",
			Name:      "bash",
			Result:    fullResult,
		}},
	})
	out := b.String()
	if !strings.Contains(out, "HEAD_MARKER_") || !strings.Contains(out, "_TAIL_MARKER") {
		t.Fatalf("L2 工具结果摘要应同时保留头部与尾部约 2000 字符，got len=%d", len(out))
	}
	if strings.Contains(out, "MIDDLE_OMIT_MARKER_") || !strings.Contains(out, "chars omitted") {
		t.Fatalf("L2 工具结果摘要应省略中间段并附省略标记")
	}
}

func TestPickWithholdCandidatesSinceModelAndProgressEvents(t *testing.T) {
	big := strings.Repeat("X", WithholdMinBytes+500)
	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "start"}}},
		{Role: llm.RoleAssistant, Provider: "anthropic", Model: "claude-a", Content: []llm.Content{{Type: "tool_use", ID: "old-big", Name: "read"}}},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "tool_result", ToolUseID: "old-big", Name: "read", Result: big}}},
		{Role: llm.RoleAssistant, Provider: "anthropic", Model: "claude-a", Content: []llm.Content{{Type: "tool_use", ID: "new-big", Name: "read"}}, StopReason: llm.StopToolUse},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "tool_result", ToolUseID: "new-big", Name: "read", Result: big}}},
	}

	// 同模型：仅挑选上次成功接受回复（index 3）之后进来的 new-big，不碰已被接受的 old-big。
	same := PickWithholdCandidatesSinceModel(msgs, "anthropic", "claude-a", nil)
	if len(same) != 1 || same[0] != "new-big" {
		t.Fatalf("同模型应仅挑选上次接受后新进的 new-big，got=%v", same)
	}

	// 换模型：整段 history 的大工具结果（old-big + new-big）都纳入候选。
	switched := PickWithholdCandidatesSinceModel(msgs, "openai", "gpt-small", nil)
	if len(switched) != 2 {
		t.Fatalf("换模型后应把整段大工具结果都纳入候选，got=%v", switched)
	}

	// 验证 L1 失败 -> retrying -> L2 失败 -> fallback_local 进度事件回调。
	now := time.Now()
	hist := make([]llm.Message, 8)
	for i := range hist {
		role := llm.RoleUser
		if i%2 == 1 {
			role = llm.RoleAssistant
		}
		hist[i] = llm.Message{Role: role, Content: []llm.Content{{Type: "text", Text: strings.Repeat("正文 ", 350)}}, Timestamp: now.Add(time.Duration(i) * time.Second).UnixMilli()}
	}
	var stages []ProgressStage
	res, err := Compact(context.Background(), CompactRequest{
		SessionID:     "s-prog",
		WindowTokens:  16_000,
		LastRequestAt: now.Add(-30 * time.Second),
		Now:           now,
		Messages:      hist,
		Summarize: func(context.Context, string, []llm.Message, int) (string, error) {
			return "", errors.New("upstream down")
		},
		OnProgress: func(ev ProgressEvent) {
			stages = append(stages, ev.Stage)
		},
	})
	if err != nil || !res.Compacted || res.Entry.Via != "fallback" {
		t.Fatalf("应降级到本地 fallback，got via=%q err=%v", res.Entry.Via, err)
	}
	if len(stages) < 2 || stages[0] != ProgressRetrying || stages[1] != ProgressFallbackLocal {
		t.Fatalf("期望依次触发 retrying -> fallback_local，got=%v", stages)
	}
}

func TestPruneForCompactionCanonicalArgsDeduplicationAndBoundaries(t *testing.T) {
	tail := []llm.Message{
		// 第一轮调用：含嵌套乱序对象、数组顺序样本、空白参数、null 参数以及错误状态差异样本。
		{Role: llm.RoleAssistant, Content: []llm.Content{
			{Type: "tool_use", ID: "nest-1", Name: "bash", Input: json.RawMessage(`{"z":{"d":4,"c":3},"a":[{"y":2,"x":1}]}`)},
			{Type: "tool_use", ID: "arr-1", Name: "bash", Input: json.RawMessage(`{"items":[1,2]}`)},
			{Type: "tool_use", ID: "blank-1", Name: "bash", Input: json.RawMessage(``)},
			{Type: "tool_use", ID: "null-1", Name: "bash", Input: json.RawMessage(`null`)},
			{Type: "tool_use", ID: "err-ok", Name: "bash", Input: json.RawMessage(`{"b":2,"a":1}`)},
		}},
		{Role: llm.RoleUser, Content: []llm.Content{
			{Type: "tool_result", ToolUseID: "nest-1", Name: "bash", Result: "nested output"},
			{Type: "tool_result", ToolUseID: "arr-1", Name: "bash", Result: "array output"},
			{Type: "tool_result", ToolUseID: "blank-1", Name: "bash", Result: "empty-or-null output"},
			{Type: "tool_result", ToolUseID: "null-1", Name: "bash", Result: "empty-or-null output"},
			{Type: "tool_result", ToolUseID: "err-ok", Name: "bash", Result: "same body", IsError: false},
		}},
		// 第二轮调用：等价乱序嵌套参数与空白参数应合并并清空旧项，数组换序与错误状态变化不得误合并。
		{Role: llm.RoleAssistant, Content: []llm.Content{
			{Type: "tool_use", ID: "nest-2", Name: "bash", Input: json.RawMessage(`{"a":[{"x":1,"y":2}],"z":{"c":3,"d":4}}`)},
			{Type: "tool_use", ID: "arr-2", Name: "bash", Input: json.RawMessage(`{"items":[2,1]}`)},
			{Type: "tool_use", ID: "blank-2", Name: "bash", Input: json.RawMessage("   \n\t ")},
			{Type: "tool_use", ID: "err-fail", Name: "bash", Input: json.RawMessage(`{"a":1,"b":2}`)},
		}},
		{Role: llm.RoleUser, Content: []llm.Content{
			{Type: "tool_result", ToolUseID: "nest-2", Name: "bash", Result: "nested output"},
			{Type: "tool_result", ToolUseID: "arr-2", Name: "bash", Result: "array output"},
			{Type: "tool_result", ToolUseID: "blank-2", Name: "bash", Result: "empty-or-null output"},
			{Type: "tool_result", ToolUseID: "err-fail", Name: "bash", Result: "same body", IsError: true},
		}},
	}

	views, changed := PruneForCompaction(tail, nil, "sess-canonical", nil)
	if !changed {
		t.Fatal("存在等价规范化参数的重复输出时 PruneForCompaction 应报告变更")
	}
	if len(views["nest-1"]) == 0 || !strings.Contains(views["nest-1"][0], "Duplicate") {
		t.Fatalf("嵌套键换序的更早重复调用 nest-1 应被清空，got=%v", views["nest-1"])
	}
	if len(views["nest-2"]) != 0 {
		t.Fatalf("嵌套键换序的最新完整输出 nest-2 应保留，got=%v", views["nest-2"])
	}
	if len(views["blank-1"]) == 0 || !strings.Contains(views["blank-1"][0], "Duplicate") {
		t.Fatalf("纯空白参数等价调用 blank-1 应被清空，got=%v", views["blank-1"])
	}
	if len(views["blank-2"]) != 0 {
		t.Fatalf("纯空白参数最新完整输出 blank-2 应保留，got=%v", views["blank-2"])
	}
	if len(views["null-1"]) != 0 {
		t.Fatalf("null 参数不能与空白参数误合并，null-1 应保留完整输出，got=%v", views["null-1"])
	}
	if len(views["arr-1"]) != 0 || len(views["arr-2"]) != 0 {
		t.Fatalf("数组换序调用不应误合并，got arr-1=%v arr-2=%v", views["arr-1"], views["arr-2"])
	}
	if len(views["err-ok"]) != 0 || len(views["err-fail"]) != 0 {
		t.Fatalf("IsError 状态不同的调用不应误合并，got err-ok=%v err-fail=%v", views["err-ok"], views["err-fail"])
	}
}
