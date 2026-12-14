package image

import (
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"math"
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

type recordedFlight struct {
	Key      string
	MediaRef string
	From     ui.Rect
	To       ui.Rect
	Opening  bool
}

type recordedActionCall struct {
	ItemID   string
	ActionID string
	Params   map[string]string
}

type recordedLocateCall struct {
	SessionID string
	CallID    string
	MediaRef  string
}

type galleryTestHarness struct {
	items             []pluginapi.MediaGalleryItem
	details           map[string]pluginapi.MediaGalleryDetailResponse
	detailMetas       map[string]galleryDetailMeta
	detailMetaCalls   []string
	panelWidth        float32
	panelWidthErr     error
	listErr           error
	actionErr         error
	applyResultErr    error
	saveMediaErr      error
	savedMediaRefs    []string
	setWidthCalls     []float32
	actionCalls       []recordedActionCall
	appliedResults    []pluginapi.MediaGalleryActionResponse
	flights           []recordedFlight
	lightboxOwned     []string
	locateCalls       []recordedLocateCall
	forceOutcome      *ActionOutcome
	delayAction       bool
	pendingActionDone func()
	annotateRef       string
	annotateSavedCB   func(string)
	actionHandler     func(pluginapi.MediaGalleryActionRequest) (pluginapi.MediaGalleryActionResponse, error)
	bitmaps           map[string]*ui.Bitmap
	bitmapVer         *ui.Signal[uint64]
	subscribers       []func(string, json.RawMessage)
	widthSig          *ui.Signal[float32]
	heightSig         *ui.Signal[float32]
	shownSig          *ui.Signal[bool]
	initialCtx        json.RawMessage
}

func newGalleryTestHarness(w, h float32) *galleryTestHarness {
	return &galleryTestHarness{
		details:     map[string]pluginapi.MediaGalleryDetailResponse{},
		detailMetas: map[string]galleryDetailMeta{},
		bitmaps:     map[string]*ui.Bitmap{},
		bitmapVer:   ui.NewSignal[uint64](0),
		widthSig:    ui.NewSignal(w),
		heightSig:   ui.NewSignal(h),
		shownSig:    ui.NewSignal(true),
	}
}

func (h *galleryTestHarness) setBitmap(ref string, bmp *ui.Bitmap) {
	h.bitmaps[ref] = bmp
	h.bitmapVer.Set(h.bitmapVer.Peek() + 1)
}

func (h *galleryTestHarness) emit(topic string, payload any) {
	raw := marshalJSON(payload)
	subs := make([]func(string, json.RawMessage), len(h.subscribers))
	copy(subs, h.subscribers)
	for _, fn := range subs {
		fn(topic, raw)
	}
}

func (h *galleryTestHarness) view() pluginsurface.View {
	return pluginsurface.View{
		PluginID:       "plume.image",
		SlotID:         "gallery",
		SurfaceID:      "gallery-test-1",
		MountSeq:       1,
		Width:          h.widthSig,
		Height:         h.heightSig,
		Shown:          h.shownSig,
		InitialContext: h.initialCtx,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			h.handleRPC(method, args, done)
		},
		Subscribe: func(receive func(string, json.RawMessage)) func() {
			h.subscribers = append(h.subscribers, receive)
			idx := len(h.subscribers) - 1
			return func() {
				if idx >= 0 && idx < len(h.subscribers) {
					h.subscribers[idx] = func(string, json.RawMessage) {}
				}
			}
		},
	}
}

