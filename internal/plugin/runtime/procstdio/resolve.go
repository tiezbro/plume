// resolve.go 实现跨平台白名单可执行文件解析、自定义路径基名强校验、WSL 路径防污染与 SSH 环境诊断。
package procstdio

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/workspace/sandbox"
)

// ResolveRequest 描述探测白名单可执行文件位置的请求（对应 process.stdio/resolve）。
type ResolveRequest struct {
	Binary       string                       `json:"binary"`
	OverridePath string                       `json:"overridePath,omitempty"`
	SearchHints  []pluginapi.BinarySearchHint `json:"-"`
}

// ResolveResult 描述白名单可执行文件探测结果、版本指纹与宿主环境诊断信息。
type ResolveResult struct {
	Found       bool   `json:"found"`
	Path        string `json:"path,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	SSHEnvVar   string `json:"sshEnvVar,omitempty"`
	Platform    string `json:"platform,omitempty"`
}

var (
	wslDetectOnce sync.Once
	wslDetected   bool
	loadBaseEnv   = baseEnvMap
)

var (
	sshDiagnosticEnvKeys = []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"}
	windowsAllowedExts   = []string{".exe", ".cmd", ".bat", ".com"}
	windowsOverrideExts  = []string{".exe", ".cmd", ".bat"}
)

// Resolve 按安全白名单规则解析可执行文件路径与文件指纹，保留 shim 软链路径不展开。
func Resolve(req ResolveRequest) (ResolveResult, error) {
	if !pluginapi.IsValidAllowedBinaryName(req.Binary) {
		return ResolveResult{}, pluginapi.NewError(
			pluginapi.CodeInvalidArgument,
			fmt.Sprintf("invalid or disallowed binary name %q", req.Binary),
		)
	}
	if req.OverridePath != "" {
		// 指定 overridePath 时跳过 baseEnvMap / sandbox.CommandEnv，避免无 TTY 环境下登录 Shell 探测阻塞。
		baseRes := ResolveResult{
			SSHEnvVar: detectSSHEnvVarFromOS(),
			Platform:  runtime.GOOS + "-" + runtime.GOARCH,
		}
		return resolveOverridePath(req.Binary, req.OverridePath, runtime.GOOS, baseRes)
	}
	return resolveWithEnv(req, runtime.GOOS, runtime.GOARCH, detectWSL(), loadBaseEnv(), os.LookupEnv)
}

// DefaultSearchEnv 返回复用 sandbox.CommandEnv 单飞登录 Shell PATH 的消毒环境表，供 extproviders 与 procstdio 共享。
func DefaultSearchEnv() map[string]string {
	return loadBaseEnv()
}

// ResolveBinaryInEnv 在指定操作系统、环境变量与声明式 SearchHints 下探测可执行文件位置与指纹（零子进程）。
func ResolveBinaryInEnv(binary, goos string, env map[string]string, hints []pluginapi.BinarySearchHint) (ResolveResult, error) {
	if goos == "" {
		goos = runtime.GOOS
	}
	if env == nil {
		env = DefaultSearchEnv()
	}
	inWSL := goos == runtime.GOOS && detectWSL()
	return resolveWithEnv(ResolveRequest{Binary: binary, SearchHints: hints}, goos, runtime.GOARCH, inWSL, env, nil)
}

func resolveWithEnv(
	req ResolveRequest,
	goos, goarch string,
	inWSL bool,
	sanitizedEnv map[string]string,
	lookupEnv func(string) (string, bool),
) (ResolveResult, error) {
	if !pluginapi.IsValidAllowedBinaryName(req.Binary) {
		return ResolveResult{}, pluginapi.NewError(
			pluginapi.CodeInvalidArgument,
			fmt.Sprintf("invalid or disallowed binary name %q", req.Binary),
		)
	}

	baseRes := ResolveResult{
		SSHEnvVar: detectSSHEnvVar(lookupEnv),
		Platform:  goos + "-" + goarch,
	}

	if req.OverridePath != "" {
		return resolveOverridePath(req.Binary, req.OverridePath, goos, baseRes)
	}

	dirs := collectSearchDirsWithHints(req.Binary, goos, inWSL, sanitizedEnv, req.SearchHints)
	candidates := candidateBinaryNames(req.Binary, goos, envGetCaseAware(sanitizedEnv, "PATHEXT", goos == "windows"))
	for _, dir := range dirs {
		for _, name := range candidates {
			full := filepath.Join(dir, name)
			info, ok := statExecutable(full, goos)
			if !ok {
				continue
			}
			baseRes.Found = true
			baseRes.Path = full
			baseRes.Fingerprint = formatFileFingerprint(info)
			return baseRes, nil
		}
	}
	return baseRes, nil
}

func resolveOverridePath(binary, rawOverride, goos string, baseRes ResolveResult) (ResolveResult, error) {
	if strings.TrimSpace(rawOverride) != rawOverride || strings.ContainsRune(rawOverride, '\x00') {
		return ResolveResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "overridePath contains invalid whitespace or NUL byte")
	}
	if !isAbsForOS(rawOverride, goos) {
		return ResolveResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "overridePath must be an absolute path")
	}
	cleaned := filepath.Clean(rawOverride)
	overrideBase := baseNameForOS(cleaned, goos)
	if !matchOverrideBaseName(binary, overrideBase, goos) {
		return ResolveResult{}, pluginapi.NewError(
			pluginapi.CodeInvalidArgument,
			fmt.Sprintf("overridePath basename %q does not match binary %q", overrideBase, binary),
		)
	}
	info, ok := statExecutable(cleaned, goos)
	if !ok {
		return baseRes, nil
	}
	// 保留原始 shim/软链路径本身，绝不调用 EvalSymlinks 展开，以免破坏 nvm/mise/homebrew/scoop shim。
	baseRes.Found = true
	baseRes.Path = cleaned
	baseRes.Fingerprint = formatFileFingerprint(info)
	return baseRes, nil
}

func matchOverrideBaseName(binary, overrideBase, goos string) bool {
	if overrideBase == "" || overrideBase == "." || overrideBase == string(filepath.Separator) {
		return false
	}
	// 再次确认 override 基名本身不属于被禁止的通用 Shell/脚本解释器。
	if !pluginapi.IsValidAllowedBinaryName(overrideBase) {
		return false
	}
	if strings.EqualFold(overrideBase, binary) {
		return true
	}
	if goos != "windows" {
		return false
	}
	baseStem, baseExt := splitAllowedExt(overrideBase, windowsOverrideExts)
	binStem, binExt := splitAllowedExt(binary, windowsOverrideExts)
	if baseExt == "" && binExt == "" {
		return false
	}
	return baseStem != "" && strings.EqualFold(baseStem, binStem)
}

func splitAllowedExt(name string, exts []string) (stem, matchedExt string) {
	lower := strings.ToLower(name)
	for _, ext := range exts {
		if strings.HasSuffix(lower, ext) && len(name) > len(ext) {
			return name[:len(name)-len(ext)], ext
		}
	}
	return name, ""
}

func candidateBinaryNames(binary, goos, pathExt string) []string {
	if goos != "windows" {
		return []string{binary}
	}
	exts := parseWindowsPathExt(pathExt)
	_, hasExt := splitAllowedExt(binary, windowsAllowedExts)
	out := make([]string, 0, len(exts)+1)
	if hasExt != "" {
		out = append(out, binary)
	}
	for _, ext := range exts {
		cand := binary + ext
		if hasExt != "" && strings.EqualFold(cand, binary) {
			continue
		}
		out = append(out, cand)
	}
	return out
}

func parseWindowsPathExt(raw string) []string {
	allowed := map[string]bool{".exe": true, ".cmd": true, ".bat": true, ".com": true}
	seen := make(map[string]bool, len(windowsAllowedExts))
	var out []string
	for _, part := range strings.Split(raw, ";") {
		ext := strings.ToLower(strings.TrimSpace(part))
		if allowed[ext] && !seen[ext] {
			seen[ext] = true
			out = append(out, ext)
		}
	}
	for _, ext := range windowsAllowedExts {
		if !seen[ext] {
			out = append(out, ext)
		}
	}
	return out
}

// isWSLWindowsMountPath 判断目录是否落入 WSL 挂载的 Windows 盘符路径（/mnt/[a-z] 或 /mnt/[a-z]/...）。
func isWSLWindowsMountPath(dir string) bool {
	cleaned := filepath.ToSlash(filepath.Clean(dir))
	if !strings.HasPrefix(cleaned, "/mnt/") || len(cleaned) < 6 {
		return false
	}
	drive := cleaned[5]
	isLetter := (drive >= 'a' && drive <= 'z') || (drive >= 'A' && drive <= 'Z')
	if !isLetter {
		return false
	}
	return len(cleaned) == 6 || cleaned[6] == '/'
}

func detectWSL() bool {
	wslDetectOnce.Do(func() {
		if runtime.GOOS != "linux" {
			return
		}
		raw, err := os.ReadFile("/proc/version")
		if err != nil {
			return
		}
		low := strings.ToLower(string(raw))
		wslDetected = strings.Contains(low, "microsoft") || strings.Contains(low, "wsl")
	})
	return wslDetected
}

// detectSSHEnvVarFromOS 直接读取当前进程环境变量做 SSH 诊断，避免触发登录 Shell 探测。
func detectSSHEnvVarFromOS() string {
	return detectSSHEnvVar(os.LookupEnv)
}

// detectSSHEnvVar 按序检查 SSH 诊断环境变量，仅返回首个非空变量名本身，绝不泄露其值。
func detectSSHEnvVar(lookup func(string) (string, bool)) string {
	if lookup == nil {
		return ""
	}
	for _, key := range sshDiagnosticEnvKeys {
		if val, ok := lookup(key); ok && strings.TrimSpace(val) != "" {
			return key
		}
	}
	return ""
}

func statExecutable(path, goos string) (os.FileInfo, bool) {
	info, err := os.Stat(path)
	if err != nil {
		// Windows Microsoft Store 的 AppExecLink（WindowsApps 下重解析点）可被 CreateProcess 启动，
		// 但 os.Stat 可能返回 ERROR_CANT_ACCESS_FILE；仅在非不存在错误且位于 WindowsApps 目录时回退 Lstat。
		if goos == "windows" && !os.IsNotExist(err) && isWindowsAppsPath(path) {
			linfo, lerr := os.Lstat(path)
			if lerr == nil && !linfo.IsDir() {
				return linfo, true
			}
		}
		return nil, false
	}
	if info.IsDir() {
		return nil, false
	}
	if goos != "windows" && info.Mode()&0o111 == 0 {
		return nil, false
	}
	return info, true
}

func formatFileFingerprint(info os.FileInfo) string {
	return fmt.Sprintf("%d:%d", info.ModTime().UnixMilli(), info.Size())
}

func baseEnvMap() map[string]string {
	slice := sandbox.CommandEnv(nil)
	out := make(map[string]string, len(slice))
	for _, item := range slice {
		if k, v, ok := strings.Cut(item, "="); ok && k != "" {
			out[k] = v
		}
	}
	return out
}

// fastProcessEnvMap 直接基于当前进程环境消毒并注入安静变量，不触发阻塞式登录 Shell 探测。
func fastProcessEnvMap() map[string]string {
	raw := os.Environ()
	out := make(map[string]string, len(raw)+9)
	for _, item := range raw {
		if k, v, ok := strings.Cut(item, "="); ok && k != "" {
			out[k] = v
		}
	}
	sandbox.SanitizeEnvMap(out)
	for k, v := range map[string]string{
		"TERM": "dumb", "NO_COLOR": "1", "GIT_PAGER": "cat", "PAGER": "cat",
		"GIT_EDITOR": "true", "GIT_TERMINAL_PROMPT": "0", "AWS_PAGER": "",
		"DEBIAN_FRONTEND": "noninteractive", "PYTHONIOENCODING": "utf-8",
	} {
		out[k] = v
	}
	return out
}

func envGetCaseAware(env map[string]string, key string, caseInsensitive bool) string {
	if !caseInsensitive {
		return env[key]
	}
	if v, ok := env[key]; ok {
		return v
	}
	for k, v := range env {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return ""
}

func isAbsForOS(p, goos string) bool {
	if goos == runtime.GOOS {
		return filepath.IsAbs(p)
	}
	if goos == "windows" {
		if len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
			return true
		}
		return strings.HasPrefix(p, `\\`)
	}
	return strings.HasPrefix(p, "/")
}

func baseNameForOS(p, goos string) string {
	if goos == runtime.GOOS {
		return filepath.Base(p)
	}
	if goos == "windows" {
		s := strings.TrimRight(p, `\/`)
		if idx := strings.LastIndexAny(s, `\/`); idx >= 0 {
			return s[idx+1:]
		}
		return s
	}
	return filepath.Base(p)
}

func splitPathListForOS(raw, goos string) []string {
	if goos == runtime.GOOS {
		return filepath.SplitList(raw)
	}
	sep := ":"
	if goos == "windows" {
		sep = ";"
	}
	if raw == "" {
		return nil
	}
	return strings.Split(raw, sep)
}
