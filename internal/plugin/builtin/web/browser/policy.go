// policy.go 实现纯标准库 Go 1.22 的地址安全分类、云元数据 SSRF 判定、Omnibox 解析、
// 搜索引擎模板构造、元素检视 Markdown 格式化及受控 UI 标识符归一化辅助函数。
package browser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type targetKind string

const (
	targetHTTP      targetKind = "http"
	targetLocalHTML targetKind = "local_html"

	defaultEngineID   = "bing"
	customEngineID    = "custom"
	defaultCustomTmpl = "https://www.bing.com/search?q=%s"
)

type searchEnginePreset struct {
	ID       string
	Name     string
	Template string
}

type classifiedTarget struct {
	kind          targetKind
	rawURL        string
	normalizedURL string
	origin        string
	host          string
	subject       string
	label         string
	isMetadata    bool
}

type schemeBlockedError struct {
	scheme string
	rawURL string
}

func (e *schemeBlockedError) Error() string {
	return fmt.Sprintf("内置浏览器仅放行 http/https 与本机单 .html 文件，协议 %q 已拦截。", e.scheme)
}

var (
	errEmptyTarget   = errors.New("browser: empty url or path")
	errPathTraversal = errors.New("browser: path traversal rejected")
	errInvalidLocal  = errors.New("browser: only local .html/.htm files are allowed")
	errMissingScheme = errors.New("browser: url missing scheme (expected http://, https://, or local .html path)")
)

func builtinSearchEngines() []searchEnginePreset {
	return []searchEnginePreset{
		{ID: "bing", Name: "Bing", Template: "https://www.bing.com/search?q=%s"},
		{ID: "google", Name: "Google", Template: "https://www.google.com/search?q=%s"},
		{ID: "duckduckgo", Name: "DuckDuckGo", Template: "https://duckduckgo.com/?q=%s"},
		{ID: "baidu", Name: "Baidu", Template: "https://www.baidu.com/s?wd=%s"},
	}
}

func defaultSettingsView() pluginapi.BrowserSettingsView {
	return pluginapi.BrowserSettingsView{
		DefaultOpenLinks: true,
		DefaultZoom:      1.0,
		SearchEngine:     defaultEngineID,
		Bookmarks:        []pluginapi.BrowserBookmarkView{},
		ChromeProfiles:   []pluginapi.BrowserChromeProfileView{},
	}
}

func normalizeSettingsView(st pluginapi.BrowserSettingsView) pluginapi.BrowserSettingsView {
	out := st
	if out.DefaultZoom <= 0 {
		out.DefaultZoom = 1.0
	} else if out.DefaultZoom < 0.5 {
		out.DefaultZoom = 0.5
	} else if out.DefaultZoom > 2.0 {
		out.DefaultZoom = 2.0
	}
	out.SearchEngine = strings.TrimSpace(strings.ToLower(out.SearchEngine))
	validEngine := out.SearchEngine == customEngineID
	for _, p := range builtinSearchEngines() {
		if p.ID == out.SearchEngine {
			validEngine = true
			break
		}
	}
	if !validEngine {
		out.SearchEngine = defaultEngineID
	}
	out.CustomSearchURL = strings.TrimSpace(out.CustomSearchURL)
	if out.SearchEngine == customEngineID && out.CustomSearchURL == "" {
		out.CustomSearchURL = defaultCustomTmpl
	}
	if out.Bookmarks == nil {
		out.Bookmarks = []pluginapi.BrowserBookmarkView{}
	}
	if out.ChromeProfiles == nil {
		out.ChromeProfiles = []pluginapi.BrowserChromeProfileView{}
	}
	return out
}

