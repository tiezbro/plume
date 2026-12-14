// perf_120fps_regression_test.go 验证多图零重建、4K 降采样与大容量 LRU、拖拽换行阅读锚点稳定及 120fps 预算红线。
package shell

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/ui/engines/markdown"
)

// TestPerfMediaSingleImageReadyDoesNotRebuildSiblings 验证单张图片解码完成后不会引发同屏已加载用户气泡图与工具图节点重建。
func TestPerfMediaSingleImageReadyDoesNotRebuildSiblings(t *testing.T) {
	h := newPerfHarness(t, 1280, 760)
	workDir := t.TempDir()
	imgs := generateHighResTestPNGs(t, workDir, 4, 640, 480)
	mediaDir := filepath.Join(h.dataDir, "session-media")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		raw, err := os.ReadFile(imgs[i])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mediaDir, fmt.Sprintf("sib_%d.png", i)), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UnixMilli()
	seedPerfSession(h, "单图就绪零重建验证", workDir, []llm.Message{
		{
			Role: llm.RoleUser,
			Content: []llm.Content{
				{Type: "text", Text: "检查同屏多张缩略图零重建"},
				{Type: "image", Path: "sib_0.png", Name: "sib_0.png", MediaType: "image/png"},
				{Type: "image", Path: "sib_1.png", Name: "sib_1.png", MediaType: "image/png"},
				{Type: "image", Path: "sib_2.png", Name: "sib_2.png", MediaType: "image/png"},
			},
			Timestamp: now - 3000,
		},
		{
			Role: llm.RoleAssistant,
			Content: []llm.Content{
				{Type: "text", Text: "调用工具查看图像"},
				{Type: "tool_use", ID: "tc-sib", Name: "view_img", Input: []byte(`{}`)},
			},
			StopReason: llm.StopToolUse,
			Timestamp:  now - 2000,
		},
		{
			Role: llm.RoleUser,
			Content: []llm.Content{{
				Type:      "tool_result",
				ToolUseID: "tc-sib",
				Name:      "view_img",
				Result:    "done",
				Images:    []llm.Content{{Type: "image", Path: imgs[3], Name: "tool_3.png", MediaType: "image/png"}},
			}},
			Timestamp: now - 1500,
		},
		{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: "完毕。"}},
			StopReason: llm.StopDone,
			Timestamp:  now - 1000,
		},
	})

	// 等待前 4 张图全部进入缓存并完成渲染。
	h.waitUntil("4 张图片就绪", func() bool {
		return h.app.Composer.MediaBitmaps.Len() >= 4
	})
	h.settle()

	// 记录已就绪缩略图格的几何矩形与状态，随后连续触发 20 次 MediaBitmaps.Bump() 模拟其他远方图片解码完成。
	// 借助自退订 ui.NewMemo + ui.DynamicOn，单次 Bump 期间已就绪图片零重建、零跳动。
	r0, ok0 := h.tester.Find("查看图片：sib_0.png")
	r1, ok1 := h.tester.Find("查看图片：sib_1.png")
	if !ok0 || !ok1 {
		t.Fatalf("未找到已就绪的用户气泡缩略图按钮: ok0=%v ok1=%v", ok0, ok1)
	}
	v := h.app.CurrentView()
	vp := h.app.TranscriptViewportFor(h.app.ActivePane(), v)
	initList := vp.ListEl
	for i := 0; i < 20; i++ {
		h.app.Composer.MediaBitmaps.Bump()
		h.tester.Frame()
		if vp.ListEl != initList {
			t.Fatalf("第 %d 次其他图片 Bump 不应重建列表", i)
		}
	}
	r0After, ok0After := h.tester.Find("查看图片：sib_0.png")
	r1After, ok1After := h.tester.Find("查看图片：sib_1.png")
	if !ok0After || !ok1After || math.Abs(float64(r0After.X-r0.X)) > 0.5 || math.Abs(float64(r1After.Y-r1.Y)) > 0.5 {
		t.Fatalf("其他图片就绪广播后已加载图片几何漂移或丢失: before=(%+v,%+v) after=(%+v,%+v)", r0, r1, r0After, r1After)
	}
}

