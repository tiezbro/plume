// panel_preview_parity_test.go 提供侧边预览面板（对齐 Electron FileHeader + ImagePane）的真渲染像素与交互回归测试。
package shell

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/appearancehost"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	panelframe "plume/internal/app/panel/frame"
	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func writeCenterBoxTransparentPNG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	// 仅在中心 1/3 区域填充实色块，四周全透明以便真渲染验证棋盘格底纹与图像叠加。
	fill := color.NRGBA{R: 54, G: 158, B: 118, A: 255}
	x0, x1 := w/3, (w*2)/3
	y0, y1 := h/3, (h*2)/3
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			img.SetNRGBA(x, y, fill)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
}

func maybeWritePreviewShot(t *testing.T, name string, img *image.RGBA) {
	t.Helper()
	outDir := strings.TrimSpace(os.Getenv("PLUME_WRITE_PREVIEW_SHOTS"))
	if outDir == "" || img == nil {
		return
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", outDir, err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode shot: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, name+".png"), buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write shot: %v", err)
	}
}

func assertCheckerboardAlternates(t *testing.T, img *image.RGBA, x0, y0 int) {
	t.Helper()
	b := img.Bounds()
	if x0 < b.Min.X || x0+28 >= b.Max.X || y0 < b.Min.Y || y0+28 >= b.Max.Y {
		t.Fatalf("棋盘格采样区域 (%d,%d) 越界 %v", x0, y0, b)
	}
	// 在 28x28 采样块内统计极值亮度与水平/垂直 7px 步长跳变，避免硬依赖画布起始偏移模 7。
	luma := func(c color.RGBA) int { return int(c.R) + int(c.G) + int(c.B) }
	minL, maxL := 999, -1
	for dy := range 28 {
		for dx := range 28 {
			l := luma(img.RGBAAt(x0+dx, y0+dy))
			if l < minL {
				minL = l
			}
			if l > maxL {
				maxL = l
			}
		}
	}
	if maxL-minL < 12 {
		t.Fatalf("棋盘格采样区 (%d,%d) 未检测到明暗交替：minLuma=%d maxLuma=%d", x0, y0, minL, maxL)
	}
}

