// surface_skeleton_test.go 验证隔离视图的设置页融底底色、滚轮透传策略（ScrollToContainer）、
// 首帧就绪门控（surface.ready / 世代隔离）以及原生统一骨架屏覆盖层的无头渲染纯净性。
package pluginui

import (
	"context"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/ui/tokens/theme"
)

func TestSlotScrollToContainerAndSettingsCanvasBackground(t *testing.T) {
	mgr, _, created := newTestHarness(t)
	lightPal := theme.Compute(false, s.Color{}, 0.5)
	theme.With(lightPal, func() {
		mgr.SyncTheme()
	})

	cases := []struct {
		sid            string
		slot           uischema.SlotKind
		wantScrollPass bool
		wantBg         string
	}{
		{"surf-settings", uischema.SlotSettings, true, "#fafbfc"},
		{"surf-tool-card", uischema.SlotToolCard, true, strings.ToLower(theme.ColorToHex(lightPal.Shell))},
		{"surf-req-card", uischema.SlotRequestCard, true, strings.ToLower(theme.ColorToHex(lightPal.Shell))},
		{"surf-code-card", uischema.SlotCodeBlock, true, strings.ToLower(theme.ColorToHex(lightPal.Shell))},
		{"surf-conv-card", uischema.SlotConversationCard, true, strings.ToLower(theme.ColorToHex(lightPal.Shell))},
		{"surf-delivery", uischema.SlotAgentDelivery, true, strings.ToLower(theme.ColorToHex(lightPal.Shell))},
		{"surf-page", uischema.SlotPage, false, strings.ToLower(theme.ColorToHex(lightPal.Shell))},
		{"surf-panel", uischema.SlotPanel, false, strings.ToLower(theme.ColorToHex(lightPal.Shell))},
		{"surf-doc", uischema.SlotDocumentViewer, false, strings.ToLower(theme.ColorToHex(lightPal.Shell))},
	}

	for _, tc := range cases {
		before := len(*created)
		_, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
			PluginID: "plume.usage", SurfaceID: tc.sid, Slot: tc.slot, Entry: "ui/index.html",
		})
		if err != nil {
			t.Fatalf("mount %s (%s) failed: %v", tc.sid, tc.slot, err)
		}
		if len(*created) != before+1 {
			t.Fatalf("expected new webview for %s", tc.sid)
		}
		fw := (*created)[len(*created)-1]
		if fw.opts.ScrollToContainer != tc.wantScrollPass {
			t.Fatalf("slot %s ScrollToContainer = %v, want %v", tc.slot, fw.opts.ScrollToContainer, tc.wantScrollPass)
		}
		if fw.opts.BackgroundColor != tc.wantBg {
			t.Fatalf("slot %s BackgroundColor = %q, want %q", tc.slot, fw.opts.BackgroundColor, tc.wantBg)
		}
	}
}

func TestSurfaceReadyBridgeLifecycleAndGenerationFence(t *testing.T) {
	mgr, _, _ := newTestHarness(t)
	inst, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "plume.usage", SurfaceID: "ext:plume.usage:usage",
		Slot: uischema.SlotSettings, Entry: "ui/index.html",
	})
	if err != nil {
		t.Fatalf("mount usage surface: %v", err)
	}
	if mgr.IsSurfaceReady("ext:plume.usage:usage") {
		t.Fatal("新挂载表面未上报 surface.ready 前必须保持未就绪，以便显示原生统一骨架屏")
	}

	// 错误的 mountSeq 围栏不得误标新实例为就绪。
	mgr.markSurfaceReadyForSeq("ext:plume.usage:usage", inst.mountSeq+99)
	if mgr.IsSurfaceReady("ext:plume.usage:usage") {
		t.Fatal("不匹配的 mountSeq 不应将当前实例标记为就绪")
	}

	verBefore := mgr.UIVersion()
	res, err := mgr.HandleBridgeCall(context.Background(), "plume.usage", "ext:plume.usage:usage", inst.Page(), BridgeRequest{
		Kind: "surface.ready",
	})
	if err != nil {
		t.Fatalf("surface.ready bridge call failed: %v", err)
	}
	if !strings.Contains(string(res), `"ok":true`) {
		t.Fatalf("unexpected surface.ready response: %s", string(res))
	}
	if !mgr.IsSurfaceReady("ext:plume.usage:usage") {
		t.Fatal("上报 surface.ready 后 IsSurfaceReady 必须立即为 true")
	}
	if mgr.UIVersion() <= verBefore {
		t.Fatal("首次标记 ready 后必须推进 UIVersion 触发 Retained 视图撤除骨架遮罩")
	}

	// 幂等重复上报不得产生无谓 UIVersion 抖动。
	verAfter := mgr.UIVersion()
	mgr.MarkSurfaceReady("ext:plume.usage:usage")
	if mgr.UIVersion() != verAfter {
		t.Fatal("重复 MarkSurfaceReady 应幂等不抖动 UIVersion")
	}

	// 卸载并重建同名表面后，新实例应回到未就绪状态。
	mgr.UnmountSurface("ext:plume.usage:usage", "reopen")
	if mgr.IsSurfaceReady("ext:plume.usage:usage") {
		t.Fatal("卸载后 IsSurfaceReady 应为 false")
	}
	if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
		PluginID: "plume.usage", SurfaceID: "ext:plume.usage:usage",
		Slot: uischema.SlotSettings, Entry: "ui/index.html",
	}); err != nil {
		t.Fatalf("remount usage surface: %v", err)
	}
	if mgr.IsSurfaceReady("ext:plume.usage:usage") {
		t.Fatal("重建后的新实例应重新等待首帧 surface.ready")
	}
}

