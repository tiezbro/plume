// panel_test.go 验证 V12 BuildPanel 行为：双语明暗空态零重建、本地子会话 BuildChild 委托、
// 纯净单智能体 AI Mascot 头部（零顶部筛选芯片条/任务换行条/下拉菜单）与窄宽防重叠、
// 停止 RPC 及错误横幅、外部引擎原生只读活动流、长简报折叠展开、结构化回报与纯错误无复制按钮、高频事件稳定性及响应式零违规。
package subagents

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

type panelTestRPC struct {
	method string
	args   map[string]any
}

type panelDraftCall struct {
	parentID string
	text     string
	toast    string
}

type panelTestHarness struct {
	calls        []panelTestRPC
	callErr      map[string]error
	stateResp    json.RawMessage
	emit         func(topic string, payload json.RawMessage)
	unsubCnt     int
	builtIDs     []string
	lastChildCfg ChildPaneConfig
	drafts       []panelDraftCall
}

func newPanelTestHarness() *panelTestHarness {
	return &panelTestHarness{callErr: map[string]error{}}
}

func (h *panelTestHarness) view(sessionID string, initPayload any, shownSig *ui.Signal[bool]) pluginsurface.View {
	var initRaw json.RawMessage
	if initPayload != nil {
		initRaw = marshalJSON(initPayload)
	}
	var shown ui.Reader[bool]
	if shownSig != nil {
		shown = shownSig
	}
	return pluginsurface.View{
		PluginID:       "builtin.collab.subagents",
		SurfaceID:      "panel-main",
		PaneID:         "pane-0",
		TabID:          1,
		SessionID:      sessionID,
		InitialContext: initRaw,
		Shown:          shown,
		Call: func(method string, args json.RawMessage, done func(json.RawMessage, error)) {
			var parsed map[string]any
			_ = json.Unmarshal(args, &parsed)
			h.calls = append(h.calls, panelTestRPC{method: method, args: parsed})
			if err := h.callErr[method]; err != nil {
				done(nil, err)
				return
			}
			if method == topicChildSessionState && len(h.stateResp) > 0 {
				done(h.stateResp, nil)
				return
			}
			done(json.RawMessage(`{"ok":true}`), nil)
		},
		Subscribe: func(receive func(topic string, payload json.RawMessage)) func() {
			h.emit = receive
			return func() { h.unsubCnt++ }
		},
	}
}

func (h *panelTestHarness) deps() Deps {
	return Deps{
		BuildChild: func(childSessionID string, cfg ChildPaneConfig) {
			h.builtIDs = append(h.builtIDs, childSessionID)
			h.lastChildCfg = cfg
			ui.Column().Key("test-child-wrap-" + childSessionID).Children(func() {
				if childSessionID == "" && cfg.EmptySlot != nil {
					cfg.EmptySlot()
					return
				}
				ui.Text("CHILD_STREAM:" + childSessionID).Key("test-child-" + childSessionID)
				if cfg.RenderTurnFooter != nil {
					cfg.RenderTurnFooter(480)
				}
			})
		},
		EngineMeta: func(provider string) (string, string, bool) {
			if provider == "nova" {
				return "Nova Engine", "sparkles", true
			}
			return "", "", false
		},
		DraftInParent: func(parentSessionID, text, toast string) {
			h.drafts = append(h.drafts, panelDraftCall{parentID: parentSessionID, text: text, toast: toast})
		},
	}
}

func mountPanelTester(
	t *testing.T, v pluginsurface.View, deps Deps, width, height float32, darkSig *ui.Signal[bool], outerBuilds *int,
) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() {
		if outerBuilds != nil {
			*outerBuilds++
		}
		palMemo := ui.NewMemo(func() theme.Palette {
			pal := theme.Compute(darkSig.Get(), theme.AccentBlue, 0.6)
			pal.Reduced = true
			return pal
		})
		theme.Bind(palMemo)
		ui.Box().Key("panel-test-host").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			BuildPanel(v, deps)
		})
	}, width, height)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()
	return tt
}

