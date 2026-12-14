// tool_card_view_test.go 验证 V07（BuildToolCard）的流式标题、错误态、全部提案终态、420px 卡宽限制、
// 无框 24px 已启动过程行与失败清零、HandOff 回跳、工作树开关与 ModelPicker、忙碌防重重试及多卡草稿隔离。
package spawnsession

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func makeToolContext(t *testing.T, ctx toolCardContext) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func makeRawJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestToolCardStreamingErrorOfferWithdrawnExpiredInheritedAndDismiss(t *testing.T) {
	nowMs := time.Now().UnixMilli()
	expiredMs := time.Now().Add(-8 * 24 * time.Hour).UnixMilli()
	var dismissCalls []recordedRPC

	streamingView := pluginsurface.View{
		SessionID: "sess-origin",
		InitialContext: makeToolContext(t, toolCardContext{
			SessionID: "sess-origin", CallID: "call-stream", ToolName: "plume.spawn-session/spawn_session",
			Partial: `{"initiation":"own_initiative","title":"流式标题进行`,
			Pending: true, Done: false,
		}),
	}
	errorView := pluginsurface.View{
		SessionID: "sess-origin",
		InitialContext: makeToolContext(t, toolCardContext{
			SessionID: "sess-origin", CallID: "call-err", ToolName: toolSpawnSession,
			Result: "archived session cannot spawn", Done: true, IsError: true,
		}),
	}
	offerAccView := pluginsurface.View{
		SessionID: "sess-origin",
		InitialContext: makeToolContext(t, toolCardContext{
			SessionID: "sess-origin", CallID: "call-acc", ToolName: toolSpawnSession, Done: true,
			Details: makeRawJSON(t, spawnToolDetails{
				ProposalID: "call-acc", Initiation: "offer", Title: "独立迁移脚本",
				OriginSessionID: "sess-origin", CreatedAt: nowMs, Status: "accepted",
			}),
		}),
	}
	offerDecView := pluginsurface.View{
		SessionID: "sess-origin",
		InitialContext: makeToolContext(t, toolCardContext{
			SessionID: "sess-origin", CallID: "call-dec", ToolName: toolSpawnSession, Done: true,
			Details: makeRawJSON(t, spawnToolDetails{
				ProposalID: "call-dec", Initiation: "offer", Title: "留在当前处理",
				OriginSessionID: "sess-origin", CreatedAt: nowMs, Status: "declined",
			}),
		}),
	}
	withdrawnView := pluginsurface.View{
		SessionID: "sess-origin",
		InitialContext: makeToolContext(t, toolCardContext{
			SessionID: "sess-origin", CallID: "call-wd", ToolName: toolSpawnSession, Done: true,
			Details: makeRawJSON(t, spawnToolDetails{
				ProposalID: "call-wd", Initiation: "own_initiative", Title: "已被模型撤回",
				OriginSessionID: "sess-origin", CreatedAt: nowMs, Status: statusWithdrawn,
			}),
		}),
	}
	expiredView := pluginsurface.View{
		SessionID: "sess-origin",
		InitialContext: makeToolContext(t, toolCardContext{
			SessionID: "sess-origin", CallID: "call-exp", ToolName: toolSpawnSession, Done: true,
			Details: makeRawJSON(t, spawnToolDetails{
				ProposalID: "call-exp", Initiation: "own_initiative", Title: "超过七天提案",
				OriginSessionID: "sess-origin", CreatedAt: expiredMs, Status: statusPending,
			}),
		}),
	}
	inheritedView := pluginsurface.View{
		SessionID: "sess-forked",
		InitialContext: makeToolContext(t, toolCardContext{
			SessionID: "sess-forked", CallID: "call-inh", ToolName: toolSpawnSession, Done: true,
			Details: makeRawJSON(t, spawnToolDetails{
				ProposalID: "call-inh", Initiation: "own_initiative", Title: "原对话里的提议",
				OriginSessionID: "sess-origin", CreatedAt: nowMs, Status: statusPending,
			}),
		}),
	}
	dismissView := pluginsurface.View{
		SessionID: "sess-origin",
		InitialContext: makeToolContext(t, toolCardContext{
			SessionID: "sess-origin", CallID: "call-dismiss", ToolName: toolSpawnSession, Done: true,
			Details: makeRawJSON(t, spawnToolDetails{
				ProposalID: "call-dismiss", Initiation: "own_initiative", Title: "待收起建议",
				Summary: "点右上角叉号直接收起", Prompt: "do work",
				OriginSessionID: "sess-origin", CreatedAt: nowMs, Status: statusPending,
			}),
		}),
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			dismissCalls = append(dismissCalls, recordedRPC{method: method, args: args})
			done(json.RawMessage(`{"ok":true,"dismissed":true}`), nil)
		},
	}

	palSig := ui.NewSignal(testPalette(false, true))
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Key("align-root").Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(8),
			s.Background(theme.ColorOf(palSig, func(cur theme.Palette) s.Color { return cur.Shell })),
		).Children(func() {
			BuildToolCard(streamingView, Deps{})
			BuildToolCard(errorView, Deps{})
			BuildToolCard(offerAccView, Deps{})
			BuildToolCard(offerDecView, Deps{})
			BuildToolCard(withdrawnView, Deps{})
			BuildToolCard(expiredView, Deps{})
			BuildToolCard(inheritedView, Deps{})
			BuildToolCard(dismissView, Deps{})
		})
	}, 760, 640)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	for _, want := range []string{
		"建议新会话", "流式标题进行",
		"archived session cannot spawn",
		"问过要不要另开会话", "独立迁移脚本", "另开会话",
		"留在当前处理", "就在这里做",
		"建议了新会话", "已被模型撤回", "已撤回",
		"超过七天提案", "已过期",
		"原对话里的提议", "在原对话里提的",
		"待收起建议", "点右上角叉号直接收起", "开始",
	} {
		if !tt.HasText(want) {
			t.Fatalf("期望界面出现 %q，texts=%q", want, tt.Texts())
		}
	}

	// 验证建议卡最大宽度严格受限于 420px（760px 画布右侧 x=520 处应仍是背景色）。
	img := tt.Image()
	shellPx := img.RGBAAt(2, 2)
	if rightPx := img.RGBAAt(520, img.Bounds().Dy()-80); rightPx != shellPx {
		t.Fatalf("建议卡应受限 420px 宽度，x=520 处像素异常：got=%v shell=%v", rightPx, shellPx)
	}

	// 点击右上角 X 触发 proposal.dismiss 并折叠为「已收起」。
	if err := tt.Click("收起这条建议"); err != nil {
		t.Fatalf("点击右上角收起按钮失败: %v", err)
	}
	tt.Frame()
	if len(dismissCalls) != 1 || dismissCalls[0].method != rpcProposalDismiss {
		t.Fatalf("期望调用 %s，got=%+v", rpcProposalDismiss, dismissCalls)
	}
	if !tt.HasText("已收起") || tt.HasText("点右上角叉号直接收起") || tt.HasText("开始") {
		t.Fatalf("收起后应缩成「已收起」过程行，texts=%q", tt.Texts())
	}
	assertNoDeprecatedRPCs(t, dismissCalls)
	assertCleanReactive(t, tt)
}

