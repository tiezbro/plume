// inspect_card_test.go 覆盖浏览器底部悬浮元素检视胶囊回归断言：
// 切换检视态与 Esc 退出、捕获结果仅展示干净选择器与尺寸（严禁展示杂乱原始 outerHTML）、
// 「交给 Agent」携带 screenshot 参数发往 inspect_send 以及关闭清除。
package browser

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

func TestInspectCardActiveBannerCapturedPillOmitsRawHTMLAndSends(t *testing.T) {
	h := newPanelTestHarness(pluginapi.WebSurfaceStateResponse{
		Mode:     "browser",
		ActiveID: "tab-1",
		Tabs: []pluginapi.BrowserTabView{
			{ID: "tab-1", URL: "https://example.com/form", Title: "Form", ActiveForUser: true, Loaded: true},
		},
	})
	v, deps := h.buildView("ext:plume.browser:browser-panel", "sess-insp", "main", 1, false, nil, nil)

	pal := theme.Compute(false, theme.AccentBlue, 0.5)
	pal.Reduced = true
	tt := ui.NewTester(func() {
		theme.With(pal, func() { BuildPanel(v, deps) })
	}, 680, 760)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	tt.Frame()

	mZH := locales.In("zh-Hans")

	// 1. 点击工具栏元素检视按钮进入检视态并渲染底部提示胶囊。
	if err := tt.Click(mZH.BrowserInspect()); err != nil {
		t.Fatalf("点击元素检视按钮失败: %v", err)
	}
	tt.Frame()
	if !tt.HasText(mZH.BrowserInspectActive()) {
		t.Fatalf("进入检视态后应展示底部选取提示胶囊，texts=%v", tt.Texts())
	}

	// 按 Esc 应安全退出检视态。
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText(mZH.BrowserInspectActive()) {
		t.Fatalf("按 Esc 应退出检视提示态，texts=%v", tt.Texts())
	}

	// 2. 收到后端推送的捕获结果：展示干净选择器与 520×680 尺寸，严禁渲染原始 outerHTML 噪音。
	h.state.InspectActive = false
	h.state.Inspect = &pluginapi.BrowserInspectCaptureView{
		TabID:     "tab-1",
		URL:       "https://example.com/form",
		Selector:  "html > body > pre",
		Tag:       "pre",
		OuterHTML: `<pre style="word-wrap: break-word;">{"noisy":"raw-html"}</pre>`,
		Styles:    map[string]string{"width": "520px", "height": "680px"},
	}
	h.emit(panelTopicInspectChanged, panelMarshalJSON(map[string]any{
		"inspect": h.state.Inspect,
	}))
	tt.Frame()

	allText := strings.Join(tt.Texts(), " ")
	if !strings.Contains(allText, "html > body > pre") || !strings.Contains(allText, "520×680") {
		t.Fatalf("元素检视胶囊应展示干净选择器与尺寸，texts=%q", allText)
	}
	if strings.Contains(allText, `"noisy":"raw-html"`) || strings.Contains(allText, "<pre style=") {
		t.Fatalf("元素检视胶囊绝不能渲染杂乱原始 outerHTML，texts=%q", allText)
	}
	if !tt.HasText(mZH.BrowserInspectSendToAgent()) {
		t.Fatalf("元素检视胶囊应展示交给 Agent 按钮，texts=%q", allText)
	}

	// 3. 点击「交给 Agent」发送 inspect_send(captureScreenshot=true) 并收起浮囊。
	if err := tt.Click(mZH.BrowserInspectSendToAgent()); err != nil {
		t.Fatalf("点击交给 Agent 按钮失败: %v", err)
	}
	tt.Frame()
	req, ok := h.lastActionReq("inspect_send")
	if !ok || req.Params["captureScreenshot"] != "true" || req.ResourceID != "tab-1" {
		t.Fatalf("点击交给 Agent 应提交 inspect_send(captureScreenshot=true)，got=%+v ok=%v", req, ok)
	}
	if tt.HasText(mZH.BrowserInspectSendToAgent()) {
		t.Fatalf("提交完成后元素检视浮囊应自动关闭，texts=%v", tt.Texts())
	}

	// 4. 再次注入捕获并点击关闭按钮 -> 调用 inspect_dismiss。
	h.state.Inspect = &pluginapi.BrowserInspectCaptureView{
		TabID:    "tab-1",
		Selector: "main > button.submit",
		Tag:      "button",
	}
	h.emit(panelTopicInspectChanged, panelMarshalJSON(map[string]any{
		"inspect": h.state.Inspect,
	}))
	tt.Frame()
	if err := tt.Click(mZH.BrowserInspectCancel()); err != nil {
		t.Fatalf("点击关闭检视卡失败: %v", err)
	}
	tt.Frame()
	if _, ok := h.lastActionReq("inspect_dismiss"); !ok {
		t.Fatal("点击关闭按钮应调用 inspect_dismiss")
	}
	assertPanelCleanSignals(t, tt)
}