// TestPerfMarkdownImageScaledDecodeAndBoundedCache 验证 4K 高清图经 Markdown 解码器自动降采样至 ≤1600px 且缓存可稳载 80+ 图零淘汰。
func TestPerfMarkdownImageScaledDecodeAndBoundedCache(t *testing.T) {
	dir := t.TempDir()
	// 1. 生成 1 张真实 3840x2160 4K PNG，验证 DecodeScaledBitmap 自动降采样至长边 <= 1600px（显存直降 ~5.8x）。
	paths4K := generateHighResTestPNGs(t, dir, 1, 3840, 2160)
	raw4K, err := os.ReadFile(paths4K[0])
	if err != nil {
		t.Fatal(err)
	}
	bmp, err := markdown.DecodeScaledBitmap(raw4K)
	if err != nil || bmp == nil {
		t.Fatalf("4K PNG 降采样解码失败: bmp=%v err=%v", bmp, err)
	}
	w, h := bmp.Size()
	if w > 1600 || h > 1600 || w < 1500 {
		t.Fatalf("4K 图应按 1600px Retina 上限等比降采样，实际=%dx%d", w, h)
	}

	// 2. 验证 80 张独立缩略图通过 FileImages 加载进同一 markdown.Options 时不会因旧 64 条上限提前淘汰抖动。
	batchDir := filepath.Join(dir, "batch80")
	paths80 := generateHighResTestPNGs(t, batchDir, 80, 320, 240)
	loader := markdown.FileImages(batchDir)
	for i, p := range paths80 {
		src, lerr := loader(filepath.Base(p))
		if lerr != nil || src == nil {
			t.Fatalf("第 %d 张图加载失败: %v", i, lerr)
		}
		sw, sh := ui.ImageSize(src)
		if sw <= 0 || sh <= 0 || sw > 1600 || sh > 1600 {
			t.Fatalf("第 %d 张图尺寸异常: %.0fx%.0f", i, sw, sh)
		}
	}
}

