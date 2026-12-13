// nativeui_spec_test.go 验证内聚入 core/agent 根包的 ui_help 工具、诊断存储、开关门控、上下文会话键互通与并发安全。
package agent_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"plume/internal/core/agent"
	toolsext "plume/internal/core/agent/tools/ext"
	"plume/internal/core/llm"
)

type stubNonUITool struct {
	name string
}

func (s *stubNonUITool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{Name: s.name, Description: "stub", InputSchema: map[string]any{"type": "object"}}
}

func (*stubNonUITool) ReadOnly() bool { return true }

func (*stubNonUITool) Execute(_ context.Context, _ *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
	return agent.ToolOutput{Content: "ok"}
}

func TestNativeUIHelpToolEmbeddedDocAndTopics(t *testing.T) {
	tool := agent.NewNativeUIHelpTool()
	if !tool.ReadOnly() || !tool.TopLevelOnly() {
		t.Fatal("ui_help must be ReadOnly and TopLevelOnly")
	}
	meta := tool.Meta()
	if meta.Name != agent.NativeUIHelpToolName || !meta.Builtin || meta.Plugin != "" {
		t.Fatalf("unexpected Meta(): %+v", meta)
	}
	if def := tool.Definition(); def.Name != agent.NativeUIHelpToolName || def.Description == "" {
		t.Fatalf("unexpected Definition(): %+v", def)
	}

	full := tool.Execute(context.Background(), nil, nil)
	if full.IsError || full.Summary != agent.NativeUIHelpToolName {
		t.Fatalf("unexpected execute output: %+v", full)
	}
	if !strings.Contains(full.Content, "4000") || !strings.Contains(full.Content, ":followup[") || !strings.Contains(full.Content, "<Slider") {
		t.Fatalf("full ui_help doc missing expected sections: %q", full.Content)
	}

	cases := []struct {
		topic   string
		must    string
		mustNot string
	}{
		{topic: "layout", must: "## 1. Layout Components", mustNot: "## 2. Display Components"},
		{topic: "display", must: "## 2. Display Components", mustNot: "## 3. Data Components"},
		{topic: "table", must: "## 3. Data Components", mustNot: "## 4. Form"},
		{topic: "forms", must: "## 4. Form & Action Components", mustNot: "## 5. Safe Expressions"},
		{topic: "limits", must: "4000", mustNot: "## 6. Follow-up"},
		{topic: "followup", must: ":followup[", mustNot: "## 1. Layout"},
		{topic: "unknown-topic", must: "## 1. Layout Components"},
		{topic: "all", must: "## 6. Follow-up"},
	}
	for _, tc := range cases {
		got := agent.NativeUIHelpDocForTopic(tc.topic)
		if !strings.Contains(got, tc.must) {
			t.Errorf("topic=%q missing %q in:\n%s", tc.topic, tc.must, got)
		}
		if tc.mustNot != "" && strings.Contains(got, tc.mustNot) {
			t.Errorf("topic=%q should not include %q", tc.topic, tc.mustNot)
		}
	}

	limits := tool.Execute(context.Background(), nil, json.RawMessage(`{"topic":"limits"}`))
	if !strings.Contains(limits.Content, "4000") || !strings.Contains(limits.Content, "500") {
		t.Fatalf("limits topic missing hard limits: %q", limits.Content)
	}

	// 非法 JSON 参数应安全回落全量文档，不报工具错误。
	badInput := tool.Execute(context.Background(), nil, json.RawMessage(`{invalid`))
	if badInput.IsError || !strings.Contains(badInput.Content, "## 1. Layout Components") {
		t.Fatalf("malformed input should fall back to full doc, got %+v", badInput)
	}
}

