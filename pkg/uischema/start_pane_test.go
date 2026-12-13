// start_pane_test.go 验证 start_pane_item 原生轻槽位与 StartPaneItem 的严格解码、深拷贝、安全路径与边界校验。
package uischema

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

func TestStartPaneItemDecodeCloneAndValidation(t *testing.T) {
	if !SlotStartPaneItem.IsNativeSlot() || !SlotStartPaneItem.Valid() || SlotStartPaneItem.IsHTMLSurface() {
		t.Fatalf("unexpected SlotStartPaneItem classification: native=%v valid=%v html=%v",
			SlotStartPaneItem.IsNativeSlot(), SlotStartPaneItem.Valid(), SlotStartPaneItem.IsHTMLSurface())
	}

	// 1. 全字段 start_pane_item 文档解码、序列化往返、Clone 深拷贝与 ActionEvent 校验。
	raw := `{
		"schemaVersion": 2,
		"slot": "start_pane_item",
		"id": "review-intent",
		"startPaneItem": {
			"id": "review-intent",
			"kind": "review",
			"title": "审阅意图简报",
			"subtitle": "review/intent.md · 3 个文件",
			"badge": "待审阅",
			"icon": "file-text",
			"tone": "info",
			"targetSlotId": "review-card",
			"targetPath": "review/intent.md",
			"sessionId": "550e8400-e29b-41d4-a716-446655440000",
			"actionId": "open-brief",
			"order": 20,
			"updatedAt": 1700000123
		}
	}`
	doc, err := DecodeDocument([]byte(raw))
	if err != nil {
		t.Fatalf("DecodeDocument startPaneItem valid failed: %v", err)
	}
	if doc.StartPaneItem == nil || doc.StartPaneItem.ID != "review-intent" || doc.StartPaneItem.Kind != "review" ||
		doc.StartPaneItem.Title != "审阅意图简报" || doc.StartPaneItem.Subtitle != "review/intent.md · 3 个文件" ||
		doc.StartPaneItem.Badge != "待审阅" || doc.StartPaneItem.Icon != "file-text" ||
		doc.StartPaneItem.Tone != ToneInfo || doc.StartPaneItem.TargetSlotID != "review-card" ||
		doc.StartPaneItem.TargetPath != "review/intent.md" ||
		doc.StartPaneItem.SessionID != "550e8400-e29b-41d4-a716-446655440000" ||
		doc.StartPaneItem.ActionID != "open-brief" || doc.StartPaneItem.Order != 20 ||
		doc.StartPaneItem.UpdatedAt != 1700000123 {
		t.Fatalf("unexpected decoded startPaneItem: %+v", doc.StartPaneItem)
	}

	// JSON 往返与 Clone 指针隔离。
	encoded, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal startPaneItem doc: %v", err)
	}
	roundtrip, err := DecodeDocument(encoded)
	if err != nil || roundtrip.StartPaneItem == nil || *roundtrip.StartPaneItem != *doc.StartPaneItem {
		t.Fatalf("roundtrip mismatch: doc=%+v err=%v", roundtrip, err)
	}

	cp := doc.Clone()
	cp.StartPaneItem.Title = "mutated"
	if doc.StartPaneItem.Title != "审阅意图简报" {
		t.Fatal("Document.Clone must deep-copy StartPaneItem pointer")
	}
	var nilItem *StartPaneItem
	if nilItem.Clone() != nil {
		t.Fatal("nil StartPaneItem.Clone must return nil")
	}

	// ValidateAction 支持 StartPaneItem.ActionID 与回退到 doc.ID。
	if err := ValidateAction(doc, ActionEvent{
		DocumentID:   "review-intent",
		Slot:         SlotStartPaneItem,
		Revision:     1,
		ActionID:     "open-brief",
		Values:       map[string]json.RawMessage{},
		GestureToken: "g-1",
	}); err != nil {
		t.Fatalf("ValidateAction with item actionId failed: %v", err)
	}

	// 2. 边界值：最小必填字段、order 极值、updatedAt 极值、256 字节相对路径。
	maxPath := strings.Repeat("a", MaxStartPanePathLen-3) + ".md"
	for _, validRaw := range []string{
		`{"schemaVersion":2,"slot":"start_pane_item","id":"min_item","startPaneItem":{"id":"min_item","kind":"plan","title":"Plan"}}`,
		`{"schemaVersion":2,"slot":"start_pane_item","id":"b_min","startPaneItem":{"id":"b_min","kind":"task","title":"T","order":-10000,"updatedAt":0}}`,
		`{"schemaVersion":2,"slot":"start_pane_item","id":"b_max","startPaneItem":{"id":"b_max","kind":"task","title":"T","order":10000,"updatedAt":9007199254740991,"targetPath":"` + maxPath + `"}}`,
	} {
		if _, err := DecodeDocument([]byte(validRaw)); err != nil {
			t.Fatalf("expected valid startPaneItem bound %s, got %v", validRaw, err)
		}
	}

	// 3. 反例矩阵：槽位约束、路径穿越、标识符、长度、Tone 与数值范围。
	badCases := []struct {
		name string
		raw  string
	}{
		{"missing_on_start_pane_slot", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","title":"Only Title"}`},
		{"present_on_wrong_slot", `{"schemaVersion":2,"slot":"composer_chip","id":"i1","title":"x","startPaneItem":{"id":"i1","kind":"plan","title":"P"}}`},
		{"null_start_pane_item", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","title":"x","startPaneItem":null}`},
		{"non_object_start_pane_item", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":"bad"}`},
		{"unknown_inner_field", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","extra":1}}`},
		{"null_inner_field", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","badge":null}}`},
		{"missing_id", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"kind":"plan","title":"P"}}`},
		{"missing_kind", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","title":"P"}}`},
		{"missing_title", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan"}}`},
		{"bad_id_uppercase", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"BadID","kind":"plan","title":"P"}}`},
		{"bad_kind_space", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"bad kind","title":"P"}}`},
		{"title_too_long", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"` + strings.Repeat("x", MaxLabelRunes+1) + `"}}`},
		{"title_ctrl_char", "{\"schemaVersion\":2,\"slot\":\"start_pane_item\",\"id\":\"i1\",\"startPaneItem\":{\"id\":\"i1\",\"kind\":\"plan\",\"title\":\"a\\u0007b\"}}"},
		{"subtitle_too_long", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","subtitle":"` + strings.Repeat("s", MaxTooltipRunes+1) + `"}}`},
		{"badge_too_long", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","badge":"` + strings.Repeat("b", MaxLabelRunes+1) + `"}}`},
		{"bad_icon", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","icon":"BadIcon"}}`},
		{"bad_tone", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","tone":"amber"}}`},
		{"bad_target_slot_id", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","targetSlotId":"Bad/Slot"}}`},
		{"bad_action_id", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","actionId":"BadAction"}}`},
		{"bad_session_id_space", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","sessionId":"s 1"}}`},
		{"bad_session_id_slash", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","sessionId":"../s1"}}`},
		{"path_traversal_prefix", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","targetPath":"../secret.md"}}`},
		{"path_traversal_middle", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","targetPath":"review/../secret.md"}}`},
		{"path_dot_segment", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","targetPath":"./intent.md"}}`},
		{"path_absolute", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","targetPath":"/etc/passwd"}}`},
		{"path_trailing_slash", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","targetPath":"review/"}}`},
		{"path_double_slash", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","targetPath":"review//intent.md"}}`},
		{"path_backslash", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","targetPath":"review\\intent.md"}}`},
		{"path_colon_scheme", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","targetPath":"file://intent.md"}}`},
		{"path_too_long", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","targetPath":"` + strings.Repeat("a", MaxStartPanePathLen+1) + `"}}`},
		{"order_too_low", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","order":-10001}}`},
		{"order_too_high", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","order":10001}}`},
		{"order_float", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","order":1.5}}`},
		{"updated_at_negative", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","updatedAt":-1}}`},
		{"updated_at_overflow", `{"schemaVersion":2,"slot":"start_pane_item","id":"i1","startPaneItem":{"id":"i1","kind":"plan","title":"P","updatedAt":9007199254740992}}`},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeDocument([]byte(tc.raw)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}

	// 4. 直接构造 Go 结构体绕过 DecodeDocument 也必须被 Document.Validate 拦截。
	if err := (Document{
		SchemaVersion: SchemaVersion,
		Slot:          SlotStartPaneItem,
		ID:            "i1",
		Title:         "No Item",
	}).Validate(); err == nil {
		t.Fatal("expected start_pane_item without StartPaneItem to fail Validate")
	}
	if err := (Document{
		SchemaVersion: SchemaVersion,
		Slot:          SlotWelcomeLine,
		ID:            "w1",
		Title:         "Wrong Slot",
		StartPaneItem: &StartPaneItem{ID: "i1", Kind: "plan", Title: "P"},
	}).Validate(); err == nil {
		t.Fatal("expected StartPaneItem on non-start_pane_item slot to fail Validate")
	}
}

func TestUISchemaV2JSONContainsStartPaneItem(t *testing.T) {
	raw, err := os.ReadFile("ui-v2.schema.json")
	if err != nil {
		t.Fatalf("read ui-v2.schema.json: %v", err)
	}
	root, err := strictjson.Parse(raw, 32)
	if err != nil {
		t.Fatalf("ui-v2.schema.json invalid strict JSON: %v", err)
	}
	if root.Get("$defs").Get("startPaneItem") == nil {
		t.Fatal("missing $defs.startPaneItem in ui-v2.schema.json")
	}
	if !strings.Contains(string(raw), `"start_pane_item"`) {
		t.Fatal("ui-v2.schema.json missing start_pane_item enum")
	}
}
