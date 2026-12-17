// plugin_runtime_wire_test.go 验证外部插件实例退出代际校验，以及不构造 *app/*state.App 的纯后端插件装配闭环。
package shell

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"

	panelframe "plume/internal/app/panel/frame"
	"plume/internal/app/shell/pluginops/capabilities"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	stateprefs "plume/internal/app/state/prefs"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	webbrowser "plume/internal/plugin/builtin/web/browser"
	webpreview "plume/internal/plugin/builtin/web/preview"
	pluginhost "plume/internal/plugin/host"
	"plume/internal/plugin/host/capgate"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
	"plume/internal/ui/engines/pluginsurface"
)

func TestShouldClearPluginNativeMountsOnInstanceStopped(t *testing.T) {
	h := newSplitE2EHarness(t)
	pluginRT := pluginruntime.New(h.app.DataDir, nil)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	if err := h.app.initPluginUIManager(pluginRT, h.app.DataDir); err != nil {
		t.Fatalf("initPluginUIManager failed: %v", err)
	}
	t.Cleanup(h.app.pluginUIMgr.Close)

	// 注册一个纯契约原生探针插件，在 gen1 -> gen2 换代后核验旧代际迟到停止不会误清 gen2 已提交挂载。
	const pid = "plume.mount-gen-probe"
	const surfID = "ext:plume.mount-gen-probe:panel"
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              pid,
			DisplayName:     "Mount Gen Probe",
			Version:         "1.0.0",
			API:             pluginapi.V2_2Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
			UISlots:         []pluginapi.UISlotDecl{{ID: "panel", Kind: pluginapi.UISlotPanel, Title: "Panel"}},
		},
		RunStream: func(ctx context.Context, r io.Reader, w io.Writer) error {
			srv := pluginsdk.New(pluginapi.Identity{ID: pid, Version: "1.0.0"})
			_ = srv.OnUIMount(func(_ context.Context, _ pluginapi.UIMountRequest, _ *pluginsdk.Host) error { return nil })
			return srv.RunStream(ctx, r, w)
		},
	}); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin: %v", err)
	}

	// 1. 拉起 gen1 并重启换代到 gen2，随后挂载并提交原生视图到 gen2。
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, genTag1, err := pluginRT.MountUI(ctx, pid, pluginapi.UIMountRequest{SurfaceID: surfID, SlotID: "panel", Kind: pluginapi.UISlotPanel, MountSeq: 1})
	if err != nil {
		t.Fatalf("initial MountUI gen1: %v", err)
	}
	gen1, ok := pluginruntime.ParseInstanceGenTag(pid, genTag1)
	if !ok || gen1 == 0 {
		t.Fatalf("unexpected gen1 tag %q", genTag1)
	}
	if err := pluginRT.Host().RestartPlugin(ctx, pid); err != nil {
		t.Fatalf("RestartPlugin: %v", err)
	}
	seq2, ok := h.app.pluginUIMgr.EnsureNativeViewMounted(pluginui.NativeViewContext{
		PluginID: pid, Generation: "1.0.0", SurfaceID: surfID, SlotID: "panel", Slot: pluginapi.UISlotPanel,
	})
	if !ok || seq2 == 0 {
		t.Fatal("EnsureNativeViewMounted gen2 failed")
	}
	genTag2, gotSeq, isNative, err := h.app.pluginUIMgr.WaitSurfaceIdentity(ctx, pid, surfID)
	if err != nil || !isNative || gotSeq != seq2 {
		t.Fatalf("WaitSurfaceIdentity gen2 failed: tag=%q seq=%d native=%v err=%v", genTag2, gotSeq, isNative, err)
	}
	gen2, ok := pluginruntime.ParseInstanceGenTag(pid, genTag2)
	if !ok || gen2 <= gen1 {
		t.Fatalf("expected gen2 > gen1(%d), got tag=%q", gen1, genTag2)
	}

	// 2. 旧实例 gen1 迟到触发 ClearNativeMounts：无论 activeGen=gen2 还是短暂为 0，都绝不误拆 gen2 原生视图。
	h.app.pluginUIMgr.ClearNativeMounts(pid, gen1, gen2)
	h.app.pluginUIMgr.ClearNativeMounts(pid, gen1, 0)
	if _, curGen, curSeq, _, alive := h.app.pluginUIMgr.ActiveSurfaceIdentity(surfID); !alive || curGen != genTag2 || curSeq != seq2 {
		t.Fatalf("stale gen1 stop harmed live gen2 mount: alive=%v gen=%q seq=%d", alive, curGen, curSeq)
	}

	// 3. 当前活跃代际 gen2 停止时应正常清理，且重复调用幂等。
	h.app.pluginUIMgr.ClearNativeMounts(pid, gen2, 0)
	h.app.pluginUIMgr.ClearNativeMounts(pid, gen2, 0)
	if _, _, _, _, alive := h.app.pluginUIMgr.ActiveSurfaceIdentity(surfID); alive {
		t.Fatal("gen2 stop must clear gen2 native surface mount")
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

	backend := capabilities.NewBackend(capabilities.BackendDeps{
		RT:          rt,
		PluginRT:    pluginRT,
		Store:       store,
		DataDir:     dataDir,
		ProviderReg: provReg,
	})
	unwire, err := capabilities.Bind(capabilities.BindOptions{Backend: backend})
	if err != nil {
		t.Fatalf("capabilities.Bind backend failed: %v", err)
	}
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

	backend := capabilities.NewBackend(capabilities.BackendDeps{
		RT:       rt,
		PluginRT: pluginRT,
		Store:    store,
		DataDir:  dataDir,
	})
	unwire, err := capabilities.Bind(capabilities.BindOptions{Backend: backend})
	if err != nil {
		t.Fatalf("capabilities.Bind backend failed: %v", err)
	}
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

	// 因为 setGateway 会触发后台 PrefsWriter 异步写 preferences.json，
	// 所以须在 setGateway 之前写入并加载旧版 preferences.json，避免后台写盘覆写夹具导致旧种子丢失。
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
	var seedProbe struct {
		DefaultEffort string `json:"defaultEffort"`
	}
	if decErr := json.Unmarshal(loadedPrefs.LegacyPluginSettings()["plume.review"], &seedProbe); decErr != nil || seedProbe.DefaultEffort != "high" {
		t.Fatalf("legacy preferences seed not loaded: err=%v probe=%+v", decErr, seedProbe)
	}
	loadedPrefs.ReduceMotion = "on"
	h.app.Prefs = loadedPrefs
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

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
	if err := h.app.bootstrapBuiltinPlugins(pluginRT, h.app.DataDir); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugins failed: %v", err)
	}
	unregV2, err := h.app.wirePluginRuntimeV2(pluginRT, h.store)
	if err != nil {
		t.Fatalf("wirePluginRuntimeV2 failed: %v", err)
	}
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

	cat := h.app.actions.PluginCatalog(locales.In("zh-Hans"))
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
		if err := h.app.actions.SetPluginEnabled(id, false); err != nil {
			t.Fatalf("disable pure contract plugin %s failed: %v", id, err)
		}
		h.applyUntil("persist disabled state for "+id, func() bool {
			return !h.app.Prefs.PluginEnabled(id, true)
		})
		if err := h.app.actions.SetPluginEnabled(id, true); err != nil {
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
			raw, err := h.app.actions.Handle(ctx, "plume.review", act)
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
	tab, ok := h.activePanelTab()
	if !h.app.panelCtrl.IsPanelOpen() || !ok || tab.Kind != string(state.PanelPreview) || filepath.Clean(h.panelTabTooltip(tab)) != filepath.Clean(intentFile) {
		t.Fatalf("expected preview tab for %q, got open=%v tab=%+v", intentFile, h.app.panelCtrl.IsPanelOpen(), tab)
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
	if err := h.app.bootstrapBuiltinPlugins(pluginRT, h.app.DataDir); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugins failed: %v", err)
	}
	unreg, err := h.app.wirePluginRuntimeV2(pluginRT, h.store)
	if err != nil {
		t.Fatalf("wirePluginRuntimeV2 failed: %v", err)
	}
	t.Cleanup(unreg)

	startupBuiltinIDs := []string{
		"plume.review",
		"plume.sessions",
		"plume.side-chat",
		"plume.spawn-session",
		"plume.subagents",
		"plume.image",
		"plume.session-status-cards",
		"plume.ssh",
		"plume.pull-requests",
		"plume.browser",
		"plume.preview",
	}
	h.applyUntil("全部自启内置插件就绪", func() bool {
		ready := make(map[string]bool, len(startupBuiltinIDs))
		for _, e := range pluginRT.CatalogSnapshot() {
			if e.Phase == "starting" {
				return false
			}
			if e.Phase == "ready" {
				ready[e.ID] = true
			}
		}
		for _, id := range startupBuiltinIDs {
			if !ready[id] {
				return false
			}
		}
		return true
	})

	s1, err := h.store.CreateWithOptions(context.Background(), session.CreateOptions{Title: "指纹测试会话", CWD: t.TempDir()})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = append(h.app.Sessions, s1)
	h.app.CurrentID = s1.ID
	drainHarnessUpdates(h)
	h.settle()
	drainHarnessUpdates(h)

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
	if err := h.app.initPluginUIManager(pluginRT, h.app.DataDir); err != nil {
		t.Fatalf("initPluginUIManager failed: %v", err)
	}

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
	unreg, err := h.app.wirePluginRuntimeV2(pluginRT, h.store)
	if err != nil {
		t.Fatalf("wirePluginRuntimeV2 failed: %v", err)
	}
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
	h := newHarness(t)
	pluginDir := filepath.Join(h.app.DataDir, "local-plugins", "vendor.faulty")
	if err := os.MkdirAll(filepath.Join(pluginDir, "dist"), 0o700); err != nil {
		t.Fatalf("mkdir local plugin dir: %v", err)
	}
	jsBytes := []byte("export default {};\n")
	if err := os.WriteFile(filepath.Join(pluginDir, "dist", "index.mjs"), jsBytes, 0o600); err != nil {
		t.Fatalf("write local plugin entry: %v", err)
	}
	sum := sha256.Sum256(jsBytes)
	rawManifest, err := json.Marshal(pluginapi.Manifest{
		ManifestVersion: pluginapi.ManifestVersion,
		ID:              "vendor.faulty",
		Version:         "1.0.0",
		DisplayName:     "Faulty Worker",
		Description:     "验证隔离受阻外部插件的目录投影字段透传",
		API:             pluginapi.V2_0Range,
		Runtime:         pluginapi.RuntimeNode,
		Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnDemand},
		Artifacts: map[string]pluginapi.Artifact{
			"any": {Path: "dist/index.mjs", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(jsBytes))},
		},
	})
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.json"), rawManifest, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	ctx := context.Background()
	pluginRT := pluginruntime.NewWithConfig(pluginhost.Config{
		DataDir:          h.app.DataDir,
		Launcher:         pluginhost.DenyProcessLauncher{},
		InitialEnabledFn: func(string) bool { return true },
	}, h.app.RT.Dispatch)
	t.Cleanup(func() { _ = pluginRT.Close(ctx) })
	if err := pluginRT.RefreshAndSync(ctx); err != nil {
		t.Fatalf("RefreshAndSync failed: %v", err)
	}
	h.app.pluginRT.Store(pluginRT)

	cat := h.app.actions.PluginCatalog(locales.In("zh-Hans"))
	var ov *stateplugins.PluginOverview
	for i := range cat {
		if cat[i].ID == "vendor.faulty" {
			ov = &cat[i]
			break
		}
	}
	if ov == nil {
		t.Fatalf("PluginCatalog 缺少 vendor.faulty，实际=%+v", cat)
	}
	if !ov.DesiredEnabled || ov.Phase != "faulted" || ov.Status != stateplugins.StatusUnavailable || strings.TrimSpace(ov.Reason) == "" {
		t.Fatalf("PluginCatalog 必须透传 DesiredEnabled、Phase、Status 与 Reason，got=%+v", *ov)
	}
	if ov.Source != stateplugins.SourceExternal || ov.Origin == "builtin" {
		t.Fatalf("外部插件来源映射错误：got=%+v", *ov)
	}
}

