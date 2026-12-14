// settings.go 导出 plume.usage 原生设置页入口 BuildSettings 与 Deps，
// 管理主线程零锁响应式状态、querySeq 防乱序查询、自动刷新定时器、搜索防抖与 CSV 授权导出流。
package usage

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// Deps 声明使用统计原生设置页向装配端申请的最小受控宿主能力回调。
type Deps struct {
	// PickExportDir 在真实用户点击导出按钮时触发目录选择，回调返回已授权目录路径或错误；
	// 用户取消选择时返回空路径且 err == nil。
	PickExportDir func(done func(string, error))
}

type contentMode uint8

const (
	modeInitialLoading contentMode = iota
	modeInitialIdle
	modeEmpty
	modeData
)

type usageViewState struct {
	view     pluginsurface.View
	deps     Deps
	ctx      *ui.Context
	disposed bool
	querySeq uint64

	searchTimerCancel  func()
	dateTimerCancel    func()
	refreshTimerCancel func()
	exportBannerCancel func()
	errorFromExport    bool

	rangeSig            *ui.Signal[int]
	metricSig           *ui.Signal[int]
	groupSig            *ui.Signal[int]
	refreshSig          *ui.Signal[int]
	providerSig         *ui.Signal[string]
	querySig            *ui.Signal[string]
	startDateSig        *ui.Signal[string]
	endDateSig          *ui.Signal[string]
	providerMenuOpenSig *ui.Signal[bool]
	datePickerOpenSig   *ui.Signal[bool]
	loadingSig          *ui.Signal[bool]
	exportBusySig       *ui.Signal[bool]
	hasLoadedSig        *ui.Signal[bool]
	filteredCountSig    *ui.Signal[int]
	rangeValidSig       *ui.Signal[bool]
	errorSig            *ui.Signal[string]
	exportSuccessSig    *ui.Signal[string]

	reportRevSig        *ui.Signal[uint64]
	stackedLegendRevSig *ui.Signal[uint64]
	tokenLegendRevSig   *ui.Signal[uint64]
	timingLegendRevSig  *ui.Signal[uint64]
	heatmapLegendRevSig *ui.Signal[uint64]
	hoveredBucketSig    *ui.Signal[int]
	hoveredHeatSig      *ui.Signal[int]

	// 主线程独占快照与本地交互态（由 reportRevSig 与各分区 revSig 驱动响应式刷新）
	providers        []string
	report           usageReport
	lastRangeIdx     int
	lastMetricIdx    int
	lastGroupIdx     int
	lastRefreshIdx   int
	hiddenStacked    map[string]bool
	hiddenTokenParts map[string]bool
	hiddenTiming     map[string]bool
	hiddenHeatLevels map[int]bool
}

func newUsageViewState(v pluginsurface.View, deps Deps, c *ui.Context) *usageViewState {
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	localNow := now.In(time.Local)
	todayStr := localNow.Format("2006-01-02")
	weekAgoStr := localNow.AddDate(0, 0, -6).Format("2006-01-02")

	initiallyShown := v.Shown == nil || ui.Untrack(v.Shown.Get)
	initialLoading := v.Call != nil && initiallyShown

	return &usageViewState{
		view:                v,
		deps:                deps,
		ctx:                 c,
		rangeSig:            ui.NewSignal(rangeIdx7D),
		metricSig:           ui.NewSignal(0),
		groupSig:            ui.NewSignal(0),
		refreshSig:          ui.NewSignal(0),
		providerSig:         ui.NewSignal(""),
		querySig:            ui.NewSignal(""),
		startDateSig:        ui.NewSignal(weekAgoStr),
		endDateSig:          ui.NewSignal(todayStr),
		providerMenuOpenSig: ui.NewSignal(false),
		datePickerOpenSig:   ui.NewSignal(false),
		loadingSig:          ui.NewSignal(initialLoading),
		exportBusySig:       ui.NewSignal(false),
		hasLoadedSig:        ui.NewSignal(false),
		filteredCountSig:    ui.NewSignal(0),
		rangeValidSig:       ui.NewSignal(true),
		errorSig:            ui.NewSignal(""),
		exportSuccessSig:    ui.NewSignal(""),
		reportRevSig:        ui.NewSignal[uint64](0),
		stackedLegendRevSig: ui.NewSignal[uint64](0),
		tokenLegendRevSig:   ui.NewSignal[uint64](0),
		timingLegendRevSig:  ui.NewSignal[uint64](0),
		heatmapLegendRevSig: ui.NewSignal[uint64](0),
		hoveredBucketSig:    ui.NewSignal(-1),
		hoveredHeatSig:      ui.NewSignal(-1),
		lastRangeIdx:        rangeIdx7D,
		hiddenStacked:       map[string]bool{},
		hiddenTokenParts:    map[string]bool{},
		hiddenTiming:        map[string]bool{},
		hiddenHeatLevels:    map[int]bool{},
	}
}

