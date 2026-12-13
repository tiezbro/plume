// panel_detail.go 渲染子 Agent 面板的流内 TaskBrief 卡片、通用递归结构化 Report 与 WayBack 续跑按钮，
// 并提供灵动岛与详情头共用的 AI Mascot 实时表情映射与工具活动语义分类。
package subagents

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/builtin/childchat"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/collab/subagents"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/mascot"
	"plume/internal/ui/atoms/primitive"
	agentstatus "plume/internal/ui/molecules/agentplan/status"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const briefFoldRunes, briefFoldLines, briefCollapsedH, reportCopiedHold = 420, 8, float32(152), 1600 * time.Millisecond

// mascotStateForTask 按子智能体实时生命周期与活动状态精确映射 6+1 态 #002 AI Mascot 表情。
func (p *Plugin) mascotStateForTask(t domain.TaskRecord, waiting bool, activity string) mascot.State {
	if waiting {
		return mascot.StateListening
	}
	switch t.State {
	case domain.TaskRunning:
		if strings.TrimSpace(activity) != "" {
			return mascot.StateWriting
		}
		if p.app != nil && t.SessionID != "" {
			if v := p.app.Views[t.SessionID]; v != nil && len(v.Messages) > 0 {
				if last := v.Messages[len(v.Messages)-1]; last != nil && !last.Mine && (strings.TrimSpace(last.Text) != "" || len(last.ToolCalls) > 0) {
					return mascot.StateWriting
				}
			}
		}
		return mascot.StateThinking
	case domain.TaskDone:
		return mascot.StateDone
	case domain.TaskFailed:
		return mascot.StateError
	case domain.TaskStopped:
		return mascot.StateStopped
	default:
		return mascot.StateIdle
	}
}

type islandHeadlineInput struct {
	tasks                                  []domain.TaskRecord
	running, queued, done, failed, stopped int
	waitingCnt                             int
	leadRun, leadWait, leadFail            domain.TaskRecord
}

func (p *Plugin) summarizeIslandHeadline(
	m locales.Messages,
	msg msgBundle,
	in islandHeadlineInput,
) (agentstatus.State, string, string) {
	switch {
	case in.waitingCnt > 0:
		return agentstatus.StateNeedsInput, m.AgentStatusNeedsApproval(in.waitingCnt), p.liveTaskActivity(in.leadWait, msg)
	case in.running > 0:
		if in.running == 1 && len(in.tasks) == 1 {
			desc := strings.TrimSpace(in.leadRun.Description)
			title := chooseStr(desc != "", desc, msg.DefaultTaskTitle)
			return agentstatus.StateWorking, title, p.liveTaskActivity(in.leadRun, msg)
		}
		act := p.liveTaskActivity(in.leadRun, msg)
		if act == "" && in.queued > 0 {
			act = m.AgentStatusSummaryQueued(in.queued)
		}
		return agentstatus.StateWorking, m.AgentStatusWorkingMany(in.running), act
	case in.queued > 0:
		return agentstatus.StatePaused, m.AgentStatusPausedMany(in.queued), ""
	case in.failed > 0:
		return agentstatus.StateFailed, chooseStr(in.failed == 1, m.AgentStatusFailedOne(), m.AgentStatusFailedMany(in.failed)), strings.TrimSpace(in.leadFail.Description)
	case in.done == 0 && in.stopped > 0:
		return agentstatus.StatePaused, m.AgentStatusStoppedMany(in.stopped), ""
	case len(in.tasks) == 1:
		desc := strings.TrimSpace(in.tasks[0].Description)
		return agentstatus.StateDone, m.AgentStatusDoneOne(), chooseStr(desc != "", desc, msg.DefaultTaskTitle)
	default:
		return agentstatus.StateDone, m.AgentStatusDoneMany(len(in.tasks)), ""
	}
}

