// brief_card_test.go 验证 V04 BuildBrief 1:1 对齐 c9e681b7 的简报渲染、无 Path 不显预览守卫、
// 预览回调与局部错误反馈、card.updated 实体身份过滤、双主题/双语零重建及卸载退订。
package review

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func assertCleanReactive(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在视图/绑定内写信号 OwnedWrites=%v", w)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在静态无依赖副作用 StaticEffects=%v", se)
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal json failed: %v", err)
	}
	return raw
}

type previewCall struct {
	sessionID string
	relPath   string
}

type mockEventBus struct {
	nextID int
	subs   map[int]func(string, json.RawMessage)
	unsubs int
}

func newMockEventBus() *mockEventBus {
	return &mockEventBus{subs: map[int]func(string, json.RawMessage){}}
}

func (b *mockEventBus) subscribe(fn func(string, json.RawMessage)) func() {
	b.nextID++
	id := b.nextID
	b.subs[id] = fn
	return func() {
		if _, ok := b.subs[id]; ok {
			delete(b.subs, id)
			b.unsubs++
		}
	}
}

func (b *mockEventBus) emit(topic string, payload json.RawMessage) {
	for _, fn := range b.subs {
		fn(topic, payload)
	}
}

func TestBuildBriefRenderPreviewErrorsAndDualThemes(t *testing.T) {
	var calls []previewCall
	var failErr error

	initCtx := mustJSON(t, map[string]any{
		"sessionId": "s1",
		"callId":    "call-brief-1",
		"toolName":  "review_brief",
		"done":      true,
		"details": map[string]any{
			"path":              "scratch/s1/review/intent.md",
			"relPath":           "review/intent.md",
			"sessionId":         "s1",
			"background":        "重构 OAuth 刷新锁以避免并发竞争",
			"focus":             "检查取消上下文时是否存在协程泄漏",
			"files":             []string{"internal/auth/a.go", "internal/auth/b.go", "internal/auth/c.go", "internal/auth/d.go", "internal/auth/e.go"},
			"fileCount":         5,
			"hasApprovedPlan":   true,
			"approvedPlanTitle": "Auth Middleware Refactor Plan",
			"approvedPlanFile":  "plans/plan-auth.md",
		},
	})

	view := pluginsurface.View{
		PluginID:       "plume.review",
		SlotID:         "review-brief-card",
		SurfaceID:      "ext:plume.review:review-brief-card:call-brief-1",
		SessionID:      "s1",
		PaneID:         "primary",
		InitialContext: initCtx,
	}
	deps := Deps{
		Preview: func(sessionID, relPath string) error {
			calls = append(calls, previewCall{sessionID: sessionID, relPath: relPath})
			return failErr
		},
	}

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		palRes := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   theme.AccentBlue,
				Contrast: 0.6,
				Reduced:  true,
			}
		})
		theme.Bind(palRes)
		r := theme.Reader()
		ui.Column().Key("brief-card-root").Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Padding(12),
			s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
		).Children(func() {
			BuildBrief(view, deps)
		})
	}, 640, 360)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	for _, want := range []string{
		"审阅简报",
		"已就绪",
		"5 个文件",
		"含已批准计划",
		"重构 OAuth 刷新锁以避免并发竞争",
		"检查取消上下文时是否存在协程泄漏",
		"a.go",
		"+1",
		"预览 intent.md",
		"review/intent.md",
	} {
		if !tester.HasText(want) {
			t.Fatalf("ReviewBriefCard missing %q in %q", want, tester.Texts())
		}
	}
	// 严格 1:1 对齐 c9e681b7：无多余展开按钮、无计划正文行、第 5 个文件折叠在静态 +1 后。
	for _, forbidden := range []string{"展开", "收起", "Auth Middleware Refactor Plan", "plans/plan-auth.md", "e.go"} {
		if tester.HasText(forbidden) {
			t.Fatalf("ReviewBriefCard must not render extra control/section %q in %q", forbidden, tester.Texts())
		}
	}
	for _, txt := range tester.Texts() {
		if txt == "已批准计划" {
			t.Fatalf("ReviewBriefCard must not render extra plan body heading in %q", tester.Texts())
		}
	}

	// 1. 点击头部「预览 intent.md」与底部路径行均触发 deps.Preview(s1, review/intent.md)。
	if err := tester.Click("预览 intent.md"); err != nil {
		t.Fatalf("click preview button failed: %v", err)
	}
	if err := tester.Click("review/intent.md"); err != nil {
		t.Fatalf("click path link failed: %v", err)
	}
	tester.Frame()
	if len(calls) != 2 ||
		calls[0] != (previewCall{sessionID: "s1", relPath: "review/intent.md"}) ||
		calls[1] != (previewCall{sessionID: "s1", relPath: "review/intent.md"}) {
		t.Fatalf("unexpected preview calls: %+v", calls)
	}

	// 2. 预览失败时在卡片局部显式报错，后续预览成功后自动清除错误提示。
	failErr = errors.New("preview denied: path outside session scratch")
	if err := tester.Click("review/intent.md"); err != nil {
		t.Fatalf("click review/intent.md link failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("preview denied: path outside session scratch") {
		t.Fatalf("expected local preview error banner, got %q", tester.Texts())
	}
	failErr = nil
	if err := tester.Click("review/intent.md"); err != nil {
		t.Fatalf("retry click review/intent.md link failed: %v", err)
	}
	tester.Frame()
	if tester.HasText("preview denied: path outside session scratch") {
		t.Fatalf("expected preview error cleared after success, got %q", tester.Texts())
	}

	// 3. 亮暗主题与中英文热切换零重建验证。
	lightImg := tester.Image()
	darkSig.Set(true)
	tester.SetDark(true)
	tester.Frame()
	tester.Frame()
	darkImg := tester.Image()
	if lightImg.RGBAAt(4, 4) == darkImg.RGBAAt(4, 4) {
		t.Fatal("expected dark theme background pixel to differ from light theme")
	}

	tester.SetLocale("en")
	tester.Frame()
	for _, want := range []string{"Review Brief", "Ready", "5 files", "Approved Plan", "Preview intent.md"} {
		if !tester.HasText(want) {
			t.Fatalf("English ReviewBriefCard missing %q in %q", want, tester.Texts())
		}
	}
	assertCleanReactive(t, tester)
}

