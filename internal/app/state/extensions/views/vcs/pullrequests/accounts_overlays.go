// accounts_overlays.go 实现 V16 代码托管设置页的添加/编辑账号模态窗、平台选择浮层与删除确认弹窗，
// 1:1 还原 c9e681b7 交互：先验证再保存、PAT 密码掩码零回显、失败保留普通草稿，关闭/取消/成功/卸载立即清零内存凭据。
package pullrequests

import (
	"encoding/json"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

type accountsEditorState struct {
	isEdit    bool
	accountID string
	platform  string
	baseURL   string
	token     string
	label     string
	enabled   bool

	platformSig  *ui.Signal[string]
	baseURLSig   *ui.Signal[string]
	tokenSig     *ui.Signal[string]
	labelSig     *ui.Signal[string]
	platOpenSig  *ui.Signal[bool]
	verifyingSig *ui.Signal[bool]
	errTextSig   *ui.Signal[string]

	platAnchor    ui.Element
	urlEl         ui.Element
	tokenEl       ui.Element
	labelEl       ui.Element
	releaseVerify func()
}

func (ed *accountsEditorState) clearSecretDraft() {
	if ed == nil {
		return
	}
	ed.token = ""
	if ed.tokenSig != nil && ed.tokenSig.Peek() != "" {
		ed.tokenSig.Set("")
	}
	if ed.releaseVerify != nil {
		rel := ed.releaseVerify
		ed.releaseVerify = nil
		rel()
	}
}

func (st *accountsViewState) wipeEditorSecret() {
	if st == nil || st.editor == nil {
		return
	}
	st.editor.clearSecretDraft()
}

func (st *accountsViewState) openAccountEditor(existing *acctAccountView) {
	st.wipeEditorSecret()
	ed := &accountsEditorState{
		platform: acctPlatformGitHub,
		baseURL:  acctPlatformMetaFor(acctPlatformGitHub).DefaultBaseURL,
		enabled:  true,
	}
	if existing != nil {
		ed.isEdit = true
		ed.accountID = existing.ID
		ed.platform = existing.Platform
		ed.baseURL = existing.BaseURL
		ed.label = existing.Label
		ed.enabled = existing.Enabled
		// 严禁把明文令牌回显到表单：编辑时 token 输入框始终留空，仅在用户重填时更新。
		ed.token = ""
	}
	ed.platformSig = ui.NewSignal(ed.platform)
	ed.baseURLSig = ui.NewSignal(ed.baseURL)
	ed.tokenSig = ui.NewSignal("")
	ed.labelSig = ui.NewSignal(ed.label)
	ed.platOpenSig = ui.NewSignal(false)
	ed.verifyingSig = ui.NewSignal(false)
	ed.errTextSig = ui.NewSignal("")

	st.editor = ed
	st.deleteTarget = nil
	st.errSig.Set("")
	st.bumpOverlay()
}

func (st *accountsViewState) resetOverlays() {
	st.wipeEditorSecret()
	st.editor = nil
	st.deleteTarget = nil
	st.bumpOverlay()
}

func (st *accountsViewState) buildAccountOverlays(r ui.Reader[theme.Palette]) {
	ui.DynamicOn(func() *accountsEditorState {
		_ = st.overlayRev.Get()
		return st.editor
	}, func(ed *accountsEditorState) {
		if ed == nil {
			return
		}
		st.buildAccountEditorModal(r, ed)
	})

	ui.DynamicOn(func() string {
		_ = st.overlayRev.Get()
		if st.deleteTarget == nil {
			return ""
		}
		return st.deleteTarget.ID
	}, func(delID string) {
		if delID == "" || st.deleteTarget == nil {
			return
		}
		st.buildAccountDeleteConfirm(*st.deleteTarget)
	})

	overlay.PopoverHost(func() bool {
		_ = st.overlayRev.Get()
		if st.editor == nil || st.editor.platOpenSig == nil {
			return false
		}
		return st.editor.platOpenSig.Get()
	}, overlay.PopoverHostOptions{}, func() {
		if ed := st.editor; ed != nil {
			st.buildPlatformPickerPopover(ed)
		}
	})
}

func (st *accountsViewState) buildAccountEditorModal(r ui.Reader[theme.Palette], ed *accountsEditorState) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	verifyingFn := ed.verifyingSig.Get
	initM := acctLocNow()
	titleFn := func() string {
		if ed.isEdit {
			return locales.PrSettingsEditAccount()
		}
		return locales.PrSettingsAddAccount()
	}

	overlay.ModalDialog(overlay.ModalDialogSpec{
		BackdropKey: "pr-acct-ed-backdrop",
		DialogKey:   "pr-acct-ed-dialog",
		Label:       titleFn,
		Width:       520,
		EstHeight:   470,
		BlockClose:  verifyingFn,
		BlockEscape: func() bool { return ed.platOpenSig.Get() || verifyingFn() },
		OnClose:     st.resetOverlays,
		Body: func() {
			ui.Column().Key("pr-acct-ed-body").Style(s.Width(s.Fill), s.Padding(theme.Space20), s.Gap(theme.Space12)).Children(func() {
				// 弹窗标题栏
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
					ui.Text(titleFn).Style(
						s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold),
						s.TextColor(ink), s.Grow(1), s.MinWidth(0),
					)
					action.IconButton(action.IconSpec{
						Key:        "pr-acct-ed-close",
						Icon:       icons.Close,
						Label:      acctLocFn(locales.Messages.PrConfirmCancel),
						Size:       26,
						IconSize:   14,
						Disabled:   verifyingFn,
						ShrinkZero: true,
						OnClick:    st.resetOverlays,
					})
				})

				// 1. 平台选择（编辑态锁定平台，防止跨平台误操作）
				form.Field(form.FieldSpec{Key: "pr-ed-fld-plat", Label: initM.PrSettingsPlatform(), Required: true}, func() {
					form.Select(form.SelectSpec{
						Key:       "pr-ed-plat-sel",
						Label:     initM.PrSettingsPlatform(),
						Value:     func() string { return acctPlatformMetaFor(ed.platformSig.Get()).DisplayName },
						FillWidth: true,
						Open:      ed.platOpenSig.Get,
						Disabled:  ed.isEdit,
						Ref:       &ed.platAnchor,
						OnClick: func() {
							if ed.verifyingSig.Peek() {
								return
							}
							ed.platOpenSig.Set(!ed.platOpenSig.Peek())
						},
					})
				})

				// 2. 实例地址
				form.Field(form.FieldSpec{Key: "pr-ed-fld-url", Label: initM.PrSettingsBaseURL(), Required: true}, func() {
					form.TextField(form.TextFieldSpec{
						BoxKey:      "pr-ed-url-box",
						InputKey:    "pr-ed-url-in",
						Value:       ed.baseURLSig,
						Label:       acctLocFn(locales.Messages.PrSettingsBaseURL),
						Placeholder: func() string { return acctPlatformMetaFor(ed.platformSig.Get()).DefaultBaseURL },
						Ref:         &ed.urlEl,
						OnChange:    func(v string) { ed.baseURL = v },
					})
				})

				// 3. 个人访问令牌（密码掩码、零回显）
				form.Field(form.FieldSpec{
					Key:      "pr-ed-fld-tok",
					Label:    initM.PrSettingsToken(),
					Hint:     initM.PrSettingsTokenHint(),
					Required: !ed.isEdit,
				}, func() {
					acctBuildPasswordField(r, ed, verifyingFn)
				})

				// 4. 所需权限与前往创建令牌链接
				ui.Column().Key("pr-ed-scopes-box").Style(
					s.Width(s.Fill), s.Padding(theme.Space10, theme.Space12), s.Gap(theme.Space6), s.BorderWidth(1),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RSM), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
					}),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
						ui.Text(acctLocFn(locales.Messages.PrSettingsScopesLabel)).Style(
							s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium),
							s.TextColor(ink), s.Grow(1), s.MinWidth(0),
						)
						action.Button(action.ButtonSpec{
							Key:      "pr-ed-create-tok-link",
							Label:    acctLocFn(locales.Messages.PrSettingsCreateTokenLink),
							Icon:     icons.ExternalLink,
							Tone:     action.ToneGhost,
							Size:     action.SizeXS,
							Disabled: verifyingFn,
							OnClick:  func() { st.openTokenCreateURL(ed) },
						})
					})
					ui.Text(func() string {
						meta := acctPlatformMetaFor(ed.platformSig.Get())
						if strings.HasPrefix(strings.ToLower(locales.ActiveLocale()), "en") {
							return meta.ScopesEN
						}
						return meta.ScopesZH
					}).Style(s.FontSize(11.5), s.LineHeight(1.45), s.TextColor(inkMuted))
				})

				// 5. 账号标签（可选）+ 内联错误提示
				form.Field(form.FieldSpec{Key: "pr-ed-fld-lbl", Label: initM.PrSettingsLabel()}, func() {
					form.TextField(form.TextFieldSpec{
						BoxKey:      "pr-ed-lbl-box",
						InputKey:    "pr-ed-lbl-in",
						Value:       ed.labelSig,
						Label:       acctLocFn(locales.Messages.PrSettingsLabel),
						Placeholder: func() string { return acctPlatformMetaFor(ed.platformSig.Get()).DisplayName },
						Ref:         &ed.labelEl,
						OnChange:    func(v string) { ed.label = v },
					})
				})
				ui.DynamicOn(ed.errTextSig.Get, func(errText string) {
					if errText != "" {
						ui.Text(errText).Style(s.FontSize(theme.FontCaption), s.TextColor(danger))
					}
				})

				// 底部按钮：取消 + 验证并保存（主按钮居右下角最右侧）
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(theme.Space8), s.Padding(theme.Space4, 0, 0, 0)).Children(func() {
					action.Button(action.ButtonSpec{
						Key:      "pr-ed-cancel",
						Label:    acctLocFn(locales.Messages.PrConfirmCancel),
						Tone:     action.ToneSecondary,
						Size:     action.SizeXL,
						Disabled: verifyingFn,
						OnClick:  st.resetOverlays,
					})
					action.Button(action.ButtonSpec{
						Key: "pr-ed-save",
						Label: func() string {
							if verifyingFn() {
								return locales.PrSettingsVerifying()
							}
							return locales.PrSettingsVerifyAndSave()
						},
						Tone:     action.TonePrimary,
						Size:     action.SizeXL,
						Disabled: verifyingFn,
						OnClick:  func() { st.submitAccountEditor(ed) },
					})
				})
			})
		},
	})
}

