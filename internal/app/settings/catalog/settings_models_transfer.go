// settings_models_transfer.go 渲染导入供应商预览弹窗（对齐 Electron ProviderImportModal）：逐行标明新增/覆盖与密钥去向，勾选后才写。
package catalog

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/llm/transfer"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildProviderImportDialog(m locales.Messages) {
	ui.DynamicOn(func() *state.ProviderImportModalState {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return a.app.Settings.SettingsModels.ImportModal
	}, func(d *state.ProviderImportModalState) {
		if d == nil {
			return
		}
		a.buildProviderImportDialogBody(d, m)
	})
}

func (a *view) buildProviderImportDialogBody(d *state.ProviderImportModalState, m locales.Messages) {
	closeModal := func() {
		a.app.Settings.SettingsModels.ImportModal = nil
		a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
	}
	selRev := ui.NewSignal(uint64(0))
	bump := func() { selRev.Set(selRev.Peek() + 1) }
	scrollSt := kit.EnsureScroll(&d.Scroll)
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	computePlan := func() (chosen []llm.ProviderConfig, adds, replaces int, allSelected bool) {
		for _, entry := range d.Preview.Entries {
			if !d.Selected[entry.Provider.ID] {
				continue
			}
			chosen = append(chosen, entry.Provider)
			if entry.Action == "replace" {
				replaces++
			} else {
				adds++
			}
		}
		return chosen, adds, replaces, len(chosen) == len(d.Preview.Entries)
	}

	overlay.ModalDialog(overlay.ModalDialogSpec{
		DialogKey: "provider-import-dialog",
		Label:     func() string { return m.ProviderTransferImportTitle() },
		Width:     560,
		EstHeight: 460,
		OnClose:   closeModal,
		Body: func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space20), s.Gap(theme.Space12)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
					ui.Text(m.ProviderTransferImportTitle()).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
					display.Badge(display.BadgeSpec{
						Text:     func() string { return fmt.Sprintf("%d", len(d.Preview.Entries)) },
						Tone:     display.BadgeNeutral,
						FontSize: theme.FontMicro,
					})
				})

				ui.DynamicOn(func() bool {
					_ = selRev.Get()
					_, _, _, allSelected := computePlan()
					return allSelected
				}, func(allSelected bool) {
					selectLabel, selectIcon := m.SettingsArchivedSelectAll(), icons.Square
					if allSelected {
						selectLabel, selectIcon = m.SettingsArchivedDeselectAll(), icons.CheckSquare
					}
					ui.Row().Style(s.Width(s.Fill)).Children(func() {
						action.Button(action.ButtonSpec{
							Key:   "pimp-select-all",
							Label: func() string { return selectLabel },
							Icon:  selectIcon,
							Tone:  action.ToneGhost,
							Size:  action.SizeSM,
							OnClick: func() {
								if d.Selected == nil {
									d.Selected = map[string]bool{}
								}
								for _, entry := range d.Preview.Entries {
									if allSelected {
										delete(d.Selected, entry.Provider.ID)
									} else {
										d.Selected[entry.Provider.ID] = true
									}
								}
								bump()
							},
						})
					})
				})

				layout.NativeScroll("provider-import-scroll", scrollSt, layout.NativeScrollOptions{
					MaxHeight:   300,
					TopInset:    4,
					BottomInset: func() float32 { return 4 },
				}, func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
						for _, entry := range d.Preview.Entries {
							buildProviderImportRow(entry, d, selRev, bump, m)
						}
					})
				})
				if d.Preview.Dropped > 0 {
					ui.Text(m.ProviderTransferDropped(d.Preview.Dropped)).Style(s.FontSize(theme.FontLabel), s.TextColor(inkFaint))
				}

				ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
					// 上面选择的后果，放在按下去之前会看的地方。
					ui.Text(func() string {
						_ = selRev.Get()
						_, adds, replaces, _ := computePlan()
						return m.ProviderTransferImportPlan(adds, replaces)
					}).Style(
						s.FontSize(theme.FontCaption), s.FontFeatures("tnum"),
						s.TextColor(inkMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
					)
					overlay.DialogActionButton("pimp-cancel", m.CommonCancel(), overlay.DialogToneSecondary, false, closeModal)
					ui.DynamicOn(func() int {
						_ = selRev.Get()
						chosen, _, _, _ := computePlan()
						return len(chosen)
					}, func(chosenCount int) {
						overlay.DialogActionButton("pimp-ok", m.ProviderTransferImportSelected(chosenCount), overlay.DialogTonePrimary, chosenCount == 0, func() {
							chosen, _, _, _ := computePlan()
							setproviders.ConfirmProviderImport(a.app, a.host.Providers, chosen)
						})
					})
				})
			})
		},
	})
}

