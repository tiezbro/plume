// settings_models_fetch.go 渲染拉取模型弹窗（对齐 Electron FetchModelsModal/FetchModelsRows）：端点列出的模型与已配置的并排，可加可删可手动输入。
package catalog

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildFetchModelsDialog(m locales.Messages) {
	ui.DynamicOn(func() *state.FetchModelsModalState {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return a.app.Settings.SettingsModels.FetchModal
	}, func(d *state.FetchModelsModalState) {
		if d == nil {
			return
		}
		prov := setproviders.FindDisplayProvider(a.app, d.ProviderID)
		if prov == nil {
			return
		}
		a.buildFetchModelsDialogBody(d, prov.BaseURL, m)
	})
}

func (a *view) buildFetchModelsDialogBody(d *state.FetchModelsModalState, baseURL string, m locales.Messages) {
	closeModal := func() {
		a.app.Settings.SettingsModels.FetchModal = nil
		a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
	}
	searchSig := ui.NewSignal(d.Search)
	listRev := ui.NewSignal(uint64(0))
	bump := func() { listRev.Set(listRev.Peek() + 1) }

	setChecked := func(ids []string, checked bool) {
		if d.Unchecked == nil {
			d.Unchecked = map[string]bool{}
		}
		for _, id := range ids {
			if checked {
				delete(d.Unchecked, id)
			} else {
				d.Unchecked[id] = true
			}
		}
		bump()
	}

	computeRows := func() FetchSyncRows {
		var configured []llm.ProviderModel
		if cur := setproviders.FindDisplayProvider(a.app, d.ProviderID); cur != nil {
			configured = cur.Models
		}
		return BuildFetchSyncRows(d.Listed, configured, d.Custom)
	}

	addTyped := func() {
		rows := computeRows()
		query := searchSig.Peek()
		if !IsNewFetchModelName(query, rows) {
			return
		}
		trimmed := strings.TrimSpace(query)
		d.Custom = append(d.Custom, trimmed)
		// 取消勾选后又敲了一遍：要的是加进来，所以它勾着出现。
		setChecked([]string{trimmed}, true)
		d.Search = ""
		searchSig.Set("")
	}

	listedCount := len(cleanModelIDs(d.Listed))
	scrollSt := kit.EnsureScroll(&d.Scroll)
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	overlay.ModalDialog(overlay.ModalDialogSpec{
		DialogKey: "fetch-models-dialog",
		Label:     func() string { return m.FetchModelsTitle() },
		Width:     540,
		EstHeight: 520,
		OnClose:   closeModal,
		Body: func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space20), s.Gap(theme.Space12)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
					ui.Text(m.FetchModelsTitle()).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
					display.Badge(display.BadgeSpec{
						Text:     func() string { return m.FetchModelsTotalCount(listedCount) },
						Tone:     display.BadgeNeutral,
						FontSize: theme.FontMicro,
					})
				})

				form.TextField(form.TextFieldSpec{
					BoxKey:      "fetch-models-search-box",
					InputKey:    "fetch-models-search-in",
					ClearKey:    "fetch-models-search-clear",
					Value:       searchSig,
					Label:       func() string { return m.FetchModelsSearch() },
					Placeholder: func() string { return m.FetchModelsSearch() },
					ClearLabel:  func() string { return m.ModelMenuClearSearch() },
					PrefixIcon:  icons.Search,
					Clearable:   true,
					AutoFocus:   true,
					Height:      theme.HeightForm,
					FontSize:    theme.FontControl,
					Ref:         &d.SearchH,
					OnChange: func(v string) {
						d.Search = v
					},
					OnClear: func() {
						d.Search = ""
					},
					OnTextKey: func(k ui.TextKey) bool {
						if k.Mods == 0 && k.Key == ui.KeyEnter {
							addTyped()
							return true
						}
						// Esc 先清空搜索，空了再关弹窗：焦点一打开就在这个框里，输入框拦下的按键弹窗听不到。
						if k.Mods == 0 && k.Key == ui.KeyEscape {
							if searchSig.Peek() != "" {
								k.SetText("")
								d.Search = ""
								searchSig.Set("")
							} else {
								closeModal()
							}
							return true
						}
						return false
					},
				})

				ui.Column().Style(
					s.Width(s.Fill), s.Height(300), s.BorderWidth(1), s.Overflow(s.Clip),
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
					}),
				).Children(func() {
					layout.NativeScroll("fetch-models-scroll", scrollSt, layout.NativeScrollOptions{
						TopInset:    4,
						BottomInset: func() float32 { return 4 },
					}, func() {
						type fetchListKey struct {
							query   string
							rowsSig uint64
						}
						ui.DynamicOn(func() fetchListKey {
							_ = listRev.Get()
							_ = a.app.Signals.Watch(kit.DomainSettings)
							return fetchListKey{
								query:   searchSig.Get(),
								rowsSig: fetchSyncRowsSignature(computeRows(), d.Unchecked),
							}
						}, func(k fetchListKey) {
							query := k.query
							rows := computeRows()
							var shownCfg, shownAvail []FetchSyncRow
							for _, row := range rows.Configured {
								if FetchRowMatches(row, query) {
									shownCfg = append(shownCfg, row)
								}
							}
							for _, row := range rows.Available {
								if FetchRowMatches(row, query) {
									shownAvail = append(shownAvail, row)
								}
							}
							canAdd := IsNewFetchModelName(query, rows)
							trimmedQuery := strings.TrimSpace(query)

							ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space8), s.Gap(theme.Space6)).Children(func() {
								if canAdd {
									buildFetchAddRow(trimmedQuery, addTyped, m)
								}
								if len(shownCfg) > 0 {
									buildFetchGroup("cfg", m.FetchModelsAddedGroup(), shownCfg, baseURL, d.Unchecked, setChecked, m)
								}
								if len(shownAvail) > 0 {
									buildFetchGroup("avail", m.FetchModelsAvailableGroup(), shownAvail, baseURL, d.Unchecked, setChecked, m)
								}
								emptyText := ""
								switch {
								case trimmedQuery == "" && len(rows.Available) == 0 && listedCount == 0:
									emptyText = m.FetchModelsNoneListed()
								case trimmedQuery == "" && len(rows.Available) == 0:
									emptyText = m.FetchModelsNothingNew()
								case trimmedQuery != "" && !canAdd && len(shownCfg) == 0 && len(shownAvail) == 0:
									emptyText = m.FetchModelsNoMatch()
								}
								if emptyText != "" {
									ui.Text(emptyText).Style(
										s.FontSize(theme.FontCaption), s.LineHeight(1.5), s.TextColor(inkFaint),
										s.Padding(theme.Space12, theme.Space8),
									)
								}
							})
						})
					})
				})

				type fetchFooterKey struct {
					toAdd    int
					toRemove int
				}
				ui.DynamicOn(func() fetchFooterKey {
					_ = listRev.Get()
					_ = a.app.Signals.Watch(kit.DomainSettings)
					toAdd, toRemove := FetchChangeOf(computeRows(), d.Unchecked)
					return fetchFooterKey{toAdd: len(toAdd), toRemove: len(toRemove)}
				}, func(fk fetchFooterKey) {
					edits := fk.toAdd + fk.toRemove
					apply := func() {
						toAdd, toRemove := FetchChangeOf(computeRows(), d.Unchecked)
						setproviders.ApplyFetchedModels(a.app, a.host.Providers, d.ProviderID, toAdd, toRemove)
						closeModal()
					}

					ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
						ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
							if edits == 0 {
								ui.Text(m.FetchModelsNoChanges()).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true))
								return
							}
							if fk.toAdd > 0 {
								ui.Text(m.FetchModelsToAdd(fk.toAdd)).Style(
									s.FontSize(theme.FontCaption), s.FontFeatures("tnum"), s.TextColor(accent), s.SingleLine(true),
								)
							}
							if fk.toAdd > 0 && fk.toRemove > 0 {
								ui.Text("·").Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
							}
							if fk.toRemove > 0 {
								ui.Text(m.FetchModelsToRemove(fk.toRemove)).Style(
									s.FontSize(theme.FontCaption), s.FontFeatures("tnum"), s.TextColor(danger), s.SingleLine(true),
								)
							}
						})
						overlay.DialogActionButton("fetch-cancel", m.CommonCancel(), overlay.DialogToneSecondary, false, closeModal)
						applyLabel, applyTone := m.FetchModelsApply(), overlay.DialogTonePrimary
						switch {
						case edits == 0:
						case fk.toRemove == 0:
							applyLabel = m.FetchModelsApplyAdd(fk.toAdd)
						case fk.toAdd == 0:
							applyLabel, applyTone = m.FetchModelsApplyRemove(fk.toRemove), overlay.DialogToneDanger
						default:
							applyLabel = m.FetchModelsApplyBoth(edits)
						}
						overlay.DialogActionButton("fetch-apply", applyLabel, applyTone, edits == 0, apply)
					})
				})
			})
		},
	})
}

func fetchSyncRowsSignature(rows FetchSyncRows, unchecked map[string]bool) uint64 {
	h := uint64(14695981039346656037)
	mixRow := func(r FetchSyncRow) {
		h = kit.FnvMixString(h, r.ModelID)
		h = kit.FnvMixBool(h, r.Listed)
		h = kit.FnvMixBool(h, r.Custom)
		h = kit.FnvMixBool(h, unchecked[r.ModelID])
		if r.Existing != nil {
			h = kit.FnvMixString(h, r.Existing.Name)
			h = kit.FnvMixUint64(h, uint64(r.Existing.ContextWindow))
		}
	}
	h = kit.FnvMixUint64(h, uint64(len(rows.Configured)))
	for _, r := range rows.Configured {
		mixRow(r)
	}
	h = kit.FnvMixUint64(h, uint64(len(rows.Available)))
	for _, r := range rows.Available {
		mixRow(r)
	}
	return h
}
