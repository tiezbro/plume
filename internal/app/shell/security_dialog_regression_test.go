// security_dialog_regression_test.go 覆盖 Phase 1 三线对抗 Review 检出的核心 P0/P1 安全、交互、多窗与数据一致性回归测试。
package shell

import (
	"context"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	chatfilelink "plume/internal/app/chat/filelink"
	chatmodelmenu "plume/internal/app/chat/modelmenu"
	deskbridge "plume/internal/app/desktop/bridge"
	deskwin "plume/internal/app/desktop/windows"
	panelfiles "plume/internal/app/panel/files"
	panelpreview "plume/internal/app/panel/preview"
	panelterminal "plume/internal/app/panel/terminal"
	setstorage "plume/internal/app/settings/storage"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func TestPhase1ReviewForgedMarkdownLinkTokensRejected(t *testing.T) {
	h := newHarness(t)
	root := t.TempDir()
	goodFile := filepath.Join(root, "main.go")
	if err := os.WriteFile(goodFile, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. 恶意 Markdown 直接伪造 plume-local:// 或 plume-candidates://（无本进程随机 Nonce 与登记表项）必须被拒。
	forgedLocal := "plume-local://" + chatfilelink.EscapeFileURLPath(outsideFile)
	if ref := chatfilelink.ParseWorkspaceFileRef(&h.app.App, &h.app.chat.filelink, root, forgedLocal); ref.Ok {
		t.Fatalf("伪造的 plume-local:// 链接不应被解析放行：%#v", ref)
	}
	if _, _, _, ok := chatfilelink.DecodeCandidatesLinkDest("plume-candidates://forged-token"); ok {
		t.Fatal("伪造的 plume-candidates:// 链接不应被解码放行")
	}

	// 2. 进程内合法签发的令牌应可正常解码与解析。
	validLocal := chatfilelink.EncodeLocalFileLinkDest(state.WorkspaceFileRef{
		Ok:       true,
		External: true,
		AbsPath:  outsideFile,
		RelPath:  outsideFile,
		Line:     12,
	})
	if !strings.HasPrefix(validLocal, chatfilelink.LocalLinkScheme) {
		t.Fatalf("合法外部文件签应走随机令牌协议，got=%q", validLocal)
	}
	ref := chatfilelink.ParseWorkspaceFileRef(&h.app.App, &h.app.chat.filelink, root, validLocal)
	if !ref.Ok || filepath.Clean(ref.AbsPath) != filepath.Clean(outsideFile) || ref.Line != 12 {
		t.Fatalf("合法签发的 local 令牌解析异常：%+v", ref)
	}

	validCands := chatfilelink.EncodeCandidatesLinkDest(root, "main.go", 7, []string{goodFile})
	raw, line, cands, ok := chatfilelink.DecodeCandidatesLinkDest(validCands)
	if !ok || raw != "main.go" || line != 7 || len(cands) != 1 {
		t.Fatalf("合法签发的 candidates 令牌解码异常：ok=%v raw=%q line=%d cands=%v", ok, raw, line, cands)
	}
}

func TestPhase1ReviewStorageAndArchivedBatchConfirmDialogs(t *testing.T) {
	h := newHarness(t)
	s1 := seedTestSession(t, h, "已归档 A", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "a"}}}})
	s2 := seedTestSession(t, h, "已归档 B", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "b"}}}})
	h.settle()

	sidebarsess.SetSessionArchived(&h.app.App, &h.app.sidebar.sessions, s1.ID, true)
	sidebarsess.SetSessionArchived(&h.app.App, &h.app.sidebar.sessions, s2.ID, true)
	h.applyUntil("两条会话均已归档", func() bool {
		a1, ok1 := h.app.FindSession(s1.ID)
		a2, ok2 := h.app.FindSession(s2.ID)
		return ok1 && ok2 && a1.Archived && a2.Archived
	})

	// 1. 按天数清理与按日期区间清理必须先弹确认框，不直接删库。
	setstorage.RequestPurgeSessionsOlderThan(&h.app.App, &h.app.settings.storage, 30)
	if h.app.MainWindow().Confirms.StoragePurge == nil || !deskbridge.HasModalBackdropOpen(&h.app.App, &h.app.desktop.bridge) {
		t.Fatal("按天数清理必须先弹出确认弹窗并触发模态拦截")
	}
	h.app.MainWindow().Confirms.StoragePurge = nil

	now := time.Now().In(time.Local)
	h.app.Settings.StorageDateStart = now.AddDate(0, 0, -6).Format("2006-01-02")
	h.app.Settings.StorageDateEnd = now.Format("2006-01-02")
	setstorage.RequestPurgeSessionsInDateRange(&h.app.App, &h.app.settings.storage)
	if h.app.MainWindow().Confirms.StoragePurge == nil || h.app.MainWindow().Confirms.StoragePurge.Start != h.app.Settings.StorageDateStart {
		t.Fatalf("按日期区间清理必须先弹出确认弹窗，got=%+v", h.app.MainWindow().Confirms.StoragePurge)
	}
	h.app.MainWindow().Confirms.StoragePurge = nil

	// 2. 已归档批量删除必须先挂起确认列表，点击确认后才真正删除。
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecArchived
	h.app.MainWindow().Confirms.ArchivedBatchDeleteIDs = []string{s1.ID, s2.ID}
	h.app.Signals.Notify()
	if !deskbridge.HasModalBackdropOpen(&h.app.App, &h.app.desktop.bridge) {
		t.Fatal("已归档批量删除确认弹窗应计入 hasModalBackdropOpen")
	}
	h.tester.Frame()
	if err := h.tester.Click(locales.CommonDelete()); err != nil {
		t.Fatalf("点击批量删除确认按钮失败：%v", err)
	}
	h.applyUntil("确认后应删除两条已归档会话", func() bool {
		_, ok1 := h.app.FindSession(s1.ID)
		_, ok2 := h.app.FindSession(s2.ID)
		return !ok1 && !ok2
	})
}

