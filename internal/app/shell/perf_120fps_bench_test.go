// perf_120fps_bench_test.go 提供 120fps 滚动、多高分辨率图片上下文与全区域拖拽调宽基准测试，
// 真实驱动完整 Plume 主界面（侧栏、对话流、悬浮输入框、右侧 150KB Markdown 预览分屏）并输出 avg/p95/max 帧耗时。
package shell

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	panelframe "plume/internal/app/panel/frame"
	panelpreview "plume/internal/app/panel/preview"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
)

type perfHarness struct {
	tb      testing.TB
	app     *app
	tester  *ui.Tester
	ctx     *ui.Context
	store   *session.Store
	updates chan func()
	dataDir string
}

func (h *perfHarness) panelRect() ui.Rect {
	if h == nil || h.app == nil || h.app.panelCtrl == nil {
		return ui.Rect{}
	}
	handle := h.app.panelCtrl.PanelHandle()
	if !handle.Valid() {
		return ui.Rect{}
	}
	r := handle.Bounds()
	if r.W <= 0 || r.H <= 0 {
		return ui.Rect{}
	}
	return r
}

func newPerfHarness(tb testing.TB, winW, winH int) *perfHarness {
	tb.Helper()
	dataDir := tb.TempDir()
	store, err := session.Open(context.Background(), filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = store.Close() })
	h := &perfHarness{tb: tb, store: store, updates: make(chan func(), 512), dataDir: dataDir}
	prefs := state.DefaultPreferences()
	prefs.AutoTitle = state.BoolPtr(false)
	prefs.ReduceMotion = "on"
	h.app = newApp(dataDir, store, prefs, func(fn func()) {
		select {
		case h.updates <- fn:
		default:
			go func() { h.updates <- fn }()
		}
	})
	h.app.RT.Ext.MarketClient = nil
	h.app.Host.ReadClipboardFiles = nil
	h.app.NewModel = func(gateway magpie.Gateway, modelID string) agent.Model { return &scriptedModel{} }
	h.app.panels.terminal.NewTerminal = func(opts terminal.Options) (*terminal.Terminal, error) {
		opts.Command = []string{"/bin/sh"}
		opts.Dir = dataDir
		opts.ShellIntegration = false
		return terminal.New(opts)
	}
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	tb.Cleanup(func() { panelframe.CloseAll(&h.app.App, &h.app.panels.frame) })
	tb.Cleanup(h.app.close)
	h.tester = ui.NewTester(func() {
		h.ctx = ui.Current()
		h.app.view()
	}, float32(winW), float32(winH))
	tb.Cleanup(func() {
		if h.tester != nil {
			defer h.tester.Close()
			assertTesterDiagnosticsClean(tb, h.tester)
			h.tester = nil
		}
	})
	h.tester.SetLocale("zh-Hans")
	h.app.Host.ApplyThemeSource = func(source mygo.ThemeSource) {
		h.tester.SetDark(source == mygo.ThemeDark)
	}
	h.settle()
	return h
}

func (h *perfHarness) drain() {
	for {
		select {
		case fn := <-h.updates:
			fn()
		default:
			return
		}
	}
}

func (h *perfHarness) settle() {
	for i := 0; i < 6; i++ {
		h.drain()
		h.tester.Frame()
	}
}

func (h *perfHarness) waitUntil(what string, done func() bool) {
	h.tb.Helper()
	deadline := time.After(20 * time.Second)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for !done() {
		select {
		case fn := <-h.updates:
			fn()
		case <-tick.C:
			h.tester.Frame()
		case <-deadline:
			h.tb.Fatalf("性能基准等待超时: %s", what)
		}
	}
}

type frameLatencyStats struct {
	count int
	avgMS float64
	p50MS float64
	p95MS float64
	maxMS float64
}

