// settings_models_magpie_test.go 无头验证 Magpie 供应商在模型设置页的双向编辑能力：
// 重命名、修改 API 格式/BaseURL/APIKey、增删改与拉取刷新模型均写回 credentials.json、不写入 a.Providers 且即时刷新生效。
package models

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func assertCleanModelsSignals(t *testing.T, tester *ui.Tester) {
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

func TestMagpieBidirectionalEditingWritesCredentialsOnly(t *testing.T) {
	dataDir := t.TempDir()
	if err := magpie.Setup(dataDir); err != nil {
		t.Fatal(err)
	}
	seed := `{"keepUnknown":true,"magpie":{"baseUrl":"http://127.0.0.1:4100","apiKey":"init-key","models":[{"id":"org/m1","name":"Model 1","context":128000}]}}`
	if err := os.WriteFile(magpie.CredentialsPath(dataDir), []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	gw, err := magpie.Read(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	a := &state.App{
		DataDir: dataDir,
		RT:      &state.Runtime{},
		Prefs:   state.DefaultPreferences(),
		Gateway: gw,
	}
	a.Settings.SettingsOpen = true
	a.Settings.SettingsSection = state.SecModels
	a.Settings.SettingsModels.SelectedID = setproviders.MagpieVirtualProviderID
	a.RT.BindDispatch(func(fn func()) { fn() })

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	m := locales.In("zh-Hans")

	host := &Host{Providers: &setproviders.Host{NotifyPopoutWindows: func() {}}}
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildModelsPage(a, host, m)
		BuildSettingsModelsOverlays(a, host)
	}, 1024, 860)
	tester.Frame()

	// 1. 验证 Magpie 编辑器不再只读锁定，展示连接字段与模型添加/拉取按钮，且不再渲染插件目录折叠说明。
	for _, want := range []string{"Base URL", "API Key", m.ProviderModelsAdd(), m.ProviderModelsFetch()} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("Magpie 双向编辑页缺少控件 %q，texts=%v", want, tester.Texts())
		}
	}
	if _, ok := tester.Find(m.SettingsModelsSetupDisclosure()); ok {
		t.Fatalf("Magpie 双向编辑页不应再渲染插件目录与连接说明，texts=%v", tester.Texts())
	}
	for _, unwanted := range []string{
		m.ProviderSummary(llm.APIFormatLabel(llm.APIAnthropicMessages), 1),
		m.SettingsModelsConnected(1),
		m.SettingsModelsDisconnected(),
	} {
		if _, ok := tester.Find(unwanted); ok {
			t.Fatalf("Magpie 标题栏不应再渲染冗余摘要或连接徽章 %q，texts=%v", unwanted, tester.Texts())
		}
	}

	// 2. 通过 UI 切换 API 格式为 Chat Completions，验证写回 credentials.json 且保留未知键。
	if err := tester.Click("Chat Completions"); err != nil {
		t.Fatalf("切换 Magpie API 格式失败：%v", err)
	}
	tester.Frame()
	afterAPI, err := magpie.Read(dataDir)
	if err != nil || afterAPI.API != string(llm.APIOpenAIChat) {
		t.Fatalf("切换 API 格式未写回 credentials.json：err=%v api=%q", err, afterAPI.API)
	}

	// 3. 打开添加模型弹窗新增一个模型并保存，验证写入 credentials.json 且不污染 a.Providers。
	if err := tester.Click(m.ProviderModelsAdd()); err != nil {
		t.Fatalf("点击添加模型按钮失败：%v", err)
	}
	tester.Frame()
	if a.Settings.SettingsModels.ModelModal == nil {
		t.Fatal("点击添加模型应打开模型编辑弹窗")
	}
	a.Settings.SettingsModels.ModelModal.ModelID = "org/m2"
	a.Settings.SettingsModels.ModelModal.Name = "Model 2"
	a.Settings.SettingsModels.ModelModal.ContextWindow = "256000"
	a.Settings.SettingsModels.ModelModal.MaxOutputTokens = "16384"
	a.Signals.Notify(kit.DomainSettings)
	tester.Frame()
	if err := tester.Click(m.CommonSave()); err != nil {
		t.Fatalf("点击保存新模型失败：%v", err)
	}
	tester.Frame()

	afterAdd, err := magpie.Read(dataDir)
	if err != nil || len(afterAdd.Models) != 2 || afterAdd.Models[1].ID != "org/m2" {
		t.Fatalf("新增模型未写回 credentials.json：err=%v models=%+v", err, afterAdd.Models)
	}
	if len(a.Providers) != 0 {
		t.Fatalf("Magpie 改动不得写入自有 a.Providers（不进 settings.json / 导入导出），实际=%d", len(a.Providers))
	}
	if a.ModelIndexByID("magpie/org/m2") < 0 {
		t.Fatalf("新增模型保存后应即时刷新生效于全局模型列表：models=%+v", a.Models)
	}

	// 4. 删除模型 org/m1 并验证写回与刷新。
	newView(a, nil).deleteMagpieModels([]string{"org/m1"})
	afterDel, err := magpie.Read(dataDir)
	if err != nil || len(afterDel.Models) != 1 || afterDel.Models[0].ID != "org/m2" {
		t.Fatalf("删除模型未写回 credentials.json：err=%v models=%+v", err, afterDel.Models)
	}

	// 5. 拉取刷新模型：连接测试服务验证异步拉取并写回 credentials.json。
	doneCh := make(chan struct{}, 1)
	a.RT.BindDispatch(func(fn func()) {
		fn()
		select {
		case doneCh <- struct{}{}:
		default:
		}
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "org/m3", "name": "Model 3", "context": 512000},
			},
		})
	}))
	defer srv.Close()
	a.ProviderHTTPClient = srv.Client()
	newView(a, nil).updateMagpieGateway(func(g *magpie.Gateway) {
		g.BaseURL = srv.URL
		g.Name = "Renamed Magpie"
	})
	newView(a, nil).fetchMagpieModels()
	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待 Magpie 模型拉取超时")
	}

	afterFetch, err := magpie.Read(dataDir)
	if err != nil || afterFetch.Name != "Renamed Magpie" || len(afterFetch.Models) != 1 || afterFetch.Models[0].ID != "org/m3" {
		t.Fatalf("拉取刷新模型未写回 credentials.json：err=%v gw=%+v", err, afterFetch)
	}
	raw, _ := os.ReadFile(magpie.CredentialsPath(dataDir))
	if !strings.Contains(string(raw), `"keepUnknown": true`) {
		t.Fatalf("多次双向编辑后必须无损保留未知字段：\n%s", raw)
	}
	assertCleanModelsSignals(t, tester)
}

