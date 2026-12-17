// settings_fda_test.go 无头回归测试浏览器设置页 macOS Chrome 登录态同步的 FDA 权限引导、
// 授权完成后自动重试、原始英文协议报错拦截、防循环保护以及引导竞态/卸载安全。
package browser

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/permissionflow"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func init() {
	// 因为单元测试严禁拉起真实 macOS 系统设置窗口，所以包内测试默认注入无副作用桩函数。
	setFDAGuideRunnerForTest(func(context.Context, permissionflow.Permission, permissionflow.GuideOptions) (permissionflow.Status, error) {
		return permissionflow.Denied, nil
	})
}

type fdaGuideInvocation struct {
	ctx  context.Context
	perm permissionflow.Permission
	opts permissionflow.GuideOptions
}

func installTestFDAGuide(t *testing.T, fn fdaGuideFunc) {
	t.Helper()
	prev := setFDAGuideRunnerForTest(fn)
	t.Cleanup(func() {
		setFDAGuideRunnerForTest(prev)
	})
}

func waitFDAGuideCall(t *testing.T, ch <-chan fdaGuideInvocation) fdaGuideInvocation {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case got := <-ch:
		return got
	case <-timer.C:
		t.Fatal("timed out waiting for permissionflow.Guide call")
		return fdaGuideInvocation{}
	}
}

func pumpUntil(t *testing.T, tt *ui.Tester, desc string, cond func() bool) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		tt.Frame()
		if cond() {
			return
		}
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s; texts=%v", desc, tt.Texts())
		case <-ticker.C:
		}
	}
}

func assertNoRawSyncProtocolLeak(t *testing.T, texts []string) {
	t.Helper()
	joined := strings.Join(texts, "\n")
	for _, needle := range []string{"permission_denied", "webhost:", "Full Disk Access", "Keychain unavailable"} {
		if strings.Contains(joined, needle) {
			t.Fatalf("unexpected raw protocol error %q leaked into UI texts=%v", needle, texts)
		}
	}
}

func TestBrowserSettingsEnableChromeSyncAutoGuidesFDAAndAutoRetriesOnGrant(t *testing.T) {
	h := newSettingsTestHarness()
	h.state.ChromeProfiles = []pluginapi.BrowserChromeProfileView{}
	palSig := ui.NewSignal(settingsTestLightPalette())
	view := h.makeView(t)
	mZH := locales.In("zh-Hans")

	guideCalls := make(chan fdaGuideInvocation, 4)
	releaseGuide := make(chan permissionflow.Status, 1)
	var guideCount atomic.Int32
	installTestFDAGuide(t, func(ctx context.Context, perm permissionflow.Permission, opts permissionflow.GuideOptions) (permissionflow.Status, error) {
		guideCount.Add(1)
		guideCalls <- fdaGuideInvocation{ctx: ctx, perm: perm, opts: opts}
		select {
		case st := <-releaseGuide:
			return st, nil
		case <-ctx.Done():
			return permissionflow.Denied, ctx.Err()
		}
	})

	var uiCtx *ui.Context
	tt := ui.NewTester(func() {
		uiCtx = ui.Current()
		theme.Bind(palSig)
		BuildSettings(view)
	}, 760, 920)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. 开启开关并点击「允许同步」：update 尚未回报 NeedsFDA 时不提前弹窗。
	settingsTestClickByName(t, tt, mZH.BrowserSettingsChromeSyncTitle(), ui.RoleSwitch)
	tt.Frame()
	if err := tt.Click(mZH.BrowserSettingsChromeAllow()); err != nil {
		t.Fatalf("click allow sync failed: %v", err)
	}
	tt.Frame()
	if guideCount.Load() != 0 {
		t.Fatalf("guide should wait for NeedsFDA status before launching, got count=%d", guideCount.Load())
	}

	// 2. 宿主后台首次探测返回 NeedsFDA：自动拉起带应用名 Plume 的系统设置授权引导。
	h.state.ChromeSyncStatus = &pluginapi.BrowserChromeSyncStatusView{
		Supported:      true,
		Enabled:        true,
		NeedsFDA:       true,
		Paused:         true,
		LastErrMessage: "browser: macOS Full Disk Access permission required to read Chrome cookies",
	}
	uiCtx.Post(h.emitUpdated)
	tt.Frame()
	tt.Frame()

	call := waitFDAGuideCall(t, guideCalls)
	if call.perm != permissionflow.FullDiskAccess || call.opts.Name != "Plume" {
		t.Fatalf("expected FullDiskAccess guide with Name=Plume, got perm=%v opts=%+v", call.perm, call.opts)
	}

	// 重复收到 NeedsFDA 刷新不应重复拉起引导。
	uiCtx.Post(h.emitUpdated)
	tt.Frame()
	tt.Frame()
	if guideCount.Load() != 1 {
		t.Fatalf("duplicate NeedsFDA refresh must not re-open guide, got count=%d", guideCount.Load())
	}

	// 3. 授权完成返回 Granted：自动触发一次带手势的 sync_chrome，并补拉空的 Chrome Profiles。
	h.onSyncChrome = func(st *pluginapi.BrowserSettingsView) {
		st.ChromeProfiles = []pluginapi.BrowserChromeProfileView{
			{Dir: "Default", DisplayName: "Personal", Active: true, HasCookies: true},
		}
		st.ChromeSyncStatus = &pluginapi.BrowserChromeSyncStatusView{
			Supported:      true,
			Enabled:        true,
			NeedsFDA:       false,
			Paused:         false,
			SyncedCount:    3,
			LastSyncAtUnix: 1797510500,
			ActiveProfile:  "Default",
		}
	}
	releaseGuide <- permissionflow.Granted

	pumpUntil(t, tt, "post-grant auto sync_chrome completion", func() bool {
		return tt.HasText(mZH.BrowserSettingsChromeCount(3))
	})
	var foundSync bool
	for _, req := range h.settingsCalls {
		if req.Op == "sync_chrome" && req.GestureToken == "gest-sync_chrome" {
			foundSync = true
			break
		}
	}
	if !foundSync {
		t.Fatalf("expected automatic sync_chrome with gesture token after FDA grant, calls=%+v", h.settingsCalls)
	}
	if tt.HasText(mZH.BrowserSettingsChromeFdaNeeded()) {
		t.Fatalf("FDA hint should clear after auto sync succeeds, texts=%v", tt.Texts())
	}
	assertNoRawSyncProtocolLeak(t, tt.Texts())
	assertCleanSettingsSignals(t, tt)
}

