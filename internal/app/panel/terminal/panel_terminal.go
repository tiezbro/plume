// panel_terminal.go 负责内嵌 PTY 终端的启动、重启、命令执行、工作区同步与视图渲染。
package terminal

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/infra/platform"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func currentUIContext() (c *ui.Context) {
	defer func() { _ = recover() }()
	return ui.Current()
}

func (a *view) focusElementDeferred(ref *ui.Element) {
	if ref == nil {
		return
	}
	focus := func() {
		if ref.Valid() {
			ref.Focus()
		}
	}
	if c := currentUIContext(); c != nil {
		c.Post(focus)
		return
	}
	if a.rt != nil && a.rt.HasDispatch() {
		a.rt.Dispatch(focus)
		return
	}
	focus()
}

func (a *view) restartTerminalTab(tab *state.PanelTab) {
	a.stopTerminal(tab)
	a.startTerminal(tab)
	a.signals.Notify(kit.DomainPanel)
	if tab.Term != nil {
		a.focusElementDeferred(&tab.Handle)
	}
}

// CleanShellCommand 去掉代码块里常见的交互提示符（如 `$ `）和纯注释行，整理为可直接在终端执行的命令。
func CleanShellCommand(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "$ ") {
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "$ "))
		}
		if trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	return strings.Join(cleaned, "\n")
}

// runCommandInTerminal 打开或复用当前终端标签并执行一段 shell 命令（借助 mygo terminal.Paste 自动处理括号粘贴）。
func (a *view) runCommandInTerminal(raw string) {
	cmd := CleanShellCommand(raw)
	if cmd == "" {
		return
	}
	a.closePanelAddMenu()
	if a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Plugins != nil {
		handled, err := a.rt.Ext.Plugins.RunInTerminal(stateplugins.TerminalRunReq{
			SessionID: a.currentID(),
			CWD:       a.currentSessionCWD(),
			Command:   cmd,
		})
		if handled {
			if err != nil {
				a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
			}
			a.signals.Notify(kit.DomainPanel)
			return
		}
	}
	a.panels.PanelOpen = true
	var tab *state.PanelTab
	if cur := a.activePanelTab(); cur != nil && cur.Kind == state.PanelTerminal && !cur.Exited && cur.Term != nil {
		tab = cur
	} else {
		for _, t := range a.panels.PanelTabs {
			if t.Kind == state.PanelTerminal && !t.Exited && t.Term != nil {
				tab = t
				a.dropActiveStartTab()
				a.panels.ActivePanelTabID = t.Id
				break
			}
		}
	}
	if tab == nil && a.host.NewTerminalTab != nil {
		tab = a.host.NewTerminalTab()
	}
	if tab == nil || tab.Term == nil {
		a.pushToast(ui.Toast{Title: locales.PanelTerminalNotReadyToast(), Type: "error"})
		a.signals.Notify(kit.DomainPanel)
		return
	}
	tab.Term.Paste(cmd)
	tab.Term.Send([]byte("\r"))
	a.signals.Notify(kit.DomainPanel)
	a.focusElementDeferred(&tab.Handle)
}

func (a *view) startTerminal(tab *state.PanelTab) {
	a.startTerminalWithEnv(tab, nil)
}

func (a *view) startTerminalWithEnv(tab *state.PanelTab, extraEnv map[string]string) {
	a.startTerminalWithEnvAndExit(tab, extraEnv, nil)
}

