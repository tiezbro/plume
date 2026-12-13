// child_pane_test.go 无头验证通用嵌入式子会话组件 ChildPane 的多模式渲染、审批认领、拖放隔离、主题热切换与滚动条避让。
package transcript

import (
	"fmt"
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

func TestChildPaneLightDarkSlotsAndNoChromeAt340x640(t *testing.T) {
	a := newWiringTestApp()
	a.Sessions = []session.Summary{
		{ID: "child-s1", Title: "代码评审子会话", CWD: "/tmp/proj", Owner: "plume.subagents"},
		{ID: "child-empty", Title: "空白子会话", CWD: "/tmp/proj", Owner: "plume.side-chat"},
	}
	a.Views["child-s1"] = &state.SessionView{
		Id: "child-s1",
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "请核查并发锁边界", Done: true},
			{
				Id:       2,
				Seq:      1,
				Mine:     false,
				Thinking: "先检查互斥锁和通道关闭顺序。",
				Text:     "已检查锁边界，建议缩短临界区。",
				Done:     true,
				ToolCalls: []*state.ToolCallEntry{
					{Id: "tc-1", Name: "edit_file", Done: true, DiffAdded: 4, DiffRemoved: 2},
				},
			},
			{Id: 3, Seq: 2, Mine: true, Text: "顺便看看边界用例", Done: true},
			{Id: 4, Seq: 3, Mine: false, Text: "边界用例已覆盖完毕。", Done: true},
			{Id: 5, Seq: 4, Mine: true, Text: "输出总结即可", Done: true},
			{Id: 6, Seq: 5, Mine: false, Text: "总结：零竞态风险。", Done: true},
		},
		Queue: []session.QueueItem{{ID: "q-1", Text: "后续再补一轮压测"}},
	}
	a.Views["child-empty"] = &state.SessionView{Id: "child-empty"}

	cp := NewChildPane(nil)
	darkSig := ui.NewSignal(false)
	readOnlySig := ui.NewSignal(false)
	currentSIDSig := ui.NewSignal("child-s1")
	withAboveSlotSig := ui.NewSignal(true)
	headerClicks := 0
	aboveClicks := 0

	type buildKey struct {
		dark      bool
		readOnly  bool
		sid       string
		withAbove bool
	}

	tester := ui.NewTester(func() {
		ui.DynamicOn(func() buildKey {
			return buildKey{
				dark:      darkSig.Get(),
				readOnly:  readOnlySig.Get(),
				sid:       currentSIDSig.Get(),
				withAbove: withAboveSlotSig.Get(),
			}
		}, func(bk buildKey) {
			p := theme.Compute(bk.dark, s.RGB(59, 130, 246), 1.0)
			theme.With(p, func() {
				opts := ChildPaneOptions{
					PaneID:    "subagent-detail",
					SessionID: bk.sid,
					Width:     340,
					Height:    640,
					ReadOnly:  bk.readOnly,
					HeaderSlot: func() {
						pal := theme.Reader()
						primitive.ClickableBox(primitive.ClickableBoxSpec{
							Key:       "hdr-slot-btn",
							Label:     func() string { return "子智能体头部槽" },
							Tone:      primitive.ToneCard,
							Height:    28,
							FillWidth: true,
							Padding:   s.Padding(0, 8),
							OnClick:   func() { headerClicks++ },
							Children: func(_ primitive.InteractiveState) {
								ui.Text("子智能体头部槽").Style(s.FontSize(12), s.TextColor(palInk(pal)), s.SingleLine(true))
							},
						})
					},
				}
				if bk.withAbove {
					opts.AboveComposerSlot = func() {
						pal := theme.Reader()
						primitive.ClickableBox(primitive.ClickableBoxSpec{
							Key:       "above-slot-btn",
							Label:     func() string { return "输入框上方协作槽" },
							Tone:      primitive.ToneCard,
							Height:    26,
							FillWidth: true,
							Padding:   s.Padding(0, 8),
							OnClick:   func() { aboveClicks++ },
							Children: func(_ primitive.InteractiveState) {
								ui.Text("输入框上方协作槽").Style(s.FontSize(12), s.TextColor(palMuted(pal)), s.SingleLine(true))
							},
						})
					}
				}
				cp.Build(a, opts)
			})
		})
	}, 340, 640)
	defer tester.Close()
	tester.SetLocale("zh-Hans")

	tester.Frame()
	tester.Frame()
	var compCardRect ui.Rect
	if sub := cp.Lookup("subagent-detail"); sub != nil {
		compCardRect = sub.Composer.ComposerHandle.Bounds()
	}
	for _, want := range []string{"子智能体头部槽", "输入框上方协作槽", "请核查并发锁边界", "后续再补一轮压测"} {
		if !tester.HasText(want) {
			t.Fatalf("340x640 浅色子窗格应渲染 %q，实际画面=%q", want, tester.Texts())
		}
	}
	navInfo, ok := tester.AccessByRole(ui.RoleGroup, locales.In("zh-Hans").ChatQuestionNavLabel())
	if !ok {
		t.Fatal("多轮子会话窗格应渲染左侧 QuestionNav")
	}
	if math.Abs(float64(navInfo.Bounds.X)) > 1 {
		t.Fatalf("340px 窄子会话下 QuestionNav 应贴左 X=0，实际 X=%.1f", navInfo.Bounds.X)
	}
	if _, ok := tester.Find(locales.In("zh-Hans").ChatComposerLabel()); !ok {
		t.Fatalf("非只读模式应渲染富文本输入框，实际画面=%q", tester.Texts())
	}
	if math.Abs(float64(compCardRect.X-16)) > 1 || math.Abs(float64(340-(compCardRect.X+compCardRect.W)-16)) > 1 || math.Abs(float64(640-(compCardRect.Y+compCardRect.H)-19)) > 1 {
		t.Fatalf("340x640 子会话输入框应保持左右 16px、底 19px 外边距，实际 rect=%+v", compCardRect)
	}
	if got := cp.Lookup("subagent-detail"); got == nil || got.Mode != pane.ModeChild || got.StageW != 340 || got.SessionID != "child-s1" {
		t.Fatalf("ChatPane 元数据不符：%+v", got)
	}
	if err := tester.Click("子智能体头部槽"); err != nil {
		t.Fatalf("点击 HeaderSlot 失败: %v", err)
	}
	if err := tester.Click("输入框上方协作槽"); err != nil {
		t.Fatalf("点击 AboveComposerSlot 失败: %v", err)
	}
	if headerClicks != 1 || aboveClicks != 1 {
		t.Fatalf("插槽点击计数不符：header=%d above=%d", headerClicks, aboveClicks)
	}

	// 深色模式 + 默认 BuildChatPaneFor 路径（无 AboveComposerSlot）。
	darkSig.Set(true)
	withAboveSlotSig.Set(false)
	tester.Frame()
	tester.Frame()
	if !tester.HasText("子智能体头部槽") || !tester.HasText("请核查并发锁边界") {
		t.Fatalf("深色模式下子窗格渲染异常，画面=%q", tester.Texts())
	}

	// 空白子会话：跳过欢迎大卡片，直接呈现输入框与头部槽。
	currentSIDSig.Set("child-empty")
	tester.Frame()
	tester.Frame()
	if _, ok := tester.Find("Plume Logo"); ok {
		t.Fatalf("空白子会话不应渲染主舞台欢迎大卡，画面=%q", tester.Texts())
	}
	if _, ok := tester.Find(locales.In("zh-Hans").ChatComposerLabel()); !ok {
		t.Fatalf("空白子会话仍应渲染输入框，画面=%q", tester.Texts())
	}

	// ReadOnly 模式：仅渲染消息流，不渲染输入框。
	currentSIDSig.Set("child-s1")
	readOnlySig.Set(true)
	tester.Frame()
	tester.Frame()
	if _, ok := tester.Find(locales.In("zh-Hans").ChatComposerLabel()); ok {
		t.Fatal("ReadOnly 模式不应渲染输入框")
	}
	if !tester.HasText("请核查并发锁边界") {
		t.Fatalf("ReadOnly 模式应继续展示消息正文，画面=%q", tester.Texts())
	}
	assertCleanReactive(t, tester)
}

