// panel_test.go 覆盖浏览器主面板 V23（BuildPanel）核心交互与回归断言：
// 空页自动聚焦与书签芯片不踢焦、多标签切换/关闭/休眠唤醒去重、Agent 锁定底部停止胶囊、
// 跨源审批宿主手势 fail-closed、弹窗回写清墙、崩溃恢复、副窗同步及安全边界。
package browser

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestBrowserPanelEmptyStartViewAutoFocusAndBookmarkChips(t *testing.T) {
	h := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode: "browser",
	})
	h.bookmarks = []browserBookmark{
		{ID: "bm-1", Title: "Example", URL: "https://example.com"},
	}
	initCtx := panelMarshalJSON(panelInitialCtx{AutoFocus: true})
	v, deps := h.buildView("ext:plume.browser:browser-panel", "sess-empty", "main", 1, false, nil, initCtx)

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)
	mZH := locales.In("zh-Hans")

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildPanel(v, deps)
	}, 640, 720)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	inputs := panelTestAccessMatches(tt, mZH.BrowserAddressPlaceholder())
	if len(inputs) < 2 {
		t.Fatalf("空页应挂载工具栏与居中搜索两个输入框，got=%d", len(inputs))
	}
	if !inputs[len(inputs)-1].Focused {
		t.Fatal("空页搜索框应通过声明式 AutoFocus 自动聚焦")
	}
	if !strings.Contains(strings.Join(tt.Texts(), " "), "Example") {
		t.Fatalf("空页应展示已有书签芯片，texts=%v", tt.Texts())
	}

	// 收到 browser.bookmarks_updated 新增书签：仅刷新书签芯片，绝不重建空页搜索框或踢焦。
	remakesBefore := len(tt.Remakes())
	h.emit(panelTopicBookmarksUpdated, panelMarshalJSON(map[string]any{
		"bookmarks": []browserBookmark{
			{ID: "bm-1", Title: "Example", URL: "https://example.com"},
			{ID: "bm-2", Title: "Plume Docs", URL: "https://plume.example.com"},
		},
	}))
	tt.Frame()

	for _, rm := range tt.Remakes()[remakesBefore:] {
		if rm.Remade() && rm.Made > 0 && strings.Contains(rm.At, "toolbar.go") {
			t.Fatalf("刷新书签芯片不应重建工具栏/地址栏: %+v", rm)
		}
		if rm.Remade() && strings.Contains(rm.At, "panel.go") && rm.Inside == "" && rm.Made > 15 {
			t.Fatalf("刷新书签芯片不应重建外层空页视图: %+v", rm)
		}
	}
	inputsAfter := panelTestAccessMatches(tt, mZH.BrowserAddressPlaceholder())
	if len(inputsAfter) < 2 || !inputsAfter[len(inputsAfter)-1].Focused {
		t.Fatal("刷新书签芯片不应踢掉空页搜索框焦点")
	}
	if !strings.Contains(strings.Join(tt.Texts(), " "), "Plume Docs") {
		t.Fatalf("空页应展示新增书签芯片，texts=%v", tt.Texts())
	}

	if err := tt.Click("Plume Docs"); err != nil {
		t.Fatalf("点击书签芯片失败: %v", err)
	}
	tt.Frame()
	req, ok := h.lastActionReq("omnibox")
	if !ok || req.Text != "https://plume.example.com" || req.Params["newTab"] != "true" {
		t.Fatalf("点击空页书签芯片应触发 omnibox(newTab=true)，got=%+v ok=%v", req, ok)
	}
	assertPanelCleanSignals(t, tt)
}

