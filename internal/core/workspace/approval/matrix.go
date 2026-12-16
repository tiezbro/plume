// matrix.go 实现三档权限矩阵（ask / auto / full）与计划模式只读约束下的统一读、写、命令审批裁决。
package approval

import (
	"os"
	"path/filepath"
	"strings"

	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
)

const (
	// PluginCore 为空字符串，表示 Plume 核心命名空间（如只读路径按 .git 根授权）。
	PluginCore = ""
	// PluginTools 表示内置工具提出方命名空间，与外部插件及核心严格隔离。
	PluginTools = "plume.tools"
)

// EvaluateRead 按三档权限矩阵裁决文件/目录读取请求：
// - 命中 AllowedPaths / ScratchDirs / 工作区 / ExtraRoots / 系统只读目录：直接放行；
// - 「帮我批准」(auto)：工作区外普通非密钥路径静默放行，仅拦截密钥与非 scratch DataDir；
// - 「完全访问」(full)：非密钥（含 <dataDir> 非密钥如 projects.json）直接放行，仅密钥强拦；
// - 「请求批准」(ask)：工作区外普通存在路径询问并按 ReadGrantRoot（.git 根）授权，密钥禁永久授权。
func EvaluateRead(scope workspace.Scope, rawPath string, perm PermissionMode) FileDecision {
	perm = NormalizeMode(perm)
	dec := workspace.CheckRead(scope, rawPath)
	out := FileDecision{
		Path:         dec.Path,
		Reason:       dec.Reason,
		MustAskHuman: dec.MustAskHuman,
		AllowAlways:  dec.AllowAlways,
		Plugin:       PluginCore,
	}
	if dec.Verdict == workspace.VerdictAllow {
		return out
	}

	switch perm {
	case PermissionFull:
		// 完全访问下只读 <dataDir> 非密钥、当前工作区内本地 .env 与 .ssh 非私钥元数据（config/known_hosts/*.pub）不问；
		// 宿主机私钥、DataDir 密钥与工作区外 .env 仍强制人工确认。
		if dec.IsSecret && !dec.IsWorkspaceEnv && !dec.IsSSHMeta {
			out.NeedAsk = true
			out.MustAskHuman = true
			out.AllowAlways = false
			return out
		}
		out.MustAskHuman = false
		return out
	case PermissionAuto:
		// 帮我批准下读工作区外普通非密钥文件与 .ssh 非私钥元数据不问；私钥、其他密钥或非 scratch DataDir 询问。
		if (!dec.IsSecret && !dec.IsDataDir && !dec.MustAskHuman) || (dec.IsSSHMeta && !dec.IsDataDir) {
			out.MustAskHuman = false
			return out
		}
		out.NeedAsk = true
		out.AllowAlways = false
		return out
	default: // PermissionAsk
		out.NeedAsk = true
		if dec.IsSecret || dec.IsDataDir || dec.MustAskHuman {
			out.AllowAlways = false
			return out
		}
		// 工作区外不存在的文件无需弹卡（交由具体工具返回文件不存在错）。
		if _, err := os.Stat(dec.Path); err != nil {
			out.NeedAsk = false
			return out
		}
		if root := ReadGrantRoot(dec.Path); root != "" {
			out.AllowAlways = true
			out.Subject = "read:" + root
		} else {
			out.AllowAlways = false
		}
		return out
	}
}

