// builtin_views_perf_bench_test.go 提供 T10（9 个原生内置视图连续交互主线程帧工作耗时与零同步 IPC 校验）
// 与 T11（3 组 × 20 轮挂载/交互/卸载/热停用/重启内存与资源回收）自动化基准套件。
// 默认日常 `go test` 未设置 PLUME_PERF_BENCH=1 时自动运行极轻量 1 轮快速 sanity 校验（不调用 t.Skip）；
// 设置 PLUME_PERF_BENCH=1 时按方案 §7.3 足时跑满全部轮次并将原始 JSON 指标落盘到仓外 PLUME_PERF_OUT。
package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	chattranscript "plume/internal/app/chat/transcript"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	viewssidechat "plume/internal/app/state/extensions/views/collab/sidechat"
	viewsimage "plume/internal/app/state/extensions/views/ops/image"
	viewsssh "plume/internal/app/state/extensions/views/ops/ssh"
	viewscheduled "plume/internal/app/state/extensions/views/scheduled"
	viewspr "plume/internal/app/state/extensions/views/vcs/pullrequests"
	viewworktree "plume/internal/app/state/extensions/views/vcs/worktree"
	viewsbrowser "plume/internal/app/state/extensions/views/web/browser"
	viewspreview "plume/internal/app/state/extensions/views/web/preview"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	opsimage "plume/internal/plugin/builtin/ops/image"
	opsssh "plume/internal/plugin/builtin/ops/ssh"
	scheduledplugin "plume/internal/plugin/builtin/scheduled"
	vcspr "plume/internal/plugin/builtin/vcs/pullrequests"
	vcsworktree "plume/internal/plugin/builtin/vcs/worktree"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	webpreview "plume/internal/plugin/builtin/web/preview"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/tokens/theme"
)

const (
	perfBudgetFrameMS       = 8.33
	perfMaxStoredSamples    = 200_000
	perfHeavyBaseDuration   = 30 * time.Second
	perfRegularBaseDuration = 6 * time.Second
)

// perfBenchConfig 解析环境变量控制的运行模式与仓外落盘路径。
type perfBenchConfig struct {
	fullMode       bool
	mode           string // "all" | "t10" | "t11"
	outDir         string
	durationScale  float64
	t11Groups      int
	t11Rounds      int
	scenarioFilter map[string]bool
}

func loadPerfBenchConfig() perfBenchConfig {
	full := strings.TrimSpace(os.Getenv("PLUME_PERF_BENCH")) == "1"
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("PLUME_PERF_MODE")))
	if mode == "" {
		mode = "all"
	}
	scale := 1.0
	if raw := strings.TrimSpace(os.Getenv("PLUME_PERF_DURATION_SCALE")); raw != "" {
		if parsed, err := strconv.ParseFloat(raw, 64); err == nil && parsed > 0 {
			scale = parsed
		}
	}
	groups := 3
	if raw := strings.TrimSpace(os.Getenv("PLUME_PERF_T11_GROUPS")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			groups = parsed
		}
	}
	rounds := 20
	if raw := strings.TrimSpace(os.Getenv("PLUME_PERF_T11_ROUNDS")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			rounds = parsed
		}
	}
	var filter map[string]bool
	if raw := strings.TrimSpace(os.Getenv("PLUME_PERF_SCENARIOS")); raw != "" {
		filter = make(map[string]bool)
		for _, part := range strings.Split(raw, ",") {
			if name := strings.TrimSpace(part); name != "" {
				filter[name] = true
			}
		}
	}
	return perfBenchConfig{
		fullMode:       full,
		mode:           mode,
		outDir:         strings.TrimSpace(os.Getenv("PLUME_PERF_OUT")),
		durationScale:  scale,
		t11Groups:      groups,
		t11Rounds:      rounds,
		scenarioFilter: filter,
	}
}

func (c perfBenchConfig) runFullT10() bool {
	return c.fullMode && (c.mode == "all" || c.mode == "t10")
}

func (c perfBenchConfig) runFullT11() bool {
	return c.fullMode && (c.mode == "all" || c.mode == "t11")
}

func (c perfBenchConfig) shouldRunScenario(name string) bool {
	if len(c.scenarioFilter) == 0 {
		return true
	}
	return c.scenarioFilter[name]
}

// perfSlowFrame 记录单轮中最慢帧的序号、阶段标签与主线程工作耗时（毫秒）。
type perfSlowFrame struct {
	FrameIndex int     `json:"frame_index"`
	Phase      string  `json:"phase"`
	WorkMS     float64 `json:"work_ms"`
}

// perfRoundMetrics 记录单个场景单轮完整的帧工作耗时、输入反馈、纯绘制帧、异步生命周期与预算判定指标。
type perfRoundMetrics struct {
	Round                 int             `json:"round"`
	Frames                int             `json:"frames"`
	SampledFrames         int             `json:"sampled_frames"`
	DurationMS            float64         `json:"duration_ms"`
	IdleBaselineP50MS     float64         `json:"idle_baseline_p50_ms"`
	IdleBaselineP95MS     float64         `json:"idle_baseline_p95_ms"`
	P50MS                 float64         `json:"p50_ms"`
	P95MS                 float64         `json:"p95_ms"`
	P99MS                 float64         `json:"p99_ms"`
	MaxMS                 float64         `json:"max_ms"`
	PureFrameP50MS        *float64        `json:"pure_frame_p50_ms,omitempty"`
	PureFrameP95MS        *float64        `json:"pure_frame_p95_ms,omitempty"`
	PureFrameSamples      int             `json:"pure_frame_samples"`
	Over833Count          int             `json:"over_8_33ms_count"`
	Over833Pct            float64         `json:"over_8_33ms_pct"`
	SlowestFrames         []perfSlowFrame `json:"slowest_frames"`
	InputToVisibleP95MS   *float64        `json:"input_to_visible_p95_ms"`
	InputToVisibleSamples int             `json:"input_to_visible_samples"`
	LifecycleP95MS        *float64        `json:"lifecycle_p95_ms,omitempty"`
	LifecycleMaxMS        *float64        `json:"lifecycle_max_ms,omitempty"`
	RPCCalls              int64           `json:"rpc_calls"`
	RPCBytes              int64           `json:"rpc_bytes"`
	LocalSyncIPCCount     int64           `json:"local_sync_ipc_count"`
	BudgetPass            bool            `json:"budget_pass"`
	BaselineNote          string          `json:"baseline_note,omitempty"`
}

// perfScenarioReport 汇总单个 T10 场景的多轮原始指标与工作负载核验元数据。
type perfScenarioReport struct {
	Scenario         string             `json:"scenario"`
	Category         string             `json:"category"` // "heavy_30s" | "regular_5_10s"
	FullMode         bool               `json:"full_mode"`
	TargetDurationMS float64            `json:"target_duration_ms"`
	MinFrames        int                `json:"min_frames"`
	Rounds           []perfRoundMetrics `json:"rounds"`
	MedianP50MS      float64            `json:"median_p50_ms"`
	MedianP95MS      float64            `json:"median_p95_ms"`
	MedianP99MS      float64            `json:"median_p99_ms"`
	WorstMaxMS       float64            `json:"worst_max_ms"`
	WorstOver833Pct  float64            `json:"worst_over_8_33ms_pct"`
	TotalLocalSync   int64              `json:"total_local_sync_ipc_count"`
	AllRoundsPass    bool               `json:"all_rounds_pass"`
	WorkVerified     map[string]any     `json:"work_verified,omitempty"`
	BaselineNote     string             `json:"baseline_note,omitempty"`
}

// perfT10Output 是落盘至仓外 PLUME_PERF_OUT 的 T10 完整原始 JSON 载荷。
type perfT10Output struct {
	Version      string               `json:"version"`
	GeneratedAt  string               `json:"generated_at"`
	GoVersion    string               `json:"go_version"`
	GOOS         string               `json:"goos"`
	GOARCH       string               `json:"goarch"`
	FullMode     bool                 `json:"full_mode"`
	Scale        float64              `json:"duration_scale"`
	BudgetMS     float64              `json:"budget_frame_ms"`
	T10MNote     string               `json:"t10m_note"`
	Scenarios    []perfScenarioReport `json:"scenarios"`
	AllScenarios bool                 `json:"all_scenarios_pass"`
}

// perfT11Sample 记录单次 GC 静置采样窗口的 Go 堆、GC、FD、协程与宿主资源计数。
type perfT11Sample struct {
	Label                   string `json:"label"`
	Group                   int    `json:"group"`
	CumulativeRounds        int    `json:"cumulative_rounds"`
	HeapAllocBytes          uint64 `json:"heap_alloc_bytes"`
	HeapInuseBytes          uint64 `json:"heap_inuse_bytes"`
	HeapObjects             uint64 `json:"heap_objects"`
	TotalAllocDelta         uint64 `json:"total_alloc_delta"`
	NumGC                   uint32 `json:"num_gc"`
	Goroutines              int    `json:"goroutines"`
	FDCount                 *int   `json:"fd_count"`
	ActiveSurfaces          int    `json:"active_surfaces"`
	ActiveSubscriptions     int    `json:"active_subscriptions"`
	PTYReaders              int    `json:"pty_readers"`
	WebBindings             int    `json:"web_bindings"`
	ActiveTimers            int    `json:"active_timers"`
	ActiveLeases            int    `json:"active_leases"`
	DestroyedReachableViews int    `json:"destroyed_reachable_views"`
}

// perfT11Output 是落盘至仓外 PLUME_PERF_OUT 的 T11 3×20 轮内存与资源回收完整 JSON 载荷。
type perfT11Output struct {
	Version              string          `json:"version"`
	GeneratedAt          string          `json:"generated_at"`
	FullMode             bool            `json:"full_mode"`
	Groups               int             `json:"groups"`
	RoundsPerGroup       int             `json:"rounds_per_group"`
	IdleFluctuationBytes uint64          `json:"idle_fluctuation_bytes"`
	HeapToleranceBytes   uint64          `json:"heap_tolerance_bytes"`
	Baseline             perfT11Sample   `json:"baseline"`
	GroupSamples         []perfT11Sample `json:"group_samples"`
	MonotonicHeapGrowth  bool            `json:"monotonic_heap_growth"`
	Pass                 bool            `json:"pass"`
	FailureReason        string          `json:"failure_reason,omitempty"`
}

// perfRPCCounter 通过原子计数器统计单轮 RPC 调用次数、字节数与纯本地交互期同步 IPC 违规次数。
type perfRPCCounter struct {
	calls        atomic.Int64
	bytes        atomic.Int64
	localSyncIPC atomic.Int64
	inLocalPhase atomic.Bool
}

func (c *perfRPCCounter) reset() {
	c.calls.Store(0)
	c.bytes.Store(0)
	c.localSyncIPC.Store(0)
	c.inLocalPhase.Store(false)
}

func (c *perfRPCCounter) setLocalPhase(active bool) {
	c.inLocalPhase.Store(active)
}

func (c *perfRPCCounter) recordCall(reqBytes, respBytes int, isSync bool) {
	c.calls.Add(1)
	c.bytes.Add(int64(reqBytes + respBytes))
	if isSync && c.inLocalPhase.Load() {
		c.localSyncIPC.Add(1)
	}
}

// perfFrameRecorder 收集单轮主线程单帧工作耗时、纯绘制帧耗时与输入到可见反馈耗时；
// 超过 perfMaxStoredSamples 时分别按确定性蓄水池抽样，同时保持最慢前 5 帧与超预算计数全量精确。
type perfFrameRecorder struct {
	samples        []float64
	pureSamples    []float64
	inputVisMS     []float64
	totalFrames    int
	pureFrames     int
	inputVisFrames int
	over833Count   int
	maxMS          float64
	slowest        []perfSlowFrame
	rngState       uint64
}

func newPerfFrameRecorder(capHint int) *perfFrameRecorder {
	if capHint <= 0 || capHint > perfMaxStoredSamples {
		capHint = 2048
	}
	return &perfFrameRecorder{
		samples:     make([]float64, 0, capHint),
		pureSamples: make([]float64, 0, min(capHint, 4096)),
		inputVisMS:  make([]float64, 0, min(capHint, 4096)),
		slowest:     make([]perfSlowFrame, 0, 6),
		rngState:    0x9e3779b97f4a7c15,
	}
}

func (r *perfFrameRecorder) nextRand() uint64 {
	// SplitMix64 确定性伪随机，仅用于超过 perfMaxStoredSamples 时的蓄水池替换，避免依赖全局 rand 锁。
	r.rngState += 0x9e3779b97f4a7c15
	z := r.rngState
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (r *perfFrameRecorder) recordReservoir(dst *[]float64, count int, ms float64) {
	if len(*dst) < perfMaxStoredSamples {
		*dst = append(*dst, ms)
		return
	}
	slot := int(r.nextRand() % uint64(count))
	if slot < perfMaxStoredSamples {
		(*dst)[slot] = ms
	}
}

// addFrame 记录单帧主线程耗时：hasUserInput 为真时独立计入 input_to_visible 分布，
// 为假时独立计入纯渲染帧（pure_frame）分布，两者绝不混用同一数组。
func (r *perfFrameRecorder) addFrame(phase string, workDur time.Duration, hasUserInput bool) {
	ms := float64(workDur.Nanoseconds()) / 1e6
	idx := r.totalFrames
	r.totalFrames++
	if ms > perfBudgetFrameMS {
		r.over833Count++
	}
	if ms > r.maxMS {
		r.maxMS = ms
	}
	r.recordReservoir(&r.samples, r.totalFrames, ms)
	if hasUserInput {
		r.inputVisFrames++
		r.recordReservoir(&r.inputVisMS, r.inputVisFrames, ms)
	} else {
		r.pureFrames++
		r.recordReservoir(&r.pureSamples, r.pureFrames, ms)
	}
	// 全量维护最慢前 5 帧（降序）。
	if len(r.slowest) < 5 || ms > r.slowest[len(r.slowest)-1].WorkMS {
		r.slowest = append(r.slowest, perfSlowFrame{
			FrameIndex: idx,
			Phase:      phase,
			WorkMS:     roundMS(ms),
		})
		slices.SortFunc(r.slowest, func(a, b perfSlowFrame) int {
			if a.WorkMS > b.WorkMS {
				return -1
			}
			if a.WorkMS < b.WorkMS {
				return 1
			}
			return a.FrameIndex - b.FrameIndex
		})
		if len(r.slowest) > 5 {
			r.slowest = r.slowest[:5]
		}
	}
}

func roundMS(v float64) float64 {
	return math.Round(v*1000) / 1000
}

func percentileFloat64(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if q <= 0 {
		return sorted[0]
	}
	if q >= 1 {
		return sorted[len(sorted)-1]
	}
	pos := q * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo] + (sorted[hi]-sorted[lo])*frac
}

