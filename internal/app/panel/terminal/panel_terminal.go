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

	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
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
	if a.app.RT != nil && a.app.RT.HasDispatch() {
		a.app.RT.Dispatch(focus)
		return
	}
	focus()
}

func (a *view) restartTerminalTab(st *TabState) {
	if st == nil {
		return
	}
	a.stopTerminal(st)
	a.startTerminal(st)
	a.notifyPanel()
	if st.Term != nil {
		a.focusElementDeferred(&st.Handle)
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
	sid := a.app.CurrentID
	cwd := a.app.CurrentSessionCWD()
	fallback := func() {
		st := a.findReusableLiveTab(sid)
		if st != nil {
			if a.host.RevealTab != nil {
				a.host.RevealTab(sid, st.ID)
			}
		} else if a.host.EnsureTerminalTab != nil {
			if ref, ok := a.host.EnsureTerminalTab(sid, cwd, true); ok && ref.Valid() {
				st = a.host.tab(ref.ID)
				if st == nil || (st.Term == nil && st.InitErr == "") {
					a.startTab(ref, cwd)
					st = a.host.tab(ref.ID)
				}
			}
		}
		if st == nil || st.Term == nil {
			a.app.PushToast(ui.Toast{Title: locales.PanelTerminalNotReadyToast(), Type: "error"})
			a.notifyPanel()
			return
		}
		st.Term.Paste(cmd)
		st.Term.Send([]byte("\r"))
		a.notifyPanel()
		a.focusElementDeferred(&st.Handle)
	}
	if a.host.RunInTerminal != nil {
		if a.host.RunInTerminal(
			stateplugins.TerminalRunReq{
				SessionID: sid,
				CWD:       cwd,
				Command:   cmd,
			},
			fallback,
			func(err error) {
				a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
				a.notifyPanel()
			},
		) {
			a.notifyPanel()
			return
		}
	}
	fallback()
}

func (a *view) startTerminal(st *TabState) {
	a.startTerminalWithEnv(st, nil)
}

func (a *view) startTerminalWithEnv(st *TabState, extraEnv map[string]string) {
	a.startTerminalWithEnvAndExit(st, extraEnv, nil)
}

func (a *view) startTerminalWithEnvAndExit(st *TabState, extraEnv map[string]string, onExit func(code int)) {
	if st == nil {
		return
	}
	st.Gen++
	gen := st.Gen
	st.Title = ""
	st.Exited = false
	st.ExitCode = 0
	st.InitErr = ""
	st.TermDarkMixSet = false

	var update func(func())
	if a.app.RT != nil {
		update = a.app.RT.DispatchFn()
	}
	factory := a.host.NewTerminal
	if factory == nil {
		factory = terminal.New
	}

	dir := st.Dir
	ownerSID := a.ownerSessionForTab(st)
	homeDir, _ := os.UserHomeDir()
	if dir == "" {
		if ownerSID != "" {
			dir = a.app.SessionCWD(ownerSID)
		} else {
			dir = a.app.CurrentSessionCWD()
		}
		if dir == "" && homeDir != "" {
			dir = homeDir
			st.DirIsFallbackHome = true
		}
		st.Dir = dir
	} else if ownerSID == "" && homeDir != "" && filepath.Clean(dir) == filepath.Clean(homeDir) {
		st.DirIsFallbackHome = true
	}

	initTheme := plumeTerminalLightTheme
	if a.app.Prefs.Theme == string(mygo.ThemeDark) {
		initTheme = plumeTerminalDarkTheme
	}
	initFontSize := a.app.Prefs.CodeFontSizeValue()
	initFontFamily := a.app.ResolvedCodeFont()
	env := mergeTerminalEnv(platform.FreshTerminalEnv(), extraEnv)

	// 无活动会话且仅回退到用户默认家目录时，不注册 OpenLink，避免终端把默认家目录路径画成可点击链接；
	// 此时 MyGo 仍会自动把显式 URL/OSC 8 链接交给系统处理。
	var openLinkFn func(link string) bool
	if ownerSID != "" || !st.DirIsFallbackHome {
		openLinkFn = func(link string) bool {
			return a.handleTerminalOpenLinkState(st, link)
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
				if st.Gen != gen {
					return
				}
				st.Title = title
				a.notifyPanel()
				a.notifyPopoutWindows()
			})
		},
		OnSearch: func(status terminal.SearchStatus) {
			if update == nil {
				return
			}
			update(func() {
				if st.Gen != gen {
					return
				}
				st.SearchStatus = status
				a.notifyPanel()
				a.notifyPopoutWindows()
			})
		},
		OpenLink: openLinkFn,
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			return a.handleTerminalOnKey(st, mods, key)
		},
		OnExit: func(code int) {
			if update == nil {
				if st.Gen == gen {
					st.Exited = true
					st.ExitCode = code
					a.notifyPanel()
					if onExit != nil {
						onExit(code)
					}
				}
				return
			}
			update(func() {
				if st.Gen != gen {
					return
				}
				st.Exited = true
				st.ExitCode = code
				a.notifyPanel()
				a.notifyPopoutWindows()
				if onExit != nil {
					onExit(code)
				}
			})
		},
	})
	if err != nil {
		st.InitErr = err.Error()
		return
	}
	st.Term = term
	st.TermFontFamily = initFontFamily
	st.TermFontSize = initFontSize
}