func TestBrowserPanelTabsSwitchCloseDormantWakeupAndDedup(t *testing.T) {
	h := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode:     "browser",
		ActiveID: "tab-1",
		Tabs: []pluginapi.BrowserTabView{
			{ID: "tab-1", URL: "https://one.example.com", Title: "One", ActiveForUser: true, Loaded: true},
			{ID: "tab-2", URL: "https://two.example.com", Title: "Dormant Two", Loaded: false, Loading: false},
		},
	})
	reloadCalls := 0
	var pendingDone func(json.RawMessage, error)
	origCall := h.handleCall
	v, deps := h.buildView("ext:plume.browser:browser-panel", "sess-tabs", "main", 2, false, nil, nil)
	v.Call = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		if method == panelRPCNavigate {
			var req pluginapi.WebSurfaceNavigateRequest
			if panelDecodeJSON(args, &req) && req.Op == "reload" && req.ResourceID == "tab-2" {
				h.calls = append(h.calls, panelTestRPCCall{Method: method, Args: args})
				reloadCalls++
				pendingDone = done
				return
			}
		}
		origCall(method, args, done)
	}

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		theme.With(pal, func() { BuildPanel(v, deps) })
	}, 700, 720)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if !strings.Contains(strings.Join(tt.Texts(), " "), "VIEWPORT:tab-1") {
		t.Fatalf("应经 deps.BuildViewport 挂载已加载标签 tab-1，texts=%v", tt.Texts())
	}

	if err := tt.Click("Dormant Two"); err != nil {
		t.Fatalf("点击切换至休眠标签失败: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if reloadCalls != 1 {
		t.Fatalf("休眠标签多帧重绘应去重仅派发 1 次异步重载，got=%d", reloadCalls)
	}
	mZH := locales.In("zh-Hans")
	if !tt.HasText(mZH.CommonLoading()) {
		t.Fatalf("休眠标签唤醒中应展示加载占位，texts=%v", tt.Texts())
	}

	h.state.Tabs[1].Loaded = true
	if pendingDone != nil {
		pendingDone(panelMarshalJSON(pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true, ActiveID: "tab-2"}), nil)
	}
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), " "), "VIEWPORT:tab-2") {
		t.Fatalf("休眠标签恢复 Loaded=true 后应挂载活视口，texts=%v", tt.Texts())
	}

	panelTestClickNth(t, tt, mZH.BrowserCloseTab(), 1)
	tt.Frame()
	if req, ok := h.lastNavigateReq("close_tab"); !ok || req.ResourceID != "tab-2" {
		t.Fatalf("关闭标签应调用 close_tab(tab-2)，got=%+v ok=%v", req, ok)
	}
	assertPanelCleanSignals(t, tt)
}

func TestBrowserPanelAgentLockBottomStopPillAndTakeover(t *testing.T) {
	h := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode:     "browser",
		ActiveID: "tab-1",
		Tabs: []pluginapi.BrowserTabView{
			{ID: "tab-1", URL: "https://example.com/dashboard", Title: "Dashboard", ActiveForUser: true, Loaded: true},
		},
		AgentLock: &pluginapi.BrowserAgentLockView{
			Locked:      true,
			TabID:       "tab-1",
			ActionLabel: "点击提交",
			StepIndex:   2,
			StepTotal:   4,
		},
	})
	v, deps := h.buildView("ext:plume.browser:browser-panel", "sess-lock", "main", 1, false, nil, nil)

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		theme.With(pal, func() { BuildPanel(v, deps) })
	}, 680, 760)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	mZH := locales.In("zh-Hans")
	allText := strings.Join(tt.Texts(), " ")
	if strings.Contains(allText, mZH.BrowserAgentLockHint()) {
		t.Fatalf("锁定期间不应渲染已移除的顶部大横幅，texts=%q", allText)
	}
	if !tt.HasText(mZH.CommonStop()) {
		t.Fatalf("锁定期间底部居中应展示极简红色停止胶囊 %q，texts=%q", mZH.CommonStop(), allText)
	}

	if err := tt.Click(mZH.CommonStop()); err != nil {
		t.Fatalf("点击底部停止胶囊失败: %v", err)
	}
	tt.Frame()

	if _, ok := h.lastActionReq("stop_takeover"); !ok {
		t.Fatal("点击停止胶囊应发送 stop_takeover RPC")
	}
	if tt.HasText(mZH.CommonStop()) {
		t.Fatalf("解除锁定后底部停止胶囊应隐藏，texts=%v", tt.Texts())
	}
	assertPanelCleanSignals(t, tt)
}

