// providers_chatgpt_ui.go 提供 plume.chatgpt 订阅 OAuth 的浏览器回调注入、异步登录/换号流程与已登录账号摘要缓存。
package providers

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/providers"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) openOAuthBrowserURL(rawURL string) error {
	if a.OpenExternalURL != nil {
		return a.OpenExternalURL(rawURL)
	}
	return mygo.Shell.OpenExternal(rawURL)
}

func formatChatGPTAccountLabel(st providers.ChatGPTAuthState) string {
	email := strings.TrimSpace(st.AccountEmail)
	ws := strings.TrimSpace(st.WorkspaceID)
	switch {
	case email != "" && ws != "":
		return email + " (" + ws + ")"
	case email != "":
		return email
	case ws != "":
		return ws
	default:
		return strings.TrimSpace(st.AccountSub)
	}
}

func (a *view) refreshChatGPTAccountLabel() {
	src := a.ensureChatGPTSource()
	if src == nil || src.OAuth() == nil {
		a.ChatgptAccountLabel = ""
		return
	}
	st, connected, err := src.OAuth().Load()
	if err != nil || !connected {
		a.ChatgptAccountLabel = ""
		return
	}
	a.ChatgptAccountLabel = formatChatGPTAccountLabel(st)
}

func (a *view) startChatGPTOAuth() {
	a.startChatGPTOAuthWithOptions(providers.ChatGPTAuthorizeOptions{})
}

func (a *view) startChatGPTOAuthWithOptions(opts providers.ChatGPTAuthorizeOptions) {
	if a.chatGPTBusy() {
		return
	}
	src := a.ensureChatGPTSource()
	if src == nil || src.OAuth() == nil {
		return
	}
	a.Settings.SettingsModels.ChatgptAuthorizing = true
	a.Signals.Notify(kit.DomainSettings)
	oauth := src.OAuth()
	parentCtx := a.RT.LifeCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	update := a.RT.Dispatch
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 3*time.Minute)
		defer cancel()
		st, err := oauth.AuthorizeWithOptions(ctx, opts)
		update(func() {
			a.Settings.SettingsModels.ChatgptAuthorizing = false
			if err != nil {
				a.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
				a.Signals.Notify(kit.DomainSettings)
				return
			}
			a.ChatgptAccountLabel = formatChatGPTAccountLabel(st)
			a.refreshChatGPTProviders()
			a.rebuildModels()
			a.selectSettingsProvider(providers.ChatGPTProviderID)
			a.PushToast(ui.Toast{
				Title: locales.ProviderChatGPTConnectedToast(),
				Type:  "success",
			})
			a.Signals.Notify(kit.DomainSettings)
		})
	}()
}

// buildReadOnlyProviderConnectionCard 渲染只读托管通道（如 ChatGPT OAuth 订阅）的连接卡片。
func (a *view) buildReadOnlyProviderConnectionCard(
	prov llm.ProviderConfig,
	testing, hasTestRes bool,
	testRes llm.ProviderTestResult,
	m locales.Messages,
) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	kit.SettingsSectionBlock(m.ProviderConnectionSection(), func() {
		if prov.Route == llm.ProviderRouteChatGPTPlan && a.ChatgptAccountLabel != "" {
			kit.BuildProviderFieldRow(m.ProviderChatGPTAccountLabel(), "", func() {
				ui.Text(a.ChatgptAccountLabel).Style(s.FontSize(theme.FontControl), s.TextColor(ink), s.SingleLine(true))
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
			if prov.Route == llm.ProviderRouteChatGPTPlan {
				switchLabel := m.ProviderChatGPTSwitchAccount()
				if a.Settings.SettingsModels.ChatgptAuthorizing {
					switchLabel = m.ProviderChatGPTConnecting()
				}
				action.Button(action.ButtonSpec{
					Key:      "provider-switch-account-" + prov.ID,
					Label:    func() string { return switchLabel },
					Icon:     icons.RefreshCw,
					Tone:     action.ToneOutline,
					Size:     action.SizeLG,
					Disabled: func() bool { return a.chatGPTBusy() },
					OnClick:  a.startChatGPTOAuth,
				})
				workspaceLabel := m.ProviderChatGPTSwitchWorkspace()
				workspaceTip := m.ProviderChatGPTSwitchWorkspaceTooltip()
				action.Button(action.ButtonSpec{
					Key:      "provider-switch-workspace-" + prov.ID,
					Label:    func() string { return workspaceLabel },
					Tooltip:  func() string { return workspaceTip },
					Icon:     icons.Globe,
					Tone:     action.ToneOutline,
					Size:     action.SizeLG,
					Disabled: func() bool { return a.chatGPTBusy() },
					OnClick: func() {
						a.startChatGPTOAuthWithOptions(providers.ChatGPTAuthorizeOptions{RotateHostID: true})
					},
				})
				action.Button(action.ButtonSpec{
					Key:     "provider-usage-link-" + prov.ID,
					Label:   func() string { return m.ProviderUsageLink() },
					Icon:    icons.ExternalLink,
					Tone:    action.ToneGhost,
					Size:    action.SizeLG,
					OnClick: func() { ui.Current().OpenURL(providers.ChatGPTUsageURL) },
				})
			}
		})
		a.buildProviderTestFeedback(prov.ID, testing, hasTestRes, testRes, m)
	})
}