func (a *view) startTerminalWithEnvAndExit(tab *state.PanelTab, extraEnv map[string]string, onExit func(code int)) {
	tab.Gen++
	gen := tab.Gen
	tab.Title = ""
	tab.Exited = false
	tab.ExitCode = 0
	tab.InitErr = ""
	tab.TermDarkMixSet = false

	var update func(func())
	if a.rt != nil {
		update = a.rt.DispatchFn()
	}
	factory := a.panels.NewTerminal
	if factory == nil {
		factory = terminal.New
	}
	dir := tab.Dir
	ownerSID := a.ownerSessionForTerminalTab(tab)
	homeDir, _ := os.UserHomeDir()
	if dir == "" {
		dir = a.currentSessionCWD()
		if dir == "" && homeDir != "" {
			dir = homeDir
			tab.DirIsFallbackHome = true
		}
		tab.Dir = dir
	} else if ownerSID == "" && homeDir != "" && filepath.Clean(dir) == filepath.Clean(homeDir) {
		tab.DirIsFallbackHome = true
	}
	initTheme := plumeTerminalLightTheme
	if a.prefs.Theme == string(mygo.ThemeDark) {
		initTheme = plumeTerminalDarkTheme
	}
	initFontFamily := a.resolvedCodeFont()
	initFontSize := a.prefs.CodeFontSizeValue()
	env := mergeTerminalEnv(platform.FreshTerminalEnv(), extraEnv)
	// 无活动会话且仅回退到用户默认家目录时，不注册 OpenLink，避免终端把默认家目录路径画成可点击链接；
	// 此时 MyGo 仍会自动把显式 URL/OSC 8 链接交给系统处理。
	var openLinkFn func(link string) bool
	if ownerSID != "" || !tab.DirIsFallbackHome {
		openLinkFn = func(link string) bool {
			return a.handleTerminalOpenLink(tab, link)
		}
	}
	term, err := factory(terminal.Options{
		Dir:              dir,
		Env:              env,
		Font:             terminal.Font{Family: initFontFamily, Size: initFontSize, LineHeight: 1.2},
		Theme:            initTheme,
		DarkTheme:        plumeTerminalDarkTheme,
		Padding:          terminal.Padding{X: 10, Y: 8},
		PaddingColor:     terminal.PaddingExtend,
		ShellIntegration: true,
		NoExitMessage:    true,
		OnTitle: func(title string) {
			if update == nil {
				return
			}
			update(func() {
				if tab.Gen != gen {
					return
				}
				tab.Title = title
				a.signals.Notify(kit.DomainPanel)
				if a.host.WindowSyncer != nil {
					a.host.WindowSyncer.NotifyPopoutWindows()
				}
			})
		},
		OnSearch: func(st terminal.SearchStatus) {
			if update == nil {
				return
			}
			update(func() {
				if tab.Gen != gen {
					return
				}
				tab.SearchStatus = st
				a.signals.Notify(kit.DomainPanel)
				if a.host.WindowSyncer != nil {
					a.host.WindowSyncer.NotifyPopoutWindows()
				}
			})
		},
		OpenLink: openLinkFn,
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			return a.handleTerminalOnKey(tab, mods, key)
		},
		OnExit: func(code int) {
			if update == nil {
				if tab.Gen == gen {
					tab.Exited = true
					tab.ExitCode = code
					a.signals.Notify(kit.DomainPanel)
					if onExit != nil {
						onExit(code)
					}
				}
				return
			}
			update(func() {
				if tab.Gen != gen {
					return
				}
				tab.Exited = true
				tab.ExitCode = code
				a.signals.Notify(kit.DomainPanel)
				if a.host.WindowSyncer != nil {
					a.host.WindowSyncer.NotifyPopoutWindows()
				}
				if onExit != nil {
					onExit(code)
				}
			})
		},
	})
	if err != nil {
		tab.InitErr = err.Error()
		return
	}
	tab.Term = term
	tab.TermFontFamily = initFontFamily
	tab.TermFontSize = initFontSize
}

func (a *view) stopTerminal(tab *state.PanelTab) {
	tab.Gen++
	if tab.Term != nil {
		_ = tab.Term.Close()
		tab.Term = nil
	}
}

type termPaneMode struct {
	gen     int
	initErr string
	hasTerm bool
}

type termAppearKey struct {
	settings uint64
	themeRev uint64
	darkMix  float32
	shell    s.Color
	ink      s.Color
}

