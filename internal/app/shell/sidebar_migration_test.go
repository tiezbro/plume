// sidebar_migration_test.go 覆盖侧栏对齐旧版迁移的全部无头回归用例：
// 后续会话行首折叠与持久化、项目分页、排序菜单、会话菜单顺序与 Toast、删除确认框、项目悬停卡、键盘菜单触发与拖拽胶囊。
package shell

import (
	"context"
	"fmt"
	"plume/internal/app/state"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func TestSidebarMigrationFollowUpsFoldPersistAndCleanup(t *testing.T) {
	h := newHarness(t)
	now := time.Now().UnixMilli()
	parent := seedTestSession(t, h, "父会话主题", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "start"}}, Timestamp: now - 5000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "ok"}}, StopReason: llm.StopDone, Timestamp: now - 4000},
	})
	child := session.Summary{
		ID:           "child-followup-1",
		Title:        "衍生后续会话",
		ForkedFrom:   parent.ID,
		MessageCount: 2,
		CreatedAt:    now - 3000,
		UpdatedAt:    now - 2000,
	}
	h.app.Sessions = append(h.app.Sessions, child)
	h.app.Signals.Notify()
	h.settle()

	// 默认展开，可见后续会话且不显示折起条数胶囊。
	if !h.tester.HasText("衍生后续会话") {
		t.Fatal("默认展开态应展示后续会话")
	}

	// 悬停父行：出现行首折叠按钮（aria 标签带标题），点击折叠。
	parentRow := findSidebarSessionRow(t, h, "父会话主题")
	h.tester.MoveTo(ui.Point{X: parentRow.X + 24, Y: parentRow.Y + parentRow.H/2})
	h.settle()
	foldBtn, ok := h.tester.AccessByRole(ui.RoleButton, "收起「父会话主题」的后续会话")
	if !ok {
		t.Fatalf("悬停有后续会话的父行应显示行首折叠按钮，画面上是 %q", h.tester.Texts())
	}
	h.tester.ClickAt(ui.Point{X: foldBtn.Bounds.X + foldBtn.Bounds.W/2, Y: foldBtn.Bounds.Y + foldBtn.Bounds.H/2})
	h.settle()

	if !sidebarsess.IsParentSessionCollapsed(&h.app.App, parent.ID) {
		t.Fatal("点击行首折叠按钮后父会话应记录为折起")
	}
	// 移开鼠标后应隐藏后续会话并显示折起条数 "1"。
	h.tester.MoveTo(ui.Point{X: 800, Y: 300})
	h.settle()
	if h.tester.HasText("衍生后续会话") {
		t.Fatal("折起后不应显示后续会话")
	}
	if !h.tester.HasText("1") {
		t.Fatalf("折起后应显示条数胶囊 1，画面上是 %q", h.tester.Texts())
	}

	// 验证折叠状态持久化落盘并在重启加载后保持。
	h.app.RT.Data.PrefsWriter.Close()
	reloaded, err := state.LoadPreferences(h.app.DataDir)
	if err != nil {
		t.Fatalf("重新加载 preferences 失败: %v", err)
	}
	found := false
	for _, id := range reloaded.CollapsedThreads {
		if id == parent.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("CollapsedThreads 应持久化 %q，实际=%v", parent.ID, reloaded.CollapsedThreads)
	}

	// 删除父会话时自动清理持久化记录。
	sidebarsess.DeleteSession(&h.app.App, &h.app.sidebar.sessions, parent.ID)
	if !h.app.SessionList.PendingDeletes[parent.ID] {
		t.Fatal("删除受理后应先隐藏并停轮，等待数据库确认")
	}
	h.applyUntil("删除提交后释放会话资源", func() bool {
		_, exists := h.app.FindSession(parent.ID)
		return !exists && !h.app.SessionList.PendingDeletes[parent.ID]
	})
	if sidebarsess.IsParentSessionCollapsed(&h.app.App, parent.ID) {
		t.Fatal("删除父会话后应清理 CollapsedThreads 记录")
	}
}

