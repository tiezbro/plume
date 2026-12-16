// settings_test.go 无头测试 V24 BuildSettings：覆盖默认外链开关与回滚、默认缩放、搜索引擎与自定义模板校验、
// 书签增删跳转与草稿保护、Chrome Profile 选择、同步与清理二次确认/取消/手势令牌、明暗双语零重建及卸载清理。
package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type settingsTestHarness struct {
	state            pluginapi.BrowserSettingsView
	bookmarks        []browserBookmark
	settingsCalls    []pluginapi.WebBrowserSettingsRequest
	linkOpenCalls    []map[string]any
	gestureCalls     [][2]string
	gestureErr       error
	emptyGesture     bool
	nextLinkOpenResp json.RawMessage
	nextUpdateErr    error
	nextSyncErr      error
	nextClearErr     error
	failCleanupOnOff bool
	unsubscribed     bool
	subs             []func(topic string, payload json.RawMessage)
	onSyncChrome     func(*pluginapi.BrowserSettingsView)
}

func newSettingsTestHarness() *settingsTestHarness {
	return &settingsTestHarness{
		bookmarks: []browserBookmark{},
		state: pluginapi.BrowserSettingsView{
			DefaultOpenLinks: true,
			DefaultZoom:      1.0,
			SearchEngine:     "bing",
			ChromeProfiles: []pluginapi.BrowserChromeProfileView{
				{Dir: "Default", DisplayName: "Personal", Active: true, HasCookies: true},
				{Dir: "Profile 1", DisplayName: "Work", HasCookies: true},
			},
			ChromeSyncStatus: &pluginapi.BrowserChromeSyncStatusView{
				Supported:     true,
				Enabled:       false,
				ActiveProfile: "Default",
			},
		},
	}
}

func (h *settingsTestHarness) makeView(t *testing.T) pluginsurface.View {
	t.Helper()
	return pluginsurface.View{
		PluginID:  "plume.browser",
		SlotID:    browserSettingsSlotID,
		SurfaceID: "ext:plume.browser:browser-settings",
		SessionID: "sess-settings-1",
		MountSeq:  1,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			switch method {
			case browserSettingsRPCMethod:
				var req pluginapi.WebBrowserSettingsRequest
				if err := json.Unmarshal(args, &req); err != nil {
					done(nil, err)
					return
				}
				h.settingsCalls = append(h.settingsCalls, req)
				h.handleSettingsCall(t, req, done)
			case panelRPCBookmarks:
				h.handleBookmarksCall(t, args, done)
			case browserSettingsLinkOpenMethod:
				var body map[string]any
				_ = json.Unmarshal(args, &body)
				h.linkOpenCalls = append(h.linkOpenCalls, body)
				if len(h.nextLinkOpenResp) > 0 {
					resp := h.nextLinkOpenResp
					h.nextLinkOpenResp = nil
					done(resp, nil)
					return
				}
				done(json.RawMessage(`{"handled":true,"tabId":"tab_1"}`), nil)
			default:
				done(nil, fmt.Errorf("unexpected rpc method %q", method))
			}
		},
		Subscribe: func(receive func(topic string, payload json.RawMessage)) func() {
			h.subs = append(h.subs, receive)
			return func() { h.unsubscribed = true }
		},
		Gesture: func(actionID, targetID string) (string, error) {
			h.gestureCalls = append(h.gestureCalls, [2]string{actionID, targetID})
			if h.gestureErr != nil {
				return "", h.gestureErr
			}
			if h.emptyGesture {
				return "", nil
			}
			return "gest-" + actionID, nil
		},
	}
}

