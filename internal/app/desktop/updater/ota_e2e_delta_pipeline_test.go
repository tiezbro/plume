// ota_e2e_delta_pipeline_test.go 端到端实测真实二进制差分更新全链路：
// 确定性 .tar.zst + .patch 生成 → Ed25519 签名清单 → HTTP Range 206 流式进度与 Pause/Resume 真断点续传
// → 损坏补丁自动零感降级全量包 → 网络 500 故障进入 UpdateError 并一键重试恢复 → Install(Relaunch=false) + OnRelaunch + 双通道路由。
package updater

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"plume/internal/app/state"
	"plume/internal/infra/platform/ota"
)

func seedRealisticAppTree(t *testing.T, root string, version string, patchByte byte, includeObsolete bool) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, "assets"), 0o755); err != nil {
		t.Fatalf("mkdir assets: %v", err)
	}
	// 构造 320KB 模拟主程序二进制（保持大部分字节稳定，仅局部变化），使真实二进制差分实现高压缩率。
	mainBin := make([]byte, 320*1024)
	for i := range mainBin {
		mainBin[i] = byte((i*31 + i/257) & 0xff)
	}
	copy(mainBin[1024:1024+len(version)], version)
	for i := 8192; i < 12288; i++ {
		mainBin[i] ^= patchByte
	}
	if err := os.WriteFile(filepath.Join(root, "Plume"), mainBin, 0o755); err != nil {
		t.Fatalf("write Plume: %v", err)
	}
	// 构造 64KB 辅助 CLI 二进制。
	helperBin := bytes.Repeat([]byte("PLUME-CLI-HELPER-"), 4096)
	helperBin[64] = patchByte
	if err := os.WriteFile(filepath.Join(root, "plume-plugin"), helperBin, 0o755); err != nil {
		t.Fatalf("write plume-plugin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "assets", "theme.txt"), []byte("theme-"+version), 0o644); err != nil {
		t.Fatalf("write theme.txt: %v", err)
	}
	manifestLines := []string{"Plume", "plume-plugin", "assets"}
	if includeObsolete {
		if err := os.WriteFile(filepath.Join(root, "obsolete.dat"), []byte("old-junk"), 0o644); err != nil {
			t.Fatalf("write obsolete.dat: %v", err)
		}
		manifestLines = append(manifestLines, "obsolete.dat")
	} else {
		if err := os.WriteFile(filepath.Join(root, "new_feature.txt"), []byte("v"+version), 0o644); err != nil {
			t.Fatalf("write new_feature.txt: %v", err)
		}
		manifestLines = append(manifestLines, "new_feature.txt")
	}
	if err := os.WriteFile(filepath.Join(root, ".mygo-files"), []byte(strings.Join(manifestLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write .mygo-files: %v", err)
	}
}

func waitUpdaterCond(t *testing.T, mu *sync.Mutex, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.After(timeout)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		mu.Lock()
		ok := cond()
		mu.Unlock()
		if ok {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("等待 %s 超时（%v）", desc, timeout)
		case <-ticker.C:
		}
	}
}

func TestOTADeltaPipelineEndToEndResumeFallbackRetryAndRelaunch(t *testing.T) {
	pub, priv, _, _, err := ota.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}

	tmp := t.TempDir()
	v030Dir := filepath.Join(tmp, "app-v0.3.0")
	v031Dir := filepath.Join(tmp, "app-v0.3.1")
	distDir := filepath.Join(tmp, "dist")
	seedRealisticAppTree(t, v030Dir, "0.3.0", 0x11, true)
	seedRealisticAppTree(t, v031Dir, "0.3.1", 0x5A, false)

	// 启动可控 HTTP 测试源：支持 Range 206 真断点续传、首次补丁中段停顿、补丁篡改与 500 故障注入。
	var (
		corruptPatch  atomic.Bool
		failAllAssets atomic.Bool
		pauseFirstHit atomic.Bool
		rangeSeen     atomic.Bool
		patchHits     atomic.Int32
		fullHits      atomic.Int32
		betaHits      atomic.Int32
		firstChunkCh  = make(chan struct{}, 4)
		releasePause  = make(chan struct{})
		releaseOnce   sync.Once
	)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		relPath := strings.TrimPrefix(r.URL.Path, "/")
		if strings.HasPrefix(relPath, "beta/") {
			betaHits.Add(1)
			relPath = strings.TrimPrefix(relPath, "beta/")
		}
		filePath := filepath.Join(distDir, filepath.Base(relPath))
		data, rerr := os.ReadFile(filePath)
		if rerr != nil {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(relPath, ".patch") || strings.HasSuffix(relPath, ".tar.zst") {
			if failAllAssets.Load() {
				http.Error(w, "simulated transient network error", http.StatusInternalServerError)
				return
			}
		}
		if strings.HasSuffix(relPath, ".patch") {
			hit := patchHits.Add(1)
			if corruptPatch.Load() {
				corrupted := append([]byte(nil), data...)
				if len(corrupted) > 16 {
					corrupted[len(corrupted)/2] ^= 0xFF
				}
				data = corrupted
			}
			// 首次下载补丁时先流式写出前一半字节并通知主测试触发 Pause，以真实验证 .part 留盘与 206 续传。
			if pauseFirstHit.Load() && hit == 1 && r.Header.Get("Range") == "" {
				w.Header().Set("Content-Length", strconv.Itoa(len(data)))
				w.Header().Set("Accept-Ranges", "bytes")
				w.WriteHeader(http.StatusOK)
				half := max(1024, len(data)/2)
				if half >= len(data) {
					half = len(data) / 2
				}
				_, _ = w.Write(data[:half])
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				select {
				case firstChunkCh <- struct{}{}:
				default:
				}
				select {
				case <-r.Context().Done():
					return
				case <-releasePause:
				}
				_, _ = w.Write(data[half:])
				return
			}
		}
		if strings.HasSuffix(relPath, ".tar.zst") {
			fullHits.Add(1)
		}
		if rng := r.Header.Get("Range"); strings.HasPrefix(rng, "bytes=") {
			rangeSeen.Store(true)
			spec := strings.TrimPrefix(rng, "bytes=")
			startStr, _, _ := strings.Cut(spec, "-")
			start, perr := strconv.Atoi(startStr)
			if perr == nil && start >= 0 && start < len(data) {
				chunk := data[start:]
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("Content-Range", "bytes "+strconv.Itoa(start)+"-"+strconv.Itoa(len(data)-1)+"/"+strconv.Itoa(len(data)))
				w.Header().Set("Content-Length", strconv.Itoa(len(chunk)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(chunk)
				return
			}
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}))
	defer func() {
		releaseOnce.Do(func() { close(releasePause) })
		srv.Close()
	}()

	const bilingualNotes = "## 中文\n- 彻底修复嵌入式审批卡高度跳动\n- 全平台增量更新端到端验签上线\n\n## English\n- Fixed embedded approval card layout oscillation\n- Shipped signed delta OTA pipeline"
	out, err := ota.BuildReleaseArtifacts(ota.ReleaseBuildOptions{
		Version:      "0.3.1",
		Channel:      ota.ChannelStable,
		Platform:     runtime.GOOS,
		Arch:         runtime.GOARCH,
		ReleaseNotes: bilingualNotes,
		SourcePath:   v031Dir,
		OutputDir:    distDir,
		BaseURL:      srv.URL,
		PrivateKey:   priv,
		Previous: []ota.PreviousBaseline{
			{Version: "0.3.0", Path: v030Dir},
		},
	})
	if err != nil {
		t.Fatalf("BuildReleaseArtifacts: %v", err)
	}
	if len(out.PatchPaths) != 1 || len(out.Manifest.Patches) != 1 {
		t.Fatalf("应生成 1 份真实二进制差分补丁，got patches=%d", len(out.Manifest.Patches))
	}
	if err := ota.VerifyManifest(&out.Manifest, pub); err != nil {
		t.Fatalf("VerifyManifest 失败: %v", err)
	}
	savedPct := float64(out.FullArchiveSize-out.Manifest.Patches[0].PatchSize) * 100 / float64(out.FullArchiveSize)
	if savedPct <= 40 {
		t.Fatalf("真实二进制差分压缩率偏低：full=%d patch=%d saved=%.1f%%",
			out.FullArchiveSize, out.Manifest.Patches[0].PatchSize, savedPct)
	}

	manifestName := ota.ManifestFileName(runtime.GOOS, runtime.GOARCH)
	newTestApp := func(workSub string, inst ota.Installer, onRelaunch func()) (*state.App, *sync.Mutex) {
		var mu sync.Mutex
		app := &state.App{
			Prefs: state.DefaultPreferences(),
			RT: state.NewRuntime(state.RuntimeOptions{
				Dispatch: func(fn func()) {
					mu.Lock()
					defer mu.Unlock()
					fn()
				},
			}),
		}
		t.Cleanup(func() { app.RT.Close(2*time.Second, nil, nil) })
		app.Host.Updater = NewOTAUpdaterAdapter(OTAUpdaterConfig{
			CurrentVersion: "0.3.0",
			CurrentAppPath: v030Dir,
			FeedURL:        srv.URL + "/" + manifestName,
			PublicKey:      pub,
			Channel:        string(ota.ChannelStable),
			WorkDir:        filepath.Join(tmp, workSub),
			HTTPClient:     srv.Client(),
			Installer:      inst,
			OnRelaunch:     onRelaunch,
			ChannelFeedURL: func(ch string) string {
				if ota.NormalizeChannel(ch) == ota.ChannelBeta {
					return srv.URL + "/beta/" + manifestName
				}
				return srv.URL + "/" + manifestName
			},
		})
		return app, &mu
	}

	// 场景 1：完整真二进制差分 + 流式字节进度 + Pause/Resume 206 断点续传 + 真实解包替换校验 + OnRelaunch 顺序安全。
	pauseFirstHit.Store(true)
	extractedTarget := filepath.Join(tmp, "applied-v0.3.1")
	var gotInstallRelaunch atomic.Bool
	var installCount atomic.Int32
	var relaunchCount atomic.Int32
	verifyInstaller := &recordingInstaller{
		onInstall: func(req ota.InstallRequest) error {
			installCount.Add(1)
			gotInstallRelaunch.Store(req.Relaunch)
			if _, err := ota.ExtractPackage(req.PackagePath, req.PackageFormat, extractedTarget); err != nil {
				return err
			}
			return nil
		},
	}
	app1, mu1 := newTestApp("work-delta", verifyInstaller, func() { relaunchCount.Add(1) })
	CheckForUpdates(app1, true)
	waitUpdaterCond(t, mu1, 5*time.Second, "场景 1 检查更新发现 v0.3.1", func() bool {
		return app1.HostRuntime.Upd.Status == state.UpdateAvailable
	})
	mu1.Lock()
	if app1.HostRuntime.Upd.Version != "0.3.1" || !app1.HostRuntime.Upd.IsDelta || app1.HostRuntime.Upd.SavedPercent < 40 {
		t.Fatalf("场景 1 检查结果异常：ver=%q isDelta=%v saved=%.1f%%",
			app1.HostRuntime.Upd.Version, app1.HostRuntime.Upd.IsDelta, app1.HostRuntime.Upd.SavedPercent)
	}
	InstallPendingUpdate(app1)
	mu1.Unlock()

	select {
	case <-firstChunkCh:
	case <-time.After(5 * time.Second):
		t.Fatal("等待首段补丁字节发送超时")
	}
	waitUpdaterCond(t, mu1, 5*time.Second, "场景 1 收到首段进度字节", func() bool {
		return app1.HostRuntime.Upd.Status == state.UpdateDownloading && app1.HostRuntime.Upd.Downloaded > 0
	})
	mu1.Lock()
	dlBeforePause := app1.HostRuntime.Upd.Downloaded
	PausePendingUpdate(app1)
	mu1.Unlock()
	waitUpdaterCond(t, mu1, 5*time.Second, "场景 1 暂停结算", func() bool {
		return app1.HostRuntime.Upd.Status == state.UpdatePaused && app1.HostRuntime.Upd.Cancel == nil
	})
	mu1.Lock()
	if app1.HostRuntime.Upd.Downloaded < dlBeforePause || app1.HostRuntime.Upd.ErrText != "" {
		t.Fatalf("暂停后应保留进度且零错误：dl=%d before=%d err=%q",
			app1.HostRuntime.Upd.Downloaded, dlBeforePause, app1.HostRuntime.Upd.ErrText)
	}
	ResumePendingUpdate(app1)
	mu1.Unlock()

	waitUpdaterCond(t, mu1, 10*time.Second, "场景 1 断点续传合成完成进入 UpdateReady", func() bool {
		return app1.HostRuntime.Upd.Status == state.UpdateReady
	})
	if !rangeSeen.Load() {
		t.Fatal("场景 1 Resume 续传必须携带真实 HTTP Range 请求头执行 206 断点续传")
	}
	if fullHits.Load() != 0 {
		t.Fatalf("场景 1 真差分路径不应回退拉取全量包，fullHits=%d", fullHits.Load())
	}

	mu1.Lock()
	RelaunchForUpdate(app1)
	if !IsRelaunchConfirmOpen(app1) || installCount.Load() != 0 {
		mu1.Unlock()
		t.Fatalf("RelaunchForUpdate 必须先打开二次确认弹窗而不直接安装：confirm=%v installs=%d", IsRelaunchConfirmOpen(app1), installCount.Load())
	}
	ConfirmRelaunchForUpdate(app1)
	mu1.Unlock()
	waitUpdaterCond(t, mu1, 5*time.Second, "场景 1 复验安装与 OnRelaunch 完成", func() bool {
		return installCount.Load() == 1 && relaunchCount.Load() == 1
	})
	if gotInstallRelaunch.Load() {
		t.Fatal("配置 OnRelaunch 时 Installer.Install 必须以 Relaunch=false 执行防单实例锁竞态")
	}
	// 验证合成包内容与 v0.3.1 逐字节一致，且废弃旧文件 obsolete.dat 不复存在。
	gotNewFeat, err := os.ReadFile(filepath.Join(extractedTarget, "new_feature.txt"))
	if err != nil || string(gotNewFeat) != "v0.3.1" {
		t.Fatalf("差分合成还原产物缺失新文件 new_feature.txt：data=%q err=%v", string(gotNewFeat), err)
	}
	if _, err := os.Stat(filepath.Join(extractedTarget, "obsolete.dat")); !os.IsNotExist(err) {
		t.Fatalf("差分合成还原产物不应保留废弃旧文件 obsolete.dat：err=%v", err)
	}
	wantBin, _ := os.ReadFile(filepath.Join(v031Dir, "Plume"))
	gotBin, err := os.ReadFile(filepath.Join(extractedTarget, "Plume"))
	if err != nil || !bytes.Equal(wantBin, gotBin) {
		t.Fatalf("差分合成还原的主二进制与 v0.3.1 不一致：err=%v len=%d/%d", err, len(gotBin), len(wantBin))
	}

	// 场景 2：损坏差分补丁 → 自动清理残片并无缝降级拉取全量包完成升级。
	pauseFirstHit.Store(false)
	corruptPatch.Store(true)
	fullHits.Store(0)
	app2, mu2 := newTestApp("work-fallback", &recordingInstaller{}, func() {})
	CheckForUpdates(app2, true)
	waitUpdaterCond(t, mu2, 5*time.Second, "场景 2 发现新版本", func() bool {
		return app2.HostRuntime.Upd.Status == state.UpdateAvailable
	})
	mu2.Lock()
	InstallPendingUpdate(app2)
	mu2.Unlock()
	waitUpdaterCond(t, mu2, 10*time.Second, "场景 2 损坏补丁自动降级全量包至 UpdateReady", func() bool {
		return app2.HostRuntime.Upd.Status == state.UpdateReady
	})
	mu2.Lock()
	if !app2.HostRuntime.Upd.FallbackUsed || fullHits.Load() < 1 {
		t.Fatalf("损坏补丁必须自动触发全量降级：fallback=%v fullHits=%d", app2.HostRuntime.Upd.FallbackUsed, fullHits.Load())
	}
	mu2.Unlock()

	// 场景 3：下载阶段遇网络 500 故障 → 进入 UpdateError（顶栏胶囊保持可见）→ 点击重试恢复至 UpdateReady。
	corruptPatch.Store(false)
	failAllAssets.Store(true)
	app3, mu3 := newTestApp("work-retry", &recordingInstaller{}, func() {})
	CheckForUpdates(app3, true)
	waitUpdaterCond(t, mu3, 5*time.Second, "场景 3 发现新版本", func() bool {
		return app3.HostRuntime.Upd.Status == state.UpdateAvailable
	})
	mu3.Lock()
	InstallPendingUpdate(app3)
	mu3.Unlock()
	waitUpdaterCond(t, mu3, 5*time.Second, "场景 3 下载失败进入 UpdateError", func() bool {
		return app3.HostRuntime.Upd.Status == state.UpdateError && app3.HostRuntime.Upd.ErrText != ""
	})
	mu3.Lock()
	if !newView(app3, nil).hasHeaderUpdatePill() {
		t.Fatal("已发现新版本下载失败进入 UpdateError 时，顶栏胶囊必须保持可见供用户查看错误与重试")
	}
	failAllAssets.Store(false)
	InstallPendingUpdate(app3)
	mu3.Unlock()
	waitUpdaterCond(t, mu3, 10*time.Second, "场景 3 重试后恢复完成进入 UpdateReady", func() bool {
		return app3.HostRuntime.Upd.Status == state.UpdateReady && app3.HostRuntime.Upd.ErrText == ""
	})

	// 场景 4：beta 渠道切换路由正确性（切 beta 自动拉取 /beta/ 清单并在轻量增量补丁命中时静默预下载至 UpdateReady）+ 同版本防降级不误报。
	mu3.Lock()
	SetUpdateChannel(app3, "beta")
	mu3.Unlock()
	waitUpdaterCond(t, mu3, 8*time.Second, "场景 4 切 beta 渠道重新拉取 /beta/ 清单并静默预下载完成", func() bool {
		return betaHits.Load() >= 1 &&
			(app3.HostRuntime.Upd.Status == state.UpdateAvailable ||
				(app3.HostRuntime.Upd.Status == state.UpdateReady && app3.HostRuntime.Upd.PreDownloaded))
	})

	// 同版本 0.3.1 检查 0.3.1 不应误报可用更新。
	sameVerAdapter := NewOTAUpdaterAdapter(OTAUpdaterConfig{
		CurrentVersion: "0.3.1",
		CurrentAppPath: v031Dir,
		FeedURL:        srv.URL + "/" + manifestName,
		PublicKey:      pub,
		Channel:        string(ota.ChannelStable),
		WorkDir:        filepath.Join(tmp, "work-same-ver"),
		HTTPClient:     srv.Client(),
	})
	rel, err := sameVerAdapter.Check(context.Background())
	if err != nil || rel != nil {
		t.Fatalf("已是最新版本 v0.3.1 时不应误报更新：rel=%v err=%v", rel, err)
	}
}