func TestPhase1ReviewModelSwitchResendPreservesImageAndNoDuplicate(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	s := seedTestSession(t, h, "重发测试", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{
			{Type: "text", Text: "分析这张截图"},
			{Type: "image", Path: "img-1.png", MediaType: "image/png"},
		}},
	})
	h.settle()
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话视图", func() bool {
		v := h.app.Views[s.ID]
		return v != nil && !v.Loading && len(v.Messages) == 1
	})
	v := h.app.Views[s.ID]
	canceled := false
	v.Cancel = func() { canceled = true }
	// 模拟正在连接中的空助手占位消息。
	v.Messages = append(v.Messages, h.app.turns.NewMessage(false, "", time.Now()))

	h.app.ModelIdx = 0
	chatmodelmenu.ChooseModel(&h.app.App, &h.app.chat.modelmenu, 1)
	if h.app.MainWindow().Confirms.ModelSwitch == nil {
		t.Fatal("连接中切换模型应弹出确认框")
	}
	chatmodelmenu.ConfirmModelSwitchAndResend(&h.app.App, &h.app.chat.modelmenu)
	if !canceled {
		t.Fatal("确认切模型重发应取消旧轮上下文")
	}
	if v.PendingResend == nil {
		t.Fatal("确认切模型重发应写入 pendingResend 而非误入普通排队")
	}
	if len(v.Queue) != 0 {
		t.Fatalf("切模型重发不应把原消息塞入普通队列：queue=%d", len(v.Queue))
	}
	if v.PendingResend.Text != "分析这张截图" || len(v.PendingResend.Images) != 1 || v.PendingResend.Images[0].Path != "img-1.png" {
		t.Fatalf("pendingResend 应完整保留文字与图片附件：%+v", v.PendingResend)
	}
}

