// atomic_render_test.go 验证 PR-3 原生原子节点（card_grid 212 卡虚拟化、角标独立点击、image/file_drop、segmented 未选中态）与模态/子弹窗/浮层零重建渲染。
package pluginsurface

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/ui/tokens/theme"
)

func makeTestSwatch(dark bool) *uischema.SwatchPreview {
	if dark {
		return &uischema.SwatchPreview{
			Bg: "#121316", Sidebar: "#181a1f", Accent: "#d97757",
			InkMuted: "#a1a1aa", InkFaint: "#71717a",
		}
	}
	return &uischema.SwatchPreview{
		Bg: "#ffffff", Sidebar: "#f4f4f5", Accent: "#2563eb",
		InkMuted: "#52525b", InkFaint: "#a1a1aa",
		BackdropFrom: "#eff6ff", BackdropTo: "#dbeafe",
	}
}

func TestCardGrid212VirtualizationAndScrollStability(t *testing.T) {
	var actions []uischema.ActionEvent
	st := NewState(func(_, _, _, _ string, ev uischema.ActionEvent) error {
		actions = append(actions, ev)
		return nil
	})
	st.SetGestureIssuer(func(owner, gen, surfID, actID, targetID string) (string, error) {
		return "tok_" + actID, nil
	})

	build212 := func(rev uint64, selectedID string) Surface {
		items := make([]uischema.CardGridItem, 212)
		for i := range items {
			id := fmt.Sprintf("skin_%03d", i)
			items[i] = uischema.CardGridItem{
				ID:              id,
				Title:           fmt.Sprintf("Skin-%03d", i),
				Selected:        id == selectedID,
				ActionID:        "pick_" + id,
				RequiresGesture: true,
				Preview:         makeTestSwatch(i%2 == 1),
			}
		}
		return Surface{
			Owner: "com.plumeai.skin-studio", OwnerName: "换肤工坊", Generation: "g1",
			SurfaceID: "studio-modal", SlotID: "studio", Revision: rev,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotModal,
				ID:            "studio_doc",
				Title:         "换肤工坊",
				Icon:          "palette",
				Modal:         &uischema.ModalSpec{MaxWidth: 660, MaxHeight: 760, BackdropStyle: "translucent", DismissActionID: "close_studio"},
				Nodes: []uischema.Node{
					{
						Kind: uischema.NodeCardGrid,
						CardGrid: &uischema.CardGridSpec{
							Layout:       "card",
							MinCardWidth: 120,
							Gap:          12,
							ThumbHeight:  84,
							Items:        items,
							AddCard:      &uischema.CardAddSpec{ID: "add_skin", Label: "保存当前皮肤", Icon: "plus"},
						},
					},
				},
			},
		}
	}

	initSurf := build212(1, "skin_000")
	st.SetSurfaces([]Surface{initSurf})

	tt := ui.NewTester(func() {
		p := testPalette(false)
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				st.BuildModalBody(initSurf, nil)
			})
		})
	}, 660, 680)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	// 212 张卡片必须按行虚拟化，当前视口挂载卡片数远小于 212。
	mountedCards := 0
	for _, txt := range tt.Texts() {
		if strings.HasPrefix(txt, "Skin-") {
			mountedCards++
		}
	}
	if mountedCards == 0 || mountedCards >= 80 {
		t.Fatalf("expected virtualized card mount count in (0, 80), got %d", mountedCards)
	}

	// 点击可见卡片并推送 rev 2 切换选中态：必须零 Remake 且响应式干净。
	if err := tt.Click("Skin-003"); err != nil {
		t.Fatalf("click Skin-003 failed: %v", err)
	}
	if len(actions) != 1 || actions[0].ActionID != "pick_skin_003" || actions[0].GestureToken != "tok_pick_skin_003" {
		t.Fatalf("unexpected click action: %+v", actions)
	}

	remakesBefore := len(tt.Remakes())
	st.SetSurfaces([]Surface{build212(2, "skin_003")})
	tt.Frame()
	for _, r := range tt.Remakes()[remakesBefore:] {
		if r.Remade() {
			t.Fatalf("selection update must not remake virtualized grid: %s made %d (%s)", r.At, r.Made, r.Cause)
		}
	}
	assertCleanReactive(t, tt)
}

