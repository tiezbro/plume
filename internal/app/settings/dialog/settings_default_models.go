// settings_default_models.go 承载「设置 › 默认模型」页的宿主接线：聚合 5 类场景默认模型读写与子浮层生命周期。
package dialog

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/settings/dialog/defaultmodels"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/modelpicker"
	"plume/internal/infra/locales"
)

func (a *view) defaultModelsState() *defaultmodels.State {
	return a.host.defaultModelsState()
}

func (a *view) deactivateDefaultModelsSettings() {
	if a.host != nil && a.host.defaultModels != nil {
		a.host.defaultModels.ResetOverlays()
	}
}

func composerModelPickerOptions(models []state.ComposerModel) []modelpicker.Option {
	opts := make([]modelpicker.Option, 0, len(models))
	for _, mdl := range models {
		id := strings.TrimSpace(mdl.Id)
		if id == "" {
			continue
		}
		opts = append(opts, modelpicker.Option{
			ID:       id,
			ModelID:  strings.TrimSpace(mdl.ModelID),
			Name:     strings.TrimSpace(mdl.Name),
			Provider: strings.TrimSpace(mdl.Provider),
			Window:   strings.TrimSpace(mdl.Window),
		})
	}
	return opts
}

func (a *view) sideChatDefaultModelValue() (string, bool) {
	if a.host.SideChatDefaultModel != nil {
		return a.host.SideChatDefaultModel()
	}
	var raw map[string]any
	_ = a.prefs.LoadPluginSettings("plume.side-chat", &raw)
	id, _ := raw["defaultModelId"].(string)
	enabled := a.prefs.PluginEnabled("plume.side-chat", true)
	if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil {
		enabled = a.rt.Ext.Plugins.IsEnabled("plume.side-chat")
	}
	return strings.TrimSpace(id), enabled
}

func (a *view) saveSideChatDefaultModel(modelID string) error {
	trimmed := strings.TrimSpace(modelID)
	if a.host.SetSideChatDefaultModel != nil {
		return a.host.SetSideChatDefaultModel(trimmed)
	}
	raw := map[string]any{}
	_ = a.prefs.LoadPluginSettings("plume.side-chat", &raw)
	if trimmed == "" {
		delete(raw, "defaultModelId")
	} else {
		raw["defaultModelId"] = trimmed
	}
	if err := a.prefs.SavePluginSettings("plume.side-chat", raw); err != nil {
		return err
	}
	a.savePreferences()
	_, enabled := a.sideChatDefaultModelValue()
	a.syncSideChatSettingsSignal(trimmed, enabled)
	a.signals.Notify(kit.DomainSettings)
	return nil
}

