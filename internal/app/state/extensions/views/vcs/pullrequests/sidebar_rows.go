// sidebar_rows.go 渲染左侧主侧栏（V15b）的多账号筛选胶囊、吸顶可折叠分组头与单条 PR 交互行。
package pullrequests

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func buildSidebarAccountPills(
	r ui.Reader[theme.Palette],
	kp string,
	ws *prWorkspaceState,
	listSnapMemo *ui.Memo[*prSideListSnap],
) {
	acctIDsMemo := ui.NewMemoFunc(func() []string {
		accts := listSnapMemo.Get().enabledAccts
		ids := make([]string, len(accts))
		for i, a := range accts {
			ids[i] = a.ID
		}
		return ids
	}, slices.Equal)
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	pillTextAttr := func(activeFn func() bool) s.Attr {
		return s.Dynamic(func() s.Attr {
			cur := r.Get()
			fg := cur.InkMuted
			if activeFn() {
				fg = cur.Ink
			}
			return s.Of(s.TextColor(fg), s.GroupHover(s.TextColor(cur.Ink)))
		})
	}
	emitPill := func(
		key string,
		labelFn func() string,
		activeFn func() bool,
		maxW float32,
		onClick func(),
		inner func(s.Attr),
	) {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key:        key,
			Label:      labelFn,
			Tone:       primitive.ToneBare,
			Radius:     primitive.RadiusBtn,
			Height:     24,
			MaxWidth:   maxW,
			ShrinkZero: true,
			Padding:    s.Padding(0, 7),
			ExtraStyle: []s.Attr{
				s.Dynamic(func() s.Attr {
					cur := r.Get()
					bg := s.Transparent
					if activeFn() {
						bg = cur.Ink.Alpha(theme.Lerp(0.07, 0.12, cur.DarkMix))
					}
					return s.Of(s.Background(bg), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
				}),
				theme.LivePressMotion(),
			},
			OnClick: onClick,
			Children: func(_ primitive.InteractiveState) {
				inner(pillTextAttr(activeFn))
			},
		})
	}

	ui.Row().Key(kp+"pr-acct-tabs").Style(
		s.Width(s.Fill), s.Gap(4), s.Align(s.Center), s.Wrap(true),
	).Children(func() {
		allFn := prWSLocFn(locales.Messages.PrFilterAll)
		allActive := func() bool {
			_ = ws.revSig.Get()
			return ws.filterAccount == ""
		}
		emitPill(kp+"pr-acct-tab-all", allFn, allActive, 0, func() {
			ws.filterAccount = ""
			ws.bump()
		}, func(textAttr s.Attr) {
			ui.Text(allFn).Style(s.FontSize(11.5), textAttr, s.SingleLine(true))
		})
		ui.For(acctIDsMemo, func(id string) string { return id }, func(acctID string) {
			findAcct := func(st *prSideListSnap) prWSAccountView {
				for _, a := range st.enabledAccts {
					if a.ID == acctID {
						return a
					}
				}
				return prWSAccountView{ID: acctID}
			}
			initAcct := findAcct(listSnapMemo.Peek())
			titleFn := func() string { return findAcct(listSnapMemo.Get()).displayTitle() }
			acctActive := func() bool {
				_ = ws.revSig.Get()
				return ws.filterAccount == acctID
			}
			emitPill(kp+"pr-acct-tab-"+acctID, titleFn, acctActive, 132, func() {
				ws.filterAccount = acctID
				ws.bump()
			}, func(textAttr s.Attr) {
				ui.Row().Style(s.Align(s.Center), s.Gap(5), s.MinWidth(0)).Children(func() {
					prWSInitialAvatar(r, initAcct.Username, 13)
					ui.Text(titleFn).Style(s.FontSize(11.5), textAttr, s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
					ui.Show(func() bool { return listSnapMemo.Get().acctErrs[acctID] != "" }, func() {
						ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(danger), s.NoShrink(true))
					})
				})
			})
		})
	})
}

