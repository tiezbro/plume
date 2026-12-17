package uischema

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestV25SlotSizeBudgets(t *testing.T) {
	if got := MaxDocumentBytesForSlot(SlotModal); got != MaxModalDocumentBytes {
		t.Fatalf("expected modal limit %d, got %d", MaxModalDocumentBytes, got)
	}
	if got := MaxDocumentBytesForSlot(SlotSidebarFooter); got != MaxDocumentBytes {
		t.Fatalf("expected sidebar_footer_item limit %d, got %d", MaxDocumentBytes, got)
	}
	if got := MaxDocumentBytesForSlot(SlotWelcomeLine); got != MaxDocumentBytes {
		t.Fatalf("expected welcome_line limit %d, got %d", MaxDocumentBytes, got)
	}

	buildPaddedDoc := func(slot SlotKind, targetLen int) []byte {
		base := Document{
			SchemaVersion: SchemaVersion,
			Slot:          slot,
			ID:            "size-test",
			Title:         "T",
		}
		// 用多个 text 节点填充精确字节长度，同时不突破 MaxTextRunes (2048) 与 MaxNodes (128)。
		for {
			raw, err := json.Marshal(base)
			if err != nil {
				t.Fatal(err)
			}
			rem := targetLen - len(raw)
			if rem <= 0 {
				return raw
			}
			// 每次追加一个 text 节点：最小开销 `{"kind":"text","text":""}` + `,` 约 26 字节。
			if rem < 40 {
				// 调整最后一个 text 节点的字符数精确命中 targetLen。
				last := &base.Nodes[len(base.Nodes)-1]
				last.Text += strings.Repeat("a", rem)
				raw2, err := json.Marshal(base)
				if err != nil {
					t.Fatal(err)
				}
				return raw2
			}
			chunk := 1800
			if rem-30 < chunk {
				chunk = rem - 30
			}
			base.Nodes = append(base.Nodes, Node{Kind: NodeText, Text: strings.Repeat("x", chunk)})
		}
	}

	// 1) 64 KiB 精确边界：普通轻槽位（sidebar_footer_item）放行；64 KiB + 1 拒载。
	exact64 := buildPaddedDoc(SlotSidebarFooter, MaxDocumentBytes)
	if len(exact64) != MaxDocumentBytes {
		t.Fatalf("helper produced len=%d, want %d", len(exact64), MaxDocumentBytes)
	}
	if _, err := DecodeDocument(exact64); err != nil {
		t.Fatalf("exact 64 KiB sidebar_footer_item should pass, got %v", err)
	}
	over64 := buildPaddedDoc(SlotSidebarFooter, MaxDocumentBytes+1)
	if len(over64) != MaxDocumentBytes+1 {
		t.Fatalf("helper produced len=%d, want %d", len(over64), MaxDocumentBytes+1)
	}
	if _, err := DecodeDocument(over64); err == nil {
		t.Fatal("64 KiB + 1 sidebar_footer_item must be rejected")
	}

	// 2) 64 KiB + 1 对 SlotModal 放行，128 KiB 精确放行，128 KiB + 1 拒载。
	modalOver64 := buildPaddedDoc(SlotModal, MaxDocumentBytes+1)
	if _, err := DecodeDocument(modalOver64); err != nil {
		t.Fatalf("64 KiB + 1 modal should pass, got %v", err)
	}
	modal128 := buildPaddedDoc(SlotModal, MaxModalDocumentBytes)
	if len(modal128) != MaxModalDocumentBytes {
		t.Fatalf("helper produced len=%d, want %d", len(modal128), MaxModalDocumentBytes)
	}
	if _, err := DecodeDocument(modal128); err != nil {
		t.Fatalf("exact 128 KiB modal should pass, got %v", err)
	}
	modalOver128 := buildPaddedDoc(SlotModal, MaxModalDocumentBytes+1)
	if _, err := DecodeDocument(modalOver128); err == nil {
		t.Fatal("128 KiB + 1 modal must be rejected")
	}
}

