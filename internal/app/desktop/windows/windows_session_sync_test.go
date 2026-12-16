// windows_session_sync_test.go 回归验证独立会话窗异步展开命令时的 Expanding 置位时序，防止抢先回调导致发送永久锁死。
package windows

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func TestSubmitSessionWindowComposerExpandingOrderPreventsDeadlock(t *testing.T) {
	var sent []string
	var expandingAtCallStart bool

	a := &state.App{
		RT: &state.Runtime{Agent: &agent.Kernel{}},
		Views: map[string]*state.SessionView{
			"s1": {Id: "s1"},
		},
	}
	sw := &state.SessionPopoutWindow{
		SessionID: "s1",
	}
	sw.EnsurePane().Composer.Input = "/hello"

	h := &Host{
		SessionPopoutHost: SessionPopoutHost{},
		SessionTurnHost: SessionTurnHost{
			ModelForSession: func(string) (state.ComposerModel, bool) {
				return state.ComposerModel{Id: "m1"}, true
			},
			SendMessageToViewWithDelivery: func(_ *state.SessionView, _ bool, rawText string, _ []state.PendingAttachment, _ []state.DraftQuote, _ commands.Delivery, _ bool) bool {
				sent = append(sent, rawText)
				return true
			},
			ExpandComposerForSessionAsync: func(_ string, raw string, onDone func(string, commands.Delivery, string)) (string, commands.Delivery, string, bool) {
				expandingAtCallStart = sw.Expanding
				// 模拟异步回调在 ExpandComposerForSessionAsync 返回 async=true 前即完成（快速调度/重入场景）。
				onDone("expanded:"+raw, "", "")
				return "", "", "", true
			},
		},
	}

	SubmitSessionWindowComposer(a, h, sw, "/hello", false, nil)
	if !expandingAtCallStart {
		t.Fatalf("调用 ExpandComposerForSessionAsync 之前 sw.Expanding 必须已置为 true，以保证 happens-before 顺序")
	}
	if sw.Expanding {
		t.Fatalf("异步回调提前完成后 sw.Expanding 被错误覆写为 true，会导致独立会话窗永久锁死发送")
	}
	if len(sent) != 1 || sent[0] != "expanded:/hello" {
		t.Fatalf("首次展开后的发送内容不符：got=%v", sent)
	}

	// 验证二次发送未被锁死，且同步分支（async=false）返回后同样正确清零 sw.Expanding。
	sw.EnsurePane().Composer.Input = "plain follow-up"
	h.ExpandComposerForSessionAsync = func(_ string, raw string, _ func(string, commands.Delivery, string)) (string, commands.Delivery, string, bool) {
		if !sw.Expanding {
			t.Errorf("进入同步展开分支前 sw.Expanding 也应已置为 true")
		}
		return raw, "", "", false
	}
	SubmitSessionWindowComposer(a, h, sw, "plain follow-up", false, nil)
	if sw.Expanding {
		t.Fatalf("同步展开分支结束后 sw.Expanding 未清零")
	}
	if len(sent) != 2 || sent[1] != "plain follow-up" {
		t.Fatalf("二次发送失败，独立会话窗可能已被锁死：got=%v", sent)
	}
}

// TestExtraSessionVisibilityCheckMainThreadOwnership 验证分屏可见性钩子（主线程独占，零锁）注册、命中与注销行为。
func TestExtraSessionVisibilityCheckMainThreadOwnership(t *testing.T) {
	a := &state.App{
		CurrentID: "sess-primary",
		SessionWindows: map[string]*state.SessionPopoutWindow{
			"sess-popout": {SessionID: "sess-popout"},
		},
	}
	if !IsSessionVisible(a, "sess-primary") || !IsSessionVisible(a, "sess-popout") {
		t.Fatal("主窗当前会话与独立会话窗应默认可见")
	}
	if IsSessionVisible(a, "sess-secondary") || IsSessionHighlightedInSidebar(a, "sess-secondary") {
		t.Fatal("未注册分屏钩子时副屏会话不应被误判可见")
	}
	if !IsSessionVisibleWith(a, "sess-secondary", "sess-secondary") || !IsSessionHighlightedInSidebarWith(a, "sess-secondary", "sess-secondary") {
		t.Fatal("通过附加可见集合传入时应判定可见并高亮")
	}

	SetExtraSessionVisibilityCheck(a, func(sid string) bool { return sid == "sess-secondary" })
	t.Cleanup(func() { SetExtraSessionVisibilityCheck(a, nil) })
	if !IsSessionVisible(a, "sess-secondary") || !IsSessionHighlightedInSidebar(a, "sess-secondary") {
		t.Fatal("注册双屏可见性检查钩子后，副屏会话应同时判定可见且侧栏高亮")
	}

	SetExtraSessionVisibilityCheck(a, nil)
	if IsSessionVisible(a, "sess-secondary") {
		t.Fatal("传入 nil 解除注册后不应继续命中旧可见性钩子")
	}
}

