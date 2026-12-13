// ext_hub_skill_conflicts.go 渲染 Electron 1:1 风格的底部虚线框同名技能遮蔽折叠区、
// 优胜来源 vs 被遮蔽来源逐行差异视图与一键「改用那个」，并集中托管技能诊断文案映射。
package extensions

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	extmarket "plume/internal/app/sidebar/extensions/market"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/core/commands/skills"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

func buildSkillDiagnosticNotices(st *stateext.HubState, sig *extmarket.HubSignals, diags []skills.SkillDiagnostic, ic Icons) {
	var failed, warned []skills.SkillDiagnostic
	failedFiles, warnedFiles := map[string]bool{}, map[string]bool{}
	for _, d := range diags {
		if d.Problem == skills.SkillProblemShadowed {
			continue
		}
		if d.Warning {
			warned = append(warned, d)
			warnedFiles[d.Path] = true
		} else {
			failed = append(failed, d)
			failedFiles[d.Path] = true
		}
	}
	if len(failed) > 0 {
		buildExpandableDiagNotice(
			"ext-skills-diag-failed", func(cur theme.Palette) s.Color { return cur.Danger }, ic.Alert,
			fmt.Sprintf("%d 个技能加载失败，已跳过", len(failedFiles)),
			failed, &st.Market.DiagFailedOpen, sig.DiagFailedOpen,
		)
	}
	if len(warned) > 0 {
		buildExpandableDiagNotice(
			"ext-skills-diag-warn", func(cur theme.Palette) s.Color { return cur.Warning }, ic.Warning,
			fmt.Sprintf("%d 个技能有描述规范提示", len(warnedFiles)),
			warned, &st.Market.DiagWarnOpen, sig.DiagWarnOpen,
		)
	}
}

func buildExpandableDiagNotice(
	key string, toneFn func(theme.Palette) s.Color, icon *ui.SVG,
	title string, items []skills.SkillDiagnostic, openPtr *bool, openSig *ui.Signal[bool],
) {
	r := theme.Reader()
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	ui.Column().Key(key).Style(
		s.Width(s.Fill), s.Padding(theme.Space6, theme.Space8, theme.Space6, theme.Space12), s.Gap(theme.Space4),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RBtn), s.Background(toneFn(cur).Alpha(0.09))) }),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			ui.Icon(icon).Style(s.Width(14), s.Height(14), s.TextColor(theme.ColorOf(r, toneFn)), s.NoShrink(true))
			ui.Text(title).Style(s.FontSize(theme.FontSmall), s.TextColor(inkMuted), s.Grow(1), s.MinWidth(0))
			action.Button(action.ButtonSpec{
				Key:  key + "-toggle",
				Tone: action.ToneGhost,
				Size: action.SizeSM,
				Label: func() string {
					if openSig.Get() {
						return "收起"
					}
					return "查看"
				},
				OnClick: func() {
					*openPtr = !*openPtr
					openSig.Set(*openPtr)
				},
			})
		})
		ui.Show(openSig, func() {
			for i, d := range items {
				ui.Row().Key(fmt.Sprintf("%s-item-%d", key, i)).Style(s.Width(s.Fill), s.Padding(2, 0, 2, 22)).Children(func() {
					ui.Textf("%s — %s", d.Path, skillProblemText(d)).
						Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(inkMuted))
				})
			}
		})
	})
}

