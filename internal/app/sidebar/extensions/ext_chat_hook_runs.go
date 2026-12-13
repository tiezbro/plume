// ext_chat_hook_runs.go 渲染回复底部点击「钩子」打开的 500 条运行记录查看弹窗：
// 支持按事件与状态筛选、FocusBind 搜索、展示脱敏命令、耗时、退出码以及点击展开结果摘要与错误信息。
package extensions

import (
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	extmarket "plume/internal/app/sidebar/extensions/market"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/core/agent/runtime/hooks"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

// HookRunsHost 向 500 条钩子运行记录查看弹窗注入记录读源与辅助回调（零 *state.App 耦合）。
type HookRunsHost struct {
	Revision   *ui.Signal[uint64]
	Records    func() []hooks.RunRecord
	Icons      Icons
	OnCopyText func(text string)
}

func (h HookRunsHost) records() []hooks.RunRecord {
	if h.Records != nil {
		return h.Records()
	}
	return nil
}

type hookRunsSignals struct {
	st    *stateext.HookRunsModalState
	open  *ui.Signal[bool]
	query *ui.Signal[string]
	focus *ui.Signal[string]
	rev   *ui.Signal[uint64]
}

var hookRunsBridge stateBridge[*stateext.HookRunsModalState, *hookRunsSignals]

func acquireHookRunsSignals(st *stateext.HookRunsModalState) *hookRunsSignals {
	return hookRunsBridge.acquire(st, func() *hookRunsSignals {
		st.EnsureInit()
		return &hookRunsSignals{
			st: st, open: ui.NewSignal(st.Open), query: ui.NewSignal(st.Query),
			focus: ui.NewSignal(st.FocusField), rev: ui.NewSignal[uint64](0),
		}
	})
}

func (h *hookRunsSignals) sync() {
	if h == nil || h.st == nil {
		return
	}
	h.open.Set(h.st.Open)
	h.query.Set(h.st.Query)
	h.focus.Set(h.st.FocusField)
	h.rev.Update(func(v uint64) uint64 { return v + 1 })
}

// SyncHookRunsState 在外部宿主打开、关闭或修改 HookRunsModalState 后同步推送至弹窗信号图。
func SyncHookRunsState(st *stateext.HookRunsModalState) {
	if st != nil {
		hookRunsBridge.forEach(st, func(sig *hookRunsSignals) { sig.sync() })
	}
}

var allHookRunStatuses = []hooks.RunStatus{
	hooks.RunStatusOK,
	hooks.RunStatusBlocked,
	hooks.RunStatusUntrusted,
	hooks.RunStatusFailed,
	hooks.RunStatusTimeout,
	hooks.RunStatusAsync,
}

// BuildHookRunsModal 渲染回复底部「钩子」运行记录查看模态弹窗（最多展示最新 500 条，零 PressedOutside 冲突）。
func BuildHookRunsModal(st *stateext.HookRunsModalState, host HookRunsHost) {
	if st == nil {
		return
	}
	st.EnsureInit()
	lc := extmarket.NewLiveColors()
	sig := acquireHookRunsSignals(st)
	extmarket.WatchExternalRevision(host.Revision, sig.sync)
	ic := host.Icons.Resolve()
	closeModal := extmarket.WithSync(st.Close, sig.sync)

	ui.Show(sig.open, func() {
		ui.Watch(sig.focus.Get, func(cur, _ string) {
			st.FocusField = cur
		})
		filteredMemo := ui.NewMemoFunc(func() []hooks.RunRecord {
			_ = sig.query.Get()
			_ = sig.rev.Get()
			return st.FilteredRecords(host.records())
		}, slices.Equal)

		overlay.ModalDialog(overlay.ModalDialogSpec{
			BackdropKey: "ext-hook-runs-backdrop",
			DialogKey:   "ext-hook-runs-dialog",
			Label:       locales.ExtHookRunsTitle,
			Width:       stateext.HookRunsModalWidth,
			OnEscape: func() bool {
				if sig.focus.Peek() == "search" {
					st.FocusField = "dialog"
					sig.focus.Set("dialog")
					return true
				}
				return false
			},
			OnClose: closeModal,
			Body: func() {
				shell := ui.Column().Key("ext-hook-runs-shell").
					Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(theme.Space20), s.Gap(theme.Space12))
				shell.Children(func() {
					ui.Box().Key("ext-hr-focus-anchor").Style(s.Position(s.Absolute), s.Width(0), s.Height(0)).FocusBind(sig.focus, "dialog")
					ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
						ui.Icon(ic.History).Style(s.Width(16), s.Height(16), s.TextColor(lc.InkMuted), s.NoShrink(true))
						ui.Text(locales.ExtHookRunsTitle).Style(
							s.FontSize(theme.FontH2), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(lc.Ink),
						)
						ui.DynamicOn(func() string {
							filtered := filteredMemo.Get()
							return fmt.Sprintf("%d / %d", len(filtered), st.ScopedCount(host.records()))
						}, func(txt string) {
							display.Badge(display.BadgeSpec{Text: func() string { return txt }, Tone: display.BadgeNeutral})
						})
						ui.Spacer()
						action.IconButton(action.IconSpec{
							Key:      "ext-hook-runs-x",
							Icon:     ic.Close,
							Label:    locales.ExtClose,
							Size:     theme.HeightMD,
							IconSize: 14,
							OnClick:  closeModal,
						})
					})

					buildHookRunsFilters(lc, st, sig, ic)

					ui.Show(func() bool { return len(filteredMemo.Get()) == 0 }, func() {
						ui.Box().Style(s.Width(s.Fill), s.Height(220)).Children(func() {
							feedback.EmptyState(feedback.EmptySpec{
								Key:   "ext-hook-runs-empty",
								Icon:  ic.Webhook,
								Title: locales.ExtHookRunsEmpty,
								Subtitle: func() string {
									return "钩子执行后会自动脱敏并记录于此（单会话最多保留 500 条）。"
								},
							})
						})
					})
					ui.Show(func() bool { return len(filteredMemo.Get()) > 0 }, func() {
						layout.NativeScroll("ext-hook-runs-scroll", st.ScrollState(), layout.NativeScrollOptions{
							MinHeight: 200, MaxHeight: 400, Grow: true, TopInset: 4, BottomInset: func() float32 { return 4 },
						}, func() {
							ui.Column().Key("ext-hook-runs-list").Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
								ui.For(filteredMemo, func(rec hooks.RunRecord) string { return rec.ID }, func(rec hooks.RunRecord) {
									buildHookRunRow(lc, st, sig, host, rec, ic)
								})
							})
						})
					})

					ui.Row().Key("ext-hook-runs-footer").Style(s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center)).Children(func() {
						ui.Text("所有命令与输出摘要均已脱敏处理，环形缓冲上限 500 条。").Style(s.FontSize(theme.FontLabel), s.TextColor(lc.InkFaint))
						ui.Spacer()
						overlay.DialogActionButton("ext-hook-runs-close", locales.ExtClose, overlay.DialogToneSecondary, false, closeModal)
					})
				})
			},
		})
	})
}

