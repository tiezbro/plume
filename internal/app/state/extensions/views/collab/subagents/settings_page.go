// settings_page.go 渲染子智能体角色设置页主视图（BuildSettings）：作用域切换、搜索过滤、分组列表与行内模型/思考/启停控制。
package subagents

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

type settingsRowCtrlSnap struct {
	selectedModel  string
	modelLabel     string
	followDefLabel string
	followDefHint  string
	thinkLabel     string
	engineIcon     string
	modelMuted     bool
	thinkMuted     bool
	hasThinking    bool
	invalid        bool
	disabled       bool
	customized     bool
	source         string
}

// BuildSettings 渲染子智能体角色设置页（V14），涵盖内置/用户/工作区三类角色作用域浏览与筛选、
// 自定义角色新建/编辑/覆盖/恢复/删除、工具策略与模型/思考强度配置；全部读写均经 v.Call 完成。
func BuildSettings(v pluginsurface.View, deps Deps) {
	c := ui.Current()
	r := theme.Reader()
	readM := settingsReadLocales(c)
	readSM := func() settingsTextSet { return settingsTextFor(readM()) }
	st := newSettingsState(v, deps, c)

	if v.Subscribe != nil {
		st.unsub = v.Subscribe(st.handleEvent)
	}
	if v.Shown != nil {
		first := true
		// 因为 ui.Watch 回调参数为 (next, prev) 且挂载期同步触发一次，所以用 first 守卫跳过首帧避免构建期写信号。
		ui.Watch(v.Shown.Get, func(cur, prev bool) {
			if first {
				first = false
				return
			}
			if prev && !cur {
				st.closeTransientOverlays()
			} else if !prev && cur {
				st.syncHostCatalog()
				st.fetchRoles(false)
			}
		})
	}
	ui.OnCleanup(st.cleanup)

	// 因为测试或宿主可能在 v.Call 内同步执行回调，所以通过 c.Post 延后到挂载帧外发起首次拉取，杜绝 OwnedWrites。
	if c != nil {
		c.Post(func() {
			if st.alive {
				st.fetchRoles(true)
			}
		})
	}

	snapMemo := ui.NewMemoFunc(func() settingsListSnap {
		_ = st.revSig.Get()
		return st.computeListSnap(st.querySig.Get())
	}, func(_, _ settingsListSnap) bool { return false })

	installedNames := ui.NewMemoFunc(func() []string { return settingsRoleNames(snapMemo.Get().installed) }, slices.Equal)
	builtinNames := ui.NewMemoFunc(func() []string { return settingsRoleNames(snapMemo.Get().builtins) }, slices.Equal)

	type bodyVis struct {
		err         string
		notice      string
		loading     bool
		emptySearch bool
		showInst    bool
		showBts     bool
	}
	visMemo := ui.NewMemo(func() bodyVis {
		sn := snapMemo.Get()
		return bodyVis{
			err: sn.errText, notice: sn.notice,
			loading:     sn.loading && len(sn.roles) == 0,
			emptySearch: sn.emptySearch, showInst: sn.showInst, showBts: sn.showBts,
		}
	})

	ui.Column().Key("subagents-settings").Style(s.Width(s.Fill), s.Gap(theme.Space16)).Children(func() {
		st.buildToolbar(r, readSM, snapMemo)

		ui.DynamicOn(func() string { return visMemo.Get().err }, func(errTxt string) {
			if errTxt == "" {
				return
			}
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
							st.bumpData()
							st.fetchRoles(true)
						},
					})
				},
			})
		})

		ui.Show(func() bool { return visMemo.Get().notice != "" }, func() {
			ui.Text(func() string { return visMemo.Get().notice }).Style(
				s.FontSize(theme.FontCaption), s.TextColor(settingsMuted(r)),
			)
		})

		ui.Show(func() bool { return visMemo.Get().loading }, func() {
			display.Card(display.CardSpec{Key: "subagents-loading", PadY: theme.Space24, PadX: theme.Space16}, func() {
				ui.Box().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(func() string { return readSM().loading }).Style(
						s.FontSize(theme.FontSmall), s.TextColor(settingsFaint(r)),
					)
				})
			})
		})

		ui.Show(func() bool { return !visMemo.Get().loading && visMemo.Get().emptySearch }, func() {
			display.Card(display.CardSpec{Key: "subagents-empty-search", PadY: theme.Space24, PadX: theme.Space16}, func() {
				ui.Box().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(func() string { return readSM().empty }).Style(
						s.FontSize(theme.FontSmall), s.TextColor(settingsFaint(r)),
					)
				})
			})
		})

		ui.Show(func() bool { return !visMemo.Get().loading && visMemo.Get().showInst }, func() {
			st.buildGroup(r, readM, readSM, snapMemo, installedNames, "installed", func() string { return readSM().groupInstalled }, true)
		})

		ui.Show(func() bool { return !visMemo.Get().loading && visMemo.Get().showBts }, func() {
			st.buildGroup(r, readM, readSM, snapMemo, builtinNames, "builtin", func() string { return readSM().groupBuiltin }, false)
		})
	})

	st.buildOverlays(r, readM, readSM)
}