func TestBrowserPanelCrossOriginApprovalAndHostGesture(t *testing.T) {
	h := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode:     "browser",
		ActiveID: "tab-1",
		Tabs: []pluginapi.BrowserTabView{
			{ID: "tab-1", URL: "https://a.example.com", Title: "Site A", ActiveForUser: true, Loaded: true},
		},
		Approvals: []pluginapi.WebSurfaceApprovalView{
			{
				ApprovalID:  "appr-1",
				Kind:        "navigation",
				Title:       "允许跨源访问 https://b.example.com",
				Summary:     "cross-origin navigation",
				Origin:      "https://b.example.com",
				AllowAlways: true,
			},
			{
				ApprovalID:  "appr-meta",
				Kind:        "navigation",
				Title:       "云元数据拦截",
				Summary:     "metadata SSRF guard",
				Origin:      "http://169.254.169.254",
				AllowAlways: false,
			},
		},
	})
	h.gestureErr = errors.New("gesture rejected")
	v, deps := h.buildView("ext:plume.browser:browser-panel", "sess-apr", "main", 3, false, nil, nil)

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		theme.With(pal, func() { BuildPanel(v, deps) })
	}, 720, 760)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	mZH := locales.In("zh-Hans")
	alwaysBtns := panelTestAccessMatches(tt, mZH.ApprovalAllowAlways())
	if len(alwaysBtns) != 1 {
		t.Fatalf("AllowAlways=false 的云元数据审批条严禁渲染始终允许按钮，got=%d", len(alwaysBtns))
	}

	panelTestClickNth(t, tt, mZH.ApprovalAllowOnce(), 0)
	tt.Frame()
	if _, ok := h.lastActionReq("approve_origin"); ok {
		t.Fatal("宿主手势失败时必须 fail-closed 拦截 approve_origin")
	}
	if !strings.Contains(strings.Join(tt.Texts(), " "), "gesture rejected") {
		t.Fatalf("手势失败应展示错误提示，texts=%v", tt.Texts())
	}

	h.gestureErr = nil
	if err := tt.Click(mZH.ApprovalAllowAlways()); err != nil {
		t.Fatalf("点击始终允许失败: %v", err)
	}
	tt.Frame()
	req, ok := h.lastActionReq("approve_origin")
	if !ok || req.GestureToken == "" || req.Params["always"] != "true" || req.Params["origin"] != "https://b.example.com" {
		t.Fatalf("跨源批准应携带真实手势令牌与 always=true，got=%+v ok=%v", req, ok)
	}

	if err := tt.Click(mZH.ApprovalDeny()); err != nil {
		t.Fatalf("点击拒绝失败: %v", err)
	}
	tt.Frame()
	denyReq, ok := h.lastActionReq("deny_approval")
	if !ok || denyReq.GestureToken == "" || denyReq.Params["approvalId"] != "appr-meta" {
		t.Fatalf("跨源拒绝应携带真实手势令牌，got=%+v ok=%v", denyReq, ok)
	}
	assertPanelCleanSignals(t, tt)
}

func TestBrowserPanelPopupWritebackCrashRecoveryAndPopoutSync(t *testing.T) {
	h := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode:     "browser",
		ActiveID: "tab-1",
		Tabs: []pluginapi.BrowserTabView{
			{
				ID:            "tab-1",
				URL:           "https://app.example.com/login",
				Title:         "Sign In",
				ActiveForUser: true,
				Loaded:        true,
				Viewport:      pluginapi.BrowserViewportSpec{Preset: "custom", Width: 480, Height: 360, Zoom: 1.0},
			},
		},
		Wall: &pluginapi.BrowserWallInfo{
			Kind:   "sign-in",
			Reason: "需要登录",
			Hint:   "请在新弹窗完成登录后自动刷新",
		},
	})
	h.reloadNeeded = true
	shownSig := ui.NewSignal(true)
	v, deps := h.buildView("ext:plume.browser:browser-panel", "sess-pop", "popout-win-2", 7, true, shownSig, nil)

	pal := theme.Compute(true, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		theme.With(pal, func() { BuildPanel(v, deps) })
	}, 720, 760)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	foundPopoutSync := false
	for _, call := range h.calls {
		if call.Method == panelRPCSyncMount {
			var req pluginapi.WebSurfaceSyncMountRequest
			if panelDecodeJSON(call.Args, &req) && req.Popout && req.WindowID == "popout-win-2" && req.MountSeq == 7 {
				foundPopoutSync = true
			}
		}
	}
	if !foundPopoutSync {
		t.Fatalf("独立副窗挂载应发送 Popout=true/WindowID/MountSeq 的 sync_mount，calls=%+v", h.calls)
	}
	if !tt.HasText("请在新弹窗完成登录后自动刷新") {
		t.Fatalf("应展示登录墙提示条，texts=%v", tt.Texts())
	}

	h.state.Wall = nil
	h.emit(panelTopicPopupClosed, panelMarshalJSON(map[string]any{
		"mountSeq":    7,
		"wallCleared": true,
		"refresh":     true,
	}))
	tt.Frame()
	if tt.HasText("请在新弹窗完成登录后自动刷新") {
		t.Fatalf("弹窗关闭回写后登录墙提示条应清除，texts=%v", tt.Texts())
	}

	h.state.Notice = "renderer crashed"
	h.emit(panelTopicUpdated, panelMarshalJSON(map[string]any{
		"mountSeq": 7,
		"refresh":  true,
	}))
	tt.Frame()
	mZH := locales.In("zh-Hans")
	if !tt.HasText(mZH.BrowserCrashTitle()) {
		t.Fatalf("崩溃态应展示崩溃恢复提示，texts=%v", tt.Texts())
	}
	if err := tt.Click(mZH.BrowserCrashReload()); err != nil {
		t.Fatalf("点击崩溃恢复按钮失败: %v", err)
	}
	tt.Frame()
	if _, ok := h.lastActionReq("recover_crash"); !ok {
		t.Fatal("点击崩溃恢复按钮应调用 recover_crash")
	}
	assertPanelCleanSignals(t, tt)
}

