// nativeslots_test.go 验证 PR-4 声明式侧栏底槽与居中原生模态窗的零进程启动、120ms 悬停防抖与早退取消、
// 200ms 跨隙保活、冷启动直开与 5s 超时反馈、两层 Esc/子弹窗隔离及插件停用即时释放。
package nativeslots

import (
	"fmt"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type mountCall struct {
	PluginID   string
	Generation string
	SlotID     string
	SurfaceID  string
	Kind       pluginapi.UISlotKind
}

type unmountCall struct {
	PluginID  string
	SurfaceID string
	Reason    string
}

type testHarness struct {
	ctrl            *Controller
	surfaces        *pluginsurface.State
	tester          *ui.Tester
	mounts          []mountCall
	unmounts        []unmountCall
	actions         []uischema.ActionEvent
	prepareOpenCnt  int
	closePopCnt     int
	popoverBlocked  bool
	generationAlive bool
	footerItems     []FooterSlotItem
	modalItems      []ModalSlotItem
	overlayVer      *ui.Signal[uint64]
	catalogVer      *ui.Signal[uint64]
}

func newTestHarness(t *testing.T, footerItems []FooterSlotItem, modalItems []ModalSlotItem) *testHarness {
	t.Helper()
	h := &testHarness{
		generationAlive: true,
		footerItems:     footerItems,
		modalItems:      modalItems,
		overlayVer:      ui.NewSignal(uint64(0)),
		catalogVer:      ui.NewSignal(uint64(0)),
	}
	h.surfaces = pluginsurface.NewState(func(_, _, _, _ string, ev uischema.ActionEvent) error {
		h.actions = append(h.actions, ev)
		return nil
	})
	h.surfaces.SetGestureIssuer(func(_, _, _, actID, _ string) (string, error) {
		return "tok_" + actID, nil
	})
	h.ctrl = New(Host{
		Surfaces:       h.surfaces,
		CatalogVersion: h.catalogVer.Get,
		FooterSlots:    func() []FooterSlotItem { return h.footerItems },
		ModalSlots:     func() []ModalSlotItem { return h.modalItems },
		MountSlot: func(pluginID, generation, slotID, surfaceID string, kind pluginapi.UISlotKind) {
			h.mounts = append(h.mounts, mountCall{
				PluginID: pluginID, Generation: generation, SlotID: slotID, SurfaceID: surfaceID, Kind: kind,
			})
		},
		UnmountSlot: func(pluginID, surfaceID, reason string) {
			h.unmounts = append(h.unmounts, unmountCall{
				PluginID: pluginID, SurfaceID: surfaceID, Reason: reason,
			})
		},
		IsGenerationAlive: func(_, _ string) bool { return h.generationAlive },
		IsPopoverBlocked:  func() bool { return h.popoverBlocked },
		WatchOverlayVersion: func() uint64 {
			return h.overlayVer.Get()
		},
		CloseTransientPopovers: func() { h.closePopCnt++ },
		PrepareOpenModal:       func() { h.prepareOpenCnt++ },
		ReduceMotion:           func() bool { return true },
		OnStateChanged:         func() {},
	})

	pal := theme.Compute(false, s.Color{}, 50)
	pal.Reduced = true
	palSig := ui.NewSignal(pal)

	h.tester = ui.NewTesterWith(func() {
		theme.Bind(palSig)
		ui.Row().Key("ns-test-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() {
			ui.Column().Key("ns-test-sidebar").Style(
				s.Width(220), s.NoShrink(true), s.Height(s.Fill),
				s.Justify(s.End), s.Padding(12),
			).Children(func() {
				ui.Row().Key("ns-test-footer").Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.End)).Children(func() {
					h.ctrl.BuildFooterButtons("main-")
				})
			})
			ui.Column().Key("ns-test-stage").Style(s.Grow(1), s.Height(s.Fill)).Children(func() {
				ui.Text("主对话舞台").Style(s.FontSize(14))
			})
		})
		h.ctrl.BuildFooterPopover()
		h.ctrl.BuildModalOverlay()
	}, 900, 640, ui.TesterOptions{
		Preferences:  ui.Preferences{ReduceMotion: true},
		ReduceMotion: true,
	})
	h.tester.SetLocale("zh-Hans")
	h.tester.Frame()
	return h
}