func TestBrowserSettingsFDAGuideSkippedOnMountAndSuccessfulEnable(t *testing.T) {
	var guideCount atomic.Int32
	installTestFDAGuide(t, func(context.Context, permissionflow.Permission, permissionflow.GuideOptions) (permissionflow.Status, error) {
		guideCount.Add(1)
		return permissionflow.Denied, nil
	})

	// 1. 打开设置页时若历史状态已为 NeedsFDA，仅展示提示按钮，不主动抢焦打开系统设置。
	hMount := newSettingsTestHarness()
	hMount.state.ChromeCookieSync = true
	hMount.state.ChromeSyncConfirmed = true
	hMount.state.ChromeSyncStatus = &pluginapi.BrowserChromeSyncStatusView{
		Supported: true,
		Enabled:   true,
		NeedsFDA:  true,
		Paused:    true,
	}
	palSig := ui.NewSignal(settingsTestLightPalette())
	ttMount := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildSettings(hMount.makeView(t))
	}, 760, 920)
	t.Cleanup(ttMount.Close)
	ttMount.SetLocale("zh-Hans")
	ttMount.Frame()
	ttMount.Frame()
	if guideCount.Load() != 0 {
		t.Fatalf("mounting settings with existing NeedsFDA must not auto-open guide, got %d", guideCount.Load())
	}
	assertCleanSettingsSignals(t, ttMount)

	// 2. 开启同步后首次同步成功（LastSyncAtUnix 推进）应解除自动引导意向，后续状态变化不再自动弹窗。
	hOK := newSettingsTestHarness()
	mZH := locales.In("zh-Hans")
	var uiCtx *ui.Context
	ttOK := ui.NewTester(func() {
		uiCtx = ui.Current()
		theme.Bind(palSig)
		BuildSettings(hOK.makeView(t))
	}, 760, 920)
	t.Cleanup(ttOK.Close)
	ttOK.SetLocale("zh-Hans")
	ttOK.Frame()
	ttOK.Frame()

	settingsTestClickByName(t, ttOK, mZH.BrowserSettingsChromeSyncTitle(), ui.RoleSwitch)
	ttOK.Frame()
	if err := ttOK.Click(mZH.BrowserSettingsChromeAllow()); err != nil {
		t.Fatalf("click allow sync failed: %v", err)
	}
	ttOK.Frame()

	hOK.state.ChromeSyncStatus = &pluginapi.BrowserChromeSyncStatusView{
		Supported:      true,
		Enabled:        true,
		SyncedCount:    2,
		LastSyncAtUnix: 1797510500,
	}
	uiCtx.Post(hOK.emitUpdated)
	ttOK.Frame()
	ttOK.Frame()

	hOK.state.ChromeSyncStatus = &pluginapi.BrowserChromeSyncStatusView{
		Supported:      true,
		Enabled:        true,
		NeedsFDA:       true,
		Paused:         true,
		LastSyncAtUnix: 1797510500,
	}
	uiCtx.Post(hOK.emitUpdated)
	ttOK.Frame()
	ttOK.Frame()

	if guideCount.Load() != 0 {
		t.Fatalf("disarmed auto-guide after successful sync must not trigger later, got %d", guideCount.Load())
	}
	assertCleanSettingsSignals(t, ttOK)
}

