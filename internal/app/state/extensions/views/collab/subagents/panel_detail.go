// panel_detail.go 渲染子智能体面板中的任务简报卡（带纯 GPU 真透明渐隐折叠）、
// 外部引擎原生只读活动流卡片、结构化/文本回报卡片、只读底部提示及面板状态解码辅助。
package subagents

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/edgefade"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	briefFoldRunes  = 420
	briefFoldLines  = 8
	briefCollapsedH = float32(152)
	briefFadeHeight = float32(44)
	reportCopyHold  = 1600 * time.Millisecond
)

// panelTaskDetail 嵌入 pluginapi.CollabTaskSnapshot 并补充面板详情专属展示标志。
type panelTaskDetail struct {
	pluginapi.CollabTaskSnapshot
	MascotHint      string
	ReadOnly        bool
	WaitingApproval bool
	Reconnecting    bool
	Incomplete      bool
}

func (d panelTaskDetail) isReadOnlyTask() bool {
	return d.ReadOnly || d.IsProviderNative() || strings.TrimSpace(d.ChildSessionID) == ""
}

func (d panelTaskDetail) canStop() bool {
	return d.State.IsActive() && !d.isReadOnlyTask() && strings.TrimSpace(d.ChildSessionID) != ""
}

func (d panelTaskDetail) isIncomplete() bool {
	if d.Incomplete || d.State == pluginapi.CollabTaskStateStopped || d.State == pluginapi.CollabTaskStateFailed {
		return true
	}
	reason := strings.ToLower(strings.TrimSpace(d.StopReason))
	return reason != "" && reason != "done" && reason != "completed"
}

// showWayBack 严格对齐 c9e681b7：仅非外部引擎、非活跃且失败/停止/可续跑未完成任务显示续跑/重派按钮；正常完成绝不显示。
func (d panelTaskDetail) showWayBack() bool {
	if d.IsProviderNative() || d.State.IsActive() {
		return false
	}
	return (d.isIncomplete() && d.Resumable) ||
		d.State == pluginapi.CollabTaskStateFailed ||
		d.State == pluginapi.CollabTaskStateStopped
}

func (d panelTaskDetail) hasNativeActivity() bool {
	return d.isReadOnlyTask() && (d.State.IsActive() || len(d.ActivityLog) > 0 ||
		strings.TrimSpace(d.CurrentActivity) != "" || strings.TrimSpace(d.Provider) != "" || strings.TrimSpace(d.Model) != "")
}

func (d panelTaskDetail) hasReportOutput() bool {
	return strings.TrimSpace(d.ResultText) != "" || len(d.Yielded) > 0 ||
		len(d.YieldWarnings) > 0 || strings.TrimSpace(d.Error) != ""
}

func panelTaskList(m panelStateModel) []pluginapi.CollabTaskSnapshot {
	return extractPanelTasks(m.View, m.Tasks)
}

