// chip_test.go 完整无头测试 V01 BuildChip：项目勾选（含未传 isGitRepo 默认隐藏）、分支距离标与禁用原因、
// 建树失败原话与清错、4+N 冲突文件与隐藏同步项、运行中拦截与回合结束实时解锁、合并后归档快捷入口、
// 双分屏句柄隔离、合批刷新与清理。
package worktree

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func TestBuildChipProjectPickToggleAndEventFilter(t *testing.T) {
	picked := false
	statusCount := 0
	var pendingPickDone func(json.RawMessage, error)

	h := &mockViewHarness{}
	h.handler = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case rpcWorktreeStatus:
			statusCount++
			done(mustJSON(t, pluginapi.WorktreeStatusResponse{
				ProjectID:     "proj-1",
				ProjectPicked: picked,
			}), nil)
		case rpcWorktreeSetProjectPick:
			var req pluginapi.WorktreeSetProjectPickRequest
			if err := json.Unmarshal(args, &req); err != nil {
				t.Fatalf("decode set_project_pick: %v", err)
			}
			if req.ProjectID != "proj-1" {
				t.Fatalf("unexpected projectId: %q", req.ProjectID)
			}
			picked = req.Enabled
			pendingPickDone = done
		}
	}

	view := h.makeView(pluginsurface.View{
		PluginID:       "plume.worktree",
		SlotID:         "worktree_chip",
		SurfaceID:      "pane1:new-proj-1",
		PaneID:         "pane1",
		InitialContext: mustJSON(t, map[string]any{"projectId": "proj-1", "isGitRepo": true}),
	})

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	var c *ui.Context
	tester := ui.NewTester(func() {
		c = ui.Current()
		theme.With(pal, func() {
			BuildChip(view, Deps{})
		})
	}, 640, 240)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	// 1. 关态仅展示图标，不展开「工作树」文字。
	if slices.Contains(tester.Texts(), locales.In("zh-Hans").WtToggleLabel()) {
		t.Fatalf("关态不应展开文字，texts=%v", tester.Texts())
	}

	// 2. 点击切换开启：未回调前进入忙碌态屏蔽连点，回调后展开「工作树」。
	if err := tester.Click(locales.In("zh-Hans").WtToggleTipOff()); err != nil {
		t.Fatalf("点击项目工作树开关失败：%v", err)
	}
	tester.Frame()
	_ = tester.Click(locales.In("zh-Hans").WtToggleTipOff())
	pickCalls := 0
	for _, call := range h.calls {
		if call.method == rpcWorktreeSetProjectPick {
			pickCalls++
		}
	}
	if pickCalls != 1 || pendingPickDone == nil {
		t.Fatalf("忙碌态应阻止连点，期望 1 次 set_project_pick，实际=%d", pickCalls)
	}
	c.Post(func() {
		pendingPickDone(mustJSON(t, pluginapi.WorktreeSetProjectPickResponse{
			ProjectID: "proj-1",
			Enabled:   true,
		}), nil)
	})
	tester.Frame()
	if !slices.Contains(tester.Texts(), locales.In("zh-Hans").WtToggleLabel()) {
		t.Fatalf("开启态应展开「工作树」，texts=%v", tester.Texts())
	}

	// 3. 无关项目的 worktree.changed 不重查，命中 proj-1 的事件触发重查。
	before := statusCount
	c.Post(func() {
		h.emit(eventWorktreeChanged, map[string]any{"projectId": "proj-other"})
	})
	tester.Frame()
	if statusCount != before {
		t.Fatalf("无关项目事件不应触发重查：before=%d after=%d", before, statusCount)
	}
	picked = false
	c.Post(func() {
		h.emit(eventWorktreeChanged, map[string]any{"projectId": "proj-1"})
	})
	tester.Frame()
	if statusCount != before+1 {
		t.Fatalf("命中项目事件应触发重查：before=%d after=%d", before, statusCount)
	}
	if slices.Contains(tester.Texts(), locales.In("zh-Hans").WtToggleLabel()) {
		t.Fatalf("重查返回关闭态后应恢复图标形态，texts=%v", tester.Texts())
	}
	assertCleanSignals(t, tester)
}

