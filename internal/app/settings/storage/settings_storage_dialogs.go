// settings_storage_dialogs.go 提供存储页历史清理（按天数/按日期区间）与已归档批量删除的危险确认弹窗。
package storage

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/form"
)

func (a *view) loadPurgePreviewAsync(req *state.StoragePurgeConfirmState, cutoffMs, startMs, endMs int64) {
	if req == nil || a.rt == nil || a.rt.Data == nil || a.rt.Data.Store == nil {
		return
	}
	update := a.rt.DispatchFn()
	if update == nil {
		return
	}
	req.Loading = true
	store := a.rt.Data.Store
	useCutoff := req.Days > 0
	go func() {
		var (
			rootCount  int
			childCount int
			err        error
		)
		if useCutoff {
			prev, perr := store.PreviewPurgeBefore(context.Background(), cutoffMs)
			rootCount, childCount, err = len(prev.RootIDs), len(prev.ChildIDs), perr
		} else {
			prev, perr := store.PreviewPurgeBetween(context.Background(), startMs, endMs)
			rootCount, childCount, err = len(prev.RootIDs), len(prev.ChildIDs), perr
		}
		update(func() {
			// 通过指针身份校验忽略已关闭或被新弹窗覆盖的过期预览回调。
			if a.mainWindow().Confirms.StoragePurge != req {
				return
			}
			req.Loading = false
			if err != nil {
				req.PreviewReady = false
				req.PreviewErr = err.Error()
			} else {
				req.PreviewReady = true
				req.PreviewErr = ""
				req.RootCount = rootCount
				req.ChildCount = childCount
			}
			a.signals.Notify(kit.DomainOverlays)
		})
	}()
}

func (a *view) requestPurgeSessionsOlderThan(days int) {
	if !a.canPurgeSessions() || a.settings.StoragePurgeBusy || days <= 0 {
		return
	}
	cutoffMs := time.Now().AddDate(0, 0, -days).UnixMilli()
	req := &state.StoragePurgeConfirmState{
		Days:     days,
		CutoffMs: cutoffMs,
	}
	win := a.mainWindow()
	win.Confirms.StoragePurge = req
	win.SyncConfirmDialogSignals()
	a.loadPurgePreviewAsync(req, cutoffMs, 0, 0)
	a.signals.Notify(kit.DomainOverlays)
}

func (a *view) requestPurgeSessionsInDateRange() {
	if !a.canPurgeSessions() || a.settings.StorageRangeBusy {
		return
	}
	startMs, endMs, ok := form.ParseDateRange(a.settings.StorageDateStart, a.settings.StorageDateEnd)
	if !ok {
		a.settings.StorageDateErr = locales.SettingsStorageDateInvalid()
		a.signals.Notify(kit.DomainSettings)
		return
	}
	a.settings.StorageDateErr = ""
	req := &state.StoragePurgeConfirmState{
		Start:   a.settings.StorageDateStart,
		End:     a.settings.StorageDateEnd,
		StartMs: startMs,
		EndMs:   endMs,
	}
	win := a.mainWindow()
	win.Confirms.StoragePurge = req
	win.SyncConfirmDialogSignals()
	a.loadPurgePreviewAsync(req, 0, startMs, endMs)
	a.signals.Notify(kit.DomainSettings, kit.DomainOverlays)
}

func (a *view) confirmBatchDeleteArchivedSessions(ids []string) {
	if len(ids) == 0 || a.host.CleanupDeletedSessions == nil {
		return
	}
	if a.rt == nil || a.rt.Data == nil || a.rt.Data.Store == nil {
		a.cancelRunningViews(ids)
		a.host.CleanupDeletedSessions(ids)
		clear(a.settings.ArchivedSelected)
		a.settings.ArchivedSelectMode = false
		return
	}
	if a.settings.ArchivedClearBusy {
		return
	}
	selectedSet := make(map[string]bool, len(ids))
	copied := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" || selectedSet[id] {
			continue
		}
		selectedSet[id] = true
		copied = append(copied, id)
	}
	if len(copied) == 0 {
		return
	}
	a.settings.ArchivedClearBusy = true
	a.signals.Notify(kit.DomainSettings)
	cancelIDs := append([]string(nil), copied...)
	for _, item := range a.sessions() {
		if !selectedSet[item.ID] && (selectedSet[item.ParentSessionID] || (item.IsSubsession() && selectedSet[item.ParentID()])) {
			cancelIDs = append(cancelIDs, item.ID)
		}
	}
	a.cancelRunningViews(cancelIDs)

	store := a.rt.Data.Store
	finish := func(deleted []string, firstErr error) {
		a.settings.ArchivedClearBusy = false
		if len(deleted) > 0 {
			a.host.CleanupDeletedSessions(deleted)
			for _, id := range deleted {
				delete(a.settings.ArchivedSelected, id)
			}
			if a.host.ForgetSessionScratchAsync != nil {
				a.host.ForgetSessionScratchAsync(deleted...)
			}
		}
		if firstErr != nil {
			a.pushToast(ui.Toast{Title: locales.SettingsStoragePurgeFailed(firstErr.Error()), Type: "error"})
		} else {
			clear(a.settings.ArchivedSelected)
			a.settings.ArchivedSelectMode = false
		}
		if a.host.GarbageCollectMediaAsync != nil {
			a.host.GarbageCollectMediaAsync()
		}
		// 无论成功或部分失败均触发权威重读，使删除前已发出的在途旧快照失效。
		if a.host.ReloadSessions != nil {
			a.host.ReloadSessions()
		}
		a.signals.Notify(kit.DomainSettings)
		a.refreshStorageInfo()
	}
	accepted := state.SubmitSessionWrite(a.rt, func() ([]string, error) {
		var localDeleted []string
		var localErr error
		seen := make(map[string]bool, len(copied))
		for _, id := range copied {
			removedIDs, err := store.DeleteTree(context.Background(), id)
			if err != nil {
				if localErr == nil {
					localErr = err
				}
				continue
			}
			for _, rid := range removedIDs {
				if rid != "" && !seen[rid] {
					seen[rid] = true
					localDeleted = append(localDeleted, rid)
				}
			}
		}
		return localDeleted, localErr
	}, finish)
	if !accepted {
		a.settings.ArchivedClearBusy = false
		a.pushToast(ui.Toast{Title: locales.SettingsStoragePurgeFailed(context.Canceled.Error()), Type: "error"})
		a.signals.Notify(kit.DomainSettings)
	}
}