func TestSubmitSessionWindowComposerCarriesAttachmentsAndQuotes(t *testing.T) {
	var gotText string
	var gotAtts []state.PendingAttachment
	var gotQuotes []state.DraftQuote

	a := &state.App{
		RT: &state.Runtime{Agent: &agent.Kernel{}},
		Views: map[string]*state.SessionView{
			"s-att": {Id: "s-att"},
		},
	}
	sw := &state.SessionPopoutWindow{SessionID: "s-att"}
	cp := sw.EnsurePane()
	cp.Composer.Attachments = []state.PendingAttachment{{Id: "att-1", Name: "shot.png", IsImage: true}}
	cp.Composer.Quotes = []state.DraftQuote{{Id: "q-1", Text: "参考内容", From: "assistant"}}

	h := &Host{
		SessionTurnHost: SessionTurnHost{
			ModelForSession: func(string) (state.ComposerModel, bool) {
				return state.ComposerModel{Id: "m1"}, true
			},
			SendMessageToViewWithDelivery: func(_ *state.SessionView, _ bool, rawText string, atts []state.PendingAttachment, qs []state.DraftQuote, _ commands.Delivery, _ bool) bool {
				gotText = rawText
				gotAtts = atts
				gotQuotes = qs
				return true
			},
		},
	}

	// 允许空文本但携带附件/引文直接发送，发送后清空独立窗格附件与引文。
	SubmitSessionWindowComposer(a, h, sw, "", false, nil)
	if gotText != "" || len(gotAtts) != 1 || gotAtts[0].Name != "shot.png" || len(gotQuotes) != 1 || gotQuotes[0].Id != "q-1" {
		t.Fatalf("独立窗发送应完整透传附件与引文：text=%q atts=%+v quotes=%+v", gotText, gotAtts, gotQuotes)
	}
	if len(cp.Composer.Attachments) != 0 || len(cp.Composer.Quotes) != 0 {
		t.Fatalf("独立窗发送后应清空待发附件与引文：atts=%d quotes=%d", len(cp.Composer.Attachments), len(cp.Composer.Quotes))
	}
}

