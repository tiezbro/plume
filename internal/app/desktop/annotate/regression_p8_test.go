// regression_p8_test.go 回归测试 Phase P8 批注视图文本聚焦期卸载快捷键（绝不吞 Backspace/方向键）与响应式主题/文案。
package annotate

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	eng "plume/internal/ui/engines/annotate"
	"plume/internal/ui/tokens/theme"
)

func writeLargeSamplePNGFile(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, color.NRGBA{R: 220, G: 225, B: 235, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write png: %v", err)
	}
}

func TestP8AnnotateShortcutsUnmountedWhileTextFocused(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "sample.png")
	writeLargeSamplePNGFile(t, imgPath, 240, 160)

	h := &Host{MediaDir: func() string { return dir }}
	Open(h, imgPath, true, "sess-1")
	sess := Active(h)

	palSig := ui.NewSignal(theme.Compute(false, s.RGB(59, 130, 246), 0.6))
	tester := ui.NewTester(func() {
		theme.Bind(palSig)
		BuildOverlay(h)
	}, 900, 640)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 1. 挂载后新增并聚焦文字输入框（编字态）：按 Backspace 必须送入输入框删掉末尾字符而非被全局 Shortcut 吞掉或删掉整个文字框。
	added := sess.Doc.AddItem(eng.Item{
		Kind:      eng.ToolText,
		Text:      "abc",
		TextWidth: 24,
		Start:     eng.Point{X: 12, Y: 12},
	})
	sess.Doc.SelectedID = added.ID
	sess.Canvas.SyncTextSelection(sess.Doc)
	sess.Canvas.FocusText()
	tester.Frame()
	tester.Frame()

	origX := sess.Doc.FindItem(added.ID).Start.X
	tester.Key(0, ui.KeyBackspace)
	tester.Frame()
	if len(sess.Doc.Items) != 1 {
		t.Fatalf("编字态按 Backspace 不得删除画布文字框，items=%d", len(sess.Doc.Items))
	}
	if sess.Canvas.TextDraft != "ab" {
		t.Fatalf("编字态按 Backspace 应正常删字（不得被全局快捷键吞掉），got TextDraft=%q want=%q", sess.Canvas.TextDraft, "ab")
	}

	// 编字态按左方向键不得微调图形坐标。
	tester.Key(0, ui.KeyLeft)
	tester.Frame()
	if gotX := sess.Doc.FindItem(added.ID).Start.X; gotX != origX {
		t.Fatalf("编字态按方向键不得触发图形微调：origX=%.1f gotX=%.1f", origX, gotX)
	}

	// 2. 按 Esc 仅退出文字编辑态，不关闭标注模态窗；随后方向键微调与 Backspace 删除恢复生效。
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if !HasOpen(h) || sess.Canvas.TextFocused() {
		t.Fatalf("编字态按 Esc 应仅失焦文字框并保持标注打开：open=%v focused=%v", HasOpen(h), sess.Canvas.TextFocused())
	}
	tester.Key(0, ui.KeyRight)
	tester.Frame()
	if gotX := sess.Doc.FindItem(added.ID).Start.X; gotX <= origX {
		t.Fatalf("退焦后方向键应恢复微调选中图形：origX=%.1f gotX=%.1f", origX, gotX)
	}

	// 3. 切换语言与主题时标题与按钮实时更新且零响应式违规。
	palSig.Set(theme.Compute(true, s.RGB(59, 130, 246), 0.6))
	tester.SetLocale("en")
	tester.Frame()
	if !tester.HasText(locales.In("en").AnnotateTitle()) {
		t.Fatalf("切换英文后批注标题应更新为 %q，texts=%q", locales.In("en").AnnotateTitle(), tester.Texts())
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("Untracked=%v", u)
	}
	if st := tester.StaticEffects(); len(st) > 0 {
		t.Fatalf("StaticEffects=%v", st)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("OwnedWrites=%v", ow)
	}
}
