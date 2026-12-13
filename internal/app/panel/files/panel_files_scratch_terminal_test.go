// panel_files_scratch_terminal_test.go 回归测试文件树同脉 scratch 白名单放行与目录打开复用已有终端并按 Shell 转义 cd。
package files

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"

	"plume/internal/app/state"
	"plume/internal/core/session"
	"plume/internal/core/workspace/scratch"
)

func TestFilesOpsAllowLineageScratchDirsAndBlockUnrelatedScratch(t *testing.T) {
	dataDir := t.TempDir()
	projDir := t.TempDir()
	mgr := scratch.NewManager(dataDir)

	ownScratch, err := mgr.EnsureSessionDir("sess-child")
	if err != nil {
		t.Fatal(err)
	}
	parentScratch, err := mgr.EnsureSessionDir("sess-parent")
	if err != nil {
		t.Fatal(err)
	}
	otherScratch, err := mgr.EnsureSessionDir("sess-other")
	if err != nil {
		t.Fatal(err)
	}

	parentFile := filepath.Join(parentScratch, "notes.txt")
	if err := os.WriteFile(parentFile, []byte("from parent"), 0o600); err != nil {
		t.Fatal(err)
	}
	otherFile := filepath.Join(otherScratch, "secret.txt")
	if err := os.WriteFile(otherFile, []byte("unrelated"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := &state.App{
		RT:        &state.Runtime{Data: &state.DataHub{ScratchMgr: mgr}},
		CurrentID: "sess-child",
		Sessions: []session.Summary{
			{ID: "sess-parent"},
			{ID: "sess-child", ParentSessionID: "sess-parent"},
			{ID: "sess-other"},
		},
	}
	st := &state.FilesPanelState{RootPath: projDir}
	v := newView(a, &Host{})

	// 1. 同脉父会话 scratch 目录内允许改名、复制副本，且自身临时目录根受保护不可直接改名。
	st.RenamingPath = parentFile
	st.RenameDraft = "renamed.txt"
	v.commitFilesRename(st)
	renamedPath := filepath.Join(parentScratch, "renamed.txt")
	if _, err := os.Stat(renamedPath); err != nil {
		t.Fatalf("同脉 scratch 内文件应允许改名：%v", err)
	}

	// 2. 当前会话 scratch 内允许新建目录与文件。
	st.CreatingFile = true
	st.CreateBaseDir = ownScratch
	st.CreatingDir = true
	st.NewFileDraft = "sub"
	v.createNewFileInFilesPanel(st)
	if info, err := os.Stat(filepath.Join(ownScratch, "sub")); err != nil || !info.IsDir() {
		t.Fatalf("同脉 scratch 内应允许新建目录：%v", err)
	}

	// 3. scratch 根目录本身受保护，禁止直接改名。
	st.RenamingPath = ownScratch
	st.RenameDraft = "hacked"
	v.commitFilesRename(st)
	if _, err := os.Stat(ownScratch); err != nil {
		t.Fatalf("scratch 根目录本身应受保护，不应被改名：%v", err)
	}

	// 4. 非同脉其他会话的 scratch 目录仍应被白名单拒绝。
	st.RenamingPath = otherFile
	st.RenameDraft = "pwned.txt"
	v.commitFilesRename(st)
	if _, err := os.Stat(otherFile); err != nil {
		t.Fatalf("非同脉会话 scratch 文件应被白名单拦截，不应改名：%v", err)
	}
}

func TestOpenDirInTerminalTabReusesExistingTabAndFormatsCDByShell(t *testing.T) {
	if got := formatShellCDCommand(`/tmp/my dir's/app`, "posix"); got != `cd -- '/tmp/my dir'\''s/app'` {
		t.Fatalf("POSIX cd 转义不符：got=%q", got)
	}
	if got := formatShellCDCommand(`C:\Users\o'neil\proj`, "powershell"); got != `Set-Location -LiteralPath 'C:\Users\o''neil\proj'` {
		t.Fatalf("PowerShell cd 转义不符：got=%q", got)
	}
	if got := formatShellCDCommand(`C:\work\my app`, "cmd"); got != `cd /d "C:\work\my app"` {
		t.Fatalf("cmd cd 转义不符：got=%q", got)
	}

	var sentTab *state.PanelTab
	var sentCmd string
	origSend := sendTerminalCD
	sendTerminalCD = func(tab *state.PanelTab, cmdline string) bool {
		sentTab = tab
		sentCmd = cmdline
		return true
	}
	defer func() { sendTerminalCD = origSend }()

	targetDir := t.TempDir()
	existingTerm := &state.PanelTab{
		Id:    10,
		Kind:  state.PanelTerminal,
		Title: "pwsh",
		Dir:   "/tmp",
		Term:  &terminal.Terminal{}, // 仅作为非空存活标记，发送逻辑已由 sendTerminalCD 接管
	}
	filesTab := &state.PanelTab{Id: 20, Kind: state.PanelFiles}
	a := &state.App{
		Panels: state.PanelHostState{
			PanelTabs:        []*state.PanelTab{existingTerm, filesTab},
			ActivePanelTabID: 20,
		},
	}
	startedNew := false
	v := newView(a, &Host{StartTerminal: func(*state.PanelTab) { startedNew = true }})
	v.openDirInTerminalTab(targetDir)

	if startedNew || len(a.Panels.PanelTabs) != 2 {
		t.Fatalf("已有存活终端标签时应复用而不是新建：startedNew=%v tabs=%d", startedNew, len(a.Panels.PanelTabs))
	}
	if a.Panels.ActivePanelTabID != 10 || !a.Panels.PanelOpen {
		t.Fatalf("应激活已有终端标签并打开面板：open=%v active=%d", a.Panels.PanelOpen, a.Panels.ActivePanelTabID)
	}
	if sentTab != existingTerm || sentCmd != formatShellCDCommand(targetDir, "powershell") {
		t.Fatalf("复用终端应按 PowerShell 发送安全 cd：tab=%v cmd=%q", sentTab, sentCmd)
	}

	// 若现有终端已退出，则回落新建终端标签。
	existingTerm.Exited = true
	sentCmd = ""
	v.openDirInTerminalTab(targetDir)
	if !startedNew || len(a.Panels.PanelTabs) != 3 {
		t.Fatalf("无存活终端时应新建终端标签：startedNew=%v tabs=%d", startedNew, len(a.Panels.PanelTabs))
	}
}
