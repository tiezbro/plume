// collab_child_panes_test.go 验证 U09/M043 中 CollabVerifyChildOwnership 在写入前校验父会话与插件 Owner 归属，
// 确保错父、错 Owner、已释放视图与仅存账本场景零越界修改，合法首帧回查按单一集合入口补齐摘要与视图。
package turnhost

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"plume/internal/app/state"
	"plume/internal/core/agent/delivery"
	"plume/internal/core/session"
	"plume/internal/ui/engines/pluginsurface"
)

func TestCollabVerifyChildOwnershipU09(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	parentA, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Parent A"})
	if err != nil {
		t.Fatal(err)
	}
	parentB, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Parent B"})
	if err != nil {
		t.Fatal(err)
	}
	sideChildA, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: parentA.ID, Owner: collabSideChatPluginID, Title: "Side A",
	})
	if err != nil {
		t.Fatal(err)
	}
	subChildA, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: parentA.ID, Owner: collabSubagentsPluginID, Title: "Sub A",
	})
	if err != nil {
		t.Fatal(err)
	}
	sshChildA, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: parentA.ID, Owner: "plume.ssh", Title: "SSH A",
	})
	if err != nil {
		t.Fatal(err)
	}
	sideChildB, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: parentB.ID, Owner: collabSideChatPluginID, Title: "Side B",
	})
	if err != nil {
		t.Fatal(err)
	}
	unownedSubChildA, err := store.CreateWithOptions(ctx, session.CreateOptions{
		SpawnedFrom: &session.SpawnedFromInfo{SessionID: parentA.ID}, Title: "Ledger Backed Sub",
	})
	if err != nil {
		t.Fatal(err)
	}

	rt := state.NewRuntime(state.RuntimeOptions{DataDir: t.TempDir(), Store: store})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	a := &state.App{
		RT:        rt,
		CurrentID: parentA.ID,
		Sessions:  []session.Summary{parentA, parentB},
		Views:     map[string]*state.SessionView{parentA.ID: {Id: parentA.ID}},
	}

	// 1. 错父会话、错 Owner 均须在任何状态写入前拒绝（不污染 Sessions 与 Views）。
	revBefore := a.SessionListRevision()
	if CollabVerifyChildOwnership(a, pluginsurface.View{PluginID: collabSideChatPluginID, OwnerSessionID: parentA.ID}, sideChildB.ID, false) {
		t.Fatal("错父会话的侧聊子会话必须被拒绝")
	}
	if CollabVerifyChildOwnership(a, pluginsurface.View{PluginID: collabSideChatPluginID, OwnerSessionID: parentA.ID}, subChildA.ID, false) {
		t.Fatal("plume.side-chat 视图不得挂载 Owner=plume.subagents 的子会话")
	}
	if CollabVerifyChildOwnership(a, pluginsurface.View{PluginID: collabSideChatPluginID, OwnerSessionID: parentA.ID}, sshChildA.ID, false) {
		t.Fatal("plume.side-chat 视图不得挂载 Owner=plume.ssh 的子会话")
	}
	// 即使 TaskLedger 误登记了冲突 Owner 的会话，plume.subagents 视图也必须拒绝冲突 Owner。
	_ = rt.Collab.Tasks().Upsert(delivery.TaskRecord{
		ID: "t-conflict", ParentSessionID: parentA.ID, ChildSessionID: sshChildA.ID,
		Owner: collabSubagentsPluginID, Origin: delivery.TaskOriginLocal, State: delivery.TaskRunning,
	})
	if CollabVerifyChildOwnership(a, pluginsurface.View{PluginID: collabSubagentsPluginID, OwnerSessionID: parentA.ID}, sshChildA.ID, true) {
		t.Fatal("plume.subagents 必须显式拒绝 Owner=plume.ssh 的冲突会话")
	}
	if CollabVerifyChildOwnership(a, pluginsurface.View{PluginID: collabSubagentsPluginID, OwnerSessionID: parentA.ID}, sideChildA.ID, true) {
		t.Fatal("plume.subagents 必须显式拒绝 Owner=plume.side-chat 的冲突会话")
	}
	if CollabVerifyChildOwnership(a, pluginsurface.View{OwnerSessionID: parentA.ID}, sshChildA.ID, false) {
		t.Fatal("无头夹具（PluginID 为空）也必须拒绝显式冲突 Owner（plume.ssh）")
	}
	if a.SessionListRevision() != revBefore || len(a.Sessions) != 2 || len(a.Views) != 1 {
		t.Fatalf("拒绝路径绝不可写入 Sessions 或 Views: rev=%d->%d sessions=%d views=%d", revBefore, a.SessionListRevision(), len(a.Sessions), len(a.Views))
	}

	// 2. 合法侧聊与子智能体首帧回查：校验通过后经 InsertSessionSummary + EnsureSessionView 补齐。
	if !CollabVerifyChildOwnership(a, pluginsurface.View{PluginID: collabSideChatPluginID, OwnerSessionID: parentA.ID}, sideChildA.ID, false) {
		t.Fatal("合法 plume.side-chat 子会话首帧回查应通过")
	}
	if _, ok := a.FindSession(sideChildA.ID); !ok || a.Views[sideChildA.ID] == nil {
		t.Fatalf("侧聊首帧回查通过后应补齐摘要与视图: views=%+v", a.Views)
	}
	if !CollabVerifyChildOwnership(a, pluginsurface.View{PluginID: collabSubagentsPluginID, SessionID: parentA.ID}, subChildA.ID, true) {
		t.Fatal("合法 plume.subagents 子会话首帧回查应通过")
	}
	if _, ok := a.FindSession(subChildA.ID); !ok || a.Views[subChildA.ID] == nil {
		t.Fatalf("子智能体首帧回查通过后应补齐摘要与视图: views=%+v", a.Views)
	}

	// 3. 空 Owner 会话在命中有效 TaskLedger 本地归属时允许 plume.subagents 放行并从 Store 补齐。
	_ = rt.Collab.Tasks().Upsert(delivery.TaskRecord{
		ID: "t-unowned", ParentSessionID: parentA.ID, ChildSessionID: unownedSubChildA.ID,
		Owner: collabSubagentsPluginID, Origin: delivery.TaskOriginLocal, State: delivery.TaskRunning,
	})
	if !CollabVerifyChildOwnership(a, pluginsurface.View{PluginID: collabSubagentsPluginID, OwnerSessionID: parentA.ID}, unownedSubChildA.ID, true) {
		t.Fatal("空 Owner 但命中有效 TaskLedger 归属的子智能体应通过校验")
	}
	if _, ok := a.FindSession(unownedSubChildA.ID); !ok || a.Views[unownedSubChildA.ID] == nil {
		t.Fatal("命中 Store 且通过 TaskLedger 归属校验的会话应补齐摘要与视图")
	}

	// 4. 仅存在于 TaskLedger 而不在数据库/内存中的子会话：不凭空伪造数据库摘要。
	_ = rt.Collab.Tasks().Upsert(delivery.TaskRecord{
		ID: "t-ledger-only", ParentSessionID: parentA.ID, ChildSessionID: "ledger-only-child",
		Owner: collabSubagentsPluginID, Origin: delivery.TaskOriginLocal, State: delivery.TaskRunning,
	})
	revBeforeLedger := a.SessionListRevision()
	if !CollabVerifyChildOwnership(a, pluginsurface.View{PluginID: collabSubagentsPluginID, OwnerSessionID: parentA.ID}, "ledger-only-child", true) {
		t.Fatal("合法 TaskLedger 本地子任务归属应返回 true")
	}
	if _, ok := a.FindSession("ledger-only-child"); ok || a.SessionListRevision() != revBeforeLedger || a.Views["ledger-only-child"] != nil {
		t.Fatal("绝不可仅凭 TaskLedger 伪造数据库摘要或空壳视图")
	}

	// 5. 已释放视图必须被拒绝。
	a.Views[sideChildA.ID].Disposed = true
	if CollabVerifyChildOwnership(a, pluginsurface.View{PluginID: collabSideChatPluginID, OwnerSessionID: parentA.ID}, sideChildA.ID, false) {
		t.Fatal("已释放子会话视图必须拒绝挂载")
	}

	// 6. PendingDeletes 拒绝补载：目标处于待删态时绝不向 Sessions 残留孤儿摘要或递增修订号。
	pendingChildA, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: parentA.ID, Owner: collabSideChatPluginID, Title: "Pending Delete Side A",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.SessionList.PendingDeletes = map[string]bool{pendingChildA.ID: true}
	revBeforePending := a.SessionListRevision()
	sessionsBeforePending := len(a.Sessions)
	if CollabVerifyChildOwnership(a, pluginsurface.View{PluginID: collabSideChatPluginID, OwnerSessionID: parentA.ID}, pendingChildA.ID, false) {
		t.Fatal("处于 PendingDeletes 的子会话必须拒绝补载")
	}
	if _, ok := a.FindSession(pendingChildA.ID); ok || a.Views[pendingChildA.ID] != nil ||
		len(a.Sessions) != sessionsBeforePending || a.SessionListRevision() != revBeforePending {
		t.Fatalf("PendingDeletes 拒绝补载不得残留摘要或视图: found=%v view=%v sessions=%d->%d rev=%d->%d",
			ok, a.Views[pendingChildA.ID], sessionsBeforePending, len(a.Sessions), revBeforePending, a.SessionListRevision())
	}
}
