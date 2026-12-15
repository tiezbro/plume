// worktree_collab_parent_queue_test.go 覆盖父队列 send_now / transfer_to_child 定向路由及侧聊截断精准级联清理。
package capext

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/core/agent/delivery"
	"plume/internal/core/session"
)

func TestParentQueueSendNowAndTransferToChild(t *testing.T) {
	ctx := context.Background()
	var sendNowCalls, transferCalls, fallbackCalls int
	var gotParent, gotChild, gotItem string

	ops := NewDefaultParentQueueOps(ParentQueueConfig{
		SendQueueItemNow: func(_ context.Context, parentID, itemID string) error {
			sendNowCalls++
			gotParent, gotItem = parentID, itemID
			return nil
		},
		TransferQueueItem: func(_ context.Context, parentID, childID, itemID string) error {
			transferCalls++
			gotParent, gotChild, gotItem = parentID, childID, itemID
			return nil
		},
		SendSession: func(_ context.Context, _, _ string) (string, error) {
			fallbackCalls++
			return "turn-fallback", nil
		},
	})

	resp, err := ops.Send(ctx, "plume.side-chat", pluginapi.ParentEnqueueRequest{
		ParentSessionID: "sess-parent",
		DeliverMode:     pluginapi.ParentDeliverModeSend,
		Origin:          ParentDeliverModeSendNow,
		TaskID:          "q-100",
		Text:            "q-100",
	})
	if err != nil || !resp.OK || resp.QueueItemID != "q-100" {
		t.Fatalf("send_now failed: resp=%+v err=%v", resp, err)
	}
	if sendNowCalls != 1 || fallbackCalls != 0 || gotParent != "sess-parent" || gotItem != "q-100" {
		t.Fatalf("unexpected send_now routing: sendNow=%d fallback=%d parent=%q item=%q", sendNowCalls, fallbackCalls, gotParent, gotItem)
	}

	resp, err = ops.Send(ctx, "plume.side-chat", pluginapi.ParentEnqueueRequest{
		ParentSessionID: "sess-parent",
		ChildID:         "sess-child",
		DeliverMode:     pluginapi.ParentDeliverModeSend,
		Origin:          ParentDeliverModeTransferToChild,
		TaskID:          "q-200",
		Text:            "q-200",
	})
	if err != nil || !resp.OK || resp.QueueItemID != "q-200" {
		t.Fatalf("transfer_to_child failed: resp=%+v err=%v", resp, err)
	}
	if transferCalls != 1 || fallbackCalls != 0 || gotParent != "sess-parent" || gotChild != "sess-child" || gotItem != "q-200" {
		t.Fatalf("unexpected transfer routing: transfer=%d fallback=%d parent=%q child=%q item=%q", transferCalls, fallbackCalls, gotParent, gotChild, gotItem)
	}

	unconfigured := NewDefaultParentQueueOps(ParentQueueConfig{})
	_, err = unconfigured.Send(ctx, "plume.side-chat", pluginapi.ParentEnqueueRequest{
		ParentSessionID: "sess-parent",
		ChildID:         "sess-child",
		DeliverMode:     pluginapi.ParentDeliverModeSend,
		Origin:          ParentDeliverModeTransferToChild,
		TaskID:          "q-200",
		Text:            "q-200",
	})
	var apiErr *pluginapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != pluginapi.CodeUnsupported {
		t.Fatalf("expected CodeUnsupported when handler unset, got %v", err)
	}
}

