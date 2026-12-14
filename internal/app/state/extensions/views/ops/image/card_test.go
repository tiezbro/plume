// card_test.go 无头回归验证 V18 生图工具卡 BuildCard：
// 覆盖进度估算/重试/五阶段文案、多图完成说明与分类错误卡、c9e681b7 1:1 两钮悬停条与五项右键菜单、
// 批注血缘/另存为 SaveMedia/访达定位 RevealMedia、窗口隔离多图灯箱 1:1 控制条与 OnRestRectUpdated 飞入、
// 卸载 disposed 拦截迟到异步回调、零抖动定位闪烁、异步位图加载/超时、非法引用拒绝、删会话失效与明暗双语热切。
package image

import (
	"encoding/json"
	"errors"
	stdimage "image"
	"image/color"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func makeTestCardBitmap(w, h int, col color.NRGBA) *ui.Bitmap {
	img := stdimage.NewNRGBA(stdimage.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, col)
		}
	}
	return ui.NewBitmap(img)
}

func assertCleanCardSignals(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if got := tester.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected untracked signal reads: %+v", got)
	}
	if got := tester.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected static effects: %+v", got)
	}
	if got := tester.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected owned signal writes: %+v", got)
	}
}

func TestCardProgressEstimateAndRetrySpanFormatting(t *testing.T) {
	m := locales.In("zh-Hans")
	if got := cardEstimateExpectedMs("gpt-image-1", "high", 2, true); got <= 45_000 {
		t.Fatalf("expected gpt-image high edit 2x > 45s, got %.0f", got)
	}
	if got := cardEstimateProgressAt(999_999, 22_000); got > cardEstimateCeiling {
		t.Fatalf("progress must stay <= %.2f, got %.4f", cardEstimateCeiling, got)
	}
	if got := cardStageLabelForProgress(m, 0.05); got != m.ImgGenStageBrief() {
		t.Fatalf("stage 0.05 got %q", got)
	}
	if got := cardStageLabelForProgress(m, 0.25); got != m.ImgGenStageDraft() {
		t.Fatalf("stage 0.25 got %q", got)
	}
	if got := cardStageLabelForProgress(m, 0.50); got != m.ImgGenStageScene() {
		t.Fatalf("stage 0.50 got %q", got)
	}
	if got := cardStageLabelForProgress(m, 0.75); got != m.ImgGenStageDetail() {
		t.Fatalf("stage 0.75 got %q", got)
	}
	if got := cardStageLabelForProgress(m, 0.92); got != m.ImgGenStageFinish() {
		t.Fatalf("stage 0.92 got %q", got)
	}
	if got := cardFormatRetrySpan(45_000); got != "45s" {
		t.Fatalf("45s got %q", got)
	}
	if got := cardFormatRetrySpan(12 * 60_000); got != "12m" {
		t.Fatalf("12m got %q", got)
	}
	if got := cardFormatRetrySpan(113 * 60_000); got != "1h 53m" {
		t.Fatalf("1h 53m got %q", got)
	}
	p0, a0 := cardRevealEaseOut(0, cardRevealDurMs, false)
	pMid, aMid := cardRevealEaseOut(325, cardRevealDurMs, false)
	pEnd, aEnd := cardRevealEaseOut(650, cardRevealDurMs, false)
	if p0 != 0 || !a0 || pMid <= 0.5 || !aMid || pEnd != 1 || aEnd {
		t.Fatalf("unexpected reveal curve: (%.2f,%v) (%.2f,%v) (%.2f,%v)", p0, a0, pMid, aMid, pEnd, aEnd)
	}
}

