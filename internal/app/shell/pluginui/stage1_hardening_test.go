// stage1_hardening_test.go 覆盖核心运行时安全与时序不变量：
// 单源一次性手势登记表防复用/错插件/错代际/错序号/过期校验、挂载在途事件暂存与按序补发、
// 移窗 SyncNativeViewMountSeq 重挂同步、精确 (SurfaceID, MountSeq) 卸载与原生关闭守卫、
// 目录 Origin 指纹与过期闭包拒投、以及多窗口 WindowID 透传与卸载清理。
package pluginui

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func mustJSONRaw(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return json.RawMessage(raw)
}

func TestStage1SingleSourceOneShotGestureRegistry(t *testing.T) {
	now := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
	var hostActs int
	mgr, _, _ := newTestHarness(t, func(cfg *ManagerConfig) {
		cfg.HostActionFn = func(_ context.Context, _ string, _ uischema.HostAction) (json.RawMessage, error) {
			hostActs++
			return json.RawMessage(`{"ok":true}`), nil
		}
	})
	mgr.nowFn = func() time.Time { return now }

	// 1. 原生视图（mountSeq > 0）：严格核验全部 6 项字段、单次消费与 TTL 过期。
	tok, err := mgr.IssueGesture("com.demo.g", "gen-1", "surf-1", 3, "openPanel", "target-a")
	if err != nil || !isHostGestureTokenHex(tok) {
		t.Fatalf("IssueGesture 失败: tok=%q err=%v", tok, err)
	}
	if mgr.ConsumeGesture("com.demo.other", "gen-1", "surf-1", 3, "openPanel", "target-a", tok) {
		t.Fatal("错插件不得消费手势令牌")
	}
	if mgr.ConsumeGesture("com.demo.g", "gen-2", "surf-1", 3, "openPanel", "target-a", tok) {
		t.Fatal("错实例代际不得消费手势令牌")
	}
	if mgr.ConsumeGesture("com.demo.g", "gen-1", "surf-2", 3, "openPanel", "target-a", tok) {
		t.Fatal("错表面不得消费手势令牌")
	}
	if mgr.ConsumeGesture("com.demo.g", "gen-1", "surf-1", 4, "openPanel", "target-a", tok) {
		t.Fatal("错 MountSeq 不得消费手势令牌")
	}
	if mgr.ConsumeGesture("com.demo.g", "gen-1", "surf-1", 3, "openSession", "target-a", tok) {
		t.Fatal("错 actionID 不得消费手势令牌")
	}
	if mgr.ConsumeGesture("com.demo.g", "gen-1", "surf-1", 3, "openPanel", "target-b", tok) {
		t.Fatal("错 targetID 不得消费手势令牌")
	}
	if !mgr.ConsumeGesture("com.demo.g", "gen-1", "surf-1", 3, "openPanel", "target-a", tok) {
		t.Fatal("全部 6 项匹配的有效令牌首次消费应成功")
	}
	if mgr.ConsumeGesture("com.demo.g", "gen-1", "surf-1", 3, "openPanel", "target-a", tok) {
		t.Fatal("已消费令牌二次重放必须被拒绝")
	}

	// 过期令牌必拒。
	tokExp, err := mgr.IssueGesture("com.demo.g", "gen-1", "surf-1", 3, "openPanel", "target-a")
	if err != nil {
		t.Fatalf("IssueGesture exp: %v", err)
	}
	now = now.Add(gestureTokenTTL + time.Second)
	if mgr.ConsumeGesture("com.demo.g", "gen-1", "surf-1", 3, "openPanel", "target-a", tokExp) {
		t.Fatal("过期手势令牌必须被拒绝")
	}

	// 2. VerifyHostActionGesture：覆盖声明式按钮（含按钮 ID 恰为合法 HostActionKind 同名场景）、原生活跃挂载与 SyncNativeViewMountSeq 撤销。
	tokDecl, err := mgr.IssueDeclarativeGesture("com.demo.g", "gen-decl-1", "surf-decl", "btn_open", "doc-1")
	if err != nil {
		t.Fatalf("IssueDeclarativeGesture: %v", err)
	}
	if mgr.VerifyHostActionGesture("com.demo.g", "gen-wrong", "surf-decl", string(uischema.HostActionOpenPanel), "panel-1", tokDecl) {
		t.Fatal("声明式按钮手势错代际必须被拒")
	}
	if mgr.VerifyHostActionGesture("com.demo.g", "gen-decl-1", "surf-other", string(uischema.HostActionOpenPanel), "panel-1", tokDecl) {
		t.Fatal("声明式按钮手势错表面必须被拒")
	}
	if !mgr.VerifyHostActionGesture("com.demo.g", "gen-decl-1", "surf-decl", string(uischema.HostActionOpenPanel), "panel-1", tokDecl) {
		t.Fatal("声明式按钮手势匹配代际应一次性放行")
	}
	if mgr.VerifyHostActionGesture("com.demo.g", "gen-decl-1", "surf-decl", string(uischema.HostActionOpenPanel), "panel-1", tokDecl) {
		t.Fatal("声明式按钮手势不得二次重放")
	}

	for _, collidingBtnID := range []string{string(uischema.HostActionOpenPanel), string(uischema.HostActionSend)} {
		tokCollide, cErr := mgr.IssueDeclarativeGesture("com.demo.g", "gen-decl-2", "surf-settings", collidingBtnID, "settings-doc")
		if cErr != nil {
			t.Fatalf("IssueDeclarativeGesture(%q): %v", collidingBtnID, cErr)
		}
		if mgr.VerifyHostActionGesture("com.demo.other", "gen-decl-2", "surf-settings", string(uischema.HostActionOpenPanel), "ext:com.demo.g:main", tokCollide) {
			t.Fatalf("同名按钮 %q 跨插件必须被拒", collidingBtnID)
		}
		if mgr.VerifyHostActionGesture("com.demo.g", "gen-wrong", "surf-settings", string(uischema.HostActionOpenPanel), "ext:com.demo.g:main", tokCollide) {
			t.Fatalf("同名按钮 %q 错代际必须被拒", collidingBtnID)
		}
		if !mgr.VerifyHostActionGesture("com.demo.g", "gen-decl-2", "surf-settings", string(uischema.HostActionOpenPanel), "ext:com.demo.g:main", tokCollide) {
			t.Fatalf("同名按钮 %q 合法 ui.host_action 不得因 Document.ID != Target 被误拒", collidingBtnID)
		}
		if mgr.VerifyHostActionGesture("com.demo.g", "gen-decl-2", "surf-settings", string(uischema.HostActionOpenPanel), "ext:com.demo.g:main", tokCollide) {
			t.Fatalf("同名按钮 %q 手势不得二次重放", collidingBtnID)
		}
	}

	// 挂载原生视图后签发手势；SyncNativeViewMountSeq 推进序号后旧手势自动失效。
	seq1, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: "com.demo.g", Generation: "g1", SlotID: "main", SurfaceID: "surf-native",
		Slot: pluginapi.UISlotPanel,
	})
	if !ok || seq1 == 0 {
		t.Fatalf("EnsureNativeViewMounted failed: seq=%d ok=%v", seq1, ok)
	}
	instGen, curSeq, _, err := mgr.WaitSurfaceIdentity(context.Background(), "com.demo.g", "surf-native")
	if err != nil || curSeq != seq1 {
		t.Fatalf("WaitSurfaceIdentity: gen=%q seq=%d err=%v", instGen, curSeq, err)
	}
	tokNative, err := mgr.IssueGesture("com.demo.g", instGen, "surf-native", curSeq, string(uischema.HostActionOpenExternal), "https://example.com")
	if err != nil {
		t.Fatalf("IssueGesture native: %v", err)
	}
	mgr.SyncNativeViewMountSeq("surf-native", "win-pop", curSeq+1)
	if mgr.VerifyHostActionGesture("com.demo.g", instGen, "surf-native", string(uischema.HostActionOpenExternal), "https://example.com", tokNative) {
		t.Fatal("MountSeq 推进后旧序号签发的手势令牌必须失效")
	}

	// 3. 收紧单源手势核验：拒绝已退役 cmd:*、原生视图非精确 actionID/targetID 绕过，以及非对话/请求卡槽位伪造 send。
	if mgr.VerifyHostActionGesture("plume.scheduled", instGen, "", string(uischema.HostActionOpenPanel), "ext:plume.scheduled:scheduled", "cmd:scheduled") {
		t.Fatal("已退役的 cmd:scheduled 令牌必须被单源手势登记表拒绝")
	}
	// 等 SyncNativeViewMountSeq 的重挂提交后再签发新序号原生视图手势。
	instGen2, curSeq2, _, err := mgr.WaitSurfaceIdentity(context.Background(), "com.demo.g", "surf-native")
	if err != nil || curSeq2 != curSeq+1 {
		t.Fatalf("WaitSurfaceIdentity after sync: gen=%q seq=%d err=%v", instGen2, curSeq2, err)
	}
	// 非 HostActionKind 动作名签发的原生手势绝不得绕过动作核验执行任意宿主动作。
	tokCustom, err := mgr.IssueGesture("com.demo.g", instGen2, "surf-native", curSeq2, "custom_btn", "target-1")
	if err != nil {
		t.Fatalf("IssueGesture custom: %v", err)
	}
	if mgr.VerifyHostActionGesture("com.demo.g", instGen2, "surf-native", string(uischema.HostActionOpenExternal), "https://example.com", tokCustom) {
		t.Fatal("原生视图非 HostActionKind 动作名不得绕过核验执行 openExternal")
	}
	if mgr.VerifyHostActionGesture("com.demo.g", instGen2, "surf-native", string(uischema.HostActionOpenPanel), "panel-1", tokCustom) {
		t.Fatal("原生视图非 HostActionKind 动作名不得绕过核验执行 openPanel")
	}
	// 面板槽位原生视图即使签发 actionID="send" 也不得通过 send 动作核验。
	tokPanelSend, err := mgr.IssueGesture("com.demo.g", instGen2, "surf-native", curSeq2, string(uischema.HostActionSend), "sess-1")
	if err != nil {
		t.Fatalf("IssueGesture panel send: %v", err)
	}
	if mgr.VerifyHostActionGesture("com.demo.g", instGen2, "surf-native", string(uischema.HostActionSend), "sess-1", tokPanelSend) {
		t.Fatal("面板槽位原生视图不得发起 send 宿主动作")
	}
	// 原生视图绑定精确 HostActionKind 与目标时，错动作/错目标必拒，精确匹配一次性放行。
	tokExact, err := mgr.IssueGesture("com.demo.g", instGen2, "surf-native", curSeq2, string(uischema.HostActionOpenPanel), "panel-a")
	if err != nil {
		t.Fatalf("IssueGesture exact: %v", err)
	}
	if mgr.VerifyHostActionGesture("com.demo.g", instGen2, "surf-native", string(uischema.HostActionOpenSession), "panel-a", tokExact) {
		t.Fatal("错 HostActionKind 必须被拒绝")
	}
	if mgr.VerifyHostActionGesture("com.demo.g", instGen2, "surf-native", string(uischema.HostActionOpenPanel), "panel-b", tokExact) {
		t.Fatal("错 targetID 必须被拒绝")
	}
	if !mgr.VerifyHostActionGesture("com.demo.g", instGen2, "surf-native", string(uischema.HostActionOpenPanel), "panel-a", tokExact) {
		t.Fatal("精确匹配 (actionID, targetID) 的原生手势应放行")
	}
	if mgr.VerifyHostActionGesture("com.demo.g", instGen2, "surf-native", string(uischema.HostActionOpenPanel), "panel-a", tokExact) {
		t.Fatal("原生手势不得二次重放")
	}
	// 未绑定目标（targetID==""）但动作精确一致时放行同动作任意目标。
	tokWildcardTarget, err := mgr.IssueGesture("com.demo.g", instGen2, "surf-native", curSeq2, string(uischema.HostActionOpenPanel), "")
	if err != nil {
		t.Fatalf("IssueGesture wildcard target: %v", err)
	}
	if !mgr.VerifyHostActionGesture("com.demo.g", instGen2, "surf-native", string(uischema.HostActionOpenPanel), "dynamic-panel", tokWildcardTarget) {
		t.Fatal("targetID 为空且 actionID 精确匹配时应放行")
	}
	_ = hostActs
}

