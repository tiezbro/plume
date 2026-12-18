// ota_integration_test.go 端到端验证 L3 更新器与 L0 ota.Engine 桥接、更新弹窗交互、
// 增量体积对比、真断点续传暂停/继续、差分损坏回退全量、后台预下载一键重启、退出刷盘与中英文零重建热切。
package updater

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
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

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/infra/platform/ota"
	"plume/internal/ui/tokens/theme"
)

type recordingOTAInstaller struct {
	mu          sync.Mutex
	installReqs []ota.InstallRequest
	cleanedDirs []string
	installDone chan ota.InstallRequest
}

func (r *recordingOTAInstaller) Install(_ context.Context, req ota.InstallRequest) error {
	r.mu.Lock()
	r.installReqs = append(r.installReqs, req)
	r.mu.Unlock()
	if r.installDone != nil {
		select {
		case r.installDone <- req:
		default:
		}
	}
	return nil
}

func (r *recordingOTAInstaller) CleanupPendingOldFiles(targetPath string) error {
	r.mu.Lock()
	r.cleanedDirs = append(r.cleanedDirs, targetPath)
	r.mu.Unlock()
	return ota.CleanupPendingOldFilesInDir(targetPath)
}

func (r *recordingOTAInstaller) InstallCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.installReqs)
}

type otaTestFixture struct {
	v1Dir       string
	v2Dir       string
	workDir     string
	pubKey      ed25519.PublicKey
	manifestURL string
	srv         *httptest.Server
	installer   *recordingOTAInstaller
	quitCount   atomic.Int32

	corruptPatch atomic.Bool
	pauseOnce    atomic.Bool
	holdFirstReq atomic.Bool
	firstSentCh  chan struct{}
	rangeHeaders []string
	mu           sync.Mutex
}

func deterministicRandomBytes(seed uint64, size int) []byte {
	out := make([]byte, size)
	x := seed
	for i := range out {
		x = x*6364136223846793005 + 1442695040888963407
		out[i] = byte(x >> 56)
	}
	return out
}

func newOTATestFixture(t *testing.T, notes string) *otaTestFixture {
	t.Helper()
	root := t.TempDir()
	v1Dir := filepath.Join(root, "app-v1")
	v2Dir := filepath.Join(root, "app-v2")
	pubDir := filepath.Join(root, "public")
	workDir := filepath.Join(root, "work")
	for _, d := range []string{v1Dir, v2Dir, pubDir, workDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 1 MiB 稳定大载荷（不可压缩）+ 180 KiB 变化载荷，确保全量包 ~1.2 MB、增量补丁 ~180 KB（节省 >80%）且足够支持流式断点暂停。
	sharedBlob := deterministicRandomBytes(0x1029384756, 1<<20)
	v1Delta := deterministicRandomBytes(0xabcdef0011, 180<<10)
	v2Delta := deterministicRandomBytes(0x9988776655, 180<<10)
	if err := os.WriteFile(filepath.Join(v1Dir, "core.bin"), sharedBlob, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v1Dir, "module.bin"), v1Delta, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v2Dir, "core.bin"), sharedBlob, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v2Dir, "module.bin"), v2Delta, 0o644); err != nil {
		t.Fatal(err)
	}

	pub, priv, _, _, err := ota.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}

	fx := &otaTestFixture{
		v1Dir:       v1Dir,
		v2Dir:       v2Dir,
		workDir:     workDir,
		pubKey:      pub,
		installer:   &recordingOTAInstaller{installDone: make(chan ota.InstallRequest, 4)},
		firstSentCh: make(chan struct{}, 2),
	}

	const etag = `"plume-ota-test-etag"`
	fx.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.URL.Path)
		raw, rerr := os.ReadFile(filepath.Join(pubDir, name))
		if rerr != nil {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(name, ".patch") && fx.corruptPatch.Load() {
			raw = append([]byte(nil), raw...)
			if len(raw) > 16 {
				raw[16] ^= 0xff
			}
		}

		rng := r.Header.Get("Range")
		if strings.HasSuffix(name, ".patch") || strings.HasSuffix(name, ".tar.zst") {
			fx.mu.Lock()
			fx.rangeHeaders = append(fx.rangeHeaders, rng)
			fx.mu.Unlock()
		}

		start := 0
		if strings.HasPrefix(rng, "bytes=") {
			sPart, _, _ := strings.Cut(strings.TrimPrefix(rng, "bytes="), "-")
			if n, perr := strconv.Atoi(sPart); perr == nil && n > 0 && n < len(raw) {
				start = n
			}
		}

		w.Header().Set("ETag", etag)
		w.Header().Set("Accept-Ranges", "bytes")
		if start > 0 {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(raw)-1, len(raw)))
			w.Header().Set("Content-Length", strconv.Itoa(len(raw)-start))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
			w.WriteHeader(http.StatusOK)
		}

		chunk := raw[start:]
		if strings.HasSuffix(name, ".patch") && start == 0 && fx.holdFirstReq.Load() && fx.pauseOnce.CompareAndSwap(false, true) {
			half := min(len(chunk)/2, 80<<10)
			if half > 0 {
				_, _ = w.Write(chunk[:half])
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
			}
			select {
			case fx.firstSentCh <- struct{}{}:
			default:
			}
			// 阻塞等待客户端取消（暂停或优雅关停），确保 .part/.meta 精确刷盘。
			<-r.Context().Done()
			return
		}
		_, _ = w.Write(chunk)
	}))
	t.Cleanup(fx.srv.Close)

	if _, err := ota.BuildReleaseArtifacts(ota.ReleaseBuildOptions{
		Version:      "0.2.0",
		Channel:      ota.ChannelStable,
		Platform:     runtime.GOOS,
		Arch:         runtime.GOARCH,
		ReleaseNotes: notes,
		SourcePath:   v2Dir,
		OutputDir:    pubDir,
		BaseURL:      fx.srv.URL,
		PrivateKey:   priv,
		Previous: []ota.PreviousBaseline{
			{Version: "0.1.0", Path: v1Dir},
		},
	}); err != nil {
		t.Fatalf("BuildReleaseArtifacts failed: %v", err)
	}
	fx.manifestURL = fx.srv.URL + "/" + ota.ManifestFileName(runtime.GOOS, runtime.GOARCH)
	return fx
}

