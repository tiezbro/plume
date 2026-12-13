// defaultmodels_test.go 无头测试「设置 › 默认模型」页的 5 项模型渲染、互斥弹层、响应式回显、
// 空态引导、禁用提示、错误暴露、卸载重挂载同步与双语切换。
package defaultmodels

import (
	"errors"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit/modelpicker"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func sampleChatOptions() []modelpicker.Option {
	return []modelpicker.Option{
		{ID: "anthropic/claude-haiku-4-5", ModelID: "claude-haiku-4-5", Name: "Claude Haiku 4.5", Provider: "Anthropic", Window: "200K"},
		{ID: "openai/gpt-5-mini", ModelID: "gpt-5-mini", Name: "GPT-5 Mini", Provider: "OpenAI", Window: "400K"},
	}
}

func sampleImageOptions() []modelpicker.Option {
	return []modelpicker.Option{
		{ID: "openai/gpt-image-1", ModelID: "gpt-image-1", Name: "GPT Image 1", Provider: "OpenAI"},
		{ID: "google/imagen-4", ModelID: "imagen-4", Name: "Imagen 4", Provider: "Google"},
	}
}

func assertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现视图/绑定内写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

func TestDefaultModelsPageMutuallyExclusivePickersAndErrorBanner(t *testing.T) {
	st := NewState()
	var pickedChat, pickedTitle, pickedImage, pickedSide string
	host := Host{
		ChatModels:         sampleChatOptions,
		ImageModels:        sampleImageOptions,
		DefaultChatModel:   "anthropic/claude-haiku-4-5",
		EffectiveImageHint: func() string { return "GPT Image 1" },
		AutoTitleEnabled:   func() bool { return false },
		MemoryAvailable:    func() bool { return true },
		MemoryAutoEnabled:  func() bool { return false },
		SideChatEnabled:    func() bool { return false },
		Reduced:            func() bool { return true },
		OnSelectChatModel:  func(id string) { pickedChat = id },
		OnSelectImageModel: func(id string) { pickedImage = id },
		OnSelectTitleModel: func(id string) { pickedTitle = id },
		OnSelectMemoryModel: func(string) error {
			return errors.New("memory disk full")
		},
		OnSelectSideChatModel: func(id string) error {
			pickedSide = id
			return nil
		},
	}

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	m := locales.In("zh-Hans")

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Padding(20)).Children(func() {
			BuildPage(m, st, host)
		})
		BuildOverlays(m, st, host)
	}, 760, 760)
	tester.Frame()

	// 验证关闭态轻提示文案均已显示，且 5 项标题齐全。
	for _, want := range []string{
		m.SettingsDefaultChatModelTitle(),
		m.SettingsImageModelTitle(),
		m.SettingsTitleModel(),
		m.SettingsMemoryModelTitle(),
		m.SettingsSideChatModelTitle(),
		m.SettingsTitleModelDisabledHint(),
		m.SettingsMemoryModelDisabledHint(),
		m.SettingsSideChatModelDisabledHint(),
	} {
		if !tester.HasText(want) {
			t.Fatalf("默认模型页缺少预期文案 %q，texts=%v", want, tester.Texts())
		}
	}

	// 点击触发器展开默认对话模型弹层并切换到 GPT-5 Mini，验证触发按钮实时回显。
	if err := tester.Click(m.SettingsDefaultChatModelTitle()); err != nil {
		t.Fatalf("点击默认对话模型触发器失败：%v", err)
	}
	tester.Frame()
	if st.ActiveSlot() != SlotChat || !st.HasChildOverlay() {
		t.Fatalf("预期展开默认对话模型槽位，got=%q", st.ActiveSlot())
	}
	if err := tester.Click(m.SettingsDefaultChatModelTitle() + " · GPT-5 Mini"); err != nil {
		t.Fatalf("选择默认对话模型失败：%v", err)
	}
	tester.Frame()
	if pickedChat != "openai/gpt-5-mini" || st.HasChildOverlay() {
		t.Fatalf("默认对话模型回调与收起异常：picked=%q open=%v", pickedChat, st.HasChildOverlay())
	}
	if !tester.HasText("GPT-5 Mini") {
		t.Fatalf("选中默认对话模型后触发按钮应实时回显 GPT-5 Mini，texts=%v", tester.Texts())
	}

	// 互斥展开：打开生图模型再选 Imagen 4，验证回调与触发按钮实时更新。
	st.ToggleSlot(SlotImage)
	tester.Frame()
	if st.ActiveSlot() != SlotImage || !st.HasChildOverlay() {
		t.Fatalf("预期当前展开生图模型槽位，got=%q", st.ActiveSlot())
	}
	if err := tester.Click(m.SettingsImageModelTitle() + " · Imagen 4"); err != nil {
		t.Fatalf("选择生图模型失败：%v", err)
	}
	tester.Frame()
	if pickedImage != "google/imagen-4" || st.HasChildOverlay() {
		t.Fatalf("生图模型回调与收起异常：picked=%q open=%v", pickedImage, st.HasChildOverlay())
	}
	if !tester.HasText("Imagen 4") {
		t.Fatalf("选中生图模型后触发按钮应实时回显 Imagen 4，texts=%v", tester.Texts())
	}

	// 互斥展开：打开自动标题模型再切换为记忆整理模型，前者必须自动关闭。
	st.ToggleSlot(SlotTitle)
	st.ToggleSlot(SlotMemory)
	tester.Frame()
	if st.Title.Open || !st.Memory.Open || st.ActiveSlot() != SlotMemory {
		t.Fatalf("切换槽位时旧弹层应关闭：titleOpen=%v memOpen=%v active=%q", st.Title.Open, st.Memory.Open, st.ActiveSlot())
	}

	// 记忆模型保存失败时必须在页面展示内联错误横幅，且不篡改已保存记忆模型。
	if err := tester.Click(m.SettingsMemoryModelTitle() + " · GPT-5 Mini"); err != nil {
		t.Fatalf("点击记忆整理模型选项失败：%v", err)
	}
	tester.Frame()
	if !tester.HasText("memory disk full") {
		t.Fatalf("保存失败后应展示内联错误横幅，texts=%v", tester.Texts())
	}
	if st.MemoryModel != "" {
		t.Fatalf("保存失败后不应覆写 MemoryModel，got=%q", st.MemoryModel)
	}

	// 成功选择自动标题模型应写回配置、更新触发器回显并清除旧错误横幅。
	st.ToggleSlot(SlotTitle)
	tester.Frame()
	if !tester.HasText(m.SettingsTitleModelFollow()) {
		t.Fatalf("自动标题模型弹层缺少跟随默认项 %q，texts=%v", m.SettingsTitleModelFollow(), tester.Texts())
	}
	if err := tester.Click(m.SettingsTitleModel() + " · GPT-5 Mini"); err != nil {
		t.Fatalf("选择自动标题模型失败：%v", err)
	}
	tester.Frame()
	if pickedTitle != "openai/gpt-5-mini" || st.ActionError != "" {
		t.Fatalf("选择自动标题模型后应写回并清空错误：picked=%q err=%q", pickedTitle, st.ActionError)
	}
	if tester.HasText("memory disk full") {
		t.Fatalf("清空错误后横幅应消失，texts=%v", tester.Texts())
	}

	// 选择侧边聊天默认模型。
	st.ToggleSlot(SlotSideChat)
	tester.Frame()
	if err := tester.Click(m.SettingsSideChatModelTitle() + " · Claude Haiku 4.5"); err != nil {
		t.Fatalf("选择侧边聊天默认模型失败：%v", err)
	}
	tester.Frame()
	if pickedSide != "anthropic/claude-haiku-4-5" {
		t.Fatalf("侧边聊天模型回调异常：got=%q", pickedSide)
	}

	// 验证 ResetOverlays 同步收起子浮层并清理错误横幅。
	st.SetActionError("temporary error")
	st.ToggleSlot(SlotChat)
	tester.Frame()
	if !tester.HasText("temporary error") || !st.HasChildOverlay() {
		t.Fatalf("预期展示临时错误与展开弹层，open=%v texts=%v", st.HasChildOverlay(), tester.Texts())
	}
	st.ResetOverlays()
	tester.Frame()
	if st.HasChildOverlay() || st.ActionError != "" || tester.HasText("temporary error") {
		t.Fatalf("ResetOverlays 后应关闭弹层并清空错误：open=%v err=%q", st.HasChildOverlay(), st.ActionError)
	}

	assertCleanReactive(t, tester)
}

