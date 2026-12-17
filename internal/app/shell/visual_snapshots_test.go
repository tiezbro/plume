// visual_snapshots_test.go 提供按需无头 8 屏核心界面真渲染快照生成（make snapshots），
// 常规 go test 零开销跳过；触发时在 build/visual-snapshots/ 生成单场景图与 2×4 总览拼图 overview.png。
package shell

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	panelfiles "plume/internal/app/panel/files"
	panelframe "plume/internal/app/panel/frame"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state"
	"plume/internal/core/session"
)

type visualSnapshotShot struct {
	name  string
	title string
	img   *image.RGBA
}

// TestGenerateVisualSnapshots 仅在设置 PLUME_WRITE_SNAPSHOTS 时运行，5 秒内输出 8 屏高危界面真渲染图与总览拼图。
func TestGenerateVisualSnapshots(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("PLUME_WRITE_SNAPSHOTS"))
	if outDir == "" {
		t.Skip("仅在执行 make snapshots（设置 PLUME_WRITE_SNAPSHOTS）时生成视觉快照")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("创建视觉快照目录失败：%v", err)
	}

	shots := []visualSnapshotShot{
		{name: "01_light_welcome", title: "浅色主界面与欢迎页", img: renderSnapshotLightWelcome(t)},
		{name: "02_dark_terminal", title: "深色主界面与暗黑终端", img: renderSnapshotDarkTerminal(t)},
		{name: "03_sidebar_hover", title: "侧栏长标题悬停三按钮", img: renderSnapshotSidebarHover(t)},
		{name: "04_settings_toast", title: "设置弹窗叠层与顶层 Toast", img: renderSnapshotSettingsToast(t)},
		{name: "05_compact_drawer", title: "窄屏侧栏抽屉展开", img: renderSnapshotCompactDrawer(t)},
		{name: "06_files_panel", title: "文件树展开与选中态", img: renderSnapshotFilesPanel(t)},
		{name: "07_chat_markdown", title: "对话 Markdown 代码/表格/文件签", img: renderSnapshotChatMarkdown(t)},
		{name: "08_settings_archived", title: "深色设置-已归档项目分组", img: renderSnapshotSettingsArchived(t)},
	}

	var indexLines []string
	for i, shot := range shots {
		if shot.img == nil {
			t.Fatalf("场景 %s 渲染图像为空", shot.name)
		}
		dst := filepath.Join(outDir, shot.name+".png")
		if err := writeSnapshotPNG(dst, shot.img); err != nil {
			t.Fatalf("写出 %s 失败：%v", dst, err)
		}
		indexLines = append(indexLines, fmt.Sprintf("%d. %s.png — %s (%dx%d)", i+1, shot.name, shot.title, shot.img.Bounds().Dx(), shot.img.Bounds().Dy()))
	}

	overview := composeSnapshotOverview(shots, 2, 620, 380, 6)
	overviewPath := filepath.Join(outDir, "overview.png")
	if err := writeSnapshotPNG(overviewPath, overview); err != nil {
		t.Fatalf("写出总览拼图失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "index.txt"), []byte(strings.Join(indexLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("写出索引文件失败：%v", err)
	}
	t.Logf("已生成 %d 屏真渲染快照与总览拼图：%s", len(shots), overviewPath)
}

func TestVisualSnapshotOverviewComposite(t *testing.T) {
	a := image.NewRGBA(image.Rect(0, 0, 80, 40))
	draw.Draw(a, a.Bounds(), &image.Uniform{C: color.RGBA{R: 240, G: 240, B: 240, A: 255}}, image.Point{}, draw.Src)
	b := image.NewRGBA(image.Rect(0, 0, 80, 40))
	draw.Draw(b, b.Bounds(), &image.Uniform{C: color.RGBA{R: 25, G: 25, B: 25, A: 255}}, image.Point{}, draw.Src)

	out := composeSnapshotOverview([]visualSnapshotShot{
		{name: "light", img: a},
		{name: "dark", img: b},
	}, 2, 40, 20, 4)

	if out.Bounds().Dx() != 4*3+40*2 || out.Bounds().Dy() != 4*2+20 {
		t.Fatalf("拼图尺寸异常：got=%v", out.Bounds())
	}
	leftPx := out.RGBAAt(10, 10)
	rightPx := out.RGBAAt(4+40+4+10, 10)
	if leftPx.R < 200 || rightPx.R > 40 {
		t.Fatalf("左右格采样亮度不符预期：left=%+v right=%+v", leftPx, rightPx)
	}
}

