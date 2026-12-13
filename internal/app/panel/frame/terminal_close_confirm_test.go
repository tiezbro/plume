// terminal_close_confirm_test.go 覆盖终端标题进程名提取、路径链接解析安全边界与运行中终端关闭确认。
package frame_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"

	panelframe "plume/internal/app/panel/frame"
	panelgit "plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	panelterminal "plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func TestTerminalProcessTitleLinksAndCloseConfirm(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"", ""},
		{"zsh", ""},
		{"-zsh", ""},
		{"bash", ""},
		{"pwsh.exe", ""},
		{"user@mac: ~/Developer/plume", ""},
		{"~/Developer/plume", ""},
		{"/Users/test/project", ""},
		{"node — ~/repo", "node"},
		{"python3 app.py", "python3"},
		{"/usr/bin/vim", "vim"},
	}
	for _, tc := range cases {
		if got := panelterminal.ExtractTerminalProcessName(tc.raw); got != tc.want {
			t.Errorf("extractTerminalProcessName(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	m := locales.In("zh-Hans")
	tab := &state.PanelTab{Id: 7, Kind: state.PanelTerminal, Number: 1, Title: "node — ~/repo"}
	if got := panelterminal.TerminalTabDisplayLabel(tab, m); !strings.Contains(got, "node") {
		t.Fatalf("运行中终端标签应展示前台程序名，got=%q", got)
	}

	// 验证 splitPathAndLine（含 Windows 盘符与 :line:col）。
	p1, l1 := panelterminal.SplitPathAndLine("src/app.go:42:10")
	if p1 != "src/app.go" || l1 != 42 {
		t.Fatalf("拆解 :line:col 失败：path=%q line=%d", p1, l1)
	}
	p2, l2 := panelterminal.SplitPathAndLine(`C:\work\main.go:18`)
	if p2 != `C:\work\main.go` || l2 != 18 {
		t.Fatalf("拆解 Windows 路径失败：path=%q line=%d", p2, l2)
	}

	// 验证路径解析（拒 ../、拒目录、支持主目录和额外源目录、无会话无 CWD 拒裸链）。
	mainDir := t.TempDir()
	extraDir := t.TempDir()
	a := &state.App{
		RT: &state.Runtime{},
		Panels: state.PanelHostState{
			NewTerminal: func(opts terminal.Options) (*terminal.Terminal, error) {
				opts.Command = []string{"/bin/sh"}
				opts.Dir = mainDir
				opts.ShellIntegration = false
				return terminal.New(opts)
			},
		},
	}
	termHost := &panelterminal.Host{WindowSyncer: nopWindowSyncer{}}
	frameHost := &panelframe.Host{
		Terminal:                           termHost,
		SyncCurrentSessionPanelPersistence: func() {},
	}
	t.Cleanup(func() { panelframe.CloseAllTerminals(a, frameHost) })

	mainFile := filepath.Join(mainDir, "hello.go")
	extraFile := filepath.Join(extraDir, "sub", "extra.go")
	if err := os.WriteFile(mainFile, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(extraFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extraFile, []byte("package sub\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 无会话且无工作目录时不解析裸路径。
	a.CurrentID = ""
	a.Prefs.SelectedProjectID = ""
	if panelterminal.HandleTerminalOpenLink(a, termHost, tab, "hello.go:3") {
		t.Fatal("无会话且无工作目录时不应解析裸路径")
	}

	proj := project.Project{ID: "p1", Name: "P1", Path: mainDir, Folders: []string{mainDir, extraDir}}
	a.Projects = []project.Project{proj}
	a.Prefs.SelectedProjectID = proj.ID
	tab.Dir = mainDir

	if _, _, ok := panelterminal.ResolveTerminalFileLink(a, tab, "../escape.go:1"); ok {
		t.Fatal("应拒绝 ../ 开头的逃逸路径")
	}
	if _, _, ok := panelterminal.ResolveTerminalFileLink(a, tab, "sub"); ok {
		t.Fatal("应拒绝目录路径")
	}
	gotPath, gotLine, ok := panelterminal.ResolveTerminalFileLink(a, tab, "sub/extra.go:9:2")
	if !ok || gotPath != extraFile || gotLine != 9 {
		t.Fatalf("应解析额外源目录文件与行号：ok=%v path=%q line=%d", ok, gotPath, gotLine)
	}

	// 运行中终端关闭触发确认框而不直接关闭。
	a.Panels.PanelOpen = true
	realTab := panelframe.NewTerminalTab(a, frameHost)
	realTab.Title = "node — ~/repo"
	a.Panels.ActivePanelTabID = realTab.Id
	if got := panelterminal.TerminalTabDisplayLabel(realTab, m); !strings.Contains(got, "node") {
		t.Fatalf("运行中终端标签应展示前台程序名，got=%q", got)
	}
	panelframe.ClosePanelTab(a, frameHost, realTab.Id)
	if a.MainWindow().Confirms.TerminalClose == nil || a.MainWindow().Confirms.TerminalClose.TabID != realTab.Id {
		t.Fatalf("运行中终端关闭应弹出确认框，got=%+v", a.MainWindow().Confirms.TerminalClose)
	}
	if len(a.Panels.PanelTabs) != 1 {
		t.Fatalf("确认前不应直接移除终端标签，got=%d", len(a.Panels.PanelTabs))
	}
	panelframe.ForceClosePanelTab(a, frameHost, realTab.Id)
	if len(a.Panels.PanelTabs) != 0 {
		t.Fatalf("forceClosePanelTab 应直接移除标签，got=%d", len(a.Panels.PanelTabs))
	}

	// 验证 CleanupPanelTab 新签名在传入 Git/Preview Host 与 nil Host 时均安全执行。
	gitTab := &state.PanelTab{Id: 9, Kind: state.PanelGit, Git: &state.GitPanelState{}}
	frameHost.Git = &panelgit.Host{}
	panelframe.CleanupPanelTab(a, frameHost, gitTab)
	panelframe.CleanupPanelTab(a, nil, gitTab)

	frameHost.Preview = &panelpreview.Host{}
	prevTab := &state.PanelTab{
		Id:      10,
		Kind:    state.PanelPreview,
		Preview: &state.PreviewPanelState{DocMemoryID: "doc-10", DocMemoryBytes: []byte("payload")},
	}
	panelframe.CleanupPanelTab(a, frameHost, prevTab)
	if prevTab.Preview.DocMemoryBytes != nil {
		t.Fatal("CleanupPanelTab(PanelPreview) 应清理预览媒体与内存字节并释放 Host.docStates")
	}
	panelframe.CleanupPanelTab(a, nil, prevTab)
}
