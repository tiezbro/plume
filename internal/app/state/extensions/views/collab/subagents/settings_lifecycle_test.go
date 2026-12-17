// settings_lifecycle_test.go 回归验证子智能体角色设置页的 Deps.ModelPicker/EngineMeta 集成、
// 禁用开关错误恢复、明暗/语言热切零重建、并发世代号防乱序与卸载退订。
package subagents

import (
	"errors"
	"slices"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/theme"
)

func TestSettingsDepsModelPickerEngineMetaAndDisableSwitch(t *testing.T) {
	be := newSettingsTestBackend()
	// 角色 verify 固定绑定已卸载的外部引擎 agy/claude-sonnet，设置页必须标 invalidModel 且绝不静默替换。
	be.builtins[3].Model = "agy/claude-sonnet"
	// 角色 general 绑定已安装的外部引擎 codex/gpt-5.4。
	be.choices["general"] = settingsChoice{Agent: "general", Model: "codex/gpt-5.4", Thinking: "high"}

	v := be.newView(settingsInitialContext{
		Models: []settingsModelOption{
			{ID: "openai/gpt-5", ModelID: "gpt-5", Name: "Paid GPT-5", Provider: "openai", SupportsThinking: false},
			{ID: "codex/gpt-5.4", ModelID: "gpt-5.4", Name: "GPT-5.4", Provider: "codex", AgentID: "codex", SupportsThinking: true},
		},
		DefaultModel: "openai/gpt-5",
	})

	var pickerKeys []string
	deps := Deps{
		ModelPicker: func(opts ModelPickerOptions) {
			pickerKeys = append(pickerKeys, opts.Key+"="+opts.Selected)
			label := "选择模型:" + opts.Key
			if opts.Selected != "" {
				label = "已选:" + opts.Selected
			}
			action.Button(action.ButtonSpec{
				Key:   opts.Key,
				Label: func() string { return label },
				Tone:  action.ToneOutline,
				Size:  action.SizeSM,
				OnClick: func() {
					if opts.OnBeforeOpen != nil {
						opts.OnBeforeOpen()
					}
					if opts.OnSelect != nil {
						opts.OnSelect("openai/gpt-5")
					}
				},
			})
		},
		EngineMeta: func(provider string) (string, string, bool) {
			if provider == "codex" {
				return "Codex Runner", "terminal", true
			}
			return "", "", false
		},
	}

	darkSig := ui.NewSignal(false)
	tester := newSettingsViewTester(t, v, deps, darkSig)
	tester.Frame()
	tester.Frame()

	// 1. 验证 deps.ModelPicker 已挂载且左侧无多余引擎描边胶囊，同时 EngineMeta 驱动失效模型判定。
	if tester.HasText("Codex Runner") {
		t.Fatalf("ModelPicker mode should match c9e681b7 without extra bordered engine pill; texts=%q", tester.Texts())
	}
	if len(pickerKeys) == 0 {
		t.Fatal("expected deps.ModelPicker invoked for role rows")
	}

	// 验证纯解析逻辑对已安装引擎返回动态名称/图标，对已卸载固定模型严格返回 invalidModel=true 且 effectiveModel==nil。
	probeState := newSettingsState(v, deps, nil)
	probeState.models = []settingsModelOption{
		{ID: "openai/gpt-5", Name: "Paid GPT-5", Provider: "openai"},
		{ID: "codex/gpt-5.4", Name: "GPT-5.4", Provider: "codex", AgentID: "codex"},
	}
	okMeta := settingsResolveModelThinking(
		probeState,
		settingsRoleSpec{Name: "general"},
		settingsChoice{Agent: "general", Model: "codex/gpt-5.4"},
		settingsReadLocales(nil)(),
		settingsTextFor(settingsReadLocales(nil)()),
	)
	if okMeta.invalidModel || okMeta.engineDisplayName != "Codex Runner" || okMeta.engineIcon != "terminal" {
		t.Fatalf("expected EngineMeta resolved for installed codex engine, got %+v", okMeta)
	}
	mt := settingsResolveModelThinking(
		probeState,
		settingsRoleSpec{Name: "codex-reviewer", Model: "agy/claude-sonnet"},
		settingsChoice{},
		settingsReadLocales(nil)(),
		settingsTextFor(settingsReadLocales(nil)()),
	)
	if !mt.invalidModel || mt.effectiveModel != nil {
		t.Fatalf("expected invalidModel=true and nil effectiveModel for uninstalled engine, got %+v", mt)
	}

	// 2. 点击宿主 ModelPicker 按钮切回 openai/gpt-5 -> 触发 subagents.set_choice 并清空 thinking。
	if err := tester.Click("已选:codex/gpt-5.4"); err != nil {
		t.Fatalf("click host model picker failed: %v", err)
	}
	tester.Frame()
	if ch := be.choices["general"]; ch.Model != "openai/gpt-5" || ch.Thinking != "" {
		t.Fatalf("expected ModelPicker choose to save openai/gpt-5 and clear thinking, got %+v", ch)
	}

	// 3. 切换启用/禁用开关：正常走 subagents.set_disabled；失败时展示错误横幅并支持点击重试。
	if err := tester.Click("启用 general"); err != nil {
		t.Fatalf("toggle disable general failed: %v", err)
	}
	tester.Frame()
	if !be.disabled["general"] {
		t.Fatal("expected general marked disabled via subagents.set_disabled")
	}

	be.disableErr = errors.New("persist disabled failed")
	if err := tester.Click("启用 general"); err != nil {
		t.Fatalf("toggle enable general (error path) failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("persist disabled failed") || !tester.HasText("重试") {
		t.Fatalf("expected error banner and Retry button on set_disabled failure; texts=%q", tester.Texts())
	}
	be.disableErr = nil
	if err := tester.Click("重试"); err != nil {
		t.Fatalf("click retry failed: %v", err)
	}
	tester.Frame()
	if tester.HasText("persist disabled failed") {
		t.Fatalf("expected error banner cleared after retry; texts=%q", tester.Texts())
	}

	settingsAssertCleanReactive(t, tester)
}

func TestSettingsThemeAndLocaleHotSwitchZeroRebuild(t *testing.T) {
	be := newSettingsTestBackend()
	v := be.newView(settingsInitialContext{
		Models:          settingsTestModels(),
		DefaultModel:    "anthropic/claude-sonnet",
		DefaultThinking: "medium",
	})

	light := theme.Compute(false, theme.AccentBlue, 0.6)
	light.Reduced = true
	palSig := ui.NewSignal(light)

	outerBuilds := 0
	tt := ui.NewTester(func() {
		outerBuilds++
		theme.Bind(palSig)
		ui.ScrollView().Key("p8-settings-scroll").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(12)).Children(func() {
				BuildSettings(v, Deps{})
			})
		})
	}, 960, 760)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if outerBuilds != 1 {
		t.Fatalf("initial mount should build once, got=%d", outerBuilds)
	}
	if !tt.HasText("内置智能体") {
		t.Fatalf("expected zh-Hans group title '内置智能体'; texts=%q", tt.Texts())
	}
	if slices.Contains(tt.Texts(), "智能体") {
		t.Fatalf("toolbar should not render redundant '智能体' title; texts=%q", tt.Texts())
	}

	// 热切深色、关闭/开启减动效、切英文再切回浅色与中文：根视图零重建且文案实时更新。
	dark := theme.Compute(true, theme.AccentBlue, 0.6)
	dark.Reduced = false
	palSig.Set(dark)
	tt.Frame()

	darkReduced := dark
	darkReduced.Reduced = true
	palSig.Set(darkReduced)
	tt.Frame()

	tt.SetLocale("en")
	tt.Frame()
	if !tt.HasText("Installed") || !tt.HasText("Built-in subagents") {
		t.Fatalf("expected reactive en switch to 'Installed' and 'Built-in subagents'; texts=%q", tt.Texts())
	}
	if slices.Contains(tt.Texts(), "Subagents") {
		t.Fatalf("toolbar should not render redundant 'Subagents' title; texts=%q", tt.Texts())
	}

	palSig.Set(light)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	if outerBuilds != 1 {
		t.Fatalf("theme & locale hot switch must not rebuild root view, builds=%d", outerBuilds)
	}
	if !tt.HasText("内置智能体") {
		t.Fatalf("expected zh-Hans restored; texts=%q", tt.Texts())
	}
	settingsAssertCleanReactive(t, tt)
}