func TestSidebarMigrationProjectPagination(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	proj := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "分页项目", []string{dir})
	now := time.Now().UnixMilli()
	var list []session.Summary
	for i := 1; i <= 12; i++ {
		list = append(list, session.Summary{
			ID:           fmt.Sprintf("pg-sess-%02d", i),
			Title:        fmt.Sprintf("分页会话 %02d", i),
			ProjectID:    proj.ID,
			CWD:          dir,
			MessageCount: 2,
			CreatedAt:    now - int64(i)*1000,
			UpdatedAt:    now - int64(i)*1000,
		})
	}
	h.app.Sessions = list
	h.app.Signals.Notify()
	h.settle()

	// 初始显示 5 条 + 「展开显示（7）」，无「收起」。
	if !h.tester.HasText("分页会话 05") || h.tester.HasText("分页会话 06") {
		t.Fatalf("项目初始应只展示 5 条会话，画面上是 %q", h.tester.Texts())
	}
	moreBtn, ok := h.tester.Find("展开显示（7）")
	if !ok {
		t.Fatalf("缺少「展开显示（7）」，画面上是 %q", h.tester.Texts())
	}
	if _, hasCol := h.tester.AccessByRole(ui.RoleButton, "收起"); hasCol {
		t.Fatal("仅显示首批 5 条时不应出现「收起」按钮")
	}

	// 第一次点击展开：显示 10 条 + 「展开显示（2）」与「收起」并排。
	h.tester.ClickAt(ui.Point{X: moreBtn.X + moreBtn.W/2, Y: moreBtn.Y + moreBtn.H/2})
	h.settle()
	if !h.tester.HasText("分页会话 10") || h.tester.HasText("分页会话 11") {
		t.Fatalf("首次展开后应显示 10 条，画面上是 %q", h.tester.Texts())
	}
	more2, ok := h.tester.Find("展开显示（2）")
	if !ok || !h.tester.HasText("收起") {
		t.Fatalf("中间页应同时显示「展开显示（2）」与「收起」，画面上是 %q", h.tester.Texts())
	}

	// 第二次点击展开：显示全部 12 条 + 仅「收起」。
	h.tester.ClickAt(ui.Point{X: more2.X + more2.W/2, Y: more2.Y + more2.H/2})
	h.settle()
	if !h.tester.HasText("分页会话 12") {
		t.Fatal("第二次展开后应显示全部 12 条")
	}
	if h.tester.HasText("展开显示") {
		t.Fatal("全部展示后不应再出现「展开显示」")
	}
	colBtn, ok := h.tester.AccessByRole(ui.RoleButton, "收起")
	if !ok {
		t.Fatal("全部展示后应显示「收起」按钮")
	}

	// 点击收起回到 5 条。
	h.tester.ClickAt(ui.Point{X: colBtn.Bounds.X + colBtn.Bounds.W/2, Y: colBtn.Bounds.Y + colBtn.Bounds.H/2})
	h.settle()
	if h.tester.HasText("分页会话 06") || !h.tester.HasText("展开显示（7）") {
		t.Fatalf("点击收起后应回到 5 条并恢复「展开显示（7）」，画面上是 %q", h.tester.Texts())
	}
}

