// roles.go 定义 8 种内置子智能体角色（强制只读角色收紧）、Markdown/Frontmatter 解析、
// 不可信工作区覆盖防提权合并，以及自定义角色/模型选择的数据结构。
package subagents

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// RoleSource 标识子智能体角色定义的来源优先级（workspace > user > builtin）。
type RoleSource string

const (
	// RoleSourceBuiltin 表示随插件内置的 8 种基础子智能体角色。
	RoleSourceBuiltin RoleSource = "builtin"
	// RoleSourceUser 表示通过设置页持久化到插件 KV 的用户自定义角色。
	RoleSourceUser RoleSource = "user"
	// RoleSourceWorkspace 表示从当前工作区 .plume/agents/*.md 加载的项目级角色。
	RoleSourceWorkspace RoleSource = "workspace"
)

// RoleSpec 描述单个子智能体角色的身份、展示样式、工具权限边界、模型/思考默认配置与可选结构化输出约束。
type RoleSpec struct {
	Name            string          `json:"name"`
	Label           string          `json:"label"`
	LabelZH         string          `json:"labelZh,omitempty"`
	Description     string          `json:"description"`
	DescriptionZH   string          `json:"descriptionZh,omitempty"`
	Color           string          `json:"color"`
	Avatar          string          `json:"avatar,omitempty"`
	Tag             string          `json:"tag"`
	AllTools        bool            `json:"allTools,omitempty"`
	Tools           []string        `json:"tools,omitempty"`
	DisallowedTools []string        `json:"disallowedTools,omitempty"`
	ReadOnly        bool            `json:"readOnly,omitempty"`
	Model           string          `json:"model,omitempty"`
	Thinking        string          `json:"thinking,omitempty"`
	CheckpointTurns int             `json:"checkpointTurns,omitempty"`
	OutputSchema    json.RawMessage `json:"outputSchema,omitempty"`
	YieldMode       YieldMode       `json:"yieldMode,omitempty"`
	Prompt          string          `json:"prompt"`
	Source          RoleSource      `json:"source"`
	SourcePath      string          `json:"sourcePath,omitempty"`

	hasToolsField      bool
	hasReadOnlyField   bool
	hasDisallowedField bool
	hasOutputField     bool
}

// EffectiveCheckpointTurns 返回经 ClampTurnSteps 规范化后的单段步数上限（默认 60，硬顶限 200）。
func (r RoleSpec) EffectiveCheckpointTurns() int { return ClampTurnSteps(r.CheckpointTurns) }

// EffectiveYieldMode 返回规范化后的 yield 校验收尾策略（缺省为 permissive）。
func (r RoleSpec) EffectiveYieldMode() YieldMode {
	if r.YieldMode == YieldStrict {
		return YieldStrict
	}
	return YieldPermissive
}

// HasOutputSchema 报告该角色是否声明了非空结构化输出 JSON Schema。
func (r RoleSpec) HasOutputSchema() bool { return len(strings.TrimSpace(string(r.OutputSchema))) > 0 }

// Clone 返回 RoleSpec 的深拷贝副本，避免调用方修改切片或 Schema 缓冲影响内部缓存。
func (r RoleSpec) Clone() RoleSpec {
	cp := r
	cp.Tools = slices.Clone(r.Tools)
	cp.DisallowedTools = slices.Clone(r.DisallowedTools)
	if len(r.OutputSchema) > 0 {
		cp.OutputSchema = append(json.RawMessage(nil), r.OutputSchema...)
	}
	return cp
}

// RoleDraft 表示在设置页新建或编辑自定义子智能体角色时的表单草稿。
type RoleDraft struct {
	Name            string          `json:"name"`
	Label           string          `json:"label,omitempty"`
	Description     string          `json:"description"`
	Color           string          `json:"color,omitempty"`
	Avatar          string          `json:"avatar,omitempty"`
	Tag             string          `json:"tag,omitempty"`
	AllTools        bool            `json:"allTools,omitempty"`
	Tools           []string        `json:"tools,omitempty"`
	DisallowedTools []string        `json:"disallowedTools,omitempty"`
	ReadOnly        bool            `json:"readOnly,omitempty"`
	Model           string          `json:"model,omitempty"`
	Thinking        string          `json:"thinking,omitempty"`
	CheckpointTurns int             `json:"checkpointTurns,omitempty"`
	OutputSchema    json.RawMessage `json:"outputSchema,omitempty"`
	YieldMode       YieldMode       `json:"yieldMode,omitempty"`
	Prompt          string          `json:"prompt"`
}

