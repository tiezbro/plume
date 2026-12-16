// composer_async_regression_test.go 回归验证主窗异步命令展开精准解锁发起端 Expanding（含单屏→分屏→单屏与双分屏并发）以及附件/引用变更保护。
package composer

import (
	"testing"

	"plume/internal/app/state"
	"plume/internal/core/commands"
	"plume/internal/core/session"
)

func TestAsyncExpansionKeepsInputWhenBoundEngineDisappears(t *testing.T) {
	a := &state.App{
		CurrentID: "s1",
		Sessions:  []session.Summary{{ID: "s1", Model: "removed/model", HarnessID: "removed"}},
		Models:    []state.ComposerModel{{Id: "native/other"}},
		Views:     map[string]*state.SessionView{"s1": {Id: "s1"}},
	}
	a.Composer.Input = "/cmd"
	a.Composer.Ac.Expanding = true
	h := &Host{TurnQueueHost: TurnQueueHost{
		SendMessageToViewWithDelivery: func(*state.SessionView, bool, string, []state.PendingAttachment, []state.DraftQuote, commands.Delivery, bool) bool {
			t.Error("展开结束时引擎已卸载，仍发出了消息")
			return true
		},
	}}
	FinishAsyncComposerSend(a, h, &a.Composer.Ac, "k", "s1", a.Views["s1"], "/cmd", nil, nil, false, ComposerExpandResult{Text: "expanded"})
	if a.Composer.Ac.Expanding || a.Composer.Input != "/cmd" {
		t.Fatal("展开完成应解除忙碌并保留原始命令")
	}
}

func TestFinishAsyncComposerSendSingleToSplitToSingleUnlocksOriginAc(t *testing.T) {
	a := &state.App{
		CurrentID: "s1",
		Views: map[string]*state.SessionView{
			"s1": {Id: "s1"},
			"s2": {Id: "s2"},
		},
	}
	a.EnsurePanes()

	// 1. 单屏模式发起异步展开：记录原发起端 originAc (&a.Composer.Ac)。
	originAc := &a.Composer.Ac
	originAc.Expanding = true
	a.Composer.Input = "/review"

	// 2. 展开期间切入双会话分屏，副屏 s2 获得焦点并同时发起另一轮异步展开。
	sec, ok := a.Composer.Panes.OpenSecondary("s2")
	if !ok || sec == nil {
		t.Fatal("应成功打开副分屏 s2")
	}
	a.CurrentID = "s2"
	sec.Composer.Ac.Expanding = true

	var sent []string
	h := &Host{
		TurnQueueHost: TurnQueueHost{
			SendMessageToViewWithDelivery: func(_ *state.SessionView, _ bool, rawText string, _ []state.PendingAttachment, _ []state.DraftQuote, _ commands.Delivery, _ bool) bool {
				sent = append(sent, rawText)
				return true
			},
		},
	}

	// 3. 单屏发起的异步展开完成：必须精准清零 originAc.Expanding，且绝不能误清副屏 s2 正在进行的 Expanding。
	FinishAsyncComposerSend(a, h, originAc, "k", "s1", a.Views["s1"], "/review", nil, nil, false, ComposerExpandResult{Text: "expanded"})
	if originAc.Expanding {
		t.Fatal("单屏发起→切分屏后，originAc.Expanding 必须被精准清零，否则切回单屏将永久卡死")
	}
	if !sec.Composer.Ac.Expanding {
		t.Fatal("主屏展开完成绝不得误清当前焦点副屏 s2 的 Expanding 忙碌态")
	}
	if len(sent) != 0 {
		t.Fatalf("焦点已切到 s2，旧会话 s1 的展开结果不应发送：got=%v", sent)
	}

	// 4. 切回单屏后检查主输入框已恢复可发送状态。
	a.Composer.Panes.ClosePane(sec.ID)
	a.CurrentID = "s1"
	if a.Composer.Ac.Expanding {
		t.Fatal("切回单屏后输入框不应残留 Expanding=true")
	}
}

