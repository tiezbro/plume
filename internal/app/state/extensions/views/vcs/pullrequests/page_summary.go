// page_summary.go 渲染拉取请求「摘要」页：标题与 Byline、5 行元数据、Flat 折叠区（Markdown 描述/检查明细/活动入口）
// 与响应式 Markdown 主题及底部轻量「询问 Agent」按钮。
package pullrequests

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

func buildSummaryView(
	r ui.Reader[theme.Palette],
	c *ui.Context,
	ws *prWorkspaceState,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	key string,
	pr pluginapi.DiffWorkspaceItem,
	detail *pluginapi.DiffWorkspaceDetailResponse,
	meta *prWSDetailMetaResp,
	loading bool,
	detailScroll *ui.ScrollState,
	reducedFn func() bool,
	isDisposed func() bool,
) {
	now := prWSWallNow(c)
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })

	layout.NativeScroll("pr-detail-scroll-"+key, detailScroll, layout.NativeScrollOptions{
		TopInset:    4,
		BottomInset: func() float32 { return 10 },
	}, func() {
		ui.Column().Key("pr-summary-body-"+key).Style(
			s.Width(s.Fill), s.Padding(theme.Space4, theme.Space20, theme.Space24, theme.Space20),
		).Children(func() {
			// 1. H1 标题
			ui.Text(pr.Title).Style(
				s.FontSize(18), s.FontWeight(theme.WeightSemibold), s.LineHeight(1.35), s.TextColor(ink),
			).Selectable()

			// 2. Byline：头像 + 作者 + · + 相对时间 + 仓库 #编号
			ui.Row().Key("pr-byline-"+key).Style(
				s.Width(s.Fill), s.Padding(theme.Space8, 0, theme.Space16, 0), s.Gap(theme.Space8), s.Align(s.Center),
			).Children(func() {
				prWSInitialAvatar(r, pr.Author, 17)
				if pr.Author != "" {
					ui.Text(pr.Author).Style(
						s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.SingleLine(true), s.NoShrink(true),
					)
				}
				at := prWSItemCreatedAt(pr, meta)
				if at.IsZero() && pr.UpdatedAtUnix > 0 {
					at = time.Unix(pr.UpdatedAtUnix, 0)
				}
				if !at.IsZero() {
					ui.Text("·").Style(
						s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true),
					)
					ui.Text(func() string {
						return prWSSessionAge(locales.In(locales.ActiveLocale()), at, now)
					}).Style(
						s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true),
					)
				}
				ui.Text(fmt.Sprintf("%s #%d", pr.Repo, pr.Number)).Style(
					s.FontSize(theme.FontCaption), s.FontFeatures("tnum"), s.TextColor(inkFaint),
					s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
				)
			})

			// 3. 5 行对齐元数据（分支 / 审查者 / 评论 / 检查 / 状态）
			buildMetaGrid(r, pr, detail, meta)

			if loading && detail == nil {
				ui.Box().Style(s.Width(s.Fill), s.Padding(theme.Space16, 0)).Children(func() {
					ui.Text(prWSLocFn(locales.Messages.PrRefreshing)).Style(
						s.FontSize(theme.FontSmall), s.TextColor(inkFaint),
					)
				})
				return
			}

			// 4. Flat 折叠分区（零背景卡片，仅区与区之间 1px LineSoft 顶线，响应折叠不重建摘要视图）
			ui.Column().Key("pr-summary-sections-"+key).Style(
				s.Width(s.Fill), s.Margin(theme.Space16, 0, theme.Space12, 0),
			).Children(func() {
				descOpen := ui.NewMemo(func() bool {
					_ = ws.revSig.Get()
					return ws.summaryOpen
				})
				buildFlatDisclosure(
					r, "pr-sec-desc-"+key, prWSLocFn(locales.Messages.PrSectionDescription), "",
					true, descOpen, reducedFn, nil,
					func() {
						ws.summaryOpen = !ws.summaryOpen
						ws.bump()
					},
					func() {
						body := ""
						if detail != nil {
							body = strings.TrimSpace(detail.Body)
						}
						if body == "" {
							ui.Text(prWSLocFn(locales.Messages.PrNoDescription)).Style(
								s.FontSize(theme.FontSmall), s.TextColor(inkFaint),
							)
							return
						}
						buildPRMarkdown(r, ws, "pr-desc-md-"+key, body)
					},
				)

				var checks []pluginapi.DiffWorkspaceCheck
				if detail != nil {
					checks = detail.Checks
				}
				if len(checks) > 0 {
					checksOpen := ui.NewMemo(func() bool {
						_ = ws.revSig.Get()
						return ws.checksOpen
					})
					buildFlatDisclosure(
						r, "pr-sec-checks-"+key, prWSLocFn(locales.Messages.PrSectionChecks),
						fmt.Sprintf("%d", len(checks)), false, checksOpen, reducedFn, nil,
						func() {
							ws.checksOpen = !ws.checksOpen
							ws.bump()
						},
						func() {
							buildChecksList(r, ws, key, checks)
						},
					)
				}

				entries := buildPRTimelineEntries(prWSLocNow(), pr, detail, meta)
				if len(entries) > 0 {
					var trailing func()
					if pr.URL != "" {
						rawURL := pr.URL
						trailing = func() {
							action.IconButton(action.IconSpec{
								Key:        "pr-act-ext-" + key,
								Icon:       icons.ExternalLink,
								Label:      prWSLocFn(locales.Messages.PrAllInBrowser),
								Tooltip:    prWSLocFn(locales.Messages.PrAllInBrowser),
								Size:       22,
								IconSize:   12,
								ShrinkZero: true,
								OnClick:    func() { ws.openExternalPRURL(key, rawURL, callFn, isDisposed) },
							})
						}
					}
					actOpen := ui.NewMemo(func() bool {
						_ = ws.revSig.Get()
						return ws.activityOpen
					})
					buildFlatDisclosure(
						r, "pr-sec-activity-"+key, prWSLocFn(locales.Messages.PrSectionActivity),
						fmt.Sprintf("%d", len(entries)), false, actOpen, reducedFn, trailing,
						func() {
							ws.activityOpen = !ws.activityOpen
							ws.bump()
						},
						func() {
							buildActivityList(r, ws, key, entries, now, reducedFn)
						},
					)
				}
			})

			// 5. 底部轻量「询问 Agent」按钮
			ui.Row().Style(s.Width(s.Fill)).Children(func() {
				action.Button(action.ButtonSpec{
					Key:      "pr-ask-agent-btn",
					Label:    prWSLocFn(locales.Messages.PrAskAgent),
					Icon:     icons.MessageSquare,
					IconSize: 13,
					Tone:     action.ToneGhost,
					Size:     action.SizeSM,
					OnClick:  func() { ws.handoffPRToAgent(key, false, callFn, isDisposed) },
				})
			})
		})
	})
}

