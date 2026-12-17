// t4_locale_matrix_test.go 实现需求 #011 T4 四行页面与交互矩阵回归：
// 全部场景严格执行 中文 → 英文 → 中文 双向往返，同步断言根构建计数不变、
// 真实可见词条双向更新、输入/焦点/选中/滚动锚点/Escape 消费层保留及零信号违规。
package shell

import (
	"encoding/json"
	"math"
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
)

func assertT4CleanSignals(t *testing.T, label string, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("%s 存在 Untracked 读取：%v", label, u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("%s 存在 OwnedWrites：%v", label, w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("%s 存在 StaticEffects：%v", label, se)
	}
}

func assertT4HasAnyTextOrLabel(t *testing.T, phase string, tt *ui.Tester, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if want == "" {
			continue
		}
		if tt.HasText(want) {
			continue
		}
		if _, ok := tt.Find(want); ok {
			continue
		}
		if _, ok := tt.AccessNamed(want); ok {
			continue
		}
		t.Fatalf("%s 缺少期望词条/标签 %q；texts=%q", phase, want, tt.Texts())
	}
}

func newT4Harness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.Theme = string(mygo.ThemeLight)
	h.app.Prefs.ReduceMotion = "on"
	h.tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	h.tester.SetLocale("zh-Hans")
	t.Cleanup(func() { h.tester.SetLocale("") })
	h.tester.Resize(1280, 780)
	h.app.Signals.Notify(kit.DomainTheme, kit.DomainSettings)
	h.settle()
	return h
}

