// model_controls.go 实现对齐 Electron ui.ModelControls 的紧凑模型与思考档位触发控件及浮层菜单，供 SpawnCard 与 OfferCard 共用。
package spawnsession

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/modelpicker"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// buildCompactModelControls 渲染对齐 Electron ui.ModelControls（ModelTrigger + EffortTrigger）的模型与思考档位触发控件：
// 28px 高、厂商图标 + 正文字色模型名 + 14px 箭头，以及 Brain 15px 图标 + 思考档位名 + 14px 箭头。
func (p *Plugin) buildCompactModelControls(
	r ui.Reader[theme.Palette],
	_ locales.Messages,
	readTxt func() uiStrings,
	keyPrefix string,
	draft *cardDraftState,
	appReduced, preferTop bool,
) {
	controlCursor := theme.ControlCursor()

	draftRev := draft.ensureRev()
	resolveSelection := func(txt uiStrings) (shownModelID, modelName, shownEffort string, brand kit.ModelBrand, hasMdl bool, thinkOpts []kit.ThinkingOption) {
		defaultModel, defaultEffort := p.defaultModelAndEffort()
		shownModelID = draft.modelID
		if shownModelID == "" {
			shownModelID = defaultModel
		}
		var mdlInfo state.ComposerModel
		mdlInfo, hasMdl = p.resolveComposerModelInfo(shownModelID)
		thinkOpts = kit.ThinkingOptions
		if hasMdl {
			thinkOpts = kit.ThinkingOptionsForModel(mdlInfo.SupportsThinking, mdlInfo.ThinkingOptions)
		}
		shownEffort = draft.thinkingEffort
		if shownEffort == "" {
			shownEffort = defaultEffort
		}
		if effIdx := kit.ThinkingOptionIndex(llm.ThinkingEffort(shownEffort), thinkOpts); effIdx >= 0 && effIdx < len(thinkOpts) {
			shownEffort = string(thinkOpts[effIdx].Value)
		}
		modelName = p.modelDisplayName(shownModelID, txt)
		brand = kit.BrandOfModel(mdlInfo.ModelID, mdlInfo.Name)
		return
	}

	modelDisabledFn := func() bool {
		_ = draftRev.Get()
		return draft.starting || (p.app != nil && len(p.app.Models) == 0)
	}
	mdlOpenSig := draft.mp.OpenSignal()
	inkCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	mutedCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	mdlBtn := ui.ButtonBase().Key(keyPrefix+"-model-sel").Style(
		s.Height(28), s.Padding(0, 6, 0, 8),
		s.Align(s.Center), s.Shrink(1), s.MinWidth(0), s.Overflow(s.Clip),
		s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			attrs := []s.Attr{s.Radius(cur.RBtn)}
			if !modelDisabledFn() {
				attrs = append(attrs,
					s.Cursor(controlCursor()),
					s.Hover(s.Background(cur.CardHover)),
					s.Focused(s.Background(cur.CardHover)),
				)
				if mdlOpenSig.Get() {
					attrs = append(attrs, s.Background(cur.CardHover))
				}
			}
			return s.Of(attrs...)
		}),
		theme.HoverOf(r),
	).Label(func() string { return readTxt().cardModelLabel }).Tooltip(func() string {
		_ = draftRev.Get()
		_, name, _, _, _, _ := resolveSelection(readTxt())
		return name
	}).Disabled(modelDisabledFn).Ref(&draft.mp.Anchor)

	mdlBtn.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(4), s.MinWidth(0), s.Shrink(1)).Children(func() {
			ui.DynamicOn(func() kit.ModelBrand {
				_ = draftRev.Get()
				_, _, _, brand, hasMdl, _ := resolveSelection(ui.Untrack(readTxt))
				if !hasMdl {
					return ""
				}
				return brand
			}, func(brand kit.ModelBrand) {
				if brand != "" {
					kit.BuildModelBrandIcon(brand, 13)
				}
			})
			ui.Text(func() string {
				_ = draftRev.Get()
				_, modelName, _, _, _, _ := resolveSelection(readTxt())
				return modelName
			}).Style(
				s.FontSize(13.5), s.TextColor(inkCol),
				s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0),
			)
			ui.Icon(icons.ChevronDown).Style(s.Width(14), s.Height(14), s.TextColor(mutedCol), s.NoShrink(true))
		})
	})
	mdlBtn.OnClick(func() {
		if draft.starting || (p.app != nil && len(p.app.Models) == 0) {
			return
		}
		draft.effortPicker = false
		draft.mp.Toggle()
		draft.bump()
	})

	effDisabledFn := func() bool {
		_ = draftRev.Get()
		return draft.starting
	}
	effBtn := ui.ButtonBase().Key(keyPrefix+"-effort-sel").Style(
		s.Height(28), s.Padding(0, 6),
		s.Align(s.Center), s.NoShrink(true), s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			attrs := []s.Attr{s.Radius(cur.RBtn)}
			_ = draftRev.Get()
			if !effDisabledFn() {
				attrs = append(attrs,
					s.Cursor(controlCursor()),
					s.Hover(s.Background(cur.CardHover)),
					s.Focused(s.Background(cur.CardHover)),
				)
				if draft.effortPicker {
					attrs = append(attrs, s.Background(cur.CardHover))
				}
			}
			return s.Of(attrs...)
		}),
		theme.HoverOf(r),
	).Label(func() string { return readTxt().cardEffortLabel }).Tooltip(func() string {
		_ = draftRev.Get()
		txt := readTxt()
		_, _, eff, _, _, _ := resolveSelection(txt)
		return txt.cardEffortLabel + ": " + txt.effortLabel(eff)
	}).Disabled(effDisabledFn).Ref(&draft.effortAnchor)

	effBtn.Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
			ui.Icon(icons.Brain).Style(s.Width(15), s.Height(15), s.TextColor(inkCol), s.NoShrink(true))
			ui.Text(func() string {
				_ = draftRev.Get()
				txt := readTxt()
				_, _, eff, _, _, _ := resolveSelection(txt)
				return txt.effortLabel(eff)
			}).Style(s.FontSize(13.5), s.TextColor(inkCol), s.SingleLine(true))
			ui.Icon(icons.ChevronDown).Style(s.Width(14), s.Height(14), s.TextColor(mutedCol), s.NoShrink(true))
		})
	})
	effBtn.OnClick(func() {
		if draft.starting {
			return
		}
		draft.effortPicker = !draft.effortPicker
		draft.mp.Close()
		draft.bump()
	})

	popPlace, ovPlace := overlay.PlacementBottom, overlay.PlacementBottom
	if preferTop {
		popPlace, ovPlace = overlay.PlacementTop, overlay.PlacementTop
	}

	modelpicker.BuildPopover(&draft.mp, modelpicker.Spec{
		Key:           keyPrefix + "-model-pop",
		Label:         func() string { return readTxt().cardModelLabel },
		PlainRowLabel: true,
		SelectedID: func() string {
			_ = draftRev.Get()
			id, _, _, _, _, _ := resolveSelection(ui.Untrack(readTxt))
			return id
		},
		Options:   p.spawnModelPickerOptions,
		Placement: popPlace,
		Align:     overlay.AlignStart,
		Reduced:   appReduced,
		OnSelect: func(chosenID string) {
			draft.modelID = strings.TrimSpace(chosenID)
			draft.bump()
		},
	})

	overlay.PopoverHost(func() bool {
		_ = draftRev.Get()
		return draft.effortPicker
	}, overlay.PopoverHostOptions{}, func() {
		txt := ui.Untrack(readTxt)
		_, _, shownEffort, _, _, thinkOpts := resolveSelection(txt)
		overlay.Popover(overlay.PopoverSpec{
			Key:       keyPrefix + "-effort-pop",
			Anchor:    draft.effortAnchor,
			Placement: ovPlace,
			Width:     136,
			MaxHeight: 200,
			OnClose: func() {
				draft.effortPicker = false
				draft.bump()
			},
			Body: func(_ ui.Element) {
				for _, opt := range thinkOpts {
					eVal := string(opt.Value)
					overlay.MenuItem(overlay.MenuItemSpec{
						Key:              keyPrefix + "-e-" + eVal,
						Title:            txt.effortLabel(eVal),
						Selected:         func() bool { return strings.EqualFold(shownEffort, eVal) },
						ReserveCheckSlot: true,
						OnClick: func() {
							draft.thinkingEffort = eVal
							draft.effortPicker = false
							draft.bump()
						},
					})
				}
			},
		})
	})
}
