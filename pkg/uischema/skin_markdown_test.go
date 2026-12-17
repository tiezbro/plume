// skin_markdown_test.go 验证 SkinManifest.Markdown 的 strictjson 严格解码、白名单约束与旧清单向后兼容。
package uischema

import "testing"

func TestDecodeSkinManifestMarkdownStrictValidation(t *testing.T) {
	validCases := []string{
		`{"id":"legacy-skin","name":"Legacy","light":{"bg":"#FFFFFF","fg":"#111111"}}`,
		`{"id":"airy-skin","name":"Airy","light":{"bg":"#FFFFFF","fg":"#111111"},"markdown":{"preset":"airy"}}`,
		`{"id":"codex-skin","name":"Codex","dark":{"bg":"#111111","fg":"#EEEEEE"},"markdown":{"preset":"codex","inlineStyle":"pill","inlineTintPct":6,"codeStyle":"card","lineHeightPct":162}}`,
		`{"id":"min-skin","name":"Minimal","light":{"bg":"#FFFFFF","fg":"#111111"},"markdown":{"preset":"minimal","inlineStyle":"none","inlineTintPct":0}}`,
	}
	for _, raw := range validCases {
		sm, err := DecodeSkinManifest([]byte(raw))
		if err != nil {
			t.Fatalf("期望合法清单通过解码，raw=%s err=%v", raw, err)
		}
		if sm.Markdown != nil {
			if cp := sm.Markdown.Clone(); cp.Preset != sm.Markdown.Preset {
				t.Fatalf("Clone 失败")
			}
		}
	}

	invalidCases := []struct {
		name string
		raw  string
	}{
		{"null markdown", `{"id":"s1","name":"S1","light":{"bg":"#FFFFFF"},"markdown":null}`},
		{"case variant", `{"id":"s1","name":"S1","light":{"bg":"#FFFFFF"},"Markdown":{"preset":"airy"}}`},
		{"missing preset", `{"id":"s1","name":"S1","light":{"bg":"#FFFFFF"},"markdown":{"inlineStyle":"tint"}}`},
		{"unknown field", `{"id":"s1","name":"S1","light":{"bg":"#FFFFFF"},"markdown":{"preset":"airy","extra":1}}`},
		{"bad preset", `{"id":"s1","name":"S1","light":{"bg":"#FFFFFF"},"markdown":{"preset":"fancy"}}`},
		{"float tint", `{"id":"s1","name":"S1","light":{"bg":"#FFFFFF"},"markdown":{"preset":"airy","inlineTintPct":4.5}}`},
		{"tint out of range", `{"id":"s1","name":"S1","light":{"bg":"#FFFFFF"},"markdown":{"preset":"airy","inlineTintPct":20}}`},
		{"none with nonzero tint", `{"id":"s1","name":"S1","light":{"bg":"#FFFFFF"},"markdown":{"preset":"minimal","inlineStyle":"none","inlineTintPct":4}}`},
		{"bad codeStyle", `{"id":"s1","name":"S1","light":{"bg":"#FFFFFF"},"markdown":{"preset":"airy","codeStyle":"glass"}}`},
		{"lineHeight out of range", `{"id":"s1","name":"S1","light":{"bg":"#FFFFFF"},"markdown":{"preset":"airy","lineHeightPct":120}}`},
	}
	for _, tc := range invalidCases {
		if _, err := DecodeSkinManifest([]byte(tc.raw)); err == nil {
			t.Fatalf("[%s] 期望非法清单被拒绝，raw=%s", tc.name, tc.raw)
		}
	}
}