func TestBrowserPanelEdgeCasesSchemeBlockSessionDeleteStaleEventAndFallback(t *testing.T) {
	h := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode:     "browser",
		ActiveID: "tab-local",
		Tabs: []pluginapi.BrowserTabView{
			{
				ID:            "tab-local",
				URL:           "file:///tmp/demo.html",
				Title:         "Local Demo",
				ActiveForUser: true,
				Loaded:        true,
			},
		},
		Approvals: []pluginapi.WebSurfaceApprovalView{
			{ApprovalID: "appr-nil", Kind: "local_file", Title: "本地文件确认", Origin: "file:///tmp/demo.html"},
		},
	})
	h.nilGesture = true
	h.buildViewportNil = true
	v, deps := h.buildView("ext:plume.browser:browser-panel", "sess-edge", "main", 5, false, nil, nil)

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	mZH := locales.In("zh-Hans")
	tt := ui.NewTester(func() {
		theme.With(pal, func() { BuildPanel(v, deps) })
	}, 680, 720)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. BuildViewport == nil 时优雅渲染占位态，零 panic。
	if !strings.Contains(strings.Join(tt.Texts(), " "), mZH.BrowserWebViewUnavailable()) {
		t.Fatalf("空 BuildViewport 应降级展示不可用占位，texts=%v", tt.Texts())
	}

	// 2. 非 http/https URL 点击外部浏览器打开必须在前端直接拦截并提示。
	if err := tt.Click(mZH.BrowserOpenExternal()); err != nil {
		t.Fatalf("点击外部打开失败: %v", err)
	}
	tt.Frame()
	if _, ok := h.lastActionReq("open_external"); ok {
		t.Fatal("非 http/https 地址绝不能发往 open_external")
	}
	if !tt.HasText(mZH.BrowserSchemeBlocked()) {
		t.Fatalf("拦截非法外链应展示提示 %q，texts=%v", mZH.BrowserSchemeBlocked(), tt.Texts())
	}

	// 3. v.Gesture == nil 时审批操作必须 fail-closed。
	if err := tt.Click(mZH.ApprovalAllowOnce()); err != nil {
		t.Fatalf("点击允许一次失败: %v", err)
	}
	tt.Frame()
	if _, ok := h.lastActionReq("approve_origin"); ok {
		t.Fatal("v.Gesture == nil 时必须 fail-closed 拦截 approve_origin")
	}

	// 4. 过期 MountSeq 的 session_deleted 广播必须被忽略；匹配 MountSeq 才清空全部标签。
	h.emit(panelTopicSessionDeleted, panelMarshalJSON(map[string]any{"mountSeq": 4}))
	tt.Frame()
	if !tt.HasText("Local Demo") {
		t.Fatal("旧 MountSeq 的 session_deleted 事件不应清空当前挂载标签")
	}
	h.emit(panelTopicSessionDeleted, panelMarshalJSON(map[string]any{"mountSeq": 5}))
	tt.Frame()
	if tt.HasText("Local Demo") || tt.HasText(mZH.BrowserEmptyTitle()) || !tt.HasText(mZH.BrowserStartBgBtn()) {
		t.Fatalf("匹配 MountSeq 的 session_deleted 应清空标签回到无冗余标题的起始页，texts=%v", tt.Texts())
	}
	assertPanelCleanSignals(t, tt)
}

