// panel_harness_test.go 为 panel/frame 单域真渲染测试提供轻量面板测试桩，无需引入整壳 shell.view。
package frame_test

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	panelfiles "plume/internal/app/panel/files"
	panelframe "plume/internal/app/panel/frame"
	panelgit "plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/providers/magpie"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/theme"
)

func assertNoReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现绑定/视图内非法写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

var testGateway = magpie.Gateway{
	Connected:    true,
	BaseURL:      "http://127.0.0.1:19999",
	APIKey:       "test-key",
	DefaultModel: "company/a",
	Models: []magpie.Model{
		{ID: "company/a", Name: "模型 A", Context: 200000},
		{ID: "company/b", Name: "模型 B", Context: 128000},
	},
}

type nopWindowSyncer struct{}

func (nopWindowSyncer) NotifyPopoutWindows()                {}
func (nopWindowSyncer) SyncCurrentSessionPanelPersistence() {}

type panelTestApp struct {
	state.App
	filesHost   panelfiles.Host
	gitHost     panelgit.Host
	previewHost panelpreview.Host
	frameHost   panelframe.Host
}

type panelHarness struct {
	t       *testing.T
	app     *panelTestApp
	tester  *ui.Tester
	ctx     *ui.Context
	updates chan func()
	darkSig *ui.Signal[bool]
}

func (a *panelTestApp) setGateway(gw magpie.Gateway) {
	a.Gateway = gw
}

func (a *panelTestApp) setThemeSource(src mygo.ThemeSource) {
	a.Prefs.Theme = string(src)
	a.SavePreferences()
	if a.Host.ApplyThemeSource != nil {
		a.Host.ApplyThemeSource(src)
	}
}

