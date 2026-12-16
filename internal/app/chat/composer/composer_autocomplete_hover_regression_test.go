// composer_autocomplete_hover_regression_test.go 回归测试输入框 / 斜杠命令与 @/$ 补全弹层的悬停跟随及键盘防抢焦。
package composer

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func sampleAcRowStripe(img *image.RGBA, r ui.Rect) color.RGBA {
	y := min(img.Bounds().Max.Y-1, max(img.Bounds().Min.Y, int(r.Y)+3))
	x0 := max(img.Bounds().Min.X, int(r.X)+14)
	x1 := min(img.Bounds().Max.X-1, int(r.X+r.W)-14)
	counts := map[color.RGBA]int{}
	var best color.RGBA
	bestN := 0
	for x := x0; x <= x1; x++ {
		c := img.RGBAAt(x, y)
		counts[c]++
		if counts[c] > bestN {
			bestN = counts[c]
			best = c
		}
	}
	return best
}

func acColorDiff(a, b color.RGBA) int {
	abs := func(v int) int {
		if v < 0 {
			return -v
		}
		return v
	}
	return abs(int(a.R)-int(b.R)) + abs(int(a.G)-int(b.G)) + abs(int(a.B)-int(b.B))
}

func assertComposerReactiveClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("static effects: %v", se)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned writes: %v", ow)
	}
}

func runAutocompleteHoverScenario(t *testing.T, kind state.ComposerTriggerKind, items []state.AcItem, labels [3]string) {
	t.Helper()
	a := &state.App{CurrentID: "s-ac-hover"}
	a.EnsurePanes()
	cp := a.Composer.Panes.Primary
	cp.SessionID = "s-ac-hover"
	a.Composer.Ac.Open = true
	a.Composer.Ac.Trigger = state.ComposerTrigger{Kind: kind, StartRune: 0, EndRune: 1}
	a.Composer.Ac.Items = items
	a.Composer.Ac.Active = 0

	v := newView(a, nil)
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	tt := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Justify(s.End)).Children(func() {
			ui.Box().Key("mock-composer").Style(s.Width(s.Fill), s.Height(48), s.Background(p.Float)).Ref(&a.Composer.ComposerHandle)
		})
		v.buildComposerAutocompletePopoverFor(a.MainWindow(), a.ActivePaneScope())
	}, 720, 520)

	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	rowRect := func(label string) ui.Rect {
		t.Helper()
		info, ok := tt.AccessByRole(ui.RoleMenuItem, label)
		if !ok {
			t.Fatalf("找不到补全菜单项 %q，texts=%q", label, tt.Texts())
		}
		return info.Bounds
	}
	r0 := rowRect(labels[0])
	r1 := rowRect(labels[1])
	r2 := rowRect(labels[2])

	img0 := tt.Image()
	bgActiveRef := sampleAcRowStripe(img0, r0)
	bgIdleRef := sampleAcRowStripe(img0, r1)
	if acColorDiff(bgActiveRef, bgIdleRef) < 8 {
		t.Fatalf("初始第 0 行高亮色(%v)应明显区别于非高亮第 1 行(%v)", bgActiveRef, bgIdleRef)
	}

	// 1. 鼠标依次滑过第 1、2、0 行：Active 与背景色实时跟手。
	for _, tc := range []struct {
		wantIdx int
		rect    ui.Rect
		other   ui.Rect
	}{
		{1, r1, r0},
		{2, r2, r1},
		{0, r0, r2},
	} {
		tt.MoveTo(tc.rect.Center())
		tt.Frame()
		if a.Composer.Ac.Active != tc.wantIdx {
			t.Fatalf("鼠标移至第 %d 行后 Ac.Active 应为 %d，got=%d", tc.wantIdx, tc.wantIdx, a.Composer.Ac.Active)
		}
		img := tt.Image()
		if got := sampleAcRowStripe(img, tc.rect); acColorDiff(got, bgActiveRef) > 4 {
			t.Fatalf("第 %d 行悬停后背景色应为 %v，got=%v", tc.wantIdx, bgActiveRef, got)
		}
		if got := sampleAcRowStripe(img, tc.other); acColorDiff(got, bgIdleRef) > 4 {
			t.Fatalf("离开原行后背景色应为 %v，got=%v", bgIdleRef, got)
		}
	}

	// 2. 停在第 1 行后由键盘 ↓ 切到第 2 行：静止鼠标、重绘、1px 微抖均不抢焦。
	pt1 := r1.Center()
	tt.MoveTo(pt1)
	tt.Frame()
	if a.Composer.Ac.Active != 1 {
		t.Fatalf("移至第 1 行后 Ac.Active 应为 1，got=%d", a.Composer.Ac.Active)
	}
	if !HandleAutocompleteKey(a, nil, ui.KeyDown, 0) {
		t.Fatal("键盘 ↓ 应被自动补全处理")
	}
	tt.Frame()
	if a.Composer.Ac.Active != 2 {
		t.Fatalf("按 ↓ 后 Ac.Active 应为 2，got=%d", a.Composer.Ac.Active)
	}
	a.Signals.Notify(kit.DomainOverlays)
	tt.Frame()
	tt.MoveTo(ui.Point{X: pt1.X + 1, Y: pt1.Y})
	tt.Frame()
	if a.Composer.Ac.Active != 2 {
		t.Fatalf("键盘锁定期间静止/微抖鼠标不应抢焦，Active 应保持 2，got=%d", a.Composer.Ac.Active)
	}
	imgLocked := tt.Image()
	if got := sampleAcRowStripe(imgLocked, r2); acColorDiff(got, bgActiveRef) > 4 {
		t.Fatalf("键盘锁定时第 2 行应保持高亮背景 %v，got=%v", bgActiveRef, got)
	}
	if got := sampleAcRowStripe(imgLocked, r1); acColorDiff(got, bgIdleRef) > 4 {
		t.Fatalf("键盘锁定时鼠标下方第 1 行不应双亮，应为 %v，got=%v", bgIdleRef, got)
	}

	// 3. 鼠标真实移动 >= 2px 后立刻重新跟随。
	tt.MoveTo(ui.Point{X: pt1.X + 4, Y: pt1.Y})
	tt.Frame()
	if a.Composer.Ac.Active != 1 {
		t.Fatalf("鼠标真实移动 >= 2px 后应立即恢复跟随第 1 行，got=%d", a.Composer.Ac.Active)
	}

	assertComposerReactiveClean(t, tt)
}

