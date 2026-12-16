// providers_ui_test.go 无头验证供应商测速/拉取按钮与只读托管卡片的 MyGo 1.0 渲染与信号干净度。
package providers_test

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/core/llm"
	coreproviders "plume/internal/core/providers"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func assertCleanProviderSignals(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在反应体内写信号 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在无依赖静态 Effect StaticEffects=%v", se)
	}
}

func TestProviderUIWidgetsSignalsClean(t *testing.T) {
	a := &state.App{
		RT:    &state.Runtime{},
		Prefs: state.DefaultPreferences(),
	}
	host := &setproviders.Host{}
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	m := locales.In("zh-Hans")

	prov := llm.ProviderConfig{
		ID:                 coreproviders.ChatGPTProviderID,
		Name:               "ChatGPT",
		API:                llm.APIOpenAIResponses,
		BaseURL:            coreproviders.ChatGPTBaseURL,
		Route:              llm.ProviderRouteChatGPTPlan,
		ManagedBy:          "com.plumeai.chatgpt",
		ReadOnlyConnection: true,
		Enabled:            true,
	}

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(12)).Children(func() {
			setproviders.BuildReadOnlyProviderConnectionCard(a, host, prov, false, true, llm.ProviderTestResult{OK: true, LatencyMs: 42, Message: "ok"}, m)
			setproviders.BuildProviderTestButton(a, host, "prov-testing", true, false, llm.ProviderTestResult{}, m, nil)
			setproviders.BuildProviderTestFeedback(a, "prov-err", false, true, llm.ProviderTestResult{OK: false, Message: "401 unauthorized"}, m)
			setproviders.BuildFetchModelsButton(a, "fetch-idle", false, false, m, func() {})
			setproviders.BuildFetchModelsButton(a, "fetch-busy", true, false, m, func() {})
			setproviders.BuildModelTestButton(a, host, "mtest-idle", "openai", "gpt-5", false, false, m)
			setproviders.BuildModelTestButton(a, host, "mtest-busy", "openai", "gpt-5", false, true, m)
		})
	}, 960, 1000)
	tester.Frame()

	if _, ok := tester.Find("42ms"); !ok {
		t.Fatalf("应渲染供应商连通延迟 42ms，texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("401 unauthorized"); !ok {
		t.Fatalf("应渲染失败横幅文案，texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("com.plumeai.chatgpt"); !ok {
		t.Fatalf("只读托管供应商卡片应展示托管插件 ID，texts=%v", tester.Texts())
	}
	assertCleanProviderSignals(t, tester)

	// 验证只读托管卡片提示文案在 zh-Hans -> en -> zh-Hans 切换下正确更新且英文态无中文残留。
	en := locales.In("en")
	testerLocale := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.DynamicOn(ui.Current().Locale, func(loc string) {
			lm := locales.In(loc)
			ui.Column().Style(s.Width(s.Fill), s.Padding(16)).Children(func() {
				setproviders.BuildReadOnlyProviderConnectionCard(a, host, prov, false, true, llm.ProviderTestResult{OK: true, LatencyMs: 42, Message: "ok"}, lm)
			})
		})
	}, 960, 400)
	defer testerLocale.SetLocale("")
	testerLocale.SetLocale("zh-Hans")
	testerLocale.Frame()
	if !testerLocale.HasText(m.ProviderReadOnlyHint()) {
		t.Fatalf("中文态应显示托管只读提示，texts=%v", testerLocale.Texts())
	}
	testerLocale.SetLocale("en")
	testerLocale.Frame()
	if !testerLocale.HasText(en.ProviderReadOnlyHint()) || testerLocale.HasText(m.ProviderReadOnlyHint()) {
		t.Fatalf("英文态应切换为 %q 且不残留中文，texts=%v", en.ProviderReadOnlyHint(), testerLocale.Texts())
	}
	testerLocale.SetLocale("zh-Hans")
	testerLocale.Frame()
	if !testerLocale.HasText(m.ProviderReadOnlyHint()) {
		t.Fatalf("切回中文后应恢复托管只读提示，texts=%v", testerLocale.Texts())
	}
	assertCleanProviderSignals(t, testerLocale)
}
