// settings_motion.go 承载设置页「交互动效」分组的宿主接线，同步交互动效偏好、减少动态效果、皮肤建议与跨窗口通知。
package dialog

import (
	"github.com/egoist/mygo/ui"

	motionview "plume/internal/app/settings/dialog/motion"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	"plume/internal/core/appearance"
	"plume/internal/infra/locales"
)

func (a *view) motionState() *motionview.State {
	return a.host.motionState()
}

func (a *view) deactivateMotionSettings() {
	if a.host != nil && a.host.motion != nil {
		a.host.motion.Deactivate()
	}
}

func (a *view) motionHost() motionview.Host {
	return motionview.Host{
		ReadPref: func() prefs.InteractionMotionPref {
			return a.app.Prefs.ResolvedInteractionMotion()
		},
		SavePref: func(pref prefs.InteractionMotionPref) {
			a.app.Prefs.SetInteractionMotion(pref)
			a.app.SavePreferences()
			a.app.SyncSettingsSignals()
			a.app.Signals.Notify(kit.DomainSettings, kit.DomainTheme)
			if a.host != nil && a.host.NotifyPopoutWindows != nil {
				a.host.NotifyPopoutWindows()
			}
		},
		ResetPref: func() {
			a.app.Prefs.ResetInteractionMotion()
			a.app.SavePreferences()
			a.app.SyncSettingsSignals()
			a.app.Signals.Notify(kit.DomainSettings, kit.DomainTheme)
			if a.host != nil && a.host.NotifyPopoutWindows != nil {
				a.host.NotifyPopoutWindows()
			}
		},
		ReadReduceMotion: func() string {
			return a.app.Prefs.ReduceMotionMode()
		},
		SaveReduceMotion: func(mode string) {
			a.app.Prefs.ReduceMotion = mode
			a.app.SavePreferences()
			a.app.SyncSettingsSignals()
			a.app.Signals.Notify(kit.DomainSettings, kit.DomainTheme)
			if a.host != nil && a.host.NotifyPopoutWindows != nil {
				a.host.NotifyPopoutWindows()
			}
		},
		EffectiveReduced: a.app.ReduceMotion,
		ReadSkinView: func() appearance.View {
			return a.app.Appearance.View
		},
		SetDraft: func(draft prefs.MotionDraftSnap) {
			if ss := a.app.SettingsSignals(); ss != nil && ss.MotionDraft != nil {
				if ss.MotionDraft.Peek() != draft {
					ss.MotionDraft.Set(draft)
				}
			}
		},
		PushToast: a.app.PushToast,
	}
}

func (a *view) buildMotionSettingsPage(m locales.Messages) {
	st := a.motionState()
	host := a.motionHost()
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
		st.SyncHost(a.motionHost())
	})
	motionview.BuildPage(m, st, host)
}