func TestPanelEmptyStateDualThemeAndLocale(t *testing.T) {
	darkSig := ui.NewSignal(false)
	outerBuilds := 0

	// 1. 无当前会话：展示「先打开一个对话」；不拉取无关空态后切换双语与明暗，确认零重建。
	hNoSess := newPanelTestHarness()
	tt := mountPanelTester(t, hNoSess.view("", nil, nil), hNoSess.deps(), 460, 620, darkSig, &outerBuilds)
	if !tt.HasText("先打开一个对话") {
		t.Fatalf("expected no-session empty prompt, got texts=%q", tt.Texts())
	}
	if len(hNoSess.calls) != 1 || hNoSess.calls[0].method != topicChildSessionState {
		t.Fatalf("expected single initial child_session.state pull, got %+v", hNoSess.calls)
	}

	tt.SetLocale("en")
	tt.Frame()
	if !tt.HasText("Open a conversation first") {
		t.Fatalf("expected English empty prompt after hot locale switch, got texts=%q", tt.Texts())
	}

	// 推入会话 ID 但无子任务：响应式切换为有会话空态。
	hNoSess.emit(topicChildSessionState, marshalJSON(pluginapi.ChildSessionViewState{ParentSessionID: "sess-1"}))
	tt.Frame()
	if !tt.HasText("No sub-agents yet") {
		t.Fatalf("expected session empty prompt in English, got texts=%q", tt.Texts())
	}

	tt.SetLocale("zh-Hans")
	darkSig.Set(true)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("还没有派出子 Agent") {
		t.Fatalf("expected Chinese empty prompt after dark+zh hot switch, got texts=%q", tt.Texts())
	}
	if outerBuilds != 1 {
		t.Fatalf("expected zero outer rebuilds on theme/locale toggle, got %d", outerBuilds)
	}
	settingsAssertCleanReactive(t, tt)
}

