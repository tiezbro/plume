// chat_alignment_tool_cards_test.go 验证工具输出复制按钮避让滚动条、工具详情无多余背景填充与工具标签对齐基线。
package shell

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/color"
	"math"
	"os"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
)

func TestToolOutputCopyButtonClearsScrollbarAndReadWraps(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	now := time.Now().UnixMilli()

	// 1. 准备超长命令输出（触发 300px 竖向滚动条）与带超长行的 read 文件输出。
	var outLines []string
	for i := 1; i <= 40; i++ {
		outLines = append(outLines, fmt.Sprintf("output line %02d: verifying copy button clears vertical scrollbar track cleanly", i))
	}
	longOut := strings.Join(outLines, "\n")

	var readLongLines []string
	for i := 1; i <= 30; i++ {
		readLongLines = append(readLongLines, fmt.Sprintf("%d: func sendTurn%02d(view *sessionView, text string, images []llm.Content, isContinue bool, model composerModel, extraContext string) error { return nil }", 1054+i, i))
	}
	readLongLines = append(readLongLines, "... (已显示第 1055–1084 行，共 2282 行)")
	readLongResult := strings.Join(readLongLines, "\n")

	readShortWideResult := strings.Join([]string{
		"1: " + strings.Repeat("wideTokenSegment_", 25),
		"2: " + strings.Repeat("anotherWideSegment_", 25),
		"3: " + strings.Repeat("thirdWideSegment_", 25),
	}, "\n")
	readShortCompactResult := "1: package main\n2: func main() {}\n"

	bashIn, _ := json.Marshal(map[string]any{"command": "echo long-output"})
	readLongIn, _ := json.Marshal(map[string]any{"path": "app.go", "offset": 1055, "limit": 30})
	readWideIn, _ := json.Marshal(map[string]any{"path": "minified.js"})
	readCompactIn, _ := json.Marshal(map[string]any{"path": "small.go"})

	s := seedTestSession(t, h, "工具框复制按钮与自动换行", []llm.Message{
		{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查工具详情框"}}, Timestamp: now - 20_000},
		{
			Role: llm.RoleAssistant,
			Content: []llm.Content{
				{Type: "tool_use", ID: "t-bash", Name: "bash", Input: bashIn},
				{Type: "tool_use", ID: "t-read-long", Name: "read", Input: readLongIn},
				{Type: "tool_use", ID: "t-read-wide", Name: "read", Input: readWideIn},
				{Type: "tool_use", ID: "t-read-small", Name: "read", Input: readCompactIn},
			},
			StopReason: llm.StopToolUse,
			Timestamp:  now - 15_000,
		},
		{
			Role: llm.RoleUser,
			Content: []llm.Content{
				{Type: "tool_result", ToolUseID: "t-bash", Result: longOut},
				{Type: "tool_result", ToolUseID: "t-read-long", Result: readLongResult},
				{Type: "tool_result", ToolUseID: "t-read-wide", Result: readShortWideResult},
				{Type: "tool_result", ToolUseID: "t-read-small", Result: readShortCompactResult},
			},
			Timestamp: now - 12_000,
		},
		{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: "检查完成。"}},
			StopReason: llm.StopDone,
			Timestamp:  now - 5_000,
		},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载工具框会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 3
	})
	h.settle()

	v := h.app.CurrentView()
	if len(v.Messages[1].ToolCalls) != 4 {
		t.Fatalf("应有 4 条工具调用，实际 %d", len(v.Messages[1].ToolCalls))
	}
	// 展开工具组以及 bash / 三个 read 条目。
	const groupHeadline = "运行 1 个命令，查看 3 个文件"
	if err := h.tester.Click(groupHeadline); err != nil {
		t.Fatalf("展开工具组失败：%v（画面：%q）", err, h.tester.Texts())
	}
	h.settle()

	// 先展开 bash 条目（其余收起，避免撑出视口），验证命令框与输出框的复制按钮定位。
	v.Messages[1].ToolCalls[0].Expanded = true
	h.notifyAll()
	h.tester.Frame()
	h.settle()

	// 2. 验证一体化 bash 执行卡顶栏的复制命令 / 复制输出按钮与超长输出折叠切换（无内部滚动条遮挡）。
	dollarRect, ok := h.tester.Find("$")
	if !ok {
		t.Fatalf("找不到 bash 命令框 $ 前缀，画面上是 %q", h.tester.Texts())
	}
	cmdCopyRect, ok := h.tester.Find("复制命令")
	if !ok {
		t.Fatalf("一体化 bash 命令区顶栏应常驻「复制命令」按钮，画面上是 %q", h.tester.Texts())
	}
	outCopyRect, ok := h.tester.Find("复制输出")
	if !ok {
		t.Fatalf("一体化 bash 输出区顶栏应常驻「复制输出」按钮，画面上是 %q", h.tester.Texts())
	}
	if cmdCopyRect.Y >= dollarRect.Y || outCopyRect.Y <= dollarRect.Y {
		t.Fatalf("复制命令与复制输出按钮应分别位于各自顶栏且与正文零遮挡：dollar=%+v cmdCopy=%+v outCopy=%+v", dollarRect, cmdCopyRect, outCopyRect)
	}
	if err := h.tester.Click("复制输出"); err != nil {
		t.Fatalf("点击复制输出失败：%v", err)
	}
	h.tester.Frame()
	if h.tester.Clipboard() != longOut {
		t.Fatalf("点击复制输出应复制完整 40 行结果，实际长度=%d 期望=%d", len(h.tester.Clipboard()), len(longOut))
	}
	if !h.tester.HasText("展开全部（共 40 行）") {
		t.Fatalf("40 行 bash 输出默认应折叠预览并展示「展开全部（共 40 行）」，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("展开全部（共 40 行）"); err != nil {
		t.Fatalf("点击展开全部失败：%v", err)
	}
	h.settle()
	if !h.tester.HasText("output line 40") || !h.tester.HasText("收起") {
		t.Fatalf("点击展开全部后应展示完整 40 行输出并切为「收起」，画面上是 %q", h.tester.Texts())
	}
	if outDir := os.Getenv("PLUME_TOOL_SNAPSHOT_DIR"); outDir != "" {
		saveTesterPNG(t, outDir, "tool-output-copy.png", h.tester)
	}
	if err := h.tester.Click("收起"); err != nil {
		t.Fatalf("点击收起失败：%v", err)
	}
	h.settle()
	if h.tester.HasText("output line 40") || !h.tester.HasText("展开全部（共 40 行）") {
		t.Fatalf("点击收起后应恢复默认预览态，画面上是 %q", h.tester.Texts())
	}

	// 3. 切到 read 条目展开，验证均开启自动换行、长文件默认折叠切换、短文件无折叠栏。
	v.Messages[1].ToolCalls[0].Expanded = false
	v.Messages[1].ToolCalls[1].Expanded = true
	v.Messages[1].ToolCalls[2].Expanded = true
	v.Messages[1].ToolCalls[3].Expanded = true
	h.notifyAll()
	h.tester.Frame()
	h.settle()

	readLongTC := v.Messages[1].ToolCalls[1]
	readWideTC := v.Messages[1].ToolCalls[2]
	readSmallTC := v.Messages[1].ToolCalls[3]
	if readLongTC.ReadEdState == nil || !readLongTC.ReadEdState.SoftWrap {
		t.Fatalf("长文件 read 视图应开启 SoftWrap：state=%+v", readLongTC.ReadEdState)
	}
	if readWideTC.ReadEdState == nil || !readWideTC.ReadEdState.SoftWrap {
		t.Fatalf("超长单行 read 视图应开启 SoftWrap：state=%+v", readWideTC.ReadEdState)
	}
	if readSmallTC.ReadEdState == nil || !readSmallTC.ReadEdState.SoftWrap {
		t.Fatalf("短文件 read 视图应开启 SoftWrap：state=%+v", readSmallTC.ReadEdState)
	}
	if !h.tester.HasText("展开全部（共 30 行）") {
		t.Fatalf("30 行 read 文件默认应折叠预览并展示「展开全部（共 30 行）」，画面上是 %q", h.tester.Texts())
	}
	if h.tester.HasText("展开全部（共 2 行）") {
		t.Fatal("2 行短文件不应出现折叠切换栏")
	}

	// 只留长文件 app.go 展开以便稳妥停在主视口内，验证横向滚轮不会横向滚动且无横向滚动条。
	v.Messages[1].ToolCalls[2].Expanded = false
	v.Messages[1].ToolCalls[3].Expanded = false
	h.notifyAll()
	h.tester.Frame()
	h.settle()
	v.ListEl.ScrollTo(0, style.Start)
	h.settle()
	readPathRect, ok := h.tester.Find("打开文件：app.go")
	if !ok {
		t.Fatalf("找不到 app.go 路径按钮，画面上是 %q", h.tester.Texts())
	}
	edCenterX := readPathRect.X + 180
	edCenterY := max(v.SelQuote.ListRect.Y+60, readPathRect.Y+readPathRect.H+80)
	h.tester.MoveTo(ui.Point{X: edCenterX, Y: edCenterY})
	h.settle()
	if outDir := os.Getenv("PLUME_TOOL_SNAPSHOT_DIR"); outDir != "" {
		saveTesterPNG(t, outDir, "tool-read-wrap.png", h.tester)
	}
	before := bytes.Clone(h.tester.Image().Pix)
	h.tester.Scroll(ui.Point{X: edCenterX, Y: edCenterY}, 240, 0)
	h.tester.Frame()
	after := h.tester.Image().Pix
	if !bytes.Equal(before, after) {
		t.Fatal("read 代码框开启自动换行后，横向滚轮不应引起内容横向滚动或画面变化")
	}
}

