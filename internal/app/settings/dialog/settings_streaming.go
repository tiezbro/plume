// settings_streaming.go 承载设置页「流式对话」分组的宿主接线，同步流式效果偏好与跨窗口通知。
package dialog

import (
	"github.com/egoist/mygo/ui"

	streamview "plume/internal/app/settings/dialog/streaming"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
)

func (a *view) streamingState() *streamview.State {
	return a.host.streamingState()
}

func (a *view) deactivateStreamingSettings() {
	if a.host != nil && a.host.streaming != nil {
		a.host.streaming.Deactivate()
	}
}

func (a *view) streamingHost() streamview.Host {
	return streamview.Host{
		ReadConfig: func() markdown.StreamTextConfig {
			return a.prefs.ResolvedStreamText()
		},
		SaveConfig: func(cfg markdown.StreamTextConfig) {
			a.prefs.SetStreamText(cfg)
			a.savePreferences()
			a.syncSettingsSignals()
			a.signals.Notify(kit.DomainSettings, kit.DomainChat)
			if a.host != nil && a.host.NotifyPopoutWindows != nil {
				a.host.NotifyPopoutWindows()
			}
		},
		ResetAll: func() {
			a.prefs.SetStreamText(markdown.DefaultStreamTextConfig())
			a.savePreferences()
			a.syncSettingsSignals()
			a.signals.Notify(kit.DomainSettings, kit.DomainChat)
			if a.host != nil && a.host.NotifyPopoutWindows != nil {
				a.host.NotifyPopoutWindows()
			}
		},
		ReduceMotion: a.reduceMotion,
		PushToast:    a.pushToast,
		ActiveModelID: func() string {
			if a.prefs != nil {
				return a.prefs.Model
			}
			return ""
		},
		ActiveModelName: func() string {
			if a.prefs != nil {
				return a.prefs.Model
			}
			return ""
		},
	}
}

func (a *view) buildStreamingSettingsPage(m locales.Messages) {
	st := a.streamingState()
	host := a.streamingHost()
	first := true
	ui.Watch(func() uint64 { return a.signals.Watch(kit.DomainSettings) }, func(_, _ uint64) {
		if first {
			first = false
			return
		}
		st.SyncHost(a.streamingHost())
	})
	streamview.BuildPage(m, st, host)
}
