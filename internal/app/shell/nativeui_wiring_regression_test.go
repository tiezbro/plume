// nativeui_wiring_regression_test.go 验证 L4-15：主壳 Bus 下的 SaveNativeUIState 串行单调落盘与 SendNativeUIMessage 拒绝提示。
package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"plume/internal/app/state"
	"plume/internal/app/state/prefs"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/ui/engines/nativeui"
)

// TestNativeUIBusSaveSerialAndSendRejectToast 验证经 state.Bus 调用 SaveNativeUIState 与 SendNativeUIMessage 的端到端契约。
func TestNativeUIBusSaveSerialAndSendRejectToast(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	sum, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 25; i++ {
		h.app.chat.markdown.SaveNativeUIState(sum.ID, "seq:2:idx:0", json.RawMessage(fmt.Sprintf(`{"values":{"n":%d}}`, i)))
	}
	h.app.RT.FlushDB()

	loaded, err := h.store.LoadNativeUIStates(ctx, sum.ID)
	if err != nil {
		t.Fatalf("LoadNativeUIStates: %v", err)
	}
	if got := string(loaded["seq:2:idx:0"]); got != `{"values":{"n":25}}` {
		t.Fatalf("经 SaveNativeUIState 串行写入最终值不符：got=%s", got)
	}

	h.app.Views[sum.ID] = &state.SessionView{Id: sum.ID, Loading: true}
	h.app.PendingToasts = nil
	if ok := h.app.chat.markdown.SendNativeUIMessage(sum.ID, "seq:2:idx:0", "提交", "提交"); ok {
		t.Fatal("加载中发送原生界面消息应返回 false")
	}
	if len(h.app.PendingToasts) == 0 {
		t.Fatal("原生界面发送被拒时应提示用户")
	}
}