func TestSubmitSessionWindowComposerAsyncAbortsOnAttachmentOrQuoteChange(t *testing.T) {
	var sent []string
	var pendingDone func(string, commands.Delivery, string)

	a := &state.App{
		RT:    &state.Runtime{Agent: &agent.Kernel{}},
		Views: map[string]*state.SessionView{"s-async": {Id: "s-async"}},
	}
	sw := &state.SessionPopoutWindow{SessionID: "s-async"}
	cp := sw.EnsurePane()
	cp.Composer.Input = "/cmd"
	cp.Composer.Attachments = []state.PendingAttachment{{Id: "a1", Name: "first.png", IsImage: true}}
	cp.Composer.Quotes = []state.DraftQuote{{Id: "q1", Text: "quote 1", From: "assistant"}}

	h := &Host{
		SessionTurnHost: SessionTurnHost{
			ModelForSession: func(string) (state.ComposerModel, bool) { return state.ComposerModel{Id: "m1"}, true },
			SendMessageToViewWithDelivery: func(_ *state.SessionView, _ bool, rawText string, _ []state.PendingAttachment, _ []state.DraftQuote, _ commands.Delivery, _ bool) bool {
				sent = append(sent, rawText)
				return true
			},
			ExpandComposerForSessionAsync: func(_ string, _ string, onDone func(string, commands.Delivery, string)) (string, commands.Delivery, string, bool) {
				pendingDone = onDone
				return "", "", "", true
			},
		},
	}

	// 仅修改附件（正文不变）：异步展开回调到达时不得清空新附件或发送旧内容。
	SubmitSessionWindowComposer(a, h, sw, "/cmd", false, nil)
	cp.Composer.Attachments = []state.PendingAttachment{{Id: "a2", Name: "second.png", IsImage: true}}
	pendingDone("expanded", "", "")
	if sw.Expanding || len(sent) != 0 || len(cp.Composer.Attachments) != 1 || cp.Composer.Attachments[0].Id != "a2" {
		t.Fatalf("独立窗异步展开期间附件被改后应中止发送并保留新附件：expanding=%v sent=%v atts=%+v", sw.Expanding, sent, cp.Composer.Attachments)
	}

	// 仅修改引用（正文不变）：同样应中止发送并保留新引用。
	SubmitSessionWindowComposer(a, h, sw, "/cmd", false, nil)
	cp.Composer.Quotes = []state.DraftQuote{{Id: "q2", Text: "quote 2", From: "user"}}
	pendingDone("expanded", "", "")
	if sw.Expanding || len(sent) != 0 || len(cp.Composer.Quotes) != 1 || cp.Composer.Quotes[0].Id != "q2" {
		t.Fatalf("独立窗异步展开期间引用被改后应中止发送并保留新引用：expanding=%v sent=%v quotes=%+v", sw.Expanding, sent, cp.Composer.Quotes)
	}

	SubmitSessionWindowComposer(a, h, sw, "/cmd", false, nil)
	h.ModelForSession = func(string) (state.ComposerModel, bool) { return state.ComposerModel{}, false }
	pendingDone("expanded", "", "")
	if sw.Expanding || len(sent) != 0 || cp.Composer.Input != "/cmd" || len(cp.Composer.Attachments) != 1 || len(cp.Composer.Quotes) != 1 {
		t.Fatal("独立窗异步展开期间模型失效，应保留原始命令、附件和引用")
	}

	// 发送端拒启（如文件撤销锁定中）：独立窗必须保留原始命令、附件与引用不清空。
	h.ModelForSession = func(string) (state.ComposerModel, bool) { return state.ComposerModel{Id: "m1"}, true }
	h.SendMessageToViewWithDelivery = func(_ *state.SessionView, _ bool, _ string, _ []state.PendingAttachment, _ []state.DraftQuote, _ commands.Delivery, _ bool) bool {
		return false
	}
	SubmitSessionWindowComposer(a, h, sw, "/cmd", false, nil)
	pendingDone("expanded", "", "")
	if sw.Expanding || cp.Composer.Input != "/cmd" || len(cp.Composer.Attachments) != 1 || len(cp.Composer.Quotes) != 1 {
		t.Fatalf("独立窗异步展开后被拒启必须保留原草稿：expanding=%v input=%q atts=%d quotes=%d",
			sw.Expanding, cp.Composer.Input, len(cp.Composer.Attachments), len(cp.Composer.Quotes))
	}
}