func renderSnapshotLightWelcome(t *testing.T) *image.RGBA {
	t.Helper()
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.SetDark(false)
	h.settle()
	return h.tester.Image()
}

func renderSnapshotDarkTerminal(t *testing.T) *image.RGBA {
	t.Helper()
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.Theme = string(mygo.ThemeDark)
	h.tester.SetDark(true)
	h.app.SidebarOpen = true
	h.setPanelOpen(true)
	h.app.Signals.Notify()
	_, _ = panelframe.NewTerminalTab(&h.app.App, &h.app.panels.frame)
	for range 25 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	return h.tester.Image()
}

func renderSnapshotSidebarHover(t *testing.T) *image.RGBA {
	t.Helper()
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.Theme = string(mygo.ThemeDark)
	h.tester.SetDark(true)
	now := time.Now().UnixMilli()
	s := session.Summary{
		ID:           "snap-hover",
		Title:        "项目架构梳理：入口、核心模块与渲染链路超长标题检查",
		MessageCount: 4,
		UpdatedAt:    now,
	}
	h.app.Sessions = []session.Summary{s}
	h.app.CurrentID = ""
	h.app.Signals.Notify()
	h.settle()
	if r, ok := h.tester.Find(s.Title); ok {
		h.tester.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
		h.tester.Frame()
		h.tester.Advance(160 * time.Millisecond)
		h.tester.Frame()
	}
	return h.tester.Image()
}

func renderSnapshotSettingsToast(t *testing.T) *image.RGBA {
	t.Helper()
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.Theme = string(mygo.ThemeDark)
	h.tester.SetDark(true)
	h.app.Settings.SettingsOpen = true
	h.app.Signals.Notify()
	h.settle()
	h.app.PushToast(ui.Toast{
		Title:       "保存设置成功",
		Description: "文本操作按钮清晰可见，点击不误关底层弹窗",
		Type:        "warning",
		Action:      "知道了",
		OnAction:    func() {},
	})
	h.tester.Frame()
	h.tester.Advance(260 * time.Millisecond)
	h.tester.Frame()
	return h.tester.Image()
}

func renderSnapshotCompactDrawer(t *testing.T) *image.RGBA {
	t.Helper()
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.tester.Resize(680, 720)
	h.app.SidebarOpen = true
	now := time.Now().UnixMilli()
	h.app.Sessions = []session.Summary{
		{ID: "snap-narrow-1", Title: "窄屏抽屉会话示例", MessageCount: 2, UpdatedAt: now},
	}
	h.app.Signals.Notify()
	h.settle()
	return h.tester.Image()
}

func renderSnapshotFilesPanel(t *testing.T) *image.RGBA {
	t.Helper()
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "internal", "vault"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "README.md"), []byte("# Plume\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "internal", "vault", "vault.go"), []byte("package vault\n"), 0o644)
	proj := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "plume-demo", []string{dir})
	s, err := h.store.CreateInProject(context.Background(), proj.ID, dir)
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = []session.Summary{{ID: s.ID, Title: "文件树示例", ProjectID: proj.ID, CWD: dir, MessageCount: 1, UpdatedAt: time.Now().UnixMilli()}}
	h.app.sessions.OpenSession(s.ID)
	panelfiles.OpenFilesPanel(&h.app.App, &h.app.panels.files)
	h.tester.Frame()
	h.applyUntil("文件树根目录加载完成", func() bool {
		tab, ok := h.activePanelTab()
		if !ok || tab.Kind != string(state.PanelFiles) {
			return false
		}
		h.tester.Frame()
		return h.tester.HasText("README.md")
	})
	h.settle()
	return h.tester.Image()
}

