package pluginapi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

const validSHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
const validNonce = "0123456789abcdef0123456789abcdef"

func goldenNodeManifestJSON() string {
	return `{
  "manifestVersion": 2,
  "id": "com.example.jira",
  "version": "2.1.0",
  "displayName": "Jira Workspace",
  "description": "Manage Jira issues inside Plume.",
  "api": {"major": 2, "minMinor": 0, "maxMinor": 0},
  "runtime": "node",
  "artifacts": {
    "any": {"path": "dist/index.mjs", "sha256": "` + validSHA + `", "size": 4096}
  },
  "uiAssets": [
    {"path": "ui/panel.html", "sha256": "` + validSHA + `", "size": 1024},
    {"path": "ui/app.js", "sha256": "` + validSHA + `", "size": 2048}
  ],
  "activation": {"mode": "onDemand", "reason": "Activated when Jira tool or panel is opened"},
  "observe": "all",
  "manage": "sessions",
  "inject": ["com.example.auth"],
  "provides": [{"name": "com.example.jira.service", "version": "1.0.0", "description": "Issue lookup"}],
  "tools": [
    {
      "name": "issue_query",
      "title": "Query Issues",
      "description": "Query Jira issues with nested filters.",
      "kind": "search",
      "category": "issue-tracker",
      "aliases": ["jira_find"],
      "readOnly": true,
      "topLevelOnly": false,
      "dangerous": false,
      "timeoutMs": 15000,
      "inputSchema": {
        "type": "object",
        "additionalProperties": false,
        "properties": {
          "project": {"type": "string", "minLength": 1},
          "filters": {
            "type": "object",
            "properties": {
              "labels": {"type": "array", "items": {"type": "string"}, "maxItems": 10},
              "limit": {"type": "integer", "minimum": 1, "maximum": 100}
            },
            "additionalProperties": false
          }
        },
        "required": ["project"]
      }
    }
  ],
  "events": ["session.opened", "turn.finished", "context.reset"],
  "interceptors": [
    {"hook": "prompt.submit", "phase": "before", "order": 10},
    {"hook": "tool.execute", "phase": "both", "order": 100}
  ],
  "commands": [
    {"name": "jira", "prefix": "/", "title": "Jira", "description": "Open Jira workflow", "usage": "/jira <key>"}
  ],
  "resources": [
    {"scheme": "jira", "description": "Read-only Jira issue resources", "readOnly": true}
  ],
  "providers": true,
  "capabilities": [
    {"name": "net.fetch", "scope": "api", "domains": ["api.example.com", "*.atlassian.net"], "reason": "Fetch Jira REST API"},
    {"name": "secrets.unseal", "reason": "Decrypt stored API token"},
    {"name": "ui.publish"}
  ],
  "uiSlots": [
    {
      "kind": "panel",
      "id": "jira-board",
      "title": "Jira Board",
      "entry": "ui/panel.html",
      "icon": "kanban",
      "tools": ["issue_query"],
      "order": 20,
      "multiInstance": true,
      "toolbar": true
    },
    {
      "kind": "document_viewer",
      "id": "jira-export",
      "title": "Jira JSON Viewer",
      "entry": "ui/panel.html",
      "extensions": [".jira", ".json"],
      "languages": ["json"]
    },
    {
      "kind": "tool_line",
      "id": "jira-issue-line",
      "title": "Query issue",
      "tools": ["issue_query"],
      "toolLine": {
        "tool": "issue_query",
        "verb": "Query issue",
        "verbByLang": {"zh": "查询工单"},
        "targetExpr": "args.project"
      }
    }
  ],
  "limits": {"maxToolConcurrency": 6, "maxMemoryMB": 384}
}`
}

func goldenNativeBinManifestJSON() string {
	return `{
  "manifestVersion": 2,
  "id": "com.example.outline",
  "version": "1.2.3",
  "displayName": "Outline Tool",
  "api": {"major": 2, "minMinor": 0, "maxMinor": 0},
  "runtime": "native-bin",
  "artifacts": {
    "darwin-arm64": {"path": "bin/darwin-arm64/plugin", "sha256": "` + validSHA + `"},
    "windows-amd64": {"path": "bin/windows-amd64/plugin.exe", "sha256": "` + validSHA + `"}
  },
  "tools": [
    {
      "name": "echo",
      "title": "Echo",
      "description": "Echo back input text.",
      "inputSchema": {
        "type": "object",
        "additionalProperties": false,
        "properties": {"text": {"type": "string"}},
        "required": ["text"]
      }
    }
  ],
  "capabilities": [{"name": "ui.publish"}]
}`
}

