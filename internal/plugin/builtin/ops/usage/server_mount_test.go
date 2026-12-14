// server_mount_test.go 验证 plume.usage 后端冷态 OnUIMount/OnUIUnmount 生命周期、重挂替换、
// 过期序号保护、卸载取消在途查询，以及已删除会话在查询与 CSV 导出中的账本保留口径。
package usage

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
)

func TestServerColdMountRemountAndStaleUnmountProtection(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, loc)
	srv, _, _, svc := newServerAndServiceWithClock(pluginapi.Identity{}, func() time.Time { return now }, loc)
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(
			pluginapi.CapUsageScan,
			pluginapi.CapSessionsRead,
			pluginapi.CapFilesExport,
			pluginapi.CapUIHostAction,
		),
	)

	const surfID = "ext:plume.usage:usage"

	// 1. 未知槽位类型或槽位 ID 必须显式报错，不得静默吞错或登记。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfID,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotPanel,
		MountSeq:  1,
	}); err == nil {
		t.Fatal("不支持的 UISlotPanel 挂载应返回错误")
	} else {
		var apiErr *pluginapi.Error
		if !errors.As(err, &apiErr) || apiErr.Code != pluginapi.CodeNotFound {
			t.Fatalf("不支持槽位类型期望 CodeNotFound，got=%v", err)
		}
	}
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfID,
		SlotID:    "unknown-slot",
		Kind:      pluginapi.UISlotSettings,
		MountSeq:  2,
	}); err == nil {
		t.Fatal("未知 slotId 挂载应返回错误")
	}
	if mounted, mounts, unmounts := svc.lifecycleCounts(); mounted != 0 || mounts != 0 || unmounts != 0 {
		t.Fatalf("非法挂载不得修改计数，got mounted=%d mounts=%d unmounts=%d", mounted, mounts, unmounts)
	}

	// 2. 冷态首次合法挂载（MountSeq=3）必须成功且登记精确序号。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfID,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotSettings,
		SessionID: "sess-1",
		MountSeq:  3,
	}); err != nil {
		t.Fatalf("冷态 MountUI(3) 失败: %v", err)
	}
	snap, ok := svc.surfaceSnapshot(surfID)
	if !ok || snap.mountSeq != 3 || snap.slotID != SettingsSlotID || snap.sessionID != "sess-1" {
		t.Fatalf("首次挂载快照异常: ok=%v snap=%+v", ok, snap)
	}

	// 3. 重挂（MountSeq=5）替换旧挂载并取消旧挂载上下文。
	oldCtx := snap.ctx
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfID,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotSettings,
		SessionID: "sess-2",
		MountSeq:  5,
	}); err != nil {
		t.Fatalf("重挂 MountUI(5) 失败: %v", err)
	}
	if oldCtx.Err() == nil {
		t.Fatal("重挂同表面后旧挂载上下文必须被取消")
	}
	snap, ok = svc.surfaceSnapshot(surfID)
	if !ok || snap.mountSeq != 5 || snap.sessionID != "sess-2" {
		t.Fatalf("重挂快照异常: ok=%v snap=%+v", ok, snap)
	}

	// 4. 过期卸载（MountSeq=3 < 5）不得误卸活跃挂载，且卸载计数不变。
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: surfID,
		Reason:    "replaced",
		MountSeq:  3,
	}); err != nil {
		t.Fatalf("过期 UnmountUI(3) 失败: %v", err)
	}
	snap, ok = svc.surfaceSnapshot(surfID)
	if !ok || snap.mountSeq != 5 || snap.ctx.Err() != nil {
		t.Fatalf("过期卸载不得影响活跃 MountSeq=5: ok=%v snap=%+v", ok, snap)
	}
	if mounted, mounts, unmounts := svc.lifecycleCounts(); mounted != 1 || mounts != 2 || unmounts != 0 {
		t.Fatalf("过期卸载后计数异常: mounted=%d mounts=%d unmounts=%d", mounted, mounts, unmounts)
	}

	// 5. 匹配卸载（MountSeq=5）精确注销、取消上下文并递增卸载计数。
	activeCtx := snap.ctx
	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: surfID,
		Reason:    "closed",
		MountSeq:  5,
	}); err != nil {
		t.Fatalf("匹配 UnmountUI(5) 失败: %v", err)
	}
	if activeCtx.Err() == nil {
		t.Fatal("匹配卸载后活跃上下文必须被取消")
	}
	if _, ok := svc.surfaceSnapshot(surfID); ok {
		t.Fatal("匹配卸载后表面应已移除")
	}
	if mounted, mounts, unmounts := svc.lifecycleCounts(); mounted != 0 || mounts != 2 || unmounts != 1 {
		t.Fatalf("匹配卸载后计数异常: mounted=%d mounts=%d unmounts=%d", mounted, mounts, unmounts)
	}

	// 6. 卸载后到达的陈旧挂载（MountSeq=4 <= 5）不得复活已关闭表面。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfID,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotSettings,
		MountSeq:  4,
	}); err != nil {
		t.Fatalf("陈旧 MountUI(4) 返回意外错误: %v", err)
	}
	if _, ok := svc.surfaceSnapshot(surfID); ok {
		t.Fatal("序号 <= 已卸载序号的陈旧挂载不得复活表面")
	}

	// 7. 更高序号（MountSeq=6）可以正常重新挂载。
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfID,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotSettings,
		MountSeq:  6,
	}); err != nil {
		t.Fatalf("新序号重挂 MountUI(6) 失败: %v", err)
	}
	if snap, ok := svc.surfaceSnapshot(surfID); !ok || snap.mountSeq != 6 {
		t.Fatalf("新序号重挂状态异常: ok=%v snap=%+v", ok, snap)
	}
}

