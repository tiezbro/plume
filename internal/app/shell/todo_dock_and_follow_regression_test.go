package shell

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/session"
)

// TestDockedTodoLiveProgressAndTranscriptInsertStaysAtEnd 防回归验证：
//  1. 宽屏右侧停靠栏 BuildDockedTodoCardForPane 在同会话 visible 恒为 true 期间，
//     0/5 -> 1/5 -> 2/5 -> 5/5 每一步推进都必须实时刷新（不得因 stateMemo 等值去重冻结直到全完成才瞬跳）；
//  2. 贴底溢出对话流插入新工具组与尾槽时，延迟到 c.Post 执行 ScrollToEnd，
//     不得读取旧列表长度导致首帧倒退并永久解绑 FollowEnd；
//  3. 用户主动向上滚离底部后，再追加新工具消息绝不得被反拉回底。
func TestDockedTodoLiveProgressAndTranscriptInsertStaysAtEnd(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.Theme = string(mygo.ThemeLight)
	h.tester.SetDark(false)
	h.tester.Resize(1360, 580)
	h.app.SidebarOpen = true
	h.setPanelOpen(false)

	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	sess.Title = "随机生成待办清单测试"
	h.app.Sessions = []session.Summary{sess}

	t0 := time.Now().Add(-90 * time.Second)
	d1, _ := json.Marshal(workflow.TodoDetails{Todos: []workflow.TodoItem{
		{ID: "a1", Content: "回复合作方邮件", Status: workflow.TodoSkipped},
		{ID: "a2", Content: "整理本周会议纪要", Status: workflow.TodoSkipped},
		{ID: "a3", Content: "评审前端代码改动", Status: workflow.TodoSkipped},
		{ID: "a4", Content: "准备周五例会材料", Status: workflow.TodoSkipped},
	}})
	view := &state.SessionView{
		Id: sess.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "随便生成个todolist，我测试下", Done: true, CreatedAt: t0},
			{
				Id: 2, Seq: 1, Done: true, CreatedAt: t0.Add(time.Second),
				Text: "测试用 todolist 已建好，4 个条目：\n\n1. 回复合作方邮件（进行中）\n2. 整理本周会议纪要\n3. 评审前端代码改动\n4. 准备周五例会材料\n\n可以在右侧面板看到进度。",
				ToolCalls: []*state.ToolCallEntry{
					{Id: "tc-a1", Name: "todo_write", Done: true, Details: d1},
				},
			},
		},
	}
	h.app.Views[sess.ID] = view
	h.app.CurrentID = sess.ID
	h.notifyAll()
	h.settle()

	cp := h.app.ActivePane()
	vp := h.app.TranscriptViewportFor(cp, view)
	shotDir := os.Getenv("PLUME_VERIFY_DIR")
	maybeShot := func(name string) {
		if shotDir == "" {
			return
		}
		_ = os.MkdirAll(shotDir, 0o755)
		if err := writeSnapshotPNG(filepath.Join(shotDir, name), h.tester.Image()); err != nil {
			t.Fatal(err)
		}
	}
	stepFrames := func(n int) {
		for range n {
			h.tester.Advance(16 * time.Millisecond)
			h.tester.Frame()
		}
	}
	assertAtEnd := func(tag string, allowGlide bool) {
		t.Helper()
		if !vp.ListEl.AtEnd() {
			t.Fatalf("[%s] 列表意外脱底：y=%.1f maxY=%.1f atEnd=false", tag, vp.ScrollState.Y(), vp.ScrollState.MaxY())
		}
		dist := vp.ScrollState.MaxY() - vp.ScrollState.Y()
		if !allowGlide && dist > 1.0 {
			t.Fatalf("[%s] 列表未吸底：y=%.1f maxY=%.1f dist=%.1f", tag, vp.ScrollState.Y(), vp.ScrollState.MaxY(), dist)
		}
	}

	_, cancel := context.WithCancel(context.Background())
	defer cancel()
	view.Cancel = cancel
	view.Messages = append(view.Messages,
		&state.ChatMessage{Id: 3, Seq: 2, Mine: true, Text: "生成五个todolist，每隔5秒完成一个。", Done: true, CreatedAt: t0.Add(75 * time.Second)},
		&state.ChatMessage{Id: 4, Seq: 3, Done: false, Text: "好，我来生成 5 个条目，然后每隔 5 秒逐个推进状态，你盯着右侧面板看效果。", CreatedAt: t0.Add(76 * time.Second)},
	)
	vp.ResetToLatest()
	h.notifyAll()
	stepFrames(25)
	if vp.ScrollState.MaxY() <= 10 {
		t.Fatalf("第二轮后内容应溢出以覆盖跟底路径，maxY=%.1f", vp.ScrollState.MaxY())
	}
	assertAtEnd("send-reply", false)
	baseY := vp.ScrollState.Y()

	makeTodo := func(doneCnt, activeIdx int) []byte {
		names := []string{"任务一：安装环境依赖", "任务二：初始化数据库", "任务三：导入示例数据", "任务四：启动服务", "任务五：验证页面访问"}
		items := make([]workflow.TodoItem, 5)
		for i := range 5 {
			st := workflow.TodoPending
			if i < doneCnt {
				st = workflow.TodoCompleted
			} else if i == activeIdx {
				st = workflow.TodoInProgress
			}
			items[i] = workflow.TodoItem{ID: string(rune('1' + i)), Content: names[i], Status: st}
		}
		b, _ := json.Marshal(workflow.TodoDetails{Goal: "生成五个todolist", Todos: items})
		return b
	}

	// 插入 todo_write (0/5)：首帧不得倒退，全程保持 AtEnd=true。
	det0 := makeTodo(0, 0)
	view.Messages[3].ToolCalls = append(view.Messages[3].ToolCalls,
		&state.ToolCallEntry{Id: "tw-0", Name: "todo_write", Done: true, Details: det0, StartedAt: t0.Add(77 * time.Second), FinishedAt: t0.Add(77 * time.Second)},
	)
	h.app.AgentRuntime.Workflow.Plans.SyncFromToolDone(sess.ID, "qwen4", "todo_write", det0, nil)
	h.notifyAll()
	h.tester.Advance(16 * time.Millisecond)
	h.tester.Frame()
	if vp.ScrollState.Y() < baseY-2 {
		t.Fatalf("插入 todo_write 首帧出现向上倒退：before=%.1f after=%.1f", baseY, vp.ScrollState.Y())
	}
	assertAtEnd("todo-0of5-f0", true)
	stepFrames(25)
	assertAtEnd("todo-0of5-settled", false)
	if !h.tester.HasText("0/5") {
		t.Fatalf("右侧停靠待办应显示 0/5，texts=%q", h.tester.Texts())
	}
	maybeShot("01_todo_0of5_at_end.png")

	// 插入 bash + 推进 1/5：必须实时刷新为 1/5 且继续吸底。
	det1 := makeTodo(1, 1)
	view.Messages[3].ToolCalls = append(view.Messages[3].ToolCalls,
		&state.ToolCallEntry{Id: "b-1", Name: "bash", Done: true, Input: json.RawMessage(`{"command":"sleep 5"}`), StartedAt: t0.Add(78 * time.Second), FinishedAt: t0.Add(83 * time.Second)},
	)
	view.Messages = append(view.Messages, &state.ChatMessage{
		Id: 5, Seq: 4, Done: false, CreatedAt: t0.Add(83 * time.Second),
		ToolCalls: []*state.ToolCallEntry{
			{Id: "tw-1", Name: "todo_write", Done: true, Details: det1, StartedAt: t0.Add(83 * time.Second), FinishedAt: t0.Add(83 * time.Second)},
			{Id: "b-2", Name: "bash", Done: false, Input: json.RawMessage(`{"command":"sleep 5"}`), StartedAt: t0.Add(84 * time.Second)},
		},
	})
	h.app.AgentRuntime.Workflow.Plans.SyncFromToolDone(sess.ID, "qwen4", "todo_write", det1, nil)
	h.notifyAll()
	stepFrames(25)
	assertAtEnd("todo-1of5-settled", false)
	if !h.tester.HasText("1/5") || h.tester.HasText("0/5") {
		t.Fatalf("右侧停靠待办应实时更新为 1/5（不得冻结在 0/5），texts=%q", h.tester.Texts())
	}
	maybeShot("02_todo_1of5_at_end.png")

	// 推进 2/5：必须实时刷新为 2/5 且继续吸底。
	det2 := makeTodo(2, 2)
	view.Messages[4].ToolCalls[1].Done = true
	view.Messages = append(view.Messages, &state.ChatMessage{
		Id: 6, Seq: 5, Done: false, CreatedAt: t0.Add(89 * time.Second),
		ToolCalls: []*state.ToolCallEntry{
			{Id: "tw-2", Name: "todo_write", Done: true, Details: det2, StartedAt: t0.Add(89 * time.Second), FinishedAt: t0.Add(89 * time.Second)},
		},
	})
	h.app.AgentRuntime.Workflow.Plans.SyncFromToolDone(sess.ID, "qwen4", "todo_write", det2, nil)
	h.notifyAll()
	stepFrames(25)
	assertAtEnd("todo-2of5-settled", false)
	if !h.tester.HasText("2/5") {
		t.Fatalf("右侧停靠待办应实时更新为 2/5，texts=%q", h.tester.Texts())
	}
	maybeShot("03_todo_2of5_at_end.png")

	// 用户主动向上滚离底部后，再插入新工具不得被反拉回底。
	listRect := vp.ListEl.Bounds()
	mid := ui.Point{X: listRect.X + listRect.W/2, Y: listRect.Y + listRect.H/2}
	for range 4 {
		h.tester.Wheel(mid, 0, -120, false, 0)
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	awayY := vp.ScrollState.Y()
	if awayY >= vp.ScrollState.MaxY()-20 {
		t.Fatalf("向上滚轮应离开底部，y=%.1f maxY=%.1f", awayY, vp.ScrollState.MaxY())
	}
	view.Messages = append(view.Messages, &state.ChatMessage{
		Id: 7, Seq: 6, Done: false, Text: "第三步进行中说明。", CreatedAt: t0.Add(92 * time.Second),
	})
	h.notifyAll()
	stepFrames(15)
	if vp.ListEl.AtEnd() || vp.ScrollState.Y() > awayY+5 {
		t.Fatalf("用户上滚后插入新消息不得被反拉回底：awayY=%.1f nowY=%.1f maxY=%.1f atEnd=%v",
			awayY, vp.ScrollState.Y(), vp.ScrollState.MaxY(), vp.ListEl.AtEnd())
	}

	// 校验零 Untracked / OwnedWrites / StaticEffects。
	if u := h.tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取：%v", u)
	}
	if w := h.tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在反应体内写信号：%v", w)
	}
	if se := h.tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在无依赖静态 Effect：%v", se)
	}
}