func TestParentQueueCascadeSideChatTruncatedPrecision(t *testing.T) {
	ctx := context.Background()
	store := openTestSessionStore(t)
	parent, err := store.CreateWithOptions(ctx, session.CreateOptions{Title: "Main", TitleEdited: true})
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	childA, err := store.CreateWithOptions(ctx, session.CreateOptions{ParentID: parent.ID, Owner: "plume.side-chat"})
	if err != nil {
		t.Fatalf("create childA: %v", err)
	}
	childB, err := store.CreateWithOptions(ctx, session.CreateOptions{ParentID: parent.ID, Owner: "plume.side-chat"})
	if err != nil {
		t.Fatalf("create childB: %v", err)
	}

	ledger := delivery.NewTaskLedger()
	if err := ledger.Upsert(delivery.TaskRecord{
		ID: "task-a1", ParentSessionID: parent.ID, ChildSessionID: childA.ID,
		ToolCallID: "call-1", Owner: "plume.side-chat", State: delivery.TaskQueued,
	}); err != nil {
		t.Fatalf("upsert task-a1: %v", err)
	}
	if err := ledger.Upsert(delivery.TaskRecord{
		ID: "task-a2", ParentSessionID: parent.ID, ChildSessionID: childA.ID,
		ToolCallID: "call-2", Owner: "plume.side-chat", State: delivery.TaskQueued,
	}); err != nil {
		t.Fatalf("upsert task-a2: %v", err)
	}
	if err := ledger.Upsert(delivery.TaskRecord{
		ID: "task-b1", ParentSessionID: parent.ID, ChildSessionID: childB.ID,
		ToolCallID: "call-1", Owner: "plume.side-chat", State: delivery.TaskQueued,
	}); err != nil {
		t.Fatalf("upsert task-b1: %v", err)
	}

	var syncedRemoved []string
	ops := NewDefaultParentQueueOps(ParentQueueConfig{
		Store: store, TaskLedger: ledger,
		SyncQueueRemove: func(_ context.Context, _ string, removedIDs []string) error {
			syncedRemoved = append(syncedRemoved, removedIDs...)
			return nil
		},
	})

	enqueue := func(childID, taskID, text string) string {
		t.Helper()
		resp, err := ops.Enqueue(ctx, "plume.side-chat", pluginapi.ParentEnqueueRequest{
			ParentSessionID: parent.ID, ChildID: childID, TaskID: taskID, Text: text, Origin: "side-chat",
		})
		if err != nil {
			t.Fatalf("enqueue %s: %v", taskID, err)
		}
		return resp.QueueItemID
	}
	qA1 := enqueue(childA.ID, "task-a1", "from a1")
	qA2 := enqueue(childA.ID, "task-a2", "from a2")
	qA3 := enqueue(childA.ID, "call-3", "raw call-3")
	qB1 := enqueue(childB.ID, "task-b1", "from b1")

	res, err := ops.CascadeSideChatTruncated(ctx, parent.ID, childA.ID, []string{"call-1", "call-3"})
	if err != nil {
		t.Fatalf("CascadeSideChatTruncated: %v", err)
	}
	if !slices.Equal(res.CancelledTaskIDs, []string{"task-a1"}) {
		t.Fatalf("expected only task-a1 cancelled, got %v", res.CancelledTaskIDs)
	}
	if rec, _ := ledger.Get("task-a1"); rec.State != delivery.TaskStopped || rec.StopReason != delivery.TaskStopParentTruncated {
		t.Fatalf("task-a1 should be stopped by truncation, got %+v", rec)
	}
	if rec, _ := ledger.Get("task-a2"); rec.State != delivery.TaskQueued {
		t.Fatalf("task-a2 should remain queued, got %+v", rec)
	}
	if rec, _ := ledger.Get("task-b1"); rec.State != delivery.TaskQueued {
		t.Fatalf("task-b1 (sibling child) should remain queued, got %+v", rec)
	}
	if !slices.Contains(res.ClearedQueueIDs, qA1) || !slices.Contains(res.ClearedQueueIDs, qA3) || len(res.ClearedQueueIDs) != 2 {
		t.Fatalf("expected only qA1 & qA3 cleared, got %v (synced=%v)", res.ClearedQueueIDs, syncedRemoved)
	}
	remaining, err := store.ListQueue(ctx, parent.ID)
	if err != nil {
		t.Fatalf("ListQueue: %v", err)
	}
	if len(remaining) != 2 || remaining[0].ID != qA2 || remaining[1].ID != qB1 {
		t.Fatalf("expected only qA2 & qB1 remaining, got %+v", remaining)
	}
}

func TestParentQueueEnqueuePopulatesSubagentDeliveryMeta(t *testing.T) {
	ctx := context.Background()
	store := openTestSessionStore(t)
	parent, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	child, err := store.CreateWithOptions(ctx, session.CreateOptions{
		ParentID: parent.ID,
		Owner:    "plume.subagents",
	})
	if err != nil {
		t.Fatalf("create child: %v", err)
	}

	ops := NewDefaultParentQueueOps(ParentQueueConfig{Store: store})
	if _, err := ops.Enqueue(ctx, "plume.subagents", pluginapi.ParentEnqueueRequest{
		ParentSessionID: parent.ID,
		ChildID:         child.ID,
		TaskID:          "sa-meta-1",
		Origin:          "subagent",
		Title:           "梳理插件契约边界",
		Text:            "<subagent_result id=\"sa-meta-1\" agent=\"explore\" status=\"done\">\nok\n</subagent_result>",
	}); err != nil {
		t.Fatalf("enqueue subagent result: %v", err)
	}

	items, err := store.ListQueue(ctx, parent.ID)
	if err != nil {
		t.Fatalf("list queue: %v", err)
	}
	if len(items) != 1 || items[0].Delivery == nil {
		t.Fatalf("expected queued item with delivery meta, got %+v", items)
	}
	got := items[0].Delivery
	if got.Kind != "subagent" || got.Summary != "梳理插件契约边界" || got.FromPlugin != "plume.subagents" || got.SourceSession != child.ID || got.ToolCallID != "sa-meta-1" {
		t.Fatalf("subagent delivery meta mismatch: got=%+v", got)
	}
}