func TestBootstrapBuiltinPluginsAndValidateBindings(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.ReduceMotion = "on"
	// 即使用户在偏好中停用了某个内置插件，启动期 ValidateBuiltinViewBindings 仍应按全部内置清单通过校验。
	pluginRT := pluginruntime.NewWithOptions(h.app.DataDir, h.app.RT.Dispatch, func(id string) bool {
		return id != "plume.usage"
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	h.app.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	pluginRT.Attach(h.app.PluginSurfaces.SetSurfaces)

	if err := h.app.bootstrapBuiltinPlugins(pluginRT, h.app.DataDir); err != nil {
		t.Fatalf("bootstrapBuiltinPlugins 应对全量 26 入口与 14 内置清单校验通过，实际错误: %v", err)
	}

	// 反例：注册冗余未知键时，validateBuiltinViewBindings 必须显式报错。
	if err := h.app.pluginUIMgr.RegisterNativeView(pluginui.NativeViewKey{
		PluginID: "plume.unknown-extra",
		Slot:     pluginapi.UISlotPanel,
		SlotID:   "orphan",
	}, func(pluginsurface.View) {}); err != nil {
		t.Fatalf("注册冗余键失败: %v", err)
	}
	if err := validateBuiltinViewBindings(h.app.pluginUIMgr, pluginRT, nil); err == nil {
		t.Fatal("存在冗余未声明内置键时 validateBuiltinViewBindings 必须显式返回错误")
	}
}

func TestWebHostNativeEventDirectedDeliveryI32(t *testing.T) {
	h := newHarness(t)
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)
	h.app.pluginUIMgr = mgr
	h.app.web.BindPluginUIManager(mgr)

	var (
		mu       sync.Mutex
		panelEvs []string
		setEvs   []string
		prvEvs   []string
	)
	if err := mgr.RegisterNativeView(pluginui.NativeViewKey{
		PluginID: webbrowser.PluginID, Slot: pluginapi.UISlotPanel, SlotID: webbrowser.PanelSlotID,
	}, func(v pluginsurface.View) {
		v.Subscribe(func(topic string, _ json.RawMessage) {
			mu.Lock()
			panelEvs = append(panelEvs, topic)
			mu.Unlock()
		})
	}); err != nil {
		t.Fatalf("register browser panel: %v", err)
	}
	if err := mgr.RegisterNativeView(pluginui.NativeViewKey{
		PluginID: webbrowser.PluginID, Slot: pluginapi.UISlotNativeSettings, SlotID: webbrowser.SettingsSlotID,
	}, func(v pluginsurface.View) {
		v.Subscribe(func(topic string, _ json.RawMessage) {
			mu.Lock()
			setEvs = append(setEvs, topic)
			mu.Unlock()
		})
	}); err != nil {
		t.Fatalf("register browser settings: %v", err)
	}
	if err := mgr.RegisterNativeView(pluginui.NativeViewKey{
		PluginID: webpreview.PluginID, Slot: pluginapi.UISlotPanel, SlotID: webpreview.PanelSlotID,
	}, func(v pluginsurface.View) {
		v.Subscribe(func(topic string, _ json.RawMessage) {
			mu.Lock()
			prvEvs = append(prvEvs, topic)
			mu.Unlock()
		})
	}); err != nil {
		t.Fatalf("register preview panel: %v", err)
	}

	// 1. 未挂载前投递事件不得缓存。
	h.app.web.DispatchWebHostNativeEvent(webbrowser.PluginID, "sess-a", webbrowser.PanelSlotID, "web_surface.updated", map[string]any{"refresh": true})

	// 2. 通过 ExternalUIAdapter 在真实无头渲染帧中挂载 3 个表面（browser-panel@sess-a / browser-settings / preview-panel@sess-b）。
	ext := pluginui.NewExternalUIAdapter(pluginui.ExternalUIAdapterConfig{
		Manager: mgr,
		CatalogFn: func() []pluginui.ExternalSlotEntry {
			return []pluginui.ExternalSlotEntry{
				{PluginID: webbrowser.PluginID, Origin: "builtin", DisplayName: "Browser", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: webbrowser.PanelSlotID}},
				{PluginID: webbrowser.PluginID, Origin: "builtin", DisplayName: "Browser", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotNativeSettings, ID: webbrowser.SettingsSlotID}},
				{PluginID: webpreview.PluginID, Origin: "builtin", DisplayName: "Preview", Generation: "g1", Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: webpreview.PanelSlotID}},
			}
		},
	})
	panelKind := "ext:" + webbrowser.PluginID + ":" + webbrowser.PanelSlotID
	prvKind := "ext:" + webpreview.PluginID + ":" + webpreview.PanelSlotID
	render := func() {
		ext.BuildPanelBody(locales.Messages{}, stateplugins.PanelBodyReq{Kind: panelKind, SessionID: "sess-a", Shown: true, PanelW: 600, PanelH: 400})
		ext.BuildPluginSettingsBody(webbrowser.PluginID)
		ext.BuildPanelBody(locales.Messages{}, stateplugins.PanelBodyReq{Kind: prvKind, SessionID: "sess-b", Shown: true, PanelW: 600, PanelH: 400})
	}
	tt := ui.NewTester(render, 800, 600)
	defer tt.Close()
	tt.Frame()

	// 验证未挂载前投递的事件未被缓存。
	mu.Lock()
	cachedBefore := len(panelEvs) + len(setEvs) + len(prvEvs)
	mu.Unlock()
	if cachedBefore != 0 {
		t.Fatalf("未挂载前投递的宿主事件绝不可缓存，实际收到=%d", cachedBefore)
	}
	if got := len(mgr.ActiveNativeSurfaces(webbrowser.PluginID)); got != 2 {
		t.Fatalf("预期 plume.browser 活跃原生表面数为 2，实际=%d", got)
	}
	if mgr.DispatchHostNativeViewEvent("ext:plume.browser:unmounted", webbrowser.PanelSlotID, "web_surface.updated", json.RawMessage(`{}`)) {
		t.Fatal("未挂载表面 DispatchHostNativeViewEvent 必须返回 false 且不缓存")
	}

	// 3. 定向投递：跨会话 sess-other 过滤不送达；匹配 sess-a + browser-panel 仅送达 browser-panel，不误投 settings/preview。
	h.app.web.DispatchWebHostNativeEvent(webbrowser.PluginID, "sess-other", webbrowser.PanelSlotID, "web_surface.updated", map[string]any{"refresh": true})
	h.app.web.DispatchWebHostNativeEvent(webbrowser.PluginID, "sess-a", webbrowser.PanelSlotID, "web_surface.updated", map[string]any{"refresh": true})
	h.app.web.DispatchWebHostNativeEvent(webbrowser.PluginID, "sess-a", webbrowser.PanelSlotID, "web_surface.popup_closed", map[string]any{"sessionId": "sess-a", "wallCleared": true, "refresh": true})
	tt.Frame()

	mu.Lock()
	defer mu.Unlock()
	if len(panelEvs) != 2 || panelEvs[0] != "web_surface.updated" || panelEvs[1] != "web_surface.popup_closed" {
		t.Fatalf("目标表面 browser-panel@sess-a 应精准收到 updated 与 popup_closed，实际=%v", panelEvs)
	}
	if len(setEvs) != 0 || len(prvEvs) != 0 {
		t.Fatalf("非目标槽位/插件严禁收到误投事件，set=%v prv=%v", setEvs, prvEvs)
	}
}

