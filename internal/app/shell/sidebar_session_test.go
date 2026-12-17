package shell

import (
	"context"
	"errors"
	"os"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"runtime"
	"slices"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	setdialog "plume/internal/app/settings/dialog"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/session"
)

func seedTestSession(t *testing.T, h *harness, title string, messages []llm.Message) session.Summary {
	t.Helper()
	ctx := context.Background()
	s, err := h.store.Create(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range messages {
		if err := h.store.Append(ctx, s.ID, m); err != nil {
			t.Fatal(err)
		}
	}
	if title != "" {
		if s, err = h.store.Rename(ctx, s.ID, title); err != nil {
			t.Fatal(err)
		}
	}
	list, err := h.store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = list
	h.app.Signals.Notify()
	h.tester.Frame()
	for _, item := range list {
		if item.ID == s.ID {
			return item
		}
	}
	return s
}

func findSidebarSessionRow(t *testing.T, h *harness, title string) ui.Rect {
	t.Helper()
	for _, info := range h.tester.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == title && info.Bounds.X >= kit.RailWidth && info.Bounds.Y >= kit.MainToolbarHeight {
			return info.Bounds
		}
	}
	t.Fatalf("在侧栏中找不到会话行 %q", title)
	return ui.Rect{}
}

func TestSidebarEmptyStateAndNewChatStyle(t *testing.T) {
	h := newHarness(t)
	h.settle()

	if !h.tester.HasText("还没有会话。") || !h.tester.HasText("点击「新对话」开始。") {
		t.Fatalf("空列表应显示居中两行提示，实际文本：%q", h.tester.Texts())
	}
	for _, info := range h.tester.AccessAll() {
		inSidebar := info.Bounds.X >= kit.RailWidth && info.Bounds.X < kit.RailWidth+kit.SidebarDefaultWidth
		if inSidebar && (info.Name == "聊天" || info.Name == "置顶" || info.Name == "进行中") {
			t.Fatalf("空列表侧栏不应显示分组标题 %q（rect=%v），实际文本：%q", info.Name, info.Bounds, h.tester.Texts())
		}
	}
	newChat, ok := h.tester.Find("新对话")
	if !ok || newChat.H != 32 {
		t.Fatalf("新对话行高应为 32px，实际 %v (ok=%v)", newChat, ok)
	}
}