func (h *galleryTestHarness) deps() Deps {
	return Deps{
		Bitmap: func(mediaRef string, _ int) (*ui.Bitmap, bool) {
			_ = h.bitmapVer.Get()
			bmp := h.bitmaps[mediaRef]
			return bmp, false
		},
		Annotate: func(mediaRef string, saved func(string)) {
			h.annotateRef = mediaRef
			h.annotateSavedCB = saved
		},
		ApplyResult: func(resp pluginapi.MediaGalleryActionResponse) (ActionOutcome, error) {
			h.appliedResults = append(h.appliedResults, resp)
			if h.applyResultErr != nil {
				return ActionOutcomeApplied, h.applyResultErr
			}
			if h.forceOutcome != nil {
				return *h.forceOutcome, nil
			}
			if strings.TrimSpace(resp.DraftText) != "" {
				return ActionOutcomeDirectSent, nil
			}
			if len(resp.AttachMediaRefs) > 0 {
				return ActionOutcomeDrafted, nil
			}
			return ActionOutcomeApplied, nil
		},
		Flight: func(key, mediaRef string, from, to ui.Rect, opening bool) {
			h.flights = append(h.flights, recordedFlight{
				Key: key, MediaRef: mediaRef, From: from, To: to, Opening: opening,
			})
		},
		SetLightboxOwned: func(mediaRef string) {
			h.lightboxOwned = append(h.lightboxOwned, mediaRef)
		},
		LocateInSession: func(sessionID, callID, mediaRef string) {
			h.locateCalls = append(h.locateCalls, recordedLocateCall{
				SessionID: sessionID, CallID: callID, MediaRef: mediaRef,
			})
		},
		SaveMedia: func(mediaRef string) error {
			h.savedMediaRefs = append(h.savedMediaRefs, mediaRef)
			return h.saveMediaErr
		},
	}
}

func (h *galleryTestHarness) handleRPC(method string, args json.RawMessage, done func(json.RawMessage, error)) {
	switch method {
	case rpcImageGetPanelWidth:
		done(marshalJSON(panelWidthPayload{Width: h.panelWidth}), nil)
	case rpcImageSetPanelWidth:
		var req panelWidthPayload
		_ = decodeJSON(args, &req)
		h.setWidthCalls = append(h.setWidthCalls, req.Width)
		if h.panelWidthErr != nil {
			done(nil, h.panelWidthErr)
			return
		}
		h.panelWidth = req.Width
		done(marshalJSON(panelWidthPayload{Width: req.Width}), nil)
	case rpcImageDetailMeta:
		var req detailMetaRequest
		_ = decodeJSON(args, &req)
		h.detailMetaCalls = append(h.detailMetaCalls, req.ID)
		if meta, ok := h.detailMetas[req.ID]; ok {
			done(marshalJSON(meta), nil)
			return
		}
		done(marshalJSON(galleryDetailMeta{}), nil)
	case rpcMediaGalleryList:
		if h.listErr != nil {
			done(nil, h.listErr)
			return
		}
		var req pluginapi.MediaGalleryListRequest
		_ = decodeJSON(args, &req)
		out := make([]pluginapi.MediaGalleryItem, 0, len(h.items))
		for _, it := range h.items {
			if req.Query == "" || matchesGalleryQuery(it, req.Query) {
				out = append(out, it)
			}
		}
		done(marshalJSON(pluginapi.MediaGalleryListResponse{
			Items:        out,
			Total:        len(out),
			EmptyLibrary: len(h.items) == 0,
		}), nil)
	case rpcMediaGalleryDetail:
		var req pluginapi.MediaGalleryDetailRequest
		_ = decodeJSON(args, &req)
		if det, ok := h.details[req.ItemID]; ok {
			done(marshalJSON(det), nil)
			return
		}
		for _, it := range h.items {
			if it.ID == req.ItemID || it.MediaRef == req.ItemID {
				done(marshalJSON(pluginapi.MediaGalleryDetailResponse{
					Item:   it,
					Family: []pluginapi.MediaGalleryItem{it},
				}), nil)
				return
			}
		}
		done(nil, errors.New("not found"))
	case rpcMediaGalleryAction:
		var req pluginapi.MediaGalleryActionRequest
		_ = decodeJSON(args, &req)
		h.actionCalls = append(h.actionCalls, recordedActionCall{
			ItemID: req.ItemID, ActionID: req.ActionID, Params: req.Params,
		})
		if h.actionErr != nil {
			done(nil, h.actionErr)
			return
		}
		if h.actionHandler != nil {
			resp, err := h.actionHandler(req)
			done(marshalJSON(resp), err)
			return
		}
		if h.delayAction {
			resp := h.defaultActionResp(req)
			h.pendingActionDone = func() {
				done(marshalJSON(resp), nil)
			}
			return
		}
		done(marshalJSON(h.defaultActionResp(req)), nil)
	default:
		done(nil, errors.New("unsupported method: "+method))
	}
}

