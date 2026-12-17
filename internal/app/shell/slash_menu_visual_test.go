// slash_menu_visual_test.go 端到端回归验证 `/` 斜杠命令浮层的极简美学契约（#007）、明暗渲染、干净输入框与窄窗布局。
package shell

import (
	"math"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

func TestSlashMenuVisualLayoutHierarchyAndNarrowViewport(t *testing.T) {
	for _, dark := range []bool{false, true} {
		mode := "light"
		if dark {
			mode = "dark"
		}
		t.Run(mode, func(t *testing.T) {
			t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

			h := newHarness(t)
			setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
			if dark {
				h.app.Prefs.Theme = string(mygo.ThemeDark)
				h.tester.SetDark(true)
			} else {
				h.app.Prefs.Theme = string(mygo.ThemeLight)
				h.tester.SetDark(false)
			}

			workDir := t.TempDir()
			sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, workDir)
			cmdDir := filepath.Join(workDir, ".plume", "commands")
			writeTestCommandFile(t, cmdDir, "audit.md", "---\ndescription: 执行全量安全审计\nargument-hint: [scope]\n---\nAudit $ARGUMENTS\n")
			writeTestCommandFile(t, cmdDir, "release.md", "---\ndescription: 发布新版本\nargument-hint: <tag>\n---\nRelease $ARGUMENTS\n")

			h.settle()
			if err := h.tester.Focus("消息"); err != nil {
				t.Fatalf("聚焦输入框失败：%v", err)
			}
			h.tester.Type("/")
			h.tester.Frame()
			h.applyUntil("加载工作区命令", func() bool {
				return !h.app.Composer.Ac.ExtCacheLoading && len(h.app.Composer.Ac.Commands) == 2
			})
			h.settle()

			m := locales.In("zh")
			if !h.app.Composer.Ac.Open {
				t.Fatalf("输入 / 应弹出命令菜单")
			}

			// 1. 浮层宽度严格齐平输入框卡片（WidthMatchAnchor），紧贴输入框上方。
			menu, ok := h.tester.AccessByRole(ui.RoleMenu, m.AcGroupCommands())
			if !ok {
				t.Fatalf("找不到命令菜单 RoleMenu，texts=%q", h.tester.Texts())
			}
			cardBounds := h.app.Composer.ComposerHandle.Bounds()
			if cardBounds.W > 0 {
				if math.Abs(float64(menu.Bounds.W-cardBounds.W)) > 1.5 {
					t.Fatalf("命令浮层宽度应与输入框卡片严丝合缝齐平：menu.W=%.1f card.W=%.1f", menu.Bounds.W, cardBounds.W)
				}
				if math.Abs(float64(menu.Bounds.X-cardBounds.X)) > 1.5 {
					t.Fatalf("命令浮层左缘应与输入框卡片对齐：menu.X=%.1f card.X=%.1f", menu.Bounds.X, cardBounds.X)
				}
			}

			// 校验明暗两态浮层底面像素亮度符合预期。
			img := h.tester.Image()
			luma := regionMeanLuma(img, int(menu.Bounds.X)+20, int(menu.Bounds.Y)+2, int(menu.Bounds.X)+140, int(menu.Bounds.Y)+5)
			if dark && luma > 90 {
				t.Fatalf("暗黑模式下命令浮层底色应偏暗（<=90），实际=%.1f", luma)
			}
			if !dark && luma < 200 {
				t.Fatalf("浅色模式下命令浮层底色应偏亮（>=200），实际=%.1f", luma)
			}

			// 2. 极简美学契约（#007）：零顶栏、零底栏快捷键条、零冗余分组标题、零重复「内置」徽标、零方括号参数占位。
			for _, node := range h.tester.AccessAll() {
				if node.Role == ui.RoleText && node.Name == m.AcGroupCommands() {
					t.Fatalf("极简斜杠菜单不应再渲染顶栏「%s」文本节点，texts=%q", m.AcGroupCommands(), h.tester.Texts())
				}
			}
			texts := h.tester.Texts()
			for _, forbidden := range []string{m.AcBadgeBuiltin(), m.CmdGroupCustom(), "[scope]", "<tag>", m.PlanArgHint(), "Esc"} {
				if forbidden != "" && h.tester.HasText(forbidden) {
					t.Fatalf("极简命令菜单不应再渲染冗余文本 %q，texts=%q", forbidden, texts)
				}
			}
			for _, txt := range texts {
				if strings.Contains(txt, "[scope] · ") || strings.Contains(txt, "<tag> · ") {
					t.Fatalf("参数提示不应拼接进说明文本，发现 %q", txt)
				}
			}

			// 3. 统一 34px 单行清晰展示命令名与描述。
			for _, want := range []string{"/compact", "/plan", "/audit", "执行全量安全审计", "/release", "发布新版本"} {
				if !h.tester.HasText(want) {
					t.Fatalf("命令菜单应展示 %q，texts=%q", want, texts)
				}
			}
			rowPlan, okPlan := h.tester.AccessByRole(ui.RoleMenuItem, "/plan")
			if !okPlan || math.Abs(float64(rowPlan.Bounds.H-kit.CommandMenuSingleRowH)) > 1.5 {
				t.Fatalf("斜杠命令行高应统一为 %.0f，ok=%v bounds=%+v", kit.CommandMenuSingleRowH, okPlan, rowPlan.Bounds)
			}
			// 3b. 通栏满宽轻选中条（#008）：严禁左右缩进与圆角盒套盒。
			if leftInset := rowPlan.Bounds.X - menu.Bounds.X; leftInset > 1.5 {
				t.Fatalf("通栏菜单行不应存在左缩进盒套盒：leftInset=%.1f (menu=%+v row=%+v)", leftInset, menu.Bounds, rowPlan.Bounds)
			}
			if rightInset := (menu.Bounds.X + menu.Bounds.W) - (rowPlan.Bounds.X + rowPlan.Bounds.W); rightInset > 1.5 {
				t.Fatalf("通栏菜单行不应存在右缩进盒套盒：rightInset=%.1f (menu=%+v row=%+v)", rightInset, menu.Bounds, rowPlan.Bounds)
			}

			// 4. 输入 /plan 后输入框内绝无多余灰色参数提示行，且 /plan 仅为纯主题蓝文字、零浅蓝底色块。
			h.tester.Type("plan")
			h.settle()
			if h.tester.HasText(m.PlanArgHint()) {
				t.Fatalf("输入 /plan 后输入框正文下方不应再出现多余灰色参数提示 %q，texts=%q", m.PlanArgHint(), h.tester.Texts())
			}
			// 像素级校验输入框内 /plan 存在纯主题蓝文字像素，但文本行紧贴空白背景带绝无浅蓝胶囊底色块。
			imgPlan := h.tester.Image()
			inputRect, okInput := h.tester.Find("消息")
			if !okInput {
				t.Fatalf("找不到消息输入框区域")
			}
			inX0 := max(imgPlan.Bounds().Min.X, int(inputRect.X)+6)
			inX1 := min(imgPlan.Bounds().Max.X, int(inputRect.X)+120)
			inY0 := max(imgPlan.Bounds().Min.Y, int(inputRect.Y)+4)
			inY1 := min(imgPlan.Bounds().Max.Y, int(inputRect.Y+inputRect.H)-4)
			accentTextPx, paleBlueBgPx := 0, 0
			for y := inY0; y < inY1; y++ {
				for x := inX0; x < inX1; x++ {
					px := imgPlan.RGBAAt(x, y)
					bMinusR := int(px.B) - int(px.R)
					if bMinusR > 55 && px.B > 170 {
						accentTextPx++
					} else if bMinusR >= 10 && bMinusR <= 32 {
						// 浅蓝色底色块（Accent.Alpha(0.09) 在浅底约 (237,246,255) / 深底约 (38,48,58)）的特征区间。
						if (!dark && px.R >= 225 && px.B >= 245) || (dark && px.R <= 55 && px.B <= 80 && px.B >= 40) {
							paleBlueBgPx++
						}
					}
				}
			}
			if accentTextPx < 10 {
				t.Fatalf("输入框 /plan 应保留纯净主题蓝文字像素（>=10），实际=%d", accentTextPx)
			}
			if paleBlueBgPx > 45 {
				t.Fatalf("输入框 /plan 不应再渲染浅蓝色底色块（淡蓝背景像素过高=%d），应仅保留纯主题蓝文字", paleBlueBgPx)
			}

			// 5. 回到 `/` 测试窄窗（680×720）不溢出且保持 34px 单行与键盘导航。
			for range 4 {
				h.tester.Key(0, ui.KeyBackspace)
			}
			h.settle()
			h.tester.Resize(680, 720)
			h.settle()
			narrowMenu, ok := h.tester.AccessByRole(ui.RoleMenu, m.AcGroupCommands())
			if !ok {
				t.Fatalf("窄窗 680×720 下命令菜单应仍可见，texts=%q", h.tester.Texts())
			}
			if narrowMenu.Bounds.X < -0.5 || narrowMenu.Bounds.Y < -0.5 ||
				narrowMenu.Bounds.X+narrowMenu.Bounds.W > 680.5 || narrowMenu.Bounds.Y+narrowMenu.Bounds.H > 720.5 {
				t.Fatalf("窄窗 680×720 下命令菜单超出窗口边界：bounds=%+v", narrowMenu.Bounds)
			}
			h.tester.Key(0, ui.KeyDown)
			h.tester.Frame()
			if !h.app.Composer.Ac.Open || h.app.Composer.Ac.Active != 1 {
				t.Fatalf("窄窗下按 Down 应平滑切换至第 2 项：open=%v active=%d", h.app.Composer.Ac.Open, h.app.Composer.Ac.Active)
			}
		})
	}
}
