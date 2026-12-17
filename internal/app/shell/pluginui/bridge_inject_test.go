// bridge_inject_test.go 回归验证插件 UI 桥接 InjectBridgeAndThemeHTML 在各类 HTML 标签形态与边界输入下的精确注入位置。
package pluginui

import (
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"

	"plume/internal/ui/tokens/theme"
)

func TestInjectBridgeAndThemeHTMLTagScanCases(t *testing.T) {
	const (
		pluginID  = "com.example.demo"
		surfaceID = "surf-main"
		themeCSS  = ":root{--plume-ink:#222;}"
	)
	injectLead := `<style id="plume-theme-vars">:root{--plume-ink:#222;}</style>` +
		`<style id="plume-ui-primitives">` + styleContentReplacer.Replace(pluginUIPrimitivesCSS) + `</style>` +
		`<script>window.__PLUME_PLUGIN_BOOT__={"pluginId":"com.example.demo","surfaceId":"surf-main"};`

	cases := []struct {
		name          string
		rawHTML       string
		wantSubstring string
		wantPrefix    string
	}{
		{
			name:          "大写 HEAD 标签后直接注入主题与桥接脚本",
			rawHTML:       "<HTML><HEAD><title>Plugin</title></HEAD><body>ok</body></HTML>",
			wantSubstring: "<HEAD>" + injectLead,
		},
		{
			name:          "带属性 head 标签后直接注入",
			rawHTML:       `<html><head lang="en"><meta charset="utf-8"></head><body>ok</body></html>`,
			wantSubstring: `<head lang="en">` + injectLead,
		},
		{
			name:          "仅 DOCTYPE 与大写 HTML 时补齐 head 包裹注入",
			rawHTML:       "<!DOCTYPE html><HTML><body>ok</body></HTML>",
			wantSubstring: "<!DOCTYPE html><HTML><head>" + injectLead,
		},
		{
			name:       "仅含 header 标签不误匹配而是包裹完整文档",
			rawHTML:    "<header>nav</header><section>ok</section>",
			wantPrefix: "<!doctype html><html><head>" + injectLead,
		},
		{
			name:          "header 后存在 head 时跳过 header 注入到 head",
			rawHTML:       "<header>nav</header><head><title>p</title></head>",
			wantSubstring: "<header>nav</header><head>" + injectLead,
		},
		{
			name:          "前置 Unicode 变长折叠字符 İ 不产生字节偏移漂移",
			rawHTML:       "<!-- İstanbul İ -->\n<HTML><HEAD lang=\"tr\"><title>İ</title></HEAD><body>ok</body></HTML>",
			wantSubstring: `<HEAD lang="tr">` + injectLead,
		},
		{
			name:       "未闭合 head 标签回退为完整文档包裹",
			rawHTML:    `<head lang="en"`,
			wantPrefix: "<!doctype html><html><head>" + injectLead,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := InjectBridgeAndThemeHTML(tc.rawHTML, pluginID, surfaceID, themeCSS)
			if tc.wantSubstring != "" && !strings.Contains(got, tc.wantSubstring) {
				t.Fatalf("InjectBridgeAndThemeHTML 未在预期位置注入：\nwant substring: %q\ngot prefix:     %q", tc.wantSubstring, got[:min(len(got), 280)])
			}
			if tc.wantPrefix != "" && !strings.HasPrefix(got, tc.wantPrefix) {
				t.Fatalf("InjectBridgeAndThemeHTML 前缀不符：\nwant prefix: %q\ngot prefix:  %q", tc.wantPrefix, got[:min(len(got), 280)])
			}
		})
	}
}

func TestBuildPaletteCSSAndUIPrimitivesSkeletonTokens(t *testing.T) {
	lightCSS := BuildPaletteCSS(theme.Compute(false, s.Hex("#339cff"), 0.6))
	darkCSS := BuildPaletteCSS(theme.Compute(true, s.Hex("#339cff"), 0.6))

	for name, css := range map[string]string{"light": lightCSS, "dark": darkCSS} {
		for _, tok := range []string{
			"--plume-settings-bg:",
			"--plume-surface-card:",
			"--plume-surface-border:",
			"--plume-skeleton-base:",
			"--plume-skeleton-sheen:",
			"--plume-skeleton-border:",
		} {
			if !strings.Contains(css, tok) {
				t.Fatalf("%s BuildPaletteCSS 缺少主题或骨架屏语义变量 %q:\n%s", name, tok, css)
			}
		}
	}
	if !strings.Contains(lightCSS, "--plume-settings-bg: #fafbfc;") {
		t.Fatalf("浅色 BuildPaletteCSS 的 --plume-settings-bg 必须精确对齐设置页右侧画布 #fafbfc:\n%s", lightCSS)
	}
	if !strings.Contains(lightCSS, "--plume-surface-card: #ffffff;") {
		t.Fatalf("浅色 BuildPaletteCSS 的 --plume-surface-card 必须精确对齐设置页卡片 #ffffff:\n%s", lightCSS)
	}
	mintSkinPal := theme.ApplySkin(theme.Compute(false, s.Hex("#0c875d"), 0.6), theme.SkinOverride{
		Key:      "light-mint",
		Dark:     false,
		Shell:    s.Hex("#f6fbf8"),
		Sidebar:  s.Hex("#eef7f1"),
		Card:     s.Hex("#edf6f0"),
		LineSoft: s.Hex("#dcece2"),
		Accent:   s.Hex("#0c875d"),
	})
	mintCSS := BuildPaletteCSS(mintSkinPal)
	if !strings.Contains(mintCSS, "--plume-settings-bg: #f6fbf8;") {
		t.Fatalf("浅色皮肤 BuildPaletteCSS 的 --plume-settings-bg 必须跟随皮肤 Shell #f6fbf8:\n%s", mintCSS)
	}
	if !strings.Contains(mintCSS, "--plume-surface-card: #edf6f0;") {
		t.Fatalf("浅色皮肤 BuildPaletteCSS 的 --plume-surface-card 必须跟随皮肤 Card #edf6f0:\n%s", mintCSS)
	}
	if lightCSS == darkCSS {
		t.Fatal("浅色与深色 BuildPaletteCSS 骨架屏语义色应随 DarkMix 独立计算")
	}

	injected := InjectBridgeAndThemeHTML("<html><head><title>x</title></head><body></body></html>", "plume.usage", "usage", darkCSS)
	for _, needle := range []string{
		`<style id="plume-ui-primitives">`,
		".plume-skeleton",
		".plume-skeleton-text",
		".plume-skeleton-pill",
		".plume-skeleton-circle",
		".plume-skeleton-ring",
		".plume-skeleton-card",
		"@keyframes plume-skeleton-shimmer",
		"@media (prefers-reduced-motion: reduce)",
		`kind: "surface.ready"`,
		`data-plume-manual-ready`,
	} {
		if !strings.Contains(injected, needle) {
			t.Fatalf("InjectBridgeAndThemeHTML 缺少统一骨架屏原语 %q", needle)
		}
	}
	if strings.Count(injected, "</style>") != 2 {
		t.Fatalf("注入头部应严格包含 2 组闭合 style 标签（无样式逃逸），got=%d", strings.Count(injected, "</style>"))
	}
}
