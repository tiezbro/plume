// screenshot_composer_regression_test.go 验证外部插件纯图标 composer_item、动态设置左侧导航注册与窄栏退让防溢出。
package shell

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	setproviders "plume/internal/app/settings/providers"
	"testing"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/screenhost"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/infra/locales"
	"plume/internal/infra/platform/screencap"
	"plume/internal/ui/engines/pluginsurface"
)

// TestExternalComposerIconButtonDynamicSettingsNavAndMediaDraft 验证独立外部插件通过通用原语实现：
// 1) 纯图标 composer_item 显隐、点击携带 gestureToken 与窄栏防溢出；
// 2) settingsNavGroup 自动注册至设置左侧导航栏，卸载/清空后自动消失；
// 3) HostActionDraftInSession 支持通过 attachMediaRefs 将截屏 media:// 附件插入当前会话草稿。
func TestExternalComposerIconButtonDynamicSettingsNavAndMediaDraft(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.PermissionMode = string(agent.PermissionFull)

	gestureMgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(gestureMgr.Close)
	h.app.PluginSurfaces.SetGestureIssuer(func(owner, generation, surfaceID, actionID, targetID string) (string, error) {
		return gestureMgr.IssueDeclarativeGesture(owner, generation, surfaceID, actionID, targetID)
	})
	var gotAction uischema.ActionEvent
	h.app.PluginSurfaces.SetActionCallback(func(_, _, _, _ string, ev uischema.ActionEvent) error {
		gotAction = ev
		return nil
	})

	enabled := true
	extAdapter := pluginui.NewExternalUIAdapter(pluginui.ExternalUIAdapterConfig{
		Surfaces: h.app.PluginSurfaces,
		CatalogFn: func() []pluginui.ExternalSlotEntry {
			if !enabled {
				return nil
			}
			return []pluginui.ExternalSlotEntry{{
				PluginID:    "com.plumeai.screenshot",
				DisplayName: "截屏",
				Generation:  "g1",
				Slot: pluginapi.UISlotDecl{
					Kind:             pluginapi.UISlotNativeSettings,
					ID:               "settings",
					Title:            "截屏",
					Icon:             "camera",
					SettingsNavGroup: pluginapi.SettingsNavAgent,
					Order:            70,
				},
			}}
		},
	})
	h.app.extUI = extAdapter

	// 1. 发布纯图标 composer_item 与 native_settings，验证按钮显示、点击携带 gestureToken。
	h.app.PluginSurfaces.SetSurfaces([]pluginsurface.Surface{
		{
			Owner: "com.plumeai.screenshot", OwnerName: "截屏", Generation: "g1", Revision: 1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotComposerItem,
				ID:            "capture",
				Icon:          "camera",
				Tooltip:       "截屏 (⌥ A)",
			},
		},
		{
			Owner: "com.plumeai.screenshot", OwnerName: "截屏", Generation: "g1", Revision: 1,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotNativeSettings,
				ID:            "settings",
				Title:         "截屏",
				Subtitle:      "全局快捷键截屏",
				Nodes: []uischema.Node{
					{Kind: uischema.NodeToggle, ID: "enabled", Label: "启用屏幕截图", Value: true, SubmitOnChange: true},
				},
			},
		},
	})
	h.notifyAll()
	h.tester.Resize(1280, 760)
	h.settle()

	shotRect, ok := h.tester.Find("截屏 (⌥ A)")
	if !ok || shotRect.W <= 0 {
		t.Fatalf("发布纯图标 composer_item 后应显示圆形截图按钮，texts=%q", h.tester.Texts())
	}
	if err := h.tester.Click("截屏 (⌥ A)"); err != nil {
		t.Fatalf("点击外部截图按钮失败: %v", err)
	}
	h.settle()
	if gotAction.ActionID != "capture" || gotAction.GestureToken == "" {
		t.Fatalf("点击纯图标 composer_item 应提交 capture 且携带 gestureToken，got=%+v", gotAction)
	}

	// 2. 窄栏下按 Level 2 自动收起外部按钮，发送按钮绝不溢出卡片右边界。
	h.app.SidebarOpen = true
	h.setPanelOpen(true)
	h.app.Prefs.PanelWidth = 340
	h.notifyAll()
	h.tester.Resize(960, 760)
	h.settle()
	inputRect, ok := h.tester.Find("消息")
	if !ok {
		t.Fatal("窄栏下未找到输入框")
	}
	sendRect, ok := h.tester.Find("发送")
	if !ok {
		t.Fatal("窄栏下未找到发送按钮")
	}
	if sendRect.X+sendRect.W > inputRect.X+inputRect.W+1-8 {
		t.Fatalf("窄栏下发送按钮溢出卡片边界：send=%+v input=%+v", sendRect, inputRect)
	}

	// 3. 打开设置弹窗：验证外部插件动态注册进「智能体与能力」分组并能渲染其原生设置页；停用后自动消失。
	h.tester.Resize(1280, 760)
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SettingsSectionID("ext-settings:com.plumeai.screenshot")
	h.notifyAll()
	h.settle()
	if !h.tester.HasText("截屏") || !h.tester.HasText("启用屏幕截图") {
		t.Fatalf("动态设置页未渲染外部插件配置，texts=%q", h.tester.Texts())
	}
	enabled = false
	extAdapter.InvalidateCatalogCache()
	h.app.Settings.SettingsSection = state.SecGeneral
	h.notifyAll()
	h.settle()
	if h.tester.HasText("启用屏幕截图") {
		t.Fatalf("切离且停用外部插件后不应再显示其配置")
	}
	if len(h.app.settings.dialog.Plugins.SettingsNavEntries(locales.In("zh-Hans"))) != 0 {
		t.Fatalf("停用外部插件后动态设置左侧导航应自动清空")
	}

	// 4. 验证 HostActionDraftInSession 支持通过 attachMediaRefs 插入截屏图片附件。
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	mediaRef, err := (sessionops.PluginMediaStore{DataDir: h.app.DataDir}).Save(
		context.Background(), sessionops.ScreenCaptureMediaSessionID, "image/png", buf.Bytes(),
	)
	if err != nil {
		t.Fatalf("save capture media failed: %v", err)
	}
	h.app.Settings.SettingsOpen = false
	actErrCh := make(chan error, 1)
	go func() {
		_, actErr := h.app.actions.Handle(context.Background(), "com.plumeai.screenshot", uischema.HostAction{
			Kind:         uischema.HostActionDraftInSession,
			GestureToken: gotAction.GestureToken,
			Payload: map[string]any{
				"append":          true,
				"attachMediaRefs": []any{mediaRef},
			},
		})
		actErrCh <- actErr
	}()
	var draftErr error
	h.applyUntil("HostActionDraftInSession 插入截屏图片附件", func() bool {
		select {
		case draftErr = <-actErrCh:
			return true
		default:
			return false
		}
	})
	if draftErr != nil {
		t.Fatalf("HostActionDraftInSession 失败: %v", draftErr)
	}
	if len(h.app.Composer.Attachments) != 1 {
		t.Fatalf("attachMediaRefs 应插入 1 个图片附件到当前输入框，got=%d", len(h.app.Composer.Attachments))
	}
}

