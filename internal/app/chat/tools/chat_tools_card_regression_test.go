// chat_tools_card_regression_test.go 回归验证工具聚合胶囊、品牌徽章防误吸、工具行窄热区与一体化展开详情交互。
package tools

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/ui/tokens/theme"
)

func saveToolVisualPNG(t *testing.T, name string, tester *ui.Tester) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("PLUME_TOOLS_VISUAL_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tester.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestCollectGroupBrandBadgesSkipsNonWebToolResultURLs(t *testing.T) {
	readIn, _ := json.Marshal(map[string]any{"path": "main.go"})
	bashIn, _ := json.Marshal(map[string]any{"command": "ls -1"})
	calls := []*state.ToolCallEntry{
		{Id: "tc-read", Name: "read", Input: readIn, Result: "package main\nimport \"github.com/egoist/mygo/ui\"\n", Done: true},
		{Id: "tc-bash", Name: "bash", Input: bashIn, Result: "main.go\ngo.mod\n", Done: true},
	}
	badges := CollectGroupBrandBadges(calls, 4)
	for _, b := range badges {
		if b.ID == "github" {
			t.Fatalf("读取本地代码文件不应把 import 中的 github.com URL 误吸为品牌图标：badges=%v", badges)
		}
	}

	// 联网工具仍应正确提取正文中的网站品牌。
	webIn, _ := json.Marshal(map[string]any{"query": "mygo github"})
	webBadges := CollectGroupBrandBadges([]*state.ToolCallEntry{{
		Id: "tc-web", Name: "web_search", Input: webIn, Result: "https://github.com/egoist/mygo", Done: true,
	}}, 4)
	foundGH := false
	for _, b := range webBadges {
		if b.ID == "github" {
			foundGH = true
		}
	}
	if !foundGH {
		t.Fatalf("联网搜索工具应继续正常提取 github 品牌徽章，实际 badges=%v", webBadges)
	}
}