func buildSkillConflictsSection(
	st *stateext.HubState, sig *extmarket.HubSignals, host HubHost,
	conflicts []skills.ConflictGroup, ic Icons,
) {
	r := theme.Reader()
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	openFn := sig.ConflictsOpen.Get

	box := ui.Column().Key("ext-skill-conflicts").Style(
		s.Width(s.Fill), s.Padding(theme.Space4, theme.Space16), s.Gap(theme.Space10),
		s.Radius(func() float32 { return r.Get().RCard }),
		s.When(openFn, s.Padding(theme.Space4, theme.Space16, theme.Space12, theme.Space16)),
	)
	theme.RepaintOn(box, r)
	box.DrawOver(func(painter *ui.Painter, rect ui.Rect) {
		cur := r.Peek()
		drawDashedBorder(painter, rect, cur.Line.Alpha(theme.Lerp(0.85, 0.95, cur.DarkMix)), 6, 4, 1)
	})
	box.Children(func() {
		action.RowSurface(primitive.ClickableBoxSpec{
			Key:    "ext-skill-conflicts-head",
			Label:  locales.ExtConflictSection,
			Tone:   primitive.ToneBare,
			Height: 38,
			OnClick: func() {
				if st.DiffConflict != nil {
					st.CloseConflictDiff()
					st.Market.ConflictsOpen = false
					sig.SyncFromState()
					return
				}
				st.Market.ConflictsOpen = !st.Market.ConflictsOpen
				sig.SyncFromState()
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
					ui.Icon(ic.Chevron).Style(
						s.Width(13), s.Height(13), s.TextColor(inkMuted), s.NoShrink(true),
						s.Rotate(func() float32 {
							if openFn() {
								return 90
							}
							return 0
						}),
					)
					ui.Textf("%d 组%s", len(conflicts), locales.ExtConflictSection()).
						Style(s.FontSize(theme.FontSmall), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(inkMuted))
				})
			},
		})
		ui.Show(openFn, func() {
			for _, grp := range conflicts {
				buildShadowedConflictCard(r, st, sig, host, grp)
			}
		})
	})
}

// buildShadowedConflictCard 渲染单组同名遮蔽技能对比行，支持展开逐行 diff 并一键「改用那个」。
func buildShadowedConflictCard(
	r ui.Reader[theme.Palette], st *stateext.HubState, sig *extmarket.HubSignals, host HubHost,
	grp skills.ConflictGroup,
) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Column().Key("ext-conflict-card-"+grp.Name).Style(
		s.Width(s.Fill), s.Padding(theme.Space10, theme.Space12), s.Gap(theme.Space8), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
			ui.Text(grp.Name).Style(s.FontSize(theme.FontControl), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(ink))
			display.Badge(display.BadgeSpec{
				Text: locales.ExtConflictWinner,
				Tone: display.BadgeSuccess,
				Dot:  true,
			})
			ui.Text(scopeLabelSkill(grp.Winner.Scope, grp.Winner.Origin)).Style(s.FontSize(theme.FontCaption), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(ink))
			ui.Text(grp.Winner.Path).Style(s.Font("monospace"), s.FontSize(theme.FontLabel), s.TextColor(inkMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		})

		for _, sh := range grp.Shadowed {
			shadowed := sh
			diffOpenFn := func() bool {
				_ = sig.Rev.Get()
				return st.DiffConflict != nil &&
					st.DiffConflict.SkillName == grp.Name &&
					st.DiffConflict.Shadowed.Path == shadowed.Path
			}
			ui.Column().Key("ext-conflict-sh-"+shadowed.Path).Style(
				s.Width(s.Fill), s.Padding(theme.Space8, theme.Space10), s.Gap(theme.Space6), s.BorderWidth(1),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RBtn), s.Background(cur.Input), s.BorderColor(cur.LineSoft))
				}),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
					display.Badge(display.BadgeSpec{
						Text: locales.ExtConflictShadowed,
						Tone: display.BadgeWarning,
					})
					ui.Text(scopeLabelSkill(shadowed.Scope, shadowed.Origin)).Style(s.FontSize(theme.FontCaption), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(ink))
					ui.Text(shadowed.Path).Style(s.Font("monospace"), s.FontSize(theme.FontLabel), s.TextColor(inkFaint), s.SingleLine(true), s.Grow(1), s.MinWidth(0))

					action.Button(action.ButtonSpec{
						Key:  "ext-conflict-diff-" + shadowed.Path,
						Tone: action.ToneOutline,
						Size: action.SizeSM,
						Label: func() string {
							if diffOpenFn() {
								return locales.ExtConflictHideDiff()
							}
							return locales.ExtConflictDiffBtn()
						},
						OnClick: func() {
							if ui.Untrack(diffOpenFn) {
								st.CloseConflictDiff()
								sig.SyncFromState()
								return
							}
							diffFn := host.OnDiffSkills
							if diffFn == nil {
								diffFn = skills.DiffSkillFiles
							}
							lines, err := diffFn(grp.Winner.Path, shadowed.Path)
							errText := ""
							if err != nil {
								errText = err.Error()
							}
							st.OpenConflictDiff(grp, shadowed, lines, errText)
							sig.SyncFromState()
						},
					})

					action.Button(action.ButtonSpec{
						Key:   "ext-conflict-use-" + shadowed.Path,
						Label: locales.ExtConflictUseThat,
						Tone:  action.TonePrimary,
						Size:  action.SizeSM,
						OnClick: func() {
							if host.OnSetPreferred == nil {
								return
							}
							if !applyHubErr(st, host.OnSetPreferred(grp.Name, shadowed.Path)) {
								sig.SyncFromState()
								return
							}
							st.ActionNotice = fmt.Sprintf("已将技能 %q 切换为来源 %s", grp.Name, shortPath(shadowed.Path))
							st.CloseConflictDiff()
							sig.SyncFromState()
						},
					})
				})

				ui.Show(diffOpenFn, func() {
					buildConflictDiffLines(r, st.DiffConflict)
				})
			})
		}
	})
}

