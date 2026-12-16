package pluginapi

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

func TestV23HostAPIRangeAndNegotiation(t *testing.T) {
	if V2_3Range != (VersionRange{Major: 2, MinMinor: 0, MaxMinor: 3}) {
		t.Fatalf("unexpected V2_3Range: %+v", V2_3Range)
	}
	if V2_4Range != (VersionRange{Major: 2, MinMinor: 0, MaxMinor: 4}) {
		t.Fatalf("unexpected V2_4Range: %+v", V2_4Range)
	}
	if HostAPIRange != V2_4Range {
		t.Fatalf("expected HostAPIRange == V2_4Range, got %+v", HostAPIRange)
	}

	cases := []struct {
		name       string
		host, peer VersionRange
		want       Version
	}{
		{"host_v24_peer_v20", HostAPIRange, V2_0Range, Version{Major: 2, Minor: 0}},
		{"host_v24_peer_v21", HostAPIRange, V2_1Range, Version{Major: 2, Minor: 1}},
		{"host_v24_peer_v22", HostAPIRange, V2_2Range, Version{Major: 2, Minor: 2}},
		{"host_v24_peer_v23", HostAPIRange, V2_3Range, Version{Major: 2, Minor: 3}},
		{"host_v24_peer_v24", HostAPIRange, V2_4Range, Version{Major: 2, Minor: 4}},
		{"host_v24_peer_only_24", HostAPIRange, VersionRange{Major: 2, MinMinor: 4, MaxMinor: 4}, Version{Major: 2, Minor: 4}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Negotiate(tc.host, tc.peer)
			if err != nil || got != tc.want {
				t.Fatalf("Negotiate(%+v, %+v) = (%+v, %v), want %+v", tc.host, tc.peer, got, err, tc.want)
			}
		})
	}

	if _, err := Negotiate(V2_2Range, VersionRange{Major: 2, MinMinor: 3, MaxMinor: 3}); err == nil {
		t.Fatal("v2.2 host must reject peer requiring minMinor=3")
	}
	if _, err := Negotiate(V2_3Range, VersionRange{Major: 2, MinMinor: 4, MaxMinor: 4}); err == nil {
		t.Fatal("v2.3 host must reject peer requiring minMinor=4")
	}
	if _, err := Negotiate(HostAPIRange, VersionRange{Major: 2, MinMinor: 5, MaxMinor: 5}); err == nil {
		t.Fatal("v2.4 host must reject peer requiring minMinor=5")
	}
}