func buildSearchURL(ctx context.Context, cli *pluginsdk.WebBrowserClient, query string) (string, error) {
	// 起始页直接更新宿主设置，搜索时按当前选择生成地址，避免把查询发给缓存里的旧引擎。
	resp, err := cli.Settings(ctx, pluginapi.WebBrowserSettingsRequest{Op: "get"})
	if err != nil {
		return "", err
	}
	norm := normalizeSettingsView(resp.Settings)
	q := url.QueryEscape(strings.TrimSpace(query))
	tmpl := defaultCustomTmpl
	if norm.SearchEngine == customEngineID && norm.CustomSearchURL != "" {
		tmpl = norm.CustomSearchURL
	} else {
		for _, p := range builtinSearchEngines() {
			if p.ID == norm.SearchEngine {
				tmpl = p.Template
				break
			}
		}
	}
	switch {
	case strings.Contains(tmpl, "{query}"):
		return strings.ReplaceAll(tmpl, "{query}", q), nil
	case strings.Contains(tmpl, "%s"):
		return strings.ReplaceAll(tmpl, "%s", q), nil
	default:
		sep := "?"
		if strings.Contains(tmpl, "?") {
			sep = "&"
		}
		return tmpl + sep + "q=" + q, nil
	}
}

func classifyTarget(raw string) (classifiedTarget, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return classifiedTarget{}, errEmptyTarget
	}
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//") {
		return classifiedTarget{}, &schemeBlockedError{scheme: "unc", rawURL: trimmed}
	}
	if looksLikeLocalHTMLInput(trimmed) {
		return classifyLocalHTML(trimmed)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return classifiedTarget{}, fmt.Errorf("browser: invalid url: %w", err)
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	switch scheme {
	case "http", "https":
		host := strings.TrimSpace(parsed.Host)
		if host == "" {
			return classifiedTarget{}, fmt.Errorf("browser: url %q missing host", trimmed)
		}
		lowerHost := strings.ToLower(host)
		origin := scheme + "://" + lowerHost
		hostname := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
		return classifiedTarget{
			kind:          targetHTTP,
			rawURL:        trimmed,
			normalizedURL: parsed.String(),
			origin:        origin,
			host:          hostname,
			subject:       "browser:site:" + origin,
			label:         origin,
			isMetadata:    isCloudMetadataHost(hostname),
		}, nil
	case "file":
		return classifyLocalHTML(trimmed)
	case "":
		return classifiedTarget{}, errMissingScheme
	default:
		return classifiedTarget{}, &schemeBlockedError{scheme: scheme, rawURL: trimmed}
	}
}

func classifyLocalHTML(raw string) (classifiedTarget, error) {
	trimmed := strings.TrimSpace(raw)
	norm := strings.ReplaceAll(trimmed, "\\", "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return classifiedTarget{}, errPathTraversal
		}
	}
	low := strings.ToLower(norm)
	if !strings.HasSuffix(low, ".html") && !strings.HasSuffix(low, ".htm") {
		return classifiedTarget{}, errInvalidLocal
	}
	base := path.Base(strings.TrimPrefix(norm, "file://"))
	if base == "" || base == "." || base == "/" {
		base = trimmed
	}
	return classifiedTarget{
		kind:          targetLocalHTML,
		rawURL:        trimmed,
		normalizedURL: trimmed,
		origin:        trimmed,
		subject:       "browser:file:" + trimmed,
		label:         base,
	}, nil
}

func resolveOmniboxInput(ctx context.Context, cli *pluginsdk.WebBrowserClient, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errEmptyTarget
	}
	if looksLikeLocalHTMLInput(trimmed) || strings.HasPrefix(strings.ToLower(trimmed), "file://") {
		target, err := classifyLocalHTML(trimmed)
		if err != nil {
			return "", err
		}
		return target.normalizedURL, nil
	}
	if strings.Contains(trimmed, "://") || hasExplicitScheme(trimmed) {
		target, err := classifyTarget(trimmed)
		if err != nil {
			return "", err
		}
		return target.normalizedURL, nil
	}
	if !strings.ContainsAny(trimmed, " \t\r\n") && looksLikeHostOrLoopback(trimmed) {
		scheme := "https://"
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "localhost") ||
			strings.HasPrefix(lower, "127.0.0.1") ||
			strings.HasPrefix(lower, "[::1]") {
			scheme = "http://"
		}
		target, err := classifyTarget(scheme + trimmed)
		if err != nil {
			return "", err
		}
		return target.normalizedURL, nil
	}
	return buildSearchURL(ctx, cli, trimmed)
}

