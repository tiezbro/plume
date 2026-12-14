// offer_view_test.go 验证 V06（BuildOffer）的出入场单驱、响应式排队数、到期倒计时与过期拦截、
// 整宽折叠头（无多余 X 钮）、ModelPicker 透传、三种决策 RPC、忙碌防连点保护、card.updated 撤回过滤与双语/主题热切。
package spawnsession

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type recordedRPC struct {
	method string
	args   json.RawMessage
}

type viewEventBus struct {
	subs []func(string, json.RawMessage)
}

func (b *viewEventBus) subscribe(fn func(string, json.RawMessage)) func() {
	idx := len(b.subs)
	b.subs = append(b.subs, fn)
	return func() {
		if idx >= 0 && idx < len(b.subs) {
			b.subs[idx] = nil
		}
	}
}

func (b *viewEventBus) emit(topic string, payload any) {
	raw, _ := json.Marshal(payload)
	for _, fn := range b.subs {
		if fn != nil {
			fn(topic, raw)
		}
	}
}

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

func assertNoDeprecatedRPCs(t *testing.T, calls []recordedRPC) {
	t.Helper()
	for _, c := range calls {
		if c.method == "proposal.start" || c.method == "session.open" {
			t.Fatalf("严禁调用已废弃 RPC 方法 %q", c.method)
		}
	}
}

func testPalette(dark, reduced bool) theme.Palette {
	p := theme.Compute(dark, theme.AccentBlue, 0.6)
	p.Reduced = reduced
	return p
}

func boolPtr(v bool) *bool { return &v }

func makeStubModelPicker(nextModel, nextLabel string) Deps {
	return Deps{
		ModelPicker: func(opts ModelPickerOptions) {
			label := "默认模型"
			switch opts.Selected {
			case nextModel:
				label = nextLabel
			case "p/beta":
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
						opts.OnSelect(nextModel)
					}
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Text(label).Style(s.FontSize(theme.FontControl))
				},
			})
		},
	}
}