func TestRenderSurfaceLoadingSkeletonHeadlessPurity(t *testing.T) {
	for _, tc := range []struct {
		name     string
		dark     bool
		pluginID string
		slot     uischema.SlotKind
	}{
		{"usage-light", false, "plume.usage", uischema.SlotSettings},
		{"usage-dark", true, "plume.usage", uischema.SlotSettings},
		{"generic-light", false, "com.demo.ext", uischema.SlotPanel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pal := theme.Compute(tc.dark, s.Color{}, 0.5)
			pal.Reduced = true
			tt := ui.NewTester(func() {
				theme.With(pal, func() {
					r := theme.Reader()
					ui.Box().Style(s.Width(720), s.Height(640), s.Position(s.Relative)).Children(func() {
						renderSurfaceLoadingSkeleton(r, SurfaceDescriptor{
							PluginID:  tc.pluginID,
							SurfaceID: "ext:" + tc.pluginID + ":view",
							Slot:      tc.slot,
						})
					})
				})
			}, 760, 700)
			if untracked := tt.Untracked(); len(untracked) > 0 {
				t.Fatalf("unexpected untracked signals: %v", untracked)
			}
			if staticFx := tt.StaticEffects(); len(staticFx) > 0 {
				t.Fatalf("unexpected static effects: %v", staticFx)
			}
		})
	}
}

func hasStatusOverlay(tt *ui.Tester) bool {
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleStatus {
			return true
		}
	}
	return false
}

func TestRenderSurfaceLoadingOverlayCrossFadeAndReducedInstantDismiss(t *testing.T) {
	for _, reduced := range []bool{false, true} {
		name := "smooth-fade"
		if reduced {
			name = "reduced-instant"
		}
		t.Run(name, func(t *testing.T) {
			mgr, _, _ := newTestHarness(t)
			desc := SurfaceDescriptor{
				PluginID: "plume.usage", SurfaceID: "ext:plume.usage:usage",
				Slot: uischema.SlotSettings, Entry: "ui/index.html",
			}
			if _, err := mgr.EnsureMounted(nil, desc); err != nil {
				t.Fatalf("mount usage surface: %v", err)
			}
			pal := theme.Compute(false, s.Color{}, 0.5)
			pal.Reduced = reduced
			var verSig *ui.Signal[uint64]
			tt := ui.NewTester(func() {
				theme.With(pal, func() {
					r := theme.Reader()
					verSig = ui.NewSignal(mgr.UIVersion())
					ui.Box().Style(s.Width(740), s.Height(700), s.Position(s.Relative)).Children(func() {
						renderSurfaceLoadingOverlay(r, mgr, verSig, desc)
					})
				})
			}, 760, 740)

			// 未就绪时应存在骨架屏覆盖节点。
			if !hasStatusOverlay(tt) {
				t.Fatal("未就绪前应挂载原生骨架屏覆盖层")
			}

			// 模拟页面完成首帧绘制并上报 surface.ready。
			mgr.MarkSurfaceReady(desc.SurfaceID)
			verSig.Set(mgr.UIVersion())
			tt.Advance(time.Millisecond)

			if reduced {
				if hasStatusOverlay(tt) {
					t.Fatal("减弱动效模式下上报 ready 后应立即瞬切卸载原生骨架屏")
				}
			} else {
				// 常规动效下应先启动 180ms 淡出，推进超过 220ms 后完全卸载并 0fps 停钟。
				if !hasStatusOverlay(tt) {
					t.Fatal("常规动效下上报 ready 后首帧应进入平滑淡出而非硬切消失")
				}
				for range 20 {
					tt.Advance(15 * time.Millisecond)
				}
				if hasStatusOverlay(tt) {
					t.Fatal("超过 180ms 淡出周期后应彻底卸载原生骨架屏以保持稳态 0fps")
				}
			}
			if tt.Animating() {
				t.Fatal("原生骨架屏淡出卸载后帧循环必须彻底停钟（0fps）")
			}
			if untracked := tt.Untracked(); len(untracked) > 0 {
				t.Fatalf("unexpected untracked signals: %v", untracked)
			}
			if staticFx := tt.StaticEffects(); len(staticFx) > 0 {
				t.Fatalf("unexpected static effects: %v", staticFx)
			}
		})
	}
}
