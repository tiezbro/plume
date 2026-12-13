// settings_page.go 渲染「设置 › 智能体」子智能体配置主体：作用域切换、搜索、已安装/内置分组卡片与行内模型/思考控制。
package subagents

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/modelpicker"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

type settingsPageCtx struct {
	m          locales.Messages
	msg        msgBundle
	sm         settingsMsg
	activeProj *projectChoice
	cwd        string
	records    []domain.AgentRecord
	avatars    map[string]display.Avatar
	tools      []domain.ToolOption
	openCreate func()
}

type settingsSnap struct {
	pctx                settingsPageCtx
	installed, builtins []domain.AgentRecord
	byName              map[string]domain.AgentRecord
	needle              string
}

func agentRecordNames(list []domain.AgentRecord) []string {
	out := make([]string, len(list))
	for i, rec := range list {
		out[i] = rec.Definition.Name
	}
	return out
}

func (p *Plugin) computeSettingsLists(m locales.Messages, query string) settingsSnap {
	st := p.settings
	activeProj := p.activeProject(p.deduplicateProjects())
	if activeProj == nil && st.projectPath != "" {
		st.projectPath = ""
	}
	cwd, projName := "", ""
	if activeProj != nil {
		cwd, projName = activeProj.Path, activeProj.Name
	}
	tools := p.availableToolOptions()
	records, _ := p.Registry().Definitions().List(cwd, tools)
	avatars := avatarMapFromRecords(records)
	pctx := settingsPageCtx{
		m: m, msg: bundleForLocales(m), sm: settingsMsgFor(m),
		activeProj: activeProj, cwd: cwd, records: records, avatars: avatars, tools: tools,
		openCreate: func() {
			p.openAgentEditor(cwd, projName, nil, false, records, avatars, tools)
			p.bumpOverlay()
		},
	}
	needle, ownScope := strings.ToLower(strings.TrimSpace(query)), domain.AgentScopeUser
	if activeProj != nil {
		ownScope = domain.AgentScopeProject
	}
	var installed, builtins []domain.AgentRecord
	byName := make(map[string]domain.AgentRecord, len(records))
	for _, rec := range records {
		byName[rec.Definition.Name] = rec
		if !matchesAgentQuery(rec.Definition, needle) {
			continue
		}
		if rec.Scope == ownScope {
			installed = append(installed, rec)
		} else if rec.Scope == domain.AgentScopeBuiltin || (activeProj != nil && rec.Scope == domain.AgentScopeUser && rec.Customized) {
			builtins = append(builtins, rec)
		}
	}
	return settingsSnap{pctx: pctx, installed: installed, builtins: builtins, byName: byName, needle: needle}
}

