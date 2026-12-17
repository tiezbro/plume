// settings_narrow_layout_test.go 回归验证 760×640 最小窗口与 640×640 极窄窗口下设置弹窗的布局边界、防挤压与无溢出。
package dialog

import (
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/settings/appearance"
	"plume/internal/app/settings/models"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/settings/storage"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func newNarrowSettingsApp(t *testing.T) *state.App {
	t.Helper()
	dir := t.TempDir()
	now := time.Now().UnixMilli()
	app := &state.App{
		DataDir: dir,
		Settings: state.SettingsUIState{
			SettingsOpen:    true,
			SettingsSection: state.SecGeneral,
			StorageLoaded:   true,
			StorageStats: session.StorageStats{
				Path:          "/Users/demo/Library/Application Support/Plume/plume.sqlite",
				SizeBytes:     24 * 1024 * 1024,
				SessionCount:  42,
				ArchivedCount: 8,
				MessageCount:  512,
			},
		},
		Gateway: magpie.Gateway{
			Connected: true,
			Name:      "Magpie",
			BaseURL:   "http://127.0.0.1:4321",
			API:       "anthropic_messages",
			APIKey:    "sk-test-secret",
			Models: []magpie.Model{
				{ID: "claude-opus-4-6", Name: "Claude Opus 4.6", Context: 200000},
				{ID: "gpt-5.4", Name: "GPT-5.4", Context: 400000},
				{ID: "gemini-3.1-pro", Name: "Gemini 3.1 Pro", Context: 1000000},
			},
		},
		Projects: []project.Project{
			{ID: "p1", Name: "Plume Workspace", Path: "/tmp/plume-ws"},
		},
		Sessions: []session.Summary{
			{ID: "a1", Title: "历史归档会话一", ProjectID: "p1", Archived: true, MessageCount: 6, UpdatedAt: now - 3600_000},
			{ID: "a2", Title: "历史归档会话二", ProjectID: "p1", Archived: true, MessageCount: 4, UpdatedAt: now - 7200_000},
		},
	}
	app.RT = &state.Runtime{Data: &state.DataHub{AlwaysAllow: agent.NewAlwaysAllowStore(dir)}}
	app.Prefs.ReduceMotion = "on"
	return app
}

func newNarrowSettingsHost() *Host {
	prov := &setproviders.Host{
		NotifyPopoutWindows:               func() {},
		SyncSessionModelAndEffortOnSwitch: func() {},
	}
	return &Host{
		Appearance: &appearance.Host{
			ResolvedDarkTarget:  func() bool { return true },
			ActiveSkinOverride:  func() *theme.SkinOverride { return nil },
			NotifyPopoutWindows: func() {},
		},
		Models:    &models.Host{Providers: prov},
		Providers: prov,
		Storage: &storage.Host{
			AppVersionString:    func() string { return "0.9.0" },
			UpdateProgressRatio: func() float32 { return 0 },
			CheckForUpdates:     func(bool) {},
		},
		CurrentChosenLocale:               func() string { return "" },
		ChangeLocale:                      func(string) {},
		HasBlockingNavModal:               func(bool, bool) bool { return false },
		NotifyPopoutWindows:               func() {},
		SyncSessionModelAndEffortOnSwitch: func() {},
		RequestPermissionModeChange:       func(agent.PermissionMode) {},
	}
}

func assertCleanDialogInternalSignals(t *testing.T, tester *ui.Tester) {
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

func renderSettingsInLocale(t *testing.T, app *state.App, sec state.SettingsSectionID, locale string, w, h int) (*ui.Tester, ui.Rect) {
	t.Helper()
	app.Settings.SettingsOpen = true
	app.Settings.SettingsSection = sec
	kit.EnsureScroll(&app.Settings.SettingsScroll).ScrollTo(0, 0)
	p := theme.Compute(true, theme.AccentBlue, 0.5)
	p.Reduced = true
	host := newNarrowSettingsHost()
	tester := ui.NewTesterWith(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		theme.With(p, func() {
			BuildSettingsOverlay(app, host)
		})
	}, float32(w), float32(h), ui.TesterOptions{Now: time.Now()})
	tester.SetLocale(locale)
	tester.Frame()
	tester.Frame()

	dlg, ok := tester.AccessByRole(ui.RoleDialog, locales.In(locale).SettingsTitle())
	if !ok {
		t.Fatalf("locale=%s sec=%s %dx%d 未找到设置弹窗 Dialog 节点", locale, sec, w, h)
	}
	assertCleanDialogInternalSignals(t, tester)
	return tester, dlg.Bounds
}