func TestCardGridCornerActionIsolation(t *testing.T) {
	var fired []string
	st := NewState(func(_, _, _, _ string, ev uischema.ActionEvent) error {
		fired = append(fired, ev.ActionID)
		return nil
	})
	st.SetGestureIssuer(func(_, _, _, actID, _ string) (string, error) { return "g_" + actID, nil })

	surf := Surface{
		Owner: "com.plumeai.skin-studio", Generation: "g1", SurfaceID: "modal-1", Revision: 1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotModal,
			ID:            "corner_doc",
			Title:         "换肤工坊",
			Modal:         &uischema.ModalSpec{DismissActionID: "dismiss_modal"},
			Nodes: []uischema.Node{
				{
					Kind: uischema.NodeCardGrid,
					CardGrid: &uischema.CardGridSpec{
						Layout:  "card",
						Columns: 2,
						Items: []uischema.CardGridItem{
							{
								ID:       "ocean",
								Title:    "深海青",
								ActionID: "select_ocean",
								Preview:  makeTestSwatch(true),
								CornerActions: []uischema.CardCornerAction{
									{ID: "copy_ocean", Icon: "copy", Tooltip: "复制配色"},
									{ID: "delete_ocean", Icon: "trash", Tooltip: "删除配色", Danger: true, RequiresGesture: true},
								},
							},
						},
					},
				},
			},
		},
	}
	st.SetSurfaces([]Surface{surf})

	tt := ui.NewTester(func() {
		p := testPalette(true)
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				st.BuildModalBody(surf, nil)
			})
		})
	}, 640, 480)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	// 点击右上/右下角标删除按钮，只能触发 delete_ocean，严禁穿透触发整卡 select_ocean。
	if err := tt.Click("删除配色"); err != nil {
		t.Fatalf("click corner delete failed: %v", err)
	}
	if len(fired) != 1 || fired[0] != "delete_ocean" {
		t.Fatalf("corner delete click leaked or missed: got %v, want [delete_ocean]", fired)
	}

	if err := tt.Click("复制配色"); err != nil {
		t.Fatalf("click corner copy failed: %v", err)
	}
	if len(fired) != 2 || fired[1] != "copy_ocean" {
		t.Fatalf("corner copy click leaked or missed: got %v", fired)
	}

	if err := tt.Click("深海青"); err != nil {
		t.Fatalf("click card select failed: %v", err)
	}
	if len(fired) != 3 || fired[2] != "select_ocean" {
		t.Fatalf("card select click missed: got %v", fired)
	}
	assertCleanReactive(t, tt)
}

func TestSubDialogDismissBypassesRequiredValidation(t *testing.T) {
	var actions []uischema.ActionEvent
	st := NewState(func(_, _, _, _ string, ev uischema.ActionEvent) error {
		actions = append(actions, ev)
		return nil
	})
	st.SetGestureIssuer(func(_, _, _, actID, _ string) (string, error) { return "g_" + actID, nil })

	surf := Surface{
		Owner: "com.plumeai.skin-studio", Generation: "g1", SurfaceID: "modal-sub", Revision: 1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotModal,
			ID:            "modal_with_sub",
			Title:         "换肤工坊",
			Modal:         &uischema.ModalSpec{DismissActionID: "close_modal"},
			Nodes: []uischema.Node{
				{Kind: uischema.NodeText, Text: "主弹窗内容"},
			},
			SubDialog: &uischema.SubDialogSpec{
				ID:              "save_skin_dlg",
				Title:           "保存当前皮肤",
				ConfirmLabel:    "保存",
				CancelLabel:     "取消",
				SubmitActionID:  "confirm_save",
				DismissActionID: "cancel_save",
				RequiresGesture: true,
				Nodes: []uischema.Node{
					{Kind: uischema.NodeInput, ID: "skin_name", Label: "皮肤名称", Required: true, Placeholder: "输入名称"},
				},
			},
		},
	}
	st.SetSurfaces([]Surface{surf})

	dismissed := false
	tt := ui.NewTester(func() {
		p := testPalette(false)
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				st.BuildSubDialogBody(surf, func() { dismissed = true })
			})
		})
	}, 480, 360)
	defer tt.Close()
	tt.Frame()

	// 1. 必填输入为空时点击「保存」应被阻断并提示校验错误。
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click confirm failed: %v", err)
	}
	tt.Frame()
	if len(actions) != 0 {
		t.Fatalf("blank required field must block confirm submit, got %+v", actions)
	}
	if !tt.HasText("此项为必填") {
		t.Fatalf("expected required validation hint, texts=%q", tt.Texts())
	}

	// 2. 必填输入仍为空时点击「取消」必须绕过表单校验：立即触发 onDismiss 且投递 cancel_save。
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("click cancel failed: %v", err)
	}
	if !dismissed {
		t.Fatal("cancel must invoke onDismiss immediately")
	}
	if len(actions) != 1 || actions[0].ActionID != "cancel_save" {
		t.Fatalf("cancel must dispatch cancel_save bypassing validation, got %+v", actions)
	}

	// 3. 填入名称后点击「保存」应正常通过校验并携带输入值与手势令牌。
	if err := tt.Click("皮肤名称"); err != nil {
		t.Fatalf("click input failed: %v", err)
	}
	tt.Type("星夜蓝")
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("click confirm after typing failed: %v", err)
	}
	if len(actions) != 2 || actions[1].ActionID != "confirm_save" || actions[1].GestureToken != "g_confirm_save" {
		t.Fatalf("expected confirm_save with gesture token, got %+v", actions)
	}
	var gotName string
	if err := json.Unmarshal(actions[1].Values["skin_name"], &gotName); err != nil || gotName != "星夜蓝" {
		t.Fatalf("expected skin_name=星夜蓝, got raw=%s err=%v", string(actions[1].Values["skin_name"]), err)
	}
	assertCleanReactive(t, tt)
}

