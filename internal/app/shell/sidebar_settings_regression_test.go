// sidebar_settings_regression_test.go 覆盖 P1-10 进行中分区、默认 created 排序、项目编辑/移除先归档、会话独立模型、移出留目录、归档不停轮、连删后续、已归档分组与日期区间清理回归。
package shell

import (
	"context"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	statewf "plume/internal/app/state/workflow"
	"strings"
	"testing"
	"time"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	chatrun "plume/internal/app/chat/running"
	deskoverlays "plume/internal/app/desktop/overlays"
	setdialog "plume/internal/app/settings/dialog"
	setstorage "plume/internal/app/settings/storage"
	sidebarproj "plume/internal/app/sidebar/projects"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func TestSidebarZeroMsgFilterAndRunningState(t *testing.T) {
	h := newHarness(t)
	now := time.Now().UnixMilli()
	s1 := session.Summary{ID: "s-run-1", Title: "任务一", MessageCount: 2, UpdatedAt: now}
	sEmpty := session.Summary{ID: "s-empty", Title: "", MessageCount: 0, UpdatedAt: now - 5000}
	h.app.Sessions = []session.Summary{s1, sEmpty}

	// 0 消息且无标题的历史会话在侧栏隐藏；有消息或正在运行则保留展示。
	if sidebarsess.ShouldShowSessionInSidebar(&h.app.App, &h.app.sidebar.sessions, sEmpty) {
		t.Fatal("0 消息且无标题的历史会话应在侧栏过滤隐藏")
	}
	if !sidebarsess.ShouldShowSessionInSidebar(&h.app.App, &h.app.sidebar.sessions, s1) {
		t.Fatal("有消息会话应在侧栏展示")
	}
	h.app.Views[sEmpty.ID] = &state.SessionView{Id: sEmpty.ID, Cancel: func() {}}
	if !sidebarsess.ShouldShowSessionInSidebar(&h.app.App, &h.app.sidebar.sessions, sEmpty) {
		t.Fatal("正在运行的空会话应在侧栏展示")
	}
}

func TestProjectDefaultCreatedSortEditRenameRemoveArchivesFirst(t *testing.T) {
	h := newHarness(t)
	if got := (state.Preferences{}).ResolvedProjectSortMode(); got != "created" {
		t.Fatalf("项目默认排序应与旧版一致为 created，got=%q", got)
	}

	dir := t.TempDir()
	proj := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "旧名字", []string{dir})
	sidebarproj.RenameProject(&h.app.App, proj.ID, "新名字")
	if got, _ := h.app.FindProject(proj.ID); got == nil || got.Name != "新名字" {
		t.Fatalf("renameProject 应更新项目名称，got=%+v", got)
	}

	// 启用「归档后收起项目」，归档聊天自动收起项目分组。
	h.app.Prefs.CollapseProjectOnArchive = true
	ctx := context.Background()
	s, err := h.store.CreateInProject(ctx, proj.ID, dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = h.store.Append(ctx, s.ID, llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hi"}}})
	h.app.Sessions = []session.Summary{{ID: s.ID, Title: "hi", ProjectID: proj.ID, CWD: dir, MessageCount: 1}}

	sidebarproj.ArchiveProjectSessions(&h.app.App, &h.app.sidebar.projects, proj.ID)
	if !sidebarsess.IsSectionCollapsed(&h.app.App, state.ProjectKeyPrefix+proj.ID) {
		t.Fatal("开启归档后收起项目时，归档项目聊天后应自动收起该项目分组")
	}

	// 另建一条未归档会话，移除项目时必须先自动归档该聊天再移除项目。
	s2, _ := h.store.CreateInProject(ctx, proj.ID, dir)
	h.app.Sessions = append(h.app.Sessions, session.Summary{ID: s2.ID, Title: "未归档", ProjectID: proj.ID, CWD: dir, MessageCount: 1})
	sidebarproj.RemoveProject(&h.app.App, &h.app.sidebar.projects, proj.ID)
	if p, _ := h.app.FindProject(proj.ID); p != nil {
		t.Fatal("移除后项目不应再存在")
	}
	if got, ok := h.app.FindSession(s2.ID); !ok || !got.Archived {
		t.Fatalf("移除项目前应自动归档原项目未归档聊天，got=%+v ok=%v", got, ok)
	}
}

func TestSessionMoveKeepsCWDBlocksRunningArchiveKeepsRunningAndDeleteDescendants(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	proj := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "Alpha", []string{dir})
	ctx := context.Background()
	sA, _ := h.store.CreateInProject(ctx, proj.ID, dir)
	sB := session.Summary{ID: "child-b", Title: "B", ForkedFrom: sA.ID, MessageCount: 1}
	sC := session.Summary{ID: "child-c", Title: "C", SpawnedFromMeta: &session.SpawnedFromInfo{SessionID: sB.ID}, MessageCount: 1}
	sA.Title = "A"
	sA.MessageCount = 1
	h.app.Sessions = []session.Summary{sA, sB, sC}

	// 1. 运行中会话拒绝移出项目，且归档不取消正在跑的轮次。
	cancelled := false
	h.app.Views[sA.ID] = &state.SessionView{
		Id:     sA.ID,
		Cancel: func() { cancelled = true },
	}
	sidebarproj.MoveSessionToProject(&h.app.App, &h.app.sidebar.projects, sA.ID, "")
	if got, _ := h.app.FindSession(sA.ID); got.ProjectID != proj.ID {
		t.Fatalf("运行中会话应拒绝移出项目，got ProjectID=%q", got.ProjectID)
	}
	sidebarsess.SetSessionArchived(&h.app.App, &h.app.sidebar.sessions, sA.ID, true)
	if cancelled {
		t.Fatal("归档会话不应取消正在运行中的当前轮")
	}

	// 2. 停止后移出项目保留原 CWD 不清空。
	h.app.Views[sA.ID].Cancel = nil
	sidebarsess.SetSessionArchived(&h.app.App, &h.app.sidebar.sessions, sA.ID, false)
	sidebarproj.MoveSessionToProject(&h.app.App, &h.app.sidebar.projects, sA.ID, "")
	gotA, _ := h.app.FindSession(sA.ID)
	if gotA.ProjectID != "" || gotA.CWD != dir {
		t.Fatalf("移出项目应清空 ProjectID 但保留原 CWD：got ProjectID=%q CWD=%q want=%q", gotA.ProjectID, gotA.CWD, dir)
	}

	// 3. 删除确认框递归收集后续派生会话 [B, C]。
	sidebarsess.OpenSessionDeleteConfirm(&h.app.App, &h.app.sidebar.sessions, gotA)
	if h.app.SessionList.ConfirmDelete == nil || len(h.app.SessionList.ConfirmDelete.Descendants) != 2 {
		t.Fatalf("应识别 2 条后续派生会话，got=%+v", h.app.SessionList.ConfirmDelete)
	}
	h.app.SaveSessionDraft(sA.ID, state.SessionDraft{Text: "待删除"})
	h.app.panelCtrl.ActivateScope(statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: sA.ID})
	h.setPanelOpen(true)
	h.app.panelCtrl.PersistScope(sA.ID)
	sidebarsess.ToggleParentSessionCollapsed(&h.app.App, sA.ID)
	sidebarsess.DeleteSession(&h.app.App, &h.app.sidebar.sessions, sA.ID)
	if !h.app.SessionList.PendingDeletes[sA.ID] {
		t.Fatal("删除受理后应先隐藏并停轮，等待数据库确认")
	}
	h.applyUntil("删除提交后释放会话资源", func() bool {
		_, exists := h.app.FindSession(sA.ID)
		return !exists && !h.app.SessionList.PendingDeletes[sA.ID]
	})
	snapA := h.app.panelCtrl.LayoutSnapshot(sA.ID)
	if h.app.HasSessionDraft(sA.ID) || snapA.Open || len(snapA.Tabs) > 0 {
		t.Fatal("删除会话应清理草稿与面板")
	}
	if sidebarsess.IsParentSessionCollapsed(&h.app.App, sA.ID) {
		t.Fatal("删除会话应清理 CollapsedThreads")
	}
}