func TestSidebarSectionsCollapseAndHoverActions(t *testing.T) {
	h := newHarness(t)
	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "第一条会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "问 1"}}, Timestamp: now - 120_000},
	})
	s2 := seedTestSession(t, h, "第二条会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "问 2"}}, Timestamp: now - 60_000},
	})
	h.settle()

	// 分组标题高 28px；悬停其上出现「新建聊天」按钮，点击回到新对话。
	h.app.sessions.OpenSession(s1.ID)
	h.settle()
	recentHead, ok := h.tester.Find("聊天")
	if !ok || recentHead.H != 28 {
		t.Fatalf("聊天分区标题高应为 28px，实际 %v (ok=%v)", recentHead, ok)
	}
	h.tester.MoveTo(ui.Point{X: recentHead.X + 20, Y: recentHead.Y + recentHead.H/2})
	h.settle()
	addBtn, ok := h.tester.Find("新建聊天")
	if !ok || addBtn.W != 22 || addBtn.H != 22 {
		t.Fatalf("悬停聊天分区标题应显 22×22 新建按钮，实际 %v (ok=%v)", addBtn, ok)
	}
	if err := h.tester.Click("新建聊天"); err != nil {
		t.Fatal(err)
	}
	if h.app.CurrentID != "" {
		t.Fatalf("点击聊天分区新建按钮应回到新对话，当前 %q", h.app.CurrentID)
	}

	// 折叠「聊天」分组：隐藏行、显示条数 2 并落盘；再点展开。
	if err := h.tester.Click("聊天"); err != nil {
		t.Fatal(err)
	}
	h.tester.MoveTo(ui.Point{X: 600, Y: 300}) // 移开指针以便看到折叠条数而非悬停按钮
	h.settle()
	if h.tester.HasText("第一条会话") || !h.tester.HasText("2") {
		t.Fatalf("折叠后应隐藏会话并显示条数 2，画面上是 %q", h.tester.Texts())
	}
	if !waitCondition(5*time.Second, 10*time.Millisecond, func() bool {
		saved, err := state.LoadPreferences(h.app.DataDir)
		return err == nil && slices.Contains(saved.CollapsedSections, state.SectionKeyRecent)
	}) {
		raw, _ := os.ReadFile(state.PreferencesPath(h.app.DataDir))
		t.Fatalf("折叠状态应持久化，文件是 %s", raw)
	}
	if err := h.tester.Click("聊天"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tester.HasText("第一条会话") || !h.tester.HasText("第二条会话") {
		t.Fatalf("展开后应恢复显示全部会话，画面上是 %q", h.tester.Texts())
	}

	// 悬停会话行出现 3 颗 22×22 快捷操作按钮：置顶、归档、更多；点置顶后出现「置顶」分组。
	rowRect, ok := h.tester.Find("第一条会话")
	if !ok {
		t.Fatal("找不到第一条会话")
	}
	h.tester.MoveTo(ui.Point{X: rowRect.X + 20, Y: rowRect.Y + rowRect.H/2})
	h.tester.Frame()
	pinBtn, ok := h.tester.Find("置顶会话「第一条会话」")
	if !ok || pinBtn.W != 22 || pinBtn.H != 22 {
		t.Fatalf("悬停行应显示 22×22 置顶按钮，实际 %v (ok=%v)", pinBtn, ok)
	}
	if _, ok := h.tester.Find("归档会话「第一条会话」"); !ok {
		t.Fatal("悬停行应显示归档按钮")
	}
	if _, ok := h.tester.Find("「第一条会话」的会话操作"); !ok {
		t.Fatal("悬停行应显示更多操作按钮")
	}
	if err := h.tester.Click("置顶会话「第一条会话」"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("置顶落库", func() bool {
		got, found := h.app.FindSession(s1.ID)
		return found && got.Pinned
	})
	h.settle()
	if !h.tester.HasText("置顶") {
		t.Fatalf("置顶后应显示置顶分组，画面上是 %q", h.tester.Texts())
	}
	pinnedHead, ok := h.tester.Find("置顶")
	if !ok {
		t.Fatal("找不到置顶标题")
	}
	chatHead, ok := h.tester.Find("聊天")
	if !ok || chatHead.Y <= pinnedHead.Y {
		t.Fatalf("置顶分组应排在聊天分组上方：pinned=%v chat=%v", pinnedHead, chatHead)
	}
	_ = s2
}

func TestSidebarMenuRenameUnreadCopyArchiveDelete(t *testing.T) {
	h := newHarness(t)
	now := time.Now().UnixMilli()
	s1 := seedTestSession(t, h, "原标题", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "你好"}}, Timestamp: now - 60_000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "你好呀"}}, StopReason: llm.StopDone, Timestamp: now - 50_000},
	})
	s2 := seedTestSession(t, h, "另一条", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "第二条"}}, Timestamp: now - 30_000},
	})
	h.app.sessions.OpenSession(s1.ID)
	h.settle()

	// 右键行打开 190px 会话菜单，复制会话 ID。
	rowRect := findSidebarSessionRow(t, h, "原标题")
	h.tester.RightClickAt(ui.Point{X: rowRect.X + 24, Y: rowRect.Y + rowRect.H/2})
	h.settle()
	menuRect, ok := h.tester.Find("会话选项")
	if !ok || menuRect.W != sidebarsess.SessionMenuWidth {
		t.Fatalf("右键应弹出宽 190px 的会话菜单，实际 %v (ok=%v)", menuRect, ok)
	}
	if err := h.tester.Click("复制会话 ID"); err != nil {
		t.Fatal(err)
	}
	if got := h.tester.Clipboard(); got != s1.ID {
		t.Fatalf("剪贴板应为会话 ID %q，实际 %q", s1.ID, got)
	}
	if h.app.SessionList.Menu != nil {
		t.Fatal("点击菜单项后应关闭会话菜单")
	}

	// 标记为未读 -> 切去 s2 -> 再切回 s1 自动清除未读。
	h.tester.RightClickAt(ui.Point{X: rowRect.X + 24, Y: rowRect.Y + rowRect.H/2})
	h.settle()
	if err := h.tester.Click("标记为未读"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("未读落库", func() bool {
		got, found := h.app.FindSession(s1.ID)
		return found && got.Unread
	})
	h.app.sessions.OpenSession(s2.ID)
	h.tester.Frame()
	if got, _ := h.app.FindSession(s1.ID); !got.Unread {
		t.Fatal("未点开 s1 前应保持未读")
	}
	h.app.sessions.OpenSession(s1.ID)
	h.applyUntil("点开自动清未读", func() bool {
		got, found := h.app.FindSession(s1.ID)
		return found && !got.Unread
	})

	// 通过「⋯」打开菜单 -> 重命名对话框 -> 回车提交。
	rowRect = findSidebarSessionRow(t, h, "原标题")
	h.tester.MoveTo(ui.Point{X: rowRect.X + 24, Y: rowRect.Y + rowRect.H/2})
	h.tester.Frame()
	if err := h.tester.Click("「原标题」的会话操作"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if err := h.tester.Click("重命名"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	renameDialog, ok := h.tester.Find("重命名会话")
	if !ok || renameDialog.W != sidebarsess.SessionRenameDialogW {
		t.Fatalf("重命名弹窗应宽 420px，实际 %v (ok=%v)", renameDialog, ok)
	}
	h.tester.Type("已改名会话")
	h.tester.Key(0, ui.KeyEnter)
	h.applyUntil("重命名落库", func() bool {
		got, found := h.app.FindSession(s1.ID)
		return found && got.Title == "已改名会话" && got.TitleEdited && h.app.SessionList.Rename == nil
	})
	h.settle()
	if !h.tester.HasText("已改名会话") {
		t.Fatalf("重命名后侧栏应更新为新标题，画面上是 %q", h.tester.Texts())
	}

	// 归档当前正打开的 s1 -> 自动离开切回新对话，侧栏移出；到设置 › 已归档的聊天取消归档恢复。
	renamedRect := findSidebarSessionRow(t, h, "已改名会话")
	h.tester.MoveTo(ui.Point{X: renamedRect.X + 24, Y: renamedRect.Y + renamedRect.H/2})
	h.tester.Frame()
	if err := h.tester.Click("归档会话「已改名会话」"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("归档落库并切回新对话", func() bool {
		got, found := h.app.FindSession(s1.ID)
		return found && got.Archived && h.app.CurrentID == ""
	})
	h.settle()
	if h.app.CurrentID != "" {
		t.Fatalf("归档当前会话后应切回空白新对话，当前 %q", h.app.CurrentID)
	}
	if h.tester.HasText("已改名会话") {
		t.Fatalf("归档后不应留在侧栏，画面上是 %q", h.tester.Texts())
	}

	if err := h.tester.Click("设置"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if navRect, ok := h.tester.Find("常规"); ok {
		h.tester.Scroll(ui.Point{X: navRect.X + navRect.W/2, Y: navRect.Y + navRect.H/2}, 0, 480)
		h.settle()
	}
	if err := h.tester.Click("已归档的聊天"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	// 已归档页按项目分组且默认收起，先展开分组再操作单条会话。
	if !h.tester.HasText("未归属项目") {
		t.Fatalf("已归档页应显示未归属项目分组头，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("全部展开"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tester.HasText("已改名会话") || !h.tester.HasText("2 条消息") {
		t.Fatalf("展开后已归档页应显示该会话与消息数，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("取消归档"); err != nil {
		t.Fatal(err)
	}
	h.applyUntil("取消归档落库", func() bool {
		got, found := h.app.FindSession(s1.ID)
		return found && !got.Archived
	})
	if err := h.tester.Click("关闭设置"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.tester.HasText("已改名会话") {
		t.Fatalf("取消归档后应回到侧栏，画面上是 %q", h.tester.Texts())
	}

	// 打开 s1 再打开菜单点删除 -> 400px 确认框列出 2 条消息 -> 取消不删 -> 确认后从列表、库和导航历史清除。
	h.app.sessions.OpenSession(s1.ID)
	h.settle()
	renamedRect = findSidebarSessionRow(t, h, "已改名会话")
	h.tester.RightClickAt(ui.Point{X: renamedRect.X + 24, Y: renamedRect.Y + renamedRect.H/2})
	h.settle()
	if err := h.tester.Click("删除"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	delDialog, ok := h.tester.Find("删除这个会话？")
	if !ok || delDialog.W != sidebarsess.SessionDeleteDialogW {
		t.Fatalf("删除确认框应宽 400px，实际 %v (ok=%v)", delDialog, ok)
	}
	if !h.tester.HasText("「已改名会话」的 2 条消息会被永久删除，拿不回来。") {
		t.Fatalf("删除确认框应说明消息数，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("取消"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if _, found := h.app.FindSession(s1.ID); !found {
		t.Fatal("点取消不应删除会话")
	}

	h.tester.RightClickAt(ui.Point{X: renamedRect.X + 24, Y: renamedRect.Y + renamedRect.H/2})
	h.settle()
	if err := h.tester.Click("删除"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if err := h.tester.Click("删除"); err != nil {
		t.Fatal(err)
	}
	var delList []session.Summary
	var delErr error
	if !waitCondition(5*time.Second, 10*time.Millisecond, func() bool {
		delList, delErr = h.store.List(context.Background())
		return delErr == nil && len(delList) == 1 && delList[0].ID == s2.ID
	}) {
		t.Fatalf("确认删除后数据库应移除 s1：list=%+v err=%v", delList, delErr)
	}
	h.applyUntil("删除成功回包回到主线程", func() bool { return !h.app.SessionList.PendingDeletes[s1.ID] })
	h.settle()
	if h.app.CurrentID != "" {
		t.Fatalf("删除当前会话后应切回空白新对话，当前 %q", h.app.CurrentID)
	}
	if h.tester.HasText("已改名会话") {
		t.Fatalf("删除后侧栏不应再显示该会话，画面上是 %q", h.tester.Texts())
	}
	if slices.Contains(h.app.History, s1.ID) {
		t.Fatalf("导航历史应清理已删会话 ID：%v", h.app.History)
	}
}

type failingModel struct {
	gate <-chan struct{}
}

func (m failingModel) Stream(_ context.Context, _ []llm.Message, _ func(string)) (llm.Message, error) {
	if m.gate != nil {
		<-m.gate
	}
	return llm.Message{
		Role:         llm.RoleAssistant,
		Content:      []llm.Content{{Type: "text", Text: ""}},
		StopReason:   llm.StopError,
		ErrorMessage: "网关异常",
		Timestamp:    time.Now().UnixMilli(),
	}, errors.New("网关异常")
}

func TestSidebarNoActiveSectionAndStatusMarks(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	sOther := seedTestSession(t, h, "对照会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "占位"}}, Timestamp: time.Now().UnixMilli() - 10_000},
	})
	h.settle()

	// 发一句话让新会话跑起来 -> 不再出现「进行中」镜像区，状态直接体现在原分组中。
	h.sendByEnter("后台任务")
	h.applyUntil("会话建好", func() bool { return h.app.CurrentID != "" })
	runningID := h.app.CurrentID
	h.settle()
	if h.tester.HasText("进行中") {
		t.Fatalf("删除进行中分组后不应再出现进行中分区，画面上是 %q", h.tester.Texts())
	}

	// 折叠「聊天」分区应显示运行中指示。
	if err := h.tester.Click("聊天"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if _, ok := h.tester.Find("1 个会话正在执行"); !ok {
		t.Fatalf("折叠聊天分组时应显示正在执行指示，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("聊天"); err != nil {
		t.Fatal(err)
	}
	h.settle()

	// 切去别的会话，再让后台会话完成 -> 记为未查看完成。
	h.app.sessions.OpenSession(sOther.ID)
	h.tester.Frame()
	h.model.next <- "做完了"
	close(h.model.next)
	h.applyUntil("后台完成", func() bool { return !h.app.IsRunning(runningID) })
	h.applyUntil("刷新列表", func() bool {
		got, ok := h.app.FindSession(runningID)
		return ok && got.Title == "后台任务"
	})
	h.settle()
	if got := h.app.SessionActivity(runningID); got != state.ActivityDone {
		t.Fatalf("后台跑完应记为 activityDone，实际 %q", got)
	}

	// 点开已完成的会话：未查看记号立刻清除。
	h.app.sessions.OpenSession(runningID)
	h.tester.Frame()
	if got := h.app.SessionActivity(runningID); got != state.ActivityNone {
		t.Fatalf("打开会话后应清除未查看记号，实际 %q", got)
	}

	// 验证后台出错记为 activityFailed（通过门控通道确保先切离当前会话再触发失败，消除并发抢跑）。
	failGate := make(chan struct{})
	h.app.NewModel = func(_ magpie.Gateway, _ string) agent.Model { return failingModel{gate: failGate} }
	h.app.sessions.OpenSession("")
	h.tester.Frame()
	h.sendByEnter("会失败的问话")
	h.applyUntil("失败会话建好", func() bool { return h.app.CurrentID != "" })
	failID := h.app.CurrentID
	h.app.sessions.OpenSession(sOther.ID)
	close(failGate)
	h.applyUntil("失败结束", func() bool { return !h.app.IsRunning(failID) })
	if got := h.app.SessionActivity(failID); got != state.ActivityFailed {
		t.Fatalf("后台出错应记为 activityFailed，实际 %q", got)
	}
}

func TestSidebarRelativeTimeAndNoHoverCard(t *testing.T) {
	base := time.Date(2026, 11, 30, 18, 0, 0, 0, time.Local)
	cases := []struct {
		delta time.Duration
		want  string
	}{
		{20 * time.Second, "刚刚"},
		{5 * time.Minute, "5 分钟"},
		{3 * time.Hour, "3 小时"},
		{10 * 24 * time.Hour, "10 天"},
		{65 * 24 * time.Hour, "2 个月"},
		{400 * 24 * time.Hour, "1 年"},
	}
	for _, tc := range cases {
		if got := kit.SessionAge(base.Add(-tc.delta), base); got != tc.want {
			t.Errorf("kit.SessionAge(-%v) = %q, want %q", tc.delta, got, tc.want)
		}
	}

	h := newHarness(t)
	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "用于验证悬停详情卡的会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "第一轮"}}, Timestamp: now - 300_000},
		{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: "回复"}},
			StopReason: llm.StopDone,
			Usage:      &llm.Usage{Input: 1200, Output: 450, CacheRead: 800, CacheWrite: 300, Total: 2750},
			Timestamp:  now - 290_000,
		},
	})
	h.settle()

	rowRect := findSidebarSessionRow(t, h, "用于验证悬停详情卡的会话")
	h.tester.MoveTo(ui.Point{X: rowRect.X + 24, Y: rowRect.Y + rowRect.H/2})
	h.tester.Advance(500 * time.Millisecond)
	h.tester.Frame()
	h.applyUntil("悬停 420ms 后加载会话统计", func() bool {
		return h.app.SessionList.HoverCard.StatsCache[s.ID].Loaded
	})
	if !h.tester.HasText("1 轮 · 1 步 · 1.9k tokens") {
		t.Fatalf("悬停 420ms 后应显示极简会话悬停卡摘要，画面上是 %q", h.tester.Texts())
	}
	if h.tester.HasText("轮次") || h.tester.HasText("读缓存 800") || h.tester.HasText("未定价") {
		t.Fatalf("极简会话悬停卡不应出现已删除的冗余字段，画面上是 %q", h.tester.Texts())
	}
}

func TestSidebarSurfaceColorsMatchReference(t *testing.T) {
	cases := []struct {
		name        string
		dark        bool
		wantWindow  s.Color
		wantSidebar s.Color
		wantSurface s.Color
	}{
		{
			name:        "light",
			dark:        false,
			wantWindow:  s.RGB(247, 247, 248),
			wantSidebar: s.RGB(250, 250, 250),
			wantSurface: s.RGB(253, 253, 253),
		},
		{
			name:        "dark",
			dark:        true,
			wantWindow:  s.RGB(32, 32, 32),
			wantSidebar: s.RGB(35, 35, 35),
			wantSurface: s.RGB(29, 29, 29),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := kit.PlumePalette(tc.dark, setdialog.AccentPresets[0].Color, 0.6)
			if p.WindowBg != tc.wantWindow {
				t.Fatalf("windowBg = %+v, want %+v", p.WindowBg, tc.wantWindow)
			}
			if p.Sidebar != tc.wantSidebar {
				t.Fatalf("sidebar (--plume-sidebar) = %+v, want %+v", p.Sidebar, tc.wantSidebar)
			}
			if p.SidebarSurface != tc.wantSurface {
				t.Fatalf("sidebarSurface (.sidebar-surface) = %+v, want %+v", p.SidebarSurface, tc.wantSurface)
			}

			h := newHarness(t)
			h.tester.SetDark(tc.dark)
			h.settle()
			img := h.tester.Image()

			gotTopOuter := img.RGBAAt(12, 20)
			gotSidebar := img.RGBAAt(40, 300)
			gotChat := img.RGBAAt(int(kit.SidebarDefaultWidth)+40, 300)
			match := func(gotR, gotG, gotB uint8, want s.Color) bool {
				return gotR == want.R && gotG == want.G && gotB == want.B
			}
			if !match(gotTopOuter.R, gotTopOuter.G, gotTopOuter.B, tc.wantWindow) {
				t.Fatalf("顶行外圈像素 = %v, want %+v", gotTopOuter, tc.wantWindow)
			}
			if !match(gotSidebar.R, gotSidebar.G, gotSidebar.B, tc.wantWindow) {
				t.Fatalf("外置无框侧栏背景像素应与顶行外圈融为一体 = %v, want %+v", gotSidebar, tc.wantWindow)
			}
			if !match(gotChat.R, gotChat.G, gotChat.B, p.Shell) {
				t.Fatalf("独立悬浮主卡片对话区背景像素 = %v, want %+v", gotChat, p.Shell)
			}
			if tc.dark && gotSidebar.R <= gotChat.R {
				t.Fatalf("深色模式下外圈侧栏应略浅于对话主区：sidebar=%v chat=%v", gotSidebar, gotChat)
			}
			if !tc.dark && gotSidebar.R >= gotChat.R {
				t.Fatalf("浅色模式下外圈侧栏应略深于对话主区：sidebar=%v chat=%v", gotSidebar, gotChat)
			}
		})
	}
}

func TestWindowVibrancySurfaceAndToggle(t *testing.T) {
	if !state.DefaultPreferences().VibrancyEnabled() {
		t.Fatal("默认偏好应启用窗口毛玻璃")
	}

	near := func(a, b uint8) bool {
		if a > b {
			return a-b <= 2
		}
		return b-a <= 2
	}
	premul := func(c s.Color) (r, g, b, a uint8) {
		a = c.A
		r = uint8((uint16(c.R)*uint16(a) + 127) / 255)
		g = uint8((uint16(c.G)*uint16(a) + 127) / 255)
		b = uint8((uint16(c.B)*uint16(a) + 127) / 255)
		return
	}

	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "light", dark: false},
		{name: "dark", dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := kit.PlumePalette(tc.dark, setdialog.AccentPresets[0].Color, 0.6)
			wantTint := p.Shell.Alpha(0.80)
			if tc.dark {
				wantTint = p.WindowBg.Alpha(0.76)
			}
			if p.WindowTint != wantTint {
				t.Fatalf("windowTint = %+v, want %+v", p.WindowTint, wantTint)
			}

			h := newHarness(t)
			h.tester.SetDark(tc.dark)
			h.tester.SetVibrancy(true)
			h.settle()
			img := h.tester.Image()

			wantR, wantG, wantB, wantA := premul(p.WindowTint)
			for _, pt := range []struct {
				label string
				x, y  int
			}{
				{"外置无框侧栏", 40, 300},
				{"顶行外圈", 200, 12},
			} {
				px := img.RGBAAt(pt.x, pt.y)
				if !near(px.R, wantR) || !near(px.G, wantG) || !near(px.B, wantB) || !near(px.A, wantA) {
					t.Fatalf("开启毛玻璃后 %s 像素 = %v, want premul(%d,%d,%d,%d)（不可叠加变深或被实底覆盖）",
						pt.label, px, wantR, wantG, wantB, wantA)
				}
			}

			// 右侧独立悬浮圆角主卡片保持不透明，对话区不透底。
			gotChat := img.RGBAAt(int(kit.SidebarDefaultWidth)+40, 300)
			if gotChat.A != 255 || gotChat.R != p.Shell.R || gotChat.G != p.Shell.G || gotChat.B != p.Shell.B {
				t.Fatalf("开启毛玻璃时对话区仍应保持不透明 shell=%+v, 实际 %v", p.Shell, gotChat)
			}

			// 关闭毛玻璃后外圈立刻回到完全不透明的主题底色。
			h.tester.SetVibrancy(false)
			h.settle()
			offPx := h.tester.Image().RGBAAt(12, 300)
			if offPx.A != 255 || offPx.R != p.WindowBg.R || offPx.G != p.WindowBg.G || offPx.B != p.WindowBg.B {
				t.Fatalf("关闭毛玻璃后外圈应恢复不透明 windowBg=%+v, 实际 %v", p.WindowBg, offPx)
			}
		})
	}

	if runtime.GOOS != "darwin" {
		return
	}

	// macOS 外观设置中的「窗口毛玻璃」开关应同步底层窗口并持久化偏好。
	h := newHarness(t)
	var calls []bool
	h.app.Host.SetVibrancy = func(on bool) {
		calls = append(calls, on)
		h.tester.SetVibrancy(on)
	}
	h.tester.SetVibrancy(true)
	h.app.Settings.SettingsOpen = true
	h.app.Settings.SettingsSection = state.SecAppearance
	h.app.Signals.Notify()
	h.settle()

	findVibrancySwitch := func() ui.Rect {
		for _, info := range h.tester.AccessAll() {
			if info.Role == ui.RoleSwitch && info.Name == "窗口毛玻璃" {
				return info.Bounds
			}
		}
		t.Fatalf("在外观设置中找不到 RoleSwitch「窗口毛玻璃」")
		return ui.Rect{}
	}

	swRect := findVibrancySwitch()
	if swRect.Y > 620 {
		h.app.Settings.SettingsScroll.ScrollTo(0, swRect.Y-360)
		h.settle()
		swRect = findVibrancySwitch()
	}
	h.tester.ClickAt(ui.Point{X: swRect.X + swRect.W/2, Y: swRect.Y + swRect.H/2})
	h.settle()
	if h.app.Prefs.VibrancyEnabled() {
		t.Fatal("点击开关后应关闭窗口毛玻璃")
	}
	if !slices.Equal(calls, []bool{false}) {
		t.Fatalf("setVibrancy 回调 = %v, want [false]", calls)
	}
	waitPref := func(want bool) {
		var lastSaved state.Preferences
		var lastErr error
		if !waitCondition(5*time.Second, 10*time.Millisecond, func() bool {
			lastSaved, lastErr = state.LoadPreferences(h.app.DataDir)
			return lastErr == nil && lastSaved.Vibrancy != nil && lastSaved.VibrancyEnabled() == want
		}) {
			t.Fatalf("preferences.json 未持久化 vibrancy=%v，当前 %+v (err=%v)", want, lastSaved.Vibrancy, lastErr)
		}
	}
	waitPref(false)

	swRect = findVibrancySwitch()
	h.tester.ClickAt(ui.Point{X: swRect.X + swRect.W/2, Y: swRect.Y + swRect.H/2})
	h.settle()
	if !h.app.Prefs.VibrancyEnabled() {
		t.Fatal("再次点击开关后应重新启用窗口毛玻璃")
	}
	if !slices.Equal(calls, []bool{false, true}) {
		t.Fatalf("setVibrancy 回调 = %v, want [false true]", calls)
	}
	waitPref(true)
}

func TestSidebarEmptyProjectHidesPlaceholder(t *testing.T) {
	h := newHarness(t)
	pA := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "alpha", []string{t.TempDir()})
	pB := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "beta", []string{t.TempDir()})
	if pA == nil || pB == nil {
		t.Fatal("创建测试项目失败")
	}
	h.settle()

	if h.tester.HasText("暂无会话") {
		t.Fatalf("空项目不应显示「暂无会话」，画面上是 %q", h.tester.Texts())
	}
	rowA, okA := h.tester.Find("项目 alpha")
	rowBExpanded, okB := h.tester.Find("项目 beta")
	if !okA || !okB {
		t.Fatalf("侧栏应显示两个项目行：okA=%v okB=%v texts=%q", okA, okB, h.tester.Texts())
	}
	// 收起空项目不应改变高度（不额外插入 Gap 或空子容器）。
	if err := h.tester.Click("项目 alpha"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	rowBCollapsed, ok := h.tester.Find("项目 beta")
	if !ok || rowBCollapsed.Y != rowBExpanded.Y {
		t.Fatalf("空项目展开与收起高度应一致：expanded beta.Y=%.1f collapsed beta.Y=%.1f (alpha=%v)", rowBExpanded.Y, rowBCollapsed.Y, rowA)
	}

	// 再次展开并加入一条会话，应显示会话并下推后续项目；归档清空后恢复原高度且不出现「暂无会话」。
	if err := h.tester.Click("项目 alpha"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, err := h.store.CreateInProject(ctx, pA.ID, pA.Path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.Rename(ctx, s.ID, "项目内首条会话"); err != nil {
		t.Fatal(err)
	}
	list, err := h.store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.app.Sessions = list
	h.app.Signals.Notify()
	h.settle()
	if !h.tester.HasText("项目内首条会话") {
		t.Fatalf("项目新增会话后应在侧栏显示，画面上是 %q", h.tester.Texts())
	}
	rowBWithSession, ok := h.tester.Find("项目 beta")
	if !ok || rowBWithSession.Y <= rowBExpanded.Y {
		t.Fatalf("有会话时后续项目应下移：withSession=%.1f empty=%.1f", rowBWithSession.Y, rowBExpanded.Y)
	}

	sidebarsess.SetSessionArchived(&h.app.App, &h.app.sidebar.sessions, s.ID, true)
	h.settle()
	h.tester.Frame()
	if h.tester.HasText("项目内首条会话") || h.tester.HasText("暂无会话") {
		t.Fatalf("清空项目会话后不应显示会话或「暂无会话」，画面上是 %q", h.tester.Texts())
	}
	rowBAfterEmpty, ok := h.tester.Find("项目 beta")
	if !ok || rowBAfterEmpty.Y != rowBExpanded.Y {
		t.Fatalf("清空项目会话后高度应恢复到空项目高度：got=%.1f want=%.1f", rowBAfterEmpty.Y, rowBExpanded.Y)
	}
}
