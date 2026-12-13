package image

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/image"
)

func makeCardTestBitmap(t *testing.T, w, h int, col color.NRGBA) (*ui.Bitmap, []byte) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, col)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return ui.NewBitmap(img), buf.Bytes()
}

func TestCardProgressEstimateAndRetrySpanFormatting(t *testing.T) {
	m := locales.In("zh-Hans")
	if got := estimateExpectedMs("gpt-image-1", "high", 2, true); got <= 45_000 {
		t.Fatalf("expected gpt-image high edit 2x > 45s, got %.0f", got)
	}
	if got := estimateProgressAt(999_999, 22_000); got > cardEstimateCeiling {
		t.Fatalf("progress must stay <= %.2f, got %.4f", cardEstimateCeiling, got)
	}
	if got := stageLabelForProgress(m, 0.05); got != m.ImgGenStageBrief() {
		t.Fatalf("stage 0.05 got %q", got)
	}
	if got := stageLabelForProgress(m, 0.50); got != m.ImgGenStageScene() {
		t.Fatalf("stage 0.50 got %q", got)
	}
	if got := stageLabelForProgress(m, 0.92); got != m.ImgGenStageFinish() {
		t.Fatalf("stage 0.92 got %q", got)
	}
	if got := formatRetrySpan(45_000); got != "45s" {
		t.Fatalf("45s got %q", got)
	}
	if got := formatRetrySpan(12 * 60_000); got != "12m" {
		t.Fatalf("12m got %q", got)
	}
	if got := formatRetrySpan(113 * 60_000); got != "1h 53m" {
		t.Fatalf("1h 53m got %q", got)
	}
	p0, a0 := revealEaseOut(0, cardRevealDurMs, false)
	pMid, aMid := revealEaseOut(325, cardRevealDurMs, false)
	pEnd, aEnd := revealEaseOut(650, cardRevealDurMs, false)
	if p0 != 0 || !a0 || pMid <= 0.5 || !aMid || pEnd != 1 || aEnd {
		t.Fatalf("unexpected reveal curve: (%.2f,%v) (%.2f,%v) (%.2f,%v)", p0, a0, pMid, aMid, pEnd, aEnd)
	}
}

func TestCardGeneratingMultiCanvasProgressAndRetryCaption(t *testing.T) {
	app := &state.App{DataDir: t.TempDir()}
	plg := New(app, nil)
	plg.enabled.Store(true)
	m := locales.In("zh-Hans")

	startedAt := time.Now().Add(-15 * time.Second).UnixMilli()
	progBytes, _ := json.Marshal(domain.ProgressPayload{
		Stage:       "generating",
		Model:       "gpt-image-1",
		ModelName:   "GPT Image 1",
		AspectRatio: "16:9",
		Count:       2,
		StartedAt:   startedAt,
	})
	retryBytes, _ := json.Marshal(domain.ProgressPayload{
		Stage:       "generating",
		Model:       "gpt-image-1",
		ModelName:   "GPT Image 1",
		AspectRatio: "16:9",
		Count:       2,
		StartedAt:   startedAt,
		Retry:       &domain.RetryInfo{Attempt: 1, DelayMs: 1200, Reason: "502"},
	})

	retrying := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		ui.Column().Key("root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			ui.Dynamic(func() {
				live := string(progBytes) + "\n"
				if retrying.Get() {
					live += string(retryBytes) + "\n"
				}
				plg.BuildToolCard(m, stateplugins.ToolCardReq{
					CallID:     "call-gen",
					ToolName:   domain.ToolName,
					Done:       false,
					LiveOutput: live,
					Width:      900,
				})
			})
		})
	}, 960, 360)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	texts := strings.Join(tester.Texts(), " ")
	if !strings.Contains(texts, "%") {
		t.Fatalf("expected percent badge on pending image card, texts=%q", texts)
	}
	if strings.Contains(texts, m.ImgGenRetrying()) {
		t.Fatalf("normal pending state must not show retry caption, texts=%q", texts)
	}

	retrying.Set(true)
	tester.Frame()
	if !tester.HasText(m.ImgGenRetrying()) {
		t.Fatalf("retrying state should switch caption to %q, texts=%q", m.ImgGenRetrying(), tester.Texts())
	}
	assertCleanImageSignals(t, tester)
}

