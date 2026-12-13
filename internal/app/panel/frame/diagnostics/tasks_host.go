// tasks_host.go 定义右侧「后台任务」面板（⌘J）的宿主契约 TasksHost 与 1.0 响应式主布局入口 BuildTasksPanel。
package diagnostics

import (
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	statediag "plume/internal/app/state/diagnostics"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/theme"
)

// TasksHost 向后台任务面板注入会话任务快照、按需端口发现、日志读取与停止/打开链接回调。
type TasksHost struct {
	Shown       bool
	Reduced     bool
	Now         time.Time
	ScratchRoot string
	Icons       Icons

	// 1.0 响应式读源与外部修订信号。
	SessionID func() string
	Jobs      func() []bgjobs.JobSnapshot
	Subagents func() []statediag.SubagentItem
	LoadError func() string
	Revision  *ui.Signal[uint64]

	// OnDiscoverEndpoints 在面板打开时按需触发一次端口发现（仅在面板打开且尚未发现或点击刷新时调用）。
	OnDiscoverEndpoints func(sessionID string, jobs []bgjobs.JobSnapshot)
	// OnStopJob 终止任务；force=false 软停（进入 StatusStopping），force=true 经二次确认后强杀进程树。
	OnStopJob func(sessionID, jobID string, force bool) error
	// OnReadTail 读取 ≤256KiB 日志尾窗；未提供且 job.LogPath 非空时回退直接调用 bgjobs.ReadTailPreview。
	OnReadTail func(job bgjobs.JobSnapshot) (text string, truncated bool, err error)
	// OnReadFullLog 读取 ≤2MiB 完整日志开头；未提供且 job.LogPath 非空时回退直接调用 bgjobs.ReadFullLogHead。
	OnReadFullLog func(job bgjobs.JobSnapshot) (text string, truncated bool, err error)

	OnOpenSubagent func(sessionID, taskID string)
	OnStopSubagent func(taskID string) error
	OnOpenURL      func(rawURL, sessionID string)
	OnOpenExternal func(rawURL string)
	OnOpenFile     func(path string) error
	OnCopyText     func(text string)
}

func (h TasksHost) currentSessionID() string {
	if h.SessionID != nil {
		return h.SessionID()
	}
	return ""
}

func (h TasksHost) currentJobs() []bgjobs.JobSnapshot {
	if h.Jobs != nil {
		return h.Jobs()
	}
	return nil
}

func (h TasksHost) currentSubagents() []statediag.SubagentItem {
	if h.Subagents != nil {
		return h.Subagents()
	}
	return nil
}

func (h TasksHost) currentLoadError() string {
	if h.LoadError != nil {
		return strings.TrimSpace(h.LoadError())
	}
	return ""
}

func (h TasksHost) nowAt(tick time.Time) time.Time {
	if !h.Now.IsZero() {
		return h.Now
	}
	if !tick.IsZero() {
		return tick
	}
	return time.Now()
}