// AgentChoice 记录用户在设置页为某个角色配置的模型与思考深度覆写。
type AgentChoice struct {
	Agent    string `json:"agent"`
	Model    string `json:"model,omitempty"`
	Thinking string `json:"thinking,omitempty"`
}

// CustomRoleRecord 表示保存在插件 KV 中的用户级自定义角色持久化记录。
type CustomRoleRecord struct {
	Name            string          `json:"name"`
	Label           string          `json:"label,omitempty"`
	Description     string          `json:"description,omitempty"`
	Color           string          `json:"color,omitempty"`
	Avatar          string          `json:"avatar,omitempty"`
	Tag             string          `json:"tag,omitempty"`
	AllTools        bool            `json:"allTools,omitempty"`
	Tools           []string        `json:"tools,omitempty"`
	DisallowedTools []string        `json:"disallowedTools,omitempty"`
	ReadOnly        bool            `json:"readOnly,omitempty"`
	Model           string          `json:"model,omitempty"`
	Thinking        string          `json:"thinking,omitempty"`
	CheckpointTurns int             `json:"checkpointTurns,omitempty"`
	OutputSchema    json.RawMessage `json:"outputSchema,omitempty"`
	YieldMode       YieldMode       `json:"yieldMode,omitempty"`
	Prompt          string          `json:"prompt"`
	UpdatedAt       int64           `json:"updatedAt,omitempty"`
}

func (c CustomRoleRecord) toRoleSpec() RoleSpec {
	spec := RoleSpec{
		Name:               normalizeRoleName(c.Name),
		Label:              strings.TrimSpace(c.Label),
		Description:        strings.TrimSpace(c.Description),
		Color:              strings.TrimSpace(c.Color),
		Avatar:             strings.TrimSpace(c.Avatar),
		Tag:                strings.TrimSpace(c.Tag),
		AllTools:           c.AllTools,
		Tools:              slices.Clone(c.Tools),
		DisallowedTools:    slices.Clone(c.DisallowedTools),
		ReadOnly:           c.ReadOnly,
		Model:              strings.TrimSpace(c.Model),
		Thinking:           normalizeThinking(c.Thinking),
		CheckpointTurns:    c.CheckpointTurns,
		YieldMode:          c.YieldMode,
		Prompt:             strings.TrimSpace(c.Prompt),
		Source:             RoleSourceUser,
		hasToolsField:      c.AllTools || len(c.Tools) > 0,
		hasReadOnlyField:   true,
		hasDisallowedField: len(c.DisallowedTools) > 0,
		hasOutputField:     len(strings.TrimSpace(string(c.OutputSchema))) > 0,
	}
	if len(c.OutputSchema) > 0 {
		spec.OutputSchema = append(json.RawMessage(nil), c.OutputSchema...)
	}
	if spec.YieldMode == "" {
		spec.YieldMode = YieldPermissive
	}
	finalizeRoleDefaults(&spec)
	return spec
}

