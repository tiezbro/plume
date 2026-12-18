// provider_default_model.go 提供普通对话默认模型选择入口，以及供应商连接探测、加载态按钮与内联结果反馈组件。
package providers

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func (a *view) setDefaultModelID(fullID string) {
	idx := a.app.ModelIndexByID(fullID)
	if idx < 0 {
		return
	}
	prevModel := a.app.Prefs.Model
	nextModel := a.app.Models[idx].Id
	if strings.HasPrefix(nextModel, "magpie/") {
		if !strings.HasPrefix(prevModel, "magpie/") {
			if ref := ParseModelRefString(prevModel); ref.ProviderID != "" {
				a.app.MagpieFallback.RememberBeforeMagpie(ref)
				a.app.Prefs.PreMagpieModel = ref.ProviderID + "/" + ref.ModelID
			}
		}
	} else if strings.HasPrefix(prevModel, "magpie/") || a.app.Prefs.PreMagpieModel != "" {
		a.app.MagpieFallback.Clear()
		a.app.Prefs.PreMagpieModel = ""
	}
	a.app.Prefs.Model = nextModel
	a.app.SavePreferences()
	a.syncSessionModelAndEffort()
	a.app.Signals.Notify(kit.DomainSettings, kit.DomainComposer)
}

func (a *view) providerTestElapsedSeconds(run *providerTestRun) int {
	if run == nil || run.startedAt.IsZero() {
		return 0
	}
	sec := int(time.Since(run.startedAt).Seconds())
	if sec < 0 {
		return 0
	}
	return sec
}

func (a *view) buildProviderTestButton(
	providerID string,
	testing, hasRes bool,
	res llm.ProviderTestResult,
	m locales.Messages,
	beforeTest func(),
) {
	triggerTest := func() {
		if beforeTest != nil {
			beforeTest()
		}
		a.runProviderTest(providerID, "")
	}
	r := theme.Reader()
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	okColor := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })
	key := "provider-test-btn-" + providerID
	switch {
	case testing:
		run := a.activeTestRun(providerID, "")
		tip := m.CommonCancel()
		if run != nil && run.target != "" {
			tip = fmt.Sprintf("%s · %s", m.CommonCancel(), run.target)
		}
		tickSig := a.app.Settings.SettingsModels.EnsureTestElapsedTick()
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:     key,
			Label:   func() string { return m.ProviderTesting() },
			Tooltip: func() string { return tip },
			Tone:    primitive.ToneBare,
			Radius:  primitive.RadiusBtn,
			Height:  theme.HeightForm,
			Padding: s.Padding(0, theme.Space12),
			Gap:     theme.Space6,
			Justify: s.Center,
			Align:   s.Center,
			ExtraStyle: []s.Attr{
				s.BorderWidth(1),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.Background(cur.Accent.Alpha(0.08)), s.BorderColor(cur.Accent.Alpha(0.35)),
						s.Hover(s.Background(cur.Accent.Alpha(0.13))),
						s.Pressed(s.Background(cur.Accent.Alpha(0.18))),
						theme.HoverAttr(cur.Animating),
					)
				}),
			},
			OnClick: func() { a.cancelProviderTest(providerID, "") },
			Children: func(_ primitive.InteractiveState) {
				a.app.DrawActionSpinner(13, r.Peek().Accent)
				ui.Text(func() string {
					_ = tickSig.Get()
					if elapsed := a.providerTestElapsedSeconds(a.activeTestRun(providerID, "")); elapsed > 0 {
						return fmt.Sprintf("%s %ds", m.ProviderTesting(), elapsed)
					}
					return m.ProviderTesting()
				}).Style(
					s.FontFeatures("tnum"), s.FontSize(theme.FontControl),
					s.FontWeight(theme.WeightMedium), s.TextColor(accent), s.SingleLine(true),
				)
			},
		})
	case hasRes && !res.OK:
		action.Button(action.ButtonSpec{
			Key:     key,
			Label:   func() string { return m.ProviderTestFailed() },
			Tooltip: func() string { return res.Message },
			Icon:    icons.CircleAlert,
			Tone:    action.ToneDangerOutline,
			Size:    action.SizeLG,
			OnClick: triggerTest,
		})
	case hasRes && res.OK:
		lbl, tip := m.ProviderTestPassed(), res.Message
		if res.LatencyMs > 0 {
			lbl = fmt.Sprintf("%dms", res.LatencyMs)
			tip = fmt.Sprintf("%s · %d ms", res.Message, res.LatencyMs)
		}
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:     key,
			Label:   func() string { return m.ProviderTest() },
			Tooltip: func() string { return tip },
			Tone:    primitive.ToneBare,
			Radius:  primitive.RadiusBtn,
			Height:  theme.HeightForm,
			Padding: s.Padding(0, theme.Space12),
			Gap:     theme.Space6,
			Justify: s.Center,
			Align:   s.Center,
			ExtraStyle: []s.Attr{
				s.BorderWidth(1),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.Background(cur.Ok.Alpha(0.10)), s.BorderColor(cur.Ok.Alpha(0.35)),
						s.Hover(s.Background(cur.Ok.Alpha(0.15))),
						s.Pressed(s.Background(cur.Ok.Alpha(0.20))),
						theme.HoverAttr(cur.Animating),
					)
				}),
			},
			OnClick: triggerTest,
			Children: func(_ primitive.InteractiveState) {
				ui.Icon(icons.Check).Style(s.Width(13), s.Height(13), s.TextColor(okColor), s.NoShrink(true))
				ui.Text(lbl).Style(
					s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(theme.FontCaption),
					s.FontWeight(theme.WeightMedium), s.TextColor(okColor), s.SingleLine(true),
				)
			},
		})
	default:
		action.Button(action.ButtonSpec{
			Key:     key,
			Label:   func() string { return m.ProviderTest() },
			Icon:    icons.Zap,
			Tone:    action.ToneOutline,
			Size:    action.SizeLG,
			OnClick: triggerTest,
		})
	}
}

