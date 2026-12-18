// updater_dialog_test.go 验证双语更新日志按界面语言（zh-Hans / en）切分，
// 以及独立更新对话框的完整交互流（下载并安装、进度条、取消、错误重试、立即重启）。
package updater

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/ui/tokens/theme"
)

func TestSelectReleaseNotesForLocaleAndCurrentVersion(t *testing.T) {
	bilingualComment := "<!-- lang:zh-Hans -->\n- 修复问题 A\n<!-- lang:en -->\n- Fix issue A"
	if got := SelectReleaseNotesForLocale(bilingualComment, "zh-Hans"); got != "- 修复问题 A" {
		t.Fatalf("zh-Hans 切分失败：%q", got)
	}
	if got := SelectReleaseNotesForLocale(bilingualComment, "en-US"); got != "- Fix issue A" {
		t.Fatalf("en 切分失败：%q", got)
	}

	bilingualHeading := "## 中文\n- 亮点一\n\n## English\n- Highlight 1"
	if got := SelectReleaseNotesForLocale(bilingualHeading, "zh-CN"); got != "- 亮点一" {
		t.Fatalf("标题分段中文切分失败：%q", got)
	}
	if got := SelectReleaseNotesForLocale(bilingualHeading, "en"); got != "- Highlight 1" {
		t.Fatalf("标题分段英文切分失败：%q", got)
	}

	bilingualHR := "- 支持独立主题\n---\n- Independent themes"
	if got := SelectReleaseNotesForLocale(bilingualHR, "zh-Hans"); got != "- 支持独立主题" {
		t.Fatalf("分隔线中文切分失败：%q", got)
	}
	if got := SelectReleaseNotesForLocale(bilingualHR, "en"); got != "- Independent themes" {
		t.Fatalf("分隔线英文切分失败：%q", got)
	}

	zhCur := CurrentVersionReleaseNotes("0.1.0", "zh-Hans")
	enCur := CurrentVersionReleaseNotes("0.1.0", "en")
	if zhCur == "" || enCur == "" || zhCur == enCur {
		t.Fatalf("历史版本中英文更新说明应分别返回对应语言内容：zh=%q en=%q", zhCur, enCur)
	}
	zh020 := CurrentVersionReleaseNotes("0.2.0", "zh-Hans")
	en020 := CurrentVersionReleaseNotes("0.2.0", "en")
	if !strings.Contains(zh020, "Arc UI") || !strings.Contains(zh020, "about:blank") || !strings.Contains(en020, "Redesigned Marketplace") || zh020 == en020 {
		t.Fatalf("v0.2.0 中英文更新说明应分别返回对应语言内容：zh=%q en=%q", zh020, en020)
	}
	zh030 := CurrentVersionReleaseNotes("0.3.0", "zh-Hans")
	en030 := CurrentVersionReleaseNotes("0.3.0", "en")
	if !strings.Contains(zh030, "交互动效") || !strings.Contains(zh030, "可信来源") || !strings.Contains(en030, "Interaction Motion") || zh030 == en030 {
		t.Fatalf("v0.3.0 中英文更新说明应分别返回对应语言内容：zh=%q en=%q", zh030, en030)
	}
	zh031 := CurrentVersionReleaseNotes("0.3.1", "zh-Hans")
	en031 := CurrentVersionReleaseNotes("0.3.1", "en")
	if !strings.Contains(zh031, "增量更新") || !strings.Contains(zh031, "自激震荡") || !strings.Contains(en031, "delta OTA") || zh031 == en031 {
		t.Fatalf("v0.3.1 中英文更新说明应分别返回对应语言内容：zh=%q en=%q", zh031, en031)
	}
	zh034 := CurrentVersionReleaseNotes("0.3.4", "zh-Hans")
	en034 := CurrentVersionReleaseNotes("0.3.4", "en")
	if !strings.Contains(zh034, "单轨受控启动") || !strings.Contains(zh034, "全宽代码块顶栏") || !strings.Contains(en034, "Unified controlled launch") || zh034 == en034 {
		t.Fatalf("v0.3.4 中英文更新说明应分别返回对应语言内容：zh=%q en=%q", zh034, en034)
	}
	zh036 := CurrentVersionReleaseNotes("0.3.6", "zh-Hans")
	en036 := CurrentVersionReleaseNotes("0.3.6", "en")
	if !strings.Contains(zh036, "阅读排版") || !strings.Contains(zh036, "防误触") || !strings.Contains(en036, "Reading & Typography") || zh036 == en036 {
		t.Fatalf("v0.3.6 中英文更新说明应分别返回对应语言内容：zh=%q en=%q", zh036, en036)
	}
	zh037 := CurrentVersionReleaseNotes("0.3.7", "zh-Hans")
	en037 := CurrentVersionReleaseNotes("0.3.7", "en")
	if !strings.Contains(zh037, "Word / PPT") || !strings.Contains(zh037, "定时任务") || !strings.Contains(en037, "Word & PPT") || zh037 == en037 {
		t.Fatalf("v0.3.7 中英文更新说明应分别返回对应语言内容：zh=%q en=%q", zh037, en037)
	}
	zh038 := CurrentVersionReleaseNotes("0.3.8", "zh-Hans")
	en038 := CurrentVersionReleaseNotes("0.3.8", "en")
	if !strings.Contains(zh038, "v2.6") || !strings.Contains(zh038, "独立工作树") || !strings.Contains(en038, "Plugin API v2.6") || !strings.Contains(en038, "Strict worktree isolation") || zh038 == en038 {
		t.Fatalf("v0.3.8 中英文更新说明应分别返回对应语言内容：zh=%q en=%q", zh038, en038)
	}
	zh039 := CurrentVersionReleaseNotes("0.3.9", "zh-Hans")
	en039 := CurrentVersionReleaseNotes("0.3.9", "en")
	if !strings.Contains(zh039, "工具摘要胶囊") || !strings.Contains(zh039, "文件引用图标") || !strings.Contains(en039, "optical centering") || !strings.Contains(en039, "Inline file-link icon") || zh039 == en039 {
		t.Fatalf("v0.3.9 中英文更新说明应分别返回对应语言内容：zh=%q en=%q", zh039, en039)
	}
}

