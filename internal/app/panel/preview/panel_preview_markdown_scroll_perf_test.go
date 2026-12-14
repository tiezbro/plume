// panel_preview_markdown_scroll_perf_test.go 验证 150KB 超大中英文混排+多代码块 Markdown 预览高速首次滚动与 chunk 配置策略。
package preview

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/ui/tokens/theme"
)

func buildLargeMixedMarkdownFixture(targetBytes int) string {
	var sb strings.Builder
	sb.Grow(targetBytes + 4096)
	sb.WriteString("# 超大中英文混排与多代码块技术白皮书\n\n")
	sb.WriteString("本文档包含密集的 **中英文混排**、`行内代码标识符`、[参考链接](https://plume.dev/spec) 与多语言高亮代码块，用于复现 150KB Markdown 预览高速首次滚动下的 CoreText/ICU 断行压力。\n\n")
	sec := 1
	for sb.Len() < targetBytes {
		fmt.Fprintf(&sb, "## 第 %d 节 渲染管线与虚拟化布局策略（Section %d）\n\n", sec, sec)
		sb.WriteString("在高刷 120Hz 桌面端渲染链路中，**CoreText** 在遇到包含 `ui.Spans` 富文本样式、中文标点符号（“引号”、顿号与破折号——）或行内代码芯片的段落时，会跳过纯拉丁 `wrapKept` 快路径并触发 `CTTypesetterSuggestLineBreak` 与 ICU `ubrk_open` 断行计算。\n\n")
		sb.WriteString("```go\n")
		fmt.Fprintf(&sb, "// DispatchFramePipeline_%d 模拟长行高亮代码与中英文注释混合的真实技术文档代码块\n", sec)
		sb.WriteString("func DispatchFramePipeline(ctx context.Context, viewportHeight, scrollDelta float32, chunks []BlockChunk) (mounted int, elapsed time.Duration) {\n")
		sb.WriteString("\tstart := time.Now()\n")
		sb.WriteString("\tfor idx, ch := range chunks {\n")
		sb.WriteString("\t\tif float32(idx)*72.0+scrollDelta >= -viewportHeight*0.5 && float32(idx)*72.0 <= viewportHeight*1.5 {\n")
		sb.WriteString("\t\t\tmounted += len(ch.BlockIndices) // 统计当前帧进入视口与 overscan 缓冲区的块数\n")
		sb.WriteString("\t\t}\n")
		sb.WriteString("\t}\n")
		sb.WriteString("\treturn mounted, time.Since(start)\n")
		sb.WriteString("}\n```\n\n")
		fmt.Fprintf(&sb, "- 要点 %d.1：合理控制 **Overscan** 预挂缓冲，避免高速滚屏单帧集中冷启动过多未排版 chunk。\n", sec)
		fmt.Fprintf(&sb, "- 要点 %d.2：在超大文档下为代码块保留横向滚动而非强制 `WrapCode` 软折行，显著降低 `ui.Spans` 断行尖刺。\n", sec)
		fmt.Fprintf(&sb, "- 要点 %d.3：同时保持 `ChunkCount >= 120` 以维持拖拽调宽时的 120fps 局部重排与精准阅读锚点。\n\n", sec)
		sec++
	}
	return sb.String()
}

func TestLargeMarkdownPreviewFastFirstScrollAndStrategy(t *testing.T) {
	doc := buildLargeMixedMarkdownFixture(155 * 1024)
	prep := preparePreviewMarkdown(doc)
	if prep == nil {
		t.Fatal("155KB Markdown 必须生成分块 PreparedDocument")
	}
	if prep.ChunkCount() < 120 {
		t.Fatalf("155KB Markdown 必须维持细粒度切块 (>=120) 以保障 120fps 拖拽锚定，实际=%d", prep.ChunkCount())
	}

	a := &state.App{}
	h := &Host{}
	st := &TabState{
		Path:       "/tmp/large_spec_155kb.md",
		RelPath:    "large_spec_155kb.md",
		Mode:       ModeMarkdown,
		Text:       doc,
		SizeBytes:  int64(len(doc)),
		MdPrepared: prep,
		ContentGen: 1,
	}
	h.setTabState(7, st)
	ref := statewf.PanelTabRef{ID: 7, Kind: string(state.PanelPreview)}

	p := theme.Compute(false, s.Hex("#339cff"), 0.5)
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildPreviewPane(a, h, ref)
		})
	}, 640, 760)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	// 模拟高速首次滚动 180 帧，记录每帧 wall-clock 耗时分布。
	scrollPt := ui.Point{X: 320, Y: 420}
	const frames = 180
	samples := make([]float64, 0, frames)
	over16 := 0
	for i := 0; i < frames; i++ {
		t0 := time.Now()
		tester.Scroll(scrollPt, 0, 260)
		tester.Frame()
		ms := float64(time.Since(t0)) / float64(time.Millisecond)
		samples = append(samples, ms)
		if ms >= 16.67 {
			over16++
		}
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	sum := 0.0
	for _, v := range sorted {
		sum += v
	}
	avg := sum / float64(len(sorted))
	p50 := sorted[len(sorted)/2]
	p95 := sorted[min(len(sorted)-1, int(float64(len(sorted))*0.95))]
	maxMS := sorted[len(sorted)-1]
	t.Logf("LargeMarkdown155KBFirstScroll(chunks=%d, wrapCode=%v): avg=%.2fms p50=%.2fms p95=%.2fms max=%.2fms over16.67ms=%d/%d scrollY=%.0f",
		prep.ChunkCount(), st.Md.WrapCode, avg, p50, p95, maxMS, over16, frames, st.ScrollState.Y())

	if st.ScrollState.Y() < 4000 {
		t.Fatalf("高速首次滚动 180 帧应产生显著真实位移，实际 scrollY=%.1f", st.ScrollState.Y())
	}
	if st.Md.WrapCode {
		t.Fatal("155KB 超大 Markdown 预览应关闭强制代码块软折行以避开 CoreText/ICU 断行尖刺")
	}
	if !previewMarkdownWrapCode(12*1024) || previewMarkdownWrapCode(155*1024) {
		t.Fatal("Markdown WrapCode 分级策略异常：常规文档应保持软折行，超大文档应切横向滚动")
	}
	if previewMarkdownOverscan(12*1024) < 2 || previewMarkdownOverscan(155*1024) < 3 {
		t.Fatalf("Markdown Overscan 预挂余量不足：small=%d large=%d", previewMarkdownOverscan(12*1024), previewMarkdownOverscan(155*1024))
	}
	assertPreviewSignalHygiene(t, tester)
}
