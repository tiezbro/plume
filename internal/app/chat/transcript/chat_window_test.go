package transcript

import (
	"fmt"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func makeLongMarkdownReply(round int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## 第 %d 轮回复概览\n\n", round+1)
	for sec := 1; sec <= 12; sec++ {
		fmt.Fprintf(&b, "### 小节 %d.%d\n\n", round+1, sec)
		b.WriteString("这是一段用于验证长助手回复块级虚拟化与窗外跳过 Markdown 拆块解析的详细说明段落，")
		b.WriteString("包含足够多的字节数与独立段落块以超过 ReplyChunkMinBytes 与 ReplyChunkMinBlocks 阈值。\n\n")
		fmt.Fprintf(&b, "- 要点 A：回合 %d 小节 %d 的验证条目\n- 要点 B：确保分块数量大于 1\n\n", round+1, sec)
	}
	return b.String()
}

func makeMultiRoundView(id string, rounds int, longReplies bool) *state.SessionView {
	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.Local)
	msgs := make([]*state.ChatMessage, 0, rounds*2)
	for r := 0; r < rounds; r++ {
		at := base.Add(time.Duration(r) * time.Minute)
		replyText := fmt.Sprintf("这是第 %d 轮的简洁回复内容。", r+1)
		if longReplies {
			replyText = makeLongMarkdownReply(r)
		}
		msgs = append(msgs,
			&state.ChatMessage{
				Id:        r*2 + 1,
				Seq:       r*2 + 1,
				Mine:      true,
				Text:      fmt.Sprintf("第 %d 轮提问", r+1),
				Done:      true,
				CreatedAt: at,
			},
			&state.ChatMessage{
				Id:        r*2 + 2,
				Seq:       r*2 + 2,
				Mine:      false,
				Text:      replyText,
				Done:      true,
				ModelID:   "model-a",
				CreatedAt: at.Add(15 * time.Second),
			},
		)
	}
	return &state.SessionView{Id: id, Messages: msgs}
}