// TestNativeUIBuiltinLifecycleDiagnosticsMigrationAndDeleteCleanup 验证 NativeUI 内聚入 core/agent 后的完整宿主链路：
// 1) ui_help 仅对顶层会话且 NativeUIEnabled=true 暴露；
// 2) wire_desktop_chat.RecordNativeUIDiagnostic 直写单一诊断 Owner 并在 BeforeModel 注入；
// 3) 会话删除同步清理内存块状态、diags.Clear(sid) 与 SQLite ClearNativeUIStates(ctx, sid)；
// 4) newApp 一次性迁移历史 plugins["plume.native-ui"].enabled 意图至 Prefs 与 RuntimeConfig 快照。
func TestNativeUIBuiltinLifecycleDiagnosticsMigrationAndDeleteCleanup(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	topSum, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	subSum, err := h.store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: topSum.ID,
		Owner:    "plume.subagents",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. ui_help 已注册于核心 agent.Registry，且仅顶层主会话可见。
	agentReg := h.app.RT.Agent.Registry()
	if _, ok := agentReg.Lookup(agent.NativeUIHelpToolName); !ok {
		t.Fatalf("期望核心 agent.Registry 已注册 %q 工具", agent.NativeUIHelpToolName)
	}
	filter := agent.NativeUISessionToolFilter(
		func() bool { return h.app.RT.Config().NativeUIEnabled() },
		h.app.IsTopLevelSession,
	)
	if _, ok := agentReg.LookupFor(topSum.ID, agent.NativeUIHelpToolName, filter); !ok {
		t.Fatal("顶层会话在默认启用时应可见 ui_help")
	}
	if _, ok := agentReg.LookupFor(subSum.ID, agent.NativeUIHelpToolName, filter); ok {
		t.Fatal("子会话必须隐藏 ui_help")
	}

	// 2. wire_desktop_chat.RecordNativeUIDiagnostic 写入唯一诊断存储 Owner，并经核心钩子在 BeforeModel 注入副本。
	h.app.chat.markdown.RecordNativeUIDiagnostic(topSum.ID, "seq:2:idx:0", "invalid tag <Bad>")
	if got := h.app.RT.Data.NativeUIDiags.PeekCount(topSum.ID); got != 1 {
		t.Fatalf("诊断应进入单一 Owner NativeUIDiags，got=%d", got)
	}
	var nativeHook agent.Hook
	for _, hk := range agentReg.Hooks() {
		if hk.Name == "native-ui" {
			nativeHook = hk
			break
		}
	}
	if nativeHook.BeforeModel == nil {
		t.Fatal("期望核心 agent.Registry 已挂载 native-ui 钩子")
	}
	orig := []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "重试"}}}}
	injected := nativeHook.BeforeModel(agent.WithSessionID(ctx, topSum.ID), orig)
	if len(injected) != 1 || len(injected[0].Content) != 2 || !strings.Contains(injected[0].Content[1].Text, "invalid tag <Bad>") {
		t.Fatalf("BeforeModel 应注入原生界面诊断块，got=%+v", injected)
	}
	if len(orig[0].Content) != 1 {
		t.Fatal("BeforeModel 绝不能原地修改原始 history")
	}

	// 3. 写入内存 NativeUI 块状态、诊断缓存与 SQLite 状态后删除会话，核验三层同步清理。
	h.app.chat.markdown.RecordNativeUIDiagnostic(topSum.ID, "seq:4:idx:0", "too many nodes")
	if got := h.app.RT.Data.NativeUIDiags.PeekCount(topSum.ID); got != 1 {
		t.Fatalf("删除前诊断数应为 1，got=%d", got)
	}
	if err := h.store.SaveNativeUIState(ctx, topSum.ID, "seq:4:idx:0", json.RawMessage(`{"values":{"k":"v"}}`)); err != nil {
		t.Fatalf("SaveNativeUIState: %v", err)
	}
	sv := &state.SessionView{
		Id: topSum.ID,
		NativeUI: state.SessionNativeUIStates{
			Raw:    map[string]json.RawMessage{"seq:4:idx:0": json.RawMessage(`{"values":{"k":"v"}}`)},
			Live:   map[string]*nativeui.BlockState{"seq:4:idx:0": nativeui.NewBlockState()},
			Loaded: true,
		},
	}
	h.app.Views[topSum.ID] = sv
	if err := h.store.Delete(ctx, topSum.ID); err != nil {
		t.Fatalf("store.Delete: %v", err)
	}
	h.app.sessions.CleanupDeletedSessions([]string{topSum.ID}, nil)
	if len(sv.NativeUI.Raw) != 0 || len(sv.NativeUI.Live) != 0 || sv.NativeUI.Loaded {
		t.Fatalf("会话删除后内存 NativeUI 状态应被清空，got=%+v", sv.NativeUI)
	}
	if got := h.app.RT.Data.NativeUIDiags.PeekCount(topSum.ID); got != 0 {
		t.Fatalf("会话删除后 NativeUIDiags 应被清空，got=%d", got)
	}
	loadedAfter, err := h.store.LoadNativeUIStates(ctx, topSum.ID)
	if err != nil {
		t.Fatalf("LoadNativeUIStates after delete: %v", err)
	}
	if len(loadedAfter) != 0 {
		t.Fatalf("会话删除后 SQLite native_ui_states 应被清空，got=%+v", loadedAfter)
	}

	// 4. 关闭偏好开关后同步 RuntimeConfig 快照、隐藏 ui_help 且忽略新诊断。
	h.app.Prefs.SetNativeUIEnabled(false)
	h.app.ClearAllNativeUIDiagnostics()
	h.app.SyncRuntimeConfig()
	if h.app.RT.Config().NativeUIEnabled() {
		t.Fatal("SyncRuntimeConfig 后 RuntimeConfig.NativeUIEnabled() 应为 false")
	}
	if _, ok := agentReg.LookupFor(topSum.ID, agent.NativeUIHelpToolName, filter); ok {
		t.Fatal("关闭 NativeUIEnabled 后顶层会话也应隐藏 ui_help")
	}
	h.app.chat.markdown.RecordNativeUIDiagnostic(topSum.ID, "seq:9:idx:0", "ignored")
	if got := h.app.RT.Data.NativeUIDiags.PeekCount(topSum.ID); got != 0 {
		t.Fatalf("关闭开关后不应继续记录诊断，got=%d", got)
	}

	// 5. 历史 plugins["plume.native-ui"].enabled=false 经 newApp 一次性迁移至 Prefs 与 RuntimeConfig。
	legacyPref := state.DefaultPreferences()
	legacyPref.SetPluginEnabled(prefs.NativeUIMigratedPluginID, false)
	migrated := newApp(t.TempDir(), h.store, legacyPref, func(fn func()) { fn() })
	t.Cleanup(func() { migrated.RT.Close(0, nil, nil) })
	if migrated.NativeUIEnabled() || migrated.RT.Config().NativeUIEnabled() {
		t.Fatal("历史禁用 plume.native-ui 必须迁移为 NativeUIEnabled=false 并同步到 RuntimeConfig")
	}
	if _, exists := migrated.Prefs.Plugins[prefs.NativeUIMigratedPluginID]; exists {
		t.Fatal("迁移后旧 plume.native-ui 键应从 Prefs.Plugins 清理")
	}
}