func selectedTaskDetail(m panelStateModel) panelTaskDetail {
	st := m.View
	explicitAgent := strings.TrimSpace(st.Subtitle)
	det := panelTaskDetail{
		CollabTaskSnapshot: pluginapi.CollabTaskSnapshot{
			ID: firstNonEmpty(st.TaskID, st.ActiveTabID), ParentSessionID: st.ParentSessionID,
			ChildSessionID: strings.TrimSpace(st.SessionID), Agent: normalizeAgentName(explicitAgent),
			Description: st.Title, Provider: st.Provider, State: st.State, Origin: st.Origin,
			Prompt: st.Prompt, CurrentActivity: st.CurrentActivity, ActivityLog: st.ActivityLog,
			ResultText: st.ResultText, Error: st.ErrorText, Yielded: st.Yielded, YieldWarnings: st.YieldWarnings,
			Resumable: m.Resumable, ResumedCount: m.ResumedCount, StopReason: m.StopReason, FinishedAt: m.FinishedAt,
		},
		MascotHint:      st.MascotState,
		ReadOnly:        st.ReadOnly || strings.EqualFold(strings.TrimSpace(st.Mode), pluginapi.ChildSessionModeReadOnlyDetail),
		WaitingApproval: m.WaitingApproval,
		Reconnecting:    m.Reconnecting,
		Incomplete:      m.Incomplete,
	}
	for _, b := range st.Badges {
		if b.ID == "model" {
			det.Model = firstNonEmpty(det.Model, b.Label)
		} else if b.ID == "role" && strings.TrimSpace(b.Label) != "" {
			explicitAgent = b.Label
			det.Agent = normalizeAgentName(b.Label)
		}
	}
	for _, tab := range st.Tabs {
		if det.ID != "" && (tab.TaskID == det.ID || tab.ID == det.ID) {
			det.WaitingApproval = det.WaitingApproval || tab.WaitingApproval
			det.Description = firstNonEmpty(det.Description, tab.Title)
			if det.State == "" {
				det.State = tab.State
			}
			break
		}
	}
	for _, t := range m.Tasks {
		if det.ID == "" || t.ID == det.ID {
			if det.ID != "" {
				t.Description = firstNonEmpty(det.Description, t.Description)
				t.Prompt = firstNonEmpty(det.Prompt, t.Prompt)
				t.CurrentActivity = firstNonEmpty(det.CurrentActivity, t.CurrentActivity)
				t.ResultText = firstNonEmpty(det.ResultText, t.ResultText)
				t.Error = firstNonEmpty(det.Error, t.Error)
				t.StopReason = firstNonEmpty(det.StopReason, t.StopReason)
				if det.Resumable {
					t.Resumable = true
				}
				if det.ResumedCount > t.ResumedCount {
					t.ResumedCount = det.ResumedCount
				}
				if det.FinishedAt > t.FinishedAt {
					t.FinishedAt = det.FinishedAt
				}
				if explicitAgent != "" {
					t.Agent = normalizeAgentName(explicitAgent)
				}
				if len(det.ActivityLog) > 0 {
					t.ActivityLog = det.ActivityLog
				}
				if len(det.Yielded) > 0 {
					t.Yielded = det.Yielded
				}
				if len(det.YieldWarnings) > 0 {
					t.YieldWarnings = det.YieldWarnings
				}
				if det.State != "" {
					t.State = det.State
				}
			}
			det.CollabTaskSnapshot = t
			break
		}
	}
	if det.IsProviderNative() || strings.TrimSpace(det.ChildSessionID) == "" {
		det.ReadOnly = true
	}
	return det
}

// buildTaskBrief 渲染全宽任务简报卡；超长文本默认折叠并挂载纯 GPU 真透明底部渐隐。
func buildTaskBrief(r ui.Reader[theme.Palette], idKey, body string, expandedMap map[string]bool) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return
	}
	keyBase := "subagents-brief-" + idKey
	long := utf8.RuneCountInString(trimmed) > briefFoldRunes || strings.Count(trimmed, "\n") >= briefFoldLines
	expandedSig := ui.NewSignal(!long || expandedMap[idKey])

	ui.Column().Key(keyBase).Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Padding(theme.Space6, 14, theme.Space10, 14),
		s.Gap(theme.Space6), cardSurfaceAttr(r, false),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			buildSmallIcon(icons.CornerRightDown, 13, palFaint(r))
			buildFaintLabel(r, func() string { return localeText("主 Agent 交代的任务", "Task from the main agent") })
		})
		clipBox := ui.Box().Key(keyBase+"-body").Style(s.Width(s.Fill), s.Dynamic(func() s.Attr {
			if expandedSig.Get() {
				return s.Attr{}
			}
			return s.Of(s.MaxHeight(briefCollapsedH), s.Overflow(s.ClipY))
		}))
		if long {
			// 纯 GPU Kage 真透明边缘渐隐，零 Element.Mask、零浅暗底色硬切。
			edgefade.Attach(clipBox, func() edgefade.Spec {
				if expandedSig.Get() {
					return edgefade.Spec{}
				}
				return edgefade.Spec{BottomFade: briefFadeHeight}
			})
		}
		clipBox.Children(func() { buildRichMarkdown(r, keyBase+"-md", trimmed) })

		if long {
			labelFn := func() string {
				if expandedSig.Get() {
					return localeText("收起", "Show less")
				}
				return localeText("展开全部", "Show all")
			}
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key: keyBase + "-toggle", Label: labelFn, Tone: primitive.ToneBare,
				Radius: primitive.RadiusSM, Padding: s.Padding(theme.Space2, theme.Space4),
				ExtraStyle: []s.Attr{s.AlignSelf(s.Start), theme.HoverOf(r)},
				OnClick: func() {
					next := !expandedSig.Peek()
					expandedMap[idKey] = next
					expandedSig.Set(next)
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Text(labelFn).Style(s.FontSize(theme.FontLabel), s.SingleLine(true), theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.Ink)))
					}))
				},
			})
		}
	})
}

