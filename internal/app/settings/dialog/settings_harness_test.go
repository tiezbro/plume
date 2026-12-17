// settings_harness_test.go 为 settings/dialog 单域真渲染测试提供轻量测试桩，无需引入整壳 shell.view。
package dialog_test

import (
	"image"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setappearance "plume/internal/app/settings/appearance"
	setdialog "plume/internal/app/settings/dialog"
	setmodels "plume/internal/app/settings/models"
	setproviders "plume/internal/app/settings/providers"
	setstorage "plume/internal/app/settings/storage"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/providers/magpie"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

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

type settingsTestApp struct {
	state.App
	winCtx         *ui.Context
	providersHost  setproviders.Host
	modelsHost     setmodels.Host
	appearanceHost setappearance.Host
	storageHost    setstorage.Host
	dialogHost     setdialog.Host
}

type settingsHarness struct {
	t       *testing.T
	app     *settingsTestApp
	tester  *ui.Tester
	updates chan func()
}

func assertCleanDialogTestSignals(t *testing.T, tester *ui.Tester) {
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

func newSettingsApp(t *testing.T, dataDir string, pref state.Preferences, dispatch func(func())) *settingsTestApp {
	t.Helper()
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  dataDir,
		Dispatch: dispatch,
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &settingsTestApp{
		App: state.App{
			RT:      rt,
			DataDir: dataDir,
			Prefs:   pref,
			Views:   map[string]*state.SessionView{},
			Settings: state.SettingsUIState{
				SettingsSection:  state.SecGeneral,
				ArchivedSelected: map[string]bool{},
			},
		},
	}
	if pref.PreMagpieModel != "" {
		a.MagpieFallback.Restore(setproviders.ParseModelRefString(pref.PreMagpieModel))
	}
	a.providersHost = setproviders.Host{
		SetGateway: func(gw magpie.Gateway) { a.setGateway(gw) },
	}
	a.modelsHost = setmodels.Host{
		Providers: &a.providersHost,
		ToggleModelStar: func(id string) {
			if slices.Contains(a.Prefs.StarredModels, id) {
				a.Prefs.StarredModels = slices.DeleteFunc(a.Prefs.StarredModels, func(s string) bool { return s == id })
			} else {
				a.Prefs.StarredModels = append(a.Prefs.StarredModels, id)
			}
			a.SavePreferences()
			a.Signals.Notify(kit.DomainSettings)
		},
	}
	a.appearanceHost = setappearance.Host{
		ActiveSkinOverride:   func() *theme.SkinOverride { return nil },
		ActiveStudioSkinInfo: func(locales.Messages) (string, string, bool) { return "", "", false },
		NotifyPopoutWindows:  func() {},
		ResolvedDarkTarget: func() bool {
			switch a.Prefs.Theme {
			case string(mygo.ThemeDark):
				return true
			case string(mygo.ThemeLight):
				return false
			default:
				if a.winCtx != nil {
					return a.winCtx.Theme().Dark
				}
				return false
			}
		},
		SetThemeSource: func(src mygo.ThemeSource) { a.setThemeSource(src) },
	}
	a.dialogHost = setdialog.Host{
		Appearance:          &a.appearanceHost,
		Models:              &a.modelsHost,
		Providers:           &a.providersHost,
		Storage:             &a.storageHost,
		HasBlockingNavModal: func(bool, bool) bool { return false },
		NotifyPopoutWindows: func() {},
		CurrentChosenLocale: func() string { return "zh-Hans" },
	}
	return a
}

func (a *settingsTestApp) setGateway(gateway magpie.Gateway) {
	wasMagpieModel := strings.HasPrefix(a.Prefs.Model, "magpie/")
	a.Gateway = gateway
	if gateway.Connected && gateway.IsEnabled() && gateway.DefaultModel != "" && gateway.DefaultModel != a.Prefs.MagpieDefault {
		if prev := setproviders.ParseModelRefString(a.Prefs.Model); prev.ProviderID != "" && prev.ProviderID != state.MagpieVirtualProviderID {
			a.MagpieFallback.RememberBeforeMagpie(prev)
			a.Prefs.PreMagpieModel = prev.ProviderID + "/" + prev.ModelID
		}
		a.Prefs.MagpieDefault = gateway.DefaultModel
		a.Prefs.Model = "magpie/" + gateway.DefaultModel
		a.SavePreferences()
	}
	if !gateway.Connected {
		setproviders.RebuildModels(&a.App, &a.providersHost)
		if wasMagpieModel {
			setproviders.RestorePreMagpieModel(&a.App, &a.providersHost)
		}
		a.Signals.Notify(kit.DomainSettings)
		return
	}
	setproviders.RebuildModels(&a.App, &a.providersHost)
	a.Signals.Notify(kit.DomainSettings)
}

func (a *settingsTestApp) setThemeSource(src mygo.ThemeSource) {
	a.Prefs.Theme = string(src)
	a.SavePreferences()
	if a.Host.ApplyThemeSource != nil {
		a.Host.ApplyThemeSource(src)
	}
	a.Signals.Notify(kit.DomainTheme, kit.DomainSettings)
}

func newSettingsHarness(t *testing.T) *settingsHarness {
	t.Helper()
	h := &settingsHarness{
		t:       t,
		updates: make(chan func(), 256),
	}
	h.app = newSettingsApp(t, t.TempDir(), state.DefaultPreferences(), func(fn func()) { h.updates <- fn })
	h.tester = ui.NewTesterWith(func() {
		h.app.winCtx = ui.Current()
		palRes := theme.NewResolver(func() theme.Target {
			_ = h.app.Signals.Watch(kit.DomainTheme)
			_ = h.app.Signals.Watch(kit.DomainSettings)
			return theme.Target{
				Dark:     h.app.appearanceHost.ResolvedDarkTarget(),
				Accent:   state.AccentPresets[0].Color,
				Contrast: 0.5,
				Reduced:  h.app.ReduceMotion(),
			}
		})
		theme.Bind(palRes)
		ui.Box().Style(
			s.Width(s.Fill), s.Height(s.Fill),
			s.Background(theme.ColorOf(palRes, func(cur theme.Palette) s.Color { return cur.Shell })),
		).Children(func() {
			setdialog.BuildSettingsOverlay(&h.app.App, &h.app.dialogHost)
			setmodels.BuildSettingsModelsOverlays(&h.app.App, &h.app.modelsHost)
		})
	}, 1240, 760, ui.TesterOptions{Now: time.Now()})
	h.tester.SetLocale("zh-Hans")
	h.app.Host.ApplyThemeSource = func(source mygo.ThemeSource) {
		switch source {
		case mygo.ThemeLight:
			h.tester.SetDark(false)
		case mygo.ThemeDark:
			h.tester.SetDark(true)
		}
	}
	return h
}

func (h *settingsHarness) drain() {
	for {
		select {
		case fn := <-h.updates:
			fn()
		default:
			return
		}
	}
}

func (h *settingsHarness) settle() {
	h.drain()
	h.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
	h.tester.Frame()
	h.tester.Advance(400 * time.Millisecond)
	h.drain()
	h.tester.Frame()
}

func (h *settingsHarness) applyUntil(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.After(5 * time.Second)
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

func assertNear(t *testing.T, what string, got, want float32) {
	t.Helper()
	if float32(math.Abs(float64(got-want))) > 2 {
		t.Fatalf("%s = %.1f，期望 %.1f (±2)", what, got, want)
	}
}

func regionPix(img *image.RGBA, r image.Rectangle) []byte {
	b := r.Intersect(img.Bounds())
	out := make([]byte, 0, b.Dx()*b.Dy()*4)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		off := img.PixOffset(b.Min.X, y)
		out = append(out, img.Pix[off:off+b.Dx()*4]...)
	}
	return out
}