// buildTaskBrief 渲染左对齐全宽「主 Agent 交代的任务」简报卡（Markdown 正文，长文折叠至 ~148px + 底渐隐 + 展开/收起）。
func (p *Plugin) buildTaskBrief(msg msgBundle, idKey, body string) {
	r, c, keyBase := theme.Reader(), currentUIContext(), "subagents-brief-"+idKey
	readMsg := func() msgBundle {
		if c != nil {
			if loc := strings.TrimSpace(c.Locale()); loc != "" {
				return bundleForLocales(locales.In(loc))
			}
		}
		return msg
	}
	long := utf8.RuneCountInString(body) > briefFoldRunes || strings.Count(body, "\n") >= briefFoldLines
	expandedSig := ui.NewSignal(!long || p.ui.briefExpanded[idKey])
	ui.Column().Key(keyBase).Style(
		s.Width(s.Fill),
		s.BorderWidth(1),
		s.Padding(theme.Space6, 14, theme.Space10, 14),
		s.Gap(theme.Space6),
		cardSurfaceStyle(r, false),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			ui.Icon(icons.CornerRightDown).Style(s.Width(13), s.Height(13), s.TextColor(palFaint(r)), s.NoShrink(true))
			ui.Text(func() string { return readMsg().TaskBriefHeader }).Style(s.FontSize(theme.FontLabel), s.TextColor(palFaint(r)), s.SingleLine(true))
		})
		ui.Box().Key(keyBase+"-body").Style(s.Width(s.Fill), s.Dynamic(func() s.Attr {
			if expandedSig.Get() {
				return s.Attr{}
			}
			return s.Of(s.MaxHeight(briefCollapsedH), s.Overflow(s.ClipY))
		})).Children(func() {
			childchat.BuildMarkdown(p.app, keyBase+"-md", body)
			ui.Show(func() bool { return !expandedSig.Get() }, func() {
				fadeEl := ui.Box().Key(keyBase+"-fade-bot").Style(s.Position(s.Absolute), s.Bottom(0), s.Left(0), s.Right(0), s.Height(44), s.ZIndex(10)).IgnoreInput(true)
				theme.RepaintOn(fadeEl, r)
				fadeEl.Draw(func(painter *ui.Painter, rect ui.Rect) {
					painter.FillGradient(rect, layout.EdgeFadeGradient(r.Peek().Card, 0), 0)
				})
			})
		})
		if long {
			labelFn := func() string { return chooseStr(expandedSig.Get(), readMsg().CollapseText, readMsg().ExpandAll) }
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:        keyBase + "-toggle",
				Label:      labelFn,
				Tone:       primitive.ToneBare,
				Radius:     primitive.RadiusSM,
				Padding:    s.Padding(theme.Space2, theme.Space4),
				ExtraStyle: []s.Attr{s.AlignSelf(s.Start), theme.HoverOf(r)},
				OnClick: func() {
					next := !expandedSig.Peek()
					p.ui.briefExpanded[idKey] = next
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

// buildTurnReportAndWayBack 在子会话消息流末尾渲染回报卡片（或纯错误文本）与单枚上下文 WayBack 按钮。
func (p *Plugin) buildTurnReportAndWayBack(r ui.Reader[theme.Palette], readMsg func() msgBundle, tabID int, parentID string, t domain.TaskRecord, metrics domain.TaskMetrics) {
	sr, hasStructured := domain.ParseStructuredReport(t.Yielded)
	answer, errText := strings.TrimSpace(t.ResultText), strings.TrimSpace(t.Error)
	pureError, hasReport := !hasStructured && answer == "" && len(t.YieldWarnings) == 0 && errText != "", hasStructured || answer != "" || len(t.YieldWarnings) > 0
	// 严格对齐 Electron wayBack：正常完成（TaskDone 且非 incomplete）绝不显示 WayBack 按钮。
	showWB := !t.IsProviderNative() && !t.State.IsActive() && ((metrics.Incomplete && t.Resumable) || t.State == domain.TaskFailed || t.State == domain.TaskStopped)
	if !hasReport && !pureError && !showWB {
		return
	}
	wrapKey := fmt.Sprintf("subagents-turnfooter-%d-%s", tabID, t.ID)
	ui.Column().Key(wrapKey).Style(s.Width(s.Fill), s.Padding(theme.Space12, 0, theme.Space4, 0), s.Gap(theme.Space8)).Children(func() {
		if pureError {
			ui.Row().Key(wrapKey+"-err").Style(s.Width(s.Fill), s.Align(s.Start), s.Gap(theme.Space6)).Children(func() {
				ui.Icon(icons.TriangleAlert).Style(s.Width(14), s.Height(14), s.TextColor(palDanger(r)), s.NoShrink(true))
				ui.Text(errText).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(palDanger(r)), s.Grow(1), s.MinWidth(0)).Selectable()
			})
		} else if hasReport {
			p.buildReportCard(r, readMsg, wrapKey+"-rep", t, metrics, sr, hasStructured, answer, errText)
		}
		if showWB {
			p.buildWayBackRow(readMsg, wrapKey+"-wb", parentID, t)
		}
	})
}

func (p *Plugin) buildReportCard(
	r ui.Reader[theme.Palette],
	readMsg func() msgBundle,
	repKey string,
	t domain.TaskRecord,
	metrics domain.TaskMetrics,
	sr domain.StructuredReport,
	hasStructured bool,
	answer, errText string,
) {
	// 严格对齐 Electron ui.tsx:480 优先级：partial（红框+警示） > !reported（常框+未送达） > reported（汇报给主 Agent）。
	partial, hdrIcon := metrics.Incomplete || t.State == domain.TaskFailed, icons.CornerLeftUp
	if partial {
		hdrIcon = icons.TriangleAlert
	}
	hdrCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return chooseColor(partial, cur.Danger, cur.InkFaint) })
	hdrTextFn := func() string {
		msg := readMsg()
		return chooseStr(partial, msg.ReportIncomplete, chooseStr(!t.IsReported(), msg.ReportUnsent, msg.ReportToParent))
	}
	now, copiedSig := uiNow(), ui.NewSignal(uiNow().Before(p.ui.copiedUntil[t.ID]))
	var cancelCopyTimer func()
	armCopyReset := func(d time.Duration) {
		if cancelCopyTimer != nil {
			cancelCopyTimer()
		}
		if c := currentUIContext(); c != nil && d > 0 {
			cancelCopyTimer = c.After(d, func() { copiedSig.Set(false) })
		}
	}
	if copiedSig.Peek() {
		armCopyReset(p.ui.copiedUntil[t.ID].Sub(now))
	}
	ui.OnCleanup(func() { armCopyReset(0) })

	ui.Column().Key(repKey).Group().Style(s.Width(s.Fill), s.BorderWidth(1), s.Padding(theme.Space8, 14, 14, 14), s.Gap(theme.Space8), cardSurfaceStyle(r, partial)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			ui.Icon(hdrIcon).Style(s.Width(13), s.Height(13), s.TextColor(hdrCol), s.NoShrink(true))
			ui.Text(hdrTextFn).Style(s.FontSize(theme.FontLabel), s.TextColor(hdrCol), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			if metrics.ReportCopyText != "" {
				tipFn := func() string { return chooseStr(copiedSig.Get(), readMsg().CopiedLabel, readMsg().CopyReportLabel) }
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:     repKey + "-copy",
					Label:   tipFn,
					Tooltip: func() string { return readMsg().CopyReportLabel },
					Tone:    primitive.ToneBare,
					Radius:  primitive.RadiusSM,
					Width:   22,
					Height:  22,
					Justify: s.Center,
					ExtraStyle: []s.Attr{
						s.Opacity(0),
						s.GroupHover(s.Opacity(1)),
						s.Focused(s.Opacity(1)),
						s.When(copiedSig, s.Opacity(1)),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Hover(s.Background(cur.CardHover), s.Opacity(1))
						}),
						theme.HoverOf(r),
					},
					OnClick: func() {
						if c := currentUIContext(); c != nil {
							c.WriteClipboard(metrics.ReportCopyText)
						}
						p.ui.copiedUntil[t.ID] = uiNow().Add(reportCopiedHold)
						copiedSig.Set(true)
						armCopyReset(reportCopiedHold)
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Show(copiedSig.Get, func() {
							ui.Icon(icons.Check).Style(s.Width(12), s.Height(12), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })), s.NoShrink(true))
						})
						ui.Show(func() bool { return !copiedSig.Get() }, func() {
							ui.Icon(icons.Copy).Style(s.Width(12), s.Height(12), s.TextColor(palFaint(r)), s.NoShrink(true))
						})
					},
				})
			}
		})
		if partial && hasStructured {
			if note := incompleteReportNote(errText, answer); note != "" {
				ui.Text(note).Style(s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(palDanger(r))).Selectable()
			}
		}
		if hasStructured {
			p.buildStructuredReportBody(r, readMsg, repKey, sr, 0)
		} else if answer != "" {
			childchat.BuildMarkdown(p.app, repKey+"-ans", answer)
		}
		if len(t.YieldWarnings) > 0 {
			ui.Column().Key(repKey+"-warns").Style(s.Width(s.Fill), s.Padding(theme.Space8, theme.Space10), s.Gap(theme.Space4), s.BorderWidth(1),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RBtn), s.Background(cur.Elevated), s.BorderColor(cur.LineSoft))
				})).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
					ui.Icon(icons.TriangleAlert).Style(s.Width(12), s.Height(12), s.TextColor(palMuted(r)), s.NoShrink(true))
					warnSummaryFn := func() string { return readMsg().warningsSummary(len(t.YieldWarnings)) }
					ui.Text(warnSummaryFn).Style(
						s.FontSize(theme.FontLabel),
						s.FontWeight(theme.WeightMedium),
						s.TextColor(palMuted(r)),
					)
				})
				for _, w := range t.YieldWarnings {
					ui.Text("• "+w).Style(s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(palFaint(r)))
				}
			})
		}
	})
}

