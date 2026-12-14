// regression_p8_test.go 回归测试 Phase P8 拖放路由优先读取 PanelHandle.Bounds() 实时布局矩形。
package bridge

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
)

func TestP8DropRoutesUsingLivePanelHandleBounds(t *testing.T) {
	a := &state.App{}
	var panelHandle ui.Element
	var droppedFiles []string
	var attachedMain []string
	h := &Host{
		ActivePanelDropTarget: func() (bool, ui.Rect, state.PanelTabKind, int) {
			return true, panelHandle.Bounds(), state.PanelFiles, 1
		},
		HandleFilesExternalDrop: func(paths []string) bool {
			droppedFiles = append([]string(nil), paths...)
			return true
		},
		AttachFilePaths: func(_ *state.ChatPane, paths []string) {
			attachedMain = append(attachedMain, paths...)
		},
	}

	panelW := ui.NewSignal(float32(360))
	tester := ui.NewTester(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Key("main-stage").Style(s.Grow(1), s.Height(s.Fill))
			ui.Box().Key("live-panel").Ref(&panelHandle).Style(
				s.Width(func() s.Length { return s.Px(panelW.Get()) }),
				s.Height(s.Fill),
			)
		})
	}, 1000, 600)
	tester.Frame()

	// 1. 面板宽度 360（X: 640..1000）：落点 700 应命中 PanelHandle.Bounds() 路由给文件面板。
	DispatchFileDrop(a, h, []string{"/tmp/live.go"}, 700, 200)
	if len(droppedFiles) != 1 || droppedFiles[0] != "/tmp/live.go" || len(attachedMain) != 0 {
		t.Fatalf("应经实时 PanelHandle.Bounds() 路由到文件面板：files=%v main=%v bounds=%+v",
			droppedFiles, attachedMain, panelHandle.Bounds())
	}

	// 2. 面板实时收窄到 200（X: 800..1000）：原 X=700 应立刻落回主聊天，X=850 仍命中面板。
	droppedFiles, attachedMain = nil, nil
	panelW.Set(200)
	tester.Frame()

	DispatchFileDrop(a, h, []string{"/tmp/to-main.go"}, 700, 200)
	if len(attachedMain) != 1 || len(droppedFiles) != 0 {
		t.Fatalf("面板收窄后 X=700 应落回主聊天：files=%v main=%v bounds=%+v",
			droppedFiles, attachedMain, panelHandle.Bounds())
	}

	droppedFiles, attachedMain = nil, nil
	DispatchFileDrop(a, h, []string{"/tmp/to-panel.go"}, 850, 200)
	if len(droppedFiles) != 1 || len(attachedMain) != 0 {
		t.Fatalf("面板收窄后 X=850 应命中面板：files=%v main=%v bounds=%+v",
			droppedFiles, attachedMain, panelHandle.Bounds())
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("Untracked=%v", u)
	}
	if sf := tester.StaticEffects(); len(sf) > 0 {
		t.Fatalf("StaticEffects=%v", sf)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("OwnedWrites=%v", ow)
	}
}
