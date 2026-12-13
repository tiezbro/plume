// tasks_output.go 渲染后台任务 240px 尾窗输出日志区（默认 256KiB 尾窗 + 查看完整日志触发 ≤2MiB 抽屉）与子 Agent 摘要卡片。
package diagnostics

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	statediag "plume/internal/app/state/diagnostics"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/tokens/theme"
)

func buildJobExpandedBody(st *statediag.JobsPanelState, host TasksHost, bridge *tasksBridge, jobID string, lookupJob func(string) (bgjobs.JobSnapshot, bool)) {
	pal := theme.Reader()
	inkFaint := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	cache := st.OutputCacheFor(jobID)
	if !cache.Loaded {
		if job, ok := peekJob(host, jobID); ok {
			readJobTailIntoCache(cache, host, job, host.nowAt(bridge.tick.Peek()))
		}
	}

	ui.Column().Key("diag-job-body-"+jobID).Style(
		s.Width(s.Fill), s.Padding(0, theme.Space12, theme.Space10, 32), s.Gap(theme.Space6),
	).Children(func() {
		ui.Box().Key("diag-job-cmd-"+jobID).Style(
			s.Width(s.Fill), s.Padding(0, 0, theme.Space6, 0),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		).Children(func() {
			ui.Text(func() string {
				job, _ := lookupJob(jobID)
				return "$ " + job.Command
			}).Selectable().Style(s.Font("monospace"), s.FontSize(theme.FontLabel), s.TextColor(inkFaint))
		})

		ui.Show(func() bool {
			_ = bridge.rev.Get()
			_ = bridge.tick.Get()
			return cache.Error != ""
		}, func() {
			ui.Text(func() string {
				_ = bridge.rev.Get()
				_ = bridge.tick.Get()
				return cache.Error
			}).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })))
		})

		ui.Show(func() bool {
			_ = bridge.rev.Get()
			_ = bridge.tick.Get()
			return cache.Truncated
		}, func() {
			ui.Row().Key("diag-job-tail-bar-"+jobID).Style(
				s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6), s.Wrap(true),
			).Children(func() {
				ui.Text(locales.DiagTailNotice).Style(s.FontSize(theme.FontLabel), s.TextColor(inkFaint))
				action.Button(action.ButtonSpec{
					Key:   "diag-job-full-btn-" + jobID,
					Label: locales.DiagFullOutput,
					Tone:  action.ToneGhost,
					Size:  action.SizeXS,
					OnClick: func() {
						if job, ok := peekJob(host, jobID); ok {
							openFullJobLog(st, host, job)
							bridge.syncFromState()
						}
					},
				})
			})
		})

		// 240px 固定上限的可滚动输出日志区。
		outWrap := ui.Box().Key("diag-job-out-wrap-"+jobID).Style(
			s.Width(s.Fill), s.MaxHeight(statediag.JobOutputBoxHeight),
			s.Padding(theme.Space6, theme.Space8), s.Overflow(s.Clip),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RSM), s.Background(cur.CodeBg)) }),
		)
		outWrap.Children(func() {
			layout.NativeScroll("diag-job-out-scroll-"+jobID, cache.ScrollState(), layout.NativeScrollOptions{
				MaxHeight:   statediag.JobOutputBoxHeight - theme.Space12,
				GuardNested: true,
				TopInset:    2,
				BottomInset: func() float32 { return 2 },
			}, func() {
				outKind := ui.NewMemo(func() int {
					_ = bridge.rev.Get()
					_ = bridge.tick.Get()
					if cache.Text != "" {
						return 1
					}
					if cache.Loading {
						return 2
					}
					return 0
				})
				ui.DynamicOn(outKind.Get, func(kind int) {
					switch kind {
					case 1:
						ui.Text(func() string {
							_ = bridge.rev.Get()
							_ = bridge.tick.Get()
							return cache.Text
						}).Selectable().Style(
							s.Font("monospace"),
							s.FontSize(theme.FontLabel),
							s.LineHeight(1.45),
							s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.CodeFg })),
						)
					case 2:
						ui.Text(locales.DiagLoading).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
					default:
						ui.Text(locales.DiagNoOutput).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint))
					}
				})
			})
		})
	})
}

