package pluginsurface

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestShortcutRecorderHelpers(t *testing.T) {
	t.Parallel()

	if got := formatShortcutDisplay("Alt+A", "darwin"); got != "⌥ A" {
		t.Fatalf("darwin Alt+A = %q, want ⌥ A", got)
	}
	if got := formatShortcutDisplay("CmdOrCtrl+Shift+S", "windows"); got != "Ctrl+Shift+S" {
		t.Fatalf("windows CmdOrCtrl+Shift+S = %q, want Ctrl+Shift+S", got)
	}
	if got := recordAcceleratorFromEvent(ui.KeyEvent{
		Physical: ui.KeyA, Mods: ui.Alt,
	}); got != "Alt+A" {
		t.Fatalf("recordAcceleratorFromEvent(Alt+A) = %q, want Alt+A", got)
	}
	if got := recordAcceleratorFromEvent(ui.KeyEvent{
		Physical: ui.KeyA, Mods: 0,
	}); got != "" {
		t.Fatalf("plain key without modifier should be ignored, got %q", got)
	}
	if got := recordAcceleratorFromEvent(ui.KeyEvent{
		Physical: ui.KeyF6, Mods: 0,
	}); got != "F6" {
		t.Fatalf("function key F6 = %q, want F6", got)
	}
}

func TestIconOnlyComposerItemVisibilityAndGesture(t *testing.T) {
	var gotActions []uischema.ActionEvent
	st := NewState(func(_, _, _, _ string, ev uischema.ActionEvent) error {
		gotActions = append(gotActions, ev)
		return nil
	})
	attachTestGestureIssuer(st)
	st.SetSurfaces([]Surface{{
		Owner: "com.plumeai.screenshot", OwnerName: "截屏", Generation: "g1", Revision: 1,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerItem,
			ID:            "capture",
			Icon:          "camera",
			Tooltip:       "截屏 (⌥ A)",
		},
	}})

	var rendered bool
	tester := ui.NewTester(func() {
		rendered = st.BuildSlot(uischema.SlotComposerItem)
	}, 320, 64)
	tester.Frame()
	if !rendered {
		t.Fatalf("expected visible icon-only composer_item to render")
	}

	if err := tester.Click("截屏 (⌥ A)"); err != nil {
		t.Fatalf("click icon-only composer_item failed: %v", err)
	}
	if len(gotActions) != 1 || gotActions[0].ActionID != "capture" || gotActions[0].GestureToken == "" {
		t.Fatalf("unexpected click actions: %+v", gotActions)
	}

	// 禁用且无标题/节点的纯图标 composer_item 视为隐藏态（0px 不占位）。
	st.SetSurfaces([]Surface{{
		Owner: "com.plumeai.screenshot", OwnerName: "截屏", Generation: "g1", Revision: 2,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerItem,
			ID:            "capture",
			Icon:          "camera",
			Disabled:      true,
		},
	}})
	tester.Frame()
	for _, node := range tester.AccessAll() {
		if node.Role == ui.RoleButton {
			t.Fatalf("expected disabled icon-only composer_item to stay hidden, got button %+v", node)
		}
	}
	assertCleanReactive(t, tester)
}

