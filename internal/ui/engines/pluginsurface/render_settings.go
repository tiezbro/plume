// render_settings.go 实现 native_settings 的零重建仪表盘 + 分段多标签页渲染、KPI 指标条、告警横幅、进度网格与模型目录搜索。
package pluginsurface

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/theme"
)

func (st *State) buildNativeSettingsSurfaceReactive(ms *mountedSurface) {
	initSurf := ms.surfPeek()
	uiSt := st.settingsUIState(initSurf)
	keyPrefix := surfaceKeyPrefix(initSurf)
	vmMemo := ui.NewMemoFunc(func() settingsViewModel {
		return parseSettingsViewModel(ms.surf().Document)
	}, func(a, b settingsViewModel) bool { return reflect.DeepEqual(a, b) })

	ui.Show(func() bool { return vmMemo.Get().dashboard }, func() {
		st.buildDashboardSettingsSurfaceReactive(keyPrefix, ms, vmMemo.Get, uiSt)
	}, func() {
		st.buildSimpleSettingsSurfaceReactive(keyPrefix, ms, vmMemo.Get, uiSt)
	})
}

func (st *State) buildSimpleSettingsSurfaceReactive(
	keyPrefix string,
	ms *mountedSurface,
	vmFn func() settingsViewModel,
	uiSt *nativeSettingsUIState,
) {
	r := theme.Reader()
	hasHeader := func() bool {
		doc := ms.surf().Document
		return strings.TrimSpace(doc.Title) != "" || strings.TrimSpace(doc.Subtitle) != "" || strings.TrimSpace(doc.Badge) != ""
	}
	groupIndices := indexSliceMemo(func() int { return len(vmFn().flatGroups) })

	root := ui.Column().Key(keyPrefix).Style(
		s.Width(s.Fill),
		s.Gap(theme.Space10),
		s.Dynamic(func() s.Attr {
			if ms.surf().Document.Disabled {
				return s.Opacity(0.55)
			}
			return s.Of()
		}),
	).Tooltip(func() string { return strings.TrimSpace(ms.surf().Document.Tooltip) })

	root.Children(func() {
		ui.Show(func() bool { return hasHeader() || len(vmFn().flatGroups) > 0 }, func() {
			ui.Column().Key(keyPrefix+"-card").Style(
				s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip), settingsCardStyle(r),
			).Children(func() {
				ui.Show(hasHeader, func() {
					renderSimpleSettingsHeaderReactive(keyPrefix, ms)
				})
				ui.For(groupIndices, func(i int) int { return i }, func(gi int) {
					gKey := fmt.Sprintf("%s-g%d", keyPrefix, gi)
					grpFn := func() settingsGroup {
						grps := vmFn().flatGroups
						if gi < len(grps) {
							return grps[gi]
						}
						return settingsGroup{}
					}
					ui.Show(func() bool {
						grp := grpFn()
						return (hasHeader() || gi > 0) && (grp.headerRow != nil || len(grp.nodes) > 0)
					}, func() {
						settingsDivider(r)
					})
					st.renderSettingsGroupContentReactive(gKey, keyPrefix, ms, grpFn, uiSt)
					ui.Show(func() bool {
						return len(vmFn().flatGroups) > 1 && grpFn().primarySubmit != nil
					}, func() {
						settingsDivider(r)
						ui.Box().Style(s.Width(s.Fill), s.Padding(theme.Space10, theme.Space16)).Children(func() {
							st.buildSettingsSaveBarReactive(gKey, ms, func() (uischema.Node, bool) {
								if p := grpFn().primarySubmit; p != nil {
									return *p, true
								}
								return uischema.Node{}, false
							})
						})
					})
				})
			})
		})
		st.buildValidationSummary(ms)
		ui.Show(func() bool {
			grps := vmFn().flatGroups
			return len(grps) == 1 && grps[0].primarySubmit != nil
		}, func() {
			st.buildSettingsSaveBarReactive(keyPrefix+"-g0", ms, func() (uischema.Node, bool) {
				grps := vmFn().flatGroups
				if len(grps) == 1 && grps[0].primarySubmit != nil {
					return *grps[0].primarySubmit, true
				}
				return uischema.Node{}, false
			})
		})
	})
	bindDisplayedSurface(root, ms)
}

