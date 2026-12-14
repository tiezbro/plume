// settings_overlays.go 挂载子智能体设置页的全部独立顶层浮层：作用域菜单、回退模型与思考档位菜单、编辑器弹窗、形象选择器与删除确认框。
package subagents

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/mascot"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type settingsCompactTriggerSpec struct {
	Key     string
	AriaFn  func() string
	TextFn  func() string
	Lead    func(func() s.Color)
	MutedFn func() bool
	Open    func() bool
	MaxW    float32
	Anchor  *ui.Element
	OnClick func()
}

func settingsBuildCompactTrigger(r ui.Reader[theme.Palette], spec settingsCompactTriggerSpec) {
	fgFn := func() s.Color {
		cur := r.Get()
		return settingsChooseColor(spec.MutedFn(), cur.InkMuted, cur.Ink)
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:      spec.Key,
		Label:    spec.AriaFn,
		Tone:     primitive.ToneBare,
		Radius:   primitive.RadiusBtn,
		Height:   theme.HeightMD,
		MaxWidth: spec.MaxW,
		Padding:  s.Padding(0, theme.Space8),
		Align:    s.Center,
		Expanded: spec.Open,
		Ref:      spec.Anchor,
		ExtraStyle: []s.Attr{
			s.BorderWidth(1),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.BorderColor(cur.LineSoft),
					s.Hover(s.Background(cur.CardHover)),
					s.When(spec.Open, s.Background(cur.CardHover), s.BorderColor(cur.Accent.Alpha(0.5))),
				)
			}),
			theme.HoverOf(r),
		},
		OnClick: spec.OnClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space4), s.MinWidth(0)).Children(func() {
				if spec.Lead != nil {
					spec.Lead(fgFn)
				}
				ui.Text(spec.TextFn).Style(
					s.FontSize(theme.FontCaption),
					s.TextColor(fgFn),
					s.SingleLine(true),
					s.Shrink(1),
					s.MinWidth(0),
				)
				ui.Icon(icons.ChevronDown).Style(s.Width(12), s.Height(12), s.TextColor(settingsFaint(r)), s.NoShrink(true))
			})
		},
	})
}

func settingsBuildIconMenuItem(key, title, subtitle string, icon *ui.SVG, selected bool, onClick func()) {
	overlay.MenuItem(overlay.MenuItemSpec{
		Key:      key,
		Title:    title,
		Subtitle: subtitle,
		Icon:     icon,
		IconSize: 14,
		Selected: func() bool { return selected },
		OnClick:  onClick,
	})
}

func settingsBuildRowIconAction(
	key string,
	icon *ui.SVG,
	tipFn func() string,
	tone action.IconTone,
	onClick func(),
) {
	action.IconButton(action.IconSpec{
		Key:      key,
		Icon:     icon,
		Label:    tipFn,
		Tooltip:  tipFn,
		Size:     theme.HeightMD,
		IconSize: 13.5,
		Tone:     tone,
		OnClick:  onClick,
	})
}

func (st *settingsState) buildRowRemoveButton(
	readSM func() settingsTextSet,
	snapMemo *ui.Memo[settingsListSnap],
	ctrlMemo *ui.Memo[settingsRowCtrlSnap],
	name string,
) {
	type rmKey struct {
		source     string
		customized bool
	}
	rmKeyFn := func() rmKey {
		c := ctrlMemo.Get()
		return rmKey{source: c.source, customized: c.customized}
	}

	ui.DynamicOn(rmKeyFn, func(rk rmKey) {
		if rk.source == settingsSourceBuiltin || rk.source == "" {
			return
		}
		if rk.customized {
			tipFn := func() string {
				sm := readSM()
				fmtStr := settingsChooseStr(rk.source == settingsSourceWorkspace, sm.removeOverrideFor, sm.restoreFor)
				return fmt.Sprintf(fmtStr, name)
			}
			settingsBuildRowIconAction("subagents-restore-"+name, icons.RotateCcw, tipFn, action.IconToneMuted, func() {
				delCWD := ""
				if rk.source == settingsSourceWorkspace {
					delCWD = st.projectPath
				}
				st.deleteRole(name, rk.source, delCWD, false, readSM())
			})
			return
		}

		delTip := func() string { return fmt.Sprintf(readSM().deleteFor, name) }
		settingsBuildRowIconAction("subagents-del-"+name, icons.Trash2, delTip, action.IconToneDangerHover, func() {
			if rec, ok := snapMemo.Peek().byName[name]; ok {
				cp := rec.clone()
				st.deleteTarget = &cp
				st.deleteFromEditor = false
				st.closeAllMenus()
				st.bumpOverlay()
			}
		})
	})
}

