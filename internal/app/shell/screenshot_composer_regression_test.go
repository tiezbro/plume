// screenshot_composer_regression_test.go 验证外部插件纯图标 composer_item、动态设置左侧导航注册与窄栏退让防溢出。
package shell

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/shell/pluginui"
	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
)

// TestExternalComposerIconButtonDynamicSettingsNavAndMediaDraft 验证独立外部插件通过通用原语实现：
// 1) 纯图标 composer_item 显隐、点击携带 gestureToken 与窄栏防溢出；
// 2) settingsNavGroup 自动注册至设置左侧导航栏，卸载/清空后自动消失；
// 3) HostActionDraftInSession 支持通过 attachMediaRefs 将截屏 media:// 附件插入当前会话草稿。
func TestExternalComposerIconButtonDynamicSettingsNavAndMediaDraft(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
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
	h.app.handleDraftInSessionHostAction("", "", uischema.HostAction{
		Kind: uischema.HostActionDraftInSession,
		Payload: map[string]any{
			"append":          true,
			"attachMediaRefs": []any{mediaRef},
		},
	})
	if len(h.app.Composer.Attachments) != 1 {
		t.Fatalf("attachMediaRefs 应插入 1 个图片附件到当前输入框，got=%d", len(h.app.Composer.Attachments))
	}
}
