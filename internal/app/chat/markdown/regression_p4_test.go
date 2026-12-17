package markdown

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/filelink"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	uimd "plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

// TestSamePaneMultiMessageOptionsAndTableScrollIsolated 回归验证 P0 串号根治：
// 同窗格内挂载多条消息后，各条消息拥有独立不可变 *markdown.Options：
// 1. 点击旧消息图片必须命中旧消息的 msgID，而非被最后一条消息覆写；
// 2. 同字节偏移的多条消息表格各自持有独立横向滚动状态，互不劫持；
// 3. 后续新消息流式输出触发 DomainChat 时，旧消息中的 ```ui 交互块输入框保持焦点不被销毁重建。
func TestSamePaneMultiMessageOptionsAndTableScrollIsolated(t *testing.T) {
	uiMD := "```ui\n<Card title=\"旧消息表单\"><Input name=\"note\" placeholder=\"备注输入框\" value=\"init\" /></Card>\n```"
	tblMD := "| ColA | ColB | ColC | ColD | ColE |\n|---|---|---|---|---|\n| 111111111111 | 222222222222 | 333333333333 | 444444444444 | 555555555555 |"

	sv := &state.SessionView{
		Id: "sess-iso",
		Messages: []*state.ChatMessage{
			{Id: 10, Seq: 1, Mine: false, Text: uiMD, Done: true},
			{Id: 20, Seq: 2, Mine: false, Text: tblMD, Done: true},
			{Id: 30, Seq: 3, Mine: false, Text: tblMD, Done: true},
		},
	}
	var gotMsgIDs []int
	app := &state.App{
		CurrentID: "sess-iso",
		Sessions:  []session.Summary{{ID: "sess-iso", CWD: "/tmp/proj"}},
		Views:     map[string]*state.SessionView{"sess-iso": sv},
	}
	host := &Host{
		OpenMarkdownImageLightbox: func(_, _, _ string, msgID int, _, _ string) {
			gotMsgIDs = append(gotMsgIDs, msgID)
		},
	}
	cp := app.EnsurePanes().Primary
	cp.SessionID = "sess-iso"
	pal := kit.PlumePalette(false, s.RGB(37, 99, 235), 0.5)

	var opts10, opts20, opts30 *uimd.Options
	tt := ui.NewTester(func() {
		opts10 = OptionsForPane(app, host, cp, pal, "/tmp/proj", 10, KindReply)
		opts20 = OptionsForPane(app, host, cp, pal, "/tmp/proj", 20, KindReply)
		opts30 = OptionsForPane(app, host, cp, pal, "/tmp/proj", 30, KindReply)
		ui.Column().Style(s.Width(320), s.Gap(8)).Children(func() {
			uimd.View(uiMD, opts10).Key("m-10")
			uimd.View(tblMD, opts20).Key("m-20")
			uimd.View(tblMD, opts30).Key("m-30")
		})
	}, 420, 700)
	tt.Frame()
	tt.Frame()

	if opts10 == opts20 || opts20 == opts30 || opts10 == opts30 {
		t.Fatal("同窗格多条消息必须分配彼此独立的 *markdown.Options 实例")
	}

	// 1. 逆序触发旧消息图片灯箱，不得串到最后一条消息 msgID=30。
	opts10.OpenImage(uimd.ImageInfo{URL: "old.png", Alt: "old"})
	opts20.OpenImage(uimd.ImageInfo{URL: "mid.png", Alt: "mid"})
	opts30.OpenImage(uimd.ImageInfo{URL: "new.png", Alt: "new"})
	if len(gotMsgIDs) != 3 || gotMsgIDs[0] != 10 || gotMsgIDs[1] != 20 || gotMsgIDs[2] != 30 {
		t.Fatalf("跨消息 OpenImage 发生串号，got=%v want=[10 20 30]", gotMsgIDs)
	}

	// 2. 同字节偏移（start=0）的两张表格拥有完全独立的横向滚动状态。
	rt20 := lookupTableRuntime(formatTableKey(cp.ID, "sess-iso", 20, 0), 20, opts20)
	rt30 := lookupTableRuntime(formatTableKey(cp.ID, "sess-iso", 30, 0), 30, opts30)
	if rt20 == rt30 || rt20.scroll == rt30.scroll {
		t.Fatal("不同消息同偏移表格不得共享 tableRuntimeState / ScrollState")
	}
	rt20.scroll.ScrollTo(80, 0)
	if rt30.scroll.X() != 0 {
		t.Fatalf("滚动消息 20 表格不应串改消息 30 表格横滚位置，got=%v", rt30.scroll.X())
	}

	// 3. 聚焦旧消息 ```ui 表单内的输入框，随后模拟新消息流式输出频繁通知 DomainChat，焦点与输入不得丢失。
	if err := tt.Focus("备注输入框"); err != nil {
		t.Fatalf("聚焦旧消息 ui 块输入框失败：%v", err)
	}
	sv.Messages = append(sv.Messages, &state.ChatMessage{Id: 40, Seq: -1, Mine: false, Text: "流式", Done: false})
	for range 5 {
		sv.Messages[len(sv.Messages)-1].Text += " token"
		app.Signals.Notify(kit.DomainChat)
		tt.Frame()
	}
	if !tt.Focused("备注输入框") {
		t.Fatal("新消息流式广播 DomainChat 不应销毁重建旧消息的 ui 交互块并踢掉焦点")
	}
	tt.Type("-ok")
	if got := sv.NativeUI.Live["seq:1:idx:1"].Values["note"]; got != "init-ok" {
		t.Fatalf("流式期间旧消息 ui 块输入应保持有效，got=%v", got)
	}

	assertCleanReactive(t, tt)
}