func TestV2ConstantsAndSignatureDomain(t *testing.T) {
	if ManifestVersion != 2 || ProtocolVersion != 2 {
		t.Fatalf("expected v2 versions, got manifest=%d protocol=%d", ManifestVersion, ProtocolVersion)
	}
	if V2_0Range != (VersionRange{Major: 2, MinMinor: 0, MaxMinor: 0}) ||
		V2_1Range != (VersionRange{Major: 2, MinMinor: 0, MaxMinor: 1}) ||
		V2_2Range != (VersionRange{Major: 2, MinMinor: 0, MaxMinor: 2}) ||
		V2_3Range != (VersionRange{Major: 2, MinMinor: 0, MaxMinor: 3}) ||
		V2_4Range != (VersionRange{Major: 2, MinMinor: 0, MaxMinor: 4}) ||
		V2_5Range != (VersionRange{Major: 2, MinMinor: 0, MaxMinor: 5}) ||
		V2_6Range != (VersionRange{Major: 2, MinMinor: 0, MaxMinor: 6}) ||
		HostAPIRange != V2_6Range {
		t.Fatalf("unexpected v2 ranges: V2_0Range=%+v V2_1Range=%+v V2_2Range=%+v V2_3Range=%+v V2_4Range=%+v V2_5Range=%+v HostAPIRange=%+v", V2_0Range, V2_1Range, V2_2Range, V2_3Range, V2_4Range, V2_5Range, HostAPIRange)
	}
	if ManifestSignatureDomainV2 != "plume.plugin.manifest.v2\x00" {
		t.Fatalf("unexpected signature domain: %q", ManifestSignatureDomainV2)
	}
	if MaxFrameBytes != 1024*1024 || MaxManifestBytes != 128*1024 || MaxSigBytes != 1024 ||
		MaxPayloadBytes != 256*1024 || MaxNodeBundleBytes != 32*1024*1024 ||
		MaxUIAssetsTotalBytes != 32*1024*1024 || MaxBinaryBytes != 256*1024*1024 || MaxJSONDepth != 16 ||
		MaxTimeoutMs != 1800000 {
		t.Fatal("v2 size/depth/timeout constants do not match specification")
	}
}