func TestApplyWebSurfaceActionEffects(t *testing.T) {
	h := newHarness(t)
	s1 := seedTestSession(t, h, "Web 副作用目标会话", nil)
	h.app.sessions.OpenSession(s1.ID)
	h.settle()

	var openedURL string
	h.app.OpenExternalURL = func(raw string) error {
		openedURL = raw
		return nil
	}

	// 1. DraftText 回填 + OpenURL 受控外链打开 + open_settings 跳转浏览器设置。
	h.app.web.ApplyWebSurfaceActionEffects(s1.ID, "browser", "open_settings", pluginapi.WebSurfaceActionResponse{
		OK:        true,
		DraftText: "来自浏览器的选区摘要",
		OpenURL:   "https://example.com/docs",
	})
	if !strings.Contains(h.app.Composer.Input, "来自浏览器的选区摘要") {
		t.Fatalf("ApplyWebSurfaceActionEffects 应回填草稿文本，实际=%q", h.app.Composer.Input)
	}
	if openedURL != "https://example.com/docs" {
		t.Fatalf("ApplyWebSurfaceActionEffects 应打开受控外链，实际=%q", openedURL)
	}
	if !h.app.Settings.SettingsOpen || h.app.Settings.SettingsSection != state.SecBrowser {
		t.Fatalf("open_settings 应打开 SecBrowser 设置页，实际 open=%v section=%v", h.app.Settings.SettingsOpen, h.app.Settings.SettingsSection)
	}

	// 2. 非 browser 模式（如 preview）触发 open_settings 必须显式回退至 SecPlugins，不得落入无效设置章节。
	h.app.CloseSettings()
	h.app.web.ApplyWebSurfaceActionEffects(s1.ID, "preview", "open_settings", pluginapi.WebSurfaceActionResponse{OK: true})
	if !h.app.Settings.SettingsOpen || h.app.Settings.SettingsSection != state.SecPlugins {
		t.Fatalf("preview open_settings 必须回退至 SecPlugins，实际 open=%v section=%v", h.app.Settings.SettingsOpen, h.app.Settings.SettingsSection)
	}
}