func TestStartedFlowRowNoBorderNoRunningBadgeAndClearsFailedOnUpdate(t *testing.T) {
	bus := &viewEventBus{}
	var opened []recordedRPC
	var gestures []string
	palSig := ui.NewSignal(testPalette(true, false))

	v := pluginsurface.View{
		SessionID: "sess-origin",
		InitialContext: makeToolContext(t, toolCardContext{
			SessionID: "sess-origin", CallID: "call-started", ToolName: toolSpawnSession, Done: true,
			Details: makeRawJSON(t, spawnToolDetails{
				ProposalID: "call-started", Title: "统计 internal 原子包分布",
				OriginSessionID: "sess-origin", StartedSessionID: "child-1",
				Status: statusStarted, StartedStatus: "running",
			}),
		}),
		Subscribe: bus.subscribe,
		Gesture: func(actionID, targetID string) (string, error) {
			gestures = append(gestures, actionID+":"+targetID)
			return "gest-tok-1", nil
		},
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			opened = append(opened, recordedRPC{method: method, args: args})
			done(json.RawMessage(`{"ok":true}`), nil)
		},
	}

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Key("started-flow-root").Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Padding(16),
			s.Background(theme.ColorOf(palSig, func(cur theme.Palette) s.Color { return cur.Shell })),
		).Children(func() {
			BuildToolCard(v, Deps{})
		})
	}, 680, 120)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	// 1. 运行态：无「运行中/进行中/已完成」徽标且右侧空白为纯背景色（无全宽边框）。
	if !tt.HasText("新会话") || !tt.HasText("统计 internal 原子包分布") {
		t.Fatalf("期望展示过程行文本，texts=%q", tt.Texts())
	}
	for _, forbid := range []string{"运行中", "进行中", "已完成", "已开启新会话"} {
		if tt.HasText(forbid) {
			t.Fatalf("已启动过程行不应显示 %q，texts=%q", forbid, tt.Texts())
		}
	}
	img := tt.Image()
	shellPx := img.RGBAAt(2, 2)
	if rightPx := img.RGBAAt(600, 28); rightPx != shellPx {
		t.Fatalf("已启动过程行必须无边框自适应宽，x=600 处像素不匹配：got=%v shell=%v", rightPx, shellPx)
	}

	// 2. 经 card.updated 切换为 failed -> 展示「没跑完」，再切 done -> 清除「没跑完」。
	bus.emit(topicCardUpdated, spawnToolDetails{
		ProposalID: "call-started", Title: "统计 internal 原子包分布",
		OriginSessionID: "sess-origin", StartedSessionID: "child-1",
		Status: statusStarted, StartedStatus: "failed",
	})
	palSig.Set(testPalette(true, true))
	tt.Frame()
	if !tt.HasText("没跑完") {
		t.Fatalf("失败子会话应展示「没跑完」，texts=%q", tt.Texts())
	}

	bus.emit(topicCardUpdated, spawnToolDetails{
		ProposalID: "call-started", Title: "统计 internal 原子包分布",
		OriginSessionID: "sess-origin", StartedSessionID: "child-1",
		Status: statusStarted, StartedStatus: "done",
	})
	tt.Frame()
	if tt.HasText("没跑完") {
		t.Fatalf("失败态清除后「没跑完」应消失，texts=%q", tt.Texts())
	}

	// 3. 点击回跳调用 open_session 并携带手势令牌。
	if err := tt.Click("统计 internal 原子包分布"); err != nil {
		t.Fatalf("点击已启动过程行失败: %v", err)
	}
	tt.Frame()
	if len(gestures) != 1 || gestures[0] != "openSession:child-1" {
		t.Fatalf("应先向宿主签发 openSession 手势令牌，got=%v", gestures)
	}
	if len(opened) != 1 || opened[0].method != rpcOpenSession {
		t.Fatalf("期望调用 %s，got=%+v", rpcOpenSession, opened)
	}
	var openArgs openSessionArgs
	if err := json.Unmarshal(opened[0].args, &openArgs); err != nil || openArgs.TargetSessionID != "child-1" || openArgs.GestureToken != "gest-tok-1" {
		t.Fatalf("open_session 参数不符：err=%v args=%+v", err, openArgs)
	}

	// 4. 浅色主题切换正常。
	palSig.Set(testPalette(false, true))
	tt.Frame()
	assertNoDeprecatedRPCs(t, opened)
	assertCleanReactive(t, tt)
}