func TestExecutionModeValidationDecodeAndRoundtrip(t *testing.T) {
	if !ValidExecutionMode(ExecutionSandbox) || !ValidExecutionMode(ExecutionDirect) {
		t.Fatal("sandbox and direct must be valid execution modes")
	}
	for _, bad := range []ExecutionMode{"", "SANDBOX", "DIRECT", "host", "none", "unsandboxed"} {
		if ValidExecutionMode(bad) {
			t.Fatalf("expected execution mode %q to be invalid", bad)
		}
	}

	base := `{
		"manifestVersion": 2,
		"id": "com.example.directdemo",
		"version": "1.0.0",
		"displayName": "Direct Demo",
		"api": {"major": 2, "minMinor": 3, "maxMinor": 3},
		"runtime": "native-bin",
		"artifacts": {
			"darwin-arm64": {"path": "bin/darwin-arm64/plugin", "sha256": "` + validSHA + `"}
		}
	}`

	// 1. 省略 execution 时缺省生效为 sandbox，且序列化保持省略。
	mDefault, err := ParseManifest([]byte(base))
	if err != nil {
		t.Fatalf("ParseManifest default execution failed: %v", err)
	}
	if mDefault.Execution != "" || mDefault.EffectiveExecution() != ExecutionSandbox {
		t.Fatalf("unexpected default execution: raw=%q effective=%q", mDefault.Execution, mDefault.EffectiveExecution())
	}
	encodedDefault, err := json.Marshal(mDefault)
	if err != nil {
		t.Fatalf("marshal default manifest failed: %v", err)
	}
	if strings.Contains(string(encodedDefault), `"execution"`) {
		t.Fatalf("empty execution must be omitted on marshal: %s", string(encodedDefault))
	}
	if _, err := ParseManifest(encodedDefault); err != nil {
		t.Fatalf("roundtrip default manifest failed: %v", err)
	}

	// 2. 显式声明 sandbox 与 direct 均支持解析与无损 JSON 往返。
	for _, mode := range []ExecutionMode{ExecutionSandbox, ExecutionDirect} {
		raw := strings.Replace(base, `"runtime": "native-bin",`, `"runtime": "native-bin", "execution": "`+string(mode)+`",`, 1)
		m, err := ParseManifest([]byte(raw))
		if err != nil {
			t.Fatalf("ParseManifest execution=%q failed: %v", mode, err)
		}
		if m.Execution != mode || m.EffectiveExecution() != mode {
			t.Fatalf("execution mismatch: raw=%q effective=%q want=%q", m.Execution, m.EffectiveExecution(), mode)
		}
		encoded, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("marshal execution=%q failed: %v", mode, err)
		}
		m2, err := ParseManifest(encoded)
		if err != nil || m2.Execution != mode || m2.EffectiveExecution() != mode {
			t.Fatalf("roundtrip execution=%q failed: m2=%+v err=%v", mode, m2, err)
		}
	}

	// 3. 负例：空字符串、未知值、null、非字符串及 Go 结构体非法值均须返回 CodeInvalidManifest。
	negCases := []struct {
		name  string
		field string
	}{
		{"empty_string", `"execution": ""`},
		{"unknown_value", `"execution": "host"`},
		{"uppercase_direct", `"execution": "DIRECT"`},
		{"null_value", `"execution": null`},
		{"bool_value", `"execution": true`},
		{"int_value", `"execution": 1`},
	}
	for _, tc := range negCases {
		t.Run(tc.name, func(t *testing.T) {
			raw := strings.Replace(base, `"runtime": "native-bin",`, `"runtime": "native-bin", `+tc.field+`,`, 1)
			_, err := ParseManifest([]byte(raw))
			var perr *Error
			if !errors.As(err, &perr) || perr.Code != CodeInvalidManifest {
				t.Fatalf("expected CodeInvalidManifest for %s, got %v", tc.name, err)
			}
		})
	}

	badStruct := mDefault
	badStruct.Execution = "bogus"
	var perr *Error
	if err := badStruct.Validate(); !errors.As(err, &perr) || perr.Code != CodeInvalidManifest {
		t.Fatalf("expected Manifest.Validate to reject invalid execution, got %v", err)
	}
}

func TestManifestV2SchemaJSONHasV23ExecutionProperty(t *testing.T) {
	raw, err := os.ReadFile("manifest-v2.schema.json")
	if err != nil {
		t.Fatalf("read manifest-v2.schema.json: %v", err)
	}
	root, err := strictjson.Parse(raw, 24)
	if err != nil {
		t.Fatalf("manifest-v2.schema.json is not valid strict JSON: %v", err)
	}
	props := root.Get("properties")
	if props == nil {
		t.Fatal("missing properties in manifest-v2.schema.json")
	}
	execProp := props.Get("execution")
	if execProp == nil {
		t.Fatal("missing properties.execution in manifest-v2.schema.json")
	}
	enumNode := execProp.Get("enum")
	if enumNode == nil || len(enumNode.Elems) != 2 {
		t.Fatalf("unexpected execution enum node: %+v", enumNode)
	}
	got0, err0 := enumNode.Elems[0].AsString()
	got1, err1 := enumNode.Elems[1].AsString()
	if err0 != nil || err1 != nil || got0 != "sandbox" || got1 != "direct" {
		t.Fatalf("unexpected execution enum values: %q, %q (errs: %v, %v)", got0, got1, err0, err1)
	}
}