func liveMsgs(c *ui.Context) locales.Messages {
	if c != nil {
		return locales.In(c.Locale())
	}
	return locales.In("")
}

func peekMsgs(c *ui.Context) locales.Messages {
	if c != nil {
		return locales.In(ui.Untrack(c.Locale))
	}
	return locales.In("")
}

func (st *usageViewState) isShown() bool {
	if st.view.Shown == nil {
		return true
	}
	return ui.Untrack(st.view.Shown.Get)
}

func (st *usageViewState) currentFilter() filterPayload {
	rIdx := st.rangeSig.Peek()
	rng := range7D
	if rIdx >= 0 && rIdx < len(rangeOrder) {
		rng = rangeOrder[rIdx]
	}
	mIdx := st.metricSig.Peek()
	metric := metricTokens
	if mIdx >= 0 && mIdx < len(metricOrder) {
		metric = metricOrder[mIdx]
	}
	gIdx := st.groupSig.Peek()
	grp := groupModel
	if gIdx >= 0 && gIdx < len(groupOrder) {
		grp = groupOrder[gIdx]
	}
	return filterPayload{
		Range:       rng,
		CustomStart: st.startDateSig.Peek(),
		CustomEnd:   st.endDateSig.Peek(),
		Provider:    st.providerSig.Peek(),
		Query:       st.querySig.Peek(),
		Metric:      metric,
		GroupBy:     grp,
	}
}

func (st *usageViewState) currentRefreshSec() int {
	idx := st.refreshSig.Peek()
	if idx < 0 || idx >= len(refreshSteps) {
		return 0
	}
	return refreshSteps[idx]
}

func (st *usageViewState) cancelSearchDebounce() {
	if st.searchTimerCancel != nil {
		st.searchTimerCancel()
		st.searchTimerCancel = nil
	}
}

func (st *usageViewState) stopAutoRefresh() {
	if st.refreshTimerCancel != nil {
		st.refreshTimerCancel()
		st.refreshTimerCancel = nil
	}
}

func (st *usageViewState) clearExportSuccess() {
	if st.exportBannerCancel != nil {
		st.exportBannerCancel()
		st.exportBannerCancel = nil
	}
	if st.exportSuccessSig.Peek() != "" {
		st.exportSuccessSig.Set("")
	}
}

func (st *usageViewState) scheduleAutoRefresh() {
	st.stopAutoRefresh()
	if st.disposed || st.ctx == nil || !st.isShown() {
		return
	}
	sec := st.currentRefreshSec()
	if sec <= 0 {
		return
	}
	st.refreshTimerCancel = st.ctx.After(time.Duration(sec)*time.Second, func() {
		st.refreshTimerCancel = nil
		if st.disposed || !st.isShown() || st.currentRefreshSec() != sec {
			return
		}
		if !st.loadingSig.Peek() {
			st.loadReport()
		}
		st.scheduleAutoRefresh()
	})
}

