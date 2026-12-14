// receipt_card_test.go 验证 V05 BuildReceipt 的五态流转、按 LetterID 精确过滤、多卡隔离、
// 展开正文与原因、目标会话聚焦跳转与分屏打开、RPC/错误路径、明暗双语零重建及卸载清理。
package sessions

import (
	"encoding/json"
	"errors"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func assertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在视图/绑定内写信号 OwnedWrites=%v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在静态无依赖副作用 StaticEffects=%v", se)
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json failed: %v", err)
	}
	return raw
}

type openSessionCall struct {
	targetID string
	split    bool
}

type mockEventBus struct {
	nextID int
	subs   map[int]func(string, json.RawMessage)
	unsubs int
}

func newMockEventBus() *mockEventBus {
	return &mockEventBus{subs: map[int]func(string, json.RawMessage){}}
}

func (b *mockEventBus) subscribe(fn func(string, json.RawMessage)) func() {
	b.nextID++
	id := b.nextID
	b.subs[id] = fn
	return func() {
		if _, ok := b.subs[id]; ok {
			delete(b.subs, id)
			b.unsubs++
		}
	}
}

func (b *mockEventBus) emit(topic string, payload json.RawMessage) {
	for _, fn := range b.subs {
		fn(topic, payload)
	}
}

