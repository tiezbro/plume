package capext

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	stdimage "image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/llm/images"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/resources"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

func extAssertErrCode(t *testing.T, err error, want pluginapi.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %q, got nil", want)
	}
	var pe *pluginapi.Error
	if !errors.As(err, &pe) || pe.Code != want {
		t.Fatalf("got error %v, want *pluginapi.Error(%q)", err, want)
	}
}

func extMustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return b
}

type extFakeModelOps struct {
	lastComplete ModelCompleteRequest
	lastImage    ModelImageRequest
	lastUsage    UsageScanRequest
	imageResp    *ModelImageResponse
	usageFn      func(context.Context, UsageScanRequest) (json.RawMessage, error)
}

func (f *extFakeModelOps) Complete(_ context.Context, req ModelCompleteRequest) (ModelCompleteResponse, error) {
	f.lastComplete = req
	return ModelCompleteResponse{Text: "summary:" + req.Messages[0].Text(), Model: req.Model, InputTokens: 12, OutputTokens: 7}, nil
}

func (f *extFakeModelOps) GenerateImage(_ context.Context, req ModelImageRequest) (ModelImageResponse, error) {
	f.lastImage = req
	if f.imageResp != nil {
		return *f.imageResp, nil
	}
	return ModelImageResponse{MediaRef: "media://gen-1.png", MIME: "image/png"}, nil
}

func (f *extFakeModelOps) ScanUsage(ctx context.Context, req UsageScanRequest) (json.RawMessage, error) {
	f.lastUsage = req
	if f.usageFn != nil {
		return f.usageFn(ctx, req)
	}
	return json.RawMessage(`{"inputTokens":300,"outputTokens":120,"requests":4}`), nil
}

type extFakeMediaItem struct {
	mime string
	data []byte
}

type extFakeMediaOps struct {
	seq                     int
	savedSession, savedMIME string
	savedData               []byte
	items                   map[string]extFakeMediaItem
}

func (f *extFakeMediaOps) Save(_ context.Context, sessionID, mime string, data []byte) (string, error) {
	f.seq++
	f.savedSession, f.savedMIME, f.savedData = sessionID, mime, append([]byte(nil), data...)
	if f.items == nil {
		f.items = make(map[string]extFakeMediaItem)
	}
	ref := fmt.Sprintf("media://asset-%d.bin", f.seq)
	f.items[ref] = extFakeMediaItem{mime: mime, data: append([]byte(nil), data...)}
	return ref, nil
}

func (f *extFakeMediaOps) Read(_ context.Context, sessionID, mediaRef string) (string, []byte, error) {
	f.savedSession = sessionID
	item, ok := f.items[mediaRef]
	if !ok {
		return "", nil, os.ErrNotExist
	}
	return item.mime, append([]byte(nil), item.data...), nil
}

func (f *extFakeMediaOps) List(_ context.Context, sessionID string) ([]string, error) {
	f.savedSession = sessionID
	out := make([]string, 0, len(f.items))
	for k := range f.items {
		out = append(out, k)
	}
	return out, nil
}

type extFakeResourceBridge struct {
	listCalls, readCalls int
	lastURI, lastOwner   string
}

func (f *extFakeResourceBridge) ListResources(_ context.Context, pluginID, scheme, _ string) (json.RawMessage, error) {
	f.listCalls++
	f.lastOwner = pluginID
	return json.Marshal(pluginapi.ResourceListResponse{
		Resources: []pluginapi.ResourceEntry{{URI: scheme + "://PROJ-1", Name: "PROJ-1", Description: "Fix login timeout"}},
	})
}

func (f *extFakeResourceBridge) ReadResource(_ context.Context, pluginID, uri string) (string, []byte, error) {
	f.readCalls++
	f.lastOwner, f.lastURI = pluginID, uri
	return "text/markdown", []byte("# Ticket PROJ-1\nDetails here"), nil
}

type extFakeGitOps struct {
	lastCWD, lastPath string
	lastStaged        bool
	lastLimit         int
}

func (f *extFakeGitOps) Status(_ context.Context, cwd string) (any, error) {
	f.lastCWD = cwd
	return map[string]any{"branch": "main", "dirty": true}, nil
}

func (f *extFakeGitOps) Diff(_ context.Context, cwd string, staged bool, path string) (string, error) {
	f.lastCWD, f.lastStaged, f.lastPath = cwd, staged, path
	return "diff --git a/main.go b/main.go", nil
}

func (f *extFakeGitOps) Log(_ context.Context, cwd string, limit int) (any, error) {
	f.lastCWD, f.lastLimit = cwd, limit
	return []map[string]string{{"hash": "abc1234", "subject": "init"}}, nil
}

type extFakeChangesOps struct {
	lastSession, includedPath, revertedPath string
}

func (f *extFakeChangesOps) List(_ context.Context, sessionID string) (any, error) {
	f.lastSession = sessionID
	return []string{"main.go"}, nil
}

func (f *extFakeChangesOps) Include(_ context.Context, sessionID, path string) error {
	f.lastSession, f.includedPath = sessionID, path
	return nil
}

func (f *extFakeChangesOps) Revert(_ context.Context, sessionID, path string) error {
	f.lastSession, f.revertedPath = sessionID, path
	return nil
}