// BuildTasksPanel 渲染右侧「后台任务」面板主体（含筛选条、运行中/已结束分区、端口签与 240px 输出区）。
func BuildTasksPanel(st *statediag.JobsPanelState, host TasksHost) {
	if st == nil {
		return
	}
	c := ui.Current()
	sid := host.currentSessionID()
	st.ResetForSession(sid)
	ic := host.Icons.Resolve()

	initNow := resolveInitTime(host.Now)
	initJobs := host.currentJobs()
	discoveredNow := false
	if host.Shown && host.OnDiscoverEndpoints != nil && (!st.EndpointsLoaded || st.EndpointsSessionID != sid) {
		st.EndpointsLoaded = true
		st.EndpointsSessionID = sid
		host.OnDiscoverEndpoints(sid, initJobs)
		discoveredNow = true
	}

	locatedID := ""
	if st.LocateJobID != "" {
		if found, id := st.ConsumeLocate(initJobs, initNow); found {
			locatedID = id
		}
	}

	bridge, created := acquireTasksBridge(st, initNow)
	watchExternalRevision(host.Revision, bridge.syncFromState)
	if !created && (discoveredNow || locatedID != "") && c != nil {
		c.Post(bridge.syncFromState)
	}
	bindTasksTicker(st, host, bridge)

	partitioned := func() (runJobs, endJobs []bgjobs.JobSnapshot, runSubs, endSubs []statediag.SubagentItem) {
		_ = bridge.rev.Get()
		_ = bridge.filter.Get()
		runJobs, endJobs = st.PartitionJobs(host.currentJobs())
		runSubs, endSubs = partitionSubagents(host.currentSubagents(), st.Filter)
		return runJobs, endJobs, runSubs, endSubs
	}
	runningJobIDs := ui.NewMemoFunc(func() []string {
		rj, _, _, _ := partitioned()
		return jobIDsOf(rj)
	}, slices.Equal)
	endedJobIDs := ui.NewMemoFunc(func() []string {
		_, ej, _, _ := partitioned()
		return jobIDsOf(ej)
	}, slices.Equal)
	runningSubIDs := ui.NewMemoFunc(func() []string {
		_, _, rs, _ := partitioned()
		return subagentIDsOf(rs)
	}, slices.Equal)
	endedSubIDs := ui.NewMemoFunc(func() []string {
		_, _, _, es := partitioned()
		return subagentIDsOf(es)
	}, slices.Equal)

	lookupJob := func(id string) (bgjobs.JobSnapshot, bool) {
		_ = bridge.rev.Get()
		return peekJob(host, id)
	}
	lookupSub := func(id string) (statediag.SubagentItem, bool) {
		_ = bridge.rev.Get()
		for _, sub := range host.currentSubagents() {
			if sub.ID == id {
				return sub, true
			}
		}
		return statediag.SubagentItem{}, false
	}

	ui.Column().Key("diag-tasks-panel").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.MinWidth(0)).Children(func() {
		buildTasksToolbar(st, host, bridge, ic)

		buildReactiveBanner("diag-tasks-load-err", feedback.BannerDanger, ic.Alert,
			s.Padding(theme.Space6, theme.Space10, 0, theme.Space10),
			watchRev(bridge.rev, host.currentLoadError))
		buildReactiveBanner("diag-tasks-act-err", feedback.BannerDanger, ic.Alert,
			s.Padding(theme.Space6, theme.Space10, 0, theme.Space10),
			watchRev(bridge.rev, func() string { return strings.TrimSpace(st.ActionError) }))
		buildReactiveBanner("diag-tasks-locate-miss", feedback.BannerInfo, ic.Alert,
			s.Padding(theme.Space6, theme.Space10, 0, theme.Space10),
			func() string {
				_ = bridge.rev.Get()
				if st.LocateMissing == "" {
					return ""
				}
				return locales.DiagOutputGone()
			})

		isEmpty := ui.NewMemo(func() bool {
			_ = bridge.rev.Get()
			total := len(runningJobIDs.Get()) + len(endedJobIDs.Get()) + len(runningSubIDs.Get()) + len(endedSubIDs.Get())
			return total == 0 && host.currentLoadError() == ""
		})

		ui.Show(isEmpty, func() {
			feedback.EmptyState(feedback.EmptySpec{
				Key:      "diag-tasks-empty",
				Icon:     ic.Tasks,
				Title:    locales.DiagTasksTitle,
				Subtitle: locales.DiagTaskEmpty,
			})
		}, func() {
			layout.NativeScroll("diag-tasks-scroll", st.ScrollState(), layout.NativeScrollOptions{
				TopInset: 4, BottomInset: func() float32 { return 4 },
			}, func() {
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
					ui.Column().Key("diag-tasks-list").Style(
						s.Grow(1), s.MinWidth(0), s.MaxWidth(896),
						s.Padding(theme.Space8, theme.Space10, theme.Space12, theme.Space10), s.Gap(theme.Space12),
					).Children(func() {
						ui.Show(func() bool { return len(runningJobIDs.Get())+len(runningSubIDs.Get()) > 0 }, func() {
							buildTaskGroup("running", locales.DiagJobRunning,
								func() int { return len(runningJobIDs.Get()) + len(runningSubIDs.Get()) },
								func() string {
									_ = bridge.rev.Get()
									if st.DiscoveryError != "" {
										return locales.DiagPortFailed(st.DiscoveryError)
									}
									return ""
								},
								nil, nil, ic, func() {
									ui.For(runningSubIDs, func(id string) string { return id }, func(id string) {
										buildSubagentCard(st, host, bridge, id, lookupSub, ic)
									})
									ui.For(runningJobIDs, func(id string) string { return id }, func(id string) {
										buildJobCard(st, host, bridge, id, lookupJob, ic, id == locatedID)
									})
								})
						})

						ui.Show(func() bool { return len(endedJobIDs.Get())+len(endedSubIDs.Get()) > 0 }, func() {
							buildTaskGroup("ended", locales.DiagJobEnded,
								func() int { return len(endedJobIDs.Get()) + len(endedSubIDs.Get()) },
								nil, bridge.endedOpen,
								func() {
									st.EndedOpen = !st.EndedOpen
									bridge.endedOpen.Set(st.EndedOpen)
								}, ic, func() {
									ui.For(endedSubIDs, func(id string) string { return id }, func(id string) {
										buildSubagentCard(st, host, bridge, id, lookupSub, ic)
									})
									ui.For(endedJobIDs, func(id string) string { return id }, func(id string) {
										buildJobCard(st, host, bridge, id, lookupJob, ic, id == locatedID)
									})
								})
						})
					})
				})
			})
		})
	})
}