// BuildSettingsBody 渲染子智能体设置主体（作用域胶囊、搜索栏、已安装/内置分组与行内模型/思考/启停操作）。
func (p *Plugin) BuildSettingsBody(m locales.Messages) {
	if p == nil || p.settings == nil {
		return
	}
	st, r, readM := p.settings, theme.Reader(), kit.ReadLocalesForUI(currentUIContext(), m)
	readSM := func() settingsMsg { return settingsMsgFor(readM()) }
	revSig, querySig := p.mountUISignal(), st.ensureQuerySig()

	snapMemo := ui.NewMemoFunc(func() settingsSnap {
		_ = revSig.Get()
		return p.computeSettingsLists(readM(), querySig.Get())
	}, func(_, _ settingsSnap) bool { return false })
	installedNames := ui.NewMemoFunc(func() []string { return agentRecordNames(snapMemo.Get().installed) }, slices.Equal)
	builtinNames := ui.NewMemoFunc(func() []string { return agentRecordNames(snapMemo.Get().builtins) }, slices.Equal)
	type bodyVis struct {
		err, notice                    string
		emptySearch, showInst, showBts bool
	}
	visMemo := ui.NewMemo(func() bodyVis {
		sn := snapMemo.Get()
		empty := sn.needle != "" && len(sn.installed)+len(sn.builtins) == 0
		return bodyVis{st.errText, st.notice, empty, !empty && (sn.needle == "" || len(sn.installed) > 0), !empty && len(sn.builtins) > 0}
	})

	ui.Column().Key("subagents-settings").Style(s.Width(s.Fill), s.Gap(theme.Space16)).Children(func() {
		p.buildSettingsToolbar(r, readSM, revSig, querySig, snapMemo)
		ui.DynamicOn(func() string { return visMemo.Get().err }, func(errTxt string) {
			if errTxt != "" {
				feedback.Banner(feedback.BannerSpec{
					Key:   "subagents-settings-error",
					Tone:  feedback.BannerDanger,
					Icon:  icons.TriangleAlert,
					Title: func() string { return errTxt },
					Actions: func() {
						action.Button(action.ButtonSpec{
							Key:   "subagents-settings-retry",
							Label: func() string { return readSM().retry },
							Tone:  action.ToneGhost,
							Size:  action.SizeSM,
							OnClick: func() {
								st.errText = ""
								p.bumpUI(kit.DomainSettings)
							},
						})
					},
				})
			}
		})
		ui.Show(func() bool { return visMemo.Get().notice != "" }, func() {
			ui.Text(func() string { return visMemo.Get().notice }).Style(s.FontSize(theme.FontCaption), s.TextColor(palMuted(r)))
		})
		ui.Show(func() bool { return visMemo.Get().emptySearch }, func() {
			display.Card(display.CardSpec{Key: "subagents-empty-search", PadY: theme.Space24, PadX: theme.Space16}, func() {
				ui.Box().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(func() string { return readSM().empty }).Style(s.FontSize(theme.FontSmall), s.TextColor(palFaint(r)))
				})
			})
		})
		ui.Show(func() bool { return visMemo.Get().showInst }, func() {
			p.buildSettingsGroup(r, readSM, snapMemo, installedNames, "installed", func() string { return readSM().groupInstalled }, true)
		})
		ui.Show(func() bool { return visMemo.Get().showBts }, func() {
			p.buildSettingsGroup(r, readSM, snapMemo, builtinNames, "builtin", func() string { return readSM().groupBuiltin }, false)
		})
	})
}

// buildTabularCount 渲染等宽数字计数文本（用于工具栏总数与已安装/内置分组计数）。
func buildTabularCount(r ui.Reader[theme.Palette], countFn func() int) {
	ui.Text(func() string {
		return strconv.Itoa(countFn())
	}).Style(
		s.Font("monospace"),
		s.FontFeatures("tnum"),
		s.FontSize(theme.FontCaption),
		s.TextColor(palFaint(r)),
	)
}

// buildCreateAgentButton 统一渲染新建子智能体按钮（分组顶栏描边态与空态主按钮）。
func buildCreateAgentButton(key string, tone action.ButtonTone, readSM func() settingsMsg, onClick func()) {
	action.Button(action.ButtonSpec{
		Key:      key,
		Label:    func() string { return readSM().create },
		Icon:     icons.Plus,
		IconSize: 13,
		Tone:     tone,
		Size:     action.SizeMD,
		OnClick:  onClick,
	})
}

func buildRowMetaTag(show func() bool, textFn func() string, attrs []s.Attr) {
	ui.Show(show, func() {
		ui.Text(textFn).Style(attrs...)
	})
}