func (h *settingsTestHarness) handleSettingsCall(
	t *testing.T,
	req pluginapi.WebBrowserSettingsRequest,
	done func(json.RawMessage, error),
) {
	t.Helper()
	switch req.Op {
	case "get", "list_profiles":
		done(settingsTestMustJSON(t, pluginapi.WebBrowserSettingsResponse{Settings: h.state}), nil)
	case "update":
		if h.nextUpdateErr != nil {
			err := h.nextUpdateErr
			h.nextUpdateErr = nil
			done(nil, err)
			return
		}
		if req.Settings != nil {
			next := *req.Settings
			if len(next.ChromeProfiles) == 0 {
				next.ChromeProfiles = append([]pluginapi.BrowserChromeProfileView(nil), h.state.ChromeProfiles...)
			}
			status := &pluginapi.BrowserChromeSyncStatusView{Supported: true}
			if h.state.ChromeSyncStatus != nil {
				cp := *h.state.ChromeSyncStatus
				status = &cp
			}
			if next.ChromeCookieSync && next.ChromeSyncConfirmed {
				status.Enabled = true
			} else {
				status.Enabled = false
				status.Paused = false
				status.NeedsFDA = false
				if h.failCleanupOnOff {
					status.LastErrMessage = "cleanup failed"
				} else {
					status.LastErrMessage = ""
					status.SyncedCount = 0
				}
			}
			next.ChromeSyncStatus = status
			h.state = next
		}
		done(settingsTestMustJSON(t, pluginapi.WebBrowserSettingsResponse{Settings: h.state}), nil)
	case "sync_chrome":
		if h.nextSyncErr != nil {
			err := h.nextSyncErr
			h.nextSyncErr = nil
			done(nil, err)
			return
		}
		if h.onSyncChrome != nil {
			h.onSyncChrome(&h.state)
		} else {
			h.state.ChromeSyncStatus = &pluginapi.BrowserChromeSyncStatusView{
				Supported:     true,
				Enabled:       true,
				SyncedCount:   1,
				ActiveProfile: h.state.ChromeProfile,
			}
		}
		done(settingsTestMustJSON(t, pluginapi.WebBrowserSettingsResponse{Settings: h.state}), nil)
	case "clear_site_data":
		if h.nextClearErr != nil {
			err := h.nextClearErr
			h.nextClearErr = nil
			done(nil, err)
			return
		}
		done(settingsTestMustJSON(t, pluginapi.WebBrowserSettingsResponse{Settings: h.state}), nil)
	default:
		done(nil, fmt.Errorf("unsupported op %q", req.Op))
	}
}

func (h *settingsTestHarness) handleBookmarksCall(
	t *testing.T,
	args json.RawMessage,
	done func(json.RawMessage, error),
) {
	t.Helper()
	var req struct {
		Op          string           `json:"op"`
		Bookmark    *browserBookmark `json:"bookmark,omitempty"`
		BookmarkKey string           `json:"bookmarkKey,omitempty"`
	}
	if err := json.Unmarshal(args, &req); err != nil {
		done(nil, err)
		return
	}
	switch req.Op {
	case "list":
	case "add":
		if req.Bookmark != nil {
			bm := *req.Bookmark
			if bm.ID == "" {
				bm.ID = fmt.Sprintf("bm-%d", len(h.bookmarks)+1)
			}
			h.bookmarks = append(h.bookmarks, bm)
		}
	case "remove":
		kept := make([]browserBookmark, 0, len(h.bookmarks))
		for _, bm := range h.bookmarks {
			if bm.ID != req.BookmarkKey && bm.URL != req.BookmarkKey {
				kept = append(kept, bm)
			}
		}
		h.bookmarks = kept
	default:
		done(nil, fmt.Errorf("unsupported bookmarks op %q", req.Op))
		return
	}
	done(settingsTestMustJSON(t, map[string]any{"bookmarks": h.bookmarks}), nil)
}

func (h *settingsTestHarness) emitUpdated() {
	for _, fn := range h.subs {
		fn(browserSettingsUpdatedTopic, json.RawMessage(`{"refresh":true}`))
	}
}

func settingsTestMustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	return b
}

func settingsTestLightPalette() theme.Palette {
	p := theme.Compute(false, theme.AccentBlue, 0.6)
	p.Reduced = true
	return p
}

func settingsTestDarkPalette() theme.Palette {
	p := theme.Compute(true, theme.AccentBlue, 0.6)
	p.Reduced = true
	return p
}