func TestSideChatHostActionOpenPanelFocusOrNewTab(t *testing.T) {
	h := newHarness(t)
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)
	h.app.pluginUIMgr = mgr
	h.app.web.BindPluginUIManager(mgr)
	h.app.extUI = pluginui.NewExternalUIAdapter(pluginui.ExternalUIAdapterConfig{
		Manager: mgr,
		CatalogFn: func() []pluginui.ExternalSlotEntry {
			return []pluginui.ExternalSlotEntry{{
				PluginID:    "plume.side-chat",
				Origin:      "builtin",
				DisplayName: "Side Chat",
				Generation:  "g1",
				Slot: pluginapi.UISlotDecl{
					Kind:          pluginapi.UISlotPanel,
					ID:            "side-chat",
					Title:         "Side Chat",
					MultiInstance: true,
				},
			}}
		},
	})
	s1 := seedTestSession(t, h, "侧聊多实例主会话", nil)
	h.app.sessions.OpenSession(s1.ID)
	h.settle()

	res1 := map[string]any{}
	if !h.app.collab.HandleSideChatOpenPanelAction("plume.side-chat", "side-chat", map[string]any{
		"parentSessionId": s1.ID,
		"sessionId":       "side-child-1",
		"tabId":           "sc-tab-1",
	}, res1) {
		t.Fatal("首次打开 plume.side-chat 应成功创建顶层多实例标签")
	}
	tab1, _ := res1["tabId"].(int)
	surf1, _ := res1["surfaceId"].(string)
	if tab1 <= 0 || !strings.HasPrefix(surf1, stateprefs.CanonicalPanelKindSideChat+":") {
		t.Fatalf("首次返回 tabId/surfaceId 异常: %+v", res1)
	}

	// 相同 sessionId 再次触发 HostActionOpenPanel：聚焦已有顶层标签，不重复新建。
	res1Again := map[string]any{}
	if !h.app.collab.HandleSideChatOpenPanelAction("plume.side-chat", "side-chat", map[string]any{
		"parentSessionId": s1.ID,
		"sessionId":       "side-child-1",
	}, res1Again) {
		t.Fatal("重复打开同一侧聊 sessionId 应成功聚焦已有标签")
	}
	if gotTab, _ := res1Again["tabId"].(int); gotTab != tab1 {
		t.Fatalf("同一 sessionId 必须聚焦已有标签 %d，实际=%d", tab1, gotTab)
	}
	if tabs := h.app.panelCtrl.MainTabIDsByKind(state.PanelTabKind(stateprefs.CanonicalPanelKindSideChat)); len(tabs) != 1 {
		t.Fatalf("重复聚焦不得新增标签，实际标签数=%d (%v)", len(tabs), tabs)
	}

	// 新 sessionId 触发 HostActionOpenPanel：新开第二个顶层多实例标签。
	res2 := map[string]any{}
	if !h.app.collab.HandleSideChatOpenPanelAction("plume.side-chat", "side-chat", map[string]any{
		"parentSessionId": s1.ID,
		"sessionId":       "side-child-2",
	}, res2) {
		t.Fatal("新侧聊 sessionId 应新开顶层多实例标签")
	}
	tab2, _ := res2["tabId"].(int)
	if tab2 <= 0 || tab2 == tab1 {
		t.Fatalf("新侧聊 sessionId 应获得独立 tabId，tab1=%d tab2=%d", tab1, tab2)
	}
	if tabs := h.app.panelCtrl.MainTabIDsByKind(state.PanelTabKind(stateprefs.CanonicalPanelKindSideChat)); len(tabs) != 2 {
		t.Fatalf("预期存在 2 个顶层侧聊多实例标签，实际=%v", tabs)
	}

	// 通过 surfaceId 再次切回第一个顶层标签。
	resFocus1 := map[string]any{}
	if !h.app.collab.HandleSideChatOpenPanelAction("plume.side-chat", "side-chat", map[string]any{
		"parentSessionId": s1.ID,
		"surfaceId":       surf1,
	}, resFocus1) {
		t.Fatal("按 surfaceId 切回已有侧聊标签失败")
	}
	if act, ok := h.app.panelCtrl.ActiveTab(); !ok || act.ID != tab1 {
		t.Fatalf("按 surfaceId 聚焦后激活标签应为 %d，实际=%+v (ok=%v)", tab1, act, ok)
	}

	// 跨插件伪造 plume.side-chat 目标必须被拒绝。
	if h.app.collab.HandleSideChatOpenPanelAction("ext.evil", stateprefs.CanonicalPanelKindSideChat, map[string]any{
		"parentSessionId": s1.ID,
		"sessionId":       "side-child-1",
	}, map[string]any{}) {
		t.Fatal("非 plume.side-chat 插件不得经 handleSideChatOpenPanelAction 劫持侧聊面板")
	}

	// 当 sessionId 与 parentSessionId 相同时，不得误将父会话 ID 当作 sideSessionId 写入键与返回值。
	resParentOnly := map[string]any{}
	if !h.app.collab.HandleSideChatOpenPanelAction("plume.side-chat", "side-chat", map[string]any{
		"parentSessionId": s1.ID,
		"sessionId":       s1.ID,
		"tabId":           "sc-tab-parent-guard",
	}, resParentOnly) {
		t.Fatal("携带 parentSessionId 与逻辑 tabId 打开侧聊应成功")
	}
	if gotSide, exists := resParentOnly["sessionId"]; exists {
		t.Fatalf("sessionId 与 parentSessionId 相同时不得误回传为 sideSessionId，got=%v", gotSide)
	}
}

