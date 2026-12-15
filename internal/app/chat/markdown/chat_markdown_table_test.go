package markdown

import (
	"image"
	"math"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	uimd "plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

func colorDiffMax(aR, aG, aB, bR, bG, bB uint8) int {
	dr := int(aR) - int(bR)
	if dr < 0 {
		dr = -dr
	}
	dg := int(aG) - int(bG)
	if dg < 0 {
		dg = -dg
	}
	db := int(aB) - int(bB)
	if db < 0 {
		db = -db
	}
	return max(dr, max(dg, db))
}

// countBottomStripThumbPixels 统计表格底边内侧滑块带（严格位于 1px 底边框上方 2..7px）与背景色显著不同的像素数，
// 用于在真渲染图像上直接判定底部横向滚动条滑块是否绘制。
func countBottomStripThumbPixels(img *image.RGBA, tblRect ui.Rect, bg s.Color) int {
	b := img.Bounds()
	x0 := max(b.Min.X, int(math.Round(float64(tblRect.X+12))))
	x1 := min(b.Max.X, int(math.Round(float64(tblRect.X+tblRect.W-12))))
	y0 := max(b.Min.Y, int(math.Round(float64(tblRect.Y+tblRect.H-8))))
	y1 := min(b.Max.Y, int(math.Round(float64(tblRect.Y+tblRect.H-2))))
	count := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			off := img.PixOffset(x, y)
			if colorDiffMax(img.Pix[off], img.Pix[off+1], img.Pix[off+2], bg.R, bg.G, bg.B) >= 12 {
				count++
			}
		}
	}
	return count
}

func tableWrapRectFromHost(hostRect ui.Rect) ui.Rect {
	// hostEl 内边距为 16px，wrapBox 外边距为 Margin(2, 0)。
	return ui.Rect{
		X: hostRect.X + 16,
		Y: hostRect.Y + 18,
		W: hostRect.W - 32,
		H: hostRect.H - 36,
	}
}

