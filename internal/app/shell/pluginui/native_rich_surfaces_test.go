// native_rich_surfaces_test.go 无头验证 L3 通用宿主原生视图 diff_workspace 与 media_gallery：
// 零 WebView 挂载、200 变更文件大 PR 按需惰性构建（展开 2 文件 Builds==2，其余 198 文件零实例化）、
// 动作交接 Agent 审查、灯箱/谱系/批注衍生/工具卡实时刷新与 120fps 连续滚动 P95 <= 8.33ms 预算。
package pluginui

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/tokens/theme"
)

func makeNativeRichPalette(dark bool) theme.Palette {
	p := kit.PlumePalette(dark, state.AccentPresets[0].Color, 0.5)
	p.Reduced = true
	return p
}

// waitNativeCond 通过信号通道与 Gosched 驱动 tester.Frame() 等待异步条件成立，零阻塞睡眠。
func waitNativeCond(t *testing.T, tt *ui.Tester, wake <-chan struct{}, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if cond() {
			return
		}
		select {
		case <-wake:
		default:
			runtime.Gosched()
		}
	}
	tt.Frame()
	if !cond() {
		t.Fatalf("timed out waiting for %s (texts=%q)", desc, tt.Texts())
	}
}

func nativeP95(samples []time.Duration) (p50, p95, maxDur time.Duration) {
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	p95Idx := (len(sorted)*95 + 99) / 100
	if p95Idx >= len(sorted) {
		p95Idx = len(sorted) - 1
	}
	return sorted[len(sorted)/2], sorted[p95Idx], sorted[len(sorted)-1]
}

func TestRegisterRichNativeViewsZeroWebViewMount(t *testing.T) {
	rt := newFakeRuntime()
	var webViewCalls atomic.Int64
	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		WebViewFactory: func(_ *mygo.Window, opts mygo.WebViewOptions) (WebViewHandle, error) {
			webViewCalls.Add(1)
			return newFakeWebView(opts), nil
		},
	})
	defer mgr.Close()

	RegisterRichNativeViews(mgr, RichSurfaceDeps{})

	for _, key := range []NativeViewKey{
		{Slot: pluginapi.UISlotPage, Kind: pluginapi.NativeViewDiffWorkspace},
		{Slot: pluginapi.UISlotPanel, Kind: pluginapi.NativeViewDiffWorkspace},
		{Slot: pluginapi.UISlotPage, Kind: pluginapi.NativeViewDiff},
		{Slot: pluginapi.UISlotPanel, Kind: pluginapi.NativeViewDiff},
		{Slot: pluginapi.UISlotPage, Kind: pluginapi.NativeViewMediaGallery},
		{Slot: pluginapi.UISlotPanel, Kind: pluginapi.NativeViewMediaGallery},
		{Slot: pluginapi.UISlotPage, Kind: pluginapi.NativeViewGallery},
		{Slot: pluginapi.UISlotPanel, Kind: pluginapi.NativeViewGallery},
		{Slot: pluginapi.UISlotToolCard, Kind: pluginapi.NativeViewMediaGallery},
		{Slot: pluginapi.UISlotToolCard, Kind: pluginapi.NativeViewGallery},
	} {
		if _, ok := mgr.LookupNativeView(key); !ok {
			t.Fatalf("missing registered native view %+v", key)
		}
	}

	entries := []ExternalSlotEntry{
		{
			PluginID: "com.demo.reviews", DisplayName: "Reviews", Generation: "g1",
			Slot: pluginapi.UISlotDecl{
				ID: "pr-inbox", Kind: pluginapi.UISlotPage, Title: "PR Inbox",
				Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewDiffWorkspace,
			},
		},
		{
			PluginID: "com.demo.media", DisplayName: "Media", Generation: "g1",
			Slot: pluginapi.UISlotDecl{
				ID: "gallery", Kind: pluginapi.UISlotPanel, Title: "Studio Gallery",
				Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewMediaGallery,
			},
		},
		{
			PluginID: "com.demo.media", DisplayName: "Media", Generation: "g1",
			Slot: pluginapi.UISlotDecl{
				ID: "media-card", Kind: pluginapi.UISlotToolCard, Title: "Generated Media",
				Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewMediaGallery,
				Tools: []string{"gen_image"},
			},
		},
	}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})

	palSig := ui.NewSignal(makeNativeRichPalette(false))
	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildRailPage(locales.Messages{}, externalSlotKey("com.demo.reviews", "pr-inbox"), 960, 420)
			adapter.BuildPanelBody(locales.Messages{}, stateplugins.PanelBodyReq{
				Kind: externalSlotKey("com.demo.media", "gallery"), TabID: 1, Shown: true, PanelW: 480, PanelH: 300,
			})
			adapter.BuildToolCard(locales.Messages{}, stateplugins.ToolCardReq{
				SessionID: "sess-1", CallID: "call-1", ToolName: "gen_image",
				Details: json.RawMessage(`{"title":"Gen Output","items":[{"id":"img-1","title":"Poster","mediaRef":"media://p1"}]}`),
			})
		})
	}, 1024, 960)
	defer tester.Close()
	tester.Frame()
	tester.Frame()
	assertNativeNoReactiveIssues(t, tester)

	if webViewCalls.Load() != 0 {
		t.Fatalf("RegisterRichNativeViews must instantiate 0 WebViews, got %d", webViewCalls.Load())
	}
	if !tester.HasText("PR Inbox") || !tester.HasText("Studio Gallery") || !tester.HasText("Gen Output") {
		t.Fatalf("expected all 3 host_native views mounted, texts=%q", tester.Texts())
	}
}

