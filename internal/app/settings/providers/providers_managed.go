// providers_managed.go 实现外部插件托管模型供应商的异步保存/移除、模型列表编辑、运行期动态令牌挂载与终局暂停联动。
package providers

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/providers"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func (a *view) findPluginProvider(id string) (llm.ProviderConfig, bool) {
	if a.pluginProviders == nil {
		return llm.ProviderConfig{}, false
	}
	for _, p := range *a.pluginProviders {
		if p.ID == id {
			return p, true
		}
	}
	return llm.ProviderConfig{}, false
}

func (a *view) managedProviderBusy(id string) bool {
	if id == "" || a.settings == nil {
		return false
	}
	return a.settings.SettingsModels.ManagedBusy[id]
}

func (a *view) setManagedProviderBusy(id string, busy bool) {
	if id == "" || a.settings == nil {
		return
	}
	if busy {
		if a.settings.SettingsModels.ManagedBusy == nil {
			a.settings.SettingsModels.ManagedBusy = map[string]bool{}
		}
		a.settings.SettingsModels.ManagedBusy[id] = true
		return
	}
	delete(a.settings.SettingsModels.ManagedBusy, id)
}

func (a *view) attachManagedTokenSource(cfg *llm.ProviderConfig, managedBy string) {
	if cfg == nil || cfg.TokenSource != nil {
		return
	}
	mb := strings.TrimSpace(managedBy)
	if mb == "" || mb == "Magpie" {
		return
	}
	reg := a.providerRegistry()
	if reg == nil {
		return
	}
	if regCfg, ok := reg.Provider(cfg.ID); ok && regCfg.TokenSource != nil {
		cfg.TokenSource = regCfg.TokenSource
	}
}

func (a *view) updateManagedProvider(id string, mutate func(*llm.ProviderConfig)) {
	if a.managedProviderBusy(id) {
		return
	}
	cur, ok := a.findPluginProvider(id)
	if !ok {
		return
	}
	cand := cur
	mutate(&cand)
	if cand.Route == llm.ProviderRouteChatGPTPlan {
		for i := range cand.Models {
			cand.Models[i].Pricing = llm.ZeroPricing()
		}
	}
	clean, err := llm.ValidateProvider(cand)
	if err != nil {
		a.settings.SettingsModels.SaveError = err.Error()
		a.signals.Notify(kit.DomainSettings)
		return
	}
	a.persistManagedProvider(clean, nil)
}

func (a *view) saveManagedProviderModel(providerID string, next llm.ProviderModel, origModelID string) string {
	if a.managedProviderBusy(providerID) {
		return locales.ProviderNotFound()
	}
	cur, ok := a.findPluginProvider(providerID)
	if !ok {
		return locales.ProviderNotFound()
	}
	if cur.Route == llm.ProviderRouteChatGPTPlan {
		next.Pricing = llm.ZeroPricing()
	}
	models := append([]llm.ProviderModel(nil), cur.Models...)
	replaced := false
	if origModelID != "" {
		for i := range models {
			if models[i].ModelID == origModelID {
				models[i] = next
				replaced = true
				break
			}
		}
	}
	if !replaced {
		models = append(models, next)
	}
	cand := cur
	cand.Models = models
	clean, err := llm.ValidateProvider(cand)
	if err != nil {
		return err.Error()
	}
	onSuccess := func() {
		if origModelID != "" && origModelID != next.ModelID {
			oldFull := providerID + "/" + origModelID
			newFull := providerID + "/" + next.ModelID
			changedPref := false
			if a.prefs.Model == oldFull {
				a.prefs.Model = newFull
				changedPref = true
			}
			if a.prefs.ImageModel == oldFull {
				a.prefs.ImageModel = newFull
				changedPref = true
			}
			if changedPref {
				a.savePreferences()
			}
		}
		if a.prefs.Model == "" && len(*a.models) > 0 {
			a.setDefaultModelID(providerID + "/" + next.ModelID)
		}
	}
	if err := a.persistManagedProvider(clean, onSuccess); err != nil {
		return err.Error()
	}
	return ""
}

func (a *view) deleteManagedProviderModels(providerID string, modelIDs []string) {
	if a.managedProviderBusy(providerID) || len(modelIDs) == 0 {
		return
	}
	cur, ok := a.findPluginProvider(providerID)
	if !ok {
		return
	}
	drop := make(map[string]bool, len(modelIDs))
	for _, id := range modelIDs {
		drop[id] = true
	}
	kept := make([]llm.ProviderModel, 0, len(cur.Models))
	for _, m := range cur.Models {
		if !drop[m.ModelID] {
			kept = append(kept, m)
		}
	}
	cand := cur
	cand.Models = kept
	clean, err := llm.ValidateProvider(cand)
	if err != nil {
		a.settings.SettingsModels.SaveError = err.Error()
		a.signals.Notify(kit.DomainSettings)
		return
	}
	_ = a.persistManagedProvider(clean, nil)
}

