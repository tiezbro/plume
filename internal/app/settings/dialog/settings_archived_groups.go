// settings_archived_groups.go 渲染已归档聊天的项目折叠分组、滚动贴顶槽、分组标题行与单条会话行。
package dialog

import (
	"fmt"
	"math"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/edgefade"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func archivedSessionsEqual(a, b []session.Summary) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID ||
			a[i].Title != b[i].Title ||
			a[i].Pinned != b[i].Pinned ||
			a[i].MessageCount != b[i].MessageCount ||
			a[i].UpdatedAt != b[i].UpdatedAt {
			return false
		}
	}
	return true
}

func (a *view) archivedGroupStateReaders(
	gKey string,
	querySig *ui.Signal[string],
	resolveData func(bool) archivedViewData,
) (isForced, isExpanded func() bool, labelFn, countFn func() string) {
	isForced = func() bool {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		return strings.TrimSpace(querySig.Get()) != "" || a.app.Settings.ArchivedProjectFilter != "" || a.app.Settings.ArchivedSelectMode
	}
	isExpanded = func() bool {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		return isForced() || a.app.Settings.ArchivedExpandedGroups[gKey]
	}

	// 因为分组在被筛选或删空移出前可能触发一次末帧绑定读取，所以保留最近一次有效标题与条数避免闪空。
	var lastLabel string
	var lastCount int
	readHeaderMeta := func() (string, int) {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		for _, g := range resolveData(false).groups {
			if g.key == gKey {
				lastLabel = g.label
				lastCount = len(g.sessions)
				return lastLabel, lastCount
			}
		}
		return lastLabel, lastCount
	}
	labelFn = func() string {
		label, _ := readHeaderMeta()
		return label
	}
	countFn = func() string {
		_, count := readHeaderMeta()
		return fmt.Sprintf("%d", count)
	}
	return isForced, isExpanded, labelFn, countFn
}

func (a *view) buildArchivedGroupSection(
	gKey string,
	groupKeysMemo ui.Reader[[]string],
	querySig *ui.Signal[string],
	resolveData func(bool) archivedViewData,
	reducedFn func() bool,
	sticky *anim.TwoLevelStickyController,
	ap archivedPalette,
	m locales.Messages,
) {
	c := ui.Current()
	isForced, isExpanded, labelFn, countFn := a.archivedGroupStateReaders(gKey, querySig, resolveData)
	isFirstGroup := func() bool {
		keys := groupKeysMemo.Get()
		return len(keys) > 0 && keys[0] == gKey
	}

	sessionsMemo := ui.NewMemoFunc(func() []session.Summary {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		for _, g := range resolveData(false).groups {
			if g.key == gKey {
				return g.sessions
			}
		}
		return nil
	}, archivedSessionsEqual)

	grpWrap := ui.Column().Key("arch-grp-" + gKey).Style(s.Width(s.Fill))
	var headWrap ui.Element
	grpWrap.Children(func() {
		headWrap = ui.Box().Key("arch-grp-head-"+gKey).Style(
			s.Width(s.Fill), s.Height(archivedGroupHeaderHeight), s.NoShrink(true),
		)
		headWrap.Children(func() {
			ui.Show(func() bool { return !sticky.IsL1Captured(gKey) }, func() {
				a.buildArchivedGroupHeaderRow(archivedGroupHeaderSpec{
					keyPrefix:    "arch-grp-hdr-",
					groupKey:     gKey,
					isFirstGroup: isFirstGroup,
					isForced:     isForced,
					isExpanded:   isExpanded,
					label:        labelFn,
					count:        countFn,
					reducedFn:    reducedFn,
				}, ap)
			})
		})
		anim.PlumeCollapseDynamic("arch-grp-body-"+gKey, isExpanded, reducedFn, func() {
			ui.Column().Style(s.Width(s.Fill)).Children(func() {
				ui.For(sessionsMemo, func(sess session.Summary) string { return sess.ID }, func(sess session.Summary) {
					a.buildArchivedSessionRow(sess, ap, m)
				})
			})
		})
	})

	sticky.RegisterL1(gKey, headWrap, grpWrap, archivedGroupHeaderHeight, func() bool {
		return ui.Untrack(isExpanded)
	})
	ui.OnCleanup(func() {
		sticky.UnregisterL1(gKey, grpWrap)
		// 因为 OnCleanup 可能在 ui.For 响应式更新期同步执行，所以延后到下一帧同步吸顶状态避免触发 OwnedWrites。
		c.Post(sticky.Sync)
	})
}

