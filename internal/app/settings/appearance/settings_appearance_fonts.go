// settings_appearance_fonts.go 管理 UI 字体与代码字体偏好、withHanFallback 中文回退链、本机等宽字体异步探测及外观设置行。
package appearance

import (
	"fmt"
	"sort"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
)

const defaultSystemMonoStack = `ui-monospace, "SF Mono", Menlo, "Cascadia Mono", Consolas, monospace`

type codeFontOption struct {
	label     string
	useSystem bool
	family    string // 空表示系统等宽
	stack     string
}

var builtinCodeFontOptions = []codeFontOption{
	{useSystem: true, stack: defaultSystemMonoStack},
	{label: "JetBrains Mono", family: "JetBrains Mono", stack: `"JetBrains Mono", ui-monospace, Menlo, monospace`},
	{label: "SF Mono", family: "SF Mono", stack: `"SF Mono", ui-monospace, Menlo, monospace`},
	{label: "Menlo", family: "Menlo", stack: `Menlo, ui-monospace, monospace`},
	{label: "Monaco", family: "Monaco", stack: `Monaco, ui-monospace, monospace`},
	{label: "Fira Code", family: "Fira Code", stack: `"Fira Code", ui-monospace, Menlo, monospace`},
	{label: "Cascadia Code", family: "Cascadia Code", stack: `"Cascadia Code", ui-monospace, Consolas, monospace`},
	{label: "Source Code Pro", family: "Source Code Pro", stack: `"Source Code Pro", ui-monospace, Menlo, monospace`},
	{label: "IBM Plex Mono", family: "IBM Plex Mono", stack: `"IBM Plex Mono", ui-monospace, Menlo, monospace`},
	{label: "Roboto Mono", family: "Roboto Mono", stack: `"Roboto Mono", ui-monospace, Menlo, monospace`},
	{label: "Consolas", family: "Consolas", stack: `Consolas, ui-monospace, monospace`},
}

