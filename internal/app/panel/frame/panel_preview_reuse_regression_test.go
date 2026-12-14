// panel_preview_reuse_regression_test.go 验证重复点击已打开文件预览、磁盘改动后复用与手动刷新不闪烁「正在读取文件...」且保留视口状态。
package frame_test

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func waitUntilWithoutLoadingFlash(t *testing.T, h *panelHarness, loadingText, what string, done func() bool) {
	t.Helper()
	h.applyUntil(what, func() bool {
		h.tester.Frame()
		if h.tester.HasText(loadingText) {
			t.Fatalf("%s 期间不应闪烁出现 %q，当前 texts=%q", what, loadingText, h.tester.Texts())
		}
		return done()
	})
}

func findPreviewEditor(tester *ui.Tester) (ui.AccessInfo, bool) {
	var best ui.AccessInfo
	found := false
	for _, acc := range tester.AccessAll() {
		if acc.Role == ui.RoleTextField && acc.Bounds.H >= 200 {
			if acc.Bounds.H > best.Bounds.H {
				best = acc
				found = true
			}
		}
	}
	return best, found
}

func regionDiffers(a, b *image.RGBA, r ui.Rect) bool {
	if a == nil || b == nil {
		return false
	}
	ba, bb := a.Bounds(), b.Bounds()
	x0 := max(max(ba.Min.X, bb.Min.X), int(r.X)+4)
	y0 := max(max(ba.Min.Y, bb.Min.Y), int(r.Y)+4)
	x1 := min(min(ba.Max.X, bb.Max.X), int(r.X+r.W)-4)
	y1 := min(min(ba.Max.Y, bb.Max.Y), int(r.Y+r.H)-4)
	diffPx := 0
	for y := y0; y < y1; y += 2 {
		for x := x0; x < x1; x += 2 {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				diffPx++
				if diffPx > 20 {
					return true
				}
			}
		}
	}
	return false
}

