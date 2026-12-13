// plugin_runtime_wire_test.go 验证外部插件实例退出代际校验，以及不构造 *app/*state.App 的纯后端插件装配闭环。
package shell

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/llm"
	"plume/internal/core/providers"
	"plume/internal/core/session"
	"plume/internal/plugin/host/capgate"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
)

func TestShouldClearPluginNativeMountsOnInstanceStopped(t *testing.T) {
	if shouldClearPluginNativeMountsOnInstanceStopped(1, 2) {
		t.Fatal("过期代际停止回调不应触发 ClearNativeMounts")
	}
	if shouldClearPluginNativeMountsOnInstanceStopped(0, 2) {
		t.Fatal("存在活跃实例时零代际停止回调不应误伤新活跃实例")
	}
	if !shouldClearPluginNativeMountsOnInstanceStopped(2, 2) {
		t.Fatal("当前活跃代际停止应正常触发 ClearNativeMounts")
	}
	if !shouldClearPluginNativeMountsOnInstanceStopped(1, 0) {
		t.Fatal("已无活跃实例时应正常触发原生槽位挂载状态清理")
	}
	if !shouldClearPluginNativeMountsOnInstanceStopped(0, 0) {
		t.Fatal("无活跃实例且停止代际为 0 时应允许兜底清理")
	}
}