func TestCardGeneratingMultiCanvasProgressRetryAndLiveCompletion(t *testing.T) {
	m := locales.In("zh-Hans")
	bmp := makeTestCardBitmap(160, 90, color.NRGBA{R: 70, G: 140, B: 230, A: 255})

	startedAt := time.Now().Add(-15 * time.Second).UnixMilli()
	progBytes, _ := json.Marshal(cardProgressPayload{
		Stage:       "generating",
		Model:       "gpt-image-1",
		ModelName:   "GPT Image 1",
		AspectRatio: "16:9",
		Count:       2,
		StartedAt:   startedAt,
	})
	initCtx, _ := json.Marshal(map[string]any{
		"sessionId":  "s1",
		"callId":     "call-gen",
		"toolName":   "image_generate",
		"done":       false,
		"liveOutput": string(progBytes) + "\n",
	})

	var emit func(topic string, payload json.RawMessage)
	widthSig := ui.NewSignal[float32](900)
	tester := ui.NewTester(func() {
		ui.Column().Key("root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			BuildCard(pluginsurface.View{
				PluginID:       "plume.image",
				SlotID:         "image-card",
				SurfaceID:      "ext:plume.image:image-card:call-gen",
				SessionID:      "s1",
				Width:          widthSig,
				InitialContext: initCtx,
				Subscribe: func(receive func(topic string, payload json.RawMessage)) func() {
					emit = receive
					return func() { emit = nil }
				},
			}, Deps{
				Bitmap: func(ref string, _ int) (*ui.Bitmap, bool) {
					if ref == "media://s1/out-1.png" {
						return bmp, false
					}
					return nil, false
				},
			})
		})
	}, 960, 360)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	texts := strings.Join(tester.Texts(), " ")
	if !strings.Contains(texts, "%") {
		t.Fatalf("expected percent badge on generating image card, texts=%q", texts)
	}
	if strings.Contains(texts, m.ImgGenRetrying()) {
		t.Fatalf("normal generating state must not show retry caption, texts=%q", texts)
	}
	if emit == nil {
		t.Fatal("expected card to register Subscribe listener")
	}

	// 发送其他 callId 的噪声更新不得污染本卡片。
	otherPayload, _ := json.Marshal(map[string]any{
		"callId": "call-other",
		"retry":  cardRetryInfo{Attempt: 1, DelayMs: 1000, Reason: "502"},
	})
	emit("card.updated", otherPayload)
	tester.Frame()
	if tester.HasText(m.ImgGenRetrying()) {
		t.Fatalf("mismatched callId update must be ignored, texts=%q", tester.Texts())
	}

	// 命中本 callId 的重试进度应切换标题为「连接不稳，正在重试」。
	retryBytes, _ := json.Marshal(cardProgressPayload{
		Stage:       "generating",
		Model:       "gpt-image-1",
		ModelName:   "GPT Image 1",
		AspectRatio: "16:9",
		Count:       2,
		StartedAt:   startedAt,
		Retry:       &cardRetryInfo{Attempt: 1, DelayMs: 1200, Reason: "502"},
	})
	retryUpdate, _ := json.Marshal(map[string]any{
		"callId":     "call-gen",
		"liveOutput": string(progBytes) + "\n" + string(retryBytes) + "\n",
	})
	emit("card.updated", retryUpdate)
	tester.Frame()
	if !tester.HasText(m.ImgGenRetrying()) {
		t.Fatalf("retrying state should switch caption to %q, texts=%q", m.ImgGenRetrying(), tester.Texts())
	}

	// 收到完成事件后无缝从生成占位过渡到完成图片与模型/尺寸说明。
	doneDet, _ := json.Marshal(cardDetailsWire{
		Model:          "gpt-image-1",
		ModelName:      "GPT Image 1",
		RequestedCount: 1,
		Count:          1,
		Records: []cardRecordWire{{
			ID:        "rec-done-1",
			SessionID: "s1",
			Prompt:    "sunrise bay",
			ModelName: "GPT Image 1",
			MediaPath: "media://s1/out-1.png",
			Width:     1536,
			Height:    1024,
		}},
	})
	doneUpdate, _ := json.Marshal(map[string]any{
		"callId":  "call-gen",
		"done":    true,
		"details": json.RawMessage(doneDet),
	})
	emit("card.updated", doneUpdate)
	tester.Frame()
	if !tester.HasText("GPT Image 1 · 1536×1024") {
		t.Fatalf("expected completed caption after live transition, texts=%q", tester.Texts())
	}
	if _, ok := tester.Find(m.ImgGenMenuView()); !ok {
		t.Fatalf("expected clickable completed image tile, texts=%q", tester.Texts())
	}
	assertCleanCardSignals(t, tester)
}

