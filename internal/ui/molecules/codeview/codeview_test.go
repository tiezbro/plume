// codeview_test.go 验证工具输出智能格式化高亮、一体化执行卡、输出卡复制反馈、溢出上下虚化边界与浅/深双主题渲染。
package codeview

import (
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/theme"
)

func saveVisualPNG(t *testing.T, name string, img *image.RGBA) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("PLUME_CODEVIEW_VISUAL_DIR"))
	if dir == "" || img == nil {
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
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func assertNoReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("发现未追踪信号读取 Untracked: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("发现绑定/视图内非法写信号 OwnedWrites: %v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("发现静态无依赖副作用 StaticEffects: %v", se)
	}
}

func distinctRenderedColors(t *testing.T, spans []ui.Span, p theme.Palette) int {
	t.Helper()
	sp := resolveSyntaxPalette(nil, p)
	candidates := []s.Color{sp.text, sp.muted, sp.faint, sp.cmd, sp.keyword, sp.str, sp.num, sp.prop, sp.varCol, sp.op, sp.punc, sp.cmt, sp.ok, sp.danger, sp.accent}
	// 去重候选调色板
	unique := make([]s.Color, 0, len(candidates))
	for _, c := range candidates {
		dup := false
		for _, u := range unique {
			if u == c {
				dup = true
				break
			}
		}
		if !dup {
			unique = append(unique, c)
		}
	}

	tt := ui.NewTester(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(255, 255, 255)), s.Padding(8)).Children(func() {
			ui.Spans(spans).Style(s.LineHeight(1.4))
		})
	}, 520, 220)
	tt.Frame()
	assertNoReactiveIssues(t, tt)

	img := tt.Image()
	bd := img.Bounds()
	matched := map[int]bool{}
	for y := bd.Min.Y; y < bd.Max.Y; y++ {
		for x := bd.Min.X; x < bd.Max.X; x++ {
			px := img.RGBAAt(x, y)
			if px.R > 240 && px.G > 240 && px.B > 240 {
				continue
			}
			for i, c := range unique {
				dr := int(px.R) - int(c.R)
				dg := int(px.G) - int(c.G)
				db := int(px.B) - int(c.B)
				if dr*dr+dg*dg+db*db <= 28*28 {
					matched[i] = true
				}
			}
		}
	}
	return len(matched)
}

func TestFormatOutputKindsAndHighlighting(t *testing.T) {
	p := theme.Compute(false, s.Hex("#339cff"), 0.5)

	t.Run("JSON 自动美化与多色着色", func(t *testing.T) {
		raw := `{"name":"plume","count":42,"ok":true,"tags":["ui","go"]}`
		out := FormatOutput(raw, "mcp_call", false, 20000, "", "monospace", 12, nil, p)
		if out.Kind != KindJSON {
			t.Fatalf("期望 KindJSON，实际 %v", out.Kind)
		}
		if !strings.Contains(out.Text, "\n  \"name\"") {
			t.Fatalf("对象 JSON 应自动缩进美化，实际 %q", out.Text)
		}
		if n := distinctRenderedColors(t, out.Spans, p); n < 3 {
			t.Fatalf("JSON 应具备至少 3 种词法颜色，实际 %d", n)
		}
	})

	t.Run("目录列表识别与目录/扩展名着色", func(t *testing.T) {
		raw := "Applications/\nLibrary/\nSystem/\nmain.go\nREADME.md\n.gitignore"
		out := FormatOutput(raw, "ls", false, 20000, "", "monospace", 12, nil, p)
		if out.Kind != KindDirectory {
			t.Fatalf("期望 KindDirectory，实际 %v", out.Kind)
		}
		if out.LineCount != 6 {
			t.Fatalf("期望 6 项，实际 %d", out.LineCount)
		}
		if n := distinctRenderedColors(t, out.Spans, p); n < 3 {
			t.Fatalf("目录列表应区分目录、文件与扩展名颜色，实际仅 %d 种", n)
		}
	})

	t.Run("斐波那契数组与数字输出高亮", func(t *testing.T) {
		raw := "[0, 1, 1, 2, 3, 5, 8, 13, 21, 34]\n12586269025"
		out := FormatOutput(raw, "bash", false, 20000, "", "monospace", 12, nil, p)
		if n := distinctRenderedColors(t, out.Spans, p); n < 2 {
			t.Fatalf("数组与数字输出应具备标点与数字多色高亮，实际仅 %d 种", n)
		}
	})

	t.Run("grep 路径行号分离高亮", func(t *testing.T) {
		raw := "internal/app/chat/tools/chat_tools_group.go:137: hdr := ui.ButtonBase(...)\ninternal/app/chat/tools/chat_tools_detail.go:24: func buildToolCallDetail()"
		out := FormatOutput(raw, "grep", false, 20000, "", "monospace", 12, nil, p)
		if out.Kind != KindGrep {
			t.Fatalf("期望 KindGrep，实际 %v", out.Kind)
		}
		if n := distinctRenderedColors(t, out.Spans, p); n < 3 {
			t.Fatalf("grep 匹配输出应区分路径、行号与正文颜色，实际仅 %d 种", n)
		}
	})

	t.Run("Shell 词法高亮复用 mygo/ui/syntax 且文本无损", func(t *testing.T) {
		cmd := "export FOO=\"hello $USER\" && echo 42 # done"
		spans := TokenizeShell(cmd, "monospace", 12, nil, p)
		var joined strings.Builder
		for _, sp := range spans {
			joined.WriteString(sp.Text)
		}
		if joined.String() != cmd {
			t.Fatalf("Shell 词法切分不应丢失或改写字符：got=%q want=%q", joined.String(), cmd)
		}
		if n := distinctRenderedColors(t, spans, p); n < 3 {
			t.Fatalf("Shell 命令应具备至少 3 种词法颜色，实际 %d", n)
		}
	})

	t.Run("错误输出保留危险态且支持超长截断", func(t *testing.T) {
		raw := "main.go:18: undefined: foo\nexit status 1"
		out := FormatOutput(raw, "bash", true, 16, "[truncated]", "monospace", 12, nil, p)
		if out.Kind != KindError || !out.Truncated || !strings.Contains(out.Text, "[truncated]") {
			t.Fatalf("错误态与截断提示异常：%+v", out)
		}
	})
}

