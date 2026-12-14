// views_device_test.go 验证 diff_workspace / media_gallery 标准 RPC 常量、manifest-v2.schema.json 清旧同步、
// 全部强类型 DTO JSON 往返以及分页、路径穿越、危险链接与体积上限等安全边界反例。
package pluginapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

func TestDeviceViewRPCConstantsAndManifestSchema(t *testing.T) {
	rpcs := map[string]string{
		"diff_workspace.list":   DiffWorkspaceRPCList,
		"diff_workspace.detail": DiffWorkspaceRPCDetail,
		"diff_workspace.patch":  DiffWorkspaceRPCPatch,
		"diff_workspace.action": DiffWorkspaceRPCAction,
		"media_gallery.list":    MediaGalleryRPCList,
		"media_gallery.detail":  MediaGalleryRPCDetail,
		"media_gallery.action":  MediaGalleryRPCAction,
	}
	for want, got := range rpcs {
		if got != want {
			t.Fatalf("rpc constant mismatch: want %q, got %q", want, got)
		}
	}

	m := baseManifestForSlotTest([]UISlotDecl{
		{
			Kind:         UISlotPage,
			ID:           "diff-bench",
			Title:        "Diff Workspace",
			Presentation: PresentationHTML,
			Entry:        "ui/diff.html",
		},
		{
			Kind:         UISlotPanel,
			ID:           "media-lib",
			Title:        "Media Gallery",
			Presentation: PresentationHTML,
			Entry:        "ui/gallery.html",
		},
	})
	m.UIAssets = []AssetDigest{
		{Path: "ui/diff.html", SHA256: strings.Repeat("b", 64)},
		{Path: "ui/gallery.html", SHA256: strings.Repeat("c", 64)},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	parsed, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest with html diff/gallery slots failed: %v", err)
	}
	if len(parsed.UISlots) != 2 ||
		parsed.UISlots[0].Entry != "ui/diff.html" ||
		parsed.UISlots[1].Entry != "ui/gallery.html" {
		t.Fatalf("unexpected parsed slots: %+v", parsed.UISlots)
	}

	// 反例：外置包声明废弃 host_native / nativeView 或空入口大页/面板必须被 ParseManifest 拒载。
	for _, bad := range []string{
		`{"manifestVersion":2,"id":"com.acme.diff","version":"1.0.0","displayName":"Diff","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + strings.Repeat("a", 64) + `"}},"uiSlots":[{"kind":"page","id":"diff-bench","presentation":"host_native","nativeView":"diff_workspace"}]}`,
		`{"manifestVersion":2,"id":"com.acme.gallery","version":"1.0.0","displayName":"Gallery","api":{"major":2,"minMinor":0,"maxMinor":2},"runtime":"node","artifacts":{"any":{"path":"dist/index.mjs","sha256":"` + strings.Repeat("a", 64) + `"}},"uiSlots":[{"kind":"panel","id":"media-lib","presentation":"host_native","nativeView":"media_gallery"}]}`,
	} {
		if _, err := ParseManifest([]byte(bad)); err == nil {
			t.Fatalf("expected retired nativeView manifest rejected: %s", bad)
		}
	}

	// 验证 manifest-v2.schema.json 为严格 JSON 且已彻底移除废弃 nativeView 枚举值。
	schemaBytes, err := os.ReadFile("manifest-v2.schema.json")
	if err != nil {
		t.Fatalf("read manifest-v2.schema.json: %v", err)
	}
	if _, err := strictjson.Parse(schemaBytes, 24); err != nil {
		t.Fatalf("manifest-v2.schema.json invalid strict JSON: %v", err)
	}
	schemaText := string(schemaBytes)
	for _, tok := range []string{`"host_native"`, `"nativeView"`, `"diff_workspace"`, `"media_gallery"`} {
		if strings.Contains(schemaText, tok) {
			t.Fatalf("manifest-v2.schema.json must not contain retired %s", tok)
		}
	}
}

