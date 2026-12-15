package capext

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

func testMakePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png %dx%d: %v", w, h, err)
	}
	return buf.Bytes()
}

type fakeSessionMediaStore struct {
	bySession     map[string][]string
	objects       map[string]extFakeMediaItem
	overrideSizes map[string]int
	readCalls     int
	rangeCalls    int
	listCalls     int
	saveCalls     int
}

func (f *fakeSessionMediaStore) Save(_ context.Context, sessionID, _ string, _ []byte) (string, error) {
	f.saveCalls++
	return "media://" + sessionID + "/saved.png", nil
}

func (f *fakeSessionMediaStore) Read(_ context.Context, _ string, mediaRef string) (string, []byte, error) {
	f.readCalls++
	item, ok := f.objects[mediaRef]
	if !ok {
		return "", nil, os.ErrNotExist
	}
	return item.mime, append([]byte(nil), item.data...), nil
}

func (f *fakeSessionMediaStore) List(_ context.Context, sessionID string) ([]string, error) {
	f.listCalls++
	return append([]string(nil), f.bySession[sessionID]...), nil
}

type fakeRangeSessionMediaStore struct {
	fakeSessionMediaStore
}

func (f *fakeRangeSessionMediaStore) ReadRange(
	_ context.Context,
	_ string,
	mediaRef string,
	offset, maxBytes int,
) (string, []byte, int, error) {
	f.rangeCalls++
	item, ok := f.objects[mediaRef]
	if !ok {
		return "", nil, 0, os.ErrNotExist
	}
	total := len(item.data)
	if forced, has := f.overrideSizes[mediaRef]; has {
		total = forced
	}
	start := min(offset, len(item.data))
	end := min(start+maxBytes, len(item.data))
	return item.mime, append([]byte(nil), item.data[start:end]...), total, nil
}

type fakeMediaMetaStore struct {
	fakeSessionMediaStore
	metaBySession map[string][]MediaMetaItem
	listMetaCalls int
}

func (f *fakeMediaMetaStore) ListMeta(_ context.Context, sessionID string) ([]MediaMetaItem, error) {
	f.listMetaCalls++
	return append([]MediaMetaItem(nil), f.metaBySession[sessionID]...), nil
}