func computeFrameStats(samples []time.Duration) frameLatencyStats {
	if len(samples) == 0 {
		return frameLatencyStats{}
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	var sum time.Duration
	for _, d := range sorted {
		sum += d
	}
	p50Idx := int(math.Floor(float64(len(sorted)-1) * 0.50))
	p95Idx := int(math.Floor(float64(len(sorted)-1) * 0.95))
	return frameLatencyStats{
		count: len(sorted),
		avgMS: float64(sum.Microseconds()) / float64(len(sorted)) / 1000.0,
		p50MS: float64(sorted[p50Idx].Microseconds()) / 1000.0,
		p95MS: float64(sorted[p95Idx].Microseconds()) / 1000.0,
		maxMS: float64(sorted[len(sorted)-1].Microseconds()) / 1000.0,
	}
}

func buildSuperLongContextMessages(rounds int) []llm.Message {
	now := time.Now().UnixMilli()
	msgs := make([]llm.Message, 0, rounds*2)
	para := "在复杂桌面应用与分布式智能体协作场景中，超长上下文往往跨越数百轮连续对话与几十万字深度分析。每一轮包含结构化标题、自然语言论述、要点列表、代码块与对比结论，任何 O(N) 整表扫描、未缓存的文本折行测量或宽幅布局抖动都会在 120Hz 高刷新率屏幕上被立即放大为明显卡顿。"
	for i := 1; i <= rounds; i++ {
		userText := fmt.Sprintf("第 %03d 轮分析请求：请从系统架构、渲染管线、内存缓存与排版稳定度四个维度，结合具体工程实践给出超过 600 字的详尽分析与代码示例。", i)
		reply := fmt.Sprintf("## 第 %03d 章 系统渲染与缓存演进分析\n\n%s\n\n%s\n\n- 维度一：虚拟列表与块级懒挂载（回合 #%d，确保仅测量视口内极少数活跃块）。\n- 维度二：细粒度响应式信号与零整树重建（避免全局广播风暴）。\n- 维度三：宽度拖拽时的阅读锚点锁定与平滑文字重排。\n\n```go\nfunc renderRound%d(width float32) float32 {\n\treturn max(float32(320), min(width-48, 760))\n}\n```\n\n%s\n", i, para, para, i, i, para)
		msgs = append(msgs,
			llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: userText}}, Timestamp: now - int64((rounds-i)*2000+1000)},
			llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: reply}}, StopReason: llm.StopDone, Timestamp: now - int64((rounds-i)*2000)},
		)
	}
	return msgs
}

func generateHighResTestPNGs(tb testing.TB, dir string, count, w, h int) []string {
	tb.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		tb.Fatal(err)
	}
	// 先构造一个高质量渐变纹理模板，仅修改局部色块与标识像素以保持真实高分辨率 PNG 体积与解码开销。
	base := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := y * base.Stride
		gy := uint8((y * 255) / max(1, h-1))
		for x := 0; x < w; x++ {
			off := row + x*4
			base.Pix[off] = uint8((x * 255) / max(1, w-1))
			base.Pix[off+1] = gy
			base.Pix[off+2] = uint8((x + y) & 0xff)
			base.Pix[off+3] = 255
		}
	}
	paths := make([]string, count)
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	var buf bytes.Buffer
	for i := 0; i < count; i++ {
		c := color.NRGBA{R: uint8((i * 37) % 251), G: uint8((i * 71) % 251), B: uint8((i * 113) % 251), A: 255}
		for y := 0; y < 32 && y < h; y++ {
			for x := 0; x < 32 && x < w; x++ {
				base.SetNRGBA(x, y, c)
			}
		}
		buf.Reset()
		if err := enc.Encode(&buf, base); err != nil {
			tb.Fatal(err)
		}
		p := filepath.Join(dir, fmt.Sprintf("hi_res_%03d.png", i))
		if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
			tb.Fatal(err)
		}
		paths[i] = p
	}
	return paths
}

