// websearch_visual_test.go 验证网页搜索设置页在浅色/深色、中英文与窄窗下的真渲染几何边界，
// 并在设置 PLUME_WEBSEARCH_SNAPSHOT_DIR 时输出视觉核对 PNG（常规 go test 不落盘）。
package searchindex

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/core/agent/runtime/websearch"
	"plume/internal/infra/storage/vault"
	"plume/internal/ui/tokens/theme"
)

func TestWebSearchLayoutNoOverflowAcrossWidthsAndLocales(t *testing.T) {
	for _, tc := range []struct {
		name   string
		locale string
		w, h   int
	}{
		{"zh_normal", "zh-Hans", 780, 920},
		{"zh_narrow", "zh-Hans", 480, 1080},
		{"en_normal", "en", 780, 920},
		{"en_narrow", "en", 480, 1080},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			v := vault.New(dir)
			store, err := websearch.NewSettingsStore(websearch.DefaultSettingsPath(dir), v)
			if err != nil {
				t.Fatalf("创建 store 失败：%v", err)
			}
			_, _ = store.SetKey(websearch.KeyTavily, "tvly-demo-123456")
			_, _ = store.SetProvider(websearch.ProviderTavily)

			st := NewWebSearchState()
			st.ExpandedKey = websearch.KeyTavily
			host := WebSearchHost{
				Store:     store,
				Reduced:   true,
				OnOpenURL: func(string) {},
			}
			p := theme.Compute(true, theme.AccentBlue, 0.5)
			p.Reduced = true

			tester := ui.NewTester(func() {
				c := ui.Current()
				c.Root().Style(s.Background(p.Shell))
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(20, 16, 24, 16)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(720)).Children(func() {
						BuildWebSearchPage(st, host)
					})
				})
				BuildWebSearchOverlays(st, host)
			}, float32(tc.w), float32(tc.h))
			tester.SetDark(true)
			tester.SetLocale(tc.locale)
			tester.Frame()
			tester.Frame()

			for _, info := range tester.AccessAll() {
				if info.Bounds.W <= 0 || info.Bounds.H <= 0 {
					continue
				}
				if info.Bounds.X < -1 || info.Bounds.X+info.Bounds.W > float32(tc.w)+1 {
					t.Fatalf("%s 控件 %q 越出水平边界：bounds=%#v width=%d", tc.name, info.Name, info.Bounds, tc.w)
				}
			}

			keyField, ok := tester.AccessByRole(ui.RoleTextField, "Tavily API Key")
			if !ok {
				t.Fatalf("%s 展开抽屉后未找到 Tavily API Key 输入框", tc.name)
			}
			if keyField.Bounds.W < 150 {
				t.Fatalf("%s 密钥输入框被过度挤压：bounds=%#v", tc.name, keyField.Bounds)
			}
			assertNoReactiveIssues(t, tester)
		})
	}
}

func TestWebSearchVisualSnapshots(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("PLUME_WEBSEARCH_SNAPSHOT_DIR"))
	if outDir == "" {
		t.Skip("仅在设置 PLUME_WEBSEARCH_SNAPSHOT_DIR 时输出网页搜索页快照")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("创建快照目录失败：%v", err)
	}

	renderScene := func(name, locale string, dark bool, w, h int, setup func(store *websearch.SettingsStore, st *WebSearchState)) {
		t.Helper()
		dir := t.TempDir()
		v := vault.New(dir)
		store, err := websearch.NewSettingsStore(websearch.DefaultSettingsPath(dir), v)
		if err != nil {
			t.Fatalf("初始化 store 失败：%v", err)
		}
		st := NewWebSearchState()
		if setup != nil {
			setup(store, st)
		}
		host := WebSearchHost{
			Store:     store,
			Reduced:   true,
			OnOpenURL: func(string) {},
		}
		p := theme.Compute(dark, theme.AccentBlue, 0.5)
		p.Reduced = true
		tester := ui.NewTester(func() {
			c := ui.Current()
			c.Root().Style(s.Background(p.Shell))
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(24, 28, 32, 28)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(720)).Children(func() {
					BuildWebSearchPage(st, host)
				})
			})
			BuildWebSearchOverlays(st, host)
		}, float32(w), float32(h))
		tester.SetDark(dark)
		if locale != "" {
			tester.SetLocale(locale)
		}
		tester.Frame()
		tester.Frame()

		if err := saveTestPNG(filepath.Join(outDir, name+".png"), tester.Image()); err != nil {
			t.Fatalf("写出 %s.png 失败：%v", name, err)
		}
	}

	renderScene("01_dark_default", "zh-Hans", true, 780, 900, nil)
	renderScene("02_light_configured_pinned", "zh-Hans", false, 780, 900, func(store *websearch.SettingsStore, _ *WebSearchState) {
		_, _ = store.SetKey(websearch.KeyTavily, "tvly-demo-123456")
		_, _ = store.SetProvider(websearch.ProviderTavily)
	})
	renderScene("03_dark_expanded_drawer", "zh-Hans", true, 780, 960, func(store *websearch.SettingsStore, st *WebSearchState) {
		_, _ = store.SetKey(websearch.KeyTavily, "tvly-demo-123456")
		_, _ = store.SetProvider(websearch.ProviderTavily)
		st.ExpandedKey = websearch.KeyTavily
	})
	renderScene("04_dark_ambiguous", "zh-Hans", true, 780, 960, func(store *websearch.SettingsStore, _ *WebSearchState) {
		_, _ = store.SetKey(websearch.KeyTavily, "tvly-demo-123456")
		_, _ = store.SetKey(websearch.KeyBrave, "brv-demo-654321")
	})
	renderScene("05_dark_missing_key", "zh-Hans", true, 780, 960, func(store *websearch.SettingsStore, st *WebSearchState) {
		_, _ = store.SetProvider(websearch.ProviderDeepSeek)
		st.ExpandedKey = websearch.KeyDeepSeek
	})
	renderScene("06_dark_narrow", "zh-Hans", true, 480, 1080, func(store *websearch.SettingsStore, st *WebSearchState) {
		_, _ = store.SetKey(websearch.KeyTavily, "tvly-demo-123456")
		_, _ = store.SetProvider(websearch.ProviderTavily)
		st.ExpandedKey = websearch.KeyTavily
	})
	renderScene("07_light_en", "en", false, 780, 900, func(store *websearch.SettingsStore, st *WebSearchState) {
		_, _ = store.SetKey(websearch.KeyBrave, "brv-demo-654321")
		st.ExpandedKey = websearch.KeyBrave
	})
}

func saveTestPNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	encErr := png.Encode(f, img)
	closeErr := f.Close()
	if encErr != nil {
		return encErr
	}
	return closeErr
}