func TestPanelLocalChildSessionPureSingleHeaderAndStop(t *testing.T) {
	darkSig := ui.NewSignal(false)
	shownSig := ui.NewSignal(true)
	h := newPanelTestHarness()

	initPayload := map[string]any{
		"parentSessionId": "sess-parent",
		"sessionId":       "child-1",
		"taskId":          "sa-1",
		"activeTabId":     "sa-1",
		"title":           "检索配置路径",
		"subtitle":        "explore",
		"state":           pluginapi.CollabTaskStateRunning,
		"origin":          pluginapi.CollabTaskOriginLocal,
		"tasks": []pluginapi.CollabTaskSnapshot{
			{
				ID: "sa-1", ToolCallID: "tc-1", ParentSessionID: "sess-parent", ChildSessionID: "child-1",
				Agent: "explore", Description: "检索配置路径", State: pluginapi.CollabTaskStateRunning,
				Origin: pluginapi.CollabTaskOriginLocal, CreatedAt: 1000, StartedAt: 1000, ToolCallCount: 3,
			},
			{
				ID: "sa-2", ToolCallID: "tc-2", ParentSessionID: "sess-parent", ChildSessionID: "child-2",
				Agent: "review", Description: "审查差异风险", State: pluginapi.CollabTaskStateDone,
				Origin: pluginapi.CollabTaskOriginLocal, CreatedAt: 8000, StartedAt: 8000, FinishedAt: 20000,
			},
		},
		"rounds": []RoundWindow{
			{RoundIdx: 0, StartMs: 900, EndMs: 5000, ToolCallIDs: []string{"tc-1"}},
			{RoundIdx: 1, StartMs: 7500, EndMs: 0, ToolCallIDs: []string{"tc-2"}},
		},
	}

	tt := mountPanelTester(t, h.view("sess-parent", initPayload, shownSig), h.deps(), 480, 640, darkSig, nil)
	if !tt.HasText("CHILD_STREAM:child-1") {
		t.Fatalf("expected deps.BuildChild(child-1) mounted, texts=%q", tt.Texts())
	}
	if !tt.HasText("@explore") || !tt.HasText("检索配置路径") {
		t.Fatalf("expected single-agent header info, texts=%q", tt.Texts())
	}

	// 防回退断言：严格回归 c9e681b7 纯净单智能体 AI Mascot 详情头，绝不得渲染顶部轮次/状态筛选芯片条或任务换行条。
	for _, forbidden := range []string{"全部轮次", "All rounds", "第 1 轮 (1)", "第 2 轮 (1)", "全部 (2)", "审查差异风险"} {
		if tt.HasText(forbidden) {
			t.Fatalf("V12 panel must not render top filter/task chip strip (found %q), texts=%q", forbidden, tt.Texts())
		}
	}

	// 通过 child_session.updated 切换至 sa-2 后，纯净详情头与 BuildChild 同步切换至 child-2。
	h.emit(topicChildSessionUpdated, marshalJSON(map[string]any{
		"parentSessionId": "sess-parent",
		"sessionId":       "child-2",
		"taskId":          "sa-2",
		"activeTabId":     "sa-2",
		"title":           "审查差异风险",
		"subtitle":        "review",
		"state":           pluginapi.CollabTaskStateDone,
		"origin":          pluginapi.CollabTaskOriginLocal,
	}))
	tt.Frame()
	if !tt.HasText("CHILD_STREAM:child-2") || !tt.HasText("@review") || !tt.HasText("审查差异风险") {
		t.Fatalf("expected panel switched cleanly to sa-2 via child_session.updated, texts=%q", tt.Texts())
	}

	// 切回运行中的 sa-1 测试停止 RPC 失败不吞错与成功流转。
	h.emit(topicChildSessionUpdated, marshalJSON(map[string]any{
		"parentSessionId": "sess-parent",
		"sessionId":       "child-1",
		"taskId":          "sa-1",
		"title":           "检索配置路径",
		"subtitle":        "explore",
		"state":           pluginapi.CollabTaskStateRunning,
		"origin":          pluginapi.CollabTaskOriginLocal,
	}))
	tt.Frame()
	h.callErr[rpcSubagentsStopTask] = errors.New("stop rpc timeout")
	if err := tt.Click("停止"); err != nil {
		t.Fatalf("click stop button failed: %v", err)
	}
	tt.Frame()
	tt.Frame()
	if !tt.HasText("stop rpc timeout") {
		t.Fatalf("expected inline error banner on stop RPC failure, texts=%q", tt.Texts())
	}

	delete(h.callErr, rpcSubagentsStopTask)
	if err := tt.Click("停止"); err != nil {
		t.Fatalf("click stop retry failed: %v", err)
	}
	tt.Frame()
	foundStop := false
	for _, call := range h.calls {
		if call.method == rpcSubagentsStopTask && call.args["taskId"] == "sa-1" {
			foundStop = true
		}
	}
	if !foundStop {
		t.Fatalf("expected subagents.stop_task RPC for sa-1, calls=%+v", h.calls)
	}

	// 推送 child_session.updated 将 sa-1 置为已停止：停止按钮消失。
	h.emit(topicChildSessionUpdated, marshalJSON(map[string]any{
		"parentSessionId": "sess-parent",
		"sessionId":       "child-1",
		"taskId":          "sa-1",
		"title":           "检索配置路径",
		"subtitle":        "explore",
		"state":           pluginapi.CollabTaskStateStopped,
		"origin":          pluginapi.CollabTaskOriginLocal,
	}))
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "停止"); ok {
		t.Fatalf("stop button must disappear once task reaches stopped state")
	}

	// 切换 Shown=false 触发手动关闭记录且不产生响应式违规。
	shownSig.Set(false)
	tt.Frame()
	settingsAssertCleanReactive(t, tt)
}