func TestNativeSettingsShortcutSubmitOnChangeAndActionRow(t *testing.T) {
	var gotEvents []uischema.ActionEvent
	st := NewState(func(_, _, _, _ string, ev uischema.ActionEvent) error {
		gotEvents = append(gotEvents, ev)
		return nil
	})
	attachTestGestureIssuer(st)
	doc := uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotNativeSettings,
		ID:            "settings",
		Title:         "截屏",
		Subtitle:      "全局快捷键截屏",
		Nodes: []uischema.Node{
			{Kind: uischema.NodeDivider, Label: "快捷键与入口"},
			{Kind: uischema.NodeToggle, ID: "enabled", Label: "启用截屏", Value: true, SubmitOnChange: true},
			{Kind: uischema.NodeShortcut, ID: "shortcut", Label: "截屏快捷键", Value: "Alt+A", SubmitOnChange: true, Placeholder: "点击录制快捷键"},
			{Kind: uischema.NodeDivider, Label: "保存与动作"},
			{
				Kind:  uischema.NodeRow,
				Align: "between",
				Children: []uischema.Node{
					{
						Kind: uischema.NodeStack,
						Children: []uischema.Node{
							{Kind: uischema.NodeText, Text: "保存位置"},
							{Kind: uischema.NodeText, Text: "/Users/demo/Pictures", Muted: true},
						},
					},
					{Kind: uischema.NodeButton, ID: "pick_dir", Label: "选择文件夹", RequiresGesture: true},
				},
			},
		},
	}
	if err := doc.Validate(); err != nil {
		t.Fatalf("doc validate: %v", err)
	}
	st.SetSurfaces([]Surface{{
		Owner: "com.plumeai.screenshot", OwnerName: "截屏", Generation: "g1", Revision: 3, Document: doc,
	}})

	tester := ui.NewTester(func() {
		c := ui.Current()
		p := testPalette(false)
		c.Root().Style(s.Background(p.Shell))
		ui.Column().Key("root").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			if !st.BuildNativeSettings("com.plumeai.screenshot") {
				t.Errorf("expected BuildNativeSettings to render")
			}
		})
	}, 720, 640)
	tester.Frame()

	// 点击带 SubmitOnChange 的开关应立即提交动作。
	if err := tester.Click("启用截屏"); err != nil {
		t.Fatalf("click submitOnChange toggle failed: %v", err)
	}
	if len(gotEvents) != 1 || gotEvents[0].ActionID != "enabled" || string(gotEvents[0].Values["enabled"]) != "false" {
		t.Fatalf("expected immediate toggle submission, got %+v", gotEvents)
	}

	// 验证 NodeShortcut 已进入草稿并支持 SubmitOnChange 提交。
	draft := findSingleDraftForDoc(t, st, "com.plumeai.screenshot", "settings")
	hkKey := draftFieldKey{id: "shortcut", kind: uischema.NodeShortcut}
	if draft == nil || draft.fields[hkKey] == nil || draft.fields[hkKey].textSig.Peek() != "Alt+A" {
		t.Fatalf("shortcut draft not initialized: %+v", draft)
	}
	draft.fields[hkKey].textSig.Set("CmdOrCtrl+Shift+4")
	draft.markFieldEdited(hkKey)
	surf := Surface{
		Owner: "com.plumeai.screenshot", OwnerName: "截屏", Generation: "g1", Revision: 3, Document: doc,
	}
	if err := st.SubmitActionForRevision(surf, draft.id.mountID, "shortcut"); err != nil {
		t.Fatalf("SubmitActionForRevision(shortcut) failed: %v", err)
	}
	last := gotEvents[len(gotEvents)-1]
	if last.ActionID != "shortcut" || string(last.Values["shortcut"]) != `"CmdOrCtrl+Shift+4"` {
		t.Fatalf("unexpected shortcut submit event: %+v", last)
	}

	// 切换到「保存与动作」标签页，点击 Satin 动作行中的按钮并验证手势令牌。
	if err := tester.Click("保存与动作"); err != nil {
		t.Fatalf("switch tab failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("保存位置") || !tester.HasText("/Users/demo/Pictures") {
		t.Fatalf("missing action row texts: %q", tester.Texts())
	}
	if err := tester.Click("选择文件夹"); err != nil {
		t.Fatalf("click action row button failed: %v", err)
	}
	last = gotEvents[len(gotEvents)-1]
	if last.ActionID != "pick_dir" || last.GestureToken != "host-gesture-pick_dir" {
		t.Fatalf("expected pick_dir with host gestureToken, got %+v", last)
	}
	assertCleanReactive(t, tester)
}