// buildNativeActivityCard 渲染外部引擎原生子智能体的只读执行过程流卡片（严格只读，零停止按钮）。
func buildNativeActivityCard(r ui.Reader[theme.Palette], key string, detail panelTaskDetail, deps Deps) {
	if !detail.hasNativeActivity() {
		return
	}
	eng := ResolveEngineDisplay(deps, detail.Provider)
	model, logLen := strings.TrimSpace(detail.Model), len(detail.ActivityLog)

	ui.Column().Key(key).Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Padding(theme.Space8, 14, theme.Space10, 14),
		s.Gap(theme.Space6), cardSurfaceAttr(r, false),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			buildSmallIcon(ProviderIcon(deps, detail.Provider), 13, palFaint(r))
			buildFaintLabel(r, func() string { return localeText("执行过程", "Activity") }, s.Grow(1), s.MinWidth(0))
			if eng.DisplayName != "" || model != "" || logLen > 0 {
				ui.Text(func() string {
					var parts []string
					if eng.DisplayName != "" {
						parts = append(parts, eng.DisplayName)
					}
					if model != "" {
						parts = append(parts, model)
					}
					if logLen > 0 {
						parts = append(parts, localeText(fmt.Sprintf("%d 条记录", logLen), fmt.Sprintf("%d steps", logLen)))
					}
					return strings.Join(parts, " · ")
				}).Style(s.Font("monospace"), s.FontSize(theme.FontMicro), s.TextColor(palFaint(r)), s.SingleLine(true), s.NoShrink(true))
			}
		})

		lines := append([]string(nil), detail.ActivityLog...)
		if curAct := strings.TrimSpace(detail.CurrentActivity); curAct != "" && (len(lines) == 0 || strings.TrimSpace(lines[len(lines)-1]) != curAct) {
			lines = append(lines, curAct)
		}
		if len(lines) == 0 && detail.State.IsActive() {
			ui.Text(func() string { return localeText("正在外部引擎中运行…", "Running in external engine…") }).Style(
				s.FontSize(theme.FontLabel), s.TextColor(palMuted(r)), s.SingleLine(true),
			)
			return
		}
		if len(lines) > 0 {
			ui.Column().Key(key+"-lines").Style(s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
				for idx, line := range lines {
					colFn := palMuted(r)
					if idx == len(lines)-1 && (detail.State.IsActive() || strings.TrimSpace(detail.CurrentActivity) != "") {
						colFn = palInk(r)
					}
					ui.Text(line).Key(fmt.Sprintf("%s-log-%d", key, idx)).Style(
						s.Font("monospace"), s.FontSize(theme.FontLabel), s.LineHeight(1.45), s.TextColor(colFn),
					).Selectable()
				}
			})
		}
	})
}