func makeFooterSurface(pluginID, gen, slotID string, rev uint64) pluginsurface.Surface {
	return pluginsurface.Surface{
		Owner:      pluginID,
		OwnerName:  "换肤工坊",
		Generation: gen,
		SurfaceID:  SurfaceKey(pluginID, slotID),
		SlotID:     slotID,
		Revision:   rev,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotSidebarFooter,
			ID:            "footer_doc",
			Title:         "换肤工坊",
			Icon:          "palette",
			Footer: &uischema.FooterSpec{
				Icon:                        "palette",
				PopoverTitle:                "换肤工坊",
				PopoverWidth:                332,
				PopoverMaxHeight:            420,
				HeaderActionLabel:           "更多",
				HeaderActionID:              "open_studio",
				HeaderActionRequiresGesture: true,
			},
			Nodes: []uischema.Node{
				{
					Kind:           uischema.NodeSelect,
					ID:             "mode",
					Presentation:   "segmented",
					Value:          "",
					SubmitOnChange: true,
					Options: []uischema.Option{
						{ID: "system", Label: "跟随系统"},
						{ID: "light", Label: "浅色"},
						{ID: "dark", Label: "深色"},
					},
				},
				{
					Kind: uischema.NodeCardGrid,
					CardGrid: &uischema.CardGridSpec{
						Layout:       "compact",
						MinCardWidth: 140,
						Gap:          6,
						Items: []uischema.CardGridItem{
							{
								ID:              "clawd_dark",
								Title:           "Clawd 深色",
								Selected:        true,
								ActionID:        "pick_clawd_dark",
								RequiresGesture: true,
								Preview: &uischema.SwatchPreview{
									Bg: "#121316", Sidebar: "#181a1f", Accent: "#d97757",
								},
							},
						},
					},
				},
			},
		},
	}
}

func makeModalSurface(pluginID, gen, slotID string, rev uint64, sub *uischema.SubDialogSpec) pluginsurface.Surface {
	return pluginsurface.Surface{
		Owner:      pluginID,
		OwnerName:  "换肤工坊",
		Generation: gen,
		SurfaceID:  SurfaceKey(pluginID, slotID),
		SlotID:     slotID,
		Revision:   rev,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotModal,
			ID:            "studio_modal",
			Title:         "换肤工坊",
			Icon:          "palette",
			Modal: &uischema.ModalSpec{
				MaxWidth:        660,
				MaxHeight:       760,
				BackdropStyle:   "translucent",
				DismissActionID: "close_studio",
			},
			SubDialog: sub,
			Nodes: []uischema.Node{
				{
					Kind: uischema.NodeText,
					Text: "主题与背景工坊主体",
				},
			},
		},
	}
}

func TestFooterSlotZeroLaunchOnStartupAndOrderCap(t *testing.T) {
	items := make([]FooterSlotItem, 5)
	for i := range items {
		items[i] = FooterSlotItem{
			PluginID:    fmt.Sprintf("com.example.p%d", i+1),
			DisplayName: fmt.Sprintf("插件%d", i+1),
			Generation:  "g1",
			SlotID:      "footer",
			Title:       fmt.Sprintf("底槽入口%d", i+1),
			Icon:        "palette",
			Order:       i + 1,
		}
	}
	h := newTestHarness(t, items, nil)

	if len(h.mounts) != 0 {
		t.Fatalf("启动渲染底槽按钮不应拉起任何插件进程，got mounts=%d", len(h.mounts))
	}
	for i := 1; i <= MaxFooterItems; i++ {
		if _, ok := h.tester.Find(fmt.Sprintf("底槽入口%d", i)); !ok {
			t.Fatalf("前 %d 个静态底槽按钮应正常渲染，缺失 底槽入口%d", MaxFooterItems, i)
		}
	}
	if _, ok := h.tester.Find("底槽入口5"); ok {
		t.Fatalf("超过上限 %d 的第 5 个底槽入口不应渲染", MaxFooterItems)
	}
}