func formatPurgeConfirmDetail(m locales.Messages, pc *state.StoragePurgeConfirmState) string {
	detail := m.SettingsStoragePurgeRangeConfirmDetail(pc.Start, pc.End)
	if pc.Days > 0 {
		detail = m.SettingsStoragePurgeDaysConfirmDetail(pc.Days)
	}
	switch {
	case pc.Loading:
		return detail + "\n" + m.SettingsStoragePurgePreviewLoading()
	case pc.PreviewErr != "":
		return detail + "\n" + m.SettingsStoragePurgePreviewFailed(pc.PreviewErr)
	case !pc.PreviewReady:
		return detail
	case pc.RootCount > 0 && pc.ChildCount > 0:
		return detail + "\n" + m.SettingsStoragePurgePreviewCountsWithChildren(pc.RootCount, pc.ChildCount)
	case pc.RootCount > 0:
		return detail + "\n" + m.SettingsStoragePurgePreviewCounts(pc.RootCount)
	default:
		return detail + "\n" + m.SettingsStoragePurgePreviewEmpty()
	}
}

func (a *view) buildStorageAndArchiveConfirmDialogs(win *state.WindowScope) {
	if win == nil {
		win = a.mainWindow()
	}
	c := ui.Current()
	type purgeKey struct {
		pc           *state.StoragePurgeConfirmState
		loading      bool
		previewReady bool
		rootCount    int
		childCount   int
		previewErr   string
		loc          string
	}
	ui.DynamicOn(func() purgeKey {
		_ = a.signals.Watch(kit.DomainOverlays)
		pc := win.Confirms.StoragePurge
		if pc == nil {
			return purgeKey{loc: c.Locale()}
		}
		return purgeKey{
			pc:           pc,
			loading:      pc.Loading,
			previewReady: pc.PreviewReady,
			rootCount:    pc.RootCount,
			childCount:   pc.ChildCount,
			previewErr:   pc.PreviewErr,
			loc:          c.Locale(),
		}
	}, func(k purgeKey) {
		pc := k.pc
		if pc == nil {
			return
		}
		m := locales.In(k.loc)
		detail := formatPurgeConfirmDetail(m, pc)
		kit.ConfirmDialog(kit.ConfirmDialogSpec{
			BackdropKey:  "storage-purge-backdrop",
			DialogKey:    "storage-purge-confirm",
			Width:        420,
			EstHeight:    196,
			Title:        m.SettingsStoragePurgeConfirmTitle(),
			Detail:       detail,
			CancelKey:    "storage-purge-cancel",
			ConfirmKey:   "storage-purge-ok",
			ConfirmLabel: m.SettingsStoragePurgeConfirmAction(),
			ConfirmTone:  kit.DialogToneDanger,
			OnCancel: func() {
				win.Confirms.StoragePurge = nil
				win.SyncConfirmDialogSignals()
				a.signals.Notify(kit.DomainOverlays)
			},
			OnConfirm: func() {
				req := win.Confirms.StoragePurge
				win.Confirms.StoragePurge = nil
				win.SyncConfirmDialogSignals()
				a.signals.Notify(kit.DomainOverlays)
				if req == nil {
					return
				}
				if req.Days > 0 {
					a.purgeSessionsOlderThan(req.Days, req.CutoffMs)
				} else {
					a.purgeSessionsInDateRange(req.StartMs, req.EndMs)
				}
			},
		})
	})

	type batchKey struct {
		count int
		loc   string
	}
	ui.DynamicOn(func() batchKey {
		_ = a.signals.Watch(kit.DomainOverlays)
		return batchKey{count: len(win.Confirms.ArchivedBatchDeleteIDs), loc: c.Locale()}
	}, func(k batchKey) {
		count := k.count
		if count == 0 {
			return
		}
		m := locales.In(k.loc)
		kit.ConfirmDialog(kit.ConfirmDialogSpec{
			BackdropKey:  "arch-bdel-backdrop",
			DialogKey:    "arch-bdel-confirm",
			Width:        400,
			EstHeight:    176,
			Title:        m.SettingsArchivedBatchDeleteConfirmTitle(),
			Detail:       m.SettingsArchivedBatchDeleteConfirmDetail(count),
			CancelKey:    "arch-bdel-cancel",
			ConfirmKey:   "arch-bdel-ok",
			ConfirmLabel: m.CommonDelete(),
			ConfirmTone:  kit.DialogToneDanger,
			OnCancel: func() {
				win.Confirms.ArchivedBatchDeleteIDs = nil
				win.SyncConfirmDialogSignals()
				a.signals.Notify(kit.DomainOverlays)
			},
			OnConfirm: func() {
				pending := win.Confirms.ArchivedBatchDeleteIDs
				win.Confirms.ArchivedBatchDeleteIDs = nil
				win.SyncConfirmDialogSignals()
				a.signals.Notify(kit.DomainOverlays)
				a.confirmBatchDeleteArchivedSessions(pending)
			},
		})
	})
}
