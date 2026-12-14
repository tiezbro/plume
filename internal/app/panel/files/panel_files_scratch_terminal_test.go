// panel_files_scratch_terminal_test.go 回归测试文件树同脉 scratch 白名单放行与目录打开终端回调委托。
package files

import (
	"os"
	"path/filepath"
	"testing"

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
	st := &TabState{RootPath: projDir}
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

func TestOpenDirInTerminalTabDelegatesToHostCallback(t *testing.T) {
	targetDir := t.TempDir()
	closedAddMenu := 0
	var gotDir string
	v := newView(&state.App{}, &Host{
		ClosePanelAddMenu: func() { closedAddMenu++ },
		OpenTerminalInDir: func(dir string) { gotDir = dir },
	})

	// 空白路径不触发回调。
	v.openDirInTerminalTab("   ")
	if closedAddMenu != 0 || gotDir != "" {
		t.Fatalf("空目录不应触发打开终端回调：closed=%d dir=%q", closedAddMenu, gotDir)
	}

	// 合法路径清洗后关闭添加菜单并委托给 Host.OpenTerminalInDir。
	v.openDirInTerminalTab(targetDir + string(filepath.Separator) + ".")
	if closedAddMenu != 1 || gotDir != filepath.Clean(targetDir) {
		t.Fatalf("应清洗路径并委托 Host.OpenTerminalInDir：closed=%d got=%q want=%q", closedAddMenu, gotDir, filepath.Clean(targetDir))
	}
}
