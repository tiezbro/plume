// server_test.go 通过 plugintest 端到端验证 plume.browser 纯契约插件的：
// 包级导入纯净度与零 time.Sleep 自检、清单校验与外部发行兼容、ContractSpec 重启收敛、
// 6 个工具与跨源/本地/SSRF/eval 审批守卫、批处理短路与 model.context 技能注入。
package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func allBrowserCapabilities() []pluginapi.Capability {
	return []pluginapi.Capability{
		pluginapi.CapBrowser,
		pluginapi.CapApprovalRequest,
		pluginapi.CapUIPublish,
		pluginapi.CapUIHostAction,
	}
}

type fakeBrowserBackend struct {
	mu                 sync.Mutex
	nextTabSeq         int
	tabsBySession      map[string][]pluginapi.BrowserTabView
	activeBySession    map[string]string
	settings           pluginapi.BrowserSettingsView
	denyFirstOpenURL   string
	denyRedirectURL    string
	denyReason         string
	occludeNextAct     bool
	openCalls          []pluginapi.WebBrowserOpenRequest
	actCalls           []pluginapi.WebBrowserActRequest
	tabsCalls          []pluginapi.WebBrowserTabsRequest
	viewportCalls      []pluginapi.WebBrowserViewportRequest
	screenshotCalls    []pluginapi.WebBrowserScreenshotRequest
	settingsCalls      []pluginapi.WebBrowserSettingsRequest
	linkRouteCalls     []pluginapi.WebBrowserLinkRouteRequest
	clearedSessions    []string
	linkRouteOverride  func(pluginapi.WebBrowserLinkRouteRequest) (pluginapi.WebBrowserLinkRouteResponse, bool)
	chromeSyncCount    int
	clearSiteDataCount int
}

func newFakeBrowserBackend() *fakeBrowserBackend {
	return &fakeBrowserBackend{
		tabsBySession:   make(map[string][]pluginapi.BrowserTabView),
		activeBySession: make(map[string]string),
		settings: pluginapi.BrowserSettingsView{
			DefaultOpenLinks: true,
			DefaultZoom:      1.0,
			SearchEngine:     "google",
			ChromeProfiles: []pluginapi.BrowserChromeProfileView{
				{Dir: "Default", DisplayName: "Personal", Active: true, HasCookies: true},
				{Dir: "Profile 1", DisplayName: "Work", HasCookies: true},
			},
			ChromeSyncStatus: &pluginapi.BrowserChromeSyncStatusView{
				Supported:     true,
				ActiveProfile: "Default",
				SyncedCount:   48,
			},
		},
	}
}

