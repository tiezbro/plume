// ext_hub_skills.go 按 Electron 原版（skills/src/ui.tsx + skills.css）1:1 渲染「插件市场 › 技能 › 已安装」：
// 可展开「查看/收起」失败与规范告警条、无框语义分组头（项目/个人/来自插件/其他目录）、
// 响应式 1/2/3 列等宽技能卡片网格（40px 图标、2 行说明截断、悬停淡入操作图标、禁用态淡化）与合集卡片。
package extensions

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	extmarket "plume/internal/app/sidebar/extensions/market"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/core/commands/skills"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/theme"
)

type skillDirGroup struct {
	id, title, root string
	items           []skills.Skill
}

func buildSkillsTab(st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, colsFn func() int, ic Icons) {
	lc := extmarket.NewLiveColors()
	type skillsModeKey struct {
		mode           uint8 // 0=sections, 1=drill, 2=empty, 3=nomatch
		drillID, query string
	}
	modeMemo := ui.NewMemo(func() skillsModeKey {
		query, drillID := sig.SkillsQuery.Get(), sig.DrillCollectionID.Get()
		_ = sig.Rev.Get()
		res := host.skillResult()
		if drillID != "" {
			return skillsModeKey{mode: 1, drillID: drillID}
		}
		allVis := stateext.VisibleSkills(res, "")
		vis := stateext.VisibleSkills(res, query)
		conflicts := stateext.VisibleConflicts(res.Conflicts, query)
		if len(allVis) == 0 && len(conflicts) == 0 {
			return skillsModeKey{mode: 2}
		}
		if len(vis) == 0 && len(conflicts) == 0 {
			return skillsModeKey{mode: 3, query: strings.TrimSpace(query)}
		}
		return skillsModeKey{mode: 0}
	})
	type sectionEntry struct {
		kind            uint8 // 0=dir, 1=pluginBundles
		id, title, root string
	}
	sectionsMemo := ui.NewMemoFunc(func() []sectionEntry {
		query := sig.SkillsQuery.Get()
		_ = sig.Rev.Get()
		proj, personal, bundles, others := partitionVisibleSkills(stateext.VisibleSkills(host.skillResult(), query), host.PersonalSkillsDir)
		var out []sectionEntry
		for _, g := range append(proj, personal...) {
			out = append(out, sectionEntry{id: g.id, title: g.title, root: g.root})
		}
		if len(bundles) > 0 {
			out = append(out, sectionEntry{kind: 1, id: "plugins"})
		}
		for _, g := range others {
			out = append(out, sectionEntry{id: g.id, title: g.title, root: g.root})
		}
		return out
	}, slices.Equal)

	ui.Column().Key("ext-skills-installed").Style(style.Width(style.Fill), style.Padding(theme.Space20, 0, 0, 0), style.Gap(theme.Space24)).Children(func() {
		ui.DynamicOn(func() string {
			_ = sig.Rev.Get()
			var b strings.Builder
			for _, d := range host.skillResult().Diagnostics {
				if d.Problem != skills.SkillProblemShadowed {
					b.WriteString(d.Path + ":" + string(d.Problem) + "\x00")
				}
			}
			return b.String()
		}, func(k string) {
			if k != "" {
				buildSkillDiagnosticNotices(st, sig, host.skillResult().Diagnostics, ic)
			}
		})
		ui.DynamicOn(modeMemo.Get, func(mk skillsModeKey) {
			switch mk.mode {
			case 1:
				buildSkillCollectionDrillView(lc, st, sig, host, colsFn, ic)
				return
			case 2:
				buildSkillsEmptyBox(lc, "暂无已安装技能", locales.ExtSkillsEmpty(), host.PersonalSkillsDir)
				return
			case 3:
				buildSkillsEmptyBox(lc, locales.ExtSkillsNoMatch(), fmt.Sprintf("搜索关键词：%q", mk.query), "")
				return
			}
			ui.For(sectionsMemo, func(sec sectionEntry) string { return sec.id }, func(sec sectionEntry) {
				if sec.kind == 1 {
					buildSkillPluginBundlesSection(lc, st, sig, host, colsFn)
					return
				}
				buildSkillDirSection(lc, st, sig, host, colsFn, sec.id, sec.title, sec.root, ic)
			})
			ui.DynamicOn(func() string {
				q := sig.SkillsQuery.Get()
				_ = sig.Rev.Get()
				var b strings.Builder
				for _, c := range stateext.VisibleConflicts(host.skillResult().Conflicts, q) {
					b.WriteString(c.Name + ":" + c.Winner.Path)
					for _, sh := range c.Shadowed {
						b.WriteString("," + sh.Path)
					}
					b.WriteByte('\x00')
				}
				return b.String()
			}, func(ck string) {
				if ck != "" {
					buildSkillConflictsSection(st, sig, host, stateext.VisibleConflicts(host.skillResult().Conflicts, sig.SkillsQuery.Peek()), ic)
				}
			})
		})
	})
}