func TestComposerSlashAutocompleteHoverFollowAndKeyboardLock(t *testing.T) {
	items := []state.AcItem{
		{Id: "clear", Kind: state.AcKindClear, GroupKey: "builtin", Group: "命令", Title: "/clear", Subtitle: "开始新对话", Icon: icons.Eraser},
		{Id: "compact", Kind: state.AcKindCommand, GroupKey: "builtin", Group: "命令", Title: "/compact", Subtitle: "压缩上下文", Icon: icons.Minimize2},
		{Id: "commit", Kind: state.AcKindCommand, GroupKey: "custom", Group: "自定义", Title: "/git:commit", Subtitle: "生成提交", Icon: icons.Terminal},
	}
	runAutocompleteHoverScenario(t, state.TriggerSlash, items, [3]string{"/clear", "/compact", "/git:commit"})
}

func TestComposerAtAndDollarAutocompleteHoverFollowAndKeyboardLock(t *testing.T) {
	t.Run("AtMention", func(t *testing.T) {
		items := []state.AcItem{
			{Id: "f0", Kind: state.AcKindFile, GroupKey: "files", Group: "文件", Title: "main.go", Subtitle: "cmd/main.go", Icon: icons.FileText},
			{Id: "f1", Kind: state.AcKindFile, GroupKey: "files", Group: "文件", Title: "popover.go", Subtitle: "internal/ui/molecules/overlay/popover.go", Icon: icons.FileText},
			{Id: "f2", Kind: state.AcKindFile, GroupKey: "files", Group: "文件", Title: "menu.go", Subtitle: "internal/ui/molecules/overlay/menu.go", Icon: icons.FileText},
		}
		runAutocompleteHoverScenario(t, state.TriggerAt, items, [3]string{"main.go", "popover.go", "menu.go"})
	})
	t.Run("DollarSkill", func(t *testing.T) {
		items := []state.AcItem{
			{Id: "s0", Kind: state.AcKindSkill, GroupKey: "skills", Group: "技能", Title: "$review", Subtitle: "代码评审", Icon: icons.Sparkles},
			{Id: "s1", Kind: state.AcKindSkill, GroupKey: "skills", Group: "技能", Title: "$perf", Subtitle: "性能剖析", Icon: icons.Sparkles},
			{Id: "s2", Kind: state.AcKindSkill, GroupKey: "skills", Group: "技能", Title: "$release", Subtitle: "发版检查", Icon: icons.Sparkles},
		}
		runAutocompleteHoverScenario(t, state.TriggerDollar, items, [3]string{"$review", "$perf", "$release"})
	})
}

