// context.go 提供当前窗口原生 ui.Theme 语义色映射、双缓冲增量同步器与全局 UI 字体同步模型。
// 通过交替传递不同 *ui.Theme 指针确保 MyGo 1.0 e.setTheme 准确标脏 dirtyPaint/dirtyText，驱动全站 s.Palette.* 与字体零重建更新。
package theme

import (
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	nativeLightTheme = ui.LightTheme()
	nativeDarkTheme  = ui.DarkTheme()

	syncersMu     sync.Mutex
	windowSyncers = map[*ui.Context]*contextThemeSyncer{}
)

// BuildUITheme 将 Plume 语义色板完整映射为 MyGo 原生 ui.Theme（覆盖全部 20 个 s.Palette 令牌），
// 并由调用方显式指定 dark 标记（窗口级 SetThemes 保持 lt.Dark=false / dt.Dark=true 以保留系统外观检测）。
func BuildUITheme(p Palette, dark bool, uiFont string) ui.Theme {
	var th ui.Theme
	if dark {
		th = *nativeDarkTheme
	} else {
		th = *nativeLightTheme
	}
	th.Dark = dark
	th.ScrollbarStyle.TrackWidth = 8
	th.ScrollbarStyle.ThumbWidth = 4
	th.Font = uiFont

	th.Background = p.Shell
	th.Surface = p.Card
	th.SurfaceHover = p.CardHover
	th.SurfacePressed = p.Elevated
	th.Border = p.Line
	th.BorderStrong = p.LineFloat
	th.Text = p.Ink
	th.TextMuted = p.InkMuted
	th.Accent = p.Accent
	th.AccentHover = p.Accent.MixOklab(p.Ink, 0.12)
	th.AccentPressed = p.Accent.MixOklab(p.Ink, 0.22)
	th.AccentText = p.OnAccent
	th.Danger = p.Danger
	th.Warning = p.Warning
	th.Success = p.Ok
	th.Selection = p.Accent.Alpha(Lerp(0.22, 0.34, p.DarkMix))
	th.Focus = p.Accent.Alpha(Lerp(0.50, 0.62, p.DarkMix))
	th.Scrollbar = p.Ink.Alpha(Lerp(0.24, 0.30, p.DarkMix))
	th.Inverse = p.Ink
	th.InverseText = p.Shell
	return th
}

type themeSyncKey struct {
	uiFont    string
	darkMix   float32
	shell     s.Color
	card      s.Color
	cardHover s.Color
	input     s.Color
	elevated  s.Color
	float     s.Color
	line      s.Color
	lineFloat s.Color
	ink       s.Color
	inkMuted  s.Color
	accent    s.Color
	onAccent  s.Color
	danger    s.Color
	warning   s.Color
	ok        s.Color
}

func makeThemeSyncKey(p Palette, uiFont string) themeSyncKey {
	return themeSyncKey{
		uiFont:    uiFont,
		darkMix:   p.DarkMix,
		shell:     p.Shell,
		card:      p.Card,
		cardHover: p.CardHover,
		input:     p.Input,
		elevated:  p.Elevated,
		float:     p.Float,
		line:      p.Line,
		lineFloat: p.LineFloat,
		ink:       p.Ink,
		inkMuted:  p.InkMuted,
		accent:    p.Accent,
		onAccent:  p.OnAccent,
		danger:    p.Danger,
		warning:   p.Warning,
		ok:        p.Ok,
	}
}

type contextThemeSyncer struct {
	valid    bool
	lastKey  themeSyncKey
	slot     int
	lightBuf [2]ui.Theme
	darkBuf  [2]ui.Theme
}

func (cache *contextThemeSyncer) apply(c *ui.Context, p Palette, uiFont string) {
	if c == nil {
		return
	}
	key := makeThemeSyncKey(p, uiFont)
	cur := ui.Untrack(c.Theme)
	if cache.valid && key == cache.lastKey {
		if cur == &cache.lightBuf[cache.slot] || cur == &cache.darkBuf[cache.slot] {
			return
		}
		if p.Animating {
			c.DisableAnimations()
		}
		c.SetThemes(&cache.lightBuf[cache.slot], &cache.darkBuf[cache.slot])
		return
	}
	wasValid := cache.valid
	nextSlot := 1 - cache.slot
	cache.lightBuf[nextSlot] = BuildUITheme(p, false, uiFont)
	cache.darkBuf[nextSlot] = BuildUITheme(p, true, uiFont)
	cache.slot = nextSlot
	cache.lastKey = key
	cache.valid = true
	// 任意已挂载后的主题色板变更帧（含过渡中帧、190ms 落定末帧与 ReduceMotion 瞬切帧）均抑制当帧
	// 元素级 Colors 过渡，避免 HoverAttr/HoverWithAttr 恢复瞬间对背景色起 120–180ms 滞后拖尾。
	if p.Animating || wasValid {
		c.DisableAnimations()
	}
	c.SetThemes(&cache.lightBuf[nextSlot], &cache.darkBuf[nextSlot])
	c.SetTooltipStyle(tooltipCardStyle(p))
}

// windowSyncerFor 返回当前窗口上下文复用的双缓冲主题/字体同步器，并在作用域卸载时注销。
func windowSyncerFor(c *ui.Context) *contextThemeSyncer {
	if c == nil {
		return nil
	}
	syncersMu.Lock()
	syncer, ok := windowSyncers[c]
	if !ok {
		syncer = &contextThemeSyncer{}
		windowSyncers[c] = syncer
		syncersMu.Unlock()
		ui.OnCleanup(func() {
			syncersMu.Lock()
			if windowSyncers[c] == syncer {
				delete(windowSyncers, c)
			}
			syncersMu.Unlock()
		})
		return syncer
	}
	syncersMu.Unlock()
	return syncer
}

// ApplyContext 在当前窗口同步原生 ui.Theme 语义色与滚动条宽度（不改动 UI 字体）。
func ApplyContext(p Palette) {
	ApplyContextWithFont(p, "")
}

// ApplyContextWithFont 在当前窗口复用窗口级双缓冲同步器，同步全局 UI 字体栈与自定义皮肤/基底色的原生控件色板。
func ApplyContextWithFont(p Palette, uiFont string) {
	c := safeCurrentContext()
	if syncer := windowSyncerFor(c); syncer != nil {
		syncer.apply(c, p, uiFont)
	}
}