func prWSParseReviewers(meta map[string]string) []prWSReviewerMeta {
	raw := strings.TrimSpace(meta["reviewers"])
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, "[") {
		var list []prWSReviewerMeta
		if json.Unmarshal([]byte(raw), &list) == nil {
			return list
		}
	}
	var out []prWSReviewerMeta
	for _, seg := range strings.Split(raw, ",") {
		part := strings.TrimSpace(seg)
		if part == "" {
			continue
		}
		login, state, _ := strings.Cut(part, ":")
		login = strings.TrimSpace(login)
		if login == "" {
			continue
		}
		out = append(out, prWSReviewerMeta{Login: login, State: strings.TrimSpace(state)})
	}
	return out
}

func prWSParseLabels(meta map[string]string) []string {
	raw := strings.TrimSpace(meta["labels"])
	if raw == "" {
		return nil
	}
	var out []string
	for _, seg := range strings.Split(raw, ",") {
		if lb := strings.TrimSpace(seg); lb != "" {
			out = append(out, lb)
		}
	}
	return out
}

func buildMetaGrid(
	r ui.Reader[theme.Palette],
	pr pluginapi.DiffWorkspaceItem,
	detail *pluginapi.DiffWorkspaceDetailResponse,
	meta *prWSDetailMetaResp,
) {
	var checks []pluginapi.DiffWorkspaceCheck
	var reviewers []prWSReviewerMeta
	if meta != nil && len(meta.Reviewers) > 0 {
		reviewers = meta.Reviewers
	} else {
		reviewers = prWSParseReviewers(pr.Meta)
	}
	commentCount := 0
	if meta != nil && meta.CommentCount > 0 {
		commentCount = meta.CommentCount
	} else if raw := strings.TrimSpace(pr.Meta["commentCount"]); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			commentCount = n
		}
	}
	fileCount := pr.ChangedFiles
	if detail != nil {
		checks = detail.Checks
		if len(detail.Comments) > 0 && commentCount == 0 {
			commentCount = len(detail.Comments)
		}
		if detail.TotalFiles > 0 {
			fileCount = detail.TotalFiles
		} else if len(detail.Files) > 0 && fileCount == 0 {
			fileCount = len(detail.Files)
		}
	}

	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	chipBgAttr := theme.StyleOf(r, func(cur theme.Palette) s.Attr {
		return s.Of(s.Radius(cur.RSM), s.Background(cur.Card))
	})

	ui.Column().Key("pr-meta-"+pr.ID).Style(s.Width(s.Fill), s.Gap(theme.Space10)).Children(func() {
		buildMetaRow(r, icons.GitBranch, prWSLocFn(locales.Messages.PrMetaBranch), func() {
			if pr.BranchHead != "" {
				ui.Text(pr.BranchHead).Style(
					s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(ink), s.SingleLine(true),
				)
			}
			if pr.BranchBase != "" {
				ui.Text("›").Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true))
				ui.Text(pr.BranchBase).Style(
					s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(inkMuted), s.SingleLine(true),
				)
			}
			if pr.Added > 0 || pr.Removed > 0 {
				display.DiffStat(pr.Added, pr.Removed, theme.FontCaption, 5, false, false)
			}
			if fileCount > 0 {
				ui.Text(func() string { return locales.PrMetaFiles(fileCount) }).Style(
					s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true),
				)
			}
		})

		buildMetaRow(r, icons.Users, prWSLocFn(locales.Messages.PrMetaReviewers), func() {
			if len(reviewers) == 0 {
				ui.Text(prWSLocFn(locales.Messages.PrMetaNoReviewers)).Style(
					s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true),
				)
				return
			}
			for _, rv := range reviewers {
				rev := rv
				ui.Row().Style(
					s.NoShrink(true), s.Padding(theme.Space2, theme.Space6), s.Gap(theme.Space4),
					chipBgAttr, s.Align(s.Center),
				).Children(func() {
					ui.Text(rev.Login).Style(s.FontSize(theme.FontCaption), s.TextColor(ink), s.SingleLine(true))
					ui.Text(func() string {
						return prWSVerdictLabel(locales.In(locales.ActiveLocale()), rev.State)
					}).Style(
						s.FontSize(theme.FontCaption),
						s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
							return prWSVerdictColor(cur, rev.State)
						})),
						s.SingleLine(true),
					)
				})
			}
		})

		buildMetaRow(r, icons.MessageSquare, prWSLocFn(locales.Messages.PrMetaComments), func() {
			ui.Text(func() string { return locales.PrMetaCommentCount(commentCount) }).Style(
				s.FontSize(theme.FontCaption), s.TextColor(ink), s.SingleLine(true),
			)
		})

		aggCheck := prWSCheckStateFromItem(pr)
		buildMetaRow(r, icons.Circle, prWSLocFn(locales.Messages.PrSectionChecks), func() {
			ui.Text(func() string {
				lbl, _ := prWSChecksSummaryText(r.Peek(), locales.In(locales.ActiveLocale()), aggCheck, checks)
				return lbl
			}).Style(
				s.FontSize(theme.FontCaption),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
					_, col := prWSChecksSummaryText(cur, prWSLocNow(), aggCheck, checks)
					return col
				})),
				s.SingleLine(true),
			)
		})

		var labels []string
		if meta != nil && len(meta.Labels) > 0 {
			labels = meta.Labels
		} else {
			labels = prWSParseLabels(pr.Meta)
		}
		mergeableOverride := ""
		if meta != nil {
			mergeableOverride = meta.Mergeable
		}
		buildMetaRow(r, icons.GitPullRequest, prWSLocFn(locales.Messages.PrMetaStatus), func() {
			ui.Text(func() string {
				return prWSMergeStatusLabel(locales.In(locales.ActiveLocale()), pr, mergeableOverride)
			}).Style(s.FontSize(theme.FontCaption), s.TextColor(ink), s.SingleLine(true))
			for _, lb := range labels {
				ui.Box().Style(s.NoShrink(true), s.Padding(theme.Space2, theme.Space6), chipBgAttr).Children(func() {
					ui.Text(lb).Style(s.FontSize(theme.FontLabel), s.TextColor(inkMuted), s.SingleLine(true))
				})
			}
		})
	})
}

