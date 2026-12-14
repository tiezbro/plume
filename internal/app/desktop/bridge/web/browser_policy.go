// browser_policy.go 实现内置浏览器与本地单 .html 的协议安全校验、防穿越与敏感路径拦截、
// 云元数据/私网/跨源导航守卫、外链协议白名单与 URL 规范化。
package web

import (
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"plume/internal/core/workspace"
)

const (
	// BrowserPluginID 是内置浏览器插件的保留标识。
	BrowserPluginID = "plume.browser"
	// BrowserPanelKind 是内置浏览器在右侧多标签面板中的面板类型标识。
	BrowserPanelKind = "browser"
	// LocalScheme 是受控服务本机单 .html 文件的自定义 WebView 协议名。
	LocalScheme = "plume-local"

	// MaxTabsPerSession 限制单个会话内最多同时打开的标签页数量。
	MaxTabsPerSession = 20
	// MaxWarmSessions 限制后台保活的最近使用会话数量（不含当前轮正在使用浏览器的会话）。
	MaxWarmSessions = 3
	// DefaultReadChars 是单次读取正文默认返回字符上限。
	DefaultReadChars = 8000
	// MaxReadChars 是单次读取正文允许的最大字符上限。
	MaxReadChars = 40000
	// MaxInteractiveElements 是单次返回页面可操作元素的硬上限。
	MaxInteractiveElements = 120
	// DefaultStableWaitMs 是等待正文稳定的默认最大时长（5 秒）。
	DefaultStableWaitMs = 5000
	// MaxActSteps 限制单次批量动作流水线最多包含的步骤数。
	MaxActSteps = 20
	// DefaultWaitForTimeoutMs 是 wait_for 条件等待默认超时时长（5 秒）。
	DefaultWaitForTimeoutMs = 5000
	// MaxWaitForTimeoutMs 是 wait_for 条件等待允许的最大超时时长（10 秒）。
	MaxWaitForTimeoutMs = 10000
)

// TargetKind 表示通过安全策略校验后的目标类型。
type TargetKind string

const (
	TargetHTTP      TargetKind = "http"
	TargetLocalHTML TargetKind = "local_html"
)

// ResolvedTarget 描述一条通过策略校验、可直接打开或授权的目标。
type ResolvedTarget struct {
	Kind            TargetKind
	URL             string
	LocalPath       string
	ApprovalSubject string
	DisplayLabel    string
	AllowedRoots    []string
}

// SchemeBlockedError 表示目标 URL 协议不被内置浏览器放行。
type SchemeBlockedError struct {
	Scheme string
	RawURL string
}

func (e *SchemeBlockedError) Error() string {
	return fmt.Sprintf("内置浏览器仅放行 http/https 与本机单 .html 文件，协议 %q 已拦截。", e.Scheme)
}

var (
	// ErrEmptyTarget 表示地址或路径为空。
	ErrEmptyTarget = errors.New("browser: empty url or path")
	// ErrInvalidLocalHTML 表示本机文件不存在、不是常规 .html/.htm 文件或路径非法。
	ErrInvalidLocalHTML = errors.New("browser: only existing single local .html/.htm files are allowed")
	// ErrSensitivePath 表示本机路径命中系统敏感目录、密钥目录或应用私有配置目录。
	ErrSensitivePath = errors.New("browser: local path targets a protected or sensitive location")
	// ErrPathTraversal 表示路径包含非法目录穿越。
	ErrPathTraversal = errors.New("browser: path traversal rejected")
	// ErrTabNotFound 表示目标标签页不存在。
	ErrTabNotFound = errors.New("browser: tab not found")
	// ErrTabLimitReached 表示当前会话已达到每会话 20 页上限。
	ErrTabLimitReached = fmt.Errorf("browser: tab limit reached (max %d per session)", MaxTabsPerSession)
	// ErrDriverUnavailable 表示底层 WebView 驱动不可用。
	ErrDriverUnavailable = errors.New("browser: webview driver unavailable")
)