func TestCardCompletedCaptionHoverTwoBtnAnnotateSaveRevealAndErrors(t *testing.T) {
	m := locales.In("zh-Hans")
	bmp1 := makeTestCardBitmap(160, 90, color.NRGBA{R: 60, G: 130, B: 220, A: 255})

	rec1 := cardRecordWire{
		ID:        "r1",
		SessionID: "s1",
		Prompt:    "harbor",
		Model:     "gpt-image-1",
		ModelName: "GPT Image 1",
		Width:     1536,
		Height:    1024,
		MediaPath: "media://s1/harbor.png",
	}
	detSingleBytes, _ := json.Marshal(cardDetailsWire{
		Model:          "gpt-image-1",
		ModelName:      "GPT Image 1",
		RequestedCount: 2,
		Count:          1,
		Records:        []cardRecordWire{rec1},
	})
	detQuotaBytes, _ := json.Marshal(cardDetailsWire{
		Model:     "gpt-image-1",
		ModelName: "GPT Image 1",
		ErrorInfo: &cardErrorInfo{Hint: cardErrorHintBilling, RetryAfterMs: 12 * 60_000, Detail: "quota detail"},
	})
	detKeyBytes, _ := json.Marshal(cardDetailsWire{
		Model:     "gpt-image-1",
		ModelName: "GPT Image 1",
		ErrorInfo: &cardErrorInfo{Hint: cardErrorHintKey},
	})
	detBlockedBytes, _ := json.Marshal(cardDetailsWire{
		Model:     "gpt-image-1",
		ModelName: "GPT Image 1",
		ErrorInfo: &cardErrorInfo{Hint: cardErrorHintBlocked},
	})

	ctxSingle, _ := json.Marshal(map[string]any{"sessionId": "s1", "callId": "c-single", "done": true, "details": json.RawMessage(detSingleBytes)})
	ctxQuota, _ := json.Marshal(map[string]any{"sessionId": "s1", "callId": "c-quota", "done": true, "isError": true, "details": json.RawMessage(detQuotaBytes)})
	ctxKey, _ := json.Marshal(map[string]any{"sessionId": "s1", "callId": "c-key", "done": true, "isError": true, "details": json.RawMessage(detKeyBytes)})
	ctxBlocked, _ := json.Marshal(map[string]any{"sessionId": "s1", "callId": "c-blocked", "done": true, "isError": true, "details": json.RawMessage(detBlockedBytes)})
	ctxGeneric, _ := json.Marshal(map[string]any{"sessionId": "s1", "callId": "c-gen-err", "done": true, "isError": true, "result": "upstream timeout"})

	var rpcCalls []pluginapi.MediaGalleryActionRequest
	var applied []pluginapi.MediaGalleryActionResponse
	var savedRefs []string
	var revealedRefs []string
	var annotateSrc string
	nextDerivedRef := "media://s1/harbor-marked.png"
	denyNextDownload := false

	callFn := func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		if method != pluginapi.MediaGalleryRPCAction {
			t.Errorf("unexpected RPC method %q", method)
			return
		}
		var req pluginapi.MediaGalleryActionRequest
		if err := json.Unmarshal(args, &req); err != nil {
			done(nil, err)
			return
		}
		rpcCalls = append(rpcCalls, req)
		var resp pluginapi.MediaGalleryActionResponse
		switch req.ActionID {
		case cardActionRecordAnnotation:
			resp = pluginapi.MediaGalleryActionResponse{
				OK:              true,
				Refresh:         true,
				SelectItemID:    "given-1",
				AttachMediaRefs: []string{req.Params["mediaRef"]},
				OpenSessionID:   req.Params["sessionId"],
			}
		case cardActionAttach:
			resp = pluginapi.MediaGalleryActionResponse{
				OK:              true,
				AttachMediaRefs: []string{req.Params["mediaRef"]},
				OpenSessionID:   req.Params["sessionId"],
			}
		case cardActionCopy:
			resp = pluginapi.MediaGalleryActionResponse{
				OK:           true,
				CopyMediaRef: req.Params["mediaRef"],
			}
		case cardActionDownload:
			if denyNextDownload {
				denyNextDownload = false
				done(nil, errors.New("download forbidden"))
				return
			}
			resp = pluginapi.MediaGalleryActionResponse{
				OK:           true,
				SelectItemID: req.ItemID,
			}
		case cardActionOpenInTab:
			resp = pluginapi.MediaGalleryActionResponse{
				OK:           true,
				SelectItemID: req.ItemID,
			}
		default:
			done(nil, errors.New("unexpected action"))
			return
		}
		raw, _ := json.Marshal(resp)
		done(raw, nil)
	}

	deps := Deps{
		Bitmap: func(ref string, _ int) (*ui.Bitmap, bool) {
			if ref == "media://s1/harbor.png" {
				return bmp1, false
			}
			return nil, false
		},
		Annotate: func(mediaRef string, saved func(string)) {
			annotateSrc = mediaRef
			saved(nextDerivedRef)
		},
		ApplyResult: func(resp pluginapi.MediaGalleryActionResponse) (ActionOutcome, error) {
			applied = append(applied, resp)
			return ActionOutcomeApplied, nil
		},
		SaveMedia: func(mediaRef string) error {
			savedRefs = append(savedRefs, mediaRef)
			return nil
		},
		RevealMedia: func(mediaRef string) error {
			revealedRefs = append(revealedRefs, mediaRef)
			return nil
		},
	}

	widthSig := ui.NewSignal[float32](880)
	tester := ui.NewTester(func() {
		ui.Column().Key("root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(12)).Children(func() {
			BuildCard(pluginsurface.View{
				SessionID:      "s1",
				Width:          widthSig,
				InitialContext: ctxSingle,
				Call:           callFn,
				Gesture: func(actionID, targetID string) (string, error) {
					return "gest-" + actionID + "-" + targetID, nil
				},
			}, deps)
			BuildCard(pluginsurface.View{SessionID: "s1", Width: widthSig, InitialContext: ctxQuota}, deps)
			BuildCard(pluginsurface.View{SessionID: "s1", Width: widthSig, InitialContext: ctxKey}, deps)
			BuildCard(pluginsurface.View{SessionID: "s1", Width: widthSig, InitialContext: ctxBlocked}, deps)
			BuildCard(pluginsurface.View{SessionID: "s1", Width: widthSig, InitialContext: ctxGeneric}, deps)
		})
	}, 960, 820)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	wantCaption := "GPT Image 1 · 1536×1024 · " + m.ImgGenPartial(1)
	if !tester.HasText(wantCaption) {
		t.Fatalf("expected completed caption %q, texts=%q", wantCaption, tester.Texts())
	}
	if !tester.HasText(m.ImgGenQuotaSpent("GPT Image 1")) || !tester.HasText(m.ImgGenResetsIn("12m")) {
		t.Fatalf("expected quota card title & reset time, texts=%q", tester.Texts())
	}
	if !tester.HasText(m.ImgGenNotAllowed("GPT Image 1")) || !tester.HasText(m.ImgGenRefused()) || !tester.HasText("upstream timeout") {
		t.Fatalf("expected key/blocked/generic error cards, texts=%q", tester.Texts())
	}

	// MF-09: 悬停卡片底部浮现且仅包含 2 钮（左编辑、右下载），严禁出现多余「附加」「复制」按钮。
	imgRect, ok := tester.Find(m.ImgGenMenuView())
	if !ok {
		t.Fatalf("expected clickable generated image, texts=%q", tester.Texts())
	}
	tester.MoveTo(ui.Point{X: imgRect.X + 20, Y: imgRect.Y + 20})
	tester.Frame()
	editRect, ok := tester.Find(m.ImgGenEditBtn())
	if !ok {
		t.Fatalf("expected hover edit button %q, texts=%q", m.ImgGenEditBtn(), tester.Texts())
	}
	if _, hasDL := tester.Find(m.ImgGenDownloadBtn()); !hasDL {
		t.Fatalf("expected hover download button %q", m.ImgGenDownloadBtn())
	}
	if _, hasExtraAttach := tester.Find(m.ImgGenMenuAddToChat()); hasExtraAttach {
		t.Fatalf("hover bar must match c9e681b7 2-button layout without attach button")
	}
	if _, hasExtraCopy := tester.Find(m.ImgGenMenuCopy()); hasExtraCopy {
		t.Fatalf("hover bar must match c9e681b7 2-button layout without copy button")
	}
	if editRect.Y < imgRect.Y+imgRect.H/2 {
		t.Fatalf("hover edit button should sit at bottom half of image: img=%+v edit=%+v", imgRect, editRect)
	}

	// 点击编辑：经 deps.Annotate + record_annotation RPC + ApplyResult 闭环。
	if err := tester.Click(m.ImgGenEditBtn()); err != nil {
		t.Fatalf("click edit: %v", err)
	}
	tester.Frame()
	if annotateSrc != "media://s1/harbor.png" {
		t.Fatalf("annotateSrc = %q, want media://s1/harbor.png", annotateSrc)
	}
	if len(rpcCalls) != 1 || rpcCalls[0].ActionID != cardActionRecordAnnotation || rpcCalls[0].Params["mediaRef"] != "media://s1/harbor-marked.png" {
		t.Fatalf("expected record_annotation RPC, got %+v", rpcCalls)
	}
	if len(applied) != 1 || len(applied[0].AttachMediaRefs) != 1 || applied[0].AttachMediaRefs[0] != "media://s1/harbor-marked.png" || applied[0].OpenSessionID != "s1" {
		t.Fatalf("expected ApplyResult with annotated mediaRef, got %+v", applied)
	}

	// 批注回调返回越权路径时直接拦截并局部报错，绝不发起 RPC。
	nextDerivedRef = "../escape.png"
	if err := tester.Click(m.ImgGenEditBtn()); err != nil {
		t.Fatalf("click edit with unsafe derived ref: %v", err)
	}
	tester.Frame()
	if len(rpcCalls) != 1 || !tester.HasText(m.ImgGenLoadFailed()) {
		t.Fatalf("unsafe derived mediaRef must fail locally without RPC: calls=%+v texts=%q", rpcCalls, tester.Texts())
	}

	// MF-11: 下载先经 download RPC 校验——拒绝时不调 deps.SaveMedia；通过后调 deps.SaveMedia 并清错误。
	denyNextDownload = true
	if err := tester.Click(m.ImgGenDownloadBtn()); err != nil {
		t.Fatalf("click denied download: %v", err)
	}
	tester.Frame()
	if len(savedRefs) != 0 || !tester.HasText("download forbidden") {
		t.Fatalf("denied download must not call SaveMedia and must show error: saved=%+v texts=%q", savedRefs, tester.Texts())
	}
	if err := tester.Click(m.ImgGenDownloadBtn()); err != nil {
		t.Fatalf("click allowed download: %v", err)
	}
	tester.Frame()
	if len(savedRefs) != 1 || savedRefs[0] != "media://s1/harbor.png" {
		t.Fatalf("expected deps.SaveMedia called after download RPC OK, got %+v", savedRefs)
	}
	if tester.HasText("download forbidden") {
		t.Fatalf("subsequent successful download should clear previous error, texts=%q", tester.Texts())
	}

	// MF-09: 验证右键 5 项辅助动作（新标签打开、加聊天、复制、访达显示 RevealMedia、下载）完整语义。
	ctrlProbe := newCardController(nil, nil, pluginsurface.View{
		SessionID: "s1",
		Call:      callFn,
		Gesture:   func(a, tgt string) (string, error) { return "tok-" + a + "-" + tgt, nil },
	}, deps, cardState{sessionID: "s1"})
	shot := cardShot{ID: "r1", SessionID: "s1", MediaRef: "media://s1/harbor.png", ValidMedia: true}
	ctrlProbe.openShotInTab(0, shot, ui.Rect{}, 0)
	ctrlProbe.dispatchAction(shot, cardActionAttach, nil)
	ctrlProbe.dispatchAction(shot, cardActionCopy, nil)
	ctrlProbe.revealShot(shot)
	if len(revealedRefs) != 1 || revealedRefs[0] != "media://s1/harbor.png" {
		t.Fatalf("expected deps.RevealMedia called with media://s1/harbor.png, got %+v", revealedRefs)
	}
	if len(rpcCalls) != 6 ||
		rpcCalls[3].ActionID != cardActionOpenInTab ||
		rpcCalls[4].ActionID != cardActionAttach ||
		rpcCalls[5].ActionID != cardActionCopy {
		t.Fatalf("unexpected RPC action sequence: %+v", rpcCalls)
	}
	if cardRevealMenuLabel(m) == "" {
		t.Fatal("cardRevealMenuLabel must return non-empty localized label")
	}
	assertCleanCardSignals(t, tester)
}

