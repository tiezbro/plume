// about_release_notes_test.go 无头验证关于页更新日志常驻展示、存储页与确认弹窗交互及 MyGo 1.0 信号干净度。
package storage

import (
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func assertCleanSignals(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在反应体内写信号 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在无依赖静态 Effect StaticEffects=%v", se)
	}
}

func TestAboutPageAlwaysDisplaysLocalizedCurrentVersionNotes(t *testing.T) {
	a := &state.App{
		DataDir: t.TempDir(),
		Prefs:   state.DefaultPreferences(),
	}
	a.HostRuntime.Upd.Status = state.UpdateIdle // 无待安装新版本时也必须常驻展示当前版本更新日志
	host := &Host{
		AppVersionString:    func() string { return "0.1.0" },
		UpdateProgressRatio: func() float32 { return 0 },
		CheckForUpdates:     func(bool) {},
	}

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	// 1. 默认中文环境应展示当前版本中文更新日志，不混入英文段。
	zhTester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.ScrollView().Key("about-zh-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(16)).Children(func() {
				BuildAboutPage(a, host, locales.In("zh-Hans"))
			})
		})
	}, 920, 1400)
	zhTester.Frame()
	zhText := strings.Join(zhTester.Texts(), "\n")
	if !strings.Contains(zhText, "当前版本更新日志（v0.1.0）") || !strings.Contains(zhText, "浅色与深色主题独立配色") {
		t.Fatalf("中文关于页底部应常驻展示当前版本中文更新日志：%s", zhText)
	}
	if strings.Contains(zhText, "Native Go/MyGo desktop UI") {
		t.Fatalf("中文关于页不应混入英文更新日志：%s", zhText)
	}
	assertCleanSignals(t, zhTester)

	// 2. 验证英文切分纯函数返回英文段且不混入中文，同时核验 v0.2.0 双语更新日志。
	enNotes := CurrentVersionAboutNotes("0.1.0", "en")
	if !strings.Contains(enNotes, "Native Go/MyGo desktop UI") || strings.Contains(enNotes, "浅色与深色主题独立配色") {
		t.Fatalf("英文当前版本更新日志切分异常：%q", enNotes)
	}
	zh020 := CurrentVersionAboutNotes("0.2.0", "zh-Hans")
	en020 := CurrentVersionAboutNotes("0.2.0", "en")
	if !strings.Contains(zh020, "Arc UI") || strings.Contains(zh020, "Redesigned Marketplace") || !strings.Contains(en020, "Redesigned Marketplace") || strings.Contains(en020, "全链路原生骨架屏") {
		t.Fatalf("v0.2.0 关于页双语更新日志切分异常：zh=%q en=%q", zh020, en020)
	}
	zh030 := CurrentVersionAboutNotes("0.3.0", "zh-Hans")
	en030 := CurrentVersionAboutNotes("0.3.0", "en")
	if !strings.Contains(zh030, "交互动效") || strings.Contains(zh030, "Interaction Motion") || !strings.Contains(en030, "Interaction Motion") || strings.Contains(en030, "全站滑块丝滑重构") {
		t.Fatalf("v0.3.0 关于页双语更新日志切分异常：zh=%q en=%q", zh030, en030)
	}
	zh031 := CurrentVersionAboutNotes("0.3.1", "zh-Hans")
	en031 := CurrentVersionAboutNotes("0.3.1", "en")
	if !strings.Contains(zh031, "增量更新") || strings.Contains(zh031, "delta OTA") || !strings.Contains(en031, "delta OTA") || strings.Contains(en031, "自激震荡") {
		t.Fatalf("v0.3.1 关于页双语更新日志切分异常：zh=%q en=%q", zh031, en031)
	}
	zh034 := CurrentVersionAboutNotes("0.3.4", "zh-Hans")
	en034 := CurrentVersionAboutNotes("0.3.4", "en")
	if !strings.Contains(zh034, "单轨受控启动") || strings.Contains(zh034, "Unified controlled launch") || !strings.Contains(en034, "Unified controlled launch") || strings.Contains(en034, "全宽代码块顶栏") {
		t.Fatalf("v0.3.4 关于页双语更新日志切分异常：zh=%q en=%q", zh034, en034)
	}
	zh036 := CurrentVersionAboutNotes("0.3.6", "zh-Hans")
	en036 := CurrentVersionAboutNotes("0.3.6", "en")
	if !strings.Contains(zh036, "阅读排版") || strings.Contains(zh036, "Reading & Typography") || !strings.Contains(en036, "Reading & Typography") || strings.Contains(en036, "防误触") {
		t.Fatalf("v0.3.6 关于页双语更新日志切分异常：zh=%q en=%q", zh036, en036)
	}
	zh037 := CurrentVersionAboutNotes("0.3.7", "zh-Hans")
	en037 := CurrentVersionAboutNotes("0.3.7", "en")
	if !strings.Contains(zh037, "Word / PPT") || strings.Contains(zh037, "Word & PPT") || !strings.Contains(en037, "Word & PPT") || strings.Contains(en037, "定时任务") {
		t.Fatalf("v0.3.7 关于页双语更新日志切分异常：zh=%q en=%q", zh037, en037)
	}
	zh038 := CurrentVersionAboutNotes("0.3.8", "zh-Hans")
	en038 := CurrentVersionAboutNotes("0.3.8", "en")
	if !strings.Contains(zh038, "v2.6") || strings.Contains(zh038, "Plugin API v2.6") || !strings.Contains(en038, "Plugin API v2.6") || strings.Contains(en038, "独立工作树") {
		t.Fatalf("v0.3.8 关于页双语更新日志切分异常：zh=%q en=%q", zh038, en038)
	}
	zh039 := CurrentVersionAboutNotes("0.3.9", "zh-Hans")
	en039 := CurrentVersionAboutNotes("0.3.9", "en")
	if !strings.Contains(zh039, "工具摘要胶囊") || strings.Contains(zh039, "optical centering") || !strings.Contains(en039, "optical centering") || strings.Contains(en039, "文件引用图标") {
		t.Fatalf("v0.3.9 关于页双语更新日志切分异常：zh=%q en=%q", zh039, en039)
	}
	bilingual := "## 中文\n- 仅中文可见\n## English\n- English only"
	if got := SelectAboutReleaseNotes(bilingual, "en-US"); got != "- English only" {
		t.Fatalf("SelectAboutReleaseNotes 英文切分失败：%q", got)
	}
	if got := SelectAboutReleaseNotes(bilingual, "zh-Hans"); got != "- 仅中文可见" {
		t.Fatalf("SelectAboutReleaseNotes 中文切分失败：%q", got)
	}
}