func acctBuildPasswordField(r ui.Reader[theme.Palette], ed *accountsEditorState, verifyingFn func() bool) {
	box := ui.Row().Key("pr-ed-tok-box").Style(
		s.Width(s.Fill), s.Height(theme.HeightDefault), s.Padding(0, theme.Space8),
		s.Gap(theme.Space6), s.BorderWidth(1), s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RBtn), s.Background(cur.Input), s.BorderColor(cur.Line),
				s.Hover(s.BorderColor(cur.InkFaint)), s.FocusWithin(s.BorderColor(cur.Accent)),
				theme.HoverWithAttr(motion.FieldFocusSpec(), cur.Animating),
			)
		}),
	)
	box.Children(func() {
		tokIn := ui.TextInputBase(ed.tokenSig).
			Placeholder("ghp_... / glpat-... / ...").
			Password(true).
			OnChange(func() { ed.token = ed.tokenSig.Peek() })
		tokIn.Key("pr-ed-tok-in").
			Label(acctLocFn(locales.Messages.PrSettingsToken)).
			Disabled(verifyingFn).
			Ref(&ed.tokenEl).
			Style(
				s.Grow(1), s.MinWidth(0), s.FontSize(theme.FontControl),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.TextColor(cur.Ink), s.CaretColor(cur.Ink), s.PlaceholderColor(cur.InkFaint))
				}),
			).
			ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
	})
}