func assertCleanSettingsSignals(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected untracked signal reads: %+v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected static effects: %+v", got)
	}
}

func settingsTestClickByName(t *testing.T, tt *ui.Tester, name string, role ui.AccessRole) {
	t.Helper()
	for _, node := range tt.AccessAll() {
		if node.Name == name && (role == 0 || node.Role == role) {
			tt.ClickAt(ui.Point{X: node.Bounds.X + node.Bounds.W/2, Y: node.Bounds.Y + node.Bounds.H/2})
			return
		}
	}
	t.Fatalf("access node not found: name=%q role=%v all=%+v", name, role, tt.AccessAll())
}

func TestBrowserSettingsRenderDefaultsSwitchesZoomAndSearchEngine(t *testing.T) {
	h := newSettingsTestHarness()
	palSig := ui.NewSignal(settingsTestLightPalette())
	view := h.makeView(t)
	mZH := locales.In("zh-Hans")

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildSettings(view)
	}, 760, 860)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()
	assertCleanSettingsSignals(t, tt)

	if !tt.HasText(mZH.BrowserSettingsDefaultOpenTitle()) || !tt.HasText(mZH.BrowserSettingsDefaultZoom()) {
		t.Fatalf("expected core browser settings cards rendered, texts=%v", tt.Texts())
	}

	// 1. 切换默认外链开关：先验证 RPC 失败自动回滚并提示错误，再验证成功持久化。
	h.nextUpdateErr = errors.New("settings disk busy")
	settingsTestClickByName(t, tt, mZH.BrowserSettingsDefaultOpenTitle(), ui.RoleSwitch)
	tt.Frame()
	if !h.state.DefaultOpenLinks || !tt.HasText("settings disk busy") {
		t.Fatalf("failed switch save should rollback and show error: open=%v texts=%v", h.state.DefaultOpenLinks, tt.Texts())
	}

	settingsTestClickByName(t, tt, mZH.BrowserSettingsDefaultOpenTitle(), ui.RoleSwitch)
	tt.Frame()
	if h.state.DefaultOpenLinks {
		t.Fatalf("expected DefaultOpenLinks persisted as false")
	}

	// 2. 选择默认缩放 125% 并持久化。
	if err := tt.Click("100%"); err != nil {
		t.Fatalf("open zoom popover failed: %v", err)
	}
	tt.Frame()
	if err := tt.Click("125%"); err != nil {
		t.Fatalf("pick 125%% zoom failed: %v", err)
	}
	tt.Frame()
	if h.state.DefaultZoom != 1.25 || !tt.HasText("125%") {
		t.Fatalf("expected DefaultZoom=1.25 persisted, got %v texts=%v", h.state.DefaultZoom, tt.Texts())
	}

	// 3. 切换搜索引擎为 Custom URL，非法模板内联拦截不发 RPC，合法模板回车持久化。
	if err := tt.Click("Bing"); err != nil {
		t.Fatalf("open search engine popover failed: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Custom URL"); err != nil {
		t.Fatalf("pick Custom URL failed: %v", err)
	}
	tt.Frame()
	if h.state.SearchEngine != "custom" {
		t.Fatalf("expected SearchEngine=custom, got %q", h.state.SearchEngine)
	}

	callsBeforeInvalid := len(h.settingsCalls)
	settingsTestClickByName(t, tt, mZH.BrowserSettingsSearchEngineTitle(), ui.RoleTextField)
	tt.Frame()
	tt.Type("javascript:alert(1)")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(h.settingsCalls) != callsBeforeInvalid {
		t.Fatalf("invalid custom search URL must not invoke update RPC, calls=%d -> %d", callsBeforeInvalid, len(h.settingsCalls))
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "http://") {
		t.Fatalf("expected inline invalid custom URL message, texts=%v", tt.Texts())
	}

	for range len("javascript:alert(1)") {
		tt.Key(0, ui.KeyBackspace)
	}
	tt.Type("https://kagi.com/search?q=%s")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if h.state.CustomSearchURL != "https://kagi.com/search?q=%s" {
		t.Fatalf("expected valid CustomSearchURL saved, got %q", h.state.CustomSearchURL)
	}
	assertCleanSettingsSignals(t, tt)
}

