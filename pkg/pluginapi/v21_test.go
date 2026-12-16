package pluginapi

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func goldenV21EngineManifestJSON() string {
	return `{
  "manifestVersion": 2,
  "id": "com.example.runner",
  "version": "1.0.0",
  "displayName": "External Runner",
  "description": "Generic external engine plugin.",
  "api": {"major": 2, "minMinor": 0, "maxMinor": 1},
  "runtime": "node",
  "artifacts": {
    "any": {"path": "dist/index.mjs", "sha256": "` + validSHA + `", "size": 2048}
  },
  "engines": [
    {
      "id": "demo-engine",
      "displayName": "Demo Engine",
      "description": "Runs tasks via controlled stdio helper."
    },
    {
      "id": "alt_engine-2",
      "displayName": "Alternate Engine"
    }
  ],
  "capabilities": [
    {
      "name": "process.stdio",
      "binaries": ["demo-cli", "helper_tool.bin"],
      "reason": "Spawn allowlisted helper binary over stdio"
    }
  ]
}`
}

func TestV21VersionRangesAndNegotiation(t *testing.T) {
	if V2_0Range != (VersionRange{Major: 2, MinMinor: 0, MaxMinor: 0}) {
		t.Fatalf("unexpected V2_0Range: %+v", V2_0Range)
	}
	if V2_1Range != (VersionRange{Major: 2, MinMinor: 0, MaxMinor: 1}) {
		t.Fatalf("unexpected V2_1Range: %+v", V2_1Range)
	}
	if HostAPIRange != V2_4Range {
		t.Fatalf("expected HostAPIRange == V2_4Range, got %+v", HostAPIRange)
	}
	if MaxEnginesPerManifest != 8 || MaxBinariesPerCap != 16 || MaxStdioChunkBytes != 180*1024 {
		t.Fatalf("unexpected v2.1 constants: engines=%d binaries=%d chunk=%d", MaxEnginesPerManifest, MaxBinariesPerCap, MaxStdioChunkBytes)
	}
	if !ValidCapability(CapProcessStdio) {
		t.Fatal("CapProcessStdio must be valid")
	}

	// v2.1 宿主与 v2.0 插件协商降级到 2.0，与 v2.1 插件协商到 2.1，与纯 2.1 插件也协商到 2.1。
	cases := []struct {
		name       string
		host, peer VersionRange
		want       Version
	}{
		{"host_v21_peer_v20", V2_1Range, V2_0Range, Version{Major: 2, Minor: 0}},
		{"host_v20_peer_v21", V2_0Range, V2_1Range, Version{Major: 2, Minor: 0}},
		{"host_v21_peer_v21", V2_1Range, V2_1Range, Version{Major: 2, Minor: 1}},
		{"host_v21_peer_only_21", V2_1Range, VersionRange{Major: 2, MinMinor: 1, MaxMinor: 1}, Version{Major: 2, Minor: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Negotiate(tc.host, tc.peer)
			if err != nil || got != tc.want {
				t.Fatalf("Negotiate(%+v, %+v) = (%+v, %v), want %+v", tc.host, tc.peer, got, err, tc.want)
			}
		})
	}
	// v2.0 宿主必须拒绝要求最低 2.1 的插件。
	if _, err := Negotiate(V2_0Range, VersionRange{Major: 2, MinMinor: 1, MaxMinor: 1}); err == nil {
		t.Fatal("v2.0 host must reject peer requiring minMinor=1")
	}
}

func TestV21ManifestRoundtripAndValidation(t *testing.T) {
	m, err := ParseManifest([]byte(goldenV21EngineManifestJSON()))
	if err != nil {
		t.Fatalf("ParseManifest v2.1 golden failed: %v", err)
	}
	if len(m.Engines) != 2 || m.Engines[0].ID != "demo-engine" || m.Engines[1].ID != "alt_engine-2" {
		t.Fatalf("unexpected engines: %+v", m.Engines)
	}
	if len(m.Capabilities) != 1 || m.Capabilities[0].Name != CapProcessStdio || len(m.Capabilities[0].Binaries) != 2 {
		t.Fatalf("unexpected process.stdio grant: %+v", m.Capabilities)
	}

	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("Marshal v2.1 manifest failed: %v", err)
	}
	m2, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest roundtrip failed: %v\nraw=%s", err, string(raw))
	}
	if len(m2.Engines) != 2 || len(m2.Capabilities[0].Binaries) != 2 {
		t.Fatalf("roundtrip lost v2.1 fields: %+v", m2)
	}
}