func TestModelCompleteImageAndUsageScan(t *testing.T) {
	ctx := context.Background()
	modelOps := &extFakeModelOps{}
	r := capimpl.New(capimpl.Config{})
	registerModelMediaExtHandlers(r, Deps{ModelOps: modelOps})
	caller := capgate.CallerIdentity{PluginID: "com.example.ai"}

	temp := 0.5
	raw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapModelComplete, Action: "complete",
		Payload: extMustJSON(t, ModelCompleteRequest{
			Model: "claude-test", System: "be concise",
			Messages:    []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hello"}}}},
			MaxTokens:   999999,
			Temperature: &temp,
		}),
	})
	if err != nil {
		t.Fatalf("model.complete failed: %v", err)
	}
	if modelOps.lastComplete.MaxTokens != extMaxModelTokens {
		t.Fatalf("clamped MaxTokens = %d, want %d", modelOps.lastComplete.MaxTokens, extMaxModelTokens)
	}
	var compResp ModelCompleteResponse
	if err := json.Unmarshal(raw, &compResp); err != nil || compResp.Text != "summary:hello" || compResp.OutputTokens != 7 {
		t.Fatalf("unexpected model.complete response: %s err=%v", raw, err)
	}
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapModelComplete,
		Payload: extMustJSON(t, map[string]any{"messages": []map[string]string{{"role": "user", "content": "ping"}}}),
	}); err != nil {
		t.Fatalf("model.complete simplified message failed: %v", err)
	}
	for _, bad := range []string{
		`{"messages":[]}`,
		`{"messages":[{"role":"user","content":"hi"}],"maxTokens":-1}`,
		`{"messages":[{"role":"user","content":"hi"}],"temperature":3.5}`,
	} {
		_, err := r.Invoke(ctx, capgate.Request{Caller: caller, Capability: pluginapi.CapModelComplete, Payload: json.RawMessage(bad)})
		extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)
	}

	imgRaw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapModelImage, Action: "generate", SessionID: "sess-img",
		Payload: extMustJSON(t, ModelImageRequest{Prompt: "a red fox", Size: "1024x1024"}),
	})
	if err != nil {
		t.Fatalf("model.image failed: %v", err)
	}
	if modelOps.lastImage.SessionID != "sess-img" {
		t.Fatalf("model.image did not forward sessionId, got %q", modelOps.lastImage.SessionID)
	}
	var imgResp struct {
		Images []ImageResult `json:"images"`
	}
	if err := json.Unmarshal(imgRaw, &imgResp); err != nil || len(imgResp.Images) != 1 || imgResp.Images[0].Ref != "media://sess-img/gen-1.png" || imgResp.Images[0].MIME != "image/png" {
		t.Fatalf("unexpected model.image response: %s err=%v", imgRaw, err)
	}
	modelOps.imageResp = &ModelImageResponse{
		Images: []ImageResult{{Ref: "media://sess-img/hd.webp", MIME: "image/webp", Width: 1024, Height: 768, Caption: "fox"}},
	}
	imgRichRaw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapModelImage, Action: "generate", SessionID: "sess-img",
		Payload: extMustJSON(t, ModelImageRequest{Prompt: "a red fox hd"}),
	})
	if err != nil || json.Unmarshal(imgRichRaw, &imgResp) != nil || len(imgResp.Images) != 1 || imgResp.Images[0].Width != 1024 || imgResp.Images[0].Caption != "fox" {
		t.Fatalf("unexpected rich model.image response: %s err=%v", imgRichRaw, err)
	}
	modelOps.imageResp = nil
	_, err = r.Invoke(ctx, capgate.Request{Caller: caller, Capability: pluginapi.CapModelImage, Payload: json.RawMessage(`{"prompt":"   "}`)})
	extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)

	usageRaw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapUsageScan, Action: "scan",
		Payload: extMustJSON(t, UsageScanRequest{SessionID: "sess-1", SinceRFC: "2026-01-01T00:00:00Z", UntilRFC: "2026-01-02T00:00:00Z"}),
	})
	if err != nil {
		t.Fatalf("usage.scan(rfc3339) failed: %v", err)
	}
	var usageObj map[string]any
	if err := json.Unmarshal(usageRaw, &usageObj); err != nil {
		t.Fatalf("unmarshal usage.scan response: %v", err)
	}
	for _, k := range []string{"inputTokens", "outputTokens", "cacheReadTokens", "cacheWriteTokens", "requests", "totalCost", "entries", "breakdown"} {
		if _, ok := usageObj[k]; !ok {
			t.Fatalf("usage.scan response missing key %q: %s", k, usageRaw)
		}
	}
	if usageObj["inputTokens"] != float64(300) || usageObj["requests"] != float64(4) || usageObj["entries"] != float64(4) {
		t.Fatalf("unexpected usage.scan values: %s", usageRaw)
	}
	// 同时兼容 sinceUnix / untilUnix（int64 秒）并自动回填 RFC3339，且校验 limit 默认/上限夹紧与 cursor 空白修剪。
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapUsageScan, Action: "scan",
		Payload: extMustJSON(t, UsageScanRequest{SinceUnix: 1767225600, UntilUnix: 1767312000, Limit: 99999, Cursor: "  v1:1767225600000:1  "}),
	}); err != nil || modelOps.lastUsage.SinceRFC == "" || modelOps.lastUsage.UntilRFC == "" ||
		modelOps.lastUsage.Limit != MaxUsageScanLimit || modelOps.lastUsage.Cursor != "v1:1767225600000:1" {
		t.Fatalf("usage.scan(unix) failed: req=%+v err=%v", modelOps.lastUsage, err)
	}
	for _, bad := range []UsageScanRequest{
		{SinceRFC: "not-a-time"},
		{SinceRFC: "2026-02-01T00:00:00Z", UntilRFC: "2026-01-01T00:00:00Z"},
		{SinceUnix: -1},
		{SinceUnix: 200, UntilUnix: 100},
		{Limit: -1},
		{Cursor: strings.Repeat("a", UsageScanMaxCursorLen+1)},
		{Cursor: "v1:100:1\nnewline"},
		{Cursor: "v1:100 1"},
	} {
		_, err := r.Invoke(ctx, capgate.Request{Caller: caller, Capability: pluginapi.CapUsageScan, Payload: extMustJSON(t, bad)})
		extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)
	}
}