func TestFooterPopoverCompactLayoutAndSegmentedUnselected(t *testing.T) {
	var fired []uischema.ActionEvent
	st := NewState(func(_, _, _, _ string, ev uischema.ActionEvent) error {
		fired = append(fired, ev)
		return nil
	})
	st.SetGestureIssuer(func(_, _, _, actID, _ string) (string, error) { return "g_" + actID, nil })

	surf := Surface{
		Owner: "com.plumeai.skin-studio", OwnerName: "换肤工坊", Generation: "g1",
		SurfaceID: "footer-1", SlotID: "quick", Revision: 1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotSidebarFooter,
			ID:            "quick_skin_doc",
			Title:         "换肤工坊",
			Footer: &uischema.FooterSpec{
				Icon:                        "palette",
				PopoverTitle:                "换肤工坊",
				PopoverWidth:                320,
				HeaderActionLabel:           "更多",
				HeaderActionID:              "open_more",
				HeaderActionRequiresGesture: true,
			},
			Nodes: []uischema.Node{
				{
					Kind:           uischema.NodeSelect,
					ID:             "sys_theme",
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
						Layout:  "compact",
						Columns: 2,
						Gap:     6,
						Items: []uischema.CardGridItem{
							{ID: "clawd_dark", Title: "Clawd 深色", Selected: true, ActionID: "apply_clawd_dark", Preview: makeTestSwatch(true)},
							{ID: "mint", Title: "薄荷清晨", Selected: false, ActionID: "apply_mint", Preview: makeTestSwatch(false)},
						},
					},
				},
			},
		},
	}
	if err := surf.Document.Validate(); err != nil {
		t.Fatalf("footer popover doc should validate with unselected segmented control: %v", err)
	}
	st.SetSurfaces([]Surface{surf})

	tt := ui.NewTester(func() {
		p := testPalette(true)
		theme.With(p, func() {
			ui.Column().Style(s.Width(320), s.Background(p.Card)).Children(func() {
				st.BuildFooterPopoverBody(surf, nil)
			})
		})
	}, 360, 420)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	if err := tt.Click("薄荷清晨"); err != nil {
		t.Fatalf("click compact swatch chip failed: %v", err)
	}
	if len(fired) != 1 || fired[0].ActionID != "apply_mint" {
		t.Fatalf("expected apply_mint action, got %+v", fired)
	}

	if err := tt.Click("更多"); err != nil {
		t.Fatalf("click header more failed: %v", err)
	}
	if len(fired) != 2 || fired[1].ActionID != "open_more" || fired[1].GestureToken != "g_open_more" {
		t.Fatalf("expected open_more with gesture token, got %+v", fired)
	}
	assertCleanReactive(t, tt)
}

