// chat_tools_live_output_test.go 回归验证运行中命令的实时输出区：限高不撑爆卡片、流式追加后仍稳定渲染。
package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/ui/tokens/theme"
)

func TestRunningBashLiveOutputCappedHeight(t *testing.T) {
	a := &state.App{}
	a.Prefs.ReduceMotion = "off"
	a.Composer.Panes.Primary = state.NewChatPane("primary", state.ModeFull)
	a.Composer.Panes.Primary.SessionID = "s-live-out"

	bashIn, _ := json.Marshal(map[string]any{"command": "pnpm test 2>&1 | tail -20", "description": "跑仓库测试"})
	tc := &state.ToolCallEntry{Id: "tc-live", Name: "bash", Input: bashIn, StartedAt: time.Now()}
	// 300 行输出远超限高：验证输出区被 MaxHeight 约束，不随内容无限撑高卡片。
	var buf strings.Builder
	buf.WriteString("HEAD-first-line\n")
	for i := 2; i < 300; i++ {
		buf.WriteString("line output\n")
	}
	buf.WriteString("TAIL-last-line\n")
	tc.LiveOutput = buf.String()
	tc.Expanded = true
	members := []state.ToolGroupMember{{Call: tc}}
	sv := &state.SessionView{Id: "s-live-out"}

	v := newView(a, nil)
	tester := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#339cff"), 0.5)
		theme.ApplyContextWithFont(p, "")
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Background(p.Shell)).Children(func() {
			v.buildToolGroupFor(sv, a.Composer.Panes.Primary, "grp-live", members, false)
		})
	}, 900, 760)

	for range 20 {
		tester.Advance(24 * time.Millisecond)
		tester.Frame()
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("实时输出区存在未跟踪信号读取：%v", u)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("实时输出区存在静态效果泄漏：%v", se)
	}

	// 限高几何断言：实时输出区的分区标题到「运行中 · 0s」计时行之间
	// 只有分隔线 + 限高滚动区（+ 少量外边距），不得随 300 行内容无限增长。
	lb := codeviewLabelsForLocale("zh-Hans")
	copyPill, ok := tester.Find(lb.Output)
	if !ok {
		t.Fatalf("未找到实时输出分区标题 %q，texts=%q", lb.Output, tester.Texts())
	}
	elapsed, ok := tester.Find("运行中 · 0s")
	if !ok {
		t.Fatalf("未找到运行计时行，texts=%q", tester.Texts())
	}
	band := elapsed.Y - (copyPill.Y + copyPill.H)
	if band > liveBoxMaxHeight+20 {
		t.Fatalf("实时输出区超高，未受 MaxHeight=%v 约束：标题到计时行间距 %.1f", liveBoxMaxHeight, band)
	}
	if band < 100 {
		t.Fatalf("实时输出区异常矮（%.1f），限高区应完整渲染内容窗口", band)
	}

	// 流式追加：运行中新增输出后布局保持稳定、无未跟踪读取。
	tc.AppendLiveOutput("TAIL2-newest-line\n")
	a.Signals.Notify(kit.DomainChat)
	for range 12 {
		tester.Advance(24 * time.Millisecond)
		tester.Frame()
	}
	if _, ok := tester.Find(lb.Output); !ok {
		t.Fatalf("流式追加后实时输出区不应消失，texts=%q", tester.Texts())
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("流式追加后出现未跟踪信号读取：%v", u)
	}
}
