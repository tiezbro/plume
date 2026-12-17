// panel_dock_handover_motion_test.go 在开启完整动效（ReduceMotion="off"）下逐帧回归验证：
// 活跃计划 + 开启 EnvCard + 反复开关右侧面板时：
//  1. 任意中间帧主对话列宽 mainColW 严格单调变化，零 V 字折返与过压反弹；
//  2. 任意中间帧右侧面板宽 + 停靠栏有效占位宽绝不超过 max(panelW, dockW)，零双栏叠加碰撞；
//  3. 任意中间帧严禁底部计划卡与右侧停靠计划卡同时出现（零 1 帧双影）；
//  4. 动画落定后停钟回 0fps，且信号图 Untracked/StaticEffects 全空。
package shell

import (
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	setproviders "plume/internal/app/settings/providers"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	panelframe "plume/internal/app/panel/frame"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/llm"
)

func countVisiblePlanCards(h *harness, stepMarker string) int {
	count := 0
	for _, acc := range h.tester.AccessAll() {
		if acc.Role != ui.RoleText || acc.Bounds.W <= 0 || acc.Bounds.H <= 0 {
			continue
		}
		if strings.Contains(acc.Name, stepMarker) {
			count++
		}
	}
	return count
}

func TestPanelDockHandoverMotionMonotonicZeroCollisionAndZeroPlanGhost(t *testing.T) {
	h := newHarness(t)
	h.tester.Resize(1360, 860)
	h.app.SidebarOpen = true
	h.app.Prefs.SidebarWidth = 220
	h.app.Prefs.ReduceMotion = "off"
	h.app.Prefs.AutoTitle = state.BoolPtr(false)
	envPrefs := h.app.Prefs.EnvironmentCardPrefs()
	envPrefs.Open = true
	h.app.Prefs.EnvironmentCard = &envPrefs
	h.app.Signals.Notify(kit.DomainSettings)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)

	cwd := t.TempDir()
	now := time.Now().UnixMilli()
	const stepMarker = "核对右侧面板单调平滑交接"
	todosRaw, _ := json.Marshal(workflow.TodoDetails{
		Goal: "验证开关右侧面板时停靠栏与计划卡单调交接",
		Todos: []workflow.TodoItem{
			{ID: "s1", Content: "整理目标舞台宽", Status: workflow.TodoCompleted, DurationSec: 12},
			{ID: "s2", Content: stepMarker, Status: workflow.TodoInProgress},
			{ID: "s3", Content: "落定停钟验收", Status: workflow.TodoPending},
		},
	})
	seeded := seedTestSession(t, h, "交接动效测试", []llm.Message{
		{
			Role:      llm.RoleUser,
			Content:   []llm.Content{{Type: "text", Text: "请打开右侧面板测试交接"}},
			Timestamp: now - 30000,
		},
		{
			Role: llm.RoleAssistant,
			Content: []llm.Content{
				{Type: "text", Text: "正在按计划执行全部步骤。"},
				{Type: "tool_use", ID: "tc-todo-ho", Name: "todo_write", Input: todosRaw},
			},
			StopReason: llm.StopToolUse,
			Timestamp:  now - 20000,
		},
		{
			Role: llm.RoleUser,
			Content: []llm.Content{
				{Type: "tool_result", ToolUseID: "tc-todo-ho", Result: "ok", Details: todosRaw},
			},
			Timestamp: now - 15000,
		},
		{
			Role:       llm.RoleAssistant,
			Content:    []llm.Content{{Type: "text", Text: "正在推进第二步。"}},
			StopReason: llm.StopDone,
			Timestamp:  now - 5000,
		},
	})
	for i := range h.app.Sessions {
		if h.app.Sessions[i].ID == seeded.ID {
			h.app.Sessions[i].CWD = cwd
		}
	}
	h.app.sessions.OpenSession(seeded.ID)
	h.applyUntil("加载交接测试会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) >= 3
	})
	h.settle()
	cp := h.app.PrimaryPane()

	// 初始：打开右侧面板（宽 ~520px，导致 stageW < 1000，计划卡停靠在底部输入框上方）。
	h.app.Prefs.PanelWidth = 520
	_, _ = h.app.panelCtrl.Open(panelframe.OpenRequest{
		Kind:      state.PanelFiles,
		Scope:     statewf.PanelOwnerKey{WindowID: state.MainWindowID, SessionID: seeded.ID},
		Title:     "Files",
		OpenPanel: true,
	})
	h.app.Signals.Notify(kit.DomainLayout, kit.DomainPanel, kit.DomainChat, kit.DomainOverlays)
	for range 35 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
	}

	envSt := &h.app.MainWindow().EnvCard
	laneW := envSt.DockLaneWidth()
	if envSt.RightPlanDocked {
		t.Fatalf("初始面板打开（窄舞台）时 RightPlanDocked 应为 false")
	}
	saveShellAudit := func(name string) {
		dir := strings.TrimSpace(os.Getenv("PLUME_VISUAL_AUDIT_DIR"))
		if dir == "" {
			return
		}
		_ = os.MkdirAll(dir, 0o755)
		if f, err := os.Create(filepath.Join(dir, name)); err == nil {
			_ = png.Encode(f, h.tester.Image())
			_ = f.Close()
		}
	}
	saveShellAudit("shell_panel_open_1360.png")

	// 1. 触发关闭右侧面板（520 -> 0，舞台变宽 >= 1000，揭示 EnvCard + 计划卡移交右侧）。
	startMainW := cp.EnsureMainColWidth().Peek()
	panelframe.TogglePanel(&h.app.App, &h.app.panels.frame)
	h.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)

	prevMainW := startMainW
	maxPanelTarget := float32(520)
	midSaved := false
	for step := range 45 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()

		curMainW := cp.EnsureMainColWidth().Peek()
		ho := cp.EnsurePanelHandover().Peek()
		effDockW := max(float32(0), cp.StageW-curMainW)

		// 断言 1：关面板全程 mainColW 单调不减（允许 1.5px 浮点舍入），严禁 V 字倒车回缩。
		if curMainW < prevMainW-1.5 {
			t.Fatalf("关面板第 %d 帧 mainColW 发生倒车回缩：prev=%.1f cur=%.1f (panelW=%.1f effDockW=%.1f stageW=%.1f)",
				step, prevMainW, curMainW, ho.CurPanelW, effDockW, cp.StageW)
		}
		prevMainW = curMainW

		// 断言 2：任意帧右侧面板 + 停靠栏有效占位绝不超过 max(panelW, laneW) + 3px（零双栏叠加碰撞）。
		combined := ho.CurPanelW + effDockW
		limit := max(maxPanelTarget, laneW) + 3
		if combined > limit {
			t.Fatalf("关面板第 %d 帧发生双栏叠加碰撞：curPanelW(%.1f)+effDockW(%.1f)=%.1f > limit(%.1f)",
				step, ho.CurPanelW, effDockW, combined, limit)
		}

		if !midSaved && ho.CurPanelW > 120 && ho.CurPanelW < 380 {
			saveShellAudit("shell_panel_closing_mid.png")
			midSaved = true
		}
		// 断言 3：任意帧至多 1 张计划卡（绝无底部+右侧 1 帧双影）。
		if cards := countVisiblePlanCards(h, stepMarker); cards > 1 {
			var hits []string
			for _, acc := range h.tester.AccessAll() {
				if acc.Bounds.W > 0 && acc.Bounds.H > 0 && strings.Contains(acc.Name, stepMarker) {
					hits = append(hits, fmt.Sprintf("%v:%s@%+v", acc.Role, acc.Name, acc.Bounds))
				}
			}
			t.Fatalf("关面板第 %d 帧出现双计划卡重影：visiblePlanCards=%d ho=%+v envDocked=%v rightPlanDocked=%v compAlive=%v rightAlive=%v hits=%q",
				step, cards, ho, envSt.DockedActive, envSt.RightPlanDocked, envSt.IsComposerPlanAlive(), envSt.IsRightPlanAlive(), hits)
		}
	}
	if !envSt.RightPlanDocked || !envSt.DockedActive {
		t.Fatalf("关面板落定后 RightPlanDocked 与 DockedActive 均应为 true（rightPlan=%v docked=%v）", envSt.RightPlanDocked, envSt.DockedActive)
	}
	if os.Getenv("PLUME_VISUAL_AUDIT_DIR") != "" && !midSaved {
		t.Fatalf("关闭右侧面板未捕获到真实过渡中间帧（120 < curPanelW < 380），可能动效被意外跳过")
	}
	if cards := countVisiblePlanCards(h, stepMarker); cards != 1 {
		t.Fatalf("关面板落定后应稳定渲染 1 张右侧计划卡，实际 %d", cards)
	}
	saveShellAudit("shell_panel_closed_docked.png")

	// 2. 触发重新打开右侧面板（0 -> 520，停靠栏让位淡出 + 计划卡错峰移回底部）。
	prevMainW = cp.EnsureMainColWidth().Peek()
	panelframe.OpenPanel(&h.app.App, &h.app.panels.frame)
	h.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)

	for step := range 45 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()

		curMainW := cp.EnsureMainColWidth().Peek()
		ho := cp.EnsurePanelHandover().Peek()
		effDockW := max(float32(0), cp.StageW-curMainW)

		// 断言 1：开面板全程 mainColW 单调不增（允许 1.5px 浮点舍入），严禁先扩再缩或过压反弹。
		if curMainW > prevMainW+1.5 {
			t.Fatalf("开面板第 %d 帧 mainColW 发生反弹回扩：prev=%.1f cur=%.1f (panelW=%.1f effDockW=%.1f stageW=%.1f)",
				step, prevMainW, curMainW, ho.CurPanelW, effDockW, cp.StageW)
		}
		prevMainW = curMainW

		// 断言 2：零双栏叠加碰撞。
		combined := ho.CurPanelW + effDockW
		limit := max(maxPanelTarget, laneW) + 3
		if combined > limit {
			t.Fatalf("开面板第 %d 帧发生双栏叠加碰撞：curPanelW(%.1f)+effDockW(%.1f)=%.1f > limit(%.1f)",
				step, ho.CurPanelW, effDockW, combined, limit)
		}

		// 断言 3：零双计划卡重影。
		if cards := countVisiblePlanCards(h, stepMarker); cards > 1 {
			t.Fatalf("开面板第 %d 帧出现双计划卡重影：visiblePlanCards=%d", step, cards)
		}
	}
	if envSt.RightPlanDocked {
		t.Fatalf("开面板落定后 RightPlanDocked 应归为 false")
	}
	if cards := countVisiblePlanCards(h, stepMarker); cards != 1 {
		t.Fatalf("开面板落定后应稳定渲染 1 张底部计划卡，实际 %d", cards)
	}

	// 3. 中途反手打断测试：关面板滑到第 3 帧（~48ms）立即反手重新打开，验证零双栏碰撞、零双计划卡重影。
	panelframe.TogglePanel(&h.app.App, &h.app.panels.frame)
	h.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
	for step := range 3 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		curMainW := cp.EnsureMainColWidth().Peek()
		ho := cp.EnsurePanelHandover().Peek()
		effDockW := max(float32(0), cp.StageW-curMainW)
		if ho.CurPanelW+effDockW > max(maxPanelTarget, laneW)+3 {
			t.Fatalf("中途关面板第 %d 帧发生双栏碰撞", step)
		}
		if cards := countVisiblePlanCards(h, stepMarker); cards > 1 {
			t.Fatalf("中途关面板第 %d 帧出现双计划卡重影", step)
		}
	}
	panelframe.OpenPanel(&h.app.App, &h.app.panels.frame)
	h.app.Signals.Notify(kit.DomainPanel, kit.DomainLayout)
	for step := range 40 {
		h.tester.Advance(16 * time.Millisecond)
		h.tester.Frame()
		curMainW := cp.EnsureMainColWidth().Peek()
		ho := cp.EnsurePanelHandover().Peek()
		effDockW := max(float32(0), cp.StageW-curMainW)
		if ho.CurPanelW+effDockW > max(maxPanelTarget, laneW)+3 {
			t.Fatalf("反手重开第 %d 帧发生双栏碰撞", step)
		}
		if cards := countVisiblePlanCards(h, stepMarker); cards > 1 {
			t.Fatalf("反手重开第 %d 帧出现双计划卡重影", step)
		}
	}

	// 4. 落定后停钟回 0fps 且信号图全净。
	for range 12 {
		h.tester.Advance(32 * time.Millisecond)
		h.tester.Frame()
	}
	if h.tester.FrameRequested() {
		t.Fatalf("面板开关交接落定后应彻底停钟回 0fps，但仍有 FrameRequested")
	}
	if len(h.tester.Untracked()) > 0 || len(h.tester.StaticEffects()) > 0 {
		t.Fatalf("面板交接全过程信号图异常：untracked=%v staticEffects=%v", h.tester.Untracked(), h.tester.StaticEffects())
	}
}