func TestClearSessionWindowInputClearsMediaAndPushSyncsSameLengthReplacement(t *testing.T) {
	a := &state.App{
		CurrentID:      "s-shared",
		RT:             &state.Runtime{Agent: &agent.Kernel{}},
		Views:          map[string]*state.SessionView{"s-shared": {Id: "s-shared"}},
		SessionWindows: map[string]*state.SessionPopoutWindow{},
	}
	a.Composer.Input = "hello"
	a.Composer.Attachments = []state.PendingAttachment{{Id: "att-old", Name: "old.png", IsImage: true}}
	a.Composer.Quotes = []state.DraftQuote{{Id: "q-old", Text: "old quote", From: "assistant"}}
	a.SavePaneDraft(a.ActivePane())

	sw := &state.SessionPopoutWindow{SessionID: "s-shared"}
	cp := sw.EnsurePane()
	cp.Composer.Input = "hello"
	cp.Composer.Attachments = []state.PendingAttachment{{Id: "att-old", Name: "old.png", IsImage: true}}
	cp.Composer.Quotes = []state.DraftQuote{{Id: "q-old", Text: "old quote", From: "assistant"}}
	a.SessionWindows["s-shared"] = sw

	// 1. 独立窗发送后清空输入：即使主窗正展示同一会话，也不得将主窗旧附件/引用回写到草稿，并应同步清空主窗媒体。
	h := &Host{
		SessionTurnHost: SessionTurnHost{
			ModelForSession: func(string) (state.ComposerModel, bool) { return state.ComposerModel{Id: "m1"}, true },
			ExpandComposerForSessionAsync: func(_ string, raw string, _ func(string, commands.Delivery, string)) (string, commands.Delivery, string, bool) {
				return raw, "", "", false
			},
			SendMessageToViewWithDelivery: func(*state.SessionView, bool, string, []state.PendingAttachment, []state.DraftQuote, commands.Delivery, bool) bool {
				return true
			},
		},
	}
	SubmitSessionWindowComposer(a, h, sw, "hello", false, nil)
	if a.SavedDraftCount() != 0 {
		t.Fatalf("独立窗发送清空后草稿不得保留已发送附件或引文：got=%+v", a.SavedSessionDraft("s-shared"))
	}
	if len(a.Composer.Attachments) != 0 || len(a.Composer.Quotes) != 0 {
		t.Fatalf("主窗正显示同一会话时，独立窗发送后必须同步清空主窗已发附件与引文：atts=%+v quotes=%+v", a.Composer.Attachments, a.Composer.Quotes)
	}

	// 2. 反向同步：主窗同数量替换附件与引用（len 均为 1）且正文不变时，必须准确同步到独立窗。
	a.Composer.Input = "same text"
	a.Composer.Attachments = []state.PendingAttachment{{Id: "att-1", Name: "a.png", IsImage: true}}
	a.Composer.Quotes = []state.DraftQuote{{Id: "q-1", Text: "quote A", From: "user"}}
	cp.Composer.Input = "same text"
	cp.Composer.Attachments = []state.PendingAttachment{{Id: "att-1", Name: "a.png", IsImage: true}}
	cp.Composer.Quotes = []state.DraftQuote{{Id: "q-1", Text: "quote A", From: "user"}}

	a.Composer.Attachments = []state.PendingAttachment{{Id: "att-2", Name: "b.png", IsImage: true}}
	a.Composer.Quotes = []state.DraftQuote{{Id: "q-2", Text: "quote B", From: "assistant"}}
	PushDraftToSessionWindow(a, "s-shared", "same text")
	if len(cp.Composer.Attachments) != 1 || cp.Composer.Attachments[0].Id != "att-2" {
		t.Fatalf("同数量替换附件后独立窗未同步更新：got=%+v", cp.Composer.Attachments)
	}
	if len(cp.Composer.Quotes) != 1 || cp.Composer.Quotes[0].Id != "q-2" {
		t.Fatalf("同数量替换引用后独立窗未同步更新：got=%+v", cp.Composer.Quotes)
	}
}

