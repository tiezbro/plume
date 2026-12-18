// header_update_test.go 验证顶栏更新提示胶囊四态、轻盈进度浮层、双通道 Feed URL 映射、无说明不回退旧日志及 OnRelaunch 顺序安全。
package updater

import (
	"context"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/infra/platform/ota"
	"plume/internal/ui/tokens/theme"
)

func TestResolveChannelFeedURL(t *testing.T) {
	base := "https://github.com/wJiaaa/plume/releases/latest/download/update-darwin-arm64.json"
	if got := ResolveChannelFeedURL(base, "stable"); got != base {
		t.Fatalf("stable 通道应保持 latest 清单，got=%q", got)
	}
	wantBeta := "https://github.com/wJiaaa/plume/releases/download/ota-beta/update-darwin-arm64.json"
	if got := ResolveChannelFeedURL(base, "beta"); got != wantBeta {
		t.Fatalf("beta 通道应映射到 ota-beta 滚动清单，got=%q want=%q", got, wantBeta)
	}
	tmpl := "https://cdn.example.com/{channel}/update-darwin-arm64.json"
	if got := ResolveChannelFeedURL(tmpl, "beta"); got != "https://cdn.example.com/beta/update-darwin-arm64.json" {
		t.Fatalf("占位符模板应替换为对应渠道，got=%q", got)
	}
}