// TestMarkdownTableHorizontalScrollThumbWrapModeAndDrag 回归验证云舟 #17：
// 1. 宽 Markdown 表格在单行横滚模式下显示底部横向滚动条，且可直接在 Selectable 宿主内拖拽滚动；
// 2. 切入折行模式且无真实横向溢出时，底边横向滚动条彻底隐藏（不再残留拖不动的幽灵滚动条）；
// 3. 切回单行横滚模式后，横滚条恢复显示并可继续拖拽。
func TestMarkdownTableHorizontalScrollThumbWrapModeAndDrag(t *testing.T) {
	tblMD := strings.Join([]string{
		"| 任务 ID | 角色 | 任务 | 产出 |",
		"| --- | --- | --- | --- |",
		"| `sa-746e8c8798fd` | @explore | 普查 internal/app/chat/ 的手写文件数、行数余量、单包文件数、非法跨域 import | 表格 + 文件:行 依据 |",
		"| `sa-16e2a186fcf5` | @verify | 实跑 make check-fast L1 门禁 | 逐项 PASS/FAIL + 失败原文 + 耗时 |",
	}, "\n")

	sv := &state.SessionView{
		Id: "sess-tbl-thumb",
		Messages: []*state.ChatMessage{
			{Id: 101, Seq: 1, Mine: false, Text: tblMD, Done: true},
		},
	}
	app := &state.App{
		CurrentID: "sess-tbl-thumb",
		Sessions:  []session.Summary{{ID: "sess-tbl-thumb", CWD: "/tmp/proj"}},
		Views:     map[string]*state.SessionView{"sess-tbl-thumb": sv},
	}
	cp := app.EnsurePanes().Primary
	cp.SessionID = "sess-tbl-thumb"
	pal := kit.PlumePalette(true, s.RGB(51, 156, 255), 0.5)

	var opts *uimd.Options
	var hostEl ui.Element
	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Current().Root().Style(s.Background(pal.Shell))
			opts = OptionsForPane(app, nil, cp, pal, "/tmp/proj", 101, KindReply)
			hostEl = ui.Column().Style(s.Width(520), s.Padding(16)).Selectable()
			hostEl.Children(func() {
				uimd.View(tblMD, opts).Key("tbl-thumb-md")
			})
		})
	}, 600, 420)
	tt.Frame()
	tt.Frame()

	tableKey := formatTableKey(cp.ID, "sess-tbl-thumb", 101, 0)
	rt := lookupTableRuntime(tableKey, 101, opts)
	if maxX := ui.Untrack(rt.scroll.MaxX); maxX <= 20 {
		t.Fatalf("默认单行横滚态应存在横向溢出，实际 MaxX=%.1f", maxX)
	}

	tblRect := tableWrapRectFromHost(hostEl.Bounds())
	// 表格块会延迟挂载，表头仍应采用正文所在的深色作用域。
	header := tt.Image().RGBAAt(int(tblRect.X)+8, int(tblRect.Y)+8)
	wantHeader := pal.Card.Mix(pal.Ink, 0.02)
	if colorDiffMax(header.R, header.G, header.B, wantHeader.R, wantHeader.G, wantHeader.B) > 2 {
		t.Fatalf("深色表头底色不符：实际 %v，期望 %v", header, wantHeader)
	}

	// 1. 悬停表格：单行横滚态底边应渲染横向滚动条滑块，且按住拖拽可驱动 ScrollState.X 增长。
	tt.MoveTo(ui.Point{X: tblRect.X + 40, Y: tblRect.Y + tblRect.H/2})
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	if px := countBottomStripThumbPixels(tt.Image(), tblRect, pal.Shell); px < 40 {
		t.Fatalf("单行横滚态悬停时表格底边应绘制横向滚动条滑块，实际像素数=%d", px)
	}

	dragStart := ui.Point{X: tblRect.X + 36, Y: tblRect.Y + tblRect.H - 4}
	dragEnd := ui.Point{X: dragStart.X + 120, Y: dragStart.Y}
	tt.Press(dragStart, 0)
	tt.MoveTo(dragEnd)
	tt.Release(dragEnd)
	tt.Frame()
	if gotX := ui.Untrack(rt.scroll.X); gotX <= 20 {
		t.Fatalf("单行横滚态拖拽底部滚动条后 ScrollState.X 应正向滚动，实际 %.1f", gotX)
	}

	// 2. 点击右上角自动换行按钮切入折行模式：无横向溢出时底部横向滚动条必须彻底隐藏。
	wrapTip := locales.In("").PreviewWrapTooltip()
	wrapBtn, ok := tt.Find(wrapTip)
	if !ok {
		t.Fatalf("未找到表格右上角折行切换按钮 %q，texts=%q", wrapTip, tt.Texts())
	}
	tt.ClickAt(ui.Point{X: wrapBtn.X + wrapBtn.W/2, Y: wrapBtn.Y + wrapBtn.H/2})
	tt.Frame()
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	if gotX := ui.Untrack(rt.scroll.X); gotX != 0 {
		t.Fatalf("切入折行态后 ScrollState.X 应归零，实际 %.1f", gotX)
	}
	if maxX := ui.Untrack(rt.scroll.MaxX); maxX > 1 {
		t.Fatalf("520px 宽容器下 4 列表格切入折行态不应横向溢出，实际 MaxX=%.1f", maxX)
	}

	wrapTblRect := tableWrapRectFromHost(hostEl.Bounds())
	// 悬停表格内部与原底部滚动条区域后真渲染检查：不得残留幽灵横滚滑块。
	tt.MoveTo(ui.Point{X: wrapTblRect.X + 40, Y: wrapTblRect.Y + wrapTblRect.H/2})
	tt.Frame()
	tt.MoveTo(ui.Point{X: wrapTblRect.X + 40, Y: wrapTblRect.Y + wrapTblRect.H - 4})
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	if px := countBottomStripThumbPixels(tt.Image(), wrapTblRect, pal.Shell); px > 0 {
		t.Fatalf("折行模式无横向溢出时底边不得残留横向滚动条滑块，实际检测到 %d 个滑块像素", px)
	}

	// 3. 再次点击右上角切回单行横滚模式：滚动条恢复显示且仍支持拖拽。
	unwarpTip := locales.In("").MdTableScrollX()
	unwarpBtn, ok := tt.Find(unwarpTip)
	if !ok {
		t.Fatalf("未找到表格右上角切回横滚按钮 %q", unwarpTip)
	}
	tt.ClickAt(ui.Point{X: unwarpBtn.X + unwarpBtn.W/2, Y: unwarpBtn.Y + unwarpBtn.H/2})
	tt.Frame()
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	if maxX := ui.Untrack(rt.scroll.MaxX); maxX <= 20 {
		t.Fatalf("切回单行横滚态后应恢复横向溢出，实际 MaxX=%.1f", maxX)
	}
	backTblRect := tableWrapRectFromHost(hostEl.Bounds())
	tt.MoveTo(ui.Point{X: backTblRect.X + 40, Y: backTblRect.Y + backTblRect.H/2})
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if px := countBottomStripThumbPixels(tt.Image(), backTblRect, pal.Shell); px < 40 {
		t.Fatalf("切回单行横滚态后底边应重新绘制横向滚动条滑块，实际像素数=%d", px)
	}
	backStart := ui.Point{X: backTblRect.X + 36, Y: backTblRect.Y + backTblRect.H - 4}
	backEnd := ui.Point{X: backStart.X + 120, Y: backStart.Y}
	tt.Press(backStart, 0)
	tt.MoveTo(backEnd)
	tt.Release(backEnd)
	tt.Frame()
	if gotX := ui.Untrack(rt.scroll.X); gotX <= 20 {
		t.Fatalf("切回单行横滚态后拖拽底部滚动条应正常工作，实际 ScrollState.X=%.1f", gotX)
	}

	assertCleanReactive(t, tt)
}