func TestV21ManifestRejectsInvalidEnginesAndBinaries(t *testing.T) {
	base := goldenV21EngineManifestJSON()

	tooManyEngines := make([]string, MaxEnginesPerManifest+1)
	for i := range tooManyEngines {
		tooManyEngines[i] = fmt.Sprintf(`{"id":"eng-%d","displayName":"Engine %d"}`, i, i)
	}
	tooManyBinaries := make([]string, MaxBinariesPerCap+1)
	for i := range tooManyBinaries {
		tooManyBinaries[i] = fmt.Sprintf(`"bin-%d"`, i)
	}

	cases := []struct {
		name string
		raw  string
	}{
		{"engine_bad_id_uppercase", strings.Replace(base, `"demo-engine"`, `"DemoEngine"`, 1)},
		{"engine_duplicate_id", strings.Replace(base, `"alt_engine-2"`, `"demo-engine"`, 1)},
		{"engine_empty_display", strings.Replace(base, `"Demo Engine"`, `""`, 1)},
		{"engine_unknown_field", strings.Replace(base, `"displayName": "Alternate Engine"`, `"displayName": "Alternate Engine", "extra": true`, 1)},
		{"engine_too_many", strings.Replace(base, `"engines": [
    {
      "id": "demo-engine",
      "displayName": "Demo Engine",
      "description": "Runs tasks via controlled stdio helper."
    },
    {
      "id": "alt_engine-2",
      "displayName": "Alternate Engine"
    }
  ]`, `"engines": [`+strings.Join(tooManyEngines, ",")+`]`, 1)},
		{"binary_empty_list", strings.Replace(base, `["demo-cli", "helper_tool.bin"]`, `[]`, 1)},
		{"binary_missing_field", strings.Replace(base, `"binaries": ["demo-cli", "helper_tool.bin"],`, ``, 1)},
		{"binary_too_many", strings.Replace(base, `["demo-cli", "helper_tool.bin"]`, `[`+strings.Join(tooManyBinaries, ",")+`]`, 1)},
		{"binary_duplicate_exact", strings.Replace(base, `["demo-cli", "helper_tool.bin"]`, `["demo-cli", "demo-cli"]`, 1)},
		{"binary_duplicate_case", strings.Replace(base, `["demo-cli", "helper_tool.bin"]`, `["demo-cli", "Demo-CLI"]`, 1)},
		{"binary_path_traversal_dotdot", strings.Replace(base, `"demo-cli"`, `"../evil"`, 1)},
		{"binary_path_slash", strings.Replace(base, `"demo-cli"`, `"/usr/bin/tool"`, 1)},
		{"binary_path_backslash", strings.Replace(base, `"demo-cli"`, `"bin\\tool.exe"`, 1)},
		{"binary_colon", strings.Replace(base, `"demo-cli"`, `"C:tool.exe"`, 1)},
		{"binary_wildcard", strings.Replace(base, `"demo-cli"`, `"tool*"`, 1)},
		{"binary_trailing_dot", strings.Replace(base, `"demo-cli"`, `"tool."`, 1)},
		{"binary_leading_dot", strings.Replace(base, `"demo-cli"`, `".hidden"`, 1)},
		{"binary_inner_dotdot", strings.Replace(base, `"demo-cli"`, `"foo..bar"`, 1)},
		{"binary_banned_sh", strings.Replace(base, `"demo-cli"`, `"sh"`, 1)},
		{"binary_banned_bash_upper", strings.Replace(base, `"demo-cli"`, `"BASH"`, 1)},
		{"binary_banned_zsh", strings.Replace(base, `"demo-cli"`, `"zsh"`, 1)},
		{"binary_banned_cmd_exe", strings.Replace(base, `"demo-cli"`, `"Cmd.Exe"`, 1)},
		{"binary_banned_powershell", strings.Replace(base, `"demo-cli"`, `"PowerShell"`, 1)},
		{"binary_banned_pwsh_exe", strings.Replace(base, `"demo-cli"`, `"pwsh.exe"`, 1)},
		{"binary_banned_osascript", strings.Replace(base, `"demo-cli"`, `"osascript"`, 1)},
		{"binary_banned_wscript", strings.Replace(base, `"demo-cli"`, `"wscript.exe"`, 1)},
		{"binary_banned_cscript", strings.Replace(base, `"demo-cli"`, `"CSCRIPT"`, 1)},
		{"other_cap_with_binaries", strings.Replace(base, `"name": "process.stdio"`, `"name": "ui.publish"`, 1)},
		{"other_cap_with_empty_binaries", strings.Replace(
			strings.Replace(base, `"name": "process.stdio"`, `"name": "ui.publish"`, 1),
			`["demo-cli", "helper_tool.bin"]`, `[]`, 1)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseManifest([]byte(tc.raw))
			if err == nil {
				t.Fatalf("expected invalid_manifest for %s, got nil", tc.name)
			}
			var perr *Error
			if !errors.As(err, &perr) || perr.Code != CodeInvalidManifest {
				t.Fatalf("expected invalid_manifest error for %s, got %T %v", tc.name, err, err)
			}
		})
	}
}

