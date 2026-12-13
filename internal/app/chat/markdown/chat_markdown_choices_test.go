package markdown

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	uimd "plume/internal/ui/engines/markdown"
)

func assertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("发现 Untracked 信号读取: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("发现 OwnedWrites 信号写入: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("发现 StaticEffects: %v", got)
	}
}

func TestChoiceCardMatchesElectronLayoutAndLifecycle(t *testing.T) {
	longLabel := "先写一份名字很长、长到一行放不下、要在按钮里面自己折行的对比说明再决定走哪一条路"
	choiceMD := "两条路的差别写在上面。\n\n```choices\n" +
		`{"summary":"两条路都查过了，改动范围已经确认；还没有动任何文件。","question":"这次走哪一条？","options":[` +
		`{"label":"方案 B","send":"用方案 B，改解析器。","recommended":true},` +
		`{"label":"方案 A","send":"用方案 A，只改调用处。"},` +
		`{"label":"` + longLabel + `","send":"先写对比。"}` +
		`]}` + "\n```"

	view := &state.SessionView{
		Id: "sess-choice",
		Messages: []*state.ChatMessage{
			{Id: 10, Seq: 1, Mine: false, Text: choiceMD, Done: true},
		},
	}
	var lastCardKey string
	var app *state.App
	app = &state.App{
		CurrentID: "sess-choice",
		Sessions:  []session.Summary{{ID: "sess-choice"}},
		Views:     map[string]*state.SessionView{"sess-choice": view},
	}
	host := &Host{
		SendChoiceCardMessage: func(_ string, cardKey, text string) {
			lastCardKey = cardKey
			// 模拟 turnhost.SendChoiceCardMessageFor 校验通过后激活瞬时已选态。
			app.AgentRuntime.Workflow.EnsureInit()
			pick := app.AgentRuntime.Workflow.ChoicePicking[cardKey]
			pick.Send = text
			nowMs := int64(1)
			if cur := ui.Current(); cur != nil {
				nowMs = cur.Now().UnixMilli()
			}
			if nowMs <= 0 {
				nowMs = 1
			}
			pick.StartedAt = nowMs
			app.AgentRuntime.Workflow.ChoicePicking[cardKey] = pick
		},
		DismissChoiceCard: func(_ string, _ string) {},
	}
	pal := kit.PlumePalette(false, s.RGB(51, 156, 255), 0.6)

	tester := ui.NewTester(func() {
		opts := OptionsForSession(app, host, pal, "", "sess-choice", 10, KindReply)
		ui.Column().Style(s.Width(760), s.Padding(20)).Children(func() {
			uimd.View(choiceMD, opts).Key("choice-md")
		})
	}, 840, 600)

	tester.Frame()
	tester.Frame()

	// 1. 待选态：summary、question 与三个选项均渲染；外宽 <= 480px，短选项横向并排，长选项在按钮内折行不溢出。
	if !tester.HasText("两条路都查过了，改动范围已经确认；还没有动任何文件。") || !tester.HasText("这次走哪一条？") {
		t.Fatalf("应渲染 summary 与 question，texts=%q", tester.Texts())
	}
	bB, okB := tester.Find("方案 B")
	bA, okA := tester.Find("方案 A")
	bLong, okLong := tester.Find(longLabel)
	bClose, okClose := tester.Find("关闭")
	if !okB || !okA || !okLong || !okClose {
		t.Fatalf("选项或关闭按钮缺失：okB=%v okA=%v okLong=%v okClose=%v", okB, okA, okLong, okClose)
	}
	// 卡片左边界约在 x=20（外层 Padding 20），关闭按钮右边界距卡片右缘 8px，总宽不得超过 480px。
	cardRight := bClose.X + bClose.W + 8
	cardLeft := bB.X - 16
	if cardW := cardRight - cardLeft; cardW > 481 {
		t.Fatalf("选择卡宽度不应超过 480px（对齐 Electron）：left=%.1f right=%.1f width=%.1f", cardLeft, cardRight, cardW)
	}
	if bA.X <= bB.X || bA.Y != bB.Y {
		t.Fatalf("两个短选项应横向并排（对齐 Electron flex-wrap 按钮组）：B=%+v A=%+v", bB, bA)
	}
	if bLong.Y <= bB.Y || bLong.H <= bB.H {
		t.Fatalf("超长选项应换行并在按钮内折行增高：B=%+v Long=%+v", bB, bLong)
	}
	if bLong.X+bLong.W > cardRight+0.5 {
		t.Fatalf("超长选项按钮不得溢出卡片右边界：Long=%+v cardRight=%.1f", bLong, cardRight)
	}

	// 2. 点击选项后立即进入瞬时已选过渡态：保留摘要和问题，按钮与关闭按钮消失，超 1000ms 未落盘则释放回待选。
	if err := tester.Click("方案 A"); err != nil {
		t.Fatalf("点击「方案 A」失败: %v", err)
	}
	tester.Frame()
	if lastCardKey == "" {
		t.Fatalf("点击后应触发 SendChoiceCardMessage")
	}
	if !tester.HasText("两条路都查过了，改动范围已经确认；还没有动任何文件。") || !tester.HasText("这次走哪一条？") || !tester.HasText("方案 A") {
		t.Fatalf("瞬时已选态应保留摘要、问题与答案，texts=%q", tester.Texts())
	}
	if tester.HasText("方案 B") || tester.Click("关闭") == nil {
		t.Fatalf("瞬时已选态不应再展示其他按钮或关闭按钮，texts=%q", tester.Texts())
	}

	tester.Advance(1100 * time.Millisecond)
	tester.Frame()
	if !tester.HasText("方案 B") {
		t.Fatalf("超过 1000ms 结算窗未进入会话应自动放开重选，texts=%q", tester.Texts())
	}

	// 3. 排队消息命中某项即进入已选态。
	view.Queue = []session.QueueItem{{ID: "q1", Text: "用方案 B，改解析器。"}}
	app.Signals.Notify(kit.DomainChat)
	tester.Frame()
	if !tester.HasText("方案 B") || tester.HasText("方案 A") {
		t.Fatalf("排队消息命中选项后卡片应进入已选态，texts=%q", tester.Texts())
	}

	// 4. 用户直接打字回答别的话后，卡片整张移除。
	view.Queue = nil
	view.Messages = append(view.Messages, &state.ChatMessage{Id: 11, Seq: 2, Mine: true, Text: "都不要，先放着", Done: true})
	app.Signals.Notify(kit.DomainChat)
	tester.Frame()
	if tester.HasText("这次走哪一条？") || tester.HasText("方案 B") {
		t.Fatalf("用户另行打字后卡片应移除，texts=%q", tester.Texts())
	}
	assertCleanReactive(t, tester)
}