func settingsBuildTabularCount(r ui.Reader[theme.Palette], countFn func() int) {
	ui.Text(func() string { return strconv.Itoa(countFn()) }).Style(
		s.Font("monospace"), s.FontFeatures("tnum"),
		s.FontSize(theme.FontCaption), s.TextColor(settingsFaint(r)),
	)
}

func settingsBuildCreateButton(key string, tone action.ButtonTone, readSM func() settingsTextSet, onClick func()) {
	action.Button(action.ButtonSpec{
		Key: key, Label: func() string { return readSM().create },
		Icon: icons.Plus, IconSize: 13, Tone: tone, Size: action.SizeMD, OnClick: onClick,
	})
}

func settingsBuildMetaTag(show func() bool, textFn func() string, attrs []s.Attr) {
	ui.Show(show, func() {
		ui.Text(textFn).Style(attrs...)
	})
}

func (st *settingsState) buildToolbar(
	r ui.Reader[theme.Palette],
	readSM func() settingsTextSet,
	snapMemo *ui.Memo[settingsListSnap],
) {
	scopeOpen := func() bool { return st.activeMenuSig.Get() == "scope" }
	scopeIconKind := ui.NewMemo(func() string { return snapMemo.Get().scopeMode })
	scopeTitleFn := func() string {
		sn := snapMemo.Get()
		sm := readSM()
		switch sn.scopeMode {
		case settingsSourceBuiltin:
			return sm.builtinScope
		case settingsSourceWorkspace:
			if sn.activeProj != nil && sn.activeProj.Name != "" {
				return sn.activeProj.Name
			}
			return sm.currentWS
		default:
			return sm.user
		}
	}

	ui.Row().Key("subagents-toolbar").Style(
		s.Width(s.Fill), s.Wrap(true), s.Justify(s.SpaceBetween), s.Align(s.Center),
		s.GapX(theme.Space10), s.GapY(theme.Space8),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space10), s.MaxWidth(s.Percent(100))).Children(func() {
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key: "subagents-scope-btn", Label: func() string { return readSM().projectScope },
				Tone: primitive.ToneOutline, Radius: primitive.RadiusBtn,
				Height: theme.HeightDefault, MaxWidth: 220, Padding: s.Padding(0, theme.Space10),
				Align: s.Center, Active: scopeOpen, Expanded: scopeOpen, Ref: &st.scopeBtn,
				OnClick: func() {
					st.scopeMenuOpen = !st.scopeMenuOpen
					st.modelMenuAgent = ""
					st.thinkingMenuAgent = ""
					st.syncMenus()
					st.bumpOverlay()
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MinWidth(0)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MinWidth(0), s.Shrink(1)).Children(func() {
							ui.DynamicOn(scopeIconKind.Get, func(mode string) {
								ic := icons.Monitor
								switch mode {
								case settingsSourceWorkspace:
									ic = icons.Folder
								case settingsSourceBuiltin:
									ic = icons.Bot
								}
								ui.Icon(ic).Style(s.Width(14), s.Height(14), s.TextColor(settingsInk(r)), s.NoShrink(true))
							})
							ui.Text(scopeTitleFn).Style(
								s.FontSize(theme.FontControl), s.TextColor(settingsInk(r)),
								s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
							)
						})
						rot := theme.AnimateToOrJump(func() float32 {
							if scopeOpen() {
								return 180
							}
							return 0
						}, ui.Animation{Duration: motion.DurationSmall, Ease: motion.EaseOutStrong}, theme.ReducedOf(r))
						ui.Icon(icons.ChevronDown).Style(
							s.Width(13), s.Height(13), s.TextColor(settingsFaint(r)), s.NoShrink(true),
							ui.LivePose(func() s.Transform { return s.Transform{Rotate: rot.Get()} }),
						)
					})
				},
			})
			ui.Box().Style(s.Width(1), s.Height(16), s.Background(settingsLine(r)), s.NoShrink(true))
			ui.Row().Style(s.Align(s.Baseline), s.Gap(theme.Space6), s.NoShrink(true)).Children(func() {
				ui.Text(func() string { return readSM().agentsTitle }).Style(
					s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium), s.TextColor(settingsInk(r)),
				)
				settingsBuildTabularCount(r, func() int { return snapMemo.Get().totalCount })
			})
		})

		ui.Box().Style(s.Grow(1), s.Basis(180), s.MinWidth(120), s.MaxWidth(240), s.MaxWidth(s.Percent(100))).Children(func() {
			ui.DynamicOn(st.localeTag, func(loc string) {
				smLoc := settingsTextFor(locales.In(loc))
				form.SearchBox(form.SearchBoxSpec{
					BoxKey: "subagents-search-box", InputKey: "subagents-search-in", ClearKey: "subagents-search-clear",
					Query: st.querySig, Label: smLoc.searchPlaceholder, Placeholder: smLoc.searchPlaceholder,
					Height: theme.HeightDefault, Ref: &st.searchHandle,
					OnChange: func(v string) { st.query = v },
				})
			})
		})
	})
}

