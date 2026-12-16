// panel_context.go 在 UI 主线程发轮前一次性采样当前会话右侧工作区面板（含独立弹出窗）的全部内容与状态，
// 脱敏并编码为紧凑的 <workspace_panel_state> 动态上下文块，严禁在后台协程访问 *state.App，也绝不污染静态 SystemPrompt。
package turnctl

import (
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strings"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
)

const (
	maxPanelContextTabs        = 16
	maxPanelContextBrowserTabs = 12
	maxPanelContextURLLen      = 200
	maxPanelContextTitleLen    = 96
	canonicalBrowserPanelKind  = "ext:plume.browser:browser-panel"
)

// BrowserPanelTabSnapshot 是暴露给 turnctl 的内置浏览器网页标签只读值快照。
type BrowserPanelTabSnapshot = turnhost.BrowserPanelTabSnapshot

// WorkspacePanelTabSnapshot 描述单个工作区面板标签页在发轮前采样的只读摘要。
type WorkspacePanelTabSnapshot = turnhost.WorkspacePanelTabSnapshot

// WorkspacePanelStateSnapshot 描述指定会话右侧工作区面板与关联弹出窗的只读聚合快照。
type WorkspacePanelStateSnapshot = turnhost.WorkspacePanelStateSnapshot

var sensitiveQueryKeySubstrings = []string{
	"token", "auth", "key", "secret", "password", "passwd", "pwd",
	"session", "sid", "cookie", "sig", "signature", "jwt", "credential", "code",
}

func isSensitiveQueryKey(k string) bool {
	lk := strings.ToLower(strings.TrimSpace(k))
	if lk == "" {
		return false
	}
	for _, sub := range sensitiveQueryKeySubstrings {
		if strings.Contains(lk, sub) {
			return true
		}
	}
	return false
}

// sanitizePanelURL 清除 URL 中的凭据 userinfo、屏蔽敏感 query/fragment 参数并遮盖本地私有协议，防止向模型泄漏令牌或本机路径。
func sanitizePanelURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return truncateSingleLine(trimmed, maxPanelContextURLLen)
	}
	// 因为 plume-local 含随机访问令牌、file:// 暴露本机目录路径，所以严禁把原始地址传给模型。
	if strings.EqualFold(u.Scheme, "plume-local") {
		return "[local-html]"
	}
	if strings.EqualFold(u.Scheme, "file") {
		base := strings.TrimSpace(filepath.Base(u.Path))
		if base == "" || base == "." || base == "/" || base == string(filepath.Separator) {
			return "[local-file]"
		}
		return "local:" + truncateSingleLine(base, maxPanelContextTitleLen)
	}
	u.User = nil
	if u.RawQuery != "" {
		q := u.Query()
		keys := make([]string, 0, len(q))
		for k := range q {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			if isSensitiveQueryKey(k) {
				parts = append(parts, url.QueryEscape(k)+"=[REDACTED]")
				continue
			}
			for _, v := range q[k] {
				parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(v))
			}
		}
		u.RawQuery = strings.Join(parts, "&")
	}
	sanitizedFrag := ""
	if u.Fragment != "" && strings.Contains(u.Fragment, "=") {
		if masked, changed := sanitizeFragmentParams(u.Fragment); changed {
			// 因为 url.URL.String 会把 Fragment 里的 `[` / `]` 百分号转义，所以脱敏后单独拼接以与 query 的 [REDACTED] 保持一致。
			u.Fragment = ""
			u.RawFragment = ""
			sanitizedFrag = masked
		}
	}
	res := u.String()
	if sanitizedFrag != "" {
		res += "#" + sanitizedFrag
	}
	return truncateSingleLine(res, maxPanelContextURLLen)
}

func sanitizeFragmentParams(frag string) (string, bool) {
	segs := strings.Split(frag, "&")
	changed := false
	for i, seg := range segs {
		k, _, ok := strings.Cut(seg, "=")
		if !ok {
			continue
		}
		decodedKey, err := url.QueryUnescape(k)
		if err != nil {
			decodedKey = k
		}
		if isSensitiveQueryKey(decodedKey) {
			segs[i] = k + "=[REDACTED]"
			changed = true
		}
	}
	if !changed {
		return frag, false
	}
	return strings.Join(segs, "&"), true
}