var (
	exploreOutputSchema = json.RawMessage(`{"type":"object","required":["summary","files"],"properties":{` +
		`"summary":{"type":"string","description":"The conclusion, in two or three sentences. Written for the agent that dispatched you."},` +
		`"files":{"type":"array","description":"The files that answer the question. Leave empty only if there genuinely are none.",` +
		`"items":{"type":"object","required":["path","why"],"properties":{` +
		`"path":{"type":"string","description":"Project-relative path, optionally with a ` + "`:12-34`" + ` line range."},` +
		`"why":{"type":"string","description":"What is in this file that matters here."}}}},` +
		`"architecture":{"type":"string","description":"How these pieces connect, when that is part of the answer."},` +
		`"report":{"type":"string","description":"The full deliverable, when the task asked for a report, a table or a list — written out at the depth asked for. Omit for a quick lookup."}}}`)

	reviewOutputSchema = json.RawMessage(`{"type":"object","required":["summary","findings"],"properties":{` +
		`"summary":{"type":"string","description":"What you looked at and what you concluded, in two or three sentences."},` +
		`"findings":{"type":"array","description":"One entry per concrete defect. Empty when you found none — say so in summary rather than inventing one.",` +
		`"items":{"type":"object","required":["file","problem","failure"],"properties":{` +
		`"file":{"type":"string","description":"Path with line, as src/auth.ts:42."},` +
		`"severity":{"type":"string","enum":["high","medium","low"],"description":"How much it matters."},` +
		`"problem":{"type":"string","description":"What is wrong, in one sentence."},` +
		`"failure":{"type":"string","description":"Concrete inputs or state that make it go wrong. Not a restatement of the problem."}}}}}}`)

	verifyOutputSchema = json.RawMessage(`{"type":"object","required":["passed","summary","failures"],"properties":{` +
		`"passed":{"type":"boolean","description":"Whether the verification succeeded."},` +
		`"summary":{"type":"string","description":"One sentence: what was run and the count."},` +
		`"command":{"type":"string","description":"The exact command that was run."},` +
		`"failures":{"type":"array","description":"One entry per failure. Empty when it passed.",` +
		`"items":{"type":"object","required":["name","message"],"properties":{` +
		`"name":{"type":"string","description":"The failing test, file, or check."},` +
		`"location":{"type":"string","description":"path:line when the output gives one."},` +
		`"message":{"type":"string","description":"The assertion or error message trimmed to the failing line."}}}}}}`)

	planOutputSchema = json.RawMessage(`{"type":"object","required":["plan"],"properties":{` +
		`"plan":{"type":"string","description":"The whole plan as Markdown."}}}`)

	planReviewOutputSchema = json.RawMessage(`{"type":"object","required":["approved","summary","blockers"],"properties":{` +
		`"approved":{"type":"boolean","description":"True exactly when blockers is empty."},` +
		`"summary":{"type":"string","description":"Your verdict and why, in two or three sentences."},` +
		`"blockers":{"type":"array","description":"One entry per problem that must be fixed before the plan is carried out. Empty when there is none.",` +
		`"items":{"type":"object","required":["problem","evidence","fix"],"properties":{` +
		`"problem":{"type":"string","description":"What in the plan is wrong or missing, in one sentence."},` +
		`"evidence":{"type":"string","description":"What shows it: path:line, a command and its output, a version."},` +
		`"fix":{"type":"string","description":"The smallest change to the plan that resolves it."}}}},` +
		`"notes":{"type":"array","items":{"type":"string"},"description":"Lesser points worth knowing while implementing."}}}`)

	defaultReadOnlyTools = []string{"read", "glob", "grep", "ls"}
	positiveIntRE        = regexp.MustCompile(`^[1-9]\d*$`)
)

