// media_export_regression_test.go 覆盖 P1-09 缩略图生成、正文 Markdown 多图灯箱收集与原子导出。
package media_test

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	deskmedia "plume/internal/app/desktop/media"
	"plume/internal/app/state"
)

func encodeSolidPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 40, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encodeSolidGIF(t *testing.T, w, h int) []byte {
	t.Helper()
	pal := color.Palette{color.Black, color.White}
	img := image.NewPaletted(image.Rect(0, 0, w, h), pal)
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestMediaThumbnailsGeneratedForPNGAndSkippedForGIF(t *testing.T) {
	dir := t.TempDir()
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dir})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{RT: rt, DataDir: dir}

	pngBytes := encodeSolidPNG(t, 1200, 600)
	attPNG, err := deskmedia.SaveImageAttachment(a, "photo.png", pngBytes, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	thumb800 := deskmedia.MediaThumbPath(deskmedia.MediaDir(a), attPNG.MediaPath, state.MediaThumbLargeMax)
	thumb128 := deskmedia.MediaThumbPath(deskmedia.MediaDir(a), attPNG.MediaPath, state.MediaThumbSmallMax)
	deadline := time.After(5 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		_, e1 := os.Stat(thumb800)
		_, e2 := os.Stat(thumb128)
		if e1 == nil && e2 == nil {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("等待异步缩略图落盘超时: e1=%v e2=%v", e1, e2)
		case <-tick.C:
		}
	}
	for _, tc := range []struct {
		path    string
		wantMax int
	}{
		{thumb800, 800},
		{thumb128, 128},
	} {
		raw, err := os.ReadFile(tc.path)
		if err != nil {
			t.Fatalf("应生成缩略图 %s：%v", tc.path, err)
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("缩略图解码失败 %s：%v", tc.path, err)
		}
		if cfg.Width != tc.wantMax || cfg.Height != tc.wantMax/2 {
			t.Fatalf("缩略图尺寸不符 %s：got %dx%d want %dx%d", tc.path, cfg.Width, cfg.Height, tc.wantMax, tc.wantMax/2)
		}
	}

	// GIF 必须跳过缩略图，保留动图原文件。
	gifBytes := encodeSolidGIF(t, 64, 64)
	attGIF, err := deskmedia.SaveImageAttachment(a, "anim.gif", gifBytes, "image/gif")
	if err != nil {
		t.Fatal(err)
	}
	gifThumb := deskmedia.MediaThumbPath(deskmedia.MediaDir(a), attGIF.MediaPath, state.MediaThumbLargeMax)
	if _, err := os.Stat(gifThumb); !os.IsNotExist(err) {
		t.Fatalf("GIF 应跳过缩略图生成，但找到了 %s", gifThumb)
	}
}