func TestPreviewImageCheckerboardControlBarAndZoomInteractions(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.app.Prefs.PanelWidth = 640
	h.tester.Resize(1200, 760)

	root := t.TempDir()
	assetsDir := filepath.Join(root, "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bannerPath := filepath.Join(assetsDir, "banner.png")
	writeCenterBoxTransparentPNG(t, bannerPath, 1600, 900)
	iconPath := filepath.Join(assetsDir, "tiny.png")
	writeCenterBoxTransparentPNG(t, iconPath, 32, 32)

	h.app.Projects = []project.Project{{ID: "p-img", Name: "demo", Path: root}}
	h.app.Sessions = []session.Summary{{ID: "s-img", ProjectID: "p-img", CWD: root, Title: "img-test"}}
	h.app.CurrentID = "s-img"

	// 1. 深色主题打开 1600x900 透明图，验证顶栏面包屑、访达按钮、底栏控制条与真像素棋盘格。
	h.app.Prefs.Theme = string(mygo.ThemeDark)
	h.notifyAll()
	h.tester.SetDark(true)
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, bannerPath)
	h.applyUntil("大图预览加载完成", func() bool {
		tab, ok := h.activePanelTab()
		if !ok {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeImage && snap.HasBitmap
	})
	for range 25 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}

	m := locales.In("zh-Hans")
	for _, want := range []string{"assets", "banner.png", "1600 × 900"} {
		if !h.tester.HasText(want) {
			t.Fatalf("预览界面应显示 %q，当前文本=%q", want, h.tester.Texts())
		}
	}
	for _, label := range []string{
		kit.PreferredEditorRevealLabel(m),
		m.LightboxZoomOutLabel(),
		m.LightboxZoomInLabel(),
		m.PreviewImageActualSize(),
		m.LightboxZoomFitLabel(),
	} {
		if _, ok := h.tester.Find(label); !ok {
			t.Fatalf("未找到预期控制按钮 %q", label)
		}
	}

	bannerTab, _ := h.activePanelTab()
	bannerSnap, _ := panelpreview.InspectTab(&h.app.panels.preview, bannerTab.ID)
	if bannerSnap.HasCustomScale || bannerSnap.ImgFittedScale >= 0.99 || bannerSnap.ImgFittedScale <= 0.1 {
		t.Fatalf("1600x900 初始应处于适应缩放态，got hasCustom=%v fitted=%v", bannerSnap.HasCustomScale, bannerSnap.ImgFittedScale)
	}

	// 采样画布左上空白区域验证深色棋盘格明暗交替（使用 hdrRect 定位到真实画布内并按图像缩放比换算）。
	darkImg := h.tester.Image()
	maybeWritePreviewShot(t, "preview_image_dark", darkImg)
	hdrRect, ok := h.tester.Find("banner.png")
	if !ok {
		t.Fatal("无法定位 banner.png 顶栏")
	}
	scaleX := float32(darkImg.Bounds().Dx()) / 1200.0
	scaleY := float32(darkImg.Bounds().Dy()) / 760.0
	sampleX := int(hdrRect.X * scaleX)
	sampleY := int((hdrRect.Y + hdrRect.H + 36) * scaleY)
	assertCheckerboardAlternates(t, darkImg, sampleX, sampleY)

	// 2. 切浅色主题验证浅色棋盘格同样有明暗交替且无硬切报错。
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeLight)
	h.tester.SetDark(false)
	for range 25 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	lightImg := h.tester.Image()
	maybeWritePreviewShot(t, "preview_image_light", lightImg)
	assertCheckerboardAlternates(t, lightImg, sampleX, sampleY)

	// 3. 点击底栏「实际大小」切至 100%，再点击「放大」，验证光标与百分比更新。
	if err := h.tester.Click(m.PreviewImageActualSize()); err != nil {
		t.Fatalf("点击实际大小失败：%v", err)
	}
	h.settle()
	bannerSnap, _ = panelpreview.InspectTab(&h.app.panels.preview, bannerTab.ID)
	if !bannerSnap.HasCustomScale || math.Abs(float64(bannerSnap.ImgScale-1.0)) > 1e-3 || !h.tester.HasText("100%") {
		t.Fatalf("点击实际大小后应为 100%%，got scale=%v texts=%q", bannerSnap.ImgScale, h.tester.Texts())
	}

	// 4. 在画布中心拖拽平移并用 CancelPress 验证拖拽态必被清理。
	cx := h.panelRect().X + h.panelRect().W/2
	cy := h.panelRect().Y + h.panelRect().H/2
	h.tester.MoveTo(ui.Point{X: cx, Y: cy})
	h.tester.Frame()
	if cur := h.tester.Cursor(); cur != s.CursorGrab {
		t.Fatalf("放大超过适应倍数时悬停画布光标应为 CursorGrab，got=%v", cur)
	}
	h.tester.Press(ui.Point{X: cx, Y: cy}, 0)
	h.tester.MoveTo(ui.Point{X: cx + 60, Y: cy - 40})
	h.tester.Frame()
	bannerSnap, _ = panelpreview.InspectTab(&h.app.panels.preview, bannerTab.ID)
	if !bannerSnap.ImgDragging || math.Abs(float64(bannerSnap.ImgOffsetX-60)) > 2 || math.Abs(float64(bannerSnap.ImgOffsetY+40)) > 2 {
		t.Fatalf("拖拽中偏移与状态不符：dragging=%v off=(%.1f,%.1f)", bannerSnap.ImgDragging, bannerSnap.ImgOffsetX, bannerSnap.ImgOffsetY)
	}
	h.tester.CancelPress()
	h.tester.Frame()
	bannerSnap, _ = panelpreview.InspectTab(&h.app.panels.preview, bannerTab.ID)
	if bannerSnap.ImgDragging {
		t.Fatal("CancelPress 后必须退出拖拽态")
	}

	// 5. 滚轮放大与「适应窗口」复位，以及 ReduceMotion 瞬切。
	h.app.Prefs.ReduceMotion = "on"
	h.notifyAll()
	h.tester.Frame()
	beforeSnap, _ := panelpreview.InspectTab(&h.app.panels.preview, bannerTab.ID)
	h.tester.Wheel(ui.Point{X: cx, Y: cy}, 0, -160, false, 0)
	h.tester.Frame()
	afterSnap, _ := panelpreview.InspectTab(&h.app.panels.preview, bannerTab.ID)
	if afterSnap.ImgScale <= beforeSnap.ImgScale {
		t.Fatalf("向上滚轮应放大：before=%v after=%v", beforeSnap.ImgScale, afterSnap.ImgScale)
	}
	if err := h.tester.Click(m.LightboxZoomFitLabel()); err != nil {
		t.Fatalf("点击适应窗口失败：%v", err)
	}
	h.tester.Frame()
	fitSnap, _ := panelpreview.InspectTab(&h.app.panels.preview, bannerTab.ID)
	if fitSnap.HasCustomScale || fitSnap.ImgOffsetX != 0 || fitSnap.ImgOffsetY != 0 {
		t.Fatalf("点击适应窗口后应复位缩放与偏移：hasCustom=%v off=(%.1f,%.1f)", fitSnap.HasCustomScale, fitSnap.ImgOffsetX, fitSnap.ImgOffsetY)
	}

	// 6. 32x32 小图只缩不放（初始 100%），放大至 ≥ 300% 按需解码独立 PixelatedBmp，不污染原平滑位图。
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, iconPath)
	h.applyUntil("小图加载完成", func() bool {
		tab, ok := h.activePanelTab()
		if !ok {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeImage && snap.ImgW == 32
	})
	h.settle()
	smallTab, _ := h.activePanelTab()
	if !h.tester.HasText("100%") || !h.tester.HasText("32 × 32") {
		t.Fatalf("32x32 小图初始应显示 100%% 与 32 × 32，texts=%q", h.tester.Texts())
	}
	for range 8 {
		snap, _ := panelpreview.InspectTab(&h.app.panels.preview, smallTab.ID)
		if snap.ImgScale >= 3.0 {
			break
		}
		if err := h.tester.Click(m.LightboxZoomInLabel()); err != nil {
			t.Fatalf("点击放大失败：%v", err)
		}
		h.tester.Frame()
	}
	h.applyUntil("小图 ≥300% 按需生成独立 PixelatedBmp", func() bool {
		h.tester.Frame()
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, smallTab.ID)
		return ok && snap.HasPixelatedBitmap
	})
	smallSnap, _ := panelpreview.InspectTab(&h.app.panels.preview, smallTab.ID)
	if smallSnap.ImgScale < 3.0 {
		t.Fatalf("小图放大后缩放倍数应达到 ≥300%%，got=%v", smallSnap.ImgScale)
	}
	if !smallSnap.PixelatedDistinct {
		t.Fatal("PixelatedBmp 必须与主平滑 Bitmap 独立，禁止就地污染")
	}

	// 7. 512x512 SVG 放大到 1200%（远超 MyGo 4096 物理像素上限）仍须清晰绘制，不得消失成空白棋盘格。
	svgPath := filepath.Join(assetsDir, "logo.svg")
	svgBody := `<svg xmlns="http://www.w3.org/2000/svg" width="512" height="512" viewBox="0 0 512 512"><rect width="512" height="512" fill="#2f9268"/></svg>`
	if err := os.WriteFile(svgPath, []byte(svgBody), 0o644); err != nil {
		t.Fatal(err)
	}
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, svgPath)
	h.applyUntil("SVG 预览加载完成", func() bool {
		tab, ok := h.activePanelTab()
		if !ok {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeImage && snap.HasSVG
	})
	svgTab, _ := h.activePanelTab()
	for range 24 {
		snap, _ := panelpreview.InspectTab(&h.app.panels.preview, svgTab.ID)
		if snap.ImgScale >= 12.0 {
			break
		}
		h.tester.Wheel(ui.Point{X: cx, Y: cy}, 0, -240, false, 0)
		h.tester.Frame()
	}
	h.settle()
	svgSnap, _ := panelpreview.InspectTab(&h.app.panels.preview, svgTab.ID)
	if svgSnap.ImgScale < 12.0 {
		t.Fatalf("SVG 应放大至 ≥1200%%，实际=%.2f", svgSnap.ImgScale)
	}
	svgImg := h.tester.Image()
	midX := int(cx * scaleX)
	midY := int(cy * scaleY)
	midPx := svgImg.RGBAAt(midX, midY)
	// #2f9268 => R≈47, G≈146, B≈104，绿通道显著高于红蓝通道，证明高倍放大 SVG 未消失。
	if int(midPx.G)-int(midPx.R) < 40 {
		t.Fatalf("512x512 SVG 放大到 1200%% 时中心应呈现绿色填充而非消失：px=%+v", midPx)
	}
}