func buildPRGroupSection(
	r ui.Reader[theme.Palette],
	c *ui.Context,
	kp string,
	ws *prWorkspaceState,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	isDisposed func() bool,
	onRowSelected func(),
	group prWSGroup,
	titleFn func() string,
	emphasize bool,
	isFirstFn func() bool,
	listSnapMemo *ui.Memo[*prSideListSnap],
	vibrantOuter bool,
	scroll *ui.ScrollState,
	scrollTopY func() float32,
	reducedFn func() bool,
) {
	searchingMemo := ui.NewMemo(func() bool {
		return strings.TrimSpace(ws.filterQuerySig.Get()) != ""
	})
	openMemo := ui.NewMemo(func() bool {
		_ = ws.revSig.Get()
		return searchingMemo.Get() || !ws.groupCollapsed[group]
	})
	keysMemo := ui.NewMemoFunc(func() []string {
		items := listSnapMemo.Get().visible.itemsOf(group)
		keys := make([]string, len(items))
		for i, it := range items {
			keys[i] = it.ID
		}
		return keys
	}, slices.Equal)
	lookupItem := func(id string) (pluginapi.DiffWorkspaceItem, bool) {
		for _, it := range listSnapMemo.Get().visible.itemsOf(group) {
			if it.ID == id {
				return it, true
			}
		}
		return pluginapi.DiffWorkspaceItem{}, false
	}

	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	groupLabelColor := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.InkMuted)))
	})

	ui.Column().Key(kp+"pr-sec-wrap-"+string(group)).Style(
		s.Width(s.Fill),
		s.Dynamic(func() s.Attr {
			if !isFirstFn() {
				return s.Padding(14, 0, 0, 0)
			}
			return s.Attr{}
		}),
	).Children(func() {
		secKey := kp + "pr-grp-hd-" + string(group)
		hdrHoverSig := ui.NewSignal(false)
		var hdrBox ui.Element
		hdrAttrs := []s.Attr{s.Width(s.Fill), s.Position(s.Sticky), s.Top(0), s.ZIndex(20)}
		if !vibrantOuter {
			hdrAttrs = append(hdrAttrs, s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color {
				return cur.WindowBg
			})))
		} else {
			pinnedAlpha := theme.AnimateToOrJump(func() float32 {
				if scroll != nil && scroll.Y() > 1 && hdrBox.Valid() &&
					hdrBox.Bounds().H > 0 && hdrBox.Bounds().Y <= scrollTopY()+14 {
					return 1
				}
				return 0
			}, prWSHoverFadeAnim(), reducedFn)
			hdrAttrs = append(hdrAttrs, s.Dynamic(func() s.Attr {
				cur := r.Get()
				bg := s.Transparent
				if a := pinnedAlpha.Get(); a > 0.005 {
					bg = cur.WindowBg.Alpha(theme.Lerp(0.84, 0.86, cur.DarkMix) * a)
				}
				return s.Of(s.Radius(cur.RBtn), s.Background(bg))
			}))
		}
		hdrBox = ui.Box().Key("box-" + secKey).Ref(&hdrBox).Style(hdrAttrs...).OnHover(hdrHoverSig.Set)
		hdrBox.Children(func() {
			action.RowSurface(primitive.ClickableBoxSpec{
				Key:      secKey,
				Label:    titleFn,
				Tone:     primitive.ToneBare,
				Radius:   primitive.RadiusBtn,
				Height:   28,
				Padding:  s.Padding(0, 8),
				Expanded: openMemo.Get,
				OnClick: func() {
					if !searchingMemo.Peek() {
						ws.groupCollapsed[group] = !ws.groupCollapsed[group]
						ws.bump()
					}
				},
				Children: func(_ primitive.InteractiveState) {
					ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
						ui.Text(titleFn).Style(
							s.FontSize(13), s.FontWeight(500), groupLabelColor, s.SingleLine(true), s.MinWidth(0),
						)
						ui.Show(func() bool { return !searchingMemo.Get() }, func() {
							prWSRotatingChevronReveal(openMemo, hdrHoverSig, 12, inkFaint, reducedFn)
						})
						ui.Spacer()
						ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							if emphasize {
								ui.Box().Style(
									s.Width(6), s.Height(6), s.Radius(3), s.Background(accent), s.NoShrink(true),
								)
							}
							ui.Text(func() string { return strconv.Itoa(len(keysMemo.Get())) }).Style(
								s.FontSize(11.5), s.FontFeatures("tnum"), groupLabelColor, s.SingleLine(true),
							)
						})
					})
				},
			})
		})
		display.CollapseDynamic(kp+"pr-col-"+string(group), openMemo, reducedFn, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				ui.For(keysMemo, func(id string) string { return id }, func(itemID string) {
					buildSidebarPRRow(r, c, kp, ws, callFn, isDisposed, onRowSelected, group, itemID, lookupItem, emphasize)
				})
			})
		})
	})
}

