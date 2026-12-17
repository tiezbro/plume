package pluginapi

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

func TestV22CapabilitiesSettingsNavGroupAndShortcutScope(t *testing.T) {
	for _, cap := range []Capability{
		CapEngineList, CapGlobalShortcut, CapScreenCapture, CapScreenPin, CapClipboardWrite, CapFilesExport,
	} {
		if !ValidCapability(cap) {
			t.Fatalf("expected v2.2 capability %q to be valid", cap)
		}
	}

	raw := `{
		"manifestVersion": 2,
		"id": "com.example.capture",
		"version": "0.1.0",
		"displayName": "Capture",
		"api": {"major": 2, "minMinor": 2, "maxMinor": 2},
		"runtime": "native-bin",
		"artifacts": {
			"darwin-arm64": {"path": "bin/darwin-arm64/plugin", "sha256": "` + strings.Repeat("a", 64) + `"}
		},
		"activation": {"mode": "onStartup", "reason": "global hotkey"},
		"capabilities": [
			{"name": "engine.list"},
			{"name": "global.shortcut"},
			{"name": "screen.capture"},
			{"name": "screen.pin"},
			{"name": "clipboard.write"},
			{"name": "files.export"}
		],
		"uiSlots": [
			{"kind": "native_settings", "id": "settings", "title": "Capture", "icon": "camera", "settingsNavGroup": "agent", "order": 70},
			{"kind": "general_settings", "id": "general-prefs", "title": "Quick Toggle", "icon": "git-fork", "order": 30},
			{"kind": "composer_item", "id": "trigger", "icon": "camera"}
		]
	}`
	m, err := ParseManifest([]byte(raw))
	if err != nil {
		t.Fatalf("ParseManifest v2.2 failed: %v", err)
	}
	if m.UISlots[0].SettingsNavGroup != SettingsNavAgent {
		t.Fatalf("unexpected settingsNavGroup: %q", m.UISlots[0].SettingsNavGroup)
	}
	if m.UISlots[1].Kind != UISlotGeneralSettings {
		t.Fatalf("unexpected general_settings slot: %+v", m.UISlots[1])
	}

	badSlot := strings.Replace(raw, `"kind": "native_settings"`, `"kind": "composer_chip"`, 1)
	if _, err := ParseManifest([]byte(badSlot)); err == nil {
		t.Fatal("expected settingsNavGroup on non-settings slot to fail")
	}

	badGeneralNav := strings.Replace(raw, `"kind": "native_settings"`, `"kind": "general_settings"`, 1)
	if _, err := ParseManifest([]byte(badGeneralNav)); err == nil {
		t.Fatal("expected settingsNavGroup on general_settings slot to fail")
	}

	badGroup := strings.Replace(raw, `"settingsNavGroup": "agent"`, `"settingsNavGroup": "unknown"`, 1)
	if _, err := ParseManifest([]byte(badGroup)); err == nil {
		t.Fatal("expected invalid settingsNavGroup to fail")
	}

	syncRaw, err := json.Marshal(StateSyncBody{
		Scope: StateScopeShortcut,
		Data:  json.RawMessage(`{"id":"capture","accelerator":"Alt+A","gestureToken":"tok-1"}`),
	})
	if err != nil {
		t.Fatalf("marshal state.sync: %v", err)
	}
	body, err := DecodeStateSyncBody(syncRaw)
	if err != nil || body.Scope != StateScopeShortcut {
		t.Fatalf("DecodeStateSyncBody shortcut failed: body=%+v err=%v", body, err)
	}
}

