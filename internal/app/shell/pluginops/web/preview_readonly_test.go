// preview_readonly_test.go 独立验证交互网页预览（CapWebPreview）全链路及 A018：
// 只读会话（归档/子会话）与计划模式（持久化与纯内存模式）严格阻断预览写操作，且不污染已有状态。
package web

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	webpreview "plume/internal/plugin/builtin/web/preview"
	"plume/internal/plugin/runtime/capext"
)

func assertPreviewWriteBlocked(
	t *testing.T,
	host *Host,
	lease capext.WebLease,
	snapID string,
	sendCount *atomic.Int32,
	label string,
) {
	t.Helper()
	ctx := context.Background()

	// 1. 更新 Schema 必须被阻断。
	if _, err := host.PreviewSetTweaks(ctx, lease, pluginapi.WebPreviewSetTweaksRequest{
		SnapshotID: snapID,
		Schema: &pluginapi.PreviewTweakSchema{
			Groups: []pluginapi.PreviewTweakGroup{{
				ID: "g1", Title: "G1",
				Controls: []pluginapi.PreviewTweakControl{{Key: "k", Label: "K", Type: "slider", Value: 1, Min: 0, Max: 10, Step: 1}},
			}},
		},
	}); !errors.Is(err, capext.ErrWebPermissionDenied) {
		t.Fatalf("%s: PreviewSetTweaks(Schema) want ErrWebPermissionDenied, got %v", label, err)
	}

	// 2. 修改参数 Values 必须被阻断。
	if _, err := host.PreviewSetTweaks(ctx, lease, pluginapi.WebPreviewSetTweaksRequest{
		SnapshotID: snapID,
		Values:     map[string]any{"speed": 4.0},
	}); !errors.Is(err, capext.ErrWebPermissionDenied) {
		t.Fatalf("%s: PreviewSetTweaks(Values) want ErrWebPermissionDenied, got %v", label, err)
	}

	// 3. 重置参数 Reset 必须被阻断。
	if _, err := host.PreviewSetTweaks(ctx, lease, pluginapi.WebPreviewSetTweaksRequest{
		SnapshotID: snapID,
		Reset:      true,
	}); !errors.Is(err, capext.ErrWebPermissionDenied) {
		t.Fatalf("%s: PreviewSetTweaks(Reset) want ErrWebPermissionDenied, got %v", label, err)
	}

	// 4. 持久化状态 State 必须被阻断且不改写存储。
	if _, err := host.PreviewSetTweaks(ctx, lease, pluginapi.WebPreviewSetTweaksRequest{
		SnapshotID: snapID,
		State:      json.RawMessage(`{"tampered":true}`),
		MarkDirty:  true,
	}); !errors.Is(err, capext.ErrWebPermissionDenied) {
		t.Fatalf("%s: PreviewSetTweaks(State) want ErrWebPermissionDenied, got %v", label, err)
	}

	// 5. 发送调参消息 SendText 必须被阻断且零发送。
	beforeSend := sendCount.Load()
	if _, err := host.PreviewSetTweaks(ctx, lease, pluginapi.WebPreviewSetTweaksRequest{
		SnapshotID: snapID,
		SendText:   "请应用新参数",
	}); !errors.Is(err, capext.ErrWebPermissionDenied) {
		t.Fatalf("%s: PreviewSetTweaks(SendText) want ErrWebPermissionDenied, got %v", label, err)
	}
	if sendCount.Load() != beforeSend {
		t.Fatalf("%s: blocked SendText must not invoke SendSessionMessage", label)
	}

	// 6. PreviewControl 写类销毁动作 close 必须被阻断，只读浏览动作 activate 仍可正常执行并返回 ReadOnly=true。
	if _, err := host.PreviewControl(ctx, lease, pluginapi.WebPreviewControlRequest{
		SnapshotID: snapID,
		SurfaceID:  "ext:plume.preview:preview-card",
		Op:         "close",
	}); !errors.Is(err, capext.ErrWebPermissionDenied) {
		t.Fatalf("%s: PreviewControl(close) want ErrWebPermissionDenied, got %v", label, err)
	}
	viewArt, err := host.PreviewControl(ctx, lease, pluginapi.WebPreviewControlRequest{
		SnapshotID: snapID,
		SurfaceID:  "ext:plume.preview:preview-card",
		Op:         "activate",
	})
	if err != nil || !viewArt.ReadOnly {
		t.Fatalf("%s: PreviewControl(activate) should remain viewable with ReadOnly=true, err=%v art=%+v", label, err, viewArt)
	}
}