// PolicyOptions 配置路径解析与敏感目录拦截上下文。
type PolicyOptions struct {
	CWD        string
	HomeDir    string
	DataDir    string
	ExtraRoots []string
}

// ResolveTarget 校验并归一化 URL 或本地单 .html 路径（仅放行 http/https 与单 .html/.htm）。
func ResolveTarget(raw string, opts PolicyOptions) (ResolvedTarget, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ResolvedTarget{}, ErrEmptyTarget
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//") {
		return ResolvedTarget{}, &SchemeBlockedError{Scheme: "unc", RawURL: trimmed}
	}
	if looksLikeLocalHTMLInput(trimmed) {
		return resolveLocalHTML(trimmed, opts)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return ResolvedTarget{}, fmt.Errorf("browser: invalid url: %w", err)
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	switch scheme {
	case "http", "https":
		if strings.TrimSpace(parsed.Host) == "" {
			return ResolvedTarget{}, fmt.Errorf("browser: url %q missing host", trimmed)
		}
		origin := scheme + "://" + strings.ToLower(parsed.Host)
		return ResolvedTarget{
			Kind: TargetHTTP, URL: parsed.String(),
			ApprovalSubject: "browser:site:" + origin, DisplayLabel: origin,
		}, nil
	case "file":
		return resolveLocalHTML(trimmed, opts)
	case "":
		return ResolvedTarget{}, fmt.Errorf("browser: url %q missing scheme", trimmed)
	default:
		return ResolvedTarget{}, &SchemeBlockedError{Scheme: scheme, RawURL: trimmed}
	}
}

// ResolveOmniboxInput 把地址栏用户输入解析为可导航目标或默认搜索引擎查询。
func ResolveOmniboxInput(raw string, st BrowserSettings, opts PolicyOptions) (ResolvedTarget, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ResolvedTarget{}, ErrEmptyTarget
	}
	if looksLikeLocalHTMLInput(trimmed) || strings.HasPrefix(strings.ToLower(trimmed), "file://") {
		return resolveLocalHTML(trimmed, opts)
	}
	if strings.Contains(trimmed, "://") || hasExplicitScheme(trimmed) {
		return ResolveTarget(trimmed, opts)
	}
	if !strings.ContainsAny(trimmed, " \t\r\n") && looksLikeHostOrLoopback(trimmed) {
		scheme := "https://"
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "localhost") || strings.HasPrefix(lower, "127.0.0.1") || strings.HasPrefix(lower, "[::1]") {
			scheme = "http://"
		}
		return ResolveTarget(scheme+trimmed, opts)
	}
	return ResolveTarget(st.SearchURL(trimmed), opts)
}

// ValidateLocalHTMLReopen 供 plume-local 协议每次读盘前复核规范路径的扩展名、敏感目录与工作区边界。
func ValidateLocalHTMLReopen(realPath string, opts PolicyOptions) error {
	clean := filepath.Clean(strings.TrimSpace(realPath))
	if clean == "" {
		return ErrInvalidLocalHTML
	}
	ext := strings.ToLower(filepath.Ext(clean))
	if ext != ".html" && ext != ".htm" {
		return ErrInvalidLocalHTML
	}
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if isSensitiveLocalPath(clean, home, opts.DataDir) {
		return ErrSensitivePath
	}
	if strings.TrimSpace(opts.CWD) != "" || len(opts.ExtraRoots) > 0 {
		roots := make([]string, 0, 1+len(opts.ExtraRoots))
		if strings.TrimSpace(opts.CWD) != "" {
			roots = append(roots, opts.CWD)
		}
		roots = append(roots, opts.ExtraRoots...)
		if !workspace.IsPathWithinAny(clean, roots) {
			return ErrPathTraversal
		}
	}
	return nil
}