func TestOfferCardEnterExitMotionAndReactiveExtraCount(t *testing.T) {
	resetOfferCoordinator()
	t.Cleanup(resetOfferCoordinator)

	extraSig := ui.NewSignal(0)
	showSig := ui.NewSignal(false)
	palSig := ui.NewSignal(testPalette(false, false))

	initCtx, _ := json.Marshal(map[string]any{
		"sessionId": "sess-motion",
		"requestId": "offer-motion-1",
		"kind":      "session_offer",
		"title":     "独立修浮动卡动效",
	})
	v := pluginsurface.View{
		PluginID:       "plume.spawn-session",
		SlotID:         "offer-request",
		SurfaceID:      "offer-motion-1",
		SessionID:      "sess-motion",
		PaneID:         "primary",
		InitialContext: initCtx,
		ExtraCount:     extraSig.Get,
	}

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Key("offer-motion-host").Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Padding(16),
			s.Background(theme.ColorOf(palSig, func(cur theme.Palette) s.Color { return cur.Shell })),
		).Children(func() {
			ui.Show(showSig.Get, func() {
				BuildOffer(v, Deps{})
			})
		})
	}, 720, 420)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 1. 弹出 OfferCard：独立模式应播放多帧入场过渡。
	showSig.Set(true)
	tt.Frame()
	if !tt.Animating() {
		t.Fatalf("OfferCard 弹出首帧应播放入场过渡")
	}
	for range 14 {
		tt.Advance(24 * time.Millisecond)
		tt.Frame()
	}
	if !tt.HasText("独立修浮动卡动效") {
		t.Fatalf("OfferCard 应完整展示标题，texts=%q", tt.Texts())
	}
	if tt.HasText("+1") {
		t.Fatalf("extraCount=0 时不应展示 +1")
	}

	// 2. 稳态下 ExtraCount 0->1->2 响应式更新，且不触发重播入场动画。
	extraSig.Set(1)
	tt.Frame()
	if !tt.HasText("+1") {
		t.Fatalf("OfferCard 应响应式刷新 +1 排队角标，texts=%q", tt.Texts())
	}
	if tt.Animating() {
		t.Fatalf("OfferCard 排队计数变化不应重播入场动画")
	}
	extraSig.Set(2)
	tt.Frame()
	if !tt.HasText("+2") {
		t.Fatalf("OfferCard 应响应式刷新 +2 排队角标，texts=%q", tt.Texts())
	}

	// 3. 关闭 OfferCard：应播放多帧退场过渡并干净卸载。
	showSig.Set(false)
	tt.Frame()
	tt.Advance(45 * time.Millisecond)
	tt.Frame()
	if !tt.Animating() {
		t.Fatalf("OfferCard 关闭 45ms 时应仍在播放退场动画")
	}
	for range 14 {
		tt.Advance(24 * time.Millisecond)
		tt.Frame()
	}
	if tt.HasText("独立修浮动卡动效") {
		t.Fatalf("OfferCard 退场完毕后应彻底移除，texts=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestOfferCardHostManagedMotionZeroExitCollapse(t *testing.T) {
	resetOfferCoordinator()
	t.Cleanup(resetOfferCoordinator)

	var calls []recordedRPC
	palSig := ui.NewSignal(testPalette(false, false))
	initCtx, _ := json.Marshal(map[string]any{
		"sessionId": "sess-managed",
		"requestId": "offer-managed-1",
		"title":     "宿主托管退场校验",
	})
	v := pluginsurface.View{
		PluginID:          "plume.spawn-session",
		SlotID:            "offer-request",
		SurfaceID:         "offer-managed-1",
		SessionID:         "sess-managed",
		PaneID:            "primary",
		InitialContext:    initCtx,
		HostManagedMotion: true,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			calls = append(calls, recordedRPC{method: method, args: args})
			done(json.RawMessage(`{"ok":true}`), nil)
		},
	}

	var hostEl ui.Element
	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
			hostEl = ui.Column().Key("managed-offer-col").Style(s.Width(s.Fill))
			hostEl.Children(func() { BuildOffer(v, Deps{}) })
		})
	}, 720, 420)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	if tt.Animating() {
		t.Fatalf("HostManagedMotion=true 时 BuildOffer 不应自行驱动入场动画")
	}
	tt.Frame()

	beforeH := hostEl.Bounds().H
	if beforeH < 60 {
		t.Fatalf("OfferCard 挂载后应占真实高度，got=%.1f", beforeH)
	}
	if err := tt.Click("就在这里做"); err != nil {
		t.Fatalf("点击「就在这里做」失败: %v (texts=%q)", err, tt.Texts())
	}
	if len(calls) != 1 || calls[0].method != rpcOfferDecline {
		t.Fatalf("期望调用 %s 一次，got=%+v", rpcOfferDecline, calls)
	}
	for frame := 0; frame < 4; frame++ {
		tt.Frame()
		if curH := hostEl.Bounds().H; curH < beforeH-2 {
			t.Fatalf("第 %d 帧 HostManagedMotion 下 OfferCard 不应抢先卸载坍塌父槽高度：before=%.1f cur=%.1f", frame, beforeH, curH)
		}
	}
	assertNoDeprecatedRPCs(t, calls)
	assertCleanReactive(t, tt)
}