// EvaluateWrite 按三档权限矩阵与计划只读模式裁决文件写入/修改请求：
// - readOnly=true（计划模式）：强制拒绝一切写文件（不走审批卡）；
// - 工作区内软链指向工作区外：强制拒绝并要求使用目标真实路径；
// - 「帮我批准」(auto)：项目内与项目外普通目录直接放行，仅拦截风险路径（密钥/DataDir/系统敏感目录/Shell 启动文件）；
// - 「完全访问」(full)：仅拦截 DataDir、密钥与敏感保护路径；
// - 「请求批准」(ask)：一律询问，非高危允许按目录记住「以后不再问」。
func EvaluateWrite(scope workspace.Scope, rawPath string, perm PermissionMode, readOnly bool) FileDecision {
	perm = NormalizeMode(perm)
	dec := workspace.CheckWrite(scope, rawPath)
	if readOnly {
		return FileDecision{
			Path:        dec.Path,
			Denied:      true,
			DenyMessage: locales.PlanModeReadOnlyWriteDenied(),
		}
	}
	if dec.SymlinkEscape && !dec.IsDataDir && !dec.IsSecret {
		return FileDecision{
			Path:        dec.Path,
			Denied:      true,
			DenyMessage: locales.WorkspaceSymlinkWriteEscape(dec.Path),
		}
	}
	out := FileDecision{
		Path:         dec.Path,
		Reason:       dec.Reason,
		MustAskHuman: dec.MustAskHuman,
		AllowAlways:  dec.AllowAlways && !dec.MustAskHuman,
		Plugin:       PluginTools,
	}

	switch perm {
	case PermissionFull:
		// 当前工作区内且未软链逃逸的本地 .env 配置文件在完全访问下直接放行，与读写/Bash 保持对称；
		// 宿主机私钥/凭据、Plume DataDir、持久化后门及工作区外 .env 仍强制人工确认。
		if dec.IsWorkspaceEnv && !dec.IsDataDir && !dec.SymlinkEscape && !workspace.IsPersistenceOrCredWritePath(dec.Path) {
			out.MustAskHuman = false
			return out
		}
		if dec.MustAskHuman || dec.IsDataDir || dec.IsSecret {
			out.NeedAsk = true
			out.MustAskHuman = true
			out.AllowAlways = false
		}
	case PermissionAuto:
		// 帮我批准：写项目外普通目录不问，仅拦截 DataDir / 密钥 / 系统敏感写路径。
		if dec.MustAskHuman || dec.IsDataDir || dec.IsSecret || dec.IsSensitiveWrite {
			out.NeedAsk = true
			out.AllowAlways = false
		}
	default: // PermissionAsk
		out.NeedAsk = true
		if out.Reason == "" {
			out.Reason = locales.ToolAskWriteReasonModeAsk()
		}
		if out.AllowAlways {
			out.Subject = "write:" + filepath.Clean(dec.Path)
		}
	}
	return out
}

