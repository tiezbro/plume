// t01_selbar_parity_test.go 回归验证 Bug #018（T01 缺口 #60）：
// 灵动岛展开列表选中行在亮/暗双主题下左缘无蓝色激活竖条（selbar）像素且零响应式违规。
package status

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/mascot"
	"plume/internal/ui/tokens/theme"
)

func TestIssue018StatusIslandSelectedRowHasNoBlueLeftSelbar(t *testing.T) {
	snap := Snapshot{
		State:    StateDone,
		Headline: "2 个子智能体已完成",
		Elapsed:  "04s",
		Items: []AgentItem{
			{
				ID:          "t-sel-1",
				Title:       "审查左侧选中样式",
				Role:        "explore",
				Variant:     "circle",
				Avatar:      display.Avatar{Shape: "circle", Color: "blue"},
				MascotState: mascot.StateDone,
				State:       StateDone,
				Elapsed:     "04s",
				Selected:    true,
			},
			{
				ID:          "t-sel-2",
				Title:       "核验列表对齐",
				Role:        "verify",
				Variant:     "squircle",
				Avatar:      display.Avatar{Shape: "squircle", Color: "violet"},
				MascotState: mascot.StateDone,
				State:       StateDone,
				Elapsed:     "03s",
				Selected:    false,
			},
		},
	}

	for _, dark := range []bool{false, true} {
		p := theme.Compute(dark, s.RGB(37, 99, 235), 0.5)
		p.Reduced = true
		openSig := ui.NewSignal(true)
		tt := ui.NewTester(func() {
			theme.With(p, func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell), s.Padding(16)).Children(func() {
					StatusIsland(Options{
						Key:      "subagents-status-island-selbar",
						Open:     openSig,
						Snapshot: func() Snapshot { return snap },
					})
				})
			})
		}, 620, 400)
		tt.SetScale(2)
		tt.Frame()
		tt.Frame()

		// 核验选中行左边缘无 p.Accent 蓝色激活竖条像素（极简列表行仅呈现纯任务名，无 selbar）。
		rowBtn, ok := tt.AccessByRole(ui.RoleButton, "审查左侧选中样式")
		if !ok {
			t.Fatalf("[dark=%v] 未找到展开态选中子智能体行，texts=%q", dark, tt.Texts())
		}
		img := tt.Image()
		b := img.Bounds()
		// 扫描选中行左侧 [-8, +4) 逻辑像素（2x 下 [-16, +8) 设备像素）区域，确保无高饱和蓝色竖条（B-R > 60）。
		blueCols := 0
		x0 := max(b.Min.X, int((rowBtn.Bounds.X-8)*2))
		x1 := min(b.Max.X, int((rowBtn.Bounds.X+4)*2))
		y0 := max(b.Min.Y, int((rowBtn.Bounds.Y+6)*2))
		y1 := min(b.Max.Y, int((rowBtn.Bounds.Y+rowBtn.Bounds.H-6)*2))
		for x := x0; x < x1; x++ {
			blueInCol := 0
			for y := y0; y < y1; y++ {
				off := img.PixOffset(x, y)
				r, g, bl := int(img.Pix[off]), int(img.Pix[off+1]), int(img.Pix[off+2])
				if bl-r > 60 && bl > g+20 {
					blueInCol++
				}
			}
			if blueInCol >= 12 {
				blueCols++
			}
		}
		if blueCols > 0 {
			t.Fatalf("[dark=%v] 选中行左侧检测到 %d 列蓝色激活竖条像素，必须彻底移除 selbar", dark, blueCols)
		}
		assertCleanReactive(t, tt)
		tt.Close()
	}
}
