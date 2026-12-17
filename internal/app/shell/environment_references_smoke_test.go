package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"slices"
	"testing"
	"time"

	deskmedia "plume/internal/app/desktop/media"
	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
	"plume/internal/infra/locales"
)

func encodeSolidTestPNG(t *testing.T, col color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 12, 12))
	for y := 0; y < 12; y++ {
		for x := 0; x < 12; x++ {
			img.SetRGBA(x, y, col)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码测试 PNG 失败: %v", err)
	}
	return buf.Bytes()
}

type envRefCaptureTool struct {
	images []llm.Content
}

func (tool envRefCaptureTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        "env_ref_capture",
		Description: "返回一张测试截图",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
	}
}

func (tool envRefCaptureTool) ReadOnly() bool { return true }

func (tool envRefCaptureTool) Execute(_ context.Context, _ *agent.ToolContext, _ json.RawMessage) agent.ToolOutput {
	return agent.ToolOutput{
		Content: "screenshot captured",
		Images:  tool.images,
		Summary: "env_ref_capture",
	}
}

type envRefToolStepModel struct {
	step int
}

func (m *envRefToolStepModel) Stream(_ context.Context, _ []llm.Message, onText func(string)) (llm.Message, error) {
	m.step++
	if m.step == 1 {
		return llm.Message{
			Role: llm.RoleAssistant,
			Content: []llm.Content{{
				Type:  "tool_use",
				ID:    "call_env_shot",
				Name:  "env_ref_capture",
				Input: json.RawMessage(`{}`),
			}},
			StopReason: llm.StopToolUse,
		}, nil
	}
	onText("已查看附件与工具截图。")
	return llm.Message{
		Role:       llm.RoleAssistant,
		Content:    []llm.Content{{Type: "text", Text: "已查看附件与工具截图。"}},
		StopReason: llm.StopDone,
	}, nil
}