func (a *view) buildTerminalPane(tab *state.PanelTab, frozenW func() float32) {
	if tab == nil {
		return
	}
	pal := theme.Reader()
	panelRev := a.signals.Signal(kit.DomainPanel)
	layoutRev := a.signals.Signal(kit.DomainLayout)
	settingsRev := a.signals.Signal(kit.DomainSettings)
	themeRev := a.signals.Signal(kit.DomainTheme)
	a.syncTerminalAppearance(tab, pal)

	appearFirst := true
	ui.Watch(func() termAppearKey {
		sr := settingsRev.Get()
		tr := themeRev.Get()
		cur := pal.Peek()
		if theme.IsBound() {
			cur = pal.Get()
		}
		return termAppearKey{
			settings: sr,
			themeRev: tr,
			darkMix:  kit.QuantizedDarkMix(cur.DarkMix),
			shell:    cur.Shell,
			ink:      cur.Ink,
		}
	}, func(_, _ termAppearKey) {
		if appearFirst {
			appearFirst = false
			return
		}
		a.syncTerminalAppearance(tab, pal)
	})

	modeKey := func() termPaneMode {
		_ = panelRev.Get()
		return termPaneMode{
			gen:     tab.Gen,
			initErr: tab.InitErr,
			hasTerm: tab.Term != nil,
		}
	}

	ui.DynamicOn(modeKey, func(mode termPaneMode) {
		if mode.initErr != "" {
			kit.PanelPlaceholder(kit.PlaceholderSpec{
				Key:       fmt.Sprintf("panel-err-%d", tab.Id),
				Icon:      icons.SquareTerminal,
				Title:     func() string { return locales.PanelTerminalStartFailed() },
				Subtitle:  func() string { return mode.initErr },
				PadBottom: 20,
				Actions: func() {
					kit.PanelActionButton(fmt.Sprintf("panel-retry-%d", tab.Id), locales.CommonRetry, func() {
						a.restartTerminalTab(tab)
					})
				},
			})
			return
		}
		if !mode.hasTerm || tab.Term == nil {
			return
		}
		a.syncTerminalAppearance(tab, pal)

		ui.Column().Key(fmt.Sprintf("panel-pane-%d", tab.Id)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Show(func() bool {
				_ = panelRev.Get()
				return tab.SearchOpen && tab.Term != nil
			}, func() {
				a.buildTerminalSearchBar(tab, panelRev)
			})

			// 拖拽面板或侧栏分界线期间固定终端视口宽度并由外层裁切，避免每帧触发 SIGWINCH 清空提示符闪烁，松手后一次性重排。
			ui.Row().Key(fmt.Sprintf("panel-term-clip-%d", tab.Id)).Style(
				s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Stretch), s.Overflow(s.Clip),
			).Children(func() {
				terminal.View(tab.Term).
					Key(fmt.Sprintf("panel-term-%d-%d", tab.Id, tab.Gen)).
					Style(
						s.Height(s.Fill),
						s.Dynamic(func() s.Attr {
							_ = layoutRev.Get()
							_ = panelRev.Get()
							dragging := a.panels.PanelResizer.IsDragging() || a.sidebarResizer.IsDragging()
							w := frozenW()
							if w <= 0 && dragging {
								w = a.panels.PanelLastBodyW
							}
							if w > 0 {
								return s.Of(s.Width(w), s.NoShrink(true))
							}
							return s.Of(s.Grow(1), s.MinWidth(0))
						}),
					).
					Ref(&tab.Handle)
			})

			ui.Show(func() bool {
				_ = panelRev.Get()
				return tab.Exited
			}, func() {
				ui.Row().Key(fmt.Sprintf("panel-exited-%d", tab.Id)).Style(
					s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center),
					s.Padding(8, 12), s.Gap(10), s.BorderWidth(1, 0, 0, 0),
					s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
				).Children(func() {
					ui.Text(func() string {
						_ = panelRev.Get()
						return locales.PanelTerminalExited(tab.ExitCode)
					}).Style(
						s.FontSize(12.5), s.Grow(1), s.MinWidth(0),
						s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					)
					kit.PanelActionButton(fmt.Sprintf("panel-restart-%d", tab.Id), locales.PanelTerminalNew, func() {
						a.restartTerminalTab(tab)
					})
				})
			})
		})
	})
}