func TestNativeUIDiagnosticsCap8AndBeforeModelCopyIsolation(t *testing.T) {
	ds := agent.NewNativeUIDiagnostics()
	for i := 0; i < 12; i++ {
		ds.Record("sess-1", fmt.Sprintf("blk-%d", i), fmt.Sprintf("err %d", i))
	}
	if got := ds.PeekCount("sess-1"); got != agent.MaxNativeUIDiagnosticsPerSession {
		t.Fatalf("diagnostic cap = %d, want %d", got, agent.MaxNativeUIDiagnosticsPerSession)
	}
	// 同一块相同错误去重不重复累加。
	ds.Record("sess-1", "blk-11", "err 11")
	if got := ds.PeekCount("sess-1"); got != agent.MaxNativeUIDiagnosticsPerSession {
		t.Fatalf("duplicate diagnostic should be ignored, got %d", got)
	}

	hook := agent.NewNativeUIHook(ds, func() bool { return true })
	if hook.Name != "native-ui" {
		t.Fatalf("hook.Name = %q, want native-ui", hook.Name)
	}

	orig := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "请重画表格"}}},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "好的"}}},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "再补一列"}}},
	}
	ctx := toolsext.WithSessionID(context.Background(), "sess-1")
	out := hook.BeforeModel(ctx, orig)

	// 1. 请求副本在最后一条用户消息末尾附加最近 8 条诊断（blk-4..blk-11），不含已淘汰的 blk-0。
	if len(out[2].Content) != 2 {
		t.Fatalf("expected diagnostics appended to last user message copy, len=%d", len(out[2].Content))
	}
	diagText := out[2].Content[1].Text
	if !strings.Contains(diagText, "<native-ui-diagnostics>") ||
		!strings.Contains(diagText, "</native-ui-diagnostics>") ||
		!strings.Contains(diagText, "[blk-11] err 11") ||
		!strings.Contains(diagText, "[blk-4] err 4") ||
		strings.Contains(diagText, "blk-0") {
		t.Fatalf("unexpected diagnostic payload:\n%s", diagText)
	}
	// 2. 原历史转录切片与 Content 切片必须 100% 未被修改。
	if len(orig[2].Content) != 1 || orig[2].Content[0].Text != "再补一列" {
		t.Fatalf("original transcript history was mutated! %+v", orig[2].Content)
	}
	if len(orig[0].Content) != 1 {
		t.Fatalf("earlier user message was unexpectedly mutated! len=%d", len(orig[0].Content))
	}
	// 3. 消费后清空，避免下轮重复附加。
	if got := ds.PeekCount("sess-1"); got != 0 {
		t.Fatalf("diagnostics should be drained after BeforeModel, remaining=%d", got)
	}

	// 4. 静态提示词仅注入顶层会话，子会话跳过。
	secs := hook.PromptHook.StaticPromptSections(agent.PromptHookContext{IsChild: false})
	if len(secs) != 1 || secs[0].ID != agent.NativeUIPromptSectionID {
		t.Fatalf("unexpected top-level static prompt sections: %+v", secs)
	}
	if dyn := hook.PromptHook.DynamicPromptSections(agent.PromptHookContext{IsChild: false}); len(dyn) != 0 {
		t.Fatalf("expected 0 dynamic prompt sections, got %d", len(dyn))
	}
	if childSecs := hook.PromptHook.StaticPromptSections(agent.PromptHookContext{IsChild: true}); len(childSecs) != 0 {
		t.Fatalf("expected 0 prompt sections for child session, got %d", len(childSecs))
	}
}

func TestNativeUIDisabledGatingAndChildSessionFilter(t *testing.T) {
	var enabled atomic.Bool
	enabled.Store(false)

	diags := agent.NewNativeUIDiagnostics()
	diags.Record("top-1", "blk-1", "bad schema")

	hook := agent.NewNativeUIHook(diags, enabled.Load)
	orig := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hello"}}},
	}
	ctx := agent.WithSessionID(context.Background(), "top-1")

	// 关闭时：不注入静态提示词，不消费也不注入诊断。
	if secs := hook.PromptHook.StaticPromptSections(agent.PromptHookContext{IsChild: false}); len(secs) != 0 {
		t.Fatalf("disabled hook must emit 0 prompt sections, got %d", len(secs))
	}
	got := hook.BeforeModel(ctx, orig)
	if len(got[0].Content) != 1 {
		t.Fatalf("disabled hook must not inject diagnostics, got len=%d", len(got[0].Content))
	}
	if count := diags.PeekCount("top-1"); count != 1 {
		t.Fatalf("disabled hook must not drain diagnostics, remaining=%d", count)
	}

	// 过滤器：关闭时隐藏 ui_help，但其他工具始终放行。
	filter := agent.NativeUISessionToolFilter(enabled.Load, func(sid string) bool {
		return sid == "top-1"
	})
	uiTool := agent.NewNativeUIHelpTool()
	otherTool := &stubNonUITool{name: "read"}

	if filter("top-1", uiTool) {
		t.Fatal("filter must hide ui_help when disabled")
	}
	if !filter("top-1", otherTool) || !filter("child-1", otherTool) {
		t.Fatal("filter must allow non-ui_help tools regardless of enabled or top-level")
	}

	// 重新启用后：顶层会话恢复提示词、工具可见与诊断消费；子会话依然隐藏。
	enabled.Store(true)
	if !filter("top-1", uiTool) {
		t.Fatal("filter must allow ui_help for enabled top-level session")
	}
	if filter("child-1", uiTool) {
		t.Fatal("filter must hide ui_help for child session even when enabled")
	}

	reg := agent.NewRegistry()
	reg.RegisterTool(uiTool)
	reg.RegisterTool(otherTool)
	if defs := reg.DefinitionsForSession("top-1", true, filter); len(defs) != 2 {
		t.Fatalf("top-level enabled session should see both tools, got %d", len(defs))
	}
	if defs := reg.DefinitionsForSession("child-1", false, filter); len(defs) != 1 || defs[0].Name != "read" {
		t.Fatalf("child session should only see read, got %+v", defs)
	}

	if secs := hook.PromptHook.StaticPromptSections(agent.PromptHookContext{IsChild: false}); len(secs) != 1 {
		t.Fatalf("re-enabled hook should emit 1 prompt section, got %d", len(secs))
	}
	injected := hook.BeforeModel(ctx, orig)
	if len(injected[0].Content) != 2 || !strings.Contains(injected[0].Content[1].Text, "bad schema") {
		t.Fatalf("re-enabled hook should inject pending diagnostics, got %+v", injected[0].Content)
	}
	if count := diags.PeekCount("top-1"); count != 0 {
		t.Fatalf("diagnostics should be drained after re-enabled BeforeModel, remaining=%d", count)
	}
}

