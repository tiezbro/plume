// panel_files_dialogs.go 负责文件树改名/删除与已开预览标签页的联动同步、目录打开终端与永久删除/同名替换确认弹窗。
package files

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

func (a *view) repathPreviewTabs(oldPath, newPath string) {
	cleanOld := filepath.Clean(oldPath)
	cleanNew := filepath.Clean(newPath)
	relPath := func(p string) string {
		if a.host.PreviewRelPath != nil {
			return a.host.PreviewRelPath(p)
		}
		return filepath.Base(p)
	}
	updateTab := func(tab *state.PanelTab) {
		if tab == nil || tab.Kind != state.PanelPreview || tab.Preview == nil {
			return
		}
		cur := filepath.Clean(tab.Preview.Path)
		if cur == cleanOld {
			tab.Preview.Path = cleanNew
			tab.Preview.RelPath = relPath(cleanNew)
		} else if rel, err := filepath.Rel(cleanOld, cur); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			next := filepath.Join(cleanNew, rel)
			tab.Preview.Path = next
			tab.Preview.RelPath = relPath(next)
		}
	}
	for _, tab := range a.panels.PanelTabs {
		updateTab(tab)
	}
	for _, pw := range a.panels.PanelWindows {
		if pw != nil {
			updateTab(pw.Tab)
		}
	}
	if a.host.WindowSyncer != nil {
		a.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
	}
}

func (a *view) closePreviewTabsUnder(removed []string) {
	isRemoved := func(p string) bool {
		cleanP := filepath.Clean(p)
		for _, r := range removed {
			cleanR := filepath.Clean(r)
			if cleanP == cleanR {
				return true
			}
			if rel, err := filepath.Rel(cleanR, cleanP); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return true
			}
		}
		return false
	}
	var toClose []int
	for _, tab := range a.panels.PanelTabs {
		if tab != nil && tab.Kind == state.PanelPreview && tab.Preview != nil && isRemoved(tab.Preview.Path) {
			toClose = append(toClose, tab.Id)
		}
	}
	for _, id := range toClose {
		if a.host.ForceClosePanelTab != nil {
			a.host.ForceClosePanelTab(id)
		}
	}
	for _, pw := range append([]*state.PanelPopoutWindow(nil), a.panels.PanelWindows...) {
		if pw != nil && pw.Tab != nil && pw.Tab.Kind == state.PanelPreview && pw.Tab.Preview != nil && isRemoved(pw.Tab.Preview.Path) {
			if a.host.ClosePanelWindow != nil {
				a.host.ClosePanelWindow(pw, true)
			}
		}
	}
}

var sendTerminalCD = func(tab *state.PanelTab, cmdline string) bool {
	if tab == nil || tab.Term == nil || cmdline == "" {
		return false
	}
	tab.Term.Send([]byte(cmdline + "\r"))
	return true
}

func (a *view) findReusableTerminalTab() *state.PanelTab {
	isLive := func(t *state.PanelTab) bool {
		return t != nil && t.Kind == state.PanelTerminal && !t.Exited && t.Term != nil
	}
	if cur := a.activePanelTab(); isLive(cur) {
		return cur
	}
	for _, t := range a.panels.PanelTabs {
		if isLive(t) {
			return t
		}
	}
	return nil
}