func (st *settingsState) localeTag() string {
	if st.ctx != nil {
		if loc := strings.TrimSpace(st.ctx.Locale()); loc != "" {
			return loc
		}
	}
	return "zh-Hans"
}

func (st *settingsState) buildOverlays(
	r ui.Reader[theme.Palette],
	readM func() locales.Messages,
	readSM func() settingsTextSet,
) {
	type scopeKey struct {
		open bool
		loc  string
	}
	scopeMemo := ui.NewMemo(func() scopeKey {
		_ = st.overlaySig.Get()
		if !st.scopeMenuOpen {
			return scopeKey{}
		}
		return scopeKey{open: true, loc: st.localeTag()}
	})
	ui.DynamicOn(scopeMemo.Get, func(k scopeKey) {
		if k.open {
			st.buildScopePopover(settingsTextFor(locales.In(k.loc)))
		}
	})

	type agentMenuKey struct {
		agent string
		loc   string
	}
	modelMemo := ui.NewMemo(func() agentMenuKey {
		_ = st.overlaySig.Get()
		if st.modelMenuAgent == "" {
			return agentMenuKey{}
		}
		return agentMenuKey{agent: st.modelMenuAgent, loc: st.localeTag()}
	})
	ui.DynamicOn(modelMemo.Get, func(k agentMenuKey) {
		if k.agent != "" {
			m := locales.In(k.loc)
			st.buildFallbackModelPopover(m, settingsTextFor(m), k.agent)
		}
	})

	thinkMemo := ui.NewMemo(func() agentMenuKey {
		_ = st.overlaySig.Get()
		if st.thinkingMenuAgent == "" {
			return agentMenuKey{}
		}
		return agentMenuKey{agent: st.thinkingMenuAgent, loc: st.localeTag()}
	})
	ui.DynamicOn(thinkMemo.Get, func(k agentMenuKey) {
		if k.agent != "" {
			m := locales.In(k.loc)
			st.buildThinkingPopover(m, settingsTextFor(m), k.agent)
		}
	})

	editorMemo := ui.NewMemo(func() *settingsEditorState {
		_ = st.overlaySig.Get()
		return st.editor
	})
	ui.DynamicOn(editorMemo.Get, func(ed *settingsEditorState) {
		if ed == nil {
			return
		}
		st.buildAgentEditorDialog(r, readSM, ed)

		edScopeMemo := ui.NewMemo(func() scopeKey {
			if !ed.scopeOpenSig.Get() {
				return scopeKey{}
			}
			return scopeKey{open: true, loc: st.localeTag()}
		})
		ui.DynamicOn(edScopeMemo.Get, func(k scopeKey) {
			if k.open {
				st.buildEditorScopePopover(settingsTextFor(locales.In(k.loc)), ed)
			}
		})

		ui.Show(ed.avatarPickerOpenSig.Get, func() {
			st.buildAvatarPickerPopover(readM, readSM, ed)
		})
	})

	type delKey struct {
		target *settingsRoleSpec
		loc    string
	}
	delMemo := ui.NewMemo(func() delKey {
		_ = st.overlaySig.Get()
		if st.deleteTarget == nil {
			return delKey{}
		}
		return delKey{target: st.deleteTarget, loc: st.localeTag()}
	})
	ui.DynamicOn(delMemo.Get, func(k delKey) {
		if k.target != nil {
			st.buildDeleteConfirmDialog(settingsTextFor(locales.In(k.loc)), k.target)
		}
	})
}

