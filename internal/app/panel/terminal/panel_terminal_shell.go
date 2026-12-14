// panel_terminal_shell.go 提供终端标签 Shell 类型识别、分 Shell 路径安全引号转义以及受限深度路径结尾唯一匹配回退。
package terminal

import (
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"

	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/workspace"
)

const (
	// ShellKindPOSIX 表示 POSIX / bash / zsh / fish / Git Bash 等类 Unix Shell。
	ShellKindPOSIX = "posix"
	// ShellKindPowerShell 表示 Windows PowerShell 或跨平台 pwsh。
	ShellKindPowerShell = "powershell"
	// ShellKindCmd 表示 Windows cmd.exe 命令提示符。
	ShellKindCmd = "cmd"
)

const (
	suffixMatchMaxDepth   = 8
	suffixMatchMaxEntries = 4000
)

var suffixMatchSkipDirs = map[string]bool{
	".git": true, "node_modules": true, "dist": true, "build": true,
	".next": true, "__pycache__": true, ".venv": true, "vendor": true, "target": true,
}

// DetectTabShellKind 根据指定终端标签的标题、自定义标题与平台 Shell 环境推断当前终端的 Shell 类型（powershell / cmd / posix）。
func DetectTabShellKind(h *Host, tabID int) string {
	return detectShellKindForState(h.tab(tabID))
}

func detectShellKindForState(st *TabState) string {
	classify := func(raw string) string {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			return ""
		}
		if strings.Contains(s, "powershell") || strings.Contains(s, "pwsh") {
			return ShellKindPowerShell
		}
		if strings.Contains(s, "cmd.exe") || s == "cmd" || strings.HasSuffix(s, `\cmd`) || strings.HasSuffix(s, "/cmd") {
			return ShellKindCmd
		}
		if strings.Contains(s, "git bash") || strings.Contains(s, "mingw") {
			return ShellKindPOSIX
		}
		base := strings.TrimSuffix(filepath.Base(strings.ReplaceAll(s, `\`, "/")), ".exe")
		switch base {
		case "pwsh", "powershell":
			return ShellKindPowerShell
		case "cmd":
			return ShellKindCmd
		case "bash", "zsh", "sh", "dash", "fish", "ksh":
			return ShellKindPOSIX
		}
		return ""
	}
	if st != nil {
		if k := classify(st.Title); k != "" {
			return k
		}
		if st.Term != nil {
			if k := classify(st.Term.Title()); k != "" {
				return k
			}
		}
		if k := classify(st.CustomTitle); k != "" {
			return k
		}
	}
	switch DetectTerminalDialect() {
	case bgjobs.TerminalShellPowerShell:
		return ShellKindPowerShell
	case bgjobs.TerminalShellCmd:
		return ShellKindCmd
	default:
		return ShellKindPOSIX
	}
}

// QuotePathsForShellKind 按目标 Shell 类型安全转义路径列表并以空格拼接，末尾留空格便于继续输入。
// 精确区分：cmd 使用双引号，powershell 使用单引号（内部单引号双写），posix/Git Bash 使用单引号（内部单引号写作 '\”）。
func QuotePathsForShellKind(paths []string, shellKind string) string {
	kind := normalizeShellKind(shellKind)
	quoted := make([]string, 0, len(paths))
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		switch kind {
		case ShellKindCmd:
			quoted = append(quoted, `"`+strings.ReplaceAll(p, `"`, `\"`)+`"`)
		case ShellKindPowerShell:
			quoted = append(quoted, "'"+strings.ReplaceAll(p, "'", "''")+"'")
		default:
			if !strings.ContainsAny(p, " \t\n'\"\\$`!&*()[]{}|;<>?~#") {
				quoted = append(quoted, p)
			} else {
				quoted = append(quoted, "'"+strings.ReplaceAll(p, "'", `'\''`)+"'")
			}
		}
	}
	if len(quoted) == 0 {
		return ""
	}
	return strings.Join(quoted, " ") + " "
}

func normalizeShellKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "cmd", "cmd.exe":
		return ShellKindCmd
	case "powershell", "pwsh", "pwsh.exe":
		return ShellKindPowerShell
	default:
		return ShellKindPOSIX
	}
}

// findUniqueSuffixMatchInRoots 在 roots 内执行受限深度与节点上限的文件路径结尾唯一匹配回退。
// 仅在命中唯一文件时返回该路径；无命中、命中多个候选或路径非法时返回 false。
func findUniqueSuffixMatchInRoots(roots []string, rel string) (string, bool) {
	want := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel))), "./")
	if want == "" || want == "." || strings.HasPrefix(want, "/") || pathHasDotDotSegment(want) {
		return "", false
	}
	caseFold := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	if caseFold {
		want = strings.ToLower(want)
	}
	wantSuffix := "/" + want

	visited := 0
	var matched string
	var matchedCanon string
	ambiguous := false
	seenRoots := map[string]bool{}

	for _, rawRoot := range roots {
		if ambiguous || visited >= suffixMatchMaxEntries {
			break
		}
		cleanRoot := filepath.Clean(strings.TrimSpace(rawRoot))
		if cleanRoot == "" || cleanRoot == "." || seenRoots[cleanRoot] {
			continue
		}
		seenRoots[cleanRoot] = true

		// 只读路径后缀探测，跳过单目录权限错误继续遍历其余根目录。
		_ = filepath.WalkDir(cleanRoot, func(p string, d fs.DirEntry, err error) error {
			if ambiguous || visited >= suffixMatchMaxEntries {
				return fs.SkipAll
			}
			if err != nil {
				return nil
			}
			if p == cleanRoot {
				return nil
			}
			visited++
			relPath, rerr := filepath.Rel(cleanRoot, p)
			if rerr != nil {
				return nil
			}
			slash := filepath.ToSlash(relPath)
			depth := strings.Count(slash, "/") + 1
			if d.IsDir() {
				if suffixMatchSkipDirs[d.Name()] || depth >= suffixMatchMaxDepth {
					return filepath.SkipDir
				}
				return nil
			}
			cmpPath := slash
			if caseFold {
				cmpPath = strings.ToLower(cmpPath)
			}
			if cmpPath == want || strings.HasSuffix(cmpPath, wantSuffix) {
				canon := workspace.Canonical(p)
				if matched == "" {
					matched = filepath.Clean(p)
					matchedCanon = canon
				} else if !workspace.SameFilePath(matchedCanon, canon) {
					ambiguous = true
					return fs.SkipAll
				}
			}
			return nil
		})
	}
	if ambiguous || matched == "" {
		return "", false
	}
	return matched, true
}