func TestIsValidAllowedBinaryNameMatrix(t *testing.T) {
	valid := []string{"my-tool", "Tool_2.1", "a", "runner.exe", strings.Repeat("a", 64)}
	for _, name := range valid {
		if !IsValidAllowedBinaryName(name) {
			t.Fatalf("expected valid binary name %q", name)
		}
	}

	invalid := []string{
		"", strings.Repeat("a", 65), "-flag", "_under", ".dot", "trail.",
		"a..b", "../bin", "dir/bin", `dir\bin`, "c:bin", "bin*", "bin?", "bin name",
		"sh", "SH", "bash", "Bash", "zsh", "fish", "dash", "ksh", "csh", "tcsh",
		"cmd", "cmd.exe", "CMD.EXE", "powershell", "powershell.exe", "pwsh", "pwsh.exe",
		"osascript", "wscript", "wscript.exe", "cscript", "cscript.exe",
	}
	for _, name := range invalid {
		if IsValidAllowedBinaryName(name) {
			t.Fatalf("expected invalid binary name %q to be rejected", name)
		}
	}
}

func TestV21WireOpsAndFrames(t *testing.T) {
	reqOps := []Op{OpEngineModels, OpEngineTurnStart, OpEngineTurnSteer}
	notifyOps := []Op{OpEngineTurnCancel, OpEngineTurnEvent, OpProcessStdioEvent}

	for _, op := range reqOps {
		if !ValidOp(op) {
			t.Fatalf("expected ValidOp(%q) == true", op)
		}
		if IsNotifyOp(op) {
			t.Fatalf("request op %q must not be notify op", op)
		}
		// 请求 Op 严禁以 notify 帧解码。
		if _, err := DecodeFrame([]byte(fmt.Sprintf(`{"v":2,"kind":"notify","op":%q,"body":{}}`, op))); err == nil {
			t.Fatalf("DecodeFrame must reject request op %q as notify", op)
		}
	}
	for _, op := range notifyOps {
		if !ValidOp(op) || !IsNotifyOp(op) {
			t.Fatalf("expected %q to be valid notify op", op)
		}
		line := fmt.Sprintf(`{"v":2,"kind":"notify","op":%q,"body":{"ok":true}}`, op) + "\n"
		env, err := ReadFrame(bufio.NewReader(strings.NewReader(line)))
		if err != nil || env.Kind != KindNotify || env.Op != op {
			t.Fatalf("ReadFrame notify op %q failed: %+v err=%v", op, env, err)
		}
	}
}