func readJobTailIntoCache(cache *statediag.JobOutputCache, host TasksHost, job bgjobs.JobSnapshot, now time.Time) {
	cache.Loaded = true
	cache.Loading = false
	cache.UpdatedAt = now
	cache.Done = job.FinishedAt != nil

	var (
		text      string
		truncated bool
		err       error
	)
	if host.OnReadTail != nil {
		text, truncated, err = host.OnReadTail(job)
	} else if strings.TrimSpace(job.LogPath) != "" {
		text, truncated, err = bgjobs.ReadTailPreview(job.LogPath, host.ScratchRoot)
	}
	if err != nil {
		cache.Error = err.Error()
		return
	}
	cache.Error = ""
	cache.Text = text
	cache.Truncated = truncated
}

func openFullJobLog(st *statediag.JobsPanelState, host TasksHost, job bgjobs.JobSnapshot) {
	st.OpenFullLog(job)
	var (
		text      string
		truncated bool
		err       error
	)
	if host.OnReadFullLog != nil {
		text, truncated, err = host.OnReadFullLog(job)
	} else if strings.TrimSpace(job.LogPath) != "" {
		text, truncated, err = bgjobs.ReadFullLogHead(job.LogPath, host.ScratchRoot)
	}
	if err != nil {
		st.SetFullLogResult(job.ID, "", false, err.Error())
		return
	}
	st.SetFullLogResult(job.ID, text, truncated, "")
}

func buildSubagentCard(
	st *statediag.JobsPanelState,
	host TasksHost,
	bridge *tasksBridge,
	subID string,
	lookupSub func(string) (statediag.SubagentItem, bool),
	ic Icons,
) {
	controlCursor := theme.ControlCursor()

	pal := theme.Reader()
	inkFaint := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	subTitle := func(sub statediag.SubagentItem) string {
		title := strings.TrimSpace(sub.Title)
		if title == "" {
			return locales.DiagSubagent()
		}
		return title
	}

	ui.Row().Key("diag-sub-card-"+subID).Style(
		s.Width(s.Fill), s.BorderWidth(1),
		s.Padding(theme.Space4, theme.Space10, theme.Space4, theme.Space4),
		s.Gap(theme.Space6), s.Align(s.Center),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RCard), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		openBtn := ui.ButtonBase().Key("diag-sub-open-"+subID).Style(
			s.Grow(1), s.MinWidth(0), s.MinHeight(theme.HeightForm),
			s.Padding(theme.Space4, theme.Space8), s.Cursor(controlCursor), s.Background(s.Transparent),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RBtn), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
			}),
		).Label(func() string {
			sub, _ := lookupSub(subID)
			return subTitle(sub)
		}).OnClick(func() {
			if host.OnOpenSubagent != nil {
				host.OnOpenSubagent(host.currentSessionID(), subID)
			}
		})
		openBtn.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
				ui.Text(func() string {
					sub, _ := lookupSub(subID)
					return subTitle(sub)
				}).Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
					s.TextColor(func() s.Color {
						cur := pal.Get()
						sub, ok := lookupSub(subID)
						if ok && !sub.Active() {
							return cur.InkMuted
						}
						return cur.Ink
					}),
					s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
				)
				ui.Icon(ic.Chevron).Style(s.Width(12), s.Height(12), s.TextColor(inkFaint), s.NoShrink(true))
			})
		})

		type subPhase struct {
			state statediag.SubagentTaskState
			busy  bool
		}
		phaseMemo := ui.NewMemo(func() subPhase {
			sub, _ := lookupSub(subID)
			return subPhase{state: sub.State, busy: bridge.busyJobID.Get() == subID}
		})
		ui.DynamicOn(phaseMemo.Get, func(ph subPhase) {
			active := ph.state == statediag.SubagentQueued || ph.state == statediag.SubagentRunning
			switch {
			case ph.state == statediag.SubagentQueued:
				ui.Text(locales.DiagQueued).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.NoShrink(true))
			case active:
				ui.Show(func() bool {
					sub, ok := lookupSub(subID)
					return ok && sub.StartedAt != nil
				}, func() {
					ui.Text(func() string {
						sub, ok := lookupSub(subID)
						if !ok || sub.StartedAt == nil {
							return ""
						}
						return FormatElapsedSec(*sub.StartedAt, host.nowAt(bridge.tick.Get()))
					}).Style(s.FontSize(theme.FontCaption), s.FontFeatures("tnum"), s.TextColor(inkFaint), s.NoShrink(true))
				})
			default:
				text, tone := subagentOutcomeBadge(ph.state)
				display.Badge(display.BadgeSpec{Text: func() string { return text }, Tone: tone, Dot: true})
			}

			if active && host.OnStopSubagent != nil {
				action.IconButton(action.IconSpec{
					Key:      "diag-sub-stop-" + subID,
					Icon:     ic.Stop,
					Label:    locales.DiagStop,
					Tooltip:  locales.DiagStop,
					Size:     theme.HeightSM,
					IconSize: 10,
					Disabled: func() bool { return ph.busy },
					OnClick: func() {
						st.BusyJobID = subID
						err := host.OnStopSubagent(subID)
						st.BusyJobID = ""
						if err != nil {
							st.ActionError = err.Error()
						}
						bridge.syncFromState()
					},
				})
			}
		})
	})
}

