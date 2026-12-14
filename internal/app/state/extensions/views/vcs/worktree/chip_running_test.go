// chip_running_test.go 回归验证 V01 BuildChip 运行态双向解锁：运行中挂载锁定菜单、
// 收到 worktree.changed{running:false} 立即解锁合并、已归档隐藏归档入口、以及运行中 abort_sync 不入 busy。
package worktree

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func TestBuildChipRunningMountUnlocksOnTurnFinished(t *testing.T) {
	status := pluginapi.WorktreeStatusResponse{
		SessionID:         "s-run",
		HasActiveWorktree: true,
		Branch:            "plume/running",
		Base:              "main",
		Root:              "/tmp/wt-run",
		Exists:            true,
		UnmergedCount:     1,
		Running:           true,
		Archived:          true,
	}
	mergeCalls := 0
	h := &mockViewHarness{}
	h.handler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case rpcWorktreeStatus:
			done(mustJSON(t, status), nil)
		case rpcWorktreeMerge:
			mergeCalls++
			status.UnmergedCount = 0
			done(mustJSON(t, pluginapi.WorktreeMergeResponse{Commits: 1, BaseBranch: "main"}), nil)
		}
	}

	view := h.makeView(pluginsurface.View{
		PluginID:       "plume.worktree",
		SlotID:         "worktree_chip",
		SurfaceID:      "session:s-run:worktree_chip",
		SessionID:      "s-run",
		InitialContext: mustJSON(t, map[string]any{"running": true, "archived": true, "status": status}),
	})
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	var c *ui.Context
	tester := ui.NewTester(func() {
		c = ui.Current()
		theme.With(pal, func() {
			ui.Box().Style(s.Y(360)).Children(func() {
				BuildChip(view, Deps{ArchiveSession: func(string) error { return nil }})
			})
		})
	}, 720, 520)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	// 1. 挂载时为运行中：菜单禁用合并并展示 WtWhyRunning，点击不发起 RPC。
	if err := tester.Click("plume/running"); err != nil {
		t.Fatalf("点击运行中分支签失败：%v", err)
	}
	tester.Frame()
	m := locales.In("zh-Hans")
	if !tester.HasText(m.WtWhyRunning()) {
		t.Fatalf("运行中挂载后菜单应展示运行中禁用原因，texts=%v", tester.Texts())
	}
	_ = tester.Click(m.WtMenuMergeToBase("main"))
	tester.Frame()
	if mergeCalls != 0 {
		t.Fatalf("运行中禁用态不得发起 merge RPC，got=%d", mergeCalls)
	}

	// 2. 收到 worktree.changed{running:false} 后菜单立即解锁且可成功合并，已归档会话合并后不展示归档按钮。
	status.Running = false
	c.Post(func() {
		h.emit(eventWorktreeChanged, map[string]any{"sessionId": "s-run", "running": false})
	})
	tester.Frame()
	if tester.HasText(m.WtWhyRunning()) {
		t.Fatalf("收到 running=false 后应立即解锁菜单，texts=%v", tester.Texts())
	}
	if err := tester.Click(m.WtMenuMergeToBase("main")); err != nil {
		t.Fatalf("解锁后点击合并失败：%v", err)
	}
	tester.Frame()
	if mergeCalls != 1 {
		t.Fatalf("解锁后点击合并应发起 1 次 worktree.merge，got=%d", mergeCalls)
	}
	if tester.HasText(m.WtMenuArchive()) {
		t.Fatalf("已归档会话合并后不应展示「归档这个对话」，texts=%v", tester.Texts())
	}

	// 3. 再次收到 running=true 时菜单即时重新锁定。
	status.Running = true
	c.Post(func() {
		h.emit(eventWorktreeChanged, map[string]any{"sessionId": "s-run", "running": true})
	})
	tester.Frame()
	if !tester.HasText(m.WtWhyRunning()) {
		t.Fatalf("收到 running=true 后菜单应立即重新锁定，texts=%v", tester.Texts())
	}
	assertCleanSignals(t, tester)
}