type stubScreenHotkeyBinder struct {
	fn func()
}

func (b *stubScreenHotkeyBinder) Register(_ string, fn func()) error {
	b.fn = fn
	return nil
}

func (b *stubScreenHotkeyBinder) Unregister(_ string) { b.fn = nil }

type stubScreenWindow struct {
	onClosed func()
}

func (w *stubScreenWindow) Close() {
	if w.onClosed != nil {
		w.onClosed()
	}
}
func (w *stubScreenWindow) Focus() {}
func (w *stubScreenWindow) OnClosed(fn func()) func() {
	w.onClosed = fn
	return func() { w.onClosed = nil }
}

// TestScreenHostGesturesVerifyWithPluginUIManager 验证 screenhost 签发的快捷键与截屏手势令牌
// 必须来自 pluginui.Manager 单源登记表，且能被 VerifyHostActionGesture 一次性核验通过，
// 同时拒绝重放、跨插件冒用与旧实例代际。
func TestScreenHostGesturesVerifyWithPluginUIManager(t *testing.T) {
	const (
		pluginID = "com.plumeai.screenshot"
		gen      = "inst:com.plumeai.screenshot:1"
	)
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)

	activeGen := gen
	issuer := mgr.NewActivePluginGestureIssuer(func(pid string) (string, bool) {
		if pid == pluginID && activeGen != "" {
			return activeGen, true
		}
		return "", false
	})

	binder := &stubScreenHotkeyBinder{}
	var gotShortcut pluginapi.ShortcutTriggeredEvent
	svc := screenhost.New(screenhost.Config{
		HotkeyBinder: binder,
		OnShortcutTriggered: func(_ string, ev pluginapi.ShortcutTriggeredEvent) {
			gotShortcut = ev
		},
		IssueGesture:        issuer,
		PermissionAllowedFn: func() bool { return true },
		CaptureScreenFn: func(context.Context) (*screencap.CaptureResult, error) {
			img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
			return &screencap.CaptureResult{Image: img, Bounds: img.Bounds(), Scale: 1}, nil
		},
		WindowFactory: func(mygo.WindowOptions) screenhost.WindowHandle { return &stubScreenWindow{} },
	})
	t.Cleanup(svc.CloseAll)

	if st, err := svc.RegisterShortcut(context.Background(), pluginID, "capture", "Alt+A", 1); err != nil || !st.Registered {
		t.Fatalf("RegisterShortcut failed: st=%+v err=%v", st, err)
	}
	if binder.fn == nil {
		t.Fatal("hotkey handler was not registered")
	}
	binder.fn()
	if gotShortcut.GestureToken == "" {
		t.Fatal("shortcut event must include a gestureToken")
	}
	if mgr.VerifyHostActionGesture("com.other.plugin", gen, "", string(uischema.HostActionDraftInSession), "", gotShortcut.GestureToken) {
		t.Fatal("gestureToken must be rejected for another plugin")
	}
	if mgr.VerifyHostActionGesture(pluginID, "inst:com.plumeai.screenshot:2", "", string(uischema.HostActionDraftInSession), "", gotShortcut.GestureToken) {
		t.Fatal("gestureToken must be rejected for a different generation")
	}
	if !mgr.VerifyHostActionGesture(pluginID, gen, "", string(uischema.HostActionDraftInSession), "", gotShortcut.GestureToken) {
		t.Fatalf("shortcut gestureToken %q was rejected by pluginui.Manager.VerifyHostActionGesture", gotShortcut.GestureToken)
	}
	if mgr.VerifyHostActionGesture(pluginID, gen, "", string(uischema.HostActionDraftInSession), "", gotShortcut.GestureToken) {
		t.Fatalf("replayed shortcut gestureToken %q must be rejected", gotShortcut.GestureToken)
	}

	// 验证未运行的插件不会获签手势令牌，以及 capture 动作的签发令牌可经同一校验链通过。
	if tok := issuer(pluginID, "capture:copy"); tok == "" || !mgr.VerifyHostActionGesture(pluginID, gen, "", string(uischema.HostActionDraftInSession), "", tok) {
		t.Fatalf("capture gestureToken %q must verify for HostActionDraftInSession", tok)
	}
	activeGen = ""
	if tok := issuer(pluginID, "capture:copy"); tok != "" {
		t.Fatalf("inactive plugin must not receive gestureToken, got %q", tok)
	}
}
