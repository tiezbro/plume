// panel_git_diff_comments_test.go 回归测试 P8-01：图片视觉 Diff、行/段级 Diff 评论与只读禁评、重命名副标、风险仓跳过静默 fetch 及独立取消。
package git

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/tokens/theme"
)

func makeTestPNGBytes(t *testing.T, w, h int, col color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, col)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码 PNG 失败：%v", err)
	}
	return buf.Bytes()
}

func TestGitPanelImageDiffAndRenameSubtitle(t *testing.T) {
	repo := t.TempDir()
	initTempGitRepo(t, repo)

	// 准备一张已提交图片并修改，构造并排图片 Diff；再构造一个重命名条目。
	imgPath := filepath.Join(repo, "logo.png")
	if err := os.WriteFile(imgPath, makeTestPNGBytes(t, 16, 16, color.RGBA{R: 220, A: 255}), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "add", "logo.png")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add 失败：%v %s", err, out)
	}
	cmd = exec.Command("git", "commit", "-m", "add logo")
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit 失败：%v %s", err, out)
	}
	if err := os.WriteFile(imgPath, makeTestPNGBytes(t, 32, 24, color.RGBA{G: 200, A: 255}), 0o600); err != nil {
		t.Fatal(err)
	}

	status, err := gitutil.Inspect(context.Background(), repo)
	if err != nil || !status.IsRepo {
		t.Fatalf("inspect 失败：%v", err)
	}
	// 追加一个已暂存的重命名项以检验 OldPath → Path 清晰副标展示。
	status.Changes = append(status.Changes, gitutil.FileChange{
		Path:    "pkg/new_name.go",
		OldPath: "pkg/old_name.go",
		Index:   'R',
		Staged:  true,
	})

	uiQueue := make(chan func(), 32)
	a := &state.App{
		RT: &state.Runtime{},
	}
	a.RT.BindDispatch(func(fn func()) { uiQueue <- fn })
	h := &Host{
		PlumeEditorTheme: func(p theme.Palette, bg s.Color) *editor.Theme { return &editor.Theme{} },
	}
	st := &state.GitPanelState{
		Cwd:    repo,
		Status: status,
	}
	st.EnsureMaps()
	v := newView(a, h)
	tab := &state.PanelTab{Id: 7, Kind: state.PanelGit, Git: st}
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	// 展开图片 Diff 并等待后台加载与位图解码完成。
	var imgChange gitutil.FileChange
	for _, ch := range status.Changes {
		if ch.Path == "logo.png" {
			imgChange = ch
			break
		}
	}
	v.toggleGitChangeFile(st, imgChange, false)
	key := GitChangeDiffKey("logo.png", false)
	deadline := time.After(5 * time.Second)
	for st.DiffCache[key] == nil || st.DiffCache[key].Loading {
		select {
		case fn := <-uiQueue:
			fn()
		case <-deadline:
			t.Fatal("等待图片 Diff 异步加载超时")
		}
	}
	entry := st.DiffCache[key]
	if !entry.IsImage || entry.OldImage == nil || entry.NewImage == nil {
		t.Fatalf("图片 Diff 应完成双侧位图解码：isImage=%v old=%v new=%v err=%q", entry.IsImage, entry.OldImage != nil, entry.NewImage != nil, entry.ErrText)
	}

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		v.buildGitPane(tab)
	}, 640, 620)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	joined := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(joined, "改动前") || !strings.Contains(joined, "改动后") {
		t.Fatalf("修改后的图片应渲染并排改动前/改动后卡片，实际文本：\n%s", joined)
	}
	if !strings.Contains(joined, "pkg/old_name.go → pkg/new_name.go") {
		t.Fatalf("重命名文件应展示 OldPath → Path 副标，实际文本：\n%s", joined)
	}
	assertCleanGitSignals(t, tester)
}