func (st *settingsState) buildGroup(
	r ui.Reader[theme.Palette],
	readM func() locales.Messages,
	readSM func() settingsTextSet,
	snapMemo *ui.Memo[settingsListSnap],
	namesMemo *ui.Memo[[]string],
	groupKey string,
	titleFn func() string,
	showActions bool,
) {
	openCreate := func() {
		sn := snapMemo.Peek()
		st.openEditor(nil, false, sn.avatars)
	}

	ui.Column().Key("subagents-group-"+groupKey).Style(s.Width(s.Fill), s.Gap(theme.Space8)).Children(func() {
		ui.Row().Key("subagents-group-head-"+groupKey).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			ui.Row().Style(s.Align(s.Baseline), s.Gap(theme.Space6)).Children(func() {
				ui.Text(titleFn).Style(
					s.FontSize(theme.FontBody), s.FontWeight(theme.WeightSemibold), s.TextColor(settingsInk(r)),
				)
				settingsBuildTabularCount(r, func() int { return len(namesMemo.Get()) })
			})
			ui.Spacer()
			if showActions {
				ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true)).Children(func() {
					refreshTip := func() string { return readSM().refresh }
					settingsBuildRowIconAction("subagents-refresh", icons.RefreshCw, refreshTip, action.IconToneMuted, func() {
						st.errText = ""
						st.notice = ""
						st.bumpData()
						st.fetchRoles(false)
					})
					settingsBuildCreateButton("subagents-new", action.ToneOutline, readSM, openCreate)
				})
			}
		})

		ui.Show(func() bool { return len(namesMemo.Get()) == 0 }, func() {
			display.Card(display.CardSpec{Key: "subagents-empty-" + groupKey, PadY: 32, PadX: theme.Space24, Gap: theme.Space8}, func() {
				feedback.EmptyState(feedback.EmptySpec{
					Key:      "subagents-empty-state-" + groupKey,
					Title:    func() string { return readSM().empty },
					Subtitle: func() string { return readSM().emptyDetail },
					SubSize:  theme.FontCaption,
					Gap:      theme.Space8,
					Actions: func() {
						settingsBuildCreateButton("subagents-empty-new", action.TonePrimary, readSM, openCreate)
					},
				})
			})
		})

		ui.Show(func() bool { return len(namesMemo.Get()) > 0 }, func() {
			ui.Column().Key("subagents-list-"+groupKey).Style(
				s.Width(s.Fill), s.BorderWidth(1), s.Gap(1), s.Overflow(s.Clip),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
				}),
			).Dividers(s.Rule{Width: 1, Color: s.Palette.Border}).Children(func() {
				ui.For(namesMemo, func(name string) string { return name }, func(name string) {
					st.buildAgentRow(r, readM, readSM, snapMemo, name)
				})
			})
		})
	})
}

