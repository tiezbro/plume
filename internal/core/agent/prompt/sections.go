// sections.go 按缓存命中频率从低到高拼装系统提示词 8 个语义段（含 5 级优先级、边界段、权限说明与 Shell 写法）。
package prompt

import (
	"path/filepath"
	"runtime"
	"strings"
)

// Tone 表示助手的回复语气风格偏好（默认 friendly，professional 为无修饰基线不占段）。
type Tone string

// 系统提示词支持的 5 档回复语气常量。
const (
	ToneFriendly     Tone = "friendly"     // 友好温和（默认）
	ToneProfessional Tone = "professional" // 专业中性（基线不占独立段）
	ToneConcise      Tone = "concise"      // 极简直截
	ToneCandid       Tone = "candid"       // 坦率务实
	ToneHumorous     Tone = "humorous"     // 机智幽默
)

// NormalizeTone 规范化语气值，未知或空值回退默认 friendly。
func NormalizeTone(raw string) Tone {
	switch Tone(strings.ToLower(strings.TrimSpace(raw))) {
	case ToneFriendly:
		return ToneFriendly
	case ToneProfessional:
		return ToneProfessional
	case ToneConcise:
		return ToneConcise
	case ToneCandid:
		return ToneCandid
	case ToneHumorous:
		return ToneHumorous
	default:
		return ToneFriendly
	}
}

// IsValidTone 报告 raw 是否为 5 档合法语气之一。
func IsValidTone(raw string) bool {
	switch Tone(strings.ToLower(strings.TrimSpace(raw))) {
	case ToneFriendly, ToneProfessional, ToneConcise, ToneCandid, ToneHumorous:
		return true
	default:
		return false
	}
}

// ToolKind 声明工具的行为类别，用于确定性工具排序、提示词动态点名与重复检测清零判断。
type ToolKind string

// 内置与扩展工具的语义类别常量。
const (
	ToolKindView    ToolKind = "view"    // 读取文件或记忆内容
	ToolKindList    ToolKind = "list"    // 列举目录条目
	ToolKindFind    ToolKind = "find"    // 通配符查找路径
	ToolKindSearch  ToolKind = "search"  // 正则检索文本
	ToolKindCreate  ToolKind = "create"  // 创建或整文件写入
	ToolKindModify  ToolKind = "modify"  // 局部修改已有文件
	ToolKindCommand ToolKind = "command" // 执行 Shell 命令
	ToolKindWatch   ToolKind = "watch"   // 观察状态或流
	ToolKindJob     ToolKind = "job"     // 管理后台任务
)

// ToolMeta 描述单个工具用于排序和系统提示词引用的轻量元数据。
type ToolMeta struct {
	Name     string
	Kind     ToolKind
	Plugin   string
	Builtin  bool
	Category string // "" | "mcp"
}

// ShellInfo 描述当前会话命令工具实际执行的 Shell 形态。
type ShellInfo struct {
	Kind  string // "bash" | "zsh" | "powershell" | "sh"
	Label string // 例："zsh" / "bash" / "Git Bash" / "Windows PowerShell 5.1" / "PowerShell 7"
}

// DefaultShellInfo 依据当前操作系统推导默认命令执行 Shell 描述。
func DefaultShellInfo() ShellInfo {
	if runtime.GOOS == "windows" {
		return ShellInfo{Kind: "powershell", Label: "Windows PowerShell 5.1"}
	}
	if runtime.GOOS == "darwin" {
		return ShellInfo{Kind: "zsh", Label: "zsh"}
	}
	return ShellInfo{Kind: "bash", Label: "bash"}
}

// SectionFile 记录项目指令或记忆段内单份文件的路径与字符数，供上下文用量弹层展示。
type SectionFile struct {
	Path  string `json:"path"`
	Chars int    `json:"chars"`
}

// Section 表示系统提示词中的一个独立语义段，可按 id 做跨轮增量 diff 与替换。
type Section struct {
	ID       string        `json:"id"`
	Category string        `json:"category,omitempty"`
	Text     string        `json:"text"`
	Files    []SectionFile `json:"files,omitempty"`
}

// SystemPromptInput 汇总构造系统提示词 8 段所需的会话与环境上下文（故意不含当前日期以保护跨日缓存）。
type SystemPromptInput struct {
	CWD                 string
	ChatWorkspace       bool
	ProjectRoots        []string
	DataDir             string
	Platform            string
	Shell               *ShellInfo
	Tools               []ToolMeta
	ModelName           string
	PermissionMode      string // "ask" | "auto" | "full"
	ReadOnly            bool
	IsGitRepo           bool
	IsolatedWorktree    bool
	ProjectInstructions []ProjectInstruction
	Tone                Tone
	CustomInstructions  string
	ScratchDir          string
	Persona             Persona
	ResourceSchemes     []ResourceSchemeInfo
}