func TestNativeDiffWorkspace200FilesLazyDiffBuild(t *testing.T) {
	rt := newFakeRuntime()
	wake := make(chan struct{}, 64)
	notify := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}

	const totalFiles = 200
	files := make([]pluginapi.DiffWorkspaceFile, totalFiles)
	for i := range totalFiles {
		files[i] = pluginapi.DiffWorkspaceFile{
			Path:     fmt.Sprintf("pkg/mod_%03d.go", i),
			Status:   "modified",
			Added:    3,
			Removed:  1,
			PatchRef: fmt.Sprintf("ref-%03d", i),
			Version:  "v1",
		}
	}
	prItem := pluginapi.DiffWorkspaceItem{
		ID: "pr-200", Title: "Large Refactor 200 Files", Repo: "org/plume", Number: 200,
		Author: "alice", Added: 600, Removed: 200, Unread: true,
	}

	var patchRPCs atomic.Int64
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		defer notify()
		switch req.Method {
		case pluginapi.DiffWorkspaceRPCList:
			raw, _ := json.Marshal(pluginapi.DiffWorkspaceListResponse{Items: []pluginapi.DiffWorkspaceItem{prItem}})
			return pluginapi.UIRPCResponse{Result: raw}, nil
		case pluginapi.DiffWorkspaceRPCDetail:
			raw, _ := json.Marshal(pluginapi.DiffWorkspaceDetailResponse{
				Item: prItem, TotalFiles: totalFiles, Files: files, Untrusted: true,
			})
			return pluginapi.UIRPCResponse{Result: raw}, nil
		case pluginapi.DiffWorkspaceRPCPatch:
			patchRPCs.Add(1)
			var pReq pluginapi.DiffWorkspacePatchRequest
			_ = json.Unmarshal(req.Args, &pReq)
			patch := fmt.Sprintf("@@ -1,2 +1,3 @@\n package pkg\n-var old_%s = 1\n+var new_%s = 2\n", pReq.FilePath, pReq.FilePath)
			raw, _ := json.Marshal(pluginapi.DiffWorkspacePatchResponse{
				FilePath: pReq.FilePath, Patch: patch, Version: "v1",
			})
			return pluginapi.UIRPCResponse{Result: raw}, nil
		default:
			return pluginapi.UIRPCResponse{}, nil
		}
	}

	mgr := NewManager(ManagerConfig{Runtime: rt})
	defer mgr.Close()

	var observedCache *diffstream.DiffStateCache
	RegisterRichNativeViews(mgr, RichSurfaceDeps{
		NewDiffCache: func(_ string) *diffstream.DiffStateCache {
			observedCache = diffstream.NewDiffStateCache(diffstream.DiffStateCacheOptions{})
			return observedCache
		},
	})

	entries := []ExternalSlotEntry{{
		PluginID: "com.demo.pr", DisplayName: "PRs", Generation: "g1",
		Slot: pluginapi.UISlotDecl{
			ID: "diff-ws", Kind: pluginapi.UISlotPage, Title: "Diff Hub",
			Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewDiffWorkspace,
		},
	}}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})

	palSig := ui.NewSignal(makeNativeRichPalette(false))
	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			adapter.BuildRailPage(locales.Messages{}, externalSlotKey("com.demo.pr", "diff-ws"), 1180, 720)
		})
	}, 1180, 720)
	defer tester.Close()

	waitNativeCond(t, tester, wake, func() bool { return tester.HasText("Large Refactor 200 Files") }, "diff list load")
	if err := tester.Click("Large Refactor 200 Files"); err != nil {
		t.Fatalf("click PR row failed: %v", err)
	}
	waitNativeCond(t, tester, wake, func() bool { return tester.HasText("pkg/mod_000.go") }, "200-file detail load")

	if observedCache == nil {
		t.Fatalf("expected NewDiffCache hook to be invoked")
	}
	if st := observedCache.Stats(); st.Builds != 0 || patchRPCs.Load() != 0 {
		t.Fatalf("collapsed 200 files must build 0 DiffStates and call 0 patch RPCs, got builds=%d rpcs=%d",
			st.Builds, patchRPCs.Load())
	}

	// 仅展开前 2 个文件，验证 DiffStateCache.Stats().Builds == 2 且其余 198 个文件零实例化。
	if err := tester.Click("pkg/mod_000.go"); err != nil {
		t.Fatalf("expand file 0 failed: %v", err)
	}
	if err := tester.Click("pkg/mod_001.go"); err != nil {
		t.Fatalf("expand file 1 failed: %v", err)
	}
	waitNativeCond(t, tester, wake, func() bool { return observedCache.Stats().Builds == 2 }, "2 lazy DiffState builds")

	if patchRPCs.Load() != 2 {
		t.Fatalf("patch RPC count = %d, want 2 (198 collapsed files must not fetch)", patchRPCs.Load())
	}
	if st := observedCache.Stats(); st.Builds != 2 || st.Entries != 2 {
		t.Fatalf("DiffStateCache stats = %+v, want Builds=2 Entries=2", st)
	}

	// 切换明暗主题后仍无多余构建、无响应式违例。
	palSig.Set(makeNativeRichPalette(true))
	tester.Frame()
	if observedCache.Stats().Builds != 2 {
		t.Fatalf("theme switch must not rebuild DiffStates, got Builds=%d", observedCache.Stats().Builds)
	}
	assertNativeNoReactiveIssues(t, tester)
}