func buildRevFilterChip[T comparable](
	rev *ui.Signal[uint64],
	syncFn func(),
	dst *T,
	val T,
	spec action.ChipSpec,
) {
	spec.Selected = extmarket.OnRev(rev, func() bool { return *dst == val })
	spec.OnClick = func() {
		*dst = val
		syncFn()
	}
	action.Chip(spec)
}

func buildHookRunsFilters(lc extmarket.LiveColors, st *stateext.HookRunsModalState, sig *hookRunsSignals, ic Icons) {
	ui.Column().Key("ext-hook-runs-filters").Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(theme.Space8)).Children(func() {
		ui.Row().Key("ext-hr-search-box").Style(
			s.Width(s.Fill), s.Height(theme.HeightDefault), s.Padding(0, theme.Space8), s.Gap(theme.Space6),
			s.Align(s.Center), s.BorderWidth(1), lc.FieldBox(),
		).Children(func() {
			ui.Icon(ic.Search).Style(s.Width(13), s.Height(13), s.TextColor(lc.InkFaint), s.NoShrink(true))
			ui.TextInputBase(sig.query).
				Placeholder("按命令、事件、匹配词或摘要筛选…").
				OnChange(func() { st.Query = sig.query.Peek() }).
				OnTextKey(func(k ui.TextKey) bool {
					if k.Mods == 0 && k.Key == ui.KeyEscape {
						st.FocusField = "dialog"
						sig.focus.Set("dialog")
						return true
					}
					return false
				}).
				Key("ext-hr-search-in").
				Ref(&st.SearchHandle).
				FocusBind(sig.focus, "search").
				Label("筛选钩子运行记录").
				Style(s.PlaceholderColor(lc.InkFaint), s.FontSize(theme.FontSmall), s.TextColor(lc.Ink), s.Grow(1), s.MinWidth(0)).
				ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
			ui.Show(func() bool { return sig.query.Get() != "" }, func() {
				action.IconButton(action.IconSpec{
					Key:      "ext-hr-search-clear",
					Icon:     ic.Close,
					Label:    locales.ExtClearSearch,
					Size:     18,
					IconSize: 11,
					OnClick: func() {
						st.Query = ""
						sig.query.Set("")
					},
				})
			})
		})

		ui.Row().Key("ext-hr-status-chips").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space4), s.Align(s.Center)).Children(func() {
			buildRevFilterChip(sig.rev, sig.sync, &st.FilterStatus, "", action.ChipSpec{
				Key: "ext-hr-st-all", Label: "全部状态", Accent: true, Height: theme.HeightSM,
			})
			for _, status := range allHookRunStatuses {
				buildRevFilterChip(sig.rev, sig.sync, &st.FilterStatus, status, action.ChipSpec{
					Key: "ext-hr-st-" + string(status), Label: hookStatusLabel(status), Accent: true, Height: theme.HeightSM,
				})
			}
		})

		ui.Row().Key("ext-hr-event-chips").Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space4), s.Align(s.Center)).Children(func() {
			buildRevFilterChip(sig.rev, sig.sync, &st.FilterEvent, "", action.ChipSpec{
				Key: "ext-hr-ev-all", Label: "全部事件", Height: theme.HeightXS, FontSize: theme.FontLabel,
			})
			for _, ev := range hooks.AllEvents {
				buildRevFilterChip(sig.rev, sig.sync, &st.FilterEvent, ev, action.ChipSpec{
					Key: "ext-hr-ev-" + string(ev), Label: string(ev), Height: theme.HeightXS, FontSize: theme.FontLabel,
				})
			}
		})
	})
}