func detectFilesTerminalShellKind(tab *state.PanelTab) string {
	classify := func(raw string) string {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			return ""
		}
		if strings.Contains(s, "powershell") || strings.Contains(s, "pwsh") {
			return "powershell"
		}
		if strings.Contains(s, "cmd.exe") || s == "cmd" || strings.HasSuffix(s, `\cmd`) || strings.HasSuffix(s, "/cmd") {
			return "cmd"
		}
		if strings.Contains(s, "git bash") || strings.Contains(s, "mingw") {
			return "posix"
		}
		base := strings.TrimSuffix(filepath.Base(strings.ReplaceAll(s, `\`, "/")), ".exe")
		switch base {
		case "pwsh", "powershell":
			return "powershell"
		case "cmd":
			return "cmd"
		case "bash", "zsh", "sh", "dash", "fish", "ksh":
			return "posix"
		}
		return ""
	}
	if tab != nil {
		if k := classify(tab.Title); k != "" {
			return k
		}
		if tab.Term != nil {
			if k := classify(tab.Term.Title()); k != "" {
				return k
			}
		}
		if k := classify(tab.CustomTitle); k != "" {
			return k
		}
	}
	for _, envVal := range []string{os.Getenv("PLUME_SHELL"), os.Getenv("SHELL")} {
		if k := classify(envVal); k != "" {
			return k
		}
	}
	if runtime.GOOS == "windows" {
		if k := classify(os.Getenv("COMSPEC")); k != "" {
			return k
		}
		return "powershell"
	}
	return "posix"
}

func formatShellCDCommand(dir, shellKind string) string {
	clean := filepath.Clean(dir)
	switch strings.ToLower(strings.TrimSpace(shellKind)) {
	case "powershell", "pwsh":
		return "Set-Location -LiteralPath '" + strings.ReplaceAll(clean, "'", "''") + "'"
	case "cmd":
		return fmt.Sprintf(`cd /d "%s"`, strings.ReplaceAll(clean, `"`, `\"`))
	default:
		return "cd -- '" + strings.ReplaceAll(clean, "'", `'\''`) + "'"
	}
}

func (a *view) openDirInTerminalTab(dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	cleanDir := filepath.Clean(dir)
	a.closePanelAddMenu()
	a.panels.PanelOpen = true
	if existing := a.findReusableTerminalTab(); existing != nil {
		a.dropActiveStartTab()
		a.panels.ActivePanelTabID = existing.Id
		existing.Dir = cleanDir
		cdCmd := formatShellCDCommand(cleanDir, detectFilesTerminalShellKind(existing))
		sendTerminalCD(existing, cdCmd)
		if a.host.WindowSyncer != nil {
			a.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
		}
		a.signals.Notify(kit.DomainPanel)
		a.focusElementDeferred(&existing.Handle)
		return
	}
	a.panels.NextPanelTabID++
	a.panels.NextTerminalNum++
	tab := &state.PanelTab{
		Id:     a.panels.NextPanelTabID,
		Kind:   state.PanelTerminal,
		Number: a.panels.NextTerminalNum,
		Dir:    cleanDir,
	}
	a.insertPanelTab(tab)
	if a.host.StartTerminal != nil {
		a.host.StartTerminal(tab)
	}
	if a.host.WindowSyncer != nil {
		a.host.WindowSyncer.SyncCurrentSessionPanelPersistence()
	}
	a.signals.Notify(kit.DomainPanel)
	if tab.Term != nil {
		a.focusElementDeferred(&tab.Handle)
	}
}

func (a *view) buildFilesConfirmDialogs(win *state.WindowScope) {
	if win == nil {
		win = a.mainWin
	}
	c := ui.Current()
	overlayRev := a.signals.Signal(kit.DomainOverlays)

	ui.Show(func() bool {
		_ = overlayRev.Get()
		dc := win.Confirms.FileDelete
		return dc != nil && len(dc.Paths) > 0
	}, func() {
		dc := win.Confirms.FileDelete
		if dc == nil || len(dc.Paths) == 0 {
			return
		}
		// ConfirmDialog 的标题/说明/按钮文案在浮层 body 内才使用、只收 string，语言作为 DynamicOn 键传入。
		ui.DynamicOn(c.Locale, func(locale string) {
			m := locales.In(locale)
			kit.ConfirmDialog(kit.ConfirmDialogSpec{
				BackdropKey:  "files-delete-backdrop",
				DialogKey:    "files-delete-confirm",
				Width:        400,
				EstHeight:    172,
				Title:        m.FilesDeleteConfirmTitle(),
				Detail:       m.FilesDeleteConfirmDetail(filepath.Base(dc.Paths[0]), len(dc.Paths)),
				CancelKey:    "files-delete-cancel",
				ConfirmKey:   "files-delete-confirm-ok",
				ConfirmLabel: m.FilesDeletePermanentLabel(),
				ConfirmTone:  kit.DialogToneDanger,
				OnCancel: func() {
					win.Confirms.FileDelete = nil
					win.SyncConfirmDialogSignals()
					a.signals.Notify(kit.DomainOverlays)
				},
				OnConfirm: func() { a.confirmPermanentDeleteFilesFor(win) },
			})
		})
	})

	ui.Show(func() bool {
		_ = overlayRev.Get()
		return win.Confirms.FileConflict != nil
	}, func() {
		fc := win.Confirms.FileConflict
		if fc == nil {
			return
		}
		ui.DynamicOn(c.Locale, func(locale string) {
			m := locales.In(locale)
			kit.ConfirmDialog(kit.ConfirmDialogSpec{
				BackdropKey:  "files-conflict-backdrop",
				DialogKey:    "files-conflict-confirm",
				Width:        400,
				EstHeight:    172,
				Title:        m.FilesConflictTitle(),
				Detail:       m.FilesConflictDetail(fc.Name),
				CancelKey:    "files-conflict-cancel",
				ConfirmKey:   "files-conflict-confirm-ok",
				ConfirmLabel: m.FilesConflictReplace(),
				ConfirmTone:  kit.DialogTonePrimary,
				OnCancel: func() {
					win.Confirms.FileConflict = nil
					win.SyncConfirmDialogSignals()
					a.signals.Notify(kit.DomainOverlays)
				},
				OnConfirm: func() {
					cur := win.Confirms.FileConflict
					win.Confirms.FileConflict = nil
					win.SyncConfirmDialogSignals()
					a.signals.Notify(kit.DomainOverlays)
					if cur != nil {
						a.moveOrCopyFilePaths(cur.St, cur.Srcs, cur.DstDir, cur.Cut, true)
					}
				},
			})
		})
	})
}
