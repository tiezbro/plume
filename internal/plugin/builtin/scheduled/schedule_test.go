// schedule_test.go 验证插件未看失败排序与宿主调度结果原样透传（绝不在插件侧自行推算 NextRunAt 或重复裁决计划）。
package scheduled

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func TestSortUnseenFailuresOrder(t *testing.T) {
	unseen := sortUnseenFailures([]pluginapi.ScheduledTask{
		{ID: "b", LastRunAt: 200, UnseenFailure: true},
		{ID: "a", LastRunAt: 200, UnseenFailure: true},
		{ID: "c", LastRunAt: 500, UnseenFailure: true},
		{ID: "d", LastRunAt: 900, UnseenFailure: false},
	})
	if len(unseen) != 3 || unseen[0].ID != "c" || unseen[1].ID != "a" || unseen[2].ID != "b" {
		t.Fatalf("sortUnseenFailures 排序异常: %+v", unseen)
	}
}

func TestPluginPassthroughHostNextRunWithoutLocalInference(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	now := time.Date(2026, 6, 10, 9, 30, 0, 0, loc)
	customHostNext := time.Date(2026, 6, 12, 11, 45, 0, 0, loc).UnixMilli()

	backend := newFakeWakeupsBackend(now,
		pluginapi.ScheduledTask{
			ID:              "t-host-confirmed",
			Name:            "宿主已确认时间",
			Prompt:          "巡检",
			Enabled:         true,
			Kind:            pluginapi.ScheduledTaskKindInterval,
			IntervalMinutes: 15,
			CreatedAt:       now.UnixMilli(),
			NextRunAt:       customHostNext,
		},
		pluginapi.ScheduledTask{
			ID:            "t-host-missing",
			Name:          "宿主未给时间",
			Prompt:        "巡检",
			Enabled:       true,
			Kind:          pluginapi.ScheduledTaskKindDaily,
			DailyTime:     "09:00",
			CreatedAt:     now.UnixMilli(),
			UnseenFailure: true,
			NextRunAt:     0,
		},
	)
	backend.skipNextRunFill = true
	h := newTestHarness(t, now, backend)

	// 1. scheduled.list 严格透传宿主 NextRunAt 与 ServerNowUnixMs，缺失时不补算、已有时不篡改。
	listResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{SurfaceID: RailPageID, Method: rpcMethodList})
	if err != nil {
		t.Fatalf("scheduled.list 失败: %v", err)
	}
	var listData listRPCResponse
	if err := json.Unmarshal(listResp.Result, &listData); err != nil {
		t.Fatalf("解码 scheduled.list 失败: %v", err)
	}
	if len(listData.Tasks) != 2 {
		t.Fatalf("期望 2 条任务，got=%d", len(listData.Tasks))
	}
	if listData.ServerNowUnixMs != now.UnixMilli() {
		t.Fatalf("list 应原样透传宿主 serverNowUnixMs: got=%d want=%d", listData.ServerNowUnixMs, now.UnixMilli())
	}
	if listData.Tasks[0].NextRunAt != customHostNext {
		t.Fatalf("插件不得篡改宿主确认的 NextRunAt: got=%d want=%d", listData.Tasks[0].NextRunAt, customHostNext)
	}
	if listData.Tasks[1].NextRunAt != 0 {
		t.Fatalf("宿主返回 NextRunAt=0 时插件不得自行推算补齐: got=%d", listData.Tasks[1].NextRunAt)
	}

	// 2. scheduled.mark_seen 本地合入时同样不得自行推算 NextRunAt。
	markResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcMethodMarkSeen,
		Args:      json.RawMessage(`{"taskId":"t-host-missing"}`),
	})
	if err != nil {
		t.Fatalf("scheduled.mark_seen 失败: %v", err)
	}
	var markData struct {
		Task  pluginapi.ScheduledTask   `json:"task"`
		Tasks []pluginapi.ScheduledTask `json:"tasks"`
	}
	if err := json.Unmarshal(markResp.Result, &markData); err != nil {
		t.Fatalf("解码 mark_seen 失败: %v", err)
	}
	if markData.Task.NextRunAt != 0 || markData.Tasks[1].NextRunAt != 0 {
		t.Fatalf("mark_seen 不得自行推算 NextRunAt: task=%d tasks[1]=%d", markData.Task.NextRunAt, markData.Tasks[1].NextRunAt)
	}

	// 3. scheduled.check_due 原样透传宿主返回的任务列表，不补算 NextRunAt，也不夹带陈旧 serverNowUnixMs。
	checkResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcMethodCheckDue,
		Args:      json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("scheduled.check_due 失败: %v", err)
	}
	var checkRaw map[string]json.RawMessage
	if err := json.Unmarshal(checkResp.Result, &checkRaw); err != nil {
		t.Fatalf("解码 check_due 失败: %v", err)
	}
	if _, leaked := checkRaw["serverNowUnixMs"]; leaked {
		t.Fatalf("变更 RPC 不应再残留 serverNowUnixMs 字段: %s", string(checkResp.Result))
	}
	var checkData struct {
		Tasks []pluginapi.ScheduledTask `json:"tasks"`
	}
	if err := json.Unmarshal(checkResp.Result, &checkData); err != nil {
		t.Fatalf("解码 check_due tasks 失败: %v", err)
	}
	if len(checkData.Tasks) != 2 || checkData.Tasks[0].NextRunAt != customHostNext || checkData.Tasks[1].NextRunAt != 0 {
		t.Fatalf("check_due 必须原样透传宿主 NextRunAt: %+v", checkData.Tasks)
	}

	// 4. scheduled.save 不在插件侧抢先校验，直接由宿主裁决放行或透传宿主报错。
	backend.skipNextRunFill = false
	backend.validateSave = func(task pluginapi.ScheduledTask) error {
		if task.Kind == "rejected-by-host" {
			return errors.New("host rejected custom kind")
		}
		return nil
	}
	if _, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcMethodSave,
		Args:      json.RawMessage(`{"task":{"name":"非法计划","prompt":"hi","enabled":true,"kind":"rejected-by-host"}}`),
	}); err == nil {
		t.Fatal("宿主拒绝的计划应经插件透传报错")
	}

	saveResp, err := h.CallUIRPC(pluginapi.UIRPCRequest{
		SurfaceID: RailPageID,
		Method:    rpcMethodSave,
		Args:      json.RawMessage(`{"task":{"name":"长周期任务","prompt":"汇总周报","enabled":true,"kind":"interval","intervalMinutes":2880}}`),
	})
	if err != nil {
		t.Fatalf("插件不得阻断宿主允许的长周期计划: %v", err)
	}
	var saveData struct {
		Task  pluginapi.ScheduledTask   `json:"task"`
		Tasks []pluginapi.ScheduledTask `json:"tasks"`
	}
	if err := json.Unmarshal(saveResp.Result, &saveData); err != nil {
		t.Fatalf("解码 save 响应失败: %v", err)
	}
	wantStubNext := now.Add(47 * time.Minute).UnixMilli()
	if saveData.Task.NextRunAt != wantStubNext || saveData.Tasks[len(saveData.Tasks)-1].NextRunAt != wantStubNext {
		t.Fatalf("save 返回的 task 与 tasks 必须原样透传宿主 NextRunAt: task=%d tasksLast=%d want=%d",
			saveData.Task.NextRunAt, saveData.Tasks[len(saveData.Tasks)-1].NextRunAt, wantStubNext)
	}
}