func (a *view) buildArchivedStickyOverlay(
	sticky *anim.TwoLevelStickyController,
	scrollSt *ui.ScrollState,
	querySig *ui.Signal[string],
	resolveData func(bool) archivedViewData,
	reducedFn func() bool,
	ap archivedPalette,
) {
	ui.Show(func() bool { return sticky.Pair.Get().L1ID != "" }, func() {
		outer := ui.Box().Key("arch-sticky-slot").Style(
			s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.ZIndex(30), s.Overflow(s.Clip),
			s.Height(func() s.Length { return s.Px(sticky.Pair.Get().L1H) }),
		)
		// 指针停在 38px 贴顶条上滚动滚轮时透传给底层滚动状态，避免出现顶部 38px 死区。
		outer.OnScroll(func(ev ui.ScrollEvent) bool {
			if ev.DY == 0 || scrollSt == nil {
				return false
			}
			nextY := max(float32(0), min(ui.Untrack(scrollSt.MaxY), ui.Untrack(scrollSt.Y)+ev.DY))
			scrollSt.ScrollTo(0, nextY)
			return true
		})
		edgefade.Attach(outer, func() edgefade.Spec {
			return edgefade.Spec{TopFade: sticky.OuterTopFade.Get()}
		})
		outer.Children(func() {
			ui.Column().Key("arch-sticky-mover").Style(
				s.Width(s.Fill),
				ui.LivePose(func() s.Transform {
					if py := float32(math.Round(float64(sticky.GroupPushY.Get()))); py != 0 {
						return s.Transform{Y: py}
					}
					return s.Transform{}
				}),
			).Children(func() {
				ui.DynamicOn(func() string { return sticky.Pair.Get().L1ID }, func(l1ID string) {
					if l1ID == "" {
						return
					}
					isForced, isExpanded, labelFn, countFn := a.archivedGroupStateReaders(l1ID, querySig, resolveData)
					a.buildArchivedGroupHeaderRow(archivedGroupHeaderSpec{
						keyPrefix:          "arch-sticky-hdr-",
						groupKey:           l1ID,
						isFirstGroup:       func() bool { return true },
						isForced:           isForced,
						isExpanded:         isExpanded,
						label:              labelFn,
						count:              countFn,
						reducedFn:          reducedFn,
						stickyBottomBorder: true,
						onAfterToggle: func(expanded bool) {
							if !expanded {
								sticky.RevealCollapsed(false, l1ID)
								sticky.Sync()
							}
						},
					}, ap)
				})
			})
		})
	})
}

type archivedGroupHeaderSpec struct {
	keyPrefix          string
	groupKey           string
	isFirstGroup       func() bool
	isForced           func() bool
	isExpanded         func() bool
	label              func() string
	count              func() string
	reducedFn          func() bool
	stickyBottomBorder bool
	onAfterToggle      func(expanded bool)
}

func (a *view) buildArchivedGroupHeaderRow(spec archivedGroupHeaderSpec, ap archivedPalette) {
	gKey := spec.groupKey
	hovered := ui.NewSignal(false)
	extra := []s.Attr{
		s.Dynamic(func() s.Attr {
			cur := ap.r.Get()
			attrs := make([]s.Attr, 0, 5)
			if spec.stickyBottomBorder {
				attrs = append(attrs, s.BorderWidth(0, 0, 1, 0), s.BorderColor(cur.LineSoft))
			} else if !spec.isFirstGroup() {
				attrs = append(attrs, s.BorderWidth(1, 0, 0, 0), s.BorderColor(cur.LineSoft))
			}
			if spec.isForced() {
				attrs = append(attrs, s.Cursor(s.CursorDefault), theme.HoverAttr(cur.Animating))
			} else {
				attrs = append(attrs, s.Hover(s.Background(cur.CardHover.Alpha(0.6))), theme.HoverAttr(cur.Animating))
			}
			return s.Of(attrs...)
		}),
	}
	arrowCol := ui.AnimateColorTo(func() s.Color {
		if hovered.Get() {
			return ap.r.Get().InkMuted
		}
		return ap.r.Get().InkFaint
	}, ui.Animation{Duration: anim.PlumeDurationBase, Ease: theme.EasePlumeOut, NonMotion: true})
	rot := theme.AnimateToOrJump(func() float32 {
		if spec.isExpanded() {
			return 90
		}
		return 0
	}, ui.Animation{Duration: anim.PlumeDurationBase, Ease: theme.EasePlumeOut}, spec.reducedFn)
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        spec.keyPrefix + gKey,
		Label:      spec.label,
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusNone,
		FillWidth:  true,
		Height:     archivedGroupHeaderHeight,
		Padding:    s.Padding(0, 14),
		Align:      s.Center,
		Expanded:   spec.isExpanded,
		ExtraStyle: extra,
		OnHover:    func(in bool) { hovered.Set(in) },
		OnClick: func() {
			if !ui.Untrack(spec.isForced) {
				next := !a.app.Settings.ArchivedExpandedGroups[gKey]
				a.app.Settings.ArchivedExpandedGroups[gKey] = next
				a.app.Signals.Notify(kit.DomainSettings)
				if spec.onAfterToggle != nil {
					spec.onAfterToggle(next)
				}
			}
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Show(func() bool { return !spec.isForced() }, func() {
					ui.Icon(icons.Chevron).Style(
						s.Width(12), s.Height(12), s.NoShrink(true),
						s.TextColor(arrowCol.Get),
						ui.LivePose(func() s.Transform { return s.Transform{Rotate: rot.Get()} }),
					)
				})
				ui.Icon(icons.Folder).Style(s.Width(14), s.Height(14), s.TextColor(ap.inkMuted), s.NoShrink(true))
				ui.Text(spec.label).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(ap.ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				ui.Text(spec.count).Style(s.FontSize(11.5), s.TextColor(ap.inkFaint), s.FontFeatures("tnum"), s.NoShrink(true))
			})
		},
	})
}

