// reactive_theme_locale_test.go 回归验证 V09/V10/V11 在明暗主题、减弱动效与中英文热切下
// 零重建、容器节点身份稳定、文案原地切换且响应式信号审计洁净。
package sidechat

import (
	"encoding/json"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func TestSideChatThemeAndLocaleSwitchZeroRebuildAndCleanReactive(t *testing.T) {
	light := testLightPalette()
	palSig := ui.NewSignal(light)

	hPanel := newMockViewHarness()
	hDispatch := newMockViewHarness()
	hSettings := newMockViewHarness()
	hSettings.callHandler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		if method == rpcGetSettings {
			done(marshalJSON(map[string]any{"defaultModelId": "", "confirmCloseTab": true}), nil)
			return
		}
		done(json.RawMessage(`{"ok":true}`), nil)
	}

	panelView := hPanel.makeView(pluginsurface.View{
		SurfaceID:      "p8-panel",
		OwnerSessionID: "parent-p8",
		InitialContext: marshalJSON(pluginapi.ChildSessionViewState{
			ParentSessionID: "parent-p8",
			ActiveTabID:     "t-p8",
			SessionID:       "side-p8",
			AllowAddTab:     true,
			Tabs:            []pluginapi.ChildSessionTabItem{{ID: "t-p8", SessionID: "side-p8", Title: "侧聊 P8", Closable: true}},
			AboveComposerBanners: []pluginapi.ChildSessionBanner{
				{
					ID: "dispatch-p8", Title: "核对主题零重建", Text: "已排队", Tone: "info",
					Actions: []pluginapi.ChildSessionAction{{ID: "dispatch_withdraw:p8", Label: "撤回"}},
				},
			},
		}),
	})
	dispatchView := hDispatch.makeView(pluginsurface.View{
		SurfaceID:      "p8-dispatch",
		SessionID:      "side-p8",
		OwnerSessionID: "parent-p8",
		InitialContext: makeDispatchToolCtx("call-p8", "tk-p8", "核对并发契约", "确认主题与语言热切零重建", nil),
	})
	settingsView := hSettings.makeView(pluginsurface.View{
		SurfaceID: "p8-settings",
	})

	outerBuilds := 0
	childBuilds := 0
	var wrapEl ui.Element

	tt := ui.NewTester(func() {
		outerBuilds++
		theme.Bind(palSig)
		ui.Column().Key("p8-sidechat-all").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(10)).Ref(&wrapEl).Children(func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(180)).Children(func() {
				BuildPanel(panelView, Deps{
					BuildChild: func(sid string, aboveComposer func()) {
						childBuilds++
						ui.Column().Style(s.Width(s.Fill), s.Grow(1)).Children(func() {
							ui.Text("CHILD:" + sid)
							if aboveComposer != nil {
								aboveComposer()
							}
						})
					},
				})
			})
			BuildDispatch(dispatchView, Deps{})
			BuildSettings(settingsView, Deps{})
		})
	}, 720, 760)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if outerBuilds != 1 || childBuilds != 1 {
		t.Fatalf("初始挂载应仅构建一次，outer=%d child=%d", outerBuilds, childBuilds)
	}
	wrapBefore := wrapEl
	if !tt.HasText("交给主会话") || !tt.HasText("关闭标签前确认") || !tt.HasText("跟随主会话模型") {
		t.Fatalf("中文初始渲染文案缺失，texts=%q", tt.Texts())
	}

	// 热切暗色主题与减弱动效。
	dark := theme.Compute(true, theme.AccentBlue, 0.6)
	dark.Reduced = false
	palSig.Set(dark)
	tt.Frame()

	darkReduced := dark
	darkReduced.Reduced = true
	palSig.Set(darkReduced)
	tt.Frame()

	// 热切英文语言。
	tt.SetLocale("en")
	tt.Frame()
	if !tt.HasText("Main session") || !tt.HasText("Confirm before closing tab") || !tt.HasText("Follow main session model") {
		t.Fatalf("切英文后应原地更新文案，texts=%q", tt.Texts())
	}

	// 热切回中文语言。
	tt.SetLocale("zh-Hans")
	tt.Frame()
	if !tt.HasText("交给主会话") || !tt.HasText("关闭标签前确认") || !tt.HasText("跟随主会话模型") {
		t.Fatalf("切回中文后应原地恢复文案，texts=%q", tt.Texts())
	}

	if outerBuilds != 1 || childBuilds != 1 || wrapEl != wrapBefore {
		t.Fatalf("主题与语言热切必须零重建：outer=%d child=%d sameWrap=%v", outerBuilds, childBuilds, wrapEl == wrapBefore)
	}
	assertCleanReactive(t, tt)
}