func TestClearSessionWindowInputNotifiesComposerAndClearsStalePendingDraft(t *testing.T) {
	a := &state.App{
		CurrentID:      "other-main-session",
		RT:             &state.Runtime{Agent: &agent.Kernel{}},
		Views:          map[string]*state.SessionView{"s-pop-only": {Id: "s-pop-only"}},
		SessionWindows: map[string]*state.SessionPopoutWindow{},
	}
	sw := &state.SessionPopoutWindow{SessionID: "s-pop-only"}
	cp := sw.EnsurePane()
	cp.Composer.Input = "/review main.go"
	a.SessionWindows["s-pop-only"] = sw

	var pendingDone func(string, commands.Delivery, string)
	h := &Host{
		SessionTurnHost: SessionTurnHost{
			ModelForSession: func(string) (state.ComposerModel, bool) { return state.ComposerModel{Id: "m1"}, true },
			ExpandComposerForSessionAsync: func(_ string, _ string, onDone func(string, commands.Delivery, string)) (string, commands.Delivery, string, bool) {
				pendingDone = onDone
				return "", "", "", true
			},
			SendMessageToViewWithDelivery: func(*state.SessionView, bool, string, []state.PendingAttachment, []state.DraftQuote, commands.Delivery, bool) bool {
				return true
			},
		},
	}

	// 1. 主窗未打开同会话（main == nil）时，异步发送成功后清空输入必须立即通知 DomainComposer/DomainOverlays，
	// 防止 PendingDraftSet=true 悬空残留并在下次展开刷新时冲掉新输入。
	beforeComposer := a.Signals.Signal(kit.DomainComposer).Peek()
	beforeOverlays := a.Signals.Signal(kit.DomainOverlays).Peek()
	SubmitSessionWindowComposer(a, h, sw, "/review main.go", false, nil)
	pendingDone("expanded", "", "")
	if got := a.Signals.Signal(kit.DomainComposer).Peek(); got <= beforeComposer {
		t.Fatalf("主窗未打开同会话时，独立窗清空输入必须递增 DomainComposer 信号：before=%d after=%d", beforeComposer, got)
	}
	if got := a.Signals.Signal(kit.DomainOverlays).Peek(); got <= beforeOverlays {
		t.Fatalf("独立窗清空输入必须递增 DomainOverlays 信号：before=%d after=%d", beforeOverlays, got)
	}

	// 2. 同步清空传入 setText 时须同时清除遗留的 PendingDraft 标记，避免信号回流把旧文本重新写回。
	cp.Composer.Input = "sync text"
	cp.Composer.PendingDraft = "stale-from-main"
	cp.Composer.PendingDraftSet = true
	cp.Composer.PendingDraftFromMain = true
	h.ExpandComposerForSessionAsync = func(_ string, raw string, _ func(string, commands.Delivery, string)) (string, commands.Delivery, string, bool) {
		return raw, "", "", false
	}
	clearedBySetText := false
	SubmitSessionWindowComposer(a, h, sw, "sync text", false, func(s string) {
		clearedBySetText = s == ""
	})
	if !clearedBySetText || cp.Composer.PendingDraftSet || cp.Composer.PendingDraft != "" || cp.Composer.PendingDraftFromMain {
		t.Fatalf("同步 setText 清空后不得残留 PendingDraft 标记：setText=%v pendingSet=%v pending=%q fromMain=%v",
			clearedBySetText, cp.Composer.PendingDraftSet, cp.Composer.PendingDraft, cp.Composer.PendingDraftFromMain)
	}
}