func TestAuthorizeMediaSessionAndRefValidation(t *testing.T) {
	for _, tc := range []struct {
		name      string
		caller    string
		requested string
		wantSID   string
		wantCode  pluginapi.Code
	}{
		{name: "blank defaults to caller", caller: "sess-a", requested: "", wantSID: "sess-a"},
		{name: "same session allowed", caller: "sess-a", requested: "sess-a", wantSID: "sess-a"},
		{name: "shared imagegen allowed", caller: "sess-a", requested: MediaNamespaceImageGen, wantSID: MediaNamespaceImageGen},
		{name: "shared screencap allowed", caller: "sess-a", requested: MediaNamespaceScreenCap, wantSID: MediaNamespaceScreenCap},
		{name: "shared session allowed", caller: "sess-a", requested: MediaNamespaceSession, wantSID: MediaNamespaceSession},
		{name: "empty caller can read shared namespace", caller: "", requested: MediaNamespaceImageGen, wantSID: MediaNamespaceImageGen},
		{name: "cross session denied", caller: "sess-a", requested: "sess-b", wantCode: pluginapi.CodePermissionDenied},
		{name: "empty caller cannot read foreign session", caller: "", requested: "sess-b", wantCode: pluginapi.CodePermissionDenied},
		{name: "empty caller and requested invalid", caller: "", requested: "", wantCode: pluginapi.CodeInvalidArgument},
		{name: "traversal requested invalid", caller: "sess-a", requested: "../sess-b", wantCode: pluginapi.CodeInvalidArgument},
		{name: "nested requested invalid", caller: "sess-a", requested: "sess-a/sub", wantCode: pluginapi.CodeInvalidArgument},
		{name: "dotdot requested invalid", caller: "sess-a", requested: "..", wantCode: pluginapi.CodeInvalidArgument},
		{name: "unsafe caller invalid", caller: "../bad", requested: MediaNamespaceImageGen, wantCode: pluginapi.CodeInvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := AuthorizeMediaSession(tc.caller, tc.requested)
			if tc.wantCode != "" {
				extAssertErrCode(t, err, tc.wantCode)
				return
			}
			if err != nil || got != tc.wantSID {
				t.Fatalf("AuthorizeMediaSession(%q, %q) = (%q, %v), want (%q, nil)", tc.caller, tc.requested, got, err, tc.wantSID)
			}
		})
	}

	for _, tc := range []struct {
		name     string
		caller   string
		ref      string
		wantSID  string
		wantFile string
		wantCode pluginapi.Code
	}{
		{name: "single segment bound to caller", caller: "sess-a", ref: "media://shot.png", wantSID: "sess-a", wantFile: "shot.png"},
		{name: "same session two segment", caller: "sess-a", ref: "media://sess-a/shot.png", wantSID: "sess-a", wantFile: "shot.png"},
		{name: "shared imagegen two segment", caller: "sess-a", ref: "media://_imagegen/gen-1.webp", wantSID: "_imagegen", wantFile: "gen-1.webp"},
		{name: "shared screencap two segment", caller: "sess-a", ref: "media://_screencap/cap-1.png", wantSID: "_screencap", wantFile: "cap-1.png"},
		{name: "shared session two segment", caller: "sess-a", ref: "media://_session/att-1.pdf", wantSID: "_session", wantFile: "att-1.pdf"},
		{name: "unauthorized cross session denied", caller: "sess-a", ref: "media://sess-b/secret.png", wantCode: pluginapi.CodePermissionDenied},
		{name: "non media scheme invalid", caller: "sess-a", ref: "file:///etc/passwd", wantCode: pluginapi.CodeInvalidArgument},
		{name: "empty path invalid", caller: "sess-a", ref: "media://", wantCode: pluginapi.CodeInvalidArgument},
		{name: "traversal invalid", caller: "sess-a", ref: "media://sess-a/../secret.png", wantCode: pluginapi.CodeInvalidArgument},
		{name: "three segments invalid", caller: "sess-a", ref: "media://sess-a/sub/a.png", wantCode: pluginapi.CodeInvalidArgument},
		{name: "double slash invalid", caller: "sess-a", ref: "media://sess-a//a.png", wantCode: pluginapi.CodeInvalidArgument},
		{name: "hidden file invalid", caller: "sess-a", ref: "media://sess-a/.env", wantCode: pluginapi.CodeInvalidArgument},
		{name: "single segment without caller invalid", caller: "", ref: "media://shot.png", wantCode: pluginapi.CodeInvalidArgument},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sid, file, err := ValidateAuthorizedMediaRef(tc.caller, tc.ref)
			if tc.wantCode != "" {
				extAssertErrCode(t, err, tc.wantCode)
				return
			}
			if err != nil || sid != tc.wantSID || file != tc.wantFile {
				t.Fatalf("ValidateAuthorizedMediaRef(%q, %q) = (%q, %q, %v), want (%q, %q, nil)", tc.caller, tc.ref, sid, file, err, tc.wantSID, tc.wantFile)
			}
		})
	}
}

