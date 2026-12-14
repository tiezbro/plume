// panel_plan_008_test.go 回归验证需求 #008 第 6 项（右侧计划面板极简去过度设计）：
// 1. 进行中状态彻底消灭转圈 spinner，替换为与中栏 100% 同源的 3×2 六点顺时针波浪呼吸脉冲点阵；
// 2. 彻底砍掉「节点/总览/报告」三套 Tab 监控后台、满屏工具调用时间线流水账与重复关联子智能体列表；
// 3. 保留极其清爽的计划节点细节查看与编辑（零套娃外框）并导出浅/深双主题 2x PNG 供逐像素视觉核验。
package plan

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	corewf "plume/internal/core/agent/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func planColorDiffL1(a, b color.RGBA) int {
	dr := int(a.R) - int(b.R)
	if dr < 0 {
		dr = -dr
	}
	dg := int(a.G) - int(b.G)
	if dg < 0 {
		dg = -dg
	}
	db := int(a.B) - int(b.B)
	if db < 0 {
		db = -db
	}
	return dr + dg + db
}

func TestRequirement008PlanPanelSixDotPulseZeroSpinnerAndMinimalDetail(t *testing.T) {
	// 1. 2x 逐像素验证进行中状态为 3×2 六点顺时针波浪脉冲（圆环空区 0 残影 + ReduceMotion 停钟）。
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		t.Run("pulse_"+tc.name, func(t *testing.T) {
			p := kit.PlumePalette(tc.dark, s.Hex("#339cff"), 0.5)
			reducedSig := ui.NewSignal(false)
			const canvas = 40

			tt := ui.NewTester(func() {
				res := theme.NewResolver(func() theme.Target {
					return theme.Target{Dark: tc.dark, Accent: theme.AccentBlue, Contrast: 0.5, Reduced: reducedSig.Get()}
				})
				theme.Bind(res)
				ui.Box().Style(
					s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell),
					s.Align(s.Center), s.Justify(s.Center),
				).Children(func() {
					planStatusGlyphStatic("panel-pulse-"+tc.name, corewf.TodoInProgress, nil)
				})
			}, canvas, canvas)
			tt.SetScale(2)
			tt.Frame()
			tt.Frame()

			cx, cy := float64(canvas), float64(canvas)
			bgRGBA := color.RGBA{R: p.Shell.R, G: p.Shell.G, B: p.Shell.B, A: p.Shell.A}
			const dx, dy = 4.2, 4.2
			pts := [6][2]float64{
				{-dx, -dy / 2}, {0, -dy / 2}, {dx, -dy / 2},
				{dx, dy / 2}, {0, dy / 2}, {-dx, dy / 2},
			}
			sampleDot := func(img *image.RGBA, ox, oy float64) float64 {
				px0, py0 := int(math.Round(cx+ox*2)), int(math.Round(cy+oy*2))
				var sum float64
				n := 0
				for y := py0 - 1; y <= py0+1; y++ {
					for x := px0 - 1; x <= px0+1; x++ {
						sum += float64(planColorDiffL1(img.RGBAAt(x, y), bgRGBA))
						n++
					}
				}
				return sum / float64(n)
			}

			var waveOrder []int
			for f := 0; f < 10; f++ {
				if f > 0 {
					tt.Advance(120 * time.Millisecond)
				}
				tt.Frame()
				img := tt.Image()
				cp := image.NewRGBA(img.Bounds())
				draw.Draw(cp, img.Bounds(), img, img.Bounds().Min, draw.Src)

				for _, emptyPt := range [][2]float64{{0, 0}, {0, -6.0}, {0, 6.0}, {-6.4, 0}, {6.4, 0}} {
					ex, ey := int(math.Round(cx+emptyPt[0]*2)), int(math.Round(cy+emptyPt[1]*2))
					if d := planColorDiffL1(cp.RGBAAt(ex, ey), bgRGBA); d > 12 {
						t.Fatalf("[%s] frame %d 空区检出疑似旧 spinner 残影 diff=%d", tc.name, f, d)
					}
				}

				bestI, bestV, minV := 0, -1.0, 1e9
				for i, pt := range pts {
					v := sampleDot(cp, pt[0], pt[1])
					if v > bestV {
						bestV, bestI = v, i
					}
					if v < minV {
						minV = v
					}
				}
				if len(waveOrder) == 0 || waveOrder[len(waveOrder)-1] != bestI {
					waveOrder = append(waveOrder, bestI)
				}
				if minV < 70 || bestV-minV < 55 {
					t.Fatalf("[%s] frame %d 六点脉冲波浪层次不足：min=%.1f max=%.1f", tc.name, f, minV, bestV)
				}
			}
			if len(waveOrder) < 6 {
				t.Fatalf("[%s] 周期内最亮点覆盖不足 6 颗：waveOrder=%v", tc.name, waveOrder)
			}
			for i := 1; i < len(waveOrder); i++ {
				if want := (waveOrder[i-1] + 1) % 6; waveOrder[i] != want {
					t.Fatalf("[%s] 未按顺时针轮动：waveOrder=%v", tc.name, waveOrder)
				}
			}

			reducedSig.Set(true)
			tt.Frame()
			img0 := image.NewRGBA(tt.Image().Bounds())
			draw.Draw(img0, img0.Bounds(), tt.Image(), img0.Bounds().Min, draw.Src)
			tt.Advance(360 * time.Millisecond)
			tt.Frame()
			img1 := tt.Image()
			diffSum := 0
			for y := 0; y < img0.Bounds().Dy(); y++ {
				for x := 0; x < img0.Bounds().Dx(); x++ {
					diffSum += planColorDiffL1(img0.RGBAAt(x, y), img1.RGBAAt(x, y))
				}
			}
			if diffSum != 0 {
				t.Fatalf("[%s] ReduceMotion=true 时六点脉冲必须停钟，diffSum=%d", tc.name, diffSum)
			}
			assertNoReactiveIssues(t, tt)
		})
	}

	// 2. 验证右侧计划面板极简形态（0 三 Tab、0 工具时间线、0 重复关联子智能体列表）并按需导出浅/深 2x PNG。
	m := locales.In("")
	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		t.Run("minimal_"+tc.name, func(t *testing.T) {
			sid := "sess-008-" + tc.name
			a := &state.App{CurrentID: sid}
			a.AgentRuntime.Workflow.EnsureInit()
			a.AgentRuntime.Workflow.Plans.SyncExecutionPlan(sid, &corewf.UnifiedPlan{
				PlanID: "plan-008", SessionID: sid,
				Goal:  "极致极简去过度设计重构",
				Phase: corewf.PhaseRunning,
				Steps: []corewf.PlanStep{
					{ID: "s1", Title: "收口胶囊正上方锚定极简浮层", State: corewf.TodoCompleted, DurationSec: 22},
					{
						ID: "s2", Title: "精简计划卡片与右侧计划节点视图", State: corewf.TodoInProgress, DurationSec: 18,
						DetailMarkdown: "### 核心改造要点\n\n- 回归纯粹计划节点设计文档与目标文件清单\n- 保留简洁步骤步进与历史 Markdown 计划原文兼容入口\n- 进行中状态统一采用 3×2 六点呼吸脉冲点阵",
						Comments:       []string{"确保浅/深双主题零套娃嵌套边框"},
						Files:          []string{"internal/app/panel/plan/panel_plan_detail_header.go", "internal/app/panel/plan/panel_plan_detail_exec.go"},
					},
					{ID: "s3", Title: "完成双主题 2x 截图与全量门禁校验", State: corewf.TodoPending},
				},
			})
			a.AgentRuntime.Workflow.Plans.SelectStep(sid, "s2")
			ref := statewf.PanelTabRef{ID: 80, Kind: "plan", Owner: statewf.PanelOwnerKey{SessionID: sid}}
			p := kit.PlumePalette(tc.dark, s.Hex("#339cff"), 0.5)

			tt := ui.NewTester(func() {
				ui.Current().Root().Style(s.Background(p.Shell))
				theme.With(p, func() {
					BuildPlanPane(a, &Host{OnOpenFile: func(string) {}}, ref)
				})
			}, 440, 680)
			tt.SetScale(2)
			tt.Frame()
			tt.Frame()

			for _, banned := range []string{m.PlanDetailTabOverview(), m.PlanNodeTimelineHeading(), m.PlanNodeSubagentsHeading()} {
				if tt.HasText(banned) {
					t.Fatalf("[%s] 极简右侧计划面板不应再包含冗余区块 %q，texts=%q", tc.name, banned, tt.Texts())
				}
			}
			for _, want := range []string{"精简计划卡片与右侧计划节点视图", "核心改造要点", "确保浅/深双主题零套娃嵌套边框", "internal/app/panel/plan/panel_plan_detail_exec.go"} {
				if !tt.HasText(want) {
					t.Fatalf("[%s] 极简右侧计划面板缺少关键内容 %q，texts=%q", tc.name, want, tt.Texts())
				}
			}
			if outDir := strings.TrimSpace(os.Getenv("PLUME_021_VISUAL_DIR")); outDir != "" {
				savePNG2x(t, outDir, fmt.Sprintf("panel_plan_008_minimal_%s_2x.png", tc.name), tt.Image())
			}
			assertNoReactiveIssues(t, tt)
		})
	}
}