func (p *Plugin) buildSettingsToolbar(
	r ui.Reader[theme.Palette], readSM func() settingsMsg,
	revSig *ui.Signal[uint64], querySig *ui.Signal[string], snapMemo *ui.Memo[settingsSnap],
) {
	st, menuSig, smInit := p.settings, p.settings.ensureMenuSig(), ui.Untrack(readSM)
	scopeOpen := func() bool { return menuSig.Get() == "scope" }
	projNameMemo := ui.NewMemo(func() string {
		_ = revSig.Get()
		if ap := p.activeProject(p.deduplicateProjects()); ap != nil {
			return ap.Name
		}
		return ""
	})
	ui.Row().Key("subagents-toolbar").Style(
		s.Width(s.Fill),
		s.Wrap(true),
		s.Justify(s.SpaceBetween),
		s.Align(s.Center),
		s.GapX(theme.Space10),
		s.GapY(theme.Space8),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space10), s.MaxWidth(s.Percent(100))).Children(func() {
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:      "subagents-scope-btn",
				Label:    func() string { return readSM().projectScope },
				Tone:     primitive.ToneOutline,
				Radius:   primitive.RadiusBtn,
				Height:   theme.HeightDefault,
				MaxWidth: 220,
				Padding:  s.Padding(0, theme.Space10),
				Align:    s.Center,
				Active:   scopeOpen,
				Expanded: scopeOpen,
				Ref:      &st.scopeBtn,
				OnClick: func() {
					st.scopeMenuOpen = !st.scopeMenuOpen
					st.modelMenuAgent = ""
					st.thinkingMenuAgent = ""
					st.modelPicker.Close()
					st.syncMenus()
					p.bumpOverlay()
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MinWidth(0)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MinWidth(0), s.Shrink(1)).Children(func() {
							ui.DynamicOn(func() bool { return projNameMemo.Get() != "" }, func(hasProj bool) {
								ic := icons.Monitor
								if hasProj {
									ic = icons.Folder
								}
								ui.Icon(ic).Style(s.Width(14), s.Height(14), s.TextColor(palInk(r)), s.NoShrink(true))
							})
							scopeTitleFn := func() string {
								return chooseStr(projNameMemo.Get() != "", projNameMemo.Get(), readSM().user)
							}
							ui.Text(scopeTitleFn).Style(
								s.FontSize(theme.FontControl),
								s.TextColor(palInk(r)),
								s.SingleLine(true),
								s.Shrink(1),
								s.MinWidth(0),
							)
						})
						rot := theme.AnimateToOrJump(func() float32 {
							if scopeOpen() {
								return 180
							}
							return 0
						}, ui.Animation{Duration: motion.DurationSmall, Ease: motion.EaseOutStrong}, p.reducedReader(r))
						ui.Icon(icons.ChevronDown).Style(
							s.Width(13),
							s.Height(13),
							s.TextColor(palFaint(r)),
							s.NoShrink(true),
							ui.LivePose(func() s.Transform { return s.Transform{Rotate: rot.Get()} }),
						)
					})
				},
			})
			ui.Box().Style(s.Width(1), s.Height(16), s.Background(palLine(r)), s.NoShrink(true))
			ui.Row().Style(s.Align(s.Baseline), s.Gap(theme.Space6), s.NoShrink(true)).Children(func() {
				ui.Text(func() string { return readSM().agentsTitle }).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(palInk(r)))
				buildTabularCount(r, func() int {
					sn := snapMemo.Get()
					return len(sn.installed) + len(sn.builtins)
				})
			})
		})
		ui.Box().Style(s.Grow(1), s.Basis(180), s.MinWidth(120), s.MaxWidth(240), s.MaxWidth(s.Percent(100))).Children(func() {
			form.SearchBox(form.SearchBoxSpec{
				BoxKey: "subagents-search-box", InputKey: "subagents-search-in", ClearKey: "subagents-search-clear",
				Query: querySig, Label: smInit.searchPlaceholder, Placeholder: smInit.searchPlaceholder,
				Height: theme.HeightDefault, Ref: &st.searchHandle, OnChange: func(v string) { st.query = v },
			})
		})
	})
}