func TestStage1HTMLSurfaceWaitIdentityRejectsUnmountedReplacedAndEmptyGen(t *testing.T) {
	t.Run("unmounted_in_flight_returns_error", func(t *testing.T) {
		mountStarted := make(chan struct{})
		releaseMount := make(chan struct{})
		mgr, rt, _ := newTestHarness(t)
		rt.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
			close(mountStarted)
			<-releaseMount
			return json.RawMessage(`{"ok":true}`), "gen-html-late", nil
		}

		if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
			PluginID: "com.demo.html", SurfaceID: "surf-html-unmount", Slot: uischema.SlotPanel, Entry: "ui/index.html",
		}); err != nil {
			t.Fatalf("EnsureMounted failed: %v", err)
		}
		<-mountStarted

		waitDone := make(chan struct {
			gen string
			seq uint64
			err error
		}, 1)
		go func() {
			gen, seq, _, err := mgr.WaitSurfaceIdentity(context.Background(), "com.demo.html", "surf-html-unmount")
			waitDone <- struct {
				gen string
				seq uint64
				err error
			}{gen: gen, seq: seq, err: err}
		}()

		mgr.UnmountSurface("surf-html-unmount", "closed_while_mounting")
		close(releaseMount)

		res := <-waitDone
		if res.err == nil || res.gen != "" || res.seq != 0 {
			t.Fatalf("在途卸载的 HTML 表面必须返回错误且不得返回半填写身份，got gen=%q seq=%d err=%v", res.gen, res.seq, res.err)
		}
	})

	t.Run("empty_instance_generation_returns_error", func(t *testing.T) {
		mgr, rt, _ := newTestHarness(t)
		rt.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
			return json.RawMessage(`{"ok":true}`), "   ", nil
		}

		if _, err := mgr.EnsureMounted(nil, SurfaceDescriptor{
			PluginID: "com.demo.html", SurfaceID: "surf-html-empty-gen", Slot: uischema.SlotPanel, Entry: "ui/index.html",
		}); err != nil {
			t.Fatalf("EnsureMounted failed: %v", err)
		}

		gen, seq, _, err := mgr.WaitSurfaceIdentity(context.Background(), "com.demo.html", "surf-html-empty-gen")
		if err == nil || gen != "" || seq != 0 {
			t.Fatalf("空 instanceGeneration 必须返回明确错误且不得返回半填写身份，got gen=%q seq=%d err=%v", gen, seq, err)
		}
	})
}