// EvaluateBash 按三档权限矩阵与计划只读模式裁决 shell 命令执行：
// - readOnly=true（计划模式）：强制锁死 read-only 沙箱，拒绝 escalate，禁止高危/写命令；
// - 「请求批准」(ask)：命令沙箱始终为 read-only，写工作区外层必须走 escalate=true 提权；
// - 「帮我批准」(auto)：命令沙箱为 workspace-write，仅高危/敏感/提权询问；
// - 「完全访问」(full)：无沙箱，未命中 DataDir/密钥/持久化后门硬红线时即使 escalate=true 也直接放行，仅命中硬红线时强制人工确认。
func EvaluateBash(scope workspace.Scope, command string, perm PermissionMode, readOnly bool, escalate bool, escalateReason string) BashDecision {
	perm = NormalizeMode(perm)
	risk := AssessCommand(command, scope, perm)

	if readOnly {
		if escalate {
			return BashDecision{
				Sandbox:     SandboxReadOnly,
				Denied:      true,
				DenyMessage: locales.PlanModeReadOnlyEscalateDenied(),
				Risk:        risk,
			}
		}
		if risk.MustAskHuman {
			return BashDecision{
				Sandbox:      SandboxReadOnly,
				NeedAsk:      true,
				Reason:       risk.Reason,
				MustAskHuman: true,
				AllowAlways:  false,
				Risk:         risk,
			}
		}
		if !IsReadOnlyCommand(command) {
			return BashDecision{
				Sandbox:     SandboxReadOnly,
				Denied:      true,
				DenyMessage: locales.PlanModeReadOnlyBashDenied(),
				Risk:        risk,
			}
		}
		// 计划模式下的只读命令同样须受读边界审批约束，杜绝借 cat/rg 绕过工作区外或敏感文件读门禁。
		if readDec := AuthorizeCommandReads(scope, command, perm); readDec.NeedAsk {
			return BashDecision{
				Sandbox:      SandboxReadOnly,
				NeedAsk:      true,
				Reason:       readDec.Reason,
				MustAskHuman: readDec.MustAskHuman,
				AllowAlways:  readDec.AllowAlways && !readDec.MustAskHuman,
				Subject:      readDec.Subject,
				Plugin:       readDec.Plugin,
				Risk:         risk,
			}
		}
		return BashDecision{Sandbox: SandboxReadOnly, Risk: risk}
	}

	out := BashDecision{
		Risk:        risk,
		Reason:      risk.Reason,
		AllowAlways: risk.AllowAlways,
		Subject:     risk.Subject,
		Plugin:      PluginTools,
	}

	// 检查命令隐含读取路径是否触发读边界审批（与文件工具同源）。
	readDecision := AuthorizeCommandReads(scope, command, perm)

	// 「完全访问」档优先判定硬红线（DataDir/私钥/持久化后门 MustAskHuman）；
	// 未命中时本就处于 SandboxFullAccess，即便模型携带 escalate=true 也静默放行，不弹多余提权卡。
	if perm == PermissionFull {
		out.Sandbox = SandboxFullAccess
		if risk.MustAskHuman {
			out.NeedAsk = true
			out.MustAskHuman = true
			out.AllowAlways = false
			if escalate {
				out.Reason = mergeEscalateReason(risk.Reason, escalateReason)
			}
			return out
		}
		if readDecision.NeedAsk && readDecision.MustAskHuman {
			out.NeedAsk = true
			out.MustAskHuman = true
			out.AllowAlways = false
			out.Reason = readDecision.Reason
			return out
		}
		return out
	}

	if escalate {
		out.Sandbox = SandboxFullAccess
		out.NeedAsk = true
		out.MustAskHuman = true
		out.AllowAlways = false
		out.Reason = mergeEscalateReason(risk.Reason, escalateReason)
		return out
	}

	switch perm {
	case PermissionAsk:
		// 「请求批准」档命令始终跑 read-only 沙箱；需要写文件系统时模型须显式 escalate=true 提权。
		out.Sandbox = SandboxReadOnly
		if risk.MustAskHuman {
			out.NeedAsk = true
			out.MustAskHuman = true
			out.AllowAlways = false
		} else if readDecision.NeedAsk {
			out.NeedAsk = true
			out.Reason = readDecision.Reason
			out.MustAskHuman = readDecision.MustAskHuman
			out.AllowAlways = readDecision.AllowAlways
			out.Subject = readDecision.Subject
			out.Plugin = readDecision.Plugin
		} else if !IsReadOnlyCommand(command) || risk.Risky {
			out.NeedAsk = true
			if out.Reason == "" {
				out.Reason = locales.ToolAskBashReasonModeAsk()
			}
			if risk.Risky {
				out.AllowAlways = risk.AllowAlways && risk.Subject != ""
			} else {
				out.AllowAlways = true
			}
		}
	default: // PermissionAuto
		out.Sandbox = SandboxWorkspaceWrite
		if risk.MustAskHuman {
			out.NeedAsk = true
			out.MustAskHuman = true
			out.AllowAlways = false
		} else if risk.Risky {
			out.NeedAsk = true
		} else if readDecision.NeedAsk {
			out.NeedAsk = true
			out.Reason = readDecision.Reason
			out.MustAskHuman = readDecision.MustAskHuman
			out.AllowAlways = readDecision.AllowAlways && !readDecision.MustAskHuman && readDecision.Subject != ""
			out.Subject = readDecision.Subject
			if readDecision.Plugin != "" {
				out.Plugin = readDecision.Plugin
			}
		}
	}

	if out.NeedAsk && out.AllowAlways {
		if out.Subject == "" {
			if risk.Risky || risk.MustAskHuman || !CanAllowAlwaysCommand(command) {
				out.AllowAlways = false
			} else {
				out.Subject = "bash:" + strings.TrimSpace(command)
			}
		} else if risk.MustAskHuman {
			out.AllowAlways = false
		}
	}
	return out
}