func truncateSingleLine(s string, maxRunes int) string {
	cleaned := strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if maxRunes <= 0 {
		return cleaned
	}
	runes := []rune(cleaned)
	if len(runes) <= maxRunes {
		return cleaned
	}
	return string(runes[:maxRunes-1]) + "…"
}

func isBrowserPanelKind(kind state.PanelTabKind) bool {
	k := strings.TrimSpace(string(kind))
	return k == "browser" || k == canonicalBrowserPanelKind
}

func formatBrowserTabLines(webTabs []BrowserPanelTabSnapshot) []string {
	if len(webTabs) == 0 {
		return nil
	}
	limit := min(len(webTabs), maxPanelContextBrowserTabs)
	lines := make([]string, 0, limit+1)
	for i := 0; i < limit; i++ {
		wt := webTabs[i]
		var tags []string
		if wt.Active {
			tags = append(tags, "active")
		}
		if wt.Loading {
			tags = append(tags, "loading")
		}
		if wt.AgentCount > 0 {
			tags = append(tags, fmt.Sprintf("agents=%d", wt.AgentCount))
		}
		tagStr := ""
		if len(tags) > 0 {
			tagStr = " [" + strings.Join(tags, ",") + "]"
		}
		loc := sanitizePanelURL(wt.URL)
		if wt.LocalPath != "" {
			loc = "local:" + filepath.Base(wt.LocalPath)
		}
		title := truncateSingleLine(wt.Title, maxPanelContextTitleLen)
		vp := wt.ViewportLabel
		if vp == "" {
			vp = "responsive"
		}
		line := fmt.Sprintf("   - tabId=%s%s %q %s (viewport: %s)", wt.TabID, tagStr, title, loc, vp)
		lines = append(lines, line)
	}
	if len(webTabs) > limit {
		lines = append(lines, fmt.Sprintf("   - ... (%d more web tabs)", len(webTabs)-limit))
	}
	return lines
}

func describePanelTabLine(tab WorkspacePanelTabSnapshot, webTabs []BrowserPanelTabSnapshot) (string, []string) {
	var badges []string
	if tab.Active {
		badges = append(badges, "active")
	}
	if tab.Popout {
		badges = append(badges, "popout")
	}
	prefix := ""
	if len(badges) > 0 {
		prefix = "[" + strings.Join(badges, ",") + "] "
	}

	switch {
	case tab.Kind == state.PanelStart:
		return prefix + "start (panel launcher)", nil
	case isBrowserPanelKind(tab.Kind):
		if len(webTabs) == 0 {
			return prefix + "browser (no web tabs open)", nil
		}
		return fmt.Sprintf("%sbrowser (%d web tab(s)):", prefix, len(webTabs)), formatBrowserTabLines(webTabs)
	case tab.Kind == state.PanelPreview:
		mode := strings.TrimSpace(tab.PreviewMode)
		p := strings.TrimSpace(tab.PreviewPath)
		if mode == "" && p == "" {
			return prefix + "preview (empty)", nil
		}
		if mode == "" {
			mode = "file"
		}
		if p == "" {
			return fmt.Sprintf("%spreview (mode=%s)", prefix, mode), nil
		}
		return fmt.Sprintf("%spreview: path=%q mode=%s", prefix, p, mode), nil
	case tab.Kind == state.PanelFiles:
		var parts []string
		if r := strings.TrimSpace(tab.FilesRoot); r != "" {
			parts = append(parts, fmt.Sprintf("root=%q", r))
		}
		if sel := strings.TrimSpace(tab.FilesSelected); sel != "" {
			parts = append(parts, fmt.Sprintf("selected=%q", sel))
		}
		if q := strings.TrimSpace(tab.FilesQuery); q != "" {
			parts = append(parts, fmt.Sprintf("filter=%q", truncateSingleLine(q, 48)))
		}
		if len(parts) == 0 {
			return prefix + "files", nil
		}
		return prefix + "files: " + strings.Join(parts, " "), nil
	case tab.Kind == state.PanelTerminal:
		title := strings.TrimSpace(tab.Title)
		if title == "" {
			title = "Terminal"
		}
		status := strings.TrimSpace(tab.TerminalState)
		if status == "" {
			status = "running"
		}
		if dir := strings.TrimSpace(tab.TerminalCWD); dir != "" {
			return fmt.Sprintf("%sterminal: %q cwd=%q status=%s", prefix, truncateSingleLine(title, 48), dir, status), nil
		}
		return fmt.Sprintf("%sterminal: %q status=%s", prefix, truncateSingleLine(title, 48), status), nil
	case tab.Kind == state.PanelGit:
		if tab.GitNotRepo {
			return prefix + "git (not a git repository)", nil
		}
		branch := strings.TrimSpace(tab.GitBranch)
		if branch == "" {
			branch = "detached"
		}
		return fmt.Sprintf("%sgit: branch=%q changes=%d", prefix, branch, tab.GitChanges), nil
	default:
		kindStr := string(tab.Kind)
		title := strings.TrimSpace(tab.Title)
		if title != "" {
			return fmt.Sprintf("%s%s: %q", prefix, kindStr, truncateSingleLine(title, 64)), nil
		}
		return prefix + kindStr, nil
	}
}