func TestFooterSlotHover120msWarmupEarlyLeaveAndCrossGapGrace(t *testing.T) {
	const (
		pid    = "com.plumeai.skin-studio"
		gen    = "g1"
		slotID = "footer"
	)
	h := newTestHarness(t, []FooterSlotItem{{
		PluginID: pid, DisplayName: "换肤工坊", Generation: gen,
		SlotID: slotID, Title: "换肤工坊", Icon: "palette", ModalSlotID: "studio",
	}}, []ModalSlotItem{{
		PluginID: pid, DisplayName: "换肤工坊", Generation: gen,
		SlotID: "studio", Title: "换肤工坊", Icon: "palette",
	}})

	btnRect, ok := h.tester.Find("换肤工坊")
	if !ok {
		t.Fatal("未找到静态底槽按钮「换肤工坊」")
	}
	btnPt := ui.Point{X: btnRect.X + btnRect.W/2, Y: btnRect.Y + btnRect.H/2}
	awayPt := ui.Point{X: 700, Y: 100}

	// 1. 悬停第 0ms 并行预热（MountSlot 立即触发），未满 120ms 不弹出。
	h.tester.MoveTo(btnPt)
	if len(h.mounts) != 1 || h.mounts[0].Kind != pluginapi.UISlotSidebarFooter {
		t.Fatalf("悬停 t=0ms 应立即预热 sidebar_footer_item，got=%+v", h.mounts)
	}
	if h.ctrl.HasPopoverOpen() {
		t.Fatal("刚移入 0ms 不应立即弹出浮层")
	}

	// 2. 在 100ms 前移出按钮：取消计时器；晚到文档（140ms 后到达）绝不回弹。
	h.tester.Advance(50 * time.Millisecond)
	h.tester.MoveTo(awayPt)
	h.tester.Advance(100 * time.Millisecond)
	h.surfaces.SetSurfaces([]pluginsurface.Surface{makeFooterSurface(pid, gen, slotID, 1)})
	h.tester.Advance(80 * time.Millisecond)
	if h.ctrl.HasPopoverOpen() {
		t.Fatal("早于 120ms 移出按钮后，晚到首帧文档绝不应回弹浮层")
	}

	// 3. 重新悬停满 120ms：应弹出浮层，展示双色卡与三态分段器。
	h.tester.MoveTo(btnPt)
	h.tester.Advance(60 * time.Millisecond)
	if h.ctrl.HasPopoverOpen() {
		t.Fatal("悬停未满 120ms 时不应弹出浮层")
	}
	h.tester.Advance(80 * time.Millisecond)
	if !h.ctrl.HasPopoverOpen() {
		t.Fatal("悬停满 120ms 且首帧已就绪后应自动弹出快捷浮层")
	}
	for _, want := range []string{"跟随系统", "浅色", "深色", "Clawd 深色", "更多"} {
		if _, found := h.tester.Find(want); !found {
			t.Fatalf("底槽快捷浮层缺少文案 %q", want)
		}
	}

	// 4. 跨隙保活：离开按钮后在 200ms 内移入浮层卡片，浮层应保持打开。
	cardRect, ok := h.tester.Find("Clawd 深色")
	if !ok {
		t.Fatal("未定位到浮层内皮肤卡")
	}
	cardPt := ui.Point{X: cardRect.X + cardRect.W/2, Y: cardRect.Y + cardRect.H/2}
	h.tester.MoveTo(awayPt)
	h.tester.Advance(80 * time.Millisecond)
	if !h.ctrl.HasPopoverOpen() {
		t.Fatal("离开按钮后 200ms 跨隙宽限期内浮层不应提前关闭")
	}
	h.tester.MoveTo(cardPt)
	h.tester.Advance(260 * time.Millisecond)
	if !h.ctrl.HasPopoverOpen() {
		t.Fatal("指针移入浮层卡片后应持续保持打开")
	}

	// 5. 离开浮层卡片超过 200ms 后关闭，并在 2s 宽限后触发 UnmountSlot。
	h.tester.MoveTo(awayPt)
	h.tester.Advance(260 * time.Millisecond)
	if h.ctrl.HasPopoverOpen() {
		t.Fatal("离开浮层卡片超过 200ms 后应自动关闭")
	}
	h.tester.Advance(FooterUnmountGraceDelay + 100*time.Millisecond)
	if len(h.unmounts) == 0 {
		t.Fatal("浮层关闭超过卸载缓冲后应通知底层 UnmountSlot")
	}
}