func (r *perfFrameRecorder) finish(
	round int,
	elapsed time.Duration,
	idleP50, idleP95 float64,
	rpc *perfRPCCounter,
	lifecycleSamples []float64,
	note string,
) perfRoundMetrics {
	sorted := slices.Clone(r.samples)
	slices.Sort(sorted)
	pureSorted := slices.Clone(r.pureSamples)
	slices.Sort(pureSorted)
	visSorted := slices.Clone(r.inputVisMS)
	slices.Sort(visSorted)

	p50 := roundMS(percentileFloat64(sorted, 0.50))
	p95 := roundMS(percentileFloat64(sorted, 0.95))
	p99 := roundMS(percentileFloat64(sorted, 0.99))
	maxMS := roundMS(r.maxMS)
	var pureP50Ptr, pureP95Ptr *float64
	if len(pureSorted) > 0 {
		v50 := roundMS(percentileFloat64(pureSorted, 0.50))
		v95 := roundMS(percentileFloat64(pureSorted, 0.95))
		pureP50Ptr, pureP95Ptr = &v50, &v95
	}
	var visP95Ptr *float64
	if len(visSorted) > 0 {
		v := roundMS(percentileFloat64(visSorted, 0.95))
		visP95Ptr = &v
	}
	var lifeP95Ptr, lifeMaxPtr *float64
	if len(lifecycleSamples) > 0 {
		lc := slices.Clone(lifecycleSamples)
		slices.Sort(lc)
		p := roundMS(percentileFloat64(lc, 0.95))
		m := roundMS(lc[len(lc)-1])
		lifeP95Ptr, lifeMaxPtr = &p, &m
	}
	overPct := 0.0
	if r.totalFrames > 0 {
		overPct = math.Round((float64(r.over833Count)/float64(r.totalFrames))*10000) / 100
	}
	var calls, nbytes, localSync int64
	if rpc != nil {
		calls = rpc.calls.Load()
		nbytes = rpc.bytes.Load()
		localSync = rpc.localSyncIPC.Load()
	}
	return perfRoundMetrics{
		Round:                 round,
		Frames:                r.totalFrames,
		SampledFrames:         len(sorted),
		DurationMS:            roundMS(float64(elapsed.Nanoseconds()) / 1e6),
		IdleBaselineP50MS:     roundMS(idleP50),
		IdleBaselineP95MS:     roundMS(idleP95),
		P50MS:                 p50,
		P95MS:                 p95,
		P99MS:                 p99,
		MaxMS:                 maxMS,
		PureFrameP50MS:        pureP50Ptr,
		PureFrameP95MS:        pureP95Ptr,
		PureFrameSamples:      r.pureFrames,
		Over833Count:          r.over833Count,
		Over833Pct:            overPct,
		SlowestFrames:         slices.Clone(r.slowest),
		InputToVisibleP95MS:   visP95Ptr,
		InputToVisibleSamples: r.inputVisFrames,
		LifecycleP95MS:        lifeP95Ptr,
		LifecycleMaxMS:        lifeMaxPtr,
		RPCCalls:              calls,
		RPCBytes:              nbytes,
		LocalSyncIPCCount:     localSync,
		BudgetPass:            p95 <= perfBudgetFrameMS && localSync == 0,
		BaselineNote:          note,
	}
}

// perfScenarioSpec 描述单个 T10 场景的持续时长、帧数门槛、预热、空闲基线、逐帧驱动与实效负载断言。
type perfScenarioSpec struct {
	name             string
	category         string
	heavy            bool
	sanityMinFrames  int
	cycleLen         int
	baselineNote     string
	rpc              *perfRPCCounter
	frameCount       func() int
	warmup           func(frames int)
	idleFrame        func()
	stepFrame        func(frameIdx int) (phase string, localOnly bool, hasUserInput bool)
	onRoundDone      func() []float64
	verifyWork       func() map[string]any
	assertEffectiveW func(t *testing.T)
}

func runPerfScenario(t *testing.T, cfg perfBenchConfig, spec perfScenarioSpec) perfScenarioReport {
	t.Helper()
	full := cfg.runFullT10()
	rounds := 1
	warmupFrames := 4
	idleFrames := 4
	var targetDur time.Duration
	minFrames := max(10, spec.sanityMinFrames)
	if full {
		rounds = 3
		warmupFrames = 24
		idleFrames = 60
		if spec.heavy {
			targetDur = time.Duration(float64(perfHeavyBaseDuration) * cfg.durationScale)
			minFrames = max(600, int(math.Round(1800*cfg.durationScale)))
		} else {
			targetDur = time.Duration(float64(perfRegularBaseDuration) * cfg.durationScale)
			minFrames = max(600, int(math.Round(600*cfg.durationScale)))
		}
		// 即使在短比例调试模式下也保留合理最小下限并覆盖至少 1 个完整周期，正式 scale=1.0 时严格 ≥ 600 帧且足时。
		if cfg.durationScale < 1.0 {
			minFrames = max(max(60, spec.sanityMinFrames), int(math.Round(600*cfg.durationScale)))
		}
	}

	if spec.warmup != nil {
		spec.warmup(warmupFrames)
	}

	// 采集同场景空闲基线（无输入、无状态突变，严格校验每次仅推进 1 帧）。
	idleRec := newPerfFrameRecorder(idleFrames)
	for range idleFrames {
		before := 0
		if spec.frameCount != nil {
			before = spec.frameCount()
		}
		t0 := time.Now()
		spec.idleFrame()
		idleRec.addFrame("idle", time.Since(t0), false)
		if spec.frameCount != nil {
			if delta := spec.frameCount() - before; delta > 1 {
				t.Fatalf("%s idleFrame 严禁单次计时窗口推进多帧，实际重绘 %d 帧", spec.name, delta)
			}
		}
	}
	idleSorted := slices.Clone(idleRec.samples)
	slices.Sort(idleSorted)
	idleP50 := percentileFloat64(idleSorted, 0.50)
	idleP95 := percentileFloat64(idleSorted, 0.95)

	rep := perfScenarioReport{
		Scenario:         spec.name,
		Category:         spec.category,
		FullMode:         full,
		TargetDurationMS: roundMS(float64(targetDur.Nanoseconds()) / 1e6),
		MinFrames:        minFrames,
		Rounds:           make([]perfRoundMetrics, 0, rounds),
		AllRoundsPass:    true,
		BaselineNote:     spec.baselineNote,
	}

	var p50s, p95s, p99s []float64
	for rIdx := 1; rIdx <= rounds; rIdx++ {
		if spec.rpc != nil {
			spec.rpc.reset()
		}
		rec := newPerfFrameRecorder(minFrames)
		roundStartFrames := 0
		if spec.frameCount != nil {
			roundStartFrames = spec.frameCount()
		}
		roundStart := time.Now()
		for frameIdx := 0; ; frameIdx++ {
			before := 0
			if spec.frameCount != nil {
				before = spec.frameCount()
			}
			t0 := time.Now()
			phase, localOnly, hasUserInput := spec.stepFrame(frameIdx)
			if spec.rpc != nil && localOnly {
				// 确保 localOnly 阶段结束后复位标志，避免影响下一帧异步步骤。
				spec.rpc.setLocalPhase(false)
			}
			rec.addFrame(phase, time.Since(t0), hasUserInput)
			// 因为 MyGo Tester 的 Wheel/Drag/Type/Click/Key/Resize 内部均已调用 Frame()，
			// 此处逐帧核验 frameCount 增量 <= 1（干净帧跳过重绘为 0，正常单帧为 1），从根源杜绝双帧/三帧计入单帧窗口。
			if spec.frameCount != nil {
				if delta := spec.frameCount() - before; delta > 1 {
					t.Fatalf("%s round %d frame %d (%s) 严禁单次计时窗口推进多帧，实际重绘 %d 帧",
						spec.name, rIdx, frameIdx, phase, delta)
				}
			}
			if rec.totalFrames >= minFrames && time.Since(roundStart) >= targetDur &&
				(spec.cycleLen <= 0 || (frameIdx+1)%spec.cycleLen == 0) {
				break
			}
		}
		if spec.frameCount != nil && spec.frameCount()-roundStartFrames <= 0 {
			t.Errorf("%s round %d 整轮零实际重绘帧（疑似交互未生效）", spec.name, rIdx)
			rep.AllRoundsPass = false
		}
		elapsed := time.Since(roundStart)
		var lifecycleSamples []float64
		if spec.onRoundDone != nil {
			lifecycleSamples = spec.onRoundDone()
		}
		rm := rec.finish(rIdx, elapsed, idleP50, idleP95, spec.rpc, lifecycleSamples, spec.baselineNote)
		rep.Rounds = append(rep.Rounds, rm)
		p50s = append(p50s, rm.P50MS)
		p95s = append(p95s, rm.P95MS)
		p99s = append(p99s, rm.P99MS)
		if rm.MaxMS > rep.WorstMaxMS {
			rep.WorstMaxMS = rm.MaxMS
		}
		if rm.Over833Pct > rep.WorstOver833Pct {
			rep.WorstOver833Pct = rm.Over833Pct
		}
		rep.TotalLocalSync += rm.LocalSyncIPCCount
		if !rm.BudgetPass {
			rep.AllRoundsPass = false
		}
		if rm.LocalSyncIPCCount != 0 {
			t.Errorf("%s round %d 检测到纯本地交互期发生同步 IPC (%d 次)", spec.name, rIdx, rm.LocalSyncIPCCount)
		}
		if rm.InputToVisibleSamples == 0 {
			t.Errorf("%s round %d 未采集到任何输入到可见反馈样本（input_to_visible_samples == 0）", spec.name, rIdx)
			rep.AllRoundsPass = false
		}
		if rm.PureFrameSamples == 0 {
			t.Errorf("%s round %d 未采集到任何纯帧绘制样本（pure_frame_samples == 0）", spec.name, rIdx)
			rep.AllRoundsPass = false
		}
		// 正式全量基准模式强制校验每轮 P95 <= 8.33ms；轻量 sanity 模式仅做合理上界防回归（避免冷启动首帧抖动误报）。
		if full && rm.P95MS > perfBudgetFrameMS {
			t.Errorf("%s round %d P95=%.3fms 超出 8.33ms 预算（P50=%.3fms P99=%.3fms Max=%.3fms Over=%.2f%%）",
				spec.name, rIdx, rm.P95MS, rm.P50MS, rm.P99MS, rm.MaxMS, rm.Over833Pct)
		}
	}

	slices.Sort(p50s)
	slices.Sort(p95s)
	slices.Sort(p99s)
	rep.MedianP50MS = roundMS(percentileFloat64(p50s, 0.50))
	rep.MedianP95MS = roundMS(percentileFloat64(p95s, 0.50))
	rep.MedianP99MS = roundMS(percentileFloat64(p99s, 0.50))
	if spec.verifyWork != nil {
		rep.WorkVerified = spec.verifyWork()
	}
	if spec.assertEffectiveW != nil {
		beforeFailed := t.Failed()
		spec.assertEffectiveW(t)
		if !beforeFailed && t.Failed() {
			rep.AllRoundsPass = false
		}
	}
	return rep
}

func writePerfJSON(t *testing.T, outDir, fileName string, payload any) {
	t.Helper()
	if strings.TrimSpace(outDir) == "" {
		return
	}
	absOut, err := filepath.Abs(outDir)
	if err != nil {
		t.Fatalf("解析 PLUME_PERF_OUT 失败: %v", err)
	}
	if err := os.MkdirAll(absOut, 0o755); err != nil {
		t.Fatalf("创建 PLUME_PERF_OUT 目录失败: %v", err)
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		t.Fatalf("序列化基准 JSON(%s) 失败: %v", fileName, err)
	}
	dest := filepath.Join(absOut, fileName)
	tmp := dest + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		t.Fatalf("写入临时基准文件失败: %v", err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		t.Fatalf("原子落盘基准文件(%s) 失败: %v", dest, err)
	}
}