func TestWirePluginBackendRuntimeWithoutStateApp(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatalf("open session store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	rt := state.NewRuntime(state.RuntimeOptions{
		DataDir: dataDir,
		Store:   store,
	})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	provReg := providers.NewRegistry(providers.NewStore(dataDir))
	if err := provReg.SaveProvider(llm.ProviderConfig{
		ID:      "openai",
		Name:    "OpenAI",
		API:     llm.APIOpenAIResponses,
		BaseURL: "https://api.example.com/v1",
		APIKey:  "sk-placeholder",
		Enabled: true,
		Models: []llm.ProviderModel{{
			ModelID:          "gpt-5",
			Name:             "GPT-5",
			ContextWindow:    128000,
			SupportsThinking: true,
			SupportsTools:    true,
		}},
	}); err != nil {
		t.Fatalf("save provider: %v", err)
	}

	pluginRT := pluginruntime.New(dataDir, nil)
	t.Cleanup(func() { _ = pluginRT.Close(ctx) })

	unwire := wirePluginBackendRuntime(pluginBackendWireDeps{
		RT:          rt,
		PluginRT:    pluginRT,
		Store:       store,
		DataDir:     dataDir,
		ProviderReg: provReg,
	})
	t.Cleanup(unwire)

	if rt.Ext.DynamicMCPServers == nil || rt.Ext.PluginMCPDirs == nil {
		t.Fatal("wirePluginBackendRuntime 必须装配 DynamicMCPServers 与 PluginMCPDirs")
	}
	rt.Ext.Plugins.PublishEvent(stateplugins.SessionEvent{
		Kind:      stateplugins.EventSessionOpened,
		SessionID: "obs-1",
	})

	sum1, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "backend-sess-1"})
	if err != nil {
		t.Fatalf("create session 1: %v", err)
	}
	sum2, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "backend-sess-2"})
	if err != nil {
		t.Fatalf("create session 2: %v", err)
	}
	nowMs := time.Now().UnixMilli()
	if _, err := store.RecordSpend(ctx, session.SpendRecord{
		SessionID:  sum1.ID,
		Timestamp:  nowMs,
		Provider:   "openai",
		Model:      "gpt-5",
		Input:      120,
		Output:     80,
		CacheRead:  30,
		CacheWrite: 10,
		Cost:       0.42,
		Priced:     true,
	}); err != nil {
		t.Fatalf("record spend 1: %v", err)
	}
	if _, err := store.RecordSpend(ctx, session.SpendRecord{
		SessionID: sum2.ID,
		Timestamp: nowMs,
		Provider:  "openai",
		Model:     "gpt-5",
		Input:     50,
		Output:    25,
		Cost:      0.18,
		Priced:    true,
	}); err != nil {
		t.Fatalf("record spend 2: %v", err)
	}

	gate := capgate.NewGate(pluginRT.CapRouter(), capgate.QuotaConfig{})
	caller := capgate.CallerIdentity{
		PluginID: "com.example.backend",
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapUsageScan},
			{Name: pluginapi.CapSessionsRead},
			{Name: pluginapi.CapSessionStoreWrite},
			{Name: pluginapi.CapSessionStoreRead},
			{Name: pluginapi.CapMediaRW},
		},
	}

	// 1. 验证纯后端 ScanUsage（按会话过滤与全局统计）。
	scanPayload, _ := json.Marshal(map[string]any{"sessionId": sum1.ID})
	rawScan, err := gate.Invoke(ctx, capgate.Request{
		Caller:     caller,
		Capability: pluginapi.CapUsageScan,
		Action:     "scan",
		Payload:    scanPayload,
	})
	if err != nil {
		t.Fatalf("CapUsageScan invoke failed: %v", err)
	}
	var scanRes struct {
		Entries          int     `json:"entries"`
		TotalCost        float64 `json:"totalCost"`
		InputTokens      int     `json:"inputTokens"`
		OutputTokens     int     `json:"outputTokens"`
		CacheReadTokens  int     `json:"cacheReadTokens"`
		CacheWriteTokens int     `json:"cacheWriteTokens"`
	}
	if err := json.Unmarshal(rawScan, &scanRes); err != nil {
		t.Fatalf("unmarshal scan result: %v (%s)", err, rawScan)
	}
	if scanRes.Entries != 1 || scanRes.InputTokens != 120 || scanRes.OutputTokens != 80 ||
		scanRes.CacheReadTokens != 30 || scanRes.CacheWriteTokens != 10 || scanRes.TotalCost < 0.419 || scanRes.TotalCost > 0.421 {
		t.Fatalf("ScanUsage 统计结果与写入账本不符: %+v", scanRes)
	}

	// 2. 验证纯后端会话只读查询与 provReg 模型列表。
	rawGet, err := gate.Invoke(ctx, capgate.Request{
		Caller:     caller,
		Capability: pluginapi.CapSessionsRead,
		Action:     "get",
		SessionID:  sum1.ID,
	})
	if err != nil {
		t.Fatalf("CapSessionsRead get failed: %v", err)
	}
	var getRes struct {
		Session session.Summary `json:"session"`
	}
	if err := json.Unmarshal(rawGet, &getRes); err != nil || getRes.Session.ID != sum1.ID || getRes.Session.Title != "backend-sess-1" {
		t.Fatalf("CapSessionsRead get 结果异常: %+v err=%v", getRes, err)
	}

	rawModels, err := gate.Invoke(ctx, capgate.Request{
		Caller:     caller,
		Capability: pluginapi.CapSessionsRead,
		Action:     "models",
	})
	if err != nil {
		t.Fatalf("CapSessionsRead models failed: %v", err)
	}
	var modelsRes struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(rawModels, &modelsRes); err != nil || len(modelsRes.Models) != 1 || modelsRes.Models[0]["id"] != "openai/gpt-5" {
		t.Fatalf("纯后端 ListModels 应从 provReg 返回已启用模型，实际: %s err=%v", rawModels, err)
	}

	// 3. 验证纯后端媒体存储读写。
	pngB64 := base64.StdEncoding.EncodeToString([]byte("png-bytes"))
	saveMediaPayload, _ := json.Marshal(map[string]any{
		"sessionId": sum1.ID,
		"mime":      "image/png",
		"data":      pngB64,
	})
	if _, err := gate.Invoke(ctx, capgate.Request{
		Caller:     caller,
		Capability: pluginapi.CapMediaRW,
		Action:     "save",
		SessionID:  sum1.ID,
		Payload:    saveMediaPayload,
	}); err != nil {
		t.Fatalf("CapMediaRW save failed: %v", err)
	}

	// 4. 验证会话 KV 存储与 store.OnDeleted 会话删除自动清理闭环。
	if _, err := gate.Invoke(ctx, capgate.Request{
		Caller:     caller,
		Capability: pluginapi.CapSessionStoreWrite,
		Action:     "set",
		SessionID:  sum1.ID,
		Payload:    json.RawMessage(`{"key":"draft","value":"hello-backend"}`),
	}); err != nil {
		t.Fatalf("CapSessionStoreWrite set failed: %v", err)
	}
	sessKVFile1 := filepath.Join(dataDir, "plugin-data", caller.PluginID, "session-store", sum1.ID+".json")
	if _, err := os.Stat(sessKVFile1); err != nil {
		t.Fatalf("写入会话 KV 后磁盘文件应存在: %v", err)
	}

	if err := store.Delete(ctx, sum1.ID); err != nil {
		t.Fatalf("store.Delete sum1 failed: %v", err)
	}
	if _, err := os.Stat(sessKVFile1); !os.IsNotExist(err) {
		t.Fatalf("store.Delete 触发 OnDeleted 后应清理插件会话存储文件，stat err=%v", err)
	}
	rawAfterDel, err := gate.Invoke(ctx, capgate.Request{
		Caller:     caller,
		Capability: pluginapi.CapSessionStoreRead,
		Action:     "get",
		SessionID:  sum1.ID,
		Payload:    json.RawMessage(`{"key":"draft"}`),
	})
	if err != nil {
		t.Fatalf("CapSessionStoreRead after delete failed: %v", err)
	}
	var kvAfter struct {
		Found bool `json:"found"`
	}
	if err := json.Unmarshal(rawAfterDel, &kvAfter); err != nil || kvAfter.Found {
		t.Fatalf("会话删除后 session_store 条目必须已被清除，实际: %s err=%v", rawAfterDel, err)
	}

	// 5. 验证返回清理闭包幂等解绑 store.OnDeleted 监听。
	if _, err := gate.Invoke(ctx, capgate.Request{
		Caller:     caller,
		Capability: pluginapi.CapSessionStoreWrite,
		Action:     "set",
		SessionID:  sum2.ID,
		Payload:    json.RawMessage(`{"key":"keep","value":true}`),
	}); err != nil {
		t.Fatalf("CapSessionStoreWrite sum2 failed: %v", err)
	}
	sessKVFile2 := filepath.Join(dataDir, "plugin-data", caller.PluginID, "session-store", sum2.ID+".json")
	unwire()
	unwire()
	if err := store.Delete(ctx, sum2.ID); err != nil {
		t.Fatalf("store.Delete sum2 failed: %v", err)
	}
	if _, err := os.Stat(sessKVFile2); err != nil {
		t.Fatalf("unwire 解绑后删除会话不应再触发已卸载的插件会话清理钩子，stat err=%v", err)
	}
}