func TestCardMultiLightboxChromeFlightPopoutIsolationAndFlashZeroShift(t *testing.T) {
	m := locales.In("zh-Hans")
	bmp1 := makeTestCardBitmap(160, 90, color.NRGBA{R: 60, G: 130, B: 220, A: 255})
	bmp2 := makeTestCardBitmap(90, 160, color.NRGBA{R: 220, G: 120, B: 60, A: 255})

	detMulti, _ := json.Marshal(cardDetailsWire{
		Model:          "gpt-image-1",
		ModelName:      "GPT Image 1",
		RequestedCount: 2,
		Count:          2,
		Records: []cardRecordWire{
			{ID: "r1", SessionID: "s1", ToolCallID: "c-multi", Prompt: "harbor", Width: 1536, Height: 1024, MediaPath: "media://s1/a.png"},
			{ID: "r2", SessionID: "s1", ToolCallID: "c-multi", Prompt: "harbor 2", Width: 1024, Height: 1536, MediaPath: "media://s1/b.png"},
		},
	})
	initCtx, _ := json.Marshal(map[string]any{
		"sessionId": "s1",
		"callId":    "c-multi",
		"done":      true,
		"details":   json.RawMessage(detMulti),
	})

	type flightEv struct {
		mediaRef string
		from     ui.Rect
		to       ui.Rect
		opening  bool
	}
	var flights []flightEv
	var emit func(topic string, payload json.RawMessage)
	var savedRefs []string
	var copiedRefs []string
	var annotateOpened []string

	callFn := func(_ string, args json.RawMessage, done func(json.RawMessage, error)) {
		var req pluginapi.MediaGalleryActionRequest
		_ = json.Unmarshal(args, &req)
		resp := pluginapi.MediaGalleryActionResponse{OK: true, SelectItemID: req.ItemID}
		if req.ActionID == cardActionCopy {
			resp.CopyMediaRef = req.Params["mediaRef"]
		}
		raw, _ := json.Marshal(resp)
		done(raw, nil)
	}

	deps := Deps{
		Bitmap: func(ref string, _ int) (*ui.Bitmap, bool) {
			switch ref {
			case "media://s1/a.png":
				return bmp1, false
			case "media://s1/b.png":
				return bmp2, false
			default:
				return nil, false
			}
		},
		Annotate: func(mediaRef string, _ func(string)) {
			annotateOpened = append(annotateOpened, mediaRef)
		},
		ApplyResult: func(resp pluginapi.MediaGalleryActionResponse) (ActionOutcome, error) {
			if resp.CopyMediaRef != "" {
				copiedRefs = append(copiedRefs, resp.CopyMediaRef)
			}
			return ActionOutcomeApplied, nil
		},
		SaveMedia: func(mediaRef string) error {
			savedRefs = append(savedRefs, mediaRef)
			return nil
		},
		Flight: func(_, mediaRef string, from, to ui.Rect, opening bool) {
			flights = append(flights, flightEv{mediaRef: mediaRef, from: from, to: to, opening: opening})
		},
	}

	// 主窗与独立副窗分别挂载，验证灯箱归属各自窗口绝不串弹。
	mainTester := ui.NewTester(func() {
		ui.Column().Key("main-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			BuildCard(pluginsurface.View{
				PaneID:         "main",
				SessionID:      "s1",
				InitialContext: initCtx,
				Call:           callFn,
			}, deps)
		})
	}, 960, 480)
	mainTester.SetLocale("zh-Hans")
	mainTester.Frame()

	popTester := ui.NewTester(func() {
		ui.Column().Key("pop-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			BuildCard(pluginsurface.View{
				PaneID:         "popout:s1",
				Popout:         true,
				SessionID:      "s1",
				InitialContext: initCtx,
				Call:           callFn,
				Subscribe: func(receive func(topic string, payload json.RawMessage)) func() {
					emit = receive
					return func() { emit = nil }
				},
			}, deps)
		})
	}, 960, 480)
	popTester.SetLocale("zh-Hans")
	popTester.Frame()

	// 定位闪烁不得引起图片矩形偏移（零抖动）。
	beforeRect, ok := popTester.Find(m.ImgGenMenuView())
	if !ok {
		t.Fatal("expected image tile in popout tester")
	}
	emit("image.locate", json.RawMessage(`{"callId":"c-multi","flashMedia":"media://s1/a.png"}`))
	popTester.Frame()
	afterRect, ok := popTester.Find(m.ImgGenMenuView())
	if !ok || beforeRect.X != afterRect.X || beforeRect.Y != afterRect.Y {
		t.Fatalf("flash outline must not shift card layout: before=%+v after=%+v", beforeRect, afterRect)
	}

	// 在副窗点击图片打开多图灯箱：首帧测量 rest 后再经 OnRestRectUpdated 触发非零目标矩形的 opening 飞入。
	if err := popTester.Click(m.ImgGenMenuView()); err != nil {
		t.Fatalf("click image tile in popout: %v", err)
	}
	popTester.Frame()
	popTester.Frame()
	mainTester.Frame()
	if !popTester.HasText("1 / 2") {
		t.Fatalf("expected multi-image lightbox pager 1 / 2 in popout, texts=%q", popTester.Texts())
	}
	if mainTester.HasText("1 / 2") {
		t.Fatalf("popout lightbox must not leak to main window, main texts=%q", mainTester.Texts())
	}
	if len(flights) != 1 || !flights[0].opening || flights[0].mediaRef != "media://s1/a.png" {
		t.Fatalf("expected 1 opening flight event, got %+v", flights)
	}
	if flights[0].to.W <= 0 || flights[0].to.H <= 0 {
		t.Fatalf("MF-10: opening flight must carry measured non-zero target rest rect, got %+v", flights[0].to)
	}

	// MF-09: 验证灯箱 1:1 控件布局——右上 4 钮（批注/复制/下载/关闭）+ 左下缩放条（-/real%/+/适应）+ 底中页码，无多余 Attach 钮。
	for _, wantLabel := range []string{
		m.AnnotateButton(),
		m.LightboxCopyLabel(),
		m.LightboxSaveAsLabel(),
		m.LightboxCloseLabel(),
		m.LightboxZoomOutLabel(),
		m.LightboxZoomResetLabel(),
		m.LightboxZoomInLabel(),
	} {
		if _, found := popTester.Find(wantLabel); !found {
			t.Fatalf("expected lightbox control %q, texts=%q", wantLabel, popTester.Texts())
		}
	}
	if _, extraAttach := popTester.Find(m.ImgGenMenuAddToChat()); extraAttach {
		t.Fatal("lightbox toolbar must not include unauthorized attach button")
	}
	pagerRect, ok := popTester.Find("1 / 2")
	if !ok || pagerRect.Y < 240 {
		t.Fatalf("pager 1 / 2 should be centered at bottom of lightbox, got rect=%+v", pagerRect)
	}
	zoomRect, ok := popTester.Find(m.LightboxZoomResetLabel())
	if !ok || zoomRect.Y < 240 || zoomRect.X > 480 {
		t.Fatalf("zoom bar should sit at bottom-left of lightbox, got rect=%+v", zoomRect)
	}

	// 放大后出现「适应」按钮，点击复位后消失。
	if _, hasFitBefore := popTester.Find(m.LightboxZoomFitLabel()); hasFitBefore {
		t.Fatal("fit button must stay hidden before zoom/pan")
	}
	if err := popTester.Click(m.LightboxZoomInLabel()); err != nil {
		t.Fatalf("click zoom in: %v", err)
	}
	popTester.Frame()
	if _, hasFitAfter := popTester.Find(m.LightboxZoomFitLabel()); !hasFitAfter {
		t.Fatalf("fit button must appear after zooming in, texts=%q", popTester.Texts())
	}
	if err := popTester.Click(m.LightboxZoomFitLabel()); err != nil {
		t.Fatalf("click zoom fit: %v", err)
	}
	popTester.Frame()
	if _, hasFitReset := popTester.Find(m.LightboxZoomFitLabel()); hasFitReset {
		t.Fatal("fit button must hide again after reset")
	}

	// 点击复制与下载：验证复制成功（含 1500ms 绿勾定时器）与 SaveMedia 调用。
	if err := popTester.Click(m.LightboxCopyLabel()); err != nil {
		t.Fatalf("click lightbox copy: %v", err)
	}
	popTester.Frame()
	if len(copiedRefs) != 1 || copiedRefs[0] != "media://s1/a.png" {
		t.Fatalf("expected lightbox copy ApplyResult, got %+v", copiedRefs)
	}
	popTester.Advance(1600 * time.Millisecond)
	popTester.Frame()
	if err := popTester.Click(m.LightboxSaveAsLabel()); err != nil {
		t.Fatalf("click lightbox save: %v", err)
	}
	popTester.Frame()
	if len(savedRefs) != 1 || savedRefs[0] != "media://s1/a.png" {
		t.Fatalf("expected lightbox save to call deps.SaveMedia, got %+v", savedRefs)
	}

	// 切下一张验证 2 / 2，再点击批注验证先关灯箱再调 deps.Annotate，并触发第二张关闭回飞。
	if err := popTester.Click(m.LightboxNext()); err != nil {
		t.Fatalf("click lightbox next: %v", err)
	}
	popTester.Frame()
	if !popTester.HasText("2 / 2") {
		t.Fatalf("expected pager 2 / 2 after next, texts=%q", popTester.Texts())
	}
	if err := popTester.Click(m.AnnotateButton()); err != nil {
		t.Fatalf("click lightbox annotate: %v", err)
	}
	popTester.Frame()
	if len(annotateOpened) != 1 || annotateOpened[0] != "media://s1/b.png" {
		t.Fatalf("expected lightbox annotate called for second shot, got %+v", annotateOpened)
	}
	if len(flights) != 2 || flights[1].opening || flights[1].mediaRef != "media://s1/b.png" {
		t.Fatalf("expected closing flight event when closing lightbox for annotate, got %+v", flights)
	}
	assertCleanCardSignals(t, popTester)
	assertCleanCardSignals(t, mainTester)
}