func lookupSkillDirGroup(host HubHost, query, grpID string) skillDirGroup {
	proj, personal, _, others := partitionVisibleSkills(stateext.VisibleSkills(host.skillResult(), query), host.PersonalSkillsDir)
	for _, list := range [][]skillDirGroup{proj, personal, others} {
		for _, g := range list {
			if g.id == grpID {
				return g
			}
		}
	}
	return skillDirGroup{id: grpID}
}

func buildSkillDirSection(
	lc extmarket.LiveColors,
	st *stateext.HubState,
	sig *extmarket.HubSignals,
	host HubHost,
	colsFn func() int,
	grpID, title, root string,
	ic Icons,
) {
	anyOnFn := func() bool {
		_ = sig.Rev.Get()
		for _, sk := range lookupSkillDirGroup(host, sig.SkillsQuery.Get(), grpID).items {
			if sk.Enabled {
				return true
			}
		}
		return false
	}
	ui.Column().Key("ext-skill-sec-" + grpID).Style(style.Width(style.Fill)).Children(func() {
		ui.DynamicOn(func() int {
			_ = sig.Rev.Get()
			return len(lookupSkillDirGroup(host, sig.SkillsQuery.Get(), grpID).items)
		}, func(cnt int) {
			initGrp := lookupSkillDirGroup(host, sig.SkillsQuery.Peek(), grpID)
			colID := ""
			if len(initGrp.items) > 0 {
				colID = initGrp.items[0].Collection
			}
			extmarket.BuildShelfHeader("ext-skill-hd-"+grpID, title, cnt, root, true, func() {
				if colID != "" && host.OnToggleCollection != nil {
					action.Button(action.ButtonSpec{
						Key:  "ext-skill-group-toggle-" + grpID,
						Tone: action.ToneGhost,
						Size: action.SizeSM,
						Label: func() string {
							if anyOnFn() {
								return "全部关闭"
							}
							return "全部开启"
						},
						OnClick: func() { toggleCollection(st, sig, host, colID, !ui.Untrack(anyOnFn)) },
					})
				}
				if root != "" && host.OnOpenPath != nil {
					action.Button(action.ButtonSpec{
						Key:   "ext-skill-group-dir-" + grpID,
						Label: func() string { return "打开目录" },
						Tone:  action.ToneGhost,
						Size:  action.SizeSM,
						OnClick: func() {
							applyHubErr(st, host.OnOpenPath(root))
							sig.SyncFromState()
						},
					})
				}
			})
		})
		extmarket.BuildIDGrid("ext-skill-grid-"+grpID, colsFn, func() []string {
			q := sig.SkillsQuery.Get()
			_ = sig.Rev.Get()
			return skillPathsOf(lookupSkillDirGroup(host, q, grpID).items)
		}, func(path string) { buildSkillCard(lc, st, sig, host, path, ic) })
	})
}

func buildSkillPluginBundlesSection(lc extmarket.LiveColors, st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, colsFn func() int) {
	readBundles := func(q string) []skillDirGroup {
		_, _, bundles, _ := partitionVisibleSkills(stateext.VisibleSkills(host.skillResult(), q), host.PersonalSkillsDir)
		return bundles
	}
	bundleCountFn := extmarket.OnRev(sig.Rev, func() int {
		return len(readBundles(sig.SkillsQuery.Get()))
	})
	ui.Column().Key("ext-skill-sec-plugins").Style(style.Width(style.Fill)).Children(func() {
		ui.DynamicOn(bundleCountFn, func(cnt int) {
			extmarket.BuildShelfHeader("ext-skill-hd-plugins", "来自插件", cnt, "", false, nil)
		})
		extmarket.BuildIDGrid("ext-skill-grid-plugins", colsFn, func() []string {
			q := sig.SkillsQuery.Get()
			_ = sig.Rev.Get()
			bundles := readBundles(q)
			ids := make([]string, len(bundles))
			for i, b := range bundles {
				ids[i] = b.id
			}
			return ids
		}, func(bid string) { buildSkillBundleCard(lc, st, sig, host, bid) })
	})
}

