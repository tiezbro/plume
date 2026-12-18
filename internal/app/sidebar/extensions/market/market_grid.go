// Package market 实现 Plume「插件市场」页的 Electron 1:1 视觉骨架：
// 响应式 1/2/3 列等宽卡片网格、6 色首字母圆角标记、清爽无边框分组头、
// 大标题字页头、单行货架筛选条、市场目录卡片以及详情页 README 视图。
//
// market_grid.go 提供响应式列数计算、等宽网格排版、6 色首字母标记、卡片表面样式与分组头组件。
package market

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	"plume/internal/app/state/kit"
	"plume/internal/infra/assets"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const maxOfficialPluginNameCache = 512

var (
	officialPluginBitmapCache   sync.Map // map[string]*ui.Bitmap（按 slug 缓存 23 枚官方解码位图）
	officialPluginNameCache     sync.Map // map[string]*ui.Bitmap（按条目名 O(1) 缓存，设上限防无界增长）
	officialPluginNameCacheSize atomic.Int32
)

// GridColsForWidth 按 Electron @container 断点（42rem=672px / 64rem=1024px）决定卡片网格列数。
func GridColsForWidth(width float32) int {
	if width <= 0 || width >= 980 {
		return 3
	}
	if width >= 640 {
		return 2
	}
	return 1
}

// BuildCardGrid 将 count 张卡片按 cols 列均匀排成等宽等高网格，末行自动补齐隐形占位格避免卡片被拉伸。
func BuildCardGrid(key string, cols, count int, render func(idx int)) {
	if count <= 0 || render == nil {
		return
	}
	if cols < 1 {
		cols = 1
	}
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
		for start := 0; start < count; start += cols {
			buildCardGridRow(key, cols, count, start/cols, render)
		}
	})
}

type idGridRow struct {
	key  string
	cols int
	ids  string
}

// BuildIDGrid 以 1.0 ui.MemoFunc + ui.For 渲染按 ID 稳定的响应式多列等宽网格（末行自动补齐占位），
// 仅在列数或条目 ID 序列变化时增量更新，不因无关状态变更重建已有卡片。
func BuildIDGrid(key string, colsFn func() int, idsFn func() []string, render func(id string)) {
	if idsFn == nil || render == nil {
		return
	}
	rowsMemo := ui.NewMemoFunc(func() []idGridRow {
		cols := 1
		if colsFn != nil {
			cols = max(1, colsFn())
		}
		ids := idsFn()
		var out []idGridRow
		for i := 0; i < len(ids); i += cols {
			end := min(len(ids), i+cols)
			joined := strings.Join(ids[i:end], "\x00")
			out = append(out, idGridRow{key: fmt.Sprintf("%s:%d:%s", key, cols, joined), cols: cols, ids: joined})
		}
		return out
	}, slices.Equal)
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
		ui.For(rowsMemo, func(row idGridRow) string { return row.key }, func(row idGridRow) {
			parts := strings.Split(row.ids, "\x00")
			ui.Row().Key(key+"-r-"+row.key).Style(s.Width(s.Fill), s.Gap(theme.Space12), s.Align(s.Stretch)).Children(func() {
				for col := 0; col < row.cols; col++ {
					if col < len(parts) {
						id := parts[col]
						ui.Box().Key(key+"-c-"+id).Style(s.Grow(1), s.MinWidth(0)).Children(func() { render(id) })
					} else {
						ui.Box().Key(fmt.Sprintf("%s-p-%s-%d", key, row.key, col)).Style(s.Grow(1), s.MinWidth(0))
					}
				}
			})
		})
	})
}

// FirstMarkLetter 提取名称首个字母或数字并转为大写，无匹配时返回 "?"。
func FirstMarkLetter(name string) string {
	for _, r := range strings.TrimSpace(name) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return strings.ToUpper(string(r))
		}
	}
	return "?"
}