func TestBuildBriefNoPreviewWithoutPathAndCardUpdatedIsolation(t *testing.T) {
	bus := newMockEventBus()
	mountedSig := ui.NewSignal(true)

	// done=true 但未落盘 Path 时严禁误显预览按钮与路径链接。
	noPathDoneView := pluginsurface.View{
		PluginID:  "plume.review",
		SlotID:    "review-brief-card",
		SurfaceID: "ext:plume.review:review-brief-card:call-nopath",
		SessionID: "s-nopath",
		InitialContext: mustJSON(t, map[string]any{
			"sessionId": "s-nopath",
			"callId":    "call-nopath",
			"toolName":  "review_brief",
			"done":      true,
			"details": map[string]any{
				"sessionId":  "s-nopath",
				"background": "Done without written path",
			},
		}),
		Subscribe: bus.subscribe,
	}
	viewA := pluginsurface.View{
		PluginID:  "plume.review",
		SlotID:    "review-brief-card",
		SurfaceID: "ext:plume.review:review-brief-card:call-a",
		SessionID: "s1",
		InitialContext: mustJSON(t, map[string]any{
			"sessionId": "s1",
			"callId":    "call-a",
			"toolName":  "review_brief",
			"pending":   true,
			"input": map[string]any{
				"background": "Pending brief A",
				"files":      []string{"alpha.go", "alpha.go"},
			},
		}),
		Subscribe: bus.subscribe,
	}
	viewB := pluginsurface.View{
		PluginID:  "plume.review",
		SlotID:    "review-brief-card",
		SurfaceID: "ext:plume.review:review-brief-card:call-b",
		SessionID: "s2",
		InitialContext: mustJSON(t, map[string]any{
			"sessionId": "s2",
			"callId":    "call-b",
			"toolName":  "review_brief",
			"done":      true,
			"isError":   true,
			"result":    "scratch boundary escape rejected",
		}),
		Subscribe: bus.subscribe,
	}

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		palRes := theme.NewResolver(func() theme.Target {
			return theme.Target{
				Dark:     darkSig.Get(),
				Accent:   theme.AccentBlue,
				Contrast: 0.6,
				Reduced:  true,
			}
		})
		theme.Bind(palRes)
		ui.Show(mountedSig.Get, func() {
			ui.Column().Key("multi-brief-root").Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(8), s.Padding(8)).Children(func() {
				BuildBrief(noPathDoneView, Deps{})
				BuildBrief(viewA, Deps{})
				BuildBrief(viewB, Deps{})
			})
		})
	}, 640, 520)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	for _, want := range []string{"Done without written path", "正在写入简报…", "Pending brief A", "alpha.go", "写入失败", "scratch boundary escape rejected"} {
		if !tester.HasText(want) {
			t.Fatalf("initial multi-card state missing %q in %q", want, tester.Texts())
		}
	}
	if tester.HasText("预览 intent.md") || tester.HasText("review/intent.md") {
		t.Fatalf("cards without written path must not render preview controls, got %q", tester.Texts())
	}

	// 非 card.updated 主题与不匹配实体身份的更新必须被忽略。
	bus.emit("summary_card.updated", mustJSON(t, map[string]any{
		"callId":     "call-a",
		"sessionId":  "s1",
		"background": "legacy topic should be ignored",
	}))
	bus.emit(cardUpdatedTopic, mustJSON(t, map[string]any{
		"callId":     "call-other",
		"sessionId":  "s1",
		"background": "wrong callId should be ignored",
	}))
	bus.emit(cardUpdatedTopic, mustJSON(t, map[string]any{
		"sessionId":  "s-foreign",
		"background": "wrong session should be ignored",
	}))
	tester.Frame()
	for _, forbidden := range []string{"legacy topic should be ignored", "wrong callId should be ignored", "wrong session should be ignored"} {
		if tester.HasText(forbidden) {
			t.Fatalf("card accepted mismatched/foreign update %q", forbidden)
		}
	}

	// 定向更新 call-a：仅卡片 A 收到 path 收敛为 ready 并显示预览入口，其余卡片不受干扰。
	bus.emit(cardUpdatedTopic, mustJSON(t, map[string]any{
		"callId":          "call-a",
		"sessionId":       "s1",
		"path":            "scratch/s1/review/intent.md",
		"relPath":         "review/intent.md",
		"background":      "Ready brief A",
		"files":           []string{"alpha.go", "beta.go"},
		"fileCount":       2,
		"hasApprovedPlan": true,
	}))
	tester.Frame()
	for _, want := range []string{"已就绪", "Ready brief A", "beta.go", "预览 intent.md", "review/intent.md", "scratch boundary escape rejected"} {
		if !tester.HasText(want) {
			t.Fatalf("expected updated card A and preserved card B (%q missing in %q)", want, tester.Texts())
		}
	}

	// 未注入 deps.Preview 时点击预览显式报局部错误（支持中英文热切）。
	if err := tester.Click("预览 intent.md"); err != nil {
		t.Fatalf("click preview with nil deps failed: %v", err)
	}
	tester.Frame()
	if !tester.HasText("当前环境未提供文件预览能力") {
		t.Fatalf("expected unavailable preview local error, got %q", tester.Texts())
	}
	tester.SetLocale("en")
	tester.Frame()
	if !tester.HasText("File preview is unavailable") {
		t.Fatalf("expected localized unavailable preview error in English, got %q", tester.Texts())
	}

	assertCleanReactive(t, tester)

	// 卸载卡片必须注销全部 Subscribe 监听。
	mountedSig.Set(false)
	tester.Frame()
	if bus.unsubs != 3 || len(bus.subs) != 0 {
		t.Fatalf("expected all 3 subscriptions cleaned up on unmount, got unsubs=%d active=%d", bus.unsubs, len(bus.subs))
	}
}

