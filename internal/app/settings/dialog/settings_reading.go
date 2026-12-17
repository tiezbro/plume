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
		a.savePreferences()
		a.syncSettingsSignals()
		a.signals.Notify(kit.DomainSettings, kit.DomainTheme)
		if a.host != nil && a.host.NotifyPopoutWindows != nil {
			a.host.NotifyPopoutWindows()
		}
	}
	return readingview.Host{
		ReadPref: func() prefs.MarkdownStylePref {
			return a.prefs.ResolvedMarkdownStyle()
		},
		SavePref: func(pref prefs.MarkdownStylePref) {
			a.prefs.SetMarkdownStyle(pref)
			notify()
		},
		ResetPref: func() {
			a.prefs.ResetMarkdownStyle()
			notify()
		},
		ReadInlineSpec: func() codetheme.InlineSpec {
			return a.prefs.InlineCodeSpec()
		},
		SaveInlineColors: func(lightBg, lightFg, darkBg, darkFg string) {
			a.prefs.InlineCodeLightBg = lightBg
			a.prefs.InlineCodeLightFg = lightFg
			a.prefs.InlineCodeDarkBg = darkBg
			a.prefs.InlineCodeDarkFg = darkFg
			notify()
		},
		ReadCodeStyle: func() prefs.CodeStyle {
			return a.prefs.CodeStyle()
		},
		ReadBodyFontSize: func() float32 {
			return a.prefs.FontSizeValue()
		},
		ReadUIFont: func(dark bool) string {
			return a.prefs.UiFontStackFor(dark)
		},
		ReadSkinView: func() coreappearance.View {
			if a.appearanceView != nil {
				return a.appearanceView()
			}
			return coreappearance.View{}
		},
		InitialDark: func() bool {
			return theme.Peek().Dark
		},
		SetDraft: func(draft prefs.MarkdownStyleDraftSnap) {
			if ss := a.settingsSignals(); ss != nil && ss.MarkdownStyleDraft != nil {
				if ss.MarkdownStyleDraft.Peek() != draft {
					ss.MarkdownStyleDraft.Set(draft)
				}
			}
		},
		PushToast: a.pushToast,
	}
}

func (a *view) buildReadingSettingsPage(m locales.Messages) {
	st := a.readingState()
	host := a.readingHost()
	first := true
	ui.Watch(func() [3]uint64 {
		return [3]uint64{
			a.signals.Watch(kit.DomainSettings),
			a.signals.Watch(kit.DomainTheme),
			a.signals.Watch(kit.DomainPlugins),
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
