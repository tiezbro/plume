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

	// RevokePlugin 仅清理 plugin.alpha（即 A2），不影响 plugin.beta（B1）。
	svc.RevokePlugin("plugin.alpha")
	if !prevA2.IsDestroyed() || prevB1.IsDestroyed() {
		t.Fatalf("RevokePlugin isolation broken: A2=%v B1=%v", prevA2.IsDestroyed(), prevB1.IsDestroyed())
	}
	checkHTTP(lHandler, locA2, pgA2, http.StatusForbidden)
	checkHTTP(lHandler, locB1, pgB1, http.StatusOK)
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
