// page.go 渲染「设置 › 钩子」主页面壳层：标题栏与运行记录入口、顶部全局/项目作用域切换与项目下拉、
// 待审核指纹计数提示条、错误横幅与空态卡片，并组合 9 大生命周期事件分组列表。
package hooks

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	corehooks "plume/internal/core/agent/runtime/hooks"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/theme"
)

// BuildPage 渲染「设置 › 钩子」管理页主体内容（浮层与模态弹窗由 BuildOverlays 挂载）。
func BuildPage(st *State, host Host) {
	if st == nil {
		return
	}
	loadInitial(st, host)
	if proj := selectedProject(st, host.Projects); st.Scope == ScopeProject && proj != nil && st.SelectedProjectID == "" {
		st.SelectedProjectID = proj.ID
	}
	st.ensureSignals()

	ic := host.Icons.Resolve()

	ui.Column().Key("hooks-settings-page").Style(s.Width(s.Fill), s.Gap(theme.Space16)).Children(func() {
		buildHeader(host, ic)
		buildScopeBar(st, host, ic)
		feedback.Banner(feedback.BannerSpec{
			Key:    "hooks-engine-boundary-banner",
			Tone:   feedback.BannerInfo,
			Icon:   ic.Info,
			Title:  locales.HooksBoundaryBannerTitle,
			Detail: locales.HooksBoundaryBannerDetail,
		})

		ui.DynamicOn(st.pageRev.Get, func(uint64) {
			grouped := entriesByEvent(st)
			totalCount := 0
			for _, items := range grouped {
				totalCount += len(items)
			}

			// 项目作用域待审核指纹数提示条
			if st.Scope == ScopeProject && len(st.Inspection.Pending) > 0 {
				feedback.Banner(feedback.BannerSpec{
					Key:    "hooks-pending-banner",
					Tone:   feedback.BannerWarning,
					Icon:   ic.Shield,
					Title:  func() string { return locales.HooksPendingBannerTitle(len(st.Inspection.Pending)) },
					Detail: locales.HooksPendingBannerDetail,
				})
			}

			if st.LoadError != "" {
				feedback.Banner(feedback.BannerSpec{
					Key:    "hooks-load-error-banner",
					Tone:   feedback.BannerDanger,
					Icon:   ic.Alert,
					Title:  locales.HooksLoadErrorTitle,
					Detail: func() string { return st.LoadError },
				})
			}

			if st.ActionError != "" {
				feedback.Banner(feedback.BannerSpec{
					Key:    "hooks-action-error-banner",
					Tone:   feedback.BannerDanger,
					Icon:   ic.Alert,
					Detail: func() string { return st.ActionError },
				})
			}

			if totalCount == 0 {
				buildEmptyCard(st, ic)
			}

			buildEventGroups(st, host, grouped, ic)
		})
	})
}

func buildHeader(host Host, ic Icons) {
	table.PageHeader(table.PageHeaderSpec{
		Key:      "hooks-header",
		Icon:     ic.Hook,
		Title:    locales.HooksTitle,
		Subtitle: locales.HooksSubtitle,
		Actions: func() {
			recordsLabel := locales.HooksViewRecords
			if host.RecentRecordsCount > 0 {
				cnt := host.RecentRecordsCount
				recordsLabel = func() string { return fmt.Sprintf("%s · %d", locales.HooksViewRecords(), cnt) }
			}
			action.Button(action.ButtonSpec{
				Key:      "hooks-view-records-btn",
				Label:    recordsLabel,
				Icon:     ic.History,
				Tone:     action.ToneOutline,
				Size:     action.SizeMD,
				Disabled: func() bool { return host.OnViewRecords == nil },
				OnClick: func() {
					if host.OnViewRecords != nil {
						host.OnViewRecords()
					}
				},
			})
		},
	})
}