func TestPhase1ReviewFileTreeSecurityAndFocusFollow(t *testing.T) {
	h := newHarness(t)
	root := t.TempDir()
	f1 := filepath.Join(root, "a.go")
	f2 := filepath.Join(root, "b.go")
	_ = os.WriteFile(f1, []byte("package a\n"), 0o600)
	_ = os.WriteFile(f2, []byte("package b\n"), 0o600)

	// 1. Windows 多后缀设备名（CON.txt、NUL.tar.gz）必须被安全预览路径拒绝。
	for _, bad := range []string{"CON.txt", "nul.log", "COM1.json"} {
		if err := workspace.IsSafeLocalPreviewPath(filepath.Join(root, bad), []string{root}); err == nil {
			t.Fatalf("设备保留名 %q 应被 workspace.IsSafeLocalPreviewPath 拒绝", bad)
		}
	}

	// 2. 重命名不允许 "." 或 ".."。
	st := &panelfiles.TabState{RootPath: root, RenamingPath: f1, RenameDraft: ".."}
	panelfiles.CommitFilesRename(&h.app.App, &h.app.panels.files, st)
	if _, err := os.Stat(f1); err != nil {
		t.Fatalf("非法重命名 '..' 不应移动原文件：%v", err)
	}

	// 3. 文件树导航设置 pendingFocusPath，且预览标签在删除前关闭（不占句柄）。
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, f1)
	if len(h.panelTabs()) == 0 {
		t.Fatal("应已打开预览标签")
	}
	panelfiles.ClosePreviewTabsUnder(&h.app.App, &h.app.panels.files, []string{f1})
	if len(h.panelTabs()) != 0 {
		t.Fatalf("closePreviewTabsUnder 应先关闭受影响的预览标签，剩余=%d", len(h.panelTabs()))
	}
	if err := workspace.IsSafeLocalPreviewPath(f2, []string{root}); err != nil {
		t.Fatalf("正常文件应通过安全路径校验：%v", err)
	}
}

func TestPhase1ReviewTerminalLinksProcessNameAndRename(t *testing.T) {
	h := newHarness(t)
	root := t.TempDir()
	good := filepath.Join(root, "sub", "app.go")
	_ = os.MkdirAll(filepath.Dir(good), 0o755)
	_ = os.WriteFile(good, []byte("package sub\n"), 0o600)

	panelterminal.OpenInDir(&h.app.App, &h.app.panels.terminal, root)
	tab, ok := h.activePanelTab()
	if !ok || tab.Kind != string(state.PanelTerminal) {
		t.Fatalf("应已打开终端标签，got=%+v", tab)
	}

	// 1. 中间段包含 .. 的路径链接必须被拒绝。
	if _, _, ok := panelterminal.ResolveTerminalFileLink(&h.app.App, &h.app.panels.terminal, tab.ID, "sub/../../etc/passwd:10"); ok {
		t.Fatal("终端链接包含中间 '..' 段时应被拒绝")
	}
	gotPath, gotLine, ok := panelterminal.ResolveTerminalFileLink(&h.app.App, &h.app.panels.terminal, tab.ID, "sub/app.go:42:5")
	if !ok || filepath.Clean(gotPath) != filepath.Clean(good) || gotLine != 42 {
		t.Fatalf("合法终端相对路径解析异常：ok=%v path=%q line=%d", ok, gotPath, gotLine)
	}

	// 2. Windows 盘符路径仅识别 .exe 可执行文件，纯目录视为空闲 shell。
	if proc := panelterminal.ExtractTerminalProcessName(`C:\Users\dev\workspace`); proc != "" {
		t.Fatalf("Windows 纯目录标题应视为空闲 shell，got=%q", proc)
	}
	if proc := panelterminal.ExtractTerminalProcessName(`C:\Program Files\nodejs\node.exe server.js`); proc != "node" {
		t.Fatalf("Windows .exe 前台进程应提取为 node，got=%q", proc)
	}

	// 3. 终端自定义重命名弹窗与提交生效。
	panelterminal.OpenRenameDialog(&h.app.App, &h.app.panels.terminal, tab.ID)
	if h.app.MainWindow().Confirms.TerminalRename == nil || !deskbridge.HasModalBackdropOpen(&h.app.App, &h.app.desktop.bridge) {
		t.Fatal("打开终端重命名弹窗后应置位 terminalRename 并触发模态拦截")
	}
	h.app.MainWindow().Confirms.TerminalRename.Draft = "后端服务"
	panelterminal.CommitTerminalRename(&h.app.App, &h.app.panels.terminal)
	if got := panelterminal.TabDisplayLabel(&h.app.panels.terminal, tab.ID, locales.In("zh-Hans")); got != "后端服务" {
		t.Fatalf("提交终端重命名后 customTitle 应更新，got=%q", got)
	}
}

