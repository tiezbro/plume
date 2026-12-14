// file_drop_test.go 覆盖桌面拖放路径转义与按面板/模态窗口区域路由回归。
package bridge_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	deskbridge "plume/internal/app/desktop/bridge"
	"plume/internal/app/state"
)

func TestQuotePathsForShellPOSIXAndWindows(t *testing.T) {
	posix := deskbridge.QuotePathsForShell([]string{"/tmp/simple.txt", "/tmp/my file's (1).md"}, false)
	wantPosix := `/tmp/simple.txt '/tmp/my file'\''s (1).md' `
	if posix != wantPosix {
		t.Fatalf("POSIX 转义不符：got=%q want=%q", posix, wantPosix)
	}

	win := deskbridge.QuotePathsForShell([]string{`C:\Users\o'neil\file 1.txt`}, true)
	wantWin := `'C:\Users\o''neil\file 1.txt' `
	if win != wantWin {
		t.Fatalf("Windows 转义不符：got=%q want=%q", win, wantWin)
	}

	if got := deskbridge.QuotePathsForShell([]string{"   ", ""}, false); got != "" {
		t.Fatalf("空白路径应返回空串，got=%q", got)
	}
}

func TestDispatchFileDropRoutesByRectAndModals(t *testing.T) {
	a := &state.App{}
	var droppedToFiles []string
	h := &deskbridge.Host{
		ActivePanelDropTarget: func() (bool, ui.Rect, state.PanelTabKind, int) {
			return true, ui.Rect{X: 600, Y: 40, W: 400, H: 600}, state.PanelFiles, 1
		},
		HandleFilesExternalDrop: func(paths []string) bool {
			droppedToFiles = append([]string(nil), paths...)
			return true
		},
		AttachFilePaths: func(_ *state.ChatPane, paths []string) {
			for _, p := range paths {
				a.Composer.Attachments = append(a.Composer.Attachments, state.PendingAttachment{Name: filepath.Base(p)})
			}
		},
	}
	tmpFile := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(tmpFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. 落点在打开的文件面板内：交给文件树处理器，不加入输入框附件。
	deskbridge.DispatchFileDrop(a, h, []string{tmpFile}, 720, 200)
	if len(droppedToFiles) != 1 || droppedToFiles[0] != tmpFile {
		t.Fatalf("应分发给文件面板处理，got=%v", droppedToFiles)
	}
	if len(a.Composer.Attachments) != 0 {
		t.Fatalf("文件面板已消费拖放，不应同时挂入输入框附件，got=%d", len(a.Composer.Attachments))
	}

	// 2. 设置弹窗打开时屏蔽拖放，不透传给下层面板或输入框。
	droppedToFiles = nil
	a.Settings.SettingsOpen = true
	deskbridge.DispatchFileDrop(a, h, []string{tmpFile}, 720, 200)
	if len(droppedToFiles) != 0 || len(a.Composer.Attachments) != 0 {
		t.Fatalf("设置模态开启时应阻断拖放，files=%v atts=%d", droppedToFiles, len(a.Composer.Attachments))
	}
	a.Settings.SettingsOpen = false

	// 3. 落点在面板外：归入输入框附件。
	deskbridge.DispatchFileDrop(a, h, []string{tmpFile}, 120, 200)
	if len(a.Composer.Attachments) != 1 {
		t.Fatalf("落点在主聊天区应加入输入框附件，got=%d", len(a.Composer.Attachments))
	}
}
