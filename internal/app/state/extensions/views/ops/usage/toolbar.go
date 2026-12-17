// toolbar.go 实现使用统计顶部筛选工具条：5 档时间区间、4 档自动刷新、手动刷新与 CSV 导出按钮、
// 供应商筛选下拉菜单（overlay.Popover + overlay.MenuItem）、防抖搜索框及条件展开的自定义日期区间选择器。
package usage

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func buildToolbar(st *usageViewState, c *ui.Context) {
	r := theme.Reader()

	rangeOpts := []form.SegmentedOption{
		{Label: func() string { return liveMsgs(c).UsageRangeToday() }},
		{Label: func() string { return liveMsgs(c).UsageRange7D() }},
		{Label: func() string { return liveMsgs(c).UsageRange30D() }},
		{Label: func() string { return liveMsgs(c).UsageRangeAll() }},
		{Label: func() string { return liveMsgs(c).UsageRangeCustom() }},
	}
	refreshOpts := []form.SegmentedOption{
		{Label: func() string { return liveMsgs(c).UsageAutoRefreshOff() }},
		{Label: func() string { return "5s" }},
		{Label: func() string { return "30s" }},
		{Label: func() string { return "60s" }},
	}

	ui.Column().Key("usage-toolbar").Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
		// 第一行：时间区间分段 + 自动刷新频率 + 手动刷新 + 导出 CSV
		ui.Row().Key("usage-toolbar-row1").Style(
			s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space8), s.Align(s.Center),
		).Children(func() {
			form.SegmentedOptions("usage-range-seg", st.rangeSig, rangeOpts, true, func(idx int) {
				if idx < 0 || idx >= len(rangeOrder) || idx == st.lastRangeIdx {
					return
				}
				st.lastRangeIdx = idx
				st.hoveredBucketSig.Set(-1)
				if idx != rangeIdxCustom {
					st.cancelCustomDateDebounce()
					st.datePickerOpenSig.Set(false)
				}
				st.loadReport()
			})

			ui.Box().Style(s.Grow(1), s.MinWidth(0))

			form.SegmentedOptions("usage-refresh-seg", st.refreshSig, refreshOpts, true, func(idx int) {
				if idx < 0 || idx >= len(refreshSteps) || idx == st.lastRefreshIdx {
					return
				}
				st.lastRefreshIdx = idx
				st.scheduleAutoRefresh()
			})

			action.Button(action.ButtonSpec{
				Key:   "usage-refresh-btn",
				Label: func() string { return liveMsgs(c).UsageRefreshNow() },
				Icon:  icons.RefreshCw,
				Tone:  action.ToneOutline,
				Size:  action.SizeSM,
				Disabled: func() bool {
					return st.loadingSig.Get()
				},
				OnClick: func() {
					st.loadReport()
				},
			})

			action.Button(action.ButtonSpec{
				Key:   "usage-export-csv-btn",
				Label: func() string { return liveMsgs(c).UsageExportCSV() },
				Icon:  icons.Download,
				Tone:  action.ToneOutline,
				Size:  action.SizeSM,
				Disabled: func() bool {
					return st.exportBusySig.Get() || st.loadingSig.Get() || st.filteredCountSig.Get() <= 0
				},
				OnClick: func() {
					st.triggerExportCSV()
				},
			})
		})

		// 第二行：供应商筛选按钮（配 overlay.Popover）+ 模型/供应商搜索框
		ui.Row().Key("usage-toolbar-row2").Style(
			s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space8), s.Align(s.Center),
		).Children(func() {
			provLabelFn := func() string {
				if prov := strings.TrimSpace(st.providerSig.Get()); prov != "" {
					return prov
				}
				return liveMsgs(c).UsageProviderAll()
			}
			provBtn := primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:         "usage-provider-btn",
				Label:       provLabelFn,
				Tone:        primitive.ToneCard,
				Radius:      primitive.RadiusBtn,
				Height:      theme.HeightMD,
				Padding:     s.Padding(0, theme.Space10),
				Gap:         theme.Space6,
				Active:      st.providerMenuOpenSig.Get,
				Expanded:    st.providerMenuOpenSig.Get,
				HasExpanded: true,
				OnClick: func() {
					st.providerMenuOpenSig.Set(!st.providerMenuOpenSig.Peek())
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Icon(icons.ListFilter).Style(
						s.Width(12.5), s.Height(12.5), s.NoShrink(true),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
					)
					ui.Text(provLabelFn).Style(
						s.FontSize(theme.FontSmall), s.SingleLine(true),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					)
					action.DropdownChevron(
						"usage-provider-chev",
						st.providerMenuOpenSig.Get,
						12,
						theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint }),
					)
				},
			})

			buildProviderPopover(st, c, provBtn)

			ui.DynamicOn(c.Locale, func(loc string) {
				lm := locales.In(loc)
				searchBox := form.SearchBox(form.SearchBoxSpec{
					BoxKey:      "usage-search-box",
					InputKey:    "usage-search-input",
					ClearKey:    "usage-search-clear",
					Query:       st.querySig,
					Label:       lm.UsageSearchPlaceholder(),
					Placeholder: lm.UsageSearchPlaceholder(),
					ClearLabel:  func() string { return liveMsgs(c).CommonClearSearch() },
					Height:      theme.HeightMD,
					OnChange: func(q string) {
						st.scheduleSearchQuery(q)
					},
				})
				searchBox.Style(s.Grow(1), s.MinWidth(180))
			})
		})

		// 第三行：自定义起止日期（仅选择「自定义」区间时展开）
		ui.Show(func() bool { return st.rangeSig.Get() == rangeIdxCustom }, func() {
			form.DateRangePicker(form.DateRangeSpec{
				Key:   "usage-custom-date",
				Start: st.startDateSig,
				End:   st.endDateSig,
				Open:  st.datePickerOpenSig,
				ErrorText: func() string {
					if st.rangeValidSig.Get() {
						return ""
					}
					return fmt.Sprintf("YYYY-MM-DD (%s ≤ %s)", st.startDateSig.Get(), st.endDateSig.Get())
				},
				OnChange: func() {
					st.hoveredBucketSig.Set(-1)
					st.scheduleCustomDateChange()
				},
			})
		})
	})
}