func TestPhase1ReviewToastGroupingSidebarAnchorsAndStores(t *testing.T) {
	h := newHarness(t)

	// 1. Toast 显式同 ID 分组与 OnClose 世代清零计数。
	h.app.EnqueueToast(ui.Toast{ID: "net-err", Title: "网络连接超时", Type: "error"})
	h.app.EnqueueToast(ui.Toast{ID: "net-err", Title: "网络连接超时", Type: "error"})
	if len(h.app.PendingToasts) != 1 {
		t.Fatalf("同帧重复同 ID 提示应合并为 1 条，got=%d", len(h.app.PendingToasts))
	}
	tok := h.app.PendingToasts[0]
	if tok.ID != "net-err" || h.app.ToastCounts["net-err"] != 2 {
		t.Fatalf("Toast 应保留显式 ID 且计数为 2：id=%q count=%d", tok.ID, h.app.ToastCounts["net-err"])
	}
	tok.OnClose()
	if h.app.ToastCounts["net-err"] != 0 {
		t.Fatalf("关闭 Toast 后分组计数应清零，got=%d", h.app.ToastCounts["net-err"])
	}

	// 2. 侧栏单条归档空项目后自动收起该项目分组 + 菜单 anchorKey 隔离。
	projDir := t.TempDir()
	proj := project.Project{ID: "p-collapse", Name: "Demo", Path: projDir, Folders: []string{projDir}}
	h.app.Projects = []project.Project{proj}
	h.app.Prefs.CollapseProjectOnArchive = true
	s := seedTestSession(t, h, "唯一会话", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}}})
	h.settle()
	moved, err := h.store.MoveToProject(context.Background(), s.ID, proj.ID, projDir)
	if err != nil {
		t.Fatal(err)
	}
	h.app.PatchSessionSummary(s.ID, func(cur *session.Summary) { cur.ProjectID = moved.ProjectID; cur.CWD = moved.CWD })
	sidebarsess.OpenSessionMenuAtAnchor(&h.app.App, s.ID, "prog-"+s.ID)
	if h.app.SessionList.Menu == nil || h.app.SessionList.Menu.AnchorKey != "prog-"+s.ID {
		t.Fatalf("会话菜单应记录来源 anchorKey，got=%+v", h.app.SessionList.Menu)
	}
	sidebarsess.SetSessionArchived(&h.app.App, &h.app.sidebar.sessions, s.ID, true)
	h.applyUntil("归档提交后自动收起仅有一条会话的项目分组", func() bool {
		return sidebarsess.IsSectionCollapsed(&h.app.App, state.ProjectKeyPrefix+proj.ID)
	})

	// 3. 项目编辑名允许清空不回弹。
	h.app.Workspace.ProjectFoldersModal = proj.ID
	h.app.Workspace.ProjectEditName = ""
	h.app.Signals.Notify()
	h.tester.Frame()
	if h.app.Workspace.ProjectEditName != "" {
		t.Fatalf("清空项目编辑名输入框后不应在渲染期强制回填旧名，got=%q", h.app.Workspace.ProjectEditName)
	}
	h.app.Workspace.ProjectFoldersModal = ""

	// 4. 独立会话窗口与主窗口草稿双向同步。
	h.app.CurrentID = s.ID
	h.app.Composer.Input = "主窗草稿"
	h.app.sessions.SaveCurrentDraft()
	if entry := h.app.SavedSessionDraft(s.ID); entry.Text != "主窗草稿" {
		t.Fatalf("saveCurrentDraft 应同步保存主窗草稿：%+v", entry)
	}
	sw := &state.SessionPopoutWindow{SessionID: s.ID}
	h.app.RestorePaneDraft(sw.EnsurePane())
	if sw.Pane.Composer.Input != "主窗草稿" {
		t.Fatal("独立窗未恢复主窗输入")
	}
	sw.EnsurePane().Composer.Input = "独立窗更新草稿"
	deskwin.SyncSessionWindowDraft(&h.app.App, sw)
	if h.app.Composer.Input != "独立窗更新草稿" || h.app.SavedSessionDraft(s.ID).Text != "独立窗更新草稿" {
		t.Fatalf("独立会话窗草稿更新应同步回主窗与 drafts：input=%q draft=%q", h.app.Composer.Input, h.app.SavedSessionDraft(s.ID).Text)
	}
}
