// overlays_cmdk_backdrop_exit_regression_test.go 回归验证 Cmd+K 命令面板常驻遮罩在浅/深双主题下关闭退场逐帧平滑衰减、半途折返、减弱动效瞬切与停稳零空转（#017）。
package overlays

import (
	"fmt"
	"image/color"
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/theme"
)

func cmdKPixelDiffL1(a, b color.RGBA) float64 {
	return math.Abs(float64(a.R)-float64(b.R)) +
		math.Abs(float64(a.G)-float64(b.G)) +
		math.Abs(float64(a.B)-float64(b.B))
}

func formatCmdKRatios(xs []float64) string {
	out := ""
	for i, v := range xs {
		if i > 0 {
			out += " -> "
		}
		out += fmt.Sprintf("%.3f", v)
	}
	return out
}

func assertCmdKSmoothExit(t *testing.T, label string, ratios []float64) {
	t.Helper()
	frozenHigh := 0
	for _, r := range ratios {
		if r >= 0.98 {
			frozenHigh++
		} else {
			break
		}
	}
	if frozenHigh > 1 {
		t.Fatalf("%s 退场前段连续 %d 帧死锁在 >=0.98（存在遮罩冻结）：%s", label, frozenHigh, formatCmdKRatios(ratios))
	}
	midDistinct := 0
	prevMid := 2.0
	lastNonZero := 0.0
	for i, r := range ratios {
		if i > 0 && r > ratios[i-1]+0.015 {
			t.Fatalf("%s 第 %d 帧出现反向回跳：prev=%.3f cur=%.3f (%s)", label, i, ratios[i-1], r, formatCmdKRatios(ratios))
		}
		if r > 0.005 {
			lastNonZero = r
		}
		if r > 0.02 && r < 0.95 && prevMid-r >= 0.03 {
			midDistinct++
			prevMid = r
		}
	}
	if midDistinct < 4 {
		t.Fatalf("%s 缺少平滑中间过渡帧（仅 %d 个递减中间帧）：%s", label, midDistinct, formatCmdKRatios(ratios))
	}
	if lastNonZero > 0.12 {
		t.Fatalf("%s 末帧断崖蒸发：倒数最后非零帧残留=%.3f (>0.12)：%s", label, lastNonZero, formatCmdKRatios(ratios))
	}
	if final := ratios[len(ratios)-1]; final > 0.005 {
		t.Fatalf("%s 退场结束后未归零：final=%.3f (%s)", label, final, formatCmdKRatios(ratios))
	}
}

func assertCmdKSmoothOpen(t *testing.T, label string, ratios []float64) {
	t.Helper()
	if len(ratios) < 14 {
		t.Fatalf("%s 打开采样帧数不足: %d", label, len(ratios))
	}
	if ratios[0] <= 0.04 || ratios[0] >= 0.28 {
		t.Fatalf("%s 打开首帧应轻柔起步于 (0.04, 0.28) 告别 cur=0 白顿：first=%.3f (%s)", label, ratios[0], formatCmdKRatios(ratios))
	}
	midDistinct := 0
	prevMid := -1.0
	for i, r := range ratios {
		if i > 0 {
			if r < ratios[i-1]-0.015 {
				t.Fatalf("%s 打开第 %d 帧反向回退：prev=%.3f cur=%.3f (%s)", label, i, ratios[i-1], r, formatCmdKRatios(ratios))
			}
			if step := r - ratios[i-1]; step > 0.28 {
				t.Fatalf("%s 打开第 %d 帧单步硬跳过大（%.3f > 0.28）：%s", label, i, step, formatCmdKRatios(ratios))
			}
		}
		if r > 0.05 && r < 0.97 && r-prevMid >= 0.03 {
			midDistinct++
			prevMid = r
		}
	}
	if midDistinct < 6 {
		t.Fatalf("%s 打开缺少平滑中间帧（仅 %d 帧）：%s", label, midDistinct, formatCmdKRatios(ratios))
	}
	if final := ratios[len(ratios)-1]; final < 0.99 {
		t.Fatalf("%s 打开 14 帧后未平稳落定：final=%.3f (%s)", label, final, formatCmdKRatios(ratios))
	}
}

