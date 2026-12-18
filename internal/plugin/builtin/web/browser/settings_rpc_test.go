// settings_rpc_test.go 验证 browser.settings 私有 RPC（I26）的 5 项受控操作与 browser.bookmarks 私有 KV 书签 RPC、
// 参数与自定义搜索模板合法性校验、敏感操作确认与手势授权边界，以及设置槽位 OnUIMount/OnUIUnmount 精确跟踪。
package browser

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func callBrowserSettingsRPC(
	t *testing.T,
	h *plugintest.Harness,
	surfaceID string,
	req pluginapi.WebBrowserSettingsRequest,
) (pluginapi.WebBrowserSettingsResponse, error) {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal browser.settings req: %v", err)
	}
	rpcResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		Method:    rpcMethodBrowserSettings,
		Args:      raw,
	})
	if err != nil {
		return pluginapi.WebBrowserSettingsResponse{}, err
	}
	var out pluginapi.WebBrowserSettingsResponse
	if decErr := json.Unmarshal(rpcResp.Result, &out); decErr != nil {
		t.Fatalf("decode browser.settings resp: %v", decErr)
	}
	return out, nil
}

func callBrowserBookmarksRPC(
	t *testing.T,
	h *plugintest.Harness,
	surfaceID string,
	req browserBookmarksRequest,
) (browserBookmarksResponse, error) {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal browser.bookmarks req: %v", err)
	}
	rpcResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: surfaceID,
		Method:    rpcMethodBrowserBookmarks,
		Args:      raw,
	})
	if err != nil {
		return browserBookmarksResponse{}, err
	}
	var out browserBookmarksResponse
	if decErr := json.Unmarshal(rpcResp.Result, &out); decErr != nil {
		t.Fatalf("decode browser.bookmarks resp: %v", decErr)
	}
	return out, nil
}

func assertAPIErrorCode(t *testing.T, err error, want pluginapi.Code, desc string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected error code %s, got nil", desc, want)
	}
	var apiErr *pluginapi.Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("%s: expected *pluginapi.Error(%s), got %T (%v)", desc, want, err, err)
	}
	if apiErr.Code != want {
		t.Fatalf("%s: expected code %s, got %s (%s)", desc, want, apiErr.Code, apiErr.Message)
	}
}