func buildHookRunRow(lc extmarket.LiveColors, st *stateext.HookRunsModalState, sig *hookRunsSignals, host HookRunsHost, rec hooks.RunRecord, ic Icons) {
	r := lc.R
	expandedFn := extmarket.OnRev(sig.rev, func() bool { return st.ExpandedIDs[rec.ID] })
	ui.Column().Key("ext-hr-row-"+rec.ID).Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip), lc.CardBox(),
	).Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:       "ext-hr-head-" + rec.ID,
			Label:     func() string { return rec.ID },
			Tone:      primitive.ToneGhost,
			Radius:    primitive.RadiusNone,
			FillWidth: true,
			Padding:   s.Padding(theme.Space8, theme.Space10),
			Expanded:  expandedFn,
			OnClick: func() {
				st.ToggleExpanded(rec.ID)
				sig.sync()
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8), s.MinWidth(0)).Children(func() {
					ui.Icon(ic.Chevron).Style(
						s.Width(12), s.Height(12), s.TextColor(lc.InkMuted), s.NoShrink(true),
						s.Rotate(func() float32 {
							if expandedFn() {
								return 90
							}
							return 0
						}),
					)
					display.Badge(display.BadgeSpec{
						Text: func() string { return hookStatusLabel(rec.Status) },
						Tone: hookRunBadgeTone(rec.Status),
						Dot:  true,
					})
					display.Badge(display.BadgeSpec{Text: func() string { return string(rec.Event) }, Tone: display.BadgeNeutral})
					ui.Text(rec.Command).Style(s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(lc.Ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
					ui.Textf("exit %d", rec.ExitCode).Style(
						s.Font("monospace"), s.FontSize(theme.FontLabel), s.FontFeatures("tnum"),
						s.TextColor(lc.InkMuted), s.NoShrink(true),
					)
					ui.Text(formatDurationMs(rec.DurationMs)).Style(
						s.Font("monospace"), s.FontSize(theme.FontLabel), s.FontFeatures("tnum"),
						s.TextColor(lc.InkFaint), s.NoShrink(true),
					)
				})
			},
		})

		ui.Show(expandedFn, func() {
			ui.Column().Key("ext-hr-detail-"+rec.ID).Style(
				s.Width(s.Fill), s.Padding(theme.Space8, theme.Space12), s.Gap(theme.Space6), s.BorderWidth(1, 0, 0, 0),
				lc.InputPanel(),
			).Children(func() {
				metaParts := []string{"作用域：" + string(rec.Scope)}
				if rec.HookName != "" {
					metaParts = append(metaParts, "名称："+rec.HookName)
				}
				if rec.Matcher != "" {
					metaParts = append(metaParts, "匹配词："+rec.Matcher)
				}
				if rec.Timestamp > 0 {
					ts := time.UnixMilli(rec.Timestamp)
					if rec.Timestamp < 1_000_000_000_000 {
						ts = time.Unix(rec.Timestamp, 0)
					}
					metaParts = append(metaParts, "时间："+formatTimestamp(ts))
				}
				ui.Text(strings.Join(metaParts, " · ")).Style(s.FontSize(theme.FontLabel), s.TextColor(lc.InkFaint))

				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
					ui.Text("脱敏命令："+rec.Command).Style(s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(lc.Ink), s.Grow(1), s.MinWidth(0))
					if host.OnCopyText != nil {
						action.IconButton(action.IconSpec{
							Key:      "ext-hr-copy-" + rec.ID,
							Icon:     ic.Copy,
							Label:    locales.ExtCopy,
							Tooltip:  locales.ExtCopy,
							Size:     theme.HeightSM,
							IconSize: 12,
							OnClick:  func() { host.OnCopyText(rec.Command) },
						})
					}
				})

				if summary := strings.TrimSpace(rec.Summary); summary != "" {
					ui.Box().Style(
						s.Width(s.Fill), s.Padding(theme.Space6, theme.Space8), s.BorderWidth(1),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RSM), s.Background(cur.Card), s.BorderColor(cur.LineSoft))
						}),
					).Children(func() {
						ui.Text("结果摘要："+summary).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(lc.InkMuted))
					})
				}
				if errTxt := strings.TrimSpace(rec.Error); errTxt != "" {
					ui.Text("错误明细："+errTxt).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(lc.Danger))
				}
			})
		})
	})
}

