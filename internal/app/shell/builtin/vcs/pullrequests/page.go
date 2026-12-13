// page.go 实现 RailPageContributor：独立页「拉取请求」入口与角标、主舞台详情壳层编排、多账号切换胶囊与 PR 侧栏行。
// 左侧拉取请求列表已通过 RailPageSidebarContributor（page_list.go）接管宿主左侧主侧边栏主体区，避免出现双侧边栏。
package pullrequests

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	domain "plume/internal/plugin/builtin/vcs/pullrequests"
	"plume/internal/plugin/builtin/vcs/pullrequests/forge"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type prStageKey struct {
	signedOut   bool
	selectedKey string
}

// RailPages 向活动栏注册「拉取请求」页面入口，并上报「等你审查」待处理角标计数。
func (p *Plugin) RailPages(m locales.Messages) []stateplugins.RailPageSpec {
	if !p.enabled.Load() {
		p.pageVisible.Store(false)
		return nil
	}
	p.syncPageVisibleFromUI()
	badge := 0
	if svc := p.Service(); svc != nil {
		badge = svc.Snapshot().WaitingReviewCount()
	}
	return []stateplugins.RailPageSpec{{
		ID: domain.RailPageID, Title: m.PrPageTitle(), Tooltip: m.PrPageTitle(),
		Icon: icons.GitPullRequestArrow, BadgeCount: badge, Order: railPageOrder,
	}}
}

// BuildRailPage 渲染「拉取请求」独立主舞台（详情区或未连接账号引导）；
// 按选中 PR 键稳定挂载详情壳层，切换 Tab/折叠/编辑审查草稿均不重建详情壳层。
func (p *Plugin) BuildRailPage(_ locales.Messages, pageID string, width, _ float32) {
	if !p.enabled.Load() || pageID != domain.RailPageID {
		return
	}
	p.ensureSignals()
	r := theme.Reader()
	reducedFn := p.prReducedFn(r, false)

	stageMemo := ui.NewMemo(func() prStageKey {
		_ = p.pageRevFn()
		svc := p.Service()
		if svc == nil {
			return prStageKey{signedOut: true}
		}
		p.inBuild = true
		defer func() { p.inBuild = false }()

		p.observePageVisibilityAndFocus()
		accounts, snap := svc.Store().List(), svc.Snapshot()
		if len(accounts) == 0 {
			return prStageKey{signedOut: true}
		}
		grouped := domain.FilterAndGroup(snap.Items, domain.FilterOptions{AccountID: p.filterAccount, Query: p.filterQuery})
		visibleGrouped := filterGroupedByTab(grouped, p.listFilter)
		if p.selectedKey != "" {
			for i := range snap.Items {
				if snap.Items[i].Key() == p.selectedKey {
					return prStageKey{selectedKey: p.selectedKey}
				}
			}
		}
		if first, ok := firstVisiblePR(visibleGrouped); ok {
			p.selectPR(first, false)
			return prStageKey{selectedKey: first.Key()}
		}
		return prStageKey{}
	})

	ui.Row().Key("pr-page").Style(
		s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	).Children(func() {
		ui.DynamicOn(stageMemo.Get, func(sk prStageKey) {
			if sk.signedOut {
				p.buildSignedOutStagePane(r)
				return
			}
			if sk.selectedKey == "" {
				p.buildEmptyDetailPane(r)
				return
			}
			p.buildDetailPane(r, sk.selectedKey, max(float32(320), width), reducedFn)
		})
	})

	ui.Show(p.pageBool(func() bool { return p.pendingConfirm != nil }), func() {
		p.buildReviewConfirmDialog(r)
	})
}

func (p *Plugin) buildSignedOutStagePane(r ui.Reader[theme.Palette]) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Column().Key("pr-stage-signed-out").Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
		s.Padding(theme.Space24), s.Gap(theme.Space12), s.Align(s.Center), s.Justify(s.Center),
	).Children(func() {
		ui.Icon(icons.GitPullRequestArrow).Style(s.Width(24), s.Height(24), s.TextColor(inkFaint))
		ui.Text(prLocFn(locales.Messages.PrEmptyNoAccountsTitle)).Style(s.FontSize(theme.FontTitle), s.FontWeight(theme.WeightMedium), s.TextColor(ink), s.TextAlign(s.Center))
		ui.Text(prLocFn(locales.Messages.PrHostsSupported)).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.TextAlign(s.Center))
		action.Button(action.ButtonSpec{
			Key:     "pr-stage-open-hosting-settings",
			Label:   prLocFn(locales.Messages.PrEmptyAddAccount),
			Icon:    icons.UserPlus,
			Tone:    action.ToneOutline,
			Size:    action.SizeMD,
			OnClick: func() { p.openHostingSettings() },
		})
	})
}

