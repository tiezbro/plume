// welcome_line.go 接入插件声明的 welcome_line 欢迎页轻槽位：
// 启用时在欢迎问候语下方保留 1 行空占位防输入框跳动，内容就绪后居中原地淡入；无插件提供或空值时保持极简空白。
package running

import (
	"context"
	"hash/fnv"
	"strconv"
	"strings"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

type welcomeLineState struct {
	key     string
	text    string
	loading bool
}

func (a *view) resolveWelcomeLine(loc string) welcomeLineState {
	if a.host.HasWelcomeLine == nil || a.host.CurrentWelcomeLine == nil || !a.host.HasWelcomeLine() {
		return welcomeLineState{}
	}

	locale := strings.TrimSpace(loc)
	if locale == "" && a.hostBridge != nil && a.hostBridge.ChosenLocale != nil {
		locale = strings.TrimSpace(a.hostBridge.ChosenLocale())
	}
	if locale == "" {
		locale = strings.TrimSpace(i18n.Locale())
	}
	if locale == "" {
		locale = "zh-Hans"
	}
	text, ready := a.host.CurrentWelcomeLine(locale)
	if !ready {
		if a.host.RefreshWelcomeLine != nil {
			var lifeCtx context.Context
			if a.rt != nil {
				lifeCtx = a.rt.LifeCtx
			}
			if lifeCtx == nil {
				lifeCtx = context.Background()
			}
			a.host.RefreshWelcomeLine(lifeCtx, locale)
		}
		return welcomeLineState{key: "placeholder", loading: true}
	}
	clean := strings.TrimSpace(text)
	if clean == "" {
		return welcomeLineState{}
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(clean))
	return welcomeLineState{key: "text-" + strconv.FormatUint(h.Sum64(), 36), text: clean}
}

func (a *view) buildWelcomeLine(
	pal ui.Reader[theme.Palette],
	cp *state.ChatPane,
	lineMemo *ui.Memo[welcomeLineState],
	subSize, subLH, subTracking func() float32,
	readRed func() bool,
) {
	inkMutedCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })
	ui.Show(func() bool {
		st := lineMemo.Get()
		return st.loading || st.text != ""
	}, func() {
		// 始终保留 1lh 最小高度，加载占位与文案到达之间零跳动，就绪后居中原地淡入。
		ui.Column().Key(paneScopedKey(cp, "welcome-line-slot")).Style(
			s.Width(s.Fill), s.MinHeight(func() s.Length { return s.Px(subSize() * subLH()) }), s.Align(s.Center),
		).Children(func() {
			ui.DynamicOn(func() string {
				st := lineMemo.Get()
				if st.loading || st.text == "" {
					return ""
				}
				return st.key
			}, func(key string) {
				if key == "" {
					return
				}
				st := ui.Untrack(lineMemo.Get)
				line := ui.Text(st.text).Key(paneScopedKey(cp, "welcome-line-"+key)).Style(
					s.FontSize(subSize), s.LineHeight(subLH), s.LetterSpacing(subTracking),
					s.TextColor(inkMutedCol), s.TextAlign(s.Center),
				)
				target := cp
				if target == nil {
					target = a.activePane()
				}
				draft := &a.composer.ComposerDraftState
				if target != nil {
					draft = &target.EnsureComposer().ComposerDraftState
				}
				if !ui.Untrack(readRed) && !pal.Peek().Animating && draft.WelcomeLineAnimatedKey != key {
					draft.WelcomeLineAnimatedKey = key
					prof := motion.Peek()
					if !prof.Reduced && !prof.Instant && prof.Content.Duration > 0 {
						anim.AnimateFrom(line, s.Transform{}, s.Transform{}, prof.Content.StartAlpha, 1, ui.Animation{
							Duration: prof.Content.Duration,
							Ease:     motion.Curve(prof.Content.Curve),
						})
					}
				}
			})
		})
	})
}
