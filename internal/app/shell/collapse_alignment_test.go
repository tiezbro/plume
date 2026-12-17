// collapse_alignment_test.go 回归校验对齐后的非虚拟化折叠容器（待办卡、文件交付卡更多文件、上下文记忆文件）的平滑展开收起、输入阻断与 ReduceMotion 行为。
package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func TestTodoCardSmoothCollapseExpandAndReduceMotion(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	h.app.Sessions = []session.Summary{sess}

	todoDet, _ := json.Marshal(workflow.TodoDetails{
		Todos: []workflow.TodoItem{
			{ID: "1", Content: "完成设计文档", Status: workflow.TodoCompleted},
			{ID: "2", Content: "实现核心逻辑", Status: workflow.TodoInProgress},
		},
	})
	h.app.Views[sess.ID] = &state.SessionView{
		Id: sess.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "帮我规划任务", Done: true},
			{
				Id: 2, Seq: 1, Text: "已生成待办。", Done: true,
				ToolCalls: []*state.ToolCallEntry{
					{Id: "tc-todo", Name: "todo_write", Done: true, Details: todoDet},
				},
			},
		},
	}
	h.app.CurrentID = sess.ID
	h.notifyAll()
	h.settle()

	// 执行态计划卡默认展开清爽直呈全部步骤，支持顶栏一键收起/展开，且默认绝不自动弹右侧栏。
	if !h.tester.HasText("完成设计文档") || !h.tester.HasText("实现核心逻辑") || !h.tester.HasText("1/2") {
		t.Fatalf("非 Draft 态待办卡应默认展开直呈步骤列表与进度，画面=%q", h.tester.Texts())
	}
	if _, ok := h.tester.AccessByRole(ui.RoleButton, "收起计划"); !ok {
		t.Fatalf("执行态计划卡应提供顶栏折叠开关，画面=%q", h.tester.Texts())
	}
	if h.tester.HasText("停在第 2 步") {
		t.Fatalf("执行态计划卡不应再渲染已取消的底部状态栏，画面=%q", h.tester.Texts())
	}
	if _, ok := h.findPanelTab(state.PanelPlan); h.app.panelCtrl.IsPanelOpen() || ok {
		t.Fatal("初始挂载执行态待办卡绝不应自动打开右侧计划栏")
	}

	// 验证一键收起与再次展开状态记忆。
	if err := h.tester.Click("收起计划"); err != nil {
		t.Fatalf("点击收起计划失败: %v", err)
	}
	h.tester.Advance(320 * time.Millisecond)
	h.settle()
	if h.app.AgentRuntime.Workflow.TodoOpen[sess.ID] {
		t.Fatal("点击收起计划后 TodoOpen[sid] 应置为 false")
	}
	if err := h.tester.Click("展开计划"); err != nil {
		t.Fatalf("点击展开计划失败: %v", err)
	}
	h.tester.Advance(320 * time.Millisecond)
	h.settle()
	if !h.app.AgentRuntime.Workflow.TodoOpen[sess.ID] {
		t.Fatal("点击展开计划后 TodoOpen[sid] 应恢复为 true")
	}

	// 正常动效下全部完成：55ms 途中平滑退场中，320ms 后彻底消失。
	doneDet, _ := json.Marshal(workflow.TodoDetails{
		Todos: []workflow.TodoItem{
			{ID: "1", Content: "完成设计文档", Status: workflow.TodoCompleted},
			{ID: "2", Content: "实现核心逻辑", Status: workflow.TodoCompleted},
		},
	})
	h.app.Views[sess.ID].Messages[1].ToolCalls[0].Details = doneDet
	h.notifyAll()
	h.tester.Frame()
	h.tester.Advance(55 * time.Millisecond)
	h.tester.Frame()
	if !h.tester.HasText("完成设计文档") {
		t.Fatal("计划全部完成 55ms 途中应处于平滑退场动画中")
	}
	h.tester.Advance(300 * time.Millisecond)
	h.tester.Frame()
	if h.tester.HasText("完成设计文档") {
		t.Fatal("计划全部完成 355ms 后应彻底退场卸载")
	}

	// ReduceMotion=on 时：重开待办单帧直呈、用户主动点击顶栏「详情」打开右侧计划面板、再完结单帧消失。
	h.app.Prefs.ReduceMotion = "on"
	h.app.Views[sess.ID].Messages[1].ToolCalls[0].Details = todoDet
	h.notifyAll()
	h.tester.Frame()
	if !h.tester.HasText("完成设计文档") {
		t.Fatal("ReduceMotion=on 时待办卡应单帧直呈")
	}
	h.app.Views[sess.ID].Messages[1].ToolCalls[0].Details = doneDet
	h.notifyAll()
	h.tester.Frame()
	if h.tester.HasText("完成设计文档") {
		t.Fatal("ReduceMotion=on 时全部完成应单帧退场卸载")
	}

	// 重新展示未完成待办，验证主动点击顶栏「详情」精准打开右侧 panel/plan。
	h.app.Views[sess.ID].Messages[1].ToolCalls[0].Details = todoDet
	h.notifyAll()
	h.tester.Frame()
	if err := h.tester.Click("详情"); err != nil {
		t.Fatalf("点击待办卡顶栏详情入口失败: %v", err)
	}
	h.settle()
	if _, ok := h.findPanelTab(state.PanelPlan); !h.app.panelCtrl.IsPanelOpen() || !ok {
		t.Fatal("主动点击待办卡顶栏详情应打开右侧计划面板")
	}
}

