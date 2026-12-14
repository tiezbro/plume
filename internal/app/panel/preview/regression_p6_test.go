// regression_p6_test.go 回归测试 Phase P6 预览器改造：单窗格零克隆挂载下的跳行高亮淡出、跳行选区、刷新保滚位与 PDF 降级位图响应。
package preview

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/ui/tokens/theme"
)

func assertP6ReactiveClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现视图/绑定内非法写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

func TestPreviewP6EditorThreeFixesAndPDFBitmapKey(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "sample.go")
	var b strings.Builder
	for i := 1; i <= 80; i++ {
		fmt.Fprintf(&b, "line_%02d := %d\n", i, i)
	}
	content := b.String()
	if err := os.WriteFile(filePath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	ed := &editor.State{
		Buffer:   buildPreviewEditorBuffer(filePath, content),
		ReadOnly: true,
	}
	st := &TabState{
		Path:       filePath,
		RelPath:    "sample.go",
		Mode:       ModeCode,
		Text:       content,
		Ed:         ed,
		RevealLine: 5,
	}
	a := &state.App{}
	h := &Host{
		PlumeEditorTheme: func(p theme.Palette, bg s.Color) *editor.Theme { return &editor.Theme{} },
	}
	h.setTabState(11, st)
	ref := statewf.PanelTabRef{ID: 11, Kind: string(state.PanelPreview)}

	lightPal := theme.Compute(false, theme.AccentBlue, 0.5)
	darkPal := theme.Compute(true, theme.AccentBlue, 0.5)
	var palSig *ui.Signal[theme.Palette]

	tt := ui.NewTesterWith(func() {
		palSig = ui.NewSignal(lightPal)
		theme.Bind(palSig)
		ui.Current().Root().Style(s.Background(theme.ColorOf(palSig, func(cur theme.Palette) s.Color { return cur.Shell })))
		BuildPreviewPane(a, h, ref)
	}, 640, 480, ui.TesterOptions{ReduceMotion: false})
	tt.Frame()

	// 1. 跳行高亮应直接作用于活跃挂载的 st.Ed（零克隆隔离），并在停留期后平滑淡出并最终清零。
	if len(st.Ed.LineBackgrounds) != 1 || st.Ed.LineBackgrounds[0].First != 4 {
		t.Fatalf("首帧应在活跃 st.Ed 上设置第 5 行（索引 4）高亮，got=%+v", st.Ed.LineBackgrounds)
	}
	initAlpha := st.Ed.LineBackgrounds[0].Color.A
	if initAlpha <= 0 {
		t.Fatalf("初始跳行高亮 alpha 应大于 0，got=%v", initAlpha)
	}
	// 推进到淡出中途（1400ms 停留 + 180ms 淡出）：高亮透明度应明显衰减。
	tt.Advance(1580 * time.Millisecond)
	if len(st.Ed.LineBackgrounds) != 1 || st.Ed.LineBackgrounds[0].Color.A >= initAlpha {
		t.Fatalf("淡出中途 st.Ed 高亮 alpha 应衰减：init=%v cur=%+v", initAlpha, st.Ed.LineBackgrounds)
	}
	// 推进超过总时长（1400+360ms）：高亮应彻底清除。
	tt.Advance(300 * time.Millisecond)
	if st.RevealLine != 0 || len(st.Ed.LineBackgrounds) != 0 {
		t.Fatalf("淡出结束后应清空 RevealLine 与 LineBackgrounds：line=%d bgs=%+v", st.RevealLine, st.Ed.LineBackgrounds)
	}

	// 2. jumpEditorToLine 跳行选区直接作用于活跃挂载的 st.Ed。
	jumpEditorToLine(st.Ed, content, 20)
	if got := st.Ed.SelectedText(); got != "line_20 := 20" {
		t.Fatalf("jumpEditorToLine(20) 应选中第 20 行内容，got=%q", got)
	}

	// 3. 刷新前 capturePreviewScroll 能从真实挂载的 st.Ed 捕获非零滚动位。
	st.Ed.SetScrollY(240)
	tt.Frame()
	if st.Ed.ScrollY() <= 0 {
		t.Fatalf("挂载后的 st.Ed 应保持非零 ScrollY，got=%v", st.Ed.ScrollY())
	}
	capturePreviewScroll(st)
	if st.PendingScrollY <= 0 {
		t.Fatalf("capturePreviewScroll 应捕获活跃 st.Ed 的非零滚动位，got=%v", st.PendingScrollY)
	}

	// 4. PDF 降级首页位图就绪后，previewBodyKey 因包含 hasBitmap 立刻从占位切换到位图渲染。
	st.Mode = ModePDF
	st.PdfWebViewFailed = true
	st.Bitmap = nil
	a.Signals.Notify(kit.DomainPanel)
	tt.Frame()
	keyBefore := previewBodyKey{
		mode: st.Mode, contentGen: st.ContentGen, showSource: st.ShowSource,
		pdfFailed: st.PdfWebViewFailed, hasBitmap: st.Bitmap != nil,
	}
	if keyBefore.hasBitmap {
		t.Fatal("位图未就绪前 hasBitmap 应为 false")
	}
	st.Bitmap = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 32, 32)))
	st.ImgW, st.ImgH = 32, 32
	a.Signals.Notify(kit.DomainPanel)
	tt.Frame()
	keyAfter := previewBodyKey{
		mode: st.Mode, contentGen: st.ContentGen, showSource: st.ShowSource,
		pdfFailed: st.PdfWebViewFailed, hasBitmap: st.Bitmap != nil,
	}
	if !keyAfter.hasBitmap || keyAfter == keyBefore {
		t.Fatal("PDF 降级位图就绪后 previewBodyKey.hasBitmap 应变化触发位图重绘")
	}

	// 5. 切深色主题原地响应且零响应式诊断违规。
	palSig.Set(darkPal)
	tt.Frame()
	assertP6ReactiveClean(t, tt)
}
