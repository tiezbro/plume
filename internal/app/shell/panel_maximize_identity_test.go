// panel_maximize_identity_test.go 验证面板最大化往返及三个关闭入口保持主输入框实例且露出正文。
package shell

import (
	panelframe "plume/internal/app/panel/frame"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/core/llm"
	"testing"
	"time"
)

func TestMaximizedPanelCloseKeepsVisibleTranscript(t *testing.T) {
	for _, entry := range []string{"toggle", "last-tab", "shortcut"} {
		t.Run(entry, func(t *testing.T) {
			h := newHarness(t)
			setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
			h.app.Prefs.ReduceMotion = "off"
			h.tester.Resize(1240, 760)
			const marker = "这是主会话的回归正文，关闭全屏面板时应持续显示。"
			s := seedTestSession(t, h, "关闭面板回归", []llm.Message{{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: marker}}, StopReason: llm.StopDone, Timestamp: time.Now().UnixMilli()}})
			h.app.sessions.OpenSession(s.ID)
			h.applyUntil("加载会话", func() bool { return !h.app.CurrentView().Loading })
			h.settle()
			openPreviewTabs(t, h, "identity.go")
			h.settle()
			input := h.app.ActivePane().EnsureComposer().InputHandle
			if !input.Valid() {
				t.Fatal("缺少主输入框句柄")
			}
			panelframe.SetPanelMaximized(&h.app.App, &h.app.panels.frame, true)
			h.settle()
			if !input.Valid() {
				t.Error("最大化销毁了主输入框")
			}
			switch entry {
			case "toggle":
				if err := h.tester.Click("收起面板"); err != nil {
					t.Fatal(err)
				}
			case "last-tab":
				if err := h.tester.Click("关闭identity.go"); err != nil {
					t.Fatal(err)
				}
			case "shortcut":
				panelframe.TogglePanelKindShortcut(&h.app.App, &h.app.panels.frame, "preview")
			}
			sawVisible := false
			for range 26 {
				h.tester.Frame()
				panel := h.panelRect()
				rect, ok := h.tester.Find(marker)
				if !ok || panel.W < 20 || panel.X < rect.X+80 {
					continue
				}
				rect.W = min(rect.W, panel.X-rect.X-2)
				bg := h.tester.Image().At(int(rect.X), int(rect.Y-2))
				if d := maxColorDeltaInRect(h.tester.Image(), rect, bg); d < 25 {
					t.Fatalf("关闭中段正文被实色遮罩覆盖：panel=%+v text=%+v delta=%d", panel, rect, d)
				}
				sawVisible = true
			}
			h.settle()
			if h.app.panelCtrl.IsPanelOpen() {
				t.Fatal("关闭入口未收起面板")
			}
			if !sawVisible {
				t.Fatal("未覆盖面板滑出中段露出的正文")
			}
			if h.app.ActivePane().EnsureComposer().InputHandle != input || !input.Valid() {
				t.Fatal("关闭后主输入框实例发生重建")
			}
		})
	}
}