func renderSnapshotChatMarkdown(t *testing.T) *image.RGBA {
	t.Helper()
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644)
	s, err := h.store.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	mdReply := "## 回归核验摘要\n\n已修复 `main.go` 渲染异常。\n\n> 引用块核验：Markdown 标题、表格、代码块与引用层级完整清晰。\n\n| 模块 | 状态 |\n| :--- | :--- |\n| 暗黑终端 | 通过 |\n| 侧栏悬停 | 通过 |\n\n```go\nfunc verify() bool { return true }\n```\n"
	now := time.Now()
	view := &state.SessionView{
		Id:      s.ID,
		ViewKey: s.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Mine: true, Seq: 0, Text: "帮我检查 main.go 渲染状态", CreatedAt: now.Add(-time.Minute)},
			{Id: 2, Mine: false, Seq: 1, Done: true, Text: mdReply, CreatedAt: now},
		},
	}
	h.app.Views[s.ID] = view
	h.app.Sessions = []session.Summary{{ID: s.ID, Title: "Markdown 渲染检查", CWD: dir, MessageCount: 2, UpdatedAt: time.Now().UnixMilli()}}
	h.app.CurrentID = s.ID
	h.app.Signals.Notify()
	h.settle()
	return h.tester.Image()
}

func renderSnapshotSettingsArchived(t *testing.T) *image.RGBA {
	t.Helper()
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.Theme = string(mygo.ThemeDark)
	h.tester.SetDark(true)
	dir := t.TempDir()
	proj := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "Plume", []string{dir})
	now := time.Now().UnixMilli()
	h.app.Sessions = []session.Summary{
		{ID: "snap-arch-1", Title: "已归档会话一", ProjectID: proj.ID, CWD: dir, MessageCount: 6, Archived: true, UpdatedAt: now - 3600_000},
		{ID: "snap-arch-2", Title: "已归档会话二", ProjectID: proj.ID, CWD: dir, MessageCount: 3, Archived: true, UpdatedAt: now - 7200_000},
	}
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecArchived
	h.app.Settings.ArchivedExpandedGroups = map[string]bool{proj.ID: true}
	h.app.Signals.Notify()
	h.settle()
	return h.tester.Image()
}

func writeSnapshotPNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	encErr := png.Encode(f, img)
	closeErr := f.Close()
	if encErr != nil {
		return encErr
	}
	return closeErr
}

func composeSnapshotOverview(shots []visualSnapshotShot, cols, cellW, cellH, gap int) *image.RGBA {
	if cols <= 0 {
		cols = 2
	}
	rows := (len(shots) + cols - 1) / cols
	totalW := gap*(cols+1) + cellW*cols
	totalH := gap*(rows+1) + cellH*rows
	canvas := image.NewRGBA(image.Rect(0, 0, totalW, totalH))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: color.RGBA{R: 38, G: 38, B: 42, A: 255}}, image.Point{}, draw.Src)

	for i, shot := range shots {
		if shot.img == nil {
			continue
		}
		col := i % cols
		row := i / cols
		ox := gap + col*(cellW+gap)
		oy := gap + row*(cellH+gap)
		scaleBlitNearest(canvas, image.Rect(ox, oy, ox+cellW, oy+cellH), shot.img)
	}
	return canvas
}

func scaleBlitNearest(dst *image.RGBA, dstRect image.Rectangle, src *image.RGBA) {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dw, dh := dstRect.Dx(), dstRect.Dy()
	if sw <= 0 || sh <= 0 || dw <= 0 || dh <= 0 {
		return
	}
	for y := 0; y < dh; y++ {
		sy := sb.Min.Y + y*sh/dh
		for x := 0; x < dw; x++ {
			sx := sb.Min.X + x*sw/dw
			dst.SetRGBA(dstRect.Min.X+x, dstRect.Min.Y+y, src.RGBAAt(sx, sy))
		}
	}
}
