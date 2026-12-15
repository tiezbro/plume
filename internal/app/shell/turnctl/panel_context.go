// panel_context.go 在 UI 主线程发轮前一次性采样当前会话右侧工作区面板（含独立弹出窗）的全部内容与状态，
// 脱敏并编码为紧凑的 <workspace_panel_state> 动态上下文块，严禁在后台协程访问 *state.App，也绝不污染静态 SystemPrompt。
package turnctl

import (
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strings"

	shellbuiltin "plume/internal/app/shell/builtin"
	"plume/internal/app/state"
)

const (
	maxPanelContextTabs        = 16
	maxPanelContextBrowserTabs = 12
	maxPanelContextURLLen      = 200
	maxPanelContextTitleLen    = 96
)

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

// sanitizePanelURL 清除 URL 中的凭据 userinfo、屏蔽敏感 query 参数值并裁切超长路径，防止向模型泄漏令牌。
func sanitizePanelURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return truncateSingleLine(trimmed, maxPanelContextURLLen)
	}
	// 严禁把 plume-local 随机令牌协议暴露给模型。
	if strings.EqualFold(u.Scheme, "plume-local") {
		return "[local-html]"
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
	return truncateSingleLine(u.String(), maxPanelContextURLLen)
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

func previewModeName(m state.PreviewMode) string {
	switch m {
	case state.PreviewCode:
		return "code"
	case state.PreviewMarkdown:
		return "markdown"
	case state.PreviewImage:
		return "image"
	case state.PreviewVideo:
		return "video"
	case state.PreviewAudio:
		return "audio"
	case state.PreviewPDF:
		return "pdf"
	case state.PreviewLoading:
		return "loading"
	default:
		return "file"
	}
}

func resolveSessionPanelViewOnUI(a *state.App, sessionID string) (open, maximized bool, tabs []*state.PanelTab, activeID int) {
	if a == nil {
		return false, false, nil, 0
	}
	sid := strings.TrimSpace(sessionID)
	curID := strings.TrimSpace(a.CurrentID)
	// 当前前台会话（含欢迎页草稿 ""）直接读取实时挂在主窗上的 PanelTabs，避免 SessionPanels 尚未回写滞后。
	if sid == curID {
		return a.Panels.PanelOpen, a.Panels.PanelHeader.Maximized, a.Panels.PanelTabs, a.Panels.ActivePanelTabID
	}
	if sp := a.Panels.SessionPanels[sid]; sp != nil {
		return sp.Open, sp.Maximized, sp.Tabs, sp.ActiveTabID
	}
	return false, false, nil, 0
}

func formatBrowserTabLines(webTabs []shellbuiltin.BrowserPanelTabSnapshot) []string {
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

func describePanelTabLine(a *state.App, tab *state.PanelTab, isActive, isPopout bool, webTabs []shellbuiltin.BrowserPanelTabSnapshot) (string, []string) {
	if tab == nil {
		return "", nil
	}
	var badges []string
	if isActive {
		badges = append(badges, "active")
	}
	if isPopout {
		badges = append(badges, "popout")
	}
	prefix := ""
	if len(badges) > 0 {
		prefix = "[" + strings.Join(badges, ",") + "] "
	}

	switch tab.Kind {
	case state.PanelStart:
		return prefix + "start (panel launcher)", nil
	case "browser":
		if len(webTabs) == 0 {
			return prefix + "browser (no web tabs open)", nil
		}
		return fmt.Sprintf("%sbrowser (%d web tab(s)):", prefix, len(webTabs)), formatBrowserTabLines(webTabs)
	case state.PanelPreview:
		if tab.Preview == nil {
			return prefix + "preview (empty)", nil
		}
		p := strings.TrimSpace(tab.Preview.RelPath)
		if p == "" {
			p = strings.TrimSpace(tab.Preview.Path)
		}
		mode := previewModeName(tab.Preview.Mode)
		if tab.Preview.ShowSource && tab.Preview.Mode == state.PreviewMarkdown {
			mode = "markdown-source"
		}
		if p == "" {
			return fmt.Sprintf("%spreview (mode=%s)", prefix, mode), nil
		}
		return fmt.Sprintf("%spreview: path=%q mode=%s", prefix, p, mode), nil
	case state.PanelFiles:
		if tab.Files == nil {
			return prefix + "files (empty)", nil
		}
		var parts []string
		if r := strings.TrimSpace(tab.Files.RootPath); r != "" {
			parts = append(parts, fmt.Sprintf("root=%q", r))
		}
		if sel := strings.TrimSpace(tab.Files.SelectedPath); sel != "" {
			parts = append(parts, fmt.Sprintf("selected=%q", sel))
		}
		if q := strings.TrimSpace(tab.Files.Query); q != "" {
			parts = append(parts, fmt.Sprintf("filter=%q", truncateSingleLine(q, 48)))
		}
		if len(parts) == 0 {
			return prefix + "files", nil
		}
		return prefix + "files: " + strings.Join(parts, " "), nil
	case state.PanelTerminal:
		title := strings.TrimSpace(tab.CustomTitle)
		if title == "" {
			title = strings.TrimSpace(tab.Title)
		}
		if title == "" {
			title = fmt.Sprintf("Terminal %d", max(1, tab.Number))
		}
		status := "running"
		if tab.InitErr != "" {
			status = "error"
		} else if tab.Exited {
			status = fmt.Sprintf("exited(%d)", tab.ExitCode)
		}
		if dir := strings.TrimSpace(tab.Dir); dir != "" {
			return fmt.Sprintf("%sterminal: %q cwd=%q status=%s", prefix, truncateSingleLine(title, 48), dir, status), nil
		}
		return fmt.Sprintf("%sterminal: %q status=%s", prefix, truncateSingleLine(title, 48), status), nil
	case state.PanelGit:
		if tab.Git == nil {
			return prefix + "git", nil
		}
		if tab.Git.BrokenRepo || !tab.Git.Status.IsRepo {
			return prefix + "git (not a git repository)", nil
		}
		branch := strings.TrimSpace(tab.Git.Status.Branch)
		if branch == "" {
			branch = "detached"
		}
		return fmt.Sprintf("%sgit: branch=%q changes=%d", prefix, branch, len(tab.Git.Status.Changes)), nil
	default:
		kindStr := string(tab.Kind)
		title := strings.TrimSpace(tab.Title)
		if title == "" && a != nil {
			if meta, ok := a.Panels.PluginMeta[kindStr]; ok {
				title = strings.TrimSpace(meta.Title)
			}
		}
		if title != "" {
			return fmt.Sprintf("%s%s: %q", prefix, kindStr, truncateSingleLine(title, 64)), nil
		}
		return prefix + kindStr, nil
	}
}

// captureWorkspacePanelContextOnUI 须在 UI 主线程调用：将指定会话（含欢迎页草稿 ""）右侧工作区面板与
// 关联独立弹出窗的全部可见状态与内容拍成紧凑不可变字符串，供本轮动态注入模型上下文。
func captureWorkspacePanelContextOnUI(a *state.App, sessionID string) string {
	if a == nil {
		return ""
	}
	sid := strings.TrimSpace(sessionID)
	open, maximized, tabs, activeID := resolveSessionPanelViewOnUI(a, sid)
	webTabs := shellbuiltin.SnapshotBrowserPanelContext(a, sid)

	// 收集属于当前会话的独立弹出面板窗（如独立浏览器窗、独立预览窗、独立终端窗）。
	var popoutTabs []*state.PanelTab
	for _, pw := range a.Panels.PanelWindows {
		if pw == nil || pw.Closing || pw.Tab == nil {
			continue
		}
		if strings.TrimSpace(pw.OwnerSessionID) == sid {
			popoutTabs = append(popoutTabs, pw.Tab)
		}
	}

	// 检查是否存在显式 browser 面板标签；若草稿或后台池存在网页标签但未显式列在 PanelTabs（例如弹出窗或收起态），也一并呈现。
	hasBrowserTab := false
	for _, t := range tabs {
		if t != nil && t.Kind == "browser" {
			hasBrowserTab = true
			break
		}
	}
	if !hasBrowserTab {
		for _, t := range popoutTabs {
			if t != nil && t.Kind == "browser" {
				hasBrowserTab = true
				break
			}
		}
	}

	if !open && len(tabs) == 0 && len(popoutTabs) == 0 && len(webTabs) == 0 {
		return ""
	}

	panelStatus := "collapsed"
	if open {
		if maximized {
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
	appendTab := func(tab *state.PanelTab, isActive, isPopout bool) {
		if tab == nil || totalListed >= maxPanelContextTabs {
			return
		}
		var passWeb []shellbuiltin.BrowserPanelTabSnapshot
		if tab.Kind == "browser" && !browserEmitted {
			passWeb = webTabs
			browserEmitted = true
		}
		head, subs := describePanelTabLine(a, tab, isActive, isPopout, passWeb)
		if head == "" {
			return
		}
		totalListed++
		itemLines = append(itemLines, fmt.Sprintf("%d. %s", totalListed, head))
		itemLines = append(itemLines, subs...)
	}

	for _, tab := range tabs {
		appendTab(tab, tab != nil && tab.Id == activeID, false)
	}
	for _, tab := range popoutTabs {
		appendTab(tab, false, true)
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