func TestToolGroupRowHotzoneUnifiedExecCardAndCollapse(t *testing.T) {
	a := &state.App{}
	a.Prefs.ReduceMotion = "off"
	a.Composer.Panes.Primary = state.NewChatPane("primary", state.ModeFull)
	a.Composer.Panes.Primary.SessionID = "s-tools-card"

	lsIn, _ := json.Marshal(map[string]any{"path": "."})
	var dirBuf strings.Builder
	for _, name := range []string{
		"Applications/", "Library/", "System/", "Users/", "Volumes/", "bin/", "cores/", "dev/",
		"etc/", "home/", "opt/", "pkg/", "private/", "sbin/", "tmp/", "usr/", "var/",
		"main.go", "go.mod", "README.md",
	} {
		dirBuf.WriteString(name)
		dirBuf.WriteByte('\n')
	}
	bashIn, _ := json.Marshal(map[string]any{
		"command":     `python3 fibonacci.py 10 && python3 -c "from fibonacci import fib; print(fib(50))"`,
		"description": "运行脚本验证输出",
	})
	failIn, _ := json.Marshal(map[string]any{
		"command":     `cat /nonexistent/file.txt`,
		"description": "验证错误输出卡片",
	})

	tcLS := &state.ToolCallEntry{Id: "tc-ls", Name: "ls", Input: lsIn, Result: strings.TrimSpace(dirBuf.String()), Done: true}
	tcBash := &state.ToolCallEntry{Id: "tc-bash", Name: "bash", Input: bashIn, Result: "[0, 1, 1, 2, 3, 5, 8, 13, 21, 34]\n12586269025", Done: true}
	tcFail := &state.ToolCallEntry{Id: "tc-fail", Name: "bash", Input: failIn, Result: "cat: /nonexistent/file.txt: No such file or directory\nexit status 1", Done: true, IsError: true}

	members := []state.ToolGroupMember{{Call: tcLS}, {Call: tcBash}, {Call: tcFail}}
	sv := &state.SessionView{Id: "s-tools-card"}
	sv.SetGroupOpen("grp-demo", true)
	tcBash.Expanded = true
	darkSig := ui.NewSignal(false)

	v := newView(a, nil)
	tester := ui.NewTester(func() {
		ui.DynamicOn(darkSig.Get, func(isDark bool) {
			p := theme.Compute(isDark, s.Hex("#339cff"), 0.5)
			theme.ApplyContextWithFont(p, "")
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Background(p.Shell)).Children(func() {
				v.buildToolGroupFor(sv, a.Composer.Panes.Primary, "grp-demo", members, false)
			})
		})
	}, 900, 760)

	for range 12 {
		tester.Advance(24 * time.Millisecond)
		tester.Frame()
	}

	// 1. 验证工具调用行热区贴合内容宽度，不再铺满整个 852px 列宽。
	rowRect, ok := tester.Find("运行脚本验证输出")
	if !ok {
		t.Fatalf("找不到工具调用行「运行脚本验证输出」，texts=%q", tester.Texts())
	}
	if rowRect.W > 360 {
		t.Fatalf("工具调用行按钮热区应紧贴内容宽度，不应铺满整列空白：实际 rect=%+v", rowRect)
	}
	// 悬停行右侧空白区（x=700）不应命中工具行高亮（与基准态像素一致）。
	baseImg := tester.Image()
	basePix := append([]byte(nil), baseImg.Pix...)
	tester.MoveTo(ui.Point{X: 700, Y: rowRect.Y + rowRect.H/2})
	for range 4 {
		tester.Advance(24 * time.Millisecond)
		tester.Frame()
	}
	rightHoverImg := tester.Image()
	rowDiff := 0
	for y := int(rowRect.Y); y < int(rowRect.Y+rowRect.H); y++ {
		for x := int(rowRect.X); x < int(rowRect.X+rowRect.W); x++ {
			off := rightHoverImg.PixOffset(x, y)
			if rightHoverImg.Pix[off] != basePix[off] || rightHoverImg.Pix[off+1] != basePix[off+1] || rightHoverImg.Pix[off+2] != basePix[off+2] {
				rowDiff++
			}
		}
	}
	if rowDiff > 0 {
		t.Fatalf("鼠标悬停右侧空白区域不应触发左侧工具行高亮，rowDiff=%d", rowDiff)
	}

	// 2. 验证 bash 展开后使用一体化执行卡片，可独立复制命令和输出。
	if !tester.HasText("运行结果") {
		t.Fatalf("展开 bash 应渲染一体化运行结果分区，texts=%q", tester.Texts())
	}
	if err := tester.Click("复制输出"); err != nil {
		t.Fatalf("点击复制输出失败: %v (texts=%q)", err, tester.Texts())
	}
	tester.Advance(32 * time.Millisecond)
	tester.Frame()
	if !strings.Contains(tester.Clipboard(), "12586269025") {
		t.Fatalf("复制输出剪贴板应包含脚本输出，实际 %q", tester.Clipboard())
	}

	// 3. 同步展开目录列表与失败卡片，保存浅色完整展开态截图。
	tcLS.Expanded = true
	tcFail.Expanded = true
	a.Signals.Notify(kit.DomainChat)
	for range 15 {
		tester.Advance(24 * time.Millisecond)
		tester.Frame()
	}
	saveToolVisualPNG(t, "05_tools_light_all_cards", tester)

	// 4. 测量折叠中间帧（110ms）：验证平滑收起中内容仍在、无瞬间空白断层，310ms 后干净卸载。
	if err := tester.Click("运行脚本验证输出"); err != nil {
		t.Fatalf("点击收起 bash 失败: %v", err)
	}
	tester.Advance(110 * time.Millisecond)
	tester.Frame()
	saveToolVisualPNG(t, "06_tools_light_collapsing_mid", tester)
	if !tester.HasText("运行结果") {
		t.Fatal("折叠 110ms 途中详情应仍在平滑收起，不应提前清空")
	}
	tester.Advance(200 * time.Millisecond)
	tester.Frame()
	if tester.HasText("运行结果") {
		t.Fatal("折叠 310ms 后详情应彻底卸载")
	}

	// 5. 切深色主题重新展开验证深色质感。
	tcBash.Expanded = true
	a.Signals.Notify(kit.DomainChat)
	darkSig.Set(true)
	tester.SetDark(true)
	for range 15 {
		tester.Advance(24 * time.Millisecond)
		tester.Frame()
	}
	saveToolVisualPNG(t, "07_tools_dark_all_cards", tester)
	assertCleanReactive(t, tester)
	_ = fmt.Sprintf("verified %d calls", len(members))
}

