package transcript

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestTranscriptRoutesSubagentDeliveryVsRelayUserBubbles(t *testing.T) {
	subagentBody := "<subagent_result id=\"sa-1\" agent=\"explore\" status=\"done\">\n" +
		"Description: 梳理 shell 装配\n" +
		"shell 是唯一装配主壳。\n" +
		"</subagent_result>"
	sv := &state.SessionView{
		Id: "sess-relay-routing",
		Messages: []*state.ChatMessage{
			{
				Id: 1, Seq: 1, Mine: true, Done: true,
				Text: "请并行调研模块边界",
			},
			{
				Id: 2, Seq: 2, Mine: true, Done: true,
				Origin:     "subagent",
				FromPlugin: "plume.subagents",
				Text:       subagentBody,
				Delivery: &session.RecordDeliveryMeta{
					FromPlugin:    "plume.subagents",
					SourceSession: "child-sa-1",
					TargetSession: "sess-relay-routing",
					ToolCallID:    "sa-1",
				},
			},
			{
				Id: 3, Seq: 3, Mine: true, Done: true,
				Origin:     "child",
				FromPlugin: "plume.side-chat",
				Text:       "侧聊派发任务正文",
				Delivery: &session.RecordDeliveryMeta{
					FromPlugin:    "plume.side-chat",
					SourceSession: "child-sc-1",
					TargetSession: "sess-relay-routing",
					ToolCallID:    "sc-1",
				},
			},
			{
				Id: 4, Seq: 4, Mine: true, Done: true,
				FromPlugin: "com.example.steward",
				Text:       "外部代管转话正文",
				Delivery: &session.RecordDeliveryMeta{
					Kind:       "steward",
					FromPlugin: "com.example.steward",
				},
			},
		},
	}

	a := &state.App{
		CurrentID: sv.Id,
		Views:     map[string]*state.SessionView{sv.Id: sv},
	}
	builtBySeq := map[int]stateplugins.DeliveryRowReq{}
	host := &Host{
		PluginSlotsHost: PluginSlotsHost{
			MatchDeliveryRow: func(_ stateplugins.DeliveryRowReq) bool { return true },
			BuildDeliveryRow: func(_ locales.Messages, req stateplugins.DeliveryRowReq) {
				builtBySeq[req.MessageSeq] = req
				ui.Text("DELIV_ROW:" + req.ToolCallID)
			},
		},
	}
	cp := pane.NewChatPane(pane.PrimaryID, pane.ModeFull)
	cp.SessionID = sv.Id
	p := kit.PlumePalette(false, theme.AccentBlue, 0)
	p.Reduced = true

	tt := ui.NewTester(func() {
		theme.Bind(ui.NewSignal(p))
		BuildChatPaneFor(a, host, cp)
	}, 840, 760)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	joined := strings.Join(tt.Texts(), "\n")
	if len(builtBySeq) != 1 || builtBySeq[2].ToolCallID != "sa-1" {
		t.Fatalf("仅子智能体回报应进入 BuildDeliveryRow，实际=%+v", builtBySeq)
	}
	if !tt.HasText("DELIV_ROW:sa-1") {
		t.Fatalf("子智能体回报应渲染为投递行，texts=%q", tt.Texts())
	}
	if strings.Contains(joined, "<subagent_result") || strings.Contains(joined, "由 plume.subagents 转话") {
		t.Fatalf("子智能体回报不应落入用户气泡或显示 Steward 转话警告，texts=%q", tt.Texts())
	}
	msgs := locales.In("zh-Hans")
	if !tt.HasText(msgs.ChatFromSideChat()) || !tt.HasText("侧聊派发任务正文") {
		t.Fatalf("侧边聊天派单应保持「来自侧边聊天」用户气泡，texts=%q", tt.Texts())
	}
	if !tt.HasText(msgs.StewardRelaySource("com.example.steward")) || !tt.HasText("外部代管转话正文") {
		t.Fatalf("Steward 代管转话应保持未核实来源提示用户气泡，texts=%q", tt.Texts())
	}

	vis := VisiblePluginCards{
		CallIDs:             map[string]struct{}{},
		DeliverySeqs:        map[int]struct{}{},
		ConversationCardIDs: map[string]struct{}{},
	}
	for _, msg := range sv.Messages {
		recordVisiblePluginCardItem(state.TranscriptItem{Kind: state.ItemUser, Msg: msg}, sv.Id, sv, &vis)
	}
	if len(vis.DeliverySeqs) != 1 {
		t.Fatalf("仅子智能体投递行应记入 DeliverySeqs，实际=%v", vis.DeliverySeqs)
	}
	if _, ok := vis.DeliverySeqs[2]; !ok {
		t.Fatalf("子智能体投递行 Seq=2 未记入 DeliverySeqs，实际=%v", vis.DeliverySeqs)
	}
	assertCleanReactive(t, tt)
}
