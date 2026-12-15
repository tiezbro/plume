// resume_notice_013_q4_test.go 先红后绿回归验证需求 #013 Q4 展示层修复：
//  1. 异常停滞（StopReasonStalled）以统一 feedback.NoticeBar 呈现明确说明 + 清晰文字动作按钮（「继续」「重试」），零孤立「·」；
//  2. 存在活跃后台子智能体（hasBgWork=true）时双重抑制 StopReasonStalled 误报，零残余告警与标点；
//  3. 用户主动停止（StopReasonAborted）呈现中性提示条与明确动作按钮，浅/深双主题响应式干净。
package transcript

import (
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestResumeNotice013Q4NoticeBarActionsAndBgWorkSuppression(t *testing.T) {
	for _, dark := range []bool{false, true} {
		p := kit.PlumePalette(dark, s.Hex("#3b82f6"), 0.5)
		stalledMsg := &state.ChatMessage{Id: 10, Seq: 1, Mine: false, Done: true, Text: "已整理初步结果。"}
		sv := &state.SessionView{
			Id:       "s-q4",
			LastStop: &session.TurnStop{Reason: session.StopReasonStalled, Error: "智能体在重复操作中停滞，已主动停止"},
			Messages: []*state.ChatMessage{
				{Id: 9, Seq: 0, Mine: true, Done: true, Text: "请排查全部模块"},
				stalledMsg,
			},
		}
		a := &state.App{CurrentID: "s-q4", Views: map[string]*state.SessionView{"s-q4": sv}}
		cp := a.EnsurePanes().Primary
		cp.SessionID = "s-q4"

		continuedSID := ""
		v := newView(a, &Host{
			ContinueSession: func(sid string) { continuedSID = sid },
		})

		// 1. 无后台子智能体时：NoticeBar 渲染告警说明 + 明确文字按钮「继续」「重试」，彻底清除孤立「·」。
		tt := ui.NewTester(func() {
			theme.With(p, func() {
				ui.Box().Style(s.Width(s.Fill), s.Padding(12), s.Background(p.Shell)).Children(func() {
					v.buildTranscriptTailFor(sv, cp, sv.Messages, stalledMsg, false, true)
				})
			})
		}, 680, 140)
		tt.Frame()
		tt.Frame()

		m := locales.In("")
		for _, want := range []string{"智能体在重复操作中停滞，已主动停止", m.ChatContinue(), m.RetryConfirmButton()} {
			if !tt.HasText(want) {
				t.Fatalf("[dark=%v] 停滞 NoticeBar 缺少预期文本 %q，画面=%q", dark, want, tt.Texts())
			}
		}
		for _, txt := range tt.Texts() {
			if strings.TrimSpace(txt) == "·" {
				t.Fatalf("[dark=%v] 停滞恢复行绝不应残留孤立分隔符「·」，画面=%q", dark, tt.Texts())
			}
		}
		if err := tt.Click(m.ChatContinue()); err != nil {
			t.Fatalf("[dark=%v] 点击「继续」文字按钮失败: %v", dark, err)
		}
		if continuedSID != "s-q4" {
			t.Fatalf("[dark=%v] 点击「继续」应回调 ContinueSession(\"s-q4\")，got=%q", dark, continuedSID)
		}
		if err := tt.Click(m.RetryConfirmButton()); err != nil {
			t.Fatalf("[dark=%v] 点击「重试」文字按钮失败: %v", dark, err)
		}
		if a.MainWindow().Confirms.Retry == nil {
			t.Fatalf("[dark=%v] 点击「重试」应打开 RetryConfirm", dark)
		}
		assertCleanReactive(t, tt)

		// 2. 存在活跃运行中的子智能体（hasBgWork=true）时：抑制误报 StopReasonStalled，零残留文本。
		a.CloseRetryConfirmation(a.MainWindow())
		a.Sessions = []session.Summary{{ID: "child-run", ParentSessionID: "s-q4", Owner: "plume.subagents"}}
		a.Views["child-run"] = &state.SessionView{Id: "child-run", Cancel: func() {}}
		ttBg := ui.NewTester(func() {
			theme.With(p, func() {
				ui.Box().Style(s.Width(s.Fill), s.Padding(12), s.Background(p.Shell)).Children(func() {
					v.buildTranscriptTailFor(sv, cp, sv.Messages, stalledMsg, false, true)
				})
			})
		}, 680, 140)
		ttBg.Frame()
		if ttBg.HasText("智能体在重复操作中停滞，已主动停止") || len(ttBg.Texts()) != 0 {
			t.Fatalf("[dark=%v] 存在活跃子智能体等待回传时不应误渲染停滞 NoticeBar，画面=%q", dark, ttBg.Texts())
		}
		assertCleanReactive(t, ttBg)

		// 3. 用户主动停止（StopReasonAborted）：呈现中性停机提示条 + 明确「继续」按钮，零孤立「·」。
		delete(a.Views, "child-run")
		a.Sessions = nil
		sv.LastStop = &session.TurnStop{Reason: session.StopReasonAborted}
		ttAbort := ui.NewTester(func() {
			theme.With(p, func() {
				ui.Box().Style(s.Width(s.Fill), s.Padding(12), s.Background(p.Shell)).Children(func() {
					v.buildTranscriptTailFor(sv, cp, sv.Messages, stalledMsg, false, true)
				})
			})
		}, 680, 140)
		ttAbort.Frame()
		if !ttAbort.HasText(m.ResumeStoppedUser()) || !ttAbort.HasText(m.ChatContinue()) {
			t.Fatalf("[dark=%v] 用户停止 NoticeBar 缺少说明或「继续」按钮，画面=%q", dark, ttAbort.Texts())
		}
		if pausedRect, ok := ttAbort.Find(m.ResumeStoppedUser()); ok {
			if contRect, ok2 := ttAbort.Find(m.ChatContinue()); ok2 {
				if gap := contRect.X - (pausedRect.X + pausedRect.W); gap > 80 {
					t.Fatalf("[dark=%v] 暂停提示条文案与「继续」按钮间距过大（未收紧内容宽）: gap=%.1f paused=%+v cont=%+v", dark, gap, pausedRect, contRect)
				}
			}
		}
		for _, txt := range ttAbort.Texts() {
			if strings.TrimSpace(txt) == "·" {
				t.Fatalf("[dark=%v] 用户停止行不应残留孤立「·」，画面=%q", dark, ttAbort.Texts())
			}
		}
		assertCleanReactive(t, ttAbort)
	}
}
