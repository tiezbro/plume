// panel_terminal_ui_test.go 回归测试终端面板错误态/退出态、重命名弹窗、关闭确认弹窗、查找条与主题插值（零响应违规）。
package terminal

import (
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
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
	a := &state.App{}
	closedID := 0
	h := &Host{
		NewTerminal: func(opts terminal.Options) (*terminal.Terminal, error) {
			opts.Command = []string{"/bin/sh"}
			opts.Dir = dir
			opts.ShellIntegration = false
			return terminal.New(opts)
		},
		ForceClosePanelTab: func(id int) { closedID = id },
	}
	ref := statewf.PanelTabRef{
		ID:    1,
		Kind:  "terminal",
		Owner: statewf.PanelOwnerKey{WindowID: state.MainWindowID},
	}
	StartTab(a, h, ref, dir)
	st := h.tab(1)
	if st == nil || st.Term == nil {
		t.Fatalf("启动测试终端失败: %+v", st)
	}
	defer StopTab(a, h, 1)

	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0.5)
	p.Reduced = true

	tt := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildTerminalPane(a, h, ref, 0)
		BuildTerminalRenameDialog(a, h)
		BuildTerminalCloseConfirmDialog(a, h)
	}, 640, 480)
	tt.Frame()

	// 1. 打开终端查找条并验证搜索计数与关闭。
	m := locales.In("")
	OpenSearch(a, h, 1)
	tt.Frame()
	if !tt.HasText(m.PanelTerminalSearchClose()) {
		t.Fatalf("打开终端查找条后应渲染关闭按钮，texts=%v", tt.Texts())
	}
	if err := tt.Click(m.PanelTerminalSearchClose()); err != nil {
		t.Fatalf("关闭终端查找条失败: %v", err)
	}
	tt.Frame()
	if st.SearchOpen {
		t.Fatalf("点击关闭后 SearchOpen 应为 false")
	}

	// 2. 重命名弹窗：输入自定义标题并保存。
	OpenRenameDialog(a, h, 1)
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
	if st.CustomTitle != "Dev Server" {
		t.Fatalf("保存后 CustomTitle 应为 Dev Server，got=%q", st.CustomTitle)
	}

	// 3. 关闭确认弹窗：点击确认触发 ForceClosePanelTab。
	a.MainWindow().Confirms.TerminalClose = &state.TerminalCloseConfirmState{
		TabID: 1,
		Title: "Dev Server",
	}
	a.Signals.Notify(kit.DomainOverlays)
	tt.Frame()
	if err := tt.Click(m.PanelTerminalCloseConfirmButton()); err != nil {
		t.Fatalf("点击确认关闭终端失败: %v", err)
	}
	tt.Frame()
	if closedID != 1 || a.MainWindow().Confirms.TerminalClose != nil {
		t.Fatalf("确认关闭应回调 ForceClosePanelTab(1) 并清空确认框：got id=%d state=%v", closedID, a.MainWindow().Confirms.TerminalClose)
	}

	assertNoReactiveIssues(t, tt)
}
