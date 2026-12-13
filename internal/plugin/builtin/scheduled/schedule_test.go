// schedule_test.go 验证纯标准库时间表达解析、pluginapi.ScheduledTask 校验、NextRunAt 与 ScheduledNextRunAt 边界行为。
package scheduled

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func TestParseDailyTimeAndValidateScheduledTask(t *testing.T) {
	for _, raw := range []string{"00:00", "09:30", "23:59", " 07:05 "} {
		h, m, norm, err := ParseDailyTime(raw)
		if err != nil {
			t.Fatalf("ParseDailyTime(%q) 意外失败: %v", raw, err)
		}
		if norm != fmt.Sprintf("%02d:%02d", h, m) {
			t.Fatalf("ParseDailyTime(%q) normalized=%q 与 %02d:%02d 不一致", raw, norm, h, m)
		}
	}
	for _, bad := range []string{"", "9:00", "24:00", "12:60", "-1:00", "ab:cd", "12:30:00", "12-30"} {
		if _, _, _, err := ParseDailyTime(bad); !errors.Is(err, ErrInvalidDailyTime) {
			t.Fatalf("ParseDailyTime(%q) 期望 ErrInvalidDailyTime，实际 %v", bad, err)
		}
	}

	if err := ValidateScheduledTask(nil); !errors.Is(err, ErrEmptyName) {
		t.Fatalf("ValidateScheduledTask(nil) 期望 ErrEmptyName，实际 %v", err)
	}

	cases := []struct {
		name string
		task pluginapi.ScheduledTask
		want error
	}{
		{
			name: "empty name",
			task: pluginapi.ScheduledTask{Prompt: "hi", Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00"},
			want: ErrEmptyName,
		},
		{
			name: "empty prompt",
			task: pluginapi.ScheduledTask{Name: "t", Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00"},
			want: ErrEmptyPrompt,
		},
		{
			name: "invalid kind",
			task: pluginapi.ScheduledTask{Name: "t", Prompt: "hi", Kind: "weekly"},
			want: ErrInvalidKind,
		},
		{
			name: "invalid daily time",
			task: pluginapi.ScheduledTask{Name: "t", Prompt: "hi", Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "25:00"},
			want: ErrInvalidDailyTime,
		},
		{
			name: "zero interval",
			task: pluginapi.ScheduledTask{Name: "t", Prompt: "hi", Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 0},
			want: ErrInvalidInterval,
		},
		{
			name: "negative interval",
			task: pluginapi.ScheduledTask{Name: "t", Prompt: "hi", Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: -5},
			want: ErrInvalidInterval,
		},
	}
	for _, tc := range cases {
		task := tc.task
		if err := ValidateScheduledTask(&task); !errors.Is(err, tc.want) {
			t.Fatalf("%s: got err=%v, want %v", tc.name, err, tc.want)
		}
	}

	valid := pluginapi.ScheduledTask{
		ID:         "  t-1  ",
		Name:       "  晨间巡检  ",
		Prompt:     "  检查构建状态  ",
		CWD:        "  /workspace/app  ",
		Kind:       " daily ",
		DailyTime:  " 08:15 ",
		LastStatus: "weird-status",
	}
	if err := ValidateScheduledTask(&valid); err != nil {
		t.Fatalf("合法任务校验失败: %v", err)
	}
	if valid.ID != "t-1" || valid.Name != "晨间巡检" || valid.Prompt != "检查构建状态" ||
		valid.CWD != "/workspace/app" || valid.DailyTime != "08:15" || valid.LastStatus != pluginapi.ScheduledTaskStatusIdle {
		t.Fatalf("归一化结果异常: %+v", valid)
	}
}

func TestNextRunAtWasMissedAndScheduledNextRunAt(t *testing.T) {
	loc := time.FixedZone("UTC+8", 8*3600)
	daily := pluginapi.ScheduledTask{
		Name:      "日报",
		Prompt:    "总结昨日提交",
		Enabled:   true,
		Kind:      pluginapi.ScheduledTaskKindDaily,
		DailyTime: "09:00",
	}

	// 1. 08:30 -> 当天 09:00
	t1 := time.Date(2026, 5, 1, 8, 30, 0, 0, loc)
	got1, ok := NextRunAt(daily, t1)
	want1 := time.Date(2026, 5, 1, 9, 0, 0, 0, loc)
	if !ok || !got1.Equal(want1) {
		t.Fatalf("08:30 次日计算异常: got=%v ok=%v want=%v", got1, ok, want1)
	}

	// 2. 09:00 整点 -> 次日 09:00（严格晚于 from）
	got2, ok := NextRunAt(daily, want1)
	want2 := time.Date(2026, 5, 2, 9, 0, 0, 0, loc)
	if !ok || !got2.Equal(want2) {
		t.Fatalf("09:00 整点计算异常: got=%v ok=%v want=%v", got2, ok, want2)
	}

	// 3. 跨年边界：12/31 23:30 -> 次年 01/01 09:00
	tDec := time.Date(2026, 12, 31, 23, 30, 0, 0, loc)
	gotDec, ok := NextRunAt(daily, tDec)
	wantJan := time.Date(2027, 1, 1, 9, 0, 0, 0, loc)
	if !ok || !gotDec.Equal(wantJan) {
		t.Fatalf("跨年边界异常: got=%v ok=%v want=%v", gotDec, ok, wantJan)
	}

	// 4. 零时间与非法配置返回 false
	if _, ok := NextRunAt(daily, time.Time{}); ok {
		t.Fatal("零值参考时刻应返回 false")
	}
	if _, ok := NextRunAt(pluginapi.ScheduledTask{Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 0}, t1); ok {
		t.Fatal("非法间隔任务应返回 false")
	}

	// 5. 间隔模式
	iv := pluginapi.ScheduledTask{
		Name:            "巡检",
		Prompt:          "检查服务",
		Enabled:         true,
		Kind:            pluginapi.ScheduledTaskKindInterval,
		IntervalMinutes: 15,
	}
	gotIV, ok := NextRunAt(iv, t1)
	if !ok || !gotIV.Equal(t1.Add(15*time.Minute)) {
		t.Fatalf("间隔计算异常: got=%v ok=%v", gotIV, ok)
	}

	// 6. WasMissedSince：08:00 新建的 09:00 任务在 08:59 未到期，09:00 与 14:00 到期，停用恒为 false
	daily.CreatedAt = time.Date(2026, 5, 1, 8, 0, 0, 0, loc).UnixMilli()
	if WasMissedSince(daily, time.Date(2026, 5, 1, 8, 59, 59, 0, loc)) {
		t.Fatal("09:00 前不应判定到期")
	}
	if !WasMissedSince(daily, time.Date(2026, 5, 1, 9, 0, 0, 0, loc)) {
		t.Fatal("09:00 整点应判定到期")
	}
	if !WasMissedSince(daily, time.Date(2026, 5, 1, 14, 0, 0, 0, loc)) {
		t.Fatal("14:00 应判定错过")
	}
	disabled := daily
	disabled.Enabled = false
	if WasMissedSince(disabled, time.Date(2026, 5, 2, 12, 0, 0, 0, loc)) {
		t.Fatal("停用任务不得判定错过")
	}

	// 10:00 新建的 09:00 任务当天 10:05 不误判错过，次日 09:00 才到期
	lateDaily := daily
	lateDaily.CreatedAt = time.Date(2026, 5, 1, 10, 0, 0, 0, loc).UnixMilli()
	if WasMissedSince(lateDaily, time.Date(2026, 5, 1, 10, 5, 0, 0, loc)) {
		t.Fatal("晚于当日时刻创建的任务不应补跑当日旧点")
	}
	if !WasMissedSince(lateDaily, time.Date(2026, 5, 2, 9, 0, 0, 0, loc)) {
		t.Fatal("次日 09:00 应到期")
	}

	// 7. ScheduledNextRunAt
	iv.LastRunAt = t1.UnixMilli()
	nextIV, ok := ScheduledNextRunAt(iv, t1.Add(5*time.Minute))
	if !ok || !nextIV.Equal(t1.Add(15*time.Minute)) {
		t.Fatalf("ScheduledNextRunAt 间隔异常: got=%v ok=%v", nextIV, ok)
	}
	if _, ok := ScheduledNextRunAt(disabled, t1); ok {
		t.Fatal("停用任务 ScheduledNextRunAt 应返回 false")
	}

	// 8. sortUnseenFailures 按 LastRunAt 倒序、ID 升序稳定排序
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
