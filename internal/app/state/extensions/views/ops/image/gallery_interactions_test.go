package image

import (
	"errors"
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
)

func TestGalleryLineageTreeBranchesAndNodeSwitch(t *testing.T) {
	h := newGalleryTestHarness(1100, 720)
	bmp := makeSolidBitmap(128, 128, color.NRGBA{R: 90, G: 90, B: 90, A: 255})
	for _, ref := range []string{
		"media://s1/given.png", "media://s1/d1.png", "media://s1/d2.png", "media://s1/d3.png",
	} {
		h.setBitmap(ref, bmp)
	}

	base := time.Now().Add(-30 * time.Minute)
	g0 := pluginapi.MediaGalleryItem{
		ID: "g0", Kind: "given", SessionID: "s1", MediaRef: "media://s1/given.png",
		CreatedAtUnix: base.Unix(), FamilySize: 4,
	}
	d1 := pluginapi.MediaGalleryItem{
		ID: "d1", Kind: "drawn", SessionID: "s1", Title: "水彩森林", Prompt: "watercolor forest",
		Model: "GPT Image 1", MediaRef: "media://s1/d1.png",
		CreatedAtUnix: base.Add(5 * time.Minute).Unix(), FamilySize: 4, ParentIDs: []string{"g0"},
	}
	d2 := pluginapi.MediaGalleryItem{
		ID: "d2", Kind: "drawn", SessionID: "s1", Title: "分支一加雪", Prompt: "branch one snow",
		Model: "GPT Image 1", MediaRef: "media://s1/d2.png",
		CreatedAtUnix: base.Add(10 * time.Minute).Unix(), FamilySize: 4, ParentIDs: []string{"d1"},
	}
	d3 := pluginapi.MediaGalleryItem{
		ID: "d3", Kind: "drawn", SessionID: "s1", Title: "分支二改黄昏", Prompt: "branch two dusk",
		Model: "GPT Image 1", MediaRef: "media://s1/d3.png",
		CreatedAtUnix: base.Add(15 * time.Minute).Unix(), FamilySize: 4, ParentIDs: []string{"d1"},
	}
	family := []pluginapi.MediaGalleryItem{g0, d1, d2, d3}
	edges := []pluginapi.MediaGalleryLineageEdge{
		{ParentID: "g0", ChildID: "d1", Relation: "edit"},
		{ParentID: "d1", ChildID: "d2", Relation: "edit"},
		{ParentID: "d1", ChildID: "d3", Relation: "edit"},
	}
	h.items = []pluginapi.MediaGalleryItem{d3, d2, d1}
	for _, member := range family {
		h.details[member.ID] = pluginapi.MediaGalleryDetailResponse{
			Item:   member,
			Family: family,
			Edges:  edges,
		}
	}
	h.initialCtx = marshalJSON(galleryInitContext{OpenItemID: "d3"})

	m := locales.In("zh-Hans")
	tester := mountGalleryTester(t, h, 1100, 720, nil, nil, nil)
	tester.Frame()
	tester.Frame()

	if !tester.HasText(m.GalleryStepsCount(4)) {
		t.Fatalf("expected 4-step lineage count, texts=%v", tester.Texts())
	}
	if !tester.HasText("水彩森林") || !tester.HasText("分支一加雪") || !tester.HasText(m.GalleryGivenStep()) {
		t.Fatalf("expected all family nodes rendered, texts=%v", tester.Texts())
	}

	// 验证谱系树算法产生了含左侧槽道的分叉连线且路径着色准确。
	tree := buildLineageTree(family, edges, "d3")
	if tree.Lanes < 1 || len(tree.Links) != 3 {
		t.Fatalf("expected branched lineage with >=1 left lane and 3 links, got lanes=%d links=%+v", tree.Lanes, tree.Links)
	}

	// 点击参考图节点 g0：切到参考图并隐藏提示词与参数区。
	if err := tester.Click(m.GalleryGivenStep()); err != nil {
		t.Fatalf("click given node: %v", err)
	}
	tester.Frame()
	if _, hasPrompt := tester.Find(m.GalleryDetailPrompt()); hasPrompt {
		t.Fatalf("expected prompt section hidden for given image, texts=%v", tester.Texts())
	}
	if _, hasParams := tester.Find(m.GalleryDetailParams()); hasParams {
		t.Fatalf("expected params section hidden for given image, texts=%v", tester.Texts())
	}
	assertCleanGallerySignals(t, tester)
}