func renderSettingsAt(t *testing.T, app *state.App, sec state.SettingsSectionID, w, h int) (*ui.Tester, ui.Rect) {
	t.Helper()
	return renderSettingsInLocale(t, app, sec, "zh-Hans", w, h)
}

func assertInsideRight(t *testing.T, ctx string, r, container ui.Rect) {
	t.Helper()
	if r.W <= 0 || r.H <= 0 {
		t.Fatalf("%s 几何尺寸异常：%#v", ctx, r)
	}
	if r.X < container.X-1 || r.X+r.W > container.X+container.W+1 {
		t.Fatalf("%s 越出设置弹窗水平边界：item=%#v dialog=%#v", ctx, r, container)
	}
}

func findControlByLabel(t *testing.T, tester *ui.Tester, label string) ui.Rect {
	t.Helper()
	for _, info := range tester.AccessAll() {
		if info.Name == label && info.Focusable {
			return info.Bounds
		}
	}
	t.Fatalf("找不到控件 %q，access=%+v", label, tester.AccessAll())
	return ui.Rect{}
}

func TestSettingsNarrowLayoutNoOverflowOrVerticalCrush(t *testing.T) {
	for _, sz := range [][2]int{{760, 640}, {640, 640}, {480, 800}} {
		w, h := sz[0], sz[1]

		t.Run("general", func(t *testing.T) {
			app := newNarrowSettingsApp(t)
			tester, dlg := renderSettingsAt(t, app, state.SecGeneral, w, h)

			// 窄于 CompactWindowWidth(760) 时左侧导航应折叠为 56px 图标栏；>=760 时保持展开态且按钮可读。
			if w < 760 && tester.HasText("基础设置") {
				t.Fatalf("%dx%d (<760) 窄窗下设置左侧导航应折叠为图标栏，不应仍渲染宽导航分组标题", w, h)
			}
			if w >= 760 && !tester.HasText("基础设置") {
				t.Fatalf("%dx%d (>=760) 窗口下设置左侧导航应保持展开态分组标题", w, h)
			}
			// 默认推理强度应改为下拉选择，不再平铺 8 项分段按钮。
			if tester.HasText("极简") || tester.HasText("超高") || tester.HasText("极致") {
				t.Fatalf("%dx%d 默认推理强度应使用下拉选择而非平铺 8 项分段条", w, h)
			}
			title, okT := tester.Find("默认推理强度")
			if !okT {
				t.Fatalf("%dx%d 缺少默认推理强度标题", w, h)
			}
			btnBounds := findControlByLabel(t, tester, "默认推理强度")
			if title.W < 60 || title.H > 32 {
				t.Fatalf("%dx%d 默认推理强度标题被挤成竖排：title=%#v", w, h, title)
			}
			assertInsideRight(t, "默认推理强度下拉框", btnBounds, dlg)

			// 打开下拉菜单并选择「高」，确认偏好写入生效。
			tester.ClickAt(ui.Point{X: btnBounds.X + btnBounds.W/2, Y: btnBounds.Y + btnBounds.H/2})
			tester.Frame()
			if err := tester.ChooseMenuItem("高"); err != nil {
				t.Fatalf("%dx%d 选择默认推理强度「高」失败：%v (menu=%v)", w, h, err, tester.Menu())
			}
			tester.Frame()
			if app.Prefs.ThinkingEffort != "high" {
				t.Fatalf("%dx%d 选择「高」后 ThinkingEffort 应为 high，got=%q", w, h, app.Prefs.ThinkingEffort)
			}
		})

		t.Run("about", func(t *testing.T) {
			app := newNarrowSettingsApp(t)
			tester, dlg := renderSettingsAt(t, app, state.SecAbout, w, h)

			// 自动检查更新频率改为下拉选择，避免 7 项分段条裁切右侧 24 小时。
			if tester.HasText("12 小时") || tester.HasText("24 小时") {
				t.Fatalf("%dx%d 自动检查更新频率应使用下拉选择而非平铺 7 项分段条", w, h)
			}
			title, okT := tester.Find("自动检查更新频率")
			if !okT {
				t.Fatalf("%dx%d 缺少自动检查更新频率标题", w, h)
			}
			btnBounds := findControlByLabel(t, tester, "自动检查更新频率")
			if title.W < 80 || title.H > 32 {
				t.Fatalf("%dx%d 自动检查更新频率标题被挤成竖排：title=%#v", w, h, title)
			}
			assertInsideRight(t, "自动检查更新频率下拉框", btnBounds, dlg)

			// 打开下拉菜单并选择「12 小时」，确认持久化字段更新。
			tester.ClickAt(ui.Point{X: btnBounds.X + btnBounds.W/2, Y: btnBounds.Y + btnBounds.H/2})
			tester.Frame()
			if err := tester.ChooseMenuItem("12 小时"); err != nil {
				t.Fatalf("%dx%d 选择更新频率「12 小时」失败：%v (menu=%v)", w, h, err, tester.Menu())
			}
			tester.Frame()
			if app.Prefs.UpdateCheckHours == nil || *app.Prefs.UpdateCheckHours != 12 {
				t.Fatalf("%dx%d 选择「12 小时」后 UpdateCheckHours 应为 12，got=%v", w, h, app.Prefs.UpdateCheckHours)
			}
		})

		t.Run("storage", func(t *testing.T) {
			app := newNarrowSettingsApp(t)
			tester, dlg := renderSettingsAt(t, app, state.SecStorage, w, h)

			title, okT := tester.Find("按最后更新时间清理")
			if !okT {
				t.Fatalf("%dx%d 找不到按最后更新时间清理标题", w, h)
			}
			if title.W < 100 || title.H > 36 {
				t.Fatalf("%dx%d 按最后更新时间清理标题被挤成多行竖排：title=%#v", w, h, title)
			}
			for _, label := range []string{"清理 90 天前", "清理 30 天前", "清理 7 天前"} {
				btn, ok := tester.Find(label)
				if !ok {
					t.Fatalf("%dx%d 找不到按钮 %q", w, h, label)
				}
				assertInsideRight(t, label, btn, dlg)
			}
			// 日期区间起止输入框不得越出弹窗边界；在 760px 下仍保持同行不退化为竖排。
			m := locales.In("zh-Hans")
			startIn, okStart := tester.AccessByRole(ui.RoleTextField, m.SettingsStorageDateStart())
			endIn, okEnd := tester.AccessByRole(ui.RoleTextField, m.SettingsStorageDateEnd())
			if !okStart || !okEnd {
				t.Fatalf("%dx%d 缺少日期区间输入框：okStart=%v okEnd=%v", w, h, okStart, okEnd)
			}
			assertInsideRight(t, "开始日期输入框", startIn.Bounds, dlg)
			assertInsideRight(t, "结束日期输入框", endIn.Bounds, dlg)
			if w >= 760 && math.Abs(float64(startIn.Bounds.Y-endIn.Bounds.Y)) > 4 {
				t.Fatalf("%dx%d 日期区间起止框应保持同行，实际 start=%#v end=%#v", w, h, startIn.Bounds, endIn.Bounds)
			}
		})

		t.Run("models_magpie", func(t *testing.T) {
			app := newNarrowSettingsApp(t)
			tester, dlg := renderSettingsAt(t, app, state.SecModels, w, h)

			// API 格式三项（含最右 Messages）完整落在弹窗内不被裁切。
			for _, label := range []string{"Responses", "Chat Completions", "Messages"} {
				r, ok := tester.Find(label)
				if !ok {
					t.Fatalf("%dx%d 找不到 API 格式选项 %q", w, h, label)
				}
				assertInsideRight(t, "API格式/"+label, r, dlg)
			}
			// 窄屏折行后连接卡变高，滚动编辑器确保 API Key 与操作按钮均落在可视区内再测几何边界。
			kit.EnsureScroll(&app.Settings.SettingsModels.EditorScroll).ScrollTo(0, 180)
			tester.Frame()
			tester.Frame()
			// API Key 输入框不得被压成极窄细缝，测试连接与断开按钮均完整留在弹窗内。
			keyIn, okKey := tester.AccessByRole(ui.RoleTextField, "API Key")
			if !okKey {
				t.Fatalf("%dx%d 找不到 API Key 输入框", w, h)
			}
			if keyIn.Bounds.W < 150 {
				t.Fatalf("%dx%d API Key 输入框被过度挤压：bounds=%#v", w, h, keyIn.Bounds)
			}
			assertInsideRight(t, "API Key 输入框", keyIn.Bounds, dlg)
			for _, label := range []string{"测试连接", "断开 Magpie"} {
				r, ok := tester.Find(label)
				if !ok {
					t.Fatalf("%dx%d 找不到 Magpie 操作按钮 %q", w, h, label)
				}
				assertInsideRight(t, label, r, dlg)
			}
		})

		t.Run("default_models", func(t *testing.T) {
			app := newNarrowSettingsApp(t)
			app.Models = []state.ComposerModel{
				{Id: "magpie/claude-opus-4-6", ModelID: "claude-opus-4-6", Name: "Claude Opus 4.6", Provider: "Magpie", Window: "200K"},
				{Id: "magpie/gpt-5.4", ModelID: "gpt-5.4", Name: "GPT-5.4", Provider: "Magpie", Window: "400K"},
			}
			tester, dlg := renderSettingsAt(t, app, state.SecDefaultModels, w, h)
			for _, label := range []string{"默认对话模型", "自动标题模型"} {
				title, ok := tester.Find(label)
				if !ok {
					t.Fatalf("%dx%d 默认模型页缺少标题 %q", w, h, label)
				}
				if title.W < 60 || title.H > 32 {
					t.Fatalf("%dx%d 默认模型页标题 %q 被挤成竖排：title=%#v", w, h, label, title)
				}
				assertInsideRight(t, label, findControlByLabel(t, tester, label), dlg)
			}
		})

		t.Run("archived", func(t *testing.T) {
			app := newNarrowSettingsApp(t)
			tester, dlg := renderSettingsAt(t, app, state.SecArchived, w, h)

			searchIn, okS := tester.AccessByRole(ui.RoleTextField, locales.In("zh-Hans").SettingsArchivedSearchLabel())
			clearBtn, okC := tester.Find(locales.In("zh-Hans").SettingsArchivedClearAll())
			if !okS || !okC {
				t.Fatalf("%dx%d 归档工具栏缺少元素：okS=%v okC=%v", w, h, okS, okC)
			}
			if searchIn.Bounds.W < 120 {
				t.Fatalf("%dx%d 归档搜索框被压得过窄：%#v", w, h, searchIn.Bounds)
			}
			assertInsideRight(t, "归档搜索框", searchIn.Bounds, dlg)
			assertInsideRight(t, "清空归档按钮", clearBtn, dlg)
		})
	}
}

