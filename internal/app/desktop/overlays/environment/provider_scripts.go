// provider_scripts.go 实现环境卡片页头「项目脚本」（scripts）分节提供器：
// 支持未配置、停止待运行（分体主按钮+下拉菜单）、运行中+端口三态入口与独立脚本下拉 Popover，且不点亮 attention。
package registry

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/environment"
	"plume/internal/core/workspace/project/scripts"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/molecules/table"
	"plume/internal/ui/tokens/theme"
)

type scriptsProvider struct{}

// NewScriptsProvider 返回环境卡片页头「项目脚本」分节提供器（PlaceHead, Order 10）。
func NewScriptsProvider() SectionProvider { return scriptsProvider{} }

func (scriptsProvider) ID() environment.SectionID { return SectionScripts }
func (scriptsProvider) Place() environment.Place  { return environment.PlaceHead }
func (scriptsProvider) Order() int                { return 10 }
func (scriptsProvider) Title(ctx ProviderContext) string {
	return ctx.Messages.EnvRegSectionScripts()
}

// Attention 始终返回空字符串：项目脚本（含运行中 dev server）不点亮顶栏 attention。
func (scriptsProvider) Attention(ProviderContext) string { return "" }

func (scriptsProvider) Build(ctx ProviderContext) environment.SectionSnapshot {
	snap := environment.SectionSnapshot{
		ID:    SectionScripts,
		Place: environment.PlaceHead,
		Order: 10,
		Label: ctx.Messages.EnvRegSectionScripts(),
	}
	if !ctx.Host.HasProject && strings.TrimSpace(ctx.ProjectID) == "" {
		return snap
	}
	snap.HasContent = true
	snap.Running = ctx.RunningScript != nil
	snap.ItemCount = len(ctx.Scripts)
	snap.Render = func() {
		renderScriptsEntry(ctx)
	}
	return snap
}

func resolvePrimaryScript(ctx ProviderContext) (scripts.ProjectScript, bool) {
	if ctx.PrimaryScript != nil {
		return *ctx.PrimaryScript, true
	}
	for _, s := range ctx.Scripts {
		if !s.RunOnWorktreeCreate {
			return s, true
		}
	}
	if len(ctx.Scripts) > 0 {
		return ctx.Scripts[0], true
	}
	return scripts.ProjectScript{}, false
}

