package markdown

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/skinstudio"
	"plume/internal/infra/locales"
	uimd "plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/codetheme"
	"plume/internal/ui/tokens/markdownstyle"
	"plume/internal/ui/tokens/theme"
)

const testSampleSVG = `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><rect width="16" height="16"/></svg>`

func TestReplyAndDocumentLocalImagesWithAbsolutePathAndSymlink(t *testing.T) {
	workDir := t.TempDir()
	extDir := t.TempDir()
	extImg := filepath.Join(extDir, "abs.svg")
	if err := os.WriteFile(extImg, []byte(testSampleSVG), 0o644); err != nil {
		t.Fatal(err)
	}
	symImg := filepath.Join(workDir, "link.svg")
	if err := os.Symlink(extImg, symImg); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	a := &state.App{}
	v := newView(a, &Host{})
	loader := v.replyImageLoader(workDir)

	if src, err := loader(extImg); err != nil || src == nil {
		t.Fatalf("应放开受 IsSafeLocalPreviewPath 校验通过的本机绝对路径图片：src=%v err=%v", src, err)
	}
	if src, err := loader("link.svg"); err != nil || src == nil {
		t.Fatalf("应放开指向本机普通文件的软链图片：src=%v err=%v", src, err)
	}
	if _, err := loader("/dev/null"); err == nil {
		t.Fatalf("/dev/null 等非安全路径必须被拒绝")
	}
	secretDir := filepath.Join(extDir, ".ssh")
	if err := os.MkdirAll(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(secretDir, "id_rsa")
	if err := os.WriteFile(secretFile, []byte(testSampleSVG), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loader(secretFile); err == nil {
		t.Fatalf("敏感凭据路径 %q 必须被正文图片加载器拒绝", secretFile)
	}
}

func TestReplyVsDocumentRemoteImagePolicyAndSafeHTTPSFetch(t *testing.T) {
	a := &state.App{}
	v := newView(a, &Host{})
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)

	// 1. 对话回复选项禁止远程图自动拉取，文档预览选项开启远程 HTTPS 拉取。
	var replyOpts, docOpts uimd.Options
	tt := ui.NewTester(func() {
		v.configureMarkdownOptionsForSession(&replyOpts, t.TempDir(), "s1", 1, KindReply)
		v.configureDocumentMarkdownOptions(&docOpts, p, t.TempDir(), "")
	}, 400, 200)
	tt.Frame()
	if replyOpts.AllowsRemoteImages() {
		t.Fatalf("对话回复 Markdown 必须关闭自动远程图片拉取")
	}
	if !docOpts.AllowsRemoteImages() {
		t.Fatalf("文档预览 Markdown 应允许安全拉取 HTTPS 远程图片")
	}
	assertCleanReactive(t, tt)

	// 2. HTTPS 远程图安全拉取：不带 Cookie、阻止降级到 HTTP、限制大小。
	var gotCookie string
	httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte(testSampleSVG))
	}))
	defer httpTarget.Close()

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCookie = r.Header.Get("Cookie")
		switch r.URL.Path {
		case "/ok.svg":
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(testSampleSVG))
		case "/downgrade":
			http.Redirect(w, r, httpTarget.URL+"/ok.svg", http.StatusFound)
		case "/huge":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(bytes.Repeat([]byte("A"), maxRemoteDocImageBytes+32))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer tlsSrv.Close()

	src, err := fetchSafeHTTPSImageWithClient(tlsSrv.Client(), tlsSrv.URL+"/ok.svg")
	if err != nil || src == nil {
		t.Fatalf("合法 HTTPS SVG 拉取失败：src=%v err=%v", src, err)
	}
	if gotCookie != "" {
		t.Fatalf("远程图片拉取不得携带 Cookie，got=%q", gotCookie)
	}
	if _, err := fetchSafeHTTPSImageWithClient(tlsSrv.Client(), tlsSrv.URL+"/downgrade"); err == nil || !strings.Contains(err.Error(), "downgrade") {
		t.Fatalf("HTTPS→HTTP 降级重定向必须被拦截，got err=%v", err)
	}
	if _, err := fetchSafeHTTPSImageWithClient(tlsSrv.Client(), tlsSrv.URL+"/huge"); err == nil {
		t.Fatalf("超过 10 MiB 的远程图片必须被拒绝")
	}
	if _, err := fetchSafeHTTPSImageWithClient(tlsSrv.Client(), httpTarget.URL+"/ok.svg"); err == nil {
		t.Fatalf("明文 HTTP 远程图片必须被拒绝")
	}
}