func TestComposerAutocompleteScrollStableAndMatchWidth(t *testing.T) {
	// P0 Bug #020A & 需求 #007：/、@、$ 三类补全菜单在滚动到中段后连续 20 次 Hover 切换，
	// 滚动偏移 0 弹顶、菜单宽度与输入框齐平、统一 34px 单行。
	for _, tc := range []struct {
		name   string
		kind   state.ComposerTriggerKind
		prefix string
		itemFn func(i int) state.AcItem
	}{
		{
			name:   "Slash",
			kind:   state.TriggerSlash,
			prefix: "/",
			itemFn: func(i int) state.AcItem {
				return state.AcItem{
					Id: fmt.Sprintf("cmd-%02d", i), Kind: state.AcKindCommand,
					Title: fmt.Sprintf("/cmd%02d", i), Subtitle: fmt.Sprintf("斜杠命令 %02d", i), Icon: icons.Terminal,
				}
			},
		},
		{
			name:   "At",
			kind:   state.TriggerAt,
			prefix: "@",
			itemFn: func(i int) state.AcItem {
				return state.AcItem{
					Id: fmt.Sprintf("f-%02d", i), Kind: state.AcKindFile,
					Title: fmt.Sprintf("file_%02d.go", i), Subtitle: fmt.Sprintf("internal/pkg%02d", i), Icon: icons.FileText,
				}
			},
		},
		{
			name:   "Dollar",
			kind:   state.TriggerDollar,
			prefix: "$",
			itemFn: func(i int) state.AcItem {
				return state.AcItem{
					Id: fmt.Sprintf("sk-%02d", i), Kind: state.AcKindSkill,
					Title: fmt.Sprintf("$skill%02d", i), Subtitle: fmt.Sprintf("技能描述 %02d", i), Icon: icons.Sparkles,
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &state.App{CurrentID: "s-ac-scroll"}
			a.EnsurePanes()
			cp := a.Composer.Panes.Primary
			cp.SessionID = "s-ac-scroll"
			items := make([]state.AcItem, 16)
			for i := range items {
				items[i] = tc.itemFn(i)
			}
			a.Composer.Ac.Open = true
			a.Composer.Ac.Trigger = state.ComposerTrigger{Kind: tc.kind, StartRune: 0, EndRune: 1}
			a.Composer.Ac.Items = items
			a.Composer.Ac.Active = 0

			v := newView(a, nil)
			p := theme.Compute(false, theme.AccentBlue, 0.5)
			p.Reduced = true

			tt := ui.NewTester(func() {
				ui.Current().Root().Style(s.Background(p.Shell))
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Justify(s.End)).Children(func() {
					ui.Box().Key("mock-composer").Style(s.Width(s.Fill), s.Height(48), s.Background(p.Float)).Ref(&a.Composer.ComposerHandle)
				})
				theme.With(p, func() {
					v.buildComposerAutocompletePopoverFor(a.MainWindow(), a.ActivePaneScope())
				})
			}, 720, 520)

			tt.Frame()
			tt.Frame()

			// 校验宽度与输入框锚点严丝合缝对齐（720 - 48 = 672px）。
			anchorW := a.Composer.ComposerHandle.Bounds().W
			var menuBounds ui.Rect
			for _, node := range tt.AccessAll() {
				if node.Role == ui.RoleMenu {
					menuBounds = node.Bounds
					break
				}
			}
			if math.Abs(float64(menuBounds.W-anchorW)) > 1.5 {
				t.Fatalf("%s 补全菜单宽度(%.1f)应严格齐平输入框宽度(%.1f)", tc.name, menuBounds.W, anchorW)
			}

			// 滚到中段并在 5 个可见行间连续触发 20 次 Hover：ScrollY 严禁弹回顶部！
			scroll := a.Composer.Ac.EnsureScroll()
			scroll.ScrollTo(0, 140)
			tt.Frame()
			tt.Frame()
			wantY := scroll.Y()
			if wantY < 100 {
				t.Fatalf("%s 菜单应滚动到中段（>=100），实际 ScrollY=%.1f", tc.name, wantY)
			}

			targets := []int{5, 6, 7, 8, 9}
			rects := make(map[int]ui.Rect, len(targets))
			for _, idx := range targets {
				info, ok := tt.AccessByRole(ui.RoleMenuItem, items[idx].Title)
				if !ok {
					t.Fatalf("%s 滚动后找不到项 %q", tc.name, items[idx].Title)
				}
				if math.Abs(float64(info.Bounds.H-kit.CommandMenuSingleRowH)) > 1.5 {
					t.Fatalf("%s 补全菜单项高度应统一为 %.0f，got=%.1f", tc.name, kit.CommandMenuSingleRowH, info.Bounds.H)
				}
				rects[idx] = info.Bounds
			}
			for step := range 20 {
				idx := targets[step%len(targets)]
				pt := rects[idx].Center()
				pt.X += float32((step % 3) * 5)
				tt.MoveTo(pt)
				tt.Frame()
				if a.Composer.Ac.Active != idx {
					t.Fatalf("%s 第 %d 次 Hover 后 Active=%d，want=%d", tc.name, step, a.Composer.Ac.Active, idx)
				}
				if math.Abs(float64(scroll.Y()-wantY)) > 0.5 {
					t.Fatalf("%s 第 %d 次 Hover 后滚动弹顶！want=%.1f got=%.1f", tc.name, step, wantY, scroll.Y())
				}
			}
			assertComposerReactiveClean(t, tt)
		})
	}
}