func TestBrowserPanelStage35UnavailableCrashBlankTabAndAgentLockInspect(t *testing.T) {
	mZH := locales.In("zh-Hans")
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true

	// 1. WebViewAvailable()==false 时降级展示 BrowserWebViewUnavailable。
	h1 := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode: "browser", ActiveID: "tab-1",
		Tabs: []pluginapi.BrowserTabView{{ID: "tab-1", URL: "https://example.com", Title: "Example", ActiveForUser: true, Loaded: true}},
	})
	v1, deps1 := h1.buildView("ext:plume.browser:browser-panel", "sess-u", "main", 1, false, nil, nil)
	deps1.WebViewAvailable = func() bool { return false }
	tt1 := ui.NewTester(func() { theme.With(pal, func() { BuildPanel(v1, deps1) }) }, 680, 720)
	tt1.SetLocale("zh-Hans")
	tt1.Frame()
	tt1.Frame()
	if !strings.Contains(strings.Join(tt1.Texts(), " "), mZH.BrowserWebViewUnavailable()) {
		t.Fatalf("WebViewAvailable=false 应展示不可用降级文案，texts=%v", tt1.Texts())
	}

	// 2. 标签页 IsCrashed=true 直接呈现崩溃恢复页。
	h2 := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode: "browser", ActiveID: "tab-c",
		Tabs: []pluginapi.BrowserTabView{{ID: "tab-c", URL: "https://example.com", Title: "Crashed", ActiveForUser: true, Loaded: true, IsCrashed: true}},
	})
	v2, deps2 := h2.buildView("ext:plume.browser:browser-panel", "sess-c", "main", 1, false, nil, nil)
	tt2 := ui.NewTester(func() { theme.With(pal, func() { BuildPanel(v2, deps2) }) }, 680, 720)
	tt2.SetLocale("zh-Hans")
	tt2.Frame()
	tt2.Frame()
	if !tt2.HasText(mZH.BrowserCrashTitle()) || !tt2.HasText(mZH.BrowserCrashReload()) {
		t.Fatalf("IsCrashed=true 应直接渲染崩溃恢复页，texts=%v", tt2.Texts())
	}

	// 3. startNewBlankTab 广播清空地址栏草稿；进入 AgentLock 自动退出检视并下发 toggle_inspect(false)。
	h3 := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode: "browser", ActiveID: "tab-i", InspectActive: true,
		Tabs: []pluginapi.BrowserTabView{{ID: "tab-i", URL: "https://example.com/a", Title: "Page A", ActiveForUser: true, Loaded: true}},
	})
	v3, deps3 := h3.buildView("ext:plume.browser:browser-panel", "sess-i", "main", 1, false, nil, nil)
	tt3 := ui.NewTester(func() { theme.With(pal, func() { BuildPanel(v3, deps3) }) }, 680, 720)
	tt3.SetLocale("zh-Hans")
	tt3.Frame()
	tt3.Frame()

	h3.emit(panelTopicUpdated, panelMarshalJSON(map[string]any{"startNewBlankTab": true}))
	tt3.Frame()
	if tt3.HasText("https://example.com/a") {
		t.Fatalf("startNewBlankTab 应清空地址栏进入空白新标签输入态，texts=%v", tt3.Texts())
	}

	h3.emit(panelTopicUpdated, panelMarshalJSON(pluginapi.WebSurfaceStateResponse{
		Mode: "browser", ActiveID: "tab-i", InspectActive: true,
		AgentLock: &pluginapi.BrowserAgentLockView{Locked: true, Phase: "acting", TabID: "tab-i"},
		Tabs:      []pluginapi.BrowserTabView{{ID: "tab-i", URL: "https://example.com/a", Title: "Page A", ActiveForUser: true, Loaded: true}},
	}))
	tt3.Frame()
	act, ok := h3.lastActionReq("toggle_inspect")
	if !ok || act.Params["active"] != "false" {
		t.Fatalf("进入 AgentLock 应下发 toggle_inspect(active=false)，got ok=%v act=%+v", ok, act)
	}
	assertPanelCleanSignals(t, tt3)
}

