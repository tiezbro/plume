// settings_test.go 验证 V11（BuildSettings）的初始加载、默认模型（deps.ModelPicker）、
// 跟随主会话开关、关闭标签前确认偏好、保存反馈与失败回滚/重试恢复。
package sidechat

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func TestSettingsLoadModelPickerFollowMainConfirmAndErrorRecovery(t *testing.T) {
	palSig := ui.NewSignal(testLightPalette())
	h := newMockViewHarness()

	storedModel := "claude-sonnet"
	storedConfirm := true
	failNextSetSettings := false
	failNextSetModel := false

	h.callHandler = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		var req map[string]any
		_ = decodeJSON(args, &req)
		switch method {
		case rpcGetSettings:
			done(marshalJSON(map[string]any{
				"defaultModelId":  storedModel,
				"confirmCloseTab": storedConfirm,
			}), nil)
		case rpcSetDefaultModel:
			if failNextSetModel {
				failNextSetModel = false
				done(nil, errors.New("kv write denied"))
				return
			}
			if m, ok := req["defaultModelId"].(string); ok {
				storedModel = m
			}
			done(marshalJSON(map[string]any{
				"ok": true, "defaultModelId": storedModel, "confirmCloseTab": storedConfirm,
			}), nil)
		case rpcSetSettings:
			if failNextSetSettings {
				failNextSetSettings = false
				done(nil, errors.New("disk full"))
				return
			}
			if m, ok := req["defaultModelId"].(string); ok {
				storedModel = m
			}
			if b, ok := req["confirmCloseTab"].(bool); ok {
				storedConfirm = b
			}
			done(marshalJSON(map[string]any{
				"ok": true, "defaultModelId": storedModel, "confirmCloseTab": storedConfirm,
			}), nil)
		default:
			done(json.RawMessage(`{"ok":true}`), nil)
		}
	}

	var pickerOpts ModelPickerOptions
	v := h.makeView(pluginsurface.View{
		PluginID:  "plume.side-chat",
		SlotID:    "settings",
		SurfaceID: "settings-sidechat",
		WindowID:  "win-settings",
	})

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildSettings(v, Deps{
			ModelPicker: func(opts ModelPickerOptions) {
				pickerOpts = opts
				lbl := "跟随主会话"
				if opts.Selected != "" {
					lbl = opts.Selected
				}
				action.Button(action.ButtonSpec{
					Key:   opts.Key + "-trigger",
					Label: func() string { return "MODEL:" + lbl },
					Size:  action.SizeMD,
					Tone:  action.ToneOutline,
					OnClick: func() {
						if opts.OnSelect != nil {
							opts.OnSelect("gpt-5")
						}
					},
				})
			},
		})
	}, 520, 480)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. 挂载期调用 sidechat.get_settings 加载并回显初始模型。
	if pickerOpts.Key == "" || pickerOpts.Width != 168 || pickerOpts.OpenNow == nil || !tt.HasText("MODEL:claude-sonnet") {
		t.Fatalf("应加载并回显默认模型 claude-sonnet 且传递 Width=168/OpenNow，opts=%+v texts=%q", pickerOpts, tt.Texts())
	}

	// 2. 通过 deps.ModelPicker 切换模型 -> 调用 sidechat.set_default_model 并提示已保存。
	if err := tt.Click("MODEL:claude-sonnet"); err != nil {
		t.Fatalf("点击模型选择器失败: %v", err)
	}
	tt.Frame()
	if storedModel != "gpt-5" || !tt.HasText("MODEL:gpt-5") || !tt.HasText("侧边聊天设置已保存") {
		t.Fatalf("切换默认模型后应持久化并显示保存反馈: stored=%q texts=%q", storedModel, tt.Texts())
	}

	// 3. 打开「跟随主会话模型」开关 -> 发送 defaultModelId=""；关闭后恢复上次自定义模型 gpt-5。
	if err := tt.Click("跟随主会话模型"); err != nil {
		t.Fatalf("开启跟随主会话开关失败: %v", err)
	}
	tt.Frame()
	if storedModel != "" || !tt.HasText("MODEL:跟随主会话") {
		t.Fatalf("开启跟随主会话应清空默认模型，stored=%q texts=%q", storedModel, tt.Texts())
	}

	if err := tt.Click("跟随主会话模型"); err != nil {
		t.Fatalf("关闭跟随主会话开关失败: %v", err)
	}
	tt.Frame()
	if storedModel != "gpt-5" || !tt.HasText("MODEL:gpt-5") {
		t.Fatalf("关闭跟随主会话应恢复上次选定模型 gpt-5，stored=%q texts=%q", storedModel, tt.Texts())
	}

	// 4. 切换「关闭标签前确认」遇到持久化失败 -> 回滚状态 + 展示错误与重试 -> 点重试成功。
	failNextSetSettings = true
	if err := tt.Click("关闭标签前确认"); err != nil {
		t.Fatalf("切换关闭确认开关失败: %v", err)
	}
	tt.Frame()
	if !storedConfirm || !tt.HasText("disk full") {
		t.Fatalf("保存失败应回滚并展示错误提示: storedConfirm=%v texts=%q", storedConfirm, tt.Texts())
	}
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("点击错误重试失败: %v", err)
	}
	tt.Frame()
	if storedConfirm || !tt.HasText("侧边聊天设置已保存") {
		t.Fatalf("重试后应成功保存 confirmCloseTab=false，storedConfirm=%v texts=%q", storedConfirm, tt.Texts())
	}

	// 5. 默认模型写失败亦应回滚并可恢复。
	failNextSetModel = true
	if err := tt.Click("跟随主会话模型"); err != nil {
		t.Fatalf("再次开启跟随主会话失败: %v", err)
	}
	tt.Frame()
	if storedModel != "gpt-5" || !tt.HasText("kv write denied") || !tt.HasText("MODEL:gpt-5") {
		t.Fatalf("默认模型写失败必须回滚至 gpt-5，stored=%q texts=%q", storedModel, tt.Texts())
	}
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("重试默认模型保存失败: %v", err)
	}
	tt.Frame()
	if storedModel != "" || !tt.HasText("侧边聊天设置已保存") {
		t.Fatalf("重试后应成功写入空默认模型，stored=%q texts=%q", storedModel, tt.Texts())
	}

	// 6. 外部推送 settings.updated 同步回显。
	h.emit(topicSettingsUpdated, map[string]any{
		"defaultModelId":  "gemini-2.5",
		"confirmCloseTab": true,
	})
	tt.Frame()
	if !tt.HasText("MODEL:gemini-2.5") {
		t.Fatalf("外部 settings.updated 推送应同步界面模型，texts=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestSettingsInitialLoadFailureAndRetry(t *testing.T) {
	palSig := ui.NewSignal(testLightPalette())
	h := newMockViewHarness()
	loads := 0
	h.callHandler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		if method == rpcGetSettings {
			loads++
			if loads == 1 {
				done(nil, errors.New("backend starting"))
				return
			}
			done(marshalJSON(map[string]any{"defaultModelId": "o3-mini", "confirmCloseTab": false}), nil)
		}
	}

	v := h.makeView(pluginsurface.View{SurfaceID: "settings-retry"})
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildSettings(v, Deps{})
	}, 480, 420)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if !tt.HasText("backend starting") {
		t.Fatalf("初次加载失败应显示错误横幅，texts=%q", tt.Texts())
	}
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("点击重载重试失败: %v", err)
	}
	tt.Frame()
	if loads != 2 || !tt.HasText("o3-mini") || tt.HasText("backend starting") {
		t.Fatalf("重载成功后应显示 o3-mini 并清除错误，loads=%d texts=%q", loads, tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestSettingsFollowMainOffWithNoCustomModelBouncesAndOpensPicker(t *testing.T) {
	palSig := ui.NewSignal(testLightPalette())
	h := newMockViewHarness()
	storedModel := ""
	setModelCalls := 0
	h.callHandler = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		var req map[string]any
		_ = decodeJSON(args, &req)
		switch method {
		case rpcGetSettings:
			done(marshalJSON(map[string]any{"defaultModelId": storedModel, "confirmCloseTab": true}), nil)
		case rpcSetDefaultModel:
			setModelCalls++
			if m, ok := req["defaultModelId"].(string); ok {
				storedModel = m
			}
			done(marshalJSON(map[string]any{"ok": true, "defaultModelId": storedModel, "confirmCloseTab": true}), nil)
		default:
			done(json.RawMessage(`{"ok":true}`), nil)
		}
	}

	var capturedOpts ModelPickerOptions
	v := h.makeView(pluginsurface.View{SurfaceID: "settings-bounce"})
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildSettings(v, Deps{
			ModelPicker: func(opts ModelPickerOptions) {
				capturedOpts = opts
				lbl := "跟随主会话"
				if opts.Selected != "" {
					lbl = opts.Selected
				}
				action.Button(action.ButtonSpec{
					Key:   opts.Key + "-pick",
					Label: func() string { return "PICK:" + lbl },
					Size:  action.SizeMD,
					Tone:  action.ToneOutline,
					OnClick: func() {
						if opts.OnSelect != nil {
							opts.OnSelect("claude-opus")
						}
					},
				})
			},
		})
	}, 520, 480)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if capturedOpts.OpenNow == nil || capturedOpts.OpenNow.Peek() != 0 {
		t.Fatalf("初始 OpenNow 应为 0，got=%v", capturedOpts.OpenNow)
	}
	// 无自定义模型时尝试关掉「跟随主会话模型」：立即回弹保持开启态、不发空保存 RPC、并递增 OpenNow 弹出模型选择器。
	if err := tt.Click("跟随主会话模型"); err != nil {
		t.Fatalf("点击跟随主会话开关失败: %v", err)
	}
	tt.Frame()
	if setModelCalls != 0 {
		t.Fatalf("无自定义模型时关闭跟随开关不应写入空模型 RPC，got=%d", setModelCalls)
	}
	if capturedOpts.OpenNow.Peek() != 1 {
		t.Fatalf("关闭跟随开关后应递增 OpenNow 触发展开模型选择器，got=%d", capturedOpts.OpenNow.Peek())
	}
	if sw, ok := tt.AccessByRole(ui.RoleSwitch, "跟随主会话模型"); !ok || !sw.Checked {
		t.Fatalf("未选定自定义模型前开关必须保持开启态，ok=%v checked=%v", ok, sw.Checked)
	}

	// 随后用户真正选定模型 claude-opus：持久化并切换开关至关闭态。
	if err := tt.Click("PICK:跟随主会话"); err != nil {
		t.Fatalf("在模型选择器中选定模型失败: %v", err)
	}
	tt.Frame()
	if setModelCalls != 1 || storedModel != "claude-opus" {
		t.Fatalf("选定模型后应保存 claude-opus，calls=%d stored=%q", setModelCalls, storedModel)
	}
	if sw, ok := tt.AccessByRole(ui.RoleSwitch, "跟随主会话模型"); !ok || sw.Checked {
		t.Fatalf("选定自定义模型后跟随开关应切为关闭态，ok=%v checked=%v", ok, sw.Checked)
	}
	assertCleanReactive(t, tt)
}