func TestLongToolGroupMaxHeightEdgeFadeScrollAndNoBlankReopen(t *testing.T) {
	a := &state.App{}
	a.Prefs.ReduceMotion = "off"
	a.Composer.Panes.Primary = state.NewChatPane("primary", state.ModeFull)
	a.Composer.Panes.Primary.SessionID = "s-long-grp"

	members := make([]state.ToolGroupMember, 0, 24)
	for i := 1; i <= 24; i++ {
		if i%3 == 0 {
			in, _ := json.Marshal(map[string]any{
				"command":     fmt.Sprintf("echo step-%02d && pwd", i),
				"description": fmt.Sprintf("检查配置步骤 %02d", i),
			})
			members = append(members, state.ToolGroupMember{
				Call: &state.ToolCallEntry{
					Id: fmt.Sprintf("tc-long-%02d", i), Name: "bash", Input: in,
					Result: fmt.Sprintf("step-%02d\n/Users/demo/project", i), Done: true, IsError: i == 9,
				},
			})
		} else {
			in, _ := json.Marshal(map[string]any{"path": fmt.Sprintf("internal/pkg/module_%02d.go", i)})
			members = append(members, state.ToolGroupMember{
				Call: &state.ToolCallEntry{
					Id: fmt.Sprintf("tc-long-%02d", i), Name: "read", Input: in,
					Result: "1: package pkg\n2: func Init() {}\n", Done: true,
				},
			})
		}
	}

	sv := &state.SessionView{Id: "s-long-grp"}
	sv.SetGroupOpen("grp-long", true)
	darkSig := ui.NewSignal(false)
	v := newView(a, nil)

	tester := ui.NewTester(func() {
		ui.DynamicOn(darkSig.Get, func(isDark bool) {
			p := theme.Compute(isDark, s.Hex("#339cff"), 0.5)
			theme.ApplyContextWithFont(p, "")
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(28), s.Gap(10), s.Background(p.Shell)).Children(func() {
				v.buildToolGroupFor(sv, a.Composer.Panes.Primary, "grp-long", members, false)
				ui.Text("BELOW_REPLY_SENTINEL: 助手正文应清晰可见且不被 24 条工具顶出视口。").Style(s.FontSize(14), s.TextColor(p.Ink))
			})
		})
	}, 900, 1080)

	for range 12 {
		tester.Advance(24 * time.Millisecond)
		tester.Frame()
	}

	// 1. 验证 24 条工具展开后无内部滚动条，默认紧凑展示前 8 条并附「展开全部（共 24 项）」，下方正文紧随可见。
	sentinelTop, ok := tester.Find("BELOW_REPLY_SENTINEL: 助手正文应清晰可见且不被 24 条工具顶出视口。")
	if !ok {
		t.Fatalf("找不到下方正文参照节点，texts=%q", tester.Texts())
	}
	if sentinelTop.Y > 420 {
		t.Fatalf("24 条工具默认应仅展示前 8 条预览，不应把下方正文推至 y=%.1f", sentinelTop.Y)
	}
	if !tester.HasText("展开全部（共 24 项）") {
		t.Fatalf("超过 8 条的工具组默认应提供「展开全部（共 24 项）」切换行，texts=%q", tester.Texts())
	}
	if tester.HasText("module_23.go") {
		t.Fatal("默认收起态不应提前渲染第 23 条工具行")
	}
	saveToolVisualPNG(t, "08_long_group_light_collapsed_preview", tester)

	// 2. 点击「展开全部（共 24 项）」：原地展开所有工具项（无内部滚动条），再点「收起」恢复默认预览。
	if err := tester.Click("展开全部（共 24 项）"); err != nil {
		t.Fatalf("点击展开全部工具失败: %v", err)
	}
	for range 6 {
		tester.Advance(24 * time.Millisecond)
		tester.Frame()
	}
	if !tester.HasText("module_23.go") || !tester.HasText("收起") {
		t.Fatalf("点击展开全部后应展示末尾工具项并切换为「收起」，texts=%q", tester.Texts())
	}
	saveToolVisualPNG(t, "09_long_group_light_expanded_all", tester)
	if err := tester.Click("收起"); err != nil {
		t.Fatalf("点击收起工具列表失败: %v", err)
	}
	for range 6 {
		tester.Advance(24 * time.Millisecond)
		tester.Frame()
	}
	if tester.HasText("module_23.go") {
		t.Fatal("点击收起后应重新隐藏第 9~24 条工具")
	}

	// 3. 收起再重新展开：核验 80ms 中间帧（原 Bug 黑屏空洞期）首屏即有充足非背景文字像素，绝无空白空洞。
	sv.SetGroupOpen("grp-long", false)
	a.Signals.Notify(kit.DomainChat)
	for range 14 {
		tester.Advance(24 * time.Millisecond)
		tester.Frame()
	}
	sv.SetGroupOpen("grp-long", true)
	a.Signals.Notify(kit.DomainChat)
	tester.Frame()
	tester.Advance(80 * time.Millisecond)
	tester.Frame()
	reopenImg := tester.Image()
	pLight := theme.Compute(false, s.Hex("#339cff"), 0.5)
	nonBg := 0
	for y := 70; y < 230; y++ {
		for x := 32; x < 340; x++ {
			px := reopenImg.RGBAAt(x, y)
			if absInt(int(px.R)-int(pLight.Shell.R)) > 12 || absInt(int(px.G)-int(pLight.Shell.G)) > 12 || absInt(int(px.B)-int(pLight.Shell.B)) > 12 {
				nonBg++
			}
		}
	}
	if nonBg < 600 {
		t.Fatalf("重新展开 80ms 途中首屏列表不应出现大面积空白空洞，实际非背景像素仅 %d", nonBg)
	}
	for range 12 {
		tester.Advance(24 * time.Millisecond)
		tester.Frame()
	}

	// 4. 在深色模式下展开一条详情，验证无滚动条原地自然伸展推动下方正文。
	darkSig.Set(true)
	tester.SetDark(true)
	for range 12 {
		tester.Advance(16 * time.Millisecond)
		tester.Frame()
	}
	members[2].Call.Expanded = true
	a.Signals.Notify(kit.DomainChat)
	for range 16 {
		tester.Advance(24 * time.Millisecond)
		tester.Frame()
	}
	sentinelWithDetail, _ := tester.Find("BELOW_REPLY_SENTINEL: 助手正文应清晰可见且不被 24 条工具顶出视口。")
	if sentinelWithDetail.Y <= sentinelTop.Y+40 {
		t.Fatalf("展开单条详情时应原地自然展开推动下方正文：collapsedY=%.1f expandedDetailY=%.1f", sentinelTop.Y, sentinelWithDetail.Y)
	}
	saveToolVisualPNG(t, "11_long_group_dark_detail_expanded", tester)
	assertCleanReactive(t, tester)
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// TestToolGroupSummaryPillVerticalAlignment2x 在 2x Retina 无头真渲染下核验工具调用摘要胶囊的垂直对齐：
// 1. 胶囊总高规整为 26pt（无亚像素尾巴）；
// 2. 左侧语义图标、中间中英文主文案、句尾 +2/−2 符号与数字、右侧 4 枚品牌徽章与最右侧箭头均居中于胶囊中线；
// 3. 悬停、点击展开与收起交互态正常且无 Untracked / StaticEffects。
func TestToolGroupSummaryPillVerticalAlignment2x(t *testing.T) {
	a := &state.App{}
	a.Prefs.ReduceMotion = "on"
	a.Composer.Panes.Primary = state.NewChatPane("primary", state.ModeFull)
	a.Composer.Panes.Primary.SessionID = "s-align-2x"

	skillIn, _ := json.Marshal(map[string]any{"name": "check"})
	gitIn, _ := json.Marshal(map[string]any{"command": "git status"})
	pyIn, _ := json.Marshal(map[string]any{"command": "python3 -c 'print(1)'"})
	readIn1, _ := json.Marshal(map[string]any{"path": "README.md"})
	readIn2, _ := json.Marshal(map[string]any{"path": "Makefile"})
	grepIn, _ := json.Marshal(map[string]any{"pattern": "plume"})
	editIn, _ := json.Marshal(map[string]any{"path": "README.md"})

	members := []state.ToolGroupMember{
		{Call: &state.ToolCallEntry{Id: "c1", Name: "skill", Input: skillIn, Result: "ok", Done: true}},
		{Call: &state.ToolCallEntry{Id: "c2", Name: "bash", Input: gitIn, Result: "clean", Done: true}},
		{Call: &state.ToolCallEntry{Id: "c3", Name: "bash", Input: pyIn, Result: "1", Done: true}},
		{Call: &state.ToolCallEntry{Id: "c4", Name: "read", Input: readIn1, Result: "readme", Done: true}},
		{Call: &state.ToolCallEntry{Id: "c5", Name: "read", Input: readIn2, Result: "make", Done: true}},
		{Call: &state.ToolCallEntry{Id: "c6", Name: "grep", Input: grepIn, Result: "hit", Done: true}},
		{Call: &state.ToolCallEntry{Id: "c7", Name: "edit", Input: editIn, Result: "ok", Done: true, DiffAdded: 2, DiffRemoved: 2}},
	}
	sv := &state.SessionView{Id: "s-align-2x"}
	v := newView(a, nil)

	tester := ui.NewTester(func() {
		p := theme.Compute(false, s.Hex("#339cff"), 0.5)
		theme.ApplyContextWithFont(p, "")
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20), s.Background(p.Shell)).Children(func() {
			v.buildToolGroupFor(sv, a.Composer.Panes.Primary, "grp-align", members, false)
		})
	}, 760, 260)
	tester.SetScale(2)
	for range 6 {
		tester.Advance(24 * time.Millisecond)
		tester.Frame()
	}

	pillRect, ok := tester.Find("另外 1 个调用，运行 2 个命令，查看 2 个文件，搜索 1 次，修改 1 个文件")
	if !ok {
		t.Fatalf("未找到工具组摘要胶囊，texts=%q", tester.Texts())
	}
	if math.Abs(float64(pillRect.H-26)) > 0.05 {
		t.Fatalf("摘要胶囊高度应规整为 26pt（零亚像素尾巴），实际 rect=%+v", pillRect)
	}

	img := tester.Image()
	pxY0 := int(math.Round(float64(pillRect.Y * 2)))
	pxY1 := int(math.Round(float64((pillRect.Y+pillRect.H)*2))) - 1
	pxX0 := int(math.Round(float64(pillRect.X * 2)))
	pxX1 := int(math.Round(float64((pillRect.X+pillRect.W)*2))) - 1
	pillMid := float64(pxY0+pxY1) / 2.0
	pillBg := img.RGBAAt(pxX0+8, pxY0+4)

	measureRegionMid := func(x0, x1 int, thresh int) (minY, maxY int, mid float64, ok bool) {
		minY, maxY = 99999, -1
		for y := pxY0 + 3; y <= pxY1-3; y++ {
			for x := max(pxX0+2, x0); x <= min(pxX1-2, x1); x++ {
				px := img.RGBAAt(x, y)
				if maxColorDiff(px, pillBg) > thresh {
					if y < minY {
						minY = y
					}
					if y > maxY {
						maxY = y
					}
				}
			}
		}
		if maxY < minY {
			return 0, 0, 0, false
		}
		return minY, maxY, float64(minY+maxY) / 2.0, true
	}

	// 1. 左侧图标（距胶囊左缘约 9..24pt => 18..48px）、中间主文案、右侧徽章簇与最右侧箭头。
	_, _, leadMid, okLead := measureRegionMid(pxX0+16, pxX0+48, 22)
	_, _, textMid, okText := measureRegionMid(pxX0+56, pxX0+260, 22)
	_, _, chevMid, okChev := measureRegionMid(pxX1-46, pxX1-14, 22)
	if !okLead || !okText || !okChev {
		t.Fatalf("未能采到胶囊内元素像素：lead=%v text=%v chev=%v", okLead, okText, okChev)
	}
	for name, mid := range map[string]float64{"左侧图标": leadMid, "中间主文案": textMid, "右侧箭头": chevMid} {
		if math.Abs(mid-pillMid) > 1.5 {
			t.Fatalf("%s 2x 垂直中线=%.2f 偏离胶囊中线=%.2f 超过 1.5px", name, mid, pillMid)
		}
	}
	if math.Abs(textMid-leadMid) > 1.5 {
		t.Fatalf("中间主文案(%.2f) 与左侧图标(%.2f) 2x 中线落差超过 1.5px", textMid, leadMid)
	}

	// 2. 检测绿色 +2、红色 −2（分别核验符号与数字各自中线）及右侧彩色徽章像素垂直居中。
	type xSpan struct{ minX, maxX, minY, maxY int }
	greenCols := map[int][2]int{}
	redCols := map[int][2]int{}
	badgeMin, badgeMax := 99999, -1
	for y := pxY0 + 3; y <= pxY1-3; y++ {
		for x := pxX0 + 260; x <= pxX1-46; x++ {
			px := img.RGBAAt(x, y)
			// 4 枚 18pt 重叠徽章宽 60pt(120px) + 6pt 间距 + 12pt 箭头 + 10pt 右内边距 = 88pt(176px)。
			if x >= pxX1-178 {
				if maxColorDiff(px, pillBg) > 22 {
					badgeMin, badgeMax = min(badgeMin, y), max(badgeMax, y)
				}
				continue
			}
			if int(px.G)-int(px.R) > 35 && int(px.G)-int(px.B) > 15 {
				if cur, exists := greenCols[x]; exists {
					greenCols[x] = [2]int{min(cur[0], y), max(cur[1], y)}
				} else {
					greenCols[x] = [2]int{y, y}
				}
			}
			if int(px.R)-int(px.G) > 45 && int(px.R)-int(px.B) > 35 {
				if cur, exists := redCols[x]; exists {
					redCols[x] = [2]int{min(cur[0], y), max(cur[1], y)}
				} else {
					redCols[x] = [2]int{y, y}
				}
			}
		}
	}
	splitSignAndDigit := func(cols map[int][2]int) (sign, digit xSpan, ok bool) {
		var xs []int
		for x := range cols {
			xs = append(xs, x)
		}
		if len(xs) < 4 {
			return xSpan{}, xSpan{}, false
		}
		for i := 0; i < len(xs); i++ {
			for j := i + 1; j < len(xs); j++ {
				if xs[j] < xs[i] {
					xs[i], xs[j] = xs[j], xs[i]
				}
			}
		}
		split := -1
		for i := 1; i < len(xs); i++ {
			if xs[i]-xs[i-1] > 1 {
				split = i
				break
			}
		}
		if split <= 0 || split >= len(xs) {
			return xSpan{}, xSpan{}, false
		}
		build := func(sub []int) xSpan {
			sp := xSpan{minX: sub[0], maxX: sub[len(sub)-1], minY: 99999, maxY: -1}
			for _, x := range sub {
				yr := cols[x]
				sp.minY, sp.maxY = min(sp.minY, yr[0]), max(sp.maxY, yr[1])
			}
			return sp
		}
		return build(xs[:split]), build(xs[split:]), true
	}
	plusSign, plusDigit, okGreen := splitSignAndDigit(greenCols)
	minusSign, minusDigit, okRed := splitSignAndDigit(redCols)
	if badgeMax < badgeMin || !okGreen || !okRed {
		t.Fatalf("未检测到 +2/−2 或品牌徽章像素：okGreen=%v okRed=%v badge=[%d,%d]", okGreen, okRed, badgeMin, badgeMax)
	}
	badgeMid := float64(badgeMin+badgeMax) / 2.0
	if math.Abs(badgeMid-pillMid) > 1.0 {
		t.Fatalf("右侧彩色徽章簇 2x 垂直中线=%.2f 偏离胶囊中线=%.2f 超过 1.0px", badgeMid, pillMid)
	}
	plusSignMid, plusDigitMid := float64(plusSign.minY+plusSign.maxY)/2.0, float64(plusDigit.minY+plusDigit.maxY)/2.0
	minusSignMid, minusDigitMid := float64(minusSign.minY+minusSign.maxY)/2.0, float64(minusDigit.minY+minusDigit.maxY)/2.0
	if math.Abs(plusSignMid-plusDigitMid) > 1.5 {
		t.Fatalf("+ 号中线(%.2f) 与数字 2 中线(%.2f) 2x 偏差超过 1.5px", plusSignMid, plusDigitMid)
	}
	if math.Abs(minusSignMid-minusDigitMid) > 1.5 {
		t.Fatalf("− 号中线(%.2f) 与数字 2 中线(%.2f) 2x 偏差超过 1.5px", minusSignMid, minusDigitMid)
	}

	// 3. 核验悬停、点击展开与收起交互态正常且无响应式泄露。
	tester.MoveTo(ui.Point{X: pillRect.X + pillRect.W/2, Y: pillRect.Y + pillRect.H/2})
	tester.Frame()
	tester.ClickAt(ui.Point{X: pillRect.X + pillRect.W/2, Y: pillRect.Y + pillRect.H/2})
	for range 6 {
		tester.Advance(24 * time.Millisecond)
		tester.Frame()
	}
	if !sv.IsGroupOpen("grp-align") {
		t.Fatal("点击摘要胶囊应展开工具列表")
	}
	tester.ClickAt(ui.Point{X: pillRect.X + pillRect.W/2, Y: pillRect.Y + pillRect.H/2})
	for range 6 {
		tester.Advance(24 * time.Millisecond)
		tester.Frame()
	}
	if sv.IsGroupOpen("grp-align") {
		t.Fatal("再次点击摘要胶囊应收起工具列表")
	}
	_ = image.Rectangle{}
	saveToolVisualPNG(t, "12_summary_pill_vertical_align_2x", tester)
	assertCleanReactive(t, tester)
}

func maxColorDiff(a, b color.RGBA) int {
	dr := absInt(int(a.R) - int(b.R))
	dg := absInt(int(a.G) - int(b.G))
	db := absInt(int(a.B) - int(b.B))
	return max(dr, max(dg, db))
}
