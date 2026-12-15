// templates.go 承载内嵌英文系统提示词模板、内置 Persona 预设及 PlanModePrompt 拼装辅助。
package prompt

import (
	_ "embed"
	"fmt"
	"path/filepath"
	"strings"
)

//go:embed templates/general_identity.md
var rawGeneralIdentity string

//go:embed templates/general_guidelines.md
var rawGeneralGuidelines string

//go:embed templates/coding_identity.md
var rawCodingIdentity string

//go:embed templates/coding_guidelines.md
var rawCodingGuidelinesExtra string

//go:embed templates/fixed_guidelines.md
var rawFixedGuidelines string

//go:embed templates/markdown.md
var rawMarkdown string

//go:embed templates/boundaries.md
var rawBoundaries string

//go:embed templates/plan_mode.md
var rawPlanMode string

// Persona 表示可编辑的身份与做事准则，排版、边界与权限由系统统一追加。
type Persona struct {
	Identity   string `json:"identity"`
	Guidelines string `json:"guidelines"`
}

// BuiltinIDs 按设置页展示顺序列出内置预设 ID。
var BuiltinIDs = []string{"general", "coding"}

// BuiltinPersona 返回指定内置预设（"general" 或 "coding"）的不可变原文副本。
func BuiltinPersona(id string) (Persona, bool) {
	switch id {
	case "general":
		return Persona{
			Identity:   strings.TrimSpace(rawGeneralIdentity),
			Guidelines: strings.TrimSpace(rawGeneralGuidelines),
		}, true
	case "coding":
		g := strings.TrimSpace(rawGeneralGuidelines)
		extra := strings.TrimSpace(rawCodingGuidelinesExtra)
		return Persona{
			Identity:   strings.TrimSpace(rawCodingIdentity),
			Guidelines: g + "\n" + extra,
		}, true
	default:
		return Persona{}, false
	}
}

func fixedGuidelineLines() []string {
	return nonEmptyLines(rawFixedGuidelines)
}

func boundaryLines() []string {
	return nonEmptyLines(rawBoundaries)
}

// PlanModePrompt 返回内嵌的计划模式系统提示词模板（若传入 plansDir 则附带计划文件落盘目录说明）。
func PlanModePrompt(plansDir string) string {
	base := strings.TrimSpace(rawPlanMode)
	if dir := strings.TrimSpace(plansDir); dir != "" {
		dir = strings.ReplaceAll(filepath.ToSlash(dir), "\\", "/")
		return base + fmt.Sprintf("\nSubmitted plans are saved under `%s`.", dir)
	}
	return base
}

func nonEmptyLines(raw string) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			out = append(out, t)
		}
	}
	return out
}