func renderScriptsEntry(ctx ProviderContext) {
	ic := ctx.icons()
	rt := ctx.Runtime
	var openFunc func() bool
	var anchor *ui.Element
	if rt != nil {
		anchor = &rt.ScriptsAnchor
		openFunc = func() bool {
			_ = rt.Version()
			return rt.ScriptsMenuOpen
		}
	}
	toggleMenu := func() {
		if ctx.EnvState != nil {
			ctx.EnvState.CloseMenus()
		}
		if rt != nil {
			rt.ScriptsMenuOpen = !rt.ScriptsMenuOpen
			rt.Touch()
		}
	}

	// 态 1：运行中 + 端口（优先展示当前运行的项目脚本、端口签点击经 URLOpener 打开、悬停单条停止）。
	if ctx.RunningScript != nil {
		run := *ctx.RunningScript
		fact := ""
		tip := run.Name
		var onClick func()
		if run.Port > 0 {
			fact = fmt.Sprintf(":%d", run.Port)
		}
		targetURL := strings.TrimSpace(run.URL)
		if targetURL == "" && run.Port > 0 {
			targetURL = fmt.Sprintf("http://127.0.0.1:%d/", run.Port)
		}
		if targetURL != "" {
			tip = ctx.Messages.EnvRegOpenPortTip(targetURL)
			onClick = func() { ctx.openURL(targetURL) }
		} else if run.JobID != "" && ctx.Jobs.OnOpen != nil {
			sid := ctx.Host.SessionID
			jid := run.JobID
			onClick = func() { ctx.Jobs.OnOpen(sid, jid) }
		}
		var onStop func()
		actionLabel := ""
		if ctx.OnStopScript != nil {
			onStop = func() { ctx.OnStopScript(run) }
			actionLabel = locales.EnvRegStopAction()
		}
		table.EnvironmentRow(table.EnvironmentRowSpec{
			Key:            "env-scripts-running",
			Icon:           ic.Terminal,
			Title:          run.Name,
			Fact:           fact,
			Running:        true,
			RingColor:      environment.CardSurfaceColor(theme.Peek()),
			Tip:            tip,
			OnClick:        onClick,
			ActionLabel:    actionLabel,
			ActionDisabled: rt != nil && rt.BusyScriptID == run.ScriptID && run.ScriptID != "",
			OnAction:       onStop,
			Open:           openFunc,
			MenuLabel:      ctx.Messages.EnvRegScriptActions(),
			Anchor:         anchor,
			OnMenuClick:    toggleMenu,
		})
		return
	}

	// 态 2：已配置（停止态）——左半一键运行主脚本，右半下拉菜单列出全部脚本/编辑/待导入/添加。
	if primary, ok := resolvePrimaryScript(ctx); ok {
		prim := primary
		table.EnvironmentSplitRow(table.EnvironmentSplitRowSpec{
			Key:       "env-scripts-split",
			Icon:      ic.ScriptIcon(prim.Icon),
			Title:     prim.Name,
			Tip:       ctx.Messages.EnvRegRunScriptTip(prim.Name),
			AriaLabel: ctx.Messages.EnvRegSectionScripts(),
			MenuLabel: ctx.Messages.EnvRegScriptActions(),
			Open:      openFunc,
			Anchor:    anchor,
			OnClick: func() {
				if rt != nil {
					rt.ScriptsMenuOpen = false
					rt.Touch()
				}
				if ctx.OnRunScript != nil {
					ctx.OnRunScript(prim)
				}
			},
			OnMenuClick: toggleMenu,
		})
		return
	}

	// 态 3a：未配置但仓库 .plume/scripts.json 有可导入项——整行下拉按钮。
	if len(ctx.ImportableScripts) > 0 {
		table.EnvironmentSplitRow(table.EnvironmentSplitRowSpec{
			Key:         "env-scripts-import-entry",
			Icon:        ic.Configure,
			Title:       locales.EnvRegSectionScripts(),
			AriaLabel:   ctx.Messages.EnvRegSectionScripts(),
			MenuLabel:   ctx.Messages.EnvRegScriptActions(),
			Open:        openFunc,
			Anchor:      anchor,
			OnMenuClick: toggleMenu,
		})
		return
	}

	// 态 3b：未配置且无可导入项——整行「添加项目脚本」入口。
	table.EnvironmentRow(table.EnvironmentRowSpec{
		Key:   "env-scripts-empty-add",
		Icon:  ic.Add,
		Title: locales.EnvRegAddProjectScript(),
		OnClick: func() {
			if ctx.OnAddScript != nil {
				ctx.OnAddScript()
			}
		},
	})
}

