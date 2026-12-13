// settings_models_model_catalog.go 渲染模型编辑弹窗里的「从模型目录填入」（对齐 Electron ModelCatalog）：搜索目录或按 ID 自动建议，选中即填值。
package catalog

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/llm/catalog"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const catalogSearchLimit = 30

func (a *view) buildModelCatalogFill(
	d *state.ModelEditorModalState,
	trimmedID func() string,
	onFilled func(),
	m locales.Messages,
) {
	querySig := ui.NewSignal(d.CatalogQuery)
	scrollSt := kit.EnsureScroll(&d.CatalogScroll)
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })

	hasSearchResults := ui.NewMemo(func() bool {
		q := strings.TrimSpace(querySig.Get())
		return q != "" && len(catalog.SearchCatalog(q, catalogSearchLimit)) > 0
	})
	missingResults := ui.NewMemo(func() bool {
		q := strings.TrimSpace(querySig.Get())
		return q != "" && !hasSearchResults.Get()
	})

	ui.Column().Key("medit-catalog").Style(
		s.Width(s.Fill), s.Padding(theme.Space12, theme.Space16), s.Gap(theme.Space8), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.Line))
		}),
	).Children(func() {
		ui.Text(m.CatalogFill()).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(ink))
		ui.Text(m.CatalogFillDetail()).Style(s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(inkFaint))
		form.TextField(form.TextFieldSpec{
			BoxKey:      "medit-catalog-box",
			InputKey:    "medit-catalog-in",
			ClearKey:    "medit-catalog-clear",
			Value:       querySig,
			Label:       func() string { return m.CatalogSearch() },
			Placeholder: func() string { return m.CatalogSearchPlaceholder() },
			ClearLabel:  func() string { return m.ModelMenuClearSearch() },
			PrefixIcon:  icons.Search,
			Clearable:   true,
			Height:      theme.HeightForm,
			Ref:         &d.CatalogH,
			OnChange: func(v string) {
				d.CatalogQuery = v
			},
			OnClear: func() {
				d.CatalogQuery = ""
			},
		})
		ui.DynamicOn(func() string {
			if strings.TrimSpace(querySig.Get()) != "" {
				return ""
			}
			if trimmedID != nil {
				return strings.TrimSpace(trimmedID())
			}
			return strings.TrimSpace(d.ModelID)
		}, func(tid string) {
			if tid == "" {
				return
			}
			// 没搜索时，按模型 ID 和 Base URL 自动找到的那条作为建议，一下就能填。
			if entry, ok := catalog.CatalogModelFor(d.BaseURL, tid); ok {
				buildCatalogResultRow(d, querySig, entry, m.CatalogSuggested(), onFilled, m)
			}
		})
		ui.Show(missingResults, func() {
			ui.Text(m.CatalogMissing()).Style(s.FontSize(theme.FontLabel), s.TextColor(inkMuted), s.Padding(theme.Space4, 0))
		})
		ui.Show(hasSearchResults, func() {
			layout.NativeScroll("medit-catalog-scroll", scrollSt, layout.NativeScrollOptions{
				MaxHeight:   192,
				Label:       m.CatalogResults(),
				GuardNested: true,
				TopInset:    4,
				BottomInset: func() float32 { return 4 },
			}, func() {
				ui.DynamicOn(func() string {
					return strings.TrimSpace(querySig.Get())
				}, func(q string) {
					results := catalog.SearchCatalog(q, catalogSearchLimit)
					ui.Column().Style(s.Width(s.Fill)).Children(func() {
						for _, entry := range results {
							buildCatalogResultRow(d, querySig, entry, "", onFilled, m)
						}
					})
				})
			})
		})
	})
}

func buildCatalogResultRow(
	d *state.ModelEditorModalState,
	querySig *ui.Signal[string],
	entry catalog.CatalogEntry,
	prefix string,
	onFilled func(),
	m locales.Messages,
) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	price := m.CatalogNoPrice()
	if entry.Model.InputPrice != nil && entry.Model.OutputPrice != nil {
		price = m.CatalogPrice(strconv.FormatFloat(*entry.Model.InputPrice, 'f', -1, 64), strconv.FormatFloat(*entry.Model.OutputPrice, 'f', -1, 64))
	}
	detail := entry.ProviderID + " · " + kit.FormatWindow(entry.Model.ContextWindow) + " · " + price
	model := entry.Model
	action.RowSurface(primitive.ClickableBoxSpec{
		Key:     "medit-catalog-row-" + entry.ProviderID + "/" + entry.Model.ID,
		Label:   func() string { return prefix + entry.Model.ID + " " + detail },
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusBtn,
		Padding: s.Padding(theme.Space8),
		Gap:     theme.Space2,
		ExtraStyle: []s.Attr{
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Hover(s.Background(cur.Accent.Alpha(0.10))), theme.HoverAttr(cur.Animating))
			}),
		},
		OnClick: func() {
			// 只是填一次，之后怎么改都行；模型 ID 和显示名不动。
			filled := catalog.ApplyCatalogFill(llm.ProviderModel{}, model)
			d.ContextWindow = kit.FormatInt(filled.ContextWindow)
			d.MaxOutputTokens = kit.FormatInt(filled.MaxOutputTokens)
			d.SupportsThinking = filled.SupportsThinking
			d.ThinkingOptions = llm.DecodeThinkingOptions(filled.ThinkingOptions)
			d.SupportsImages = filled.SupportsImages
			d.SupportsTools = filled.SupportsTools
			if !d.ImageTouched {
				d.ImageOutput = llm.IsImageModelID(strings.TrimSpace(d.ModelID))
			}
			d.SetStoredPricing(filled.Pricing)
			d.CatalogQuery = ""
			querySig.Set("")
			if onFilled != nil {
				onFilled()
			}
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space2)).Children(func() {
				ui.Text(prefix+entry.Model.ID).Style(s.FontSize(theme.FontControl), s.TextColor(ink), s.MinWidth(0))
				ui.Text(detail).Style(s.FontSize(theme.FontLabel), s.TextColor(inkMuted), s.MinWidth(0))
			})
		},
	})
}