func indexSliceMemo(countFn func() int) *ui.Memo[[]int] {
	return ui.NewMemoFunc(func() []int {
		n := countFn()
		if n == 0 {
			return nil
		}
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out
	}, slices.Equal)
}

func renderSimpleSettingsHeaderReactive(keyPrefix string, ms *mountedSurface) {
	r := theme.Reader()
	ui.Column().Key(keyPrefix+"-hd").Style(
		s.Width(s.Fill), s.Padding(theme.Space16, theme.Space16, theme.Space12, theme.Space16), s.Gap(theme.Space4),
	).Children(func() {
		ui.Show(func() bool {
			doc := ms.surf().Document
			return strings.TrimSpace(doc.Title) != "" || strings.TrimSpace(doc.Badge) != ""
		}, func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
				ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Title) != "" }, func() {
					ui.Text(func() string { return strings.TrimSpace(ms.surf().Document.Title) }).Style(
						s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightSemibold),
						s.TextColor(theme.ColorOf(r, colorInk)), s.Grow(1), s.MinWidth(0),
					)
				})
				ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Badge) != "" }, func() {
					display.Badge(display.BadgeSpec{
						Key:      keyPrefix + "-badge",
						Text:     func() string { return strings.TrimSpace(ms.surf().Document.Badge) },
						Tone:     display.BadgeNeutral,
						FontSize: theme.FontMicro,
					})
				})
			})
		})
		ui.Show(func() bool { return strings.TrimSpace(ms.surf().Document.Subtitle) != "" }, func() {
			ui.Text(func() string { return strings.TrimSpace(ms.surf().Document.Subtitle) }).Style(
				s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(theme.ColorOf(r, colorInkMuted)),
			)
		})
	})
}

func (st *State) buildDashboardSettingsSurfaceReactive(
	keyPrefix string,
	ms *mountedSurface,
	vmFn func() settingsViewModel,
	uiSt *nativeSettingsUIState,
) {
	r := theme.Reader()
	dash := ui.Column().Key(keyPrefix+"-dash").Style(
		s.Width(s.Fill),
		s.Gap(theme.Space12),
		s.Dynamic(func() s.Attr {
			if ms.surf().Document.Disabled {
				return s.Opacity(0.55)
			}
			return s.Of()
		}),
	)
	dash.Children(func() {
		ui.Show(func() bool { return len(vmFn().kpis) > 0 }, func() {
			renderSettingsKPIStripReactive(keyPrefix+"-kpi", func() []uischema.Node { return vmFn().kpis })
		})

		forKeyedNodes(func() []uischema.Node { return vmFn().alerts }, func(nk string, _ uischema.Node, alertFn func() uischema.Node, _ func() bool) {
			st.renderSettingsCalloutReactive(keyPrefix+"-alert-"+nk, ms, alertFn, true)
		})

		ui.Show(func() bool { return len(vmFn().preambleOther) > 0 }, func() {
			ui.Column().Key(keyPrefix+"-pre").Style(
				s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip), settingsCardStyle(r),
			).Children(func() {
				st.renderSettingsGroupBodyReactive(keyPrefix+"-pre", keyPrefix+"-pre", ms, func() []uischema.Node { return vmFn().preambleOther }, uiSt)
			})
		})

		tabLabelsKey := ui.NewMemo(func() string {
			tabs := vmFn().tabs
			labels := make([]string, len(tabs))
			for i, tab := range tabs {
				labels[i] = tab.label
			}
			return strings.Join(labels, "\x00")
		})

		ui.Row().Key(keyPrefix+"-tabbar").Style(
			s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.GapX(theme.Space12), s.GapY(theme.Space8),
		).Children(func() {
			ui.DynamicOn(tabLabelsKey.Get, func(joined string) {
				if joined == "" {
					return
				}
				form.Segmented(keyPrefix+"-tabs", uiSt.activeTab, strings.Split(joined, "\x00"), false)
			})
			ui.Show(func() bool { return len(vmFn().headerActions) > 0 }, func() {
				ui.Row().Key(keyPrefix+"-hdr-acts").Style(
					s.Align(s.Center), s.Wrap(true), s.Gap(theme.Space6), s.NoShrink(true),
				).Children(func() {
					forKeyedNodes(func() []uischema.Node { return vmFn().headerActions }, func(nk string, initBtn uischema.Node, btnFn func() uischema.Node, _ func() bool) {
						st.renderSettingsToolbarButtonReactive(keyPrefix+"-hact-"+nk, ms, initBtn, btnFn)
					})
				})
			})
		})

		ui.DynamicOn(uiSt.activeTab.Get, func(activeIdx int) {
			tabFn := func() settingsTab {
				tabs := vmFn().tabs
				if len(tabs) == 0 {
					return settingsTab{}
				}
				idx := activeIdx
				if idx < 0 || idx >= len(tabs) {
					idx = 0
				}
				return tabs[idx]
			}
			tabKey := fmt.Sprintf("%s-tab%d", keyPrefix, activeIdx)
			grpIndices := indexSliceMemo(func() int { return len(tabFn().groups) })

			ui.Column().Key(tabKey).Style(s.Width(s.Fill), s.Gap(theme.Space12)).Children(func() {
				ui.For(grpIndices, func(i int) int { return i }, func(gi int) {
					gKey := fmt.Sprintf("%s-g%d", tabKey, gi)
					grpFn := func() settingsGroup {
						grps := tabFn().groups
						if gi < len(grps) {
							return grps[gi]
						}
						return settingsGroup{}
					}
					ui.Show(func() bool {
						grp := grpFn()
						return grp.headerRow != nil || len(grp.nodes) > 0
					}, func() {
						ui.Column().Key(gKey+"-card").Style(
							s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip), settingsCardStyle(r),
						).Children(func() {
							st.renderSettingsGroupContentReactive(gKey, keyPrefix, ms, grpFn, uiSt)
						})
					})
					ui.Show(func() bool { return grpFn().primarySubmit != nil }, func() {
						st.buildSettingsSaveBarReactive(gKey, ms, func() (uischema.Node, bool) {
							if p := grpFn().primarySubmit; p != nil {
								return *p, true
							}
							return uischema.Node{}, false
						})
					})
				})
				st.buildValidationSummary(ms)
			})
		})
	})
	bindDisplayedSurface(dash, ms)
}

