// regression_p6_test.go 回归测试 Phase P6 Git 面板改造：多行选区评论直挂实时 DiffState 且保存/取消即时清高亮，提交弹窗响应式零重建。
package git

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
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

func TestGitP6DiffSelectionCommentTargetsLiveStateAndClearsHighlight(t *testing.T) {
	repoRoot := t.TempDir()
	diffKey := GitChangeDiffKey("main.go", false)
	oldText := "package main\n\nfunc a() int {\n\treturn 1\n}\n"
	newText := "package main\n\nfunc a() int {\n\treturn 2\n}\nfunc b() int {\n\treturn 3\n}\n"
	ds, fit := buildGitEditorDiff("main.go", gitutil.FileDiffDetail{OldText: oldText, NewText: newText})
	if ds == nil {
		t.Fatal("构造测试 DiffState 失败")
	}

	st := &TabState{
		Cwd: repoRoot,
		Status: gitutil.Status{
			IsRepo: true,
			Root:   repoRoot,
			Branch: "main",
			Changes: []gitutil.FileChange{
				{Path: "main.go", WorkTree: 'M', Unstaged: true},
			},
		},
	}
	st.EnsureMaps()
	st.OpenUnstaged["main.go"] = true
	st.DiffCache[diffKey] = &DiffEntry{
		DiffState: ds,
		Fit:       fit,
	}

	a := &state.App{}
	h := &Host{
		PlumeEditorTheme: func(p theme.Palette, bg s.Color) *editor.Theme { return &editor.Theme{} },
	}
	h.setTabState(3, st)
	ref := statewf.PanelTabRef{ID: 3, Kind: string(state.PanelGit)}

	lightPal := theme.Compute(false, theme.AccentBlue, 0.5)
	darkPal := theme.Compute(true, theme.AccentBlue, 0.5)
	var palSig *ui.Signal[theme.Palette]

	tt := ui.NewTesterWith(func() {
		palSig = ui.NewSignal(lightPal)
		theme.Bind(palSig)
		ui.Current().Root().Style(s.Background(theme.ColorOf(palSig, func(cur theme.Palette) s.Color { return cur.Shell })))
		BuildGitPane(a, h, ref)
	}, 720, 560, ui.TesterOptions{ReduceMotion: true})
	tt.Frame()

	// 1. 单窗格下应零克隆直接挂载 entry.DiffState，并把 LineSelection/OnLineSelection 绑定到实时 ds。
	if !ds.LineSelection || ds.OnLineSelection == nil || ds.OnGutterButton == nil {
		t.Fatalf("wireGitDiffComments 应直接作用于实时挂载的 DiffState：LineSelection=%v OnLineSelection=%v", ds.LineSelection, ds.OnLineSelection != nil)
	}

	// 2. 模拟多行选区评论触发：在实时 ds 上设置选区并打开评论草稿。
	selRange := editor.DiffLineRange{Side: editor.DiffNew, Start: 2, End: 4}
	ds.SetSelectedLines(selRange, true)
	ds.OnLineSelection(selRange)
	tt.Frame()

	if len(ds.Annotations) != 1 {
		t.Fatalf("触发多行评论草稿后应在实时 ds 上挂载 1 条草稿批注，got=%d", len(ds.Annotations))
	}
	if _, ok := ds.SelectedLines(); !ok {
		t.Fatal("打开草稿前选区应处于选中态")
	}

	// 3. 点击取消按钮应关闭草稿并立即清除实时 ds 的选区高亮。
	m := locales.In("")
	if err := tt.Click(m.CommonCancel()); err != nil {
		t.Fatalf("点击 Diff 评论取消按钮失败：%v (texts=%v)", err, tt.Texts())
	}
	tt.Frame()
	if _, ok := ds.SelectedLines(); ok {
		t.Fatal("取消 Diff 评论后应立即清除实时 ds 的多行选区高亮")
	}
	if len(ds.Annotations) != 0 {
		t.Fatalf("取消 Diff 评论后应移除草稿批注，got=%d", len(ds.Annotations))
	}

	// 4. 提交弹窗底栏按钮随草稿响应式启停且不丢焦，切深色主题原地生效且零诊断违规。
	st.CommitIncludeUnstaged = true
	st.CommitDialogOpen = true
	a.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
	tt.Frame()
	if st.CommitInput.Valid() {
		st.CommitInput.Focus()
		tt.Frame()
	}
	tt.Type("feat: p6 commit test")
	tt.Frame()
	if st.CommitMsg != "feat: p6 commit test" {
		t.Fatalf("提交说明输入期间不应重建丢字，got=%q", st.CommitMsg)
	}
	st.CommitDialogOpen = false
	a.Signals.Notify(kit.DomainOverlays, kit.DomainPanel)
	palSig.Set(darkPal)
	tt.Frame()

	assertP6ReactiveClean(t, tt)
}

