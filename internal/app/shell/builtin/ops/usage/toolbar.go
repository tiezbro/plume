// toolbar.go 实现使用统计顶部筛选工具条（区间、自定义日期、供应商下拉、搜索、自动刷新与 CSV 导出）及 SettingsOverlayContributor。
package usage

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/usage"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

var (
	rangeOrder   = []domain.RangePreset{domain.RangeToday, domain.Range7D, domain.Range30D, domain.RangeAll, domain.RangeCustom}
	refreshSteps = []int64{0, 5, 30, 60}
)

// HasSettingsOverlay 报告供应商筛选下拉浮层或自定义日期日历弹层是否打开，防止外侧点击或 Escape 误关设置弹窗。
func (p *Plugin) HasSettingsOverlay() bool {
	p.syncPageVisible()
	provOpen := p.providerMenuOpen || (p.providerMenuOpenSig != nil && p.providerMenuOpenSig.Peek())
	dateOpen := p.datePickerOpen || (p.datePickerOpenSig != nil && p.datePickerOpenSig.Peek())
	return provOpen || dateOpen
}

// ResetSettingsOverlays 在切换设置章节或关闭设置弹窗时收起使用统计页子浮层。
func (p *Plugin) ResetSettingsOverlays() {
	p.pageVisible.Store(false)
	p.providerMenuOpen = false
	p.datePickerOpen = false
	if p.providerMenuOpenSig != nil {
		p.providerMenuOpenSig.Set(false)
	}
	if p.datePickerOpenSig != nil {
		p.datePickerOpenSig.Set(false)
	}
}

func (p *Plugin) setProviderMenuOpen(open bool) {
	p.providerMenuOpen = open
	if p.providerMenuOpenSig != nil {
		p.providerMenuOpenSig.Set(open)
	}
}

// BuildSettingsOverlays 在宿主顶层 Overlay 中渲染供应商下拉选择菜单。
func (p *Plugin) BuildSettingsOverlays(m locales.Messages) {
	p.syncPageVisible()
	p.ensureSignals()
	c := ui.Current()
	overlay.PopoverHost(func() bool {
		return p.providerMenuOpenSig.Get() || p.providerMenuOpen
	}, overlay.PopoverHostOptions{}, func() {
		overlay.Popover(overlay.PopoverSpec{
			Key:          "usage-provider-popover",
			Anchor:       p.providerBtnHandle,
			Placement:    overlay.PlacementBottom,
			Align:        overlay.AlignStart,
			Width:        overlay.PopoverWidthDefault,
			MaxHeight:    280,
			Surface:      overlay.SurfaceMenu,
			HandleEscape: true,
			OnClose: func() {
				p.setProviderMenuOpen(false)
			},
			Body: func(_ ui.Element) {
				type providerMenuKey struct {
					providers string
					selected  string
				}
				ui.DynamicOn(func() providerMenuKey {
					_ = p.revSig.Get()
					return providerMenuKey{
						providers: strings.Join(p.report.Providers, "\x00"),
						selected:  p.filter.Provider,
					}
				}, func(providerMenuKey) {
					ui.Column().Key("usage-provider-menu-list").Style(s.Width(s.Fill), s.Gap(theme.Space2)).Children(func() {
						p.buildProviderMenuItem("", func() string { return liveMessages(c, m).UsageProviderAll() })
						for _, prov := range p.report.Providers {
							provName := prov
							p.buildProviderMenuItem(provName, func() string { return provName })
						}
					})
				})
			},
		})
	})
}

func (p *Plugin) buildProviderMenuItem(value string, labelFn func() string) {
	r := theme.Reader()
	selected := strings.EqualFold(p.filter.Provider, value)
	row := ui.ButtonBase().Key("usage-prov-opt-"+value).Style(
		s.Width(s.Fill), s.Height(overlay.PopoverMenuRowH),
		s.Padding(0, theme.Space8), s.Align(s.Center), s.Cursor(theme.ControlCursor()),
		s.Radius(overlay.PopoverRowRadius()),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			if selected {
				return s.Background(cur.AccentDim)
			}
			return s.Of(
				s.Background(s.Transparent),
				s.Hover(s.Background(cur.CardHover)),
			)
		}),
		theme.HoverOf(r),
	).Label(labelFn)
	row.Children(func() {
		ui.Text(labelFn).Style(
			s.FontSize(theme.FontSmall), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
		)
		if selected {
			ui.Icon(icons.Check).Style(
				s.Width(13), s.Height(13), s.NoShrink(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
			)
		}
	})
	row.OnClick(func() {
		p.filter.Provider = value
		p.setProviderMenuOpen(false)
		p.recomputeReport()
	})
}