func TestChoiceCardHiddenUnderStewardAndRestoresOnStop(t *testing.T) {
	choiceMD := "请选发布方案：\n\n```choices\n" +
		`{"summary":"已准备好两种发布方案","question":"采用哪种发布方式？","options":[` +
		`{"label":"蓝绿发布","send":"采用蓝绿发布","recommended":true},` +
		`{"label":"灰度发布","send":"采用灰度发布"}` +
		`]}` + "\n```"

	view := &state.SessionView{
		Id: "sess-steward-choice",
		Messages: []*state.ChatMessage{
			{Id: 20, Seq: 1, Mine: false, Text: choiceMD, Done: true},
		},
	}
	app := &state.App{
		CurrentID: "sess-steward-choice",
		Sessions:  []session.Summary{{ID: "sess-steward-choice"}},
		Views:     map[string]*state.SessionView{"sess-steward-choice": view},
	}
	host := &Host{
		SendChoiceCardMessage: func(string, string, string) {},
		DismissChoiceCard:     func(string, string) {},
	}
	pal := kit.PlumePalette(false, s.RGB(51, 156, 255), 0.6)

	tester := ui.NewTester(func() {
		opts := OptionsForSession(app, host, pal, "", "sess-steward-choice", 20, KindReply)
		ui.Column().Style(s.Width(760), s.Padding(20)).Children(func() {
			uimd.View(choiceMD, opts).Key("choice-steward-md")
		})
	}, 840, 600)
	defer tester.Close()
	tester.Frame()
	tester.Frame()

	if !tester.HasText("蓝绿发布") || tester.HasText("复制代码") {
		t.Fatalf("非代管会话应正常渲染交互选择卡，texts=%q", tester.Texts())
	}

	// 单会话代管开启：隐藏选择卡且不回退暴露 JSON。
	app.Sessions[0].Steward = "plume.steward-demo"
	app.Signals.Notify(kit.DomainPlugins)
	tester.Frame()
	if tester.HasText("蓝绿发布") || tester.HasText("采用哪种发布方式？") || tester.HasText("复制代码") {
		t.Fatalf("单会话代管期间应隐藏选择卡，texts=%q", tester.Texts())
	}

	// 解除单会话代管但开启全局代管：继续保持隐藏。
	app.Sessions[0].Steward = ""
	app.AgentRuntime.Steward = state.StewardBannerState{Active: true, PluginID: "plume.steward-demo", DisplayName: "Steward"}
	app.Signals.Notify(kit.DomainPlugins)
	tester.Frame()
	if tester.HasText("蓝绿发布") || tester.HasText("采用哪种发布方式？") {
		t.Fatalf("全局代管期间应隐藏选择卡，texts=%q", tester.Texts())
	}

	// 解除全部代管：响应式恢复渲染。
	app.AgentRuntime.Steward = state.StewardBannerState{}
	app.Signals.Notify(kit.DomainPlugins)
	tester.Frame()
	if !tester.HasText("蓝绿发布") || !tester.HasText("采用哪种发布方式？") {
		t.Fatalf("解除代管后选择卡应自动恢复渲染，texts=%q", tester.Texts())
	}
	assertCleanReactive(t, tester)
}
