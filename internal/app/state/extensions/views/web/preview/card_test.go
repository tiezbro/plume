// card_test.go 覆盖 V21 BuildCard 的全部前端交互与像素回归：
// 关闭右侧面板后宽度即时贴合与竖向海报居中、右下角轻量激活胶囊零中心遮挡、点击激活不授手势与活视口真手势分离、
// 移入面板释放原卡片视口挂载、140ms 拖宽防抖、失焦暂停/恢复、复制与错态重试以及双主题双语零重建。
package preview

import (
	"errors"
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
)

func TestPreviewCardPosterCenteredAndWidthTracksContainerOnPanelClose(t *testing.T) {
	mZH := locales.In("zh-Hans")
	bus := newMockEventBus()
	snapID := "snap-pelican"
	art := pluginapi.PreviewArtifactView{
		SnapshotID: snapID,
		SessionID:  "sess-p1",
		Title:      "鹈鹕骑自行车",
		SourceKind: "html",
		Height:     520,
		Published:  true,
		InPanel:    true,
	}
	rpc := newMockPreviewRPC(pluginapi.WebSurfaceStateResponse{
		Mode:      "preview",
		MountSeq:  1,
		ActiveID:  snapID,
		Artifacts: []pluginapi.PreviewArtifactView{art},
	})
	portraitBmp := makeTestBitmap(t, 260, 420, color.RGBA{R: 205, G: 234, B: 253, A: 255})

	colWSig := ui.NewSignal[float32](480)
	var liveMounted bool
	view := pluginsurface.View{
		PluginID:  "plume.preview",
		SlotID:    "preview-card",
		SurfaceID: "ext:plume.preview:preview-card:call-close",
		SessionID: "sess-p1",
		PaneID:    "main",
		MountSeq:  1,
		Width:     colWSig,
		InitialContext: mustJSON(t, map[string]any{
			"paneId": "main", "sessionId": "sess-p1", "callId": "call-close", "done": true,
			"details": map[string]any{"snapshotId": snapID, "title": art.Title, "published": true, "height": 520},
		}),
		Call:      rpc.call,
		Subscribe: bus.subscribe,
	}
	deps := Deps{
		BuildViewport: func(resID string) {
			liveMounted = true
			ui.OnCleanup(func() { liveMounted = false })
			ui.Text("live-vp-" + resID)
		},
		Poster: func(id string) *ui.Bitmap {
			if id == snapID {
				return portraitBmp
			}
			return nil
		},
	}

	tt, _ := newThemedTester(900, 600, true, func() {
		ui.Column().Key("chat-col").Style(s.Width(func() s.Length { return s.Px(colWSig.Get()) })).Children(func() {
			BuildCard(view, deps)
		})
	})
	tt.Frame()
	tt.Frame()
	assertCleanReactive(t, tt)

	if liveMounted || !tt.HasText(mZH.PreviewWebMovedToPanelNotice()) {
		t.Fatalf("初始移入面板态卡片不应挂载活视口且应展示已移入提示：mounted=%v texts=%v", liveMounted, tt.Texts())
	}

	// 模拟关闭右侧面板（return_from_panel 事件）并在 40ms（<140ms 防抖窗口）内把对话列扩宽到 760px。
	art.InPanel = false
	rpc.stateResp.Artifacts = []pluginapi.PreviewArtifactView{art}
	bus.emit(eventSurfaceUpdated, mustJSON(t, map[string]any{
		"reason":     actionReturnFromPanel,
		"sessionId":  "sess-p1",
		"snapshotId": snapID,
		"artifact":   art,
	}))
	colWSig.Set(760)
	tt.Advance(40 * time.Millisecond)
	tt.Frame()

	moveRect, ok := tt.Find(mZH.PreviewWebMoveToPanel())
	if !ok {
		t.Fatalf("未找到移入面板按钮：%v", tt.Texts())
	}
	if moveRect.X+moveRect.W < 720 || moveRect.X+moveRect.W > 761 {
		t.Errorf("关闭右侧面板后卡片未立即贴合 760px 容器宽：moveRect=%+v", moveRect)
	}

	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	img := tt.Image()
	if img == nil {
		t.Fatal("tester.Image() 返回 nil")
	}
	isPosterBlue := func(px color.RGBA) bool {
		return px.R >= 180 && px.G >= 210 && px.B >= 230
	}
	minBlueX, maxBlueX := -1, -1
	for x := 2; x < 758; x++ {
		if isPosterBlue(img.RGBAAt(x, 70)) {
			if minBlueX < 0 {
				minBlueX = x
			}
			maxBlueX = x
		}
	}
	if minBlueX < 0 {
		t.Fatal("真渲染画面中未检测到静帧海报区域")
	}
	posterCenterX := float64(minBlueX+maxBlueX) / 2
	if math.Abs(posterCenterX-380) > 4 {
		t.Errorf("静帧图应水平居中于 760px 卡片（期望 x≈380），实际 [%d..%d] 中心=%.1f", minBlueX, maxBlueX, posterCenterX)
	}
	centerMidPx := img.RGBAAt(380, 187)
	if !isPosterBlue(centerMidPx) {
		t.Errorf("有静帧海报时画布正中心应清晰露出海报无遮挡：px=%+v", centerMidPx)
	}
	bgRef := img.RGBAAt(20, 187)
	rightEdgeDiff := 0
	for y := 150; y <= 225; y++ {
		for x := 760 - 85; x <= 756; x++ {
			px := img.RGBAAt(x, y)
			if absDiffU8(px.R, bgRef.R)+absDiffU8(px.G, bgRef.G)+absDiffU8(px.B, bgRef.B) > 12 {
				rightEdgeDiff++
			}
		}
	}
	if rightEdgeDiff > 0 {
		t.Errorf("静帧右侧中线空白区出现 %d 个非背景像素（激活胶囊不得挤占中线）", rightEdgeDiff)
	}

	// 反向缩窄至 460px（40ms 内），卡片外层与顶栏按钮不得横向溢出。
	colWSig.Set(460)
	tt.Advance(40 * time.Millisecond)
	tt.Frame()
	narrowMove, ok := tt.Find(mZH.PreviewWebMoveToPanel())
	if !ok || narrowMove.X+narrowMove.W > 461 {
		t.Errorf("缩窄至 460px 后卡片发生溢出：ok=%v move=%+v", ok, narrowMove)
	}

	// 点击静帧海报激活：发出 activate 动作并挂载受控视口。
	if err := tt.Click(mZH.PreviewWebClickToActivate()); err != nil {
		t.Fatalf("点击静帧激活失败：%v", err)
	}
	tt.Frame()
	if !liveMounted {
		t.Fatal("点击静帧激活后应挂载 deps.BuildViewport")
	}
	assertCleanReactive(t, tt)
}