func (fx *otaTestFixture) newAdapter(workDir string) *OTAUpdaterAdapter {
	return NewOTAUpdaterAdapter(OTAUpdaterConfig{
		CurrentVersion: "0.1.0",
		CurrentAppPath: fx.v1Dir,
		FeedURL:        fx.manifestURL,
		PublicKey:      fx.pubKey,
		Channel:        state.UpdateChannelStable,
		WorkDir:        workDir,
		HTTPClient:     fx.srv.Client(),
		Installer:      fx.installer,
		OnQuit:         func() { fx.quitCount.Add(1) },
	})
}

func (fx *otaTestFixture) rangeRequests() []string {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	return append([]string(nil), fx.rangeHeaders...)
}

func newTestUpdaterApp(t *testing.T, adapter state.AppUpdater) (*state.App, func()) {
	t.Helper()
	var mu sync.Mutex
	var queue []func()
	app := &state.App{
		DataDir: t.TempDir(),
		Prefs:   state.DefaultPreferences(),
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) {
				mu.Lock()
				queue = append(queue, fn)
				mu.Unlock()
			},
		}),
	}
	app.Host.Updater = adapter
	t.Cleanup(func() {
		ShutdownAndFlush(app, time.Second)
		app.RT.Close(time.Second, nil, nil)
	})
	flush := func() {
		for {
			mu.Lock()
			if len(queue) == 0 {
				mu.Unlock()
				return
			}
			batch := queue
			queue = nil
			mu.Unlock()
			for _, fn := range batch {
				fn()
			}
		}
	}
	return app, flush
}

