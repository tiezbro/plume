// settings_about_update_test.go 使用 ui.NewTester 验证「设置 › 关于」页增量更新体积对比、
// 实时速率、暂停/继续/回退全量提示、预下载一键重启、渠道切换与中英文热切零重建。
package storage

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestAboutPageDisplaysDeltaSavingsSpeedFallbackPreDownloadAndLocaleZeroRebuild(t *testing.T) {
	a := &state.App{
		DataDir: t.TempDir(),
		Prefs:   state.DefaultPreferences(),
	}
	a.HostRuntime.Upd = state.UpdateState{
		Status:       state.UpdateAvailable,
		Version:      "0.2.0",
		Notes:        "<!-- lang:zh-Hans -->\n- 增量包仅 4.2 MB\n<!-- lang:en -->\n- Delta patch only 4.2 MB",
		IsDelta:      true,
		DeltaSize:    4_404_019,  // ~4.2 MB
		FullSize:     82_313_216, // ~78.5 MB
		SavedBytes:   77_909_197,
		SavedPercent: 94.65,
	}

	var installClicked, pauseClicked, resumeClicked, relaunchClicked atomic.Int32
	var switchedChannel string
	host := &Host{
		AppVersionString:     func() string { return "0.1.0" },
		InstallPendingUpdate: func() { installClicked.Add(1) },
		PausePendingUpdate:   func() { pauseClicked.Add(1) },
		ResumePendingUpdate:  func() { resumeClicked.Add(1) },
		RelaunchForUpdate:    func() { relaunchClicked.Add(1) },
		CheckForUpdates:      func(bool) {},
		SetUpdateChannel:     func(ch string) { switchedChannel = ch },
	}

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	rootBuilds := 0
	tester := ui.NewTester(func() {
		rootBuilds++
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.ScrollView().Key("about-ota-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(16)).Children(func() {
				BuildAboutPage(a, host, locales.In("zh-Hans"))
			})
		})
	}, 960, 1400)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	// 1. 发现增量更新态：展示增量徽标、增量/全量体积、节省百分比、更新渠道与 Release Notes。
	deltaStr := state.FormatByteSize(a.HostRuntime.Upd.DeltaSize)
	fullStr := state.FormatByteSize(a.HostRuntime.Upd.FullSize)
	zhAll := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{"增量更新", deltaStr, fullStr, "95%", "增量包仅 4.2 MB", "更新渠道", "稳定版", "下载并安装"} {
		if !strings.Contains(zhAll, want) {
			t.Fatalf("中文关于页缺少预期增量展示 %q，实际画面：\n%s", want, zhAll)
		}
	}
	if err := tester.Click("下载并安装"); err != nil {
		t.Fatalf("点击关于页下载并安装失败：%v", err)
	}
	if installClicked.Load() != 1 {
		t.Fatalf("InstallPendingUpdate 应被调用 1 次，实际=%d", installClicked.Load())
	}

	// 2. 下载中态：展示实时速率与阶段文案，点击「暂停」触发 PausePendingUpdate。
	a.HostRuntime.Upd.Status = state.UpdateDownloading
	a.HostRuntime.Upd.Phase = state.UpdatePhaseDownloadingPatch
	a.HostRuntime.Upd.Downloaded = 2_202_009 // ~2.1 MB
	a.HostRuntime.Upd.Total = a.HostRuntime.Upd.DeltaSize
	a.HostRuntime.Upd.SpeedBytesPerSec = 2_516_582 // ~2.4 MB/s
	a.Signals.Notify(kit.DomainSettings)
	tester.Frame()

	dlAll := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(dlAll, "正在下载增量补丁") || !strings.Contains(dlAll, "2.4 MB/s") {
		t.Fatalf("关于页下载中应展示阶段文案与实时速率，实际：\n%s", dlAll)
	}
	if err := tester.Click("暂停"); err != nil {
		t.Fatalf("下载中应可点击暂停：%v", err)
	}
	if pauseClicked.Load() != 1 {
		t.Fatalf("PausePendingUpdate 应被调用 1 次，实际=%d", pauseClicked.Load())
	}

	// 3. 暂停态：保留已下载进度不归零，并显示「继续」按钮。
	a.HostRuntime.Upd.Status = state.UpdatePaused
	a.HostRuntime.Upd.SpeedBytesPerSec = 0
	a.Signals.Notify(kit.DomainSettings)
	tester.Frame()

	pausedAll := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(pausedAll, "已暂停下载") || !strings.Contains(pausedAll, state.FormatByteSize(a.HostRuntime.Upd.Downloaded)) {
		t.Fatalf("暂停态应保留已下载体积并提示暂停，实际：\n%s", pausedAll)
	}
	if err := tester.Click("继续"); err != nil {
		t.Fatalf("暂停态应可点击继续：%v", err)
	}
	if resumeClicked.Load() != 1 {
		t.Fatalf("ResumePendingUpdate 应被调用 1 次，实际=%d", resumeClicked.Load())
	}

	// 4. 差分失败回退全量态：展示回退提示文案。
	a.HostRuntime.Upd.Status = state.UpdateDownloading
	a.HostRuntime.Upd.Phase = state.UpdatePhaseFallbackFull
	a.HostRuntime.Upd.IsDelta = false
	a.HostRuntime.Upd.FallbackUsed = true
	a.HostRuntime.Upd.Total = a.HostRuntime.Upd.FullSize
	a.Signals.Notify(kit.DomainSettings)
	tester.Frame()

	fbAll := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(fbAll, "补丁异常，正在自动切换全量包续传") {
		t.Fatalf("回退全量时关于页应展示回退提示，实际：\n%s", fbAll)
	}

	// 5. 后台预下载就绪态：展示预下载就绪提示与「重启后更新」，点击触发重启确认回调。
	a.HostRuntime.Upd.Status = state.UpdateReady
	a.HostRuntime.Upd.Phase = state.UpdatePhaseReady
	a.HostRuntime.Upd.PreDownloaded = true
	a.HostRuntime.Upd.FallbackUsed = false
	a.HostRuntime.Upd.IsDelta = true
	a.Signals.Notify(kit.DomainSettings)
	tester.Frame()

	readyAll := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(readyAll, "已后台就绪") || !strings.Contains(readyAll, "重启后更新") {
		t.Fatalf("预下载就绪时关于页应展示重启后更新闭环，实际：\n%s", readyAll)
	}
	if err := tester.Click("重启后更新"); err != nil {
		t.Fatalf("点击重启后更新失败：%v", err)
	}
	if relaunchClicked.Load() != 1 {
		t.Fatalf("RelaunchForUpdate 应被调用 1 次，实际=%d", relaunchClicked.Load())
	}

	// 6. 热切换英文：根视图零重建（rootBuilds == 1），所有新增文案同步切换为英文，信号零违规。
	tester.SetLocale("en")
	tester.Frame()
	if rootBuilds != 1 {
		t.Fatalf("关于页切英文后根视图不得重建，rootBuilds=%d", rootBuilds)
	}
	enAll := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{"Delta Update", deltaStr, fullStr, "95%", "Update channel", "Stable", "Restart to Update", "What's New in v0.1.0"} {
		if !strings.Contains(enAll, want) {
			t.Fatalf("英文关于页缺少预期文案 %q，实际画面：\n%s", want, enAll)
		}
	}
	_ = switchedChannel
	assertCleanSignals(t, tester)
}