func TestV21EngineDecodersValidAndInvalid(t *testing.T) {
	// 1. engine.models 请求与响应
	if req, err := DecodeEngineModelsRequest(json.RawMessage(`{}`)); err != nil || req.EngineID != "" {
		t.Fatalf("empty engine.models request failed: %+v err=%v", req, err)
	}
	if req, err := DecodeEngineModelsRequest(json.RawMessage(`{"engineId":"demo-engine"}`)); err != nil || req.EngineID != "demo-engine" {
		t.Fatalf("engine.models request failed: %+v err=%v", req, err)
	}
	for _, bad := range []string{`{"engineId":"BadID"}`, `{"unknown":1}`, `{"engineId":null}`} {
		if _, err := DecodeEngineModelsRequest(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected error for bad engine.models request: %s", bad)
		}
	}

	modelsRespRaw := json.RawMessage(`{"models":[{"engineId":"demo-engine","modelId":"model-a/v1","name":"Model A","contextWindow":128000,"maxOutputTokens":8192,"supportsThinking":true,"supportsImages":true,"supportsTools":true,"thinkingOptions":[{"id":"low","label":"Low"},{"id":"high","label":"High","isDefault":true}]}]}`)
	if resp, err := DecodeEngineModelsResponse(modelsRespRaw); err != nil || len(resp.Models) != 1 || len(resp.Models[0].ThinkingOptions) != 2 || !resp.Models[0].ThinkingOptions[1].IsDefault {
		t.Fatalf("DecodeEngineModelsResponse failed: %+v err=%v", resp, err)
	}
	for _, bad := range []string{
		`{}`,
		`{"models":[{"engineId":"BAD","modelId":"m","name":"n"}]}`,
		`{"models":[{"engineId":"demo","modelId":"m","name":"n","contextWindow":-1}]}`,
		`{"models":[],"extra":1}`,
	} {
		if _, err := DecodeEngineModelsResponse(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected error for bad engine.models response: %s", bad)
		}
	}

	// 2. engine.turn_start 请求与终态结果
	turnReqRaw := json.RawMessage(`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","modelId":"model-a/v1","text":"hello","displayText":"hello","cwd":"/work","permissionMode":"default","thinkingEffort":"high","readOnly":false,"continue":true,"attachments":[{"uri":"media://img-1","mimeType":"image/png","alt":"shot"}]}`)
	if tr, err := DecodeEngineTurnRequest(turnReqRaw); err != nil || tr.TurnID != "t-1" || !tr.Continue || len(tr.Attachments) != 1 {
		t.Fatalf("DecodeEngineTurnRequest failed: %+v err=%v", tr, err)
	}
	for _, bad := range []string{
		`{"sessionId":"s-1","engineId":"demo-engine"}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"BadEngine"}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","unknown":true}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","text":"` + strings.Repeat("x", MaxPayloadBytes+1) + `"}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","attachments":[{"uri":""}]}`,
	} {
		if _, err := DecodeEngineTurnRequest(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected error for bad engine.turn_start request")
		}
	}

	for _, sr := range []string{"done", "aborted", "error", "max_turns", "stalled"} {
		raw := json.RawMessage(fmt.Sprintf(`{"stopReason":%q,"text":"ok","thinking":"plan","inputTokens":10,"outputTokens":20,"cacheReadTokens":3,"cacheWriteTokens":4}`, sr))
		res, err := DecodeEngineTurnResult(raw)
		if err != nil || res.StopReason != sr || res.InputTokens != 10 || res.CacheWriteTokens != 4 {
			t.Fatalf("DecodeEngineTurnResult(%q) failed: %+v err=%v", sr, res, err)
		}
	}
	for _, bad := range []string{
		`{}`,
		`{"stopReason":"unknown"}`,
		`{"stopReason":"done","inputTokens":-5}`,
		`{"stopReason":"done","extra":1}`,
		`{"stopReason":"done","text":"` + strings.Repeat("a", MaxPayloadBytes+1) + `"}`,
	} {
		if _, err := DecodeEngineTurnResult(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected error for bad engine.turn_start result")
		}
	}

	// 3. engine.turn_steer 请求与响应（含可选 permissionMode / readOnly）
	if sr, err := DecodeEngineTurnSteerRequest(json.RawMessage(`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","text":"focus on tests"}`)); err != nil || sr.Text != "focus on tests" || sr.PermissionMode != "" || sr.ReadOnly != nil {
		t.Fatalf("DecodeEngineTurnSteerRequest failed: %+v err=%v", sr, err)
	}
	if sr, err := DecodeEngineTurnSteerRequest(json.RawMessage(`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","text":"switch mode","permissionMode":"plan","readOnly":true}`)); err != nil || sr.PermissionMode != "plan" || sr.ReadOnly == nil || !*sr.ReadOnly {
		t.Fatalf("DecodeEngineTurnSteerRequest with permissionMode/readOnly=true failed: %+v err=%v", sr, err)
	}
	if sr, err := DecodeEngineTurnSteerRequest(json.RawMessage(`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","text":"allow edits","permissionMode":"default","readOnly":false}`)); err != nil || sr.PermissionMode != "default" || sr.ReadOnly == nil || *sr.ReadOnly {
		t.Fatalf("DecodeEngineTurnSteerRequest with readOnly=false failed: %+v err=%v", sr, err)
	}
	steerEncoded, err := json.Marshal(EngineTurnSteerRequest{
		TurnID: "t-1", SessionID: "s-1", EngineID: "demo-engine", Text: "go",
		PermissionMode: "accept_edits", ReadOnly: BoolPtr(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	if sr, err := DecodeEngineTurnSteerRequest(steerEncoded); err != nil || sr.PermissionMode != "accept_edits" || sr.ReadOnly == nil || *sr.ReadOnly {
		t.Fatalf("EngineTurnSteerRequest roundtrip failed: %+v err=%v", sr, err)
	}
	for _, bad := range []string{
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","text":""}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine"}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","text":"ok","extra":1}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","text":"ok","permissionMode":"bad\nmode"}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","text":"ok","permissionMode":"` + strings.Repeat("p", 65) + `"}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","text":"ok","permissionMode":123}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","text":"ok","readOnly":"true"}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","text":"ok","readOnly":null}`,
	} {
		if _, err := DecodeEngineTurnSteerRequest(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected error for bad engine.turn_steer request: %s", bad)
		}
	}
	if resp, err := DecodeEngineTurnSteerResponse(json.RawMessage(`{"accepted":true,"message":"queued"}`)); err != nil || !resp.Accepted || resp.Message != "queued" {
		t.Fatalf("DecodeEngineTurnSteerResponse failed: %+v err=%v", resp, err)
	}
	for _, bad := range []string{`{}`, `{"accepted":"yes"}`, `{"accepted":true,"extra":1}`} {
		if _, err := DecodeEngineTurnSteerResponse(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected error for bad engine.turn_steer response: %s", bad)
		}
	}

	// 4. engine.turn_cancel 通知
	if c, err := DecodeEngineTurnCancelBody(json.RawMessage(`{"turnId":"t-1","sessionId":"s-1","reason":"user_abort"}`)); err != nil || c.Reason != "user_abort" {
		t.Fatalf("DecodeEngineTurnCancelBody failed: %+v err=%v", c, err)
	}
	for _, bad := range []string{`{"turnId":"t-1"}`, `{"turnId":"t-1","sessionId":"s-1","reason":"bad\nline"}`, `{"turnId":"t-1","sessionId":"s-1","extra":1}`} {
		if _, err := DecodeEngineTurnCancelBody(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected error for bad engine.turn_cancel: %s", bad)
		}
	}

	// 5. engine.turn_event 全部合法枚举与非法拒绝
	validKinds := []string{
		"thinking", "text", "tool_use_start", "tool_use_delta",
		"tool_start", "tool_output_delta", "tool_done",
		"retry", "context_estimate", "step_start",
	}
	for _, kind := range validKinds {
		raw := json.RawMessage(fmt.Sprintf(`{"turnId":"t-1","sessionId":"s-1","kind":%q,"text":"chunk","toolCallId":"tc-1","toolName":"read_file","toolInput":{"path":"a.go"},"toolOutput":"done","isError":false,"attempt":1,"maxAttempts":3,"retryAfterMs":500,"usedTokens":1000,"windowTokens":128000}`, kind))
		ev, err := DecodeEngineTurnEvent(raw)
		if err != nil || ev.Kind != kind || ev.WindowTokens != 128000 {
			t.Fatalf("DecodeEngineTurnEvent(%q) failed: %+v err=%v", kind, ev, err)
		}
	}
	for _, bad := range []string{
		`{"turnId":"t-1","sessionId":"s-1","kind":"invalid_kind"}`,
		`{"turnId":"t-1","sessionId":"s-1","kind":"text","attempt":-1}`,
		`{"turnId":"t-1","sessionId":"s-1","kind":"text","extra":1}`,
		`{"turnId":"t-1","sessionId":"s-1","kind":"text","text":"` + strings.Repeat("z", MaxPayloadBytes+1) + `"}`,
	} {
		if _, err := DecodeEngineTurnEvent(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected error for bad engine.turn_event")
		}
	}
}

func TestV21ProcessStdioEventDecoder(t *testing.T) {
	for _, kind := range []string{"stdout", "stderr", "exit", "error"} {
		raw := json.RawMessage(fmt.Sprintf(`{"procId":"proc-1","kind":%q,"dataBase64":"aGVsbG8=","text":"hello","exitCode":0,"signal":"SIGTERM","message":"ok"}`, kind))
		ev, err := DecodeProcessStdioEvent(raw)
		if err != nil || ev.Kind != kind || ev.ProcID != "proc-1" {
			t.Fatalf("DecodeProcessStdioEvent(%q) failed: %+v err=%v", kind, ev, err)
		}
	}
	// 负退出码（Unix 信号终止）应合法。
	if ev, err := DecodeProcessStdioEvent(json.RawMessage(`{"procId":"proc-2","kind":"exit","exitCode":-1,"signal":"SIGKILL"}`)); err != nil || ev.ExitCode != -1 {
		t.Fatalf("DecodeProcessStdioEvent negative exitCode failed: %+v err=%v", ev, err)
	}

	// 正好 MaxPayloadBytes 长度的 dataBase64 应通过，超 1 字节必须拒绝。
	atLimit := json.RawMessage(`{"procId":"proc-3","kind":"stdout","dataBase64":"` + strings.Repeat("A", MaxPayloadBytes) + `"}`)
	if _, err := DecodeProcessStdioEvent(atLimit); err != nil {
		t.Fatalf("expected dataBase64 at MaxPayloadBytes to pass, got %v", err)
	}
	overLimit := json.RawMessage(`{"procId":"proc-3","kind":"stdout","dataBase64":"` + strings.Repeat("A", MaxPayloadBytes+1) + `"}`)
	if _, err := DecodeProcessStdioEvent(overLimit); err == nil {
		t.Fatal("expected dataBase64 exceeding MaxPayloadBytes to be rejected")
	}

	for _, bad := range []string{
		`{}`,
		`{"procId":"proc-1","kind":"stdin"}`,
		`{"procId":"","kind":"stdout"}`,
		`{"procId":"proc-1","kind":"stdout","unknown":1}`,
		`{"procId":"proc-1","kind":"exit","exitCode":1.5}`,
		`{"procId":"proc-1","kind":"error","signal":"bad\nsig"}`,
	} {
		if _, err := DecodeProcessStdioEvent(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected error for bad process.stdio_event: %s", bad)
		}
	}
}

func BenchmarkDecodeEngineTurnRequestEmptyOptionals(b *testing.B) {
	raw := json.RawMessage(`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","modelId":"model-a/v1","text":"hello","displayText":"hello","cwd":"/work","permissionMode":"default","thinkingEffort":"high","readOnly":false,"continue":false}`)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := DecodeEngineTurnRequest(raw); err != nil {
			b.Fatal(err)
		}
	}
}

