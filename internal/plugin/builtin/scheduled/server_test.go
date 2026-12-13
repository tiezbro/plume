// server_test.go 通过 pkg/pluginsdk/plugintest 假宿主验证 plume.scheduled 纯契约插件的
// 清单与 UIAssets SHA-256 校验、外部身份移植、以及完整 OnUIRPC 方法集闭环。
package scheduled

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestManifestEmbeddedAssetsAndExternalIdentityPortability(t *testing.T) {
	srv, manifest := NewServer(pluginapi.Identity{})
	if srv == nil {
		t.Fatal("NewServer 应返回非空 Server")
	}
	if manifest.ID != PluginID || manifest.Version != DefaultVersion || manifest.ManifestVersion != pluginapi.ManifestVersion {
		t.Fatalf("默认清单身份异常: %+v", manifest)
	}
	if manifest.API != pluginapi.V2_2Range || manifest.Runtime != pluginapi.RuntimeNativeBin || manifest.Activation.EffectiveMode() != pluginapi.ActivationOnDemand {
		t.Fatalf("清单协议/运行轨道/激活策略异常: api=%+v runtime=%q mode=%q", manifest.API, manifest.Runtime, manifest.Activation.Mode)
	}

	wantCaps := map[pluginapi.Capability]bool{
		pluginapi.CapWakeupsSchedule: false,
		pluginapi.CapSessionsRead:    false,
		pluginapi.CapUIPublish:       false,
		pluginapi.CapUIHostAction:    false,
	}
	for _, cg := range manifest.Capabilities {
		if _, ok := wantCaps[cg.Name]; ok {
			wantCaps[cg.Name] = true
		}
	}
	for capName, ok := range wantCaps {
		if !ok {
			t.Fatalf("清单缺少必备能力 %q", capName)
		}
	}

	wantEvents := map[pluginapi.EventHook]bool{
		pluginapi.EventTurnFinished:   false,
		pluginapi.EventSessionDeleted: false,
		pluginapi.EventSessionOpened:  false,
	}
	for _, ev := range manifest.Events {
		if _, ok := wantEvents[ev]; ok {
			wantEvents[ev] = true
		}
	}
	for ev, ok := range wantEvents {
		if !ok {
			t.Fatalf("清单缺少事件订阅 %q", ev)
		}
	}

	if len(manifest.UISlots) != 3 {
		t.Fatalf("期望 3 个 UISlots，got=%d (%+v)", len(manifest.UISlots), manifest.UISlots)
	}
	slots := make(map[pluginapi.UISlotKind]pluginapi.UISlotDecl, 3)
	for _, sl := range manifest.UISlots {
		slots[sl.Kind] = sl
	}
	pageSlot := slots[pluginapi.UISlotPage]
	if pageSlot.ID != RailPageID || pageSlot.Entry != PageSlotEntry || pageSlot.Icon != "clock" || pageSlot.Order != 30 {
		t.Fatalf("UISlotPage 声明异常: %+v", pageSlot)
	}
	if slots[pluginapi.UISlotNativeSettings].ID != SettingsSlotID {
		t.Fatalf("UISlotNativeSettings 声明异常: %+v", slots[pluginapi.UISlotNativeSettings])
	}
	if slots[pluginapi.UISlotComposerAbove].ID != AlertSlotID {
		t.Fatalf("UISlotComposerAbove 声明异常: %+v", slots[pluginapi.UISlotComposerAbove])
	}

	// 验证注入外部非保留发行身份后可通过严格 pluginapi.Manifest.Validate()，零硬编码 plume.scheduled。
	extID := pluginapi.Identity{
		ID:      "vendor.scheduled",
		Version: "2.3.0",
		API:     pluginapi.V2_2Range,
	}
	extSrv, extManifest := NewServer(extID)
	if extSrv.Identity().ID != extID.ID || extManifest.ID != extID.ID || extManifest.Version != extID.Version {
		t.Fatalf("外部发行身份未被原样采用: srv=%+v manifest=%+v", extSrv.Identity(), extManifest)
	}
	extManifest.Artifacts = map[string]pluginapi.Artifact{
		"darwin-arm64": {
			Path:   "bin/darwin-arm64/plugin",
			SHA256: strings.Repeat("a", 64),
			Size:   2048,
		},
	}
	if err := extManifest.Validate(); err != nil {
		t.Fatalf("外部发行身份清单应通过严格校验: %v", err)
	}

	// 验证 ContractSpec 与 UIFiles 一致性及嵌入静态资源 SHA-256 精确匹配。
	specManifest, runStream, uiFS := ContractSpec(extID)
	if specManifest.ID != extID.ID || runStream == nil || uiFS == nil || UIFiles() == nil {
		t.Fatalf("ContractSpec 导出异常: id=%q runStream=%v uiFS=%v", specManifest.ID, runStream != nil, uiFS != nil)
	}
	assetMap := make(map[string]pluginapi.AssetDigest, len(manifest.UIAssets))
	for _, a := range manifest.UIAssets {
		raw, err := fs.ReadFile(uiFS, a.Path)
		if err != nil {
			t.Fatalf("读取嵌入资源 %q 失败: %v", a.Path, err)
		}
		sum := sha256.Sum256(raw)
		wantHex := hex.EncodeToString(sum[:])
		if a.SHA256 != wantHex || a.Size != int64(len(raw)) {
			t.Fatalf("资产 %q 摘要或大小不一致: manifest=(%s,%d) actual=(%s,%d)", a.Path, a.SHA256, a.Size, wantHex, len(raw))
		}
		assetMap[a.Path] = a
	}
	for _, reqPath := range []string{"ui/index.html", "ui/styles.css", "ui/app.js"} {
		if _, ok := assetMap[reqPath]; !ok {
			t.Fatalf("Manifest.UIAssets 缺少 %q", reqPath)
		}
	}

	// 验证独立页严守隔离 WebView CSP：无内联 style/script、无 on* 事件属性、无外链 HTTP(S)。
	htmlRaw, _ := fs.ReadFile(uiFS, "ui/index.html")
	htmlStr := string(htmlRaw)
	if strings.Contains(strings.ToLower(htmlStr), "<style") {
		t.Fatal("ui/index.html 禁止内联 <style>")
	}
	if regexp.MustCompile(`(?i)\son[a-z]+\s*=`).MatchString(htmlStr) {
		t.Fatal("ui/index.html 禁止内联 on* 属性")
	}
	if regexp.MustCompile(`(?is)<script\b[^>]*>[^<]+</script>`).MatchString(htmlStr) {
		t.Fatal("ui/index.html 禁止非空内联 <script>")
	}
	if regexp.MustCompile(`(?i)https?://`).MatchString(htmlStr) {
		t.Fatal("ui/index.html 禁止外链 CDN")
	}

	cssRaw, _ := fs.ReadFile(uiFS, "ui/styles.css")
	for _, token := range []string{"--plume-card", "--plume-ink", "--plume-accent", "--plume-danger", "--plume-line-soft"} {
		if !strings.Contains(string(cssRaw), token) {
			t.Fatalf("ui/styles.css 缺少主题变量 %q", token)
		}
	}
	jsRaw, _ := fs.ReadFile(uiFS, "ui/app.js")
	for _, needle := range []string{
		"scheduled.list", "scheduled.save", "scheduled.remove",
		"scheduled.run_now", "scheduled.check_due", "scheduled.mark_seen",
		"scheduled.mark_all_seen", "window.plume.openSession", "window.plume.pickDirectory",
		"editingProjectId", "editingOriginCwd", "projectId",
	} {
		if !strings.Contains(string(jsRaw), needle) {
			t.Fatalf("ui/app.js 缺少关键桥接调用 %q", needle)
		}
	}
}

