// nativeui_tool.go 定义嵌入式 ui_help 语法手册、核心常量与仅顶层会话可见的只读工具。
package agent

import (
	"context"
	_ "embed"
	"encoding/json"
	"strings"

	"plume/internal/core/agent/prompt"
	"plume/internal/core/llm"
)

const (
	// NativeUIHelpToolName 为向模型按需返回 ```ui 语法手册的只读工具名。
	NativeUIHelpToolName = "ui_help"
	// MaxNativeUIDiagnosticsPerSession 限制单会话下轮附带给模型的原生界面块诊断上限。
	MaxNativeUIDiagnosticsPerSession = 8
)

//go:embed ui_help_doc.md
var embeddedNativeUIHelpDoc string

var (
	_ Tool                 = (*NativeUIHelpTool)(nil)
	_ ToolMetadataProvider = (*NativeUIHelpTool)(nil)
	_ TopLevelOnlyTool     = (*NativeUIHelpTool)(nil)
)

// NativeUIHelpTool 按需返回 Plume ```ui 22 类原生组件语法、硬门限与 :followup 规范文档（仅顶层会话可见、只读）。
type NativeUIHelpTool struct{}

// NewNativeUIHelpTool 构造 ui_help 原生只读工具实例。
func NewNativeUIHelpTool() *NativeUIHelpTool { return &NativeUIHelpTool{} }

// TopLevelOnly 声明 ui_help 仅在顶层会话暴露，子智能体与侧聊会话隐藏。
func (*NativeUIHelpTool) TopLevelOnly() bool { return true }

// ReadOnly 声明 ui_help 为纯只读工具。
func (*NativeUIHelpTool) ReadOnly() bool { return true }

// Meta 返回确定性工具排序与内置归属元数据。
func (*NativeUIHelpTool) Meta() prompt.ToolMeta {
	return prompt.ToolMeta{
		Name:    NativeUIHelpToolName,
		Builtin: true,
	}
}

// Definition 返回 ui_help 的 JSON Schema 工具声明。
func (*NativeUIHelpTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        NativeUIHelpToolName,
		Description: "Return the syntax reference, 22 native component schemas, safety limits, and :followup[...] rules for Plume ```ui interactive blocks.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"topic": map[string]any{
					"type":        "string",
					"description": "Optional section filter: all, layout, display, data, forms, limits, followup.",
					"enum":        []string{"all", "layout", "display", "data", "forms", "limits", "followup"},
				},
			},
		},
	}
}

type nativeUIHelpInput struct {
	Topic string `json:"topic,omitempty"`
}

// Execute 返回嵌入式 ```ui 语法手册（支持按 topic 截取对应章节）。
func (*NativeUIHelpTool) Execute(_ context.Context, _ *ToolContext, input json.RawMessage) ToolOutput {
	var in nativeUIHelpInput
	if len(input) > 0 {
		// 非法或空 topic 参数安全回落到全量文档，避免阻断模型查阅语法。
		_ = json.Unmarshal(input, &in)
	}
	content := NativeUIHelpDocForTopic(in.Topic)
	return ToolOutput{
		Content: content,
		Summary: NativeUIHelpToolName,
	}
}

// NativeUIHelpDocForTopic 返回全量或指定主题的嵌入式 ```ui 语法文档。
func NativeUIHelpDocForTopic(topic string) string {
	t := strings.ToLower(strings.TrimSpace(topic))
	if t == "" || t == "all" {
		return embeddedNativeUIHelpDoc
	}
	headingPrefix := ""
	switch t {
	case "layout":
		headingPrefix = "## 1."
	case "display":
		headingPrefix = "## 2."
	case "data", "table", "chart":
		headingPrefix = "## 3."
	case "forms", "form", "button":
		headingPrefix = "## 4."
	case "limits", "limit", "safety":
		headingPrefix = "## 5."
	case "followup":
		headingPrefix = "## 6."
	default:
		return embeddedNativeUIHelpDoc
	}
	idx := strings.Index(embeddedNativeUIHelpDoc, headingPrefix)
	if idx < 0 {
		return embeddedNativeUIHelpDoc
	}
	rest := embeddedNativeUIHelpDoc[idx:]
	if next := strings.Index(rest[len(headingPrefix):], "\n## "); next >= 0 {
		return strings.TrimSpace(rest[:len(headingPrefix)+next])
	}
	return strings.TrimSpace(rest)
}