func (p *Plugin) selectPR(pr forge.PRSummary, markRead bool) {
	key := pr.Key()
	changed := p.selectedKey != key
	p.selectedKey = key
	if markRead {
		if svc := p.Service(); svc != nil {
			// 仅在用户显式点开 PR 时标记已读，避免首屏默认选中静默清掉未读小点。
			_ = svc.MarkRead(pr)
		}
	}
	if changed {
		p.detailScroll, p.codeScroll, p.detailOpenedKey = nil, nil, ""
		p.summaryOpen, p.checksOpen, p.activityOpen = true, false, false
		clear(p.activityItemExp)
	}
	p.loadPRDetailAsync(pr, false)
	p.bumpPage()
}

// HasRailPageOverlay 报告拉取请求主舞台页内当前是否有确认弹窗，供宿主 Escape 快捷键优先交由页内浮层消费。
func (p *Plugin) HasRailPageOverlay() bool { return p != nil && p.pendingConfirm != nil }

func (p *Plugin) openHostingSettings() {
	if p.app == nil {
		return
	}
	p.app.OpenSettings(state.SecHosting)
	p.app.Settings.SettingsScroll = nil
	p.syncPageVisibleFromUI()
	p.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
	p.requestRepaint()
}

func (p *Plugin) buildSidebarAccountPills(
	r ui.Reader[theme.Palette], kp string,
	listSnapMemo *ui.Memo[*prListSnap], reducedFn func() bool,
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
			cur, fg := r.Get(), r.Peek().InkMuted
			if activeFn() {
				fg = cur.Ink
			} else {
				fg = cur.InkMuted
			}
			return s.Of(s.TextColor(fg), s.GroupHover(s.TextColor(cur.Ink)))
		})
	}
	emitPill := func(key string, labelFn func() string, activeFn func() bool, maxW float32, onClick func(), inner func(textAttr s.Attr)) {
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
					cur, bg := r.Get(), s.Transparent
					if activeFn() {
						bg = cur.Ink.Alpha(theme.Lerp(0.07, 0.12, cur.DarkMix))
					}
					return s.Of(s.Background(bg), s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating))
				}),
				prPressAttr(r, reducedFn),
			},
			OnClick: onClick,
			Children: func(_ primitive.InteractiveState) {
				inner(pillTextAttr(activeFn))
			},
		})
	}

	ui.Row().Key(kp+"pr-acct-tabs").Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center), s.Wrap(true)).Children(func() {
		allFn := prLocFn(locales.Messages.PrFilterAll)
		emitPill(kp+"pr-acct-tab-all", allFn, p.pageRevBool(func() bool { return p.filterAccount == "" }), 0, func() {
			p.filterAccount = ""
			p.bumpPage()
		}, func(textAttr s.Attr) {
			ui.Text(allFn).Style(s.FontSize(11.5), textAttr, s.SingleLine(true))
		})
		ui.For(acctIDsMemo, func(id string) string { return id }, func(acctID string) {
			findAcct := func(st *prListSnap) domain.AccountView {
				for _, a := range st.enabledAccts {
					if a.ID == acctID {
						return a
					}
				}
				return domain.AccountView{ID: acctID}
			}
			initAcct := findAcct(listSnapMemo.Peek())
			titleFn := func() string { return findAcct(listSnapMemo.Get()).DisplayTitle() }
			emitPill(kp+"pr-acct-tab-"+acctID, titleFn, p.pageRevBool(func() bool { return p.filterAccount == acctID }), 132, func() {
				p.filterAccount = acctID
				p.bumpPage()
			}, func(textAttr s.Attr) {
				ui.Row().Style(s.Align(s.Center), s.Gap(5), s.MinWidth(0)).Children(func() {
					p.buildAvatar(r, initAcct.Username, initAcct.AvatarURL, initAcct.BaseURL, 13)
					ui.Text(titleFn).Style(s.FontSize(11.5), textAttr, s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
					ui.Show(func() bool { return listSnapMemo.Get().acctErrs[acctID] != "" }, func() {
						ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(danger), s.NoShrink(true))
					})
				})
			})
		})
	})
}