func TestFetchSafeHTTPSImageBlocksPrivateAndLoopbackSSRF(t *testing.T) {
	blocked := []string{
		"https://127.0.0.1/secret.png",
		"https://[::1]/secret.png",
		"https://169.254.169.254/latest/meta-data",
		"https://10.0.0.1/internal.png",
		"https://192.168.1.10/internal.png",
		"https://100.64.0.1/cgnat.png",
		"https://localhost/local.png",
	}
	for _, u := range blocked {
		if _, err := fetchSafeHTTPSImage(u); err == nil {
			t.Fatalf("默认远程图片加载器必须拦截私网/回环 SSRF 目标：%s", u)
		}
	}
}

func TestCodeStylePreferencesConsumedByMarkdownTheme(t *testing.T) {
	a := &state.App{}
	v := newView(a, &Host{})
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)

	thOff := v.replyMarkdownTheme(p)
	bgOff := thOff.CodeBackground
	borderOff := thOff.CodeBlockBorder

	on := true
	a.Prefs.InlineCodeBorder = &on
	a.Prefs.CodeLetterSpacing = 0.08
	thOn := v.replyMarkdownTheme(p)

	if thOn == thOff {
		t.Fatalf("切换 InlineCodeBorder / CodeLetterSpacing 后应重建 Markdown 主题缓存")
	}
	if thOn.CodeBackground == bgOff && thOn.CodeBlockBorder == borderOff {
		t.Fatalf("开启 InlineCodeBorder 后行内代码/代码框边界视觉配置应生效")
	}
}

func TestDocumentMarkdownOptionsOpensMultiImageLightboxForLocalImages(t *testing.T) {
	dir := t.TempDir()
	docMd := "# 图集\n\n![图一](a.svg)\n\n正文混排 ![图二](b.svg) 说明\n\n![远程图](https://example.com/r.svg)\n"
	if err := os.WriteFile(filepath.Join(dir, "a.svg"), []byte(testSampleSVG), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.svg"), []byte(testSampleSVG), 0o644); err != nil {
		t.Fatal(err)
	}

	var gotRoot, gotText, gotDest, gotAlt string
	var openedURL string
	v := newView(&state.App{}, &Host{
		OpenDocumentMarkdownImageLightbox: func(root, text, dest, alt string) {
			gotRoot, gotText, gotDest, gotAlt = root, text, dest, alt
		},
		OpenURL: func(rawURL, _ string, _ bool) error {
			openedURL = rawURL
			return nil
		},
	})
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)
	var docOpts uimd.Options
	tt := ui.NewTester(func() {
		v.configureDocumentMarkdownOptions(&docOpts, p, dir, docMd)
	}, 400, 200)
	tt.Frame()

	docOpts.OpenImage(uimd.ImageInfo{URL: "b.svg", Alt: "图二"})
	if gotRoot != dir || gotText != docMd || gotDest != "b.svg" || gotAlt != "图二" {
		t.Fatalf("文档预览点击本地图应携带完整文档正文走多图灯箱：root=%q dest=%q alt=%q textLen=%d", gotRoot, gotDest, gotAlt, len(gotText))
	}

	docOpts.OpenImage(uimd.ImageInfo{URL: "https://example.com/r.svg", Alt: "远程图"})
	if openedURL != "" && openedURL != "https://example.com/r.svg" {
		t.Fatalf("文档预览点击远程图不应走错 URL：got=%q", openedURL)
	}
}