func TestNativeDiffWorkspaceActionHandoffToAgentReview(t *testing.T) {
	rt := newFakeRuntime()
	wake := make(chan struct{}, 32)
	notify := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}

	type actRec struct {
		pluginID string
		act      uischema.HostAction
	}
	actCh := make(chan actRec, 16)

	prItem := pluginapi.DiffWorkspaceItem{ID: "pr-42", Title: "Audit Policy Engine", Unread: true}
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		defer notify()
		switch req.Method {
		case pluginapi.DiffWorkspaceRPCList:
			raw, _ := json.Marshal(pluginapi.DiffWorkspaceListResponse{Items: []pluginapi.DiffWorkspaceItem{prItem}})
			return pluginapi.UIRPCResponse{Result: raw}, nil
		case pluginapi.DiffWorkspaceRPCDetail:
			raw, _ := json.Marshal(pluginapi.DiffWorkspaceDetailResponse{
				Item: prItem,
				Actions: []pluginapi.DiffWorkspaceAction{
					{ID: "review_agent", Label: "Hand off to Agent", Icon: "bot", Style: "primary"},
				},
			})
			return pluginapi.UIRPCResponse{Result: raw}, nil
		case pluginapi.DiffWorkspaceRPCAction:
			readFalse := false
			raw, _ := json.Marshal(pluginapi.DiffWorkspaceActionResponse{
				OK:            true,
				DraftText:     "Please review PR #42 security boundaries",
				OpenURL:       "https://example.com/org/repo/pull/42",
				OpenSessionID: "sess-agent-42",
				Message:       "Review handoff dispatched",
				Unread:        &readFalse,
			})
			return pluginapi.UIRPCResponse{Result: raw}, nil
		default:
			return pluginapi.UIRPCResponse{}, nil
		}
	}

	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		HostActionFn: func(_ context.Context, pluginID string, act uischema.HostAction) (json.RawMessage, error) {
			actCh <- actRec{pluginID: pluginID, act: act}
			notify()
			return json.RawMessage(`{"ok":true}`), nil
		},
	})
	defer mgr.Close()
	RegisterRichNativeViews(mgr, RichSurfaceDeps{})

	nvCtx := NativeViewContext{
		Manager:        mgr,
		PluginID:       "com.demo.reviews",
		SlotID:         "reviews-page",
		SurfaceID:      "diff-handoff",
		SessionID:      "sess-main",
		Slot:           pluginapi.UISlotPage,
		Kind:           pluginapi.NativeViewDiffWorkspace,
		Title:          "Review Hub",
		InitialContext: json.RawMessage(`{"itemId":"pr-42"}`),
	}
	mgr.EnsureNativeViewMounted(nvCtx)

	palSig := ui.NewSignal(makeNativeRichPalette(false))
	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			renderNativeDiffWorkspace(RichSurfaceDeps{}, nvCtx)
		})
	}, 1120, 640)
	defer tester.Close()

	waitNativeCond(t, tester, wake, func() bool { return tester.HasText("Hand off to Agent") }, "detail action button")
	if err := tester.Click("Hand off to Agent"); err != nil {
		t.Fatalf("click action button failed: %v", err)
	}

	gotKinds := map[uischema.HostActionKind]uischema.HostAction{}
	for i := 0; i < 4; i++ {
		select {
		case rec := <-actCh:
			gotKinds[rec.act.Kind] = rec.act
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for host action #%d, got %v", i+1, gotKinds)
		}
	}

	draftAct := gotKinds[uischema.HostActionDraftInSession]
	if draftAct.Target != "sess-main" || draftAct.Payload["text"] != "Please review PR #42 security boundaries" || draftAct.GestureToken == "" {
		t.Fatalf("unexpected draftInSession action: %+v", draftAct)
	}
	openExt := gotKinds[uischema.HostActionOpenExternal]
	if openExt.Target != "https://example.com/org/repo/pull/42" || openExt.GestureToken == "" {
		t.Fatalf("unexpected openExternal action: %+v", openExt)
	}
	openSess := gotKinds[uischema.HostActionOpenSession]
	if openSess.Target != "sess-agent-42" || openSess.GestureToken == "" {
		t.Fatalf("unexpected openSession action: %+v", openSess)
	}
	notifyAct := gotKinds[uischema.HostActionNotify]
	if notifyAct.Payload["title"] != "Review handoff dispatched" {
		t.Fatalf("unexpected notify action: %+v", notifyAct)
	}

	tester.Frame()
	assertNativeNoReactiveIssues(t, tester)
}