// SemanticGlyphFor 按扩展/技能/连接器名称智能匹配精致语义矢量图标，彻底替代单字符字母方块。
func SemanticGlyphFor(name string) *ui.SVG {
	lower := strings.ToLower(strings.TrimSpace(name))
	rules := []struct {
		keys []string
		icon *ui.SVG
	}{
		{[]string{"browser", "chrome", "http", "fetch", "crawl", "url", "web", "浏览", "网络"}, icons.Globe},
		{[]string{"computer", "desktop", "screen", "capture", "gui", "window", "preview", "截屏", "预览", "桌面"}, icons.Monitor},
		{[]string{"orchestr", "swarm", "workflow", "pipeline", "team", "multi", "agent", "编排", "工作流", "互通"}, icons.Layers},
		{[]string{"health", "metric", "pulse", "diagnostic", "perf", "bench", "usage", "统计", "诊断", "健康"}, icons.Activity},
		{[]string{"hunt", "bug", "debug", "trace", "crash", "fix", "排障", "调试"}, icons.Bug},
		{[]string{"check", "audit", "review", "verify", "lint", "guard", "security", "shield", "审阅", "校验", "安全"}, icons.ShieldCheck},
		{[]string{"learn", "study", "research", "wiki", "teach", "book", "course", "学习", "研究", "知识"}, icons.BookOpen},
		{[]string{"read", "pdf", "doc", "markdown", "note", "obsidian", "文档", "阅读"}, icons.FileText},
		{[]string{"write", "prose", "copy", "draft", "polish", "blog", "translate", "edit", "写作", "润色", "文案"}, icons.SquarePen},
		{[]string{"think", "plan", "architect", "brain", "reason", "prompt", "思考", "规划", "架构"}, icons.Brain},
		{[]string{"ui", "skin", "theme", "palette", "design", "style", "figma", "css", "visual", "frontend", "换肤", "外观", "界面"}, icons.Palette},
		{[]string{"terminal", "cli", "shell", "bash", "ssh", "cmd", "console", "exec", "终端"}, icons.SquareTerminal},
		{[]string{"pull-request", "pull_request", "pr-", "-pr", "拉取请求"}, icons.GitPullRequestArrow},
		{[]string{"git", "branch", "commit", "diff", "merge", "worktree"}, icons.GitBranch},
		{[]string{"hook", "webhook", "trigger", "钩子"}, icons.Webhook},
		{[]string{"mcp", "connect", "plug", "bridge", "sync", "连接"}, icons.Plug},
		{[]string{"cron", "schedule", "timer", "alarm", "clock", "定时"}, icons.Clock},
		{[]string{"db", "sql", "data", "memory", "index", "search", "storage", "cache", "记忆", "索引", "数据"}, icons.Database},
		{[]string{"image", "photo", "draw", "gallery", "media", "video", "画廊", "生图", "图像"}, icons.Image},
		{[]string{"test", "tdd", "spec", "science", "arxiv", "paper", "实验", "测试"}, icons.FlaskConical},
		{[]string{"code", "lsp", "sdk", "dev", "refactor", "typescript", "golang", "rust", "python", "代码", "语言"}, icons.Code2},
	}
	for _, r := range rules {
		for _, k := range r.keys {
			if strings.Contains(lower, k) {
				return r.icon
			}
		}
	}
	fallback := [6]*ui.SVG{icons.Sparkles, icons.Blocks, icons.Puzzle, icons.Compass, icons.Zap, icons.Box}
	sum := 0
	for _, r := range lower {
		sum += int(r)
	}
	if sum < 0 {
		sum = -sum
	}
	return fallback[sum%len(fallback)]
}