func TestBrowserSettingsRPCAllOpsAndSyncNotifications(t *testing.T) {
	backend := newFakeBrowserBackend()
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allBrowserCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapBrowser, backend.capabilityHandler(t)),
	)

	panelSurface := "ext:plume.browser:browser-panel"
	settingsSurface := "ext:plume.browser:browser-settings"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: panelSurface,
		SlotID:    PanelSlotID,
		Kind:      pluginapi.UISlotPanel,
		MountSeq:  4,
	}); err != nil {
		t.Fatalf("MountUI panel: %v", err)
	}
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: settingsSurface,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
		MountSeq:  7,
	}); err != nil {
		t.Fatalf("MountUI settings: %v", err)
	}

	// 1. get 与 list_profiles 返回权威脱敏配置及 Chrome Profile 列表。
	got, err := callBrowserSettingsRPC(t, h, settingsSurface, pluginapi.WebBrowserSettingsRequest{Op: "get"})
	if err != nil {
		t.Fatalf("browser.settings get failed: %v", err)
	}
	if !got.Settings.DefaultOpenLinks || got.Settings.SearchEngine != "google" || len(got.Settings.ChromeProfiles) != 2 {
		t.Fatalf("unexpected initial get settings: %+v", got.Settings)
	}

	profs, err := callBrowserSettingsRPC(t, h, settingsSurface, pluginapi.WebBrowserSettingsRequest{Op: "list_profiles"})
	if err != nil {
		t.Fatalf("browser.settings list_profiles failed: %v", err)
	}
	if len(profs.Settings.ChromeProfiles) != 2 || profs.Settings.ChromeProfiles[0].Dir != "Default" {
		t.Fatalf("unexpected list_profiles settings: %+v", profs.Settings)
	}

	// 2. update 更新默认外链、缩放、自定义搜索引擎并定向广播 web_surface.settings_updated 至面板与设置槽位。
	next := got.Settings
	next.DefaultOpenLinks = false
	next.DefaultZoom = 1.25
	next.SearchEngine = customEngineID
	next.CustomSearchURL = "https://kagi.com/search?q=%s"
	updated, err := callBrowserSettingsRPC(t, h, settingsSurface, pluginapi.WebBrowserSettingsRequest{
		Op:       "update",
		Settings: &next,
	})
	if err != nil {
		t.Fatalf("browser.settings update failed: %v", err)
	}
	if updated.Settings.DefaultOpenLinks || updated.Settings.DefaultZoom != 1.25 ||
		updated.Settings.SearchEngine != customEngineID || updated.Settings.CustomSearchURL != "https://kagi.com/search?q=%s" {
		t.Fatalf("unexpected updated settings: %+v", updated.Settings)
	}
	waitForPublishedEvent(t, h, "panel settings_updated with mountSeq", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceSettingsUpdated && pub.SurfaceID == panelSurface &&
			pub.SlotID == PanelSlotID && pub.MountSeq == 4 && pub.Revision >= 1
	})
	waitForPublishedEvent(t, h, "settings surface settings_updated with mountSeq", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceSettingsUpdated && pub.SurfaceID == settingsSurface &&
			pub.SlotID == SettingsSlotID && pub.MountSeq == 7 && pub.Revision >= 1
	})

	// 3. browser.bookmarks 私有 KV 读写：add（空标题回退 URL）、广播 panel+settings 与 remove。
	added, err := callBrowserBookmarksRPC(t, h, settingsSurface, browserBookmarksRequest{
		Op: "add",
		Bookmark: &browserBookmark{
			Title: "",
			URL:   "https://go.dev/doc/",
		},
	})
	if err != nil {
		t.Fatalf("browser.bookmarks add failed: %v", err)
	}
	if len(added.Bookmarks) != 1 || added.Bookmarks[0].Title != "https://go.dev/doc/" {
		t.Fatalf("unexpected added bookmarks: %+v", added.Bookmarks)
	}
	// 更新标题后再以空标题重复添加同一 URL，必须保留原自定义标题而非被 URL 覆写。
	renamed, err := callBrowserBookmarksRPC(t, h, settingsSurface, browserBookmarksRequest{
		Op:       "add",
		Bookmark: &browserBookmark{Title: "Go 官方文档", URL: "https://go.dev/doc/"},
	})
	if err != nil || len(renamed.Bookmarks) != 1 || renamed.Bookmarks[0].Title != "Go 官方文档" {
		t.Fatalf("expected bookmark title updated to custom title, got %+v err=%v", renamed.Bookmarks, err)
	}
	keptTitle, err := callBrowserBookmarksRPC(t, h, settingsSurface, browserBookmarksRequest{
		Op:       "add",
		Bookmark: &browserBookmark{Title: "", URL: "https://go.dev/doc/"},
	})
	if err != nil || len(keptTitle.Bookmarks) != 1 || keptTitle.Bookmarks[0].Title != "Go 官方文档" {
		t.Fatalf("re-adding existing URL with empty title must keep custom title, got %+v err=%v", keptTitle.Bookmarks, err)
	}
	waitForPublishedEvent(t, h, "panel bookmarks_updated with mountSeq", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceBookmarksUpdated && pub.SurfaceID == panelSurface &&
			pub.SlotID == PanelSlotID && pub.MountSeq == 4
	})
	waitForPublishedEvent(t, h, "settings bookmarks_updated with mountSeq", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceBookmarksUpdated && pub.SurfaceID == settingsSurface &&
			pub.SlotID == SettingsSlotID && pub.MountSeq == 7
	})

	removed, err := callBrowserBookmarksRPC(t, h, settingsSurface, browserBookmarksRequest{
		Op:          "remove",
		BookmarkKey: added.Bookmarks[0].ID,
	})
	if err != nil {
		t.Fatalf("browser.bookmarks remove failed: %v", err)
	}
	if len(removed.Bookmarks) != 0 {
		t.Fatalf("expected bookmark removed, got %+v", removed.Bookmarks)
	}

	// 4. 开启 Chrome 同步须带确认与手势；已开启后切换 Profile 无需重复手势；立即同步与清理站点数据均须带手势。
	enableCfg := updated.Settings
	enableCfg.ChromeCookieSync = true
	enableCfg.ChromeSyncConfirmed = true
	enabledResp, err := callBrowserSettingsRPC(t, h, settingsSurface, pluginapi.WebBrowserSettingsRequest{
		Op:           "update",
		Settings:     &enableCfg,
		GestureToken: "gest-enable-sync",
	})
	if err != nil {
		t.Fatalf("enable chrome sync failed: %v", err)
	}
	if !enabledResp.Settings.ChromeCookieSync || !enabledResp.Settings.ChromeSyncConfirmed {
		t.Fatalf("expected chrome sync enabled, got %+v", enabledResp.Settings)
	}

	switchProf := enabledResp.Settings
	switchProf.ChromeProfile = "Profile 1"
	profResp, err := callBrowserSettingsRPC(t, h, settingsSurface, pluginapi.WebBrowserSettingsRequest{
		Op:       "update",
		Settings: &switchProf,
	})
	if err != nil {
		t.Fatalf("switch chrome profile while enabled should succeed without gesture: %v", err)
	}
	if profResp.Settings.ChromeProfile != "Profile 1" {
		t.Fatalf("expected ChromeProfile=Profile 1, got %+v", profResp.Settings)
	}

	syncedResp, err := callBrowserSettingsRPC(t, h, settingsSurface, pluginapi.WebBrowserSettingsRequest{
		Op:           "sync_chrome",
		GestureToken: "gest-sync-now",
	})
	if err != nil {
		t.Fatalf("sync_chrome failed: %v", err)
	}
	if backend.chromeSyncCount != 1 || syncedResp.Settings.ChromeSyncStatus == nil || syncedResp.Settings.ChromeSyncStatus.SyncedCount != 64 {
		t.Fatalf("unexpected sync_chrome state: count=%d settings=%+v", backend.chromeSyncCount, syncedResp.Settings)
	}

	clearedResp, err := callBrowserSettingsRPC(t, h, settingsSurface, pluginapi.WebBrowserSettingsRequest{
		Op:           "clear_site_data",
		GestureToken: "gest-clear-data",
	})
	if err != nil {
		t.Fatalf("clear_site_data failed: %v", err)
	}
	if backend.clearSiteDataCount != 1 || clearedResp.Settings.SearchEngine != customEngineID {
		t.Fatalf("unexpected clear_site_data state: count=%d settings=%+v", backend.clearSiteDataCount, clearedResp.Settings)
	}

	// 5. 关闭 Chrome 同步无需确认或手势，并同步清空 ChromeSyncConfirmed。
	disableCfg := clearedResp.Settings
	disableCfg.ChromeCookieSync = false
	disableCfg.ChromeSyncConfirmed = true
	disabledResp, err := callBrowserSettingsRPC(t, h, settingsSurface, pluginapi.WebBrowserSettingsRequest{
		Op:       "update",
		Settings: &disableCfg,
	})
	if err != nil {
		t.Fatalf("disable chrome sync failed: %v", err)
	}
	if disabledResp.Settings.ChromeCookieSync || disabledResp.Settings.ChromeSyncConfirmed {
		t.Fatalf("expected chrome sync disabled and unconfirmed, got %+v", disabledResp.Settings)
	}
}