func TestDefaultModelsEmptyStatesAndEnglishLocale(t *testing.T) {
	st := NewState()
	openedModels := 0
	host := Host{
		Reduced:              func() bool { return true },
		MemoryAvailable:      func() bool { return false },
		OnOpenModelsSettings: func() { openedModels++ },
	}
	p := theme.Compute(true, theme.AccentBlue, 0.5)
	p.Reduced = true
	m := locales.In("en")

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(20)).Children(func() {
				BuildPage(m, st, host)
			})
		})
	}, 760, 720)
	tester.SetLocale("en")
	tester.Frame()

	for _, want := range []string{
		m.SettingsNavDefaultModels(),
		m.SettingsDefaultChatModelNone(),
		m.SettingsImageModelNone(),
		m.SettingsMemoryModelUnavailable(),
	} {
		if !tester.HasText(want) {
			t.Fatalf("English empty state missing %q, texts=%v", want, tester.Texts())
		}
	}

	if err := tester.Click(m.SettingsDefaultModelsOpenProviders()); err != nil {
		t.Fatalf("点击空态前往模型设置按钮失败：%v", err)
	}
	tester.Frame()
	if openedModels != 1 {
		t.Fatalf("点击前往模型设置应触发回调，got=%d", openedModels)
	}

	assertCleanReactive(t, tester)
}