func (p *Plugin) buildStructuredReportBody(r ui.Reader[theme.Palette], readMsg func() msgBundle, keyBase string, sr domain.StructuredReport, depth int) {
	keyLabel := func(k string) func() string { return func() string { return readMsg().structuredKeyLabel(k) } }
	faintLbl := []s.Attr{s.FontSize(theme.FontLabel), s.TextColor(palFaint(r))}
	if len(sr.Flags) > 0 {
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
			for i, fl := range sr.Flags {
				flag := fl
				if !flag.IsPassed {
					ui.Text(func() string {
						msg := readMsg()
						return fmt.Sprintf("%s · %s", msg.structuredKeyLabel(flag.Key), chooseStr(flag.Value, msg.BoolYes, msg.BoolNo))
					}).Style(s.FontSize(theme.FontLabel), s.TextColor(palMuted(r)), s.SingleLine(true))
					continue
				}
				buildPassedFlagBadge(r, readMsg, fmt.Sprintf("%s-fl-%d", keyBase, i), flag.Value)
			}
		})
	}
	if sr.Summary != "" {
		childchat.BuildMarkdown(p.app, keyBase+"-sum", sr.Summary)
	}
	for i, item := range sr.Scalars {
		ui.Row().Key(fmt.Sprintf("%s-kv-%d", keyBase, i)).Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Start)).Children(func() {
			ui.Text(keyLabel(item.Key)).Style(append([]s.Attr{s.NoShrink(true)}, faintLbl...)...)
			selectableBodyText(r, item.Value, looksLikePathOrCmd(item.Value) || strings.EqualFold(item.Key, "command"), s.Grow(1), s.MinWidth(0))
		})
	}
	section := func(k string, headingFn func() string, body func()) {
		ui.Column().Key(k).Style(
			s.Width(s.Fill),
			s.Gap(theme.Space4),
			s.Padding(theme.Space6, 0, 0, 0),
			s.BorderWidth(1, 0, 0, 0),
			s.BorderColor(palLineSoft(r)),
		).Children(func() {
			ui.Text(headingFn).Style(faintLbl...)
			body()
		})
	}
	for li, l := range sr.Lists {
		list := l
		if list.Empty {
			ui.Row().Key(fmt.Sprintf("%s-empty-%d", keyBase, li)).Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
				ui.Text(keyLabel(list.Key)).Style(append([]s.Attr{s.NoShrink(true)}, faintLbl...)...)
				ui.Text(func() string { return readMsg().EmptyValue }).Style(faintLbl...)
			})
			continue
		}
		section(fmt.Sprintf("%s-list-%d", keyBase, li), func() string {
			return fmt.Sprintf("%s · %d", readMsg().structuredKeyLabel(list.Key), len(list.Records)+len(list.PlainItems))
		}, func() {
			for ri, rec := range list.Records {
				p.buildStructuredRecordRow(r, readMsg, fmt.Sprintf("%s-l%d-r%d", keyBase, li, ri), ri, list.Ordered, rec, depth)
			}
			for _, item := range list.PlainItems {
				selectableBodyText(r, "• "+item, looksLikePathOrCmd(item), s.LineHeight(1.45))
			}
		})
	}
	for ti, sc := range sr.LongTexts {
		idx, val := ti, sc.Value
		section(fmt.Sprintf("%s-txt-%d", keyBase, idx), keyLabel(sc.Key), func() {
			childchat.BuildMarkdown(p.app, fmt.Sprintf("%s-txtmd-%d", keyBase, idx), val)
		})
	}
	for ni, nest := range sr.Nested {
		section(fmt.Sprintf("%s-nest-%d", keyBase, ni), keyLabel(nest.Key), func() {
			buildIndentBlock(r, theme.Space6, func() {
				p.buildStructuredReportBody(r, readMsg, fmt.Sprintf("%s-n%d", keyBase, ni), nest.Body, depth+1)
			})
		})
	}
}