func TestMediaListMetaWithMetaOpsAndPagination(t *testing.T) {
	ctx := context.Background()
	store := &fakeMediaMetaStore{
		metaBySession: map[string][]MediaMetaItem{
			"sess-a": {
				{MediaRef: "media://sess-a/b.png", ThumbRef: "media://sess-a/b-thumb.png", MIME: "image/png", Size: 2048, Width: 640, Height: 480, UpdatedAtUnix: 100},
				{MediaRef: "media://sess-a/a.png", MIME: "image/png", Size: 1024, Width: 320, Height: 240, UpdatedAtUnix: 200},
				{MediaRef: "media://sess-a/c.pdf", MIME: "application/pdf", Size: 4096, UpdatedAtUnix: 200},
				{MediaRef: "media://sess-other/leaked.png", MIME: "image/png", Size: 99, UpdatedAtUnix: 999},
			},
			MediaNamespaceImageGen: {
				{MediaRef: "media://_imagegen/gen-1.png", MIME: "image/png", Size: 512, Width: 512, Height: 512, UpdatedAtUnix: 300},
			},
		},
	}

	r := capimpl.New(capimpl.Config{})
	registerModelMediaExtHandlers(r, Deps{MediaOps: store})
	r.BindCall("call-a", "com.example.gallery", "", 0, &agent.ToolContext{SessionID: "sess-a"})
	caller := capgate.CallerIdentity{PluginID: "com.example.gallery"}

	page1Raw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "list_meta", CallID: "call-a",
		Payload: extMustJSON(t, map[string]any{"offset": 0, "limit": 2}),
	})
	if err != nil {
		t.Fatalf("list_meta page1 failed: %v", err)
	}
	var page1 mediaListMetaResponse
	if err := json.Unmarshal(page1Raw, &page1); err != nil {
		t.Fatalf("decode page1: %v", err)
	}
	if page1.SessionID != "sess-a" || page1.Total != 3 || page1.Offset != 0 || page1.Limit != 2 || !page1.HasMore {
		t.Fatalf("unexpected page1 metadata: %+v", page1)
	}
	if len(page1.Items) != 2 || page1.Items[0].MediaRef != "media://sess-a/a.png" || page1.Items[1].MediaRef != "media://sess-a/c.pdf" {
		t.Fatalf("unexpected page1 deterministic order: %+v", page1.Items)
	}
	if page1.Items[0].ThumbRef != "media://sess-a/a.png" || page1.Items[0].SessionID != "sess-a" || page1.Items[0].Width != 320 {
		t.Fatalf("unexpected image item normalization: %+v", page1.Items[0])
	}
	if page1.Items[1].ThumbRef != "" {
		t.Fatalf("non-image item should not fabricate thumbRef: %+v", page1.Items[1])
	}

	page2Raw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "list_meta", CallID: "call-a",
		Payload: extMustJSON(t, map[string]any{"offset": 2, "limit": 2}),
	})
	if err != nil {
		t.Fatalf("list_meta page2 failed: %v", err)
	}
	var page2 mediaListMetaResponse
	if err := json.Unmarshal(page2Raw, &page2); err != nil {
		t.Fatalf("decode page2: %v", err)
	}
	if page2.HasMore || len(page2.Items) != 1 || page2.Items[0].ThumbRef != "media://sess-a/b-thumb.png" {
		t.Fatalf("unexpected page2 response: %+v", page2)
	}
	if store.listMetaCalls != 2 || store.listCalls != 0 {
		t.Fatalf("expected MediaMetaOps.ListMeta fast path without fallback: listMeta=%d list=%d", store.listMetaCalls, store.listCalls)
	}

	// 验证共享命名空间 _imagegen 允许跨会话读取，且超上限 limit 自动夹紧为 200（与 pluginapi.MaxViewListLimit 对齐）。
	sharedRaw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "list_meta", CallID: "call-a",
		Payload: extMustJSON(t, map[string]any{"sessionId": MediaNamespaceImageGen, "limit": 9999}),
	})
	if err != nil {
		t.Fatalf("list_meta _imagegen failed: %v", err)
	}
	var sharedResp mediaListMetaResponse
	if err := json.Unmarshal(sharedRaw, &sharedResp); err != nil {
		t.Fatalf("decode shared list_meta: %v", err)
	}
	if MaxMediaListLimit != 200 || sharedResp.SessionID != MediaNamespaceImageGen || sharedResp.Limit != 200 || len(sharedResp.Items) != 1 {
		t.Fatalf("unexpected shared list_meta response: %+v", sharedResp)
	}

	// 负分页参数应返回 CodeInvalidArgument。
	for _, bad := range []map[string]any{{"offset": -1}, {"limit": -5}} {
		_, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapMediaRW, Action: "list_meta", CallID: "call-a",
			Payload: extMustJSON(t, bad),
		})
		extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)
	}
}