func (st *State) renderSettingsGroupContentReactive(
	gKey, stableKey string,
	ms *mountedSurface,
	grpFn func() settingsGroup,
	uiSt *nativeSettingsUIState,
) {
	ui.Show(func() bool { return grpFn().headerRow != nil }, func() {
		st.renderSettingsGroupHeaderReactive(gKey, ms, func() uischema.Node {
			if hd := grpFn().headerRow; hd != nil {
				return *hd
			}
			return uischema.Node{}
		})
		ui.Show(func() bool { return len(grpFn().nodes) > 0 }, func() {
			settingsDivider(theme.Reader())
		})
	})
	ui.Show(func() bool { return len(grpFn().nodes) > 0 }, func() {
		st.renderSettingsGroupBodyReactive(gKey, stableKey, ms, func() []uischema.Node { return grpFn().nodes }, uiSt)
	})
}

func renderSettingsKPIStripReactive(key string, kpisFn func() []uischema.Node) {
	r := theme.Reader()
	ui.Row().Key(key).Style(
		s.Width(s.Fill), s.Align(s.Stretch), s.BorderWidth(1), s.Overflow(s.Clip), settingsCardStyle(r),
	).Children(func() {
		forKeyedNodes(kpisFn, func(nk string, _ uischema.Node, kpiFn func() uischema.Node, isFirst func() bool) {
			ui.Show(func() bool { return !isFirst() }, func() {
				ui.Box().Style(s.Width(1), s.Margin(theme.Space10, 0), s.Background(theme.ColorOf(r, colorLineSoft)), s.NoShrink(true))
			})
			cell := ui.Column().Key(key+"-"+nk).Style(s.Grow(1), s.MinWidth(0), s.Padding(theme.Space12, theme.Space16), s.Gap(theme.Space4))
			cell.Tooltip(func() string {
				kpi := kpiFn()
				if tip := strings.TrimSpace(kpi.Tooltip); tip != "" {
					return tip
				}
				val, _ := kpi.StringValue()
				return val
			})
			cell.Children(func() {
				ui.Text(func() string { return kpiFn().Key }).Style(
					s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(r, colorInkFaint)), s.SingleLine(true), s.Ellipsis("…"),
				)
				ui.Text(func() string {
					val, _ := kpiFn().StringValue()
					return val
				}).Style(
					s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(theme.FontH2), s.FontWeight(theme.WeightSemibold),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return nodeTextColor(cur, kpiFn().Tone, false) })),
					s.SingleLine(true), s.Ellipsis("…"),
				)
				ui.Show(func() bool { return strings.TrimSpace(kpiFn().Tooltip) != "" }, func() {
					ui.Text(func() string { return strings.TrimSpace(kpiFn().Tooltip) }).Style(
						s.FontSize(11), s.TextColor(theme.ColorOf(r, colorInkFaint)), s.SingleLine(true), s.Ellipsis("…"),
					)
				})
			})
		})
	})
}

