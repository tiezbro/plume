// settings_retry.go 渲染常规页的「请求重试」双规则折叠面板（网络中断与上游故障独立配置次数、不限开关、退避方式与间隔）。
package dialog

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func formatRetryRuleSummary(m locales.Messages, rule llm.RetryRule) string {
	var count string
	switch {
	case rule.Retries == nil:
		count = m.SettingsRetryForever()
	case *rule.Retries == 0:
		return m.SettingsRetryNever()
	default:
		count = m.SettingsRetryCount(*rule.Retries)
	}
	fromSec := max(1, int(math.Round(float64(rule.IntervalMs)/1000.0)))
	maxSec := max(fromSec, int(math.Round(float64(rule.MaxIntervalMs)/1000.0)))
	pace := m.SettingsRetryEveryN(fromSec)
	if rule.Strategy == llm.RetryStrategyLinear {
		pace = m.SettingsRetryBackoff(fromSec, maxSec)
	}
	return count + " · " + pace
}

func (a *view) updateRetryRule(kind llm.FailureKind, mutate func(*llm.RetryRule)) {
	pol := a.prefs.ResolvedRetryPolicy()
	if kind == llm.FailureNetwork {
		mutate(&pol.Network)
	} else {
		mutate(&pol.Upstream)
	}
	norm := llm.NormalizeRetryPolicy(pol)
	a.prefs.RetryPolicy = &norm
	a.savePreferences()
	if a.host.NotifyPopoutWindows != nil {
		a.host.NotifyPopoutWindows()
	}
	a.signals.Notify(kit.DomainSettings)
}

func (a *view) retryRuleFor(kind llm.FailureKind) llm.RetryRule {
	pol := a.prefs.ResolvedRetryPolicy()
	if kind == llm.FailureNetwork {
		return pol.Network
	}
	return pol.Upstream
}

func (a *view) buildRetrySettingsSection(m locales.Messages) {
	faults := []struct {
		kind   llm.FailureKind
		title  string
		detail string
	}{
		{llm.FailureNetwork, m.SettingsRetryNetworkTitle(), m.SettingsRetryNetworkDetail()},
		{llm.FailureUpstream, m.SettingsRetryUpstreamTitle(), m.SettingsRetryUpstreamDetail()},
	}
	r := theme.Reader()
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ss := a.settingsSignals()
	reducedFn := func() bool {
		_ = ss.ReduceMotion.Get()
		return a.watchReduceMotion()
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Text(m.SettingsGeneralRetryGroup()).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(inkMuted), s.Padding(0, 2))
		ui.Text(m.SettingsRetryIntro()).Style(s.FontSize(11.5), s.TextColor(inkFaint), s.Padding(0, 2))
		ui.Column().Style(
			s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip), s.Gap(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
			}),
		).Dividers(s.Rule{Width: 1, Color: s.Palette.Border}).Children(func() {
			for _, f := range faults {
				a.buildRetryFaultRow(m, f.kind, f.title, f.detail, reducedFn)
			}
		})
	})
}