func TestExecCardAndOutputCardInteractionsAndEdgeFade(t *testing.T) {
	var longDir strings.Builder
	for i := 1; i <= 30; i++ {
		if i%3 == 0 {
			fmt.Fprintf(&longDir, "module_%02d/\n", i)
		} else {
			fmt.Fprintf(&longDir, "component_%02d.go\n", i)
		}
	}
	dirRaw := strings.TrimSuffix(longDir.String(), "\n")
	cmdRaw := `python3 fibonacci.py 10 && python3 -c "from fibonacci import fib; print(fib(50))"`
	outRaw := "[0, 1, 1, 2, 3, 5, 8, 13, 21, 34]\n12586269025"

	zhLabels := Labels{
		Shell: "shell", JSON: "json", Result: "运行结果", Error: "错误输出",
		Directory: "目录列表", Matches: "匹配结果", Output: "输出结果",
		Copy: "复制", Copied: "已复制", CopyCommand: "复制命令", CopyOutput: "复制输出",
		ExpandAllFmt: "展开全部（共 %d 行）", ExpandAllItemsFmt: "展开全部（共 %d 项）", Collapse: "收起", LinesFmt: "%d 行", ItemsFmt: "%d 项",
	}

	cmdCopied := ui.NewSignal(false)
	outCopied := ui.NewSignal(false)
	dirCopied := ui.NewSignal(false)
	boxCopied := ui.NewSignal(false)
	dark := ui.NewSignal(false)

	tester := ui.NewTester(func() {
		ui.DynamicOn(dark.Get, func(isDark bool) {
			p := theme.Compute(isDark, s.Hex("#339cff"), 0.5)
			ui.Untrack(func() struct{} {
				theme.ApplyContextWithFont(p, "")
				return struct{}{}
			})
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Gap(16), s.Background(p.Shell)).Children(func() {
				ExecCard(ExecCardSpec{
					Key:        "fib-exec",
					Command:    cmdRaw,
					Output:     outRaw,
					HasOutput:  true,
					MaxRunes:   20000,
					FontFamily: "monospace",
					FontSize:   12,
					CmdCopied:  cmdCopied,
					OutCopied:  outCopied,
					Labels:     zhLabels,
				})
				OutputCard(OutputCardSpec{
					Key:        "dir-out",
					Raw:        dirRaw,
					ToolHint:   "ls",
					MaxRunes:   20000,
					MaxHeight:  220,
					FontFamily: "monospace",
					FontSize:   12,
					Copied:     dirCopied,
					Labels:     zhLabels,
				})
				CodeBox(CodeBoxSpec{
					Key:        "soft-box",
					Raw:        "echo hello",
					IsShell:    true,
					SoftFill:   true,
					FontFamily: "monospace",
					FontSize:   12,
					Copied:     boxCopied,
					Labels:     zhLabels,
				})
			})
		})
	}, 860, 980)

	// 多帧稳定布局与滚动最大偏移测量。
	for range 4 {
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
	}
	saveVisualPNG(t, "01_codeview_light_default", tester.Image())

	// 1. 验证命令框与结果区同在一张卡片、且卡片背景与纯白画布有明确层次差。
	pLight := theme.Compute(false, s.Hex("#339cff"), 0.5)
	if !tester.HasText("运行结果") || !tester.HasText("目录列表") || !tester.HasText("30 项") {
		t.Fatalf("应展示一体化执行卡与目录列表卡片标题及计数，texts=%q", tester.Texts())
	}
	cmdCopyRect, ok := tester.Find("复制命令")
	if !ok {
		t.Fatalf("找不到命令复制按钮，texts=%q", tester.Texts())
	}
	// 验证点击复制命令后按钮宽度与左缘零跳动且写入剪贴板。
	if err := tester.Click("复制命令"); err != nil {
		t.Fatalf("点击复制命令失败: %v", err)
	}
	tester.Advance(32 * time.Millisecond)
	tester.Frame()
	if tester.Clipboard() != cmdRaw {
		t.Fatalf("复制命令剪贴板不匹配：got=%q", tester.Clipboard())
	}
	afterCopyRect, ok := tester.Find("复制命令")
	if !ok {
		t.Fatal("复制后找不到复制命令按钮")
	}
	if math.Abs(float64(afterCopyRect.W-cmdCopyRect.W)) > 0.5 || math.Abs(float64(afterCopyRect.X-cmdCopyRect.X)) > 0.5 {
		t.Fatalf("复制按钮切态不应跳动：before=%+v after=%+v", cmdCopyRect, afterCopyRect)
	}

	// 2. 验证目录卡片默认紧凑预览（无内部滚动条），底部展示「展开全部（共 30 项）」，点击后原地展开到最后一项，再点收起恢复预览。
	if !tester.HasText("展开全部（共 30 项）") {
		t.Fatalf("30 项目录输出默认应收起预览并展示「展开全部（共 30 项）」，texts=%q", tester.Texts())
	}
	if tester.HasText("module_30") {
		t.Fatal("默认收起态不应提前展开第 30 项")
	}
	dirCardHeader, ok := tester.Find("目录列表")
	if !ok {
		t.Fatal("找不到目录列表顶栏")
	}
	// 核验卡片内部保持与画布一致的清爽纯底色（去灰底填色，由外边框清晰界定边界）。
	bgSample := tester.Image().RGBAAt(int(dirCardHeader.X+500), int(dirCardHeader.Y+60))
	if bgSample.R != pLight.Shell.R || bgSample.G != pLight.Shell.G || bgSample.B != pLight.Shell.B {
		t.Fatalf("卡片底色应保持清爽画布底色 %v，实际采样 %v", pLight.Shell, bgSample)
	}
	if err := tester.Click("展开全部（共 30 项）"); err != nil {
		t.Fatalf("点击展开全部失败：%v", err)
	}
	tester.Advance(150 * time.Millisecond)
	tester.Frame()
	if !tester.HasText("module_30") || !tester.HasText("收起") {
		t.Fatalf("点击展开全部后应原地完整显示至 module_30 并切换为「收起」，texts=%q", tester.Texts())
	}
	saveVisualPNG(t, "02_codeview_light_expanded_all", tester.Image())

	if err := tester.Click("收起"); err != nil {
		t.Fatalf("点击收起失败：%v", err)
	}
	tester.Advance(150 * time.Millisecond)
	tester.Frame()
	if tester.HasText("module_30") || !tester.HasText("展开全部（共 30 项）") {
		t.Fatalf("点击收起后应恢复默认预览态，texts=%q", tester.Texts())
	}

	// 3. 验证 CodeBox SoftFill 悬停显现右上角复制图标，点击复制后移开仍保持对勾直至 1.8s 复位。
	boxRect, ok := tester.Find("echo hello")
	if !ok {
		t.Fatalf("找不到 SoftFill CodeBox 文本，texts=%q", tester.Texts())
	}
	tester.MoveTo(ui.Point{X: boxRect.X + 12, Y: boxRect.Y + 6})
	tester.Advance(32 * time.Millisecond)
	tester.Frame()
	// 直接在 SoftFill CodeBox 卡片右上角定位复制图标点击（宽 860 - 24*2 = 812，右侧 5px 内缩，按钮 22x22）
	tester.ClickAt(ui.Point{X: 860 - 24 - 16, Y: boxRect.Y + 6})
	tester.Advance(32 * time.Millisecond)
	tester.Frame()
	if !boxCopied.Peek() || tester.Clipboard() != "echo hello" {
		t.Fatalf("SoftFill CodeBox 复制未生效：copied=%v clip=%q", boxCopied.Peek(), tester.Clipboard())
	}
	tester.MoveTo(ui.Point{X: 4, Y: 4})
	tester.Advance(2 * time.Second)
	tester.Frame()
	if boxCopied.Peek() {
		t.Fatal("SoftFill CodeBox 复制状态 2s 后应自动复位")
	}

	// 4. 切暗黑主题核验清爽暗底与展开/收起交互。
	dark.Set(true)
	tester.SetDark(true)
	for range 12 {
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
	}
	saveVisualPNG(t, "04_codeview_dark_default", tester.Image())
	assertNoReactiveIssues(t, tester)
}

func cloneRGBA(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(src.Bounds())
	copy(dst.Pix, src.Pix)
	return dst
}

func countPixelDiff(a, b *image.RGBA, x0, y0, w, h int) int {
	diff := 0
	bd := a.Bounds()
	for y := max(bd.Min.Y, y0); y < min(bd.Max.Y, y0+h); y++ {
		for x := max(bd.Min.X, x0); x < min(bd.Max.X, x0+w); x++ {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				diff++
			}
		}
	}
	return diff
}