func TestUsageScanRecordsPaginationAndByteBudget(t *testing.T) {
	ctx := context.Background()
	i64 := func(v int64) *int64 { return &v }
	i32 := func(v int) *int { return &v }
	f64 := func(v float64) *float64 { return &v }
	cause := func(c session.CacheMissCause) *session.CacheMissCause { return &c }

	records := []session.SpendRecord{
		{
			ID: 11, SessionID: "sess-a", Timestamp: 1767225600123, Provider: "anthropic", Model: "claude-sonnet-4",
			Input: 1000, Output: 400, CacheRead: 600, CacheWrite: 120, Cost: 0.045, Priced: true, AttemptOutput: 420,
			StreamMS: i64(1850), FirstTokenMS: i64(0), DurationMS: i64(2600), ThinkingMS: i64(500), Prompt: i32(1720),
			Parts: session.SpendParts{
				System: f64(101.5), Instructions: f64(202.25), Skills: f64(33.5), ToolDefs: f64(404.0),
				User: f64(55.0), Injected: f64(66.5), Assistant: f64(77.0), ToolResults: f64(88.25),
				OutputThinking: f64(99.5), OutputReply: f64(0.0),
			},
			Turns: i32(2), Tools: i32(4), ToolErrors: i32(1), ToolMS: i64(740),
			MissTokens: i32(2048), MissCost: f64(0.008), MissCause: cause(session.MissCauseCompaction),
		},
		{
			ID: 12, SessionID: "sess-a", Timestamp: 1767225600123, Provider: "local", Model: "qwen-local",
			Input: 500, Output: 200, Cost: 0, Priced: false,
		},
		{
			ID: 13, SessionID: "sess-b", Timestamp: 1767225600456, Provider: "openai", Model: "gpt-5",
			Input: 300, Output: 100, Cost: 0.02, Priced: true,
		},
		{
			ID: 14, SessionID: "sess-a", Timestamp: 1767225600999, Provider: "openai", Model: "gpt-5",
			Input: 250, Output: 150, Cost: 0.015, Priced: true,
		},
	}

	modelOps := &extFakeModelOps{
		usageFn: func(_ context.Context, req UsageScanRequest) (json.RawMessage, error) {
			return BuildUsageScanResponse(records, req)
		},
	}
	r := capimpl.New(capimpl.Config{})
	registerModelMediaExtHandlers(r, Deps{ModelOps: modelOps})
	caller := capgate.CallerIdentity{PluginID: "plume.usage"}

	type scanPage struct {
		Entries          int64              `json:"entries"`
		Requests         int64              `json:"requests"`
		InputTokens      int64              `json:"inputTokens"`
		OutputTokens     int64              `json:"outputTokens"`
		CacheReadTokens  int64              `json:"cacheReadTokens"`
		CacheWriteTokens int64              `json:"cacheWriteTokens"`
		TotalCost        float64            `json:"totalCost"`
		Records          []UsageSpendRecord `json:"records"`
		NextCursor       string             `json:"nextCursor"`
	}

	// 1. 按 sess-a 过滤并以 limit=2 逐页拉取，核验全部 34 列、毫秒整数精度（不被转成科学计数法）与确定性排序。
	var got []UsageSpendRecord
	cursor := ""
	for pageIdx := 0; pageIdx < 4; pageIdx++ {
		raw, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapUsageScan, Action: "scan",
			Payload: extMustJSON(t, UsageScanRequest{SessionID: "sess-a", Limit: 2, Cursor: cursor}),
		})
		if err != nil {
			t.Fatalf("usage.scan page %d failed: %v", pageIdx, err)
		}
		if len(raw) > pluginapi.MaxPayloadBytes {
			t.Fatalf("page %d exceeded MaxPayloadBytes: %d", pageIdx, len(raw))
		}
		var page scanPage
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatalf("unmarshal page %d failed: %v (%s)", pageIdx, err, raw)
		}
		if page.Entries != 3 || page.Requests != 3 || page.InputTokens != 1750 || page.OutputTokens != 750 ||
			page.CacheReadTokens != 600 || page.CacheWriteTokens != 120 {
			t.Fatalf("unexpected page %d summary: %+v", pageIdx, page)
		}
		got = append(got, page.Records...)
		if pageIdx == 0 && (len(page.Records) != 2 || page.NextCursor == "") {
			t.Fatalf("expected 2 records and non-empty nextCursor on page 0, got %+v", page)
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if len(got) != 3 || got[0].ID != 11 || got[1].ID != 12 || got[2].ID != 14 {
		t.Fatalf("unexpected paginated order/ids: %+v", got)
	}
	first := got[0]
	if first.CreatedAtMS != 1767225600123 || !first.Priced || first.AttemptOutput != 420 ||
		first.StreamMS == nil || *first.StreamMS != 1850 || first.FirstTokenMS == nil || *first.FirstTokenMS != 0 ||
		first.DurationMS == nil || *first.DurationMS != 2600 || first.ThinkingMS == nil || *first.ThinkingMS != 500 ||
		first.Prompt == nil || *first.Prompt != 1720 || first.Turns == nil || *first.Turns != 2 ||
		first.Tools == nil || *first.Tools != 4 || first.ToolErrors == nil || *first.ToolErrors != 1 ||
		first.ToolMS == nil || *first.ToolMS != 740 || first.MissTokens == nil || *first.MissTokens != 2048 ||
		first.MissCost == nil || *first.MissCost != 0.008 || first.MissCause == nil || *first.MissCause != "compaction" ||
		first.Parts == nil || first.Parts.System == nil || *first.Parts.System != 101.5 ||
		first.Parts.OutputReply == nil || *first.Parts.OutputReply != 0.0 {
		t.Fatalf("full 34-column record mismatch: %+v parts=%+v", first, first.Parts)
	}
	if got[1].Priced || got[1].Parts != nil || got[1].MissCause != nil {
		t.Fatalf("unpriced minimal record mismatch: %+v", got[1])
	}

	// 2. 非法游标格式在后端解析处应返回 CodeInvalidArgument。
	for _, badCursor := range []string{"bad-cursor", "v2:100:1", "v1:100", "v1:abc:1", "v1:100:-1", "v1:0100:1"} {
		_, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapUsageScan, Action: "scan",
			Payload: extMustJSON(t, UsageScanRequest{Cursor: badCursor}),
		})
		extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)
	}

	// 3. 大账本字节预算护栏：450 条全满 34 列大记录即使请求 limit=1000，单页也严格低于 256 KiB 且多页合集零丢失。
	const bigCount = 450
	bigRecords := make([]session.SpendRecord, 0, bigCount)
	for i := 0; i < bigCount; i++ {
		rec := records[0]
		rec.ID = int64(i + 1)
		rec.SessionID = fmt.Sprintf("sess-large-%04d-%s", i, strings.Repeat("x", 48))
		rec.Model = "claude-sonnet-4-20260101-" + strings.Repeat("m", 32)
		rec.Timestamp = 1767225600000 + int64(i)
		bigRecords = append(bigRecords, rec)
	}
	modelOps.usageFn = func(_ context.Context, req UsageScanRequest) (json.RawMessage, error) {
		return BuildUsageScanResponse(bigRecords, req)
	}
	var allIDs []int64
	cursor = ""
	pages := 0
	for {
		pages++
		if pages > 20 {
			t.Fatalf("too many pages while draining %d records", bigCount)
		}
		raw, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapUsageScan, Action: "scan",
			Payload: extMustJSON(t, UsageScanRequest{Limit: MaxUsageScanLimit, Cursor: cursor}),
		})
		if err != nil {
			t.Fatalf("large usage.scan page %d failed: %v", pages, err)
		}
		if len(raw) > pluginapi.MaxPayloadBytes {
			t.Fatalf("large usage.scan page %d exceeded MaxPayloadBytes: %d > %d", pages, len(raw), pluginapi.MaxPayloadBytes)
		}
		var page scanPage
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatalf("decode large page %d: %v", pages, err)
		}
		if page.Entries != bigCount || page.Requests != bigCount {
			t.Fatalf("large page %d summary mismatch: entries=%d requests=%d", pages, page.Entries, page.Requests)
		}
		for _, rec := range page.Records {
			allIDs = append(allIDs, rec.ID)
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if pages < 2 || len(allIDs) != bigCount {
		t.Fatalf("expected byte-budget multi-page split: pages=%d collected=%d want=%d", pages, len(allIDs), bigCount)
	}
	for i, id := range allIDs {
		if id != int64(i+1) {
			t.Fatalf("record order broken at %d: got id=%d want=%d", i, id, i+1)
		}
	}
}

