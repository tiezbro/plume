// tasks_card.go 渲染后台任务单卡头部（折叠箭头、整秒耗时计时、停止/停止中红 X 强停按钮）与端口签交互栏。
package diagnostics

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	statediag "plume/internal/app/state/diagnostics"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/tokens/theme"
)

func buildJobCard(
	st *statediag.JobsPanelState,
	host TasksHost,
	bridge *tasksBridge,
	jobID string,
	lookupJob func(string) (bgjobs.JobSnapshot, bool),
	ic Icons,
	scrollHere bool,
) {
	isExpanded := func() bool {
		_ = bridge.rev.Get()
		return st.IsExpanded(jobID)
	}
	isHighlighted := func() bool {
		if bridge.highlightJobID.Get() != jobID {
			return false
		}
		lit, _ := st.IsHighlighted(jobID, host.nowAt(bridge.tick.Get()))
		return lit
	}

	pal := theme.Reader()
	card := ui.Column().Key("diag-job-card-"+jobID).Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Radius(cur.RCard) }),
		s.Background(func() s.Color {
			cur := pal.Get()
			if isHighlighted() {
				return cur.AccentDim
			}
			return cur.Card
		}),
		s.BorderColor(func() s.Color {
			cur := pal.Get()
			if isHighlighted() {
				return cur.Accent
			}
			if bridge.selectedJobID.Get() == jobID {
				return cur.Line
			}
			return cur.LineSoft
		}),
	)

	if scrollHere {
		if c := ui.Current(); c != nil {
			c.Post(func() {
				if card.Valid() {
					card.ScrollIntoView(ui.ScrollIntoViewOptions{})
				}
			})
		}
	}

	card.Children(func() {
		buildJobCardHeader(st, host, bridge, jobID, lookupJob, isExpanded, ic)

		epsMemo := ui.NewMemoFunc(func() []bgjobs.ServiceEndpoint {
			job, ok := lookupJob(jobID)
			if !ok || job.FinishedAt != nil {
				return nil
			}
			return st.EndpointsFor(job)
		}, slices.Equal)
		ui.Show(func() bool { return len(epsMemo.Get()) > 0 }, func() {
			buildJobEndpoints(host, jobID, epsMemo, ic)
		})

		ui.Show(func() bool {
			job, ok := lookupJob(jobID)
			return ok && strings.TrimSpace(job.ErrText) != ""
		}, func() {
			ui.Box().Key("diag-job-err-"+jobID).Style(s.Width(s.Fill), s.Padding(0, theme.Space12, theme.Space8, 32)).Children(func() {
				ui.Text(func() string {
					job, ok := lookupJob(jobID)
					if !ok {
						return ""
					}
					return strings.TrimSpace(job.ErrText)
				}).Style(s.FontSize(theme.FontCaption), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })))
			})
		})

		ui.Show(isExpanded, func() {
			buildJobExpandedBody(st, host, bridge, jobID, lookupJob)
		})
	})
}

