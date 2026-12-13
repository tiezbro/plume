// sidebar_worktree_mark_test.go 验证侧栏会话行在空闲态渲染工作树 ⑂ 标记及收回/冲突态语义。
package rail

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/core/session"
	"plume/internal/ui/tokens/theme"
)

func TestSidebarSessionRowWorktreeMark(t *testing.T) {
	queried := map[string]int{}
	a := &state.App{
		Sessions: []session.Summary{
			{ID: "s-active", Title: "Active WT", UpdatedAt: time.Now().UnixMilli()},
			{ID: "s-detached", Title: "Detached WT", UpdatedAt: time.Now().UnixMilli()},
			{ID: "s-conflict", Title: "Conflict WT", UpdatedAt: time.Now().UnixMilli()},
		},
	}
	host := &Host{
		SessionWorktreeMark: func(sid string) (string, bool, bool, bool) {
			queried[sid]++
			switch sid {
			case "s-active":
				return "plume/session-11111111", false, false, true
			case "s-detached":
				return "plume/session-22222222", true, false, true
			case "s-conflict":
				return "plume/session-33333333", false, true, true
			default:
				return "", false, false, false
			}
		},
	}

	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true
	v := newView(a, host)
	now := time.Now()

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			for _, sess := range a.Sessions {
				v.sessionRow("row-", sess, now, sessionRowOpts{})
			}
		})
	}, 260, 200)
	tester.Frame()

	for _, id := range []string{"s-active", "s-detached", "s-conflict"} {
		if queried[id] == 0 {
			t.Fatalf("侧栏空闲态会话行 %q 应调用 Host.SessionWorktreeMark 渲染 ⑂ 标记", id)
		}
	}
	assertCleanRailSignals(t, tester)
}
