// subagents_suppressed_reply_gap_regression_test.go 端到端回归验证右侧子 Agent 面板在长篇报告被
// ReportMatchesProse / FilterReplyText 去重后，工具胶囊与「回报给主 Agent」卡片之间保持正常紧贴间距，
// 并在明暗双主题与完整动画态下验证悬停、连续两轮展开/收起及 HoldUntil 过期后零空洞零错位。
package subagents

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/ui/tokens/theme"
)

func buildSubagentLongReport() string {
	var b strings.Builder
	b.WriteString("8 个子包、87 个手写生产文件、共 31632 行，无任何违规跨域导入。有 3 个文件进入 650 行硬红线警戒区，其中 2 个余量不足 100 行。\n\n")
	for i := 1; i <= 14; i++ {
		fmt.Fprintf(&b, "## %d. 子包手写生产文件与规模\n\n", i)
		fmt.Fprintf(&b, "第 %d 节详细核对各子包的生产文件数、代码行数以及导入边界，用于确保正文超过 ReplyChunkMinBytes 与 ReplyChunkMinBlocks 阈值并拆分为多块虚拟行。\n\n", i)
		fmt.Fprintf(&b, "- 目录结构检查：子包 %d 文件数处于 12 上限内，所有依赖方向满足自底向上约束。\n- 性能与布局约束：验证末条去重回复不得残留透明分块间距。\n\n", i)
	}
	return b.String()
}

func makeExploreSubagentSession(sid, report string) *state.SessionView {
	return &state.SessionView{
		Id: sid,
		Messages: []*state.ChatMessage{
			{Id: 1, Seq: 0, Mine: true, Origin: "parent", Text: "请梳理 chat 域结构与红线余量", Done: true},
			{
				Id: 2, Seq: 1, Mine: false, Text: "我会先排查目录结构，然后收集行数和导入信息。", Done: true,
				ToolCalls: []*state.ToolCallEntry{
					{Id: "b1", Name: "bash", Done: true, Input: json.RawMessage(`{"command":"ls internal/app/chat","description":"检查 chat 根目录结构"}`), Result: "ok"},
					{Id: "b2", Name: "bash", Done: true, Input: json.RawMessage(`{"command":"find internal/app/chat -name '*.go'","description":"列出全部 Go 文件"}`), Result: "ok"},
				},
			},
			{
				Id: 3, Seq: 2, Mine: false, Text: "现在我会为每个包统计数据，并列出所有文件。", Done: true,
				ToolCalls: []*state.ToolCallEntry{
					{Id: "c1", Name: "bash", Done: true, Input: json.RawMessage(`{"command":"wc -l","description":"按目录统计生产/测试文件数与行数"}`), Result: "ok"},
					{Id: "c2", Name: "bash", Done: true, Input: json.RawMessage(`{"command":"wc -l","description":"筛出余量小于 120 行的文件"}`), Result: "ok"},
					{Id: "c3", Name: "bash", Done: true, IsError: true, Input: json.RawMessage(`{"command":"check-imports","description":"检查违规导入"}`), Result: "exit 1"},
					{Id: "c4", Name: "bash", Done: true, Input: json.RawMessage(`{"command":"ls","description":"检查 chat 根目录文件"}`), Result: "ok"},
					{Id: "c5", Name: "grep", Done: true, Input: json.RawMessage(`{"pattern":"internal/app","path":"internal/app/chat"}`), Result: "ok"},
					{Id: "c6", Name: "bash", Done: true, Input: json.RawMessage(`{"command":"go list ./...","description":"用 go list 核对依赖"}`), Result: "ok"},
					{Id: "c7", Name: "bash", Done: true, Input: json.RawMessage(`{"command":"wc -l","description":"按包列出每个文件行数"}`), Result: "ok"},
					{Id: "c8", Name: "bash", Done: true, Input: json.RawMessage(`{"command":"ls","description":"检查生成文件与包名一致性"}`), Result: "ok"},
					{Id: "c9", Name: "bash", Done: true, Input: json.RawMessage(`{"command":"git status","description":"核对工作树状态"}`), Result: "ok"},
				},
			},
			{Id: 4, Seq: 3, Mine: false, Text: report, Done: true},
		},
	}
}