func mergeEscalateReason(riskReason, escalateReason string) string {
	modelReason := strings.TrimSpace(escalateReason)
	switch {
	case riskReason != "" && modelReason != "" && !strings.Contains(modelReason, riskReason):
		return riskReason + "（" + modelReason + "）"
	case riskReason != "":
		return riskReason
	case modelReason != "":
		return modelReason
	default:
		return locales.ToolAskBashEscalateReason()
	}
}

// AuthorizeCommandReads 检查命令行引用的路径参数是否命中读审批边界（结合逐段 cd 追踪与工作区目录软链穿透检测）。
func AuthorizeCommandReads(scope workspace.Scope, command string, perm PermissionMode) FileDecision {
	homeDir, _ := os.UserHomeDir()
	for _, tk := range extractPathTokensWithCWD(command, scope.CWD, homeDir) {
		if tk.UnknownDir && !strings.HasPrefix(tk.Token, "-") {
			return FileDecision{NeedAsk: true, Reason: locales.ToolAskBashReasonModeAsk(), AllowAlways: false}
		}
		baseDir := tk.BaseDir
		if baseDir == "" {
			baseDir = scope.CWD
		}
		if !tk.DirChanged && !looksLikeFilesystemPath(tk.Token, baseDir) {
			continue
		}
		if tk.Token == "" || strings.HasPrefix(tk.Token, "-") || strings.Contains(tk.Token, "://") {
			continue
		}
		expanded := expandShellHomePrefix(tk.Token, homeDir)
		target := expanded
		if tk.DirChanged && !filepath.IsAbs(expanded) && !strings.HasPrefix(expanded, "~") {
			target = filepath.Join(baseDir, expanded)
		}
		dec := EvaluateRead(scope, target, perm)
		if dec.NeedAsk {
			return dec
		}
	}
	return FileDecision{}
}

func looksLikeFilesystemPath(tok, cwd string) bool {
	if tok == "" || strings.HasPrefix(tok, "-") || strings.Contains(tok, "://") {
		return false
	}
	slash := filepath.ToSlash(tok)
	lowSlash := strings.ToLower(slash)
	if strings.HasPrefix(slash, "/") || strings.HasPrefix(slash, "~/") || slash == "~" ||
		strings.HasPrefix(slash, "$HOME/") || strings.HasPrefix(slash, "${HOME}/") ||
		strings.HasPrefix(lowSlash, "$env:userprofile/") || lowSlash == "$env:userprofile" ||
		strings.HasPrefix(lowSlash, "%userprofile%/") || lowSlash == "%userprofile%" ||
		strings.HasPrefix(slash, "./") || slash == ".." || strings.HasPrefix(slash, "../") ||
		strings.Contains(slash, "/../") || strings.HasSuffix(slash, "/..") ||
		(len(tok) >= 3 && tok[1] == ':' && (tok[2] == '\\' || tok[2] == '/')) {
		return true
	}
	// 逐段检查工作区内相对路径及其全部父目录段是否包含符号链接或规范化逃逸（封死 cat escape_link/notes.txt）。
	if cwd != "" && !strings.ContainsAny(tok, " \t\n;|&$<>") {
		cleanRel := filepath.Clean(tok)
		if cleanRel != "." && cleanRel != "" {
			parts := strings.Split(filepath.ToSlash(cleanRel), "/")
			cur := cwd
			for _, seg := range parts {
				if seg == "" || seg == "." {
					continue
				}
				cur = filepath.Join(cur, seg)
				if info, err := os.Lstat(cur); err == nil && info.Mode()&os.ModeSymlink != 0 {
					return true
				}
			}
			abs := workspace.ExpandAndAbs(cwd, cleanRel)
			if !workspace.WithinOrIs(cwd, abs) {
				return true
			}
		}
	}
	return false
}

