package shell

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	panelgit "plume/internal/app/panel/git"
	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

func initLocaleDiffRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "locale-diff@example.com")
	runGit("config", "user.name", "Locale Diff Tester")

	var oldLines, newLines []string
	oldLines = append(oldLines, "package demo // v1")
	newLines = append(newLines, "package demo // v2")
	for i := 2; i <= 35; i++ {
		line := fmt.Sprintf("const line%02d = %d", i, i)
		oldLines = append(oldLines, line)
		newLines = append(newLines, line)
	}
	oldLines = append(oldLines, "func Tail() int { return 1 }")
	newLines = append(newLines, "func Tail() int { return 2 }")

	target := filepath.Join(dir, "main.go")
	if err := os.WriteFile(target, []byte(strings.Join(oldLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "main.go")
	runGit("commit", "-m", "init")
	if err := os.WriteFile(target, []byte(strings.Join(newLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func assertMenuContains(t *testing.T, phase string, items []string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !slices.Contains(items, want) {
			t.Fatalf("%s 右键菜单缺少 %q，实际菜单=%v", phase, want, items)
		}
	}
}

// TestLocaleSwitchWithCodePreviewUpdatesContextMenuWithoutRemount 回归云舟 #19：
// 打开源码预览且同时存在已展开浮层时切换界面语言，整窗不得重载，且编辑器右键菜单文案须随语言原地更新。
func TestLocaleSwitchWithCodePreviewUpdatesContextMenuWithoutRemount(t *testing.T) {
	h := newT4Harness(t)
	codePath := filepath.Join(t.TempDir(), "sample.go")
	if err := os.WriteFile(codePath, []byte("package sample\n\nfunc Hello() string {\n\treturn \"ok\"\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, codePath)
	h.applyUntil("等待源码预览加载完成", func() bool {
		tab := h.app.ActivePanelTab()
		return tab != nil && tab.Kind == state.PanelPreview && tab.Preview != nil && tab.Preview.Path == codePath && tab.Preview.Text != ""
	})
	h.settle()

	tab := h.app.ActivePanelTab()
	if tab == nil || !tab.Handle.Valid() {
		t.Fatalf("源码预览编辑器句柄未绑定：tab=%v", tab)
	}
	editorRect := tab.Handle.Bounds()
	if editorRect.W <= 0 || editorRect.H <= 0 {
		t.Fatalf("源码预览编辑器未获得有效布局区域：%v", editorRect)
	}
	// 打开设置弹窗，确保语言切换时已展开浮层不会被整窗重载冲掉。
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecGeneral
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()

	rootBefore := h.viewRuns

	// 关闭设置以便直接右键命中右侧编辑器，先验证中文态菜单，再在弹窗打开状态下切语言。
	h.app.Settings.SettingsOpen = false
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()

	h.tester.RightClickAt(editorRect.Center())
	h.tester.Frame()
	assertMenuContains(t, "源码预览-中文", h.tester.Menu(), "复制", "全选")
	h.tester.CloseMenu()
	h.tester.Frame()

	h.app.Settings.SettingsOpen = true
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()

	h.tester.SetLocale("en")
	h.settle()
	if h.viewRuns != rootBefore || !h.app.Settings.SettingsOpen {
		t.Fatalf("打开源码预览切英文发生整窗重载或状态重置：viewRuns %d->%d settingsOpen=%v", rootBefore, h.viewRuns, h.app.Settings.SettingsOpen)
	}
	if !h.tester.HasText(locales.In("en").SettingsTitle()) {
		t.Fatalf("设置弹窗切英文后未原地更新文案")
	}

	h.app.Settings.SettingsOpen = false
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	if !tab.Handle.Valid() {
		t.Fatal("切英文后源码预览编辑器句柄失效")
	}
	h.tester.RightClickAt(tab.Handle.Bounds().Center())
	h.tester.Frame()
	assertMenuContains(t, "源码预览-英文", h.tester.Menu(), "Copy", "Select All")
	h.tester.CloseMenu()
	h.tester.Frame()

	h.tester.SetLocale("zh-Hans")
	h.settle()
	if h.viewRuns != rootBefore {
		t.Fatalf("打开源码预览切回中文发生整窗重载：viewRuns %d->%d", rootBefore, h.viewRuns)
	}
	h.tester.RightClickAt(tab.Handle.Bounds().Center())
	h.tester.Frame()
	assertMenuContains(t, "源码预览-回中文", h.tester.Menu(), "复制", "全选")
	h.tester.CloseMenu()
	h.tester.Frame()
}

// TestLocaleSwitchWithExpandedGitDiffAndGutterHoverWithoutRemount 回归云舟 #19：
// 在 Git 面板展开真实文件差异视图（含折叠未更改行分隔条，并悬停行号槽触发 GutterButton）后切换语言，
// 校验整窗零重载且差异视图操作文案随语言即时更新。
func TestLocaleSwitchWithExpandedGitDiffAndGutterHoverWithoutRemount(t *testing.T) {
	h := newT4Harness(t)
	repoDir := initLocaleDiffRepo(t)
	panelgit.OpenGitPanelFor(&h.app.App, &h.app.panels.git, repoDir)
	h.applyUntil("等待 Git 仓库状态加载", func() bool {
		tab := h.app.FindPanelTabByKind(state.PanelGit)
		return tab != nil && tab.Git != nil && tab.Git.Status.IsRepo && len(tab.Git.Status.Changes) == 1
	})
	h.settle()

	gitTab := h.app.FindPanelTabByKind(state.PanelGit)
	if err := h.tester.Click("main.go"); err != nil {
		t.Fatalf("展开 main.go 差异视图失败：%v", err)
	}
	h.applyUntil("等待 main.go DiffState 加载完成", func() bool {
		ent := gitTab.Git.DiffCache[panelgit.GitChangeDiffKey("main.go", false)]
		return ent != nil && !ent.Loading && ent.DiffState != nil
	})
	h.settle()

	findTextWith := func(sub string) string {
		for _, txt := range h.tester.Texts() {
			if strings.Contains(txt, sub) {
				return txt
			}
		}
		return ""
	}
	zhSep := findTextWith("行未修改")
	if zhSep == "" {
		t.Fatalf("中文态差异视图应显示未修改行分隔条，实际文本=%q", h.tester.Texts())
	}

	// 定位差异视图分隔条并悬停行号槽左侧触发 DefaultGutterButton 布局挂载。
	sepRect, ok := h.tester.Find(zhSep)
	if !ok {
		t.Fatalf("无法定位差异视图分隔条 %q 的屏幕区域", zhSep)
	}
	for _, dy := range []float32{-16, -32, sepRect.H + 12, sepRect.H + 28} {
		h.tester.MoveTo(ui.Point{X: sepRect.X + 8, Y: sepRect.Y + dy})
		h.tester.Frame()
	}

	rootBefore := h.viewRuns
	h.tester.SetLocale("en")
	h.settle()
	if h.viewRuns != rootBefore {
		t.Fatalf("展开差异视图并悬停行号槽后切英文触发整窗重载：viewRuns %d->%d", rootBefore, h.viewRuns)
	}
	if findTextWith("unmodified") == "" {
		t.Fatalf("切英文后差异视图分隔条文案未原地更新，实际文本=%q", h.tester.Texts())
	}

	h.tester.SetLocale("zh-Hans")
	h.settle()
	if h.viewRuns != rootBefore {
		t.Fatalf("展开差异视图切回中文触发整窗重载：viewRuns %d->%d", rootBefore, h.viewRuns)
	}
	if findTextWith("行未修改") == "" {
		t.Fatalf("切回中文后差异视图分隔条文案未恢复，实际文本=%q", h.tester.Texts())
	}
}