func TestFooterSlotColdStartClickAndModalTimeout(t *testing.T) {
	const (
		pid = "com.plumeai.skin-studio"
		gen = "g1"
	)
	h := newTestHarness(t, []FooterSlotItem{{
		PluginID: pid, DisplayName: "换肤工坊", Generation: gen,
		SlotID: "footer", Title: "换肤工坊", Icon: "palette", ModalSlotID: "studio",
	}}, []ModalSlotItem{{
		PluginID: pid, DisplayName: "换肤工坊", Generation: gen,
		SlotID: "studio", Title: "换肤工坊", Icon: "palette",
	}})

	btnRect, ok := h.tester.Find("换肤工坊")
	if !ok {
		t.Fatal("未找到底槽图标按钮")
	}
	// 冷启动直击：悬停浮层从未发布文档，点击按钮仍须直接拉起 modal 槽位。
	if err := h.tester.Click("换肤工坊"); err != nil {
		t.Fatalf("点击底槽图标按钮失败: %v", err)
	}
	_ = btnRect
	if !h.ctrl.HasModalOpen() {
		t.Fatal("冷启动直击底槽按钮应立即打开关联模态窗")
	}
	if h.ctrl.HasPopoverOpen() {
		t.Fatal("点击直开模态窗时不应残留悬停浮层")
	}
	if h.prepareOpenCnt != 1 {
		t.Fatalf("打开模态窗应调用 PrepareOpenModal 清理冲突弹层，got=%d", h.prepareOpenCnt)
	}
	foundModalMount := false
	for _, mc := range h.mounts {
		if mc.Kind == pluginapi.UISlotModal && mc.SlotID == "studio" {
			foundModalMount = true
		}
	}
	if !foundModalMount {
		t.Fatalf("应触发 UISlotModal 挂载请求，got mounts=%+v", h.mounts)
	}
	if _, ok := h.tester.Find("加载中…"); !ok {
		t.Fatal("模态窗首帧文档未抵达前应展示加载中骨架反馈")
	}

	// 等待 5s 仍无首帧：进入超时态并显示「重试」按钮。
	h.tester.Advance(ModalSkeletonTimeout + 100*time.Millisecond)
	if _, ok := h.tester.Find("重试"); !ok {
		t.Fatal("超过 5s 未收到首帧文档时应显示超时重试按钮")
	}

	// 首帧抵达后无缝切入真实模态正文。
	h.surfaces.SetSurfaces([]pluginsurface.Surface{makeModalSurface(pid, gen, "studio", 1, nil)})
	h.tester.Frame()
	if _, ok := h.tester.Find("主题与背景工坊主体"); !ok {
		t.Fatal("模态首帧抵达后应立即渲染真实模态正文")
	}
}

func TestModalTranslucentBackdropSubDialogEscapeAndPluginDisable(t *testing.T) {
	const (
		pid = "com.plumeai.skin-studio"
		gen = "g1"
	)
	h := newTestHarness(t, nil, []ModalSlotItem{{
		PluginID: pid, DisplayName: "换肤工坊", Generation: gen,
		SlotID: "studio", Title: "换肤工坊", Icon: "palette",
	}})

	sub := &uischema.SubDialogSpec{
		ID:              "save_skin",
		Title:           "保存当前外观",
		ConfirmLabel:    "保存",
		CancelLabel:     "取消",
		SubmitActionID:  "confirm_save",
		DismissActionID: "cancel_save",
		Nodes: []uischema.Node{
			{
				Kind:        uischema.NodeInput,
				ID:          "skin_name",
				Label:       "皮肤名称",
				Required:    true,
				Placeholder: "输入名称",
			},
		},
	}
	modalSurf := makeModalSurface(pid, gen, "studio", 1, sub)
	h.surfaces.SetSurfaces([]pluginsurface.Surface{modalSurf})

	if !h.ctrl.OpenModal(pid, "studio") {
		t.Fatal("OpenModal 应成功打开已声明的模态窗")
	}
	h.tester.Frame()

	if _, ok := h.tester.Find("保存当前外观"); !ok {
		t.Fatal("内嵌子弹窗应渲染在主模态窗之上")
	}
	if !h.ctrl.IsSurfaceAlive(pid, gen, modalSurf.SurfaceID) {
		t.Fatal("打开中的模态窗表面应被识别为存活")
	}
	// 在子弹窗输入框写入草稿，后续验证插件停用关闭时草稿被彻底清空。
	if err := h.tester.Click("皮肤名称"); err != nil {
		t.Fatalf("聚焦子弹窗输入框失败: %v", err)
	}
	h.tester.Type("我的草稿主题")
	h.tester.Frame()

	// 1. 按 Esc：仅关闭上层子弹窗并触发取消动作，主模态窗保持打开。
	h.tester.Key(0, ui.KeyEscape)
	if !h.ctrl.HasModalOpen() {
		t.Fatal("子弹窗打开时按 Esc 只应关闭子弹窗，主模态窗必须保持打开")
	}
	if _, ok := h.tester.Find("保存当前外观"); ok {
		t.Fatal("按 Esc 后子弹窗应立即收起")
	}
	foundCancel := false
	for _, ev := range h.actions {
		if ev.ActionID == "cancel_save" {
			foundCancel = true
		}
	}
	if !foundCancel {
		t.Fatalf("关闭子弹窗应经独立取消通道派发 cancel_save，got=%+v", h.actions)
	}

	// 2. 重新打开新 ID 子弹窗，验证按下主遮罩不会穿透关闭主模态窗。
	sub2 := &uischema.SubDialogSpec{
		ID:              "import_skin",
		Title:           "导入皮肤",
		DismissActionID: "cancel_import",
		Nodes:           []uischema.Node{{Kind: uischema.NodeText, Text: "导入说明"}},
	}
	h.surfaces.SetSurfaces([]pluginsurface.Surface{makeModalSurface(pid, gen, "studio", 2, sub2)})
	h.tester.Frame()
	if _, ok := h.tester.Find("导入皮肤"); !ok {
		t.Fatal("新 ID 子弹窗应重新展示")
	}
	// 点击左上角空白遮罩位置，只应关闭子弹窗并置位防穿透，不关闭主模态窗。
	h.tester.ClickAt(ui.Point{X: 12, Y: 12})
	if !h.ctrl.HasModalOpen() {
		t.Fatal("点击子弹窗遮罩不应穿透关闭下层主模态窗")
	}

	// 3. 插件停用：立即撤下主模态窗、清空残留草稿并下发 plugin_disabled 卸载通知。
	h.ctrl.OnPluginDisabled(pid)
	h.tester.Frame()
	if h.ctrl.HasModalOpen() {
		t.Fatal("插件停用后应立即释放主模态窗，禁止残留暗幕锁死界面")
	}
	if h.ctrl.IsSurfaceAlive(pid, gen, modalSurf.SurfaceID) {
		t.Fatal("模态窗释放后 IsSurfaceAlive 应返回 false")
	}
	foundDisabledUnmount := false
	for _, u := range h.unmounts {
		if u.PluginID == pid && u.Reason == "plugin_disabled" {
			foundDisabledUnmount = true
		}
	}
	if !foundDisabledUnmount {
		t.Fatalf("插件停用应触发 reason=plugin_disabled 卸载通知，got=%+v", h.unmounts)
	}
	// 重新打开同代际同 ID 子弹窗时，之前输入的草稿必须已彻底清空（空提交应被必填校验拦截，不会带着旧草稿触发 confirm_save）。
	h.surfaces.SetSurfaces([]pluginsurface.Surface{makeModalSurface(pid, gen, "studio", 3, sub)})
	if !h.ctrl.OpenModal(pid, "studio") {
		t.Fatal("重新打开模态窗失败")
	}
	h.tester.Frame()
	beforeActs := len(h.actions)
	if err := h.tester.Click("保存"); err != nil {
		t.Fatalf("点击重开后的保存按钮失败: %v", err)
	}
	h.tester.Frame()
	if len(h.actions) != beforeActs {
		t.Fatalf("插件停用清理草稿后重开同 ID 子弹窗不应残留旧草稿并提交 confirm_save，got=%+v", h.actions[beforeActs:])
	}
}

