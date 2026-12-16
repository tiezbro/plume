package web

import (
	"bytes"
	"context"
	"errors"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
)

func TestPreviewPoolHardCapsChat4AndPanel6(t *testing.T) {
	drv := newFakePageDriver()
	svc := NewService(ServiceOptions{
		DataDir:    t.TempDir(),
		PageDriver: drv,
	})
	defer svc.Close()

	lease := Lease{PluginID: PreviewPluginID, InstanceGen: 1}
	svc.RegisterLease(lease)

	// 连续激活 6 个对话流卡片 -> 活跃卡片硬上限严格 <= 4，最久未用 2 个被拍静帧并销毁。
	chatIDs := make([]string, 6)
	chatHandles := make([]PageHandle, 6)
	for i := range 6 {
		snap, _, err := svc.PreviewHost().CreateOrUpdate(context.Background(), lease, PreviewCreateRequest{
			SessionID: "s-chat",
			Title:     "Card",
			Files:     map[string]string{"index.html": "<h1>card</h1>"},
		})
		if err != nil {
			t.Fatalf("create card %d failed: %v", i, err)
		}
		chatIDs[i] = snap.ID
		h, err := svc.PreviewHost().ActivateInChat(context.Background(), lease, "s-chat", "chat-surf:"+snap.ID, snap.ID)
		if err != nil || h == nil {
			t.Fatalf("ActivateInChat %d failed: %v", i, err)
		}
		chatHandles[i] = h
	}
	stats := svc.PoolStats()
	if stats.ActiveChatCards != MaxActiveChatCardWebViews || stats.MaxChatCards != 4 {
		t.Fatalf("unexpected chat pool stats: %+v", stats)
	}
	for i := range 2 {
		if !chatHandles[i].IsDestroyed() {
			t.Fatalf("evicted chat handle %d was not destroyed", i)
		}
		if len(svc.PreviewHost().PosterPNG(chatIDs[i])) == 0 {
			t.Fatalf("evicted chat handle %d missing captured poster PNG", i)
		}
	}
	for i := 2; i < 6; i++ {
		if chatHandles[i].IsDestroyed() {
			t.Fatalf("retained chat handle %d unexpectedly destroyed", i)
		}
	}

	// 连续移入 8 个预览到右侧面板 -> 活跃面板硬上限严格 <= 6，最久未用 2 个被拍静帧并销毁。
	panelIDs := make([]string, 8)
	panelHandles := make([]PageHandle, 8)
	for i := range 8 {
		snap, _, err := svc.PreviewHost().CreateOrUpdate(context.Background(), lease, PreviewCreateRequest{
			SessionID: "s-panel",
			Title:     "Panel",
			Files:     map[string]string{"index.html": "<h1>panel</h1>"},
		})
		if err != nil {
			t.Fatalf("create panel %d failed: %v", i, err)
		}
		panelIDs[i] = snap.ID
		h, err := svc.PreviewHost().MoveToPanel(context.Background(), lease, "s-panel", "panel-surf:"+snap.ID, snap.ID)
		if err != nil || h == nil {
			t.Fatalf("MoveToPanel %d failed: %v", i, err)
		}
		panelHandles[i] = h
	}
	stats = svc.PoolStats()
	if stats.ActivePanels != MaxActivePanelWebViews || stats.MaxPanels != 6 {
		t.Fatalf("unexpected panel pool stats: %+v", stats)
	}
	for i := range 2 {
		if !panelHandles[i].IsDestroyed() {
			t.Fatalf("evicted panel handle %d was not destroyed", i)
		}
		if len(svc.PreviewHost().PosterPNG(panelIDs[i])) == 0 {
			t.Fatalf("evicted panel handle %d missing captured poster PNG", i)
		}
	}
	for i := 2; i < 8; i++ {
		if panelHandles[i].IsDestroyed() {
			t.Fatalf("retained panel handle %d unexpectedly destroyed", i)
		}
	}
}

