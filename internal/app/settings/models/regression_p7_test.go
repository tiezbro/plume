// regression_p7_test.go 验证 P7 模型设置页：测速 tick 推进零 DomainSettings 广播且重命名框不失焦、API Key 输入与行更多锚点稳定。
package models

import (
	"net/http"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestP7TestElapsedTickNoDomainSettingsBroadcastAndRenameKeepsFocus(t *testing.T) {
	updates := make(chan func(), 64)
	drain := func() {
		for {
			select {
			case fn := <-updates:
				fn()
			default:
				return
			}
		}
	}
	a := &state.App{
		DataDir: t.TempDir(),
		RT:      &state.Runtime{},
		Prefs:   state.DefaultPreferences(),
		Providers: []llm.ProviderConfig{
			{
				ID:      "prov-1",
				Name:    "OpenAI Custom",
				API:     llm.APIOpenAIChat,
				BaseURL: "https://api.example.com/v1",
				Enabled: true,
				Models: []llm.ProviderModel{
					{ModelID: "gpt-5", Name: "GPT-5", ContextWindow: 128000, MaxOutputTokens: 16384},
				},
			},
		},
	}
	a.Settings.SettingsOpen = true
	a.Settings.SettingsSection = state.SecModels
	a.Settings.SettingsModels.SelectedID = "prov-1"
	a.RT.BindDispatch(func(fn func()) {
		select {
		case updates <- fn:
		default:
		}
	})
	a.ProviderHTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	host := &Host{Providers: &setproviders.Host{NotifyPopoutWindows: func() {}}}
	t.Cleanup(func() {
		setproviders.CancelProviderTest(a, host.Providers, "prov-1", "")
		drain()
	})

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	m := locales.In("zh-Hans")

	domainSettingsBumps := 0
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		first := true
		ui.Watch(func() uint64 { return a.Signals.Watch(kit.DomainSettings) }, func(_, _ uint64) {
			if first {
				first = false
				return
			}
			domainSettingsBumps++
		})
		BuildModelsPage(a, host, m)
		BuildSettingsModelsOverlays(a, host)
	}, 1024, 860)
	tester.Frame()

	// 标题栏仅保留供应商名称，不再在名称下方重复展示 API 格式与模型数量摘要。
	if summary := m.ProviderSummary(llm.APIFormatLabel(llm.APIOpenAIChat), 1); tester.HasText(summary) {
		t.Fatalf("常规供应商标题栏不应渲染冗余摘要 %q，texts=%v", summary, tester.Texts())
	}

	// 1. 点击供应商标题重命名按钮进入重命名输入态并确认聚焦。
	if err := tester.Click(m.ProviderRename()); err != nil {
		t.Fatalf("点击供应商标题重命名按钮失败：%v", err)
	}
	tester.Frame()
	st := &a.Settings.SettingsModels
	if !st.Renaming || !st.RenameH.Valid() || !st.RenameH.Focused() {
		t.Fatalf("进入重命名后输入框应处于聚焦态：renaming=%v valid=%v focused=%v",
			st.Renaming, st.RenameH.Valid(), st.RenameH.Valid() && st.RenameH.Focused())
	}

	// 2. 启动真实测速并推进独立 elapsed tick 信号，验证不广播 DomainSettings 且重命名框全程不失焦。
	setproviders.RunProviderTest(a, host.Providers, "prov-1", "")
	tester.Frame()

	domainSettingsBumps = 0
	tick := st.EnsureTestElapsedTick()
	for i := 0; i < 3; i++ {
		drain()
		tick.Set(tick.Peek() + 1)
		tester.Frame()
		if domainSettingsBumps != 0 {
			t.Fatalf("第 %d 次测速 elapsed tick 不得广播 DomainSettings，实际 bumps=%d", i+1, domainSettingsBumps)
		}
		if !st.RenameH.Valid() || !st.RenameH.Focused() {
			t.Fatalf("第 %d 次测速 elapsed tick 后重命名输入框失焦", i+1)
		}
	}

	// 3. 在重命名框继续输入，验证焦点仍稳定接收键盘文本。
	tester.Type("X")
	tester.Frame()
	if st.DraftName == "OpenAI Custom" {
		t.Fatalf("测速 tick 后重命名输入框应持续接收输入，DraftName=%q", st.DraftName)
	}

	// 退出重命名并取消测速，测试 API Key 输入与行更多菜单锚点零 DomainSettings 广播。
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	setproviders.CancelProviderTest(a, host.Providers, "prov-1", "")
	drain()
	tester.Frame()

	// 点击 API Key 输入框并键入草稿，验证 KeyH 不失焦且不重建。
	if !st.KeyH.Valid() {
		t.Fatal("API Key 输入框句柄应有效")
	}
	keyBounds := st.KeyH.Bounds()
	tester.ClickAt(ui.Point{X: keyBounds.X + keyBounds.W/2, Y: keyBounds.Y + keyBounds.H/2})
	tester.Frame()
	domainSettingsBumps = 0
	tester.Type("sk-test-12345")
	tester.Frame()
	if !st.KeyH.Focused() {
		t.Fatal("输入 API Key 期间输入框不应失焦")
	}
	if domainSettingsBumps != 0 {
		t.Fatalf("输入 API Key 草稿期间不应广播 DomainSettings，实际=%d", domainSettingsBumps)
	}

	// 点击模型行「更多」锚点按钮：仅通知 DomainOverlays，零 DomainSettings 广播，且弹层成功展开。
	moreAnchor := st.RowMenuHandleFor("prov-1", "gpt-5")
	if !moreAnchor.Valid() {
		t.Fatal("模型行更多按钮锚点应有效")
	}
	moreRect := moreAnchor.Bounds()
	tester.ClickAt(ui.Point{X: moreRect.X + moreRect.W/2, Y: moreRect.Y + moreRect.H/2})
	tester.Frame()
	if st.RowMenuModelID != "gpt-5" {
		t.Fatalf("点击行更多按钮应打开行菜单，RowMenuModelID=%q", st.RowMenuModelID)
	}
	if domainSettingsBumps != 0 {
		t.Fatalf("打开行更多菜单应仅走 DomainOverlays，不得广播 DomainSettings，实际=%d", domainSettingsBumps)
	}
	if !moreAnchor.Valid() {
		t.Fatal("打开行更多菜单后锚点按钮不应被销毁")
	}

	assertCleanModelsSignals(t, tester)
}