func collapseSpaces(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func localMonoFontStack(family string) string {
	return fmt.Sprintf(`"%s", ui-monospace, Menlo, "PingFang SC", monospace`, family)
}

// ensureMonoFontsProbed 仅触发一次后台系统字体探测，绝不在渲染帧主线程同步调用 ui.FontFamilies()。
func (a *view) ensureMonoFontsProbed() {
	st := &a.app.Settings.AppearanceFonts
	if st.ProbeStarted {
		return
	}
	st.ProbeStarted = true
	if a.app.RT == nil {
		return
	}
	update := a.app.RT.DispatchFn()
	if update == nil {
		// 无主线程派发回调（如无头单测）时不在后台协程直接写状态，避免与渲染帧竞态。
		return
	}
	go func() {
		fams := ui.FontFamilies()
		all := make(map[string]bool, len(fams))
		presetNames := make(map[string]bool, len(builtinCodeFontOptions))
		for _, opt := range builtinCodeFontOptions {
			if opt.family != "" {
				presetNames[strings.ToLower(opt.family)] = true
			}
		}
		var extras []string
		seenExtra := map[string]bool{}
		for _, fam := range fams {
			name := strings.TrimSpace(fam.Name)
			if name == "" || strings.Contains(name, `"`) {
				continue
			}
			lower := strings.ToLower(name)
			all[lower] = true
			if fam.Monospaced && !presetNames[lower] && !seenExtra[lower] {
				seenExtra[lower] = true
				extras = append(extras, name)
			}
		}
		sort.Strings(extras)
		update(func() {
			a.app.Settings.AppearanceFonts.AllFamilies = all
			a.app.Settings.AppearanceFonts.ExtraMono = extras
			a.app.Settings.AppearanceFonts.Probed = true
			a.app.SyncSettingsSignals()
			a.app.Signals.Notify(kit.DomainSettings)
		})
	}()
}

func (a *view) codeFontAvailable(opt codeFontOption) bool {
	if opt.family == "" || !a.app.Settings.AppearanceFonts.Probed {
		return true
	}
	return a.app.Settings.AppearanceFonts.AllFamilies[strings.ToLower(opt.family)]
}

func (a *view) matchCodeFontOption(stack string) (codeFontOption, bool) {
	norm := collapseSpaces(stack)
	if norm == "" || norm == collapseSpaces(defaultSystemMonoStack) {
		return builtinCodeFontOptions[0], true
	}
	for _, opt := range builtinCodeFontOptions {
		if collapseSpaces(opt.stack) == norm {
			return opt, true
		}
	}
	for _, fam := range a.app.Settings.AppearanceFonts.ExtraMono {
		st := localMonoFontStack(fam)
		if collapseSpaces(st) == norm {
			return codeFontOption{label: fam, family: fam, stack: st}, true
		}
	}
	return codeFontOption{}, false
}

func (a *view) codeFontMenuOptions(curOpt codeFontOption, matched bool) []codeFontOption {
	out := make([]codeFontOption, 0, len(builtinCodeFontOptions)+len(a.app.Settings.AppearanceFonts.ExtraMono))
	for _, opt := range builtinCodeFontOptions {
		if a.codeFontAvailable(opt) || (matched && opt.stack == curOpt.stack) {
			out = append(out, opt)
		}
	}
	for _, fam := range a.app.Settings.AppearanceFonts.ExtraMono {
		out = append(out, codeFontOption{label: fam, family: fam, stack: localMonoFontStack(fam)})
	}
	return out
}

func (a *view) buildUIFontRow(m locales.Messages, darkMemo *ui.Memo[bool]) {
	st := &a.app.Settings.AppearanceFonts
	ss := a.app.SettingsSignals()
	readSaved := func() string { return a.app.Prefs.UiFontStackFor(darkMemo.Peek()) }
	if !st.UiFontEditing {
		st.UiFontDraft = readSaved()
	}
	draftSig := ui.NewSignal(st.UiFontDraft)
	type uiFontSyncKey struct {
		dark  bool
		prefs state.AppearanceModeSnap
	}
	firstSync := true
	ui.Watch(func() uiFontSyncKey {
		return uiFontSyncKey{dark: darkMemo.Get(), prefs: ss.ModePrefs.Get()}
	}, func(_, _ uiFontSyncKey) {
		if firstSync {
			firstSync = false
			return
		}
		if st.UiFontEditing {
			return
		}
		saved := readSaved()
		st.UiFontDraft = saved
		if draftSig.Peek() != saved {
			draftSig.Set(saved)
		}
	})

	kit.SettingsRowIcon(icons.Type, m.SettingsAppearanceUIFontTitle(), "", func() {
		ui.Box().Style(s.Width(280)).Children(func() {
			_, input := form.TextField(form.TextFieldSpec{
				BoxKey:      "set-uifont-box",
				InputKey:    "set-uifont",
				Value:       draftSig,
				Label:       func() string { return m.SettingsAppearanceUIFontTitle() },
				Placeholder: func() string { return m.SettingsAppearanceUIFontPlaceholder() },
				Ref:         &st.UiFontHandle,
				OnChange: func(v string) {
					st.UiFontDraft = v
					st.UiFontEditing = true
					sanitized := state.SanitizeFontStack(v)
					if darkMemo.Peek() {
						a.app.Prefs.DarkUIFont = sanitized
					} else {
						a.app.Prefs.LightUIFont = sanitized
					}
					a.saveAndNotify(kit.DomainSettings)
				},
			})
			input.OnFocus(func(focused bool) {
				if !focused && st.UiFontEditing {
					st.UiFontEditing = false
					saved := readSaved()
					st.UiFontDraft = saved
					if draftSig.Peek() != saved {
						draftSig.Set(saved)
					}
				}
			})
		})
	})
}

func (a *view) buildCodeFontRows(m locales.Messages) {
	a.ensureMonoFontsProbed()
	st := &a.app.Settings.AppearanceFonts

	optionLabel := func(opt codeFontOption) string {
		name := opt.label
		if opt.useSystem {
			name = m.SettingsCodeFontSystem()
		}
		if !a.codeFontAvailable(opt) {
			return m.SettingsCodeFontNotInstalled(name)
		}
		return name
	}

	ss := a.app.SettingsSignals()
	probedSig := st.EnsureProbedSignal()
	kit.SettingsRow(m.SettingsCodeFontTitle(), m.SettingsCodeFontDetail(), func() {
		sel := form.Select(form.SelectSpec{
			Key:   "set-code-font",
			Label: m.SettingsCodeFontTitle(),
			Value: func() string {
				_ = ss.CodeStyle.Get()
				_ = probedSig.Get()
				savedRaw := a.app.Prefs.CodeFontRaw()
				matchedOpt, matched := a.matchCodeFontOption(savedRaw)
				showCustom := st.CodeCustomOpen || (savedRaw != "" && !matched)
				if !showCustom && matched {
					return optionLabel(matchedOpt)
				}
				return m.SettingsCodeFontCustom()
			},
			Width: 210,
		})
		sel.Menu(func(menu *ui.Menu) {
			savedRaw := a.app.Prefs.CodeFontRaw()
			matchedOpt, matched := a.matchCodeFontOption(savedRaw)
			showCustom := st.CodeCustomOpen || (savedRaw != "" && !matched)
			options := a.codeFontMenuOptions(matchedOpt, matched)
			for _, item := range options {
				choice := item
				checked := !showCustom && matched && choice.stack == matchedOpt.stack
				menu.Item(optionLabel(choice)).Checked(checked).OnClick(func() {
					st.CodeCustomOpen = false
					st.CodeFontEditing = false
					if choice.useSystem {
						a.app.Prefs.CodeFont = ""
					} else {
						a.app.Prefs.CodeFont = choice.stack
					}
					a.saveAndNotify(kit.DomainSettings)
				})
			}
			menu.Separator()
			menu.Item(m.SettingsCodeFontCustom()).Checked(showCustom).OnClick(func() {
				st.CodeCustomOpen = true
				st.CodeFontDraft = a.app.Prefs.CodeFontRaw()
				a.app.SyncSettingsSignals()
				a.app.Signals.Notify(kit.DomainSettings)
			})
		})
	})

	showCustomSig := watchFineSignal(ss.CodeStyle, func() bool {
		savedRaw := a.app.Prefs.CodeFontRaw()
		_, matched := a.matchCodeFontOption(savedRaw)
		return st.CodeCustomOpen || (savedRaw != "" && !matched)
	})
	ui.Show(showCustomSig, func() {
		if !st.CodeFontEditing {
			st.CodeFontDraft = a.app.Prefs.CodeFontRaw()
		}
		draftSig := ui.NewSignal(st.CodeFontDraft)
		firstSync := true
		ui.Watch(ss.CodeStyle.Get, func(_, _ state.CodeAppearanceSnap) {
			if firstSync {
				firstSync = false
				return
			}
			if st.CodeFontEditing {
				return
			}
			saved := a.app.Prefs.CodeFontRaw()
			st.CodeFontDraft = saved
			if draftSig.Peek() != saved {
				draftSig.Set(saved)
			}
		})
		kit.SettingsRow(m.SettingsCodeFontCustomStackTitle(), m.SettingsCodeFontCustomStackDetail(), func() {
			ui.Box().Style(s.Width(280)).Children(func() {
				_, input := form.TextField(form.TextFieldSpec{
					BoxKey:      "set-codefont-custom-box",
					InputKey:    "set-codefont-custom",
					Value:       draftSig,
					Label:       func() string { return m.SettingsCodeFontCustomStackTitle() },
					Placeholder: func() string { return `"Fira Code", ui-monospace, Menlo, monospace` },
					Ref:         &st.CodeFontHandle,
					OnChange: func(v string) {
						st.CodeFontDraft = v
						st.CodeFontEditing = true
						st.CodeCustomOpen = true
						a.app.Prefs.CodeFont = state.SanitizeFontStack(v)
						a.saveAndNotify(kit.DomainSettings)
					},
				})
				input.Style(s.Font("monospace"))
				input.OnFocus(func(focused bool) {
					if !focused && st.CodeFontEditing {
						st.CodeFontEditing = false
						saved := a.app.Prefs.CodeFontRaw()
						st.CodeFontDraft = saved
						if draftSig.Peek() != saved {
							draftSig.Set(saved)
						}
					}
				})
			})
		})
	})
}
