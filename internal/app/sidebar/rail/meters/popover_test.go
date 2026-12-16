// popover_test.go 验证 meters 子包的通用浮层渲染委托（RenderPopover）、回退刷新与溢出菜单中性文案。
package meters

import (
	"plume/internal/ui/tokens/theme"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
)

func TestPopoverDelegatesToRenderPopoverWithoutHostDuplicateRefresh(t *testing.T) {
	actionCount := 0
	items := []stateplugins.RailMeterItem{{
		ID:        "ext:com.acme.tunnel:status",
		PluginID:  "com.acme.tunnel",
		SlotID:    "status",
		Title:     "Tunnel",
		Subtitle:  "Online",
		Order:     10,
		OnRefresh: func() {},
		RenderPopover: func() {
			ui.Column().Key("custom-body").Style(s.Width(s.Fill), s.Padding(8, 12, 10, 12), s.Gap(6)).Children(func() {
				ui.Text("延迟 12ms").Style(s.FontSize(12), s.TextColor(theme.Peek().Ink))
				btn := ui.ButtonBase().Key("custom-btn").Style(s.Height(26), s.Padding(0, 8)).Label("重启隧道")
				btn.Children(func() {
					ui.Text("重启隧道").Style(s.FontSize(12), s.TextColor(theme.Peek().Ink))
				})
				btn.OnClick(func() { actionCount++ })
			})
		},
	}}

	var meter kit.RailMeterPopoverState
	var signals kit.UISignals
	h := &Host{RailMeters: func() []stateplugins.RailMeterItem { return items }}
	p := kit.PlumePalette(false, s.RGB(0, 122, 255), 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		ui.Box().Key("stage").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell))
		BuildTopRight(&meter, &signals, h, 40, 16, 900, false)
		BuildPopover(&meter, &signals, h)
	}, 900, 560)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	tester.Frame()

	btnRect, ok := tester.Find("Tunnel")
	if !ok {
		t.Fatal("未找到顶栏 Tunnel 按钮")
	}
	tester.MoveTo(ui.Point{X: btnRect.X + btnRect.W/2, Y: btnRect.Y + btnRect.H/2})
	tester.Frame()
	tester.Advance(140 * time.Millisecond)
	tester.Frame()

	if !tester.HasText("延迟 12ms") || !tester.HasText("重启隧道") {
		t.Fatalf("浮层应渲染插件自定义主体，got=%v", tester.Texts())
	}
	if _, dup := tester.Find("刷新"); dup {
		t.Fatal("插件接管浮层主体后标题栏不应再重复渲染宿主刷新按钮")
	}
	if err := tester.Click("重启隧道"); err != nil {
		t.Fatalf("点击插件自定义按钮失败: %v", err)
	}
	tester.Frame()
	if actionCount != 1 {
		t.Fatalf("点击插件自定义按钮应触发回调，got=%d", actionCount)
	}
}

