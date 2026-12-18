// browser_persistence_errors_test.go 验证 PR-9 的三类持久化与错误闭环：
// 1. 损坏 browser.json 留证备份、不静默触发启动期 Chrome Cookie 清理；
// 2. 并发建页期间目标 URL 变更后的补偿 h.Load 报错向调用方传播；
// 3. 取消同步遇索引写盘失败时返回聚合错误并更新 Paused / LastErrMessage。
package web

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type failingCompLoadHandle struct {
	*fakeBrowserPageHandle
	loadErr error
}

func (h *failingCompLoadHandle) Load(ctx context.Context, target ResolvedTarget) error {
	if h.loadErr != nil {
		return h.loadErr
	}
	return h.fakeBrowserPageHandle.Load(ctx, target)
}

func TestBrowserSettingsCorruptBackupAndSkipStartupCleanup(t *testing.T) {
	dataDir := t.TempDir()
	settingsPath := BrowserSettingsFilePath(dataDir)
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath, []byte(`{"chromeCookieSync": true, broken`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 预置 chrome-cleanup.json，模拟用户此前已启用同步并落盘了已同步的 Cookie 索引。
	indexPath := filepath.Join(dataDir, "plugins-data", BrowserPluginID, "chrome-cleanup.json")
	if err := os.WriteFile(indexPath, []byte(`{"keys":[".example.com\u0000/\u0000sid"]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	drv := newFakePageDriver()
	reader := &fakeChromeSyncReader{}
	svc := NewService(ServiceOptions{
		DataDir:            dataDir,
		PageDriver:         drv,
		ChromeCookieReader: reader,
	})
	defer svc.Close()

	// 1. 损坏的 browser.json 必须被自动隔离备份为 .corrupt-*.bak。
	matches, err := filepath.Glob(settingsPath + ".corrupt-*.bak")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("期望损坏的 browser.json 生成 1 份 .corrupt-*.bak 备份，got=%v", matches)
	}

	// 2. browser.json 损坏时，LoadErr 非空且启动对账绝不得按默认 ChromeCookieSync=false 误清用户已同步的 Cookie。
	if svc.BrowserSettings().LoadErr() == nil {
		t.Fatal("损坏的 browser.json 必须记录非空 LoadErr()")
	}
	if svc.BrowserSettings().ConsumeLoadErrNotice() == nil || svc.BrowserSettings().ConsumeLoadErrNotice() != nil {
		t.Fatal("ConsumeLoadErrNotice 应对同一次加载错误仅上报一次")
	}
	if apply := svc.ReconcileChromeSyncOnStartup(); apply != nil {
		t.Fatal("browser.json 加载失败时 ReconcileChromeSyncOnStartup 必须返回 nil 跳过自动清理")
	}

	// 3. 后续通过 Update 成功落盘合法设置后，LoadErr 自动恢复为 nil。
	if _, err := svc.BrowserSettings().Update(func(st *BrowserSettings) {
		st.DefaultZoom = 1.25
	}); err != nil {
		t.Fatalf("Update after corrupt backup failed: %v", err)
	}
	if svc.BrowserSettings().LoadErr() != nil {
		t.Fatalf("Update 成功落盘后 LoadErr 应清零，got=%v", svc.BrowserSettings().LoadErr())
	}
}

func TestEnsureTabHandlePropagatesCompensationLoadError(t *testing.T) {
	drv := newFakePageDriver()
	createStarted := make(chan struct{})
	releaseCreate := make(chan struct{})
	wantErr := errors.New("compensation load boom")

	drv.onBrowserCreate = func(_ context.Context, req BrowserPageCreateRequest) (BrowserPageHandle, error) {
		close(createStarted)
		<-releaseCreate
		base := newFakeBrowserPageHandle(req.Binding, req.Target.URL, req.Target.DisplayLabel)
		return &failingCompLoadHandle{
			fakeBrowserPageHandle: base,
			loadErr:               wantErr,
		}, nil
	}

	mgr := NewBrowserManager(nil, drv, NewBrowserSettingsStore(""))
	targetA := ResolvedTarget{URL: "https://example.com/a", DisplayLabel: "A"}
	targetB := ResolvedTarget{URL: "https://example.com/b", DisplayLabel: "B"}

	prep, err := mgr.PrepareOpenTab("s1", targetA, true, false)
	if err != nil {
		t.Fatalf("PrepareOpenTab: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		_, _, err := mgr.CompleteOpenTab(context.Background(), prep)
		errCh <- err
	}()

	<-createStarted
	// 在 NewBrowserPage 尚未完成期间，并发把同一 tab 的目标 URL 改为 targetB。
	mgr.mutate(func(next *browserManagerState) bool {
		pool := next.sessions["s1"]
		tab := findTab(pool, prep.Info.ID)
		if tab == nil {
			return false
		}
		tab.target = targetB
		return true
	})
	close(releaseCreate)

	select {
	case gotErr := <-errCh:
		if !errors.Is(gotErr, wantErr) {
			t.Fatalf("并发建页后补偿 h.Load 失败必须向上返回错误，want=%v got=%v", wantErr, gotErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("CompleteOpenTab 超时")
	}
}

func TestChromeSyncCanceledIndexSaveFailurePropagatesErrorAndStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses directory replacement to trigger deterministic index save failure")
	}
	dir := t.TempDir()
	indexPath := filepath.Join(dir, "chrome-cleanup.json")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	reader := &fakeChromeSyncReader{
		cookies: []SyncCookie{
			{Domain: ".a.example.com", Path: "/", Name: "c1", Value: "v1", Secure: true},
			{Domain: ".b.example.com", Path: "/", Name: "c2", Value: "v2", Secure: true},
		},
	}
	wroteFirst := false
	sink := &selectiveCookieSink{
		setFn: func(SyncCookie) error {
			if !wroteFirst {
				wroteFirst = true
				// 写入第 1 条后将清理索引父目录改为只读并取消 ctx，使 persistCanceledProgress 的 saveIndex 必败。
				if err := os.Chmod(dir, 0o500); err != nil {
					t.Errorf("chmod dir: %v", err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
				cancel()
			}
			return nil
		},
	}

	syncer := NewChromeSyncer(reader, sink)
	if err := syncer.LoadCleanupIndex(indexPath); err != nil {
		t.Fatalf("LoadCleanupIndex: %v", err)
	}
	var notified []ChromeSyncStatus
	syncer.SetOnStatus(func(st ChromeSyncStatus) {
		notified = append(notified, st)
	})

	err := syncer.SyncOnce(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("期望返回包含 context.Canceled 的错误，got=%v", err)
	}
	if errors.Is(err, context.Canceled) && err.Error() == context.Canceled.Error() {
		t.Fatalf("取消同步遇索引写盘失败必须返回聚合错误（同时包含索引错误），got=%v", err)
	}
	st := syncer.Status()
	if !st.Paused || strings.TrimSpace(st.LastErrMessage) == "" {
		t.Fatalf("索引写盘失败必须将状态置为 Paused=true 并写入 LastErrMessage，got=%+v", st)
	}
	if len(notified) == 0 || !notified[len(notified)-1].Paused {
		t.Fatalf("索引写盘失败必须通知 onStatus 回调，got=%+v", notified)
	}
}
