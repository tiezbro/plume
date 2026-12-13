package image

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/ops/image"
)

func writeTestMediaPNG(t *testing.T, dataDir, filename string, w, h int, col color.NRGBA) (*ui.Bitmap, []byte) {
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
	raw := buf.Bytes()
	if filename != "" {
		dir := domain.MediaDir(dataDir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir media dir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, filename), raw, 0o600); err != nil {
			t.Fatalf("write media png: %v", err)
		}
	}
	return ui.NewBitmap(img), raw
}

func newGalleryTestPlugin(t *testing.T, app *state.App, host *Host) *Plugin {
	t.Helper()
	plg := New(app, host)
	if err := plg.Activate(nil); err != nil {
		t.Fatalf("activate: %v", err)
	}
	return plg
}

func TestGalleryAlbumDayHeadingsJustifiedRowsChipAndSearch(t *testing.T) {
	dir := t.TempDir()
	bmpWide, _ := writeTestMediaPNG(t, dir, "wide.png", 160, 90, color.NRGBA{R: 70, G: 130, B: 220, A: 255})
	bmpTall, _ := writeTestMediaPNG(t, dir, "tall.png", 90, 180, color.NRGBA{R: 220, G: 120, B: 70, A: 255})
	bmpSq, _ := writeTestMediaPNG(t, dir, "sq.png", 120, 120, color.NRGBA{R: 80, G: 180, B: 110, A: 255})
	bmps := map[string]*ui.Bitmap{"wide.png": bmpWide, "tall.png": bmpTall, "sq.png": bmpSq}

	app := &state.App{
		DataDir: dir,
		Sessions: []session.Summary{
			{ID: "s1", Title: "海边海报"},
			{ID: "s2", Title: "猫猫头像"},
		},
	}
	plg := newGalleryTestPlugin(t, app, &Host{
		MediaThumbBitmapState: func(path string, _ int) (*ui.Bitmap, bool) { return bmps[path], false },
		MediaBitmapState:      func(path string) (*ui.Bitmap, bool) { return bmps[path], false },
	})
	m := locales.In("zh-Hans")

	var testerNow time.Time
	tester := ui.NewTester(func() {
		testerNow = ui.Current().Now()
		plg.BuildRailPage(m, galleryRailPageID, 1040, 720)
	}, 1040, 720)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 1. 空库态展示空提示，且不渲染搜索框。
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
	if err := plg.Store().Add(
		domain.Record{
			ID: "r1", SessionID: "s1", AskText: "蓝天白帆", Prompt: "blue sky sailboat",
			ModelName: "GPT Image 1", Width: 1600, Height: 900, MediaPath: "wide.png", CreatedAt: todayTime.Add(-10 * time.Minute),
		},
		domain.Record{
			ID: "r2", SessionID: "s1", AskText: "竖版霓虹街景", Prompt: "vertical neon alley",
			ModelName: "GPT Image 1", Width: 900, Height: 1800, MediaPath: "tall.png",
			SourceMedia: []string{"wide.png"}, CreatedAt: todayTime,
		},
		domain.Record{
			ID: "r3", SessionID: "s2", AskText: "橘猫喝咖啡", Prompt: "orange tabby coffee",
			ModelName: "Seedream", Width: 1024, Height: 1024, MediaPath: "sq.png", CreatedAt: yestTime,
		},
	); err != nil {
		t.Fatalf("add records: %v", err)
	}
	plg.notifyUI()
	tester.Frame()

	if !tester.HasText(m.GalleryToday()) || !tester.HasText(m.GalleryYesterday()) {
		t.Fatalf("expected Today and Yesterday headings, texts=%v", tester.Texts())
	}
	if !tester.HasText(m.GalleryCountLabel(3)) {
		t.Fatalf("expected count label 3, texts=%v", tester.Texts())
	}

	// 验证同日 Justify 排版保留各自宽高比且同行等高。
	rWide, okW := tester.Find("蓝天白帆")
	rTall, okT := tester.Find("竖版霓虹街景")
	if !okW || !okT {
		t.Fatalf("expected tiles rendered: wide=%v tall=%v", okW, okT)
	}
	if math.Abs(float64(rWide.H-rTall.H)) > 1.5 {
		t.Fatalf("expected justified row equal height, wideH=%.1f tallH=%.1f", rWide.H, rTall.H)
	}
	wideRatio := rWide.W / rWide.H
	tallRatio := rTall.W / rTall.H
	if math.Abs(float64(wideRatio-16.0/9.0)) > 0.1 || math.Abs(float64(tallRatio-0.5)) > 0.1 {
		t.Fatalf("expected aspect ratios preserved: wide=%.2f tall=%.2f", wideRatio, tallRatio)
	}

	// 验证 2 步家族显示谱系角标 tooltip。
	if _, ok := tester.Find(m.GalleryChainTip(2)); !ok {
		t.Fatalf("expected lineage chip tooltip %q for 2-step family", m.GalleryChainTip(2))
	}

	// 验证本地化日期格式（同年与跨年）。
	sameYearDay := time.Date(2026, time.October, 13, 10, 0, 0, 0, time.Local)
	prevYearDay := time.Date(2025, time.October, 13, 10, 0, 0, 0, time.Local)
	refNow := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.Local)
	if got := formatGalleryDayHeading("", m, sameYearDay, refNow); got != "10月13日 周二" {
		t.Fatalf("same-year zh heading got %q", got)
	}
	if got := formatGalleryDayHeading("", m, prevYearDay, refNow); got != "2025年10月13日" {
		t.Fatalf("prev-year zh heading got %q", got)
	}

	// 3. 多词搜索过滤（AND 跨原话与会话名）+ 无匹配态 + Esc 清空搜索。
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

	plg.setSearchQuery("根本不存在的关键词")
	tester.Frame()
	if !tester.HasText(m.GalleryNoMatch()) || tester.HasText(m.GalleryEmptyTitle()) {
		t.Fatalf("expected no-match state distinct from empty state, texts=%v", tester.Texts())
	}

	if err := tester.Click(m.GallerySearchPlaceholder()); err != nil {
		t.Fatalf("refocus search: %v", err)
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if plg.searchQuery != "" {
		t.Fatalf("expected Escape in focused search box to clear query, got %q", plg.searchQuery)
	}
	if _, ok := tester.Find("蓝天白帆"); !ok {
		t.Fatal("expected all tiles restored after clearing search")
	}
	assertCleanImageSignals(t, tester)
}