func (h *galleryTestHarness) defaultActionResp(req pluginapi.MediaGalleryActionRequest) pluginapi.MediaGalleryActionResponse {
	switch req.ActionID {
	case actionGalleryCopy:
		for _, it := range h.items {
			if it.ID == req.ItemID {
				return pluginapi.MediaGalleryActionResponse{OK: true, CopyMediaRef: it.MediaRef}
			}
		}
		return pluginapi.MediaGalleryActionResponse{OK: true}
	case actionGalleryOpenSession:
		for _, it := range h.items {
			if it.ID == req.ItemID {
				return pluginapi.MediaGalleryActionResponse{OK: true, OpenSessionID: it.SessionID}
			}
		}
		return pluginapi.MediaGalleryActionResponse{OK: true}
	case actionGalleryAttach:
		refs := []string{}
		for _, it := range h.items {
			if it.ID == req.ItemID {
				refs = append(refs, it.MediaRef)
				break
			}
		}
		if extra := req.Params["extraMediaRef"]; extra != "" {
			refs = append(refs, extra)
		}
		return pluginapi.MediaGalleryActionResponse{
			OK:              true,
			AttachMediaRefs: refs,
			DraftText:       req.Params["draftText"],
		}
	case actionGalleryRecordAnnotation:
		return pluginapi.MediaGalleryActionResponse{
			OK:           true,
			Refresh:      true,
			SelectItemID: "ann-" + req.ItemID,
		}
	default:
		return pluginapi.MediaGalleryActionResponse{OK: true}
	}
}

func makeSolidBitmap(w, h int, col color.NRGBA) *ui.Bitmap {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, col)
		}
	}
	return ui.NewBitmap(img)
}

func assertCleanGallerySignals(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if untracked := tester.Untracked(); len(untracked) > 0 {
		t.Fatalf("unexpected untracked signal reads: %+v", untracked)
	}
	if static := tester.StaticEffects(); len(static) > 0 {
		t.Fatalf("unexpected static effects: %+v", static)
	}
}

func mountGalleryTester(t *testing.T, h *galleryTestHarness, w, hgt float32, darkSig, reducedSig *ui.Signal[bool], mounts *int) *ui.Tester {
	t.Helper()
	if darkSig == nil {
		darkSig = ui.NewSignal(false)
	}
	if reducedSig == nil {
		reducedSig = ui.NewSignal(false)
	}
	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   theme.AccentBlue,
				Contrast: 0.5,
				Reduced:  reducedSig.Get(),
			}
		})
		theme.Bind(res)
		if mounts != nil {
			*mounts++
		}
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildGallery(h.view(), h.deps())
		})
	}, w, hgt)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	return tester
}