func normalizeOrigin(rawURL string) (scheme, origin, host string, ok bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", "", "", false
	}
	scheme = strings.ToLower(strings.TrimSpace(parsed.Scheme))
	if (scheme != "http" && scheme != "https") || strings.TrimSpace(parsed.Host) == "" {
		return "", "", "", false
	}
	origin = scheme + "://" + strings.ToLower(parsed.Host)
	host = strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	return scheme, origin, host, true
}

func isCloudMetadataURL(rawURL string) bool {
	_, _, host, ok := normalizeOrigin(rawURL)
	return ok && isCloudMetadataHost(host)
}

func isCloudMetadataHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(strings.Trim(host, "[]")))
	h = strings.TrimSuffix(h, ".")
	if h == "" {
		return false
	}
	switch h {
	case "metadata", "metadata.google.internal", "metadata.goog",
		"instance-data", "instance-data.ec2.internal",
		"metadata.azure.internal", "metadata.tencentyun.com", "metadata.aliyun.internal":
		return true
	}
	if strings.HasSuffix(h, ".metadata.internal") || strings.HasSuffix(h, ".metadata.google.internal") {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return isCloudMetadataAddr(addr)
	}
	if addr, ok := parseWHATWGIPv4(h); ok {
		return isCloudMetadataAddr(addr)
	}
	return false
}

func isCloudMetadataAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() {
		return true
	}
	if addr.Is4() {
		b := addr.As4()
		if (b[0] == 100 && b[1] == 100 && b[2] == 100 && b[3] == 200) ||
			(b[0] == 192 && b[1] == 0 && b[2] == 0 && b[3] == 192) {
			return true
		}
	}
	return addr.String() == "fd00:ec2::254"
}

