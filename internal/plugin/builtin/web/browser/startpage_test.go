// startpage_test.go 回归验证起始页默认预置应用、删空不复活、排序、自定义搜索引擎、背景归一化与安全资产读写。
package browser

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

func TestStartPageDefaultsCRUDReorderAndDeleteAllPersists(t *testing.T) {
	dir := t.TempDir()
	st := NewSettingsStore(dir)

	// 1. 默认设置应预置 Bing 引擎、无背景纯色底（浅色纯白/暗色主题纯底，保留云缎预设供选用），以及 GitHub 与 GitLab 两个应用。
	cur := st.Get()
	if cur.SearchEngine != "bing" {
		t.Fatalf("默认搜索引擎应为 bing，got=%q", cur.SearchEngine)
	}
	if cur.StartPage.Background.BlurEnabled() || cur.StartPage.Background.Mode != StartPageBgModeNone || cur.StartPage.Background.Preset != StartPageBgPresetMist {
		t.Fatalf("默认背景应为干净无背景纯色模式（保留 mist 预设），got=%+v", cur.StartPage.Background)
	}
	if normEmpty := (StartPageBackground{}).Normalize(); normEmpty.Mode != StartPageBgModeNone {
		t.Fatalf("空背景配置 Normalize 应回退 StartPageBgModeNone，got=%+v", normEmpty)
	}
	if normMissingCustom := (StartPageBackground{Mode: StartPageBgModeCustom}).Normalize(); normMissingCustom.Mode != StartPageBgModeNone {
		t.Fatalf("缺少自定义文件名的背景配置应回退 StartPageBgModeNone，got=%+v", normMissingCustom)
	}
	// 校验浅色云缎壁纸高明度清透（绝不发灰脏暗）
	lightWall := BakeStartPageSilkWallpaper(StartPageBgPresetMist, false, false, StartPageBlurLevelMedium, 160, 100)
	var lumaSum int64
	for i := 0; i < len(lightWall.Pix); i += 4 {
		lumaSum += (int64(lightWall.Pix[i]) + int64(lightWall.Pix[i+1]) + int64(lightWall.Pix[i+2])) / 3
	}
	if avgLuma := lumaSum / int64(160*100); avgLuma < 200 {
		t.Fatalf("浅色 Safari 云缎波浪平均明度过低（发灰脏暗）：avgLuma=%d 期望 >= 200", avgLuma)
	}
	if len(cur.StartPage.Apps) != 2 || cur.StartPage.Apps[0].Name != "GitHub" || cur.StartPage.Apps[1].Name != "GitLab" {
		t.Fatalf("默认预置应用应为 GitHub 与 GitLab，got=%+v", cur.StartPage.Apps)
	}

	// 2. 新增自定义应用、编辑、拖拽排序、持久化重载。
	added, _, err := st.SaveStartPageApp(StartPageApp{
		Name: "OpenAI", URL: "openai.com", IconMode: StartPageIconModeText, IconText: "AI", IconColor: "emerald",
	})
	if err != nil {
		t.Fatalf("SaveStartPageApp failed: %v", err)
	}
	if added.URL != "https://openai.com" || added.ID == "" {
		t.Fatalf("保存的应用未补全 URL 或 ID：%+v", added)
	}
	if _, err := st.ReorderStartPageApps(added.ID, cur.StartPage.Apps[0].ID); err != nil {
		t.Fatalf("ReorderStartPageApps failed: %v", err)
	}
	reloaded := NewSettingsStore(dir).Get()
	if len(reloaded.StartPage.Apps) != 3 || reloaded.StartPage.Apps[0].ID != added.ID {
		t.Fatalf("重排并重载后顺序不符：%+v", reloaded.StartPage.Apps)
	}

	// 3. 删除全部应用后重载，AppsInitialized=true 保证不会强行复活默认应用。
	for _, app := range reloaded.StartPage.Apps {
		if _, err := st.DeleteStartPageApp(app.ID); err != nil {
			t.Fatalf("DeleteStartPageApp(%s): %v", app.ID, err)
		}
	}
	afterClear := NewSettingsStore(dir).Get()
	if len(afterClear.StartPage.Apps) != 0 || !afterClear.StartPage.AppsInitialized {
		t.Fatalf("用户删空所有应用后不应复活预置项：%+v", afterClear.StartPage)
	}
}

func TestStartPageCustomSearchEnginesAndBackgroundAssets(t *testing.T) {
	dir := t.TempDir()
	st := NewSettingsStore(dir)

	// 1. 新增自定义引擎并激活，验证 SearchURL 正确拼接；删除后自动回退默认 bing。
	eng, cur, err := st.AddCustomSearchEngine("Perplexity", "https://www.perplexity.ai/search?q=%s", true)
	if err != nil {
		t.Fatalf("AddCustomSearchEngine: %v", err)
	}
	if cur.SearchEngine != eng.ID {
		t.Fatalf("新增并激活自定义引擎后 SearchEngine 应为 %q，got=%q", eng.ID, cur.SearchEngine)
	}
	if got := cur.SearchURL("plume browser"); got != "https://www.perplexity.ai/search?q=plume+browser" {
		t.Fatalf("自定义搜索引擎拼接异常：got=%q", got)
	}
	cur, err = st.RemoveCustomSearchEngine(eng.ID)
	if err != nil {
		t.Fatalf("RemoveCustomSearchEngine: %v", err)
	}
	if cur.SearchEngine != "bing" || len(cur.CustomSearchEngines) != 0 {
		t.Fatalf("删除当前自定义引擎后应回退 bing：engine=%q custom=%+v", cur.SearchEngine, cur.CustomSearchEngines)
	}

	// 2. 背景与图标本地资产安全读写 + 拒绝路径穿越与软链。
	var pngBuf bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	img.SetNRGBA(0, 0, color.NRGBA{R: 40, G: 120, B: 220, A: 255})
	_ = png.Encode(&pngBuf, img)

	bgFile, err := st.SaveStartPageAsset("bg", "png", pngBuf.Bytes())
	if err != nil {
		t.Fatalf("SaveStartPageAsset(bg): %v", err)
	}
	gotBytes, err := st.ReadStartPageAsset("bg", bgFile)
	if err != nil || !bytes.Equal(gotBytes, pngBuf.Bytes()) {
		t.Fatalf("ReadStartPageAsset failed: err=%v len=%d", err, len(gotBytes))
	}
	if _, err := st.ReadStartPageAsset("bg", "../browser.json"); err == nil {
		t.Fatal("路径穿越必须被拒绝")
	}

	// 验证软链资产也被拒绝。
	symPath := filepath.Join(st.StartPageAssetDir("bg"), "evil.png")
	_ = os.Symlink(st.Path(), symPath)
	if _, err := st.ReadStartPageAsset("bg", "evil.png"); err == nil {
		t.Fatal("软链资产必须被拒绝")
	}

	// 3. 验证 HTML 图标提取与 ICO 内嵌 PNG 帧解码。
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