func buildConflictDiffLines(r ui.Reader[theme.Palette], diff *stateext.SkillConflictDiffState) {
	if diff == nil {
		return
	}
	if diff.LoadError != "" {
		ui.Text("读取对比内容失败："+diff.LoadError).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })))
		return
	}
	ui.Column().Key("ext-conflict-diff-box-"+diff.Shadowed.Path).Style(
		s.Width(s.Fill), s.Padding(theme.Space6, theme.Space8), s.Gap(theme.Space2), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RSM), s.Background(cur.CodeBg), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		if len(diff.Lines) == 0 {
			ui.Text("两份 SKILL.md 内容完全一致。").Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })))
			return
		}
		limit := min(len(diff.Lines), 60)
		for i := range limit {
			ln := diff.Lines[i]
			op := ln.Op
			prefix := " "
			if op == '-' || op == '+' {
				prefix = string(op)
			}
			ui.Row().Style(
				s.Width(s.Fill), s.Padding(1, theme.Space4),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					bg := s.Transparent
					if op == '-' {
						bg = cur.Danger.Alpha(theme.Lerp(0.10, 0.16, cur.DarkMix))
					} else if op == '+' {
						bg = cur.Ok.Alpha(theme.Lerp(0.10, 0.16, cur.DarkMix))
					}
					return s.Of(s.Radius(cur.RXS), s.Background(bg))
				}),
			).Children(func() {
				ui.Text(prefix+" "+ln.Text).Style(
					s.Font("monospace"), s.FontSize(theme.FontLabel), s.LineHeight(1.35),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
						if op == '-' {
							return cur.Danger
						}
						if op == '+' {
							return cur.Ok
						}
						return cur.InkMuted
					})),
				)
			})
		}
		if len(diff.Lines) > limit {
			ui.Textf("… 还有 %d 行差异未展开", len(diff.Lines)-limit).Style(s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })))
		}
	})
}

func drawDashedBorder(painter *ui.Painter, r ui.Rect, col s.Color, dash, gap, stroke float32) {
	if r.W <= 0 || r.H <= 0 || dash <= 0 {
		return
	}
	step := dash + gap
	for x := r.X + 6; x < r.X+r.W-6; x += step {
		w := min(dash, r.X+r.W-6-x)
		painter.Fill(ui.Rect{X: x, Y: r.Y, W: w, H: stroke}, col, 0)
		painter.Fill(ui.Rect{X: x, Y: r.Y + r.H - stroke, W: w, H: stroke}, col, 0)
	}
	for y := r.Y + 6; y < r.Y+r.H-6; y += step {
		h := min(dash, r.Y+r.H-6-y)
		painter.Fill(ui.Rect{X: r.X, Y: y, W: stroke, H: h}, col, 0)
		painter.Fill(ui.Rect{X: r.X + r.W - stroke, Y: y, W: stroke, H: h}, col, 0)
	}
}