func TestHeaderUpdatePillFourStatesAndPopoverFlow(t *testing.T) {
	uiQueue := make(chan func(), 64)
	drainUI := func() {
		for {
			select {
			case fn := <-uiQueue:
				fn()
			default:
				return
			}
		}
	}
	a := &state.App{
		Prefs: state.DefaultPreferences(),
		RT:    state.NewRuntime(state.RuntimeOptions{Dispatch: func(fn func()) { uiQueue <- fn }}),
	}
	t.Cleanup(func() { a.RT.Close(time.Second, nil, nil) })
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	if HasHeaderUpdatePill(a) {
		t.Fatal("无更新时顶栏更新胶囊应保持隐藏")
	}

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Padding(8, 46, 0, 0)).Children(func() {
			BuildHeaderUpdatePill(a, nil, 0)
		})
		ui.Show(func() bool {
			a.Signals.Watch(kit.DomainOverlays)
			return IsHeaderUpdatePopoverOpen(a)
		}, func() {
			BuildHeaderUpdatePopover(a, nil)
		})
		BuildUpdateDialog(a, nil)
	}, 960, 680)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	if tester.HasText("更新 v") {
		t.Fatalf("空闲态不应渲染顶栏更新胶囊，texts=%q", tester.Texts())
	}

	// 1. Available 态：显示胶囊与非零预留宽；Hover 绝不自动弹浮层；点击才弹出精简浮层并展示增量节省；
	// 点击「查看更新日志」进入主弹窗并关闭轻浮层。
	fakeRel := &fakeRelease{version: "0.4.0", startedCh: make(chan struct{}, 2), finishCh: make(chan struct{}, 2)}
	a.HostRuntime.Upd = state.UpdateState{
		Status:       state.UpdateAvailable,
		Version:      "0.4.0",
		Release:      fakeRel,
		IsDelta:      true,
		DeltaSize:    4 * 1024 * 1024,
		FullSize:     80 * 1024 * 1024,
		SavedBytes:   76 * 1024 * 1024,
		SavedPercent: 95,
	}
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	if !HasHeaderUpdatePill(a) {
		t.Fatal("Available 态应允许渲染顶栏更新胶囊")
	}
	availRect, okAvail := tester.Find("更新 v0.4.0")
	if !okAvail {
		t.Fatalf("Available 态应渲染顶栏更新胶囊，texts=%q", tester.Texts())
	}
	tester.MoveTo(ui.Point{X: availRect.X + availRect.W/2, Y: availRect.Y + availRect.H/2})
	for range 4 {
		tester.Advance(100 * time.Millisecond)
		tester.Frame()
	}
	if IsHeaderUpdatePopoverOpen(a) {
		t.Fatal("仅 Hover 顶栏更新胶囊不得自动弹出浮层")
	}
	if err := tester.Click("更新 v0.4.0"); err != nil {
		t.Fatalf("点击顶栏更新胶囊失败：%v", err)
	}
	tester.Frame()
	if !IsHeaderUpdatePopoverOpen(a) {
		t.Fatal("点击更新胶囊后精简浮层应打开")
	}
	if tester.HasText("发现新版本 v0.4.0") {
		t.Fatalf("精简浮层不应重复展示「发现新版本」标题，texts=%q", tester.Texts())
	}
	if !tester.HasText("增量包 4.0 MB · 省 95%") || !tester.HasText("查看更新日志") {
		t.Fatalf("轻浮层应展示增量节省与查看更新日志入口，texts=%q", tester.Texts())
	}
	if err := tester.Click("查看更新日志"); err != nil {
		t.Fatalf("点击查看更新日志失败：%v", err)
	}
	tester.Frame()
	if IsHeaderUpdatePopoverOpen(a) || !IsUpdateDialogOpen(a) {
		t.Fatalf("打开更新对话框后应关闭轻浮层，pop=%v dlg=%v", IsHeaderUpdatePopoverOpen(a), IsUpdateDialogOpen(a))
	}
	if !tester.HasText(locales.In("zh-Hans").UpdaterDialogNoNotes()) {
		t.Fatalf("远端新版本无更新说明时不应误回退旧版内置日志，texts=%q", tester.Texts())
	}
	CloseUpdateDialog(a)
	tester.Frame()

	// 1b. 点击浮层内「下载并安装」后应立即自动收起浮层并开始下载。
	a.HostRuntime.Upd.HeaderPopoverOpen = true
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	if err := tester.Click("下载并安装"); err != nil {
		t.Fatalf("点击下载并安装失败：%v", err)
	}
	tester.Frame()
	if IsHeaderUpdatePopoverOpen(a) {
		t.Fatal("点击下载并安装后轻浮层必须立即自动收起，不得一直挂在顶栏挡画面")
	}
	close(fakeRel.finishCh)
	select {
	case <-fakeRel.startedCh:
	case <-time.After(time.Second):
	}
	drainUI()
	CancelPendingUpdate(a)
	drainUI()
	tester.Frame()

	// 2. 五态切换及百分比变化：胶囊由内容自然撑开（无硬锁宽导致大片空白）、右缘贴齐不漂移，两位数字等宽零抖动。
	anchorRight := availRect.X + availRect.W
	assertNaturalPill := func(stage, label string, minW, maxW float32) ui.Rect {
		t.Helper()
		if !tester.HasText(label) {
			t.Fatalf("%s 态未渲染胶囊文案 %q，texts=%q", stage, label, tester.Texts())
		}
		r := a.HostRuntime.Upd.HeaderBtnHandle.Bounds()
		if r.W < minW || r.W > maxW || math.Abs(float64(r.H-availRect.H)) > 0.5 {
			t.Fatalf("%s 态胶囊自然宽度/高度异常：got=%+v wantW=[%.0f,%.0f]", stage, r, minW, maxW)
		}
		if math.Abs(float64((r.X+r.W)-anchorRight)) > 0.5 {
			t.Fatalf("%s 态胶囊右缘应贴齐不晃动：wantRight=%.1f got=%+v", stage, anchorRight, r)
		}
		return r
	}
	a.HostRuntime.Upd.Status = state.UpdateDownloading
	a.HostRuntime.Upd.Downloaded = 2 * 1024 * 1024
	a.HostRuntime.Upd.Total = 4 * 1024 * 1024
	a.HostRuntime.Upd.SpeedBytesPerSec = 1_258_291
	a.HostRuntime.Upd.HeaderPopoverOpen = true
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	r50 := assertNaturalPill("Downloading-50%", "下载中 50%", 68, 120)
	if !tester.HasText("暂停") || !tester.HasText("50% · 2.0/4.0 MB · 1.2 MB/s") {
		t.Fatalf("Downloading 态浮层应显示紧凑单行进度和暂停按钮，texts=%q", tester.Texts())
	}
	a.HostRuntime.Upd.Downloaded = 356 * 1024 * 1024 / 100
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	if r89 := assertNaturalPill("Downloading-89%", "下载中 89%", 68, 120); math.Abs(float64(r89.W-r50.W)) > 0.5 {
		t.Fatalf("等宽数字下 50%% 与 89%% 宽度不得抖动：r50=%+v r89=%+v", r50, r89)
	}

	// 极限长数字：中/英双语下均严格单行（高度 <= 22px）且不与右侧按钮重叠。
	a.HostRuntime.Upd.Downloaded = 1284 * 1024 * 1024 / 10
	a.HostRuntime.Upd.Total = 1337 * 1024 * 1024 / 10
	a.HostRuntime.Upd.SpeedBytesPerSec = 12.8 * 1024 * 1024
	a.Signals.Notify(kit.DomainOverlays)
	for _, tc := range []struct {
		loc, btn, forbid string
	}{{"zh-Hans", "关闭", "取消"}, {"en", "Close", "Cancel"}} {
		tester.SetLocale(tc.loc)
		tester.Frame()
		wantLine := formatCompactTransferLine(96, a.HostRuntime.Upd.Downloaded, a.HostRuntime.Upd.Total, a.HostRuntime.Upd.SpeedBytesPerSec)
		metaR, okMeta := tester.Find(wantLine)
		btnR, okBtn := tester.Find(tc.btn)
		if !okMeta || !okBtn {
			t.Fatalf("loc=%s 应同时渲染极限长进度 %q 与按钮 %q，texts=%q", tc.loc, wantLine, tc.btn, tester.Texts())
		}
		if tester.HasText(tc.forbid) {
			t.Fatalf("loc=%s 下载中浮层不得再显示易误触的 %q 按钮，texts=%q", tc.loc, tc.forbid, tester.Texts())
		}
		if metaR.H > 22 {
			t.Fatalf("loc=%s 进度文案不得换行：rect=%+v text=%q", tc.loc, metaR, wantLine)
		}
		if metaR.X+metaR.W > btnR.X+1 {
			t.Fatalf("loc=%s 进度文案不得与右侧按钮重叠：meta=%+v btn=%+v", tc.loc, metaR, btnR)
		}
	}
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 点击下载中浮层左侧「关闭」仅收起浮层，不得中断下载或清零进度。
	dumpUpdPNG := func(name string) {
		dir := os.Getenv("PLUME_DUMP_QA_DIR")
		if dir == "" {
			return
		}
		tester.Advance(time.Second)
		_ = os.MkdirAll(dir, 0o755)
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		_ = png.Encode(f, tester.Image())
	}
	dumpUpdPNG("15_updater_downloading_close.png")
	savedDownloaded := a.HostRuntime.Upd.Downloaded
	if err := tester.Click("关闭"); err != nil {
		t.Fatalf("点击「关闭」失败: %v", err)
	}
	drainUI()
	tester.Frame()
	if IsHeaderUpdatePopoverOpen(a) {
		t.Fatalf("Downloading 态点击「关闭」后应收起浮层")
	}
	if a.HostRuntime.Upd.Status != state.UpdateDownloading || a.HostRuntime.Upd.Downloaded != savedDownloaded {
		t.Fatalf("Downloading 态点击「关闭」不得中断下载：status=%v downloaded=%d", a.HostRuntime.Upd.Status, a.HostRuntime.Upd.Downloaded)
	}
	a.HostRuntime.Upd.HeaderPopoverOpen = true
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()

	a.HostRuntime.Upd.Status = state.UpdatePaused
	a.HostRuntime.Upd.Downloaded = 2 * 1024 * 1024
	a.HostRuntime.Upd.Total = 4 * 1024 * 1024
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	assertNaturalPill("Paused-50%", "已暂停 50%", 68, 120)
	if !tester.HasText("已暂停 · 50%") || !tester.HasText("继续") || !tester.HasText("关闭") {
		t.Fatalf("Paused 态浮层应显示紧凑已暂停文案、关闭与继续按钮，texts=%q", tester.Texts())
	}
	if tester.HasText("取消") {
		t.Fatalf("Paused 态浮层不得再显示易误触的「取消」按钮，texts=%q", tester.Texts())
	}
	dumpUpdPNG("16_updater_paused_close.png")
	if err := tester.Click("关闭"); err != nil {
		t.Fatalf("点击「关闭」失败: %v", err)
	}
	drainUI()
	tester.Frame()
	if IsHeaderUpdatePopoverOpen(a) {
		t.Fatalf("Paused 态点击「关闭」后应收起浮层")
	}
	if a.HostRuntime.Upd.Status != state.UpdatePaused || a.HostRuntime.Upd.Downloaded != 2*1024*1024 {
		t.Fatalf("Paused 态点击「关闭」不得中断已暂停的下载：status=%v downloaded=%d", a.HostRuntime.Upd.Status, a.HostRuntime.Upd.Downloaded)
	}
	a.HostRuntime.Upd.HeaderPopoverOpen = true
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()

	a.HostRuntime.Upd.Status = state.UpdateReady
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	assertNaturalPill("Ready", "重启后更新", 68, 120)

	a.HostRuntime.Upd.Status = state.UpdateError
	a.HostRuntime.Upd.ErrText = "网络超时"
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	assertNaturalPill("Error", "更新失败", 58, 108)
	assertNoReactiveViolations(t, tester)
}

