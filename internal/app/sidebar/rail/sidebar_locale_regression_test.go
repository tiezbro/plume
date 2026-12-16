// sidebar_locale_regression_test.go 验证真实侧栏入口的英文二级菜单、无障碍动作和短标题空间。
package rail

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func TestSidebarEnglishCustomizerActionsAndLocaleSwitch(t *testing.T) {
	fx := newShortcutTestFixture()
	a := &state.App{SidebarOpen: true}
	a.Prefs.SetSidebarTopNav([]string{state.SidebarTopNavHome, state.SidebarShortcutScheduled, state.SidebarShortcutSSH})
	h := &Host{PluginSlotsHost: fx.pluginSlotsHost()}
	rootBuilds := 0
	tt := ui.NewTester(func() {
		rootBuilds++
		theme.Bind(ui.NewSignal(theme.Compute(false, theme.AccentBlue, 0.5)))
		ui.Column().Style(s.Width(248), s.Height(s.Fill)).Children(func() { BuildSidebar(a, h, 248, 1, 40) })
		BuildSidebarShortcutsPicker(a, h)
	}, 920, 560)
	defer tt.Close()
	defer tt.SetLocale("")
	tt.SetLocale("en")
	tt.Frame()
	tt.Frame()
	home, ok := tt.AccessNamed("Home")
	if !ok {
		t.Fatal("缺少 Home 入口")
	}
	point := ui.Point{X: home.Bounds.X + home.Bounds.W/2, Y: home.Bounds.Y + home.Bounds.H/2}
	tt.PressButton(point, 1, 1)
	tt.ReleaseButton(point, 1)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleMenu, "Shortcut menu"); !ok {
		t.Fatalf("英文右键菜单缺失 %v", tt.Texts())
	}
	if err := tt.Click("Customize sidebar navigation"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleDialog, "Customize sidebar navigation"); !ok {
		t.Fatalf("英文浮层标题缺失 texts=%v access=%v", tt.Texts(), tt.AccessAll())
	}
	for _, removed := range []string{"Move down Scheduled", "Move up SSH"} {
		if _, ok := tt.AccessNamed(removed); ok {
			t.Errorf("重做后浮层不应保留杂乱上下箭头按钮 %q", removed)
		}
	}
	for _, name := range []string{"Move to shortcuts Scheduled", "Remove from top navigation Scheduled"} {
		if _, ok := tt.AccessNamed(name); !ok {
			t.Errorf("英文动作读屏名称缺失 %q", name)
		}
	}
	for _, zhTitle := range []string{"定时任务", "画廊", "拉取请求", "SSH 主机"} {
		if tt.HasText(zhTitle) {
			t.Errorf("英文模式下侧栏浮层不应残留中文标题 %q: texts=%v", zhTitle, tt.Texts())
		}
	}
	moveAct, _ := tt.AccessNamed("Move to shortcuts Scheduled")
	tt.MoveTo(ui.Point{X: moveAct.Bounds.X + moveAct.Bounds.W/2, Y: moveAct.Bounds.Y + moveAct.Bounds.H/2})
	tt.Advance(time.Second)
	tt.Frame()
	tooltipVisible := false
	for _, access := range tt.AccessAll() {
		if access.Role == ui.RoleTooltip {
			tooltipVisible = true
		}
	}
	if !tooltipVisible || !tt.HasText("Move to shortcuts Scheduled") {
		t.Fatalf("英文动作提示缺失 %v", tt.Texts())
	}
	// 验证英文浮层内原生指针拖拽将 Scheduled 拖至 SSH Hosts 下方。
	schedRow, ok1 := tt.AccessByRole(ui.RoleListItem, "Scheduled")
	sshRow, ok2 := tt.AccessByRole(ui.RoleListItem, "SSH Hosts")
	if !ok1 || !ok2 {
		t.Fatalf("英文浮层拖拽行缺失：sched=%v ssh=%v", ok1, ok2)
	}
	p0 := ui.Point{X: schedRow.Bounds.X + 44, Y: schedRow.Bounds.Y + schedRow.Bounds.H/2}
	p1 := ui.Point{X: sshRow.Bounds.X + 44, Y: sshRow.Bounds.Y + sshRow.Bounds.H - 3}
	tt.MoveTo(p0)
	tt.Press(p0, 0)
	tt.MoveTo(p1)
	tt.Frame()
	tt.Release(p1)
	tt.Frame()
	for _, name := range []string{"Move to shortcuts Scheduled", "Remove from sidebar Scheduled", "Add Scheduled to top navigation"} {
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleDialog, "自定义侧栏导航"); !ok {
		t.Fatalf("挂载浮层语言切换失败 %v", tt.Texts())
	}
	if rootBuilds != 1 {
		t.Errorf("语言切换重建根节点 %d 次", rootBuilds)
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Errorf("Untracked=%v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Errorf("StaticEffects=%v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Errorf("OwnedWrites=%v", got)
	}

}