func TestApproveContractValidationAndResultHelpers(t *testing.T) {
	for _, op := range []ApproveOpKind{ApproveOpRead, ApproveOpWrite, ApproveOpBash, ApproveOpNetwork, ApproveOpConfirm} {
		if !ValidApproveOpKind(op) {
			t.Fatalf("expected op %q to be valid", op)
		}
	}
	for _, bad := range []ApproveOpKind{"", "other", "READ", "exec", "confirm_once"} {
		if ValidApproveOpKind(bad) {
			t.Fatalf("expected op %q to be invalid", bad)
		}
	}

	for _, enf := range []ApproveEnforcement{"", EnforcementSandboxed, EnforcementUnsandboxed, EnforcementNativeAutoEscalated} {
		if !ValidApproveEnforcement(enf) {
			t.Fatalf("expected enforcement %q to be valid", enf)
		}
	}
	for _, bad := range []ApproveEnforcement{"none", "SANDBOXED", "full", "auto"} {
		if ValidApproveEnforcement(bad) {
			t.Fatalf("expected enforcement %q to be invalid", bad)
		}
	}

	decisionExpect := []struct {
		dec      ApproveDecisionKind
		valid    bool
		approved bool
		always   bool
	}{
		{ApproveDecisionAutoAllowed, true, true, false},
		{ApproveDecisionAllowOnce, true, true, false},
		{ApproveDecisionAlwaysAllow, true, true, true},
		{ApproveDecisionDenied, true, false, false},
		{ApproveDecisionPolicyDeny, true, false, false},
		{"", false, false, false},
		{"allow", false, false, false},
	}
	for _, tc := range decisionExpect {
		if got := ValidApproveDecisionKind(tc.dec); got != tc.valid {
			t.Fatalf("ValidApproveDecisionKind(%q) = %v, want %v", tc.dec, got, tc.valid)
		}
		res := ApproveResult{Decision: tc.dec}
		if res.IsApproved() != tc.approved || res.IsAlways() != tc.always {
			t.Fatalf("ApproveResult(%q): IsApproved=%v IsAlways=%v, want (%v, %v)", tc.dec, res.IsApproved(), res.IsAlways(), tc.approved, tc.always)
		}
	}

	req := ApproveRequest{
		Op:             ApproveOpWrite,
		Enforcement:    EnforcementUnsandboxed,
		RequestID:      "req-42",
		Paths:          []string{"src/app.go", "go.mod"},
		PathsTruncated: 2,
		PathsComplete:  BoolPtr(false),
		Command:        "apply_patch",
		CWD:            "/workspace",
		Escalate:       true,
		ForceHuman:     true,
		MCPVerified:    true,
		MCPConnection:  "conn-1",
		Title:          "Edit files",
		Description:    "Patch two files",
		Reason:         "Need user check",
		Action:         "write",
		ToolName:       "apply_patch",
		AllowAlways:    true,
		Subject:        "write:src/app.go",
		DiffPath:       "src/app.go",
		DiffOld:        "old\n",
		DiffNew:        "new\n",
		Details:        json.RawMessage(`{"source":"acp"}`),
	}
	if err := ValidateApproveRequest(req); err != nil {
		t.Fatalf("ValidateApproveRequest valid failed: %v", err)
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal ApproveRequest failed: %v", err)
	}
	var roundtrip ApproveRequest
	if err := json.Unmarshal(raw, &roundtrip); err != nil {
		t.Fatalf("unmarshal ApproveRequest failed: %v", err)
	}
	if roundtrip.Op != req.Op || roundtrip.Enforcement != req.Enforcement || roundtrip.RequestID != req.RequestID ||
		len(roundtrip.Paths) != 2 || roundtrip.PathsTruncated != 2 || roundtrip.PathsComplete == nil || *roundtrip.PathsComplete ||
		roundtrip.Command != req.Command || roundtrip.CWD != req.CWD || !roundtrip.Escalate || !roundtrip.ForceHuman ||
		!roundtrip.MCPVerified || roundtrip.MCPConnection != req.MCPConnection || roundtrip.ToolName != req.ToolName {
		t.Fatalf("ApproveRequest roundtrip mismatch: %+v", roundtrip)
	}

	minRaw, err := json.Marshal(ApproveRequest{Op: ApproveOpConfirm, Title: "Simple"})
	if err != nil || string(minRaw) != `{"op":"confirm","title":"Simple"}` {
		t.Fatalf("minimal ApproveRequest json = %s err=%v", string(minRaw), err)
	}

	for _, badReq := range []ApproveRequest{
		{Title: "missing op"},
		{Op: "other", Title: "unknown op"},
		{Op: ApproveOpBash, Enforcement: "none", Title: "bad enforcement"},
		{Op: ApproveOpWrite, PathsTruncated: -1, Title: "negative truncated"},
	} {
		var perr *Error
		if err := ValidateApproveRequest(badReq); !errors.As(err, &perr) || perr.Code != CodeInvalidArgument {
			t.Fatalf("ValidateApproveRequest(%+v) got %v, want CodeInvalidArgument", badReq, err)
		}
	}
}
