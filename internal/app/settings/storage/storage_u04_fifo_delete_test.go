// storage_u04_fifo_delete_test.go 回归验证 U04/M008：存储三条批量删库路径统一走 DBWriter FIFO、拒收复位忙碌态与删后重读失效旧快照。
package storage

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"plume/internal/app/state"
	"plume/internal/core/session"
)

func drainStorageUntil(t *testing.T, ch <-chan func(), done func() bool) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for !done() {
		select {
		case fn := <-ch:
			fn()
		case <-deadline:
			t.Fatal("timed out waiting for storage UI dispatch")
		}
	}
}

func openU04StorageStore(t *testing.T) *session.Store {
	t.Helper()
	store, err := session.Open(context.Background(), filepath.Join(t.TempDir(), "u04-storage.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestU04StorageThreeBatchDeletePathsFIFOAndReloadInvalidation(t *testing.T) {
	t.Run("executePurgeSessions_uses_dbwriter_fifo_and_reloads", func(t *testing.T) {
		ctx := context.Background()
		store := openU04StorageStore(t)
		root, err := store.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		child, err := store.CreateWithOptions(ctx, session.CreateOptions{ParentID: root.ID, Owner: "plume.side-chat"})
		if err != nil {
			t.Fatal(err)
		}

		dispatchCh := make(chan func(), 32)
		rt := state.NewRuntime(state.RuntimeOptions{
			DataDir:  t.TempDir(),
			Store:    store,
			Dispatch: func(fn func()) { dispatchCh <- fn },
		})
		defer rt.Close(time.Second, nil, nil)

		var mu sync.Mutex
		var order []string
		record := func(step string) {
			mu.Lock()
			order = append(order, step)
			mu.Unlock()
		}
		store.OnDeleted(func(id string) { record("db-delete:" + id) })

		var cleaned, scratched []string
		gcCount, reloadCount := 0, 0
		a := &state.App{
			DataDir: t.TempDir(),
			Prefs:   state.DefaultPreferences(),
			RT:      rt,
			Views: map[string]*state.SessionView{
				root.ID:  {Id: root.ID, Cancel: func() { record("cancel:" + root.ID) }},
				child.ID: {Id: child.ID, Cancel: func() { record("cancel:" + child.ID) }},
			},
		}
		host := &Host{
			CleanupDeletedSessions:    func(ids []string) { cleaned = append(cleaned, ids...) },
			ForgetSessionScratchAsync: func(ids ...string) { scratched = append(scratched, ids...) },
			GarbageCollectMediaAsync:  func() { gcCount++ },
			ReloadSessions:            func() { reloadCount++ },
		}

		// 卡住 DBWriter：若 executePurgeSessions 仍绕开 DBWriter 裸起协程，db-delete 会越过 barrier 先执行。
		barrier := make(chan struct{})
		if !rt.Data.DBWriter.Submit(func() {
			<-barrier
			record("fifo-barrier-released")
		}) {
			t.Fatal("barrier submit failed")
		}

		v := newView(a, host)
		futureCutoff := time.Now().Add(time.Hour).UnixMilli()
		v.purgeSessionsOlderThan(7, futureCutoff)

		// 等待预览回调在主线程跑完（已完成 cancel 并把 DeleteSessionsByIDs 排进 DBWriter）。
		drainStorageUntil(t, dispatchCh, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return slices.Contains(order, "cancel:"+root.ID) && slices.Contains(order, "cancel:"+child.ID)
		})
		mu.Lock()
		for _, ev := range order {
			if len(ev) >= 10 && ev[:10] == "db-delete:" {
				mu.Unlock()
				t.Fatalf("executePurgeSessions 绕开了 DBWriter FIFO，在屏障释放前执行了删库：%v", order)
			}
		}
		mu.Unlock()

		close(barrier)
		drainStorageUntil(t, dispatchCh, func() bool { return !a.Settings.StoragePurgeBusy && reloadCount > 0 })

		mu.Lock()
		gotOrder := slices.Clone(order)
		mu.Unlock()
		barrierIdx := slices.Index(gotOrder, "fifo-barrier-released")
		delRootIdx := slices.Index(gotOrder, "db-delete:"+root.ID)
		if barrierIdx < 0 || delRootIdx < 0 || delRootIdx < barrierIdx {
			t.Fatalf("删库必须严格排在 DBWriter 屏障之后：order=%v", gotOrder)
		}
		if !slices.Contains(cleaned, root.ID) || !slices.Contains(cleaned, child.ID) ||
			!slices.Contains(scratched, root.ID) || gcCount != 1 || reloadCount != 1 {
			t.Fatalf("清理收尾不完整：cleaned=%v scratched=%v gc=%d reload=%d", cleaned, scratched, gcCount, reloadCount)
		}
	})

	t.Run("deleteAllArchivedSessions_uses_dbwriter_fifo_and_reloads_on_success", func(t *testing.T) {
		ctx := context.Background()
		store := openU04StorageStore(t)
		arch, err := store.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		change, err := store.SetArchived(ctx, arch.ID, true)
		arch = change.Summary
		if err != nil {
			t.Fatal(err)
		}

		dispatchCh := make(chan func(), 32)
		rt := state.NewRuntime(state.RuntimeOptions{
			DataDir:  t.TempDir(),
			Store:    store,
			Dispatch: func(fn func()) { dispatchCh <- fn },
		})
		defer rt.Close(time.Second, nil, nil)

		var mu sync.Mutex
		var order []string
		record := func(step string) {
			mu.Lock()
			order = append(order, step)
			mu.Unlock()
		}
		store.OnDeleted(func(id string) { record("db-delete:" + id) })

		var cleaned, scratched []string
		gcCount, reloadCount := 0, 0
		a := &state.App{
			DataDir:  t.TempDir(),
			Prefs:    state.DefaultPreferences(),
			RT:       rt,
			Sessions: []session.Summary{arch},
			Settings: state.SettingsUIState{
				ArchivedSelectMode: true,
				ArchivedSelected:   map[string]bool{arch.ID: true},
			},
			Views: map[string]*state.SessionView{
				arch.ID: {Id: arch.ID, Cancel: func() { record("cancel:" + arch.ID) }},
			},
		}
		host := &Host{
			CleanupDeletedSessions:    func(ids []string) { cleaned = append(cleaned, ids...) },
			ForgetSessionScratchAsync: func(ids ...string) { scratched = append(scratched, ids...) },
			GarbageCollectMediaAsync:  func() { gcCount++ },
			ReloadSessions:            func() { reloadCount++ },
		}

		barrier := make(chan struct{})
		if !rt.Data.DBWriter.Submit(func() {
			<-barrier
			record("fifo-barrier-released")
		}) {
			t.Fatal("barrier submit failed")
		}

		DeleteAllArchivedSessions(a, host)
		if !a.Settings.ArchivedClearBusy {
			t.Fatal("清空已归档受理后应置位 ArchivedClearBusy")
		}
		if len(cleaned) != 0 {
			t.Fatalf("删库完成前不得提前调用 CleanupDeletedSessions：%v", cleaned)
		}

		close(barrier)
		drainStorageUntil(t, dispatchCh, func() bool { return !a.Settings.ArchivedClearBusy && reloadCount > 0 })

		mu.Lock()
		gotOrder := slices.Clone(order)
		mu.Unlock()
		if slices.Index(gotOrder, "cancel:"+arch.ID) < 0 ||
			slices.Index(gotOrder, "db-delete:"+arch.ID) < slices.Index(gotOrder, "fifo-barrier-released") {
			t.Fatalf("deleteAllArchivedSessions 未遵守先停跑再 DBWriter FIFO 删库顺序：order=%v", gotOrder)
		}
		if !slices.Contains(cleaned, arch.ID) || !slices.Contains(scratched, arch.ID) || gcCount != 1 || reloadCount != 1 {
			t.Fatalf("deleteAllArchivedSessions 收尾不完整：cleaned=%v scratched=%v gc=%d reload=%d", cleaned, scratched, gcCount, reloadCount)
		}
		if a.Settings.ArchivedSelectMode || len(a.Settings.ArchivedSelected) != 0 {
			t.Fatalf("deleteAllArchivedSessions 成功后应清空选择态：mode=%v sel=%v", a.Settings.ArchivedSelectMode, a.Settings.ArchivedSelected)
		}
	})

	t.Run("confirmBatchDeleteArchivedSessions_uses_dbwriter_fifo_and_reloads_on_success", func(t *testing.T) {
		ctx := context.Background()
		store := openU04StorageStore(t)
		arch1, err := store.Create(ctx)
		if err != nil {
			t.Fatal(err)
		}
		child1, err := store.CreateWithOptions(ctx, session.CreateOptions{ParentID: arch1.ID, Owner: "plume.subagents"})
		if err != nil {
			t.Fatal(err)
		}
		change, err := store.SetArchived(ctx, arch1.ID, true)
		arch1 = change.Summary
		if err != nil {
			t.Fatal(err)
		}

		dispatchCh := make(chan func(), 32)
		rt := state.NewRuntime(state.RuntimeOptions{
			DataDir:  t.TempDir(),
			Store:    store,
			Dispatch: func(fn func()) { dispatchCh <- fn },
		})
		defer rt.Close(time.Second, nil, nil)

		var mu sync.Mutex
		var order []string
		record := func(step string) {
			mu.Lock()
			order = append(order, step)
			mu.Unlock()
		}
		store.OnDeleted(func(id string) { record("db-delete:" + id) })

		var cleaned, scratched []string
		gcCount, reloadCount := 0, 0
		a := &state.App{
			DataDir:  t.TempDir(),
			Prefs:    state.DefaultPreferences(),
			RT:       rt,
			Sessions: []session.Summary{arch1, child1},
			Settings: state.SettingsUIState{
				ArchivedSelectMode: true,
				ArchivedSelected:   map[string]bool{arch1.ID: true},
			},
			Views: map[string]*state.SessionView{
				arch1.ID:  {Id: arch1.ID, Cancel: func() { record("cancel:" + arch1.ID) }},
				child1.ID: {Id: child1.ID, Cancel: func() { record("cancel:" + child1.ID) }},
			},
		}
		host := &Host{
			CleanupDeletedSessions:    func(ids []string) { cleaned = append(cleaned, ids...) },
			ForgetSessionScratchAsync: func(ids ...string) { scratched = append(scratched, ids...) },
			GarbageCollectMediaAsync:  func() { gcCount++ },
			ReloadSessions:            func() { reloadCount++ },
		}

		barrier := make(chan struct{})
		if !rt.Data.DBWriter.Submit(func() {
			<-barrier
			record("fifo-barrier-released")
		}) {
			t.Fatal("barrier submit failed")
		}

		v := newView(a, host)
		v.confirmBatchDeleteArchivedSessions([]string{arch1.ID})
		if !a.Settings.ArchivedClearBusy {
			t.Fatal("批量删除已归档受理后应置位 ArchivedClearBusy")
		}
		if len(cleaned) != 0 || len(a.Settings.ArchivedSelected) == 0 {
			t.Fatalf("删库完成前不得提前清 UI 或勾选态：cleaned=%v selected=%v", cleaned, a.Settings.ArchivedSelected)
		}

		close(barrier)
		drainStorageUntil(t, dispatchCh, func() bool { return !a.Settings.ArchivedClearBusy && reloadCount > 0 })

		mu.Lock()
		gotOrder := slices.Clone(order)
		mu.Unlock()
		barrierIdx := slices.Index(gotOrder, "fifo-barrier-released")
		if slices.Index(gotOrder, "cancel:"+arch1.ID) < 0 ||
			slices.Index(gotOrder, "cancel:"+child1.ID) < 0 ||
			slices.Index(gotOrder, "db-delete:"+arch1.ID) < barrierIdx {
			t.Fatalf("confirmBatchDeleteArchivedSessions 未遵守先停跑再 DBWriter FIFO 删库顺序：order=%v", gotOrder)
		}
		if !slices.Contains(cleaned, arch1.ID) || !slices.Contains(cleaned, child1.ID) ||
			!slices.Contains(scratched, arch1.ID) || !slices.Contains(scratched, child1.ID) ||
			gcCount != 1 || reloadCount != 1 {
			t.Fatalf("confirmBatchDeleteArchivedSessions 收尾不完整：cleaned=%v scratched=%v gc=%d reload=%d", cleaned, scratched, gcCount, reloadCount)
		}
		if a.Settings.ArchivedSelectMode || len(a.Settings.ArchivedSelected) != 0 {
			t.Fatalf("无错完成后应清空批量选择态：mode=%v sel=%v", a.Settings.ArchivedSelectMode, a.Settings.ArchivedSelected)
		}
	})
}

func TestU04StorageThreeBatchDeletePathsDBWriterRejectionResetsBusyFlags(t *testing.T) {
	ctx := context.Background()
	store := openU04StorageStore(t)
	created, err := store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	change, err := store.SetArchived(ctx, created.ID, true)
	created = change.Summary
	if err != nil {
		t.Fatal(err)
	}

	dispatchCh := make(chan func(), 32)
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  t.TempDir(),
		Store:    store,
		Dispatch: func(fn func()) { dispatchCh <- fn },
	})
	defer rt.Close(time.Second, nil, nil)
	// 关闭 DBWriter 模拟所有三条批量删除路径遇队列拒收。
	rt.Data.DBWriter.Close()

	cleanupCalls := 0
	a := &state.App{
		DataDir:  t.TempDir(),
		Prefs:    state.DefaultPreferences(),
		RT:       rt,
		Sessions: []session.Summary{created},
		Settings: state.SettingsUIState{
			ArchivedSelectMode: true,
			ArchivedSelected:   map[string]bool{created.ID: true},
		},
	}
	host := &Host{
		CleanupDeletedSessions: func([]string) { cleanupCalls++ },
	}
	v := newView(a, host)

	// 1. 按天数清理（StoragePurgeBusy）。
	futureCutoff := time.Now().Add(time.Hour).UnixMilli()
	v.purgeSessionsOlderThan(7, futureCutoff)
	drainStorageUntil(t, dispatchCh, func() bool { return !a.Settings.StoragePurgeBusy })

	// 2. 按日期区间清理（StorageRangeBusy）。
	v.purgeSessionsInDateRange(1, futureCutoff)
	drainStorageUntil(t, dispatchCh, func() bool { return !a.Settings.StorageRangeBusy })

	// 3. 清空全部已归档（ArchivedClearBusy）。
	v.deleteAllArchivedSessions()
	if a.Settings.ArchivedClearBusy {
		t.Fatal("deleteAllArchivedSessions 遇拒收必须立即复位 ArchivedClearBusy")
	}

	// 4. 批量删除勾选已归档（ArchivedClearBusy）。
	v.confirmBatchDeleteArchivedSessions([]string{created.ID})
	if a.Settings.ArchivedClearBusy {
		t.Fatal("confirmBatchDeleteArchivedSessions 遇拒收必须立即复位 ArchivedClearBusy")
	}

	if cleanupCalls != 0 {
		t.Fatalf("拒收路径不得提前调用 CleanupDeletedSessions：got=%d", cleanupCalls)
	}
	if !a.Settings.ArchivedSelectMode || !a.Settings.ArchivedSelected[created.ID] {
		t.Fatalf("拒收路径不得提前清空归档勾选态：mode=%v sel=%v", a.Settings.ArchivedSelectMode, a.Settings.ArchivedSelected)
	}
	if len(a.PendingToasts) != 4 {
		t.Fatalf("4 次拒收调用均应推送错误 Toast，实际 %d 条：%+v", len(a.PendingToasts), a.PendingToasts)
	}
	for i, toast := range a.PendingToasts {
		if toast.Type != "error" {
			t.Fatalf("第 %d 条拒收 Toast 类型应为 error，实际 %+v", i+1, toast)
		}
	}
}
