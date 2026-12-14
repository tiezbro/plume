// regression_p6_test.go 回归测试 Phase P6 文件树改造：后台刷新替换节点指针不销毁活跃内联重命名输入框，且拖悬取消定时器后不再误展开目录。
package files

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/ui/tokens/theme"
)

func assertP6ReactiveClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现视图/绑定内非法写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

func TestFilesP6BackgroundRefreshPreservesInlineRenameInput(t *testing.T) {
	root := t.TempDir()
	mainFile := filepath.Join(root, "main.go")
	otherFile := filepath.Join(root, "other.go")
	siblingFile := filepath.Join(root, "new_sibling.go")
	for _, fp := range []string{mainFile, otherFile} {
		if err := os.WriteFile(fp, []byte("package demo\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	rootNode := &FileTreeNode{
		Name:   filepath.Base(root),
		Path:   root,
		IsDir:  true,
		Open:   true,
		Loaded: true,
		Children: []*FileTreeNode{
			{Name: "main.go", Path: mainFile},
			{Name: "other.go", Path: otherFile},
		},
	}
	st := &TabState{
		ID:       1,
		RootPath: root,
		Roots:    []*FileTreeNode{rootNode},
		Visible:  true,
	}
	ref := statewf.PanelTabRef{ID: 1, Kind: "files"}
	a := &state.App{}
	h := &Host{tabs: map[int]*TabState{1: st}}

	lightPal := theme.Compute(false, theme.AccentBlue, 0.5)
	darkPal := theme.Compute(true, theme.AccentBlue, 0.5)
	var palSig *ui.Signal[theme.Palette]

	tt := ui.NewTesterWith(func() {
		palSig = ui.NewSignal(lightPal)
		theme.Bind(palSig)
		ui.Current().Root().Style(s.Background(theme.ColorOf(palSig, func(cur theme.Palette) s.Color { return cur.Shell })))
		BuildFilesPane(a, h, ref)
	}, 420, 480, ui.TesterOptions{ReduceMotion: true})
	tt.Frame()

	// 1. 启动 main.go 内联重命名，AutoFocus 聚焦并先输入前半段草稿。
	StartFilesRename(a, h, st, mainFile)
	tt.Frame()
	if !st.RenameInput.Valid() {
		t.Fatal("启动重命名后应挂载 RenameInput 元素")
	}
	origInput := st.RenameInput
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("renamed")
	tt.Frame()
	if st.RenameDraft != "renamed" {
		t.Fatalf("重命名草稿应为 renamed，got=%q", st.RenameDraft)
	}

	// 2. 模拟后台目录刷新：整组替换 rootNode.Children 为全新 *FileTreeNode 指针并插入新兄弟节点。
	rootNode.Children = []*FileTreeNode{
		{Name: "main.go", Path: mainFile},
		{Name: "new_sibling.go", Path: siblingFile},
		{Name: "other.go", Path: otherFile},
	}
	a.Signals.Notify(kit.DomainPanel)
	tt.Frame()

	if st.RenamingPath != mainFile {
		t.Fatalf("后台刷新后应仍处于 main.go 重命名态，got=%q", st.RenamingPath)
	}
	if st.RenameInput != origInput {
		t.Fatal("后台刷新替换节点指针不应销毁并重建正在编辑的内联重命名输入框")
	}
	if !tt.HasText("new_sibling.go") {
		t.Fatalf("后台刷新新增的兄弟文件应正常显现，texts=%v", tt.Texts())
	}

	// 3. 继续打字应落在同一聚焦输入框内，不丢焦不清空。
	tt.Type("_v2.go")
	tt.Frame()
	if st.RenameDraft != "renamed_v2.go" {
		t.Fatalf("刷新后继续输入应追加到同一重命名输入框，got=%q", st.RenameDraft)
	}

	palSig.Set(darkPal)
	tt.Frame()
	assertP6ReactiveClean(t, tt)
}

func TestFilesP6DragHoverCancelPreventsStaleExpand(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "folder")
	fileA := filepath.Join(root, "a.txt")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileA, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}

	subNode := &FileTreeNode{Name: "folder", Path: subDir, IsDir: true, Open: false, Loaded: true}
	fileNode := &FileTreeNode{Name: "a.txt", Path: fileA, IsDir: false}
	rootNode := &FileTreeNode{
		Name:     filepath.Base(root),
		Path:     root,
		IsDir:    true,
		Open:     true,
		Loaded:   true,
		Children: []*FileTreeNode{subNode, fileNode},
	}
	st := &TabState{
		ID:       2,
		RootPath: root,
		Roots:    []*FileTreeNode{rootNode},
		Visible:  true,
	}
	ref := statewf.PanelTabRef{ID: 2, Kind: "files"}
	a := &state.App{}
	h := &Host{tabs: map[int]*TabState{2: st}}
	v := newView(a, h)

	rows := []FlatFileRow{
		{Key: "node:" + root, Kind: FlatFileNode, Depth: 0, IsRoot: true, Node: rootNode},
		{Key: "node:" + subDir, Kind: FlatFileNode, Depth: 1, Node: subNode},
		{Key: "node:" + fileA, Kind: FlatFileNode, Depth: 1, Node: fileNode},
	}
	rects := map[string]ui.Rect{
		subDir: {X: 10, Y: 40, W: 200, H: 26},
		fileA:  {X: 10, Y: 70, W: 200, H: 26},
	}

	triggerHover := ui.NewSignal(0)
	lightPal := theme.Compute(false, theme.AccentBlue, 0.5)
	var palSig *ui.Signal[theme.Palette]

	tt := ui.NewTesterWith(func() {
		palSig = ui.NewSignal(lightPal)
		theme.Bind(palSig)
		ui.Current().Root().Style(s.Background(theme.ColorOf(palSig, func(cur theme.Palette) s.Color { return cur.Shell })))
		BuildFilesPane(a, h, ref)
		first := true
		ui.Watch(triggerHover.Get, func(step, _ int) {
			if first {
				first = false
				return
			}
			switch step {
			case 1:
				// 悬停在未展开的 folder 上，挂起 600ms 展开定时器。
				st.DragActivePath = fileA
				st.DragSourcePaths = []string{fileA}
				v.finalizeFileTreeDrag(st, rows, rects, FileTreeDragSample{
					ActiveRendered: true, Held: true, PtrX: 40, PtrY: 50,
				})
			case 2:
				// 拖离全部行，应立刻取消 600ms 定时器。
				v.finalizeFileTreeDrag(st, rows, rects, FileTreeDragSample{
					ActiveRendered: true, Held: true, PtrX: 40, PtrY: 300,
				})
			case 3:
				// 再次悬停后调用 ResetFilesDragState，同样取消定时器。
				st.DragActivePath = fileA
				st.DragSourcePaths = []string{fileA}
				v.finalizeFileTreeDrag(st, rows, rects, FileTreeDragSample{
					ActiveRendered: true, Held: true, PtrX: 40, PtrY: 50,
				})
				ResetFilesDragState(st)
			}
		})
	}, 420, 480, ui.TesterOptions{ReduceMotion: true})
	tt.Frame()

	// 场景 1：悬停 300ms 后拖离，再推进 700ms，目录绝不能被旧定时器误展开。
	triggerHover.Set(1)
	tt.Frame()
	if st.DragHoverDir != subDir || st.DragHoverCancel == nil {
		t.Fatalf("悬停折叠目录后应记录 DragHoverDir 与 DragHoverCancel：dir=%q cancel=%v", st.DragHoverDir, st.DragHoverCancel != nil)
	}
	tt.Advance(300 * time.Millisecond)
	if subNode.Open {
		t.Fatal("悬停 300ms（未满 600ms）时不应提前展开目录")
	}
	triggerHover.Set(2)
	tt.Frame()
	if st.DragHoverDir != "" || st.DragHoverCancel != nil {
		t.Fatalf("拖离行后应清空 DragHoverDir 并取消定时器：dir=%q cancel=%v", st.DragHoverDir, st.DragHoverCancel != nil)
	}
	tt.Advance(700 * time.Millisecond)
	if subNode.Open {
		t.Fatal("已取消的 600ms 拖悬定时器到期后不得误展开目录")
	}

	// 场景 2：悬停后直接 ResetFilesDragState，再推进 700ms 同样不误展开。
	triggerHover.Set(3)
	tt.Frame()
	if st.DragHoverCancel != nil {
		t.Fatal("ResetFilesDragState 后 DragHoverCancel 应已清空")
	}
	tt.Advance(700 * time.Millisecond)
	if subNode.Open {
		t.Fatal("ResetFilesDragState 取消定时器后目录不得误展开")
	}

	assertP6ReactiveClean(t, tt)
}