func TestMediaListMetaFallbackDecodesPNGAndSkipsOversized(t *testing.T) {
	ctx := context.Background()
	pngSmall := testMakePNG(t, 37, 21)
	pngLarge := testMakePNG(t, 12, 9)

	store := &fakeRangeSessionMediaStore{
		fakeSessionMediaStore: fakeSessionMediaStore{
			bySession: map[string][]string{
				"sess-fb": {
					"media://sess-fb/z-note.pdf",
					"media://sess-fb/a-small.png",
					"media://sess-fb/m-huge.png",
					"media://sess-other/leaked.png",
				},
			},
			objects: map[string]extFakeMediaItem{
				"media://sess-fb/a-small.png": {mime: "image/png", data: pngSmall},
				"media://sess-fb/m-huge.png":  {mime: "image/png", data: pngLarge},
				"media://sess-fb/z-note.pdf":  {mime: "application/pdf", data: []byte("%PDF-1.4")},
			},
			overrideSizes: map[string]int{
				"media://sess-fb/m-huge.png": mediaMetaDecodeMaxBytes + 1,
			},
		},
	}

	r := capimpl.New(capimpl.Config{})
	registerModelMediaExtHandlers(r, Deps{MediaOps: store})
	r.BindCall("call-fb", "com.example.gallery", "", 0, &agent.ToolContext{SessionID: "sess-fb"})
	caller := capgate.CallerIdentity{PluginID: "com.example.gallery"}

	raw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "list_meta", CallID: "call-fb",
		Payload: extMustJSON(t, map[string]any{"offset": 0, "limit": 2}),
	})
	if err != nil {
		t.Fatalf("fallback list_meta failed: %v", err)
	}
	var resp mediaListMetaResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("decode fallback list_meta: %v", err)
	}
	if resp.Total != 3 || !resp.HasMore || len(resp.Items) != 2 || resp.Limit != 2 {
		t.Fatalf("unexpected fallback pagination: %+v", resp)
	}
	// 第一条为小体积 PNG，应成功推导宽高 37x21 与 thumbRef。
	small := resp.Items[0]
	if small.MediaRef != "media://sess-fb/a-small.png" || small.Width != 37 || small.Height != 21 ||
		small.Size != int64(len(pngSmall)) || small.MIME != "image/png" || small.ThumbRef != small.MediaRef {
		t.Fatalf("unexpected small png meta: %+v", small)
	}
	// 第二条体积超过 4 MiB 上限，应保留 Size 与 MIME 但跳过解码宽高。
	huge := resp.Items[1]
	if huge.MediaRef != "media://sess-fb/m-huge.png" || huge.Size != int64(mediaMetaDecodeMaxBytes+1) || huge.Width != 0 || huge.Height != 0 {
		t.Fatalf("expected oversized image to skip dimension decode, got: %+v", huge)
	}
	// 仅对当前页的 2 条触发读取，未触碰第 3 条 PDF。
	if store.rangeCalls != 2 || store.readCalls != 0 {
		t.Fatalf("expected page-scoped range reads=2 full reads=0, got range=%d read=%d", store.rangeCalls, store.readCalls)
	}

	// 验证不实现 mediaRangeReader 的纯 MediaOps 也能通过 ops.Read 回退解码 PNG 宽高。
	plainStore := &fakeSessionMediaStore{
		bySession: map[string][]string{"sess-plain": {"media://sess-plain/icon.png"}},
		objects:   map[string]extFakeMediaItem{"media://sess-plain/icon.png": {mime: "image/png", data: pngSmall}},
	}
	rPlain := capimpl.New(capimpl.Config{})
	registerModelMediaExtHandlers(rPlain, Deps{MediaOps: plainStore})
	rPlain.BindCall("call-plain", "com.example.gallery", "", 0, &agent.ToolContext{SessionID: "sess-plain"})
	plainRaw, err := rPlain.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "list_meta", CallID: "call-plain",
	})
	if err != nil {
		t.Fatalf("plain fallback list_meta failed: %v", err)
	}
	var plainResp mediaListMetaResponse
	if err := json.Unmarshal(plainRaw, &plainResp); err != nil {
		t.Fatalf("decode plain list_meta: %v", err)
	}
	if len(plainResp.Items) != 1 || plainResp.Items[0].Width != 37 || plainResp.Items[0].Height != 21 || plainResp.Limit != DefaultMediaListLimit {
		t.Fatalf("unexpected plain fallback meta: %+v", plainResp)
	}
}

