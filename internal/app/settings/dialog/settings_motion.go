// settings_motion.go 承载设置页「交互动效」分组的宿主接线，同步交互动效偏好、减少动态效果、皮肤建议与跨窗口通知。
package dialog

import (
	"github.com/egoist/mygo/ui"

	motionview "plume/internal/app/settings/dialog/motion"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	"plume/internal/core/skinstudio"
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
			return a.prefs.ResolvedInteractionMotion()
		},
		SavePref: func(pref prefs.InteractionMotionPref) {
			a.prefs.SetInteractionMotion(pref)
			a.savePreferences()
			a.syncSettingsSignals()
			a.signals.Notify(kit.DomainSettings, kit.DomainTheme)
			if a.host != nil && a.host.NotifyPopoutWindows != nil {
				a.host.NotifyPopoutWindows()
			}
		},
		ResetPref: func() {
			a.prefs.ResetInteractionMotion()
			a.savePreferences()
			a.syncSettingsSignals()
			a.signals.Notify(kit.DomainSettings, kit.DomainTheme)
			if a.host != nil && a.host.NotifyPopoutWindows != nil {
				a.host.NotifyPopoutWindows()
			}
		},
		ReadReduceMotion: func() string {
			return a.prefs.ReduceMotionMode()
		},
		SaveReduceMotion: func(mode string) {
			a.prefs.ReduceMotion = mode
			a.savePreferences()
			a.syncSettingsSignals()
			a.signals.Notify(kit.DomainSettings, kit.DomainTheme)
			if a.host != nil && a.host.NotifyPopoutWindows != nil {
				a.host.NotifyPopoutWindows()
			}
		},
		EffectiveReduced: a.reduceMotion,
		ReadSkinView: func() skinstudio.View {
			if a.skinStudioView != nil {
				return a.skinStudioView()
			}
			return skinstudio.View{}
		},
		SetDraft: func(draft prefs.MotionDraftSnap) {
			if ss := a.settingsSignals(); ss != nil && ss.MotionDraft != nil {
				if ss.MotionDraft.Peek() != draft {
					ss.MotionDraft.Set(draft)
				}
			}
		},
		PushToast: a.pushToast,
	}
}

func (a *view) buildMotionSettingsPage(m locales.Messages) {
	st := a.motionState()
	host := a.motionHost()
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
		st.SyncHost(a.motionHost())
	})
	motionview.BuildPage(m, st, host)
}