func TestGalleryEditBarAnnotateSendAwaitEditAndStop(t *testing.T) {
	h := newGalleryTestHarness(1100, 720)
	origBmp := makeSolidBitmap(128, 128, color.NRGBA{R: 40, G: 110, B: 190, A: 255})
	markedBmp := makeSolidBitmap(64, 64, color.NRGBA{R: 230, G: 60, B: 60, A: 255})
	h.setBitmap("media://s1/orig.png", origBmp)
	h.setBitmap("media://s1/marked.png", markedBmp)

	now := time.Now()
	orig := pluginapi.MediaGalleryItem{
		ID: "r1", Kind: "drawn", SessionID: "s1", SessionTitle: "海报迭代",
		Title: "初版海报", Prompt: "poster v1", Model: "GPT Image 1",
		Width: 1024, Height: 1024, MediaRef: "media://s1/orig.png", CreatedAtUnix: now.Add(-time.Minute).Unix(),
	}
	h.items = []pluginapi.MediaGalleryItem{orig}
	h.initialCtx = marshalJSON(galleryInitContext{OpenItemID: "r1"})

	m := locales.In("zh-Hans")
	tester := mountGalleryTester(t, h, 1100, 720, nil, nil, nil)
	tester.Frame()
	tester.Frame()

	// 1. 点击批注 -> deps.Annotate 回调派生 mediaRef -> 挂载缩略图并调用 record_annotation 登记谱系。
	if err := tester.Click(m.GalleryAnnotate()); err != nil {
		t.Fatalf("click annotate: %v", err)
	}
	if h.annotateRef != "media://s1/orig.png" || h.annotateSavedCB == nil {
		t.Fatalf("expected deps.Annotate called for orig mediaRef, got ref=%q", h.annotateRef)
	}
	h.annotateSavedCB("media://s1/marked.png")
	tester.Frame()
	if _, ok := tester.Find(m.GalleryUnmark()); !ok {
		t.Fatal("expected unmark button visible when annotated mediaRef attached")
	}
	foundRecordAnn := false
	for _, call := range h.actionCalls {
		if call.ActionID == actionGalleryRecordAnnotation && call.Params["mediaRef"] == "media://s1/marked.png" {
			foundRecordAnn = true
			break
		}
	}
	if !foundRecordAnn {
		t.Fatalf("expected record_annotation RPC after annotate save, calls=%+v", h.actionCalls)
	}

	// 取消标注缩略图。
	if err := tester.Click(m.GalleryUnmark()); err != nil {
		t.Fatalf("click unmark: %v", err)
	}
	tester.Frame()
	if _, ok := tester.Find(m.GalleryUnmark()); ok {
		t.Fatal("expected unmark button hidden after clearing marked image")
	}

	// 2. 再次标注并回车发送改图 -> attach RPC + ApplyResult(OpenSessionID=s1) + awaitEdit 自动切到新图。
	h.annotateSavedCB("media://s1/marked.png")
	tester.Frame()
	if err := tester.Click(m.GalleryEditMarkedPlaceholder()); err != nil {
		t.Fatalf("focus edit input: %v", err)
	}
	tester.Type("把标题改亮一点")
	tester.Key(0, ui.KeyEnter)
	tester.Frame()

	if len(h.appliedResults) == 0 {
		t.Fatalf("expected deps.ApplyResult invoked on edit submit, actions=%+v", h.actionCalls)
	}
	lastApplied := h.appliedResults[len(h.appliedResults)-1]
	if lastApplied.OpenSessionID != "s1" || lastApplied.DraftText != "把标题改亮一点" {
		t.Fatalf("unexpected edit ApplyResult: %+v", lastApplied)
	}

	// 新生成图 r2 衍生自 ann-r1，刷新后应自动切到 r2。
	edited := pluginapi.MediaGalleryItem{
		ID: "r2", Kind: "drawn", SessionID: "s1", SessionTitle: "海报迭代",
		Title: "把标题改亮一点", Prompt: "brighter title poster", Model: "GPT Image 1",
		Width: 1024, Height: 1024, MediaRef: "media://s1/orig.png",
		CreatedAtUnix: time.Now().Add(time.Second).Unix(), ParentIDs: []string{"ann-r1"},
	}
	h.items = []pluginapi.MediaGalleryItem{edited, orig}
	h.emit("gallery.updated", nil)
	tester.Frame()
	if !tester.HasText("brighter title poster") {
		t.Fatalf("expected awaitEdit auto-switch to r2, texts=%v", tester.Texts())
	}

	// 3. 会话运行中显示停止按钮，点击触发 stop_session RPC。
	h.emit("turn.started", map[string]string{"sessionId": "s1"})
	tester.Frame()
	if err := tester.Click(m.CommonStop()); err != nil {
		t.Fatalf("click stop in editbar: %v", err)
	}
	tester.Frame()
	foundStop := false
	for _, call := range h.actionCalls {
		if call.ActionID == actionGalleryStopSession && call.Params["sessionId"] == "s1" {
			foundStop = true
			break
		}
	}
	if !foundStop {
		t.Fatalf("expected stop_session RPC on Stop click, calls=%+v", h.actionCalls)
	}
	assertCleanGallerySignals(t, tester)
}