func TestCardDisposedGuardsLateRPCCallbacksAndAnnotate(t *testing.T) {
	m := locales.In("zh-Hans")
	bmp := makeTestCardBitmap(128, 128, color.NRGBA{R: 90, G: 160, B: 210, A: 255})
	det, _ := json.Marshal(cardDetailsWire{
		ModelName: "GPT Image 1",
		Count:     1,
		Records:   []cardRecordWire{{ID: "r1", SessionID: "s1", MediaPath: "media://s1/late.png", Width: 512, Height: 512}},
	})
	initCtx, _ := json.Marshal(map[string]any{"sessionId": "s1", "callId": "c-dispose", "done": true, "details": json.RawMessage(det)})

	var pendingRPCs []func(json.RawMessage, error)
	var pendingAnnotate func(string)
	var emit func(string, json.RawMessage)
	applyCalls := 0
	saveCalls := 0
	rpcCount := 0

	mountedSig := ui.NewSignal(true)
	tester := ui.NewTester(func() {
		ui.Column().Key("dispose-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			ui.Show(mountedSig.Get, func() {
				BuildCard(pluginsurface.View{
					SessionID:      "s1",
					InitialContext: initCtx,
					Call: func(_ string, _ json.RawMessage, done func(json.RawMessage, error)) {
						rpcCount++
						pendingRPCs = append(pendingRPCs, done)
					},
					Subscribe: func(receive func(string, json.RawMessage)) func() {
						emit = receive
						return func() {}
					},
				}, Deps{
					Bitmap: func(ref string, _ int) (*ui.Bitmap, bool) {
						if ref == "media://s1/late.png" {
							return bmp, false
						}
						return nil, false
					},
					Annotate: func(_ string, saved func(string)) {
						pendingAnnotate = saved
					},
					ApplyResult: func(_ pluginapi.MediaGalleryActionResponse) (ActionOutcome, error) {
						applyCalls++
						return ActionOutcomeApplied, nil
					},
					SaveMedia: func(_ string) error {
						saveCalls++
						return nil
					},
				})
			})
		})
	}, 960, 400)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 悬停并分别发起在途下载 RPC 与在途批注回调，随后在回调返回前卸载卡片。
	imgRect, ok := tester.Find(m.ImgGenMenuView())
	if !ok {
		t.Fatal("expected image tile before unmount")
	}
	tester.MoveTo(ui.Point{X: imgRect.X + 20, Y: imgRect.Y + 20})
	tester.Frame()
	if err := tester.Click(m.ImgGenDownloadBtn()); err != nil {
		t.Fatalf("click download before unmount: %v", err)
	}
	if err := tester.Click(m.ImgGenEditBtn()); err != nil {
		t.Fatalf("click edit before unmount: %v", err)
	}
	tester.Frame()
	if len(pendingRPCs) != 1 || pendingAnnotate == nil || emit == nil {
		t.Fatalf("expected pending RPC + annotate + subscribe before unmount: rpcs=%d ann=%v emit=%v", len(pendingRPCs), pendingAnnotate != nil, emit != nil)
	}

	mountedSig.Set(false)
	tester.Frame()

	// 卸载后迟到回调全部到达：disposed 守卫必须静默拦截，不得写信号、调 ApplyResult/SaveMedia 或续发 RPC。
	okRaw, _ := json.Marshal(pluginapi.MediaGalleryActionResponse{OK: true, SelectItemID: "r1"})
	pendingRPCs[0](okRaw, nil)
	pendingAnnotate("media://s1/late-derived.png")
	emit("card.updated", json.RawMessage(`{"callId":"c-dispose","status":"error"}`))
	tester.Frame()

	if applyCalls != 0 || saveCalls != 0 || rpcCount != 1 {
		t.Fatalf("disposed card must drop late callbacks: apply=%d save=%d rpcCount=%d", applyCalls, saveCalls, rpcCount)
	}
	assertCleanCardSignals(t, tester)
}