// TestMarkdownLinkIconVerticalAlignment2x 回归验证正文行内文件引用图标与同行中英文视觉中线对齐，
// 防止图标因 Depth 过大下沉并掉出英文基线下方。
func TestMarkdownLinkIconVerticalAlignment2x(t *testing.T) {
	dir := t.TempDir()
	readmePath := filepath.Join(dir, "README.md")
	if err := os.WriteFile(readmePath, []byte("# Plume\n"), 0o600); err != nil {
		t.Fatalf("write README.md: %v", err)
	}
	sv := &state.SessionView{Id: "sess-link-align"}
	app := &state.App{
		CurrentID: "sess-link-align",
		Sessions:  []session.Summary{{ID: "sess-link-align", CWD: dir}},
		Views:     map[string]*state.SessionView{"sess-link-align": sv},
	}
	cp := app.EnsurePanes().Primary
	cp.SessionID = "sess-link-align"
	pal := kit.PlumePalette(false, s.RGB(37, 99, 235), 0.5)

	var opts *uimd.Options
	mdSrc := "已修改 [README.md:20](README.md#L20) 和 [README.md:100](README.md#L100)"
	tt := ui.NewTester(func() {
		theme.ApplyContextWithFont(pal, "")
		opts = OptionsForPane(app, &Host{}, cp, pal, dir, 1, KindReply)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20), s.Background(pal.Shell)).Children(func() {
			uimd.View(mdSrc, opts).Key("md-align")
		})
	}, 520, 140)
	tt.SetScale(2)
	tt.Frame()
	tt.Frame()

	// 1. 核验 InlineObject 几何中心与 0.35*size 文字中线精确吻合。
	for _, sz := range []float32{12, 14, 16} {
		obj, ok := opts.LinkIcon(filelink.EncodeFileLinkDest(readmePath, 20), sz)
		if !ok {
			t.Fatalf("size=%.0f 应返回 README.md 的行内文件图标", sz)
		}
		iconCenter := (obj.Height - obj.Depth) / 2
		wantCenter := sz * 0.35
		if math.Abs(float64(iconCenter-wantCenter)) > 0.15 {
			t.Fatalf("size=%.0f LinkIcon 几何中心=%.3f 偏离正文视觉中线=%.3f（Height=%.3f Depth=%.3f）",
				sz, iconCenter, wantCenter, obj.Height, obj.Depth)
		}
	}

	// 2. 在 2x 真实渲染图像上按 x 区间核验「已修改」、文档小图标与「README」三者墨水垂直中线对齐。
	img := tt.Image()
	bg := img.RGBAAt(2, 2)
	colHasInk := func(x int) (minY, maxY int, ok bool) {
		minY, maxY = 99999, -1
		for y := 20; y < img.Bounds().Dy()-20; y++ {
			px := img.RGBAAt(x, y)
			dr := int(px.R) - int(bg.R)
			dg := int(px.G) - int(bg.G)
			db := int(px.B) - int(bg.B)
			if dr < 0 {
				dr = -dr
			}
			if dg < 0 {
				dg = -dg
			}
			if db < 0 {
				db = -db
			}
			if max(dr, max(dg, db)) > 24 {
				minY, maxY = min(minY, y), max(maxY, y)
			}
		}
		return minY, maxY, maxY >= minY
	}
	type seg struct{ x0, x1, minY, maxY int }
	var segs []seg
	inSeg := false
	var cur seg
	for x := 30; x < img.Bounds().Dx()-30; x++ {
		y0, y1, has := colHasInk(x)
		if has {
			if !inSeg {
				cur = seg{x0: x, x1: x, minY: y0, maxY: y1}
				inSeg = true
			} else {
				cur.x1 = x
				cur.minY = min(cur.minY, y0)
				cur.maxY = max(cur.maxY, y1)
			}
		} else if inSeg {
			if len(segs) > 0 && cur.x0-segs[len(segs)-1].x1 <= 5 {
				last := &segs[len(segs)-1]
				last.x1 = cur.x1
				last.minY = min(last.minY, cur.minY)
				last.maxY = max(last.maxY, cur.maxY)
			} else {
				segs = append(segs, cur)
			}
			inSeg = false
		}
	}
	if inSeg {
		segs = append(segs, cur)
	}
	if len(segs) < 3 {
		t.Fatalf("正文行应至少分出「已修改」、文档图标与「README」三段，实际 segs=%+v", segs)
	}
	// segs[0]=已修改, segs[1]=文档图标（宽度约 16..28px @2x）, segs[2]=README
	hanMid := float64(segs[0].minY+segs[0].maxY) / 2.0
	iconSeg := segs[1]
	if w := iconSeg.x1 - iconSeg.x0 + 1; w < 12 || w > 34 {
		t.Fatalf("第 2 段应为文档图标而非正文，实际 segs=%+v", segs[:min(len(segs), 4)])
	}
	iconMid := float64(iconSeg.minY+iconSeg.maxY) / 2.0
	linkMid := float64(segs[2].minY+segs[2].maxY) / 2.0
	if math.Abs(iconMid-hanMid) > 1.5 || math.Abs(iconMid-linkMid) > 1.5 {
		t.Fatalf("行内文件图标 2x 中线=%.2f 未与「已修改」(%.2f) 和「README」(%.2f) 对齐，segs=%+v",
			iconMid, hanMid, linkMid, segs[:3])
	}
	assertCleanReactive(t, tt)
}