func (p *Plugin) buildSettingsGroup(
	r ui.Reader[theme.Palette], readSM func() settingsMsg,
	snapMemo *ui.Memo[settingsSnap], namesMemo *ui.Memo[[]string], groupKey string, titleFn func() string, showActions bool,
) {
	st, smInit := p.settings, ui.Untrack(readSM)
	openCreate := func() { snapMemo.Peek().pctx.openCreate() }
	ui.Column().Key("subagents-group-"+groupKey).Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
		ui.Row().Key("subagents-group-head-"+groupKey).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			ui.Row().Style(s.Align(s.Baseline), s.Gap(theme.Space6)).Children(func() {
				ui.Text(titleFn).Style(s.FontSize(theme.FontBody), s.FontWeight(theme.WeightSemibold), s.TextColor(palInk(r)))
				buildTabularCount(r, func() int { return len(namesMemo.Get()) })
			})
			ui.Spacer()
			if showActions {
				ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true)).Children(func() {
					refreshTip := func() string { return readSM().refresh }
					buildRowIconAction("subagents-refresh", icons.RefreshCw, refreshTip, action.IconToneMuted, func() {
						st.errText = ""
						st.notice = ""
						p.bumpUI(kit.DomainSettings)
					})
					buildCreateAgentButton("subagents-new", action.ToneOutline, readSM, openCreate)
				})
			}
		})
		ui.Show(func() bool { return len(namesMemo.Get()) == 0 }, func() {
			display.Card(display.CardSpec{Key: "subagents-empty-" + groupKey, PadY: 32, PadX: theme.Space24, Gap: theme.Space8}, func() {
				feedback.EmptyState(feedback.EmptySpec{
					Key:      "subagents-empty-state-" + groupKey,
					Title:    func() string { return smInit.empty },
					Subtitle: func() string { return smInit.emptyDetail },
					SubSize:  theme.FontCaption,
					Gap:      theme.Space8,
					Actions: func() {
						buildCreateAgentButton("subagents-empty-new", action.TonePrimary, readSM, openCreate)
					},
				})
			})
		})
		ui.Show(func() bool { return len(namesMemo.Get()) > 0 }, func() {
			ui.Column().Key("subagents-list-"+groupKey).Style(s.Width(s.Fill), s.BorderWidth(1), s.Gap(1), s.Overflow(s.Clip),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
				}),
			).Dividers(s.Rule{Width: 1, Color: s.Palette.Border}).Children(func() {
				ui.For(namesMemo, func(name string) string { return name }, func(name string) { p.buildAgentRow(r, readSM, snapMemo, name) })
			})
		})
	})
}

