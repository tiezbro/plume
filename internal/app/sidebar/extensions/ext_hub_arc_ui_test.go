// ext_hub_arc_ui_test.go 固化插件市场 Arc UI 改造的四项硬契约：
// 1. 顶栏移除无意义刷新按钮（改由重进页静默增量校验承担），展开式搜索正圆与浅色胶囊连体按钮组在全部 6 态下 X/Y/H 零跳动（<=0.5px），展开搜索时不推移按钮组且选中建议直达详情页；
// 2. 插件与连接器卡片采用 166px 垂直三段式呼吸感布局、悬停 160ms 浮现安装按钮且点击可达；
// 3. 二级筛选条滑动胶囊切换文字零抖宽与 0fps 停钟；
// 4. 市场首屏与详情页 README 加载期零误闪空态，数据就绪后 180ms 交叉淡出并停钟。
package extensions

import (
	"bytes"
	"image"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	extmarket "plume/internal/app/sidebar/extensions/market"
	stateext "plume/internal/app/state/extensions"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/core/commands/skills"
	"plume/internal/ui/tokens/theme"
)

func hasRoleStatusNode(tt *ui.Tester) bool {
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleStatus {
			return true
		}
	}
	return false
}

func TestHubKindHeaderTrailingZeroJumpAcrossAllTabsAndFilters(t *testing.T) {
	var hub stateext.HubState
	hub.EnsureInit()
	hub.SetTab(stateext.TabPlugins)
	hub.Market.SetFilter(stateext.TabPlugins, stateext.FilterAll)
	hub.Market.SetFilter(stateext.TabSkills, stateext.FilterAll)
	hub.Market.SetFilter(stateext.TabConnectors, stateext.FilterAll)

	entries := []coremarket.Entry{
		{ID: "p-1", Kind: coremarket.KindPlugin, Name: "Arc Plugin", Description: "插件测试", Version: "2.0.0", Author: "Plume", Category: "工具", Runtime: "native-bin"},
		{ID: "s-1", Kind: coremarket.KindSkill, Name: "Arc Skill", Description: "技能测试", Version: "1.0.0", Author: "Plume", Category: "效率", SkillsCount: 2},
		{ID: "c-1", Kind: coremarket.KindConnector, Name: "Arc Connector", Description: "连接器测试", Version: "1.0.0", Author: "Plume", Category: "数据", Runtime: "node"},
	}
	hub.Market.Catalog = coremarket.CatalogSnapshot{
		Entries: entries,
		Installed: map[string]coremarket.InstalledItem{
			"p-1": {ID: "p-1", Kind: coremarket.KindPlugin, Name: "Arc Plugin", Version: "1.0.0"},
		},
		Loaded: true,
	}

	revalidateCalls := 0
	var openedDetailID string
	host := HubHost{
		WorkspaceContextHost: WorkspaceContextHost{
			HasTopWindowHeader: true,
			Reduced:            true,
			Projects: func() []stateext.ProjectOption {
				return []stateext.ProjectOption{{ID: "proj-1", Name: "Plume Repo", Path: "/tmp/plume"}}
			},
		},
		MarketOpsHost: MarketOpsHost{
			OnEnsureMarketCatalog: func(force bool) {
				if force {
					t.Fatal("重新打开页面静默增量校验不应传 force=true")
				}
				revalidateCalls++
			},
			OnLoadMarketReadme:   func(e coremarket.Entry) { openedDetailID = e.ID },
			OnCreatePluginWithAI: func() {},
			OnUpdateAllMarket:    func() {},
		},
		SkillsOpsHost: SkillsOpsHost{
			OnWriteSkillWithAgent: func() {},
			SkillResult: func() skills.SkillLoadResult {
				return skills.SkillLoadResult{
					Skills: []skills.Skill{{Name: "local-skill", Description: "desc", Path: "/tmp/s/SKILL.md", Collection: "personal", Enabled: true}},
				}
			},
		},
	}

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: darkSig.Get(), Accent: theme.AccentBlue, Contrast: 0.5, Reduced: true}
		})
		theme.Bind(res)
		BuildHubPage(&hub, host)
	}, 1160, 760)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	if revalidateCalls != 1 {
		t.Fatalf("重进已加载市场页应自动经 c.Post 触发 1 次静默增量校验，got=%d", revalidateCalls)
	}
	if _, hasRefresh := tester.Find("刷新"); hasRefresh {
		t.Fatal("顶栏应已彻底移除无意义的手动刷新按钮")
	}

	type anchorSnap struct {
		search  ui.Rect
		primary ui.Rect
		more    ui.Rect
	}
	capture := func(searchLabel, primaryLabel string) anchorSnap {
		t.Helper()
		sr := hubMustFind(t, tester, searchLabel)
		pr := hubMustFind(t, tester, primaryLabel)
		mr := hubMustFind(t, tester, "更多操作")
		if math.Abs(float64(sr.W-32)) > 2 || math.Abs(float64(sr.H-32)) > 2 {
			t.Fatalf("展开式搜索折叠态应为正圆按钮（~32..34px），got=%+v", sr)
		}
		if math.Abs(float64(pr.H-32)) > 2 || math.Abs(float64(mr.H-32)) > 2 {
			t.Fatalf("浅色胶囊连体按钮组内分段高度应稳定对齐 32~34px：primary=%.1f more=%.1f", pr.H, mr.H)
		}
		if math.Abs(float64((pr.Y+pr.H/2)-(mr.Y+mr.H/2))) > 0.5 || math.Abs(float64((sr.Y+sr.H/2)-(pr.Y+pr.H/2))) > 1.5 {
			t.Fatalf("顶栏搜索正圆与胶囊连体按钮组应位于同一水平中轴：search=%+v primary=%+v more=%+v", sr, pr, mr)
		}
		return anchorSnap{search: sr, primary: pr, more: mr}
	}

	base := capture("搜索插件…", "新建插件")

	steps := []struct {
		name         string
		tab          stateext.HubTab
		filter       string
		searchLabel  string
		primaryLabel string
	}{
		{"技能-全部", stateext.TabSkills, stateext.FilterAll, "搜索技能…", "添加技能"},
		{"技能-已安装(含项目作用域+全部更新)", stateext.TabSkills, stateext.FilterInstalled, "搜索技能…", "添加技能"},
		{"连接器-全部", stateext.TabConnectors, stateext.FilterAll, "搜索连接器…", "添加连接器"},
		{"连接器-已安装", stateext.TabConnectors, stateext.FilterInstalled, "搜索连接器…", "添加连接器"},
		{"插件-已安装", stateext.TabPlugins, stateext.FilterInstalled, "搜索插件…", "新建插件"},
		{"插件-全部", stateext.TabPlugins, stateext.FilterAll, "搜索插件…", "新建插件"},
	}

	for _, st := range steps {
		hub.SetTab(st.tab)
		hub.Market.SetFilter(st.tab, st.filter)
		SyncHubState(&hub)
		tester.Frame()
		tester.Frame()

		cur := capture(st.searchLabel, st.primaryLabel)
		for kind, pair := range map[string][2]ui.Rect{
			"展开搜索正圆": {cur.search, base.search},
			"按钮组主动作": {cur.primary, base.primary},
			"按钮组下拉段": {cur.more, base.more},
		} {
			dx := math.Abs(float64(pair[0].X - pair[1].X))
			dy := math.Abs(float64(pair[0].Y - pair[1].Y))
			dh := math.Abs(float64(pair[0].H - pair[1].H))
			if dx > 0.5 || dy > 0.5 || dh > 0.5 {
				t.Fatalf("切换至 %s 后顶栏 %s 发生跳动: cur=%+v base=%+v (dx=%.2f dy=%.2f dh=%.2f)",
					st.name, kind, pair[0], pair[1], dx, dy, dh)
			}
		}

		// 验证「技能 › 已安装」的项目作用域按钮和「全部更新」已下沉到二级栏（Y 严格大于顶栏底缘）。
		if st.tab == stateext.TabSkills && st.filter == stateext.FilterInstalled {
			projRect := hubMustFind(t, tester, "个人技能")
			if projRect.Y <= base.primary.Y+base.primary.H {
				t.Fatalf("项目作用域按钮应位于二级筛选栏而非顶栏: proj=%+v topAction=%+v", projRect, base.primary)
			}
			updRect := hubMustFind(t, tester, "全部更新")
			if updRect.Y <= base.primary.Y+base.primary.H {
				t.Fatalf("全部更新按钮应位于二级筛选栏而非顶栏: upd=%+v topAction=%+v", updRect, base.primary)
			}
		}
	}

	// 验证展开式搜索向左生长时不推移右侧胶囊按钮组，且点击下方推荐面板项可直达详情页并自动折回正圆。
	hubMustClick(t, tester, "搜索插件…")
	tester.Frame()
	tester.Frame()
	expandedPrimary := hubMustFind(t, tester, "新建插件")
	if math.Abs(float64(expandedPrimary.X-base.primary.X)) > 0.5 {
		t.Fatalf("展开搜索向左生长期间不得推移右侧胶囊按钮组：expanded=%+v base=%+v", expandedPrimary, base.primary)
	}
	if !tester.HasText("推荐") {
		t.Fatalf("展开空搜索框聚焦后应弹出下方推荐结果面板，texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyDown)
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if openedDetailID != "p-1" || hub.Market.FocusedEntryID != "p-1" {
		t.Fatalf("通过展开搜索结果面板回车选中应直达 p-1 详情页，got opened=%q focused=%q", openedDetailID, hub.Market.FocusedEntryID)
	}
	assertCleanExtSignals(t, tester)
}

func TestHubArcHeaderMotionCrossfadeAndPointerSelectFromSearchPanel(t *testing.T) {
	var hub stateext.HubState
	hub.EnsureInit()
	hub.SetTab(stateext.TabPlugins)
	hub.Market.SetFilter(stateext.TabPlugins, stateext.FilterAll)
	hub.Market.SetFilter(stateext.TabSkills, stateext.FilterAll)
	hub.Market.Catalog = coremarket.CatalogSnapshot{
		Entries: []coremarket.Entry{
			{ID: "p-1", Kind: coremarket.KindPlugin, Name: "Quantum Inspector", Description: "插件测试", Version: "1.0.0", Author: "Plume", Category: "工具"},
			{ID: "s-1", Kind: coremarket.KindSkill, Name: "Alpha Skill", Description: "技能测试", Version: "1.0.0", Author: "Plume", Category: "效率"},
		},
		Loaded: true,
	}

	var openedID string
	host := HubHost{
		WorkspaceContextHost: WorkspaceContextHost{HasTopWindowHeader: true},
		MarketOpsHost: MarketOpsHost{
			OnCreatePluginWithAI: func() {},
			OnLoadMarketReadme:   func(e coremarket.Entry) { openedID = e.ID },
		},
		SkillsOpsHost: SkillsOpsHost{OnWriteSkillWithAgent: func() {}},
	}

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: darkSig.Get(), Accent: theme.AccentBlue, Contrast: 0.5, Reduced: false}
		})
		theme.Bind(res)
		BuildHubPage(&hub, host)
	}, 1160, 760)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	tester.Frame()
	tester.Frame()

	moreBefore := hubMustFind(t, tester, "更多操作")

	// 1. 切到技能页：验证胶囊按钮组主段原地触发交叉微升换字（过渡帧新旧双字交错），收敛后 0fps 停钟且菜单段位置零漂移。
	hub.SetTab(stateext.TabSkills)
	SyncHubState(&hub)
	tester.Advance(48 * time.Millisecond)
	if !tester.HasText("新建插件") || !tester.HasText("添加技能") {
		t.Fatalf("跨页签切换过渡帧应可见按钮组主段新旧文案交错微升换字，texts=%v", tester.Texts())
	}
	for range 30 {
		tester.Advance(16 * time.Millisecond)
	}
	if tester.HasText("新建插件") || !tester.HasText("添加技能") {
		t.Fatalf("按钮组换字收敛后应仅保留新文案「添加技能」，texts=%v", tester.Texts())
	}
	if tester.Animating() {
		t.Fatal("跨页签切换与按钮组换字收敛后应严格 0fps 停钟")
	}
	moreAfter := hubMustFind(t, tester, "更多操作")
	if math.Abs(float64(moreAfter.X-moreBefore.X)) > 0.5 || math.Abs(float64(moreAfter.Y-moreBefore.Y)) > 0.5 {
		t.Fatalf("按钮组换字收敛后菜单段不得产生位置漂移：before=%+v after=%+v", moreBefore, moreAfter)
	}

	// 2. 点击正圆展开式搜索按钮 -> 推进 300ms 展开完成 -> 鼠标悬停并真实点击浮层推荐项（验证 blur 不抢跑丢点击）。
	hubMustClick(t, tester, "搜索技能…")
	for range 28 {
		tester.Advance(16 * time.Millisecond)
	}
	if !tester.HasText("推荐") {
		t.Fatalf("点击展开式搜索后应平滑展示推荐结果浮层，texts=%v", tester.Texts())
	}
	// 定位浮层内 "Alpha Skill"（Y 在顶栏底缘以下、且位于右侧浮层区域内）。
	var optRect ui.Rect
	for _, n := range tester.AccessAll() {
		if n.Name == "Alpha Skill" && n.Bounds.X > 650 && n.Bounds.Y < 260 {
			optRect = n.Bounds
			break
		}
	}
	if optRect.W <= 0 {
		t.Fatalf("未在展开搜索结果浮层中找到 Alpha Skill 推荐项，all=%v", tester.Texts())
	}
	tester.MoveTo(ui.Point{X: optRect.X + optRect.W/2, Y: optRect.Y + optRect.H/2})
	tester.Advance(16 * time.Millisecond)
	tester.ClickAt(ui.Point{X: optRect.X + optRect.W/2, Y: optRect.Y + optRect.H/2})
	for range 24 {
		tester.Advance(16 * time.Millisecond)
	}
	if openedID != "s-1" || hub.Market.FocusedEntryID != "s-1" {
		t.Fatalf("鼠标真实点击搜索结果浮层项应直达 s-1 详情页且不被 blur 吞掉点击，got opened=%q focused=%q", openedID, hub.Market.FocusedEntryID)
	}
	assertCleanExtSignals(t, tester)
}

