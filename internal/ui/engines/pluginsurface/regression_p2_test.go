package pluginsurface

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestP2CrossPluginSetSurfacesPreservesUnrelatedInputFocus(t *testing.T) {
	st := NewState(nil)

	surfA := func(title string, rev uint64) Surface {
		return Surface{
			Owner: "plugin-a", Generation: "g1", Revision: rev,
			Document: uischema.Document{
				ID: "chip-a", Slot: uischema.SlotComposerChip, Title: title,
			},
		}
	}
	surfB := Surface{
		Owner: "plugin-b", Generation: "g1", Revision: 1,
		Document: uischema.Document{
			ID: "set-b", Slot: uischema.SlotNativeSettings, Title: "Plugin B",
			Nodes: []uischema.Node{
				{Kind: uischema.NodeInput, ID: "token", Label: "API Token", Value: "init"},
			},
		},
	}
	st.SetSurfaces([]Surface{surfA("Idle", 1), surfB})

	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			st.BuildSlot(uischema.SlotComposerChip)
			st.BuildNativeSettings("plugin-b")
		})
	}, 520, 320)
	defer tt.Close()
	tt.Frame()

	// 聚焦 plugin-b 的输入框并键入草稿。
	if err := tt.Click("API Token"); err != nil {
		t.Fatalf("click plugin-b input failed: %v", err)
	}
	tt.Type("-abc")
	tt.Frame()

	// plugin-a 刷新 SlotComposerChip，不得重建或踢掉 plugin-b 设置表单的焦点。
	st.SetSurfaces([]Surface{surfA("Busy", 2), surfB})
	tt.Frame()
	if !tt.HasText("Busy") {
		t.Fatalf("plugin-a chip did not update to Busy; texts=%q", tt.Texts())
	}
	tt.Type("-xyz")
	tt.Frame()

	draft := findSingleDraftForDoc(t, st, "plugin-b", "set-b")
	if draft == nil {
		t.Fatalf("expected plugin-b draft state")
	}
	got := draft.fields[draftFieldKey{id: "token", kind: uischema.NodeInput}].textSig.Peek()
	if got != "init-abc-xyz" {
		t.Fatalf("plugin-b input lost focus during plugin-a update: got %q, want %q", got, "init-abc-xyz")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned writes: %v", ow)
	}
}