func TestDeviceViewSafetyHelpers(t *testing.T) {
	if !IsSafeMediaRef("media://sess-1/shot.png") || !IsSafeMediaRef("media://_screencap/2026/img.webp") {
		t.Fatal("expected valid media:// refs accepted")
	}
	for _, bad := range []string{
		"",
		"http://example.com/a.png",
		"media://",
		"media:///abs.png",
		"media://../escape.png",
		"media://sess/../other.png",
		"media://sess\\a.png",
		"media://sess/a:b.png",
		"media://sess/a\x00.png",
	} {
		if IsSafeMediaRef(bad) {
			t.Fatalf("expected unsafe mediaRef %q rejected", bad)
		}
	}

	if !IsSafeViewFilePath("pkg/pluginapi/views_device.go") || !IsSafeViewFilePath("README.md") {
		t.Fatal("expected valid relative file paths accepted")
	}
	for _, bad := range []string{
		"",
		"/etc/passwd",
		"a/",
		"../secret.go",
		"a/../b.go",
		"./a.go",
		"a//b.go",
		`a\b.go`,
		"C:file.go",
		"bad\npath.go",
		strings.Repeat("a", MaxViewPathBytes+1),
	} {
		if IsSafeViewFilePath(bad) {
			t.Fatalf("expected unsafe view file path %q rejected", bad)
		}
	}

	if !IsSafeHTTPURL("https://example.com/org/repo/pull/42?tab=files#diff-1") ||
		!IsSafeHTTPURL("http://localhost:8080/review/1") {
		t.Fatal("expected valid http(s) URLs accepted")
	}
	for _, bad := range []string{
		"",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"data:text/html,hi",
		"https:///no-host",
		"https://user:pass@example.com/a",
		"https://@example.com/a",
		"https://example.com/a b",
		"https://example.com/\n",
		"https://example.com/" + strings.Repeat("a", MaxViewURLLen),
	} {
		if IsSafeHTTPURL(bad) {
			t.Fatalf("expected unsafe URL %q rejected", bad)
		}
	}

	if err := ValidateViewPage(0, 0); err != nil {
		t.Fatalf("expected default page valid: %v", err)
	}
	if err := ValidateViewPage(20, MaxViewListLimit); err != nil {
		t.Fatalf("expected boundary page valid: %v", err)
	}
	for _, tc := range []struct{ off, lim int }{{-1, 10}, {0, -1}, {0, MaxViewListLimit + 1}} {
		if err := ValidateViewPage(tc.off, tc.lim); err == nil {
			t.Fatalf("expected page (%d,%d) rejected", tc.off, tc.lim)
		}
	}
}