func (p *Plugin) buildToolbar(m locales.Messages) {
	controlCursor := theme.ControlCursor()

	c := ui.Current()
	r := theme.Reader()
	ui.Column().Key("usage-toolbar").Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
		// 第一行：区间分段器 + 自动刷新档位 + 手刷 + 导出 CSV
		ui.Row().Key("usage-toolbar-row1").Style(
			s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space8), s.Align(s.Center),
		).Children(func() {
			ui.DynamicOn(c.Locale, func(loc string) {
				lm := locales.In(loc)
				rangeLabels := []string{
					lm.UsageRangeToday(), lm.UsageRange7D(), lm.UsageRange30D(), lm.UsageRangeAll(), lm.UsageRangeCustom(),
				}
				form.Segmented("usage-range-seg", p.rangeSig, rangeLabels, true, func(idx int) {
					p.rangeIdx = idx
					if idx >= 0 && idx < len(rangeOrder) {
						p.filter.Range = rangeOrder[idx]
						p.recomputeReport()
					}
				})
			})

			ui.Box().Style(s.Grow(1), s.MinWidth(0))

			ui.DynamicOn(c.Locale, func(loc string) {
				lm := locales.In(loc)
				refreshLabels := []string{lm.UsageAutoRefreshOff(), "5s", "30s", "60s"}
				form.Segmented("usage-refresh-seg", p.refreshSig, refreshLabels, true, func(idx int) {
					p.refreshIdx = idx
					if idx >= 0 && idx < len(refreshSteps) {
						p.refreshSec.Store(refreshSteps[idx])
					}
				})
			})

			action.Button(action.ButtonSpec{
				Key:   "usage-refresh-btn",
				Label: func() string { return liveMessages(c, m).UsageRefreshNow() },
				Icon:  icons.RefreshCw,
				Tone:  action.ToneOutline,
				Size:  action.SizeSM,
				Disabled: func() bool {
					return p.loadingSig.Get() || p.loading.Load()
				},
				OnClick: func() {
					p.dirty.Store(true)
					p.RefreshAsync()
				},
			})
			action.Button(action.ButtonSpec{
				Key:   "usage-export-csv-btn",
				Label: func() string { return liveMessages(c, m).UsageExportCSV() },
				Icon:  icons.Download,
				Tone:  action.ToneOutline,
				Size:  action.SizeSM,
				Disabled: func() bool {
					_ = p.revSig.Get()
					return p.exportBusySig.Get() || len(p.report.FilteredRows) == 0
				},
				OnClick: func() {
					p.exportCSVAsync(peekMessages(c, m))
				},
			})
		})

		// 第二行：供应商筛选按钮 + 模型/供应商搜索框
		ui.Row().Key("usage-toolbar-row2").Style(
			s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space8), s.Align(s.Center),
		).Children(func() {
			provLabelFn := func() string {
				_ = p.revSig.Get()
				if strings.TrimSpace(p.filter.Provider) != "" {
					return p.filter.Provider
				}
				return liveMessages(c, m).UsageProviderAll()
			}
			provBtn := ui.ButtonBase().Key("usage-provider-btn").Style(
				s.Height(theme.HeightMD), s.Padding(0, theme.Space10), s.Gap(theme.Space6),
				s.BorderWidth(1), s.Align(s.Center), s.Cursor(controlCursor),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.Radius(cur.RBtn), s.Background(cur.Card), s.BorderColor(cur.LineSoft),
						s.Hover(s.Background(cur.CardHover)),
					)
				}),
				theme.HoverOf(r),
			).Ref(&p.providerBtnHandle).Label(provLabelFn)
			provBtn.Children(func() {
				ui.Icon(icons.ListFilter).Style(
					s.Width(12.5), s.Height(12.5), s.NoShrink(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
				)
				ui.Text(provLabelFn).Style(
					s.FontSize(theme.FontSmall), s.NoWrap(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
				)
				action.DropdownChevron(
					"usage-provider-chev",
					func() bool { return p.providerMenuOpenSig.Get() || p.providerMenuOpen },
					12,
					theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint }),
				)
			})
			provBtn.OnClick(func() {
				p.setProviderMenuOpen(!p.providerMenuOpen)
			})

			ui.DynamicOn(c.Locale, func(loc string) {
				lm := locales.In(loc)
				searchBox := form.SearchBox(form.SearchBoxSpec{
					BoxKey:      "usage-search-box",
					InputKey:    "usage-search-input",
					ClearKey:    "usage-search-clear",
					Query:       p.querySig,
					Label:       lm.UsageSearchPlaceholder(),
					Placeholder: lm.UsageSearchPlaceholder(),
					Height:      theme.HeightMD,
					Ref:         &p.searchHandle,
					OnChange: func(q string) {
						if p.filter.Query != q {
							p.filter.Query = q
							p.recomputeReport()
						}
					},
				})
				searchBox.Style(s.Grow(1), s.MinWidth(180))
			})
		})

		// 自定义起止日期行（仅当区间选「自定义」时展开）
		ui.Show(func() bool {
			_ = p.revSig.Get()
			return p.filter.Range == domain.RangeCustom
		}, func() {
			form.DateRangePicker(form.DateRangeSpec{
				Key:   "usage-custom-date",
				Start: p.startDateSig,
				End:   p.endDateSig,
				Open:  p.datePickerOpenSig,
				ErrorText: func() string {
					_ = p.revSig.Get()
					if p.report.RangeValid {
						return ""
					}
					return fmt.Sprintf("YYYY-MM-DD (%s ≤ %s)", p.filter.CustomStart, p.filter.CustomEnd)
				},
				OnChange: func() {
					p.filter.CustomStart = p.startDateSig.Peek()
					p.filter.CustomEnd = p.endDateSig.Peek()
					p.datePickerOpen = p.datePickerOpenSig.Peek()
					p.recomputeReport()
				},
			})
		})
	})
}