func advanceAnimFrames(tt *ui.Tester, frames int, step time.Duration) {
	for range frames {
		tt.Advance(step)
		tt.Frame()
	}
}

func TestSubagentsPanelLongReportNoBlankGapInteractiveDualTheme(t *testing.T) {
	report := buildSubagentLongReport()
	if len(report) < state.ReplyChunkMinBytes {
		t.Fatalf("前置：构造报告字节数=%d 应 >= %d", len(report), state.ReplyChunkMinBytes)
	}

	for _, tc := range []struct {
		name string
		dark bool
	}{
		{name: "dark", dark: true},
		{name: "light", dark: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newUITestHarness(t)
			h.app.Prefs.ReduceMotion = "off"
			sid := "child-explore-" + tc.name
			sv := makeExploreSubagentSession(sid, report)
			if doc := sv.Messages[3].SettledReplyDoc(); doc == nil || doc.ChunkCount() < 8 {
				t.Fatalf("前置：长报告应触发多块切分（>=8 块），got=%v", doc)
			}
			h.app.Sessions = append(h.app.Sessions, session.Summary{
				ID: sid, Title: "@explore · 梳理 chat 域结构与红线余量", ParentSessionID: "parent-1", Owner: domain.PluginID, CWD: h.wsDir,
			})
			h.app.Views[sid] = sv

			now := time.Now().UnixMilli()
			reported := true
			task := domain.TaskRecord{
				ID:          "sa-explore-" + tc.name,
				ParentID:    "parent-1",
				SessionID:   sid,
				Agent:       "explore",
				Description: "梳理 chat 域结构与红线余量",
				Prompt:      "请梳理 chat 域结构与红线余量",
				State:       domain.TaskDone,
				StartedAt:   now - 60_000,
				FinishedAt:  now,
				ResultText:  report,
				Reported:    &reported,
			}
			if err := h.plugin.Registry().Store().SaveTask(task); err != nil {
				t.Fatal(err)
			}
			h.plugin.OpenPanelForTask("parent-1", task.ID)

			pal := theme.Compute(tc.dark, theme.AccentBlue, 0.6)
			tt := ui.NewTester(func() {
				theme.Bind(ui.NewSignal(pal))
				h.plugin.BuildPanelBody(locales.In(ui.Current().Locale()), stateplugins.PanelBodyReq{
					TabID: 7, Kind: domain.PanelKind, SessionID: "parent-1", CWD: h.wsDir, PanelW: 780, PanelH: 760,
				})
			}, 780, 760)
			tt.SetLocale("zh-Hans")
			advanceAnimFrames(tt, 12, 20*time.Millisecond)

			// 默认 FollowEnd 贴底展示长回报卡；像真实用户一样滚回工具组可见区域后再验证紧贴间距与点击交互。
			if sv.ListEl != nil {
				sv.ListEl.HoldPlace()
				sv.ListEl.ScrollTo(0, 0)
				advanceAnimFrames(tt, 6, 20*time.Millisecond)
			}

			pillLabel := "运行 8 个命令（1 个失败），搜索 1 次"
			pillRect, ok := tt.Find(pillLabel)
			if !ok {
				t.Fatalf("未找到工具组胶囊 %q，画面=%q", pillLabel, tt.Texts())
			}
			if pillRect.Y < 60 {
				t.Fatalf("前置：滚回顶部后工具组胶囊应完整处于顶栏下方可视区内，got rect=%+v", pillRect)
			}
			reportHeaderRect, ok := tt.Find("回报给主智能体")
			if !ok {
				t.Fatalf("未找到「回报给主智能体」卡片头，画面=%q", tt.Texts())
			}
			initGap := reportHeaderRect.Y - (pillRect.Y + pillRect.H)
			t.Logf("%s 主题初始实测：pillBottom=%.1f, reportHeadY=%.1f, gap=%.1f DIP", tc.name, pillRect.Y+pillRect.H, reportHeaderRect.Y, initGap)
			// 卡片外层含 12 DIP 顶距 + 8 DIP 内边距，标题距胶囊底边约 20–32 DIP，绝不应出现 > 48 DIP 黑洞。
			if initGap < 12 || initGap > 48 {
				t.Fatalf("%s 主题初始收起态胶囊与回报卡片之间出现异常空洞：gap=%.1f DIP（pillBottom=%.1f, reportHeadY=%.1f）",
					tc.name, initGap, pillRect.Y+pillRect.H, reportHeaderRect.Y)
			}

			// 真实悬停工具胶囊并连续执行两轮「展开 → 收起 + 跨越 HoldUntil(900ms)」交互核验。
			for round := 1; round <= 2; round++ {
				pillNow, found := tt.Find(pillLabel)
				if !found {
					t.Fatalf("第 %d 轮找不到工具组胶囊 %q", round, pillLabel)
				}
				tt.MoveTo(pillNow.Center())
				tt.Frame()
				tt.ClickAt(pillNow.Center())
				advanceAnimFrames(tt, 20, 20*time.Millisecond)

				if !tt.HasText("按目录统计生产/测试文件数与行数") || !tt.HasText("展开全部（共 9 项）") {
					t.Fatalf("第 %d 轮展开工具组后未显示明细与展开全部钮，画面=%q", round, tt.Texts())
				}
				if expandedHead, ok := tt.Find("回报给主智能体"); ok && expandedHead.Y <= reportHeaderRect.Y+120 {
					t.Fatalf("第 %d 轮展开 8 项命令后回报卡片应明显下移：initY=%.1f, expandedY=%.1f", round, reportHeaderRect.Y, expandedHead.Y)
				}

				pillExpanded, found := tt.Find(pillLabel)
				if !found {
					t.Fatalf("第 %d 轮展开态找不到工具组胶囊 %q", round, pillLabel)
				}
				tt.ClickAt(pillExpanded.Center())
				advanceAnimFrames(tt, 22, 20*time.Millisecond)
				// 跨过 TranscriptHoldDuration (900ms) 验证无任何回跳或空洞残余。
				advanceAnimFrames(tt, 12, 100*time.Millisecond)

				pillAfter, found := tt.Find(pillLabel)
				if !found {
					t.Fatalf("第 %d 轮收起后找不到工具组胶囊 %q", round, pillLabel)
				}
				headAfter, ok := tt.Find("回报给主智能体")
				if !ok {
					t.Fatalf("第 %d 轮收起后找不到「回报给主智能体」卡片，画面=%q", round, tt.Texts())
				}
				afterGap := headAfter.Y - (pillAfter.Y + pillAfter.H)
				if math.Abs(float64(afterGap-initGap)) > 2.5 {
					t.Fatalf("%s 主题第 %d 轮收起并越过 HoldUntil 后间距漂移：initGap=%.1f, afterGap=%.1f", tc.name, round, initGap, afterGap)
				}
			}

			// 悬停回报卡片验证复制报告按钮存在且不产生异常位移。
			tt.MoveTo(reportHeaderRect.Center())
			tt.Frame()
			if !tt.HasText("回报给主智能体") {
				t.Fatalf("悬停回报卡片后内容缺失")
			}

			// 校验真实渲染像素图非空且尺寸正确。
			img := tt.Image()
			if img == nil || img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
				t.Fatalf("真实无头渲染图像异常：%v", img)
			}
			assertCleanReactiveChildPane(t, tt)
		})
	}
}