func buildProviderImportRow(entry transfer.ProviderImportEntry, d *state.ProviderImportModalState, selRev *ui.Signal[uint64], onToggle func(), m locales.Messages) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	warning := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Warning })
	id := entry.Provider.ID
	isChecked := ui.NewMemo(func() bool {
		_ = selRev.Get()
		return d.Selected[id]
	})
	action.RowSurface(primitive.ClickableBoxSpec{
		Key:      "pimp-row-" + id,
		Label:    func() string { return entry.Provider.Name },
		Tone:     primitive.ToneBare,
		Radius:   primitive.RadiusBtn,
		Padding:  s.Padding(theme.Space10),
		Gap:      theme.Space10,
		Selected: isChecked.Get,
		ExtraStyle: []s.Attr{
			s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				bg, border, hoverBg := cur.Card, cur.Line, cur.CardHover.Alpha(0.4)
				if isChecked.Get() {
					bg, border, hoverBg = cur.Accent.Alpha(0.04), cur.Accent.Alpha(0.4), cur.Accent.Alpha(0.04)
				}
				return s.Of(s.Background(bg), s.BorderColor(border), s.Hover(s.Background(hoverBg)), theme.HoverAttr(cur.Animating))
			}),
		},
		OnClick: func() {
			if d.Selected == nil {
				d.Selected = map[string]bool{}
			}
			if d.Selected[id] {
				delete(d.Selected, id)
			} else {
				d.Selected[id] = true
			}
			if onToggle != nil {
				onToggle()
			}
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Show(isChecked, func() {
				ui.Icon(icons.CheckSquare).Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })))
			}, func() {
				ui.Icon(icons.Square).Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(inkFaint))
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
					ui.Text(entry.Provider.Name).Style(s.FontSize(theme.FontControl), s.TextColor(ink), s.SingleLine(true), s.MinWidth(0))
					badgeTxt, badgeTone := m.ProviderTransferBadgeAdd(), display.BadgeNeutral
					if entry.Action == "replace" {
						badgeTxt, badgeTone = m.ProviderTransferBadgeReplace(), display.BadgeInfo
					}
					display.Badge(display.BadgeSpec{
						Text:     func() string { return badgeTxt },
						Tone:     badgeTone,
						FontSize: theme.FontMicro,
					})
				})
				ui.Text(entry.Provider.BaseURL).Style(s.Font("monospace"), s.FontSize(theme.FontLabel), s.TextColor(inkFaint), s.SingleLine(true), s.MinWidth(0))
				if entry.KeepsLocalKey && entry.HostChanged {
					ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space4), s.Align(s.Center)).Children(func() {
						ui.Icon(icons.TriangleAlert).Style(s.Width(12), s.Height(12), s.TextColor(warning), s.NoShrink(true))
						ui.Text(m.ProviderTransferKeyKeptHostChanged()).Style(
							s.FontSize(theme.FontCaption), s.TextColor(warning), s.MaxLines(2), s.Grow(1), s.MinWidth(0),
						)
					})
				}
			})
			ui.Box().Style(s.Padding(theme.Space2, theme.Space6), s.NoShrink(true), theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RXS), s.Background(cur.Shell))
			})).Children(func() {
				ui.Text(m.ProviderTransferModelCount(entry.ModelCount)).Style(
					s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true),
				)
			})
			// 三种状态，因为「文件里没有 key」有两种意思：沿用本机的，或导入后要自己填。
			keyTip := m.ProviderTransferKeyMissing()
			keyColFn := func(cur theme.Palette) s.Color { return cur.Danger }
			switch {
			case entry.HasAPIKey:
				keyTip = m.ProviderTransferKeyIncluded()
				keyColFn = func(cur theme.Palette) s.Color { return cur.Ok }
			case entry.KeepsLocalKey:
				keyTip = m.ProviderTransferKeyKept()
				keyColFn = func(cur theme.Palette) s.Color { return cur.InkFaint }
				if entry.HostChanged {
					keyTip = m.ProviderTransferKeyKeptHostChanged()
					keyColFn = func(cur theme.Palette) s.Color { return cur.Warning }
				}
			}
			ui.Box().Style(s.NoShrink(true)).Label(keyTip).Tooltip(keyTip).Children(func() {
				ui.Icon(icons.Lock).Style(s.Width(14), s.Height(14), s.TextColor(theme.ColorOf(r, keyColFn)))
			})
		},
	})
}