func TestDocumentMarkdownThemeMatchesElectronDocumentVariant(t *testing.T) {
	a := &state.App{}
	v := newView(a, &Host{})
	p := kit.PlumePalette(false, s.Hex("#339cff"), 0.6)

	th := v.documentMarkdownTheme(p)
	defProf := markdownstyle.DefaultProfile()
	if th.FontSize != 14 || th.LineHeight != defProf.LineHeight {
		t.Fatalf("文档主题字号或行高应继承默认阅读排版：size=%v lh=%v want=%v", th.FontSize, th.LineHeight, defProf.LineHeight)
	}
	if th.StrongWeight != 600 || th.QuoteText != th.Text {
		t.Fatalf("文档主题加粗或引用色不符：strong=%d quote=%+v text=%+v", th.StrongWeight, th.QuoteText, th.Text)
	}
	if th.ItemSpacing != defProf.ItemSpacing || th.ListIndent != defProf.ListIndent {
		t.Fatalf("文档主题列表参数应继承默认阅读排版：item=%v indent=%v want=(%v,%v)",
			th.ItemSpacing, th.ListIndent, defProf.ItemSpacing, defProf.ListIndent)
	}
	if h1 := th.FontSize * th.Headings[0].Size; h1 < 19.9 || h1 > 20.1 {
		t.Fatalf("文档主题 H1 应约为 20px，got=%v", h1)
	}
}

func TestDefaultAndCustomCodeThemeSunkBackgroundAndThinkingLineHeight(t *testing.T) {
	a := &state.App{}
	v := newView(a, &Host{})

	// 1. 默认继承代码主题：p.CodeBg 本身已沉一档（浅 4% / 深 18%），不可二次混黑。
	lightP := kit.PlumePalette(false, s.Hex("#339cff"), 0.6)
	darkP := kit.PlumePalette(true, s.Hex("#339cff"), 0.6)
	thLight := v.replyMarkdownTheme(lightP)
	if thLight.CodeBlockBackground != lightP.CodeBg {
		t.Fatalf("浅色默认代码主题底色不应二次压暗：got=%+v want=%+v", thLight.CodeBlockBackground, lightP.CodeBg)
	}
	thDark := v.replyMarkdownTheme(darkP)
	if thDark.CodeBlockBackground != darkP.CodeBg {
		t.Fatalf("深色默认代码主题底色不应二次压暗：got=%+v want=%+v", thDark.CodeBlockBackground, darkP.CodeBg)
	}

	// 2. 独立底色代码主题（github-light / dracula）：按浅 4% / 深 18% 各沉一档。
	a.Prefs.CodeLightTheme = "github-light"
	a.Prefs.CodeDarkTheme = "dracula"
	thCustomLight := v.replyMarkdownTheme(lightP)
	wantCustomLight := s.Hex("#ffffff").Mix(s.RGB(0, 0, 0), 0.04)
	if thCustomLight.CodeBlockBackground != wantCustomLight {
		t.Fatalf("独立浅色代码主题应沉一档 4%%：got=%+v want=%+v", thCustomLight.CodeBlockBackground, wantCustomLight)
	}
	thCustomDark := v.replyMarkdownTheme(darkP)
	wantCustomDark := s.Hex("#282a36").Mix(s.RGB(0, 0, 0), 0.18)
	if thCustomDark.CodeBlockBackground != wantCustomDark {
		t.Fatalf("独立深色代码主题应沉一档 18%%：got=%+v want=%+v", thCustomDark.CodeBlockBackground, wantCustomDark)
	}

	// 3. 思考块字号与行高对齐 Electron text-label（14px / 1.5）。
	thinkTh := v.thinkingMarkdownTheme(lightP)
	if thinkTh.FontSize != 14 || thinkTh.LineHeight != 1.5 {
		t.Fatalf("思考块主题应为 14px / 1.5 行高：size=%v lh=%v", thinkTh.FontSize, thinkTh.LineHeight)
	}
}