func (st *State) renderSettingsCalloutReactive(key string, ms *mountedSurface, nodeFn func() uischema.Node, topLevel bool) {
	r := theme.Reader()
	ui.Row().Key(key).Style(
		s.Width(s.Fill), s.Padding(theme.Space10, theme.Space12), s.Gap(theme.Space10),
		s.Align(s.Start), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			_, bg, border := calloutColors(cur, nodeFn().EffectiveTone())
			rad := cur.RBtn
			if topLevel {
				rad = cur.RCard
			}
			return s.Of(s.Radius(rad), s.Background(bg), s.BorderColor(border))
		}),
	).Children(func() {
		ui.Box().Style(
			s.Width(6), s.Height(6), s.Radius(3), s.Margin(6, 0, 0, 0), s.NoShrink(true),
			s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				accent, _, _ := calloutColors(cur, nodeFn().EffectiveTone())
				return accent
			})),
		)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space4)).Children(func() {
			ui.Show(func() bool { return nodeFn().Title != "" }, func() {
				ui.Text(func() string { return nodeFn().Title }).Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightSemibold), s.TextColor(theme.ColorOf(r, colorInk)),
				)
			})
			ui.Show(func() bool { return nodeFn().Text != "" }, func() {
				ui.Text(func() string { return nodeFn().Text }).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(theme.ColorOf(r, colorInkMuted)),
				)
			})
			st.buildNodesReactive(key, ms, func() []uischema.Node { return nodeFn().Children }, nodeRenderMode{})
		})
		cmdMemo := ui.NewMemo(func() string { return extractInlineCommand(nodeFn().Text) })
		ui.DynamicOn(cmdMemo.Get, func(cmd string) {
			if cmd == "" {
				return
			}
			copyBtn, _ := action.CopyButton(action.CopySpec{
				Key:     key + "-copy",
				Label:   "复制命令",
				Tooltip: "复制 " + cmd,
				Text:    func() string { return cmd },
				Size:    theme.HeightSM,
			})
			copyBtn.Style(s.Background(theme.ColorOf(r, colorCard)))
		})
	})
}

func (st *State) renderSettingsGroupHeaderReactive(gKey string, ms *mountedSurface, rowFn func() uischema.Node) {
	ui.Row().Key(gKey+"-hd").Style(
		s.Width(s.Fill), s.Padding(theme.Space10, theme.Space16), s.Align(s.Center),
		s.Justify(s.SpaceBetween), s.Gap(theme.Space8), s.Wrap(true),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space8), s.Grow(1), s.MinWidth(0), s.Wrap(true)).Children(func() {
			forKeyedNodes(func() []uischema.Node {
				var out []uischema.Node
				for _, ch := range rowFn().Children {
					if ch.Kind != uischema.NodeButton {
						out = append(out, ch)
					}
				}
				return out
			}, func(nk string, initCh uischema.Node, chFn func() uischema.Node, _ func() bool) {
				st.renderKeyedNode(gKey+"-hd-l-"+nk, ms, initCh, chFn, nodeRenderMode{compact: true})
			})
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6), s.NoShrink(true)).Children(func() {
			forKeyedNodes(func() []uischema.Node {
				var out []uischema.Node
				for _, ch := range rowFn().Children {
					if ch.Kind == uischema.NodeButton {
						out = append(out, ch)
					}
				}
				return out
			}, func(nk string, initCh uischema.Node, chFn func() uischema.Node, _ func() bool) {
				st.renderSettingsToolbarButtonReactive(gKey+"-hd-b-"+nk, ms, initCh, chFn)
			})
		})
	})
}

