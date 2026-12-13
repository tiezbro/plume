// panel_view.go 渲染右侧面板外框、窗格路由、会话默认宽度计算与激活标签响应式切换。
package frame

import (
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/panel/files"
	"plume/internal/app/panel/git"
	"plume/internal/app/panel/plan"
	"plume/internal/app/panel/preview"
	"plume/internal/app/panel/terminal"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

type panelPaneIdentity struct {
	open       bool
	tabID      int
	kind       state.PanelTabKind
	pluginOK   bool
	diagSID    string
	startSID   string
	startCWD   string
	catalogSig string
}

type panelShellMode struct {
	collapsed bool
	compact   bool
}

type panelLiveMetrics struct {
	innerPanelW, panelProgress, maxProgress, toggleRightPad float32
	fullInnerW, width, bodyW                                float32
	fullyMaximized, maxMoving, collapsed, compact           bool
}

// buildPanelLive 按响应式几何源渲染右侧并排面板：常规展开与拖拽改宽期间壳层与正文子树零重建，
// 仅通过响应式样式实时同步宽度、边框透明度与淡隐遮罩，并冻结终端/大文件重排至松手提交。
func (a *view) buildPanelLive(live PanelLiveLayout) {
	pal := theme.Reader()
	shellBg := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Shell })
	lineFloat := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineFloat })
	readF := func(fn func() float32) float32 {
		if fn != nil {
			return fn()
		}
		return 0
	}
	readB := func(fn func() bool) bool {
		return fn != nil && fn()
	}
	metricsMemo := ui.NewMemo(func() panelLiveMetrics {
		_ = a.Signals.Watch(kit.DomainPanel)
		innerW := readF(live.InnerPanelW)
		pp := readF(live.PanelProgress)
		mp := readF(live.MaxProgress)
		trp := readF(live.ToggleRightPad)
		fullInnerW := kit.SplitShellWidth(innerW, 1)
		width := kit.SplitShellWidth(innerW, pp)
		fullyMax := mp >= 1 && pp >= 1 && a.Panels.PanelOpen && a.Panels.PanelHeader.Maximized
		maxMoving := mp > 0 && !fullyMax
		collapsed := !fullyMax && width < 0.5 && !a.Panels.PanelOpen
		bodyW := max(float32(0), fullInnerW-1)
		if fullyMax {
			bodyW = max(float32(0), fullInnerW)
		}
		return panelLiveMetrics{
			innerPanelW: innerW, panelProgress: pp, maxProgress: mp, toggleRightPad: trp,
			fullInnerW: fullInnerW, width: width, bodyW: bodyW,
			fullyMaximized: fullyMax, maxMoving: maxMoving, collapsed: collapsed, compact: readB(live.Compact),
		}
	})
	modeMemo := ui.NewMemo(func() panelShellMode {
		m := metricsMemo.Get()
		return panelShellMode{collapsed: m.collapsed, compact: m.compact}
	})

	ui.DynamicOn(modeMemo.Get, func(mode panelShellMode) {
		a.pruneDisabledPluginTabs(false)
		if mode.collapsed {
			a.Panels.PanelLastBodyW = 0
			ui.Box().Key("panel-shell").Ref(&a.Panels.PanelHandle).Style(
				s.Width(0), s.NoShrink(true), s.Height(s.Fill), s.Overflow(s.Clip),
			)
			return
		}
		shellAttrs := []s.Attr{
			s.Height(s.Fill), s.Align(s.Stretch), s.Background(shellBg), s.Overflow(s.Clip),
			s.Width(func() s.Length { return s.Px(metricsMemo.Get().width) }), s.NoShrink(true),
			s.Dynamic(func() s.Attr {
				if metricsMemo.Get().fullyMaximized {
					return s.BorderWidth(0)
				}
				return s.BorderWidth(0, 0, 0, 1)
			}),
			s.BorderColor(func() s.Color { return pal.Get().LineFloat.Alpha(max(float32(0), 1-metricsMemo.Get().maxProgress)) }),
		}
		shell := ui.Row().Key("panel-shell").Ref(&a.Panels.PanelHandle).Style(shellAttrs...)
		shellSize := shell.Size()
		layoutRev := a.Signals.Signal(kit.DomainLayout)
		ui.Effect(func() {
			_ = shellSize.Get()
			_ = layoutRev.Get()
			m := metricsMemo.Get()
			dragging := a.Panels.PanelResizer.IsDragging() || a.SidebarResizer.IsDragging()
			if shell.Valid() {
				if boundsW := shell.Bounds().W; boundsW > 0 && !dragging && !m.maxMoving {
					if m.fullyMaximized {
						a.Panels.PanelLastBodyW = boundsW
					} else {
						a.Panels.PanelLastBodyW = max(float32(0), boundsW-1)
					}
				}
			} else if !dragging && !m.maxMoving {
				a.Panels.PanelLastBodyW = m.bodyW
			}
			if m.panelProgress >= 1 && !m.maxMoving && a.Panels.PanelOpen && a.host.pendingTermFocusID != 0 {
				if tab := a.ActivePanelTab(); tab != nil && tab.Id == a.host.pendingTermFocusID && tab.Kind == state.PanelTerminal && tab.Term != nil {
					a.host.pendingTermFocusID = 0
					t := tab
					if c := currentUIContext(); c != nil {
						c.Post(func() {
							if t.Handle.Valid() {
								t.Handle.Focus()
							}
						})
					} else if t.Handle.Valid() {
						t.Handle.Focus()
					}
				}
			}
		})

		bodyWFn := func() float32 {
			m := metricsMemo.Get()
			// 插件聊天窗格按当前宽度布置输入框与发送按钮，冻结会裁掉原内容和交互区。
			if tab := a.ActivePanelTab(); tab != nil && !isBuiltinPanelKind(tab.Kind) {
				return m.bodyW
			}
			if m.maxMoving && a.Panels.PanelLastBodyW > 0 {
				return a.Panels.PanelLastBodyW
			}
			return m.bodyW
		}
		frozenTermWFn := func() float32 {
			m := metricsMemo.Get()
			if !m.fullyMaximized && m.maxMoving {
				return a.Panels.PanelLastBodyW
			}
			return 0
		}
		animatingFn := func() bool {
			m := metricsMemo.Get()
			return m.panelProgress < 1 || m.maxMoving
		}

		shell.Children(func() {
			body := ui.Column().Key("panel-body").Style(
				s.Height(s.Fill), s.Background(shellBg),
				s.Width(func() s.Length { return s.Px(metricsMemo.Get().bodyW) }), s.NoShrink(true),
			).IgnoreInput(func() bool {
				_ = a.Signals.Watch(kit.DomainPanel)
				return !a.Panels.PanelOpen
			})
			body.DrawOver(func(painter *ui.Painter, r ui.Rect) {
				if pp := metricsMemo.Peek().panelProgress; pp < 0.999 {
					painter.Fill(r, pal.Peek().Shell.Alpha(1-pp), 0)
				}
			})
			firstProg := true
			ui.Watch(func() float32 { return metricsMemo.Get().panelProgress }, func(_, _ float32) {
				if firstProg {
					firstProg = false
					return
				}
				body.Repaint()
			})
			theme.RepaintOn(body, pal)
			body.Children(func() {
				if live.InCardHeader {
					topRow := ui.Row().Key("panel-top-row").Style(
						s.Height(kit.MainToolbarHeight), s.NoShrink(true), s.Width(s.Fill),
						s.Align(s.Stretch), s.Overflow(s.Clip),
						s.BorderWidth(0, 0, 1, 0), s.BorderColor(lineFloat),
					)
					topRow.Children(func() {

						ui.Row().Key("panel-top-clip").Style(
							s.Width(func() s.Length {
								m := metricsMemo.Get()
								return s.Px(max(float32(0), max(float32(0), m.width-1)-m.toggleRightPad))
							}),
							s.NoShrink(true), s.Height(s.Fill), s.Align(s.Stretch), s.Overflow(s.Clip),
						).Children(func() {
							ui.Row().Key("panel-top-inner").Style(
								s.Width(func() s.Length {
									m := metricsMemo.Get()
									return s.Px(max(float32(0), m.bodyW-m.toggleRightPad))
								}),
								s.NoShrink(true), s.Height(s.Fill), s.Align(s.Center), s.Padding(0, 0, 0, 10),
							).Children(func() {
								a.buildPanelHeaderControls(mode.compact, true, animatingFn)
							})
						})
					})
				}
				ui.Column().Key("panel-content").Style(
					s.Grow(1), s.MinHeight(0), s.NoShrink(true),
					s.Width(func() s.Length { return s.Px(bodyWFn()) }),
				).Children(func() { a.buildPanelPane(bodyWFn, frozenTermWFn) })
			})
		})
	})
}