func TestV25AtomicNodesModalSubDialogAndActions(t *testing.T) {
	doc := Document{
		SchemaVersion: SchemaVersion,
		Slot:          SlotModal,
		ID:            "skin-modal",
		Title:         "Skin Studio",
		Modal: &ModalSpec{
			MaxWidth:        820,
			MaxHeight:       680,
			BackdropStyle:   "translucent",
			DismissActionID: "close-modal",
			HeaderActions: []Node{
				{Kind: NodeButton, ID: "btn-import", Label: "Import", Style: StyleGhost},
			},
		},
		Nodes: []Node{
			{
				Kind:           NodeSelect,
				ID:             "theme-source",
				Label:          "Appearance",
				Value:          "system",
				Presentation:   "segmented",
				SubmitOnChange: true,
				Options: []Option{
					{ID: "system", Label: "System"},
					{ID: "light", Label: "Light"},
					{ID: "dark", Label: "Dark"},
				},
			},
			{
				Kind: NodeFileDrop,
				FileDrop: &FileDropSpec{
					ID:          "bg-upload",
					Accept:      "image",
					DropHint:    "Drop wallpaper image",
					UploadLabel: "Choose Image",
					ActionID:    "bg-upload-done",
				},
			},
			{
				Kind: NodeImage,
				Image: &ImageSpec{
					ImageRef:     "bg:sha256-abc123",
					Width:        160,
					Height:       90,
					Fit:          "cover",
					FallbackIcon: "image",
				},
			},
			{
				Kind: NodeCardGrid,
				CardGrid: &CardGridSpec{
					Layout:       "card",
					MinCardWidth: 168,
					Gap:          10,
					ThumbHeight:  84,
					Items: []CardGridItem{
						{
							ID:       "skin-clawd-dark",
							Title:    "Clawd Dark",
							Selected: true,
							ActionID: "apply-clawd-dark",
							Preview: &SwatchPreview{
								Bg:      "#1C1917",
								Sidebar: "#171412",
								Accent:  "#D97757",
							},
							CornerActions: []CardCornerAction{
								{ID: "del-clawd-dark", Icon: "trash", Tooltip: "Delete", Danger: true, RequiresGesture: true},
							},
						},
					},
					AddCard: &CardAddSpec{ID: "add-skin", Label: "Create Skin", Icon: "plus"},
				},
			},
		},
		SubDialog: &SubDialogSpec{
			ID:              "save-skin",
			Title:           "Save Skin",
			ConfirmLabel:    "Save",
			CancelLabel:     "Cancel",
			SubmitActionID:  "confirm-save-skin",
			DismissActionID: "cancel-save-skin",
			Nodes: []Node{
				{Kind: NodeInput, ID: "skin-name", Label: "Name", Required: true, Value: ""},
			},
		},
	}

	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	decoded, err := DecodeDocument(raw)
	if err != nil {
		t.Fatalf("DecodeDocument valid modal failed: %v", err)
	}
	cloned := decoded.Clone()
	if cloned.Modal == nil || cloned.SubDialog == nil || len(cloned.Nodes) != 4 {
		t.Fatalf("unexpected cloned modal doc: %+v", cloned)
	}

	// 1) 子表单有必填空字段时，取消动作绕过必填校验立即通过。
	if err := ValidateAction(decoded, ActionEvent{
		DocumentID: "skin-modal",
		Slot:       SlotModal,
		Revision:   1,
		ActionID:   "cancel-save-skin",
		Values:     map[string]json.RawMessage{},
	}); err != nil {
		t.Fatalf("subDialog dismiss should bypass required validation, got %v", err)
	}

	// 2) 子表单提交时校验子表单内必填字段（空串应拒载，填值应放行）。
	if err := ValidateAction(decoded, ActionEvent{
		DocumentID: "skin-modal",
		Slot:       SlotModal,
		Revision:   1,
		ActionID:   "confirm-save-skin",
		Values:     map[string]json.RawMessage{"skin-name": json.RawMessage(`""`)},
	}); err == nil {
		t.Fatal("blank required subDialog input must fail")
	}
	if err := ValidateAction(decoded, ActionEvent{
		DocumentID: "skin-modal",
		Slot:       SlotModal,
		Revision:   1,
		ActionID:   "confirm-save-skin",
		Values:     map[string]json.RawMessage{"skin-name": json.RawMessage(`"My Skin"`)},
	}); err != nil {
		t.Fatalf("valid subDialog submit failed: %v", err)
	}

	// 3) 角标删除动作要求 gestureToken；主文档点击校验主文档表单控件。
	if err := ValidateAction(decoded, ActionEvent{
		DocumentID: "skin-modal",
		Slot:       SlotModal,
		Revision:   1,
		ActionID:   "del-clawd-dark",
		Values:     map[string]json.RawMessage{"theme-source": json.RawMessage(`"system"`)},
	}); err == nil {
		t.Fatal("corner action with requiresGesture=true must require gestureToken")
	}
	if err := ValidateAction(decoded, ActionEvent{
		DocumentID:   "skin-modal",
		Slot:         SlotModal,
		Revision:     1,
		ActionID:     "del-clawd-dark",
		GestureToken: "gt:valid-1",
		Values:       map[string]json.RawMessage{"theme-source": json.RawMessage(`"system"`)},
	}); err != nil {
		t.Fatalf("valid corner action failed: %v", err)
	}

	// 4) NodeFileDrop 异步回调动作载荷校验（ok / canceled / error）。
	if err := ValidateAction(decoded, ActionEvent{
		DocumentID: "skin-modal",
		Slot:       SlotModal,
		Revision:   1,
		ActionID:   "bg-upload-done",
		Values: map[string]json.RawMessage{
			FileDropFieldStatus:   json.RawMessage(`"ok"`),
			FileDropFieldImageRef: json.RawMessage(`"bg-deadbeef"`),
			FileDropFieldFileName: json.RawMessage(`"wall.png"`),
		},
	}); err != nil {
		t.Fatalf("valid file drop ok result failed: %v", err)
	}
	if err := ValidateAction(decoded, ActionEvent{
		DocumentID: "skin-modal",
		Slot:       SlotModal,
		Revision:   1,
		ActionID:   "bg-upload-done",
		Values: map[string]json.RawMessage{
			FileDropFieldStatus: json.RawMessage(`"canceled"`),
		},
	}); err != nil {
		t.Fatalf("valid file drop canceled result failed: %v", err)
	}
	if err := ValidateAction(decoded, ActionEvent{
		DocumentID: "skin-modal",
		Slot:       SlotModal,
		Revision:   1,
		ActionID:   "bg-upload-done",
		Values: map[string]json.RawMessage{
			FileDropFieldStatus: json.RawMessage(`"ok"`),
		},
	}); err == nil {
		t.Fatal("file drop ok without image_ref must fail")
	}

	// 5) HostAction openModal (requires gesture) & closeModal (no gesture required).
	if err := (HostAction{Kind: HostActionOpenModal, Target: "skin-modal"}).Validate(); err == nil {
		t.Fatal("openModal without gestureToken must fail")
	}
	if err := (HostAction{Kind: HostActionOpenModal, Target: "skin-modal", GestureToken: "gt:1"}).Validate(); err != nil {
		t.Fatalf("valid openModal failed: %v", err)
	}
	if err := (HostAction{Kind: HostActionCloseModal}).Validate(); err != nil {
		t.Fatalf("closeModal without gestureToken should pass: %v", err)
	}
}