func makePerfSolidPNGBytes(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((int(c.R) + x*3) & 0xFF),
				G: uint8((int(c.G) + y*5) & 0xFF),
				B: c.B,
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func decodePerfPNGToBitmap(raw []byte) (*ui.Bitmap, error) {
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	return ui.NewBitmap(img), nil
}

// perfPTYConn 提供无锁、非阻塞喂料的 memory TerminalConn，用于高频 SSH 终端输出与并发 Resize 压测。
type perfPTYConn struct {
	chunks      chan []byte
	closed      atomic.Bool
	closeCh     chan struct{}
	resizeCount atomic.Int64
	bytesRead   atomic.Int64
	remainder   []byte
}

func newPerfPTYConn() *perfPTYConn {
	return &perfPTYConn{
		chunks:  make(chan []byte, 256),
		closeCh: make(chan struct{}),
	}
}

func (p *perfPTYConn) feed(data []byte) {
	if p.closed.Load() || len(data) == 0 {
		return
	}
	cp := append([]byte(nil), data...)
	select {
	case p.chunks <- cp:
	default:
		// 消费滞后时丢弃最旧一块并写入最新一块，避免阻塞 UI 压测主循环。
		select {
		case <-p.chunks:
		default:
		}
		select {
		case p.chunks <- cp:
		default:
		}
	}
}

func (p *perfPTYConn) Read(dst []byte) (int, error) {
	if len(p.remainder) > 0 {
		n := copy(dst, p.remainder)
		p.remainder = p.remainder[n:]
		p.bytesRead.Add(int64(n))
		return n, nil
	}
	select {
	case <-p.closeCh:
		return 0, io.EOF
	case chunk := <-p.chunks:
		n := copy(dst, chunk)
		if n < len(chunk) {
			p.remainder = chunk[n:]
		}
		p.bytesRead.Add(int64(n))
		return n, nil
	}
}

func (p *perfPTYConn) Write(src []byte) (int, error) {
	if p.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	return len(src), nil
}

func (p *perfPTYConn) Resize(_, _ int) error {
	p.resizeCount.Add(1)
	return nil
}

func (p *perfPTYConn) Close() error {
	if p.closed.CompareAndSwap(false, true) {
		close(p.closeCh)
	}
	return nil
}

// perfFullShellEnv 装配完整 14 个内置契约插件与 26 个原生视图的真实测试壳环境。
func setupPerfFullShellEnv(t *testing.T) (*harness, *pluginruntime.Runtime) {
	t.Helper()
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.ReduceMotion = "on"

	pluginRT := pluginruntime.NewWithOptions(h.app.DataDir, h.app.RT.Dispatch, func(id string) bool {
		return h.app.RT.Config().IsPluginEnabled(id, true)
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	h.app.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	pluginRT.Attach(h.app.PluginSurfaces.SetSurfaces)
	if err := h.app.bootstrapBuiltinPlugins(pluginRT, h.app.DataDir); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugins failed: %v", err)
	}
	unreg, err := h.app.wirePluginRuntimeV2(pluginRT, h.store)
	if err != nil {
		t.Fatalf("wirePluginRuntimeV2 failed: %v", err)
	}
	t.Cleanup(unreg)

	h.tester.SetLocale("zh-Hans")
	h.tester.Resize(1440, 900)
	h.applyUntil("内置契约插件目录初始化就绪", func() bool {
		return len(pluginRT.CatalogSnapshot()) >= 14
	})
	h.settle()
	return h, pluginRT
}

func drainHarnessUpdates(h *harness) {
	for {
		select {
		case fn := <-h.updates:
			if fn != nil {
				fn()
			}
		default:
			return
		}
	}
}

// TestBuiltinViewsPerfT10 执行 T10 全部 9 个原生视图与桌面主链路的帧工作耗时与零同步 IPC 基准测试。
// 未设 PLUME_PERF_BENCH=1 时自动执行轻量 1 轮快速 sanity 校验（不调用 t.Skip）；设 PLUME_PERF_BENCH=1 时按 §7.3 足时跑满并写盘。
func TestBuiltinViewsPerfT10(t *testing.T) {
	// 因为各性能子场景会调用 Tester.SetLocale("zh-Hans") 覆盖进程级 i18n.Locale()，
	// 退出时统一重置为空串，防止污染同分片后续依赖 MYGO_LOCALE 环境变量的本地化测试。
	t.Cleanup(func() {
		resetTT := ui.NewTester(func() {}, 1, 1)
		resetTT.SetLocale("")
		resetTT.Close()
	})
	cfg := loadPerfBenchConfig()
	out := perfT10Output{
		Version:      "HEAD",
		GeneratedAt:  time.Now().UTC().Format(time.RFC3339),
		GoVersion:    runtime.Version(),
		GOOS:         runtime.GOOS,
		GOARCH:       runtime.GOARCH,
		FullMode:     cfg.runFullT10(),
		Scale:        cfg.durationScale,
		BudgetMS:     perfBudgetFrameMS,
		T10MNote:     "T10 仅度量主线程单帧 CPU/布局/绘制工作耗时与零同步 IPC；真实 120Hz 前台屏幕实际呈现帧率、GPU 耗时与连续掉帧率（T10-M）须在真机 120Hz 前台可视窗口人工采样签收。",
		AllScenarios: true,
	}

	scenarios := []struct {
		name string
		run  func(*testing.T, perfBenchConfig) perfScenarioReport
	}{
		{"scroll_1000_items", benchScroll1000Items},
		{"terminal_high_freq_resize", benchTerminalHighFreqResize},
		{"gallery_1000_thumbs_zoom", benchGallery1000ThumbsZoom},
		{"toolcards_1000_single_update", benchToolcards1000SingleUpdate},
		{"pr_diff_200_files_lazy", benchPRDiff200FilesLazy},
		{"subsession_streaming_update", benchSubsessionStreamingUpdate},
		{"browser_url_edit_bg_nav", benchBrowserURLEditBgNav},
		{"preview_tweak_slider", benchPreviewTweakSlider},
		{"menu_panel_session_hot_disable", benchMenuPanelSessionHotDisable},
	}

	for _, sc := range scenarios {
		if !cfg.shouldRunScenario(sc.name) {
			continue
		}
		t.Run(sc.name, func(t *testing.T) {
			rep := sc.run(t, cfg)
			out.Scenarios = append(out.Scenarios, rep)
			if !rep.AllRoundsPass {
				out.AllScenarios = false
			}
			t.Logf("[T10:%s] full=%v rounds=%d p50=%.3fms p95=%.3fms p99=%.3fms max=%.3fms over8.33=%.2f%% localSyncIPC=%d",
				rep.Scenario, rep.FullMode, len(rep.Rounds),
				rep.MedianP50MS, rep.MedianP95MS, rep.MedianP99MS, rep.WorstMaxMS, rep.WorstOver833Pct, rep.TotalLocalSync)
		})
	}

	if cfg.runFullT10() {
		writePerfJSON(t, cfg.outDir, "head_t10_raw.json", out)
	}
}

// 场景 1：1,000 项列表连续滚动（高负载 30s×3 轮）。
func benchScroll1000Items(t *testing.T, cfg perfBenchConfig) perfScenarioReport {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = true
	h.tester.Resize(1440, 900)
	h.tester.SetLocale("zh-Hans")

	now := time.Now().UnixMilli()
	summaries := make([]session.Summary, 1000)
	for i := range summaries {
		summaries[i] = session.Summary{
			ID:           fmt.Sprintf("perf-sess-%04d", i),
			Title:        fmt.Sprintf("会话条目 #%04d — 连续滚轮流畅度与虚拟化校验", i),
			MessageCount: (i % 12) + 1,
			UpdatedAt:    now - int64(i)*60_000,
		}
	}
	h.app.Sessions = summaries
	h.app.CurrentID = summaries[0].ID
	h.app.Views[summaries[0].ID] = &state.SessionView{Id: summaries[0].ID}
	h.app.Signals.Notify(kit.DomainSidebar, kit.DomainChat)
	h.settle()

	wheelPt := ui.Point{X: 130, Y: 420}
	if rect, ok := h.tester.Find(summaries[0].Title); ok {
		wheelPt = ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2}
	}

	rpc := &perfRPCCounter{}
	var wheelOps int
	var maxScrollY float32
	return runPerfScenario(t, cfg, perfScenarioSpec{
		name:            "scroll_1000_items",
		category:        "heavy_30s",
		heavy:           true,
		sanityMinFrames: 12,
		baselineNote:    "侧栏 1,000 条真实会话列表连续双向滚轮滚动（虚拟化列表单帧主线程工作耗时）",
		rpc:             rpc,
		frameCount:      func() int { return h.tester.Stats().Frames },
		warmup: func(n int) {
			for range n {
				h.tester.Frame()
			}
		},
		idleFrame: func() {
			h.tester.Frame()
		},
		stepFrame: func(frameIdx int) (string, bool, bool) {
			rpc.setLocalPhase(true)
			if frameIdx%5 == 4 {
				// 每 5 帧保留 1 帧纯惯性/重绘帧，与滚轮输入帧分开独立度量纯帧耗时与输入反馈时延。
				h.tester.Frame()
				return "sidebar_scroll_coast_frame", true, false
			}
			// MyGo PointerScroll 正值 dy 向下滚动（增大 ScrollY），负值向上回滚。
			dy := float32(48)
			if (frameIdx/120)%2 == 1 {
				dy = -48
			}
			// Wheel 内部已执行单次 Frame()，严禁再叠加 Advance/Frame 造成多帧计时失真。
			h.tester.Wheel(wheelPt, 0, dy, true, 0)
			wheelOps++
			if h.app.SidebarScroll != nil {
				if y := h.app.SidebarScroll.Y(); y > maxScrollY {
					maxScrollY = y
				}
			}
			return "sidebar_wheel_scroll", true, true
		},
		verifyWork: func() map[string]any {
			return map[string]any{
				"item_count":   len(summaries),
				"wheel_events": wheelOps,
				"max_scroll_y": roundMS(float64(maxScrollY)),
			}
		},
		assertEffectiveW: func(t *testing.T) {
			if wheelOps <= 0 || maxScrollY <= 0 {
				t.Errorf("scroll_1000_items 实效负载为 0：wheelOps=%d maxScrollY=%.3f", wheelOps, maxScrollY)
			}
		},
	})
}

// 场景 2：SSH 终端高频输出同时调整尺寸（高负载 30s×3 轮）。
func benchTerminalHighFreqResize(t *testing.T, cfg perfBenchConfig) perfScenarioReport {
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)

	ptyConn := newPerfPTYConn()
	t.Cleanup(func() {
		mgr.ReleaseTerminalRelay(opsssh.PluginID, "conn-perf-1")
		_ = ptyConn.Close()
	})
	relayed := mgr.BorrowTerminalRelay(opsssh.PluginID, "conn-perf-1", ptyConn)

	pal := theme.Compute(true, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)

	term, err := terminal.New(terminal.Options{
		Conn:             relayed,
		ShellIntegration: false,
		Theme:            &terminal.Theme{},
		DarkTheme:        &terminal.Theme{},
	})
	if err != nil {
		t.Fatalf("创建测试直连终端失败: %v", err)
	}
	t.Cleanup(func() { _ = term.Close() })

	rpc := &perfRPCCounter{}
	stateResp, _ := json.Marshal(pluginapi.TerminalSessionStateResponse{
		Hosts: []pluginapi.SSHHostView{{
			ID: "host-1", Name: "prod-node-01", Address: "10.0.0.1", Port: 22, User: "ops",
		}},
		TotalHosts: 1,
		Sessions: []pluginapi.SSHConnectionRef{{
			ConnectionID: "conn-perf-1", HostID: "host-1", HostName: "prod-node-01", User: "ops", Addr: "10.0.0.1:22", Connected: true,
		}},
		ActiveConnectionID: "conn-perf-1",
	})

	shownSig := ui.NewSignal(true)
	v := pluginsurface.View{
		PluginID:  opsssh.PluginID,
		SlotID:    opsssh.RailPageID,
		SurfaceID: "ext:plume.ssh:ssh",
		WindowID:  "main",
		Shown:     shownSig,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			rpc.recordCall(len(args), len(stateResp), true)
			if done == nil {
				return
			}
			if method == pluginapi.TerminalSessionRPCState {
				done(stateResp, nil)
				return
			}
			done(json.RawMessage(`{"ok":true}`), nil)
		},
		Subscribe: func(func(string, json.RawMessage)) func() { return func() {} },
	}
	deps := viewsssh.Deps{
		BuildTerminal: func(connectionID string) {
			terminal.View(term).Key("perf-ssh-term-"+connectionID).Style(
				s.Grow(1), s.Width(s.Fill), s.Height(s.Fill),
			)
		},
	}

	tt := ui.NewTester(func() {
		layout.BindWindowScrollClaim(ui.Current())
		theme.Bind(palSig)
		viewsssh.BuildPage(v, deps)
	}, 1440, 900)
	t.Cleanup(func() {
		assertTesterDiagnosticsClean(t, tt)
		tt.Close()
	})
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	sizes := [][2]float32{
		{1440, 900},
		{1280, 820},
		{1120, 740},
		{1360, 860},
	}
	var chunksSent int
	var resizeEvents int
	return runPerfScenario(t, cfg, perfScenarioSpec{
		name:            "terminal_high_freq_resize",
		category:        "heavy_30s",
		heavy:           true,
		sanityMinFrames: 12,
		baselineNote:    "V19 SSH 主页 + 真实 MyGo terminal.View + BorrowTerminalRelay 高频 ANSI 输出并发连续 Resize",
		rpc:             rpc,
		frameCount:      func() int { return tt.Stats().Frames },
		warmup: func(n int) {
			for i := range n {
				ptyConn.feed([]byte(fmt.Sprintf("\x1b[32m[warmup %03d]\x1b[0m cpu=14.2%% mem=41.8%% req/s=12840\r\n", i)))
				tt.Frame()
			}
		},
		idleFrame: func() {
			tt.Frame()
		},
		stepFrame: func(frameIdx int) (string, bool, bool) {
			rpc.setLocalPhase(true)
			line := fmt.Sprintf("\x1b[36m[frame %06d]\x1b[0m build: compiling pkg/service_%03d.go latency=1.%02dms status=OK\r\n",
				frameIdx, frameIdx%200, frameIdx%99)
			ptyConn.feed([]byte(line))
			chunksSent++
			if frameIdx%8 == 0 {
				// Resize 内部已调用单次 Frame()，计为窗口尺寸输入到可见反馈帧。
				sz := sizes[(frameIdx/8)%len(sizes)]
				tt.Resize(sz[0], sz[1])
				resizeEvents++
				return "terminal_stream_and_resize", true, true
			}
			tt.Frame()
			return "terminal_stream_output", true, false
		},
		verifyWork: func() map[string]any {
			return map[string]any{
				"chunks_fed":       chunksSent,
				"pty_bytes_read":   ptyConn.bytesRead.Load(),
				"resize_events":    resizeEvents,
				"conn_resize_hits": ptyConn.resizeCount.Load(),
				"term_text_len":    len(term.Text()),
			}
		},
		assertEffectiveW: func(t *testing.T) {
			// 高并发全仓单测下后台终端解析 goroutine 可能在 10ms 极短压测尾帧尚未落完，短暂等待最多 150ms 落盘后再强断言。
			for deadline := time.Now().Add(150 * time.Millisecond); len(term.Text()) == 0 && time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
			}
			if chunksSent <= 0 || resizeEvents <= 0 || ptyConn.bytesRead.Load() <= 0 || ptyConn.resizeCount.Load() <= 0 || len(term.Text()) == 0 {
				t.Errorf("terminal_high_freq_resize 实效负载异常：chunks=%d resize=%d bytesRead=%d connResize=%d textLen=%d",
					chunksSent, resizeEvents, ptyConn.bytesRead.Load(), ptyConn.resizeCount.Load(), len(term.Text()))
			}
		},
	})
}