func TestNativeMediaGalleryLightboxLineageAnnotateAndToolCard(t *testing.T) {
	rt := newFakeRuntime()
	wake := make(chan struct{}, 64)
	notify := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}

	rootItem := pluginapi.MediaGalleryItem{
		ID: "img-root", Title: "Root Shot", Prompt: "studio portrait", Model: "flux",
		MediaRef: "media://root.png", SessionID: "sess-origin-1", FamilySize: 2,
	}
	childItem := pluginapi.MediaGalleryItem{
		ID: "img-child", Title: "Annotated Shot", Prompt: "highlighted crop", Model: "flux",
		MediaRef: "media://child.png", SessionID: "sess-origin-1", FamilySize: 2,
	}

	annotateRPCCh := make(chan pluginapi.MediaGalleryActionRequest, 4)
	detailIDs := make(chan string, 8)
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		defer notify()
		switch req.Method {
		case pluginapi.MediaGalleryRPCList:
			raw, _ := json.Marshal(pluginapi.MediaGalleryListResponse{Items: []pluginapi.MediaGalleryItem{rootItem, childItem}})
			return pluginapi.UIRPCResponse{Result: raw}, nil
		case pluginapi.MediaGalleryRPCDetail:
			var dReq pluginapi.MediaGalleryDetailRequest
			_ = json.Unmarshal(req.Args, &dReq)
			detailIDs <- dReq.ItemID
			cur := rootItem
			if dReq.ItemID == childItem.ID {
				cur = childItem
			}
			raw, _ := json.Marshal(pluginapi.MediaGalleryDetailResponse{
				Item:   cur,
				Family: []pluginapi.MediaGalleryItem{rootItem, childItem},
				Edges:  []pluginapi.MediaGalleryLineageEdge{{ParentID: rootItem.ID, ChildID: childItem.ID, Relation: "annotated"}},
			})
			return pluginapi.UIRPCResponse{Result: raw}, nil
		case pluginapi.MediaGalleryRPCAction:
			var aReq pluginapi.MediaGalleryActionRequest
			_ = json.Unmarshal(req.Args, &aReq)
			resp := pluginapi.MediaGalleryActionResponse{OK: true}
			switch aReq.ActionID {
			case "annotate":
				annotateRPCCh <- aReq
			case "attach":
				resp.AttachMediaRefs = []string{childItem.MediaRef}
			case "copy":
				resp.CopyMediaRef = childItem.MediaRef
			case "open_session":
				resp.OpenSessionID = childItem.SessionID
			}
			raw, _ := json.Marshal(resp)
			return pluginapi.UIRPCResponse{Result: raw}, nil
		default:
			return pluginapi.UIRPCResponse{}, nil
		}
	}

	actCh := make(chan uischema.HostAction, 16)
	copiedCh := make(chan string, 4)
	mgr := NewManager(ManagerConfig{
		Runtime: rt,
		HostActionFn: func(_ context.Context, _ string, act uischema.HostAction) (json.RawMessage, error) {
			actCh <- act
			notify()
			return json.RawMessage(`{"ok":true}`), nil
		},
	})
	defer mgr.Close()

	deps := RichSurfaceDeps{
		OpenAnnotate: func(_, _, _, _ string, onSaved func(derivedMediaRef string, rawPNG []byte)) {
			onSaved("media://derived-3.png", nil)
		},
		CopyImage: func(_, _, mediaRef string) error {
			copiedCh <- mediaRef
			notify()
			return nil
		},
	}
	RegisterRichNativeViews(mgr, deps)

	nvCtx := NativeViewContext{
		Manager: mgr, PluginID: "com.demo.media", SlotID: "gallery-page", SurfaceID: "gal-main", SessionID: "sess-chat-1",
		Slot: pluginapi.UISlotPage, Kind: pluginapi.NativeViewMediaGallery, Title: "Media Studio",
	}
	mgr.EnsureNativeViewMounted(nvCtx)

	palSig := ui.NewSignal(makeNativeRichPalette(false))
	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			renderNativeMediaGallery(deps, nvCtx)
		})
	}, 960, 640)
	defer tester.Close()

	waitNativeCond(t, tester, wake, func() bool { return tester.HasText("Root Shot") }, "gallery list load")
	if err := tester.Click("Root Shot"); err != nil {
		t.Fatalf("click root card failed: %v", err)
	}
	waitNativeCond(t, tester, wake, func() bool { return tester.HasText("annotated: Annotated Shot") }, "lightbox lineage")

	// 点击谱系子节点无缝跳转到 img-child。
	if err := tester.Click("annotated: Annotated Shot"); err != nil {
		t.Fatalf("click lineage node failed: %v", err)
	}
	var jumped string
	for jumped != "img-child" {
		select {
		case jumped = <-detailIDs:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for lineage jump detail RPC to img-child")
		}
	}
	waitNativeCond(t, tester, wake, func() bool { return tester.HasText("highlighted crop") }, "jumped lightbox detail")

	// 批注保存后应经 media_gallery.action 登记衍生谱系。
	if err := tester.Click(locales.GalleryAnnotate()); err != nil {
		t.Fatalf("click annotate failed: %v", err)
	}
	select {
	case aReq := <-annotateRPCCh:
		if aReq.Params["parentMediaRef"] != "media://child.png" || aReq.Params["mediaRef"] != "media://derived-3.png" || aReq.Params["relation"] != "annotated" {
			t.Fatalf("unexpected annotate action params: %+v", aReq)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for annotate media_gallery.action RPC")
	}

	// 附加到输入框 -> HostActionDraftInSession 带 []any 类型 attachMediaRefs；复制 -> deps.CopyImage；定位会话 -> HostActionOpenSession。
	if err := tester.Click(locales.ImgGenMenuAddToChat()); err != nil {
		t.Fatalf("click attach failed: %v", err)
	}
	if err := tester.Click(locales.LightboxCopyLabel()); err != nil {
		t.Fatalf("click copy failed: %v", err)
	}
	if err := tester.Click(locales.GalleryLocateChat()); err != nil {
		t.Fatalf("click open session failed: %v", err)
	}

	gotActs := map[uischema.HostActionKind]uischema.HostAction{}
	for i := 0; i < 2; i++ {
		select {
		case a := <-actCh:
			gotActs[a.Kind] = a
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for gallery host action #%d", i+1)
		}
	}
	refs, ok := gotActs[uischema.HostActionDraftInSession].Payload["attachMediaRefs"].([]any)
	if !ok || len(refs) != 1 || refs[0] != "media://child.png" || gotActs[uischema.HostActionDraftInSession].GestureToken == "" {
		t.Fatalf("unexpected attach action: %+v", gotActs[uischema.HostActionDraftInSession])
	}
	if gotActs[uischema.HostActionOpenSession].Target != "sess-origin-1" || gotActs[uischema.HostActionOpenSession].GestureToken == "" {
		t.Fatalf("unexpected openSession action: %+v", gotActs[uischema.HostActionOpenSession])
	}
	select {
	case copied := <-copiedCh:
		if copied != "media://child.png" {
			t.Fatalf("CopyImage ref = %q, want media://child.png", copied)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for CopyImage")
	}

	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	assertNativeNoReactiveIssues(t, tester)

	// 验证 (UISlotToolCard, NativeViewMediaGallery)：实时 ui.publish 刷新 + 跳转灯箱 + 附加回输入框。
	entries := []ExternalSlotEntry{{
		PluginID: "com.demo.media", DisplayName: "Media", Generation: "g1",
		Slot: pluginapi.UISlotDecl{
			ID: "media-card", Kind: pluginapi.UISlotToolCard, Title: "Image Gen",
			Presentation: pluginapi.PresentationHostNative, NativeView: pluginapi.NativeViewMediaGallery,
			Tools: []string{"gen_image"},
		},
	}}
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:   mgr,
		CatalogFn: func() []ExternalSlotEntry { return entries },
	})
	cardTester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			adapter.BuildToolCard(locales.Messages{}, stateplugins.ToolCardReq{
				SessionID: "sess-chat-1", CallID: "call-img-1", ToolName: "gen_image",
				Details: json.RawMessage(`{"title":"Pending Render","status":"Running"}`),
			})
		})
	}, 560, 280)
	defer cardTester.Close()
	cardTester.Frame()

	surfaceID := externalSlotKey("com.demo.media", "media-card") + ":call-img-1"
	dispatchTestNativeEvent(t, mgr, "com.demo.media", surfaceID, "media.done", map[string]any{
		"mediaGallery": map[string]any{
			"title":       "Final Poster",
			"status":      "Done",
			"statusTone":  "success",
			"panelTarget": "com.demo.media:gallery",
			"items": []map[string]any{
				{"id": "img-final", "title": "Final Shot", "mediaRef": "media://final.png"},
			},
		},
	})
	waitNativeCond(t, cardTester, wake, func() bool { return cardTester.HasText("Final Poster") }, "tool card live ui.publish")

	if err := cardTester.Click(locales.ImgGenMenuGallery()); err != nil {
		t.Fatalf("click tool card open gallery failed: %v", err)
	}
	if err := cardTester.Click(locales.ImgGenMenuAddToChat()); err != nil {
		t.Fatalf("click tool card attach failed: %v", err)
	}
	cardActs := map[uischema.HostActionKind]uischema.HostAction{}
	for i := 0; i < 2; i++ {
		select {
		case a := <-actCh:
			cardActs[a.Kind] = a
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for tool card host action #%d", i+1)
		}
	}
	openP := cardActs[uischema.HostActionOpenPanel]
	if openP.Target != "com.demo.media:gallery" || openP.Payload["itemId"] != "img-final" || openP.GestureToken == "" {
		t.Fatalf("unexpected tool card openPanel action: %+v", openP)
	}
	draftP := cardActs[uischema.HostActionDraftInSession]
	cardRefs, ok := draftP.Payload["attachMediaRefs"].([]any)
	if !ok || len(cardRefs) != 1 || cardRefs[0] != "media://final.png" || draftP.GestureToken == "" {
		t.Fatalf("unexpected tool card attach action: %+v", draftP)
	}
	assertNativeNoReactiveIssues(t, cardTester)
}