func TestSidebarMigrationSectionCountSortMenuAndExpandOnNewChat(t *testing.T) {
	h := newHarness(t)
	d1, d2 := t.TempDir(), t.TempDir()
	p1 := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "项目一", []string{d1})
	p2 := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "项目二", []string{d2})
	now := time.Now().UnixMilli()
	// 2 个项目但一共 5 条会话：折起「项目」分区时应显示项目数 2 而非会话数 5。
	for i := 0; i < 5; i++ {
		pid := p1.ID
		dir := d1
		if i >= 3 {
			pid = p2.ID
			dir = d2
		}
		h.app.Sessions = append(h.app.Sessions, session.Summary{
			ID: fmt.Sprintf("cnt-%d", i), Title: fmt.Sprintf("S%d", i),
			ProjectID: pid, CWD: dir, MessageCount: 2, CreatedAt: now - int64(i)*1000, UpdatedAt: now - int64(i)*1000,
		})
	}
	sidebarsess.ToggleSectionCollapsed(&h.app.App, state.SectionKeyProjects)
	h.settle()
	if !h.tester.HasText("2") {
		t.Fatalf("折起「项目」分区应显示项目数 2，画面上是 %q", h.tester.Texts())
	}
	sidebarsess.ToggleSectionCollapsed(&h.app.App, state.SectionKeyProjects)
	h.settle()

	// 排序菜单：含「排序方式」，三项顺序 手动排序 / 最近更新 / 最近创建，且仅有一项「收起全部项目」。
	h.app.SessionList.ProjectSortMenuOpen = true
	h.app.Signals.Notify()
	h.settle()
	lbl, okLbl := h.tester.Find("排序方式")
	mMan, okMan := h.tester.Find("手动排序")
	mUpd, okUpd := h.tester.Find("最近更新")
	mCre, okCre := h.tester.Find("最近创建")
	if !okLbl || !okMan || !okUpd || !okCre {
		t.Fatalf("排序菜单文案不完整，画面上是 %q", h.tester.Texts())
	}
	if !(lbl.Y < mMan.Y && mMan.Y < mUpd.Y && mUpd.Y < mCre.Y) {
		t.Fatalf("排序菜单顺序错误：label=%.1f manual=%.1f updated=%.1f created=%.1f", lbl.Y, mMan.Y, mUpd.Y, mCre.Y)
	}
	if !h.tester.HasText("收起全部项目") || h.tester.HasText("展开全部项目") {
		t.Fatalf("有项目展开时排序菜单应只显示「收起全部项目」，画面上是 %q", h.tester.Texts())
	}
	sidebarproj.SetAllProjectsCollapsed(&h.app.App, true)
	h.settle()
	if !h.tester.HasText("展开全部项目") || h.tester.HasText("收起全部项目") {
		t.Fatalf("项目全部折起时排序菜单应只显示「展开全部项目」，画面上是 %q", h.tester.Texts())
	}
	h.app.SessionList.ProjectSortMenuOpen = false
	h.app.Signals.Notify()

	// 在折起的项目里新建会话会自动展开该项目。
	sidebarproj.NewChatInProject(&h.app.App, &h.app.sidebar.projects, p1.ID)
	if sidebarsess.IsSectionCollapsed(&h.app.App, state.ProjectKeyPrefix+p1.ID) {
		t.Fatal("在折起的项目里新建会话应自动展开该项目")
	}
}

func TestSidebarMigrationMenuOrderRunningDisabledToastsAndDeleteDialog(t *testing.T) {
	h := newHarness(t)
	now := time.Now().UnixMilli()
	s := seedTestSession(t, h, "菜单与删除测试", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}, Timestamp: now - 3000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "ok"}}, StopReason: llm.StopDone, Timestamp: now - 2000},
	})
	child := session.Summary{
		ID: "del-child-1", Title: "嵌套子会话", ForkedFrom: s.ID, MessageCount: 1, CreatedAt: now - 1000, UpdatedAt: now - 1000,
	}
	h.app.Sessions = append(h.app.Sessions, child)
	h.app.Signals.Notify()
	h.settle()

	// 1. 右键打开菜单并核对顺序：置顶 < 重命名 < 归档 < 标记为未读 < 项目 < 打开方式 < 导出为 SQLite < 导出为 Markdown < 复制会话 ID < 删除。
	row := findSidebarSessionRow(t, h, "菜单与删除测试")
	h.tester.RightClickAt(ui.Point{X: row.X + 24, Y: row.Y + row.H/2})
	h.settle()
	ordered := []string{"置顶", "重命名", "归档", "标记为未读", "项目", "打开方式", "导出为 SQLite", "导出为 Markdown", "复制会话 ID", "删除"}
	var prevY float32 = -1
	for _, label := range ordered {
		item, ok := h.tester.AccessByRole(ui.RoleMenuItem, label)
		if !ok {
			t.Fatalf("菜单缺少项 %q，画面上是 %q", label, h.tester.Texts())
		}
		if item.Bounds.Y <= prevY {
			t.Fatalf("菜单项 %q 顺序错误（Y=%.1f <= %.1f）", label, item.Bounds.Y, prevY)
		}
		prevY = item.Bounds.Y
	}
	h.app.CloseSessionMenu()
	h.app.Signals.Notify()
	h.settle()

	// 2. 运行中会话的「项目」菜单项置灰不可点。
	h.app.Views[s.ID] = &state.SessionView{Id: s.ID, Cancel: func() {}}
	h.app.Signals.Notify()
	h.tester.RightClickAt(ui.Point{X: row.X + 24, Y: row.Y + row.H/2})
	h.settle()
	projItem, ok := h.tester.AccessByRole(ui.RoleMenuItem, "项目")
	if !ok || !projItem.Disabled {
		t.Fatalf("运行中会话的「项目」项应置灰禁用，got ok=%v disabled=%v texts=%q", ok, projItem.Disabled, h.tester.Texts())
	}
	h.app.Views[s.ID].Cancel = nil
	h.app.CloseSessionMenu()
	h.app.Signals.Notify()

	// 3. 置顶 / 标为未读成功后弹提示条。
	sidebarsess.SetSessionPinned(&h.app.App, &h.app.sidebar.sessions, s.ID, true)
	h.applyUntil("置顶成功提示条", func() bool {
		return len(h.app.PendingToasts) > 0
	})
	if !h.tester.HasText("已置顶会话") {
		t.Fatalf("置顶会话应弹「已置顶会话」提示条，画面上是 %q", h.tester.Texts())
	}
	sidebarsess.SetSessionUnreadWithToast(&h.app.App, &h.app.sidebar.sessions, s.ID, true, true)
	h.applyUntil("标为未读成功提示条", func() bool {
		return len(h.app.PendingToasts) > 0
	})
	if !h.tester.HasText("已标记为未读") {
		t.Fatalf("标为未读应弹「已标记为未读」提示条，画面上是 %q", h.tester.Texts())
	}

	// 4. 删除确认框：有 1 个后续会话时显示嵌套说明与「删除此会话」「删除 2 个会话」两个按钮。
	sNow, _ := h.app.FindSession(s.ID)
	sidebarsess.OpenSessionDeleteConfirm(&h.app.App, &h.app.sidebar.sessions, sNow)
	h.settle()
	if !h.tester.HasText("它下面嵌套着 1 个会话。只删这一个的话，它们会留下，成为独立的会话。") {
		t.Fatalf("删除确认框缺少嵌套后续会话说明，画面上是 %q", h.tester.Texts())
	}
	if !h.tester.HasText("删除此会话") || !h.tester.HasText("删除 2 个会话") {
		t.Fatalf("删除确认框按钮文案不对，画面上是 %q", h.tester.Texts())
	}
}

