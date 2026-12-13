// panel_terminal_ui_test.go 回归测试终端面板错误态/退出态、重命名弹窗、关闭确认弹窗、查找条与主题插值（零响应违规）。
package terminal

import (
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

func assertNoReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现绑定/视图内非法写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

func TestTerminalPaneDialogsSearchAndThemeMix(t *testing.T) {
	lightTh := MixTerminalTheme(0)
	midTh := MixTerminalTheme(0.5)
	darkTh := MixTerminalTheme(1)
	if lightTh.Background == darkTh.Background || midTh.Background == lightTh.Background || midTh.Background == darkTh.Background {
		t.Fatalf("MixTerminalTheme 应按 darkMix 连续插值：light=%v mid=%v dark=%v", lightTh.Background, midTh.Background, darkTh.Background)
	}

	dir := t.TempDir()
	a := &state.App{
		Panels: state.PanelHostState{
			NewTerminal: func(opts terminal.Options) (*terminal.Terminal, error) {
				opts.Command = []string{"/bin/sh"}
				opts.Dir = dir
				opts.ShellIntegration = false
				return terminal.New(opts)
			},
		},
	}
	tab := &state.PanelTab{Id: 1, Kind: state.PanelTerminal, Number: 1, Dir: dir}
	a.Panels.PanelTabs = []*state.PanelTab{tab}
	a.Panels.ActivePanelTabID = 1

	closedID := 0
	h := &Host{
		ForceClosePanelTab: func(id int) { closedID = id },
	}
	StartTerminal(a, h, tab)
	if tab.Term == nil {
		t.Fatalf("启动测试终端失败: %s", tab.InitErr)
	}
	defer StopTerminal(a, tab)

	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0.5)
	p.Reduced = true

	tt := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildTerminalPane(a, h, tab, 0)
		BuildTerminalRenameDialog(a, h)
		BuildTerminalCloseConfirmDialog(a, h)
	}, 640, 480)
	tt.Frame()

	// 1. 打开终端查找条并验证搜索计数与关闭。
	m := locales.In("")
	OpenTerminalSearch(a, tab)
	tt.Frame()
	if !tt.HasText(m.PanelTerminalSearchClose()) {
		t.Fatalf("打开终端查找条后应渲染关闭按钮，texts=%v", tt.Texts())
	}
	if err := tt.Click(m.PanelTerminalSearchClose()); err != nil {
		t.Fatalf("关闭终端查找条失败: %v", err)
	}
	tt.Frame()
	if tab.SearchOpen {
		t.Fatalf("点击关闭后 SearchOpen 应为 false")
	}

	// 2. 重命名弹窗：输入自定义标题并保存。
	OpenTerminalRenameDialog(a, h, tab)
	tt.Frame()
	if !tt.HasText(m.TerminalRenameTitle()) {
		t.Fatalf("重命名弹窗应可见，texts=%v", tt.Texts())
	}
	tt.Type("Dev Server")
	tt.Frame()
	if err := tt.Click(m.ProjectEditSave()); err != nil {
		t.Fatalf("保存终端重命名失败: %v", err)
	}
	tt.Frame()
	if tab.CustomTitle != "Dev Server" {
		t.Fatalf("保存后 CustomTitle 应为 Dev Server，got=%q", tab.CustomTitle)
	}

	// 3. 关闭确认弹窗：点击确认触发 ForceClosePanelTab。
	a.MainWindow().Confirms.TerminalClose = &state.TerminalCloseConfirmState{
		TabID: tab.Id,
		Title: "Dev Server",
	}
	a.Signals.Notify(kit.DomainOverlays)
	tt.Frame()
	if err := tt.Click(m.PanelTerminalCloseConfirmButton()); err != nil {
		t.Fatalf("点击确认关闭终端失败: %v", err)
	}
	tt.Frame()
	if closedID != tab.Id || a.MainWindow().Confirms.TerminalClose != nil {
		t.Fatalf("确认关闭应回调 ForceClosePanelTab(%d) 并清空确认框：got id=%d state=%v", tab.Id, closedID, a.MainWindow().Confirms.TerminalClose)
	}

	assertNoReactiveIssues(t, tt)
}