func (a *view) chatGPTBusy() bool {
	return a.Settings.SettingsModels.ChatgptAuthorizing || a.Settings.SettingsModels.ChatgptDeleting
}

func (a *view) updateChatGPTProvider(mutate func(*llm.ProviderConfig)) {
	if a.Settings.SettingsModels.ChatgptDeleting {
		return
	}
	src := a.ensureChatGPTSource()
	if src == nil {
		return
	}
	list, err := src.List()
	if err != nil || len(list) == 0 {
		return
	}
	cand := list[0]
	mutate(&cand)
	if err := src.Save(cand); err != nil {
		a.Settings.SettingsModels.SaveError = err.Error()
		return
	}
	a.Settings.SettingsModels.SaveError = ""
	a.refreshChatGPTProviders()
	a.rebuildModels()
}

func (a *view) saveChatGPTModel(next llm.ProviderModel, origModelID string) string {
	if a.Settings.SettingsModels.ChatgptDeleting {
		return locales.ProviderNotFound()
	}
	src := a.ensureChatGPTSource()
	if src == nil {
		return locales.ProviderNotFound()
	}
	list, err := src.List()
	if err != nil || len(list) == 0 {
		return locales.ProviderNotFound()
	}
	cand := list[0]
	next.Pricing = llm.ZeroPricing()
	models := append([]llm.ProviderModel(nil), cand.Models...)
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
	cand.Models = models
	if err := src.Save(cand); err != nil {
		return err.Error()
	}
	if origModelID != "" && origModelID != next.ModelID && a.Prefs.Model == providers.ChatGPTProviderID+"/"+origModelID {
		a.Prefs.Model = providers.ChatGPTProviderID + "/" + next.ModelID
		a.SavePreferences()
	}
	a.refreshChatGPTProviders()
	a.rebuildModels()
	return ""
}

func (a *view) deleteChatGPTModels(modelIDs []string) {
	if a.Settings.SettingsModels.ChatgptDeleting {
		return
	}
	src := a.ensureChatGPTSource()
	if src == nil || len(modelIDs) == 0 {
		return
	}
	list, err := src.List()
	if err != nil || len(list) == 0 {
		return
	}
	drop := make(map[string]bool, len(modelIDs))
	for _, id := range modelIDs {
		drop[id] = true
	}
	cand := list[0]
	kept := make([]llm.ProviderModel, 0, len(cand.Models))
	for _, m := range cand.Models {
		if !drop[m.ModelID] {
			kept = append(kept, m)
		}
	}
	cand.Models = kept
	if err := src.Save(cand); err != nil {
		a.Settings.SettingsModels.SaveError = err.Error()
		return
	}
	a.Settings.SettingsModels.SaveError = ""
	a.refreshChatGPTProviders()
	a.rebuildModels()
}

func (a *view) deleteChatGPTProvider() {
	if a.chatGPTBusy() {
		return
	}
	src := a.ensureChatGPTSource()
	if src == nil {
		return
	}
	a.Settings.SettingsModels.ChatgptDeleting = true
	a.Settings.SettingsModels.SaveError = ""
	a.Signals.Notify(kit.DomainSettings)
	parentCtx := a.RT.LifeCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	applyResult := func(err error) {
		a.Settings.SettingsModels.ChatgptDeleting = false
		if err != nil {
			a.Settings.SettingsModels.SaveError = err.Error()
			a.Signals.Notify(kit.DomainSettings)
			return
		}
		a.clearProviderTestResult(providers.ChatGPTProviderID)
		a.ChatgptAccountLabel = ""
		a.refreshChatGPTProviders()
		a.rebuildModels()
		// 仅当用户当前仍停留在 ChatGPT 供应商时才切选下一项，绝不强抢已切走编辑的其它供应商草稿。
		if a.Settings.SettingsModels.SelectedID == providers.ChatGPTProviderID {
			next := ""
			if all := a.allDisplayProviders(); len(all) > 0 {
				next = all[0].ID
			}
			a.selectSettingsProvider(next)
		}
		a.notifyPopoutWindows()
		a.Signals.Notify(kit.DomainSettings)
	}
	update := a.RT.DispatchFn()
	if update == nil {
		ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
		defer cancel()
		applyResult(src.RemoveContext(ctx, providers.ChatGPTProviderID))
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(parentCtx, 10*time.Second)
		defer cancel()
		err := src.RemoveContext(ctx, providers.ChatGPTProviderID)
		update(func() { applyResult(err) })
	}()
}