// defaultSessionPanelWidth 基于与侧栏开合/拖拽无关的窗口基准宽计算未拖过宽度时的默认面板宽：
// 宽窗（>= CompactWindowWidth）按默认侧栏宽折算参考工作区，避免收起或拖动侧栏时右侧面板跳宽；
// 窄窗（无常驻侧栏）直接按窗口净宽计算。
func defaultSessionPanelWidth(windowWidth float32, splitActive bool) float32 {
	if windowWidth <= 0 {
		return kit.PanelDefaultWidth
	}
	var refAvail float32
	if windowWidth < kit.CompactWindowWidth {
		refAvail = max(float32(0), windowWidth-2*kit.CardInset)
	} else {
		refAvail = max(float32(0), windowWidth-kit.SidebarDefaultWidth-kit.CardInset)
	}
	if refAvail <= 0 {
		return kit.PanelDefaultWidth
	}
	if splitActive {
		return min(kit.PanelDefaultWidth, float32(math.Round(float64(refAvail*splitPanelDefaultShare))))
	}
	return float32(math.Round(float64(refAvail * paneDefaultShare)))
}

// sessionPanelPreferredWidth 严格按当前会话解析面板宽度，不再读写全局 Prefs.PanelWidth 互相覆盖；
// 已建会话未拖过宽度时按窗口基准宽取单屏 40% / 双分屏 30%（上限 420px）；空白页（sid == ""）沿用 Prefs.PanelWidth。
func (a *view) sessionPanelPreferredWidth(sid string, windowWidth float32, splitActive bool) float32 {
	minW := kit.PanelMinWidth
	if splitActive {
		minW = splitPanelMinWidth
	}
	if sid == "" {
		if a.Prefs.PanelWidth > 0 {
			return max(a.Prefs.PanelWidth, minW)
		}
		return kit.PanelDefaultWidth
	}
	if a.Panels.SessionPanels != nil {
		if st := a.Panels.SessionPanels[sid]; st != nil && st.Width > 0 {
			return max(st.Width, minW)
		}
	}
	if a.Prefs.PanelSessions != nil {
		if saved, ok := a.Prefs.PanelSessions[sid]; ok && saved.Width > 0 {
			return max(saved.Width, minW)
		}
	}
	return defaultSessionPanelWidth(windowWidth, splitActive)
}