func seedPerfSession(h *perfHarness, title, cwd string, msgs []llm.Message) string {
	h.tb.Helper()
	ctx := context.Background()
	s, err := h.store.Create(ctx)
	if err != nil {
		h.tb.Fatal(err)
	}
	for _, m := range msgs {
		if err := h.store.Append(ctx, s.ID, m); err != nil {
			h.tb.Fatal(err)
		}
	}
	if title != "" {
		if s, err = h.store.Rename(ctx, s.ID, title); err != nil {
			h.tb.Fatal(err)
		}
	}
	list, err := h.store.List(ctx)
	if err != nil {
		h.tb.Fatal(err)
	}
	for i := range list {
		if list[i].ID == s.ID {
			list[i].CWD = cwd
		}
	}
	h.app.Sessions = list
	h.app.Signals.Notify()
	h.tester.Frame()
	h.app.sessions.OpenSession(s.ID)
	h.waitUntil("加载性能基准会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) > 0
	})
	h.settle()
	return s.ID
}

func buildLargePaperMarkdown(targetBytes int) string {
	var sb strings.Builder
	sb.Grow(targetBytes + 4096)
	sb.WriteString("# 五万字人性研究论文完整稿\n\n")
	sb.WriteString("这是一篇用于真实复现 150KB 长篇中文学术 Markdown 在右侧分屏预览中连续拖拽调宽与滚动重排的基准文档。\n\n")
	sec := 1
	for sb.Len() < targetBytes {
		fmt.Fprintf(&sb, "## 第 %d 章 人性概念的历史谱系与现代演进\n\n", sec)
		sb.WriteString("人类对自身本性的追问贯穿了轴心时代至今的思想史。无论是先秦儒家关于性善与性恶的辩难，还是古希腊哲学中理性灵魂与欲望灵魂的张力，抑或近代启蒙运动对自然状态与社会契约的推演，均在不断重塑我们对个体选择、共情能力、制度约束与道德责任的理解。\n\n")
		sb.WriteString("在当代神经科学、进化心理学与复杂社会系统的交叉视野下，人性不再被简化为单一静态本质，而是呈现为生物演化遗传、早期依恋经验、语言文化符号与技术媒介环境共同编织的动态适应结构。这一认识对现代组织治理、人工智能对齐以及人机协作界面设计都具有深远启发。\n\n")
		fmt.Fprintf(&sb, "- 论点 %d.1：个体理性在信息不对称与时间约束下呈现显著的启发式特征。\n", sec)
		fmt.Fprintf(&sb, "- 论点 %d.2：制度透明度与即时反馈机制能够稳定放大合作倾向并抑制短视博弈。\n", sec)
		fmt.Fprintf(&sb, "- 论点 %d.3：多尺度演化模型提示局部信任网络与宏观规范之间存在双向塑形。\n\n", sec)
		sec++
	}
	return sb.String()
}

func buildHeavyMixedImageMessages(h *perfHarness, workDir string, rounds int, imgPaths []string) []llm.Message {
	mediaDir := filepath.Join(h.dataDir, "session-media")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		h.tb.Fatal(err)
	}
	now := time.Now().UnixMilli()
	msgs := make([]llm.Message, 0, rounds*2)
	para := "结合多模态高清影像与系统遥测数据对当前渲染链路、显存带宽及交互平滑度进行深度复核，确保数十张高分辨率图混合超长文本时仍稳定维持 120fps。"
	imgCursor := 0
	nextImg := func() string {
		p := imgPaths[imgCursor%len(imgPaths)]
		imgCursor++
		return p
	}
	for i := 1; i <= rounds; i++ {
		uContent := []llm.Content{{Type: "text", Text: fmt.Sprintf("第 %02d 轮多图核查：请对比以下高清截图与架构文档并给出详细分析。", i)}}
		if i%2 == 1 {
			src := nextImg()
			rel := fmt.Sprintf("uimg_%03d.png", i)
			if raw, err := os.ReadFile(src); err == nil {
				_ = os.WriteFile(filepath.Join(mediaDir, rel), raw, 0o644)
			}
			uContent = append(uContent, llm.Content{Type: "image", Path: rel, Name: rel, MediaType: "image/png"})
		}
		mdImg := filepath.Base(nextImg())
		toolImg := nextImg()
		reply := fmt.Sprintf("### 第 %02d 节 多图与长文混合分析\n\n%s\n\n![高清参考图 %d](%s)\n\n%s\n", i, para, i, mdImg, para)
		aContent := []llm.Content{
			{Type: "text", Text: reply},
			{Type: "tool_use", ID: fmt.Sprintf("tc-%d", i), Name: "inspect_frame", Input: []byte(`{"step":1}`)},
		}
		tRes := llm.Message{
			Role: llm.RoleUser,
			Content: []llm.Content{{
				Type:      "tool_result",
				ToolUseID: fmt.Sprintf("tc-%d", i),
				Name:      "inspect_frame",
				Result:    fmt.Sprintf("已生成分析帧 %d", i),
				Images:    []llm.Content{{Type: "image", Path: toolImg, Name: filepath.Base(toolImg), MediaType: "image/png"}},
			}},
			Timestamp: now - int64((rounds-i)*3000+500),
		}
		msgs = append(msgs,
			llm.Message{Role: llm.RoleUser, Content: uContent, Timestamp: now - int64((rounds-i)*3000+2000)},
			llm.Message{Role: llm.RoleAssistant, Content: aContent, StopReason: llm.StopToolUse, Timestamp: now - int64((rounds-i)*3000+1000)},
			tRes,
			llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: reply}}, StopReason: llm.StopDone, Timestamp: now - int64((rounds-i)*3000)},
		)
	}
	return msgs
}