func (a *view) stopTerminal(st *TabState) {
	if st == nil {
		return
	}
	st.Gen++
	if st.Term != nil {
		// 主动停止终端时忽略已关闭 PTY 句柄的重复关闭错误。
		_ = st.Term.Close()
		st.Term = nil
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

func (a *view) buildTerminalPane(ref statewf.PanelTabRef, frozenW func() float32) {
	st := a.host.tab(ref.ID)
	if st == nil {
		return
	}
	pal := theme.Reader()
	panelRev := a.app.Signals.Signal(kit.DomainPanel)
	layoutRev := a.app.Signals.Signal(kit.DomainLayout)
	settingsRev := a.app.Signals.Signal(kit.DomainSettings)
	themeRev := a.app.Signals.Signal(kit.DomainTheme)
	a.syncTerminalAppearance(st, pal)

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
		a.syncTerminalAppearance(st, pal)
	})

	modeKey := func() termPaneMode {
		_ = panelRev.Get()
		return termPaneMode{
			gen:     st.Gen,
			initErr: st.InitErr,
			hasTerm: st.Term != nil,
		}
	}

	ui.DynamicOn(modeKey, func(mode termPaneMode) {
		if mode.initErr != "" {
			kit.PanelPlaceholder(kit.PlaceholderSpec{
				Key:       fmt.Sprintf("panel-err-%d", st.ID),
				Icon:      icons.SquareTerminal,
				Title:     func() string { return locales.PanelTerminalStartFailed() },
				Subtitle:  func() string { return mode.initErr },
				PadBottom: 20,
				Actions: func() {
					kit.PanelActionButton(fmt.Sprintf("panel-retry-%d", st.ID), locales.CommonRetry, func() {
						a.restartTerminalTab(st)
					})
				},
			})
			return
		}
		if !mode.hasTerm || st.Term == nil {
			return
		}
		a.syncTerminalAppearance(st, pal)

		ui.Column().Key(fmt.Sprintf("panel-pane-%d", st.ID)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).OnFileDrop(func(files []string) {
			if len(files) == 0 {
				return
			}
			PasteExternalDropPaths(a.host, st.ID, files)
		}).Children(func() {
			ui.Show(func() bool {
				_ = panelRev.Get()
				return st.SearchOpen && st.Term != nil
			}, func() {
				a.buildTerminalSearchBar(st, panelRev)
			})

			// 拖拽面板或侧栏分界线期间固定终端视口宽度并由外层裁切，避免每帧触发 SIGWINCH 清空提示符闪烁，松手后一次性重排。
			ui.Row().Key(fmt.Sprintf("panel-term-clip-%d", st.ID)).Style(
				s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Stretch), s.Overflow(s.Clip),
			).Children(func() {
				terminal.View(st.Term).
					Key(fmt.Sprintf("panel-term-%d-%d", st.ID, st.Gen)).
					Style(
						s.Height(s.Fill),
						s.Dynamic(func() s.Attr {
							_ = layoutRev.Get()
							_ = panelRev.Get()
							dragging := (a.host.IsDraggingResizer != nil && a.host.IsDraggingResizer()) ||
								a.app.SidebarResizer.IsDragging()
							w := frozenW()
							if w <= 0 && dragging && a.host.LastPanelBodyWidth != nil {
								w = a.host.LastPanelBodyWidth()
							}
							if w > 0 {
								return s.Of(s.Width(w), s.NoShrink(true))
							}
							return s.Of(s.Grow(1), s.MinWidth(0))
						}),
					).
					Ref(&st.Handle)
			})

			ui.Show(func() bool {
				_ = panelRev.Get()
				return st.Exited
			}, func() {
				ui.Row().Key(fmt.Sprintf("panel-exited-%d", st.ID)).Style(
					s.NoShrink(true), s.Width(s.Fill), s.Align(s.Center),
					s.Padding(8, 12), s.Gap(10), s.BorderWidth(1, 0, 0, 0),
					s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
				).Children(func() {
					ui.Text(func() string {
						_ = panelRev.Get()
						return locales.PanelTerminalExited(st.ExitCode)
					}).Style(
						s.FontSize(12.5), s.Grow(1), s.MinWidth(0),
						s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
					)
					kit.PanelActionButton(fmt.Sprintf("panel-restart-%d", st.ID), locales.PanelTerminalNew, func() {
						a.restartTerminalTab(st)
					})
				})
			})
		})
	})
}