func TestBuildChipOmittedIsGitRepoDefaultsHidden(t *testing.T) {
	h := &mockViewHarness{}
	h.handler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		if method == rpcWorktreeStatus {
			done(mustJSON(t, pluginapi.WorktreeStatusResponse{ProjectID: "non-git-proj"}), nil)
		}
	}
	view := h.makeView(pluginsurface.View{
		PluginID:       "plume.worktree",
		SlotID:         "worktree_chip",
		SurfaceID:      "pane1:new-non-git",
		InitialContext: mustJSON(t, map[string]any{"projectId": "non-git-proj"}),
	})
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			BuildChip(view, Deps{})
		})
	}, 640, 240)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	m := locales.In("zh-Hans")
	if err := tester.Click(m.WtToggleTipOff()); err == nil {
		t.Fatal("未显式声明 isGitRepo 且无 Git 证据时，不得渲染项目工作树开关")
	}
	assertCleanSignals(t, tester)
}

func TestBuildChipCreateFailedPopoverAndClearError(t *testing.T) {
	status := pluginapi.WorktreeStatusResponse{
		SessionID: "s-err",
		ProjectID: "p1",
		Error:     "fatal: invalid reference: broken-branch",
	}
	var clearReq pluginapi.WorktreeRemoveRequest

	h := &mockViewHarness{}
	h.handler = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case rpcWorktreeStatus:
			done(mustJSON(t, status), nil)
		case rpcWorktreeClearError:
			_ = json.Unmarshal(args, &clearReq)
			status.Error = ""
			done(mustJSON(t, pluginapi.WorktreeRemoveResponse{OK: true, SessionID: clearReq.SessionID}), nil)
		}
	}

	view := h.makeView(pluginsurface.View{
		PluginID:  "plume.worktree",
		SlotID:    "worktree_chip",
		SurfaceID: "session:s-err:worktree_chip",
		SessionID: "s-err",
	})
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Box().Style(s.Y(260)).Children(func() {
				BuildChip(view, Deps{})
			})
		})
	}, 640, 480)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	// 点击建树失败琥珀图标，验证 Popover 展示说明与完整 Git 原话。
	m := locales.In("zh-Hans")
	if err := tester.Click(m.WtFailedTitle()); err != nil {
		t.Fatalf("点击建树失败琥珀图标失败：%v (texts=%v)", err, tester.Texts())
	}
	tester.Frame()
	joined := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(joined, m.WtFailedDetail()) || !strings.Contains(joined, "invalid reference: broken-branch") {
		t.Fatalf("失败详情 Popover 缺失说明或原话，texts=%v", tester.Texts())
	}

	// 点击清错按钮触发 worktree.clear_error 并清空芯片。
	if err := tester.Click(m.WtCreateFailedDismiss()); err != nil {
		t.Fatalf("点击清错按钮失败：%v", err)
	}
	tester.Frame()
	if clearReq.SessionID != "s-err" || !clearReq.ClearErrorOnly {
		t.Fatalf("清错 RPC 参数异常：%+v", clearReq)
	}
	if strings.Contains(strings.Join(tester.Texts(), "\n"), "invalid reference: broken-branch") {
		t.Fatalf("清错后应关闭 Popover 并隐藏失败图标，texts=%v", tester.Texts())
	}
	assertCleanSignals(t, tester)
}

