// welcome.go 渲染新对话空状态欢迎页：居中柔灰渐变 Plume 双瓣羽毛 Logo + 个性化引导问候语 + 底部居中停靠输入框。
package running

import (
	"fmt"
	"os"
	"os/user"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

var (
	welcomeUserNameOnce sync.Once
	welcomeUserNameVal  string
)

func resolveWelcomeUserName() string {
	welcomeUserNameOnce.Do(func() {
		var displayName, username string
		if u, err := user.Current(); err == nil && u != nil {
			displayName = u.Name
			username = u.Username
		}
		if username == "" {
			if v := strings.TrimSpace(os.Getenv("USER")); v != "" {
				username = v
			} else {
				username = strings.TrimSpace(os.Getenv("USERNAME"))
			}
		}
		welcomeUserNameVal = formatWelcomeUserName(displayName, username)
	})
	return welcomeUserNameVal
}

// formatWelcomeUserName 从系统显示名与登录名中提取简短称呼（优先显示名首段，回退清洗后的登录名）。
func formatWelcomeUserName(displayName, username string) string {
	if name := cleanWelcomeName(displayName, false); name != "" {
		return name
	}
	return cleanWelcomeName(username, true)
}

func cleanWelcomeName(raw string, isUsername bool) string {
	str := strings.TrimSpace(raw)
	if str == "" {
		return ""
	}
	if i := strings.IndexByte(str, ','); i >= 0 {
		str = strings.TrimSpace(str[:i])
	}
	if i := strings.LastIndexByte(str, '\\'); i >= 0 {
		str = strings.TrimSpace(str[i+1:])
	}
	if str == "" {
		return ""
	}
	if parts := strings.Fields(str); len(parts) > 1 {
		str = parts[0]
	}
	if isUsername && isAllLowerASCII(str) {
		r, size := utf8.DecodeRuneInString(str)
		if r != utf8.RuneError && size > 0 {
			str = string(unicode.ToUpper(r)) + str[size:]
		}
	}
	return str
}

func isAllLowerASCII(str string) bool {
	if str == "" {
		return false
	}
	hasLetter := false
	for i := 0; i < len(str); i++ {
		ch := str[i]
		if ch >= 'a' && ch <= 'z' {
			hasLetter = true
			continue
		}
		if ch >= '0' && ch <= '9' || ch == '_' || ch == '-' || ch == '.' {
			continue
		}
		return false
	}
	return hasLetter
}

func timeGreeting(m locales.Messages, now time.Time) string {
	hour := now.Hour()
	switch {
	case hour < 5:
		return m.WelcomeGreetingLateNight()
	case hour < 9:
		return m.WelcomeGreetingEarlyMorning()
	case hour < 11:
		return m.WelcomeGreetingMorning()
	case hour < 13:
		return m.WelcomeGreetingNoon()
	case hour < 18:
		return m.WelcomeGreetingAfternoon()
	default:
		return m.WelcomeGreetingEvening()
	}
}

// Greeting 返回当前语言、本机时段与用户名对应的欢迎引导文案；无可用用户名时回退通用时段文案。
func Greeting(now time.Time) string {
	return GreetingFor(locales.In(i18n.Locale()), resolveWelcomeUserName(), now)
}

// GreetingFor 按指定语言、称呼与本机时间生成「时段问候 + 引导语」文案，供界面渲染与单元测试复用。
func GreetingFor(m locales.Messages, name string, now time.Time) string {
	g := timeGreeting(m, now)
	name = strings.TrimSpace(name)
	if name == "" {
		return m.WelcomeHeroPromptGeneric(g)
	}
	return m.WelcomeHeroPrompt(g, name)
}

// GreetingForName 按指定语言与称呼结合当前本机时间生成欢迎引导文案。
func GreetingForName(m locales.Messages, name string) string {
	return GreetingFor(m, name, time.Now())
}

func greetingFor(m locales.Messages, now time.Time) string {
	return GreetingFor(m, resolveWelcomeUserName(), now)
}

type welcomeLayout struct {
	logoSize, heroGap, textGroupGap, composerGap float32
	heroSize, heroLH, heroTracking               float32
	subSize, subLH, subTracking                  float32
}

// buildWelcomeFor 渲染极简新对话欢迎页：
// 柔灰渐变 Plume 双瓣羽毛 Logo、个性化问候语、可选居中欢迎页扩展行与极简单层输入框整体光学垂直居中；
// 矮窗或多行草稿超出视口时由外层 NativeScroll 接管平滑纵向滚动。
func (a *view) buildWelcomeFor(cp *state.ChatPane, buildComposer func()) {
	c := ui.Current()
	pal := theme.Reader()
	palRed := theme.ReducedOf(pal)
	readRed := func() bool { return a.reduceMotion() || palRed() }
	mountedAt := c.Now()
	lineMemo := ui.NewMemo(func() welcomeLineState {
		_ = a.signals.Watch(kit.DomainPlugins)
		return a.resolveWelcomeLine(c.Locale())
	})

	winSize := c.Size()
	var paneSize ui.Reader[ui.Size]
	if cp != nil && cp.PaneHandle != (ui.Element{}) {
		paneSize = cp.PaneHandle.Size()
	}
	layoutMemo := ui.NewMemo(func() welcomeLayout {
		st := lineMemo.Get()
		hasWelcomeLine := st.loading || st.text != ""
		winW := winSize.Get().Width
		compact := winW > 0 && winW < kit.CompactWindowWidth
		if a.composer.Panes.IsSplit() && cp != nil {
			paneW := cp.StageW
			if paneW <= 0 && paneSize != nil {
				paneW = paneSize.Get().Width
			}
			if paneW > 0 && paneW < kit.CompactWindowWidth {
				compact = true
			}
		}
		fs := a.prefs.FontSizeValue() / 14.0
		if compact {
			cg := float32(20)
			if hasWelcomeLine {
				cg = 18
			}
			return welcomeLayout{56, 12, 6, cg, 19 * fs, 1.3, -0.25 * fs, 13 * fs, 1.45, 0}
		}
		cg := float32(28)
		if hasWelcomeLine {
			cg = 24
		}
		return welcomeLayout{70, 16, 8, cg, 24 * fs, 1.3, -0.35 * fs, 14 * fs, 1.45, -0.05 * fs}
	})

	target := cp
	if target == nil {
		target = a.activePane()
	}
	draft := &a.composer.ComposerDraftState
	if target != nil {
		draft = &target.EnsureComposer().ComposerDraftState
	}
	welcomeShown := draft.WelcomeShown
	welcomeScroll := draft.EnsureWelcomeScroll()
	screenKey := fmt.Sprintf("welcome-screen-%d", welcomeShown)
	var scSize ui.Reader[ui.Size]
	viewportHMemo := ui.NewMemo(func() float32 {
		if scSize != nil {
			if h := scSize.Get().Height; h > 0 {
				return h
			}
		}
		if h := a.resolveWelcomeViewportHeight(cp, winSize); h > 0 {
			return h
		}
		return draft.WelcomeLastH
	})

	layout.NativeScroll(paneScopedKey(cp, screenKey), welcomeScroll, layout.NativeScrollOptions{
		TopInset:        6,
		BottomInset:     func() float32 { return 6 },
		OnScrollElement: func(sc ui.Element) { scSize = sc.Size() },
	}, func() {
		ui.Column().Style(
			s.Width(s.Fill),
			s.MinHeight(func() s.Length {
				h := viewportHMemo.Get()
				if h > 0 {
					draft.WelcomeLastH = h
				}
				return s.Px(h)
			}),
			s.Align(s.Center),
			s.Padding(0, 24, 24, 24),
		).Children(func() {
			// 上 9 / 下 11 光学居中，让品牌标志、问候语与极简输入框整体稳落画布视觉中心。
			ui.Box().Style(s.Width(s.Fill), s.MinHeight(24), s.Grow(9))

			hero := ui.Column().Key(paneScopedKey(cp, "welcome-hero")).Style(
				s.Width(s.Fill), s.MaxWidth(kit.WelcomeMaxWidth), s.NoShrink(true), s.Align(s.Center),
				s.Gap(func() float32 { return layoutMemo.Get().heroGap }),
			)
			if !ui.Untrack(readRed) && !pal.Peek().Animating && draft.WelcomeAnimatedShown != welcomeShown+1 {
				draft.WelcomeAnimatedShown = welcomeShown + 1
				prof := motion.Peek()
				if !prof.Reduced && !prof.Instant && prof.Content.Duration > 0 {
					var fromTr s.Transform
					if prof.Content.OffsetDIP > 0 {
						fromTr.Y = prof.Content.OffsetDIP
					} else if prof.Content.StartScale > 0 && prof.Content.StartScale < 1 {
						fromTr.Scale = prof.Content.StartScale
					}
					anim.AnimateFrom(hero, fromTr, s.Transform{}, prof.Content.StartAlpha, 1, ui.Animation{
						Duration: prof.Content.Duration,
						Ease:     motion.Curve(prof.Content.Curve),
					})
				}
			}
			hero.Children(func() {
				buildWelcomeBrandMark(pal, cp, func() s.Length { return s.Px(layoutMemo.Get().logoSize) })
				ui.Column().Key(paneScopedKey(cp, "welcome-copy")).Style(
					s.Width(s.Fill), s.Align(s.Center),
					s.Gap(func() float32 { return layoutMemo.Get().textGroupGap }),
				).Children(func() {
					ui.Text(func() string { return greetingFor(locales.In(c.Locale()), mountedAt) }).Key(paneScopedKey(cp, "welcome-greeting")).Style(
						s.FontSize(func() float32 { return layoutMemo.Get().heroSize }),
						s.FontWeight(theme.WeightRegular),
						s.LineHeight(func() float32 { return layoutMemo.Get().heroLH }),
						s.LetterSpacing(func() float32 { return layoutMemo.Get().heroTracking }),
						s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
						s.TextAlign(s.Center),
					)
					a.buildWelcomeLine(pal, cp, lineMemo,
						func() float32 { return layoutMemo.Get().subSize },
						func() float32 { return layoutMemo.Get().subLH },
						func() float32 { return layoutMemo.Get().subTracking },
						readRed,
					)
				})
			})

			ui.Box().Style(s.Height(func() s.Length { return s.Px(layoutMemo.Get().composerGap) }), s.NoShrink(true))

			// 紧随问候语下方的垂直居中极简输入框；发送首条消息后通过非线性 FLIP 弹簧飞落到底部。
			ui.Box().Key(paneScopedKey(cp, "welcome-composer-wrap")).Style(
				s.Width(s.Fill), s.MaxWidth(kit.WelcomeMaxWidth), s.NoShrink(true),
			).Children(func() {
				if buildComposer != nil {
					buildComposer()
				} else if a.host.BuildComposer != nil {
					a.host.BuildComposer(true)
				}
			})

			ui.Box().Style(s.Width(s.Fill), s.MinHeight(24), s.Grow(11))
		})
	})
}

// resolveWelcomeViewportHeight 在新挂载首帧 sc.Size().Height 尚未提交（为 0）时，
// 按「当前帧舞台净高 → 同窗格历史高度 → 窗口净高」优先级提供精确回退，避免 Grow(9) 塌缩引起输入框单帧跳闪。
func (a *view) resolveWelcomeViewportHeight(cp *state.ChatPane, winSize ui.Reader[ui.Size]) float32 {
	if cp != nil && cp.StageH > 0 {
		return cp.StageH
	}
	if (cp == nil || (cp.IsPrimary() && !a.composer.Panes.IsSplit())) && a.chatSplit.StageH > 0 {
		return a.chatSplit.StageH
	}
	if cp != nil && cp.PaneRect.H > 0 {
		return cp.PaneRect.H
	}
	if cp != nil && cp.PaneHandle.Valid() {
		if h := cp.PaneHandle.Bounds().H; h > 0 {
			return h
		}
	}
	if a.chatPaneHandle != nil && a.chatPaneHandle.Valid() {
		if h := a.chatPaneHandle.Bounds().H; h > 0 {
			return h
		}
	}
	if winSize != nil {
		if wh := winSize.Get().Height - kit.MainToolbarHeight - kit.CardInset - 2; wh > 0 {
			return wh
		}
	}
	return 0
}