// buildProviderTestFeedback 在供应商连接卡片底部仅渲染失败详情横幅；
// 进行中与连通态已在按钮自身（旋转指示器/耗时/可点取消/绿色延迟）与 Toast 给出反馈，避免重复并防止卡片高度跳动。
func (a *view) buildProviderTestFeedback(
	providerID string,
	testing, hasRes bool,
	res llm.ProviderTestResult,
	_ locales.Messages,
) {
	if testing || !hasRes || res.OK {
		return
	}
	ui.Box().Key("provider-test-error-"+providerID).Style(s.Width(s.Fill), s.Padding(0, theme.Space16, theme.Space12, theme.Space16)).Children(func() {
		feedback.Banner(feedback.BannerSpec{
			Key:    "provider-test-err-banner-" + providerID,
			Tone:   feedback.BannerDanger,
			Icon:   icons.CircleAlert,
			Detail: func() string { return res.Message },
		})
	})
}

// buildFetchModelsButton 渲染「拉取模型」动作按钮，拉取期间展示真实旋转指示器。
func (a *view) buildFetchModelsButton(
	key string,
	fetching, disabled bool,
	m locales.Messages,
	onClick func(),
) {
	if !fetching {
		action.Button(action.ButtonSpec{
			Key:      key,
			Label:    func() string { return m.ProviderModelsFetch() },
			Icon:     icons.Download,
			Tone:     action.ToneGhost,
			Size:     action.SizeSM,
			Disabled: func() bool { return disabled },
			OnClick:  onClick,
		})
		return
	}
	r := theme.Reader()
	ui.Row().Key(key).Style(
		s.Height(theme.HeightSM), s.Padding(0, theme.Space8), s.Gap(theme.Space4), s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RSM), s.Background(cur.Accent.Alpha(0.08)))
		}),
	).Children(func() {
		a.app.DrawActionSpinner(12, r.Peek().Accent)
		ui.Text(m.ProviderModelsFetching()).Style(
			s.FontSize(theme.FontLabel),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })),
			s.SingleLine(true),
		)
	})
}

// buildModelTestButton 渲染模型列表行的单模型测速按钮：探测中显示旋转指示器且点击可取消。
func (a *view) buildModelTestButton(
	key, providerID, modelID string,
	isImage, testing bool,
	m locales.Messages,
) {
	if !testing {
		tip := m.ProviderModelsTestOne()
		if isImage {
			tip = m.ProviderModelsTestImage()
		}
		action.IconButton(action.IconSpec{
			Key:      key,
			Icon:     icons.Play,
			Label:    func() string { return m.ProviderModelsTestOne() + " " + modelID },
			Tooltip:  func() string { return tip },
			Size:     theme.HeightCompact,
			IconSize: 12,
			Tone:     action.IconToneGhost,
			OnClick:  func() { a.runProviderTest(providerID, modelID) },
		})
		return
	}
	r := theme.Reader()
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     key,
		Label:   func() string { return m.CommonCancel() + " " + modelID },
		Tooltip: func() string { return m.CommonCancel() },
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusSM,
		Width:   theme.HeightCompact,
		Height:  theme.HeightCompact,
		Justify: s.Center,
		Align:   s.Center,
		ExtraStyle: []s.Attr{
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Background(cur.Accent.Alpha(0.08)),
					s.Hover(s.Background(cur.Accent.Alpha(0.13))),
					s.Pressed(s.Background(cur.Accent.Alpha(0.18))),
					theme.HoverAttr(cur.Animating),
				)
			}),
		},
		OnClick: func() { a.cancelProviderTest(providerID, modelID) },
		Children: func(_ primitive.InteractiveState) {
			a.app.DrawActionSpinner(12, r.Peek().Accent)
		},
	})
}