func buildSkillBundleCard(lc extmarket.LiveColors, st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, bundleGroupID string) {
	lookup := func() (skillDirGroup, bool) {
		_, _, bundles, _ := partitionVisibleSkills(stateext.VisibleSkills(host.skillResult(), sig.SkillsQuery.Peek()), host.PersonalSkillsDir)
		for _, b := range bundles {
			if b.id == bundleGroupID {
				return b, true
			}
		}
		return skillDirGroup{}, false
	}
	grp, ok := lookup()
	if !ok {
		return
	}
	anyOn, colID, desc, bundleRoot, bundleID := false, grp.id, "", "", grp.id
	names := make([]string, 0, len(grp.items))
	for _, sk := range grp.items {
		anyOn = anyOn || sk.Enabled
		names = append(names, sk.Name)
		if sk.Collection != "" {
			colID = sk.Collection
		}
		if sk.Plugin != nil {
			if desc == "" {
				desc = sk.Plugin.Description
			}
			if bundleRoot == "" && sk.Plugin.Root != "" {
				bundleRoot = filepath.Clean(sk.Plugin.Root)
			}
			if sk.Plugin.ID != "" {
				bundleID = sk.Plugin.ID
			}
		}
	}
	if desc == "" {
		desc = strings.Join(names, ", ")
	}
	swSig := ui.NewSignal(anyOn)
	extmarket.SyncSignalOnRev(sig.Rev, swSig, func() bool {
		if cur, ok := lookup(); ok {
			for _, sk := range cur.items {
				if sk.Enabled {
					return true
				}
			}
			return false
		}
		return swSig.Peek()
	})
	dimmedFn := func() bool { return !swSig.Get() }
	ui.Row().Key("ext-skill-bundle-"+grp.id).Style(
		style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(92), style.Padding(theme.Space12, theme.Space12+2), style.Gap(theme.Space12),
		style.Radius(func() float32 { return lc.R.Get().RCard }), style.Align(style.Start), extmarket.CardInteractiveStyle(false),
	).Children(func() {
		extmarket.BuildEntryIconDynamic(grp.title, st.Market.IconForEntryOrID(bundleID, bundleRoot, ""), 40, lc.R.Peek().RBtn, dimmedFn)
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(theme.Space4)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(theme.Space6), style.MinHeight(26)).Children(func() {
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:        "ext-skill-bundle-open-" + grp.id,
					Label:      func() string { return grp.title },
					Tone:       primitive.ToneBare,
					ExtraStyle: []style.Attr{style.Grow(1), style.MinWidth(0)},
					OnClick: func() {
						st.EnterCollection(colID)
						sig.SyncFromState()
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Text(grp.title).Style(
							style.FontSize(theme.FontTitle), style.FontWeight(style.Weight(theme.WeightMedium)),
							style.TextColor(dimColor(lc.R, dimmedFn, true)),
							style.SingleLine(true), style.Width(style.Fill),
						)
					},
				})
				ui.Box().Style(style.Padding(1, theme.Space6), style.NoShrink(true), theme.StyleOf(lc.R, func(cur theme.Palette) style.Attr {
					return style.Of(style.Radius(cur.RXS), style.Background(cur.Violet.Alpha(0.14)))
				})).Children(func() {
					ui.Text(func() string {
						_ = sig.Rev.Get()
						if cur, ok := lookup(); ok {
							return fmt.Sprintf("%d 技能", len(cur.items))
						}
						return fmt.Sprintf("%d 技能", len(grp.items))
					}).Style(style.FontSize(theme.FontCaption), style.TextColor(theme.ColorOf(lc.R, func(cur theme.Palette) style.Color { return cur.Violet })), style.SingleLine(true))
				})
				form.Switch("ext-skill-col-sw-"+colID, grp.title+" "+locales.ExtCollectionEnableAll(), swSig, func(next bool) { toggleCollection(st, sig, host, colID, next) })
			})
			ui.Text(desc).Style(style.FontSize(theme.FontControl), style.LineHeight(1.48), style.MaxLines(2), style.TextColor(dimColor(lc.R, dimmedFn, false)))
		})
	})
}