func TestParseManifestV2GoldenAndRoundtrip(t *testing.T) {
	mNode, err := ParseManifest([]byte(goldenNodeManifestJSON()))
	if err != nil {
		t.Fatalf("ParseManifest node golden failed: %v", err)
	}
	if mNode.Runtime != RuntimeNode || len(mNode.UIAssets) != 2 || len(mNode.UISlots) != 3 ||
		len(mNode.UISlots[2].ToolLine) == 0 ||
		mNode.Limits == nil || mNode.Limits.MaxToolConcurrency != 6 || mNode.Limits.MaxMemoryMB != 384 {
		t.Fatalf("unexpected node manifest: %+v", mNode)
	}
	marshaled, err := json.Marshal(mNode)
	if err != nil {
		t.Fatalf("Marshal node manifest failed: %v", err)
	}
	if _, err := ParseManifest(marshaled); err != nil {
		t.Fatalf("ParseManifest roundtrip failed: %v\nraw=%s", err, string(marshaled))
	}

	mBin, err := ParseManifest([]byte(goldenNativeBinManifestJSON()))
	if err != nil {
		t.Fatalf("ParseManifest native-bin golden failed: %v", err)
	}
	if mBin.Runtime != RuntimeNativeBin || len(mBin.Artifacts) != 2 || len(mBin.Tools) != 1 {
		t.Fatalf("unexpected native-bin manifest: %+v", mBin)
	}

	minimalNode := `{
		"manifestVersion":2,"id":"fixture.node","version":"0.0.1","displayName":"Node Minimal",
		"api":{"major":2,"minMinor":0,"maxMinor":0},"runtime":"node",
		"artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + validSHA + `"}}
	}`
	if _, err := ParseManifest([]byte(minimalNode)); err != nil {
		t.Fatalf("minimal node manifest failed: %v", err)
	}
}

func TestParseManifestRejectsV1AndInvalidCases(t *testing.T) {
	baseNode := goldenNodeManifestJSON()
	baseBin := goldenNativeBinManifestJSON()
	v1Manifest := `{
		"manifestVersion": 1,
		"id": "com.example.v1",
		"version": "1.0.0",
		"displayName": "Old V1",
		"api": {"major": 1, "minMinor": 0, "maxMinor": 0},
		"artifacts": {"darwin-arm64": {"path": "bin/darwin-arm64/plugin", "sha256": "` + validSHA + `"}},
		"tools": [], "hooks": [], "capabilities": []
	}`

	cases := []struct {
		name string
		raw  []byte
	}{
		{"v1_full_manifest", []byte(v1Manifest)},
		{"v1_manifest_version", []byte(strings.Replace(baseNode, `"manifestVersion": 2`, `"manifestVersion": 1`, 1))},
		{"v1_api_major", []byte(strings.Replace(baseNode, `"major": 2`, `"major": 1`, 1))},
		{"empty", nil},
		{"too_large", []byte(strings.Repeat(" ", MaxManifestBytes+1))},
		{"invalid_utf8", []byte("{\"manifestVersion\":2,\"id\":\"\xff\"}")},
		{"trailing_value", []byte(baseNode + " {}")},
		{"duplicate_key", []byte(`{"manifestVersion":2,"manifestVersion":2}`)},
		{"escaped_duplicate_key", []byte(`{"manifestVersion":2,"id":"com.a.b","\u0069d":"com.a.b"}`)},
		{"unknown_field_legacy_hooks", []byte(strings.Replace(baseBin, `"capabilities":`, `"hooks":[],"capabilities":`, 1))},
		{"null_field", []byte(strings.Replace(baseNode, `"providers": true`, `"providers": null`, 1))},
		{"float_manifest_version", []byte(strings.Replace(baseNode, `"manifestVersion": 2`, `"manifestVersion": 2.0`, 1))},
		{"reserved_plume_namespace", []byte(strings.Replace(baseNode, `"com.example.jira"`, `"plume.builtin"`, 1))},
		{"version_leading_zero", []byte(strings.Replace(baseNode, `"2.1.0"`, `"02.1.0"`, 1))},
		{"version_prerelease", []byte(strings.Replace(baseNode, `"2.1.0"`, `"2.1.0-alpha.1"`, 1))},
		{"api_min_gt_max", []byte(strings.Replace(baseNode, `"minMinor": 0, "maxMinor": 0`, `"minMinor": 2, "maxMinor": 1`, 1))},
		{"unknown_runtime", []byte(strings.Replace(baseNode, `"runtime": "node"`, `"runtime": "python"`, 1))},
		{"node_wrong_key", []byte(strings.Replace(baseNode, `"any":`, `"darwin-arm64":`, 1))},
		{"node_path_not_mjs", []byte(strings.Replace(baseNode, `"dist/index.mjs"`, `"dist/index.js"`, 1))},
		{"node_path_traversal", []byte(strings.Replace(baseNode, `"dist/index.mjs"`, `"dist/../evil.mjs"`, 1))},
		{"node_size_too_large", []byte(strings.Replace(baseNode, `"size": 4096`, `"size": 33554433`, 1))},
		{"native_path_target_mismatch", []byte(strings.Replace(baseBin, `"bin/darwin-arm64/plugin"`, `"bin/linux-amd64/plugin"`, 1))},
		{"native_windows_missing_exe", []byte(strings.Replace(baseBin, `"bin/windows-amd64/plugin.exe"`, `"bin/windows-amd64/plugin"`, 1))},
		{"uppercase_sha256", []byte(strings.Replace(baseBin, validSHA, strings.ToUpper(validSHA), 1))},
		{"ui_asset_traversal", []byte(strings.Replace(baseNode, `"ui/app.js"`, `"ui/../secret.js"`, 1))},
		{"ui_asset_backslash", []byte(strings.Replace(baseNode, `"ui/app.js"`, `"ui\\app.js"`, 1))},
		{"ui_asset_abs_path", []byte(strings.Replace(baseNode, `"ui/app.js"`, `"/ui/app.js"`, 1))},
		{"ui_asset_empty_seg", []byte(strings.Replace(baseNode, `"ui/app.js"`, `"ui//app.js"`, 1))},
		{"ui_asset_total_overflow", []byte(strings.Replace(baseNode, `"size": 2048`, `"size": 33554432`, 1))},
		{"ui_slot_unlisted_entry", []byte(strings.Replace(baseNode, `"entry": "ui/panel.html"`, `"entry": "ui/missing.html"`, 1))},
		{"ui_slot_tool_line_not_object", []byte(strings.Replace(baseNode, `"toolLine": {
        "tool": "issue_query",
        "verb": "Query issue",
        "verbByLang": {"zh": "查询工单"},
        "targetExpr": "args.project"
      }`, `"toolLine": "bad"`, 1))},
		{"self_provide_inject", []byte(strings.Replace(baseNode, `"com.example.auth"`, `"com.example.jira.service"`, 1))},
		{"duplicate_event", []byte(strings.Replace(baseNode, `"context.reset"`, `"session.opened"`, 1))},
		{"invalid_interceptor_phase", []byte(strings.Replace(baseNode, `"phase": "both"`, `"phase": "around"`, 1))},
		{"net_fetch_missing_domains", []byte(strings.Replace(baseNode, `"domains": ["api.example.com", "*.atlassian.net"], `, ``, 1))},
		{"net_fetch_bad_domain", []byte(strings.Replace(baseNode, `"api.example.com"`, `"https://api.example.com"`, 1))},
		{"non_net_fetch_with_domains", []byte(strings.Replace(baseNode, `{"name": "ui.publish"}`, `{"name": "ui.publish", "domains": ["example.com"]}`, 1))},
		{"limits_concurrency_high", []byte(strings.Replace(baseNode, `"maxToolConcurrency": 6`, `"maxToolConcurrency": 9`, 1))},
		{"limits_memory_high", []byte(strings.Replace(baseNode, `"maxMemoryMB": 384`, `"maxMemoryMB": 513`, 1))},
		{"deep_nesting", []byte(strings.Repeat(`{"a":`, 18) + `1` + strings.Repeat(`}`, 18))},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseManifest(tc.raw)
			if err == nil {
				t.Fatalf("expected error for case %s, got nil", tc.name)
			}
			var perr *Error
			if !errors.As(err, &perr) || perr.Code != CodeInvalidManifest {
				t.Fatalf("expected invalid_manifest error, got %T %v", err, err)
			}
		})
	}
}

func TestManifestReservedNamespaceAndDuplicateTools(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`)
	valid := Manifest{
		ManifestVersion: ManifestVersion,
		ID:              "com.example.echo",
		Version:         "2.0.0",
		DisplayName:     "Echo Tool",
		API:             V2_0Range,
		Runtime:         RuntimeNode,
		Artifacts: map[string]Artifact{
			"any": {Path: "dist/index.mjs", SHA256: validSHA, Size: 128},
		},
		Tools: []ToolDef{
			{Name: "echo", Description: "Echo", InputSchema: schema},
		},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid external manifest failed Validate: %v", err)
	}
	reserved := valid
	reserved.ID = "plume.echo"
	if err := reserved.Validate(); err == nil {
		t.Fatal("Validate must reject reserved plume.* namespace")
	}
	dupAlias := valid
	dupAlias.Tools = append([]ToolDef{}, valid.Tools...)
	dupAlias.Tools = append(dupAlias.Tools, ToolDef{Name: "other", Aliases: []string{"echo"}, Description: "Dup alias", InputSchema: schema})
	if err := dupAlias.Validate(); err == nil {
		t.Fatal("Validate must reject alias colliding with tool name")
	}
}

