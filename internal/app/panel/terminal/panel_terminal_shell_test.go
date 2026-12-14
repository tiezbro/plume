// panel_terminal_shell_test.go 回归测试终端绝对路径免额外密钥/数据目录阻断、相对路径受限深度结尾唯一匹配、分 Shell 路径转义与目录内复用终端 cd。
package terminal

import (
	"os"
	"path/filepath"
	"testing"

	mygoterm "github.com/egoist/mygo/plugins/terminal"

	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/workspace/project"
)

func TestResolveTerminalFileLinkAbsoluteUnblockedAndUniqueSuffixFallback(t *testing.T) {
	dataDir := t.TempDir()
	root := t.TempDir()

	// 1. 绝对路径即使落在 DataDir 或命中 .env 规则，终端 ⌘+点击也允许只读直开本机存在文件。
	dataFile := filepath.Join(dataDir, "settings.json")
	if err := os.WriteFile(dataFile, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	envFile := filepath.Join(root, ".env")
	if err := os.WriteFile(envFile, []byte("FOO=bar\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. 相对路径直接拼接不存在时，回退受限深度路径结尾唯一匹配。
	deepFile := filepath.Join(root, "packages", "web", "src", "components", "Button.tsx")
	if err := os.MkdirAll(filepath.Dir(deepFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(deepFile, []byte("export {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 同名不唯一文件：应拒绝模糊匹配。
	dupA := filepath.Join(root, "a", "dup.go")
	dupB := filepath.Join(root, "b", "dup.go")
	for _, p := range []string{dupA, dupB} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("package x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// 段边界保护：myButton.tsx 不应被 Button.tsx 误命中。
	segFile := filepath.Join(root, "src", "superwidget.go")
	if err := os.MkdirAll(filepath.Dir(segFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(segFile, []byte("package src\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	proj := project.Project{ID: "p1", Name: "P1", Path: root}
	a := &state.App{
		DataDir:  dataDir,
		Projects: []project.Project{proj},
	}
	a.Prefs.SelectedProjectID = proj.ID
	h := &Host{
		tabs: map[int]*TabState{
			1: {ID: 1, Dir: root},
		},
	}

	if got, line, ok := ResolveTerminalFileLink(a, h, 1, dataFile+":3"); !ok || got != filepath.Clean(dataFile) || line != 3 {
		t.Fatalf("终端 ⌘ 点 DataDir 绝对路径应放行直开：ok=%v got=%q line=%d", ok, got, line)
	}
	if got, _, ok := ResolveTerminalFileLink(a, h, 1, envFile); !ok || got != filepath.Clean(envFile) {
		t.Fatalf("终端 ⌘ 点 .env 绝对路径应放行直开：ok=%v got=%q", ok, got)
	}
	if _, _, ok := ResolveTerminalFileLink(a, h, 1, "/dev/null"); ok {
		t.Fatal("/dev/null 等系统设备伪路径仍应被安全校验阻断")
	}

	gotDeep, lineDeep, ok := ResolveTerminalFileLink(a, h, 1, "components/Button.tsx:42")
	if !ok || gotDeep != filepath.Clean(deepFile) || lineDeep != 42 {
		t.Fatalf("相对路径直拼不存在时应命中唯一结尾匹配：ok=%v got=%q line=%d", ok, gotDeep, lineDeep)
	}
	if _, _, ok := ResolveTerminalFileLink(a, h, 1, "dup.go:1"); ok {
		t.Fatal("存在多个同名结尾候选时不唯一，应返回 ok=false")
	}
	if _, _, ok := ResolveTerminalFileLink(a, h, 1, "widget.go"); ok {
		t.Fatal("结尾匹配必须遵守路径段边界，widget.go 不应误命中 superwidget.go")
	}
}

func TestQuotePathsForShellKindAndDetectTabShellKind(t *testing.T) {
	if got := QuotePathsForShellKind([]string{`C:\Users\my app\a.txt`, `C:\b"c.txt`}, "cmd"); got != `"C:\Users\my app\a.txt" "C:\b\"c.txt" ` {
		t.Fatalf("cmd 双引号转义不符：got=%q", got)
	}
	if got := QuotePathsForShellKind([]string{`C:\Users\o'neil\file 1.txt`}, "powershell"); got != `'C:\Users\o''neil\file 1.txt' ` {
		t.Fatalf("powershell 单引号转义不符：got=%q", got)
	}
	if got := QuotePathsForShellKind([]string{"/tmp/simple.txt", "/tmp/my file's (1).md"}, "posix"); got != `/tmp/simple.txt '/tmp/my file'\''s (1).md' ` {
		t.Fatalf("posix 单引号转义不符：got=%q", got)
	}
	if got := QuotePathsForShellKind([]string{`C:\Users\my file\a.txt`}, "git-bash"); got != `'C:\Users\my file\a.txt' ` {
		t.Fatalf("git-bash 单引号转义不符：got=%q", got)
	}
	if got := QuotePathsForShellKind([]string{"", "   "}, "cmd"); got != "" {
		t.Fatalf("空路径切片应返回空串，got=%q", got)
	}

	h := &Host{
		tabs: map[int]*TabState{
			1: {ID: 1, Title: "Windows PowerShell"},
			2: {ID: 2, Title: `C:\Windows\System32\cmd.exe`},
			3: {ID: 3, Title: "Git Bash — ~/repo"},
		},
	}
	if got := DetectTabShellKind(h, 1); got != ShellKindPowerShell {
		t.Fatalf("应识别 PowerShell，got=%q", got)
	}
	if got := DetectTabShellKind(h, 2); got != ShellKindCmd {
		t.Fatalf("应识别 cmd，got=%q", got)
	}
	if got := DetectTabShellKind(h, 3); got != ShellKindPOSIX {
		t.Fatalf("应识别 Git Bash 为 posix，got=%q", got)
	}
}

func TestTerminalOpenLinkUsesPopoutOwnerSessionID(t *testing.T) {
	var gotURL, gotSID string
	var gotForceExt bool

	a := &state.App{CurrentID: "sess-main"}
	a.MainWindow().ShiftHeld = true
	h := &Host{
		OpenURL: func(rawURL, sessionID string, forceExternal bool) error {
			gotURL, gotSID, gotForceExt = rawURL, sessionID, forceExternal
			return nil
		},
		tabs: map[int]*TabState{
			31: {
				ID: 31,
				Owner: statewf.PanelOwnerKey{
					WindowID:  state.PanelWindowID(1),
					SessionID: "sess-popout-term",
				},
			},
		},
	}

	if !HandleTerminalOpenLink(a, h, 31, "https://plume.dev/docs") {
		t.Fatal("HandleTerminalOpenLink 应消费合法 https 链接")
	}
	if gotURL != "https://plume.dev/docs" || gotSID != "sess-popout-term" || !gotForceExt {
		t.Fatalf("弹出终端窗跳转外链必须优先传 Owner.SessionID 与 ShiftHeld：url=%q sid=%q forceExt=%v", gotURL, gotSID, gotForceExt)
	}
}

func TestOpenInDirReusesLiveTerminalAndFormatsCDByShell(t *testing.T) {
	if got := formatShellCDCommand(`/tmp/my dir's/app`, "posix"); got != `cd -- '/tmp/my dir'\''s/app'` {
		t.Fatalf("POSIX cd 转义不符：got=%q", got)
	}
	if got := formatShellCDCommand(`C:\Users\o'neil\proj`, "powershell"); got != `Set-Location -LiteralPath 'C:\Users\o''neil\proj'` {
		t.Fatalf("PowerShell cd 转义不符：got=%q", got)
	}
	if got := formatShellCDCommand(`C:\work\my app`, "cmd"); got != `cd /d "C:\work\my app"` {
		t.Fatalf("cmd cd 转义不符：got=%q", got)
	}

	var sentState *TabState
	var sentCmd string
	origSend := sendTerminalCD
	sendTerminalCD = func(st *TabState, cmdline string) bool {
		sentState = st
		sentCmd = cmdline
		return true
	}
	defer func() { sendTerminalCD = origSend }()

	targetDir := t.TempDir()
	a := &state.App{CurrentID: "s1"}
	frame := newFakePanelFrame(func() string { return a.CurrentID })
	startedNew := false
	h := frame.bindHost(&Host{
		NewTerminal: func(opts mygoterm.Options) (*mygoterm.Terminal, error) {
			startedNew = true
			return nil, os.ErrInvalid
		},
	})
	existing := &TabState{
		ID:     10,
		Number: 1,
		Owner:  statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "s1"},
		Title:  "pwsh",
		Dir:    "/tmp",
		Term:   &mygoterm.Terminal{}, // 仅作为非空存活标记，发送逻辑已由 sendTerminalCD 接管
	}
	h.tabs = map[int]*TabState{10: existing}
	frame.session("s1").tabIDs = []int{10}

	OpenInDir(a, h, targetDir)
	if startedNew || len(frame.session("s1").tabIDs) != 1 {
		t.Fatalf("已有存活终端标签时应复用而不是新建：startedNew=%v tabs=%v", startedNew, frame.session("s1").tabIDs)
	}
	if !frame.session("s1").open || frame.session("s1").activeTabID != 10 {
		t.Fatalf("应激活已有终端标签并打开面板：open=%v active=%d", frame.session("s1").open, frame.session("s1").activeTabID)
	}
	if sentState != existing || sentCmd != formatShellCDCommand(targetDir, "powershell") {
		t.Fatalf("复用终端应按 PowerShell 发送安全 cd：st=%v cmd=%q", sentState, sentCmd)
	}

	// 若现有终端已退出，则回落新建终端标签。
	existing.Exited = true
	sentCmd = ""
	OpenInDir(a, h, targetDir)
	if !startedNew || len(frame.session("s1").tabIDs) != 2 {
		t.Fatalf("无存活终端时应新建终端标签：startedNew=%v tabs=%v", startedNew, frame.session("s1").tabIDs)
	}
}