func indexWarnedDiagnostics(diags []skills.SkillDiagnostic) map[string][]skills.SkillDiagnostic {
	out := map[string][]skills.SkillDiagnostic{}
	for _, d := range diags {
		if d.Warning {
			out[d.Path] = append(out[d.Path], d)
		}
	}
	return out
}

func skillProblemText(d skills.SkillDiagnostic) string {
	switch d.Problem {
	case skills.SkillProblemUnclosed:
		return "Frontmatter 缺少闭合 --- 分隔线"
	case skills.SkillProblemInvalidYAML:
		return "Frontmatter YAML 解析失败：" + d.Detail
	case skills.SkillProblemNoDescription:
		return "缺少必填的 description 字段"
	case skills.SkillProblemLongDescription:
		return "description 长度超过 1024 字符上限"
	case skills.SkillProblemShortDescription:
		return "description 少于 40 字符（建议写明触发场景）"
	case skills.SkillProblemBadName:
		return "技能名称格式不合法：" + d.Detail
	case skills.SkillProblemSymlink:
		return "检测到符号链接，已出于安全原因跳过"
	case skills.SkillProblemUnreadable:
		return "无法读取文件：" + d.Detail
	default:
		return firstNonEmpty(d.Detail, string(d.Problem))
	}
}

var shortProblemLabels = map[skills.SkillProblem]string{skills.SkillProblemShortDescription: "描述偏短", skills.SkillProblemLongDescription: "描述超长"}

func shortProblemLabel(p skills.SkillProblem) string {
	if lbl, ok := shortProblemLabels[p]; ok {
		return lbl
	}
	return "规范提示"
}

func partitionVisibleSkills(list []skills.Skill, personalDir string) (proj, personal, plugins, others []skillDirGroup) {
	cleanPersonal := ""
	if strings.TrimSpace(personalDir) != "" {
		cleanPersonal = filepath.Clean(personalDir)
	}
	indexOf := map[string]int{}
	add := func(dst *[]skillDirGroup, key, title, root string, sk skills.Skill) {
		if idx, ok := indexOf[key]; ok {
			(*dst)[idx].items = append((*dst)[idx].items, sk)
			return
		}
		indexOf[key] = len(*dst)
		*dst = append(*dst, skillDirGroup{id: key, title: title, root: root, items: []skills.Skill{sk}})
	}
	for _, sk := range list {
		switch {
		case sk.Scope == skills.SkillScopePlugin && sk.Plugin != nil:
			label := firstNonEmpty(sk.Plugin.Label, sk.Plugin.CollectionID())
			add(&plugins, "plg:"+sk.Plugin.CollectionID(), label, sk.Root, sk)
		case sk.Scope == skills.SkillScopeWorkspace:
			add(&proj, "ws:"+sk.Root, "项目技能", sk.Root, sk)
		case sk.Scope == skills.SkillScopeUser && (sk.Origin == skills.SkillOriginPlume || (cleanPersonal != "" && filepath.Clean(sk.Root) == cleanPersonal)):
			add(&personal, "per:"+sk.Root, "个人技能", sk.Root, sk)
		default:
			title := "其他目录"
			if sk.Scope == skills.SkillScopeMagpie {
				title = "Magpie 资源库"
			}
			add(&others, "oth:"+sk.Root, title, sk.Root, sk)
		}
	}
	return proj, personal, plugins, others
}

func countEnabledSkills(list []skills.Skill) int {
	cnt := 0
	for _, sk := range list {
		if sk.Enabled {
			cnt++
		}
	}
	return cnt
}