// buildReadOnlyFooterNotice 在无本地子会话的只读详情底部渲染受控引擎提示条（禁用插话输入）。
func buildReadOnlyFooterNotice(r ui.Reader[theme.Palette], key string, deps Deps, provider string) {
	ui.Row().Key(key).Style(
		s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Padding(theme.Space8, theme.Space12),
		s.Gap(theme.Space6), s.BorderWidth(1, 0, 0, 0), s.BorderColor(palLineSoft(r)),
	).Children(func() {
		buildSmallIcon(ProviderIcon(deps, provider), 13, palFaint(r))
		buildFaintLabel(r, func() string { return ComposerPlaceholderForNative(isEnglishUI(), deps, provider) }, s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
	})
}

// buildReportSection 渲染任务产出报告卡片或纯错误提示；纯错误不提供无意义的复制报告按钮。
func buildReportSection(r ui.Reader[theme.Palette], key string, detail panelTaskDetail, copiedUntil map[string]time.Time) {
	sr, hasStructured := ParseStructuredReport(detail.Yielded)
	answer, errText := strings.TrimSpace(detail.ResultText), strings.TrimSpace(detail.Error)
	pureError := !hasStructured && answer == "" && len(detail.YieldWarnings) == 0 && errText != ""
	if !pureError && !hasStructured && answer == "" && len(detail.YieldWarnings) == 0 {
		return
	}
	if pureError {
		ui.Row().Key(key+"-err").Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(theme.Space6)).Children(func() {
			buildSmallIcon(icons.TriangleAlert, 14, palDanger(r))
			ui.Text(errText).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(palDanger(r)), s.Grow(1), s.MinWidth(0)).Selectable()
		})
		return
	}

	partial := detail.State == pluginapi.CollabTaskStateFailed || detail.State == pluginapi.CollabTaskStateStopped
	hdrIcon, hdrCol := icons.CornerLeftUp, palFaint(r)
	if partial {
		hdrIcon, hdrCol = icons.TriangleAlert, palDanger(r)
	}
	hdrTextFn := func() string {
		if partial {
			return localeText("未完成的回报", "Incomplete report")
		}
		if detail.Reported != nil && !*detail.Reported {
			return localeText("已保存，未送达主 Agent", "Saved, not delivered to the main agent")
		}
		return localeText("回报给主 Agent", "Reported to the main agent")
	}

	copyText := BuildReportCopyText(detail.Yielded, detail.ResultText, detail.Error)
	now := uiNow()
	copiedSig := ui.NewSignal(now.Before(copiedUntil[detail.ID]))
	var cancelCopyTimer func()
	armCopyReset := func(d time.Duration) {
		if cancelCopyTimer != nil {
			cancelCopyTimer()
			cancelCopyTimer = nil
		}
		if c := currentUIContext(); c != nil && d > 0 {
			cancelCopyTimer = c.After(d, func() { copiedSig.Set(false) })
		}
	}
	if copiedSig.Peek() {
		armCopyReset(copiedUntil[detail.ID].Sub(now))
	}
	ui.OnCleanup(func() { armCopyReset(0) })

	ui.Column().Key(key).Group().Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Padding(theme.Space8, 14, 14, 14),
		s.Gap(theme.Space8), cardSurfaceAttr(r, partial),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			buildSmallIcon(hdrIcon, 13, hdrCol)
			ui.Text(hdrTextFn).Style(s.FontSize(theme.FontLabel), s.TextColor(hdrCol), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			if copyText != "" {
				buildReportCopyButton(r, key+"-copy", detail.ID, copyText, copiedSig, copiedUntil, armCopyReset)
			}
		})
		if partial && hasStructured {
			if note := incompleteReportNote(errText, answer); note != "" {
				ui.Text(note).Style(s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(palDanger(r))).Selectable()
			}
		}
		if hasStructured {
			buildStructuredReportBody(r, key, sr, 0)
		} else if answer != "" {
			buildRichMarkdown(r, key+"-ans", answer)
		}
		if len(detail.YieldWarnings) > 0 {
			buildYieldWarningsBox(r, key+"-warns", detail.YieldWarnings)
		}
	})
}