func TestBrowserSettingsRPCValidationAndSecurityGuards(t *testing.T) {
	backend := newFakeBrowserBackend()
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allBrowserCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapBrowser, backend.capabilityHandler(t)),
	)

	// 1. 空参、非对象、未知字段、未知 op 经 RPC 拒绝；畸形/尾随 JSON 在解码入口拒绝，均返回 CodeInvalidArgument。
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{name: "malformed", raw: "{"},
		{name: "trailing token", raw: `{"op":"get"} {"op":"get"}`},
	} {
		_, decErr := decodeBrowserSettingsRequest(json.RawMessage(tc.raw))
		assertAPIErrorCode(t, decErr, pluginapi.CodeInvalidArgument, tc.name)
	}
	badRawCases := []struct {
		name string
		raw  string
	}{
		{name: "empty", raw: ""},
		{name: "empty object", raw: `{}`},
		{name: "array", raw: `[]`},
		{name: "unknown field", raw: `{"op":"get","extra":1}`},
		{name: "unsupported op", raw: `{"op":"drop_all"}`},
	}
	for _, tc := range badRawCases {
		_, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: SettingsSlotID,
			Method:    rpcMethodBrowserSettings,
			Args:      json.RawMessage(tc.raw),
		})
		assertAPIErrorCode(t, err, pluginapi.CodeInvalidArgument, tc.name)
	}

	// 2. 非法自定义搜索模板、非法书签 URL、缺必填子载荷全部拒绝。
	invalidCustom := defaultSettingsView()
	invalidCustom.SearchEngine = customEngineID
	invalidCustom.CustomSearchURL = "javascript:alert(1)"
	_, err := callBrowserSettingsRPC(t, h, SettingsSlotID, pluginapi.WebBrowserSettingsRequest{
		Op:       "update",
		Settings: &invalidCustom,
	})
	assertAPIErrorCode(t, err, pluginapi.CodeInvalidArgument, "javascript custom search URL")

	invalidScheme := defaultSettingsView()
	invalidScheme.SearchEngine = customEngineID
	invalidScheme.CustomSearchURL = "file:///etc/hosts?q=%s"
	_, err = callBrowserSettingsRPC(t, h, SettingsSlotID, pluginapi.WebBrowserSettingsRequest{
		Op:       "update",
		Settings: &invalidScheme,
	})
	assertAPIErrorCode(t, err, pluginapi.CodeInvalidArgument, "file custom search URL")

	badZoom := defaultSettingsView()
	badZoom.DefaultZoom = 3.5
	_, err = callBrowserSettingsRPC(t, h, SettingsSlotID, pluginapi.WebBrowserSettingsRequest{
		Op:       "update",
		Settings: &badZoom,
	})
	assertAPIErrorCode(t, err, pluginapi.CodeInvalidArgument, "out of range zoom")

	_, err = callBrowserBookmarksRPC(t, h, SettingsSlotID, browserBookmarksRequest{
		Op:       "add",
		Bookmark: &browserBookmark{Title: "Bad", URL: "javascript:void(0)"},
	})
	assertAPIErrorCode(t, err, pluginapi.CodeInvalidArgument, "unsafe bookmark url")

	_, err = callBrowserBookmarksRPC(t, h, SettingsSlotID, browserBookmarksRequest{
		Op:          "remove",
		BookmarkKey: "",
	})
	assertAPIErrorCode(t, err, pluginapi.CodeInvalidArgument, "empty bookmarkKey")

	// 3. 敏感操作拒绝未确认或无手势调用，且后端零副作用。
	unconfirmedSync := defaultSettingsView()
	unconfirmedSync.ChromeCookieSync = true
	unconfirmedSync.ChromeSyncConfirmed = false
	_, err = callBrowserSettingsRPC(t, h, SettingsSlotID, pluginapi.WebBrowserSettingsRequest{
		Op:           "update",
		Settings:     &unconfirmedSync,
		GestureToken: "gest-unconfirmed",
	})
	assertAPIErrorCode(t, err, pluginapi.CodePermissionDenied, "enable chrome sync without confirmation")

	noGestureEnable := defaultSettingsView()
	noGestureEnable.ChromeCookieSync = true
	noGestureEnable.ChromeSyncConfirmed = true
	_, err = callBrowserSettingsRPC(t, h, SettingsSlotID, pluginapi.WebBrowserSettingsRequest{
		Op:       "update",
		Settings: &noGestureEnable,
	})
	assertAPIErrorCode(t, err, pluginapi.CodePermissionDenied, "enable chrome sync without gesture")

	_, err = callBrowserSettingsRPC(t, h, SettingsSlotID, pluginapi.WebBrowserSettingsRequest{
		Op: "sync_chrome",
	})
	assertAPIErrorCode(t, err, pluginapi.CodePermissionDenied, "sync_chrome without gesture")

	_, err = callBrowserSettingsRPC(t, h, SettingsSlotID, pluginapi.WebBrowserSettingsRequest{
		Op:           "sync_chrome",
		GestureToken: "gest-not-enabled",
	})
	assertAPIErrorCode(t, err, pluginapi.CodePermissionDenied, "sync_chrome before enabled")

	_, err = callBrowserSettingsRPC(t, h, SettingsSlotID, pluginapi.WebBrowserSettingsRequest{
		Op: "clear_site_data",
	})
	assertAPIErrorCode(t, err, pluginapi.CodePermissionDenied, "clear_site_data without gesture")

	if backend.settings.ChromeCookieSync || backend.chromeSyncCount != 0 || backend.clearSiteDataCount != 0 {
		t.Fatalf("rejected sensitive requests must leave backend untouched: sync=%v syncCnt=%d clearCnt=%d",
			backend.settings.ChromeCookieSync, backend.chromeSyncCount, backend.clearSiteDataCount)
	}
}

