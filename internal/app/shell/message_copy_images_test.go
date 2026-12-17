package shell

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	deskmedia "plume/internal/app/desktop/media"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/providers/magpie"
	"plume/internal/infra/locales"
)

func makeSolidColorPNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func assertNoReactiveIssues(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("检测到 Untracked 信号读取: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("检测到 OwnedWrites 违规写入: %v", w)
	}
	if sf := tt.StaticEffects(); len(sf) > 0 {
		t.Fatalf("检测到 StaticEffects 死监听: %v", sf)
	}
}

func TestMessageCopyWithImagesMixedSelectionAndComposerRoundTrip(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.NewModel = func(_ magpie.Gateway, _ string) agent.Model {
		return staticEchoModel{reply: "已收到图片与指令。"}
	}
	h.settle()

	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("聚焦主输入框失败: %v", err)
	}
	h.tester.Frame()

	pngA := makeSolidColorPNG(t, color.RGBA{R: 220, G: 60, B: 60, A: 255})
	h.app.Host.ReadClipboardFiles = nil
	h.app.Host.ReadClipboardImage = func() []byte { return pngA }
	if !h.app.sessions.TryPasteClipboardImage() {
		t.Fatal("粘贴图片 A 失败")
	}
	// 清空系统剪贴板模拟钩子，确保后续粘贴严格验证 Plume 私有剪贴板载荷而非误用测试桩。
	h.app.Host.ReadClipboardImage = nil
	typeComposerRunes(h.tester, "这个指示器的点赞和拉踩删掉吧")
	h.settle()

	if len(h.app.Composer.Attachments) != 1 {
		t.Fatalf("发送前应有 1 张待发图片，got=%d", len(h.app.Composer.Attachments))
	}
	mediaPathA := h.app.Composer.Attachments[0].MediaPath

	// 1. 输入框选中图文内容 Cmd+C -> 清空 -> Cmd+V，验证输入框自身复制粘贴保留文字与图片附件。
	h.tester.Command("selectAll")
	h.tester.Command("copy")
	h.settle()
	compClip := h.tester.ClipboardData()
	if !slices.Contains(compClip.Formats(), deskmedia.PlumeMessageClipboardFormat) {
		t.Fatalf("输入框复制含图芯片应写入 Plume 私有载荷，formats=%v", compClip.Formats())
	}
	h.app.Composer.Attachments = nil
	h.app.Composer.ComposerField.SetMarkdown("", &h.app.Composer.Input)
	h.notifyAll()
	h.settle()
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("重新聚焦输入框失败: %v", err)
	}
	h.tester.Command("paste")
	h.settle()
	if len(h.app.Composer.Attachments) != 1 || h.app.Composer.Attachments[0].MediaPath != mediaPathA {
		t.Fatalf("输入框粘贴应还原图片附件，got=%+v", h.app.Composer.Attachments)
	}
	if !strings.Contains(h.app.Composer.Input, "【图片 1】") || !strings.Contains(h.app.Composer.Input, "这个指示器的点赞和拉踩删掉吧") {
		t.Fatalf("输入框粘贴应同时还原芯片与正文，got=%q", h.app.Composer.Input)
	}

	// 2. 发送该图文消息并等待回复完成。
	h.app.turns.SubmitComposer(h.app.Composer.Input, false, func(s string) {
		h.app.Composer.ComposerField.SetMarkdown(s, &h.app.Composer.Input)
	})
	h.applyUntil("等待图文消息回合完成", func() bool {
		v := h.app.CurrentView()
		return v != nil && v.Id != "" && v.Cancel == nil && len(v.Messages) >= 2 && v.Messages[1].Done
	})
	h.settle()

	// 3. 点击用户消息底部复制按钮：验证写入 Text + HTML(含嵌入式图片) + 私有载荷，不混写裸 PNG。
	m := locales.In("zh-Hans")
	if err := h.tester.Click(m.CommonCopy()); err != nil {
		t.Fatalf("点击用户消息复制按钮失败: %v", err)
	}
	h.settle()

	wantText := "【图片 1】这个指示器的点赞和拉踩删掉吧"
	if got := h.tester.Clipboard(); got != wantText {
		t.Fatalf("图文消息复制纯文本不匹配：got=%q want=%q", got, wantText)
	}
	clipData := h.tester.ClipboardData()
	if slices.Contains(clipData.Formats(), transfer.PNG) {
		t.Fatalf("图文混排不应混写裸 image/png，formats=%v", clipData.Formats())
	}
	htmlBytes, err := clipData.Read(transfer.HTML)
	if err != nil || !strings.Contains(string(htmlBytes), `<img src="data:image/png;base64,`) || !strings.Contains(string(htmlBytes), "这个指示器的点赞和拉踩删掉吧") {
		t.Fatalf("图文消息复制 HTML 应同时包含内嵌图片与正文：html=%q err=%v", string(htmlBytes), err)
	}
	if !slices.Contains(clipData.Formats(), deskmedia.PlumeMessageClipboardFormat) {
		t.Fatalf("图文消息复制缺少 Plume 私有载荷，formats=%v", clipData.Formats())
	}

	// 4. 贴回空输入框：验证同时还原图片附件、芯片与正文；再次粘贴验证自动续编为【图片 2】且不碰撞。
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("聚焦输入框准备粘贴失败: %v", err)
	}
	h.tester.Command("paste")
	h.settle()
	if len(h.app.Composer.Attachments) != 1 || h.app.Composer.Attachments[0].MediaPath != mediaPathA {
		t.Fatalf("首次贴回空输入框应还原 1 张图片，got=%+v", h.app.Composer.Attachments)
	}
	if h.app.Composer.Input != wantText {
		t.Fatalf("首次贴回空输入框正文不匹配：got=%q want=%q", h.app.Composer.Input, wantText)
	}

	typeComposerRunes(h.tester, " ")
	h.tester.Command("paste")
	h.settle()
	if len(h.app.Composer.Attachments) != 2 {
		t.Fatalf("二次粘贴后应累计 2 张图片附件，got=%d", len(h.app.Composer.Attachments))
	}
	if h.app.Composer.Attachments[0].Label != "图片 1" || h.app.Composer.Attachments[1].Label != "图片 2" {
		t.Fatalf("二次粘贴应自动续编为 图片 1 / 图片 2，got=%+v", h.app.Composer.Attachments)
	}
	if !strings.Contains(h.app.Composer.Input, "【图片 1】") || !strings.Contains(h.app.Composer.Input, "【图片 2】") {
		t.Fatalf("二次粘贴正文应重映射新占位符防碰撞，got=%q", h.app.Composer.Input)
	}

	// 全选覆盖粘贴：原有 2 张附件应被卸载，仅保留新粘贴的 1 张并顺延回【图片 1】。
	h.tester.Command("selectAll")
	h.tester.Command("paste")
	h.settle()
	if len(h.app.Composer.Attachments) != 1 || h.app.Composer.Attachments[0].Label != "图片 1" || h.app.Composer.Input != wantText {
		t.Fatalf("全选覆盖粘贴应自动对账卸载旧附件并顺延为图片 1，atts=%+v input=%q", h.app.Composer.Attachments, h.app.Composer.Input)
	}

	// 5. 气泡划选 + Cmd+C：验证选区包含图片芯片时同样写入 HTML 嵌图与 Plume 私有载荷，且能无损贴回输入框。
	h.app.Composer.Attachments = nil
	h.app.Composer.ComposerField.SetMarkdown("", &h.app.Composer.Input)
	h.notifyAll()
	h.settle()

	bubbleRect, ok := h.tester.Find("\uFFFC这个指示器的点赞和拉踩删掉吧")
	if !ok {
		t.Fatalf("未找到含内联图片芯片的用户气泡段落，画面=%q", h.tester.Texts())
	}
	h.tester.ClickAt(ui.Point{X: bubbleRect.X + bubbleRect.W - 4, Y: bubbleRect.Y + bubbleRect.H/2})
	h.tester.Frame()
	h.tester.Command("selectAll")
	h.tester.Command("copy")
	h.settle()

	selData := h.tester.ClipboardData()
	if !slices.Contains(selData.Formats(), deskmedia.PlumeMessageClipboardFormat) {
		t.Fatalf("气泡划选复制含图芯片应写入 Plume 私有载荷，formats=%v", selData.Formats())
	}
	if selHTML, err := selData.Read(transfer.HTML); err != nil || !strings.Contains(string(selHTML), `<img src="data:image/png;base64,`) {
		t.Fatalf("气泡划选复制应包含内嵌图片 HTML，html=%q err=%v", string(selHTML), err)
	}
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("聚焦输入框验证划选粘贴失败: %v", err)
	}
	h.tester.Command("paste")
	h.settle()
	if len(h.app.Composer.Attachments) != 1 || h.app.Composer.Attachments[0].MediaPath != mediaPathA ||
		!strings.Contains(h.app.Composer.Input, "这个指示器的点赞和拉踩删掉吧") {
		t.Fatalf("气泡划选复制后贴回输入框应同时还原图片与正文，atts=%+v input=%q", h.app.Composer.Attachments, h.app.Composer.Input)
	}
	assertNoReactiveIssues(t, h.tester)
}