func TestSettingsStaleListResponseSubscribeAndCleanup(t *testing.T) {
	be := newSettingsTestBackend()
	be.deferListCalls = true
	v := be.newView(settingsInitialContext{})

	mountSig := ui.NewSignal(true)
	darkSig := ui.NewSignal(false)
	tt := ui.NewTester(func() {
		palMemo := ui.NewMemo(func() theme.Palette {
			pal := theme.Compute(darkSig.Get(), theme.AccentBlue, 0.6)
			pal.Reduced = true
			return pal
		})
		theme.Bind(palMemo)
		ui.Show(mountSig.Get, func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(12)).Children(func() {
				BuildSettings(v, Deps{})
			})
		})
	}, 900, 700)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if len(be.pendingLists) != 1 {
		t.Fatalf("expected 1 initial list_roles RPC, got %d", len(be.pendingLists))
	}
	if !tt.HasText("正在加载子智能体...") {
		t.Fatalf("expected loading placeholder while initial RPC pending; texts=%q", tt.Texts())
	}

	// 模拟远端推送事件触发第 2 次 list_roles，并发回包时新请求先完成、旧请求后到达。
	if be.subscriber == nil {
		t.Fatal("expected Subscribe registered on mount")
	}
	be.userRoles["fresh-agent"] = settingsCustomRolePayload{
		Name: "fresh-agent", Description: "Fresh role", Prompt: "Fresh prompt",
	}
	be.subscriber("roles.updated", nil)
	if len(be.pendingLists) != 2 {
		t.Fatalf("expected second list_roles RPC from subscribe event, got %d", len(be.pendingLists))
	}

	// 先完成第 2 次（含 fresh-agent），再延迟完成第 1 次（不含 fresh-agent）：旧回包必须被世代号丢弃。
	be.pendingLists[1]()
	tt.Frame()
	if !tt.HasText("fresh-agent") {
		t.Fatalf("expected fresh-agent rendered from newer response; texts=%q", tt.Texts())
	}
	delete(be.userRoles, "fresh-agent")
	be.pendingLists[0]()
	tt.Frame()
	if !tt.HasText("fresh-agent") {
		t.Fatalf("stale list_roles response must be ignored; texts=%q", tt.Texts())
	}

	// 卸载视图后，OnCleanup 必须退订且迟到回调不 panic。
	mountSig.Set(false)
	tt.Frame()
	if be.unsubCount != 1 {
		t.Fatalf("expected unsubscribe called once on unmount, got %d", be.unsubCount)
	}
	settingsAssertCleanReactive(t, tt)
}
