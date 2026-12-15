// views_device_web_test.go 验证 web.preview / web.browser 能力枚举、零凭据/零句柄出线结构守卫、
// 快照 ID / 16 KiB 状态 / 12×12×12 调参 / URL 安全边界及全部 50 个预览/浏览器/web_surface DTO 往返与反例。
package pluginapi

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestWebCapabilitiesAndConstants(t *testing.T) {
	for _, cap := range []Capability{CapWebPreview, CapBrowser} {
		if !ValidCapability(cap) {
			t.Fatalf("expected capability %q valid", cap)
		}
	}
	if CapWebPreview != "web.preview" || CapBrowser != "web.browser" {
		t.Fatalf("unexpected web capability names: %q %q", CapWebPreview, CapBrowser)
	}

	previewActions := map[string]string{
		"create": WebPreviewActionCreate, "get": WebPreviewActionGet,
		"list": WebPreviewActionList, "set_tweaks": WebPreviewActionSetTweaks,
		"capture": WebPreviewActionCapture, "drain_dirty": WebPreviewActionDrainDirty,
		"control": WebPreviewActionControl, "delete_session": WebPreviewActionDeleteSession,
	}
	for want, got := range previewActions {
		if got != want {
			t.Fatalf("preview action mismatch: want %q, got %q", want, got)
		}
	}

	browserActions := map[string]string{
		"open": WebBrowserActionOpen, "act": WebBrowserActionAct,
		"tabs": WebBrowserActionTabs, "viewport": WebBrowserActionViewport,
		"screenshot": WebBrowserActionScreenshot, "settings": WebBrowserActionSettings,
		"link_route": WebBrowserActionLinkRoute,
	}
	for want, got := range browserActions {
		if got != want {
			t.Fatalf("browser action mismatch: want %q, got %q", want, got)
		}
	}

	rpcs := map[string]string{
		"web_surface.state":      WebSurfaceRPCState,
		"web_surface.action":     WebSurfaceRPCAction,
		"web_surface.sync_mount": WebSurfaceRPCSyncMount,
		"web_surface.tweaks":     WebSurfaceRPCTweaks,
		"web_surface.navigate":   WebSurfaceRPCNavigate,
	}
	for want, got := range rpcs {
		if got != want {
			t.Fatalf("web_surface rpc mismatch: want %q, got %q", want, got)
		}
	}

	m := baseManifestForSlotTest([]UISlotDecl{{
		Kind:         UISlotPanel,
		ID:           "web-surface-panel",
		Title:        "Web Surface",
		Presentation: PresentationHTML,
		Entry:        "ui/web.html",
	}})
	m.UIAssets = []AssetDigest{{Path: "ui/web.html", SHA256: strings.Repeat("b", 64)}}
	m.Capabilities = []CapabilityGrant{
		{Name: CapWebPreview, Reason: "render interactive previews"},
		{Name: CapBrowser, Reason: "control built-in browser"},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	parsed, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest with CapWebPreview + CapBrowser failed: %v", err)
	}
	if len(parsed.Capabilities) != 2 || parsed.UISlots[0].Entry != "ui/web.html" {
		t.Fatalf("unexpected parsed manifest: %+v", parsed)
	}

	badRaw := `{"manifestVersion":2,"id":"com.acme.web","version":"1.0.0","displayName":"Web","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + strings.Repeat("a", 64) + `"}},"uiSlots":[{"kind":"panel","id":"web-surface-panel","presentation":"host_native","nativeView":"web_surface"}]}`
	if _, err := ParseManifest([]byte(badRaw)); err == nil {
		t.Fatal("expected retired host_native/web_surface rejected")
	}
}