func (st *usageViewState) selectProvider(provider string) {
	if strings.EqualFold(strings.TrimSpace(st.providerSig.Peek()), strings.TrimSpace(provider)) &&
		st.providerSig.Peek() == provider {
		return
	}
	st.providerSig.Set(provider)
	st.hoveredBucketSig.Set(-1)
	st.loadReport()
}

type providerOption struct {
	key   string
	value string
	title string
}

func buildProviderPopover(st *usageViewState, c *ui.Context, anchor ui.Element) {
	overlay.PopoverHost(st.providerMenuOpenSig.Get, overlay.PopoverHostOptions{}, func() {
		gate := overlay.NewPointerHoverGate()
		readOptions := func() []providerOption {
			lm := liveMsgs(c)
			opts := make([]providerOption, 0, len(st.providers)+1)
			opts = append(opts, providerOption{
				key:   "usage-prov-opt-all",
				value: "",
				title: lm.UsageProviderAll(),
			})
			for _, prov := range st.providers {
				opts = append(opts, providerOption{
					key:   "usage-prov-opt-" + prov,
					value: prov,
					title: prov,
				})
			}
			return opts
		}
		initCur := strings.TrimSpace(st.providerSig.Peek())
		initActive := 0
		for i, prov := range st.providers {
			if strings.EqualFold(initCur, prov) {
				initActive = i + 1
				break
			}
		}
		activeSig := ui.NewSignal(initActive)
		keyedSig := ui.NewSignal(false)

		closeMenu := func() {
			st.providerMenuOpenSig.Set(false)
		}
		choose := func(idx int) {
			total := len(st.providers) + 1
			if idx < 0 || idx >= total {
				return
			}
			target := ""
			if idx > 0 {
				target = st.providers[idx-1]
			}
			closeMenu()
			st.selectProvider(target)
		}
		moveActive := func(delta int) {
			total := len(st.providers) + 1
			if total == 0 {
				return
			}
			next := (activeSig.Peek() + delta) % total
			if next < 0 {
				next += total
			}
			gate.LockKeyboard()
			keyedSig.Set(true)
			activeSig.Set(next)
		}

		overlay.Popover(overlay.PopoverSpec{
			Key:         "usage-provider-dropdown",
			Anchor:      anchor,
			Placement:   overlay.PlacementBottom,
			Align:       overlay.AlignStart,
			Width:       overlay.PopoverWidthDefault,
			MaxHeight:   280,
			Surface:     overlay.SurfaceMenu,
			ClosePolicy: overlay.CloseOnSelect,
			OnClose:     closeMenu,
			OnCard: func(card ui.Element) {
				card.OnPointerMove(func(lx, ly float32) {
					gate.ObserveMove(card, lx, ly)
				})
				card.OverlayShortcut(0, ui.KeyDown, func() { moveActive(1) })
				card.OverlayShortcut(0, ui.KeyUp, func() { moveActive(-1) })
				card.OverlayShortcut(0, ui.KeyHome, func() {
					gate.LockKeyboard()
					keyedSig.Set(true)
					activeSig.Set(0)
				})
				card.OverlayShortcut(0, ui.KeyEnd, func() {
					gate.LockKeyboard()
					keyedSig.Set(true)
					activeSig.Set(len(st.providers))
				})
				card.OverlayShortcut(0, ui.KeyEnter, func() {
					choose(activeSig.Peek())
				})
			},
			Body: func(_ ui.Element) {
				var latest []providerOption
				ui.DynamicOn(func() string {
					rev := st.reportRevSig.Get()
					latest = readOptions()
					return fmt.Sprintf("%d|%s|%d", rev, c.Locale(), len(latest))
				}, func(_ string) {
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						for i, opt := range latest {
							idx := i
							val := opt.value
							overlay.MenuItem(overlay.MenuItemSpec{
								Key:              opt.key,
								Title:            opt.title,
								ReserveCheckSlot: true,
								PointerGate:      gate,
								Selected: func() bool {
									cur := strings.TrimSpace(st.providerSig.Get())
									if val == "" {
										return cur == ""
									}
									return strings.EqualFold(cur, val)
								},
								Active: func() bool {
									return keyedSig.Get() && activeSig.Get() == idx
								},
								OnHover: func() {
									gate.MarkPointerSelect(idx)
									keyedSig.Set(false)
									activeSig.Set(idx)
								},
								OnClick: func() {
									choose(idx)
								},
							})
						}
					})
				})
			},
		})
	})
}