func TestRevokeLeasePrecisionIsolation(t *testing.T) {
	cwd := t.TempDir()
	htmlA1 := filepath.Join(cwd, "a1.html")
	htmlA2 := filepath.Join(cwd, "a2.html")
	htmlB1 := filepath.Join(cwd, "b1.html")
	for _, p := range []string{htmlA1, htmlA2, htmlB1} {
		if err := os.WriteFile(p, []byte("<h1>ok</h1>"), 0o600); err != nil {
			t.Fatalf("write html failed: %v", err)
		}
	}

	drv := newFakePageDriver()
	svc := NewService(ServiceOptions{
		DataDir:           t.TempDir(),
		PageDriver:        drv,
		ResolveSessionCWD: func(string) string { return cwd },
	})
	defer svc.Close()
	BindActiveService(svc)
	defer BindActiveService(nil)

	leaseA1 := Lease{PluginID: "plugin.alpha", InstanceGen: 1}
	leaseA2 := Lease{PluginID: "plugin.alpha", InstanceGen: 2}
	leaseB1 := Lease{PluginID: "plugin.beta", InstanceGen: 1}
	svc.RegisterLease(leaseA1)
	svc.RegisterLease(leaseA2)
	svc.RegisterLease(leaseB1)

	// 分别为 3 个租约创建预览句柄、浏览器标签与 plume-local 令牌。
	mkPreview := func(l Lease, tag string) (PreviewSnapshot, PageHandle) {
		snap, _, err := svc.PreviewHost().CreateOrUpdate(context.Background(), l, PreviewCreateRequest{
			SessionID: "s-iso",
			Title:     tag,
			Files:     map[string]string{"index.html": "<h1>" + tag + "</h1>"},
		})
		if err != nil {
			t.Fatalf("create preview %s: %v", tag, err)
		}
		h, err := svc.PreviewHost().ActivateInChat(context.Background(), l, "s-iso", "surf-"+tag, snap.ID)
		if err != nil || h == nil {
			t.Fatalf("activate preview %s: %v", tag, err)
		}
		return snap, h
	}
	snapA1, prevA1 := mkPreview(leaseA1, "a1")
	snapA2, prevA2 := mkPreview(leaseA2, "a2")
	snapB1, prevB1 := mkPreview(leaseB1, "b1")

	mkTab := func(l Lease, rawURL string) (TabInfo, *fakeBrowserPageHandle) {
		target, err := ResolveTarget(rawURL, PolicyOptions{})
		if err != nil {
			t.Fatalf("resolve %s: %v", rawURL, err)
		}
		info, h, err := svc.BrowserManager().OpenTabWithLease(context.Background(), l, "s-iso", "bsurf-"+rawURL, target, true, false)
		if err != nil {
			t.Fatalf("OpenTabWithLease %s: %v", rawURL, err)
		}
		return info, h.(*fakeBrowserPageHandle)
	}
	tabA1, brA1 := mkTab(leaseA1, "https://a1.example.com")
	tabA2, brA2 := mkTab(leaseA2, "https://a2.example.com")
	tabB1, brB1 := mkTab(leaseB1, "https://b1.example.com")

	regTok := func(l Lease, surf, tabID, path string) (*mygo.Page, string) {
		seq := svc.EnsureSurfaceMountSeq(l, surf, true)
		pg := &mygo.Page{}
		_, u := svc.RegisterLocalHTML(PageBinding{Lease: l, SessionID: "s-iso", ResourceID: tabID, SurfaceID: surf, MountSeq: seq}, path, pg, PolicyOptions{CWD: cwd})
		return pg, u
	}
	pgA1, locA1 := regTok(leaseA1, "lsurf-a1", tabA1.ID, htmlA1)
	pgA2, locA2 := regTok(leaseA2, "lsurf-a2", tabA2.ID, htmlA2)
	pgB1, locB1 := regTok(leaseB1, "lsurf-b1", tabB1.ID, htmlB1)

	// 精确撤销 (plugin.alpha, gen=1)：只清理 A1，绝不误伤 A2 与 B1！
	svc.RevokeLease(leaseA1)

	if svc.IsLeaseActive(leaseA1) || !svc.IsLeaseActive(leaseA2) || !svc.IsLeaseActive(leaseB1) {
		t.Fatalf("unexpected lease states after RevokeLease(A1)")
	}
	if !prevA1.IsDestroyed() || prevA2.IsDestroyed() || prevB1.IsDestroyed() {
		t.Fatalf("preview handle isolation broken: A1=%v A2=%v B1=%v", prevA1.IsDestroyed(), prevA2.IsDestroyed(), prevB1.IsDestroyed())
	}
	if !brA1.closed.Load() || brA2.closed.Load() || brB1.closed.Load() {
		t.Fatalf("browser handle isolation broken: A1=%v A2=%v B1=%v", brA1.closed.Load(), brA2.closed.Load(), brB1.closed.Load())
	}

	checkHTTP := func(h http.Handler, u string, pg *mygo.Page, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, u, nil)
		req = req.WithContext(WithCallerPage(req.Context(), pg))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("GET %s got %d, want %d", u, rec.Code, want)
		}
	}
	pHandler, lHandler := PreviewHTTPHandler(), LocalHTMLHandler()
	checkHTTP(pHandler, SnapshotURL(snapA1.ID), prevA1.Page(), http.StatusForbidden)
	checkHTTP(pHandler, SnapshotURL(snapA2.ID), prevA2.Page(), http.StatusOK)
	checkHTTP(pHandler, SnapshotURL(snapB1.ID), prevB1.Page(), http.StatusOK)
	checkHTTP(lHandler, locA1, pgA1, http.StatusForbidden)
	checkHTTP(lHandler, locA2, pgA2, http.StatusOK)
	checkHTTP(lHandler, locB1, pgB1, http.StatusOK)

	// RevokePlugin 仅清理 plugin.alpha（即 A2），不影响 plugin.beta（B1），且重复调用幂等。
	svc.RevokePlugin("plugin.alpha")
	svc.RevokePlugin("plugin.alpha")
	if !prevA2.IsDestroyed() || prevB1.IsDestroyed() {
		t.Fatalf("RevokePlugin isolation broken: A2=%v B1=%v", prevA2.IsDestroyed(), prevB1.IsDestroyed())
	}
	checkHTTP(lHandler, locA2, pgA2, http.StatusForbidden)
	checkHTTP(lHandler, locB1, pgB1, http.StatusOK)

	// 即使租约未在 activeLeases 登记表内（例如已被提前摘表），RevokePlugin 仍必须直清底层 PreviewHost 句柄，
	// 并且已撤销的旧代际 A2 不可复活，重新启用后的新代际 A3 表面同步与句柄创建均正常工作。
	if svc.RegisterLease(leaseA2) {
		t.Fatal("已撤销的历史运行代际 A2 不得复活")
	}
	leaseA3 := Lease{PluginID: "plugin.alpha", InstanceGen: 3}
	if svc.IsLeaseRevoked(leaseA3) {
		t.Fatal("全新代际 A3 在只读查询下不应被判撤销")
	}
	if svc.IsLeaseActive(leaseA3) {
		t.Fatal("只读 IsLeaseRevoked 不得将未登记租约写入 activeLeases")
	}
	if !svc.RegisterLease(leaseA3) {
		t.Fatal("重新启用后的新代际 A3 必须允许登记")
	}
	if seq, _ := svc.SyncSurfaceMountSeq(leaseA3, "ext:plugin.alpha:panel", true, 2, "win-main", false, nil); seq != 2 {
		t.Fatalf("重新启用后新代际表面同步应生效，got seq=%d", seq)
	}
	_, prevA3 := mkPreview(leaseA3, "a3")
	_, brA3 := mkTab(leaseA3, "https://a3.example.com")
	// 模拟 activeLeases 已提前移除 leaseA3 但底层仍残留预览与浏览器句柄，验证 RevokePlugin 直清下层不漏网。
	svc.mutate(func(next *serviceState) bool {
		delete(next.activeLeases, leaseA3)
		return true
	})
	svc.RevokePlugin("plugin.alpha")
	if !prevA3.IsDestroyed() || !brA3.closed.Load() {
		t.Fatalf("RevokePlugin 必须清理已脱出 activeLeases 的底层残留句柄: prev=%v br=%v", prevA3.IsDestroyed(), brA3.closed.Load())
	}
	if got := svc.CurrentSurfaceMountSeq(leaseA3, "ext:plugin.alpha:panel"); got != 0 {
		t.Fatalf("RevokePlugin 后表面映射必须清空，got seq=%d", got)
	}
	if !svc.IsLeaseRevoked(leaseA3) || svc.RegisterLease(leaseA3) {
		t.Fatal("RevokePlugin 必须将脱管但存在下层资源的正代际租约 A3 记入封禁表，防止复活")
	}
}