func TestChildPaneIsolationApprovalClaimFocusAndMarkdown(t *testing.T) {
	a := newWiringTestApp()
	a.Views["s-a"] = &state.SessionView{
		Id:       "s-a",
		Messages: []*state.ChatMessage{{Id: 1, Mine: true, Text: "子面板A消息", Done: true}},
	}
	a.Views["s-b"] = &state.SessionView{
		Id:       "s-b",
		Messages: []*state.ChatMessage{{Id: 2, Mine: true, Text: "子面板B消息", Done: true}},
	}
	a.Views["s-c"] = &state.SessionView{
		Id:       "s-c",
		Messages: []*state.ChatMessage{{Id: 3, Mine: true, Text: "子面板C消息", Done: true}},
	}

	cp := NewChildPane(nil)
	if got := cp.Pane("pre-created"); got == nil || got.Mode != pane.ModeChild {
		t.Fatalf("Pane 惰性创建应返回 ModeChild 实例，got=%+v", got)
	}
	cp.Release("pre-created")
	if cp.Lookup("pre-created") != nil {
		t.Fatal("Release 后应移除 pre-created")
	}

	var events []string
	claimFn := func(sid, owner string) func() {
		events = append(events, "claim:"+owner+":"+sid)
		released := false
		return func() {
			if released {
				return
			}
			released = true
			events = append(events, "release:"+owner+":"+sid)
		}
	}

	sidASig := ui.NewSignal("s-a")
	claimASig := ui.NewSignal(true)
	pal := theme.Compute(false, s.RGB(59, 130, 246), 1.0)
	type side1Key struct {
		sid   string
		claim bool
	}

	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.DynamicOn(func() side1Key {
					return side1Key{sid: sidASig.Get(), claim: claimASig.Get()}
				}, func(k side1Key) {
					cp.Build(a, ChildPaneOptions{
						PaneID:         "side-1",
						SessionID:      k.sid,
						Width:          340,
						Height:         520,
						ClaimApprovals: k.claim,
						OnClaim:        claimFn,
						HeaderSlot: func() {
							BuildChildMarkdown(a, "brief-md", "**任务简报正文**")
						},
					})
				})
				cp.Build(a, ChildPaneOptions{
					PaneID:         "side-2",
					SessionID:      "s-b",
					Width:          340,
					Height:         520,
					ClaimApprovals: true,
					OnClaim:        claimFn,
				})
			})
		})
	}, 700, 560)
	defer tester.Close()

	tester.Frame()
	tester.Frame()
	if !tester.HasText("子面板A消息") || !tester.HasText("子面板B消息") || !tester.HasText("任务简报正文") {
		t.Fatalf("同帧双子窗格与 BuildChildMarkdown 应各自渲染，画面=%q", tester.Texts())
	}
	if len(events) != 2 || events[0] != "claim:side-1:s-a" || events[1] != "claim:side-2:s-b" {
		t.Fatalf("首帧认领事件不符：%v", events)
	}
	cp.FocusComposer("side-1")
	tester.Frame()

	// side-1 切换会话至 s-c：先认领新会话再释放旧会话，防引用计数归零闪烁。
	sidASig.Set("s-c")
	tester.Frame()
	if len(events) != 4 || events[2] != "claim:side-1:s-c" || events[3] != "release:side-1:s-a" {
		t.Fatalf("切换会话应先 claim 新再 release 旧：%v", events)
	}

	// 关闭 ClaimApprovals 立即释放 side-1 认领。
	claimASig.Set(false)
	tester.Frame()
	if len(events) != 5 || events[4] != "release:side-1:s-c" {
		t.Fatalf("关闭 ClaimApprovals 应释放认领：%v", events)
	}

	// ReleaseAll 释放剩余全部窗格与认领。
	cp.ReleaseAll()
	if len(events) != 6 || events[5] != "release:side-2:s-b" {
		t.Fatalf("ReleaseAll 应释放剩余认领：%v", events)
	}
	if cp.Lookup("side-1") != nil || cp.Lookup("side-2") != nil {
		t.Fatal("ReleaseAll 后应清空已缓存的 ChatPane")
	}
	assertCleanReactive(t, tester)
}

