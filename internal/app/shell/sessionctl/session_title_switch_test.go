// session_title_switch_test.go 验证顶栏会话标题在跨会话与「新对话 ↔ 历史会话」切换时的方向推导、轻柔换字与 0fps 停钟。
package sessionctl

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/theme"
)

func TestSessionTitleSwitchDirAndNewChatTransition(t *testing.T) {
	list := []session.Summary{
		{ID: "s-1", Title: "会话一"},
		{ID: "s-2", Title: "会话二"},
	}
	if got := sessionTitleSwitchDir(list, "", "s-1"); got != 1 {
		t.Fatalf("新对话切进历史会话方向应为 +1，实际=%d", got)
	}
	if got := sessionTitleSwitchDir(list, "s-1", ""); got != -1 {
		t.Fatalf("历史会话切回新对话方向应为 -1，实际=%d", got)
	}
	if got := sessionTitleSwitchDir(list, "s-1", "s-2"); got != 1 {
		t.Fatalf("下切方向应为 +1，实际=%d", got)
	}
	if got := sessionTitleSwitchDir(list, "s-2", "s-1"); got != -1 {
		t.Fatalf("上切方向应为 -1，实际=%d", got)
	}

	a := &state.App{
		Prefs:    state.DefaultPreferences(),
		Sessions: list,
		Views: map[string]*state.SessionView{
			"s-1": {Id: "s-1"},
			"s-2": {Id: "s-2"},
		},
	}
	ctrl := New(a)
	darkSig := ui.NewSignal(false)
	sidSig := ui.NewSignal("")

	tt := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: darkSig.Get(), Accent: s.Hex("#339cff"), Contrast: 0.5, Reduced: false}
		})
		theme.Bind(res)
		ui.Row().Style(s.Width(s.Fill), s.Height(40), s.Align(s.Center)).Children(func() {
			ui.DynamicOn(sidSig.Get, func(sid string) {
				ctrl.BuildChatTitleControlForPane(sid, nil)
			})
		})
	}, 420, 60)
	tt.SetLocale("zh-Hans")
	tt.Frame()

	// 首帧静止。
	if tt.Animating() {
		t.Fatalf("顶栏标题首帧挂载不应触发动画")
	}

	// 从新对话 "" 切入 s-1：触发轻柔换字动效并最终停钟。
	sidSig.Set("s-1")
	tt.Frame()
	if !tt.Animating() {
		t.Fatalf("从新对话切入历史会话应触发顶栏标题换字动效")
	}
	if !tt.HasText("会话一") {
		t.Fatalf("切入 s-1 后应立即可见标题「会话一」，texts=%q", tt.Texts())
	}
	for range 24 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if tt.Animating() {
		t.Fatalf("顶栏标题换字动效收敛后应 0fps 停钟")
	}

	// 从 s-1 切回新对话 ""：同样触发轻柔换字并收敛。
	sidSig.Set("")
	tt.Frame()
	if !tt.Animating() {
		t.Fatalf("从历史会话切回新对话应触发顶栏标题换字动效")
	}
	for range 24 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if tt.Animating() {
		t.Fatalf("切回新对话动效收敛后应 0fps 停钟")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在反应体内写信号 OwnedWrites=%v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在无依赖静态 Effect StaticEffects=%v", se)
	}
}