func (st *accountsViewState) buildPlatformPickerPopover(ed *accountsEditorState) {
	overlay.Popover(overlay.PopoverSpec{
		Key:       "pr-ed-plat-pop",
		Anchor:    ed.platAnchor,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignStart,
		Width:     240,
		Surface:   overlay.SurfaceMenu,
		Role:      ui.RoleMenu,
		Label:     acctLocFn(locales.Messages.PrSettingsPlatform),
		OnClose: func() {
			ed.platOpenSig.Set(false)
		},
		Body: func(_ ui.Element) {
			for _, plat := range acctAllPlatforms {
				pl := plat
				pm := acctPlatformMetaFor(pl)
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:              "pr-ed-plat-opt-" + pl,
					Title:            pm.DisplayName,
					Subtitle:         pm.DefaultBaseURL,
					Selected:         func() bool { return ed.platformSig.Get() == pl },
					ReserveCheckSlot: true,
					OnClick: func() {
						prevDefault := acctPlatformMetaFor(ed.platform).DefaultBaseURL
						ed.platform = pl
						ed.platformSig.Set(pl)
						curURL := strings.TrimSpace(ed.baseURLSig.Peek())
						if curURL == "" || curURL == prevDefault {
							ed.baseURL = pm.DefaultBaseURL
							ed.baseURLSig.Set(ed.baseURL)
						}
						ed.errTextSig.Set("")
						ed.platOpenSig.Set(false)
					},
				})
			}
		},
	})
}