func TestCardAsyncBitmapInvalidRefDeletedSessionAndReactiveThemeLocale(t *testing.T) {
	mZH := locales.In("zh-Hans")
	mEN := locales.In("en")
	bmpReady := makeTestCardBitmap(128, 128, color.NRGBA{R: 80, G: 190, B: 120, A: 255})

	// 1. 异步位图加载（初始 nil -> 稍后信号就绪）与超时失效 + 非法越权媒体引用立即拒绝。
	loadedSig := ui.NewSignal(false)
	var bitmapLookups []string
	var emit func(topic string, payload json.RawMessage)

	detMixed, _ := json.Marshal(cardDetailsWire{
		ModelName:      "GPT Image 1",
		RequestedCount: 3,
		Count:          3,
		Records: []cardRecordWire{
			{ID: "ok-async", SessionID: "s1", MediaPath: "media://s1/async.png", Width: 512, Height: 512},
			{ID: "missing-timeout", SessionID: "s1", MediaPath: "media://s1/missing.png", Width: 512, Height: 512},
			{ID: "bad-unsafe", SessionID: "s1", MediaPath: "../etc/passwd", Width: 512, Height: 512},
		},
	})
	initCtx, _ := json.Marshal(map[string]any{
		"sessionId": "s1",
		"callId":    "c-mixed",
		"done":      true,
		"details":   json.RawMessage(detMixed),
	})

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		palRes := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: darkSig.Get(), Accent: theme.AccentBlue, Contrast: 0.6}
		})
		theme.Bind(palRes)
		ui.Column().Key("mixed-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			BuildCard(pluginsurface.View{
				SessionID:      "s1",
				InitialContext: initCtx,
				Subscribe: func(receive func(topic string, payload json.RawMessage)) func() {
					emit = receive
					return func() { emit = nil }
				},
			}, Deps{
				Bitmap: func(ref string, _ int) (*ui.Bitmap, bool) {
					bitmapLookups = append(bitmapLookups, ref)
					if ref == "media://s1/async.png" && loadedSig.Get() {
						return bmpReady, false
					}
					return nil, true
				},
			})
		})
	}, 960, 480)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	for _, ref := range bitmapLookups {
		if ref == "../etc/passwd" {
			t.Fatalf("unsafe media ref must never be passed to deps.Bitmap: %+v", bitmapLookups)
		}
	}
	// bad-unsafe 立即展示加载失败，而 async/missing 尚在加载态（只有 1 个失败提示）。
	failCount := 0
	for _, txt := range tester.Texts() {
		if txt == mZH.ImgGenLoadFailed() {
			failCount++
		}
	}
	if failCount != 1 {
		t.Fatalf("expected exactly 1 immediate load failure (unsafe ref), got %d texts=%q", failCount, tester.Texts())
	}

	// 异步位图就绪后 ok-async 正常加载，missing-timeout 在超时后收敛为失败态。
	loadedSig.Set(true)
	tester.Frame()
	tester.Advance(cardBitmapLoadTimeout + time.Second)
	tester.Frame()

	failCount = 0
	for _, txt := range tester.Texts() {
		if txt == mZH.ImgGenLoadFailed() {
			failCount++
		}
	}
	if failCount != 2 {
		t.Fatalf("expected 2 load failures (unsafe + timed out) and 1 loaded image, got %d texts=%q", failCount, tester.Texts())
	}

	// 热切深色主题与英文语言，零重建且文案原地刷新为英文。
	darkSig.Set(true)
	tester.SetLocale("en")
	tester.Frame()
	if !tester.HasText(mEN.ImgGenLoadFailed()) {
		t.Fatalf("expected locale switch to update load-failed text to %q, texts=%q", mEN.ImgGenLoadFailed(), tester.Texts())
	}

	// 收到会话删除事件后，清空已失效图片记录并切换至失效错误态（W24）。
	emit("session.deleted", json.RawMessage(`{"sessionId":"s1"}`))
	tester.Frame()
	if _, ok := tester.Find(mEN.ImgGenMenuView()); ok {
		t.Fatalf("deleted session card must not keep stale clickable media tiles, texts=%q", tester.Texts())
	}
	if !tester.HasText(mEN.ImgGenLoadFailed()) {
		t.Fatalf("deleted session card should show invalidated state, texts=%q", tester.Texts())
	}
	assertCleanCardSignals(t, tester)
}

