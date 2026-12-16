// Package workspace 守护模型读写本机文件时的安全边界：
// 1. 路径规范化（逐段解析已存在祖先的符号链接，防软链逃逸）
// 2. 密钥文件与 Plume 数据目录保护（始终需人工批准，禁止放宽）
// 3. 统一的读写判定（工作区主目录可读写，项目额外源目录可读，工作区外需审批）
package workspace

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Verdict 表示一次路径访问判定结果。
type Verdict string

// VerdictAllow 与 VerdictAsk 表示路径边界判定结果：直接放行或需请求用户审批。
const (
	VerdictAllow Verdict = "allow"
	VerdictAsk   Verdict = "ask"
)

// Decision 描述一次读写边界判定结果。
type Decision struct {
	Verdict Verdict
	Path    string
	Reason  string
	// MustAskHuman 为真时即使处于完全访问模式也必须由人点头，且不可「以后不再问」。
	MustAskHuman bool
	AllowAlways  bool
	IsSecret     bool
	// IsWorkspaceEnv 标记本次命中的密钥文件为当前工作区内的本地 .env 配置文件（排除宿主机私钥、DataDir 与软链逃逸）。
	IsWorkspaceEnv bool
	// IsSSHMeta 标记本次命中的路径为 .ssh 下不含私钥材料的只读配置元数据或公钥（如 config、known_hosts、*.pub）。
	IsSSHMeta        bool
	IsDataDir        bool
	IsSensitiveWrite bool
	IsOutside        bool
	SymlinkEscape    bool
}

// Scope 描述一次会话的文件边界范围。
type Scope struct {
	CWD        string
	ExtraRoots []string
	DataDir    string
	// AllowedPaths 记录用户本会话/父会话主动附带的本地文件路径，允许只读读取而不放宽写入。
	AllowedPaths []string
	// ScratchDirs 记录当前会话及同脉临时目录，允许模型免审批读写且不触发 DataDir 拦截。
	ScratchDirs []string
	// ChatWorkspace 标记 CWD 是否为散聊会话自动分配的惰性临时工作区（独立于 DataDir）。
	ChatWorkspace bool
	// ChatWorkspaceRoot 记录已校验的聊天工作区根目录，供工具执行前安全物化与边界复核。
	ChatWorkspaceRoot string
}

// ExpandAndAbs 将相对路径按 cwd 解析并展开开头的 ~。
func ExpandAndAbs(cwd, raw string) string {
	abs, _ := expandAndAbsChecked(cwd, raw)
	return abs
}