func (a *view) persistManagedProvider(clean llm.ProviderConfig, onSuccess func()) error {
	reg := a.providerRegistry()
	if reg == nil {
		return providers.ErrSourceNotFound
	}
	id := clean.ID
	a.setManagedProviderBusy(id, true)
	a.settings.SettingsModels.SaveError = ""
	a.signals.Notify(kit.DomainSettings)

	applyResult := func(err error) {
		a.setManagedProviderBusy(id, false)
		if err != nil {
			a.settings.SettingsModels.SaveError = err.Error()
			a.signals.Notify(kit.DomainSettings)
			return
		}
		a.settings.SettingsModels.SaveError = ""
		a.syncPluginProvidersFromRegistry()
		if onSuccess != nil {
			onSuccess()
		}
		a.notifyPopoutWindows()
		a.signals.Notify(kit.DomainSettings)
	}

	var update func(func())
	if a.rt != nil {
		update = a.rt.DispatchFn()
	}
	if update == nil {
		err := reg.SaveProvider(clean)
		applyResult(err)
		return err
	}
	// 因为外部插件 provider.save 跨进程 RPC 可能耗时，所以放到后台执行再切回主线程更新 UI 状态。
	go func() {
		err := reg.SaveProvider(clean)
		update(func() { applyResult(err) })
	}()
	return nil
}

func (a *view) deleteManagedProvider(id string) {
	if a.managedProviderBusy(id) {
		return
	}
	reg := a.providerRegistry()
	if reg == nil {
		return
	}
	a.setManagedProviderBusy(id, true)
	a.settings.SettingsModels.SaveError = ""
	a.signals.Notify(kit.DomainSettings)

	applyResult := func(err error) {
		a.setManagedProviderBusy(id, false)
		if err != nil {
			a.settings.SettingsModels.SaveError = err.Error()
			a.signals.Notify(kit.DomainSettings)
			return
		}
		a.clearProviderTestResult(id)
		a.syncPluginProvidersFromRegistry()
		if a.settings.SettingsModels.SelectedID == id {
			next := ""
			if all := a.allDisplayProviders(); len(all) > 0 {
				next = all[0].ID
			}
			a.selectSettingsProvider(next)
		}
		a.notifyPopoutWindows()
		a.signals.Notify(kit.DomainSettings)
	}

	var update func(func())
	if a.rt != nil {
		update = a.rt.DispatchFn()
	}
	if update == nil {
		applyResult(reg.RemoveProvider(id))
		return
	}
	// 因为外部插件 provider.remove 可能伴随令牌吊销网络请求，所以放到后台执行再切回主线程刷新。
	go func() {
		err := reg.RemoveProvider(id)
		update(func() { applyResult(err) })
	}()
}

func (a *view) handleManagedTurnFailure(providerID string, fail llm.Failure) {
	reg := a.providerRegistry()
	if reg == nil || providerID == "" || providerID == MagpieVirtualProviderID {
		return
	}
	applyHandled := func(handled bool, nErr error) {
		if nErr != nil || !handled {
			return
		}
		a.syncPluginProvidersFromRegistry()
		a.notifyPopoutWindows()
		a.pushToast(ui.Toast{Title: locales.ProviderManagedPausedToast(), Type: "warning"})
	}
	var update func(func())
	if a.rt != nil {
		update = a.rt.DispatchFn()
	}
	if update == nil {
		handled, nErr := reg.NotifyFailure(providerID, fail)
		applyHandled(handled, nErr)
		return
	}
	go func() {
		handled, nErr := reg.NotifyFailure(providerID, fail)
		update(func() { applyHandled(handled, nErr) })
	}()
}

// buildReadOnlyProviderConnectionCard 渲染外部插件只读托管通道的连接信息卡片与测速入口。
func (a *view) buildReadOnlyProviderConnectionCard(
	prov llm.ProviderConfig,
	testing, hasTestRes bool,
	testRes llm.ProviderTestResult,
	m locales.Messages,
) {
	r := theme.Reader()
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	kit.SettingsSectionBlock(m.ProviderConnectionSection(), func() {
		if prov.ManagedBy != "" {
			kit.BuildProviderFieldRow(m.ModelSettingsPluginTag(), "", func() {
				ui.Text(prov.ManagedBy).Style(s.Font("monospace"), s.FontSize(theme.FontControl), s.TextColor(inkMuted), s.SingleLine(true))
			})
		}
		kit.BuildProviderFieldRow("Base URL", m.ProviderReadOnlyHint(), func() {
			ui.Text(prov.BaseURL).Style(s.Font("monospace"), s.FontSize(theme.FontControl), s.TextColor(inkMuted), s.SingleLine(true))
		})
		kit.BuildProviderFieldRow(m.ProviderApiFormat(), "", func() {
			ui.Text(llm.APIFormatLabel(prov.API)).Style(s.FontSize(theme.FontControl), s.TextColor(inkMuted), s.SingleLine(true))
		})
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Padding(theme.Space12, theme.Space16), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
			a.buildProviderTestButton(prov.ID, testing, hasTestRes, testRes, m, nil)
		})
		a.buildProviderTestFeedback(prov.ID, testing, hasTestRes, testRes, m)
	})
}
