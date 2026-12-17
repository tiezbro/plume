// native_scroll_regression_test.go 提供桌面壳层原生滚动与独立 Overlay 滚动块的真渲染级集成回归测试：
// 覆盖对话虚拟列表触控板橡皮筋拉伸与像素级复位、跨会话切换零串状态、长列表跨未测行原生滚轮滑行、
// ScrollTo 滚轮打断、减弱动态效果瞬切，以及设置页独立 Overlay 滚动条隐藏透传、右缘唤醒翻页与滑块拖拽。
package shell

import (
	"bytes"
	"fmt"
	"image"
	"math"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	"plume/internal/app/state/kit"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/core/llm"
)

func cropImageRegion(img *image.RGBA, x0, y0, x1, y1 int) []byte {
	b := img.Bounds()
	x0, y0 = max(b.Min.X, x0), max(b.Min.Y, y0)
	x1, y1 = min(b.Max.X, x1), min(b.Max.Y, y1)
	rowBytes := (x1 - x0) * 4
	out := make([]byte, 0, rowBytes*(y1-y0))
	for y := y0; y < y1; y++ {
		off := img.PixOffset(x0, y)
		out = append(out, img.Pix[off:off+rowBytes]...)
	}
	return out
}

func TestNativeScrollTranscriptRubberbandWheelInterruptAndIsolation(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.notifyAll()
	now := time.Now().UnixMilli()

	para := strings.Repeat("原生滚动真渲染回归测试段落，用于生成充足的对话内容高度。\n\n", 8)
	var longMsgs []llm.Message
	for i := range 10 {
		ts := now - int64((20-i)*10_000)
		longMsgs = append(longMsgs,
			llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: fmt.Sprintf("长对话问题 #%d", i+1)}}, Timestamp: ts},
			llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: para}}, StopReason: llm.StopDone, Timestamp: ts + 2_000},
		)
	}
	sA := seedTestSession(t, h, "原生滚动会话A", longMsgs)
	sB := seedTestSession(t, h, "原生滚动会话B", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "会话 B 首问"}}, Timestamp: now - 9_000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: para}}, StopReason: llm.StopDone, Timestamp: now - 7_000},
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "会话 B 追问"}}, Timestamp: now - 5_000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: para}}, StopReason: llm.StopDone, Timestamp: now - 3_000},
	})

	h.app.sessions.OpenSession(sA.ID)
	h.applyUntil("加载会话 A", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == len(longMsgs)
	})
	h.settle()

	v := h.app.CurrentView()
	// 先停在对话顶部并等待滚动条完全淡出，捕获静止基线像素。
	v.ListEl.ScrollTo(0, s.Start)
	h.tester.Frame()
	h.settle()
	for range 80 {
		h.tester.Advance(16 * time.Millisecond)
	}
	if kit.ScrollMaxY(v.ScrollState) < 600 {
		t.Fatalf("长对话 MaxY 应大于 600，got=%.1f", kit.ScrollMaxY(v.ScrollState))
	}
	cx, cy := float32(480), float32(280)
	// 先将指针停在目标点并等待 hover/滚动条稳定，确保拉伸前与回弹后的静止帧鼠标态完全一致。
	h.tester.MoveTo(ui.Point{X: cx, Y: cy})
	h.tester.Frame()
	for range 80 {
		h.tester.Advance(16 * time.Millisecond)
	}

	// 1. 顶部触控板下拉越界：ScrollState.Y 必须保持在 0，对话正文区域像素发生 GPU 下移，松手回弹且淡出后像素完全归位。
	restRegion := cropImageRegion(h.tester.Image(), 200, 80, 1000, 420)
	for range 4 {
		h.tester.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DY: -45, Precise: true, Phase: ui.ScrollMoved})
		h.tester.Advance(16 * time.Millisecond)
	}
	if kit.ScrollY(v.ScrollState) != 0 {
		t.Fatalf("顶部橡皮筋越界拉伸绝不可污染 ScrollState.Y，got=%.2f", kit.ScrollY(v.ScrollState))
	}
	stretchedRegion := cropImageRegion(h.tester.Image(), 200, 80, 1000, 420)
	if bytes.Equal(restRegion, stretchedRegion) {
		t.Fatal("顶部橡皮筋越界拉伸应通过纯 GPU Translate 真实下移对话正文像素")
	}
	h.tester.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{Precise: true, Phase: ui.ScrollEnded})
	// 等待回弹收敛 + 800ms 滚动条自动淡出（280ms）后，对话正文区域像素必须与静止基线完全一致（零亚像素残留）。
	for range 120 {
		h.tester.Advance(16 * time.Millisecond)
	}
	if kit.ScrollY(v.ScrollState) != 0 {
		t.Fatalf("顶部橡皮筋回弹完成后 ScrollState.Y 应仍为 0，got=%.2f", kit.ScrollY(v.ScrollState))
	}
	settledRegion := cropImageRegion(h.tester.Image(), 200, 80, 1000, 420)
	if !bytes.Equal(restRegion, settledRegion) {
		t.Fatal("顶部橡皮筋回弹收敛并淡出滚动条后，对话正文区域像素应与初始静止帧完全一致（不得残留亚像素偏移）")
	}

	// 2. 长虚拟列表连续外接鼠标滚轮跨未测量行滑行：不得因行高重测被中途腰斩。
	h.tester.Wheel(ui.Point{X: cx, Y: cy}, 0, 140, false, 0)
	h.tester.Advance(48 * time.Millisecond)
	midY := kit.ScrollY(v.ScrollState)
	h.tester.Advance(220 * time.Millisecond)
	if midY <= 0 || midY >= 138 {
		t.Fatalf("外接鼠标滚轮中途应平滑推进 (0, 138)，got midY=%.2f", midY)
	}
	if math.Abs(float64(kit.ScrollY(v.ScrollState)-140)) > 8 {
		t.Fatalf("长列表外接鼠标滚轮最终应收敛到 ~140，got=%.2f", kit.ScrollY(v.ScrollState))
	}
	// 连续滚动穿越更多未测量行，验证位移完整累计。
	beforeMulti := kit.ScrollY(v.ScrollState)
	for range 4 {
		h.tester.Wheel(ui.Point{X: cx, Y: cy}, 0, 160, false, 0)
		h.tester.Advance(32 * time.Millisecond)
	}
	h.tester.Advance(240 * time.Millisecond)
	if kit.ScrollY(v.ScrollState) < beforeMulti+500 {
		t.Fatalf("长虚拟列表连续滚轮跨未测行不应被截断：before=%.1f after=%.1f", beforeMulti, kit.ScrollY(v.ScrollState))
	}

	// 3. 程序化 ScrollTo 动画中途拨动外接鼠标滚轮必须立即打断滑行。
	v.ScrollState.ScrollTo(0, 0, ui.Animation{Duration: 420 * time.Millisecond, Ease: ui.EaseOut})
	h.tester.Frame()
	h.tester.Advance(80 * time.Millisecond)
	if !v.ScrollState.Scrolling() {
		t.Fatal("ScrollTo 动画中途 st.Scrolling() 应为 true")
	}
	h.tester.Wheel(ui.Point{X: cx, Y: cy}, 0, 100, false, 0)
	if v.ScrollState.Scrolling() {
		t.Fatal("外接鼠标滚轮必须能立即打断正在进行的 ScrollTo 动画")
	}

	// 4. 跨会话像素级隔离：先捕获干净会话 B 静止正文像素基线，再切回会话 A 拉出橡皮筋并立刻切至会话 B，
	// 断言会话 B 正文像素与干净基线 100% 字节一致（彻底证伪残余 Translate 串会话）。
	h.app.sessions.OpenSession(sB.ID)
	h.applyUntil("预载会话 B 基线", func() bool {
		vb := h.app.CurrentView()
		return vb != nil && vb.Id == sB.ID && !vb.Loading && len(vb.Messages) == 4
	})
	h.app.CurrentView().ListEl.ScrollTo(0, s.Start)
	h.tester.MoveTo(ui.Point{X: cx, Y: cy})
	h.tester.Frame()
	h.settle()
	for range 80 {
		h.tester.Advance(16 * time.Millisecond)
	}
	sessionBCleanPix := cropImageRegion(h.tester.Image(), 200, 80, 1000, 420)
	cleanBScrollY := kit.ScrollY(h.app.CurrentView().ScrollState)

	h.app.sessions.OpenSession(sA.ID)
	h.applyUntil("切回会话 A", func() bool {
		va := h.app.CurrentView()
		return va != nil && va.Id == sA.ID && !va.Loading
	})
	h.app.CurrentView().ListEl.ScrollTo(0, s.Start)
	h.tester.Frame()
	h.settle()
	for range 4 {
		h.tester.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DY: -50, Precise: true, Phase: ui.ScrollMoved})
		h.tester.Advance(16 * time.Millisecond)
	}
	h.app.sessions.OpenSession(sB.ID)
	h.applyUntil("切换至会话 B", func() bool {
		vb := h.app.CurrentView()
		return vb != nil && vb.Id == sB.ID && !vb.Loading && len(vb.Messages) == 4
	})
	h.tester.Frame()
	if vb := h.app.CurrentView(); vb != nil && math.Abs(float64(kit.ScrollY(vb.ScrollState)-cleanBScrollY)) > 0.5 {
		t.Fatalf("会话 A 拉出橡皮筋后立即切换至会话 B，首帧滚动位置不应发生漂移：want=%.2f got=%.2f", cleanBScrollY, kit.ScrollY(vb.ScrollState))
	}
	// 等待 #018 B2 115ms 纯透明度呼吸显影收敛后，验证整块区域像素与干净基线严格一致（零残余橡皮筋位移）。
	for range 9 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	sessionBSettledPix := cropImageRegion(h.tester.Image(), 200, 80, 1000, 420)
	if !bytes.Equal(sessionBCleanPix, sessionBSettledPix) {
		t.Fatal("会话 A 拉出橡皮筋后切换至会话 B，正文像素应与干净基线完全一致（不得串入 Translate 位移）")
	}

	// 5. 减弱动态效果：开启后滚轮应 1 帧直达目标且无越界橡皮筋。
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.tester.Frame()
	vb := h.app.CurrentView()
	vb.ListEl.ScrollTo(0, s.Start)
	h.tester.Frame()
	h.settle()
	beforeRed := kit.ScrollY(vb.ScrollState)
	h.tester.Wheel(ui.Point{X: cx, Y: cy}, 0, 100, false, 0)
	h.tester.Frame()
	if math.Abs(float64(kit.ScrollY(vb.ScrollState)-(beforeRed+100))) > 2 {
		t.Fatalf("减弱动态效果下滚轮应 1 帧直达目标：before=%.1f got=%.1f", beforeRed, kit.ScrollY(vb.ScrollState))
	}
}