const customDateDebounceDelay = 300 * time.Millisecond

func (st *usageViewState) cancelCustomDateDebounce() {
	if st.dateTimerCancel != nil {
		st.dateTimerCancel()
		st.dateTimerCancel = nil
	}
}

func isStrictISODate(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != len("2006-01-02") {
		return false
	}
	parsed, err := time.Parse("2006-01-02", trimmed)
	return err == nil && parsed.Format("2006-01-02") == trimmed
}

func (st *usageViewState) isCustomDateRangeValid() bool {
	start := strings.TrimSpace(st.startDateSig.Peek())
	end := strings.TrimSpace(st.endDateSig.Peek())
	return isStrictISODate(start) && isStrictISODate(end) && start <= end
}

// scheduleCustomDateChange 仅在起止日期均为完整合法 YYYY-MM-DD 且 start <= end 时即时重查；
// 键盘输入中间态防抖校验并展示格式提示，避免逐键全量扫账本闪烁。
func (st *usageViewState) scheduleCustomDateChange() {
	st.cancelCustomDateDebounce()
	if st.isCustomDateRangeValid() {
		st.rangeValidSig.Set(true)
		st.loadReport()
		return
	}
	if st.ctx == nil {
		st.rangeValidSig.Set(false)
		return
	}
	st.dateTimerCancel = st.ctx.After(customDateDebounceDelay, func() {
		st.dateTimerCancel = nil
		if st.disposed || st.rangeSig.Peek() != rangeIdxCustom {
			return
		}
		if st.isCustomDateRangeValid() {
			st.rangeValidSig.Set(true)
			st.loadReport()
			return
		}
		st.rangeValidSig.Set(false)
	})
}
