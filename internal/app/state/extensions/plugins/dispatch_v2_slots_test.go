// dispatch_v2_slots_test.go 验证 Plugin v2 新增的 8 类扩展槽 Contributor 派发、优先级排序与终端接管回退。
package plugins

import (
	"errors"
	"testing"
)

type stubV2SlotsContributor struct {
	name          string
	lang          string
	ext           string
	tool          string
	hasCards      bool
	handleOpen    bool
	openErr       error
	handleRun     bool
	runErr        error
	trace         *[]string
	renderedFlags map[string]int
}

func (s *stubV2SlotsContributor) MatchCodeBlock(req CodeBlockReq) bool { return req.Language == s.lang }
func (s *stubV2SlotsContributor) BuildCodeBlock(_ CodeBlockReq) bool {
	s.renderedFlags["code_block"]++
	return true
}

func (s *stubV2SlotsContributor) MatchDocumentViewer(req DocumentViewerReq) bool {
	return req.FilePath == s.ext
}
func (s *stubV2SlotsContributor) BuildDocumentViewer(_ DocumentViewerReq) bool {
	s.renderedFlags["document_viewer"]++
	return true
}

func (s *stubV2SlotsContributor) MatchRequestCard(req RequestCardReq) bool {
	return req.ToolName == s.tool
}
func (s *stubV2SlotsContributor) BuildRequestCard(_ RequestCardReq) bool {
	s.renderedFlags["request_card"]++
	return true
}

func (s *stubV2SlotsContributor) HasConversationCards(string) bool { return s.hasCards }
func (s *stubV2SlotsContributor) BuildConversationCards(_ ConversationCardReq) bool {
	s.renderedFlags["conversation_card"]++
	return s.hasCards
}

func (s *stubV2SlotsContributor) HasComposerHint(_ string) bool { return true }
func (s *stubV2SlotsContributor) BuildComposerItems(_ string) bool {
	s.renderedFlags["composer_item"]++
	return true
}
func (s *stubV2SlotsContributor) BuildComposerHint(_ string) bool {
	s.renderedFlags["composer_hint"]++
	return true
}

func (s *stubV2SlotsContributor) HasTurnFooter(_ string) bool { return true }
func (s *stubV2SlotsContributor) BuildTurnFooter(_ string) bool {
	s.renderedFlags["turn_footer"]++
	return true
}
func (s *stubV2SlotsContributor) BuildReplyActions(_ string) bool {
	s.renderedFlags["reply_action"]++
	return true
}

func (s *stubV2SlotsContributor) OpenTerminal(_ TerminalOpenReq) (bool, error) {
	if s.trace != nil {
		*s.trace = append(*s.trace, "open:"+s.name)
	}
	return s.handleOpen, s.openErr
}

func (s *stubV2SlotsContributor) RunInTerminal(_ TerminalRunReq) (bool, error) {
	if s.trace != nil {
		*s.trace = append(*s.trace, "run:"+s.name)
	}
	return s.handleRun, s.runErr
}

func TestV2SlotContributorsDispatchAndTerminalPrecedence(t *testing.T) {
	reg := NewRegistry()
	var trace []string
	flags := map[string]int{}

	first := &stubV2SlotsContributor{
		name: "first", lang: "mermaid", ext: "/tmp/a.pdf", tool: "bash",
		hasCards: true, handleOpen: true, handleRun: true, runErr: errors.New("boom"),
		trace: &trace, renderedFlags: flags,
	}
	second := &stubV2SlotsContributor{
		name: "second", handleOpen: false, handleRun: true,
		trace: &trace, renderedFlags: flags,
	}
	unregFirst := reg.RegisterExternalContributor(ExternalContributor{ID: "ext.first", Contributor: first})
	defer unregFirst()
	unregSecond := reg.RegisterExternalContributor(ExternalContributor{ID: "ext.second", Contributor: second})
	defer unregSecond()

	if reg.FindCodeBlockContributor(CodeBlockReq{Language: "mermaid"}) == nil {
		t.Fatal("expected CodeBlockContributor match")
	}
	if reg.FindDocumentViewerContributor(DocumentViewerReq{FilePath: "/tmp/a.pdf"}) == nil {
		t.Fatal("expected DocumentViewerContributor match")
	}
	if reg.FindRequestCardContributor(RequestCardReq{ToolName: "bash"}) == nil {
		t.Fatal("expected RequestCardContributor match")
	}
	if !reg.HasConversationCards("s1") || !reg.BuildConversationCards(ConversationCardReq{SessionID: "s1"}) {
		t.Fatal("expected ConversationCardContributor rendered")
	}
	if !reg.BuildComposerItems("s1") || !reg.BuildComposerHint("s1") {
		t.Fatal("expected ComposerSlotContributor rendered")
	}
	if !reg.BuildTurnFooter("s1") || !reg.BuildReplyActions("s1") {
		t.Fatal("expected TurnSlotContributor rendered")
	}

	// 同优先级外部接管者后注册先问（second 返回 false 后自动回退给 first）。
	if handled, err := reg.OpenTerminal(TerminalOpenReq{SessionID: "s1", CWD: "/repo"}); !handled || err != nil {
		t.Fatalf("expected OpenTerminal fallback to first: handled=%v err=%v", handled, err)
	}
	if len(trace) != 2 || trace[0] != "open:second" || trace[1] != "open:first" {
		t.Fatalf("unexpected OpenTerminal dispatch order: %v", trace)
	}

	// RunInTerminal 后注册者返回 handled=true 直接短路。
	trace = nil
	if handled, err := reg.RunInTerminal(TerminalRunReq{SessionID: "s1", Command: "echo hi"}); !handled || err != nil {
		t.Fatalf("expected second to shortlist RunInTerminal: handled=%v err=%v", handled, err)
	}
	if len(trace) != 1 || trace[0] != "run:second" {
		t.Fatalf("unexpected RunInTerminal dispatch order: %v", trace)
	}

	// 注销 second 后回落给 first，并透传 first 的错误。
	unregSecond()
	if handled, err := reg.RunInTerminal(TerminalRunReq{SessionID: "s1", Command: "echo hi"}); !handled || err == nil || err.Error() != "boom" {
		t.Fatalf("expected first error propagated after disabling second: handled=%v err=%v", handled, err)
	}
}
