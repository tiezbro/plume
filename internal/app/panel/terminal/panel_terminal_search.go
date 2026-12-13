// panel_terminal_search.go 负责终端查找快捷键与状态切换、OpenLink 路径跳转与前台进程标题解析。
package terminal

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
)

var idleShellNames = map[string]bool{
	"zsh": true, "bash": true, "sh": true, "fish": true, "dash": true,
	"tcsh": true, "csh": true, "pwsh": true, "powershell": true, "cmd": true, "cmd.exe": true,
	"login": true,
}

// extractTerminalProcessName 从终端 OSC 标题里识别当前运行中的前台程序名；若仍停在空闲 shell 或路径则返回 ""。
func ExtractTerminalProcessName(rawTitle string) string {
	t := strings.TrimSpace(rawTitle)
	if t == "" {
		return ""
	}
	// 常见 prompt 格式如 "user@host: ~/dir" 或纯目录 "~/Developer/plume" 视为空闲 shell。
	// 若是可执行二进制路径（如 "/usr/bin/vim"、"/opt/homebrew/bin/node"），提取末段程序名。
	if strings.Contains(t, "@") && strings.Contains(t, ":") {
		return ""
	}
	if strings.HasPrefix(t, "~") {
		return ""
	}
	// Windows 盘符标题：仅把带 .exe 的可执行文件路径当作前台程序（如 C:\Program Files\nodejs\node.exe），纯目录视为空闲 shell。
	if len(t) >= 2 && t[1] == ':' {
		lower := strings.ToLower(t)
		if !strings.HasSuffix(lower, ".exe") && !strings.Contains(lower, ".exe ") {
			return ""
		}
		if idx := strings.Index(lower, ".exe"); idx > 0 {
			t = t[:idx+4]
		}
		if sep := strings.LastIndexAny(t, `/\`); sep >= 0 {
			t = t[sep+1:]
		}
	}
	if strings.HasPrefix(t, "/") {
		if !strings.Contains(t, "/bin/") && !strings.Contains(t, "/sbin/") {
			return ""
		}
	} else if strings.ContainsAny(t, `/\`) {
		// 相对目录路径（如 opensource/plume、..source/plume）或带路径分隔符的 prompt 视为空闲 shell。
		firstTok := t
		if idx := strings.IndexAny(t, " \t—|"); idx > 0 {
			firstTok = strings.TrimSpace(t[:idx])
		}
		if strings.ContainsAny(firstTok, `/\`) && !strings.Contains(firstTok, "/bin/") && !strings.Contains(firstTok, "/sbin/") {
			return ""
		}
	}
	// 若形如 "node — ~/dir" 或 "python3 - foo"，取首段程序名。
	if idx := strings.IndexAny(t, " \t—|"); idx > 0 {
		t = strings.TrimSpace(t[:idx])
	}
	base := strings.ToLower(strings.TrimPrefix(filepath.Base(t), "-"))
	base = strings.TrimSuffix(base, ".exe")
	if base == "" || base == "." || base == ".." || idleShellNames[base] {
		return ""
	}
	if r := []rune(base); len(r) > 20 {
		return string(r[:20]) + "…"
	}
	return base
}

func extractTerminalProcessNameForDir(rawTitle, dir string) string {
	proc := ExtractTerminalProcessName(rawTitle)
	if proc == "" {
		return ""
	}
	// 常见 prompt（如 macOS zsh / starship）在空闲时直接把 OSC 标题设为当前工作目录短名（例如 "plume"），不应误判为前台进程。
	if d := strings.TrimSpace(dir); d != "" {
		if base := strings.ToLower(filepath.Base(filepath.Clean(d))); base != "" && strings.EqualFold(strings.TrimSpace(rawTitle), base) {
			return ""
		}
	}
	return proc
}

func TerminalTabDisplayLabel(tab *state.PanelTab, m locales.Messages) string {
	base := strings.TrimSpace(tab.CustomTitle)
	if base == "" {
		base = m.PanelTerminalTabTitle(tab.Number)
	}
	if tab.Exited {
		return base
	}
	if proc := extractTerminalProcessNameForDir(tab.Title, tab.Dir); proc != "" {
		return base + " · " + proc
	}
	return base
}

func (a *view) panelTabNeedsCloseConfirm(tab *state.PanelTab) bool {
	if tab == nil || tab.Kind != state.PanelTerminal || tab.Exited || tab.Term == nil {
		return false
	}
	return extractTerminalProcessNameForDir(tab.Title, tab.Dir) != ""
}

func (a *view) isPopoutTerminalTab(tab *state.PanelTab) bool {
	for _, pw := range a.panels.PanelWindows {
		if pw != nil && pw.Tab == tab {
			return true
		}
	}
	return false
}

func (a *view) openTerminalSearch(tab *state.PanelTab) {
	if tab == nil || tab.Term == nil {
		return
	}
	tab.SearchOpen = true
	tab.SearchFocusPending = true
	a.signals.Notify(kit.DomainPanel)
	a.focusElementDeferred(&tab.SearchHandle)
}

func (a *view) closeTerminalSearch(tab *state.PanelTab) {
	if tab == nil {
		return
	}
	tab.SearchOpen = false
	tab.SearchQuery = ""
	if tab.Term != nil {
		tab.Term.EndSearch()
	}
	a.signals.Notify(kit.DomainPanel)
	if tab.Term != nil {
		a.focusElementDeferred(&tab.Handle)
	}
}

func (a *view) handleTerminalOnKey(tab *state.PanelTab, mods ui.Modifiers, key ui.Key) bool {
	if tab == nil || tab.Term == nil {
		return false
	}
	runUI := func(fn func()) {
		if a.rt != nil && a.rt.HasDispatch() {
			a.rt.Dispatch(fn)
			return
		}
		fn()
	}
	// ⌃` 在主面板停靠终端聚焦时直接切回面板收起：MyGo 1.0 terminal.View 仅放行 ui.Super，
	// 若不在此拦截会被编码送入 PTY 并消费按键，导致窗口级 ⌃` 快捷键永远收不到。
	if mods == ui.Ctrl && key == ui.KeyBackquote && a.host.ToggleTerminalPanel != nil && !a.isPopoutTerminalTab(tab) {
		win := a.mainWin
		if win.CmdK.Open || (a.host.HasBlockingNavModal != nil && a.host.HasBlockingNavModal(false, false)) {
			return false
		}
		win.CloseTransientPopovers()
		a.host.ToggleTerminalPanel()
		return true
	}
	// macOS ⌘F、Windows/Linux Ctrl+Shift+F 打开终端查找条（同步刷新 Popout 独立终端窗）。
	if (runtime.GOOS == "darwin" && mods == ui.Cmd && key == ui.KeyF) ||
		(runtime.GOOS != "darwin" && mods == (ui.Ctrl|ui.Shift) && key == ui.KeyF) {
		runUI(func() {
			tab.SearchOpen = true
			tab.SearchFocusPending = true
			a.signals.Notify(kit.DomainPanel)
			if a.host.WindowSyncer != nil {
				a.host.WindowSyncer.NotifyPopoutWindows()
			}
		})
		return true
	}
	// Windows 保留 Ctrl+Alt+S / Ctrl+Alt+P / Ctrl+Alt+U 给应用快捷键，不落入终端 shell。
	if runtime.GOOS == "windows" && mods == (ui.Ctrl|ui.Alt) &&
		(key == ui.KeyS || key == ui.KeyP || key == ui.KeyU) {
		switch key {
		case ui.KeyS:
			runUI(func() {
				if a.host.HasBlockingNavModal != nil && a.host.HasBlockingNavModal(false, false) {
					return
				}
				if a.host.ToggleSidebarClean != nil {
					a.host.ToggleSidebarClean()
				}
			})
		case ui.KeyP:
			runUI(func() {
				if a.host.HasBlockingNavModal != nil && a.host.HasBlockingNavModal(false, false) {
					return
				}
				a.mainWin.CloseTransientPopovers()
				if a.host.FocusPreviewPanel != nil {
					a.host.FocusPreviewPanel()
				}
			})
		case ui.KeyU:
			runUI(func() {
				if a.host.HasBlockingNavModal != nil && a.host.HasBlockingNavModal(true, true) {
					return
				}
				a.openSettings("")
			})
		}
		return true
	}
	return false
}

func (a *view) ownerSessionForTerminalTab(tab *state.PanelTab) string {
	if tab != nil {
		for _, pw := range a.panels.PanelWindows {
			if pw != nil && pw.Tab == tab && strings.TrimSpace(pw.OwnerSessionID) != "" {
				return strings.TrimSpace(pw.OwnerSessionID)
			}
		}
		for sid, sp := range a.panels.SessionPanels {
			if sp == nil || strings.TrimSpace(sid) == "" {
				continue
			}
			for _, t := range sp.Tabs {
				if t == tab {
					return strings.TrimSpace(sid)
				}
			}
		}
	}
	return a.currentID()
}

// handleTerminalOpenLink 响应终端内 ⌘+点击（Win/Linux Ctrl+点击）URL 或文件路径：
// URL 遵循外链分流交系统浏览器；文件路径在按住 Shift 时交系统默认打开，否则在文件预览面板定位行号并通过主线程刷新。
func (a *view) handleTerminalOpenLink(tab *state.PanelTab, raw string) bool {
	link := strings.TrimSpace(raw)
	if link == "" {
		return false
	}
	ownerSID := a.ownerSessionForTerminalTab(tab)
	lower := strings.ToLower(link)
	win := a.currentWindow()
	shiftHeld := win != nil && win.ShiftHeld
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		var err error
		if a.host.OpenURL != nil {
			err = a.host.OpenURL(link, ownerSID, shiftHeld)
		} else {
			err = mygo.Shell.OpenExternal(link)
		}
		if err != nil {
			a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
		}
		return true
	}
	// 无会话且无有效工作目录（含仅回退默认家目录）时不解析裸路径链，避免误打开无关本机路径。
	cwd := a.sessionCWD(ownerSID)
	if cwd == "" && tab != nil && !tab.DirIsFallbackHome {
		cwd = tab.Dir
	}
	if ownerSID == "" && cwd == "" {
		return false
	}
	resolved, line, ok := a.resolveTerminalFileLink(tab, link)
	if !ok {
		return false
	}
	if shiftHeld {
		a.openLocalPath(resolved)
		return true
	}
	openPreview := func() {
		if a.host.OpenFilePreviewAtLine != nil {
			a.host.OpenFilePreviewAtLine(resolved, line)
		}
		if a.hostBridge.FocusMainWindow != nil {
			a.hostBridge.FocusMainWindow()
		}
	}
	if a.rt != nil && a.rt.HasDispatch() {
		a.rt.Dispatch(openPreview)
	} else {
		openPreview()
	}
	return true
}

func pathHasDotDotSegment(p string) bool {
	for _, seg := range strings.Split(strings.ReplaceAll(p, `\`, "/"), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func (a *view) resolveTerminalFileLink(tab *state.PanelTab, raw string) (string, int, bool) {
	ownerSID := a.ownerSessionForTerminalTab(tab)
	clean := strings.Trim(raw, `"'()[]<>`)
	if clean == "" || pathHasDotDotSegment(clean) {
		return "", 0, false
	}
	pathPart, line := SplitPathAndLine(clean)
	if pathPart == "" || pathHasDotDotSegment(pathPart) {
		return "", 0, false
	}
	if strings.HasPrefix(pathPart, "~/") || strings.HasPrefix(pathPart, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			pathPart = filepath.Join(home, pathPart[2:])
		}
	}
	var roots []string
	if tab != nil && tab.Dir != "" && (!tab.DirIsFallbackHome || a.sessionCWD(ownerSID) != "") {
		roots = append(roots, tab.Dir)
	}
	if cwd := a.sessionCWD(ownerSID); cwd != "" {
		roots = append(roots, cwd)
	}
	if proj := a.projectForSession(ownerSID); proj != nil {
		roots = append(roots, proj.ExtraFolders()...)
	}
	if filepath.IsAbs(pathPart) {
		if workspace.IsSafeLocalPreviewPath(pathPart, roots) != nil {
			return "", 0, false
		}
		if info, err := os.Stat(pathPart); err == nil && !info.IsDir() {
			return filepath.Clean(pathPart), line, true
		}
		return "", 0, false
	}
	for _, root := range roots {
		candidate := filepath.Join(root, filepath.FromSlash(pathPart))
		if !workspace.WithinOrIs(root, candidate) {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return filepath.Clean(candidate), line, true
		}
	}
	if matched, ok := findUniqueSuffixMatchInRoots(roots, pathPart); ok {
		return matched, line, true
	}
	return "", 0, false
}

// splitPathAndLine 拆解 "src/app.go:42"、"src/app.go:42:10" 或带尾冒号的 "src/app.go:42:10:" 路径与行号。
func SplitPathAndLine(s string) (string, int) {
	trimmed := strings.TrimRight(s, ":")
	if trimmed == "" {
		return s, 0
	}
	// 兼容 Windows 盘符 C:\foo\bar.go:12：若仅在索引 1 处有盘符冒号则不拆。
	prefix := ""
	rest := trimmed
	if len(rest) >= 2 && rest[1] == ':' {
		prefix = rest[:2]
		rest = rest[2:]
	}
	parts := strings.Split(rest, ":")
	if len(parts) < 2 {
		return trimmed, 0
	}
	last := parts[len(parts)-1]
	prev := parts[len(parts)-2]
	if n, err := strconv.Atoi(last); err == nil && n > 0 {
		if len(parts) >= 3 {
			if ln, err2 := strconv.Atoi(prev); err2 == nil && ln > 0 {
				return prefix + strings.Join(parts[:len(parts)-2], ":"), ln
			}
		}
		return prefix + strings.Join(parts[:len(parts)-1], ":"), n
	}
	return trimmed, 0
}