func TestGalleryBitmapMissAsyncLoadAndLocalErrorFeedback(t *testing.T) {
	h := newGalleryTestHarness(1100, 720)
	h.listErr = errors.New("gallery backend unreachable")
	m := locales.In("zh-Hans")
	tester := mountGalleryTester(t, h, 1100, 720, nil, nil, nil)
	tester.Frame()
	tester.Frame()

	// 1. 列表加载失败时显示局部错误横幅，点击重试恢复。
	if !strings.Contains(strings.Join(tester.Texts(), " "), "gallery backend unreachable") {
		t.Fatalf("expected local error feedback banner, texts=%v", tester.Texts())
	}

	h.listErr = nil
	h.items = []pluginapi.MediaGalleryItem{{
		ID: "r1", Kind: "drawn", SessionID: "s1", SessionTitle: "异步加载测试",
		Title: "延迟位图作品", Prompt: "async bitmap hero",
		Width: 800, Height: 600, MediaRef: "media://s1/late.png", CreatedAtUnix: time.Now().Unix(),
	}}
	if err := tester.Click(m.CommonRetry()); err != nil {
		t.Fatalf("click error retry: %v", err)
	}
	tester.Frame()
	if strings.Contains(strings.Join(tester.Texts(), " "), "gallery backend unreachable") {
		t.Fatal("expected error banner cleared after successful retry")
	}

	// 2. 位图未命中时零崩溃呈现占位；异步到位后原地渲染橙色像素。
	imgBefore := tester.Image()
	if _, cnt := colorPixelBoundsIn(imgBefore, imgBefore.Bounds(), isWarmOrange); cnt != 0 {
		t.Fatalf("expected no orange pixels before bitmap arrives, got %d", cnt)
	}
	h.setBitmap("media://s1/late.png", makeSolidBitmap(240, 180, color.NRGBA{R: 245, G: 110, B: 20, A: 255}))
	tester.Frame()
	imgAfter := tester.Image()
	if _, cnt := colorPixelBoundsIn(imgAfter, imgAfter.Bounds(), isWarmOrange); cnt == 0 {
		t.Fatal("expected tile image rendered once async bitmap arrives")
	}
	assertCleanGallerySignals(t, tester)
}