func TestSidebarMigrationProjectCardDismissAndKeyboardContextMenu(t *testing.T) {
	h := newHarness(t)
	d1, d2 := t.TempDir(), t.TempDir()
	proj := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "悬停项目", []string{d1, d2})
	ctx := context.Background()
	s, err := h.store.CreateInProject(ctx, proj.ID, d1)
	if err != nil {
		t.Fatal(err)
	}
	_ = h.store.Append(ctx, s.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hello"}}})
	s, _ = h.store.Rename(ctx, s.ID, "键盘菜单会话")
	list, _ := h.store.List(ctx)
	h.app.Sessions = list
	h.app.Signals.Notify()
	h.settle()

	// 1. 项目悬停卡：悬停 420ms 显示项目名、会话数与全部源文件夹路径。
	projRow, ok := h.tester.Find("悬停项目")
	if !ok {
		t.Fatal("找不到项目行")
	}
	h.tester.MoveTo(ui.Point{X: projRow.X + 24, Y: projRow.Y + projRow.H/2})
	h.tester.Advance(500 * time.Millisecond)
	h.tester.Frame()
	if !h.tester.HasText("1 个聊天") || !h.tester.HasText(d1) || !h.tester.HasText(d2) {
		t.Fatalf("项目悬停卡应显示会话数与全部源目录，画面上是 %q", h.tester.Texts())
	}

	// 等悬停卡入场弹簧过渡完全收敛（1s）后，再推进 1 秒时钟不应存在 60 FPS 持续空转帧循环（旧 guardLoop 会飙出 ~63 帧）。
	h.tester.Advance(time.Second)
	beforeFrames := h.tester.Stats().Frames
	h.tester.Advance(time.Second)
	if delta := h.tester.Stats().Frames - beforeFrames; delta > 4 {
		t.Fatalf("侧栏悬停卡静态展示期不应维持 60 FPS 空转：1s 内帧数=%d", delta)
	}

	// 窗口失焦（与 desktop.go win.OnBlur 一致触发 DomainOverlays 通知）立即收起悬停卡。
	focused := false
	h.app.Host.IsWindowFocused = func() bool { return focused }
	h.app.Signals.Notify(kit.DomainOverlays)
	h.tester.Frame()
	if h.tester.HasText("1 个聊天") {
		t.Fatal("窗口失焦时悬停卡应立即收起")
	}
	focused = true
	h.app.Signals.Notify(kit.DomainOverlays)

	// 2. 聚焦会话行按 Shift+F10 打开会话菜单。
	sessRow := findSidebarSessionRow(t, h, "键盘菜单会话")
	h.tester.ClickAt(ui.Point{X: sessRow.X + 24, Y: sessRow.Y + sessRow.H/2})
	h.settle()
	h.tester.Key(ui.Shift, ui.KeyF10)
	h.settle()
	if h.app.SessionList.Menu == nil || h.app.SessionList.Menu.SessionID != s.ID {
		t.Fatalf("聚焦会话行按 Shift+F10 应打开会话菜单，menu=%+v", h.app.SessionList.Menu)
	}
	h.app.CloseSessionMenu()
}