func TestTranscriptWindowDefault10RoundsAndSkipOffscreenParsing(t *testing.T) {
	// 1. 短回复 25 轮会话：默认保留完整 10 轮 (15,25)。
	shortSV := makeMultiRoundView("win-short-25", 25, false)
	shortApp := &state.App{CurrentID: shortSV.Id, Views: map[string]*state.SessionView{shortSV.Id: shortSV}}
	shortItems, ss, se, stotal, _ := sessionTranscriptItemsWindowedForApp(shortApp, shortSV, &shortSV.TranscriptViewport, false, false, false)
	if ss != 15 || se != 25 || stotal != 25 || shortItems[0].Kind != state.ItemShowEarlier || shortItems[0].WindowHiddenCount != 15 || shortItems[0].WindowStepCount != 10 {
		t.Fatalf("短回复 25 轮默认应展示 (15,25) 且步进 10 轮，got (%d,%d)/%d first=%+v", ss, se, stotal, shortItems[0])
	}

	// 2. 长回复 25 轮会话：受内容量预算约束自动收紧至 < 10 轮且 >= 1 轮，窗外旧轮绝不触发 Markdown 拆块解析。
	sv := makeMultiRoundView("win-25", 25, true)
	a := &state.App{CurrentID: sv.Id, Views: map[string]*state.SessionView{sv.Id: sv}}
	vp := &sv.TranscriptViewport

	items, start, end, total, weights := sessionTranscriptItemsWindowedForApp(a, sv, vp, false, false, false)
	if end != 25 || total != 25 || vp.WindowTotalTurns != 25 || end-start < kit.DefaultTranscriptWindowMinTurns || end-start >= kit.DefaultTranscriptWindowTurns {
		t.Fatalf("长回复 25 轮默认窗口应按内容预算收紧到 [1,10) 轮，got (%d,%d)/%d", start, end, total)
	}
	if len(items) == 0 || items[0].Kind != state.ItemShowEarlier || items[0].WindowHiddenCount != start || items[0].WindowStepCount <= 0 || items[0].RoundIdx != -1 || items[0].Turn != -1 {
		t.Fatalf("默认窗口首项应为 ItemShowEarlier(hidden=%d)，got %+v", start, items[0])
	}
	var userRounds []int
	for _, it := range items {
		if it.Kind == state.ItemShowLater {
			t.Fatalf("默认末尾窗口不应出现 ItemShowLater")
		}
		if it.Kind == state.ItemUser {
			userRounds = append(userRounds, it.RoundIdx)
		}
	}
	if len(userRounds) != end-start || userRounds[0] != start || userRounds[len(userRounds)-1] != 24 {
		t.Fatalf("默认窗口应恰好包含第 %d..24 轮，got %v", start, userRounds)
	}

	// 核心性能契约：窗外旧轮（0..start-1）绝不触发 Markdown 拆块解析；窗内（start..24）正常拆块。
	for r := 0; r < start; r++ {
		asst := sv.Messages[r*2+1]
		if len(asst.Text) < state.ReplyChunkMinBytes {
			t.Fatalf("测试数据长度不足拆块阈值：%d", len(asst.Text))
		}
		if asst.ReplyChunks != nil {
			t.Fatalf("窗外第 %d 轮助手回复不应被提前拆块解析", r)
		}
	}
	for r := start; r < 25; r++ {
		if sv.Messages[r*2+1].ReplyChunks == nil {
			t.Fatalf("窗内第 %d 轮超长助手回复应构建 ReplyChunks", r)
		}
	}

	// 向前按步进展开一次后，仅新进入窗口的轮次被解析，仍在窗外的轮次依旧跳过。
	step := items[0].WindowStepCount
	vp.Window.EarlierWithStep(weights, step)
	items2, start2, end2, _, _ := sessionTranscriptItemsWindowedForApp(a, sv, vp, false, false, false)
	if start2 != start-step || end2 != 25 || items2[0].Kind != state.ItemShowEarlier || items2[0].WindowHiddenCount != start2 {
		t.Fatalf("展开一次后窗口应为 (%d,25)，got (%d,%d) first=%+v", start-step, start2, end2, items2[0])
	}
	for r := 0; r < start2; r++ {
		if sv.Messages[r*2+1].ReplyChunks != nil {
			t.Fatalf("仍在窗外的第 %d 轮助手回复不应被提前拆块解析", r)
		}
	}
	for r := start2; r < start; r++ {
		if sv.Messages[r*2+1].ReplyChunks == nil {
			t.Fatalf("展开进窗内的第 %d 轮超长助手回复应构建 ReplyChunks", r)
		}
	}
}