func TestFinishAsyncComposerSendAbortsWhenAttachmentsOrQuotesChanged(t *testing.T) {
	newApp := func() (*state.App, *Host, *[]string) {
		var sent []string
		a := &state.App{
			CurrentID: "s1",
			Models:    []state.ComposerModel{{Id: "native/current"}},
			Views:     map[string]*state.SessionView{"s1": {Id: "s1"}},
		}
		a.EnsurePanes()
		a.Composer.Input = "/cmd"
		a.Composer.Attachments = []state.PendingAttachment{{Id: "a1", Name: "one.png", IsImage: true}}
		a.Composer.Quotes = []state.DraftQuote{{Id: "q1", Text: "quote 1", From: "assistant"}}
		h := &Host{
			TurnQueueHost: TurnQueueHost{
				SendMessageToViewWithDelivery: func(_ *state.SessionView, _ bool, rawText string, _ []state.PendingAttachment, _ []state.DraftQuote, _ commands.Delivery, _ bool) bool {
					sent = append(sent, rawText)
					return true
				},
			},
		}
		return a, h, &sent
	}

	initAtts := []state.PendingAttachment{{Id: "a1", Name: "one.png", IsImage: true}}
	initQuotes := []state.DraftQuote{{Id: "q1", Text: "quote 1", From: "assistant"}}

	// 1. 仅修改附件（正文未变）-> 不得清空新附件，不得发送旧快照。
	a1, h1, sent1 := newApp()
	a1.Composer.Ac.Expanding = true
	a1.Composer.Attachments = []state.PendingAttachment{{Id: "a2", Name: "two.png", IsImage: true}}
	FinishAsyncComposerSend(a1, h1, &a1.Composer.Ac, "k", "s1", a1.Views["s1"], "/cmd", initAtts, initQuotes, false, ComposerExpandResult{Text: "exp"})
	if a1.Composer.Ac.Expanding || len(*sent1) != 0 || len(a1.Composer.Attachments) != 1 || a1.Composer.Attachments[0].Id != "a2" {
		t.Fatalf("附件变更后应中止自动发送并保留新附件：expanding=%v sent=%v atts=%+v", a1.Composer.Ac.Expanding, *sent1, a1.Composer.Attachments)
	}

	// 2. 仅修改引用（正文未变）-> 不得清空新引用，不得发送旧快照。
	a2, h2, sent2 := newApp()
	a2.Composer.Ac.Expanding = true
	a2.Composer.Quotes = []state.DraftQuote{{Id: "q2", Text: "quote 2", From: "user"}}
	FinishAsyncComposerSend(a2, h2, &a2.Composer.Ac, "k", "s1", a2.Views["s1"], "/cmd", initAtts, initQuotes, false, ComposerExpandResult{Text: "exp"})
	if a2.Composer.Ac.Expanding || len(*sent2) != 0 || len(a2.Composer.Quotes) != 1 || a2.Composer.Quotes[0].Id != "q2" {
		t.Fatalf("引用变更后应中止自动发送并保留新引用：expanding=%v sent=%v quotes=%+v", a2.Composer.Ac.Expanding, *sent2, a2.Composer.Quotes)
	}

	// 3. 正文、附件与引用均未变化但发送端拒绝启动 -> 保留原始未展开草稿、附件与引用不清空。
	aRej, _, _ := newApp()
	aRej.Composer.Ac.Expanding = true
	hRej := &Host{
		TurnQueueHost: TurnQueueHost{
			SendMessageToViewWithDelivery: func(_ *state.SessionView, _ bool, _ string, _ []state.PendingAttachment, _ []state.DraftQuote, _ commands.Delivery, _ bool) bool {
				return false
			},
		},
	}
	FinishAsyncComposerSend(aRej, hRej, &aRej.Composer.Ac, "k", "s1", aRej.Views["s1"], "/cmd", initAtts, initQuotes, false, ComposerExpandResult{Text: "exp"})
	if aRej.Composer.Ac.Expanding || aRej.Composer.Input != "/cmd" || len(aRej.Composer.Attachments) != 1 || len(aRej.Composer.Quotes) != 1 {
		t.Fatalf("异步展开后被拒启必须保留未展开原稿与附件引用：expanding=%v input=%q atts=%d quotes=%d",
			aRej.Composer.Ac.Expanding, aRej.Composer.Input, len(aRej.Composer.Attachments), len(aRej.Composer.Quotes))
	}

	// 4. 正文、附件与引用均未变化 -> 正常清空草稿并发送。
	a3, h3, sent3 := newApp()
	a3.Composer.Ac.Expanding = true
	FinishAsyncComposerSend(a3, h3, &a3.Composer.Ac, "k", "s1", a3.Views["s1"], "/cmd", initAtts, initQuotes, false, ComposerExpandResult{Text: "exp"})
	if a3.Composer.Ac.Expanding || len(*sent3) != 1 || (*sent3)[0] != "exp" || a3.Composer.Input != "" || len(a3.Composer.Attachments) != 0 || len(a3.Composer.Quotes) != 0 {
		t.Fatalf("完整草稿一致时应清空草稿并发送：expanding=%v sent=%v input=%q atts=%d quotes=%d", a3.Composer.Ac.Expanding, *sent3, a3.Composer.Input, len(a3.Composer.Attachments), len(a3.Composer.Quotes))
	}
}