// ValidateLocalHTMLPath 校验交互网页预览引用的本机单 .html/.htm 文件路径。
func ValidateLocalHTMLPath(rawPath, cwd, dataDir string) (string, error) {
	return ValidateLocalHTMLPathWithRoots(rawPath, cwd, dataDir, nil)
}

// ValidateLocalHTMLPathWithRoots 校验预览引用的本机单 .html/.htm 路径并强制限制在 cwd+extraRoots 边界内。
func ValidateLocalHTMLPathWithRoots(rawPath, cwd, dataDir string, extraRoots []string) (string, error) {
	roots := normalizePolicyRoots(PolicyOptions{CWD: cwd, ExtraRoots: extraRoots})
	if len(roots) == 0 {
		return "", ErrLocalHTMLRejected
	}
	target, err := resolveLocalHTML(rawPath, PolicyOptions{CWD: cwd, DataDir: dataDir, ExtraRoots: extraRoots})
	if err != nil {
		return "", ErrLocalHTMLRejected
	}
	return target.LocalPath, nil
}

// RevalidateLocalHTMLFile 在每次读盘前用 os.Lstat + EvalSymlinks + 敏感路径/边界复核 + f.Stat 同文件校验防软链 TOCTOU。
func RevalidateLocalHTMLFile(filePath, dataDir string, allowedRoots []string) ([]byte, error) {
	clean := filepath.Clean(strings.TrimSpace(filePath))
	if clean == "" {
		return nil, ErrLocalHTMLRejected
	}
	linfo, err := os.Lstat(clean)
	if err != nil {
		return nil, err
	}
	if linfo.Mode()&os.ModeSymlink != 0 || linfo.IsDir() || !linfo.Mode().IsRegular() {
		return nil, ErrLocalHTMLRejected
	}
	realPath, err := filepath.EvalSymlinks(clean)
	if err != nil || filepath.Clean(realPath) != clean {
		return nil, ErrLocalHTMLRejected
	}
	realPath = filepath.Clean(realPath)
	if err := ValidateLocalHTMLReopen(realPath, PolicyOptions{DataDir: dataDir, ExtraRoots: allowedRoots}); err != nil {
		return nil, ErrLocalHTMLRejected
	}
	f, err := os.Open(realPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	finfo, err := f.Stat()
	if err != nil || finfo.Mode()&os.ModeSymlink != 0 || finfo.IsDir() || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return nil, ErrLocalHTMLRejected
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxLocalHTMLBytes+1))
	if err != nil || len(raw) > maxLocalHTMLBytes {
		return nil, ErrLocalHTMLRejected
	}
	return raw, nil
}

func looksLikeLocalHTMLInput(s string) bool {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//") {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "file://") ||
		strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, "./") ||
		strings.HasPrefix(trimmed, "../") || strings.HasPrefix(trimmed, "/") {
		return true
	}
	if len(trimmed) >= 3 &&
		((trimmed[0] >= 'a' && trimmed[0] <= 'z') || (trimmed[0] >= 'A' && trimmed[0] <= 'Z')) &&
		trimmed[1] == ':' && (trimmed[2] == '\\' || trimmed[2] == '/') {
		return true
	}
	return !strings.Contains(trimmed, "://") && (strings.HasSuffix(lower, ".html") || strings.HasSuffix(lower, ".htm"))
}

