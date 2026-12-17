// tabs_test.go 验证通用 Arc 风格 TabStrip 三种变体的点击/键盘切换、240ms 临界阻尼弹簧停钟、
// 减弱动效零帧瞬切、触发器零字重抖宽与零 Untracked/OwnedWrites/StaticEffects。
package form

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func TestTabStripVariantsSpringSettleAndZeroWidthJitter(t *testing.T) {
	for _, tc := range []struct {
		name    string
		variant TabVariant
	}{
		{name: "track", variant: TabVariantTrack},
		{name: "ghost-pill", variant: TabVariantGhostPill},
		{name: "underline", variant: TabVariantUnderline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			activeSig := ui.NewSignal("all")
			reducedSig := ui.NewSignal(false)
			tester := ui.NewTester(func() {
				res := theme.NewResolver(func() theme.Target {
					return theme.Target{
						Dark:     false,
						Accent:   theme.AccentBlue,
						Contrast: 0.5,
						Reduced:  reducedSig.Get(),
					}
				})
				theme.Bind(res)
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
					TabStrip(TabStripSpec{
						Key:      "test-strip-" + tc.name,
						Variant:  tc.variant,
						ActiveID: activeSig.Get,
						OnSelect: activeSig.Set,
						Items: []TabItem{
							{ID: "installed", Label: func() string { return "已安装" }, Icon: icons.Blocks},
							{ID: "all", Label: func() string { return "全部分类" }, Icon: icons.LayoutGrid, LeadingDivider: true},
							{ID: "tools", Label: func() string { return "工具" }, Icon: icons.Wrench},
						},
					})
				})
			}, 720, 120)
			defer tester.Close()

			tester.Frame()
			rInstalledBefore, ok1 := tester.Find("已安装")
			rAllBefore, ok2 := tester.Find("全部分类")
			rToolsBefore, ok3 := tester.Find("工具")
			if !ok1 || !ok2 || !ok3 {
				t.Fatalf("TabStrip 触发器未全部渲染: ok=(%v,%v,%v)", ok1, ok2, ok3)
			}

			// 点击切换至「工具」，验证触发器文字位置与宽度零抖动，且弹簧在 350ms 内完全停钟。
			if err := tester.Click("工具"); err != nil {
				t.Fatalf("点击工具失败: %v", err)
			}
			if activeSig.Peek() != "tools" {
				t.Fatalf("点击后应切换至 tools，got=%q", activeSig.Peek())
			}
			tester.Advance(16 * time.Millisecond)
			for range 28 {
				tester.Advance(16 * time.Millisecond)
			}
			if tester.Animating() {
				t.Fatalf("变体 %s 弹簧收敛后未停钟（非 0fps）", tc.name)
			}
			rInstalledAfter, _ := tester.Find("已安装")
			rAllAfter, _ := tester.Find("全部分类")
			rToolsAfter, _ := tester.Find("工具")
			if rInstalledBefore.X != rInstalledAfter.X || rAllBefore.X != rAllAfter.X || rToolsBefore.X != rToolsAfter.X {
				t.Fatalf("变体 %s 切换 Tab 时发生文字横移抖宽: before=(%.1f,%.1f,%.1f) after=(%.1f,%.1f,%.1f)",
					tc.name, rInstalledBefore.X, rAllBefore.X, rToolsBefore.X,
					rInstalledAfter.X, rAllAfter.X, rToolsAfter.X)
			}

			// 开启 ReduceMotion 后切换应零帧瞬切且稳态 0fps，且支持键盘方向键/Home/End 漫游。
			reducedSig.Set(true)
			tester.Frame()
			if err := tester.Click("已安装"); err != nil {
				t.Fatalf("ReduceMotion 下点击已安装失败: %v", err)
			}
			tester.Frame()
			if activeSig.Peek() != "installed" {
				t.Fatalf("期望切换至 installed，got=%q", activeSig.Peek())
			}
			if tester.Animating() {
				t.Fatalf("ReduceMotion 下不应产生持续帧循环")
			}
			tester.Key(0, ui.KeyRight)
			tester.Frame()
			if activeSig.Peek() != "all" {
				t.Fatalf("KeyRight 应切至 all，got=%q", activeSig.Peek())
			}
			tester.Key(0, ui.KeyEnd)
			tester.Frame()
			if activeSig.Peek() != "tools" {
				t.Fatalf("KeyEnd 应切至 tools，got=%q", activeSig.Peek())
			}
			tester.Key(0, ui.KeyHome)
			tester.Frame()
			if activeSig.Peek() != "installed" {
				t.Fatalf("KeyHome 应切至 installed，got=%q", activeSig.Peek())
			}
			if u := tester.Untracked(); len(u) > 0 {
				t.Fatalf("存在 Untracked=%v", u)
			}
			if w := tester.OwnedWrites(); len(w) > 0 {
				t.Fatalf("存在 OwnedWrites=%v", w)
			}
			if se := tester.StaticEffects(); len(se) > 0 {
				t.Fatalf("存在 StaticEffects=%v", se)
			}
		})
	}
}