func TestToolCallDetailHasNoBackgroundFill(t *testing.T) {
	runCase := func(t *testing.T, themeMode string, dark bool) {
		h := newHarness(t)
		setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
		h.app.Prefs.Theme = themeMode
		h.tester.SetDark(dark)
		h.tester.Resize(1240, 860)
		h.notifyAll()
		h.tester.Frame()
		now := time.Now().UnixMilli()

		okCmdIn, _ := json.Marshal(map[string]any{"command": "echo ok"})
		errCmdIn, _ := json.Marshal(map[string]any{"command": "false"})
		readIn, _ := json.Marshal(map[string]any{"path": "small.go"})
		editIn, _ := json.Marshal(map[string]any{"path": "demo.go"})

		const okOutput = "normal-output-sample"
		const errOutput = "error-output-sample"
		s := seedTestSession(t, h, "工具结果无背景色-"+themeMode, []llm.Message{
			{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "检查工具调用结果背景"}}, Timestamp: now - 20_000},
			{
				Role: llm.RoleAssistant,
				Content: []llm.Content{
					{Type: "tool_use", ID: "t-ok", Name: "bash", Input: okCmdIn},
					{Type: "tool_use", ID: "t-err", Name: "bash", Input: errCmdIn},
					{Type: "tool_use", ID: "t-read", Name: "read", Input: readIn},
					{Type: "tool_use", ID: "t-edit", Name: "edit", Input: editIn},
				},
				StopReason: llm.StopToolUse,
				Timestamp:  now - 15_000,
			},
			{
				Role: llm.RoleUser,
				Content: []llm.Content{
					{Type: "tool_result", ToolUseID: "t-ok", Result: okOutput},
					{Type: "tool_result", ToolUseID: "t-err", Result: errOutput, IsError: true},
					{Type: "tool_result", ToolUseID: "t-read", Result: "1: package main\n2: func main() {}\n"},
					{
						Type:      "tool_result",
						ToolUseID: "t-edit",
						Result:    "edited",
						DiffPath:  "demo.go",
						DiffOld:   "package main\n\nfunc demo() {\n\tprintln(\"old\")\n}\n",
						DiffNew:   "package main\n\nfunc demo() {\n\tprintln(\"new\")\n}\n",
					},
				},
				Timestamp: now - 12_000,
			},
			{
				Role:       llm.RoleAssistant,
				Content:    []llm.Content{{Type: "text", Text: "完成。"}},
				StopReason: llm.StopDone,
				Timestamp:  now - 5_000,
			},
		})
		h.app.sessions.OpenSession(s.ID)
		h.applyUntil("加载会话", func() bool {
			v := h.app.CurrentView()
			return v != nil && !v.Loading && len(v.Messages) == 3
		})
		h.settle()

		v := h.app.CurrentView()
		if err := h.tester.Click("运行 2 个命令（1 个失败），查看 1 个文件，修改 1 个文件"); err != nil {
			t.Fatalf("展开工具组失败：%v（画面：%q）", err, h.tester.Texts())
		}
		for _, tc := range v.Messages[1].ToolCalls {
			tc.Expanded = true
		}
		h.notifyAll()
		// 将指针移到窗口左上空白处，避免悬停底色干扰像素采样。
		h.tester.MoveTo(ui.Point{X: 2, Y: 2})
		h.tester.Frame()
		h.settle()

		if outDir := os.Getenv("PLUME_TOOL_SNAPSHOT_DIR"); outDir != "" {
			saveTesterPNG(t, outDir, "tool-detail-nobg-"+themeMode+".png", h.tester)
		}

		p := kit.PlumePalette(dark, style.Color{}, h.app.Prefs.ContrastValueFor(dark))
		want := color.RGBA{R: p.Shell.R, G: p.Shell.G, B: p.Shell.B, A: 255}
		img := h.tester.Image()
		scaleX := float32(img.Bounds().Dx()) / 1240
		scaleY := float32(img.Bounds().Dy()) / 860
		assertShellPixel := func(label string, x, y float32) {
			t.Helper()
			px := int(math.Round(float64(x * scaleX)))
			py := int(math.Round(float64(y * scaleY)))
			got := img.RGBAAt(px, py)
			if got != want {
				t.Errorf("[%s] %s (%d,%d) 像素=%+v，期望与页面底色一致 %+v", themeMode, label, px, py, got, want)
			}
		}

		// 1. bash 命令框内部空白（$ 右侧远端空白处）应为页面底色，无灰底。
		dollarRect, ok := h.tester.Find("$")
		if !ok {
			t.Fatalf("找不到 bash 命令框 $ 前缀")
		}
		assertShellPixel("bash 命令框背景", dollarRect.X+260, dollarRect.Y+dollarRect.H/2)

		// 2. bash 正常输出空白处应为页面底色，且紧贴上方不应有独立边框线。
		okOutRect, ok := h.tester.Find(okOutput)
		if !ok {
			t.Fatalf("找不到 bash 正常输出文本")
		}
		assertShellPixel("bash 正常输出背景", okOutRect.X+260, okOutRect.Y+okOutRect.H/2)
		assertShellPixel("bash 正常输出无上边框", okOutRect.X+260, okOutRect.Y-2)

		// 3. bash 错误输出空白处应为页面底色（仅红字，无淡红背景）。
		errOutRect, ok := h.tester.Find(errOutput)
		if !ok {
			t.Fatalf("找不到 bash 错误输出文本")
		}
		assertShellPixel("bash 错误输出背景", errOutRect.X+260, errOutRect.Y+errOutRect.H/2)

		// 4. read 代码框空白处应为页面底色。
		readPathRect, ok := h.tester.Find("打开文件：small.go")
		if !ok {
			t.Fatalf("找不到 read 文件路径按钮")
		}
		assertShellPixel("read 代码框背景", readPathRect.X+260, readPathRect.Y+readPathRect.H+20)

		// 5. 先滚动到底部让 edit DiffView 完整暴露在底部输入框上方，再采样未改上下文行背景。
		scrollSt := kit.EnsureScroll(&v.ScrollState)
		scrollSt.ScrollTo(0, scrollSt.MaxY())
		h.tester.Frame()
		h.settle()
		img = h.tester.Image()
		editPathRect, ok := h.tester.Find("打开文件：demo.go")
		if !ok {
			t.Fatalf("找不到 edit 文件路径按钮")
		}
		assertShellPixel("edit diff 未改行背景", editPathRect.X+260, editPathRect.Y+editPathRect.H+16)
	}

	t.Run("light", func(t *testing.T) { runCase(t, "light", false) })
	t.Run("dark", func(t *testing.T) { runCase(t, "dark", true) })
}