func TestPreviewCardPosterKeepsClearCenterAndPlacesBadgeAtBottomRight(t *testing.T) {
	mZH := locales.In("zh-Hans")
	snapID := "snap-green-poster"
	rpc := newMockPreviewRPC(pluginapi.WebSurfaceStateResponse{
		Mode: "preview", MountSeq: 1, ActiveID: snapID,
		Artifacts: []pluginapi.PreviewArtifactView{{
			SnapshotID: snapID, SessionID: "sess-g", Title: "Animation Preview", Height: 300, Published: true,
		}},
	})
	greenBmp := makeTestBitmap(t, 520, 300, color.RGBA{R: 30, G: 180, B: 110, A: 255})

	view := pluginsurface.View{
		PluginID: "plume.preview", SlotID: "preview-card", SurfaceID: "card-green",
		SessionID: "sess-g", PaneID: "main", MountSeq: 1,
		InitialContext: mustJSON(t, map[string]any{
			"callId": "call-green", "done": true,
			"details": map[string]any{"snapshotId": snapID, "title": "Animation Preview", "published": true, "height": 300},
		}),
		Call: rpc.call,
	}
	deps := Deps{
		BuildViewport: func(id string) { ui.Text("vp-" + id) },
		Poster:        func(string) *ui.Bitmap { return greenBmp },
	}

	tt, _ := newThemedTester(520, 420, false, func() {
		BuildCard(view, deps)
	})
	tt.Frame()
	tt.Frame()
	assertCleanReactive(t, tt)

	img := tt.Image()
	if img == nil {
		t.Fatal("tester.Image() 返回 nil")
	}
	stageRect, ok := tt.Find(mZH.PreviewWebClickToActivate())
	if !ok || stageRect.W < 400 || stageRect.H < 200 {
		t.Fatalf("未找到静帧画布区域：rect=%+v ok=%v", stageRect, ok)
	}
	// 画布正中心应为绿色海报像素本身，零居中遮挡。
	cx, cy := int(stageRect.X+stageRect.W/2), int(stageRect.Y+stageRect.H/2)
	center := img.RGBAAt(cx, cy)
	if !(center.G > 150 && center.R < 60 && center.B < 140) {
		t.Fatalf("海报画布中心被遮挡，期望绿色海报像素，实际=%+v at (%d,%d)", center, cx, cy)
	}
	// 右下角叠放的轻量浅色激活胶囊存在于画布右下象限。
	badgePix := img.RGBAAt(int(stageRect.X+stageRect.W-32), int(stageRect.Y+stageRect.H-20))
	if badgePix.R < 150 || badgePix.G < 150 {
		t.Fatalf("右下角应渲染轻量浅色激活胶囊，实际=%+v", badgePix)
	}
}