// OfficialPluginIconKeyFor 按扩展/技能/连接器名称精准语义匹配内嵌的 23 枚 Plume 官方设计师 192×192 原版 PNG 键名。
func OfficialPluginIconKeyFor(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	rules := []struct {
		keys []string
		slug string
	}{
		{[]string{"browser", "chrome", "http", "fetch", "crawl", "url", "浏览"}, "browser"},
		{[]string{"check", "audit", "review", "verify", "lint", "guard", "security", "approval", "审阅", "校验", "安全", "审批"}, "approval"},
		{[]string{"health", "diagnostic", "metric", "pulse", "perf", "bench", "usage", "统计", "诊断", "健康"}, "diagnostics"},
		{[]string{"hunt", "bug", "debug", "trace", "crash", "fix", "tool", "排障", "调试", "工具"}, "tools"},
		{[]string{"learn", "study", "research", "wiki", "teach", "web", "search", "学习", "研究", "知识"}, "web"},
		{[]string{"terminal", "cli", "shell", "bash", "ssh", "cmd", "console", "exec", "终端"}, "terminal"},
		{[]string{"computer", "desktop", "screen", "capture", "gui", "window", "env", "preview", "桌面", "环境", "截屏"}, "environment"},
		{[]string{"orchestr", "swarm", "workflow", "pipeline", "team", "multi", "agent", "subagent", "编排", "工作流", "智能体"}, "subagents"},
		{[]string{"read", "pdf", "doc", "markdown", "note", "obsidian", "file", "文档", "阅读"}, "documents"},
		{[]string{"think", "plan", "architect", "brain", "reason", "strategy", "思考", "规划", "架构"}, "plan"},
		{[]string{"ui", "skin", "theme", "palette", "design", "style", "figma", "css", "visual", "frontend", "skill", "换肤", "外观", "界面"}, "skills"},
		{[]string{"write", "prose", "copy", "draft", "polish", "blog", "translate", "prompt", "edit", "写作", "润色", "文案"}, "prompt"},
		{[]string{"git", "branch", "commit", "diff", "merge", "worktree", "pr-", "pull-request"}, "git"},
		{[]string{"mcp", "connect", "plug", "bridge", "sync", "hook", "webhook", "连接", "钩子"}, "mcp"},
		{[]string{"script", "cron", "schedule", "timer", "auto", "定时", "脚本"}, "scripts"},
		{[]string{"todo", "task", "checklist", "待办", "任务"}, "todo"},
		{[]string{"side", "chat", "btw", "dialogue", "对话", "侧栏"}, "side-chat"},
		{[]string{"spawn", "handoff", "session", "fork", "会话"}, "spawn-session"},
		{[]string{"command", "slash", "命令"}, "commands"},
		{[]string{"compact", "memory", "compress", "记忆", "压缩"}, "compaction"},
		{[]string{"deliver", "release", "deploy", "publish", "ship", "交付", "发布"}, "delivery"},
		{[]string{"ask", "question", "interview", "grill", "问答"}, "ask-user"},
		{[]string{"title", "label", "name", "标题"}, "title"},
	}
	for _, r := range rules {
		for _, k := range r.keys {
			if strings.Contains(lower, k) {
				return r.slug
			}
		}
	}
	all := assets.PluginIconKeys()
	if len(all) == 0 {
		return ""
	}
	sum := 0
	for _, r := range lower {
		sum += int(r)
	}
	if sum < 0 {
		sum = -sum
	}
	return all[sum%len(all)]
}

// OfficialPluginBitmapFor 返回并缓存与名称语义匹配的官方 192×192 高清 PNG 位图（进程级 O(1) 名称与 slug 双缓存，并发安全）。
func OfficialPluginBitmapFor(name string) *ui.Bitmap {
	if cached, ok := officialPluginNameCache.Load(name); ok {
		bmp, _ := cached.(*ui.Bitmap)
		return bmp
	}
	slug := OfficialPluginIconKeyFor(name)
	if slug == "" {
		return nil
	}
	var res *ui.Bitmap
	if cached, ok := officialPluginBitmapCache.Load(slug); ok {
		res, _ = cached.(*ui.Bitmap)
	} else {
		raw, ok := assets.PluginIconPNG(slug)
		if !ok || len(raw) == 0 {
			return nil
		}
		bmp, err := ui.DecodeBitmap(raw)
		if err != nil || bmp == nil {
			return nil
		}
		actual, _ := officialPluginBitmapCache.LoadOrStore(slug, bmp)
		res, _ = actual.(*ui.Bitmap)
	}
	if res != nil && officialPluginNameCacheSize.Load() < maxOfficialPluginNameCache {
		if _, loaded := officialPluginNameCache.LoadOrStore(name, res); !loaded {
			officialPluginNameCacheSize.Add(1)
		}
	}
	return res
}

type entryIconKey struct {
	bmp *ui.Bitmap
	svg *ui.SVG
}

