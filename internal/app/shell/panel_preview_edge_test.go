// panel_preview_edge_test.go 补充预览面板边界缺陷回归测试：
// 视口突变收敛无重绘死循环、大文件切尾段清跳行高亮、下拉树搜索防抖中断重开恢复及 Markdown 渲染态热刷新。
package shell

import (
	"fmt"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	panelframe "plume/internal/app/panel/frame"
	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func parsePreviewZoomPct(texts []string) (int, bool) {
	for _, txt := range texts {
		s := strings.TrimSpace(txt)
		if !strings.HasSuffix(s, "%") {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimSuffix(s, "%")); err == nil && n > 0 && n <= 2000 {
			return n, true
		}
	}
	return 0, false
}

func TestPreviewImageResizeConvergesWithoutRepaintLoop(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.app.Prefs.PanelWidth = 520
	h.app.Prefs.ReduceMotion = "on"
	h.tester.Resize(1200, 760)

	root := t.TempDir()
	bannerPath := filepath.Join(root, "resize.png")
	writeCenterBoxTransparentPNG(t, bannerPath, 1600, 900)

	h.app.Projects = []project.Project{{ID: "p-rsz", Name: "demo", Path: root}}
	h.app.Sessions = []session.Summary{{ID: "s-rsz", ProjectID: "p-rsz", CWD: root, Title: "rsz-test"}}
	h.app.CurrentID = "s-rsz"
	h.notifyAll()

	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, bannerPath)
	h.applyUntil("大图加载完成", func() bool {
		h.tester.Frame()
		return h.tester.HasText("1600 × 900")
	})
	// 推进至完全静止，验证初始态零多余重绘请求。
	for range 12 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	if h.tester.FrameRequested() {
		t.Fatal("图片预览静止后不应持续请求 FramePending")
	}

	origW := h.panelRect().W
	origPct, ok := parsePreviewZoomPct(h.tester.Texts())
	if !ok {
		t.Fatalf("未找到初始图片缩放百分比，texts=%q", h.tester.Texts())
	}

	// 1. 一键全屏放大面板（窗口宽度不变），验证 Services.Invalidate 驱动 1 帧后底栏百分比与面板宽度同步收敛且停止重绘。
	panelframe.SetPanelMaximized(&h.app.App, &h.app.panels.frame, true)
	for range 6 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	if maxW := h.panelRect().W; maxW <= origW+100 {
		t.Fatalf("面板全屏后宽度应显著增大：orig=%.1f got=%.1f", origW, maxW)
	}
	maxPct, ok := parsePreviewZoomPct(h.tester.Texts())
	if !ok || maxPct <= origPct+5 {
		t.Fatalf("面板全屏后适应缩放百分比应同步增大：orig=%d%% got=%d%% texts=%q", origPct, maxPct, h.tester.Texts())
	}
	if h.tester.FrameRequested() {
		t.Fatal("面板全屏收敛后 FramePending 必须为 false，严禁触发永久重绘死循环")
	}

	// 2. 仅改变窗口高度（宽度不变），同样应同步收敛且无空转重绘。
	origH := h.panelRect().H
	h.tester.Resize(1200, 440)
	for range 6 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	if curH := h.panelRect().H; curH >= origH-150 {
		t.Fatalf("窗口变矮后面板高度应显著缩小：orig=%.1f got=%.1f", origH, curH)
	}
	shortPct, ok := parsePreviewZoomPct(h.tester.Texts())
	if !ok || shortPct >= maxPct-5 {
		t.Fatalf("窗口变矮后适应缩放百分比应显著减小：before=%d%% got=%d%% texts=%q", maxPct, shortPct, h.tester.Texts())
	}
	if h.tester.FrameRequested() {
		t.Fatal("窗口改高收敛后 FramePending 必须为 false")
	}
}