func TestNativeRichSurfaces120fpsScrollP95(t *testing.T) {
	const budget = 8330 * time.Microsecond

	t.Run("DiffWorkspace1000PRListScrollP95", func(t *testing.T) {
		const total = 1000
		allItems := make([]pluginapi.DiffWorkspaceItem, total)
		for i := range total {
			allItems[i] = pluginapi.DiffWorkspaceItem{
				ID: fmt.Sprintf("pr-%04d", i), Title: fmt.Sprintf("PR #%04d Perf Item", i),
				Repo: "org/app", Number: i + 1, Author: "dev", Added: 20, Removed: 5, Unread: i%4 == 0,
			}
		}
		wake := make(chan struct{}, 16)
		rt := newFakeRuntime()
		rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
			var lReq pluginapi.DiffWorkspaceListRequest
			_ = json.Unmarshal(req.Args, &lReq)
			end := min(total, lReq.Offset+pluginapi.MaxViewListLimit)
			raw, _ := json.Marshal(pluginapi.DiffWorkspaceListResponse{
				Items: allItems[lReq.Offset:end], HasMore: end < total,
			})
			select {
			case wake <- struct{}{}:
			default:
			}
			return pluginapi.UIRPCResponse{Result: raw}, nil
		}
		mgr := NewManager(ManagerConfig{Runtime: rt})
		defer mgr.Close()
		nvCtx := NativeViewContext{
			Manager: mgr, PluginID: "com.demo.perf", SlotID: "perf-pr", SurfaceID: "perf-pr-1000",
			Slot: pluginapi.UISlotPage, Kind: pluginapi.NativeViewDiffWorkspace, Title: "PRs 1000",
		}
		mgr.EnsureNativeViewMounted(nvCtx)
		palSig := ui.NewSignal(makeNativeRichPalette(false))
		tester := ui.NewTester(func() {
			theme.Bind(palSig)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				renderNativeDiffWorkspace(RichSurfaceDeps{}, nvCtx)
			})
		}, 1160, 680)
		defer tester.Close()
		waitNativeCond(t, tester, wake, func() bool { return tester.HasText("PR #0000 Perf Item") }, "1000 PR paged list")

		const steps = 50
		durations := make([]time.Duration, 0, steps)
		for range steps {
			start := time.Now()
			tester.Scroll(ui.Point{X: 150, Y: 360}, 0, 140)
			tester.Frame()
			durations = append(durations, time.Since(start))
		}
		if tester.HasText("PR #0000 Perf Item") {
			t.Fatalf("1000-PR scroll did not advance past initial rows")
		}
		assertNativeNoReactiveIssues(t, tester)
		p50, p95, maxDur := nativeP95(durations)
		t.Logf("L3 DiffWorkspace 1000-PR continuous scroll: p50=%v p95=%v max=%v", p50, p95, maxDur)
		if p95 > budget {
			t.Fatalf("DiffWorkspace 1000-PR scroll P95 = %v exceeds 8.33ms budget", p95)
		}
	})

	t.Run("DiffWorkspace200FilesPRScrollP95", func(t *testing.T) {
		const totalFiles = 200
		files := make([]pluginapi.DiffWorkspaceFile, totalFiles)
		for i := range totalFiles {
			files[i] = pluginapi.DiffWorkspaceFile{
				Path: fmt.Sprintf("internal/pkg/file_%03d.go", i), Status: "modified", Added: 12, Removed: 4,
			}
		}
		prItem := pluginapi.DiffWorkspaceItem{ID: "pr-big", Title: "200 Files PR"}
		wake := make(chan struct{}, 16)
		rt := newFakeRuntime()
		rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
			defer func() {
				select {
				case wake <- struct{}{}:
				default:
				}
			}()
			if req.Method == pluginapi.DiffWorkspaceRPCDetail {
				raw, _ := json.Marshal(pluginapi.DiffWorkspaceDetailResponse{
					Item: prItem, TotalFiles: totalFiles, Files: files,
				})
				return pluginapi.UIRPCResponse{Result: raw}, nil
			}
			raw, _ := json.Marshal(pluginapi.DiffWorkspaceListResponse{Items: []pluginapi.DiffWorkspaceItem{prItem}})
			return pluginapi.UIRPCResponse{Result: raw}, nil
		}
		mgr := NewManager(ManagerConfig{Runtime: rt})
		defer mgr.Close()
		nvCtx := NativeViewContext{
			Manager: mgr, PluginID: "com.demo.perf", SlotID: "perf-pr-files", SurfaceID: "perf-pr-200f",
			Slot: pluginapi.UISlotPage, Kind: pluginapi.NativeViewDiffWorkspace, Title: "PR 200 Files",
			InitialContext: json.RawMessage(`{"itemId":"pr-big"}`),
		}
		mgr.EnsureNativeViewMounted(nvCtx)
		palSig := ui.NewSignal(makeNativeRichPalette(false))
		tester := ui.NewTester(func() {
			theme.Bind(palSig)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				renderNativeDiffWorkspace(RichSurfaceDeps{}, nvCtx)
			})
		}, 1160, 680)
		defer tester.Close()
		waitNativeCond(t, tester, wake, func() bool { return tester.HasText("internal/pkg/file_000.go") }, "200 files detail")

		const steps = 50
		durations := make([]time.Duration, 0, steps)
		for range steps {
			start := time.Now()
			tester.Scroll(ui.Point{X: 720, Y: 420}, 0, 90)
			tester.Frame()
			durations = append(durations, time.Since(start))
		}
		if tester.HasText("internal/pkg/file_000.go") {
			t.Fatalf("200-file PR scroll did not advance past initial files")
		}
		assertNativeNoReactiveIssues(t, tester)
		p50, p95, maxDur := nativeP95(durations)
		t.Logf("L3 DiffWorkspace 200-file PR continuous scroll: p50=%v p95=%v max=%v", p50, p95, maxDur)
		if p95 > budget {
			t.Fatalf("DiffWorkspace 200-file scroll P95 = %v exceeds 8.33ms budget", p95)
		}
	})

	t.Run("MediaGallery1000ThumbnailsScrollP95", func(t *testing.T) {
		const total = 1000
		allItems := make([]pluginapi.MediaGalleryItem, total)
		for i := range total {
			allItems[i] = pluginapi.MediaGalleryItem{
				ID: fmt.Sprintf("m-%04d", i), Title: fmt.Sprintf("Media #%04d", i),
				Model: "flux", AspectRatio: "16:9", MediaRef: fmt.Sprintf("media://m-%04d", i),
			}
		}
		wake := make(chan struct{}, 16)
		rt := newFakeRuntime()
		rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
			var lReq pluginapi.MediaGalleryListRequest
			_ = json.Unmarshal(req.Args, &lReq)
			end := min(total, lReq.Offset+pluginapi.MaxViewListLimit)
			raw, _ := json.Marshal(pluginapi.MediaGalleryListResponse{
				Items: allItems[lReq.Offset:end], HasMore: end < total,
			})
			select {
			case wake <- struct{}{}:
			default:
			}
			return pluginapi.UIRPCResponse{Result: raw}, nil
		}
		mgr := NewManager(ManagerConfig{Runtime: rt})
		defer mgr.Close()
		nvCtx := NativeViewContext{
			Manager: mgr, PluginID: "com.demo.perf", SlotID: "perf-gal", SurfaceID: "perf-gal-1000",
			Slot: pluginapi.UISlotPage, Kind: pluginapi.NativeViewMediaGallery, Title: "Gallery 1000",
		}
		mgr.EnsureNativeViewMounted(nvCtx)
		palSig := ui.NewSignal(makeNativeRichPalette(false))
		tester := ui.NewTester(func() {
			theme.Bind(palSig)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				renderNativeMediaGallery(RichSurfaceDeps{}, nvCtx)
			})
		}, 980, 680)
		defer tester.Close()
		waitNativeCond(t, tester, wake, func() bool { return tester.HasText("Media #0000") }, "1000 gallery paged list")

		const steps = 50
		durations := make([]time.Duration, 0, steps)
		for range steps {
			start := time.Now()
			tester.Scroll(ui.Point{X: 480, Y: 360}, 0, 150)
			tester.Frame()
			durations = append(durations, time.Since(start))
		}
		if tester.HasText("Media #0000") {
			t.Fatalf("1000-thumb gallery scroll did not advance past initial rows")
		}
		assertNativeNoReactiveIssues(t, tester)
		p50, p95, maxDur := nativeP95(durations)
		t.Logf("L3 MediaGallery 1000-thumb continuous scroll: p50=%v p95=%v max=%v", p50, p95, maxDur)
		if p95 > budget {
			t.Fatalf("MediaGallery 1000-thumb scroll P95 = %v exceeds 8.33ms budget", p95)
		}
	})
}