func TestV22EngineDeclCapabilitiesAndSearchHints(t *testing.T) {
	raw := `{
		"manifestVersion": 2,
		"id": "com.example.engine22",
		"version": "1.2.0",
		"displayName": "Engine v2.2",
		"api": {"major": 2, "minMinor": 0, "maxMinor": 2},
		"runtime": "native-bin",
		"artifacts": {
			"darwin-arm64": {"path": "bin/darwin-arm64/plugin", "sha256": "` + validSHA + `"}
		},
		"engines": [
			{
				"id": "ext-agent",
				"displayName": "External Agent",
				"description": "Full v2.2 capabilities",
				"icon": "terminal",
				"modelMode": "own_models",
				"capabilities": {
					"compact": true,
					"autoTitle": true,
					"oneshotText": true,
					"revert": true,
					"fork": true,
					"steer": true,
					"cwdCommands": true,
					"mcpBridge": true,
					"nativeSubagents": true,
					"contextEstimate": true,
					"idleCompaction": true,
					"sessionLock": true,
					"approvalGranularity": "turn_only"
				},
				"nativeTools": ["fs", "shell", "search", "monitor", "subagents", "web", "interaction", "schedule"]
			},
			{
				"id": "host-agent",
				"displayName": "Host Model Agent",
				"modelMode": "host_models",
				"capabilities": {
					"approvalGranularity": "readonly_only"
				}
			}
		],
		"capabilities": [
			{
				"name": "process.stdio",
				"binaries": ["agent-cli"],
				"searchHints": [
					{"root": "HOME", "subpath": ".agent/bin"},
					{"root": "PATH"},
					{"root": "APPLICATIONS", "subpath": "Agent.app/Contents/MacOS", "os": "darwin"},
					{"root": "LOCALAPPDATA", "subpath": "Packages", "glob": "Vendor.Agent_*/LocalCache/bin", "os": "windows"},
					{"root": "PROGRAMFILES", "subpath": "Vendor/Agent/bin", "os": "windows"},
					{"root": "OPT", "subpath": "agent/bin", "os": "linux"},
					{"root": "USR_LOCAL", "subpath": "bin"}
				]
			}
		]
	}`

	m, err := ParseManifest([]byte(raw))
	if err != nil {
		t.Fatalf("ParseManifest v2.2 engine failed: %v", err)
	}
	if len(m.Engines) != 2 || m.Engines[0].Icon != "terminal" || m.Engines[0].ModelMode != EngineModelModeOwnModels ||
		m.Engines[0].EffectiveModelMode() != EngineModelModeOwnModels ||
		!m.Engines[0].Capabilities.Compact || !m.Engines[0].Capabilities.SessionLock ||
		m.Engines[0].Capabilities.EffectiveApprovalGranularity() != EngineApprovalTurnOnly ||
		len(m.Engines[0].NativeTools) != 8 {
		t.Fatalf("unexpected v2.2 engine decl: %+v", m.Engines[0])
	}
	if m.Engines[1].ModelMode != EngineModelModeHostModels || m.Engines[1].Capabilities.EffectiveApprovalGranularity() != EngineApprovalReadOnlyOnly {
		t.Fatalf("unexpected second engine decl: %+v", m.Engines[1])
	}
	if len(m.Capabilities) != 1 || len(m.Capabilities[0].SearchHints) != 7 {
		t.Fatalf("unexpected searchHints: %+v", m.Capabilities)
	}

	// 验证 JSON 往返与 Equal 语义。
	encoded, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal v2.2 manifest failed: %v", err)
	}
	m2, err := ParseManifest(encoded)
	if err != nil {
		t.Fatalf("roundtrip ParseManifest failed: %v\nraw=%s", err, string(encoded))
	}
	if !m.Engines[0].Equal(m2.Engines[0]) || !m.Engines[1].Equal(m2.Engines[1]) {
		t.Fatalf("EngineDecl.Equal mismatch after roundtrip")
	}
	modified := m2.Engines[0]
	modified.NativeTools = append([]string(nil), modified.NativeTools...)
	modified.NativeTools[0] = "web"
	if m.Engines[0].Equal(modified) {
		t.Fatal("EngineDecl.Equal must detect nativeTools difference")
	}
	// 默认空模型模式与默认审批粒度补齐校验。
	zeroEng := EngineDecl{ID: "plain", DisplayName: "Plain"}
	if zeroEng.EffectiveModelMode() != EngineModelModeOwnModels || zeroEng.Capabilities.EffectiveApprovalGranularity() != EngineApprovalStep {
		t.Fatalf("unexpected defaults: mode=%q gran=%q", zeroEng.EffectiveModelMode(), zeroEng.Capabilities.EffectiveApprovalGranularity())
	}
	zeroBytes, err := json.Marshal(zeroEng)
	if err != nil || strings.Contains(string(zeroBytes), `"capabilities"`) {
		t.Fatalf("zero capabilities should be omitted on marshal: %s err=%v", string(zeroBytes), err)
	}

	// 16 条 SearchHints 通过，17 条拒绝。
	makeHints := func(n int) string {
		items := make([]string, n)
		for i := range items {
			items[i] = fmt.Sprintf(`{"root":"HOME","subpath":"bin/%d"}`, i)
		}
		return `[` + strings.Join(items, ",") + `]`
	}
	at16 := strings.Replace(raw, `"searchHints": [
					{"root": "HOME", "subpath": ".agent/bin"},
					{"root": "PATH"},
					{"root": "APPLICATIONS", "subpath": "Agent.app/Contents/MacOS", "os": "darwin"},
					{"root": "LOCALAPPDATA", "subpath": "Packages", "glob": "Vendor.Agent_*/LocalCache/bin", "os": "windows"},
					{"root": "PROGRAMFILES", "subpath": "Vendor/Agent/bin", "os": "windows"},
					{"root": "OPT", "subpath": "agent/bin", "os": "linux"},
					{"root": "USR_LOCAL", "subpath": "bin"}
				]`, `"searchHints": `+makeHints(MaxSearchHintsPerCap), 1)
	if _, err := ParseManifest([]byte(at16)); err != nil {
		t.Fatalf("expected 16 searchHints to pass, got %v", err)
	}
	over16 := strings.Replace(at16, makeHints(MaxSearchHintsPerCap), makeHints(MaxSearchHintsPerCap+1), 1)
	if _, err := ParseManifest([]byte(over16)); err == nil {
		t.Fatal("expected 17 searchHints rejected")
	}

	// 负例：非法枚举、重复 nativeTools、非法 searchHints 越界与非 process.stdio 声明 searchHints。
	negCases := []struct {
		name string
		mut  string
	}{
		{"bad_model_mode", strings.Replace(raw, `"own_models"`, `"custom_models"`, 1)},
		{"empty_model_mode", strings.Replace(raw, `"own_models"`, `""`, 1)},
		{"bad_granularity", strings.Replace(raw, `"turn_only"`, `"never"`, 1)},
		{"empty_granularity", strings.Replace(raw, `"turn_only"`, `""`, 1)},
		{"unknown_cap_key", strings.Replace(raw, `"sessionLock": true,`, `"sessionLock": true, "bogusCap": true,`, 1)},
		{"bad_native_tool", strings.Replace(raw, `"schedule"`, `"unknown_group"`, 1)},
		{"dup_native_tool", strings.Replace(raw, `"schedule"`, `"fs"`, 1)},
		{"bad_hint_root", strings.Replace(raw, `"USR_LOCAL"`, `"ETC"`, 1)},
		{"hint_dotdot_subpath", strings.Replace(raw, `".agent/bin"`, `"../etc"`, 1)},
		{"hint_abs_subpath", strings.Replace(raw, `".agent/bin"`, `"/usr/bin"`, 1)},
		{"hint_dotdot_glob", strings.Replace(raw, `"Vendor.Agent_*/LocalCache/bin"`, `"../Vendor.*/bin"`, 1)},
		{"hint_nul_subpath", strings.Replace(raw, `".agent/bin"`, `".agent\u0000/bin"`, 1)},
		{"hint_ctrl_subpath", strings.Replace(raw, `".agent/bin"`, `".agent\n/bin"`, 1)},
		{"hint_non_path_empty", strings.Replace(raw, `{"root": "USR_LOCAL", "subpath": "bin"}`, `{"root": "USR_LOCAL"}`, 1)},
		{"hint_bad_os", strings.Replace(raw, `"os": "linux"`, `"os": "solaris"`, 1)},
		{"non_procstdio_hints", strings.Replace(raw, `"capabilities": [`, `"capabilities": [{"name":"ui.publish","searchHints":[]},`, 1)},
	}
	for _, tc := range negCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseManifest([]byte(tc.mut)); err == nil {
				t.Fatalf("expected invalid manifest for %s", tc.name)
			}
		})
	}
}