func TestBrowserSettingsRetryChromeSyncFDAErrorHidesRawProtocolAndGuidesWithoutLoop(t *testing.T) {
	h := newSettingsTestHarness()
	h.state.ChromeCookieSync = true
	h.state.ChromeSyncConfirmed = true
	h.state.ChromeSyncStatus = &pluginapi.BrowserChromeSyncStatusView{
		Supported:      true,
		Enabled:        true,
		NeedsFDA:       true,
		Paused:         true,
		LastErrMessage: "browser: macOS Full Disk Access permission required to read Chrome cookies",
	}
	palSig := ui.NewSignal(settingsTestLightPalette())
	view := h.makeView(t)
	mZH := locales.In("zh-Hans")

	guideCalls := make(chan fdaGuideInvocation, 4)
	releaseGuide := make(chan permissionflow.Status, 1)
	var guideCount atomic.Int32
	installTestFDAGuide(t, func(ctx context.Context, perm permissionflow.Permission, opts permissionflow.GuideOptions) (permissionflow.Status, error) {
		guideCount.Add(1)
		guideCalls <- fdaGuideInvocation{ctx: ctx, perm: perm, opts: opts}
		select {
		case st := <-releaseGuide:
			return st, nil
		case <-ctx.Done():
			return permissionflow.Denied, ctx.Err()
		}
	})

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildSettings(view)
	}, 760, 920)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	rawFDAErr := errors.New("permission_denied: webhost: permission denied: browser: macOS Full Disk Access permission required to read Chrome cookies")
	h.nextSyncErr = rawFDAErr
	if err := tt.Click(mZH.CommonRetry()); err != nil {
		t.Fatalf("click retry failed: %v", err)
	}
	tt.Frame()
	tt.Frame()

	// 顶部不得裸露英文协议串，底部保持中文提示，同时主动拉起系统设置授权引导。
	assertNoRawSyncProtocolLeak(t, tt.Texts())
	if !tt.HasText(mZH.BrowserSettingsChromeFdaNeeded()) || !tt.HasText(mZH.BrowserSettingsChromePaused()) {
		t.Fatalf("expected localized FDA and paused hints preserved, texts=%v", tt.Texts())
	}
	call := waitFDAGuideCall(t, guideCalls)
	if call.perm != permissionflow.FullDiskAccess || call.opts.Name != "Plume" {
		t.Fatalf("expected retry FDA error to launch FullDiskAccess guide for Plume, got %+v", call)
	}

	// 授权返回 Granted 后若自动重试依然返回 FDA 错误，必须停止循环弹窗并仅展示本地化暂停提示。
	h.nextSyncErr = rawFDAErr
	syncCountBefore := countSettingsOp(h.settingsCalls, "sync_chrome")
	releaseGuide <- permissionflow.Granted

	pumpUntil(t, tt, "post-guide retry attempt", func() bool {
		return countSettingsOp(h.settingsCalls, "sync_chrome") > syncCountBefore
	})
	tt.Frame()
	assertNoRawSyncProtocolLeak(t, tt.Texts())
	if guideCount.Load() != 1 {
		t.Fatalf("post-guide retry FDA failure must not loop opening guide, got count=%d", guideCount.Load())
	}
	assertCleanSettingsSignals(t, tt)
}

