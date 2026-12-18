// settings_reading.go 承载设置页「阅读排版」分组的宿主接线，同步阅读排版偏好、皮肤建议、草稿信号与跨窗口通知。
package dialog

import (
	"github.com/egoist/mygo/ui"

	readingview "plume/internal/app/settings/dialog/reading"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	coreappearance "plume/internal/core/appearance"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/theme"
)

func (a *view) readingState() *readingview.State {
	return a.host.readingState()
}

func (a *view) deactivateReadingSettings() {
	if a.host != nil && a.host.reading != nil {
		a.host.reading.Deactivate()
	}
}

func (a *view) readingHost() readingview.Host {
	notify := func() {
		a.app.SavePreferences()
		a.app.SyncSettingsSignals()
		a.app.Signals.Notify(kit.DomainSettings, kit.DomainTheme)
		if a.host != nil && a.host.NotifyPopoutWindows != nil {
			a.host.NotifyPopoutWindows()
		}
	}
	return readingview.Host{
		ReadPref: func() prefs.MarkdownStylePref {
			return a.app.Prefs.ResolvedMarkdownStyle()
		},
		SavePref: func(pref prefs.MarkdownStylePref) {
			a.app.Prefs.SetMarkdownStyle(pref)
			notify()
		},
		ResetPref: func() {
			a.app.Prefs.ResetMarkdownStyle()
			notify()
		},
		ReadInlineSpec: func() codetheme.InlineSpec {
			return a.app.Prefs.InlineCodeSpec()
		},
		SaveInlineColors: func(lightBg, lightFg, darkBg, darkFg string) {
			a.app.Prefs.InlineCodeLightBg = lightBg
			a.app.Prefs.InlineCodeLightFg = lightFg
			a.app.Prefs.InlineCodeDarkBg = darkBg
			a.app.Prefs.InlineCodeDarkFg = darkFg
			notify()
		},
		ReadCodeStyle: func() prefs.CodeStyle {
			return a.app.Prefs.CodeStyle()
		},
		ReadBodyFontSize: func() float32 {
			return a.app.Prefs.FontSizeValue()
		},
		ReadUIFont: func(dark bool) string {
			return a.app.Prefs.UiFontStackFor(dark)
		},
		ReadSkinView: func() coreappearance.View {
			return a.app.Appearance.View
		},
		InitialDark: func() bool {
			return theme.Peek().Dark
		},
		SetDraft: func(draft prefs.MarkdownStyleDraftSnap) {
			if ss := a.app.SettingsSignals(); ss != nil && ss.MarkdownStyleDraft != nil {
				if ss.MarkdownStyleDraft.Peek() != draft {
					ss.MarkdownStyleDraft.Set(draft)
				}
			}
		},
		PushToast: a.app.PushToast,
	}
}

func (a *view) buildReadingSettingsPage(m locales.Messages) {
	st := a.readingState()
	host := a.readingHost()
	first := true
	ui.Watch(func() [3]uint64 {
		return [3]uint64{
			a.app.Signals.Watch(kit.DomainSettings),
			a.app.Signals.Watch(kit.DomainTheme),
			a.app.Signals.Watch(kit.DomainPlugins),
		}
	}, func(_, _ [3]uint64) {
		if first {
			first = false
			return
		}
		st.SyncHost(a.readingHost())
	})
	readingview.BuildPage(m, st, host)
}