func (b *fakeBrowserBackend) capabilityHandler(t *testing.T) func(context.Context, pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	t.Helper()
	return func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
		if req.Capability != pluginapi.CapBrowser {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unexpected capability")
		}
		switch req.Action {
		case pluginapi.WebBrowserActionOpen:
			var in pluginapi.WebBrowserOpenRequest
			if err := json.Unmarshal(req.Payload, &in); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			if err := in.Validate(); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			resp := b.handleOpen(in)
			if err := resp.Validate(); err != nil {
				t.Fatalf("fake open response invalid: %v", err)
			}
			return marshalCapResult(t, resp), nil

		case pluginapi.WebBrowserActionAct:
			var in pluginapi.WebBrowserActRequest
			if err := json.Unmarshal(req.Payload, &in); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			if err := in.Validate(); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			resp := b.handleAct(in)
			if err := resp.Validate(); err != nil {
				t.Fatalf("fake act response invalid: %v", err)
			}
			return marshalCapResult(t, resp), nil

		case pluginapi.WebBrowserActionTabs:
			var in pluginapi.WebBrowserTabsRequest
			if err := json.Unmarshal(req.Payload, &in); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			if err := in.Validate(); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			resp := b.handleTabs(in)
			if err := resp.Validate(); err != nil {
				t.Fatalf("fake tabs response invalid: %v", err)
			}
			return marshalCapResult(t, resp), nil

		case pluginapi.WebBrowserActionViewport:
			var in pluginapi.WebBrowserViewportRequest
			if err := json.Unmarshal(req.Payload, &in); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			if err := in.Validate(); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			resp := b.handleViewport(in)
			if err := resp.Validate(); err != nil {
				t.Fatalf("fake viewport response invalid: %v", err)
			}
			return marshalCapResult(t, resp), nil

		case pluginapi.WebBrowserActionScreenshot:
			var in pluginapi.WebBrowserScreenshotRequest
			if err := json.Unmarshal(req.Payload, &in); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			if err := in.Validate(); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			resp := b.handleScreenshot(in)
			if err := resp.Validate(); err != nil {
				t.Fatalf("fake screenshot response invalid: %v", err)
			}
			return marshalCapResult(t, resp), nil

		case pluginapi.WebBrowserActionSettings:
			var in pluginapi.WebBrowserSettingsRequest
			if err := json.Unmarshal(req.Payload, &in); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			if err := in.Validate(); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			resp := b.handleSettings(in)
			if err := resp.Validate(); err != nil {
				t.Fatalf("fake settings response invalid: %v", err)
			}
			return marshalCapResult(t, resp), nil

		case pluginapi.WebBrowserActionLinkRoute:
			var in pluginapi.WebBrowserLinkRouteRequest
			if err := json.Unmarshal(req.Payload, &in); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			if err := in.Validate(); err != nil {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, err.Error())
			}
			resp := b.handleLinkRoute(in)
			if err := resp.Validate(); err != nil {
				t.Fatalf("fake link_route response invalid: %v", err)
			}
			return marshalCapResult(t, resp), nil

		default:
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported action "+req.Action)
		}
	}
}

func (b *fakeBrowserBackend) handleOpen(in pluginapi.WebBrowserOpenRequest) pluginapi.WebBrowserOpenResponse {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.openCalls = append(b.openCalls, in)
	if b.denyFirstOpenURL != "" && in.URL == b.denyFirstOpenURL {
		b.denyFirstOpenURL = ""
		redir := b.denyRedirectURL
		if redir == "" {
			redir = in.URL
		}
		return pluginapi.WebBrowserOpenResponse{
			Denied:     true,
			DenyReason: firstNonEmpty(b.denyReason, "cross-origin redirect requires approval"),
			Tab: pluginapi.BrowserTabView{
				ID:        "tab_pending",
				SessionID: in.SessionID,
				URL:       redir,
				Title:     "Redirect Target",
			},
		}
	}
	sid := normalizeSessionKey(in.SessionID)
	tabs := b.tabsBySession[sid]
	if in.NewTab || len(tabs) == 0 {
		b.nextTabSeq++
		tab := pluginapi.BrowserTabView{
			ID:            fmt.Sprintf("tab_%d", b.nextTabSeq),
			SessionID:     sid,
			URL:           in.URL,
			Title:         "Page " + in.URL,
			ActiveForUser: true,
			Viewport:      pluginapi.BrowserViewportSpec{Preset: "responsive", Zoom: 1.0},
		}
		for i := range tabs {
			tabs[i].ActiveForUser = false
		}
		tabs = append(tabs, tab)
		b.tabsBySession[sid] = tabs
		b.activeBySession[sid] = tab.ID
		return pluginapi.WebBrowserOpenResponse{
			Tab:        tab,
			Text:       "body content of " + in.URL,
			TotalChars: len("body content of " + in.URL),
			Elements:   []pluginapi.BrowserElementView{{Index: 1, Ref: "e1", Tag: "button", Role: "button", Text: "Submit", Selector: "button#submit"}},
		}
	}
	tabs[len(tabs)-1].URL = in.URL
	tabs[len(tabs)-1].Title = "Page " + in.URL
	tabs[len(tabs)-1].ActiveForUser = true
	b.tabsBySession[sid] = tabs
	b.activeBySession[sid] = tabs[len(tabs)-1].ID
	return pluginapi.WebBrowserOpenResponse{
		Tab:        tabs[len(tabs)-1],
		Text:       "body content of " + in.URL,
		TotalChars: len("body content of " + in.URL),
	}
}

