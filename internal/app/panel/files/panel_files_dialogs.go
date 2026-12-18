// panel_files_dialogs.go 负责文件树改名/删除与预览面板回调联动、目录打开终端委托与永久删除/同名替换确认弹窗。
package files

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

func (a *view) repathPreviewTabs(oldPath, newPath string) {
	if a.host.RepathPreviewTabs != nil {
		a.host.RepathPreviewTabs(filepath.Clean(oldPath), filepath.Clean(newPath))
	}
}

func (a *view) closePreviewTabsUnder(removed []string) {
	if len(removed) == 0 || a.host.ClosePreviewTabsUnder == nil {
		return
	}
	a.host.ClosePreviewTabsUnder(removed)
}

func (a *view) openDirInTerminalTab(dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	cleanDir := filepath.Clean(dir)
	a.closePanelAddMenu()
	if a.host.OpenTerminalInDir != nil {
		a.host.OpenTerminalInDir(cleanDir)
	}
}

func (a *view) buildFilesConfirmDialogs(win *state.WindowScope) {
	if win == nil {
		win = a.app.MainWindow()
	}
	if win == nil {
		return
	}
	winID := windowScopeID(win)
	c := ui.Current()
	overlayRev := a.app.Signals.Signal(kit.DomainOverlays)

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
					a.host.clearConfirmDeleteTab(winID)
					win.Confirms.FileDelete = nil
					win.SyncConfirmDialogSignals()
					a.app.Signals.Notify(kit.DomainOverlays)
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
					a.host.clearConfirmConflictTab(winID)
					win.Confirms.FileConflict = nil
					win.SyncConfirmDialogSignals()
					a.app.Signals.Notify(kit.DomainOverlays)
				},
				OnConfirm: func() {
					cur := win.Confirms.FileConflict
					st := a.host.takeConfirmConflictTab(winID)
					win.Confirms.FileConflict = nil
					win.SyncConfirmDialogSignals()
					a.app.Signals.Notify(kit.DomainOverlays)
					if cur != nil {
						a.moveOrCopyFilePaths(st, cur.Srcs, cur.DstDir, cur.Cut, true)
					}
				},
			})
		})
	})
}