func TestChildPaneDropRoutingPopoutIsolationAndReadOnly(t *testing.T) {
	a := newWiringTestApp()
	a.Views["s-drop"] = &state.SessionView{Id: "s-drop"}

	var gotPane *pane.ChatPane
	var gotFiles []string
	cp := NewChildPane(&Host{
		AttachFilePaths: func(target *state.ChatPane, paths []string) {
			gotPane = target
			gotFiles = append([]string(nil), paths...)
		},
	})
	readOnlySig := ui.NewSignal(false)
	popoutSig := ui.NewSignal(false)
	pal := theme.Compute(false, s.RGB(59, 130, 246), 1.0)
	type dropKey struct {
		readOnly bool
		popout   bool
	}
	tester := ui.NewTester(func() {
		theme.With(pal, func() {
			ui.DynamicOn(func() dropKey {
				return dropKey{readOnly: readOnlySig.Get(), popout: popoutSig.Get()}
			}, func(k dropKey) {
				cp.Build(a, ChildPaneOptions{
					PaneID:    "sidechat-drop-1",
					SessionID: "s-drop",
					Width:     360,
					Height:    520,
					ReadOnly:  k.readOnly,
					Popout:    k.popout,
					EmptySlot: func() {
						ui.Box().Key("empty-slot").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
					},
					AboveComposerSlot: func() {
						ui.Box().Key("above-slot").Style(s.Height(20), s.Width(s.Fill))
					},
				})
			})
		})
	}, 360, 520)
	defer tester.Close()

	// 1. 停靠可写自定义分支：登记 VisibleChildPanes，并把 DropFiles 精确路由给 chatPane。
	tester.Frame()
	tester.Frame()
	wantPane := cp.Lookup("sidechat-drop-1")
	if wantPane == nil {
		t.Fatal("应已创建 sidechat-drop-1 子窗格")
	}
	if a.ChildPaneAtPoint(180, 240) != wantPane {
		t.Fatalf("停靠可写子窗格应登记进 VisibleChildPanes，got=%v rect=%+v", a.ChildPaneAtPoint(180, 240), wantPane.PaneRect)
	}
	if taken := tester.DropFiles(ui.Point{X: 180, Y: 240}, "/tmp/demo.go"); !taken {
		t.Fatal("可写 ChildPane 应接管拖放文件")
	}
	if gotPane != wantPane || len(gotFiles) != 1 || gotFiles[0] != "/tmp/demo.go" {
		t.Fatalf("DropFiles 应路由给 sidechat-drop-1，gotPane=%v files=%v", gotPane, gotFiles)
	}

	// 2. 独立弹出窗（Popout=true）：不写入主窗 VisibleChildPanes，仍直接接管拖放文件。
	popoutSig.Set(true)
	gotPane, gotFiles = nil, nil
	tester.Frame()
	if len(a.Composer.VisibleChildPanes) != 0 {
		t.Fatalf("Popout 子窗格不应污染主窗 VisibleChildPanes，got=%d", len(a.Composer.VisibleChildPanes))
	}
	if taken := tester.DropFiles(ui.Point{X: 180, Y: 240}, "/tmp/popout.png"); !taken {
		t.Fatal("独立弹出窗内的可写 ChildPane 仍应直接接管拖放文件")
	}
	if gotPane != wantPane || len(gotFiles) != 1 || gotFiles[0] != "/tmp/popout.png" {
		t.Fatalf("弹出窗 DropFiles 应路由给子窗格，gotPane=%v files=%v", gotPane, gotFiles)
	}

	// 3. 只读模式：不登记 VisibleChildPanes，也不消费 DropFiles。
	popoutSig.Set(false)
	readOnlySig.Set(true)
	gotPane, gotFiles = nil, nil
	tester.Frame()
	tester.Frame()
	if len(a.Composer.VisibleChildPanes) != 0 {
		t.Fatalf("ReadOnly 子窗格不应登记进 VisibleChildPanes，got=%d", len(a.Composer.VisibleChildPanes))
	}
	if taken := tester.DropFiles(ui.Point{X: 180, Y: 240}, "/tmp/ro.txt"); taken {
		t.Fatal("ReadOnly 子窗格不应消费拖放文件")
	}
	if gotPane != nil || len(gotFiles) != 0 {
		t.Fatalf("ReadOnly 子窗格不应触发附件回调，gotPane=%v files=%v", gotPane, gotFiles)
	}
	assertCleanReactive(t, tester)
}