func resolveLocalHTML(raw string, opts PolicyOptions) (ResolvedTarget, error) {
	rawPath := strings.TrimSpace(raw)
	if strings.HasPrefix(rawPath, `\\`) || strings.HasPrefix(rawPath, "//") {
		return ResolvedTarget{}, &SchemeBlockedError{Scheme: "unc", RawURL: rawPath}
	}
	if strings.HasPrefix(strings.ToLower(rawPath), "file://") {
		extracted, ok := extractFileURLPath(rawPath)
		if !ok {
			return ResolvedTarget{}, ErrInvalidLocalHTML
		}
		rawPath = extracted
	}
	if hasRawTraversalSegment(rawPath) {
		return ResolvedTarget{}, ErrPathTraversal
	}
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if strings.HasPrefix(rawPath, "~/") || rawPath == "~" {
		if home == "" {
			return ResolvedTarget{}, ErrInvalidLocalHTML
		}
		rawPath = filepath.Join(home, strings.TrimPrefix(rawPath, "~/"))
	} else if !filepath.IsAbs(rawPath) {
		base := strings.TrimSpace(opts.CWD)
		if base == "" {
			return ResolvedTarget{}, ErrInvalidLocalHTML
		}
		rawPath = filepath.Join(base, rawPath)
	}
	cleaned := filepath.Clean(rawPath)
	ext := strings.ToLower(filepath.Ext(cleaned))
	if ext != ".html" && ext != ".htm" {
		return ResolvedTarget{}, ErrInvalidLocalHTML
	}
	info, err := os.Stat(cleaned)
	if err != nil || info.IsDir() || !info.Mode().IsRegular() {
		return ResolvedTarget{}, ErrInvalidLocalHTML
	}
	realPath, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		return ResolvedTarget{}, ErrInvalidLocalHTML
	}
	realPath = filepath.Clean(realPath)
	if err := ValidateLocalHTMLReopen(realPath, opts); err != nil {
		return ResolvedTarget{}, err
	}
	fileURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(realPath)}).String()
	return ResolvedTarget{
		Kind: TargetLocalHTML, URL: fileURL, LocalPath: realPath,
		ApprovalSubject: "browser:file:" + realPath, DisplayLabel: filepath.Base(realPath),
		AllowedRoots: normalizePolicyRoots(opts),
	}, nil
}

func extractFileURLPath(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "file") {
		return "", false
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", false
	}
	unescaped, err := url.PathUnescape(u.Path)
	if err != nil || strings.TrimSpace(unescaped) == "" {
		return "", false
	}
	if runtime.GOOS == "windows" && len(unescaped) >= 3 && unescaped[0] == '/' && unescaped[2] == ':' {
		unescaped = unescaped[1:]
	}
	return unescaped, true
}

func normalizePolicyRoots(opts PolicyOptions) []string {
	var roots []string
	add := func(r string) {
		if c := workspace.CanonicalizePath(r); c != "" && !slices.Contains(roots, c) {
			roots = append(roots, c)
		}
	}
	add(opts.CWD)
	for _, r := range opts.ExtraRoots {
		add(r)
	}
	return roots
}