func buildScriptsMenuPopover(ctx ProviderContext) {
	rt := ctx.Runtime
	if rt == nil {
		return
	}
	ic := ctx.icons()
	overlay.Popover(overlay.PopoverSpec{
		Key:       "env-scripts-popover",
		Anchor:    rt.ScriptsAnchor,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignStart,
		Width:     overlay.PopoverWidthDefault,
		WidthMode: overlay.WidthMatchAnchor,
		MaxHeight: overlay.PopoverMaxHeight,
		Surface:   overlay.SurfaceMenu,
		Role:      ui.RoleMenu,
		Label:     locales.EnvRegScriptActions,
		OnClose: func() {
			rt.ScriptsMenuOpen = false
			rt.Touch()
		},
		Body: func(ui.Element) {
			for i, raw := range ctx.Scripts {
				sc := raw
				renderScriptMenuRow(fmt.Sprintf("env-script-item-%d-%s", i, sc.ID), sc, ctx)
			}
			if len(ctx.ImportableScripts) > 0 {
				if len(ctx.Scripts) > 0 {
					overlay.MenuSeparator()
				}
				overlay.MenuSection("env-scripts-repo-head", locales.EnvRegFromRepoFile(), theme.Space4)
				for i, raw := range ctx.ImportableScripts {
					cand := raw
					overlay.MenuItem(overlay.MenuItemSpec{
						Key:          fmt.Sprintf("env-script-import-%d", i),
						Title:        cand.Name,
						Icon:         ic.ScriptIcon(cand.Icon),
						IconSize:     14,
						TrailingIcon: ic.Import,
						Tooltip:      locales.EnvRegImportLabel(cand.Name),
						OnClick: func() {
							rt.ScriptsMenuOpen = false
							rt.Touch()
							if ctx.OnImportScript != nil {
								ctx.OnImportScript(cand)
							}
						},
					})
				}
			}
			if len(ctx.Scripts) > 0 || len(ctx.ImportableScripts) > 0 {
				overlay.MenuSeparator()
			}
			overlay.MenuItem(overlay.MenuItemSpec{
				Key:      "env-script-add",
				Title:    locales.EnvRegAddScript(),
				Icon:     ic.Add,
				IconSize: 14,
				OnClick: func() {
					rt.ScriptsMenuOpen = false
					rt.Touch()
					if ctx.OnAddScript != nil {
						ctx.OnAddScript()
					}
				},
			})
		},
	})
}

func renderScriptMenuRow(key string, sc scripts.ProjectScript, ctx ProviderContext) {
	controlCursor := theme.ControlCursor()

	r := theme.Reader()
	ic := ctx.icons()
	rt := ctx.Runtime
	row := ui.Row().Key(key).Style(
		s.Width(s.Fill),
		s.Height(overlay.PopoverMenuRowH),
		s.Align(s.Center),
		s.Padding(0, theme.Space4, 0, 0),
		s.Background(s.Transparent),
		s.Radius(overlay.PopoverRowRadius()),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
		}),
	)
	row.Children(func() {
		runBtn := primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: key + "-run", Label: func() string { return sc.Name },
			Tone: primitive.ToneBare, Radius: primitive.RadiusNone,
		}).Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Height(s.Fill),
			s.Padding(0, theme.Space8),
			s.Align(s.Center),
			s.Cursor(controlCursor),
		).Role(ui.RoleMenuItem).Label(sc.Name)
		runBtn.OnClick(func() {
			if rt != nil {
				rt.ScriptsMenuOpen = false
				rt.Touch()
			}
			if ctx.OnRunScript != nil {
				ctx.OnRunScript(sc)
			}
		})
		runBtn.Children(func() {
			isRunning := ctx.RunningScript != nil && ctx.RunningScript.ScriptID == sc.ID && sc.ID != ""
			ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(ic.ScriptIcon(sc.Icon)).Style(s.Width(14), s.Height(14), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })), s.NoShrink(true))
				ui.Text(sc.Name).Style(
					s.FontSize(theme.FontTitle),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })),
					s.SingleLine(true),
					s.Grow(1),
					s.MinWidth(0),
				)
				if isRunning {
					ui.Box().Style(
						s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
						s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })),
					)
				}
			})
		})
		if ctx.OnEditScript != nil {
			action.IconButton(action.IconSpec{
				Key:      key + "-edit",
				Icon:     ic.Edit,
				Label:    func() string { return locales.EnvRegEditScriptLabel(sc.Name) },
				Tooltip:  func() string { return locales.EnvRegEditScriptLabel(sc.Name) },
				Size:     22,
				IconSize: 12,
				Radius:   r.Peek().RSM,
				Tone:     action.IconToneMuted,
				OnClick: func() {
					if rt != nil {
						rt.ScriptsMenuOpen = false
						rt.Touch()
					}
					ctx.OnEditScript(sc)
				},
			})
		}
	})
}