func TestDiffWorkspaceDTORoundtripAndBounds(t *testing.T) {
	if DiffWorkspaceRPCList != "diff_workspace.list" ||
		DiffWorkspaceRPCDetail != "diff_workspace.detail" ||
		DiffWorkspaceRPCPatch != "diff_workspace.patch" ||
		DiffWorkspaceRPCAction != "diff_workspace.action" {
		t.Fatal("unexpected diff_workspace RPC method constants")
	}

	unreadFalse := false
	item := DiffWorkspaceItem{
		ID:            "pr-42",
		Title:         "Refactor transport layer",
		Subtitle:      "acme/plume #42",
		Repo:          "acme/plume",
		Number:        42,
		State:         "open",
		Author:        "alice",
		AvatarURL:     "https://example.com/avatar/alice.png",
		BranchHead:    "feat/transport",
		BranchBase:    "main",
		Draft:         false,
		Unread:        true,
		UpdatedAtUnix: 1700000100,
		Added:         120,
		Removed:       45,
		ChangedFiles:  3,
		Badges:        []DiffWorkspaceBadge{{Text: "needs-review", Tone: "warning", Icon: "eye"}},
		URL:           "https://example.com/acme/plume/pull/42",
		Untrusted:     true,
		Meta:          map[string]string{"sha": "abc1234", "scope": "core"},
	}

	listReq := DiffWorkspaceListRequest{Filter: "assigned", State: "open", Repo: "acme/plume", Query: "transport", Cursor: "c1", Offset: 0, Limit: 25, Refresh: true}
	listResp := DiffWorkspaceListResponse{
		Items:      []DiffWorkspaceItem{item},
		Total:      1,
		Offset:     0,
		Limit:      25,
		HasMore:    false,
		NextCursor: "c2",
		Unread:     1,
		Filters:    []string{"assigned", "mentions"},
		EmptyHint:  "No open items",
	}
	detailReq := DiffWorkspaceDetailRequest{ItemID: "pr-42", Refresh: true}
	detailResp := DiffWorkspaceDetailResponse{
		Item:           item,
		Body:           "Summary line 1\nSummary line 2",
		Untrusted:      true,
		TotalFiles:     2,
		TruncatedFiles: true,
		Files: []DiffWorkspaceFile{{
			Path:        "pkg/pluginapi/views_device.go",
			OldPath:     "pkg/pluginapi/old_views.go",
			Status:      "renamed",
			Added:       100,
			Removed:     20,
			Binary:      false,
			TooLarge:    false,
			PatchRef:    "ref-1",
			Version:     "v1",
			InlinePatch: "@@ -1,2 +1,3 @@\n+line\n",
		}},
		Comments: []DiffWorkspaceComment{{
			ID:            "cmt-1",
			Author:        "bob",
			AvatarURL:     "media://sess-1/bob.png",
			Body:          "Please check edge case.\nThanks!",
			Path:          "pkg/pluginapi/views_device.go",
			Line:          42,
			Side:          "right",
			CreatedAtUnix: 1700000200,
			Resolved:      false,
			Untrusted:     true,
		}},
		Checks: []DiffWorkspaceCheck{{
			Name:       "unit-tests",
			Status:     "completed",
			Conclusion: "success",
			Summary:    "All green",
			URL:        "https://example.com/runs/1",
		}},
		Actions: []DiffWorkspaceAction{{
			ID:           "approve",
			Label:        "Approve",
			Icon:         "check",
			Tone:         "success",
			Style:        "primary",
			Confirm:      "Approve this change?",
			RequiresBody: false,
		}},
	}
	patchReq := DiffWorkspacePatchRequest{ItemID: "pr-42", FilePath: "pkg/pluginapi/views_device.go", PatchRef: "ref-1", Version: "v1"}
	patchResp := DiffWorkspacePatchResponse{
		ItemID:    "pr-42",
		FilePath:  "pkg/pluginapi/views_device.go",
		PatchRef:  "ref-1",
		Version:   "v1",
		Patch:     "@@ -1 +1 @@\n-old\n+new\n",
		OldText:   "old\n",
		NewText:   "new\n",
		Binary:    false,
		Truncated: false,
		ByteSize:  24,
	}
	actReq := DiffWorkspaceActionRequest{
		ItemID:   "pr-42",
		ActionID: "comment",
		FilePath: "pkg/pluginapi/views_device.go",
		Line:     12,
		Body:     "Looks solid\nShip it",
		Params:   map[string]string{"mode": "single"},
	}
	actResp := DiffWorkspaceActionResponse{
		OK:              true,
		Message:         "Comment posted",
		RefreshList:     true,
		RefreshDetail:   true,
		Unread:          &unreadFalse,
		PromptText:      "Review PR #42\nCheck tests",
		OpenURL:         "https://example.com/acme/plume/pull/42",
		OpenSessionID:   "sess-42",
		DraftText:       "Please address review comments",
		AttachMediaRefs: []string{"media://sess-42/screenshot.png"},
	}

	assertDTOValidRoundtrip(t, "DiffWorkspaceListRequest", listReq, &DiffWorkspaceListRequest{}, "filter", "limit", "refresh")
	assertDTOValidRoundtrip(t, "DiffWorkspaceListResponse", listResp, &DiffWorkspaceListResponse{}, "branchHead", "branchBase", "changedFiles", "untrusted", "updatedAtUnix", "meta")
	assertDTOValidRoundtrip(t, "DiffWorkspaceDetailRequest", detailReq, &DiffWorkspaceDetailRequest{}, "itemId", "refresh")
	assertDTOValidRoundtrip(t, "DiffWorkspaceDetailResponse", detailResp, &DiffWorkspaceDetailResponse{}, "totalFiles", "truncatedFiles", "inlinePatch", "comments", "checks", "actions", "untrusted")
	assertDTOValidRoundtrip(t, "DiffWorkspacePatchRequest", patchReq, &DiffWorkspacePatchRequest{}, "itemId", "filePath", "patchRef", "version")
	assertDTOValidRoundtrip(t, "DiffWorkspacePatchResponse", patchResp, &DiffWorkspacePatchResponse{}, "oldText", "newText", "byteSize")
	assertDTOValidRoundtrip(t, "DiffWorkspaceActionRequest", actReq, &DiffWorkspaceActionRequest{}, "actionId", "filePath", "params")
	var gotActResp DiffWorkspaceActionResponse
	assertDTOValidRoundtrip(t, "DiffWorkspaceActionResponse", actResp, &gotActResp, "refreshList", "refreshDetail", "unread", "promptText", "openUrl", "openSessionId", "draftText", "attachMediaRefs")
	if gotActResp.Unread == nil || *gotActResp.Unread != false {
		t.Fatalf("expected Unread pointer false preserved, got %+v", gotActResp.Unread)
	}

	// 反例矩阵：越界分页、路径穿越、危险链接、非法 tone/side、超大 patch、非法 mediaRef。
	badCases := []struct {
		name string
		val  viewValidatable
	}{
		{"negative offset", DiffWorkspaceListRequest{Offset: -1}},
		{"oversized limit", DiffWorkspaceListRequest{Limit: MaxViewListLimit + 1}},
		{"item missing title", DiffWorkspaceItem{ID: "i1"}},
		{"item javascript url", DiffWorkspaceItem{ID: "i1", Title: "t", URL: "javascript:alert(1)"}},
		{"item negative added", DiffWorkspaceItem{ID: "i1", Title: "t", Added: -1}},
		{"badge invalid tone", DiffWorkspaceItem{ID: "i1", Title: "t", Badges: []DiffWorkspaceBadge{{Text: "ok", Tone: "purple"}}}},
		{"file traversal path", DiffWorkspaceDetailResponse{Item: item, Files: []DiffWorkspaceFile{{Path: "../etc/passwd"}}}},
		{"file unsafe oldPath", DiffWorkspaceDetailResponse{Item: item, Files: []DiffWorkspaceFile{{Path: "a.go", OldPath: "/abs.go"}}}},
		{"comment invalid side", DiffWorkspaceDetailResponse{Item: item, Comments: []DiffWorkspaceComment{{ID: "c1", Body: "hi", Side: "middle"}}}},
		{"comment empty body", DiffWorkspaceDetailResponse{Item: item, Comments: []DiffWorkspaceComment{{ID: "c1", Body: ""}}}},
		{"detail totalFiles smaller than files", DiffWorkspaceDetailResponse{Item: item, Files: []DiffWorkspaceFile{{Path: "a.go"}, {Path: "b.go"}}, TotalFiles: 1}},
		{"patch traversal filePath", DiffWorkspacePatchRequest{ItemID: "i1", FilePath: "a/../b.go"}},
		{"patch oversized combined text", DiffWorkspacePatchResponse{
			ItemID:   "i1",
			FilePath: "a.go",
			OldText:  strings.Repeat("a", MaxDiffWorkspacePatchBytes/2+1),
			NewText:  strings.Repeat("b", MaxDiffWorkspacePatchBytes/2+1),
		}},
		{"patch NUL control char", DiffWorkspacePatchResponse{ItemID: "i1", FilePath: "a.go", Patch: "abc\x00def"}},
		{"action response unsafe openUrl", DiffWorkspaceActionResponse{OK: true, OpenURL: "file:///etc/passwd"}},
		{"action response unsafe attachMediaRef", DiffWorkspaceActionResponse{OK: true, AttachMediaRefs: []string{"media://../escape.png"}}},
		{"action response attachMediaRefs overflow", DiffWorkspaceActionResponse{OK: true, AttachMediaRefs: makeMediaRefsForTest(MaxAttachMediaRefs + 1)}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.val.Validate()
			var perr *Error
			if !errors.As(err, &perr) || perr.Code != CodeInvalidArgument {
				t.Fatalf("expected CodeInvalidArgument for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestMediaGalleryAndMediaMetaDTORoundtripAndBounds(t *testing.T) {
	if MediaGalleryRPCList != "media_gallery.list" ||
		MediaGalleryRPCDetail != "media_gallery.detail" ||
		MediaGalleryRPCAction != "media_gallery.action" {
		t.Fatal("unexpected media_gallery RPC method constants")
	}

	mgItem := MediaGalleryItem{
		ID:            "img-1",
		MediaRef:      "media://sess-1/gen-1.png",
		ThumbRef:      "media://sess-1/gen-1-thumb.webp",
		MIME:          "image/png",
		Width:         1024,
		Height:        1024,
		Title:         "Studio Concept",
		Prompt:        "Minimalist feather icon\non clean backdrop",
		Model:         "imagen-3",
		AspectRatio:   "1:1",
		SessionID:     "sess-1",
		SessionTitle:  "Brand Assets",
		CreatedAtUnix: 1700000500,
		BatchIndex:    0,
		Kind:          "generated",
		FamilySize:    2,
		ParentIDs:     []string{"img-0"},
		ChildIDs:      []string{"img-2"},
		Actions:       []MediaGalleryAction{{ID: "attach", Label: "Attach to draft", Icon: "paperclip", Tone: "info"}},
	}
	mgListReq := MediaGalleryListRequest{SessionID: "sess-1", Kind: "generated", Query: "feather", Cursor: "cur-1", Offset: 0, Limit: 40, Refresh: true}
	mgListResp := MediaGalleryListResponse{
		Items:        []MediaGalleryItem{mgItem},
		Total:        1,
		Offset:       0,
		Limit:        40,
		HasMore:      false,
		NextCursor:   "cur-2",
		EmptyLibrary: false,
	}
	mgDetailReq := MediaGalleryDetailRequest{ItemID: "img-1"}
	mgDetailResp := MediaGalleryDetailResponse{
		Item:   mgItem,
		Family: []MediaGalleryItem{mgItem},
		Edges:  []MediaGalleryLineageEdge{{ParentID: "img-0", ChildID: "img-1", Relation: "edit"}},
		Actions: []MediaGalleryAction{
			{ID: "annotate", Label: "Annotate", Icon: "pencil"},
		},
	}
	mgActReq := MediaGalleryActionRequest{ItemID: "img-1", ActionID: "attach", Params: map[string]string{"mode": "append"}}
	mgActResp := MediaGalleryActionResponse{
		OK:               true,
		Message:          "Attached",
		SelectItemID:     "img-1",
		Refresh:          true,
		AttachMediaRefs:  []string{"media://sess-1/gen-1.png"},
		DraftText:        "Refine lighting",
		CopyMediaRef:     "media://sess-1/gen-1.png",
		AnnotateMediaRef: "media://sess-1/gen-1.png",
		OpenSessionID:    "sess-1",
	}
	metaReq := MediaListMetaRequest{SessionID: "sess-1", Offset: 0, Limit: 50}
	metaResp := MediaListMetaResponse{
		SessionID: "sess-1",
		Items: []MediaMetaItem{{
			MediaRef:      "media://sess-1/gen-1.png",
			ThumbRef:      "media://sess-1/gen-1-thumb.webp",
			SessionID:     "sess-1",
			MIME:          "image/png",
			Size:          65536,
			Width:         1024,
			Height:        1024,
			UpdatedAtUnix: 1700000600,
		}},
		Total:   1,
		Offset:  0,
		Limit:   50,
		HasMore: false,
	}

	assertDTOValidRoundtrip(t, "MediaGalleryListRequest", mgListReq, &MediaGalleryListRequest{}, "sessionId", "kind", "limit")
	assertDTOValidRoundtrip(t, "MediaGalleryListResponse", mgListResp, &MediaGalleryListResponse{}, "mediaRef", "thumbRef", "aspectRatio", "sessionTitle", "familySize", "parentIds", "childIds")
	assertDTOValidRoundtrip(t, "MediaGalleryDetailRequest", mgDetailReq, &MediaGalleryDetailRequest{}, "itemId")
	assertDTOValidRoundtrip(t, "MediaGalleryDetailResponse", mgDetailResp, &MediaGalleryDetailResponse{}, "family", "edges", "parentId", "childId", "relation", "actions")
	assertDTOValidRoundtrip(t, "MediaGalleryActionRequest", mgActReq, &MediaGalleryActionRequest{}, "itemId", "actionId", "params")
	assertDTOValidRoundtrip(t, "MediaGalleryActionResponse", mgActResp, &MediaGalleryActionResponse{}, "selectItemId", "attachMediaRefs", "draftText", "copyMediaRef", "annotateMediaRef", "openSessionId")
	assertDTOValidRoundtrip(t, "MediaListMetaRequest", metaReq, &MediaListMetaRequest{}, "sessionId", "limit")
	assertDTOValidRoundtrip(t, "MediaListMetaResponse", metaResp, &MediaListMetaResponse{}, "mediaRef", "thumbRef", "size", "width", "height", "updatedAtUnix", "hasMore")

	// EmptyLibrary true 显式往返。
	emptyResp := MediaGalleryListResponse{Items: []MediaGalleryItem{}, EmptyLibrary: true}
	assertDTOValidRoundtrip(t, "MediaGalleryListResponse.Empty", emptyResp, &MediaGalleryListResponse{}, "emptyLibrary")

	if MaxAttachMediaRefs != 16 {
		t.Fatalf("expected MaxAttachMediaRefs=16, got %d", MaxAttachMediaRefs)
	}
	if err := (MediaGalleryActionResponse{OK: true, AttachMediaRefs: makeMediaRefsForTest(MaxAttachMediaRefs)}).Validate(); err != nil {
		t.Fatalf("expected %d attachMediaRefs accepted, got %v", MaxAttachMediaRefs, err)
	}

	badCases := []struct {
		name string
		val  viewValidatable
	}{
		{"gallery item non-media ref", MediaGalleryItem{ID: "i1", MediaRef: "https://example.com/a.png"}},
		{"gallery item unsafe thumbRef", MediaGalleryItem{ID: "i1", MediaRef: "media://s/a.png", ThumbRef: "media://../b.png"}},
		{"gallery item negative width", MediaGalleryItem{ID: "i1", MediaRef: "media://s/a.png", Width: -10}},
		{"lineage self-loop", MediaGalleryDetailResponse{Item: mgItem, Edges: []MediaGalleryLineageEdge{{ParentID: "i1", ChildID: "i1", Relation: "edit"}}}},
		{"lineage empty parent", MediaGalleryDetailResponse{Item: mgItem, Edges: []MediaGalleryLineageEdge{{ParentID: "", ChildID: "i2"}}}},
		{"gallery action response bad copyMediaRef", MediaGalleryActionResponse{OK: true, CopyMediaRef: "file:///a.png"}},
		{"gallery action response bad annotateMediaRef", MediaGalleryActionResponse{OK: true, AnnotateMediaRef: "media://s/../a.png"}},
		{"gallery action response attachMediaRefs overflow", MediaGalleryActionResponse{OK: true, AttachMediaRefs: makeMediaRefsForTest(MaxAttachMediaRefs + 1)}},
		{"gallery list limit overflow", MediaGalleryListRequest{Limit: MaxViewListLimit + 1}},
		{"media meta negative size", MediaMetaItem{MediaRef: "media://s/a.png", Size: -1}},
		{"media meta unsafe ref", MediaMetaItem{MediaRef: "media://../a.png"}},
		{"media list meta negative offset", MediaListMetaRequest{Offset: -2}},
		{"media list meta limit overflow", MediaListMetaRequest{Limit: MaxViewListLimit + 1}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.val.Validate()
			var perr *Error
			if !errors.As(err, &perr) || perr.Code != CodeInvalidArgument {
				t.Fatalf("expected CodeInvalidArgument for %s, got %v", tc.name, err)
			}
		})
	}
}

func assertDTOValidRoundtrip[T viewValidatable](t *testing.T, name string, in T, dst *T, wantKeys ...string) {
	t.Helper()
	if err := in.Validate(); err != nil {
		t.Fatalf("%s Validate failed: %v", name, err)
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("%s Marshal failed: %v", name, err)
	}
	for _, key := range wantKeys {
		if !strings.Contains(string(raw), `"`+key+`"`) {
			t.Fatalf("%s JSON missing key %q: %s", name, key, string(raw))
		}
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		t.Fatalf("%s Unmarshal failed: %v", name, err)
	}
	if err := (*dst).Validate(); err != nil {
		t.Fatalf("%s roundtrip Validate failed: %v", name, err)
	}
}

func makeMediaRefsForTest(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("media://sess-1/img-%d.png", i)
	}
	return out
}