func TestGalleryVisualRenderParity(t *testing.T) {
	h := newGalleryTestHarness(1100, 720)
	h.setBitmap("media://s1/wide.png", makeSolidBitmap(320, 180, color.NRGBA{R: 255, G: 138, B: 76, A: 255}))
	h.setBitmap("media://s1/branchA.png", makeSolidBitmap(256, 170, color.NRGBA{R: 238, G: 92, B: 132, A: 255}))
	h.setBitmap("media://s1/branchB.png", makeSolidBitmap(256, 170, color.NRGBA{R: 72, G: 146, B: 242, A: 255}))
	h.setBitmap("media://s1/marked.png", makeSolidBitmap(64, 64, color.NRGBA{R: 250, G: 90, B: 90, A: 255}))

	now := time.Date(2026, 12, 14, 15, 0, 0, 0, time.Local)
	r1 := pluginapi.MediaGalleryItem{
		ID: "r1", Kind: "drawn", SessionID: "s1", SessionTitle: "霓虹海报改稿",
		Title: "黄昏海边灯塔海报", Prompt: "sunset lighthouse", Model: "GPT Image 1",
		Width: 1280, Height: 720, MediaRef: "media://s1/wide.png", CreatedAtUnix: now.Add(-3 * time.Hour).Unix(), FamilySize: 3,
	}
	r2 := pluginapi.MediaGalleryItem{
		ID: "r2", Kind: "drawn", SessionID: "s1", SessionTitle: "霓虹海报改稿",
		Title: "粉紫晚霞版本", Prompt: "magenta twilight", Model: "GPT Image 1",
		Width: 1024, Height: 680, MediaRef: "media://s1/branchA.png", CreatedAtUnix: now.Add(-2 * time.Hour).Unix(), FamilySize: 3, ParentIDs: []string{"r1"},
	}
	r3 := pluginapi.MediaGalleryItem{
		ID: "r3", Kind: "drawn", SessionID: "s1", SessionTitle: "霓虹海报改稿",
		Title: "静谧极光夜空版本", Prompt: "northern lights", Model: "GPT Image 1",
		Width: 1024, Height: 680, MediaRef: "media://s1/branchB.png", CreatedAtUnix: now.Add(-time.Hour).Unix(), FamilySize: 3, ParentIDs: []string{"r1"},
	}
	h.items = []pluginapi.MediaGalleryItem{r3, r2, r1}
	h.details["r3"] = pluginapi.MediaGalleryDetailResponse{
		Item:   r3,
		Family: []pluginapi.MediaGalleryItem{r1, r2, r3},
		Edges: []pluginapi.MediaGalleryLineageEdge{
			{ParentID: "r1", ChildID: "r2", Relation: "edit"},
			{ParentID: "r1", ChildID: "r3", Relation: "edit"},
		},
	}

	darkSig := ui.NewSignal(false)
	m := locales.In("zh-Hans")
	tester := mountGalleryTester(t, h, 1100, 720, darkSig, nil, nil)
	tester.Frame()
	tester.Frame()

	// 1. 浅色宽屏相册悬停与打开详情。
	firstTile, ok := tester.Find("静谧极光夜空版本")
	if !ok {
		t.Fatalf("expected first tile rendered, texts=%v", tester.Texts())
	}
	tester.MoveTo(ui.Point{X: firstTile.X + firstTile.W/2, Y: firstTile.Y + firstTile.H/2})
	for range 12 {
		tester.Advance(16 * time.Millisecond)
	}
	if err := tester.Click("静谧极光夜空版本"); err != nil {
		t.Fatalf("open detail: %v", err)
	}
	tester.Advance(360 * time.Millisecond)
	tester.Frame()

	lightImg := tester.Image()
	bgPx := lightImg.RGBAAt(20, 20)
	if bgPx.R < 220 || bgPx.G < 220 || bgPx.B < 220 {
		t.Fatalf("expected light detail background, got=%+v", bgPx)
	}

	// 检查右侧详情信息栏谱系左槽道区确实绘制了连线像素（非纯底色），避免误匹配底层被遮挡的相册网格卡片。
	var stepRect ui.Rect
	okStep := false
	for _, info := range tester.AccessAll() {
		if info.Name == "黄昏海边灯塔海报" && info.Bounds.X > 600 && info.Bounds.W > 0 {
			stepRect = info.Bounds
			okStep = true
			break
		}
	}
	if !okStep {
		t.Fatalf("expected lineage step node in right detail panel, access=%+v", tester.AccessAll())
	}
	gutter := image.Rect(int(stepRect.X)-24, int(stepRect.Y), int(stepRect.X), int(stepRect.Y+lineageRowH*2))
	_, nonBg := colorPixelBoundsIn(lightImg, gutter, func(px color.RGBA) bool {
		return absDiffU8(px.R, bgPx.R) > 10 || absDiffU8(px.G, bgPx.G) > 10 || absDiffU8(px.B, bgPx.B) > 10
	})
	if nonBg == 0 {
		t.Fatalf("expected lineage vector connector pixels in gutter=%v (stepRect=%+v)", gutter, stepRect)
	}

	// 2. 切换深色详情验证底色响应变化。
	darkSig.Set(true)
	tester.Advance(300 * time.Millisecond)
	tester.Frame()
	darkBg := tester.Image().RGBAAt(20, 20)
	if darkBg.R > 60 || darkBg.G > 60 || darkBg.B > 60 {
		t.Fatalf("expected dark detail background, got=%+v", darkBg)
	}

	// 3. 切换窄屏 (620×760 < 760px) 验证信息栏折叠至舞台下方且标题与按钮左对齐。
	darkSig.Set(false)
	h.widthSig.Set(620)
	h.heightSig.Set(760)
	tester.Resize(620, 760)
	tester.Advance(300 * time.Millisecond)
	tester.Frame()
	stageRect, okS := tester.Find(m.GalleryZoom())
	locateRect, okL := tester.Find(m.GalleryLocateChat())
	sessRect, okSess := tester.Find("霓虹海报改稿")
	if !okS || !okL || !okSess {
		t.Fatalf("narrow detail missing key widgets: stage=%v locate=%v sess=%v", okS, okL, okSess)
	}
	if locateRect.Y <= stageRect.Y+stageRect.H {
		t.Fatalf("narrow detail info panel should fold below stage: stage=%+v locate=%+v", stageRect, locateRect)
	}
	if diff := sessRect.X - locateRect.X; diff < -2 || diff > 2 {
		t.Fatalf("session title must left-align with locate button: sess=%+v locate=%+v", sessRect, locateRect)
	}
	assertCleanGallerySignals(t, tester)
}

