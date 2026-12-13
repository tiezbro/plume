// index_visual_test.go 验证「设置 › 索引库与语言服务」方案 A 在浅色/深色、宽窄窗、展开 LSP 安装抽屉
// 与 40,000 截断告警下的真渲染几何边界，并在设置 PLUME_INDEX_SNAPSHOT_DIR 时输出视觉核对 PNG。
package searchindex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	corelsp "plume/internal/core/agent/runtime/lsp"
	"plume/internal/core/commands/symbols"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func sampleIndexVisualState() (*IndexState, IndexHost) {
	st := NewIndexState()
	st.LoadedWorkspace = "/Users/mochida/Documents/plume-project/plume"
	st.HasStats = true
	st.Stats = symbols.IndexStats{
		WorkspaceRoot: st.LoadedWorkspace,
		FileCount:     642,
		SymbolCount:   14820,
		SkippedLarge:  4,
		SkippedBinary: 19,
		CacheHit:      true,
		ByLanguage: map[string]int{
			"go":   12940,
			"ts":   1120,
			"sh":   430,
			"json": 330,
		},
	}
	st.LSPLoaded = true
	st.ExpandedLSP = map[corelsp.Language]bool{
		corelsp.LangTypeScript: true,
	}
	st.LSPStatuses = []LSPProbeStatus{
		{Language: corelsp.LangTypeScript, DisplayName: "TypeScript / JavaScript", Found: false},
		{Language: corelsp.LangPython, DisplayName: "Python", Found: false},
		{
			Language:    corelsp.LangGo,
			DisplayName: "Go",
			Found:       true,
			ServerName:  "gopls",
			BinaryPath:  "/Users/mochida/.local/share/mise/installs/go/1.27.3/bin/gopls",
			RunningPID:  41820,
		},
		{Language: corelsp.LangRust, DisplayName: "Rust", Found: false},
		{
			Language:    corelsp.LangCPP,
			DisplayName: "C / C++",
			Found:       true,
			ServerName:  "clangd",
			BinaryPath:  "/usr/bin/clangd",
		},
	}
	host := IndexHost{
		WorkspaceRoot: st.LoadedWorkspace,
		Projects: []ProjectChoice{
			{ID: "p1", Name: "plume", RootPath: st.LoadedWorkspace},
			{ID: "p2", Name: "satin-mygo", RootPath: "/Users/mochida/Documents/plume-project/satin-mygo"},
		},
		Reduced:    true,
		OnCopyText: func(string, string) {},
	}
	return st, host
}

func TestIndexLayoutNoOverflowAcrossWidthsAndThemes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		dark      bool
		truncated bool
		w, h      int
	}{
		{"light_normal", false, false, 780, 980},
		{"dark_normal", true, false, 780, 980},
		{"dark_narrow_truncated", true, true, 480, 1280},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, host := sampleIndexVisualState()
			st.Stats.Truncated = tc.truncated
			p := theme.Compute(tc.dark, theme.AccentBlue, 0.5)
			p.Reduced = true

			tester := ui.NewTester(func() {
				c := ui.Current()
				c.Root().Style(s.Background(p.Shell))
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(20, 16, 24, 16)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(720)).Children(func() {
						BuildIndexPage(st, host)
					})
				})
				BuildIndexOverlays(st, host)
			}, float32(tc.w), float32(tc.h))
			tester.SetDark(tc.dark)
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

			searchField, ok := tester.AccessByRole(ui.RoleTextField, locales.SidxTrySearchTitle())
			if !ok {
				t.Fatalf("%s 未找到试搜输入框", tc.name)
			}
			if searchField.Bounds.W < 150 {
				t.Fatalf("%s 试搜输入框被过度挤压：bounds=%#v", tc.name, searchField.Bounds)
			}
			assertNoReactiveIssues(t, tester)
		})
	}
}

func TestIndexVisualSnapshots(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("PLUME_INDEX_SNAPSHOT_DIR"))
	if outDir == "" {
		t.Skip("仅在设置 PLUME_INDEX_SNAPSHOT_DIR 时输出索引库设置页快照")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("创建快照目录失败：%v", err)
	}

	renderScene := func(name string, dark bool, w, h int, setup func(st *IndexState)) {
		t.Helper()
		st, host := sampleIndexVisualState()
		if setup != nil {
			setup(st)
		}
		p := theme.Compute(dark, theme.AccentBlue, 0.5)
		p.Reduced = true
		tester := ui.NewTester(func() {
			c := ui.Current()
			c.Root().Style(s.Background(p.Shell))
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(24, 28, 32, 28)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(720)).Children(func() {
					BuildIndexPage(st, host)
				})
			})
			BuildIndexOverlays(st, host)
		}, float32(w), float32(h))
		tester.SetDark(dark)
		tester.Frame()
		tester.Frame()

		if err := saveTestPNG(filepath.Join(outDir, name+".png"), tester.Image()); err != nil {
			t.Fatalf("写出 %s.png 失败：%v", name, err)
		}
	}

	renderScene("01_light_default", false, 780, 960, nil)
	renderScene("02_dark_default", true, 780, 960, nil)
	renderScene("03_dark_narrow_truncated", true, 480, 1220, func(st *IndexState) {
		st.Stats.Truncated = true
	})
}