func buildMetaRow(r ui.Reader[theme.Palette], icon *ui.SVG, labelFn func() string, value func()) {
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	ui.Row().Style(s.Width(s.Fill), s.Gap(theme.Space12), s.Align(s.Start)).Children(func() {
		ui.Row().Style(
			s.Width(104), s.NoShrink(true), s.Padding(1, 0, 0, 0), s.Gap(theme.Space8), s.Align(s.Center),
		).Children(func() {
			ui.Icon(icon).Style(s.Width(13), s.Height(13), s.TextColor(inkFaint), s.NoShrink(true))
			ui.Text(labelFn).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true))
		})
		ui.Row().Style(
			s.Grow(1), s.MinWidth(0), s.Wrap(true), s.Gap(theme.Space6), s.Align(s.Center),
		).Children(value)
	})
}

func buildFlatDisclosure(
	r ui.Reader[theme.Palette],
	key string,
	titleFn func() string,
	count string,
	isFirst bool,
	openMemo *ui.Memo[bool],
	reducedFn func() bool,
	trailing func(),
	onToggle func(),
	body func(),
) {
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	secAttrs := []s.Attr{s.Width(s.Fill)}
	if !isFirst {
		secAttrs = append(
			secAttrs,
			s.BorderWidth(1, 0, 0, 0),
			s.BorderColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft })),
		)
	}
	ui.Column().Key(key).Style(secAttrs...).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:        key + "-toggle",
				Label:      titleFn,
				Tone:       primitive.ToneBare,
				Padding:    s.Padding(theme.Space10, theme.Space6, theme.Space10, 0),
				Expanded:   openMemo.Get,
				ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0)},
				OnClick:    onToggle,
				Children: func(_ primitive.InteractiveState) {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
						ui.DynamicOn(openMemo.Get, func(open bool) {
							chev := icons.Chevron
							if open {
								chev = icons.ChevronDown
							}
							ui.Icon(chev).Style(
								s.Width(13), s.Height(13), s.NoShrink(true),
								theme.StyleOf(r, func(cur theme.Palette) s.Attr {
									return s.Of(s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.InkMuted)))
								}),
							)
						})
						ui.Text(titleFn).Style(
							s.FontSize(theme.FontControl), s.FontWeight(theme.WeightMedium),
							s.SingleLine(true), s.NoShrink(true),
							theme.StyleOf(r, func(cur theme.Palette) s.Attr {
								return s.Of(s.TextColor(cur.InkMuted), s.GroupHover(s.TextColor(cur.Ink)))
							}),
						)
						if count != "" {
							ui.Text(count).Style(
								s.FontSize(theme.FontLabel), s.FontFeatures("tnum"),
								s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true),
							)
						}
						ui.Spacer()
					})
				},
			})
			if trailing != nil {
				trailing()
			}
		})
		display.CollapseDynamic(key+"-body", openMemo, reducedFn, func() {
			ui.Box().Style(s.Width(s.Fill), s.Padding(0, 0, theme.Space12, 0)).Children(body)
		})
	})
}

