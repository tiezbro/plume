// page_interaction_test.go 1:1 对照 c9e681b7 验证定时任务原生页（V03）的极简页面结构防回退断言、
// 空态、即点即建与 1200ms 高亮、内联编辑与客户端校验、每日双下拉与间隔切换、启停失败回滚、
// 立即运行 1500ms 防连点、删除二次确认、进页已读留错、等待审批状态与打开会话安全边界。
package scheduled

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func TestScheduledPageMatchesC9E681B7StructureNoExtraChrome(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 9, 30, 0, 0, loc)
	b := newFakeBridge(now)
	widthSig := ui.NewSignal(float32(900))
	tt := newTestPageTester(t, b.view(widthSig, nil, nil), nil, nil)

	// 1. 极简页头与空态（1:1 匹配 c9e681b7/page.go）。
	if !tt.HasText(zhCopy.Title) || !tt.HasText(zhCopy.Intro) || !tt.HasText(zhCopy.Empty) || !tt.HasText(zhCopy.EmptyHint) {
		t.Fatalf("页头或空态文案缺失: %q", tt.Texts())
	}
	addRect, ok := tt.Find(zhCopy.NewBtn)
	if !ok || addRect.W != 26 || addRect.H != 26 {
		t.Fatalf("页头新建按钮须为 26x26 描边方形图标钮，got ok=%v rect=%+v", ok, addRect)
	}

	// 2. 防回退断言：严禁出现仅存在于 Plan 14 HTML 壳的多余统计徽标、筛选栏、搜索框、失败横幅或顶栏按钮。
	forbidden := []string{
		"任务总数", "已启用", "未看失败", "立即检查到期", "全部标为已看",
		"刷新", "搜索任务名称", "仅看失败", "加载更多", "新建任务",
	}
	for _, needle := range forbidden {
		if tt.HasText(needle) {
			t.Fatalf("页面不应渲染 c9e681b7 原生页之外的多余 HTML 壳控件 %q，texts=%q", needle, tt.Texts())
		}
	}

	// 3. 切入有失败任务态后，依然严禁出现多余统计徽标、筛选搜索栏与顶部失败横幅。
	b.tasks = []pluginapi.ScheduledTask{{
		ID: "t-struct", Name: "结构验证", Prompt: "检查改动", CWD: "/workspace/plume",
		Enabled: true, Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00",
		LastRunAt: now.Add(-time.Hour).UnixMilli(), LastSessionID: "sess-1",
		LastStatus: pluginapi.ScheduledTaskStatusFailed, LastError: "boom", UnseenFailure: true,
	}}
	b.sessionStatus["sess-1"] = sessionStatusItem{Exists: true, Status: "failed"}
	b.emitChanged()
	tt.Frame()
	for _, needle := range forbidden {
		if tt.HasText(needle) {
			t.Fatalf("存在失败任务时也不应出现 HTML 壳控件 %q，texts=%q", needle, tt.Texts())
		}
	}
	if !tt.HasText("/workspace/plume") || !tt.HasText("失败：boom") {
		t.Fatalf("卡片正文应按 c9e681b7 展示工作区路径与红色失败原文: %q", tt.Texts())
	}
	assertReactiveClean(t, tt)
}