func TestTabSliderTrackInterruptContinuity(t *testing.T) {
	var tr tabSliderTrack
	t0 := time.Unix(1000, 0)
	tr.sync(t0, "a", 0, 80, false)
	l, r, moving := tr.sample(t0)
	if moving || l != 0 || r != 80 {
		t.Fatalf("首帧应直接落定: l=%.1f r=%.1f moving=%v", l, r, moving)
	}

	// 启动向右滑行，在 60ms 中途打断改滑回左侧，起点应从当前实时坐标无缝续接。
	tr.sync(t0, "b", 120, 200, false)
	midL, midR, midMoving := tr.sample(t0.Add(60 * time.Millisecond))
	if !midMoving || midL <= 0 || midL >= 120 {
		t.Fatalf("60ms 时应处于滑行中段: l=%.1f r=%.1f moving=%v", midL, midR, midMoving)
	}
	tr.sync(t0.Add(60*time.Millisecond), "a", 0, 80, false)
	if tr.from[0] != midL || tr.from[1] != midR {
		t.Fatalf("中途打断未从当前实时坐标无缝续接: from=%v mid=(%.1f,%.1f)", tr.from, midL, midR)
	}
	endL, endR, endMoving := tr.sample(t0.Add(600 * time.Millisecond))
	if endMoving || endL != 0 || endR != 80 {
		t.Fatalf("收敛后应精确定位并停钟: l=%.1f r=%.1f moving=%v", endL, endR, endMoving)
	}
}

func TestTabStripEmptyStringActiveIDDrawsPillOnFirstFrame(t *testing.T) {
	// 回归防线：市场二级筛选使用 FilterAll="" 作为默认激活 ID，首帧即必须绘制浮动胶囊而非 0 像素。
	activeSig := ui.NewSignal("")
	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: false, Accent: theme.AccentBlue, Contrast: 0.5, Reduced: true}
		})
		theme.Bind(res)
		ui.Box().Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Padding(16),
			s.Background(theme.ColorOf(theme.Reader(), func(cur theme.Palette) s.Color { return cur.Shell })),
		).Children(func() {
			TabStrip(TabStripSpec{
				Key:      "empty-id-strip",
				Variant:  TabVariantGhostPill,
				ActiveID: activeSig.Get,
				OnSelect: activeSig.Set,
				Items: []TabItem{
					{ID: "__installed__", Label: func() string { return "已安装" }, Icon: icons.Blocks},
					{ID: "", Label: func() string { return "全部分类" }, Icon: icons.LayoutGrid, LeadingDivider: true},
					{ID: "tools", Label: func() string { return "工具" }, Icon: icons.Wrench},
				},
			})
		})
	}, 640, 96)
	defer tester.Close()
	tester.Frame()
	tester.Frame()

	allRect, ok := tester.Find("全部分类")
	if !ok {
		t.Fatal("未找到全部分类触发器")
	}
	img := tester.Image()
	// allRect 为 RoleTab 按钮全高矩形（32px）；采样其内部距顶缘 3px 处（位于文字上方、胶囊内部）核验柔和灰底色。
	sampleY := int(allRect.Y) + 3
	if sampleY < 0 {
		sampleY = 0
	}
	pillPixels := 0
	for x := int(allRect.X) + 12; x < int(allRect.X+allRect.W)-12 && x < img.Bounds().Max.X; x++ {
		r, g, b, _ := img.At(x, sampleY).RGBA()
		r8, g8, b8 := int(r>>8), int(g>>8), int(b>>8)
		if r8 < 248 && g8 < 248 && b8 < 248 && r8 > 210 {
			pillPixels++
		}
	}
	if pillPixels < 12 {
		t.Fatalf("默认空串 ID 激活项首帧未绘制浮动胶囊，allRect=%+v sampleY=%d 采样胶囊像素仅 %d", allRect, sampleY, pillPixels)
	}
}