func (st *settingsState) buildAgentRow(
	r ui.Reader[theme.Palette],
	readM func() locales.Messages,
	readSM func() settingsTextSet,
	snapMemo *ui.Memo[settingsListSnap],
	name string,
) {
	openRole := func(copyMode bool) {
		sn := snapMemo.Peek()
		rec, ok := sn.byName[name]
		if !ok {
			return
		}
		st.errText = ""
		cp := rec.clone()
		st.openEditor(&cp, copyMode, sn.avatars)
	}

	avatarMemo := ui.NewMemo(func() display.Avatar { return settingsAvatarFor(snapMemo.Get().avatars, name) })
	editHovered := ui.NewSignal(false)
	hoverMood := func() display.AvatarMood { return settingsHoverMascotMood(name, editHovered.Get()) }
	metaAttr := []s.Attr{s.FontSize(theme.FontLabel), s.TextColor(settingsFaint(r)), s.SingleLine(true), s.NoShrink(true)}

	row := ui.Row().Key("subagents-row-"+name).Style(
		s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), theme.HoverOf(r),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			sn := snapMemo.Get()
			rowBg := settingsChooseColor(sn.highlight == name, cur.Accent.Alpha(theme.Lerp(0.08, 0.14, cur.DarkMix)), s.Transparent)
			return s.Of(s.Background(rowBg), s.When(editHovered, s.Background(cur.CardHover)))
		}),
	)

	row.Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: "subagents-edit-" + name, Label: func() string { return fmt.Sprintf(readSM().editNamed, name) },
			Tone: primitive.ToneBare, Padding: s.Padding(theme.Space12, theme.Space10, theme.Space12, theme.Space16),
			ExtraStyle: []s.Attr{
				s.Grow(1), s.Basis(220), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Overflow(s.Clip),
			},
			OnHover: editHovered.Set,
			OnClick: func() { openRole(false) },
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space12), s.MinWidth(0)).Children(func() {
					ui.DynamicOn(avatarMemo.Get, func(av display.Avatar) {
						display.AgentMascotStatic("subagents-row-av-"+name, av, 34, hoverMood, editHovered, name)
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.MinWidth(0)).Children(func() {
							ui.Text(name).Style(
								s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium),
								s.TextColor(settingsInk(r)), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
							)
							settingsBuildMetaTag(
								func() bool { return snapMemo.Get().byName[name].Source == settingsSourceWorkspace },
								func() string {
									sn := snapMemo.Get()
									sm := readSM()
									return settingsChooseStr(sn.activeProj != nil, sm.projectTag, sm.workspaceTag)
								},
								metaAttr,
							)
							settingsBuildMetaTag(
								func() bool { return snapMemo.Get().byName[name].isCustomized() },
								func() string { return readSM().builtinCustomised },
								metaAttr,
							)
							ui.Text(func() string {
								return settingsToolCountText(snapMemo.Get().byName[name], readSM())
							}).Style(metaAttr...)
						})
						ui.Text(func() string {
							sn := snapMemo.Get()
							sm := readSM()
							desc := settingsRoleDesc(sn.byName[name], sm.en)
							return settingsChooseStr(desc != "", desc, sm.noDescription)
						}).Style(
							s.FontSize(theme.FontCaption), s.TextColor(settingsMuted(r)),
							s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
						)
					})
				})
			},
		})
		st.buildAgentRowControls(r, readM, readSM, snapMemo, name, openRole)
	})
}