func TestNativeScrollSettingsOverlayScrollbarWakePageAndDrag(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Settings.SettingsOpen = true
	h.notifyAll()
	h.tester.Frame()
	h.settle()
	for range 80 {
		h.tester.Advance(16 * time.Millisecond)
	}

	if kit.ScrollMaxY(h.app.Settings.SettingsScroll) < 100 {
		t.Fatalf("设置页应存在足够溢出内容以检验原生滚动，got MaxY=%.1f", kit.ScrollMaxY(h.app.Settings.SettingsScroll))
	}

	// 依据 settings.go 居中模态弹窗尺寸计算设置内容区精确右缘坐标（1240×760 -> left=32, w=1176, top=57, h=646）。
	b := h.tester.Image().Bounds()
	winW, winH := float32(b.Dx()), float32(b.Dy())
	dlgW := min(winW-64, float32(1280))
	dlgH := min(winH*0.85, float32(872))
	dlgLeft := float32(math.Round(float64((winW - dlgW) / 2)))
	dlgTop := float32(math.Round(float64((winH - dlgH) / 2)))
	edgeX := dlgLeft + dlgW - 5
	trackBottomY := dlgTop + dlgH - 36
	thumbStartY := dlgTop + 48 + 40

	// 1. 滚动条完全隐藏时，直接点击设置页最右缘（不提前移入唤醒）不得误触发 85% 翻页。
	h.tester.ClickAt(ui.Point{X: edgeX, Y: trackBottomY})
	h.tester.Advance(250 * time.Millisecond)
	if kit.ScrollY(h.app.Settings.SettingsScroll) > 1 {
		t.Fatalf("滚动条隐藏期直接点击最右缘不得误触发翻页，got Y=%.1f", kit.ScrollY(h.app.Settings.SettingsScroll))
	}

	// 2. 指针移入设置内容区最右缘唤醒独立 Overlay 滚动条并推进淡入（>12% 可见），随后点击下方轨道应平滑向下翻页。
	h.tester.MoveTo(ui.Point{X: edgeX, Y: trackBottomY})
	h.tester.Advance(64 * time.Millisecond)
	h.tester.ClickAt(ui.Point{X: edgeX, Y: trackBottomY})
	for range 22 {
		h.tester.Advance(16 * time.Millisecond)
	}
	if kit.ScrollY(h.app.Settings.SettingsScroll) < 80 {
		t.Fatalf("右缘唤醒并淡入可见后点击下方轨道应平滑向下翻页，got Y=%.1f", kit.ScrollY(h.app.Settings.SettingsScroll))
	}

	// 3. 在滑块位置按下并向下拖拽，应实时跟手带动设置页滚动，松手后正确清态。
	kit.EnsureScroll(&h.app.Settings.SettingsScroll).ScrollTo(0, 0)
	h.tester.Frame()
	h.tester.MoveTo(ui.Point{X: edgeX, Y: thumbStartY})
	h.tester.Advance(64 * time.Millisecond)
	h.tester.Press(ui.Point{X: edgeX, Y: thumbStartY}, 0)
	h.tester.MoveTo(ui.Point{X: edgeX, Y: thumbStartY + 180})
	h.tester.Frame()
	h.tester.Release(ui.Point{X: edgeX, Y: thumbStartY + 180})
	h.tester.Frame()
	if kit.ScrollY(h.app.Settings.SettingsScroll) < 60 {
		t.Fatalf("拖拽设置页独立 Overlay 滚动块应明显带动页面向下滚动，got Y=%.1f", kit.ScrollY(h.app.Settings.SettingsScroll))
	}
}