func resolveLiveIconKey(st *stateext.HubState, id, root, iconURL string) entryIconKey {
	if st == nil {
		return entryIconKey{}
	}
	return entryIconKey{
		bmp: st.Market.IconForEntryOrID(id, root, iconURL),
		svg: st.Market.IconSVGForEntryOrID(id, root, iconURL),
	}
}

func resolveBrandSpec(id, name string) (kit.ModelBrand, kit.BrandSpec, bool) {
	brand := kit.BrandOfModel(id, name)
	if brand == kit.BrandOther {
		return kit.BrandOther, kit.BrandSpec{}, false
	}
	spec, ok := kit.BrandMarks[brand]
	if !ok || spec.SVG == nil {
		return kit.BrandOther, kit.BrandSpec{}, false
	}
	return brand, spec, true
}

func buildVectorIconContainer(size, radius float32, withPlate bool, dimmedFn func() bool, dimOpacity float32, render func(iconSide float32)) {
	r := theme.Reader()
	attrs := []s.Attr{
		s.Width(size), s.Height(size),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
	}
	iconSide := size
	if withPlate {
		iconSide = min(size*0.76, max(float32(22), size-14))
		attrs = append(attrs,
			s.Radius(radius),
			s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Background(cur.Card),
					s.BorderColor(cur.LineSoft.Alpha(theme.Lerp(0.45, 0.65, cur.DarkMix))),
				)
			}),
		)
	}
	if dimmedFn != nil {
		attrs = append(attrs, s.When(dimmedFn, s.Opacity(dimOpacity)))
	}
	ui.Box().Style(attrs...).Children(func() {
		render(iconSide)
	})
}

// BuildLiveEntryIcon 订阅 HubSignals.Rev，仅在目标位图或 SVG 指针变化时原地重建图标槽，不重建整张卡片。
func BuildLiveEntryIcon(st *stateext.HubState, sig *HubSignals, id, name, root, iconURL string, size, radius float32, dimmedFn func() bool) {
	if st == nil {
		BuildEntryIconDynamic(id, name, nil, nil, size, radius, dimmedFn)
		return
	}
	if sig == nil {
		sig, _ = AcquireHubSignals(st)
	}
	ui.DynamicOn(func() entryIconKey {
		_ = sig.Rev.Get()
		return resolveLiveIconKey(st, id, root, iconURL)
	}, func(k entryIconKey) {
		BuildEntryIconDynamic(id, name, k.bmp, k.svg, size, radius, dimmedFn)
	})
}

// BuildEntryIcon 按真实位图 → 真实 SVG → 官方品牌矢量 → 23 枚官方 PNG → 语义矢量图标的优先级渲染条目图标。
func BuildEntryIcon(id, name string, bmp *ui.Bitmap, svg *ui.SVG, size, radius float32, dimmed bool) {
	BuildEntryIconDynamic(id, name, bmp, svg, size, radius, func() bool { return dimmed })
}

// BuildEntryIconDynamic 渲染支持响应式淡化态与响应式主题边框的条目图标。
func BuildEntryIconDynamic(id, name string, bmp *ui.Bitmap, svg *ui.SVG, size, radius float32, dimmedFn func() bool) {
	if bmp == nil && svg != nil {
		buildVectorIconContainer(size, radius, size >= 40, dimmedFn, 0.48, func(iconSide float32) {
			ui.Image(svg).Fit(ui.Contain).Style(s.Width(iconSide), s.Height(iconSide), s.NoShrink(true))
		})
		return
	}
	if bmp == nil {
		if brand, _, ok := resolveBrandSpec(id, name); ok {
			buildVectorIconContainer(size, radius, size >= 40, dimmedFn, 0.48, func(iconSide float32) {
				kit.BuildModelBrandIcon(brand, iconSide)
			})
			return
		}
		bmp = OfficialPluginBitmapFor(name)
	}
	r := theme.Reader()
	if bmp != nil {
		attrs := []s.Attr{
			s.Width(size), s.Height(size),
			s.Radius(radius),
			s.BorderWidth(1),
			s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				return cur.LineSoft.Alpha(theme.Lerp(0.45, 0.65, cur.DarkMix))
			})),
			s.Overflow(s.Clip), s.NoShrink(true),
		}
		if dimmedFn != nil {
			attrs = append(attrs, s.When(dimmedFn, s.Opacity(0.48)))
		}
		ui.Box().Style(attrs...).Children(func() {
			ui.Image(bmp).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill))
		})
		return
	}
	dimmed := dimmedFn != nil && ui.Untrack(dimmedFn)
	BuildTintMark(name, size, radius, dimmed)
}