// TestPreviewReadOnlyAndPlanModeBlockWrites 验证 A018：
// 归档只读会话、子会话与计划模式（含 SQLite 持久化与纯 UI 内存态）均严格阻断预览写操作。
func TestPreviewReadOnlyAndPlanModeBlockWrites(t *testing.T) {
	ctx := context.Background()
	lease := capext.WebLease{PluginID: webpreview.PluginID, InstanceGen: 1}

	t.Run("sqlite_archived_subsession_and_plan_mode", func(t *testing.T) {
		app, rt, store, dataDir := newTestRuntimeWithStore(t, true)
		var sendCount atomic.Int32
		drv := newFakeWebDriver(t)
		host := New(Deps{
			App:     app,
			RT:      rt,
			DataDir: dataDir,
			Driver:  drv,
			SendSessionMessage: func(*state.SessionView, string, commands.Delivery) bool {
				sendCount.Add(1)
				return true
			},
		})
		t.Cleanup(host.Close)

		// 1. 归档会话
		archSess, err := store.Create(ctx)
		if err != nil {
			t.Fatalf("create archived session: %v", err)
		}
		if _, err := host.PreviewCreate(ctx, lease, pluginapi.WebPreviewCreateRequest{
			SnapshotID: "snap-arch",
			SessionID:  archSess.ID,
			Title:      "Archived Card",
			HTML:       "<div>arch</div>",
		}); err != nil {
			t.Fatalf("PreviewCreate arch: %v", err)
		}
		if _, err := store.SetArchived(ctx, archSess.ID, true); err != nil {
			t.Fatalf("SetArchived: %v", err)
		}
		assertPreviewWriteBlocked(t, host, lease, "snap-arch", &sendCount, "archived_session")

		// 2. 子会话
		parentSess, err := store.Create(ctx)
		if err != nil {
			t.Fatalf("create parent session: %v", err)
		}
		childSess, err := store.CreateWithOptions(ctx, session.CreateOptions{
			ParentID: parentSess.ID,
			Owner:    "subagent-test",
		})
		if err != nil {
			t.Fatalf("create child session: %v", err)
		}
		if _, err := host.PreviewCreate(ctx, lease, pluginapi.WebPreviewCreateRequest{
			SnapshotID: "snap-child",
			SessionID:  childSess.ID,
			Title:      "Child Card",
			HTML:       "<div>child</div>",
		}); err != nil {
			t.Fatalf("PreviewCreate child: %v", err)
		}
		assertPreviewWriteBlocked(t, host, lease, "snap-child", &sendCount, "child_session")

		// 3. 持久化计划模式
		planSess, err := store.Create(ctx)
		if err != nil {
			t.Fatalf("create plan session: %v", err)
		}
		if _, err := host.PreviewCreate(ctx, lease, pluginapi.WebPreviewCreateRequest{
			SnapshotID: "snap-plan",
			SessionID:  planSess.ID,
			Title:      "Plan Card",
			HTML:       "<div>plan</div>",
		}); err != nil {
			t.Fatalf("PreviewCreate plan: %v", err)
		}
		if err := store.UpdateContext(ctx, planSess.ID, func(rec *session.ContextRecord) {
			rec.PlanMode = true
		}); err != nil {
			t.Fatalf("UpdateContext PlanMode: %v", err)
		}
		assertPreviewWriteBlocked(t, host, lease, "snap-plan", &sendCount, "sqlite_plan_mode")

		// 验证状态未被篡改写入（初始空态保持 StateVersion==0、DirtyForModel==false 与默认 "{}"）。
		gotSnap, err := host.PreviewGet(ctx, lease, pluginapi.WebPreviewGetRequest{SnapshotID: "snap-plan"})
		if err != nil || !gotSnap.ReadOnly || gotSnap.StateVersion != 0 || gotSnap.DirtyForModel ||
			gotSnap.Tweak != nil || string(gotSnap.State) != "{}" {
			t.Fatalf("blocked writes must leave state intact: err=%v art=%+v", err, gotSnap)
		}
	})

	t.Run("memory_plan_mode_without_store", func(t *testing.T) {
		app, rt, _, dataDir := newTestRuntimeWithStore(t, false)
		sid := "sess-mem-plan"
		app.Views[sid] = &state.SessionView{Id: sid}
		app.CommitActiveSession(sid)
		turnhost.SetSessionPlanMode(app, sid, true)

		var sendCount atomic.Int32
		drv := newFakeWebDriver(t)
		host := New(Deps{
			App:     app,
			RT:      rt,
			DataDir: dataDir,
			Driver:  drv,
			SendSessionMessage: func(*state.SessionView, string, commands.Delivery) bool {
				sendCount.Add(1)
				return true
			},
		})
		t.Cleanup(host.Close)

		if _, err := host.PreviewCreate(ctx, lease, pluginapi.WebPreviewCreateRequest{
			SnapshotID: "snap-mem-plan",
			SessionID:  sid,
			Title:      "Mem Plan Card",
			HTML:       "<div>mem-plan</div>",
		}); err != nil {
			t.Fatalf("PreviewCreate mem-plan: %v", err)
		}
		assertPreviewWriteBlocked(t, host, lease, "snap-mem-plan", &sendCount, "memory_plan_mode")
	})
}