func buildJobCardHeader(
	st *statediag.JobsPanelState,
	host TasksHost,
	bridge *tasksBridge,
	jobID string,
	lookupJob func(string) (bgjobs.JobSnapshot, bool),
	isExpanded func() bool,
	ic Icons,
) {
	controlCursor := theme.ControlCursor()

	jobTitle := func(job bgjobs.JobSnapshot) string {
		title := strings.TrimSpace(job.Description)
		if title == "" {
			title = strings.TrimSpace(job.Command)
		}
		return title
	}
	pal := theme.Reader()
	inkFaint := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	initJob, _ := peekJob(host, jobID)

	ui.Row().Key("diag-job-head-"+jobID).Style(
		s.Width(s.Fill), s.Padding(theme.Space4, theme.Space10, theme.Space4, theme.Space4),
		s.Gap(theme.Space6), s.Align(s.Center),
	).Children(func() {
		toggle := ui.ButtonBase().Key("diag-job-toggle-"+jobID).Style(
			s.Grow(1), s.MinWidth(0), s.MinHeight(theme.HeightForm),
			s.Padding(theme.Space4, theme.Space8), s.Cursor(controlCursor),
			s.Background(s.Transparent),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RBtn), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
			}),
		).Label(func() string {
			job, _ := lookupJob(jobID)
			return jobTitle(job)
		}).Tooltip(initJob.Command).Expanded(isExpanded)

		toggle.OnClick(func() {
			nowExpanded := st.ToggleExpanded(jobID)
			if nowExpanded {
				if job, ok := peekJob(host, jobID); ok {
					cache := st.OutputCacheFor(jobID)
					if !cache.Loaded {
						readJobTailIntoCache(cache, host, job, host.nowAt(bridge.tick.Peek()))
					}
				}
			}
			bridge.syncFromState()
		})

		toggle.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(ic.Chevron).Style(
					s.Width(12), s.Height(12), s.TextColor(inkFaint), s.NoShrink(true),
					s.Rotate(func() float32 {
						if isExpanded() {
							return 90
						}
						return 0
					}),
				)
				ui.Text(func() string {
					job, _ := lookupJob(jobID)
					return jobTitle(job)
				}).Style(
					s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightMedium),
					s.TextColor(func() s.Color {
						cur := pal.Get()
						job, ok := lookupJob(jobID)
						if ok && job.FinishedAt != nil {
							return cur.InkMuted
						}
						return cur.Ink
					}),
					s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0),
				)
				ui.Show(func() bool {
					job, ok := lookupJob(jobID)
					return ok && job.Kind == bgjobs.KindMonitor
				}, func() {
					display.Badge(display.BadgeSpec{Text: locales.DiagMonitorBadge, Tone: display.BadgeInfo})
				})
			})
		})

		// 右侧状态区按「已结束 / 停止中 / 运行中」三态响应式切换，零全卡重建。
		type headerPhase struct {
			ended    bool
			stopping bool
			busy     bool
			badge    string
			tone     display.BadgeTone
		}
		phaseMemo := ui.NewMemo(func() headerPhase {
			job, ok := lookupJob(jobID)
			if !ok {
				return headerPhase{}
			}
			ended := job.FinishedAt != nil
			ph := headerPhase{
				ended:    ended,
				stopping: !ended && job.Status == bgjobs.StatusStopping,
				busy:     bridge.busyJobID.Get() == jobID,
			}
			if ended {
				ph.badge, ph.tone = jobOutcomeBadge(job)
			}
			return ph
		})

		ui.DynamicOn(phaseMemo.Get, func(ph headerPhase) {
			if ph.ended {
				display.Badge(display.BadgeSpec{
					Key:  "diag-job-outcome-" + jobID,
					Text: func() string { return ph.badge },
					Tone: ph.tone,
					Dot:  true,
				})
				return
			}

			ui.Text(func() string {
				job, ok := lookupJob(jobID)
				if !ok {
					return "0s"
				}
				return FormatElapsedSec(job.StartedAt, host.nowAt(bridge.tick.Get()))
			}).Style(
				s.FontSize(theme.FontCaption), s.FontFeatures("tnum"),
				s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true),
			)

			if ph.stopping {
				display.Badge(display.BadgeSpec{Text: locales.DiagJobStopping, Tone: display.BadgeWarning})
				ui.ButtonBase().Key("diag-job-kill-"+jobID).Style(
					s.Width(theme.HeightSM), s.Height(theme.HeightSM),
					s.Align(s.Center), s.Justify(s.Center),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						attrs := []s.Attr{s.Radius(cur.RSM), s.Background(cur.Danger.Alpha(0.14)), theme.HoverAttr(cur.Animating)}
						if !ph.busy {
							attrs = append(attrs, s.Cursor(controlCursor()), s.Hover(s.Background(cur.Danger.Alpha(0.22))))
						}
						return s.Of(attrs...)
					}),
				).Label(locales.DiagForceKill).Tooltip(locales.DiagForceKill).Disabled(ph.busy).
					OnClick(func() {
						if job, ok := peekJob(host, jobID); ok {
							st.RequestForceKill(job)
							bridge.syncFromState()
						}
					}).
					Children(func() {
						ui.Icon(ic.ForceKill).Style(s.Width(13), s.Height(13), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })))
					})
				return
			}

			ui.ButtonBase().Key("diag-job-stop-"+jobID).Style(
				s.Width(theme.HeightSM), s.Height(theme.HeightSM),
				s.Align(s.Center), s.Justify(s.Center),
				theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
					attrs := []s.Attr{s.Radius(cur.RSM), s.Background(cur.Elevated), theme.HoverAttr(cur.Animating)}
					if !ph.busy {
						attrs = append(attrs, s.Cursor(controlCursor()), s.Hover(s.Background(cur.CardHover)))
					}
					return s.Of(attrs...)
				}),
			).Label(locales.DiagStop).Tooltip(locales.DiagStop).Disabled(ph.busy).
				OnClick(func() {
					if host.OnStopJob == nil {
						return
					}
					st.BusyJobID = jobID
					st.ActionError = ""
					err := host.OnStopJob(host.currentSessionID(), jobID, false)
					st.BusyJobID = ""
					if err != nil {
						st.ActionError = err.Error()
					}
					bridge.syncFromState()
				}).
				Children(func() {
					ui.Icon(ic.Stop).Style(s.Width(10), s.Height(10), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })))
				})
		})
	})
}