var toneRules = map[Tone]string{
	ToneFriendly: "Tone and Style: Respond in a warm, helpful, conversational tone while staying precise.",
	ToneConcise:  "Tone and Style: Be extremely concise by cutting filler and repetition. Use complete sentences and keep the reasons and conditions the reader needs.",
	ToneCandid:   "Tone and Style: Be candid and practical. Point out problems directly and explain their consequences in plain language.",
	ToneHumorous: "Tone and Style: Use light humor where it fits. Keep the explanation clear and easy to follow.",
}

// BuildSections 按变化频率从低到高构造系统提示词各段，严禁包含日期。
func BuildSections(in SystemPromptInput) []Section {
	cwd := filepath.ToSlash(strings.TrimSpace(in.CWD))
	persona := in.Persona
	if strings.TrimSpace(persona.Identity) == "" {
		persona, _ = BuiltinPersona("general")
	}

	sections := []Section{
		{ID: "identity", Category: "identity", Text: strings.TrimSpace(persona.Identity)},
		{ID: "guidelines", Category: "guidelines", Text: buildGuidelinesText(persona.Guidelines, in)},
		{ID: "boundaries", Text: "Boundaries:\n" + bulletLines(boundaryLines())},
		{ID: "environment", Text: buildEnvironmentSectionText(in)},
	}
	tone := in.Tone
	if tone == "" {
		tone = ToneFriendly
	}
	if rule, ok := toneRules[tone]; ok {
		sections = append(sections, Section{ID: "tone", Text: rule})
	}
	if globalInst := strings.TrimSpace(in.CustomInstructions); globalInst != "" {
		sections = append(sections, Section{
			ID:       "userInstructions",
			Category: "instructions",
			Text:     "<global_user_instructions>\nUser's global personal instructions across all projects and chats:\n" + globalInst + "\n</global_user_instructions>",
		})
	}
	if projSec, ok := buildProjectInstructionsSection(in.ProjectInstructions); ok {
		sections = append(sections, projSec)
	}
	if resText := buildResourcesSectionText(in.ResourceSchemes); resText != "" {
		sections = append(sections, Section{ID: "resources", Text: resText})
	}
	sections = append(sections, Section{ID: "workspace", Text: buildWorkspaceSectionText(in, cwd)})
	return sections
}

func buildEnvironmentSectionText(in SystemPromptInput) string {
	platform := strings.TrimSpace(in.Platform)
	if platform == "" {
		platform = canonicalPlatform(runtime.GOOS)
	}
	var shellRules []string
	if in.Shell != nil && hasCommandTool(in.Tools) {
		shellRules = ShellGuidance(*in.Shell)
	}
	var b strings.Builder
	b.WriteString("Environment:\n- Platform: ")
	b.WriteString(platform)
	if in.Shell != nil && strings.TrimSpace(in.Shell.Label) != "" {
		b.WriteString("\n- Shell: ")
		b.WriteString(strings.TrimSpace(in.Shell.Label))
	}
	for _, r := range shellRules {
		b.WriteString("\n- ")
		b.WriteString(r)
	}
	b.WriteString("\n- Git repository: ")
	if in.IsGitRepo {
		b.WriteString("yes")
	} else {
		b.WriteString("no")
	}
	if modelName := strings.TrimSpace(in.ModelName); modelName != "" {
		b.WriteString("\n- Model: ")
		b.WriteString(modelName)
	}
	return b.String()
}

func buildProjectInstructionsSection(items []ProjectInstruction) (Section, bool) {
	if len(items) == 0 {
		return Section{}, false
	}
	blocks := make([]string, 0, len(items))
	files := make([]SectionFile, 0, len(items))
	for _, pi := range items {
		block := "<project_instructions path=\"" + escapeXMLAttr(pi.Path) + "\">\n" + pi.Content + "\n</project_instructions>"
		blocks = append(blocks, block)
		files = append(files, SectionFile{Path: pi.Path, Chars: len(block)})
	}
	return Section{
		ID:       "projectInstructions",
		Category: "conventions",
		Text:     "<project_context>\n\nProject-specific instructions and guidelines:\n\n" + strings.Join(blocks, "\n\n") + "\n\n</project_context>",
		Files:    files,
	}, true
}