func TestNegotiateV2(t *testing.T) {
	got, err := Negotiate(VersionRange{Major: 2, MinMinor: 0, MaxMinor: 3}, VersionRange{Major: 2, MinMinor: 1, MaxMinor: 5})
	if err != nil || got != (Version{Major: 2, Minor: 3}) {
		t.Fatalf("expected 2.3, got %v err=%v", got, err)
	}
	if v, err := Negotiate(HostAPIRange, V2_0Range); err != nil || v.String() != "2.0" {
		t.Fatalf("expected 2.0, got %v err=%v", v, err)
	}
	for _, tc := range []struct {
		name       string
		host, peer VersionRange
	}{
		{"v1_peer_rejected", V2_0Range, VersionRange{1, 0, 0}},
		{"v1_host_rejected", VersionRange{1, 0, 1}, V2_0Range},
		{"major_3_rejected", V2_0Range, VersionRange{3, 0, 0}},
		{"disjoint_minor", VersionRange{2, 0, 1}, VersionRange{2, 2, 3}},
		{"invalid_host_range", VersionRange{2, 3, 2}, VersionRange{2, 0, 5}},
		{"zero_major", VersionRange{0, 0, 0}, VersionRange{0, 0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Negotiate(tc.host, tc.peer)
			var perr *Error
			if !errors.As(err, &perr) || perr.Code != CodeIncompatible {
				t.Fatalf("expected incompatible, got %v", err)
			}
		})
	}
}

func TestErrorSemanticsAll18Codes(t *testing.T) {
	allCodes := []Code{
		CodeInvalidManifest, CodeIncompatible, CodeUntrusted, CodeIsolationUnavailable,
		CodePermissionDenied, CodeNotFound, CodeInvalidArgument, CodeInvalidResult,
		CodeProtocolError, CodeUnsupported, CodeHandlerError, CodeCancelled,
		CodeDeadlineExceeded, CodeProcessExited, CodeBusy, CodeCircuitOpen,
		CodeDependencyMissing, CodeQuotaExceeded,
	}
	if len(allCodes) != 18 {
		t.Fatalf("expected 18 codes, got %d", len(allCodes))
	}
	for _, c := range allCodes {
		if !ValidCode(c) {
			t.Fatalf("code %q should be valid", c)
		}
		e := NewError(c, "msg")
		if err := e.Validate(); err != nil {
			t.Fatalf("code %q produced invalid error: %v", c, err)
		}
		raw, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		s := string(raw)
		if !strings.Contains(s, `"retryable":`) {
			t.Fatalf("wire error must always contain retryable: %s", s)
		}
		switch c {
		case CodeBusy:
			if !e.Retryable || e.RetryAfterMs != 100 || !strings.Contains(s, `"retryAfterMs":100`) {
				t.Fatalf("unexpected busy error: %s", s)
			}
		case CodeCircuitOpen, CodeQuotaExceeded:
			if !e.Retryable || strings.Contains(s, `"retryAfterMs"`) {
				t.Fatalf("zero retryAfterMs must be omitted for %s: %s", c, s)
			}
		default:
			if e.Retryable || strings.Contains(s, `"retryAfterMs"`) {
				t.Fatalf("code %q must not be retryable: %s", c, s)
			}
		}
	}
	qe := NewRetryableError(CodeQuotaExceeded, "rate limited", 2500)
	if err := qe.Validate(); err != nil || !qe.Retryable || qe.RetryAfterMs != 2500 {
		t.Fatalf("unexpected quota_exceeded error: %+v err=%v", qe, err)
	}
	dm := NewRetryableError(CodeDependencyMissing, "waiting for auth service", 500)
	if dm.Retryable || dm.RetryAfterMs != 0 {
		t.Fatalf("dependency_missing must remain non-retryable with 0 retryAfterMs: %+v", dm)
	}
	sanitized := SanitizeMessage("line1\n" + strings.Repeat("界", 300))
	if len([]rune(sanitized)) > MaxErrorMessageRunes {
		t.Fatalf("sanitized message exceeded 256 runes: %d", len([]rune(sanitized)))
	}
}

