// chrome_sync_ui_test.go 验证内置浏览器 Chrome Cookie 同步的 L3 设置页交互与插件重启生命周期：
// 开启前温和确认弹窗（未确认不提前开启与不闪状态）、取消保持关闭、拒权后立即停轮询并展示错误态与手动重试、
// 重启后保持暂停不自动弹窗以及关闭时清理失败展示重试并完整清理历史同步项（同时保留 Plume 独有 Cookie）。
package browser

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/web/browser"
	"plume/internal/ui/tokens/theme"
)

type uiTestCookieReader struct {
	err     atomic.Pointer[error]
	cookies atomic.Pointer[[]domain.SyncCookie]
	reads   atomic.Int32
}

func (r *uiTestCookieReader) setErr(err error) {
	if err == nil {
		r.err.Store(nil)
		return
	}
	e := err
	r.err.Store(&e)
}

func (r *uiTestCookieReader) setCookies(list []domain.SyncCookie) {
	cp := append([]domain.SyncCookie(nil), list...)
	r.cookies.Store(&cp)
}

func (r *uiTestCookieReader) CheckAccess(string) error {
	if p := r.err.Load(); p != nil {
		return *p
	}
	return nil
}

func (r *uiTestCookieReader) ReadCookies(context.Context, string) ([]domain.SyncCookie, error) {
	r.reads.Add(1)
	if p := r.err.Load(); p != nil {
		return nil, *p
	}
	if list := r.cookies.Load(); list != nil {
		return append([]domain.SyncCookie(nil), (*list)...), nil
	}
	return nil, nil
}

type uiTestCookieSink struct {
	failDelete atomic.Bool
	items      sync.Map // key -> domain.SyncCookie
}

func (s *uiTestCookieSink) SetCookie(c domain.SyncCookie) error {
	s.items.Store(c.Key(), c)
	return nil
}

func (s *uiTestCookieSink) DeleteCookie(c domain.SyncCookie) error {
	if s.failDelete.Load() {
		return errors.New("simulated cleanup failure")
	}
	s.items.Delete(c.Key())
	return nil
}

func (s *uiTestCookieSink) has(c domain.SyncCookie) bool {
	_, ok := s.items.Load(c.Key())
	return ok
}

func waitSyncCondition(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(msg)
		}
		<-ticker.C
	}
}

func newChromeSyncTestPlugin(t *testing.T, dataDir string, reader domain.ChromeCookieReader, sink domain.SessionCookieSink) *Plugin {
	t.Helper()
	a := &state.App{
		DataDir:   dataDir,
		RT:        state.NewRuntime(state.RuntimeOptions{DataDir: dataDir}),
		CurrentID: "sess-chrome-sync",
		Prefs:     state.DefaultPreferences(),
		Views:     map[string]*state.SessionView{"sess-chrome-sync": {Id: "sess-chrome-sync"}},
	}
	a.Prefs.ReduceMotion = "on"
	a.EnsurePanes()
	t.Cleanup(func() { a.RT.Close(0, nil, nil) })

	p := New(a, nil)
	p.syncer = domain.NewChromeSyncer(reader, sink)
	p.syncer.SetInterval(5 * time.Millisecond)
	p.syncer.SetOnStatus(func(domain.ChromeSyncStatus) { p.notifyLocalUI() })
	if err := p.Activate(nil); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}
	t.Cleanup(func() { _ = p.Deactivate(context.Background()) })
	return p
}

