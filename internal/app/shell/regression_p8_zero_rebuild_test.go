// regression_p8_zero_rebuild_test.go 回归验证主窗口根视图在 190ms 明暗渐变与中英文热切换期间零重建、不丢焦、不关菜单、不跳滚位及帧耗预算。
package shell

import (
	"fmt"
	"math"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/appearancehost"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
)

func seedZeroRebuildLongSession(t testing.TB, h *harness) string {
	t.Helper()
	now := time.Now().UnixMilli()
	msgs := make([]llm.Message, 0, 40)
	for i := 0; i < 20; i++ {
		msgs = append(msgs,
			llm.Message{
				Role:      llm.RoleUser,
				Content:   []llm.Content{{Type: "text", Text: fmt.Sprintf("第 %02d 轮提问：验证主窗口零重建切换主题与语言时滚动位置稳定。", i+1)}},
				Timestamp: now - int64((40-i*2)*1000),
			},
			llm.Message{
				Role:       llm.RoleAssistant,
				Content:    []llm.Content{{Type: "text", Text: fmt.Sprintf("第 %02d 轮回答：这是一段较长的正文用于撑开虚拟列表高度，确保滚动条具备足够的可滚动行程。\n\n- 校验列表节点句柄身份恒定\n- 校验输入框保持焦点且光标不丢\n- 校验已展开弹层不闪烁不关闭", i+1)}},
				StopReason: llm.StopDone,
				Timestamp:  now - int64((39-i*2)*1000),
			},
		)
	}
	s := seedTestSession(t.(*testing.T), h, "零重建主题切换回归", msgs)
	h.app.sessions.OpenSession(s.ID)
	h.applyUntil("加载长会话", func() bool {
		v := h.app.CurrentView()
		return v != nil && !v.Loading && len(v.Messages) >= 40
	})
	h.settle()
	return s.ID
}

// TestP8RootZeroRebuildPreservesFocusMenuAndScrollAcrossThemeAndLocale 验证主窗口在输入框聚焦、菜单展开、列表非零滚动状态下，
// 触发 190ms 浅→深 Oklab 动画与 zh-Hans ↔ en 语言切换全程 0 节点重建、焦点不丢、菜单不关、滚动位不变且无信号违规。
func TestP8RootZeroRebuildPreservesFocusMenuAndScrollAcrossThemeAndLocale(t *testing.T) {
	h := newHarness(t)
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, testGateway)
	h.app.Prefs.Theme = string(mygo.ThemeLight)
	h.app.Prefs.ReduceMotion = "off"
	h.app.Signals.Notify(kit.DomainTheme, kit.DomainSettings)
	h.tester.Resize(1280, 780)
	h.settle()

	seedZeroRebuildLongSession(t, h)

	v := h.app.CurrentView()
	vp := h.app.TranscriptViewportFor(h.app.ActivePane(), v)
	if vp == nil || !vp.ListEl.Valid() {
		t.Fatal("前置条件失败：对话列表未挂载")
	}

	// 将对话列表向上滚动到非零位置（使用真实滚轮事件，避开吸底态）。
	listRect := vp.ListEl.Bounds()
	listPt := listRect.Center()
	for i := 0; i < 6; i++ {
		h.tester.Scroll(listPt, 0, -120)
		h.tester.Frame()
	}
	h.settle()
	initScrollY := vp.ScrollState.Y()
	if initScrollY < 20 {
		t.Fatalf("前置条件失败：未能将列表滚动到非零位置，got=%.1f", initScrollY)
	}

	// 聚焦主输入框并打开权限下拉菜单。
	if !h.app.Composer.InputHandle.Valid() {
		t.Fatal("前置条件失败：主输入框未挂载")
	}
	h.app.Composer.InputHandle.Focus()
	h.tester.Frame()
	if !h.app.Composer.InputHandle.Focused() {
		t.Fatal("前置条件失败：主输入框未能获得焦点")
	}
	h.app.ActivePaneScope().PermOpen = true
	h.app.Signals.Notify(kit.DomainOverlays)
	h.settle()

	initListEl := vp.ListEl
	initInputEl := h.app.Composer.InputHandle
	lightCorner := h.tester.Image().RGBAAt(12, 12)

	// 1. 触发 190ms 浅 → 深 Oklab 渐变，逐帧断言 0 重建、保焦、保菜单、保滚位。
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
	for step := 0; step < 18; step++ {
		h.tester.Advance(16 * time.Millisecond)
		if vp.ListEl != initListEl {
			t.Fatalf("浅→深过渡第 %d 帧对话列表发生重建", step)
		}
		if h.app.Composer.InputHandle != initInputEl {
			t.Fatalf("浅→深过渡第 %d 帧主输入框发生重建", step)
		}
		if !h.app.Composer.InputHandle.Focused() {
			t.Fatalf("浅→深过渡第 %d 帧主输入框丢失焦点", step)
		}
		if !h.app.ActivePaneScope().PermOpen {
			t.Fatalf("浅→深过渡第 %d 帧权限菜单被误关闭", step)
		}
		if drift := math.Abs(float64(vp.ScrollState.Y() - initScrollY)); drift > 2 {
			t.Fatalf("浅→深过渡第 %d 帧列表滚动位置漂移：init=%.1f cur=%.1f", step, initScrollY, vp.ScrollState.Y())
		}
	}
	darkCorner := h.tester.Image().RGBAAt(12, 12)
	if int(lightCorner.R)-int(darkCorner.R) < 80 {
		t.Fatalf("浅→深渐变落定后窗口底色应明显变暗：light=%+v dark=%+v", lightCorner, darkCorner)
	}

	// 2. 热切换界面语言 zh-Hans -> en -> zh-Hans：同样必须 0 重建、保焦、保滚位。
	h.tester.SetLocale("en")
	h.tester.Frame()
	if vp.ListEl != initListEl || h.app.Composer.InputHandle != initInputEl || !h.app.Composer.InputHandle.Focused() {
		t.Fatalf("切换至 en 时发生重建或丢焦：listSame=%v inputSame=%v focused=%v",
			vp.ListEl == initListEl, h.app.Composer.InputHandle == initInputEl, h.app.Composer.InputHandle.Focused())
	}
	h.tester.SetLocale("zh-Hans")
	h.tester.Frame()
	if vp.ListEl != initListEl || h.app.Composer.InputHandle != initInputEl || !h.app.Composer.InputHandle.Focused() {
		t.Fatalf("切回 zh-Hans 时发生重建或丢焦：listSame=%v inputSame=%v focused=%v",
			vp.ListEl == initListEl, h.app.Composer.InputHandle == initInputEl, h.app.Composer.InputHandle.Focused())
	}
	if drift := math.Abs(float64(vp.ScrollState.Y() - initScrollY)); drift > 2 {
		t.Fatalf("语言热切后列表滚动位置漂移：init=%.1f cur=%.1f", initScrollY, vp.ScrollState.Y())
	}

	if u := h.tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在 Untracked 读取: %v", u)
	}
	if w := h.tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在 OwnedWrites: %v", w)
	}
	if se := h.tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在 StaticEffects: %v", se)
	}
}