func buildPassedFlagBadge(r ui.Reader[theme.Palette], readMsg func() msgBundle, key string, passed bool) {
	ic := icons.Check
	if !passed {
		ic = icons.Close
	}
	fgCol := theme.ColorOf(r, func(cur theme.Palette) s.Color {
		return chooseColor(passed, cur.Ok, cur.Danger)
	})
	labelFn := func() string {
		return chooseStr(passed, readMsg().PassedTrue, readMsg().PassedFalse)
	}
	ui.Row().Key(key).Style(
		s.NoShrink(true),
		s.Padding(theme.Space2, theme.Space8),
		s.Gap(theme.Space4),
		s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg := chooseColor(passed, cur.Ok.Alpha(0.14), cur.Danger.Alpha(0.14))
			return s.Of(s.Radius(cur.RSM), s.Background(bg))
		}),
	).Children(func() {
		ui.Icon(ic).Style(s.Width(12), s.Height(12), s.TextColor(fgCol), s.NoShrink(true))
		ui.Text(labelFn).Style(
			s.FontSize(theme.FontLabel),
			s.FontWeight(theme.WeightMedium),
			s.TextColor(fgCol),
			s.SingleLine(true),
		)
	})
}

func buildSeverityBadge(r ui.Reader[theme.Palette], readMsg func() msgBundle, sev string) {
	fgCol := theme.ColorOf(r, func(cur theme.Palette) s.Color {
		_, fg := severityStyle(sev, cur)
		return fg
	})
	ui.Box().Style(
		s.NoShrink(true),
		s.Padding(1, theme.Space6),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			bg, _ := severityStyle(sev, cur)
			return s.Of(s.Radius(cur.RSM), s.Background(bg))
		}),
	).Children(func() {
		ui.Text(func() string { return readMsg().severityLabel(sev) }).Style(
			s.FontSize(theme.FontMicro),
			s.FontWeight(theme.WeightMedium),
			s.SingleLine(true),
			s.TextColor(fgCol),
		)
	})
}