// captureWorkspacePanelContextOnUI 须在 UI 主线程调用：将指定会话（含欢迎页草稿 ""）右侧工作区面板与
// 关联独立弹出窗的全部可见状态与内容拍成紧凑不可变字符串，供本轮动态注入模型上下文。
func (t *Controller) captureWorkspacePanelContextOnUI(_ *state.App, sessionID string) string {
	if t == nil {
		return ""
	}
	sid := strings.TrimSpace(sessionID)
	var snap WorkspacePanelStateSnapshot
	if t.SnapshotWorkspacePanelState != nil {
		snap = t.SnapshotWorkspacePanelState(sid)
	}
	var webTabs []BrowserPanelTabSnapshot
	if t.SnapshotBrowserPanelContext != nil {
		webTabs = t.SnapshotBrowserPanelContext(sid)
	}
	return formatWorkspacePanelContext(snap, webTabs)
}

func formatWorkspacePanelContext(snap WorkspacePanelStateSnapshot, webTabs []BrowserPanelTabSnapshot) string {
	if !snap.Open && len(snap.Tabs) == 0 && len(snap.PopoutTabs) == 0 && len(webTabs) == 0 {
		return ""
	}

	panelStatus := "collapsed"
	if snap.Open {
		if snap.Maximized {
			panelStatus = "maximized"
		} else {
			panelStatus = "open"
		}
	}

	var b strings.Builder
	b.WriteString("<workspace_panel_state>\n")
	fmt.Fprintf(&b, "Right workspace side panel status: %s\n", panelStatus)
	b.WriteString("Use this live snapshot when the user mentions the side panel, browser, page, file preview, or terminal. If browser web tabs are listed below, use their tabId directly with browser_act/browser_screenshot instead of claiming the browser is empty.\n")

	totalListed := 0
	var itemLines []string
	browserEmitted := false
	appendTab := func(tab WorkspacePanelTabSnapshot) {
		if totalListed >= maxPanelContextTabs {
			return
		}
		var passWeb []BrowserPanelTabSnapshot
		if isBrowserPanelKind(tab.Kind) && !browserEmitted {
			passWeb = webTabs
			browserEmitted = true
		}
		head, subs := describePanelTabLine(tab, passWeb)
		if head == "" {
			return
		}
		totalListed++
		itemLines = append(itemLines, fmt.Sprintf("%d. %s", totalListed, head))
		itemLines = append(itemLines, subs...)
	}

	for _, tab := range snap.Tabs {
		appendTab(tab)
	}
	for _, tab := range snap.PopoutTabs {
		tab.Popout = true
		appendTab(tab)
	}
	if !browserEmitted && len(webTabs) > 0 {
		totalListed++
		itemLines = append(itemLines, fmt.Sprintf("%d. browser (%d web tab(s)):", totalListed, len(webTabs)))
		itemLines = append(itemLines, formatBrowserTabLines(webTabs)...)
	}

	if len(itemLines) == 0 {
		b.WriteString("Tabs: (none)\n")
	} else {
		b.WriteString("Tabs:\n")
		for _, ln := range itemLines {
			b.WriteString(ln)
			b.WriteByte('\n')
		}
	}
	b.WriteString("</workspace_panel_state>")
	return b.String()
}
