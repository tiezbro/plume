// image_model_settings.go 管理独立默认生图模型的候选列表、项目覆写解析与持久化选择。
package providers

import (
	"strings"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
)

func (a *view) imageModels() []state.ComposerModel {
	var out []state.ComposerModel
	for _, provider := range a.allDisplayProviders() {
		if !provider.Enabled {
			continue
		}
		for _, model := range provider.Models {
			if !llm.IsImageModel(model) {
				continue
			}
			name := model.Name
			if name == "" {
				name = model.ModelID
			}
			out = append(out, state.ComposerModel{Id: provider.ID + "/" + model.ModelID, ModelID: model.ModelID, Name: name, Provider: provider.Name})
		}
	}
	return out
}

func (a *view) projectOverrideImageModel(models []state.ComposerModel) string {
	if a.host == nil || a.host.EffectiveProjectImageModel == nil {
		return ""
	}
	cwd := a.app.CurrentSessionCWD()
	if cwd == "" {
		return ""
	}
	projImg := strings.TrimSpace(a.host.EffectiveProjectImageModel(cwd))
	if projImg == "" {
		return ""
	}
	for _, model := range models {
		if model.Id == projImg {
			return model.Id
		}
	}
	return ""
}

func (a *view) effectiveImageModelID() string {
	models := a.imageModels()
	if id := a.projectOverrideImageModel(models); id != "" {
		return id
	}
	for _, model := range models {
		if model.Id == a.app.Prefs.ImageModel {
			return model.Id
		}
	}
	if len(models) > 0 {
		return models[0].Id
	}
	return ""
}

func (a *view) setImageModelID(id string) {
	if id != "" {
		found := false
		for _, model := range a.imageModels() {
			if model.Id == id {
				found = true
				break
			}
		}
		if !found {
			return
		}
	}
	a.app.Prefs.ImageModel = id
	a.app.SavePreferences()
	a.app.Signals.Notify(kit.DomainSettings, kit.DomainComposer)
}