// JoinSections 将非空语义段按 \n\n 连接成最终系统提示词字符串。
func JoinSections(sections []Section) string {
	parts := make([]string, 0, len(sections))
	for _, s := range sections {
		if t := strings.TrimSpace(s.Text); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n\n")
}

// ShellGuidance 返回 Windows PowerShell / Git Bash 专属命令语法规则，POSIX 平台为空。
func ShellGuidance(shell ShellInfo) []string {
	if strings.EqualFold(shell.Kind, "powershell") {
		extra := ""
		if strings.Contains(shell.Label, "5.1") {
			extra = " `&&` and `||` do not exist in this version: separate commands with `;` and test `$?` or `$LASTEXITCODE`."
		}
		return []string{
			"Commands run in " + shell.Label + ", not bash: write PowerShell." + extra +
				" Environment variables are `$env:NAME`, `/dev/null` is `$null`, and `Select-String` / `Select-Object -First N` stand in for grep / head.",
		}
	}
	if shell.Label == "Git Bash" {
		return []string{
			"Commands run in Git Bash on Windows: write bash, and write paths with forward slashes (`C:/Users/me/app` or `/c/Users/me/app`) — a backslash is an escape character here. Windows programs run directly; reach cmd's built-ins with `cmd //c <command>`.",
		}
	}
	return nil
}

func buildGuidelinesText(chosen string, in SystemPromptInput) string {
	fixed := append([]string{}, fixedGuidelineLines()...)
	fixed = append(fixed, outsideGuideline(in.PermissionMode, in.ReadOnly, in.DataDir))
	fixed = append(fixed, isolationGuideline(in))
	chosen = strings.TrimSpace(chosen)
	if chosen != "" {
		chosen += "\n"
	}
	return "Guidelines:\n" + chosen + bulletLines(fixed) + "\n\n" + strings.TrimSpace(rawMarkdown)
}

func outsideGuideline(permissionMode string, readOnly bool, dataDir string) string {
	appData := ""
	if !readOnly {
		dir, cli := promptDataDirPaths(dataDir)
		appData = " Changing Plume's own data directory (" + dir + ") always asks the user, in every permission mode — to edit a file there use the file tools so the user sees the diff, never shell redirection, cp, sed -i or the like." +
			" Installing a plugin is the exception: run Plume's own `" + cli + " install` (or `dev`) yourself instead of handing it to the user — if the sandbox blocks it, ask for wider access and the user approves it there."
	}
	switch strings.TrimSpace(permissionMode) {
	case "ask":
		return "Reading or writing outside the workspace asks the user for approval — that is a rule, not a malfunction, and not a reason to guess instead of looking. Use the file tools for it."
	case "full":
		access := "reading and writing anywhere on this machine"
		if readOnly {
			access = "reading anywhere on this machine"
		}
		return "Full access is on: " + access + " — other projects, other workspaces, the user's own configuration — needs no approval, so look there whenever the task needs it instead of guessing." + appData
	default:
		writing := ""
		if !readOnly {
			writing = " The file tools write outside the workspace without approval too, except system directories, key directories and shell startup files, which ask; shell commands still run in a sandbox that only writes the workspace and temporary directories."
		}
		return "Reading anywhere on this machine — other projects, other workspaces, the user's own configuration — needs no approval, except credential files (API keys, SSH keys, Plume's settings), which ask; look there whenever the task needs it instead of guessing." + writing + appData
	}
}

func isolationGuideline(in SystemPromptInput) string {
	where := "copy what you need somewhere outside the project and do it there"
	if in.IsolatedWorktree {
		where = "do it right here — this directory is already an isolated copy that the user's main working tree does not see"
	} else if in.IsGitRepo {
		where = "do it in an isolated copy made with `git worktree add` outside the repository"
	}
	return "When you change code to get evidence rather than to deliver the fix — adding logging to see an ordering, forcing a state to reproduce a bug, deleting things to bisect — " +
		where + `, and say so. "Do not change my code" never means "do not verify": reading alone cannot answer a timing question, and a turn that keeps reading without forming a testable hypothesis has stopped making progress.`
}

func writersAsk(tools []ToolMeta) string {
	var names []string
	for _, kind := range []ToolKind{ToolKindCreate, ToolKindModify} {
		for _, t := range tools {
			if t.Kind == kind && t.Name != "" {
				names = append(names, t.Name)
			}
		}
	}
	if len(names) == 0 {
		return "writing or editing a file there asks the user first"
	}
	if len(names) == 1 {
		return names[0] + " asks the user first"
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1] + " ask the user first"
}

func hasCommandTool(tools []ToolMeta) bool {
	for _, t := range tools {
		if t.Kind == ToolKindCommand {
			return true
		}
	}
	return false
}

func bulletLines(lines []string) string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, "- "+l)
	}
	return strings.Join(out, "\n")
}

func escapeXMLAttr(text string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(text)
}

func canonicalPlatform(goos string) string {
	if goos == "windows" {
		return "win32"
	}
	return goos
}

func promptDataDirPaths(raw string) (string, string) {
	dir := strings.TrimSpace(raw)
	if dir == "" {
		return "~/.plume-mygo", "~/.plume-mygo/bin/plume-plugin"
	}
	dir = strings.TrimRight(strings.ReplaceAll(dir, "\\", "/"), "/")
	if dir == "" {
		return "/", "/bin/plume-plugin"
	}
	return dir, dir + "/bin/plume-plugin"
}