func TestOTAReleaseHandleOnRelaunchDisablesInstallerRelaunch(t *testing.T) {
	pub, priv, _, _, err := ota.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair failed: %v", err)
	}
	var gotRelaunchArg bool
	var installerCalled bool
	var onRelaunchCalled int
	fakeInst := &recordingInstaller{
		onInstall: func(req ota.InstallRequest) error {
			installerCalled = true
			gotRelaunchArg = req.Relaunch
			return nil
		},
	}
	eng, err := ota.NewEngine(ota.EngineConfig{
		CurrentVersion: "0.3.0",
		CurrentAppPath: t.TempDir(),
		ManifestURL:    "https://example.com/update.json",
		PublicKey:      pub,
		WorkDir:        t.TempDir(),
		Installer:      fakeInst,
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	h := &otaReleaseHandle{
		engine:     eng,
		onRelaunch: func() { onRelaunchCalled++ },
	}
	pkgFile := t.TempDir() + "/pkg.tar.zst"
	if err := writeDummyFile(pkgFile, []byte("payload")); err != nil {
		t.Fatal(err)
	}
	sha, _, err := ota.FileSHA256(pkgFile)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := ota.SignDigest(priv, sha)
	if err != nil {
		t.Fatal(err)
	}
	h.prepared.Store(&ota.PreparedUpdate{
		Version:          "0.4.0",
		PackagePath:      pkgFile,
		PackageFormat:    ota.FormatTarZstd,
		PackageSHA256:    sha,
		PackageSignature: sig,
	})
	if err := h.ApplyAndRelaunch(context.Background()); err != nil {
		t.Fatalf("ApplyAndRelaunch failed: %v", err)
	}
	if !installerCalled {
		t.Fatal("Installer.Install 未被调用")
	}
	if gotRelaunchArg {
		t.Fatal("配置 OnRelaunch 时 Installer.Install 必须以 Relaunch=false 执行以避免单实例锁竞态")
	}
	if onRelaunchCalled != 1 {
		t.Fatalf("OnRelaunch 应被调用 1 次，got=%d", onRelaunchCalled)
	}
}

type recordingInstaller struct {
	onInstall func(req ota.InstallRequest) error
}

func (r *recordingInstaller) Install(_ context.Context, req ota.InstallRequest) error {
	if r.onInstall != nil {
		return r.onInstall(req)
	}
	return nil
}

func (r *recordingInstaller) CleanupPendingOldFiles(string) error { return nil }

func writeDummyFile(path string, data []byte) error {
	return ota.WritePrivateKeyFile(path, data)
}

func samplePillAvgRGBA(img image.Image, r ui.Rect) [3]float64 {
	b := img.Bounds()
	x0 := max(b.Min.X, int(math.Round(float64(r.X+4))))
	y0 := max(b.Min.Y, int(math.Round(float64(r.Y+4))))
	x1 := min(b.Max.X, int(math.Round(float64(r.X+r.W-4))))
	y1 := min(b.Max.Y, int(math.Round(float64(r.Y+r.H-4))))
	var sum [3]float64
	var cnt float64
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			cr, cg, cb, _ := img.At(x, y).RGBA()
			sum[0] += float64(cr >> 8)
			sum[1] += float64(cg >> 8)
			sum[2] += float64(cb >> 8)
			cnt++
		}
	}
	if cnt == 0 {
		return [3]float64{}
	}
	return [3]float64{sum[0] / cnt, sum[1] / cnt, sum[2] / cnt}
}