func TestGitPanelDiffCommentsSendAndReadOnlyViewsDisabled(t *testing.T) {
	repo := t.TempDir()
	initTempGitRepo(t, repo)
	DiffCommentStore().Clear(repo)
	defer DiffCommentStore().Clear(repo)

	a := &state.App{CurrentID: "sess-1"}
	var sentSession, sentPrompt string
	var sentPopout bool
	h := &Host{
		PlumeEditorTheme: func(p theme.Palette, bg s.Color) *editor.Theme { return &editor.Theme{} },
		SendDiffCommentsToAgent: func(sessionID, prompt string, fromPopout bool) {
			sentSession, sentPrompt, sentPopout = sessionID, prompt, fromPopout
		},
	}

	st := &state.GitPanelState{
		Cwd: repo,
		Status: gitutil.Status{
			IsRepo: true,
			Root:   repo,
			Branch: "main",
			Changes: []gitutil.FileChange{
				{Path: "main.go", WorkTree: 'M', Unstaged: true, UnstagedAdded: 1},
			},
		},
	}
	st.EnsureMaps()
	st.OpenUnstaged["main.go"] = true
	changeKey := GitChangeDiffKey("main.go", false)
	changeDS, fit := buildGitEditorDiff("main.go", gitutil.FileDiffDetail{
		OldText: "package main\nfunc a() {}\n",
		NewText: "package main\nfunc a() { println(1) }\n",
	})
	st.DiffCache[changeKey] = &state.GitDiffEntry{
		OldText:   "package main\nfunc a() {}\n",
		NewText:   "package main\nfunc a() { println(1) }\n",
		DiffState: changeDS,
		Fit:       fit,
	}

	// 在评论仓库添加一条评论，验证改动视图渲染底部聚合条且可发送到 Agent。
	DiffCommentStore().Add(repo, diffstream.DiffComment{
		Path:       "main.go",
		Side:       diffstream.CommentSideNew,
		StartLine:  2,
		EndLine:    2,
		AnchorText: "func a() { println(1) }",
		Excerpt:    []string{"+func a() { println(1) }"},
		Body:       "请改用结构化日志",
	})

	v := newView(a, h)
	tab := &state.PanelTab{Id: 9, Kind: state.PanelGit, Git: st}
	a.Panels.PanelWindows = []*state.PanelPopoutWindow{{Tab: tab}} // 模拟弹出窗场景
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		v.buildGitPane(tab)
	}, 640, 620)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	if !changeDS.LineSelection || changeDS.OnGutterButton == nil {
		t.Fatal("改动视图中 DiffState 应开启 LineSelection 与 OnGutterButton")
	}
	if len(changeDS.Annotations) != 1 {
		t.Fatalf("改动视图应把评论渲染为 1 条 Annotation，实际=%d", len(changeDS.Annotations))
	}
	joined := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(joined, "1 条评论") || !strings.Contains(joined, "发给 Agent") {
		t.Fatalf("应展示底部聚合评论条，实际文本：\n%s", joined)
	}

	if err := tester.Click("发给 Agent"); err != nil {
		t.Fatalf("点击发给 Agent 失败：%v", err)
	}
	if sentSession != "sess-1" || !sentPopout || !strings.Contains(sentPrompt, "main.go:2") || !strings.Contains(sentPrompt, "请改用结构化日志") {
		t.Fatalf("发给 Agent 回调参数异常：session=%q popout=%v prompt=%q", sentSession, sentPopout, sentPrompt)
	}
	if DiffCommentStore().Count(repo) != 0 {
		t.Fatal("发送后应自动清空已发评论")
	}

	// 验证历史提交只读视图强制禁用评论（LineSelection=false, Annotations=nil）。
	histDS, histFit := buildGitEditorDiff("main.go", gitutil.FileDiffDetail{
		OldText: "a\n",
		NewText: "b\n",
	})
	histDS.LineSelection = true
	histKey := "c:deadbeef:main.go"
	st.DiffCache[histKey] = &state.GitDiffEntry{
		OldText:   "a\n",
		NewText:   "b\n",
		DiffState: histDS,
		Fit:       histFit,
	}
	st.View = state.GitViewHistory
	st.HistoryLoaded = true
	st.Commits = []gitutil.CommitEntry{{SHA: "deadbeef", ShortSHA: "deadbee", Subject: "chore: test"}}
	st.ExpandedCommit = "deadbeef"
	st.CommitFiles = []gitutil.RefFileChange{{Path: "main.go", Status: 'M', Added: 1, Removed: 1}}
	st.CommitOpenFiles = map[string]bool{"main.go": true}
	a.Signals.Notify(kit.DomainPanel)
	tester.Frame()
	if histDS.LineSelection || histDS.OnGutterButton != nil || len(histDS.Annotations) != 0 {
		t.Fatal("历史提交只读视图必须禁用 LineSelection / OnGutterButton / Annotations")
	}
	assertCleanGitSignals(t, tester)
}