func (a *view) defaultModelsHost(st *defaultmodels.State) defaultmodels.Host {
	ss := a.settingsSignals()
	chatID := strings.TrimSpace(a.prefs.Model)
	if chatID == "" || a.modelIndexByID(chatID) < 0 {
		if active, ok := a.activeModel(); ok {
			chatID = strings.TrimSpace(active.Id)
		}
	}
	if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.ExtBundle != nil && a.rt.Ext.ExtBundle.Memory != nil && !st.MemoryLoaded {
		if cfg, err := a.rt.Ext.ExtBundle.Memory.Settings(); err == nil {
			st.MemoryModel = strings.TrimSpace(cfg.SummarizeModel)
			st.MemoryAutoEnabled = cfg.ProjectEnabled && cfg.AutoSummarizeEnabled
			st.MemoryLoaded = true
		} else {
			st.ActionError = err.Error()
		}
	}
	sideModel, _ := a.sideChatDefaultModelValue()
	return defaultmodels.Host{
		DefaultChatModel:  chatID,
		DefaultImageModel: strings.TrimSpace(a.prefs.ImageModel),
		TitleModel:        strings.TrimSpace(a.prefs.TitleModel),
		MemoryModel:       st.MemoryModel,
		SideChatModel:     sideModel,
		ChatModels: func() []modelpicker.Option {
			_ = ss.DefaultModelsRev.Get()
			_ = a.signals.Watch(kit.DomainComposer)
			return composerModelPickerOptions(a.models())
		},
		ImageModels: func() []modelpicker.Option {
			_ = ss.DefaultModelsRev.Get()
			_ = a.signals.Watch(kit.DomainComposer)
			return composerModelPickerOptions(a.imageModels())
		},
		EffectiveImageHint: func() string {
			_ = ss.DefaultModelsRev.Get()
			_ = a.signals.Watch(kit.DomainComposer)
			imgs := a.imageModels()
			if len(imgs) > 0 {
				return strings.TrimSpace(imgs[0].Name)
			}
			return ""
		},
		AutoTitleEnabled: ss.AutoTitle.Get,
		MemoryAvailable: func() bool {
			_ = ss.DefaultModelsRev.Get()
			return a.rt != nil && a.rt.Ext != nil && a.rt.Ext.ExtBundle != nil && a.rt.Ext.ExtBundle.Memory != nil
		},
		MemoryAutoEnabled: func() bool {
			_ = ss.MemoryAutoEnabled.Get()
			_ = ss.DefaultModelsRev.Get()
			return st.MemoryAutoEnabled
		},
		SideChatEnabled: func() bool {
			_ = ss.SideChatEnabled.Get()
			_ = a.signals.Watch(kit.DomainPlugins)
			_, enabled := a.sideChatDefaultModelValue()
			return enabled
		},
		Reduced: func() bool {
			_ = ss.ReduceMotion.Get()
			return a.watchReduceMotion()
		},
		OnSelectChatModel: func(modelID string) {
			a.setDefaultModelID(modelID)
		},
		OnSelectImageModel: func(modelID string) {
			a.setImageModelID(modelID)
		},
		OnSelectTitleModel: func(modelID string) {
			a.prefs.TitleModel = strings.TrimSpace(modelID)
			a.savePreferences()
			a.signals.Notify(kit.DomainSettings)
		},
		OnSelectMemoryModel: func(modelID string) error {
			if a.rt == nil || a.rt.Ext == nil || a.rt.Ext.ExtBundle == nil || a.rt.Ext.ExtBundle.Memory == nil {
				return nil
			}
			store := a.rt.Ext.ExtBundle.Memory
			cfg, err := store.Settings()
			if err != nil {
				return err
			}
			cfg.SummarizeModel = strings.TrimSpace(modelID)
			if err := store.SaveSettings(cfg); err != nil {
				return err
			}
			st.MemoryModel = cfg.SummarizeModel
			st.MemoryAutoEnabled = cfg.ProjectEnabled && cfg.AutoSummarizeEnabled
			st.MemoryLoaded = true
			a.memorySettingsState().Invalidate()
			a.syncMemorySettingsSignal(st.MemoryModel, st.MemoryAutoEnabled)
			a.signals.Notify(kit.DomainSettings)
			return nil
		},
		OnSelectSideChatModel: a.saveSideChatDefaultModel,
		OnOpenModelsSettings:  func() { a.switchSettingsSection(state.SecModels) },
	}
}

func (a *view) watchDefaultModelsHostSync(st *defaultmodels.State) {
	ss := a.settingsSignals()
	first := true
	ui.Watch(func() [3]uint64 {
		return [3]uint64{
			ss.DefaultModelsRev.Get(),
			a.signals.Watch(kit.DomainComposer),
			a.signals.Watch(kit.DomainPlugins),
		}
	}, func(_, _ [3]uint64) {
		if first {
			first = false
			return
		}
		st.SyncHost(a.defaultModelsHost(st))
	})
}

func (a *view) buildDefaultModelsSettingsPage(m locales.Messages) {
	st := a.defaultModelsState()
	a.watchDefaultModelsHostSync(st)
	defaultmodels.BuildPage(m, st, a.defaultModelsHost(st))
}

func (a *view) buildDefaultModelsSettingsOverlays() {
	ui.DynamicOn(func() bool {
		_ = a.signals.Watch(kit.DomainSettings)
		_ = a.signals.Watch(kit.DomainOverlays)
		return a.settings.SettingsOpen && a.settings.SettingsSection == state.SecDefaultModels
	}, func(active bool) {
		if !active {
			return
		}
		st := a.defaultModelsState()
		a.watchDefaultModelsHostSync(st)
		// 浮层文案经 reactiveMessages 响应式取语言，m 仅在窗口语言为空时兜底，与 locales.In("") 等价；
		// 构建体内不读语言，避免切语言整窗重建或重挂浮层。
		defaultmodels.BuildOverlays(locales.In(""), st, a.defaultModelsHost(st))
	})
}
