// panel_tweak_test.go 覆盖 V22 BuildPanel 与共享旋钮调参栏的全部核心交互：
// 空态与初始加载错态恢复、弹出副窗移交（Popout/WindowID/MountSeq + ReloadNeeded）、过期事件拒收、
// 返回对话流卸载视口不回弹、失焦与隐藏暂停恢复（含副窗聚焦不停帧）、全 6 类调参控件防抖合批、重置与发送修改。
package preview

import (
	"errors"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
)

func TestPreviewPanelEmptyHeaderPopoutHandoffAndErrorRecovery(t *testing.T) {
	mZH := locales.In("zh-Hans")
	bus := newMockEventBus()
	snapID := "snap-panel-1"

	// 1. 初始拉取失败：面板空态展示错误条与重试按钮，修复后点击重试恢复活动预览。
	rpc := newMockPreviewRPC(pluginapi.WebSurfaceStateResponse{Mode: "preview", MountSeq: 5})
	rpc.stateErr = errors.New("preview backend temporary unavailable")
	rpc.syncMountResp = pluginapi.WebSurfaceSyncMountResponse{
		OK:           true,
		MountSeq:     5,
		ResourceID:   snapID,
		ReloadNeeded: true,
	}

	var (
		vpMounts   int
		vpMounted  bool
		mountedSig = ui.NewSignal(true)
	)
	view := pluginsurface.View{
		PluginID:  "plume.preview",
		SlotID:    "preview-panel",
		SurfaceID: "ext:plume.preview:preview-panel",
		SessionID: "sess-pan",
		TabID:     7,
		WindowID:  "popout-win-2",
		Popout:    true,
		MountSeq:  5,
		Call:      rpc.call,
		Subscribe: bus.subscribe,
	}
	deps := Deps{
		BuildViewport: func(resID string) {
			vpMounts++
			vpMounted = true
			ui.OnCleanup(func() { vpMounted = false })
			ui.Text("PANEL_VP_" + resID)
		},
	}

	tt, _ := newThemedTester(540, 620, false, func() {
		ui.Show(mountedSig.Get, func() {
			BuildPanel(view, deps)
		})
	})
	tt.Frame()
	tt.Frame()
	assertCleanReactive(t, tt)

	// 校验副窗移交同步参数完整透传（Popout/WindowID/MountSeq/IsPanel）。
	syncReqs := rpc.syncMountRequests()
	if len(syncReqs) == 0 || !syncReqs[0].Popout || !syncReqs[0].IsPanel || syncReqs[0].WindowID != "popout-win-2" || syncReqs[0].MountSeq != 5 {
		t.Fatalf("副窗移交 sync_mount 参数错误：%+v", syncReqs)
	}
	if !tt.HasText("preview backend temporary unavailable") || !tt.HasText(mZH.CommonRetry()) {
		t.Fatalf("初始加载失败应展示错误与重试按钮：%v", tt.Texts())
	}

	// 恢复后端状态并点击重试：进入活动预览并挂载受控视口。
	rpc.stateErr = nil
	rpc.syncMountResp.ReloadNeeded = false
	rpc.stateResp = pluginapi.WebSurfaceStateResponse{
		Mode: "preview", MountSeq: 5, ActiveID: snapID,
		Artifacts: []pluginapi.PreviewArtifactView{{
			SnapshotID: snapID, SessionID: "sess-pan", Title: "Popout Dashboard", Height: 420, Published: true, InPanel: true,
		}},
	}
	if err := tt.Click(mZH.CommonRetry()); err != nil {
		t.Fatalf("点击重试失败：%v", err)
	}
	tt.Frame()
	if !vpMounted || !tt.HasText("Popout Dashboard") || !tt.HasText("PANEL_VP_"+snapID) {
		t.Fatalf("重试后面板应恢复活动视口：vpMounted=%v texts=%v", vpMounted, tt.Texts())
	}

	// 2. 过期 MountSeq（<5）与其他会话的推送事件必须被严格忽略。
	bus.emit(eventSurfaceUpdated, mustJSON(t, map[string]any{
		"mountSeq":   3,
		"sessionId":  "sess-pan",
		"snapshotId": snapID,
		"reason":     actionReturnFromPanel,
	}))
	bus.emit(eventSurfaceUpdated, mustJSON(t, map[string]any{
		"mountSeq":   5,
		"sessionId":  "sess-other",
		"snapshotId": snapID,
		"reason":     actionReturnFromPanel,
	}))
	tt.Frame()
	if !vpMounted {
		t.Fatal("旧 MountSeq 或其他会话的推送事件绝不得卸载当前面板视口")
	}

	// 3. 点击「返回对话流」发送 return_from_panel（服务端 Refresh=true 回传列表），面板应卸载视口且不回弹。
	rpc.actionResp[actionReturnFromPanel] = pluginapi.WebSurfaceActionResponse{OK: true, Refresh: true, ActiveID: snapID}
	rpc.stateResp.Artifacts[0].InPanel = false
	if err := tt.Click(mZH.PreviewWebReturnToChat()); err != nil {
		t.Fatalf("点击返回对话流失败：%v", err)
	}
	tt.Frame()
	if vpMounted || !tt.HasText(mZH.PreviewWebPanelDesc()) {
		t.Fatalf("返回对话流后应卸载面板视口并回到空态，禁止刷新回弹：vpMounted=%v texts=%v", vpMounted, tt.Texts())
	}
	if vpMounts < 1 {
		t.Fatalf("期望至少完成 1 次面板视口挂载，实际=%d", vpMounts)
	}

	// 4. 卸载面板必须注销订阅，防止内存与回调泄漏。
	mountedSig.Set(false)
	tt.Frame()
	if bus.unsubs != 1 || len(bus.subs) != 0 {
		t.Fatalf("卸载面板后应注销事件订阅：unsubs=%d active=%d", bus.unsubs, len(bus.subs))
	}
	assertCleanReactive(t, tt)
}