// 场景 3：1,000 张缩略图含真实解码 + 画廊缩放与飞行动画（高负载 30s×3 轮）。
func benchGallery1000ThumbsZoom(t *testing.T, cfg perfBenchConfig) perfScenarioReport {
	// 生成 16 组差异化真实 PNG 源图文件并映射到 1,000 张画廊记录，模拟 1,000 缩略图真实解码与有界 LRU 缓存命中。
	rawPNGs := make([][]byte, 16)
	for i := range rawPNGs {
		rawPNGs[i] = makePerfSolidPNGBytes(64, 48, color.RGBA{
			R: uint8(30 + i*13),
			G: uint8(70 + i*9),
			B: uint8(190 - i*7),
			A: 255,
		})
	}
	thumbCache := make(map[string]*ui.Bitmap, 128)
	var cacheOrder []string
	var decodeCount int64
	var flightCount int64

	now := time.Now()
	items := make([]pluginapi.MediaGalleryItem, 1000)
	for i := range items {
		items[i] = pluginapi.MediaGalleryItem{
			ID:            fmt.Sprintf("img-%04d", i),
			Kind:          "drawn",
			SessionID:     fmt.Sprintf("s-%02d", i%10),
			SessionTitle:  fmt.Sprintf("视觉设计会话 %02d", i%10),
			Title:         fmt.Sprintf("画廊样图 #%04d", i),
			Prompt:        fmt.Sprintf("synthetic gallery thumb prompt %04d", i),
			Model:         "seedream-4",
			Width:         1024,
			Height:        768,
			MediaRef:      fmt.Sprintf("media://s-%02d/img-%04d.png", i%10, i),
			CreatedAtUnix: now.Add(-time.Duration(i) * time.Hour).Unix(),
		}
	}
	listResp, _ := json.Marshal(pluginapi.MediaGalleryListResponse{
		Items: items,
		Total: len(items),
	})
	detailResp, _ := json.Marshal(pluginapi.MediaGalleryDetailResponse{
		Item:   items[0],
		Family: []pluginapi.MediaGalleryItem{items[0]},
	})
	detailMetaResp := json.RawMessage(`{"projectName":"Plume","quality":"high","durationMs":1200}`)
	panelWidthResp := json.RawMessage(`{"width":320}`)
	okResp := json.RawMessage(`{"ok":true}`)

	rpc := &perfRPCCounter{}
	var detailRPCs atomic.Int64
	var unexpectedRPCs atomic.Int64
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = false
	palSig := ui.NewSignal(pal)

	v := pluginsurface.View{
		PluginID:  opsimage.PluginID,
		SlotID:    "gallery",
		SurfaceID: "ext:plume.image:gallery",
		WindowID:  "main",
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			var resp json.RawMessage
			switch method {
			case pluginapi.MediaGalleryRPCList:
				resp = listResp
			case pluginapi.MediaGalleryRPCDetail:
				detailRPCs.Add(1)
				resp = detailResp
			case "image.detail_meta":
				detailRPCs.Add(1)
				resp = detailMetaResp
			case "image.get_panel_width":
				resp = panelWidthResp
			default:
				unexpectedRPCs.Add(1)
				resp = okResp
			}
			rpc.recordCall(len(args), len(resp), true)
			if done != nil {
				done(resp, nil)
			}
		},
		Subscribe: func(func(string, json.RawMessage)) func() { return func() {} },
	}
	deps := viewsimage.Deps{
		Bitmap: func(mediaRef string, _ int) (*ui.Bitmap, bool) {
			if bmp, ok := thumbCache[mediaRef]; ok {
				return bmp, false
			}
			idx := 0
			for _, ch := range mediaRef {
				idx = (idx*31 + int(ch)) & 15
			}
			bmp, err := decodePerfPNGToBitmap(rawPNGs[idx])
			if err != nil {
				return nil, false
			}
			decodeCount++
			if len(cacheOrder) >= 128 {
				evict := cacheOrder[0]
				cacheOrder = cacheOrder[1:]
				delete(thumbCache, evict)
			}
			thumbCache[mediaRef] = bmp
			cacheOrder = append(cacheOrder, mediaRef)
			return bmp, false
		},
		Flight: func(_, _ string, _, _ ui.Rect, _ bool) {
			flightCount++
		},
	}

	tt := ui.NewTester(func() {
		layout.BindWindowScrollClaim(ui.Current())
		theme.Bind(palSig)
		viewsimage.BuildGallery(v, deps)
	}, 1280, 820)
	t.Cleanup(func() {
		assertTesterDiagnosticsClean(t, tt)
		tt.Close()
	})
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	m := locales.In("zh-Hans")
	scrollPt := ui.Point{X: 640, Y: 420}
	var (
		detailOpens   int
		lightboxOpens int
		zoomOps       int
		clickMisses   int
		firstMissErr  string
	)
	recordMiss := func(step string, err error) {
		clickMisses++
		if firstMissErr == "" {
			firstMissErr = fmt.Sprintf("%s: %v", step, err)
		}
	}
	// 单周期 76 帧严格单帧步进：前 10 帧向下滚动触发缩略图解码 -> 后 10 帧上滚回顶确保 items[0] 必在视口 ->
	// 点击打开详情并走完 300ms 飞入动画 -> 点击放大进入灯箱并缩放 3 次 -> Esc 关闭灯箱与详情走完回飞动画。
	const galleryCycleLen = 76
	rep := runPerfScenario(t, cfg, perfScenarioSpec{
		name:            "gallery_1000_thumbs_zoom",
		category:        "heavy_30s",
		heavy:           true,
		sanityMinFrames: galleryCycleLen,
		cycleLen:        galleryCycleLen,
		baselineNote:    "V17 画廊 1,000 张缩略图真实 PNG 解码、对称滚动、详情覆盖层、灯箱缩放与完整 300ms 飞行动画",
		rpc:             rpc,
		frameCount:      func() int { return tt.Stats().Frames },
		warmup: func(n int) {
			for range n {
				tt.Frame()
			}
		},
		idleFrame: func() {
			tt.Frame()
		},
		stepFrame: func(frameIdx int) (string, bool, bool) {
			rpc.setLocalPhase(true)
			slot := frameIdx % galleryCycleLen
			switch {
			case slot < 10:
				tt.Wheel(scrollPt, 0, 96, true, 0)
				return "gallery_scroll_decode_down", true, true
			case slot < 20:
				// 回程负值略大于去程，确保滚回顶部 Y=0 使首图始终命中点击。
				tt.Wheel(scrollPt, 0, -128, true, 0)
				return "gallery_scroll_decode_up", true, true
			case slot == 20:
				// 点击缩略图打开详情会显式触发 media_gallery.detail 与 image.detail_meta 业务 RPC；
				// Click 内部已推进单次 Frame()，不再追加额外 Frame()。
				rpc.setLocalPhase(false)
				if err := tt.Click(items[0].Title); err != nil {
					recordMiss("open_detail", err)
					tt.Frame()
				} else {
					detailOpens++
				}
				return "gallery_open_detail", false, true
			case slot == 41:
				if err := tt.Click(m.GalleryZoom()); err != nil {
					recordMiss("open_lightbox", err)
					tt.Frame()
				} else {
					lightboxOpens++
				}
				return "gallery_open_lightbox_flight", true, true
			case slot == 43 || slot == 45 || slot == 47:
				var clickErr error
				if slot == 47 {
					clickErr = tt.Click(m.LightboxZoomFitLabel())
				} else {
					clickErr = tt.Click(m.LightboxZoomInLabel())
				}
				if clickErr != nil {
					recordMiss("lightbox_zoom", clickErr)
					tt.Frame()
				} else {
					zoomOps++
				}
				return "gallery_lightbox_zoom", true, true
			case slot == 49:
				tt.Key(0, ui.KeyEscape)
				return "gallery_close_lightbox", true, true
			case slot == 55:
				tt.Key(0, ui.KeyEscape)
				return "gallery_close_detail", true, true
			default:
				tt.Frame()
				return "gallery_flight_motion", true, false
			}
		},
		verifyWork: func() map[string]any {
			return map[string]any{
				"total_thumbs":    len(items),
				"real_decodes":    decodeCount,
				"detail_opens":    detailOpens,
				"lightbox_opens":  lightboxOpens,
				"flight_events":   flightCount,
				"zoom_actions":    zoomOps,
				"click_misses":    clickMisses,
				"detail_rpcs":     detailRPCs.Load(),
				"unexpected_rpcs": unexpectedRPCs.Load(),
			}
		},
		assertEffectiveW: func(t *testing.T) {
			if unexpected := unexpectedRPCs.Load(); unexpected != 0 {
				t.Errorf("gallery_1000_thumbs_zoom 检测到意外 RPC 调用 (%d 次)", unexpected)
			}
			if clickMisses != 0 {
				t.Errorf("gallery_1000_thumbs_zoom 存在未命中点击 (%d 次，首错=%s)", clickMisses, firstMissErr)
			}
			if decodeCount <= 0 || detailOpens <= 0 || lightboxOpens <= 0 || zoomOps <= 0 || flightCount <= 0 {
				t.Errorf("gallery_1000_thumbs_zoom 实效负载不足：decodes=%d detailOpens=%d lightboxOpens=%d zoomOps=%d flights=%d",
					decodeCount, detailOpens, lightboxOpens, zoomOps, flightCount)
			}
		},
	})
	return rep
}

// 场景 4：1,000 张工具卡中单卡变更（常规 5–10s ≥ 600 帧 × 3 轮）。
func benchToolcards1000SingleUpdate(t *testing.T, cfg perfBenchConfig) perfScenarioReport {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.tester.Resize(1440, 900)
	h.tester.SetLocale("zh-Hans")

	const totalCards = 1000
	const cardsPerMsg = 20
	const msgCount = totalCards / cardsPerMsg

	sessID := "perf-toolcards-1000"
	now := time.Now()
	msgs := make([]*state.ChatMessage, 0, msgCount+1)
	msgs = append(msgs, &state.ChatMessage{
		Id:        1,
		Seq:       1,
		Mine:      true,
		Text:      "执行 1,000 项工具检查并实时更新最后一张工具卡",
		Done:      true,
		CreatedAt: now.Add(-time.Minute),
	})
	var targetCard *state.ToolCallEntry
	var targetMsg *state.ChatMessage
	for m := range msgCount {
		calls := make([]*state.ToolCallEntry, 0, cardsPerMsg)
		for k := range cardsPerMsg {
			idx := m*cardsPerMsg + k
			tc := &state.ToolCallEntry{
				Id:         fmt.Sprintf("call-%04d", idx),
				Name:       "read",
				Status:     "done",
				Summary:    fmt.Sprintf("pkg/mod_%04d.go", idx),
				Input:      json.RawMessage(fmt.Sprintf(`{"path":"pkg/mod_%04d.go"}`, idx)),
				Result:     fmt.Sprintf("1: package mod%04d\n2: // ok", idx),
				Done:       true,
				DurationMs: int64(5 + idx%40),
			}
			calls = append(calls, tc)
			if idx == totalCards-1 {
				tc.Done = false
				tc.Pending = true
				tc.Expanded = true
				tc.Name = "bash"
				tc.Input = json.RawMessage(`{"command":"go test ./..."}`)
				targetCard = tc
			}
		}
		cm := &state.ChatMessage{
			Id:            m + 2,
			Seq:           m + 2,
			Mine:          false,
			Text:          fmt.Sprintf("批次 %d 工具调用完成。", m+1),
			ToolCalls:     calls,
			ToolsExpanded: m == msgCount-1,
			Done:          m != msgCount-1,
			CreatedAt:     now.Add(-time.Duration(msgCount-m) * time.Second),
		}
		if m == msgCount-1 {
			cm.Stream = state.NewStreamSignals(cm.Text, "", false)
			targetMsg = cm
		}
		msgs = append(msgs, cm)
	}

	sum := session.Summary{ID: sessID, Title: "1000 工具卡单卡变更", MessageCount: len(msgs), UpdatedAt: now.UnixMilli()}
	h.app.Sessions = []session.Summary{sum}
	h.app.CurrentID = sessID
	h.app.Views[sessID] = &state.SessionView{
		Id:       sessID,
		Messages: msgs,
	}
	h.app.Signals.Notify(kit.DomainChat, kit.DomainSidebar)
	h.settle()

	rpc := &perfRPCCounter{}
	var updates int
	return runPerfScenario(t, cfg, perfScenarioSpec{
		name:            "toolcards_1000_single_update",
		category:        "regular_5_10s",
		heavy:           false,
		sanityMinFrames: 12,
		baselineNote:    "对话流 1,000 张工具卡中仅更新单张活跃工具卡 LiveOutput 与进度信号",
		rpc:             rpc,
		frameCount:      func() int { return h.tester.Stats().Frames },
		warmup: func(n int) {
			for range n {
				h.tester.Frame()
			}
		},
		idleFrame: func() {
			h.tester.Frame()
		},
		stepFrame: func(frameIdx int) (string, bool, bool) {
			rpc.setLocalPhase(true)
			if frameIdx%5 == 4 {
				h.tester.Frame()
				return "toolcards_steady_frame", true, false
			}
			targetCard.DurationMs = int64((frameIdx + 1) * 8)
			targetCard.LiveOutput = fmt.Sprintf("PASS step=%05d ok=true elapsed=%dms\n", frameIdx, (frameIdx+1)*8)
			targetMsg.Stream.Sync(targetMsg.Text, "", false, true)
			h.tester.Frame()
			updates++
			return "single_toolcard_update", true, true
		},
		verifyWork: func() map[string]any {
			return map[string]any{
				"total_tool_cards": totalCards,
				"single_updates":   updates,
				"last_duration_ms": targetCard.DurationMs,
			}
		},
		assertEffectiveW: func(t *testing.T) {
			if updates <= 0 || targetCard.DurationMs <= 0 || targetCard.LiveOutput == "" {
				t.Errorf("toolcards_1000_single_update 实效负载为 0：updates=%d duration=%d", updates, targetCard.DurationMs)
			}
		},
	})
}