func TestOTADialogDeltaSavingsPauseResumeAndLocaleZeroRebuild(t *testing.T) {
	fx := newOTATestFixture(t, "<!-- lang:zh-Hans -->\n- 新增二进制差分增量更新\n<!-- lang:en -->\n- Added binary delta updates")
	fx.holdFirstReq.Store(true)

	app, flush := newTestUpdaterApp(t, fx.newAdapter(fx.workDir))

	// 1. 手动检查更新，发现真实增量补丁并计算体积节省。
	CheckForUpdates(app, true)
	waitUntil(t, func() bool {
		flush()
		return app.HostRuntime.Upd.Status == state.UpdateAvailable
	})
	if !app.HostRuntime.Upd.IsDelta || app.HostRuntime.Upd.DeltaSize <= 0 || app.HostRuntime.Upd.FullSize <= app.HostRuntime.Upd.DeltaSize {
		t.Fatalf("应命中增量更新元数据，实际=%+v", app.HostRuntime.Upd)
	}
	wantDeltaStr := state.FormatByteSize(app.HostRuntime.Upd.DeltaSize)
	wantFullStr := state.FormatByteSize(app.HostRuntime.Upd.FullSize)
	wantPctStr := fmt.Sprintf("%d%%", state.FormatSavedPercent(app.HostRuntime.Upd.SavedPercent))

	OpenUpdateDialog(app)
	defer CloseUpdateDialog(app)
	flush()

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	rootBuilds := 0
	tester := ui.NewTester(func() {
		rootBuilds++
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildUpdateDialog(app, nil)
	}, 960, 720)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	// 校验中文态展示增量徽标、增量大小、全量大小与节省百分比。
	zhAll := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{"发现新版本 v0.2.0", "增量更新", wantDeltaStr, wantFullStr, wantPctStr, "新增二进制差分增量更新", "稳定版", "预览版"} {
		if !strings.Contains(zhAll, want) {
			t.Fatalf("中文更新弹窗缺少预期文案 %q，实际画面：\n%s", want, zhAll)
		}
	}

	// 2. 热切英文：根视图零重建（rootBuilds 保持 1），文案原地全部切换为英文，且无信号违规。
	tester.SetLocale("en")
	tester.Frame()
	if rootBuilds != 1 {
		t.Fatalf("切换语言后更新弹窗根视图不得重建，rootBuilds=%d", rootBuilds)
	}
	enAll := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{"Update Available v0.2.0", "Delta Update", wantDeltaStr, wantFullStr, wantPctStr, "Added binary delta updates", "Stable", "Beta"} {
		if !strings.Contains(enAll, want) {
			t.Fatalf("英文更新弹窗缺少预期文案 %q，实际画面：\n%s", want, enAll)
		}
	}
	tester.SetLocale("zh-Hans")
	tester.Frame()
	if rootBuilds != 1 {
		t.Fatalf("切回中文后根视图仍不得重建，rootBuilds=%d", rootBuilds)
	}

	// 3. 点击「下载并安装」后收到部分字节并点击「暂停」，断言保留进度不归零且落盘 .part/.meta。
	if err := tester.Click("下载并安装"); err != nil {
		t.Fatalf("点击下载并安装失败：%v", err)
	}
	select {
	case <-fx.firstSentCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待首段补丁字节发送超时")
	}
	waitUntil(t, func() bool {
		flush()
		return app.HostRuntime.Upd.Status == state.UpdateDownloading && app.HostRuntime.Upd.Downloaded > 0
	})
	tester.Frame()

	if err := tester.Click("暂停"); err != nil {
		t.Fatalf("下载中应可点击暂停按钮：%v", err)
	}
	waitUntil(t, func() bool {
		flush()
		return app.HostRuntime.Upd.Status == state.UpdatePaused && app.HostRuntime.Upd.Cancel == nil
	})
	pausedBytes := app.HostRuntime.Upd.Downloaded
	if pausedBytes <= 0 {
		t.Fatalf("暂停后 Downloaded 必须保持非零，实际=%d", pausedBytes)
	}

	// 校验磁盘上已刷盘 .part 与 .meta 断点文件。
	patchPart := filepath.Join(fx.workDir, "v-0.2.0", "update.patch.part")
	patchMeta := filepath.Join(fx.workDir, "v-0.2.0", "update.patch.meta")
	waitUntil(t, func() bool {
		st, serr := os.Stat(patchPart)
		_, merr := os.Stat(patchMeta)
		return serr == nil && st.Size() > 0 && merr == nil
	})

	// 4. 点击「继续」：Downloaded 严禁归零，且向服务端发 HTTP Range 断点续传直至 UpdateReady。
	tester.Frame()
	if err := tester.Click("继续"); err != nil {
		t.Fatalf("暂停态应可点击继续按钮：%v", err)
	}
	if app.HostRuntime.Upd.Downloaded < pausedBytes {
		t.Fatalf("点击继续瞬间 Downloaded 不得归零或回退：before=%d after=%d", pausedBytes, app.HostRuntime.Upd.Downloaded)
	}
	waitUntil(t, func() bool {
		flush()
		if app.HostRuntime.Upd.Status == state.UpdateDownloading && app.HostRuntime.Upd.Downloaded < pausedBytes {
			t.Errorf("续传过程中 Downloaded 出现回退归零：cur=%d paused=%d", app.HostRuntime.Upd.Downloaded, pausedBytes)
		}
		return app.HostRuntime.Upd.Status == state.UpdateReady
	})
	if !app.HostRuntime.Upd.Resumed {
		t.Fatal("续传完成后应标记 Resumed=true")
	}
	sawRange := false
	for _, h := range fx.rangeRequests() {
		if strings.HasPrefix(h, "bytes=") {
			sawRange = true
			break
		}
	}
	if !sawRange {
		t.Fatalf("续传必须发送 HTTP Range 头，实际请求头=%v", fx.rangeRequests())
	}

	tester.Frame()
	if err := tester.Click("预览版"); err != nil {
		t.Fatalf("点击预览版渠道开关失败：%v", err)
	}
	if got := app.Prefs.ResolvedUpdateChannel(); got != state.UpdateChannelBeta {
		t.Fatalf("点击预览版后偏好渠道应切换为 beta，实际=%q", got)
	}
	assertNoReactiveViolations(t, tester)
}

