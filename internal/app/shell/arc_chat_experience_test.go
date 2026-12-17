// arc_chat_experience_test.go 端到端真渲染回归验证 Arc 风格 AI 对话体验：
// Plume 品牌微动效徽标、可折叠思考行、工具胶囊 Pill、带语言顶栏代码块 Copy/Copied 反馈、赞/踩互斥与一键重试多版本 < 1 / 2 > 切换。
package shell

import (
	"encoding/json"
	"image/png"
	"math"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/appearancehost"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func saveArcCheckPNG(t *testing.T, dir, name string, tester *ui.Tester) {
	t.Helper()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tester.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestArcChatBrandThinkingToolPillCodeBlockAndVersions(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("PLUME_ARC_VISUAL_DIR"))
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ShowThinking = true
	h.app.SidebarOpen = false
	h.tester.Resize(1080, 760)

	// 1. 构造含思考过程、多工具连续聚合胶囊（web_search + web_fetch + read SQL）、全宽 SQL 代码块的完整回合。
	replyV1 := "大约需要 23 分钟。全表共 40,213,880 行，按每批 5,000 行约 8,043 批：\n\n- **每批耗时**：约 120 ms 更新加 50 ms 停顿让从库跟上\n- **总耗时**：8,043 × 170 ms ≈ 1,367 秒，约 23 分钟\n\n按主键区间分批推进，每批命中索引：\n\n```sql\nUPDATE orders o\nSET region = c.region\nFROM customers c\nWHERE c.id = o.customer_id\n  AND o.id >= $1 AND o.id < $1 + 5000\n  AND o.region IS NULL;\n```\n"
	webSearchIn, _ := json.Marshal(map[string]any{"query": "postgres 17 add not null without table scan"})
	webFetchIn, _ := json.Marshal(map[string]any{"url": "https://github.com/postgres/postgres/blob/master/doc/src/sgml/ref/alter_table.sgml"})
	toolIn, _ := json.Marshal(map[string]any{"path": "migrations/orders_backfill.sql"})
	s := seedTestSession(t, h, "Arc 对话体验核验", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "按每批 5,000 行回填 orders 表大约需要多久？"}}, Timestamp: time.Now().UnixMilli() - 4000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: replyV1}}, StopReason: llm.StopDone, Timestamp: time.Now().UnixMilli() - 1000},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载会话完成", func() bool {
		v := h.app.Views[s.ID]
		return v != nil && !v.Loading && len(v.Messages) == 2
	})

	v := h.app.Views[s.ID]
	asst := v.Messages[1]
	// 还原真实 Agent 多工具连续调用：web_search + web_fetch + read(.sql) 必须聚合为单颗彩色官方图标胶囊。
	step1 := &state.ChatMessage{
		Id:                 901,
		Seq:                1,
		Thinking:           "先估算表行数 40,213,880，按每批 5,000 行约 8,043 批；每批 120ms 加 50ms 停顿约 23 分钟。",
		ThinkingDurationMs: 2400,
		ToolCalls: []*state.ToolCallEntry{
			{
				Id:     "tc-web-1",
				Name:   "web_search",
				Input:  webSearchIn,
				Result: "https://www.postgresql.org/docs/17/sql-altertable.html\nhttps://github.com/postgres/postgres/issues/1\nhttps://forecast.weather.gov/MapClick.php",
				Done:   true,
			},
			{
				Id:     "tc-web-2",
				Name:   "web_fetch",
				Input:  webFetchIn,
				Result: "ALTER TABLE ADD CONSTRAINT ... NOT VALID",
				Done:   true,
			},
			{
				Id:     "tc-orders-1",
				Name:   "read",
				Input:  toolIn,
				Result: "SELECT count(*) FROM orders;\n-- 40,213,880 rows",
				Done:   true,
			},
		},
		Done: true,
	}
	asst.Seq = 2
	v.Messages = []*state.ChatMessage{v.Messages[0], step1, asst}
	v.TranscriptCacheValid = false
	h.app.AgentRuntime.Workflow.EnsureInit()
	h.app.AgentRuntime.Workflow.TodoOpen[v.UiKey()] = true
	h.notifyAll()
	h.settle()

	// 1a. 验证纯净 Plume 品牌徽标（无圆圈底）与思考头按钮并点击展开思考正文。
	if _, ok := h.tester.Find("Plume"); !ok {
		t.Fatalf("思考行左侧应渲染 Plume 品牌徽标，texts=%q", h.tester.Texts())
	}
	m := locales.In("zh-Hans")
	thinkLabel := m.ChatThinkingLabel(m.ChatThinkingDurationSec(2))
	if err := h.tester.Click(thinkLabel); err != nil {
		t.Fatalf("点击思考折叠行 %q 失败：%v (texts=%q)", thinkLabel, err, h.tester.Texts())
	}
	h.settle()
	if !h.tester.HasText("8,043") {
		t.Fatalf("展开思考行后应显示思考过程内容，texts=%q", h.tester.Texts())
	}

	// 1b. 验证 3 条跨类工具调用（web_search + web_fetch + read）聚合为单颗彩色官方图标胶囊，且带「4 个来源」。
	const aggregatedPill = "搜索网页，查看 1 个文件"
	pillRect, ok := h.tester.Find(aggregatedPill)
	if !ok {
		t.Fatalf("连续 web_search/web_fetch/read 工具应聚合为单颗胶囊 %q，texts=%q", aggregatedPill, h.tester.Texts())
	}
	if !h.tester.HasText("4 个来源") {
		t.Fatalf("聚合联网工具胶囊应显示去重来源计数「4 个来源」，texts=%q", h.tester.Texts())
	}
	// 验证整颗聚合胶囊内（左主彩色图标 + 右侧彩色官方图标聚合簇）渲染出了充足的真实多色彩色像素。
	imgLight := h.tester.Image()
	chromatic := 0
	for y := int(pillRect.Y); y < int(pillRect.Y+pillRect.H); y++ {
		for x := int(pillRect.X); x < int(pillRect.X+pillRect.W); x++ {
			px := imgLight.RGBAAt(x, y)
			if px.R != px.G || px.G != px.B {
				chromatic++
			}
		}
	}
	if chromatic < 60 {
		t.Fatalf("聚合工具胶囊彩色官方图标应渲染真实彩色像素，实际 chromatic=%d (rect=%+v)", chromatic, pillRect)
	}
	// 底栏保持极简纯净，不常驻渲染 tok/s 噪点灰字。
	if h.tester.HasText("tok/s") {
		t.Fatalf("极简底栏不应常驻渲染 tok/s 灰字，texts=%q", h.tester.Texts())
	}

	if err := h.tester.Click(aggregatedPill); err != nil {
		t.Fatalf("点击聚合工具胶囊 Pill 失败：%v (texts=%q)", err, h.tester.Texts())
	}
	h.settle()
	if !h.tester.HasText("查看 orders_backfill.sql") {
		t.Fatalf("展开聚合工具胶囊后应显示组内各条工具调用行，texts=%q", h.tester.Texts())
	}

	// 1c. 验证全宽轻顶栏代码块：顶栏展示语言标识 sql、右上角纯图标复制按钮点击零抖动、零白色遮罩补丁。
	if !h.tester.HasExactText("sql") {
		t.Fatalf("全宽代码块轻顶栏应渲染语言标签 sql，texts=%q", h.tester.Texts())
	}
	copyBeforeRect, ok := h.tester.Find(m.MdCopyCode())
	if !ok {
		t.Fatalf("找不到代码块复制按钮")
	}
	// 模拟真实鼠标悬停在复制按钮上再点击，确保按钮位置稳定且无纯白渐隐遮罩矩形。
	h.tester.MoveTo(ui.Point{X: copyBeforeRect.X + copyBeforeRect.W/2, Y: copyBeforeRect.Y + copyBeforeRect.H/2})
	h.tester.Frame()
	if err := h.tester.Click(m.MdCopyCode()); err != nil {
		t.Fatalf("点击代码块复制按钮失败：%v", err)
	}
	h.tester.Frame()
	h.tester.Advance(40 * time.Millisecond)
	h.tester.Frame()
	if !strings.Contains(h.tester.Clipboard(), "UPDATE orders") {
		t.Fatalf("复制代码后剪贴板应包含 SQL 代码，实际 %q", h.tester.Clipboard())
	}
	copyAfterRect, ok := h.tester.Find(m.MdCopyCode())
	if !ok {
		t.Fatalf("复制后找不到代码块复制按钮")
	}
	if math.Abs(float64(copyAfterRect.X-copyBeforeRect.X)) > 0.5 || math.Abs(float64(copyAfterRect.W-copyBeforeRect.W)) > 0.5 {
		t.Fatalf("点击复制切换图标时按钮位置与宽度应保持稳定零跳动：before=%+v after=%+v", copyBeforeRect, copyAfterRect)
	}
	// 检查复制按钮右半区域内不存在纯白 rgb(250..255) 刀切遮罩补丁。
	copyImg := h.tester.Image()
	pureWhiteInHover := 0
	for y := int(copyAfterRect.Y) + 3; y < int(copyAfterRect.Y+copyAfterRect.H)-3; y++ {
		for x := int(copyAfterRect.X + copyAfterRect.W*0.55); x < int(copyAfterRect.X+copyAfterRect.W)-3; x++ {
			px := copyImg.RGBAAt(x, y)
			if px.R >= 248 && px.G >= 248 && px.B >= 248 {
				pureWhiteInHover++
			}
		}
	}
	if pureWhiteInHover > 0 {
		t.Fatalf("悬停点击复制切换瞬间按钮内不应出现纯白遮罩像素：pureWhite=%d rect=%+v", pureWhiteInHover, copyAfterRect)
	}
	saveArcCheckPNG(t, outDir, "09_light_copy_clicked_clean", h.tester)

	h.tester.Advance(1900 * time.Millisecond)
	h.tester.Frame()
	saveArcCheckPNG(t, outDir, "10_light_copy_restored_clean", h.tester)

	// 1d. 移开指针避免停在复制按钮上，暗黑与浅色双主题保存完整交互展开态截图（含思考展开 + 工具展开 + 全宽代码块 + 底部操作栏）。
	h.tester.MoveTo(ui.Point{X: 8, Y: 8})
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
	h.tester.SetDark(true)
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	saveArcCheckPNG(t, outDir, "01_dark_arc_expanded", h.tester)

	// 收起思考与工具详情，以收起精简态分别拍暗黑与浅色对照图（1:1 对比用户截图 1）。
	if err := h.tester.Click(aggregatedPill); err != nil {
		t.Fatal(err)
	}
	// 收起工具组时 HoldTranscript 会暂留底部 Slack 防止内容下坠；滚回顶部露出思考行后再收起思考。
	h.settle()
	if v.ListEl != nil {
		v.ListEl.ScrollTo(0, style.Start)
		h.settle()
	}
	if err := h.tester.Click(thinkLabel); err != nil {
		t.Fatal(err)
	}
	h.tester.MoveTo(ui.Point{X: 8, Y: 8})
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	saveArcCheckPNG(t, outDir, "01b_dark_arc_compact", h.tester)

	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeLight)
	h.tester.SetDark(false)
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	saveArcCheckPNG(t, outDir, "02_light_arc_chat", h.tester)

	// 2. 验证底部操作栏赞/踩互斥反馈。
	if err := h.tester.Click(m.ChatGoodResponse()); err != nil {
		t.Fatalf("最新回复底栏应常显赞同按钮：%v", err)
	}
	h.settle()
	if asst.Feedback != 1 {
		t.Fatalf("点击赞同后 Feedback 应为 1，实际 %d", asst.Feedback)
	}
	if err := h.tester.Click(m.ChatBadResponse()); err != nil {
		t.Fatalf("点击不满意按钮失败：%v", err)
	}
	h.settle()
	if asst.Feedback != -1 {
		t.Fatalf("点击不满意应互斥切换为 -1，实际 %d", asst.Feedback)
	}
	if err := h.tester.Click(m.ChatBadResponse()); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if asst.Feedback != 0 {
		t.Fatalf("再次点击应取消反馈归零，实际 %d", asst.Feedback)
	}

	// 3. 验证一键重新生成（Retry）产生第 2 版回复，并出现 < 2 / 2 > 版本切换器可无缝切回 1 / 2 与切回 2 / 2。
	h.model.next = make(chan string, 2)
	if err := h.tester.Click(m.RetryConfirmButton()); err != nil {
		t.Fatalf("点击回复底栏重新生成按钮失败：%v (texts=%q)", err, h.tester.Texts())
	}
	h.applyUntil("重试启动进入运行态", func() bool { return v.Cancel != nil })
	h.tester.Advance(240 * time.Millisecond)
	h.tester.Frame()
	saveArcCheckPNG(t, outDir, "03_light_arc_running", h.tester)

	h.model.next <- "第二版优化估算：开启并发索引维护后约 18 分钟即可完成。"
	close(h.model.next)
	h.applyUntil("第 2 版生成完成", func() bool {
		return v.Cancel == nil && len(v.Messages) >= 2 && v.Messages[len(v.Messages)-1].Done
	})
	for range 25 {
		h.tester.Advance(33 * time.Millisecond)
		h.tester.Frame()
	}

	if !h.tester.HasText("2 / 2") {
		t.Fatalf("重试完成后底栏应展示版本计数 2 / 2，texts=%q", h.tester.Texts())
	}
	if !h.tester.HasText("18 分钟") {
		t.Fatalf("第 2 版回复正文应已渲染，texts=%q", h.tester.Texts())
	}
	saveArcCheckPNG(t, outDir, "04_light_arc_v2", h.tester)

	// 点击 < 切回第 1 版回复。
	if err := h.tester.Click(m.ChatVersionPrev()); err != nil {
		t.Fatalf("点击上一版回答按钮失败：%v", err)
	}
	h.settle()
	if !h.tester.HasText("1 / 2") || !h.tester.HasText("23 分钟") {
		t.Fatalf("切回上一版后应展示 1 / 2 与第 1 版正文，texts=%q", h.tester.Texts())
	}

	// 点击 > 切回第 2 版回复。
	if err := h.tester.Click(m.ChatVersionNext()); err != nil {
		t.Fatalf("点击下一版回答按钮失败：%v", err)
	}
	h.settle()
	if !h.tester.HasText("2 / 2") || !h.tester.HasText("18 分钟") {
		t.Fatalf("切回下一版后应展示 2 / 2 与第 2 版正文，texts=%q", h.tester.Texts())
	}
}