// stripWindowsExtendedPrefix 剥离 Windows 扩展设备路径前缀（\\?\UNC\、\\.\UNC\、\\?\、\\.\），防止绕过路径边界检查。
func stripWindowsExtendedPrefix(raw string) string {
	p := raw
	low := strings.ToLower(p)
	if strings.HasPrefix(low, `\\?\unc\`) || strings.HasPrefix(low, `\\.\unc\`) {
		return `\\` + p[8:]
	}
	if strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `\\.\`) {
		return p[4:]
	}
	return p
}

// NormalizeWindowsPath 将扩展设备前缀与 Git Bash / Cygwin 风格的 /c/... 或 /cygdrive/c/... 在指定 OS 下规范为盘符路径。
func NormalizeWindowsPath(raw, goos string) string {
	if goos != "windows" {
		return raw
	}
	p := stripWindowsExtendedPrefix(strings.TrimSpace(raw))
	if len(p) >= 11 && strings.HasPrefix(strings.ToLower(p), "/cygdrive/") {
		drive := p[10]
		if (drive >= 'a' && drive <= 'z') || (drive >= 'A' && drive <= 'Z') {
			rest := p[11:]
			if rest == "" || rest[0] == '/' {
				return strings.ToUpper(string(drive)) + ":" + filepath.FromSlash(rest)
			}
		}
	}
	if len(p) >= 2 && p[0] == '/' {
		drive := p[1]
		if (drive >= 'a' && drive <= 'z') || (drive >= 'A' && drive <= 'Z') {
			if len(p) == 2 {
				return strings.ToUpper(string(drive)) + `:\`
			}
			if p[2] == '/' {
				return strings.ToUpper(string(drive)) + ":" + filepath.FromSlash(p[2:])
			}
		}
	}
	return p
}

// DecodeFileURI 将 file:// URI 解码为本地文件系统路径（兼容 POSIX 与 Windows /C:/... 或 UNC）；
// 非 file:// 输入、含空字节或 POSIX 远端主机 URI 原样返回。
func DecodeFileURI(raw string) string {
	return decodeFileURIForOS(raw, runtime.GOOS)
}

func decodeFileURIForOS(raw, goos string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < len("file://") || !strings.EqualFold(trimmed[:len("file://")], "file://") {
		return raw
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "file") {
		return raw
	}
	decodedPath := u.Path
	if strings.ContainsRune(decodedPath, 0) || strings.ContainsRune(u.Host, 0) {
		return raw
	}
	if goos == "windows" {
		host := u.Host
		if host != "" && !strings.EqualFold(host, "localhost") {
			// 兼容省略第三个斜杠的 file://C:/... 以及 UNC file://server/share/...。
			if len(host) == 2 && isASCIIAlpha(host[0]) && host[1] == ':' {
				return strings.ToUpper(host[:1]) + ":" + strings.ReplaceAll(decodedPath, "/", `\`)
			}
			return `\\` + host + strings.ReplaceAll(decodedPath, "/", `\`)
		}
		if len(decodedPath) >= 3 && decodedPath[0] == '/' && isASCIIAlpha(decodedPath[1]) && decodedPath[2] == ':' &&
			(len(decodedPath) == 3 || decodedPath[3] == '/') {
			decodedPath = decodedPath[1:]
		}
		if decodedPath == "" {
			return raw
		}
		return strings.ReplaceAll(decodedPath, "/", `\`)
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return raw
	}
	if decodedPath == "" {
		return raw
	}
	return decodedPath
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func expandAndAbsChecked(cwd, raw string) (string, bool) {
	p := strings.TrimSpace(NormalizeWindowsPath(DecodeFileURI(raw), runtime.GOOS))
	if p == "" {
		if cwd != "" {
			return canonicalDepth(cwd, 0)
		}
		if wd, err := os.Getwd(); err == nil && !IsFilesystemRoot(wd) {
			return canonicalDepth(wd, 0)
		}
		return "", false
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			// 使用无 Clean 的原始段拼接，避免 ~/.../symlink/../secret 在软链解析前提前词法消去 ".."。
			p = joinRawPath(home, p[1:])
		}
	}
	if !filepath.IsAbs(p) {
		base := cwd
		if base == "" {
			if wd, err := os.Getwd(); err == nil && !IsFilesystemRoot(wd) {
				base = wd
			}
		}
		if base == "" {
			return "", false
		}
		p = joinRawPath(base, p)
	}
	return canonicalDepth(p, 0)
}

// Canonical 解析路径中的真实符号链接（包含断裂软链），防止通过软链父目录或未落盘软链目标逃逸工作区。
func Canonical(p string) string {
	res, _ := canonicalDepth(p, 0)
	return res
}

func canonicalDepth(p string, depth int) (string, bool) {
	if depth >= 16 {
		return filepath.Clean(p), false
	}
	p = stripWindowsExtendedPrefix(p)
	// 含 ".." 时先逐段展开已存在前缀软链，避免 filepath.Clean 在软链目录名上提前词法消去 ".." 造成路径逃逸漏判。
	if expanded, ok, changed := resolveSymlinkBeforeDotDot(p, depth); !ok {
		return filepath.Clean(p), false
	} else if changed {
		return canonicalDepth(expanded, depth+1)
	}
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved), true
	}
	// 向上找最近存在的节点：若本身是断裂符号链接，先规范化其父目录再展开相对指向，避免 .. 错消在软链目录名上。
	var tail []string
	cur := clean
	for {
		if info, err := os.Lstat(cur); err == nil && info.Mode()&os.ModeSymlink != 0 {
			if linkTarget, rerr := os.Readlink(cur); rerr == nil {
				if !filepath.IsAbs(linkTarget) {
					parentCanon, ok := canonicalDepth(filepath.Dir(cur), depth+1)
					if !ok {
						return clean, false
					}
					linkTarget = joinRawPath(parentCanon, linkTarget)
				}
				for i := len(tail) - 1; i >= 0; i-- {
					linkTarget = joinRawPath(linkTarget, tail[i])
				}
				return canonicalDepth(linkTarget, depth+1)
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean, true
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved), true
		}
	}
}

// joinRawPath 拼接路径段而不调用 filepath.Clean，避免在软链解析前提前词法消去 ".."。
func joinRawPath(base, rel string) string {
	if base == "" {
		return rel
	}
	if rel == "" {
		return base
	}
	sep := string(filepath.Separator)
	trimmed := strings.TrimRight(base, `/\`)
	if trimmed == "" {
		return sep + strings.TrimLeft(rel, `/\`)
	}
	return trimmed + sep + strings.TrimLeft(rel, `/\`)
}

// resolveSymlinkBeforeDotDot 在路径含 ".." 时逐段检查其前驱目录是否为软链，先按内核语义解软链再继续拼接余段。
func resolveSymlinkBeforeDotDot(p string, depth int) (string, bool, bool) {
	if !strings.Contains(p, "..") {
		return p, true, false
	}
	slash := filepath.ToSlash(p)
	vol := filepath.VolumeName(p)
	rest := strings.TrimPrefix(slash, filepath.ToSlash(vol))
	isAbs := strings.HasPrefix(rest, "/")
	parts := strings.Split(rest, "/")
	var built string
	if isAbs {
		built = vol + string(filepath.Separator)
	} else {
		built = vol
	}
	for i, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			if !isAbs && (built == "" || built == vol || built == "." || built == ".." || strings.HasSuffix(built, string(filepath.Separator)+"..")) {
				if built == vol && vol != "" {
					built = vol + ".."
				} else {
					built = joinRawPath(built, "..")
				}
			} else {
				built = filepath.Dir(built)
			}
			continue
		}
		var next string
		if !isAbs && vol != "" && built == vol {
			next = vol + part
		} else {
			next = joinRawPath(built, part)
		}
		if info, err := os.Lstat(next); err == nil && info.Mode()&os.ModeSymlink != 0 {
			linkTarget, rerr := os.Readlink(next)
			if rerr != nil {
				return p, false, false
			}
			if !filepath.IsAbs(linkTarget) {
				parentCanon, ok := canonicalDepth(built, depth+1)
				if !ok {
					return p, false, false
				}
				linkTarget = joinRawPath(parentCanon, linkTarget)
			}
			rem := strings.Join(parts[i+1:], string(filepath.Separator))
			if rem != "" {
				linkTarget = joinRawPath(linkTarget, rem)
			}
			return linkTarget, true, true
		}
		built = next
	}
	return p, true, false
}

// WithinOrIs 判断 target 是否等于 root 或位于 root 目录内（按整段目录边界比较，/a/bc 不在 /a/b 内）。
// 在 macOS/Windows 默认大小写不敏感文件系统上按不区分大小写比较，防止大小写变体绕过目录边界。
func WithinOrIs(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	r, okR := canonicalDepth(root, 0)
	t, okT := canonicalDepth(target, 0)
	if !okR || !okT {
		return false
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		r = strings.ToLower(r)
		t = strings.ToLower(t)
	}
	if r == t {
		return true
	}
	rel, err := filepath.Rel(r, t)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// isLexicallyWithin 纯词法判断 target 是否等于 root 或位于 root 目录内（绝不解符号链接，专供软链逃逸检测使用）。
func isLexicallyWithin(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	r := filepath.Clean(stripWindowsExtendedPrefix(root))
	t := filepath.Clean(stripWindowsExtendedPrefix(target))
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		r = strings.ToLower(r)
		t = strings.ToLower(t)
	}
	if r == t {
		return true
	}
	rel, err := filepath.Rel(r, t)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// relWithinCaseAware 在大小写不敏感平台（macOS/Windows）先折叠大小写再求相对路径，防大小写变体绕过边界。
func relWithinCaseAware(root, target string) (string, bool) {
	r, t := Canonical(root), Canonical(target)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		r = strings.ToLower(r)
		t = strings.ToLower(t)
	}
	rel, err := filepath.Rel(r, t)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

// DisplayPath 将绝对路径格式化为相对 cwd 的简洁展示形式（不在 cwd 内时返回原路径）。
func DisplayPath(cwd, abs string) string {
	if cwd == "" {
		return abs
	}
	if WithinOrIs(cwd, abs) {
		if rel, err := filepath.Rel(Canonical(cwd), Canonical(abs)); err == nil && rel != "" {
			return rel
		}
	}
	return abs
}