func TestOTADeltaCorruptFallbackToFullAndShowNotice(t *testing.T) {
	fx := newOTATestFixture(t, "<!-- lang:zh-Hans -->\n- 容错回退测试\n<!-- lang:en -->\n- Fallback test")
	fx.corruptPatch.Store(true)

	app, flush := newTestUpdaterApp(t, fx.newAdapter(fx.workDir))
	CheckForUpdates(app, true)
	waitUntil(t, func() bool {
		flush()
		return app.HostRuntime.Upd.Status == state.UpdateAvailable
	})
	if !app.HostRuntime.Upd.IsDelta {
		t.Fatal("检查阶段应先命中增量补丁")
	}

	OpenUpdateDialog(app)
	defer CloseUpdateDialog(app)
	flush()

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildUpdateDialog(app, nil)
	}, 960, 720)
	tester.Frame()

	if err := tester.Click("下载并安装"); err != nil {
		t.Fatalf("点击下载并安装失败：%v", err)
	}
	waitUntil(t, func() bool {
		flush()
		return app.HostRuntime.Upd.Status == state.UpdateReady
	})
	if !app.HostRuntime.Upd.FallbackUsed || app.HostRuntime.Upd.IsDelta {
		t.Fatalf("差分补丁损坏后应平滑切换全量包并标记 FallbackUsed，实际=%+v", app.HostRuntime.Upd)
	}
	tester.Frame()
	allText := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(allText, "补丁异常，正在自动切换全量包续传") {
		t.Fatalf("回退全量后弹窗应展示回退提示，实际：\n%s", allText)
	}
	assertNoReactiveViolations(t, tester)
}