func TestSessionWindowDraftSyncAndSubmitQuoteComparisonContracts(t *testing.T) {
	q1 := state.DraftQuote{Id: "q-1", Text: "quote A", From: "user"}
	q2 := state.DraftQuote{Id: "q-2", Text: "quote B", From: "assistant"}

	a := &state.App{
		CurrentID:      "s-sync",
		RT:             &state.Runtime{Agent: &agent.Kernel{}},
		Views:          map[string]*state.SessionView{"s-sync": {Id: "s-sync"}},
		SessionWindows: map[string]*state.SessionPopoutWindow{},
	}
	sw := &state.SessionPopoutWindow{SessionID: "s-sync"}
	cp := sw.EnsurePane()
	a.SessionWindows["s-sync"] = sw

	// 1. nil vs 空切片：PushDraftToSessionWindow 应判定相等，不误触发媒体刷新。
	a.Composer.Input = "same"
	a.Composer.Quotes = nil
	cp.Composer.Input = "same"
	cp.Composer.Quotes = []state.DraftQuote{}
	cp.Composer.QuoteChips.Version = 3
	PushDraftToSessionWindow(a, "s-sync", "same")
	if cp.Composer.QuoteChips.Version != 3 {
		t.Fatalf("nil 与空 Quotes 切片应等价且不触发刷新，实际 Version=%d", cp.Composer.QuoteChips.Version)
	}

	// 2. 多元素顺序互换与仅 From 变更：必须触发主窗 -> 独立窗同步。
	a.Composer.Quotes = []state.DraftQuote{q1, q2}
	cp.Composer.Quotes = []state.DraftQuote{q2, q1}
	PushDraftToSessionWindow(a, "s-sync", "same")
	if !state.DraftQuotesEqual(cp.Composer.Quotes, []state.DraftQuote{q1, q2}) {
		t.Fatalf("Quotes 顺序互换后独立窗未同步更新：got=%+v", cp.Composer.Quotes)
	}
	if cp.Composer.QuoteChips.Version != 4 {
		t.Fatalf("Quotes 顺序变更应递增 QuoteChips.Version，实际=%d", cp.Composer.QuoteChips.Version)
	}

	a.Composer.Quotes = []state.DraftQuote{q1, {Id: q2.Id, Text: q2.Text, From: "user"}}
	PushDraftToSessionWindow(a, "s-sync", "same")
	if cp.Composer.Quotes[1].From != "user" || cp.Composer.QuoteChips.Version != 5 {
		t.Fatalf("仅 From 变更时未同步到独立窗：quotes=%+v ver=%d", cp.Composer.Quotes, cp.Composer.QuoteChips.Version)
	}

	// 3. 仅瞬态 PendingInsert 变化（Id/Text/From 完全相同）：不误触发多余同步。
	a.Composer.Quotes[0].PendingInsert = true
	cp.Composer.Quotes[0].PendingInsert = false
	PushDraftToSessionWindow(a, "s-sync", "same")
	if cp.Composer.QuoteChips.Version != 5 {
		t.Fatalf("仅瞬态 PendingInsert 不同不应触发重复同步，实际 Version=%d", cp.Composer.QuoteChips.Version)
	}

	// 4. 反向同步（独立窗 -> 主窗）：仅 Text 变更时必须准确回写主窗。
	cp.Composer.Quotes = []state.DraftQuote{{Id: q1.Id, Text: "edited in popout", From: q1.From}, cp.Composer.Quotes[1]}
	v := newView(a, nil)
	v.syncSessionWindowDraft(sw)
	if len(a.Composer.Quotes) != 2 || a.Composer.Quotes[0].Text != "edited in popout" {
		t.Fatalf("独立窗仅修改引用正文后未同步回主窗：got=%+v", a.Composer.Quotes)
	}

	// 5. 异步展开保护（覆盖 windows_session_submit.go 调用点）：顺序变化中止发送；语义等价正常发送。
	var sent []string
	var pendingDone func(string, commands.Delivery, string)
	h := &Host{
		SessionTurnHost: SessionTurnHost{
			ModelForSession: func(string) (state.ComposerModel, bool) { return state.ComposerModel{Id: "m1"}, true },
			SendMessageToViewWithDelivery: func(_ *state.SessionView, _ bool, rawText string, _ []state.PendingAttachment, _ []state.DraftQuote, _ commands.Delivery, _ bool) bool {
				sent = append(sent, rawText)
				return true
			},
			ExpandComposerForSessionAsync: func(_ string, _ string, onDone func(string, commands.Delivery, string)) (string, commands.Delivery, string, bool) {
				pendingDone = onDone
				return "", "", "", true
			},
		},
	}

	cp.Composer.Input = "/cmd"
	cp.Composer.Quotes = []state.DraftQuote{q1, q2}
	SubmitSessionWindowComposer(a, h, sw, "/cmd", false, nil)
	cp.Composer.Quotes = []state.DraftQuote{q2, q1}
	pendingDone("expanded-reordered", "", "")
	if len(sent) != 0 || cp.Composer.Quotes[0].Id != q2.Id {
		t.Fatalf("异步展开期间引用顺序变化应中止发送并保留新顺序：sent=%v quotes=%+v", sent, cp.Composer.Quotes)
	}

	SubmitSessionWindowComposer(a, h, sw, "/cmd", false, nil)
	cp.Composer.Quotes[0].PendingInsert = true
	pendingDone("expanded-same-quotes", "", "")
	if len(sent) != 1 || sent[0] != "expanded-same-quotes" {
		t.Fatalf("异步展开期间引用语义未变应正常完成发送：sent=%v", sent)
	}
}

type stubSessionToolbarSlot struct {
	clickedSID string
}

