// timestamps_thinking_queue_regression_test.go 覆盖批次 C 修复的零值时间、英文复数词条、思考档位一致、队列保护与模型重发下标重查。
package shell

import (
	"testing"
	"time"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	chattranscript "plume/internal/app/chat/transcript"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func TestZeroTimestampsSuppressedInTranscriptAndSidebar(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.Local)
	if got := chattranscript.FormatConversationTimeFor(locales.In("zh-Hans"), time.Time{}, now); got != "" {
		t.Fatalf("零值时间不应格式化为 1年1月1日，实际 %q", got)
	}
	items := chattranscript.BuildTranscriptItems([]*state.ChatMessage{
		{Id: 1, Mine: true, Text: "无时间戳提问"},
		{Id: 2, Mine: false, Done: true, Text: "无时间戳回复"},
	}, false, false)
	if len(items) == 0 || items[0].ShowTimeSep {
		t.Fatalf("零值时间戳消息不应显示时间分割线：items=%+v", items)
	}

	h := newHarness(t)
	h.app.Sessions = []session.Summary{{ID: "s-zero", Title: "无时间戳会话", UpdatedAt: 0}}
	h.tester.Frame()
}

func TestEnglishSessionCardTurnsStepsIncludesTurnUnit(t *testing.T) {
	en := locales.In("en")
	if got := en.SessionCardTurnsSteps(1, 2); got != "1 turn · 2 steps" {
		t.Fatalf("英文单数轮次格式错误：got=%q", got)
	}
	if got := en.SessionCardTurnsSteps(3, 1); got != "3 turns · 1 step" {
		t.Fatalf("英文复数轮次格式错误：got=%q", got)
	}
}

func TestThinkingOptionIndexMatchesResolveThinkingOption(t *testing.T) {
	options := []kit.ThinkingOption{
		{Value: llm.ThinkingLow},
		{Value: llm.ThinkingHigh},
	}
	idx := kit.ThinkingOptionIndex(llm.ThinkingMax, options)
	if options[idx].Value != llm.ThinkingHigh {
		t.Fatalf("ThinkingMax 在 [low, high] 上应回落到 high，实际 %q", options[idx].Value)
	}
}

func TestSendQueueItemNowGuardsMissingModelAndDoubleClick(t *testing.T) {
	h := newHarness(t)
	h.app.Models = nil
	view := &state.SessionView{
		Id: "s-q",
		Queue: []session.QueueItem{
			{ID: "q1", Text: "第一条"},
			{ID: "q2", Text: "第二条"},
		},
	}
	h.app.turns.SendQueueItemNow(view, "q1")
	if len(view.Queue) != 2 {
		t.Fatalf("无可用模型时 sendQueueItemNow 不应删除队列项，剩余 %d 条", len(view.Queue))
	}

	// 已有 pendingSendNow 时再次点击不应覆盖第一条。
	h.app.Models = []state.ComposerModel{{Id: "p/m1", ProviderID: "p", ModelID: "m1"}}
	view.PendingSendNow = &session.QueueItem{ID: "q0", Text: "正在切发的上一条"}
	h.app.turns.SendQueueItemNow(view, "q1")
	if view.PendingSendNow.ID != "q0" || len(view.Queue) != 2 {
		t.Fatalf("重复点击 sendQueueItemNow 不应覆盖已有 pendingSendNow：pending=%+v queue=%d", view.PendingSendNow, len(view.Queue))
	}
}

func TestConfirmModelSwitchReResolvesByModelID(t *testing.T) {
	h := newHarness(t)
	h.app.Models = []state.ComposerModel{
		{Id: "p/m-new-0", ProviderID: "p", ModelID: "m-new-0"},
		{Id: "p/m-target", ProviderID: "p", ModelID: "m-target"},
	}
	h.app.ModelIdx = 0
	// 弹窗开启时旧下标为 0，随后列表变化使 p/m-target 移动到下标 1。
	h.app.MainWindow().Confirms.ModelSwitch = &state.ModelSwitchConfirmState{
		SessionID: "",
		ModelIdx:  0,
		ModelID:   "p/m-target",
	}
	chatmodelmenu.ConfirmModelSwitchAndResend(&h.app.App, &h.app.chat.modelmenu)
	if h.app.ModelIdx != 1 {
		t.Fatalf("confirmModelSwitchAndResend 应按 modelID 重新解析下标为 1，实际 %d", h.app.ModelIdx)
	}
}
