// chat_markdown_actions.go 负责 Markdown 文件签的打开、重复候选菜单、安全系统出口与复制反馈。
package markdown

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/filelink"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
)

func activeUICtx(captured *ui.Context) *ui.Context {
	return captured
}

func (a *view) openMarkdownFile(ref state.WorkspaceFileRef) {
	a.openMarkdownFileFor(ref, false)
}

func (a *view) openMarkdownFileFor(ref state.WorkspaceFileRef, fromPopout bool) {
	canon := workspace.Canonical(ref.AbsPath)
	if workspace.IsSecretPath(canon) || workspace.IsDataDirPath(a.dataDir, canon) {
		return
	}
	// 应用包/可执行包仅在文件管理器中定位，绝不直接启动执行。
	if filelink.IsAppBundlePath(ref.AbsPath) {
		mygo.Shell.ShowItemInFolder(ref.AbsPath)
		return
	}
	if ref.IsDir {
		a.openLocalPath(ref.AbsPath)
		return
	}
	if a.host.OpenFilePreviewAtLine != nil {
		a.host.OpenFilePreviewAtLine(ref.AbsPath, ref.Line)
	}
	if fromPopout {
		if a.rt != nil && a.rt.HasDispatch() {
			a.rt.Dispatch(func() {})
		}
		if a.hostBridge != nil && a.hostBridge.FocusMainWindow != nil {
			a.hostBridge.FocusMainWindow()
		}
	}
}

func (a *view) buildMarkdownFileMenu(menu *ui.Menu, ref state.WorkspaceFileRef, msgs locales.Messages, ctx *ui.Context) {
	fromPopout := a.windowPopout() != nil
	if len(ref.Choices) > 1 {
		menu.Submenu(msgs.MdContextOpenInFiles(), func(sub *ui.Menu) {
			for _, choice := range ref.Choices {
				choice := choice
				label := markdownChoiceLabel(ref, choice)
				sub.Item(label).ID(choice.AbsPath).OnClick(func() {
					a.openMarkdownFileFor(ref.WithChoice(choice), fromPopout)
				})
			}
		})
		menu.Separator()
		menu.Item(msgs.MdContextCopyRelPath()).OnClick(func() {
			a.copyMarkdownText(ctx, markdown.FormatPathWithLine(ref.Written, ref.Line, ref.EndLine), msgs)
		})
		menu.Separator()
		menu.EditItems()
		return
	}
	if ref.IsDir {
		if !filelink.IsAppBundlePath(ref.AbsPath) {
			menu.Item(msgs.MdContextOpen()).OnClick(func() {
				a.openLocalPath(ref.AbsPath)
			})
		}
	} else {
		menu.Item(msgs.MdContextOpenInFiles()).OnClick(func() {
			a.openMarkdownFileFor(ref, fromPopout)
		})
		if !filelink.IsAppBundlePath(ref.AbsPath) {
			defaultLabel := msgs.MdContextOpenDefault()
			if name := filelink.MarkdownDefaultAppName("file://"+filepath.ToSlash(ref.AbsPath), ctx); name != "" {
				defaultLabel = fmt.Sprintf("%s（%s）", defaultLabel, name)
			}
			addDefault := func(parent *ui.Menu) {
				parent.Item(defaultLabel).OnClick(func() { a.openLocalPath(ref.AbsPath) })
			}
			if !filelink.BuildEditorMenu(menu, ref, msgs, a.prefs.PreferredEditor, a.pushToast, addDefault) {
				addDefault(menu)
			}
		}
	}
	menu.Item(msgs.SettingsRevealInFinder()).OnClick(func() {
		mygo.Shell.ShowItemInFolder(ref.AbsPath)
	})
	menu.Separator()
	menu.Item(msgs.MdContextCopyRelPath()).OnClick(func() {
		a.copyMarkdownText(ctx, markdown.FormatPathWithLine(ref.RelPath, ref.Line, ref.EndLine), msgs)
	})
	menu.Item(msgs.MdContextCopyAbsPath()).OnClick(func() {
		a.copyMarkdownText(ctx, markdown.FormatPathWithLine(ref.AbsPath, ref.Line, ref.EndLine), msgs)
	})
	menu.Separator()
	menu.EditItems()
}

func markdownChoiceLabel(ref state.WorkspaceFileRef, choice state.WorkspacePathMatch) string {
	rel := strings.TrimRight(filepath.ToSlash(choice.RelPath), "/")
	dir := filepath.ToSlash(filepath.Dir(filepath.FromSlash(rel)))
	if dir == "." || dir == "" {
		return filepath.Base(ref.Cwd)
	}
	return dir
}

func (a *view) copyMarkdownText(ctx *ui.Context, text string, msgs locales.Messages) {
	if c := activeUICtx(ctx); c != nil {
		c.WriteClipboard(text)
	}
	a.pushToast(ui.Toast{Title: msgs.SettingsModelsCopiedPathToast(), Type: "success"})
}