func TestTranscriptWindowCrossRoundBoundaries(t *testing.T) {
	yesterday := time.Date(2026, 6, 1, 9, 0, 0, 0, time.Local)
	today := time.Date(2026, 6, 2, 10, 0, 0, 0, time.Local)
	sv := &state.SessionView{Id: "win-boundary"}
	for r := 0; r < 15; r++ {
		at := yesterday.Add(time.Duration(r) * time.Minute)
		modelID := "model-old"
		if r >= 5 {
			at = today.Add(time.Duration(r-5) * time.Minute)
			modelID = "model-new"
		}
		// 每轮预留 seq 间隔（r*3+1 用户、r*3+2 助手，r*3+3 可作为轮间隐藏 seq）。
		sv.Messages = append(sv.Messages,
			&state.ChatMessage{Id: r*2 + 1, Seq: r*3 + 1, Mine: true, Text: fmt.Sprintf("问题 %d", r+1), Done: true, CreatedAt: at},
			&state.ChatMessage{Id: r*2 + 2, Seq: r*3 + 2, Mine: false, Text: fmt.Sprintf("回答 %d", r+1), Done: true, ModelID: modelID, CreatedAt: at.Add(10 * time.Second)},
		)
	}
	sv.CompactionRuns = []session.CompactionRun{
		{ID: "cmp-old", AfterSeq: 8, Status: "done", BeforeMsgs: 8, AfterMsgs: 3},       // 归属第 2 轮（窗外）
		{ID: "cmp-between", AfterSeq: 15, Status: "done", BeforeMsgs: 14, AfterMsgs: 4}, // 位于第 4 轮末尾与第 5 轮用户之间
		{ID: "cmp-tail", AfterSeq: 999, Status: "done", BeforeMsgs: 30, AfterMsgs: 6},   // 位于全会话最末尾
	}
	a := &state.App{CurrentID: sv.Id, Views: map[string]*state.SessionView{sv.Id: sv}}
	vp := &sv.TranscriptViewport

	items, start, end, total, _ := sessionTranscriptItemsWindowedForApp(a, sv, vp, false, false, false)
	if start != 5 || end != 15 || total != 15 {
		t.Fatalf("默认窗口应为 (5,15)/15，got (%d,%d)/%d", start, end, total)
	}
	var sawTimeSep, sawModelSwitch, sawOldCmp, sawBetweenCmp, sawTailCmp bool
	for _, it := range items {
		switch it.Kind {
		case state.ItemUser:
			if it.RoundIdx == 5 && it.ShowTimeSep {
				sawTimeSep = true
			}
		case state.ItemModelSwitch:
			if it.RoundIdx == 5 && it.FromModel == "model-old" && it.ToModel == "model-new" {
				sawModelSwitch = true
			}
		case state.ItemCompaction:
			switch it.Compaction.ID {
			case "cmp-old":
				sawOldCmp = true
			case "cmp-between":
				sawBetweenCmp = true
			case "cmp-tail":
				sawTailCmp = true
			}
		}
	}
	if !sawTimeSep {
		t.Fatal("窗外跨天状态应同步至窗内首轮并产生 ShowTimeSep")
	}
	if !sawModelSwitch {
		t.Fatal("窗外模型切换状态应同步至窗内首轮并产生 ItemModelSwitch(model-old -> model-new)")
	}
	if sawOldCmp {
		t.Fatal("归属窗外第 2 轮的 cmp-old 不应漏入窗内")
	}
	if !sawBetweenCmp || !sawTailCmp {
		t.Fatalf("窗界压缩行与末尾压缩行应在末尾窗口展示：between=%v tail=%v", sawBetweenCmp, sawTailCmp)
	}

	// 跨窗跳回第 0 轮（hasLater=true）且 running=true：末尾挂 ItemShowLater，不挂 ItemTail/HasTail 与 cmp-tail。
	if !vp.Window.Reveal(0, total) {
		t.Fatal("应成功重定位到前部窗口")
	}
	earlyItems, es, ee, _, _ := sessionTranscriptItemsWindowedForApp(a, sv, vp, true, false, false)
	if es != 0 || ee != 10 {
		t.Fatalf("重定位后窗口应为 (0,10)，got (%d,%d)", es, ee)
	}
	last := earlyItems[len(earlyItems)-1]
	if last.Kind != state.ItemShowLater || last.WindowHiddenCount != 5 || last.RoundIdx != -1 || last.Turn != -1 {
		t.Fatalf("hasLater 时末尾项应为 ItemShowLater(hidden=5)，got %+v", last)
	}
	for _, it := range earlyItems {
		if it.Kind == state.ItemTail || it.HasTail {
			t.Fatalf("hasLater 时不应挂载 ItemTail/HasTail：%#v", it)
		}
		if it.Kind == state.ItemCompaction && it.Compaction != nil && it.Compaction.ID == "cmp-tail" {
			t.Fatal("hasLater 时不应提前发射末尾未归属压缩行 cmp-tail")
		}
	}
	// 验证 firstVisibleTranscriptRound：首行落在顶部按钮取首轮，落在末尾非回合项（ItemShowLater/ItemTail）应回扫取末轮而非 -1。
	if got := firstVisibleTranscriptRound(earlyItems, 0); got != 0 {
		t.Fatalf("firstVis=0 应命中第 0 轮，got %d", got)
	}
	if got := firstVisibleTranscriptRound(earlyItems, len(earlyItems)-1); got != 9 {
		t.Fatalf("firstVis 落在末尾 ItemShowLater 时应回扫命中第 9 轮，got %d", got)
	}
}