type dialogFakeRelease struct {
	version   string
	notes     string
	installFn func(ctx context.Context, progress func(downloaded, total int64)) error
}

func (r dialogFakeRelease) Version() string { return r.version }
func (r dialogFakeRelease) Notes() string   { return r.notes }
func (r dialogFakeRelease) Install(ctx context.Context, progress func(downloaded, total int64)) error {
	return r.installFn(ctx, progress)
}

type fakeUpdater struct {
	relaunchMu     sync.Mutex
	relaunchCalled int
}

func (f *fakeUpdater) Enabled() bool                                      { return true }
func (f *fakeUpdater) Check(context.Context) (state.UpdateRelease, error) { return nil, nil }
func (f *fakeUpdater) Relaunch() {
	f.relaunchMu.Lock()
	f.relaunchCalled++
	f.relaunchMu.Unlock()
}
func (f *fakeUpdater) Relaunched() int {
	f.relaunchMu.Lock()
	defer f.relaunchMu.Unlock()
	return f.relaunchCalled
}

func TestUpdateDialogDownloadCancelRetryAndRelaunch(t *testing.T) {
	var mu sync.Mutex
	var pendingUpdates []func()
	flushUpdates := func() {
		for {
			mu.Lock()
			if len(pendingUpdates) == 0 {
				mu.Unlock()
				return
			}
			batch := pendingUpdates
			pendingUpdates = nil
			mu.Unlock()
			for _, fn := range batch {
				fn()
			}
		}
	}

	startedCh := make(chan struct{}, 2)
	attempt := 0
	rel := dialogFakeRelease{
		version: "0.2.0",
		notes:   "<!-- lang:zh-Hans -->\n- 新版本中文亮点\n<!-- lang:en -->\n- New release English highlight",
		installFn: func(ctx context.Context, progress func(downloaded, total int64)) error {
			mu.Lock()
			attempt++
			cur := attempt
			mu.Unlock()
			progress(5*1024*1024, 10*1024*1024)
			startedCh <- struct{}{}
			switch cur {
			case 1:
				<-ctx.Done()
				return ctx.Err()
			case 2:
				return errors.New("network interrupted")
			default:
				progress(10*1024*1024, 10*1024*1024)
				return nil
			}
		},
	}

	upd := &fakeUpdater{}
	a := &state.App{
		RT: state.NewRuntime(state.RuntimeOptions{
			Dispatch: func(fn func()) {
				mu.Lock()
				pendingUpdates = append(pendingUpdates, fn)
				mu.Unlock()
			},
		}),
		Prefs: state.DefaultPreferences(),
	}
	t.Cleanup(func() { a.RT.Close(time.Second, nil, nil) })
	a.Host.Updater = upd
	a.HostRuntime.Upd = state.UpdateState{
		Status:  state.UpdateAvailable,
		Version: rel.version,
		Notes:   rel.notes,
		Release: rel,
	}

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	OpenUpdateDialog(a)
	defer CloseUpdateDialog(a)
	flushUpdates()
	if !IsUpdateDialogOpen(a) {
		t.Fatal("OpenUpdateDialog 后应处于打开状态")
	}

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildUpdateDialog(a, nil)
	}, 900, 680)
	tester.Frame()

	// 1. 可更新态：展示新版本号、中文更新日志与「下载并安装」。
	allText := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(allText, "0.2.0") || !strings.Contains(allText, "新版本中文亮点") || strings.Contains(allText, "English highlight") {
		t.Fatalf("更新弹窗应展示新版本号与当前语言日志：%s", allText)
	}
	if err := tester.Click("下载并安装"); err != nil {
		t.Fatalf("点击下载并安装失败：%v", err)
	}
	select {
	case <-startedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待下载启动超时")
	}
	flushUpdates()
	tester.Frame()

	// 2. 下载中：展示进度条与「取消」按钮，点击取消回到可安装态。
	if a.HostRuntime.Upd.Status != state.UpdateDownloading {
		t.Fatalf("应进入下载中状态，实际=%v", a.HostRuntime.Upd.Status)
	}
	if err := tester.Click("取消"); err != nil {
		t.Fatalf("下载中应显示取消按钮：%v", err)
	}
	waitUntil(t, func() bool {
		flushUpdates()
		return a.HostRuntime.Upd.Status == state.UpdateAvailable
	})
	tester.Frame()

	// 3. 第二次点击下载触发失败，应展示错误与「重试」按钮；点击重试成功进入就绪态。
	if err := tester.Click("下载并安装"); err != nil {
		t.Fatalf("再次点击下载并安装失败：%v", err)
	}
	select {
	case <-startedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待第二次下载超时")
	}
	waitUntil(t, func() bool {
		flushUpdates()
		return a.HostRuntime.Upd.Status == state.UpdateError
	})
	tester.Frame()
	if err := tester.Click("重试"); err != nil {
		t.Fatalf("错误态应显示重试按钮：%v", err)
	}
	select {
	case <-startedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待重试下载超时")
	}
	waitUntil(t, func() bool {
		flushUpdates()
		return a.HostRuntime.Upd.Status == state.UpdateReady
	})
	tester.Frame()

	// 4. 就绪态点击「重启后更新」应先弹二次确认弹窗，确认后才调用 Relaunch。
	if err := tester.Click("重启后更新"); err != nil {
		t.Fatalf("就绪态应显示重启后更新按钮：%v", err)
	}
	flushUpdates()
	tester.Frame()
	if !IsRelaunchConfirmOpen(a) || upd.Relaunched() != 0 {
		t.Fatalf("点击重启后更新应先弹二次确认且尚未重启：confirm=%v relaunched=%d", IsRelaunchConfirmOpen(a), upd.Relaunched())
	}
	if err := tester.Click("确认重启并更新"); err != nil {
		t.Fatalf("二次确认弹窗应显示确认重启并更新按钮：%v", err)
	}
	flushUpdates()
	tester.Frame()
	if upd.Relaunched() != 1 {
		t.Fatalf("点击确认重启并更新应调用 Relaunch 1 次，实际=%d", upd.Relaunched())
	}

	// 5. 重新打开主更新对话框后按 Esc 关闭。
	OpenUpdateDialog(a)
	flushUpdates()
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	flushUpdates()
	tester.Frame()
	if IsUpdateDialogOpen(a) {
		t.Fatal("按 Esc 后更新对话框应关闭")
	}
	assertNoReactiveViolations(t, tester)
}

func TestUpdateDialogPausedStateRendersResumeAndCancel(t *testing.T) {
	a := &state.App{Prefs: state.DefaultPreferences()}
	a.HostRuntime.Upd = state.UpdateState{
		Status:     state.UpdatePaused,
		Version:    "0.3.0",
		Downloaded: 5 * 1024 * 1024,
		Total:      10 * 1024 * 1024,
	}
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	OpenUpdateDialog(a)
	defer CloseUpdateDialog(a)
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildUpdateDialog(a, nil)
	}, 900, 680)
	tester.Frame()
	if !tester.HasText("继续") || !tester.HasText("取消") {
		t.Fatalf("暂停态更新弹窗应渲染继续与取消按钮，texts=%q", tester.Texts())
	}
	assertNoReactiveViolations(t, tester)
}

func assertNoReactiveViolations(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("检测到 Untracked 信号读取: %v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("检测到 OwnedWrites 违规写入: %v", w)
	}
	if sf := tester.StaticEffects(); len(sf) > 0 {
		t.Fatalf("检测到 StaticEffects 死监听: %v", sf)
	}
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if cond() {
			return
		}
		select {
		case <-deadline:
			t.Fatal("等待异步更新状态超时")
		case <-ticker.C:
		}
	}
}