func TestGalleryAlbumDayHeadingsJustifiedRowsChipAndSearch(t *testing.T) {
	h := newGalleryTestHarness(1040, 720)
	h.setBitmap("media://s1/wide.png", makeSolidBitmap(160, 90, color.NRGBA{R: 70, G: 130, B: 220, A: 255}))
	h.setBitmap("media://s1/tall.png", makeSolidBitmap(90, 180, color.NRGBA{R: 220, G: 120, B: 70, A: 255}))
	h.setBitmap("media://s2/sq.png", makeSolidBitmap(120, 120, color.NRGBA{R: 80, G: 180, B: 110, A: 255}))

	m := locales.In("zh-Hans")
	var testerNow time.Time
	darkSig := ui.NewSignal(false)
	reducedSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		testerNow = ui.Current().Now()
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: darkSig.Get(), Accent: theme.AccentBlue, Contrast: 0.5, Reduced: reducedSig.Get()}
		})
		theme.Bind(res)
		BuildGallery(h.view(), h.deps())
	}, 1040, 720)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	// 1. 空库态展示空提示且隐藏搜索框。
	if !tester.HasText(m.GalleryEmptyTitle()) || !tester.HasText(m.GalleryEmptyBody()) {
		t.Fatalf("expected empty library state, texts=%v", tester.Texts())
	}
	if _, foundSearch := tester.Find(m.GallerySearchPlaceholder()); foundSearch {
		t.Fatal("expected search box hidden when library is empty")
	}

	// 2. 注入今天（16:9 宽图 + 1:2 竖图组成 2 步家族）与昨天（1:1 方图）。
	now := testerNow.In(time.Local)
	todayTime := time.Date(now.Year(), now.Month(), now.Day(), 14, 20, 0, 0, time.Local)
	yestTime := todayTime.AddDate(0, 0, -1)
	h.items = []pluginapi.MediaGalleryItem{
		{
			ID: "r2", Kind: "drawn", SessionID: "s1", SessionTitle: "海边海报",
			Title: "竖版霓虹街景", Prompt: "vertical neon alley", Model: "GPT Image 1",
			Width: 900, Height: 1800, MediaRef: "media://s1/tall.png",
			CreatedAtUnix: todayTime.Unix(), FamilySize: 2, ParentIDs: []string{"r1"},
		},
		{
			ID: "r1", Kind: "drawn", SessionID: "s1", SessionTitle: "海边海报",
			Title: "蓝天白帆", Prompt: "blue sky sailboat", Model: "GPT Image 1",
			Width: 1600, Height: 900, MediaRef: "media://s1/wide.png",
			CreatedAtUnix: todayTime.Add(-10 * time.Minute).Unix(), FamilySize: 2,
		},
		{
			ID: "r3", Kind: "drawn", SessionID: "s2", SessionTitle: "猫猫头像",
			Title: "橘猫喝咖啡", Prompt: "orange tabby coffee", Model: "Seedream",
			Width: 1024, Height: 1024, MediaRef: "media://s2/sq.png",
			CreatedAtUnix: yestTime.Unix(), FamilySize: 1,
		},
	}
	h.emit("gallery.updated", nil)
	tester.Frame()

	if !tester.HasText(m.GalleryToday()) || !tester.HasText(m.GalleryYesterday()) {
		t.Fatalf("expected Today and Yesterday headings, texts=%v", tester.Texts())
	}
	if !tester.HasText(m.GalleryCountLabel(3)) {
		t.Fatalf("expected count label 3, texts=%v", tester.Texts())
	}

	// 验证同日 Justify 排版等高且保持各自宽高比。
	rWide, okW := tester.Find("蓝天白帆")
	rTall, okT := tester.Find("竖版霓虹街景")
	if !okW || !okT {
		t.Fatalf("expected tiles rendered: wide=%v tall=%v", okW, okT)
	}
	if math.Abs(float64(rWide.H-rTall.H)) > 1.5 {
		t.Fatalf("expected justified row equal height, wideH=%.1f tallH=%.1f", rWide.H, rTall.H)
	}
	if math.Abs(float64(rWide.W/rWide.H-16.0/9.0)) > 0.1 || math.Abs(float64(rTall.W/rTall.H-0.5)) > 0.1 {
		t.Fatalf("expected aspect ratios preserved: wide=%.2f tall=%.2f", rWide.W/rWide.H, rTall.W/rTall.H)
	}
	if _, ok := tester.Find(m.GalleryChainTip(2)); !ok {
		t.Fatalf("expected lineage chip tooltip %q for 2-step family", m.GalleryChainTip(2))
	}

	// 验证本地化日期标题（同年、跨年及英文）。
	sameYearDay := time.Date(2026, time.October, 13, 10, 0, 0, 0, time.Local)
	prevYearDay := time.Date(2025, time.October, 13, 10, 0, 0, 0, time.Local)
	refNow := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.Local)
	if got := formatGalleryDayHeading("", m, sameYearDay, refNow); got != "10月13日 周二" {
		t.Fatalf("same-year zh heading got %q", got)
	}
	if got := formatGalleryDayHeading("", m, prevYearDay, refNow); got != "2025年10月13日" {
		t.Fatalf("prev-year zh heading got %q", got)
	}
	if got := formatGalleryDayHeading("en", locales.In("en"), prevYearDay, refNow); got != "Oct 13, 2025" {
		t.Fatalf("prev-year en heading got %q", got)
	}

	// 3. 多词 AND 搜索 + 无匹配态 + Esc 清空搜索。
	if err := tester.Click(m.GallerySearchPlaceholder()); err != nil {
		t.Fatalf("focus search: %v", err)
	}
	tester.Type("橘猫 头像")
	tester.Frame()
	if _, ok := tester.Find("橘猫喝咖啡"); !ok {
		t.Fatal("expected multi-word search to match 橘猫喝咖啡")
	}
	if _, ok := tester.Find("蓝天白帆"); ok {
		t.Fatal("expected non-matching tile filtered out")
	}

	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if _, ok := tester.Find("蓝天白帆"); !ok {
		t.Fatal("expected Escape in focused search box to clear query and restore tiles")
	}

	if err := tester.Click(m.GallerySearchPlaceholder()); err != nil {
		t.Fatalf("refocus search: %v", err)
	}
	tester.Type("根本不存在的关键词")
	tester.Frame()
	if !tester.HasText(m.GalleryNoMatch()) || tester.HasText(m.GalleryEmptyTitle()) {
		t.Fatalf("expected no-match state distinct from empty state, texts=%v", tester.Texts())
	}
	assertCleanGallerySignals(t, tester)
}