func (a *view) buildRetryFaultRow(
	m locales.Messages,
	kind llm.FailureKind,
	title, detail string,
	reducedFn func() bool,
) {
	keyPrefix := "set-retry-" + string(kind)
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ss := a.settingsSignals()
	openReader := func() bool {
		return ss.RetryOpenKind.Get() == kind
	}
	hovered := ui.NewSignal(false)

	ui.Column().Key(keyPrefix).Style(s.Width(s.Fill)).Children(func() {
		arrowCol := ui.AnimateColorTo(func() s.Color {
			cur := r.Get()
			if hovered.Get() {
				return cur.InkMuted
			}
			return cur.InkFaint
		}, ui.Animation{
			Duration:  anim.PlumeDurationBase,
			Ease:      theme.EasePlumeOut,
			NonMotion: true,
		})
		rot := theme.AnimateToOrJump(func() float32 {
			if openReader() {
				return 90
			}
			return 0
		}, ui.Animation{
			Duration: anim.PlumeDurationBase,
			Ease:     theme.EasePlumeOut,
		}, reducedFn)

		// 悬停标题行不铺灰底色（对齐 Electron Disclosure），仅由箭头前景色平缓加深。
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:       keyPrefix + "-hdr",
			Label:     func() string { return title },
			Tone:      primitive.ToneBare,
			Radius:    primitive.RadiusNone,
			FillWidth: true,
			Padding:   s.Padding(12, 16),
			Expanded:  openReader,
			OnHover:   func(in bool) { hovered.Set(in) },
			OnClick: func() {
				if a.settings.RetryOpenKind == kind {
					a.settings.RetryOpenKind = ""
				} else {
					a.settings.RetryOpenKind = kind
				}
				a.syncSettingsSignals()
				a.signals.Notify(kit.DomainSettings)
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Icon(icons.Chevron).Style(
						s.Width(13), s.Height(13), s.NoShrink(true),
						s.TextColor(arrowCol.Get),
						ui.LivePose(func() s.Transform { return s.Transform{Rotate: rot.Get()} }),
					)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
						ui.Text(title).Style(s.FontSize(13.5), s.FontWeight(500), s.TextColor(ink))
						ui.Text(detail).Style(s.FontSize(11.5), s.TextColor(inkFaint))
					})
					ui.Text(func() string {
						_ = ss.RetryRev.Get()
						return formatRetryRuleSummary(m, a.retryRuleFor(kind))
					}).Style(s.FontSize(12), s.FontFeatures("tnum"), s.TextColor(inkMuted), s.NoShrink(true))
				})
			},
		})

		anim.PlumeCollapseDynamic(keyPrefix+"-body", openReader, reducedFn, func() {
			a.buildRetryFaultEditor(m, kind, keyPrefix, reducedFn)
		})
	})
}

func retryRuleValues(rule llm.RetryRule) (unlimited bool, retries float64, intervalSec, maxWaitSec int, linear bool) {
	unlimited = rule.Retries == nil
	if rule.Retries != nil {
		retries = float64(*rule.Retries)
	}
	intervalSec = max(1, int(math.Round(float64(rule.IntervalMs)/1000.0)))
	maxWaitSec = max(intervalSec, int(math.Round(float64(rule.MaxIntervalMs)/1000.0)))
	linear = rule.Strategy == llm.RetryStrategyLinear
	return
}