func TestBrowserSettingsRetryChromeSyncNonFDAErrorLocalizedWithoutFDAGuide(t *testing.T) {
	h := newSettingsTestHarness()
	h.state.ChromeCookieSync = true
	h.state.ChromeSyncConfirmed = true
	h.state.ChromeSyncStatus = &pluginapi.BrowserChromeSyncStatusView{
		Supported: true,
		Enabled:   true,
		NeedsFDA:  false,
		Paused:    true,
	}
	palSig := ui.NewSignal(settingsTestLightPalette())
	view := h.makeView(t)
	mZH := locales.In("zh-Hans")

	var guideCount atomic.Int32
	installTestFDAGuide(t, func(context.Context, permissionflow.Permission, permissionflow.GuideOptions) (permissionflow.Status, error) {
		guideCount.Add(1)
		return permissionflow.Denied, nil
	})

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildSettings(view)
	}, 760, 920)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	h.nextSyncErr = errors.New("permission_denied: webhost: permission denied: browser: macOS Keychain unavailable to decrypt Chrome cookies")
	if err := tt.Click(mZH.CommonRetry()); err != nil {
		t.Fatalf("click retry failed: %v", err)
	}
	tt.Frame()
	tt.Frame()

	assertNoRawSyncProtocolLeak(t, tt.Texts())
	if !tt.HasText(mZH.BrowserSettingsChromePaused()) {
		t.Fatalf("expected localized paused warning for non-FDA sync failure, texts=%v", tt.Texts())
	}
	if guideCount.Load() != 0 {
		t.Fatalf("non-FDA error must not launch FDA guide, got count=%d", guideCount.Load())
	}
	assertCleanSettingsSignals(t, tt)
}

func TestBrowserSettingsFDAGuideSupersededAndDisposedIgnoresStaleGrant(t *testing.T) {
	h := newSettingsTestHarness()
	h.state.ChromeCookieSync = true
	h.state.ChromeSyncConfirmed = true
	h.state.ChromeSyncStatus = &pluginapi.BrowserChromeSyncStatusView{
		Supported: true,
		Enabled:   true,
		NeedsFDA:  true,
		Paused:    true,
	}
	palSig := ui.NewSignal(settingsTestLightPalette())
	view := h.makeView(t)
	mZH := locales.In("zh-Hans")

	firstRelease := make(chan permissionflow.Status, 1)
	secondDone := make(chan struct{}, 1)
	thirdCanceled := make(chan struct{}, 1)
	var seq atomic.Int32
	installTestFDAGuide(t, func(ctx context.Context, _ permissionflow.Permission, _ permissionflow.GuideOptions) (permissionflow.Status, error) {
		switch seq.Add(1) {
		case 1:
			return <-firstRelease, nil
		case 2:
			secondDone <- struct{}{}
			return permissionflow.Denied, nil
		default:
			<-ctx.Done()
			thirdCanceled <- struct{}{}
			return permissionflow.Granted, nil
		}
	})

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildSettings(view)
	}, 760, 920)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 连续点击两次「前往系统设置授权」：第一次迟到返回 Granted 必须被旧代际拦截，不得触发 sync_chrome。
	if err := tt.Click(mZH.BrowserSettingsChromeFdaGuide()); err != nil {
		t.Fatalf("click fda guide #1 failed: %v", err)
	}
	tt.Frame()
	if err := tt.Click(mZH.BrowserSettingsChromeFdaGuide()); err != nil {
		t.Fatalf("click fda guide #2 failed: %v", err)
	}
	tt.Frame()

	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-secondDone:
	case <-timer.C:
		t.Fatal("timed out waiting for second FDA guide call")
	}
	tt.Frame()

	firstRelease <- permissionflow.Granted
	tt.Frame()
	tt.Frame()
	if got := countSettingsOp(h.settingsCalls, "sync_chrome"); got != 0 {
		t.Fatalf("stale superseded guide grant must not trigger sync_chrome, got %d calls", got)
	}

	// 第三次开启引导后关闭视图：lifeCtx 被取消，且后续回调不会触发 sync_chrome。
	if err := tt.Click(mZH.BrowserSettingsChromeFdaGuide()); err != nil {
		t.Fatalf("click fda guide #3 failed: %v", err)
	}
	tt.Frame()
	tt.Close()

	select {
	case <-thirdCanceled:
	case <-timer.C:
		t.Fatal("closing settings view must cancel in-flight FDA guide context")
	}
	if got := countSettingsOp(h.settingsCalls, "sync_chrome"); got != 0 {
		t.Fatalf("disposed settings view must not trigger sync_chrome, got %d calls", got)
	}
}

func countSettingsOp(calls []pluginapi.WebBrowserSettingsRequest, op string) int {
	n := 0
	for _, c := range calls {
		if c.Op == op {
			n++
		}
	}
	return n
}