func (st *settingsState) buildScopePopover(sm settingsTextSet) {
	activeProj := st.activeProject()
	choose := func(mode, nextPath string) {
		st.scopeMode = mode
		st.projectPath = nextPath
		st.scopeMenuOpen = false
		st.errText = ""
		st.notice = ""
		st.syncMenus()
		st.bumpOverlay()
		st.bumpData()
		st.fetchRoles(false)
	}

	overlay.Popover(overlay.PopoverSpec{
		Key:       "subagents-scope-popover",
		Anchor:    st.scopeBtn,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignStart,
		Width:     overlay.PopoverWidthDefault,
		MaxHeight: overlay.PopoverMaxHeight,
		Surface:   overlay.SurfaceMenu,
		Role:      ui.RoleMenu,
		Label:     func() string { return sm.projectScope },
		OnClose: func() {
			st.scopeMenuOpen = false
			st.syncMenus()
			st.bumpOverlay()
		},
		Body: func(_ ui.Element) {
			settingsBuildIconMenuItem(
				"subagents-scope-user",
				sm.user,
				"",
				icons.Monitor,
				st.scopeMode == settingsSourceUser,
				func() { choose(settingsSourceUser, "") },
			)
			settingsBuildIconMenuItem(
				"subagents-scope-builtin",
				sm.builtinScope,
				"",
				icons.Bot,
				st.scopeMode == settingsSourceBuiltin,
				func() { choose(settingsSourceBuiltin, "") },
			)
			overlay.MenuSeparator()
			overlay.MenuSection("subagents-scope-ws", sm.workspace, theme.Space4)
			if len(st.projects) > 0 {
				for idx, ch := range st.projects {
					p := ch.Path
					selected := st.scopeMode == settingsSourceWorkspace && activeProj != nil && activeProj.Path == p
					settingsBuildIconMenuItem(
						fmt.Sprintf("subagents-scope-proj-%d", idx),
						ch.Name,
						"",
						icons.Folder,
						selected,
						func() { choose(settingsSourceWorkspace, p) },
					)
				}
			} else {
				settingsBuildIconMenuItem(
					"subagents-scope-ws-current",
					sm.currentWS,
					"",
					icons.Folder,
					st.scopeMode == settingsSourceWorkspace,
					func() { choose(settingsSourceWorkspace, st.activeCWD) },
				)
			}
		},
	})
}

func (st *settingsState) roleByName(name string) settingsRoleSpec {
	for _, r := range st.roles {
		if r.Name == name {
			return r
		}
	}
	return settingsRoleSpec{Name: name}
}

func (st *settingsState) buildFallbackModelPopover(m locales.Messages, sm settingsTextSet, name string) {
	role := st.roleByName(name)
	ch := st.choices[name]
	mt := settingsResolveModelThinking(st, role, ch, m, sm)
	inheritTitle := settingsChooseStr(mt.definedModel != nil || mt.definedModelID != "", sm.followDef, sm.followMain)
	inheritSub := ""
	if mt.inheritedModel != nil {
		inheritSub = mt.inheritedModel.Name
	}

	pick := func(modelID string) {
		st.modelMenuAgent = ""
		st.syncMenus()
		st.bumpOverlay()
		// 切换模型时清空思考强度覆盖，防止不兼容档位残留。
		st.setChoice(name, strings.TrimSpace(modelID), "")
	}

	overlay.Popover(overlay.PopoverSpec{
		Key:       "subagents-model-popover",
		Anchor:    *st.modelAnchor(name),
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignEnd,
		Width:     overlay.PopoverWidthWide,
		MaxHeight: overlay.PopoverMaxHeight,
		Surface:   overlay.SurfaceMenu,
		Role:      ui.RoleMenu,
		Label:     func() string { return name },
		OnClose: func() {
			st.modelMenuAgent = ""
			st.syncMenus()
			st.bumpOverlay()
		},
		Body: func(_ ui.Element) {
			settingsBuildIconMenuItem(
				"subagents-model-opt-default",
				inheritTitle,
				inheritSub,
				icons.Sparkles,
				ch.Model == "",
				func() { pick("") },
			)
			if len(st.models) > 0 {
				overlay.MenuSeparator()
				for idx, opt := range st.models {
					mdl := opt
					title := settingsChooseStr(strings.TrimSpace(mdl.Name) != "", mdl.Name, mdl.ID)
					sub := strings.TrimSpace(mdl.Provider)
					ic := icons.Bot
					if prov := settingsProviderOfModel(mdl.ID, &mdl); prov != "" && st.deps.EngineMeta != nil {
						if disp, iconName, ok := st.deps.EngineMeta(prov); ok {
							if disp != "" {
								sub = disp
							}
							ic = settingsEngineIcon(iconName)
						}
					}
					selected := ch.Model == mdl.ID || (mdl.ModelID != "" && ch.Model == mdl.ModelID)
					settingsBuildIconMenuItem(
						fmt.Sprintf("subagents-model-opt-%d", idx),
						title,
						sub,
						ic,
						selected,
						func() { pick(mdl.ID) },
					)
				}
			}
		},
	})
}

