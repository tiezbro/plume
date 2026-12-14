// desktop_drop_test.go 验证双分屏场景下外部文件拖放按 PaneRect 命中目标窗格及未命中回落逻辑。
package bridge

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit/pane"
)

func TestDispatchFileDropHitsTargetPaneRect(t *testing.T) {
	a := &state.App{}
	left := pane.NewChatPane("left", pane.ModeFull)
	left.SessionID = "sess-left"
	left.PaneRect = ui.Rect{X: 0, Y: 0, W: 500, H: 800}

	right := pane.NewChatPane("right", pane.ModeFull)
	right.SessionID = "sess-right"
	right.PaneRect = ui.Rect{X: 500, Y: 0, W: 500, H: 800}

	a.Composer.Panes.Primary = left
	a.Composer.Panes.Secondary = right
	a.Composer.Panes.ActiveID = left.ID

	var attached []string
	h := &Host{
		HasSkinStudioDialog:        func() bool { return false },
		HasMainGitDialog:           func() bool { return false },
		HasSettingsCommandsOverlay: func() bool { return false },
		FocusPane: func(target *state.ChatPane) {
			a.Composer.Panes.SetActive(target.ID)
			a.CommitActiveSession(target.SessionID)
		},
		AttachFilePaths: func(target *state.ChatPane, paths []string) {
			if target != right || a.CurrentID != target.SessionID {
				t.Fatal("添加附件前应先激活落点会话")
			}
			attached = append(attached, paths...)
		},
	}

	// 命中右侧窗格：应切换到右窗格并记录目标窗格/会话后附加文件。
	DispatchFileDrop(a, h, []string{"/tmp/demo.txt"}, 720, 300)
	if a.Composer.Panes.ActiveID != right.ID || a.MainWindow().Confirms.TargetPaneID != right.ID || a.MainWindow().Confirms.TargetSessionID != "sess-right" {
		t.Fatalf("拖放到右屏应命中并激活右窗格，active=%q targetPane=%q targetSess=%q", a.Composer.Panes.ActiveID, a.MainWindow().Confirms.TargetPaneID, a.MainWindow().Confirms.TargetSessionID)
	}
	if len(attached) != 1 || attached[0] != "/tmp/demo.txt" {
		t.Fatalf("应派发 AttachFilePaths，got=%v", attached)
	}

	// 落点在两窗格外：应平滑回落当前激活窗格（right）。
	if got := ResolveFileDropPane(a, 1400, 900); got != right {
		t.Fatalf("未命中任何 PaneRect 时应回落当前激活窗格，got=%v", got)
	}
}

func TestDispatchFileDropRoutesToChildPaneAndBlocksReadOnlySubagents(t *testing.T) {
	a := &state.App{}
	mainPane := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
	mainPane.SessionID = "sess-main"
	mainPane.PaneRect = ui.Rect{X: 0, Y: 0, W: 700, H: 800}
	a.Composer.Panes.Primary = mainPane
	a.Composer.Panes.ActiveID = mainPane.ID

	sideChild := pane.NewChatPane("sidechat-panel-1", pane.ModeChild)
	sideChild.SessionID = "sess-side"
	sideChild.PaneRect = ui.Rect{X: 700, Y: 80, W: 360, H: 720}

	panelOpen := true
	panelRect := ui.Rect{X: 700, Y: 0, W: 360, H: 800}
	panelKind := state.PanelTabKind("side-chat")
	panelTabID := 1
	a.RegisterVisibleChildPane(sideChild)

	var gotTarget *state.ChatPane
	var gotPaths []string
	h := &Host{
		ActivePanelDropTarget: func() (bool, ui.Rect, state.PanelTabKind, int) {
			return panelOpen, panelRect, panelKind, panelTabID
		},
		HasSkinStudioDialog:        func() bool { return false },
		HasMainGitDialog:           func() bool { return false },
		HasSettingsCommandsOverlay: func() bool { return false },
		AttachFilePaths: func(cp *state.ChatPane, paths []string) {
			gotTarget = cp
			gotPaths = append([]string(nil), paths...)
		},
	}

	// 1. 命中侧边聊天子窗格主体：路由给 sideChild，不改主舞台激活窗格。
	DispatchFileDrop(a, h, []string{"/tmp/side.go"}, 820, 400)
	if gotTarget != sideChild || len(gotPaths) != 1 || gotPaths[0] != "/tmp/side.go" {
		t.Fatalf("拖放到侧边聊天子窗格应命中 sideChild，gotTarget=%v paths=%v", gotTarget, gotPaths)
	}
	if a.Composer.Panes.ActiveID != mainPane.ID {
		t.Fatalf("拖放到子窗格不应改动主舞台 ActiveID，got=%q", a.Composer.Panes.ActiveID)
	}

	// 2. 落点在侧边聊天面板顶栏（PanelRect 内、ChildPane.PaneRect 外）：仍应路由给该面板内可写子窗格。
	gotTarget, gotPaths = nil, nil
	DispatchFileDrop(a, h, []string{"/tmp/header.md"}, 820, 20)
	if gotTarget != sideChild || len(gotPaths) != 1 || gotPaths[0] != "/tmp/header.md" {
		t.Fatalf("拖放到侧边聊天面板顶栏应命中面板内子窗格，gotTarget=%v paths=%v", gotTarget, gotPaths)
	}

	// 3. 切到只读子智能体面板（无已登记可写子窗格）：拦截不透传到主聊天。
	a.ResetVisibleChildPanes()
	panelKind = state.PanelTabKind("subagents")
	panelTabID = 2
	gotTarget, gotPaths = nil, nil
	DispatchFileDrop(a, h, []string{"/tmp/readonly.txt"}, 820, 400)
	if gotTarget != nil || len(gotPaths) != 0 {
		t.Fatalf("只读子智能体面板应拦截拖放而不回落主聊天，gotTarget=%v paths=%v", gotTarget, gotPaths)
	}
}