func TestOverflowPopoverUsesGenericStatusLabels(t *testing.T) {
	var refreshed, opened string
	items := []stateplugins.RailMeterItem{
		{ID: "m1", PluginID: "p1", Title: "Svc 1", Order: 10, Rings: []stateplugins.RailMeterRing{{Label: "CPU", RemainingPercent: 85}}},
		{ID: "m2", PluginID: "p2", Title: "Svc 2", Order: 20, Rings: []stateplugins.RailMeterRing{{Label: "MEM", RemainingPercent: 70}}},
		{
			ID: "m3", PluginID: "p3", Title: "Svc 3", Subtitle: "v2", Order: 30,
			Rings:     []stateplugins.RailMeterRing{{Label: "磁盘", RemainingPercent: 18}},
			OnRefresh: func() { refreshed = "m3" },
		},
		{ID: "m4", PluginID: "p4", Title: "Svc 4", Order: 40, Badge: "待机"},
	}

	var meter kit.RailMeterPopoverState
	var signals kit.UISignals
	h := &Host{
		OpenPluginSettings: func(id string) { opened = id },
		RailMeters:         func() []stateplugins.RailMeterItem { return items },
	}
	p := kit.PlumePalette(false, s.RGB(0, 122, 255), 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		ui.Box().Key("stage").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell))
		BuildTopRight(&meter, &signals, h, 40, 16, 640, false)
		BuildPopover(&meter, &signals, h)
	}, 640, 560)
	tester.SetLocale("zh-Hans")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	tester.Frame()

	moreRect, ok := tester.Find("更多状态 (3)")
	if !ok {
		t.Fatalf("640px 宽度下应折叠为「更多状态 (3)」，visible=%d", meter.VisibleCount)
	}
	tester.MoveTo(ui.Point{X: moreRect.X + moreRect.W/2, Y: moreRect.Y + moreRect.H/2})
	tester.Frame()
	tester.Advance(140 * time.Millisecond)
	tester.Frame()

	if !tester.HasText("更多状态") || !tester.HasText("磁盘 18%") || !tester.HasText("待机") {
		t.Fatalf("溢出浮层应展示通用状态文案与原始标签，got=%v", tester.Texts())
	}
	if err := tester.Click("刷新 Svc 3"); err != nil {
		t.Fatalf("点击溢出项刷新失败: %v", err)
	}
	tester.Frame()
	if refreshed != "m3" || opened != "" {
		t.Fatalf("点击单行刷新应只触发刷新不打开设置：refreshed=%q opened=%q", refreshed, opened)
	}
	if err := tester.Click("Svc 3"); err != nil {
		t.Fatalf("点击溢出项打开设置失败: %v", err)
	}
	tester.Frame()
	if opened != "p3" {
		t.Fatalf("点击溢出项应打开插件设置 p3，got=%q", opened)
	}
}

func TestOverflowPopoverEnglishLocale(t *testing.T) {
	items := []stateplugins.RailMeterItem{
		{ID: "m1", PluginID: "p1", Title: "Svc 1", Order: 10, Rings: []stateplugins.RailMeterRing{{Label: "CPU", RemainingPercent: 85}}},
		{ID: "m2", PluginID: "p2", Title: "Svc 2", Order: 20, Rings: []stateplugins.RailMeterRing{{Label: "MEM", RemainingPercent: 70}}},
		{ID: "m3", PluginID: "p3", Title: "Svc 3", Order: 30, OnRefresh: func() {}},
	}
	var meter kit.RailMeterPopoverState
	var signals kit.UISignals
	h := &Host{RailMeters: func() []stateplugins.RailMeterItem { return items }}
	p := kit.PlumePalette(false, s.RGB(0, 122, 255), 0.5)
	p.Reduced = true

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.WindowBg))
		ui.Box().Key("stage").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Shell))
		BuildTopRight(&meter, &signals, h, 40, 16, 640, false)
		BuildPopover(&meter, &signals, h)
	}, 640, 560)
	tester.SetLocale("en")
	t.Cleanup(func() { tester.SetLocale("") })
	tester.SetPreferences(ui.Preferences{ReduceMotion: true})
	tester.Frame()

	moreRect, ok := tester.Find("More status (2)")
	if !ok {
		t.Fatalf("expected English overflow label 'More status (2)', texts=%v", tester.Texts())
	}
	tester.MoveTo(ui.Point{X: moreRect.X + moreRect.W/2, Y: moreRect.Y + moreRect.H/2})
	tester.Frame()
	tester.Advance(140 * time.Millisecond)
	tester.Frame()
	if !tester.HasText("More status") || !tester.HasText("Click to open plugin settings") {
		t.Fatalf("expected English overflow popover texts, got=%v", tester.Texts())
	}
	if _, ok := tester.Find("Refresh all"); !ok {
		t.Fatalf("expected English 'Refresh all' button in overflow header")
	}
}