func TestPerSessionModelAndEffortMemoryRetrySwitchConfirmAndCmdKProject(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	origGlobalModel := h.app.Prefs.Model
	origGlobalEffort := h.app.Prefs.ThinkingEffort

	// 空白页临时选模型与思考档位不改写全局默认。
	h.app.CurrentID = ""
	chatmodelmenu.ChooseModel(&h.app.App, &h.app.chat.modelmenu, 0)
	chatmodelmenu.ChooseThinkingEffortForCurrent(&h.app.App, &h.app.chat.modelmenu, llm.ThinkingHigh)
	if h.app.Prefs.Model != origGlobalModel || h.app.Prefs.ThinkingEffort != origGlobalEffort {
		t.Fatalf("空白页临时选择不应改写全局默认：model=%q/%q effort=%q/%q", h.app.Prefs.Model, origGlobalModel, h.app.Prefs.ThinkingEffort, origGlobalEffort)
	}

	// 按会话独立记忆模型与思考档位，切换会话自动恢复。
	dir := t.TempDir()
	proj := sidebarproj.CreateProject(&h.app.App, &h.app.sidebar.projects, "PlumeRepo", []string{dir})
	s1 := session.Summary{ID: "sess-1", Title: "会话1", ProjectID: proj.ID, Model: h.app.Models[0].Id, ThinkingEffort: string(llm.ThinkingLow), MessageCount: 3}
	s2 := session.Summary{ID: "sess-2", Title: "会话2", ProjectID: proj.ID, Model: h.app.Models[1].Id, ThinkingEffort: string(llm.ThinkingHigh), MessageCount: 2}
	h.app.Sessions = []session.Summary{s1, s2}

	h.app.sessions.OpenSession(s1.ID)
	if m, _ := h.app.ActiveModel(); m.Id != s1.Model || chatmodelmenu.ActiveThinkingEffort(&h.app.App, &h.app.chat.modelmenu) != llm.ThinkingLow {
		t.Fatalf("切到 s1 应恢复独立模型与思考档位：model=%q effort=%q", m.Id, chatmodelmenu.ActiveThinkingEffort(&h.app.App, &h.app.chat.modelmenu))
	}
	h.app.sessions.OpenSession(s2.ID)
	if m, _ := h.app.ActiveModel(); m.Id != s2.Model || chatmodelmenu.ActiveThinkingEffort(&h.app.App, &h.app.chat.modelmenu) != llm.ThinkingHigh {
		t.Fatalf("切到 s2 应恢复独立模型与思考档位：model=%q effort=%q", m.Id, chatmodelmenu.ActiveThinkingEffort(&h.app.App, &h.app.chat.modelmenu))
	}

	// 会话正在连接/等重试时切模型弹确认框。
	h.app.Views[s2.ID] = &state.SessionView{
		Id:       s2.ID,
		Cancel:   func() {},
		Messages: []*state.ChatMessage{{Id: 1, Mine: true, Text: "问"}, {Id: 2, Mine: false, Done: false, Retry: &llm.RetryNotice{Attempt: 1}}},
	}
	chatmodelmenu.ChooseModel(&h.app.App, &h.app.chat.modelmenu, 0)
	if h.app.MainWindow().Confirms.ModelSwitch == nil || h.app.MainWindow().Confirms.ModelSwitch.SessionID != s2.ID {
		t.Fatalf("等待重试时切模型应弹出确认框，got=%+v", h.app.MainWindow().Confirms.ModelSwitch)
	}

	// Cmd+K 副标题显示所属项目名。
	entries := deskoverlays.CmdKEntries(&h.app.App, &h.app.desktop.overlays, locales.In("zh-Hans"), "会话1")
	foundProjSub := false
	for _, e := range entries {
		if e.ID == "sess-"+s1.ID && strings.Contains(e.Subtitle, "PlumeRepo") {
			foundProjSub = true
		}
	}
	if !foundProjSub {
		t.Fatalf("Cmd+K 会话条目副标题应包含所属项目 PlumeRepo，got=%+v", entries)
	}
}

