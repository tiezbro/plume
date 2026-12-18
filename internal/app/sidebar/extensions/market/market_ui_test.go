package market

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	"plume/internal/app/state/kit"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/theme"
)

func testMarketPalette() theme.Palette {
	p := theme.Compute(true, theme.AccentBlue, 0.5)
	p.Reduced = true
	return p
}

func assertCleanMarketSignals(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("存在未追踪信号读取 Untracked=%v", u)
	}
	if w := tester.OwnedWrites(); len(w) > 0 {
		t.Fatalf("存在在反应体内写信号 OwnedWrites=%v", w)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("存在无依赖静态 Effect StaticEffects=%v", se)
	}
}

func TestResponsiveCardGridGeometryAndTintMark(t *testing.T) {
	if got := GridColsForWidth(1120); got != 3 {
		t.Fatalf("宽屏应为 3 列，got=%d", got)
	}
	if got := GridColsForWidth(720); got != 2 {
		t.Fatalf("中屏应为 2 列，got=%d", got)
	}
	if got := GridColsForWidth(480); got != 1 {
		t.Fatalf("窄屏应为 1 列，got=%d", got)
	}
	if FirstMarkLetter("agent-browser") != "A" || FirstMarkLetter("  设计合集") != "设" {
		t.Fatalf("首字母标记提取异常")
	}

	p := testMarketPalette()
	var hub stateext.HubState
	hub.EnsureInit()
	hub.SetTab(stateext.TabSkills)
	hub.Market.SetFilter(stateext.TabSkills, stateext.FilterAll)
	entries := []coremarket.Entry{
		{ID: "pack-a", Kind: coremarket.KindSkill, Name: "Alpha Pack", Description: "技能合集 A", Author: "Plume", Category: "效率", SkillsCount: 3},
		{ID: "pack-b", Kind: coremarket.KindSkill, Name: "Beta Pack", Description: "技能合集 B", Author: "Plume", Category: "设计", SkillsCount: 2},
		{ID: "pack-c", Kind: coremarket.KindSkill, Name: "Gamma Pack", Description: "技能合集 C", Author: "Plume", Category: "工程", SkillsCount: 4},
	}
	hub.Market.Catalog = coremarket.CatalogSnapshot{Entries: entries, Loaded: true}

	var openedID, installedID string
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
			BuildCatalogView(&hub, stateext.TabSkills, 3, entries, "", "其他", CatalogCallbacks{
				OnOpenDetail: func(e coremarket.Entry) { openedID = e.ID },
				OnInstall:    func(e coremarket.Entry) { installedID = e.ID },
			})
		})
	}, 1160, 600)
	tester.Frame()

	rA, okA := tester.Find("Alpha Pack")
	rB, okB := tester.Find("Beta Pack")
	rC, okC := tester.Find("Gamma Pack")
	if !okA || !okB || !okC {
		t.Fatalf("3 张市场卡片应全部渲染：okA=%v okB=%v okC=%v", okA, okB, okC)
	}
	if rA.Y != rB.Y || rB.Y != rC.Y {
		t.Fatalf("3 列网格中同排 3 张卡片应处于同一水平行：Y=(%.1f, %.1f, %.1f)", rA.Y, rB.Y, rC.Y)
	}
	if !(rA.X < rB.X && rB.X < rC.X) {
		t.Fatalf("3 列网格卡片应从左到右排列且无重叠：X=(%.1f, %.1f, %.1f)", rA.X, rB.X, rC.X)
	}

	if err := tester.Click("安装 Alpha Pack"); err != nil {
		t.Fatalf("点击技能合集 + 安装按钮失败：%v", err)
	}
	if installedID != "pack-a" {
		t.Fatalf("应触发 pack-a 安装回调，got=%q", installedID)
	}
	if err := tester.Click("Beta Pack"); err != nil {
		t.Fatalf("点击市场卡片进入详情失败：%v", err)
	}
	if openedID != "pack-b" {
		t.Fatalf("应触发 pack-b 详情回调，got=%q", openedID)
	}
	assertCleanMarketSignals(t, tester)
}

func TestFilterBarAndDetailViewFlow(t *testing.T) {
	p := testMarketPalette()
	var hub stateext.HubState
	hub.EnsureInit()
	hub.SetTab(stateext.TabSkills)
	entry := coremarket.Entry{
		ID: "pack-a", Kind: coremarket.KindSkill, Name: "Alpha Pack",
		Description: "用于验证详情页渲染", Version: "1.0.0", Author: "Plume", Category: "效率",
		Prompts: []string{"帮我审查 UI 布局"},
	}
	hub.Market.Catalog = coremarket.CatalogSnapshot{
		Entries: []coremarket.Entry{entry},
		Installed: map[string]coremarket.InstalledItem{
			"pack-a": {ID: "pack-a", Kind: coremarket.KindSkill, Name: "Alpha Pack", Version: "1.0.0"},
		},
		Loaded: true,
	}

	var triedPrompt string
	var uninstalled bool
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(12)).Children(func() {
			BuildFilterBar(
				&hub, stateext.TabSkills, []string{"效率", "设计", "工程", "文档"},
				func() string { return "已安装" }, func() string { return "全部分类" },
				func() string { return "更多" }, func() string { return "其他" }, 2,
			)
			BuildDetailView(&hub, entry, "# 详细介绍\n\n这是 Markdown 正文。", false, "", "其他", DetailCallbacks{
				OnUninstall: func(coremarket.Entry) { uninstalled = true },
				OnTryPrompt: func(pr string) { triedPrompt = pr },
			})
		})
	}, 960, 760)
	tester.Frame()

	if err := tester.Click("全部分类"); err != nil {
		t.Fatalf("点击全部分类筛选失败：%v", err)
	}
	if hub.Market.FilterFor(stateext.TabSkills) != stateext.FilterAll {
		t.Fatalf("期望切换至全部分类，got=%q", hub.Market.FilterFor(stateext.TabSkills))
	}
	if err := tester.Click("帮我审查 UI 布局"); err != nil {
		t.Fatalf("点击试试这样问失败：%v", err)
	}
	if triedPrompt != "帮我审查 UI 布局" {
		t.Fatalf("期望回调提示词，got=%q", triedPrompt)
	}
	if err := tester.Click("卸载"); err != nil {
		t.Fatalf("点击卸载按钮失败：%v", err)
	}
	if !uninstalled {
		t.Fatal("应触发卸载回调")
	}
	assertCleanMarketSignals(t, tester)
}

