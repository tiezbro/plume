// plugin_runtime_wire_test.go 验证外部插件实例退出代际校验，以及不构造 *app/*state.App 的纯后端插件装配闭环。
package shell

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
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
	pluginRT.PublishLifecycle(ctx, pluginapi.HookEvent{
		Name:      pluginapi.EventSessionOpened,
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

func TestRegisterBuiltinContractPluginsCatalogMigrationAndHotToggle(t *testing.T) {
	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.app.Prefs.ReduceMotion = "on"

	// 预先写入旧版 preferences.json 插件配置并经 LoadPreferences 提取，验证 plume.review 一次性 DefaultEffort 种子迁移生效。
	if err := os.WriteFile(filepath.Join(h.app.DataDir, "preferences.json"), []byte(`{
  "plugins": {
    "plume.review": {
      "enabled": true,
      "settings": {"defaultEffort": "high"}
    }
  }
}`), 0o600); err != nil {
		t.Fatalf("write legacy preferences.json: %v", err)
	}
	loadedPrefs, err := state.LoadPreferences(h.app.DataDir)
	if err != nil {
		t.Fatalf("LoadPreferences failed: %v", err)
	}
	loadedPrefs.ReduceMotion = "on"
	h.app.Prefs = loadedPrefs

	pluginRT := pluginruntime.NewWithOptions(h.app.DataDir, h.app.RT.Dispatch, func(id string) bool {
		return h.app.Prefs.PluginEnabled(id, true)
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	h.app.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	pluginRT.Attach(h.app.PluginSurfaces.SetSurfaces)
	h.app.initPluginUIManager(pluginRT, h.app.DataDir)
	if err := RegisterBuiltinContractPlugins(&h.app.App, pluginRT); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugins failed: %v", err)
	}
	unregV2 := h.app.wirePluginRuntimeV2(pluginRT, h.store)
	t.Cleanup(unregV2)

	h.applyUntil("3 个 onStartup 纯契约内置插件就绪且 plume.usage 已登记启用", func() bool {
		ready := map[string]bool{}
		usageEnabled := false
		for _, e := range pluginRT.CatalogSnapshot() {
			if e.Phase == "ready" {
				ready[e.ID] = true
			}
			if e.ID == "plume.usage" && e.Status == "enabled" {
				usageEnabled = true
			}
		}
		return ready["plume.session-status-cards"] && usageEnabled && ready["plume.review"] && ready["plume.sessions"]
	})

	cat := h.app.pluginCatalog(locales.In("zh-Hans"))
	byID := make(map[string]stateplugins.PluginOverview, len(cat))
	for _, item := range cat {
		byID[item.ID] = item
	}
	wantMeta := map[string]stateplugins.PluginCategory{
		"plume.session-status-cards": stateplugins.CategoryAppearance,
		"plume.usage":                stateplugins.CategoryWorkspace,
		"plume.review":               stateplugins.CategoryWorkflow,
		"plume.sessions":             stateplugins.CategoryCollaboration,
	}
	for id, wantCat := range wantMeta {
		item, ok := byID[id]
		if !ok {
			t.Fatalf("pure contract builtin plugin %q missing from Catalog", id)
		}
		if item.Source != stateplugins.SourceBuiltin || item.Origin != "builtin" || item.Status != stateplugins.StatusEnabled || item.Category != wantCat {
			t.Fatalf("unexpected catalog overview for %s: %+v (want cat=%v)", id, item, wantCat)
		}
		if err := h.app.setPluginEnabled(id, false); err != nil {
			t.Fatalf("disable pure contract plugin %s failed: %v", id, err)
		}
		h.applyUntil("persist disabled state for "+id, func() bool {
			return !h.app.Prefs.PluginEnabled(id, true)
		})
		if err := h.app.setPluginEnabled(id, true); err != nil {
			t.Fatalf("re-enable pure contract plugin %s failed: %v", id, err)
		}
		h.applyUntil("persist re-enabled state for "+id, func() bool {
			return h.app.Prefs.PluginEnabled(id, false)
		})
	}

	// 验证 plume.review 的旧 DefaultEffort="high" 种子生效（不传 --effort 时生成 4 路深度审阅提示词）。
	s1 := seedTestSession(t, h, "种子迁移校验", nil)
	type cmdOut struct {
		resp pluginapi.CommandExecResponse
		err  error
	}
	ch := make(chan cmdOut, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		resp, _, err := pluginRT.CommandHub().Execute(ctx, "/review", "", s1.ID, h.app.SessionCWD(s1.ID))
		ch <- cmdOut{resp: resp, err: err}
	}()
	var got cmdOut
	h.applyUntil("执行 /review 验证 DefaultEffort 种子迁移", func() bool {
		select {
		case got = <-ch:
			return true
		default:
			return false
		}
	})
	if got.err != nil || !got.resp.Handled || !strings.Contains(got.resp.Prompt, "`high`") {
		t.Fatalf("legacy DefaultEffort=high seed did not take effect: err=%v resp=%+v", got.err, got.resp)
	}
}

func TestHostActionOpenPanelFilePreviewAndPathGuard(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.ReduceMotion = "on"
	wsDir := t.TempDir()
	s1, err := h.store.CreateWithOptions(context.Background(), session.CreateOptions{Title: "预览校验", CWD: wsDir})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = append(h.app.Sessions, s1)
	h.app.CurrentID = s1.ID

	scratchDir, err := h.app.RT.Data.ScratchMgr.EnsureSessionDir(s1.ID)
	if err != nil {
		t.Fatalf("ensure scratch dir: %v", err)
	}
	intentFile := filepath.Join(scratchDir, "review", "intent.md")
	if err := os.MkdirAll(filepath.Dir(intentFile), 0o700); err != nil {
		t.Fatalf("mkdir review dir: %v", err)
	}
	if err := os.WriteFile(intentFile, []byte("# Review Brief\n\nIntent body"), 0o600); err != nil {
		t.Fatalf("write intent.md: %v", err)
	}

	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write secret file: %v", err)
	}
	escapeLink := filepath.Join(scratchDir, "escape.md")
	if err := os.Symlink(outsideFile, escapeLink); err != nil {
		t.Fatalf("create file escape symlink: %v", err)
	}
	danglingScratchLink := filepath.Join(scratchDir, "dangling.md")
	if err := os.Symlink(filepath.Join(outsideDir, "nonexistent.txt"), danglingScratchLink); err != nil {
		t.Fatalf("create dangling scratch symlink: %v", err)
	}
	danglingCwdLink := filepath.Join(wsDir, "dangling_cwd.md")
	if err := os.Symlink(filepath.Join(outsideDir, "nonexistent_cwd.txt"), danglingCwdLink); err != nil {
		t.Fatalf("create dangling cwd symlink: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(scratchDir, "review", "escape_dir")); err != nil {
		t.Fatalf("create ancestor escape symlink in scratch: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(wsDir, "escape_ws_dir")); err != nil {
		t.Fatalf("create ancestor escape symlink in cwd: %v", err)
	}
	if err := os.Symlink("loop_b", filepath.Join(scratchDir, "loop_a")); err != nil {
		t.Fatalf("create symlink loop_a: %v", err)
	}
	if err := os.Symlink("loop_a", filepath.Join(scratchDir, "loop_b")); err != nil {
		t.Fatalf("create symlink loop_b: %v", err)
	}

	// 建立另一个独立会话的 scratch 文件，验证跨会话 scratch 越权路径绝不放行。
	s2, err := h.store.CreateWithOptions(context.Background(), session.CreateOptions{Title: "其他会话", CWD: t.TempDir()})
	if err != nil {
		t.Fatalf("create other session: %v", err)
	}
	h.app.Sessions = append(h.app.Sessions, s2)
	otherScratchDir, err := h.app.RT.Data.ScratchMgr.EnsureSessionDir(s2.ID)
	if err != nil {
		t.Fatalf("ensure other scratch dir: %v", err)
	}
	otherIntentFile := filepath.Join(otherScratchDir, "review", "intent.md")
	if err := os.MkdirAll(filepath.Dir(otherIntentFile), 0o700); err != nil {
		t.Fatalf("mkdir other review dir: %v", err)
	}
	if err := os.WriteFile(otherIntentFile, []byte("# Other Secret Brief"), 0o600); err != nil {
		t.Fatalf("write other intent.md: %v", err)
	}

	runHostAction := func(act uischema.HostAction) (json.RawMessage, error) {
		type res struct {
			raw json.RawMessage
			err error
		}
		ch := make(chan res, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			raw, err := h.app.handlePluginHostAction(ctx, "plume.review", act)
			ch <- res{raw: raw, err: err}
		}()
		var got res
		h.applyUntil("执行 HostAction file_preview", func() bool {
			select {
			case got = <-ch:
				return true
			default:
				return false
			}
		})
		return got.raw, got.err
	}

	// 1. 相对路径 review/intent.md 安全解析到当前会话 scratch 并打开预览标签。
	if _, err := runHostAction(uischema.HostAction{
		Kind:         uischema.HostActionOpenPanel,
		Target:       "file_preview",
		Payload:      map[string]any{"path": "review/intent.md"},
		GestureToken: "g-1",
	}); err != nil {
		t.Fatalf("relative file_preview failed: %v", err)
	}
	tab := h.app.ActivePanelTab()
	if !h.app.Panels.PanelOpen || tab == nil || tab.Kind != state.PanelPreview || tab.Preview == nil || filepath.Clean(tab.Preview.Path) != filepath.Clean(intentFile) {
		t.Fatalf("expected preview tab for %q, got open=%v tab=%+v", intentFile, h.app.Panels.PanelOpen, tab)
	}

	// 2. 分屏场景：当前激活会话切至 s2 后，携带 payload.sessionId=s1 仍可合法打开 s1 自身 scratch 绝对路径。
	h.app.CurrentID = s2.ID
	if _, err := runHostAction(uischema.HostAction{
		Kind:         uischema.HostActionOpenPanel,
		Target:       "file_preview",
		Payload:      map[string]any{"path": intentFile, "sessionId": s1.ID},
		GestureToken: "g-split",
	}); err != nil {
		t.Fatalf("explicit sessionId split-pane file_preview failed: %v", err)
	}
	h.app.CurrentID = s1.ID

	// 3. 越权路径（.. 穿越、工作区外绝对路径、跨会话 scratch 绝对路径、文件软链、祖先软链+不存在文件、悬空软链、软链环、空路径）一律拒绝。
	badPaths := []string{
		"../secret.txt",
		"../../etc/passwd",
		outsideFile,
		otherIntentFile,
		escapeLink,
		"escape.md",
		danglingScratchLink,
		"dangling.md",
		"dangling_cwd.md",
		"review/escape_dir/future.md",
		"escape_ws_dir/missing.md",
		"loop_a",
		"   ",
	}
	for _, badPath := range badPaths {
		if _, err := runHostAction(uischema.HostAction{
			Kind:         uischema.HostActionOpenPanel,
			Target:       "file_preview",
			Payload:      map[string]any{"path": badPath},
			GestureToken: "g-bad",
		}); err == nil {
			t.Fatalf("expected unsafe preview path %q to be rejected", badPath)
		}
	}

	// 4. 即使当前无活跃会话（scratchDir == ""），任何 scratch 绝对路径也必须被拒绝，不得回退放行 scratchBase。
	h.app.CurrentID = ""
	if _, err := runHostAction(uischema.HostAction{
		Kind:         uischema.HostActionOpenPanel,
		Target:       "file_preview",
		Payload:      map[string]any{"path": otherIntentFile},
		GestureToken: "g-empty-sid",
	}); err == nil {
		t.Fatalf("expected cross-session scratch path %q to be rejected when sessionId is empty", otherIntentFile)
	}
}

func TestStartPaneFingerprintChangeNotifiesPanelDomain(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.ReduceMotion = "on"
	pluginRT := pluginruntime.NewWithOptions(h.app.DataDir, h.app.RT.Dispatch, func(string) bool { return true })
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	h.app.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	pluginRT.Attach(h.app.PluginSurfaces.SetSurfaces)
	h.app.initPluginUIManager(pluginRT, h.app.DataDir)
	if err := RegisterBuiltinContractPlugins(&h.app.App, pluginRT); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugins failed: %v", err)
	}
	unreg := h.app.wirePluginRuntimeV2(pluginRT, h.store)
	t.Cleanup(unreg)

	h.applyUntil("plume.review 就绪", func() bool {
		for _, e := range pluginRT.CatalogSnapshot() {
			if e.ID == "plume.review" && e.Phase == "ready" {
				return true
			}
		}
		return false
	})

	s1, err := h.store.CreateWithOptions(context.Background(), session.CreateOptions{Title: "指纹测试会话", CWD: t.TempDir()})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = append(h.app.Sessions, s1)
	h.app.CurrentID = s1.ID
	h.settle()

	panelBefore := h.app.Signals.Signal(kit.DomainPanel).Peek()
	pluginsBefore := h.app.Signals.Signal(kit.DomainPlugins).Peek()
	sidebarBefore := h.app.Signals.Signal(kit.DomainSidebar).Peek()
	fpBefore := h.app.PluginSurfaces.StartPaneFingerprint()

	args, _ := json.Marshal(map[string]any{
		"background":     "校验 StartPaneFingerprint 增量通知",
		"implementation": "写入审阅简报以触发 StartPaneItem 发布",
	})
	out := runAgentToolWithHarness(t, h, pluginRT, "plume.review/review_brief", &agent.ToolContext{
		SessionID:  s1.ID,
		CallID:     "call-fp-1",
		IsTopLevel: true,
		Scratch:    h.app.RT.Data.ScratchMgr,
	}, args)
	if out.IsError {
		t.Fatalf("review_brief failed: %s", out.Content)
	}

	h.applyUntil("StartPaneFingerprint 变化通知 DomainPanel 与 DomainPlugins", func() bool {
		return h.app.PluginSurfaces.StartPaneFingerprint() != fpBefore &&
			h.app.Signals.Signal(kit.DomainPanel).Peek() > panelBefore &&
			h.app.Signals.Signal(kit.DomainPlugins).Peek() > pluginsBefore
	})
	if h.app.Signals.Signal(kit.DomainSidebar).Peek() != sidebarBefore {
		t.Fatal("仅 StartPaneItem 变化不应误触发 DomainSidebar 刷新")
	}
}

func TestPublishTurnFinishedNotifiesSidebarDomain(t *testing.T) {
	h := newHarness(t)
	pluginRT := pluginruntime.New(h.app.DataDir, h.app.RT.Dispatch)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	h.app.initPluginUIManager(pluginRT, h.app.DataDir)

	var evMu sync.Mutex
	var gotEvents []pluginapi.HookEvent
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              "plume.turn-finished-probe",
			Version:         "1.0.0",
			DisplayName:     "Turn Finished Probe",
			API:             pluginapi.V2_2Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnStartup},
			Events:          []pluginapi.EventHook{pluginapi.EventTurnFinished},
		},
		RunStream: func(ctx context.Context, r io.Reader, w io.Writer) error {
			srv := pluginsdk.New(pluginapi.Identity{ID: "plume.turn-finished-probe", Version: "1.0.0"})
			_ = srv.OnHook(string(pluginapi.EventTurnFinished), func(_ context.Context, ev pluginapi.HookEvent) error {
				evMu.Lock()
				gotEvents = append(gotEvents, ev)
				evMu.Unlock()
				return nil
			})
			return srv.RunStream(ctx, r, w)
		},
	}); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin failed: %v", err)
	}
	unreg := h.app.wirePluginRuntimeV2(pluginRT, h.store)
	t.Cleanup(unreg)
	h.applyUntil("turn-finished 探针插件就绪", func() bool {
		for _, e := range pluginRT.CatalogSnapshot() {
			if e.ID == "plume.turn-finished-probe" && e.Phase == "ready" {
				return true
			}
		}
		return false
	})

	before := h.app.Signals.Signal(kit.DomainSidebar).Peek()
	h.app.publishTurnFinished("s-1", "completed")
	after := h.app.Signals.Signal(kit.DomainSidebar).Peek()
	if after <= before {
		t.Fatalf("publishTurnFinished 必须同步通知 kit.DomainSidebar：before=%d after=%d", before, after)
	}
	h.applyUntil("收到 turn.finished 生命周期事件", func() bool {
		evMu.Lock()
		defer evMu.Unlock()
		return len(gotEvents) > 0
	})
	evMu.Lock()
	ev := gotEvents[0]
	evMu.Unlock()
	if ev.Name != pluginapi.EventTurnFinished || ev.SessionID != "s-1" || ev.Outcome != pluginapi.OutcomeCompleted {
		t.Fatalf("publishTurnFinished 应广播 turn.finished(completed)，got=%+v", ev)
	}
}

func TestMapPluginOverviewPreservesDesiredEnabledAndPhase(t *testing.T) {
	ov := mapPluginOverview(pluginruntime.PluginEntry{
		ID:             "vendor.faulty",
		Name:           "Faulty Worker",
		Version:        "1.0.0",
		Origin:         "external",
		Status:         "unavailable",
		DesiredEnabled: true,
		Phase:          "faulted",
		Reason:         "process_exited: crash",
		CanDisable:     true,
	}, nil, false)
	if !ov.DesiredEnabled || ov.Phase != "faulted" || ov.Status != stateplugins.StatusUnavailable || ov.Reason != "process_exited: crash" {
		t.Fatalf("mapPluginOverview 必须透传 DesiredEnabled 与 Phase，got=%+v", ov)
	}
	if ov.Source != stateplugins.SourceExternal || ov.Origin != "external" {
		t.Fatalf("外部插件来源映射错误：got=%+v", ov)
	}
}
