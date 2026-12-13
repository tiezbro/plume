// desktop_drop.go 按拖拽落点坐标分发外部文件拖放（终端按 shell 转义粘贴、文件树复制入目录、其余归入输入框附件）。
package bridge

import (
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
)

func rectContainsPoint(r ui.Rect, x, y float32) bool {
	return r.W > 0 && r.H > 0 && x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H
}

// resolveFileDropPane 按拖放落点命中检测可见子窗格与主舞台聊天窗格的 PaneRect，未命中时回落当前激活窗格。
func (a *view) resolveFileDropPane(x, y float32) *state.ChatPane {
	if child := a.childPaneAtPoint(x, y); child != nil {
		return child
	}
	if target := a.paneAtPoint(x, y); target != nil {
		return target
	}
	return a.activePane()
}

// activePanelAtPoint 返回命中坐标 (x, y) 的右侧面板当前激活标签及其外框矩形。
// 优先读取 PanelHandle.Bounds() 实时布局矩形，仅在无头单测未挂载 PanelHandle 时回退历史 PanelRect。
func (a *view) activePanelAtPoint(x, y float32) (*state.PanelTab, ui.Rect) {
	if !a.panels.PanelOpen {
		return nil, ui.Rect{}
	}
	var rect ui.Rect
	if a.panels.PanelHandle.Valid() {
		rect = a.panels.PanelHandle.Bounds()
	} else {
		rect = a.panels.PanelRect
	}
	if rectContainsPoint(rect, x, y) {
		return a.activePanelTab(), rect
	}
	return nil, ui.Rect{}
}

func (a *view) dispatchAttachToPane(target *state.ChatPane, paths []string) {
	if target != nil && !target.IsChild() && !target.IsPopout() {
		a.mainWindow().SetConfirmTarget(target.ID, target.SessionID)
		if a.host.FocusPane != nil {
			a.host.FocusPane(target)
		}
		a.signals.Notify(kit.DomainComposer, kit.DomainOverlays)
	}
	if a.host.AttachFilePaths != nil {
		a.host.AttachFilePaths(target, paths)
	}
}

// dispatchFileDrop 根据拖放落点把外部文件路由给命中的可写子窗格、面板（终端 / 文件树）或主舞台聊天窗格附件。
func (a *view) dispatchFileDrop(paths []string, x, y float32) {
	if len(paths) == 0 {
		return
	}
	// 设置页、灯箱或任意模态确认弹窗打开时统一不透传到下层面板。
	if a.hasModalBackdropOpen() {
		return
	}
	if child := a.childPaneAtPoint(x, y); child != nil {
		a.dispatchAttachToPane(child, paths)
		return
	}
	if tab, panelRect := a.activePanelAtPoint(x, y); tab != nil {
		switch tab.Kind {
		case state.PanelTerminal:
			if tab.Term != nil && !tab.Exited {
				quoted := ""
				if a.host.QuoteTerminalPaths != nil {
					quoted = a.host.QuoteTerminalPaths(tab, paths)
				} else {
					quoted = QuotePathsForShell(paths, runtime.GOOS == "windows")
				}
				if quoted != "" {
					tab.Term.Paste(quoted)
				}
				return
			}
		case state.PanelFiles:
			if tab.Files != nil && a.handleFilesPanelExternalDrop(tab.Files, paths) {
				return
			}
		case state.PanelTabKind("side-chat"), state.PanelTabKind("subagents"),
			state.PanelTabKind(stateprefs.CanonicalPanelKindSideChat), state.PanelTabKind(stateprefs.CanonicalPanelKindSubagents):
			// 落点位于子会话面板头部/边沿时路由给该面板内可写子窗格；只读子智能体或空态直接拦截，避免误挂主聊天。
			if child := a.childPaneWithinRect(panelRect); child != nil {
				a.dispatchAttachToPane(child, paths)
			}
			return
		}
	}
	a.dispatchAttachToPane(a.resolveFileDropPane(x, y), paths)
}

// handleFilesPanelExternalDrop 处理向文件树拖入外部文件：优先走自定义注入回调，否则默认安全复制到当前目录。
func (a *view) handleFilesPanelExternalDrop(st *state.FilesPanelState, paths []string) bool {
	if st == nil || st.RootPath == "" || len(paths) == 0 {
		return false
	}
	if a.panels.FilesDropHandler != nil {
		return a.panels.FilesDropHandler(st, paths)
	}
	return a.host.HandleFilesDropCopy != nil && a.host.HandleFilesDropCopy(st, paths)
}

// quotePathsForShell 按目标平台 shell 规则转义路径并以空格拼接（末尾保留空格不自动回车）。
func QuotePathsForShell(paths []string, isWindows bool) string {
	quoted := make([]string, 0, len(paths))
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if isWindows {
			// PowerShell 单引号字面量：内部单引号双写。
			quoted = append(quoted, "'"+strings.ReplaceAll(p, "'", "''")+"'")
		} else {
			// POSIX / zsh 单引号转义：内部单引号写作 '\''。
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