func TestBuildReceiptFiveStatesExpandJumpSplitAndDualThemes(t *testing.T) {
	bus := newMockEventBus()
	var opened []openSessionCall
	var openErr error

	view := pluginsurface.View{
		PluginID:  "plume.sessions",
		SlotID:    "send-message-card",
		SurfaceID: "ext:plume.sessions:send-message-card:call-send-1",
		SessionID: "s-main",
		PaneID:    "primary",
		InitialContext: mustJSON(t, map[string]any{
			"paneId":    "primary",
			"sessionId": "s-main",
			"callId":    "call-send-1",
			"toolName":  "send_message",
			"done":      true,
			"input": map[string]any{
				"to":      "worker-1",
				"message": "请核对数据库索引与迁移版本\n并在完成后反馈验证结果",
			},
			"details": map[string]any{
				"letterId":    "let-1",
				"fromSession": "s-main",
				"toSession":   "s-worker",
				"toLabel":     "worker-1",
				"preview":     "请核对数据库索引与迁移版本",
				"fate":        "queued",
			},
		}),
		Subscribe: bus.subscribe,
	}
	deps := Deps{
		OpenSession: func(targetSessionID string, split bool) error {
			opened = append(opened, openSessionCall{targetID: targetSessionID, split: split})
			return openErr
		},
	}

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		palRes := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   theme.AccentBlue,
				Contrast: 0.6,
				Reduced:  true,
			}
		})
		theme.Bind(palRes)
		r := theme.Reader()
		ui.Box().Key("sent-row-root").Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Padding(12),
			s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
		).Children(func() {
			BuildReceipt(view, deps)
		})
	}, 640, 320)
	tester.SetLocale("zh-Hans")

	// 1. 排队中（queued）
	tester.Frame()
	if !tester.HasText("发给 worker-1") || !tester.HasText("排队中") {
		t.Fatalf("expected queued SentRow, got=%q", tester.Texts())
	}

	// 2. 暂存等对方开口（held + session_stopped）并展开查看完整正文与原因。
	bus.emit(cardUpdatedTopic, mustJSON(t, map[string]any{
		"letterId":  "let-1",
		"toSession": "s-worker",
		"toLabel":   "worker-1",
		"fate":      "held",
		"reason":    "session_stopped",
	}))
	tester.Frame()
	if !tester.HasText("等对方开口") {
		t.Fatalf("expected held state '等对方开口', got=%q", tester.Texts())
	}
	if err := tester.Click("发给 worker-1"); err != nil {
		t.Fatalf("click SentRow toggle failed: %v", err)
	}
	tester.Frame()
	for _, want := range []string{"并在完成后反馈验证结果", "对方会话已停止"} {
		if !tester.HasText(want) {
			t.Fatalf("expanded SentRow missing %q in %q", want, tester.Texts())
		}
	}

	// 3. 已送达（read），并验证过期暂存原因被清空。
	bus.emit(cardUpdatedTopic, mustJSON(t, map[string]any{
		"letterId": "let-1",
		"fate":     "read",
		"reason":   "",
	}))
	tester.Frame()
	if !tester.HasText("已送达") {
		t.Fatalf("expected delivered state '已送达', got=%q", tester.Texts())
	}
	if tester.HasText("对方会话已停止") {
		t.Fatalf("stale held reason must be cleared after delivery, got=%q", tester.Texts())
	}

	// 4. 已回复（replied）
	bus.emit(cardUpdatedTopic, mustJSON(t, map[string]any{
		"letterId": "let-1",
		"fate":     "replied",
	}))
	tester.Frame()
	if !tester.HasText("已回复") {
		t.Fatalf("expected replied state '已回复', got=%q", tester.Texts())
	}

	// 5. 未送达（closed + session_archived）
	bus.emit(cardUpdatedTopic, mustJSON(t, map[string]any{
		"letterId": "let-1",
		"fate":     "closed",
		"reason":   "session_archived",
	}))
	tester.Frame()
	for _, want := range []string{"未送达", "目标会话已归档"} {
		if !tester.HasText(want) {
			t.Fatalf("expected undelivered state with reason %q, got=%q", want, tester.Texts())
		}
	}

	// 6. 点击行尾单个 ArrowUpRight 跳转目标会话（split=false），无多余分屏按钮；校验报错与恢复。
	if tester.HasText("分屏打开目标会话") {
		t.Fatalf("SentRow must not render extra split button, got=%q", tester.Texts())
	}
	if err := tester.Click("前往目标会话"); err != nil {
		t.Fatalf("click jump button failed: %v", err)
	}
	tester.Frame()
	if len(opened) != 1 || opened[0] != (openSessionCall{targetID: "s-worker", split: false}) {
		t.Fatalf("unexpected OpenSession calls: %+v", opened)
	}

	openErr = errors.New("target session no longer exists")
	if err := tester.Click("前往目标会话"); err != nil {
		t.Fatalf("click jump error path failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("target session no longer exists") {
		t.Fatalf("expected local open session error text, got=%q", tester.Texts())
	}
	openErr = nil
	if err := tester.Click("前往目标会话"); err != nil {
		t.Fatalf("retry jump failed: %v", err)
	}
	tester.Frame()
	if tester.HasText("target session no longer exists") {
		t.Fatalf("expected open error cleared after success, got=%q", tester.Texts())
	}

	// 7. 亮暗主题切换与英文语言热切零重建验证。
	lightBg := tester.Image().RGBAAt(4, 4)
	darkSig.Set(true)
	tester.SetDark(true)
	tester.SetLocale("en")
	tester.Frame()
	tester.Frame()
	darkBg := tester.Image().RGBAAt(4, 4)
	if lightBg == darkBg {
		t.Fatalf("expected light vs dark theme pixel contrast: light=%v dark=%v", lightBg, darkBg)
	}
	for _, want := range []string{"Sent to worker-1", "Undelivered", "Target session was archived"} {
		if !tester.HasText(want) {
			t.Fatalf("expected English SentRow text %q, got=%q", want, tester.Texts())
		}
	}
	assertCleanReactive(t, tester)
}