func TestDefaultModelsUnmountRemountAndSyncHost(t *testing.T) {
	st := NewState()
	mounted := ui.NewSignal(true)
	curHost := Host{
		ChatModels:       sampleChatOptions,
		ImageModels:      sampleImageOptions,
		DefaultChatModel: "anthropic/claude-haiku-4-5",
		MemoryAvailable:  func() bool { return true },
		Reduced:          func() bool { return true },
	}
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	m := locales.In("zh-Hans")

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Show(mounted.Get, func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(20)).Children(func() {
				BuildPage(m, st, curHost)
			})
			BuildOverlays(m, st, curHost)
		})
	}, 760, 760)
	tester.Frame()

	if !tester.HasText("Claude Haiku 4.5") {
		t.Fatalf("首次挂载应展示默认对话模型 Claude Haiku 4.5，texts=%v", tester.Texts())
	}

	// 挂载期间通过 SyncHost 更新宿主默认模型，并经 Notify 同步直接写入的错误字段。
	curHost.DefaultChatModel = "openai/gpt-5-mini"
	st.SyncHost(curHost)
	st.ActionError = "sync warning"
	st.Notify()
	tester.Frame()
	if !tester.HasText("GPT-5 Mini") || !tester.HasText("sync warning") {
		t.Fatalf("SyncHost/Notify 后应实时更新视图，texts=%v", tester.Texts())
	}

	// 模拟切换离开再重新进入设置页：卸载时应回收信号，重挂载后拾取最新 Host 与清空后的错误。
	st.ResetOverlays()
	mounted.Set(false)
	tester.Frame()
	curHost.DefaultChatModel = "anthropic/claude-haiku-4-5"
	curHost.DefaultImageModel = "google/imagen-4"
	mounted.Set(true)
	tester.Frame()
	if !tester.HasText("Claude Haiku 4.5") || !tester.HasText("Imagen 4") {
		t.Fatalf("重挂载后应拾取最新 Host 配置，texts=%v", tester.Texts())
	}
	if tester.HasText("sync warning") {
		t.Fatalf("ResetOverlays 后重挂载不应残留旧错误横幅，texts=%v", tester.Texts())
	}

	assertCleanReactive(t, tester)
}