func TestMediaRWSaveReadListAndValidation(t *testing.T) {
	ctx := context.Background()
	mediaOps := &extFakeMediaOps{}
	r := capimpl.New(capimpl.Config{})
	registerModelMediaExtHandlers(r, Deps{MediaOps: mediaOps})
	r.BindCall("call-media", "com.example.media", "", 0, &agent.ToolContext{SessionID: "sess-bound"})
	caller := capgate.CallerIdentity{PluginID: "com.example.media"}

	payloadBytes := []byte("fake-png-bytes")
	saveRaw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "save", CallID: "call-media", SessionID: "sess-spoofed",
		Payload: extMustJSON(t, map[string]string{"mime": "image/png", "dataBase64": base64.StdEncoding.EncodeToString(payloadBytes)}),
	})
	if err != nil {
		t.Fatalf("media.save failed: %v", err)
	}
	if mediaOps.savedSession != "sess-bound" || mediaOps.savedMIME != "image/png" || !bytes.Equal(mediaOps.savedData, payloadBytes) {
		t.Fatalf("unexpected saved media state: session=%q mime=%q data=%q", mediaOps.savedSession, mediaOps.savedMIME, mediaOps.savedData)
	}
	var saveResp struct {
		MediaRef string `json:"mediaRef"`
	}
	if err := json.Unmarshal(saveRaw, &saveResp); err != nil || !strings.HasPrefix(saveResp.MediaRef, "media://") {
		t.Fatalf("unexpected media.save response: %s err=%v", saveRaw, err)
	}

	for _, mt := range []string{"audio/mpeg", "application/pdf", "text/plain; charset=utf-8"} {
		if _, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapMediaRW, Action: "save", CallID: "call-media",
			Payload: extMustJSON(t, map[string]string{"mimeType": mt, "dataBase64": base64.StdEncoding.EncodeToString([]byte("ok"))}),
		}); err != nil {
			t.Fatalf("expected MIME %q to succeed, got %v", mt, err)
		}
	}

	readRaw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "read", CallID: "call-media",
		Payload: extMustJSON(t, map[string]string{"mediaRef": saveResp.MediaRef}),
	})
	var readResp struct {
		MIME       string `json:"mime"`
		DataBase64 string `json:"dataBase64"`
	}
	if err != nil || json.Unmarshal(readRaw, &readResp) != nil || readResp.MIME != "image/png" || readResp.DataBase64 != base64.StdEncoding.EncodeToString(payloadBytes) {
		t.Fatalf("unexpected media.read response: %s err=%v", readRaw, err)
	}
	listRaw, err := r.Invoke(ctx, capgate.Request{Caller: caller, Capability: pluginapi.CapMediaRW, Action: "list", CallID: "call-media"})
	if err != nil || !strings.Contains(string(listRaw), saveResp.MediaRef) {
		t.Fatalf("unexpected media.list response: %s err=%v", listRaw, err)
	}

	for _, badMIME := range []string{"text/html", "application/javascript", "application/octet-stream", "image/*", ""} {
		_, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapMediaRW, Action: "save", CallID: "call-media",
			Payload: extMustJSON(t, map[string]string{"mime": badMIME, "dataBase64": base64.StdEncoding.EncodeToString([]byte("x"))}),
		})
		extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)
	}
	_, err = r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "save", CallID: "call-media",
		Payload: extMustJSON(t, map[string]string{"mime": "image/png", "dataBase64": "!!!not-base64!!!"}),
	})
	extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)
	tooBig := bytes.Repeat([]byte("a"), extMaxMediaBytes+1)
	_, err = r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapMediaRW, Action: "save", CallID: "call-media",
		Payload: extMustJSON(t, map[string]string{"mime": "text/plain", "dataBase64": base64.StdEncoding.EncodeToString(tooBig)}),
	})
	extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)
	for _, badRef := range []string{"file:///etc/passwd", "http://example.com/a.png", "media://", "media://../secret.txt"} {
		_, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapMediaRW, Action: "read", CallID: "call-media",
			Payload: extMustJSON(t, map[string]string{"mediaRef": badRef}),
		})
		extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)
	}

	// 验证分片读取（chunked read）能安全突破单帧 256 KiB MaxPayloadBytes 传输大图片。
	bigPayload := bytes.Repeat([]byte("ABCDEFGH"), 64*1024) // 512 KiB
	mediaOps.items[saveResp.MediaRef] = extFakeMediaItem{mime: "image/png", data: bigPayload}
	var combined []byte
	for offset := 0; ; {
		chunkRaw, cerr := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapMediaRW, Action: "read", CallID: "call-media",
			Payload: extMustJSON(t, map[string]any{"uri": saveResp.MediaRef, "offset": offset, "maxBytes": pluginapi.MaxStdioChunkBytes}),
		})
		if cerr != nil {
			t.Fatalf("chunked media.read offset=%d failed: %v", offset, cerr)
		}
		if len(chunkRaw) > pluginapi.MaxPayloadBytes {
			t.Fatalf("chunked media.read frame exceeded MaxPayloadBytes: %d", len(chunkRaw))
		}
		var chunkResp struct {
			DataBase64 string `json:"dataBase64"`
			Size       int    `json:"size"`
			NextOffset int    `json:"nextOffset"`
			EOF        bool   `json:"eof"`
		}
		if err := json.Unmarshal(chunkRaw, &chunkResp); err != nil {
			t.Fatalf("decode chunk response failed: %v", err)
		}
		part, err := base64.StdEncoding.DecodeString(chunkResp.DataBase64)
		if err != nil {
			t.Fatalf("decode chunk base64 failed: %v", err)
		}
		combined = append(combined, part...)
		if chunkResp.EOF {
			if chunkResp.Size != len(bigPayload) {
				t.Fatalf("chunk size mismatch: got=%d want=%d", chunkResp.Size, len(bigPayload))
			}
			break
		}
		offset = chunkResp.NextOffset
	}
	if !bytes.Equal(combined, bigPayload) {
		t.Fatal("chunked media.read reassembled payload mismatch")
	}
}