func (b *fakeBrowserBackend) handleAct(in pluginapi.WebBrowserActRequest) pluginapi.WebBrowserActResponse {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.actCalls = append(b.actCalls, in)
	tabID := firstNonEmpty(in.TabID, "tab_1")
	if b.occludeNextAct {
		b.occludeNextAct = false
		return pluginapi.WebBrowserActResponse{
			TabID:            tabID,
			Action:           firstNonEmpty(in.Action, "click"),
			OK:               false,
			Occluded:         true,
			OccludedBy:       "div.cookie-banner",
			OccludedSelector: "#cookie-modal",
		}
	}
	page := &pluginapi.WebBrowserOpenResponse{
		Tab: pluginapi.BrowserTabView{
			ID:       tabID,
			URL:      "https://example.com/app",
			Title:    "Example App",
			Viewport: pluginapi.BrowserViewportSpec{Preset: "responsive", Zoom: 1.0},
		},
		Text:       "snapshot after " + firstNonEmpty(in.Action, "steps"),
		TotalChars: 32,
	}
	return pluginapi.WebBrowserActResponse{
		TabID:          tabID,
		Action:         in.Action,
		OK:             true,
		URL:            "https://example.com/app",
		Title:          "Example App",
		CompletedSteps: len(in.Steps),
		TotalSteps:     len(in.Steps),
		Page:           page,
	}
}

func (b *fakeBrowserBackend) handleTabs(in pluginapi.WebBrowserTabsRequest) pluginapi.WebBrowserTabsResponse {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tabsCalls = append(b.tabsCalls, in)
	sid := normalizeSessionKey(in.SessionID)
	tabs := b.tabsBySession[sid]
	switch in.Op {
	case "new":
		b.nextTabSeq++
		tab := pluginapi.BrowserTabView{
			ID:            fmt.Sprintf("tab_%d", b.nextTabSeq),
			SessionID:     sid,
			URL:           "about:blank",
			Title:         "New Tab",
			ActiveForUser: true,
			Viewport:      pluginapi.BrowserViewportSpec{Preset: "responsive", Zoom: 1.0},
		}
		tabs = append(tabs, tab)
		b.tabsBySession[sid] = tabs
		b.activeBySession[sid] = tab.ID
	case "switch":
		b.activeBySession[sid] = in.TabID
		for i := range tabs {
			tabs[i].ActiveForUser = tabs[i].ID == in.TabID
		}
		b.tabsBySession[sid] = tabs
	case "close":
		next := make([]pluginapi.BrowserTabView, 0, len(tabs))
		for _, tab := range tabs {
			if tab.ID != in.TabID {
				next = append(next, tab)
			}
		}
		tabs = next
		b.tabsBySession[sid] = tabs
		if len(tabs) > 0 {
			b.activeBySession[sid] = tabs[0].ID
		} else {
			b.activeBySession[sid] = ""
		}
	case "clear_session":
		delete(b.tabsBySession, sid)
		delete(b.activeBySession, sid)
		b.clearedSessions = append(b.clearedSessions, sid)
		tabs = nil
	}
	var active *pluginapi.BrowserTabView
	for i := range tabs {
		if tabs[i].ID == b.activeBySession[sid] {
			cp := tabs[i]
			active = &cp
			break
		}
	}
	return pluginapi.WebBrowserTabsResponse{
		Tabs:      append([]pluginapi.BrowserTabView(nil), tabs...),
		ActiveTab: active,
		MaxTabs:   pluginapi.MaxWebBrowserTabs,
	}
}

func (b *fakeBrowserBackend) handleViewport(in pluginapi.WebBrowserViewportRequest) pluginapi.BrowserTabView {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.viewportCalls = append(b.viewportCalls, in)
	tabID := firstNonEmpty(in.TabID, "tab_1")
	return pluginapi.BrowserTabView{
		ID:       tabID,
		URL:      "https://example.com/",
		Title:    "Example",
		Viewport: in.Viewport,
	}
}