func TestCmdKBackdropExitSmoothDecayReopenAndReduced(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &state.App{}
			a.Prefs.ReduceMotion = "off"
			h := &Host{
				SessionActionsHost: SessionActionsHost{
					ProjectNameForSession: func(session.Summary) string { return "" },
				},
			}
			v := newView(a, h)
			p := theme.Compute(tc.dark, state.AccentPresets[0].Color, 0.5)
			baseBG := s.RGB(230, 236, 244)

			tt := ui.NewTesterWith(func() {
				ui.Current().Root().Style(s.Background(baseBG))
				theme.With(p, func() {
					v.buildCmdKOverlay(a.MainWindow())
				})
			}, 900, 660, ui.TesterOptions{Now: time.Unix(2000, 0)})
			tt.SetLocale("zh-Hans")
			tt.SetDark(tc.dark)
			tt.Frame()

			const backdropX, backdropY = 12, 12
			baseBackdrop := tt.Image().RGBAAt(backdropX, backdropY)

			// 1. 打开 Cmd+K 并逐帧采样打开 14 帧暗幕平滑曲线（无首帧 0 白顿、无硬跳、停稳零空转）。
			a.MainWindow().CmdK.Open = true
			a.Signals.Notify(kit.DomainOverlays)
			var openRaw []float64
			for range 14 {
				tt.Frame()
				openRaw = append(openRaw, cmdKPixelDiffL1(baseBackdrop, tt.Image().RGBAAt(backdropX, backdropY)))
			}
			tt.Frame()

			fullBackdrop := tt.Image().RGBAAt(backdropX, backdropY)
			fullDiff := cmdKPixelDiffL1(baseBackdrop, fullBackdrop)
			if fullDiff < 150 {
				t.Fatalf("[%s] 稳态全开 Cmd+K 暗幕对比度不足：base=%v full=%v diff=%.1f", tc.name, baseBackdrop, fullBackdrop, fullDiff)
			}
			openRatios := make([]float64, len(openRaw))
			for i, v := range openRaw {
				openRatios[i] = v / fullDiff
			}
			t.Logf("[%s] cmdk open 14f backdrop ratios: %s", tc.name, formatCmdKRatios(openRatios))
			assertCmdKSmoothOpen(t, tc.name+" cmdk backdrop", openRatios)
			if tt.FrameRequested() {
				t.Fatalf("[%s] Cmd+K 打开停稳后不应继续请求帧", tc.name)
			}

			// 2. 触发关闭并逐帧采样纯遮罩区像素衰减 14 帧。
			a.MainWindow().CmdK.Open = false
			a.Signals.Notify(kit.DomainOverlays)

			var ratios []float64
			for range 14 {
				tt.Frame()
				ratios = append(ratios, cmdKPixelDiffL1(baseBackdrop, tt.Image().RGBAAt(backdropX, backdropY))/fullDiff)
			}
			t.Logf("[%s] cmdk exit 14f backdrop ratios: %s", tc.name, formatCmdKRatios(ratios))
			assertCmdKSmoothExit(t, tc.name+" cmdk backdrop", ratios)
			if tt.FrameRequested() {
				t.Fatalf("[%s] Cmd+K 退场停稳后不应继续请求帧", tc.name)
			}

			// 3. 退场半途折返重新打开：平滑回升无断崖。
			a.MainWindow().CmdK.Open = true
			a.Signals.Notify(kit.DomainOverlays)
			tt.Frame()
			tt.Advance(300 * time.Millisecond)
			tt.Frame()

			a.MainWindow().CmdK.Open = false
			a.Signals.Notify(kit.DomainOverlays)
			for range 4 {
				tt.Frame()
			}
			midRatio := cmdKPixelDiffL1(baseBackdrop, tt.Image().RGBAAt(backdropX, backdropY)) / fullDiff
			if midRatio <= 0.10 || midRatio >= 0.90 {
				t.Fatalf("[%s] Cmd+K 退场中段遮罩进度应在 (0.10, 0.90)，got=%.3f", tc.name, midRatio)
			}
			a.MainWindow().CmdK.Open = true
			a.Signals.Notify(kit.DomainOverlays)
			tt.Frame()
			reopenFirst := cmdKPixelDiffL1(baseBackdrop, tt.Image().RGBAAt(backdropX, backdropY)) / fullDiff
			if reopenFirst < midRatio-0.02 {
				t.Fatalf("[%s] Cmd+K 半途折返首帧不应倒跌跳零：mid=%.3f first=%.3f", tc.name, midRatio, reopenFirst)
			}
			tt.Frame()
			tt.Frame()
			reopenRising := cmdKPixelDiffL1(baseBackdrop, tt.Image().RGBAAt(backdropX, backdropY)) / fullDiff
			if reopenRising <= midRatio+0.05 {
				t.Fatalf("[%s] Cmd+K 半途折返后遮罩应平滑回升：mid=%.3f rising=%.3f", tc.name, midRatio, reopenRising)
			}
			tt.Advance(260 * time.Millisecond)
			tt.Frame()
			if settled := cmdKPixelDiffL1(baseBackdrop, tt.Image().RGBAAt(backdropX, backdropY)) / fullDiff; settled < 0.98 {
				t.Fatalf("[%s] Cmd+K 折返落定后遮罩应回到满浓度：got=%.3f", tc.name, settled)
			}
			if tt.FrameRequested() {
				t.Fatalf("[%s] Cmd+K 折返落定后不应继续请求帧", tc.name)
			}

			// 4. ReduceMotion="on" 单帧瞬切并停稳零空转。
			a.Prefs.ReduceMotion = "on"
			a.MainWindow().CmdK.Open = false
			a.Signals.Notify(kit.DomainOverlays)
			tt.Frame()
			if got := tt.Image().RGBAAt(backdropX, backdropY); got != baseBackdrop {
				t.Fatalf("[%s] ReduceMotion=on 关闭 Cmd+K 应单帧清除暗幕：got=%v want=%v", tc.name, got, baseBackdrop)
			}
			if tt.FrameRequested() {
				t.Fatalf("[%s] ReduceMotion=on 关闭 Cmd+K 后不应继续请求帧", tc.name)
			}

			if u := tt.Untracked(); len(u) > 0 {
				t.Fatalf("Untracked=%v", u)
			}
			if w := tt.OwnedWrites(); len(w) > 0 {
				t.Fatalf("OwnedWrites=%v", w)
			}
			if se := tt.StaticEffects(); len(se) > 0 {
				t.Fatalf("StaticEffects=%v", se)
			}
		})
	}
}