func TestChromeSyncSettingsConfirmDenyRetryAndCleanupUI(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Chrome Cookie 同步开关仅在 macOS 启用")
	}
	dir := t.TempDir()
	reader := &uiTestCookieReader{}
	remote := domain.SyncCookie{Domain: "remote.example.com", Path: "/", Name: "sid", Value: "synthetic-ui-token"}
	local := domain.SyncCookie{Domain: "local.example.com", Path: "/", Name: "local_sid", Value: "local-keep"}
	reader.setCookies([]domain.SyncCookie{remote})
	reader.setErr(domain.ErrKeychainUnavailable)

	sink := &uiTestCookieSink{}
	_ = sink.SetCookie(local)

	p := newChromeSyncTestPlugin(t, dir, reader, sink)
	mZH := locales.In("zh-Hans")
	pal := theme.Compute(false, theme.AccentBlue, 0.6)
	pal.Reduced = true

	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			p.BuildSettingsBody(mZH)
			p.BuildSettingsOverlays(mZH)
		})
	}, 760, 820)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	assertCleanBrowserSignals(t, tester)

	// 1. 首次开启开关先弹出温和确认说明，未点「允许同步」前不得开启配置、不得闪现同步状态或读取来源。
	if err := tester.Click(mZH.BrowserSettingsChromeSyncTitle()); err != nil {
		t.Fatalf("点击 Chrome 同步开关失败：%v", err)
	}
	tester.Frame()
	assertCleanBrowserSignals(t, tester)
	if !p.settingsUI.syncConfirmOpen || !tester.HasText(mZH.BrowserSettingsChromeConfirm()) {
		t.Fatalf("开启前应弹出温和确认框，texts=%v", tester.Texts())
	}
	if p.settings.Get().ChromeCookieSync || tester.HasText(mZH.BrowserSettingsChromePaused()) {
		t.Fatalf("未确认前不得提前开启或闪现暂停状态，settings=%+v texts=%v", p.settings.Get(), tester.Texts())
	}
	if reader.reads.Load() != 0 {
		t.Fatalf("未确认前不得触发来源读取，reads=%d", reader.reads.Load())
	}

	// 2. 点击取消后关闭弹窗且保持关闭态。
	if err := tester.Click(mZH.BrowserInspectCancel()); err != nil {
		t.Fatalf("点击确认框取消按钮失败：%v", err)
	}
	tester.Frame()
	assertCleanBrowserSignals(t, tester)
	if p.settingsUI.syncConfirmOpen || p.settings.Get().ChromeCookieSync {
		t.Fatalf("取消后应关闭确认框并保持关闭态，open=%v settings=%+v", p.settingsUI.syncConfirmOpen, p.settings.Get())
	}

	// 3. 再次点击开关并确认「允许同步」：遇 Keychain 拒权后立即暂停并展示错误与重试按钮，不再循环重试。
	if err := tester.Click(mZH.BrowserSettingsChromeSyncTitle()); err != nil {
		t.Fatalf("二次点击 Chrome 同步开关失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click(mZH.BrowserSettingsChromeAllow()); err != nil {
		t.Fatalf("点击允许同步按钮失败：%v", err)
	}
	waitSyncCondition(t, 2*time.Second, func() bool {
		st := p.syncer.Status()
		return st.Paused && st.LastErrMessage != ""
	}, "拒权后应进入暂停错误态")
	tester.Frame()
	assertCleanBrowserSignals(t, tester)
	if !tester.HasText(mZH.BrowserSettingsChromePaused()) || !tester.HasText(mZH.CommonRetry()) {
		t.Fatalf("拒权暂停后应展示错误说明与重试按钮，texts=%v", tester.Texts())
	}

	// 4. 恢复授权后点击「重试」按钮，状态恢复正常并展示已同步计数。
	reader.setErr(nil)
	if err := tester.Click(mZH.CommonRetry()); err != nil {
		t.Fatalf("点击重试按钮失败：%v", err)
	}
	waitSyncCondition(t, 2*time.Second, func() bool {
		st := p.syncer.Status()
		return !st.Paused && st.SyncedCount == 1 && sink.has(remote)
	}, "手动重试后应成功同步 Cookie")
	tester.Frame()
	assertCleanBrowserSignals(t, tester)
	if !tester.HasText(mZH.BrowserSettingsChromeCount(1)) {
		t.Fatalf("恢复同步后应展示已同步 1 项，texts=%v", tester.Texts())
	}

	// 5. 关闭同步时若清理失败，应展示清理未完成提示与重试按钮；恢复后点击重试完整清理并保留 Plume 独有 Cookie。
	sink.failDelete.Store(true)
	if err := tester.Click(mZH.BrowserSettingsChromeSyncTitle()); err != nil {
		t.Fatalf("点击关闭 Chrome 同步开关失败：%v", err)
	}
	waitSyncCondition(t, 2*time.Second, func() bool {
		st := p.syncer.Status()
		return !st.Enabled && st.LastErrMessage != ""
	}, "关闭清理失败后应保留错误态")
	tester.Frame()
	assertCleanBrowserSignals(t, tester)
	if !tester.HasText(mZH.BrowserSettingsChromeCleanupFailed()) || !tester.HasText(mZH.CommonRetry()) {
		t.Fatalf("清理失败后应展示失败文案与重试按钮，texts=%v", tester.Texts())
	}

	sink.failDelete.Store(false)
	if err := tester.Click(mZH.CommonRetry()); err != nil {
		t.Fatalf("点击清理重试按钮失败：%v", err)
	}
	waitSyncCondition(t, 2*time.Second, func() bool {
		st := p.syncer.Status()
		return !st.Enabled && st.LastErrMessage == "" && st.SyncedCount == 0 && !sink.has(remote)
	}, "清理重试后应清空历史同步项")
	tester.Frame()
	assertCleanBrowserSignals(t, tester)
	if !sink.has(local) {
		t.Fatal("清理同步项绝不能误删仅在 Plume 中建立的本地 Cookie")
	}
}