func absDiffU8(a, b uint8) uint8 {
	if a > b {
		return a - b
	}
	return b - a
}

func TestGalleryDetailMetaDownloadSaveAndLightboxAnnotate(t *testing.T) {
	h := newGalleryTestHarness(1100, 720)
	bmp1 := makeSolidBitmap(160, 120, color.NRGBA{R: 50, G: 130, B: 220, A: 255})
	bmp2 := makeSolidBitmap(160, 120, color.NRGBA{R: 220, G: 110, B: 60, A: 255})
	h.setBitmap("media://s1/b1.png", bmp1)
	h.setBitmap("media://s1/b2.png", bmp2)

	now := time.Now()
	r1 := pluginapi.MediaGalleryItem{
		ID: "r1", Kind: "drawn", SessionID: "s1", SessionTitle: "海报合集",
		Title: "主视觉一", Prompt: "prompt one", Model: "GPT Image 1", AspectRatio: "3:2",
		Width: 1536, Height: 1024, MediaRef: "media://s1/b1.png", CreatedAtUnix: now.Add(-time.Minute).Unix(), FamilySize: 2,
	}
	r2 := pluginapi.MediaGalleryItem{
		ID: "r2", Kind: "drawn", SessionID: "s1", SessionTitle: "海报合集",
		Title: "主视觉二", Prompt: "prompt two", Model: "GPT Image 1",
		Width: 1536, Height: 1024, MediaRef: "media://s1/b2.png", CreatedAtUnix: now.Unix(), FamilySize: 2, ParentIDs: []string{"r1"},
	}
	h.items = []pluginapi.MediaGalleryItem{r2, r1}
	h.details["r1"] = pluginapi.MediaGalleryDetailResponse{
		Item:   r1,
		Family: []pluginapi.MediaGalleryItem{r1, r2},
		Edges:  []pluginapi.MediaGalleryLineageEdge{{ParentID: "r1", ChildID: "r2"}},
	}
	h.detailMetas["r1"] = galleryDetailMeta{
		ProjectName:   "Plume Studio",
		RevisedPrompt: "expanded cinematic prompt one",
		Quality:       "high",
		DurationMs:    4200,
		BatchIndex:    0,
		BatchCount:    2,
	}
	h.detailMetas["r2"] = galleryDetailMeta{
		ProjectName:   "Plume Studio",
		RevisedPrompt: "prompt two",
		BatchIndex:    1,
		BatchCount:    2,
	}
	h.initialCtx = marshalJSON(galleryInitContext{OpenItemID: "r1"})

	m := locales.In("zh-Hans")
	tester := mountGalleryTester(t, h, 1100, 720, nil, nil, nil)
	tester.Frame()
	tester.Frame()

	// 1. 验证 image.detail_meta 1:1 渲染项目名、润色提示词、质量、耗时（4.2s）及同批序号 1/2、2/2。
	joined := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{
		"Plume Studio",
		m.GalleryRevisedPrefix() + "expanded cinematic prompt one",
		m.GalleryFactQuality(),
		"high",
		m.GalleryFactDuration(),
		"4.2s",
		"1/2",
		"2/2",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected detail metadata %q rendered, texts=%v", want, tester.Texts())
		}
	}

	// 2. 右栏另存为先走 media_gallery.action(download) 权限校验，通过后调用 deps.SaveMedia。
	if err := tester.Click(m.GallerySaveAs()); err != nil {
		t.Fatalf("click detail save as: %v", err)
	}
	tester.Frame()
	if len(h.actionCalls) == 0 || h.actionCalls[len(h.actionCalls)-1].ActionID != actionGalleryDownload {
		t.Fatalf("expected download RPC before SaveMedia, calls=%+v", h.actionCalls)
	}
	if len(h.savedMediaRefs) != 1 || h.savedMediaRefs[0] != "media://s1/b1.png" {
		t.Fatalf("expected deps.SaveMedia called with media://s1/b1.png, got=%+v", h.savedMediaRefs)
	}

	// 后端 download 拒绝时不得调用 deps.SaveMedia，并显示局部错误。
	h.actionErr = errors.New("download denied")
	if err := tester.Click(m.GallerySaveAs()); err != nil {
		t.Fatalf("click detail save as when denied: %v", err)
	}
	tester.Frame()
	if len(h.savedMediaRefs) != 1 {
		t.Fatalf("deps.SaveMedia must not run when download RPC fails, got=%+v", h.savedMediaRefs)
	}
	if !strings.Contains(strings.Join(tester.Texts(), " "), "download denied") {
		t.Fatalf("expected error banner on download deny, texts=%v", tester.Texts())
	}
	h.actionErr = nil

	// 3. 打开全屏灯箱：验证灯箱下载也走 SaveMedia，点批注先关灯箱再调 deps.Annotate（防双浮层遮挡）。
	if err := tester.Click(m.GalleryZoom()); err != nil {
		t.Fatalf("click zoom to open lightbox: %v", err)
	}
	tester.Frame()
	tester.Advance(360 * time.Millisecond)
	tester.Frame()
	if _, ok := tester.Find(m.LightboxZoomInLabel()); !ok {
		t.Fatalf("expected lightbox open before annotate click, texts=%v", tester.Texts())
	}
	if err := tester.Click(m.LightboxSaveAsLabel()); err != nil {
		t.Fatalf("click lightbox save: %v", err)
	}
	tester.Frame()
	if len(h.savedMediaRefs) != 2 || h.savedMediaRefs[1] != "media://s1/b1.png" {
		t.Fatalf("expected lightbox download to invoke SaveMedia, got=%+v", h.savedMediaRefs)
	}

	var lbOpenWhenAnnotate bool
	h.annotateRef = ""
	if err := tester.Click(m.AnnotateButton()); err != nil {
		t.Fatalf("click lightbox annotate: %v", err)
	}
	tester.Frame()
	_, lbOpenWhenAnnotate = tester.Find(m.LightboxZoomInLabel())
	if lbOpenWhenAnnotate {
		t.Fatal("expected lightbox closed immediately when clicking Annotate to avoid double-modal overlap")
	}
	if h.annotateRef != "media://s1/b1.png" {
		t.Fatalf("expected deps.Annotate invoked with media://s1/b1.png, got=%q", h.annotateRef)
	}
	assertCleanGallerySignals(t, tester)
}