func TestSidebarMigrationProjectCollapseSmoothFlowAnimation(t *testing.T) {
	h := newHarness(t)
	d1, d2 := t.TempDir(), t.TempDir()
	p1 := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "折叠动效项目A", []string{d1})
	_ = sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "折叠动效项目B", []string{d2})
	now := time.Now().UnixMilli()
	for i := 0; i < 4; i++ {
		h.app.Sessions = append(h.app.Sessions, session.Summary{
			ID: fmt.Sprintf("anim-a-%d", i), Title: fmt.Sprintf("动效会话%d", i),
			ProjectID: p1.ID, CWD: d1, MessageCount: 2,
			CreatedAt: now - int64(i)*1000, UpdatedAt: now - int64(i)*1000,
		})
	}
	h.app.Signals.Notify()
	h.settle()

	bOpen, ok := h.tester.Find("折叠动效项目B")
	if !ok {
		t.Fatal("找不到项目 B")
	}

	// 收起项目 A：在 100ms 中间帧时，项目 B 应处于展开位与完全收起位之间（实时流式上移，不是瞬间跳变）。
	sidebarsess.ToggleSectionCollapsed(&h.app.App, state.ProjectKeyPrefix+p1.ID)
	h.tester.Frame()
	h.tester.Advance(100 * time.Millisecond)
	h.tester.Frame()
	bMidClose, ok := h.tester.Find("折叠动效项目B")
	if !ok {
		t.Fatal("收起动画中途找不到项目 B")
	}
	h.tester.Advance(300 * time.Millisecond)
	h.tester.Frame()
	bClosed, ok := h.tester.Find("折叠动效项目B")
	if !ok {
		t.Fatal("收起完成后找不到项目 B")
	}
	if !(bClosed.Y < bMidClose.Y && bMidClose.Y < bOpen.Y) {
		t.Fatalf("收起项目 A 时项目 B 应平滑流式上移：openY=%.1f midY=%.1f closedY=%.1f", bOpen.Y, bMidClose.Y, bClosed.Y)
	}

	// 重新展开项目 A：在 100ms 中间帧时，项目 B 应平滑向下推开，最终回到原展开位。
	sidebarsess.ToggleSectionCollapsed(&h.app.App, state.ProjectKeyPrefix+p1.ID)
	h.tester.Frame()
	h.tester.Advance(100 * time.Millisecond)
	h.tester.Frame()
	bMidOpen, ok := h.tester.Find("折叠动效项目B")
	if !ok {
		t.Fatal("展开动画中途找不到项目 B")
	}
	h.tester.Advance(300 * time.Millisecond)
	h.tester.Frame()
	bReopened, ok := h.tester.Find("折叠动效项目B")
	if !ok {
		t.Fatal("展开完成后找不到项目 B")
	}
	if !(bClosed.Y < bMidOpen.Y && bMidOpen.Y < bReopened.Y) {
		t.Fatalf("展开项目 A 时项目 B 应平滑流式下推：closedY=%.1f midY=%.1f openY=%.1f", bClosed.Y, bMidOpen.Y, bReopened.Y)
	}
	assertNear(t, "重新展开后项目 B 应回到原展开位置", bReopened.Y, bOpen.Y)
}