func buildJobEndpoints(
	host TasksHost,
	jobID string,
	epsReader ui.Reader[[]bgjobs.ServiceEndpoint],
	ic Icons,
) {
	controlCursor := theme.ControlCursor()

	pal := theme.Reader()
	inkMuted := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })
	type epEntry struct {
		idx int
		ep  bgjobs.ServiceEndpoint
	}
	entries := ui.NewMemoFunc(func() []epEntry {
		eps := epsReader.Get()
		out := make([]epEntry, len(eps))
		for i, raw := range eps {
			out[i] = epEntry{idx: i, ep: raw}
		}
		return out
	}, slices.Equal)
	ui.Column().Key("diag-job-eps-"+jobID).Style(
		s.Width(s.Fill), s.Padding(0, theme.Space10, theme.Space6, 32), s.Gap(theme.Space4),
	).Children(func() {
		ui.For(entries.Get, func(ent epEntry) string {
			return fmt.Sprintf("%d|%s:%d|%s", ent.idx, ent.ep.Host, ent.ep.Port, ent.ep.URL)
		}, func(ent epEntry) {
			idx, ep := ent.idx, ent.ep
			addr := fmt.Sprintf("%s:%d", ep.Host, ep.Port)
			if ep.Host == "" {
				addr = fmt.Sprintf("127.0.0.1:%d", ep.Port)
			}
			copyVal := ep.URL
			if copyVal == "" {
				copyVal = addr
			}
			rowKey := fmt.Sprintf("diag-job-ep-%s-%d", jobID, idx)
			ui.Row().Key(rowKey).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
				chip := ui.ButtonBase().Key(rowKey+"-chip").Style(
					s.Height(theme.HeightXS), s.Padding(0, theme.Space8), s.Align(s.Center),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						attrs := []s.Attr{s.Radius(cur.RSM), s.Background(cur.Elevated), theme.HoverAttr(cur.Animating)}
						if ep.URL != "" {
							attrs = append(attrs, s.Cursor(controlCursor()), s.Hover(s.Background(cur.CardHover)))
						}
						return s.Of(attrs...)
					}),
				).Label(addr)
				if ep.URL != "" {
					chip.Tooltip(ep.URL).OnClick(func() {
						if host.OnOpenURL != nil {
							host.OnOpenURL(ep.URL, host.currentSessionID())
						} else if host.OnOpenExternal != nil {
							host.OnOpenExternal(ep.URL)
						}
					})
				}
				chip.Children(func() {
					ui.Text(addr).Style(s.Font("monospace"), s.FontSize(theme.FontLabel), s.TextColor(inkMuted), s.SingleLine(true))
				})

				ui.Spacer()
				if ep.URL != "" {
					if host.OnOpenURL != nil {
						action.IconButton(action.IconSpec{
							Key:      rowKey + "-open",
							Icon:     ic.OpenBuiltin,
							Label:    locales.DiagOpenBuiltin,
							Tooltip:  locales.DiagOpenBuiltin,
							Size:     theme.HeightXS,
							IconSize: 12,
							OnClick:  func() { host.OnOpenURL(ep.URL, host.currentSessionID()) },
						})
					}
					if host.OnOpenExternal != nil {
						extLabel := locales.DiagOpenSystem()
						if host.OnOpenURL == nil {
							extLabel = "在浏览器中打开"
						}
						action.IconButton(action.IconSpec{
							Key:      rowKey + "-ext",
							Icon:     ic.OpenSystem,
							Label:    func() string { return extLabel },
							Tooltip:  func() string { return extLabel },
							Size:     theme.HeightXS,
							IconSize: 12,
							OnClick:  func() { host.OnOpenExternal(ep.URL) },
						})
					}
				}
				action.CopyButton(action.CopySpec{
					Key:      rowKey + "-copy",
					Label:    locales.DiagCopyURL(),
					Tooltip:  locales.DiagCopyURL(),
					Text:     func() string { return copyVal },
					Size:     theme.HeightXS,
					IconSize: 12,
					OnWrite:  host.OnCopyText,
				})
			})
		})
	})
}