func TestBuildEntryIconRendersBitmapInsteadOfLetterFallback(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.NRGBA{R: 16, G: 185, B: 129, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	bmp, err := ui.DecodeBitmap(buf.Bytes())
	if err != nil || bmp == nil {
		t.Fatalf("解码测试 PNG 失败：%v", err)
	}

	p := testMarketPalette()
	var hub stateext.HubState
	hub.EnsureInit()
	hub.SetTab(stateext.TabPlugins)
	hub.Market.SetFilter(stateext.TabPlugins, stateext.FilterAll)
	iconURL := "https://example.invalid/chatgpt.png"
	hub.Market.Icons[iconURL] = bmp
	entries := []coremarket.Entry{
		{ID: "chatgpt", Kind: coremarket.KindPlugin, Name: "ChatGPT", Description: "真实图标渲染测试", IconURL: iconURL, Author: "Plume", Category: "工作流"},
	}

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
			BuildCatalogView(&hub, stateext.TabPlugins, 2, entries, "", "其他", CatalogCallbacks{})
		})
	}, 960, 420)
	tester.Frame()

	if _, ok := tester.Find("ChatGPT"); !ok {
		t.Fatal("带真实 PNG 图标的卡片未渲染")
	}
	if _, fallbackLetter := tester.Find("C"); fallbackLetter {
		t.Fatal("已提供真实 PNG 图标时不应退化显示文字首字母 C")
	}
	assertCleanMarketSignals(t, tester)
}

func TestBuildTintMarkNeverRendersSingleLetterFallback(t *testing.T) {
	p := testMarketPalette()
	names := []string{"agent-browser-cli", "check", "health", "hunt", "learn", "orca-cli", "orca-computer-use", "orchestration", "read", "think", "ui", "write"}
	seenOfficial := map[string]bool{}
	for _, n := range names {
		slug := OfficialPluginIconKeyFor(n)
		bmp := OfficialPluginBitmapFor(n)
		if slug == "" || bmp == nil {
			t.Fatalf("技能 %q 必须命中有效的官方 192x192 内嵌 PNG：slug=%q bmp=%v", n, slug, bmp)
		}
		seenOfficial[slug] = true
	}
	if len(seenOfficial) < 12 {
		t.Fatalf("12 个不同领域的本地技能应命中各不相同的官方高清 PNG 图标，got=%d (%v)", len(seenOfficial), seenOfficial)
	}

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Row().Style(s.Gap(8), s.Padding(12)).Children(func() {
			for _, n := range names {
				BuildEntryIcon("", n, nil, nil, 40, p.RBtn, false)
			}
		})
	}, 720, 120)
	tester.Frame()

	for _, forbidden := range []string{"A", "C", "H", "L", "O", "R", "T", "U", "W", "?"} {
		if _, found := tester.Find(forbidden); found {
			t.Fatalf("无图兜底严禁渲染单字符文字标记 %q", forbidden)
		}
	}
	assertCleanMarketSignals(t, tester)
}

func TestCardGridWindowedCullsOffscreenRowsAndSupportsInstantJump(t *testing.T) {
	p := testMarketPalette()
	var hub stateext.HubState
	hub.EnsureInit()
	hub.SetTab(stateext.TabConnectors)
	hub.Market.SetFilter(stateext.TabConnectors, stateext.FilterAll)
	entries := make([]coremarket.Entry, 78)
	for i := range entries {
		entries[i] = coremarket.Entry{
			ID:          fmt.Sprintf("conn-%02d", i),
			Kind:        coremarket.KindConnector,
			Name:        fmt.Sprintf("Connector Service %d", i+1),
			Description: "连接器说明文字，用于验证大网格窗口化裁剪与高度稳定性。",
			Author:      "Plume",
			Category:    "工作流",
		}
	}
	hub.Market.Catalog = coremarket.CatalogSnapshot{Entries: entries, Loaded: true}

	mounted := map[int]bool{}
	tester := ui.NewTester(func() {
		sig, _ := AcquireHubSignals(&hub)
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			layout.NativeScroll("win-grid-test", hub.HubScrollState(), layout.NativeScrollOptions{
				OnScrollElement: func(sc ui.Element) {
					scSize := sc.Size()
					ui.Watch(scSize.Get, func(sz, _ ui.Size) {
						if sz.Height > 0 {
							hub.Market.ScrollViewH = sz.Height
							sig.ScrollViewH.Set(sz.Height)
						}
					})
				},
			}, func() {
				center := ui.Column().Key("win-grid-center").Style(s.Width(s.Fill), s.Padding(0, 24, 48, 24))
				cSize := center.Size()
				ui.Watch(cSize.Get, func(sz, _ ui.Size) {
					if sz.Height > 0 {
						y := center.LayoutBounds().Y
						hub.Market.ScrollContentTop = y
						hub.Market.ScrollContentReady = true
						sig.ScrollContentTop.Set(y)
						sig.ScrollContentReady.Set(true)
					}
				})
				center.Children(func() {
					BuildCardGridWindowed(CardGridWindowSpec{
						Key:         "win-grid",
						Cols:        func() int { return 3 },
						Count:       func() int { return len(entries) },
						ScrollState: hub.HubScrollState(),
						ViewHeight:  sig.ScrollViewH.Get,
						ContentTopFunc: func() (float32, bool) {
							return sig.ScrollContentTop.Get(), sig.ScrollContentReady.Get()
						},
						Render: func(idx int) {
							mounted[idx] = true
							ui.OnCleanup(func() { delete(mounted, idx) })
							BuildCatalogCard(entries[idx], hub.Market.Catalog, nil, "", "其他", CatalogCallbacks{})
						},
					})
				})
			})
		})
	}, 1160, 760)
	tester.Frame()
	tester.Frame()

	if len(mounted) >= 54 {
		t.Fatalf("78 张卡片大网格必须裁剪屏幕外行以保持 120Hz，got mounted=%d", len(mounted))
	}
	if maxY := hub.HubScrollState().MaxY(); maxY < 2000 {
		t.Fatalf("窗口化裁剪后总滚动高度 MaxY 必须与完整网格保持一致，got=%.1f", maxY)
	}
	// 模拟拖拽滚动条瞬间跳到底部：窗口立即响应并挂载末张卡片。
	hub.HubScrollState().ScrollTo(0, hub.HubScrollState().MaxY())
	tester.Frame()
	tester.Frame()
	if _, ok := tester.Find("Connector Service 78"); !ok {
		t.Fatal("滚动条瞬间跳到底部后应立即可见末张卡片 Connector Service 78")
	}
	if len(mounted) >= 54 {
		t.Fatalf("跳到底部后仍应仅构建底部可见窗口卡片，got mounted=%d", len(mounted))
	}
	assertCleanMarketSignals(t, tester)
}