func TestFooterSlotWarmupBreakdown(t *testing.T) {
	const (
		pid    = "com.plumeai.skin-studio"
		gen    = "g1"
		slotID = "footer"
	)
	h := newTestHarness(t, []FooterSlotItem{{
		PluginID: pid, DisplayName: "换肤工坊", Generation: gen,
		SlotID: slotID, Title: "换肤工坊", Icon: "palette",
	}}, nil)

	btnRect, ok := h.tester.Find("换肤工坊")
	if !ok {
		t.Fatal("未找到底槽图标按钮")
	}
	t0 := time.Now()
	h.tester.MoveTo(ui.Point{X: btnRect.X + btnRect.W/2, Y: btnRect.Y + btnRect.H/2})
	mountElapsed := time.Since(t0)
	if len(h.mounts) != 1 {
		t.Fatalf("预期立即触发 1 次并行预热挂载，got=%d", len(h.mounts))
	}

	// 模拟冷启动慢于 120ms：满 120ms 时进入等待首帧态，随后首帧一到立即弹出。
	h.tester.Advance(FooterHoverOpenDelay + 20*time.Millisecond)
	if h.ctrl.HasPopoverOpen() {
		t.Fatal("首帧未到达前不应弹出空白浮层")
	}
	tDoc := time.Now()
	h.surfaces.SetSurfaces([]pluginsurface.Surface{makeFooterSurface(pid, gen, slotID, 1)})
	h.tester.Frame()
	renderElapsed := time.Since(tDoc)
	if !h.ctrl.HasPopoverOpen() {
		t.Fatal("仍在悬停且等待首帧期间，文档抵达后应立即弹出浮层")
	}
	t.Logf("footer warmup breakdown: mount_dispatch=%v first_doc_to_open=%v", mountElapsed, renderElapsed)
}
