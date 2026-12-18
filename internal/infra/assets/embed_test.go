package assets

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestEmbeddedBrandAssets(t *testing.T) {
	keys := []string{
		"openai", "claude", "deepseek", "gemini", "qwen",
		"grok", "mistral", "hunyuan", "minimax", "stepfun", "glm",
		"opencode", "kiro", "antigravity", "pi",
	}
	for _, key := range keys {
		raw, ok := BrandSVG(key)
		if !ok || len(raw) == 0 {
			t.Fatalf("缺少厂商 SVG：%s", key)
		}
		if !bytes.HasPrefix(raw, []byte("<svg")) || !bytes.HasSuffix(raw, []byte("</svg>")) {
			t.Fatalf("厂商 %s SVG 边界异常", key)
		}
	}
	if _, ok := BrandSVG("unknown-brand"); ok {
		t.Fatal("未知厂商不应命中内嵌 SVG")
	}

	pngSig := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"logo.png", BrandLogoPNG()},
		{"tray.png", TrayPNG()},
		{"tray-template.png", TrayTemplatePNG()},
		{"welcome-mark.png", WelcomeMarkPNG()},
	} {
		if len(tc.raw) == 0 || !bytes.HasPrefix(tc.raw, pngSig) {
			t.Fatalf("内嵌 %s 为空或不是有效的 PNG", tc.name)
		}
	}

	// 双套应用图标核验：安装包源图标（resources/icon.png）必须独立存在且为 ≥512x512 有效 PNG，
	// 与运行期浅色圆角图标（internal/infra/assets/logo.png）分离不混淆。
	installerIconPath := filepath.Join("..", "..", "..", "resources", "icon.png")
	installerRaw, err := os.ReadFile(installerIconPath)
	if err != nil {
		t.Fatalf("缺少安装包图标源 resources/icon.png：%v", err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(installerRaw))
	if err != nil || cfg.Width < 512 || cfg.Height < 512 {
		t.Fatalf("resources/icon.png 必须为 ≥512x512 合法 PNG：err=%v size=%dx%d", err, cfg.Width, cfg.Height)
	}
	if bytes.Equal(installerRaw, BrandLogoPNG()) {
		t.Fatal("安装包图标源与运行时界面品牌图标应保持双套独立素材")
	}

	// 官方 23 枚插件/技能高清 PNG 图标资产完整性校验（≥192x192 合法 PNG）。
	pKeys := PluginIconKeys()
	if len(pKeys) != 23 {
		t.Fatalf("应内嵌 23 枚官方插件/技能 PNG 图标，got=%d", len(pKeys))
	}
	for _, k := range pKeys {
		raw, ok := PluginIconPNG(k)
		if !ok || len(raw) == 0 || !bytes.HasPrefix(raw, pngSig) {
			t.Fatalf("缺少或损坏官方图标 PNG：%s", k)
		}
		icfg, decErr := png.DecodeConfig(bytes.NewReader(raw))
		if decErr != nil || icfg.Width < 192 || icfg.Height < 192 {
			t.Fatalf("官方图标 %s 分辨率不合法：err=%v size=%dx%d", k, decErr, icfg.Width, icfg.Height)
		}
	}
	if _, ok := PluginIconPNG("../logo"); ok {
		t.Fatal("PluginIconPNG 必须拦截路径穿越键名")
	}
}