func TestTranscriptWindowViewportCacheIsolationAndReset(t *testing.T) {
	sv := makeMultiRoundView("win-iso", 25, false)
	popout := &state.SessionPopoutWindow{SessionID: sv.Id}
	a := &state.App{
		CurrentID: sv.Id,
		Views:     map[string]*state.SessionView{sv.Id: sv},
	}
	a.SessionWindows = map[string]*state.SessionPopoutWindow{sv.Id: popout}

	mainVP := &sv.TranscriptViewport
	popVP := &popout.Viewport

	mainItems, ms, me, total, _ := sessionTranscriptItemsWindowedForApp(a, sv, mainVP, false, false, false)
	if ms != 15 || me != 25 || cap(mainItems) != len(mainItems) {
		t.Fatalf("主窗默认窗口及缓存切片容量保护异常：(%d,%d) len=%d cap=%d", ms, me, len(mainItems), cap(mainItems))
	}
	// 追加不会污染缓存。
	_ = append(mainItems, state.TranscriptItem{Kind: state.ItemSlack, Key: "tmp"})
	if len(mainVP.WindowCacheItems) != len(mainItems) {
		t.Fatal("返回切片的三索引保护失效，append 污染了主窗缓存")
	}

	popVP.Window.Reveal(0, total)
	popItems, ps, pe, _, _ := sessionTranscriptItemsWindowedForApp(a, sv, popVP, false, false, false)
	if ps != 0 || pe != 10 || popItems[len(popItems)-1].Kind != state.ItemShowLater {
		t.Fatalf("独立窗切到旧轮应产出 (0,10) 与 ItemShowLater，got (%d,%d)", ps, pe)
	}
	// 主窗缓存未受独立窗影响。
	mainAgain, ms2, me2, _, _ := sessionTranscriptItemsWindowedForApp(a, sv, mainVP, false, false, false)
	if ms2 != 15 || me2 != 25 || mainAgain[0].Kind != state.ItemShowEarlier {
		t.Fatalf("主窗视口与缓存不应受独立窗影响：(%d,%d)", ms2, me2)
	}

	// 独立窗停在旧窗（HasLater=true）时即使在底部，RecordUnreadIfAway 也要计未读。
	popVP.RecordUnreadIfAway()
	if popVP.UnreadWhileAway != 1 {
		t.Fatalf("hasLater 视口收到新内容时应累加 UnreadWhileAway，got %d", popVP.UnreadWhileAway)
	}

	// ResetTranscriptToLatestForSession 同步将主窗与独立窗恢复到最新末尾。
	mainVP.PendingJumpMsgID = 9
	mainVP.UnreadWhileAway = 3
	popVP.PendingAnchorKey = "user-1"
	a.ResetTranscriptToLatestForSession(sv)
	if mainVP.PendingJumpMsgID != 0 || mainVP.UnreadWhileAway != 0 || popVP.Window.HasLater(total) || popVP.PendingAnchorKey != "" || popVP.UnreadWhileAway != 0 {
		t.Fatalf("ResetTranscriptToLatestForSession 应同时重置主窗与独立窗：main=%+v pop=%+v", mainVP.Window, popVP.Window)
	}
}

func TestTranscriptWindowQuestionNavCrossWindowJump(t *testing.T) {
	sv := makeMultiRoundView("win-qnav", 25, false)
	a := &state.App{CurrentID: sv.Id, Views: map[string]*state.SessionView{sv.Id: sv}}
	vp := &sv.TranscriptViewport
	msgs := locales.In("")

	items, start, end, total, weights := sessionTranscriptItemsWindowedForApp(a, sv, vp, false, false, false)
	if start != 15 || end != 25 {
		t.Fatalf("预期默认窗 (15,25)，got (%d,%d)", start, end)
	}
	qs := collectNavQuestionsFor(msgs, items, sv.Messages)
	if len(qs) != 25 {
		t.Fatalf("问题导航应采集全部 25 个提问，got %d", len(qs))
	}
	for i := 0; i < 15; i++ {
		if qs[i].itemIdx != -1 || qs[i].roundIdx != i || qs[i].msgID != sv.Messages[i*2].Id {
			t.Fatalf("窗外第 %d 问元信息异常：%+v", i, qs[i])
		}
	}
	for i := 15; i < 25; i++ {
		if qs[i].itemIdx < 0 || qs[i].roundIdx != i || items[qs[i].itemIdx].Msg.Id != qs[i].msgID {
			t.Fatalf("窗内第 %d 问映射异常：%+v", i, qs[i])
		}
	}

	// 跨窗跳转到第 0 问：触发 Reveal 与 PendingJumpMsgID，下一帧构建并消费 pending 滚动。
	jumpToNavQuestion(vp, qs[0], total, weights, nil)
	if vp.PendingJumpMsgID != qs[0].msgID || !vp.Window.HasLater(total) {
		t.Fatalf("跨窗跳转应设置 PendingJumpMsgID=%d 并重定位窗口，got id=%d win=%+v", qs[0].msgID, vp.PendingJumpMsgID, vp.Window)
	}
	nextItems, ns, ne, _, _ := sessionTranscriptItemsWindowedForApp(a, sv, vp, false, false, false)
	if ns != 0 || ne != 10 {
		t.Fatalf("跨窗跳转后窗口应为 (0,10)，got (%d,%d)", ns, ne)
	}
	applyTranscriptWindowPendingScroll(vp, nextItems)
	if vp.PendingJumpMsgID != 0 {
		t.Fatal("applyTranscriptWindowPendingScroll 应消费并清零 PendingJumpMsgID")
	}
}