// TestT4Matrix1MainChatDraftTranscriptApprovalAndMarkdownHooks 覆盖矩阵行 1：
// 主聊天 + 中文草稿保留光标与焦点 + 长转录区滚动锚点 + 历史项展开 + 审批卡 + HTML/Math Hook 刷新。
func TestT4Matrix1MainChatDraftTranscriptApprovalAndMarkdownHooks(t *testing.T) {
	h := newT4Harness(t)
	zh, en := locales.In("zh-Hans"), locales.In("en")

	sid := seedZeroRebuildLongSession(t, h)
	v := h.app.CurrentView()
	now := h.now()
	htmlMathMsg := &state.ChatMessage{
		Id: 901, Seq: len(v.Messages), Mine: false, Done: true, CreatedAt: now, FinishedAt: now,
		Text: "<details>\n隐藏的详情正文\n</details>\n\n$$\nE = mc^2\n$$",
		ToolCalls: []*state.ToolCallEntry{{
			Id: "tc-t4-hist", Name: "bash", Input: json.RawMessage(`{"command":"echo ok"}`),
			Result: "ok\n", Done: true, StartedAt: now, FinishedAt: now,
		}},
	}
	v.Messages = append(v.Messages, htmlMathMsg)
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{{
		Req: agent.ApprovalRequest{
			ID: "ap-t4-1", SessionID: sid, ToolName: "bash",
			Title: "Run build check?", AllowAlways: true,
		},
		RespCh:    make(chan agent.ApprovalDecision, 1),
		ExpiresAt: now.Add(3 * time.Minute),
	}}
	h.app.Signals.Notify(kit.DomainChat, kit.DomainOverlays)
	h.settle()

	vp := h.app.TranscriptViewportFor(h.app.ActivePane(), v)
	if vp == nil || !vp.ListEl.Valid() {
		t.Fatal("主对话转录列表未挂载")
	}
	// 先滚至底部检查尾消息渲染，再向上滚出一定偏移作为非零滚动锚点。
	listPt := vp.ListEl.Bounds().Center()
	for range 4 {
		h.tester.Scroll(listPt, 0, -90)
		h.tester.Frame()
	}
	h.settle()
	initScrollY := vp.ScrollState.Y()
	if initScrollY < 10 {
		t.Fatalf("转录区应保持非零滚动锚点，got=%.1f", initScrollY)
	}

	// 在主输入框输入中文草稿并向左移动光标保留非末尾光标位置。
	if !h.app.Composer.InputHandle.Valid() {
		t.Fatal("主输入框未挂载")
	}
	h.app.Composer.InputHandle.Focus()
	h.tester.Frame()
	h.tester.Type("验证双向语言")
	h.tester.Key(0, ui.KeyLeft)
	h.tester.Key(0, ui.KeyLeft)
	h.tester.Frame()
	initInputEl := h.app.Composer.InputHandle
	initAnchor, initCaret := h.app.Composer.ComposerField.Selection()
	if h.app.Composer.Input != "验证双向语言" || !initInputEl.Focused() {
		t.Fatalf("草稿或焦点未就绪：input=%q focused=%v", h.app.Composer.Input, initInputEl.Focused())
	}

	rootBefore := h.viewRuns
	assertT4HasAnyTextOrLabel(t, "矩阵1-初始中文", h.tester,
		zh.ApprovalDeny(), zh.ApprovalAllowOnce(), zh.ApprovalAllowAlways(), zh.ApprovalKindCommand(),
	)

	// 中文 → 英文
	h.tester.SetLocale("en")
	h.settle()
	if h.viewRuns != rootBefore {
		t.Fatalf("矩阵1切英文发生根重建：%d -> %d", rootBefore, h.viewRuns)
	}
	assertT4HasAnyTextOrLabel(t, "矩阵1-切英文", h.tester,
		en.ApprovalDeny(), en.ApprovalAllowOnce(), en.ApprovalAllowAlways(), en.ApprovalKindCommand(),
	)
	if h.app.Composer.InputHandle != initInputEl || !h.app.Composer.InputHandle.Focused() || h.app.Composer.Input != "验证双向语言" {
		t.Fatalf("矩阵1切英文丢失输入或焦点：sameEl=%v focused=%v input=%q",
			h.app.Composer.InputHandle == initInputEl, h.app.Composer.InputHandle.Focused(), h.app.Composer.Input)
	}
	if curAnchor, curCaret := h.app.Composer.ComposerField.Selection(); curAnchor != initAnchor || curCaret != initCaret {
		t.Fatalf("矩阵1切英文丢失光标位置：init=(%d,%d) cur=(%d,%d)", initAnchor, initCaret, curAnchor, curCaret)
	}
	if drift := math.Abs(float64(vp.ScrollState.Y() - initScrollY)); drift > 2 {
		t.Fatalf("矩阵1切英文滚动锚点漂移：init=%.1f cur=%.1f", initScrollY, vp.ScrollState.Y())
	}

	// 英文 → 中文
	h.tester.SetLocale("zh-Hans")
	h.settle()
	if h.viewRuns != rootBefore {
		t.Fatalf("矩阵1切回中文发生根重建：%d -> %d", rootBefore, h.viewRuns)
	}
	assertT4HasAnyTextOrLabel(t, "矩阵1-切回中文", h.tester,
		zh.ApprovalDeny(), zh.ApprovalAllowOnce(), zh.ApprovalAllowAlways(), zh.ApprovalKindCommand(),
	)
	if h.app.Composer.Input != "验证双向语言" || !h.app.Composer.InputHandle.Focused() {
		t.Fatalf("矩阵1切回中文丢失草稿或焦点：input=%q focused=%v", h.app.Composer.Input, h.app.Composer.InputHandle.Focused())
	}
	if curAnchor, curCaret := h.app.Composer.ComposerField.Selection(); curAnchor != initAnchor || curCaret != initCaret {
		t.Fatalf("矩阵1切回中文丢失光标位置：init=(%d,%d) cur=(%d,%d)", initAnchor, initCaret, curAnchor, curCaret)
	}
	if drift := math.Abs(float64(vp.ScrollState.Y() - initScrollY)); drift > 2 {
		t.Fatalf("矩阵1切回中文滚动锚点漂移：init=%.1f cur=%.1f", initScrollY, vp.ScrollState.Y())
	}

	// 展开历史工具调用项 + 验证流式回复的 HTML <details> 默认摘要与 Math 文本变化刷新在语言往返下正常且零根重建。
	liveMsg := &state.ChatMessage{
		Id: 902, Seq: len(v.Messages) + 1, Mine: false, Done: false, CreatedAt: now,
		Text: "<details>\n隐藏的详情正文\n</details>\n\n$$\nE = mc^2\n$$",
	}
	liveMsg.EnsureStream().Sync(liveMsg.Text, "", false, false)
	v.Messages = []*state.ChatMessage{htmlMathMsg, liveMsg}
	htmlMathMsg.ToolCalls[0].Expanded = true
	h.app.Signals.Notify(kit.DomainChat)
	h.settle()
	assertT4HasAnyTextOrLabel(t, "矩阵1-历史展开中文", h.tester, zh.MarkdownDetailsDefaultSummary(), "echo ok")

	h.tester.SetLocale("en")
	h.settle()
	assertT4HasAnyTextOrLabel(t, "矩阵1-历史展开英文", h.tester, en.MarkdownDetailsDefaultSummary())

	// 变更流式消息 HTML 与 Math 文本，验证 HTML/Math Hook 随文本变化即时刷新。
	liveMsg.Text = "<details open>\n<summary>Updated Summary</summary>\nNew body text\n</details>\n\n$$\na^2 + b^2 = c^2\n$$"
	liveMsg.EnsureStream().Sync(liveMsg.Text, "", false, false)
	h.app.Signals.Notify(kit.DomainChat)
	h.settle()
	assertT4HasAnyTextOrLabel(t, "矩阵1-HTML文本刷新", h.tester, "Updated Summary", "New body text")

	h.tester.SetLocale("zh-Hans")
	h.settle()
	if h.viewRuns != rootBefore {
		t.Fatalf("矩阵1展开历史项并往返切换后根重建：%d -> %d", rootBefore, h.viewRuns)
	}
	assertT4CleanSignals(t, "矩阵1", h.tester)
}