func TestSettings5GroupsArchivedGroupingAndDateRangePurge(t *testing.T) {
	h := newHarness(t)
	if len(setdialog.SettingsNavGroups) != 5 {
		t.Fatalf("设置导航应对齐 Electron 为 5 组（basic/agent/vcs/data/about），got=%d", len(setdialog.SettingsNavGroups))
	}
	wantGroups := []string{"basic", "agent", "vcs", "data", "about"}
	for i, wantID := range wantGroups {
		if setdialog.SettingsNavGroups[i].ID != wantID {
			t.Fatalf("设置导航第 %d 组应为 %q，got=%q", i, wantID, setdialog.SettingsNavGroups[i].ID)
		}
	}
	totalSections := 0
	found := map[state.SettingsSectionID]bool{}
	for _, g := range setdialog.SettingsNavGroups {
		totalSections += len(g.Items)
		for _, item := range g.Items {
			found[item.ID] = true
		}
	}
	for _, wantSec := range []state.SettingsSectionID{
		state.SecReading, state.SecMotion, state.SecStreaming, state.SecDefaultModels, state.SecPersonalization, state.SecMemory,
		state.SecAgents, state.SecCommands, state.SecHooks, state.SecWebSearch, state.SecIndex, state.SecBrowser, state.SecPlugins,
		state.SecScripts, state.SecWorktree, state.SecHosting, state.SecUsage,
	} {
		if !found[wantSec] {
			t.Fatalf("设置导航缺少章节 %q", wantSec)
		}
	}
	if totalSections != 23 {
		t.Fatalf("设置导航应完整包含 23 个静态章节，got=%d", totalSections)
	}

	ctx := context.Background()
	sIn, _ := h.store.Create(ctx)
	sOut, _ := h.store.Create(ctx)
	// 把 sIn 的 updated_at 设在今日，sOut 设在 2020-01-01。
	oldMs := time.Date(2020, 1, 1, 12, 0, 0, 0, time.Local).UnixMilli()
	idsBefore, err := h.store.PurgeBetweenIDs(ctx, oldMs-1000, oldMs+1000)
	if err != nil || len(idsBefore) != 0 {
		t.Fatalf("空区间清理应返回 0 条：ids=%v err=%v", idsBefore, err)
	}
	today := time.Now().In(time.Local).Format("2006-01-02")
	h.app.Settings.StorageDateStart = "bad-date"
	h.app.Settings.StorageDateEnd = today
	setstorage.PurgeSessionsInDateRange(&h.app.App, &h.app.settings.storage)
	if h.app.Settings.StorageDateErr == "" {
		t.Fatal("非法日期区间应设置内联错误提示")
	}

	h.app.Settings.StorageDateStart = today
	h.app.Settings.StorageDateEnd = today
	setstorage.PurgeSessionsInDateRange(&h.app.App, &h.app.settings.storage)
	h.applyUntil("区间清理完成", func() bool { return !h.app.Settings.StorageRangeBusy })
	remaining, err := h.store.List(ctx)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("今日区间应清理新建的 sIn/sOut，remaining=%d err=%v (sIn=%s sOut=%s)", len(remaining), err, sIn.ID, sOut.ID)
	}
}

func TestPushRateSampleCollapsesIdleFrames(t *testing.T) {
	t0 := time.Unix(1000, 0)
	var samples []state.RateSample
	samples = chatrun.PushRateSample(samples, t0, 10)
	// 500ms 间插入 30 帧同字数空转采样后，再收到新字，不应把基线时间戳错移到新字前夕。
	for i := 1; i <= 30; i++ {
		samples = chatrun.PushRateSample(samples, t0.Add(time.Duration(i)*16*time.Millisecond), 10)
	}
	if len(samples) > 2 {
		t.Fatalf("空闲重复采样应原地折叠而非堆叠，got len=%d", len(samples))
	}
	samples = chatrun.PushRateSample(samples, t0.Add(500*time.Millisecond), 20)
	if len(samples) != 2 || !samples[0].At.Equal(t0) || samples[0].Chars != 10 {
		t.Fatalf("新字到达后应保留真实起始基线样本，got=%+v", samples)
	}
}