func TestTabStripCheckedSyncReclickKeyboardAnimAndReadOnly(t *testing.T) {
	activeSig := ui.NewSignal("all")
	reducedSig := ui.NewSignal(false)
	var selectLog []string
	readOnlyCalls := 0
	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: false, Accent: theme.AccentBlue, Contrast: 0.5, Reduced: reducedSig.Get()}
		})
		theme.Bind(res)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(12)).Children(func() {
			TabStrip(TabStripSpec{
				Key:      "tabs-live",
				Variant:  TabVariantTrack,
				ActiveID: activeSig.Get,
				OnSelect: func(id string) {
					selectLog = append(selectLog, id)
					activeSig.Set(id)
				},
				Items: []TabItem{
					{ID: "all", Label: func() string { return "全部" }},
					{ID: "pinned", Label: func() string { return "置顶" }},
				},
			})
			TabStrip(TabStripSpec{
				Key:      "tabs-ro",
				Variant:  TabVariantUnderline,
				ActiveID: func() string { return "ro-a" },
				ReadOnly: true,
				OnSelect: func(string) { readOnlyCalls++ },
				Items: []TabItem{
					{ID: "ro-a", Label: func() string { return "只读A" }},
					{ID: "ro-b", Label: func() string { return "只读B" }},
				},
			})
		})
	}, 480, 140)
	defer tester.Close()
	tester.Frame()

	// 1. 外部修改 ActiveID 时 RoleTab 无障碍 Selected 应同步切换，且支持重复点击当前项（兼容 ToggleFilter 反选）。
	activeSig.Set("pinned")
	tester.Frame()
	if node, ok := tester.AccessByRole(ui.RoleTab, "置顶"); !ok || !node.Selected {
		t.Fatalf("外部切换 ActiveID 后 RoleTab 应同步 Selected=true: ok=%v node=%+v", ok, node)
	}
	if node, ok := tester.AccessByRole(ui.RoleTab, "全部"); !ok || node.Selected {
		t.Fatalf("外部切换 ActiveID 后旧 RoleTab 应取消 Selected: ok=%v node=%+v", ok, node)
	}
	if err := tester.Click("置顶"); err != nil {
		t.Fatalf("点击已选页签失败: %v", err)
	}
	for range 28 {
		tester.Advance(16 * time.Millisecond)
	}
	if len(selectLog) != 1 || selectLog[0] != "pinned" {
		t.Fatalf("重复点击已选页签仍应回调 OnSelect（供反选筛选使用），got=%v", selectLog)
	}

	// 2. 非减弱动效下方向键切页应触发滑块弹簧动画并最终停钟，且不吞上下方向键。
	tester.Key(0, ui.KeyDown)
	tester.Frame()
	if activeSig.Peek() != "pinned" {
		t.Fatalf("KeyDown 不应劫持横向 TabStrip 切页，got=%q", activeSig.Peek())
	}
	tester.Key(0, ui.KeyLeft)
	tester.Frame()
	if activeSig.Peek() != "all" {
		t.Fatalf("KeyLeft 应切回 all，got=%q", activeSig.Peek())
	}
	if !tester.Animating() {
		t.Fatal("非减弱动效下键盘切页应启动滑块弹簧动画")
	}
	for range 30 {
		tester.Advance(16 * time.Millisecond)
	}
	if tester.Animating() {
		t.Fatal("键盘切页动画收敛后应恢复 0fps 停钟")
	}

	// 3. ReadOnly 页签保留静态 Selected 无障碍态且忽略点击。
	if node, ok := tester.AccessByRole(ui.RoleTab, "只读A"); !ok || !node.Selected {
		t.Fatalf("ReadOnly 激活项应暴露 Selected=true: ok=%v node=%+v", ok, node)
	}
	_ = tester.Click("只读B")
	tester.Frame()
	if readOnlyCalls != 0 {
		t.Fatalf("ReadOnly TabStrip 不应触发 OnSelect，got=%d", readOnlyCalls)
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在 StaticEffects=%v", se)
	}
}

