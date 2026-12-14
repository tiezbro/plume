// draft_test.go 验证流式未闭合 JSON 字段解码、无脚本草稿纯文本清洗、流式期零视口/零 RPC 守卫、
// 离屏预检诊断卡与错误回退摘要卡。
package preview

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/engines/pluginsurface"
)

func TestExtractPartialStringFieldUnicodeAndIncompleteEscape(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		field string
		want  string
	}{
		{
			name:  "完整 unicode 中文标题",
			raw:   `{"title":"2026\u5e7412\u6708\u9884\u89c8","html":"<div>\u4f60\u597d`,
			field: "title",
			want:  "2026年12月预览",
		},
		{
			name:  "未闭合 HTML 片段含 unicode 与残缺 \\u5e",
			raw:   `{"title":"t","html":"<h1>\u4f60\u597d\u5e`,
			field: "html",
			want:  "<h1>你好",
		},
		{
			name:  "未闭合代理对安全截断",
			raw:   `{"title":"\u6d4b\u8bd5\uD83D\uDE`,
			field: "title",
			want:  "测试",
		},
		{
			name:  "完整代理对正确解码",
			raw:   `{"title":"\u6d4b\u8bd5\uD83D\uDE80"}`,
			field: "title",
			want:  "测试🚀",
		},
		{
			name:  "尾部悬空反斜杠安全截断",
			raw:   `{"title":"2026\u5e74\`,
			field: "title",
			want:  "2026年",
		},
	}
	for _, tc := range cases {
		if got := extractPartialJSONString(tc.raw, tc.field); got != tc.want {
			t.Errorf("%s: extractPartialJSONString(%q, %q) = %q, want %q", tc.name, tc.raw, tc.field, got, tc.want)
		}
	}
}

func TestBuildCardStreamingDraftZeroViewportAndZeroRPC(t *testing.T) {
	viewportCalls := 0
	rpcCalls := 0

	view := pluginsurface.View{
		PluginID:  "plume.preview",
		SlotID:    "preview-card",
		SurfaceID: "ext:plume.preview:preview-card:call-stream",
		SessionID: "sess-stream",
		PaneID:    "main",
		InitialContext: mustJSON(t, map[string]any{
			"paneId":    "main",
			"sessionId": "sess-stream",
			"callId":    "call-stream",
			"toolName":  "preview",
			"partial":   `{"title":"Live Plot","html":"<script>evil()</script><style>.x{color:red}</style><h2>Draft Chart</h2><script>unclosed()`,
			"pending":   true,
			"done":      false,
		}),
		Call: func(_ string, _ json.RawMessage, _ func(json.RawMessage, error)) {
			rpcCalls++
		},
	}
	deps := Deps{
		BuildViewport: func(_ string) { viewportCalls++ },
	}

	tt, _ := newThemedTester(600, 400, false, func() {
		BuildCard(view, deps)
	})
	tt.Frame()
	assertCleanReactive(t, tt)

	if viewportCalls != 0 {
		t.Fatalf("流式草稿阶段严禁挂载任何网页视口实例，实际调用 %d 次", viewportCalls)
	}
	if rpcCalls != 0 {
		t.Fatalf("流式草稿阶段不应发起 web_surface RPC，实际调用 %d 次", rpcCalls)
	}

	joined := strings.Join(tt.Texts(), " ")
	if !strings.Contains(joined, "Live Plot") || !strings.Contains(joined, "Draft Chart") {
		t.Fatalf("流式草稿缺少标题或安全正文：%q", joined)
	}
	if strings.Contains(joined, "evil()") || strings.Contains(joined, "unclosed()") || strings.Contains(joined, "color:red") {
		t.Fatalf("流式草稿必须剔除全部脚本与样式内容：%q", joined)
	}
	if !tt.HasText(locales.In("zh-Hans").PreviewWebDraftBadge()) {
		t.Fatalf("缺少中文草稿徽标：%v", tt.Texts())
	}

	// 热切英文时草稿徽标即时切换且无未追踪/构建期写信号。
	tt.SetLocale("en")
	tt.Frame()
	assertCleanReactive(t, tt)
	if !tt.HasText(locales.In("en").PreviewWebDraftBadge()) {
		t.Fatalf("缺少英文草稿徽标：%v", tt.Texts())
	}
}

func TestBuildCardCheckDiagnosticAndFallbackSummary(t *testing.T) {
	viewportCalls := 0
	rpcCalls := 0
	deps := Deps{
		BuildViewport: func(_ string) { viewportCalls++ },
	}
	rpc := newMockPreviewRPC(pluginapi.WebSurfaceStateResponse{Mode: "preview"})

	checkPassView := pluginsurface.View{
		PluginID: "plume.preview", SlotID: "preview-card", SessionID: "sess-chk", PaneID: "main",
		InitialContext: mustJSON(t, map[string]any{
			"callId": "call-chk-ok", "done": true,
			"details": map[string]any{
				"snapshotId": "snap-chk-1",
				"title":      "Check Passed Widget",
				"check":      true,
				"checkedOk":  true,
			},
		}),
		Call: func(m string, a json.RawMessage, d func(json.RawMessage, error)) {
			rpcCalls++
			rpc.call(m, a, d)
		},
	}

	checkFailView := pluginsurface.View{
		PluginID: "plume.preview", SlotID: "preview-card", SessionID: "sess-chk", PaneID: "main",
		InitialContext: mustJSON(t, map[string]any{
			"callId": "call-chk-fail", "done": true, "isError": true,
			"details": map[string]any{
				"snapshotId":    "snap-chk-2",
				"title":         "Broken Widget",
				"check":         true,
				"checkedOk":     false,
				"exceptions":    []string{"ReferenceError: x is not defined", "TypeError: null"},
				"consoleErrors": []string{"err-3", "err-4", "err-5-should-truncate"},
			},
		}),
		Call: func(m string, a json.RawMessage, d func(json.RawMessage, error)) {
			rpcCalls++
			rpc.call(m, a, d)
		},
	}

	fallbackView := pluginsurface.View{
		PluginID: "plume.preview", SlotID: "preview-card", SessionID: "sess-chk", PaneID: "main",
		InitialContext: mustJSON(t, map[string]any{
			"callId":  "call-fb",
			"done":    true,
			"isError": true,
			"summary": "Blocked publish: unchecked snapshot",
			"details": map[string]any{
				"title": "Blocked Preview",
			},
		}),
	}

	tt, _ := newThemedTester(620, 520, false, func() {
		BuildCard(checkPassView, deps)
		BuildCard(checkFailView, deps)
		BuildCard(fallbackView, deps)
	})
	tt.Frame()
	assertCleanReactive(t, tt)

	if viewportCalls != 0 || rpcCalls != 0 {
		t.Fatalf("预检卡与错误回退卡不得挂载视口或发起 RPC：vp=%d rpc=%d", viewportCalls, rpcCalls)
	}

	mZH := locales.In("zh-Hans")
	for _, want := range []string{
		"Check Passed Widget",
		mZH.PreviewWebCheckPassed(),
		"Broken Widget",
		mZH.PreviewWebCheckFailed(),
		"ReferenceError: x is not defined",
		"err-4",
		"Blocked Preview",
		"Blocked publish: unchecked snapshot",
	} {
		if !tt.HasText(want) {
			t.Fatalf("缺少期望文案 %q，实际=%v", want, tt.Texts())
		}
	}
	if tt.HasText("err-5-should-truncate") {
		t.Fatalf("诊断卡错误行应最多显示 4 条，不应显示第 5 条：%v", tt.Texts())
	}
}