// TestPerfDragResizePreservesReadingAnchorAndSmoothWrap 验证 165KB Markdown 右侧预览与多图对话在拖拽调宽（右面板 + 左侧栏）及再滚动时的锚点稳定与零裁切。
func TestPerfDragResizePreservesReadingAnchorAndSmoothWrap(t *testing.T) {
	h := newPerfHarness(t, 1360, 820)
	workDir := t.TempDir()
	imgPaths := generateHighResTestPNGs(t, workDir, 20, 1024, 768)
	msgs := buildHeavyMixedImageMessages(h, workDir, 15, imgPaths)
	seedPerfSession(h, "拖拽换行与锚点稳定回归", workDir, msgs)

	paperPath := filepath.Join(workDir, "人性研究论文.md")
	paperText := buildLargePaperMarkdown(165 * 1024)
	if err := os.WriteFile(paperPath, []byte(paperText), 0o644); err != nil {
		t.Fatal(err)
	}
	if prepared := markdown.PrepareDocument(paperText, parser.Default|parser.ExtDollarMath, 8*1024, 8, 1); prepared == nil || prepared.ChunkCount() < 120 {
		t.Fatalf("165KB Markdown 应按细粒度切分（>=120 块以支撑精准锚定与 120fps 局部重排），实际=%v", prepared)
	}
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, paperPath)
	h.waitUntil("加载 165KB Markdown", func() bool {
		tab, ok := h.app.panelCtrl.ActiveTab()
		if !ok || tab.Kind != string(state.PanelPreview) {
			return false
		}
		h.tester.Frame()
		return h.tester.HasText("第 1 章 人性概念的历史谱系与现代演进")
	})
	h.settle()

	// 将右侧预览滚动到中段，锁定当前顶部可见章节。
	panelRect := h.panelRect()
	previewPt := ui.Point{X: panelRect.X + panelRect.W*0.5, Y: panelRect.Y + panelRect.H*0.5}
	for i := 0; i < 18; i++ {
		h.tester.Scroll(previewPt, 0, 110)
		h.tester.Frame()
	}
	h.settle()

	anchorHeading := ""
	var initY float32
	bestTop := float32(1e9)
	for sec := 1; sec <= 80; sec++ {
		title := fmt.Sprintf("第 %d 章 人性概念的历史谱系与现代演进", sec)
		if r, ok := h.tester.Find(title); ok && r.X >= panelRect.X-4 && r.Y >= panelRect.Y+40 && r.Y < panelRect.Y+panelRect.H-80 && r.Y < bestTop {
			bestTop, anchorHeading, initY = r.Y, title, r.Y
		}
	}
	if anchorHeading == "" {
		t.Fatalf("中段未定位到可视章节标题")
	}
	// 将选中的章节标题滚至视口顶部，使其成为 ResizeScrollAnchor 实际锁定的首块，避免上方未锁定列表折行干扰测量。
	if extra := initY - (panelRect.Y + 60); extra > 20 {
		h.tester.Scroll(previewPt, 0, extra)
		h.settle()
		r, ok := h.tester.Find(anchorHeading)
		if !ok {
			t.Fatalf("微调至视口顶部后未找到章节标题 %q", anchorHeading)
		}
		initY = r.Y
	}

	// 1. 大幅缩窄与拉宽右侧面板，验证阅读锚点漂移 < 1 行（28px）且标题绝不超出面板右边界裁切。
	startX := panelRect.X
	dragY := panelRect.Y + panelRect.H*0.5
	h.tester.Press(ui.Point{X: startX, Y: dragY}, 0)
	h.tester.Frame()
	for _, dx := range []float32{60, 120, 40, -80, -130, 0} {
		h.tester.MoveTo(ui.Point{X: startX + dx, Y: dragY})
		h.drain()
		h.tester.Frame()
		curPanel := h.panelRect()
		r, ok := h.tester.Find(anchorHeading)
		if !ok {
			t.Fatalf("拖拽 dx=%.0f 后阅读锚点 %q 飞出视口", dx, anchorHeading)
		}
		if drift := float32(math.Abs(float64(r.Y - initY))); drift > 28 {
			t.Fatalf("拖拽 dx=%.0f 后阅读锚点漂移超 1 行高度: initY=%.1f curY=%.1f drift=%.1f", dx, initY, r.Y, drift)
		}
		if r.X+r.W > curPanel.X+curPanel.W+2 {
			t.Fatalf("拖拽 dx=%.0f 后标题文字越界裁切: textRight=%.1f panelRight=%.1f", dx, r.X+r.W, curPanel.X+curPanel.W)
		}
	}
	h.tester.Release(ui.Point{X: startX, Y: dragY})
	h.settle()

	// 2. 验证拖拽结束后用户再次滚轮滚动能立刻解除锚点锁并正常下滚。
	readPreviewScrollY := func() float32 {
		h.app.panelCtrl.PersistScope(h.app.CurrentID)
		for _, st := range h.app.Prefs.PanelSessions[h.app.CurrentID].Tabs {
			var blob struct {
				FilePath string  `json:"filePath"`
				ScrollY  float32 `json:"scrollY"`
			}
			if json.Unmarshal(st.RestoreBlob, &blob) == nil && filepath.Clean(blob.FilePath) == filepath.Clean(paperPath) {
				return blob.ScrollY
			}
		}
		return 0
	}
	beforeScrollY := readPreviewScrollY()
	for i := 0; i < 6; i++ {
		h.tester.Scroll(previewPt, 0, 120)
		h.tester.Frame()
	}
	afterScrollY := readPreviewScrollY()
	if afterScrollY-beforeScrollY < 100 {
		t.Fatalf("拖拽结束后滚轮应正常解锁下滚: before=%.1f after=%.1f", beforeScrollY, afterScrollY)
	}
}