// TestEnvironmentReferencesSendPersistToolImageAndReload 验证：
// 1. 发送带本地文本文件附件与图片的用户消息 + 工具结果附带图片，实时出现「引用」分组且计数准确；
// 2. session.Store.Records 持久化保留 Attachments 与 tool_result.Images；
// 3. 模拟重启清空内存视图并从 SQLite 重载会话后，引用文件芯片与图片缩略图完整恢复。
func TestEnvironmentReferencesSendPersistToolImageAndReload(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	h.app.SidebarOpen = false
	h.app.Prefs.EnvironmentCard = &envview.Prefs{Open: true}
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Signals.Notify()

	cwd := t.TempDir()
	docPath := filepath.Join(cwd, "design-notes.txt")
	if err := os.WriteFile(docPath, []byte("environment card references spec\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileAtt, err := deskmedia.LoadFileAttachment(&h.app.App, docPath)
	if err != nil {
		t.Fatalf("加载本地文本附件失败: %v", err)
	}
	userImgAtt, err := deskmedia.SaveImageAttachment(&h.app.App, "user-shot.png", encodeSolidTestPNG(t, color.RGBA{R: 40, G: 130, B: 230, A: 255}), "image/png")
	if err != nil {
		t.Fatalf("保存用户图片附件失败: %v", err)
	}
	toolImgAtt, err := deskmedia.SaveImageAttachment(&h.app.App, "tool-shot.png", encodeSolidTestPNG(t, color.RGBA{R: 220, G: 90, B: 50, A: 255}), "image/png")
	if err != nil {
		t.Fatalf("保存工具图片附件失败: %v", err)
	}

	h.app.RT.Agent.Registry().RegisterTool(envRefCaptureTool{
		images: []llm.Content{{
			Type:      "image",
			MediaType: "image/png",
			Path:      toolImgAtt.MediaPath,
			Name:      "tool-shot.png",
		}},
	})
	stepModel := &envRefToolStepModel{}
	h.app.NewModel = func(_ magpie.Gateway, _ string) agent.Model { return stepModel }

	h.app.turns.SendMessage("请检查设计文档并截一张图", []state.PendingAttachment{fileAtt, userImgAtt}, "")
	h.applyUntil("等待含工具图片的对话轮次完成", func() bool {
		v := h.app.CurrentView()
		return v != nil && v.Id != "" && v.Cancel == nil && len(v.Messages) >= 3 && v.Messages[len(v.Messages)-1].Done
	})
	h.settle()

	sid := h.app.CurrentID
	m := locales.In("zh-Hans")
	if !h.tester.HasText(m.EnvSectionReferences()) || !h.tester.HasText("design-notes.txt") {
		t.Fatalf("实时对话完成后应渲染引用分组与文件芯片，画面=%q", h.tester.Texts())
	}
	if !h.tester.HasText("3") {
		t.Fatalf("实时引用总数应为 3（1 文件 + 1 用户图 + 1 工具图），画面=%q", h.tester.Texts())
	}
	if _, ok := h.tester.Find(m.EnvSectionReferences() + " 2"); !ok {
		t.Fatalf("实时应渲染用户图与工具图共 2 张缩略图")
	}

	// 校验 SQLite 落盘 records 保留 Attachments 与 tool_result.Images。
	records, err := h.store.Records(context.Background(), sid)
	if err != nil {
		t.Fatalf("读取持久化 records 失败: %v", err)
	}
	if len(records) < 4 {
		t.Fatalf("期望至少 4 条落盘记录（user / assistant tool_use / user tool_result / assistant final），实际=%d", len(records))
	}
	gotAtts := records[0].Message.Attachments
	if len(gotAtts) != 1 || gotAtts[0].Name != "design-notes.txt" || filepath.Clean(gotAtts[0].Path) != filepath.Clean(docPath) {
		t.Fatalf("用户消息落盘 Attachments 异常: %+v", gotAtts)
	}
	toolRes := records[2].Message.ToolResults()
	if len(toolRes) != 1 || len(toolRes[0].Images) != 1 || toolRes[0].Images[0].Path != toolImgAtt.MediaPath {
		t.Fatalf("tool_result 落盘 Images 异常: %+v", toolRes)
	}

	// 模拟重启：清空内存 sessionView 缓存后重新打开会话。
	delete(h.app.Views, sid)
	h.app.CurrentID = ""
	h.app.sessions.OpenSession(sid)
	h.applyUntil("从 SQLite 重载会话并恢复引用", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) >= 3
	})
	h.settle()

	if !h.tester.HasText(m.EnvSectionReferences()) || !h.tester.HasText("design-notes.txt") || !h.tester.HasText("3") {
		t.Fatalf("重启重载后引用分组、文件名或总数 3 丢失，画面=%q", h.tester.Texts())
	}
	if _, ok := h.tester.Find(m.EnvSectionReferences() + " 1"); !ok {
		t.Fatalf("重载后应恢复第 1 张缩略图")
	}
	if _, ok := h.tester.Find(m.EnvSectionReferences() + " 2"); !ok {
		t.Fatalf("重载后应恢复第 2 张缩略图（工具结果图）")
	}
}