func (st *settingsState) buildThinkingPopover(m locales.Messages, sm settingsTextSet, name string) {
	role := st.roleByName(name)
	ch := st.choices[name]
	mt := settingsResolveModelThinking(st, role, ch, m, sm)
	if len(mt.thinkingLevels) == 0 {
		return
	}

	pick := func(thinking string) {
		st.thinkingMenuAgent = ""
		st.syncMenus()
		st.bumpOverlay()
		st.setChoice(name, ch.Model, thinking)
	}

	overlay.Popover(overlay.PopoverSpec{
		Key:       "subagents-think-popover",
		Anchor:    *st.thinkingAnchor(name),
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignEnd,
		Width:     overlay.PopoverWidthDefault,
		MaxHeight: overlay.PopoverMaxHeight,
		Surface:   overlay.SurfaceMenu,
		Role:      ui.RoleMenu,
		Label:     func() string { return name },
		OnClose: func() {
			st.thinkingMenuAgent = ""
			st.syncMenus()
			st.bumpOverlay()
		},
		Body: func(_ ui.Element) {
			defaultTitle := fmt.Sprintf(sm.defaultThinking, mt.fallbackThinkingLabel)
			settingsBuildIconMenuItem(
				"subagents-think-opt-default",
				defaultTitle,
				"",
				icons.Brain,
				ch.Thinking == "",
				func() { pick("") },
			)
			if mt.invalidThinking && ch.Thinking != "" {
				overlay.MenuItem(overlay.MenuItemSpec{
					Key:      "subagents-think-opt-invalid",
					Title:    sm.levelUnavailable,
					Subtitle: ch.Thinking,
					Selected: func() bool { return true },
					Disabled: true,
				})
			}
			overlay.MenuSeparator()
			for idx, lv := range mt.thinkingLevels {
				opt := lv
				id := opt.ID
				settingsBuildIconMenuItem(
					fmt.Sprintf("subagents-think-opt-%d", idx),
					settingsThinkingOptionLabel(opt, m, sm),
					opt.Detail,
					icons.Brain,
					ch.Thinking == id,
					func() { pick(id) },
				)
			}
		},
	})
}

func (st *settingsState) buildEditorScopePopover(sm settingsTextSet, ed *settingsEditorState) {
	choose := func(sc string) {
		ed.setScope(sc)
		ed.setScopeOpen(false)
		ed.setLeaving(false)
	}

	overlay.Popover(overlay.PopoverSpec{
		Key:       "subagents-ed-scope-popover",
		Anchor:    ed.scopeBtn,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignEnd,
		Width:     200,
		Surface:   overlay.SurfaceMenu,
		Role:      ui.RoleMenu,
		Label:     func() string { return sm.scopeLabel },
		OnClose:   func() { ed.setScopeOpen(false) },
		Body: func(_ ui.Element) {
			settingsBuildIconMenuItem(
				"subagents-ed-scope-user",
				sm.allProjects,
				"",
				icons.Monitor,
				ed.scope == settingsSourceUser,
				func() { choose(settingsSourceUser) },
			)
			if ed.project != "" {
				projTitle := settingsChooseStr(ed.projectName != "", ed.projectName, sm.currentProject)
				settingsBuildIconMenuItem(
					"subagents-ed-scope-project",
					projTitle,
					"",
					icons.Folder,
					ed.scope == settingsSourceWorkspace,
					func() { choose(settingsSourceWorkspace) },
				)
			}
		},
	})
}