func TestPreviewCardPosterActivationNoGestureAndLiveViewportGesture(t *testing.T) {
	mZH := locales.In("zh-Hans")
	snapID := "snap-gesture"
	rpc := newMockPreviewRPC(pluginapi.WebSurfaceStateResponse{
		Mode: "preview", MountSeq: 1, ActiveID: snapID,
		Artifacts: []pluginapi.PreviewArtifactView{{
			SnapshotID: snapID, SessionID: "sess-g2", Title: "Gesture Card", Height: 340, Published: true,
		}},
	})
	var gestures []string

	view := pluginsurface.View{
		PluginID: "plume.preview", SlotID: "preview-card", SurfaceID: "card-gesture",
		SessionID: "sess-g2", PaneID: "main", MountSeq: 1,
		InitialContext: mustJSON(t, map[string]any{
			"callId": "call-g2", "done": true,
			"details": map[string]any{"snapshotId": snapID, "title": "Gesture Card", "published": true, "height": 340},
		}),
		Call: rpc.call,
	}
	deps := Deps{
		BuildViewport: func(resID string) {
			ui.Column().Key("stub-vp-"+resID).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Text("LIVE_SURFACE_INNER")
			})
		},
		MarkGesture: func(id string) {
			gestures = append(gestures, id)
		},
	}

	tt, _ := newThemedTester(560, 440, false, func() {
		BuildCard(view, deps)
	})
	tt.Frame()
	tt.Frame()

	// 1. 点击静帧激活：严禁触发 deps.MarkGesture（防止 onload 注入自动 plume.send）。
	if err := tt.Click(mZH.PreviewWebClickToActivate()); err != nil {
		t.Fatalf("点击激活失败：%v", err)
	}
	tt.Frame()
	if len(gestures) != 0 {
		t.Fatalf("点击静帧激活卡片绝不可授予用户手势，实际 MarkGesture=%v", gestures)
	}
	if !tt.HasText("LIVE_SURFACE_INNER") {
		t.Fatalf("激活后未渲染受控视口：%v", tt.Texts())
	}

	// 2. 在活视口内发生真实指针点击：必须触发 deps.MarkGesture(snapID)。
	if err := tt.Click("LIVE_SURFACE_INNER"); err != nil {
		t.Fatalf("点击活视口内部失败：%v", err)
	}
	tt.Frame()
	if len(gestures) == 0 || gestures[0] != snapID {
		t.Fatalf("活视口内真实点击应上报 deps.MarkGesture(%q)，实际=%v", snapID, gestures)
	}

	// 3. 核验 isRealGestureEvent 拒绝已取消的 PointerUp 与非交互移动事件。
	if isRealGestureEvent(ui.InputEvent{Kind: ui.InputPointerUp, Canceled: true}) {
		t.Fatal("已取消的 PointerUp 不得视作有效用户手势")
	}
	if !isRealGestureEvent(ui.InputEvent{Kind: ui.InputKeyDown}) {
		t.Fatal("KeyDown 应视作有效用户手势")
	}
	assertCleanReactive(t, tt)
}