func buildSidebarPRRow(
	r ui.Reader[theme.Palette],
	c *ui.Context,
	kp string,
	ws *prWorkspaceState,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	isDisposed func() bool,
	onRowSelected func(),
	group prWSGroup,
	itemID string,
	lookupFn func(string) (pluginapi.DiffWorkspaceItem, bool),
	unreadDot bool,
) {
	var initItem pluginapi.DiffWorkspaceItem
	found := ui.Untrack(func() bool {
		var ok bool
		initItem, ok = lookupFn(itemID)
		return ok
	})
	if !found {
		return
	}

	selectedMemo := ui.NewMemo(func() bool {
		_ = ws.revSig.Get()
		return ws.selectedID == itemID
	})
	isUnreadMemo := ui.NewMemo(func() bool {
		_ = ws.revSig.Get()
		if !unreadDot {
			return false
		}
		if cur, ok := lookupFn(itemID); ok {
			return cur.Unread
		}
		return initItem.Unread
	})
	hasHLMemo := ui.NewMemo(func() bool {
		_ = ws.revSig.Get()
		exp, hasHL := ws.highlightUntil[itemID]
		return hasHL && prWSWallNow(c).Before(exp)
	})
	var cancelHL func()
	scheduleHLClear := func() {
		if cancelHL != nil {
			cancelHL()
			cancelHL = nil
		}
		exp, ok := ws.highlightUntil[itemID]
		if !ok || c == nil {
			return
		}
		rem := exp.Sub(prWSWallNow(c))
		if rem <= 0 {
			return
		}
		cancelHL = c.After(rem, func() {
			cancelHL = nil
			if !isDisposed() {
				delete(ws.highlightUntil, itemID)
				ws.bump()
			}
		})
	}
	scheduleHLClear()
	ui.Watch(hasHLMemo.Get, func(active, _ bool) {
		if active {
			scheduleHLClear()
		}
	})
	ui.OnCleanup(func() {
		if cancelHL != nil {
			cancelHL()
			cancelHL = nil
		}
	})

	rowKey := fmt.Sprintf("%spr-row-%s-%s", kp, group, itemID)
	hoveredSig := ui.NewSignal(false)
	var shell ui.Element
	reveal := func() bool { return hoveredSig.Get() || (shell.Valid() && shell.FocusWithin()) }

	shell = ui.Box().Key(rowKey).Ref(&shell).Style(
		s.Width(s.Fill),
		s.Dynamic(func() s.Attr {
			cur := r.Get()
			sel := selectedMemo.Get()
			hl := hasHLMemo.Get()
			bg := s.Transparent
			hoverBg := cur.CardHover
			switch {
			case sel:
				bg = cur.Ink.Alpha(theme.Lerp(0.06, 0.11, cur.DarkMix))
				hoverBg = cur.Ink.Alpha(theme.Lerp(0.085, 0.14, cur.DarkMix))
			case hl:
				bg = cur.Accent.Alpha(theme.Lerp(0.10, 0.16, cur.DarkMix))
			}
			return s.Of(
				s.Radius(cur.RBtn), s.Background(bg),
				s.Hover(s.Background(hoverBg)), s.Pressed(s.Background(cur.Elevated)),
				theme.HoverAttr(cur.Animating),
			)
		}),
	).OnHover(hoveredSig.Set)

	stIcon, _ := prWSStatusIconAndColor(r.Peek(), initItem)
	subRepo := fmt.Sprintf("%s #%d", initItem.Repo, initItem.Number)
	tip := fmt.Sprintf("%s\n%s", subRepo, initItem.Title)
	if initItem.Author != "" {
		tip += "\n" + initItem.Author
	}
	if initItem.BranchHead != "" {
		tip += " · " + initItem.BranchHead
	}

	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	accent := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Accent })
	okCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })
	dangerCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })

	shell.Children(func() {
		rowLabel := fmt.Sprintf("%s %s", subRepo, initItem.Title)
		action.RowSurface(primitive.ClickableBoxSpec{
			Key:              rowKey + "-btn",
			Label:            func() string { return rowLabel },
			Tooltip:          func() string { return tip },
			TooltipPlacement: theme.TooltipRight,
			Tone:             primitive.ToneBare,
			Radius:           primitive.RadiusBtn,
			ExtraStyle: []s.Attr{
				theme.LivePressMotion(),
				s.Dynamic(func() s.Attr {
					if reveal() && initItem.URL != "" {
						return s.Padding(6, 34, 6, 10)
					}
					return s.Padding(6, 8, 6, 10)
				}),
			},
			OnClick: func() {
				ws.selectPR(itemID, true, callFn, isDisposed)
				if onRowSelected != nil {
					onRowSelected()
				}
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Icon(stIcon).Style(
						s.Width(14), s.Height(14), s.NoShrink(true),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
							_, col := prWSStatusIconAndColor(cur, initItem)
							return col
						})),
					)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
							ui.Text(func() string {
								if cur, ok := lookupFn(itemID); ok {
									return cur.Title
								}
								return initItem.Title
							}).Style(
								s.FontSize(13), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
								s.Dynamic(func() s.Attr {
									w := theme.WeightRegular
									if selectedMemo.Get() {
										w = theme.WeightMedium
									}
									return s.Of(s.FontWeight(w), s.TextColor(r.Get().Ink))
								}),
							)
							ui.Show(func() bool { return !reveal() }, func() {
								ui.Show(isUnreadMemo.Get, func() {
									ui.Box().Key(rowKey+"-unread-dot").Style(
										s.Width(5), s.Height(5), s.Radius(2.5), s.Background(accent), s.NoShrink(true),
									)
								})
								if initItem.UpdatedAtUnix > 0 {
									updatedAt := time.Unix(initItem.UpdatedAtUnix, 0)
									ui.Text(func() string {
										return prWSSessionAge(locales.In(locales.ActiveLocale()), updatedAt, prWSWallNow(c))
									}).Style(
										s.FontSize(11), s.FontFeatures("tnum"), s.TextColor(inkFaint),
										s.SingleLine(true), s.NoShrink(true),
									)
								}
							})
						})
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
							prWSInitialAvatar(r, initItem.Author, 13)
							ui.Text(subRepo).Style(
								s.FontSize(11.5), s.TextColor(inkMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
							)
							ui.Show(func() bool { return !reveal() }, func() {
								chk := prWSCheckStateFromItem(initItem)
								if chk != prCheckNone {
									ui.Box().Style(
										s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
										s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color {
											return prWSCheckDotColor(cur, chk)
										})),
									)
								}
								switch strings.ToUpper(strings.TrimSpace(initItem.Meta["reviewState"])) {
								case "APPROVED":
									ui.Icon(icons.Check).Style(s.Width(11), s.Height(11), s.TextColor(okCol), s.NoShrink(true))
								case "CHANGES_REQUESTED":
									ui.Icon(icons.TriangleAlert).Style(s.Width(11), s.Height(11), s.TextColor(dangerCol), s.NoShrink(true))
								}
								if initItem.Added > 0 || initItem.Removed > 0 {
									display.DiffStat(initItem.Added, initItem.Removed, 11, 3, false, false)
								}
							})
						})
					})
				})
			},
		})
		if initItem.URL != "" {
			rawURL := initItem.URL
			ui.Show(reveal, func() {
				theme.ApplyMotion(
					ui.Row().Key(rowKey+"-hover-actions").Style(
						s.Position(s.Absolute), s.Right(6), s.Top(0), s.Bottom(0), s.Align(s.Center), s.Gap(2),
					),
					prWSHoverRevealSpec(),
				).Children(func() {
					action.IconButton(action.IconSpec{
						Key:        rowKey + "-ext",
						Icon:       icons.ExternalLink,
						Label:      prWSLocFn(locales.Messages.PrOpenExternal),
						Tooltip:    prWSLocFn(locales.Messages.PrOpenExternal),
						Size:       22,
						IconSize:   13,
						ShrinkZero: true,
						OnClick:    func() { ws.openExternalPRURL(itemID, rawURL, callFn, isDisposed) },
					})
				})
			})
		}
	})
}