func TestCardGridWindowedScrollbarDragAndClampNeverBlank(t *testing.T) {
	p := testMarketPalette()
	var hub stateext.HubState
	hub.EnsureInit()
	hub.SetTab(stateext.TabConnectors)
	hub.Market.SetFilter(stateext.TabConnectors, stateext.FilterAll)
	allEntries := make([]coremarket.Entry, 78)
	for i := range allEntries {
		allEntries[i] = coremarket.Entry{
			ID:          fmt.Sprintf("conn-%02d", i),
			Kind:        coremarket.KindConnector,
			Name:        fmt.Sprintf("Connector Service %d", i+1),
			Description: "连接器说明文字，用于验证拖拽滚动条与筛选收缩时零白屏。",
			Author:      "Plume",
			Category:    "工作流",
		}
	}
	entriesSig := ui.NewSignalFunc(allEntries, func(_, _ []coremarket.Entry) bool { return false })
	hub.Market.Catalog = coremarket.CatalogSnapshot{Entries: allEntries, Loaded: true}

	tester := ui.NewTester(func() {
		sig, _ := AcquireHubSignals(&hub)
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			layout.NativeScroll("win-drag-test", hub.HubScrollState(), layout.NativeScrollOptions{
				OnScrollElement: func(sc ui.Element) {
					scSize := sc.Size()
					ui.Watch(scSize.Get, func(sz, _ ui.Size) {
						if sz.Height > 0 {
							hub.Market.ScrollViewH = sz.Height
							sig.ScrollViewH.Set(sz.Height)
						}
					})
				},
			}, func() {
				center := ui.Column().Key("win-drag-center").Style(s.Width(s.Fill), s.Padding(0, 24, 48, 24))
				cSize := center.Size()
				ui.Watch(cSize.Get, func(sz, _ ui.Size) {
					if sz.Height > 0 {
						y := center.LayoutBounds().Y
						hub.Market.ScrollContentTop = y
						hub.Market.ScrollContentReady = true
						sig.ScrollContentTop.Set(y)
						sig.ScrollContentReady.Set(true)
					}
				})
				center.Children(func() {
					ui.Box().Style(s.Width(s.Fill), s.Height(120))
					BuildCatalogView(&hub, stateext.TabConnectors, 3, nil, "", "其他", CatalogCallbacks{
						EntriesFunc: entriesSig.Get,
					})
				})
			})
		})
	}, 1160, 760)
	tester.Frame()
	tester.Frame()

	countVisible := func(list []coremarket.Entry) int {
		n := 0
		for i := range list {
			if r, ok := tester.Find(list[i].Name); ok && r.Y+r.H > 0 && r.Y < 760 {
				n++
			}
		}
		return n
	}

	// 1. 真实唤醒并向下、再向上大幅拖动右侧 Overlay 滚动条滑块，断言每一帧视口内均零白屏。
	tester.MoveTo(ui.Point{X: 1155, Y: 60})
	tester.Frame()
	tester.Advance(64 * time.Millisecond)
	tester.Press(ui.Point{X: 1155, Y: 60}, 0)
	tester.MoveTo(ui.Point{X: 1155, Y: 520})
	tester.Frame()
	if n := countVisible(allEntries); n < 6 {
		t.Fatalf("大幅向下拖拽滚动条当帧发生白屏：visible=%d at Y=%.1f", n, hub.HubScrollState().Y())
	}
	tester.MoveTo(ui.Point{X: 1155, Y: 80})
	tester.Frame()
	if n := countVisible(allEntries); n < 6 {
		t.Fatalf("大幅向上回拖滚动条当帧发生白屏：visible=%d at Y=%.1f", n, hub.HubScrollState().Y())
	}
	tester.MoveTo(ui.Point{X: 1155, Y: 420})
	tester.Frame()
	tester.Release(ui.Point{X: 1155, Y: 420})
	tester.Frame()
	if y := hub.HubScrollState().Y(); y < 400 {
		t.Fatalf("拖拽右侧 Overlay 滚动条滑块应明显向下滚动，got Y=%.1f", y)
	}
	if n := countVisible(allEntries); n < 6 {
		t.Fatalf("拖拽滚动条松手后视口内必须可见至少 6 张卡片（零白屏），got visible=%d at Y=%.1f", n, hub.HubScrollState().Y())
	}

	// 2. 位于高偏移处突然切换为较短筛选结果（24 张卡片触发 MaxY clamp）：首帧与次帧均绝不白屏。
	shortList := allEntries[:24]
	entriesSig.Set(shortList)
	tester.Frame()
	tester.Frame()
	if n := countVisible(shortList); n < 6 {
		t.Fatalf("筛选收缩触发滚动偏移 clamp 后视口必须仍正常渲染卡片（零白屏），got visible=%d at Y=%.1f MaxY=%.1f",
			n, hub.HubScrollState().Y(), hub.HubScrollState().MaxY())
	}
	assertCleanMarketSignals(t, tester)
}

