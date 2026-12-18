package uischema

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

func TestSchemaV2JSONFileValid(t *testing.T) {
	raw, err := os.ReadFile("ui-v2.schema.json")
	if err != nil {
		t.Fatalf("read ui-v2.schema.json failed: %v", err)
	}
	root, err := strictjson.Parse(raw, 32)
	if err != nil {
		t.Fatalf("ui-v2.schema.json is not valid strict JSON: %v", err)
	}
	props := root.Get("properties")
	if props == nil {
		t.Fatal("missing properties in ui-v2.schema.json")
	}
	sv := props.Get("schemaVersion")
	if sv == nil {
		t.Fatal("missing schemaVersion property")
	}
	c, err := sv.Get("const").AsInt64()
	if err != nil || c != SchemaVersion {
		t.Fatalf("unexpected schemaVersion const: %v (err=%v)", c, err)
	}
}

func TestDecodeDocumentAllNativeSlotsAndNodes(t *testing.T) {
	// 覆盖全部 12 类原生节点的综合嵌套文档。
	raw := `{
		"schemaVersion": 2,
		"slot": "native_settings",
		"id": "jira_cfg",
		"title": "Jira 连接配置",
		"subtitle": "凭据经宿主插件保险库加密保存",
		"priority": 10,
		"badge": "已连接",
		"icon": "plug",
		"tooltip": "点击配置连接参数",
		"nodes": [
			{"kind": "callout", "title": "提示", "text": "请使用只读 API Token", "tone": "info", "icon": "info", "children": [
				{"kind": "text", "text": "文档地址", "href": "https://example.com/docs", "muted": true}
			]},
			{"kind": "row", "gap": 8, "align": "center", "wrap": true, "children": [
				{"kind": "badge", "text": "v2", "tone": "success", "icon": "check"},
				{"kind": "kv", "key": "站点", "value": "jira.example.com", "mono": true, "href": "https://jira.example.com"}
			]},
			{"kind": "divider", "label": "连接参数"},
			{"kind": "stack", "gap": 6, "align": "stretch", "children": [
				{"kind": "input", "id": "base_url", "label": "服务地址", "value": "https://jira.example.com", "placeholder": "https://...", "required": true},
				{"kind": "input", "id": "api_token", "label": "API 令牌", "secret": true, "required": true},
				{"kind": "toggle", "id": "auto_sync", "label": "自动同步", "value": false},
				{"kind": "select", "id": "scope", "label": "拉取范围", "value": "assigned", "options": [
					{"id": "assigned", "label": "指派给我"},
					{"id": "all", "label": "全部项目"}
				]},
				{"kind": "progress", "label": "索引进度", "value": 64, "max": 100, "tone": "info"}
			]},
			{"kind": "row", "gap": 8, "align": "end", "children": [
				{"kind": "button", "id": "reset", "label": "重置", "style": "ghost"},
				{"kind": "button", "id": "save", "label": "保存", "style": "primary", "requiresGesture": true}
			]}
		]
	}`

	doc, err := DecodeDocument([]byte(raw))
	if err != nil {
		t.Fatalf("DecodeDocument golden failed: %v", err)
	}
	if doc.SchemaVersion != 2 || doc.Slot != SlotNativeSettings || len(doc.Nodes) != 5 {
		t.Fatalf("unexpected decoded document: %+v", doc)
	}
	if doc.Nodes[3].Children[2].Kind != NodeToggle {
		t.Fatalf("expected toggle node, got %+v", doc.Nodes[3].Children[2])
	}
	if bv, ok := doc.Nodes[3].Children[2].BoolValue(); !ok || bv {
		t.Fatalf("expected toggle value=false, got (%v, %v)", bv, ok)
	}
	if sv, ok := doc.Nodes[3].Children[1].StringValue(); !ok || sv != "" {
		t.Fatalf("expected omitted input value default empty string, got (%q, %v)", sv, ok)
	}
	if nv, ok := doc.Nodes[3].Children[4].NumberValue(); !ok || nv != 64 {
		t.Fatalf("expected progress value 64, got (%v, %v)", nv, ok)
	}

	// 验证深拷贝不会互相污染。
	cp := doc.Clone()
	cp.Nodes[3].Children[3].Options[0].Label = "已修改"
	if doc.Nodes[3].Children[3].Options[0].Label == "已修改" {
		t.Fatal("Document.Clone shared Options slice with original")
	}

	// 验证 environment_section 支持 position，以及其余全部原生轻槽位可作为最小文档解码。
	nativeSlots := []SlotKind{
		SlotComposerItem, SlotComposerChip, SlotComposerAbove, SlotSessionToolbar,
		SlotTurnFooter, SlotReplyAction, SlotEnvSection, SlotSessionMark,
		SlotWelcomeLine, SlotComposerHint, SlotDeleteNote,
	}
	for _, slot := range nativeSlots {
		d := Document{
			SchemaVersion: SchemaVersion,
			Slot:          slot,
			ID:            "slot_doc",
			Title:         "状态",
		}
		if slot == SlotEnvSection {
			d.Position = EnvPositionBeforeTools
		}
		data, err := json.Marshal(d)
		if err != nil {
			t.Fatalf("marshal %s failed: %v", slot, err)
		}
		decoded, err := DecodeDocument(data)
		if err != nil {
			t.Fatalf("DecodeDocument %s failed: %v", slot, err)
		}
		if decoded.Slot != slot {
			t.Fatalf("slot mismatch: got %q want %q", decoded.Slot, slot)
		}
	}
}

