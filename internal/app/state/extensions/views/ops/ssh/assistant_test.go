// assistant_test.go 验证 SSH 独立页右侧可折叠 AI 运维助手栏（宽屏 340 / 窄屏 290、显隐切换与关闭按钮）
// 以及「问 AI」采集活跃终端末 200 行脱敏文本、经 action(ask_ai) 组装并自动展开投递至右侧助手的完整交互闭环。
package ssh

import (
	"encoding/json"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
)

func TestSSHRightAssistantColumnToggleAndResponsiveWidth(t *testing.T) {
	if got := sshAssistantColumnWidth(1280); got != 340 {
		t.Fatalf("expected wide assistant width 340, got %.1f", got)
	}
	if got := sshAssistantColumnWidth(960); got != 290 {
		t.Fatalf("expected narrow assistant width 290, got %.1f", got)
	}

	h := newFakeSSHPageHarness("win-assistant-width")
	h.rpcHandler = func(method string, _ json.RawMessage) (json.RawMessage, error) {
		if method == pluginapi.TerminalSessionRPCState {
			return marshalJSON(pluginapi.TerminalSessionStateResponse{}), nil
		}
		return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
	}

	buildAssistantCalls := 0
	aboveComposerCalls := 0
	var assistantBoxEl ui.Element
	widthSig := ui.NewSignal(float32(1280))
	v := h.view()
	v.Width = widthSig
	deps := h.deps()
	deps.BuildAssistant = func(headerSlot, emptySlot, aboveComposerSlot func()) {
		buildAssistantCalls++
		ui.Column().Ref(&assistantBoxEl).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			if headerSlot != nil {
				headerSlot()
			}
			if emptySlot != nil {
				emptySlot()
			}
			if aboveComposerSlot != nil {
				aboveComposerCalls++
				aboveComposerSlot()
			}
		})
	}

	m := locales.In("zh-Hans")
	tt, unmount := mountPageTester(1280, 720, func() {
		BuildPage(v, deps)
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	if buildAssistantCalls == 0 || aboveComposerCalls == 0 || !tt.HasText(m.SshAssistantTitle()) {
		t.Fatalf("expected right AI assistant column with AboveComposerSlot open by default, calls=%d/%d texts=%v", buildAssistantCalls, aboveComposerCalls, tt.Texts())
	}
	if w := assistantBoxEl.Bounds().W; w < 334 || w > 342 {
		t.Fatalf("expected wide right assistant column width ~339-340, got %.1f", w)
	}

	// 窄窗（< 1080）自动收窄为 290px。
	widthSig.Set(980)
	tt.Frame()
	if w := assistantBoxEl.Bounds().W; w < 284 || w > 292 {
		t.Fatalf("expected narrow right assistant column width ~289-290, got %.1f", w)
	}

	// 点击顶栏助手开关收起右侧栏，再点一次重新展开。
	if err := tt.Click(m.SshTermAssistant()); err != nil {
		t.Fatalf("click topbar assistant toggle (close) failed: %v", err)
	}
	tt.Frame()
	if tt.HasText(m.SshAssistantTitle()) {
		t.Fatalf("expected right assistant column collapsed after toggle, texts=%v", tt.Texts())
	}
	if err := tt.Click(m.SshTermAssistant()); err != nil {
		t.Fatalf("click topbar assistant toggle (reopen) failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText(m.SshAssistantTitle()) {
		t.Fatalf("expected right assistant column reopened after toggle, texts=%v", tt.Texts())
	}

	// 折叠助手后收到新待批命令：必须自动展开右侧助手并在 AboveComposerSlot 中渲染审批卡。
	if err := tt.Click(m.SshTermAssistant()); err != nil {
		t.Fatalf("collapse assistant before approval failed: %v", err)
	}
	tt.Frame()
	if tt.HasText(m.SshAssistantTitle()) {
		t.Fatalf("expected assistant collapsed before approval arrival, texts=%v", tt.Texts())
	}
	h.emit(topicHostApprovals, map[string]any{
		"approvals": []pluginapi.SSHApprovalView{{
			ApprovalID: "apr-auto-open", ConnectionID: "conn-1", HostID: "h-1",
			HostName: "prod-1", User: "ops", Addr: "10.0.0.1:22",
			Fingerprint: "SHA256:autoopen", Command: "systemctl status nginx",
		}},
	})
	tt.Frame()
	if !tt.HasText(m.SshAssistantTitle()) || !tt.HasText(m.SshApprovalTitle()) {
		t.Fatalf("new approval arrival should auto-expand assistant and render approval card in AboveComposerSlot, texts=%v", tt.Texts())
	}
	assertCleanPageSignals(t, tt)
}

func TestSSHAskAICaptures200LinesAndDeliversToAssistant(t *testing.T) {
	var (
		capturedConnID string
		capturedLines  int
		actionReqs     []pluginapi.TerminalSessionActionRequest
		sentPrompts    []string
	)
	h := newFakeSSHPageHarness("win-assistant-askai")
	h.rpcHandler = func(method string, raw json.RawMessage) (json.RawMessage, error) {
		switch method {
		case pluginapi.TerminalSessionRPCState:
			return marshalJSON(pluginapi.TerminalSessionStateResponse{
				ActiveConnectionID: "conn-prod-1",
				Sessions: []pluginapi.SSHConnectionRef{
					{ConnectionID: "conn-prod-1", HostID: "h1", HostName: "prod-1", User: "ops", Addr: "10.0.0.10:22", Connected: true},
				},
			}), nil
		case pluginapi.TerminalSessionRPCAction:
			var req pluginapi.TerminalSessionActionRequest
			_ = json.Unmarshal(raw, &req)
			actionReqs = append(actionReqs, req)
			if req.ActionID == actionAskAI {
				return marshalJSON(pluginapi.TerminalSessionActionResponse{
					OK:        true,
					DraftText: "分析终端输出：\n```text\n" + req.Text + "\n```",
				}), nil
			}
		}
		return marshalJSON(pluginapi.TerminalSessionActionResponse{OK: true}), nil
	}

	deps := h.deps()
	deps.BuildAssistant = func(headerSlot, emptySlot, aboveComposerSlot func()) {
		if headerSlot != nil {
			headerSlot()
		}
		if emptySlot != nil {
			emptySlot()
		}
		if aboveComposerSlot != nil {
			aboveComposerSlot()
		}
	}
	deps.CaptureTerminalTail = func(connectionID string, maxLines int) string {
		capturedConnID = connectionID
		capturedLines = maxLines
		return "ERROR: disk full token=[REDACTED]"
	}
	deps.SendAssistantPrompt = func(text string) bool {
		sentPrompts = append(sentPrompts, text)
		return true
	}

	m := locales.In("zh-Hans")
	tt, unmount := mountPageTester(1280, 720, func() {
		BuildPage(h.view(), deps)
	})
	defer unmount()
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	// 先主动收起右侧栏，验证点击「问 AI」会自动重新展开右侧栏并投递脱敏末 200 行。
	if err := tt.Click(m.SshTermAssistant()); err != nil {
		t.Fatalf("click topbar assistant toggle failed: %v", err)
	}
	tt.Frame()
	if tt.HasText(m.SshAssistantTitle()) {
		t.Fatalf("expected right assistant column collapsed before askAI, texts=%v", tt.Texts())
	}

	if err := tt.Click(m.SshTermAskAI()); err != nil {
		t.Fatalf("click Ask AI button failed: %v", err)
	}
	tt.Frame()

	if capturedConnID != "conn-prod-1" || capturedLines != 200 {
		t.Fatalf("expected CaptureTerminalTail(conn-prod-1, 200), got (%q, %d)", capturedConnID, capturedLines)
	}
	if len(actionReqs) != 1 || actionReqs[0].ActionID != actionAskAI || actionReqs[0].Text != "ERROR: disk full token=[REDACTED]" {
		t.Fatalf("unexpected ask_ai RPC request: %+v", actionReqs)
	}
	if !tt.HasText(m.SshAssistantTitle()) {
		t.Fatalf("expected right assistant column automatically opened after clicking Ask AI, texts=%v", tt.Texts())
	}
	if len(sentPrompts) != 1 || !strings.Contains(sentPrompts[0], "ERROR: disk full token=[REDACTED]") {
		t.Fatalf("expected prompt delivered to assistant, got %+v", sentPrompts)
	}
	assertCleanPageSignals(t, tt)
}