func TestResourcesRegisterRouterAndIsolation(t *testing.T) {
	ctx := context.Background()
	resRouter := resources.NewRouter()
	bridge := &extFakeResourceBridge{}
	r := capimpl.New(capimpl.Config{})
	registerModelMediaExtHandlers(r, Deps{Resources: resRouter, ResourceBridge: bridge})

	owner := capgate.CallerIdentity{PluginID: "com.example.jira"}
	other := capgate.CallerIdentity{PluginID: "com.example.other"}

	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: owner, Capability: pluginapi.CapResourcesRegister, Action: "register",
		Payload: extMustJSON(t, map[string]string{"scheme": "jira", "description": "Jira tickets"}),
	}); err != nil {
		t.Fatalf("resources.register failed: %v", err)
	}
	listed, err := resRouter.Resolve(ctx, "jira://", resources.Scope{})
	if err != nil || !strings.Contains(listed.Content, "jira://PROJ-1") || bridge.listCalls != 1 {
		t.Fatalf("unexpected router list: res=%+v err=%v calls=%d", listed, err, bridge.listCalls)
	}
	doc, err := resRouter.Resolve(ctx, "jira://PROJ-1", resources.Scope{})
	if err != nil || !strings.Contains(doc.Content, "Ticket PROJ-1") || doc.Origin != resources.OriginPlugin(owner.PluginID) {
		t.Fatalf("unexpected router resolve: res=%+v err=%v", doc, err)
	}
	if err := resRouter.Write(ctx, "jira://PROJ-1", "overwrite", resources.Scope{}); !errors.Is(err, resources.ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on plugin scheme write, got %v", err)
	}

	for _, reserved := range []string{"file", "scratch", "http", "https", "artifact", "agent", "media", "plume", "skill"} {
		_, err := r.Invoke(ctx, capgate.Request{
			Caller: owner, Capability: pluginapi.CapResourcesRegister, Action: "register",
			Payload: extMustJSON(t, map[string]string{"scheme": reserved}),
		})
		extAssertErrCode(t, err, pluginapi.CodePermissionDenied)
	}
	_, err = r.Invoke(ctx, capgate.Request{
		Caller: other, Capability: pluginapi.CapResourcesRegister, Action: "register",
		Payload: extMustJSON(t, map[string]string{"scheme": "jira"}),
	})
	extAssertErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = r.Invoke(ctx, capgate.Request{
		Caller: other, Capability: pluginapi.CapResourcesRegister, Action: "unregister",
		Payload: extMustJSON(t, map[string]string{"scheme": "jira"}),
	})
	extAssertErrCode(t, err, pluginapi.CodePermissionDenied)

	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: owner, Capability: pluginapi.CapResourcesRegister, Action: "unregister",
		Payload: extMustJSON(t, map[string]string{"scheme": "jira"}),
	}); err != nil {
		t.Fatalf("owner unregister failed: %v", err)
	}
	if _, err := resRouter.Resolve(ctx, "jira://PROJ-1", resources.Scope{}); !errors.Is(err, resources.ErrUnknownScheme) {
		t.Fatalf("expected ErrUnknownScheme after unregister, got %v", err)
	}
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: other, Capability: pluginapi.CapResourcesRegister, Action: "register",
		Payload: extMustJSON(t, map[string]string{"scheme": "jira", "description": "Reclaimed"}),
	}); err != nil {
		t.Fatalf("re-register after unregister failed: %v", err)
	}
}

func TestResourcesRegisterAgentSchemeRestrictedToSubagents(t *testing.T) {
	ctx := context.Background()
	resRouter := resources.NewRouter()
	bridge := &extFakeResourceBridge{}
	r := capimpl.New(capimpl.Config{})
	registerModelMediaExtHandlers(r, Deps{Resources: resRouter, ResourceBridge: bridge})

	// 第三方与非 subagents 插件注册保留协议 agent:// 必须一律返回 CodePermissionDenied。
	for _, untrusted := range []string{"com.thirdparty.demo", "plume.side-chat"} {
		_, err := r.Invoke(ctx, capgate.Request{
			Caller:     capgate.CallerIdentity{PluginID: untrusted},
			Capability: pluginapi.CapResourcesRegister,
			Action:     "register",
			Payload:    extMustJSON(t, map[string]string{"scheme": "agent", "description": "Spoofed agent scheme"}),
		})
		extAssertErrCode(t, err, pluginapi.CodePermissionDenied)
	}

	// 仅官方内置 plume.subagents 允许以只读方式注册 agent://，并通过 ResourceRouter 正常读取 agent://roles。
	subagentsCaller := capgate.CallerIdentity{PluginID: "plume.subagents"}
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller:     subagentsCaller,
		Capability: pluginapi.CapResourcesRegister,
		Action:     "register",
		Payload:    extMustJSON(t, map[string]string{"scheme": "agent", "description": "Subagent roles and task outputs"}),
	}); err != nil {
		t.Fatalf("plume.subagents resources.register agent failed: %v", err)
	}
	doc, err := resRouter.Resolve(ctx, "agent://roles", resources.Scope{})
	if err != nil {
		t.Fatalf("ResourceRouter.Resolve(agent://roles) failed: %v", err)
	}
	if doc.Origin != resources.OriginPlugin("plume.subagents") || bridge.lastOwner != "plume.subagents" || bridge.lastURI != "agent://roles" {
		t.Fatalf("unexpected agent://roles resolution: doc=%+v owner=%q uri=%q", doc, bridge.lastOwner, bridge.lastURI)
	}
	if err := resRouter.Write(ctx, "agent://roles", "tamper", resources.Scope{}); !errors.Is(err, resources.ErrReadOnly) {
		t.Fatalf("agent:// scheme must remain read-only, got %v", err)
	}

	// 二次重绑同一 *resources.Router（模拟纯后端与 UI 叠加两次 BindExtendedCapabilities）时，
	// 必须复用槽位归属（不触发 duplicate scheme）并支持后续热禁用注销。
	bridge2 := &extFakeResourceBridge{}
	registerModelMediaExtHandlers(r, Deps{Resources: resRouter, ResourceBridge: bridge2})
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller:     subagentsCaller,
		Capability: pluginapi.CapResourcesRegister,
		Action:     "register",
		Payload:    extMustJSON(t, map[string]string{"scheme": "agent", "description": "Subagent roles and task outputs"}),
	}); err != nil {
		t.Fatalf("idempotent re-register after router rebind failed: %v", err)
	}
	if _, err := resRouter.Resolve(ctx, "agent://roles", resources.Scope{}); err != nil || bridge2.readCalls != 1 {
		t.Fatalf("rebound agent:// should route through new bridge: err=%v calls=%d", err, bridge2.readCalls)
	}
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller:     subagentsCaller,
		Capability: pluginapi.CapResourcesRegister,
		Action:     "unregister",
		Payload:    extMustJSON(t, map[string]string{"scheme": "agent"}),
	}); err != nil {
		t.Fatalf("unregister agent:// after router rebind failed: %v", err)
	}
	if _, err := resRouter.Resolve(ctx, "agent://roles", resources.Scope{}); !errors.Is(err, resources.ErrUnknownScheme) {
		t.Fatalf("expected ErrUnknownScheme after unregister, got %v", err)
	}
}