func TestNativeDiffWorkspaceLRUEvictionRebuildAndPatchBinary(t *testing.T) {
	rt := newFakeRuntime()
	wake := make(chan struct{}, 64)
	notify := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}

	const totalFiles = 30
	files := make([]pluginapi.DiffWorkspaceFile, totalFiles)
	for i := range totalFiles {
		files[i] = pluginapi.DiffWorkspaceFile{
			Path: fmt.Sprintf("pkg/lru_%02d.go", i), Status: "modified", Added: 2, Removed: 1, Version: "v1",
		}
	}
	prItem := pluginapi.DiffWorkspaceItem{ID: "pr-lru", Title: "LRU Eviction Test PR"}

	var patchRPCs atomic.Int64
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		defer notify()
		switch req.Method {
		case pluginapi.DiffWorkspaceRPCList:
			raw, _ := json.Marshal(pluginapi.DiffWorkspaceListResponse{Items: []pluginapi.DiffWorkspaceItem{prItem}})
			return pluginapi.UIRPCResponse{Result: raw}, nil
		case pluginapi.DiffWorkspaceRPCDetail:
			raw, _ := json.Marshal(pluginapi.DiffWorkspaceDetailResponse{
				Item: prItem, TotalFiles: totalFiles, Files: files,
			})
			return pluginapi.UIRPCResponse{Result: raw}, nil
		case pluginapi.DiffWorkspaceRPCPatch:
			patchRPCs.Add(1)
			var pReq pluginapi.DiffWorkspacePatchRequest
			_ = json.Unmarshal(req.Args, &pReq)
			// 文件 03 仅在 patch 阶段发现为二进制，验证 bodySlot 显示二进制提示而非“无行级差异”。
			if pReq.FilePath == "pkg/lru_03.go" {
				raw, _ := json.Marshal(pluginapi.DiffWorkspacePatchResponse{
					FilePath: pReq.FilePath, Binary: true, Version: "v1",
				})
				return pluginapi.UIRPCResponse{Result: raw}, nil
			}
			patch := fmt.Sprintf("@@ -1,1 +1,2 @@\n package pkg\n+var rebuilt_%s = 1\n", pReq.FilePath)
			raw, _ := json.Marshal(pluginapi.DiffWorkspacePatchResponse{
				FilePath: pReq.FilePath, Patch: patch, Version: "v1",
			})
			return pluginapi.UIRPCResponse{Result: raw}, nil
		default:
			return pluginapi.UIRPCResponse{}, nil
		}
	}

	mgr := NewManager(ManagerConfig{Runtime: rt})
	defer mgr.Close()

	// 容量限定为 2：展开第 3 个文件必然淘汰最旧的第 0 个文件。
	var cache *diffstream.DiffStateCache
	deps := RichSurfaceDeps{
		NewDiffCache: func(_ string) *diffstream.DiffStateCache {
			cache = diffstream.NewDiffStateCache(diffstream.DiffStateCacheOptions{MaxEntries: 2})
			return cache
		},
	}

	nvCtx := NativeViewContext{
		Manager: mgr, PluginID: "com.demo.lru", SlotID: "diff-lru-slot", SurfaceID: "diff-lru",
		Slot: pluginapi.UISlotPage, Kind: pluginapi.NativeViewDiffWorkspace,
		Title: "LRU Diff", InitialContext: json.RawMessage(`{"itemId":"pr-lru"}`),
	}
	mgr.EnsureNativeViewMounted(nvCtx)

	palSig := ui.NewSignal(makeNativeRichPalette(false))
	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			renderNativeDiffWorkspace(deps, nvCtx)
		})
	}, 1120, 420)
	defer tester.Close()

	waitNativeCond(t, tester, wake, func() bool { return tester.HasText("pkg/lru_00.go") }, "lru detail load")

	// 依次展开 00、01、02 触发 LRU 淘汰 00，再展开仅在 patch 发现为二进制的 03。
	for _, fp := range []string{"pkg/lru_00.go", "pkg/lru_01.go", "pkg/lru_02.go", "pkg/lru_03.go"} {
		if err := tester.Click(fp); err != nil {
			t.Fatalf("expand %s failed: %v", fp, err)
		}
	}
	waitNativeCond(t, tester, wake, func() bool {
		return patchRPCs.Load() == 4 && cache != nil && cache.Stats().Evictions >= 1 && tester.HasText(locales.GitDiffBinary())
	}, "LRU eviction and patch binary notice")

	if cache.Has("pr-lru\x00pkg/lru_00.go", "v1") {
		t.Fatalf("expected pkg/lru_00.go to be evicted from size-2 LRU cache")
	}

	// 将文件流滚离顶部使 pkg/lru_00.go 卸载，再滚回顶部触发 bodySlot 重新挂载并经 GetOrBuild 惰性重建。
	buildsBefore := cache.Stats().Builds
	for range 14 {
		tester.Scroll(ui.Point{X: 720, Y: 280}, 0, 120)
		tester.Frame()
	}
	if tester.HasText("pkg/lru_00.go") {
		t.Fatalf("expected pkg/lru_00.go to scroll out of viewport")
	}
	for range 16 {
		tester.Scroll(ui.Point{X: 720, Y: 280}, 0, -140)
		tester.Frame()
	}
	if !tester.HasText("pkg/lru_00.go") {
		t.Fatalf("expected pkg/lru_00.go to scroll back into viewport")
	}
	if !cache.Has("pr-lru\x00pkg/lru_00.go", "v1") || cache.Stats().Builds <= buildsBefore {
		t.Fatalf("evicted expanded file must rebuild via DiffStateCache.GetOrBuild on scroll-back (stats=%+v before=%d)",
			cache.Stats(), buildsBefore)
	}
	if tester.HasText(locales.GitDiffNoLineDiff()) {
		t.Fatalf("rebuilt file or patch-binary file must not misreport no-line-diff notice")
	}
	if patchRPCs.Load() != 4 {
		t.Fatalf("scroll-back rebuild must reuse cached ent.resp without extra patch RPC, got %d", patchRPCs.Load())
	}
	assertNativeNoReactiveIssues(t, tester)
}