func TestExpandingSearchMorphKeyboardPanelAndZeroFPS(t *testing.T) {
	querySig := ui.NewSignal("")
	focusSig := ui.NewSignal("")
	reducedSig := ui.NewSignal(false)
	var (
		selectedID  string
		expandedNow bool
	)
	items := []ExpandingSearchItem{
		{ID: "arxiv", Title: "arXiv", Meta: "Joe Blazick · 科研", Icon: icons.BookOpen},
		{ID: "brave", Title: "Brave Search", Meta: "Brave · 搜索", Icon: icons.Search},
		{ID: "context7", Title: "Context7", Meta: "Upstash · 开发", Icon: icons.Code2},
	}

	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: false, Accent: theme.AccentBlue, Contrast: 0.5, Reduced: reducedSig.Get()}
		})
		theme.Bind(res)
		ui.Row().Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Align(s.Start), s.Justify(s.End),
			s.Background(theme.ColorOf(theme.Reader(), func(cur theme.Palette) s.Color { return cur.Shell })),
		).Children(func() {
			ExpandingSearch(ExpandingSearchSpec{
				Key:              "test-es",
				Query:            querySig,
				FocusSignal:      focusSig,
				FocusTag:         "es-search",
				Label:            func() string { return "搜索连接器…" },
				Placeholder:      func() string { return "搜索连接器…" },
				SuggestionsTitle: func() string { return "推荐" },
				ExpandedWidth:    240,
				Items:            func() []ExpandingSearchItem { return items },
				Suggestions:      func() []ExpandingSearchItem { return items[:2] },
				OnSelect:         func(it ExpandingSearchItem) { selectedID = it.ID },
				OnExpandedChange: func(exp bool) { expandedNow = exp },
			})
		})
	}, 520, 380)
	defer tester.Close()

	tester.Frame()
	btnRect, ok := tester.Find("搜索连接器…")
	if !ok {
		t.Fatal("折叠态未渲染搜索触发按钮")
	}
	if btnRect.W > 40 {
		t.Fatalf("折叠态应为 34×34 圆形按钮，got=%+v", btnRect)
	}

	// 1. 点击展开并聚焦：宽应经 300ms 弹簧平滑伸展至 ~240px，下方出现推荐建议面板并收敛停钟。
	if err := tester.Click("搜索连接器…"); err != nil {
		t.Fatalf("点击展开搜索失败: %v", err)
	}
	for range 30 {
		tester.Advance(16 * time.Millisecond)
	}
	if !expandedNow || focusSig.Peek() != "es-search" {
		t.Fatalf("点击触发后应处于展开并聚焦态：expanded=%v focus=%q", expandedNow, focusSig.Peek())
	}
	if !tester.HasText("arXiv") || !tester.HasText("Brave Search") {
		t.Fatalf("展开聚焦后应在下方浮层渲染建议项，texts=%v", tester.Texts())
	}
	if tester.Animating() {
		t.Fatal("展开动画收敛后应严格 0fps 停钟")
	}

	// 2. 输入过滤词并回车选中（清空并归焦）：验证回调命中并折叠回正圆停钟。
	querySig.Set("context")
	tester.Frame()
	if !tester.HasText("Context7") {
		t.Fatalf("输入过滤词后应匹配 Context7，texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyDown)
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	for range 28 {
		tester.Advance(16 * time.Millisecond)
	}
	if selectedID != "context7" {
		t.Fatalf("回车应选中 context7，got=%q", selectedID)
	}
	if querySig.Peek() != "" || expandedNow || focusSig.Peek() != "" {
		t.Fatalf("选中结果后应清空查询词并折回正圆：query=%q expanded=%v focus=%q", querySig.Peek(), expandedNow, focusSig.Peek())
	}
	if tester.Animating() {
		t.Fatal("折叠收敛后应严格 0fps 停钟")
	}

	// 3. 外部写入查询词触发仅展开（不抢焦点），外部清空失焦后收起保词并停钟。
	querySig.Set("brave")
	for range 30 {
		tester.Advance(16 * time.Millisecond)
	}
	if !expandedNow || focusSig.Peek() != "" {
		t.Fatalf("外部写入查询词应仅展开不抢焦：expanded=%v focus=%q", expandedNow, focusSig.Peek())
	}
	if tester.Animating() {
		t.Fatal("仅展开收敛后应严格 0fps 停钟")
	}
	querySig.Set("")
	for range 28 {
		tester.Advance(16 * time.Millisecond)
	}
	if expandedNow {
		t.Fatal("未聚焦且外部清空查询词后应收起")
	}
	if tester.Animating() {
		t.Fatal("收起保词收敛后应严格 0fps 停钟")
	}

	// 4. 外部 FocusSignal 获焦触发「展开并聚焦」，默认 Esc 触发「清空并归焦」。
	focusSig.Set("es-search")
	for range 30 {
		tester.Advance(16 * time.Millisecond)
	}
	if !expandedNow || !tester.HasText("arXiv") {
		t.Fatalf("外部 FocusSignal 获焦应展开并显示建议浮层：expanded=%v texts=%v", expandedNow, tester.Texts())
	}
	querySig.Set("brave")
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	for range 28 {
		tester.Advance(16 * time.Millisecond)
	}
	if expandedNow || querySig.Peek() != "" || focusSig.Peek() != "" {
		t.Fatalf("默认 Esc 应清空查询并收起：expanded=%v query=%q focus=%q", expandedNow, querySig.Peek(), focusSig.Peek())
	}
	if tester.Animating() {
		t.Fatal("Esc 折叠收敛后应严格 0fps 停钟")
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在 StaticEffects=%v", se)
	}

	// 5. 保词 Esc（PreserveQueryOnEscape）与减动效瞬切：有词按 Esc 仅退出焦点与浮层，空词按 Esc 才收起。
	t.Run("preserve_query_on_escape_and_reduced_motion", func(t *testing.T) {
		pQuery := ui.NewSignal("")
		pFocus := ui.NewSignal("")
		pReduced := ui.NewSignal(true)
		pExpanded := false
		pt := ui.NewTester(func() {
			res := theme.NewResolver(func() theme.Target {
				return theme.Target{Dark: false, Accent: theme.AccentBlue, Contrast: 0.5, Reduced: pReduced.Get()}
			})
			theme.Bind(res)
			ui.Row().Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Align(s.Start), s.Justify(s.End),
				s.Background(theme.ColorOf(theme.Reader(), func(cur theme.Palette) s.Color { return cur.Shell })),
			).Children(func() {
				ExpandingSearch(ExpandingSearchSpec{
					Key:                   "test-es-preserve",
					Query:                 pQuery,
					FocusSignal:           pFocus,
					FocusTag:              "es-preserve",
					PreserveQueryOnEscape: true,
					Label:                 func() string { return "筛选扩展…" },
					Placeholder:           func() string { return "筛选扩展…" },
					SuggestionsTitle:      func() string { return "推荐" },
					ExpandedWidth:         240,
					Items:                 func() []ExpandingSearchItem { return items },
					Suggestions:           func() []ExpandingSearchItem { return items[:2] },
					OnExpandedChange:      func(exp bool) { pExpanded = exp },
				})
			})
		}, 520, 380)
		defer pt.Close()

		pt.Frame()
		pFocus.Set("es-preserve")
		pt.Frame()
		pt.Frame()
		if !pExpanded || pt.Animating() {
			t.Fatalf("减动效外部获焦应瞬切展开且 0fps：expanded=%v animating=%v", pExpanded, pt.Animating())
		}
		pQuery.Set("brave")
		pt.Frame()
		if !pt.HasText("Brave · 搜索") {
			t.Fatalf("聚焦有词时应展示结果浮层，texts=%v", pt.Texts())
		}
		// 有查询词按 Esc：仅退出焦点与浮层，保留查询词与展开态。
		pt.Key(0, ui.KeyEscape)
		pt.Frame()
		if pQuery.Peek() != "brave" || !pExpanded || pFocus.Peek() != "" {
			t.Fatalf("保词 Esc 应保留查询词与展开态并退出焦点：query=%q expanded=%v focus=%q", pQuery.Peek(), pExpanded, pFocus.Peek())
		}
		if pt.HasText("Brave · 搜索") {
			t.Fatalf("保词 Esc 后应关闭结果浮层，texts=%v", pt.Texts())
		}
		if pt.Animating() {
			t.Fatal("减动效保词 Esc 后应保持 0fps 停钟")
		}
		// 重新聚焦并清空查询后按 Esc：立即收起并保持 0fps。
		pFocus.Set("es-preserve")
		pt.Frame()
		pQuery.Set("")
		pt.Frame()
		pt.Key(0, ui.KeyEscape)
		pt.Frame()
		if pExpanded || pFocus.Peek() != "" || pt.Animating() {
			t.Fatalf("空词 Esc 应瞬切收起并停钟：expanded=%v focus=%q animating=%v", pExpanded, pFocus.Peek(), pt.Animating())
		}
		if u := pt.Untracked(); len(u) > 0 {
			t.Fatalf("存在 Untracked=%v", u)
		}
		if w := pt.OwnedWrites(); len(w) > 0 {
			t.Fatalf("存在 OwnedWrites=%v", w)
		}
		if se := pt.StaticEffects(); len(se) > 0 {
			t.Fatalf("存在 StaticEffects=%v", se)
		}
	})
}