// BuildTintMark 优先复用官方品牌矢量或 192×192 设计师高清 PNG；仅极端解码异常时退回中性单色矢量图标槽。
func BuildTintMark(name string, size, radius float32, dimmed bool) {
	if _, _, ok := resolveBrandSpec("", name); ok {
		BuildEntryIcon("", name, nil, nil, size, radius, dimmed)
		return
	}
	if bmp := OfficialPluginBitmapFor(name); bmp != nil {
		BuildEntryIcon("", name, bmp, nil, size, radius, dimmed)
		return
	}
	r := theme.Reader()
	iconSize := max(float32(14), size*0.46)
	ui.Box().Style(
		s.Width(size), s.Height(size), s.Radius(radius),
		s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Background(cur.CardHover.Alpha(theme.Lerp(0.65, 0.72, cur.DarkMix))),
				s.BorderColor(cur.LineSoft.Alpha(0.85)),
			)
		}),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
	).Children(func() {
		ui.Icon(SemanticGlyphFor(name)).Style(
			s.Width(iconSize), s.Height(iconSize),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				if dimmed {
					return cur.InkFaint.Alpha(0.50)
				}
				return cur.InkMuted
			})),
		)
	})
}

// BuildShelfHeader 绘制 Electron 风格无外框分组头（语义标题 + 淡色数字 + 可选截断路径/说明 + 右侧轻动作）。
func BuildShelfHeader[T ui.StringValue](key string, title T, count int, meta string, monoMeta bool, actions func()) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Row().Key(key).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12), s.Padding(0, 0, theme.Space12, 0)).Children(func() {
		ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			ui.Text(title).Style(s.FontSize(marketFontLabel), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.SingleLine(true), s.NoShrink(true))
			ui.Textf("%d", count).Style(s.FontSize(marketFontDetail), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true))
			if m := strings.TrimSpace(meta); m != "" {
				metaAttrs := []s.Attr{s.FontSize(marketFontDetail), s.TextColor(inkFaint), s.SingleLine(true), s.Grow(1), s.MinWidth(0)}
				if monoMeta {
					metaAttrs = append(metaAttrs, s.Font("monospace"))
				}
				ui.Text(m).Style(metaAttrs...)
			}
		})
		if actions != nil {
			ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(theme.Space4)).Children(actions)
		}
	})
}

// CardSurfaceColors 计算统一市场/技能/连接器卡片的常态与悬停底色和描边色（对齐 Electron .skl-card / .mcp-card）。
func CardSurfaceColors(p theme.Palette, hovered, selected bool) (bg, border s.Color) {
	bg = p.Card.Alpha(theme.Lerp(0.55, 0.45, p.DarkMix))
	border = p.LineSoft.Alpha(0.82)
	if hovered {
		bg = p.CardHover.Alpha(theme.Lerp(0.75, 0.65, p.DarkMix))
		border = p.Line
	}
	if selected {
		border = p.Accent.Alpha(0.58)
	}
	return bg, border
}

// CardInteractiveStyle 返回 1.0 声明式响应式卡片表面与悬停样式属性（零 Hovered() 轮询、自动遵循主题过渡）。
func CardInteractiveStyle(selected bool) s.Attr {
	return CardInteractiveStyleFunc(func() bool { return selected })
}

// CardInteractiveStyleFunc 返回支持响应式选中态与响应式主题的卡片表面样式属性。
func CardInteractiveStyleFunc(selectedFn func() bool) s.Attr {
	r := theme.Reader()
	return theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		selected := selectedFn != nil && selectedFn()
		bg, border := CardSurfaceColors(cur, false, selected)
		hbg, hborder := CardSurfaceColors(cur, true, selected)
		return s.Of(
			s.Background(bg),
			s.BorderWidth(1),
			s.BorderColor(border),
			s.Hover(s.Background(hbg), s.BorderColor(hborder)),
			theme.HoverAttr(cur.Animating),
		)
	})
}