func (a *view) ensureSessionPanelWidthSlot(sid string) *state.SessionPanelState {
	st := a.EnsureSessionPanel(sid)
	if st.VerticalShare <= 0 {
		st.VerticalShare = paneDefaultShare
	}
	return st
}

func (a *view) startCatalogSignature(sid string) string {
	entries := a.availablePanelCatalog(sid, locales.In(currentLocale()))
	var sb strings.Builder
	for i, e := range entries {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(string(e.kind))
	}
	return sb.String()
}

func (a *view) buildPanelPane(bodyW, frozenTermW func() float32) {
	ui.DynamicOn(func() panelPaneIdentity {
		_ = a.Signals.Watch(kit.DomainPanel)
		_ = a.Signals.Watch(kit.DomainPlugins)
		a.pruneDisabledPluginTabs(false)
		tab := a.ActivePanelTab()
		if tab == nil {
			if !a.Panels.PanelOpen {
				return panelPaneIdentity{open: false}
			}
			sid := a.currentPanelSessionID()
			return panelPaneIdentity{
				open:       true,
				kind:       state.PanelStart,
				startSID:   sid,
				startCWD:   a.SessionCWD(sid),
				catalogSig: a.startCatalogSignature(sid),
			}
		}
		id := panelPaneIdentity{
			open:     a.Panels.PanelOpen,
			tabID:    tab.Id,
			kind:     tab.Kind,
			pluginOK: true,
		}
		switch tab.Kind {
		case state.PanelStart:
			sid := a.currentPanelSessionID()
			id.startSID = sid
			id.startCWD = a.SessionCWD(sid)
			id.catalogSig = a.startCatalogSignature(sid)
		case state.PanelTasks:
			id.diagSID = a.CurrentID
		case state.PanelTrace:
			id.diagSID = a.traceSessionID()
		default:
			if !isBuiltinPanelKind(tab.Kind) {
				id.pluginOK = a.RT != nil && a.RT.Ext != nil && a.RT.Ext.Plugins != nil && a.RT.Ext.Plugins.PanelTabContributorFor(string(tab.Kind), locales.Messages{}) != nil
			}
		}
		return id
	}, func(id panelPaneIdentity) {
		if !id.open && id.tabID == 0 {
			ui.Box().Key("panel-empty").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
			return
		}
		tab := a.ActivePanelTab()
		if tab == nil {
			if !a.Panels.PanelOpen {
				ui.Box().Key("panel-empty").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
				return
			}
			a.buildPanelStartPane(nil)
			return
		}
		a.buildSinglePanelTabContent(tab, bodyW, frozenTermW)
	})
}

func (a *view) buildSinglePanelTabContent(tab *state.PanelTab, bodyW, frozenTermW func() float32) {
	switch tab.Kind {
	case state.PanelStart:
		a.buildPanelStartPane(tab)
	case state.PanelFiles:
		files.BuildFilesPane(a.App, a.host.Files, tab)
	case state.PanelPreview:
		preview.BuildPreviewPane(a.App, a.host.Preview, tab)
	case state.PanelGit:
		git.BuildGitPane(a.App, a.host.Git, tab)
	case state.PanelReview:
		preview.BuildReviewPane(a.App, a.host.Preview, tab)
	case state.PanelPlan:
		plan.BuildPlanPane(a.App, a.host.Plan, tab)
	case state.PanelTasks:
		a.buildTasksPane()
	case state.PanelTrace:
		a.buildTracePane(bodyW)
	case state.PanelTerminal, "":
		a.ensureTerminalToggleWiring()
		terminal.BuildTerminalPaneLive(a.App, a.host.Terminal, tab, frozenTermW)
	default:
		a.buildPluginPanelTabContent(tab, bodyW)
	}
}