func TestCrossPluginPageAndPanelHijackRejected(t *testing.T) {
	h := newHarness(t)
	mgr := pluginui.NewManager(pluginui.ManagerConfig{})
	t.Cleanup(mgr.Close)
	h.app.pluginUIMgr = mgr
	h.app.web.BindPluginUIManager(mgr)
	h.app.extUI = pluginui.NewExternalUIAdapter(pluginui.ExternalUIAdapterConfig{
		Manager: mgr,
		CatalogFn: func() []pluginui.ExternalSlotEntry {
			return []pluginui.ExternalSlotEntry{
				{
					PluginID: "plume.scheduled", Origin: "builtin", DisplayName: "Scheduled", Generation: "g1",
					Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "scheduled", Title: "Scheduled"},
				},
				{
					PluginID: webbrowser.PluginID, Origin: "builtin", DisplayName: "Browser", Generation: "g1",
					Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: webbrowser.PanelSlotID, Title: "Browser"},
				},
				{
					PluginID: "ext.evil", Origin: "external", DisplayName: "Evil", Generation: "g1",
					Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "evil-panel", Title: "Evil Panel"},
				},
			}
		},
	})

	// 1. Commands.ApplyExternalCommandOpenPage：空 pluginID、非 open_page 动作与跨插件 ext:<other>:<slot> 全部拒绝。
	cmds := h.app.actions.Commands()
	cmds.ApplyExternalCommandOpenPage("", json.RawMessage(`{"action":"open_page","pageId":"ext:plume.scheduled:scheduled"}`))
	cmds.ApplyExternalCommandOpenPage("plume.scheduled", json.RawMessage(`{"action":"noop","pageId":"scheduled"}`))
	cmds.ApplyExternalCommandOpenPage("plume.scheduled", json.RawMessage(`{"pageId":"scheduled"}`))
	cmds.ApplyExternalCommandOpenPage("ext.evil", json.RawMessage(`{"action":"open_page","pageId":"ext:plume.scheduled:scheduled"}`))
	if got := h.app.MainWindow().ActivePluginRailPage; got != "" {
		t.Fatalf("越权或缺失 action=open_page 的命令不得打开独立页，实际=%q", got)
	}
	cmds.ApplyExternalCommandOpenPage("plume.scheduled", json.RawMessage(`{"action":"open_page","pageId":"scheduled"}`))
	if got := h.app.MainWindow().ActivePluginRailPage; got != "ext:plume.scheduled:scheduled" {
		t.Fatalf("本插件合法 action=open_page 应打开自有独立页，实际=%q", got)
	}
	h.app.LeavePluginRailPage()

	// 2. OpenHostRailPageIfRegistered 与 HostActionOpenPanel：跨插件 ext:<other>:<slot> 与未注册页（即使伪造 slotKind=page）全部拒绝。
	if h.app.actions.OpenHostRailPageIfRegistered("ext.evil", "ext:plume.scheduled:scheduled") {
		t.Fatal("跨插件 OpenHostRailPageIfRegistered 必须拒绝跳转其他插件独立页")
	}
	if h.app.actions.OpenHostRailPageIfRegistered("ext.evil", "ghost-page") {
		t.Fatal("未注册独立页必须拒绝")
	}
	if !h.app.actions.OpenHostRailPageIfRegistered("plume.scheduled", "scheduled") {
		t.Fatal("本插件已注册独立页应放行")
	}
	h.app.LeavePluginRailPage()

	runHostOpenWithPayload := func(pluginID, target string, payload map[string]any) error {
		ch := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_, err := h.app.actions.Handle(ctx, pluginID, uischema.HostAction{
				Kind: uischema.HostActionOpenPanel, Target: target, Payload: payload, GestureToken: "g-hijack",
			})
			ch <- err
		}()
		var err error
		h.applyUntil("执行 HostActionOpenPanel", func() bool {
			select {
			case err = <-ch:
				return true
			default:
				return false
			}
		})
		return err
	}
	if err := runHostOpenWithPayload("ext.evil", "ext:plume.scheduled:scheduled", map[string]any{"slotKind": "page"}); err == nil {
		t.Fatal("跨插件 HostActionOpenPanel(slotKind=page) 必须拒绝跳转其他插件独立页")
	}
	if err := runHostOpenWithPayload("ext.evil", "ghost-page", map[string]any{"slotKind": "page"}); err == nil {
		t.Fatal("未注册独立页即使携带 slotKind=page 也必须拒绝")
	}
	if err := runHostOpenWithPayload("plume.scheduled", "scheduled", map[string]any{}); err != nil {
		t.Fatalf("本插件已注册独立页经 HostActionOpenPanel 应放行，err=%v", err)
	}
	h.app.LeavePluginRailPage()

	// 3. ResolvePanelKind：拒绝跨插件 ext:<other>:<slot>、核心面板名与未注册字符串，仅放行本插件注册槽位。
	for _, bad := range []string{
		"ext:" + webbrowser.PluginID + ":" + webbrowser.PanelSlotID,
		"terminal", "files", "git", "tasks", "trace", "unregistered",
	} {
		if got := h.app.actions.ResolvePanelKind("ext.evil", bad); got != "" {
			t.Fatalf("ResolvePanelKind(ext.evil, %q) 必须拒绝返回空，实际=%q", bad, got)
		}
	}
	if got := h.app.actions.ResolvePanelKind("ext.evil", "evil-panel"); got != "ext:ext.evil:evil-panel" {
		t.Fatalf("本插件裸槽位名应解析成功，实际=%q", got)
	}
	if got := h.app.actions.ResolvePanelKind("ext.evil", "ext:ext.evil:evil-panel"); got != "ext:ext.evil:evil-panel" {
		t.Fatalf("本插件完整 ext 键应解析成功，实际=%q", got)
	}

	// 4. HostActionOpenPanel 与 ClosePanel 跨插件隔离验证。
	browserKind := state.PanelTabKind("ext:" + webbrowser.PluginID + ":" + webbrowser.PanelSlotID)
	panelframe.LaunchPanelKind(&h.app.App, &h.app.panels.frame, browserKind)
	if len(h.app.panelCtrl.MainTabIDsByKind(browserKind)) != 1 {
		t.Fatal("应先打开浏览器面板用于关闭隔离测试")
	}
	h.app.actions.ClosePanel("ext.evil", string(browserKind), nil)
	h.app.actions.ClosePanel("ext.evil", "", nil)
	if len(h.app.panelCtrl.MainTabIDsByKind(browserKind)) != 1 {
		t.Fatal("其他插件不得经 ClosePanel 关闭浏览器面板标签")
	}

	if err := runHostOpenWithPayload("ext.evil", string(browserKind), nil); err == nil {
		t.Fatal("HostActionOpenPanel 跨插件打开浏览器面板必须返回错误")
	}
	if err := runHostOpenWithPayload("ext.evil", "terminal", nil); err == nil {
		t.Fatal("HostActionOpenPanel 越权打开核心 terminal 面板必须返回错误")
	}
}