func TestPreviewReuseSameFileDoesNotFlickerOrResetState(t *testing.T) {
	h := newPanelHarness(t)
	h.app.setGateway(testGateway)
	h.app.SidebarOpen = false
	h.app.Prefs.PanelWidth = 560
	h.tester.Resize(1200, 760)

	root := t.TempDir()
	codePath := filepath.Join(root, "sidebar_shell.go")
	var src strings.Builder
	src.WriteString("package rail\n\n")
	for i := 3; i <= 120; i++ {
		fmt.Fprintf(&src, "func buildRow%03d() { _ = %d }\n", i, i)
	}
	origSrc := src.String()
	origSize := kit.FormatByteSize(int64(len(origSrc)))
	if err := os.WriteFile(codePath, []byte(origSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	imgPath := filepath.Join(root, "sample.png")
	writeCenterBoxTransparentPNG(t, imgPath, 400, 300)
	missingPath := filepath.Join(root, "pending.go")

	h.app.Projects = []project.Project{{ID: "p-reuse", Name: "demo", Path: root}}
	h.app.Sessions = []session.Summary{{ID: "s-reuse", ProjectID: "p-reuse", CWD: root, Title: "reuse-test"}}
	h.app.CurrentID = "s-reuse"
	h.ctrl().ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "s-reuse"})

	m := locales.In("zh-Hans")
	loadingText := m.PreviewLoading()

	// 配对正向检查：首次冷打开尚未加载的文件时，异步完成前确应处于加载态并渲染「正在读取文件...」，证明下方负向断言有效。
	panelpreview.OpenFilePreview(&h.app.App, &h.app.previewHost, codePath)
	codeRef, ok := h.ctrl().ActiveTab()
	if !ok || codeRef.Kind != string(state.PanelPreview) {
		t.Fatalf("冷打开代码文件后应创建预览标签，got=%+v ok=%v", codeRef, ok)
	}
	h.tester.Frame()
	if !h.tester.HasText(loadingText) {
		t.Fatalf("冷加载期间界面应出现 %q，当前文本=%q", loadingText, h.tester.Texts())
	}
	h.applyUntil("代码文件首次加载完成", func() bool {
		h.tester.Frame()
		if h.tester.HasText(loadingText) || !h.tester.HasText(origSize) {
			return false
		}
		_, ok := findPreviewEditor(h.tester)
		return ok
	})
	h.settle()

	edAcc, ok := findPreviewEditor(h.tester)
	if !ok {
		t.Fatal("代码预览未渲染编辑器节点")
	}
	topImg := h.tester.Image()
	bodyPt := ui.Point{X: edAcc.Bounds.X + edAcc.Bounds.W/2, Y: edAcc.Bounds.Y + edAcc.Bounds.H/2}
	h.tester.Scroll(bodyPt, 0, 260)
	h.settle()
	scrolledImg := h.tester.Image()
	if !regionDiffers(topImg, scrolledImg, edAcc.Bounds) {
		t.Fatal("滚轮下滚后编辑器渲染内容未产生滚动变化")
	}

	// 1. 连续点击同一代码文件（无行号）：每帧不得闪烁加载态、不重建标签、不重置滚动位且零子树重建。
	baseRemakes := len(h.tester.Remakes())
	for click := 1; click <= 3; click++ {
		panelpreview.OpenFilePreview(&h.app.App, &h.app.previewHost, codePath)
		h.tester.Frame()
		if act, ok := h.ctrl().ActiveTab(); !ok || act.ID != codeRef.ID {
			t.Fatalf("第 %d 次重复点击同一代码文件应复用原标签 %d，实际=%+v", click, codeRef.ID, act)
		}
		if h.tester.HasText(loadingText) {
			t.Fatalf("第 %d 次重复点击同一代码文件时闪烁出现 %q", click, loadingText)
		}
		if curRemakes := h.tester.Remakes(); len(curRemakes) != baseRemakes {
			t.Fatalf("第 %d 次重复点击同一未改动文件不应重建预览子树，新增 remakes=%v", click, curRemakes[baseRemakes:])
		}
		if regionDiffers(scrolledImg, h.tester.Image(), edAcc.Bounds) {
			t.Fatalf("第 %d 次重复点击后滚动视口渲染发生变化（滚动位疑似被重置）", click)
		}
	}
	h.settle()
	if regionDiffers(scrolledImg, h.tester.Image(), edAcc.Bounds) {
		t.Fatal("磁盘未改动时复用标签不应触发异步重载并改变视口滚动位")
	}

	// 2. 重复点击同一图片文件：不得闪烁加载态，且保留用户自定义缩放比例。
	panelpreview.OpenFilePreview(&h.app.App, &h.app.previewHost, imgPath)
	imgRef, ok := h.ctrl().ActiveTab()
	if !ok || imgRef.ID == codeRef.ID {
		t.Fatalf("打开图片应新建独立预览标签：code=%d img=%+v", codeRef.ID, imgRef)
	}
	h.applyUntil("图片预览首次加载完成", func() bool {
		h.tester.Frame()
		return !h.tester.HasText(loadingText) && h.tester.HasText("400 × 300")
	})
	h.settle()
	if err := h.tester.Click(m.LightboxZoomInLabel()); err != nil {
		t.Fatalf("点击图片放大按钮失败：%v", err)
	}
	if err := h.tester.Click(m.LightboxZoomInLabel()); err != nil {
		t.Fatalf("二次点击图片放大按钮失败：%v", err)
	}
	h.settle()
	zoomText := ""
	for _, txt := range h.tester.Texts() {
		if strings.HasSuffix(txt, "%") && txt != "100%" {
			zoomText = txt
			break
		}
	}
	if zoomText == "" {
		t.Fatalf("放大后图片工具栏应展示非 100%% 缩放比，texts=%q", h.tester.Texts())
	}

	panelpreview.OpenFilePreview(&h.app.App, &h.app.previewHost, imgPath)
	h.tester.Frame()
	if act, ok := h.ctrl().ActiveTab(); !ok || act.ID != imgRef.ID {
		t.Fatalf("重复点击同一图片应复用标签 %d，实际=%+v", imgRef.ID, act)
	}
	if h.tester.HasText(loadingText) {
		t.Fatalf("重复点击同一图片不应闪烁加载态：texts=%q", h.tester.Texts())
	}
	if !h.tester.HasText(zoomText) {
		t.Fatalf("重复点击同一图片不应重置自定义缩放比例 %q，texts=%q", zoomText, h.tester.Texts())
	}

	// 3. 切回代码标签并在磁盘改动后再次点击同一文件：应无缝热刷新（全程不落回加载态），并保留滚动位。
	panelpreview.OpenFilePreview(&h.app.App, &h.app.previewHost, codePath)
	h.tester.Frame()
	if act, ok := h.ctrl().ActiveTab(); !ok || act.ID != codeRef.ID {
		t.Fatalf("切回已有代码标签应直接激活 %d，实际=%+v", codeRef.ID, act)
	}
	updated := origSrc + strings.Repeat("// UPDATED_ON_RECLICK\n", 80)
	updatedSize := kit.FormatByteSize(int64(len(updated)))
	if err := os.WriteFile(codePath, []byte(updated), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(4 * time.Second)
	if err := os.Chtimes(codePath, future, future); err != nil {
		t.Fatal(err)
	}

	panelpreview.OpenFilePreview(&h.app.App, &h.app.previewHost, codePath)
	waitUntilWithoutLoadingFlash(t, h, loadingText, "磁盘改动后复点热刷新", func() bool {
		return h.tester.HasText(updatedSize)
	})
	if !regionDiffers(topImg, h.tester.Image(), edAcc.Bounds) {
		t.Fatal("无闪热刷新后应保留原滚动位，不应跳回首行")
	}

	// 4. 磁盘改动后带行号复点同一文件：同样不闪烁加载态，并在刷新完成后定位高亮目标行。
	lines := strings.Split(updated, "\n")
	lines[11] = "func targetLine12Updated() { _ = 12 }"
	updated2 := strings.Join(lines, "\n") + strings.Repeat("// LINE12_JUMP_PAYLOAD\n", 80)
	updatedSize2 := kit.FormatByteSize(int64(len(updated2)))
	if err := os.WriteFile(codePath, []byte(updated2), 0o644); err != nil {
		t.Fatal(err)
	}
	future2 := time.Now().Add(8 * time.Second)
	if err := os.Chtimes(codePath, future2, future2); err != nil {
		t.Fatal(err)
	}
	beforeJumpImg := h.tester.Image()
	h.runInWindow(func() {
		panelpreview.OpenFilePreviewAtLine(&h.app.App, &h.app.previewHost, codePath, 12)
	})
	waitUntilWithoutLoadingFlash(t, h, loadingText, "磁盘改动后带行号复点热刷新", func() bool {
		return h.tester.HasText(updatedSize2)
	})
	if !regionDiffers(beforeJumpImg, h.tester.Image(), edAcc.Bounds) {
		t.Fatal("带行号复点热刷新后应重绘定位到目标第 12 行")
	}

	// 5. 处于 PreviewError 的标签在文件恢复后再次点击，仍可正常重试加载成功。
	panelpreview.OpenFilePreview(&h.app.App, &h.app.previewHost, missingPath)
	h.applyUntil("缺失文件进入错误态", func() bool {
		h.tester.Frame()
		if h.tester.HasText(loadingText) {
			return false
		}
		_, hasEd := findPreviewEditor(h.tester)
		return !hasEd && h.tester.HasText("pending.go")
	})
	pendingBody := "package pending\n"
	pendingSize := kit.FormatByteSize(int64(len(pendingBody)))
	if err := os.WriteFile(missingPath, []byte(pendingBody), 0o644); err != nil {
		t.Fatal(err)
	}
	panelpreview.OpenFilePreview(&h.app.App, &h.app.previewHost, missingPath)
	h.applyUntil("错误态标签复点后应重试恢复为代码预览", func() bool {
		h.tester.Frame()
		if h.tester.HasText(loadingText) || !h.tester.HasText(pendingSize) {
			return false
		}
		_, hasEd := findPreviewEditor(h.tester)
		return hasEd
	})
}

func TestPreviewSeamlessManualReloadDoesNotFlashLoading(t *testing.T) {
	h := newPanelHarness(t)
	h.app.setGateway(testGateway)
	h.app.SidebarOpen = false
	h.app.Prefs.PanelWidth = 560
	h.tester.Resize(1200, 760)

	root := t.TempDir()
	codePath := filepath.Join(root, "manual_reload.go")
	var src strings.Builder
	src.WriteString("package reload\n\n")
	for i := 3; i <= 110; i++ {
		fmt.Fprintf(&src, "const stableLine%03d = %d\n", i, i)
	}
	origSrc := src.String()
	origSize := kit.FormatByteSize(int64(len(origSrc)))
	if err := os.WriteFile(codePath, []byte(origSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	h.app.Projects = []project.Project{{ID: "p-man", Name: "demo", Path: root}}
	h.app.Sessions = []session.Summary{{ID: "s-man", ProjectID: "p-man", CWD: root, Title: "man-test"}}
	h.app.CurrentID = "s-man"
	h.ctrl().ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: "s-man"})

	m := locales.In("zh-Hans")
	loadingText := m.PreviewLoading()

	panelpreview.OpenFilePreview(&h.app.App, &h.app.previewHost, codePath)
	h.applyUntil("初始代码加载完成", func() bool {
		h.tester.Frame()
		if h.tester.HasText(loadingText) || !h.tester.HasText(origSize) {
			return false
		}
		_, ok := findPreviewEditor(h.tester)
		return ok
	})
	h.settle()

	edAcc, ok := findPreviewEditor(h.tester)
	if !ok {
		t.Fatal("初始代码预览未渲染编辑器节点")
	}
	topImg := h.tester.Image()
	bodyPt := ui.Point{X: edAcc.Bounds.X + edAcc.Bounds.W/2, Y: edAcc.Bounds.Y + edAcc.Bounds.H/2}
	h.tester.Scroll(bodyPt, 0, 260)
	h.settle()
	if !regionDiffers(topImg, h.tester.Image(), edAcc.Bounds) {
		t.Fatal("滚轮下滚后编辑器渲染内容未产生滚动变化")
	}

	reloaded := origSrc + strings.Repeat("// MANUAL_RELOADED\n", 90)
	reloadedSize := kit.FormatByteSize(int64(len(reloaded)))
	if err := os.WriteFile(codePath, []byte(reloaded), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := h.tester.Click(m.PreviewReloadLabel()); err != nil {
		t.Fatalf("点击刷新按钮失败：%v", err)
	}
	waitUntilWithoutLoadingFlash(t, h, loadingText, "手动刷新按钮无缝重载", func() bool {
		return h.tester.HasText(reloadedSize)
	})
	if !regionDiffers(topImg, h.tester.Image(), edAcc.Bounds) {
		t.Fatal("手动无闪刷新后应保留原滚动位，不应跳回首行")
	}
}