func TestGalleryDraftProtectionLightboxOwnershipAndLocateInSession(t *testing.T) {
	h := newGalleryTestHarness(1100, 720)
	bmp1 := makeSolidBitmap(160, 120, color.NRGBA{R: 50, G: 130, B: 220, A: 255})
	bmp2 := makeSolidBitmap(160, 120, color.NRGBA{R: 220, G: 110, B: 60, A: 255})
	h.setBitmap("media://s1/b1.png", bmp1)
	h.setBitmap("media://s1/b2.png", bmp2)

	now := time.Now()
	r1 := pluginapi.MediaGalleryItem{
		ID: "r1", Kind: "drawn", SessionID: "s1", SessionTitle: "海报合集",
		Title: "主视觉一", Prompt: "prompt one", Model: "GPT Image 1",
		Width: 1536, Height: 1024, MediaRef: "media://s1/b1.png", CreatedAtUnix: now.Add(-time.Minute).Unix(), FamilySize: 2,
	}
	r2 := pluginapi.MediaGalleryItem{
		ID: "r2", Kind: "drawn", SessionID: "s1", SessionTitle: "海报合集",
		Title: "主视觉二", Prompt: "prompt two", Model: "GPT Image 1",
		Width: 1536, Height: 1024, MediaRef: "media://s1/b2.png", CreatedAtUnix: now.Unix(), FamilySize: 2, ParentIDs: []string{"r1"},
	}
	h.items = []pluginapi.MediaGalleryItem{r1, r2}
	h.details["r1"] = pluginapi.MediaGalleryDetailResponse{
		Item:   r1,
		Family: []pluginapi.MediaGalleryItem{r1, r2},
		Edges:  []pluginapi.MediaGalleryLineageEdge{{ParentID: "r1", ChildID: "r2"}},
	}
	h.detailMetas["r1"] = galleryDetailMeta{
		ToolCallID: "call-r1",
		MediaRef:   "media://s1/b1.png",
	}
	h.detailMetas["r2"] = galleryDetailMeta{
		ToolCallID: "call-r2",
		MediaRef:   "media://s1/b2.png",
	}
	h.initialCtx = marshalJSON(galleryInitContext{OpenItemID: "r1"})

	m := locales.In("zh-Hans")
	tester := mountGalleryTester(t, h, 1100, 720, nil, nil, nil)
	tester.Frame()
	tester.Frame()

	// 1. 画廊详情层绝不占用全局灯箱所有权（SetLightboxOwned 不应出现非空引用）。
	for _, ref := range h.lightboxOwned {
		if ref != "" {
			t.Fatalf("gallery detail overlay must not claim lightbox ownership, got %v", h.lightboxOwned)
		}
	}

	// 打开灯箱 -> 归属 b1.png -> 方向键切图 -> 归属 b2.png -> ESC 关闭 -> 释放 ""。
	if err := tester.Click(m.GalleryZoom()); err != nil {
		t.Fatalf("click zoom: %v", err)
	}
	tester.Frame()
	tester.Advance(360 * time.Millisecond)
	tester.Frame()
	tester.Key(0, ui.KeyRight)
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	tester.Advance(360 * time.Millisecond)
	tester.Frame()

	joinedOwned := strings.Join(h.lightboxOwned, ",")
	if !strings.Contains(joinedOwned, "media://s1/b1.png") ||
		!strings.Contains(joinedOwned, "media://s1/b2.png") ||
		h.lightboxOwned[len(h.lightboxOwned)-1] != "" {
		t.Fatalf("expected lightbox ownership sync b1 -> b2 -> '', got %v", h.lightboxOwned)
	}

	// 2. 灯箱已切到 r2 并同步详情，点击「在对话中查看」后经 deps.LocateInSession 透传 r2 的 sessionId/callId/mediaRef。
	if err := tester.Click(m.GalleryLocateChat()); err != nil {
		t.Fatalf("click locate in chat: %v", err)
	}
	tester.Frame()
	if len(h.locateCalls) != 1 || h.locateCalls[0].SessionID != "s1" || h.locateCalls[0].CallID != "call-r2" || h.locateCalls[0].MediaRef != "media://s1/b2.png" {
		t.Fatalf("expected LocateInSession(s1, call-r2, media://s1/b2.png), got %+v", h.locateCalls)
	}

	// 3. 改图提交结果为 ActionOutcomeDrafted（仅追加草稿未直发）时不得登记 awaitEdit 自动切图；
	//    同时在异步回调返回前继续输入新草稿，回调返回不得误删后续新输入。
	drafted := ActionOutcomeDrafted
	h.forceOutcome = &drafted
	h.delayAction = true
	if err := tester.Click(m.GalleryEditPlaceholder()); err != nil {
		t.Fatalf("focus edit bar: %v", err)
	}
	tester.Type("草稿一")
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if h.pendingActionDone == nil {
		t.Fatal("expected delayed attach RPC in flight")
	}
	// 在异步回调完成前继续键入新内容，版本号递增。
	tester.Type("继续补充")
	tester.Frame()
	h.pendingActionDone()
	h.pendingActionDone = nil
	tester.Frame()
	// 再次回车提交：若首轮异步回调未误清后续输入，则本次发送的 draftText 必须完整保留「草稿一继续补充」。
	h.delayAction = false
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if len(h.actionCalls) == 0 || h.actionCalls[len(h.actionCalls)-1].Params["draftText"] != "草稿一继续补充" {
		t.Fatalf("subsequent user input during in-flight edit submit must not be wiped, calls=%+v", h.actionCalls)
	}

	// 来了一张新图 r3：由于刚才只是 ActionOutcomeDrafted，不应触发 awaitEdit 自动切到 r3。
	r3 := pluginapi.MediaGalleryItem{
		ID: "r3", Kind: "drawn", SessionID: "s1", SessionTitle: "海报合集",
		Title: "不应自动切入", Prompt: "should not auto switch", Model: "GPT Image 1",
		Width: 1024, Height: 1024, MediaRef: "media://s1/b2.png",
		CreatedAtUnix: time.Now().Add(time.Second).Unix(), ParentIDs: []string{"r1"},
	}
	h.items = []pluginapi.MediaGalleryItem{r3, r1, r2}
	h.emit("gallery.updated", nil)
	tester.Frame()
	if tester.HasText("should not auto switch") {
		t.Fatalf("ActionOutcomeDrafted must not trigger awaitEdit auto-switch, texts=%v", tester.Texts())
	}
	assertCleanGallerySignals(t, tester)
}