// bindMarkdownLinkHandlers 按值捕获当次绑定的 cwd/sessionID/msgs/ctx 挂接 OnLink 与 LinkMenu，
// 防止延迟触发的右键菜单或链接点击读到被其他消息/分屏覆写的共享字段。
func (a *view) bindMarkdownLinkHandlers(opts *markdown.Options, cwd, sessionID, paneID string, msgs locales.Messages, fallbackCtx *ui.Context) {
	popoutPaneID := ""
	if a.isPopoutPaneID(paneID) {
		popoutPaneID = paneID
	} else {
		popoutPaneID = a.windowPopoutPaneID()
	}
	fromPopout := popoutPaneID != ""
	resolveWin := func() *state.WindowScope {
		if popoutPaneID != "" {
			return a.windowForPaneID(popoutPaneID)
		}
		return a.currentWindow()
	}
	opts.OnLink = func(dest string) {
		ctx := activeUICtx(fallbackCtx)
		if _, _, _, ok := filelink.DecodeCandidatesLinkDest(dest); ok {
			a.handleFileLinkClick(dest, cwd, sessionID)
			if fromPopout {
				curWin := a.currentWindow()
				if curWin.FileCandidates != nil {
					curWin.FileCandidates.PaneID = popoutPaneID
					if targetWin := resolveWin(); targetWin != nil && targetWin != curWin {
						targetWin.FileCandidates = curWin.FileCandidates
						curWin.FileCandidates = nil
					}
					a.signals.Notify(kit.DomainOverlays)
				}
			}
			return
		}
		ref := a.resolveWorkspaceFileRef(cwd, sessionID, dest, ctx)
		if !ref.Ok {
			// 点击为低频交互：若后台工作区索引尚未扫完，回落到同步安全路径校验，避免点击落空。
			ref = a.parseWorkspaceFileRef(cwd, sessionID, dest, false)
		}
		if ref.Ok {
			if len(ref.Choices) > 1 {
				cands := make([]string, 0, len(ref.Choices))
				for _, ch := range ref.Choices {
					cands = append(cands, ch.AbsPath)
				}
				if safe := a.filterSafeCandidatePaths(cands); len(safe) > 0 {
					win := resolveWin()
					win.CloseTransientPopovers()
					win.FileCandidates = &state.FileCandidatesMenuState{
						PaneID:     popoutPaneID,
						Raw:        ref.Written,
						Line:       ref.Line,
						Candidates: safe,
					}
					a.signals.Notify(kit.DomainOverlays)
					return
				}
				a.pushToast(ui.Toast{Title: fmt.Sprintf("%s（%d）", msgs.MdContextOpenInFiles(), len(ref.Choices)), Type: "warning"})
				return
			}
			a.openMarkdownFileFor(ref, fromPopout)
			return
		}
		if strings.HasPrefix(dest, "http://") || strings.HasPrefix(dest, "https://") || strings.HasPrefix(dest, "mailto:") {
			shiftHeld := resolveWin().ShiftHeld
			if a.host.OpenURL != nil && !strings.HasPrefix(dest, "mailto:") && !shiftHeld &&
				((a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil && a.rt.Ext.Plugins.IsEnabled("plume.browser")) || a.hasOpenExternalURL()) {
				if err := a.host.OpenURL(dest, sessionID, shiftHeld); err != nil {
					a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
				}
			} else if ctx != nil {
				ctx.OpenURL(dest)
			}
		}
	}
	opts.LinkMenu = func(m *ui.Menu, dest string) {
		ctx := activeUICtx(fallbackCtx)
		if _, _, _, ok := filelink.DecodeCandidatesLinkDest(dest); ok {
			a.buildFileLinkContextMenu(m, dest, cwd, sessionID)
			return
		}
		ref := a.resolveWorkspaceFileRef(cwd, sessionID, dest, ctx)
		if !ref.Ok {
			ref = a.parseWorkspaceFileRef(cwd, sessionID, dest, false)
		}
		if ref.Ok {
			a.buildMarkdownFileMenu(m, ref, msgs, ctx)
			return
		}
		if strings.HasPrefix(dest, "http://") || strings.HasPrefix(dest, "https://") || strings.HasPrefix(dest, "mailto:") {
			browserLabel := msgs.MdContextOpenBrowser()
			if name := filelink.MarkdownDefaultAppName(dest, ctx); name != "" {
				browserLabel = msgs.MdContextOpenInBrowserName(name)
			} else if bn := kit.DetectDefaultBrowserName(); bn != "" && !strings.HasPrefix(dest, "mailto:") {
				browserLabel = msgs.MdContextOpenInBrowserName(bn)
			}
			m.Item(browserLabel).OnClick(func() {
				if ctx != nil {
					ctx.OpenURL(dest)
				}
			})
			m.Item(msgs.MdContextCopyLink()).OnClick(func() {
				a.copyMarkdownText(ctx, dest, msgs)
			})
			m.Separator()
		}
		m.EditItems()
	}
}