func TestNativeMediaGalleryActionRejectedNoHostFallback(t *testing.T) {
	item := pluginapi.MediaGalleryItem{
		ID: "img-deny", Title: "Protected Shot", Prompt: "restricted",
		MediaRef: "media://protected.png", SessionID: "sess-secret",
	}

	for _, tc := range []struct {
		name       string
		rpcErr     error
		resp       pluginapi.MediaGalleryActionResponse
		wantNotify bool
		wantErrCb  bool
	}{
		{
			name:       "rpc_error_aborts_without_fallback",
			rpcErr:     pluginapi.NewError(pluginapi.CodePermissionDenied, "action blocked by policy"),
			wantNotify: false,
			wantErrCb:  true,
		},
		{
			name:       "not_ok_response_only_notifies_without_fallback",
			resp:       pluginapi.MediaGalleryActionResponse{OK: false, Message: "plugin denied action"},
			wantNotify: true,
			wantErrCb:  false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newFakeRuntime()
			wake := make(chan struct{}, 32)
			notify := func() {
				select {
				case wake <- struct{}{}:
				default:
				}
			}
			rpcDone := make(chan struct{}, 8)
			rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
				defer notify()
				switch req.Method {
				case pluginapi.MediaGalleryRPCList:
					raw, _ := json.Marshal(pluginapi.MediaGalleryListResponse{Items: []pluginapi.MediaGalleryItem{item}})
					return pluginapi.UIRPCResponse{Result: raw}, nil
				case pluginapi.MediaGalleryRPCDetail:
					raw, _ := json.Marshal(pluginapi.MediaGalleryDetailResponse{Item: item})
					return pluginapi.UIRPCResponse{Result: raw}, nil
				case pluginapi.MediaGalleryRPCAction:
					defer func() { rpcDone <- struct{}{} }()
					if tc.rpcErr != nil {
						return pluginapi.UIRPCResponse{}, tc.rpcErr
					}
					raw, _ := json.Marshal(tc.resp)
					return pluginapi.UIRPCResponse{Result: raw}, nil
				default:
					return pluginapi.UIRPCResponse{}, nil
				}
			}

			var errHits, copyHits, forbiddenHostActs atomic.Int64
			notifyCh := make(chan uischema.HostAction, 8)
			mgr := NewManager(ManagerConfig{
				Runtime: rt,
				OnError: func(_ string, _ error) {
					errHits.Add(1)
					notify()
				},
				HostActionFn: func(_ context.Context, _ string, act uischema.HostAction) (json.RawMessage, error) {
					if act.Kind == uischema.HostActionNotify {
						notifyCh <- act
					} else {
						forbiddenHostActs.Add(1)
					}
					notify()
					return json.RawMessage(`{"ok":true}`), nil
				},
			})
			defer mgr.Close()

			deps := RichSurfaceDeps{
				CopyImage: func(_, _, _ string) error {
					copyHits.Add(1)
					return nil
				},
			}
			nvCtx := NativeViewContext{
				Manager: mgr, PluginID: "com.demo.media", SlotID: "gal-deny", SurfaceID: "gal-deny-" + tc.name,
				Slot: pluginapi.UISlotPage, Kind: pluginapi.NativeViewMediaGallery,
				SessionID: "sess-chat", Title: "Gallery Deny",
			}
			mgr.EnsureNativeViewMounted(nvCtx)
			palSig := ui.NewSignal(makeNativeRichPalette(false))
			tester := ui.NewTester(func() {
				theme.Bind(palSig)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					renderNativeMediaGallery(deps, nvCtx)
				})
			}, 960, 640)
			defer tester.Close()

			waitNativeCond(t, tester, wake, func() bool { return tester.HasText("Protected Shot") }, "gallery list")
			if err := tester.Click("Protected Shot"); err != nil {
				t.Fatalf("open lightbox failed: %v", err)
			}
			waitNativeCond(t, tester, wake, func() bool { return tester.HasText(locales.ImgGenMenuAddToChat()) }, "lightbox open")

			for _, btn := range []string{locales.ImgGenMenuAddToChat(), locales.LightboxCopyLabel(), locales.GalleryLocateChat()} {
				if err := tester.Click(btn); err != nil {
					t.Fatalf("click %q failed: %v", btn, err)
				}
			}
			for i := 0; i < 3; i++ {
				select {
				case <-rpcDone:
				case <-time.After(2 * time.Second):
					t.Fatalf("timed out waiting for rejected action RPC #%d", i+1)
				}
			}
			if tc.wantNotify {
				for i := 0; i < 3; i++ {
					select {
					case act := <-notifyCh:
						if act.Payload["type"] != "error" || act.Payload["title"] != "plugin denied action" {
							t.Fatalf("unexpected error notify payload: %+v", act)
						}
					case <-time.After(2 * time.Second):
						t.Fatalf("timed out waiting for error notify #%d", i+1)
					}
				}
			}
			if tc.wantErrCb {
				waitNativeCond(t, tester, wake, func() bool { return errHits.Load() == 3 }, "3 error callbacks")
			}
			if forbiddenHostActs.Load() != 0 || copyHits.Load() != 0 {
				t.Fatalf("rejected plugin actions must not fall back to host actions/CopyImage: hostActs=%d copyHits=%d",
					forbiddenHostActs.Load(), copyHits.Load())
			}
			assertNativeNoReactiveIssues(t, tester)
		})
	}
}