func TestArcPolishModelLogoToolOrderApprovalQueueAndTodo(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("PLUME_ARC_VISUAL_DIR"))
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ShowThinking = true
	h.app.Prefs.TodoPosition = "transcript"
	h.tester.Resize(1160, 820)

	// 1. 验证浅/深毛玻璃 WindowTint 与全局更深图标色 Token 规范。
	lightPal := theme.Compute(false, theme.AccentBlue, 0.6)
	darkPal := theme.Compute(true, theme.AccentBlue, 0.6)
	if lightPal.WindowTint.A < 200 || darkPal.WindowTint.A < 190 {
		t.Fatalf("侧栏微透毛玻璃叠色应充足：lightA=%d darkA=%d", lightPal.WindowTint.A, darkPal.WindowTint.A)
	}
	if lightPal.Icon.R >= lightPal.InkFaint.R || darkPal.Icon.R <= darkPal.InkFaint.R {
		t.Fatalf("全局默认图标色 p.Icon 应明显深于/清晰于 p.InkFaint：lightIcon=%+v lightFaint=%+v darkIcon=%+v darkFaint=%+v",
			lightPal.Icon, lightPal.InkFaint, darkPal.Icon, darkPal.InkFaint)
	}
	if lightPal.RDialog < 18 || lightPal.RDialog > 20 || lightPal.RCard < 12 || lightPal.RCard > 14 || lightPal.RPill < 900 {
		t.Fatalf("全局圆角 Token 应遵循克制分层与全胶囊阶梯：RCard=%v RDialog=%v RPill=%v", lightPal.RCard, lightPal.RDialog, lightPal.RPill)
	}

	// 2. 验证运行中按发生顺序排布：已完成的前置工具胶囊位于上方，OpenAI 动态模型 Logo + 实时运行行固定在底部且严格左对齐。
	s := seedTestSession(t, h, "模型徽标与审批队列任务核验", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "帮我去互联网上查询下最新的 AI 热点新闻"}}, Timestamp: time.Now().UnixMilli() - 5000},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载测试会话", func() bool {
		v := h.app.Views[s.ID]
		return v != nil && !v.Loading && len(v.Messages) == 1
	})
	v := h.app.Views[s.ID]
	skillIn, _ := json.Marshal(map[string]any{"name": "ai-news-brief"})
	stepTool := &state.ChatMessage{
		Id:        1001,
		Seq:       1,
		ModelID:   "gpt-6.2-sol",
		StartedAt: h.now().Add(-12 * time.Second),
		ToolCalls: []*state.ToolCallEntry{
			{Id: "tc-skill-1", Name: "web_search", Input: skillIn, Result: "https://github.com/openai\nhttps://www.postgresql.org", Done: true},
		},
		Done: true,
	}
	stepLive := &state.ChatMessage{
		Id:        1002,
		Seq:       2,
		ModelID:   "gpt-6.2-sol",
		StartedAt: h.now().Add(-4 * time.Second),
		Done:      false,
	}
	v.Messages = append(v.Messages, stepTool, stepLive)
	v.Cancel = func() {}
	v.TranscriptCacheValid = false
	h.notifyAll()
	for range 18 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	h.tester.MoveTo(ui.Point{X: 8, Y: 8})
	h.tester.Frame()

	logoRect, ok := h.tester.Find("OpenAI")
	if !ok {
		t.Fatalf("使用 gpt-6.2-sol 时运行行左侧应动态渲染 OpenAI 厂商 Logo，texts=%q", h.tester.Texts())
	}
	pillRect, ok := h.tester.Find("搜索网页")
	if !ok {
		t.Fatalf("应渲染前置工具胶囊，texts=%q", h.tester.Texts())
	}
	if pillRect.Y >= logoRect.Y {
		t.Fatalf("已完成的前置工具胶囊应位于底部运行状态行上方：pill=%+v logo=%+v", pillRect, logoRect)
	}
	if math.Abs(float64(pillRect.X-logoRect.X)) > 2 {
		t.Fatalf("工具胶囊应与下方运行行模型 Logo 严格左对齐：logoX=%.1f pillX=%.1f", logoRect.X, pillRect.X)
	}
	// 验证底部悬浮输入框下方存在真实柔和投影（浅色下不再与纯白背景 255,255,255 融为一体）。
	if stopRect, ok := h.tester.Find("停止"); ok {
		img := h.tester.Image()
		shadowY := min(img.Bounds().Max.Y-2, int(stopRect.Y+stopRect.H+16))
		shadowX := int(stopRect.X - 180)
		if px := img.RGBAAt(shadowX, shadowY); px.R == 255 && px.G == 255 && px.B == 255 {
			t.Fatalf("悬浮输入框下缘 (%d,%d) 应渲染可见浮动投影，实测纯白无阴影 %+v", shadowX, shadowY, px)
		}
	}
	saveArcCheckPNG(t, outDir, "05_light_running_order_openai", h.tester)

	// 3. 切换为 Claude 模型并叠加：混合三态任务列表卡 + 3 条排队消息卡（可折叠）+ 大圆角浏览器授权弹窗。
	todoDet, _ := json.Marshal(workflow.TodoDetails{
		Todos: []workflow.TodoItem{
			{ID: "1", Content: "剖析性能瓶颈与对标 OpenUU", Status: workflow.TodoCompleted},
			{ID: "2", Content: "重写零拷贝硬件流与 sRGB 图标", Status: workflow.TodoCompleted},
			{ID: "3", Content: "验证点击、模拟光标与实拍图标", Status: workflow.TodoInProgress},
			{ID: "4", Content: "配置 20 年稳定签名证书与升级迁移", Status: workflow.TodoPending},
			{ID: "5", Content: "落地高质感系统权限引导与微动效", Status: workflow.TodoPending},
		},
	})
	stepTool.ModelID = "claude-opus-5-5"
	stepTool.Thinking = "先检索最近一周 AI 行业重要发布与来源链接。"
	stepTool.ThinkingDurationMs = 4000
	replyMsg := &state.ChatMessage{
		Id:      1003,
		Seq:     2,
		ModelID: "claude-opus-5-5",
		Text:    "我先搜近一周的 AI 新闻，重点关注大模型发布、行业动态和重要技术突破，并核对报道日期和来源。",
		ToolCalls: []*state.ToolCallEntry{
			{Id: "tc-todo-1", Name: "todo_write", Details: todoDet, Done: true},
		},
		Done: true,
	}
	v.Messages = []*state.ChatMessage{v.Messages[0], stepTool, replyMsg}
	v.Queue = []session.QueueItem{
		{ID: "q-1", Text: "你要在真实的测试机上进行细致的测试哈。我希望这些问题你都可以解决。", Preview: "你要在真实的测试机上进行细致的测试哈。我希望这些问题你都可以解决。"},
		{ID: "q-2", Text: "测试123", Preview: "测试123"},
		{ID: "q-3", Text: "测试123", Preview: "测试123"},
	}
	v.TranscriptCacheValid = false
	h.app.AgentRuntime.Workflow.EnsureInit()
	h.app.AgentRuntime.Workflow.TodoOpen[v.UiKey()] = true
	h.notifyAll()
	h.settle()

	if _, ok := h.tester.Find("Claude"); !ok {
		t.Fatalf("使用 claude-opus-5-5 时思考行左侧应动态切换为 Claude Logo，texts=%q", h.tester.Texts())
	}
	if !h.tester.HasText("排队消息") || !h.tester.HasText("当前任务完成后自动发送") || !h.tester.HasText("测试123") {
		t.Fatalf("排队消息卡片应展示标题、自动发送说明与队列条目，texts=%q", h.tester.Texts())
	}
	if !h.tester.HasText("验证点击、模拟光标与实拍图标") || !h.tester.HasText("剖析性能瓶颈与对标 OpenUU") {
		t.Fatalf("任务列表卡片应渲染全部三态步骤，texts=%q", h.tester.Texts())
	}
	saveArcCheckPNG(t, outDir, "06_light_queue_and_todo_claude", h.tester)

	// 验证排队消息卡片点击顶部栏可平滑折叠与再次展开。
	if err := h.tester.Click("排队消息 (3)"); err != nil {
		t.Fatalf("点击排队消息顶栏折叠失败：%v", err)
	}
	for range 25 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	if h.tester.HasText("测试123") {
		t.Fatalf("折叠排队消息卡后应隐藏队列明细，texts=%q", h.tester.Texts())
	}
	if err := h.tester.Click("排队消息 (3)"); err != nil {
		t.Fatalf("再次点击排队消息顶栏展开失败：%v", err)
	}
	for range 25 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	if !h.tester.HasText("测试123") {
		t.Fatalf("重新展开排队消息卡后应恢复队列明细，texts=%q", h.tester.Texts())
	}

	// 4. 触发 Arc 风格大圆角浏览器授权弹窗（22px RDialog + 全胶囊按钮），拍浅/深双主题图并点击「允许一次」。
	respCh := make(chan agent.ApprovalDecision, 1)
	h.app.AgentRuntime.Approvals = append(h.app.AgentRuntime.Approvals, &state.PendingApproval{
		Req: agent.ApprovalRequest{
			ID:          "appr-browser-1",
			SessionID:   s.ID,
			ToolName:    "web_fetch",
			Title:       "在内置浏览器中打开 https://news.google.com",
			Detail:      "https://news.google.com/search?q=AI%20artificial%20intelligence%20after%3A2026-11-29&hl=en-US&gl=US&ceid=US%3Aen",
			AllowAlways: true,
		},
		RespCh:    respCh,
		ExpiresAt: h.now().Add(4*time.Minute + 56*time.Second),
	})
	h.notifyAll()
	h.settle()
	if !h.tester.HasText("在内置浏览器中打开 https://news.google.com") || !h.tester.HasText("允许一次") || !h.tester.HasText("以后不再问") {
		t.Fatalf("授权弹窗应渲染标题与全胶囊按钮组，texts=%q", h.tester.Texts())
	}
	h.tester.MoveTo(ui.Point{X: 8, Y: 8})
	h.tester.Frame()
	saveArcCheckPNG(t, outDir, "07_light_arc_approval_card", h.tester)

	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
	h.tester.SetDark(true)
	for range 20 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}
	saveArcCheckPNG(t, outDir, "08_dark_arc_approval_queue_todo", h.tester)

	if err := h.tester.Click("允许一次"); err != nil {
		t.Fatalf("点击允许一次胶囊按钮失败：%v", err)
	}
	h.settle()
	select {
	case dec := <-respCh:
		if dec != agent.DecisionAllowOnce {
			t.Fatalf("点击允许一次期望 DecisionAllowOnce，实际 %v", dec)
		}
	default:
		t.Fatal("点击允许一次后应立即写入审批通道")
	}
}