func TestMediaCrossSessionAuthAndSharedRead(t *testing.T) {
	ctx := context.Background()
	pngBytes := testMakePNG(t, 10, 10)
	store := &fakeSessionMediaStore{
		bySession: map[string][]string{
			"sess-a":               {"media://sess-a/own.png"},
			"sess-b":               {"media://sess-b/secret.png"},
			MediaNamespaceImageGen: {"media://_imagegen/gen.png"},
		},
		objects: map[string]extFakeMediaItem{
			"media://sess-a/own.png":    {mime: "image/png", data: pngBytes},
			"media://sess-b/secret.png": {mime: "image/png", data: []byte("secret")},
			"media://_imagegen/gen.png": {mime: "image/png", data: pngBytes},
		},
	}

	r := capimpl.New(capimpl.Config{})
	registerModelMediaExtHandlers(r, Deps{MediaOps: store})
	r.BindCall("call-a", "com.example.gallery", "", 0, &agent.ToolContext{SessionID: "sess-a"})
	caller := capgate.CallerIdentity{PluginID: "com.example.media"}

	// 受控共享命名空间 _imagegen 允许 list 与 read。
	listRaw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "list", CallID: "call-a",
		Payload: extMustJSON(t, map[string]any{"sessionId": MediaNamespaceImageGen}),
	})
	if err != nil || !strings.Contains(string(listRaw), "media://_imagegen/gen.png") {
		t.Fatalf("expected _imagegen list to succeed, got raw=%s err=%v", listRaw, err)
	}

	readSharedRaw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "read", CallID: "call-a",
		Payload: extMustJSON(t, map[string]any{"mediaRef": "media://_imagegen/gen.png"}),
	})
	if err != nil {
		t.Fatalf("expected _imagegen read to succeed, got %v", err)
	}
	var readResp struct {
		DataBase64 string `json:"dataBase64"`
	}
	if err := json.Unmarshal(readSharedRaw, &readResp); err != nil || readResp.DataBase64 != base64.StdEncoding.EncodeToString(pngBytes) {
		t.Fatalf("unexpected shared read response: %s err=%v", readSharedRaw, err)
	}

	// 未授权跨会话 list、list_meta 与 read 必须严格返回 CodePermissionDenied，且严禁触碰底层存储。
	readsBefore := store.readCalls
	listsBefore := store.listCalls
	for _, tc := range []struct {
		action  string
		payload map[string]any
	}{
		{action: "list", payload: map[string]any{"sessionId": "sess-b"}},
		{action: "list_meta", payload: map[string]any{"sessionId": "sess-b"}},
		{action: "read", payload: map[string]any{"mediaRef": "media://sess-b/secret.png"}},
		{action: "read", payload: map[string]any{"uri": "media://sess-b/secret.png", "offset": 0, "maxBytes": 64}},
	} {
		_, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapMediaRW, Action: tc.action, CallID: "call-a",
			Payload: extMustJSON(t, tc.payload),
		})
		extAssertErrCode(t, err, pluginapi.CodePermissionDenied)
	}
	if store.readCalls != readsBefore || store.listCalls != listsBefore {
		t.Fatalf("denied cross-session requests must not reach MediaOps: readDelta=%d listDelta=%d", store.readCalls-readsBefore, store.listCalls-listsBefore)
	}
}