func TestWorkspaceGitReadOnlyAndBoundary(t *testing.T) {
	ctx := context.Background()
	wsDir, dataDir, outsideDir := t.TempDir(), t.TempDir(), t.TempDir()
	gitOps := &extFakeGitOps{}
	r := capimpl.New(capimpl.Config{DataDir: dataDir})
	registerModelMediaExtHandlers(r, Deps{GitOps: gitOps, DataDir: dataDir})
	r.BindCall("call-git", "com.example.git", "", 0, &agent.ToolContext{SessionID: "sess-git", Scope: workspace.Scope{CWD: wsDir, DataDir: dataDir}})
	caller := capgate.CallerIdentity{PluginID: "com.example.git"}

	stRaw, err := r.Invoke(ctx, capgate.Request{Caller: caller, Capability: pluginapi.CapWorkspaceGit, Action: "status", CallID: "call-git"})
	var stObj struct {
		Output string `json:"output"`
		Branch string `json:"branch"`
		Dirty  bool   `json:"dirty"`
	}
	if err != nil || json.Unmarshal(stRaw, &stObj) != nil || stObj.Branch != "main" || !stObj.Dirty || stObj.Output == "" {
		t.Fatalf("git status failed: %s obj=%+v err=%v", stRaw, stObj, err)
	}
	diffRaw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapWorkspaceGit, Action: "git", CallID: "call-git",
		Payload: extMustJSON(t, map[string]any{"op": "diff", "args": []string{"--staged", "--", "main.go"}}),
	})
	if err != nil || !gitOps.lastStaged || gitOps.lastPath != "main.go" || !strings.Contains(string(diffRaw), "diff --git") {
		t.Fatalf("git diff failed: %s staged=%v path=%q err=%v", diffRaw, gitOps.lastStaged, gitOps.lastPath, err)
	}
	logRaw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapWorkspaceGit, Action: "log", CallID: "call-git",
		Payload: extMustJSON(t, map[string]any{"limit": 9999}),
	})
	if err != nil || gitOps.lastLimit != extMaxGitLogLimit {
		t.Fatalf("git log clamp failed: limit=%d err=%v", gitOps.lastLimit, err)
	}
	// workspace.git(log) 严禁返回裸 JSON 数组，必须统一返回 JSON 对象 {"output": string, "entries": [...]}。
	if trimmedLog := bytes.TrimSpace(logRaw); len(trimmedLog) == 0 || trimmedLog[0] != '{' {
		t.Fatalf("git log must return JSON object, got %s", logRaw)
	}
	var logObj struct {
		Output  string           `json:"output"`
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal(logRaw, &logObj); err != nil || len(logObj.Entries) != 1 || !strings.Contains(logObj.Output, "abc1234") {
		t.Fatalf("unexpected git log object: %s obj=%+v err=%v", logRaw, logObj, err)
	}
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapWorkspaceGit, Action: "git", CallID: "call-git",
		Payload: extMustJSON(t, map[string]any{"op": "log", "args": []string{"-n", "5"}}),
	}); err != nil || gitOps.lastLimit != 5 {
		t.Fatalf("git log args -n 5 failed: limit=%d err=%v", gitOps.lastLimit, err)
	}
	_, err = r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapWorkspaceGit, Action: "git", CallID: "call-git",
		Payload: extMustJSON(t, map[string]any{"op": "diff", "args": []string{"--output=/tmp/evil"}}),
	})
	extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)

	_, err = r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapWorkspaceGit, Action: "status", CallID: "call-git",
		Payload: extMustJSON(t, map[string]string{"cwd": outsideDir}),
	})
	extAssertErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapWorkspaceGit, Action: "status", CallID: "call-git",
		Payload: extMustJSON(t, map[string]string{"cwd": dataDir}),
	})
	extAssertErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = r.Invoke(ctx, capgate.Request{Caller: caller, Capability: pluginapi.CapWorkspaceGit, Action: "commit", CallID: "call-git"})
	extAssertErrCode(t, err, pluginapi.CodePermissionDenied)
	_, err = r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapWorkspaceGit, Action: "diff", CallID: "call-git",
		Payload: extMustJSON(t, map[string]string{"path": "--output=/tmp/evil"}),
	})
	extAssertErrCode(t, err, pluginapi.CodeInvalidArgument)
	_, err = r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapWorkspaceGit, Action: "diff", CallID: "call-git",
		Payload: extMustJSON(t, map[string]string{"path": "../escape.txt"}),
	})
	extAssertErrCode(t, err, pluginapi.CodePermissionDenied)
}