func TestWebOutboundDTOsStructurallyExcludeSecretsAndHandles(t *testing.T) {
	outboundTypes := []reflect.Type{
		reflect.TypeOf(PreviewTweakOption{}),
		reflect.TypeOf(PreviewTweakControl{}),
		reflect.TypeOf(PreviewTweakGroup{}),
		reflect.TypeOf(PreviewTweakSchema{}),
		reflect.TypeOf(PreviewStateChangeView{}),
		reflect.TypeOf(PreviewArtifactView{}),
		reflect.TypeOf(WebPreviewCreateResponse{}),
		reflect.TypeOf(WebPreviewListResponse{}),
		reflect.TypeOf(WebPreviewCaptureResponse{}),
		reflect.TypeOf(WebPreviewDrainDirtyResponse{}),
		reflect.TypeOf(BrowserViewportSpec{}),
		reflect.TypeOf(BrowserPopupLoginView{}),
		reflect.TypeOf(BrowserTabView{}),
		reflect.TypeOf(BrowserElementView{}),
		reflect.TypeOf(BrowserDialogRecord{}),
		reflect.TypeOf(BrowserWallInfo{}),
		reflect.TypeOf(BrowserAgentLockView{}),
		reflect.TypeOf(BrowserInspectCaptureView{}),
		reflect.TypeOf(BrowserBookmarkView{}),
		reflect.TypeOf(BrowserChromeProfileView{}),
		reflect.TypeOf(BrowserChromeSyncStatusView{}),
		reflect.TypeOf(BrowserSettingsView{}),
		reflect.TypeOf(WebBrowserOpenResponse{}),
		reflect.TypeOf(WebBrowserActResponse{}),
		reflect.TypeOf(WebBrowserTabsResponse{}),
		reflect.TypeOf(WebBrowserScreenshotResponse{}),
		reflect.TypeOf(WebBrowserSettingsResponse{}),
		reflect.TypeOf(WebBrowserLinkRouteResponse{}),
		reflect.TypeOf(WebSurfaceApprovalView{}),
		reflect.TypeOf(WebSurfaceStateResponse{}),
		reflect.TypeOf(WebSurfaceActionResponse{}),
		reflect.TypeOf(WebSurfaceSyncMountResponse{}),
	}
	forbidden := []string{
		"cookievalue", "cookiespath", "rawcookie", "password", "privatekey",
		"secret", "webview", "pagehandle", "nativehandle", "sessionptr", "localpath",
	}
	for _, rt := range outboundTypes {
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			name := strings.ToLower(f.Name)
			tag := strings.ToLower(strings.Split(f.Tag.Get("json"), ",")[0])
			if name == "handle" || tag == "handle" {
				t.Fatalf("outbound DTO %s must not expose native handle field %s (json:%q)", rt.Name(), f.Name, f.Tag.Get("json"))
			}
			for _, bad := range forbidden {
				if strings.Contains(name, bad) || strings.Contains(tag, bad) {
					t.Fatalf("outbound DTO %s must not expose sensitive/native field %s (json:%q)", rt.Name(), f.Name, f.Tag.Get("json"))
				}
			}
		}
	}
}

func TestWebPreviewSnapshotIDAndQuotas(t *testing.T) {
	for _, good := range []string{"a", "snap-01", strings.Repeat("a", 64)} {
		if !IsValidWebPreviewSnapshotID(good) {
			t.Fatalf("expected valid snapshotId %q accepted", good)
		}
	}
	for _, bad := range []string{"", "Snap-1", "snap_1", "snap;csp", "snap/1", "snap 1", strings.Repeat("a", 65)} {
		if IsValidWebPreviewSnapshotID(bad) {
			t.Fatalf("expected invalid snapshotId %q rejected", bad)
		}
	}

	// 16 KiB 状态 JSON 精确边界校验（16384 通过，16385 拒绝）。
	exact16K := json.RawMessage(`{"s":"` + strings.Repeat("a", MaxWebPreviewStateBytes-8) + `"}`)
	if len(exact16K) != MaxWebPreviewStateBytes {
		t.Fatalf("expected exact 16 KiB test fixture, got %d", len(exact16K))
	}
	if err := (PreviewStateChangeView{SnapshotID: "snap-1", State: exact16K}).Validate(); err != nil {
		t.Fatalf("exact 16 KiB state should pass: %v", err)
	}
	over16K := json.RawMessage(`{"s":"` + strings.Repeat("a", MaxWebPreviewStateBytes-7) + `"}`)
	if err := (PreviewStateChangeView{SnapshotID: "snap-1", State: over16K}).Validate(); err == nil {
		t.Fatal("16 KiB + 1 byte state must be rejected")
	}

	// 12×12×12 调参精确上限通过，13 任一维均拒绝。
	opts12 := make([]PreviewTweakOption, 12)
	for i := range opts12 {
		opts12[i] = PreviewTweakOption{Label: "Opt", Value: "v"}
	}
	groups12 := make([]PreviewTweakGroup, 12)
	for gi := range groups12 {
		ctrls := make([]PreviewTweakControl, 12)
		for ci := range ctrls {
			ctrls[ci] = PreviewTweakControl{
				Key:     "k-" + string(rune('a'+gi)) + "-" + string(rune('a'+ci)),
				Type:    "select",
				Options: opts12,
			}
		}
		groups12[gi] = PreviewTweakGroup{ID: "g", Title: "G", Controls: ctrls}
	}
	if err := (PreviewTweakSchema{Groups: groups12}).Validate(); err != nil {
		t.Fatalf("exact 12x12x12 tweak schema should pass: %v", err)
	}
	groups13 := append(append([]PreviewTweakGroup(nil), groups12...), PreviewTweakGroup{ID: "g13"})
	if err := (PreviewTweakSchema{Groups: groups13}).Validate(); err == nil {
		t.Fatal("13 tweak groups must be rejected")
	}
	ctrls13 := append(append([]PreviewTweakControl(nil), groups12[0].Controls...), PreviewTweakControl{Key: "extra", Type: "toggle"})
	if err := (PreviewTweakGroup{ID: "g1", Controls: ctrls13}).Validate(); err == nil {
		t.Fatal("13 tweak controls must be rejected")
	}
	opts13 := append(append([]PreviewTweakOption(nil), opts12...), PreviewTweakOption{Label: "L13", Value: "v13"})
	if err := (PreviewTweakControl{Key: "sel", Type: "select", Options: opts13}).Validate(); err == nil {
		t.Fatal("13 tweak options must be rejected")
	}
}