func TestGitPanelRiskyRepoBannerAndSilentFetchCancel(t *testing.T) {
	st := &state.GitPanelState{
		Cwd:           "/Users/demo",
		Status:        gitutil.Status{IsRepo: true, Root: "/Users/demo", Branch: "main"},
		RiskyRepoKind: gitutil.RiskyRepoHome,
	}
	canceled := false
	st.SilentFetching = true
	st.SilentFetchCancel = func() { canceled = true }

	a := &state.App{}
	v := newView(a, &Host{})
	tab := &state.PanelTab{Id: 11, Kind: state.PanelGit, Git: st}
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		v.buildGitPane(tab)
	}, 520, 480)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	joined := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(joined, "$HOME") {
		t.Fatalf("命中家目录风险仓时应显示风险提示横幅，实际文本：\n%s", joined)
	}
	if err := tester.Click("正在后台获取远端更新，点击停止"); err != nil {
		t.Fatalf("静默 fetch 进行中时刷新按钮应可点击取消：%v", err)
	}
	if !canceled || st.SilentFetching {
		t.Fatalf("点击停止应触发独立取消句柄并清零 SilentFetching：canceled=%v fetching=%v", canceled, st.SilentFetching)
	}
	assertCleanGitSignals(t, tester)
}

func TestGitPanelStagedUnstagedCommentIsolationAndPopoutOwnerSession(t *testing.T) {
	repo := t.TempDir()
	initTempGitRepo(t, repo)
	DiffCommentStore().Clear(repo)
	defer DiffCommentStore().Clear(repo)

	a := &state.App{CurrentID: "sess-current"}
	var sentSession, sentPrompt string
	var sentPopout bool
	h := &Host{
		PlumeEditorTheme: func(p theme.Palette, bg s.Color) *editor.Theme { return &editor.Theme{} },
		SendDiffCommentsToAgent: func(sessionID, prompt string, fromPopout bool) {
			sentSession, sentPrompt, sentPopout = sessionID, prompt, fromPopout
		},
	}

	st := &state.GitPanelState{
		Cwd: repo,
		Status: gitutil.Status{
			IsRepo: true,
			Root:   repo,
			Branch: "main",
			Changes: []gitutil.FileChange{
				{Path: "app.go", Index: 'M', WorkTree: 'M', Staged: true, Unstaged: true, StagedAdded: 1, UnstagedAdded: 1},
			},
		},
	}
	st.EnsureMaps()
	st.OpenStaged["app.go"] = true
	st.OpenUnstaged["app.go"] = true

	stagedKey := GitChangeDiffKey("app.go", true)
	unstagedKey := GitChangeDiffKey("app.go", false)
	stagedOld, stagedNew := "package app\nfunc stagedV1() {}\n", "package app\nfunc stagedV2() {}\n"
	unstagedOld, unstagedNew := "package app\nfunc stagedV2() {}\n", "package app\nfunc unstagedV3() {}\n"

	stagedDS, stagedFit := buildGitEditorDiff("app.go", gitutil.FileDiffDetail{OldText: stagedOld, NewText: stagedNew})
	unstagedDS, unstagedFit := buildGitEditorDiff("app.go", gitutil.FileDiffDetail{OldText: unstagedOld, NewText: unstagedNew})
	st.DiffCache[stagedKey] = &state.GitDiffEntry{OldText: stagedOld, NewText: stagedNew, DiffState: stagedDS, Fit: stagedFit}
	st.DiffCache[unstagedKey] = &state.GitDiffEntry{OldText: unstagedOld, NewText: unstagedNew, DiffState: unstagedDS, Fit: unstagedFit}

	// 同文件分别在 staged 与 unstaged 作用域写入评论
	stagedStoredPath := scopedDiffCommentPath(stagedKey, "app.go")
	unstagedStoredPath := scopedDiffCommentPath(unstagedKey, "app.go")
	DiffCommentStore().Add(repo, diffstream.DiffComment{
		Path:       stagedStoredPath,
		Side:       diffstream.CommentSideNew,
		StartLine:  2,
		EndLine:    2,
		AnchorKey:  diffstream.BuildRowKey(stagedStoredPath, diffstream.CommentSideNew, 2, "func stagedV2() {}"),
		AnchorText: "func stagedV2() {}",
		Excerpt:    []string{"+func stagedV2() {}"},
		Body:       "暂存区评论",
	})
	DiffCommentStore().Add(repo, diffstream.DiffComment{
		Path:       unstagedStoredPath,
		Side:       diffstream.CommentSideNew,
		StartLine:  2,
		EndLine:    2,
		AnchorKey:  diffstream.BuildRowKey(unstagedStoredPath, diffstream.CommentSideNew, 2, "func unstagedV3() {}"),
		AnchorText: "func unstagedV3() {}",
		Excerpt:    []string{"+func unstagedV3() {}"},
		Body:       "未暂存区评论",
	})

	// 1. 仅刷新 staged Diff 时重定位 staged 评论，绝不得误把 unstaged 评论标 Stale=true
	DiffCommentStore().ReconcileFile(repo, stagedStoredPath, splitDiffTextLines(stagedOld), splitDiffTextLines(stagedNew))
	for _, cm := range DiffCommentStore().List(repo) {
		if cm.Stale {
			t.Fatalf("刷新 staged 不应将任何有效评论误标 Stale：%+v", cm)
		}
	}
	// 仅刷新 unstaged Diff 时也不得误把 staged 评论标 Stale=true
	DiffCommentStore().ReconcileFile(repo, unstagedStoredPath, splitDiffTextLines(unstagedOld), splitDiffTextLines(unstagedNew))
	for _, cm := range DiffCommentStore().List(repo) {
		if cm.Stale {
			t.Fatalf("刷新 unstaged 不应将任何有效评论误标 Stale：%+v", cm)
		}
	}

	// 2. 渲染验证 staged / unstaged 各自仅显示本作用域的 1 条 Annotation（绝不串行）
	v := newView(a, h)
	tab := &state.PanelTab{Id: 19, Kind: state.PanelGit, Git: st}
	a.Panels.PanelWindows = []*state.PanelPopoutWindow{{Id: 1, OwnerSessionID: "sess-popout-owner", Tab: tab}}
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		v.buildGitPane(tab)
	}, 640, 720)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	if len(stagedDS.Annotations) != 1 || len(unstagedDS.Annotations) != 1 {
		t.Fatalf("同文件暂存/未暂存评论必须隔离：staged=%d unstaged=%d", len(stagedDS.Annotations), len(unstagedDS.Annotations))
	}

	// 3. 发送给 Agent：优先传弹出窗 OwnerSessionID，且 Prompt 中输出干净路径（不含内部作用域前缀）
	if err := tester.Click("发给 Agent"); err != nil {
		t.Fatalf("点击发给 Agent 失败：%v", err)
	}
	if sentSession != "sess-popout-owner" || !sentPopout {
		t.Fatalf("弹出 Git 面板发送评论必须路由到 OwnerSessionID，got sid=%q popout=%v", sentSession, sentPopout)
	}
	if strings.Contains(sentPrompt, diffCommentScopeStaged) || strings.Contains(sentPrompt, diffCommentScopeUnstaged) {
		t.Fatalf("发给 Agent 的 Prompt 必须输出干净路径，不得含内部前缀：%q", sentPrompt)
	}
	if !strings.Contains(sentPrompt, "`app.go:2`") || !strings.Contains(sentPrompt, "暂存区评论") || !strings.Contains(sentPrompt, "未暂存区评论") {
		t.Fatalf("发给 Agent 的 Prompt 缺少干净路径或评论内容：%q", sentPrompt)
	}
	assertCleanGitSignals(t, tester)
}