func TestBuildChipMenuDistanceConflictsActionsArchiveAndBatchedRefresh(t *testing.T) {
	status := pluginapi.WorktreeStatusResponse{
		SessionID:         "s-1",
		ProjectID:         "p1",
		HasActiveWorktree: true,
		Branch:            "plume/session-11112222",
		Base:              "main",
		Root:              "/tmp/wt-1",
		CWD:               "/tmp/wt-1",
		Exists:            true,
		Dirty:             true,
		Uncommitted:       []string{"x.go"},
		UnmergedCount:     2,
		BehindCount:       1,
	}
	var (
		revealedSID   string
		commentSID    string
		commentPrompt string
		archivedSID   string
		abortCalled   bool
		mergeCalled   bool
		syncCalled    bool
	)

	h := &mockViewHarness{}
	h.handler = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case rpcWorktreeStatus:
			done(mustJSON(t, status), nil)
		case rpcWorktreeAbortSync:
			abortCalled = true
			status.Conflicted = false
			status.ConflictFiles = nil
			status.Dirty = false
			status.Uncommitted = nil
			done(mustJSON(t, pluginapi.WorktreeSyncResponse{Aborted: true, BaseBranch: "main"}), nil)
		case rpcWorktreeSync:
			syncCalled = true
			status.BehindCount = 0
			done(mustJSON(t, pluginapi.WorktreeSyncResponse{Commits: 1, BaseBranch: "main"}), nil)
		case rpcWorktreeMerge:
			mergeCalled = true
			status.UnmergedCount = 0
			done(mustJSON(t, pluginapi.WorktreeMergeResponse{Commits: 2, BaseBranch: "main", SourceBranch: status.Branch}), nil)
		}
	}

	view := h.makeView(pluginsurface.View{
		PluginID:  "plume.worktree",
		SlotID:    "worktree_chip",
		SurfaceID: "session:s-1:worktree_chip",
		SessionID: "s-1",
	})
	deps := Deps{
		Reveal: func(sessionID string) error {
			revealedSID = sessionID
			return nil
		},
		ApplyDiffComments: func(sessionID, text string) error {
			commentSID = sessionID
			commentPrompt = text
			return nil
		},
		ArchiveSession: func(sessionID string) error {
			archivedSID = sessionID
			return nil
		},
	}

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	var c *ui.Context
	tester := ui.NewTester(func() {
		c = ui.Current()
		theme.With(pal, func() {
			ui.Box().Style(s.Y(360)).Children(func() {
				BuildChip(view, deps)
			})
		})
	}, 720, 560)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	// 1. 验证芯片展示分支名与 ↑2 ↓1 距离标。
	chipJoined := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(chipJoined, "plume/session-11112222") ||
		!strings.Contains(chipJoined, "↑2") || !strings.Contains(chipJoined, "↓1") {
		t.Fatalf("芯片应展示分支名与 ↑2 ↓1 距离标，texts=%v", tester.Texts())
	}

	// 2. 打开菜单，验证状态摘要与未提交改动禁用原因。
	if err := tester.Click("plume/session-11112222"); err != nil {
		t.Fatalf("点击芯片开菜单失败：%v", err)
	}
	tester.Frame()
	m := locales.In("zh-Hans")
	menuJoined := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(menuJoined, m.WtStatusCutFrom("main")) || !strings.Contains(menuJoined, m.WtWhyUncommitted(1)) {
		t.Fatalf("菜单应展示基线摘要与禁用原因，texts=%v", tester.Texts())
	}

	// 3. 合批推送冲突状态：验证 4+N 冲突文件列表、隐藏同步项、冲突回填与中止同步。
	status.Conflicted = true
	status.ConflictFiles = []string{"a.go", "b.go", "c.go", "d.go", "e.go"}
	c.Post(func() {
		h.emit(eventWorktreeChanged, map[string]any{"sessionId": "s-1"})
		h.emit(eventWorktreeChanged, map[string]any{"sessionId": "s-1"})
	})
	tester.Frame()
	conflictJoined := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(conflictJoined, m.WtMenuConflicts("main")) ||
		!strings.Contains(conflictJoined, m.WtMenuMoreFiles(1)) {
		t.Fatalf("冲突态菜单应展示 4+N 文件列表，texts=%v", tester.Texts())
	}
	if strings.Contains(conflictJoined, m.WtMenuSyncFromBase("main")) {
		t.Fatalf("冲突态菜单应隐藏「从基分支同步」，texts=%v", tester.Texts())
	}

	// 点击「交给这个对话解决」走 deps.ApplyDiffComments 并关菜单。
	if err := tester.Click(m.WtMenuResolveConflict()); err != nil {
		t.Fatalf("点击解决冲突失败：%v", err)
	}
	tester.Frame()
	if commentSID != "s-1" || !strings.Contains(commentPrompt, "a.go") || !strings.Contains(commentPrompt, "e.go") {
		t.Fatalf("冲突回填参数异常：sid=%q prompt=%q", commentSID, commentPrompt)
	}

	// 重开菜单执行「放弃这次同步」-> 恢复同步与合并可用。
	if err := tester.Click("plume/session-11112222"); err != nil {
		t.Fatalf("重开菜单失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click(m.WtMenuAbortSync()); err != nil {
		t.Fatalf("点击放弃同步失败：%v", err)
	}
	tester.Frame()
	if !abortCalled {
		t.Fatal("期望调用 worktree.abort_sync")
	}

	// 执行同步、定位与合并，验证底部内联结果与合并后「归档这个对话」快捷入口。
	if err := tester.Click(m.WtMenuSyncFromBase("main")); err != nil {
		t.Fatalf("点击同步失败：%v (texts=%v)", err, tester.Texts())
	}
	tester.Frame()
	if !syncCalled || !tester.HasText(m.WtNoteSynced(1, "main")) {
		t.Fatalf("同步后应展示内联结果，called=%v texts=%v", syncCalled, tester.Texts())
	}
	if err := tester.Click(m.WtMenuMergeToBase("main")); err != nil {
		t.Fatalf("点击合并失败：%v (texts=%v)", err, tester.Texts())
	}
	tester.Frame()
	if !mergeCalled || !tester.HasText(m.WtNoteMerged(2, "main")) || !tester.HasText(m.WtMenuArchive()) {
		t.Fatalf("合并后应展示内联结果与归档入口，called=%v texts=%v", mergeCalled, tester.Texts())
	}

	// 点击「归档这个对话」触发 deps.ArchiveSession("s-1") 并关闭菜单。
	if err := tester.Click(m.WtMenuArchive()); err != nil {
		t.Fatalf("点击归档对话失败：%v", err)
	}
	tester.Frame()
	if archivedSID != "s-1" {
		t.Fatalf("期望 ArchiveSession 收到 s-1，实际=%q", archivedSID)
	}

	// 重开菜单执行定位项触发 deps.Reveal("s-1")。
	if err := tester.Click("plume/session-11112222"); err != nil {
		t.Fatalf("重开菜单定位失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click(revealMenuLabel(m)); err != nil {
		t.Fatalf("点击定位目录失败：%v", err)
	}
	tester.Frame()
	if revealedSID != "s-1" {
		t.Fatalf("期望 Reveal 收到 s-1，实际=%q", revealedSID)
	}
	assertCleanSignals(t, tester)
}

func TestBuildChipDualSplitIsolationAndFocusBinding(t *testing.T) {
	var leftMergeSID, rightMergeSID string
	leftStatus := pluginapi.WorktreeStatusResponse{
		SessionID: "s-left", HasActiveWorktree: true, Branch: "plume/left-branch", Base: "main",
		Root: "/tmp/wt-left", CWD: "/tmp/wt-left", Exists: true, UnmergedCount: 1,
	}
	rightStatus := pluginapi.WorktreeStatusResponse{
		SessionID: "s-right", HasActiveWorktree: true, Branch: "plume/right-branch", Base: "main",
		Root: "/tmp/wt-right", CWD: "/tmp/wt-right", Exists: true, UnmergedCount: 1,
	}

	hLeft := &mockViewHarness{}
	hLeft.handler = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case rpcWorktreeStatus:
			done(mustJSON(t, leftStatus), nil)
		case rpcWorktreeMerge:
			var req pluginapi.WorktreeMergeRequest
			_ = json.Unmarshal(args, &req)
			leftMergeSID = req.SessionID
			done(mustJSON(t, pluginapi.WorktreeMergeResponse{Commits: 1, BaseBranch: "main"}), nil)
		}
	}
	hRight := &mockViewHarness{}
	hRight.handler = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case rpcWorktreeStatus:
			done(mustJSON(t, rightStatus), nil)
		case rpcWorktreeMerge:
			var req pluginapi.WorktreeMergeRequest
			_ = json.Unmarshal(args, &req)
			rightMergeSID = req.SessionID
			done(mustJSON(t, pluginapi.WorktreeMergeResponse{Commits: 1, BaseBranch: "main"}), nil)
		}
	}

	vLeft := hLeft.makeView(pluginsurface.View{
		PluginID: "plume.worktree", SlotID: "worktree_chip",
		SurfaceID: "session:s-left:worktree_chip", PaneID: "primary", SessionID: "s-left",
	})
	vRight := hRight.makeView(pluginsurface.View{
		PluginID: "plume.worktree", SlotID: "worktree_chip",
		SurfaceID: "session:s-right:worktree_chip", PaneID: "secondary", SessionID: "s-right",
	})

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(120), s.Y(320)).Children(func() {
				BuildChip(vLeft, Deps{})
				BuildChip(vRight, Deps{})
			})
		})
	}, 900, 480)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	joined := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(joined, "plume/left-branch") || !strings.Contains(joined, "plume/right-branch") {
		t.Fatalf("双分屏应各自渲染独立工作树签，texts=%v", tester.Texts())
	}

	// 打开左屏菜单后点击右屏再执行合并，验证两会话独立句柄与原目标绑定。
	if err := tester.Click("plume/left-branch"); err != nil {
		t.Fatalf("点击左屏分支签失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click(locales.In("zh-Hans").WtMenuMergeToBase("main")); err != nil {
		t.Fatalf("点击左屏合并失败：%v", err)
	}
	tester.Frame()
	if leftMergeSID != "s-left" || rightMergeSID != "" {
		t.Fatalf("左屏合并只应作用于 s-left，got left=%q right=%q", leftMergeSID, rightMergeSID)
	}

	if err := tester.Click("plume/right-branch"); err != nil {
		t.Fatalf("点击右屏分支签失败：%v", err)
	}
	tester.Frame()
	if err := tester.Click(locales.In("zh-Hans").WtMenuMergeToBase("main")); err != nil {
		t.Fatalf("点击右屏合并失败：%v", err)
	}
	tester.Frame()
	if rightMergeSID != "s-right" {
		t.Fatalf("右屏合并应绑定 s-right，got=%q", rightMergeSID)
	}
	assertCleanSignals(t, tester)
}