func TestChildPaneThemeSwitchZeroRemountAndCleanSignals(t *testing.T) {
	a := newWiringTestApp()
	a.Prefs.ReduceMotion = "on"
	a.Sessions = []session.Summary{
		{ID: "child-p8", Title: "P8 子会话", CWD: "/tmp/proj", Owner: "plume.side-chat"},
	}
	a.Views["child-p8"] = &state.SessionView{
		Id: "child-p8",
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "核验主题零重建", Done: true},
			{Id: 2, Seq: 1, Mine: false, Text: "已挂载保留模式。", Done: true},
		},
	}

	cp := NewChildPane(nil)
	darkSig := ui.NewSignal(false)
	rootBuilds, headerBuilds, aboveBuilds := 0, 0, 0

	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   s.RGB(59, 130, 246),
				Contrast: 0.6,
				Reduced:  true,
			}
		})
		theme.Bind(res)
		rootBuilds++
		cp.Build(a, ChildPaneOptions{
			PaneID:    "p8-child",
			SessionID: "child-p8",
			Width:     360,
			Height:    600,
			HeaderSlot: func() {
				headerBuilds++
				ui.Box().Key("p8-child-hdr").Style(
					s.Width(s.Fill), s.Height(28),
					s.Background(theme.ColorOf(res, func(cur theme.Palette) s.Color { return cur.Card })),
				).Children(func() {
					ui.Text("子会话头").Style(
						s.FontSize(12),
						s.TextColor(theme.ColorOf(res, func(cur theme.Palette) s.Color { return cur.Ink })),
					)
				})
			},
			AboveComposerSlot: func() {
				aboveBuilds++
				ui.Box().Key("p8-child-above").Style(
					s.Width(s.Fill), s.Height(22),
					s.Background(theme.ColorOf(res, func(cur theme.Palette) s.Color { return cur.Card })),
				)
			},
		})
	}, 360, 600)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	beforeRoot, beforeHdr, beforeAbove := rootBuilds, headerBuilds, aboveBuilds
	if beforeRoot == 0 || beforeHdr == 0 || beforeAbove == 0 {
		t.Fatalf("expected child pane mounted before theme switch: root=%d hdr=%d above=%d", beforeRoot, beforeHdr, beforeAbove)
	}
	lightPx := tester.Image().RGBAAt(2, 40)

	darkSig.Set(true)
	tester.SetDark(true)
	tester.Frame()
	tester.Frame()

	if rootBuilds != beforeRoot || headerBuilds != beforeHdr || aboveBuilds != beforeAbove {
		t.Fatalf("theme switch must not remount child pane: before=(%d,%d,%d) after=(%d,%d,%d)",
			beforeRoot, beforeHdr, beforeAbove, rootBuilds, headerBuilds, aboveBuilds)
	}
	if tester.Image().RGBAAt(2, 40) == lightPx {
		t.Fatal("child pane background pixel must update reactively on dark theme switch")
	}
	assertCleanReactive(t, tester)
}