func TestSettingsGeneralCustomThinkingEffortPreservedAndResettable(t *testing.T) {
	app := newNarrowSettingsApp(t)
	app.Prefs.ThinkingEffort = "custom-budget"
	tester, dlg := renderSettingsAt(t, app, state.SecGeneral, 760, 640)

	if !tester.HasText("custom-budget") {
		t.Fatalf("非标准自定义 ThinkingEffort 应在下拉框中回显，texts=%v", tester.Texts())
	}
	btnBounds := findControlByLabel(t, tester, "默认推理强度")
	assertInsideRight(t, "默认推理强度下拉框", btnBounds, dlg)

	tester.ClickAt(ui.Point{X: btnBounds.X + btnBounds.W/2, Y: btnBounds.Y + btnBounds.H/2})
	tester.Frame()
	if err := tester.ChooseMenuItem(locales.In("zh-Hans").ProviderModelsDefaultBadge()); err != nil {
		t.Fatalf("选择默认项恢复清空失败：%v (menu=%v)", err, tester.Menu())
	}
	tester.Frame()
	if app.Prefs.ThinkingEffort != "" {
		t.Fatalf("选择默认项后 ThinkingEffort 应清空，got=%q", app.Prefs.ThinkingEffort)
	}
}

func TestSettingsNarrowLayoutEnglishAndSplitBoundary(t *testing.T) {
	t.Run("en_760", func(t *testing.T) {
		m := locales.In("en")
		for _, sec := range []state.SettingsSectionID{state.SecGeneral, state.SecAbout, state.SecModels, state.SecDefaultModels} {
			app := newNarrowSettingsApp(t)
			app.Models = []state.ComposerModel{
				{Id: "magpie/claude-opus-4-6", ModelID: "claude-opus-4-6", Name: "Claude Opus 4.6", Provider: "Magpie", Window: "200K"},
			}
			tester, dlg := renderSettingsInLocale(t, app, sec, "en", 760, 640)
			switch sec {
			case state.SecGeneral:
				title, ok := tester.Find(m.SettingsThinkingEffortTitle())
				if !ok || title.W < 80 || title.H > 36 {
					t.Fatalf("en 760x640 thinking title crushed: ok=%v rect=%#v", ok, title)
				}
				assertInsideRight(t, "en thinking select", findControlByLabel(t, tester, m.SettingsThinkingEffortTitle()), dlg)
			case state.SecAbout:
				title, ok := tester.Find(m.SettingsAboutUpdateFreqTitle())
				if !ok || title.W < 80 || title.H > 36 {
					t.Fatalf("en 760x640 auto-check title crushed: ok=%v rect=%#v", ok, title)
				}
				assertInsideRight(t, "en auto-check select", findControlByLabel(t, tester, m.SettingsAboutUpdateFreqTitle()), dlg)
			case state.SecModels:
				for _, label := range []string{"Responses", "Chat Completions", "Messages"} {
					r, ok := tester.Find(label)
					if !ok {
						t.Fatalf("en 760x640 missing API format %q", label)
					}
					assertInsideRight(t, "en API/"+label, r, dlg)
				}
			case state.SecDefaultModels:
				title, ok := tester.Find(m.SettingsDefaultChatModelTitle())
				if !ok || title.W < 80 || title.H > 36 {
					t.Fatalf("en 760x640 default chat model title crushed: ok=%v rect=%#v", ok, title)
				}
				assertInsideRight(t, "en default chat select", findControlByLabel(t, tester, m.SettingsDefaultChatModelTitle()), dlg)
			}
		}
	})

	t.Run("models_split_1048", func(t *testing.T) {
		app := newNarrowSettingsApp(t)
		tester, dlg := renderSettingsAt(t, app, state.SecModels, 1048, 760)
		for _, label := range []string{"Responses", "Chat Completions", "Messages", "测试连接", "断开 Magpie"} {
			r, ok := tester.Find(label)
			if !ok {
				t.Fatalf("1048x760 双栏临界宽度缺少控件 %q", label)
			}
			assertInsideRight(t, "1048/"+label, r, dlg)
		}
		keyIn, ok := tester.AccessByRole(ui.RoleTextField, "API Key")
		if !ok || keyIn.Bounds.W < 150 {
			t.Fatalf("1048x760 双栏临界宽度 API Key 输入框异常：ok=%v bounds=%#v", ok, keyIn.Bounds)
		}
		assertInsideRight(t, "1048/API Key", keyIn.Bounds, dlg)
	})
}