func TestBuildChipRunningSessionBlocksAbortSyncWithoutBusy(t *testing.T) {
	status := pluginapi.WorktreeStatusResponse{
		SessionID:         "s-run",
		HasActiveWorktree: true,
		Branch:            "plume/running",
		Base:              "main",
		Root:              "/tmp/wt-run",
		Exists:            true,
		Conflicted:        true,
		ConflictFiles:     []string{"a.go"},
	}
	abortCalls := 0
	h := &mockViewHarness{}
	h.handler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case rpcWorktreeStatus:
			done(mustJSON(t, status), nil)
		case rpcWorktreeAbortSync:
			abortCalls++
		}
	}

	st := newChipViewState(h.makeView(pluginsurface.View{
		PluginID:       "plume.worktree",
		SlotID:         "worktree_chip",
		SurfaceID:      "session:s-run:worktree_chip",
		SessionID:      "s-run",
		InitialContext: mustJSON(t, map[string]any{"running": true, "status": status}),
	}), Deps{})

	st.runAbortSync()
	if st.busyKind.Peek() != "" {
		t.Fatalf("运行中拦截不得进入 busy 状态，got=%q", st.busyKind.Peek())
	}
	if abortCalls != 0 {
		t.Fatalf("运行中不得发起 abort_sync RPC，got=%d", abortCalls)
	}
	if st.menuNote == nil || st.menuNote.text != locales.In("zh-Hans").WtRefusedRunning() {
		t.Fatalf("期望运行中禁用提示，got=%+v", st.menuNote)
	}
}

func TestBuildChipStatusResponseDrivesRunningArchivedAndFormatRefusal(t *testing.T) {
	status := pluginapi.WorktreeStatusResponse{
		SessionID:         "s-rpc-auth",
		HasActiveWorktree: true,
		Branch:            "plume/from-rpc",
		Base:              "main",
		Root:              "/tmp/wt-rpc",
		Exists:            true,
		UnmergedCount:     1,
		Running:           true,
		Archived:          true,
	}
	h := &mockViewHarness{}
	h.handler = func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
		switch method {
		case rpcWorktreeStatus:
			done(mustJSON(t, status), nil)
		case rpcWorktreeMerge:
			status.UnmergedCount = 0
			done(mustJSON(t, pluginapi.WorktreeMergeResponse{Commits: 1, BaseBranch: "main"}), nil)
		}
	}

	// InitialContext 不带 running/archived，完全由 worktree.status RPC 权威驱动。
	view := h.makeView(pluginsurface.View{
		PluginID:  "plume.worktree",
		SlotID:    "worktree_chip",
		SurfaceID: "session:s-rpc-auth:worktree_chip",
		SessionID: "s-rpc-auth",
	})
	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Box().Style(s.Y(360)).Children(func() {
				BuildChip(view, Deps{ArchiveSession: func(string) error { return nil }})
			})
		})
	}, 720, 520)
	t.Cleanup(tester.Close)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	m := locales.In("zh-Hans")
	if err := tester.Click("plume/from-rpc"); err != nil {
		t.Fatalf("点击分支签失败：%v", err)
	}
	tester.Frame()
	if !tester.HasText(m.WtWhyRunning()) {
		t.Fatalf("worktree.status 返回 Running=true 后应禁用操作并提示运行中，texts=%v", tester.Texts())
	}

	// 验证 formatWorktreeRefusal 精确透传未提交文件数与 elsewhere 路径，不再硬编码 1 或空路径。
	dirtyMsg := formatWorktreeRefusal(m, errors.New("worktree has uncommitted changes (3 uncommitted files)"), "main", "")
	if dirtyMsg != m.WtWhyUncommitted(3) {
		t.Fatalf("dirty refusal 应解析精确文件数 3: got=%q want=%q", dirtyMsg, m.WtWhyUncommitted(3))
	}
	elseMsg := formatWorktreeRefusal(m, errors.New("base branch is checked out in another worktree"), "main", "/tmp/other-wt")
	if !strings.Contains(elseMsg, "/tmp/other-wt") {
		t.Fatalf("elsewhere refusal 应透传具体路径: got=%q", elseMsg)
	}
	conflictMsg := formatWorktreeRefusal(m, errors.New("merge conflict: a.go, b.go"), "main", "")
	if !strings.Contains(conflictMsg, "a.go") || !strings.Contains(conflictMsg, "b.go") {
		t.Fatalf("merge conflict refusal 应透传冲突文件列表: got=%q", conflictMsg)
	}
	assertCleanSignals(t, tester)
}