func newPanelHarness(t *testing.T) *panelHarness {
	t.Helper()
	h := &panelHarness{
		t:       t,
		updates: make(chan func(), 256),
		darkSig: ui.NewSignal(false),
	}
	dir := t.TempDir()
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  dir,
		Dispatch: func(fn func()) { h.updates <- fn },
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &panelTestApp{
		App: state.App{
			RT:      rt,
			DataDir: dir,
			Prefs:   state.DefaultPreferences(),
			Views:   map[string]*state.SessionView{},
			Panels: state.PanelHostState{
				SessionPanels:  map[string]*state.SessionPanelState{},
				SessionWindows: map[string]*state.SessionPopoutWindow{},
			},
		},
	}
	h.app = a

	plumeEditorTheme := func(p theme.Palette, bg s.Color) *editor.Theme {
		et := editor.DefaultTheme(&ui.Theme{Dark: p.Dark})
		ct := codetheme.SyntaxColors(p, bg, a.Prefs.CodeLightThemeID(), a.Prefs.CodeDarkThemeID())
		et.Background = ct.Background
		et.Text = ct.Text
		return et
	}
	a.filesHost = panelfiles.Host{
		OpenFilePreview: func(filePath string) {
			panelpreview.OpenFilePreview(&a.App, &a.previewHost, filePath)
		},
		WindowSyncer: nopWindowSyncer{},
	}
	a.gitHost = panelgit.Host{
		OpenFilePreview: func(filePath string) {
			panelpreview.OpenFilePreview(&a.App, &a.previewHost, filePath)
		},
		PlumeEditorTheme:    plumeEditorTheme,
		RefreshGitStatusFor: func(string, bool) {},
		LoadBranchesFor:     func(string) {},
		WindowSyncer:        nopWindowSyncer{},
	}
	a.previewHost = panelpreview.Host{
		BuildPreviewFileTree: func(keyPrefix string, st *state.FilesPanelState, openPath string, onPick func(path string)) {
			panelfiles.BuildPreviewFileTree(&a.App, &a.filesHost, keyPrefix, st, openPath, onPick)
		},
		ConfigureDocumentMarkdownOptions: func(_ *markdown.Options, _ theme.Palette, _, _ string) {},
		OpenFilesPanel:                   func() { panelfiles.OpenFilesPanel(&a.App, &a.filesHost) },
		PlumeEditorTheme:                 plumeEditorTheme,
		PreparePreviewFileTree: func(st *state.FilesPanelState, cwd string, extra []string, openPath string) {
			panelfiles.PreparePreviewFileTree(&a.App, &a.filesHost, st, cwd, extra, openPath)
		},
		ReplyMarkdownTheme: func(p theme.Palette) *markdown.Theme {
			return markdown.DefaultTheme(&ui.Theme{Dark: p.Dark})
		},
		WindowSyncer: nopWindowSyncer{},
	}
	a.frameHost = panelframe.Host{
		Files:                              &a.filesHost,
		Git:                                &a.gitHost,
		Preview:                            &a.previewHost,
		PopoutPanelTab:                     func(int) {},
		SessionTitleByID:                   func(string) string { return "" },
		StopSession:                        func(string) {},
		SyncCurrentSessionPanelPersistence: func() {},
	}

	type rootKey struct {
		open   bool
		dark   bool
		panelW float32
	}
	localeReady := ui.NewSignal(false)
	h.tester = ui.NewTester(func() {
		c := ui.Current()
		h.ctx = c
		ui.Show(localeReady, func() {
			ui.DynamicOn(func() rootKey {
				_ = a.Signals.Watch(kit.DomainPanel)
				_ = a.Signals.Watch(kit.DomainLayout)
				_ = a.Signals.Watch(kit.DomainTheme)
				dark := h.darkSig.Get()
				if a.Prefs.Theme == string(mygo.ThemeDark) {
					dark = true
				} else if a.Prefs.Theme == string(mygo.ThemeLight) {
					dark = false
				}
				panelW := a.Prefs.PanelWidth
				if panelW <= 0 {
					panelW = 520
				}
				return rootKey{open: a.Panels.PanelOpen, dark: dark, panelW: panelW}
			}, func(rk rootKey) {
				if len(a.PendingToasts) > 0 && c != nil {
					for _, toast := range a.PendingToasts {
						c.AddToast(toast)
					}
					a.PendingToasts = a.PendingToasts[:0]
				}
				p := kit.PlumePalette(rk.dark, state.AccentPresets[0].Color, 0.5)
				p.Reduced = a.ReduceMotion()
				ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
					if rk.open {
						panelframe.BuildPanel(&a.App, &a.frameHost, rk.panelW, 1, 0, false, false, 0)
					}
				})
			})
		})
	}, 1200, 760)
	h.tester.SetLocale("zh-Hans")
	localeReady.Set(true)
	a.Host.ApplyThemeSource = func(source mygo.ThemeSource) {
		switch source {
		case mygo.ThemeLight:
			h.tester.SetDark(false)
			h.darkSig.Set(false)
		case mygo.ThemeDark:
			h.tester.SetDark(true)
			h.darkSig.Set(true)
		}
		a.Signals.Notify(kit.DomainTheme)
	}
	t.Cleanup(func() { assertNoReactiveIssues(t, h.tester) })
	return h
}

func (h *panelHarness) setDark(dark bool) {
	h.tester.SetDark(dark)
	h.darkSig.Set(dark)
	if dark {
		h.app.Prefs.Theme = string(mygo.ThemeDark)
	} else {
		h.app.Prefs.Theme = string(mygo.ThemeLight)
	}
	h.app.Signals.Notify(kit.DomainTheme)
}

func (h *panelHarness) runInWindow(fn func()) {
	h.t.Helper()
	if h.ctx == nil {
		h.tester.Frame()
	}
	h.ctx.Post(fn)
	h.tester.Frame()
}

func (h *panelHarness) drain() {
	for {
		select {
		case fn := <-h.updates:
			fn()
		default:
			return
		}
	}
}

func (h *panelHarness) settle() {
	h.drain()
	h.tester.Frame()
	h.tester.Advance(400 * time.Millisecond)
	h.drain()
	h.tester.Frame()
}

func (h *panelHarness) applyUntil(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.After(8 * time.Second)
	for {
		h.drain()
		if cond() {
			return
		}
		select {
		case fn := <-h.updates:
			fn()
		case <-deadline:
			h.t.Fatalf("等待超时：%s", what)
		}
	}
}

func writeCenterBoxTransparentPNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	x0, x1 := w/4, w*3/4
	y0, y1 := h/4, h*3/4
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 32, G: 132, B: 232, A: 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func runTempGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=PlumeTest",
		"GIT_AUTHOR_EMAIL=test@plume.local",
		"GIT_COMMITTER_NAME=PlumeTest",
		"GIT_COMMITTER_EMAIL=test@plume.local",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}
