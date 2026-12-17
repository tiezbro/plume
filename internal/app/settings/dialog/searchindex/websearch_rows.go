// websearch_rows.go 渲染网页搜索源单选行与内联渐进展开的 Vault 密钥编辑抽屉。
package searchindex

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/core/agent/runtime/websearch"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

const keySavedFeedbackDuration = 2 * time.Second

type providerRowState struct {
	selected   bool
	autoActive bool
	hasKey     bool
	expanded   bool
	showSaved  bool
}

func buildProviderRow(
	st *WebSearchState,
	host WebSearchHost,
	spec providerMeta,
	topDivider bool,
	reducedFn func() bool,
	ic Icons,
) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	name := spec.displayName()
	rowHovered := ui.NewSignal(false)

	rowState := ui.NewMemo(func() providerRowState {
		_ = st.rev.Get()
		routing := resolveWebSearchRouting(st.View)
		hasKey := spec.NeedsKey && st.View.Keys[spec.KeyID]
		expanded := spec.NeedsKey && st.expandedSig.Get() == spec.KeyID
		showSaved := spec.NeedsKey && hasKey && st.savedKeySig.Get() == spec.KeyID
		return providerRowState{
			selected:   st.View.Provider == spec.ID,
			autoActive: routing.isAuto && !routing.isAmbiguous && routing.effectiveID == spec.ID,
			hasKey:     hasKey,
			expanded:   expanded,
			showSaved:  showSaved,
		}
	})

	itemAttrs := []s.Attr{s.Width(s.Fill)}
	if topDivider {
		lineSoft := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })
		itemAttrs = append(itemAttrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(lineSoft))
	}

	ui.Column().Key("websearch-item-" + spec.ID).Style(itemAttrs...).Children(func() {
		row := ui.Row().Key("websearch-row-"+spec.ID).Style(
			s.Width(s.Fill), s.Wrap(true), s.Padding(theme.Space12, theme.Space16),
			s.GapX(theme.Space12), s.GapY(theme.Space8), s.Align(s.Center),
			s.Dynamic(func() s.Attr {
				cur := r.Get()
				sel, hov := rowState.Get().selected, rowHovered.Get()
				bg := s.Transparent
				switch {
				case sel && hov:
					bg = cur.AccentDim.Alpha(theme.Lerp(0.24, 0.30, cur.DarkMix))
				case sel:
					bg = cur.AccentDim.Alpha(theme.Lerp(0.14, 0.20, cur.DarkMix))
				case hov:
					bg = cur.CardHover.Alpha(theme.Lerp(0.60, 0.48, cur.DarkMix))
				}
				return s.Of(s.Background(bg), theme.HoverAttr(cur.Animating))
			}),
		).OnHover(func(in bool) { rowHovered.Set(in) })

		row.Children(func() {
			// 因为 name 可能携带 MyGo i18n.Say 印记，须直接以 string 传给 .Label(...) 保留语言热切换。
			selectBtn := primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:   "websearch-select-" + spec.ID,
				Tone:  primitive.ToneBare,
				Align: s.Center,
				ExtraStyle: []s.Attr{
					s.Grow(1), s.Basis(220), s.MinWidth(0), s.MaxWidth(s.Percent(100)),
				},
				OnClick: func() {
					prev := st.View.Provider
					if err := ToggleSearchProvider(st, host, spec.ID); err != nil {
						return
					}
					if st.View.Provider == spec.ID && spec.NeedsKey && !st.View.Keys[spec.KeyID] {
						st.setExpanded(spec.KeyID)
						st.setFocus("key-" + string(spec.KeyID))
					} else if prev == spec.ID && st.View.Provider == "" && spec.NeedsKey && st.ExpandedKey == spec.KeyID && strings.TrimSpace(st.DraftKeys[spec.KeyID]) == "" {
						st.setExpanded("")
						st.setFocus("")
					}
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12)).Children(func() {
						type radioKey struct{ selected, autoActive bool }
						ui.DynamicOn(func() radioKey {
							rs := rowState.Get()
							return radioKey{selected: rs.selected, autoActive: rs.autoActive}
						}, func(rk radioKey) {
							buildRadioCircle(rk.selected, rk.autoActive, rowHovered, ic)
						})
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.GapX(theme.Space8), s.GapY(2), s.Wrap(true)).Children(func() {
								ui.Text(name).Style(s.FontSize(theme.FontBody), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(ink))
								ui.Text(spec.costText).Style(s.FontSize(theme.FontLabel), s.TextColor(inkFaint))
							})
							ui.Text(spec.descText).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted))
						})
					})
				},
			})
			selectBtn.Label(name)

			if spec.NeedsKey {
				ui.DynamicOn(rowState.Get, func(rs providerRowState) {
					buildKeyRowActions(st, spec, name, rs, ic)
				})
			} else if spec.KeylessMode == websearch.KeylessDefault {
				ui.Show(func() bool { return rowState.Get().autoActive }, func() {
					ui.Text(locales.SidxKeylessAutoHint).Style(s.FontSize(theme.FontLabel), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true))
				})
			}
		})

		if spec.NeedsKey {
			expandedMemo := ui.NewMemo(func() bool { return st.expandedSig.Get() == spec.KeyID })
			display.CollapseDynamic("websearch-key-collapse-"+spec.ID, expandedMemo, reducedFn, func() {
				buildKeyDrawer(st, host, spec, name, ic)
			})
		}
	})
}