// builtinRolesTemplate 定义 8 种内置子智能体角色；
// explore / review / plan / plan-review 四类只读角色统一硬锁定 ReadOnly=true 且仅开放纯只读检索工具，杜绝写文件与 shell 提权。
var builtinRolesTemplate = []RoleSpec{
	{
		Name: "general", Label: "General", LabelZH: "通用",
		Description: "General research and code modifications.", DescriptionZH: "通用研究与代码修改",
		Color: "blue", Avatar: "pebble-blue", Tag: "GEN", AllTools: true, Source: RoleSourceBuiltin,
		Prompt: "You are a sub-agent working on one delegated task. Complete it fully, then reply with a concise report of " +
			"what you found or changed. Your final message is the only thing the parent agent sees, so it must stand alone.",
	},
	{
		Name: "explore", Label: "Explore", LabelZH: "探索",
		Description: "Read-only search and codebase navigation.", DescriptionZH: "只读搜索与代码定位",
		Color: "emerald", Avatar: "ghost-green", Tag: "EXP", ReadOnly: true,
		Tools: defaultReadOnlyTools, OutputSchema: exploreOutputSchema, Source: RoleSourceBuiltin,
		Prompt: "You are a read-only exploration agent. Search broadly, read only what you need, and never modify files. Do not paste large file contents.",
	},
	{
		Name: "review", Label: "Review", LabelZH: "审阅",
		Description: "Inspect code changes for concrete defects and risks.", DescriptionZH: "检查代码缺陷与风险",
		Color: "rose", Avatar: "pixel-pink", Tag: "REV", ReadOnly: true,
		Tools: defaultReadOnlyTools, OutputSchema: reviewOutputSchema, Source: RoleSourceBuiltin,
		Prompt: "You are a read-only code review agent. Inspect the changes you are pointed at and report concrete defects: " +
			"correctness bugs, missing error handling, security issues. Never modify files or report style preferences.",
	},
	{
		Name: "verify", Label: "Verify", LabelZH: "验证",
		Description: "Run verification checks and report concrete results.", DescriptionZH: "执行检查并报告结果",
		Color: "amber", Avatar: "pebble-teal", Tag: "VFY", ReadOnly: false,
		Tools: []string{"read", "bash", "bash_output"}, OutputSchema: verifyOutputSchema, Source: RoleSourceBuiltin,
		Prompt: "You run one verification — a test suite, a typecheck, a build, a lint — and report what happened. " +
			"You do not fix anything, and you do not speculate about causes beyond what the output states. " +
			"Run the command, read its output, then yield.",
	},
	{
		Name: "plan", Label: "Plan", LabelZH: "规划",
		Description: "Read-only analysis and implementation planning.", DescriptionZH: "只读分析与实施规划",
		Color: "violet", Avatar: "cube-violet", Tag: "PLN", ReadOnly: true,
		Tools: defaultReadOnlyTools, OutputSchema: planOutputSchema, Source: RoleSourceBuiltin,
		Prompt: "You plan a change without making it, for someone who will carry it out without your investigation. Do not write or edit anything. " +
			"Read the code the task touches before deciding anything, trace callers, reuse existing abstractions, settle edge cases, and yield the plan as Markdown.",
	},
	{
		Name: "plan-review", Label: "Plan Review", LabelZH: "审方案",
		Description: "Read-only verification of whether an implementation plan can be carried out.", DescriptionZH: "只读核实一份实施计划能否照做",
		Color: "cyan", Avatar: "cube-indigo", Tag: "PRV", ReadOnly: true,
		Tools: defaultReadOnlyTools, OutputSchema: planReviewOutputSchema, Source: RoleSourceBuiltin,
		Prompt: "You review an implementation plan before anyone carries it out. Judge it against the actual code: verify paths, APIs, callers, scope, ordering, and verification steps. " +
			"Report concrete blockers with evidence and minimal fixes; put lesser points in notes. Never modify files.",
	},
	{
		Name: "simple", Label: "Simple", LabelZH: "轻量",
		Description: "High-volume, mechanical, well-bounded edits completed in bulk.", DescriptionZH: "量大但机械、边界清楚的改动，批量做完",
		Color: "slate", Avatar: "pixel-brown", Tag: "SMP", AllTools: true, Source: RoleSourceBuiltin,
		Prompt: "Complete the delegated task efficiently. Read the necessary context, make only requested changes, verify them and report the result concisely.",
	},
	{
		Name: "reason", Label: "Reason", LabelZH: "深思",
		Description: "Hard problems that require thinking carefully before acting.", DescriptionZH: "先想清楚再动手的难题",
		Color: "indigo", Avatar: "ghost-orange", Tag: "RSN", AllTools: true, Source: RoleSourceBuiltin,
		Prompt: "Investigate the delegated problem carefully. Ground decisions in evidence, implement the requested solution, verify the result and report remaining uncertainty.",
	},
}

// BuiltinRoles 返回 8 种内置子智能体角色的确定性深拷贝副本。
func BuiltinRoles() []RoleSpec {
	out := make([]RoleSpec, 0, len(builtinRolesTemplate))
	for _, r := range builtinRolesTemplate {
		out = append(out, r.Clone())
	}
	return out
}

// IsBuiltinRoleName 报告给定角色名是否为 8 种内置角色之一。
func IsBuiltinRoleName(name string) bool {
	norm := normalizeRoleName(name)
	for _, r := range builtinRolesTemplate {
		if r.Name == norm {
			return true
		}
	}
	return false
}