func TestOfferCardCollapseModelPickerEffortBusyGuardExpiryAndWithdraw(t *testing.T) {
	resetOfferCoordinator()
	t.Cleanup(resetOfferCoordinator)

	// 1. 整宽折叠头（无多余 X 关闭钮）+ ModelPicker + 思考档位 + 忙碌防连点 + 失败恢复 + 永不询问。
	var calls []recordedRPC
	var pendingDone func(json.RawMessage, error)
	bus := &viewEventBus{}
	palSig := ui.NewSignal(testPalette(false, true))
	initCtx, _ := json.Marshal(map[string]any{
		"sessionId": "sess-1",
		"requestId": "offer-1",
		"title":     "独立修样式",
		"summary":   "不应展示的额外摘要段落",
		"payload": map[string]any{
			"offerId":     "offer-1",
			"sessionId":   "sess-1",
			"title":       "独立修样式",
			"useWorktree": true,
			"model":       "p/beta",
			"pending":     true,
		},
	})
	v := pluginsurface.View{
		SurfaceID:         "offer-1",
		SessionID:         "sess-1",
		PaneID:            "primary",
		InitialContext:    initCtx,
		HostManagedMotion: true,
		ExtraCount:        func() int { return 1 },
		Subscribe:         bus.subscribe,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			calls = append(calls, recordedRPC{method: method, args: args})
			pendingDone = done
		},
	}

	tt := ui.NewTester(func() {
		theme.Bind(palSig)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
			BuildOffer(v, makeStubModelPicker("p/gamma", "Model Gamma"))
		})
	}, 720, 420)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	for _, want := range []string{"要另开一个会话吗？", "独立修样式", "+1", "Model Beta", "以后不再问", "就在这里做", "开新会话"} {
		if !tt.HasText(want) {
			t.Fatalf("期望展示 %q，texts=%q", want, tt.Texts())
		}
	}
	if tt.HasText("不应展示的额外摘要段落") {
		t.Fatalf("OfferCard 不应渲染额外 summary 段落，texts=%q", tt.Texts())
	}
	// 1:1 对齐 c9e681b7：顶栏不得存在多余 X 关闭按钮。
	if err := tt.Click("忽略"); err == nil {
		t.Fatalf("V06 OfferCard 顶栏严禁出现多余「忽略」X 按钮，texts=%q", tt.Texts())
	}

	// 整宽头折叠与展开。
	if err := tt.Click("收起卡片"); err != nil {
		t.Fatalf("点击收起卡片失败: %v", err)
	}
	tt.Frame()
	if tt.HasText("开新会话") {
		t.Fatalf("收起后应隐藏操作按钮，texts=%q", tt.Texts())
	}
	if err := tt.Click("展开卡片"); err != nil {
		t.Fatalf("点击展开卡片失败: %v", err)
	}
	tt.Frame()

	// 经 deps.ModelPicker 切换模型至 p/gamma + 选思考档位「高」并点击「开新会话」。
	if err := tt.Click("选择模型"); err != nil {
		t.Fatalf("点击 ModelPicker 失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText("Model Gamma") {
		t.Fatalf("选择模型后应更新为 Model Gamma，texts=%q", tt.Texts())
	}
	if err := tt.Click("思考档位"); err != nil {
		t.Fatalf("点击思考档位失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click("高"); err != nil {
		t.Fatalf("点击高档位失败: %v", err)
	}
	tt.Frame()
	if err := tt.Click("开新会话"); err != nil {
		t.Fatalf("点击开新会话失败: %v", err)
	}
	tt.Frame()
	// 在途期连点其他按钮均被忙碌守卫拦截。
	_ = tt.Click("开新会话")
	_ = tt.Click("就在这里做")
	_ = tt.Click("以后不再问")
	tt.Frame()
	if len(calls) != 1 {
		t.Fatalf("忙碌期间连点严禁发出重复 RPC，got=%d (%+v)", len(calls), calls)
	}
	var meta cardActionMeta
	if err := json.Unmarshal(calls[0].args, &meta); err != nil {
		t.Fatalf("解析 offer.accept 参数失败: %v", err)
	}
	if calls[0].method != rpcOfferAccept || meta.OfferID != "offer-1" ||
		meta.Model == nil || *meta.Model != "p/gamma" ||
		meta.ThinkingEffort == nil || *meta.ThinkingEffort != "high" ||
		meta.UseWorktree == nil || !*meta.UseWorktree {
		t.Fatalf("offer.accept 参数不符：method=%q meta=%+v", calls[0].method, meta)
	}

	// 模拟首次失败：错误可见并解除忙碌允许重试。
	pendingDone(nil, errors.New("network busy"))
	tt.Frame()
	if !tt.HasText("network busy") {
		t.Fatalf("失败应内联展示错误信息，texts=%q", tt.Texts())
	}
	// 无关 offerId 的 card.updated 不应干扰当前卡。
	bus.emit(topicCardUpdated, offerCardPayload{OfferID: "other-offer", SessionID: "sess-1", Pending: boolPtr(false)})
	tt.Frame()
	// 点击「以后不再问」应成功触发 offer.never_ask。
	if err := tt.Click("以后不再问"); err != nil {
		t.Fatalf("错误恢复后点击「以后不再问」失败: %v", err)
	}
	tt.Frame()
	if len(calls) != 2 || calls[1].method != rpcOfferNeverAsk {
		t.Fatalf("期望第 2 次调用 %s，got=%+v", rpcOfferNeverAsk, calls)
	}
	pendingDone(json.RawMessage(`{"ok":true}`), nil)
	tt.Frame()

	// 语言与暗黑主题热切零报错。
	tt.SetLocale("en")
	palSig.Set(testPalette(true, true))
	tt.Frame()
	if !tt.HasText("Start a separate chat for this?") {
		t.Fatalf("切英文后标题应实时更新，texts=%q", tt.Texts())
	}
	assertNoDeprecatedRPCs(t, calls)
	assertCleanReactive(t, tt)

	// 2. 验证 v.ExpiresAt 倒计时与到期锁定。
	var expCalls []recordedRPC
	expTT := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(testPalette(false, true)))
		c := ui.Current()
		exp := c.Now().Add(3 * time.Second)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			BuildOffer(pluginsurface.View{
				SurfaceID:         "offer-exp",
				SessionID:         "sess-exp",
				ExpiresAt:         exp,
				HostManagedMotion: true,
				InitialContext:    marshalArgs(offerCardPayload{OfferID: "offer-exp", SessionID: "sess-exp", Title: "限时询问"}),
				Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
					expCalls = append(expCalls, recordedRPC{method: method, args: args})
					done(json.RawMessage(`{"ok":true}`), nil)
				},
			}, Deps{})
		})
	}, 640, 320)
	expTT.SetLocale("zh-Hans")
	expTT.Frame()
	if !strings.Contains(strings.Join(expTT.Texts(), " "), "后失效") {
		t.Fatalf("到期前应展示倒计时，texts=%q", expTT.Texts())
	}
	expTT.Advance(4 * time.Second)
	expTT.Frame()
	if !expTT.HasText("已过期") {
		t.Fatalf("超过 ExpiresAt 后应切换为已过期态，texts=%q", expTT.Texts())
	}
	_ = expTT.Click("开新会话")
	_ = expTT.Click("就在这里做")
	expTT.Frame()
	if len(expCalls) != 0 {
		t.Fatalf("已过期询问卡严禁继续发出决策 RPC，got=%+v", expCalls)
	}
	assertCleanReactive(t, expTT)

	// 3. 远端 card.updated(pending=false) 撤回（独立模式退场卸载）。
	wBus := &viewEventBus{}
	wTT := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(testPalette(false, true)))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			BuildOffer(pluginsurface.View{
				SurfaceID:      "offer-wd",
				SessionID:      "sess-wd",
				InitialContext: marshalArgs(offerCardPayload{OfferID: "offer-wd", SessionID: "sess-wd", Title: "远端撤回测试"}),
				Subscribe:      wBus.subscribe,
			}, Deps{})
		})
	}, 640, 320)
	wTT.SetLocale("zh-Hans")
	wTT.Frame()
	if !wTT.HasText("远端撤回测试") {
		t.Fatalf("初始应展示远端撤回测试")
	}
	wBus.emit(topicCardUpdated, offerCardPayload{OfferID: "offer-wd", SessionID: "sess-wd", Pending: boolPtr(false), Status: statusWithdrawn})
	wTT.Frame()
	if wTT.HasText("远端撤回测试") {
		t.Fatalf("远端撤回后独立询问卡应卸载，texts=%q", wTT.Texts())
	}
	assertCleanReactive(t, wTT)
}