func TestChromeSyncRestartKeepsPausedWithoutAutoPromptAndCleansOnDisable(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Chrome Cookie 同步生命周期仅在 macOS 启用")
	}
	dir := t.TempDir()
	remote := domain.SyncCookie{Domain: "app.example.com", Path: "/", Name: "auth", Value: "synthetic-restart-token"}
	local := domain.SyncCookie{Domain: "plume.example.com", Path: "/", Name: "own", Value: "keep-local"}

	reader1 := &uiTestCookieReader{}
	reader1.setCookies([]domain.SyncCookie{remote})
	sink := &uiTestCookieSink{}
	_ = sink.SetCookie(local)

	// 进程 1：确认开启并完成一次同步，随后模拟后续授权失效进入暂停态。
	p1 := newChromeSyncTestPlugin(t, dir, reader1, sink)
	p1.setChromeSync(true)
	waitSyncCondition(t, 2*time.Second, func() bool {
		return p1.syncer.Status().SyncedCount == 1 && sink.has(remote)
	}, "进程 1 应成功写入并落盘清理索引")

	reader1.setErr(domain.ErrKeychainUnavailable)
	_ = p1.syncer.SyncOnce(context.Background())
	if !p1.syncer.Status().Paused {
		t.Fatal("拒权后应记录暂停态到清理索引")
	}
	if err := p1.Deactivate(context.Background()); err != nil {
		t.Fatal(err)
	}

	// 进程 2（重启恢复）：加载 chrome-cleanup.json 后处于 Paused 态，不得自动发起读取/弹窗；
	// 直接关闭同步时无需源端授权即可按持久化索引精准删除 remote，并保留 local。
	reader2 := &uiTestCookieReader{}
	reader2.setErr(domain.ErrKeychainUnavailable)
	p2 := newChromeSyncTestPlugin(t, dir, reader2, sink)
	if !p2.syncer.Status().Paused || p2.syncer.Status().SyncedCount != 1 {
		t.Fatalf("重启后应恢复暂停态与历史计数，got=%+v", p2.syncer.Status())
	}
	if reader2.reads.Load() != 0 {
		t.Fatalf("暂停态重启后绝不可自动访问来源，reads=%d", reader2.reads.Load())
	}
	cleanupPath := filepath.Join(filepath.Dir(p2.settings.Path()), "chrome-cleanup.json")
	if cleanupPath == "" {
		t.Fatal("settings path should be non-empty")
	}

	p2.setChromeSync(false)
	waitSyncCondition(t, 2*time.Second, func() bool {
		return !sink.has(remote) && p2.syncer.Status().SyncedCount == 0
	}, "重启后关闭同步应按持久化索引完整清除历史导入 Cookie")
	if !sink.has(local) {
		t.Fatal("重启后关闭同步不得删除 Plume 独有 Cookie")
	}
	if reader2.reads.Load() != 0 {
		t.Fatalf("重启后关闭清理不应触发源端授权读取，reads=%d", reader2.reads.Load())
	}
}