func TestBrowserSettingsBookmarksAddValidateJumpRemoveAndDraftProtection(t *testing.T) {
	h := newSettingsTestHarness()
	h.state.SearchEngine = "custom"
	h.state.CustomSearchURL = "https://initial.example/search?q=%s"
	palSig := ui.NewSignal(settingsTestLightPalette())
	view := h.makeView(t)
	mZH := locales.In("zh-Hans")

	var uiCtx *ui.Context
	tt := ui.NewTester(func() {
		uiCtx = ui.Current()
		theme.Bind(palSig)
		BuildSettings(view)
	}, 760, 860)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. 非法书签网址拒绝且不清空草稿。
	settingsTestClickByName(t, tt, mZH.BrowserBookmarkTitlePlaceholder(), ui.RoleTextField)
	tt.Type("Go Docs")
	settingsTestClickByName(t, tt, mZH.BrowserBookmarkUrlPlaceholder(), ui.RoleTextField)
	tt.Type("javascript:void(0)")
	if err := tt.Click(mZH.BrowserBookmarkAdd()); err != nil {
		t.Fatalf("click add bookmark failed: %v", err)
	}
	tt.Frame()
	if len(h.bookmarks) != 0 {
		t.Fatalf("unsafe bookmark URL must be rejected, got %+v", h.bookmarks)
	}

	// 2. 修正为合法网址后添加成功并清空输入草稿。
	settingsTestClickByName(t, tt, mZH.BrowserBookmarkUrlPlaceholder(), ui.RoleTextField)
	for range len("javascript:void(0)") {
		tt.Key(0, ui.KeyBackspace)
	}
	tt.Type("https://go.dev/doc/")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(h.bookmarks) != 1 || h.bookmarks[0].Title != "Go Docs" {
		t.Fatalf("expected bookmark added, got %+v", h.bookmarks)
	}

	// 3. 点击书签行触发带手势令牌的 link.open 跳转，且 link.open 返回 Error 字段时在通知条显式反馈。
	if err := tt.Click("Go Docs"); err != nil {
		t.Fatalf("click bookmark row to open failed: %v", err)
	}
	tt.Frame()
	if len(h.linkOpenCalls) != 1 || h.linkOpenCalls[0]["url"] != "https://go.dev/doc/" || h.linkOpenCalls[0]["gestureToken"] == "" {
		t.Fatalf("expected bookmark click to trigger link.open with gestureToken, got %+v", h.linkOpenCalls)
	}
	wantGest := [2]string{hostActionOpenPanel, browserPanelSlotID}
	if len(h.gestureCalls) != 1 || h.gestureCalls[0] != wantGest {
		t.Fatalf("expected openBookmark gesture %v, got %v", wantGest, h.gestureCalls)
	}
	h.nextLinkOpenResp = json.RawMessage(`{"handled":true,"error":"blocked unsafe URL scheme"}`)
	if err := tt.Click("Go Docs"); err != nil {
		t.Fatalf("click bookmark row for blocked response failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText("blocked unsafe URL scheme") {
		t.Fatalf("expected link.open response error surfaced in notice bar, texts=%v", tt.Texts())
	}

	// 4. 编辑自定义搜索模板草稿期间收到 web_surface.settings_updated：外部配置刷新，正在编辑的草稿不丢失。
	settingsTestClickByName(t, tt, mZH.BrowserSettingsSearchEngineTitle(), ui.RoleTextField)
	tt.Frame()
	tt.Type("&lang=zh")
	tt.Frame()

	h.state.DefaultZoom = 1.5
	h.state.CustomSearchURL = "https://remote-overwrite.example/q=%s"
	uiCtx.Post(h.emitUpdated)
	tt.Frame()
	tt.Frame()

	if !tt.HasText("150%") {
		t.Fatalf("settings_updated should refresh authoritative zoom to 150%%, texts=%v", tt.Texts())
	}
	if gotDraft := tt.TextInputState().Text; !strings.HasSuffix(gotDraft, "&lang=zh") {
		t.Fatalf("settings_updated must preserve focused custom search draft, got %q", gotDraft)
	}

	// 5. 删除书签后恢复空态文案。
	settingsTestClickByName(t, tt, mZH.BrowserBookmarkRemove(), ui.RoleButton)
	tt.Frame()
	if len(h.bookmarks) != 0 || !tt.HasText(mZH.BrowserBookmarkEmpty()) {
		t.Fatalf("expected bookmark removed and empty hint shown, bookmarks=%+v texts=%v", h.bookmarks, tt.Texts())
	}
	assertCleanSettingsSignals(t, tt)
}

func TestBrowserSettingsChromeSyncConfirmCancelProfileRetryAndCleanup(t *testing.T) {
	h := newSettingsTestHarness()
	palSig := ui.NewSignal(settingsTestLightPalette())
	view := h.makeView(t)
	mZH := locales.In("zh-Hans")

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

	// 1. 首次开启 Chrome 同步先弹温和确认窗：未点允许前不改配置、不发 update RPC、不闪状态。
	callsBefore := len(h.settingsCalls)
	settingsTestClickByName(t, tt, mZH.BrowserSettingsChromeSyncTitle(), ui.RoleSwitch)
	tt.Frame()
	if !tt.HasText(mZH.BrowserSettingsChromeConfirm()) {
		t.Fatalf("expected chrome sync confirm dialog, texts=%v", tt.Texts())
	}
	if h.state.ChromeCookieSync || len(h.settingsCalls) != callsBefore || tt.HasText(mZH.BrowserSettingsChromePaused()) {
		t.Fatalf("must not enable or call RPC before confirmation: state=%+v calls=%d->%d",
			h.state, callsBefore, len(h.settingsCalls))
	}

	// 2. 点击取消关闭弹窗，保持关闭态。
	if err := tt.Click(mZH.CommonCancel()); err != nil {
		t.Fatalf("click cancel on sync confirm failed: %v", err)
	}
	tt.Frame()
	if tt.HasText(mZH.BrowserSettingsChromeConfirm()) || h.state.ChromeCookieSync || len(h.settingsCalls) != callsBefore {
		t.Fatalf("cancel must close dialog without mutating settings")
	}

	// 3. 再次开启并确认「允许同步」：申请手势令牌并发送 update（ChromeCookieSync=true, ChromeSyncConfirmed=true）。
	settingsTestClickByName(t, tt, mZH.BrowserSettingsChromeSyncTitle(), ui.RoleSwitch)
	tt.Frame()
	if err := tt.Click(mZH.BrowserSettingsChromeAllow()); err != nil {
		t.Fatalf("click allow sync failed: %v", err)
	}
	tt.Frame()
	if !h.state.ChromeCookieSync || !h.state.ChromeSyncConfirmed {
		t.Fatalf("expected confirmed chrome sync enabled, got %+v", h.state)
	}
	lastCall := h.settingsCalls[len(h.settingsCalls)-1]
	if lastCall.Op != "update" || lastCall.GestureToken != "gest-confirm_chrome_sync" {
		t.Fatalf("expected update with confirm_chrome_sync gesture token, got %+v", lastCall)
	}

	// 4. 切换 Chrome Profile 为 Work (Profile 1)。
	if err := tt.Click(mZH.BrowserSettingsChromeProfileAuto()); err != nil {
		t.Fatalf("open profile selector failed: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Work"); err != nil {
		t.Fatalf("select Work profile failed: %v", err)
	}
	tt.Frame()
	if h.state.ChromeProfile != "Profile 1" {
		t.Fatalf("expected ChromeProfile=Profile 1, got %q", h.state.ChromeProfile)
	}

	// 5. 模拟拒权/FDA 暂停态刷新 -> 展示 FDA 提示、暂停说明与「重试」按钮；点击重试带手势触发 sync_chrome 并恢复计数。
	h.state.ChromeSyncStatus = &pluginapi.BrowserChromeSyncStatusView{
		Supported:      true,
		Enabled:        true,
		NeedsFDA:       true,
		Paused:         true,
		LastErrMessage: "keychain denied",
	}
	uiCtx.Post(h.emitUpdated)
	tt.Frame()
	tt.Frame()
	if !tt.HasText(mZH.BrowserSettingsChromeFdaNeeded()) || !tt.HasText(mZH.BrowserSettingsChromePaused()) || !tt.HasText(mZH.CommonRetry()) {
		t.Fatalf("expected FDA warning, paused hint, and retry button, texts=%v", tt.Texts())
	}

	if err := tt.Click(mZH.CommonRetry()); err != nil {
		t.Fatalf("click retry sync failed: %v", err)
	}
	tt.Frame()
	syncCall := h.settingsCalls[len(h.settingsCalls)-1]
	if syncCall.Op != "sync_chrome" || syncCall.GestureToken != "gest-sync_chrome" {
		t.Fatalf("expected sync_chrome with gestureToken, got %+v", syncCall)
	}
	if !tt.HasText(mZH.BrowserSettingsChromeCount(1)) || !tt.HasText(mZH.BrowserSettingsChromeSyncNow()) {
		t.Fatalf("expected synced count 1 and sync now button, texts=%v", tt.Texts())
	}

	// 6. 关闭同步遇清理失败 -> 展示清理未完成提示与重试按钮；恢复后点击重试完成清理。
	h.failCleanupOnOff = true
	settingsTestClickByName(t, tt, mZH.BrowserSettingsChromeSyncTitle(), ui.RoleSwitch)
	tt.Frame()
	if !tt.HasText(mZH.BrowserSettingsChromeCleanupFailed()) || !tt.HasText(mZH.CommonRetry()) {
		t.Fatalf("expected cleanup failed hint and retry button, texts=%v", tt.Texts())
	}

	h.failCleanupOnOff = false
	if err := tt.Click(mZH.CommonRetry()); err != nil {
		t.Fatalf("click cleanup retry failed: %v", err)
	}
	tt.Frame()
	if tt.HasText(mZH.BrowserSettingsChromeCleanupFailed()) {
		t.Fatalf("cleanup failure hint should clear after successful retry, texts=%v", tt.Texts())
	}
	assertCleanSettingsSignals(t, tt)
}

func TestBrowserSettingsClearSiteDataConfirmCancelAndGestureGuard(t *testing.T) {
	h := newSettingsTestHarness()
	palSig := ui.NewSignal(settingsTestLightPalette())
	view := h.makeView(t)
	mZH := locales.In("zh-Hans")

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildSettings(view)
	}, 760, 860)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. 点击清除按钮仅打开二次确认弹窗，取消时不调用 clear_site_data。
	callsBefore := len(h.settingsCalls)
	if err := tt.Click(mZH.BrowserSettingsClearDataBtn()); err != nil {
		t.Fatalf("click clear data button failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText(mZH.BrowserSettingsClearDataConfirmTitle()) {
		t.Fatalf("expected clear data confirm dialog, texts=%v", tt.Texts())
	}
	if err := tt.Click(mZH.CommonCancel()); err != nil {
		t.Fatalf("cancel clear data dialog failed: %v", err)
	}
	tt.Frame()
	if len(h.settingsCalls) != callsBefore {
		t.Fatalf("cancel must not call clear_site_data RPC")
	}

	// 2. 手势签发返回空令牌或失败时均 fail-closed，展示本地化/具体错误提示且不发送 clear_site_data。
	h.emptyGesture = true
	if err := tt.Click(mZH.BrowserSettingsClearDataBtn()); err != nil {
		t.Fatalf("reopen clear data dialog (empty gesture) failed: %v", err)
	}
	tt.Frame()
	if err := tt.Click(mZH.BrowserSettingsClearDataConfirmOk()); err != nil {
		t.Fatalf("confirm clear data (empty gesture) failed: %v", err)
	}
	tt.Frame()
	if len(h.settingsCalls) != callsBefore || !tt.HasText(mZH.BrowserSettingsGestureRequired()) {
		t.Fatalf("empty gesture must fail-closed with localized error, calls=%d->%d texts=%v",
			callsBefore, len(h.settingsCalls), tt.Texts())
	}
	h.emptyGesture = false

	h.gestureErr = errors.New("gesture expired")
	if err := tt.Click(mZH.BrowserSettingsClearDataBtn()); err != nil {
		t.Fatalf("reopen clear data dialog failed: %v", err)
	}
	tt.Frame()
	if err := tt.Click(mZH.BrowserSettingsClearDataConfirmOk()); err != nil {
		t.Fatalf("confirm clear data (gesture fail) failed: %v", err)
	}
	tt.Frame()
	if len(h.settingsCalls) != callsBefore || !tt.HasText("gesture expired") {
		t.Fatalf("gesture failure must fail-closed with error, calls=%d->%d texts=%v",
			callsBefore, len(h.settingsCalls), tt.Texts())
	}

	// 3. 手势恢复后确认清理，带 gestureToken 调用 clear_site_data 并展示完成提示。
	h.gestureErr = nil
	if err := tt.Click(mZH.BrowserSettingsClearDataBtn()); err != nil {
		t.Fatalf("reopen clear data dialog #2 failed: %v", err)
	}
	tt.Frame()
	if err := tt.Click(mZH.BrowserSettingsClearDataConfirmOk()); err != nil {
		t.Fatalf("confirm clear data failed: %v", err)
	}
	tt.Frame()
	last := h.settingsCalls[len(h.settingsCalls)-1]
	if last.Op != "clear_site_data" || last.GestureToken != "gest-clear_site_data" {
		t.Fatalf("expected clear_site_data with gestureToken, got %+v", last)
	}
	if !tt.HasText(mZH.BrowserSettingsClearDataDone()) {
		t.Fatalf("expected clear data done notice, texts=%v", tt.Texts())
	}
	assertCleanSettingsSignals(t, tt)
}

func TestBrowserSettingsReactiveThemeLocaleUnsupportedAndCleanup(t *testing.T) {
	h := newSettingsTestHarness()
	h.state.ChromeSyncStatus = &pluginapi.BrowserChromeSyncStatusView{Supported: false}
	palSig := ui.NewSignal(settingsTestLightPalette())
	view := h.makeView(t)
	mZH := locales.In("zh-Hans")
	mEN := locales.In("en")

	buildCount := 0
	tt := ui.NewTester(func() {
		buildCount++
		theme.Bind(palSig)
		BuildSettings(view)
	}, 760, 860)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()
	initBuilds := buildCount

	if !tt.HasText("macOS") || !tt.HasText(mZH.BrowserSettingsChromeSyncUnsupported()) {
		t.Fatalf("unsupported platform must show macOS badge and unsupported text, texts=%v", tt.Texts())
	}

	// 打开清理确认弹窗后热切暗色主题与英文语言，验证零重建且文案实时切换。
	if err := tt.Click(mZH.BrowserSettingsClearDataBtn()); err != nil {
		t.Fatalf("open clear dialog failed: %v", err)
	}
	tt.Frame()

	palSig.Set(settingsTestDarkPalette())
	tt.SetLocale("en")
	tt.Frame()
	if buildCount != initBuilds {
		t.Fatalf("theme and locale hot-switch must not rebuild root view: builds %d -> %d", initBuilds, buildCount)
	}
	if !tt.HasText(mEN.BrowserSettingsDefaultOpenTitle()) || !tt.HasText(mEN.BrowserSettingsClearDataConfirmTitle()) {
		t.Fatalf("expected reactive English texts after locale switch, texts=%v", tt.Texts())
	}
	assertCleanSettingsSignals(t, tt)

	// 卸载时自动退订事件并取消生命周期上下文。
	tt.Close()
	if !h.unsubscribed {
		t.Fatal("expected view cleanup to invoke Subscribe unsubscribe function")
	}
}

func TestBrowserSettingsBookmarksAsyncOrderingAndConcurrentAdd(t *testing.T) {
	h := newSettingsTestHarness()
	view := h.makeView(t)
	mZH := locales.In("zh-Hans")

	var deferredList func()
	var deferredAdd func()
	baseCall := view.Call
	view.Call = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		if method == panelRPCBookmarks {
			var req struct {
				Op       string           `json:"op"`
				Bookmark *browserBookmark `json:"bookmark,omitempty"`
			}
			if json.Unmarshal(args, &req) == nil {
				switch req.Op {
				case "list":
					if deferredList == nil {
						deferredList = func() {
							done(settingsTestMustJSON(t, map[string]any{
								"version":   1,
								"bookmarks": []browserBookmark{},
							}), nil)
						}
						return
					}
				case "add":
					if deferredAdd == nil && req.Bookmark != nil {
						added := *req.Bookmark
						added.ID = "bm-added"
						deferredAdd = func() {
							h.bookmarks = append(h.bookmarks, added)
							done(settingsTestMustJSON(t, map[string]any{
								"version":   3,
								"bookmarks": h.bookmarks,
							}), nil)
						}
						return
					}
				}
			}
		}
		baseCall(method, args, done)
	}

	pal := settingsTestLightPalette()
	tt := ui.NewTester(func() { theme.With(pal, func() { BuildSettings(view) }) }, 760, 860)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()
	if deferredList == nil {
		t.Fatal("设置页挂载应发出初始 browser.bookmarks list 请求")
	}

	// 新版本书签事件先到，随后延迟返回旧 list，不得回退列表。
	synced := []browserBookmark{{ID: "bm-evt", Title: "Synced Bookmark", URL: "https://synced.example"}}
	h.bookmarks = append([]browserBookmark(nil), synced...)
	for _, fn := range h.subs {
		fn(panelTopicBookmarksUpdated, settingsTestMustJSON(t, map[string]any{
			"version":   2,
			"bookmarks": synced,
		}))
	}
	tt.Frame()
	deferredList()
	tt.Frame()
	if !tt.HasText("Synced Bookmark") {
		t.Fatalf("过期 list 响应不应覆盖事件推送的新书签，texts=%v", tt.Texts())
	}

	// 发起 add 写操作期间若收到并发事件，不得打断写操作回调与草稿清空。
	if err := tt.Click(mZH.BrowserBookmarkTitlePlaceholder()); err != nil {
		t.Fatalf("focus bookmark title failed: %v", err)
	}
	tt.Type("My Doc")
	if err := tt.Click(mZH.BrowserBookmarkUrlPlaceholder()); err != nil {
		t.Fatalf("focus bookmark url failed: %v", err)
	}
	tt.Type("https://doc.example")
	tt.Frame()
	if err := tt.Click(mZH.BrowserBookmarkAdd()); err != nil {
		t.Fatalf("click add bookmark failed: %v", err)
	}
	tt.Frame()
	if deferredAdd == nil {
		t.Fatal("点击添加按钮应发出 browser.bookmarks add 请求")
	}

	for _, fn := range h.subs {
		fn(panelTopicBookmarksUpdated, settingsTestMustJSON(t, map[string]any{
			"version":   2,
			"bookmarks": synced,
		}))
	}
	tt.Frame()
	deferredAdd()
	tt.Frame()

	if !tt.HasText("My Doc") || !tt.HasText("Synced Bookmark") {
		t.Fatalf("并发事件不应打断在途 add 写操作回写，texts=%v", tt.Texts())
	}
	// add 回调完成后再次点添加应因草稿已清空而触发 URL 校验错误，不会重复提交。
	if err := tt.Click(mZH.BrowserBookmarkAdd()); err != nil {
		t.Fatalf("click add bookmark after clear failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText(mZH.BrowserSettingsInvalidBookmarkUrl()) {
		t.Fatalf("add 成功后应已清空输入框草稿，texts=%v", tt.Texts())
	}
	assertCleanSettingsSignals(t, tt)
}
