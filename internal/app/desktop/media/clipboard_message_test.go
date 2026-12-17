package media

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/transfer"

	"plume/internal/app/state"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
)

func makeTestJPEGBytes(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 6, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 6; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestBuildMessageClipboardDataPureSingleMultiAndMixed(t *testing.T) {
	dir := t.TempDir()
	app := &state.App{DataDir: filepath.Join(dir, "data")}
	zh := locales.In("zh-Hans")

	att1, err := SaveImageAttachment(app, "shot1.jpg", makeTestJPEGBytes(t, color.RGBA{R: 200, G: 80, B: 60, A: 255}), "image/jpeg")
	if err != nil {
		t.Fatalf("保存图片 1 失败: %v", err)
	}
	att2, err := SaveImageAttachment(app, "shot2.png", makeTestPNGBytes(t), "image/png")
	if err != nil {
		t.Fatalf("保存图片 2 失败: %v", err)
	}
	img1 := llm.Content{Type: "image", MediaType: att1.MediaType, Path: att1.MediaPath, Name: att1.Name, Label: "图片 1"}
	img2 := llm.Content{Type: "image", MediaType: att2.MediaType, Path: att2.MediaPath, Name: att2.Name, Label: "图片 2"}

	// 1. 纯单图（仅含芯片占位符【图片 1】）：写入 PNG + 私有载荷，不写伪纯文本。
	singleData, ok := BuildMessageClipboardData(app, "【图片 1】", []llm.Content{img1}, nil, "【图片 1】", zh)
	if !ok {
		t.Fatal("纯单图应成功构造剪贴板数据")
	}
	if slices.Contains(singleData.Formats(), transfer.Text) {
		t.Fatalf("纯单图不应写入伪文本占位符，formats=%v", singleData.Formats())
	}
	pngRaw, err := singleData.Read(transfer.PNG)
	if err != nil || len(pngRaw) == 0 {
		t.Fatalf("纯单图应写入 PNG 数据，err=%v len=%d", err, len(pngRaw))
	}
	if _, err := png.Decode(bytes.NewReader(pngRaw)); err != nil {
		t.Fatalf("纯单图 PNG 数据非法: %v", err)
	}
	decText, decAtts, decLabels, decOK := DecodeClipboardMessage(app, singleData)
	if !decOK || decText != "" || len(decAtts) != 1 || decAtts[0].MediaPath != att1.MediaPath || decLabels[0] != "图片 1" {
		t.Fatalf("纯单图私有载荷解码异常: ok=%v text=%q atts=%+v labels=%v", decOK, decText, decAtts, decLabels)
	}

	// 2. 纯多图（【图片 1】【图片 2】无其他文字）：写入 FileList（两张原图路径）+ 首图 PNG + 私有载荷。
	multiData, ok := BuildMessageClipboardData(app, "【图片 1】【图片 2】", []llm.Content{img1, img2}, nil, "【图片 1】【图片 2】", zh)
	if !ok {
		t.Fatal("纯多图应成功构造剪贴板数据")
	}
	if slices.Contains(multiData.Formats(), transfer.Text) {
		t.Fatalf("纯多图不应写入伪文本占位符，formats=%v", multiData.Formats())
	}
	gotFiles, err := multiData.Files()
	if err != nil || len(gotFiles) != 2 {
		t.Fatalf("纯多图应写入 2 个图片文件路径，got=%v err=%v", gotFiles, err)
	}
	if filepath.Base(gotFiles[0]) != att1.MediaPath || filepath.Base(gotFiles[1]) != att2.MediaPath {
		t.Fatalf("纯多图文件路径顺序不匹配，got=%v", gotFiles)
	}
	if firstPNG, err := multiData.Read(transfer.PNG); err != nil || len(firstPNG) == 0 {
		t.Fatalf("纯多图首项应提供 PNG 回退，err=%v len=%d", err, len(firstPNG))
	}
	decText, decAtts, _, decOK = DecodeClipboardMessage(app, multiData)
	if !decOK || decText != "" || len(decAtts) != 2 {
		t.Fatalf("纯多图私有载荷应还原 2 张图且正文为空，ok=%v text=%q len=%d", decOK, decText, len(decAtts))
	}

	// 3. 图文混排：写入 Text + HTML（内嵌 data URI）+ 私有载荷，不混写裸 PNG 以防外部聊天软件吃图丢字。
	mixedSpoken := "【图片 1】这个指示器的这个点赞和拉踩删掉吧\n第二行"
	mixedData, ok := BuildMessageClipboardData(app, mixedSpoken, []llm.Content{img1}, nil, mixedSpoken, zh)
	if !ok {
		t.Fatal("图文混排应成功构造剪贴板数据")
	}
	if slices.Contains(mixedData.Formats(), transfer.PNG) {
		t.Fatalf("图文混排不应混写裸 image/png，formats=%v", mixedData.Formats())
	}
	plainRaw, err := mixedData.Read(transfer.Text)
	if err != nil || string(plainRaw) != mixedSpoken {
		t.Fatalf("图文混排纯文本不匹配：got=%q err=%v", string(plainRaw), err)
	}
	htmlRaw, err := mixedData.Read(transfer.HTML)
	if err != nil {
		t.Fatalf("图文混排缺少 HTML 表示: %v", err)
	}
	htmlStr := string(htmlRaw)
	if !strings.Contains(htmlStr, `<img src="data:image/jpeg;base64,`) ||
		!strings.Contains(htmlStr, "这个指示器的这个点赞和拉踩删掉吧<br>第二行") ||
		strings.Contains(htmlStr, "【图片 1】") {
		t.Fatalf("图文混排 HTML 格式异常：%q", htmlStr)
	}
	decText, decAtts, decLabels, decOK = DecodeClipboardMessage(app, mixedData)
	if !decOK || decText != mixedSpoken || len(decAtts) != 1 || decLabels[0] != "图片 1" {
		t.Fatalf("图文混排私有载荷解码异常：ok=%v text=%q atts=%+v labels=%v", decOK, decText, decAtts, decLabels)
	}

	// 4. 老消息无行内芯片占位符时，HTML 仍应前置嵌入图片并保留正文。
	legacyData, ok := BuildMessageClipboardData(app, "看看这张图", []llm.Content{img2}, nil, "看看这张图", zh)
	if !ok {
		t.Fatal("无占位符老图文消息应成功构造剪贴板数据")
	}
	legacyHTML, err := legacyData.Read(transfer.HTML)
	if err != nil || !strings.Contains(string(legacyHTML), `<img src="data:image/png;base64,`) || !strings.Contains(string(legacyHTML), "看看这张图") {
		t.Fatalf("老图文消息 HTML 异常：%q err=%v", string(legacyHTML), err)
	}
}

func TestDecodeClipboardMessageSecurityAndFallbackGuards(t *testing.T) {
	dir := t.TempDir()
	app := &state.App{DataDir: filepath.Join(dir, "data")}
	mediaDir := MediaDir(app)
	if err := os.MkdirAll(mediaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(dir, "outside.png")
	if err := os.WriteFile(outsideFile, makeTestPNGBytes(t), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(mediaDir, "escape.png")
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		t.Fatal(err)
	}
	spoofPath := filepath.Join(mediaDir, "not-an-image.txt")
	if err := os.WriteFile(spoofPath, []byte("plain text imported file"), 0o600); err != nil {
		t.Fatal(err)
	}

	payload, err := json.Marshal(ClipboardMessagePayload{
		Version: clipboardMessagePayloadVersion,
		Text:    "【图片 1】尝试越权",
		Images: []ClipboardImageReference{
			{Label: "图片 1", MediaPath: "../outside.png", MediaType: "image/png"},
			{Label: "图片 2", MediaPath: outsideFile, MediaType: "image/png"},
			{Label: "图片 3", MediaPath: "escape.png", MediaType: "image/png"},
			{Label: "图片 4", MediaPath: "missing.png", MediaType: "image/png"},
			{Label: "图片 5", MediaPath: "not-an-image.txt", MediaType: "image/png"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	data := transfer.New(transfer.NewItem(transfer.Bytes(PlumeMessageClipboardFormat, payload)))
	if _, atts, _, ok := DecodeClipboardMessage(app, data); ok || len(atts) != 0 {
		t.Fatalf("路径穿越、绝对路径、软链与缺失文件必须全部拒绝，got ok=%v atts=%+v", ok, atts)
	}

	// 图片文件缺失时，BuildMessageClipboardData 返回 false 以便调用方优雅回退纯文本复制。
	if _, ok := BuildMessageClipboardData(app, "文字", []llm.Content{{Type: "image", Path: "gone.png"}}, nil, "文字", locales.In("zh-Hans")); ok {
		t.Fatal("所有图片缺失时应返回 false 以回退纯文本")
	}
}