func buildKeyDrawer(st *WebSearchState, host WebSearchHost, spec providerMeta, name string, ic Icons) {
	c := ui.Current()
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	keyID := spec.KeyID
	focusVal := "key-" + string(keyID)
	handle := st.KeyHandles[keyID]
	draftSig := st.draftSigs[keyID]
	showPlainSig := st.showPlainSigs[keyID]
	hasKeyMemo := ui.NewMemo(func() bool {
		_ = st.rev.Get()
		return st.View.Keys[keyID]
	})

	winSize := c.Size()
	narrow := func() bool {
		w := winSize.Get().Width
		return w > 0 && w < 560
	}

	saveKey := func() {
		st.DraftKeys[keyID] = draftSig.Peek()
		if err := SaveProviderKey(st, host, keyID); err == nil {
			st.markKeySaved(c, keyID)
		}
	}

	inputFocused := ui.NewSignal(false)
	boxHovered := ui.NewSignal(false)

	ui.Column().Key("websearch-keybar-"+spec.ID).Style(
		s.Width(s.Fill),
		s.Padding(theme.Space12, theme.Space16, theme.Space12, 46),
		s.When(narrow, s.Padding(theme.Space12, theme.Space16, theme.Space12, theme.Space16)),
		s.Gap(theme.Space8), s.BorderWidth(1, 0, 0, 0),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Background(cur.Elevated.Alpha(theme.Lerp(0.36, 0.32, cur.DarkMix))), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			box := ui.Row().Key("websearch-keybox-"+spec.ID).Style(
				s.Grow(1), s.Basis(200), s.MinWidth(0), s.MaxWidth(s.Percent(100)),
				s.Height(theme.HeightDefault), s.Padding(0, theme.Space10), s.Gap(theme.Space6),
				s.Align(s.Center), s.BorderWidth(1),
				s.Dynamic(func() s.Attr {
					cur := r.Get()
					return s.Of(
						s.Radius(cur.RBtn), s.Background(cur.Input),
						s.BorderColor(fieldBorder(cur, inputFocused.Get(), boxHovered.Get())),
						theme.HoverWithAttr(motion.FieldFocusSpec(), cur.Animating),
					)
				}),
			).OnHover(func(in bool) { boxHovered.Set(in) })
			box.Children(func() {
				in := ui.TextInputBase(draftSig).
					Placeholder(func() string {
						if hasKeyMemo.Get() {
							return locales.SidxMaskedKeyPlaceholder()
						}
						return locales.SidxEmptyKeyPlaceholder()
					}).
					Password(func() bool { return !showPlainSig.Get() }).
					OnChange(func() {
						st.DraftKeys[keyID] = draftSig.Peek()
						if st.ActionError != "" {
							st.ActionError = ""
							st.bumpRev()
						}
					}).
					OnTextKey(func(k ui.TextKey) bool {
						if k.Mods == 0 && k.Key == ui.KeyEscape {
							st.setFocus("")
							return true
						}
						if k.Mods == 0 && k.Key == ui.KeyEnter {
							saveKey()
							return true
						}
						return false
					})
				in.Key("websearch-keyin-"+spec.ID).Ref(handle).FocusBind(st.focusSig, focusVal).
					OnFocus(func(on bool) { inputFocused.Set(on) }).Label(name+" API Key").
					Style(s.PlaceholderColor(inkFaint), s.Font("monospace"), s.FontSize(theme.FontSmall), s.TextColor(ink), s.Grow(1), s.MinWidth(0)).
					ContextMenu(func(menu *ui.Menu) { menu.EditItems() })

				ui.Show(func() bool { return draftSig.Get() != "" }, func() {
					ui.DynamicOn(showPlainSig.Get, func(plain bool) {
						eyeIcon, eyeLabel := ic.Eye, locales.SidxShowKeyLabel(name)
						if plain {
							eyeIcon, eyeLabel = ic.EyeOff, locales.SidxHideKeyLabel(name)
						}
						action.IconButton(action.IconSpec{
							Key:      "websearch-eye-" + spec.ID,
							Icon:     eyeIcon,
							Label:    func() string { return eyeLabel },
							Size:     22,
							IconSize: 13,
							Tone:     action.IconToneActiveAccent,
							Active:   func() bool { return plain },
							OnClick:  func() { st.setShowPlain(keyID, !plain) },
						})
					})
				})
			})

			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true)).Children(func() {
				ui.DynamicOn(func() bool { return strings.TrimSpace(draftSig.Get()) == "" }, func(disabled bool) {
					action.Button(action.ButtonSpec{
						Key:      "websearch-save-" + spec.ID,
						Label:    locales.SidxSaveKeyAction,
						Tone:     action.TonePrimary,
						Size:     action.SizeLG,
						Disabled: func() bool { return disabled },
						OnClick:  saveKey,
					}).Label(locales.SidxSaveKeyNamed(name))
				})

				ui.Show(hasKeyMemo, func() {
					action.Button(action.ButtonSpec{
						Key:     "websearch-clear-" + spec.ID,
						Label:   locales.SidxClearKeyAction,
						Tone:    action.ToneDangerOutline,
						Size:    action.SizeLG,
						OnClick: func() { st.setConfirmClear(keyID) },
					}).Label(locales.SidxClearKeyNamed(name))
				})
			})
		})

		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.GapX(theme.Space8), s.GapY(theme.Space4)).Children(func() {
			ui.Row().Style(s.Grow(1), s.Basis(180), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
				ui.Icon(ic.Lock).Style(s.Width(12), s.Height(12), s.TextColor(inkFaint), s.NoShrink(true))
				ui.Text(func() string {
					if hasKeyMemo.Get() {
						return locales.SidxVaultSavedHint()
					}
					return locales.SidxVaultHint()
				}).Style(s.FontSize(theme.FontLabel), s.TextColor(inkFaint), s.Grow(1), s.MinWidth(0))
			})
			if signup := websearch.SignupURLs[keyID]; signup != "" && host.OnOpenURL != nil {
				action.Button(action.ButtonSpec{
					Key:     "websearch-signup-" + spec.ID,
					Label:   locales.SidxGetKeyAction,
					Icon:    ic.ExternalLink,
					Tone:    action.ToneGhost,
					Size:    action.SizeXS,
					OnClick: func() { host.OnOpenURL(signup) },
				})
			}
		})
	})
}