func buildSkillCard(lc extmarket.LiveColors, st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, skillPath string, ic Icons) {
	res := host.skillResult()
	sk, ok := findSkillByPath(res, skillPath)
	if !ok {
		return
	}
	problems := indexWarnedDiagnostics(res.Diagnostics)[sk.Path]
	swSig := ui.NewSignal(sk.Enabled)
	extmarket.SyncSignalOnRev(sig.Rev, swSig, func() bool {
		if cur, ok := findSkillByPath(host.skillResult(), skillPath); ok {
			return cur.Enabled
		}
		return swSig.Peek()
	})
	dimmedFn := func() bool { return !swSig.Get() }

	ui.Row().Key("ext-skill-card-"+sk.Path).Group().Style(
		style.Width(style.Fill), style.Height(style.Fill), style.MinHeight(92), style.Padding(theme.Space12, theme.Space12+2), style.Gap(theme.Space12),
		style.Radius(func() float32 { return lc.R.Get().RCard }), style.Align(style.Start), extmarket.CardInteractiveStyle(false),
	).Children(func() {
		extmarket.BuildEntryIconDynamic(sk.Name, st.Market.IconForEntryOrID("", filepath.Dir(sk.Path), ""), 40, lc.R.Peek().RBtn, dimmedFn)
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill), style.Gap(theme.Space4)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(theme.Space6), style.MinHeight(26)).Children(func() {
				ui.Text(sk.Name).Style(
					style.FontSize(theme.FontTitle), style.FontWeight(style.Weight(theme.WeightMedium)),
					style.TextColor(dimColor(lc.R, dimmedFn, true)),
					style.SingleLine(true), style.Grow(1), style.MinWidth(0),
				)
				ui.Row().Key("ext-skill-acts-"+sk.Path).Style(
					style.Align(style.Center), style.Gap(2), style.NoShrink(true),
					style.Opacity(0), style.GroupHover(style.Opacity(1)), style.FocusWithin(style.Opacity(1)),
					theme.HoverOf(lc.R),
				).Children(func() {
					if !sk.ReadOnly && (host.OnReadSkillFile != nil || host.OnSaveSkillFile != nil) {
						action.IconButton(action.IconSpec{
							Key:      "ext-skill-edit-" + sk.Path,
							Icon:     ic.Edit,
							Label:    func() string { return locales.ExtEdit() + " " + sk.Name },
							Tooltip:  locales.ExtEdit,
							Size:     theme.HeightSM,
							IconSize: 13,
							Radius:   lc.R.Peek().RSM,
							OnClick: func() {
								openSkillEditor(st, sig, host, sk)
							},
						})
					} else if host.OnOpenPath != nil {
						action.IconButton(action.IconSpec{
							Key:      "ext-skill-open-" + sk.Path,
							Icon:     ic.ExternalLink,
							Label:    func() string { return locales.ExtOpenExternal() + " " + sk.Name },
							Tooltip:  locales.ExtOpenExternal,
							Size:     theme.HeightSM,
							IconSize: 13,
							Radius:   lc.R.Peek().RSM,
							OnClick: func() {
								applyHubErr(st, host.OnOpenPath(sk.Path))
								sig.SyncFromState()
							},
						})
					}
					if !sk.ReadOnly && !sk.Builtin && sk.Scope != skills.SkillScopePlugin && sk.Scope != skills.SkillScopeMagpie {
						action.IconButton(action.IconSpec{
							Key:      "ext-skill-trash-" + sk.Path,
							Icon:     ic.Trash,
							Label:    func() string { return locales.ExtSkillTrashConfirm() + " " + sk.Name },
							Tooltip:  locales.ExtSkillTrashConfirm,
							Tone:     action.IconToneDangerHover,
							Size:     theme.HeightSM,
							IconSize: 13,
							Radius:   lc.R.Peek().RSM,
							OnClick: func() {
								st.ActionError = ""
								st.OpenTrashConfirm(sk)
								sig.SyncFromState()
							},
						})
					}
				})
				form.Switch("ext-skill-sw-"+sk.Path, "启用技能 "+sk.Name, swSig, func(next bool) {
					if host.OnToggleSkill != nil {
						if !applyHubErr(st, host.OnToggleSkill(sk.Path, next)) {
							if cur, ok := findSkillByPath(host.skillResult(), skillPath); ok {
								swSig.Set(cur.Enabled)
							}
						}
						sig.SyncFromState()
					}
				})
			})
			if desc := strings.TrimSpace(sk.Description); desc != "" {
				ui.Text(desc).Style(style.FontSize(theme.FontControl), style.LineHeight(1.48), style.MaxLines(2), style.TextColor(dimColor(lc.R, dimmedFn, false)))
			}
			if len(problems) > 0 || sk.ManualOnly {
				ui.Spacer().Style(style.MinHeight(theme.Space4))
				ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Align(style.Center), style.Gap(theme.Space6)).Children(func() {
					for _, prob := range problems {
						ui.Row().Style(style.Align(style.Center), style.Gap(3)).Tooltip(skillProblemText(prob)).Children(func() {
							ui.Icon(ic.Warning).Style(style.Width(11.5), style.Height(11.5), style.TextColor(lc.Warning), style.NoShrink(true))
							ui.Text(shortProblemLabel(prob.Problem)).Style(style.FontSize(theme.FontCaption), style.TextColor(lc.Warning), style.SingleLine(true))
						})
					}
					if sk.ManualOnly {
						display.Badge(display.BadgeSpec{
							Text: locales.ExtSkillManualOnly,
							Tone: display.BadgeInfo,
						})
					}
				})
			}
		})
	})
}