func (b *fakeBrowserBackend) handleScreenshot(in pluginapi.WebBrowserScreenshotRequest) pluginapi.WebBrowserScreenshotResponse {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.screenshotCalls = append(b.screenshotCalls, in)
	return pluginapi.WebBrowserScreenshotResponse{
		TabID:    firstNonEmpty(in.TabID, "tab_1"),
		URL:      "https://example.com/",
		Title:    "Example",
		MediaRef: "media://browser/shot-1.png",
		MIME:     "image/png",
		Width:    1280,
		Height:   720,
		Bytes:    4096,
	}
}

func (b *fakeBrowserBackend) handleSettings(in pluginapi.WebBrowserSettingsRequest) pluginapi.WebBrowserSettingsResponse {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.settingsCalls = append(b.settingsCalls, in)
	switch in.Op {
	case "update":
		if in.Settings != nil {
			next := *in.Settings
			if len(next.ChromeProfiles) == 0 {
				next.ChromeProfiles = b.settings.ChromeProfiles
			}
			if next.ChromeSyncStatus == nil {
				next.ChromeSyncStatus = b.settings.ChromeSyncStatus
			}
			b.settings = next
		}
	case "add_bookmark":
		if in.Bookmark != nil {
			bm := *in.Bookmark
			if bm.ID == "" {
				bm.ID = fmt.Sprintf("bm_%d", len(b.settings.Bookmarks)+1)
			}
			b.settings.Bookmarks = append(b.settings.Bookmarks, bm)
		}
	case "remove_bookmark":
		next := make([]pluginapi.BrowserBookmarkView, 0, len(b.settings.Bookmarks))
		for _, bm := range b.settings.Bookmarks {
			if bm.ID != in.BookmarkKey && bm.URL != in.BookmarkKey {
				next = append(next, bm)
			}
		}
		b.settings.Bookmarks = next
	case "sync_chrome":
		b.chromeSyncCount++
		b.settings.ChromeSyncStatus = &pluginapi.BrowserChromeSyncStatusView{
			Supported:      true,
			Enabled:        true,
			ActiveProfile:  firstNonEmpty(b.settings.ChromeProfile, "Default"),
			LastSyncAtUnix: 1765699200,
			SyncedCount:    64,
		}
	case "clear_site_data":
		b.clearSiteDataCount++
	case "list_profiles":
		return pluginapi.WebBrowserSettingsResponse{
			Settings: pluginapi.BrowserSettingsView{
				ChromeProfiles:   b.settings.ChromeProfiles,
				ChromeSyncStatus: b.settings.ChromeSyncStatus,
			},
		}
	}
	return pluginapi.WebBrowserSettingsResponse{Settings: b.settings}
}

func (b *fakeBrowserBackend) handleLinkRoute(in pluginapi.WebBrowserLinkRouteRequest) pluginapi.WebBrowserLinkRouteResponse {
	b.mu.Lock()
	b.linkRouteCalls = append(b.linkRouteCalls, in)
	override := b.linkRouteOverride
	b.mu.Unlock()
	if override != nil {
		if resp, ok := override(in); ok {
			return resp
		}
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(in.URL)), "javascript:") {
		return pluginapi.WebBrowserLinkRouteResponse{
			Route:  "blocked",
			Reason: "unsafe scheme blocked",
		}
	}
	if in.ForceExternal {
		return pluginapi.WebBrowserLinkRouteResponse{Route: "external"}
	}
	openResp := b.handleOpen(pluginapi.WebBrowserOpenRequest{SessionID: "test-session", URL: in.URL, NewTab: true})
	cp := openResp.Tab
	return pluginapi.WebBrowserLinkRouteResponse{
		Route:   "in_app",
		Handled: true,
		Tab:     &cp,
	}
}

func marshalCapResult(t *testing.T, v any) pluginapi.CapabilityResult {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal cap result: %v", err)
	}
	return pluginapi.CapabilityResult{Data: b}
}

