// tool.go 实现注册到 agent.Registry 的 skin_studio_theme 工具，支持 AI 浏览、设计与切换皮肤。
package skinstudio

import (
	"context"
	"encoding/json"
	"strings"

	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/llm"
)

// ToolName 是换肤工坊对外暴露给模型的标准工具名（对齐旧版 plume.skin-studio）。
const ToolName = "skin_studio_theme"

// ThemeTool 实现 agent.Tool 接口，通过 Store 执行 list/apply/save/remove/reset。
type ThemeTool struct {
	store *Store
}

// NewThemeTool 创建绑定到指定 Store 的 skin_studio_theme 工具实例。
func NewThemeTool(store *Store) *ThemeTool {
	return &ThemeTool{store: store}
}

// RegisterTool 将 skin_studio_theme 工具注册到 agent.Registry。
func RegisterTool(reg *agent.Registry, store *Store) {
	if reg == nil || store == nil {
		return
	}
	reg.RegisterTool(NewThemeTool(store))
}

func (t *ThemeTool) ReadOnly() bool { return false }

// Meta 声明 skin_studio_theme 为无类别内置工具，在确定性工具排序中排在内置读写工具之后。
func (t *ThemeTool) Meta() prompt.ToolMeta {
	return prompt.ToolMeta{Name: ToolName, Plugin: "plume.skin-studio", Builtin: true}
}

func (t *ThemeTool) Definition() llm.ToolDefinition {
	colorProps := make(map[string]any, len(ColorKeys))
	for _, key := range ColorKeys {
		colorProps[key] = map[string]any{
			"type":    "string",
			"pattern": "^#[0-9a-fA-F]{6}$",
		}
	}
	tokenProps := make(map[string]any, len(StudioSkinTokens))
	for _, key := range StudioSkinTokens {
		tokenProps[key] = map[string]any{"type": "string"}
	}
	schemaObj := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{
				"type": "string",
				"enum": []string{"list", "apply", "save", "remove", "reset"},
			},
			"id": map[string]any{
				"type":        "string",
				"description": "An id returned by list, for apply or remove.",
			},
			"name": map[string]any{
				"type":        "string",
				"description": "Name for the new skin, in the user's language; at most 80 characters.",
			},
			"base": map[string]any{
				"type": "string",
				"enum": []string{"light", "dark"},
			},
			"colors": map[string]any{
				"type":                 "object",
				"properties":           colorProps,
				"required":             ColorKeys,
				"additionalProperties": false,
			},
			"tokens": map[string]any{
				"type":                 "object",
				"description":          "Optional fine-grained Plume SkinToken overrides applied on top of colors (excludes root-image; use backdrop for gradients).",
				"properties":           tokenProps,
				"additionalProperties": false,
			},
			"backdrop": map[string]any{
				"type":        "object",
				"description": "Optional gradient behind the window frame and docked sidebar.",
				"properties": map[string]any{
					"from": map[string]any{"type": "string", "pattern": "^#[0-9a-fA-F]{6}$"},
					"to":   map[string]any{"type": "string", "pattern": "^#[0-9a-fA-F]{6}$"},
				},
				"required":             []string{"from", "to"},
				"additionalProperties": false,
			},
			"markdown": map[string]any{
				"type":        "object",
				"description": "Optional recommended reading typography suggestion (only applied if the user enables follow-skin or selects it).",
				"properties": map[string]any{
					"preset":        map[string]any{"type": "string", "enum": []string{"airy", "codex", "minimal", "compact"}},
					"inlineStyle":   map[string]any{"type": "string", "enum": []string{"none", "tint", "pill", "outline"}},
					"inlineTintPct": map[string]any{"type": "integer", "minimum": 0, "maximum": 14},
					"codeStyle":     map[string]any{"type": "string", "enum": []string{"card", "floating", "borderless", "terminal"}},
					"lineHeightPct": map[string]any{"type": "integer", "minimum": 145, "maximum": 195},
				},
				"required":             []string{"preset"},
				"additionalProperties": false,
			},
		},
		"required":             []string{"action"},
		"additionalProperties": false,
	}
	desc := "Design and manage Plume color skins. " +
		"list returns all built-in and saved skins and activeId. " +
		"apply with id switches to an existing skin; apply with name, base and colors saves a new skin and applies it immediately. " +
		"save with name, base and colors only adds to the library; save with only name copies the active Studio skin. " +
		"remove deletes a custom skin by id (ask the user first); reset releases the Studio skin and returns to the user's own appearance. " +
		"The system/light/dark theme is the user's app setting, chosen in the Studio panel or Settings; this tool cannot change it. " +
		"Never edit app settings or CSS to change skins. " +
		"A skin contains these 12 base color roles: " + strings.Join(ColorKeys, ", ") + ". " +
		"Provide all 12 colors as #RRGGBB. base is light or dark and sets the application mode. " +
		"Primary and secondary text must have contrast >=4.5:1 and tertiary text >=3:1 against all six bg surfaces. " +
		"Keep accent readable on its dim background. " +
		"Optionally add tokens { ... } to override fine-grained Plume SkinToken values on top of the 12 colors " +
		"(surfaces like card/input/float/card-hover/elevated/window-tint, borders like line-soft/line-float, status colors, code/inline-code tokens including inline-code-ring and code-size/code-line-height/code-tracking, radii; root-image is rejected—use backdrop instead). " +
		"When setting code-bg/code-fg or inline-code-bg/inline-code-fg, keep composited contrast >=4.5:1 against bgMain/code-bg; on warm or tinted canvases derive inline-code-bg from var(--plume-ink) at subtle opacity (around 4%-6% light, 6%-8% dark) instead of muddy cold gray. " +
		"Optionally add markdown { preset, inlineStyle?, inlineTintPct?, codeStyle?, lineHeightPct? } to suggest matching reading typography (presets: airy, codex, minimal, compact; applied only when the user opts in). " +
		"Optionally add backdrop { from, to } to paint the window frame with a diagonal gradient from one #RRGGBB to another; text must meet the same contrast against from and to. " +
		"Skins are local data, not executable code."

	return llm.ToolDefinition{
		Name:        ToolName,
		Description: desc,
		InputSchema: schemaObj,
	}
}