func TestRailMeterPublishNotifiesDomainPluginsAndUpdatesMeters(t *testing.T) {
	h := newHarness(t)
	pluginRT := pluginruntime.New(h.app.DataDir, h.app.RT.Dispatch)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	h.app.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	if err := h.app.initPluginUIManager(pluginRT, h.app.DataDir); err != nil {
		t.Fatalf("initPluginUIManager failed: %v", err)
	}

	hostCh := make(chan *pluginsdk.Host, 1)
	if err := pluginRT.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest: pluginapi.Manifest{
			ManifestVersion: pluginapi.ManifestVersion,
			ID:              "plume.rail-meter-probe",
			Version:         "1.0.0",
			DisplayName:     "Rail Meter Probe",
			API:             pluginapi.V2_2Range,
			Runtime:         pluginapi.RuntimeNativeBin,
			Activation:      pluginapi.ActivationSpec{Mode: pluginapi.ActivationOnStartup},
			Capabilities:    []pluginapi.CapabilityGrant{{Name: pluginapi.CapUIPublish}},
			UISlots: []pluginapi.UISlotDecl{{
				Kind:  pluginapi.UISlotRailMeter,
				ID:    "probe-quota",
				Title: "Probe Quota",
				Icon:  "openai",
				Order: 10,
			}},
		},
		RunStream: func(ctx context.Context, r io.Reader, w io.Writer) error {
			srv := pluginsdk.New(pluginapi.Identity{ID: "plume.rail-meter-probe", Version: "1.0.0"})
			_ = srv.OnUIMount(func(_ context.Context, _ pluginapi.UIMountRequest, host *pluginsdk.Host) error {
				select {
				case hostCh <- host:
				default:
				}
				return nil
			})
			return srv.RunStream(ctx, r, w)
		},
	}); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugin failed: %v", err)
	}
	unreg, err := h.app.wirePluginRuntimeV2(pluginRT, h.store)
	if err != nil {
		t.Fatalf("wirePluginRuntimeV2 failed: %v", err)
	}
	t.Cleanup(unreg)

	h.applyUntil("rail_meter 探针插件就绪", func() bool {
		for _, e := range pluginRT.CatalogSnapshot() {
			if e.ID == "plume.rail-meter-probe" && e.Phase == "ready" {
				return true
			}
		}
		return false
	})

	// 触发按需挂载 rail_meter 并拿到插件宿主句柄。
	_ = h.app.extUI.RailMeters()
	var plugHost *pluginsdk.Host
	h.applyUntil("等待 rail_meter ui.mount", func() bool {
		select {
		case plugHost = <-hostCh:
			return plugHost != nil
		default:
			return false
		}
	})

	publishQuota := func(rev uint64, remain float64) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err := plugHost.PublishDocument(ctx, rev, uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotRailMeter,
			ID:            "probe-quota",
			Title:         "Probe Quota",
			Icon:          "openai",
			Nodes:         []uischema.Node{{Kind: uischema.NodeProgress, Label: "5h", Value: remain, Max: 100}},
		})
		if err != nil {
			t.Fatalf("PublishDocument rev=%d failed: %v", rev, err)
		}
	}

	// 1. 首次发布 82%：应仅推进 DomainPlugins（不扰动 DomainSidebar / DomainPanel）并更新 RailMeters。
	pluginsBefore := h.app.Signals.Signal(kit.DomainPlugins).Peek()
	sidebarBefore := h.app.Signals.Signal(kit.DomainSidebar).Peek()
	panelBefore := h.app.Signals.Signal(kit.DomainPanel).Peek()
	publishQuota(1, 82)
	h.applyUntil("首次发布 rail_meter 应推进 DomainPlugins 并更新快照", func() bool {
		items := h.app.extUI.RailMeters()
		return h.app.Signals.Signal(kit.DomainPlugins).Peek() > pluginsBefore &&
			len(items) == 1 && len(items[0].Rings) == 1 && items[0].Rings[0].RemainingPercent == 82
	})
	if h.app.Signals.Signal(kit.DomainSidebar).Peek() != sidebarBefore || h.app.Signals.Signal(kit.DomainPanel).Peek() != panelBefore {
		t.Fatal("仅 rail_meter 更新不得误触发 DomainSidebar 或 DomainPanel")
	}

	// 2. 再次更新到 47%：DomainPlugins 必须再次推进，RailMeters 立即反映最新剩余额度。
	pluginsBefore2 := h.app.Signals.Signal(kit.DomainPlugins).Peek()
	publishQuota(2, 47)
	h.applyUntil("更新 rail_meter 应再次推进 DomainPlugins 并刷新剩余额度", func() bool {
		items := h.app.extUI.RailMeters()
		return h.app.Signals.Signal(kit.DomainPlugins).Peek() > pluginsBefore2 &&
			len(items) == 1 && len(items[0].Rings) == 1 && items[0].Rings[0].RemainingPercent == 47
	})
}

