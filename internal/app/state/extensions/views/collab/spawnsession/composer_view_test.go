// composer_view_test.go 验证 V08（BuildComposer）的 composer.updated 消费、空对象隐藏、
// 按 v.SessionID 严格隔离、父子关联与工作树状态跳转、回退态共用磨砂可折叠 OfferCard（含倒计时与 ModelPicker）以及与 V06 的排他决策。
package spawnsession

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func TestComposerEmptyHidesSessionIsolationLinksAndWorktree(t *testing.T) {
	resetOfferCoordinator()
	t.Cleanup(resetOfferCoordinator)

	bus := &viewEventBus{}
	var calls []recordedRPC
	var gestures []string

	v := pluginsurface.View{
		PluginID:  "plume.spawn-session",
		SlotID:    "spawn-composer-above",
		SurfaceID: "session:sess-child:spawn-composer-above",
		SessionID: "sess-child",
		PaneID:    "primary",
		Subscribe: bus.subscribe,
		Gesture: func(actionID, targetID string) (string, error) {
			gestures = append(gestures, actionID+":"+targetID)
			return "gest-comp-1", nil
		},
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			calls = append(calls, recordedRPC{method: method, args: args})
			done(json.RawMessage(`{"ok":true}`), nil)
		},
	}

	var hostEl ui.Element
	tt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(testPalette(false, true)))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			hostEl = ui.Column().Key("composer-host").Style(s.Width(s.Fill))
			hostEl.Children(func() { BuildComposer(v, Deps{}) })
		})
	}, 720, 300)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	// 1. 初始无状态应完全隐藏（0px）。
	if hostEl.Bounds().H > 0.5 || len(tt.Texts()) > 0 {
		t.Fatalf("空状态应隐藏不占位，h=%.1f texts=%q", hostEl.Bounds().H, tt.Texts())
	}

	// 2. 其他会话的 composer.updated 必须被隔离忽略。
	bus.emit(topicComposerUpdated, composerStatePayload{
		SessionID: "sess-other",
		Link: &spawnLinkPayload{
			ChildSessionID:  "sess-other",
			OriginSessionID: "sess-root",
			Title:           "其他会话标题",
		},
	})
	tt.Frame()
	if tt.HasText("回到来源会话") || hostEl.Bounds().H > 0.5 {
		t.Fatalf("跨会话 composer.updated 应被严格忽略，texts=%q", tt.Texts())
	}

	// 3. 当前派生子会话收到 link + worktree 状态，显示回来源会话与工作树徽标。
	bus.emit(topicComposerUpdated, composerStatePayload{
		SessionID: "sess-child",
		Link: &spawnLinkPayload{
			ChildSessionID:  "sess-child",
			OriginSessionID: "sess-origin",
			ProposalID:      "prop-link-1",
			Title:           "子任务",
		},
		Worktree: &pluginapi.WorktreeStatusResponse{
			SessionID:         "sess-child",
			HasActiveWorktree: true,
			Branch:            "plume/wt-clean",
			Exists:            true,
			Dirty:             true,
		},
	})
	tt.Frame()
	for _, want := range []string{"来源会话", "回到来源会话", "plume/wt-clean · 有未提交改动"} {
		if !tt.HasText(want) {
			t.Fatalf("期望展示 %q，texts=%q", want, tt.Texts())
		}
	}

	// 点击「回到来源会话」经手势令牌调用 open_session，显式携带 proposalId。
	if err := tt.Click("回到来源会话"); err != nil {
		t.Fatalf("点击回到来源会话失败: %v", err)
	}
	tt.Frame()
	if len(gestures) != 1 || gestures[0] != "openSession:sess-origin" {
		t.Fatalf("期望签发 openSession:sess-origin 手势，got=%v", gestures)
	}
	if len(calls) != 1 || calls[0].method != rpcOpenSession {
		t.Fatalf("期望调用 %s，got=%+v", rpcOpenSession, calls)
	}
	var openArgs openSessionArgs
	if err := json.Unmarshal(calls[0].args, &openArgs); err != nil || openArgs.TargetSessionID != "sess-origin" || openArgs.ProposalID != "prop-link-1" || openArgs.GestureToken != "gest-comp-1" {
		t.Fatalf("open_session 参数不符：err=%v args=%+v", err, openArgs)
	}

	// 4. 收到空对象 {} 后立即清理并隐藏。
	bus.emit(topicComposerUpdated, map[string]any{})
	tt.Frame()
	if hostEl.Bounds().H > 0.5 || tt.HasText("回到来源会话") {
		t.Fatalf("空对象 composer.updated 应清理并隐藏，h=%.1f texts=%q", hostEl.Bounds().H, tt.Texts())
	}

	// 5. 作为源会话收到运行中与已完成关联子任务：运行中子会话与宿主 HandedOffStrip 去重跳过，已完成子会话可点击跳转。
	parentBus := &viewEventBus{}
	var parentCalls []recordedRPC
	parentTT := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(testPalette(false, true)))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			BuildComposer(pluginsurface.View{
				SessionID: "sess-origin",
				Subscribe: parentBus.subscribe,
				Gesture:   func(actionID, targetID string) (string, error) { return "tok-child", nil },
				Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
					parentCalls = append(parentCalls, recordedRPC{method: method, args: args})
					done(json.RawMessage(`{"ok":true}`), nil)
				},
			}, Deps{})
		})
	}, 720, 240)
	parentTT.SetLocale("zh-Hans")
	parentTT.Frame()
	parentBus.emit(topicComposerUpdated, composerStatePayload{
		Children: []spawnLinkPayload{
			{
				ChildSessionID:  "sess-sub-active",
				OriginSessionID: "sess-origin",
				ProposalID:      "prop-sub-active",
				Title:           "运行中子任务",
				Status:          "running",
			},
			{
				ChildSessionID:  "sess-sub-1",
				OriginSessionID: "sess-origin",
				ProposalID:      "prop-sub-1",
				Title:           "重构测试夹具",
				Status:          "done",
			},
		},
	})
	parentTT.Frame()
	if parentTT.HasText("运行中子任务 · 进行中") {
		t.Fatalf("运行中子会话应与宿主 HandedOffStrip 去重避免双条叠现，texts=%q", parentTT.Texts())
	}
	if err := parentTT.Click("重构测试夹具 · 已完成"); err != nil {
		t.Fatalf("点击关联子任务跳转失败: %v (texts=%q)", err, parentTT.Texts())
	}
	parentTT.Frame()
	if len(parentCalls) != 1 || parentCalls[0].method != rpcOpenSession {
		t.Fatalf("应调用 open_session 跳往子会话，got=%+v", parentCalls)
	}
	var childOpen openSessionArgs
	_ = json.Unmarshal(parentCalls[0].args, &childOpen)
	if childOpen.TargetSessionID != "sess-sub-1" || childOpen.ProposalID != "prop-sub-1" {
		t.Fatalf("子任务跳转参数不符：%+v", childOpen)
	}

	assertNoDeprecatedRPCs(t, calls)
	assertNoDeprecatedRPCs(t, parentCalls)
	assertCleanReactive(t, tt)
	assertCleanReactive(t, parentTT)
}