func TestStage1NativeMountEarlyEventStagingCommitAndFailureCleanup(t *testing.T) {
	t.Run("staging_ordered_delivery_and_wrong_gen_dropped", func(t *testing.T) {
		release := make(chan struct{})
		mgr, rt, _ := newTestHarness(t)
		rt.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
			<-release
			return json.RawMessage(`{"ok":true}`), "gen-live-1", nil
		}

		nvCtx := NativeViewContext{
			PluginID: "com.demo.stage", Generation: "g1", SlotID: "card", SurfaceID: "surf-stage",
			Slot: pluginapi.UISlotToolCard, Shown: true,
		}
		seq, ok := mgr.EnsureNativeViewMounted(nvCtx)
		if !ok || seq == 0 {
			t.Fatalf("EnsureNativeViewMounted failed: seq=%d ok=%v", seq, ok)
		}
		view := mgr.buildNativeView(nvCtx, seq, nil, nil)
		var mu sync.Mutex
		var received []string
		unsub := view.Subscribe(func(topic string, payload json.RawMessage) {
			mu.Lock()
			received = append(received, topic+":"+string(payload))
			mu.Unlock()
		})
		defer unsub()

		// 挂载提交前先到的同序号匹配事件暂存，错序号直接拒收，错代际在提交时丢弃。
		if !mgr.DispatchNativeViewEvent("com.demo.stage", "gen-live-1", pluginapi.UIPublishBody{
			SurfaceID: "surf-stage", MountSeq: seq, Revision: 1, Event: "step", Payload: mustJSONRaw(map[string]any{"step": 1}),
		}) {
			t.Fatal("挂载在途的同序号事件应被暂存接收")
		}
		if !mgr.DispatchNativeViewEvent("com.demo.stage", "gen-live-1", pluginapi.UIPublishBody{
			SurfaceID: "surf-stage", MountSeq: seq, Revision: 2, Event: "step", Payload: mustJSONRaw(map[string]any{"step": 2}),
		}) {
			t.Fatal("挂载在途的后续同序号事件应被暂存接收")
		}
		if !mgr.DispatchNativeViewEvent("com.demo.stage", "gen-wrong", pluginapi.UIPublishBody{
			SurfaceID: "surf-stage", MountSeq: seq, Revision: 3, Event: "step", Payload: mustJSONRaw(map[string]any{"step": 999}),
		}) {
			t.Fatal("待定代际在提交前先暂存，提交时按真实代际过滤")
		}
		if mgr.DispatchNativeViewEvent("com.demo.stage", "gen-live-1", pluginapi.UIPublishBody{
			SurfaceID: "surf-stage", MountSeq: seq + 1, Revision: 4, Event: "step", Payload: mustJSONRaw(map[string]any{"step": 777}),
		}) {
			t.Fatal("错 MountSeq 事件在挂载在途期必须立即拒绝")
		}
		mu.Lock()
		earlyCount := len(received)
		mu.Unlock()
		if earlyCount != 0 {
			t.Fatalf("挂载提交前不得提前向订阅方交付暂存事件，got=%v", received)
		}

		close(release)
		instGen, committedSeq, isNative, err := mgr.WaitSurfaceIdentity(context.Background(), "com.demo.stage", "surf-stage")
		if err != nil || instGen != "gen-live-1" || committedSeq != seq || !isNative {
			t.Fatalf("WaitSurfaceIdentity mismatch: gen=%q seq=%d native=%v err=%v", instGen, committedSeq, isNative, err)
		}
		mu.Lock()
		got := append([]string(nil), received...)
		mu.Unlock()
		want := []string{`step:{"step":1}`, `step:{"step":2}`}
		if !slices.Equal(got, want) {
			t.Fatalf("提交后应按严格 FIFO 顺序交付匹配代际事件并丢弃错代际暂存，got=%v want=%v", got, want)
		}
	})

	t.Run("mount_failure_cleans_pending_instance_and_reports_error", func(t *testing.T) {
		release := make(chan struct{})
		errCh := make(chan error, 4)
		mgr, rt, _ := newTestHarness(t, func(cfg *ManagerConfig) {
			cfg.OnError = func(_ string, err error) {
				errCh <- err
			}
		})
		rt.mountFn = func(_ context.Context, _ string, _ pluginapi.UIMountRequest) (json.RawMessage, string, error) {
			<-release
			return nil, "", pluginapi.NewError(pluginapi.CodeHandlerError, "mount rejected by plugin")
		}

		nvCtx := NativeViewContext{
			PluginID: "com.demo.fail", Generation: "g1", SlotID: "card", SurfaceID: "surf-fail",
			Slot: pluginapi.UISlotToolCard, Shown: true,
		}
		seq, ok := mgr.EnsureNativeViewMounted(nvCtx)
		if !ok || seq == 0 {
			t.Fatalf("EnsureNativeViewMounted failed: seq=%d ok=%v", seq, ok)
		}
		view := mgr.buildNativeView(nvCtx, seq, nil, nil)
		delivered := 0
		unsub := view.Subscribe(func(string, json.RawMessage) { delivered++ })
		defer unsub()

		mgr.DispatchNativeViewEvent("com.demo.fail", "gen-1", pluginapi.UIPublishBody{
			SurfaceID: "surf-fail", MountSeq: seq, Event: "early", Payload: mustJSONRaw(map[string]any{"x": 1}),
		})

		close(release)
		if _, _, _, err := mgr.WaitSurfaceIdentity(context.Background(), "com.demo.fail", "surf-fail"); err == nil {
			t.Fatal("挂载失败时 WaitSurfaceIdentity 必须返回错误")
		}
		select {
		case gotErr := <-errCh:
			if !strings.Contains(gotErr.Error(), "mount rejected by plugin") {
				t.Fatalf("unexpected OnError: %v", gotErr)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("挂载失败必须经 OnError 显式反馈")
		}
		if mgr.NativeViewMountSeq("surf-fail") != 0 {
			t.Fatalf("挂载失败后待挂实例必须被清理，got seq=%d", mgr.NativeViewMountSeq("surf-fail"))
		}
		if delivered != 0 {
			t.Fatalf("挂载失败后不得交付暂存事件，got=%d", delivered)
		}
	})

	t.Run("sync_mount_seq_supersedes_pending_and_remounts", func(t *testing.T) {
		firstStarted := make(chan struct{})
		mgr, rt, _ := newTestHarness(t)
		rt.mountFn = func(ctx context.Context, _ string, req pluginapi.UIMountRequest) (json.RawMessage, string, error) {
			if req.MountSeq == 1 {
				close(firstStarted)
				<-ctx.Done()
				return nil, "", ctx.Err()
			}
			return json.RawMessage(`{"ok":true}`), "gen-pop-2", nil
		}

		nvCtx := NativeViewContext{
			PluginID: "com.demo.pop", Generation: "g1", SlotID: "panel", SurfaceID: "surf-pop",
			Slot: pluginapi.UISlotPanel, WindowID: "win-main", Shown: true,
		}
		seq1, ok := mgr.EnsureNativeViewMounted(nvCtx)
		if !ok || seq1 != 1 {
			t.Fatalf("initial mount seq=%d ok=%v, want 1", seq1, ok)
		}
		view1 := mgr.buildNativeView(nvCtx, seq1, nil, nil)
		staleDelivered := 0
		unsub := view1.Subscribe(func(string, json.RawMessage) { staleDelivered++ })
		defer unsub()

		<-firstStarted
		mgr.DispatchNativeViewEvent("com.demo.pop", "gen-pop-2", pluginapi.UIPublishBody{
			SurfaceID: "surf-pop", MountSeq: 1, Event: "stale", Payload: mustJSONRaw(map[string]any{"stale": true}),
		})

		gotSeq := mgr.SyncNativeViewMountSeq("surf-pop", "win-pop-2", 2)
		if gotSeq != 2 {
			t.Fatalf("SyncNativeViewMountSeq = %d, want 2", gotSeq)
		}
		instGen, curSeq, _, err := mgr.WaitSurfaceIdentity(context.Background(), "com.demo.pop", "surf-pop")
		if err != nil || instGen != "gen-pop-2" || curSeq != 2 {
			t.Fatalf("expected remounted identity (gen-pop-2, 2), got (%q, %d) err=%v", instGen, curSeq, err)
		}
		if staleDelivered != 0 {
			t.Fatalf("被更高 MountSeq 覆盖的旧暂存事件与旧订阅必须丢弃，got=%d", staleDelivered)
		}
		snaps := mgr.ActiveNativeSurfaces("com.demo.pop")
		if len(snaps) != 1 || snaps[0].WindowID != "win-pop-2" || snaps[0].MountSeq != 2 {
			t.Fatalf("SyncNativeViewMountSeq 后活跃快照不匹配，got=%+v", snaps)
		}
		rt.mu.Lock()
		gotUnmounts := append([]pluginapi.UIUnmountBody(nil), rt.unmounts...)
		rt.mu.Unlock()
		if len(gotUnmounts) != 1 || gotUnmounts[0].SurfaceID != "surf-pop" || gotUnmounts[0].MountSeq != 1 {
			t.Fatalf("SyncNativeViewMountSeq 推进前必须先为旧序号触发 UnmountUI，got=%+v", gotUnmounts)
		}
	})

	t.Run("sync_mount_seq_unmounts_committed_old_seq_before_new_mount", func(t *testing.T) {
		var orderMu sync.Mutex
		var events []string
		mgr, rt, _ := newTestHarness(t)
		rt.mountFn = func(_ context.Context, _ string, req pluginapi.UIMountRequest) (json.RawMessage, string, error) {
			orderMu.Lock()
			events = append(events, "mount:"+string(rune('0'+req.MountSeq)))
			orderMu.Unlock()
			if req.MountSeq == 1 {
				return json.RawMessage(`{"ok":true}`), "gen-old-1", nil
			}
			return json.RawMessage(`{"ok":true}`), "gen-new-2", nil
		}
		rt.unmountFn = func(_ string, gen string, body pluginapi.UIUnmountBody) error {
			orderMu.Lock()
			events = append(events, "unmount:"+string(rune('0'+body.MountSeq))+":"+gen)
			orderMu.Unlock()
			return nil
		}

		nvCtx := NativeViewContext{
			PluginID: "com.demo.order", Generation: "g1", SlotID: "panel", SurfaceID: "surf-order",
			Slot: pluginapi.UISlotPanel, WindowID: "win-1", Shown: true,
		}
		seq1, ok := mgr.EnsureNativeViewMounted(nvCtx)
		if !ok || seq1 != 1 {
			t.Fatalf("initial mount seq=%d ok=%v, want 1", seq1, ok)
		}
		if gen, _, _, err := mgr.WaitSurfaceIdentity(context.Background(), "com.demo.order", "surf-order"); err != nil || gen != "gen-old-1" {
			t.Fatalf("WaitSurfaceIdentity seq1: gen=%q err=%v", gen, err)
		}
		if gotSeq := mgr.SyncNativeViewMountSeq("surf-order", "win-2", 2); gotSeq != 2 {
			t.Fatalf("SyncNativeViewMountSeq = %d, want 2", gotSeq)
		}
		if gen, seq2, _, err := mgr.WaitSurfaceIdentity(context.Background(), "com.demo.order", "surf-order"); err != nil || gen != "gen-new-2" || seq2 != 2 {
			t.Fatalf("WaitSurfaceIdentity seq2: gen=%q seq=%d err=%v", gen, seq2, err)
		}
		orderMu.Lock()
		gotOrder := append([]string(nil), events...)
		orderMu.Unlock()
		wantOrder := []string{"mount:1", "unmount:1:gen-old-1", "mount:2"}
		if !slices.Equal(gotOrder, wantOrder) {
			t.Fatalf("SyncNativeViewMountSeq 必须先卸载活跃旧序号再挂载新序号: got=%v want=%v", gotOrder, wantOrder)
		}
	})
}