func TestMarketHeaderAndFilterBarElectronTypographyParity(t *testing.T) {
	p := testMarketPalette()
	var hub stateext.HubState
	hub.EnsureInit()
	hub.SetTab(stateext.TabSkills)

	// 验证所有 Electron 货架均有非空图标，且未知货架回退 Shapes。
	for _, cat := range []string{"云与运维", "媒体", "工作流", "开发", "思考", "数据", "安全", "未知货架"} {
		if shelfIconFor(cat) == nil {
			t.Fatalf("货架 %q 必须返回有效 SVG 图标", cat)
		}
	}

	shelves := []string{"云与运维", "媒体", "工作流", "开发", "思考", "数据", "安全"}
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 24)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(1040)).Children(func() {
				BuildKindHeader(&hub, KindHeaderSpec{
					TabPluginsLabel:    func() string { return "插件" },
					TabSkillsLabel:     func() string { return "技能" },
					TabConnectorsLabel: func() string { return "连接器" },
					SearchPlaceholder:  func() string { return "搜索技能" },
					ClearSearchLabel:   func() string { return "清空搜索" },
					AddSkillLabel:      func() string { return "添加技能" },
					ShowAddSkill:       func() bool { return true },
				})
				BuildFilterBar(
					&hub, stateext.TabSkills, shelves,
					func() string { return "已安装" }, func() string { return "全部分类" },
					func() string { return "更多" }, func() string { return "其他" }, 5,
				)
			})
		})
	}, 1088, 220)
	tester.Frame()

	tabPlugins, okP := tester.Find("插件")
	tabSkills, okS := tester.Find("技能")
	tabConn, okC := tester.Find("连接器")
	if !okP || !okS || !okC {
		t.Fatalf("三类大标题应全部渲染：ok=(%v,%v,%v)", okP, okS, okC)
	}
	if tabPlugins.H < 22 || tabPlugins.H > 32 {
		t.Fatalf("顶栏三类标题应使用 20px FontH1 字号（高度在 22~32px），got H=%.1f", tabPlugins.H)
	}
	if tabPlugins.Y != tabSkills.Y || tabSkills.Y != tabConn.Y {
		t.Fatalf("顶栏三类标题应水平对齐：Y=(%.1f, %.1f, %.1f)", tabPlugins.Y, tabSkills.Y, tabConn.Y)
	}

	installedChip, okI := tester.Find("已安装")
	allChip, okA := tester.Find("全部分类")
	cloudChip, okCloud := tester.Find("云与运维")
	moreChip, okMore := tester.Find("更多")
	if !okI || !okA || !okCloud || !okMore {
		t.Fatalf("筛选条关键芯片应全部渲染：installed=%v all=%v cloud=%v more=%v", okI, okA, okCloud, okMore)
	}
	for name, r := range map[string]ui.Rect{"已安装": installedChip, "全部分类": allChip, "云与运维": cloudChip, "更多": moreChip} {
		if r.H < 31 || r.H > 33 {
			t.Fatalf("筛选条芯片 %q 应对齐 Electron 32px 高度，got H=%.1f", name, r.H)
		}
	}
	if moreChip.X+moreChip.W > 1064 {
		t.Fatalf("1040px 容器内 5 个内联货架 + 更多芯片不应溢出右边界：right=%.1f", moreChip.X+moreChip.W)
	}
	assertCleanMarketSignals(t, tester)
}

func makeTestPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.NRGBA{R: 59, G: 130, B: 246, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestLocalUploadInspectFingerprintAndReviewDialogFlow(t *testing.T) {
	dir := t.TempDir()
	manifestRaw := `{"manifestVersion":2,"id":"acme.reviewer","version":"2.1.0","displayName":"Acme Reviewer","runtime":"node","observe":"all","manage":"sessions","capabilities":[{"name":"network","scope":"outbound","domains":["api.acme.dev"]}]}`
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifestRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	wantManSum := sha256.Sum256([]byte(manifestRaw))
	wantManSHA := hex.EncodeToString(wantManSum[:])
	wantArtSum := sha256.Sum256([]byte("export const plugin = 2;\n"))
	wantArtSHA := hex.EncodeToString(wantArtSum[:])
	wantUISum := sha256.Sum256([]byte("<html><body>ok</body></html>"))
	wantUIDigest := hex.EncodeToString(wantUISum[:])

	p := testMarketPalette()
	var hub stateext.HubState
	hub.EnsureInit()

	// 1. 异步 OnInspectLocalDir 主路径：UI 线程仅置为校验中并交由宿主后台解析，绝不阻塞扫描产物。
	var inspectedDir string
	StartLocalPluginReview(&hub, dir, func(d string) { inspectedDir = d })
	if inspectedDir != dir || !hub.LocalUpload.Open || hub.LocalUpload.Preview.ID != "" {
		t.Fatalf("异步检查路径应立即打开校验中弹窗：inspected=%q state=%+v", inspectedDir, hub.LocalUpload)
	}

	var gotApproval LocalUploadApproval
	var confirmCalls int
	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		BuildLocalUploadReviewDialog(&hub, func(approval LocalUploadApproval) error {
			confirmCalls++
			gotApproval = approval
			return nil
		})
	}, 960, 760)
	tester.Frame()

	if _, ok := tester.Find("正在后台校验插件清单并计算 SHA-256 指纹…"); !ok {
		t.Fatalf("后台校验进行中应展示等待文案，texts=%v", tester.Texts())
	}
	// 后台结果到达前确认按钮处于禁用态。
	_ = tester.Click("确认信任并安装")
	tester.Frame()
	if confirmCalls != 0 {
		t.Fatalf("校验未完成前绝不能触发确认安装回调，got calls=%d", confirmCalls)
	}

	// 2. 模拟后台解析完成写入审阅快照，点击确认后透传完整 LocalUploadApproval 防 TOCTOU。
	preview := stateext.LocalPluginPreview{
		SrcDir:          dir,
		ID:              "acme.reviewer",
		Version:         "2.1.0",
		DisplayName:     "Acme Reviewer",
		Runtime:         coremarket.RuntimeNode,
		ProtocolVersion: coremarket.ProtocolVersionV2,
		Capabilities:    []stateext.LocalPluginCapPreview{{Name: "network", Scope: "outbound", Domains: []string{"api.acme.dev"}}},
		NetworkDomains:  []string{"api.acme.dev"},
		Observe:         "all",
		Manage:          "sessions",
		ManifestSHA256:  wantManSHA,
		ArtifactPath:    "dist/main.mjs",
		ArtifactSHA256:  wantArtSHA,
		UIAssetsDigest:  wantUIDigest,
	}
	hub.OpenLocalUploadReview(preview)
	SyncHubState(&hub)
	tester.Frame()

	for _, want := range []string{
		"Acme Reviewer", "Node", "Protocol v2", "api.acme.dev",
		"observe: all（观察全部会话）", "manage: sessions（会话代管）",
		"manifest.json: " + wantManSHA,
		"dist/main.mjs: " + wantArtSHA,
		"uiAssets: " + wantUIDigest,
	} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("本地上传审阅弹窗缺少关键信息 %q，texts=%v", want, tester.Texts())
		}
	}
	if err := tester.Click("确认信任并安装"); err != nil {
		t.Fatalf("点击确认信任并安装失败：%v", err)
	}
	tester.Frame()
	if confirmCalls != 1 || hub.LocalUpload.Open ||
		gotApproval.Dir != dir ||
		gotApproval.PluginID != "acme.reviewer" ||
		gotApproval.ManifestSHA256 != wantManSHA ||
		gotApproval.ArtifactSHA256 != wantArtSHA ||
		gotApproval.UIAssetsDigest != wantUIDigest {
		t.Fatalf("确认信任后应回传完整摘要快照并关闭弹窗：calls=%d approval=%+v open=%v", confirmCalls, gotApproval, hub.LocalUpload.Open)
	}

	// 3. 未注入异步回调时的轻量兜底：仅读 manifest.json（不扫描 dist/ 产物文件），非法目录展示错误。
	StartLocalPluginReview(&hub, dir, nil)
	if !hub.LocalUpload.Open || hub.LocalUpload.Preview.ID != "acme.reviewer" || hub.LocalUpload.Preview.ManifestSHA256 != wantManSHA {
		t.Fatalf("轻量兜底应仅凭 manifest.json 打开审阅预览：%+v", hub.LocalUpload)
	}
	OpenLocalPluginDirForReview(&hub, t.TempDir())
	if !hub.LocalUpload.Open || hub.LocalUpload.Error == "" || hub.LocalUpload.Preview.ID != "" {
		t.Fatalf("缺少 manifest.json 的目录应在弹窗内展示错误：%+v", hub.LocalUpload)
	}
	assertCleanMarketSignals(t, tester)
}

