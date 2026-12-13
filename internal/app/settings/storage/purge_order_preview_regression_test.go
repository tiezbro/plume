// purge_order_preview_regression_test.go 回归验证存储按日期清理严格先停跑命中会话再删库，并在确认弹窗异步展示顶层与子会话数量预览。
package storage

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestPurgeOlderThanCancelsRunningSessionsBeforeDBDeleteAndPreviewsCounts(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "storage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	parentOld, err := store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	childOld, err := store.CreateWithOptions(ctx, session.CreateOptions{ParentID: parentOld.ID, Owner: "plume.side-chat"})
	if err != nil {
		t.Fatal(err)
	}

	// 在测试中把事件调度队列显式泵入当前主线程，完全模拟 UI 主线程派发且零 time.Sleep。
	dispatchCh := make(chan func(), 32)
	drainDispatch := func(until func() bool) {
		deadline := time.After(3 * time.Second)
		for !until() {
			select {
			case fn := <-dispatchCh:
				fn()
			case <-deadline:
				t.Fatal("timed out waiting for storage purge UI dispatch")
			}
		}
	}

	var (
		mu       sync.Mutex
		events   []string
		cleaned  []string
		doneCh   = make(chan struct{})
		doneOnce sync.Once
	)
	recordEvent := func(ev string) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}
	store.OnDeleted(func(id string) {
		recordEvent("db-delete:" + id)
	})

	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir: t.TempDir(),
		Store:   store,
		Dispatch: func(fn func()) {
			dispatchCh <- fn
		},
	})
	defer rt.Close(time.Second, nil, nil)

	a := &state.App{
		DataDir: t.TempDir(),
		Prefs:   state.DefaultPreferences(),
		RT:      rt,
		Views: map[string]*state.SessionView{
			parentOld.ID: {
				Id:     parentOld.ID,
				Cancel: func() { recordEvent("cancel:" + parentOld.ID) },
			},
			childOld.ID: {
				Id:     childOld.ID,
				Cancel: func() { recordEvent("cancel:" + childOld.ID) },
			},
		},
	}
	host := &Host{
		CleanupDeletedSessions: func(ids []string) {
			mu.Lock()
			cleaned = append(cleaned, ids...)
			mu.Unlock()
			doneOnce.Do(func() { close(doneCh) })
		},
	}
	v := &view{App: a, host: host.orEmpty()}

	// 1. 先打开清理确认弹窗并等待只读预览回调落地，断言准确算出 1 个顶层会话 + 1 个子会话。
	futureCutoff := time.Now().Add(time.Hour).UnixMilli()
	req := &state.StoragePurgeConfirmState{Days: 7, CutoffMs: futureCutoff}
	a.Overlays.Confirms.StoragePurge = req
	v.loadPurgePreviewAsync(req, futureCutoff, 0, 0)
	drainDispatch(func() bool { return !req.Loading })

	if req.PreviewErr != "" || req.RootCount != 1 || req.ChildCount != 1 {
		t.Fatalf("unexpected purge preview state: %+v", *req)
	}

	// 验证确认弹窗中英文均展示预览数量且信号干净。
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	for _, loc := range []string{"zh-Hans", "en"} {
		locale := loc
		tester := ui.NewTester(func() {
			ui.Current().Root().Style(s.Background(p.Shell))
			BuildStorageAndArchiveConfirmDialogs(a, host)
		}, 900, 600)
		tester.SetLocale(locale)
		defer tester.SetLocale("")
		tester.Frame()
		txt := strings.Join(tester.Texts(), "\n")
		if locale == "zh-Hans" && (!strings.Contains(txt, "预计清理 1 个顶层会话") || !strings.Contains(txt, "1 个子会话")) {
			t.Fatalf("中文确认弹窗未显示待清理预览数量: %s", txt)
		}
		if locale == "en" && (!strings.Contains(txt, "Will delete 1 top-level session") || !strings.Contains(txt, "1 child session included")) {
			t.Fatalf("英文确认弹窗未显示待清理预览数量: %s", txt)
		}
		assertCleanSignals(t, tester)
	}

	// 2. 触发正式清理，断言两个运行中会话的 Cancel 均严格先于 SQLite db-delete 发生。
	v.purgeSessionsOlderThan(7, futureCutoff)
	drainDispatch(func() bool {
		select {
		case <-doneCh:
			return !a.Settings.StoragePurgeBusy
		default:
			return false
		}
	})

	mu.Lock()
	gotEvents := slices.Clone(events)
	gotCleaned := slices.Clone(cleaned)
	mu.Unlock()

	cancelParentIdx := slices.Index(gotEvents, "cancel:"+parentOld.ID)
	cancelChildIdx := slices.Index(gotEvents, "cancel:"+childOld.ID)
	firstDeleteIdx := slices.IndexFunc(gotEvents, func(ev string) bool { return strings.HasPrefix(ev, "db-delete:") })
	if cancelParentIdx < 0 || cancelChildIdx < 0 || firstDeleteIdx < 0 {
		t.Fatalf("事件序列不完整: %v", gotEvents)
	}
	if cancelParentIdx > firstDeleteIdx || cancelChildIdx > firstDeleteIdx {
		t.Fatalf("存在带跑删库顺序违例，Cancel 必须早于 db-delete: %v", gotEvents)
	}
	if !slices.Contains(gotCleaned, parentOld.ID) || !slices.Contains(gotCleaned, childOld.ID) {
		t.Fatalf("CleanupDeletedSessions 漏掉被删会话: %v", gotCleaned)
	}

	// 顺便核对多语格式化函数在英文单复数下均正常，且未就绪预览绝不误报零命中。
	enMsg := locales.In("en")
	if !strings.Contains(enMsg.SettingsStoragePurgePreviewCounts(2), "2 top-level sessions") {
		t.Fatalf("unexpected en plural preview: %s", enMsg.SettingsStoragePurgePreviewCounts(2))
	}
	noDispatchRT := state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir(), Store: store})
	defer noDispatchRT.Close(time.Second, nil, nil)
	noDispatchView := &view{App: &state.App{RT: noDispatchRT}, host: host.orEmpty()}
	unreadyReq := &state.StoragePurgeConfirmState{Days: 7, CutoffMs: futureCutoff}
	noDispatchView.loadPurgePreviewAsync(unreadyReq, futureCutoff, 0, 0)
	if unreadyReq.Loading || unreadyReq.PreviewReady {
		t.Fatalf("DispatchFn 为空时应保持未加载且未就绪: %+v", *unreadyReq)
	}
	if detail := formatPurgeConfirmDetail(enMsg, unreadyReq); strings.Contains(detail, enMsg.SettingsStoragePurgePreviewEmpty()) {
		t.Fatalf("未就绪预览不得误展示零命中文案: %s", detail)
	}
	readyEmptyReq := &state.StoragePurgeConfirmState{Days: 7, CutoffMs: futureCutoff, PreviewReady: true}
	if detail := formatPurgeConfirmDetail(enMsg, readyEmptyReq); !strings.Contains(detail, enMsg.SettingsStoragePurgePreviewEmpty()) {
		t.Fatalf("已就绪且零命中时应展示零命中文案: %s", detail)
	}
}