func buildChecksList(
	r ui.Reader[theme.Palette],
	ws *prWorkspaceState,
	prKey string,
	raw []pluginapi.DiffWorkspaceCheck,
) {
	checks := append([]pluginapi.DiffWorkspaceCheck(nil), raw...)
	rank := func(st prWSCheckState) int {
		switch st {
		case prCheckFailure:
			return 0
		case prCheckPending:
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(checks, func(i, j int) bool {
		ri := rank(prWSCheckStateFromCheck(checks[i]))
		rj := rank(prWSCheckStateFromCheck(checks[j]))
		if ri != rj {
			return ri < rj
		}
		return checks[i].Name < checks[j].Name
	})
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })

	ui.Column().Style(s.Width(s.Fill)).Children(func() {
		for i, ch := range checks {
			item := ch
			chkState := prWSCheckStateFromCheck(item)
			row := ui.Row().Key(fmt.Sprintf("pr-chk-%s-%d", prKey, i)).Group().Style(
				s.Width(s.Fill), s.Height(32), s.Padding(0, theme.Space4), s.Gap(theme.Space10), s.Align(s.Center),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(
						s.Radius(cur.RSM), s.Background(s.Transparent),
						s.Hover(s.Background(cur.CardHover)), theme.HoverAttr(cur.Animating),
					)
				}),
			)
			ic, _, _ := prWSCheckItemLook(r.Peek(), prWSLocNow(), chkState)
			colFn := theme.ColorOf(r, func(cur theme.Palette) s.Color {
				_, col, _ := prWSCheckItemLook(cur, prWSLocNow(), chkState)
				return col
			})
			row.Children(func() {
				ui.Icon(ic).Style(s.Width(13), s.Height(13), s.TextColor(colFn), s.NoShrink(true))
				ui.Text(item.Name).Style(
					s.FontSize(theme.FontSmall), s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				)
				if item.URL != "" {
					url := item.URL
					ui.Box().Style(s.Opacity(0), s.GroupHover(s.Opacity(1)), s.NoShrink(true)).Children(func() {
						action.IconButton(action.IconSpec{
							Key:        fmt.Sprintf("pr-chk-url-%s-%d", prKey, i),
							Icon:       icons.ExternalLink,
							Label:      prWSLocFn(locales.Messages.PrOpenExternal),
							Tooltip:    prWSLocFn(locales.Messages.PrOpenExternal),
							Size:       22,
							IconSize:   12,
							ShrinkZero: true,
							OnClick:    func() { ws.openURL(url) },
						})
					})
				}
				ui.Text(func() string {
					_, _, txt := prWSCheckItemLook(r.Peek(), locales.In(locales.ActiveLocale()), chkState)
					return txt
				}).Style(
					s.FontSize(theme.FontCaption), s.TextColor(colFn), s.SingleLine(true), s.NoShrink(true),
				)
			})
		}
	})
}