func (a *view) buildArchivedSessionRow(sess session.Summary, ap archivedPalette, m locales.Messages) {
	c := ui.Current()
	title := sess.Title
	if title == "" {
		title = m.TrayNewSessionFallback()
	}
	watchSettingsBool := func(read func() bool) func() bool {
		return func() bool {
			_ = a.app.Signals.Watch(kit.DomainSettings)
			return read()
		}
	}
	ui.Row().Key("arch-"+sess.ID).Style(
		s.Width(s.Fill), s.Padding(10, 16, 10, 32), s.Gap(12), s.Align(s.Center), s.BorderWidth(1, 0, 0, 0), s.BorderColor(ap.lineSoft),
	).Children(func() {
		ui.Show(watchSettingsBool(func() bool { return a.app.Settings.ArchivedSelectMode }), func() {
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:     "arch-cb-" + sess.ID,
				Label:   func() string { return m.SettingsArchivedSelectItemLabel(title) },
				Tone:    primitive.ToneBare,
				Radius:  primitive.RadiusSM,
				Width:   22,
				Height:  22,
				Align:   s.Center,
				Justify: s.Center,
				OnClick: func() { a.toggleArchivedSelected(sess.ID) },
				Children: func(_ primitive.InteractiveState) {
					ui.DynamicOn(watchSettingsBool(func() bool { return a.app.Settings.ArchivedSelected[sess.ID] }), func(checked bool) {
						ic, col := icons.Square, ap.inkFaint
						if checked {
							ic, col = icons.CheckSquare, ap.accent
						}
						ui.Icon(ic).Style(s.Width(15), s.Height(15), s.TextColor(col))
					})
				},
			})
		})
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:     "arch-open-" + sess.ID,
			Label:   func() string { return m.SettingsArchivedOpenItemLabel(title) },
			Tone:    primitive.ToneGhost,
			Radius:  primitive.RadiusSM,
			Padding: s.Padding(4, 6),
			ExtraStyle: []s.Attr{
				s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip),
			},
			OnClick: func() {
				if a.app.Settings.ArchivedSelectMode {
					a.toggleArchivedSelected(sess.ID)
					return
				}
				a.app.CloseSettings()
				if a.host.OpenSession != nil {
					a.host.OpenSession(sess.ID)
				}
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
						if sess.Pinned {
							ui.Icon(icons.Pin).Style(s.Width(12), s.Height(12), s.TextColor(ap.accent), s.NoShrink(true))
						}
						ui.Text(title).Style(s.FontSize(13.5), s.FontWeight(500), s.TextColor(ap.ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
					})
					ui.Text(func() string {
						_ = a.app.Signals.Watch(kit.DomainSettings)
						return m.SettingsArchivedItemDetail(sess.MessageCount, kit.SessionAgeIfValid(m, sess.UpdatedAt, kit.WallNow(c)))
					}).Style(s.FontSize(12), s.TextColor(ap.inkFaint), s.SingleLine(true))
				})
			},
		})
		ui.Show(watchSettingsBool(func() bool { return !a.app.Settings.ArchivedSelectMode }), func() {
			ui.Row().Style(s.NoShrink(true), s.Gap(6), s.Align(s.Center)).Children(func() {
				kit.SettingsButton("arch-restore-"+sess.ID, m.SettingsArchivedRestore(), func() {
					if a.host.SetSessionArchived != nil {
						a.host.SetSessionArchived(sess.ID, false)
					}
					a.app.Signals.Notify(kit.DomainSettings)
				})
				kit.SettingsDangerButton("arch-del-"+sess.ID, m.SettingsArchivedDelete(), func() {
					if a.host.OpenSessionDeleteConfirm != nil {
						a.host.OpenSessionDeleteConfirm(sess)
					}
					a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
				})
			})
		})
	})
}
