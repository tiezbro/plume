package pluginapi

import (
	"encoding/json"
	"errors"
	"os"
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
	if V2_5Range != (VersionRange{Major: 2, MinMinor: 0, MaxMinor: 5}) {
		t.Fatalf("unexpected V2_5Range: %+v", V2_5Range)
	}
	if V2_6Range != (VersionRange{Major: 2, MinMinor: 0, MaxMinor: 6}) {
		t.Fatalf("unexpected V2_6Range: %+v", V2_6Range)
	}
	if HostAPIRange != V2_6Range {
		t.Fatalf("expected HostAPIRange == V2_6Range, got %+v", HostAPIRange)
	}

	cases := []struct {
		name       string
		host, peer VersionRange
		want       Version
	}{
		{"host_v26_peer_v20", HostAPIRange, V2_0Range, Version{Major: 2, Minor: 0}},
		{"host_v26_peer_v21", HostAPIRange, V2_1Range, Version{Major: 2, Minor: 1}},
		{"host_v26_peer_v22", HostAPIRange, V2_2Range, Version{Major: 2, Minor: 2}},
		{"host_v26_peer_v23", HostAPIRange, V2_3Range, Version{Major: 2, Minor: 3}},
		{"host_v26_peer_v24", HostAPIRange, V2_4Range, Version{Major: 2, Minor: 4}},
		{"host_v26_peer_v25", HostAPIRange, V2_5Range, Version{Major: 2, Minor: 5}},
		{"host_v26_peer_only_25", HostAPIRange, VersionRange{Major: 2, MinMinor: 5, MaxMinor: 5}, Version{Major: 2, Minor: 5}},
		{"host_v26_peer_v26", HostAPIRange, V2_6Range, Version{Major: 2, Minor: 6}},
		{"host_v26_peer_only_26", HostAPIRange, VersionRange{Major: 2, MinMinor: 6, MaxMinor: 6}, Version{Major: 2, Minor: 6}},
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
	if _, err := Negotiate(V2_4Range, VersionRange{Major: 2, MinMinor: 5, MaxMinor: 5}); err == nil {
		t.Fatal("v2.4 host must reject peer requiring minMinor=5")
	}
	if _, err := Negotiate(V2_5Range, VersionRange{Major: 2, MinMinor: 6, MaxMinor: 6}); err == nil {
		t.Fatal("v2.5 host must reject peer requiring minMinor=6")
	}
	if _, err := Negotiate(HostAPIRange, VersionRange{Major: 2, MinMinor: 7, MaxMinor: 7}); err == nil {
		t.Fatal("v2.6 host must reject peer requiring minMinor=7")
	}
}

func TestManifestV2RejectsLegacyExecutionField(t *testing.T) {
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
	if props.Get("execution") != nil {
		t.Fatal("legacy properties.execution must be removed from manifest-v2.schema.json")
	}
	manifestWithExec := `{
		"manifestVersion": 2,
		"id": "com.example.demo",
		"version": "1.0.0",
		"displayName": "Demo",
		"api": {"major": 2, "minMinor": 3, "maxMinor": 3},
		"runtime": "native-bin",
		"execution": "direct",
		"artifacts": {
			"darwin-arm64": {"path": "bin/darwin-arm64/plugin", "sha256": "` + validSHA + `"}
		}
	}`
	_, err = ParseManifest([]byte(manifestWithExec))
	var perr *Error
	if !errors.As(err, &perr) || perr.Code != CodeInvalidManifest {
		t.Fatalf("ParseManifest must reject legacy execution field with CodeInvalidManifest, got %v", err)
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