func TestArcGalleryCardThreeBandGeometryHoverRevealAndMarketSkeletonCrossFade(t *testing.T) {
	var hub stateext.HubState
	hub.EnsureInit()
	hub.SetTab(stateext.TabPlugins)
	hub.Market.SetFilter(stateext.TabPlugins, stateext.FilterAll)

	catalogEntries := []coremarket.Entry{
		{
			ID: "arc-native", Kind: coremarket.KindPlugin, Name: "Quantum Inspector",
			Description: "提供三段式高呼吸感卡片与悬停浮现安装动作测试说明。",
			Version:     "1.2.0", Author: "Plume", Category: "工具", Runtime: "native-bin",
		},
		{
			ID: "arc-short", Kind: coremarket.KindPlugin, Name: "Minimal Tool",
			Description: "单行短说明",
			Version:     "0.9.0", Author: "Acme", Category: "工具", Runtime: "node",
		},
	}

	var installedID, openedID string
	catalogRequested := false
	host := HubHost{
		WorkspaceContextHost: WorkspaceContextHost{HasTopWindowHeader: true},
		MarketOpsHost: MarketOpsHost{
			OnEnsureMarketCatalog: func(bool) {
				catalogRequested = true
				hub.Market.CatalogLoading = true
				SyncHubState(&hub)
			},
			OnInstallMarketEntry: func(e coremarket.Entry) { installedID = e.ID },
			OnLoadMarketReadme:   func(e coremarket.Entry) { openedID = e.ID },
		},
	}

	darkSig := ui.NewSignal(false)
	tester := ui.NewTester(func() {
		res := theme.NewResolver(func() theme.Target {
			return theme.Target{Dark: darkSig.Get(), Accent: theme.AccentBlue, Contrast: 0.5, Reduced: false}
		})
		theme.Bind(res)
		BuildHubPage(&hub, host)
	}, 1160, 760)
	defer tester.Close()
	tester.SetLocale("zh-Hans")

	// 1. 首屏宽限期内不误闪空分类或预留页，也不快闪骨架；超过 120ms 慢拉取后展示 1:1 骨架网格（RoleStatus）。
	tester.Frame()
	if hasRoleStatusNode(tester) {
		t.Fatal("市场首屏 120ms 宽限期内不应快闪骨架屏")
	}
	if tester.HasText("v2 插件运行时（Node / Native 双轨）") || tester.HasText("该分类暂无条目") {
		t.Fatalf("市场首帧加载期不得误闪预留页或空分类，texts=%v", tester.Texts())
	}
	if !catalogRequested {
		t.Fatal("首帧后应经 c.Post 触发 OnEnsureMarketCatalog")
	}
	tester.Advance(140 * time.Millisecond)
	if !hasRoleStatusNode(tester) {
		t.Fatal("市场慢加载超过 120ms 后应展示骨架屏占位")
	}

	// 2. 数据到达后骨架先原位退净再显影卡片（零双曝光重影），完成后彻底卸载并 0fps 停钟。
	hub.Market.CatalogLoading = false
	hub.Market.Catalog = coremarket.CatalogSnapshot{Entries: catalogEntries, Loaded: true}
	SyncHubState(&hub)
	for range 26 {
		tester.Advance(16 * time.Millisecond)
		if hasRoleStatusNode(tester) && tester.HasText("Quantum Inspector") {
			t.Fatal("市场骨架退场与画廊卡片严禁同帧重叠产生双曝光重影")
		}
	}
	if hasRoleStatusNode(tester) {
		t.Fatal("交接完成后市场骨架屏应彻底卸载")
	}
	if !tester.HasText("Quantum Inspector") {
		t.Fatalf("市场目录加载完成后应展示 Quantum Inspector，texts=%v", tester.Texts())
	}
	if tester.Animating() {
		t.Fatal("市场卡片揭幕收敛后应严格 0fps 停钟")
	}
	for _, noise := range []string{"Native", "Node", "v1.2.0", "v0.9.0"} {
		if tester.HasText(noise) {
			t.Fatalf("未安装市场卡片不应展示无区分度右上标签 %q，texts=%v", noise, tester.Texts())
		}
	}

	// 3. 核验 Arc UI 垂直三段几何：左缘对齐、上中下垂直递进、单行短说明与两行说明底栏严格齐平。
	title1 := hubMustFind(t, tester, "Quantum Inspector")
	desc1 := hubMustFind(t, tester, "提供三段式高呼吸感卡片与悬停浮现安装动作测试说明。")
	author1 := hubMustFind(t, tester, "Plume")
	author2 := hubMustFind(t, tester, "Acme")
	if !(title1.Y < desc1.Y && desc1.Y < author1.Y) {
		t.Fatalf("画廊卡片应保持垂直三段顺序（标题 < 简介 < 底栏）：title=%.1f desc=%.1f footer=%.1f", title1.Y, desc1.Y, author1.Y)
	}
	// 左下元信息包含 12px 图标 + 4px 间距，因此文字左缘距图标/标题基准线精确为 16px（0.5px 内对齐）。
	if math.Abs(float64((author1.X-16)-title1.X)) > 0.5 {
		t.Fatalf("标题与底栏左下元信息图标应严格对齐同一左基准线：title.X=%.1f authorText.X=%.1f", title1.X, author1.X)
	}
	if math.Abs(float64(author1.Y-author2.Y)) > 0.5 {
		t.Fatalf("两行与单行简介卡片总高应统一为 %.0fpx 且底栏水平齐平：y1=%.1f y2=%.1f", extmarket.ArcGalleryCardH, author1.Y, author2.Y)
	}

	// 4. 核验画廊卡片右下角「安装」静止态隐形、悬停后 160ms 平滑浮现且点击精准触发安装与详情回调。
	// Shelves 按名称排序，Minimal Tool (arc-short) 位于第 1 列，Quantum Inspector (arc-native) 位于第 2 列。
	title2 := hubMustFind(t, tester, "Minimal Tool")
	firstInstallRect := hubMustFind(t, tester, "安装")
	actionCrop := func() []byte {
		img := tester.Image()
		rect := image.Rect(
			int(firstInstallRect.X)-2, int(firstInstallRect.Y)-2,
			int(firstInstallRect.X+firstInstallRect.W)+2, int(firstInstallRect.Y+firstInstallRect.H)+2,
		).Intersect(img.Bounds())
		var buf bytes.Buffer
		for y := rect.Min.Y; y < rect.Max.Y; y++ {
			for x := rect.Min.X; x < rect.Max.X; x++ {
				r, g, b, a := img.At(x, y).RGBA()
				buf.Write([]byte{byte(r >> 8), byte(g >> 8), byte(b >> 8), byte(a >> 8)})
			}
		}
		return buf.Bytes()
	}
	idlePix := actionCrop()

	tester.MoveTo(ui.Point{X: title2.X + 40, Y: title2.Y + 20})
	for range 16 {
		tester.Advance(16 * time.Millisecond)
	}
	hoverPix := actionCrop()
	if bytes.Equal(idlePix, hoverPix) {
		t.Fatal("悬停卡片后右下角「安装」动作区像素未发生变化，未生效 160ms 悬停浮现")
	}
	if err := tester.Click("安装"); err != nil {
		t.Fatalf("点击悬停浮现的安装按钮失败: %v", err)
	}
	if installedID != "arc-short" {
		t.Fatalf("期望触发第一张卡片 arc-short 安装回调，got=%q", installedID)
	}
	hubMustClick(t, tester, "Quantum Inspector")
	tester.Frame()
	if openedID != "arc-native" {
		t.Fatalf("期望打开 arc-native 详情页，got=%q", openedID)
	}

	// 5. 模拟详情页 README 慢加载（越过 120ms 宽限期）-> 加载完成原位交接，同时切深色主题验证零异常。
	hub.Market.ReadmeLoading = "arc-native"
	SyncHubState(&hub)
	tester.Frame()
	tester.Advance(140 * time.Millisecond)
	if !hasRoleStatusNode(tester) {
		t.Fatal("详情页 README 超过 120ms 慢加载期应渲染结构化文档骨架屏")
	}
	hub.Market.ReadmeLoading = ""
	hub.Market.Readmes["arc-native@1.2.0"] = "# Quantum Inspector\n\n已加载完整说明文档。"
	SyncHubState(&hub)
	for range 24 {
		tester.Advance(16 * time.Millisecond)
	}
	if hasRoleStatusNode(tester) || !tester.HasText("已加载完整说明文档。") {
		t.Fatalf("README 加载完成后应卸载骨架并展示正文，texts=%v", tester.Texts())
	}
	darkSig.Set(true)
	for range 20 {
		tester.Advance(16 * time.Millisecond)
	}
	if tester.Animating() {
		t.Fatal("深色主题切换收敛后应严格 0fps 停钟")
	}

	// 6. 返回列表页并在深色模式下悬停卡片，像素级验证右下「安装」按钮高对比清晰显现（防隐形回归）。
	hub.Market.CloseDetail()
	SyncHubState(&hub)
	tester.MoveTo(ui.Point{X: 10, Y: 10})
	for range 16 {
		tester.Advance(16 * time.Millisecond)
	}
	darkTitle := hubMustFind(t, tester, "Minimal Tool")
	darkInstallRect := hubMustFind(t, tester, "安装")
	darkIdleImg := tester.Image()
	tester.MoveTo(ui.Point{X: darkTitle.X + 40, Y: darkTitle.Y + 20})
	for range 20 {
		tester.Advance(16 * time.Millisecond)
	}
	darkHoverImg := tester.Image()
	maxChanDiff := 0
	for y := int(darkInstallRect.Y); y < int(darkInstallRect.Y+darkInstallRect.H) && y < darkHoverImg.Bounds().Max.Y; y++ {
		for x := int(darkInstallRect.X); x < int(darkInstallRect.X+darkInstallRect.W) && x < darkHoverImg.Bounds().Max.X; x++ {
			r1, g1, b1, _ := darkIdleImg.At(x, y).RGBA()
			r2, g2, b2, _ := darkHoverImg.At(x, y).RGBA()
			dr := int(math.Abs(float64(int(r2>>8) - int(r1>>8))))
			dg := int(math.Abs(float64(int(g2>>8) - int(g1>>8))))
			db := int(math.Abs(float64(int(b2>>8) - int(b1>>8))))
			if dr > maxChanDiff {
				maxChanDiff = dr
			}
			if dg > maxChanDiff {
				maxChanDiff = dg
			}
			if db > maxChanDiff {
				maxChanDiff = db
			}
		}
	}
	if maxChanDiff < 120 {
		t.Fatalf("深色模式下悬停卡片后右下角「安装」按钮对比度过低（max_diff=%d < 120）", maxChanDiff)
	}
	assertCleanExtSignals(t, tester)
}