func (a *view) buildRetryFaultEditor(m locales.Messages, kind llm.FailureKind, keyPrefix string, reducedFn func() bool) {
	r := theme.Reader()
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	initUnlim, initRetries, initInterval, initMaxWait, initLinear := retryRuleValues(a.retryRuleFor(kind))
	unlimitedSig := ui.NewSignal(initUnlim)
	retriesSig := ui.NewSignal(initRetries)
	intervalSig := ui.NewSignal(float64(initInterval))
	maxWaitSig := ui.NewSignal(float64(initMaxWait))
	linearSig := ui.NewSignal(initLinear)

	ss := a.settingsSignals()
	firstSync := true
	ui.Watch(ss.RetryRev.Get, func(_, _ uint64) {
		if firstSync {
			firstSync = false
			return
		}
		unlim, rv, iv, mv, lin := retryRuleValues(a.retryRuleFor(kind))
		if unlimitedSig.Peek() != unlim {
			unlimitedSig.Set(unlim)
		}
		if retriesSig.Peek() != rv {
			retriesSig.Set(rv)
		}
		if intervalSig.Peek() != float64(iv) {
			intervalSig.Set(float64(iv))
		}
		if maxWaitSig.Peek() != float64(mv) {
			maxWaitSig.Set(float64(mv))
		}
		if linearSig.Peek() != lin {
			linearSig.Set(lin)
		}
	})

	showSpacing := ui.NewMemo(func() bool {
		return unlimitedSig.Get() || int(math.Round(retriesSig.Get())) > 0
	})

	ui.Column().Style(s.Width(s.Fill), s.Padding(0, 16, 14, 37), s.Gap(12)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.End), s.Gap(16)).Children(func() {
			retryLabeledField(m.SettingsRetryTimes(), func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.DynamicOn(unlimitedSig.Get, func(unlimited bool) {
						form.NumberField(form.NumberFieldSpec{
							Key:      keyPrefix + "-times",
							Label:    m.SettingsRetryTimes(),
							Value:    retriesSig,
							Empty:    unlimited,
							Disabled: unlimited,
							Min:      0,
							Max:      float64(llm.RetryMaxCount),
							Step:     1,
							Width:    76,
							Unit:     m.SettingsRetryTimesUnit(),
							OnChange: func(v float64) {
								n := int(math.Round(v))
								a.updateRetryRule(kind, func(r *llm.RetryRule) { r.Retries = llm.RetryInt(n) })
							},
						})
					})
					kit.SettingsSwitch(keyPrefix+"-unlimited", m.SettingsRetryUnlimited(), unlimitedSig, func(on bool) {
						a.updateRetryRule(kind, func(r *llm.RetryRule) {
							if on {
								r.Retries = nil
							} else {
								r.Retries = llm.RetryInt(10)
							}
						})
					})
					ui.Text(m.SettingsRetryUnlimited()).Style(s.FontSize(12), s.TextColor(inkMuted))
				})
			})

			ui.Show(showSpacing, func() {
				retryLabeledField(m.SettingsRetrySpacing(), func() {
					sel := form.Select(form.SelectSpec{
						Key:   keyPrefix + "-strategy",
						Label: m.SettingsRetrySpacing(),
						Value: func() string {
							if linearSig.Get() {
								return m.SettingsRetryGrowing()
							}
							return m.SettingsRetryFixed()
						},
						Width: 118,
					})
					sel.Menu(func(menu *ui.Menu) {
						lin := linearSig.Peek()
						menu.Item(m.SettingsRetryFixed()).Checked(!lin).OnClick(func() {
							a.updateRetryRule(kind, func(r *llm.RetryRule) { r.Strategy = llm.RetryStrategyFixed })
						})
						menu.Item(m.SettingsRetryGrowing()).Checked(lin).OnClick(func() {
							a.updateRetryRule(kind, func(r *llm.RetryRule) { r.Strategy = llm.RetryStrategyLinear })
						})
					})
				})

				ui.Column().Style(s.Gap(5)).Children(func() {
					ui.Text(func() string {
						if linearSig.Get() {
							return m.SettingsRetryFirstWait()
						}
						return m.SettingsRetryInterval()
					}).Style(s.FontSize(11.5), s.TextColor(inkMuted))
					form.NumberField(form.NumberFieldSpec{
						Key:   keyPrefix + "-interval",
						Label: m.SettingsRetryInterval(),
						Value: intervalSig,
						Min:   1,
						Max:   3600,
						Step:  1,
						Width: 74,
						Unit:  m.SettingsRetrySecUnit(),
						OnChange: func(v float64) {
							ms := int(math.Round(v)) * 1000
							a.updateRetryRule(kind, func(r *llm.RetryRule) {
								r.IntervalMs = ms
								if r.MaxIntervalMs < ms {
									r.MaxIntervalMs = ms
								}
							})
						},
					})
				})

				ui.Show(linearSig, func() {
					retryLabeledField(m.SettingsRetryMaxWait(), func() {
						form.NumberField(form.NumberFieldSpec{
							Key:   keyPrefix + "-maxwait",
							Label: m.SettingsRetryMaxWait(),
							Value: maxWaitSig,
							Min:   1,
							Max:   3600,
							Step:  1,
							Width: 74,
							Unit:  m.SettingsRetrySecUnit(),
							OnChange: func(v float64) {
								iv := intervalSig.Peek()
								if v < iv {
									v = iv
									maxWaitSig.Set(v)
								}
								ms := int(math.Round(v)) * 1000
								a.updateRetryRule(kind, func(r *llm.RetryRule) { r.MaxIntervalMs = ms })
							},
						})
					})
				})
			})
		})

		ui.Text(func() string {
			unlim := unlimitedSig.Get()
			retries := int(math.Round(retriesSig.Get()))
			iv := max(1, int(math.Round(intervalSig.Get())))
			mv := max(iv, int(math.Round(maxWaitSig.Get())))
			switch {
			case !unlim && retries == 0:
				return m.SettingsRetryFailFast()
			case linearSig.Get():
				return m.SettingsRetryGrowingDetail(iv, min(mv, iv*2), min(mv, iv*3), mv)
			default:
				return m.SettingsRetryFixedDetail()
			}
		}).Style(s.FontSize(11.5), s.LineHeight(1.45), s.TextColor(inkFaint))
	})
}

func retryLabeledField(label string, control func()) {
	inkMuted := theme.ColorOf(theme.Reader(), func(cur theme.Palette) s.Color { return cur.InkMuted })
	ui.Column().Style(s.Gap(5)).Children(func() {
		ui.Text(label).Style(s.FontSize(11.5), s.TextColor(inkMuted))
		control()
	})
}