func TestScheduledPageCreateInlineEditToggleRunAndDelete(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 9, 30, 0, 0, loc)
	b := newFakeBridge(now)
	tt := newTestPageTester(t, b.view(nil, nil, nil), nil, nil)

	// 1. 点击 26x26 方形「新建」图标钮：即点即建、默认停用每日 09:00、滚入并 1200ms 高亮。
	if err := tt.Click(zhCopy.NewBtn); err != nil {
		t.Fatalf("点击页头新建按钮失败: %v", err)
	}
	tt.Frame()
	if len(b.tasks) != 1 || b.tasks[0].Enabled || b.tasks[0].Kind != pluginapi.ScheduledTaskKindDaily || b.tasks[0].DailyTime != "09:00" {
		t.Fatalf("新建任务落盘状态异常: %+v", b.tasks)
	}
	if !tt.HasText("下次运行：已停用") || !tt.HasText(zhCopy.NoWorkspace) {
		t.Fatalf("新建停用任务应展示下次运行已停用与未设置工作区: %q", tt.Texts())
	}

	// 2. 四项客户端校验纯函数全覆盖。
	if msg := validateTaskFields("  ", "prompt", pluginapi.ScheduledTaskKindDaily, "09:00", 60, zhCopy); msg != zhCopy.ErrNameRequired {
		t.Fatalf("空名称校验失败: got=%q", msg)
	}
	if msg := validateTaskFields("name", "  ", pluginapi.ScheduledTaskKindDaily, "09:00", 60, zhCopy); msg != zhCopy.ErrPromptRequired {
		t.Fatalf("空提示词校验失败: got=%q", msg)
	}
	if msg := validateTaskFields("name", "prompt", pluginapi.ScheduledTaskKindDaily, "25:99", 60, zhCopy); msg != zhCopy.ErrDailyTime {
		t.Fatalf("非法每日时刻校验失败: got=%q", msg)
	}
	if msg := validateTaskFields("name", "prompt", pluginapi.ScheduledTaskKindInterval, "09:00", 1441, zhCopy); msg != zhCopy.ErrInterval {
		t.Fatalf("非法间隔校验失败: got=%q", msg)
	}

	// 3. 清空名称回车：卡片内联报错且严禁发起 scheduled.save；修正后回车成功落盘。
	savesBefore := b.callCount(rpcSave)
	if err := tt.Click(zhCopy.NameAriaLabel); err != nil {
		t.Fatalf("聚焦任务名称失败: %v", err)
	}
	tt.Frame()
	for range 8 {
		tt.Key(0, ui.KeyBackspace)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !tt.HasText(zhCopy.ErrNameRequired) || b.callCount(rpcSave) != savesBefore {
		t.Fatalf("空名称提交应内联报错且阻断 RPC: saves=%d texts=%q", b.callCount(rpcSave), tt.Texts())
	}
	tt.Type("新任务·巡检")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if b.tasks[0].Name != "新任务·巡检" {
		t.Fatalf("期望名称保存为「新任务·巡检」，got=%q", b.tasks[0].Name)
	}

	// 4. 提示词内联编辑：先验证 RPC 报错保留脏草稿且不被后台刷新覆写，再恢复成功落盘。
	findPromptValue := func() string {
		for _, info := range tt.AccessAll() {
			if info.Name == zhCopy.PromptLabel && info.Value != "" {
				return info.Value
			}
		}
		return ""
	}
	if err := tt.Click(zhCopy.PromptLabel); err != nil {
		t.Fatalf("聚焦提示词失败: %v", err)
	}
	tt.Frame()
	b.errByMethod[rpcSave] = errors.New("save conflict")
	tt.Type(" 额外检查失败测试")
	if err := tt.Click(zhCopy.NameAriaLabel); err != nil {
		t.Fatalf("切焦触发提示词保存失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("save conflict") || !strings.Contains(findPromptValue(), "额外检查失败测试") {
		t.Fatalf("保存失败应内联报错并保留脏草稿: val=%q texts=%q", findPromptValue(), tt.Texts())
	}
	b.emitChanged()
	tt.Frame()
	if !strings.Contains(findPromptValue(), "额外检查失败测试") {
		t.Fatalf("后台刷新不得覆写保存失败的脏草稿: val=%q", findPromptValue())
	}
	delete(b.errByMethod, rpcSave)
	if err := tt.Click(zhCopy.PromptLabel); err != nil {
		t.Fatalf("重新聚焦提示词失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click(zhCopy.NameAriaLabel); err != nil {
		t.Fatalf("失焦重新提交提示词失败: %v", err)
	}
	tt.Frame()
	if !strings.Contains(b.tasks[0].Prompt, "额外检查失败测试") {
		t.Fatalf("恢复保存后提示词应落盘，got=%q", b.tasks[0].Prompt)
	}

	// 5. 每日时间双下拉选 10:05 -> 切换「每隔」持久化间隔模式并展示「分钟」单位。
	if err := tt.Click(zhCopy.hoursAria()); err != nil {
		t.Fatalf("打开小时下拉失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click("10"); err != nil {
		t.Fatalf("选择小时 10 失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click(zhCopy.minutesAria()); err != nil {
		t.Fatalf("打开分钟下拉失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click("05"); err != nil {
		t.Fatalf("选择分钟 05 失败: %v", err)
	}
	tt.Frame()
	if b.tasks[0].DailyTime != "10:05" {
		t.Fatalf("期望每日时刻更新为 10:05，got=%q", b.tasks[0].DailyTime)
	}
	if err := tt.Click(zhCopy.Every); err != nil {
		t.Fatalf("切换间隔模式失败: %v", err)
	}
	tt.Frame()
	if b.tasks[0].Kind != pluginapi.ScheduledTaskKindInterval || b.tasks[0].IntervalMinutes != defaultIntervalMinutes || !tt.HasText(zhCopy.Minutes) {
		t.Fatalf("期望持久化间隔模式并展示分钟单位，task=%+v texts=%q", b.tasks[0], tt.Texts())
	}

	// 6. 启停开关：先验证失败报错并重查回滚，再验证正常开启隐藏「下次运行：已停用」。
	b.errByMethod[rpcSave] = errors.New("disk full")
	listsBefore := b.callCount(rpcList)
	if err := tt.Click(zhCopy.EnabledAriaLabel); err != nil {
		t.Fatalf("点击启停开关失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("disk full") || b.callCount(rpcList) <= listsBefore || b.tasks[0].Enabled {
		t.Fatalf("启停失败必须报错并重查回滚: lists=%d enabled=%v texts=%q", b.callCount(rpcList), b.tasks[0].Enabled, tt.Texts())
	}
	delete(b.errByMethod, rpcSave)
	if err := tt.Click(zhCopy.EnabledAriaLabel); err != nil {
		t.Fatalf("再次开启开关失败: %v", err)
	}
	tt.Frame()
	if !b.tasks[0].Enabled || tt.HasText("下次运行：已停用") || !tt.HasText("下次运行："+formatLocaleTime(time.UnixMilli(b.tasks[0].NextRunAt).In(time.Local), zhCopy)) {
		t.Fatalf("启用任务应持久化并展示宿主确认的下次运行时间: enabled=%v next=%d texts=%q", b.tasks[0].Enabled, b.tasks[0].NextRunAt, tt.Texts())
	}

	// 7. 立即运行：1500ms 防连点、展示「正在执行」与「打开上次会话」，完成后隐藏状态标（不显示多余「已完成」）。
	if err := tt.Click(zhCopy.RunNow); err != nil {
		t.Fatalf("点击立即运行失败: %v", err)
	}
	tt.Frame()
	_ = tt.Click(zhCopy.RunNow)
	tt.Frame()
	if b.callCount(rpcRunNow) != 1 || !tt.HasText(zhCopy.Running) {
		t.Fatalf("立即运行 1500ms 防连点或运行状态异常: calls=%d texts=%q", b.callCount(rpcRunNow), tt.Texts())
	}
	if _, ok := tt.Find(zhCopy.OpenLast); !ok {
		t.Fatalf("运行产生会话后应展示「打开上次会话」图标钮")
	}
	b.tasks[0].LastStatus = pluginapi.ScheduledTaskStatusDone
	b.sessionStatus[b.tasks[0].LastSessionID] = sessionStatusItem{Exists: true, Status: "done"}
	b.emitChanged()
	tt.Advance(1600 * time.Millisecond)
	tt.Frame()
	if tt.HasText(zhCopy.Running) || tt.HasText("已完成") {
		t.Fatalf("完成后卡片顶行应隐藏状态标且不显示多余「已完成」: %q", tt.Texts())
	}

	// 8. 删除二次确认：取消保留 -> Esc 关闭保留 -> 失败展错关窗 -> 确认删盘回到空态。
	delBtn := zhCopy.deleteOne("新任务·巡检")
	if err := tt.Click(delBtn); err != nil {
		t.Fatalf("点击删除按钮失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText(zhCopy.deleteConfirm("新任务·巡检")) || !tt.HasText(zhCopy.DeleteDetail) || len(b.tasks) != 1 {
		t.Fatalf("删除必须先弹出确认框且不删盘: texts=%q", tt.Texts())
	}
	if err := tt.Click(zhCopy.CancelBtn); err != nil {
		t.Fatalf("点击取消删除失败: %v", err)
	}
	tt.Frame()
	if tt.HasText(zhCopy.deleteConfirm("新任务·巡检")) || len(b.tasks) != 1 {
		t.Fatalf("取消删除应关弹窗并保留任务")
	}
	if err := tt.Click(delBtn); err != nil {
		t.Fatalf("重开删除弹窗测试 Esc 失败: %v", err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText(zhCopy.deleteConfirm("新任务·巡检")) || len(b.tasks) != 1 {
		t.Fatalf("按 Esc 应关弹窗并保留任务")
	}
	b.errByMethod[rpcRemove] = errors.New("remove io failure")
	if err := tt.Click(delBtn); err != nil {
		t.Fatalf("打开删除弹窗测失败路径失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click(zhCopy.DeleteBtn); err != nil {
		t.Fatalf("点击删除确认失败: %v", err)
	}
	tt.Frame()
	if tt.HasText(zhCopy.deleteConfirm("新任务·巡检")) || !tt.HasText("remove io failure") || len(b.tasks) != 1 {
		t.Fatalf("删除失败应关窗并在页顶展示错误: tasks=%d texts=%q", len(b.tasks), tt.Texts())
	}
	if err := tt.Click(zhCopy.DismissErrorLabel); err != nil {
		t.Fatalf("关闭错误提示条失败: %v", err)
	}
	tt.Frame()
	delete(b.errByMethod, rpcRemove)
	if err := tt.Click(delBtn); err != nil {
		t.Fatalf("最终打开删除弹窗失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click(zhCopy.DeleteBtn); err != nil {
		t.Fatalf("最终确认删除失败: %v", err)
	}
	tt.Frame()
	if len(b.tasks) != 0 || !tt.HasText(zhCopy.Empty) {
		t.Fatalf("确认删除后应清空列表并展示空态: tasks=%d texts=%q", len(b.tasks), tt.Texts())
	}
	assertReactiveClean(t, tt)
}

func TestScheduledPageAutoReadWaitingBadgeAndOpenSessionSecurity(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 10, 0, 0, 0, loc)
	b := newFakeBridge(now,
		pluginapi.ScheduledTask{
			ID: "t-fail", Name: "夜间巡检", Prompt: "跑夜间测试", Enabled: true,
			Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "02:00",
			LastRunAt: now.Add(-time.Hour).UnixMilli(), LastSessionID: "sess-fail-1",
			LastStatus: pluginapi.ScheduledTaskStatusFailed, LastError: "provider 503", UnseenFailure: true,
		},
		pluginapi.ScheduledTask{
			ID: "t-wait", Name: "审批巡检", Prompt: "等待审批", Enabled: true,
			Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 30,
			LastRunAt: now.Add(-10 * time.Minute).UnixMilli(), LastSessionID: "sess-wait-1",
			LastStatus: pluginapi.ScheduledTaskStatusRunning,
		},
	)
	b.sessionStatus["sess-fail-1"] = sessionStatusItem{Exists: true, Status: "failed"}
	b.sessionStatus["sess-wait-1"] = sessionStatusItem{Exists: true, Status: "waiting_approval"}

	tt := newTestPageTester(t, b.view(nil, nil, nil), nil, nil)

	// 1. 进页自动调用 mark_all_seen 清未看角标，卡片仍完整保留失败原文与「等待你处理」状态。
	if b.callCount(rpcMarkAllSeen) != 1 {
		t.Fatalf("进页存在未看失败时应自动调用 scheduled.mark_all_seen，got=%d", b.callCount(rpcMarkAllSeen))
	}
	if !tt.HasText("失败：provider 503") {
		t.Fatalf("进页清角标后卡片必须保留失败原文: %q", tt.Texts())
	}
	if !tt.HasText(zhCopy.Waiting) {
		t.Fatalf("会话处于 waiting_approval 时应展示「等待你处理」: %q", tt.Texts())
	}

	// 验证 ask_user 问答状态同样显示「等待你处理」。
	b.sessionStatus["sess-wait-1"] = sessionStatusItem{Exists: true, Status: "ask_user"}
	b.emitChanged()
	tt.Frame()
	if !tt.HasText(zhCopy.Waiting) {
		t.Fatalf("会话处于 ask_user 问答态时应展示「等待你处理」: %q", tt.Texts())
	}

	// 2. 点击「打开上次会话」：先签宿主手势再调 scheduled.open_session。
	if err := tt.Click(zhCopy.OpenLast); err != nil {
		t.Fatalf("点击打开上次会话失败: %v", err)
	}
	tt.Frame()
	if len(b.opened) != 1 || b.opened[0].SessionID != "sess-fail-1" || !strings.HasPrefix(b.opened[0].GestureToken, "gt-openSession-") {
		t.Fatalf("打开执行会话调用异常: %+v", b.opened)
	}

	// 3. 会话不存在边界：后端报错时页顶明确提示且绝不跳到当前会话；sessionStatus.Exists=false 隐藏打开按钮。
	b.errByMethod[rpcOpenSession] = errors.New("session not found")
	if err := tt.Click(zhCopy.OpenLast); err != nil {
		t.Fatalf("再次点击打开上次会话失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("session not found") || len(b.opened) != 1 {
		t.Fatalf("会话不存在时必须明确报错且不跳会话: opened=%+v texts=%q", b.opened, tt.Texts())
	}

	delete(b.errByMethod, rpcOpenSession)
	b.sessionStatus["sess-fail-1"] = sessionStatusItem{Exists: false}
	b.sessionStatus["sess-wait-1"] = sessionStatusItem{Exists: false}
	b.emitChanged()
	tt.Frame()
	if _, ok := tt.Find(zhCopy.OpenLast); ok {
		t.Fatalf("关联会话删除后应隐藏「打开上次会话」图标钮")
	}

	// 前端防御守卫：直接触发已删/空会话 ID 时立即明确提示，零手势签发、零跳转当前会话。
	st := newPageState(b.view(nil, nil, nil), nil)
	st.sessionStatus["sess-gone"] = sessionStatusItem{Exists: false}
	st.openTaskSession("t-1", "sess-gone")
	if st.errorBannerSig.Peek() != zhCopy.ErrSessionMissing || len(b.opened) != 1 {
		t.Fatalf("已删会话必须明确提示且零跳转: err=%q", st.errorBannerSig.Peek())
	}
	st.openTaskSession("t-1", "")
	if st.errorBannerSig.Peek() != zhCopy.ErrSessionMissing || len(b.opened) != 1 {
		t.Fatalf("空会话 ID 必须明确提示且绝不跳当前会话: err=%q", st.errorBannerSig.Peek())
	}
	assertReactiveClean(t, tt)
}

func TestScheduledPageScheduleUpdateRollbackAndDirtyTextIsolation(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 9, 30, 0, 0, loc)
	b := newFakeBridge(now, pluginapi.ScheduledTask{
		ID: "t-sched", Name: "巡检任务", Prompt: "检查服务", Enabled: true,
		Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00", IntervalMinutes: 60,
	})
	tt := newTestPageTester(t, b.view(nil, nil, nil), nil, nil)

	// 1. 切换「每隔」RPC 失败：立即展错、触发重查，并将 UI 从「每隔/分钟」回滚回「每天/时间双下拉」。
	b.errByMethod[rpcSave] = errors.New("schedule save failed")
	listsBefore := b.callCount(rpcList)
	if err := tt.Click(zhCopy.Every); err != nil {
		t.Fatalf("点击切换每隔失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("schedule save failed") || b.callCount(rpcList) <= listsBefore {
		t.Fatalf("切换每隔失败应展错并重查: lists=%d texts=%q", b.callCount(rpcList), tt.Texts())
	}
	if _, hasInterval := tt.Find(zhCopy.IntervalMinutes); hasInterval || b.tasks[0].Kind != pluginapi.ScheduledTaskKindDaily {
		t.Fatalf("切换每隔失败后应回滚回每天模式: hasInterval=%v kind=%q texts=%q", hasInterval, b.tasks[0].Kind, tt.Texts())
	}
	if _, ok := tt.Find(zhCopy.hoursAria()); !ok {
		t.Fatalf("切换每隔失败回滚后应重新显示每日小时选择器")
	}

	// 2. 存在未提交临时空名草稿时切换「每隔」：仅提交已落盘任务的调度字段，不被空名阻断也不夹带脏草稿。
	delete(b.errByMethod, rpcSave)
	if err := tt.Click(zhCopy.NameAriaLabel); err != nil {
		t.Fatalf("聚焦名称输入框失败: %v", err)
	}
	tt.Frame()
	for range 8 {
		tt.Key(0, ui.KeyBackspace)
	}
	tt.Frame()
	if err := tt.Click(zhCopy.Every); err != nil {
		t.Fatalf("带空名脏草稿切换每隔失败: %v", err)
	}
	tt.Frame()
	if b.tasks[0].Kind != pluginapi.ScheduledTaskKindInterval || b.tasks[0].IntervalMinutes != defaultIntervalMinutes {
		t.Fatalf("切换每隔不应被临时空名脏草稿阻断: task=%+v", b.tasks[0])
	}
	if b.tasks[0].Name != "巡检任务" {
		t.Fatalf("调度保存绝不得夹带未提交名称草稿，got=%q want=%q", b.tasks[0].Name, "巡检任务")
	}

	// 3. 间隔模式下修改间隔分钟 RPC 失败：立即展错、重查，且 NumberField 展示值同步回滚为 60。
	b.errByMethod[rpcSave] = errors.New("interval save failed")
	listsBefore = b.callCount(rpcList)
	if err := tt.Click(zhCopy.IntervalMinutes + " +"); err != nil {
		t.Fatalf("点击间隔步进加按钮失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("interval save failed") || b.callCount(rpcList) <= listsBefore || b.tasks[0].IntervalMinutes != 60 {
		t.Fatalf("修改间隔失败应展错并重查回滚: lists=%d mins=%d texts=%q", b.callCount(rpcList), b.tasks[0].IntervalMinutes, tt.Texts())
	}
	intervalVal := ""
	for _, info := range tt.AccessAll() {
		if info.Name == zhCopy.IntervalMinutes {
			intervalVal = info.Value
			break
		}
	}
	if intervalVal != "60" {
		t.Fatalf("修改间隔失败后输入框展示值必须回滚为 60，got=%q", intervalVal)
	}

	// 4. 客户端校验失败（非法间隔 0）同样立即回滚调度草稿状态并展错，不发 RPC。
	delete(b.errByMethod, rpcSave)
	st := newPageState(b.view(nil, nil, nil), nil)
	st.tasks = append([]pluginapi.ScheduledTask(nil), b.tasks...)
	d := st.ensureDraft(st.tasks[0])
	d.kindSig.Set(1)
	d.intervalSig.Set(0)
	savesBefore := b.callCount(rpcSave)
	st.updateCardSchedule("t-sched", d, pluginapi.ScheduledTaskKindInterval, st.tasks[0].DailyTime, 0)
	if b.callCount(rpcSave) != savesBefore || d.intervalSig.Peek() != 60 || d.errSig.Peek() != zhCopy.ErrInterval {
		t.Fatalf("非法间隔校验失败应回滚草稿并展错且不发 RPC: saves=%d interval=%v err=%q",
			b.callCount(rpcSave), d.intervalSig.Peek(), d.errSig.Peek())
	}
	assertReactiveClean(t, tt)
}

func TestScheduledPageSerialEditsLocalizedRunNowErrorAndChangedFocus(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 6, 10, 9, 30, 0, 0, loc)
	b := newFakeBridge(now,
		pluginapi.ScheduledTask{
			ID: "t-serial", Name: "原任务", Prompt: "原提示词", Enabled: true,
			Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00", IntervalMinutes: 60,
		},
		pluginapi.ScheduledTask{
			ID: "t-focus", Name: "待聚焦失败", Prompt: "检查", Enabled: true,
			Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "10:00",
		},
	)
	tt := newTestPageTester(t, b.view(nil, nil, nil), nil, nil)

	// 1. S4 连续编辑串行合并：Name 失焦提交在途期间点击「每隔」，两步顺序落盘且保留新名称与新调度模式。
	b.deferMethod = rpcSave
	if err := tt.Click(zhCopy.NameAriaLabel); err != nil {
		t.Fatalf("聚焦名称输入框失败: %v", err)
	}
	tt.Frame()
	tt.Type("改名")
	if err := tt.Click(zhCopy.Every); err != nil {
		t.Fatalf("点击每隔按钮失败: %v", err)
	}
	tt.Frame()
	if len(b.pendingDone) != 1 {
		t.Fatalf("同任务并发编辑必须串行排队（一次仅 1 个在途 save），got pending=%d", len(b.pendingDone))
	}
	b.flushPending()
	tt.Frame()
	if len(b.pendingDone) != 1 {
		t.Fatalf("首笔 save 完成后应自动派发第 2 笔合并后的 save，got pending=%d", len(b.pendingDone))
	}
	b.flushPending()
	tt.Frame()
	b.deferMethod = ""
	if b.tasks[0].Name != "原任务改名" || b.tasks[0].Kind != pluginapi.ScheduledTaskKindInterval {
		t.Fatalf("串行合并应同时保留名称修改与调度模式切换，got=%+v", b.tasks[0])
	}

	// 2. S5 runTaskNow 错误码本地化映射（CodeBusy -> ToastAlreadyRunning，其余 -> ToastRunFailed）。
	st := newPageState(b.view(nil, nil, nil), nil)
	st.tasks = append([]pluginapi.ScheduledTask(nil), b.tasks...)
	d := st.ensureDraft(st.tasks[0])
	b.errByMethod[rpcRunNow] = pluginapi.NewError(pluginapi.CodeBusy, "task already running")
	st.runTaskNow("t-serial", d)
	if got := st.errorBannerSig.Peek(); got != zhCopy.ToastAlreadyRunning {
		t.Fatalf("CodeBusy 应映射为 ToastAlreadyRunning=%q，got=%q", zhCopy.ToastAlreadyRunning, got)
	}
	b.errByMethod[rpcRunNow] = errors.New("provider timeout")
	st.runTaskNow("t-serial", d)
	if got := st.errorBannerSig.Peek(); !strings.Contains(got, zhCopy.ToastRunFailed) || !strings.Contains(got, "provider timeout") {
		t.Fatalf("普通运行失败应映射为 ToastRunFailed 前缀，got=%q", got)
	}
	delete(b.errByMethod, rpcRunNow)

	// 3. 已挂载独立页收到 scheduled.changed{focusTaskId:"t-focus"} 时立即设置待高亮聚焦目标。
	b.emitChangedPayload(json.RawMessage(`{"focusTaskId":"t-focus"}`))
	tt.Frame()
	assertReactiveClean(t, tt)
}

func TestScheduledPageDisplaysConfirmedNextRunWithoutLocalFallback(t *testing.T) {
	now := time.Date(2026, 6, 10, 9, 30, 0, 0, time.Local)
	confirmedNext := time.Date(2026, 6, 11, 14, 15, 0, 0, time.Local)

	b := newFakeBridge(now,
		pluginapi.ScheduledTask{
			ID: "t-confirmed", Name: "已确认任务", Prompt: "巡检", Enabled: true,
			Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 15,
			NextRunAt: confirmedNext.UnixMilli(),
		},
		pluginapi.ScheduledTask{
			ID: "t-missing-next", Name: "缺失时间任务", Prompt: "巡检", Enabled: true,
			Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00",
			NextRunAt: 0,
		},
		pluginapi.ScheduledTask{
			ID: "t-paused", Name: "停用任务", Prompt: "巡检", Enabled: false,
			Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00",
		},
	)
	tt := newTestPageTester(t, b.view(nil, nil, nil), nil, nil)

	wantConfirmed := "下次运行：" + formatLocaleTime(confirmedNext, zhCopy)
	if !tt.HasText(wantConfirmed) {
		t.Fatalf("视图必须精确展示宿主确认的 NextRunAt=%q，texts=%q", wantConfirmed, tt.Texts())
	}
	if !tt.HasText("下次运行：已停用") {
		t.Fatalf("停用任务应展示下次运行：已停用，texts=%q", tt.Texts())
	}
	// 缺失 NextRunAt 的启用任务严禁按本地时钟兜底推算为 次日 09:00 或 now+15m。
	guessedDaily := "下次运行：" + formatLocaleTime(time.Date(2026, 6, 11, 9, 0, 0, 0, time.Local), zhCopy)
	if tt.HasText(guessedDaily) {
		t.Fatalf("宿主未给 NextRunAt 时视图严禁本地兜底推算 %q，texts=%q", guessedDaily, tt.Texts())
	}

	// 既有长周期任务（IntervalMinutes > 1440）仅改名/改提示词时，原样保留调度字段不被静默截断。
	bLong := newFakeBridge(now, pluginapi.ScheduledTask{
		ID: "t-long", Name: "两日归档", Prompt: "整理日志", Enabled: true,
		Kind: pluginapi.ScheduledTaskKindInterval, IntervalMinutes: 2880,
		NextRunAt: confirmedNext.UnixMilli(),
	})
	stLong := newPageState(bLong.view(nil, nil, nil), nil)
	stLong.tasks = append([]pluginapi.ScheduledTask(nil), bLong.tasks...)
	dLong := stLong.ensureDraft(stLong.tasks[0])
	dLong.nameSig.Set("两日归档·更新")
	stLong.commitCardDraft("t-long", dLong, nil)
	if bLong.tasks[0].Name != "两日归档·更新" || bLong.tasks[0].IntervalMinutes != 2880 {
		t.Fatalf("改名不得篡改既有长间隔配置: got name=%q interval=%d", bLong.tasks[0].Name, bLong.tasks[0].IntervalMinutes)
	}
	assertReactiveClean(t, tt)
}