func TestComposerIMECompositionSlashFilterKeyYieldAndCleanInput(t *testing.T) {
	// P0 Bug #020B + 需求 #007 全链路回归：
	// 1) 输入 `/` 弹出斜杠命令菜单；
	// 2) 进入中文 IME 组合态 `tt.Compose("plan", 4)`：实时按 `/plan` 过滤、不误发不误执行 `/clear`；
	// 3) 组合态按 Enter / Tab / ↑ / ↓ / Esc 100% 礼让；
	// 4) 上屏英文 `"plan"` 无缝保留 `/plan` 且输入框内绝无多余灰色参数提示行；
	// 5) 上屏中文 `"破烂"` 自然收起菜单；支持 macOS 拼音分词撇号 `com'pact` 实时匹配 `/compact`。
	a := &state.App{CurrentID: "s-ime"}
	a.EnsurePanes()
	cp := a.Composer.Panes.Primary
	cp.SessionID = "s-ime"
	a.Composer.Ac.ExtCacheKey = "\x00"
	a.Composer.Ac.ExtCacheAt = time.Now()

	sendCalls := 0
	host := &Host{
		SessionSyncHost: SessionSyncHost{
			OpenSession: func(string) { sendCalls++ },
		},
		TurnQueueHost: TurnQueueHost{
			SendMessageToViewWithDelivery: func(_ *state.SessionView, _ bool, _ string, _ []state.PendingAttachment, _ []state.DraftQuote, _ commands.Delivery, _ bool) bool {
				sendCalls++
				return true
			},
		},
	}
	v := newView(a, host)
	p := theme.Compute(false, theme.AccentBlue, 0.5)
	p.Reduced = true

	tt := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		theme.With(p, func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End)).Children(func() {
				v.buildComposerFor(false, cp)
			})
			v.buildComposerAutocompletePopoverFor(a.MainWindow(), a.ActivePaneScope())
		})
	}, 760, 540)

	tt.Frame()
	if err := tt.Focus("消息"); err != nil {
		t.Fatalf("聚焦输入框失败：%v", err)
	}
	tt.Frame()

	// 1. 输入 `/` 弹出完整斜杠命令菜单（默认第 0 项为 /clear）。
	tt.Type("/")
	tt.Frame()
	tt.Frame()
	if !a.Composer.Ac.Open || a.Composer.Ac.Trigger.Kind != state.TriggerSlash || len(a.Composer.Ac.Items) < 3 {
		t.Fatalf("输入 `/` 应打开完整命令菜单：open=%v trig=%+v items=%d", a.Composer.Ac.Open, a.Composer.Ac.Trigger, len(a.Composer.Ac.Items))
	}

	// 2. 进入中文 IME 组合态 `"plan"`：实时过滤出 `/plan` 且输入框不出现假空格裂隙。
	tt.Compose("plan", 4)
	tt.Frame()
	tt.Frame()
	if !a.Composer.ComposerField.Composing() || a.Composer.ComposerField.PreeditText() != "plan" {
		t.Fatalf("组合态状态缺失：composing=%v preedit=%q", a.Composer.ComposerField.Composing(), a.Composer.ComposerField.PreeditText())
	}
	if !a.Composer.Ac.Open || a.Composer.Ac.Trigger.Query != "plan" || len(a.Composer.Ac.Items) != 1 || a.Composer.Ac.Items[0].CommandName != "plan" {
		t.Fatalf("IME 组合 \"plan\" 应实时筛选出唯一 /plan：open=%v trig=%+v items=%+v", a.Composer.Ac.Open, a.Composer.Ac.Trigger, a.Composer.Ac.Items)
	}

	// 3. 组合态下按 Enter/Tab/↑/↓/Esc 全部礼让 IME：0 误发送、0 误触发 /clear、菜单仍开。
	for _, k := range []ui.Key{ui.KeyEnter, ui.KeyTab, ui.KeyUp, ui.KeyDown, ui.KeyEscape} {
		tt.Key(0, k)
		tt.Frame()
	}
	if sendCalls != 0 || a.Composer.ComposerField.PlainText() != "/" || !a.Composer.Ac.Open {
		t.Fatalf("组合态按键必须 100%% 礼让 IME：sendCalls=%d text=%q open=%v", sendCalls, a.Composer.ComposerField.PlainText(), a.Composer.Ac.Open)
	}

	// 4. 上屏英文 `"plan"`：输入框变为 `"/plan"`，命令菜单无缝衔接，且输入框内无多余灰色参数提示行。
	tt.Compose("", 0)
	tt.Type("plan")
	tt.Frame()
	tt.Frame()
	if got := a.Composer.ComposerField.PlainText(); got != "/plan" {
		t.Fatalf("上屏英文 plan 后文本应为 \"/plan\"，got=%q", got)
	}
	if !a.Composer.Ac.Open || a.Composer.Ac.Trigger.Query != "plan" || len(a.Composer.Ac.Items) != 1 {
		t.Fatalf("上屏英文 plan 后命令菜单应无缝保留 /plan：open=%v trig=%+v items=%d", a.Composer.Ac.Open, a.Composer.Ac.Trigger, len(a.Composer.Ac.Items))
	}
	for _, txt := range tt.Texts() {
		if txt == "[要规划的任务]" || txt == "[goal]" {
			t.Fatalf("输入框正文下方不应再渲染多余的参数提示行，texts=%q", tt.Texts())
		}
	}

	// 5. 清空重测：输入 `/` + macOS 带分词撇号拼音 `"com'pact"` -> 实时筛出 `/compact`。
	a.Composer.ComposerField.SetMarkdown("/", &a.Composer.Input)
	tt.Frame()
	tt.Compose("com'pact", 8)
	tt.Frame()
	tt.Frame()
	if !a.Composer.Ac.Open || a.Composer.Ac.Trigger.Query != "compact" || len(a.Composer.Ac.Items) != 1 || a.Composer.Ac.Items[0].CommandName != "compact" {
		t.Fatalf("macOS 拼音分词 \"com'pact\" 应实时筛出 /compact：open=%v trig=%+v items=%+v", a.Composer.Ac.Open, a.Composer.Ac.Trigger, a.Composer.Ac.Items)
	}

	// 6. 上屏中文 `"破烂"`：命令菜单自然收起。
	tt.Compose("", 0)
	tt.Type("破烂")
	tt.Frame()
	tt.Frame()
	if a.Composer.Ac.Open {
		t.Fatalf("上屏中文汉字后斜杠命令菜单应自然收起，trig=%+v", a.Composer.Ac.Trigger)
	}
	assertComposerReactiveClean(t, tt)
}
