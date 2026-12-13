// plugin_runtime_wire_test.go 验证外部插件实例退出代际校验，以及不构造 *app/*state.App 的纯后端插件装配闭环。
package shell

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