func buildReportCopyButton(
	r ui.Reader[theme.Palette], key, taskID, copyText string,
	copiedSig *ui.Signal[bool], copiedUntil map[string]time.Time, armReset func(time.Duration),
) {
	labelFn := func() string {
		if copiedSig.Get() {
			return localeText("已复制", "Copied")
		}
		return localeText("复制报告", "Copy report")
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key: key, Label: labelFn, Tooltip: func() string { return locales.CommonCopy() },
		Tone: primitive.ToneBare, Radius: primitive.RadiusSM, Width: 22, Height: 22, Justify: s.Center,
		ExtraStyle: []s.Attr{
			s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Focused(s.Opacity(1)), s.When(copiedSig, s.Opacity(1)),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Hover(s.Background(cur.CardHover), s.Opacity(1)) }),
			theme.HoverOf(r),
		},
		OnClick: func() {
			if c := currentUIContext(); c != nil {
				c.WriteClipboard(copyText)
			}
			copiedUntil[taskID] = uiNow().Add(reportCopyHold)
			copiedSig.Set(true)
			armReset(reportCopyHold)
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Show(copiedSig.Get, func() {
				buildSmallIcon(icons.Check, 12, theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok }))
			})
			ui.Show(func() bool { return !copiedSig.Get() }, func() { buildSmallIcon(icons.Copy, 12, palFaint(r)) })
		},
	})
}

func buildYieldWarningsBox(r ui.Reader[theme.Palette], key string, warnings []string) {
	ui.Column().Key(key).Style(
		s.Width(s.Fill), s.Padding(theme.Space8, theme.Space10), s.Gap(theme.Space4), s.BorderWidth(1),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RBtn), s.Background(cur.Elevated), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			buildSmallIcon(icons.TriangleAlert, 12, palMuted(r))
			ui.Text(func() string { return warningsSummaryText(len(warnings)) }).Style(
				s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.TextColor(palMuted(r)),
			)
		})
		for idx, w := range warnings {
			ui.Text("• "+w).Key(fmt.Sprintf("%s-item-%d", key, idx)).Style(s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(palFaint(r)))
		}
	})
}