func TestSidebarShortEnglishLabelFitsMeasuredFont(t *testing.T) {
	for _, family := range []string{"", "Arial", "Menlo"} {
		var probe ui.Element
		var width float32
		tt := ui.NewTester(func() {
			ui.Row().Children(func() {
				probe = ui.Text("Home").Style(s.Font(family), s.FontSize(13), s.FontWeight(theme.WeightMedium), s.NoWrap(true))
				ui.Text(func() string {
					width = topNavLabelWrapWidth("Home", ui.Font{Family: family, Size: 13, Weight: int(theme.WeightMedium)}) - 15
					return ""
				})
			})
		}, 920, 560)
		tt.Frame()
		measured, _ := probe.MeasureWithin(1000, 100)
		if width+0.1 < measured {
			t.Errorf("font=%q Home 固定槽位文字空间 %.2f 小于真实同字体测量 %.2f", family, width, measured)
		}
		if got := tt.Untracked(); len(got) > 0 {
			t.Errorf("Untracked=%v", got)
		}
		tt.Close()
	}
}

func TestSidebarEnglishOverflowMenusAndCompactDrawer(t *testing.T) {
	for _, compact := range []bool{false, true} {
		fx := newShortcutTestFixture(
			testRailPageEntry{id: "plume.notes", specs: []stateplugins.RailPageSpec{{ID: "notes", Title: "Notes", Icon: icons.FileText}}},
			testRailPageEntry{id: "plume.metrics", specs: []stateplugins.RailPageSpec{{ID: "metrics", Title: "Metrics", Icon: icons.Clock}}},
			testRailPageEntry{id: "plume.deploy", specs: []stateplugins.RailPageSpec{{ID: "deploy", Title: "Deploy", Icon: icons.Server}}},
			testRailPageEntry{id: "plume.docs", specs: []stateplugins.RailPageSpec{{ID: "docs", Title: "Docs", Icon: icons.FileText}}},
			testRailPageEntry{id: "plume.kb", specs: []stateplugins.RailPageSpec{{ID: "kb", Title: "Knowledge", Icon: icons.FileText}}},
		)
		a := &state.App{SidebarOpen: true}
		h := &Host{PluginSlotsHost: fx.pluginSlotsHost()}
		a.Prefs.SetSidebarTopNav([]string{
			state.SidebarTopNavHome,
			state.SidebarShortcutScheduled,
			state.SidebarShortcutSSH,
			state.SidebarShortcutGallery,
			state.SidebarShortcutPullRequests,
			state.SidebarShortcutExtensions,
		})
		a.Prefs.SetSidebarShortcuts([]string{"notes", "metrics", "deploy", "docs", "kb"})
		width := float32(920)
		if compact {
			width = 600
		}
		tt := ui.NewTester(func() {
			p := theme.Compute(false, theme.AccentBlue, 0.5)
			p.Reduced = true
			theme.Bind(ui.NewSignal(p))
			if compact {
				BuildSidebarDrawer(a, h, 40)
			} else {
				BuildSidebar(a, h, 248, 1, 40)
			}
			BuildSidebarShortcutsPicker(a, h)
		}, width, 660)
		tt.SetLocale("en")
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		tt.Frame()
		for _, label := range []string{"More top navigation", "More shortcuts"} {
			if err := tt.Click(label); err != nil {
				tt.Close()
				t.Fatal(err)
			}
			tt.Frame()
			tt.Advance(300 * time.Millisecond)
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleMenu, label); !ok {
				tt.Close()
				t.Fatalf("compact=%v 英文更多菜单缺失 %q", compact, label)
			}
			if !tt.HasText("Customize sidebar navigation") {
				tt.Close()
				t.Fatalf("compact=%v 自定义入口缺失", compact)
			}
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			tt.Advance(300 * time.Millisecond)
			tt.Frame()
		}
		if got := tt.Untracked(); len(got) > 0 {
			t.Errorf("compact=%v Untracked=%v", compact, got)
		}
		if got := tt.StaticEffects(); len(got) > 0 {
			t.Errorf("compact=%v StaticEffects=%v", compact, got)
		}
		tt.SetLocale("")
		tt.Close()
	}
}