func TestGalleryDetailOverlayKeyboardNavigationLightboxAndSessionDelete(t *testing.T) {
	h := newGalleryTestHarness(1100, 720)
	h.setBitmap("media://s1/a.png", makeSolidBitmap(200, 100, color.NRGBA{R: 30, G: 90, B: 200, A: 255}))
	h.setBitmap("media://s1/b.png", makeSolidBitmap(120, 120, color.NRGBA{R: 200, G: 90, B: 30, A: 255}))
	now := time.Now()
	h.items = []pluginapi.MediaGalleryItem{
		{
			ID: "r2", Kind: "drawn", SessionID: "s1", SessionTitle: "品牌视觉",
			Title: "第二张图", Prompt: "prompt two", Model: "seedream-4",
			Width: 1024, Height: 1024, MediaRef: "media://s1/b.png", CreatedAtUnix: now.Unix(),
		},
		{
			ID: "r1", Kind: "drawn", SessionID: "s1", SessionTitle: "品牌视觉",
			Title: "第一张图", Prompt: "prompt one", Model: "GPT Image 1", AspectRatio: "16:9",
			Width: 1536, Height: 1024, MediaRef: "media://s1/a.png", CreatedAtUnix: now.Add(-time.Minute).Unix(),
		},
	}

	m := locales.In("zh-Hans")
	tester := mountGalleryTester(t, h, 1100, 720, nil, nil, nil)
	tester.Frame()
	tester.Frame()

	// 点击第二张图进入详情。
	if err := tester.Click("第二张图"); err != nil {
		t.Fatalf("click tile: %v", err)
	}
	tester.Frame()
	if !tester.HasText("1 / 2") || !tester.HasText("品牌视觉") || !tester.HasText("prompt two") {
		t.Fatalf("expected detail metadata rendered, texts=%v", tester.Texts())
	}

	// 右箭头翻到下一张（r1），检查参数与复制提示词。
	tester.Key(0, ui.KeyRight)
	tester.Frame()
	if !tester.HasText("2 / 2") || !tester.HasText("1536 × 1024") || !tester.HasText("GPT Image 1") {
		t.Fatalf("expected Right arrow to step to r1 with facts, texts=%v", tester.Texts())
	}
	if err := tester.Click(m.GalleryCopyPrompt()); err != nil {
		t.Fatalf("click copy prompt: %v", err)
	}
	tester.Frame()
	if tester.Clipboard() != "prompt one" {
		t.Fatalf("expected clipboard prompt one, got %q", tester.Clipboard())
	}

	// 点击舞台进入全屏灯箱：验证缩放按钮与 Esc 仅关闭灯箱不关闭底层详情。
	if err := tester.Click(m.GalleryZoom()); err != nil {
		t.Fatalf("click stage zoom: %v", err)
	}
	tester.Frame()
	tester.Advance(400 * time.Millisecond)
	tester.Frame()
	if _, ok := tester.Find(m.LightboxZoomInLabel()); !ok {
		t.Fatalf("expected full-screen lightbox zoom bar visible, texts=%v", tester.Texts())
	}
	if err := tester.Click(m.LightboxZoomInLabel()); err != nil {
		t.Fatalf("click zoom in: %v", err)
	}
	tester.Frame()
	if _, ok := tester.Find(m.LightboxZoomFitLabel()); !ok {
		t.Fatalf("expected zoom-fit button visible after zooming in")
	}
	if err := tester.Click(m.LightboxZoomFitLabel()); err != nil {
		t.Fatalf("click zoom fit: %v", err)
	}
	tester.Frame()

	// 首次 Esc 仅关闭全屏灯箱，详情覆盖层保持打开。
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	tester.Advance(320 * time.Millisecond)
	tester.Frame()
	if _, ok := tester.Find(m.GalleryCloseDetail()); !ok {
		t.Fatal("expected detail overlay to remain open after closing lightbox with Escape")
	}

	// 左箭头回到 r2，再按 Esc 关闭详情。
	tester.Key(0, ui.KeyLeft)
	tester.Frame()
	if !tester.HasText("1 / 2") {
		t.Fatalf("expected Left arrow back to 1 / 2, texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if _, ok := tester.Find(m.GalleryResizePanel()); ok {
		t.Fatal("expected Escape to exit active detail immediately")
	}
	tester.Advance(320 * time.Millisecond)
	tester.Frame()
	if _, ok := tester.Find(m.GalleryCloseDetail()); ok {
		t.Fatal("expected Escape to close detail overlay after return flight")
	}

	// 再次打开后点击返回按钮关闭；再打开后派发 session.deleted 事件自动退出详情。
	if err := tester.Click("第一张图"); err != nil {
		t.Fatalf("reopen detail: %v", err)
	}
	tester.Frame()
	if err := tester.Click(m.GalleryCloseDetail()); err != nil {
		t.Fatalf("click back: %v", err)
	}
	tester.Frame()
	if _, ok := tester.Find(m.GalleryResizePanel()); ok {
		t.Fatal("expected back button to exit active detail immediately")
	}
	tester.Advance(320 * time.Millisecond)
	tester.Frame()
	if _, ok := tester.Find(m.GalleryCloseDetail()); ok {
		t.Fatal("expected back button to close detail after return flight")
	}

	if err := tester.Click("第一张图"); err != nil {
		t.Fatalf("reopen before delete: %v", err)
	}
	tester.Frame()
	h.items = nil
	h.emit("session.deleted", map[string]string{"sessionId": "s1"})
	tester.Frame()
	if _, ok := tester.Find(m.GalleryCloseDetail()); ok {
		t.Fatal("expected detail auto-closed when session deleted")
	}
	assertCleanGallerySignals(t, tester)
}

func TestGalleryDetailResponsiveAndPanelResizerPersistence(t *testing.T) {
	h := newGalleryTestHarness(1100, 720)
	h.panelWidth = 360
	h.initialCtx = marshalJSON(galleryInitContext{OpenItemID: "r1"})
	h.setBitmap("media://s1/pic.png", makeSolidBitmap(160, 120, color.NRGBA{R: 120, G: 160, B: 210, A: 255}))
	h.items = []pluginapi.MediaGalleryItem{{
		ID: "r1", Kind: "drawn", SessionID: "s1", SessionTitle: "宽屏测试",
		Title: "山谷日出", Prompt: "mountain sunrise", Model: "GPT Image 1",
		Width: 1600, Height: 1200, MediaRef: "media://s1/pic.png", CreatedAtUnix: time.Now().Unix(),
	}}

	darkSig := ui.NewSignal(false)
	m := locales.In("zh-Hans")
	tester := mountGalleryTester(t, h, 1100, 720, darkSig, nil, nil)
	tester.Frame()
	tester.Frame()

	// 拖拽右侧信息栏左缘向左移动 40px -> 宽度加宽到 ~400px 并调用 image.set_panel_width 持久化。
	splitter, ok := tester.Find(m.GalleryResizePanel())
	if !ok {
		t.Fatal("expected panel resizer visible in wide layout")
	}
	sx, sy := splitter.X+splitter.W/2, splitter.Y+splitter.H/2
	tester.Press(ui.Point{X: sx, Y: sy}, 0)
	tester.MoveTo(ui.Point{X: sx - 40, Y: sy})
	tester.Release(ui.Point{X: sx - 40, Y: sy})
	tester.Frame()
	if len(h.setWidthCalls) == 0 {
		t.Fatal("expected image.set_panel_width RPC invoked after drag commit")
	}
	gotW := h.setWidthCalls[len(h.setWidthCalls)-1]
	if gotW < 390 || gotW > 410 {
		t.Fatalf("expected persisted panel width near 400, got %.1f (all=%v)", gotW, h.setWidthCalls)
	}

	// 双击分割线复位默认 340px 并持久化。
	splitter, ok = tester.Find(m.GalleryResizePanel())
	if !ok {
		t.Fatal("expected panel resizer after resize")
	}
	tester.ClickCount(ui.Point{X: splitter.X + splitter.W/2, Y: splitter.Y + splitter.H/2}, 2)
	tester.Frame()
	if h.panelWidth != galleryPanelDefaultW {
		t.Fatalf("expected double-click reset to %.0f, got %.1f", galleryPanelDefaultW, h.panelWidth)
	}

	// 写盘失败时展示错误并回滚宽度至最近持久化值（340px）。
	h.panelWidthErr = errors.New("disk full")
	splitter, _ = tester.Find(m.GalleryResizePanel())
	sx, sy = splitter.X+splitter.W/2, splitter.Y+splitter.H/2
	tester.Press(ui.Point{X: sx, Y: sy}, 0)
	tester.MoveTo(ui.Point{X: sx - 50, Y: sy})
	tester.Release(ui.Point{X: sx - 50, Y: sy})
	tester.Frame()
	if !strings.Contains(strings.Join(tester.Texts(), " "), "disk full") {
		t.Fatalf("expected local error banner on set_panel_width failure, texts=%v", tester.Texts())
	}
	h.panelWidthErr = nil

	// 切换窄屏 (620×720) 与暗黑模式隐藏水平拖把，内容折叠在主图下方。
	h.widthSig.Set(620)
	darkSig.Set(true)
	tester.Resize(620, 720)
	tester.Frame()
	if _, found := tester.Find(m.GalleryResizePanel()); found {
		t.Fatal("expected panel resizer hidden in narrow layout")
	}
	if !tester.HasText("mountain sunrise") {
		t.Fatalf("expected detail content visible in narrow layout, texts=%v", tester.Texts())
	}
	assertCleanGallerySignals(t, tester)
}