func TestGitDiffSplitThreshold720AndCleanRemount(t *testing.T) {
	v := newView(&state.App{}, nil)
	for _, tc := range []struct {
		width float32
		want  bool
	}{
		{0, false},
		{540, false},
		{719, false},
		{720, true},
		{860, true},
	} {
		if got := v.gitCanSplitWidth(tc.width); got != tc.want {
			t.Fatalf("gitCanSplitWidth(%v) = %v, want %v", tc.width, got, tc.want)
		}
	}

	repoRoot := t.TempDir()
	diffKey := GitChangeDiffKey("main.go", false)
	oldText := "package main\n\nfunc a() int {\n\treturn 1\n}\n"
	newText := "package main\n\nfunc a() int {\n\treturn 2\n}\n"
	ds, fit := buildGitEditorDiff("main.go", gitutil.FileDiffDetail{OldText: oldText, NewText: newText})
	if ds == nil {
		t.Fatal("构造测试 DiffState 失败")
	}

	st := &TabState{
		Cwd: repoRoot,
		Status: gitutil.Status{
			IsRepo: true,
			Root:   repoRoot,
			Branch: "main",
			Changes: []gitutil.FileChange{
				{Path: "main.go", WorkTree: 'M', Unstaged: true},
			},
		},
	}
	st.EnsureMaps()
	st.OpenUnstaged["main.go"] = true
	st.DiffCache[diffKey] = &DiffEntry{DiffState: ds, Fit: fit}

	wrap := true
	a := &state.App{Prefs: state.Preferences{DiffSplit: true, DiffWrap: &wrap}}
	h := &Host{
		PlumeEditorTheme: func(_ theme.Palette, bg s.Color) *editor.Theme {
			return &editor.Theme{Background: bg, Text: s.RGB(212, 212, 212), Deleted: s.RGB(248, 81, 73)}
		},
	}
	h.setTabState(4, st)
	ref := statewf.PanelTabRef{ID: 4, Kind: string(state.PanelGit)}
	widthSig := ui.NewSignal(float32(680))
	palSig := ui.NewSignal(theme.Compute(true, theme.AccentBlue, 0.5))

	tt := ui.NewTesterWith(func() {
		theme.Bind(palSig)
		ui.Box().Style(s.Width(widthSig.Get), s.Height(s.Fill)).Children(func() {
			BuildGitPane(a, h, ref)
		})
	}, 900, 560, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if ds.Layout != editor.DiffUnified || tt.HasText("旧文本") {
		t.Fatalf("Git 面板 680px (<720px) 应直接保持统一视图且不挂载旧侧编辑器，layout=%v texts=%q", ds.Layout, tt.Texts())
	}

	widthSig.Set(800)
	tt.Frame()
	tt.Frame()
	if ds.Layout != editor.DiffSplit || !tt.HasText("旧文本") || !tt.HasText("新文本") {
		t.Fatalf("Git 面板拉宽至 800px (>=720px) 应重建为分栏视图，layout=%v texts=%q", ds.Layout, tt.Texts())
	}

	widthSig.Set(680)
	tt.Frame()
	tt.Frame()
	if ds.Layout != editor.DiffUnified || tt.HasText("旧文本") || !tt.HasText("新文本") {
		t.Fatalf("Git 面板缩回 680px (<720px) 应重建回统一视图并卸载旧侧编辑器，layout=%v texts=%q", ds.Layout, tt.Texts())
	}
	assertP6ReactiveClean(t, tt)
}