func TestDetailViewSafeReadmeImageObserveAllAndStewardFlow(t *testing.T) {
	root := t.TempDir()
	pluginDir := filepath.Join(root, "steward-plugin")
	if err := os.MkdirAll(filepath.Join(pluginDir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	pngBytes := makeTestPNGBytes(t)
	if err := os.WriteFile(filepath.Join(pluginDir, "assets", "shot.png"), pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	outsidePNG := filepath.Join(root, "outside.png")
	if err := os.WriteFile(outsidePNG, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(outsidePNG, filepath.Join(pluginDir, "assets", "link.png"))

	loader := SafeReadmeImageLoader(pluginDir)
	if src, err := loader("assets/shot.png"); err != nil || src == nil {
		t.Fatalf("合法相对路径图片应经 ResolveSafeReadmeImage 成功加载：src=%v err=%v", src, err)
	}
	for _, bad := range []string{"../outside.png", outsidePNG, "assets/link.png", "assets/bad.exe"} {
		if src, err := loader(bad); err == nil || src != nil {
			t.Fatalf("非法或逃逸图片路径 %q 必须被拦截：src=%v err=%v", bad, src, err)
		}
	}

	p := testMarketPalette()
	var hub stateext.HubState
	hub.EnsureInit()
	entry := coremarket.Entry{
		ID: "vendor.steward", Kind: coremarket.KindPlugin, Name: "Steward Agent",
		Description: "具备会话代管能力的 v2 插件", Version: "1.0.0", Author: "Plume",
		Runtime: coremarket.RuntimeNode, ProtocolVersion: coremarket.ProtocolVersionV2,
		Permissions: []string{"storage", "network"},
	}
	hub.Market.Catalog = coremarket.CatalogSnapshot{
		Entries:   []coremarket.Entry{entry},
		Installed: map[string]coremarket.InstalledItem{"vendor.steward": {ID: "vendor.steward", Kind: coremarket.KindPlugin, Name: "Steward Agent", Version: "1.0.0", Dir: pluginDir}},
		Loaded:    true,
	}

	activeSteward := ui.NewSignal("")
	claimedID := ""
	stoppedCount := 0
	openedSettingsID := ""
	renderStewardOverlay := ui.NewSignal(true)
	claimSteward := func(id string) error {
		claimedID = id
		activeSteward.Set(id)
		return nil
	}
	tester := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Current().Root().Style(s.Background(p.Shell))
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
				BuildDetailView(&hub, entry, "# 说明\n\n![合法截图](assets/shot.png)\n\n![越界图](../outside.png)", false, "", "其他", DetailCallbacks{
					PluginDir:             pluginDir,
					Runtime:               coremarket.RuntimeNode,
					ObserveScope:          "all",
					ManageScope:           "sessions",
					StewardActivePluginID: activeSteward.Get,
					HasSettings:           true,
					OnClaimSteward:        claimSteward,
					OnStopSteward: func() {
						stoppedCount++
						activeSteward.Set("")
					},
					OnOpenPluginSettings: func(id string) { openedSettingsID = id },
					BuildInlineSettings: func() bool {
						ui.Text("内联插件配置表单内容").Style(s.FontSize(theme.FontCaption), s.TextColor(p.Ink))
						return true
					},
				})
			})
			ui.Show(renderStewardOverlay, func() {
				BuildStewardConfirmDialog(&hub, claimSteward)
			})
		})
	}, 960, 960)
	tester.Frame()

	for _, want := range []string{"Node", "Protocol v2", "可观察全部会话（observe: all）", "独占代管会话（Steward）"} {
		if _, ok := tester.Find(want); !ok {
			t.Fatalf("详情页应展示 %q，texts=%v", want, tester.Texts())
		}
	}

	// 内联配置展开与跳转设置入口。
	if err := tester.Click("展开配置"); err != nil {
		t.Fatalf("点击展开配置失败：%v", err)
	}
	tester.Frame()
	if _, ok := tester.Find("内联插件配置表单内容"); !ok {
		t.Fatalf("展开内联配置后应渲染配置体，texts=%v", tester.Texts())
	}
	if err := tester.Click("配置插件"); err != nil {
		t.Fatalf("点击配置插件按钮失败：%v", err)
	}
	if openedSettingsID != "vendor.steward" {
		t.Fatalf("点击配置插件应回调 OnOpenPluginSettings，got=%q", openedSettingsID)
	}

	// Steward 独占代管开关：首次点击仅写入待确认状态（不由滚动树内部渲染弹窗），由顶层 Overlay 弹出确认框，确认后才调用 ClaimSteward。
	if err := tester.Click("开启独占代管"); err != nil {
		t.Fatalf("点击开启独占代管开关失败：%v", err)
	}
	renderStewardOverlay.Set(false)
	tester.Frame()
	if claimedID != "" {
		t.Fatalf("未经二次确认前绝不能直接调用 ClaimSteward，got=%q", claimedID)
	}
	if _, ok := tester.Find("授权「Steward Agent」独占代管会话？"); ok {
		t.Fatal("BuildDetailView 不应在滚动树内直接渲染 Steward 确认弹窗")
	}
	renderStewardOverlay.Set(true)
	tester.Frame()
	if _, ok := tester.Find("授权「Steward Agent」独占代管会话？"); !ok {
		t.Fatalf("顶层 Overlay 应弹出 Steward 二次确认弹窗，texts=%v", tester.Texts())
	}
	if err := tester.Click("确认开启代管"); err != nil {
		t.Fatalf("点击确认开启代管失败：%v", err)
	}
	tester.Frame()
	if claimedID != "vendor.steward" || activeSteward.Get() != "vendor.steward" {
		t.Fatalf("二次确认后应调用 ClaimSteward：claimed=%q active=%q", claimedID, activeSteward.Get())
	}
	if _, ok := tester.Find("当前代管中"); !ok {
		t.Fatalf("代管激活后应展示当前代管中状态，texts=%v", tester.Texts())
	}

	// 再次点击关闭开关应立即调用 StopSteward 收回代管权。
	if err := tester.Click("停止独占代管"); err != nil {
		t.Fatalf("点击停止独占代管开关失败：%v", err)
	}
	tester.Frame()
	if stoppedCount != 1 || activeSteward.Get() != "" {
		t.Fatalf("关闭开关应触发 StopSteward：stopped=%d active=%q", stoppedCount, activeSteward.Get())
	}

	// 有界条件轮询等待本地相对路径 4×4 PNG 异步解码完成：
	// 未完成前 markdown 渲染带文字与内边距的占位盒（宽 > 20px、高 > 16px），解码成功后替换为真实 4×4 图像节点。
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(2 * time.Second)
	defer timeout.Stop()
	var shotRect ui.Rect
	loaded := false
	for !loaded {
		tester.Frame()
		if r, ok := tester.Find("合法截图"); ok && r.W > 0 && r.W <= 8 && r.H > 0 && r.H <= 8 {
			shotRect = r
			loaded = true
			break
		}
		select {
		case <-timeout.C:
			r, _ := tester.Find("合法截图")
			t.Fatalf("等待本地 README 相对图片解码超时，rect=%+v texts=%v", r, tester.Texts())
		case <-ticker.C:
		}
	}
	if shotRect.W <= 0 || shotRect.H <= 0 {
		t.Fatalf("已加载的本地相对图片应具有有效图像尺寸，got=%+v", shotRect)
	}
	badRect, ok := tester.Find("越界图")
	if !ok || badRect.W <= 20 || badRect.H <= 16 {
		t.Fatalf("越界相对图片 ../outside.png 必须被拦截并停留在占位文字盒（而非 4×4 真实图像），ok=%v rect=%+v", ok, badRect)
	}
	assertCleanMarketSignals(t, tester)
}

func TestPluginSourceCardOnOpenDetailAndUninstallCallbacks(t *testing.T) {
	p := testMarketPalette()
	var hub stateext.HubState
	hub.EnsureInit()

	var openedIDs []string
	var uninstalledIDs []string
	sources := []coremarket.ResolvedPluginSource{
		{ID: "vendor.localone", Origin: coremarket.OriginLocal, Dir: "/tmp/local/vendor.localone"},
		{ID: "vendor.devtwo", Origin: coremarket.OriginEnvPath, Dir: "/tmp/dev/vendor.devtwo"},
	}

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(12)).Children(func() {
			for _, src := range sources {
				BuildPluginSourceCard(&hub, src, PluginSourceCardCallbacks{
					OnOpenDetail: func(id string) { openedIDs = append(openedIDs, id) },
					OnUninstallLocal: func(id string) error {
						uninstalledIDs = append(uninstalledIDs, id)
						return nil
					},
				})
			}
		})
	}, 720, 400)
	tester.Frame()

	if err := tester.Click("vendor.localone"); err != nil {
		t.Fatalf("点击本地插件来源卡片标题失败：%v", err)
	}
	if err := tester.Click("vendor.devtwo"); err != nil {
		t.Fatalf("点击开发路径来源卡片标题失败：%v", err)
	}
	if err := tester.Click("卸载本地版"); err != nil {
		t.Fatalf("点击卸载本地版失败：%v", err)
	}
	if len(openedIDs) != 2 || openedIDs[0] != "vendor.localone" || openedIDs[1] != "vendor.devtwo" {
		t.Fatalf("来源卡片详情回调不符合预期：%v", openedIDs)
	}
	if len(uninstalledIDs) != 1 || uninstalledIDs[0] != "vendor.localone" {
		t.Fatalf("来源卡片卸载回调不符合预期：%v", uninstalledIDs)
	}
	assertCleanMarketSignals(t, tester)
}

