// host_action_test.go 脱离完整 *shell.app 验证 Host.Handle、跨插件拦截、目录/导出授权（A015）、OpenURL 与 Publish。
package actions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/commands"
	pluginruntime "plume/internal/plugin/runtime"
)

func TestHostHandleMetadataValidationAndCloseCancel(t *testing.T) {
	app, rt, _ := newTestAppWithSerialUI(t, "")
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)

	h := New(Deps{
		App:         app,
		RT:          rt,
		PluginUIMgr: func() *pluginui.Manager { return mgr },
	})
	defer h.Close()

	// 无效动作必须直接拒绝。
	if _, err := h.Handle(context.Background(), "ext.demo", uischema.HostAction{}); err == nil {
		t.Fatal("期望空 HostAction 校验失败")
	}

	// SetBadge / SetTitle / SetUnread / Resize 直接并发安全返回。
	raw, err := h.Handle(context.Background(), "ext.demo", uischema.HostAction{
		Kind:    uischema.HostActionSetBadge,
		Target:  "ext:ext.demo:panel",
		Payload: map[string]any{"count": "7"},
	})
	if err != nil {
		t.Fatalf("SetBadge failed: %v", err)
	}
	var badgeRes map[string]any
	if err := json.Unmarshal(raw, &badgeRes); err != nil || badgeRes["count"] != float64(7) {
		t.Fatalf("SetBadge 结果异常: raw=%s err=%v", string(raw), err)
	}
	if ParseHostBadgeCount(map[string]any{"count": -3}) != 0 {
		t.Fatal("负数角标必须钳制为 0")
	}

	if _, err := h.Handle(context.Background(), "ext.demo", uischema.HostAction{
		Kind:    uischema.HostActionSetTitle,
		Target:  "ext:ext.demo:panel",
		Payload: map[string]any{"title": "新标题"},
	}); err != nil {
		t.Fatalf("SetTitle failed: %v", err)
	}
	if _, err := h.Handle(context.Background(), "ext.demo", uischema.HostAction{
		Kind:    uischema.HostActionSetUnread,
		Target:  "ext:ext.demo:panel",
		Payload: map[string]any{"unread": true},
	}); err != nil {
		t.Fatalf("SetUnread failed: %v", err)
	}
	if _, err := h.Handle(context.Background(), "ext.demo", uischema.HostAction{
		Kind:    uischema.HostActionResize,
		Payload: map[string]any{"height": 240},
	}); err != nil {
		t.Fatalf("Resize failed: %v", err)
	}

	// N004: 挂起中的异步 CallUI 在 Host.Close() 时必须立即被取消。
	blockedStarted := make(chan struct{})
	app2, rt2 := newTestAppAndRuntime(t, "", func(_ func()) {
		// 模拟主线程尚未消费异步派发任务，使 CallUI 停留在等待态。
		select {
		case blockedStarted <- struct{}{}:
		default:
		}
	})
	h2 := New(Deps{App: app2, RT: rt2})
	errCh := make(chan error, 1)
	go func() {
		_, hErr := h2.Handle(context.Background(), "ext.demo", uischema.HostAction{
			Kind:   uischema.HostActionNotify,
			Target: "hello",
		})
		errCh <- hErr
	}()
	select {
	case <-blockedStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("等待 CallUI 进入派发超时")
	}
	h2.Close()
	select {
	case hErr := <-errCh:
		if !errors.Is(hErr, context.Canceled) {
			t.Fatalf("Host.Close 应取消在途 Handle，实际 err=%v", hErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Host.Close 后 Handle 未及时退出")
	}
	if _, closedErr := h2.Handle(context.Background(), "ext.demo", uischema.HostAction{Kind: uischema.HostActionResize}); !errors.Is(closedErr, context.Canceled) {
		t.Fatalf("已关闭宿主应拒绝后续 Handle，实际 err=%v", closedErr)
	}
}

func TestHostHandleOpenClosePanelCrossPluginHijackAndFilePreview(t *testing.T) {
	app, rt, uiLoop := newTestAppWithSerialUI(t, "")
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)
	extUI := newTestExtUI(t, mgr, []pluginui.ExternalSlotEntry{
		{
			PluginID: "plume.scheduled", Origin: "builtin", DisplayName: "Scheduled", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "scheduled", Title: "Scheduled"},
		},
		{
			PluginID: "plume.browser", Origin: "builtin", DisplayName: "Browser", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "browser-panel", Title: "Browser"},
		},
		{
			PluginID: "ext.evil", Origin: "local", DisplayName: "Evil", Generation: "g1",
			Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "evil-panel", Title: "Evil"},
		},
	})

	var launched []state.PanelTabKind
	var closedTabs []int
	var forceClosedTabs []int
	var previewedPaths []string
	var sentText, sentSID string
	var draftedSID, draftedText string
	var draftedPaths []string

	tabs := map[int]statewf.PanelTabRef{
		10: {ID: 10, Kind: "ext:plume.browser:browser-panel"},
		20: {ID: 20, Kind: "ext:ext.evil:evil-panel"},
	}

	h := New(Deps{
		App:         app,
		RT:          rt,
		PluginUIMgr: func() *pluginui.Manager { return mgr },
		ExtUI:       func() *pluginui.ExternalUIAdapter { return extUI },
		LaunchPanelKind: func(kind state.PanelTabKind) {
			launched = append(launched, kind)
		},
		ClosePanelTab: func(tabID int) {
			closedTabs = append(closedTabs, tabID)
		},
		ForceClosePanelTab: func(tabID int) {
			forceClosedTabs = append(forceClosedTabs, tabID)
		},
		TabByID: func(tabID int) (statewf.PanelTabRef, bool) {
			ref, ok := tabs[tabID]
			return ref, ok
		},
		MainTabIDsByKind: func(kind state.PanelTabKind) []int {
			var ids []int
			for id, ref := range tabs {
				if ref.Kind == string(kind) {
					ids = append(ids, id)
				}
			}
			return ids
		},
		ResolveFilePreviewPath: func(_, rawPath string) (string, error) {
			if strings.Contains(rawPath, "..") {
				return "", errors.New("path traversal blocked")
			}
			return "/safe/" + rawPath, nil
		},
		OpenFilePreview: func(absPath string) {
			previewedPaths = append(previewedPaths, absPath)
		},
		SendToSession: func(sessionID, text string, _ commands.Delivery) (string, error) {
			sentSID = sessionID
			sentText = text
			return "turn-1", nil
		},
		ApplyComposerDraft: func(target state.DraftTarget, text string, _ bool, attachPaths []string) {
			draftedSID = target.SessionID
			draftedText = text
			draftedPaths = attachPaths
		},
	})
	defer h.Close()

	// 1. 跨插件面板与独立页劫持全部拒绝。
	for _, bad := range []string{
		"ext:plume.browser:browser-panel",
		"ext:plume.scheduled:scheduled",
		"terminal",
		"files",
		"unregistered",
	} {
		_, err := h.Handle(context.Background(), "ext.evil", uischema.HostAction{
			Kind:         uischema.HostActionOpenPanel,
			Target:       bad,
			GestureToken: "g1",
		})
		if err == nil {
			t.Fatalf("跨插件或核心面板目标 %q 必须被拒绝", bad)
		}
	}
	if len(launched) != 0 {
		t.Fatalf("越权打开不应调用 LaunchPanelKind，实际=%v", launched)
	}

	// 2. 本插件自有面板与自有独立页放行。
	if _, err := h.Handle(context.Background(), "ext.evil", uischema.HostAction{
		Kind:         uischema.HostActionOpenPanel,
		Target:       "evil-panel",
		GestureToken: "g2",
	}); err != nil {
		t.Fatalf("本插件自有面板应放行: %v", err)
	}
	if len(launched) != 1 || launched[0] != "ext:ext.evil:evil-panel" {
		t.Fatalf("期望打开 ext:ext.evil:evil-panel，实际=%v", launched)
	}

	if _, err := h.Handle(context.Background(), "plume.scheduled", uischema.HostAction{
		Kind:         uischema.HostActionOpenPanel,
		Target:       "scheduled",
		GestureToken: "g3",
	}); err != nil {
		t.Fatalf("本插件自有独立页应放行: %v", err)
	}
	var activeRail string
	uiLoop.Run(func() { activeRail = app.MainWindow().ActivePluginRailPage })
	if activeRail != "ext:plume.scheduled:scheduled" {
		t.Fatalf("期望切换到自有独立页，实际=%q", activeRail)
	}

	// 3. ClosePanel 跨插件与跨 tabId 严格隔离。
	if _, err := h.Handle(context.Background(), "ext.evil", uischema.HostAction{
		Kind:   uischema.HostActionClosePanel,
		Target: "ext:plume.browser:browser-panel",
	}); err != nil {
		t.Fatalf("ClosePanel 返回意外错误: %v", err)
	}
	if _, err := h.Handle(context.Background(), "ext.evil", uischema.HostAction{
		Kind:    uischema.HostActionClosePanel,
		Target:  "evil-panel",
		Payload: map[string]any{"tabId": 10},
	}); err != nil {
		t.Fatalf("ClosePanel 越权 tabId 返回意外错误: %v", err)
	}
	if len(closedTabs) != 0 || len(forceClosedTabs) != 0 {
		t.Fatalf("跨插件关闭或越权 tabId 不得关闭任何标签: closed=%v force=%v", closedTabs, forceClosedTabs)
	}
	if _, err := h.Handle(context.Background(), "ext.evil", uischema.HostAction{
		Kind:    uischema.HostActionClosePanel,
		Target:  "evil-panel",
		Payload: map[string]any{"surfaceId": "ext:ext.evil:evil-panel:20", "force": true},
	}); err != nil {
		t.Fatalf("本插件精确 surfaceId 强关失败: %v", err)
	}
	if len(forceClosedTabs) != 1 || forceClosedTabs[0] != 20 {
		t.Fatalf("期望强制关闭 tab 20，实际=%v", forceClosedTabs)
	}

	// 4. file_preview 路径校验与正常打开。
	if _, err := h.Handle(context.Background(), "ext.evil", uischema.HostAction{
		Kind:         uischema.HostActionOpenPanel,
		Target:       "file_preview",
		Payload:      map[string]any{"path": "../secret"},
		GestureToken: "g-bad-preview",
	}); err == nil {
		t.Fatal("非法 file_preview 路径应返回错误")
	}
	if _, err := h.Handle(context.Background(), "ext.evil", uischema.HostAction{
		Kind:         uischema.HostActionOpenPanel,
		Target:       "file_preview",
		Payload:      map[string]any{"path": "notes.md"},
		GestureToken: "g-ok-preview",
	}); err != nil {
		t.Fatalf("合法 file_preview 失败: %v", err)
	}
	if len(previewedPaths) != 1 || previewedPaths[0] != "/safe/notes.md" {
		t.Fatalf("期望打开 /safe/notes.md，实际=%v", previewedPaths)
	}

	// 5. Send 与 DraftInSession 路径。
	if _, err := h.Handle(context.Background(), "ext.evil", uischema.HostAction{
		Kind:         uischema.HostActionSend,
		Target:       "sess-1",
		Payload:      map[string]any{"text": "  "},
		GestureToken: "g4",
	}); err == nil {
		t.Fatal("空文本 Send 必须拒绝")
	}
	if _, err := h.Handle(context.Background(), "ext.evil", uischema.HostAction{
		Kind:         uischema.HostActionSend,
		Target:       "sess-1",
		Payload:      map[string]any{"text": "hello agent"},
		GestureToken: "g5",
	}); err != nil {
		t.Fatalf("Send 失败: %v", err)
	}
	if sentSID != "sess-1" || sentText != "hello agent" {
		t.Fatalf("Send 参数不匹配: sid=%q text=%q", sentSID, sentText)
	}

	if _, err := h.Handle(context.Background(), "ext.evil", uischema.HostAction{
		Kind:         uischema.HostActionDraftInSession,
		Target:       "sess-1",
		Payload:      map[string]any{"text": "draft body", "attachMediaRefs": []any{"media://other-sess/a.png"}},
		GestureToken: "g6",
	}); err != nil {
		t.Fatalf("DraftInSession 失败: %v", err)
	}
	if draftedSID != "sess-1" || draftedText != "draft body" || len(draftedPaths) != 0 {
		t.Fatalf("DraftInSession 应丢弃跨会话未授权媒体附件: sid=%q text=%q paths=%v", draftedSID, draftedText, draftedPaths)
	}
}