func TestMessageCopyPureSingleAndMultiImages(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.NewModel = func(_ magpie.Gateway, _ string) agent.Model {
		return staticEchoModel{reply: "收到纯图。"}
	}
	h.settle()

	// 1. 纯单图消息：点击消息复制按钮应写入合法 PNG 与私有载荷，且不写【图片 1】伪文本。
	png1 := makeSolidColorPNG(t, color.RGBA{R: 50, G: 180, B: 90, A: 255})
	png2 := makeSolidColorPNG(t, color.RGBA{R: 70, G: 110, B: 230, A: 255})

	h.app.Host.ReadClipboardFiles = nil
	h.app.Host.ReadClipboardImage = func() []byte { return png1 }
	if !h.app.sessions.TryPasteClipboardImage() {
		t.Fatal("粘贴纯单图失败")
	}
	h.app.Host.ReadClipboardImage = nil
	h.settle()
	mediaPath1 := h.app.Composer.Attachments[0].MediaPath

	h.app.turns.SubmitComposer(h.app.Composer.Input, false, func(s string) {
		h.app.Composer.ComposerField.SetMarkdown(s, &h.app.Composer.Input)
	})
	h.applyUntil("等待纯单图回合完成", func() bool {
		v := h.app.CurrentView()
		return v != nil && v.Id != "" && v.Cancel == nil && len(v.Messages) >= 2 && v.Messages[1].Done
	})
	h.settle()

	m := locales.In("zh-Hans")
	if err := h.tester.Click(m.CommonCopy()); err != nil {
		t.Fatalf("点击纯单图消息复制按钮失败: %v", err)
	}
	h.settle()

	if txt := h.tester.Clipboard(); txt != "" {
		t.Fatalf("纯单图复制不应写入伪文本占位符，got=%q", txt)
	}
	singleData := h.tester.ClipboardData()
	rawPNG, err := singleData.Read(transfer.PNG)
	if err != nil || len(rawPNG) == 0 {
		t.Fatalf("纯单图复制应写入 PNG 数据，err=%v len=%d", err, len(rawPNG))
	}
	if _, err := png.Decode(bytes.NewReader(rawPNG)); err != nil {
		t.Fatalf("纯单图复制 PNG 无效: %v", err)
	}
	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("聚焦输入框粘贴纯单图失败: %v", err)
	}
	h.tester.Command("paste")
	h.settle()
	if len(h.app.Composer.Attachments) != 1 || h.app.Composer.Attachments[0].MediaPath != mediaPath1 {
		t.Fatalf("纯单图贴回输入框应还原图片附件，got=%+v", h.app.Composer.Attachments)
	}

	// 2. 纯多图消息（新会话发送 2 张不同图片）：复制按钮写入 FileList（2 个原图路径）+ 首图 PNG + 私有载荷，并可完整贴回 2 张图。
	h.app.sessions.OpenLooseNewChat()
	h.settle()
	h.app.Host.ReadClipboardImage = func() []byte { return png1 }
	if !h.app.sessions.TryPasteClipboardImage() {
		t.Fatal("粘贴多图第 1 张失败")
	}
	h.app.Host.ReadClipboardImage = func() []byte { return png2 }
	if !h.app.sessions.TryPasteClipboardImage() {
		t.Fatal("粘贴多图第 2 张失败")
	}
	h.app.Host.ReadClipboardImage = nil
	h.settle()
	if len(h.app.Composer.Attachments) != 2 {
		t.Fatalf("发送前应有 2 张待发图片，got=%d", len(h.app.Composer.Attachments))
	}
	mediaPath2 := h.app.Composer.Attachments[1].MediaPath

	h.app.turns.SubmitComposer(h.app.Composer.Input, false, func(s string) {
		h.app.Composer.ComposerField.SetMarkdown(s, &h.app.Composer.Input)
	})
	h.applyUntil("等待纯多图回合完成", func() bool {
		v := h.app.CurrentView()
		return v != nil && v.Id != "" && v.Cancel == nil && len(v.Messages) >= 2 && v.Messages[1].Done
	})
	h.settle()

	if err := h.tester.Click(m.CommonCopy()); err != nil {
		t.Fatalf("点击纯多图消息复制按钮失败: %v", err)
	}
	h.settle()

	if txt := h.tester.Clipboard(); txt != "" {
		t.Fatalf("纯多图复制不应写入伪文本占位符，got=%q", txt)
	}
	multiData := h.tester.ClipboardData()
	files, err := multiData.Files()
	if err != nil || len(files) != 2 {
		t.Fatalf("纯多图复制应写入 2 个文件路径，got=%v err=%v", files, err)
	}
	if filepath.Base(files[0]) != mediaPath1 || filepath.Base(files[1]) != mediaPath2 {
		t.Fatalf("纯多图文件路径顺序不匹配：got=%v want=[%s %s]", files, mediaPath1, mediaPath2)
	}
	if firstPNG, err := multiData.Read(transfer.PNG); err != nil || len(firstPNG) == 0 {
		t.Fatalf("纯多图复制应提供首图 PNG 回退，err=%v len=%d", err, len(firstPNG))
	}

	if err := h.tester.Focus("消息"); err != nil {
		t.Fatalf("聚焦输入框粘贴纯多图失败: %v", err)
	}
	h.tester.Command("paste")
	h.settle()
	if len(h.app.Composer.Attachments) != 2 ||
		h.app.Composer.Attachments[0].MediaPath != mediaPath1 ||
		h.app.Composer.Attachments[1].MediaPath != mediaPath2 {
		t.Fatalf("纯多图贴回输入框应完整还原 2 张图片，got=%+v", h.app.Composer.Attachments)
	}
	assertNoReactiveIssues(t, h.tester)
}