func runSuperLongContextScroll120(tb testing.TB) frameLatencyStats {
	tb.Helper()
	h := newPerfHarness(tb, 1360, 820)
	msgs := buildSuperLongContextMessages(160) // ≥ 160 轮、≥ 32 万字节超长上下文
	seedPerfSession(h, "160轮超长上下文基准", tb.TempDir(), msgs)

	v := h.app.CurrentView()
	vp := h.app.TranscriptViewportFor(h.app.ActivePane(), v)
	listRect := vp.SelQuote.ListRect
	if listRect.W <= 0 || listRect.H <= 0 {
		listRect = ui.Rect{X: 300, Y: 100, W: 800, H: 600}
	}
	pt := ui.Point{X: listRect.X + listRect.W*0.5, Y: listRect.Y + listRect.H*0.5}
	initListEl := vp.ListEl
	if initListEl == nil {
		tb.Fatal("对话列表元素未挂载")
	}

	// 完整预热一轮往返滚屏，使冷启动 Tester 的字形图集达到生产常驻稳态（符合 benchmark-checklist Q2）。
	for i := 0; i < 120; i++ {
		dy := float32(-90)
		if i >= 60 {
			dy = 90
		}
		h.tester.Scroll(pt, 0, dy)
		h.drain()
		h.tester.Frame()
	}

	samples := make([]time.Duration, 0, 120)
	var movedSteps int
	for i := 0; i < 120; i++ {
		dy := float32(-90)
		if i >= 60 {
			dy = 90
		}
		beforeY := vp.ScrollState.Y()
		t0 := time.Now()
		h.tester.Scroll(pt, 0, dy)
		h.drain()
		h.tester.Frame()
		samples = append(samples, time.Since(t0))
		if math.Abs(float64(vp.ScrollState.Y()-beforeY)) > 0.5 {
			movedSteps++
		}
		if vp.ListEl != initListEl {
			tb.Fatalf("第 %d 帧滚动期间重建了对话流 ui.List", i)
		}
	}
	if movedSteps < 80 {
		tb.Fatalf("滚动基准空测告警：120 步仅有效移动 %d 步 (y=%.1f maxY=%.1f)", movedSteps, vp.ScrollState.Y(), vp.ScrollState.MaxY())
	}
	return computeFrameStats(samples)
}