// TestEnvironmentReferencesPaginationPreviewAndLightbox 验证：
// 10 个本地文本文件 + 10 张图片（含重复项）默认各显示 8 项与「还有 4 项」，点击展开全部，
// 点击文件芯片打开右侧预览面板，点击第 3 张缩略图打开全屏灯箱且定位 index == 2。
func TestEnvironmentReferencesPaginationPreviewAndLightbox(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	h.app.SidebarOpen = false
	h.app.Prefs.EnvironmentCard = &envview.Prefs{Open: true}
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Signals.Notify()

	cwd := t.TempDir()
	filePaths := make([]string, 10)
	fileAtts := make([]llm.FileAttachment, 0, 12)
	for i := 0; i < 10; i++ {
		name := fmt.Sprintf("ref-%02d.txt", i+1)
		p := filepath.Join(cwd, name)
		if err := os.WriteFile(p, []byte(fmt.Sprintf("content of %s\n", name)), 0o644); err != nil {
			t.Fatal(err)
		}
		filePaths[i] = p
		fileAtts = append(fileAtts, llm.FileAttachment{Name: name, Path: p})
	}
	// 追加重复项验证端到端去重。
	fileAtts = append(fileAtts, llm.FileAttachment{Name: "ref-01.txt", Path: filePaths[0]})

	imgContents := make([]llm.Content, 0, 11)
	for i := 0; i < 10; i++ {
		col := color.RGBA{R: uint8(20 + i*22), G: uint8(90 + i*10), B: uint8(220 - i*15), A: 255}
		att, err := deskmedia.SaveImageAttachment(&h.app.App, fmt.Sprintf("shot-%02d.png", i+1), encodeSolidTestPNG(t, col), "image/png")
		if err != nil {
			t.Fatalf("保存第 %d 张测试图失败: %v", i+1, err)
		}
		imgContents = append(imgContents, llm.Content{
			Type:      "image",
			MediaType: "image/png",
			Path:      att.MediaPath,
			Name:      att.Name,
		})
	}
	imgContents = append(imgContents, imgContents[0])

	now := time.Now().UnixMilli()
	userContent := append([]llm.Content{{Type: "text", Text: "检查全部 10 个文件与 10 张图片"}}, imgContents...)
	seedEnvironmentSession(t, h, "引用分页与交互验证", cwd, []llm.Message{
		{Role: llm.RoleUser, Content: userContent, Attachments: fileAtts, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "已收到全部引用。"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})

	m := locales.In("zh-Hans")
	moreLabel := m.EnvMoreItems(4)
	if !h.tester.HasText(m.EnvSectionReferences()) || !h.tester.HasText("20") {
		t.Fatalf("去重后引用总数应为 20，画面=%q", h.tester.Texts())
	}
	if !h.tester.HasText("ref-01.txt") || !h.tester.HasText("ref-08.txt") {
		t.Fatalf("默认应展示前 8 个文件，画面=%q", h.tester.Texts())
	}
	if h.tester.HasText("ref-09.txt") || h.tester.HasText("ref-10.txt") {
		t.Fatalf("默认不应展示第 9/10 个文件，画面=%q", h.tester.Texts())
	}
	if _, ok := h.tester.Find(m.EnvSectionReferences() + " 8"); !ok {
		t.Fatalf("默认应展示第 8 张缩略图")
	}
	if _, ok := h.tester.Find(m.EnvSectionReferences() + " 9"); ok {
		t.Fatalf("默认不应展示第 9 张缩略图")
	}
	if !h.tester.HasText(moreLabel) {
		t.Fatalf("应展示 %q 按钮，画面=%q", moreLabel, h.tester.Texts())
	}

	// 点击「还有 4 项」展开全部。
	if err := h.tester.Click(moreLabel); err != nil {
		t.Fatalf("点击 %q 失败: %v", moreLabel, err)
	}
	h.settle()
	if !h.tester.HasText("ref-09.txt") || !h.tester.HasText("ref-10.txt") {
		t.Fatalf("展开后应展示第 9/10 个文件，画面=%q", h.tester.Texts())
	}
	if _, ok := h.tester.Find(m.EnvSectionReferences() + " 10"); !ok {
		t.Fatalf("展开后应展示第 10 张缩略图")
	}
	if h.tester.HasText(moreLabel) {
		t.Fatalf("展开后不应残留 %q", moreLabel)
	}

	// 点击文件芯片打开右侧预览面板。
	if err := h.tester.Click("ref-02.txt"); err != nil {
		t.Fatalf("点击文件芯片 ref-02.txt 失败: %v", err)
	}
	h.applyUntil("等待文件预览面板打开并加载完成", func() bool {
		tab, ok := h.activePanelTab()
		if !h.app.panelCtrl.IsPanelOpen() || !ok || tab.Kind != string(state.PanelPreview) ||
			filepath.Clean(h.panelTabTooltip(tab)) != filepath.Clean(filePaths[1]) {
			return false
		}
		h.tester.Frame()
		return !h.tester.HasText(m.PreviewLoading())
	})
	h.settle()

	// 右侧文件预览面板展开后对话区跌破并排阈值会自动收起环境卡片；点顶栏开关浮出环境卡片后继续点击第 3 张缩略图打开全屏灯箱。
	if err := h.tester.Click(m.EnvToggleLabel()); err != nil {
		t.Fatalf("窄屏重新浮出环境卡片失败: %v", err)
	}
	h.settle()
	if err := h.tester.Click(m.EnvSectionReferences() + " 3"); err != nil {
		t.Fatalf("点击第 3 张缩略图失败: %v", err)
	}
	h.settle()
	if h.app.MainWindow().Lightbox.Active == nil {
		t.Fatalf("点击缩略图后应打开全屏图片灯箱")
	}
	if len(h.app.MainWindow().Lightbox.Active.Images) != 10 || h.app.MainWindow().Lightbox.Active.Index != 2 {
		t.Fatalf("灯箱图片总数或索引异常: len=%d index=%d", len(h.app.MainWindow().Lightbox.Active.Images), h.app.MainWindow().Lightbox.Active.Index)
	}
}

// TestEnvironmentReferencesCollapsePersistsToPrefs 验证折叠「引用」保留计数并落盘 preferences.json，重载后保持折叠。
func TestEnvironmentReferencesCollapsePersistsToPrefs(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	h.app.SidebarOpen = false
	h.app.Prefs.EnvironmentCard = &envview.Prefs{Open: true}
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Signals.Notify()

	cwd := t.TempDir()
	f1 := filepath.Join(cwd, "alpha.txt")
	f2 := filepath.Join(cwd, "beta.txt")
	if err := os.WriteFile(f1, []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	seedEnvironmentSession(t, h, "引用折叠持久化", cwd, []llm.Message{
		{
			Role:        llm.RoleUser,
			Content:     []llm.Content{{Type: "text", Text: "看两个文件"}},
			Attachments: []llm.FileAttachment{{Name: "alpha.txt", Path: f1}, {Name: "beta.txt", Path: f2}},
			Timestamp:   now - 2000,
		},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "好的。"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})

	m := locales.In("zh-Hans")
	if !h.tester.HasText("alpha.txt") || !h.tester.HasText("2") {
		t.Fatalf("折叠前应展示文件芯片与计数 2，画面=%q", h.tester.Texts())
	}

	if err := h.tester.Click(m.EnvSectionReferences()); err != nil {
		t.Fatalf("点击「引用」标题折叠失败: %v", err)
	}
	h.settle()
	if h.app.Prefs.EnvironmentCard == nil || !h.app.Prefs.EnvironmentCard.IsCollapsed(envview.SectionReferences) {
		t.Fatalf("点击后应将 references 写入 Collapsed: %+v", h.app.Prefs.EnvironmentCard)
	}
	if h.tester.HasText("alpha.txt") {
		t.Fatalf("折叠后不应继续展示文件芯片，画面=%q", h.tester.Texts())
	}
	if !h.tester.HasText("2") {
		t.Fatalf("折叠后分组头仍应显示计数 2，画面=%q", h.tester.Texts())
	}

	h.applyUntil("等待 preferences.json 持久化折叠状态", func() bool {
		reloaded, err := state.LoadPreferences(h.app.DataDir)
		return err == nil && reloaded.EnvironmentCard != nil &&
			slices.Equal(reloaded.EnvironmentCard.Collapsed, []string{string(envview.SectionReferences)})
	})
	h.app.RT.Data.PrefsWriter.Close()

	reloaded, err := state.LoadPreferences(h.app.DataDir)
	if err != nil {
		t.Fatalf("重读 preferences.json 失败: %v", err)
	}
	if reloaded.EnvironmentCard == nil || !reloaded.EnvironmentCard.IsCollapsed(envview.SectionReferences) {
		t.Fatalf("重载后的偏好应保持引用分组折叠: %+v", reloaded.EnvironmentCard)
	}

	// 应用重载偏好后重绘，确认仍处于折叠态且保留计数。
	h.app.Prefs.EnvironmentCard = reloaded.EnvironmentCard
	h.app.Signals.Notify()
	h.settle()
	if h.tester.HasText("alpha.txt") || !h.tester.HasText("2") {
		t.Fatalf("重载偏好渲染后应保持折叠且显示计数 2，画面=%q", h.tester.Texts())
	}
}

// TestEnvironmentReferencesFrameBudget 在 20 文件 + 20 图片的已缓存会话上测量环境卡片开启态单帧构建耗时（目标 < 16ms）。
func TestEnvironmentReferencesFrameBudget(t *testing.T) {
	h := newHarness(t)
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	h.app.Prefs.ReduceMotion = "on"
	h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
	h.app.SidebarOpen = false
	h.app.Prefs.EnvironmentCard = &envview.Prefs{Open: true}
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Signals.Notify()

	cwd := t.TempDir()
	fileAtts := make([]llm.FileAttachment, 0, 20)
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("bench-file-%02d.go", i+1)
		p := filepath.Join(cwd, name)
		fileAtts = append(fileAtts, llm.FileAttachment{Name: name, Path: p})
	}
	imgContents := make([]llm.Content, 0, 20)
	for i := 0; i < 20; i++ {
		col := color.RGBA{R: uint8(10 + i*11), G: uint8(40 + i*9), B: uint8(240 - i*10), A: 255}
		att, err := deskmedia.SaveImageAttachment(&h.app.App, fmt.Sprintf("bench-img-%02d.png", i+1), encodeSolidTestPNG(t, col), "image/png")
		if err != nil {
			t.Fatal(err)
		}
		imgContents = append(imgContents, llm.Content{
			Type:      "image",
			MediaType: "image/png",
			Path:      att.MediaPath,
			Name:      att.Name,
		})
	}

	now := time.Now().UnixMilli()
	userContent := append([]llm.Content{{Type: "text", Text: "性能压测会话"}}, imgContents...)
	seedEnvironmentSession(t, h, "引用 20+20 帧预算", cwd, []llm.Message{
		{Role: llm.RoleUser, Content: userContent, Attachments: fileAtts, Timestamp: now - 2000},
		{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: "收到。"}}, StopReason: llm.StopDone, Timestamp: now - 1000},
	})

	// 展开全部 40 项并预热异步缩略图解码缓存，使稳态帧只测纯构建与渲染开销。
	h.app.MainWindow().EnvCard.AllReferences = true
	h.app.Signals.Notify()
	h.settle()
	h.applyUntil("等待 20 张缩略图解码缓存就绪", func() bool {
		h.tester.Frame()
		for _, img := range imgContents {
			bmp, _ := deskmedia.MediaThumbBitmapState(&h.app.App, img.Path, deskmedia.MediaThumbSmallMax)
			if bmp == nil {
				return false
			}
		}
		return true
	})
	h.settle()

	const frames = 20
	var total, maxD time.Duration
	for i := range frames {
		if i > 0 {
			h.tester.Advance(16 * time.Millisecond)
		}
		t0 := time.Now()
		h.tester.Frame()
		dt := time.Since(t0)
		total += dt
		if dt > maxD {
			maxD = dt
		}
	}
	avgMs := float64(total.Microseconds()) / float64(frames) / 1000.0
	maxMs := float64(maxD.Microseconds()) / 1000.0
	t.Logf("ENV_REFS_FRAME_BUDGET avg=%.2fms max=%.2fms (frames=%d, files=20, images=20)", avgMs, maxMs, frames)
	if avgMs >= 16.0 || maxMs >= 16.0 {
		t.Fatalf("20 文件 + 20 图片环境卡片开启态单帧耗时超出 16ms 预算: avg=%.2fms max=%.2fms", avgMs, maxMs)
	}
}