func TestBrowserSettingsSurfaceMountUnmountAndSyncFailurePropagation(t *testing.T) {
	backend := newFakeBrowserBackend()
	failSync := false
	baseHandler := backend.capabilityHandler(t)
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allBrowserCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapBrowser, func(ctx context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			if req.Action == pluginapi.WebBrowserActionSettings && failSync && strings.Contains(string(req.Payload), `"sync_chrome"`) {
				backend.mu.Lock()
				backend.settings.ChromeSyncStatus = &pluginapi.BrowserChromeSyncStatusView{
					Supported:      true,
					Enabled:        true,
					Paused:         true,
					NeedsFDA:       true,
					LastErrMessage: "full disk access required",
				}
				backend.mu.Unlock()
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "full disk access required")
			}
			return baseHandler(ctx, req)
		}),
	)

	settingsSurface := "ext:plume.browser:browser-settings-life"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: settingsSurface,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
		MountSeq:  2,
	}); err != nil {
		t.Fatalf("MountUI seq=2: %v", err)
	}

	// 1. 过期旧卸载（mountSeq=1）不得误删活跃挂载（mountSeq=2）。
	if err := h.UnmountUI(pluginapi.UIUnmountBody{SurfaceID: settingsSurface, MountSeq: 1}); err != nil {
		t.Fatalf("stale UnmountUI seq=1: %v", err)
	}
	enableCfg := defaultSettingsView()
	enableCfg.ChromeCookieSync = true
	enableCfg.ChromeSyncConfirmed = true
	if _, err := callBrowserSettingsRPC(t, h, settingsSurface, pluginapi.WebBrowserSettingsRequest{
		Op:           "update",
		Settings:     &enableCfg,
		GestureToken: "gest-life-enable",
	}); err != nil {
		t.Fatalf("enable sync: %v", err)
	}
	waitForPublishedEvent(t, h, "settings surface still mounted after stale unmount", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceSettingsUpdated && pub.SurfaceID == settingsSurface && pub.MountSeq == 2
	})

	// 2. sync_chrome 失败时向调用方暴露错误，同时通过重查刷新缓存并通知视图刷新 Paused/NeedsFDA 状态。
	failSync = true
	_, err := callBrowserSettingsRPC(t, h, settingsSurface, pluginapi.WebBrowserSettingsRequest{
		Op:           "sync_chrome",
		GestureToken: "gest-life-fail",
	})
	assertAPIErrorCode(t, err, pluginapi.CodePermissionDenied, "sync_chrome failure propagated")
	gotAfterFail, err := callBrowserSettingsRPC(t, h, settingsSurface, pluginapi.WebBrowserSettingsRequest{Op: "get"})
	if err != nil {
		t.Fatalf("get after sync failure: %v", err)
	}
	if gotAfterFail.Settings.ChromeSyncStatus == nil || !gotAfterFail.Settings.ChromeSyncStatus.NeedsFDA || !gotAfterFail.Settings.ChromeSyncStatus.Paused {
		t.Fatalf("expected NeedsFDA/Paused status after sync error, got %+v", gotAfterFail.Settings.ChromeSyncStatus)
	}

	// 3. 精确卸载（mountSeq=2）后，后续设置变更不再向已卸载设置表面推送事件。
	if err := h.UnmountUI(pluginapi.UIUnmountBody{SurfaceID: settingsSurface, MountSeq: 2}); err != nil {
		t.Fatalf("UnmountUI seq=2: %v", err)
	}
	beforeCount := len(h.PublishedUIs())
	afterUnmountCfg := defaultSettingsView()
	afterUnmountCfg.DefaultZoom = 1.5
	if _, err := callBrowserSettingsRPC(t, h, settingsSurface, pluginapi.WebBrowserSettingsRequest{
		Op:       "update",
		Settings: &afterUnmountCfg,
	}); err != nil {
		t.Fatalf("update after unmount: %v", err)
	}
	waitForPublishedEvent(t, h, "default panel event after settings unmount", func(pub pluginapi.UIPublishBody) bool {
		return pub.Event == eventSurfaceSettingsUpdated && pub.SlotID == PanelSlotID
	})
	for _, pub := range h.PublishedUIs()[beforeCount:] {
		if pub.Event == eventSurfaceSettingsUpdated && pub.SurfaceID == settingsSurface {
			t.Fatalf("unmounted settings surface must not receive subsequent events: %+v", pub)
		}
	}
}

func TestBrowserBookmarksCorruptStoreBlocksOverwrite(t *testing.T) {
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allBrowserCapabilities()...),
		plugintest.WithStore(map[string]any{
			bookmarksKVKey: map[string]any{"corrupt": true},
		}),
	)

	_, err := callBrowserBookmarksRPC(t, h, SettingsSlotID, browserBookmarksRequest{Op: "list"})
	assertAPIErrorCode(t, err, pluginapi.CodeInvalidResult, "corrupt bookmarks list")

	_, err = callBrowserBookmarksRPC(t, h, SettingsSlotID, browserBookmarksRequest{
		Op:       "add",
		Bookmark: &browserBookmark{Title: "Go", URL: "https://go.dev"},
	})
	assertAPIErrorCode(t, err, pluginapi.CodeInvalidResult, "corrupt bookmarks add blocked")

	raw, ok := h.StoreValue(bookmarksKVKey)
	if !ok || !strings.Contains(string(raw), `"corrupt":true`) {
		t.Fatalf("corrupt bookmarks store must not be overwritten: ok=%v raw=%q", ok, string(raw))
	}
}