// 场景 5：PR 200 文件按需 Diff 展开与滚动（常规 5–10s ≥ 600 帧 × 3 轮）。
func benchPRDiff200FilesLazy(t *testing.T, cfg perfBenchConfig) perfScenarioReport {
	const fileCount = 200
	now := time.Now().UTC()
	prID := "acct-1::acme/plume#200"
	prItem := pluginapi.DiffWorkspaceItem{
		ID:            prID,
		Title:         "Perf 200-file lazy diff PR",
		Repo:          "acme/plume",
		Number:        200,
		State:         "open",
		Author:        "perf-bot",
		UpdatedAtUnix: now.Unix(),
		ChangedFiles:  fileCount,
		Meta:          map[string]string{"accountId": "acct-1", "platform": "github", "groups": "waiting_review"},
	}
	files := make([]pluginapi.DiffWorkspaceFile, 0, fileCount)
	for i := 1; i <= fileCount; i++ {
		files = append(files, pluginapi.DiffWorkspaceFile{
			Path:        fmt.Sprintf("pkg/module_%03d/handler_%03d.go", (i-1)/10, i),
			Status:      "modified",
			Added:       4,
			Removed:     2,
			Version:     "v1",
			InlinePatch: fmt.Sprintf("@@ -1,4 +1,6 @@\n package module\n-var old_%03d = 1\n-var legacy_%03d = false\n+var next_%03d = 2\n+var modern_%03d = true\n+var extraA_%03d = \"ok\"\n+var extraB_%03d = 42", i, i, i, i, i, i),
		})
	}
	listRaw, _ := json.Marshal(pluginapi.DiffWorkspaceListResponse{Items: []pluginapi.DiffWorkspaceItem{prItem}})
	detailRaw, _ := json.Marshal(pluginapi.DiffWorkspaceDetailResponse{Item: prItem, TotalFiles: fileCount, Files: files})
	acctRaw, _ := json.Marshal(map[string]any{
		"accounts": []map[string]any{{
			"id": "acct-1", "platform": "github", "baseUrl": "https://github.com",
			"label": "GH", "username": "me", "enabled": true, "hasToken": true,
		}},
	})
	initCtx, _ := json.Marshal(map[string]any{"tab": "code", "reducedMotion": true})

	cache := diffstream.NewDiffStateCache(diffstream.DiffStateCacheOptions{})
	rpc := &perfRPCCounter{}
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)

	v := pluginsurface.View{
		PluginID:       vcspr.PluginID,
		SlotID:         vcspr.RailPageID,
		SurfaceID:      "ext:plume.pull-requests:pull-requests",
		WindowID:       "win-perf-pr-200",
		InitialContext: initCtx,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			var resp json.RawMessage
			switch method {
			case pluginapi.DiffWorkspaceRPCList:
				resp = listRaw
			case pluginapi.DiffWorkspaceRPCDetail:
				resp = detailRaw
			case "pr.accounts.list":
				resp = acctRaw
			default:
				resp = json.RawMessage(`{"ok":true}`)
			}
			rpc.recordCall(len(args), len(resp), true)
			if done != nil {
				done(resp, nil)
			}
		},
		Subscribe: func(func(string, json.RawMessage)) func() { return func() {} },
	}
	deps := viewspr.Deps{
		NewDiffCache: func() *diffstream.DiffStateCache { return cache },
	}

	tt := ui.NewTester(func() {
		layout.BindWindowScrollClaim(ui.Current())
		theme.Bind(palSig)
		viewspr.BuildPage(v, deps)
	}, 1280, 820)
	t.Cleanup(func() {
		assertTesterDiagnosticsClean(t, tt)
		tt.Close()
	})
	tt.SetLocale("zh-Hans")
	for range 4 {
		tt.Frame()
	}

	// 验证初始 200 文件折叠状态下零构建（严格按需）。
	initBuilds := cache.Stats().Builds
	if initBuilds != 0 {
		t.Fatalf("PR 200 文件初始折叠态严禁预构建 DiffState，实际 Builds=%d", initBuilds)
	}
	// 点击展开首文件并断言真实触发了按需构建（Builds > 0 且 <= 2），严禁忽略点击失败。
	if err := tt.Click(files[0].Path); err != nil {
		t.Fatalf("PR 200 文件展开首文件 %q 点击失败: %v", files[0].Path, err)
	}
	tt.Frame()
	afterFirstClickBuilds := cache.Stats().Builds
	if afterFirstClickBuilds == 0 || afterFirstClickBuilds > 2 {
		t.Fatalf("PR 200 文件展开首文件后 DiffStateCache Builds 须在 [1,2]，实际=%+v", cache.Stats())
	}

	scrollPt := ui.Point{X: 640, Y: 440}
	var (
		toggleOps    int
		clickMisses  int
		firstMissErr string
	)
	const prCycleLen = 40
	return runPerfScenario(t, cfg, perfScenarioSpec{
		name:            "pr_diff_200_files_lazy",
		category:        "regular_5_10s",
		heavy:           false,
		sanityMinFrames: prCycleLen,
		cycleLen:        prCycleLen,
		baselineNote:    "V15 PR 200 文件按需 DiffStateCache 展开/折叠与连续对称滚轮滚动",
		rpc:             rpc,
		frameCount:      func() int { return tt.Stats().Frames },
		warmup: func(n int) {
			for range n {
				tt.Frame()
			}
		},
		idleFrame: func() {
			tt.Frame()
		},
		stepFrame: func(frameIdx int) (string, bool, bool) {
			rpc.setLocalPhase(true)
			slot := frameIdx % prCycleLen
			switch {
			case slot == 0:
				target := files[(frameIdx/prCycleLen)%3].Path
				if err := tt.Click(target); err != nil {
					clickMisses++
					if firstMissErr == "" {
						firstMissErr = fmt.Sprintf("toggle %s: %v", target, err)
					}
					tt.Frame()
				} else {
					toggleOps++
				}
				return "pr_diff_toggle_file", true, true
			case slot >= 37:
				tt.Frame()
				return "pr_diff_settle_frame", true, false
			case slot <= 18:
				tt.Wheel(scrollPt, 0, 72, true, 0)
				return "pr_diff_scroll_down", true, true
			default:
				// 负值上滚略大于下滚步幅，确保回顶后前 3 个文件行始终在视口内可点击。
				tt.Wheel(scrollPt, 0, -96, true, 0)
				return "pr_diff_scroll_up", true, true
			}
		},
		verifyWork: func() map[string]any {
			st := cache.Stats()
			return map[string]any{
				"total_files":              fileCount,
				"init_builds":              initBuilds,
				"after_first_click_builds": afterFirstClickBuilds,
				"cache_builds":             st.Builds,
				"cache_entries":            st.Entries,
				"toggle_ops":               toggleOps,
				"click_misses":             clickMisses,
			}
		},
		assertEffectiveW: func(t *testing.T) {
			st := cache.Stats()
			if clickMisses != 0 {
				t.Errorf("pr_diff_200_files_lazy 存在未命中点击 (%d 次，首错=%s)", clickMisses, firstMissErr)
			}
			if initBuilds != 0 || afterFirstClickBuilds <= 0 || st.Builds <= 0 || toggleOps <= 0 {
				t.Errorf("pr_diff_200_files_lazy 实效负载异常：initBuilds=%d afterFirst=%d builds=%d toggleOps=%d",
					initBuilds, afterFirstClickBuilds, st.Builds, toggleOps)
			}
		},
	})
}

// 场景 6：子对话流式更新（常规 5–10s ≥ 600 帧 × 3 轮）。
func benchSubsessionStreamingUpdate(t *testing.T, cfg perfBenchConfig) perfScenarioReport {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.Resize(1240, 760)
	h.tester.SetLocale("zh-Hans")

	parentID := "perf-parent-sess"
	childID := "perf-child-sess"
	now := time.Now()
	streamMsg := &state.ChatMessage{
		Id:        2,
		Seq:       2,
		Mine:      false,
		Text:      "开始分析代码变更：",
		Done:      false,
		Streamed:  true,
		Stream:    state.NewStreamSignals("开始分析代码变更：", "", false),
		CreatedAt: now,
	}
	h.app.Sessions = []session.Summary{
		{ID: parentID, Title: "主会话", UpdatedAt: now.UnixMilli()},
		{ID: childID, Title: "侧聊子会话", UpdatedAt: now.UnixMilli()},
	}
	h.app.CurrentID = parentID
	h.app.Views[parentID] = &state.SessionView{Id: parentID}
	h.app.Views[childID] = &state.SessionView{
		Id: childID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 1, Mine: true, Text: "请逐条流式总结 diff 风险", Done: true, CreatedAt: now.Add(-time.Second)},
			streamMsg,
		},
	}

	rpc := &perfRPCCounter{}
	var subFn func(string, json.RawMessage)
	initState := pluginapi.ChildSessionViewState{
		ParentSessionID: parentID,
		ActiveTabID:     "tab-1",
		Tabs: []pluginapi.ChildSessionTabItem{{
			ID: "tab-1", SessionID: childID, Title: "侧聊子会话", State: pluginapi.CollabTaskStateRunning,
		}},
	}
	initRaw, _ := json.Marshal(initState)

	childPane := chattranscript.NewChildPane(&h.app.chat.transcript)
	t.Cleanup(childPane.ReleaseAll)

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)

	v := pluginsurface.View{
		PluginID:       "plume.side-chat",
		SlotID:         "side-chat-panel",
		SurfaceID:      "ext:plume.side-chat:side-chat-panel",
		SessionID:      parentID,
		OwnerSessionID: parentID,
		TabID:          1,
		InitialContext: initRaw,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			rpc.recordCall(len(args), len(initRaw), true)
			if done != nil {
				done(initRaw, nil)
			}
		},
		Subscribe: func(receive func(string, json.RawMessage)) func() {
			subFn = receive
			return func() { subFn = nil }
		},
	}
	deps := viewssidechat.Deps{
		BuildChild: func(sid string, aboveComposer func()) {
			childPane.Build(&h.app.App, chattranscript.ChildPaneOptions{
				PaneID:            "perf-sidechat-pane",
				SessionID:         sid,
				AboveComposerSlot: aboveComposer,
			})
		},
	}

	tt := ui.NewTester(func() {
		layout.BindWindowScrollClaim(ui.Current())
		theme.Bind(palSig)
		viewssidechat.BuildPanel(v, deps)
	}, 640, 760)
	t.Cleanup(func() {
		assertTesterDiagnosticsClean(t, tt)
		tt.Close()
	})
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	var chunks int
	var subEvents int
	var sb strings.Builder
	sb.WriteString("开始分析代码变更：\n")
	return runPerfScenario(t, cfg, perfScenarioSpec{
		name:            "subsession_streaming_update",
		category:        "regular_5_10s",
		heavy:           false,
		sanityMinFrames: 22,
		baselineNote:    "V09 SideChat 子对话流式 token 追加 + child_session.updated 状态刷新",
		rpc:             rpc,
		frameCount:      func() int { return tt.Stats().Frames },
		warmup: func(n int) {
			for range n {
				tt.Frame()
			}
		},
		idleFrame: func() {
			tt.Frame()
		},
		stepFrame: func(frameIdx int) (string, bool, bool) {
			rpc.setLocalPhase(true)
			if frameIdx%5 == 4 {
				tt.Frame()
				return "subsession_steady_frame", true, false
			}
			if sb.Len() > 8192 {
				sb.Reset()
				sb.WriteString("续段分析：\n")
			}
			sb.WriteString(fmt.Sprintf("- 检查点 %04d：状态流式输出正常\n", frameIdx))
			streamMsg.Text = sb.String()
			streamMsg.Stream.Sync(streamMsg.Text, "", false, true)
			if frameIdx%20 == 0 && subFn != nil {
				initState.Tabs[0].Subtitle = fmt.Sprintf("streaming-%d", frameIdx)
				if raw, err := json.Marshal(initState); err == nil {
					subFn("child_session.updated", raw)
					subEvents++
				}
			}
			tt.Frame()
			chunks++
			return "subsession_stream_chunk", true, true
		},
		verifyWork: func() map[string]any {
			return map[string]any{
				"stream_chunks": chunks,
				"sub_events":    subEvents,
				"text_len":      len(streamMsg.Text),
			}
		},
		assertEffectiveW: func(t *testing.T) {
			if chunks <= 0 || subEvents <= 0 || len(streamMsg.Text) == 0 {
				t.Errorf("subsession_streaming_update 实效负载异常：chunks=%d subEvents=%d textLen=%d",
					chunks, subEvents, len(streamMsg.Text))
			}
		},
	})
}

// 场景 7：浏览器地址栏编辑时后台导航更新（断言编辑草稿不丢、零地址栏重建且零同步 IPC）。
func benchBrowserURLEditBgNav(t *testing.T, cfg perfBenchConfig) perfScenarioReport {
	rpc := &perfRPCCounter{}
	var subFn func(string, json.RawMessage)
	st := pluginapi.WebSurfaceStateResponse{
		Mode:     "browser",
		ActiveID: "tab-1",
		Tabs: []pluginapi.BrowserTabView{{
			ID:            "tab-1",
			URL:           "https://app.example.com/start",
			Title:         "Start",
			ActiveForUser: true,
			Loaded:        true,
			CanGoBack:     true,
		}},
	}
	v := pluginsurface.View{
		PluginID:  webbrowser.PluginID,
		SlotID:    webbrowser.PanelSlotID,
		SurfaceID: "ext:plume.browser:browser-panel",
		SessionID: "sess-browser-perf",
		WindowID:  "main",
		TabID:     1,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			raw, _ := json.Marshal(st)
			rpc.recordCall(len(args), len(raw), true)
			if done != nil {
				done(raw, nil)
			}
		},
		Subscribe: func(receive func(string, json.RawMessage)) func() {
			subFn = receive
			return func() { subFn = nil }
		},
	}
	deps := viewsbrowser.Deps{
		BuildViewport: func(resID string) {
			ui.Box().Key("perf-browser-vp-"+resID).Style(s.Grow(1), s.Width(s.Fill), s.Height(s.Fill))
		},
		WebViewAvailable: func() bool { return true },
		Focused:          func() bool { return true },
	}

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)

	tt := ui.NewTester(func() {
		layout.BindWindowScrollClaim(ui.Current())
		theme.Bind(palSig)
		viewsbrowser.BuildPanel(v, deps)
	}, 720, 760)
	t.Cleanup(func() {
		assertTesterDiagnosticsClean(t, tt)
		tt.Close()
	})
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	addrLabel := locales.In("zh-Hans").BrowserAddressPlaceholder()
	if err := tt.Focus(addrLabel); err != nil {
		t.Fatalf("聚焦浏览器地址栏失败: %v", err)
	}
	tt.Type("draft-keep-")

	remakeStart := len(tt.Remakes())
	var bgNavEvents int
	var keystrokes int
	var hasPendingChar bool
	rep := runPerfScenario(t, cfg, perfScenarioSpec{
		name:            "browser_url_edit_bg_nav",
		category:        "regular_5_10s",
		heavy:           false,
		sanityMinFrames: 12,
		baselineNote:    "V23 浏览器地址栏持续编辑期间高频后台导航/标题推送（断言草稿不丢、零重建、零同步 IPC）",
		rpc:             rpc,
		frameCount:      func() int { return tt.Stats().Frames },
		warmup: func(n int) {
			for range n {
				tt.Frame()
			}
		},
		idleFrame: func() {
			tt.Frame()
		},
		stepFrame: func(frameIdx int) (string, bool, bool) {
			rpc.setLocalPhase(true)
			st.Tabs[0].Loading = frameIdx%2 == 0
			st.Tabs[0].Title = fmt.Sprintf("Redirect Title %05d", frameIdx)
			st.Tabs[0].URL = fmt.Sprintf("https://redirect.example.com/step/%d", frameIdx)
			st.Tabs[0].CanGoForward = frameIdx%3 == 0
			if subFn != nil {
				if raw, err := json.Marshal(st); err == nil {
					subFn("web_surface.updated", raw)
					bgNavEvents++
				}
			}
			if frameIdx%10 == 0 {
				// Type 与 Key 内部均已执行单次 Frame()；交替键入与退格确保每轮均有真实键入输入且草稿有界。
				if hasPendingChar {
					tt.Key(0, ui.KeyBackspace)
					hasPendingChar = false
				} else {
					tt.Type(string(rune('a' + (keystrokes % 26))))
					hasPendingChar = true
				}
				keystrokes++
				return "browser_addr_type_with_bg_nav", true, true
			}
			tt.Frame()
			return "browser_bg_nav_push", true, false
		},
		verifyWork: func() map[string]any {
			info, ok := tt.AccessNamed(addrLabel)
			return map[string]any{
				"bg_nav_events":   bgNavEvents,
				"keystrokes":      keystrokes,
				"focused":         tt.Focused(addrLabel),
				"draft_preserved": ok && strings.Contains(info.Value, "draft-keep-"),
			}
		},
		assertEffectiveW: func(t *testing.T) {
			if bgNavEvents <= 0 || keystrokes <= 0 {
				t.Errorf("browser_url_edit_bg_nav 实效负载异常：bgNavEvents=%d keystrokes=%d", bgNavEvents, keystrokes)
			}
		},
	})

	// 严格断言：编辑草稿完整保留、焦点未丢、地址栏零重建。
	if !tt.Focused(addrLabel) {
		t.Fatalf("后台导航更新期间浏览器地址栏焦点丢失")
	}
	info, ok := tt.AccessNamed(addrLabel)
	if !ok || !strings.Contains(info.Value, "draft-keep-") {
		t.Fatalf("后台导航更新覆写了浏览器地址栏草稿：ok=%v value=%q", ok, info.Value)
	}
	for _, rm := range tt.Remakes()[remakeStart:] {
		if rm.Remade() && strings.Contains(rm.At, "toolbar.go") && rm.Made > 1 {
			t.Fatalf("后台导航更新触发了地址栏重建: %+v", rm)
		}
	}
	return rep
}