func TestPreviewCardMoveToPanelReleasesOriginalMountAndReturn(t *testing.T) {
	mZH := locales.In("zh-Hans")
	snapID := "snap-move"
	rpc := newMockPreviewRPC(pluginapi.WebSurfaceStateResponse{
		Mode: "preview", MountSeq: 2, ActiveID: snapID,
		Artifacts: []pluginapi.PreviewArtifactView{{
			SnapshotID: snapID, SessionID: "sess-m", Title: "Movable Card", Height: 340, Published: true,
		}},
	})
	var (
		liveMounted bool
		unmountCnt  int
		gestureReqs []string
	)

	view := pluginsurface.View{
		PluginID: "plume.preview", SlotID: "preview-card", SurfaceID: "card-move",
		SessionID: "sess-m", PaneID: "main", MountSeq: 2,
		InitialContext: mustJSON(t, map[string]any{
			"callId": "call-m", "done": true,
			"details": map[string]any{"snapshotId": snapID, "title": "Movable Card", "published": true, "height": 340},
		}),
		Call: rpc.call,
		Gesture: func(actionID, targetID string) (string, error) {
			gestureReqs = append(gestureReqs, actionID+":"+targetID)
			return "gest-tok-move-1", nil
		},
	}
	deps := Deps{
		BuildViewport: func(resID string) {
			liveMounted = true
			ui.OnCleanup(func() {
				liveMounted = false
				unmountCnt++
			})
			ui.Text("ACTIVE_CHAT_VP_" + resID)
		},
	}

	tt, _ := newThemedTester(560, 440, false, func() {
		BuildCard(view, deps)
	})
	tt.Frame()
	tt.Frame()

	// 先在对话流激活视口。
	if err := tt.Click(mZH.PreviewWebClickToActivate()); err != nil {
		t.Fatalf("激活失败：%v", err)
	}
	tt.Frame()
	if !liveMounted {
		t.Fatal("激活后应已挂载对话流视口")
	}

	// 点击「移入右侧面板」：须先向宿主申请单次手势令牌、发 move_to_panel 并立即释放原卡片视口挂载。
	if err := tt.Click(mZH.PreviewWebMoveToPanel()); err != nil {
		t.Fatalf("点击移入面板失败：%v", err)
	}
	tt.Frame()
	if liveMounted || unmountCnt != 1 {
		t.Fatalf("移入右侧面板后必须释放原卡片视口挂载：liveMounted=%v unmountCnt=%d", liveMounted, unmountCnt)
	}
	if !tt.HasText(mZH.PreviewWebMovedToPanelNotice()) {
		t.Fatalf("移入面板后应展示占位提示：%v", tt.Texts())
	}
	wantGest := hostActionOpenPanel + ":" + previewPanelSlotID
	if len(gestureReqs) != 1 || gestureReqs[0] != wantGest {
		t.Fatalf("移入面板应申请 %s 手势令牌，实际=%v", wantGest, gestureReqs)
	}
	acts := rpc.actionRequests()
	lastAct := acts[len(acts)-1]
	if lastAct.ActionID != actionMoveToPanel || lastAct.GestureToken != "gest-tok-move-1" || lastAct.MountSeq != 2 {
		t.Fatalf("move_to_panel RPC 载荷不符合预期：%+v", lastAct)
	}

	// 点击「回到对话」按钮切回静帧态。
	if err := tt.Click(mZH.PreviewWebReturnToChat()); err != nil {
		t.Fatalf("点击切回对话流失败：%v", err)
	}
	tt.Frame()
	if liveMounted || !tt.HasText(mZH.PreviewWebClickToActivate()) {
		t.Fatalf("切回对话流后应回到静帧未激活态：%v", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestPreviewCardWidthDebounceBlurPauseErrorRecoveryAndDualThemes(t *testing.T) {
	mZH := locales.In("zh-Hans")
	snapID := "snap-full"
	widthSig := ui.NewSignal[float32](500)
	focusedSig := ui.NewSignal(true)

	rpc := newMockPreviewRPC(pluginapi.WebSurfaceStateResponse{
		Mode: "preview", MountSeq: 3, ActiveID: snapID,
		Artifacts: []pluginapi.PreviewArtifactView{{
			SnapshotID: snapID, SessionID: "sess-f", Title: "Full Card", Height: 360, Published: true,
		}},
	})
	rpc.actionErr[actionCaptureCopy] = errors.New("clipboard image writer unavailable")

	var (
		vpMountCount int
		vpMounted    bool
	)
	view := pluginsurface.View{
		PluginID: "plume.preview", SlotID: "preview-card", SurfaceID: "card-full",
		SessionID: "sess-f", PaneID: "main", WindowID: "win-1", MountSeq: 3,
		Width: widthSig,
		InitialContext: mustJSON(t, map[string]any{
			"callId": "call-full", "done": true,
			"details": map[string]any{"snapshotId": snapID, "title": "Full Card", "published": true, "height": 360},
		}),
		Call: rpc.call,
	}
	deps := Deps{
		BuildViewport: func(resID string) {
			vpMountCount++
			vpMounted = true
			ui.OnCleanup(func() { vpMounted = false })
			ui.Text("VP_LIVE_" + resID)
		},
		Focused: focusedSig.Get,
	}

	tt, darkSig := newThemedTester(700, 480, false, func() {
		BuildCard(view, deps)
	})
	tt.Frame()
	tt.Frame()

	// 1. 激活活视口并验证 140ms 拖宽防抖。
	if err := tt.Click(mZH.PreviewWebClickToActivate()); err != nil {
		t.Fatalf("激活失败：%v", err)
	}
	tt.Frame()
	if !vpMounted {
		t.Fatal("激活后视口应挂载")
	}
	syncBeforeResize := len(rpc.syncMountRequests())
	widthSig.Set(640)
	tt.Advance(50 * time.Millisecond)
	tt.Frame()
	if len(rpc.syncMountRequests()) != syncBeforeResize {
		t.Fatalf("50ms 内（<140ms 防抖窗）不应提前发送 sync_mount：before=%d after=%d", syncBeforeResize, len(rpc.syncMountRequests()))
	}
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	syncReqs := rpc.syncMountRequests()
	if len(syncReqs) != syncBeforeResize+1 || syncReqs[len(syncReqs)-1].Width != 640 {
		t.Fatalf("140ms 防抖到期后应提交新宽度 640 到 sync_mount：reqs=%+v", syncReqs)
	}

	// 2. 失焦暂停与复焦恢复。
	focusedSig.Set(false)
	tt.Frame()
	if vpMounted || !tt.HasText(mZH.PreviewWebPausedBlur()) {
		t.Fatalf("失焦后应暂停卸载视口并展示失焦暂停文案：vpMounted=%v texts=%v", vpMounted, tt.Texts())
	}
	focusedSig.Set(true)
	tt.Frame()
	if !vpMounted {
		t.Fatal("重新获焦后应自动恢复活视口挂载")
	}

	// 3. 复制整页失败显式展示错态条（绝不误报成功），点击重试后清除错误并恢复。
	if err := tt.Click(mZH.PreviewWebCopyFullPage()); err != nil {
		t.Fatalf("点击复制整页失败：%v", err)
	}
	tt.Frame()
	if !tt.HasText("clipboard image writer unavailable") || !tt.HasText(mZH.CommonRetry()) {
		t.Fatalf("复制失败应展示错误条与重试按钮：%v", tt.Texts())
	}
	delete(rpc.actionErr, actionCaptureCopy)
	if err := tt.Click(mZH.CommonRetry()); err != nil {
		t.Fatalf("点击重试按钮失败：%v", err)
	}
	tt.Frame()
	if tt.HasText("clipboard image writer unavailable") {
		t.Fatalf("重试恢复后应清除错误提示：%v", tt.Texts())
	}

	// 4. 暗色与英文热切换零重建审计。
	lightImg := tt.Image()
	darkSig.Set(true)
	tt.SetDark(true)
	tt.Frame()
	tt.Frame()
	if lightImg.RGBAAt(4, 4) == tt.Image().RGBAAt(4, 4) {
		t.Fatal("深色切换后背景像素应发生变化")
	}
	tt.SetLocale("en")
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), " "), "Full Card") {
		t.Fatalf("切英文后标题应保留：%v", tt.Texts())
	}
	if vpMountCount < 2 {
		t.Fatalf("预期经历激活与复焦重挂，实际 vpMountCount=%d", vpMountCount)
	}
	assertCleanReactive(t, tt)
}