func hasRawTraversalSegment(p string) bool {
	for _, seg := range strings.Split(strings.ReplaceAll(p, "\\", "/"), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isSensitiveLocalPath(realPath, homeDir, dataDir string) bool {
	canonTarget := workspace.CanonicalizePath(realPath)
	if workspace.IsSecretPath(canonTarget) {
		return true
	}
	slashed := strings.ToLower(filepath.ToSlash(canonTarget))
	for _, pfx := range []string{
		"/etc/", "/private/etc/", "/var/db/", "/private/var/db/",
		"/system/", "/library/keychains/", "/proc/", "/sys/", "/dev/",
	} {
		if strings.HasPrefix(slashed, pfx) {
			return true
		}
	}
	if strings.TrimSpace(homeDir) != "" {
		h := strings.TrimRight(strings.ToLower(filepath.ToSlash(workspace.CanonicalizePath(homeDir))), "/")
		for _, sub := range []string{
			"/.ssh/", "/.aws/", "/.gnupg/", "/.kube/", "/.config/gcloud/",
			"/.config/google-chrome/", "/.config/chromium/",
			"/library/keychains/", "/library/application support/google/chrome/",
			"/library/cookies/", "/library/safari/", "/appdata/local/google/chrome/",
		} {
			if strings.HasPrefix(slashed, h+sub) {
				return true
			}
		}
	}
	return strings.TrimSpace(dataDir) != "" && workspace.IsPathWithinAny(canonTarget, []string{dataDir})
}

func hasExplicitScheme(s string) bool {
	idx := strings.IndexByte(s, ':')
	if idx <= 0 {
		return false
	}
	for i := 0; i < idx; i++ {
		ch := s[i]
		isLetter := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
		isRest := isLetter || (ch >= '0' && ch <= '9') || ch == '+' || ch == '-' || ch == '.'
		if (i == 0 && !isLetter) || (i > 0 && !isRest) {
			return false
		}
	}
	rest := s[idx+1:]
	return !(len(rest) > 0 && rest[0] >= '0' && rest[0] <= '9')
}

func looksLikeHostOrLoopback(s string) bool {
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "localhost") || strings.HasPrefix(lower, "127.0.0.1") || strings.HasPrefix(lower, "[::1]") {
		return true
	}
	host := s
	if slash := strings.IndexByte(host, '/'); slash >= 0 {
		host = host[:slash]
	}
	if colon := strings.LastIndexByte(host, ':'); colon >= 0 {
		host = host[:colon]
	}
	dot := strings.LastIndexByte(host, '.')
	return dot > 0 && dot < len(host)-1 && len(host)-dot-1 >= 2
}

// NormalizeOrigin 提取并规范化 http/https URL 的 origin（小写并去除默认端口）与纯主机名。
func NormalizeOrigin(rawURL string) (scheme, origin, host string, ok bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", "", "", false
	}
	s := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	if s != "http" && s != "https" {
		return "", "", "", false
	}
	h := strings.ToLower(strings.TrimSpace(parsed.Host))
	if h == "" {
		return "", "", "", false
	}
	if (s == "http" && strings.HasSuffix(h, ":80")) || (s == "https" && strings.HasSuffix(h, ":443")) {
		h = h[:strings.LastIndex(h, ":")]
	}
	return s, s + "://" + h, strings.ToLower(strings.TrimSpace(parsed.Hostname())), true
}

// IsPrivateOrLoopbackHost 判断主机名或 IP 是否属于回环、内网私网、链路本地或未指定地址。
func IsPrivateOrLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(strings.Trim(host, "[]")))
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		addr = addr.Unmap()
		return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified()
	}
	return false
}

// CheckAgentNavigation 校验 Agent 模式下的页面导航是否被允许（拦截未获批跨源、私网/回环与非 http/https）。
func CheckAgentNavigation(currentURL, nextURL string, isApproved func(origin string) bool) (bool, string) {
	trimmed := strings.TrimSpace(nextURL)
	lower := strings.ToLower(trimmed)
	if trimmed == "" || lower == "about:blank" || lower == "about:srcdoc" {
		return true, ""
	}
	if strings.HasPrefix(lower, LocalScheme+"://") {
		curLower := strings.ToLower(strings.TrimSpace(currentURL))
		if strings.HasPrefix(curLower, LocalScheme+"://") {
			curU, err1 := url.Parse(curLower)
			nextU, err2 := url.Parse(lower)
			if err1 == nil && err2 == nil && curU.Host != "" && curU.Host == nextU.Host {
				return true, ""
			}
		}
		return false, "跨源跳转至本地受控协议已被拦截，请通过 browser_open 重新审批后访问"
	}
	_, nextOrigin, nextHost, ok := NormalizeOrigin(trimmed)
	if !ok {
		return false, fmt.Sprintf("Agent 模式下禁止跳转至非 http/https 地址 %q", trimmed)
	}
	if IsCloudMetadataHost(nextHost) {
		return false, fmt.Sprintf("已拦截跳转至云元数据/高危保留地址 %s", nextOrigin)
	}
	if _, curOrigin, _, curOK := NormalizeOrigin(currentURL); curOK && (curOrigin == nextOrigin || isCanonicalMirrorOrigin(curOrigin, nextOrigin)) {
		return true, ""
	}
	if isApproved != nil && isApproved(nextOrigin) {
		return true, ""
	}
	if IsPrivateOrLoopbackHost(nextHost) {
		return false, fmt.Sprintf("已拦截跨源跳转至私网/回环地址 %s：该站点未获审批", nextOrigin)
	}
	return false, fmt.Sprintf("已拦截未获批的跨源跳转至 %s，请先向用户审批后再访问", nextOrigin)
}

