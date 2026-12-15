// skeleton_test.go 验证定时任务原生页在首次 scheduled.list 返回前展示 3 卡骨架屏（绝不误闪空态），
// 数据返回后经 180ms 交叉淡出彻底卸载并严格 0fps 停钟。
package scheduled

import (
	"encoding/json"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func hasScheduledStatusNode(tt *ui.Tester) bool {
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleStatus {
			return true
		}
	}
	return false
}

func TestScheduledInitialLoadShowsSkeletonWithoutEmptyFlash(t *testing.T) {
	var listDone func(json.RawMessage, error)
	view := pluginsurface.View{
		PluginID:  "plume.scheduled",
		SlotID:    "scheduled",
		SurfaceID: "ext:plume.scheduled:sk-test",
		Call: func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
			if method == rpcList {
				listDone = done
			}
		},
	}

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: darkSig.Get(), Accent: theme.AccentBlue, Contrast: 0.5, Reduced: false}
		})
		theme.Bind(res)
		ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildPage(view)
		})
	}, 960, 680)
	defer tester.Close()
	tester.SetLocale("zh-Hans")

	// 首帧挂起：必须展示骨架屏且绝不先误闪「暂无定时任务」空态。
	tester.Frame()
	if !hasScheduledStatusNode(tester) {
		t.Fatal("定时任务首屏加载期应展示原生骨架屏")
	}
	if tester.HasText(zhCopy.Empty) {
		t.Fatalf("首次列表未返回前绝不得误闪空态文案 %q", zhCopy.Empty)
	}
	if listDone == nil {
		t.Fatal("首帧后应经 c.Post 触发 scheduled.list")
	}

	// 放行响应：180ms 交叉淡出后卸载骨架并停钟。
	raw, _ := json.Marshal(snapshotPayload{
		Locale: "zh-Hans",
		Tasks: []pluginapi.ScheduledTask{
			{ID: "t-1", Name: "每日代码体检", Prompt: "运行检查", Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00", Enabled: true},
		},
	})
	listDone(raw, nil)
	for range 26 {
		tester.Advance(16 * time.Millisecond)
	}
	if hasScheduledStatusNode(tester) {
		t.Fatal("定时任务骨架屏淡出完成后必须彻底卸载")
	}
	if !tester.HasText("每日代码体检") {
		t.Fatalf("应渲染任务卡片「每日代码体检」，texts=%v", tester.Texts())
	}
	if tester.Animating() {
		t.Fatal("定时任务骨架淡出收敛后应严格 0fps 停钟")
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在 StaticEffects=%v", se)
	}
}