// TestPreviewCardBlurDeactivateBroadcastBeforeRPCReturnAutoResumesOnFocus 回归验证 MF-6：
// 真实后端先广播 web_surface.updated(reason=deactivate) 再返回 RPC 响应时，失焦→复焦仍自动恢复对话流活视口。
func TestPreviewCardBlurDeactivateBroadcastBeforeRPCReturnAutoResumesOnFocus(t *testing.T) {
	mZH := locales.In("zh-Hans")
	bus := newMockEventBus()
	snapID := "snap-blur-order"
	focusedSig := ui.NewSignal(true)
	art := pluginapi.PreviewArtifactView{
		SnapshotID: snapID, SessionID: "sess-bo", Title: "Blur Order Card", Height: 340, Published: true,
	}
	rpc := newMockPreviewRPC(pluginapi.WebSurfaceStateResponse{
		Mode: "preview", MountSeq: 1, ActiveID: snapID,
		Artifacts: []pluginapi.PreviewArtifactView{art},
	})

	var (
		vpMounted     bool
		activateCount int
	)
	rpc.onAction = func(req pluginapi.WebSurfaceActionRequest) (pluginapi.WebSurfaceActionResponse, error) {
		if req.ActionID == actionActivate {
			activateCount++
		}
		// 严格模拟真实后端 actions.go:85-105：先广播 deactivate 事件，随后才返回 RPC 响应。
		if req.ActionID == actionDeactivate {
			bus.emit(eventSurfaceUpdated, mustJSON(t, map[string]any{
				"reason":     actionDeactivate,
				"sessionId":  "sess-bo",
				"snapshotId": snapID,
				"artifact":   art,
				"refresh":    true,
			}))
		}
		return pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true, ActiveID: snapID}, nil
	}

	view := pluginsurface.View{
		PluginID: "plume.preview", SlotID: "preview-card", SurfaceID: "card-blur-order",
		SessionID: "sess-bo", PaneID: "main", MountSeq: 1,
		InitialContext: mustJSON(t, map[string]any{
			"callId": "call-bo", "done": true,
			"details": map[string]any{"snapshotId": snapID, "title": art.Title, "published": true, "height": 340},
		}),
		Call:      rpc.call,
		Subscribe: bus.subscribe,
	}
	deps := Deps{
		BuildViewport: func(resID string) {
			vpMounted = true
			ui.OnCleanup(func() { vpMounted = false })
			ui.Text("BLUR_ORDER_VP_" + resID)
		},
		Focused: focusedSig.Get,
	}

	tt, _ := newThemedTester(560, 440, false, func() {
		BuildCard(view, deps)
	})
	tt.Frame()
	tt.Frame()

	// 1. 激活对话流视口。
	if err := tt.Click(mZH.PreviewWebClickToActivate()); err != nil {
		t.Fatalf("点击激活失败：%v", err)
	}
	tt.Frame()
	if !vpMounted || activateCount != 1 {
		t.Fatalf("激活后应挂载活视口：vpMounted=%v activateCount=%d", vpMounted, activateCount)
	}

	// 2. 应用失焦：后端先广播 deactivate 事件再返回 RPC 响应，卡片应停帧保留 pausedByBlur。
	focusedSig.Set(false)
	tt.Frame()
	if vpMounted || !tt.HasText(mZH.PreviewWebPausedBlur()) {
		t.Fatalf("失焦后应暂停卸载视口并展示失焦暂停文案：vpMounted=%v texts=%v", vpMounted, tt.Texts())
	}

	// 3. 重新聚焦：必须自动重发 activate 并恢复活视口挂载。
	focusedSig.Set(true)
	tt.Frame()
	if !vpMounted || activateCount != 2 {
		t.Fatalf("先事件后响应的失焦停用后，重新聚焦必须自动恢复活视口：vpMounted=%v activateCount=%d", vpMounted, activateCount)
	}
	assertCleanReactive(t, tt)
}