func TestPreviewRevealHighlightClearsOnTailSlice(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.app.Prefs.PanelWidth = 560
	h.tester.Resize(1200, 760)

	root := t.TempDir()
	bigPath := filepath.Join(root, "huge.log")
	line := strings.Repeat("a", 127) + "\n"
	count := (panelpreview.MaxPreviewFileBytes / len(line)) + 2048
	var b strings.Builder
	b.Grow(count * len(line))
	for range count {
		b.WriteString(line)
	}
	if err := os.WriteFile(bigPath, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	h.app.Projects = []project.Project{{ID: "p-big", Name: "demo", Path: root}}
	h.app.Sessions = []session.Summary{{ID: "s-big", ProjectID: "p-big", CWD: root, Title: "big-test"}}
	h.app.CurrentID = "s-big"
	h.notifyAll()

	// 跳行打开 >4 MiB 大文件（进入 SliceHead），先确认第 12 行被高亮。
	m := locales.In("zh-Hans")
	panelpreview.OpenFilePreviewAtLine(&h.app.App, &h.app.panels.preview, bigPath, 12)
	h.applyUntil("大文件首段加载完", func() bool {
		tab, ok := h.activePanelTab()
		if !ok {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeCode && snap.TextTruncated && snap.HasEditor
	})
	// 推进面板滑入动画落位（累计 ~400ms，远早于 1.4s 跳行高亮停留期结束），确认第 12 行被高亮。
	for range 25 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	bigTab, _ := h.activePanelTab()
	snapHead, ok := panelpreview.InspectTab(&h.app.panels.preview, bigTab.ID)
	if !ok || len(snapHead.LineHighlights) != 1 || snapHead.LineHighlights[0].First != 11 {
		t.Fatalf("首段预览应高亮第 12 行：got=%+v", snapHead.LineHighlights)
	}

	// 在 1.4s 停留期内点击「查看末尾」，切换至 SliceTail 后必须清空跳行高亮，不误亮尾段第 12 行。
	if err := h.tester.Click(m.PreviewLargeTextShowTail()); err != nil {
		t.Fatalf("点击查看末尾失败：%v", err)
	}
	h.applyUntil("大文件尾段加载完", func() bool {
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, bigTab.ID)
		return ok && snap.Mode == panelpreview.ModeCode && snap.TextSlice == panelpreview.SliceTail && snap.HasEditor
	})
	h.tester.Frame()
	snapTail, _ := panelpreview.InspectTab(&h.app.panels.preview, bigTab.ID)
	if snapTail.RevealLine != 0 || len(snapTail.LineHighlights) != 0 {
		t.Fatalf("切换至 SliceTail 后必须清零跳行高亮：revealLine=%d bg=%+v", snapTail.RevealLine, snapTail.LineHighlights)
	}
}

func TestPreviewHeaderTreeSearchAbortReopenRecovers(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.app.Prefs.PanelWidth = 520
	h.tester.Resize(1200, 760)

	root := t.TempDir()
	fileA := filepath.Join(root, "alpha.go")
	fileB := filepath.Join(root, "beta.go")
	if err := os.WriteFile(fileA, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("package b\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	h.app.Projects = []project.Project{{ID: "p-srch", Name: "demo", Path: root}}
	h.app.Sessions = []session.Summary{{ID: "s-srch", ProjectID: "p-srch", CWD: root, Title: "srch-test"}}
	h.app.CurrentID = "s-srch"
	h.notifyAll()

	m := locales.In("zh-Hans")
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, fileA)
	h.applyUntil("alpha.go 加载完", func() bool {
		tab, ok := h.activePanelTab()
		if !ok || filepath.Clean(h.panelTabTooltip(tab)) != filepath.Clean(fileA) {
			return false
		}
		h.tester.Frame()
		return !h.tester.HasText(m.PreviewLoading())
	})
	h.settle()
	tab, ok := h.activePanelTab()
	if !ok {
		t.Fatal("缺少激活预览标签")
	}

	if err := h.tester.Click(m.MenuProjectFiles()); err != nil {
		t.Fatalf("打开顶栏下拉树失败：%v", err)
	}
	h.applyUntil("下拉树根目录加载完", func() bool {
		h.tester.Frame()
		return panelpreview.HasOpenTreePopover(&h.app.panels.preview, tab.ID) && h.tester.HasText("beta.go")
	})
	h.settle()

	// 输入关键字进入 80ms 搜索防抖期（界面进入搜索态），在防抖完成前立刻关闭弹层。
	h.tester.Type("beta")
	h.tester.Frame()
	if !h.tester.HasText(m.FilesSearching()) {
		t.Fatalf("键入查询后应立即进入搜索防抖态，texts=%q", h.tester.Texts())
	}
	panelpreview.CloseTreePopovers(&h.app.panels.preview)
	h.app.Signals.Notify(kit.DomainPanel, kit.DomainOverlays)
	h.tester.Frame()
	if panelpreview.HasOpenTreePopover(&h.app.panels.preview, tab.ID) || h.tester.HasText(m.FilesSearching()) {
		t.Fatal("关闭弹层停止搜索后浮层与搜索态必须归零")
	}

	// 再次点开下拉文件树：应彻底清空旧查询、不卡在「搜索中...」，恢复正常目录树展示。
	if err := h.tester.Click(m.MenuProjectFiles()); err != nil {
		t.Fatalf("重新打开下拉树失败：%v", err)
	}
	h.applyUntil("下拉树重开目录刷新完", func() bool {
		h.tester.Frame()
		return panelpreview.HasOpenTreePopover(&h.app.panels.preview, tab.ID) && h.tester.HasText("alpha.go") && h.tester.HasText("beta.go")
	})
	h.settle()
	if h.tester.HasText(m.FilesSearching()) || !h.tester.HasText("alpha.go") || !h.tester.HasText("beta.go") {
		t.Fatalf("重开下拉树不应卡在搜索中并应展示完整目录树，texts=%q", h.tester.Texts())
	}
}

func TestPreviewMarkdownAutoRefreshAndNoSpuriousReload(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.app.Prefs.PanelWidth = 560
	h.tester.Resize(1200, 760)

	root := t.TempDir()
	mdPath := filepath.Join(root, "notes.md")
	var md strings.Builder
	md.WriteString("# Notes\n\n")
	for i := range 90 {
		fmt.Fprintf(&md, "Paragraph line %d for scroll preservation check.\n\n", i)
	}
	if err := os.WriteFile(mdPath, []byte(md.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	stillPath := filepath.Join(root, "unchanged.go")
	if err := os.WriteFile(stillPath, []byte("package still\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	h.app.Projects = []project.Project{{ID: "p-md", Name: "demo", Path: root}}
	h.app.Sessions = []session.Summary{{ID: "s-md", ProjectID: "p-md", CWD: root, Title: "md-test"}}
	h.app.CurrentID = "s-md"
	h.notifyAll()

	// 同时打开未改动对照文件与 Markdown 渲染态文件。
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, stillPath)
	h.applyUntil("unchanged.go 加载完", func() bool {
		tab, ok := h.activePanelTab()
		if !ok || filepath.Clean(h.panelTabTooltip(tab)) != filepath.Clean(stillPath) {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeCode
	})
	stillTab, _ := h.activePanelTab()
	stillSnapBefore, _ := panelpreview.InspectTab(&h.app.panels.preview, stillTab.ID)
	stillGen := stillSnapBefore.LoadGen

	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, mdPath)
	h.applyUntil("notes.md 渲染态加载完", func() bool {
		tab, ok := h.activePanelTab()
		if !ok || filepath.Clean(h.panelTabTooltip(tab)) != filepath.Clean(mdPath) {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeMarkdown && !snap.ShowSource
	})
	h.settle()
	mdTab, _ := h.activePanelTab()
	pr := h.panelRect()
	for range 8 {
		snap, _ := panelpreview.InspectTab(&h.app.panels.preview, mdTab.ID)
		if snap.ScrollY >= 140 {
			break
		}
		h.tester.Scroll(ui.Point{X: pr.X + pr.W*0.5, Y: pr.Y + pr.H*0.5}, 0, 140)
		h.tester.Frame()
	}
	h.settle()

	// 仅改写 Markdown 文件并推进 mtime，同时对两标签派发焦点自动刷新。
	updatedMD := md.String() + "\n## External Update\n"
	if err := os.WriteFile(mdPath, []byte(updatedMD), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(4 * time.Second)
	if err := os.Chtimes(mdPath, future, future); err != nil {
		t.Fatal(err)
	}
	h.app.onMainWindowFocused()
	h.applyUntil("Markdown 渲染态热刷新出新段落", func() bool {
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, mdTab.ID)
		return ok && snap.Mode == panelpreview.ModeMarkdown && !snap.ShowSource && strings.Contains(snap.Text, "External Update")
	})
	h.settle()
	mdSnapAfter, _ := panelpreview.InspectTab(&h.app.panels.preview, mdTab.ID)
	if mdSnapAfter.ScrollY < 100 {
		t.Fatalf("Markdown 渲染态热刷新应保留滚动位：scrollY=%v", mdSnapAfter.ScrollY)
	}
	stillSnapAfter, _ := panelpreview.InspectTab(&h.app.panels.preview, stillTab.ID)
	if stillSnapAfter.LoadGen != stillGen {
		t.Fatalf("同批次未改动对照文件不应触发误刷新：before=%d after=%d", stillGen, stillSnapAfter.LoadGen)
	}
}
