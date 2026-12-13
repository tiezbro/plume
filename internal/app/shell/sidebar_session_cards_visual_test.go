package shell

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	shellbuiltin "plume/internal/app/shell/builtin"
	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/core/agent"
	"plume/internal/core/session"
	pluginruntime "plume/internal/plugin/runtime"
)

func TestSidebarSessionStatusCardsVisualAndToggle(t *testing.T) {
	h := newSplitE2EHarness(t)
	h.app.Prefs.Theme = "dark"
	h.app.SidebarOpen = true

	pluginRT := pluginruntime.NewWithOptions(h.app.DataDir, h.app.RT.Dispatch, func(id string) bool {
		return h.app.RT.Config().IsPluginEnabled(id, true)
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pluginRT.Close(ctx)
	})
	h.app.pluginRT.Store(pluginRT)
	h.app.PluginSurfaces.SetActionCallback(pluginRT.OnAction)
	pluginRT.Attach(h.app.PluginSurfaces.SetSurfaces)
	h.app.initPluginUIManager(pluginRT, h.app.DataDir)
	if err := shellbuiltin.RegisterBuiltinContractPlugins(&h.app.App, pluginRT); err != nil {
		t.Fatalf("RegisterBuiltinContractPlugins 失败: %v", err)
	}
	shellbuiltin.AttachExternalRuntime(h.app.RT.Ext.Plugins, pluginRT)
	unregV2 := h.app.wirePluginRuntimeV2(pluginRT, h.app.RT.Data.Store)
	t.Cleanup(unregV2)

	h.applyUntil("plume.session-status-cards 预激活就绪", func() bool {
		for _, e := range pluginRT.CatalogSnapshot() {
			if e.ID == "plume.session-status-cards" && e.Phase == "ready" {
				return true
			}
		}
		return false
	})

	now := time.Now()
	h.app.Sessions = []session.Summary{
		{ID: "sc-wait-1", Title: "审批等待卡片示例任务", MessageCount: 4, UpdatedAt: now.UnixMilli()},
		{ID: "sc-run-1", Title: "Codex 插件上下文限制问题", MessageCount: 2, UpdatedAt: now.UnixMilli()},
		{ID: "sc-done-1", Title: "Codeany AGY Integration Analysis", MessageCount: 6, UpdatedAt: now.Add(-2 * time.Minute).UnixMilli()},
		{ID: "sc-idle-1", Title: "常规历史会话", MessageCount: 3, UpdatedAt: now.Add(-20 * time.Minute).UnixMilli()},
	}
	h.app.CurrentID = "sc-idle-1"
	h.app.Views["sc-wait-1"] = &state.SessionView{Id: "sc-wait-1", Cancel: func() {}}
	h.app.Views["sc-run-1"] = &state.SessionView{Id: "sc-run-1", Cancel: func() {}}
	h.app.AgentRuntime.Approvals = []*state.PendingApproval{
		{Req: agent.ApprovalRequest{ID: "ap-1", SessionID: "sc-wait-1", ToolName: "bash"}},
	}
	h.app.SessionList.Activity["sc-done-1"] = state.ActivityDone

	shellbuiltin.PublishEvent(&h.app.App, stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnStarted,
		SessionID: "sc-wait-1",
		Timestamp: now.Add(-(time.Minute + 43*time.Second)),
	})
	shellbuiltin.PublishEvent(&h.app.App, stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnStarted,
		SessionID: "sc-run-1",
		Timestamp: now.Add(-45 * time.Second),
	})
	shellbuiltin.PublishEvent(&h.app.App, stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnStarted,
		SessionID: "sc-done-1",
		Timestamp: now.Add(-3 * time.Minute),
	})
	shellbuiltin.PublishEvent(&h.app.App, stateplugins.SessionEvent{
		Kind:      stateplugins.EventTurnFinished,
		SessionID: "sc-done-1",
		Outcome:   "completed",
		Timestamp: now.Add(-33 * time.Second),
	})

	h.notifyAll()
	// 等待纯契约插件经 InMemoryTransport + uibatch 投递两张卡片快照并完成渲染。
	h.applyUntil("待审批 01:43 与已完成 02:27 胶囊渲染就绪", func() bool {
		return h.tester.HasText("01:43") && h.tester.HasText("02:27")
	})
	h.settle()
	h.tester.Frame()

	// 待审批行展示琥珀色定格胶囊 01:43，已完成行展示绿色耗时胶囊 02:27，运行中行保持原生样式不显示计时胶囊。
	if !h.tester.HasText("01:43") {
		t.Fatalf("待审批会话未渲染琥珀色定格计时胶囊 01:43，实际文本=%q", h.tester.Texts())
	}
	if !h.tester.HasText("02:27") {
		t.Fatalf("已完成会话未渲染绿色耗时胶囊 02:27，实际文本=%q", h.tester.Texts())
	}
	if h.tester.HasText("00:45") {
		t.Fatalf("运行中会话不应渲染插件计时胶囊，实际文本=%q", h.tester.Texts())
	}

	img := h.tester.Image()
	if outPath := os.Getenv("PLUME_SESSION_CARDS_PREVIEW"); outPath != "" {
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err == nil {
			if f, err := os.Create(outPath); err == nil {
				_ = png.Encode(f, img)
				_ = f.Close()
			}
		}
	}
	waitRect, ok := h.tester.Find("审批等待卡片示例任务")
	if !ok {
		t.Fatal("未找到待审批会话行")
	}
	waitAmberCount := 0
	for y := int(waitRect.Y) - 6; y <= int(waitRect.Y+waitRect.H)+6; y++ {
		for x := int(waitRect.X) - 10; x <= int(waitRect.X)+220; x++ {
			if x < 0 || y < 0 || x >= img.Bounds().Dx() || y >= img.Bounds().Dy() {
				continue
			}
			r, g, b, _ := img.At(x, y).RGBA()
			if r>>8 > (b>>8)+25 && g>>8 > (b>>8)+12 && r>>8 >= g>>8 {
				waitAmberCount++
			}
		}
	}
	if waitAmberCount == 0 {
		t.Fatal("待审批会话卡片应渲染琥珀色描边/底色像素")
	}

	doneRect, ok := h.tester.Find("Codeany AGY Integration Analysis")
	if !ok {
		t.Fatal("未找到已完成会话行")
	}
	doneGreenCount := 0
	for y := int(doneRect.Y) - 6; y <= int(doneRect.Y+doneRect.H)+6; y++ {
		for x := int(doneRect.X) - 10; x <= int(doneRect.X)+220; x++ {
			if x < 0 || y < 0 || x >= img.Bounds().Dx() || y >= img.Bounds().Dy() {
				continue
			}
			r, g, b, _ := img.At(x, y).RGBA()
			if g>>8 > (r>>8)+18 && g>>8 > b>>8 {
				doneGreenCount++
			}
		}
	}
	if doneGreenCount == 0 {
		t.Fatal("已完成会话卡片应渲染绿色描边/底色像素")
	}

	// 热停用插件后，待审批琥珀胶囊与绿色完成胶囊均立即消失并恢复默认侧栏样式。
	if err := shellbuiltin.SetPluginEnabled(&h.app.App, &h.app.builtinHost, "plume.session-status-cards", false); err != nil {
		t.Fatalf("热停用 plume.session-status-cards 失败: %v", err)
	}
	h.applyUntil("热停用后清除所有会话状态卡片胶囊", func() bool {
		return !h.tester.HasText("01:43") && !h.tester.HasText("02:27")
	})
	h.settle()
	if h.tester.HasText("01:43") || h.tester.HasText("02:27") {
		t.Fatalf("热停用后不应残留待审批或完成胶囊，实际文本=%q", h.tester.Texts())
	}
}