func (p *Plugin) buildAgentRow(r ui.Reader[theme.Palette], readSM func() settingsMsg, snapMemo *ui.Memo[settingsSnap], name string) {
	st := p.settings
	openFresh := func(copyMode bool) {
		sn := snapMemo.Peek()
		rec, ok := sn.byName[name]
		if !ok {
			return
		}
		fresh, err := p.Registry().Definitions().Read(sn.pctx.cwd, rec.ID, sn.pctx.tools)
		if err != nil {
			st.errText = defErrorText(err, sn.pctx.sm.en)
			p.bumpUI(kit.DomainSettings)
			return
		}
		projName := ""
		if sn.pctx.activeProj != nil {
			projName = sn.pctx.activeProj.Name
		}
		st.errText = ""
		p.openAgentEditor(sn.pctx.cwd, projName, &fresh, copyMode, sn.pctx.records, sn.pctx.avatars, sn.pctx.tools)
		p.bumpOverlay()
	}
	avatarMemo, editHovered := ui.NewMemo(func() display.Avatar { return avatarFor(snapMemo.Get().pctx.avatars, name) }), ui.NewSignal(false)
	hoverMood := func() display.AvatarMood { return rowHoverMascotMood(name, editHovered.Get()) }
	metaAttr := []s.Attr{s.FontSize(theme.FontLabel), s.TextColor(palFaint(r)), s.SingleLine(true), s.NoShrink(true)}
	row := ui.Row().Key("subagents-row-"+name).Style(
		s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), theme.HoverOf(r),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			_ = snapMemo.Get()
			rowBg := chooseColor(st.highlightName == name, cur.Accent.Alpha(theme.Lerp(0.08, 0.14, cur.DarkMix)), s.Transparent)
			return s.Of(s.Background(rowBg), s.When(editHovered, s.Background(cur.CardHover)))
		}),
	)
	row.Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:     "subagents-edit-" + name,
			Label:   func() string { return fmt.Sprintf(readSM().editNamed, name) },
			Tone:    primitive.ToneBare,
			Padding: s.Padding(theme.Space12, theme.Space10, theme.Space12, theme.Space16),
			ExtraStyle: []s.Attr{
				s.Grow(1),
				s.Basis(220),
				s.MinWidth(0),
				s.MaxWidth(s.Percent(100)),
				s.Overflow(s.Clip),
			},
			OnHover: editHovered.Set,
			OnClick: func() { openFresh(false) },
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12), s.MinWidth(0)).Children(func() {
					ui.DynamicOn(avatarMemo.Get, func(av display.Avatar) {
						display.AgentMascotStatic("subagents-row-av-"+name, av, 34, hoverMood, editHovered, name)
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MinWidth(0)).Children(func() {
							ui.Text(name).Style(s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(palInk(r)), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
							buildRowMetaTag(
								func() bool { return snapMemo.Get().byName[name].Scope == domain.AgentScopeProject },
								func() string { return readSM().project },
								metaAttr,
							)
							buildRowMetaTag(
								func() bool { return snapMemo.Get().byName[name].Customized },
								func() string { return readSM().builtinCustomised },
								metaAttr,
							)
							ui.Text(func() string {
								sn := snapMemo.Get()
								return toolCountText(sn.byName[name].Definition, sn.pctx.sm)
							}).Style(metaAttr...)
						})
						ui.Text(func() string {
							sn := snapMemo.Get()
							desc := strings.TrimSpace(sn.pctx.msg.roleDesc(sn.byName[name].Definition))
							return chooseStr(desc != "", desc, sn.pctx.sm.noDescription)
						}).Style(s.FontSize(theme.FontCaption), s.TextColor(palMuted(r)), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
					})
				})
			},
		})
		p.buildAgentRowControls(r, readSM, snapMemo, name, openFresh)
	})
}

type rowCtrlSnap struct {
	modelLabel, thinkLabel, brandID, brandName   string
	modelMuted, thinkMuted, hasThinking, invalid bool
	disabled, customized                         bool
	scope                                        domain.AgentScope
}