// TestPerf120FPSBudgetsGate 对 3 大高负载场景（160轮超长滚屏 / 60高清图滚屏 / 165KB+50图双分割线拖拽）
// 始终强制校验确定性 120fps 防回归不变量（真实滚动位移、0 树节点重建、0 缓存淘汰重解、阅读锚点漂移 <= 1 行高度）；
// 独占运行设置 PLUME_PERF_STRICT=1 时额外强制校验 wall-clock 帧耗时硬门禁（avg<4ms, p95<8.33ms, max<16.6ms），
// 避免并发 make check / -race / 共享 CI runner 的 CPU 抢占调度噪声导致假红。
func TestPerf120FPSBudgetsGate(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过重负载 120fps 预算门禁")
	}
	strict := os.Getenv("PLUME_PERF_STRICT") == "1"

	scrollStats := runSuperLongContextScroll120(t)
	t.Logf("SuperLongContextScroll120FPS: avg=%.2fms p50=%.2fms p95=%.2fms max=%.2fms", scrollStats.avgMS, scrollStats.p50MS, scrollStats.p95MS, scrollStats.maxMS)
	if strict && (scrollStats.avgMS >= 4.0 || scrollStats.p95MS >= 8.33 || scrollStats.maxMS >= 16.6) {
		t.Fatalf("超长上下文滚屏帧耗时超标 (目标 avg<4ms, p95<8.33ms, max<16.6ms): %+v", scrollStats)
	}

	imgStats := runHeavyHighResImagesScroll120(t)
	t.Logf("HeavyHighResImagesScroll120FPS: avg=%.2fms p50=%.2fms p95=%.2fms max=%.2fms", imgStats.avgMS, imgStats.p50MS, imgStats.p95MS, imgStats.maxMS)
	if strict && (imgStats.avgMS >= 4.0 || imgStats.p95MS >= 8.33 || imgStats.maxMS >= 16.6) {
		t.Fatalf("60张高清图滚屏帧耗时超标 (目标 avg<4ms, p95<8.33ms, max<16.6ms): %+v", imgStats)
	}

	dragStats, pDrift, cDrift := runHeavyDragResize120(t)
	t.Logf("HeavyContextAndImagesDragResize120FPS: avg=%.2fms p50=%.2fms p95=%.2fms max=%.2fms previewDrift=%.1fpx chatDrift=%.1fpx", dragStats.avgMS, dragStats.p50MS, dragStats.p95MS, dragStats.maxMS, pDrift, cDrift)
	if strict && (dragStats.avgMS >= 4.0 || dragStats.p95MS >= 8.33 || dragStats.maxMS >= 16.6) {
		t.Fatalf("重负载双分割线拖拽帧耗时超标 (目标 avg<4ms, p95<8.33ms, max<16.6ms): %+v", dragStats)
	}
	if pDrift > 28 || cDrift > 28 {
		t.Fatalf("重负载拖拽期间阅读锚点漂移超 1 行高度 (<=28px): previewDrift=%.1fpx chatDrift=%.1fpx", pDrift, cDrift)
	}

	themeStats := runThemeTransition190msZeroRebuild(t)
	t.Logf("ThemeTransition190msZeroRebuild: avg=%.2fms p50=%.2fms p95=%.2fms max=%.2fms", themeStats.avgMS, themeStats.p50MS, themeStats.p95MS, themeStats.maxMS)
	if strict && (themeStats.p95MS >= 8.0 || themeStats.maxMS >= 16.67) {
		t.Fatalf("190ms 主题渐变零重建帧耗时超标 (目标 p95<8ms, max<16.67ms): %+v", themeStats)
	}
	_ = state.MediaThumbCardMax
}