func isCanonicalMirrorOrigin(fromOrigin, toOrigin string) bool {
	fromScheme, _, fromHost, ok1 := NormalizeOrigin(fromOrigin)
	toScheme, _, toHost, ok2 := NormalizeOrigin(toOrigin)
	if !ok1 || !ok2 || IsPrivateOrLoopbackHost(fromHost) || IsPrivateOrLoopbackHost(toHost) {
		return false
	}
	if fromScheme == "https" && toScheme != "https" {
		return false
	}
	fromURL, err1 := url.Parse(fromOrigin)
	toURL, err2 := url.Parse(toOrigin)
	if err1 != nil || err2 != nil || fromURL.Port() != toURL.Port() {
		return false
	}
	if strings.TrimPrefix(fromHost, "www.") == strings.TrimPrefix(toHost, "www.") {
		return true
	}
	if toScheme == "https" && isBingOfficialHost(fromHost) && isBingOfficialHost(toHost) {
		return true
	}
	return toScheme == "https" && sameWikipediaLangHost(fromHost, toHost)
}

func isBingOfficialHost(host string) bool {
	switch host {
	case "bing.com", "www.bing.com", "cn.bing.com", "global.bing.com":
		return true
	default:
		return false
	}
}

func sameWikipediaLangHost(a, b string) bool {
	norm := func(h string) (string, bool) {
		if !strings.HasSuffix(h, ".wikipedia.org") {
			return "", false
		}
		pfx := strings.TrimSuffix(strings.TrimSuffix(h, ".wikipedia.org"), ".m")
		return pfx, pfx != "" && !strings.Contains(pfx, ".")
	}
	la, ok1 := norm(a)
	lb, ok2 := norm(b)
	return ok1 && ok2 && la == lb
}

// ValidateOpenURLScheme 校验外链路由协议白名单（仅放行 http/https 与本地单 .html 候选）。
func ValidateOpenURLScheme(rawURL string) (scheme string, isLocalCandidate bool, err error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", false, ErrEmptyTarget
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//") {
		return "unc", false, &SchemeBlockedError{Scheme: "unc", RawURL: trimmed}
	}
	if looksLikeLocalHTMLInput(trimmed) {
		return "file", true, nil
	}
	parsed, pErr := url.Parse(trimmed)
	if pErr != nil {
		return "", false, fmt.Errorf("browser: invalid url: %w", pErr)
	}
	s := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	if s == "http" || s == "https" {
		if strings.TrimSpace(parsed.Host) == "" {
			return s, false, fmt.Errorf("browser: url %q missing host", trimmed)
		}
		return s, false, nil
	}
	return s, false, &SchemeBlockedError{Scheme: s, RawURL: trimmed}
}

// ShouldRouteExternalLinkInApp 判断应用内点击的外链是否应路由到内置浏览器。
func ShouldRouteExternalLinkInApp(rawURL string, st BrowserSettings, forceExternal bool) bool {
	if forceExternal || !st.DefaultOpenLinks {
		return false
	}
	_, _, _, ok := NormalizeOrigin(rawURL)
	return ok
}

// CanonicalURLKey 返回用于单会话同页去重的规范化键。
func CanonicalURLKey(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Host)
	if (scheme == "http" && strings.HasSuffix(host, ":80")) || (scheme == "https" && strings.HasSuffix(host, ":443")) {
		host = host[:strings.LastIndex(host, ":")]
	}
	parsed.Scheme = scheme
	parsed.Host = host
	if parsed.Path == "/" {
		parsed.Path = ""
	}
	return parsed.String()
}