func TestPluginSessionWriteSyncsDesktop(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	runtime := pluginruntime.New(h.app.DataDir, nil)
	t.Cleanup(func() { _ = runtime.Close(ctx) })
	unwire, err := h.app.wirePluginRuntimeV2(runtime, h.store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unwire)
	gate := capgate.NewGate(runtime.CapRouter(), capgate.QuotaConfig{})
	caller := capgate.CallerIdentity{PluginID: "com.example.sessions", Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapSessionsWrite}}}
	invoke := func(action string, in map[string]any) json.RawMessage {
		t.Helper()
		payload, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := gate.Invoke(ctx, capgate.Request{Caller: caller, Capability: pluginapi.CapSessionsWrite, Action: action, Payload: payload})
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		return raw
	}
	raw := invoke("create", map[string]any{"title": "初始标题"})
	var created struct{ Session session.Summary }
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	id := created.Session.ID
	h.applyUntil("插件创建会话", func() bool { _, ok := h.app.FindSession(id); return ok })
	invoke("setTitle", map[string]any{"sessionId": id, "title": "插件改名"})
	h.applyUntil("插件更新标题", func() bool { row, _ := h.app.FindSession(id); return row.Title == "插件改名" })
	h.app.sessions.OpenSession(id)
	h.applyUntil("会话加载", func() bool { return h.app.CurrentID == id && !h.app.CurrentView().Loading })
	invoke("archive", map[string]any{"sessionId": id})
	h.applyUntil("插件归档后切回新对话", func() bool { row, ok := h.app.FindSession(id); return ok && row.Archived && h.app.CurrentID == "" })
	invoke("archive", map[string]any{"sessionId": id, "archived": false})
	h.applyUntil("插件取消归档", func() bool { row, ok := h.app.FindSession(id); return ok && !row.Archived })
	child, err := h.store.CreateWithOptions(ctx, session.CreateOptions{ParentID: id, Owner: "subagents"})
	if err != nil {
		t.Fatal(err)
	}
	childView, _ := h.app.EnsureSessionView(child.ID)
	h.app.SaveSessionDraft(child.ID, state.SessionDraft{Text: "draft"})
	invoke("delete", map[string]any{"sessionId": id, "tree": true})
	h.applyUntil("插件树删除清理父子会话", func() bool {
		_, found := h.app.FindSession(id)
		return !found && childView.Disposed && h.app.Views[child.ID] == nil
	})
	if h.app.SavedSessionDraft(child.ID).Text != "" {
		t.Fatal("已删除子会话的草稿仍然保留")
	}
}