func (p *stubSessionToolbarSlot) buildSessionToolbar(sessionID string) bool {
	btn := ui.ButtonBase().Key("stub-toolbar-"+sessionID).Style(
		s.Width(26), s.Height(26), s.Align(s.Center), s.Justify(s.Center),
	).Label("插件工具按钮")
	btn.Children(func() {
		ui.Icon(icons.Sparkles).Style(s.Width(13), s.Height(13), s.TextColor(theme.Color(func(cur theme.Palette) s.Color { return cur.Ink })))
	})
	btn.OnClick(func() { p.clickedSID = sessionID })
	return true
}

func TestSessionWindowHeaderRendersPluginToolbarSlotAndModeAppearance(t *testing.T) {
	plug := &stubSessionToolbarSlot{}

	lightContrast, darkContrast := 0.30, 0.85
	darkTarget := false
	a := &state.App{
		Sessions: []session.Summary{
			{ID: "s-pop", Title: "独立窗会话", MessageCount: 1},
		},
		Prefs: state.Preferences{
			LightAccentColor: "#1F9D6B",
			DarkAccentColor:  "#3ECF8E",
			LightUIFont:      "SF Pro Text",
			DarkUIFont:       "JetBrains Sans",
			LightContrast:    &lightContrast,
			DarkContrast:     &darkContrast,
			ReduceMotion:     "on",
		},
	}
	h := &Host{
		WindowChromeHost: WindowChromeHost{
			ResolvedDarkTarget:  func() bool { return darkTarget },
			EffectiveDarkTarget: func() bool { return darkTarget },
			ActiveSkinOverride:  func() *theme.SkinOverride { return nil },
		},
		SessionPopoutHost: SessionPopoutHost{
			SessionTitleByID: func(string) string { return "独立窗会话" },
		},
		PluginSlotsHost: PluginSlotsHost{
			BuildSessionToolbar: plug.buildSessionToolbar,
		},
	}

	sw := &state.SessionPopoutWindow{SessionID: "s-pop"}
	a.SessionWindows = map[string]*state.SessionPopoutWindow{"s-pop": sw}
	v := newView(a, h)
	lightPal, lightFont := v.resolvedWindowPaletteAndFont()

	tester := ui.NewTester(func() {
		BuildSessionWindowView(a, h, sw)
	}, 780, 640)
	tester.SetLocale("zh-Hans")
	tester.Frame()
	assertReactiveClean(t, tester)

	// 1. 独立会话窗口标题栏渲染插件会话工具栏扩展按钮与环境卡片开关。
	if _, ok := tester.Find("插件工具按钮"); !ok {
		t.Fatalf("独立会话窗口标题栏应渲染插件会话工具栏按钮，all=%+v", tester.AccessAll())
	}
	if err := tester.Click("插件工具按钮"); err != nil {
		t.Fatalf("点击插件工具栏按钮失败: %v", err)
	}
	if plug.clickedSID != "s-pop" {
		t.Fatalf("插件会话工具栏按钮应收到当前窗口会话 ID s-pop，实际=%q", plug.clickedSID)
	}
	if _, ok := tester.Find(locales.In("zh-Hans").EnvToggleLabel()); !ok {
		t.Fatalf("独立会话窗口标题栏应保留环境卡片开关，all=%+v", tester.AccessAll())
	}

	// 2. 切换深色模式验证浅/深独立外观访问器（强调色、UI 字体、对比度）均独立生效。
	darkTarget = true
	a.Signals.Notify(kit.DomainTheme)
	tester.Frame()
	assertReactiveClean(t, tester)
	darkPal, darkFont := v.resolvedWindowPaletteAndFont()
	if lightFont != "SF Pro Text" || darkFont != "JetBrains Sans" {
		t.Fatalf("独立会话窗应分别消费浅/深独立 UI 字体栈：light=%q dark=%q", lightFont, darkFont)
	}
	if lightPal.Accent != s.Hex("#1F9D6B") || darkPal.Accent != s.Hex("#3ECF8E") {
		t.Fatalf("独立会话窗应分别消费浅/深独立强调色：light=%v dark=%v", lightPal.Accent, darkPal.Accent)
	}
}