func prWSHoverFadeAnim() ui.Animation {
	return ui.Animation{Duration: motion.DurationInstant, Ease: motion.EaseOut}
}

func prWSHoverRevealSpec() motion.Spec {
	return motion.Spec{
		Transition: ui.Transition{
			Animation: ui.Animation{Duration: motion.DurationInstant, Ease: motion.EaseOut},
			Opacity:   true,
		},
		Enter:    s.Opacity(0),
		HasEnter: true,
	}
}

func prWSRotatingChevronReveal(
	open *ui.Memo[bool],
	visible *ui.Signal[bool],
	size float32,
	col func() s.Color,
	reducedFn func() bool,
) ui.Element {
	ic := ui.Icon(icons.Chevron).Style(s.Width(size), s.Height(size), s.TextColor(col), s.NoShrink(true))
	alpha := theme.AnimateToOrJump(func() float32 {
		if visible.Get() {
			return 1
		}
		return 0
	}, ui.Animation{Duration: motion.DurationSmall, Ease: motion.EaseOutStrong, NonMotion: true}, reducedFn)
	rot := theme.AnimateToOrJump(func() float32 {
		if open.Get() {
			return 90
		}
		return 0
	}, ui.Animation{Duration: motion.DurationSmall, Ease: motion.EaseOutStrong}, reducedFn)
	return ic.Style(ui.LiveOpacity(alpha), ui.LivePose(ui.AnimatedPose{Rotate: rot}))
}