func TestMarkdownStandaloneImagesOpenLightboxAndExcludeLinkedAndRemote(t *testing.T) {
	a := &state.App{}
	cwd := t.TempDir()
	img1 := filepath.Join(cwd, "one.png")
	img2 := filepath.Join(cwd, "two.png")
	if err := os.WriteFile(img1, encodeSolidPNG(t, 40, 40), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(img2, encodeSolidPNG(t, 40, 40), 0o644); err != nil {
		t.Fatal(err)
	}
	md := "![图一](one.png)\n\n[![链接图](one.png)](https://example.com)\n\n![远程图](https://example.com/pic.png)\n\n![图二](two.png)\n"
	view := &state.SessionView{
		Messages: []*state.ChatMessage{{Id: 42, Mine: false, Text: md, Done: true}},
	}
	a.Draft = view
	a.CurrentID = ""

	deskmedia.OpenMarkdownImageLightbox(a, a.CurrentID, "", cwd, 42, "two.png", "图二")
	mainLB := a.MainWindow().Lightbox.Active
	if mainLB == nil {
		t.Fatal("点击正文独立图片应打开灯箱")
	}
	if len(mainLB.Images) != 2 {
		t.Fatalf("灯箱应只收集同回复的 2 张独立本地图（排除链接图与远程图），got=%+v", mainLB.Images)
	}
	if mainLB.Index != 1 || filepath.Base(mainLB.Images[1].Path) != "two.png" {
		t.Fatalf("应定位到被点击的第二张图，got idx=%d imgs=%+v", mainLB.Index, mainLB.Images)
	}

	// 独立会话窗查看与主窗不同的会话时，多图收集与灯箱 PaneID 必须归属独立窗。
	a.CurrentID = "sess-main"
	a.Views = map[string]*state.SessionView{
		"sess-main":   {Id: "sess-main"},
		"sess-popout": {Id: "sess-popout", Messages: []*state.ChatMessage{{Id: 99, Mine: false, Text: md, Done: true}}},
	}
	deskmedia.OpenMarkdownImageLightbox(a, "sess-popout", "popout:sess-popout", cwd, 99, "one.png", "图一")
	popLB := a.WindowForPaneID("popout:sess-popout").Lightbox.Active
	if popLB == nil {
		t.Fatal("独立会话窗点击图片应打开灯箱")
	}
	if popLB.PaneID != "popout:sess-popout" {
		t.Fatalf("独立会话窗灯箱 PaneID 归属错误，got=%q want=%q", popLB.PaneID, "popout:sess-popout")
	}
	if len(popLB.Images) != 2 || popLB.Index != 0 {
		t.Fatalf("独立会话窗应从 sess-popout 收集全部 2 张本地图并定位第 0 张，got len=%d idx=%d", len(popLB.Images), popLB.Index)
	}
}

func TestWriteFileAtomicPreservesExistingOnFailure(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "export.md")
	if err := deskmedia.WriteFileAtomic(target, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := deskmedia.WriteFileAtomic(target, []byte("updated"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "updated" {
		t.Fatalf("原子替换写入内容不符：got=%q err=%v", got, err)
	}
	// 向目录路径原子替换应失败且不留下残留 .plume-tmp-* 临时文件。
	subDir := filepath.Join(dir, "not-a-file")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := deskmedia.WriteFileAtomic(subDir, []byte("bad"), 0o644); err == nil {
		t.Fatal("向已存在目录写入应返回错误")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".tmp" || len(e.Name()) >= 10 && e.Name()[:10] == ".plume-tmp" {
			t.Fatalf("原子写入失败后不应残留临时文件：%s", e.Name())
		}
	}
}

func TestMarkdownMixedParagraphInlineImageOpensClickedNotFirst(t *testing.T) {
	cwd := t.TempDir()
	imgA := filepath.Join(cwd, "a.png")
	imgB := filepath.Join(cwd, "b.png")
	if err := os.WriteFile(imgA, encodeSolidPNG(t, 24, 24), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgB, encodeSolidPNG(t, 32, 32), 0o644); err != nil {
		t.Fatal(err)
	}
	md := "![独立图A](a.png)\n\n正文混排行内图 ![行内图B](b.png) 说明文字\n"
	a := &state.App{
		CurrentID: "sess-a",
		Views: map[string]*state.SessionView{
			"sess-a": {Id: "sess-a", Messages: []*state.ChatMessage{{Id: 10, Text: md, Done: true}}},
			"sess-b": {Id: "sess-b", Messages: []*state.ChatMessage{{Id: 20, Text: md, Done: true}}},
		},
	}

	// 主窗 A 点击混排行内图 b.png，必须收集同消息的全部两张图 [a.png, b.png] 并精准定位到被点的 b.png（Index=1）。
	deskmedia.OpenMarkdownImageLightbox(a, "sess-a", "primary", cwd, 10, "b.png", "行内图B")
	lbA := a.MainWindow().Lightbox.Active
	if lbA == nil || len(lbA.Images) != 2 || lbA.Index != 1 {
		t.Fatalf("主窗混排点击应收集同消息全部两张图并定位 b.png，got=%+v", lbA)
	}
	if filepath.Base(lbA.Images[0].Path) != "a.png" || filepath.Base(lbA.Images[1].Path) != "b.png" || lbA.PaneID != "primary" {
		t.Fatalf("主窗混排点击图片顺序或窗格归属异常：got=%+v", lbA)
	}

	// 独立窗/分屏 B 点击同消息混排行内图 b.png，同样必须收集两张图并定位 b.png、归属 popout:sess-b。
	deskmedia.OpenMarkdownImageLightbox(a, "sess-b", "popout:sess-b", cwd, 20, "b.png", "行内图B")
	lbB := a.WindowForPaneID("popout:sess-b").Lightbox.Active
	if lbB == nil || len(lbB.Images) != 2 || lbB.Index != 1 {
		t.Fatalf("独立窗混排点击应收集同消息全部两张图并定位 b.png，got=%+v", lbB)
	}
	if filepath.Base(lbB.Images[0].Path) != "a.png" || filepath.Base(lbB.Images[1].Path) != "b.png" || lbB.PaneID != "popout:sess-b" {
		t.Fatalf("独立窗混排点击图片顺序或窗格归属异常：got=%+v", lbB)
	}
}

func TestMarkdownCollectsInlineHeadingTableAndDetailsImages(t *testing.T) {
	cwd := t.TempDir()
	names := []string{"head.png", "inline.png", "emph.png", "cell1.png", "cell2.png", "detail.png", "linked.png"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(cwd, name), encodeSolidPNG(t, 24, 24), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	md := strings.Join([]string{
		"## 标题图 ![标题](head.png)",
		"",
		"段落混排 ![行内](inline.png) 以及 **![强调](emph.png)** 和 [![链图](linked.png)](https://example.com)",
		"",
		"| 列1 | 列2 |",
		"| --- | --- |",
		"| ![表一](cell1.png) | ![表二](cell2.png) |",
		"",
		"<details open><summary>展开</summary>",
		"![折叠图](detail.png)",
		"</details>",
		"",
		"![远程](https://example.com/remote.png)",
	}, "\n")

	a := &state.App{}
	deskmedia.OpenMarkdownLocalImageLightbox(a, "popout:panel:3", cwd, md, "cell2.png", "表二")
	lb := a.WindowForPaneID("popout:panel:3").Lightbox.Active
	if lb == nil {
		t.Fatal("文档/正文多图灯箱应成功打开")
	}
	if lb.PaneID != "popout:panel:3" {
		t.Fatalf("窗格归属错误：got=%q want=%q", lb.PaneID, "popout:panel:3")
	}
	want := []string{"head.png", "inline.png", "emph.png", "cell1.png", "cell2.png", "detail.png"}
	if len(lb.Images) != len(want) {
		t.Fatalf("应按文档顺序收集 6 张非链接本地图，got=%d (%+v)", len(lb.Images), lb.Images)
	}
	for i, w := range want {
		if got := filepath.Base(lb.Images[i].Path); got != w {
			t.Fatalf("第 %d 张图不符：got=%q want=%q", i, got, w)
		}
	}
	if lb.Index != 4 {
		t.Fatalf("点击 cell2.png 应定位到索引 4，got=%d", lb.Index)
	}
}

func TestMarkdownLightboxAbsolutePathAndSymlinkSecurityParity(t *testing.T) {
	cwd := t.TempDir()
	extDir := t.TempDir()
	dataDir := t.TempDir()
	extImg := filepath.Join(extDir, "ext.png")
	if err := os.WriteFile(extImg, encodeSolidPNG(t, 30, 30), 0o644); err != nil {
		t.Fatal(err)
	}
	symImg := filepath.Join(cwd, "sym.png")
	if err := os.Symlink(extImg, symImg); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	secretDir := filepath.Join(extDir, ".ssh")
	if err := os.MkdirAll(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(secretDir, "id_rsa")
	if err := os.WriteFile(secretFile, encodeSolidPNG(t, 16, 16), 0o600); err != nil {
		t.Fatal(err)
	}
	credFile := filepath.Join(dataDir, "credentials.json")
	if err := os.WriteFile(credFile, []byte(`{"token":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	md := "![绝对图](" + extImg + ")\n\n![软链图](sym.png)\n"
	a := &state.App{
		DataDir:   dataDir,
		CurrentID: "sess-abs",
		Views: map[string]*state.SessionView{
			"sess-abs": {Id: "sess-abs", Messages: []*state.ChatMessage{{Id: 7, Text: md, Done: true}}},
		},
	}

	// 安全本机绝对路径与工作区软链图片均应与正文加载器一致地放行并打开灯箱。
	deskmedia.OpenMarkdownImageLightbox(a, "sess-abs", "", cwd, 7, extImg, "绝对图")
	if a.MainWindow().Lightbox.Active == nil || len(a.MainWindow().Lightbox.Active.Images) != 1 {
		t.Fatalf("安全绝对路径图片应打开灯箱并去重，got=%+v", a.MainWindow().Lightbox.Active)
	}
	realExt, _ := filepath.EvalSymlinks(extImg)
	if filepath.Clean(a.MainWindow().Lightbox.Active.Images[0].Path) != filepath.Clean(realExt) {
		t.Fatalf("灯箱路径未解析到目标图片：got=%q want=%q", a.MainWindow().Lightbox.Active.Images[0].Path, realExt)
	}

	// 系统设备路径、跨共享 UNC、保留设备名与敏感凭据路径必须被拒绝。
	for _, blocked := range []string{"/dev/null", `\\evil\share\pic.png`, filepath.Join(cwd, "CON.png"), secretFile, credFile} {
		a.MainWindow().Lightbox.Active = nil
		deskmedia.OpenMarkdownImageLightbox(a, "sess-abs", "", cwd, 7, blocked, "bad")
		if a.MainWindow().Lightbox.Active != nil {
			t.Fatalf("危险或敏感路径 %q 不得打开灯箱，got=%+v", blocked, a.MainWindow().Lightbox.Active)
		}
	}
}