func TestChildPaneScrollbarAvoidsFloatingComposer(t *testing.T) {
	for _, mode := range []string{"floating", "above-slot", "readonly"} {
		t.Run(mode, func(t *testing.T) {
			a := newWiringTestApp()
			const sid = "dock-child"
			a.Sessions = []session.Summary{{ID: sid, Title: "子会话滚动回归"}}
			sv := &state.SessionView{Id: sid}
			for i := range 20 {
				sv.Messages = append(
					sv.Messages,
					&state.ChatMessage{Id: i*2 + 1, Seq: i * 2, Mine: true, Text: fmt.Sprintf("第%d轮问题", i), Done: true},
					&state.ChatMessage{Id: i*2 + 2, Seq: i*2 + 1, Text: "这是子会话用于验证滚动条的长消息。\n\n回复正文通过真实消息列表渲染。", Done: true},
				)
			}
			a.Views[sid] = sv
			child := NewChildPane(nil)
			pal := theme.Compute(false, s.RGB(59, 130, 246), 1)
			opts := ChildPaneOptions{PaneID: "dock-child-pane", SessionID: sid, Width: 420, Height: 640, ReadOnly: mode == "readonly"}
			if mode == "above-slot" {
				opts.AboveComposerSlot = func() { ui.Text("输入框上方槽位") }
			}
			tt := ui.NewTester(func() {
				theme.With(pal, func() {
					ui.Current().Root().Style(s.Background(pal.Shell))
					child.Build(a, opts)
				})
			}, 420, 640)
			defer tt.Close()
			tt.Frame()
			tt.Frame()
			tt.Advance(time.Second)
			cp := child.Lookup(opts.PaneID)
			vp := a.TranscriptViewportFor(cp, sv)
			r := vp.ListEl.Bounds()
			if mode != "floating" {
				if mode == "above-slot" && r.Y+r.H > cp.EnsureComposer().ComposerHandle.Bounds().Y {
					t.Fatal("行内输入框被消息列表覆盖")
				}
				assertCleanReactive(t, tt)
				return
			}
			x, y := r.X+r.W-5, r.Y+r.H-42
			tt.MoveTo(ui.Point{X: r.X + 30, Y: r.Y + 30})
			tt.Advance(2 * time.Second)
			tt.Frame()
			before := tt.Image().RGBAAt(int(x), int(y))
			tt.MoveTo(ui.Point{X: x, Y: y})
			tt.Advance(300 * time.Millisecond)
			tt.Frame()
			after := tt.Image().RGBAAt(int(x), int(y))
			if before != after {
				t.Fatalf("子会话输入框右侧唤醒滚动条：%v→%v", before, after)
			}
			assertCleanReactive(t, tt)
		})
	}
}
