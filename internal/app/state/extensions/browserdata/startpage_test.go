// startpage_test.go 验证起始页默认背景归一化、Safari 丝绸波浪明度、安全资产读写以及 HTML/ICO Favicon 提取与解码。
package browserdata

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStartPageDefaultsSilkWallpaperAndAssets(t *testing.T) {
	cfg := DefaultStartPageConfig().Normalize()
	if cfg.Background.BlurEnabled() || cfg.Background.Mode != StartPageBgModeNone || cfg.Background.Preset != StartPageBgPresetMist {
		t.Fatalf("默认背景应为干净无背景纯色模式（保留 mist 预设），got=%+v", cfg.Background)
	}
	if normEmpty := (StartPageBackground{}).Normalize(); normEmpty.Mode != StartPageBgModeNone {
		t.Fatalf("空背景配置 Normalize 应回退 StartPageBgModeNone，got=%+v", normEmpty)
	}
	if normMissingCustom := (StartPageBackground{Mode: StartPageBgModeCustom}).Normalize(); normMissingCustom.Mode != StartPageBgModeNone {
		t.Fatalf("缺少自定义文件名的背景配置应回退 StartPageBgModeNone，got=%+v", normMissingCustom)
	}
	if len(cfg.Apps) != 2 || cfg.Apps[0].Name != "GitHub" || cfg.Apps[1].Name != "GitLab" {
		t.Fatalf("默认预置应用应为 GitHub 与 GitLab，got=%+v", cfg.Apps)
	}

	lightWall := BakeStartPageSilkWallpaper(StartPageBgPresetMist, false, false, StartPageBlurLevelMedium, 160, 100)
	var lumaSum int64
	for i := 0; i < len(lightWall.Pix); i += 4 {
		lumaSum += (int64(lightWall.Pix[i]) + int64(lightWall.Pix[i+1]) + int64(lightWall.Pix[i+2])) / 3
	}
	if avgLuma := lumaSum / int64(160*100); avgLuma < 200 {
		t.Fatalf("浅色 Safari 云缎波浪平均明度过低（发灰脏暗）：avgLuma=%d 期望 >= 200", avgLuma)
	}

	dir := t.TempDir()
	var pngBuf bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	img.SetNRGBA(0, 0, color.NRGBA{R: 40, G: 120, B: 220, A: 255})
	_ = png.Encode(&pngBuf, img)

	bgFile, err := SaveStartPageAssetToDir(dir, "bg", "png", pngBuf.Bytes())
	if err != nil {
		t.Fatalf("SaveStartPageAssetToDir(bg): %v", err)
	}
	gotBytes, err := ReadStartPageAssetFromDir(dir, "bg", bgFile)
	if err != nil || !bytes.Equal(gotBytes, pngBuf.Bytes()) {
		t.Fatalf("ReadStartPageAssetFromDir failed: err=%v len=%d", err, len(gotBytes))
	}
	if _, err := ReadStartPageAssetFromDir(dir, "bg", "../browser.json"); err == nil {
		t.Fatal("路径穿越必须被拒绝")
	}

	target := filepath.Join(dir, "secret.txt")
	_ = os.WriteFile(target, []byte("secret"), 0o600)
	symPath := filepath.Join(dir, "evil.png")
	_ = os.Symlink(target, symPath)
	if _, err := ReadStartPageAssetFromDir(dir, "bg", "evil.png"); err == nil {
		t.Fatal("软链资产必须被拒绝")
	}

	base, _ := url.Parse("https://example.com/docs/page")
	urls := extractIconURLsFromHTML(base, `<link rel="icon" href="/assets/f.png"><link rel="apple-touch-icon" href="https://cdn.example.com/a.png">`)
	if len(urls) != 2 || !strings.Contains(urls[0], "cdn.example.com/a.png") {
		t.Fatalf("HTML 图标优先级提取异常：%v", urls)
	}
	ico := make([]byte, 22+pngBuf.Len())
	binary.LittleEndian.PutUint16(ico[2:4], 1)
	binary.LittleEndian.PutUint16(ico[4:6], 1)
	binary.LittleEndian.PutUint32(ico[14:18], uint32(pngBuf.Len()))
	binary.LittleEndian.PutUint32(ico[18:22], 22)
	copy(ico[22:], pngBuf.Bytes())
	if decoded, ok := decodeAndNormalizeFavicon(ico); !ok || len(decoded) == 0 {
		t.Fatal("应成功解码内嵌 PNG 的 ICO 图标")
	}
}