// TestToolCallLabelAlignsLegacyPlume 验证工具调用文案对齐旧版 Plume call-words.ts：
// bash/glob/grep 带 description 时直接展示说明本身，不拼「运行 / 正在运行」等动作前缀；
// 未带 description 时才退回「运行 <命令>」「运行命令」等分时态兜底。
func TestToolCallLabelAlignsLegacyPlume(t *testing.T) {
	bashWithDesc, _ := json.Marshal(map[string]any{
		"command":     "sed -n '1,40p' app.go",
		"description": "查看会话表结构与模型工厂",
	})
	bashNoDesc, _ := json.Marshal(map[string]any{
		"command": "go test ./...",
	})
	globWithDesc, _ := json.Marshal(map[string]any{
		"pattern":     "**/*.go",
		"description": "查找所有 Go 源码文件",
	})
	grepWithDesc, _ := json.Marshal(map[string]any{
		"pattern":     "formatToolCallLabel",
		"description": "定位工具标签格式化函数",
	})

	cases := []struct {
		name    string
		tc      *state.ToolCallEntry
		running bool
		want    chattools.ToolCallLabel
	}{
		{
			name:    "bash_desc_done",
			tc:      &state.ToolCallEntry{Name: "bash", Input: bashWithDesc, Done: true},
			running: false,
			want:    chattools.ToolCallLabel{Verb: "查看会话表结构与模型工厂"},
		},
		{
			name:    "bash_desc_running",
			tc:      &state.ToolCallEntry{Name: "bash", Input: bashWithDesc},
			running: true,
			want:    chattools.ToolCallLabel{Verb: "查看会话表结构与模型工厂"},
		},
		{
			name:    "bash_desc_unclosed_stays_bare",
			tc:      &state.ToolCallEntry{Name: "bash", PartialInput: `{"command":"git status","description":"检查工作区改动"`, Pending: true},
			running: true,
			want:    chattools.ToolCallLabel{Verb: "正在运行命令"},
		},
		{
			name:    "write_streamed_path_and_lines",
			tc:      &state.ToolCallEntry{Name: "write", PartialInput: `{"path":"src/new_file.go","content":"a\nb\n`, Pending: true},
			running: true,
			want:    chattools.ToolCallLabel{Verb: "正在新建", Subject: "new_file.go", Note: "已写 3 行"},
		},
		{
			name:    "bash_cmd_done",
			tc:      &state.ToolCallEntry{Name: "bash", Input: bashNoDesc, Done: true},
			running: false,
			want:    chattools.ToolCallLabel{Verb: "运行", Subject: "go test ./..."},
		},
		{
			name:    "bash_cmd_running",
			tc:      &state.ToolCallEntry{Name: "bash", Input: bashNoDesc},
			running: true,
			want:    chattools.ToolCallLabel{Verb: "正在运行", Subject: "go test ./..."},
		},
		{
			name:    "bash_bare_running",
			tc:      &state.ToolCallEntry{Name: "bash", Pending: true},
			running: true,
			want:    chattools.ToolCallLabel{Verb: "正在运行命令"},
		},
		{
			name:    "bash_bare_done",
			tc:      &state.ToolCallEntry{Name: "bash", Done: true},
			running: false,
			want:    chattools.ToolCallLabel{Verb: "运行命令"},
		},
		{
			name:    "glob_desc",
			tc:      &state.ToolCallEntry{Name: "glob", Input: globWithDesc, Done: true},
			running: false,
			want:    chattools.ToolCallLabel{Verb: "查找所有 Go 源码文件"},
		},
		{
			name:    "grep_desc",
			tc:      &state.ToolCallEntry{Name: "grep", Input: grepWithDesc, Done: true},
			running: false,
			want:    chattools.ToolCallLabel{Verb: "定位工具标签格式化函数"},
		},
		{
			name:    "ls_pending_bare",
			tc:      &state.ToolCallEntry{Name: "ls", Pending: true},
			running: true,
			want:    chattools.ToolCallLabel{Verb: "正在浏览目录"},
		},
	}
	for _, tc := range cases {
		got := chattools.FormatToolCallLabel(tc.tc, tc.running, "/tmp/ws")
		if got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
	if got := chattools.DescribeRunningCalls([]*state.ToolCallEntry{{Name: "bash", Input: bashWithDesc}}, "/tmp/ws"); got != "查看会话表结构与模型工厂" {
		t.Fatalf("运行行单个带说明 bash 不应带「正在运行」前缀，实际=%q", got)
	}

	// 端到端 UI 验证：工具组展开行与单独一次调用均直接显示 description，不带「运行」前缀。
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	now := time.Now().UnixMilli()
	bashDesc2, _ := json.Marshal(map[string]any{
		"command":     "sed -n '1,60p' chat_tools.go",
		"description": "查看审批队列与 LLM 流式入口",
	})
	bashSingle, _ := json.Marshal(map[string]any{
		"command":     "sed -n '1,40p' app.go",
		"description": "读取 showSession 的历史装载",
	})
	s := seedTestSession(t, h, "工具说明展示对齐", []llm.Message{
		{
			Role:      llm.RoleUser,
			Content:   []llm.Content{{Type: "text", Text: "检查工具调用显示"}},
			Timestamp: now - 30_000,
		},
		{
			Role: llm.RoleAssistant,
			Content: []llm.Content{
				{Type: "tool_use", ID: "b1", Name: "bash", Input: bashWithDesc},
				{Type: "tool_use", ID: "b2", Name: "bash", Input: bashDesc2},
				{Type: "tool_use", ID: "b3", Name: "bash", Input: bashNoDesc},
			},
			StopReason: llm.StopToolUse,
			Timestamp:  now - 25_000,
		},
		{
			Role: llm.RoleUser,
			Content: []llm.Content{
				{Type: "tool_result", ToolUseID: "b1", Result: "ok 1"},
				{Type: "tool_result", ToolUseID: "b2", Result: "ok 2"},
				{Type: "tool_result", ToolUseID: "b3", Result: "PASS"},
			},
			Timestamp: now - 20_000,
		},
		{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: "第一段检查完成。"}},
			StopReason: llm.StopDone,
			Timestamp:  now - 15_000,
		},
		{
			Role:      llm.RoleUser,
			Content:   []llm.Content{{Type: "text", Text: "再看一条单独调用"}},
			Timestamp: now - 10_000,
		},
		{
			Role: llm.RoleAssistant,
			Content: []llm.Content{
				{Type: "tool_use", ID: "b4", Name: "bash", Input: bashSingle},
			},
			StopReason: llm.StopToolUse,
			Timestamp:  now - 8_000,
		},
		{
			Role: llm.RoleUser,
			Content: []llm.Content{
				{Type: "tool_result", ToolUseID: "b4", Result: "ok 4"},
			},
			Timestamp: now - 6_000,
		},
		{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: "全部完成。"}},
			StopReason: llm.StopDone,
			Timestamp:  now - 2_000,
		},
	})
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载工具标签测试会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) == 6
	})
	h.settle()

	if err := h.tester.Click("运行 3 个命令"); err != nil {
		t.Fatalf("展开 3 个命令工具组失败：%v（画面：%q）", err, h.tester.Texts())
	}
	h.settle()

	if outDir := os.Getenv("PLUME_TOOL_SNAPSHOT_DIR"); outDir != "" {
		saveTesterPNG(t, outDir, "tool-bash-desc.png", h.tester)
	}

	if !h.tester.HasText("查看会话表结构与模型工厂") || !h.tester.HasText("查看审批队列与 LLM 流式入口") {
		t.Fatalf("展开后的带说明 bash 行应直接显示说明，画面上是 %q", h.tester.Texts())
	}
	if h.tester.HasText("运行 查看会话表结构与模型工厂") || h.tester.HasText("运行 查看审批队列与 LLM 流式入口") {
		t.Fatalf("带说明的 bash 行前面不应再拼接「运行」，画面上是 %q", h.tester.Texts())
	}
	if !h.tester.HasText("运行 go test ./...") {
		t.Fatalf("未写说明的 bash 行仍应显示「运行 <命令>」，画面上是 %q", h.tester.Texts())
	}
	if !h.tester.HasText("读取 showSession 的历史装载") || h.tester.HasText("运行 读取 showSession 的历史装载") {
		t.Fatalf("单独一次带说明的 bash 调用标题应直接显示说明、不带「运行」，画面上是 %q", h.tester.Texts())
	}
	if err := h.tester.Click("查看会话表结构与模型工厂"); err != nil {
		t.Fatalf("点击带说明的 bash 行展开详情失败：%v", err)
	}
	h.settle()
	if !h.tester.HasText("$") || !h.tester.HasText("ok 1") {
		t.Fatalf("展开带说明的 bash 行后应看到命令与输出，画面上是 %q", h.tester.Texts())
	}
}