func (st *settingsState) buildAvatarPickerPopover(
	readM func() locales.Messages,
	readSM func() settingsTextSet,
	ed *settingsEditorState,
) {
	overlay.Popover(overlay.PopoverSpec{
		Key:       "subagents-avatar-picker",
		Anchor:    ed.avatarBtn,
		Placement: overlay.PlacementBottom,
		Align:     overlay.AlignStart,
		Width:     344,
		Surface:   overlay.SurfacePanel,
		NoScroll:  true,
		Role:      ui.RoleDialog,
		Label:     func() string { return readSM().pickAvatar },
		OnClose:   func() { ed.setAvatarPickerOpen(false) },
		Body: func(_ ui.Element) {
			keyFn := func() [2]string {
				return [2]string{ed.avatarSig.Get(), st.localeTag()}
			}
			ui.DynamicOn(keyFn, func(k [2]string) {
				m := locales.In(k[1])
				sm := settingsTextFor(m)
				display.MascotPicker(display.MascotPickerSpec{
					Key:        "subagents-av",
					Current:    settingsEditorFace(ed),
					PreviewSig: ed.previewStateSig,
					CheckIcon:  icons.Check,
					Owners:     ed.owners,
					Labels: display.MascotPickerLabels{
						ShapesTitle:  sm.avatarShapes,
						ColorsTitle:  sm.avatarColors,
						PreviewTitle: m.MascotPreviewLabel(),
						TakenFmt:     sm.avatarTaken,
						FamilyName: func(v mascot.Variant) string {
							switch v {
							case mascot.VariantGhost:
								return m.MascotFamilyGhost()
							case mascot.VariantCube:
								return m.MascotFamilyCube()
							case mascot.VariantPixel:
								return m.MascotFamilyPixel()
							default:
								return m.MascotFamilyPebble()
							}
						},
						ColorName: func(c display.AvatarColor) string {
							return settingsColorDisplayName(c, sm.en)
						},
						StateName: func(ms mascot.State) string {
							switch ms {
							case mascot.StateListening:
								return m.MascotStateListening()
							case mascot.StateThinking:
								return m.MascotStateThinking()
							case mascot.StateWriting:
								return m.MascotStateWriting()
							case mascot.StateDone:
								return m.MascotStateDone()
							case mascot.StateError:
								return m.MascotStateError()
							case mascot.StateStopped:
								return m.MascotStateStopped()
							default:
								return m.MascotStateIdle()
							}
						},
					},
					OnSelect: func(cand display.Avatar) {
						ed.setAvatar(display.FormatAvatar(cand))
						ed.setLeaving(false)
					},
				})
			})
		},
	})
}

func (st *settingsState) buildDeleteConfirmDialog(sm settingsTextSet, target *settingsRoleSpec) {
	name := target.Name
	overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
		BackdropKey:  "subagents-del-backdrop",
		DialogKey:    "subagents-del-confirm",
		Title:        fmt.Sprintf(sm.removeConfirm, name),
		Detail:       sm.removeDetail,
		CancelKey:    "subagents-del-cancel",
		CancelLabel:  func() string { return sm.cancel },
		ConfirmKey:   "subagents-del-ok",
		ConfirmLabel: sm.moveToTrash,
		ConfirmTone:  overlay.DialogToneDanger,
		OnCancel: func() {
			st.clearDeleteTarget()
			st.bumpOverlay()
		},
		OnConfirm: func() {
			fromEditor := st.deleteFromEditor
			delScope := target.Source
			delCWD := ""
			if delScope == settingsSourceWorkspace {
				delCWD = st.projectPath
			}
			st.clearDeleteTarget()
			st.bumpOverlay()
			st.deleteRole(name, delScope, delCWD, fromEditor, sm)
		},
	})
}
