package shell

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	chatmodelmenu "plume/internal/app/chat/modelmenu"
	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/providers/magpie"
)

// TestNoProductionMaskLinearGradient 防止生产 UI 引入会触发 MyGo CPU 软件 raster.(*clipMasker)
// 逐像素光栅化与 Metal r.waitLast() 管线停顿的 Element.Mask / ui.Mask / MaskLinearGradient。
func TestNoProductionMaskLinearGradient(t *testing.T) {
	fset := token.NewFileSet()
	checkFile := func(path string) {
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败：%v", path, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CallExpr:
				sel, ok := node.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if sel.Sel.Name == "MaskLinearGradient" || sel.Sel.Name == "Mask" {
					pos := fset.Position(sel.Sel.Pos())
					t.Errorf("%s:%d 包含生产期 .%s( 调用，会触发 MyGo CPU ClipMask 与 Metal waitLast() 停顿，请改用纯 GPU FillGradient 叠层或硬件 ClipInset", path, pos.Line, sel.Sel.Name)
				}
			case *ast.CompositeLit:
				sel, ok := node.Type.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Mask" {
					return true
				}
				if ident, ok := sel.X.(*ast.Ident); ok && ident.Name == "ui" {
					pos := fset.Position(node.Pos())
					t.Errorf("%s:%d 包含生产期 ui.Mask{ 字面量，会触发 MyGo CPU ClipMask 与 Metal waitLast() 停顿，请改用纯 GPU 渐变叠加条或硬件裁剪", path, pos.Line)
				}
			}
			return true
		})
	}

	repoRoot := filepath.Join("..", "..", "..")
	rootFiles, err := filepath.Glob(filepath.Join(repoRoot, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range rootFiles {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		checkFile(f)
	}
	if err := filepath.WalkDir(filepath.Join(repoRoot, "internal"), func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		checkFile(path)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestModelMenuCacheInvalidationAndBrandPrecompute 验证模型目录缓存命中复用、品牌预计算，以及 rebuildModels / 直接替换切片后的自动失效。
func TestModelMenuCacheInvalidationAndBrandPrecompute(t *testing.T) {
	a := newApp(t.TempDir(), nil, state.DefaultPreferences(), nil)
	t.Cleanup(a.close)
	a.Providers = []llm.ProviderConfig{
		{
			ID:      "p1",
			Name:    "Alpha",
			Enabled: true,
			Models: []llm.ProviderModel{
				{ModelID: "claude-sonnet-4-5", Name: "Shared Model", ContextWindow: 200000},
				{ModelID: "gpt-5", Name: "GPT-5", ContextWindow: 128000},
			},
		},
		{
			ID:      "p2",
			Name:    "Beta",
			Enabled: true,
			Models: []llm.ProviderModel{
				{ModelID: "deepseek-r1", Name: "Shared Model", ContextWindow: 128000},
			},
		},
	}
	setproviders.RebuildModels(&a.App, &a.settings.providers)

	c1 := chatmodelmenu.EnsureModelMenuCache(&a.App)
	if len(c1.Groups) != 2 {
		t.Fatalf("groups 数量=%d，期望 2", len(c1.Groups))
	}
	if !c1.Clashes["shared model"] {
		t.Fatalf("跨供应商同名模型应记入 clashes，实际=%v", c1.Clashes)
	}
	if c1.Search[0].Brand != kit.BrandClaude || c1.Search[1].Brand != kit.BrandOpenAI || c1.Search[2].Brand != kit.BrandDeepSeek {
		t.Fatalf("品牌预计算异常：got=[%s %s %s]", c1.Search[0].Brand, c1.Search[1].Brand, c1.Search[2].Brand)
	}
	if len(c1.ByHouse[kit.BrandClaude]) != 1 || len(c1.ByHouse[kit.BrandOpenAI]) != 1 || len(c1.ByHouse[kit.BrandDeepSeek]) != 1 {
		t.Fatalf("按厂商分组缓存异常：%+v", c1.ByHouse)
	}

	// 同版本二次调用应直接复用缓存切片，不重新分配。
	groupsPtr := &c1.Groups[0]
	c2 := chatmodelmenu.EnsureModelMenuCache(&a.App)
	if &c2.Groups[0] != groupsPtr {
		t.Fatal("未修改模型目录时 ensureModelMenuCache 应复用已有缓存")
	}

	// 通过 rebuildModels 增加模型后缓存应自动重建。
	a.Gateway = magpie.Gateway{
		Connected: true,
		Models:    []magpie.Model{{ID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro", Context: 1000000}},
	}
	setproviders.RebuildModels(&a.App, &a.settings.providers)
	c3 := chatmodelmenu.EnsureModelMenuCache(&a.App)
	if len(c3.Groups) != 3 || len(c3.ByHouse[kit.BrandGemini]) != 1 {
		t.Fatalf("rebuildModels 后缓存未刷新：groups=%d gemini=%d", len(c3.Groups), len(c3.ByHouse[kit.BrandGemini]))
	}

	// 单测直接替换 a.models 切片（不经过 rebuildModels）也应自动失效重建。
	a.Models = []state.ComposerModel{
		{Id: "x/qwen-max", ProviderID: "x", ModelID: "qwen-max", Name: "Qwen Max", Provider: "X", Window: "128k"},
	}
	c4 := chatmodelmenu.EnsureModelMenuCache(&a.App)
	if len(c4.Groups) != 1 || c4.Search[0].Brand != kit.BrandQwen || c4.Clashes["shared model"] {
		t.Fatalf("直接替换 a.models 后缓存未刷新：groups=%d brand=%s clashes=%v", len(c4.Groups), c4.Search[0].Brand, c4.Clashes)
	}
}

// TestModelMenuVirtualizationAndKeyboardNavigation 验证大列表虚拟化只挂载视口附近行，且键盘环绕、搜索过滤、折叠与厂商筛选仍完整可用。
func TestModelMenuVirtualizationAndKeyboardNavigation(t *testing.T) {
	h := newHarness(t)
	gwModels := make([]magpie.Model, 0, 120)
	prefixes := []string{"claude-opus", "gpt-5", "gemini-2.5", "deepseek-v4"}
	for i := range 120 {
		id := fmt.Sprintf("%s-%03d", prefixes[i%len(prefixes)], i)
		gwModels = append(gwModels, magpie.Model{
			ID:      id,
			Name:    fmt.Sprintf("Model %03d · Long Name Suffix For Clipping", i),
			Context: 200000,
		})
	}
	setproviders.SetGateway(&h.app.App, &h.app.settings.providers, magpie.Gateway{
		Connected:    true,
		DefaultModel: gwModels[0].ID,
		Models:       gwModels,
	})
	h.settle()

	// 点击输入框模型触发器打开弹窗。
	if err := h.tester.Click(gwModels[0].Name); err != nil {
		t.Fatalf("点击模型按钮失败：%v", err)
	}
	h.settle()
	mm := &h.app.ActivePaneScope().ModelMenu
	if !mm.Open {
		t.Fatal("模型菜单应已打开")
	}

	// 虚拟化生效：120 个模型只应挂载视口 + overscan 内的少量行，且末尾行不应挂载。
	mountedRows := 0
	for _, s := range h.tester.Texts() {
		if strings.HasPrefix(s, "Model ") && strings.Contains(s, "Long Name Suffix") {
			mountedRows++
		}
	}
	// 注意触发器本身也显示 Model 000，因此菜单内挂载行应远小于 120。
	if mountedRows < 8 || mountedRows > 32 {
		t.Fatalf("虚拟化挂载行数异常：mountedRows=%d（总计 120 个模型，预期仅挂载视口附近行）", mountedRows)
	}
	if h.tester.HasText("Model 119") {
		t.Fatal("滚动在顶部时末尾离屏模型 Model 119 不应提前挂载")
	}

	// 在第 0 项按 ↑ 环绕到第 119 项：虚拟列表应自动把 Model 119 滚入视口并挂载出来。
	h.tester.Key(0, ui.KeyUp)
	h.settle()
	if mm.Active != 119 {
		t.Fatalf("按 ↑ 环绕后 active=%d，期望 119", mm.Active)
	}
	if kit.ScrollY(mm.Scroll) <= 1000 {
		t.Fatalf("环绕到末尾后滚动位置应同步跳到底部，实际 scrollY=%.1f", kit.ScrollY(mm.Scroll))
	}
	if !h.tester.HasText("Model 119") {
		t.Fatal("按 ↑ 滚到底部后 Model 119 应已挂载并可见")
	}

	// 回车选中 Model 119 并关闭菜单。
	h.tester.Key(0, ui.KeyEnter)
	h.settle()
	if mm.Open {
		t.Fatal("按回车选中模型后应关闭菜单")
	}
	if h.app.ModelIdx != 119 {
		t.Fatalf("回车后 modelIdx=%d，期望 119", h.app.ModelIdx)
	}

	// 再次打开菜单，验证搜索过滤与 Escape 先清查询再关闭。
	if err := h.tester.Click(gwModels[119].Name); err != nil {
		t.Fatalf("再次点击模型按钮失败：%v", err)
	}
	h.settle()
	mm.Query = "model 087"
	h.notifyAll()
	h.settle()
	if !h.tester.HasText("Model 087") || h.tester.HasText("Model 000") {
		t.Fatalf("搜索 model 087 后结果异常：has087=%v has000=%v", h.tester.HasText("Model 087"), h.tester.HasText("Model 000"))
	}
	h.tester.Key(0, ui.KeyEscape)
	h.settle()
	if !mm.Open || mm.Query != "" {
		t.Fatalf("有查询时首次 Esc 应仅清空查询不关窗：open=%v query=%q", mm.Open, mm.Query)
	}

	// 切换左侧厂商轨筛选（只看 DeepSeek），Model 003 应可见、Model 000（Claude）应过滤掉。
	mm.Pick = state.ModelRailPick(kit.BrandDeepSeek)
	h.notifyAll()
	h.settle()
	if !h.tester.HasText("Model 003") {
		t.Fatal("筛选 DeepSeek 后 Model 003 应可见")
	}
	if h.tester.HasText("Model 001") {
		t.Fatal("筛选 DeepSeek 后 OpenAI 的 Model 001 不应出现在列表")
	}
}

// TestPlumeScrollTextGPUFadeAndMarquee 验证纯 GPU 字形着色器在截断渐隐、悬停跑马灯与右侧清空让位下的像素与语义表现。
func TestPlumeScrollTextGPUFadeAndMarquee(t *testing.T) {
	bg := s.Hex("#ffffff")
	ink := s.Hex("#111111")
	longText := "DeepSeek V4.1 Flash 1017 · OpenCode Go Ultra Long Model Title"
	active := ui.NewSignal(false)
	reveal := ui.NewSignal(false)
	hoverClear := float32(48)

	tt := ui.NewTester(func() {
		ui.Row().Style(s.Width(140), s.Height(28), s.Background(bg), s.Align(s.Center)).Children(func() {
			anim.PlumeScrollTextWithClear("st-demo", longText, 14, 400, ink, active, reveal, hoverClear, false)
		})
	}, 140, 28)
	// 第 1 帧测量并布局得到 boxW，第 2 帧进入 GPU 着色器路径。
	tt.Frame()
	tt.Frame()

	if !tt.HasText(longText) {
		t.Fatalf("着色器绘制路径应保留文本语义标签供查找，实际 Texts=%q", tt.Texts())
	}
	if _, ok := tt.Find(longText); !ok {
		t.Fatal("tt.Find 应能定位到 plumeScrollTextWithClear 元素")
	}

	snapshot := func(rect image.Rectangle) []byte {
		img := tt.Image()
		out := make([]byte, 0, rect.Dx()*rect.Dy()*4)
		for y := rect.Min.Y; y < rect.Max.Y; y++ {
			for x := rect.Min.X; x < rect.Max.X; x++ {
				off := img.PixOffset(x, y)
				out = append(out, img.Pix[off:off+4]...)
			}
		}
		return out
	}

	// 激活悬停跑马灯：300ms 延迟内保持原位，超过 300ms 后文字向左滚动（像素变化）。
	active.Set(true)
	tt.Frame()
	before := snapshot(image.Rect(0, 0, 140, 28))
	tt.Advance(150 * time.Millisecond)
	duringDelay := snapshot(image.Rect(0, 0, 140, 28))
	if !bytes.Equal(before, duringDelay) {
		t.Fatal("悬停 300ms 延迟期内跑马灯不应提前开始移动")
	}
	tt.Advance(600 * time.Millisecond)
	moving := snapshot(image.Rect(0, 0, 140, 28))
	if bytes.Equal(before, moving) {
		t.Fatal("悬停超过 300ms 后跑马灯应发生位移重绘")
	}

	// 右侧 hoverClear 让位区应彻底清空为背景色，不透出残字。
	active.Set(false)
	reveal.Set(true)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	img := tt.Image()
	for y := 0; y < 28; y++ {
		for x := 96; x < 140; x++ {
			c := img.RGBAAt(x, y)
			if c.R != bg.R || c.G != bg.G || c.B != bg.B {
				t.Fatalf("hoverClear 清空区 (%d,%d) 透出残字像素 %v，期望背景 %v", x, y, c, bg)
			}
		}
	}
}

// TestFoldedUserBubbleGPUFadeAndExpand 验证长用户气泡折叠时采用纯 GPU 底部渐隐条并可正常展开收起。
func TestFoldedUserBubbleGPUFadeAndExpand(t *testing.T) {
	lines := make([]string, 20)
	for i := range lines {
		lines[i] = fmt.Sprintf("第 %02d 行用户长消息测试内容用于触发自动折叠渐隐", i+1)
	}
	longBody := strings.Join(lines, "\n")

	for _, dark := range []bool{false, true} {
		t.Run(fmt.Sprintf("dark=%v", dark), func(t *testing.T) {
			h := newHarness(t)
			h.tester.SetDark(dark)
			if dark {
				h.app.Prefs.Theme = "dark"
			} else {
				h.app.Prefs.Theme = "light"
			}
			h.app.Signals.Notify(kit.DomainTheme)
			now := time.Now().UnixMilli()
			s := seedTestSession(t, h, "折叠气泡验证", []llm.Message{
				{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: longBody}}, Timestamp: now - 1000},
			})
			h.app.sessions.OpenSession(s.ID)
			h.applyUntil("会话消息加载完成", func() bool {
				v := h.app.Views[s.ID]
				return v != nil && !v.Loading && len(v.Messages) == 1
			})
			h.settle()

			if !h.tester.HasText("展开全文") {
				t.Fatalf("超过 14 行的用户气泡应默认折叠并显示「展开全文」，画面文本=%q", h.tester.Texts())
			}
			if err := h.tester.Click("展开全文"); err != nil {
				t.Fatalf("点击「展开全文」失败：%v", err)
			}
			h.settle()
			if !h.tester.HasText("收起") {
				t.Fatalf("展开后应切换为「收起」，画面文本=%q", h.tester.Texts())
			}
		})
	}
}