func TestChangesManageAndSystemTrashGuards(t *testing.T) {
	ctx := context.Background()
	wsDir, dataDir, outsideDir := t.TempDir(), t.TempDir(), t.TempDir()
	wsFile := filepath.Join(wsDir, "notes.txt")
	dataFile := filepath.Join(dataDir, "sessions.db")
	outsideFile := filepath.Join(outsideDir, "other.txt")
	for _, p := range []string{wsFile, dataFile, outsideFile} {
		if err := os.WriteFile(p, []byte("hello"), 0o600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	changesOps := &extFakeChangesOps{}
	var trashedPaths []string
	r := capimpl.New(capimpl.Config{DataDir: dataDir})
	registerModelMediaExtHandlers(r, Deps{
		ChangesOps: changesOps, DataDir: dataDir,
		TrashFn: func(_ context.Context, path string) error {
			trashedPaths = append(trashedPaths, path)
			return nil
		},
	})
	r.BindCall("call-rw", "com.example.ops", "", 0, &agent.ToolContext{SessionID: "sess-rw", Scope: workspace.Scope{CWD: wsDir, DataDir: dataDir}})
	r.BindCall("call-ro", "com.example.ops", "", 0, &agent.ToolContext{SessionID: "sess-ro", Scope: workspace.Scope{CWD: wsDir, DataDir: dataDir}, EffectiveReadOnly: true})
	caller := capgate.CallerIdentity{PluginID: "com.example.ops"}

	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapChangesInclude, Action: "include", CallID: "call-rw",
		Payload: extMustJSON(t, map[string]string{"path": "notes.txt"}),
	}); err != nil || !workspace.SameFilePath(changesOps.includedPath, workspace.Canonical(wsFile)) {
		t.Fatalf("changes.include failed: included=%q err=%v", changesOps.includedPath, err)
	}
	_, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapChangesInclude, Action: "revert", CallID: "call-rw",
		Payload: extMustJSON(t, map[string]string{"path": "notes.txt"}),
	})
	extAssertErrCode(t, err, pluginapi.CodePermissionDenied)
	if _, err := r.Invoke(ctx, capgate.Request{Caller: caller, Capability: pluginapi.CapChangesManage, Action: "list", CallID: "call-ro"}); err != nil {
		t.Fatalf("changes.manage list should succeed in read-only session: %v", err)
	}
	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapChangesManage, Action: "revert", CallID: "call-rw",
		Payload: extMustJSON(t, map[string]string{"path": "notes.txt"}),
	}); err != nil || !workspace.SameFilePath(changesOps.revertedPath, workspace.Canonical(wsFile)) {
		t.Fatalf("changes.manage revert failed: reverted=%q err=%v", changesOps.revertedPath, err)
	}
	for _, tc := range []struct{ callID, path string }{
		{"call-ro", "notes.txt"}, {"call-rw", dataFile}, {"call-rw", outsideFile},
	} {
		_, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapChangesManage, Action: "revert", CallID: tc.callID,
			Payload: extMustJSON(t, map[string]string{"path": tc.path}),
		})
		extAssertErrCode(t, err, pluginapi.CodePermissionDenied)
	}

	if _, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapSystemTrash, Action: "trash", CallID: "call-rw",
		Payload: extMustJSON(t, map[string]string{"path": "notes.txt"}),
	}); err != nil || len(trashedPaths) != 1 || !workspace.SameFilePath(trashedPaths[0], workspace.Canonical(wsFile)) {
		t.Fatalf("system.trash failed: trashed=%v err=%v", trashedPaths, err)
	}
	for _, tc := range []struct{ callID, path string }{
		{"call-ro", "notes.txt"}, {"call-rw", dataFile}, {"", dataFile},
		{"call-rw", outsideFile}, {"call-rw", wsDir}, {"", outsideFile},
	} {
		_, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapSystemTrash, CallID: tc.callID,
			Payload: extMustJSON(t, map[string]string{"path": tc.path}),
		})
		extAssertErrCode(t, err, pluginapi.CodePermissionDenied)
	}
	if linkPath := filepath.Join(wsDir, "link.txt"); os.Symlink(outsideFile, linkPath) == nil {
		_, err := r.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapSystemTrash, CallID: "call-rw",
			Payload: extMustJSON(t, map[string]string{"path": linkPath}),
		})
		extAssertErrCode(t, err, pluginapi.CodePermissionDenied)
	}
	if len(trashedPaths) != 1 {
		t.Fatalf("rejected system.trash calls must never invoke TrashFn, got %v", trashedPaths)
	}
}