func TestUIRPCFullCRUDRunCheckAndMarkSeenLifecycle(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 9, 30, 0, 0, loc)
	backend := newFakeWakeupsBackend(now)
	h := newTestHarness(t, now, backend, plugintest.WithSessions(pluginsdk.SessionSummary{
		ID: "sess-run-1", Title: "定时巡检", Status: "done",
	}))

	// 1. 初始列表为空
	listResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: RailPageID, Method: rpcMethodList})
	if err != nil {
		t.Fatalf("scheduled.list 失败: %v", err)
	}
	var listData listRPCResponse
	if err := json.Unmarshal(listResp.Result, &listData); err != nil {
		t.Fatalf("解码 scheduled.list 响应失败: %v", err)
	}
	if len(listData.Tasks) != 0 || listData.UnseenFailureCount != 0 || listData.ServerNowUnixMs != now.UnixMilli() {
		t.Fatalf("初始列表快照异常: %+v", listData)
	}

	// 2. 非法参数在插件边界即被拦截
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcMethodSave,
		Args:      json.RawMessage(`{"task":{"name":"坏任务","prompt":"hi","kind":"daily","dailyTime":"99:00"}}`),
	}); err == nil {
		t.Fatal("非法 dailyTime 必须返回错误")
	}

	// 3. 创建每日任务并验证 SlotNativeSettings 统计更新
	saveResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcMethodSave,
		Args:      json.RawMessage(`{"task":{"name":"晨间审阅","prompt":"检查未提交改动","cwd":"/workspace/repo","enabled":true,"kind":"daily","dailyTime":"09:00"}}`),
	})
	if err != nil {
		t.Fatalf("scheduled.save 创建失败: %v", err)
	}
	var saveData struct {
		Task  pluginapi.ScheduledTask   `json:"task"`
		Tasks []pluginapi.ScheduledTask `json:"tasks"`
	}
	if err := json.Unmarshal(saveResp.Result, &saveData); err != nil || saveData.Task.ID == "" || len(saveData.Tasks) != 1 {
		t.Fatalf("创建响应异常: err=%v data=%+v", err, saveData)
	}
	taskID := saveData.Task.ID
	if saveData.Tasks[0].NextRunAt <= now.UnixMilli() {
		t.Fatalf("启用任务应计算未来 NextRunAt，got=%d now=%d", saveData.Tasks[0].NextRunAt, now.UnixMilli())
	}
	settingsDoc, ok := latestDocBySlot(t, h, uischema.SlotNativeSettings)
	if !ok || !docContainsText(settingsDoc, "任务总数 1") || !docContainsText(settingsDoc, "已启用 1") {
		t.Fatalf("SlotNativeSettings 统计未更新: ok=%v doc=%+v", ok, settingsDoc)
	}

	// 4. 编辑任务为间隔模式，随后切换停用开关
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcMethodSave,
		Args:      json.RawMessage(fmt.Sprintf(`{"task":{"id":%q,"name":"每30分钟巡检","prompt":"运行测试","enabled":true,"kind":"interval","intervalMinutes":30}}`, taskID)),
	}); err != nil {
		t.Fatalf("编辑任务失败: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcMethodSave,
		Args:      json.RawMessage(fmt.Sprintf(`{"task":{"id":%q},"toggleEnabled":false}`, taskID)),
	}); err != nil {
		t.Fatalf("切换停用失败: %v", err)
	}
	settingsDoc, _ = latestDocBySlot(t, h, uischema.SlotNativeSettings)
	if !docContainsText(settingsDoc, "已启用 0") {
		t.Fatalf("停用后 SlotNativeSettings 应反映已启用 0: %+v", settingsDoc)
	}

	// 5. 立即运行（Run Now）与到期检查（Check Due）
	runResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcMethodRunNow,
		Args:      json.RawMessage(fmt.Sprintf(`{"taskId":%q}`, taskID)),
	})
	if err != nil {
		t.Fatalf("scheduled.run_now 失败: %v", err)
	}
	var runData struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(runResp.Result, &runData); err != nil || runData.SessionID != "sess-run-1" {
		t.Fatalf("run_now 响应异常: err=%v data=%+v", err, runData)
	}

	backend.setTask(pluginapi.ScheduledTask{
		ID:              "sched-due",
		Name:            "到期巡检",
		Prompt:          "执行检查",
		Enabled:         true,
		Kind:            pluginapi.ScheduledTaskKindDaily,
		DailyTime:       "09:00",
		CreatedAt:       time.Date(2026, 6, 10, 8, 0, 0, 0, loc).UnixMilli(),
		LastStatus:      pluginapi.ScheduledTaskStatusIdle,
		IntervalMinutes: 60,
	})
	checkResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcMethodCheckDue,
		Args:      json.RawMessage(`{"notify":true}`),
	})
	if err != nil {
		t.Fatalf("scheduled.check_due 失败: %v", err)
	}
	var checkData struct {
		Triggered int `json:"triggered"`
	}
	if err := json.Unmarshal(checkResp.Result, &checkData); err != nil || checkData.Triggered != 1 {
		t.Fatalf("check_due 期望 triggered=1，got=%+v err=%v", checkData, err)
	}

	// 6. 失败角标同步、open_session 手势校验、mark_seen、slot.invoke 与删除
	failedTask := pluginapi.ScheduledTask{
		ID:              taskID,
		Name:            "每30分钟巡检",
		Prompt:          "运行测试",
		Enabled:         true,
		Kind:            pluginapi.ScheduledTaskKindInterval,
		IntervalMinutes: 30,
		LastRunAt:       now.UnixMilli(),
		LastSessionID:   "sess-run-1",
		LastStatus:      pluginapi.ScheduledTaskStatusFailed,
		LastError:       "exit code 1",
		UnseenFailure:   true,
	}
	backend.setTask(failedTask)
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: RailPageID, Method: rpcMethodList}); err != nil {
		t.Fatalf("刷新列表失败: %v", err)
	}
	if cnt, ok := latestBadgeCount(h); !ok || cnt != 1 {
		t.Fatalf("存在 1 个未看失败时角标应为 1，got=(%d, %v)", cnt, ok)
	}

	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcMethodOpenSession,
		Args:      json.RawMessage(`{"sessionId":"sess-run-1"}`),
	}); err == nil {
		t.Fatal("缺少 gestureToken 的 open_session 必须返回错误")
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcMethodOpenSession,
		Args:      json.RawMessage(`{"sessionId":"sess-run-1","gestureToken":"gt-open-sess-1"}`),
	}); err != nil {
		t.Fatalf("open_session 失败: %v", err)
	}
	if cnt, ok := latestBadgeCount(h); !ok || cnt != 0 {
		t.Fatalf("打开失败任务会话后角标应归零，got=(%d, %v)", cnt, ok)
	}

	backend.setTask(failedTask)
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcMethodMarkSeen,
		Args:      json.RawMessage(fmt.Sprintf(`{"taskId":%q}`, taskID)),
	}); err != nil {
		t.Fatalf("scheduled.mark_seen 失败: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: AlertSlotID,
		Method:    rpcMethodSlotInvoke,
		Args:      json.RawMessage(`{"slotId":"alert","slotKind":"composer_above","actionId":"refresh"}`),
	}); err != nil {
		t.Fatalf("slot.invoke(refresh) 失败: %v", err)
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: AlertSlotID,
		Method:    rpcMethodSlotInvoke,
		Args:      json.RawMessage(`{"slotId":"alert","slotKind":"composer_above","actionId":"bad_action"}`),
	}); err == nil {
		t.Fatal("未知 slot.invoke actionId 应返回错误")
	}

	for _, id := range []string{taskID, "sched-due"} {
		if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: RailPageID,
			Method:    rpcMethodRemove,
			Args:      json.RawMessage(fmt.Sprintf(`{"taskId":%q}`, id)),
		}); err != nil {
			t.Fatalf("删除任务 %q 失败: %v", id, err)
		}
	}
	settingsDoc, _ = latestDocBySlot(t, h, uischema.SlotNativeSettings)
	if !docContainsText(settingsDoc, "任务总数 0") {
		t.Fatalf("清空后 SlotNativeSettings 应显示任务总数 0: %+v", settingsDoc)
	}
}
