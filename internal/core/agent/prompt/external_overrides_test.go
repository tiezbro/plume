// external_overrides_test.go 验证 PresetStore.CustomOrOverriddenForRequest 与外部引擎用户覆写提示词导出逻辑。
package prompt

import (
	"strings"
	"testing"
)

func TestFrozenPersonaSurvivesBuiltinUpdate(t *testing.T) {
	dir := t.TempDir()
	store := NewPresetStore(dir, nil)
	original := store.ForRequest("original", "", true)
	edited := original
	edited.Guidelines += "\n- Summarize decisions first."
	if _, err := store.Save(SavePresetInput{ID: "general", Identity: edited.Identity, Guidelines: edited.Guidelines}); err != nil {
		t.Fatal(err)
	}
	external := store.ExternalUserPromptForRequest("edited", "", true, "", ToneFriendly)
	if !strings.Contains(external, edited.Guidelines) {
		t.Fatal("首次发送应带上用户编辑的准则")
	}

	// 即使内置准则改成了与用户编辑后相同的内容，续聊也应复用各自首次发送的文本。
	previous := rawGeneralGuidelines
	t.Cleanup(func() { rawGeneralGuidelines = previous })
	rawGeneralGuidelines = edited.Guidelines
	reloaded := NewPresetStore(dir, nil)
	if got := reloaded.ForRequest("original", "", false); got != original {
		t.Fatal("升级后应继续使用首句锁定的内置准则")
	}
	if got := reloaded.ExternalUserPromptForRequest("original", "", false, "", ToneFriendly); got != "" {
		t.Error("续聊时不应额外追加身份与准则")
	}
	if got := reloaded.ExternalUserPromptForRequest("fork", "edited", true, "", ToneFriendly); got != external {
		t.Error("分叉会话应沿用父会话首次发给外部引擎的准则")
	}
	if got := reloaded.ForRequest("edited", "", false); got != edited {
		t.Error("续聊时应保留用户首次发送的准则")
	}
}

func TestPresetStoreCustomOrOverriddenForRequestFiltersUnmodifiedBuiltins(t *testing.T) {
	dir := t.TempDir()
	store := NewPresetStore(dir, nil)

	// 1. 默认未修改的内置 general / coding 预设绝不导出给外部引擎。
	if p, ok := store.CustomOrOverriddenForRequest("sess_gen", "", true); ok || p != (Persona{}) {
		t.Fatalf("unmodified builtin general must not be exported, got (%+v, %v)", p, ok)
	}
	if err := store.Select("coding"); err != nil {
		t.Fatalf("Select coding failed: %v", err)
	}
	if p, ok := store.CustomOrOverriddenForRequest("sess_code", "", true); ok || p != (Persona{}) {
		t.Fatalf("unmodified builtin coding must not be exported, got (%+v, %v)", p, ok)
	}

	// 2. 覆写内置预设后，新会话导出覆写内容；旧会话保持首句锁定不漂移。
	baseCoding, _ := BuiltinPersona("coding")
	if _, err := store.Save(SavePresetInput{
		ID:         "coding",
		Identity:   "You are a strict systems engineer.",
		Guidelines: baseCoding.Guidelines + "\n- Prefer zero allocations",
	}); err != nil {
		t.Fatalf("override coding failed: %v", err)
	}
	if p, ok := store.CustomOrOverriddenForRequest("sess_code", "", true); ok {
		t.Fatalf("already-frozen unmodified session must stay excluded after global override, got %+v", p)
	}
	overridden, ok := store.CustomOrOverriddenForRequest("sess_ov", "", true)
	if !ok || overridden.Identity != "You are a strict systems engineer." {
		t.Fatalf("overridden builtin must be exported, got (%+v, %v)", overridden, ok)
	}
	// 子会话继承覆写预设。
	if child, ok := store.CustomOrOverriddenForRequest("sess_ov_child", "sess_ov", true); !ok || child.Identity != overridden.Identity {
		t.Fatalf("child session should inherit overridden builtin, got (%+v, %v)", child, ok)
	}
	// 子会话继承未修改内置预设时同样不导出。
	if child, ok := store.CustomOrOverriddenForRequest("sess_gen_child", "sess_gen", true); ok || child != (Persona{}) {
		t.Fatalf("child of unmodified builtin must not be exported, got (%+v, %v)", child, ok)
	}

	// 3. 重置内置预设后，新会话不再导出；已冻结的旧会话仍保留覆写，且重启重建 Store 后从磁盘正确还原。
	if err := store.Reset("coding"); err != nil {
		t.Fatalf("Reset coding failed: %v", err)
	}
	if p, ok := store.CustomOrOverriddenForRequest("sess_after_reset", "", false); ok || p != (Persona{}) {
		t.Fatalf("reset builtin must not be exported for new session, got (%+v, %v)", p, ok)
	}

	// 4. 新建用户自定义预设并选中，导出该预设并经磁盘冷重加载保持一致。
	created, err := store.Save(SavePresetInput{
		Name:       "Reviewer",
		Identity:   "You are a security reviewer.",
		Guidelines: "- Verify trust boundaries first",
	})
	if err != nil {
		t.Fatalf("save custom preset failed: %v", err)
	}
	if err := store.Select(created.ID); err != nil {
		t.Fatalf("select custom preset failed: %v", err)
	}
	customP, ok := store.CustomOrOverriddenForRequest("sess_custom", "", true)
	if !ok || customP.Identity != "You are a security reviewer." {
		t.Fatalf("custom preset must be exported, got (%+v, %v)", customP, ok)
	}

	// 重建冷存储模拟应用重启，核验磁盘 personas/*.json 还原 custom / overridden / unmodified 三种状态。
	reloaded := NewPresetStore(dir, nil)
	if p, ok := reloaded.CustomOrOverriddenForRequest("sess_gen", "", false); ok || p != (Persona{}) {
		t.Fatalf("reloaded unmodified builtin session must remain excluded, got (%+v, %v)", p, ok)
	}
	if p, ok := reloaded.CustomOrOverriddenForRequest("sess_ov", "", false); !ok || p.Identity != "You are a strict systems engineer." {
		t.Fatalf("reloaded overridden builtin session must be exported, got (%+v, %v)", p, ok)
	}
	if p, ok := reloaded.CustomOrOverriddenForRequest("sess_custom", "", false); !ok || p.Identity != "You are a security reviewer." {
		t.Fatalf("reloaded custom preset session must be exported, got (%+v, %v)", p, ok)
	}
}

