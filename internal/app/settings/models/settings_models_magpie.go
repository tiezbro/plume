// settings_models_magpie.go 渲染 Magpie 网关双向编辑器：支持重命名、启停、修改 API 格式/BaseURL/APIKey、
// 测速、断开连接，以及可增删改/拉取刷新的模型列表（均原子写回 credentials.json）。
package models

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type magpieBadgeKey struct {
	errText   string
	connected bool
	count     int
}

func (a *view) buildMagpieManagedEditor(m locales.Messages) {
	st := &a.Settings.SettingsModels
	scrollSt := kit.EnsureScroll(&st.EditorScroll)
	winSize := ui.Current().Size()

	layout.NativeScroll("provider-editor-magpie", scrollSt, layout.NativeScrollOptions{
		TopInset:    6,
		BottomInset: func() float32 { return 6 },
	}, func() {
		ui.Column().Style(
			s.Width(s.Fill), s.Gap(theme.Space16),
			s.Dynamic(func() s.Attr {
				_, detailW, _ := kit.SettingsModelsLayoutWidths(winSize.Get().Width)
				padX := theme.Space24
				if detailW < 560 {
					padX = theme.Space16
				}
				return s.Padding(theme.Space20, padX)
			}),
		).Children(func() {
			a.buildMagpieHeading(m)
			ui.DynamicOn(func() string {
				_ = a.Signals.Watch(kit.DomainSettings)
				return st.SaveError
			}, func(saveErr string) {
				if saveErr != "" {
					feedback.Banner(feedback.BannerSpec{
						Key:    "magpie-save-error",
						Tone:   feedback.BannerDanger,
						Icon:   icons.CircleAlert,
						Detail: func() string { return saveErr },
					})
				}
			})
			feedback.Banner(feedback.BannerSpec{
				Key:  "magpie-managed-banner",
				Tone: feedback.BannerInfo,
				Icon: icons.Info,
				Detail: func() string {
					return "已接入 Magpie 网关：编辑名称、连接、密钥与模型列表将直接写回 magpie/credentials.json，不写入 settings.json 且不参与导入导出。"
				},
			})
			ui.DynamicOn(func() string {
				_ = a.Signals.Watch(kit.DomainSettings)
				return a.GatewayError
			}, func(gwErr string) {
				if gwErr != "" {
					feedback.Banner(feedback.BannerSpec{
						Key:    "magpie-managed-error",
						Tone:   feedback.BannerDanger,
						Icon:   icons.TriangleAlert,
						Title:  func() string { return m.SettingsModelsConfigError() },
						Detail: func() string { return gwErr },
					})
				}
			})

			if a.Gateway.Connected {
				a.buildMagpieConnectionCard(m)
			}

			ui.DynamicOn(func() uint64 {
				_ = a.Signals.Watch(kit.DomainSettings)
				return a.providerModelsSectionSignature(setproviders.MagpieVirtualProviderID)
			}, func(uint64) {
				prov := setproviders.FindDisplayProvider(a.App, setproviders.MagpieVirtualProviderID)
				if prov == nil {
					return
				}
				a.buildMagpieModelsSection(*prov, m)
			})
		})
	})
}