func TestPreviewWritableLifecycleAndClipboardFailurePropagation(t *testing.T) {
	ctx := context.Background()
	app, rt, store, dataDir := newTestRuntimeWithStore(t, true)
	sess, err := store.Create(ctx)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	app.CommitActiveSession(sess.ID)
	app.Views[sess.ID] = &state.SessionView{Id: sess.ID}

	var sentTexts []string
	var clipErr atomic.Bool
	app.Host.WriteClipboardImage = func([]byte) error {
		if clipErr.Load() {
			return errors.New("clipboard denied")
		}
		return nil
	}

	drv := newFakeWebDriver(t)
	host := New(Deps{
		App:     app,
		RT:      rt,
		DataDir: dataDir,
		Driver:  drv,
		SendSessionMessage: func(_ *state.SessionView, text string, _ commands.Delivery) bool {
			sentTexts = append(sentTexts, text)
			return true
		},
	})
	t.Cleanup(host.Close)

	lease := capext.WebLease{PluginID: webpreview.PluginID, InstanceGen: 1}
	createResp, err := host.PreviewCreate(ctx, lease, pluginapi.WebPreviewCreateRequest{
		SnapshotID: "snap-ok",
		SessionID:  sess.ID,
		Title:      "Writable Widget",
		HTML:       "<h1>ok</h1>",
		Check:      true,
	})
	if err != nil || !createResp.OK || createResp.Artifact.ReadOnly {
		t.Fatalf("PreviewCreate failed: err=%v resp=%+v", err, createResp)
	}

	// 正常会话下调参、落状态、发送与排空脏状态全通过。
	art, err := host.PreviewSetTweaks(ctx, lease, pluginapi.WebPreviewSetTweaksRequest{
		SnapshotID: "snap-ok",
		Values:     map[string]any{"gain": 0.8},
		State:      json.RawMessage(`{"gain":0.8}`),
		MarkDirty:  true,
		SendText:   "gain=0.8",
	})
	if err != nil || art.ReadOnly || len(sentTexts) != 1 || sentTexts[0] != "gain=0.8" {
		t.Fatalf("PreviewSetTweaks failed: err=%v art=%+v sent=%v", err, art, sentTexts)
	}

	dirty, err := host.PreviewDrainDirty(ctx, lease, pluginapi.WebPreviewDrainDirtyRequest{SessionID: sess.ID})
	if err != nil || len(dirty.Changes) != 1 {
		t.Fatalf("PreviewDrainDirty failed: err=%v resp=%+v", err, dirty)
	}

	// 剪贴板写入失败时绝不得伪造成功。
	clipErr.Store(true)
	if _, err := host.PreviewCapture(ctx, lease, pluginapi.WebPreviewCaptureRequest{
		SnapshotID: "snap-ok",
		FullPage:   true,
	}); err == nil {
		t.Fatal("PreviewCapture(FullPage) must propagate clipboard write error")
	}

	// 过期 MountSeq 必须被 PreviewControl 拒绝。
	host.Service().SyncSurfaceMountSeq(ToDeskWebLease(lease), "ext:plume.preview:preview-panel", true, 5, state.MainWindowID, false, nil)
	if _, err := host.PreviewControl(ctx, lease, pluginapi.WebPreviewControlRequest{
		SnapshotID: "snap-ok",
		SurfaceID:  "ext:plume.preview:preview-panel",
		MountSeq:   4,
		Op:         "move_to_panel",
	}); !errors.Is(err, capext.ErrWebInvalidArgument) {
		t.Fatalf("stale mountSeq want ErrWebInvalidArgument, got %v", err)
	}

	// 级联删除会话应清空快照。
	if err := host.PreviewDeleteSession(ctx, lease, pluginapi.WebPreviewDeleteSessionRequest{SessionID: sess.ID}); err != nil {
		t.Fatalf("PreviewDeleteSession failed: %v", err)
	}
	listResp, err := host.PreviewList(ctx, lease, pluginapi.WebPreviewListRequest{SessionID: sess.ID})
	if err != nil || listResp.Total != 0 {
		t.Fatalf("PreviewList after delete want 0, got err=%v resp=%+v", err, listResp)
	}
}
