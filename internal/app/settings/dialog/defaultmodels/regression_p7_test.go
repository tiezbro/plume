// regression_p7_test.go 验证 P7 默认模型页的动态模型列表刷新与切换语言即时生效。
package defaultmodels

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit/modelpicker"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestP7DefaultModelsDynamicOptionsAndLocaleRefresh(t *testing.T) {
	st := NewState()
	rev := ui.NewSignal(uint64(0))
	chatOpts := sampleChatOptions()
	imgOpts := sampleImageOptions()
	selectedChat := "anthropic/claude-haiku-4-5"

	host := Host{
		ChatModels: func() []modelpicker.Option {
			_ = rev.Get()
			return chatOpts
		},
		ImageModels: func() []modelpicker.Option {
			_ = rev.Get()
			return imgOpts
		},
		DefaultChatModel:      selectedChat,
		EffectiveImageHint:    func() string { return "GPT Image 1" },
		AutoTitleEnabled:      func() bool { return true },
		MemoryAvailable:       func() bool { return true },
		MemoryAutoEnabled:     func() bool { return true },
		SideChatEnabled:       func() bool { return true },
		Reduced:               func() bool { return true },
		OnSelectChatModel:     func(id string) { selectedChat = id },
		OnSelectImageModel:    func(string) {},
		OnSelectTitleModel:    func(string) {},
		OnSelectMemoryModel:   func(string) error { return nil },
		OnSelectSideChatModel: func(string) error { return nil },
	}

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	m := locales.In("zh-Hans")

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Padding(20)).Children(func() {
			BuildPage(m, st, host)
		})
		BuildOverlays(m, st, host)
	}, 760, 760)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 1. 打开默认聊天模型下拉，初始仅包含 2 个模型，不包含新增模型。
	if err := tester.Click("Claude Haiku 4.5"); err != nil {
		t.Fatalf("打开默认对话模型选择器失败：%v", err)
	}
	tester.Frame()
	if !tester.HasText("GPT-5 Mini") {
		t.Fatalf("下拉弹层应展示初始模型 GPT-5 Mini，texts=%q", tester.Texts())
	}
	if tester.HasText("DeepSeek V4") {
		t.Fatalf("新增前不应展示 DeepSeek V4，texts=%q", tester.Texts())
	}

	// 2. 运行期新增模型并触发信号刷新（不重挂载页面），下拉列表应即时出现新模型。
	chatOpts = append(chatOpts, modelpicker.Option{
		ID: "deepseek/deepseek-v4", ModelID: "deepseek-v4", Name: "DeepSeek V4", Provider: "DeepSeek", Window: "128K",
	})
	rev.Set(rev.Peek() + 1)
	st.SyncHost(host)
	tester.Frame()
	if !tester.HasText("DeepSeek V4") {
		t.Fatalf("新增模型后默认模型弹层未即时刷新，texts=%q", tester.Texts())
	}

	// 关闭聊天模型下拉。
	st.ResetOverlays()
	tester.Frame()

	// 3. 切换窗口语言至英文（不重挂载页面），页面与下拉跟随默认文案均应即时切换为英文。
	tester.SetLocale("en")
	tester.Frame()
	en := locales.In("en")
	if !tester.HasText(en.SettingsNavDefaultModels()) {
		t.Fatalf("切英文后标题应刷新为 %q，texts=%q", en.SettingsNavDefaultModels(), tester.Texts())
	}
	if !tester.HasText(en.SettingsTitleModelFollow()) {
		t.Fatalf("切英文后跟随默认标签应刷新为 %q，texts=%q", en.SettingsTitleModelFollow(), tester.Texts())
	}

	assertCleanReactive(t, tester)
}
