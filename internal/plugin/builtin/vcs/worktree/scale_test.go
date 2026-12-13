// scale_test.go 验证 1,000 条受管工作树列表下的 64 KiB/节点上限分页守卫、翻页绑定精度、
// ContractSpec 热重启收敛及多会话并发竞态安全（无固定休眠等待）。
package worktree

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk/plugintest"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func TestThousandManagedWorktreesScaleBudgetAndPagination(t *testing.T) {
	fb := newFakeWorktreeBackend()
	fb.items = make([]pluginapi.WorktreeManagedItem, 1000)
	for i := 0; i < 1000; i++ {
		sid := fmt.Sprintf("sess-%04d", i)
		item := pluginapi.WorktreeManagedItem{
			SessionID:         sid,
			ProjectID:         "proj-scale",
			HasActiveWorktree: true,
			Branch:            fmt.Sprintf("plume/feature-branch-worktree-%04d", i),
			Base:              "main",
			Root:              fmt.Sprintf("/var/tmp/plume-scale-worktrees/repo-alpha/%s", sid),
			Exists:            i%5 != 0,
			Detached:          i%5 == 0,
			Dirty:             i%7 == 0,
			Conflicted:        i%11 == 0,
			UnmergedCount:     i % 4,
			BehindCount:       i % 3,
			Active:            i < 12,
		}
		if item.Dirty {
			item.Uncommitted = []string{"pkg/a.go", "pkg/b.go"}
		}
		fb.items[i] = item
		fb.statuses[sid] = statusFromManagedItem(item)
	}

	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allWorktreeCaps...),
		plugintest.WithCapabilityHandler(pluginapi.CapWorktree, fb.handle),
	)

	start := time.Now()
	if err := h.MountUI(pluginapi.UIMountRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		Kind:      pluginapi.UISlotNativeSettings,
	}); err != nil {
		t.Fatalf("MountUI(1000 items) failed: %v", err)
	}
	pub, doc := waitForPublishedUI(t, h, "1000-item settings page 1", func(_ pluginapi.UIPublishBody, d uischema.Document) bool {
		return d.Slot == uischema.SlotNativeSettings && d.Badge == "1000"
	})
	elapsed := time.Since(start)

	if len(pub.Document) > uischema.MaxDocumentBytes {
		t.Fatalf("settings document exceeded 64 KiB: %d bytes", len(pub.Document))
	}
	if err := doc.Validate(); err != nil {
		t.Fatalf("1000-item settings document invalid: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("1000-item settings projection too slow: %v", elapsed)
	}
	if _, ok := findNodeByID(doc.Nodes, actionPageNext); !ok {
		t.Fatal("expected pagination next button for 1000-item list")
	}

	// 翻到第 2 页并对第 2 页首条（sess-0008）触发 item_merge_0，核验索引绑定精确命中 sess-0008。
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		ActionID:  actionPageNext,
	}); err != nil {
		t.Fatalf("page_next failed: %v", err)
	}
	waitForPublishedUI(t, h, "1000-item settings page 2", func(p pluginapi.UIPublishBody, d uischema.Document) bool {
		return d.Slot == uischema.SlotNativeSettings && strings.Contains(string(p.Document), "9-16 / 1000")
	})

	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		ActionID:  itemActionMergePrefix + "0",
	}); err != nil {
		t.Fatalf("item_merge_0 on page 2 failed: %v", err)
	}
	fb.mu.Lock()
	mergedSID := fb.lastMergeReq.SessionID
	fb.mu.Unlock()
	if mergedSID != "sess-0008" {
		t.Fatalf("expected page 2 item_merge_0 to target sess-0008, got %q", mergedSID)
	}

	// 翻回第 1 页核验边界恢复。
	if err := h.TriggerUIAction(pluginapi.UIActionRequest{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		ActionID:  actionPagePrev,
	}); err != nil {
		t.Fatalf("page_prev failed: %v", err)
	}
	waitForPublishedUI(t, h, "1000-item settings back to page 1", func(p pluginapi.UIPublishBody, d uischema.Document) bool {
		return d.Slot == uischema.SlotNativeSettings && strings.Contains(string(p.Document), "1-8 / 1000")
	})
}

func TestContractSpecRepeatedRestartAndConcurrentRace(t *testing.T) {
	manifest, runStream := ContractSpec(pluginapi.Identity{
		ID:      "acme.worktree-restart",
		Version: "1.2.0",
	})
	if manifest.ID != "acme.worktree-restart" || runStream == nil {
		t.Fatalf("unexpected ContractSpec: %+v", manifest)
	}
	for round := 0; round < 2; round++ {
		h2pR, h2pW := io.Pipe()
		p2hR, p2hW := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			err := runStream(ctx, h2pR, p2hW)
			_ = p2hW.Close()
			done <- err
		}()
		cancel()
		_ = h2pW.Close()
		_ = p2hR.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("ContractSpec round %d did not exit cleanly", round)
		}
	}

	// 并发竞态压测：同时发起多会话 status/deleteNote/locale/事件刷新，零数据竞争。
	fb := newFakeWorktreeBackend()
	for i := 0; i < 4; i++ {
		sid := fmt.Sprintf("s-race-%d", i)
		fb.statuses[sid] = pluginapi.WorktreeStatusResponse{
			SessionID:         sid,
			HasActiveWorktree: true,
			Branch:            "plume/race-" + sid,
			Base:              "main",
			Exists:            true,
			UnmergedCount:     1,
		}
	}
	srv, _ := NewServer(pluginapi.Identity{})
	h := plugintest.New(t, srv,
		plugintest.WithCapabilities(allWorktreeCaps...),
		plugintest.WithCapabilityHandler(pluginapi.CapWorktree, fb.handle),
	)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		sid := fmt.Sprintf("s-race-%d", i)
		wg.Add(1)
		go func(id string, idx int) {
			defer wg.Done()
			_ = h.EmitHook(pluginapi.HookEvent{
				Name:      pluginapi.EventSessionOpened,
				EventID:   fmt.Sprintf("ev-race-%d", idx),
				SessionID: id,
			})
			_ = h.EmitHook(pluginapi.HookEvent{
				Name:      pluginapi.EventTurnFinished,
				EventID:   fmt.Sprintf("ev-turn-%d", idx),
				SessionID: id,
				TurnID:    fmt.Sprintf("turn-%d", idx),
				Outcome:   pluginapi.OutcomeCompleted,
			})
			_, _ = h.CallUIRPC(pluginapi.UIRPCRequest{
				SurfaceID: DeleteNoteSlotID,
				Method:    rpcMethodDeleteNote,
				SessionID: id,
				Args:      json.RawMessage(fmt.Sprintf(`{"sessionId":%q}`, id)),
			})
			_ = h.EmitStateSync(pluginapi.StateSyncBody{
				Scope: pluginapi.StateScopeLocale,
				Data:  json.RawMessage(`{"locale":"en"}`),
			})
		}(sid, i)
	}
	wg.Wait()

	// 同步屏障等待异步通知排空（仅对可重试 CodeBusy 退避），确认服务仍健康响应。
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		_, err := h.CallUIRPC(pluginapi.UIRPCRequest{
			SurfaceID: SettingsSlotID,
			Method:    rpcMethodGetConfig,
		})
		if err == nil {
			break
		}
		var perr *pluginapi.Error
		if !errors.As(err, &perr) || perr.Code != pluginapi.CodeBusy {
			t.Fatalf("worktree.get_config after concurrent race failed: %v", err)
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting for ui/event channel drain: %v", err)
		}
	}
}