func TestPanelProviderNativeReadOnlyActivityBriefFadeAndReport(t *testing.T) {
	darkSig := ui.NewSignal(false)
	h := newPanelTestHarness()
	longPrompt := strings.Repeat("检查架构边界并记录可复现证据。\n", 14)

	initPayload := map[string]any{
		"parentSessionId": "sess-parent",
		"sessionId":       "",
		"taskId":          "sa-native-1",
		"title":           "外部引擎深度巡检",
		"subtitle":        "review",
		"state":           pluginapi.CollabTaskStateRunning,
		"origin":          pluginapi.CollabTaskOriginProviderNative,
		"provider":        "nova",
		"readOnly":        true,
		"prompt":          longPrompt,
		"currentActivity": "正在分析依赖图",
		"activityLog":     []string{"读取模块清单", "扫描 AST 规则"},
		"badges":          []pluginapi.ChildSessionBadge{{ID: "model", Label: "nova-1"}},
		"yielded": json.RawMessage(`{
			"passed": true,
			"summary": "巡检已完成核心路径扫描",
			"findings": [
				{"severity": "note", "title": "补充注释", "file": "doc.go", "line": 3},
				{"severity": "high", "title": "越界导入风险", "file": "view.go", "line": 19}
			],
			"risks": [],
			"nested": {"scope": "views"}
		}`),
		"yieldWarnings": []string{"extra field ignored"},
	}

	tt := mountPanelTester(t, h.view("sess-parent", initPayload, nil), h.deps(), 500, 760, darkSig, nil)
	if len(h.builtIDs) != 0 {
		t.Fatalf("provider_native read-only task must not call deps.BuildChild, got %v", h.builtIDs)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "停止"); ok {
		t.Fatalf("provider_native task must never show stop button even while running")
	}
	if !tt.HasText("Nova Engine · nova-1 · 2 条记录") {
		t.Fatalf("expected native activity header with EngineMeta + model + log count, texts=%q", tt.Texts())
	}
	if !tt.HasText("由 Nova Engine 自主运行，请在主对话中沟通") {
		t.Fatalf("expected native read-only footer notice, texts=%q", tt.Texts())
	}

	// 长任务简报默认折叠并挂载 edgefade，点击「展开全部」可切换为「收起」。
	if !tt.HasText("展开全部") {
		t.Fatalf("expected collapsed long prompt toggle '展开全部', texts=%q", tt.Texts())
	}
	if err := tt.Click("展开全部"); err != nil {
		t.Fatalf("click expand brief failed: %v", err)
	}
	tt.Frame()
	if !tt.HasText("收起") {
		t.Fatalf("expected expanded toggle '收起', texts=%q", tt.Texts())
	}

	// 结构化报告：passed 徽标、空列表「无」、严重度高危排在提示前、告警框与复制报告按钮。
	joined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joined, "通过") || !strings.Contains(joined, "无") || !strings.Contains(joined, "extra field ignored") {
		t.Fatalf("structured report missing expected sections:\n%s", joined)
	}
	if strings.Index(joined, "越界导入风险") > strings.Index(joined, "补充注释") {
		t.Fatalf("expected high finding rendered before note finding:\n%s", joined)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "复制报告"); !ok {
		t.Fatalf("expected report copy button present")
	}
	if err := tt.Click("复制报告"); err != nil {
		t.Fatalf("click copy report failed: %v", err)
	}
	tt.Frame()
	if clip := tt.Clipboard(); !strings.Contains(clip, "[HIGH]") || !strings.Contains(clip, "越界导入风险") {
		t.Fatalf("expected structured report copied to clipboard, got %q", clip)
	}

	// 切换为纯错误任务（无结构化结果与正文）：必须不展示无意义的复制报告按钮。
	h.emit(topicChildSessionUpdated, marshalJSON(map[string]any{
		"parentSessionId": "sess-parent",
		"taskId":          "sa-err-only",
		"title":           "失败任务",
		"subtitle":        "verify",
		"state":           pluginapi.CollabTaskStateFailed,
		"errorText":       "remote engine crashed",
	}))
	tt.Frame()
	tt.Frame()
	if !tt.HasText("remote engine crashed") {
		t.Fatalf("expected pure error message visible, texts=%q", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "复制报告"); ok {
		t.Fatalf("pure error section must not render copy report button")
	}

	darkSig.Set(true)
	tt.Frame()
	settingsAssertCleanReactive(t, tt)
}