func TestToolCardWorktreeModelEffortBusyRetryAndHandOff(t *testing.T) {
	nowMs := time.Now().UnixMilli()
	var calls []recordedRPC
	var pendingApprove func(json.RawMessage, error)
	var handOffOpened []recordedRPC

	pendingView := pluginsurface.View{
		SessionID: "sess-origin",
		InitialContext: makeToolContext(t, toolCardContext{
			SessionID: "sess-origin", CallID: "prop-1", ToolName: toolSpawnSession, Done: true,
			Details: makeRawJSON(t, spawnToolDetails{
				ProposalID: "prop-1", Initiation: "own_initiative",
				Title: "拆出日志重构", Summary: "在独立 worktree 里完成日志清理",
				OriginSessionID: "sess-origin", CreatedAt: nowMs, Status: statusPending,
			}),
		}),
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			calls = append(calls, recordedRPC{method: method, args: args})
			if method == rpcProposalApprove {
				pendingApprove = done
				return
			}
			done(json.RawMessage(`{"ok":true}`), nil)
		},
	}

	handOffView := pluginsurface.View{
		SessionID: "sess-origin",
		InitialContext: makeToolContext(t, toolCardContext{
			SessionID: "sess-origin", CallID: "call-ho-1", ToolName: "plume.spawn-session/hand_off_to_session", Done: true,
			Details: makeRawJSON(t, handOffToolDetails{
				ProposalID: "call-ho-1", Title: "移交执行会话",
				OriginSessionID: "sess-origin", StartedSessionID: "child-ho-1",
			}),
		}),
		Gesture: func(actionID, targetID string) (string, error) { return "tok-ho", nil },
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			handOffOpened = append(handOffOpened, recordedRPC{method: method, args: args})
			done(json.RawMessage(`{"ok":true}`), nil)
		},
	}

	deps := Deps{
		ModelPicker: func(opts ModelPickerOptions) {
			label := "Model Alpha"
			if opts.Selected == "p/beta" {
				label = "Model Beta"
			}
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:      opts.Key,
				Label:    func() string { return "选择模型" },
				Tone:     primitive.ToneGhost,
				Disabled: opts.Disabled,
				OnClick: func() {
					if opts.OnBeforeOpen != nil {
						opts.OnBeforeOpen()
					}
					if opts.OnSelect != nil {
						opts.OnSelect("p/beta")
					}
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Text(label).Style(s.FontSize(theme.FontControl))
				},
			})
		},
	}

	palSig := ui.NewSignal(testPalette(false, true))
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(10)).Children(func() {
			BuildToolCard(pendingView, deps)
			BuildToolCard(handOffView, deps)
		})
	}, 720, 460)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	// 默认空思考档位显示 locales.SettingsThinkingOff()（「关」）。
	if !tt.HasText("关") {
		t.Fatalf("默认空思考档位应显示「关」，texts=%q", tt.Texts())
	}

	// 1. 切换工作树开关 + 经 ModelPicker 切 Model Beta + 切思考档位「高」均发 proposal.update_options。
	if err := tt.Click("工作树"); err != nil {
		t.Fatalf("点击工作树开关失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click("选择模型"); err != nil {
		t.Fatalf("点击 ModelPicker 失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Model Beta") {
		t.Fatalf("ModelPicker 选择后应刷新为 Model Beta，texts=%q", tt.Texts())
	}
	if err := tt.Click("思考档位"); err != nil {
		t.Fatalf("点击思考档位失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click("高"); err != nil {
		t.Fatalf("选择思考档位「高」失败: %v", err)
	}
	tt.Frame()
	if len(calls) != 3 {
		t.Fatalf("三次选项修改应各触发一次 proposal.update_options，got=%+v", calls)
	}
	for i := 0; i < 3; i++ {
		if calls[i].method != rpcProposalUpdateOptions {
			t.Fatalf("第 %d 次选项调用应为 %s，got=%q", i, rpcProposalUpdateOptions, calls[i].method)
		}
	}

	// 2. 点击「开始」进入忙碌态，连点严禁重复派生。
	if err := tt.Click("开始"); err != nil {
		t.Fatalf("点击「开始」失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("正在开启…") {
		t.Fatalf("启动中应展示「正在开启…」，texts=%q", tt.Texts())
	}
	_ = tt.Click("正在开启…")
	_ = tt.Click("收起这条建议")
	tt.Frame()
	if len(calls) != 4 || calls[3].method != rpcProposalApprove {
		t.Fatalf("忙碌期连点严禁发出重复启动/忽略，got=%+v", calls)
	}
	var approveMeta cardActionMeta
	if err := json.Unmarshal(calls[3].args, &approveMeta); err != nil {
		t.Fatal(err)
	}
	if approveMeta.ProposalID != "prop-1" || approveMeta.UseWorktree == nil || !*approveMeta.UseWorktree ||
		approveMeta.Model == nil || *approveMeta.Model != "p/beta" ||
		approveMeta.ThinkingEffort == nil || *approveMeta.ThinkingEffort != "high" {
		t.Fatalf("proposal.approve 载荷不符：%#v", approveMeta)
	}

	// 3. 首次启动失败：解除忙碌、内联展示错误与「重试」按钮。
	pendingApprove(nil, errors.New("worktree init failed"))
	tt.Frame()
	if !tt.HasText("worktree init failed") || !tt.HasText("重试") {
		t.Fatalf("启动失败应展示错误与「重试」，texts=%q", tt.Texts())
	}

	// 4. 点击「重试」成功：就地缩成「新会话」过程行且不自动跳走。
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("点击「重试」失败: %v", err)
	}
	tt.Frame()
	pendingApprove(json.RawMessage(`{"ok":true,"proposalId":"prop-1","sessionId":"child-new-1"}`), nil)
	tt.Frame()
	if !tt.HasText("新会话") || tt.HasText("重试") || tt.HasText("worktree init failed") {
		t.Fatalf("重试成功后应就地缩成「新会话」过程行，texts=%q", tt.Texts())
	}

	// 5. 点击 HandOffCard 触发 open_session(child-ho-1)。
	if err := tt.Click("移交执行会话"); err != nil {
		t.Fatalf("点击 HandOffCard 失败: %v", err)
	}
	tt.Frame()
	if len(handOffOpened) != 1 || handOffOpened[0].method != rpcOpenSession {
		t.Fatalf("点击 HandOffCard 应调用 %s，got=%+v", rpcOpenSession, handOffOpened)
	}
	assertNoDeprecatedRPCs(t, calls)
	assertNoDeprecatedRPCs(t, handOffOpened)
	assertCleanReactive(t, tt)
}

func TestToolCardWorktreeHiddenWhenUnsupportedAndMultiCardIsolation(t *testing.T) {
	nowMs := time.Now().UnixMilli()
	bus := &viewEventBus{}
	var calls []recordedRPC

	// 卡 A（非 Git 项目隐藏工作树开关），卡 B（Git 项目带工作树开关）。
	viewA := pluginsurface.View{
		SessionID: "sess-multi",
		InitialContext: makeToolContext(t, toolCardContext{
			SessionID: "sess-multi", CallID: "prop-A", ToolName: toolSpawnSession, Done: true,
			Details: makeRawJSON(t, spawnToolDetails{
				ProposalID: "prop-A", Initiation: "own_initiative",
				Title: "提案 A", Summary: "非 Git 目录",
				OriginSessionID: "sess-multi", CreatedAt: nowMs, Status: statusPending,
				UseWorktree: true, WorktreeSupported: boolPtr(false),
			}),
		}),
		Subscribe: bus.subscribe,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			calls = append(calls, recordedRPC{method: method, args: args})
			done(json.RawMessage(`{"ok":true}`), nil)
		},
	}
	viewB := pluginsurface.View{
		SessionID: "sess-multi",
		InitialContext: makeToolContext(t, toolCardContext{
			SessionID: "sess-multi", CallID: "prop-B", ToolName: toolSpawnSession, Done: true,
			Details: makeRawJSON(t, spawnToolDetails{
				ProposalID: "prop-B", Initiation: "own_initiative",
				Title: "提案 B", Summary: "Git 项目目录",
				OriginSessionID: "sess-multi", CreatedAt: nowMs, Status: statusPending,
				UseWorktree: false, WorktreeSupported: boolPtr(true),
			}),
		}),
		Subscribe: bus.subscribe,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			calls = append(calls, recordedRPC{method: method, args: args})
			done(json.RawMessage(`{"ok":true}`), nil)
		},
	}

	// 验证单卡非 Git 项目不展示「工作树」按钮。
	plainTT := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(testPalette(false, true)))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			BuildToolCard(viewA, Deps{})
		})
	}, 600, 260)
	plainTT.SetLocale("zh-Hans")
	plainTT.Frame()
	if err := plainTT.Click("工作树"); err == nil {
		t.Fatalf("worktreeSupported=false 时不应展示工作树开关")
	}
	assertCleanReactive(t, plainTT)

	// 双卡同屏挂载：修改卡 B 选项与推送卡 A 的 card.updated 互不串草稿、互不干扰状态。
	multiBus := &viewEventBus{}
	viewA.Subscribe = multiBus.subscribe
	viewB.Subscribe = multiBus.subscribe
	var approveA, approveB cardActionMeta
	viewA.Call = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		if method == rpcProposalApprove {
			_ = json.Unmarshal(args, &approveA)
		}
		done(json.RawMessage(`{"ok":true}`), nil)
	}
	viewB.Call = func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
		if method == rpcProposalApprove {
			_ = json.Unmarshal(args, &approveB)
		}
		done(json.RawMessage(`{"ok":true}`), nil)
	}

	multiTT := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(testPalette(false, true)))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(12)).Children(func() {
			BuildToolCard(viewA, Deps{})
			BuildToolCard(viewB, Deps{})
		})
	}, 640, 520)
	multiTT.SetLocale("zh-Hans")
	multiTT.Frame()

	// 在卡 B 上开启工作树开关（卡 A 没有此开关，故唯一命中卡 B）。
	if err := multiTT.Click("工作树"); err != nil {
		t.Fatalf("点击卡 B 工作树开关失败: %v", err)
	}
	multiTT.Frame()

	// 仅向 prop-A 推送 card.updated(started)：卡 A 应变为「新会话」，卡 B 必须保持 pending 且保留已开启的工作树草稿！
	multiBus.emit(topicCardUpdated, spawnToolDetails{
		ProposalID: "prop-A", Title: "提案 A", OriginSessionID: "sess-multi",
		StartedSessionID: "child-A", Status: statusStarted,
	})
	multiTT.Frame()

	if !multiTT.HasText("新会话") || !multiTT.HasText("提案 B") || !multiTT.HasText("开始") {
		t.Fatalf("card.updated 按 ProposalID 精确过滤后，卡 A 应已启动而卡 B 仍待启动，texts=%q", multiTT.Texts())
	}
	// 点击卡 B 的「开始」，验证其携带独立草稿 useWorktree=true 且 ProposalID=prop-B。
	if err := multiTT.Click("开始"); err != nil {
		t.Fatalf("点击卡 B 开始失败: %v", err)
	}
	multiTT.Frame()
	if approveB.ProposalID != "prop-B" || approveB.UseWorktree == nil || !*approveB.UseWorktree {
		t.Fatalf("卡 B 草稿应独立保留 useWorktree=true，got=%+v (approveA=%+v)", approveB, approveA)
	}
	assertNoDeprecatedRPCs(t, calls)
	assertCleanReactive(t, multiTT)
}