func TestStage1InterceptClosePanelTabCoversNativeInstanceAndExactUnmount(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	var mu sync.Mutex
	var rpcMethod, rpcGen string
	var rpcSeq uint64
	rt.rpcFn = func(_ string, req pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		mu.Lock()
		rpcMethod = req.Method
		mu.Unlock()
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"preventClose":true,"message":"unsaved native edits"}`)}, nil
	}

	kind := externalSlotKey("com.demo.guard", "editor-panel")
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager: mgr,
		CatalogFn: func() []ExternalSlotEntry {
			return []ExternalSlotEntry{{
				PluginID: "com.demo.guard", Origin: "builtin", DisplayName: "Editor", Generation: "g1",
				Slot: pluginapi.UISlotDecl{
					Kind: pluginapi.UISlotPanel, ID: "editor-panel", Title: "Editor",
				},
			}}
		},
	})

	seq, ok := mgr.EnsureNativeViewMounted(NativeViewContext{
		PluginID: "com.demo.guard", Generation: "g1", SlotID: "editor-panel", SurfaceID: kind,
		Slot: pluginapi.UISlotPanel,
	})
	if !ok || seq == 0 {
		t.Fatalf("mount native panel failed: seq=%d ok=%v", seq, ok)
	}
	instGen, _, _, err := mgr.WaitSurfaceIdentity(context.Background(), "com.demo.guard", kind)
	if err != nil {
		t.Fatalf("WaitSurfaceIdentity: %v", err)
	}

	prevent := adapter.InterceptClosePanelTab(1, kind, func() {})
	prompt := adapter.closePrompt.Load()
	if !prevent || prompt == nil || prompt.message != "unsaved native edits" || prompt.surfaceID != kind {
		t.Fatalf("InterceptClosePanelTab 必须覆盖原生面板实例，got prevent=%v prompt=%+v", prevent, prompt)
	}
	rt.mu.Lock()
	if len(rt.rpcGens) == 1 {
		rpcGen, rpcSeq = rt.rpcGens[0], rt.rpcSeqs[0]
	}
	rt.mu.Unlock()
	mu.Lock()
	gotMethod := rpcMethod
	mu.Unlock()
	if gotMethod != "panel.beforeClose" || rpcGen != instGen || rpcSeq != seq {
		t.Fatalf("panel.beforeClose 未携带原生实例真实身份: method=%q gen=%q seq=%d (want %q, %d)", gotMethod, rpcGen, rpcSeq, instGen, seq)
	}

	if mgr.UnmountNativeView(kind, seq+1, "wrong_seq") {
		t.Fatal("错 MountSeq 的 UnmountNativeView 必须返回 false 且不误卸活跃实例")
	}
	if !mgr.UnmountNativeView(kind, seq, "tab_closed") {
		t.Fatal("精确 MountSeq 的 UnmountNativeView 必须返回 true")
	}
	rt.mu.Lock()
	unmounts := append([]pluginapi.UIUnmountBody(nil), rt.unmounts...)
	unmountGens := append([]string(nil), rt.unmountGens...)
	rt.mu.Unlock()
	if len(unmounts) != 1 || unmounts[0].SurfaceID != kind || unmounts[0].MountSeq != seq || unmountGens[0] != instGen {
		t.Fatalf("UnmountUI 载荷或代际不匹配: unmounts=%+v gens=%v", unmounts, unmountGens)
	}
}

func TestStage1CatalogOriginFingerprintAndStaleClosureGuard(t *testing.T) {
	mgr, rt, _ := newTestHarness(t)
	rpcDone := make(chan struct{}, 4)
	rpcCount := 0
	rt.rpcFn = func(_ string, _ pluginapi.UIRPCRequest) (pluginapi.UIRPCResponse, error) {
		rpcCount++
		rpcDone <- struct{}{}
		return pluginapi.UIRPCResponse{Result: json.RawMessage(`{"ok":true}`)}, nil
	}

	curOrigin := "builtin"
	enabled := true
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager: mgr,
		CatalogFn: func() []ExternalSlotEntry {
			if !enabled {
				return nil
			}
			return []ExternalSlotEntry{{
				PluginID: "com.demo.origin", Origin: curOrigin, DisplayName: "OriginDemo", Generation: "g1",
				Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotQuoteAction, ID: "quote", Title: "Quote"},
			}}
		},
	})

	snap1 := adapter.catalogSnapshot()
	actions := adapter.SelectionActions(stateplugins.SelectionActionReq{SessionID: "s1", SelectedText: "hi"}, locales.Messages{})
	if len(actions) != 1 {
		t.Fatalf("expected 1 quote action, got %d", len(actions))
	}

	// 仅变更 Origin 时指纹必须变化并刷新目录快照，旧闭包触发必须被拒绝。
	curOrigin = "marketplace"
	snap2 := adapter.catalogSnapshot()
	if snap1 == snap2 || snap1.fingerprint == snap2.fingerprint {
		t.Fatalf("ExternalSlotEntry.Origin 变更必须触发 catalogFingerprint 刷新")
	}
	actions[0].OnClick()
	if rpcCount != 0 {
		t.Fatalf("Origin 变更后旧动作闭包必须被拦截，got rpcCount=%d", rpcCount)
	}

	// 重新采集闭包正常触发一次，停用后旧闭包同样拦截。
	freshActions := adapter.SelectionActions(stateplugins.SelectionActionReq{SessionID: "s1", SelectedText: "hi"}, locales.Messages{})
	freshActions[0].OnClick()
	select {
	case <-rpcDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fresh slot.invoke RPC")
	}
	rt.mu.Lock()
	afterFresh := len(rt.rpcs)
	rt.mu.Unlock()
	if afterFresh != 1 {
		t.Fatalf("当前有效闭包应触发 1 次 slot.invoke RPC，got=%d", afterFresh)
	}
	enabled = false
	freshActions[0].OnClick()
	rt.mu.Lock()
	afterDisabled := len(rt.rpcs)
	rt.mu.Unlock()
	if afterDisabled != 1 {
		t.Fatalf("插件停用后旧动作闭包不得再次触发 RPC，got=%d", afterDisabled)
	}
}

func TestStage1MultiWindowContextPropagation(t *testing.T) {
	mgr, _, _ := newTestHarness(t)
	winCh := make(chan string, 8)
	if err := mgr.RegisterNativeView(NativeViewKey{
		PluginID: "com.demo.mw", Slot: pluginapi.UISlotPanel, SlotID: "panel-a",
	}, func(v pluginsurface.View) {
		winCh <- v.WindowID
	}); err != nil {
		t.Fatalf("RegisterNativeView panel: %v", err)
	}
	if err := mgr.RegisterNativeView(NativeViewKey{
		PluginID: "com.demo.mw", Slot: pluginapi.UISlotPage, SlotID: "page-a",
	}, func(v pluginsurface.View) {
		winCh <- v.WindowID
	}); err != nil {
		t.Fatalf("RegisterNativeView page: %v", err)
	}

	kindPanel := externalSlotKey("com.demo.mw", "panel-a")
	kindPage := externalSlotKey("com.demo.mw", "page-a")
	adapter := NewExternalUIAdapter(ExternalUIAdapterConfig{
		Manager:    mgr,
		Surfaces:   pluginsurface.NewState(nil),
		WindowIDFn: func() string { return "win-main-active" },
		CatalogFn: func() []ExternalSlotEntry {
			return []ExternalSlotEntry{
				{
					PluginID: "com.demo.mw", Origin: "builtin", DisplayName: "MW", Generation: "g1",
					Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPanel, ID: "panel-a", Title: "Panel"},
				},
				{
					PluginID: "com.demo.mw", Origin: "builtin", DisplayName: "MW", Generation: "g1",
					Slot: pluginapi.UISlotDecl{Kind: pluginapi.UISlotPage, ID: "page-a", Title: "Page"},
				},
			}
		},
	})

	pal := theme.Compute(false, s.Color{}, 0.5)
	pal.Reduced = true

	// 1. Popout 面板必须透传自身 WindowID，挂载期内可观测 WindowID，关闭后自动精确卸载。
	ttPop := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		adapter.BuildPanelBody(locales.Messages{}, stateplugins.PanelBodyReq{
			TabID: 1, Kind: kindPanel, Shown: true, Popout: true, WindowID: "win-pop-7", PanelW: 400, PanelH: 300,
		})
	}, 400, 300)
	ttPop.Frame()
	if got := <-winCh; got != "win-pop-7" {
		t.Fatalf("Popout 面板应透传 win-pop-7，got=%q", got)
	}
	snaps := mgr.ActiveNativeSurfaces("com.demo.mw")
	if len(snaps) != 1 || snaps[0].WindowID != "win-pop-7" {
		t.Fatalf("活跃快照 WindowID 不匹配，got=%+v", snaps)
	}
	ttPop.Close()
	if mgr.NativeViewMountSeq(kindPanel) != 0 {
		t.Fatalf("Popout 视图卸载后应自动清理挂载记录，got seq=%d", mgr.NativeViewMountSeq(kindPanel))
	}

	// Popout 且 WindowID 为空时严禁退回主窗 win-main-active。
	ttPopEmpty := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		adapter.BuildPanelBody(locales.Messages{}, stateplugins.PanelBodyReq{
			TabID: 2, Kind: kindPanel, Shown: true, Popout: true, WindowID: "", PanelW: 400, PanelH: 300,
		})
	}, 400, 300)
	ttPopEmpty.Frame()
	ttPopEmpty.Close()
	if got := <-winCh; got != "" {
		t.Fatalf("Popout 缺 WindowID 时绝不得用主窗推断，got=%q", got)
	}

	// 2. RailPage 透传当前窗口 WindowIDFn，BuildComposerChips 接收 3 参 (sessionID, paneID, windowID)。
	ttPage := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(pal))
		adapter.BuildRailPage(locales.Messages{}, kindPage, 600, 400)
		adapter.BuildComposerChips("sess-1", "pane-2", "win-main-active")
	}, 600, 400)
	ttPage.Frame()
	ttPage.Close()
	if got := <-winCh; got != "win-main-active" {
		t.Fatalf("BuildRailPage 应透传当前窗口 win-main-active，got=%q", got)
	}

	// 3. WaitSurfaceIdentity 错误分支：未挂载表面返回 CodeNotFound。
	if _, _, _, err := mgr.WaitSurfaceIdentity(context.Background(), "com.demo.mw", "nonexistent"); err == nil {
		t.Fatal("未挂载表面 WaitSurfaceIdentity 应返回错误")
	} else {
		var pe *pluginapi.Error
		if !errors.As(err, &pe) || pe.Code != pluginapi.CodeNotFound {
			t.Fatalf("期望 CodeNotFound，got=%v", err)
		}
	}
}