func buildScopeBar(st *State, host Host, ic Icons) {
	ui.Row().Key("hooks-scope-bar").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8), s.Wrap(true)).Children(func() {
		form.SegmentedOptions("hooks-scope-seg", st.scopeSegSig, []form.SegmentedOption{
			{Label: locales.HooksScopeGlobal},
			{Label: locales.HooksScopeProject},
		}, false, func(scopeIdx int) {
			if scopeIdx == 1 {
				if proj := selectedProject(st, host.Projects); proj != nil {
					st.SelectProject(proj.ID)
					Reload(st, host)
				} else {
					st.scopeSegSig.Set(0)
					st.ActionError = locales.HooksNoProjectsHint()
					st.notifyPage()
				}
				return
			}
			st.SelectGlobal()
			Reload(st, host)
		})

		ui.Show(func() bool { return st.scopeSegSig.Get() == 1 && len(host.Projects) > 0 }, func() {
			form.Select(form.SelectSpec{
				Key:   "hooks-project-select",
				Label: locales.HooksProjectsGroup(),
				Value: func() string {
					_ = st.pageRev.Get()
					if proj := selectedProject(st, host.Projects); proj != nil {
						return proj.Name
					}
					return ""
				},
				Width: 220,
				Open:  st.projectMenuSig.Get,
				Ref:   &st.ProjectAnchor,
				OnClick: func() {
					st.setProjectMenuOpen(!st.ProjectMenuOpen)
				},
			})
		})

		ui.Spacer()

		ui.DynamicOn(st.showAllSig.Get, func(showAll bool) {
			filterLabel := locales.HooksShowConfiguredOnly
			if !showAll {
				filterLabel = locales.HooksShowAllEvents
			}
			action.Button(action.ButtonSpec{
				Key:   "hooks-filter-events-btn",
				Label: filterLabel,
				Tone:  action.ToneGhost,
				Size:  action.SizeSM,
				OnClick: func() {
					st.ShowAllEvents = !st.ShowAllEvents
					st.showAllSig.Set(st.ShowAllEvents)
					st.notifyPage()
				},
			})
		})

		action.IconButton(action.IconSpec{
			Key:      "hooks-refresh-btn",
			Icon:     ic.Refresh,
			Label:    locales.HooksRefresh,
			Tooltip:  locales.HooksRefresh,
			Size:     theme.HeightMD,
			IconSize: 13.5,
			Tone:     action.IconToneMuted,
			OnClick: func() {
				st.ActionError = ""
				Reload(st, host)
			},
		})
		action.Button(action.ButtonSpec{
			Key:   "hooks-add-btn",
			Label: locales.HooksAddHook,
			Icon:  ic.Add,
			Tone:  action.TonePrimary,
			Size:  action.SizeSM,
			OnClick: func() {
				st.openEditorCreate(corehooks.EventPreToolUse)
			},
		})
	})
}

func buildEmptyCard(st *State, ic Icons) {
	r := theme.Reader()
	title, detail := locales.HooksEmptyGlobalTitle, locales.HooksEmptyGlobalDetail
	if st.Scope == ScopeProject {
		title, detail = locales.HooksEmptyProjectTitle, locales.HooksEmptyProjectDetail
	}
	ui.Column().Key("hooks-empty-card").Style(
		s.Width(s.Fill), s.Padding(theme.Space20, theme.Space16),
		s.BorderWidth(1), s.Align(s.Center), s.Gap(theme.Space8),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft), theme.CardShadowAttr(cur.DarkMix))
		}),
	).Children(func() {
		ui.Text(title).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })))
		ui.Text(detail).Style(
			s.FontSize(theme.FontCaption),
			s.LineHeight(1.45),
			s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
			s.TextAlign(s.Center),
		)
		action.Button(action.ButtonSpec{
			Key:   "hooks-empty-add-btn",
			Label: locales.HooksAddHook,
			Icon:  ic.Add,
			Tone:  action.TonePrimary,
			Size:  action.SizeMD,
			OnClick: func() {
				st.openEditorCreate(corehooks.EventPreToolUse)
			},
		})
	})
}