func TestCardGridGlobalUniqueIDsAndSelectPresentation(t *testing.T) {
	// 重复 ID（卡片动作与普通按钮撞车）必须被全局去重拦下。
	dupDoc := Document{
		SchemaVersion: SchemaVersion,
		Slot:          SlotModal,
		ID:            "dup-test",
		Title:         "Dup",
		Nodes: []Node{
			{Kind: NodeButton, ID: "same-id", Label: "Btn"},
			{
				Kind: NodeCardGrid,
				CardGrid: &CardGridSpec{
					Items: []CardGridItem{
						{ID: "card-1", Title: "Card", ActionID: "same-id"},
					},
				},
			},
		},
	}
	if err := dupDoc.Validate(); err == nil {
		t.Fatal("duplicate id between button and card action must be rejected")
	}

	// segmented 仅允许 2..5 项。
	badSeg := Document{
		SchemaVersion: SchemaVersion,
		Slot:          SlotSidebarFooter,
		ID:            "seg-test",
		Title:         "Seg",
		Nodes: []Node{
			{
				Kind:         NodeSelect,
				ID:           "mode",
				Label:        "Mode",
				Value:        "a",
				Presentation: "segmented",
				Options:      []Option{{ID: "a", Label: "A"}},
			},
		},
	}
	if err := badSeg.Validate(); err == nil {
		t.Fatal("segmented select with 1 option must fail")
	}
}

func buildModal212WorstCaseDoc() Document {
	items := make([]CardGridItem, 212)
	longTitle := strings.Repeat("Skin", 20) // 80 chars
	for i := range items {
		items[i] = CardGridItem{
			ID:       fmt.Sprintf("skin-%03d", i),
			Title:    longTitle,
			Selected: i == 0,
			ActionID: fmt.Sprintf("act-%03d", i),
			Preview: &SwatchPreview{
				Bg:           "#181B22",
				Sidebar:      "#12151B",
				Accent:       "#4C8DFF",
				InkMuted:     "#9AA4B8",
				InkFaint:     "#717C90",
				BackdropFrom: "#12151B",
				BackdropTo:   "#181B22",
			},
			CornerActions: []CardCornerAction{
				{ID: fmt.Sprintf("cp-%03d", i), Icon: "copy", Tooltip: "Copy"},
				{ID: fmt.Sprintf("rm-%03d", i), Icon: "trash", Tooltip: "Remove", Danger: true, RequiresGesture: true},
			},
		}
	}
	return Document{
		SchemaVersion: SchemaVersion,
		Slot:          SlotModal,
		ID:            "skin-modal",
		Title:         "Skin Studio",
		Modal:         &ModalSpec{MaxWidth: 820, MaxHeight: 680, BackdropStyle: "translucent", DismissActionID: "dismiss"},
		Nodes: []Node{
			{Kind: NodeCardGrid, CardGrid: &CardGridSpec{Layout: "card", MinCardWidth: 168, Gap: 10, ThumbHeight: 84, Items: items}},
		},
	}
}

func TestModal212WorstCaseFitsWithin128KiB(t *testing.T) {
	doc := buildModal212WorstCaseDoc()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("212 worst-case cards serialized size = %d bytes (limit = %d bytes)", len(raw), MaxModalDocumentBytes)
	if len(raw) > MaxModalDocumentBytes {
		t.Fatalf("212 worst-case modal size %d exceeds 128 KiB limit %d", len(raw), MaxModalDocumentBytes)
	}
	if _, err := DecodeDocument(raw); err != nil {
		t.Fatalf("DecodeDocument 212 worst-case failed: %v", err)
	}
}

func BenchmarkDecodeModal212WorstCase(b *testing.B) {
	raw, err := json.Marshal(buildModal212WorstCaseDoc())
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(raw)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := DecodeDocument(raw); err != nil {
			b.Fatal(err)
		}
	}
}