func TestCodeBlockFitContentLongNoFoldAndOverflowTableLayout(t *testing.T) {
	a := &state.App{}
	v := newView(a, &Host{})
	pal := kit.PlumePalette(false, s.Hex("#339cff"), 0.6)

	var longLines strings.Builder
	longLines.WriteString("```go\n")
	for i := 1; i <= 30; i++ {
		longLines.WriteString("v := ")
		longLines.WriteString(strings.Repeat("x", 4))
		longLines.WriteByte('\n')
	}
	longLines.WriteString("```\n")

	src := "```go\nfmt.Println(\"short\")\n```\n\n" + longLines.String() + "\n" +
		"| C1 | C2 | C3 | C4 | C5 | C6 | C7 | C8 |\n" +
		"| --- | --- | --- | --- | --- | --- | --- | --- |\n" +
		"| AlphaLongCell01 | BetaLongCell02 | GammaLongCell03 | DeltaLongCell04 | EpsilonLongCell05 | ZetaLongCell06 | EtaLongCell07 | ThetaLongCell08 |\n"

	tt := ui.NewTester(func() {
		palSig := ui.NewSignal(pal)
		theme.Bind(palSig)
		ui.Current().Root().Style(s.Background(pal.Shell))
		opts := v.optionsForSession(pal, t.TempDir(), "s-layout", 1, KindReply)
		ui.Column().Style(s.Width(760)).Children(func() {
			uimd.View(src, opts)
		})
	}, 760, 1400)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. 短代码块全宽撑满并带轻顶栏语言标识，复制按钮稳居顶栏右侧。
	if !tt.HasExactText("go") {
		t.Fatalf("全宽代码块顶栏应渲染语言标签 go，texts=%q", tt.Texts())
	}
	copyR, okCopy := tt.Find(locales.In("zh-Hans").MdCopyCode())
	codeR, okCode := tt.Find(`fmt.Println("short")`)
	if !okCopy || !okCode {
		t.Fatalf("找不到短代码块正文或复制按钮：okCopy=%v okCode=%v", okCopy, okCode)
	}
	if copyR.X < 760*0.85 {
		t.Fatalf("全宽代码块复制按钮应贴近容器右侧，gotX=%.1f (container=760)", copyR.X)
	}
	if copyR.Y >= codeR.Y {
		t.Fatalf("轻顶栏复制按钮应位于代码正文上方，copyY=%.1f codeY=%.1f", copyR.Y, codeR.Y)
	}

	// 2. 30 行长代码块不折叠。
	if tt.HasText("展开全部") || tt.HasText("Show all") {
		t.Fatalf("30 行代码块不应出现自动折叠按钮，texts=%q", tt.Texts())
	}

	// 3. 溢出宽表存在且右侧无 20px 全高渐变遮罩（仅表体右边缘保持原始单元格字符对比度）。
	if !tt.HasText("AlphaLongCell01") {
		t.Fatalf("溢出宽表未正常渲染，texts=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestAllSkinsAndModesKeepSoftInlineCodeColors(t *testing.T) {
	a := &state.App{}
	v := newView(a, &Host{})

	// 1. 默认浅/深色板行内代码底色均保持轻柔低透明。
	lightBase := kit.PlumePalette(false, s.Hex("#339cff"), 0.6)
	darkBase := kit.PlumePalette(true, s.Hex("#339cff"), 0.6)
	if float32(lightBase.InlineCodeBg.A)/255.0 > 0.06 {
		t.Fatalf("默认浅色 InlineCodeBg 过深：alpha=%.3f", float32(lightBase.InlineCodeBg.A)/255.0)
	}
	if float32(darkBase.InlineCodeBg.A)/255.0 > 0.085 {
		t.Fatalf("默认深色 InlineCodeBg 过深：alpha=%.3f", float32(darkBase.InlineCodeBg.A)/255.0)
	}

	// 2. 全部 12 套内置皮肤解析后：行内底色柔和、未手写 code-bg 的浅色皮肤自动与 Shell 拉开层次。
	for _, preset := range skinstudio.BuiltinPresets() {
		res := skinstudio.ResolveSkinTokens(preset.ToSkin())
		col := func(k string) s.Color {
			if c, ok := res.Colors[k]; ok {
				return s.RGBA(c.R, c.G, c.B, c.A)
			}
			return s.Color{}
		}
		base := lightBase
		if preset.Base == "dark" {
			base = darkBase
		}
		p := theme.ApplySkin(base, theme.SkinOverride{
			Key:          preset.ID,
			Dark:         preset.Base == "dark",
			Shell:        col("shell"),
			Ink:          col("ink"),
			CodeBg:       col("code-bg"),
			CodeFg:       col("code-fg"),
			InlineCodeBg: col("inline-code-bg"),
			InlineCodeFg: col("inline-code-fg"),
		})
		th := v.replyMarkdownTheme(p)
		maxA := float32(0.065)
		if p.Dark {
			maxA = 0.09
		}
		if gotA := float32(th.CodeBackground.A) / 255.0; gotA > maxA {
			t.Fatalf("皮肤 %s 行内代码底色过深：gotAlpha=%.3f max=%.3f", preset.ID, gotA, maxA)
		}
		if p.CodeBg == p.Shell {
			t.Fatalf("皮肤 %s 的代码块底色不应与正文背景完全相同：bg=%+v", preset.ID, p.CodeBg)
		}
		if th.Code == p.Ink {
			t.Fatalf("皮肤 %s 的行内代码字色应较满墨 Ink 更柔和，避免压过中文正文：code=%+v ink=%+v", preset.ID, th.Code, p.Ink)
		}
		crInk := skinstudio.Contrast(preset.Colors.TextPrimary, preset.Colors.BgMain)
		if crInk > 15.8 || crInk < 10.5 {
			t.Fatalf("皮肤 %s 主字对比度超出舒适区间 [10.5, 15.8]：got=%.2f (ink=%s bg=%s)",
				preset.ID, crInk, preset.Colors.TextPrimary, preset.Colors.BgMain)
		}
	}

	// 3. 兼容用户本地已保存的旧版 16% 冷灰皮肤：在 replyMarkdownTheme 中自动收敛为同色系轻暖底。
	legacyClawd := theme.ApplySkin(lightBase, theme.SkinOverride{
		Key:          "custom-legacy-clawd",
		Dark:         false,
		Shell:        s.Hex("#FAF9F5"),
		Ink:          s.Hex("#141413"),
		InlineCodeBg: s.RGBA(127, 127, 127, 0.16),
	})
	thLegacy := v.replyMarkdownTheme(legacyClawd)
	if gotA := float32(thLegacy.CodeBackground.A) / 255.0; gotA > 0.065 {
		t.Fatalf("旧版 16%% 冷灰皮肤未柔和收敛：got=%+v alpha=%.3f", thLegacy.CodeBackground, gotA)
	}
	if thLegacy.CodeBackground.R == 127 {
		t.Fatalf("暖色皮肤上的中性冷灰底应收敛到当前前景同色系，got=%+v", thLegacy.CodeBackground)
	}

	// 4. 跟随代码主题模式（继承主题）直接使用柔和 p.InlineCodeBg，不二次压暗。
	bgSyn, _ := codetheme.ResolveInlineColors(lightBase, lightBase.CodeBg, codetheme.FindLight("plume-light"), codetheme.FindDark("plume-dark"), codetheme.InlineSpec{
		Mode: codetheme.InlineModeSyntax,
	})
	if bgSyn != lightBase.InlineCodeBg {
		t.Fatalf("继承代码主题模式下行内代码底色应复用 p.InlineCodeBg：got=%+v want=%+v", bgSyn, lightBase.InlineCodeBg)
	}
}
