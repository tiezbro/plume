// terminal_close_confirm_test.go 覆盖终端标题进程名提取、路径链接解析安全边界与运行中终端关闭确认。
package frame_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"

	panelframe "plume/internal/app/panel/frame"
	panelgit "plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	panelterminal "plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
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
	dataDir := t.TempDir()
	uiQueue := make(chan func(), 64)
	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir:  dataDir,
		Dispatch: func(fn func()) { uiQueue <- fn },
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	a := &state.App{
		DataDir: dataDir,
		RT:      rt,
	}
	termHost := &panelterminal.Host{
		NewTerminal: func(opts terminal.Options) (*terminal.Terminal, error) {
			// 通过真实 OSC 0 序列上报前台进程标题并保持运行，验证 PTY OnTitle -> TabDisplayLabel -> NeedsCloseConfirm 全链路。
			opts.Command = []string{"/bin/sh", "-c", "printf '\\033]0;node — ~/repo\\007'; exec sleep 30"}
			opts.Dir = mainDir
			opts.ShellIntegration = false
			return terminal.New(opts)
		},
	}
	frameHost := &panelframe.Host{
		Terminal: termHost,
		Git:      &panelgit.Host{},
		Preview:  &panelpreview.Host{},
	}
	ctrl := panelframe.NewController(a, frameHost)
	t.Cleanup(func() { panelframe.CloseAll(a, frameHost) })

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
	if panelterminal.HandleTerminalOpenLink(a, termHost, 999, "hello.go:3") {
		t.Fatal("无会话且无工作目录时不应解析裸路径")
	}

	proj := project.Project{ID: "p1", Name: "P1", Path: mainDir, Folders: []string{mainDir, extraDir}}
	a.Projects = []project.Project{proj}
	a.Prefs.SelectedProjectID = proj.ID

	// 运行中终端经 Controller.Open 启动后，等待真实 PTY 上报 OSC 标题，再验证展示文案、链接解析与关闭确认。
	m := locales.In("zh-Hans")
	blob, _ := json.Marshal(struct {
		Dir string `json:"dir"`
	}{Dir: mainDir})
	realRef, ok := ctrl.Open(panelframe.OpenRequest{
		Kind:           state.PanelTerminal,
		RestoreVersion: statewf.PanelRestoreVersionV1,
		InitialBlob:    blob,
		OpenPanel:      true,
	})
	if !ok || !realRef.Valid() {
		t.Fatalf("打开终端标签失败：ref=%+v ok=%v", realRef, ok)
	}
	deadline := time.After(5 * time.Second)
	for !strings.Contains(panelterminal.TabDisplayLabel(termHost, realRef.ID, m), "node") {
		select {
		case fn := <-uiQueue:
			fn()
		case <-deadline:
			t.Fatalf("等待终端 PTY OSC 标题上报超时，当前展示标签=%q", panelterminal.TabDisplayLabel(termHost, realRef.ID, m))
		}
	}

	if _, _, ok := panelterminal.ResolveTerminalFileLink(a, termHost, realRef.ID, "../escape.go:1"); ok {
		t.Fatal("应拒绝 ../ 开头的逃逸路径")
	}
	if _, _, ok := panelterminal.ResolveTerminalFileLink(a, termHost, realRef.ID, "sub"); ok {
		t.Fatal("应拒绝目录路径")
	}
	gotPath, gotLine, ok := panelterminal.ResolveTerminalFileLink(a, termHost, realRef.ID, "sub/extra.go:9:2")
	if !ok || gotPath != extraFile || gotLine != 9 {
		t.Fatalf("应解析额外源目录文件与行号：ok=%v path=%q line=%d", ok, gotPath, gotLine)
	}

	panelframe.ClosePanelTab(a, frameHost, realRef.ID)
	if a.MainWindow().Confirms.TerminalClose == nil || a.MainWindow().Confirms.TerminalClose.TabID != realRef.ID {
		t.Fatalf("运行中终端关闭应弹出确认框，got=%+v", a.MainWindow().Confirms.TerminalClose)
	}
	if snap := ctrl.LayoutSnapshot(""); len(snap.Tabs) != 1 {
		t.Fatalf("确认前不应直接移除终端标签，got=%d", len(snap.Tabs))
	}
	panelframe.ForceClosePanelTab(a, frameHost, realRef.ID)
	if snap := ctrl.LayoutSnapshot(""); len(snap.Tabs) != 0 {
		t.Fatalf("ForceClosePanelTab 应直接移除标签，got=%d", len(snap.Tabs))
	}

	// 验证打开 Git 与文件预览后 CloseAll 安全释放所有叶子运行态并收起空面板。
	if _, ok := ctrl.Open(panelframe.OpenRequest{Kind: state.PanelGit, OpenPanel: true}); !ok {
		t.Fatal("打开 Git 标签失败")
	}
	panelpreview.OpenFilePreview(a, frameHost.Preview, mainFile)
	panelframe.CloseAll(a, frameHost)
	if snap := ctrl.LayoutSnapshot(""); len(snap.Tabs) != 0 || ctrl.IsPanelOpen() {
		t.Fatalf("CloseAll 后应清空全部标签并关闭面板：tabs=%d open=%v", len(snap.Tabs), ctrl.IsPanelOpen())
	}
}