func (st *usageViewState) scheduleSearchQuery(query string) {
	st.cancelSearchDebounce()
	if strings.TrimSpace(query) == "" {
		st.loadReport()
		return
	}
	if st.ctx == nil {
		st.loadReport()
		return
	}
	st.searchTimerCancel = st.ctx.After(searchDebounceDelay, func() {
		st.searchTimerCancel = nil
		if st.disposed {
			return
		}
		st.loadReport()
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

func (st *usageViewState) loadReport() {
	if st.disposed || st.view.Call == nil {
		return
	}
	st.querySeq++
	seq := st.querySeq
	st.loadingSig.Set(true)
	st.errorFromExport = false
	st.errorSig.Set("")
	st.clearExportSuccess()

	payload, err := json.Marshal(queryRPCRequest{Filter: st.currentFilter()})
	if err != nil {
		st.loadingSig.Set(false)
		st.errorFromExport = false
		st.errorSig.Set(err.Error())
		return
	}

	st.view.Call(rpcMethodQuery, payload, func(raw json.RawMessage, callErr error) {
		if st.disposed || seq != st.querySeq {
			return
		}
		st.loadingSig.Set(false)
		if callErr != nil {
			st.errorFromExport = false
			st.errorSig.Set(callErr.Error())
			return
		}
		var resp queryRPCResponse
		if decErr := json.Unmarshal(raw, &resp); decErr != nil {
			st.errorFromExport = false
			st.errorSig.Set(decErr.Error())
			return
		}
		st.applyQueryResponse(resp)
	})
}

func (st *usageViewState) applyQueryResponse(resp queryRPCResponse) {
	providers := resp.Providers
	if len(providers) == 0 && len(resp.Report.Providers) > 0 {
		providers = resp.Report.Providers
	}
	st.providers = slices.Clone(providers)
	st.report = resp.Report
	st.filteredCountSig.Set(resp.Report.FilteredCount)
	st.rangeValidSig.Set(resp.Report.RangeValid)
	st.hasLoadedSig.Set(true)

	if hb := st.hoveredBucketSig.Peek(); hb >= len(st.report.Stacked.Buckets) {
		st.hoveredBucketSig.Set(-1)
	}
	if hh := st.hoveredHeatSig.Peek(); hh >= len(st.report.Heatmap.Cells) {
		st.hoveredHeatSig.Set(-1)
	}
	st.reportRevSig.Update(func(v uint64) uint64 { return v + 1 })
	st.stackedLegendRevSig.Update(func(v uint64) uint64 { return v + 1 })
	st.tokenLegendRevSig.Update(func(v uint64) uint64 { return v + 1 })
	st.timingLegendRevSig.Update(func(v uint64) uint64 { return v + 1 })
	st.heatmapLegendRevSig.Update(func(v uint64) uint64 { return v + 1 })
}

func (st *usageViewState) triggerExportCSV() {
	if st.disposed || st.exportBusySig.Peek() || st.loadingSig.Peek() || st.filteredCountSig.Peek() <= 0 {
		return
	}
	if st.deps.PickExportDir == nil || st.view.Call == nil {
		return
	}
	filter := st.currentFilter()
	st.exportBusySig.Set(true)
	st.errorFromExport = false
	st.errorSig.Set("")
	st.clearExportSuccess()

	dispatchUI := func(fn func()) {
		if st.ctx != nil {
			st.ctx.Post(fn)
			return
		}
		fn()
	}

	st.deps.PickExportDir(func(dir string, pickErr error) {
		dispatchUI(func() {
			if st.disposed {
				return
			}
			if pickErr != nil {
				st.exportBusySig.Set(false)
				st.errorFromExport = true
				st.errorSig.Set(pickErr.Error())
				return
			}
			cleanDir := strings.TrimSpace(dir)
			if cleanDir == "" {
				// 用户取消目录选择：仅解除忙碌态，不调用 usage.exportCsv，不写盘，不报错误。
				st.exportBusySig.Set(false)
				return
			}
			args, err := json.Marshal(exportCSVRPCRequest{
				Dir:    cleanDir,
				Filter: filter,
			})
			if err != nil {
				st.exportBusySig.Set(false)
				st.errorFromExport = true
				st.errorSig.Set(err.Error())
				return
			}
			st.view.Call(rpcMethodExportCSV, args, func(raw json.RawMessage, callErr error) {
				if st.disposed {
					return
				}
				st.exportBusySig.Set(false)
				if callErr != nil {
					st.errorFromExport = true
					st.errorSig.Set(callErr.Error())
					return
				}
				msg := peekMsgs(st.ctx).UsageExportSuccess()
				var out exportCSVRPCResponse
				if len(raw) > 0 && json.Unmarshal(raw, &out) == nil && strings.TrimSpace(out.Path) != "" {
					msg = fmt.Sprintf("%s %s", msg, strings.TrimSpace(out.Path))
				}
				st.exportSuccessSig.Set(msg)
				if st.ctx != nil {
					st.exportBannerCancel = st.ctx.After(exportSuccessBannerTTL, func() {
						st.exportBannerCancel = nil
						if !st.disposed {
							st.exportSuccessSig.Set("")
						}
					})
				}
			})
		})
	})
}

func (st *usageViewState) cleanup() {
	st.disposed = true
	st.querySeq++
	st.cancelSearchDebounce()
	st.cancelCustomDateDebounce()
	st.stopAutoRefresh()
	if st.exportBannerCancel != nil {
		st.exportBannerCancel()
		st.exportBannerCancel = nil
	}
}

// BuildSettings 渲染「设置 › 使用统计」原生设置页（V25），
// 通过 v.Call 消费后端 usage.query / usage.exportCsv 与 deps.PickExportDir，零前端重算、零互斥锁、零重建主题/语言切换。
func BuildSettings(v pluginsurface.View, deps Deps) {
	c := ui.Current()
	r := theme.Reader()
	st := newUsageViewState(v, deps, c)

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(func(_ string, _ json.RawMessage) {
			if st.disposed || !st.isShown() || st.loadingSig.Peek() {
				return
			}
			st.loadReport()
		})
	}
	ui.OnCleanup(func() {
		st.cleanup()
		if unsub != nil {
			unsub()
		}
	})

	if v.Shown != nil {
		// 因为 ui.Watch 挂载期会同步触发首帧，所以用 first 守卫跳过首帧，避免在构建体内写信号。
		firstShown := true
		ui.Watch(v.Shown.Get, func(shown, _ bool) {
			if firstShown {
				firstShown = false
				return
			}
			if st.disposed {
				return
			}
			if !shown {
				st.stopAutoRefresh()
				st.providerMenuOpenSig.Set(false)
				st.datePickerOpenSig.Set(false)
				return
			}
			if !st.hasLoadedSig.Peek() && !st.loadingSig.Peek() {
				st.loadReport()
			}
			st.scheduleAutoRefresh()
		})
	}

	// 因为构建体内严禁同步写 Signal 或派发同步回调，所以首屏查询通过 c.Post 在首帧后安全发起。
	if v.Call != nil && st.isShown() {
		if c != nil {
			c.Post(func() {
				if !st.disposed && st.isShown() {
					st.loadReport()
				}
			})
		}
	}

	modeMemo := ui.NewMemo(func() contentMode {
		hasLoaded := st.hasLoadedSig.Get()
		if !hasLoaded {
			if st.loadingSig.Get() && st.errorSig.Get() == "" {
				return modeInitialLoading
			}
			return modeInitialIdle
		}
		_ = st.reportRevSig.Get()
		if st.report.KPI.RequestCount == 0 && st.report.Heatmap.ActiveDays == 0 {
			return modeEmpty
		}
		return modeData
	})

	ui.Column().Key("usage-settings-body").Style(s.Width(s.Fill), s.Gap(theme.Space16)).Children(func() {
		buildToolbar(st, c)

		ui.Show(func() bool { return st.errorSig.Get() != "" }, func() {
			feedback.NoticeBar(feedback.NoticeBarSpec{
				Key:         "usage-status-banner",
				Tone:        feedback.NoticeDanger,
				Icon:        icons.CircleAlert,
				Text:        st.errorSig.Get,
				ActionLabel: func() string { return liveMsgs(c).CommonRetry() },
				ActionIcon:  icons.RefreshCw,
				OnAction: func() {
					if st.errorFromExport {
						st.triggerExportCSV()
						return
					}
					st.loadReport()
				},
			})
		})

		ui.Show(func() bool { return st.exportSuccessSig.Get() != "" }, func() {
			feedback.NoticeBar(feedback.NoticeBarSpec{
				Key:  "usage-export-success-banner",
				Tone: feedback.NoticeSuccess,
				Icon: icons.CheckCircle,
				Text: st.exportSuccessSig.Get,
			})
		})

		ui.DynamicOn(modeMemo.Get, func(mode contentMode) {
			switch mode {
			case modeInitialLoading:
				buildLoadingState(r, c)
			case modeEmpty:
				feedback.EmptyState(feedback.EmptySpec{
					Key:      "usage-empty-state",
					Icon:     icons.BarChart3,
					Title:    func() string { return liveMsgs(c).UsageEmpty() },
					Subtitle: func() string { return liveMsgs(c).UsagePluginDesc() },
				})
			case modeData:
				ui.Column().Key("usage-content-panels").Style(s.Width(s.Fill), s.Gap(theme.Space16)).Children(func() {
					buildKPIGridSection(st, c)
					buildStackedChartCard(st, c)
					buildDonutChartsRow(st, c)
					buildCacheMissCard(st, c)
					buildHeatmapCard(st, c)
				})
			}
		})
	})
}

func buildLoadingState(r ui.Reader[theme.Palette], c *ui.Context) {
	ui.Row().Key("usage-loading-state").Style(
		s.Width(s.Fill), s.Padding(theme.Space24), s.Justify(s.Center), s.Align(s.Center), s.Gap(theme.Space8),
		s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Text(func() string { return liveMsgs(c).CommonLoading() }).Style(
			s.FontSize(theme.FontSmall),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
		)
	})
}