func runHeavyHighResImagesScroll120(tb testing.TB) frameLatencyStats {
	tb.Helper()
	h := newPerfHarness(tb, 1360, 820)
	workDir := tb.TempDir()
	imgPaths := generateHighResTestPNGs(tb, workDir, 60, 1600, 1200)
	msgs := buildHeavyMixedImageMessages(h, workDir, 30, imgPaths) // 60+ 张高清图（用户气泡 + 工具结果 + Markdown 内嵌）
	seedPerfSession(h, "60张高清图混合滚屏基准", workDir, msgs)

	// 等待后台图片解码达到稳态（连续多拍 revision/缓存不再增长），避免测到冷启动盘 I/O 噪声。
	waitImagesSettled := func(maxWait, interval time.Duration, stableTicks int) {
		tick := time.NewTicker(interval)
		defer tick.Stop()
		deadline := time.After(maxWait)
		prevRev := h.app.Composer.Md.ImageRevision()
		prevLen := h.app.Composer.MediaBitmaps.Len()
		stable := 0
		for {
			select {
			case <-tick.C:
				h.drain()
				h.tester.Frame()
				rev := h.app.Composer.Md.ImageRevision()
				curLen := h.app.Composer.MediaBitmaps.Len()
				if rev == prevRev && curLen == prevLen && (rev > 0 || curLen > 0) {
					stable++
					if stable >= stableTicks {
						return
					}
				} else {
					prevRev, prevLen, stable = rev, curLen, 0
				}
			case <-deadline:
				h.drain()
				h.tester.Frame()
				return
			}
		}
	}
	waitImagesSettled(3*time.Second, 10*time.Millisecond, 6)

	v := h.app.CurrentView()
	vp := h.app.TranscriptViewportFor(h.app.ActivePane(), v)
	listRect := vp.SelQuote.ListRect
	pt := ui.Point{X: listRect.X + listRect.W*0.5, Y: listRect.Y + listRect.H*0.5}
	initListEl := vp.ListEl

	// 先滚完一轮完整往返以完成全部可见图与字形图集的稳态加载，校验缓存驻留无反复淘汰。
	for i := 0; i < 120; i++ {
		dy := float32(-85)
		if i >= 60 {
			dy = 85
		}
		h.tester.Scroll(pt, 0, dy)
		h.drain()
		h.tester.Frame()
	}
	waitImagesSettled(2*time.Second, 5*time.Millisecond, 6)
	mdImgRevBefore := h.app.Composer.Md.ImageRevision()
	cacheLenBefore := h.app.Composer.MediaBitmaps.Len()

	samples := make([]time.Duration, 0, 120)
	movedSteps := 0
	for i := 0; i < 120; i++ {
		dy := float32(-85)
		if i >= 60 {
			dy = 85
		}
		beforeY := vp.ScrollState.Y()
		t0 := time.Now()
		h.tester.Scroll(pt, 0, dy)
		h.drain()
		h.tester.Frame()
		samples = append(samples, time.Since(t0))
		if math.Abs(float64(vp.ScrollState.Y()-beforeY)) > 0.5 {
			movedSteps++
		}
		if vp.ListEl != initListEl {
			tb.Fatalf("第 %d 帧多图滚屏期间重建了 ui.List", i)
		}
	}
	if movedSteps < 60 {
		tb.Fatalf("多图滚屏空测告警：120 步仅有效移动 %d 步 (y=%.1f maxY=%.1f)", movedSteps, vp.ScrollState.Y(), vp.ScrollState.MaxY())
	}
	if revAfter := h.app.Composer.Md.ImageRevision(); revAfter != mdImgRevBefore {
		tb.Fatalf("多图滚屏稳态不应发生 Markdown 图片缓存淘汰重解: beforeRev=%d afterRev=%d", mdImgRevBefore, revAfter)
	}
	if cacheLenAfter := h.app.Composer.MediaBitmaps.Len(); cacheLenAfter < cacheLenBefore {
		tb.Fatalf("多图滚屏稳态不应淘汰缩略图缓存: before=%d after=%d", cacheLenBefore, cacheLenAfter)
	}
	return computeFrameStats(samples)
}