func TestGalleryDetailOverlayKeyboardNavigationAndSessionDelete(t *testing.T) {
	dir := t.TempDir()
	bmp1, _ := writeTestMediaPNG(t, dir, "a.png", 200, 100, color.NRGBA{R: 30, G: 90, B: 200, A: 255})
	bmp2, _ := writeTestMediaPNG(t, dir, "b.png", 120, 120, color.NRGBA{R: 200, G: 90, B: 30, A: 255})
	annotateOpen := false

	app := &state.App{
		DataDir:  dir,
		Projects: []project.Project{{ID: "p1", Name: "Plume Studio"}},
		Sessions: []session.Summary{{ID: "s1", Title: "品牌视觉", ProjectID: "p1"}},
	}
	plg := newGalleryTestPlugin(t, app, &Host{
		HasAnnotateOpen:       func() bool { return annotateOpen },
		MediaThumbBitmapState: func(path string, _ int) (*ui.Bitmap, bool) { return bmp1, false },
		MediaBitmapState: func(path string) (*ui.Bitmap, bool) {
			if path == "b.png" {
				return bmp2, false
			}
			return bmp1, false
		},
	})
	now := time.Now()
	if err := plg.Store().Add(
		domain.Record{
			ID: "r1", SessionID: "s1", ToolCallID: "c1", AskText: "第一张图", Prompt: "prompt one",
			RevisedPrompt: "expanded prompt one", ModelName: "GPT Image 1", AspectRatio: "16:9",
			Quality: "high", DurationMs: 4200, Width: 1536, Height: 1024, MediaPath: "a.png",
			CreatedAt: now.Add(-time.Minute),
		},
		domain.Record{
			ID: "r2", SessionID: "s1", ToolCallID: "c2", AskText: "第二张图", Prompt: "prompt two",
			Model: "seedream-4", Width: 1024, Height: 1024, MediaPath: "b.png",
			CreatedAt: now,
		},
	); err != nil {
		t.Fatalf("add: %v", err)
	}

	m := locales.In("zh-Hans")
	tester := ui.NewTester(func() {
		plg.BuildRailPage(m, galleryRailPageID, 1100, 720)
	}, 1100, 720)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	if plg.HasRailPageOverlay() {
		t.Fatal("expected HasRailPageOverlay false before opening detail")
	}

	// 点击第二张图进入详情层（倒序中索引 0）。
	if err := tester.Click("第二张图"); err != nil {
		t.Fatalf("click tile: %v", err)
	}
	tester.Frame()
	if !plg.HasRailPageOverlay() || plg.openMedia != "b.png" {
		t.Fatalf("expected detail opened on b.png, overlay=%v media=%q", plg.HasRailPageOverlay(), plg.openMedia)
	}
	if !tester.HasText("1 / 2") || !tester.HasText("品牌视觉") || !tester.HasText("prompt two") {
		t.Fatalf("expected detail metadata rendered, texts=%v", tester.Texts())
	}

	// 右箭头翻到下一张（a.png），验证参数、项目名与润色后提示词。
	tester.Key(0, ui.KeyRight)
	tester.Frame()
	if plg.openMedia != "a.png" || !tester.HasText("2 / 2") {
		t.Fatalf("expected Right arrow to step to a.png, media=%q texts=%v", plg.openMedia, tester.Texts())
	}
	if !tester.HasText("1536 × 1024") || !tester.HasText("4.2s") || !strings.Contains(strings.Join(tester.Texts(), " "), "Plume Studio") {
		t.Fatalf("expected facts & project name rendered, texts=%v", tester.Texts())
	}

	// 复制提示词写入剪贴板并切换为已复制状态。
	if err := tester.Click(m.GalleryCopyPrompt()); err != nil {
		t.Fatalf("click copy prompt: %v", err)
	}
	tester.Frame()
	if tester.Clipboard() != "prompt one" {
		t.Fatalf("expected clipboard prompt one, got %q", tester.Clipboard())
	}

	// 点击舞台大图打开带 OnAttach 回调的灯箱；灯箱或标注打开期间 Esc/方向键不关闭或翻动详情。
	if err := tester.Click(m.GalleryZoom()); err != nil {
		t.Fatalf("click stage zoom: %v", err)
	}
	tester.Frame()
	if app.MainWindow().Lightbox.Active == nil || len(app.MainWindow().Lightbox.Active.Images) != 1 || app.MainWindow().Lightbox.Active.Images[0].OnAttach == nil {
		t.Fatalf("expected lightbox opened with OnAttach callback, got %+v", app.MainWindow().Lightbox.Active)
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if !plg.HasRailPageOverlay() {
		t.Fatal("expected Escape ignored while Lightbox is above detail")
	}
	app.CloseImageLightbox()
	annotateOpen = true
	tester.Key(0, ui.KeyLeft)
	tester.Frame()
	if plg.openMedia != "a.png" {
		t.Fatal("expected Left arrow ignored while annotate modal is open")
	}
	annotateOpen = false

	// 左箭头回到 b.png，按 Esc 关闭详情。
	tester.Key(0, ui.KeyLeft)
	tester.Frame()
	if plg.openMedia != "b.png" {
		t.Fatalf("expected Left arrow back to b.png, got %q", plg.openMedia)
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if plg.HasRailPageOverlay() || plg.openMedia != "" {
		t.Fatalf("expected Escape to close detail, overlay=%v media=%q", plg.HasRailPageOverlay(), plg.openMedia)
	}

	// 再次打开后点返回按钮关闭；再打开并模拟会话被删自动退出详情。
	plg.openGalleryMedia("a.png")
	tester.Frame()
	if err := tester.Click(m.GalleryCloseDetail()); err != nil {
		t.Fatalf("click back: %v", err)
	}
	tester.Frame()
	if plg.HasRailPageOverlay() {
		t.Fatal("expected back button to close detail")
	}

	plg.openGalleryMedia("a.png")
	tester.Frame()
	plg.OnSessionEvent(stateplugins.SessionEvent{Kind: stateplugins.EventSessionDeleted, SessionID: "s1"})
	tester.Frame()
	if plg.HasRailPageOverlay() || plg.openMedia != "" {
		t.Fatalf("expected detail auto-closed when session deleted, media=%q", plg.openMedia)
	}
	assertCleanImageSignals(t, tester)
}

func TestGalleryDetailResponsiveAndPanelResizerPersistence(t *testing.T) {
	dir := t.TempDir()
	bmp, _ := writeTestMediaPNG(t, dir, "pic.png", 160, 120, color.NRGBA{R: 120, G: 160, B: 210, A: 255})
	app := &state.App{DataDir: dir}
	plg := newGalleryTestPlugin(t, app, &Host{
		MediaThumbBitmapState: func(string, int) (*ui.Bitmap, bool) { return bmp, false },
		MediaBitmapState:      func(string) (*ui.Bitmap, bool) { return bmp, false },
	})
	if err := plg.Store().Add(domain.Record{
		ID: "r1", SessionID: "s1", Prompt: "mountain sunrise", ModelName: "GPT Image 1",
		Width: 1600, Height: 1200, MediaPath: "pic.png", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("add: %v", err)
	}
	plg.openGalleryMedia("pic.png")

	darkSig := ui.NewSignal(false)
	winW, winH := float32(1100), float32(720)
	m := locales.In("zh-Hans")
	tester := ui.NewTester(func() {
		ui.Dynamic(func() {
			plg.BuildRailPage(m, galleryRailPageID, winW, winH)
		})
	}, winW, winH)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 拖拽右侧信息栏左缘向左移动 60px，应加宽到约 400px 并持久化。
	splitter, ok := tester.Find(m.GalleryResizePanel())
	if !ok {
		t.Fatal("expected panel resizer visible in wide layout")
	}
	sx, sy := splitter.X+splitter.W/2, splitter.Y+splitter.H/2
	tester.Press(ui.Point{X: sx, Y: sy}, 0)
	tester.MoveTo(ui.Point{X: sx - 60, Y: sy})
	tester.Release(ui.Point{X: sx - 60, Y: sy})
	tester.Frame()
	if plg.panelWidth < 390 || plg.panelWidth > 410 {
		t.Fatalf("expected panelWidth resized near 400, got %.1f", plg.panelWidth)
	}
	if saved := plg.Store().PanelWidth(); saved != plg.panelWidth {
		t.Fatalf("expected persisted panelWidth=%.1f, got %.1f", plg.panelWidth, saved)
	}

	// 双击分割线复位默认 340px 并持久化。
	splitter, ok = tester.Find(m.GalleryResizePanel())
	if !ok {
		t.Fatal("expected panel resizer after resize")
	}
	rx, ry := splitter.X+splitter.W/2, splitter.Y+splitter.H/2
	tester.ClickCount(ui.Point{X: rx, Y: ry}, 2)
	tester.Frame()
	if plg.panelWidth != galleryPanelDefaultW || plg.Store().PanelWidth() != galleryPanelDefaultW {
		t.Fatalf("expected double-click reset to %.0f, got state=%.1f store=%.1f",
			galleryPanelDefaultW, plg.panelWidth, plg.Store().PanelWidth())
	}

	// 切换窄屏 (620×720) 与暗黑模式真渲染不 panic，且隐藏水平拖把。
	winW, winH = 620, 720
	darkSig.Set(true)
	tester.Resize(winW, winH)
	tester.Frame()
	if _, found := tester.Find(m.GalleryResizePanel()); found {
		t.Fatal("expected panel resizer hidden in narrow layout")
	}
	if !tester.HasText("mountain sunrise") {
		t.Fatalf("expected detail content visible in narrow layout, texts=%v", tester.Texts())
	}
	assertCleanImageSignals(t, tester)
}

func TestGalleryLineageTreeBranchesAndNodeSwitch(t *testing.T) {
	dir := t.TempDir()
	bmp, _ := writeTestMediaPNG(t, dir, "root.png", 128, 128, color.NRGBA{R: 90, G: 90, B: 90, A: 255})
	app := &state.App{DataDir: dir}
	plg := newGalleryTestPlugin(t, app, &Host{
		MediaThumbBitmapState: func(string, int) (*ui.Bitmap, bool) { return bmp, false },
		MediaBitmapState:      func(string) (*ui.Bitmap, bool) { return bmp, false },
	})
	base := time.Now().Add(-30 * time.Minute)
	if err := plg.Store().EnsureGiven(domain.Record{
		ID: "g0", Kind: domain.RecordKindGiven, SessionID: "s1", MediaPath: "given.png", CreatedAt: base,
	}); err != nil {
		t.Fatalf("ensure given: %v", err)
	}
	if err := plg.Store().Add(
		domain.Record{
			ID: "d1", SessionID: "s1", ToolCallID: "call-d1", AskText: "水彩森林", Prompt: "watercolor forest",
			ModelName: "GPT Image 1", SourceMedia: []string{"given.png"}, MediaPath: "d1.png",
			BatchIndex: 0, BatchCount: 2, CreatedAt: base.Add(5 * time.Minute),
		},
		domain.Record{
			ID: "d2", SessionID: "s1", ToolCallID: "call-d2", AskText: "分支一加雪", Prompt: "branch one snow",
			ModelName: "GPT Image 1", SourceMedia: []string{"d1.png"}, MediaPath: "d2.png",
			CreatedAt: base.Add(10 * time.Minute),
		},
		domain.Record{
			ID: "d3", SessionID: "s1", ToolCallID: "call-d3", AskText: "分支二改黄昏", Prompt: "branch two dusk",
			ModelName: "GPT Image 1", SourceMedia: []string{"d1.png"}, MediaPath: "d3.png",
			CreatedAt: base.Add(15 * time.Minute),
		},
	); err != nil {
		t.Fatalf("add lineage: %v", err)
	}

	plg.openGalleryMedia("d3.png")
	m := locales.In("zh-Hans")
	tester := ui.NewTester(func() {
		plg.BuildRailPage(m, galleryRailPageID, 1100, 720)
	}, 1100, 720)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	if !tester.HasText(m.GalleryStepsCount(4)) {
		t.Fatalf("expected 4-step lineage count, texts=%v", tester.Texts())
	}
	if !tester.HasText("水彩森林") || !tester.HasText("分支一加雪") || !tester.HasText(m.GalleryGivenStep()) {
		t.Fatalf("expected all family nodes rendered, texts=%v", tester.Texts())
	}

	// 点击谱系里的参考图节点 given.png，应切到 given.png 且隐藏提示词与参数区。
	if err := tester.Click(m.GalleryGivenStep()); err != nil {
		t.Fatalf("click given node: %v", err)
	}
	tester.Frame()
	if plg.openMedia != "given.png" {
		t.Fatalf("expected switched to given.png, got %q", plg.openMedia)
	}
	if _, hasPrompt := tester.Find(m.GalleryDetailPrompt()); hasPrompt {
		t.Fatalf("expected prompt section hidden for given image, texts=%v", tester.Texts())
	}
	if _, hasParams := tester.Find(m.GalleryDetailParams()); hasParams {
		t.Fatalf("expected params section hidden for given image, texts=%v", tester.Texts())
	}
	assertCleanImageSignals(t, tester)
}

func TestGalleryEditBarAnnotateSendDraftProtectionAwaitEditAndStop(t *testing.T) {
	dir := t.TempDir()
	origBmp, _ := writeTestMediaPNG(t, dir, "orig.png", 128, 128, color.NRGBA{R: 40, G: 110, B: 190, A: 255})
	_, markedBytes := writeTestMediaPNG(t, dir, "", 64, 64, color.NRGBA{R: 230, G: 60, B: 60, A: 255})

	var annotateCB func([]byte)
	var sentText string
	var sentAtts []state.PendingAttachment
	var draftText string
	var draftAppend bool
	var draftPaths []string
	var openedSID, stoppedSID string

	view := &state.SessionView{Id: "s1"}
	app := &state.App{
		DataDir:  dir,
		Sessions: []session.Summary{{ID: "s1", Title: "海报迭代"}},
		Views:    map[string]*state.SessionView{"s1": view},
	}
	app.MainWindow().ActivePluginRailPage = galleryRailPageID
	plg := newGalleryTestPlugin(t, app, &Host{
		MediaThumbBitmapState: func(string, int) (*ui.Bitmap, bool) { return origBmp, false },
		MediaBitmapState:      func(string) (*ui.Bitmap, bool) { return origBmp, false },
		OpenAnnotateWithCallback: func(_, _ string, onAttach func([]byte)) {
			annotateCB = onAttach
		},
		OpenSession: func(sid string) { openedSID = sid },
		StopSession: func(sid string) { stoppedSID = sid },
		SendMessageToViewWithDelivery: func(_ *state.SessionView, _ bool, raw string, atts []state.PendingAttachment, _ []state.DraftQuote, _ commands.Delivery, _ bool) {
			sentText = raw
			sentAtts = append([]state.PendingAttachment(nil), atts...)
		},
		ApplyComposerDraft: func(_ string, text string, appendMode bool, attachPaths []string) {
			draftText = text
			draftAppend = appendMode
			draftPaths = append([]string(nil), attachPaths...)
		},
	})
	if err := plg.Store().Add(domain.Record{
		ID: "r1", SessionID: "s1", AskText: "初版海报", Prompt: "poster v1",
		ModelName: "GPT Image 1", Width: 1024, Height: 1024, MediaPath: "orig.png",
		CreatedAt: time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatalf("add orig: %v", err)
	}
	plg.openGalleryMedia("orig.png")

	m := locales.In("zh-Hans")
	tester := ui.NewTester(func() {
		plg.BuildRailPage(m, galleryRailPageID, 1100, 720)
	}, 1100, 720)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 1. 标注回调挂载缩略图并可取消标注。
	if err := tester.Click(m.GalleryAnnotate()); err != nil {
		t.Fatalf("click annotate: %v", err)
	}
	if annotateCB == nil {
		t.Fatal("expected OpenAnnotateWithCallback invoked")
	}
	annotateCB(markedBytes)
	tester.Frame()
	if len(plg.markedPNG) == 0 {
		t.Fatal("expected markedPNG populated")
	}
	if _, ok := tester.Find(m.GalleryUnmark()); !ok {
		t.Fatal("expected unmark button visible when markedPNG set")
	}
	if err := tester.Click(m.GalleryUnmark()); err != nil {
		t.Fatalf("click unmark: %v", err)
	}
	tester.Frame()
	if len(plg.markedPNG) != 0 {
		t.Fatal("expected markedPNG cleared after unmark")
	}

	// 2. 目标会话无草稿时带标注直接发出 -> 保存 given 血缘副本 + SendMessageToViewWithDelivery + awaitEdit 自动切到新图。
	annotateCB(markedBytes)
	tester.Frame()
	if err := tester.Click(m.GalleryEditMarkedPlaceholder()); err != nil {
		t.Fatalf("focus edit words: %v", err)
	}
	tester.Type("把标题改亮一点")
	tester.Key(0, ui.KeyEnter)
	tester.Frame()

	if sentText != "把标题改亮一点" || len(sentAtts) != 1 || openedSID != "s1" || app.MainWindow().ActivePluginRailPage != "" {
		t.Fatalf("unexpected direct edit send: text=%q atts=%+v sid=%q page=%q",
			sentText, sentAtts, openedSID, app.MainWindow().ActivePluginRailPage)
	}
	markedMedia := sentAtts[0].MediaPath
	if markedMedia == "" || markedMedia == "orig.png" {
		t.Fatalf("expected content-addressed marked copy mediaPath, got %q", markedMedia)
	}
	if plg.awaitEditFrom != "orig.png" {
		t.Fatalf("expected awaitEditFrom=orig.png, got %q", plg.awaitEditFrom)
	}

	// 新改图产出（引用 marked 副本）落库后，下次渲染画廊自动切到新图。
	app.MainWindow().ActivePluginRailPage = galleryRailPageID
	if err := plg.Store().Add(domain.Record{
		ID: "r2", SessionID: "s1", AskText: "把标题改亮一点", Prompt: "brighter title poster",
		ModelName: "GPT Image 1", SourceMedia: []string{markedMedia}, MediaPath: "edited.png",
		CreatedAt: time.Now().Add(time.Second),
	}); err != nil {
		t.Fatalf("add edited: %v", err)
	}
	plg.notifyUI()
	tester.Frame()
	if plg.openMedia != "edited.png" {
		t.Fatalf("expected awaitEdit auto-switch to edited.png, got %q", plg.openMedia)
	}

	// 3. 目标会话已有草稿时，保护原草稿，走 ApplyComposerDraft(..., appendMode=true) 不直接发出。
	sentText = ""
	app.SaveSessionDraft("s1", state.SessionDraft{Text: "用户正在写的草稿"})
	writeTestMediaPNG(t, dir, "edited.png", 128, 128, color.NRGBA{R: 50, G: 200, B: 120, A: 255})
	plg.setEditDraft("再加一点暖光")
	tester.Frame()
	if err := tester.Click(m.GalleryEditSend()); err != nil {
		t.Fatalf("click send with existing draft: %v", err)
	}
	tester.Frame()
	if sentText != "" {
		t.Fatalf("must not auto-send when target session already has a draft, sent=%q", sentText)
	}
	if !draftAppend || draftText != "再加一点暖光" || len(draftPaths) != 1 {
		t.Fatalf("expected ApplyComposerDraft appendMode=true: append=%v text=%q paths=%v", draftAppend, draftText, draftPaths)
	}

	// 4. 会话运行中显示停止按钮，点击触发 StopSession。
	plg.OnSessionEvent(stateplugins.SessionEvent{Kind: stateplugins.EventTurnStarted, SessionID: "s1"})
	tester.Frame()
	if err := tester.Click(m.CommonStop()); err != nil {
		t.Fatalf("click stop in editbar: %v", err)
	}
	if stoppedSID != "s1" {
		t.Fatalf("expected StopSession(s1), got %q", stoppedSID)
	}
	assertCleanImageSignals(t, tester)
}