func TestExternalUserPromptExportsOnlyCustomOverridesInstructionsAndNonDefaultTone(t *testing.T) {
	dir := t.TempDir()
	store := NewPresetStore(dir, nil)

	// 默认内置预设 + 无自定义指令 + 默认 friendly 语气 -> 完全为空，不向外部引擎重复灌入内置提示词。
	if got := store.ExternalUserPromptForRequest("sess_default", "", true, "   ", ToneFriendly); got != "" {
		t.Fatalf("expected empty external prompt for default builtin + friendly tone, got %q", got)
	}
	if got := store.ExternalUserPromptForRequest("sess_default", "", true, "", ""); got != "" {
		t.Fatalf("expected empty external prompt for empty tone, got %q", got)
	}

	// 仅自定义指令 + 非默认语气（内置预设未改动）：仅导出指令与语气，不含内置 general 身份文本。
	baseGen, _ := BuiltinPersona("general")
	gotInstTone := store.ExternalUserPromptForRequest("sess_inst", "", false, "Always answer in Chinese.", ToneConcise)
	if !strings.Contains(gotInstTone, "<global_user_instructions>") ||
		!strings.Contains(gotInstTone, "Always answer in Chinese.") ||
		!strings.Contains(gotInstTone, "extremely concise") {
		t.Fatalf("expected custom instructions and concise tone, got %q", gotInstTone)
	}
	if strings.Contains(gotInstTone, "<user_persona>") || strings.Contains(gotInstTone, baseGen.Identity) {
		t.Fatalf("unmodified builtin general must not leak into external prompt, got %q", gotInstTone)
	}

	// 自定义预设 + 自定义指令 + professional 语气：三者按序全部导出。
	created, err := store.Save(SavePresetInput{
		Name:       "Kernel Dev",
		Identity:   "You specialize in microkernel design.",
		Guidelines: "- Keep core minimal",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Select(created.ID); err != nil {
		t.Fatal(err)
	}
	full := store.ExternalUserPromptForRequest("sess_full", "", true, "Run targeted tests.", ToneProfessional)
	for _, want := range []string{
		"<user_persona>",
		"You specialize in microkernel design.",
		"- Keep core minimal",
		"<global_user_instructions>",
		"Run targeted tests.",
		"neutral, professional, matter-of-fact",
	} {
		if !strings.Contains(full, want) {
			t.Fatalf("expected %q in external prompt, got:\n%s", want, full)
		}
	}

	// nil PresetStore 安全退化：仅导出自定义指令与非默认语气，不 panic。
	var nilStore *PresetStore
	if _, ok := nilStore.CustomOrOverriddenForRequest("s1", "", true); ok {
		t.Fatal("nil PresetStore must return false")
	}
	if got := nilStore.ExternalUserPromptForRequest("s1", "", false, "Keep diffs small.", ToneCandid); !strings.Contains(got, "Keep diffs small.") || !strings.Contains(got, "candid") {
		t.Fatalf("nil PresetStore should still export custom instructions and non-default tone, got %q", got)
	}
}