func (p *Plugin) buildSidebarPRRow(
	r ui.Reader[theme.Palette], c *ui.Context, kp string,
	group forge.PRGroup, itemKey string, lookupFn func(string) (forge.PRSummary, bool),
	unreadDot bool, reducedFn func() bool,
) {
	var initItem forge.PRSummary
	found := ui.Untrack(func() bool {
		var ok bool
		initItem, ok = lookupFn(itemKey)
		return ok
	})
	if !found {
		return
	}
	selectedMemo := p.pageRevBoolMemo(func() bool { return p.selectedKey == itemKey })
	isUnreadMemo := ui.NewMemo(func() bool {
		_ = p.pageRevFn()
		if !unreadDot {
			return false
		}
		svc := p.Service()
		if svc == nil {
			return false
		}
		cur, ok := lookupFn(itemKey)
		if !ok {
			cur = initItem
		}
		return svc.IsUnread(cur)
	})
	hasHLMemo := ui.NewMemo(func() bool {
		_ = p.pageRevFn()
		now := p.now()
		exp, hasHL := p.highlightUntil[itemKey]
		if hasHL && !now.Before(exp) {
			delete(p.highlightUntil, itemKey)
			return false
		}
		if hasHL {
			ui.OnCleanup(c.After(exp.Sub(now), func() { p.bumpPage() }))
		}
		return hasHL
	})

	rowKey, hoveredSig := fmt.Sprintf("%spr-row-%s-%s", kp, group, itemKey), ui.NewSignal(false)
	var shell ui.Element
	reveal := func() bool { return hoveredSig.Get() || (shell.Valid() && shell.FocusWithin()) }

	shell = ui.Box().Key(rowKey).Ref(&shell).Style(
		s.Width(s.Fill),
		s.Dynamic(func() s.Attr {
			cur, sel, hl := r.Get(), selectedMemo.Get(), hasHLMemo.Get()
			bg, hoverBg := s.Transparent, cur.CardHover
			switch {
			case sel:
				bg, hoverBg = cur.Ink.Alpha(theme.Lerp(0.06, 0.11, cur.DarkMix)), cur.Ink.Alpha(theme.Lerp(0.085, 0.14, cur.DarkMix))
			case hl:
				bg = cur.Accent.Alpha(theme.Lerp(0.10, 0.16, cur.DarkMix))
			}
			return s.Of(s.Radius(cur.RBtn), s.Background(bg), s.Hover(s.Background(hoverBg)), s.Pressed(s.Background(cur.Elevated)), theme.HoverAttr(cur.Animating))
		}),
	).OnHover(hoveredSig.Set)

	stIcon, _ := prStatusIconAndColor(r.Peek(), initItem)
	subRepo := fmt.Sprintf("%s #%d", initItem.RepoFullName, initItem.Number)
	tip := fmt.Sprintf("%s\n%s", subRepo, initItem.Title)
	if initItem.Author != "" {
		tip += "\n" + initItem.Author
	}
	if initItem.HeadBranch != "" {
		tip += " · " + initItem.HeadBranch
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
				prPressAttr(r, reducedFn),
				s.Dynamic(func() s.Attr {
					if reveal() && initItem.WebURL != "" {
						return s.Padding(6, 34, 6, 10)
					}
					return s.Padding(6, 8, 6, 10)
				}),
			},
			OnClick: func() {
				prCopy := initItem
				_ = ui.Untrack(func() bool {
					if latest, ok := lookupFn(itemKey); ok {
						prCopy = latest
					}
					return true
				})
				p.selectPR(prCopy, true)
				if kp != "" && p.app != nil {
					p.app.SidebarOpen = false
				}
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Icon(stIcon).Style(
						s.Width(14), s.Height(14), s.NoShrink(true),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
							_, col := prStatusIconAndColor(cur, initItem)
							return col
						})),
					)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
							ui.Text(func() string {
								if cur, ok := lookupFn(itemKey); ok {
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
									ui.Box().Key(rowKey+"-unread-dot").Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(accent), s.NoShrink(true))
								})
								if !initItem.UpdatedAt.IsZero() {
									ui.Text(func() string { return kit.SessionAgeFor(locales.In(c.Locale()), initItem.UpdatedAt, p.now()) }).Style(
										s.FontSize(11), s.FontFeatures("tnum"), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true),
									)
								}
							})
						})
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
							p.buildAvatar(r, initItem.Author, initItem.AuthorAvatar, initItem.BaseURL, 13)
							ui.Text(subRepo).Style(s.FontSize(11.5), s.TextColor(inkMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
							ui.Show(func() bool { return !reveal() }, func() {
								if initItem.Checks != forge.CheckNone {
									ui.Box().Style(
										s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true),
										s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return prCheckDotColor(cur, initItem.Checks) })),
									)
								}
								switch strings.ToUpper(initItem.ReviewState) {
								case "APPROVED":
									ui.Icon(icons.Check).Style(s.Width(11), s.Height(11), s.TextColor(okCol), s.NoShrink(true))
								case "CHANGES_REQUESTED":
									ui.Icon(icons.TriangleAlert).Style(s.Width(11), s.Height(11), s.TextColor(dangerCol), s.NoShrink(true))
								}
								if initItem.Additions > 0 || initItem.Deletions > 0 {
									display.DiffStat(initItem.Additions, initItem.Deletions, 11, 3, false, false)
								}
							})
						})
					})
				})
			},
		})
		if initItem.WebURL != "" {
			url := initItem.WebURL
			ui.Show(reveal, func() {
				theme.ApplyMotion(
					ui.Row().Key(rowKey+"-hover-actions").Style(s.Position(s.Absolute), s.Right(6), s.Top(0), s.Bottom(0), s.Align(s.Center), s.Gap(2)),
					anim.HoverRevealTransition(),
				).Children(func() {
					action.IconButton(action.IconSpec{
						Key:        rowKey + "-ext",
						Icon:       icons.ExternalLink,
						Label:      prLocFn(locales.Messages.PrOpenExternal),
						Tooltip:    prLocFn(locales.Messages.PrOpenExternal),
						Size:       22,
						IconSize:   13,
						ShrinkZero: true,
						OnClick:    func() { p.openURL(url) },
					})
				})
			})
		}
	})
}