func TestDeliveryCardExpandFooterSmoothCollapseAndInertOnClose(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	cwd := t.TempDir()

	sess, err := h.app.RT.Data.Store.Create(context.Background())
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	sess.CWD = cwd
	sess.Title = "多文件交付测试"
	h.app.Sessions = []session.Summary{sess}

	mgr := h.app.AgentRuntime.Workflow.FileChanges
	toolCalls := make([]*state.ToolCallEntry, 0, 7)
	for i := 1; i <= 7; i++ {
		relPath := fmt.Sprintf("pkg/file%d.go", i)
		absPath := filepath.Join(cwd, relPath)
		if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(absPath, []byte("package pkg\n"), 0o644); err != nil {
			t.Fatalf("write before: %v", err)
		}
		rel, beforePtr, beforeStat, warn, err := mgr.CaptureBeforeToolWrite(absPath, "")
		if err != nil {
			t.Fatalf("capture before: %v", err)
		}
		after := fmt.Sprintf("package pkg\n// change %d\n", i)
		if err := os.WriteFile(absPath, []byte(after), 0o644); err != nil {
			rel()
			t.Fatalf("write after: %v", err)
		}
		ref := mgr.RecordAfterToolWrite(sess.ID, cwd, absPath, beforePtr, beforeStat, after, warn)
		rel()
		toolCalls = append(toolCalls, &state.ToolCallEntry{
			Id: fmt.Sprintf("call-%d", i), Name: "write", Done: true, Changes: ref,
		})
	}

	view := &state.SessionView{
		Id: sess.ID,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "修改七个文件", Done: true},
			{Id: 2, Seq: 1, Done: true, ToolCalls: toolCalls},
			{Id: 3, Seq: 2, Text: "已修改 7 个文件。", Done: true},
		},
	}
	h.app.Views[sess.ID] = view
	h.app.CurrentID = sess.ID
	h.notifyAll()
	h.settle()
	h.applyUntil("等待 7 文件交付卡异步摘要加载", func() bool {
		if h.app.AgentRuntime.Workflow.Delivery == nil {
			return false
		}
		for _, e := range h.app.AgentRuntime.Workflow.Delivery.Entries {
			if e != nil && len(e.Summary.Files) == 7 && e.PendingSig == "" {
				return true
			}
		}
		return false
	})
	h.settle()

	m := locales.In("zh")
	titleText := m.DeliveryCardTitle(7)
	expandText := m.DeliveryShowMoreFiles(2)
	collapseText := m.DeliveryCollapseFiles()
	titleRect, ok := h.tester.Find(titleText)
	if !ok {
		t.Fatalf("找不到交付卡顶栏标题 %q，画面=%q", titleText, h.tester.Texts())
	}
	if h.tester.HasText(expandText) {
		t.Fatalf("默认收起态不应渲染二级展开栏，画面=%q", h.tester.Texts())
	}
	if h.tester.HasText("file1.go") || h.tester.HasText("file7.go") {
		t.Fatal("默认收起态不应显示任何文件行")
	}

	// 沿卡片左边框向下扫描实绘底缘，验证整块文件列表的平滑高度展开与回落。
	measureCardBottom := func() int {
		img := h.tester.Image()
		b := img.Bounds()
		bg := img.RGBAAt(max(0, int(titleRect.X)-24), int(titleRect.Y+titleRect.H/2))
		diffPx := func(x, y int) bool {
			px := img.RGBAAt(x, y)
			dr := int(px.R) - int(bg.R)
			dg := int(px.G) - int(bg.G)
			db := int(px.B) - int(bg.B)
			if dr < 0 {
				dr = -dr
			}
			if dg < 0 {
				dg = -dg
			}
			if db < 0 {
				db = -db
			}
			return max(dr, max(dg, db)) > 4
		}
		borderX := -1
		scanY := int(titleRect.Y + titleRect.H/2)
		for x := max(b.Min.X, int(titleRect.X)-24); x < int(titleRect.X); x++ {
			if diffPx(x, scanY) {
				borderX = x
				break
			}
		}
		if borderX < 0 {
			return -1
		}
		bottomY := scanY
		for y := scanY; y < b.Max.Y-2; y++ {
			if diffPx(borderX, y) || diffPx(borderX+1, y) {
				bottomY = y
			} else if y > bottomY+8 {
				break
			}
		}
		return bottomY
	}
	bottomClosed := measureCardBottom()
	if bottomClosed <= 0 {
		t.Fatalf("无法定位收起态交付卡左边框，titleRect=%+v", titleRect)
	}

	// 1. 第一级展开：点击顶栏标题后 55ms 处于平滑展开中段，355ms 后露出前 5 个文件与「展开其余 2 个文件」。
	if err := h.tester.Click(titleText); err != nil {
		t.Fatalf("点击交付卡顶栏展开失败: %v", err)
	}
	h.tester.MoveTo(ui.Point{X: 2, Y: 2})
	h.tester.Advance(55 * time.Millisecond)
	h.tester.Frame()
	bottomMid := measureCardBottom()
	h.tester.Advance(300 * time.Millisecond)
	h.tester.Frame()
	bottomOpen5 := measureCardBottom()
	if !(bottomMid > bottomClosed+4 && bottomMid < bottomOpen5-4) {
		t.Fatalf("一级展开 55ms 时交付卡底缘应平滑下移：closed=%d mid=%d open5=%d", bottomClosed, bottomMid, bottomOpen5)
	}
	if !h.tester.HasText("file1.go") || !h.tester.HasText("file5.go") {
		t.Fatalf("一级展开落定后应显示前 5 个文件，画面=%q", h.tester.Texts())
	}
	if h.tester.HasText("file6.go") || h.tester.HasText("file7.go") {
		t.Fatalf("超过 5 个文件时一级展开默认应折叠第 6/7 个文件，画面=%q", h.tester.Texts())
	}
	footClosed, ok := h.tester.Find(expandText)
	if !ok {
		t.Fatalf("找不到二级展开按钮 %q，画面=%q", expandText, h.tester.Texts())
	}

	// 2. 第二级展开与收起：点击「展开其余 2 个文件」平滑下移并露出 file7.go；收起途中 IgnoreInput 生效。
	if err := h.tester.Click(expandText); err != nil {
		t.Fatalf("点击展开其余文件失败: %v", err)
	}
	h.tester.MoveTo(ui.Point{X: 2, Y: 2})
	h.tester.Advance(55 * time.Millisecond)
	h.tester.Frame()
	footMid, ok := h.tester.Find(collapseText)
	if !ok {
		t.Fatalf("二级展开中找不到底部按钮 %q", collapseText)
	}
	h.tester.Advance(300 * time.Millisecond)
	h.tester.Frame()
	footOpen, ok := h.tester.Find(collapseText)
	if !ok {
		t.Fatalf("二级展开落定找不到底部按钮 %q", collapseText)
	}
	if !(footMid.Y > footClosed.Y+2 && footMid.Y < footOpen.Y-2) {
		t.Fatalf("二级展开 55ms 时底部按钮应平滑下移：closed=%.1f mid=%.1f open=%.1f", footClosed.Y, footMid.Y, footOpen.Y)
	}
	if !h.tester.HasText("file7.go") {
		t.Fatal("二级展开落定后应显示 file7.go")
	}

	if err := h.tester.Click(collapseText); err != nil {
		t.Fatalf("点击二级收起失败: %v", err)
	}
	h.tester.Advance(55 * time.Millisecond)
	h.tester.Frame()
	if !h.tester.HasText("file7.go") {
		t.Fatal("二级收起 55ms 途中多余文件不应瞬间消失")
	}
	_ = h.tester.Click("file7.go")
	h.tester.Frame()
	if h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("二级收起动画途中多余文件行不应接收点击并打开审核面板")
	}
	h.tester.Advance(300 * time.Millisecond)
	h.tester.Frame()
	if h.tester.HasText("file7.go") {
		t.Fatal("二级收起 355ms 后多余文件应彻底卸载")
	}
	footFinal, _ := h.tester.Find(expandText)
	if math.Abs(float64(footFinal.Y-footClosed.Y)) > 1 {
		t.Fatalf("二级收起落定后底部按钮应回到前 5 行下方：got=%.1f want=%.1f", footFinal.Y, footClosed.Y)
	}

	// 3. 第一级收起：再次点击顶栏标题，55ms 时 file5.go 仍在平滑收缩中且点击不打开审核面板（IgnoreInput 生效）。
	if err := h.tester.Click(titleText); err != nil {
		t.Fatalf("点击交付卡顶栏收起失败: %v", err)
	}
	h.tester.Advance(55 * time.Millisecond)
	h.tester.Frame()
	if !h.tester.HasText("file5.go") {
		t.Fatal("一级收起 55ms 途中文件列表不应瞬间消失")
	}
	_ = h.tester.Click("file5.go")
	h.tester.Frame()
	if h.app.panelCtrl.IsPanelOpen() {
		t.Fatal("一级收起动画途中文件行不应接收点击并打开审核面板")
	}
	h.tester.Advance(300 * time.Millisecond)
	h.tester.Frame()
	if h.tester.HasText("file1.go") || h.tester.HasText("file5.go") {
		t.Fatal("一级收起 355ms 后全部文件应彻底卸载")
	}
	bottomFinal := measureCardBottom()
	if math.Abs(float64(bottomFinal-bottomClosed)) > 2 {
		t.Fatalf("一级收起落定后卡片底缘应回到初始单行高度：got=%d want=%d", bottomFinal, bottomClosed)
	}

	// 4. ReduceMotion=on 时点击顶栏与二级展开均单帧瞬开与单帧瞬收。
	h.app.Prefs.ReduceMotion = "on"
	h.notifyAll()
	h.tester.Frame()
	if err := h.tester.Click(titleText); err != nil {
		t.Fatalf("ReduceMotion 下一级展开失败: %v", err)
	}
	h.tester.Frame()
	if !h.tester.HasText("file5.go") || h.tester.HasText("file7.go") {
		t.Fatal("ReduceMotion=on 时点击顶栏应单帧直呈前 5 个文件")
	}
	if err := h.tester.Click(expandText); err != nil {
		t.Fatalf("ReduceMotion 下二级展开失败: %v", err)
	}
	h.tester.Frame()
	if !h.tester.HasText("file7.go") {
		t.Fatal("ReduceMotion=on 时点击二级展开应单帧直呈全部 7 个文件")
	}
	if err := h.tester.Click(titleText); err != nil {
		t.Fatalf("ReduceMotion 下一级收起失败: %v", err)
	}
	h.tester.Frame()
	if h.tester.HasText("file1.go") || h.tester.HasText("file7.go") {
		t.Fatal("ReduceMotion=on 时再次点击顶栏应单帧收起全部文件")
	}
}