func TestHeaderUpdatePillHoverMicroInteractionAndErrorRetryFlow(t *testing.T) {
	var retryHits atomic.Int32
	fakeRel := &fakeRelease{
		version:   "0.4.2",
		notes:     "## 中文\n- 增强增量更新",
		startedCh: make(chan struct{}, 4),
		finishCh:  make(chan struct{}, 4),
	}
	uiQueue := make(chan func(), 64)
	drainUI := func() {
		for {
			select {
			case fn := <-uiQueue:
				fn()
			default:
				return
			}
		}
	}
	a := &state.App{
		Prefs: state.DefaultPreferences(),
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) {
				uiQueue <- fn
			},
		}),
	}
	t.Cleanup(func() { a.RT.Close(time.Second, nil, nil) })
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = false

	tester := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Padding(8, 46, 0, 0)).Children(func() {
			BuildHeaderUpdatePill(a, nil, 0)
		})
		ui.Show(func() bool {
			a.Signals.Watch(kit.DomainOverlays)
			return IsHeaderUpdatePopoverOpen(a)
		}, func() {
			BuildHeaderUpdatePopover(a, nil)
		})
	}, 960, 680)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 1. 后台静默检查失败（无已知新版本与 Release）时，顶栏胶囊必须保持 0px 彻底隐藏，绝不打扰。
	a.HostRuntime.Upd = state.UpdateState{
		Status:  state.UpdateError,
		ErrText: "dial tcp timeout",
	}
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	if HasHeaderUpdatePill(a) {
		t.Fatal("无已知新版本的静默检查失败不应展示顶栏胶囊")
	}
	if tester.HasText("更新失败") {
		t.Fatalf("无已知新版本的静默检查失败不应渲染顶栏胶囊，texts=%q", tester.Texts())
	}

	// 2. Available 态：检验鼠标 Hover 进入与移出时的微交互零位移、零闪烁且背景色真实变化并还原。
	a.HostRuntime.Upd = state.UpdateState{
		Status:       state.UpdateAvailable,
		Version:      "0.4.2",
		Release:      fakeRel,
		IsDelta:      true,
		DeltaSize:    2 * 1024 * 1024,
		FullSize:     64 * 1024 * 1024,
		SavedBytes:   62 * 1024 * 1024,
		SavedPercent: 97,
	}
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	baseRect, ok := tester.Find("更新 v0.4.2")
	if !ok {
		t.Fatalf("Available 态未找到顶栏更新胶囊，texts=%q", tester.Texts())
	}
	restAvg := samplePillAvgRGBA(tester.Image(), baseRect)

	// 指针移入胶囊中心并推进微交互过渡，检查几何纹丝不动、颜色发生明确 Hover 提亮/加深反馈。
	cx, cy := baseRect.X+baseRect.W/2, baseRect.Y+baseRect.H/2
	tester.MoveTo(ui.Point{X: cx, Y: cy})
	for range 12 {
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
		curRect, okCur := tester.Find("更新 v0.4.2")
		if !okCur {
			t.Fatal("Hover 期间胶囊不得消失")
		}
		if math.Abs(float64(curRect.X-baseRect.X)) > 0.5 || math.Abs(float64(curRect.Y-baseRect.Y)) > 0.5 ||
			math.Abs(float64(curRect.W-baseRect.W)) > 0.5 || math.Abs(float64(curRect.H-baseRect.H)) > 0.5 {
			t.Fatalf("Hover 微交互期间胶囊出现位移或尺寸抖动：base=%+v cur=%+v", baseRect, curRect)
		}
	}
	hoverAvg := samplePillAvgRGBA(tester.Image(), baseRect)
	hoverDiff := math.Abs(hoverAvg[0]-restAvg[0]) + math.Abs(hoverAvg[1]-restAvg[1]) + math.Abs(hoverAvg[2]-restAvg[2])
	if hoverDiff < 1.0 {
		t.Fatalf("鼠标 Hover 进入胶囊应产生可见视觉反馈：rest=%v hover=%v", restAvg, hoverAvg)
	}
	if IsHeaderUpdatePopoverOpen(a) {
		t.Fatal("鼠标 Hover 期间不得自动弹出更新浮层")
	}

	// 指针移出至空白区，验证平滑恢复静息色且零位移。
	tester.MoveTo(ui.Point{X: 120, Y: 320})
	for range 12 {
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
	}
	leaveAvg := samplePillAvgRGBA(tester.Image(), baseRect)
	leaveDiff := math.Abs(leaveAvg[0]-restAvg[0]) + math.Abs(leaveAvg[1]-restAvg[1]) + math.Abs(leaveAvg[2]-restAvg[2])
	if leaveDiff > 2.5 {
		t.Fatalf("鼠标移出胶囊后应恢复静息底色：rest=%v leave=%v diff=%.2f", restAvg, leaveAvg, leaveDiff)
	}

	// 3. 已发现新版本后下载失败进入 UpdateError：顶栏胶囊与轻浮层保持可见、展示错误原因，且点击「重试」立刻拉起重新下载。
	a.HostRuntime.Upd.Status = state.UpdateError
	a.HostRuntime.Upd.ErrText = "unexpected EOF while downloading patch"
	a.HostRuntime.Upd.HeaderPopoverOpen = true
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()

	if !HasHeaderUpdatePill(a) {
		t.Fatal("已发现新版本进入 UpdateError 时应展示错误胶囊")
	}
	if !tester.HasText("更新失败") || !tester.HasText("unexpected EOF while downloading patch") || !tester.HasText("重试") {
		t.Fatalf("UpdateError 态应渲染错误胶囊、错误框与重试按钮，texts=%q", tester.Texts())
	}
	if err := tester.Click("重试"); err != nil {
		t.Fatalf("点击轻浮层重试按钮失败：%v", err)
	}
	tester.Frame()
	if a.HostRuntime.Upd.Status != state.UpdateDownloading {
		t.Fatalf("点击重试后应立即切回 UpdateDownloading，got=%v", a.HostRuntime.Upd.Status)
	}
	// 等待假下载协程启动后在主线程消费 UI 队列并取消，确保 -race 零竞态且 goroutine 干净退出。
	select {
	case <-fakeRel.startedCh:
		retryHits.Add(1)
	case <-time.After(2 * time.Second):
		t.Fatal("点击重试后未触发下载协程启动")
	}
	drainUI()
	tester.Frame()
	CancelPendingUpdate(a)
	drainUI()
	tester.Frame()
	if retryHits.Load() != 1 {
		t.Fatalf("重试应触发 1 次下载启动，got=%d", retryHits.Load())
	}
	assertNoReactiveViolations(t, tester)
}