func TestComposerOfferFallbackFrostedCardCleanupAndV06Exclusivity(t *testing.T) {
	resetOfferCoordinator()
	t.Cleanup(resetOfferCoordinator)

	// 场景 A：V06 与 V08 同屏挂载同一 offer-excl-1 -> V08 必须抑制重复提示条（但保留 link/worktree）；
	// V06 决策后即便 V06 卸载且收到迟到 composer.updated，V08 也绝不重新展示或重复决策同一请求。
	showV06 := ui.NewSignal(true)
	v06Bus := &viewEventBus{}
	v08Bus := &viewEventBus{}
	var v06Calls, v08Calls []recordedRPC

	v06 := pluginsurface.View{
		WindowID:          "win-main",
		PaneID:            "primary",
		SessionID:         "sess-excl",
		SurfaceID:         "offer-excl-1",
		HostManagedMotion: true,
		InitialContext:    marshalArgs(offerCardPayload{OfferID: "offer-excl-1", SessionID: "sess-excl", Title: "排他验证任务"}),
		Subscribe:         v06Bus.subscribe,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			v06Calls = append(v06Calls, recordedRPC{method: method, args: args})
			done(json.RawMessage(`{"ok":true}`), nil)
		},
	}
	v08 := pluginsurface.View{
		WindowID:  "win-main",
		PaneID:    "primary",
		SessionID: "sess-excl",
		SurfaceID: "session:sess-excl:spawn-composer-above",
		Subscribe: v08Bus.subscribe,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			v08Calls = append(v08Calls, recordedRPC{method: method, args: args})
			done(json.RawMessage(`{"ok":true}`), nil)
		},
	}

	tt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(testPalette(false, true)))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(8)).Children(func() {
			ui.Show(showV06.Get, func() { BuildOffer(v06, Deps{}) })
			BuildComposer(v08, Deps{})
		})
	}, 720, 420)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	v08Bus.emit(topicComposerUpdated, composerStatePayload{
		SessionID: "sess-excl",
		Offer:     &offerCardPayload{OfferID: "offer-excl-1", SessionID: "sess-excl", Title: "排他验证任务", Pending: boolPtr(true)},
		Link:      &spawnLinkPayload{ChildSessionID: "sess-excl", OriginSessionID: "sess-root"},
	})
	tt.Frame()
	if !tt.HasText("回到来源会话") {
		t.Fatalf("V08 抑制重复 offer 时仍应展示来源链接，texts=%q", tt.Texts())
	}
	openBtnCount := 0
	for _, txt := range tt.Texts() {
		if txt == "开新会话" {
			openBtnCount++
		}
	}
	if openBtnCount != 1 {
		t.Fatalf("V06 承载期间 V08 不得重复渲染同一 offer，期望「开新会话」出现 1 次，实际 %d 次 (%q)", openBtnCount, tt.Texts())
	}

	if err := tt.Click("开新会话"); err != nil {
		t.Fatalf("点击 V06 开新会话失败: %v", err)
	}
	tt.Frame()
	if len(v06Calls) != 1 || len(v08Calls) != 0 {
		t.Fatalf("仅 V06 应发起一次决策，got v06=%d v08=%d", len(v06Calls), len(v08Calls))
	}

	showV06.Set(false)
	tt.Frame()
	v08Bus.emit(topicComposerUpdated, composerStatePayload{
		SessionID: "sess-excl",
		Offer:     &offerCardPayload{OfferID: "offer-excl-1", SessionID: "sess-excl", Title: "排他验证任务", Pending: boolPtr(true)},
	})
	tt.Frame()
	if tt.HasText("排他验证任务") || tt.HasText("开新会话") {
		t.Fatalf("已被 V06 决策的 offer-excl-1 绝不可在 V08 复活，texts=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)

	// 场景 B：无 V06 时 V08 回退态复用同一张磨砂可折叠 OfferCard（含整宽折叠头、倒计时、ModelPicker、无多余 X 钮），
	// 操作带显式 offerId/proposalId/model，失败可重试，确认后立即清理；随后挂载 V06 亦不可重复决策。
	soloBus := &viewEventBus{}
	var soloCalls []recordedRPC
	var soloDone func(json.RawMessage, error)
	var testerNow time.Time
	soloTT := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(testPalette(false, true)))
		testerNow = ui.Current().Now()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			BuildComposer(pluginsurface.View{
				SessionID: "sess-solo",
				Subscribe: soloBus.subscribe,
				Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
					soloCalls = append(soloCalls, recordedRPC{method: method, args: args})
					soloDone = done
				},
			}, makeStubModelPicker("p/delta", "Model Delta"))
		})
	}, 720, 320)
	soloTT.SetLocale("zh-Hans")
	soloTT.Frame()

	soloBus.emit(topicComposerUpdated, composerStatePayload{
		SessionID: "sess-solo",
		Offer: &offerCardPayload{
			OfferID: "offer-solo-2", ProposalID: "prop-solo-2",
			SessionID: "sess-solo", Title: "回退态磨砂询问卡",
			ExpiresAt: testerNow.Add(15 * time.Second).UnixMilli(),
			Pending:   boolPtr(true),
		},
	})
	soloTT.Frame()
	for _, want := range []string{"要另开一个会话吗？", "回退态磨砂询问卡", "以后不再问", "就在这里做", "开新会话"} {
		if !soloTT.HasText(want) {
			t.Fatalf("V08 回退态应复用磨砂 OfferCard 展示 %q，texts=%q", want, soloTT.Texts())
		}
	}
	if !strings.Contains(strings.Join(soloTT.Texts(), " "), "后失效") {
		t.Fatalf("V08 回退态 OfferCard 应展示倒计时，texts=%q", soloTT.Texts())
	}
	if err := soloTT.Click("忽略"); err == nil {
		t.Fatalf("V08 回退态 OfferCard 顶栏严禁出现多余「忽略」X 钮，texts=%q", soloTT.Texts())
	}

	// 验证 V08 回退态 OfferCard 折叠与展开。
	if err := soloTT.Click("收起卡片"); err != nil {
		t.Fatalf("V08 回退态点击收起卡片失败: %v", err)
	}
	soloTT.Frame()
	if soloTT.HasText("开新会话") {
		t.Fatalf("V08 回退态折叠后应隐藏操作按钮，texts=%q", soloTT.Texts())
	}
	if err := soloTT.Click("展开卡片"); err != nil {
		t.Fatalf("V08 回退态点击展开卡片失败: %v", err)
	}
	soloTT.Frame()

	// 选择模型 p/delta 并点击「开新会话」，在途连点防重。
	if err := soloTT.Click("选择模型"); err != nil {
		t.Fatalf("V08 回退态点击 ModelPicker 失败: %v", err)
	}
	soloTT.Frame()
	if err := soloTT.Click("开新会话"); err != nil {
		t.Fatalf("V08 回退态点击开新会话失败: %v", err)
	}
	soloTT.Frame()
	_ = soloTT.Click("开新会话")
	_ = soloTT.Click("就在这里做")
	soloTT.Frame()
	if len(soloCalls) != 1 || soloCalls[0].method != rpcOfferAccept {
		t.Fatalf("V08 忙碌期连点应仅发 1 次 %s，got=%+v", rpcOfferAccept, soloCalls)
	}
	var meta cardActionMeta
	_ = json.Unmarshal(soloCalls[0].args, &meta)
	if meta.OfferID != "offer-solo-2" || meta.ProposalID != "prop-solo-2" || meta.SessionID != "sess-solo" ||
		meta.Model == nil || *meta.Model != "p/delta" {
		t.Fatalf("V08 offer.accept 必须带显式 offerId/proposalId/sessionId/model，got=%+v", meta)
	}

	// 首次失败后重试点击「就在这里做」，成功后立即清理隐藏。
	soloDone(nil, errors.New("temporary rpc error"))
	soloTT.Frame()
	if !soloTT.HasText("temporary rpc error") {
		t.Fatalf("V08 RPC 失败应展示错误，texts=%q", soloTT.Texts())
	}
	if err := soloTT.Click("就在这里做"); err != nil {
		t.Fatalf("V08 点击「就在这里做」失败: %v", err)
	}
	soloTT.Frame()
	soloDone(json.RawMessage(`{"ok":true}`), nil)
	soloTT.Frame()
	if soloTT.HasText("回退态磨砂询问卡") || soloTT.HasText("开新会话") {
		t.Fatalf("V08 决策成功后应立即清理隐藏，texts=%q", soloTT.Texts())
	}
	if len(soloCalls) != 2 || soloCalls[1].method != rpcOfferDecline {
		t.Fatalf("期望第 2 次调用 %s，got=%+v", rpcOfferDecline, soloCalls)
	}

	// 反向排他验证：此时挂载针对已结算 offer-solo-2 的 V06，绝不可再发起重复决策。
	var dupV06Calls []recordedRPC
	dupTT := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(testPalette(false, true)))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			BuildOffer(pluginsurface.View{
				SessionID:         "sess-solo",
				HostManagedMotion: true,
				InitialContext:    marshalArgs(offerCardPayload{OfferID: "offer-solo-2", SessionID: "sess-solo", Title: "已决策任务"}),
				Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
					dupV06Calls = append(dupV06Calls, recordedRPC{method: method, args: args})
					done(json.RawMessage(`{"ok":true}`), nil)
				},
			}, Deps{})
		})
	}, 640, 260)
	dupTT.SetLocale("zh-Hans")
	dupTT.Frame()
	_ = dupTT.Click("开新会话")
	dupTT.Frame()
	if len(dupV06Calls) != 0 {
		t.Fatalf("V08 已决策的 offer-solo-2 严禁在 V06 重复决策，got=%+v", dupV06Calls)
	}

	assertNoDeprecatedRPCs(t, v06Calls)
	assertNoDeprecatedRPCs(t, v08Calls)
	assertNoDeprecatedRPCs(t, soloCalls)
	assertCleanReactive(t, soloTT)
	assertCleanReactive(t, dupTT)
}