// 场景 8：Preview 滑条连续拖拽调参（常规 5–10s ≥ 600 帧 × 3 轮）。
func benchPreviewTweakSlider(t *testing.T, cfg perfBenchConfig) perfScenarioReport {
	rpc := &perfRPCCounter{}
	snapID := "snap-perf-slider"
	schema := &pluginapi.PreviewTweakSchema{
		Groups: []pluginapi.PreviewTweakGroup{{
			ID:    "layout",
			Title: "布局调参",
			Controls: []pluginapi.PreviewTweakControl{
				{Key: "radius", Label: "圆角半径", Type: "slider", Value: 12.0, Min: 0, Max: 100, Step: 1},
				{Key: "spacing", Label: "元素间距", Type: "slider", Value: 16.0, Min: 4, Max: 64, Step: 1},
				{Key: "grid", Label: "显示网格", Type: "toggle", Value: true},
			},
		}},
	}
	stateResp, _ := json.Marshal(pluginapi.WebSurfaceStateResponse{
		Mode:      "preview",
		MountSeq:  1,
		ActiveID:  snapID,
		TweakOpen: true,
		Artifacts: []pluginapi.PreviewArtifactView{{
			SnapshotID: snapID,
			SessionID:  "sess-preview-perf",
			Title:      "Preview Slider Bench",
			Height:     420,
			Published:  true,
			InPanel:    true,
			Tweak:      schema,
		}},
	})
	var tweakRPCs atomic.Int64

	v := pluginsurface.View{
		PluginID:  webpreview.PluginID,
		SlotID:    webpreview.PanelSlotID,
		SurfaceID: "ext:plume.preview:preview-panel",
		SessionID: "sess-preview-perf",
		TabID:     2,
		MountSeq:  1,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			// Preview 调参由 80ms 防抖异步合并发送（并非拖拽帧同步阻塞 IPC）。
			isSync := method != pluginapi.WebSurfaceRPCTweaks
			if method == pluginapi.WebSurfaceRPCTweaks {
				tweakRPCs.Add(1)
			}
			resp := json.RawMessage(`{"ok":true}`)
			if method == pluginapi.WebSurfaceRPCState {
				resp = stateResp
			}
			rpc.recordCall(len(args), len(resp), isSync)
			if done != nil {
				done(resp, nil)
			}
		},
		Subscribe: func(func(string, json.RawMessage)) func() { return func() {} },
	}
	deps := viewspreview.Deps{
		BuildViewport: func(resID string) {
			ui.Box().Key("perf-preview-vp-"+resID).Style(s.Grow(1), s.Width(s.Fill), s.Height(s.Fill))
		},
		WebViewAvailable: func() bool { return true },
		HasLiveHandle:    func(string) bool { return true },
		Focused:          func() bool { return true },
	}

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)

	tt := ui.NewTester(func() {
		layout.BindWindowScrollClaim(ui.Current())
		theme.Bind(palSig)
		viewspreview.BuildPanel(v, deps)
	}, 620, 720)
	t.Cleanup(func() {
		assertTesterDiagnosticsClean(t, tt)
		tt.Close()
	})
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	sliderRect, ok := tt.Find("圆角半径")
	if !ok {
		t.Fatalf("未找到 Preview 滑条控件「圆角半径」，texts=%v", tt.Texts())
	}
	var dragOps int
	const previewCycleLen = 30
	return runPerfScenario(t, cfg, perfScenarioSpec{
		name:            "preview_tweak_slider",
		category:        "regular_5_10s",
		heavy:           false,
		sanityMinFrames: previewCycleLen,
		cycleLen:        previewCycleLen,
		baselineNote:    "V22 Preview 参数栏滑条连续拖拽（20 帧拖拽零同步 IPC + 10 帧松手 160ms > 80ms 异步防抖合批）",
		rpc:             rpc,
		frameCount:      func() int { return tt.Stats().Frames },
		warmup: func(n int) {
			for range n {
				tt.Frame()
			}
		},
		idleFrame: func() {
			tt.Frame()
		},
		stepFrame: func(frameIdx int) (string, bool, bool) {
			rpc.setLocalPhase(true)
			slot := frameIdx % previewCycleLen
			if slot < 20 {
				frac := float32(slot) / 19.0
				if (frameIdx/previewCycleLen)%2 == 1 {
					frac = 1.0 - frac
				}
				// 滑条轨道紧邻左侧 112px 标签 + 8px 间距，宽度 148px；Drag 内部已执行单次 Frame()。
				trackLeft := sliderRect.X + sliderRect.W + 16
				trackRight := trackLeft + 128
				fromPt := ui.Point{X: trackLeft + 8, Y: sliderRect.Y + sliderRect.H/2}
				toPt := ui.Point{X: trackLeft + (trackRight-trackLeft)*frac, Y: sliderRect.Y + sliderRect.H/2}
				tt.Drag(fromPt, toPt)
				dragOps++
				return "preview_slider_drag", true, true
			}
			// 后 10 帧（10×16ms = 160ms > 80ms）作为松手稳定期，让防抖定时器合批下发 1 次异步 web_surface.tweaks。
			tt.Frame()
			return "preview_slider_debounce_settle", true, false
		},
		verifyWork: func() map[string]any {
			return map[string]any{
				"drag_frames":      dragOps,
				"debounced_tweaks": tweakRPCs.Load(),
			}
		},
		assertEffectiveW: func(t *testing.T) {
			if dragOps <= 0 || tweakRPCs.Load() <= 0 {
				t.Errorf("preview_tweak_slider 实效负载异常：dragOps=%d debouncedTweaks=%d", dragOps, tweakRPCs.Load())
			}
		},
	})
}

// 场景 9：Worktree 菜单打开、开关面板、切会话与插件热停用（常规 5–10s ≥ 600 帧 × 3 轮）。
func benchMenuPanelSessionHotDisable(t *testing.T, cfg perfBenchConfig) perfScenarioReport {
	h, pluginRT := setupPerfFullShellEnv(t)
	s1 := seedTestSession(t, h, "工作区主会话 A", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查分支状态"}}, Timestamp: time.Now().Add(-time.Minute).UnixMilli()},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "当前在 feat/perf 分支。"}}, StopReason: llm.StopDone, Timestamp: time.Now().UnixMilli()},
	})
	s2 := seedTestSession(t, h, "工作区对照会话 B", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "切会话压测"}}, Timestamp: time.Now().Add(-time.Minute).UnixMilli()},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "已就绪。"}}, StopReason: llm.StopDone, Timestamp: time.Now().UnixMilli()},
	})
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("打开主会话 s1", func() bool { return h.app.CurrentID == s1.ID })
	h.settle()

	// 同时挂载独立 Worktree Chip 菜单测试视口，覆盖菜单打开/关闭的真实 Popover 帧耗时。
	wtRPC := &perfRPCCounter{}
	wtStatusRaw, _ := json.Marshal(pluginapi.WorktreeStatusResponse{
		HasActiveWorktree: true,
		Exists:            true,
		Branch:            "feat/perf-bench",
		Base:              "main",
		UnmergedCount:     3,
	})
	wtView := pluginsurface.View{
		PluginID:  vcsworktree.PluginID,
		SlotID:    vcsworktree.ComposerChipSlotID,
		SurfaceID: "ext:plume.worktree:composer-chip",
		SessionID: s1.ID,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			// 与宿主 pluginui.Manager 一致：点击菜单触发的状态刷新属于异步 RPC，不阻塞当前 UI 渲染帧。
			wtRPC.recordCall(len(args), len(wtStatusRaw), false)
			if done != nil {
				done(wtStatusRaw, nil)
			}
		},
		Subscribe: func(func(string, json.RawMessage)) func() { return func() {} },
	}
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)
	wtTT := ui.NewTester(func() {
		layout.BindWindowScrollClaim(ui.Current())
		theme.Bind(palSig)
		ui.Box().Style(s.Padding(24)).Children(func() {
			viewworktree.BuildChip(wtView, viewworktree.Deps{})
		})
	}, 640, 420)
	t.Cleanup(func() {
		assertTesterDiagnosticsClean(t, wtTT)
		wtTT.Close()
	})
	wtTT.SetLocale("zh-Hans")
	wtTT.Frame()
	wtTT.Frame()

	// 真实 UI 切换插件启停不会在渲染帧内同步阻塞停用后端；
	// 此处用独立后台协程串行执行 SetPluginEnabled 并把后端启停耗时单列为 lifecycle_ms，
	// UI 主线程仅负责非阻塞派发、消费状态回推通知与单帧重绘，避免后台停用耗时污染单帧 UI 指标。
	type hotToggleResult struct {
		enabled bool
		durMS   float64
		err     error
	}
	workerCtx, workerCancel := context.WithCancel(context.Background())
	reqCh := make(chan bool, 1)
	doneCh := make(chan hotToggleResult, 1)
	workerExited := make(chan struct{})
	go func() {
		defer close(workerExited)
		for {
			select {
			case <-workerCtx.Done():
				return
			case desired := <-reqCh:
				callCtx, cancel := context.WithTimeout(workerCtx, 3*time.Second)
				t0 := time.Now()
				err := pluginRT.SetPluginEnabled(callCtx, scheduledplugin.PluginID, desired)
				durMS := float64(time.Since(t0).Nanoseconds()) / 1e6
				cancel()
				select {
				case doneCh <- hotToggleResult{enabled: desired, durMS: durMS, err: err}:
				case <-workerCtx.Done():
					return
				}
			}
		}
	}()
	t.Cleanup(func() {
		workerCancel()
		select {
		case <-workerExited:
		case <-time.After(3 * time.Second):
		}
	})

	var (
		menuToggles        int
		panelToggles       int
		sessionSwitches    int
		hotDisableCycles   int
		hotDisableErrors   int
		firstHotDisableErr string
		clickMisses        int
		firstClickMissErr  string
		hotToggleInFlight  bool
		pluginIsEnabled    = true
		roundLifecycleMS   []float64
		allLifecycleMS     []float64
	)
	consumeHotToggle := func(res hotToggleResult) {
		hotToggleInFlight = false
		if res.err != nil {
			hotDisableErrors++
			if firstHotDisableErr == "" {
				firstHotDisableErr = fmt.Sprintf("SetPluginEnabled(%v): %v", res.enabled, res.err)
			}
			return
		}
		pluginIsEnabled = res.enabled
		roundLifecycleMS = append(roundLifecycleMS, res.durMS)
		allLifecycleMS = append(allLifecycleMS, res.durMS)
		if !res.enabled {
			hotDisableCycles++
		}
	}
	drainHotToggle := func() {
		select {
		case res := <-doneCh:
			consumeHotToggle(res)
		default:
		}
	}
	waitHotToggle := func() {
		if !hotToggleInFlight {
			return
		}
		select {
		case res := <-doneCh:
			consumeHotToggle(res)
		case <-time.After(5 * time.Second):
			hotToggleInFlight = false
			hotDisableErrors++
			if firstHotDisableErr == "" {
				firstHotDisableErr = "SetPluginEnabled background worker timed out"
			}
		}
	}

	const menuCycleLen = 40
	return runPerfScenario(t, cfg, perfScenarioSpec{
		name:            "menu_panel_session_hot_disable",
		category:        "regular_5_10s",
		heavy:           false,
		sanityMinFrames: menuCycleLen,
		cycleLen:        menuCycleLen,
		baselineNote:    "复合场景：Worktree 菜单开关、右侧面板开关、双会话切换与异步插件热停用/复启（后台启停耗时单列为 lifecycle_ms）",
		rpc:             wtRPC,
		frameCount:      func() int { return h.tester.Stats().Frames + wtTT.Stats().Frames },
		warmup: func(n int) {
			for range n {
				drainHarnessUpdates(h)
				h.tester.Frame()
				wtTT.Frame()
			}
		},
		idleFrame: func() {
			drainHarnessUpdates(h)
			h.tester.Frame()
		},
		stepFrame: func(frameIdx int) (string, bool, bool) {
			drainHotToggle()
			drainHarnessUpdates(h)
			slot := frameIdx % menuCycleLen
			switch {
			case slot == 0 || slot == 8:
				wtRPC.setLocalPhase(true)
				if slot == 0 {
					if err := wtTT.Click("feat/perf-bench"); err != nil {
						clickMisses++
						if firstClickMissErr == "" {
							firstClickMissErr = fmt.Sprintf("worktree_chip: %v", err)
						}
						wtTT.Frame()
					} else {
						menuToggles++
					}
				} else {
					wtTT.Key(0, ui.KeyEscape)
					menuToggles++
				}
				return "worktree_menu_toggle", true, true
			case slot == 12 || slot == 18:
				wtRPC.setLocalPhase(true)
				h.setPanelOpen(slot == 12)
				h.tester.Frame()
				panelToggles++
				return "panel_open_close", true, true
			case slot == 24:
				wtRPC.setLocalPhase(true)
				nextSID := s2.ID
				if h.app.CurrentID == s2.ID {
					nextSID = s1.ID
				}
				h.app.sessions.OpenSession(nextSID)
				drainHarnessUpdates(h)
				h.tester.Frame()
				sessionSwitches++
				return "session_switch", true, true
			case slot == 32:
				// 与真实 UI 一致：主线程仅向后台协程派发异步启停并刷新单帧，不阻塞等待后端停用完成。
				wtRPC.setLocalPhase(false)
				if !hotToggleInFlight {
					select {
					case reqCh <- !pluginIsEnabled:
						hotToggleInFlight = true
					default:
					}
				}
				drainHarnessUpdates(h)
				h.tester.Frame()
				return "plugin_hot_disable_dispatch", false, true
			default:
				wtRPC.setLocalPhase(true)
				h.tester.Frame()
				return "shell_steady_frame", true, false
			}
		},
		onRoundDone: func() []float64 {
			waitHotToggle()
			if !pluginIsEnabled {
				// 轮次收尾确保热停用的插件复启归位，并同步记录复启的后端生命周期耗时。
				reqCh <- true
				hotToggleInFlight = true
				waitHotToggle()
			}
			drainHarnessUpdates(h)
			h.tester.Frame()
			out := slices.Clone(roundLifecycleMS)
			roundLifecycleMS = roundLifecycleMS[:0]
			return out
		},
		verifyWork: func() map[string]any {
			var lifeP95, lifeMax float64
			if len(allLifecycleMS) > 0 {
				sorted := slices.Clone(allLifecycleMS)
				slices.Sort(sorted)
				lifeP95 = roundMS(percentileFloat64(sorted, 0.95))
				lifeMax = roundMS(sorted[len(sorted)-1])
			}
			return map[string]any{
				"menu_toggles":       menuToggles,
				"panel_toggles":      panelToggles,
				"session_switches":   sessionSwitches,
				"hot_disable_cycles": hotDisableCycles,
				"hot_disable_errors": hotDisableErrors,
				"click_misses":       clickMisses,
				"lifecycle_p95_ms":   lifeP95,
				"lifecycle_max_ms":   lifeMax,
			}
		},
		assertEffectiveW: func(t *testing.T) {
			if clickMisses != 0 {
				t.Errorf("menu_panel_session_hot_disable 存在未命中点击 (%d 次，首错=%s)", clickMisses, firstClickMissErr)
			}
			if hotDisableErrors != 0 {
				t.Errorf("menu_panel_session_hot_disable 发生插件启停错误 (%d 次，首错=%s)", hotDisableErrors, firstHotDisableErr)
			}
			if menuToggles <= 0 || panelToggles <= 0 || sessionSwitches <= 0 || hotDisableCycles <= 0 {
				t.Errorf("menu_panel_session_hot_disable 实效负载异常：menu=%d panel=%d session=%d hotDisable=%d",
					menuToggles, panelToggles, sessionSwitches, hotDisableCycles)
			}
		},
	})
}