func TestContextPopoverHoverSpotlightCrossHighlight(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	s, err := h.store.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	view := &state.SessionView{
		Id:            s.ID,
		GroupExpanded: map[string]bool{},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "分析上下文", Done: true, CreatedAt: now},
			{
				Id: 2, Seq: 1, Mine: false, Text: "完成。", Done: true,
				CreatedAt: now, FinishedAt: now,
				Usage: &llm.Usage{Input: 3100, Output: 0, CacheRead: 481700, Total: 484800},
			},
		},
		ContextEstimate: &session.ContextEstimate{
			Messages:     449300,
			Tools:        13500,
			Conventions:  9000,
			Skills:       3700,
			SystemPrompt: 3600,
		},
	}
	h.app.Views[s.ID] = view
	h.app.CurrentID = s.ID
	h.app.Models = []state.ComposerModel{
		{Id: "magpie/big", ProviderID: "magpie", ModelID: "big", Name: "Big", ContextTokens: 512_000},
	}
	h.app.ModelIdx = 0
	h.notifyAll()
	h.settle()
	h.app.ActivePaneScope().ContextOpen = true
	h.notifyAll()
	for range 25 {
		h.tester.Advance(20 * time.Millisecond)
		h.tester.Frame()
	}
	h.settle()

	m := locales.In("zh")
	msgRect, ok1 := h.tester.Find(m.ContextSegMessages())
	rulesRect, ok2 := h.tester.Find(m.ContextSegMemoryFiles())
	cacheRect, ok3 := h.tester.Find(m.ContextCacheReuse())
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("找不到图例行：ok=%v/%v/%v，画面=%q", ok1, ok2, ok3, h.tester.Texts())
	}
	if h.tester.HasText(m.ContextMemoryFileCount(1)) {
		t.Fatalf("上下文弹层不应再显示多余的记忆文件折叠子行，画面=%q", h.tester.Texts())
	}

	avgRectDiff := func(a, b []uint8) float64 {
		if len(a) == 0 || len(a) != len(b) {
			return 0
		}
		var sum float64
		for i := range a {
			d := int(a[i]) - int(b[i])
			if d < 0 {
				d = -d
			}
			sum += float64(d)
		}
		return sum / float64(len(a))
	}
	sampleRegion := func(x, y, w, hh int) []uint8 {
		img := h.tester.Image()
		var out []uint8
		for yy := y; yy < y+hh; yy++ {
			for xx := x; xx < x+w; xx++ {
				px := img.RGBAAt(xx, yy)
				out = append(out, px.R, px.G, px.B)
			}
		}
		return out
	}

	// 1. 记录静息态像素，再悬停「规则」行并等待平滑过渡收敛：同区「对话消息」应明显变暗，下方缓存区保持不变。
	restMsgPx := sampleRegion(int(msgRect.X), int(msgRect.Y), int(msgRect.W), int(msgRect.H))
	restCachePx := sampleRegion(int(cacheRect.X), int(cacheRect.Y), int(cacheRect.W), int(cacheRect.H))

	h.tester.MoveTo(ui.Point{X: rulesRect.X + rulesRect.W/2, Y: rulesRect.Y + rulesRect.H/2})
	h.tester.Advance(240 * time.Millisecond)
	h.settle()

	hoverMsgPx := sampleRegion(int(msgRect.X), int(msgRect.Y), int(msgRect.W), int(msgRect.H))
	hoverCachePx := sampleRegion(int(cacheRect.X), int(cacheRect.Y), int(cacheRect.W), int(cacheRect.H))

	if diff := avgRectDiff(restMsgPx, hoverMsgPx); diff < 8 {
		t.Fatalf("悬停「规则」时同区非聚焦行「对话消息」应明显压暗（像素差=%.2f）", diff)
	}
	if diff := avgRectDiff(restCachePx, hoverCachePx); diff > 1.5 {
		t.Fatalf("悬停上方分段行时下方缓存复用区焦点应独立不受压暗（像素差=%.2f）", diff)
	}

	// 2. 移出浮层后应恢复静息态像素。
	h.tester.MoveTo(ui.Point{X: 2, Y: 2})
	h.tester.Advance(240 * time.Millisecond)
	h.settle()
	resetMsgPx := sampleRegion(int(msgRect.X), int(msgRect.Y), int(msgRect.W), int(msgRect.H))
	if diff := avgRectDiff(restMsgPx, resetMsgPx); diff > 1.5 {
		t.Fatalf("移出悬停后「对话消息」应恢复静息态亮度（像素差=%.2f）", diff)
	}
}