func runHeavyDragResize120(tb testing.TB) (frameLatencyStats, float32, float32) {
	tb.Helper()
	h := newPerfHarness(tb, 1360, 820)
	workDir := tb.TempDir()
	imgPaths := generateHighResTestPNGs(tb, workDir, 50, 1440, 1080)
	msgs := buildHeavyMixedImageMessages(h, workDir, 30, imgPaths)
	seedPerfSession(h, "5万字论文分屏拖拽基准", workDir, msgs)

	paperPath := filepath.Join(workDir, "人性研究论文.md")
	paperText := buildLargePaperMarkdown(165 * 1024)
	if err := os.WriteFile(paperPath, []byte(paperText), 0o644); err != nil {
		tb.Fatal(err)
	}
	panelpreview.OpenFilePreview(&h.app.App, &h.app.panels.preview, paperPath)
	h.waitUntil("加载 165KB Markdown 预览", func() bool {
		tab, ok := h.app.panelCtrl.ActiveTab()
		if !ok || tab.Kind != string(state.PanelPreview) {
			return false
		}
		h.tester.Frame()
		return h.tester.HasText("第 1 章 人性概念的历史谱系与现代演进")
	})
	h.settle()

	// 先将右侧预览与中栏对话流都滚动到中段历史阅读位置，准备测量拖拽过程中的锚点漂移！
	previewRect := h.panelRect()
	previewPt := ui.Point{X: previewRect.X + previewRect.W*0.5, Y: previewRect.Y + previewRect.H*0.5}
	for i := 0; i < 18; i++ {
		h.tester.Scroll(previewPt, 0, 110)
		h.tester.Frame()
	}
	v := h.app.CurrentView()
	vp := h.app.TranscriptViewportFor(h.app.ActivePane(), v)
	chatRect := vp.SelQuote.ListRect
	chatPt := ui.Point{X: chatRect.X + chatRect.W*0.5, Y: chatRect.Y + chatRect.H*0.5}
	for i := 0; i < 10; i++ {
		h.tester.Scroll(chatPt, 0, -90)
		h.tester.Frame()
	}
	h.settle()

	// 查找右侧当前视口内最靠上的章节标题并将其滚至视口顶部，使其成为 ResizeScrollAnchor 锁定的真实顶部阅读锚点。
	anchorHeading := ""
	var anchorInitY float32
	bestTop := float32(1e9)
	for sec := 1; sec <= 80; sec++ {
		title := fmt.Sprintf("第 %d 章 人性概念的历史谱系与现代演进", sec)
		if r, ok := h.tester.Find(title); ok && r.X >= previewRect.X-4 && r.Y >= previewRect.Y+40 && r.Y < previewRect.Y+previewRect.H-80 && r.Y < bestTop {
			bestTop = r.Y
			anchorHeading = title
			anchorInitY = r.Y
		}
	}
	if anchorHeading != "" {
		if extra := anchorInitY - (previewRect.Y + 60); extra > 20 {
			h.tester.Scroll(previewPt, 0, extra)
			h.settle()
			if r, ok := h.tester.Find(anchorHeading); ok {
				anchorInitY = r.Y
			}
		}
	}
	// 中栏历史阅读锚点
	chatAnchorText := ""
	var chatAnchorInitY float32
	bestChatTop := float32(1e9)
	for round := 1; round <= 30; round++ {
		title := fmt.Sprintf("第 %02d 节 多图与长文混合分析", round)
		if r, ok := h.tester.Find(title); ok && r.X < previewRect.X && r.Y >= chatRect.Y+30 && r.Y < chatRect.Y+chatRect.H-140 && r.Y < bestChatTop {
			bestChatTop = r.Y
			chatAnchorText = title
			chatAnchorInitY = r.Y
		}
	}

	initShell := h.app.panelCtrl.PanelHandle()
	initChatList := vp.ListEl
	startX := previewRect.X
	dragY := previewRect.Y + previewRect.H*0.5
	if startX <= 10 {
		tb.Fatalf("右侧面板尚未布局完成: rect=%+v", previewRect)
	}

	samples := make([]time.Duration, 0, 120)
	var maxPreviewDrift, maxChatDrift float32
	checkAnchors := func(step int) {
		if h.app.panelCtrl.PanelHandle() != initShell {
			tb.Fatalf("第 %d 帧拖拽调宽重建了 panel-shell", step)
		}
		if vp.ListEl != initChatList {
			tb.Fatalf("第 %d 帧拖拽调宽重建了中栏 ui.List", step)
		}
		if anchorHeading != "" {
			if r, ok := h.tester.Find(anchorHeading); ok {
				if d := float32(math.Abs(float64(r.Y - anchorInitY))); d > maxPreviewDrift {
					maxPreviewDrift = d
				}
			} else {
				maxPreviewDrift = max(maxPreviewDrift, 999)
			}
		}
		if chatAnchorText != "" {
			if r, ok := h.tester.Find(chatAnchorText); ok {
				if d := float32(math.Abs(float64(r.Y - chatAnchorInitY))); d > maxChatDrift {
					maxChatDrift = d
				}
			} else {
				maxChatDrift = max(maxChatDrift, 999)
			}
		}
	}

	// 前 80 步：大幅往复拖拽右侧 165KB Markdown 预览分割线（同步联动中栏与右侧预览换行重排）。
	h.tester.Press(ui.Point{X: startX, Y: dragY}, 0)
	h.tester.Frame()
	for i := 0; i < 80; i++ {
		phase := float64(i) / 20.0 * math.Pi
		dx := float32(math.Sin(phase) * 140.0)
		t0 := time.Now()
		h.tester.MoveTo(ui.Point{X: startX + dx, Y: dragY})
		h.drain()
		h.tester.Frame()
		samples = append(samples, time.Since(t0))
		checkAnchors(i)
	}
	h.tester.Release(ui.Point{X: startX, Y: dragY})
	h.settle()

	// 后 40 步：大幅往复拖拽左侧边栏分割线（同步重排侧栏、中栏 50 图长对话与右侧面板）。
	sideX := h.app.Prefs.SidebarWidth
	if sideX <= 0 {
		sideX = 248
	}
	h.tester.Press(ui.Point{X: sideX, Y: dragY}, 0)
	h.tester.Frame()
	for i := 0; i < 40; i++ {
		phase := float64(i) / 10.0 * math.Pi
		dx := float32(math.Sin(phase) * 60.0)
		t0 := time.Now()
		h.tester.MoveTo(ui.Point{X: sideX + dx, Y: dragY})
		h.drain()
		h.tester.Frame()
		samples = append(samples, time.Since(t0))
		checkAnchors(80 + i)
	}
	h.tester.Release(ui.Point{X: sideX, Y: dragY})
	h.settle()
	return computeFrameStats(samples), maxPreviewDrift, maxChatDrift
}