// 连续创建独立窗口后切到相同语言，弹窗名称仍须跟随各自的窗口信号。
func TestSettingsDialogLocaleFollowsWindow(t *testing.T) {
	for i := 0; i < 2; i++ {
		app := newNarrowSettingsApp(t)
		app.Settings.SettingsSection = state.SecAbout
		p := theme.Compute(true, theme.AccentBlue, 0.5)
		p.Reduced = true
		host := newNarrowSettingsHost()
		builds := 0
		tester := ui.NewTesterWith(func() {
			builds++
			ui.Current().Root().Style(s.Background(p.Shell))
			theme.With(p, func() { BuildSettingsOverlay(app, host) })
		}, 760, 640, ui.TesterOptions{Now: time.Now()})
		if i == 0 {
			tester.SetLocale("zh-Hans")
		}
		for _, loc := range []string{"en", "zh-Hans", "en"} {
			tester.SetLocale(loc)
			tester.Frame()
			want := locales.In(loc).SettingsTitle()
			if _, ok := tester.AccessByRole(ui.RoleDialog, want); !ok {
				t.Fatalf("窗口 %d 切换到 %s 后 Dialog 名称应为 %q", i+1, loc, want)
			}
			if builds != 1 {
				t.Fatalf("窗口 %d 切换到 %s 后根视图发生重建：%d", i+1, loc, builds)
			}
			assertCleanDialogInternalSignals(t, tester)
		}
	}
}
