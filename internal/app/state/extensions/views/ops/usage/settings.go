// settings.go 导出 plume.usage 原生设置页入口 BuildSettings 与 Deps，
// 管理主线程零锁响应式状态、querySeq 防乱序查询、静默自动刷新、600ms 慢查骨架守卫、搜索防抖与 CSV 授权导出流。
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
	inFlight bool
	querySeq uint64

	searchTimerCancel  func()
	dateTimerCancel    func()
	refreshTimerCancel func()
	refreshDelayCancel func()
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
	slowSkeletonSig     *ui.Signal[bool]
	exportBusySig       *ui.Signal[bool]
	hasLoadedSig        *ui.Signal[bool]
	filteredCountSig    *ui.Signal[int]
	rangeValidSig       *ui.Signal[bool]
	errorSig            *ui.Signal[string]
	exportSuccessSig    *ui.Signal[string]

	reportRevSig            *ui.Signal[uint64]
	stackedLegendRevSig     *ui.Signal[uint64]
	tokenLegendRevSig       *ui.Signal[uint64]
	timingLegendRevSig      *ui.Signal[uint64]
	heatmapLegendRevSig     *ui.Signal[uint64]
	hoveredBucketSig        *ui.Signal[int]
	hoveredStackedSeriesSig *ui.Signal[string]
	hoveredTokenKeySig      *ui.Signal[string]
	hoveredTimingKeySig     *ui.Signal[string]
	hoveredHeatSig          *ui.Signal[int]

	// 主线程独占快照与本地交互态（由 reportRevSig 与各分区 revSig 驱动响应式刷新）
	providers          []string
	report             usageReport
	lastRevealInstant  bool
	lastHeatmapAnimate bool
	lastRangeIdx       int
	lastMetricIdx      int
	lastGroupIdx       int
	lastRefreshIdx     int
	hiddenStacked      map[string]bool
	hiddenTokenParts   map[string]bool
	hiddenTiming       map[string]bool
	hiddenHeatLevels   map[int]bool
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
		view:                    v,
		deps:                    deps,
		ctx:                     c,
		rangeSig:                ui.NewSignal(rangeIdx7D),
		metricSig:               ui.NewSignal(0),
		groupSig:                ui.NewSignal(0),
		refreshSig:              ui.NewSignal(0),
		providerSig:             ui.NewSignal(""),
		querySig:                ui.NewSignal(""),
		startDateSig:            ui.NewSignal(weekAgoStr),
		endDateSig:              ui.NewSignal(todayStr),
		providerMenuOpenSig:     ui.NewSignal(false),
		datePickerOpenSig:       ui.NewSignal(false),
		loadingSig:              ui.NewSignal(initialLoading),
		slowSkeletonSig:         ui.NewSignal(false),
		exportBusySig:           ui.NewSignal(false),
		hasLoadedSig:            ui.NewSignal(false),
		filteredCountSig:        ui.NewSignal(0),
		rangeValidSig:           ui.NewSignal(true),
		errorSig:                ui.NewSignal(""),
		exportSuccessSig:        ui.NewSignal(""),
		reportRevSig:            ui.NewSignal[uint64](0),
		stackedLegendRevSig:     ui.NewSignal[uint64](0),
		tokenLegendRevSig:       ui.NewSignal[uint64](0),
		timingLegendRevSig:      ui.NewSignal[uint64](0),
		heatmapLegendRevSig:     ui.NewSignal[uint64](0),
		hoveredBucketSig:        ui.NewSignal(-1),
		hoveredStackedSeriesSig: ui.NewSignal(""),
		hoveredTokenKeySig:      ui.NewSignal(""),
		hoveredTimingKeySig:     ui.NewSignal(""),
		hoveredHeatSig:          ui.NewSignal(-1),
		lastRangeIdx:            rangeIdx7D,
		hiddenStacked:           map[string]bool{},
		hiddenTokenParts:        map[string]bool{},
		hiddenTiming:            map[string]bool{},
		hiddenHeatLevels:        map[int]bool{},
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

