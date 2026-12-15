package llm

import (
	"strings"
	"testing"
)

func TestWireToolNameCodec(t *testing.T) {
	var empty *ToolNameCodec
	for _, name := range []string{"x", "read", "mcp__A-Z_09__query", strings.Repeat("a", 64)} {
		if !IsValidWireToolName(name) || empty.Encode(name) != name {
			t.Errorf("合法工具名应原样保留 %q", name)
		}
	}
	if MaxWireToolNameLen != 64 || IsValidWireToolName("") || empty.Encode("") != "" || empty.Decode("unknown") != "unknown" {
		t.Fatal("长度上限、空名或 nil 编解码器行为异常")
	}
	for _, tc := range []struct{ name, wire string }{
		{"plume.browser/browser_act", "plume_browser__browser_act_dc7d5aa8"},
		{"foo/中.  :值", "foo_________da6ed7e6"},
		{strings.Repeat("x", 65), strings.Repeat("x", 55) + "_9537c5fd"},
	} {
		codec := NewToolNameCodecFromNames([]string{"", tc.name, tc.name})
		if IsValidWireToolName(tc.name) || !IsValidWireToolName(tc.wire) {
			t.Errorf("工具名校验异常 %q -> %q", tc.name, tc.wire)
		}
		for _, c := range []*ToolNameCodec{nil, NewToolNameCodec(nil, nil), codec} {
			if got := c.Encode(tc.name); got != tc.wire {
				t.Errorf("Encode(%q) = %q，期望 %q", tc.name, got, tc.wire)
			}
		}
		if codec.Decode(tc.wire) != tc.name || codec.Decode("unknown") != "unknown" {
			t.Errorf("反向映射异常 %q", tc.wire)
		}
	}
}

func TestWireToolNameReservesHistoryAndRetriesCollisions(t *testing.T) {
	const canonical = "plume.browser/browser_act"
	const first = "plume_browser__browser_act_dc7d5aa8"
	const second = "plume_browser__browser_act_0a1bb3c5"
	const third = "plume_browser__browser_act_6b412be5"
	tools := []ToolDefinition{{Name: canonical}, {Name: first}}
	history := []Message{
		{Role: RoleUser, Content: []Content{{Type: "tool_use", Name: third}}},
		{Role: RoleAssistant, Content: []Content{
			{Type: "text", Name: third},
			{Type: "tool_use", Name: second},
			{Type: "tool_use", Name: canonical},
			{Type: "tool_use", Name: "plume.subagents/task"},
		}},
	}
	codec := NewToolNameCodec(tools, history)
	for name, wire := range map[string]string{
		first: first, second: second, canonical: third,
		"plume.subagents/task": "plume_subagents__task_516af4dc",
	} {
		if codec.Encode(name) != wire || codec.Decode(wire) != name {
			t.Errorf("映射应为 %q <-> %q，实际编码 %q，解码 %q", name, wire, codec.Encode(name), codec.Decode(wire))
		}
	}
}