func TestV21EngineTurnRequestContextFieldsAndMediaURI(t *testing.T) {
	raw := json.RawMessage(`{
		"turnId":"t-ctx-1",
		"sessionId":"s-ctx-1",
		"engineId":"demo-engine",
		"modelId":"model-a/v1",
		"text":"inspect shot",
		"attachments":[{"uri":"/tmp/shot.png","mediaUri":"media://_session/shot.png","mimeType":"image/png","alt":"shot.png"}],
		"systemPromptAppend":"Always answer concisely.",
		"briefing":"Prior session summary.",
		"mcpServers":[{"name":"plume","url":"http://127.0.0.1:41234/mcp/r1","headers":{"Authorization":"Bearer tok123"}}]
	}`)
	tr, err := DecodeEngineTurnRequest(raw)
	if err != nil {
		t.Fatalf("DecodeEngineTurnRequest with context fields failed: %v", err)
	}
	if tr.SystemPromptAppend != "Always answer concisely." || tr.Briefing != "Prior session summary." {
		t.Fatalf("unexpected prompt/briefing: %+v", tr)
	}
	if len(tr.Attachments) != 1 || tr.Attachments[0].MediaURI != "media://_session/shot.png" {
		t.Fatalf("unexpected attachments: %+v", tr.Attachments)
	}
	if len(tr.MCPServers) != 1 || tr.MCPServers[0].Name != "plume" || tr.MCPServers[0].Headers["Authorization"] != "Bearer tok123" {
		t.Fatalf("unexpected mcpServers: %+v", tr.MCPServers)
	}

	for _, bad := range []string{
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo","attachments":[{"uri":"/a.png","mediaUri":"file:///etc/passwd"}]}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo","attachments":[{"uri":"/a.png","mediaUri":"media://../etc/passwd"}]}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo","systemPromptAppend":"` + strings.Repeat("a", MaxEngineSystemPromptBytes+1) + `"}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo","briefing":"` + strings.Repeat("b", MaxEngineBriefingBytes+1) + `"}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo","mcpServers":[{"name":"BadName","url":"http://127.0.0.1:1/mcp"}]}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo","mcpServers":[{"name":"plume","url":"http://:8080/mcp"}]}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo","mcpServers":[{"name":"plume","url":"ftp://127.0.0.1/mcp"}]}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo","mcpServers":[{"name":"plume","url":"http://127.0.0.1:1/mcp","headers":{"X-Test":"ok\r\nInjected: 1"}}]}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo","mcpServers":[{"name":"plume","url":"http://127.0.0.1:1/mcp","headers":{"Bad Header":"v"}}]}`,
	} {
		if _, err := DecodeEngineTurnRequest(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected error for invalid engine.turn_start payload: %s", bad[:min(len(bad), 120)])
		}
	}
}

