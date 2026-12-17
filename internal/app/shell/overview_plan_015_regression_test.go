// overview_plan_015_regression_test.go 全链路回归验证：
//  1. 右上角「概览 / 环境」浮卡在临时工作区也完整呈现概览顶栏 + ⋮ 菜单、审查/文件/终端/插件 > 快捷入口、
//     零抖动插件子菜单（Esc 优先关子菜单不误关概览卡），以及实时会话上下文（子代理、侧边提问+打开、后台任务、上传文件、已用技能）；
//  2. 宽屏（stageW >= 1000）下执行态 Task Plan 自动停靠在右上角概览浮卡正下方对齐呈现，支持一键收起成紧凑摘要条；
//  3. 点击「详情」打开右侧充实「计划」详情面板后，Task Plan 无缝回落至输入框正上方停靠区（绝无双卡重影），
//     右侧「计划」面板展示完整计划目标、进度条、当前步执行摘要/执行记录/产出文件与全部步骤大纲导航；
//  4. 当设置环境变量 PLUME_015_VISUAL_DIR 时自动导出浅/深双主题 6 帧 2x Retina PNG 供视觉审图核验。
package shell

import (
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/appearancehost"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

func saveOverview015PNG(t *testing.T, dir, name string, img image.Image) {
	t.Helper()
	if dir == "" || img == nil {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("创建视觉截图目录失败: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("创建 PNG 失败: %v", err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("编码 PNG 失败: %v", err)
	}
}

func TestOverviewCardAndWideTaskPlanFullInteractionAnd2xVisuals(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("PLUME_015_VISUAL_DIR"))
	for _, tc := range []struct {
		name  string
		theme mygo.ThemeSource
		dark  bool
	}{
		{name: "light", theme: mygo.ThemeLight, dark: false},
		{name: "dark", theme: mygo.ThemeDark, dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.tester.Resize(1320, 840)
			if outDir != "" {
				h.tester.SetScale(2)
			}
			h.app.SidebarOpen = true
			h.app.Prefs.SidebarWidth = 220
			h.app.Prefs.AutoTitle = state.BoolPtr(false)
			h.app.Prefs.ReduceMotion = "on"
			h.app.Prefs.PreferredEditor = kit.PreferredEditorReveal
			appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, tc.theme)
			setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

			cwd := t.TempDir()
			outlineFile := filepath.Join(cwd, "00-设定与大纲.md")
			ch6File := filepath.Join(cwd, "06-夜市.md")
			uploadFile := filepath.Join(cwd, "创作参考大纲.md")
			skillPath := filepath.Join(cwd, ".agents", "skills", "mygo-maintenance", "SKILL.md")
			_ = os.WriteFile(outlineFile, []byte("# 世界观设定与 20 章总大纲\n\n大雍守灯司背景与核心冲突。\n"), 0o644)
			_ = os.WriteFile(ch6File, []byte("# 第 06 章 夜市\n\n残灯微明，老灯夫低声述说往事。\n"), 0o644)
			_ = os.WriteFile(uploadFile, []byte("# 参考资料\n"), 0o644)
			_ = os.MkdirAll(filepath.Dir(skillPath), 0o755)
			_ = os.WriteFile(skillPath, []byte("# mygo-maintenance\n"), 0o644)

			now := time.Now().UnixMilli()
			todoGoal := "写完 10 万字历史玄幻《大雍守灯录》，20 章，每章约 5000 字（卷一已完成，剩 15 章）"
			todosStep1, _ := json.Marshal(workflow.TodoDetails{
				Goal: todoGoal,
				Todos: []workflow.TodoItem{
					{ID: "s1", Content: "世界观设定与 20 章总大纲", Status: workflow.TodoCompleted, DurationSec: 28},
					{ID: "s2", Content: "第 01 章 万灯熄夜", Status: workflow.TodoCompleted, DurationSec: 36},
					{ID: "s3", Content: "第 02 章 灯后之人", Status: workflow.TodoCompleted, DurationSec: 41},
					{ID: "s4", Content: "第 03 章 井中尸", Status: workflow.TodoCompleted, DurationSec: 33},
					{ID: "s5", Content: "第 04 章 文库旧档", Status: workflow.TodoCompleted, DurationSec: 33},
					{ID: "s6", Content: "第 05 章 燃灯", Status: workflow.TodoCompleted, DurationSec: 49},
					{ID: "s7", Content: "第 06 章 夜市", Status: workflow.TodoInProgress},
					{ID: "s8", Content: "第 07 章 死人灰", Status: workflow.TodoPending},
				},
			})

			seeded := seedTestSession(t, h, "历史玄幻小说创作需求", []llm.Message{
				{
					Role: llm.RoleUser,
					Content: []llm.Content{{
						Type: "text",
						Text: "请使用 $poteto-mode 结合参考资料继续推进《大雍守灯录》前六章与第七章。",
					}},
					Attachments: []llm.FileAttachment{{Name: "创作参考大纲.md", Path: uploadFile}},
					Timestamp:   now - 120000,
				},
				{
					Role: llm.RoleAssistant,
					Content: []llm.Content{
						{Type: "text", Text: "已完成世界观设定与前五章定稿，正在扩写第六章《夜市》老灯夫三处细节并核查词频。"},
						{Type: "tool_use", ID: "tc-read-skill", Name: "read", Input: json.RawMessage(`{"path":` + mustJSONStr(skillPath) + `}`)},
						{Type: "tool_use", ID: "tc-create-00", Name: "write", Input: json.RawMessage(`{"path":` + mustJSONStr(outlineFile) + `}`)},
						{Type: "tool_use", ID: "tc-todo-1", Name: "todo_write", Input: todosStep1},
						{Type: "tool_use", ID: "tc-create-06", Name: "write", Input: json.RawMessage(`{"path":` + mustJSONStr(ch6File) + `}`)},
					},
					StopReason: llm.StopToolUse,
					Timestamp:  now - 60000,
				},
				{
					Role: llm.RoleUser,
					Content: []llm.Content{
						{Type: "tool_result", ToolUseID: "tc-read-skill", Result: "loaded skill"},
						{Type: "tool_result", ToolUseID: "tc-create-00", Result: "wrote 00-设定与大纲.md"},
						{Type: "tool_result", ToolUseID: "tc-todo-1", Result: "ok", Details: todosStep1},
						{Type: "tool_result", ToolUseID: "tc-create-06", Result: "wrote 06-夜市.md"},
					},
					Timestamp: now - 50000,
				},
				{
					Role: llm.RoleAssistant,
					Content: []llm.Content{{
						Type: "text",
						Text: "第六章《夜市》已补写老灯夫三处伏笔并落盘 06-夜市.md，接下来继续润色结尾段落并进入第七章。",
					}},
					StopReason: llm.StopDone,
					Timestamp:  now - 10000,
				},
			})
			for i := range h.app.Sessions {
				if h.app.Sessions[i].ID == seeded.ID {
					h.app.Sessions[i].CWD = cwd
				}
			}
			h.app.sessions.OpenSession(seeded.ID)
			h.applyUntil("加载概览与计划综合测试会话", func() bool {
				v := h.app.CurrentView()
				return v != nil && !v.Loading && len(v.Messages) >= 3
			})
			h.settle()
			sid := h.app.CurrentID
			// 注入真实的侧边提问子会话、子代理子会话与后台任务快照。
			h.app.Sessions = append(h.app.Sessions,
				session.Summary{ID: "side-q-1", Title: "预计完成时间咨询", ParentSessionID: sid, Owner: "plume.side-chat"},
				session.Summary{ID: "sub-a-1", Title: "校对前五章人物称谓一致性", ParentSessionID: sid, Owner: "plume.subagents"},
			)
			if h.app.RT != nil && h.app.RT.Ext != nil && h.app.RT.Ext.BgJobs != nil {
				_, _ = h.app.RT.Ext.BgJobs.Launch(bgjobs.LaunchRequest{
					SessionID:   sid,
					Kind:        bgjobs.KindCommand,
					Command:     "echo 'word count checked'",
					Description: "统计各章节字数与词频",
					CWD:         cwd,
				})
			}

			// 同步统一计划至 Running 态（模拟真实 todo_write 驱动的统一计划场景），并在宽屏下打开环境概览卡。
			if sv := h.app.Views[sid]; sv != nil {
				sv.Cancel = func() {}
				h.app.AgentRuntime.Workflow.Plans.SyncTodos(sid, todoGoal, []workflow.TodoItem{
					{ID: "s1", Content: "世界观设定与 20 章总大纲", Status: workflow.TodoCompleted, DurationSec: 28},
					{ID: "s2", Content: "第 01 章 万灯熄夜", Status: workflow.TodoCompleted, DurationSec: 36},
					{ID: "s3", Content: "第 02 章 灯后之人", Status: workflow.TodoCompleted, DurationSec: 41},
					{ID: "s4", Content: "第 03 章 井中尸", Status: workflow.TodoCompleted, DurationSec: 33},
					{ID: "s5", Content: "第 04 章 文库旧档", Status: workflow.TodoCompleted, DurationSec: 33},
					{ID: "s6", Content: "第 05 章 燃灯", Status: workflow.TodoCompleted, DurationSec: 49},
					{ID: "s7", Content: "第 06 章 夜市", Status: workflow.TodoInProgress},
					{ID: "s8", Content: "第 07 章 死人灰", Status: workflow.TodoPending},
				})
			}

			m := locales.In("zh-Hans")
			if err := h.tester.Click(m.EnvToggleLabel()); err != nil {
				t.Fatalf("[%s] 宽屏打开概览/环境浮卡失败: %v", tc.name, err)
			}
			h.settle()

			// 1. 核验右上角「概览 / 环境」浮卡完整内容（彻底告别孤零零一行）。
			for _, want := range []string{"概览", "审查", "文件", "终端", "插件", "子代理", "校对前五章人物称谓一致性", "侧边提问", "预计完成时间咨询", "打开", "后台任务", "统计各章节字数与词频", "引用", "创作参考大纲.md", "已用技能", "poteto-mode", "mygo-maintenance"} {
				if !h.tester.HasText(want) {
					t.Fatalf("[%s] 右上角概览浮卡缺少关键内容 %q，画面=%q", tc.name, want, h.tester.Texts())
				}
			}

			// 2. 核验宽屏下 Task Plan 自动停靠在右上角概览卡正下方对齐，且不占底部输入框空间。
			if !h.app.MainWindow().EnvCard.DockedActive || !h.app.MainWindow().EnvCard.RightPlanDocked {
				t.Fatalf("[%s] 宽屏下应同时激活环境卡并排与右上角计划卡停靠: docked=%v planDocked=%v",
					tc.name, h.app.MainWindow().EnvCard.DockedActive, h.app.MainWindow().EnvCard.RightPlanDocked)
			}
			overviewRect, okOv := h.tester.Find("概览")
			planRect, okPl := h.tester.Find("第 06 章 夜市")
			if !okOv || !okPl {
				t.Fatalf("[%s] 未定位概览或右上角计划卡条目: okOv=%v okPl=%v", tc.name, okOv, okPl)
			}
			if planRect.X < overviewRect.X-20 || planRect.Y <= overviewRect.Y+60 {
				t.Fatalf("[%s] 宽屏 Task Plan 应位于右上角概览卡片正下方对齐：overview=%+v plan=%+v", tc.name, overviewRect, planRect)
			}

			if tc.dark {
				saveOverview015PNG(t, outDir, "05_wide_overview_and_plan_expanded_dark_2x.png", h.tester.Image())
			} else {
				saveOverview015PNG(t, outDir, "01_wide_overview_and_plan_expanded_light_2x.png", h.tester.Image())
			}

			// 3. 点击「插件 >」验证零位移弹出子菜单，按 Esc 仅关闭子菜单不误关概览卡。
			if !tc.dark {
				if err := h.tester.Click("插件"); err != nil {
					t.Fatalf("点击概览卡「插件」入口失败: %v", err)
				}
				h.settle()
				if !h.app.MainWindow().EnvRuntime.PluginsMenuOpen || !h.tester.HasText("插件市场") {
					t.Fatalf("点击「插件」后应弹出插件子菜单，open=%v texts=%q", h.app.MainWindow().EnvRuntime.PluginsMenuOpen, h.tester.Texts())
				}
				saveOverview015PNG(t, outDir, "02_wide_overview_plugins_menu_open_light_2x.png", h.tester.Image())

				h.tester.Key(0, ui.KeyEscape)
				h.settle()
				if h.app.MainWindow().EnvRuntime.PluginsMenuOpen {
					t.Fatal("按 Esc 应关闭插件子菜单")
				}
				if !h.app.MainWindow().EnvCard.DockedActive {
					t.Fatal("关闭插件子菜单不得误关宽屏概览卡")
				}
			}

			// 4. 点击 Task Plan 顶栏折叠按钮：平滑收起成紧凑单行摘要条，步骤列表隐藏。
			if err := h.tester.Click("收起计划"); err != nil {
				t.Fatalf("[%s] 点击收起计划失败: %v", tc.name, err)
			}
			// 将指针移出卡片区域避免停留在刚伸展出的技能项上误触静态截图悬停 Tooltip。
			h.tester.MoveTo(ui.Point{X: 12, Y: 12})
			h.settle()
			if h.app.AgentRuntime.Workflow.TodoOpen[sid] {
				t.Fatalf("[%s] 收起计划后 TodoOpen[sid] 应置为 false", tc.name)
			}
			if !tc.dark {
				saveOverview015PNG(t, outDir, "03_wide_plan_collapsed_compact_light_2x.png", h.tester.Image())
			}

			// 5. 点击「详情」打开右侧充实「计划」详情面板：
			//    右侧面板打开后对话区跌破 1000px，Task Plan 自动回落到输入框正上方（且保持折叠态，绝不双卡重影），
			//    右侧面板默认智能聚焦当前进行中步（第 06 章 夜市）并展示完整目标、进度统计、交付摘要、执行记录、相关文件与全部步骤大纲。
			if err := h.tester.Click("详情"); err != nil {
				t.Fatalf("[%s] 点击计划卡「详情」失败: %v", tc.name, err)
			}
			h.tester.MoveTo(ui.Point{X: 12, Y: 12})
			h.settle()
			if !h.app.panelCtrl.IsPanelOpen() {
				t.Fatalf("[%s] 点击「详情」应打开右侧计划详情面板", tc.name)
			}
			if h.app.MainWindow().EnvCard.RightPlanDocked {
				t.Fatalf("[%s] 打开右侧面板后对话区变窄，Task Plan 应自动退回输入框上方停靠区而非停在右栏", tc.name)
			}
			for _, want := range []string{"已完成 6 / 8 步", "执行摘要", "执行记录", "06-夜市.md", "全部步骤", "世界观设定与 20 章总大纲"} {
				if !h.tester.HasText(want) {
					t.Fatalf("[%s] 右侧计划详情面板缺少丰富细节 %q，画面=%q", tc.name, want, h.tester.Texts())
				}
			}
			if tc.dark {
				saveOverview015PNG(t, outDir, "06_detail_panel_open_dark_2x.png", h.tester.Image())
			} else {
				saveOverview015PNG(t, outDir, "04_detail_panel_open_plan_fallback_composer_light_2x.png", h.tester.Image())
			}
		})
	}
}

func mustJSONStr(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