func (t *ThemeTool) Execute(ctx context.Context, _ *agent.ToolContext, input json.RawMessage) agent.ToolOutput {
	if ctx != nil && ctx.Err() != nil {
		return agent.ToolOutput{Content: ctx.Err().Error(), IsError: true, Status: "stopped"}
	}
	var args map[string]any
	if err := json.Unmarshal(input, &args); err != nil || args == nil {
		return agent.ToolOutput{Content: "Invalid JSON arguments.", IsError: true}
	}
	action, _ := args["action"].(string)

	var (
		view View
		err  error
	)
	switch action {
	case "list":
		view, err = t.store.View()
	case "reset":
		view, err = t.store.Apply(nil)
	case "apply":
		_, hasID := args["id"]
		hasSkinFields := hasAnyKey(args, "colors", "name", "base", "tokens", "backdrop", "markdown")
		if hasID && hasSkinFields {
			return agent.ToolOutput{
				Content: "Use either id or name/base/colors/tokens/backdrop/markdown, not both.",
				IsError: true,
			}
		}
		if id, ok := args["id"].(string); ok {
			view, err = t.store.Apply(&id)
		} else {
			skin, parseErr := ParseSkinMap(args)
			if parseErr != nil {
				err = parseErr
			} else {
				view, err = t.store.Save(skin, true)
			}
		}
	case "save":
		if _, hasColors := args["colors"]; !hasColors {
			name, _ := args["name"].(string)
			view, err = t.store.SaveCurrent(name, false)
		} else {
			skin, parseErr := ParseSkinMap(args)
			if parseErr != nil {
				err = parseErr
			} else {
				view, err = t.store.Save(skin, false)
			}
		}
	case "remove":
		id, ok := args["id"].(string)
		if !ok || strings.TrimSpace(id) == "" {
			return agent.ToolOutput{Content: "remove requires id.", IsError: true}
		}
		view, err = t.store.Remove(id)
	default:
		return agent.ToolOutput{Content: "Unknown action. Use list, apply, save, remove or reset.", IsError: true}
	}

	if err != nil {
		if code := ErrorCodeOf(err); code != "" {
			return agent.ToolOutput{Content: EnglishErrorText(code), IsError: true}
		}
		return agent.ToolOutput{Content: err.Error(), IsError: true}
	}
	payload, marshalErr := json.Marshal(view)
	if marshalErr != nil {
		return agent.ToolOutput{Content: marshalErr.Error(), IsError: true}
	}
	return agent.ToolOutput{Content: string(payload)}
}

func hasAnyKey(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}
