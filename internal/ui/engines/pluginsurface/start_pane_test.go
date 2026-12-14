// start_pane_test.go 验证 start_pane_item 纯 L2 投影的会话作用域隔离、确定性排序、
// 防旧代际/旧修订动作派发与内容指纹变更检测。
package pluginsurface

import (
	"testing"

	"github.com/wJiaaa/plume/pkg/uischema"
)

func makeStartPaneSurface(owner, gen, surfaceID, surfSID string, rev uint64, disabled bool, item uischema.StartPaneItem) Surface {
	it := item
	return Surface{
		Owner:      owner,
		OwnerName:  owner + "-display",
		Generation: gen,
		SurfaceID:  surfaceID,
		SessionID:  surfSID,
		Revision:   rev,
		Document: uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotStartPaneItem,
			ID:            item.ID,
			Disabled:      disabled,
			StartPaneItem: &it,
		},
	}
}

func TestStartPaneItemsScopeSortAndFingerprint(t *testing.T) {
	st := NewState(nil)
	if fp := st.StartPaneFingerprint(); fp != 0 {
		t.Fatalf("empty StartPaneFingerprint = %d, want 0", fp)
	}

	st.SetSurfaces([]Surface{
		makeStartPaneSurface("plugin.b", "gen-1", "sp-b", "", 1, false, uischema.StartPaneItem{
			ID: "item-global-b", Kind: "artifact", Title: "Global B", Order: 10, UpdatedAt: 100,
		}),
		makeStartPaneSurface("plugin.a", "gen-1", "sp-a1", "", 1, false, uischema.StartPaneItem{
			ID: "item-global-a-old", Kind: "document", Title: "Global A Old", Order: 10, UpdatedAt: 100,
		}),
		makeStartPaneSurface("plugin.a", "gen-1", "sp-a2", "", 1, false, uischema.StartPaneItem{
			ID: "item-global-a-new", Kind: "review", Title: "Global A New", Order: 10, UpdatedAt: 200,
		}),
		makeStartPaneSurface("plugin.top", "gen-1", "sp-top", "", 1, false, uischema.StartPaneItem{
			ID: "item-first", Kind: "pr", Title: "Priority PR", Order: 1, UpdatedAt: 50,
		}),
		makeStartPaneSurface("plugin.scoped", "gen-1", "session:sess-a:brief", "sess-a", 2, false, uischema.StartPaneItem{
			ID: "item-sess-a", Kind: "review", Title: "Review Brief A", SessionID: "sess-a", TargetPath: "review/intent.md", Order: 5, UpdatedAt: 300,
		}),
		makeStartPaneSurface("plugin.scoped", "gen-1", "sp-b-only", "", 2, false, uischema.StartPaneItem{
			ID: "item-only-item-sid", Kind: "subagent", Title: "Task B", SessionID: "sess-b", Order: 5, UpdatedAt: 300,
		}),
		makeStartPaneSurface("plugin.disabled", "gen-1", "session:sess-a:cleared", "sess-a", 3, true, uischema.StartPaneItem{
			ID: "item-disabled", Kind: "review", Title: "Cleared", SessionID: "sess-a", Order: 0,
		}),
	})

	fp1 := st.StartPaneFingerprint()
	if fp1 == 0 {
		t.Fatalf("non-empty StartPaneFingerprint should be non-zero")
	}

	gotA := st.StartPaneItems("sess-a")
	wantOrderA := []string{"item-first", "item-sess-a", "item-global-a-new", "item-global-a-old", "item-global-b"}
	if len(gotA) != len(wantOrderA) {
		t.Fatalf("StartPaneItems(sess-a) len = %d, want %d: %+v", len(gotA), len(wantOrderA), gotA)
	}
	for i, wantID := range wantOrderA {
		if gotA[i].ID != wantID {
			t.Fatalf("sess-a[%d].ID = %q, want %q", i, gotA[i].ID, wantID)
		}
	}

	gotB := st.StartPaneItems("sess-b")
	wantOrderB := []string{"item-first", "item-only-item-sid", "item-global-a-new", "item-global-a-old", "item-global-b"}
	if len(gotB) != len(wantOrderB) {
		t.Fatalf("StartPaneItems(sess-b) len = %d, want %d: %+v", len(gotB), len(wantOrderB), gotB)
	}
	for i, wantID := range wantOrderB {
		if gotB[i].ID != wantID {
			t.Fatalf("sess-b[%d].ID = %q, want %q", i, gotB[i].ID, wantID)
		}
	}

	// 空会话查询仅返回全局条目，不得漏出任何绑定 Surface.SessionID 或 StartPaneItem.SessionID 的项。
	gotEmpty := st.StartPaneItems("")
	wantOrderEmpty := []string{"item-first", "item-global-a-new", "item-global-a-old", "item-global-b"}
	if len(gotEmpty) != len(wantOrderEmpty) {
		t.Fatalf("StartPaneItems(\"\") len = %d, want %d: %+v", len(gotEmpty), len(wantOrderEmpty), gotEmpty)
	}
	for i, wantID := range wantOrderEmpty {
		if gotEmpty[i].ID != wantID {
			t.Fatalf("empty[%d].ID = %q, want %q", i, gotEmpty[i].ID, wantID)
		}
	}

	// 更新 Badge 或 SurfaceID 后指纹均必须变化。
	st.SetSurfaces([]Surface{
		makeStartPaneSurface("plugin.top", "gen-1", "sp-top", "", 2, false, uischema.StartPaneItem{
			ID: "item-first", Kind: "pr", Title: "Priority PR", Badge: "Merged", Order: 1, UpdatedAt: 50,
		}),
	})
	fp2 := st.StartPaneFingerprint()
	if fp2 == 0 || fp2 == fp1 {
		t.Fatalf("StartPaneFingerprint did not change after update: fp1=%d fp2=%d", fp1, fp2)
	}
	st.SetSurfaces([]Surface{
		makeStartPaneSurface("plugin.top", "gen-1", "sp-top-v2", "", 2, false, uischema.StartPaneItem{
			ID: "item-first", Kind: "pr", Title: "Priority PR", Badge: "Merged", Order: 1, UpdatedAt: 50,
		}),
	})
	fpSurfaceChanged := st.StartPaneFingerprint()
	if fpSurfaceChanged == fp2 {
		t.Fatalf("StartPaneFingerprint must include SurfaceID: fp2=%d fpSurfaceChanged=%d", fp2, fpSurfaceChanged)
	}

	// 清空后归零。
	st.SetSurfaces(nil)
	if fp3 := st.StartPaneFingerprint(); fp3 != 0 {
		t.Fatalf("cleared StartPaneFingerprint = %d, want 0", fp3)
	}
}