func TestWireV2ReadWriteAndBodyDecoders(t *testing.T) {
	allOps := []Op{
		OpHello, OpPing, OpShutdown, OpCancel, OpStateSync,
		OpToolCall, OpToolProgress, OpToolsSync,
		OpHookEvent, OpHookIntercept, OpCapabilityRequest,
		OpCommandList, OpCommandExec, OpMentionQuery,
		OpProviderList, OpProviderSave, OpProviderRemove, OpProviderFailed, OpProviderChanged, OpProviderToken,
		OpResourceList, OpResourceRead, OpServiceCall, OpSessionEvent,
		OpUIMount, OpUIUnmount, OpUIRPC, OpUIPublish, OpUIAction, OpUIHostAction,
	}
	for _, op := range allOps {
		if !ValidOp(op) {
			t.Fatalf("expected ValidOp(%q) == true", op)
		}
	}

	reqLine := `{"v":2,"kind":"request","id":"h:2","op":"tool.call","timeoutMs":30000,"body":{"callId":"h:2","tool":"echo","sessionId":"sess-1","cwd":"/tmp","readOnly":true,"permissionMode":"plan","shell":"zsh","input":{"text":"Plume","nested":{"k":1}}}}`
	progLine := `{"v":2,"kind":"notify","op":"tool.progress","body":{"callId":"h:2","message":"working","stage":"fetch","percent":42.5,"stream":"stdout","chunk":"ok\n"}}`
	respLine := `{"v":2,"kind":"response","id":"h:2","ok":true,"body":{"content":"Plume","output":{"text":"Plume"},"images":[{"uri":"media://img-1","mimeType":"image/png"}],"shownImages":[{"uri":"media://img-2"}],"summary":"echoed","details":{"kind":"file_view"},"terminate":"done","uneventful":false,"instructions":"keep going","isError":false}}`

	br := bufio.NewReader(strings.NewReader(reqLine + "\n" + progLine + "\n" + respLine + "\n"))
	env1, err := ReadFrame(br)
	if err != nil || env1.V != 2 || env1.Op != OpToolCall {
		t.Fatalf("ReadFrame req failed: %+v err=%v", env1, err)
	}
	tc, err := DecodeToolCall(env1.Body)
	if err != nil || tc.CallID != "h:2" || tc.SessionID != "sess-1" || !tc.ReadOnly || tc.Shell != "zsh" {
		t.Fatalf("DecodeToolCall failed: %+v err=%v", tc, err)
	}

	env2, err := ReadFrame(br)
	if err != nil || env2.Kind != KindNotify || env2.Op != OpToolProgress {
		t.Fatalf("ReadFrame progress failed: %+v err=%v", env2, err)
	}
	tp, err := DecodeToolProgress(env2.Body)
	if err != nil || tp.Percent != 42.5 || tp.Stream != "stdout" {
		t.Fatalf("DecodeToolProgress failed: %+v err=%v", tp, err)
	}

	env3, err := ReadFrame(br)
	if err != nil || env3.Kind != KindResponse || env3.OK == nil || !*env3.OK {
		t.Fatalf("ReadFrame resp failed: %+v err=%v", env3, err)
	}
	tr, err := DecodeToolResult(env3.Body)
	if err != nil || tr.Content != "Plume" || len(tr.Images) != 1 || tr.Terminate != "done" || tr.Instructions != "keep going" {
		t.Fatalf("DecodeToolResult failed: %+v err=%v", tr, err)
	}
	if _, err := ReadFrame(br); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF, got %v", err)
	}

	// WriteFrame 往返校验。
	var buf bytes.Buffer
	if err := WriteFrame(&buf, env1); err != nil {
		t.Fatalf("WriteFrame failed: %v", err)
	}
	if got, err := ReadFrame(bufio.NewReader(&buf)); err != nil || got.ID != env1.ID || got.V != 2 {
		t.Fatalf("roundtrip failed: %+v err=%v", got, err)
	}

	// 验证 hello、hook.intercept、capability.request、state.sync 与 ui.publish 解码。
	helloRaw := json.RawMessage(`{"pluginId":"com.example.jira","pluginVersion":"2.0.0","manifestSha256":"` + validSHA + `","api":{"major":2,"minMinor":0,"maxMinor":0},"nonce":"` + validNonce + `","concurrency":4,"features":["ui.html"]}`)
	if hr, err := DecodeHelloRequest(helloRaw); err != nil || hr.Concurrency != 4 || len(hr.Features) != 1 {
		t.Fatalf("DecodeHelloRequest failed: %+v err=%v", hr, err)
	}
	v1Hello := json.RawMessage(`{"pluginId":"com.example.jira","pluginVersion":"1.0.0","manifestSha256":"` + validSHA + `","api":{"major":1,"minMinor":0,"maxMinor":0},"nonce":"` + validNonce + `"}`)
	if _, err := DecodeHelloRequest(v1Hello); err == nil {
		t.Fatal("DecodeHelloRequest must reject api.major=1")
	}
	if ic, err := DecodeHookInterceptRequest(json.RawMessage(`{"hook":"tool.execute","phase":"before","sessionId":"s1","payload":{"tool":"bash"}}`)); err != nil || ic.Hook != InterceptToolExecute {
		t.Fatalf("DecodeHookInterceptRequest failed: %+v err=%v", ic, err)
	}
	if ir, err := DecodeHookInterceptResponse(json.RawMessage(`{"action":"block","block":true,"reason":"denied"}`)); err != nil || !ir.Block {
		t.Fatalf("DecodeHookInterceptResponse failed: %+v err=%v", ir, err)
	}
	if cr, err := DecodeCapabilityRequest(json.RawMessage(`{"capability":"net.fetch","action":"get","callId":"h:2","sessionId":"s1","payload":{"url":"https://api.example.com"}}`)); err != nil || cr.Capability != CapNetFetch {
		t.Fatalf("DecodeCapabilityRequest failed: %+v err=%v", cr, err)
	}
	if cRes, err := DecodeCapabilityResult(json.RawMessage(`{"data":{"status":200}}`)); err != nil || len(cRes.Data) == 0 {
		t.Fatalf("DecodeCapabilityResult failed: %+v err=%v", cRes, err)
	}
	if ss, err := DecodeStateSyncBody(json.RawMessage(`{"scope":"settings","revision":2,"data":{"k":"v"}}`)); err != nil || ss.Scope != "settings" {
		t.Fatalf("DecodeStateSyncBody failed: %+v err=%v", ss, err)
	}
	if ss, err := DecodeStateSyncBody(json.RawMessage(`{"scope":"locale","data":{"locale":"en"}}`)); err != nil || ss.Scope != StateScopeLocale {
		t.Fatalf("DecodeStateSyncBody(locale) failed: %+v err=%v", ss, err)
	}
	if NormalizeLocale("zh-CN") != LocaleZhHans || NormalizeLocale("zh_Hant") != LocaleZhHans || NormalizeLocale("") != LocaleZhHans || NormalizeLocale("en-US") != LocaleEn || NormalizeLocale("ja") != LocaleEn {
		t.Fatal("NormalizeLocale mismatch")
	}
	if up, err := DecodeUIPublishBody(json.RawMessage(`{"surfaceId":"surf-1","event":"refresh","payload":{"n":1}}`)); err != nil || up.Event != "refresh" {
		t.Fatalf("DecodeUIPublishBody HTML event failed: %+v err=%v", up, err)
	}
	if maxTimeoutEnv, err := DecodeFrame([]byte(`{"v":2,"kind":"request","id":"p:1","op":"capability.request","timeoutMs":1800000,"body":{"capability":"human.request","action":"ask","payload":{"question":"ok?"}}}`)); err != nil || maxTimeoutEnv.TimeoutMs != MaxTimeoutMs {
		t.Fatalf("DecodeFrame 30m human.request timeout failed: %+v err=%v", maxTimeoutEnv, err)
	}
}