func TestOTABackgroundPreDownloadAndOneClickInstallRelaunch(t *testing.T) {
	fx := newOTATestFixture(t, "<!-- lang:zh-Hans -->\n- 后台预下载更新\n<!-- lang:en -->\n- Background pre-download")
	app, flush := newTestUpdaterApp(t, fx.newAdapter(fx.workDir))

	// 后台静默检查（manual=false）命中 <16 MiB 轻量增量补丁，应自动静默预下载至 UpdateReady。
	CheckForUpdates(app, false)
	waitUntil(t, func() bool {
		flush()
		return app.HostRuntime.Upd.Status == state.UpdateReady
	})
	if !app.HostRuntime.Upd.PreDownloaded {
		t.Fatal("后台静默预下载完成后应标记 PreDownloaded=true")
	}

	OpenUpdateDialog(app)
	defer CloseUpdateDialog(app)
	flush()

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildUpdateDialog(app, nil)
	}, 960, 720)
	tester.Frame()

	allText := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(allText, "已后台就绪") || !strings.Contains(allText, "重启后更新") {
		t.Fatalf("预下载完成后弹窗应展示后台就绪提示与重启后更新按钮，实际：\n%s", allText)
	}
	if err := tester.Click("重启后更新"); err != nil {
		t.Fatalf("点击重启后更新失败：%v", err)
	}
	flush()
	tester.Frame()
	if !IsRelaunchConfirmOpen(app) {
		t.Fatal("点击重启后更新后必须先弹出二次确认对话框，不得直接强行重启")
	}
	if fx.installer.InstallCount() != 0 {
		t.Fatalf("用户尚未二次确认前不得执行安装，实际=%d", fx.installer.InstallCount())
	}
	if err := tester.Click("确认重启并更新"); err != nil {
		t.Fatalf("点击确认重启并更新失败：%v", err)
	}

	select {
	case req := <-fx.installer.installDone:
		if !req.Relaunch {
			t.Fatal("一键重启安装必须传递 Relaunch=true")
		}
		if _, err := os.Stat(req.PackagePath); err != nil {
			t.Fatalf("传给安装器的包文件不存在：%v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待调用底层原子安装器超时")
	}
	waitUntil(t, func() bool { return fx.quitCount.Load() == 1 })
	if fx.installer.InstallCount() != 1 {
		t.Fatalf("安装器应恰调用 1 次，实际=%d", fx.installer.InstallCount())
	}
	assertNoReactiveViolations(t, tester)
}

func TestOTAShutdownFlushesPartMetaAndResumesAfterRestart(t *testing.T) {
	fx := newOTATestFixture(t, "Shutdown resume test")
	fx.holdFirstReq.Store(true)

	// 1. 首次启动下载并收到首段数据后，触发应用退出关停 ShutdownAndFlush。
	app1, flush1 := newTestUpdaterApp(t, fx.newAdapter(fx.workDir))
	CheckForUpdates(app1, true)
	waitUntil(t, func() bool {
		flush1()
		return app1.HostRuntime.Upd.Status == state.UpdateAvailable
	})
	InstallPendingUpdate(app1)
	select {
	case <-fx.firstSentCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待首段下载写入超时")
	}
	waitUntil(t, func() bool {
		flush1()
		return app1.HostRuntime.Upd.Downloaded > 0
	})

	ShutdownAndFlush(app1, 2*time.Second)

	// 校验 .part 与 .meta 已安全落盘且记录了非零断点偏移。
	patchPart := filepath.Join(fx.workDir, "v-0.2.0", "update.patch.part")
	patchMeta := filepath.Join(fx.workDir, "v-0.2.0", "update.patch.meta")
	partInfo, err := os.Stat(patchPart)
	if err != nil || partInfo.Size() == 0 {
		t.Fatalf("优雅关停后必须保留非空 .part 文件：err=%v info=%v", err, partInfo)
	}
	metaRaw, err := os.ReadFile(patchMeta)
	if err != nil {
		t.Fatalf("优雅关停后必须刷盘 .meta 文件：%v", err)
	}
	var meta ota.DownloadMeta
	if err := json.Unmarshal(metaRaw, &meta); err != nil || meta.Downloaded <= 0 {
		t.Fatalf(".meta 断点元数据非法：%v meta=%+v", err, meta)
	}

	// 2. 模拟应用重启：新建 App 复用同一 WorkDir，应从已保存断点通过 HTTP Range 无缝续传完成。
	fx.holdFirstReq.Store(false)
	app2, flush2 := newTestUpdaterApp(t, fx.newAdapter(fx.workDir))
	CheckForUpdates(app2, true)
	waitUntil(t, func() bool {
		flush2()
		return app2.HostRuntime.Upd.Status == state.UpdateAvailable
	})
	InstallPendingUpdate(app2)
	waitUntil(t, func() bool {
		flush2()
		return app2.HostRuntime.Upd.Status == state.UpdateReady
	})
	if !app2.HostRuntime.Upd.Resumed {
		t.Fatal("重启后从 .part/.meta 续传完成必须标记 Resumed=true")
	}

	// 3. 顺便验证启动期残留 .old 清理能静默清除旧备份文件。
	staleOld := filepath.Join(fx.v1Dir, "plume.exe.old")
	if err := os.WriteFile(staleOld, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	CleanupOldFilesAsync(app2)
	waitUntil(t, func() bool {
		_, err := os.Stat(staleOld)
		return os.IsNotExist(err)
	})
}