func TestDetailViewEnableToggleAndServiceConflicts(t *testing.T) {
	p := testMarketPalette()
	var hub stateext.HubState
	hub.EnsureInit()
	entry := coremarket.Entry{
		ID: "vendor.beta", Kind: coremarket.KindPlugin, Name: "Beta Plugin",
		Description: "验证详情页启停开关与命名服务冲突横幅", Version: "1.0.0",
		Runtime: coremarket.RuntimeNode, ProtocolVersion: coremarket.ProtocolVersionV2,
	}
	hub.Market.Catalog = coremarket.CatalogSnapshot{
		Entries: []coremarket.Entry{entry},
		Installed: map[string]coremarket.InstalledItem{
			"vendor.beta": {ID: "vendor.beta", Kind: coremarket.KindPlugin, Version: "1.0.0", Dir: "/tmp/plugins/vendor.beta"},
		},
		Loaded: true,
	}

	enabled := true
	var toggleErr error
	var toggleCalls []bool
	conflicts := []stateext.PluginServiceConflict{
		{Service: "svc.shared", WinnerPluginID: "vendor.alpha", IsWinner: false, Others: []string{"vendor.alpha"}},
		{Service: "svc.owned", WinnerPluginID: "vendor.beta", IsWinner: true, Others: []string{"vendor.gamma"}},
	}

	tester := ui.NewTester(func() {
		ui.Current().Root().Style(s.Background(p.Shell))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
			BuildDetailView(&hub, entry, "", false, "", "", DetailCallbacks{
				PluginDir: "/tmp/plugins/vendor.beta",
				ActiveOrigin: func() coremarket.PluginOrigin {
					return coremarket.OriginMarket
				},
				PluginEnabled: func() (bool, bool) {
					return enabled, true
				},
				OnTogglePlugin: func(on bool) error {
					toggleCalls = append(toggleCalls, on)
					if toggleErr != nil {
						return toggleErr
					}
					enabled = on
					if !on {
						conflicts = nil
					}
					return nil
				},
				ServiceConflicts: func() []stateext.PluginServiceConflict {
					return conflicts
				},
			})
		})
	}, 960, 720)
	tester.SetLocale("zh-Hans")
	defer tester.SetLocale("")
	tester.Frame()

	// 1. 应同时展示被覆盖与胜出两条冲突横幅，并支持 zh-Hans -> en -> zh-Hans 实时切换且英文态无中文残留。
	if !tester.HasText("svc.shared") || !tester.HasText("vendor.alpha") {
		t.Fatalf("应展示被覆盖服务冲突横幅，texts=%v", tester.Texts())
	}
	if !tester.HasText("svc.owned") || !tester.HasText("vendor.gamma") {
		t.Fatalf("应展示胜出服务冲突横幅，texts=%v", tester.Texts())
	}
	en := locales.In("en")
	tester.SetLocale("en")
	tester.Frame()
	if !tester.HasText(en.ExtMarketDetailToggleLabel()) ||
		!tester.HasText(en.ExtMarketConflictShadowed("svc.shared", "vendor.alpha")) ||
		!tester.HasText(en.ExtMarketConflictWinner("svc.owned", "vendor.gamma")) {
		t.Fatalf("英文态详情页启停开关或冲突横幅文案不符，texts=%v", tester.Texts())
	}
	for _, txt := range []string{
		en.ExtMarketDetailToggleLabel(),
		en.ExtMarketConflictShadowed("svc.shared", "vendor.alpha"),
		en.ExtMarketConflictWinner("svc.owned", "vendor.gamma"),
	} {
		for _, r := range txt {
			if unicode.Is(unicode.Han, r) {
				t.Fatalf("英文态详情页词条残留中文: %q", txt)
			}
		}
	}
	tester.SetLocale("zh-Hans")
	tester.Frame()

	// 2. 启停回调报错时应自动回滚开关并写入 ActionError。
	toggleErr = errors.New("sandbox busy")
	if err := tester.Click("启用插件"); err != nil {
		t.Fatalf("点击详情页启用开关失败：%v", err)
	}
	tester.Frame()
	if !enabled || hub.ActionError == "" {
		t.Fatalf("启停失败应回滚状态并记录错误：enabled=%v err=%q", enabled, hub.ActionError)
	}

	// 3. 正常停用后开关关闭，且关联冲突横幅实时消失。
	toggleErr = nil
	if err := tester.Click("启用插件"); err != nil {
		t.Fatalf("再次点击详情页启用开关失败：%v", err)
	}
	tester.Frame()
	if enabled || hub.ActionError != "" || len(toggleCalls) != 2 {
		t.Fatalf("停用插件结果异常：enabled=%v err=%q calls=%v", enabled, hub.ActionError, toggleCalls)
	}
	if tester.HasText("svc.shared") || tester.HasText("svc.owned") {
		t.Fatalf("冲突消除后横幅应同步消失，texts=%v", tester.Texts())
	}
	assertCleanMarketSignals(t, tester)
}

func cropRGBABytes(img image.Image, r ui.Rect) []byte {
	rect := image.Rect(int(r.X), int(r.Y), int(r.X+r.W), int(r.Y+r.H)).Intersect(img.Bounds())
	out := make([]byte, 0, rect.Dx()*rect.Dy()*4)
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			cr, cg, cb, ca := img.At(x, y).RGBA()
			out = append(out, byte(cr>>8), byte(cg>>8), byte(cb>>8), byte(ca>>8))
		}
	}
	return out
}

