// plugin_card_stability_regression_test.go 回归验证 ISS-15：无关全局 DomainChat 广播不得重建对话流中的插件工具卡外壳。
package transcript

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

type countingCardPlugin struct {
	builds atomic.Int32
}

func (*countingCardPlugin) Manifest() stateplugins.BuiltinManifest {
	return stateplugins.BuiltinManifest{ID: "plume.test-counting-cards", Version: "1.0.0", DefaultEnabled: true, CanDisable: true}
}
func (*countingCardPlugin) Activate(stateplugins.HostContext) error { return nil }
func (*countingCardPlugin) Deactivate(context.Context) error        { return nil }
func (*countingCardPlugin) MatchToolCard(req stateplugins.ToolCardReq) bool {
	return req.ToolName == "task"
}
func (p *countingCardPlugin) BuildToolCard(_ locales.Messages, req stateplugins.ToolCardReq) {
	p.builds.Add(1)
	ui.Text("card-" + req.CallID)
}
func (*countingCardPlugin) MatchDeliveryRow(stateplugins.DeliveryRowReq) bool { return false }
func (*countingCardPlugin) BuildDeliveryRow(locales.Messages, stateplugins.DeliveryRowReq) {
}

func TestPluginToolCardsSurviveUnrelatedDomainChatBroadcasts(t *testing.T) {
	plug := &countingCardPlugin{}
	reg := stateplugins.NewRegistry()
	if err := reg.Register(plug); err != nil {
		t.Fatal(err)
	}
	if err := reg.ActivateAll(func(string) stateplugins.HostContext { return nil }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reg.ShutdownAll(context.Background()) })

	a := &state.App{
		CurrentID: "parent-1",
		RT:        &state.Runtime{Ext: &state.ExtensionHub{Plugins: reg}},
	}
	cp := pane.NewChatPane("main", pane.ModeFull)
	cp.SessionID = "parent-1"
	sv := &state.SessionView{Id: "parent-1"}
	members := []state.ToolGroupMember{
		{Call: &state.ToolCallEntry{Id: "tc-1", Name: "task", Summary: "第 1 章"}},
		{Call: &state.ToolCallEntry{Id: "tc-2", Name: "task", Summary: "第 2 章"}},
		{Call: &state.ToolCallEntry{Id: "tc-3", Name: "task", Summary: "第 3 章"}},
		{Call: &state.ToolCallEntry{Id: "tc-4", Name: "task", Summary: "第 4 章"}},
	}

	pal := theme.Compute(false, style.Color{}, 0)
	v := newView(a, nil)
	tt := ui.NewTester(func() {
		theme.With(pal, func() {
			v.buildToolGroupOrPluginCardsLiveFor(
				sv, cp, "grp-1",
				func() []state.ToolGroupMember { return members },
				func() bool { return false },
				func() float32 { return 720 },
			)
		})
	}, 900, 480)
	tt.Frame()

	initial := plug.builds.Load()
	if initial != 4 {
		t.Fatalf("首帧应恰好构建 4 张插件卡，实际=%d", initial)
	}

	// 模拟后台 4 个子代理触发 200 次无关全局 DomainChat 广播：本组 members 零变化，插件卡外壳重建次数必须为 0。
	for i := 0; i < 200; i++ {
		a.Signals.Notify(kit.DomainChat)
		tt.Frame()
	}
	if after := plug.builds.Load(); after != initial {
		t.Fatalf("无关 DomainChat 广播绝不可销毁重建插件工具卡：builds=%d -> %d", initial, after)
	}

	// 当本组某成员确实完成终态跃迁（Done=true）时，签名应变化并及时刷新。
	members[0].Call.Done = true
	a.Signals.Notify(kit.DomainChat)
	tt.Frame()
	if plug.builds.Load() <= initial {
		t.Fatalf("组内成员状态跃迁后插件卡片组应及时刷新：builds=%d", plug.builds.Load())
	}
}