func TestPreviewPanelBlurAndHiddenPauseResumeAndFocusedPopout(t *testing.T) {
	mZH := locales.In("zh-Hans")
	snapID := "snap-focus"
	shownSig := ui.NewSignal(true)
	anyFocused := true

	rpc := newMockPreviewRPC(pluginapi.WebSurfaceStateResponse{
		Mode: "preview", MountSeq: 2, ActiveID: snapID,
		Artifacts: []pluginapi.PreviewArtifactView{{
			SnapshotID: snapID, SessionID: "sess-foc", Title: "Focus Panel", Published: true, InPanel: true,
		}},
	})
	posterBmp := makeTestBitmap(t, 120, 90, color.RGBA{R: 120, G: 160, B: 230, A: 255})
	var vpMounted bool

	view := pluginsurface.View{
		PluginID: "plume.preview", SlotID: "preview-panel", SurfaceID: "panel-focus",
		SessionID: "sess-foc", TabID: 3, MountSeq: 2,
		Shown: shownSig,
		Call:  rpc.call,
	}
	deps := Deps{
		BuildViewport: func(resID string) {
			vpMounted = true
			ui.OnCleanup(func() { vpMounted = false })
			ui.Text("FOCUS_VP_" + resID)
		},
		Focused: func() bool { return anyFocused },
		Poster:  func(string) *ui.Bitmap { return posterBmp },
	}

	tt, _ := newThemedTester(520, 560, false, func() {
		BuildPanel(view, deps)
	})
	tt.Frame()
	tt.Frame()
	if !vpMounted {
		t.Fatal("初始聚焦且可见时面板应挂载活视口")
	}

	// 1. 主窗失焦但副窗聚焦（deps.Focused() == true）：不得误停帧。
	tt.SetWindowActive(false)
	tt.Frame()
	if !vpMounted {
		t.Fatal("主窗失焦但 deps.Focused() 返回 true（副窗聚焦）时不得暂停面板视口")
	}

	// 2. 全应用失焦（deps.Focused() == false + WindowActive 变化）：立刻暂停卸载视口并展示失焦暂停文案。
	anyFocused = false
	tt.SetWindowActive(true)
	tt.Frame()
	if vpMounted || !tt.HasText(mZH.PreviewWebPausedBlur()) {
		t.Fatalf("全应用失焦后应卸载视口并展示失焦暂停提示：vpMounted=%v texts=%v", vpMounted, tt.Texts())
	}
	lastSync := rpc.syncMountRequests()[len(rpc.syncMountRequests())-1]
	if lastSync.Focused {
		t.Fatalf("失焦后 sync_mount 应上报 Focused=false：%+v", lastSync)
	}

	// 3. 重新获焦：恢复受控视口挂载。
	anyFocused = true
	tt.SetWindowActive(false)
	tt.Frame()
	if !vpMounted {
		t.Fatal("恢复焦点后面板应重新挂载活视口")
	}

	// 4. 面板切至隐藏态（v.Shown=false）暂停并上报 Visible=false，重新显示后恢复。
	shownSig.Set(false)
	tt.Frame()
	if vpMounted {
		t.Fatal("v.Shown=false 隐藏态必须暂停并卸载面板视口")
	}
	hiddenSync := rpc.syncMountRequests()[len(rpc.syncMountRequests())-1]
	if hiddenSync.Visible {
		t.Fatalf("隐藏态 sync_mount 应上报 Visible=false：%+v", hiddenSync)
	}

	shownSig.Set(true)
	tt.Frame()
	if !vpMounted {
		t.Fatal("v.Shown 恢复 true 后面板应重新挂载活视口")
	}
	resumedSync := rpc.syncMountRequests()[len(rpc.syncMountRequests())-1]
	if !resumedSync.Visible || !resumedSync.Focused {
		t.Fatalf("恢复显态后 sync_mount 应上报 Visible=true, Focused=true：%+v", resumedSync)
	}
	assertCleanReactive(t, tt)
}