func waitForPublishedDoc(
	t *testing.T,
	h *plugintest.Harness,
	desc string,
	match func(pub pluginapi.UIPublishBody, doc uischema.Document) bool,
) (pluginapi.UIPublishBody, uischema.Document) {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()

	for {
		pubs := h.PublishedUIs()
		for i := len(pubs) - 1; i >= 0; i-- {
			if len(pubs[i].Document) == 0 {
				continue
			}
			doc, err := uischema.DecodeDocument(pubs[i].Document)
			if err != nil {
				t.Fatalf("invalid published document (%s): %v raw=%s", desc, err, string(pubs[i].Document))
			}
			if match(pubs[i], doc) {
				return pubs[i], doc
			}
		}
		select {
		case <-timer.C:
			t.Fatalf("timed out waiting for published doc (%s), total pubs=%d", desc, len(h.PublishedUIs()))
			return pluginapi.UIPublishBody{}, uischema.Document{}
		case <-ticker.C:
		}
	}
}

func waitForPublishedEvent(
	t *testing.T,
	h *plugintest.Harness,
	desc string,
	match func(pub pluginapi.UIPublishBody) bool,
) pluginapi.UIPublishBody {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()

	for {
		pubs := h.PublishedUIs()
		for i := len(pubs) - 1; i >= 0; i-- {
			if pubs[i].Event != "" && match(pubs[i]) {
				return pubs[i]
			}
		}
		select {
		case <-timer.C:
			t.Fatalf("timed out waiting for published event (%s), total pubs=%d", desc, len(h.PublishedUIs()))
			return pluginapi.UIPublishBody{}
		case <-ticker.C:
		}
	}
}

func TestPackageImportsAndPureDocGo(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	fset := token.NewFileSet()
	foundDoc := false
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		raw, err := os.ReadFile(entry.Name())
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", entry.Name(), err)
		}
		file, err := parser.ParseFile(fset, entry.Name(), raw, parser.ParseComments)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", entry.Name(), err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if ident, ok := sel.X.(*ast.Ident); ok && ident.Name == "time" && sel.Sel.Name == "Sleep" {
				t.Fatalf("%s must not invoke time sleep helper", entry.Name())
			}
			return true
		})
		if entry.Name() == "doc.go" {
			foundDoc = true
			if len(file.Decls) != 0 {
				t.Fatalf("doc.go must have 0 declarations, got %d", len(file.Decls))
			}
			if file.Doc == nil || strings.TrimSpace(file.Doc.Text()) == "" {
				t.Fatal("doc.go must have package GoDoc comment")
			}
		}
		for _, imp := range file.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if !strings.Contains(p, ".") {
				continue
			}
			if strings.HasPrefix(p, "github.com/wJiaaa/plume/pkg/") {
				continue
			}
			t.Fatalf("%s imports forbidden package %q", filepath.Base(entry.Name()), p)
		}
	}
	if !foundDoc {
		t.Fatal("missing pure doc.go")
	}
}