func TestNativeScrollMarket78ConnectorsSmoothAndZeroPostStopJitter(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false

	hub := &h.app.AgentRuntime.ExtensionsHub
	hub.EnsureInit()
	entries := make([]coremarket.Entry, 78)
	for i := range entries {
		entries[i] = coremarket.Entry{
			ID:          fmt.Sprintf("market-conn-%02d", i),
			Kind:        coremarket.KindConnector,
			Name:        fmt.Sprintf("Connector Service %d", i+1),
			Description: "连接器用于接入团队工作流、日程与知识库数据，实现自动化查询与写入操作。",
			Author:      "Plume Official",
			Category:    "工作流",
			Version:     "1.2.0",
		}
	}
	hub.Market.Catalog = coremarket.CatalogSnapshot{Entries: entries, Loaded: true}
	hub.Market.SetFilter(stateext.TabConnectors, stateext.FilterAll)
	h.app.AgentRuntime.SidebarNav.OpenExtensions(hub, stateext.TabConnectors)
	h.notifyAll()
	h.tester.Frame()
	h.tester.Frame()
	h.settle()

	if kit.ScrollMaxY(hub.HubScroll) < 2000 {
		t.Fatalf("78 张连接器卡片市场页应产生完整滚动范围 MaxY>=2000，got=%.1f", kit.ScrollMaxY(hub.HubScroll))
	}
	b := h.tester.Image().Bounds()
	winW, winH := float32(b.Dx()), float32(b.Dy())
	cx, cy := winW*0.55, winH*0.55

	// 1. 顶部捕获静止基线并验证外接鼠标顶边滚轮零抽搐（像素 100% 字节一致）。
	h.tester.MoveTo(ui.Point{X: cx, Y: cy})
	h.tester.Frame()
	for range 80 {
		h.tester.Advance(16 * time.Millisecond)
	}
	topRestPix := cropImageRegion(h.tester.Image(), 120, 120, int(winW)-40, int(winH)-60)
	for range 3 {
		h.tester.Wheel(ui.Point{X: cx, Y: cy}, 0, -40, false, 0)
		h.tester.Advance(16 * time.Millisecond)
	}
	afterWheelPix := cropImageRegion(h.tester.Image(), 120, 120, int(winW)-40, int(winH)-60)
	if !bytes.Equal(topRestPix, afterWheelPix) {
		t.Fatal("顶部边界拨动外接鼠标滚轮绝不可产生任何抽搐像素变化")
	}

	// 2. 中段连续 45 帧触控板滚动并测量真实壳层单帧平均耗时，再拉回顶部撞边回弹。
	scrollStart := time.Now()
	for range 45 {
		h.tester.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DY: 22, Precise: true, Phase: ui.ScrollMoved})
		h.tester.Advance(16 * time.Millisecond)
	}
	scrollAvg := time.Since(scrollStart) / 45
	t.Logf("完整桌面壳层 78 连接器卡片中段滚动单帧均值（含无头软件光栅）=%v, Y=%.1f, MaxY=%.1f", scrollAvg, kit.ScrollY(hub.HubScroll), kit.ScrollMaxY(hub.HubScroll))
	if kit.ScrollY(hub.HubScroll) < 800 {
		t.Fatalf("连续触控板向下滚动应推进至 Y>=800，got=%.1f", kit.ScrollY(hub.HubScroll))
	}

	// 滚回顶部并拉出橡皮筋后等待回弹归零（< 400ms）+ 滚条淡出，随后连续检查 10 帧像素完全静止零微颤。
	kit.EnsureScroll(&hub.HubScroll).ScrollTo(0, 0)
	h.tester.Frame()
	for range 3 {
		h.tester.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DY: -40, Precise: true, Phase: ui.ScrollMoved})
		h.tester.Advance(16 * time.Millisecond)
	}
	h.tester.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{Precise: true, Phase: ui.ScrollEnded})
	for range 90 {
		h.tester.Advance(16 * time.Millisecond)
	}
	settledPix := cropImageRegion(h.tester.Image(), 120, 120, int(winW)-40, int(winH)-60)
	if !bytes.Equal(topRestPix, settledPix) {
		t.Fatal("市场页顶部回弹收敛后画面像素必须与初始静止基线 100% 字节一致（零亚像素残留）")
	}
	for i := range 10 {
		h.tester.Advance(16 * time.Millisecond)
		nextPix := cropImageRegion(h.tester.Image(), 120, 120, int(winW)-40, int(winH)-60)
		if !bytes.Equal(settledPix, nextPix) {
			t.Fatalf("滚动停稳后第 %d 帧出现异常像素抖动", i+1)
		}
	}

	// 3. 唤醒并真实拖拽最右侧 Overlay 滚动条滑块至中下部再回拖至中上部，验证每步零白屏。
	// 主工作区外框右侧带 CardInset(8)+1px 边框，故市场滚动容器右缘热区位于 winW-14 附近。
	edgeX := winW - 14
	startY := float32(110)
	h.tester.MoveTo(ui.Point{X: edgeX, Y: startY})
	h.tester.Frame()
	h.tester.Advance(64 * time.Millisecond)
	h.tester.Press(ui.Point{X: edgeX, Y: startY}, 0)
	h.tester.MoveTo(ui.Point{X: edgeX, Y: winH * 0.72})
	h.tester.Frame()
	h.tester.MoveTo(ui.Point{X: edgeX, Y: winH * 0.38})
	h.tester.Frame()
	h.tester.Release(ui.Point{X: edgeX, Y: winH * 0.38})
	h.tester.Frame()
	if kit.ScrollY(hub.HubScroll) < 300 {
		t.Fatalf("拖拽市场页右侧 Overlay 滚动条应停在中段位置，got Y=%.1f", kit.ScrollY(hub.HubScroll))
	}
	visibleCards := 0
	for i := range entries {
		if r, ok := h.tester.Find(entries[i].Name); ok && r.Y+r.H > 0 && r.Y < winH {
			visibleCards++
		}
	}
	if visibleCards < 6 {
		t.Fatalf("拖拽市场页右侧 Overlay 滚动条后视口内必须可见至少 6 张卡片（零白屏），got=%d at Y=%.1f", visibleCards, kit.ScrollY(hub.HubScroll))
	}
}

