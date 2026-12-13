package diffstream

import (
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func assertNoReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现绑定/视图内非法写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

func TestFormatStatCount(t *testing.T) {
	if got := FormatStatCount(42); got != "42" {
		t.Fatalf("got=%q want 42", got)
	}
	if got := FormatStatCount(12340); got != "12.3k" {
		t.Fatalf("got=%q want 12.3k", got)
	}
	if got := FormatStatCount(1_250_000); got != "1.2m" && got != "1.3m" {
		t.Fatalf("got=%q want 1.2m/1.3m", got)
	}
}

func TestDiffStreamToolbarNarrowHidesSplitAndRendersStickyItem(t *testing.T) {
	toggledAll := false
	wrapToggled := false
	itemToggled := false
	rightClicked := false
	copiedPath := ""
	splitMode := false
	if SplitMinWidth != 720 {
		t.Fatalf("SplitMinWidth = %v, want 720", SplitMinWidth)
	}
	canSplit := false // 模拟 <720px 禁用分栏

	p := theme.Compute(false, style.Hex("#339cff"), 0.5)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.Root().Style(style.Background(p.Shell))
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			Toolbar(ToolbarSpec{
				Key:            "ds-bar",
				FileCountText:  "2 个文件",
				TotalAdded:     12,
				TotalRemoved:   3,
				AnyExpanded:    true,
				CanSplit:       canSplit,
				Split:          func() bool { return splitMode },
				Wrap:           false,
				ExpandAllTip:   "全部展开",
				CollapseAllTip: "全部折叠",
				UnifiedLabel:   "统一视图",
				SplitLabel:     "分栏视图",
				WrapTip:        "自动换行",
				OnToggleAll:    func() { toggledAll = true },
				OnSplitChange:  func(s bool) { splitMode = s },
				OnWrapToggle:   func() { wrapToggled = true },
			})
			FileItem(FileItemSpec{
				Key:          "ds-item-0",
				Path:         "internal/app/main.go",
				Icon:         icons.FileCode,
				Added:        10,
				Removed:      2,
				StatusBadge:  "M",
				Open:         true,
				ShowDir:      true,
				CopyTip:      "复制路径",
				CopiedTip:    "已复制",
				OnToggle:     func() { itemToggled = true },
				OnCopy:       func(path string) { copiedPath = path },
				OnRightClick: func(_, _ float32) { rightClicked = true },
				Body: func() {
					ui.Text("+added line").Style(style.Font("monospace"), style.FontSize(12), style.TextColor(p.Ink))
				},
			})
		})
	}, 480, 320)
	tester.Frame()

	// <720px 时分栏切换按钮不应存在。
	if err := tester.Click("分栏视图"); err == nil {
		t.Fatal("窄宽（<720px）下分栏切换按钮必须隐藏禁用")
	}
	if err := tester.Click("全部折叠"); err != nil || !toggledAll {
		t.Fatalf("点击全部折叠失败：err=%v toggled=%v", err, toggledAll)
	}
	if err := tester.Click("自动换行"); err != nil || !wrapToggled {
		t.Fatalf("点击自动换行失败：err=%v wrap=%v", err, wrapToggled)
	}
	if err := tester.Click("internal/app/main.go"); err != nil || !itemToggled {
		t.Fatalf("点击文件头折叠失败：err=%v toggled=%v", err, itemToggled)
	}
	// 悬停行头后点击复制路径与右键菜单。
	if rowRect, ok := tester.Find("internal/app/main.go"); ok {
		tester.MoveTo(ui.Point{X: rowRect.X + 20, Y: rowRect.Y + rowRect.H/2})
		tester.Frame()
		if err := tester.Click("复制路径"); err != nil || copiedPath != "internal/app/main.go" {
			t.Fatalf("悬停后点击复制路径失败：err=%v copied=%q", err, copiedPath)
		}
		tester.RightClickAt(ui.Point{X: rowRect.X + 20, Y: rowRect.Y + rowRect.H/2})
		tester.Frame()
		if !rightClicked {
			t.Fatal("右键点击文件头应触发 OnRightClick")
		}
	}
	assertNoReactiveIssues(t, tester)
}