func (a *view) buildMagpieHeading(m locales.Messages) {
	controlCursor := theme.ControlCursor()

	st := &a.Settings.SettingsModels
	provID := setproviders.MagpieVirtualProviderID
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	enabledSig := ui.NewSignal(a.Gateway.IsEnabled())
	firstSync := true
	ui.Watch(func() uint64 { return a.Signals.Watch(kit.DomainSettings) }, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		if en := a.Gateway.IsEnabled(); enabledSig.Peek() != en {
			enabledSig.Set(en)
		}
	})
	renamingMemo := ui.NewMemo(func() bool {
		_ = a.Signals.Watch(kit.DomainSettings)
		return st.Renaming && a.Gateway.Connected
	})
	curName := func() string {
		if cur := setproviders.FindDisplayProvider(a.App, provID); cur != nil {
			return cur.Name
		}
		return ""
	}

	ui.Row().Key("magpie-heading").Style(
		s.Width(s.Fill), s.Wrap(true), s.GapX(theme.Space12), s.GapY(theme.Space8), s.Align(s.Center),
	).Children(func() {
		ui.DynamicOn(func() providerAvatarKey {
			_ = a.Signals.Watch(kit.DomainSettings)
			if cur := setproviders.FindDisplayProvider(a.App, provID); cur != nil {
				return providerAvatarKey{name: cur.Name, enabled: cur.Enabled}
			}
			return providerAvatarKey{}
		}, func(ak providerAvatarKey) {
			buildProviderAvatar(ak.name, 36, !ak.enabled)
		})
		ui.Column().Style(s.Grow(1), s.Basis(160), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Gap(theme.Space2)).Children(func() {
			if a.Gateway.Connected {
				ui.Show(renamingMemo, func() {
					nameSig := ui.NewSignal(st.DraftName)
					commit := func() {
						st.Renaming = false
						next := strings.TrimSpace(nameSig.Peek())
						st.DraftName = next
						if prev := curName(); next != "" && next != prev {
							a.updateMagpieGateway(func(gw *magpie.Gateway) { gw.Name = next })
						} else {
							st.DraftName = prev
							a.Signals.Notify(kit.DomainSettings)
						}
					}
					ti := ui.TextInputBase(nameSig).
						OnChange(func() { st.DraftName = nameSig.Peek() }).
						OnSubmit(commit).
						OnTextKey(func(k ui.TextKey) bool {
							if k.Mods == 0 && k.Key == ui.KeyEscape {
								st.Renaming = false
								st.DraftName = curName()
								a.Signals.Notify(kit.DomainSettings)
								return true
							}
							return false
						})
					ti.Key("magpie-rename-input").
						Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(theme.Space2, 0), s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink)).
						Label(m.ProviderRename()).Ref(&st.RenameH).AutoFocus()
				}, func() {
					ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center)).Children(func() {
						nameBtn := ui.ButtonBase().Key("magpie-name-btn").Style(
							s.Padding(2, 6, 2, 0), s.Shrink(1), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Overflow(s.Clip),
							s.Justify(s.Start), s.Cursor(controlCursor), s.Background(s.Transparent),
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								return s.Of(s.Radius(cur.RSM), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
							}),
						).Label(m.ProviderRename()).Tooltip(m.ProviderRename())
						nameBtn.Children(func() {
							ui.Text(func() string {
								_ = a.Signals.Watch(kit.DomainSettings)
								return curName()
							}).Style(
								s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
							)
						})
						nameBtn.OnClick(func() {
							st.DraftName = curName()
							st.Renaming = true
							a.Signals.Notify(kit.DomainSettings)
						})
					})
				})
			} else {
				ui.Text(func() string {
					_ = a.Signals.Watch(kit.DomainSettings)
					return curName()
				}).Style(s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold), s.TextColor(ink))
			}
			ui.Text(func() string {
				_ = a.Signals.Watch(kit.DomainSettings)
				if cur := setproviders.FindDisplayProvider(a.App, provID); cur != nil {
					return m.ProviderSummary(llm.APIFormatLabel(cur.API), len(cur.Models))
				}
				return ""
			}).Style(s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.SingleLine(true))
		})

		if a.Gateway.Connected {
			kit.SettingsSwitch("magpie-enable", m.ProviderEnable(), enabledSig, func(on bool) {
				setproviders.ToggleMagpieEnabled(a.App, a.host.Providers, on)
			})
			action.IconButton(action.IconSpec{
				Key:      "magpie-rename-icon",
				Icon:     icons.Pencil,
				Label:    func() string { return m.ProviderRename() },
				Size:     theme.HeightMD,
				IconSize: 14,
				Tone:     action.IconToneGhost,
				OnClick: func() {
					st.DraftName = curName()
					st.Renaming = true
					a.Signals.Notify(kit.DomainSettings)
				},
			})
		}
		ui.DynamicOn(func() magpieBadgeKey {
			_ = a.Signals.Watch(kit.DomainSettings)
			return magpieBadgeKey{errText: a.GatewayError, connected: a.Gateway.Connected, count: len(a.Gateway.Models)}
		}, func(bk magpieBadgeKey) {
			badgeText, tone := m.SettingsModelsDisconnected(), display.BadgeNeutral
			if bk.errText != "" {
				badgeText, tone = m.SettingsModelsConfigError(), display.BadgeDanger
			} else if bk.connected {
				badgeText, tone = m.SettingsModelsConnected(bk.count), display.BadgeSuccess
			}
			display.Badge(display.BadgeSpec{
				Text:     func() string { return badgeText },
				Tone:     tone,
				Dot:      true,
				Outlined: true,
				FontSize: theme.FontCaption,
			})
		})
	})
}