func TestContextPopoverMemoryFilesLongPathNoOverlap(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	s, err := h.store.Create(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	longPath := "/workspace/Documents/plume-project/very-deep-subdirectory/plume/AGENTS.md"
	shortPath := "CLAUDE.md"
	view := &state.SessionView{
		Id:            s.ID,
		GroupExpanded: map[string]bool{},
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Text: "检查规则文件", Done: true, CreatedAt: now},
			{
				Id: 2, Seq: 1, Mine: false, Text: "完成。", Done: true,
				CreatedAt: now, FinishedAt: now,
				Usage: &llm.Usage{Input: 1200, Output: 0, CacheRead: 9800, Total: 11000},
			},
		},
		ContextEstimate: &session.ContextEstimate{
			Messages:     3200,
			Conventions:  7800,
			SystemPrompt: 1200,
			MemoryFiles: []session.MemoryFileToken{
				{Path: longPath, Tokens: 4600},
				{Path: shortPath, Tokens: 3200},
			},
		},
	}
	h.app.Views[s.ID] = view
	h.app.CurrentID = s.ID
	h.app.Models = []state.ComposerModel{
		{Id: "magpie/big", ProviderID: "magpie", ModelID: "big", Name: "Big", ContextTokens: 512_000},
	}
	h.app.ModelIdx = 0
	h.notifyAll()
	h.settle()

	h.app.ActivePaneScope().ContextOpen = true
	h.notifyAll()
	for range 25 {
		h.tester.Advance(20 * time.Millisecond)
		h.tester.Frame()
	}
	h.settle()

	m := locales.In("zh")
	rulesRect, ok := h.tester.Find(m.ContextSegMemoryFiles())
	if !ok {
		t.Fatalf("找不到「规则」分段行，画面=%q", h.tester.Texts())
	}
	// 点击「规则」行展开记忆文件列表，随后移出指针以在无 hover 底色下采样真渲染像素。
	h.tester.ClickAt(ui.Point{X: rulesRect.X + rulesRect.W/2, Y: rulesRect.Y + rulesRect.H/2})
	h.tester.MoveTo(ui.Point{X: 2, Y: 2})
	for range 25 {
		h.tester.Advance(20 * time.Millisecond)
		h.tester.Frame()
	}
	h.settle()

	longRect, okLong := h.tester.Find(longPath)
	longTokRect, okLongTok := h.tester.Find("4.6k")
	shortTokRect, okShortTok := h.tester.Find("3.2k")
	pctRect, okPct := h.tester.Find("1.5%")
	if !okLong || !okLongTok || !okShortTok || !okPct {
		t.Fatalf("找不到展开后的规则明细元素：long=%v longTok=%v shortTok=%v pct=%v，画面=%q",
			okLong, okLongTok, okShortTok, okPct, h.tester.Texts())
	}

	if longRect.X+longRect.W+2 > longTokRect.X {
		t.Errorf("长路径框不应与右侧 token 框重叠：long=%+v tok=%+v", longRect, longTokRect)
	}
	// 1. 右侧 token 文本不得被超长路径挤压变窄。
	if diff := math.Abs(float64(longTokRect.W - shortTokRect.W)); diff > 1.0 {
		t.Errorf("长路径行右侧 token 宽度不应被压缩：longTokW=%.2f shortTokW=%.2f", longTokRect.W, shortTokRect.W)
	}
	// 2. 子行右侧 token 右边缘应与父行百分比右边缘对齐。
	longTokRight := longTokRect.X + longTokRect.W
	pctRight := pctRect.X + pctRect.W
	if diff := math.Abs(float64(longTokRight - pctRight)); diff > 1.5 {
		t.Errorf("规则明细右侧 token 应与父行右边缘对齐：tokRight=%.2f pctRight=%.2f", longTokRight, pctRight)
	}

	// 3. 真渲染像素校验：两段文字均已绘出，且两者间隙带内不得出现路径字形溢出像素。
	img := h.tester.Image()
	bgX := max(0, int(math.Floor(float64(longRect.X)))-8)
	bgY := int(math.Floor(float64(longRect.Y + longRect.H/2)))
	bg := img.RGBAAt(bgX, bgY)
	maxChanDiff := func(x, y int) int {
		px := img.RGBAAt(x, y)
		dr := int(px.R) - int(bg.R)
		if dr < 0 {
			dr = -dr
		}
		dg := int(px.G) - int(bg.G)
		if dg < 0 {
			dg = -dg
		}
		db := int(px.B) - int(bg.B)
		if db < 0 {
			db = -db
		}
		return max(dr, max(dg, db))
	}
	regionPeakDiff := func(x0, y0, x1, y1 int) int {
		peak := 0
		for y := y0; y <= y1; y++ {
			for x := x0; x <= x1; x++ {
				if d := maxChanDiff(x, y); d > peak {
					peak = d
				}
			}
		}
		return peak
	}

	y0 := int(math.Floor(float64(longRect.Y)))
	y1 := int(math.Ceil(float64(longRect.Y + longRect.H)))
	if peak := regionPeakDiff(int(longRect.X), y0, int(longRect.X+longRect.W)-1, y1); peak < 25 {
		t.Fatalf("正向校验失败：左侧路径区域未检测到前景文字像素（peak=%d）", peak)
	}
	if peak := regionPeakDiff(int(longTokRect.X), y0, int(longTokRect.X+longTokRect.W)-1, y1); peak < 25 {
		t.Fatalf("正向校验失败：右侧 token 区域未检测到前景文字像素（peak=%d）", peak)
	}
	gapX0 := int(math.Ceil(float64(longRect.X+longRect.W))) + 1
	gapX1 := int(math.Floor(float64(longTokRect.X))) - 1
	if gapX1 < gapX0 {
		t.Fatalf("路径与右侧 token 之间缺少可见间隙：gap=[%d,%d] long=%+v tok=%+v", gapX0, gapX1, longRect, longTokRect)
	}
	if peak := regionPeakDiff(gapX0, y0, gapX1, y1); peak > 4 {
		t.Fatalf("路径文字向右溢出进入与 token 之间的间隙带（peak=%d, gap=[%d,%d], long=%+v, tok=%+v）",
			peak, gapX0, gapX1, longRect, longTokRect)
	}
}
