// panel_terminal_shell_test.go 回归测试终端绝对路径免额外密钥/数据目录阻断、相对路径受限深度结尾唯一匹配与分 Shell 路径引号转义。
package terminal

import (
	"os"
	"path/filepath"
	"testing"

	"plume/internal/app/state"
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
	// 段边界保护：myButton.tsx 不应被 Button.tsx 误命中（但上面已有唯一 Button.tsx，再放个独立文件验证段边界）。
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
	tab := &state.PanelTab{Id: 1, Kind: state.PanelTerminal, Dir: root}

	if got, line, ok := ResolveTerminalFileLink(a, tab, dataFile+":3"); !ok || got != filepath.Clean(dataFile) || line != 3 {
		t.Fatalf("终端 ⌘ 点 DataDir 绝对路径应放行直开：ok=%v got=%q line=%d", ok, got, line)
	}
	if got, _, ok := ResolveTerminalFileLink(a, tab, envFile); !ok || got != filepath.Clean(envFile) {
		t.Fatalf("终端 ⌘ 点 .env 绝对路径应放行直开：ok=%v got=%q", ok, got)
	}
	if _, _, ok := ResolveTerminalFileLink(a, tab, "/dev/null"); ok {
		t.Fatal("/dev/null 等系统设备伪路径仍应被安全校验阻断")
	}

	gotDeep, lineDeep, ok := ResolveTerminalFileLink(a, tab, "components/Button.tsx:42")
	if !ok || gotDeep != filepath.Clean(deepFile) || lineDeep != 42 {
		t.Fatalf("相对路径直拼不存在时应命中唯一结尾匹配：ok=%v got=%q line=%d", ok, gotDeep, lineDeep)
	}
	if _, _, ok := ResolveTerminalFileLink(a, tab, "dup.go:1"); ok {
		t.Fatal("存在多个同名结尾候选时不唯一，应返回 ok=false")
	}
	if _, _, ok := ResolveTerminalFileLink(a, tab, "widget.go"); ok {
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

	if got := DetectTabShellKind(&state.PanelTab{Title: "Windows PowerShell"}); got != ShellKindPowerShell {
		t.Fatalf("应识别 PowerShell，got=%q", got)
	}
	if got := DetectTabShellKind(&state.PanelTab{Title: `C:\Windows\System32\cmd.exe`}); got != ShellKindCmd {
		t.Fatalf("应识别 cmd，got=%q", got)
	}
	if got := DetectTabShellKind(&state.PanelTab{Title: "Git Bash — ~/repo"}); got != ShellKindPOSIX {
		t.Fatalf("应识别 Git Bash 为 posix，got=%q", got)
	}
}

func TestTerminalOpenLinkUsesPopoutOwnerSessionID(t *testing.T) {
	tab := &state.PanelTab{Id: 31, Kind: state.PanelTerminal}
	var gotURL, gotSID string
	var gotForceExt bool

	a := &state.App{
		CurrentID: "sess-main",
		Panels: state.PanelHostState{
			PanelWindows: []*state.PanelPopoutWindow{
				{Id: 1, OwnerSessionID: "sess-popout-term", Tab: tab},
			},
		},
	}
	a.MainWindow().ShiftHeld = true
	h := &Host{
		OpenURL: func(rawURL, sessionID string, forceExternal bool) error {
			gotURL, gotSID, gotForceExt = rawURL, sessionID, forceExternal
			return nil
		},
	}

	if !HandleTerminalOpenLink(a, h, tab, "https://plume.dev/docs") {
		t.Fatal("handleTerminalOpenLink 应消费合法 https 链接")
	}
	if gotURL != "https://plume.dev/docs" || gotSID != "sess-popout-term" || !gotForceExt {
		t.Fatalf("弹出终端窗跳转外链必须优先传 OwnerSessionID 与 ShiftHeld：url=%q sid=%q forceExt=%v", gotURL, gotSID, gotForceExt)
	}
}