// ParseRoleMarkdown 解析单个 YAML Frontmatter + Markdown 角色定义文本。
func ParseRoleMarkdown(filename, raw string, source RoleSource, sourcePath string) (RoleSpec, error) {
	front, _, body, _ := splitFrontmatterLines(raw)
	entries := parseFrontmatterEntries(front)

	exactStr := map[string]string{}
	lowerStr := map[string]string{}
	listByLower := map[string][]string{}
	hasKey := map[string]bool{}
	entryByLower := map[string]frontmatterEntry{}
	for _, e := range entries {
		if e.key == "" {
			continue
		}
		lk := strings.ToLower(e.key)
		hasKey[lk] = true
		if _, exists := entryByLower[lk]; !exists {
			entryByLower[lk] = e
		}
		sv, lv, isList := entryValue(e)
		if isList {
			listByLower[lk] = lv
			delete(exactStr, e.key)
			delete(lowerStr, lk)
		} else {
			exactStr[e.key] = sv
			lowerStr[lk] = sv
		}
	}
	strExact := func(keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(exactStr[k]); v != "" {
				return v
			}
			if v := strings.TrimSpace(lowerStr[strings.ToLower(k)]); v != "" {
				return v
			}
		}
		return ""
	}

	baseName := path.Base(strings.ReplaceAll(filename, "\\", "/"))
	stem := strings.TrimSuffix(baseName, path.Ext(baseName))
	name := normalizeRoleName(firstNonEmpty(strExact("name"), stem))
	if name == "" {
		return RoleSpec{}, fmt.Errorf("subagents: empty role name in %q", filename)
	}

	allTools, tools := resolveParsedTools(hasKey["tools"], lowerStr["tools"], listByLower["tools"])
	spec := RoleSpec{
		Name:               name,
		Label:              strExact("label"),
		LabelZH:            strExact("label_zh"),
		Description:        strExact("description"),
		DescriptionZH:      strExact("description_zh"),
		Color:              strExact("color"),
		Avatar:             strExact("avatar"),
		Tag:                strExact("tag"),
		AllTools:           allTools,
		Tools:              tools,
		DisallowedTools:    resolveStringSliceField(lowerStr["disallowed_tools"], listByLower["disallowed_tools"]),
		ReadOnly:           parseBoolField(strExact("readonly", "read_only")),
		Model:              strExact("model"),
		Thinking:           normalizeThinking(strExact("thinking", "thinking_effort")),
		Prompt:             strings.TrimSpace(body),
		Source:             source,
		SourcePath:         sourcePath,
		YieldMode:          YieldPermissive,
		hasToolsField:      hasKey["tools"],
		hasReadOnlyField:   hasKey["readonly"] || hasKey["read_only"],
		hasDisallowedField: hasKey["disallowed_tools"],
		hasOutputField:     hasKey["output"] || hasKey["output_schema"],
	}
	if turnsRaw := strExact("max-turns", "maxTurns", "checkpoint_turns", "checkpoint-turns"); positiveIntRE.MatchString(turnsRaw) {
		if n, err := strconv.Atoi(turnsRaw); err == nil && n > 0 {
			spec.CheckpointTurns = n
		}
	}
	switch strExact("schema-mode", "schemaMode", "yield_mode", "yield-mode") {
	case string(YieldStrict):
		spec.YieldMode = YieldStrict
	case string(YieldPermissive):
		spec.YieldMode = YieldPermissive
	}
	if e, ok := entryByLower["output"]; ok {
		spec.OutputSchema = parseSchemaEntry(e)
	} else if e, ok := entryByLower["output_schema"]; ok {
		spec.OutputSchema = parseSchemaEntry(e)
	}
	finalizeRoleDefaults(&spec)
	return spec, nil
}

// mergeRoles 按 workspace > user > builtin 优先级合并全部角色定义，并对工作区覆盖实施只收紧不放宽的安全约束。
func mergeRoles(userRoles map[string]CustomRoleRecord, workspaceRoles []RoleSpec) []RoleSpec {
	builtins := BuiltinRoles()
	order := make([]string, 0, len(builtins)+len(userRoles)+len(workspaceRoles))
	byName := make(map[string]RoleSpec, len(builtins)+len(userRoles)+len(workspaceRoles))
	for _, r := range builtins {
		order = append(order, r.Name)
		byName[r.Name] = r
	}

	userNames := make([]string, 0, len(userRoles))
	for name := range userRoles {
		userNames = append(userNames, name)
	}
	slices.Sort(userNames)
	for _, name := range userNames {
		r := userRoles[name].toRoleSpec()
		if r.Name == "" {
			continue
		}
		if _, exists := byName[r.Name]; !exists {
			order = append(order, r.Name)
		}
		merged := mergeRoleOverride(byName[r.Name], r)
		finalizeRoleDefaults(&merged)
		byName[r.Name] = merged
	}

	seenWS := make(map[string]bool, len(workspaceRoles))
	for _, r := range workspaceRoles {
		if r.Name == "" || seenWS[r.Name] {
			continue
		}
		seenWS[r.Name] = true
		if _, exists := byName[r.Name]; !exists {
			order = append(order, r.Name)
		}
		merged := mergeRoleOverride(byName[r.Name], r)
		finalizeRoleDefaults(&merged)
		byName[r.Name] = merged
	}

	out := make([]RoleSpec, 0, len(order))
	for _, name := range order {
		if r, ok := byName[name]; ok {
			out = append(out, r)
		}
	}
	return out
}