func TestCardImmediateBitmapFailurePendingLocateTTLAndLightboxOwnership(t *testing.T) {
	m := locales.In("zh-Hans")
	bmp1 := makeTestCardBitmap(160, 120, color.NRGBA{R: 90, G: 150, B: 230, A: 255})
	bmp2 := makeTestCardBitmap(160, 120, color.NRGBA{R: 230, G: 110, B: 80, A: 255})

	// 1. Deps.Bitmap 返回 (nil, false) 时须首帧即刻展示加载失败，无需空转 8 秒超时。
	detBroken, _ := json.Marshal(cardDetailsWire{
		ModelName: "GPT Image 1",
		Count:     1,
		Records:   []cardRecordWire{{ID: "r-broken", SessionID: "s-imm", MediaPath: "media://s-imm/broken.png", Width: 512, Height: 512}},
	})
	ctxBroken, _ := json.Marshal(map[string]any{"sessionId": "s-imm", "callId": "c-broken", "done": true, "details": json.RawMessage(detBroken)})
	brokenTester := ui.NewTester(func() {
		ui.Column().Key("imm-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			BuildCard(pluginsurface.View{SessionID: "s-imm", InitialContext: ctxBroken}, Deps{
				Bitmap: func(string, int) (*ui.Bitmap, bool) { return nil, false },
			})
		})
	}, 720, 320)
	t.Cleanup(brokenTester.Close)
	brokenTester.SetLocale("zh-Hans")
	brokenTester.Frame()
	if !brokenTester.HasText(m.ImgGenLoadFailed()) {
		t.Fatalf("expected immediate load-failed state when Bitmap returns (nil, false), texts=%q", brokenTester.Texts())
	}
	assertCleanCardSignals(t, brokenTester)

	// 2. 延迟挂载消费 5s TTL 待定位目标（未过期命中、已过期忽略），且灯箱生命周期驱动 SetLightboxOwned。
	pendingCardLocates = map[string]pendingCardLocate{}
	now := time.Now()
	SetPendingCardLocate("s-loc", "c-delayed", "media://s-loc/a.png", now)

	detTwo, _ := json.Marshal(cardDetailsWire{
		ModelName: "GPT Image 1",
		Count:     2,
		Records: []cardRecordWire{
			{ID: "r1", SessionID: "s-loc", MediaPath: "media://s-loc/a.png", Width: 512, Height: 512},
			{ID: "r2", SessionID: "s-loc", MediaPath: "media://s-loc/b.png", Width: 512, Height: 512},
		},
	})
	ctxDelayed, _ := json.Marshal(map[string]any{"sessionId": "s-loc", "callId": "c-delayed", "done": true, "details": json.RawMessage(detTwo)})

	var ownedLog []string
	var cardStateSeen cardState
	cardStateSeen.sessionID = "s-loc"
	cardStateSeen.callID = "c-delayed"
	// 先验证超过 5s TTL 的待定位条目不会被消费。
	SetPendingCardLocate("s-expired", "c-expired", "", now.Add(-pendingCardLocateTTL-time.Second))
	if consumePendingCardLocate(cardState{sessionID: "s-expired", callID: "c-expired"}, now) {
		t.Fatal("expired pending locate must not be consumed")
	}

	locTester := ui.NewTester(func() {
		ui.Column().Key("loc-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			BuildCard(pluginsurface.View{SessionID: "s-loc", WindowID: "win-loc", InitialContext: ctxDelayed}, Deps{
				Bitmap: func(ref string, _ int) (*ui.Bitmap, bool) {
					switch ref {
					case "media://s-loc/a.png":
						return bmp1, false
					case "media://s-loc/b.png":
						return bmp2, false
					default:
						return nil, false
					}
				},
				SetLightboxOwned: func(ref string) {
					ownedLog = append(ownedLog, ref)
				},
			})
		})
	}, 960, 560)
	t.Cleanup(locTester.Close)
	locTester.SetLocale("zh-Hans")
	locTester.Frame()
	if _, stillPending := pendingCardLocates["s-loc"]; stillPending {
		t.Fatal("expected delayed mounted card to consume pending card locate entry")
	}

	// 点击首图打开灯箱 -> SetLightboxOwned(a.png) -> 切下一张 -> SetLightboxOwned(b.png) -> 批注关闭 -> SetLightboxOwned("")。
	if err := locTester.Click(m.ImgGenMenuView()); err != nil {
		t.Fatalf("open card lightbox: %v", err)
	}
	locTester.Frame()
	if err := locTester.Click(m.LightboxNext()); err != nil {
		t.Fatalf("step card lightbox next: %v", err)
	}
	locTester.Frame()
	locTester.Key(0, ui.KeyEscape)
	locTester.Advance(400 * time.Millisecond)
	locTester.Frame()

	joinedOwned := strings.Join(ownedLog, ",")
	if !strings.Contains(joinedOwned, "media://s-loc/a.png") ||
		!strings.Contains(joinedOwned, "media://s-loc/b.png") ||
		ownedLog[len(ownedLog)-1] != "" {
		t.Fatalf("expected SetLightboxOwned lifecycle a.png -> b.png -> '', got %v", ownedLog)
	}
	assertCleanCardSignals(t, locTester)
}
