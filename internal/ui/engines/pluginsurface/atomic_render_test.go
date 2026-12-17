// atomic_render_test.go 验证 PR-3 原生原子节点（card_grid 212 卡虚拟化、角标独立点击、image/file_drop、segmented 未选中态）与模态/子弹窗/浮层零重建渲染。
package pluginsurface

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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
		theme.Bind(ui.NewSignal(p))
		ui.Column().Style(s.Width(300), s.Background(p.Card)).Children(func() {
			st.BuildFooterPopoverBody(surf, nil)
		})
	}, 320, 420)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	// 浮层顶部三态分段条必须按三等分铺满浮层内宽，不得挤在左侧留空。
	sysRect, okSys := tt.Find("跟随系统")
	lightRect, okLight := tt.Find("浅色")
	darkRect, okDark := tt.Find("深色")
	if !okSys || !okLight || !okDark {
		t.Fatalf("missing segmented options in popover: ok=(%v,%v,%v)", okSys, okLight, okDark)
	}
	if math.Abs(float64(sysRect.Y-darkRect.Y)) > 4 || math.Abs(float64(lightRect.Y-darkRect.Y)) > 4 {
		t.Fatalf("segmented options must align horizontally: sys=%+v light=%+v dark=%+v", sysRect, lightRect, darkRect)
	}
	if darkRect.X < 180 {
		t.Fatalf("popover segmented control must distribute evenly across full width, got darkRect=%+v", darkRect)
	}
	saveVisualSnapshotIfRequested(t, tt, "popover_dark.png")

	if err := tt.Click("深色"); err != nil {
		t.Fatalf("click unselected segmented option failed: %v", err)
	}
	if len(fired) != 1 || fired[0].ActionID != "sys_theme" || string(fired[0].Values["sys_theme"]) != `"dark"` {
		t.Fatalf("expected sys_theme=dark action, got %+v", fired)
	}

	if err := tt.Click("薄荷清晨"); err != nil {
		t.Fatalf("click compact swatch chip failed: %v", err)
	}
	if len(fired) != 2 || fired[1].ActionID != "apply_mint" {
		t.Fatalf("expected apply_mint action, got %+v", fired)
	}

	if err := tt.Click("更多"); err != nil {
		t.Fatalf("click header more failed: %v", err)
	}
	if len(fired) != 3 || fired[2].ActionID != "open_more" || fired[2].GestureToken != "g_open_more" {
		t.Fatalf("expected open_more with gesture token, got %+v", fired)
	}
	assertCleanReactive(t, tt)
}