func TestMediaRWEmptySessionGatewayPolicy(t *testing.T) {
	ctx := context.Background()
	pngBytes := testMakePNG(t, 16, 12)
	store := &fakeSessionMediaStore{
		bySession: map[string][]string{
			MediaNamespaceImageGen:  {"media://_imagegen/gen.png"},
			MediaNamespaceScreenCap: {"media://_screencap/cap.png"},
			MediaNamespaceSession:   {"media://_session/att.png"},
			"sess-private":          {"media://sess-private/secret.png"},
		},
		objects: map[string]extFakeMediaItem{
			"media://_imagegen/gen.png":       {mime: "image/png", data: pngBytes},
			"media://_screencap/cap.png":      {mime: "image/png", data: pngBytes},
			"media://_session/att.png":        {mime: "image/png", data: pngBytes},
			"media://sess-private/secret.png": {mime: "image/png", data: []byte("secret")},
		},
	}

	r := capimpl.New(capimpl.Config{})
	registerModelMediaExtHandlers(r, Deps{MediaOps: store})
	caller := capgate.CallerIdentity{PluginID: "com.example.gallery"}

	// 无活跃会话时，三个受控共享命名空间均可通过网关 list/list_meta/read/validate_* 放行。
	for _, ns := range []string{MediaNamespaceImageGen, MediaNamespaceScreenCap, MediaNamespaceSession} {
		listRaw, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapMediaRW, Action: "list",
			Payload: extMustJSON(t, map[string]any{"sessionId": ns}),
		})
		if err != nil || !strings.Contains(string(listRaw), "media://"+ns+"/") {
			t.Fatalf("empty session list(%s) failed: raw=%s err=%v", ns, listRaw, err)
		}
		metaRaw, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapMediaRW, Action: "list_meta",
			Payload: extMustJSON(t, map[string]any{"sessionId": ns}),
		})
		var metaResp mediaListMetaResponse
		if err != nil || json.Unmarshal(metaRaw, &metaResp) != nil || metaResp.SessionID != ns || len(metaResp.Items) != 1 || metaResp.Items[0].Width != 16 {
			t.Fatalf("empty session list_meta(%s) failed: raw=%s err=%v", ns, metaRaw, err)
		}
	}
	for _, tc := range []struct {
		action  string
		payload map[string]any
	}{
		{action: "read", payload: map[string]any{"mediaRef": "media://_imagegen/gen.png"}},
		{action: "validate_attach", payload: map[string]any{"mediaRefs": []string{"media://_imagegen/gen.png"}}},
		{action: "validate_clipboard", payload: map[string]any{"mediaRef": "media://_screencap/cap.png"}},
	} {
		if _, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapMediaRW, Action: tc.action,
			Payload: extMustJSON(t, tc.payload),
		}); err != nil {
			t.Fatalf("empty session %s on shared namespace failed: %v", tc.action, err)
		}
	}

	// 反例：无活跃会话时 save / 空目标 / 单段引用 / 非法 SessionID 返回 CodeInvalidArgument；访问他会话严格返回 CodePermissionDenied。
	readsBefore := store.readCalls
	listsBefore := store.listCalls
	for _, tc := range []struct {
		action   string
		sessID   string
		payload  map[string]any
		wantCode pluginapi.Code
	}{
		{action: "save", payload: map[string]any{"mime": "image/png", "dataBase64": base64.StdEncoding.EncodeToString(pngBytes)}, wantCode: pluginapi.CodeInvalidArgument},
		{action: "list", payload: map[string]any{}, wantCode: pluginapi.CodeInvalidArgument},
		{action: "list_meta", payload: map[string]any{}, wantCode: pluginapi.CodeInvalidArgument},
		{action: "read", payload: map[string]any{"mediaRef": "media://orphan.png"}, wantCode: pluginapi.CodeInvalidArgument},
		{action: "validate_attach", payload: map[string]any{"mediaRefs": []string{"media://orphan.png"}}, wantCode: pluginapi.CodeInvalidArgument},
		{action: "validate_clipboard", payload: map[string]any{"mediaRef": "media://orphan.png"}, wantCode: pluginapi.CodeInvalidArgument},
		{action: "list", sessID: "../evil", payload: map[string]any{"sessionId": MediaNamespaceImageGen}, wantCode: pluginapi.CodeInvalidArgument},
		{action: "list", payload: map[string]any{"sessionId": "sess-private"}, wantCode: pluginapi.CodePermissionDenied},
		{action: "list_meta", payload: map[string]any{"sessionId": "sess-private"}, wantCode: pluginapi.CodePermissionDenied},
		{action: "read", payload: map[string]any{"mediaRef": "media://sess-private/secret.png"}, wantCode: pluginapi.CodePermissionDenied},
		{action: "validate_attach", payload: map[string]any{"mediaRefs": []string{"media://sess-private/secret.png"}}, wantCode: pluginapi.CodePermissionDenied},
		{action: "validate_clipboard", payload: map[string]any{"mediaRef": "media://sess-private/secret.png"}, wantCode: pluginapi.CodePermissionDenied},
	} {
		_, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapMediaRW, Action: tc.action, SessionID: tc.sessID,
			Payload: extMustJSON(t, tc.payload),
		})
		extAssertErrCode(t, err, tc.wantCode)
	}
	if store.readCalls != readsBefore || store.listCalls != listsBefore || store.saveCalls != 0 {
		t.Fatalf("rejected empty-session requests must not reach MediaOps: readDelta=%d listDelta=%d save=%d", store.readCalls-readsBefore, store.listCalls-listsBefore, store.saveCalls)
	}
}