func TestHostPickDirectoryAndUsageExportAuthFailure_A015(t *testing.T) {
	exportDir := t.TempDir()
	app, rt, uiLoop := newTestAppWithSerialUI(t, "")
	app.Host.OpenDirDialog = func(mygo.OpenDialogOptions) ([]string, error) {
		return []string{exportDir}, nil
	}

	authErr := errors.New("export dir persistence failed")
	h := New(Deps{
		App: app,
		RT:  rt,
		AllowExportDir: func(_, _ string) error {
			return authErr
		},
	})
	defer h.Close()

	// 1. HostActionPickDirectory 授权失败不得返回路径。
	raw, err := h.Handle(context.Background(), "plume.usage", uischema.HostAction{
		Kind:         uischema.HostActionPickDirectory,
		GestureToken: "g-dir",
	})
	if !errors.Is(err, authErr) || len(raw) != 0 {
		t.Fatalf("PickDirectory 授权失败必须返回错误且无载荷: raw=%s err=%v", string(raw), err)
	}

	// 2. A015: PickUsageExportDir 授权失败时无成功提示、不返回未授权路径且不产生任何未授权文件。
	doneCh := make(chan struct {
		path string
		err  error
	}, 1)
	h.PickUsageExportDir(func(picked string, pickErr error) {
		doneCh <- struct {
			path string
			err  error
		}{path: picked, err: pickErr}
	})
	select {
	case res := <-doneCh:
		if res.path != "" || !errors.Is(res.err, authErr) {
			t.Fatalf("A015: 导出授权失败必须返回空路径与错误，实际 path=%q err=%v", res.path, res.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待 PickUsageExportDir 回调超时")
	}
	entries, readErr := os.ReadDir(exportDir)
	if readErr != nil || len(entries) != 0 {
		t.Fatalf("A015: 导出授权失败目录下不得产生任何未授权文件: entries=%v err=%v", entries, readErr)
	}
	var toasts []ui.Toast
	uiLoop.Run(func() { toasts = append([]ui.Toast(nil), app.PendingToasts...) })
	if len(toasts) == 0 {
		t.Fatal("A015: 导出授权失败应记录错误提示")
	}
	for _, toast := range toasts {
		if toast.Type == "success" {
			t.Fatalf("A015: 导出授权失败绝不能出现成功提示: %+v", toast)
		}
	}

	// 3. 授权成功时正常返回路径。
	var authorizedPlugin, authorizedDir string
	hOK := New(Deps{
		App: app,
		RT:  rt,
		AllowExportDir: func(pluginID, dir string) error {
			authorizedPlugin = pluginID
			authorizedDir = dir
			return nil
		},
	})
	defer hOK.Close()

	doneOK := make(chan string, 1)
	hOK.PickUsageExportDir(func(picked string, pickErr error) {
		if pickErr != nil {
			t.Errorf("授权成功不应报错: %v", pickErr)
		}
		doneOK <- picked
	})
	select {
	case got := <-doneOK:
		if got != exportDir || authorizedPlugin != "plume.usage" || authorizedDir != exportDir {
			t.Fatalf("授权成功结果异常: got=%q plugin=%q dir=%q", got, authorizedPlugin, authorizedDir)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待 PickUsageExportDir 成功回调超时")
	}
}

func TestHostOpenURLSecurityGuards(t *testing.T) {
	app, rt, _ := newTestAppWithSerialUI(t, "")
	var opened []string
	h := New(Deps{
		App: app,
		RT:  rt,
		OpenExternal: func(raw string) error {
			opened = append(opened, raw)
			return nil
		},
	})
	defer h.Close()

	// 危险协议与无 Host 链接全部拦截。
	for _, bad := range []string{
		"",
		"file:///etc/passwd",
		"smb://fileserver/share",
		`\\server\share\file`,
		"//evil.example/path",
		"javascript:alert(1)",
		"https://",
	} {
		if _, err := ValidateSafeExternalURL(bad); err == nil {
			t.Fatalf("ValidateSafeExternalURL(%q) 必须拒绝", bad)
		}
		if err := h.OpenURL(bad, "sess-1", true); err == nil {
			t.Fatalf("OpenURL(%q, forceExternal=true) 必须拒绝", bad)
		}
	}

	// 本地 .html 文件在 forceExternal 或无 LinkOpener 接管时绝不落入 OpenExternal。
	localHTML := "file://" + filepath.Join(t.TempDir(), "index.html")
	var blocked *deskweb.SchemeBlockedError
	if err := h.OpenURL(localHTML, "sess-1", true); !errors.As(err, &blocked) {
		t.Fatalf("forceExternal 本地 html 应返回 SchemeBlockedError，实际=%v", err)
	}
	if err := h.OpenURL(localHTML, "sess-1", false); !errors.As(err, &blocked) {
		t.Fatalf("未接管本地 html 应返回 SchemeBlockedError，实际=%v", err)
	}
	if len(opened) != 0 {
		t.Fatalf("被拦截 URL 不得流入 OpenExternal，实际=%v", opened)
	}

	// 合法 https 外链经 actions.OpenURL -> DefaultOpenExternalURL 单向放行且零递归。
	if err := h.OpenURL("https://example.com/docs", "sess-1", true); err != nil {
		t.Fatalf("合法 https 外链打开失败: %v", err)
	}
	if len(opened) != 1 || opened[0] != "https://example.com/docs" {
		t.Fatalf("期望打开 https://example.com/docs，实际=%v", opened)
	}

	// SetOpenExternal 可原子替换外链打开器。
	var replaced []string
	h.SetOpenExternal(func(raw string) error {
		replaced = append(replaced, raw)
		return nil
	})
	if err := h.OpenURL("https://example.com/next", "sess-1", true); err != nil {
		t.Fatalf("替换后合法 https 外链打开失败: %v", err)
	}
	if len(replaced) != 1 || replaced[0] != "https://example.com/next" {
		t.Fatalf("期望替换为新回调打开 https://example.com/next，实际=%v", replaced)
	}
}

func TestHostPublishGenerationFenceAndWebForward(t *testing.T) {
	dataDir := t.TempDir()
	app, rt, _ := newTestAppWithSerialUI(t, dataDir)
	pluginRT := pluginruntime.NewWithOptions(dataDir, rt.Dispatch, func(string) bool { return true })
	t.Cleanup(func() { _ = pluginRT.Close(context.Background()) })

	manifest := pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              "plume.browser",
		DisplayName:     "Browser Probe",
		Version:         "1.0.0",
		API:             pluginapi.V2_2Range,
		Runtime:         pluginapi.RuntimeNativeBin,
		Capabilities:    []pluginapi.CapabilityGrant{{Name: pluginapi.CapBrowser}},
		Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
		Commands: []pluginapi.CommandDecl{
			{Name: "browser-probe", Prefix: "/", Description: "Probe browser runtime"},
		},
	}
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest:  manifest,
		RunStream: serveSimplePluginStream(manifest.ID, manifest.Version, nil, nil, nil),
	}); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin: %v", err)
	}
	if err := pluginRT.RefreshAndSync(context.Background()); err != nil {
		t.Fatalf("RefreshAndSync: %v", err)
	}
	// 触发按需启动获取真实实例代际（利用 CommandHub 空列表触发或 EnsurePluginStarted）。
	_ = pluginRT.SetPluginEnabled(context.Background(), manifest.ID, true)

	mgr := pluginui.NewManager(pluginui.ManagerConfig{Runtime: pluginRT})
	t.Cleanup(mgr.Close)

	var webCalls atomic.Int32
	var lastTopic string
	h := New(Deps{
		App:         app,
		RT:          rt,
		PluginRT:    func() *pluginruntime.Runtime { return pluginRT },
		PluginUIMgr: func() *pluginui.Manager { return mgr },
		HandleWebPublishEvent: func(_ string, _ uint64, body pluginapi.UIPublishBody, _ bool) {
			webCalls.Add(1)
			lastTopic = body.Event
		},
	})
	defer h.Close()

	// 1. 伪造/过期实例代际标签必须直接丢弃。
	h.Publish(manifest.ID, "inst:plume.browser:999999", pluginapi.UIPublishBody{
		SurfaceID: "ext:plume.browser:browser-panel",
		Event:     "web_surface.updated",
	})
	if webCalls.Load() != 0 {
		t.Fatal("过期实例代际事件不得转发给 web 回调")
	}

	// 2. 真实代际匹配（未运行态实例代际由 MatchInstanceGenTag 校验；无运行时时直接放行，这里再验无 runtime 的通用转发与能力检查）。
	hNoRT := New(Deps{
		App:         app,
		RT:          rt,
		PluginRT:    func() *pluginruntime.Runtime { return pluginRT },
		PluginUIMgr: func() *pluginui.Manager { return mgr },
		HandleWebPublishEvent: func(_ string, _ uint64, body pluginapi.UIPublishBody, _ bool) {
			webCalls.Add(1)
			lastTopic = body.Event
		},
	})
	// 确认 HasEnabledPluginCapability 在启用态返回 true，非 web_surface.* 事件不转发。
	if !hNoRT.HasEnabledPluginCapability(manifest.ID, pluginapi.CapBrowser) {
		t.Fatal("期望 plume.browser 具备 CapBrowser 能力")
	}
	if hNoRT.HasEnabledPluginCapability(manifest.ID, pluginapi.CapClipboardWrite) {
		t.Fatal("未声明能力不应返回 true")
	}
	hNoRT.Close()
	// 3. 测试无 runtime 门控下的正常转发：验证 topic 过滤与 Close 阻断。
	var fwdCount atomic.Int32
	hDirect := New(Deps{
		App:         app,
		RT:          rt,
		PluginRT:    func() *pluginruntime.Runtime { return pluginRT },
		PluginUIMgr: func() *pluginui.Manager { return mgr },
		HandleWebPublishEvent: func(_ string, _ uint64, body pluginapi.UIPublishBody, _ bool) {
			fwdCount.Add(1)
			lastTopic = body.Event
		},
	})
	// 触发一次真实内存流启动，确保 InstanceGen > 0。
	_ = pluginRT.CommandHub().ListAll(context.Background())
	genTag, _ := pluginRT.InstanceGeneration(manifest.ID)
	if genTag == "" {
		t.Fatal("期望取得真实实例代际标签")
	}
	hDirect.Publish(manifest.ID, genTag, pluginapi.UIPublishBody{
		SurfaceID: "ext:plume.browser:browser-panel",
		Event:     "other.event",
	})
	if fwdCount.Load() != 0 {
		t.Fatal("非 web_surface.* 事件不得转发给 HandleWebPublishEvent")
	}
	hDirect.Publish(manifest.ID, genTag, pluginapi.UIPublishBody{
		SurfaceID: "ext:plume.browser:browser-panel",
		Event:     "web_surface.open_settings",
	})
	if fwdCount.Load() != 1 || lastTopic != "web_surface.open_settings" {
		t.Fatalf("期望合法代际的 web_surface 事件转发 1 次，实际 count=%d topic=%q", fwdCount.Load(), lastTopic)
	}
	hDirect.Close()
	hDirect.Publish(manifest.ID, genTag, pluginapi.UIPublishBody{
		SurfaceID: "ext:plume.browser:browser-panel",
		Event:     "web_surface.open_settings",
	})
	if fwdCount.Load() != 1 {
		t.Fatal("Close() 后的 Publish 必须静默忽略")
	}
}