// TestMarkdownTableInitialWrapModeHasNoPhantomScrollbar 验证：
// 表格初始即以折行态重建（例如虚拟列表滚出再滚回）时，无论常规宽度还是窄窗宽度，
// 只要 ScrollState 无横向溢出（MaxX <= 1），底边均不得残留或闪现无法拖拽的幽灵横滚条。
func TestMarkdownTableInitialWrapModeHasNoPhantomScrollbar(t *testing.T) {
	tblMD := strings.Join([]string{
		"| Col1 | Col2 | Col3 | Col4 | Col5 |",
		"| --- | --- | --- | --- | --- |",
		"| alpha-value-111 | beta-value-222 | gamma-value-333 | delta-value-444 | epsilon-value-555 |",
	}, "\n")

	for _, tc := range []struct {
		name  string
		msgID int
		width float32
	}{
		{name: "wide-560", msgID: 201, width: 560},
		{name: "compact-460", msgID: 202, width: 460},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessionID := "sess-init-wrap-" + tc.name
			sv := &state.SessionView{
				Id: sessionID,
				Messages: []*state.ChatMessage{
					{Id: tc.msgID, Seq: 1, Mine: false, Text: tblMD, Done: true},
				},
			}
			app := &state.App{
				CurrentID: sessionID,
				Sessions:  []session.Summary{{ID: sessionID, CWD: "/tmp/proj"}},
				Views:     map[string]*state.SessionView{sessionID: sv},
			}
			cp := app.EnsurePanes().Primary
			cp.SessionID = sessionID
			tableKey := formatTableKey(cp.ID, sessionID, tc.msgID, 0)
			app.Composer.MdTableWrap = map[string]bool{tableKey: true}
			pal := kit.PlumePalette(true, s.RGB(51, 156, 255), 0.5)

			var opts *uimd.Options
			var hostEl ui.Element
			tt := ui.NewTester(func() {
				theme.With(pal, func() {
					ui.Current().Root().Style(s.Background(pal.Shell))
					opts = OptionsForPane(app, nil, cp, pal, "/tmp/proj", tc.msgID, KindReply)
					hostEl = ui.Column().Style(s.Width(tc.width), s.Padding(16)).Selectable()
					hostEl.Children(func() {
						uimd.View(tblMD, opts).Key("tbl-init-wrap-" + tc.name)
					})
				})
			}, tc.width+80, 360)
			tt.Frame()
			tt.Frame()

			rt := lookupTableRuntime(tableKey, tc.msgID, opts)
			if maxX := ui.Untrack(rt.scroll.MaxX); maxX > 1 {
				t.Fatalf("%s 初始折行态不应触发横向溢出，实际 MaxX=%.1f", tc.name, maxX)
			}
			rect := tableWrapRectFromHost(hostEl.Bounds())
			tt.MoveTo(ui.Point{X: rect.X + 40, Y: rect.Y + rect.H - 4})
			tt.Frame()
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
			if px := countBottomStripThumbPixels(tt.Image(), rect, pal.Shell); px > 0 {
				t.Fatalf("%s 初始折行态无溢出时底边不得绘制假横滚滑块，实际像素=%d", tc.name, px)
			}
			assertCleanReactive(t, tt)
		})
	}
}