func TestBuildChipCleanupUnsubscribesAndDiscardsLateCallback(t *testing.T) {
	var pendingStatusDone func(json.RawMessage, error)
	h := &mockViewHarness{}
	h.handler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		if method == rpcWorktreeStatus {
			pendingStatusDone = done
		}
	}
	mounted := ui.NewSignal(true)
	view := h.makeView(pluginsurface.View{
		PluginID: "plume.worktree", SlotID: "worktree_chip",
		SurfaceID: "session:s-clean:worktree_chip", SessionID: "s-clean",
	})
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	var c *ui.Context
	tester := ui.NewTester(func() {
		c = ui.Current()
		theme.With(pal, func() {
			ui.Show(mounted.Get, func() {
				BuildChip(view, Deps{
					Reveal: func(string) error { return errors.New("unused") },
				})
			})
		})
	}, 640, 240)
	t.Cleanup(tester.Close)
	tester.Frame()
	tester.Frame()

	c.Post(func() { mounted.Set(false) })
	tester.Frame()
	if h.unsubscribed != 1 {
		t.Fatalf("卸载时应经 ui.OnCleanup 注销订阅，got unsubscribed=%d", h.unsubscribed)
	}
	if pendingStatusDone != nil {
		c.Post(func() {
			pendingStatusDone(mustJSON(t, pluginapi.WorktreeStatusResponse{
				SessionID: "s-clean", HasActiveWorktree: true, Branch: "plume/late",
			}), nil)
		})
		tester.Frame()
	}
	if tester.HasText("plume/late") {
		t.Fatal("卸载后迟到 RPC 回调不得复活旧视图状态")
	}
}