func TestModelEditorThinkingLevelsWrapInNarrowEnglishDialog(t *testing.T) {
	for _, winW := range []int{480, 760} {
		a := &state.App{
			DataDir: t.TempDir(),
			RT:      &state.Runtime{},
			Prefs:   state.DefaultPreferences(),
		}
		a.Settings.SettingsOpen = true
		a.Settings.SettingsSection = state.SecModels
		a.Settings.SettingsModels.ModelModal = &state.ModelEditorModalState{
			ProviderID:       setproviders.MagpieVirtualProviderID,
			ModelID:          "claude-opus-4-6",
			Name:             "Claude Opus 4.6",
			ContextWindow:    "200000",
			MaxOutputTokens:  "64000",
			SupportsThinking: true,
		}
		p := theme.Compute(true, theme.AccentBlue, 0.5)
		p.Reduced = true
		m := locales.In("en")

		tester := ui.NewTester(func() {
			ui.Current().Root().Style(s.Background(p.Shell))
			theme.With(p, func() {
				BuildSettingsModelsOverlays(a, nil)
			})
		}, float32(winW), 900)
		tester.SetLocale("en")
		tester.Frame()
		kit.EnsureScroll(&a.Settings.SettingsModels.ModelModal.BodyScroll).ScrollTo(0, 260)
		tester.Frame()
		tester.Frame()

		dlg, ok := tester.AccessByRole(ui.RoleDialog, m.ModelEditorAddTitle())
		if !ok {
			t.Fatalf("winW=%d 未找到模型编辑弹窗", winW)
		}
		for _, level := range llm.StandardThinkingLevels {
			label := kit.ThinkingEffortOption(level).Label(m)
			btn, okB := tester.AccessByRole(ui.RoleButton, label)
			if !okB {
				t.Fatalf("winW=%d 缺少思考档位按钮 %q", winW, label)
			}
			if btn.Bounds.W <= 0 || btn.Bounds.X < dlg.Bounds.X-1 || btn.Bounds.X+btn.Bounds.W > dlg.Bounds.X+dlg.Bounds.W+1 {
				t.Fatalf("winW=%d 思考档位按钮 %q 越出弹窗边界：btn=%#v dlg=%#v", winW, label, btn.Bounds, dlg.Bounds)
			}
		}
		assertCleanModelsSignals(t, tester)
	}
}
