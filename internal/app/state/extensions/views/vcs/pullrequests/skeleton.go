// skeleton.go 提供「拉取请求」首屏侧栏、右侧主舞台与 PR 详情/Diff 加载期的统一原生骨架屏占位，
// 防止首帧 c.Post 延后拉取期间误闪未登录引导或白屏，配合 feedback.SkeletonCrossFade 实现 180ms 平滑揭幕。
package pullrequests

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (ws *prWorkspaceState) isInitialLoading(hasCall bool) bool {
	if !hasCall || ws == nil {
		return false
	}
	return !ws.accountsKnown && !ws.listLoaded && len(ws.accounts) == 0 && len(ws.items) == 0 && ws.settingsErr == ""
}

// buildPRSidebarSkeleton 渲染 6 条与真实 PR 侧栏行等比例的骨架占位，避免首帧闪现未登录文案。
func buildPRSidebarSkeleton(prefix string) {
	ui.Column().Key(prefix).Style(s.Width(s.Fill), s.Padding(theme.Space6, 0), s.Gap(theme.Space10)).Children(func() {
		feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-sec", Shape: feedback.SkeletonText, Width: s.Px(74), Height: 10})
		titlePcts := []float32{86, 72, 92, 68, 82, 76}
		subPcts := []float32{58, 48, 64, 52, 60, 46}
		for i := range titlePcts {
			ui.Column().Key(fmt.Sprintf("%s-row-%d", prefix, i)).Style(
				s.Width(s.Fill), s.Padding(theme.Space6, theme.Space4), s.Gap(6),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-dot-%d", prefix, i), Shape: feedback.SkeletonCircle, Height: 12})
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-t-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Percent(titlePcts[i]), Height: 12})
				})
				ui.Box().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 18)).Children(func() {
					feedback.Skeleton(feedback.SkeletonSpec{Key: fmt.Sprintf("%s-sub-%d", prefix, i), Shape: feedback.SkeletonText, Width: s.Percent(subPcts[i]), Height: 10})
				})
			})
		}
	})
}

// buildPRStageSkeleton 渲染右侧 PR 主舞台首屏骨架（44px 顶栏占位 + 标题/Byline + 元数据行 + 摘要/Diff 卡片）。
func buildPRStageSkeleton(r ui.Reader[theme.Palette], prefix string) {
	cardBorder := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })
	ui.Column().Key(prefix).Style(
		s.Grow(1), s.MinWidth(0), s.Width(s.Fill), s.Height(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(44), s.Padding(0, theme.Space16), s.Gap(theme.Space8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-tab1", Shape: feedback.SkeletonPill, Width: s.Px(54), Height: 22})
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-tab2", Shape: feedback.SkeletonPill, Width: s.Px(54), Height: 22})
			ui.Spacer()
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-act1", Shape: feedback.SkeletonRect, Width: s.Px(24), Height: 24, Radius: 6})
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-act2", Shape: feedback.SkeletonRect, Width: s.Px(24), Height: 24, Radius: 6})
		})
		ui.Column().Style(s.Width(s.Fill), s.Padding(theme.Space12, theme.Space20), s.Gap(theme.Space16)).Children(func() {
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-h1", Shape: feedback.SkeletonText, Width: s.Percent(62), Height: 20})
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-av", Shape: feedback.SkeletonCircle, Height: 18})
				feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-by", Shape: feedback.SkeletonText, Width: s.Px(210), Height: 12})
			})
			buildPRDetailBodySkeleton(r, prefix+"-body", cardBorder)
		})
	})
}

func buildPRDetailBodySkeleton(r ui.Reader[theme.Palette], prefix string, borderCol func() s.Color) {
	ui.Column().Key(prefix).Style(s.Width(s.Fill), s.Padding(theme.Space12, 0), s.Gap(theme.Space16)).Children(func() {
		feedback.SkeletonLines(prefix+"-meta", 4, 11, 10)
		ui.Column().Style(
			s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space10),
			s.BorderWidth(1), s.BorderColor(borderCol),
			s.Radius(func() float32 { return r.Get().RCard }),
		).Children(func() {
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-card-t", Shape: feedback.SkeletonText, Width: s.Px(104), Height: 13})
			feedback.SkeletonLines(prefix+"-card-l", 4, 11, 9)
		})
		ui.Column().Style(
			s.Width(s.Fill), s.Padding(theme.Space16), s.Gap(theme.Space10),
			s.BorderWidth(1), s.BorderColor(borderCol),
			s.Radius(func() float32 { return r.Get().RCard }),
		).Children(func() {
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-diff-t", Shape: feedback.SkeletonText, Width: s.Px(148), Height: 13})
			feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-diff-b", Shape: feedback.SkeletonRect, Width: s.Fill, Height: 96, Radius: 6})
		})
	})
}

func buildSignedOutStagePane(
	r ui.Reader[theme.Palette],
	ws *prWorkspaceState,
	v pluginsurface.View,
	isDisposed func() bool,
) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	ui.Column().Key("pr-stage-signed-out").Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
		s.Padding(theme.Space24), s.Gap(theme.Space12), s.Align(s.Center), s.Justify(s.Center),
	).Children(func() {
		ui.Icon(icons.GitPullRequestArrow).Style(s.Width(24), s.Height(24), s.TextColor(inkFaint))
		ui.Text(prWSLocFn(locales.Messages.PrEmptyNoAccountsTitle)).Style(
			s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.TextAlign(s.Center),
		)
		ui.Text(prWSLocFn(locales.Messages.PrHostsSupported)).Style(
			s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.TextAlign(s.Center),
		)
		action.Button(action.ButtonSpec{
			Key:     "pr-stage-open-hosting-settings",
			Label:   prWSLocFn(locales.Messages.PrEmptyAddAccount),
			Icon:    icons.UserPlus,
			Tone:    action.ToneOutline,
			Size:    action.SizeMD,
			OnClick: func() { ws.openHostingSettings(v, isDisposed) },
		})
		ui.DynamicOn(func() string {
			_ = ws.revSig.Get()
			return ws.settingsErr
		}, func(errMsg string) {
			if errMsg == "" {
				return
			}
			ui.Text(errMsg).Style(s.FontSize(theme.FontCaption), s.TextColor(danger), s.TextAlign(s.Center))
		})
	})
}