func TestPanelNarrowHeaderNoOverlapAndHighFreqStability(t *testing.T) {
	darkSig := ui.NewSignal(false)
	outerBuilds := 0
	h := newPanelTestHarness()

	initPayload := map[string]any{
		"parentSessionId": "sess-narrow",
		"sessionId":       "child-narrow",
		"taskId":          "sa-narrow",
		"title":           "非常非常长的子智能体任务标题用于验证三百二十像素窄宽度下省略号截断且不挤压按钮",
		"subtitle":        "explore",
		"state":           pluginapi.CollabTaskStateRunning,
		"origin":          pluginapi.CollabTaskOriginLocal,
		"currentActivity": "正在读取超长路径 internal/app/state/extensions/views/collab/subagents/panel.go",
	}

	tt := mountPanelTester(t, h.view("sess-narrow", initPayload, nil), h.deps(), 320, 560, darkSig, &outerBuilds)
	titleBounds, okTitle := tt.Find("非常非常长的子智能体任务标题用于验证三百二十像素窄宽度下省略号截断且不挤压按钮")
	stopInfo, okStop := tt.AccessByRole(ui.RoleButton, "停止")
	if !okTitle || !okStop {
		t.Fatalf("expected narrow header title & stop elements, okTitle=%v okStop=%v texts=%q", okTitle, okStop, tt.Texts())
	}
	stopBounds := stopInfo.Bounds
	if stopBounds.X+stopBounds.W > 320.5 {
		t.Fatalf("stop button overflowed 320px narrow header: %+v", stopBounds)
	}
	if titleBounds.X+titleBounds.W > stopBounds.X+0.5 {
		t.Fatalf("header title overlapped stop button: title=%+v stop=%+v", titleBounds, stopBounds)
	}

	// 高频推送 20 次 child_session.updated，确认无外层重建且头部坐标稳定。
	for i := 0; i < 20; i++ {
		h.emit(topicChildSessionUpdated, marshalJSON(map[string]any{
			"parentSessionId": "sess-narrow",
			"sessionId":       "child-narrow",
			"taskId":          "sa-narrow",
			"title":           "非常非常长的子智能体任务标题用于验证三百二十像素窄宽度下省略号截断且不挤压按钮",
			"subtitle":        "explore",
			"state":           pluginapi.CollabTaskStateRunning,
			"origin":          pluginapi.CollabTaskOriginLocal,
			"currentActivity": fmt.Sprintf("高频活动帧 #%d", i+1),
		}))
		tt.Frame()
	}
	afterTitle, _ := tt.Find("非常非常长的子智能体任务标题用于验证三百二十像素窄宽度下省略号截断且不挤压按钮")
	if afterTitle.Y != titleBounds.Y {
		t.Fatalf("header title Y shifted under high-frequency updates: before=%v after=%v", titleBounds.Y, afterTitle.Y)
	}
	if outerBuilds != 1 {
		t.Fatalf("expected zero outer rebuilds across 20 rapid updates, got %d", outerBuilds)
	}
	settingsAssertCleanReactive(t, tt)
}

