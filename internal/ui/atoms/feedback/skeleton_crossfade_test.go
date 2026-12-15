// skeleton_crossfade_test.go 验证 SkeletonCrossFade 首屏 120ms 防快闪宽限期、
// 慢加载原位退场再显影（零双曝光重影）、二次刷新防快闪、减弱动效瞬切与稳态 0fps 停钟。
package feedback

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

func hasStatusRoleNode(tt *ui.Tester) bool {
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleStatus {
			return true
		}
	}
	return false
}

func assertCrossFadeClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在 Untracked=%v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在 OwnedWrites=%v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在 StaticEffects=%v", se)
	}
}

func newCrossFadeTester(t *testing.T, loadingSig, reducedSig *ui.Signal[bool], specFn func() SkeletonCrossFadeSpec) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     false,
				Accent:   theme.AccentBlue,
				Contrast: 0.5,
				Reduced:  reducedSig.Get(),
			}
		})
		theme.Bind(res)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			spec := specFn()
			spec.Loading = loadingSig.Get
			SkeletonCrossFade(spec)
		})
	}, 480, 320)
	t.Cleanup(tt.Close)
	return tt
}

func TestSkeletonCrossFadeFastInitialLoadSkipsSkeletonAndEmptyFlash(t *testing.T) {
	loadingSig := ui.NewSignal(true)
	reducedSig := ui.NewSignal(false)
	tt := newCrossFadeTester(t, loadingSig, reducedSig, func() SkeletonCrossFadeSpec {
		return SkeletonCrossFadeSpec{
			Key: "fast-cf",
			Skeleton: func() {
				SkeletonCard("fast-cf-sk", 2)
			},
			Content: func() {
				ui.Text("真实内容主体")
			},
		}
	})

	// 1. 首屏宽限期（<120ms）：既不误闪内容/空态，也不快闪骨架屏，且严格 0fps。
	tt.Frame()
	tt.Advance(48 * time.Millisecond)
	if hasStatusRoleNode(tt) {
		t.Fatal("首屏 120ms 宽限期内不应快闪骨架屏")
	}
	if tt.HasText("真实内容主体") {
		t.Fatal("loading=true 宽限期内不得提前挂载真实内容或空态")
	}
	if tt.Animating() {
		t.Fatal("首屏宽限等待期间应保持 0fps")
	}

	// 2. 在宽限期内数据返回：直接呈现内容，不启动 180ms 骨架遮罩且立停 0fps。
	loadingSig.Set(false)
	tt.Frame()
	if hasStatusRoleNode(tt) {
		t.Fatal("快加载完成后绝不应挂载骨架屏退场遮罩")
	}
	if !tt.HasText("真实内容主体") {
		t.Fatal("快加载完成后应立即展示真实内容")
	}
	if tt.Animating() {
		t.Fatal("快加载直达内容后必须保持 0fps 停钟")
	}
	assertCrossFadeClean(t, tt)
}

func TestSkeletonCrossFadeSlowLoadSequentialHandoffNoDoubleExposure(t *testing.T) {
	loadingSig := ui.NewSignal(true)
	reducedSig := ui.NewSignal(false)
	tt := newCrossFadeTester(t, loadingSig, reducedSig, func() SkeletonCrossFadeSpec {
		return SkeletonCrossFadeSpec{
			Key:       "slow-cf",
			DelayShow: 200 * time.Millisecond,
			Skeleton: func() {
				SkeletonCard("slow-cf-sk", 2)
			},
			Content: func() {
				ui.Text("真实内容主体")
			},
		}
	})

	// 1. 越过 120ms 宽限期后挂载骨架屏（绝不先闪内容）。
	tt.Frame()
	tt.Advance(140 * time.Millisecond)
	if !hasStatusRoleNode(tt) {
		t.Fatal("超过 120ms 宽限期后应展示原生骨架屏")
	}
	if tt.HasText("真实内容主体") {
		t.Fatal("骨架展示期不得提前挂载真实内容")
	}

	// 2. 数据到达后逐帧推进：先原位淡出骨架再显影内容，任何单帧都不得同时存在骨架与内容。
	loadingSig.Set(false)
	sawSkeletonExiting := false
	sawContentOnly := false
	for range 24 {
		tt.Advance(16 * time.Millisecond)
		hasSk := hasStatusRoleNode(tt)
		hasContent := tt.HasText("真实内容主体")
		if hasSk && hasContent {
			t.Fatal("骨架退场与内容显影严禁同帧重叠导致双曝光重影")
		}
		if hasSk {
			sawSkeletonExiting = true
		}
		if hasContent {
			sawContentOnly = true
		}
	}
	if !sawSkeletonExiting || !sawContentOnly {
		t.Fatalf("应依次经历骨架原位退场与内容显影: exiting=%v content=%v", sawSkeletonExiting, sawContentOnly)
	}
	if hasStatusRoleNode(tt) || !tt.HasText("真实内容主体") {
		t.Fatal("串行交接完成后应仅保留真实内容并彻底卸载骨架")
	}
	if tt.Animating() {
		t.Fatal("收敛后必须严格 0fps 停钟")
	}

	// 3. 二次快速刷新（100ms < DelayShow=200ms）：全程保留内容，不闪骨架。
	loadingSig.Set(true)
	tt.Advance(100 * time.Millisecond)
	if hasStatusRoleNode(tt) || !tt.HasText("真实内容主体") {
		t.Fatal("未超过 DelayShow 的二次快速刷新不得闪回骨架屏")
	}
	loadingSig.Set(false)
	tt.Advance(32 * time.Millisecond)
	if tt.Animating() {
		t.Fatal("二次快速刷新结束后不应残留帧循环")
	}

	// 4. 二次慢刷新（超过 DelayShow=200ms）后开启 ReduceMotion，就绪时零帧瞬切停钟。
	loadingSig.Set(true)
	tt.Advance(240 * time.Millisecond)
	if !hasStatusRoleNode(tt) {
		t.Fatal("超过 DelayShow 的慢刷新应温和展示骨架屏")
	}
	reducedSig.Set(true)
	tt.Frame()
	loadingSig.Set(false)
	tt.Frame()
	if hasStatusRoleNode(tt) || !tt.HasText("真实内容主体") {
		t.Fatal("ReduceMotion 下加载完成应零帧瞬切至真实内容")
	}
	if tt.Animating() {
		t.Fatal("ReduceMotion 下瞬切后必须严格 0fps 停钟")
	}
	assertCrossFadeClean(t, tt)
}

func TestSkeletonCrossFadeNegativeInitialDelayShowsImmediately(t *testing.T) {
	loadingSig := ui.NewSignal(true)
	reducedSig := ui.NewSignal(false)
	tt := newCrossFadeTester(t, loadingSig, reducedSig, func() SkeletonCrossFadeSpec {
		return SkeletonCrossFadeSpec{
			Key:          "imm-cf",
			InitialDelay: -1,
			Skeleton: func() {
				SkeletonCard("imm-cf-sk", 2)
			},
			Content: func() {
				ui.Text("即时模式内容")
			},
		}
	})

	tt.Frame()
	if !hasStatusRoleNode(tt) {
		t.Fatal("InitialDelay < 0 时应在首帧立即挂载骨架屏")
	}
	if tt.HasText("即时模式内容") {
		t.Fatal("首帧加载期不得挂载真实内容")
	}
	assertCrossFadeClean(t, tt)
}