func (st *State) renderSettingsGroupBodyReactive(
	gKey, stableKey string,
	ms *mountedSurface,
	nodesFn func() []uischema.Node,
	uiSt *nativeSettingsUIState,
) {
	isModelDir := ui.NewMemo(func() bool { return countModelKVs(nodesFn()) >= 4 })
	ui.Show(isModelDir.Get, func() {
		st.renderSettingsModelDirectoryReactive(gKey, stableKey, ms, nodesFn, uiSt)
	}, func() {
		r := theme.Reader()
		itemsMemo := ui.NewMemoFunc(func() []settingsBodyItem {
			return buildSettingsBodyItems(nodesFn())
		}, settingsBodyItemsEqual)
		itemKeys := ui.NewMemoFunc(func() []string {
			items := itemsMemo.Get()
			if len(items) == 0 {
				return nil
			}
			out := make([]string, len(items))
			for i, it := range items {
				out[i] = it.key
			}
			return out
		}, slices.Equal)

		ui.For(itemKeys, func(k string) string { return k }, func(ik string) {
			initItem, ok := findSettingsBodyItem(itemsMemo.Peek(), ik)
			if !ok {
				return
			}
			ui.Show(func() bool {
				ks := itemKeys.Get()
				return len(ks) > 0 && ks[0] != ik
			}, func() {
				settingsDivider(r)
			})
			if initItem.isProgressGp {
				renderSettingsProgressGridReactive(gKey+"-"+ik, func() []uischema.Node {
					if cur, found := findSettingsBodyItem(itemsMemo.Get(), ik); found {
						return cur.progressRun
					}
					return initItem.progressRun
				})
				return
			}
			nodeMemo := ui.NewMemoFunc(func() uischema.Node {
				if cur, found := findSettingsBodyItem(itemsMemo.Get(), ik); found {
					return cur.singleNode
				}
				return initItem.singleNode
			}, func(a, b uischema.Node) bool { return reflect.DeepEqual(a, b) })
			st.renderSettingsNodeRowReactive(gKey+"-"+ik, stableKey, ms, initItem.singleNode, nodeMemo.Get)
		})
	})
}