func (st *accountsViewState) openTokenCreateURL(ed *accountsEditorState) {
	if st.disposed || st.view.Call == nil || st.view.Gesture == nil || ed == nil {
		return
	}
	baseURL := strings.TrimSpace(ed.baseURLSig.Peek())
	targetURL := acctTokenCreateURL(ed.platform, baseURL)
	tok, err := st.view.Gesture(acctGestureOpenExt, targetURL)
	if err != nil {
		ed.errTextSig.Set(acctFormatRPCErr(err, ed.token))
		return
	}
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return
	}
	req := struct {
		Platform     string `json:"platform"`
		BaseURL      string `json:"baseUrl,omitempty"`
		GestureToken string `json:"gestureToken"`
	}{
		Platform:     ed.platform,
		BaseURL:      baseURL,
		GestureToken: tok,
	}
	st.view.Call(acctRPCOpenTokenURL, acctMarshalArgs(req), func(_ json.RawMessage, callErr error) {
		if st.disposed || callErr == nil {
			return
		}
		if st.editor == ed {
			ed.errTextSig.Set(acctFormatRPCErr(callErr, ed.token))
		}
	})
}

func (st *accountsViewState) submitAccountEditor(ed *accountsEditorState) {
	if st.disposed || st.view.Call == nil || ed == nil || ed.verifyingSig.Peek() {
		return
	}
	baseURL := strings.TrimSpace(ed.baseURLSig.Peek())
	token := strings.TrimSpace(ed.tokenSig.Peek())
	label := strings.TrimSpace(ed.labelSig.Peek())
	ed.baseURL = baseURL
	ed.token = token
	ed.label = label

	req := struct {
		ID       string `json:"id,omitempty"`
		Platform string `json:"platform"`
		BaseURL  string `json:"baseUrl"`
		Label    string `json:"label"`
		Token    string `json:"token,omitempty"`
		Enabled  bool   `json:"enabled"`
	}{
		ID:       ed.accountID,
		Platform: ed.platform,
		BaseURL:  baseURL,
		Label:    label,
		Token:    token,
		Enabled:  ed.enabled,
	}

	ed.verifyingSig.Set(true)
	ed.errTextSig.Set("")
	ed.platOpenSig.Set(false)
	st.listGen++
	if ed.releaseVerify != nil {
		ed.releaseVerify()
	}
	releaseVerify := st.authorizeVerifyHost(baseURL)
	ed.releaseVerify = releaseVerify

	st.view.Call(acctRPCSave, acctMarshalArgs(req), func(raw json.RawMessage, err error) {
		releaseVerify()
		if ed.releaseVerify != nil {
			ed.releaseVerify = nil
		}
		if st.disposed {
			ed.clearSecretDraft()
			return
		}
		if err != nil {
			if st.editor == ed {
				// 验证或保存失败时仅重置忙碌态并展示脱敏错误，保留普通表单草稿供用户修正重试。
				ed.verifyingSig.Set(false)
				ed.errTextSig.Set(acctFormatRPCErr(err, token))
			}
			return
		}
		resp, decErr := acctDecodeJSON[acctListResp](raw)
		if decErr != nil {
			if st.editor == ed {
				ed.verifyingSig.Set(false)
				ed.errTextSig.Set(acctFormatRPCErr(decErr, token))
			}
			return
		}
		// 验证并保存成功后立即清空内存中的明文令牌草稿，绝不留存。
		ed.clearSecretDraft()
		if st.editor == ed {
			st.editor = nil
			st.bumpOverlay()
		}
		st.errSig.Set("")
		st.applyAccountsList(resp.Accounts)
	})
}

func (st *accountsViewState) buildAccountDeleteConfirm(acct acctAccountView) {
	curM := acctLocNow()
	overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
		BackdropKey:  "pr-acct-del-backdrop",
		DialogKey:    "pr-acct-del-dialog",
		Label:        curM.PrSettingsDeleteTitle(),
		Title:        curM.PrSettingsDeleteTitle(),
		Detail:       curM.PrSettingsDeleteDetail(acct.displayTitle()),
		CancelKey:    "pr-acct-del-cancel",
		CancelLabel:  acctLocFn(locales.Messages.PrConfirmCancel),
		ConfirmKey:   "pr-acct-del-ok",
		ConfirmLabel: curM.PrSettingsDeleteBtn(),
		ConfirmTone:  overlay.DialogToneDanger,
		OnCancel: func() {
			st.deleteTarget = nil
			st.bumpOverlay()
		},
		OnConfirm: func() {
			id := acct.ID
			st.deleteTarget = nil
			st.bumpOverlay()
			st.deleteAccount(id)
		},
	})
}