func BenchmarkSuperLongContextScroll120FPS(b *testing.B) {
	var last frameLatencyStats
	for range b.N {
		last = runSuperLongContextScroll120(b)
	}
	b.ReportMetric(last.avgMS, "avg_ms/frame")
	b.ReportMetric(last.p95MS, "p95_ms/frame")
	b.ReportMetric(last.maxMS, "max_ms/frame")
}

func BenchmarkHeavyHighResImagesScroll120FPS(b *testing.B) {
	var last frameLatencyStats
	for range b.N {
		last = runHeavyHighResImagesScroll120(b)
	}
	b.ReportMetric(last.avgMS, "avg_ms/frame")
	b.ReportMetric(last.p95MS, "p95_ms/frame")
	b.ReportMetric(last.maxMS, "max_ms/frame")
}

func BenchmarkHeavyContextAndImagesDragResize120FPS(b *testing.B) {
	var last frameLatencyStats
	var pDrift, cDrift float32
	for range b.N {
		last, pDrift, cDrift = runHeavyDragResize120(b)
	}
	b.ReportMetric(last.avgMS, "avg_ms/frame")
	b.ReportMetric(last.p95MS, "p95_ms/frame")
	b.ReportMetric(last.maxMS, "max_ms/frame")
	b.ReportMetric(float64(pDrift), "preview_drift_px")
	b.ReportMetric(float64(cDrift), "chat_drift_px")
}