func TestModalBodyThemeTransitionZeroRebuild(t *testing.T) {
	st := NewState(nil)
	surf := Surface{
		Owner: "com.plumeai.skin-studio", Generation: "g1", SurfaceID: "modal-anim", Revision: 1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotModal,
			ID:            "anim_doc",
			Title:         "换肤工坊",
			Icon:          "palette",
			Modal:         &uischema.ModalSpec{BackdropStyle: "translucent"},
			Nodes: []uischema.Node{
				{
					Kind:         uischema.NodeSelect,
					ID:           "mode",
					Presentation: "segmented",
					Value:        "light",
					Options: []uischema.Option{
						{ID: "system", Label: "跟随系统"},
						{ID: "light", Label: "浅色"},
						{ID: "dark", Label: "深色"},
					},
				},
				{
					Kind: uischema.NodeFileDrop,
					FileDrop: &uischema.FileDropSpec{
						ID: "bg_drop", Accept: "image", DropHint: "拖拽图片到此处", UploadLabel: "上传图片", ActionID: "import_bg",
					},
				},
				{
					Kind: uischema.NodeCardGrid,
					CardGrid: &uischema.CardGridSpec{
						Layout: "card", Columns: 2,
						Items: []uischema.CardGridItem{
							{ID: "a", Title: "浅色卡片", Selected: true, ActionID: "pick_a", Preview: makeTestSwatch(false)},
							{ID: "b", Title: "深色卡片", ActionID: "pick_b", Preview: makeTestSwatch(true)},
						},
					},
				},
			},
		},
	}
	st.SetSurfaces([]Surface{surf})

	lightPal := testPalette(false)
	darkPal := testPalette(true)
	palSig := ui.NewSignal(lightPal)

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(theme.ColorOf(palSig, func(c theme.Palette) s.Color { return c.Shell }))).Children(func() {
			st.BuildModalBody(surf, nil)
		})
	}, 660, 600)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	remakesBefore := len(tt.Remakes())
	// 模拟 190ms 主题渐变动画中的多帧色板插值更新，断言全程零子树重建。
	for step := 1; step <= 6; step++ {
		next := darkPal
		next.Animating = step < 6
		next.DarkMix = float32(step) / 6
		palSig.Set(next)
		tt.Frame()
	}
	for _, r := range tt.Remakes()[remakesBefore:] {
		if r.Remade() {
			t.Fatalf("theme transition must cause zero rebuilds: %s made %d (%s)", r.At, r.Made, r.Cause)
		}
	}
	assertCleanReactive(t, tt)
}

func TestFileDropAndImageResolverReactive(t *testing.T) {
	var actions []uischema.ActionEvent
	st := NewState(func(_, _, _, _ string, ev uischema.ActionEvent) error {
		actions = append(actions, ev)
		return nil
	})

	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 40, G: 120, B: 220, A: 255})
		}
	}
	bmp := ui.NewBitmap(img)
	ready := false
	st.SetImageResolver(func(owner, ref string) (*ui.Bitmap, bool) {
		if owner == "com.plumeai.skin-studio" && ref == "bg_ref_01" && ready {
			return bmp, true
		}
		return nil, false
	})

	var triggeredNode, triggeredAction string
	var triggeredPaths []string
	st.SetFileImportTrigger(func(_ Surface, _, nodeID, actionID string, droppedPaths []string) {
		triggeredNode = nodeID
		triggeredAction = actionID
		triggeredPaths = droppedPaths
	})

	surf := Surface{
		Owner: "com.plumeai.skin-studio", Generation: "g1", SurfaceID: "modal-fd", Revision: 1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotModal,
			ID:            "fd_doc",
			Title:         "背景设置",
			Modal:         &uischema.ModalSpec{},
			Nodes: []uischema.Node{
				{Kind: uischema.NodeImage, Image: &uischema.ImageSpec{ImageRef: "bg_ref_01", Width: 64, Height: 40, Fit: "cover"}},
				{Kind: uischema.NodeFileDrop, FileDrop: &uischema.FileDropSpec{
					ID: "bg_upload", Accept: "image", DropHint: "拖拽壁纸图片", UploadLabel: "选择壁纸", ActionID: "wallpaper_imported",
				}},
			},
		},
	}
	st.SetSurfaces([]Surface{surf})

	tt := ui.NewTester(func() {
		p := testPalette(false)
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell)).Children(func() {
				st.BuildModalBody(surf, nil)
			})
		})
	}, 520, 360)
	defer tt.Close()
	tt.Frame()

	// 1. 异步缩略图就绪通知应安全切换位图渲染。
	ready = true
	st.NotifyImageReady()
	tt.Frame()

	// 2. 点击上传按钮触发宿主异步选图回调（droppedPaths == nil）。
	if err := tt.Click("选择壁纸"); err != nil {
		t.Fatalf("click upload button failed: %v", err)
	}
	if triggeredNode != "bg_upload" || triggeredAction != "wallpaper_imported" || triggeredPaths != nil {
		t.Fatalf("unexpected file import trigger: node=%q act=%q paths=%v", triggeredNode, triggeredAction, triggeredPaths)
	}

	// 3. 宿主异步完成后经 SubmitFileDropResult 回传不透明 ImageRef。
	if err := st.SubmitFileDropResult(surf, "wallpaper_imported", "ok", "bg_ref_02", "wall.png", ""); err != nil {
		t.Fatalf("SubmitFileDropResult failed: %v", err)
	}
	if len(actions) != 1 || actions[0].ActionID != "wallpaper_imported" {
		t.Fatalf("expected wallpaper_imported action, got %+v", actions)
	}
	assertCleanReactive(t, tt)
}