func TestServerUnmountCancelsInFlightQuery(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 10, 9, 0, 0, 0, loc)
	srv, _, _, _ := newServerAndServiceWithClock(pluginapi.Identity{}, func() time.Time { return now }, loc)

	scanStarted := make(chan struct{})
	scanCancelled := make(chan struct{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(pluginapi.CapUsageScan, pluginapi.CapSessionsRead),
		plugintest.WithUsageScanHandler(func(ctx context.Context, _ pluginsdk.UsageScanRequest) (pluginsdk.UsageScanResult, error) {
			close(scanStarted)
			<-ctx.Done()
			close(scanCancelled)
			return pluginsdk.UsageScanResult{}, ctx.Err()
		}),
	)

	const surfID = "ext:plume.usage:usage"
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: surfID,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotSettings,
		MountSeq:  10,
	}); err != nil {
		t.Fatalf("MountUI(10) 失败: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		_, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: surfID,
			Method:    "usage.query",
			Args:      json.RawMessage(`{"filter":{"range":"7d"}}`),
		})
		errCh <- err
	}()

	select {
	case <-scanStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("等待 usage.query 进入扫描超时")
	}

	if err := h.UnmountUI(pluginapi.UIUnmountBody{
		SurfaceID: surfID,
		Reason:    "closed",
		MountSeq:  10,
	}); err != nil {
		t.Fatalf("UnmountUI(10) 失败: %v", err)
	}

	select {
	case <-scanCancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("卸载后在途 usage.query 扫描上下文未取消")
	}
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("卸载取消在途 usage.query 后应返回错误")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待在途 usage.query 返回超时")
	}
}

func TestServerDeletedSessionPreservedInQueryAndExportCSV(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, loc)
	todayTs := time.Date(2026, 12, 10, 10, 0, 0, 0, loc).UnixMilli()

	// deleted-s99 在 spend 账本中存在，但已从 sessions 表删除（CapSessionsRead 不返回它）。
	records := []pluginsdk.UsageSpendRecord{
		{
			ID: 1, SessionID: "active-s1", CreatedAtMS: todayTs, Provider: "anthropic", Model: "claude-4",
			InputTokens: 600, OutputTokens: 200, CostUSD: 0.10, Priced: true, Turns: iPtr(1),
		},
		{
			ID: 2, SessionID: "deleted-s99", CreatedAtMS: todayTs + 1000, Provider: "openai", Model: "gpt-5",
			InputTokens: 900, OutputTokens: 300, CostUSD: 0.25, Priced: true, Turns: iPtr(2),
		},
	}

	var exportedCSV string
	srv, _, _ := newServerWithClock(pluginapi.Identity{}, func() time.Time { return now }, loc)
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(
			pluginapi.CapUsageScan,
			pluginapi.CapSessionsRead,
			pluginapi.CapFilesExport,
			pluginapi.CapUIHostAction,
		),
		plugintest.WithUsageScanHandler(func(_ context.Context, _ pluginsdk.UsageScanRequest) (pluginsdk.UsageScanResult, error) {
			return pluginsdk.UsageScanResult{Records: records, Entries: 2, Requests: 2}, nil
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapSessionsRead, func(_ context.Context, _ pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			raw, _ := json.Marshal(map[string]any{
				"sessions": []map[string]any{
					{"id": "active-s1", "title": "", "archived": false, "updatedAt": todayTs},
				},
				"hasMore": false,
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
		plugintest.WithCapabilityHandler(pluginapi.CapFilesExport, func(_ context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
			var in pluginsdk.FileExportRequest
			if err := json.Unmarshal(req.Payload, &in); err != nil {
				return pluginapi.CapabilityResult{}, err
			}
			rawCSV, err := base64.StdEncoding.DecodeString(in.ContentBase64)
			if err != nil {
				return pluginapi.CapabilityResult{}, err
			}
			exportedCSV = string(rawCSV)
			raw, _ := json.Marshal(pluginsdk.FileExportResult{
				Path: in.Dir + "/" + in.Filename,
				Size: int64(len(rawCSV)),
			})
			return pluginapi.CapabilityResult{Data: raw}, nil
		}),
	)

	queryResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ext:plume.usage:usage",
		Method:    "usage.query",
		Args:      json.RawMessage(`{"filter":{"range":"today"}}`),
	})
	if err != nil {
		t.Fatalf("usage.query 失败: %v", err)
	}
	var decoded queryRPCResponse
	if err := json.Unmarshal(queryResp.Result, &decoded); err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	// 两条账本均须保留：总 Token=2000，总费用=0.35，会话数=2（含已删除会话 deleted-s99）。
	if decoded.Report.KPI.TotalTokens != 2000 || decoded.Report.KPI.RequestCount != 2 {
		t.Fatalf("已删会话账本不得被丢弃: kpi=%+v", decoded.Report.KPI)
	}
	if decoded.Report.Timing.SessionCount != 2 {
		t.Fatalf("Timing.SessionCount 应包含已删会话（期望 2），got=%d", decoded.Report.Timing.SessionCount)
	}

	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: "ext:plume.usage:usage",
		Method:    "usage.exportCsv",
		Args:      json.RawMessage(`{"dir":"/authorized/exports","filter":{"range":"today"}}`),
	}); err != nil {
		t.Fatalf("usage.exportCsv 失败: %v", err)
	}
	if !strings.Contains(exportedCSV, "deleted-s99") || !strings.Contains(exportedCSV, "0.250000") {
		t.Fatalf("导出 CSV 必须完整保留已删会话账本行: %q", exportedCSV)
	}
}