func (st *settingsState) buildAgentRowControls(
	r ui.Reader[theme.Palette],
	readM func() locales.Messages,
	readSM func() settingsTextSet,
	snapMemo *ui.Memo[settingsListSnap],
	name string,
	openRole func(bool),
) {
	ctrlMemo := ui.NewMemo(func() settingsRowCtrlSnap {
		sn := snapMemo.Get()
		rec := sn.byName[name]
		ch := st.choices[name]
		m := readM()
		sm := readSM()
		mt := settingsResolveModelThinking(st, rec, ch, m, sm)
		tLabel := ""
		if len(mt.thinkingLevels) > 0 {
			tLabel = settingsRowThinkingTriggerLabel(ch, mt, m, sm)
		}
		followLabel := sm.followMain
		if mt.definedModel != nil || strings.TrimSpace(mt.definedModelID) != "" {
			followLabel = sm.followDef
		}
		followHint := ""
		if mt.inheritedModel != nil && strings.TrimSpace(mt.inheritedModel.Name) != "" {
			followHint = mt.inheritedModel.Name
		} else if mt.definedModelID != "" {
			followHint = mt.definedModelID
		}
		return settingsRowCtrlSnap{
			selectedModel:  ch.Model,
			modelLabel:     settingsRowModelTriggerLabel(ch, mt, sm),
			followDefLabel: followLabel,
			followDefHint:  followHint,
			thinkLabel:     tLabel,
			engineIcon:     mt.engineIcon,
			modelMuted:     ch.Model == "",
			thinkMuted:     ch.Thinking == "",
			hasThinking:    len(mt.thinkingLevels) > 0,
			invalid:        mt.invalidModel || mt.invalidThinking,
			disabled:       st.disabled[name],
			customized:     rec.isCustomized(),
			source:         rec.Source,
		}
	})

	enabledSig := ui.NewSignal(!ctrlMemo.Peek().disabled)
	firstSync := true
	// 因为 ui.Watch 回调参数为 (next, prev) 且挂载期同步触发一次，所以用 firstSync 跳过首帧仅响应后续数据刷新。
	ui.Watch(func() bool { return !ctrlMemo.Get().disabled }, func(on, _ bool) {
		if firstSync {
			firstSync = false
			return
		}
		if enabledSig.Peek() != on {
			enabledSig.Set(on)
		}
	})

	ui.Row().Key("subagents-ctrls-"+name).Style(
		s.NoShrink(true), s.Wrap(true), s.MaxWidth(s.Percent(100)),
		s.Align(s.Center), s.Gap(theme.Space6), s.Padding(theme.Space6, theme.Space12, theme.Space6, theme.Space16),
	).Children(func() {
		toggleMenu := func(target, other *string) {
			if *target == name {
				*target = ""
			} else {
				*target = name
				*other = ""
				st.scopeMenuOpen = false
			}
			st.syncMenus()
			st.bumpOverlay()
		}

		st.buildRowModelControl(r, ctrlMemo, name, func() { toggleMenu(&st.modelMenuAgent, &st.thinkingMenuAgent) })

		ui.Show(func() bool { return ctrlMemo.Get().hasThinking }, func() {
			thinkLead := func(fg func() s.Color) {
				ui.Icon(icons.Brain).Style(s.Width(13), s.Height(13), s.TextColor(fg), s.NoShrink(true))
			}
			settingsBuildCompactTrigger(r, settingsCompactTriggerSpec{
				Key: "subagents-think-btn-" + name, AriaFn: func() string { return name + " " + ctrlMemo.Get().thinkLabel },
				TextFn: func() string { return ctrlMemo.Get().thinkLabel }, Lead: thinkLead,
				MutedFn: func() bool { return ctrlMemo.Get().thinkMuted },
				Open:    func() bool { return st.activeMenuSig.Get() == "think:"+name },
				MaxW:    132, Anchor: st.thinkingAnchor(name),
				OnClick: func() { toggleMenu(&st.thinkingMenuAgent, &st.modelMenuAgent) },
			})
		})

		ui.Show(func() bool { return ctrlMemo.Get().invalid }, func() {
			ui.Box().Key("subagents-alert-"+name).Style(
				s.Width(22), s.Height(22), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			).Tooltip(func() string { return readSM().configUnavailableDetail }).Children(func() {
				ui.Icon(icons.TriangleAlert).Style(s.Width(15), s.Height(15), s.TextColor(settingsDanger(r)))
			})
		})

		form.Switch(
			"subagents-sw-"+name,
			func() string { return fmt.Sprintf(readSM().enableNamed, name) },
			enabledSig,
			func(on bool) { st.setDisabled(name, !on) },
		)

		dupTip := func() string { return fmt.Sprintf(readSM().duplicateFor, name) }
		settingsBuildRowIconAction("subagents-copy-"+name, icons.Copy, dupTip, action.IconToneMuted, func() {
			openRole(true)
		})
		st.buildRowRemoveButton(readSM, snapMemo, ctrlMemo, name)
	})
}