func TestBuildBriefPendingToErrorAndLongBackgroundClip(t *testing.T) {
	bus := newMockEventBus()
	longBg := "长背景说明：" + strings.Repeat("核心约束核验", 45)

	view := pluginsurface.View{
		PluginID:  "plume.review",
		SlotID:    "review-brief-card",
		SurfaceID: "ext:plume.review:review-brief-card:call-long",
		SessionID: "s-long",
		InitialContext: mustJSON(t, map[string]any{
			"sessionId": "s-long",
			"callId":    "call-long",
			"toolName":  "review_brief",
			"pending":   true,
			"input": map[string]any{
				"background": longBg,
			},
		}),
		Subscribe: bus.subscribe,
	}

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		palRes := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: darkSig.Get(), Accent: theme.AccentBlue, Contrast: 0.6, Reduced: true}
		})
		theme.Bind(palRes)
		BuildBrief(view, Deps{})
	}, 640, 320)
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 超长背景自动裁剪为带省略号的摘要，不渲染额外展开按钮。
	if tester.HasText(longBg) || !tester.HasText("…") || tester.HasText("展开") {
		t.Fatalf("expected clipped background without expand button, got %q", tester.Texts())
	}

	// 进行中卡片收到 card.updated 错误态时收敛为写入失败并展示错误原文。
	bus.emit(cardUpdatedTopic, mustJSON(t, map[string]any{
		"callId":    "call-long",
		"sessionId": "s-long",
		"isError":   true,
		"errorText": "scratch quota exceeded",
	}))
	tester.Frame()
	for _, want := range []string{"写入失败", "scratch quota exceeded"} {
		if !tester.HasText(want) {
			t.Fatalf("expected pending->error transition to render %q, got %q", want, tester.Texts())
		}
	}
	assertCleanReactive(t, tester)
}