func TestWebPreviewBrowserAndSurfaceDTORoundtrip(t *testing.T) {
	tweak := PreviewTweakSchema{
		Groups: []PreviewTweakGroup{{
			ID:    "layout",
			Title: "Layout",
			Controls: []PreviewTweakControl{
				{Key: "speed", Label: "Speed", Type: "slider", Value: 1.5, Min: 0, Max: 5, Step: 0.5},
				{Key: "mode", Label: "Mode", Type: "select", Value: "grid", Options: []PreviewTweakOption{{Label: "Grid", Value: "grid"}}},
			},
		}},
	}
	artifact := PreviewArtifactView{
		SnapshotID:     "demo-card-1",
		SessionID:      "sess-1",
		Title:          "Interactive Chart",
		SourceKind:     "html",
		Height:         420,
		Checked:        true,
		CheckedOK:      true,
		Published:      true,
		State:          json.RawMessage(`{"speed":1.5}`),
		Tweak:          &tweak,
		StateVersion:   2,
		DirtyForModel:  true,
		TweakDirty:     true,
		ReadOnly:       true,
		PosterMediaRef: "media://sess-1/poster.png",
		InPanel:        true,
		UpdatedAtUnix:  1700000100,
	}
	change := PreviewStateChangeView{
		SnapshotID: "demo-card-1",
		Title:      "Interactive Chart",
		State:      json.RawMessage(`{"speed":2}`),
		Version:    3,
	}
	vp := BrowserViewportSpec{Preset: "desktop", Width: 1280, Height: 800, Zoom: 1.25}
	popupLogin := BrowserPopupLoginView{
		PopupURL: "https://auth.example.com/oauth", OpenerURL: "https://example.com/docs",
		OpenerTitle: "Docs", Wall: "sign-in", WallCleared: true, CompletedAtUnix: 1700000105,
	}
	tab := BrowserTabView{
		ID: "tab-1", SessionID: "sess-1", URL: "https://example.com/docs",
		Title: "Docs", ActiveForUser: true, ActiveForAgent: true,
		Loaded: true, Creating: false, IsCrashed: true, CanGoBack: true,
		Viewport: vp, LastPopupLogin: &popupLogin,
	}
	elem := BrowserElementView{
		Index: 1, Ref: "e1", Tag: "button", Role: "button", Text: "Submit",
		Selector: "button.primary", Href: "/submit",
	}
	dialog := BrowserDialogRecord{Type: "alert", Message: "Saved"}
	wall := BrowserWallInfo{Kind: "sign-in", Provider: "OAuth", Reason: "visible password input", Hint: "Sign in manually"}
	lock := BrowserAgentLockView{
		Locked: true, Phase: "acting", TabID: "tab-1", ActionLabel: "Clicking Submit",
		StepIndex: 1, StepTotal: 3, UpdatedAtUnix: 1700000110,
	}
	inspect := BrowserInspectCaptureView{
		TabID: "tab-1", URL: "https://example.com/docs", Title: "Docs",
		Selector: "main > h1", Tag: "h1", Text: "Hello", OuterHTML: "<h1>Hello</h1>",
		Styles: map[string]string{"color": "#111"}, MediaRef: "media://sess-1/inspect.png",
	}
	bookmark := BrowserBookmarkView{ID: "bm-1", Title: "Example", URL: "https://example.com"}
	profile := BrowserChromeProfileView{Dir: "Profile 1", DisplayName: "Work", Active: true, HasCookies: true}
	syncStatus := BrowserChromeSyncStatusView{
		Supported: true, Enabled: true, SyncedCount: 12, SkippedPart: 2,
		LastSyncAtUnix: 1700000120, ActiveProfile: "Profile 1",
	}
	settings := BrowserSettingsView{
		DefaultOpenLinks: true, DefaultZoom: 1.0, SearchEngine: "custom",
		CustomSearchURL:  "https://example.com/search?q=%s",
		Bookmarks:        []BrowserBookmarkView{bookmark},
		ChromeCookieSync: true, ChromeSyncConfirmed: true, ChromeProfile: "Profile 1",
		ChromeProfiles: []BrowserChromeProfileView{profile}, ChromeSyncStatus: &syncStatus,
	}
	openResp := WebBrowserOpenResponse{
		Tab: tab, Text: "Hello docs", TotalChars: 10, Offset: 0,
		Elements: []BrowserElementView{elem}, Dialogs: []BrowserDialogRecord{dialog}, Wall: &wall,
	}
	approval := WebSurfaceApprovalView{
		ApprovalID: "appr-1", Kind: "navigation", Title: "Open example.com",
		Summary: "https://example.com", Origin: "https://example.com", AllowAlways: true, CreatedAt: 1700000130,
	}

	assertDTOValidRoundtrip(t, "PreviewTweakControl", tweak.Groups[0].Controls[0], &PreviewTweakControl{}, "key", "type", "step")
	assertDTOValidRoundtrip(t, "PreviewTweakGroup", tweak.Groups[0], &PreviewTweakGroup{}, "id", "controls")
	assertDTOValidRoundtrip(t, "PreviewTweakSchema", tweak, &PreviewTweakSchema{}, "groups")
	assertDTOValidRoundtrip(t, "PreviewStateChangeView", change, &PreviewStateChangeView{}, "snapshotId", "version")
	assertDTOValidRoundtrip(t, "PreviewArtifactView", artifact, &PreviewArtifactView{}, "snapshotId", "posterMediaRef", "inPanel")
	assertDTOValidRoundtrip(t, "WebPreviewCreateRequest.HTML", WebPreviewCreateRequest{
		SnapshotID: "demo-card-1", SessionID: "sess-1", Title: "Chart", HTML: "<h1>Hi</h1>", Height: 400, Check: true, State: json.RawMessage(`{"a":1}`),
	}, &WebPreviewCreateRequest{}, "snapshotId", "html", "check")
	assertDTOValidRoundtrip(t, "WebPreviewCreateRequest.Files", WebPreviewCreateRequest{
		Files: map[string]string{"index.html": "<script src='app.js'></script>", "app.js": "console.log(1)"},
	}, &WebPreviewCreateRequest{}, "files")
	assertDTOValidRoundtrip(t, "WebPreviewCreateRequest.Path", WebPreviewCreateRequest{
		Path: "/tmp/demo.html",
	}, &WebPreviewCreateRequest{}, "path")
	assertDTOValidRoundtrip(t, "WebPreviewCreateResponse", WebPreviewCreateResponse{
		Artifact: artifact, OK: true, ScreenshotRef: "media://sess-1/check.png", Width: 640,
	}, &WebPreviewCreateResponse{}, "artifact", "ok", "screenshotRef")
	assertDTOValidRoundtrip(t, "WebPreviewGetRequest", WebPreviewGetRequest{SnapshotID: "demo-card-1"}, &WebPreviewGetRequest{}, "snapshotId")
	assertDTOValidRoundtrip(t, "WebPreviewListRequest", WebPreviewListRequest{SessionID: "sess-1", Offset: 0, Limit: 20}, &WebPreviewListRequest{}, "sessionId", "limit")
	assertDTOValidRoundtrip(t, "WebPreviewListResponse", WebPreviewListResponse{
		Items: []PreviewArtifactView{artifact}, Total: 1, Offset: 0, Limit: 20, HasMore: false, ReadOnly: true,
	}, &WebPreviewListResponse{}, "items", "total", "hasMore", "readOnly")
	assertDTOValidRoundtrip(t, "WebPreviewSetTweaksRequest", WebPreviewSetTweaksRequest{
		SnapshotID: "demo-card-1", Schema: &tweak, Values: map[string]any{"speed": 2.0}, State: json.RawMessage(`{"speed":2}`), MarkDirty: true, SendText: "Apply speed=2",
	}, &WebPreviewSetTweaksRequest{}, "snapshotId", "schema", "values", "markDirty", "sendText")
	assertDTOValidRoundtrip(t, "WebPreviewCaptureRequest", WebPreviewCaptureRequest{
		SnapshotID: "demo-card-1", FullPage: true, Width: 800, Height: 1200,
	}, &WebPreviewCaptureRequest{}, "snapshotId", "fullPage")
	assertDTOValidRoundtrip(t, "WebPreviewCaptureResponse", WebPreviewCaptureResponse{
		SnapshotID: "demo-card-1", MediaRef: "media://sess-1/full.png", MIME: "image/png", Width: 800, Height: 2400, Bytes: 4096,
	}, &WebPreviewCaptureResponse{}, "mediaRef", "bytes")
	assertDTOValidRoundtrip(t, "WebPreviewDrainDirtyRequest", WebPreviewDrainDirtyRequest{SessionID: "sess-1"}, &WebPreviewDrainDirtyRequest{}, "sessionId")
	assertDTOValidRoundtrip(t, "WebPreviewDrainDirtyResponse", WebPreviewDrainDirtyResponse{
		SessionID: "sess-1", Changes: []PreviewStateChangeView{change},
	}, &WebPreviewDrainDirtyResponse{}, "sessionId", "changes")
	assertDTOValidRoundtrip(t, "WebPreviewControlRequest", WebPreviewControlRequest{
		SnapshotID: "demo-card-1", SurfaceID: "surf-1", MountSeq: 3, Op: "move_to_panel", Width: 600, Height: 800,
	}, &WebPreviewControlRequest{}, "snapshotId", "mountSeq", "op")
	assertDTOValidRoundtrip(t, "WebPreviewDeleteSessionRequest", WebPreviewDeleteSessionRequest{SessionID: "sess-1"}, &WebPreviewDeleteSessionRequest{}, "sessionId")
	assertDTOValidRoundtrip(t, "BrowserViewportSpec", vp, &BrowserViewportSpec{}, "preset", "zoom")
	assertDTOValidRoundtrip(t, "BrowserPopupLoginView", popupLogin, &BrowserPopupLoginView{}, "popupUrl", "openerUrl", "wallCleared")
	assertDTOValidRoundtrip(t, "BrowserTabView", tab, &BrowserTabView{}, "id", "activeForUser", "isCrashed", "viewport", "lastPopupLogin")
	assertDTOValidRoundtrip(t, "BrowserElementView", elem, &BrowserElementView{}, "ref", "selector")
	assertDTOValidRoundtrip(t, "BrowserDialogRecord", dialog, &BrowserDialogRecord{}, "type", "message")
	assertDTOValidRoundtrip(t, "BrowserWallInfo", wall, &BrowserWallInfo{}, "kind", "provider")
	assertDTOValidRoundtrip(t, "BrowserAgentLockView", lock, &BrowserAgentLockView{}, "locked", "phase", "stepTotal")
	assertDTOValidRoundtrip(t, "BrowserInspectCaptureView", inspect, &BrowserInspectCaptureView{}, "selector", "outerHtml", "styles")
	assertDTOValidRoundtrip(t, "BrowserBookmarkView", bookmark, &BrowserBookmarkView{}, "title", "url")
	assertDTOValidRoundtrip(t, "BrowserChromeProfileView", profile, &BrowserChromeProfileView{}, "dir", "displayName", "hasCookies")
	assertDTOValidRoundtrip(t, "BrowserChromeSyncStatusView", syncStatus, &BrowserChromeSyncStatusView{}, "supported", "syncedCount")
	assertDTOValidRoundtrip(t, "BrowserSettingsView", settings, &BrowserSettingsView{}, "searchEngine", "customSearchUrl", "chromeSyncStatus")
	assertDTOValidRoundtrip(t, "WebBrowserOpenRequest", WebBrowserOpenRequest{
		SessionID: "sess-1", URL: "https://example.com/docs", NewTab: true, FromAgent: true, Viewport: &vp,
	}, &WebBrowserOpenRequest{}, "url", "newTab", "fromAgent", "viewport")
	assertDTOValidRoundtrip(t, "WebBrowserOpenResponse", openResp, &WebBrowserOpenResponse{}, "tab", "elements", "wall")
	assertDTOValidRoundtrip(t, "WebBrowserActRequest.Single", WebBrowserActRequest{
		TabID: "tab-1", Action: "click", Ref: "e1", Read: true, Offset: 0, MaxChars: 8000,
	}, &WebBrowserActRequest{}, "tabId", "action", "ref", "read")
	assertDTOValidRoundtrip(t, "WebBrowserActRequest.UserNav", WebBrowserActRequest{
		TabID: "tab-1", Action: "reload", UserInitiated: true,
	}, &WebBrowserActRequest{}, "tabId", "action", "userInitiated")
	assertDTOValidRoundtrip(t, "WebBrowserActRequest.Batch", WebBrowserActRequest{
		TabID: "tab-1",
		Steps: []WebBrowserActRequest{
			{Action: "type", Ref: "e1", Text: "plume"},
			{Action: "click", Ref: "e2", WaitMs: 100},
		},
		Read: true,
	}, &WebBrowserActRequest{}, "steps", "read")
	assertDTOValidRoundtrip(t, "WebBrowserActResponse", WebBrowserActResponse{
		TabID: "tab-1", URL: "https://example.com/docs", Title: "Docs", Action: "click",
		OK: true, Message: "clicked", Value: json.RawMessage(`{"done":true}`),
		CompletedSteps: 2, TotalSteps: 2, Dialogs: []BrowserDialogRecord{dialog}, Page: &openResp,
	}, &WebBrowserActResponse{}, "tabId", "ok", "completedSteps", "page")
	assertDTOValidRoundtrip(t, "WebBrowserTabsRequest", WebBrowserTabsRequest{
		SessionID: "sess-1", Op: "switch", TabID: "tab-1", FromAgent: true,
	}, &WebBrowserTabsRequest{}, "op", "tabId")
	assertDTOValidRoundtrip(t, "WebBrowserTabsResponse", WebBrowserTabsResponse{
		Tabs: []BrowserTabView{tab}, ActiveTab: &tab, MaxTabs: 20, AgentLock: &lock,
	}, &WebBrowserTabsResponse{}, "tabs", "activeTab", "agentLock")
	assertDTOValidRoundtrip(t, "WebBrowserViewportRequest", WebBrowserViewportRequest{
		TabID: "tab-1", Viewport: vp, FromAgent: false,
	}, &WebBrowserViewportRequest{}, "tabId", "viewport")
	assertDTOValidRoundtrip(t, "WebBrowserScreenshotRequest", WebBrowserScreenshotRequest{TabID: "tab-1"}, &WebBrowserScreenshotRequest{}, "tabId")
	assertDTOValidRoundtrip(t, "WebBrowserScreenshotResponse", WebBrowserScreenshotResponse{
		TabID: "tab-1", URL: "https://example.com/docs", Title: "Docs",
		MediaRef: "media://sess-1/shot.png", MIME: "image/png", Width: 1280, Height: 800, Bytes: 8192,
	}, &WebBrowserScreenshotResponse{}, "tabId", "mediaRef", "bytes")
	assertDTOValidRoundtrip(t, "WebBrowserSettingsRequest", WebBrowserSettingsRequest{
		Op: "update", Settings: &settings, GestureToken: "gest-1",
	}, &WebBrowserSettingsRequest{}, "op", "settings", "gestureToken")
	assertDTOValidRoundtrip(t, "WebBrowserSettingsResponse", WebBrowserSettingsResponse{Settings: settings}, &WebBrowserSettingsResponse{}, "settings")
	assertDTOValidRoundtrip(t, "WebBrowserLinkRouteRequest", WebBrowserLinkRouteRequest{
		URL: "https://example.com/docs", ForceExternal: false,
	}, &WebBrowserLinkRouteRequest{}, "url")
	assertDTOValidRoundtrip(t, "WebBrowserLinkRouteResponse", WebBrowserLinkRouteResponse{
		Route: "in_app", Scheme: "https", Tab: &tab, Handled: true,
	}, &WebBrowserLinkRouteResponse{}, "route", "tab", "handled")
	assertDTOValidRoundtrip(t, "WebSurfaceApprovalView", approval, &WebSurfaceApprovalView{}, "approvalId", "kind", "allowAlways")
	assertDTOValidRoundtrip(t, "WebSurfaceStateRequest", WebSurfaceStateRequest{
		ResourceID: "tab-1", MountSeq: 4, Offset: 0, Limit: 50,
	}, &WebSurfaceStateRequest{}, "resourceId", "mountSeq")
	assertDTOValidRoundtrip(t, "WebSurfaceStateResponse", WebSurfaceStateResponse{
		Mode: "browser", MountSeq: 4, ActiveID: "tab-1",
		Artifacts: []PreviewArtifactView{artifact}, Tabs: []BrowserTabView{tab},
		Approvals: []WebSurfaceApprovalView{approval}, AgentLock: &lock,
		Inspect: &inspect, Settings: &settings, Wall: &wall,
		InspectActive: true, TweakOpen: true, TweakDirty: true, ReadOnly: true, Notice: "synced",
	}, &WebSurfaceStateResponse{}, "mode", "mountSeq", "artifacts", "tabs", "approvals", "tweakDirty", "readOnly")
	assertDTOValidRoundtrip(t, "WebSurfaceActionRequest", WebSurfaceActionRequest{
		ActionID: "copy_poster", ResourceID: "demo-card-1", MountSeq: 4,
		Text: "note", GestureToken: "gest-2", Params: map[string]string{"mode": "full"},
	}, &WebSurfaceActionRequest{}, "actionId", "mountSeq", "params")
	assertDTOValidRoundtrip(t, "WebSurfaceActionResponse", WebSurfaceActionResponse{
		OK: true, Message: "copied", Refresh: true, ActiveID: "demo-card-1",
		OpenURL: "https://example.com", OpenSessionID: "sess-1", DraftText: "draft", AppendDraft: true,
		AttachMediaRefs: []string{"media://sess-1/poster.png"},
	}, &WebSurfaceActionResponse{}, "ok", "openUrl", "appendDraft", "attachMediaRefs")
	assertDTOValidRoundtrip(t, "WebSurfaceSyncMountRequest", WebSurfaceSyncMountRequest{
		ResourceID: "tab-1", MountSeq: 5, WindowID: "win-2", Popout: true, IsPanel: true,
		Visible: true, Focused: true, Width: 1024, Height: 768,
	}, &WebSurfaceSyncMountRequest{}, "mountSeq", "windowId", "popout")
	assertDTOValidRoundtrip(t, "WebSurfaceSyncMountResponse", WebSurfaceSyncMountResponse{
		OK: true, MountSeq: 5, ResourceID: "tab-1", ReloadNeeded: false, Message: "mounted",
	}, &WebSurfaceSyncMountResponse{}, "ok", "mountSeq")
	assertDTOValidRoundtrip(t, "WebSurfaceTweaksRequest", WebSurfaceTweaksRequest{
		ResourceID: "demo-card-1", MountSeq: 5, Values: map[string]any{"speed": 3}, Send: true,
	}, &WebSurfaceTweaksRequest{}, "resourceId", "values", "send")
	assertDTOValidRoundtrip(t, "WebSurfaceNavigateRequest", WebSurfaceNavigateRequest{
		ResourceID: "tab-1", MountSeq: 5, Op: "goto", URL: "https://example.com", NewTab: true,
	}, &WebSurfaceNavigateRequest{}, "op", "url", "newTab")
}