func jobOutcomeBadge(job bgjobs.JobSnapshot) (string, display.BadgeTone) {
	if job.ExitCode != nil {
		if *job.ExitCode == 0 {
			return locales.DiagJobDone(), display.BadgeSuccess
		}
		return fmt.Sprintf("%s %d", locales.DiagExitCode(), *job.ExitCode), display.BadgeDanger
	}
	if job.Status == bgjobs.StatusFailed || job.ErrText != "" {
		return locales.DiagJobFailed(), display.BadgeDanger
	}
	return locales.DiagJobStopped(), display.BadgeNeutral
}

func subagentOutcomeBadge(state statediag.SubagentTaskState) (string, display.BadgeTone) {
	switch state {
	case statediag.SubagentDone:
		return locales.DiagJobDone(), display.BadgeSuccess
	case statediag.SubagentFailed:
		return locales.DiagJobFailed(), display.BadgeDanger
	default:
		return locales.DiagJobStopped(), display.BadgeNeutral
	}
}

func copyText(cb func(string), text string) {
	if text == "" {
		return
	}
	if cb != nil {
		cb(text)
		return
	}
	mygo.Clipboard.WriteText(text)
}

func peekJob(host TasksHost, id string) (bgjobs.JobSnapshot, bool) {
	for _, j := range host.currentJobs() {
		if j.ID == id {
			return j, true
		}
	}
	return bgjobs.JobSnapshot{}, false
}

func nextTasksRefreshDelay(st *statediag.JobsPanelState, jobs []bgjobs.JobSnapshot, subs []statediag.SubagentItem, now time.Time) time.Duration {
	var best time.Duration
	for _, j := range jobs {
		if j.FinishedAt == nil {
			best = time.Second
			break
		}
	}
	for i := 0; best == 0 && i < len(subs); i++ {
		if subs[i].Active() {
			best = time.Second
		}
	}
	if st != nil && st.HighlightJobID != "" {
		if lit, rem := st.IsHighlighted(st.HighlightJobID, now); lit && rem > 0 && (best == 0 || rem < best) {
			best = rem
		}
	}
	return best
}

func refreshExpandedRunningOutputs(st *statediag.JobsPanelState, host TasksHost, jobs []bgjobs.JobSnapshot, now time.Time) {
	if st == nil {
		return
	}
	for _, job := range jobs {
		if job.FinishedAt != nil || !st.IsExpanded(job.ID) {
			continue
		}
		if cache := st.OutputCacheFor(job.ID); !cache.Loaded || now.Sub(cache.UpdatedAt) >= time.Second {
			readJobTailIntoCache(cache, host, job, now)
		}
	}
}

func jobIDsOf(jobs []bgjobs.JobSnapshot) []string {
	out := make([]string, len(jobs))
	for i, j := range jobs {
		out[i] = j.ID
	}
	return out
}

func subagentIDsOf(list []statediag.SubagentItem) []string {
	out := make([]string, len(list))
	for i, item := range list {
		out[i] = item.ID
	}
	return out
}

func partitionSubagents(list []statediag.SubagentItem, filter statediag.JobFilter) (running, ended []statediag.SubagentItem) {
	for _, item := range list {
		if item.Active() {
			running = append(running, item)
		} else {
			ended = append(ended, item)
		}
	}
	if filter == statediag.JobFilterRunning {
		return running, nil
	}
	if filter == statediag.JobFilterEnded {
		return nil, ended
	}
	return running, ended
}
