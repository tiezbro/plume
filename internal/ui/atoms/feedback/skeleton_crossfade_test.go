// skeleton_crossfade_test.go 验证 SkeletonCrossFade 首帧防误闪、180ms 交叉淡出、
// 二次刷新防快闪延迟、减弱动效瞬切与稳态 0fps 停钟。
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

func TestSkeletonCrossFadeTransitionDelayAndZeroFPSIdle(t *testing.T) {
	loadingSig := ui.NewSignal(true)
	reducedSig := ui.NewSignal(false)

	tester := ui.NewTester(func() {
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
			SkeletonCrossFade(SkeletonCrossFadeSpec{
				Key:       "test-cf",
				Loading:   loadingSig.Get,
				DelayShow: 200 * time.Millisecond,
				Skeleton: func() {
					SkeletonCard("test-cf-sk", 2)
				},
				Content: func() {
					ui.Text("真实内容主体")
				},
			})
		})
	}, 480, 320)
	defer tester.Close()

	// 1. 首帧 loading=true：应仅展示骨架屏，绝不误闪真实内容或空态。
	tester.Frame()
	if !hasStatusRoleNode(tester) {
		t.Fatal("首帧 loading=true 时应挂载 RoleStatus 骨架屏")
	}
	if tester.HasText("真实内容主体") {
		t.Fatal("loading=true 期间不得提前挂载真实内容")
	}

	// 2. 数据到达：切至真实内容同时骨架执行 180ms 交叉淡出，推进 260ms 后卸载骨架并停钟（0fps）。
	loadingSig.Set(false)
	tester.Advance(16 * time.Millisecond)
	if !tester.HasText("真实内容主体") || !hasStatusRoleNode(tester) {
		t.Fatal("常规动效下应同时展示真实内容与交叉淡出中的骨架遮罩")
	}
	for range 20 {
		tester.Advance(16 * time.Millisecond)
	}
	if hasStatusRoleNode(tester) {
		t.Fatal("180ms 交叉淡出完成后骨架遮罩必须彻底卸载")
	}
	if tester.Animating() {
		t.Fatal("骨架淡出与内容显影收敛后必须严格 0fps 停钟")
	}

	// 3. 二次快速刷新（100ms < DelayShow=200ms）：全程保留内容，不闪骨架。
	loadingSig.Set(true)
	tester.Advance(100 * time.Millisecond)
	if hasStatusRoleNode(tester) || !tester.HasText("真实内容主体") {
		t.Fatal("未超过 DelayShow 的二次快速刷新不得闪回骨架屏")
	}
	loadingSig.Set(false)
	tester.Advance(32 * time.Millisecond)
	if tester.Animating() {
		t.Fatal("快速刷新结束后不应残留帧循环")
	}

	// 4. 二次慢刷新（超过 DelayShow=200ms）：温和显示骨架；开启 ReduceMotion 后就绪即瞬切停钟。
	loadingSig.Set(true)
	tester.Advance(240 * time.Millisecond)
	if !hasStatusRoleNode(tester) {
		t.Fatal("超过 DelayShow 的慢刷新应温和展示骨架屏")
	}
	reducedSig.Set(true)
	tester.Frame()
	loadingSig.Set(false)
	tester.Frame()
	if hasStatusRoleNode(tester) || !tester.HasText("真实内容主体") {
		t.Fatal("ReduceMotion 下加载完成应零帧瞬切至真实内容")
	}
	if tester.Animating() {
		t.Fatal("ReduceMotion 下瞬切后必须严格 0fps 停钟")
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在 StaticEffects=%v", se)
	}
}