func TestCardCompletedCaptionHoverAnnotateMultiLightboxAndErrorFallback(t *testing.T) {
	dir := t.TempDir()
	bmp1, raw1 := makeCardTestBitmap(t, 160, 90, color.NRGBA{R: 60, G: 130, B: 220, A: 255})
	bmp2, raw2 := makeCardTestBitmap(t, 90, 160, color.NRGBA{R: 220, G: 120, B: 60, A: 255})
	name1, _, _, _, err := domain.SaveContentAddressed(dir, raw1, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	name2, _, _, _, err := domain.SaveContentAddressed(dir, raw2, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	_, markedRaw := makeCardTestBitmap(t, 160, 90, color.NRGBA{R: 255, G: 20, B: 80, A: 255})

	var annotateCalledSrc, draftSID string
	var draftAppend bool
	var draftAttach []string
	app := &state.App{DataDir: dir}
	plg := New(app, &Host{
		MediaThumbBitmapState: func(path string, _ int) (*ui.Bitmap, bool) {
			if path == name1 {
				return bmp1, false
			}
			if path == name2 {
				return bmp2, false
			}
			return nil, false
		},
		OpenAnnotateWithCallback: func(srcPath, _ string, onAttach func(rawPNG []byte)) {
			annotateCalledSrc = srcPath
			onAttach(markedRaw)
		},
		ApplyComposerDraft: func(sessionID, _ string, appendMode bool, attachPaths []string) {
			draftSID = sessionID
			draftAppend = appendMode
			draftAttach = append([]string(nil), attachPaths...)
		},
	})
	if err := plg.Activate(nil); err != nil {
		t.Fatal(err)
	}

	rec1 := domain.Record{ID: "r1", SessionID: "s1", ToolCallID: "c-done", Prompt: "harbor", Model: "gpt-image-1", ModelName: "GPT Image 1", Width: 1536, Height: 1024, MediaPath: name1}
	rec2 := domain.Record{ID: "r2", SessionID: "s1", ToolCallID: "c-done", Prompt: "harbor", Model: "gpt-image-1", ModelName: "GPT Image 1", Width: 1024, Height: 1536, MediaPath: name2}
	detSingleBytes, _ := json.Marshal(domain.ToolOutputDetails{
		Model:          "gpt-image-1",
		ModelName:      "GPT Image 1",
		RequestedCount: 2,
		Count:          1,
		Records:        []domain.Record{rec1},
	})
	detMultiBytes, _ := json.Marshal(domain.ToolOutputDetails{
		Model:          "gpt-image-1",
		ModelName:      "GPT Image 1",
		RequestedCount: 2,
		Count:          2,
		Records:        []domain.Record{rec1, rec2},
	})
	detQuotaBytes, _ := json.Marshal(domain.ToolOutputDetails{
		Model:     "gpt-image-1",
		ModelName: "GPT Image 1",
		ErrorInfo: &domain.ErrorInfo{Hint: domain.ErrorHintBilling, RetryAfterMs: 12 * 60_000, Detail: "quota raw detail"},
	})

	m := locales.In("zh-Hans")
	fallbackBuilt := false

	tester := ui.NewTester(func() {
		ui.Column().Key("root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(16)).Children(func() {
			plg.BuildToolCard(m, stateplugins.ToolCardReq{
				CallID: "c-single-partial", ToolName: domain.ToolName, Done: true, Details: detSingleBytes, Width: 880,
			})
			plg.BuildToolCard(m, stateplugins.ToolCardReq{
				CallID: "c-quota", ToolName: domain.ToolName, Done: true, IsError: true, Details: detQuotaBytes, Width: 880,
			})
			plg.BuildToolCard(m, stateplugins.ToolCardReq{
				CallID: "c-fallback", ToolName: domain.ToolName, Done: true, IsError: true, Result: "generic error", Width: 880,
				BuildFallback: func() { fallbackBuilt = true },
			})
		})
	}, 960, 720)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	wantCaption := "GPT Image 1 · 1536×1024 · " + m.ImgGenPartial(1)
	if !tester.HasText(wantCaption) {
		t.Fatalf("expected completed caption %q, texts=%q", wantCaption, tester.Texts())
	}
	if !tester.HasText(m.ImgGenQuotaSpent("GPT Image 1")) || !tester.HasText(m.ImgGenResetsIn("12m")) {
		t.Fatalf("expected quota card title & reset time, texts=%q", tester.Texts())
	}
	if !fallbackBuilt {
		t.Fatal("generic error without ErrorInfo should delegate to BuildFallback")
	}

	// 悬停图片并点击底部「编辑」按钮：应打开标注浮层并把标注图带 FromMedia 血缘以 appendMode=true 附到来源会话
	imgRect, ok := tester.Find(m.ImgGenMenuView())
	if !ok {
		t.Fatalf("expected clickable generated image, texts=%q", tester.Texts())
	}
	tester.MoveTo(ui.Point{X: imgRect.X + 20, Y: imgRect.Y + 20})
	tester.Frame()
	editRect, ok := tester.Find(m.ImgGenEditBtn())
	if !ok {
		t.Fatalf("expected bottom hover edit button %q after hovering image, texts=%q", m.ImgGenEditBtn(), tester.Texts())
	}
	if editRect.Y < imgRect.Y+imgRect.H/2 {
		t.Fatalf("hover edit button should sit at bottom half of image: img=%+v edit=%+v", imgRect, editRect)
	}
	if err := tester.Click(m.ImgGenEditBtn()); err != nil {
		t.Fatalf("click edit button: %v", err)
	}
	tester.Frame()
	assertCleanImageSignals(t, tester)

	if annotateCalledSrc == "" || draftSID != "s1" || !draftAppend || len(draftAttach) != 1 {
		t.Fatalf("expected annotate callback & append draft: src=%q sid=%q append=%v att=%v", annotateCalledSrc, draftSID, draftAppend, draftAttach)
	}
	// 验证标注副本已在 Store 中记录 FromMedia 指向原图
	allRecs := plg.Store().ListTopLevelRecords()
	foundGiven := false
	for _, r := range allRecs {
		if r.Kind == domain.RecordKindGiven && r.FromMedia == name1 {
			foundGiven = true
			break
		}
	}
	if !foundGiven {
		t.Fatalf("expected annotated copy recorded as given node with FromMedia=%q, got=%+v", name1, allRecs)
	}

	// 验证多图点击灯箱携带完整图集与点击索引，且定位闪烁不改变图片位置（零抖动）
	multiTester := ui.NewTester(func() {
		ui.Column().Key("mroot").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			plg.BuildToolCard(m, stateplugins.ToolCardReq{
				CallID: "c-multi", ToolName: domain.ToolName, Done: true, Details: detMultiBytes, Width: 880,
			})
		})
	}, 960, 420)
	multiTester.SetLocale("zh-Hans")
	multiTester.Frame()
	beforeRect, ok := multiTester.Find(m.ImgGenMenuView())
	if !ok {
		t.Fatal("expected image in multi card")
	}
	plg.locateInTranscript(domain.Record{ToolCallID: "c-multi", MediaPath: name1})
	multiTester.Frame()
	afterRect, ok := multiTester.Find(m.ImgGenMenuView())
	if !ok || beforeRect.X != afterRect.X || beforeRect.Y != afterRect.Y {
		t.Fatalf("flash outline must not shift card layout: before=%+v after=%+v", beforeRect, afterRect)
	}
	assertCleanImageSignals(t, multiTester)

	plg.openCardLightbox(m, []domain.Record{rec1, rec2}, 1)
	mainWin := app.MainWindow()
	if mainWin.Lightbox.Active == nil || len(mainWin.Lightbox.Active.Images) != 2 || mainWin.Lightbox.Active.Index != 1 {
		t.Fatalf("expected multi-image lightbox at index 1, got %+v", mainWin.Lightbox.Active)
	}
	if mainWin.Lightbox.Active.Images[1].OnAttach == nil {
		t.Fatal("expected lightbox image to carry OnAttach callback for annotation lineage")
	}

	// 独立会话窗内点击生图卡片必须把灯箱归属到独立窗格 PaneID，不得串弹到主窗。
	mainWin.Lightbox.Active = nil
	popTester := ui.NewTester(func() {
		ui.Column().Key("proot").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			plg.BuildToolCard(m, stateplugins.ToolCardReq{
				PaneID: "popout:s1", CallID: "c-pop", ToolName: domain.ToolName, Done: true, Details: detMultiBytes, Width: 880,
			})
		})
	}, 960, 420)
	popTester.SetLocale("zh-Hans")
	popTester.Frame()
	if err := popTester.Click(m.ImgGenMenuView()); err != nil {
		t.Fatalf("click image card in popout failed: %v", err)
	}
	popTester.Frame()
	popWin := app.WindowForPaneID("popout:s1")
	if popWin.Lightbox.Active == nil || popWin.Lightbox.Active.PaneID != "popout:s1" || len(popWin.Lightbox.Active.Images) != 2 {
		t.Fatalf("expected popout image card lightbox bound to popout:s1 with 2 images, got %+v", popWin.Lightbox.Active)
	}
	if mainWin.Lightbox.Active != nil {
		t.Fatalf("popout image card lightbox must not leak to main window, got %+v", mainWin.Lightbox.Active)
	}
}
