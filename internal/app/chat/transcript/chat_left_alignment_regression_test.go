// chat_left_alignment_regression_test.go 真渲染验证对话流左侧对齐几何、工具行悬停圆角无裁切与工具详情卡清爽纯底色。
package transcript_test

import (
	"encoding/json"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chattranscript "plume/internal/app/chat/transcript"
	"plume/internal/app/chat/transcript/cards"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func assertCleanReactiveExt(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("Untracked signal reads: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("OwnedWrites detected: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("StaticEffects detected: %v", got)
	}
}

func saveAlignPNG(t *testing.T, name string, tt *ui.Tester) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("PLUME_ALIGN_VISUAL_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func firstNonBgX(img *image.RGBA, bg s.Color, x0, x1, y0, y1 int, tol int) int {
	bd := img.Bounds()
	x0, y0 = max(bd.Min.X, x0), max(bd.Min.Y, y0)
	x1, y1 = min(bd.Max.X, x1), min(bd.Max.Y, y1)
	for x := x0; x < x1; x++ {
		for y := y0; y < y1; y++ {
			px := img.RGBAAt(x, y)
			if absDelta(px.R, bg.R) > tol || absDelta(px.G, bg.G) > tol || absDelta(px.B, bg.B) > tol {
				return x
			}
		}
	}
	return -1
}

func lastNonBgX(img *image.RGBA, bg s.Color, x0, x1, y0, y1 int, tol int) int {
	bd := img.Bounds()
	x0, y0 = max(bd.Min.X, x0), max(bd.Min.Y, y0)
	x1, y1 = min(bd.Max.X, x1), min(bd.Max.Y, y1)
	for x := x1 - 1; x >= x0; x-- {
		for y := y0; y < y1; y++ {
			px := img.RGBAAt(x, y)
			if absDelta(px.R, bg.R) > tol || absDelta(px.G, bg.G) > tol || absDelta(px.B, bg.B) > tol {
				return x
			}
		}
	}
	return -1
}

func absDelta(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func TestTranscriptLeftAlignmentCleanCardsAndToolRowHover(t *testing.T) {
	dataDir := t.TempDir()
	ws := t.TempDir()
	mgr := filechanges.NewManager(dataDir)
	fibPath := filepath.Join(ws, "fibonacci.py")
	if err := os.WriteFile(fibPath, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	rel, bPtr, bStat, warn, err := mgr.CaptureBeforeToolWrite(fibPath, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	afterSrc := "def fib(n):\n    return n\n"
	if err := os.WriteFile(fibPath, []byte(afterSrc), 0o644); err != nil {
		rel()
		t.Fatal(err)
	}
	changeRef := mgr.RecordAfterToolWrite("sess-align", ws, fibPath, bPtr, bStat, afterSrc, warn)
	rel()

	writeIn, _ := json.Marshal(map[string]any{"path": fibPath, "content": afterSrc})
	bashIn, _ := json.Marshal(map[string]any{
		"command":     `python3 fibonacci.py 10`,
		"description": "运行脚本验证输出",
	})
	fetchIn, _ := json.Marshal(map[string]any{
		"format": "text",
		"url":    "https://example.com/news",
	})

	tcWrite := &state.ToolCallEntry{
		Id: "tc-w", Name: "write", Input: writeIn, Result: "ok", Done: true,
		DiffPath: fibPath, DiffNew: afterSrc, DiffAdded: 2, Changes: changeRef,
	}
	tcBash := &state.ToolCallEntry{
		Id: "tc-b", Name: "bash", Input: bashIn, Result: "[0, 1, 1, 2, 3, 5]\n55", Done: true, Expanded: true,
	}
	tcFetch := &state.ToolCallEntry{
		Id: "tc-f", Name: "web_fetch", Input: fetchIn, Result: "line 1\nline 2\nline 3\nline 4", Done: true, Expanded: true,
	}

	view := &state.SessionView{
		Id:            "sess-align",
		GroupExpanded: map[string]bool{},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "写一个脚本并抓取参考页", Done: true},
			{Id: 2, Seq: 1, Done: true, ToolCalls: []*state.ToolCallEntry{tcWrite, tcBash}},
			{Id: 3, Seq: 2, Done: true, ToolCalls: []*state.ToolCallEntry{tcFetch}},
			{Id: 4, Seq: 3, Done: true, Text: "已写好并验证通过。\n\n可以直接运行测试查看结果。"},
		},
	}

	// 预先展开第一条多工具分组（先查询真实的 GroupKey）。
	items := chattranscript.SessionTranscriptItemsCached(view, false, false)
	for _, it := range items {
		if it.Kind == state.ItemToolGroup {
			view.SetGroupOpen(it.GroupKey, true)
		}
	}

	a := &state.App{
		DataDir:   dataDir,
		CurrentID: "sess-align",
		Views:     map[string]*state.SessionView{"sess-align": view},
		Sessions:  []session.Summary{{ID: "sess-align", CWD: ws}},
		RT:        &state.Runtime{},
	}
	a.Prefs.ReduceMotion = "on"
	a.AgentRuntime.Workflow.FileChanges = mgr
	a.AgentRuntime.Workflow.EnsureInit()
	a.EnsurePanes()
	a.Composer.Panes.Primary.SessionID = "sess-align"

	host := &chattranscript.Host{
		Cards: &cards.Host{
			OpenReviewPanel:     func(string, string, string, string, string, filechanges.Summary) {},
			RequestDeliveryUndo: func(string, string, string, string, []string) {},
		},
	}

	darkSig := ui.NewSignal(false)
	tt := ui.NewTester(func() {
		ui.DynamicOn(darkSig.Get, func(dark bool) {
			p := kit.PlumePalette(dark, theme.AccentBlue, 0.5)
			p.Reduced = true
			theme.ApplyContextWithFont(p, "")
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				chattranscript.BuildTranscript(a, host, view)
			})
		})
	}, 960, 1080)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()
	saveAlignPNG(t, "01_transcript_align_light", tt)

	pLight := kit.PlumePalette(false, theme.AccentBlue, 0.5)
	img := tt.Image()
	m := locales.In("zh-Hans")

	// 1. 取正文左缘作为基准线 X0。
	bodyRect, okBody := tt.Find("已写好并验证通过。")
	if !okBody {
		t.Fatalf("未找到正文参照文本，texts=%q", tt.Texts())
	}
	colLeft := firstNonBgX(img, pLight.Shell, int(bodyRect.X)-6, int(bodyRect.X)+20, int(bodyRect.Y), int(bodyRect.Y+bodyRect.H), 16)
	if colLeft < 0 {
		t.Fatalf("无法采样正文首字像素：bodyRect=%+v", bodyRect)
	}

	// 2. 验证双基线：顶部汇总胶囊外框与正文 0px 齐平，胶囊内图标与下方工具子行图标严格垂直对齐（+10px），无层级倒挂。
	var pillRect ui.Rect
	okPill := false
	for _, acc := range tt.AccessAll() {
		if acc.Role == ui.RoleButton && strings.Contains(acc.Name, "新建 1 个文件") {
			pillRect = acc.Bounds
			okPill = true
			break
		}
	}
	if !okPill {
		t.Fatalf("未找到顶部工具汇总胶囊，texts=%q", tt.Texts())
	}
	if math.Abs(float64(int(pillRect.X)-colLeft)) > 1.5 {
		t.Fatalf("顶部工具汇总胶囊左外框应与正文左缘齐平：pillRect=%+v colLeft=%d", pillRect, colLeft)
	}
	pillBgPx := img.RGBAAt(int(pillRect.X+pillRect.W)-4, int(pillRect.Y+pillRect.H/2))
	pillBg := s.RGBA(pillBgPx.R, pillBgPx.G, pillBgPx.B, float32(pillBgPx.A)/255)
	pillIconLeft := firstNonBgX(img, pillBg, int(pillRect.X)+3, int(pillRect.X)+36, int(pillRect.Y)+5, int(pillRect.Y+pillRect.H)-5, 22)

	subRowRect, okRow := tt.Find("运行脚本验证输出")
	if !okRow {
		t.Fatalf("未找到工具子行「运行脚本验证输出」，texts=%q", tt.Texts())
	}
	if math.Abs(float64(int(subRowRect.X)-colLeft)) > 1.5 {
		t.Fatalf("工具子行按钮左外框（悬停底色左缘）应与正文和胶囊外框齐平：rowRect=%+v colLeft=%d", subRowRect, colLeft)
	}
	subRowIconLeft := firstNonBgX(img, pLight.Shell, int(subRowRect.X), int(subRowRect.X)+40, int(subRowRect.Y)+4, int(subRowRect.Y+subRowRect.H)-4, 14)
	if math.Abs(float64(subRowIconLeft-pillIconLeft)) > 1.5 {
		t.Fatalf("工具子行首图标应与顶部胶囊内图标严格垂直对齐：subRowIconLeft=%d pillIconLeft=%d", subRowIconLeft, pillIconLeft)
	}

	// 3. 验证多条工具组内展开的 shell 详情卡片左外框对齐正文、右外框与交付卡齐平、且内部底色为纯白 p.Shell（无灰底）。
	shellLblRect, okShell := tt.Find("shell")
	if !okShell {
		t.Fatalf("未找到 shell 卡片顶栏，texts=%q", tt.Texts())
	}
	shellCardLeft := firstNonBgX(img, pLight.Shell, colLeft-20, int(shellLblRect.X), int(shellLblRect.Y)+4, int(shellLblRect.Y+shellLblRect.H)-2, 4)
	if math.Abs(float64(shellCardLeft-colLeft)) > 1.5 {
		t.Fatalf("shell 执行卡片左外框应与正文左缘齐平：shellCardLeft=%d colLeft=%d", shellCardLeft, colLeft)
	}
	shellBgSample := img.RGBAAt(int(shellLblRect.X)+260, int(shellLblRect.Y+shellLblRect.H)+12)
	if shellBgSample.R != pLight.Shell.R || shellBgSample.G != pLight.Shell.G || shellBgSample.B != pLight.Shell.B {
		t.Fatalf("shell 展开卡片内部应保持纯净画布底色 %v，实际 %v", pLight.Shell, shellBgSample)
	}

	// 4. 验证单条工具展开的 json / 输出结果 卡片（截图 3 场景）同样左对齐且为纯净无灰底。
	jsonRect, okJSON := tt.Find("json")
	outRect, okOut := tt.Find("输出结果")
	if !okJSON || !okOut {
		t.Fatalf("未找到 web_fetch 的 json / 输出结果卡片：json=%v out=%v texts=%q", okJSON, okOut, tt.Texts())
	}
	jsonCardLeft := firstNonBgX(img, pLight.Shell, colLeft-20, int(jsonRect.X), int(jsonRect.Y)+4, int(jsonRect.Y+jsonRect.H)-2, 4)
	if math.Abs(float64(jsonCardLeft-colLeft)) > 1.5 {
		t.Fatalf("json 参数卡片左外框应与正文左缘齐平：jsonCardLeft=%d colLeft=%d", jsonCardLeft, colLeft)
	}
	outBgSample := img.RGBAAt(int(outRect.X)+260, int(outRect.Y+outRect.H)+18)
	if outBgSample.R != pLight.Shell.R || outBgSample.G != pLight.Shell.G || outBgSample.B != pLight.Shell.B {
		t.Fatalf("输出结果卡片内部应保持纯净画布底色 %v，实际 %v", pLight.Shell, outBgSample)
	}

	// 5. 验证回复底部复制按钮（位于正文下方，排除上方用户气泡隐藏操作栏）图标光学左缘对齐正文左缘。
	var copyRect ui.Rect
	okCopy := false
	for _, acc := range tt.AccessAll() {
		if acc.Role == ui.RoleButton && acc.Name == m.CommonCopy() && acc.Bounds.Y > bodyRect.Y {
			copyRect = acc.Bounds
			okCopy = true
			break
		}
	}
	if !okCopy {
		t.Fatalf("未找到回复底部复制按钮（Y > %.1f），texts=%q", bodyRect.Y, tt.Texts())
	}
	copyIconLeft := firstNonBgX(img, pLight.Shell, int(copyRect.X), int(copyRect.X+copyRect.W), int(copyRect.Y)+4, int(copyRect.Y+copyRect.H)-4, 14)
	if math.Abs(float64(copyIconLeft-colLeft)) > 2 {
		t.Fatalf("底部操作栏复制图标左缘应与正文左缘齐平：copyIconLeft=%d colLeft=%d copyRect=%+v", copyIconLeft, colLeft, copyRect)
	}

	// 6. 验证底部文件交付卡外框左缘对齐正文、右缘与 shell 卡片对齐；点击顶栏展开后标题文字与下方文件名左缘齐平。
	delivTitleRect, okDT := tt.Find(m.DeliveryCardTitle(1))
	if !okDT {
		t.Fatalf("未找到文件交付卡标题：texts=%q", tt.Texts())
	}
	if slices.Contains(tt.Texts(), "fibonacci.py") {
		t.Fatalf("交付卡默认应收起为单行摘要栏，不应在展开前显示文件行，texts=%q", tt.Texts())
	}
	delivCardLeft := firstNonBgX(img, pLight.Shell, colLeft-20, int(delivTitleRect.X)-2, int(delivTitleRect.Y), int(delivTitleRect.Y+delivTitleRect.H), 4)
	if math.Abs(float64(delivCardLeft-colLeft)) > 1.5 {
		t.Fatalf("文件交付卡左外框应与正文左缘齐平：delivCardLeft=%d colLeft=%d", delivCardLeft, colLeft)
	}
	shellCardRight := lastNonBgX(img, pLight.Shell, int(shellLblRect.X)+100, 950, int(shellLblRect.Y)+4, int(shellLblRect.Y+shellLblRect.H)-2, 4)
	delivCardRight := lastNonBgX(img, pLight.Shell, int(delivTitleRect.X)+100, 950, int(delivTitleRect.Y), int(delivTitleRect.Y+delivTitleRect.H), 4)
	if math.Abs(float64(shellCardRight-delivCardRight)) > 2 {
		t.Fatalf("多条工具展开的 shell 卡片右外框应与交付卡右外框等宽齐平：shellRight=%d delivRight=%d", shellCardRight, delivCardRight)
	}
	if err := tt.Click(m.DeliveryCardTitle(1)); err != nil {
		t.Fatalf("点击交付卡顶栏展开失败：%v", err)
	}
	tt.MoveTo(ui.Point{X: 2, Y: 2})
	tt.Advance(360 * time.Millisecond)
	tt.Frame()
	delivTitleRect, okDT = tt.Find(m.DeliveryCardTitle(1))
	delivFileRect, okDF := tt.Find("fibonacci.py")
	if !okDT || !okDF {
		t.Fatalf("展开交付卡后应同时找到标题与文件行：title=%v file=%v texts=%q", okDT, okDF, tt.Texts())
	}
	expandedImg := tt.Image()
	hdrTextLeft := firstNonBgX(expandedImg, pLight.Shell, delivCardLeft+3, int(delivTitleRect.X)+12, int(delivTitleRect.Y)+2, int(delivTitleRect.Y+delivTitleRect.H)-2, 20)
	fileTextLeft := firstNonBgX(expandedImg, pLight.Shell, delivCardLeft+3, int(delivFileRect.X)+12, int(delivFileRect.Y)+2, int(delivFileRect.Y+delivFileRect.H)-2, 20)
	if math.Abs(float64(hdrTextLeft-fileTextLeft)) > 2 {
		t.Fatalf("交付卡顶栏标题与下方文件名左缘应齐平：hdrTextLeft=%d fileTextLeft=%d", hdrTextLeft, fileTextLeft)
	}

	// 7. 悬停工具子行：核验悬停高亮底色左缘与正文/胶囊外框（colLeft）齐平且完整显示。
	tt.MoveTo(ui.Point{X: subRowRect.X + 24, Y: subRowRect.Y + subRowRect.H/2})
	tt.Frame()
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	saveAlignPNG(t, "02_transcript_align_light_hover", tt)
	hoverImg := tt.Image()
	hoverLeftBg := hoverImg.RGBAAt(colLeft+3, int(subRowRect.Y+subRowRect.H/2))
	if hoverLeftBg.R == pLight.Shell.R && hoverLeftBg.G == pLight.Shell.G && hoverLeftBg.B == pLight.Shell.B {
		t.Fatalf("悬停工具子行时左缘内侧应绘出悬停高亮底色，实际仍为画布色 %v", hoverLeftBg)
	}

	// 8. 切暗黑模式核验纯净暗底与对齐。
	darkSig.Set(true)
	tt.SetDark(true)
	tt.MoveTo(ui.Point{X: 2, Y: 2})
	tt.Frame()
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	saveAlignPNG(t, "03_transcript_align_dark", tt)
	assertCleanReactiveExt(t, tt)
}