func TestSessionIDContextInteropBetweenAgentAndToolsExt(t *testing.T) {
	if got := agent.SessionIDFromContext(nil); got != "" {
		t.Fatalf("nil context should return empty session ID, got %q", got)
	}
	ctxFromExt := toolsext.WithSessionID(nil, "  sess-ext  ")
	if got := agent.SessionIDFromContext(ctxFromExt); got != "sess-ext" {
		t.Fatalf("agent.SessionIDFromContext(toolsext.WithSessionID) = %q, want sess-ext", got)
	}

	ctxFromAgent := agent.WithSessionID(nil, "  sess-agent  ")
	if got := toolsext.SessionIDFromContext(ctxFromAgent); got != "sess-agent" {
		t.Fatalf("toolsext.SessionIDFromContext(agent.WithSessionID) = %q, want sess-agent", got)
	}
}

func TestNativeUIDiagnosticsClearAndAppendEdgeCases(t *testing.T) {
	ds := agent.NewNativeUIDiagnostics()
	ds.Record("s1", "b1", "err1")
	ds.Record("s2", "b2", "err2")
	ds.Record("", "b3", "ignored")
	ds.Record("s1", "b3", "   ")

	if ds.PeekCount("s1") != 1 || ds.PeekCount("s2") != 1 {
		t.Fatalf("unexpected counts s1=%d s2=%d", ds.PeekCount("s1"), ds.PeekCount("s2"))
	}

	// Clear 应同时清空该会话的去重记录，且不影响其他会话。
	ds.Clear("s1")
	if ds.PeekCount("s1") != 0 || ds.PeekCount("s2") != 1 {
		t.Fatalf("Clear(s1) affected wrong state: s1=%d s2=%d", ds.PeekCount("s1"), ds.PeekCount("s2"))
	}
	ds.Record("s1", "b1", "err1")
	if ds.PeekCount("s1") != 1 {
		t.Fatalf("after Clear(s1), same block+message should be recordable again, got %d", ds.PeekCount("s1"))
	}

	ds.ClearAll()
	if ds.PeekCount("s1") != 0 || ds.PeekCount("s2") != 0 {
		t.Fatalf("ClearAll should wipe all sessions, got s1=%d s2=%d", ds.PeekCount("s1"), ds.PeekCount("s2"))
	}
	ds.Record("s2", "b2", "err2")
	if ds.PeekCount("s2") != 1 {
		t.Fatalf("after ClearAll, same block+message should be recordable again, got %d", ds.PeekCount("s2"))
	}

	// AppendNativeUIDiagnosticsToCopy 边界：无用户消息时不改动；无 BlockKey 时不输出方括号前缀；超 8 条截断最新 8 条。
	noUser := []llm.Message{{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "hi"}}}}
	if res := agent.AppendNativeUIDiagnosticsToCopy(noUser, []agent.NativeUIDiagnosticItem{{Message: "x"}}); len(res[0].Content) != 1 {
		t.Fatalf("history without user message should stay untouched: %+v", res)
	}

	many := make([]agent.NativeUIDiagnosticItem, 10)
	for i := range many {
		many[i] = agent.NativeUIDiagnosticItem{Message: fmt.Sprintf("plain-%d", i)}
	}
	hist := []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "go"}}}}
	out := agent.AppendNativeUIDiagnosticsToCopy(hist, many)
	if len(hist[0].Content) != 1 {
		t.Fatal("input history must not be mutated")
	}
	note := out[0].Content[1].Text
	if strings.Contains(note, "plain-0") || !strings.Contains(note, "- plain-9\n") || strings.Contains(note, "[]") {
		t.Fatalf("unexpected formatted diagnostics:\n%s", note)
	}
}

func TestNativeUIDiagnosticsConcurrentRace(t *testing.T) {
	ds := agent.NewNativeUIDiagnostics()
	hook := agent.NewNativeUIHook(ds, nil)

	const workers = 8
	const iters = 64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sid := fmt.Sprintf("sess-%d", id%3)
			ctx := agent.WithSessionID(context.Background(), sid)
			base := []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "msg"}}}}
			for i := 0; i < iters; i++ {
				ds.Record(sid, fmt.Sprintf("b-%d-%d", id, i%5), fmt.Sprintf("err-%d", i))
				_ = ds.PeekCount(sid)
				out := hook.BeforeModel(ctx, base)
				if len(base[0].Content) != 1 {
					t.Errorf("base history mutated concurrently")
				}
				if len(out) != 1 {
					t.Errorf("unexpected output history length %d", len(out))
				}
				switch i % 11 {
				case 0:
					ds.Clear(sid)
				case 5:
					_ = ds.TakeForModel(sid)
				case 10:
					ds.ClearAll()
				}
			}
		}(w)
	}
	wg.Wait()
}