func TestTriggerStartPaneItemValidationAndGuards(t *testing.T) {
	st := NewState(nil)
	var (
		calledOwner     string
		calledGen       string
		calledSurfaceID string
		calledSessionID string
		calledEvent     uischema.ActionEvent
		callCount       int
	)
	st.SetActionCallback(func(owner, generation, surfaceID, sessionID string, ev uischema.ActionEvent) error {
		callCount++
		calledOwner = owner
		calledGen = generation
		calledSurfaceID = surfaceID
		calledSessionID = sessionID
		calledEvent = ev
		return nil
	})

	st.SetSurfaces([]Surface{
		makeStartPaneSurface("plugin.demo", "gen-2", "session:sess-1:brief-1", "sess-1", 4, false, uischema.StartPaneItem{
			ID:        "brief-1",
			Kind:      "review",
			Title:     "Review Brief",
			SessionID: "sess-1",
			ActionID:  "open_intent",
		}),
	})

	items := st.StartPaneItems("sess-1")
	if len(items) != 1 {
		t.Fatalf("expected 1 start pane item, got %d", len(items))
	}
	entry := items[0]
	if entry.SurfaceID != "session:sess-1:brief-1" {
		t.Fatalf("StartPaneEntry.SurfaceID = %q, want %q", entry.SurfaceID, "session:sess-1:brief-1")
	}

	// 未注入宿主手势签发器时必须拒绝触发，绝不伪造 ui:%d:%d。
	if err := st.TriggerStartPaneItem(entry); err == nil {
		t.Fatalf("expected error when host gesture issuer is not configured")
	}
	if callCount != 0 {
		t.Fatalf("missing gesture issuer must not invoke callback, got count=%d", callCount)
	}

	var issuedSurfaceID, issuedActionID, issuedTargetID string
	st.SetGestureIssuer(func(owner, generation, surfaceID, actionID, targetID string) (string, error) {
		issuedSurfaceID = surfaceID
		issuedActionID = actionID
		issuedTargetID = targetID
		return "host-sp-token-1", nil
	})

	if err := st.TriggerStartPaneItem(entry); err != nil {
		t.Fatalf("TriggerStartPaneItem valid failed: %v", err)
	}
	if callCount != 1 || calledOwner != "plugin.demo" || calledGen != "gen-2" ||
		calledSurfaceID != "session:sess-1:brief-1" || calledSessionID != "sess-1" ||
		calledEvent.DocumentID != "brief-1" || calledEvent.Slot != uischema.SlotStartPaneItem ||
		calledEvent.Revision != 4 || calledEvent.ActionID != "open_intent" || calledEvent.GestureToken != "host-sp-token-1" {
		t.Fatalf("unexpected dispatched action: count=%d owner=%q gen=%q sid=%q sess=%q ev=%+v",
			callCount, calledOwner, calledGen, calledSurfaceID, calledSessionID, calledEvent)
	}
	if issuedSurfaceID != "session:sess-1:brief-1" || issuedActionID != "open_intent" || issuedTargetID != "brief-1" {
		t.Fatalf("unexpected gesture issuer args: surfaceID=%q actionID=%q targetID=%q", issuedSurfaceID, issuedActionID, issuedTargetID)
	}

	// SurfaceID 失配必须被拒绝。
	wrongSurf := entry
	wrongSurf.SurfaceID = "session:sess-1:other"
	if err := st.TriggerStartPaneItem(wrongSurf); err == nil {
		t.Fatalf("expected error on surfaceID mismatch")
	}

	// 旧代际必须被拒绝且不触发回调。
	staleGen := entry
	staleGen.Generation = "gen-1"
	if err := st.TriggerStartPaneItem(staleGen); err == nil {
		t.Fatalf("expected error on generation mismatch")
	}

	// 旧修订必须被拒绝且不触发回调。
	staleRev := entry
	staleRev.Revision = 3
	if err := st.TriggerStartPaneItem(staleRev); err == nil {
		t.Fatalf("expected error on revision mismatch")
	}

	// 不存在的条目必须返回错误。
	missing := entry
	missing.DocumentID = "does-not-exist"
	if err := st.TriggerStartPaneItem(missing); err == nil {
		t.Fatalf("expected error on missing surface")
	}

	if callCount != 1 {
		t.Fatalf("stale/missing triggers must not invoke callback, got count=%d", callCount)
	}
}