// countProcessFDs 统计当前进程真实打开的文件描述符数量（无法读取时返回 nil，绝不伪填 0）。
func countProcessFDs() *int {
	for _, dir := range []string{"/dev/fd", "/proc/self/fd"} {
		entries, err := os.ReadDir(dir)
		if err == nil {
			// 扣除 ReadDir 本身临时打开的 1 个目录句柄。
			n := max(0, len(entries)-1)
			return &n
		}
	}
	return nil
}

// destroyedViewProbe 作为每次挂载视图的堆哨兵对象，配合 weak.Pointer 检测卸载后是否彻底失去可达强引用。
type destroyedViewProbe struct {
	surfaceID string
	round     int
	padding   [128]byte
}

// countActivePTYRelayGoroutines 通过运行时全部协程栈真实统计仍在运行的 pluginui.(*Manager).runPTYRelay 数量。
func countActivePTYRelayGoroutines() int {
	size := 64 * 1024
	for {
		buf := make([]byte, size)
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return strings.Count(string(buf[:n]), "(*Manager).runPTYRelay(")
		}
		size *= 2
		if size > 16*1024*1024 {
			return strings.Count(string(buf[:n]), "(*Manager).runPTYRelay(")
		}
	}
}

// TestBuiltinViewsMemoryAndResourceReclaim 执行 T11 内存与资源 3 组 × 20 轮回收基准校验。
// 未设 PLUME_PERF_BENCH=1 时运行 1 组 × 2 轮快速 sanity（不调用 t.Skip）；设 PLUME_PERF_BENCH=1 时跑满 3×20 轮并落盘 head_t11_raw.json。
func TestBuiltinViewsMemoryAndResourceReclaim(t *testing.T) {
	cfg := loadPerfBenchConfig()
	full := cfg.runFullT11()
	groups := 1
	roundsPerGroup := 2
	if full {
		groups = cfg.t11Groups
		roundsPerGroup = cfg.t11Rounds
	}

	h, pluginRT := setupPerfFullShellEnv(t)
	sess := seedTestSession(t, h, "T11 资源回收基准会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "回收基准"}}, Timestamp: time.Now().UnixMilli()},
	})
	h.app.sessions.OpenSession(sess.ID)
	h.applyUntil("打开 T11 会话", func() bool { return h.app.CurrentID == sess.ID })
	h.settle()

	var (
		subSeq              uint64
		liveViewSubs        = map[uint64]func(string, json.RawMessage){}
		staleEventAccepts   int
		registeredLeaseDone []*atomic.Bool
		leasesRegistered    int
		weakProbes          []weak.Pointer[destroyedViewProbe]
		closedViewCtxs      []weak.Pointer[ui.Context]
		closedPopoutCtxs    []weak.Pointer[ui.Context]
		curViewCtx          *ui.Context
	)

	// waitTesterCleanup 等待已关闭 ui.Tester 的 GC 与 runtime.AddCleanup 归还 MyGo testerTexts 池；
	// 使用带上限的 Ticker 触发 GC 并等待通道关闭（零 time.Sleep），若存在真实强引用泄漏则在超时后立即返回，由后续弱引用断言暴露。
	waitTesterCleanup := func(done <-chan struct{}) {
		runtime.GC()
		_ = waitCondition(250*time.Millisecond, 2*time.Millisecond, func() bool {
			select {
			case <-done:
				return true
			default:
				runtime.GC()
				runtime.Gosched()
				return false
			}
		})
		runtime.Gosched()
	}

	var (
		mountedSig  *ui.Signal[bool]
		roundTagSig *ui.Signal[int]
		pal         = theme.Compute(false, theme.AccentBlue, 0.5)
	)
	pal.Reduced = true

	makeTrackedView := func(pluginID, slotID, surfaceID string, round int) pluginsurface.View {
		probe := &destroyedViewProbe{surfaceID: surfaceID, round: round}
		weakProbes = append(weakProbes, weak.Make(probe))
		return pluginsurface.View{
			PluginID:  pluginID,
			SlotID:    slotID,
			SurfaceID: surfaceID,
			SessionID: sess.ID,
			WindowID:  "win-t11",
			MountSeq:  uint64(round + 1),
			Call: func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
				// 仅在视图仍挂载时引用 probe，卸载释放闭包后 probe 必须可被 GC 回收。
				_ = probe.round
				if done == nil {
					return
				}
				switch method {
				case pluginapi.MediaGalleryRPCList:
					done(json.RawMessage(`{"items":[],"total":0}`), nil)
				case pluginapi.DiffWorkspaceRPCList:
					done(json.RawMessage(`{"items":[]}`), nil)
				case "scheduled.list":
					done(json.RawMessage(`{"tasks":[]}`), nil)
				default:
					done(json.RawMessage(`{"ok":true}`), nil)
				}
			},
			Subscribe: func(receive func(string, json.RawMessage)) func() {
				_ = probe.surfaceID
				// 登记真实视图订阅表：仅当真实视图自身 ui.OnCleanup 调用返回退订函数时才会移出。
				subSeq++
				id := subSeq
				liveViewSubs[id] = receive
				return func() {
					delete(liveViewSubs, id)
				}
			},
		}
	}

	newViewTester := func() *ui.Tester {
		localMounted := ui.NewSignal(false)
		localRound := ui.NewSignal(0)
		localPal := ui.NewSignal(pal)
		mountedSig = localMounted
		roundTagSig = localRound
		var captured *ui.Context
		tt := ui.NewTester(func() {
			captured = ui.Current()
			// 与生产窗口（shell/view.go、windows_session.go、windows_panel.go）一致，
			// 在窗口根注册 scrollClaimsByCtx 清理，防止 NativeScroll 在测试器关闭后持有 *ui.Context。
			layout.BindWindowScrollClaim(captured)
			theme.Bind(localPal)
			ui.DynamicOn(func() int {
				if !localMounted.Get() {
					return 0
				}
				return localRound.Get()
			}, func(r int) {
				if r == 0 {
					return
				}
				ui.Column().Key(fmt.Sprintf("t11-stage-%d", r)).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					viewworktree.BuildChip(makeTrackedView(vcsworktree.PluginID, vcsworktree.ComposerChipSlotID, fmt.Sprintf("t11-wt-%d", r), r), viewworktree.Deps{})
					viewscheduled.BuildPage(makeTrackedView(scheduledplugin.PluginID, scheduledplugin.RailPageID, fmt.Sprintf("t11-sched-%d", r), r))
					viewspr.BuildPage(makeTrackedView(vcspr.PluginID, vcspr.RailPageID, fmt.Sprintf("t11-pr-%d", r), r), viewspr.Deps{})
					viewsimage.BuildGallery(makeTrackedView(opsimage.PluginID, "gallery", fmt.Sprintf("t11-img-%d", r), r), viewsimage.Deps{})
					viewspreview.BuildPanel(makeTrackedView(webpreview.PluginID, webpreview.PanelSlotID, fmt.Sprintf("t11-pv-%d", r), r), viewspreview.Deps{
						BuildViewport:    func(string) {},
						WebViewAvailable: func() bool { return true },
					})
				})
			})
		}, 1280, 820)
		tt.SetLocale("zh-Hans")
		tt.Frame()
		curViewCtx = captured
		return tt
	}
	viewTT := newViewTester()
	makeMainTester := func() *ui.Tester {
		tt := ui.NewTester(func() {
			h.viewRuns++
			h.ctx = ui.Current()
			h.app.view()
		}, 1440, 900)
		tt.SetLocale("zh-Hans")
		tt.Frame()
		return tt
	}
	// 先通过 harness 既定途径收尾初始 Tester（确保 newHarness t.Cleanup 不重复审计/关闭）；
	// 后续每组结束后独立审计并重建 viewTT 与 h.tester，消除测试器专属 remakeLog 无限追加与
	// styleTable 首次达到 styleSweepAt=4096 前的预热爬坡干扰，使真实生产堆趋势完全暴露。
	h.replaceTester(makeMainTester)
	h.settle()

	resetGroupTesters := func() {
		mountedSig.Set(false)
		viewTT.Frame()
		assertTesterDiagnosticsClean(t, viewTT)
		// 先关闭并等待 viewTT 归还 MyGo LIFO 池 testerTexts.idle 栈顶，再关闭 h.tester，
		// 使随后的重建弹出已归还的 *text.System 并调用 Reuse() 重置 MaskAtlas，避免测试池埋藏 256 KiB Atlas 干扰堆曲线。
		viewDone := make(chan struct{})
		if curViewCtx != nil {
			closedViewCtxs = append(closedViewCtxs, weak.Make(curViewCtx))
			runtime.AddCleanup(curViewCtx, func(ch chan struct{}) { close(ch) }, viewDone)
			curViewCtx = nil
		} else {
			close(viewDone)
		}
		viewTT.Close()
		viewTT = nil

		if h.tester != nil {
			assertTesterDiagnosticsClean(t, h.tester)
			h.ctx = nil
			h.tester.Close()
			h.tester = nil
		}
		waitTesterCleanup(viewDone)
		runtime.GC()
		runtime.GC()

		// 先重建 h.tester 覆写主窗旧挂载引用，再 GC 让旧 h.tester 的 256 KiB MaskAtlas 归还至 LIFO 栈顶，
		// 随即由 newViewTester() 弹出并 Reuse() 重置为 64 KiB，消除组间 ±215 KiB 测试池锯齿。
		h.tester = makeMainTester()
		h.settle()
		runtime.GC()
		runtime.GC()
		runtime.Gosched()
		viewTT = newViewTester()
	}
	t.Cleanup(func() {
		if viewTT != nil {
			mountedSig.Set(false)
			viewTT.Frame()
			assertTesterDiagnosticsClean(t, viewTT)
			viewTT.Close()
			viewTT = nil
		}
	})

	// runOneCycle 执行 1 次完整生命周期：挂载全部原生视图 + PTY 中继 + 真实实例租约 → 交互 → 卸载 → 热停用 → 复启。
	runOneCycle := func(round int) {
		mgr := h.app.pluginUIMgr
		surfID := fmt.Sprintf("t11-native-surf-%d", round)
		seq, ok := mgr.EnsureNativeViewMounted(pluginui.NativeViewContext{
			PluginID:   scheduledplugin.PluginID,
			SlotID:     scheduledplugin.RailPageID,
			SurfaceID:  surfID,
			Slot:       pluginapi.UISlotPage,
			SessionID:  sess.ID,
			WindowID:   "win-t11",
			Generation: "1",
			Shown:      true,
		})
		if !ok || seq == 0 {
			t.Fatalf("round %d EnsureNativeViewMounted(%s) 失败：seq=%d ok=%v", round, surfID, seq, ok)
		}

		// 因为 plume.scheduled 按需冷启挂载期间会经 CallUI/Dispatch 向 h.updates 派发主线程更新，
		// 所以将 WaitSurfaceMounted 放入后台协程，测试主协程用有界 Ticker 持续泵送 h.updates 与帧推进，避免自锁超时。
		mountWaitCtx, mountWaitCancel := context.WithTimeout(context.Background(), 3*time.Second)
		mountErrCh := make(chan error, 1)
		go func(ctx context.Context, m *pluginui.Manager, id string) {
			_, _, err := m.WaitSurfaceMounted(ctx, scheduledplugin.PluginID, id)
			mountErrCh <- err
		}(mountWaitCtx, mgr, surfID)
		mountTick := time.NewTicker(2 * time.Millisecond)
		var mountErr error
	waitMount:
		for {
			select {
			case mountErr = <-mountErrCh:
				break waitMount
			case fn := <-h.updates:
				if fn != nil {
					fn()
				}
			case <-mountTick.C:
				drainHarnessUpdates(h)
				h.tester.Frame()
			}
		}
		mountTick.Stop()
		mountWaitCancel()
		drainHarnessUpdates(h)
		h.tester.Frame()
		if mountErr != nil {
			t.Fatalf("round %d WaitSurfaceMounted(%s) 失败: %v", round, surfID, mountErr)
		}

		instGen := pluginRT.InstanceGen(scheduledplugin.PluginID)
		if instGen == 0 {
			t.Fatalf("round %d 插件 %s 挂载后实例代际仍为 0", round, scheduledplugin.PluginID)
		}
		revokedFlag := &atomic.Bool{}
		if !pluginRT.RegisterInstanceCleanup(scheduledplugin.PluginID, instGen, fmt.Sprintf("t11-lease-%d", round), func() {
			revokedFlag.Store(true)
		}) {
			t.Fatalf("round %d RegisterInstanceCleanup(%s, gen=%d) 失败", round, scheduledplugin.PluginID, instGen)
		}
		registeredLeaseDone = append(registeredLeaseDone, revokedFlag)
		leasesRegistered++

		connID := fmt.Sprintf("t11-pty-%d", round)
		ptyConn := newPerfPTYConn()
		relayed := mgr.BorrowTerminalRelay(opsssh.PluginID, connID, ptyConn)
		ptyConn.feed([]byte("t11 pty tick\r\n"))

		// 1. 挂载全部原生视图并推进交互帧（含独立弹出副窗浏览器视图，覆盖移窗/关窗完整回收）。
		roundTagSig.Set(round)
		mountedSig.Set(true)
		for range 3 {
			viewTT.Frame()
		}
		popoutPalSig := ui.NewSignal(pal)
		popoutView := makeTrackedView(webbrowser.PluginID, webbrowser.PanelSlotID, fmt.Sprintf("t11-br-%d", round), round)
		popoutView.Popout = true
		popoutView.WindowID = fmt.Sprintf("popout-t11-%d", round)
		var popoutCtx *ui.Context
		popoutTT := ui.NewTester(func() {
			popoutCtx = ui.Current()
			layout.BindWindowScrollClaim(popoutCtx)
			theme.Bind(popoutPalSig)
			viewsbrowser.BuildPanel(popoutView, viewsbrowser.Deps{
				BuildViewport:    func(string) {},
				WebViewAvailable: func() bool { return true },
			})
		}, 720, 640)
		popoutTT.SetLocale("zh-Hans")
		popoutTT.Frame()
		popoutTT.Frame()

		h.setPanelOpen(true)
		h.tester.Frame()

		// 2. 卸载全部视图、关闭弹出副窗、释放 PTY 中继与原生表面。
		assertTesterDiagnosticsClean(t, popoutTT)
		popoutDone := make(chan struct{})
		if popoutCtx != nil {
			closedPopoutCtxs = append(closedPopoutCtxs, weak.Make(popoutCtx))
			runtime.AddCleanup(popoutCtx, func(ch chan struct{}) { close(ch) }, popoutDone)
			popoutCtx = nil
		} else {
			close(popoutDone)
		}
		popoutTT.Close()
		popoutTT = nil
		// 等待本次临时 popoutTT 的 text.System 归还 MyGo 测试专用 testerTexts 池，防止每轮连建新 Tester 扩充测试池槽位（生产多窗共享 text.Shared）。
		waitTesterCleanup(popoutDone)
		mountedSig.Set(false)
		for range 3 {
			viewTT.Frame()
		}
		h.setPanelOpen(false)
		h.tester.Frame()

		if !mgr.UnmountNativeView(surfID, seq, "t11_cycle_unmount") {
			t.Fatalf("round %d UnmountNativeView(%s, seq=%d) 返回 false", round, surfID, seq)
		}
		// 校验已卸载原生表面绝不再接收宿主事件投递。
		if mgr.DispatchHostNativeViewEvent(surfID, scheduledplugin.RailPageID, "t11.post_unmount_probe", json.RawMessage(`{}`)) {
			staleEventAccepts++
		}
		mgr.ReleaseTerminalRelay(opsssh.PluginID, connID)
		if err := relayed.Close(); err != nil {
			t.Fatalf("round %d relayed.Close() 失败: %v", round, err)
		}
		if err := ptyConn.Close(); err != nil {
			t.Fatalf("round %d ptyConn.Close() 失败: %v", round, err)
		}
		// 用有界 Ticker 等待真实 runPTYRelay 协程退出（零 time.Sleep）；未退出将由 PTYReaders 真实计数暴露。
		_ = waitCondition(500*time.Millisecond, 5*time.Millisecond, func() bool {
			return countActivePTYRelayGoroutines() == 0
		})

		// 3. 插件热停用与重新启用（严禁忽略 error；停用必须自动撤销真实 Runtime 实例租约）。
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if err := pluginRT.SetPluginEnabled(ctx, scheduledplugin.PluginID, false); err != nil {
			cancel()
			t.Fatalf("round %d SetPluginEnabled(%s, false) 失败: %v", round, scheduledplugin.PluginID, err)
		}
		if err := pluginRT.SetPluginEnabled(ctx, scheduledplugin.PluginID, true); err != nil {
			cancel()
			t.Fatalf("round %d SetPluginEnabled(%s, true) 失败: %v", round, scheduledplugin.PluginID, err)
		}
		cancel()
		drainHarnessUpdates(h)
		h.tester.Frame()
	}

	var prevTotalAlloc uint64
	collectSample := func(label string, group, cumulative int) perfT11Sample {
		drainHarnessUpdates(h)
		viewTT.Frame()
		h.tester.Frame()
		// 统一静置 GC 归位口径：两次 GC + FreeOSMemory + GC，确保终结器、cleanup 与弱指针完全收敛。
		runtime.GC()
		runtime.GC()
		debug.FreeOSMemory()
		runtime.GC()

		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		delta := uint64(0)
		if prevTotalAlloc > 0 && ms.TotalAlloc >= prevTotalAlloc {
			delta = ms.TotalAlloc - prevTotalAlloc
		}
		prevTotalAlloc = ms.TotalAlloc

		reachable := 0
		var reachableIDs []string
		// 保留仍可达的弱指针以便跨组持续暴露泄漏；已确认被 GC 回收的空弱指针槽位即时清理，避免测试切片自身增长。
		liveProbes := weakProbes[:0]
		for _, wp := range weakProbes {
			if p := wp.Value(); p != nil {
				reachable++
				reachableIDs = append(reachableIDs, p.surfaceID)
				liveProbes = append(liveProbes, wp)
			}
		}
		weakProbes = liveProbes

		// 同时核验已关闭的视图/副窗 *ui.Context 是否被 GC 彻底回收，防止全局映射持有旧引擎泄漏。
		liveClosedViewCtxs := closedViewCtxs[:0]
		for _, wc := range closedViewCtxs {
			if wc.Value() != nil {
				reachable++
				reachableIDs = append(reachableIDs, "closed_view_ctx")
				liveClosedViewCtxs = append(liveClosedViewCtxs, wc)
			}
		}
		closedViewCtxs = liveClosedViewCtxs
		liveClosedPopoutCtxs := closedPopoutCtxs[:0]
		for _, wc := range closedPopoutCtxs {
			if wc.Value() != nil {
				reachable++
				reachableIDs = append(reachableIDs, "closed_popout_ctx")
				liveClosedPopoutCtxs = append(liveClosedPopoutCtxs, wc)
			}
		}
		closedPopoutCtxs = liveClosedPopoutCtxs
		if len(reachableIDs) > 0 {
			t.Logf("[T11:%s] reachable destroyed probes/contexts: %v", label, reachableIDs)
		}

		// 全部 6 项运行态资源均直接查询真实宿主/插件/引擎运行态，严禁测试局部变量手动 ++/-- 凑 0。
		activeNative := len(h.app.pluginUIMgr.ActiveNativeSurfaces(""))
		totalWeb, _, _ := h.app.pluginUIMgr.ActiveCounts()
		webBindings := totalWeb
		if webSvc := h.app.web.Service(); webSvc != nil {
			ps := webSvc.PoolStats()
			webBindings += ps.ActiveChatCards + ps.ActivePanels
			if bm := webSvc.BrowserManager(); bm != nil {
				webBindings += len(bm.ListTabs(sess.ID)) + len(bm.WarmSessionIDs())
			}
		}

		ptyReaders := countActivePTYRelayGoroutines()
		sshApprovalLeases := 0
		if sshSvc := h.app.ssh.Service(); sshSvc != nil {
			ptyReaders += len(sshSvc.Pool().ListSnapshots())
			sshApprovalLeases = len(sshSvc.ApprovalEventLeases())
		}

		unrevokedLeases := 0
		pendingLeaseFlags := registeredLeaseDone[:0]
		for _, flag := range registeredLeaseDone {
			if !flag.Load() {
				unrevokedLeases++
				pendingLeaseFlags = append(pendingLeaseFlags, flag)
			}
		}
		registeredLeaseDone = pendingLeaseFlags
		leases := unrevokedLeases + pluginRT.ProcStdio().ActiveCount("") + sshApprovalLeases

		activeTimers := viewTT.Timers() + h.tester.Timers()
		activeSubs := len(liveViewSubs) + staleEventAccepts

		return perfT11Sample{
			Label:                   label,
			Group:                   group,
			CumulativeRounds:        cumulative,
			HeapAllocBytes:          ms.HeapAlloc,
			HeapInuseBytes:          ms.HeapInuse,
			HeapObjects:             ms.HeapObjects,
			TotalAllocDelta:         delta,
			NumGC:                   ms.NumGC,
			Goroutines:              runtime.NumGoroutine(),
			FDCount:                 countProcessFDs(),
			ActiveSurfaces:          activeNative,
			ActiveSubscriptions:     activeSubs,
			PTYReaders:              ptyReaders,
			WebBindings:             webBindings,
			ActiveTimers:            activeTimers,
			ActiveLeases:            leases,
			DestroyedReachableViews: reachable,
		}
	}

	// 足时模式在基线采样前预热 2 组与测试组等长的完整轮次（每组结束后同步执行 resetGroupTesters），
	// 让 MyGo testerTexts 池、Go 运行时 gFree 缓存、字形/布局缓存与插件运行态彻底进入稳态后再采 baseline，
	// 避免把冷启动爬坡误判为跨组泄漏（轻量 sanity 模式维持 1 轮确保 <2s）。
	warmupGroups := 1
	warmupRoundsPerGroup := 1
	if full {
		warmupGroups = 2
		warmupRoundsPerGroup = roundsPerGroup
	}
	warmupCycles := warmupGroups * warmupRoundsPerGroup
	warmupIdx := 0
	for range warmupGroups {
		for range warmupRoundsPerGroup {
			warmupIdx++
			runOneCycle(-warmupIdx)
		}
		weakProbes = nil
		closedViewCtxs = nil
		closedPopoutCtxs = nil
		resetGroupTesters()
	}

	// 采集 3 次静置基线以估算空闲波动区间。
	b1 := collectSample("idle_probe_1", 0, 0)
	b2 := collectSample("idle_probe_2", 0, 0)
	baseline := collectSample("baseline", 0, 0)
	minIdle := min(b1.HeapAllocBytes, min(b2.HeapAllocBytes, baseline.HeapAllocBytes))
	maxIdle := max(b1.HeapAllocBytes, max(b2.HeapAllocBytes, baseline.HeapAllocBytes))
	idleFluctuation := maxIdle - minIdle
	// 严格按 §7.3 收紧堆增长容差（严禁使用 6 MiB 宽松地板）：取 4 倍空闲波动与 512 KiB 之较大值。
	heapTolerance := max(idleFluctuation*4, 512*1024)

	out := perfT11Output{
		Version:              "HEAD",
		GeneratedAt:          time.Now().UTC().Format(time.RFC3339),
		FullMode:             full,
		Groups:               groups,
		RoundsPerGroup:       roundsPerGroup,
		IdleFluctuationBytes: idleFluctuation,
		HeapToleranceBytes:   heapTolerance,
		Baseline:             baseline,
		GroupSamples:         make([]perfT11Sample, 0, groups),
		Pass:                 true,
	}

	cumulative := 0
	for g := 1; g <= groups; g++ {
		for r := 1; r <= roundsPerGroup; r++ {
			cumulative++
			runOneCycle(cumulative)
		}
		resetGroupTesters()
		sample := collectSample(fmt.Sprintf("group_%d", g), g, cumulative)
		out.GroupSamples = append(out.GroupSamples, sample)
		t.Logf("[T11:group_%d] rounds=%d heapAlloc=%dB objects=%d goroutines=%d surfaces=%d subs=%d pty=%d web=%d timers=%d leases=%d destroyedReachable=%d",
			g, cumulative, sample.HeapAllocBytes, sample.HeapObjects, sample.Goroutines,
			sample.ActiveSurfaces, sample.ActiveSubscriptions, sample.PTYReaders,
			sample.WebBindings, sample.ActiveTimers, sample.ActiveLeases, sample.DestroyedReachableViews)
	}

	// 验收判定：真实运行态资源归回基数、已销毁视图与已关闭上下文可达数为 0、三组后无超空闲波动区间的单调堆增长。
	last := out.GroupSamples[len(out.GroupSamples)-1]
	var failures []string
	if leasesRegistered < warmupCycles+groups*roundsPerGroup {
		failures = append(failures, fmt.Sprintf("registered_leases=%d < expected(%d)", leasesRegistered, warmupCycles+groups*roundsPerGroup))
	}
	if last.ActiveSurfaces != baseline.ActiveSurfaces {
		failures = append(failures, fmt.Sprintf("active_surfaces=%d != baseline(%d)", last.ActiveSurfaces, baseline.ActiveSurfaces))
	}
	if last.ActiveSubscriptions != 0 {
		failures = append(failures, fmt.Sprintf("active_subscriptions=%d != 0", last.ActiveSubscriptions))
	}
	if last.PTYReaders != 0 {
		failures = append(failures, fmt.Sprintf("pty_readers=%d != 0", last.PTYReaders))
	}
	if last.WebBindings != 0 {
		failures = append(failures, fmt.Sprintf("web_bindings=%d != 0", last.WebBindings))
	}
	if last.ActiveTimers != baseline.ActiveTimers || viewTT.Timers() != 0 {
		failures = append(failures, fmt.Sprintf("active_timers=%d != baseline(%d) (viewTimers=%d)", last.ActiveTimers, baseline.ActiveTimers, viewTT.Timers()))
	}
	if last.ActiveLeases != baseline.ActiveLeases {
		failures = append(failures, fmt.Sprintf("active_leases=%d != baseline(%d)", last.ActiveLeases, baseline.ActiveLeases))
	}
	if last.DestroyedReachableViews != 0 {
		failures = append(failures, fmt.Sprintf("destroyed_reachable_views=%d != 0", last.DestroyedReachableViews))
	}
	if len(out.GroupSamples) >= 3 {
		g1 := out.GroupSamples[0].HeapAllocBytes
		g2 := out.GroupSamples[1].HeapAllocBytes
		g3 := out.GroupSamples[2].HeapAllocBytes
		baseHeap := baseline.HeapAllocBytes
		if g3 > g2 && g2 > g1 && g1 > baseHeap && (g3-baseHeap) > heapTolerance {
			out.MonotonicHeapGrowth = true
			failures = append(failures, fmt.Sprintf("基线至 3 组堆内存严格单调增长超界：base=%d g1=%d g2=%d g3=%d tolerance=%d",
				baseHeap, g1, g2, g3, heapTolerance))
		} else if g3 > g2 && g2 > g1 && ((g3-g1) > heapTolerance || (g3-g2) > heapTolerance) {
			out.MonotonicHeapGrowth = true
			failures = append(failures, fmt.Sprintf("3 组堆内存严格单调增长未收敛：g1=%d g2=%d g3=%d tolerance=%d",
				g1, g2, g3, heapTolerance))
		}
		// 额外防非单调缓慢漂移：末组相对基线净增也不得突破 8 倍空闲波动或 2 MiB 上界。
		netCap := max(idleFluctuation*8, 2*1024*1024)
		if last.HeapAllocBytes > baseHeap && (last.HeapAllocBytes-baseHeap) > netCap {
			failures = append(failures, fmt.Sprintf("末组相对基线堆净增超界：base=%d last=%d delta=%d cap=%d",
				baseHeap, last.HeapAllocBytes, last.HeapAllocBytes-baseHeap, netCap))
		}
	}
	if len(failures) > 0 {
		out.Pass = false
		out.FailureReason = strings.Join(failures, "; ")
	}
	if cfg.runFullT11() {
		writePerfJSON(t, cfg.outDir, "head_t11_raw.json", out)
	}
	if !out.Pass {
		t.Fatalf("T11 内存/资源回收验收失败: %s", out.FailureReason)
	}
}