func bindTasksTicker(st *statediag.JobsPanelState, host TasksHost, bridge *tasksBridge) {
	c := ui.Current()
	var cancelTick func()
	stopTick := func() {
		if cancelTick != nil {
			cancelTick()
			cancelTick = nil
		}
	}
	ui.OnCleanup(stopTick)
	ui.Effect(func() {
		_ = bridge.rev.Get()
		now := host.nowAt(bridge.tick.Get())
		stopTick()
		if !host.Now.IsZero() || !host.Shown || c == nil {
			return
		}
		delay := nextTasksRefreshDelay(st, host.currentJobs(), host.currentSubagents(), now)
		if delay <= 0 {
			return
		}
		cancelTick = c.After(delay, func() {
			cancelTick = nil
			nextNow := c.Now()
			refreshExpandedRunningOutputs(st, host, host.currentJobs(), nextNow)
			bridge.tick.Set(nextNow)
			if st.HighlightJobID != "" {
				if lit, _ := st.IsHighlighted(st.HighlightJobID, nextNow); !lit {
					bridge.highlightJobID.Set("")
				}
			}
		})
	})
}

func buildTasksToolbar(st *statediag.JobsPanelState, host TasksHost, bridge *tasksBridge, ic Icons) {
	pal := theme.Reader()
	ui.Row().Key("diag-tasks-toolbar").Style(
		s.Width(s.Fill), s.NoShrink(true),
		s.Padding(theme.Space6, theme.Space10, theme.Space6, theme.Space10),
		s.Gap(theme.Space6), s.Align(s.Center),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.LineSoft })),
	).Children(func() {
		form.SegmentedOptions("diag-tasks-filter", bridge.filter, []form.SegmentedOption{
			{Label: locales.DiagFilterAll},
			{Label: locales.DiagJobRunning},
			{Label: locales.DiagJobEnded},
		}, true, func(sel int) {
			st.Filter = statediag.JobFilter(sel)
			bridge.bump()
		})
		ui.Spacer()
		if host.OnDiscoverEndpoints != nil {
			action.IconButton(action.IconSpec{
				Key:      "diag-tasks-refresh",
				Icon:     ic.Refresh,
				Label:    locales.DiagRefresh,
				Tooltip:  locales.DiagRefresh,
				Size:     theme.HeightSM,
				IconSize: 13,
				OnClick: func() {
					st.ActionError = ""
					st.DiscoveryError = ""
					host.OnDiscoverEndpoints(host.currentSessionID(), host.currentJobs())
					bridge.syncFromState()
				},
			})
		}
	})
}

func buildTaskGroup(
	kind string, title func() string, countFn func() int, alertTipFn func() string,
	openSig *ui.Signal[bool], onToggle func(), ic Icons, body func(),
) {
	pal := theme.Reader()
	inkFaint := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Column().Key("diag-tasks-group-"+kind).Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
		ui.Row().Key("diag-tasks-group-head-"+kind).Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			renderTitle := func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
					if onToggle != nil && openSig != nil {
						ui.Icon(ic.Chevron).Style(s.Width(12), s.Height(12), s.NoShrink(true),
							s.Rotate(func() float32 {
								if openSig.Get() {
									return 90
								}
								return 0
							}))
					}
					ui.Text(title).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.SingleLine(true))
					ui.Text(func() string { return strconv.Itoa(countFn()) }).Style(
						s.FontSize(theme.FontCaption), s.FontFeatures("tnum"), s.TextColor(inkFaint), s.SingleLine(true))
				})
			}
			if onToggle != nil && openSig != nil {
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:      "diag-tasks-group-toggle-" + kind,
					Label:    title,
					Tone:     primitive.ToneBare,
					Radius:   primitive.RadiusSM,
					Padding:  s.Padding(theme.Space2, theme.Space4),
					Expanded: openSig.Get,
					ExtraStyle: []s.Attr{
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RSM), s.TextColor(cur.InkFaint), s.Hover(s.TextColor(cur.InkMuted)), theme.HoverAttr(cur.Animating))
						}),
					},
					OnClick:  onToggle,
					Children: func(primitive.InteractiveState) { renderTitle() },
				})
			} else {
				ui.Box().Style(s.Padding(theme.Space2, theme.Space4), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted }))).Children(renderTitle)
			}
			ui.Spacer()
			if alertTipFn != nil {
				ui.Show(func() bool { return alertTipFn() != "" }, func() {
					ui.Box().Key("diag-tasks-port-alert").Tooltip(alertTipFn).Label(alertTipFn).Children(func() {
						ui.Icon(ic.Alert).Style(s.Width(12), s.Height(12), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Warning })))
					})
				})
			}
		})
		if body != nil {
			if openSig != nil {
				ui.Show(openSig, func() {
					ui.Column().Key("diag-tasks-group-body-"+kind).Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(body)
				})
			} else {
				ui.Column().Key("diag-tasks-group-body-"+kind).Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(body)
			}
		}
	})
}

func buildReactiveBanner(key string, tone feedback.BannerTone, icon *ui.SVG, pad s.Attr, detailFn func() string) {
	ui.Show(func() bool { return detailFn() != "" }, func() {
		ui.Box().Key(key).Style(s.Width(s.Fill), pad).Children(func() {
			feedback.Banner(feedback.BannerSpec{Key: key + "-banner", Tone: tone, Icon: icon, Detail: detailFn})
		})
	})
}

func resolveInitTime(override time.Time) time.Time {
	if !override.IsZero() {
		return override
	}
	if c := ui.Current(); c != nil {
		return c.Now()
	}
	return time.Now()
}