func buildSkillCollectionDrillView(lc extmarket.LiveColors, st *stateext.HubState, sig *extmarket.HubSignals, host HubHost, colsFn func() int, ic Icons) {
	drillID := st.DrillCollectionID
	readDrill := func(q string) (*skills.CollectionSummary, []skills.Skill) {
		res := host.skillResult()
		allCols := stateext.VisibleCollections(res, q)
		var target *skills.CollectionSummary
		for i := range allCols {
			if allCols[i].ID == drillID {
				target = &allCols[i]
				break
			}
		}
		return target, stateext.SkillsInCollection(stateext.VisibleSkills(res, q), drillID)
	}
	initTarget, initSkills := readDrill(sig.SkillsQuery.Peek())
	title := drillID
	if initTarget != nil && initTarget.Label != "" {
		title = initTarget.Label
	}
	swSig := ui.NewSignal(initTarget != nil && (initTarget.AllEnabled || (len(initSkills) > 0 && countEnabledSkills(initSkills) == len(initSkills))))
	extmarket.SyncSignalOnRev(sig.Rev, swSig, func() bool {
		if t, list := readDrill(sig.SkillsQuery.Peek()); t != nil {
			return t.AllEnabled || (len(list) > 0 && countEnabledSkills(list) == len(list))
		}
		return swSig.Peek()
	})
	readIDs := func() []string {
		q := sig.SkillsQuery.Get()
		_ = sig.Rev.Get()
		_, list := readDrill(q)
		return skillPathsOf(list)
	}
	ui.Row().Key("ext-skill-drill-bar").Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(theme.Space8)).Children(func() {
		action.Button(action.ButtonSpec{
			Key:     "ext-skill-drill-back",
			Label:   locales.ExtBack,
			Icon:    ic.ChevronLeft,
			Tone:    action.ToneOutline,
			Size:    action.SizeSM,
			OnClick: extmarket.WithSync(st.ExitCollection, sig.SyncFromState),
		})
		ui.Text(title).Style(style.FontSize(theme.FontTitle), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(lc.Ink))
		ui.Spacer()
		if initTarget != nil {
			tid := initTarget.ID
			form.Switch("ext-skill-drill-sw-"+tid, locales.ExtCollectionEnableAll(), swSig, func(next bool) { toggleCollection(st, sig, host, tid, next) })
		}
	})
	ui.Show(func() bool { return len(readIDs()) == 0 }, func() {
		buildSkillsEmptyBox(lc, locales.ExtSkillsNoMatch(), "该合集下暂无符合当前搜索条件的可见技能。", "")
	})
	ui.Show(func() bool { return len(readIDs()) > 0 }, func() {
		extmarket.BuildIDGrid("ext-skill-drill-grid", colsFn, readIDs, func(path string) { buildSkillCard(lc, st, sig, host, path, ic) })
	})
}