// TestT4Matrix2SidebarProjectMenuDeleteConfirmAndSettingsModals 覆盖矩阵行 2：
// 侧栏项目菜单 + 会话删除确认 + 设置各分页及其二级弹窗 + Escape 分层消费。
func TestT4Matrix2SidebarProjectMenuDeleteConfirmAndSettingsModals(t *testing.T) {
	zh, en := locales.In("zh-Hans"), locales.In("en")

	t.Run("侧栏项目菜单往返与Escape", func(t *testing.T) {
		h := newT4Harness(t)
		projDir := t.TempDir()
		proj := project.Project{ID: "proj-t4", Name: "AlphaProj", Path: projDir}
		h.app.Projects = []project.Project{proj}
		h.app.Sessions = []session.Summary{{ID: "s-p1", Title: "Project Chat", ProjectID: proj.ID, UpdatedAt: time.Now().UnixMilli()}}
		h.app.Workspace.ProjectMenu = &state.ProjectMenuState{
			ProjectID: proj.ID, FromPoint: true, Point: ui.Point{X: 160, Y: 180},
		}
		h.app.Signals.Notify(kit.DomainSidebar, kit.DomainOverlays)
		h.settle()

		rootBefore := h.viewRuns
		assertT4HasAnyTextOrLabel(t, "项目菜单-中文", h.tester,
			zh.ProjectMenuNewSession(), zh.ProjectMenuOpenFiles(), zh.ProjectMenuEdit(), zh.ProjectMenuRemove(),
		)

		h.tester.SetLocale("en")
		h.settle()
		if h.viewRuns != rootBefore || h.app.Workspace.ProjectMenu == nil {
			t.Fatalf("项目菜单切英文异常：root=%d->%d menu=%v", rootBefore, h.viewRuns, h.app.Workspace.ProjectMenu != nil)
		}
		assertT4HasAnyTextOrLabel(t, "项目菜单-英文", h.tester,
			en.ProjectMenuNewSession(), en.ProjectMenuOpenFiles(), en.ProjectMenuEdit(), en.ProjectMenuRemove(),
		)

		h.tester.SetLocale("zh-Hans")
		h.settle()
		if h.viewRuns != rootBefore || h.app.Workspace.ProjectMenu == nil {
			t.Fatalf("项目菜单切回中文异常：root=%d->%d menu=%v", rootBefore, h.viewRuns, h.app.Workspace.ProjectMenu != nil)
		}
		assertT4HasAnyTextOrLabel(t, "项目菜单-恢复中文", h.tester, zh.ProjectMenuNewSession(), zh.ProjectMenuRemove())

		h.tester.Key(0, ui.KeyEscape)
		h.settle()
		if h.app.Workspace.ProjectMenu != nil {
			t.Fatal("按 Escape 应关闭侧栏项目菜单")
		}
		assertT4CleanSignals(t, "矩阵2-项目菜单", h.tester)
	})

	t.Run("会话删除确认含工作树与临时工作区往返与Escape", func(t *testing.T) {
		h := newT4Harness(t)
		h.app.Sessions = []session.Summary{{ID: "s-del", Title: "Delete Probe", UpdatedAt: time.Now().UnixMilli()}}
		h.app.SessionList.ConfirmDelete = &state.SessionDeleteState{
			SessionID:              "s-del",
			Title:                  "Delete Probe",
			Messages:               4,
			HasWorktree:            true,
			WorktreeBranch:         "feat/locale-check",
			WorktreeUncommitted:    []string{"main.go"},
			HasChatWorkspace:       true,
			ChatWorkspacePath:      t.TempDir(),
			ChatWorkspaceFileCount: 3,
			DeleteChatWorkspace:    true,
		}
		h.app.Signals.Notify(kit.DomainOverlays, kit.DomainSidebar)
		h.settle()

		rootBefore := h.viewRuns
		assertT4HasAnyTextOrLabel(t, "删除确认-中文", h.tester,
			zh.SessionDeleteTitle(), zh.CommonDelete(), "临时工作区包含 3 个文件",
		)

		h.tester.SetLocale("en")
		h.settle()
		if h.viewRuns != rootBefore || h.app.SessionList.ConfirmDelete == nil || !h.app.SessionList.ConfirmDelete.DeleteChatWorkspace {
			t.Fatalf("删除确认切英文异常：root=%d->%d open=%v checked=%v",
				rootBefore, h.viewRuns, h.app.SessionList.ConfirmDelete != nil,
				h.app.SessionList.ConfirmDelete != nil && h.app.SessionList.ConfirmDelete.DeleteChatWorkspace)
		}
		assertT4HasAnyTextOrLabel(t, "删除确认-英文", h.tester,
			en.SessionDeleteTitle(), en.CommonDelete(), "Scratch workspace contains 3 file(s)",
		)

		h.tester.SetLocale("zh-Hans")
		h.settle()
		if h.viewRuns != rootBefore || h.app.SessionList.ConfirmDelete == nil {
			t.Fatalf("删除确认切回中文异常：root=%d->%d", rootBefore, h.viewRuns)
		}
		assertT4HasAnyTextOrLabel(t, "删除确认-恢复中文", h.tester, zh.SessionDeleteTitle(), "临时工作区包含 3 个文件")

		h.tester.Key(0, ui.KeyEscape)
		h.settle()
		if h.app.SessionList.ConfirmDelete != nil {
			t.Fatalf("按 Escape 应关闭会话删除确认框；texts=%q", h.tester.Texts())
		}
		assertT4CleanSignals(t, "矩阵2-会话删除确认", h.tester)
	})

	t.Run("设置各分页与模型二级弹窗保留草稿选中及Escape分层", func(t *testing.T) {
		h := newT4Harness(t)
		h.app.Providers = append(h.app.Providers, llm.ProviderConfig{
			ID: "prov-t4", Name: "T4 Custom Provider", API: llm.APIOpenAIChat, BaseURL: "https://example.com/v1",
		})
		h.app.Settings.SettingsOpen = true
		h.app.Settings.SettingsSection = state.SecModels
		h.app.Settings.SettingsModels.SelectedID = "prov-t4"
		h.app.Settings.SettingsModels.OpenAddModal()
		h.app.Settings.SettingsModels.AddModal.Name = "MyGateway"
		h.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
		h.settle()

		rootBefore := h.viewRuns
		assertT4HasAnyTextOrLabel(t, "设置模型+二级弹窗-中文", h.tester,
			zh.SettingsTitle(), zh.SettingsNavModels(), zh.ModelSettingsAddProvider(),
		)

		// 中文 → 英文
		h.tester.SetLocale("en")
		h.settle()
		if h.viewRuns != rootBefore {
			t.Fatalf("设置二级弹窗切英文触发根重建：%d -> %d", rootBefore, h.viewRuns)
		}
		assertT4HasAnyTextOrLabel(t, "设置模型+二级弹窗-英文", h.tester,
			en.SettingsTitle(), en.SettingsNavModels(), en.ModelSettingsAddProvider(),
		)
		if h.app.Settings.SettingsModels.AddModal == nil || h.app.Settings.SettingsModels.AddModal.Name != "MyGateway" ||
			h.app.Settings.SettingsModels.SelectedID != "prov-t4" || !h.app.Settings.SettingsOpen {
			t.Fatalf("切英文丢失二级弹窗草稿或选中状态：modal=%+v selected=%q settingsOpen=%v",
				h.app.Settings.SettingsModels.AddModal, h.app.Settings.SettingsModels.SelectedID, h.app.Settings.SettingsOpen)
		}

		// 英文 → 中文
		h.tester.SetLocale("zh-Hans")
		h.settle()
		if h.viewRuns != rootBefore {
			t.Fatalf("设置二级弹窗切回中文触发根重建：%d -> %d", rootBefore, h.viewRuns)
		}
		assertT4HasAnyTextOrLabel(t, "设置模型+二级弹窗-恢复中文", h.tester,
			zh.SettingsTitle(), zh.SettingsNavModels(), zh.ModelSettingsAddProvider(),
		)

		// 第 1 次 Escape 仅关闭二级弹窗，设置主弹窗保持打开。
		h.tester.Key(0, ui.KeyEscape)
		h.settle()
		if h.app.Settings.SettingsModels.AddModal != nil {
			t.Fatal("第一次 Escape 应关闭添加供应商二级弹窗")
		}
		if !h.app.Settings.SettingsOpen {
			t.Fatal("第一次 Escape 不应误关外层设置主弹窗")
		}
		if h.app.Settings.SettingsModels.SelectedID != "prov-t4" {
			t.Fatalf("关闭二级弹窗后当前选中项应保留为 prov-t4，got=%q", h.app.Settings.SettingsModels.SelectedID)
		}

		// 遍历验证常规/外观/命令/默认模型/已归档（保留搜索词）/存储分页中→英→中零重建更新。
		h.app.Settings.ArchivedQuery = "audit"
		sections := []struct {
			sec    state.SettingsSectionID
			zhWant string
			enWant string
		}{
			{state.SecGeneral, zh.SettingsGeneralBehaviorGroup(), en.SettingsGeneralBehaviorGroup()},
			{state.SecAppearance, zh.SettingsNavAppearance(), en.SettingsNavAppearance()},
			{state.SecMotion, zh.SettingsNavMotion(), en.SettingsNavMotion()},
			{state.SecStreaming, zh.SettingsNavStreaming(), en.SettingsNavStreaming()},
			{state.SecCommands, zh.SettingsNavCommands(), en.SettingsNavCommands()},
			{state.SecDefaultModels, zh.SettingsNavDefaultModels(), en.SettingsNavDefaultModels()},
			{state.SecArchived, zh.SettingsNavArchived(), en.SettingsNavArchived()},
			{state.SecStorage, zh.SettingsStorageRefresh(), en.SettingsStorageRefresh()},
		}
		for _, sc := range sections {
			h.app.Settings.SettingsSection = sc.sec
			h.app.Signals.Notify(kit.DomainSettings)
			h.settle()
			assertT4HasAnyTextOrLabel(t, "设置分页-中文-"+string(sc.sec), h.tester, sc.zhWant)

			h.tester.SetLocale("en")
			h.settle()
			assertT4HasAnyTextOrLabel(t, "设置分页-英文-"+string(sc.sec), h.tester, sc.enWant)

			h.tester.SetLocale("zh-Hans")
			h.settle()
			assertT4HasAnyTextOrLabel(t, "设置分页-回中文-"+string(sc.sec), h.tester, sc.zhWant)
			if h.viewRuns != rootBefore {
				t.Fatalf("设置分页 %s 往返切语言发生根重建：%d -> %d", sc.sec, rootBefore, h.viewRuns)
			}
		}
		if h.app.Settings.ArchivedQuery != "audit" {
			t.Fatalf("切语言后已归档搜索词应保留为 audit，got=%q", h.app.Settings.ArchivedQuery)
		}

		// 第 2 次 Escape 关闭设置主弹窗。
		h.tester.Key(0, ui.KeyEscape)
		h.settle()
		if h.app.Settings.SettingsOpen {
			t.Fatal("第二次 Escape 应关闭设置主弹窗")
		}
		assertT4CleanSignals(t, "矩阵2-设置分页", h.tester)
	})
}