func BenchmarkDecodeEngineTurnRequestWithContext(b *testing.B) {
	briefing := strings.Repeat("summary line ", 640) // ~8 KiB
	raw := json.RawMessage(fmt.Sprintf(
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","modelId":"model-a/v1","text":"hello","cwd":"/work","permissionMode":"default","thinkingEffort":"high","attachments":[{"uri":"/tmp/1.png","mediaUri":"media://_session/1.png","mimeType":"image/png"},{"uri":"/tmp/2.png","mediaUri":"media://_session/2.png","mimeType":"image/png"},{"uri":"/tmp/3.png","mediaUri":"media://_session/3.png","mimeType":"image/png"},{"uri":"/tmp/4.png","mediaUri":"media://_session/4.png","mimeType":"image/png"}],"systemPromptAppend":"Role instructions.","briefing":%q,"mcpServers":[{"name":"plume","url":"http://127.0.0.1:41001/mcp/s1","headers":{"Authorization":"Bearer abc"}},{"name":"extra","url":"http://127.0.0.1:41002/mcp/s2"}]}`,
		briefing,
	))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := DecodeEngineTurnRequest(raw); err != nil {
			b.Fatal(err)
		}
	}
}

func TestV21ExperienceContractsCommandsActionDiffAndAskHuman(t *testing.T) {
	// 1. engine.models 响应：可选 commands（上限 128、字段严格校验）
	cmdRespRaw := json.RawMessage(`{
		"models":[{"engineId":"demo-engine","modelId":"m1","name":"Model 1"}],
		"commands":[
			{"engineId":"demo-engine","name":"compact","description":"Summarize prior turns","argumentHint":"[focus]"},
			{"name":"/review-pr","description":"Review pull request"}
		]
	}`)
	mresp, err := DecodeEngineModelsResponse(cmdRespRaw)
	if err != nil || len(mresp.Commands) != 2 || mresp.Commands[0].Name != "compact" || mresp.Commands[0].ArgumentHint != "[focus]" || mresp.Commands[1].EngineID != "" {
		t.Fatalf("DecodeEngineModelsResponse with commands failed: %+v err=%v", mresp, err)
	}
	atMaxCmds := make([]string, MaxEngineSlashCommands)
	for i := range atMaxCmds {
		atMaxCmds[i] = fmt.Sprintf(`{"name":"cmd-%d"}`, i)
	}
	if resp, err := DecodeEngineModelsResponse(json.RawMessage(`{"models":[],"commands":[` + strings.Join(atMaxCmds, ",") + `]}`)); err != nil || len(resp.Commands) != MaxEngineSlashCommands {
		t.Fatalf("expected %d commands to pass, got len=%d err=%v", MaxEngineSlashCommands, len(resp.Commands), err)
	}
	overMaxCmds := append(atMaxCmds, `{"name":"cmd-overflow"}`)
	for _, bad := range []string{
		`{"models":[],"commands":[` + strings.Join(overMaxCmds, ",") + `]}`,
		`{"models":[],"commands":[{"name":""}]}`,
		`{"models":[],"commands":[{"name":"has space"}]}`,
		`{"models":[],"commands":[{"name":"bad\tcmd"}]}`,
		`{"models":[],"commands":[{"name":"bad\ncmd"}]}`,
		`{"models":[],"commands":[{"name":"` + strings.Repeat("a", 65) + `"}]}`,
		`{"models":[],"commands":[{"engineId":"BadEngine","name":"ok"}]}`,
		`{"models":[],"commands":[{"name":"ok","description":"` + strings.Repeat("d", 257) + `"}]}`,
		`{"models":[],"commands":[{"name":"ok","argumentHint":"` + strings.Repeat("h", 129) + `"}]}`,
		`{"models":[],"commands":[{"name":"ok","extra":true}]}`,
		`{"models":[],"commands":null}`,
	} {
		if _, err := DecodeEngineModelsResponse(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected error for invalid engine.models commands: %s", bad[:min(len(bad), 120)])
		}
	}

	// 2. engine.turn_start：action 白名单（"" / "compact" / "title"）与 resetSession
	for _, action := range []string{"", "compact", "title"} {
		body := fmt.Sprintf(`{"turnId":"t-act","sessionId":"s-act","engineId":"demo-engine","action":%q,"resetSession":true}`, action)
		tr, err := DecodeEngineTurnRequest(json.RawMessage(body))
		if err != nil || tr.Action != action || !tr.ResetSession {
			t.Fatalf("DecodeEngineTurnRequest action=%q failed: %+v err=%v", action, tr, err)
		}
	}
	for _, bad := range []string{
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","action":"reset"}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","action":"COMPACT"}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","action":123}`,
		`{"turnId":"t-1","sessionId":"s-1","engineId":"demo-engine","resetSession":"yes"}`,
	} {
		if _, err := DecodeEngineTurnRequest(json.RawMessage(bad)); err == nil {
			t.Fatalf("expected error for invalid action/resetSession: %s", bad)
		}
	}

	// 3. engine.turn_event：compaction / session_title 事件与 diffPath / diffOld / diffNew 边界
	for _, kind := range []string{"compaction", "session_title"} {
		raw := json.RawMessage(fmt.Sprintf(`{"turnId":"t-1","sessionId":"s-1","kind":%q,"text":"ok"}`, kind))
		if ev, err := DecodeEngineTurnEvent(raw); err != nil || ev.Kind != kind {
			t.Fatalf("DecodeEngineTurnEvent(%q) failed: %+v err=%v", kind, ev, err)
		}
	}
	diffRaw, err := json.Marshal(EngineTurnEvent{
		TurnID: "t-1", SessionID: "s-1", Kind: "tool_done", ToolCallID: "tc-1", ToolName: "edit_file",
		DiffPath: strings.Repeat("a", 4096),
		DiffOld:  strings.Repeat("o", MaxEngineDiffBytes),
		DiffNew:  strings.Repeat("n", MaxEngineDiffBytes),
	})
	if err != nil {
		t.Fatal(err)
	}
	if ev, err := DecodeEngineTurnEvent(diffRaw); err != nil || len(ev.DiffPath) != 4096 || len(ev.DiffOld) != MaxEngineDiffBytes || len(ev.DiffNew) != MaxEngineDiffBytes {
		t.Fatalf("DecodeEngineTurnEvent at diff limit failed: err=%v", err)
	}
	badEvents := []EngineTurnEvent{
		{TurnID: "t-1", SessionID: "s-1", Kind: "tool_done", DiffPath: strings.Repeat("a", 4097)},
		{TurnID: "t-1", SessionID: "s-1", Kind: "tool_done", DiffPath: "src/a\x00.go"},
		{TurnID: "t-1", SessionID: "s-1", Kind: "tool_done", DiffOld: strings.Repeat("o", MaxEngineDiffBytes+1)},
		{TurnID: "t-1", SessionID: "s-1", Kind: "tool_done", DiffNew: strings.Repeat("n", MaxEngineDiffBytes+1)},
	}
	for i, bev := range badEvents {
		raw, _ := json.Marshal(bev)
		if _, err := DecodeEngineTurnEvent(raw); err == nil {
			t.Fatalf("expected error for invalid diff event #%d", i)
		}
	}

	// 4. AskHumanRequest：ActionURL（仅无凭证 https:// 且 ≤ 2048）与 ActionLabel（1..80）
	exactURL := "https://example.com/" + strings.Repeat("p", MaxAskHumanActionURLLen-len("https://example.com/"))
	exactLabel := strings.Repeat("验", 80)
	validAskRaw, err := json.Marshal(AskHumanRequest{
		Question:    "Please verify login",
		ActionURL:   exactURL,
		ActionLabel: exactLabel,
	})
	if err != nil {
		t.Fatal(err)
	}
	if parsed, err := DecodeAskHumanRequest(validAskRaw); err != nil || parsed.ActionURL != exactURL || parsed.ActionLabel != exactLabel {
		t.Fatalf("DecodeAskHumanRequest valid failed: %+v err=%v", parsed, err)
	}
	badAskCases := []AskHumanRequest{
		{},
		{Question: "q", ActionURL: "http://example.com/auth"},
		{Question: "q", ActionURL: "javascript:alert(1)"},
		{Question: "q", ActionURL: "file:///etc/passwd"},
		{Question: "q", ActionURL: "https:///only-path"},
		{Question: "q", ActionURL: "https://:443/no-host"},
		{Question: "q", ActionURL: "https://user:pass@example.com/auth"},
		{Question: "q", ActionURL: "https://user@example.com/auth"},
		{Question: "q", ActionURL: "https://@example.com/auth"},
		{Question: "q", ActionURL: "https://example.com/a\nb"},
		{Question: "q", ActionURL: "https://example.com/a b"},
		{Question: "q", ActionURL: exactURL + "x"},
		{Question: "q", ActionLabel: strings.Repeat("验", 81)},
		{Question: "q", ActionLabel: "bad\nlabel"},
		{Question: "q", ActionLabel: "   "},
	}
	for i, req := range badAskCases {
		if err := ValidateAskHumanRequest(req); err == nil {
			t.Fatalf("expected ValidateAskHumanRequest error for case #%d: %+v", i, req)
		}
		raw, _ := json.Marshal(req)
		if _, err := DecodeAskHumanRequest(raw); err == nil {
			t.Fatalf("expected DecodeAskHumanRequest error for case #%d: %+v", i, req)
		}
	}
}

func BenchmarkDecodeEngineTurnEvent(b *testing.B) {
	b.Run("SmallNoDiff", func(b *testing.B) {
		raw := json.RawMessage(`{"turnId":"t-1","sessionId":"s-1","kind":"text","text":"hello world"}`)
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := DecodeEngineTurnEvent(raw); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Diff64KiBx2", func(b *testing.B) {
		raw, err := json.Marshal(EngineTurnEvent{
			TurnID: "t-1", SessionID: "s-1", Kind: "tool_done",
			ToolCallID: "tc-1", ToolName: "edit_file", ToolOutput: "ok",
			DiffPath: "internal/app/main.go",
			DiffOld:  strings.Repeat("old line content for diff bench\n", 2048), // 64 KiB
			DiffNew:  strings.Repeat("new line content for diff bench\n", 2048), // 64 KiB
		})
		if err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := DecodeEngineTurnEvent(raw); err != nil {
				b.Fatal(err)
			}
		}
	})
}