func saveVisualSnapshotIfRequested(t *testing.T, tt *ui.Tester, filename string) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("PLUME_SKIN_VISUAL_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir visual dir: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, filename))
	if err != nil {
		t.Fatalf("create visual png: %v", err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatalf("encode visual png: %v", err)
	}
}

func TestSkinStudioModalLayoutSwitchAndBackdropCard(t *testing.T) {
	var fired []uischema.ActionEvent
	st := NewState(func(_, _, _, _ string, ev uischema.ActionEvent) error {
		fired = append(fired, ev)
		return nil
	})
	st.SetGestureIssuer(func(_, _, _, actID, _ string) (string, error) { return "g_" + actID, nil })

	makeModal := func(rev uint64, hasBG bool, grainOn bool) Surface {
		dropNode := uischema.Node{
			Kind: uischema.NodeFileDrop,
			FileDrop: &uischema.FileDropSpec{
				ID:          "backdrop_drop",
				Accept:      "image",
				DropHint:    "拖放 PNG / JPG / WebP 图片到此处设置全局背景",
				UploadLabel: "选择背景图",
				ActionID:    "backdrop_upload",
			},
		}
		grainNode := uischema.Node{
			Kind:           uischema.NodeToggle,
			ID:             "grain_toggle",
			Label:          "无偏色磨砂颗粒",
			Value:          grainOn,
			SubmitOnChange: true,
		}
		var cardChildren []uischema.Node
		if hasBG {
			cardChildren = []uischema.Node{
				{
					Kind:  uischema.NodeRow,
					Gap:   8,
					Align: "end",
					Children: []uischema.Node{
						{Kind: uischema.NodeImage, Image: &uischema.ImageSpec{ImageRef: "bg_ref_1", Width: 40, Height: 26, Fit: "cover", FallbackIcon: "file-image"}},
						dropNode,
						{Kind: uischema.NodeButton, ID: "backdrop_clear", Label: "清除背景", Style: uischema.StyleGhost},
					},
				},
				{
					Kind:  uischema.NodeRow,
					Gap:   8,
					Align: "between",
					Wrap:  true,
					Children: []uischema.Node{
						{Kind: uischema.NodeText, Text: "铺放方式", Muted: true},
						{
							Kind:           uischema.NodeSelect,
							ID:             "backdrop_fit",
							Presentation:   "segmented",
							Value:          "cover",
							SubmitOnChange: true,
							Options: []uischema.Option{
								{ID: "cover", Label: "铺满"},
								{ID: "tile", Label: "平铺"},
							},
						},
					},
				},
				{
					Kind:  uischema.NodeRow,
					Gap:   8,
					Align: "between",
					Wrap:  true,
					Children: []uischema.Node{
						{Kind: uischema.NodeText, Text: "背景浓度", Muted: true},
						{
							Kind:           uischema.NodeSelect,
							ID:             "backdrop_strength",
							Presentation:   "chips",
							Value:          "str_24",
							SubmitOnChange: true,
							Options: []uischema.Option{
								{ID: "str_8", Label: "8%"},
								{ID: "str_16", Label: "16%"},
								{ID: "str_24", Label: "24%"},
								{ID: "str_38", Label: "38%"},
								{ID: "str_52", Label: "52%"},
							},
						},
					},
				},
				{
					Kind:  uischema.NodeRow,
					Gap:   8,
					Align: "between",
					Wrap:  true,
					Children: []uischema.Node{
						{Kind: uischema.NodeText, Text: "显示位置", Muted: true},
						{
							Kind:  uischema.NodeRow,
							Gap:   12,
							Align: "center",
							Wrap:  true,
							Children: []uischema.Node{
								{Kind: uischema.NodeToggle, ID: "backdrop_on_new", Label: "新对话页显示", Value: true, SubmitOnChange: true},
								{Kind: uischema.NodeToggle, ID: "backdrop_in_chat", Label: "对话中显示", Value: true, SubmitOnChange: true},
							},
						},
					},
				},
				{Kind: uischema.NodeDivider},
				grainNode,
			}
		} else {
			cardChildren = []uischema.Node{
				{
					Kind:     uischema.NodeRow,
					Gap:      8,
					Align:    "end",
					Children: []uischema.Node{dropNode, grainNode},
				},
			}
		}

		items := make([]uischema.CardGridItem, 12)
		presetNames := []string{
			"T3 Code 浅色", "T3 Code 深色", "Clawd 浅色", "Clawd 深色",
			"薄荷清晨", "蜜桃奶油", "石墨", "午夜莓果",
			"深海青", "晴空", "薰衣草雾", "青瓷",
		}
		for i, name := range presetNames {
			items[i] = uischema.CardGridItem{
				ID:       fmt.Sprintf("preset_%02d", i),
				Title:    name,
				Selected: i == 3,
				ActionID: fmt.Sprintf("apply_%02d", i),
				Preview:  makeTestSwatch(i%2 == 1),
			}
		}

		return Surface{
			Owner: "com.plumeai.skin-studio", OwnerName: "换肤工坊", Generation: "g1",
			SurfaceID: "studio-modal", SlotID: "studio", Revision: rev,
			Document: uischema.Document{
				SchemaVersion: uischema.SchemaVersion,
				Slot:          uischema.SlotModal,
				ID:            "skin_studio_modal",
				Title:         "换肤工坊",
				Icon:          "palette",
				Modal: &uischema.ModalSpec{
					MaxWidth:        660,
					MaxHeight:       760,
					BackdropStyle:   "translucent",
					DismissActionID: "close_studio",
				},
				Nodes: []uischema.Node{
					{
						Kind:     uischema.NodeCallout,
						Tone:     uischema.ToneNeutral,
						Icon:     "file-image",
						Title:    "首页背景与质感",
						Children: cardChildren,
					},
					{
						Kind:  uischema.NodeRow,
						Gap:   8,
						Align: "between",
						Children: []uischema.Node{
							{Kind: uischema.NodeText, Text: "配色皮肤"},
							{
								Kind:  uischema.NodeRow,
								Gap:   4,
								Align: "center",
								Children: []uischema.Node{
									{Kind: uischema.NodeButton, ID: "ai_design", Label: "AI 设计", Icon: "paintbrush", Style: uischema.StyleGhost},
									{Kind: uischema.NodeButton, ID: "open_import", Label: "导入 JSON", Icon: "clipboard-paste", Style: uischema.StyleGhost},
									{Kind: uischema.NodeButton, ID: "reset_skin", Label: "恢复默认", Icon: "rotate-ccw", Style: uischema.StyleGhost},
								},
							},
						},
					},
					{
						Kind:  uischema.NodeRow,
						Gap:   12,
						Align: "center",
						Wrap:  true,
						Children: []uischema.Node{
							{Kind: uischema.NodeText, Text: "系统外观", Muted: true},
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
						},
					},
					{
						Kind: uischema.NodeCardGrid,
						CardGrid: &uischema.CardGridSpec{
							Layout:       "card",
							MinCardWidth: 120,
							Gap:          12,
							ThumbHeight:  84,
							Items:        items,
							AddCard:      &uischema.CardAddSpec{ID: "open_save_card", Label: "保存当前外观", Icon: "plus"},
						},
					},
				},
			},
		}
	}

	initSurf := makeModal(1, false, false)
	if err := initSurf.Document.Validate(); err != nil {
		t.Fatalf("modal doc must validate: %v", err)
	}
	st.SetSurfaces([]Surface{initSurf})

	palSig := ui.NewSignal(testPalette(true))
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(
			s.Width(s.Fill), s.Height(s.Fill),
			s.Background(theme.ColorOf(palSig, func(cur theme.Palette) s.Color { return cur.Shell })),
		).Children(func() {
			st.BuildModalBody(initSurf, nil)
		})
	}, 660, 760)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	// 1. 开关必须使用原生 Switch，不再出现硬编码「开/关」徽标文本。
	if slices.Contains(tt.Texts(), "开") || slices.Contains(tt.Texts(), "关") {
		t.Fatalf("NodeToggle must render native switch instead of 开/关 badge, texts=%q", tt.Texts())
	}

	// 2. 顶部背景卡片无图时标题、选择背景图、无偏色磨砂颗粒同排呈现。
	bdTitle, ok1 := tt.Find("首页背景与质感")
	bdBtn, ok2 := tt.Find("选择背景图")
	grainLbl, ok3 := tt.Find("无偏色磨砂颗粒")
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("missing backdrop header elements: ok=(%v,%v,%v)", ok1, ok2, ok3)
	}
	if math.Abs(float64(bdTitle.Y-bdBtn.Y)) > 12 || math.Abs(float64(bdTitle.Y-grainLbl.Y)) > 12 {
		t.Fatalf("backdrop header controls must sit on one row: title=%+v btn=%+v grain=%+v", bdTitle, bdBtn, grainLbl)
	}

	// 3. 「配色皮肤」与右侧动作按钮同排，「系统外观」与紧凑分段条同排且不铺满 660px。
	skinsLbl, okSkins := tt.Find("配色皮肤")
	resetBtn, okReset := tt.Find("恢复默认")
	sysLbl, okSysLbl := tt.Find("系统外观")
	darkOpt, okDark := tt.Find("深色")
	if !okSkins || !okReset || !okSysLbl || !okDark {
		t.Fatalf("missing skins/theme elements: ok=(%v,%v,%v,%v)", okSkins, okReset, okSysLbl, okDark)
	}
	if math.Abs(float64(skinsLbl.Y-resetBtn.Y)) > 12 {
		t.Fatalf("skins title and reset action must sit on one row: title=%+v reset=%+v", skinsLbl, resetBtn)
	}
	if math.Abs(float64(sysLbl.Y-darkOpt.Y)) > 12 {
		t.Fatalf("system theme label and segmented control must sit on one row: label=%+v dark=%+v", sysLbl, darkOpt)
	}
	if darkOpt.X+darkOpt.W > 360 {
		t.Fatalf("modal segmented control must hug content width rather than stretching full width: darkOpt=%+v", darkOpt)
	}

	// 4. 底部虚线新增卡片在 760px 弹窗内完整可见。
	saveCard, okSave := tt.Find("保存当前外观")
	if !okSave || saveCard.Y+saveCard.H > 760 {
		t.Fatalf("add card should fit cleanly within 760px modal: ok=%v rect=%+v", okSave, saveCard)
	}
	saveVisualSnapshotIfRequested(t, tt, "modal_dark_empty.png")

	// 5. 点击「无偏色磨砂颗粒」应触发 grain_toggle=true。
	if err := tt.Click("无偏色磨砂颗粒"); err != nil {
		t.Fatalf("click grain toggle failed: %v", err)
	}
	if len(fired) != 1 || fired[0].ActionID != "grain_toggle" || string(fired[0].Values["grain_toggle"]) != "true" {
		t.Fatalf("expected grain_toggle=true action, got %+v", fired)
	}

	// 6. 切换为有背景图状态，验证铺放/浓度/显示位置内联排布且响应干净。
	bgSurf := makeModal(2, true, true)
	if err := bgSurf.Document.Validate(); err != nil {
		t.Fatalf("modal bg doc must validate: %v", err)
	}
	st.SetSurfaces([]Surface{bgSurf})
	tt.Frame()
	tt.Frame()
	onNewRect, okNew := tt.Find("新对话页显示")
	inChatRect, okChat := tt.Find("对话中显示")
	if !okNew || !okChat || math.Abs(float64(onNewRect.Y-inChatRect.Y)) > 12 {
		t.Fatalf("placement toggles must sit on same row: new=%+v(%v) chat=%+v(%v)", onNewRect, okNew, inChatRect, okChat)
	}
	grainRowLbl, okGrainRow := tt.Find("无偏色磨砂颗粒")
	if !okGrainRow || grainRowLbl.X > 60 {
		t.Fatalf("standalone toggle label must be left-aligned: ok=%v rect=%+v", okGrainRow, grainRowLbl)
	}
	saveVisualSnapshotIfRequested(t, tt, "modal_dark_bg.png")

	// 7. 浅色主题渐变切换仍保持零重建。
	remakesBefore := len(tt.Remakes())
	lightPal := testPalette(false)
	palSig.Set(lightPal)
	tt.Frame()
	for _, r := range tt.Remakes()[remakesBefore:] {
		if r.Remade() {
			t.Fatalf("theme switch must cause zero rebuilds: %s made %d (%s)", r.At, r.Made, r.Cause)
		}
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	saveVisualSnapshotIfRequested(t, tt, "modal_light_bg.png")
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
