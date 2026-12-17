package shell

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chatcomposer "plume/internal/app/chat/composer"
	setdialog "plume/internal/app/settings/dialog"
	sidebarproj "plume/internal/app/sidebar/projects"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

func countNonBackgroundPixels(img *image.RGBA, rect ui.Rect, bg s.Color) int {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	x0 := max(b.Min.X, int(rect.X))
	y0 := max(b.Min.Y, int(rect.Y))
	x1 := min(b.Max.X, int(rect.X+rect.W))
	y1 := min(b.Max.Y, int(rect.Y+rect.H))
	count := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			dr := int(c.R) - int(bg.R)
			dg := int(c.G) - int(bg.G)
			db := int(c.B) - int(bg.B)
			if dr < 0 {
				dr = -dr
			}
			if dg < 0 {
				dg = -dg
			}
			if db < 0 {
				db = -db
			}
			if dr+dg+db >= 12 {
				count++
			}
		}
	}
	return count
}

func TestComposerInlineAttachmentChipsSyncUndoAndStrip(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	workDir := t.TempDir()
	codePath := filepath.Join(workDir, "alpha.go")
	if err := os.WriteFile(codePath, []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(workDir, "docs")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(workDir, "bundle.zip")
	if err := os.WriteFile(zipPath, []byte{'P', 'K', 0x03, 0x04, 0x00, 0x01}, 0o600); err != nil {
		t.Fatal(err)
	}
	sidebarproj.AddProjectPath(&h.app.App, &h.app.sidebar.projects, workDir)
	chatcomposer.EnsureWorkspaceFilesLoaded(&h.app.App, &h.app.chat.composer)
	h.applyUntil("加载工作区文件索引", func() bool { return !h.app.Composer.Ac.FileCacheLoading && len(h.app.Composer.Ac.Files) > 0 })
	h.settle()

	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("聚焦主输入框失败：%v", err)
	}
	h.tester.Frame()

	// 1. 粘贴 2 张图片 + 拖入代码文件、目录与二进制 zip。
	pngBytes := makeTinyPNG(t)
	h.app.Host.ReadClipboardImage = func() []byte { return pngBytes }
	typeComposerRunes(h.tester, "请对比")
	h.tester.Frame()
	if !h.app.sessions.TryPasteClipboardImage() || !h.app.sessions.TryPasteClipboardImage() {
		t.Fatal("粘贴 2 张图片均应成功")
	}
	h.app.sessions.AttachFilePaths([]string{codePath, subDir, zipPath})
	h.settle()

	if len(h.app.Composer.Attachments) != 5 {
		t.Fatalf("应挂载 5 份附件，实际 %d", len(h.app.Composer.Attachments))
	}
	wantMD := "请对比 【图片 1】【图片 2】【alpha.go】【docs】【bundle.zip】"
	if h.app.Composer.Input != wantMD {
		t.Fatalf("正文占位符不符:\ngot:  %q\nwant: %q", h.app.Composer.Input, wantMD)
	}
	if ids := h.app.Composer.ComposerField.PresentChipIDs(); len(ids) != 5 {
		t.Fatalf("文档中应有 5 枚原子芯片，实际 %v", ids)
	}
	if !h.app.Composer.Attachments[3].IsFolder || !h.app.Composer.Attachments[4].Bodiless {
		t.Fatalf("目录与 zip 标记异常：folder=%+v zip=%+v", h.app.Composer.Attachments[3], h.app.Composer.Attachments[4])
	}

	// 2. 顶部附件条应仅渲染 2 张图片缩略图，不渲染文件横签（alpha.go/docs/bundle.zip 只在正文芯片中）。
	m := locales.In("zh-Hans")
	imgTileCount := 0
	for _, att := range h.app.Composer.Attachments {
		if att.IsImage {
			if _, ok := h.tester.Find(m.ChatPreviewImageLabel(att.Name)); ok {
				imgTileCount++
			}
		} else {
			if _, ok := h.tester.Find(att.Name); ok {
				t.Fatalf("顶部附件条不应出现非图片文件控件：%q", att.Name)
			}
		}
	}
	if imgTileCount != 2 {
		t.Fatalf("顶部条应存在 2 个图片缩略图入口，实际 %d", imgTileCount)
	}

	// 3. 紧贴末枚芯片后直接敲 @al（中间无空格）应能正常触发自动补全。
	typeComposerRunes(h.tester, "@al")
	h.tester.Frame()
	if !h.app.Composer.Ac.Open || !h.tester.HasText("alpha.go") {
		t.Fatalf("紧贴内联芯片后输入 @al 应弹出补全菜单：open=%v", h.app.Composer.Ac.Open)
	}
	// 清掉刚打的 @al。
	for range 3 {
		h.tester.Key(0, ui.KeyBackspace)
	}
	h.tester.Frame()

	// 4. 在正文按 1 次 Backspace 整枚删掉【bundle.zip】，验证附件同步卸载；按 Cmd+Z 从暂存池恢复！
	h.tester.Key(0, ui.KeyBackspace)
	h.settle()
	if len(h.app.Composer.Attachments) != 4 || strings.Contains(h.app.Composer.Input, "bundle.zip") {
		t.Fatalf("单次退格应同步卸载 bundle.zip：atts=%d input=%q", len(h.app.Composer.Attachments), h.app.Composer.Input)
	}
	h.tester.Key(ui.Cmd, ui.KeyZ)
	h.settle()
	if len(h.app.Composer.Attachments) != 5 || !strings.Contains(h.app.Composer.Input, "【bundle.zip】") {
		t.Fatalf("Cmd+Z 应从暂存池捞回 bundle.zip：atts=%d input=%q", len(h.app.Composer.Attachments), h.app.Composer.Input)
	}

	// 5. 在正文删除【图片 1】（先选中它所在的 1 rune），验证【图片 2】自动重编为【图片 1】；再按 Cmd+Z 恢复两张图与编号！
	// "请对比 " 为 4 rune，故 index 4 恰好是【图片 1】对应的 U+FFFC。
	h.app.Composer.ComposerField.EnsureDoc().SetSelection(4, 5)
	h.tester.Frame()
	h.tester.Key(0, ui.KeyBackspace)
	h.settle()
	if len(h.app.Composer.Attachments) != 4 {
		t.Fatalf("删掉图片 1 后应剩 4 份附件，实际 %d", len(h.app.Composer.Attachments))
	}
	if h.app.Composer.Attachments[0].Label != "图片 1" || !strings.Contains(h.app.Composer.Input, "【图片 1】") || strings.Contains(h.app.Composer.Input, "【图片 2】") {
		t.Fatalf("删掉图片 1 后原图片 2 应自动重编为图片 1：atts[0]=%+v input=%q", h.app.Composer.Attachments[0], h.app.Composer.Input)
	}
	h.tester.Key(ui.Cmd, ui.KeyZ)
	h.settle()
	if len(h.app.Composer.Attachments) != 5 || !strings.Contains(h.app.Composer.Input, "【图片 1】【图片 2】") {
		t.Fatalf("Cmd+Z 应恢复图片 1 并将原图重新编为图片 2：atts=%d input=%q", len(h.app.Composer.Attachments), h.app.Composer.Input)
	}

	// 6. 左键单击正文中的图片芯片进入看图器，单击工作区文件芯片进入预览面板。
	img1ID := h.app.Composer.Attachments[0].Id
	img1Rect := h.app.Composer.ComposerField.ChipRect(img1ID)
	if img1Rect.W <= 0 || img1Rect.H <= 0 {
		t.Fatalf("图片 1 芯片未记录有效绘制矩形：%+v", img1Rect)
	}
	h.tester.ClickAt(ui.Point{X: img1Rect.X + img1Rect.W/2, Y: img1Rect.Y + img1Rect.H/2})
	h.settle()
	if h.app.MainWindow().Lightbox.Active == nil {
		t.Fatal("左键单击图片芯片应打开全屏看图器")
	}
	h.app.MainWindow().Lightbox.Active = nil
	h.notifyAll()
	h.settle()

	fileID := h.app.Composer.Attachments[2].Id
	fileRect := h.app.Composer.ComposerField.ChipRect(fileID)
	if fileRect.W <= 0 {
		t.Fatalf("alpha.go 芯片未记录有效绘制矩形：%+v", fileRect)
	}
	h.tester.ClickAt(ui.Point{X: fileRect.X + fileRect.W/2, Y: fileRect.Y + fileRect.H/2})
	h.settle()
	if !h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("左键单击工作区内文件芯片应打开右侧文件预览面板")
	}
	h.setPanelOpen(false)
	h.notifyAll()
	h.settle()

	// 7. 右键点击图片 1 芯片弹出专属附件菜单，点击「移除」同步删除芯片并重编号；再按 Cmd+Z 撤回。
	img1Rect = h.app.Composer.ComposerField.ChipRect(img1ID)
	h.tester.RightClickAt(ui.Point{X: img1Rect.X + img1Rect.W/2, Y: img1Rect.Y + img1Rect.H/2})
	h.tester.Frame()
	menuItems := h.tester.Menu()
	if !strings.Contains(strings.Join(menuItems, "|"), m.ChatAttachmentMenuPreview()) ||
		!strings.Contains(strings.Join(menuItems, "|"), m.CommonRemove()) {
		t.Fatalf("右键图片芯片菜单项不符：got=%v", menuItems)
	}
	if err := h.tester.ChooseMenuItem(m.CommonRemove()); err != nil {
		t.Fatalf("选择右键菜单移除失败：%v", err)
	}
	h.settle()
	if len(h.app.Composer.Attachments) != 4 || strings.Contains(h.app.Composer.Input, "【图片 2】") || !strings.Contains(h.app.Composer.Input, "【图片 1】") {
		t.Fatalf("右键移除后应同步删芯片并重编号：atts=%d input=%q", len(h.app.Composer.Attachments), h.app.Composer.Input)
	}
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("重新聚焦输入框失败：%v", err)
	}
	h.tester.Frame()
	h.tester.Key(ui.Cmd, ui.KeyZ)
	h.settle()
	if len(h.app.Composer.Attachments) != 5 || !strings.Contains(h.app.Composer.Input, "【图片 1】【图片 2】") {
		t.Fatalf("右键移除后按 Cmd+Z 应能撤回恢复：atts=%d input=%q", len(h.app.Composer.Attachments), h.app.Composer.Input)
	}

	// 8. 点顶部第 1 张缩略图右上角移除叉 ×：验证正文对应芯片同步移除且【图片 2】重编为【图片 1】。
	rmLabel := m.ChatRemoveAttachmentLabel(h.app.Composer.Attachments[0].Name)
	if err := h.tester.Click(rmLabel); err != nil {
		t.Fatalf("点击顶部图片移除按钮失败：%v", err)
	}
	h.settle()
	if len(h.app.Composer.Attachments) != 4 || strings.Contains(h.app.Composer.Input, "【图片 2】") || !strings.Contains(h.app.Composer.Input, "【图片 1】") {
		t.Fatalf("顶部点 × 后应同步删正文芯片并重编号：atts=%d input=%q", len(h.app.Composer.Attachments), h.app.Composer.Input)
	}

	// 9. 切换界面语言到英文，验证【图片 1】自动改写为【Image 1】且具名文件保持原名。
	h.tester.SetLocale("en")
	h.settle()
	if !strings.Contains(h.app.Composer.Input, "【Image 1】") || !strings.Contains(h.app.Composer.Input, "【alpha.go】") {
		t.Fatalf("切换英文后自动编号标记应同步改写，具名文件不变：%q", h.app.Composer.Input)
	}
	h.tester.SetLocale("zh-Hans")
	h.settle()
	if !strings.Contains(h.app.Composer.Input, "【图片 1】") {
		t.Fatalf("切回中文后标记应同步恢复为【图片 1】：%q", h.app.Composer.Input)
	}

	// 10. 明暗双主题真渲染校验：输入框包含芯片时渲染像素显著区别于纯底色。
	accent := setdialog.AccentPresets[0].Color
	for _, dark := range []bool{false, true} {
		if dark {
			h.app.Prefs.Theme = string(mygo.ThemeDark)
		} else {
			h.app.Prefs.Theme = string(mygo.ThemeLight)
		}
		h.tester.SetDark(dark)
		h.notifyAll()
		h.settle()
		inputRect, ok := h.tester.Find("消息")
		if !ok {
			t.Fatalf("dark=%v 未找到主输入框", dark)
		}
		pal := kit.PlumePalette(dark, accent, h.app.Prefs.ContrastValueFor(dark))
		snap := h.tester.Image()
		if px := countNonBackgroundPixels(snap, inputRect, pal.Float); px < 120 {
			t.Fatalf("dark=%v 含芯片输入框渲染像素过少：px=%d", dark, px)
		}
	}
}

func TestComposerAttachmentBatchLimitAndExternalDraftPreservesUnplaced(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.settle()

	dir := t.TempDir()
	var paths []string
	for i := range 10 {
		p := filepath.Join(dir, fmt.Sprintf("f%d.txt", i))
		if err := os.WriteFile(p, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	h.app.sessions.AttachFilePaths(paths)
	h.settle()

	if len(h.app.Composer.Attachments) != kit.MaxAttachmentBatchCount {
		t.Fatalf("单次批量附加应上限截断为 %d，实际 %d", kit.MaxAttachmentBatchCount, len(h.app.Composer.Attachments))
	}

	// 外部直接覆盖 Input（不含占位符）后继续在输入框内打字，unplaced 附件不得被误删。
	h.app.Composer.Input = "外部写入草稿"
	h.notifyAll()
	h.settle()
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("聚焦输入框失败：%v", err)
	}
	h.tester.Frame()
	typeComposerRunes(h.tester, "追加")
	h.settle()
	if len(h.app.Composer.Attachments) != kit.MaxAttachmentBatchCount {
		t.Fatalf("外部覆写后继续打字不得误卸 unplaced 附件：got=%d want=%d", len(h.app.Composer.Attachments), kit.MaxAttachmentBatchCount)
	}
}