func TestPreviewTweakBarDebounceAllControlsResetAndSend(t *testing.T) {
	mZH := locales.In("zh-Hans")
	snapID := "snap-tweak"
	schema := &pluginapi.PreviewTweakSchema{
		Groups: []pluginapi.PreviewTweakGroup{{
			ID: "style", Title: "外观参数",
			Controls: []pluginapi.PreviewTweakControl{
				{Key: "radius", Label: "圆角", Type: "slider", Value: 8.0, Min: 0, Max: 24, Step: 1},
				{Key: "cols", Label: "列数", Type: "number", Value: 2.0, Min: 1, Max: 6, Step: 1},
				{Key: "grid", Label: "显示网格", Type: "toggle", Value: false},
				{Key: "mode", Label: "排版模式", Type: "select", Value: "compact", Options: []pluginapi.PreviewTweakOption{
					{Label: "紧凑", Value: "compact"},
					{Label: "宽松", Value: "relaxed"},
				}},
				{Key: "accent", Label: "主色", Type: "color", Value: "#3366FF"},
				{Key: "caption", Label: "角标文案", Type: "text", Value: "Beta"},
			},
		}},
	}
	art := pluginapi.PreviewArtifactView{
		SnapshotID: snapID, SessionID: "sess-tw", Title: "Tweakable Panel",
		Published: true, InPanel: true, Tweak: schema,
	}
	rpc := newMockPreviewRPC(pluginapi.WebSurfaceStateResponse{
		Mode: "preview", MountSeq: 4, ActiveID: snapID,
		Artifacts: []pluginapi.PreviewArtifactView{art},
		TweakOpen: false,
	})

	view := pluginsurface.View{
		PluginID: "plume.preview", SlotID: "preview-panel", SurfaceID: "panel-tweak",
		SessionID: "sess-tw", TabID: 9, MountSeq: 4,
		Call: rpc.call,
	}
	deps := Deps{
		BuildViewport: func(resID string) { ui.Text("TW_VP_" + resID) },
	}

	tt, darkSig := newThemedTester(580, 720, false, func() {
		BuildPanel(view, deps)
	})
	tt.Frame()
	tt.Frame()

	// 1. 展开旋钮栏并核对全部 6 类控件可见。
	if err := tt.Click(mZH.PreviewWebTweakToggle()); err != nil {
		t.Fatalf("点击参数开关失败：%v", err)
	}
	tt.Frame()
	for _, want := range []string{"外观参数", "圆角", "列数", "显示网格", "排版模式", "紧凑", "宽松", "主色", "角标文案"} {
		if !tt.HasText(want) {
			t.Fatalf("旋钮栏缺少控件文案 %q，实际=%v", want, tt.Texts())
		}
	}

	// 2. 在 80ms 防抖窗口内连续改动开关、选项芯片、数值步进、滑条、文本与颜色，验证合批推送 1 次 web_surface.tweaks（且 Send=false）。
	if err := tt.Click("显示网格"); err != nil {
		t.Fatalf("点击 toggle 开关失败：%v", err)
	}
	tt.Advance(10 * time.Millisecond)
	if err := tt.Click("宽松"); err != nil {
		t.Fatalf("点击 select 芯片失败：%v", err)
	}
	tt.Advance(10 * time.Millisecond)
	if err := tt.Click("列数 +"); err != nil {
		t.Fatalf("点击 number 步进按钮失败：%v", err)
	}
	tt.Advance(10 * time.Millisecond)
	slLbl, ok := tt.Find("圆角")
	if !ok {
		t.Fatal("未找到滑条标签")
	}
	// 滑条紧邻左侧 112px 标签 + 8px 间距，点击轨道右侧 75% 处触发值变更。
	tt.ClickAt(ui.Point{X: slLbl.X + slLbl.W + 8 + 110, Y: slLbl.Y + slLbl.H/2})
	tt.Advance(10 * time.Millisecond)

	txtLbl, ok := tt.Find("角标文案")
	if !ok {
		t.Fatal("未找到文本标签")
	}
	tt.ClickAt(ui.Point{X: txtLbl.X + txtLbl.W + 36, Y: txtLbl.Y + txtLbl.H/2})
	tt.Type("Pro")
	tt.Advance(10 * time.Millisecond)

	colLbl, ok := tt.Find("主色")
	if !ok {
		t.Fatal("未找到颜色标签")
	}
	tt.ClickAt(ui.Point{X: colLbl.X + colLbl.W + 56, Y: colLbl.Y + colLbl.H/2})
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("#22AA66")
	tt.Frame()

	// 防抖期尚未到期，不得提前发出 tweaks RPC。
	if n := len(rpc.tweaksRequests()); n != 0 {
		t.Fatalf("80ms 防抖期内不应提前发出 web_surface.tweaks，实际已发 %d 次", n)
	}
	tt.Advance(100 * time.Millisecond)
	tt.Frame()

	twReqs := rpc.tweaksRequests()
	if len(twReqs) != 1 {
		t.Fatalf("连续 6 类参数改动应防抖合批为 1 次 tweaks RPC，实际=%d", len(twReqs))
	}
	batch := twReqs[0]
	if batch.Send || batch.Reset || batch.ResourceID != snapID || batch.MountSeq != 4 {
		t.Fatalf("防抖推送载荷异常：%+v", batch)
	}
	if batch.Values["grid"] != true || batch.Values["mode"] != "relaxed" || batch.Values["cols"] != 3.0 {
		t.Fatalf("开关/选项/数值防抖合批值不完整：%+v", batch.Values)
	}
	if rad, ok := batch.Values["radius"].(float64); !ok || rad <= 8.0 {
		t.Fatalf("滑条值未在防抖批次中更新：%+v", batch.Values)
	}
	if capVal, _ := batch.Values["caption"].(string); !strings.Contains(capVal, "Pro") {
		t.Fatalf("文本调参改动未进入防抖批次：%+v", batch.Values)
	}
	if colVal, _ := batch.Values["accent"].(string); colVal != "#22AA66" {
		t.Fatalf("颜色调参改动未进入防抖批次：%+v", batch.Values)
	}

	// 3. 点击「重置」发送 Reset=true 并恢复控件默认值。
	if err := tt.Click(mZH.PreviewWebTweakReset()); err != nil {
		t.Fatalf("点击重置按钮失败：%v", err)
	}
	tt.Frame()
	twReqs = rpc.tweaksRequests()
	if len(twReqs) != 2 || !twReqs[1].Reset || twReqs[1].Send {
		t.Fatalf("重置应发送 Reset=true, Send=false：%+v", twReqs)
	}

	// 4. 再次修改后不等待防抖到期立刻点「发送修改」：先失败保留脏态并报错，修复后再发成功清空脏态。
	if err := tt.Click("宽松"); err != nil {
		t.Fatalf("再次选择芯片失败：%v", err)
	}
	tt.Frame()
	rpc.tweaksErr = errors.New("session is read-only")
	if err := tt.Click(mZH.PreviewWebTweakSend()); err != nil {
		t.Fatalf("点击发送修改失败：%v", err)
	}
	tt.Frame()
	if !tt.HasText("session is read-only") {
		t.Fatalf("发送失败应显示错误横幅：%v", tt.Texts())
	}

	// 修复后重发成功（保留未丢失的 dirty 参数值并立刻合并发送）。
	rpc.tweaksErr = nil
	if err := tt.Click(mZH.PreviewWebTweakSend()); err != nil {
		t.Fatalf("二次点击发送修改失败：%v", err)
	}
	tt.Frame()
	twReqs = rpc.tweaksRequests()
	lastSend := twReqs[len(twReqs)-1]
	if !lastSend.Send || lastSend.Reset || lastSend.Values["mode"] != "relaxed" {
		t.Fatalf("发送修改应携带完整变更且 Send=true：%+v", lastSend)
	}
	if tt.HasText("session is read-only") {
		t.Fatalf("发送成功后应清空旧错误提示：%v", tt.Texts())
	}

	// 5. 亮暗主题与中英文热切换零重建审计。
	darkSig.Set(true)
	tt.SetDark(true)
	tt.SetLocale("en")
	tt.Frame()
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), " "), locales.In("en").PreviewWebTweakSend()) {
		t.Fatalf("切英文后发送修改按钮文案应实时切换：%v", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestPreviewStage35AvailabilityAutoActivateReadOnlyAndPopoutFlush(t *testing.T) {
	mZH := locales.In("zh-Hans")
	snapID := "snap-s35"
	schema := &pluginapi.PreviewTweakSchema{
		Groups: []pluginapi.PreviewTweakGroup{{
			ID: "g1", Title: "参数",
			Controls: []pluginapi.PreviewTweakControl{
				{Key: "grid", Label: "显示网格", Type: "toggle", Value: false},
			},
		}},
	}
	art := pluginapi.PreviewArtifactView{
		SnapshotID: snapID, SessionID: "sess-s35", Title: "Stage 3.5 Panel",
		Published: true, InPanel: true, Tweak: schema,
	}

	// 1. WebViewAvailable()==false 时即使 BuildViewport 非空也应降级展示不可用提示。
	rpc1 := newMockPreviewRPC(pluginapi.WebSurfaceStateResponse{
		Mode: "preview", MountSeq: 1, ActiveID: snapID, Artifacts: []pluginapi.PreviewArtifactView{art},
	})
	tt1, _ := newThemedTester(520, 480, false, func() {
		BuildPanel(pluginsurface.View{
			PluginID: "plume.preview", SlotID: "preview-panel", SurfaceID: "p-unavail",
			SessionID: "sess-s35", MountSeq: 1, Call: rpc1.call,
		}, Deps{
			BuildViewport:    func(resID string) { ui.Text("SHOULD_NOT_MOUNT_" + resID) },
			WebViewAvailable: func() bool { return false },
		})
	})
	tt1.Frame()
	tt1.Frame()
	if tt1.HasText("SHOULD_NOT_MOUNT_"+snapID) || !tt1.HasText(mZH.PreviewWebUnavailable()) {
		t.Fatalf("WebView 不可用时应渲染不可用占位，texts=%v", tt1.Texts())
	}

	// 2. 面板可见且无活句柄时自动触发 move_to_panel；只读会话下禁用发送按钮；卸载前 flush 80ms 待发修改；Popout 重挂恢复脏态。
	rpc2 := newMockPreviewRPC(pluginapi.WebSurfaceStateResponse{
		Mode: "preview", MountSeq: 2, ActiveID: snapID, Artifacts: []pluginapi.PreviewArtifactView{art},
		TweakOpen: true, ReadOnly: true,
	})
	mountedSig := ui.NewSignal(true)
	live := false
	tt2, _ := newThemedTester(520, 620, false, func() {
		ui.Show(mountedSig.Get, func() {
			BuildPanel(pluginsurface.View{
				PluginID: "plume.preview", SlotID: "preview-panel", SurfaceID: "p-popout",
				SessionID: "sess-s35", MountSeq: 2, Call: rpc2.call,
			}, Deps{
				BuildViewport:    func(resID string) { ui.Text("LIVE_" + resID) },
				WebViewAvailable: func() bool { return true },
				HasLiveHandle:    func(string) bool { return live },
			})
		})
	})
	tt2.Frame()
	tt2.Frame()
	acts := rpc2.actionRequests()
	hasAutoMove := false
	for _, a := range acts {
		if a.ActionID == actionMoveToPanel && a.ResourceID == snapID && a.GestureToken == "" {
			hasAutoMove = true
		}
	}
	if !hasAutoMove {
		t.Fatalf("无活句柄可见面板应自动触发 move_to_panel，实际动作=%+v", acts)
	}

	// 改动开关后在 80ms 内点击只读发送应被禁用，且卸载前自动 flush 未发出防抖参数。
	if err := tt2.Click("显示网格"); err != nil {
		t.Fatalf("点击显示网格失败：%v", err)
	}
	tt2.Frame()
	_ = tt2.Click(mZH.PreviewWebTweakSend())
	tt2.Frame()
	for _, tw := range rpc2.tweaksRequests() {
		if tw.Send {
			t.Fatalf("只读会话下禁止发出 Send=true 调参请求：%+v", tw)
		}
	}
	mountedSig.Set(false)
	tt2.Frame()
	twReqs := rpc2.tweaksRequests()
	if len(twReqs) == 0 || twReqs[len(twReqs)-1].Values["grid"] != true || twReqs[len(twReqs)-1].Send {
		t.Fatalf("Popout 卸载前应立即 flush 80ms 内待发参数：%+v", twReqs)
	}

	// 新 Popout 挂载从 state 恢复 TweakDirty=true，非只读态下发送按钮立即可点。
	rpc3 := newMockPreviewRPC(pluginapi.WebSurfaceStateResponse{
		Mode: "preview", MountSeq: 3, ActiveID: snapID, Artifacts: []pluginapi.PreviewArtifactView{art},
		TweakOpen: true, TweakDirty: true, ReadOnly: false,
	})
	tt3, _ := newThemedTester(520, 620, false, func() {
		BuildPanel(pluginsurface.View{
			PluginID: "plume.preview", SlotID: "preview-panel", SurfaceID: "p-popout-2",
			SessionID: "sess-s35", MountSeq: 3, Popout: true, Call: rpc3.call,
		}, Deps{
			BuildViewport:    func(resID string) { ui.Text("LIVE_" + resID) },
			WebViewAvailable: func() bool { return true },
			HasLiveHandle:    func(string) bool { return true },
		})
	})
	tt3.Frame()
	tt3.Frame()
	if err := tt3.Click(mZH.PreviewWebTweakSend()); err != nil {
		t.Fatalf("Popout 重挂恢复 TweakDirty 后点击发送修改失败：%v", err)
	}
	tt3.Frame()
	tw3 := rpc3.tweaksRequests()
	if len(tw3) == 0 || !tw3[len(tw3)-1].Send {
		t.Fatalf("Popout 重挂恢复脏态后应允许发送修改：%+v", tw3)
	}
	assertCleanReactive(t, tt3)
}