func dumpAboutShot(t *testing.T, tester *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("PLUME_DUMP_HEADER_UPDATE_SHOTS")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建关于页截图目录失败: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatalf("创建关于页截图失败: %v", err)
	}
	defer func() { _ = f.Close() }()
	if err := png.Encode(f, tester.Image()); err != nil {
		t.Fatalf("编码关于页截图失败: %v", err)
	}
}

func TestAboutPageCheckingStateNoDuplicateTextAndMarkdownNotes(t *testing.T) {
	a := &state.App{
		DataDir: t.TempDir(),
		Prefs:   state.DefaultPreferences(),
	}
	a.HostRuntime.Upd = state.UpdateState{
		Status: state.UpdateChecking,
	}
	host := &Host{
		AppVersionString: func() string { return "0.3.2" },
		CheckForUpdates:  func(bool) {},
	}

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		pal := ui.NewMemo(func() theme.Palette {
			p := theme.Compute(darkSig.Get(), theme.AccentBlue, 0.5)
			p.Reduced = true
			return p
		})
		theme.ApplyContextWithFont(ui.Untrack(pal.Get), "")
		theme.Bind(pal)
		ui.Watch(pal.Get, func(cur, _ theme.Palette) {
			theme.ApplyContextWithFont(cur, "")
		})
		ui.Current().Root().Style(theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Background(cur.Shell)
		}))
		ui.ScrollView().Key("about-check-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(16)).Children(func() {
				BuildAboutPage(a, host, locales.In("zh-Hans"))
			})
		})
	}, 960, 1280)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.Frame()

	checkingAll := strings.Join(tester.Texts(), "\n")
	if strings.Contains(checkingAll, "正在检查更新") {
		t.Fatalf("检查中时左侧版本副标题不得重复显示「正在检查更新」，实际画面：\n%s", checkingAll)
	}
	if !strings.Contains(checkingAll, "v0.3.2 (mygo 原生版)") || !strings.Contains(checkingAll, "检查中…") {
		t.Fatalf("检查中时应保留基础版本号并在右侧按钮显示检查中…，实际画面：\n%s", checkingAll)
	}
	// 当前版本更新日志经 Markdown 引擎渲染：包含小标题和正文，且不泄露原始 Markdown 语法符号。
	if !strings.Contains(checkingAll, "在线更新体验升级") || strings.Contains(checkingAll, "### ") || strings.Contains(checkingAll, "**顶栏更新胶囊") {
		t.Fatalf("关于页当前版本更新日志应经原生 Markdown 渲染而非裸露源码，实际画面：\n%s", checkingAll)
	}
	dumpAboutShot(t, tester, "a01_about_checking_and_md_notes_light")

	// 切至发现新版本带单语注释标记的 Markdown 说明卡：必须剥离 <!-- lang:... --> 且经 Markdown 渲染。
	a.HostRuntime.Upd.Status = state.UpdateAvailable
	a.HostRuntime.Upd.Version = "0.3.3"
	a.HostRuntime.Upd.IsDelta = true
	a.HostRuntime.Upd.DeltaSize = 3_900_000
	a.HostRuntime.Upd.FullSize = 76_000_000
	a.HostRuntime.Upd.SavedPercent = 94.8
	a.HostRuntime.Upd.Notes = "<!-- lang:zh-Hans -->\n### 核心改进\n- **增量更新提速**：补丁体积极致压缩，支持 `42%` 实时悬浮进度。\n- **安全重启保护**：点击重启前自动检测活跃任务。"
	a.Signals.Notify(kit.DomainSettings)
	tester.Frame()

	availAll := strings.Join(tester.Texts(), "\n")
	if strings.Contains(availAll, "<!--") {
		t.Fatalf("发现新版本说明卡不得裸露 HTML 语种注释标签，实际画面：\n%s", availAll)
	}
	if !strings.Contains(availAll, "核心改进") || strings.Contains(availAll, "### 核心改进") || strings.Contains(availAll, "**增量更新提速**") {
		t.Fatalf("发现新版本说明卡应经原生 Markdown 渲染，实际画面：\n%s", availAll)
	}
	dumpAboutShot(t, tester, "a02_about_available_md_notes_light")

	darkSig.Set(true)
	tester.SetDark(true)
	tester.Frame()
	tester.Frame()
	dumpAboutShot(t, tester, "a03_about_available_md_notes_dark")
	assertCleanSignals(t, tester)
}