func TestPanelWayBackDraftInParentAndVisibility(t *testing.T) {
	darkSig := ui.NewSignal(false)

	// 1. 失败且不可续跑任务：显示「重新派发」，点击后通过 deps.DraftInParent 填入草稿（含原 Prompt，不自动发送），按钮切换禁用「已放入输入框」。
	hFail := newPanelTestHarness()
	failPayload := map[string]any{
		"parentSessionId": "sess-parent",
		"taskId":          "sa-fail-1",
		"title":           "检查迁移脚本",
		"subtitle":        "verify",
		"state":           pluginapi.CollabTaskStateFailed,
		"origin":          pluginapi.CollabTaskOriginLocal,
		"prompt":          "请核验全部 SQL 迁移脚本。",
		"errorText":       "verification failed",
		"resumable":       false,
	}
	ttFail := mountPanelTester(t, hFail.view("sess-parent", failPayload, nil), hFail.deps(), 480, 640, darkSig, nil)
	if !ttFail.HasText("重新派发") {
		t.Fatalf("failed local task must show '重新派发' WayBack button, texts=%q", ttFail.Texts())
	}
	if err := ttFail.Click("重新派发"); err != nil {
		t.Fatalf("click WayBack redispatch failed: %v", err)
	}
	ttFail.Frame()
	if len(hFail.drafts) != 1 || hFail.drafts[0].parentID != "sess-parent" ||
		!strings.Contains(hFail.drafts[0].text, "@verify") ||
		!strings.Contains(hFail.drafts[0].text, "请核验全部 SQL 迁移脚本。") ||
		hFail.drafts[0].toast == "" {
		t.Fatalf("unexpected DraftInParent call for redispatch: %+v", hFail.drafts)
	}
	if !ttFail.HasText("已放入输入框") {
		t.Fatalf("WayBack button must transition to '已放入输入框' after click, texts=%q", ttFail.Texts())
	}
	// 再次点击不得重复调用 DraftInParent。
	_ = ttFail.Click("已放入输入框")
	ttFail.Frame()
	if len(hFail.drafts) != 1 {
		t.Fatalf("disabled WayBack button must not re-fire DraftInParent, got %d calls", len(hFail.drafts))
	}
	settingsAssertCleanReactive(t, ttFail)

	// 2. 可续跑未完成任务（或已停止可续跑本地子会话任务）：显示「接着跑」，点击后填入 resume 草稿；切换为正常完成或外部引擎原生时严禁显示。
	hResume := newPanelTestHarness()
	resumePayload := map[string]any{
		"parentSessionId": "sess-parent",
		"sessionId":       "child-r1",
		"taskId":          "sa-res-1",
		"title":           "审计接口契约",
		"subtitle":        "review",
		"state":           pluginapi.CollabTaskStateStopped,
		"origin":          pluginapi.CollabTaskOriginLocal,
		"resumable":       true,
	}
	ttRes := mountPanelTester(t, hResume.view("sess-parent", resumePayload, nil), hResume.deps(), 480, 640, darkSig, nil)
	if !ttRes.HasText("接着跑") {
		t.Fatalf("stopped resumable local task must show '接着跑' WayBack button, texts=%q", ttRes.Texts())
	}
	if err := ttRes.Click("接着跑"); err != nil {
		t.Fatalf("click WayBack continue failed: %v", err)
	}
	ttRes.Frame()
	if len(hResume.drafts) != 1 || !strings.Contains(hResume.drafts[0].text, "resume") || !strings.Contains(hResume.drafts[0].text, "sa-res-1") {
		t.Fatalf("unexpected DraftInParent resume payload: %+v", hResume.drafts)
	}
	if !ttRes.HasText("已放入输入框") {
		t.Fatalf("expected '已放入输入框' after resume WayBack click, texts=%q", ttRes.Texts())
	}

	// 正常完成任务（Done 且非 incomplete）绝不显示 WayBack 按钮。
	hResume.emit(topicChildSessionUpdated, marshalJSON(map[string]any{
		"parentSessionId": "sess-parent",
		"sessionId":       "child-r1",
		"taskId":          "sa-done-1",
		"title":           "已正常完成的任务",
		"subtitle":        "explore",
		"state":           pluginapi.CollabTaskStateDone,
		"origin":          pluginapi.CollabTaskOriginLocal,
		"resumable":       true,
	}))
	ttRes.Frame()
	if ttRes.HasText("接着跑") || ttRes.HasText("重新派发") || ttRes.HasText("已放入输入框") {
		t.Fatalf("normal completed task must never show WayBack button, texts=%q", ttRes.Texts())
	}

	// 外部引擎原生失败任务也绝不显示 WayBack 按钮。
	hResume.emit(topicChildSessionUpdated, marshalJSON(map[string]any{
		"parentSessionId": "sess-parent",
		"taskId":          "sa-native-fail",
		"title":           "外部引擎失败",
		"subtitle":        "review",
		"state":           pluginapi.CollabTaskStateFailed,
		"origin":          pluginapi.CollabTaskOriginProviderNative,
		"provider":        "nova",
		"errorText":       "remote error",
	}))
	ttRes.Frame()
	if ttRes.HasText("接着跑") || ttRes.HasText("重新派发") {
		t.Fatalf("provider_native task must never show WayBack button, texts=%q", ttRes.Texts())
	}
	settingsAssertCleanReactive(t, ttRes)
}