func TestWirePluginBackendRuntimeUsageScanFullFieldsAndPagination(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	store, err := session.Open(ctx, filepath.Join(dataDir, "sessions.db"))
	if err != nil {
		t.Fatalf("open session store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir, Store: store})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })

	pluginRT := pluginruntime.New(dataDir, nil)
	t.Cleanup(func() { _ = pluginRT.Close(ctx) })

	unwire := wirePluginBackendRuntime(pluginBackendWireDeps{
		RT:       rt,
		PluginRT: pluginRT,
		Store:    store,
		DataDir:  dataDir,
	})
	t.Cleanup(unwire)

	i64 := func(v int64) *int64 { return &v }
	i32 := func(v int) *int { return &v }
	f64 := func(v float64) *float64 { return &v }
	cause := func(c session.CacheMissCause) *session.CacheMissCause { return &c }

	sum1, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "usage-s1"})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	baseMs := int64(1767225600123)
	id1, err := store.RecordSpend(ctx, session.SpendRecord{
		SessionID: sum1.ID, Timestamp: baseMs, Provider: "anthropic", Model: "claude-sonnet-4",
		Input: 1200, Output: 450, CacheRead: 800, CacheWrite: 150, Cost: 0.052, Priced: true, AttemptOutput: 470,
		StreamMS: i64(2100), FirstTokenMS: i64(0), DurationMS: i64(3100), ThinkingMS: i64(640), Prompt: i32(2150),
		Parts: session.SpendParts{
			System: f64(100.5), Instructions: f64(200.25), Skills: f64(30.0), ToolDefs: f64(400.5),
			User: f64(50.0), Injected: f64(60.5), Assistant: f64(70.25), ToolResults: f64(80.5),
			OutputThinking: f64(90.0), OutputReply: f64(10.5),
		},
		Turns: i32(3), Tools: i32(6), ToolErrors: i32(1), ToolMS: i64(880),
		MissTokens: i32(2048), MissCost: f64(0.006), MissCause: cause(session.MissCauseTools),
	})
	if err != nil {
		t.Fatalf("record spend 1: %v", err)
	}
	// 同毫秒第二条未计价记录，检验确定性排序 (ts ASC, id ASC) 与 priced=false 语义。
	id2, err := store.RecordSpend(ctx, session.SpendRecord{
		SessionID: sum1.ID, Timestamp: baseMs, Provider: "local", Model: "ollama/qwen",
		Input: 300, Output: 120, Cost: 0, Priced: false,
	})
	if err != nil {
		t.Fatalf("record spend 2: %v", err)
	}
	// 第三条无 session_id 的全局账本记录，检验全局扫描保留且会话过滤排除。
	id3, err := store.RecordSpend(ctx, session.SpendRecord{
		SessionID: "", Timestamp: baseMs + 500, Provider: "openai", Model: "gpt-5",
		Input: 400, Output: 200, Cost: 0.03, Priced: true,
	})
	if err != nil {
		t.Fatalf("record spend 3: %v", err)
	}

	gate := capgate.NewGate(pluginRT.CapRouter(), capgate.QuotaConfig{})
	caller := capgate.CallerIdentity{
		PluginID:     "plume.usage",
		Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapUsageScan}},
	}

	type scanPage struct {
		Entries          int64                     `json:"entries"`
		Requests         int64                     `json:"requests"`
		TotalCost        float64                   `json:"totalCost"`
		InputTokens      int64                     `json:"inputTokens"`
		OutputTokens     int64                     `json:"outputTokens"`
		CacheReadTokens  int64                     `json:"cacheReadTokens"`
		CacheWriteTokens int64                     `json:"cacheWriteTokens"`
		Records          []capext.UsageSpendRecord `json:"records"`
		NextCursor       string                    `json:"nextCursor"`
	}

	var all []capext.UsageSpendRecord
	cursor := ""
	for pageNo := 0; pageNo < 4; pageNo++ {
		payload, _ := json.Marshal(capext.UsageScanRequest{Limit: 2, Cursor: cursor})
		raw, err := gate.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapUsageScan, Action: "scan", Payload: payload,
		})
		if err != nil {
			t.Fatalf("CapUsageScan page %d failed: %v", pageNo, err)
		}
		// 同步核验线协议能力响应体解码（含 256 KiB MaxPayloadBytes 硬红线）。
		wrapped, _ := json.Marshal(map[string]json.RawMessage{"data": raw})
		if _, err := pluginapi.DecodeCapabilityResult(wrapped); err != nil {
			t.Fatalf("DecodeCapabilityResult page %d failed: %v", pageNo, err)
		}
		var page scanPage
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatalf("unmarshal page %d: %v (%s)", pageNo, err, raw)
		}
		if page.Entries != 3 || page.Requests != 3 || page.InputTokens != 1900 || page.OutputTokens != 770 ||
			page.CacheReadTokens != 800 || page.CacheWriteTokens != 150 || page.TotalCost < 0.0819 || page.TotalCost > 0.0821 {
			t.Fatalf("global summary mismatch on page %d: %+v", pageNo, page)
		}
		all = append(all, page.Records...)
		if pageNo == 0 && (len(page.Records) != 2 || page.NextCursor == "") {
			t.Fatalf("expected 2 records + nextCursor on page 0, got %+v", page)
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if len(all) != 3 || all[0].ID != id1 || all[1].ID != id2 || all[2].ID != id3 {
		t.Fatalf("paginated records order/ids mismatch: got=%+v want ids=[%d,%d,%d]", all, id1, id2, id3)
	}
	r0 := all[0]
	if r0.SessionID != sum1.ID || r0.CreatedAtMS != baseMs || !r0.Priced || r0.AttemptOutput != 470 ||
		r0.StreamMS == nil || *r0.StreamMS != 2100 || r0.FirstTokenMS == nil || *r0.FirstTokenMS != 0 ||
		r0.DurationMS == nil || *r0.DurationMS != 3100 || r0.ThinkingMS == nil || *r0.ThinkingMS != 640 ||
		r0.Prompt == nil || *r0.Prompt != 2150 || r0.Turns == nil || *r0.Turns != 3 ||
		r0.Tools == nil || *r0.Tools != 6 || r0.ToolErrors == nil || *r0.ToolErrors != 1 ||
		r0.ToolMS == nil || *r0.ToolMS != 880 || r0.MissTokens == nil || *r0.MissTokens != 2048 ||
		r0.MissCost == nil || *r0.MissCost != 0.006 || r0.MissCause == nil || *r0.MissCause != "tools" ||
		r0.Parts == nil || r0.Parts.System == nil || *r0.Parts.System != 100.5 ||
		r0.Parts.Instructions == nil || *r0.Parts.Instructions != 200.25 ||
		r0.Parts.Skills == nil || *r0.Parts.Skills != 30.0 ||
		r0.Parts.ToolDefs == nil || *r0.Parts.ToolDefs != 400.5 ||
		r0.Parts.User == nil || *r0.Parts.User != 50.0 ||
		r0.Parts.Injected == nil || *r0.Parts.Injected != 60.5 ||
		r0.Parts.Assistant == nil || *r0.Parts.Assistant != 70.25 ||
		r0.Parts.ToolResults == nil || *r0.Parts.ToolResults != 80.5 ||
		r0.Parts.OutputThinking == nil || *r0.Parts.OutputThinking != 90.0 ||
		r0.Parts.OutputReply == nil || *r0.Parts.OutputReply != 10.5 {
		t.Fatalf("record 0 full 34-column fidelity mismatch: %+v parts=%+v", r0, r0.Parts)
	}
	if all[1].Priced || all[1].CreatedAtMS != baseMs || all[1].Parts != nil {
		t.Fatalf("record 1 unpriced semantics mismatch: %+v", all[1])
	}
	if all[2].SessionID != "" || all[2].CreatedAtMS != baseMs+500 {
		t.Fatalf("record 2 global record mismatch: %+v", all[2])
	}

	// 验证非法 cursor 与负数 limit 返回明确 CodeInvalidArgument 错误。
	for _, bad := range []capext.UsageScanRequest{{Cursor: "not-a-valid-cursor"}, {Cursor: "v1:100:-5"}, {Limit: -2}} {
		payload, _ := json.Marshal(bad)
		_, err := gate.Invoke(ctx, capgate.Request{
			Caller: caller, Capability: pluginapi.CapUsageScan, Action: "scan", Payload: payload,
		})
		var pe *pluginapi.Error
		if !errors.As(err, &pe) || pe.Code != pluginapi.CodeInvalidArgument {
			t.Fatalf("expected CodeInvalidArgument for %+v, got %v", bad, err)
		}
	}
}
