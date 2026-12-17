// file_drop_element_regression_test.go 端到端真渲染回归测试：覆盖元素级 OnFileDrop 在双分屏、文件树面板、
// 终端面板、设置模态拦截与根容器空白区回落的完整路由，替代已移除的窗口级坐标分发。
package shell

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	panelfiles "plume/internal/app/panel/files"
	panelframe "plume/internal/app/panel/frame"
	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func TestElementLevelFileDropRouting(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	h := newSplitE2EHarness(t)
	m := locales.In("zh-Hans")

	workDir := t.TempDir()
	srcDir := t.TempDir()
	leftFile := filepath.Join(srcDir, "left_note.txt")
	rightFile := filepath.Join(srcDir, "right_note.txt")
	treeFile := filepath.Join(srcDir, "copied_to_tree.txt")
	termFile := filepath.Join(srcDir, "term target.txt")
	rootFile := filepath.Join(srcDir, "root_fallback.txt")
	for _, p := range []string{leftFile, rightFile, treeFile, termFile, rootFile} {
		if err := os.WriteFile(p, []byte("hello"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Now().UnixMilli()
	sLeft := seedTestSession(t, h, "左屏会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "left"}}, Timestamp: now - 2000},
	})
	sRight := seedTestSession(t, h, "右屏会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "right"}}, Timestamp: now - 1000},
	})
	h.app.PatchSessionSummary(sLeft.ID, func(sum *session.Summary) { sum.CWD = workDir })
	h.app.Projects = []project.Project{{ID: "p1", Name: "demo", Path: workDir}}

	h.app.sessions.OpenSession(sLeft.ID)
	waitSessionLoaded(t, h, sLeft.ID)
	openSplitViaSidebarMenu(t, h, m, sRight.ID)
	h.settle()

	leftPane := h.app.PrimaryPane()
	rightPane := h.app.Composer.Panes.Secondary
	if leftPane == nil || rightPane == nil || leftPane.PaneRect.W <= 0 || rightPane.PaneRect.W <= 0 {
		t.Fatalf("双分屏窗格未就绪：left=%+v right=%+v", leftPane, rightPane)
	}

	// 1. 拖放到右窗格：命中右侧 ChatPane.OnFileDrop，仅挂到右屏并同步激活右屏与 ConfirmTarget。
	h.app.sessions.FocusPane(leftPane)
	h.settle()
	rPt := ui.Point{X: rightPane.PaneRect.X + rightPane.PaneRect.W/2, Y: rightPane.PaneRect.Y + rightPane.PaneRect.H/2}
	if !h.tester.DropFiles(rPt, rightFile) {
		t.Fatalf("拖放到右屏 %+v 应被消费", rPt)
	}
	h.settle()
	if h.app.Composer.Panes.ActiveID != rightPane.ID || h.app.MainWindow().Confirms.TargetPaneID != rightPane.ID {
		t.Fatalf("拖放到右屏应激活右窗格并同步 ConfirmTarget，active=%q target=%q", h.app.Composer.Panes.ActiveID, h.app.MainWindow().Confirms.TargetPaneID)
	}
	if len(rightPane.Composer.Attachments) != 1 || rightPane.Composer.Attachments[0].Name != "right_note.txt" {
		t.Fatalf("右屏应收到 right_note.txt，got=%+v", rightPane.Composer.Attachments)
	}
	if len(leftPane.Composer.Attachments) != 0 {
		t.Fatalf("左屏不应被右屏拖放污染，got=%+v", leftPane.Composer.Attachments)
	}

	// 2. 拖放到左窗格：命中左侧 ChatPane.OnFileDrop，仅挂到左屏并切回左屏。
	lPt := ui.Point{X: leftPane.PaneRect.X + leftPane.PaneRect.W/2, Y: leftPane.PaneRect.Y + leftPane.PaneRect.H/2}
	if !h.tester.DropFiles(lPt, leftFile) {
		t.Fatalf("拖放到左屏 %+v 应被消费", lPt)
	}
	h.settle()
	if h.app.Composer.Panes.ActiveID != leftPane.ID {
		t.Fatalf("拖放到左屏应激活左窗格，active=%q", h.app.Composer.Panes.ActiveID)
	}
	if len(leftPane.Composer.Attachments) != 1 || leftPane.Composer.Attachments[0].Name != "left_note.txt" {
		t.Fatalf("左屏应收到 left_note.txt，got=%+v", leftPane.Composer.Attachments)
	}

	// 3. 设置模态弹窗打开时：元素级拖放被阻断，不落入聊天输入框。
	h.app.OpenSettings(state.SecGeneral)
	h.settle()
	_ = h.tester.DropFiles(lPt, rootFile)
	h.settle()
	if len(leftPane.Composer.Attachments) != 1 {
		t.Fatalf("设置模态打开时不应接收拖放附件，got=%d", len(leftPane.Composer.Attachments))
	}
	h.app.CloseSettings()
	h.settle()

	// 4. 落点在主窗口侧栏/顶栏空白区（非具体面板或聊天窗格）：由 rootEl.OnFileDrop 兜底附加到当前激活主窗格。
	sidebarPt := ui.Point{X: 24, Y: 24}
	if !h.tester.DropFiles(sidebarPt, rootFile) {
		t.Fatalf("落点在根容器空白区 %+v 应由 rootEl 兜底消费", sidebarPt)
	}
	h.settle()
	if len(leftPane.Composer.Attachments) != 2 || leftPane.Composer.Attachments[1].Name != "root_fallback.txt" {
		t.Fatalf("根容器兜底拖放应挂到当前激活窗格，got=%+v", leftPane.Composer.Attachments)
	}

	// 5. 打开文件树面板：拖放到面板主体应拷贝进工作区目录，不追加聊天附件。
	panelfiles.OpenFilesPanelFor(&h.app.App, &h.app.panels.files, workDir, nil)
	h.applyUntil("文件树面板就绪", func() bool {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		tab, ok := h.activePanelTab()
		return h.app.panelCtrl.IsPanelOpen() && ok && tab.Kind == string(state.PanelFiles) && h.panelRect().W > 80
	})
	pr := h.panelRect()
	filesBodyPt := ui.Point{X: pr.X + pr.W/2, Y: pr.Y + pr.H/2}
	if !h.tester.DropFiles(filesBodyPt, treeFile) {
		t.Fatalf("拖放到文件树面板主体 %+v 应被消费", filesBodyPt)
	}
	h.settle()
	if _, err := os.Stat(filepath.Join(workDir, "copied_to_tree.txt")); err != nil {
		t.Fatalf("拖放到文件树应将文件复制到工作区：%v", err)
	}
	if len(leftPane.Composer.Attachments) != 2 {
		t.Fatalf("拖放到文件树不应追加聊天附件，got=%d", len(leftPane.Composer.Attachments))
	}

	// 6. 打开终端面板：拖放到终端主体应将转义路径粘贴到 PTY，不追加聊天附件。
	var spawned *terminal.Terminal
	origNewTerm := h.app.panels.terminal.NewTerminal
	h.app.panels.terminal.NewTerminal = func(opts terminal.Options) (*terminal.Terminal, error) {
		term, err := origNewTerm(opts)
		if err == nil {
			spawned = term
		}
		return term, err
	}
	defer func() { h.app.panels.terminal.NewTerminal = origNewTerm }()

	panelframe.NewTerminalTab(&h.app.App, &h.app.panels.frame)
	h.applyUntil("终端面板就绪", func() bool {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		tab, ok := h.activePanelTab()
		return h.app.panelCtrl.IsPanelOpen() && ok && tab.Kind == string(state.PanelTerminal) && spawned != nil
	})
	pr = h.panelRect()
	termBodyPt := ui.Point{X: pr.X + pr.W/2, Y: pr.Y + pr.H/2}
	if !h.tester.DropFiles(termBodyPt, termFile) {
		t.Fatalf("拖放到终端面板主体 %+v 应被消费", termBodyPt)
	}
	h.settle()
	if len(leftPane.Composer.Attachments) != 2 {
		t.Fatalf("拖放到终端不应追加聊天附件，got=%d", len(leftPane.Composer.Attachments))
	}
	wantTermNeedle := `term\ target.txt`
	if runtime.GOOS == "windows" {
		wantTermNeedle = "term target.txt"
	}
	h.waitTerminalText(spawned, wantTermNeedle)
}