// PermissionMode 控制工具与命令沙箱的审批档位。
type PermissionMode string

// PermissionAsk、PermissionAuto 与 PermissionFull 定义工作区操作的三档权限审批模式。
const (
	PermissionAsk  PermissionMode = "ask"
	PermissionAuto PermissionMode = "auto"
	PermissionFull PermissionMode = "full"
)

// SandboxMode 映射命令执行要套用的文件系统沙箱档位（避免 approval 反向依赖 sandbox）。
type SandboxMode string

// SandboxReadOnly、SandboxWorkspaceWrite 与 SandboxFullAccess 定义命令执行沙箱的写盘边界等级。
const (
	SandboxReadOnly       SandboxMode = "read-only"
	SandboxWorkspaceWrite SandboxMode = "workspace-write"
	SandboxFullAccess     SandboxMode = "danger-full-access"
)

// Dialect 指定 Shell 词法拆解使用的语法方言。
type Dialect string

// DialectPOSIX 与 DialectPowerShell 标识命令词法解析所用的 Shell 方言。
const (
	DialectPOSIX      Dialect = "posix"
	DialectPowerShell Dialect = "powershell"
)

// NormalizeMode 将未知权限档回落到默认档「帮我批准」。
func NormalizeMode(mode PermissionMode) PermissionMode {
	switch mode {
	case PermissionAsk, PermissionAuto, PermissionFull:
		return mode
	default:
		return PermissionAuto
	}
}

// CommandRisk 描述对一条 shell 命令的综合风险判定。
type CommandRisk struct {
	Risky        bool
	Reason       string
	MustAskHuman bool // 命中密钥、写 Plume 数据目录或提权时，连完全访问模式也必须人工确认
	AllowAlways  bool
	Subject      string // 可选稳定授权主体（非硬红线但需按目录/动作记忆「总是允许」时由风控填充）
}

// FileDecision 描述一次文件读/写操作在特定权限档与只读态下的统一裁决。
type FileDecision struct {
	Path         string
	NeedAsk      bool
	Denied       bool // 计划模式强制只读拒写或工作区内软链写逃逸时为 true
	DenyMessage  string
	Reason       string
	MustAskHuman bool
	AllowAlways  bool
	Subject      string
	Plugin       string // 空表示 Plume 核心命名空间，非空表示插件提出方
}

// BashDecision 描述一次 bash 命令在特定权限档、计划只读态与提权参数下的统一裁决。
type BashDecision struct {
	Sandbox      SandboxMode
	NeedAsk      bool
	Denied       bool
	DenyMessage  string
	Reason       string
	MustAskHuman bool
	AllowAlways  bool
	Subject      string
	Plugin       string
	Risk         CommandRisk
}

// ReadGrantRoot 为工作区外只读「以后不再问」收敛授权目录：
// 从文件所在目录向上最多 40 步寻找 .git 仓库根，绝不扩大到用户主目录或文件系统根目录。
func ReadGrantRoot(targetPath string) string {
	abs := workspace.Canonical(targetPath)
	if abs == "" {
		return ""
	}
	dir := abs
	if info, err := os.Stat(abs); err != nil || !info.IsDir() {
		dir = filepath.Dir(abs)
	}
	homeDir, _ := os.UserHomeDir()
	homeCanon := ""
	if homeDir != "" {
		homeCanon = workspace.Canonical(homeDir)
	}
	isForbiddenRoot := func(p string) bool {
		c := workspace.Canonical(p)
		if c == "" || filepath.Dir(c) == c {
			return true
		}
		if homeCanon != "" && strings.EqualFold(c, homeCanon) {
			return true
		}
		return false
	}

	cur := dir
	for step := 0; step < 40; step++ {
		if isForbiddenRoot(cur) {
			break
		}
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	if isForbiddenRoot(dir) {
		return ""
	}
	return dir
}