func buildPRMarkdown(r ui.Reader[theme.Palette], ws *prWorkspaceState, key, body string) {
	type mdThemeKey struct {
		epoch uint64
		dark  bool
	}
	ui.DynamicOn(func() mdThemeKey {
		cur := r.Get()
		return mdThemeKey{epoch: cur.Epoch, dark: cur.DarkMix >= 0.5}
	}, func(mdThemeKey) {
		cur := r.Peek()
		th := &markdown.Theme{
			FontSize:            theme.FontSmall,
			LineHeight:          1.55,
			Text:                cur.Ink,
			Muted:               cur.InkMuted,
			Link:                cur.Accent,
			Strong:              cur.Ink,
			Code:                cur.Ink,
			CodeBackground:      cur.Card,
			CodeBlockBackground: cur.CodeBg,
			CodeBlockBorder:     cur.LineSoft,
			Rule:                cur.LineSoft,
			QuoteBar:            cur.Line,
			QuoteText:           cur.InkMuted,
			TableBorder:         cur.LineSoft,
			TableHeader:         cur.Card,
		}
		opts := &markdown.Options{
			Theme:  func() *markdown.Theme { return th },
			OnLink: func(raw string) { ws.openURL(raw) },
		}
		ui.Box().Key(key).Style(s.Width(s.Fill)).Children(func() {
			markdown.View(body, opts).Key(key + "-v")
		})
	})
}