func buildIndentBlock(r ui.Reader[theme.Palette], gap float32, body func()) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(gap), s.Padding(theme.Space2, 0, 0, theme.Space10), s.BorderWidth(0, 0, 0, 2), s.BorderColor(palLineSoft(r))).Children(body)
}
func selectableBodyText(r ui.Reader[theme.Palette], text string, mono bool, extra ...s.Attr) {
	attrs := append([]s.Attr{s.FontSize(theme.FontCaption), s.TextColor(palInk(r))}, extra...)
	if mono {
		attrs = append(attrs, s.Font("monospace"))
	}
	ui.Text(text).Style(attrs...).Selectable()
}

func (p *Plugin) buildStructuredRecordRow(r ui.Reader[theme.Palette], readMsg func() msgBundle, key string, ri int, ordered bool, rec domain.StructuredRecordItem, depth int) {
	rowAttrs := []s.Attr{s.Width(s.Fill), s.Gap(theme.Space6), s.Align(s.Start), s.Padding(theme.Space8, 0)}
	if ri > 0 {
		rowAttrs = append(rowAttrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(palLineSoft(r)))
	}
	faintLbl, mutedLbl := []s.Attr{s.FontSize(theme.FontLabel), s.TextColor(palFaint(r))}, []s.Attr{s.FontSize(theme.FontLabel), s.TextColor(palMuted(r))}
	ui.Row().Key(key).Style(rowAttrs...).Children(func() {
		if ordered {
			ui.Box().Style(s.Width(16), s.NoShrink(true), s.Align(s.End)).Children(func() {
				ui.Text(strconv.Itoa(ri + 1)).Style(append([]s.Attr{s.Font("monospace"), s.FontFeatures("tnum"), s.SingleLine(true)}, faintLbl...)...)
			})
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(theme.Space4)).Children(func() {
			if rec.Severity != "" || rec.Path != "" {
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
					if sev := rec.Severity; sev != "" {
						buildSeverityBadge(r, readMsg, sev)
					}
					if rec.Path != "" {
						ui.Text(rec.Path).Style(append([]s.Attr{s.Font("monospace")}, mutedLbl...)...).Selectable()
					}
				})
			}
			if rec.Title != "" {
				ui.Text(rec.Title).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(palInk(r))).Selectable()
			}
			if rec.Prose != "" {
				if strings.ContainsAny(rec.Prose, "`*_[]") {
					childchat.BuildMarkdown(p.app, key+"-prose", rec.Prose)
				} else {
					ui.Text(rec.Prose).Style(append([]s.Attr{s.LineHeight(1.45)}, mutedLbl...)...).Selectable()
				}
			}
			for ti, tx := range rec.Texts {
				tItem := tx
				if strings.ContainsAny(tItem.Value, "`*_[]") {
					ui.Text(func() string { return readMsg().structuredKeyLabel(tItem.Key) }).Style(faintLbl...)
					childchat.BuildMarkdown(p.app, fmt.Sprintf("%s-tx-%d", key, ti), tItem.Value)
				} else {
					ui.RichText(func() {
						ui.Text(func() string { return readMsg().structuredKeyLabel(tItem.Key) + " · " }).Style(faintLbl...)
						ui.Text(tItem.Value).Style(mutedLbl...)
					}).Style(s.LineHeight(1.45))
				}
			}
			if len(rec.Chips) > 0 {
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space4)).Children(func() {
					for _, ch := range rec.Chips {
						display.Badge(display.BadgeSpec{
							Text:     func() string { return ch },
							Tone:     display.BadgeNeutral,
							FontSize: theme.FontMicro,
						})
					}
				})
			}
			if len(rec.Extras) > 0 {
				extras := rec.Extras
				ui.Text(func() string {
					msg, parts := readMsg(), make([]string, 0, len(extras))
					for _, ex := range extras {
						parts = append(parts, fmt.Sprintf("%s %s", msg.structuredKeyLabel(ex.Key), ex.Value))
					}
					return strings.Join(parts, " · ")
				}).Style(faintLbl...).Selectable()
			}
			for ni, n := range rec.Nested {
				nest := n
				buildIndentBlock(r, theme.Space4, func() {
					ui.Text(func() string { return readMsg().structuredKeyLabel(nest.Key) }).Style(faintLbl...)
					p.buildStructuredReportBody(r, readMsg, fmt.Sprintf("%s-rn-%d", key, ni), nest.Body, depth+1)
				})
			}
		})
	})
}