func TestWebValidationNegativeBounds(t *testing.T) {
	badCases := []struct {
		name string
		val  viewValidatable
	}{
		{"tweak unsupported type", PreviewTweakControl{Key: "k", Type: "file"}},
		{"tweak select no options", PreviewTweakControl{Key: "k", Type: "select"}},
		{"tweak NaN min", PreviewTweakControl{Key: "k", Type: "slider", Min: math.NaN()}},
		{"tweak negative step", PreviewTweakControl{Key: "k", Type: "slider", Step: -1}},
		{"tweak duplicate keys", PreviewTweakSchema{Groups: []PreviewTweakGroup{
			{Controls: []PreviewTweakControl{{Key: "dup", Type: "toggle"}}},
			{Controls: []PreviewTweakControl{{Key: "dup", Type: "text"}}},
		}}},
		{"state change invalid json", PreviewStateChangeView{SnapshotID: "snap-1", State: json.RawMessage(`{bad`)}},
		{"artifact bad snapshotId", PreviewArtifactView{SnapshotID: "BAD_ID", Title: "T"}},
		{"artifact bad mediaRef", PreviewArtifactView{SnapshotID: "snap-1", Title: "T", PosterMediaRef: "http://example.com/a.png"}},
		{"create empty source and id", WebPreviewCreateRequest{}},
		{"create conflicting sources", WebPreviewCreateRequest{HTML: "<h1>a</h1>", Path: "/tmp/a.html"}},
		{"create non-html path", WebPreviewCreateRequest{Path: "/tmp/secret.txt"}},
		{"create path traversal", WebPreviewCreateRequest{Path: "/tmp/../etc/index.html"}},
		{"create virtual file traversal", WebPreviewCreateRequest{Files: map[string]string{"../index.html": "<h1>x</h1>"}}},
		{"create html exceeds 192KiB", WebPreviewCreateRequest{HTML: strings.Repeat("a", MaxWebPreviewHTMLBytes+1)}},
		{"create height overflow", WebPreviewCreateRequest{SnapshotID: "snap-1", Height: 2401}},
		{"get bad snapshotId", WebPreviewGetRequest{SnapshotID: "bad;id"}},
		{"list limit overflow", WebPreviewListRequest{Limit: MaxViewListLimit + 1}},
		{"set_tweaks invalid state", WebPreviewSetTweaksRequest{SnapshotID: "snap-1", State: json.RawMessage(`{`)}},
		{"capture height overflow", WebPreviewCaptureRequest{SnapshotID: "snap-1", Height: 32768}},
		{"capture resp bad mediaRef", WebPreviewCaptureResponse{SnapshotID: "snap-1", MediaRef: "media://../x.png"}},
		{"drain dirty empty session", WebPreviewDrainDirtyRequest{}},
		{"control invalid op", WebPreviewControlRequest{SnapshotID: "snap-1", Op: "shell_exec"}},
		{"delete session empty", WebPreviewDeleteSessionRequest{}},
		{"viewport invalid preset", BrowserViewportSpec{Preset: "cinema"}},
		{"viewport zoom too low", BrowserViewportSpec{Zoom: 0.1}},
		{"viewport zoom Inf", BrowserViewportSpec{Zoom: math.Inf(1)}},
		{"tab javascript url", BrowserTabView{ID: "t1", URL: "javascript:alert(1)"}},
		{"tab file non-html", BrowserTabView{ID: "t1", URL: "file:///etc/passwd"}},
		{"tab popup login bad url", BrowserTabView{ID: "t1", LastPopupLogin: &BrowserPopupLoginView{PopupURL: "javascript:alert(1)"}}},
		{"popup login bad wall", BrowserPopupLoginView{PopupURL: "https://a.test", Wall: "paywall"}},
		{"set_tweaks sendText overflow", WebPreviewSetTweaksRequest{SnapshotID: "snap-1", SendText: strings.Repeat("a", MaxViewTextBytes+1)}},
		{"element missing selector", BrowserElementView{Index: 0, Tag: "button"}},
		{"dialog invalid type", BrowserDialogRecord{Type: "modal"}},
		{"wall invalid kind", BrowserWallInfo{Kind: "paywall"}},
		{"lock invalid phase", BrowserAgentLockView{Locked: true, Phase: "idle"}},
		{"inspect bad mediaRef", BrowserInspectCaptureView{Selector: "div", MediaRef: "file:///tmp/a.png"}},
		{"bookmark non-http url", BrowserBookmarkView{Title: "Bad", URL: "javascript:void(0)"}},
		{"chrome profile traversal", BrowserChromeProfileView{Dir: "../Default", DisplayName: "Bad"}},
		{"sync status negative count", BrowserChromeSyncStatusView{SyncedCount: -1}},
		{"settings zoom out of range", BrowserSettingsView{DefaultZoom: 3.5}},
		{"settings invalid engine", BrowserSettingsView{SearchEngine: "unknown"}},
		{"settings bad custom url", BrowserSettingsView{SearchEngine: "custom", CustomSearchURL: "javascript:alert(1)"}},
		{"open javascript url", WebBrowserOpenRequest{URL: "javascript:alert(1)"}},
		{"open invalid viewport", WebBrowserOpenRequest{URL: "https://example.com", Viewport: &BrowserViewportSpec{Width: 3841}}},
		{"open unc path", WebBrowserOpenRequest{URL: `\\host\share\a.html`}},
		{"open traversal path", WebBrowserOpenRequest{URL: "/tmp/../etc/a.html"}},
		{"act neither action nor steps", WebBrowserActRequest{TabID: "t1"}},
		{"act both action and steps", WebBrowserActRequest{Action: "click", Steps: []WebBrowserActRequest{{Action: "read"}}}},
		{"act nested steps", WebBrowserActRequest{Steps: []WebBrowserActRequest{{Action: "click", Steps: []WebBrowserActRequest{{Action: "read"}}}}}},
		{"act userInitiated click rejected", WebBrowserActRequest{TabID: "t1", Action: "click", Ref: "e1", UserInitiated: true}},
		{"act userInitiated batch rejected", WebBrowserActRequest{TabID: "t1", UserInitiated: true, Steps: []WebBrowserActRequest{{Action: "reload"}}}},
		{"act userInitiated step rejected", WebBrowserActRequest{TabID: "t1", Steps: []WebBrowserActRequest{{Action: "reload", UserInitiated: true}}}},
		{"act timeout overflow", WebBrowserActRequest{Action: "wait_for", TimeoutMs: 10001}},
		{"act resp bad tabId", WebBrowserActResponse{OK: true}},
		{"tabs switch missing tabId", WebBrowserTabsRequest{Op: "switch"}},
		{"tabs close missing tabId", WebBrowserTabsRequest{Op: "close"}},
		{"tabs resp maxTabs overflow", WebBrowserTabsResponse{MaxTabs: 21}},
		{"screenshot resp bad mediaRef", WebBrowserScreenshotResponse{TabID: "t1", MediaRef: "https://example.com/a.png"}},
		{"settings req update nil", WebBrowserSettingsRequest{Op: "update"}},
		{"settings req add bookmark nil", WebBrowserSettingsRequest{Op: "add_bookmark"}},
		{"settings req remove empty key", WebBrowserSettingsRequest{Op: "remove_bookmark"}},
		{"link route empty url", WebBrowserLinkRouteRequest{}},
		{"link route resp invalid route", WebBrowserLinkRouteResponse{Route: "redirect"}},
		{"surface approval bad kind", WebSurfaceApprovalView{ApprovalID: "a1", Kind: "sudo", Title: "x"}},
		{"surface state limit overflow", WebSurfaceStateRequest{Limit: MaxViewListLimit + 1}},
		{"surface state resp bad mode", WebSurfaceStateResponse{Mode: "ssh"}},
		{"surface action missing actionId", WebSurfaceActionRequest{}},
		{"surface action resp bad media", WebSurfaceActionResponse{OK: true, AttachMediaRefs: []string{"http://bad"}}},
		{"surface sync mount bad height", WebSurfaceSyncMountRequest{MountSeq: 1, Height: 40000}},
		{"surface tweaks bad resourceId", WebSurfaceTweaksRequest{ResourceID: "BAD_ID"}},
		{"surface navigate goto missing url", WebSurfaceNavigateRequest{Op: "goto"}},
		{"surface navigate search missing query", WebSurfaceNavigateRequest{Op: "search"}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.val.Validate()
			var perr *Error
			if !errors.As(err, &perr) || perr.Code != CodeInvalidArgument {
				t.Fatalf("expected CodeInvalidArgument for %s, got %v", tc.name, err)
			}
		})
	}
}