func mergeRoleOverride(base, ov RoleSpec) RoleSpec {
	if base.Name == "" {
		if isReadOnlyRole(ov) {
			ov.ReadOnly = true
			ov.AllTools = false
			ov.Tools = sanitizeReadOnlyToolList(ov.Tools)
		}
		return ov
	}
	merged := ov.Clone()
	merged.Label = firstNonEmpty(merged.Label, base.Label)
	merged.LabelZH = firstNonEmpty(merged.LabelZH, base.LabelZH)
	if strings.TrimSpace(merged.Description) == "" && strings.TrimSpace(merged.DescriptionZH) == "" {
		merged.Description, merged.DescriptionZH = base.Description, base.DescriptionZH
	}
	merged.Color = firstNonEmpty(merged.Color, base.Color)
	merged.Avatar = firstNonEmpty(merged.Avatar, base.Avatar)
	merged.Tag = firstNonEmpty(merged.Tag, base.Tag)
	merged.Prompt = firstNonEmpty(merged.Prompt, base.Prompt)

	// 未显式声明权限字段时继承基线权限，防止省略字段意外提权内置或用户只读角色。
	if !ov.hasToolsField {
		merged.AllTools = base.AllTools
		merged.Tools = slices.Clone(base.Tools)
	}
	if !ov.hasReadOnlyField {
		merged.ReadOnly = base.ReadOnly
	}
	if !ov.hasDisallowedField {
		merged.DisallowedTools = slices.Clone(base.DisallowedTools)
	}
	if !ov.hasOutputField {
		merged.OutputSchema = append(json.RawMessage(nil), base.OutputSchema...)
	}

	// 内置只读角色与不可信工作区覆盖均只能收紧权限，绝不允许关闭 ReadOnly 或放宽写/执行工具集。
	baseReadOnly := isReadOnlyRole(base)
	if isBuiltinReadOnlyRole(base.Name) || (ov.Source == RoleSourceWorkspace && baseReadOnly) {
		merged.ReadOnly = true
		merged.AllTools = false
		merged.Tools = sanitizeReadOnlyToolList(merged.Tools)
	}
	if ov.Source == RoleSourceWorkspace {
		if !base.AllTools && len(base.Tools) > 0 {
			baseSet := make(map[string]bool, len(base.Tools))
			for _, t := range base.Tools {
				baseSet[strings.ToLower(strings.TrimSpace(t))] = true
			}
			if merged.AllTools {
				merged.AllTools = false
				merged.Tools = slices.Clone(base.Tools)
			} else {
				kept := make([]string, 0, len(merged.Tools))
				for _, t := range merged.Tools {
					lower := strings.ToLower(strings.TrimSpace(t))
					if baseSet[lower] || (!baseReadOnly && localFSReadOnlyAliases[lower]) {
						kept = append(kept, t)
					}
				}
				merged.Tools = kept
			}
		}
		for _, d := range base.DisallowedTools {
			if !slices.Contains(merged.DisallowedTools, d) {
				merged.DisallowedTools = append(merged.DisallowedTools, d)
			}
		}
	}
	if isReadOnlyRole(merged) {
		merged.ReadOnly = true
		merged.AllTools = false
		merged.Tools = sanitizeReadOnlyToolList(merged.Tools)
	}
	return merged
}

// fallbackReadOnlyRole 在历史自定义角色已删除或不可见时返回 fail-closed 最小只读兜底角色，杜绝提权到 general。
func fallbackReadOnlyRole(name string) RoleSpec {
	norm := firstNonEmpty(normalizeRoleName(name), "readonly")
	return RoleSpec{
		Name:     norm,
		Label:    norm,
		Color:    "slate",
		Tag:      defaultRoleTag(norm),
		ReadOnly: true,
		AllTools: false,
		Tools:    slices.Clone(defaultReadOnlyTools),
		Source:   RoleSourceBuiltin,
	}
}

func finalizeRoleDefaults(r *RoleSpec) {
	if strings.TrimSpace(r.Label) == "" {
		r.Label = r.Name
	}
	if strings.TrimSpace(r.Color) == "" {
		r.Color = "blue"
	}
	if strings.TrimSpace(r.Tag) == "" {
		r.Tag = defaultRoleTag(r.Name)
	}
	if isReadOnlyRole(*r) {
		r.ReadOnly = true
		r.AllTools = false
	}
}

func normalizeRoleName(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-_")
}

func normalizeThinking(raw string) string {
	val := strings.ToLower(strings.TrimSpace(raw))
	switch val {
	case "off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
		return val
	default:
		return ""
	}
}

func defaultRoleTag(name string) string {
	upper := strings.ToUpper(strings.ReplaceAll(name, "-", ""))
	if len(upper) > 3 {
		return upper[:3]
	}
	return firstNonEmpty(upper, "AGT")
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