func (st *settingsState) buildRowModelControl(
	r ui.Reader[theme.Palette],
	ctrlMemo *ui.Memo[settingsRowCtrlSnap],
	name string,
	onFallbackToggle func(),
) {
	if st.deps.ModelPicker != nil {
		ui.Box().Key("subagents-model-host-"+name).Style(s.MaxWidth(168), s.NoShrink(true)).Children(func() {
			ui.DynamicOn(func() string { return ctrlMemo.Get().selectedModel }, func(sel string) {
				st.deps.ModelPicker(ModelPickerOptions{
					Key:                "subagents-model-" + name,
					Selected:           sel,
					Compact:            true,
					Width:              168,
					FollowDefaultLabel: func() string { return ctrlMemo.Get().followDefLabel },
					FollowDefaultHint:  func() string { return ctrlMemo.Get().followDefHint },
					OnBeforeOpen: func() {
						st.closeAllMenus()
						st.bumpOverlay()
					},
					OnOpenChange: func(open bool) {
						st.hostModelPickerOpen = open
						st.syncChildOverlay()
					},
					OnSelect: func(modelID string) {
						// 切换模型时清空思考强度覆盖，防止不兼容档位残留。
						st.setChoice(name, strings.TrimSpace(modelID), "")
					},
				})
			})
		})
		return
	}

	modelLead := func(fg func() s.Color) {
		leadKeyFn := func() [2]string {
			c := ctrlMemo.Get()
			return [2]string{c.selectedModel, c.engineIcon}
		}
		ui.DynamicOn(leadKeyFn, func(k [2]string) {
			if k[0] == "" {
				return
			}
			ui.Icon(settingsEngineIcon(k[1])).Style(s.Width(13), s.Height(13), s.TextColor(fg), s.NoShrink(true))
		})
	}
	settingsBuildCompactTrigger(r, settingsCompactTriggerSpec{
		Key: "subagents-model-btn-" + name, AriaFn: func() string { return name + " " + ctrlMemo.Get().modelLabel },
		TextFn: func() string { return ctrlMemo.Get().modelLabel }, Lead: modelLead,
		MutedFn: func() bool { return ctrlMemo.Get().modelMuted },
		Open:    func() bool { return st.activeMenuSig.Get() == "model:"+name },
		MaxW:    168, Anchor: st.modelAnchor(name), OnClick: onFallbackToggle,
	})
}
