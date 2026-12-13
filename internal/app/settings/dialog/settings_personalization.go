// settings_personalization.go 承载设置页「个性化」分组的宿主接线，串联全局自定义指令、语气偏好与本地身份预设存储。
package dialog

import (
	"errors"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	persview "plume/internal/app/settings/dialog/personalization"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/prompt"
	"plume/internal/infra/locales"
)

func (a *view) personalizationState() *persview.State {
	return a.host.personalizationState()
}

func (a *view) deactivatePersonalizationSettings() {
	a.settings.SettingsPersonalizationActive = false
	if a.host != nil && a.host.personalization != nil {
		a.host.personalization.ResetOverlays()
	}
}

func (a *view) ensurePromptPresetStore() *prompt.PresetStore {
	if a.rt != nil && a.rt.Data != nil && a.rt.Data.PromptPresets != nil {
		return a.rt.Data.PromptPresets
	}
	trashFn := a.appHost.TrashPathFn
	if trashFn == nil {
		trashFn = mygo.Shell.TrashItem
	}
	if a.rt != nil {
		a.rt.Data.PromptPresets = prompt.NewPresetStore(*a.dataDir, trashFn)
		return a.rt.Data.PromptPresets
	}
	return prompt.NewPresetStore(*a.dataDir, trashFn)
}

func (a *view) personalizationHost(_ locales.Messages) persview.Host {
	inst, rawTone := a.prefs.ResolvedPersonalization()
	store := a.ensurePromptPresetStore()
	return persview.Host{
		GlobalInstructions: inst,
		Tone:               prompt.NormalizeTone(rawTone),
		Reduced:            a.reduceMotion(),
		LoadPresets: func() prompt.PresetsView {
			if store == nil {
				return prompt.PresetsView{}
			}
			return store.View()
		},
		SaveInstructions: func(text string) error {
			if a.prefs.Personalization == nil {
				a.prefs.Personalization = &state.PersonalizationPrefs{}
			}
			a.prefs.Personalization.CustomInstructions = text
			a.savePreferences()
			a.settings.ProjectLayers.Loaded = false
			return nil
		},
		SelectTone: func(tone prompt.Tone) {
			if a.prefs.Personalization == nil {
				a.prefs.Personalization = &state.PersonalizationPrefs{}
			}
			a.prefs.Personalization.Tone = string(prompt.NormalizeTone(string(tone)))
			a.savePreferences()
			a.settings.ProjectLayers.Loaded = false
		},
		SelectPreset: func(id string) error {
			if store == nil {
				return errors.New("preset store unavailable")
			}
			return store.Select(id)
		},
		SavePreset: func(in prompt.SavePresetInput) (prompt.PresetItem, error) {
			if store == nil {
				return prompt.PresetItem{}, errors.New("preset store unavailable")
			}
			return store.Save(in)
		},
		ResetPreset: func(id string) error {
			if store == nil {
				return errors.New("preset store unavailable")
			}
			return store.Reset(id)
		},
		RemovePreset: func(id string) error {
			if store == nil {
				return errors.New("preset store unavailable")
			}
			return store.Remove(id)
		},
	}
}

func (a *view) buildPersonalizationSettingsPage(m locales.Messages) {
	st := a.personalizationState()
	host := a.personalizationHost(m)
	if a.settings.SettingsOpen && a.settings.SettingsSection == state.SecPersonalization && !a.settings.SettingsPersonalizationActive {
		a.settings.SettingsPersonalizationActive = true
		st.InstructionsLoaded = false
		st.PresetsLoaded = false
	}
	first := true
	ui.Watch(func() uint64 { return a.signals.Watch(kit.DomainSettings) }, func(_, _ uint64) {
		if first {
			first = false
			return
		}
		st.SyncHost(a.personalizationHost(m))
	})
	persview.BuildPage(m, st, host)
}

func (a *view) buildPersonalizationSettingsOverlays() {
	c := ui.Current()
	type overlayKey struct {
		on  bool
		loc string
	}
	active := ui.NewMemo(func() overlayKey {
		_ = a.signals.Watch(kit.DomainSettings)
		_ = a.signals.Watch(kit.DomainOverlays)
		return overlayKey{
			on:  a.settings.SettingsOpen && a.settings.SettingsSection == state.SecPersonalization,
			loc: c.Locale(),
		}
	})
	ui.DynamicOn(active.Get, func(k overlayKey) {
		if !k.on {
			return
		}
		m := locales.In(k.loc)
		persview.BuildOverlays(m, a.personalizationState(), a.personalizationHost(m))
	})
}
