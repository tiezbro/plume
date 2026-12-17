package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/workspace"
)

func TestChatWorkspaceUIPanelPromoteDeleteGuardAndSettings(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	chatRoot := filepath.Join(t.TempDir(), "workspaces")
	h.app.Prefs.ChatWorkspaceRoot = chatRoot
	h.settle()

	// 1. 纯欢迎页（未产文件）：顶栏不出现「临时工作区」，无磁盘空目录。
	if _, ok := h.tester.Find("临时工作区"); ok {
		t.Fatal("空白欢迎页不应显示「临时工作区」顶栏按钮")
	}

	// 2. 创建无项目散聊会话并物化其聊天工作区，写入 fibonacci.py。
	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "Python 斐波那契脚本", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "帮我写个斐波那契脚本"}}, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "已写好 fibonacci.py"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})
	chatDir, err := workspace.ChatWorkspaceDir(chatRoot, h.app.DataDir, s.ID)
	if err != nil {
		t.Fatalf("ChatWorkspaceDir: %v", err)
	}
	if err := workspace.EnsureChatWorkspacePath(chatDir, chatRoot, h.app.DataDir); err != nil {
		t.Fatalf("EnsureChatWorkspacePath: %v", err)
	}
	if err := os.WriteFile(filepath.Join(chatDir, "fibonacci.py"), []byte("print(55)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.SetCWD(context.Background(), s.ID, chatDir); err != nil {
		t.Fatal(err)
	}
	for i := range h.app.Sessions {
		if h.app.Sessions[i].ID == s.ID {
			h.app.Sessions[i].CWD = chatDir
		}
	}
	h.app.sessions.OpenSession(s.ID)
	h.settle()

	// 顶栏应出现「临时工作区」按钮；高频重复求值 topTitleKey 稳定命中零磁盘路径判定；点击后打开右侧文件面板，显示操作条与 fibonacci.py。
	for range 100 {
		if !h.app.IsChatWorkspacePath(chatDir) {
			t.Fatalf("高频 IsChatWorkspacePath 应稳定识别散聊工作区：%q", chatDir)
		}
	}
	if _, ok := h.tester.Find("临时工作区"); !ok {
		t.Fatalf("已有文件的散聊顶栏应显示「临时工作区」按钮，texts=%q", h.tester.Texts())
	}
	if err := h.tester.Click("临时工作区"); err != nil {
		t.Fatalf("点击顶栏「临时工作区」失败：%v", err)
	}
	h.settle()
	h.applyUntil("文件面板加载出 fibonacci.py", func() bool {
		_, ok := h.findPanelTab(state.PanelFiles)
		if !ok {
			return false
		}
		h.tester.Frame()
		return h.tester.HasText("fibonacci.py")
	})
	h.settle()
	if !h.tester.HasText("fibonacci.py") || !h.tester.HasText("转为项目") {
		t.Fatalf("文件面板应渲染 fibonacci.py 与「转为项目」操作条，texts=%q", h.tester.Texts())
	}
	if err := h.tester.Click("添加面板"); err != nil {
		t.Fatalf("点击面板添加按钮失败：%v", err)
	}
	h.settle()
	if h.tester.HasText("Git") {
		t.Fatalf("未初始化 Git 的散聊临时工作区不应在添加面板菜单显示无关 Git 项，texts=%q", h.tester.Texts())
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()

	// 一键转为项目（迁移到新目录）。
	promotedDir := filepath.Join(t.TempDir(), "my-fib-project")
	proj, copied, err := sidebarproj.PromoteChatWorkspaceToDir(&h.app.App, &h.app.sidebar.projects, s.ID, chatDir, promotedDir)
	if err != nil || proj == nil || copied != 1 {
		t.Fatalf("PromoteChatWorkspaceToDir 失败：proj=%+v copied=%d err=%v", proj, copied, err)
	}
	if raw, rerr := os.ReadFile(filepath.Join(promotedDir, "fibonacci.py")); rerr != nil || string(raw) != "print(55)\n" {
		t.Fatalf("转为项目后目标目录应含 fibonacci.py：got=%q err=%v", string(raw), rerr)
	}
	h.settle()
	if h.app.CurrentProject() == nil || h.app.CurrentProject().ID != proj.ID {
		t.Fatalf("转为项目后当前会话应归属新项目：%v", h.app.CurrentProject())
	}
	if _, ok := h.tester.Find("临时工作区"); ok {
		t.Fatal("转为正式项目后顶栏不应再显示「临时工作区」按钮")
	}

	// 3. 删除非空散聊会话保护：默认保留文件；打开开关则一并清理目录。
	sKeep := seedTestSession(t, h, "保留产物散聊", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}, Timestamp: now - 1000},
	})
	keepDir, err := workspace.ChatWorkspaceDir(chatRoot, h.app.DataDir, sKeep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspace.EnsureChatWorkspacePath(keepDir, chatRoot, h.app.DataDir); err != nil {
		t.Fatal(err)
	}
	keepFile := filepath.Join(keepDir, "keep.py")
	if err := os.WriteFile(keepFile, []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sKeep.CWD = keepDir
	for i := range h.app.Sessions {
		if h.app.Sessions[i].ID == sKeep.ID {
			h.app.Sessions[i].CWD = keepDir
		}
	}
	sidebarsess.OpenSessionDeleteConfirm(&h.app.App, &h.app.sidebar.sessions, sKeep)
	h.applyUntil("删除非空散聊后台扫描临时工作区完成", func() bool {
		return h.app.SessionList.ConfirmDelete != nil && !h.app.SessionList.ConfirmDelete.Probing
	})
	h.settle()
	if !h.tester.HasText("临时工作区包含 1 个文件") {
		t.Fatalf("删除非空散聊应弹出临时工作区文件提示，texts=%q", h.tester.Texts())
	}
	if err := h.tester.Click("删除"); err != nil {
		t.Fatalf("点击删除确认失败：%v", err)
	}
	h.settle()
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("默认未勾选删除工作区时，磁盘文件必须完整保留：%v", err)
	}

	sPurge := seedTestSession(t, h, "一并清理散聊", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}, Timestamp: now - 500},
	})
	purgeDir, err := workspace.ChatWorkspaceDir(chatRoot, h.app.DataDir, sPurge.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspace.EnsureChatWorkspacePath(purgeDir, chatRoot, h.app.DataDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(purgeDir, "tmp.py"), []byte("tmp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sPurge.CWD = purgeDir
	for i := range h.app.Sessions {
		if h.app.Sessions[i].ID == sPurge.ID {
			h.app.Sessions[i].CWD = purgeDir
		}
	}
	sidebarsess.OpenSessionDeleteConfirm(&h.app.App, &h.app.sidebar.sessions, sPurge)
	h.applyUntil("一并清理散聊后台扫描临时工作区完成", func() bool {
		return h.app.SessionList.ConfirmDelete != nil && !h.app.SessionList.ConfirmDelete.Probing
	})
	h.settle()
	if err := h.tester.Click("同时删除临时工作区文件"); err != nil {
		t.Fatalf("点击勾选同时删除工作区开关失败：%v", err)
	}
	h.settle()
	if err := h.tester.Click("删除"); err != nil {
		t.Fatalf("点击删除确认失败：%v", err)
	}
	waitDirRemoved := time.NewTicker(15 * time.Millisecond)
	defer waitDirRemoved.Stop()
	deadline := time.After(5 * time.Second)
	for {
		if _, statErr := os.Stat(purgeDir); errors.Is(statErr, os.ErrNotExist) {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("勾选删除工作区后磁盘目录应被清除：%s", purgeDir)
		case <-waitDirRemoved.C:
		}
	}

	// 4. 设置 → 通用页「聊天临时工作区」：拦截非法 DataDir，接受合法目录，并支持恢复默认。
	var nextPick string
	h.app.Host.OpenDirDialog = func(mygo.OpenDialogOptions) ([]string, error) {
		if nextPick == "" {
			return nil, nil
		}
		return []string{nextPick}, nil
	}
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecGeneral
	h.notifyAll()
	h.settle()

	findBtn := func(label string) ui.Rect {
		r, ok := h.tester.Find(label)
		if !ok {
			t.Fatalf("设置通用页找不到按钮 %q，texts=%q", label, h.tester.Texts())
		}
		if r.Y > 620 {
			st := kit.EnsureScroll(&h.app.Settings.SettingsScroll)
			st.ScrollTo(0, st.Y()+r.Y-360)
			h.settle()
			r, _ = h.tester.Find(label)
		}
		return r
	}

	nextPick = h.app.DataDir
	btn := findBtn("更改目录")
	h.tester.ClickAt(ui.Point{X: btn.X + btn.W/2, Y: btn.Y + btn.H/2})
	h.applyUntil("选择 DataDir 应展示内联错误提示", func() bool {
		h.tester.Frame()
		return h.tester.HasText("该目录不可作为聊天临时工作区（请勿选择系统目录、主目录本身或 Plume 数据目录）")
	})
	if h.app.Prefs.ChatWorkspaceRoot != chatRoot {
		t.Fatalf("非法目录不得覆写生效配置：got=%q want=%q", h.app.Prefs.ChatWorkspaceRoot, chatRoot)
	}

	customRoot := filepath.Join(t.TempDir(), "custom-chat-ws")
	nextPick = customRoot
	btn = findBtn("更改目录")
	h.tester.ClickAt(ui.Point{X: btn.X + btn.W/2, Y: btn.Y + btn.H/2})
	h.applyUntil("合法目录应保存为自定义聊天工作区根目录", func() bool {
		return workspace.SameFilePath(h.app.Prefs.ChatWorkspaceRoot, workspace.Canonical(customRoot))
	})

	resetBtn := findBtn("恢复默认")
	h.tester.ClickAt(ui.Point{X: resetBtn.X + resetBtn.W/2, Y: resetBtn.Y + resetBtn.H/2})
	h.settle()
	if h.app.Prefs.ChatWorkspaceRoot != "" {
		t.Fatalf("点击恢复默认后应清空自定义根目录，got=%q", h.app.Prefs.ChatWorkspaceRoot)
	}
}