func makeCapextTestPNG(t *testing.T, w, h int, c color.NRGBA) []byte {
	t.Helper()
	img := stdimage.NewNRGBA(stdimage.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestModelImageFullParamsRetryProgressExecuteAndReadOnlyWorkspace(t *testing.T) {
	ctx := context.Background()
	r := capimpl.New(capimpl.Config{})
	var retryEmitted []string
	r.BindCall("call-img-1", "", "", 0, &agent.ToolContext{
		SessionID: "sess-a",
		CallID:    "call-img-1",
		OnOutput: func(chunk string) {
			retryEmitted = append(retryEmitted, chunk)
		},
	})
	defer r.UnbindCall("call-img-1")

	var capturedReq ModelImageRequest
	modelOps := &extFakeModelOps{}
	retryModelOps := &capextImageHookOps{
		fn: func(_ context.Context, req ModelImageRequest) (ModelImageResponse, error) {
			capturedReq = req
			if req.OnRetry != nil {
				req.OnRetry(2, 1500, "502 bad gateway")
			}
			return ModelImageResponse{
				Model:    "gpt-image-1.5",
				Protocol: "openai-images",
				Images: []ImageResult{
					{Ref: "media://sess-a/out-1.png", MIME: "image/png", Width: 1536, Height: 1024, RevisedPrompt: "cinematic fox 1"},
					{Ref: "media://sess-a/out-2.png", MIME: "image/png", Width: 1536, Height: 1024, RevisedPrompt: "cinematic fox 2"},
				},
			}, nil
		},
	}
	_ = modelOps
	registerModelMediaExtHandlers(r, Deps{ModelOps: retryModelOps})
	caller := capgate.CallerIdentity{PluginID: "plume.image"}

	// 1. 跨会话参考图必须返回 CodePermissionDenied。
	_, crossErr := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapModelImage, Action: "generate",
		SessionID: "sess-a", CallID: "call-img-1",
		Payload: extMustJSON(t, ModelImageRequest{
			Prompt:             "edit fox",
			ReferenceMediaRefs: []string{"media://sess-other/ref.png"},
		}),
	})
	extAssertErrCode(t, crossErr, pluginapi.CodePermissionDenied)

	// 2. 完整参数透传、Count 夹紧至 4、OnRetry 写入 ToolContext.OnOutput 与多图元信息回传。
	raw, err := r.Invoke(ctx, capgate.Request{
		Caller: caller, Capability: pluginapi.CapModelImage, Action: "generate",
		SessionID: "sess-a", CallID: "call-img-1",
		Payload: extMustJSON(t, ModelImageRequest{
			Prompt:             "edit fox",
			ReferenceMediaRefs: []string{"media://sess-a/ref.png"},
			Count:              9,
			Model:              "gpt-image-1",
			AspectRatio:        "16:9",
			Size:               "1536x1024",
			Quality:            "high",
			Background:         "transparent",
		}),
	})
	if err != nil {
		t.Fatalf("handleModelImage failed: %v", err)
	}
	if capturedReq.Count != 4 || capturedReq.Model != "gpt-image-1" || capturedReq.AspectRatio != "16:9" ||
		capturedReq.Quality != "high" || capturedReq.Background != "transparent" ||
		len(capturedReq.ReferenceMediaRefs) != 1 || capturedReq.ReferenceMediaRefs[0] != "media://sess-a/ref.png" {
		t.Fatalf("unexpected forwarded ModelImageRequest: %+v", capturedReq)
	}
	if len(retryEmitted) != 1 || !strings.Contains(retryEmitted[0], `"stage":"retrying"`) || !strings.Contains(retryEmitted[0], `"delayMs":1500`) {
		t.Fatalf("expected retry ProgressPayload written to OnOutput, got %v", retryEmitted)
	}
	var resp ModelImageResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("decode model.image response: %v", err)
	}
	if resp.Model != "gpt-image-1.5" || resp.Protocol != "openai-images" || len(resp.Images) != 2 ||
		resp.Images[0].RevisedPrompt != "cinematic fox 1" || resp.Images[1].RevisedPrompt != "cinematic fox 2" {
		t.Fatalf("unexpected model.image response: %+v", resp)
	}

	// 3. ExecuteImageGeneration 端到端桥接：读取授权参考图字节、调用 images.Client、落盘全部返回图并解码真实宽高。
	refPNG := makeCapextTestPNG(t, 12, 10, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	outPNG1 := makeCapextTestPNG(t, 16, 12, color.NRGBA{R: 200, G: 60, B: 40, A: 255})
	outPNG2 := makeCapextTestPNG(t, 20, 14, color.NRGBA{R: 40, G: 180, B: 90, A: 255})
	var sawMultipartEdit bool
	var sawQuality, sawBackground, sawCount string
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/images/edits") {
			sawMultipartEdit = true
			if err := req.ParseMultipartForm(4 << 20); err == nil {
				sawQuality = req.FormValue("quality")
				sawBackground = req.FormValue("background")
				sawCount = req.FormValue("n")
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"b64_json": base64.StdEncoding.EncodeToString(outPNG1), "revised_prompt": "first edit"},
				{"b64_json": base64.StdEncoding.EncodeToString(outPNG2), "revised_prompt": "second edit"},
			},
		})
	}))
	defer imgSrv.Close()

	media := &extFakeMediaOps{
		items: map[string]extFakeMediaItem{
			"media://sess-exec/ref.png": {mime: "image/png", data: refPNG},
		},
	}
	imgClient := images.NewClient(imgSrv.Client())
	imgClient.SetAllowPrivateDownloadForTest(true)
	execRes, err := ExecuteImageGeneration(ctx, ModelImageRequest{
		SessionID:          "sess-exec",
		Prompt:             "add golden lighting",
		ReferenceMediaRefs: []string{"media://sess-exec/ref.png"},
		Count:              2,
		AspectRatio:        "16:9",
		Quality:            "high",
		Background:         "transparent",
	}, imgClient, imgSrv.URL+"/v1", "sk-test", "gpt-image-1", "sess-exec", media)
	if err != nil {
		t.Fatalf("ExecuteImageGeneration failed: %v", err)
	}
	if !sawMultipartEdit || sawQuality != "high" || sawBackground != "transparent" || sawCount != "2" {
		t.Fatalf("expected /images/edits with full params, edit=%v quality=%q bg=%q n=%q", sawMultipartEdit, sawQuality, sawBackground, sawCount)
	}
	if len(execRes.Images) != 2 || execRes.Images[0].Width != 16 || execRes.Images[0].Height != 12 ||
		execRes.Images[1].Width != 20 || execRes.Images[1].Height != 14 ||
		execRes.Images[0].RevisedPrompt != "first edit" || execRes.Images[1].RevisedPrompt != "second edit" {
		t.Fatalf("unexpected ExecuteImageGeneration output: %+v", execRes)
	}

	// 4. PrepareReadOnlyWorkspaceFile 拒绝非法 slug，且隔离目录仅保留单一只读文件（清理残留文件）。
	wsBase := t.TempDir()
	if _, err := PrepareReadOnlyWorkspaceFile(wsBase, "pr-workspaces", "../escape", "PR.md", []byte("x")); err == nil {
		t.Fatal("expected traversal slug rejected")
	}
	dirPath, err := PrepareReadOnlyWorkspaceFile(wsBase, "pr-workspaces", "github-acme-pr-1", "PR.md", []byte("# PR #1\n"))
	if err != nil {
		t.Fatalf("PrepareReadOnlyWorkspaceFile first write failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dirPath, "stale.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareReadOnlyWorkspaceFile(wsBase, "pr-workspaces", "github-acme-pr-1", "PR.md", []byte("# PR #1 v2\n")); err != nil {
		t.Fatalf("PrepareReadOnlyWorkspaceFile second write failed: %v", err)
	}
	ents, err := os.ReadDir(dirPath)
	if err != nil || len(ents) != 1 || ents[0].Name() != "PR.md" {
		t.Fatalf("expected only PR.md in temp workspace, got ents=%v err=%v", ents, err)
	}
}

type capextImageHookOps struct {
	fn func(context.Context, ModelImageRequest) (ModelImageResponse, error)
}

func (h *capextImageHookOps) Complete(context.Context, ModelCompleteRequest) (ModelCompleteResponse, error) {
	return ModelCompleteResponse{}, nil
}

func (h *capextImageHookOps) GenerateImage(ctx context.Context, req ModelImageRequest) (ModelImageResponse, error) {
	return h.fn(ctx, req)
}

func (h *capextImageHookOps) ScanUsage(context.Context, UsageScanRequest) (json.RawMessage, error) {
	return nil, nil
}