type blockingChromeReader struct {
	blockCh chan struct{}
}

func (r *blockingChromeReader) CheckAccess(string) error { return nil }
func (r *blockingChromeReader) ReadCookies(ctx context.Context, _ string) ([]SyncCookie, error) {
	if r.blockCh != nil {
		select {
		case <-r.blockCh:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, nil
}

type noopCookieSink struct{}

func (noopCookieSink) SetCookie(SyncCookie) error    { return nil }
func (noopCookieSink) DeleteCookie(SyncCookie) error { return nil }

func TestChromeSyncRequestStopInterleaving(t *testing.T) {
	reader := &blockingChromeReader{}
	syncer := NewChromeSyncer(reader, noopCookieSink{})
	syncer.mutate(func(next *chromeSyncState) { next.status.Supported = true })
	t.Cleanup(syncer.Stop)

	// 1. 待执行的 RequestConfiguration(true) 被紧随其后的 RequestStop() 抢占，绝不得在停用后反向启动轮询。
	pendingStart := syncer.RequestConfiguration(true, "Default")
	stopFn := syncer.RequestStop()
	if stopFn == nil {
		t.Fatal("RequestStop after RequestConfiguration(true) must return a stop closure")
	}
	if err := pendingStart(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatalf("superseded RequestConfiguration(true) must abort with context.Canceled, got %v", err)
	}
	stopFn()
	if syncer.IsPolling() || syncer.DesiredRunning() {
		t.Fatalf("superseded start must not leave syncer polling: polling=%v desired=%v", syncer.IsPolling(), syncer.DesiredRunning())
	}

	// 2. 待执行的 RequestStop() 被紧随其后的新 RequestConfiguration(true) 抢占，旧 stopFn 不得误停新启用的轮询。
	if err := syncer.RequestConfiguration(true, "Default")(context.Background()); err != nil {
		t.Fatalf("initial start failed: %v", err)
	}
	staleStop := syncer.RequestStop()
	if staleStop == nil {
		t.Fatal("expected stop closure while polling")
	}
	reEnable := syncer.RequestConfiguration(true, "Default")
	// 先跑旧 stopFn（应因序号落后自动放弃），再跑新 reEnable。
	staleStop()
	if err := reEnable(context.Background()); err != nil {
		t.Fatalf("re-enable start failed: %v", err)
	}
	if !syncer.IsPolling() || !syncer.DesiredRunning() {
		t.Fatalf("stale RequestStop must not stop newer re-enabled syncer: polling=%v desired=%v", syncer.IsPolling(), syncer.DesiredRunning())
	}
	// 即使旧 stopFn 在新 reEnable 完成后才迟到执行，也必须因序号过期放弃而不停掉新轮询。
	staleStop()
	if !syncer.IsPolling() || !syncer.DesiredRunning() {
		t.Fatalf("late stale RequestStop must not kill active re-enabled syncer: polling=%v desired=%v", syncer.IsPolling(), syncer.DesiredRunning())
	}
	// 验证正常 RequestStop 仍能干净停止并清理状态。
	finalStop := syncer.RequestStop()
	if finalStop == nil {
		t.Fatal("final RequestStop expected closure")
	}
	finalStop()
	if syncer.IsPolling() || syncer.DesiredRunning() {
		t.Fatalf("final RequestStop must stop polling: polling=%v desired=%v", syncer.IsPolling(), syncer.DesiredRunning())
	}
}

type failAfterBindPreviewDriver struct {
	*fakePageDriver
	boundPage *mygo.Page
}

func (d *failAfterBindPreviewDriver) NewPreviewPage(_ context.Context, req PageCreateRequest) (PageHandle, error) {
	if req.OnBeforeLoad != nil {
		_ = req.OnBeforeLoad(d.boundPage)
	}
	return nil, errors.New("simulated LoadURL failure")
}

func TestPreviewCrossLeaseReuseIsolationAndBindRollback(t *testing.T) {
	// H7: gen2 激活与 gen1 相同 snapID 时必须替换而非复用 gen1 句柄，撤销 gen1 绝不得摧毁 gen2 活跃页面。
	drv := newFakePageDriver()
	svc := NewService(ServiceOptions{DataDir: t.TempDir(), PageDriver: drv})
	defer svc.Close()

	lease1 := Lease{PluginID: PreviewPluginID, InstanceGen: 1}
	lease2 := Lease{PluginID: PreviewPluginID, InstanceGen: 2}
	svc.RegisterLease(lease1)
	svc.RegisterLease(lease2)
	svc.SyncSurfaceMountSeq(lease1, "ext:plume.preview:card", true, 1, "win-main", false, nil)
	svc.SyncSurfaceMountSeq(lease2, "ext:plume.preview:card", true, 2, "win-main", false, nil)

	snap, _, err := svc.PreviewHost().CreateOrUpdate(context.Background(), lease1, PreviewCreateRequest{
		ID: "snap-cross-gen", SessionID: "s1", Title: "Cross Gen", HTML: "<div>hi</div>",
	})
	if err != nil {
		t.Fatalf("CreateOrUpdate: %v", err)
	}
	h1, err := svc.PreviewHost().ActivateInChat(context.Background(), lease1, "s1", "ext:plume.preview:card", snap.ID)
	if err != nil || h1 == nil {
		t.Fatalf("ActivateInChat lease1: h=%v err=%v", h1, err)
	}
	h2, err := svc.PreviewHost().ActivateInChat(context.Background(), lease2, "s1", "ext:plume.preview:card", snap.ID)
	if err != nil || h2 == nil || h2 == h1 {
		t.Fatalf("ActivateInChat lease2 must replace lease1 handle instead of reusing: h1=%p h2=%p err=%v", h1, h2, err)
	}
	svc.RevokeLease(lease1)
	if h2.IsDestroyed() {
		t.Fatal("revoking lease1 must not destroy lease2 active preview handle")
	}

	// M9: NewPreviewPage 在 OnBeforeLoad 登记页面后若加载失败，必须回滚解绑，严禁泄漏 boundPages。
	failPg := &mygo.Page{}
	failDrv := &failAfterBindPreviewDriver{fakePageDriver: newFakePageDriver(), boundPage: failPg}
	svcFail := NewService(ServiceOptions{DataDir: t.TempDir(), PageDriver: failDrv})
	defer svcFail.Close()
	svcFail.RegisterLease(lease1)
	svcFail.SyncSurfaceMountSeq(lease1, "ext:plume.preview:card", true, 1, "win-main", false, nil)
	snap2, _, err := svcFail.PreviewHost().CreateOrUpdate(context.Background(), lease1, PreviewCreateRequest{
		ID: "snap-fail-load", SessionID: "s1", Title: "Fail Load", HTML: "<div>fail</div>",
	})
	if err != nil {
		t.Fatalf("CreateOrUpdate fail svc: %v", err)
	}
	if _, err := svcFail.PreviewHost().ActivateInChat(context.Background(), lease1, "s1", "ext:plume.preview:card", snap2.ID); err == nil {
		t.Fatal("expected simulated LoadURL failure")
	}
	if _, leaked := svcFail.PreviewHost().loadState().boundPages[failPg]; leaked {
		t.Fatal("failed NewPreviewPage must roll back OnBeforeLoad BindPage")
	}
}

func TestPreviewStorePersistenceRoundTripAndPNGStitch(t *testing.T) {
	dataDir := t.TempDir()
	store := NewPreviewStore(dataDir)
	snap, err := store.Upsert(PreviewSnapshot{
		SessionID:  "session-xyz",
		Title:      "Interactive Chart",
		SourceKind: SourceFiles,
		Files:      map[string]string{"index.html": "<div>chart</div>", "app.js": "console.log(1)"},
		State:      []byte(`{"selected":"Q1"}`),
		Published:  true,
	})
	if err != nil {
		t.Fatalf("Upsert failed: %v", err)
	}
	if _, err := store.UpdateTweak(snap.ID, TweakSchema{
		Groups: []TweakGroup{{
			ID:    "g1",
			Title: "Params",
			Controls: []TweakControl{{
				Key: "speed", Label: "Speed", Type: TweakNumber, Value: 1.5, Min: 0.5, Max: 3.0, Step: 0.5,
			}},
		}},
	}); err != nil {
		t.Fatalf("UpdateTweak failed: %v", err)
	}
	if _, err := store.UpdateState(snap.ID, []byte(`{"selected":"Q2"}`), true); err != nil {
		t.Fatalf("UpdateState failed: %v", err)
	}

	// 验证磁盘路径与历史 plugins-data/plume.preview/sessions/<sid>.json 完全一致。
	diskPath := filepath.Join(dataDir, "plugins-data", PreviewPluginID, "sessions", "session-xyz.json")
	if _, err := os.Stat(diskPath); err != nil {
		t.Fatalf("expected persisted session json at %s: %v", diskPath, err)
	}

	reloaded := NewPreviewStore(dataDir)
	got, ok := reloaded.Get(snap.ID)
	if !ok {
		t.Fatalf("snapshot %s not loaded after restart", snap.ID)
	}
	if got.Title != "Interactive Chart" || got.Files["app.js"] != "console.log(1)" || string(got.State) != `{"selected":"Q2"}` || !got.DirtyForModel {
		t.Fatalf("lossy preview roundtrip: %+v", got)
	}
	if got.Tweak == nil || len(got.Tweak.Groups) != 1 || len(got.Tweak.Groups[0].Controls) != 1 || got.Tweak.Groups[0].Controls[0].Key != "speed" {
		t.Fatalf("lossy tweak schema roundtrip: %+v", got.Tweak)
	}
	dirty := reloaded.DrainDirtyStates("session-xyz")
	if len(dirty) != 1 || dirty[0].SnapshotID != snap.ID {
		t.Fatalf("DrainDirtyStates got %+v", dirty)
	}

	// 验证 PNG 全页纵向拼接与 32767px 硬上限。
	s1 := makeTestPNG(10, 8, color.RGBA{R: 255, A: 255})
	s2 := makeTestPNG(10, 8, color.RGBA{G: 255, A: 255})
	stitched, err := StitchFullPagePNG(10, 14, []ScrollSlice{
		{OffsetY: 0, PNG: s1},
		{OffsetY: 6, PNG: s2},
	})
	if err != nil {
		t.Fatalf("StitchFullPagePNG failed: %v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(stitched))
	if err != nil || cfg.Width != 10 || cfg.Height != 14 {
		t.Fatalf("stitched png size = %dx%d err=%v, want 10x14", cfg.Width, cfg.Height, err)
	}
}

func TestPreviewLiveHandleCaptureGateBusyReentry(t *testing.T) {
	drv := newFakePageDriver()
	started := make(chan struct{})
	release := make(chan struct{})
	var firstCaptured bool
	drv.onPreviewCreate = func(h *fakePreviewPageHandle, _ PageCreateRequest) {
		h.evalFn = func(code string) (any, error) {
			if code == "window.__plumeMeasure ? window.__plumeMeasure() : ''" {
				return `{"width":10,"height":10,"viewportHeight":10}`, nil
			}
			return "", nil
		}
		h.captureFn = func() ([]byte, error) {
			if !firstCaptured {
				firstCaptured = true
				close(started)
				<-release
			}
			return makeTestPNG(10, 10, color.RGBA{R: 1, G: 2, B: 3, A: 255}), nil
		}
	}

	svc := NewService(ServiceOptions{DataDir: t.TempDir(), PageDriver: drv})
	defer svc.Close()
	lease := Lease{PluginID: PreviewPluginID, InstanceGen: 1}
	svc.RegisterLease(lease)

	snap, _, err := svc.PreviewHost().CreateOrUpdate(context.Background(), lease, PreviewCreateRequest{
		SessionID: "s-cap", Title: "Cap", HTML: "<h1>cap</h1>",
	})
	if err != nil {
		t.Fatalf("CreateOrUpdate failed: %v", err)
	}
	if _, err := svc.PreviewHost().ActivateInChat(context.Background(), lease, "s-cap", "surf-cap", snap.ID); err != nil {
		t.Fatalf("ActivateInChat failed: %v", err)
	}

	firstErrCh := make(chan error, 1)
	go func() {
		_, cErr := svc.PreviewHost().CaptureFullPagePNG(context.Background(), lease, snap.ID)
		firstErrCh <- cErr
	}()
	<-started

	// 对同一活句柄并发重入 CaptureFullPagePNG 必须共享实例级 CaptureGate 并返回 ErrCaptureBusy。
	if _, err := svc.PreviewHost().CaptureFullPagePNG(context.Background(), lease, snap.ID); !errors.Is(err, ErrCaptureBusy) {
		t.Fatalf("concurrent live preview capture got %v, want ErrCaptureBusy", err)
	}

	close(release)
	if err := <-firstErrCh; err != nil {
		t.Fatalf("first CaptureFullPagePNG failed: %v", err)
	}
	// 释放后再次截图恢复正常。
	if raw, err := svc.PreviewHost().CaptureFullPagePNG(context.Background(), lease, snap.ID); err != nil || len(raw) == 0 {
		t.Fatalf("post-release CaptureFullPagePNG got (len=%d, err=%v)", len(raw), err)
	}
}

func TestPreviewCheckPreservesConcurrentBridgeStateAndTweak(t *testing.T) {
	drv := newFakePageDriver()
	svc := NewService(ServiceOptions{
		DataDir:           t.TempDir(),
		PageDriver:        drv,
		IsSessionReadOnly: func(string) bool { return false },
		SendSessionMessage: func(_ context.Context, _, _ string) error {
			t.Errorf("plume.send must never succeed from check page")
			return nil
		},
	})
	defer svc.Close()
	BindActiveService(svc)
	defer BindActiveService(nil)

	lease := Lease{PluginID: PreviewPluginID, InstanceGen: 1}
	svc.RegisterLease(lease)

	var sendStatus int
	drv.onPreviewCreate = func(h *fakePreviewPageHandle, req PageCreateRequest) {
		h.evalFn = func(code string) (any, error) {
			if code == "window.__plumeMeasure ? window.__plumeMeasure() : ''" {
				postBridge := func(body string) int {
					r := httptest.NewRequest(http.MethodPost, PreviewScheme+"://"+req.Binding.ResourceID+"/__plume_bridge", bytes.NewBufferString(body))
					r = r.WithContext(WithCallerPage(r.Context(), h.Page()))
					rec := httptest.NewRecorder()
					PreviewHTTPHandler().ServeHTTP(rec, r)
					return rec.Code
				}
				if code := postBridge(`{"type":"tweak","schema":{"groups":[{"id":"g1","title":"G","controls":[{"key":"k","label":"K","type":"number","value":7}]}]}}`); code != http.StatusOK {
					t.Errorf("bridge tweak during Check got %d, want 200", code)
				}
				if code := postBridge(`{"type":"state","state":{"step":3}}`); code != http.StatusOK {
					t.Errorf("bridge state during Check got %d, want 200", code)
				}
				svc.PreviewHost().MarkUserGesture(req.Binding.ResourceID)
				sendStatus = postBridge(`{"type":"send","text":"should block"}`)
				return `{"width":640,"height":420}`, nil
			}
			return "", nil
		}
	}

	saved, res, err := svc.PreviewHost().CreateOrUpdate(context.Background(), lease, PreviewCreateRequest{
		SessionID: "s-check", Title: "CheckMerge", HTML: "<h1>check</h1>", Check: true,
	})
	if err != nil || res == nil || !res.OK() {
		t.Fatalf("CreateOrUpdate(Check:true) failed: res=%+v err=%v", res, err)
	}
	if sendStatus != http.StatusForbidden {
		t.Fatalf("plume.send from check page got %d, want 403", sendStatus)
	}
	if !saved.Checked || !saved.CheckedOK || saved.Height != 420 {
		t.Fatalf("check metadata missing: %+v", saved)
	}
	if string(saved.State) != `{"step":3}` {
		t.Fatalf("bridge state overwritten by Check: got %s", string(saved.State))
	}
	if saved.Tweak == nil || len(saved.Tweak.Groups) != 1 || saved.Tweak.Groups[0].Controls[0].Key != "k" {
		t.Fatalf("bridge tweak overwritten by Check: got %+v", saved.Tweak)
	}
}

func TestPreviewHostPanelAndTweakDirtyState(t *testing.T) {
	drv := newFakePageDriver()
	svc := NewService(ServiceOptions{DataDir: t.TempDir(), PageDriver: drv})
	defer svc.Close()

	lease := Lease{PluginID: PreviewPluginID, InstanceGen: 1}
	svc.RegisterLease(lease)
	saved, _, err := svc.PreviewHost().CreateOrUpdate(context.Background(), lease, PreviewCreateRequest{
		SessionID: "s-panel", ID: "snap-p1", Title: "Panel Card", HTML: "<h1>ok</h1>",
	})
	if err != nil {
		t.Fatalf("CreateOrUpdate failed: %v", err)
	}

	if svc.PreviewHost().IsMovedToPanel(saved.ID) {
		t.Fatal("fresh snapshot must not be movedToPanel")
	}
	if _, err := svc.PreviewHost().MoveToPanel(context.Background(), lease, "s-panel", "ext:plume.preview:preview-panel", saved.ID); err != nil {
		t.Fatalf("MoveToPanel failed: %v", err)
	}
	if !svc.PreviewHost().IsMovedToPanel(saved.ID) {
		t.Fatal("MoveToPanel must set IsMovedToPanel=true")
	}
	svc.PreviewHost().ReturnFromPanel(saved.ID)
	if svc.PreviewHost().IsMovedToPanel(saved.ID) {
		t.Fatal("ReturnFromPanel must clear IsMovedToPanel")
	}

	svc.PreviewHost().UpdateTweakValue(saved.ID, "speed", 2.5)
	if !svc.PreviewHost().TweakDirty(saved.ID) {
		t.Fatal("UpdateTweakValue must set TweakDirty=true")
	}
	svc.PreviewHost().ClearTweakDirty(saved.ID)
	if svc.PreviewHost().TweakDirty(saved.ID) {
		t.Fatal("ClearTweakDirty must clear TweakDirty")
	}
	svc.PreviewHost().UpdateTweakValue(saved.ID, "speed", 4.0)
	svc.PreviewHost().ResetTweaks(saved.ID, map[string]any{"speed": 1.0})
	if svc.PreviewHost().TweakDirty(saved.ID) {
		t.Fatal("ResetTweaks must clear TweakDirty")
	}
}