func TestValidateAttachAndClipboardMediaRefs(t *testing.T) {
	// ValidateAttachMediaRefs：去重保序、单段规范化、共享命名空间放行。
	got, err := ValidateAttachMediaRefs("sess-a", []string{
		"media://own.png",
		"media://_imagegen/gen-1.png",
		"media://sess-a/own.png",
		"media://_session/report.pdf",
	}, 0)
	if err != nil {
		t.Fatalf("ValidateAttachMediaRefs failed: %v", err)
	}
	want := []string{
		"media://sess-a/own.png",
		"media://_imagegen/gen-1.png",
		"media://_session/report.pdf",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("attach order mismatch at %d: got=%q want=%q", i, got[i], want[i])
		}
	}

	// 反例：空列表、负上限、超上限、非法引用、任一跨会话越权均拒绝。
	_, err = ValidateAttachMediaRefs("sess-a", nil, 0)
	extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)
	_, err = ValidateAttachMediaRefs("sess-a", []string{"media://sess-a/a.png"}, -1)
	extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)
	_, err = ValidateAttachMediaRefs("sess-a", []string{"media://sess-a/a.png", "media://sess-a/b.png"}, 1)
	extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)
	_, err = ValidateAttachMediaRefs("sess-a", []string{"media://sess-a/a.png", "media://../bad.png"}, 4)
	extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)
	_, err = ValidateAttachMediaRefs("sess-a", []string{"media://sess-a/a.png", "media://sess-b/stolen.png"}, 4)
	extAssertErrCode(t, err, pluginapi.CodePermissionDenied)

	// ValidateClipboardMediaRef：授权图片放行，非图片与越权严格拒绝。
	for _, ref := range []string{"media://shot.png", "media://sess-a/shot.JPG", "media://_screencap/cap.webp", "media://_imagegen/anim.gif"} {
		norm, cerr := ValidateClipboardMediaRef("sess-a", ref)
		if cerr != nil || !strings.HasPrefix(norm, "media://") {
			t.Fatalf("expected valid clipboard image %q, got (%q, %v)", ref, norm, cerr)
		}
	}
	for _, bad := range []string{"media://sess-a/doc.pdf", "media://sess-a/note.txt", "media://sess-a/vec.svg", "media://sess-a/noext", "https://example.com/a.png"} {
		_, cerr := ValidateClipboardMediaRef("sess-a", bad)
		extAssertErrCode(t, cerr, pluginapi.CodeInvalidArgument)
	}
	_, err = ValidateClipboardMediaRef("sess-a", "media://sess-b/secret.png")
	extAssertErrCode(t, err, pluginapi.CodePermissionDenied)

	// 通过 CapMediaRW 网关分别校验 validate_attach 与 validate_clipboard action。
	ctx := context.Background()
	r := capimpl.New(capimpl.Config{})
	registerModelMediaExtHandlers(r, Deps{MediaOps: &fakeSessionMediaStore{}})
	r.BindCall("call-v", "com.example.media", "", 0, &agent.ToolContext{SessionID: "sess-v"})
	caller := capgate.CallerIdentity{PluginID: "com.example.media"}

	attachRaw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "validate_attach", CallID: "call-v",
		Payload: extMustJSON(t, map[string]any{"mediaRefs": []string{"media://a.png", "media://_imagegen/b.png", "media://sess-v/a.png"}}),
	})
	if err != nil {
		t.Fatalf("validate_attach failed: %v", err)
	}
	var attachResp struct {
		Valid     bool     `json:"valid"`
		SessionID string   `json:"sessionId"`
		MediaRefs []string `json:"mediaRefs"`
		Count     int      `json:"count"`
	}
	if err := json.Unmarshal(attachRaw, &attachResp); err != nil || !attachResp.Valid || attachResp.Count != 2 || attachResp.SessionID != "sess-v" {
		t.Fatalf("unexpected validate_attach response: %s err=%v", attachRaw, err)
	}
	_, err = r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "validate_attach", CallID: "call-v",
		Payload: extMustJSON(t, map[string]any{"mediaRefs": []string{"media://sess-other/a.png"}}),
	})
	extAssertErrCode(t, err, pluginapi.CodePermissionDenied)

	clipRaw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "validate_clipboard", CallID: "call-v",
		Payload: extMustJSON(t, map[string]any{"mediaRef": "media://_screencap/snap.png"}),
	})
	if err != nil {
		t.Fatalf("validate_clipboard failed: %v", err)
	}
	var clipResp struct {
		Valid    bool   `json:"valid"`
		MediaRef string `json:"mediaRef"`
	}
	if err := json.Unmarshal(clipRaw, &clipResp); err != nil || !clipResp.Valid || clipResp.MediaRef != "media://_screencap/snap.png" {
		t.Fatalf("unexpected validate_clipboard response: %s err=%v", clipRaw, err)
	}
	_, err = r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "validate_clipboard", CallID: "call-v",
		Payload: extMustJSON(t, map[string]any{"mediaRef": "media://sess-v/doc.pdf"}),
	})
	extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)
	_, err = r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "validate_clipboard", CallID: "call-v",
		Payload: extMustJSON(t, map[string]any{"mediaRef": "media://sess-other/snap.png"}),
	})
	extAssertErrCode(t, err, pluginapi.CodePermissionDenied)
}
