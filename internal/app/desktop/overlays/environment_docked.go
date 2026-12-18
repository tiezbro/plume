// environment_docked.go 负责宽屏停靠态环境卡片的细粒度分区订阅与实时布局渲染。
package overlays

import (
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
)

func (a *view) buildDockedEnvironmentCardLive(c *ui.Context, cp *state.ChatPane, envState *envview.State, envRt *envview.RuntimeState) {
	readSess := func() (string, *state.SessionView) {
		if cp != nil {
			if cp.SessionID != "" {
				return cp.SessionID, a.app.ViewForPane(cp)
			}
			if !cp.IsPrimary() || a.app.Composer.Panes.IsSplit() {
				return "", nil
			}
		}
		return a.app.CurrentID, a.app.CurrentView()
	}
	buildAllSections := func(sid string, sv *state.SessionView) (envview.Prefs, []envview.SectionSnapshot) {
		loc := ui.Untrack(c.Locale)
		m := locales.In(loc)
		host := a.environmentHostFor(m, sid, sv, envState, envRt, true)
		host.Mode = envview.ModeDocked
		ctx := a.environmentProviderCtx(loc, m, host, envState, envRt, true)
		reg := a.ensureEnvRegistry()
		secs := mergeEnvironmentSections(reg.BuildSections(ctx), a.pluginEnvironmentSections(m, host, ctx.ProjectID))
		return a.app.Prefs.EnvironmentCardPrefs(), secs
	}
	makeBand := func(
		sigFn func(sid, cwd string, sv *state.SessionView) uint64,
		filterFn func(prefs envview.Prefs, secs []envview.SectionSnapshot) []envview.SectionSnapshot,
		trackSession bool,
	) envview.CardBandSource {
		var lastSig uint64
		var lastSID string
		var lastVis bool
		var hasInit bool
		var cached []envview.SectionSnapshot
		return envview.CardBandSource{
			Key: func() envview.CardBandKey {
				sid, sv := readSess()
				cwd := a.app.SessionCWD(sid)
				sig := sigFn(sid, cwd, sv)
				bandSID := ""
				if trackSession {
					bandSID = sid
				}
				if !hasInit || sig != lastSig || bandSID != lastSID {
					hasInit, lastSig, lastSID = true, sig, bandSID
					cached = ui.Untrack(func() []envview.SectionSnapshot {
						if sid == "" || sv == nil {
							return nil
						}
						prefs, secs := buildAllSections(sid, sv)
						return filterFn(prefs, secs)
					})
					lastVis = len(cached) > 0
				}
				if !lastVis {
					return envview.CardBandKey{Sig: 0, HasVisible: false, SessionID: bandSID}
				}
				return envview.CardBandKey{Sig: sig, HasVisible: true, SessionID: bandSID}
			},
			Build: func() []envview.SectionSnapshot {
				return cached
			},
		}
	}
	win := a.app.WindowForPane(cp)
	envview.BuildCardLive(envState, envview.CardLiveSpec{
		Context: func() envview.ContextHost {
			_ = a.app.Signals.Watch(kit.DomainSettings)
			_ = win.OverlaySignals().EnvCardRev.Get()
			sid, _ := readSess()
			return envview.ContextHost{
				SessionID: sid,
				CWD:       a.app.SessionCWD(sid),
				Reduced:   a.app.ReduceMotion(),
				Prefs: func() envview.Prefs {
					_ = a.app.Signals.Watch(kit.DomainSettings)
					_ = win.OverlaySignals().EnvCardRev.Get()
					return a.app.Prefs.EnvironmentCardPrefs()
				},
				OnSavePrefs:     a.saveEnvironmentCardPrefs,
				Mode:            envview.ModeDocked,
				HasOpenSubMenu:  func() bool { return envRt.ScriptsMenuOpen || envRt.PluginsMenuOpen },
				OnCloseSubMenus: func() { envRt.CloseMenus() },
			}
		},
		MaxAvailHeight: func() float32 {
			_ = a.app.Signals.Watch(kit.DomainLayout)
			_ = envState.Version()
			sh := float32(0)
			if cp != nil {
				sh = max(cp.StageH, cp.PaneRect.H)
			}
			if sh <= 0 {
				sh = a.app.ChatSplit.StageH
			}
			if sh <= 0 {
				return 0
			}
			avail := sh - 24
			if envState.IsRightPlanDocked() && envState.RightPlanHeight > 0 {
				avail = max(float32(180), avail-envState.RightPlanHeight-12)
			}
			return max(float32(140), avail)
		},
		Quick: makeBand(func(_, cwd string, _ *state.SessionView) uint64 {
			return a.watchEnvBandQuickSig(c, win, cwd, envRt)
		}, func(prefs envview.Prefs, secs []envview.SectionSnapshot) []envview.SectionSnapshot {
			var out []envview.SectionSnapshot
			for _, sec := range envview.VisibleSectionsByPlace(prefs, secs, envview.PlaceHead) {
				if sec.Order < 0 {
					out = append(out, sec)
				}
			}
			return out
		}, false),
		Head: makeBand(func(sid, cwd string, _ *state.SessionView) uint64 {
			return a.watchEnvBandHeadSig(c, win, sid, cwd, envState, envRt)
		}, func(prefs envview.Prefs, secs []envview.SectionSnapshot) []envview.SectionSnapshot {
			var out []envview.SectionSnapshot
			for _, sec := range envview.VisibleSectionsByPlace(prefs, secs, envview.PlaceHead) {
				if sec.Order >= 0 {
					out = append(out, sec)
				}
			}
			return out
		}, false),
		VCS: makeBand(func(_, cwd string, _ *state.SessionView) uint64 {
			return a.watchEnvBandVCSSig(c, win, cwd, envState)
		}, func(prefs envview.Prefs, secs []envview.SectionSnapshot) []envview.SectionSnapshot {
			return envview.VisibleSectionsByPlace(prefs, secs, envview.PlaceVCS)
		}, false),
		Body: makeBand(func(sid, _ string, sv *state.SessionView) uint64 {
			return a.watchEnvBandBodySig(c, win, sid, sv, envState, envRt)
		}, func(prefs envview.Prefs, secs []envview.SectionSnapshot) []envview.SectionSnapshot {
			bg := envview.VisibleSectionsByPlace(prefs, secs, envview.PlaceBackground)
			out := envview.VisibleSectionsByPlace(prefs, secs, envview.PlaceOutput)
			return append(bg, out...)
		}, true),
		Foot: makeBand(func(_, _ string, sv *state.SessionView) uint64 {
			return a.watchEnvBandFootSig(c, win, sv)
		}, func(prefs envview.Prefs, secs []envview.SectionSnapshot) []envview.SectionSnapshot {
			return envview.VisibleSectionsByPlace(prefs, secs, envview.PlaceFoot)
		}, true),
	})
}