func TestManifestValidationAndContractSpec(t *testing.T) {
	m := Manifest(pluginapi.Identity{})
	if m.ID != PluginID || m.ManifestVersion != pluginapi.ManifestVersion || m.Runtime != pluginapi.RuntimeNativeBin {
		t.Fatalf("unexpected default manifest header: %+v", m)
	}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "plume.*") {
		t.Fatalf("expected reserved plume.* namespace error for external Validate(), got %v", err)
	}
	if len(m.Tools) != 6 {
		t.Fatalf("want 6 tools, got %d", len(m.Tools))
	}
	for _, td := range m.Tools {
		if err := pluginapi.ValidateJSONSchema(td.InputSchema); err != nil {
			t.Fatalf("tool %q invalid schema: %v", td.Name, err)
		}
	}
	if len(m.Commands) != 4 {
		t.Fatalf("want 4 commands, got %d", len(m.Commands))
	}
	if len(m.Events) != 3 {
		t.Fatalf("want 3 events, got %d", len(m.Events))
	}
	if len(m.Interceptors) != 1 || m.Interceptors[0].Hook != pluginapi.InterceptModelContext || m.Interceptors[0].Phase != pluginapi.PhaseBefore {
		t.Fatalf("unexpected interceptors: %+v", m.Interceptors)
	}
	if len(m.UISlots) != 4 {
		t.Fatalf("want 4 UI slots, got %d", len(m.UISlots))
	}
	slotByID := make(map[string]pluginapi.UISlotDecl, len(m.UISlots))
	for _, sl := range m.UISlots {
		slotByID[sl.ID] = sl
	}
	if PanelKind != "web-browser" || PanelSlotID != "browser-panel" ||
		LinkOpenerSlotID != "browser-link-opener" || SettingsSlotID != "browser-settings" || StartPaneSlotID != "browser-links" {
		t.Fatal("unexpected exported slot/panel constants")
	}
	if panel := slotByID[PanelSlotID]; panel.Kind != pluginapi.UISlotPanel ||
		panel.Presentation != "" ||
		panel.Entry != "" {
		t.Fatalf("unexpected panel slot: %+v", panel)
	}
	if slotByID[LinkOpenerSlotID].Kind != pluginapi.UISlotLinkOpener ||
		slotByID[SettingsSlotID].Kind != pluginapi.UISlotNativeSettings ||
		slotByID[StartPaneSlotID].Kind != pluginapi.UISlotStartPaneItem {
		t.Fatalf("unexpected non-panel slots: %+v", slotByID)
	}
	for _, grant := range m.Capabilities {
		if grant.Name == pluginapi.CapNetFetch || grant.Name == pluginapi.CapProcessExec {
			t.Fatalf("forbidden capability declared: %s", grant.Name)
		}
	}
	if len(m.Capabilities) != 4 {
		t.Fatalf("want exactly 4 capabilities, got %v", m.Capabilities)
	}

	extID := pluginapi.Identity{
		ID:      "com.example.browser",
		Version: "1.2.3",
		API:     pluginapi.V2_2Range,
	}
	extManifest, runStream := ContractSpec(extID)
	extManifest.Artifacts = map[string]pluginapi.Artifact{
		"darwin-arm64": {
			Path:   "bin/darwin-arm64/plugin",
			SHA256: strings.Repeat("a", 64),
			Size:   2048,
		},
	}
	if err := extManifest.Validate(); err != nil {
		t.Fatalf("external identity Manifest.Validate() failed: %v", err)
	}
	if extManifest.ID != "com.example.browser" {
		t.Fatalf("want external ID com.example.browser, got %q", extManifest.ID)
	}

	// 验证 ContractSpec 每次调用都会构造独立实例并在流关闭后干净退出。
	for round := 0; round < 2; round++ {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			errCh <- runStream(ctx, inR, outW)
		}()
		cancel()
		_ = inW.Close()
		_ = outR.Close()
		select {
		case <-errCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("round %d ContractSpec runStream did not stop on cancel", round)
		}
	}
}