func TestStoragePageAndConfirmDialogSignalsClean(t *testing.T) {
	a := &state.App{
		DataDir: t.TempDir(),
		Prefs:   state.DefaultPreferences(),
	}
	a.Settings.StorageLoaded = true
	a.Settings.StorageStats = session.StorageStats{
		Path:          "/tmp/plume.db",
		SizeBytes:     2048,
		SessionCount:  3,
		ArchivedCount: 1,
		MessageCount:  12,
	}
	host := &Host{}
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	m := locales.In("zh-Hans")

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.ScrollView().Key("storage-test-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(16)).Children(func() {
				BuildStoragePage(a, host, m)
			})
		})
		BuildStorageAndArchiveConfirmDialogs(a, host)
	}, 920, 1200)
	tester.Frame()

	// 模拟打开存储清理确认弹窗并点击取消，验证响应式挂载卸载与信号干净度。
	a.MainWindow().Confirms.StoragePurge = &state.StoragePurgeConfirmState{Days: 30}
	a.Signals.Notify(kit.DomainOverlays)
	tester.Frame()
	if _, ok := tester.Find(m.SettingsStoragePurgeConfirmTitle()); !ok {
		t.Fatalf("确认弹窗未渲染：%v", tester.Texts())
	}
	if err := tester.Click(m.CommonCancel()); err != nil {
		t.Fatalf("点击确认弹窗取消失败：%v", err)
	}
	tester.Frame()
	if a.MainWindow().Confirms.StoragePurge != nil {
		t.Fatalf("取消后应清空 StoragePurgeConfirm")
	}
	assertCleanSignals(t, tester)
}