func TestV22EngineWireForceOneshotUsageAndFileEvents(t *testing.T) {
	// 1. EngineModelsRequest.Force
	req, err := DecodeEngineModelsRequest(json.RawMessage(`{"engineId":"ext-agent","cwd":"/repo","force":true}`))
	if err != nil || !req.Force || req.EngineID != "ext-agent" {
		t.Fatalf("DecodeEngineModelsRequest force=true failed: %+v err=%v", req, err)
	}
	if _, err := DecodeEngineModelsRequest(json.RawMessage(`{"force":"yes"}`)); err == nil {
		t.Fatal("expected non-bool force rejected")
	}

	// 2. oneshot action + keepTurns/sourceSessionId 校验
	if !ValidEngineTurnAction("oneshot") {
		t.Fatal("expected oneshot action valid")
	}
	tr, err := DecodeEngineTurnRequest(json.RawMessage(`{"turnId":"t-1","sessionId":"s-1","engineId":"ext-agent","action":"oneshot","text":"summarize"}`))
	if err != nil || tr.Action != "oneshot" || tr.Text != "summarize" {
		t.Fatalf("DecodeEngineTurnRequest oneshot failed: %+v err=%v", tr, err)
	}
	for _, bad := range []string{
		`{"turnId":"t-1","sessionId":"s-1","engineId":"ext-agent","action":"oneshot","keepTurns":1}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"ext-agent","action":"oneshot","sourceSessionId":"s-parent"}`,
	} {
		if _, err := DecodeEngineTurnRequest(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected invalid oneshot request rejected: %s", bad)
		}
	}

	// 3. EngineTurnUsage 快照
	res := EngineTurnResult{StopReason: "done", InputTokens: 11, OutputTokens: 22, CacheReadTokens: 33, CacheWriteTokens: 44}
	if u := res.Usage(); u != (EngineTurnUsage{InputTokens: 11, OutputTokens: 22, CacheReadTokens: 33, CacheWriteTokens: 44}) {
		t.Fatalf("unexpected EngineTurnUsage: %+v", u)
	}

	// 4. file_will_write / file_changed + PreImageState 全部 5 种语义
	if !ValidEngineTurnEventKind("file_will_write") || !ValidEngineTurnEventKind("file_changed") {
		t.Fatal("expected file_will_write and file_changed event kinds valid")
	}
	if ev, err := DecodeEngineTurnEvent(json.RawMessage(`{"turnId":"t-1","sessionId":"s-1","kind":"file_will_write","diffPath":"src/a.go"}`)); err != nil || ev.Kind != "file_will_write" || ev.DiffPath != "src/a.go" {
		t.Fatalf("decode file_will_write failed: %+v err=%v", ev, err)
	}
	for _, st := range []EngineFilePreImageState{
		EngineFilePreImagePresent, EngineFilePreImageMissing, EngineFilePreImageEmpty,
		EngineFilePreImageDeleted, EngineFilePreImageUnknown,
	} {
		if !ValidEngineFilePreImageState(st) {
			t.Fatalf("expected %q valid preImageState", st)
		}
		raw := json.RawMessage(fmt.Sprintf(`{"turnId":"t-1","sessionId":"s-1","kind":"file_changed","diffPath":"src/a.go","preImageState":%q}`, st))
		ev, err := DecodeEngineTurnEvent(raw)
		if err != nil || ev.PreImageState != st {
			t.Fatalf("decode file_changed(%q) failed: %+v err=%v", st, ev, err)
		}
	}
	for _, bad := range []string{
		`{"turnId":"t-1","sessionId":"s-1","kind":"file_will_write"}`,
		`{"turnId":"t-1","sessionId":"s-1","kind":"file_changed"}`,
		`{"turnId":"t-1","sessionId":"s-1","kind":"file_changed","diffPath":"   "}`,
		`{"turnId":"t-1","sessionId":"s-1","kind":"file_changed","diffPath":"a.go","preImageState":"bogus"}`,
		`{"turnId":"t-1","sessionId":"s-1","kind":"file_changed","diffPath":"a.go","preImageState":""}`,
		`{"turnId":"t-1","sessionId":"s-1","kind":"tool_done","preImageState":"missing"}`,
	} {
		if _, err := DecodeEngineTurnEvent(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected invalid file event rejected: %s", bad)
		}
	}
}

func TestManifestV2SchemaJSONValidAndHasV22Defs(t *testing.T) {
	raw, err := os.ReadFile("manifest-v2.schema.json")
	if err != nil {
		t.Fatalf("read manifest-v2.schema.json: %v", err)
	}
	root, err := strictjson.Parse(raw, 24)
	if err != nil {
		t.Fatalf("manifest-v2.schema.json is not valid strict JSON: %v", err)
	}
	defs := root.Get("$defs")
	if defs == nil {
		t.Fatal("missing $defs in manifest-v2.schema.json")
	}
	for _, key := range []string{"engineCapabilities", "engineDecl", "binarySearchHint", "capabilityGrant"} {
		if defs.Get(key) == nil {
			t.Fatalf("missing $defs.%s in manifest-v2.schema.json", key)
		}
	}
	if !strings.Contains(string(raw), `"engine.list"`) {
		t.Fatal("manifest-v2.schema.json missing engine.list capability enum")
	}
}