func TestTranscriptWindowTrimBehind(t *testing.T) {
	sv := makeMultiRoundView("win-trim", 25, false)
	a := &state.App{CurrentID: sv.Id, Views: map[string]*state.SessionView{sv.Id: sv}}
	vp := &sv.TranscriptViewport

	// 1. 停在底部展开更早（从未离底超一屏）：不得当场收回。
	vp.Window.Earlier(25)
	items, start, end, total, weights := sessionTranscriptItemsWindowedForApp(a, sv, vp, false, false, false)
	if start != 5 || end != 25 {
		t.Fatalf("展开后应为 (5,25)，got (%d,%d)", start, end)
	}
	syncTranscriptWindowTrim(vp, items, start, end, total, weights, 600, 0, false)
	if vp.Window.Size != 20 || vp.WindowLeftBottom {
		t.Fatalf("停在底部展开不应触发当场收回：win=%+v left=%v", vp.Window, vp.WindowLeftBottom)
	}

	// 2. 离底超过一屏 -> 记下 WindowLeftBottom=true。
	syncTranscriptWindowTrim(vp, items, start, end, total, weights, 600, 900, false)
	if !vp.WindowLeftBottom || vp.Window.Size != 20 {
		t.Fatalf("离底超一屏应标记 WindowLeftBottom=true 且暂不收回：win=%+v left=%v", vp.Window, vp.WindowLeftBottom)
	}

	// 3. 在真实虚拟列表挂载场景中：离底超一屏后展开，再滚回底部，自动收回视口上方多余旧轮并复位 WindowLeftBottom。
	sv2 := makeMultiRoundView("win-trim-ui", 25, false)
	a2 := &state.App{CurrentID: sv2.Id, Views: map[string]*state.SessionView{sv2.Id: sv2}}
	vp2 := &sv2.TranscriptViewport
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)
	cp := a2.EnsurePanes().Primary
	cp.SessionID = sv2.Id
	cp.StageW = 860
	tt := ui.NewTester(func() {
		theme.With(p, func() {
			BuildTranscriptFor(a2, nil, sv2, cp)
		})
	}, 860, 480)
	tt.Frame()
	// 停在底部展开 10 轮：因为从未离底超一屏，不应被当场收回。
	vp2.Window.Earlier(25)
	a2.Signals.Notify(kit.DomainChat)
	tt.Frame()
	tt.Frame()
	if vp2.Window.Size != 20 || vp2.WindowLeftBottom {
		t.Fatalf("停在底部展开更早后不应被当场收回：win=%+v left=%v", vp2.Window, vp2.WindowLeftBottom)
	}
	// 滚到顶部（离底远超一屏 480px）：应标记 WindowLeftBottom=true 且保持已展开 20 轮。
	vp2.ListEl.HoldPlace()
	vp2.ListEl.ScrollTo(0, s.Start)
	tt.Frame()
	tt.Frame()
	if !vp2.WindowLeftBottom || vp2.Window.Size != 20 {
		t.Fatalf("滚离底部超一屏应标记 WindowLeftBottom=true 且保留 20 轮：win=%+v left=%v", vp2.Window, vp2.WindowLeftBottom)
	}
	// 滚回底部并停稳：应自动收回视口上方多余旧轮并复位 WindowLeftBottom=false。
	vp2.ListEl.ScrollToEnd()
	for i := 0; i < 4; i++ {
		tt.Frame()
	}
	if vp2.Window.Size >= 20 {
		t.Fatalf("离底后滚回底部应自动收回视口上方多余旧轮（原 20 轮），got win=%+v left=%v", vp2.Window, vp2.WindowLeftBottom)
	}
	if vp2.WindowLeftBottom {
		t.Fatal("自动收回后应重置 WindowLeftBottom=false")
	}
	assertCleanReactive(t, tt)
}