// runThemeTransition190msZeroRebuild 测量 190ms 浅→深主题渐变全帧耗时，并断言全程 0 列表/输入框重建。
func runThemeTransition190msZeroRebuild(tb testing.TB) frameLatencyStats {
	tb.Helper()
	h := newPerfHarness(tb, 1280, 780)
	h.app.Prefs.Theme = string(mygo.ThemeLight)
	h.app.Prefs.ReduceMotion = "off"
	h.app.Signals.Notify(kit.DomainTheme, kit.DomainSettings)
	h.settle()

	now := time.Now().UnixMilli()
	msgs := make([]llm.Message, 0, 40)
	for i := 0; i < 20; i++ {
		msgs = append(msgs,
			llm.Message{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: fmt.Sprintf("主题渐变性能压测第 %d 轮用户消息", i+1)}}, Timestamp: now - int64((40-i*2)*1000)},
			llm.Message{Role: llm.RoleAssistant, Content: []llm.Content{{Type: "text", Text: fmt.Sprintf("第 %d 轮回复正文：用于覆盖 Markdown 段落、代码块与气泡样式在 190ms Oklab 明暗插值期间的原地重绘开销。\n\n```go\nfunc tick(i int) int { return i + 1 }\n```", i+1)}}, StopReason: llm.StopDone, Timestamp: now - int64((39-i*2)*1000)},
		)
	}
	seedPerfSession(h, "190ms 主题渐变零重建基准", tb.TempDir(), msgs)
	v := h.app.CurrentView()
	vp := h.app.TranscriptViewportFor(h.app.ActivePane(), v)
	initList := vp.ListEl
	initInput := h.app.Composer.InputHandle

	// 预热 2 帧，随后触发浅 → 深 190ms Oklab 渐变并记录全部 16 帧耗时。
	h.tester.Frame()
	appearancehost.SetThemeSource(&h.app.App, &h.app.appearanceHost, mygo.ThemeDark)
	samples := make([]time.Duration, 0, 16)
	for i := 0; i < 16; i++ {
		t0 := time.Now()
		h.tester.Advance(16 * time.Millisecond)
		h.drain()
		samples = append(samples, time.Since(t0))
		if vp.ListEl != initList || h.app.Composer.InputHandle != initInput {
			tb.Fatalf("主题渐变第 %d 帧发生了节点重建（listSame=%v inputSame=%v）", i, vp.ListEl == initList, h.app.Composer.InputHandle == initInput)
		}
	}
	return computeFrameStats(samples)
}