func (st *usageViewState) cancelRefreshDelay() {
	if st.refreshDelayCancel != nil {
		st.refreshDelayCancel()
		st.refreshDelayCancel = nil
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
		if !st.inFlight && !st.loadingSig.Peek() {
			// 自动定时刷新走后台静默模式，绝不禁用操作钮、不切回骨架屏、不打断用户悬停看图。
			st.loadReportWithOpts(true)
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

func (st *usageViewState) loadReport() {
	st.loadReportWithOpts(false)
}

func (st *usageViewState) loadReportWithOpts(silent bool) {
	if st.disposed || st.view.Call == nil {
		return
	}
	st.querySeq++
	seq := st.querySeq
	st.inFlight = true
	st.cancelRefreshDelay()

	isFirstLoad := !st.hasLoadedSig.Peek()
	if !silent {
		st.loadingSig.Set(true)
		st.errorFromExport = false
		st.errorSig.Set("")
		st.clearExportSuccess()
		if !isFirstLoad && st.ctx != nil {
			// 已有数据时原地保持 5 张 KPI 与图表稳定展示，绝不在快速本地查询中闪回骨架屏造成抖动；
			// 仅极端慢查询超过 600ms 才温和退回等高统一骨架屏。
			st.refreshDelayCancel = st.ctx.After(refreshSlowSkeletonDelay, func() {
				st.refreshDelayCancel = nil
				if !st.disposed && st.loadingSig.Peek() && seq == st.querySeq {
					st.slowSkeletonSig.Set(true)
				}
			})
		}
	}

	payload, err := json.Marshal(queryRPCRequest{Filter: st.currentFilter()})
	if err != nil {
		st.inFlight = false
		st.cancelRefreshDelay()
		st.slowSkeletonSig.Set(false)
		if !silent {
			st.loadingSig.Set(false)
			st.errorFromExport = false
			st.errorSig.Set(err.Error())
		}
		return
	}

	st.view.Call(rpcMethodQuery, payload, func(raw json.RawMessage, callErr error) {
		if st.disposed || seq != st.querySeq {
			return
		}
		st.inFlight = false
		st.cancelRefreshDelay()
		st.slowSkeletonSig.Set(false)
		if !silent {
			st.loadingSig.Set(false)
		}
		if callErr != nil {
			if !silent {
				st.errorFromExport = false
				st.errorSig.Set(callErr.Error())
			}
			return
		}
		var resp queryRPCResponse
		if decErr := json.Unmarshal(raw, &resp); decErr != nil {
			if !silent {
				st.errorFromExport = false
				st.errorSig.Set(decErr.Error())
			}
			return
		}
		wasFirst := !st.hasLoadedSig.Peek()
		// 首次揭幕与静默自动刷新直接完整到位（首屏配合 180ms 骨架淡出，静默刷新零重播抖动）；
		// 用户主动切换筛选条件时播放 220ms 紧凑入场生长动效。
		st.lastRevealInstant = wasFirst || silent
		st.lastHeatmapAnimate = !wasFirst && !silent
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
	st.hoveredStackedSeriesSig.Set("")
	st.hoveredTokenKeySig.Set("")
	st.hoveredTimingKeySig.Set("")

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
	st.inFlight = false
	st.querySeq++
	st.cancelSearchDebounce()
	st.cancelCustomDateDebounce()
	st.stopAutoRefresh()
	st.cancelRefreshDelay()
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
			if st.disposed || !st.isShown() || st.inFlight || st.loadingSig.Peek() {
				return
			}
			st.loadReportWithOpts(true)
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
			} else if st.hasLoadedSig.Peek() && !st.inFlight && !st.loadingSig.Peek() {
				// 因为设置页关闭后会保活隐藏态，重新切回时须在后台静默重拉最新账本，避免停留在首次打开时的旧快照。
				st.loadReportWithOpts(true)
			}
			st.scheduleAutoRefresh()
		})
	}

	// 因为构建体内严禁同步写 Signal 或派发同步回调，所以首屏查询通过 c.Post 在首帧后安全发起。
	if v.Call != nil && st.isShown() && c != nil {
		c.Post(func() {
			if !st.disposed && st.isShown() {
				st.loadReport()
			}
		})
	}

	modeMemo := ui.NewMemo(func() contentMode {
		if st.slowSkeletonSig.Get() {
			return modeInitialLoading
		}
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

	ui.Column().Key("usage-settings-body").Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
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

		ui.Box().Key("usage-content-stage").Style(s.Width(s.Fill), s.Position(s.Relative)).Children(func() {
			ui.DynamicOn(modeMemo.Get, func(mode contentMode) {
				switch mode {
				case modeInitialLoading:
					buildUsageSkeleton(r, "usage-loading-skeleton")
				case modeEmpty:
					feedback.EmptyState(feedback.EmptySpec{
						Key:      "usage-empty-state",
						Icon:     icons.BarChart3,
						Title:    func() string { return liveMsgs(c).UsageEmpty() },
						Subtitle: func() string { return liveMsgs(c).UsagePluginDesc() },
					})
				case modeData:
					ui.Column().Key("usage-content-panels").Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
						buildKPIGridSection(st, c)
						buildStackedChartCard(st, c)
						buildDonutChartsRow(st, c)
						buildCacheMissCard(st, c)
						buildHeatmapCard(st, c)
					})
				}
			})
			buildSkeletonCrossFadeOverlay(r, modeMemo.Get)
		})
	})
}