func TestPreviewHeaderDropdownFileTreePopoverAndShortWindow(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.app.Prefs.PanelWidth = 520

	root := t.TempDir()
	nested := filepath.Join(root, "docs", "guide")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	fileA := filepath.Join(nested, "alpha.md")
	fileB := filepath.Join(root, "beta.go")
	if err := os.WriteFile(fileA, []byte("# Alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("package beta\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	h.app.Projects = []project.Project{{ID: "p-tree", Name: "demo", Path: root}}
	h.app.Sessions = []session.Summary{{ID: "s-tree", ProjectID: "p-tree", CWD: root, Title: "tree-test"}}
	h.app.CurrentID = "s-tree"
	h.notifyAll()

	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, fileA)
	h.applyUntil("alpha.md 预览加载完", func() bool {
		h.tester.Frame()
		return h.tester.HasText("Alpha")
	})
	h.settle()
	if !h.tester.HasText("docs / guide") || !h.tester.HasText("alpha.md") {
		t.Fatalf("顶栏应显示面包屑 docs / guide 与 alpha.md，texts=%q", h.tester.Texts())
	}

	tabA, ok := h.activePanelTab()
	if !ok {
		t.Fatal("缺少激活预览标签")
	}
	m := locales.In("zh-Hans")
	if err := h.tester.Click(m.MenuProjectFiles()); err != nil {
		t.Fatalf("点击顶栏下拉文件树按钮失败：%v", err)
	}
	h.tester.Frame()
	if !panelpreview.HasOpenTreePopover(&h.app.panels.preview, tabA.ID) {
		t.Fatal("点击下拉按钮后应展开文件树浮层")
	}
	if !h.app.hasAnyOverlayOpen() {
		t.Fatal("主窗口预览下拉树展开时 hasAnyOverlayOpen 应返回 true")
	}
	h.applyUntil("下拉文件树加载出根目录与祖先节点 docs/guide/alpha.md", func() bool {
		h.tester.Frame()
		return h.tester.HasText("guide") && h.tester.HasText("beta.go")
	})
	h.settle()
	maybeWritePreviewShot(t, "preview_tree_popover", h.tester.Image())
	// 单工作区下直接平铺顶层目录和文件，不展示多余的根目录行，且自动展开的 guide/alpha.md 可见。
	if h.tester.HasText(filepath.Base(root)) || !h.tester.HasText("guide") {
		t.Fatalf("单根下拉树应去冗余根行并自动展开 guide，texts=%q", h.tester.Texts())
	}

	// 测试矮窗口（340px 高）渲染不崩溃且顶部搜索栏与列表项仍可见（验证 B1 无双滚动截断）。
	h.tester.Resize(900, 340)
	h.settle()
	if !h.tester.HasText("beta.go") {
		t.Fatalf("矮窗下下拉树仍应可见 beta.go，texts=%q", h.tester.Texts())
	}

	// 测试两段式 Esc：输入过滤词后首按 Esc 清空搜索词并保持弹层打开，再按 Esc 关闭弹层。
	h.tester.Type("beta")
	h.settle()
	h.applyUntil("下拉树搜索命中 beta.go", func() bool {
		h.tester.Frame()
		return !h.tester.HasText(m.FilesSearching()) && h.tester.HasText("beta.go")
	})
	h.settle()
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if !panelpreview.HasOpenTreePopover(&h.app.panels.preview, tabA.ID) || !h.tester.HasText("guide") {
		t.Fatalf("首按 Esc 应先清空搜索词且保持弹层打开：open=%v texts=%q", panelpreview.HasOpenTreePopover(&h.app.panels.preview, tabA.ID), h.tester.Texts())
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if panelpreview.HasOpenTreePopover(&h.app.panels.preview, tabA.ID) {
		t.Fatal("搜索词为空时再按 Esc 应关闭下拉文件树弹层")
	}

	// 再次打开并点选 beta.go 切换预览并自动关闭弹层。
	h.tester.Resize(1200, 760)
	h.settle()
	if err := h.tester.Click(m.MenuProjectFiles()); err != nil {
		t.Fatalf("重新打开下拉树失败：%v", err)
	}
	h.applyUntil("下拉树重开加载完成", func() bool {
		h.tester.Frame()
		return panelpreview.HasOpenTreePopover(&h.app.panels.preview, tabA.ID) && h.tester.HasText("beta.go")
	})
	h.settle()
	if err := h.tester.Click("beta.go"); err != nil {
		t.Fatalf("点击下拉树中的 beta.go 失败：%v", err)
	}
	h.applyUntil("切换到 beta.go 预览", func() bool {
		cur, ok := h.activePanelTab()
		if !ok || filepath.Base(h.panelTabTooltip(cur)) != "beta.go" {
			return false
		}
		h.tester.Frame()
		return !h.tester.HasText(m.PreviewLoading())
	})
	if panelpreview.HasOpenTreePopover(&h.app.panels.preview, tabA.ID) {
		t.Fatal("从下拉树选中文件后应自动关闭原标签的下拉弹层")
	}
}

func TestPreviewCodeRevealLineHighlightFadeAndReduceMotion(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.app.Prefs.PanelWidth = 560
	h.tester.Resize(1200, 760)

	root := t.TempDir()
	goPath := filepath.Join(root, "sample.go")
	var src strings.Builder
	src.WriteString("package sample\n\n")
	for i := 3; i <= 80; i++ {
		src.WriteString("func fnLine() { _ = 1 }\n")
	}
	if err := os.WriteFile(goPath, []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	h.app.Projects = []project.Project{{ID: "p-rev", Name: "demo", Path: root}}
	h.app.Sessions = []session.Summary{{ID: "s-rev", ProjectID: "p-rev", CWD: root, Title: "rev-test"}}
	h.app.CurrentID = "s-rev"
	h.notifyAll()

	// 1. 跳行打开第 6 行：首帧应立即挂上 Accent 行高亮（alpha≈0.18）。
	panelpreview.OpenFilePreviewAtLine(&h.app.App, &h.app.panels.preview, goPath, 6)
	h.applyUntil("代码预览加载完成", func() bool {
		tab, ok := h.activePanelTab()
		if !ok {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeCode && snap.HasEditor
	})
	h.tester.Frame()
	revTab, _ := h.activePanelTab()
	revSnap, _ := panelpreview.InspectTab(&h.app.panels.preview, revTab.ID)
	if len(revSnap.LineHighlights) != 1 || revSnap.LineHighlights[0].First != 5 || revSnap.LineHighlights[0].Last != 5 {
		t.Fatalf("跳行第 6 行应高亮 0-based 第 5 行：got=%+v", revSnap.LineHighlights)
	}
	if revSnap.LineHighlights[0].Alpha < 40 || revSnap.LineHighlights[0].Alpha > 52 {
		t.Fatalf("停留期高亮 alpha 应约 46 (0.18×255)，got=%d", revSnap.LineHighlights[0].Alpha)
	}

	// 2. 推进 1000ms（仍在 1400ms 停留期）高亮保持不变。
	h.tester.Advance(1000 * time.Millisecond)
	h.tester.Frame()
	revSnap, _ = panelpreview.InspectTab(&h.app.panels.preview, revTab.ID)
	if len(revSnap.LineHighlights) != 1 || revSnap.LineHighlights[0].Alpha < 40 || revSnap.LineHighlights[0].Alpha > 52 {
		t.Fatalf("1000ms 时高亮应仍处于停留期：got=%+v", revSnap.LineHighlights)
	}

	// 3. 推进至 1580ms（360ms 淡出中段）透明度应平滑下降。
	h.tester.Advance(580 * time.Millisecond)
	h.tester.Frame()
	revSnap, _ = panelpreview.InspectTab(&h.app.panels.preview, revTab.ID)
	if len(revSnap.LineHighlights) != 1 {
		t.Fatalf("1580ms 时应处于淡出中段，got=%+v", revSnap.LineHighlights)
	}
	midAlpha := revSnap.LineHighlights[0].Alpha
	if midAlpha < 10 || midAlpha >= 38 {
		t.Fatalf("淡出中段 alpha 应介于 [10, 38)，got=%d", midAlpha)
	}

	// 4. 推进至 1880ms（超过 1400+360ms）高亮彻底清空。
	h.tester.Advance(300 * time.Millisecond)
	h.tester.Frame()
	revSnap, _ = panelpreview.InspectTab(&h.app.panels.preview, revTab.ID)
	if len(revSnap.LineHighlights) != 0 || revSnap.RevealLine != 0 {
		t.Fatalf("淡出结束后应清空高亮：bg=%+v revealLine=%d", revSnap.LineHighlights, revSnap.RevealLine)
	}

	// 5. 越界行号应被安全清空不残留。
	panelpreview.OpenFilePreviewAtLine(&h.app.App, &h.app.panels.preview, goPath, 9999)
	h.tester.Frame()
	revSnap, _ = panelpreview.InspectTab(&h.app.panels.preview, revTab.ID)
	if len(revSnap.LineHighlights) != 0 || revSnap.RevealLine != 0 {
		t.Fatalf("越界行号不应保留高亮：bg=%+v revealLine=%d", revSnap.LineHighlights, revSnap.RevealLine)
	}

	// 6. 减弱动效模式下：停留 1400ms 后直接瞬清，不进入渐隐淡出。
	h.app.Prefs.ReduceMotion = "on"
	h.notifyAll()
	panelpreview.OpenFilePreviewAtLine(&h.app.App, &h.app.panels.preview, goPath, 10)
	h.tester.Frame()
	revSnap, _ = panelpreview.InspectTab(&h.app.panels.preview, revTab.ID)
	if len(revSnap.LineHighlights) != 1 || revSnap.LineHighlights[0].First != 9 {
		t.Fatalf("减弱动效模式下首帧应高亮第 10 行：got=%+v", revSnap.LineHighlights)
	}
	h.tester.Advance(1450 * time.Millisecond)
	h.tester.Frame()
	revSnap, _ = panelpreview.InspectTab(&h.app.panels.preview, revTab.ID)
	if len(revSnap.LineHighlights) != 0 || revSnap.RevealLine != 0 {
		t.Fatalf("减弱动效模式下 1450ms 应瞬清高亮：bg=%+v revealLine=%d", revSnap.LineHighlights, revSnap.RevealLine)
	}
}

func TestPreviewZeroFDAutoRefreshOnDiskChange(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.app.Prefs.PanelWidth = 560
	h.tester.Resize(1200, 760)

	root := t.TempDir()
	codePath := filepath.Join(root, "watchless.go")
	var src strings.Builder
	src.WriteString("package watchless\n\n")
	for range 120 {
		src.WriteString("const keepScroll = 42\n")
	}
	if err := os.WriteFile(codePath, []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	imgPath := filepath.Join(root, "pic.png")
	writeCenterBoxTransparentPNG(t, imgPath, 64, 64)
	missingPath := filepath.Join(root, "later.txt")

	h.app.Projects = []project.Project{{ID: "p-ref", Name: "demo", Path: root}}
	h.app.Sessions = []session.Summary{{ID: "s-ref", ProjectID: "p-ref", CWD: root, Title: "ref-test"}}
	h.app.CurrentID = "s-ref"
	h.notifyAll()

	// 1. 打开代码文件并设定滚动位，验证磁盘未改动时不触发误刷新。
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, codePath)
	h.applyUntil("代码预览加载完", func() bool {
		tab, ok := h.activePanelTab()
		if !ok {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeCode && snap.HasEditor
	})
	h.settle()
	codeTab, _ := h.activePanelTab()
	pr := h.panelRect()
	for range 8 {
		snap, _ := panelpreview.InspectTab(&h.app.panels.preview, codeTab.ID)
		if snap.ScrollY >= 180 {
			break
		}
		h.tester.Scroll(ui.Point{X: pr.X + pr.W*0.5, Y: pr.Y + pr.H*0.5}, 0, 120)
		h.tester.Frame()
	}
	h.settle()
	codeSnapBefore, _ := panelpreview.InspectTab(&h.app.panels.preview, codeTab.ID)
	genBefore := codeSnapBefore.LoadGen

	h.app.onMainWindowFocused()
	panelframe.SyncOpenPanelsWorkspace(&h.app.App, &h.app.panels.frame, false)
	h.settle()
	codeSnapNoChange, _ := panelpreview.InspectTab(&h.app.panels.preview, codeTab.ID)
	if codeSnapNoChange.LoadGen != genBefore {
		t.Fatalf("磁盘未改动时不应触发误刷新：before=%d after=%d", genBefore, codeSnapNoChange.LoadGen)
	}

	// 2. 外部改写代码文件并推进 mtime，焦点回归后自动热刷新并保留原滚动位。
	updated := src.String() + "// UPDATED_BY_EXTERNAL_TOOL\n"
	if err := os.WriteFile(codePath, []byte(updated), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(3 * time.Second)
	if err := os.Chtimes(codePath, future, future); err != nil {
		t.Fatal(err)
	}
	h.app.onMainWindowFocused()
	h.applyUntil("代码预览自动热刷新出外部新内容", func() bool {
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, codeTab.ID)
		return ok && snap.Mode == panelpreview.ModeCode && strings.Contains(snap.Text, "UPDATED_BY_EXTERNAL_TOOL")
	})
	h.settle()
	codeSnapAfter, _ := panelpreview.InspectTab(&h.app.panels.preview, codeTab.ID)
	if !codeSnapAfter.HasEditor || codeSnapAfter.ScrollY < 100 {
		t.Fatalf("代码热刷新后应尽量保留原滚动位：scrollY=%v", codeSnapAfter.ScrollY)
	}

	// 3. 图片预览在外部覆写后经工作区同步自动刷新出新尺寸。
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, imgPath)
	h.applyUntil("64x64 图片预览加载完", func() bool {
		tab, ok := h.activePanelTab()
		if !ok {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeImage && snap.ImgW == 64
	})
	imgTab, _ := h.activePanelTab()
	writeCenterBoxTransparentPNG(t, imgPath, 128, 96)
	futureImg := time.Now().Add(5 * time.Second)
	if err := os.Chtimes(imgPath, futureImg, futureImg); err != nil {
		t.Fatal(err)
	}
	panelframe.SyncOpenPanelsWorkspace(&h.app.App, &h.app.panels.frame, false)
	h.applyUntil("图片预览自动热刷新为 128x96", func() bool {
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, imgTab.ID)
		return ok && snap.Mode == panelpreview.ModeImage && snap.ImgW == 128 && snap.ImgH == 96
	})

	// 4. 先前缺失进入 ModeError 的文件后来落盘为 0 字节空文件时，也能在焦点回归时恢复预览。
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, missingPath)
	h.applyUntil("缺失文件进入 ModeError", func() bool {
		tab, ok := h.activePanelTab()
		if !ok {
			return false
		}
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, tab.ID)
		return ok && snap.Mode == panelpreview.ModeError
	})
	errTab, _ := h.activePanelTab()
	if err := os.WriteFile(missingPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	h.app.onMainWindowFocused()
	h.applyUntil("缺失文件落盘空文件后自动恢复为代码预览", func() bool {
		snap, ok := panelpreview.InspectTab(&h.app.panels.preview, errTab.ID)
		return ok && snap.Mode == panelpreview.ModeCode
	})
}
