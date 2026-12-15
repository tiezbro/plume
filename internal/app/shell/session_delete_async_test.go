// session_delete_async_test.go 回归验证会话删除弹窗首帧非阻塞打开、后台风险回填、过期结果丢弃，以及元数据 HostAction 不在同步 RPC 期间与 UI 主线程互等死锁。
package shell

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/uischema"

	"plume/internal/app/shell/pluginui"
	sidebarsess "plume/internal/app/sidebar/sessions"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/prefs"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/core/workspace/project"
)

func TestOpenSessionDeleteConfirmNonBlockingAndBackfillsRisk(t *testing.T) {
	repo := initPlan09GitRepoWithConfig(t, "auto")
	h, _ := setupPlan09Harness(t, nil)

	// 1. 普通会话：点击删除必须首帧立即返回，不得被 plume.worktree 同步 RPC 互等死锁阻塞 300ms。
	plainSum := seedTestSession(t, h, "普通会话秒开验证", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "hello"}}, Timestamp: time.Now().UnixMilli()},
	})
	start := time.Now()
	sidebarsess.OpenSessionDeleteConfirm(&h.app.App, &h.app.sidebar.sessions, plainSum)
	plainElapsed := time.Since(start)
	if h.app.SessionList.ConfirmDelete == nil {
		t.Fatal("打开普通会话删除确认框后 ConfirmDelete 应立即可用")
	}
	if plainElapsed >= 80*time.Millisecond {
		t.Fatalf("普通会话打开删除确认框阻塞 UI 主线程过久: %v (期望 < 80ms)", plainElapsed)
	}
	h.settle()
	if !h.tester.HasText("普通会话秒开验证") {
		t.Fatalf("普通会话删除确认弹窗未渲染会话标题，texts=%q", h.tester.Texts())
	}
	h.app.SessionList.ConfirmDelete = nil
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()

	// 2. 脏工作树会话：弹窗必须先非阻塞打开，随后后台探测自动补全未提交文件告警并渲染到界面。
	proj := project.Project{ID: "proj-del-async", Name: "DeleteAsyncRepo", Path: repo}
	h.app.Projects = []project.Project{proj}
	h.app.Prefs.SelectedProjectID = proj.ID
	h.app.NewModel = func(magpie.Gateway, string) agent.Model { return &captureReplyModel{} }
	h.app.worktreeCoord.SetPickForProject(proj.ID, true)
	h.app.Signals.Notify(kit.DomainSidebar, kit.DomainComposer)
	h.settle()

	h.sendByEnter("初始化测试工作树会话")
	h.applyUntil("工作树会话首轮完成", func() bool {
		sid := h.app.CurrentID
		v := h.app.Views[sid]
		return sid != "" && v != nil && v.Cancel == nil && h.app.worktreeCoord.HasActiveWorktree(sid)
	})
	wtSID := h.app.CurrentID
	wtCWD := h.app.SessionCWD(wtSID)
	if err := os.WriteFile(filepath.Join(wtCWD, "dirty_async.txt"), []byte("dirty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wtSum, found := h.app.FindSession(wtSID)
	if !found {
		t.Fatalf("会话列表缺少工作树会话 %q", wtSID)
	}

	wtStart := time.Now()
	sidebarsess.OpenSessionDeleteConfirm(&h.app.App, &h.app.sidebar.sessions, wtSum)
	wtElapsed := time.Since(wtStart)
	if h.app.SessionList.ConfirmDelete == nil {
		t.Fatal("打开工作树会话删除确认框后 ConfirmDelete 应立即可用")
	}
	if wtElapsed >= 80*time.Millisecond {
		t.Fatalf("工作树会话打开删除确认框不应在 UI 线程同步等待 git 探测: %v (期望 < 80ms)", wtElapsed)
	}
	h.applyUntil("后台探测回填脏工作树未提交文件并在弹窗渲染", func() bool {
		st := h.app.SessionList.ConfirmDelete
		return st != nil && st.HasWorktree &&
			slices.Contains(st.WorktreeUncommitted, "dirty_async.txt") &&
			h.tester.HasText("dirty_async.txt")
	})

	// 3. 刚打开立即关闭：过期后台探测回包不得重新污染已关闭的 ConfirmDelete。
	h.app.SessionList.ConfirmDelete = nil
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()

	sidebarsess.OpenSessionDeleteConfirm(&h.app.App, &h.app.sidebar.sessions, wtSum)
	h.app.SessionList.ConfirmDelete = nil
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()
	// 再次打开普通会话，等待后台收敛，确认前一次工作树探测不会串写到当前普通会话弹窗。
	sidebarsess.OpenSessionDeleteConfirm(&h.app.App, &h.app.sidebar.sessions, plainSum)
	h.settle()
	if st := h.app.SessionList.ConfirmDelete; st == nil || st.SessionID != plainSum.ID || st.HasWorktree {
		t.Fatalf("关闭并切换会话后过期工作树探测不得污染当前 ConfirmDelete: got=%+v", st)
	}
}

func TestPluginHostActionMetadataDoesNotDeadlockUIThread(t *testing.T) {
	h := newHarness(t)
	h.app.pluginUIMgr = pluginui.NewManager(pluginui.ManagerConfig{
		SessionIDFn: h.app.RT.CurrentSessionID,
	})
	t.Cleanup(h.app.pluginUIMgr.Close)

	// 模拟 UI 主线程正阻塞在 InvokeUIRPCSync 中无法消费派发队列（如 plume.side-chat 的 panel.beforeClose confirm）。
	dispatched := make(chan func(), 16)
	h.app.RT.BindDispatch(func(fn func()) {
		select {
		case dispatched <- fn:
		default:
		}
	})

	const (
		pluginID  = "plume.side-chat"
		surfaceID = "ext:plume.side-chat:side-chat:1"
	)
	actions := []uischema.HostAction{
		{Kind: uischema.HostActionSetTitle, Target: surfaceID, Payload: map[string]any{"title": "侧聊新标题"}},
		{Kind: uischema.HostActionSetUnread, Target: surfaceID, Payload: map[string]any{"unread": true}},
		{Kind: uischema.HostActionSetBadge, Target: surfaceID, Payload: map[string]any{"count": 3}},
		{Kind: uischema.HostActionResize, Target: surfaceID, Payload: map[string]any{"height": 320}},
	}
	for _, act := range actions {
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		_, err := h.app.handlePluginHostAction(ctx, pluginID, act)
		cancel()
		if err != nil {
			t.Fatalf("UI 线程阻塞期间执行并发安全元数据动作 %s 不应死锁超时: %v", act.Kind, err)
		}
	}

	meta, ok := h.app.pluginUIMgr.SlotMeta(pluginID, surfaceID)
	if !ok || meta.Title != "侧聊新标题" || !meta.Unread || meta.BadgeCount != 3 {
		t.Fatalf("元数据 HostAction 直通后槽位元数据未生效: ok=%v meta=%+v", ok, meta)
	}
}

func TestSideChatPanelCloseCheckAndConfirmNonBlockingAndDeletesChild(t *testing.T) {
	h, _ := setupPlan09Harness(t, nil)
	parentSum := seedTestSession(t, h, "侧聊关页父会话", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "parent"}}, Timestamp: time.Now().UnixMilli()},
	})
	h.app.sessions.OpenSession(parentSum.ID)
	h.settle()

	h.app.openPluginSlot("plume.side-chat", "side-chat")
	var (
		tabID       int
		sideChildID string
	)
	h.applyUntil("plume.side-chat 面板挂载并创建侧聊子会话", func() bool {
		h.tester.Frame()
		tab, ok := h.activePanelTab()
		if !ok || tab.Kind != string(prefs.CanonicalPanelKindSideChat) {
			return false
		}
		tabID = tab.ID
		surfID := fmt.Sprintf("%s:%d", tab.Kind, tab.ID)
		pid, gen, seq, _, active := h.app.pluginUIMgr.ActiveSurfaceIdentity(surfID)
		if !active || pid != "plume.side-chat" || gen == "" || seq == 0 {
			return false
		}
		list, err := h.store.ListChildren(context.Background(), parentSum.ID)
		if err != nil {
			return false
		}
		for _, s := range list {
			if s.Owner == "plume.side-chat" {
				sideChildID = s.ID
				return true
			}
		}
		return false
	})

	if err := h.store.Append(context.Background(), sideChildID, llm.Message{
		Role:      llm.RoleUser,
		Content:   []llm.Content{{Type: "text", Text: "侧聊里已有消息"}},
		Timestamp: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatalf("写入侧聊子会话消息失败: %v", err)
	}

	// 1. 点击关闭含消息的侧聊标签：UI 主线程不得死锁 300ms，且后台检查必须正常弹出关闭确认框。
	closeStart := time.Now()
	h.app.panelCtrl.Close(tabID, false)
	closeElapsed := time.Since(closeStart)
	if closeElapsed >= 80*time.Millisecond {
		t.Fatalf("关闭含消息侧聊标签阻塞 UI 主线程过久: %v (期望 < 80ms)", closeElapsed)
	}
	h.applyUntil("后台检查返回后弹出侧聊关闭确认弹窗", func() bool {
		h.tester.Frame()
		return h.tester.HasText("关闭侧边聊天？") && h.tester.HasText("关闭并删除")
	})

	// 2. 点击「关闭并删除」：不得死锁 300ms，最终应关闭标签并真正删除 SQLite 侧聊子会话。
	confirmStart := time.Now()
	if err := h.tester.Click("关闭并删除"); err != nil {
		t.Fatalf("点击侧聊关闭确认按钮失败: %v", err)
	}
	confirmElapsed := time.Since(confirmStart)
	if confirmElapsed >= 80*time.Millisecond {
		t.Fatalf("确认关闭并删除侧聊阻塞 UI 主线程过久: %v (期望 < 80ms)", confirmElapsed)
	}
	h.applyUntil("确认删除后关闭侧聊面板标签并删除子会话", func() bool {
		h.tester.Frame()
		tabs := h.app.panelCtrl.LayoutSnapshot(parentSum.ID).Tabs
		if len(tabs) != 0 {
			return false
		}
		_, err := h.store.Get(context.Background(), sideChildID)
		return err != nil
	})
}