// TestPreviewCardMoveToPanelGestureFailClosed 回归验证 MF-7：
// move_to_panel 手势回调为 nil、报错或返回空令牌时必须 fail-closed 报错拦截，绝不带空令牌发 RPC 导致卡片卡死。
func TestPreviewCardMoveToPanelGestureFailClosed(t *testing.T) {
	mZH := locales.In("zh-Hans")
	snapID := "snap-gest-fc"
	rpc := newMockPreviewRPC(pluginapi.WebSurfaceStateResponse{
		Mode: "preview", MountSeq: 2, ActiveID: snapID,
		Artifacts: []pluginapi.PreviewArtifactView{{
			SnapshotID: snapID, SessionID: "sess-fc", Title: "Gesture FailClosed", Height: 340, Published: true,
		}},
	})

	// 子场景 A：v.Gesture == nil 时点击移入面板，零 move_to_panel RPC 且展示本地化错误条。
	var vpMountedA bool
	viewA := pluginsurface.View{
		PluginID: "plume.preview", SlotID: "preview-card", SurfaceID: "card-fc-nil",
		SessionID: "sess-fc", PaneID: "main", MountSeq: 2,
		InitialContext: mustJSON(t, map[string]any{
			"callId": "call-fc-a", "done": true,
			"details": map[string]any{"snapshotId": snapID, "title": "Gesture FailClosed", "published": true, "height": 340},
		}),
		Call: rpc.call,
	}
	depsA := Deps{
		BuildViewport: func(resID string) {
			vpMountedA = true
			ui.OnCleanup(func() { vpMountedA = false })
			ui.Text("FC_VP_A_" + resID)
		},
	}
	ttA, _ := newThemedTester(560, 440, false, func() { BuildCard(viewA, depsA) })
	ttA.Frame()
	ttA.Frame()
	if err := ttA.Click(mZH.PreviewWebClickToActivate()); err != nil {
		t.Fatalf("子场景 A 激活失败：%v", err)
	}
	ttA.Frame()
	if err := ttA.Click(mZH.PreviewWebMoveToPanel()); err != nil {
		t.Fatalf("子场景 A 点击移入面板失败：%v", err)
	}
	ttA.Frame()
	for _, act := range rpc.actionRequests() {
		if act.ActionID == actionMoveToPanel {
			t.Fatalf("Gesture 为 nil 时绝不可发出 move_to_panel RPC：%+v", act)
		}
	}
	if !vpMountedA || ttA.HasText(mZH.PreviewWebMovedToPanelNotice()) {
		t.Fatalf("手势失败拦截后应保持原活视口且不得进入已移入面板态：vpMounted=%v texts=%v", vpMountedA, ttA.Texts())
	}
	if !ttA.HasText(mZH.PreviewWebUnavailable()) || !ttA.HasText(mZH.CommonRetry()) {
		t.Fatalf("Gesture 为 nil 时应显式反馈本地化错误与重试按钮：%v", ttA.Texts())
	}
	assertCleanReactive(t, ttA)

	// 子场景 B：v.Gesture 返回错误或空令牌均拦截；恢复有效令牌后才发出 move_to_panel 并释放原卡片视口。
	rpcB := newMockPreviewRPC(rpc.stateResp)
	var (
		vpMountedB bool
		gestToken  string
		gestErr    = errors.New("gesture authorization denied")
	)
	viewB := pluginsurface.View{
		PluginID: "plume.preview", SlotID: "preview-card", SurfaceID: "card-fc-err",
		SessionID: "sess-fc", PaneID: "main", MountSeq: 2,
		InitialContext: mustJSON(t, map[string]any{
			"callId": "call-fc-b", "done": true,
			"details": map[string]any{"snapshotId": snapID, "title": "Gesture FailClosed", "published": true, "height": 340},
		}),
		Call: rpcB.call,
		Gesture: func(_, _ string) (string, error) {
			return gestToken, gestErr
		},
	}
	depsB := Deps{
		BuildViewport: func(resID string) {
			vpMountedB = true
			ui.OnCleanup(func() { vpMountedB = false })
			ui.Text("FC_VP_B_" + resID)
		},
	}
	ttB, _ := newThemedTester(560, 440, false, func() { BuildCard(viewB, depsB) })
	ttB.Frame()
	ttB.Frame()
	if err := ttB.Click(mZH.PreviewWebClickToActivate()); err != nil {
		t.Fatalf("子场景 B 激活失败：%v", err)
	}
	ttB.Frame()

	// B1: 手势报错 -> 拦阻 RPC 并显示错误文本。
	if err := ttB.Click(mZH.PreviewWebMoveToPanel()); err != nil {
		t.Fatalf("B1 点击移入面板失败：%v", err)
	}
	ttB.Frame()
	if !vpMountedB || !ttB.HasText("gesture authorization denied") {
		t.Fatalf("B1 手势报错应保持视口并展示错误原文：vpMounted=%v texts=%v", vpMountedB, ttB.Texts())
	}

	// B2: 手势无错但返回空白令牌 -> 仍拦阻 RPC 并展示不可用错误。
	gestErr = nil
	gestToken = "   "
	if err := ttB.Click(mZH.PreviewWebMoveToPanel()); err != nil {
		t.Fatalf("B2 点击移入面板失败：%v", err)
	}
	ttB.Frame()
	for _, act := range rpcB.actionRequests() {
		if act.ActionID == actionMoveToPanel {
			t.Fatalf("手势报错或空令牌绝不可发出 move_to_panel RPC：%+v", act)
		}
	}
	if !vpMountedB || !ttB.HasText(mZH.PreviewWebUnavailable()) {
		t.Fatalf("B2 空手势令牌应保持视口并显式报错：vpMounted=%v texts=%v", vpMountedB, ttB.Texts())
	}

	// B3: 恢复有效手势令牌后再次点击 -> 发出带令牌的 move_to_panel 并释放原卡片视口。
	gestToken = "valid-gest-tok-2"
	if err := ttB.Click(mZH.PreviewWebMoveToPanel()); err != nil {
		t.Fatalf("B3 点击移入面板失败：%v", err)
	}
	ttB.Frame()
	if vpMountedB || !ttB.HasText(mZH.PreviewWebMovedToPanelNotice()) {
		t.Fatalf("B3 有效手势令牌应成功移入面板并释放原视口：vpMounted=%v texts=%v", vpMountedB, ttB.Texts())
	}
	actsB := rpcB.actionRequests()
	lastB := actsB[len(actsB)-1]
	if lastB.ActionID != actionMoveToPanel || lastB.GestureToken != "valid-gest-tok-2" {
		t.Fatalf("B3 move_to_panel 载荷不符：%+v", lastB)
	}
	assertCleanReactive(t, ttB)
}