func TestDecodeDocumentRejectsV1AndInvalidCases(t *testing.T) {
	// 构造深度 = 9（超 MaxNodeDepth = 8）的合法 JSON 节点树。
	deepNodes := `{"kind":"text","text":"leaf"}`
	for i := 0; i < MaxNodeDepth; i++ {
		deepNodes = `{"kind":"stack","children":[` + deepNodes + `]}`
	}
	deepDoc := `{"schemaVersion":2,"slot":"environment_section","id":"deep","title":"深","nodes":[` + deepNodes + `]}`

	// 构造恰好深度 = 8 的文档，确认边界允许。
	okDeepNodes := `{"kind":"text","text":"leaf"}`
	for i := 0; i < MaxNodeDepth-1; i++ {
		okDeepNodes = `{"kind":"stack","children":[` + okDeepNodes + `]}`
	}
	okDeepDoc := `{"schemaVersion":2,"slot":"environment_section","id":"ok_deep","title":"边界","nodes":[` + okDeepNodes + `]}`
	if _, err := DecodeDocument([]byte(okDeepDoc)); err != nil {
		t.Fatalf("depth %d should be valid, got error: %v", MaxNodeDepth, err)
	}

	// 构造总节点数 = 128（合法）与 129（拒绝）。
	node128 := make([]string, MaxNodes)
	for i := range node128 {
		node128[i] = `{"kind":"divider"}`
	}
	okCountDoc := `{"schemaVersion":2,"slot":"environment_section","id":"n128","title":"上限","nodes":[` + strings.Join(node128, ",") + `]}`
	if _, err := DecodeDocument([]byte(okCountDoc)); err != nil {
		t.Fatalf("count %d should be valid, got error: %v", MaxNodes, err)
	}
	tooManyDoc := `{"schemaVersion":2,"slot":"environment_section","id":"n129","title":"超限","nodes":[` + strings.Join(append(node128, `{"kind":"divider"}`), ",") + `]}`

	cases := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"reject_schema_v1", `{"schemaVersion":1,"slot":"composer_chip","id":"old","title":"旧版"}`},
		{"reject_schema_v3", `{"schemaVersion":3,"slot":"composer_chip","id":"future","title":"新版"}`},
		{"reject_v1_kind_field", `{"schemaVersion":2,"kind":"card","slot":"composer_chip","id":"old","title":"旧"}`},
		{"reject_html_slot_in_doc", `{"schemaVersion":2,"slot":"panel","id":"p1","title":"面板"}`},
		{"reject_unknown_slot", `{"schemaVersion":2,"slot":"sidebar","id":"p1","title":"未知"}`},
		{"reject_legacy_env_section", `{"schemaVersion":2,"slot":"env_section","id":"es","title":"旧槽位"}`},
		{"too_large", `{"schemaVersion":2,"slot":"welcome_line","id":"big","title":"大","nodes":[{"kind":"text","text":"` + strings.Repeat("a", MaxDocumentBytes) + `"}]}`},
		{"invalid_utf8", "{\"schemaVersion\":2,\"slot\":\"welcome_line\",\"id\":\"u\",\"title\":\"\xff\"}"},
		{"duplicate_key", `{"schemaVersion":2,"schemaVersion":2,"slot":"welcome_line","id":"u","title":"x"}`},
		{"trailing_value", `{"schemaVersion":2,"slot":"welcome_line","id":"u","title":"x"}{}`},
		{"unknown_field", `{"schemaVersion":2,"slot":"welcome_line","id":"u","title":"x","extra":true}`},
		{"null_field", `{"schemaVersion":2,"slot":"welcome_line","id":"u","title":"x","nodes":null}`},
		{"position_on_non_env_slot", `{"schemaVersion":2,"slot":"turn_footer","id":"tf","title":"尾","position":"top"}`},
		{"invalid_env_position", `{"schemaVersion":2,"slot":"environment_section","id":"es","title":"环","position":"left"}`},
		{"empty_content_doc", `{"schemaVersion":2,"slot":"composer_chip","id":"empty"}`},
		{"native_settings_without_nodes", `{"schemaVersion":2,"slot":"native_settings","id":"ns","title":"设置"}`},
		{"control_char_in_title", `{"schemaVersion":2,"slot":"welcome_line","id":"c","title":"bad\u0007title"}`},
		{"exceed_node_depth", deepDoc},
		{"exceed_max_nodes", tooManyDoc},
		{"duplicate_control_id_nested", `{"schemaVersion":2,"slot":"native_settings","id":"dup","title":"重复","nodes":[{"kind":"input","id":"same","label":"A"},{"kind":"stack","children":[{"kind":"toggle","id":"same","label":"B","value":true}]}]}`},
		{"unsafe_href_javascript", `{"schemaVersion":2,"slot":"turn_footer","id":"xss","title":"t","nodes":[{"kind":"text","text":"click","href":"javascript:alert(1)"}]}`},
		{"unsafe_href_data", `{"schemaVersion":2,"slot":"turn_footer","id":"xss2","title":"t","nodes":[{"kind":"button","id":"go","label":"go","href":"data:text/html,<h1>x</h1>"}]}`},
		{"unsafe_href_file", `{"schemaVersion":2,"slot":"turn_footer","id":"xss3","title":"t","nodes":[{"kind":"kv","key":"k","value":"v","href":"file:///etc/passwd"}]}`},
		{"cross_kind_field_text_id", `{"schemaVersion":2,"slot":"turn_footer","id":"ck","title":"t","nodes":[{"kind":"text","id":"bad","text":"hi"}]}`},
		{"select_value_not_in_options", `{"schemaVersion":2,"slot":"native_settings","id":"sel","title":"s","nodes":[{"kind":"select","id":"m","label":"M","value":"missing","options":[{"id":"a","label":"A"}]}]}`},
		{"progress_out_of_range", `{"schemaVersion":2,"slot":"composer_above","id":"pr","title":"p","nodes":[{"kind":"progress","value":120,"max":100}]}`},
		{"progress_zero_max", `{"schemaVersion":2,"slot":"composer_above","id":"pr0","title":"p","nodes":[{"kind":"progress","value":0,"max":0}]}`},
		{"empty_row_children", `{"schemaVersion":2,"slot":"composer_above","id":"er","title":"r","nodes":[{"kind":"row","children":[]}]}`},
		{"callout_without_content", `{"schemaVersion":2,"slot":"composer_above","id":"co","title":"c","nodes":[{"kind":"callout","title":"空"}]}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeDocument([]byte(tc.raw)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestDocumentValidateRejectsStructBypass(t *testing.T) {
	// 直接构造 Go 结构体也必须拒绝 schemaVersion=1、跨类字段与危险 URI。
	if err := (Document{SchemaVersion: 1, Slot: SlotComposerChip, ID: "a", Title: "A"}).Validate(); err == nil {
		t.Fatal("expected schemaVersion=1 struct to fail Validate")
	}
	if err := (Document{
		SchemaVersion: SchemaVersion,
		Slot:          SlotTurnFooter,
		ID:            "a",
		Title:         "A",
		Nodes:         []Node{{Kind: NodeText, Text: "hi", Required: true}},
	}).Validate(); err == nil {
		t.Fatal("expected disallowed cross-kind field on struct to fail Validate")
	}
	if err := (Document{
		SchemaVersion: SchemaVersion,
		Slot:          SlotComposerAbove,
		ID:            "p",
		Title:         "进度",
		Nodes:         []Node{{Kind: NodeProgress, Indeterminate: true}},
	}).Validate(); err != nil {
		t.Fatalf("indeterminate progress should pass Validate: %v", err)
	}
}

func TestDecodeAndValidateActionEvent(t *testing.T) {
	doc := Document{
		SchemaVersion: SchemaVersion,
		Slot:          SlotNativeSettings,
		ID:            "cfg",
		Title:         "配置",
		Nodes: []Node{
			{
				Kind: NodeStack,
				Children: []Node{
					{Kind: NodeInput, ID: "name", Label: "名称", Required: true, Value: "init"},
					{Kind: NodeToggle, ID: "enabled", Label: "启用", Value: false},
					{Kind: NodeSelect, ID: "mode", Label: "模式", Value: "fast", Options: []Option{
						{ID: "fast", Label: "快"},
						{ID: "safe", Label: "稳"},
					}},
				},
			},
			{
				Kind: NodeRow,
				Children: []Node{
					{Kind: NodeButton, ID: "submit", Label: "提交", Style: StylePrimary, RequiresGesture: true},
					{Kind: NodeButton, ID: "disabled_btn", Label: "禁用", Disabled: true},
				},
			},
		},
	}

	rawEv := `{"documentId":"cfg","slot":"native_settings","revision":2,"actionId":"submit","gestureToken":"gt:click-001","values":{"name":"plume","enabled":false,"mode":"safe"}}`
	ev, err := DecodeActionEvent([]byte(rawEv))
	if err != nil {
		t.Fatalf("DecodeActionEvent valid failed: %v", err)
	}
	if ev.Slot != SlotNativeSettings || ev.GestureToken != "gt:click-001" {
		t.Fatalf("unexpected decoded ActionEvent: %+v", ev)
	}
	if err := ValidateAction(doc, ev); err != nil {
		t.Fatalf("ValidateAction valid failed: %v", err)
	}

	// 验证 nil Values 序列化为 {} 而非 null。
	chipDoc := Document{SchemaVersion: SchemaVersion, Slot: SlotComposerChip, ID: "quick_chip", Title: "快捷"}
	chipEv := ActionEvent{DocumentID: "quick_chip", Slot: SlotComposerChip, Revision: 1, ActionID: "quick_chip"}
	if err := ValidateAction(chipDoc, chipEv); err != nil {
		t.Fatalf("chip self-action should succeed: %v", err)
	}
	marshaled, err := json.Marshal(chipEv)
	if err != nil {
		t.Fatalf("Marshal ActionEvent failed: %v", err)
	}
	if !strings.Contains(string(marshaled), `"values":{}`) {
		t.Fatalf("expected empty values object {}, got %s", string(marshaled))
	}

	badEvents := []struct {
		name string
		ev   ActionEvent
	}{
		{"wrong_slot", ActionEvent{DocumentID: "cfg", Slot: SlotEnvSection, Revision: 2, ActionID: "submit", GestureToken: "gt:1", Values: ev.Values}},
		{"missing_gesture_for_button", ActionEvent{DocumentID: "cfg", Slot: SlotNativeSettings, Revision: 2, ActionID: "submit", Values: ev.Values}},
		{"disabled_button", ActionEvent{DocumentID: "cfg", Slot: SlotNativeSettings, Revision: 2, ActionID: "disabled_btn", Values: ev.Values}},
		{"unknown_action", ActionEvent{DocumentID: "cfg", Slot: SlotNativeSettings, Revision: 2, ActionID: "name", Values: ev.Values}},
		{"zero_revision", ActionEvent{DocumentID: "cfg", Slot: SlotNativeSettings, Revision: 0, ActionID: "submit", GestureToken: "gt:1", Values: ev.Values}},
		{"missing_field", ActionEvent{DocumentID: "cfg", Slot: SlotNativeSettings, Revision: 2, ActionID: "submit", GestureToken: "gt:1", Values: map[string]json.RawMessage{
			"name": json.RawMessage(`"ok"`), "enabled": json.RawMessage(`false`),
		}}},
		{"blank_required_input", ActionEvent{DocumentID: "cfg", Slot: SlotNativeSettings, Revision: 2, ActionID: "submit", GestureToken: "gt:1", Values: map[string]json.RawMessage{
			"name": json.RawMessage(`"  \t\n "`), "enabled": json.RawMessage(`false`), "mode": json.RawMessage(`"fast"`),
		}}},
		{"wrong_toggle_type", ActionEvent{DocumentID: "cfg", Slot: SlotNativeSettings, Revision: 2, ActionID: "submit", GestureToken: "gt:1", Values: map[string]json.RawMessage{
			"name": json.RawMessage(`"ok"`), "enabled": json.RawMessage(`"false"`), "mode": json.RawMessage(`"fast"`),
		}}},
		{"unknown_select_option", ActionEvent{DocumentID: "cfg", Slot: SlotNativeSettings, Revision: 2, ActionID: "submit", GestureToken: "gt:1", Values: map[string]json.RawMessage{
			"name": json.RawMessage(`"ok"`), "enabled": json.RawMessage(`false`), "mode": json.RawMessage(`"unknown"`),
		}}},
	}
	for _, tc := range badEvents {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateAction(doc, tc.ev); err == nil {
				t.Fatalf("expected ValidateAction error for %s", tc.name)
			}
		})
	}

	// DecodeActionEvent 必须拒绝缺失 slot、HTML slot、未知字段与非法 gestureToken。
	badRawEvents := []string{
		`{"documentId":"cfg","revision":1,"actionId":"submit","values":{}}`,
		`{"documentId":"cfg","slot":"panel","revision":1,"actionId":"submit","values":{}}`,
		`{"documentId":"cfg","slot":"composer_chip","revision":1,"actionId":"ok","values":{},"extra":1}`,
		`{"documentId":"cfg","slot":"composer_chip","revision":1,"actionId":"ok","values":{},"gestureToken":"bad token"}`,
	}
	for i, raw := range badRawEvents {
		if _, err := DecodeActionEvent([]byte(raw)); err == nil {
			t.Fatalf("badRawEvents[%d] expected error, got nil", i)
		}
	}
}

func TestSessionMarkSpecDecodeCloneAndValidation(t *testing.T) {
	// 1. 仅携带 sessionMark 的 session_mark 文档（含 row:<sessionID> ID 与全字段）应通过严格解码并深拷贝。
	raw := `{
		"schemaVersion": 2,
		"slot": "session_mark",
		"id": "row:550e8400-e29b-41d4-a716-446655440000",
		"sessionMark": {
			"tone": "warning",
			"pillText": "01:43",
			"pillIcon": "check",
			"pillTooltip": "等待审批",
			"pillMono": true,
			"trailingIcon": "circle-help",
			"trailingTooltip": "等待审批确认",
			"hideLeadingStatus": true,
			"hideUpdatedAt": true,
			"hideDefaultBadges": true,
			"refreshAfterMs": 1000
		}
	}`
	doc, err := DecodeDocument([]byte(raw))
	if err != nil {
		t.Fatalf("DecodeDocument sessionMark valid failed: %v", err)
	}
	if doc.SessionMark == nil || doc.SessionMark.Tone != ToneWarning || doc.SessionMark.PillText != "01:43" ||
		doc.SessionMark.PillIcon != "check" || doc.SessionMark.PillTooltip != "等待审批" || !doc.SessionMark.PillMono ||
		doc.SessionMark.TrailingIcon != "circle-help" || doc.SessionMark.TrailingTooltip != "等待审批确认" ||
		!doc.SessionMark.HideLeadingStatus || !doc.SessionMark.HideUpdatedAt || !doc.SessionMark.HideDefaultBadges ||
		doc.SessionMark.RefreshAfterMs != 1000 {
		t.Fatalf("unexpected decoded sessionMark: %+v", doc.SessionMark)
	}

	// Clone 必须深拷贝 SessionMark 指针。
	cp := doc.Clone()
	cp.SessionMark.PillText = "mutated"
	if doc.SessionMark.PillText != "01:43" {
		t.Fatal("Document.Clone must deep-copy SessionMark pointer")
	}

	// 边界值 refreshAfterMs = 0 与 MaxSessionMarkRefreshMs 均合法，空 sessionMark 对象也可通过非空校验。
	for _, bound := range []string{
		`{"schemaVersion":2,"slot":"session_mark","id":"row:s-min","sessionMark":{"refreshAfterMs":0}}`,
		`{"schemaVersion":2,"slot":"session_mark","id":"row:s-max","sessionMark":{"tone":"success","refreshAfterMs":86400000}}`,
		`{"schemaVersion":2,"slot":"session_mark","id":"mark_plain","sessionMark":{}}`,
	} {
		if _, err := DecodeDocument([]byte(bound)); err != nil {
			t.Fatalf("expected valid sessionMark bound %s, got %v", bound, err)
		}
	}

	// 2. 拒绝非法槽位、null、未知字段、非法枚举/图标/字符与越界 refreshAfterMs。
	badCases := []struct {
		name string
		raw  string
	}{
		{"wrong_slot", `{"schemaVersion":2,"slot":"composer_chip","id":"chip_1","title":"x","sessionMark":{"tone":"info"}}`},
		{"row_id_on_non_session_mark", `{"schemaVersion":2,"slot":"composer_chip","id":"row:s1","title":"x"}`},
		{"empty_row_id_suffix", `{"schemaVersion":2,"slot":"session_mark","id":"row:","sessionMark":{"tone":"info"}}`},
		{"row_id_with_space", `{"schemaVersion":2,"slot":"session_mark","id":"row:s 1","sessionMark":{"tone":"info"}}`},
		{"null_session_mark", `{"schemaVersion":2,"slot":"session_mark","id":"row:s1","title":"x","sessionMark":null}`},
		{"non_object_session_mark", `{"schemaVersion":2,"slot":"session_mark","id":"row:s1","sessionMark":"bad"}`},
		{"null_inner_field", `{"schemaVersion":2,"slot":"session_mark","id":"row:s1","sessionMark":{"tone":null}}`},
		{"unknown_inner_field", `{"schemaVersion":2,"slot":"session_mark","id":"row:s1","sessionMark":{"extra":true}}`},
		{"invalid_tone", `{"schemaVersion":2,"slot":"session_mark","id":"row:s1","sessionMark":{"tone":"amber"}}`},
		{"invalid_pill_text_ctrl", "{\"schemaVersion\":2,\"slot\":\"session_mark\",\"id\":\"row:s1\",\"sessionMark\":{\"pillText\":\"a\\u0007b\"}}"},
		{"pill_text_too_long", `{"schemaVersion":2,"slot":"session_mark","id":"row:s1","sessionMark":{"pillText":"` + strings.Repeat("x", MaxLabelRunes+1) + `"}}`},
		{"invalid_pill_icon", `{"schemaVersion":2,"slot":"session_mark","id":"row:s1","sessionMark":{"pillIcon":"BadIcon"}}`},
		{"pill_tooltip_too_long", `{"schemaVersion":2,"slot":"session_mark","id":"row:s1","sessionMark":{"pillTooltip":"` + strings.Repeat("x", MaxTooltipRunes+1) + `"}}`},
		{"invalid_trailing_icon", `{"schemaVersion":2,"slot":"session_mark","id":"row:s1","sessionMark":{"trailingIcon":"../evil"}}`},
		{"trailing_tooltip_too_long", `{"schemaVersion":2,"slot":"session_mark","id":"row:s1","sessionMark":{"trailingTooltip":"` + strings.Repeat("x", MaxTooltipRunes+1) + `"}}`},
		{"negative_refresh_ms", `{"schemaVersion":2,"slot":"session_mark","id":"row:s1","sessionMark":{"refreshAfterMs":-1}}`},
		{"overflow_refresh_ms", `{"schemaVersion":2,"slot":"session_mark","id":"row:s1","sessionMark":{"refreshAfterMs":86400001}}`},
		{"float_refresh_ms", `{"schemaVersion":2,"slot":"session_mark","id":"row:s1","sessionMark":{"refreshAfterMs":12.5}}`},
		{"non_bool_pill_mono", `{"schemaVersion":2,"slot":"session_mark","id":"row:s1","sessionMark":{"pillMono":"yes"}}`},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeDocument([]byte(tc.raw)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}

	// 3. 直接构造 Go 结构体绕过 DecodeDocument 也必须被 Document.Validate() 拦截。
	if err := (Document{
		SchemaVersion: SchemaVersion,
		Slot:          SlotWelcomeLine,
		ID:            "w1",
		Title:         "t",
		SessionMark:   &SessionMarkSpec{Tone: ToneInfo},
	}).Validate(); err == nil {
		t.Fatal("expected struct with SessionMark on non-session_mark slot to fail Validate")
	}
	if err := (Document{
		SchemaVersion: SchemaVersion,
		Slot:          SlotSessionMark,
		ID:            "row:s1",
		SessionMark:   &SessionMarkSpec{RefreshAfterMs: MaxSessionMarkRefreshMs + 1},
	}).Validate(); err == nil {
		t.Fatal("expected struct with out-of-range RefreshAfterMs to fail Validate")
	}
}

func TestRejectLegacyEnvSectionSlot(t *testing.T) {
	// 确认线协议槽位名已统一为 environment_section，且旧名 env_section 零兼容直接拒绝。
	if SlotEnvSection != "environment_section" {
		t.Fatalf("SlotEnvSection wire value = %q, want %q", SlotEnvSection, "environment_section")
	}
	legacy := SlotKind("env_section")
	if legacy.Valid() || legacy.IsNativeSlot() || legacy.IsHTMLSurface() {
		t.Fatalf("legacy slot %q must not be accepted as a valid slot", legacy)
	}

	validRaw := `{"schemaVersion":2,"slot":"environment_section","id":"es","title":"环境","position":"after_tools"}`
	doc, err := DecodeDocument([]byte(validRaw))
	if err != nil {
		t.Fatalf("DecodeDocument environment_section failed: %v", err)
	}
	if doc.Slot != SlotEnvSection || doc.Position != EnvPositionAfterTools {
		t.Fatalf("unexpected decoded environment_section doc: %+v", doc)
	}

	rejectedDocs := []struct {
		name string
		raw  string
	}{
		{"legacy_env_section_minimal", `{"schemaVersion":2,"slot":"env_section","id":"es","title":"旧槽位"}`},
		{"legacy_env_section_with_position", `{"schemaVersion":2,"slot":"env_section","id":"es","title":"旧槽位","position":"top"}`},
	}
	for _, tc := range rejectedDocs {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeDocument([]byte(tc.raw)); err == nil {
				t.Fatalf("DecodeDocument must reject %s", tc.name)
			}
		})
	}

	if err := (Document{
		SchemaVersion: SchemaVersion,
		Slot:          legacy,
		ID:            "es",
		Title:         "旧槽位",
		Position:      EnvPositionTop,
	}).Validate(); err == nil {
		t.Fatal("Document.Validate must reject legacy env_section slot")
	}

	legacyActionRaw := `{"documentId":"es","slot":"env_section","revision":1,"actionId":"refresh","values":{}}`
	if _, err := DecodeActionEvent([]byte(legacyActionRaw)); err == nil {
		t.Fatal("DecodeActionEvent must reject legacy env_section slot")
	}

	posErr := (Document{
		SchemaVersion: SchemaVersion,
		Slot:          SlotTurnFooter,
		ID:            "tf",
		Title:         "尾",
		Position:      EnvPositionTop,
	}).Validate()
	if posErr == nil || !strings.Contains(posErr.Error(), "environment_section") {
		t.Fatalf("expected position error referencing environment_section, got %v", posErr)
	}
}