func TestNativeScrollSmoothMouseZeroBounceAndHorizontalTrackpadBounce(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.SidebarOpen = false
	h.notifyAll()
	now := time.Now().UnixMilli()

	wideTable := strings.Join([]string{
		"| ColumnAlpha | ColumnBetaLongHeader | ColumnGammaLongHeader | ColumnDeltaLongHeader | ColumnEpsilonLongHeader | ColumnZetaLongHeader | ColumnEtaLongHeader |",
		"| --- | --- | --- | --- | --- | --- | --- |",
		"| Row1AlphaValue | Row1BetaPayloadLongText | Row1GammaPayloadLongText | Row1DeltaPayloadLongText | Row1EpsilonPayloadLongText | Row1ZetaPayloadLongText | Row1EtaPayloadLongText |",
		"| Row2AlphaValue | Row2BetaPayloadLongText | Row2GammaPayloadLongText | Row2DeltaPayloadLongText | Row2EpsilonPayloadLongText | Row2ZetaPayloadLongText | Row2EtaPayloadLongText |",
	}, "\n")
	longPara := strings.Repeat("验证平滑滚轮鼠标竖向与横向均零回弹、触控板横向与竖向保持橡皮筋回弹的占位正文。\n\n", 24)
	sess := seedTestSession(t, h, "双轴滚动鼠标无回弹测试", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "请展示宽表格与长正文"}}, Timestamp: now - 6_000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: wideTable + "\n\n" + longPara}}, StopReason: llm.StopDone, Timestamp: now - 4_000},
	})

	h.app.sessions.OpenSession(sess.ID)
	h.applyUntil("加载宽表格会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 2
	})
	h.settle()

	v := h.app.CurrentView()
	v.ListEl.ScrollTo(0, s.Start)
	h.tester.Frame()
	h.settle()

	cellRect, ok := h.tester.Find("Row1AlphaValue")
	if !ok {
		t.Fatal("未找到宽表格首行单元格 Row1AlphaValue")
	}
	tx, ty := cellRect.X+cellRect.W/2, cellRect.Y+cellRect.H/2
	h.tester.MoveTo(ui.Point{X: tx, Y: ty})
	h.tester.Frame()
	for range 80 {
		h.tester.Advance(16 * time.Millisecond)
	}
	if kit.ScrollMaxY(v.ScrollState) < 200 {
		t.Fatalf("对话流应产生竖向溢出，got MaxY=%.1f", kit.ScrollMaxY(v.ScrollState))
	}

	x0 := max(0, int(cellRect.X)-20)
	y0 := max(0, int(cellRect.Y)-30)
	x1 := min(h.tester.Image().Bounds().Max.X, int(cellRect.X)+620)
	y1 := min(h.tester.Image().Bounds().Max.Y, int(cellRect.Y)+160)
	restPix := cropImageRegion(h.tester.Image(), x0, y0, x1, y1)

	// 1. 平滑滚轮鼠标（Logi Options+ / Mos：Precise=true, Phase=ScrollNoPhase）竖向顶部越界：严格 0px 位移、零回弹。
	for range 4 {
		h.tester.Scroll(ui.Point{X: tx, Y: ty}, 0, -45)
		h.tester.Advance(16 * time.Millisecond)
	}
	afterSmoothMouseV := cropImageRegion(h.tester.Image(), x0, y0, x1, y1)
	if !bytes.Equal(restPix, afterSmoothMouseV) {
		t.Fatal("平滑滚轮鼠标（Precise=true, Phase=ScrollNoPhase）在竖向顶边越界滚绝不可产生任何橡皮筋像素位移")
	}

	// 2. 平滑滚轮鼠标在宽表格左端越界横滚：严格 0px 位移、零回弹。
	for range 4 {
		h.tester.Scroll(ui.Point{X: tx, Y: ty}, -45, 0)
		h.tester.Advance(16 * time.Millisecond)
	}
	afterSmoothMouseH := cropImageRegion(h.tester.Image(), x0, y0, x1, y1)
	if !bytes.Equal(restPix, afterSmoothMouseH) {
		t.Fatal("平滑滚轮鼠标（Precise=true, Phase=ScrollNoPhase）在宽表格左端越界横滚绝不可产生任何橡皮筋像素位移")
	}

	// 3. 真实触控板（Precise=true, Phase=ScrollMoved）在宽表格左端越界横划：真实产生 GPU 横向橡皮筋位移，抬手后干净复位。
	for range 4 {
		h.tester.SendScroll(ui.Point{X: tx, Y: ty}, ui.ScrollEvent{DX: -45, Precise: true, Phase: ui.ScrollMoved})
		h.tester.Advance(16 * time.Millisecond)
	}
	stretchedH := cropImageRegion(h.tester.Image(), x0, y0, x1, y1)
	if bytes.Equal(restPix, stretchedH) {
		t.Fatal("触控板在宽表格左端越界横划应产生真实 GPU 横向橡皮筋位移")
	}
	h.tester.SendScroll(ui.Point{X: tx, Y: ty}, ui.ScrollEvent{Precise: true, Phase: ui.ScrollEnded})
	for range 90 {
		h.tester.Advance(16 * time.Millisecond)
	}
	settledH := cropImageRegion(h.tester.Image(), x0, y0, x1, y1)
	if !bytes.Equal(restPix, settledH) {
		t.Fatal("触控板宽表格横向回弹收敛后像素应与静止基线 100% 字节一致")
	}
}