func TestTranscriptWindowHeadlessUIInteractions(t *testing.T) {
	sv := makeMultiRoundView("win-ui-22", 22, false)
	a := &state.App{CurrentID: sv.Id, Views: map[string]*state.SessionView{sv.Id: sv}}
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)
	cp := a.EnsurePanes().Primary
	cp.SessionID = sv.Id
	cp.StageW = 860
	msgs := locales.In("")
	vp := &sv.TranscriptViewport

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			BuildTranscriptFor(a, nil, sv, cp)
		})
	}, 860, 560)
	tt.Frame()
	tt.Frame()

	// 初始处于末尾 10 轮（13..22），可见第 22 轮、不可见第 1 轮。
	if !tt.HasText("第 22 轮提问") {
		t.Fatalf("初始末尾窗口应展示第 22 轮，画面=%q", tt.Texts())
	}
	if tt.HasText("第 1 轮提问") {
		t.Fatalf("初始默认 10 轮窗口不应展示第 1 轮，画面=%q", tt.Texts())
	}

	// 滚到当前窗口顶部，应显示「显示更早的 10 轮（共 12 轮）」按钮。
	vp.ListEl.HoldPlace()
	vp.ListEl.ScrollTo(0, s.Start)
	tt.Frame()
	tt.Frame()
	earlierLabel := msgs.ChatShowEarlier(kit.DefaultTranscriptWindowTurns, 12)
	btnRect, ok := tt.Find(earlierLabel)
	if !ok {
		t.Fatalf("滚顶后应渲染 %q 按钮，画面=%q", earlierLabel, tt.Texts())
	}
	// 点击「显示更早」展开 10 轮，窗口从 (12,22) 变为 (2,22)，并锚定展开前的首条内容（第 13 轮）。
	tt.ClickAt(btnRect.Center())
	tt.Frame()
	tt.Frame()
	if st, ed := vp.Window.Bounds(22); st != 2 || ed != 22 {
		t.Fatalf("点击显示更早后窗口应变为 (2,22)，got (%d,%d)", st, ed)
	}
	if !tt.HasText("第 13 轮提问") {
		t.Fatalf("点击显示更早后视口应锚定在原顶部内容（第 13 轮），画面=%q", tt.Texts())
	}

	// 通过左侧问题导航真实悬停、上翻并跨窗点击第 1 问：窗口切至 (0,10)，展示第 1 轮并亮出「回到最新」按钮；滚至窗底出现「显示后面的 10 轮」。
	navRect, ok := tt.Find(msgs.ChatQuestionNavLabel())
	if !ok {
		t.Fatalf("找不到左侧问题导航，画面=%q", tt.Texts())
	}
	tt.MoveTo(navRect.Center())
	tt.Frame()
	for step := 0; step < 6; step++ {
		if _, found := tt.Find(msgs.ChatQuestionNavJump(1, "第 1 轮提问")); found {
			break
		}
		upRect, hasUp := tt.Find(msgs.ChatQuestionNavEarlier())
		if !hasUp {
			break
		}
		tt.ClickAt(upRect.Center())
		tt.Frame()
	}
	mark1, ok := tt.Find(msgs.ChatQuestionNavJump(1, "第 1 轮提问"))
	if !ok {
		t.Fatalf("左侧问题导航翻页后应暴露窗外第 1 问刻痕，画面=%q", tt.Texts())
	}
	tt.ClickAt(mark1.Center())
	tt.Frame()
	tt.Frame()
	if st, ed := vp.Window.Bounds(22); st != 0 || ed != 10 {
		t.Fatalf("点击第 1 问刻痕后窗口应跨窗切换为 (0,10)，got (%d,%d)", st, ed)
	}
	if !tt.HasText("第 1 轮提问") {
		t.Fatalf("跨窗跳到第 1 问后画面应展示第 1 轮提问，画面=%q", tt.Texts())
	}
	if _, ok := tt.Find(msgs.ChatScrollBottomLabel()); !ok {
		t.Fatalf("处于历史窗口（hasLater=true）时应始终显示「回到最新」按钮，画面=%q", tt.Texts())
	}

	// 滚到当前历史窗口底部，断言出现「显示后面的 10 轮」按钮并验证点击后翻 10 轮且留在原阅读位置。
	itemsNow, _, _, _, _ := sessionTranscriptItemsWindowedForApp(a, sv, vp, false, false, false)
	vp.ListEl.HoldPlace()
	vp.ListEl.ScrollTo(len(itemsNow)-1, s.End)
	tt.Frame()
	tt.Frame()
	laterLabel := msgs.ChatShowLater(kit.DefaultTranscriptWindowTurns)
	laterRect, ok := tt.Find(laterLabel)
	if !ok {
		t.Fatalf("历史窗口底部应渲染 %q 按钮，画面=%q", laterLabel, tt.Texts())
	}
	tt.ClickAt(laterRect.Center())
	tt.Frame()
	tt.Frame()
	if st, ed := vp.Window.Bounds(22); st != 0 || ed != 20 {
		t.Fatalf("点击显示后面后窗口应扩至 (0,20)，got (%d,%d)", st, ed)
	}
	if !vp.Window.HasLater(22) {
		t.Fatalf("后翻至 (0,20) 后仍应有 2 轮待展开，win=%+v", vp.Window)
	}

	// 点击「回到最新」按钮恢复末尾窗口并展示第 22 轮。
	backRect, ok := tt.Find(msgs.ChatScrollBottomLabel())
	if !ok {
		t.Fatalf("找不到「回到最新」按钮，画面=%q", tt.Texts())
	}
	tt.ClickAt(backRect.Center())
	tt.Frame()
	tt.Frame()
	if vp.Window.HasLater(22) {
		t.Fatalf("点击「回到最新」后应取消固定右边界，win=%+v", vp.Window)
	}
	if !tt.HasText("第 22 轮提问") {
		t.Fatalf("点击「回到最新」后应恢复展示第 22 轮，画面=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}

func TestTranscriptStreamingHotPathUsesStreamSignalsWithoutRebuildingHistory(t *testing.T) {
	histUser := &state.ChatMessage{Id: 1, Seq: 1, Mine: true, Text: "历史第一问", Done: true}
	histReply := &state.ChatMessage{Id: 2, Seq: 2, Mine: false, Text: "历史第一答内容稳定不变。", Done: true}
	liveUser := &state.ChatMessage{Id: 3, Seq: 3, Mine: true, Text: "当前流式提问", Done: true}
	liveReply := &state.ChatMessage{Id: 4, Seq: 4, Mine: false, Text: "正在流式输出：", Done: false}
	sv := &state.SessionView{
		Id:       "stream-hotpath",
		Messages: []*state.ChatMessage{histUser, histReply, liveUser, liveReply},
		Cancel:   func() {},
	}
	a := &state.App{CurrentID: sv.Id, Views: map[string]*state.SessionView{sv.Id: sv}}
	a.Prefs.ReduceMotion = "on"
	p := kit.PlumePalette(false, s.Hex("#3b82f6"), 0)
	p.Reduced = true
	cp := a.EnsurePanes().Primary
	cp.SessionID = sv.Id
	cp.StageW = 860

	tt := ui.NewTester(func() {
		theme.With(p, func() {
			BuildTranscriptFor(a, nil, sv, cp)
		})
	}, 860, 560)
	tt.Frame()
	tt.Frame()

	// 流式逐块追加文本：仅触发 liveReply.SyncStream(true)，完全不触碰 DomainChat！
	for _, chunk := range []string{"第一段增量，", "第二段增量，", "最终收尾完成。"} {
		liveReply.Text += chunk
		liveReply.SyncStream(true)
		tt.Frame()
	}
	liveReply.Done = true
	sv.Cancel = nil
	liveReply.SyncStream(true)
	tt.Advance(200 * time.Millisecond)

	if !tt.HasText("正在流式输出：第一段增量，第二段增量，最终收尾完成。") {
		t.Fatalf("流式回复应通过 EnsureStream 信号完整增量呈现，画面=%q", tt.Texts())
	}
	if !tt.HasText("历史第一答内容稳定不变。") {
		t.Fatalf("历史回复应保持可见，画面=%q", tt.Texts())
	}
	assertCleanReactive(t, tt)
}