func (st *State) renderSettingsModelDirectoryReactive(
	gKey, stableKey string,
	ms *mountedSurface,
	nodesFn func() []uischema.Node,
	uiSt *nativeSettingsUIState,
) {
	r := theme.Reader()
	ui.Row().Key(stableKey+"-msearch-bar").Style(
		s.Width(s.Fill), s.Padding(theme.Space10, theme.Space16), s.Align(s.Center), s.Gap(theme.Space8),
	).Children(func() {
		form.SearchBox(form.SearchBoxSpec{
			BoxKey:      stableKey + "-msearch-box",
			InputKey:    stableKey + "-msearch-in",
			ClearKey:    stableKey + "-msearch-clr",
			Query:       uiSt.modelQuery,
			Label:       "筛选模型",
			Placeholder: "筛选模型名称或 ID…",
			ClearLabel:  func() string { return "清除筛选" },
			Height:      theme.HeightMD,
		})
		ui.Text(func() string {
			nodes := nodesFn()
			total := countModelKVs(nodes)
			q := strings.ToLower(strings.TrimSpace(uiSt.modelQuery.Get()))
			if q == "" {
				return fmt.Sprintf("%d", total)
			}
			matched := 0
			for _, n := range nodes {
				if id, _, ok := splitModelKV(n); ok && matchesModelQuery(n, id, q) {
					matched++
				}
			}
			return fmt.Sprintf("%d / %d", matched, total)
		}).Style(
			s.Font("monospace"), s.FontFeatures("tnum"),
			s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(r, colorInkFaint)), s.SingleLine(true), s.NoShrink(true),
		)
	})

	forKeyedNodes(func() []uischema.Node {
		query := strings.ToLower(strings.TrimSpace(uiSt.modelQuery.Get()))
		var filtered []uischema.Node
		for _, n := range nodesFn() {
			id, _, ok := splitModelKV(n)
			if !ok || matchesModelQuery(n, id, query) {
				filtered = append(filtered, n)
			}
		}
		return filtered
	}, func(nk string, initNode uischema.Node, nodeFn func() uischema.Node, _ func() bool) {
		settingsDivider(r)
		if _, _, isModel := splitModelKV(initNode); isModel {
			renderSettingsModelRowReactive(gKey+"-m-"+nk, nodeFn)
			return
		}
		st.renderSettingsNodeRowReactive(gKey+"-n-"+nk, stableKey, ms, initNode, nodeFn)
	})

	ui.Show(func() bool {
		query := strings.ToLower(strings.TrimSpace(uiSt.modelQuery.Get()))
		for _, n := range nodesFn() {
			if id, _, ok := splitModelKV(n); ok && matchesModelQuery(n, id, query) {
				return false
			}
		}
		return true
	}, func() {
		settingsDivider(r)
		ui.Column().Key(gKey+"-mempty").Style(
			s.Width(s.Fill), s.Padding(theme.Space20, theme.Space16), s.Align(s.Center), s.Gap(theme.Space8),
		).Children(func() {
			ui.Text("未找到匹配的模型").Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, colorInkFaint)))
			ui.Show(func() bool { return uiSt.modelQuery.Get() != "" }, func() {
				action.Button(action.ButtonSpec{
					Key:     gKey + "-mclear",
					Label:   func() string { return "清除筛选" },
					Tone:    action.ToneGhost,
					Size:    action.SizeSM,
					OnClick: func() { uiSt.modelQuery.Set("") },
				})
			})
		})
	})
}

func renderSettingsProgressGridReactive(key string, itemsFn func() []uischema.Node) {
	r := theme.Reader()
	ui.Row().Key(key).Style(
		s.Width(s.Fill), s.Wrap(true), s.Padding(theme.Space12, theme.Space16), s.GapX(theme.Space16), s.GapY(theme.Space12),
	).Children(func() {
		forKeyedNodes(itemsFn, func(nk string, _ uischema.Node, nodeFn func() uischema.Node, _ func() bool) {
			pKey := key + "-" + nk
			ui.Column().Key(pKey).Style(s.Basis(240), s.Grow(1), s.MinWidth(0), s.Gap(theme.Space6)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(theme.Space8)).Children(func() {
					ui.Text(func() string { return nodeFn().Label }).Style(
						s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium), s.TextColor(theme.ColorOf(r, colorInk)),
						s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
					)
					ui.Text(func() string {
						n := nodeFn()
						if n.Indeterminate {
							return "进行中"
						}
						return fmt.Sprintf("%d%%", int(progressRatio(n)*100+0.5))
					}).Style(
						s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
						s.TextColor(theme.ColorOf(r, colorInkMuted)), s.SingleLine(true), s.NoShrink(true),
					)
				})
				ui.Box().Key(pKey+"-track").Style(
					s.Width(s.Fill), s.Height(6), s.Radius(3), s.Background(theme.ColorOf(r, colorLine)), s.Overflow(s.Clip),
				).Children(func() {
					ui.Box().Key(pKey+"-fill").Style(
						s.Height(6), s.Radius(3),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							n := nodeFn()
							widthPct := float32(36)
							fc := progressToneColor(cur, n.Tone)
							if n.Indeterminate {
								fc = fc.Alpha(theme.Lerp(0.55, 0.70, cur.DarkMix))
							} else {
								widthPct = progressRatio(n) * 100
							}
							return s.Of(s.Width(s.Percent(widthPct)), s.Background(fc))
						}),
					)
				})
				ui.Show(func() bool { return strings.TrimSpace(nodeFn().Tooltip) != "" }, func() {
					ui.Text(func() string { return strings.TrimSpace(nodeFn().Tooltip) }).Style(
						s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(r, colorInkFaint)),
					)
				})
			})
		})
	})
}