func TestWireV2NegativeFrames(t *testing.T) {
	badFrames := []struct {
		name string
		raw  string
	}{
		{"v1_envelope_rejected", `{"v":1,"kind":"request","id":"h:1","op":"ping","timeoutMs":100,"body":{}}` + "\n"},
		{"empty_line", "\n"},
		{"crlf", `{"v":2,"kind":"notify","op":"cancel","body":{"requestId":"h:1"}}` + "\r\n"},
		{"truncated_eof", `{"v":2,"kind":"notify","op":"cancel","body":{"requestId":"h:1"}}`},
		{"batch_array", `[{"v":2,"kind":"notify","op":"cancel","body":{"requestId":"h:1"}}]` + "\n"},
		{"multiline", "{\n\"v\":2\n}\n"},
		{"oversized_frame", `{"v":2,"kind":"notify","op":"cancel","body":{"x":"` + strings.Repeat("a", MaxFrameBytes) + `"}}` + "\n"},
		{"leading_zero_id", `{"v":2,"kind":"request","id":"h:01","op":"ping","timeoutMs":100,"body":{}}` + "\n"},
		{"bad_prefix_id", `{"v":2,"kind":"request","id":"x:1","op":"ping","timeoutMs":100,"body":{}}` + "\n"},
		{"timeout_zero", `{"v":2,"kind":"request","id":"h:1","op":"ping","timeoutMs":0,"body":{}}` + "\n"},
		{"timeout_too_high", `{"v":2,"kind":"request","id":"h:1","op":"ping","timeoutMs":1800001,"body":{}}` + "\n"},
		{"ok_true_with_error", `{"v":2,"kind":"response","id":"h:1","ok":true,"body":{},"error":{"code":"busy","message":"x","retryable":true}}` + "\n"},
		{"ok_false_with_body", `{"v":2,"kind":"response","id":"h:1","ok":false,"body":{},"error":{"code":"busy","message":"x","retryable":true}}` + "\n"},
		{"bad_retryable_flag", `{"v":2,"kind":"response","id":"h:1","ok":false,"error":{"code":"dependency_missing","message":"x","retryable":true}}` + "\n"},
		{"request_op_in_notify", `{"v":2,"kind":"notify","op":"ping","body":{}}` + "\n"},
		{"null_system_field", `{"v":2,"kind":"request","id":"h:1","op":"ping","timeoutMs":100,"body":{},"error":null}` + "\n"},
		{"duplicate_key", `{"v":2,"v":2,"kind":"notify","op":"cancel","body":{"requestId":"h:1"}}` + "\n"},
	}
	for _, tc := range badFrames {
		t.Run(tc.name, func(t *testing.T) {
			r := bufio.NewReaderSize(strings.NewReader(tc.raw), 64)
			_, err := ReadFrame(r)
			var perr *Error
			if !errors.As(err, &perr) || perr.Code != CodeProtocolError {
				t.Fatalf("expected protocol_error for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestDecodeUIMountAndUnmountMountSeq(t *testing.T) {
	if FeatureUIMountSeq != "ui.mount_seq" {
		t.Fatalf("unexpected FeatureUIMountSeq: %q", FeatureUIMountSeq)
	}

	// 合法 ui.mount：省略 mountSeq、最小合法值 1 与最大安全整数 MaxSafeInt。
	m0, err := DecodeUIMountRequest(json.RawMessage(`{"surfaceId":"surf-1","slotId":"main","kind":"panel"}`))
	if err != nil || m0.SurfaceID != "surf-1" || m0.SlotID != "main" || m0.Kind != UISlotPanel || m0.MountSeq != 0 {
		t.Fatalf("DecodeUIMountRequest without mountSeq failed: %+v err=%v", m0, err)
	}
	mMax, err := DecodeUIMountRequest(json.RawMessage(`{"surfaceId":"ext:com.demo:panel:1","slotId":"slot-A","kind":"panel","sessionId":"s-1","context":{"k":1},"mountSeq":9007199254740991}`))
	if err != nil || mMax.MountSeq != uint64(MaxSafeInt) || mMax.SessionID != "s-1" || string(mMax.Context) != `{"k":1}` {
		t.Fatalf("DecodeUIMountRequest maxSafeInt failed: %+v err=%v", mMax, err)
	}

	// 合法 ui.unmount：省略 mountSeq、带 reason 与合法 mountSeq。
	u0, err := DecodeUIUnmountBody(json.RawMessage(`{"surfaceId":"surf-1"}`))
	if err != nil || u0.SurfaceID != "surf-1" || u0.MountSeq != 0 {
		t.Fatalf("DecodeUIUnmountBody without mountSeq failed: %+v err=%v", u0, err)
	}
	uMax, err := DecodeUIUnmountBody(json.RawMessage(`{"surfaceId":"surf-1","reason":"replaced","mountSeq":9007199254740991}`))
	if err != nil || uMax.Reason != "replaced" || uMax.MountSeq != uint64(MaxSafeInt) {
		t.Fatalf("DecodeUIUnmountBody maxSafeInt failed: %+v err=%v", uMax, err)
	}

	badMounts := []string{
		`{"surfaceId":"","slotId":"main","kind":"panel"}`,
		`{"surfaceId":"s1","slotId":"","kind":"panel"}`,
		`{"surfaceId":"s1","slotId":"main","kind":"unknown_slot"}`,
		`{"surfaceId":"s1","slotId":"main","kind":"panel","mountSeq":0}`,
		`{"surfaceId":"s1","slotId":"main","kind":"panel","mountSeq":-1}`,
		`{"surfaceId":"s1","slotId":"main","kind":"panel","mountSeq":1.5}`,
		`{"surfaceId":"s1","slotId":"main","kind":"panel","mountSeq":"1"}`,
		`{"surfaceId":"s1","slotId":"main","kind":"panel","mountSeq":9007199254740992}`,
		`{"surfaceId":"s1","slotId":"main","kind":"panel","extra":true}`,
		`{"surfaceId":"s1","slotId":"main","kind":"panel","mountSeq":null}`,
	}
	for _, raw := range badMounts {
		_, err := DecodeUIMountRequest(json.RawMessage(raw))
		var perr *Error
		if !errors.As(err, &perr) || perr.Code != CodeInvalidArgument {
			t.Fatalf("DecodeUIMountRequest(%s) expected invalid_argument, got %v", raw, err)
		}
	}

	badUnmounts := []string{
		`{"surfaceId":""}`,
		`{"surfaceId":"s1","mountSeq":0}`,
		`{"surfaceId":"s1","mountSeq":-2}`,
		`{"surfaceId":"s1","mountSeq":2.5}`,
		`{"surfaceId":"s1","mountSeq":"2"}`,
		`{"surfaceId":"s1","mountSeq":9007199254740992}`,
		`{"surfaceId":"s1","unknown":1}`,
		`{"surfaceId":"s1","mountSeq":null}`,
	}
	for _, raw := range badUnmounts {
		_, err := DecodeUIUnmountBody(json.RawMessage(raw))
		var perr *Error
		if !errors.As(err, &perr) || perr.Code != CodeInvalidArgument {
			t.Fatalf("DecodeUIUnmountBody(%s) expected invalid_argument, got %v", raw, err)
		}
	}
}

func TestDecodeUIPublishBodyMountSeq(t *testing.T) {
	// 省略 mountSeq 时允许为 0，且序列化时不输出 mountSeq 字段。
	omitted, err := DecodeUIPublishBody(json.RawMessage(`{"surfaceId":"surf-1","slotId":"main","revision":1,"document":{"ok":true}}`))
	if err != nil || omitted.MountSeq != 0 || omitted.Revision != 1 {
		t.Fatalf("DecodeUIPublishBody without mountSeq failed: %+v err=%v", omitted, err)
	}
	omittedRaw, err := json.Marshal(omitted)
	if err != nil || strings.Contains(string(omittedRaw), `"mountSeq"`) {
		t.Fatalf("zero mountSeq must be omitted on marshal: %s err=%v", string(omittedRaw), err)
	}

	// 合法正整数边界：1 与 MaxSafeInt，并验证编解码往返一致。
	for _, seq := range []uint64{1, uint64(MaxSafeInt)} {
		in := UIPublishBody{
			SurfaceID: "ext:com.demo:panel:1",
			SlotID:    "panel",
			MountSeq:  seq,
			Event:     "state",
			Payload:   json.RawMessage(`{"ok":true}`),
		}
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatalf("marshal UIPublishBody(mountSeq=%d) failed: %v", seq, err)
		}
		out, err := DecodeUIPublishBody(raw)
		if err != nil || out.MountSeq != seq || out.SurfaceID != in.SurfaceID || out.Event != in.Event {
			t.Fatalf("roundtrip UIPublishBody(mountSeq=%d) failed: %+v err=%v", seq, out, err)
		}
	}

	// 非法 mountSeq（0、负数、小数、科学计数、超 MaxSafeInt、字符串、布尔）均须返回 CodeInvalidArgument。
	badArgCases := []string{
		`{"surfaceId":"surf-1","event":"refresh","mountSeq":0}`,
		`{"surfaceId":"surf-1","event":"refresh","mountSeq":-1}`,
		`{"surfaceId":"surf-1","event":"refresh","mountSeq":1.5}`,
		`{"surfaceId":"surf-1","event":"refresh","mountSeq":1e2}`,
		`{"surfaceId":"surf-1","event":"refresh","mountSeq":9007199254740992}`,
		`{"surfaceId":"surf-1","event":"refresh","mountSeq":"1"}`,
		`{"surfaceId":"surf-1","event":"refresh","mountSeq":true}`,
	}
	for _, raw := range badArgCases {
		_, err := DecodeUIPublishBody(json.RawMessage(raw))
		var perr *Error
		if !errors.As(err, &perr) || perr.Code != CodeInvalidArgument {
			t.Fatalf("DecodeUIPublishBody(%s) expected invalid_argument, got %v", raw, err)
		}
	}

	// null 字段沿用 strictjson 对象字段白名单契约，在解析阶段直接拒绝。
	if _, err := DecodeUIPublishBody(json.RawMessage(`{"surfaceId":"surf-1","event":"refresh","mountSeq":null}`)); err == nil {
		t.Fatal("DecodeUIPublishBody with null mountSeq must fail")
	}
}
