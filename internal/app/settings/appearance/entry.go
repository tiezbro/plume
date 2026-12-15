// entry.go 定义 appearance 原子业务包的控制器视图壳、最小 Host 契约与对外公开入口。
package appearance

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/skinstudio"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

// Host 定义外观设置页所需的跨大域回调契约，取代对全局 state.Bus 的依赖。
type Host struct {
	ActiveSkinOverride         func() *theme.SkinOverride
	ActiveStudioSkinInfo       func(m locales.Messages) (name, base string, ok bool)
	ApplySkinStudioID          func(id *string) bool
	NotifyPopoutWindows        func()
	OpenSkinStudio             func()
	ResolvedDarkTarget         func() bool
	SetFontSmoothingPreference func(on bool, restartToast string)
	SetThemeSource             func(source mygo.ThemeSource)
	SetWindowVibrancy          func(on bool)
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	rt                  *state.Runtime
	signals             *kit.UISignals
	prefs               *state.Preferences
	settings            *state.SettingsUIState
	appHost             *state.HostBridgeState
	dataDir             string
	settingsSignals     func() *state.SettingsReactiveSignals
	syncSettingsSignals func()
	savePreferences     func()
	openSettings        func(state.SettingsSectionID)
	closeSettings       func()
	pushToast           func(ui.Toast)
	resolvedCodeFont    func() string
	skinStudioView      func() skinstudio.View
	host                *Host
}

func newView(a *state.App, h *Host) *view {
	v := &view{host: h.orEmpty()}
	if a == nil {
		return v
	}
	v.rt = a.RT
	v.signals = &a.Signals
	v.prefs = &a.Prefs
	v.settings = &a.Settings
	v.appHost = &a.Host
	v.dataDir = a.DataDir
	v.settingsSignals = a.SettingsSignals
	v.syncSettingsSignals = a.SyncSettingsSignals
	v.savePreferences = a.SavePreferences
	v.openSettings = a.OpenSettings
	v.closeSettings = a.CloseSettings
	v.pushToast = a.PushToast
	v.resolvedCodeFont = a.ResolvedCodeFont
	v.skinStudioView = func() skinstudio.View { return a.SkinStudio.View }
	return v
}

// watchFineSignal 仅订阅单一细粒度来源信号，值变化时才差量同步派生控件信号，避免跨控件串扰。
func watchFineSignal[S comparable, T comparable](src ui.Reader[S], read func() T) *ui.Signal[T] {
	sig := ui.NewSignal(read())
	firstSync := true
	ui.Watch(src.Get, func(_, _ S) {
		if firstSync {
			firstSync = false
			return
		}
		if next := read(); sig.Peek() != next {
			sig.Set(next)
		}
	})
	return sig
}

func (a *view) newDarkModeMemo() *ui.Memo[bool] {
	r := theme.Reader()
	ss := a.settingsSignals()
	return ui.NewMemo(func() bool {
		themePref := ss.Theme.Get()
		_ = a.signals.Watch(kit.DomainTheme)
		palDark := r.Get().Dark
		if a.host.ActiveSkinOverride != nil {
			if skin := a.host.ActiveSkinOverride(); skin != nil {
				return skin.Dark
			}
		}
		switch mygo.ThemeSource(themePref) {
		case mygo.ThemeDark:
			return true
		case mygo.ThemeLight:
			return false
		default:
			if palDark {
				return true
			}
			if a.host.ResolvedDarkTarget != nil {
				return a.host.ResolvedDarkTarget()
			}
			return false
		}
	})
}

func (a *view) activeStudioSkinInfo(m locales.Messages) (string, string, bool) {
	if a.host.ActiveStudioSkinInfo == nil {
		return "", "", false
	}
	return a.host.ActiveStudioSkinInfo(m)
}

func (a *view) applySkinStudioID(id *string) bool {
	if a.host.ApplySkinStudioID == nil {
		return false
	}
	return a.host.ApplySkinStudioID(id)
}

func (a *view) notifyPopoutWindows() {
	if a.host.NotifyPopoutWindows != nil {
		a.host.NotifyPopoutWindows()
	}
}

func (a *view) setThemeSource(source mygo.ThemeSource) {
	if a.host.SetThemeSource != nil {
		a.host.SetThemeSource(source)
	}
}

func (a *view) saveAndNotify(domains ...kit.UIDomain) {
	a.savePreferences()
	a.notifyPopoutWindows()
	if len(domains) == 0 {
		a.signals.Notify(kit.DomainSettings, kit.DomainTheme)
		return
	}
	a.signals.Notify(domains...)
}

// BuildAppearancePage 渲染「设置 › 外观」页面。
func BuildAppearancePage(a *state.App, h *Host, m locales.Messages) {
	a.WatchSettingsDomainBridge()
	newView(a, h).buildAppearancePage(m)
}