func (p *Plugin) buildAgentRowControls(r ui.Reader[theme.Palette], readSM func() settingsMsg, snapMemo *ui.Memo[settingsSnap], name string, openFresh func(bool)) {
	st, store, menuSig := p.settings, p.Registry().Store(), p.settings.ensureMenuSig()
	ctrlMemo := ui.NewMemo(func() rowCtrlSnap {
		sn := snapMemo.Get()
		rec := sn.byName[name]
		ch, _ := store.Choice(name)
		mt := resolveModelAndThinking(p.app, rec.Definition, ch, sn.pctx.m, sn.pctx.sm)
		mLabel := rowModelTriggerLabel(ch, mt, sn.pctx.sm)
		brandID, brandName := "", ""
		tLabel := ""
		if ch.Model != "" {
			brandID, brandName = ch.Model, mLabel
			if mt.selectedModel != nil {
				brandID, brandName = mt.selectedModel.ModelID, mt.selectedModel.Name
			}
		}
		if len(mt.thinkingLevels) > 0 {
			tLabel = rowThinkingTriggerLabel(ch, mt, sn.pctx.m, sn.pctx.sm)
		}
		return rowCtrlSnap{
			modelLabel:  mLabel,
			thinkLabel:  tLabel,
			brandID:     brandID,
			brandName:   brandName,
			modelMuted:  ch.Model == "",
			thinkMuted:  ch.Thinking == "",
			hasThinking: len(mt.thinkingLevels) > 0,
			invalid:     mt.invalidModel || mt.invalidThinking,
			disabled:    store.IsDisabled(name),
			customized:  rec.Customized,
			scope:       rec.Scope,
		}
	})
	enabledSig := ui.NewSignal(!ctrlMemo.Peek().disabled)
	ui.Watch(func() bool { return !ctrlMemo.Get().disabled }, func(_, on bool) {
		if enabledSig.Peek() != on {
			enabledSig.Set(on)
		}
	})

	ui.Row().Key("subagents-ctrls-"+name).Style(
		s.NoShrink(true),
		s.Wrap(true),
		s.MaxWidth(s.Percent(100)),
		s.Align(s.Center),
		s.Gap(theme.Space6),
		s.Padding(theme.Space6, theme.Space12, theme.Space6, theme.Space16),
	).Children(func() {
		toggleMenu := func(target, other *string, isModel bool) {
			st.modelPicker.Close()
			if *target == name {
				*target = ""
			} else {
				*target = name
				*other = ""
				st.scopeMenuOpen = false
				if isModel {
					st.modelPicker.SetOpen(true)
				}
			}
			st.syncMenus()
			p.bumpOverlay()
		}
		modelLead := func(_ func() s.Color) {
			brandKeyFn := func() [2]string {
				c := ctrlMemo.Get()
				return [2]string{c.brandID, c.brandName}
			}
			ui.DynamicOn(brandKeyFn, func(b [2]string) {
				if b[0] != "" {
					modelpicker.BuildBrandIcon(b[0], b[1], 13)
				}
			})
		}
		buildCompactTrigger(r, compactTriggerSpec{
			Key:     "subagents-model-btn-" + name,
			AriaFn:  func() string { return name + " " + ctrlMemo.Get().modelLabel },
			TextFn:  func() string { return ctrlMemo.Get().modelLabel },
			Lead:    modelLead,
			MutedFn: func() bool { return ctrlMemo.Get().modelMuted },
			Open:    func() bool { return menuSig.Get() == "model:"+name },
			MaxW:    168,
			Anchor:  st.modelAnchor(name),
			OnClick: func() { toggleMenu(&st.modelMenuAgent, &st.thinkingMenuAgent, true) },
		})

		ui.Show(func() bool { return ctrlMemo.Get().hasThinking }, func() {
			thinkLead := func(fg func() s.Color) {
				ui.Icon(icons.Brain).Style(s.Width(13), s.Height(13), s.TextColor(fg), s.NoShrink(true))
			}
			buildCompactTrigger(r, compactTriggerSpec{
				Key:     "subagents-think-btn-" + name,
				AriaFn:  func() string { return name + " " + ctrlMemo.Get().thinkLabel },
				TextFn:  func() string { return ctrlMemo.Get().thinkLabel },
				Lead:    thinkLead,
				MutedFn: func() bool { return ctrlMemo.Get().thinkMuted },
				Open:    func() bool { return menuSig.Get() == "think:"+name },
				MaxW:    132,
				Anchor:  st.thinkingAnchor(name),
				OnClick: func() { toggleMenu(&st.thinkingMenuAgent, &st.modelMenuAgent, false) },
			})
		})
		ui.Show(func() bool { return ctrlMemo.Get().invalid }, func() {
			ui.Box().Key("subagents-alert-"+name).Style(
				s.Width(22),
				s.Height(22),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
			).Tooltip(func() string {
				return readSM().configUnavailableDetail
			}).Children(func() {
				ui.Icon(icons.TriangleAlert).Style(s.Width(15), s.Height(15), s.TextColor(palDanger(r)))
			})
		})
		form.Switch("subagents-sw-"+name, fmt.Sprintf(ui.Untrack(readSM).enableNamed, name), enabledSig, func(on bool) {
			_ = store.SetDisabled(name, !on)
			p.bumpUI(kit.DomainSettings, kit.DomainPlugins)
		}).Label(func() string { return fmt.Sprintf(readSM().enableNamed, name) })

		dupTip := func() string { return fmt.Sprintf(readSM().duplicateFor, name) }
		buildRowIconAction("subagents-copy-"+name, icons.Copy, dupTip, action.IconToneMuted, func() {
			openFresh(true)
		})
		p.buildRowRemoveButton(readSM, snapMemo, ctrlMemo, name)
	})
}
