package transcript

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
)

func TestUserBubbleReusesChipsUntilLocaleChanges(t *testing.T) {
	app := newWiringTestApp()
	pane := app.Composer.Panes.Primary
	pane.SessionID = "bubble"
	message := &state.ChatMessage{
		Id: 1, Mine: true, Text: "【图片 1】与【Image 1】",
		Images: []llm.Content{{Type: "image", Name: "shot.png"}},
	}
	session := &state.SessionView{Id: pane.SessionID, Messages: []*state.ChatMessage{message}}
	app.Views[session.Id] = session
	chips := map[ui.Element]map[int]string{}
	tester := ui.NewTester(func() {
		newView(app, &Host{}).buildUserBubbleFor(session, pane, message,
			func() bool { return true }, func() bool { return false }, false, nil, nil,
			func() float32 { return 520 }, chips, nil)
	}, 640, 320)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	tester.Frame()
	if len(chips) != 1 || !tester.HasExactText("图片 1") {
		t.Fatalf("首次挂载未匹配中文芯片：%q", tester.Texts())
	}
	for paragraph := range chips {
		app.Signals.Notify(kit.DomainChat)
		tester.Frame()
		if _, reused := chips[paragraph]; !reused {
			t.Fatal("无关聊天更新重建了气泡段落")
		}
	}
	tester.SetLocale("en")
	tester.Frame()
	if len(chips) != 1 || !tester.HasExactText("Image 1") {
		t.Fatalf("切换语言后未更新自动编号芯片：%q", tester.Texts())
	}
	assertCleanReactive(t, tester)
}
