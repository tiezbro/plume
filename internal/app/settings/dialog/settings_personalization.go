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
	a.Settings.SettingsPersonalizationActive = false
	if a.host != nil && a.host.personalization != nil {
		a.host.personalization.ResetOverlays()
	}
}

func (a *view) ensurePromptPresetStore() *prompt.PresetStore {
	if a.RT != nil && a.RT.Data != nil && a.RT.Data.PromptPresets != nil {
		return a.RT.Data.PromptPresets
	}
	trashFn := a.Host.TrashPathFn
	if trashFn == nil {
		trashFn = mygo.Shell.TrashItem
	}
	if a.RT != nil {
		a.RT.Data.PromptPresets = prompt.NewPresetStore(a.DataDir, trashFn)
		return a.RT.Data.PromptPresets
	}
	return prompt.NewPresetStore(a.DataDir, trashFn)
}

func (a *view) personalizationHost(_ locales.Messages) persview.Host {
	inst, rawTone := a.Prefs.ResolvedPersonalization()
	store := a.ensurePromptPresetStore()
	return persview.Host{
		GlobalInstructions: inst,
		Tone:               prompt.NormalizeTone(rawTone),
		Reduced:            a.ReduceMotion(),
		LoadPresets: func() prompt.PresetsView {
			if store == nil {
				return prompt.PresetsView{}
			}
			return store.View()
		},
		SaveInstructions: func(text string) error {
			if a.Prefs.Personalization == nil {
				a.Prefs.Personalization = &state.PersonalizationPrefs{}
			}
			a.Prefs.Personalization.CustomInstructions = text
			a.SavePreferences()
			a.Settings.ProjectLayers.Loaded = false
			return nil
		},
		SelectTone: func(tone prompt.Tone) {
			if a.Prefs.Personalization == nil {
				a.Prefs.Personalization = &state.PersonalizationPrefs{}
			}
			a.Prefs.Personalization.Tone = string(prompt.NormalizeTone(string(tone)))
			a.SavePreferences()
			a.Settings.ProjectLayers.Loaded = false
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
	if a.Settings.SettingsOpen && a.Settings.SettingsSection == state.SecPersonalization && !a.Settings.SettingsPersonalizationActive {
		a.Settings.SettingsPersonalizationActive = true
		st.InstructionsLoaded = false
		st.PresetsLoaded = false
	}
	first := true
	ui.Watch(func() uint64 { return a.Signals.Watch(kit.DomainSettings) }, func(_, _ uint64) {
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
		_ = a.Signals.Watch(kit.DomainSettings)
		_ = a.Signals.Watch(kit.DomainOverlays)
		return overlayKey{
			on:  a.Settings.SettingsOpen && a.Settings.SettingsSection == state.SecPersonalization,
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