func TestBrowserPanelBookmarksAsyncOrdering(t *testing.T) {
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true

	// 1. 空白起始页挂载时，新版本事件先于旧 list 响应到达，过期响应与低版本事件均不得回写覆盖。
	hEmpty := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{Mode: "browser"})
	vEmpty, depsEmpty := hEmpty.buildView("ext:plume.browser:browser-panel", "sess-bm-empty", "main", 1, false, nil, nil)

	var deferredList func()
	baseEmptyCall := vEmpty.Call
	vEmpty.Call = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		if method == panelRPCBookmarks {
			var req struct {
				Op string `json:"op"`
			}
			if panelDecodeJSON(args, &req) && req.Op == "list" && deferredList == nil {
				deferredList = func() {
					done(panelMarshalJSON(map[string]any{"version": 1, "bookmarks": []browserBookmark{}}), nil)
				}
				return
			}
		}
		baseEmptyCall(method, args, done)
	}

	ttEmpty := ui.NewTester(func() { theme.With(pal, func() { BuildPanel(vEmpty, depsEmpty) }) }, 720, 720)
	ttEmpty.SetLocale("zh-Hans")
	ttEmpty.Frame()
	ttEmpty.Frame()
	if deferredList == nil {
		t.Fatal("挂载浏览器面板应发出初始 browser.bookmarks list 请求")
	}

	hEmpty.emit(panelTopicBookmarksUpdated, panelMarshalJSON(map[string]any{
		"version": 2,
		"bookmarks": []browserBookmark{
			{ID: "bm-fresh", Title: "Fresh Bookmark", URL: "https://fresh.example"},
		},
	}))
	ttEmpty.Frame()

	deferredList()
	ttEmpty.Frame()
	hEmpty.emit(panelTopicBookmarksUpdated, panelMarshalJSON(map[string]any{
		"version":   1,
		"bookmarks": []browserBookmark{},
	}))
	ttEmpty.Frame()

	if !ttEmpty.HasText("Fresh Bookmark") {
		t.Fatalf("过期 list 或低版本事件不应覆盖已同步的新书签，texts=%v", ttEmpty.Texts())
	}
	assertPanelCleanSignals(t, ttEmpty)

	// 2. 超过 256 字符的长 URL 书签切换直走 browser.bookmarks toggle，不被 WebSurfaceActionRequest.Params 截断。
	longURL := "https://example.com/" + strings.Repeat("segment/", 40)
	hTab := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode:     "browser",
		ActiveID: "tab-bm",
		Tabs: []pluginapi.BrowserTabView{
			{ID: "tab-bm", URL: longURL, Title: "Long Page", ActiveForUser: true, Loaded: true},
		},
	})
	vTab, depsTab := hTab.buildView("ext:plume.browser:browser-panel", "sess-bm-tab", "main", 1, false, nil, nil)
	ttTab := ui.NewTester(func() { theme.With(pal, func() { BuildPanel(vTab, depsTab) }) }, 720, 720)
	ttTab.SetLocale("zh-Hans")
	ttTab.Frame()
	ttTab.Frame()

	mZH := locales.In("zh-Hans")
	if err := ttTab.Click(mZH.BrowserBookmarkAdd()); err != nil {
		t.Fatalf("点击添加书签按钮失败: %v", err)
	}
	ttTab.Frame()
	if len(hTab.bookmarks) != 1 || hTab.bookmarks[0].URL != longURL {
		t.Fatalf("长 URL 书签应完整经 browser.bookmarks toggle 落盘，got=%+v", hTab.bookmarks)
	}
	if !ttTab.HasText(mZH.BrowserBookmarkRemove()) {
		t.Fatalf("切换成功后收藏按钮应变为取消收藏态，texts=%v", ttTab.Texts())
	}
	assertPanelCleanSignals(t, ttTab)
}