func buildStructuredReportBody(r ui.Reader[theme.Palette], keyBase string, sr StructuredReport, depth int) {
	keyLabel := func(k string) func() string { return func() string { return structuredKeyLabel(k) } }
	if len(sr.Flags) > 0 {
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
			for i, fl := range sr.Flags {
				flag := fl
				if !flag.IsPassed {
					ui.Text(func() string {
						val := localeText("否", "No")
						if flag.Value {
							val = localeText("是", "Yes")
						}
						return fmt.Sprintf("%s · %s", structuredKeyLabel(flag.Key), val)
					}).Style(s.FontSize(theme.FontLabel), s.TextColor(palMuted(r)), s.SingleLine(true))
					continue
				}
				ic, lbl := icons.Close, func() string { return localeText("没通过", "Failed") }
				if flag.Value {
					ic, lbl = icons.Check, func() string { return localeText("通过", "Passed") }
				}
				buildTintedPill(r, fmt.Sprintf("%s-fl-%d", keyBase, i), ic, theme.FontLabel, lbl, func(cur theme.Palette) (s.Color, s.Color) {
					if flag.Value {
						return cur.Ok.Alpha(0.14), cur.Ok
					}
					return cur.Danger.Alpha(0.14), cur.Danger
				})
			}
		})
	}
	if sr.Summary != "" {
		buildRichMarkdown(r, keyBase+"-sum", sr.Summary)
	}
	for i, item := range sr.Scalars {
		ui.Row().Key(fmt.Sprintf("%s-kv-%d", keyBase, i)).Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Start)).Children(func() {
			buildFaintLabel(r, keyLabel(item.Key), s.NoShrink(true))
			buildSelectableText(r, item.Value, looksLikePathOrCmd(item.Value) || strings.EqualFold(item.Key, "command"), s.Grow(1), s.MinWidth(0))
		})
	}
	section := func(k string, headingFn func() string, body func()) {
		ui.Column().Key(k).Style(
			s.Width(s.Fill), s.Gap(theme.Space4), s.Padding(theme.Space6, 0, 0, 0),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(palLineSoft(r)),
		).Children(func() {
			buildFaintLabel(r, headingFn)
			body()
		})
	}
	for li, l := range sr.Lists {
		list := l
		if list.Empty {
			ui.Row().Key(fmt.Sprintf("%s-empty-%d", keyBase, li)).Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
				buildFaintLabel(r, keyLabel(list.Key), s.NoShrink(true))
				buildFaintLabel(r, func() string { return localeText("无", "None") })
			})
			continue
		}
		section(fmt.Sprintf("%s-list-%d", keyBase, li), func() string {
			return fmt.Sprintf("%s · %d", structuredKeyLabel(list.Key), len(list.Records)+len(list.PlainItems))
		}, func() {
			for ri, rec := range list.Records {
				buildStructuredRecordRow(r, fmt.Sprintf("%s-l%d-r%d", keyBase, li, ri), ri, list.Ordered, rec, depth)
			}
			for _, item := range list.PlainItems {
				buildSelectableText(r, "• "+item, looksLikePathOrCmd(item), s.LineHeight(1.45))
			}
		})
	}
	for ti, sc := range sr.LongTexts {
		idx, val := ti, sc.Value
		section(fmt.Sprintf("%s-txt-%d", keyBase, idx), keyLabel(sc.Key), func() {
			buildRichMarkdown(r, fmt.Sprintf("%s-txtmd-%d", keyBase, idx), val)
		})
	}
	for ni, nest := range sr.Nested {
		section(fmt.Sprintf("%s-nest-%d", keyBase, ni), keyLabel(nest.Key), func() {
			buildIndentBlock(r, theme.Space6, func() {
				buildStructuredReportBody(r, fmt.Sprintf("%s-n%d", keyBase, ni), nest.Body, depth+1)
			})
		})
	}
}

func buildTintedPill(
	r ui.Reader[theme.Palette], key string, ic *ui.SVG, fontSize float32,
	labelFn func() string, colorPair func(theme.Palette) (bg, fg s.Color),
) {
	fgCol := theme.ColorOf(r, func(cur theme.Palette) s.Color {
		_, fg := colorPair(cur)
		return fg
	})
	pad := s.Padding(1, theme.Space6)
	if ic != nil {
		pad = s.Padding(theme.Space2, theme.Space8)
	}
	ui.Row().Key(key).Style(s.NoShrink(true), pad, s.Gap(theme.Space4), s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg, _ := colorPair(cur)
			return s.Of(s.Radius(cur.RSM), s.Background(bg))
		})).Children(func() {
		if ic != nil {
			buildSmallIcon(ic, 12, fgCol)
		}
		ui.Text(labelFn).Style(s.FontSize(fontSize), s.FontWeight(theme.WeightMedium), s.TextColor(fgCol), s.SingleLine(true))
	})
}

func buildIndentBlock(r ui.Reader[theme.Palette], gap float32, body func()) {
	ui.Column().Style(
		s.Width(s.Fill), s.Gap(gap), s.Padding(theme.Space2, 0, 0, theme.Space10),
		s.BorderWidth(0, 0, 0, 2), s.BorderColor(palLineSoft(r)),
	).Children(body)
}