func TestToolsApprovalGuardShortCircuitAndScreenshot(t *testing.T) {
	backend := newFakeBrowserBackend()
	var (
		approveMu    sync.Mutex
		approveReqs  []pluginsdk.ApproveRequest
		approveQueue = []pluginsdk.ApproveResult{
			{Decision: pluginsdk.ApproveDecisionDenied},
			{Decision: pluginsdk.ApproveDecisionAllowOnce},
			{Decision: pluginsdk.ApproveDecisionAllowOnce},
			{Decision: pluginsdk.ApproveDecisionAllowOnce},
			{Decision: pluginsdk.ApproveDecisionDenied},
			{Decision: pluginsdk.ApproveDecisionAlwaysAllow},
		}
	)

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allBrowserCapabilities()...),
		plugintest.WithCapabilityHandler(pluginapi.CapBrowser, backend.capabilityHandler(t)),
		plugintest.WithApproveHandler(func(_ context.Context, req pluginsdk.ApproveRequest) (pluginsdk.ApproveResult, error) {
			approveMu.Lock()
			defer approveMu.Unlock()
			approveReqs = append(approveReqs, req)
			if len(approveQueue) == 0 {
				return pluginsdk.ApproveResult{Decision: pluginsdk.ApproveDecisionAllowOnce}, nil
			}
			res := approveQueue[0]
			approveQueue = approveQueue[1:]
			return res, nil
		}),
	)

	// 1. 首次访问未审批站点并被拒绝，同时触发同回复批处理短路。
	res1, err := h.CallTool(ToolOpen, map[string]any{"url": "https://example.com/docs"})
	if err != nil {
		t.Fatalf("browser_open call error: %v", err)
	}
	if !res1.Result.IsError {
		t.Fatalf("expected denied browser_open to return IsError=true")
	}

	// 同回复中的写交互应被短路拦截，不再调用宿主 CapBrowser/act。
	resSC, err := h.CallTool(ToolAct, map[string]any{"action": "click", "ref": "e1"})
	if err != nil {
		t.Fatalf("short-circuited act error: %v", err)
	}
	if !resSC.Result.IsError || !strings.Contains(resSC.Result.Content, "已短路") {
		t.Fatalf("expected short-circuit error, got: %+v", resSC.Result)
	}
	if len(backend.actCalls) != 0 {
		t.Fatalf("short-circuited act must not call host, got %d calls", len(backend.actCalls))
	}

	// 只读 browser_read 不受短路阻断。
	readRes, err := h.CallTool(ToolRead, map[string]any{"maxChars": 500})
	if err != nil || readRes.Result.IsError {
		t.Fatalf("browser_read failed: err=%v res=%+v", err, readRes.Result)
	}

	// 2. InterceptModelContext(before) 注入 skill_browser.md 并清理批处理短路标记。
	interceptResp, err := h.Intercept(pluginapi.HookInterceptRequest{
		Hook:  pluginapi.InterceptModelContext,
		Phase: pluginapi.PhaseBefore,
	})
	if err != nil {
		t.Fatalf("Intercept failed: %v", err)
	}
	if !strings.Contains(string(interceptResp.Patch), promptSectionSkillID) || !strings.Contains(string(interceptResp.Patch), "browser_open") {
		t.Fatalf("expected skill patch, got %s", string(interceptResp.Patch))
	}

	// 3. 批准后打开成功，同源二次打开不再重复审批；同时发布 StartPaneItem(kind=link)。
	res2, err := h.CallTool(ToolOpen, map[string]any{"url": "https://example.com/docs"})
	if err != nil || res2.Result.IsError {
		t.Fatalf("approved browser_open failed: err=%v res=%+v", err, res2.Result)
	}
	_, startDoc := waitForPublishedDoc(t, h, "start_pane_item", func(_ pluginapi.UIPublishBody, doc uischema.Document) bool {
		return doc.Slot == uischema.SlotStartPaneItem && doc.StartPaneItem != nil && doc.StartPaneItem.Kind == "link"
	})
	if strings.Contains(startDoc.StartPaneItem.TargetPath, ":") {
		t.Fatalf("StartPaneItem.TargetPath must not contain ':', got %q", startDoc.StartPaneItem.TargetPath)
	}

	beforeApprovals := len(approveReqs)
	res3, err := h.CallTool(ToolOpen, map[string]any{"url": "https://example.com/other"})
	if err != nil || res3.Result.IsError {
		t.Fatalf("second same-origin open failed: err=%v res=%+v", err, res3.Result)
	}
	if len(approveReqs) != beforeApprovals {
		t.Fatalf("same-origin open should reuse session approval, got %d -> %d", beforeApprovals, len(approveReqs))
	}

	// 4. 宿主返回跨源 Denied 重定向时再次审批并重试一次。
	backend.mu.Lock()
	backend.denyFirstOpenURL = "https://example.com/redirect"
	backend.denyRedirectURL = "https://other.example.org/login"
	backend.mu.Unlock()
	resRedir, err := h.CallTool(ToolOpen, map[string]any{"url": "https://example.com/redirect"})
	if err != nil || resRedir.Result.IsError {
		t.Fatalf("cross-origin redirect approval retry failed: err=%v res=%+v", err, resRedir.Result)
	}

	// 5. 云元数据 SSRF 即使在 full 权限模式下也必须强制人工审批且 AllowAlways=false。
	resMeta, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		Tool:           ToolOpen,
		PermissionMode: "full",
		Input:          json.RawMessage(`{"url":"http://169.254.169.254/latest/meta-data/"}`),
	})
	if err != nil || resMeta.Result.IsError {
		t.Fatalf("metadata approved call failed: err=%v res=%+v", err, resMeta.Result)
	}
	approveMu.Lock()
	metaReq := approveReqs[len(approveReqs)-1]
	approveMu.Unlock()
	if metaReq.AllowAlways || metaReq.Op != pluginsdk.ApproveOpConfirm || !metaReq.ForceHuman {
		t.Fatalf("cloud metadata must force Op=confirm, AllowAlways=false and ForceHuman=true, got %+v", metaReq)
	}

	// 6. 计划只读模式禁止 browser_open。
	resPlan, err := h.CallToolContext(context.Background(), pluginapi.ToolCall{
		Tool:     ToolOpen,
		ReadOnly: true,
		Input:    json.RawMessage(`{"url":"https://example.com/plan"}`),
	})
	if err != nil || !resPlan.Result.IsError {
		t.Fatalf("expected ReadOnly browser_open to fail, got err=%v res=%+v", err, resPlan.Result)
	}
	_, _ = h.Intercept(pluginapi.HookInterceptRequest{Hook: pluginapi.InterceptModelContext, Phase: pluginapi.PhaseBefore})

	// 7. eval 首次拒绝拦截且不调用宿主，批准 Always 后同源执行成功并缓存。
	actCountBefore := len(backend.actCalls)
	resEvalDeny, err := h.CallTool(ToolAct, map[string]any{"action": "eval", "script": "document.title"})
	if err != nil || !resEvalDeny.Result.IsError {
		t.Fatalf("expected denied eval to fail, got err=%v res=%+v", err, resEvalDeny.Result)
	}
	if len(backend.actCalls) != actCountBefore {
		t.Fatalf("denied eval must not call host act")
	}
	_, _ = h.Intercept(pluginapi.HookInterceptRequest{Hook: pluginapi.InterceptModelContext, Phase: pluginapi.PhaseBefore})
	resEvalOK, err := h.CallTool(ToolAct, map[string]any{
		"steps": []map[string]any{
			{"action": "eval", "script": "document.title"},
			{"action": "wait", "waitMs": 50},
		},
		"read": true,
	})
	if err != nil || resEvalOK.Result.IsError {
		t.Fatalf("approved batched eval failed: err=%v res=%+v", err, resEvalOK.Result)
	}

	// 8. 遮挡点击错误触发批处理短路。
	backend.mu.Lock()
	backend.occludeNextAct = true
	backend.mu.Unlock()
	resOcc, err := h.CallTool(ToolAct, map[string]any{"action": "click", "ref": "e1"})
	if err != nil || !resOcc.Result.IsError || !strings.Contains(resOcc.Result.Content, "occluded") {
		t.Fatalf("expected occluded error, got err=%v res=%+v", err, resOcc.Result)
	}
	_, _ = h.Intercept(pluginapi.HookInterceptRequest{Hook: pluginapi.InterceptModelContext, Phase: pluginapi.PhaseBefore})

	// 9. browser_tabs / browser_viewport / browser_screenshot 完整链路。
	tabsRes, err := h.CallTool(ToolTabs, map[string]any{"action": "list"})
	if err != nil || tabsRes.Result.IsError {
		t.Fatalf("browser_tabs list failed: err=%v res=%+v", err, tabsRes.Result)
	}
	vpRes, err := h.CallTool(ToolViewport, map[string]any{"preset": "mobile", "zoom": 1.25})
	if err != nil || vpRes.Result.IsError {
		t.Fatalf("browser_viewport failed: err=%v res=%+v", err, vpRes.Result)
	}
	shotRes, err := h.CallTool(ToolScreenshot, map[string]any{})
	if err != nil || shotRes.Result.IsError {
		t.Fatalf("browser_screenshot failed: err=%v res=%+v", err, shotRes.Result)
	}
	if len(shotRes.Result.Images) != 1 || !strings.HasPrefix(shotRes.Result.Images[0].URI, "media://") {
		t.Fatalf("expected screenshot Images media ref, got %+v", shotRes.Result.Images)
	}
}