func TestBuildGalleryIconUsesOfficialBrandVectorSVG(t *testing.T) {
	p := testMarketPalette()
	render := func(build func()) []byte {
		tt := ui.NewTester(func() {
			theme.With(p, func() {
				ui.Current().Root().Style(s.Background(p.Shell))
				ui.Box().Style(s.Width(32), s.Height(32)).Children(build)
			})
		}, 32, 32)
		defer tt.Close()
		tt.Frame()
		assertCleanMarketSignals(t, tt)
		return cropRGBABytes(tt.Image(), ui.Rect{W: 32, H: 32})
	}

	cases := []struct {
		id, name string
		want     kit.ModelBrand
	}{
		{"antigravity-acp", "Antigravity (ACP)", kit.BrandAntigravity},
		{"codex-cli", "Codex CLI", kit.BrandOpenAI},
		{"gemini-cli-acp", "Gemini CLI (ACP)", kit.BrandGemini},
		{"kiro-cli-acp", "Kiro CLI (ACP)", kit.BrandKiro},
		{"opencode-acp", "OpenCode (ACP)", kit.BrandOpenCode},
		{"pi-coding-agent", "Pi Coding Agent", kit.BrandPi},
		{"qwen-code-acp", "Qwen Code (ACP)", kit.BrandQwen},
		{"chatgpt-subscription", "ChatGPT 订阅", kit.BrandOpenAI},
	}
	for _, tc := range cases {
		brand, _, ok := resolveBrandSpec(tc.id, tc.name)
		if !ok || brand != tc.want {
			t.Fatalf("插件 (%q, %q) 应命中品牌 %q，got=(%q, %v)", tc.id, tc.name, tc.want, brand, ok)
		}
		gotPix := render(func() { BuildGalleryIcon(tc.id, tc.name, nil, nil, nil) })
		wantPix := render(func() {
			ui.Box().Style(s.Width(arcGalleryIconS), s.Height(arcGalleryIconS), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				kit.BuildModelBrandIcon(tc.want, arcGalleryIconS)
			})
		})
		if !bytes.Equal(gotPix, wantPix) {
			t.Fatalf("插件 %q 的 BuildGalleryIcon 应直接渲染官方品牌矢量 SVG", tc.name)
		}
		fallbackPNG := OfficialPluginBitmapFor(tc.name)
		pngPix := render(func() { BuildGalleryIcon("unrelated", tc.name, fallbackPNG, nil, nil) })
		if bytes.Equal(gotPix, pngPix) {
			t.Fatalf("插件 %q 不应回退为官方通用 PNG 图标", tc.name)
		}
	}
}

func TestBuildCatalogViewRefreshesIconSlotOnHubRev(t *testing.T) {
	p := testMarketPalette()
	var hub stateext.HubState
	hub.EnsureInit()
	hub.SetTab(stateext.TabPlugins)
	hub.Market.SetFilter(stateext.TabPlugins, stateext.FilterAll)
	iconURL := "https://example.invalid/live-refresh.png"
	entries := []coremarket.Entry{
		{ID: "acme.live-icon", Kind: coremarket.KindPlugin, Name: "Live Icon Demo", Description: "图标异步刷新测试", IconURL: iconURL, Author: "Acme", Category: "工具"},
	}
	hub.Market.Catalog = coremarket.CatalogSnapshot{Entries: entries, Loaded: true}

	tester := ui.NewTester(func() {
		theme.With(p, func() {
			ui.Current().Root().Style(s.Background(p.Shell))
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
				BuildCatalogView(&hub, stateext.TabPlugins, 2, entries, "", "其他", CatalogCallbacks{})
			})
		})
	}, 960, 360)
	defer tester.Close()
	tester.SetLocale("zh-Hans")
	defer tester.SetLocale("")
	tester.Frame()

	wantLabel := locales.In("zh-Hans").ExtMarketViewDetailNamed("Live Icon Demo")
	var icoRect ui.Rect
	for _, n := range tester.AccessAll() {
		if n.Name == wantLabel && n.Bounds.W > 0 && n.Bounds.W <= 32 && n.Bounds.H > 0 && n.Bounds.H <= 32 {
			icoRect = n.Bounds
			break
		}
	}
	if icoRect.W <= 0 {
		t.Fatalf("未定位到卡片左上角图标槽，label=%q", wantLabel)
	}
	beforePix := cropRGBABytes(tester.Image(), icoRect)

	// 写入异步解码位图并触发 SyncHubState 后，图标槽像素应立即刷新。
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			img.Set(x, y, color.NRGBA{R: 16, G: 220, B: 96, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	bmp, err := ui.DecodeBitmap(buf.Bytes())
	if err != nil || bmp == nil {
		t.Fatalf("解码绿色测试 PNG 失败：%v", err)
	}
	hub.Market.Icons[iconURL] = bmp
	SyncHubState(&hub)
	tester.Frame()
	afterBmpPix := cropRGBABytes(tester.Image(), icoRect)
	if bytes.Equal(beforePix, afterBmpPix) {
		t.Fatal("更新 st.Market.Icons 并调用 SyncHubState 后，卡片图标槽像素未刷新")
	}

	// 切换为 SVG 图标缓存并再次 SyncHubState，图标槽同样应实时刷新。
	svg, err := ui.ParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" fill="#ef4444"/></svg>`))
	if err != nil || svg == nil {
		t.Fatalf("解析红色测试 SVG 失败：%v", err)
	}
	delete(hub.Market.Icons, iconURL)
	hub.Market.IconSVGs[iconURL] = svg
	SyncHubState(&hub)
	tester.Frame()
	afterSVGPix := cropRGBABytes(tester.Image(), icoRect)
	if bytes.Equal(afterBmpPix, afterSVGPix) || bytes.Equal(beforePix, afterSVGPix) {
		t.Fatal("更新 st.Market.IconSVGs 并调用 SyncHubState 后，卡片图标槽像素未刷新")
	}
	assertCleanMarketSignals(t, tester)
}