func parseWHATWGIPv4(host string) (netip.Addr, bool) {
	parts := strings.Split(host, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	nums := make([]uint64, len(parts))
	for i, part := range parts {
		n, ok := parseWHATWGIPv4Number(part)
		if !ok {
			return netip.Addr{}, false
		}
		nums[i] = n
	}
	lastIdx := len(nums) - 1
	for i := 0; i < lastIdx; i++ {
		if nums[i] > 255 {
			return netip.Addr{}, false
		}
	}
	maxLast := uint64(1) << (8 * uint(5-len(nums)))
	if nums[lastIdx] >= maxLast {
		return netip.Addr{}, false
	}
	var ip uint32
	for i := 0; i < lastIdx; i++ {
		ip += uint32(nums[i]) << (8 * uint(3-i))
	}
	ip += uint32(nums[lastIdx])
	return netip.AddrFrom4([4]byte{byte(ip >> 24), byte(ip >> 16), byte(ip >> 8), byte(ip)}), true
}

func parseWHATWGIPv4Number(part string) (uint64, bool) {
	if part == "" {
		return 0, false
	}
	base := 10
	digits := part
	if strings.HasPrefix(part, "0x") {
		base = 16
		digits = part[2:]
		if digits == "" {
			return 0, true
		}
	} else if len(part) > 1 && part[0] == '0' {
		base = 8
		digits = part[1:]
	}
	for i := 0; i < len(digits); i++ {
		c := digits[i]
		switch base {
		case 8:
			if c < '0' || c > '7' {
				return 0, false
			}
		case 10:
			if c < '0' || c > '9' {
				return 0, false
			}
		case 16:
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				return 0, false
			}
		}
	}
	v, err := strconv.ParseUint(digits, base, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func looksLikeLocalHTMLInput(s string) bool {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, `\\`) || strings.HasPrefix(trimmed, "//") {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "file://") {
		return true
	}
	if strings.HasPrefix(trimmed, "~/") ||
		strings.HasPrefix(trimmed, "./") ||
		strings.HasPrefix(trimmed, "../") ||
		strings.HasPrefix(trimmed, "/") {
		return true
	}
	if len(trimmed) >= 3 &&
		((trimmed[0] >= 'a' && trimmed[0] <= 'z') || (trimmed[0] >= 'A' && trimmed[0] <= 'Z')) &&
		trimmed[1] == ':' && (trimmed[2] == '\\' || trimmed[2] == '/') {
		return true
	}
	return !strings.Contains(trimmed, "://") &&
		(strings.HasSuffix(lower, ".html") || strings.HasSuffix(lower, ".htm"))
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
	if len(rest) > 0 && rest[0] >= '0' && rest[0] <= '9' {
		return false
	}
	return true
}

func looksLikeHostOrLoopback(s string) bool {
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "localhost") ||
		strings.HasPrefix(lower, "127.0.0.1") ||
		strings.HasPrefix(lower, "[::1]") {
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

// formatInspectPrompt 将元素检视捕获视图格式化为面向 Agent 草稿的紧凑 Markdown 上下文块。
func formatInspectPrompt(cap *pluginapi.BrowserInspectCaptureView) string {
	if cap == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("请参考我在内置浏览器中选中的页面元素：\n")
	if u := strings.TrimSpace(cap.URL); u != "" {
		fmt.Fprintf(&b, "- 页面地址：%s\n", u)
	}
	if t := strings.TrimSpace(cap.Title); t != "" {
		fmt.Fprintf(&b, "- 页面标题：%s\n", t)
	}
	if sel := strings.TrimSpace(cap.Selector); sel != "" {
		fmt.Fprintf(&b, "- CSS 选择器：`%s`\n", sel)
	}
	if tag := strings.TrimSpace(cap.Tag); tag != "" {
		fmt.Fprintf(&b, "- 元素标签：`<%s>`\n", tag)
	}
	if text := strings.TrimSpace(cap.Text); text != "" {
		fmt.Fprintf(&b, "- 文本内容：%s\n", sanitizeSingleLine(text, 240))
	}
	if len(cap.Styles) > 0 {
		keys := make([]string, 0, len(cap.Styles))
		for k := range cap.Styles {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var pairs []string
		for _, k := range keys {
			if v := strings.TrimSpace(cap.Styles[k]); v != "" {
				pairs = append(pairs, fmt.Sprintf("%s: %s", k, v))
			}
		}
		if len(pairs) > 0 {
			fmt.Fprintf(&b, "- 计算样式：`%s`\n", strings.Join(pairs, "; "))
		}
	}
	if html := strings.TrimSpace(cap.OuterHTML); html != "" {
		fmt.Fprintf(&b, "\n```html\n%s\n```\n", html)
	}
	return b.String()
}

func shortControlHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

func startPaneItemID(sessionID string) string {
	const prefix = "browser-links-"
	raw := strings.TrimSpace(sessionID)
	if raw == "" {
		return StartPaneSlotID
	}
	candidate := prefix + raw
	if isValidUIID(candidate) {
		return candidate
	}
	var b strings.Builder
	b.WriteString(prefix)
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_', c == '-':
			b.WriteByte(c)
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c + ('a' - 'A'))
		default:
			b.WriteByte('-')
		}
	}
	suffix := "-" + shortControlHash(raw)[:8]
	sanitized := b.String()
	maxBase := uischema.MaxIDLen - len(suffix)
	if len(sanitized) > maxBase {
		sanitized = sanitized[:maxBase]
	}
	return sanitized + suffix
}

func isValidUIID(s string) bool {
	if len(s) == 0 || len(s) > uischema.MaxIDLen || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func sanitizeSingleLine(s string, maxRunes int) string {
	var b strings.Builder
	prevSpace := true
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == ' ' || r == '\t' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return truncateRunes(strings.TrimSpace(b.String()), maxRunes)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= maxRunes {
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