func hookRunBadgeTone(st hooks.RunStatus) display.BadgeTone {
	switch st {
	case hooks.RunStatusOK:
		return display.BadgeSuccess
	case hooks.RunStatusBlocked, hooks.RunStatusUntrusted:
		return display.BadgeWarning
	case hooks.RunStatusFailed, hooks.RunStatusTimeout:
		return display.BadgeDanger
	case hooks.RunStatusAsync:
		return display.BadgeInfo
	default:
		return display.BadgeNeutral
	}
}

func buildConnectorDiagnostics(lc extmarket.LiveColors, sig *extmarket.HubSignals, serverID string, readItem func() (stateext.ConnectorItem, bool), ic Icons) {
	type diagKey struct{ missing, errMsg, stderr string }
	ui.DynamicOn(func() diagKey {
		_ = sig.Rev.Get()
		it, ok := readItem()
		if !ok {
			return diagKey{}
		}
		tail := ""
		if it.Status.State == mcp.StateFailed {
			tail = stateext.FormatRedactedStderrTail(it.Status.Stderr, stateext.DefaultStderrTailLines)
		}
		return diagKey{missing: strings.Join(it.Status.Missing, "、"), errMsg: strings.TrimSpace(it.Status.Error), stderr: tail}
	}, func(dk diagKey) {
		if dk.missing != "" {
			feedback.Banner(feedback.BannerSpec{
				Key:    "ext-conn-missing-" + serverID,
				Tone:   feedback.BannerWarning,
				Icon:   ic.Warning,
				Detail: func() string { return "缺少必需变量：" + dk.missing },
			})
		}
		if dk.errMsg != "" {
			feedback.Banner(feedback.BannerSpec{
				Key:    "ext-conn-err-" + serverID,
				Tone:   feedback.BannerDanger,
				Icon:   ic.Alert,
				Detail: func() string { return dk.errMsg },
			})
		}
		if dk.stderr != "" {
			ui.Column().Key("ext-conn-stderr-"+serverID).Style(
				s.Width(s.Fill), s.Padding(theme.Space8, theme.Space10), s.Gap(theme.Space4), s.BorderWidth(1),
				theme.StyleOf(lc.R, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RSM), s.Background(cur.Input), s.BorderColor(cur.LineSoft))
				}),
			).Children(func() {
				ui.Text("最近 stderr 输出（已脱敏）").Style(s.FontSize(theme.FontMicro), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(lc.InkFaint))
				ui.Text(dk.stderr).Style(s.Font("monospace"), s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(lc.InkMuted))
			})
		}
	})
}