func TestBuildReceiptMultiCardLetterIsolationErrorCardAndRPCFallback(t *testing.T) {
	bus := newMockEventBus()
	mountedSig := ui.NewSignal(true)

	var (
		rpcMethods []string
		rpcArgs    []json.RawMessage
		rpcErr     error
	)

	cardA := pluginsurface.View{
		PluginID:  "plume.sessions",
		SlotID:    "send-message-card",
		SurfaceID: "ext:plume.sessions:send-message-card:call-a",
		SessionID: "s-main",
		InitialContext: mustJSON(t, map[string]any{
			"callId":   "call-a",
			"toolName": "send_message",
			"done":     true,
			"details": map[string]any{
				"letterId":  "let-a",
				"toSession": "s-alpha",
				"toLabel":   "alpha",
				"preview":   "Alpha message",
				"fate":      "queued",
			},
		}),
		Subscribe: bus.subscribe,
		Gesture: func(actionID, targetID string) (string, error) {
			if actionID != rpcMethodOpenSession || targetID != "s-alpha" {
				return "", errors.New("unexpected gesture args")
			}
			return "gt-rpc-1", nil
		},
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			rpcMethods = append(rpcMethods, method)
			rpcArgs = append(rpcArgs, append(json.RawMessage(nil), args...))
			if done != nil {
				done(json.RawMessage(`{"ok":true}`), rpcErr)
			}
		},
	}
	cardB := pluginsurface.View{
		PluginID:  "plume.sessions",
		SlotID:    "send-message-card",
		SurfaceID: "ext:plume.sessions:send-message-card:call-b",
		SessionID: "s-main",
		InitialContext: mustJSON(t, map[string]any{
			"callId":   "call-b",
			"toolName": "send_message",
			"done":     true,
			"details": map[string]any{
				"letterId":  "let-b",
				"toSession": "s-beta",
				"toLabel":   "beta",
				"preview":   "Beta message",
				"fate":      "queued",
			},
		}),
		Subscribe: bus.subscribe,
	}
	errCard := pluginsurface.View{
		PluginID:  "plume.sessions",
		SlotID:    "send-message-card",
		SurfaceID: "ext:plume.sessions:send-message-card:call-err",
		SessionID: "s-main",
		InitialContext: mustJSON(t, map[string]any{
			"callId":   "call-err",
			"toolName": "send_message",
			"input":    map[string]any{"to": "gamma", "message": "bad"},
			"result":   "rate limit exceeded",
			"isError":  true,
			"done":     true,
		}),
		Subscribe: bus.subscribe,
	}

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		palRes := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   theme.AccentBlue,
				Contrast: 0.6,
				Reduced:  true,
			}
		})
		theme.Bind(palRes)
		ui.Show(mountedSig.Get, func() {
			ui.Column().Key("multi-receipt-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(8), s.Padding(8)).Children(func() {
				BuildReceipt(cardA, Deps{})
				BuildReceipt(cardB, Deps{})
				BuildReceipt(errCard, Deps{})
			})
		})
	}, 640, 420)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 1. 仅更新 let-a 为 replied：cardA 变「已回复」，cardB 维持「排队中」，errCard 维持「未送达」。
	bus.emit(cardUpdatedTopic, mustJSON(t, map[string]any{
		"letterId": "let-a",
		"fate":     "replied",
	}))
	// 忽略旧 summary_card.updated 与缺失 letterId 的非法更新。
	bus.emit("summary_card.updated", mustJSON(t, map[string]any{
		"letterId": "let-b",
		"fate":     "closed",
	}))
	bus.emit(cardUpdatedTopic, mustJSON(t, map[string]any{
		"fate": "closed",
	}))
	tester.Frame()
	for _, want := range []string{"发给 alpha", "已回复", "发给 beta", "排队中", "发给 gamma", "未送达"} {
		if !tester.HasText(want) {
			t.Fatalf("multi-card isolation broken, missing %q in %q", want, tester.Texts())
		}
	}

	// 展开错误卡验证无账本报错原因展示。
	if err := tester.Click("发给 gamma"); err != nil {
		t.Fatalf("expand error receipt card failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("rate limit exceeded") {
		t.Fatalf("expected error reason 'rate limit exceeded', got=%q", tester.Texts())
	}

	// 2. cardA 未注入 deps.OpenSession 时通过受控 Gesture + open_session RPC 打开，并展示 RPC 失败。
	if err := tester.Click("前往目标会话"); err != nil {
		t.Fatalf("click jump via RPC failed: %v", err)
	}
	tester.Frame()
	if len(rpcMethods) != 1 || rpcMethods[0] != rpcMethodOpenSession {
		t.Fatalf("expected open_session RPC call, got %+v", rpcMethods)
	}
	var gotArgs struct {
		SessionID    string `json:"sessionId"`
		Split        bool   `json:"split"`
		GestureToken string `json:"gestureToken"`
	}
	if err := json.Unmarshal(rpcArgs[0], &gotArgs); err != nil ||
		gotArgs.SessionID != "s-alpha" || gotArgs.Split || gotArgs.GestureToken != "gt-rpc-1" {
		t.Fatalf("unexpected open_session RPC args: %s err=%v", string(rpcArgs[0]), err)
	}

	rpcErr = errors.New("rpc open session denied")
	if err := tester.Click("前往目标会话"); err != nil {
		t.Fatalf("click jump RPC error path failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("rpc open session denied") {
		t.Fatalf("expected local RPC error banner, got=%q", tester.Texts())
	}

	assertCleanReactive(t, tester)

	// 3. 卸载后全部订阅释放。
	mountedSig.Set(false)
	tester.Frame()
	if bus.unsubs != 3 || len(bus.subs) != 0 {
		t.Fatalf("expected all 3 subscriptions unsubscribed on unmount, got unsubs=%d active=%d", bus.unsubs, len(bus.subs))
	}
}

func TestBuildReceiptPendingLatchLetterIDGestureErrorAndUnavailableFallback(t *testing.T) {
	bus := newMockEventBus()
	rpcCalled := false

	pendingView := pluginsurface.View{
		PluginID:  "plume.sessions",
		SlotID:    "send-message-card",
		SurfaceID: "ext:plume.sessions:send-message-card:call-p",
		SessionID: "s-main",
		InitialContext: mustJSON(t, map[string]any{
			"callId":   "call-p",
			"toolName": "send_message",
			"pending":  true,
			"input":    map[string]any{"to": "worker-p", "message": ""},
		}),
		Subscribe: bus.subscribe,
		Gesture: func(_, _ string) (string, error) {
			return "", errors.New("gesture token expired")
		},
		Call: func(_ string, _ json.RawMessage, _ func(json.RawMessage, error)) {
			rpcCalled = true
		},
	}
	unavailableView := pluginsurface.View{
		PluginID:  "plume.sessions",
		SlotID:    "send-message-card",
		SurfaceID: "ext:plume.sessions:send-message-card:call-unavail",
		SessionID: "s-main",
		PaneID:    "secondary",
		InitialContext: mustJSON(t, map[string]any{
			"callId":   "call-unavail",
			"toolName": "send_message",
			"done":     true,
			"details": map[string]any{
				"letterId":  "let-u",
				"toSession": "s-u",
				"toLabel":   "worker-u",
				"fate":      "queued",
			},
		}),
	}

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		palRes := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: darkSig.Get(), Accent: theme.AccentBlue, Contrast: 0.6, Reduced: true}
		})
		theme.Bind(palRes)
		ui.Column().Key("pending-unavail-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(8), s.Padding(8)).Children(func() {
			BuildReceipt(pendingView, Deps{})
			BuildReceipt(unavailableView, Deps{})
		})
	}, 640, 320)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// pending 卡首次收到绑定 letterId 的更新，锁定为 let-p，随后不同 letterId 更新必须被拒绝。
	bus.emit(cardUpdatedTopic, mustJSON(t, map[string]any{
		"callId":    "call-p",
		"letterId":  "let-p",
		"toSession": "s-target-p",
		"toLabel":   "worker-p",
		"fate":      "held",
		"reason":    "auto_wake_limit",
	}))
	bus.emit(cardUpdatedTopic, mustJSON(t, map[string]any{
		"letterId": "let-other",
		"fate":     "replied",
	}))
	tester.Frame()
	if !tester.HasText("等对方开口") {
		t.Fatalf("expected pending card to latch let-p as held, got=%q", tester.Texts())
	}
	if err := tester.Click("发给 worker-p"); err != nil {
		t.Fatalf("expand pending card after held reason failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("10 轮") {
		t.Fatalf("expected auto_wake_limit reason after latch, got=%q", tester.Texts())
	}

	// Gesture 签发失败时严禁伪造令牌调用 RPC，并在局部显式报错。
	if err := tester.Click("前往目标会话"); err != nil {
		t.Fatalf("click jump with failing gesture failed: %v", err)
	}
	tester.Frame()
	if rpcCalled {
		t.Fatal("open_session RPC must not be called when gesture issuance fails")
	}
	if !tester.HasText("gesture token expired") {
		t.Fatalf("expected gesture failure error text, got=%q", tester.Texts())
	}

	assertCleanReactive(t, tester)
}