func TestPanelSubagentChildPaneHooksParity(t *testing.T) {
	darkSig := ui.NewSignal(false)
	h := newPanelTestHarness()
	donePayload := map[string]any{
		"parentSessionId": "sess-parent",
		"sessionId":       "child-hooks-1",
		"taskId":          "sa-hooks-1",
		"title":           "检查回归风险",
		"subtitle":        "review",
		"state":           pluginapi.CollabTaskStateDone,
		"origin":          pluginapi.CollabTaskOriginLocal,
		"prompt":          "请核对所有变更并输出结构化结论。",
		"resultText":      "全部检查通过，无阻断问题。",
		"yielded":         map[string]any{"passed": true, "summary": "全部检查通过，无阻断问题。"},
	}

	tt := mountPanelTester(t, h.view("sess-parent", donePayload, nil), h.deps(), 480, 640, darkSig, nil)
	cfg := h.lastChildCfg
	if !cfg.ComposerDisabled || !cfg.ReadOnlyModelBadge {
		t.Fatalf("done local subagent must disable composer and keep read-only model badge, got %+v", cfg)
	}
	if cfg.ModelBadgeTip == "" || cfg.Placeholder == "" {
		t.Fatalf("expected non-empty ModelBadgeTip and Placeholder, got tip=%q ph=%q", cfg.ModelBadgeTip, cfg.Placeholder)
	}
	if cfg.EmptySlot == nil || cfg.RenderFirstUserMsg == nil || cfg.RenderTurnFooter == nil || cfg.FilterReplyText == nil {
		t.Fatalf("all 6 ChildPaneConfig hooks must be non-nil: %+v", cfg)
	}
	// RenderTurnFooter 已自动挂载结构化报告摘要。
	if !tt.HasText("全部检查通过，无阻断问题。") {
		t.Fatalf("RenderTurnFooter must display structured report summary, texts=%q", tt.Texts())
	}
	// FilterReplyText 对匹配结构化结论的终末回复应去重返回空串，对非终末或不同正文应保留。
	if got := cfg.FilterReplyText(1, true, "全部检查通过，无阻断问题。"); got != "" {
		t.Fatalf("expected duplicate final reply suppressed, got %q", got)
	}
	if got := cfg.FilterReplyText(1, false, "全部检查通过，无阻断问题。"); got == "" {
		t.Fatalf("non-last reply must not be suppressed")
	}
	if got := cfg.FilterReplyText(1, true, "补充细节说明"); got != "补充细节说明" {
		t.Fatalf("unrelated reply must be preserved, got %q", got)
	}

	// 验证 RenderFirstUserMsg 在子流中用任务简报替换首条用户消息。
	var renderedBrief bool
	ttBrief := ui.NewTester(func() {
		palSig := ui.NewSignal(theme.Compute(false, theme.AccentBlue, 0.6))
		theme.Bind(palSig)
		renderedBrief = cfg.RenderFirstUserMsg("", 1, 440)
	}, 460, 260)
	ttBrief.SetLocale("zh-Hans")
	ttBrief.Frame()
	if !renderedBrief || !ttBrief.HasText("请核对所有变更并输出结构化结论。") {
		t.Fatalf("RenderFirstUserMsg must render collapsible task brief, rendered=%v texts=%q", renderedBrief, ttBrief.Texts())
	}

	// 运行态切换：ComposerDisabled 变为 false，Placeholder 切为插话提示。
	h.emit(topicChildSessionUpdated, marshalJSON(map[string]any{
		"parentSessionId": "sess-parent",
		"sessionId":       "child-hooks-1",
		"taskId":          "sa-hooks-1",
		"title":           "检查回归风险",
		"subtitle":        "review",
		"state":           pluginapi.CollabTaskStateRunning,
		"origin":          pluginapi.CollabTaskOriginLocal,
	}))
	tt.Frame()
	if h.lastChildCfg.ComposerDisabled || !strings.Contains(h.lastChildCfg.Placeholder, "插话") {
		t.Fatalf("running subagent must enable steer composer with steer placeholder, got %+v", h.lastChildCfg)
	}
	settingsAssertCleanReactive(t, tt)
}
