// skeleton_test.go 验证定时任务原生页的首屏 120ms 防快闪宽限期、慢加载零双曝光原位交接、
// 跨切页 ViewCache 复用快照（SWR）以及稳态 0fps 停钟。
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

func assertScheduledSkeletonClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在 Untracked=%v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在 OwnedWrites=%v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在 StaticEffects=%v", se)
	}
}

func TestScheduledFastLoadSkipsSkeletonAndRevisitUsesViewCache(t *testing.T) {
	var pending []func(json.RawMessage, error)
	cache := pluginsurface.NewMemoryViewCache()
	view := pluginsurface.View{
		PluginID:  "plume.scheduled",
		SlotID:    "scheduled",
		SurfaceID: "ext:plume.scheduled:fast-sk-test",
		Cache:     cache,
		Call: func(method string, _ json.RawMessage, done func(json.RawMessage, error)) {
			if method == rpcList {
				pending = append(pending, done)
			}
		},
	}

	darkSig := ui.NewSignal(true)
	mountedSig := ui.NewSignal(true)
	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: darkSig.Get(), Accent: theme.AccentBlue, Contrast: 0.5, Reduced: false}
		})
		theme.Bind(res)
		ui.Show(mountedSig.Get, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				BuildPage(view)
			})
		})
	}, 960, 680)
	defer tester.Close()
	tester.SetLocale("zh-Hans")

	// 1. 首屏宽限期内：不误闪空态也不快闪骨架。
	tester.Frame()
	tester.Advance(32 * time.Millisecond)
	if hasScheduledStatusNode(tester) {
		t.Fatal("定时任务本地快加载在 120ms 宽限期内不应快闪骨架屏")
	}
	if tester.HasText(zhCopy.Empty) {
		t.Fatalf("首次列表未返回前绝不得误闪空态文案 %q", zhCopy.Empty)
	}
	if len(pending) == 0 {
		t.Fatal("首帧后应经 c.Post 触发 scheduled.list")
	}

	// 2. 快返空列表：直达空态、零骨架、0fps。
	emptyRaw, _ := json.Marshal(snapshotPayload{Locale: "zh-Hans", Tasks: []pluginapi.ScheduledTask{}})
	pending[0](emptyRaw, nil)
	pending = nil
	tester.Frame()
	if hasScheduledStatusNode(tester) || !tester.HasText(zhCopy.Empty) {
		t.Fatalf("快返空列表应直接展示空态且无骨架残留，texts=%v", tester.Texts())
	}
	if tester.Animating() {
		t.Fatal("快加载直达空态后应严格 0fps 停钟")
	}

	// 3. 切离并重进定时任务页：命中 ViewCache 首帧直接显示空态，零骨架重播。
	mountedSig.Set(false)
	tester.Frame()
	mountedSig.Set(true)
	tester.Frame()
	if hasScheduledStatusNode(tester) {
		t.Fatal("切回已加载过的定时任务页不应重播骨架屏")
	}
	if !tester.HasText(zhCopy.Empty) {
		t.Fatalf("切回定时任务页首帧应命中 ViewCache 直接显示空态，texts=%v", tester.Texts())
	}
	assertScheduledSkeletonClean(t, tester)
}

func TestScheduledSlowLoadShowsSkeletonWithoutDoubleExposure(t *testing.T) {
	var listDone func(json.RawMessage, error)
	view := pluginsurface.View{
		PluginID:  "plume.scheduled",
		SlotID:    "scheduled",
		SurfaceID: "ext:plume.scheduled:slow-sk-test",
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

	// 1. 越过 120ms 宽限期后展示 3 卡骨架屏且不误闪空态。
	tester.Frame()
	tester.Advance(140 * time.Millisecond)
	if !hasScheduledStatusNode(tester) {
		t.Fatal("定时任务慢加载期应展示原生骨架屏")
	}
	if tester.HasText(zhCopy.Empty) {
		t.Fatalf("首次列表未返回前绝不得误闪空态文案 %q", zhCopy.Empty)
	}
	if listDone == nil {
		t.Fatal("首帧后应经 c.Post 触发 scheduled.list")
	}

	// 2. 放行响应：先原位退净骨架再显影任务卡，严禁同帧重叠并最终 0fps 停钟。
	raw, _ := json.Marshal(snapshotPayload{
		Locale: "zh-Hans",
		Tasks: []pluginapi.ScheduledTask{
			{ID: "t-1", Name: "每日代码体检", Prompt: "运行检查", Kind: pluginapi.ScheduledTaskKindDaily, DailyTime: "09:00", Enabled: true},
		},
	})
	listDone(raw, nil)
	for range 24 {
		tester.Advance(16 * time.Millisecond)
		if hasScheduledStatusNode(tester) && tester.HasText("每日代码体检") {
			t.Fatal("定时任务骨架退场与任务卡片严禁同帧重叠产生双曝光重影")
		}
	}
	if hasScheduledStatusNode(tester) {
		t.Fatal("定时任务骨架屏交接完成后必须彻底卸载")
	}
	if !tester.HasText("每日代码体检") {
		t.Fatalf("应渲染任务卡片「每日代码体检」，texts=%v", tester.Texts())
	}
	if tester.Animating() {
		t.Fatal("定时任务骨架收敛后应严格 0fps 停钟")
	}
	assertScheduledSkeletonClean(t, tester)
}