func buildSelectableText(r ui.Reader[theme.Palette], text string, mono bool, extra ...s.Attr) {
	attrs := append([]s.Attr{s.FontSize(theme.FontCaption), s.TextColor(palInk(r))}, extra...)
	if mono {
		attrs = append(attrs, s.Font("monospace"))
	}
	ui.Text(text).Style(attrs...).Selectable()
}

func buildStructuredRecordRow(r ui.Reader[theme.Palette], key string, ri int, ordered bool, rec StructuredRecordItem, depth int) {
	rowAttrs := []s.Attr{s.Width(s.Fill), s.Gap(theme.Space6), s.Align(s.Start), s.Padding(theme.Space8, 0)}
	if ri > 0 {
		rowAttrs = append(rowAttrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(palLineSoft(r)))
	}
	ui.Row().Key(key).Style(rowAttrs...).Children(func() {
		if ordered {
			ui.Box().Style(s.Width(16), s.NoShrink(true), s.Align(s.End)).Children(func() {
				ui.Text(strconv.Itoa(ri+1)).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(theme.FontLabel), s.TextColor(palFaint(r)), s.SingleLine(true))
			})
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space4)).Children(func() {
			if rec.Severity != "" || rec.Path != "" {
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
					if sev := rec.Severity; sev != "" {
						buildTintedPill(r, key+"-sev", nil, theme.FontMicro, func() string { return severityLabel(sev) },
							func(cur theme.Palette) (s.Color, s.Color) { return severityColors(sev, cur) })
					}
					if rec.Path != "" {
						ui.Text(rec.Path).Style(s.Font("monospace"), s.FontSize(theme.FontLabel), s.TextColor(palMuted(r))).Selectable()
					}
				})
			}
			if rec.Title != "" {
				ui.Text(rec.Title).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(palInk(r))).Selectable()
			}
			if rec.Prose != "" {
				if strings.ContainsAny(rec.Prose, "`*_[]") {
					buildRichMarkdown(r, key+"-prose", rec.Prose)
				} else {
					ui.Text(rec.Prose).Style(s.FontSize(theme.FontLabel), s.TextColor(palMuted(r)), s.LineHeight(1.45)).Selectable()
				}
			}
			for ti, tx := range rec.Texts {
				tItem := tx
				if strings.ContainsAny(tItem.Value, "`*_[]") {
					buildFaintLabel(r, func() string { return structuredKeyLabel(tItem.Key) })
					buildRichMarkdown(r, fmt.Sprintf("%s-tx-%d", key, ti), tItem.Value)
				} else {
					ui.RichText(func() {
						ui.Text(func() string { return structuredKeyLabel(tItem.Key) + " · " }).Style(s.FontSize(theme.FontLabel), s.TextColor(palFaint(r)))
						ui.Text(tItem.Value).Style(s.FontSize(theme.FontLabel), s.TextColor(palMuted(r)))
					}).Style(s.LineHeight(1.45))
				}
			}
			if len(rec.Chips) > 0 {
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space4)).Children(func() {
					for _, ch := range rec.Chips {
						chip := ch
						display.Badge(display.BadgeSpec{Text: func() string { return chip }, Tone: display.BadgeNeutral, FontSize: theme.FontMicro})
					}
				})
			}
			if len(rec.Extras) > 0 {
				extras := rec.Extras
				ui.Text(func() string {
					parts := make([]string, 0, len(extras))
					for _, ex := range extras {
						parts = append(parts, fmt.Sprintf("%s %s", structuredKeyLabel(ex.Key), ex.Value))
					}
					return strings.Join(parts, " · ")
				}).Style(s.FontSize(theme.FontLabel), s.TextColor(palFaint(r))).Selectable()
			}
			for ni, n := range rec.Nested {
				nest := n
				buildIndentBlock(r, theme.Space4, func() {
					buildFaintLabel(r, func() string { return structuredKeyLabel(nest.Key) })
					buildStructuredReportBody(r, fmt.Sprintf("%s-rn-%d", key, ni), nest.Body, depth+1)
				})
			}
		})
	})
}
