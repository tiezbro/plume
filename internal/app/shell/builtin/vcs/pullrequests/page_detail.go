// page_detail.go 渲染拉取请求右侧详情壳层（44px 极简顶栏、摘要/代码切换、底部评审条接入）以及活动时间线组件。
package pullrequests

import (
	"fmt"
	"sort"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/plugin/builtin/vcs/pullrequests/forge"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type prDetailSnap struct {
	summary forge.PRSummary
	detail  *forge.PRDetail
	loading bool
	errText string
	gen     int
}

func (p *Plugin) buildEmptyDetailPane(r ui.Reader[theme.Palette]) {
	ui.Column().Key("pr-detail-empty").Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(44), s.NoShrink(true))
		ui.Box().Style(s.Grow(1), s.Width(s.Fill), s.Padding(theme.Space24), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Text(prLocFn(locales.Messages.PrSelectHintTitle)).Style(
				s.FontSize(theme.FontSmall),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				s.TextAlign(s.Center),
			)
		})
	})
}

func (p *Plugin) sampleDetailSnap(prKey string) *prDetailSnap {
	p.inBuild = true
	defer func() { p.inBuild = false }()

	var pr forge.PRSummary
	if svc := p.Service(); svc != nil {
		for _, item := range svc.Snapshot().Items {
			if item.Key() == prKey {
				pr = item
				break
			}
		}
	}
	ent := p.details[prKey]
	if ent == nil && pr.Number > 0 {
		p.loadPRDetailAsync(pr, false)
		ent = p.details[prKey]
	}
	var loading bool
	var errText string
	var detail *forge.PRDetail
	var gen int
	if ent != nil {
		loading, errText, detail, gen = ent.loading, ent.errText, ent.detail, ent.gen
	}
	curSummary := pr
	if detail != nil && detail.Summary.Number > 0 {
		curSummary = detail.Summary
		if curSummary.AccountID == "" {
			curSummary.AccountID = pr.AccountID
		}
		if curSummary.AccountLabel == "" {
			curSummary.AccountLabel = pr.AccountLabel
		}
		if curSummary.BaseURL == "" {
			curSummary.BaseURL = pr.BaseURL
		}
		if curSummary.CreatedAt.IsZero() {
			curSummary.CreatedAt = pr.CreatedAt
		}
		if curSummary.UpdatedAt.IsZero() {
			curSummary.UpdatedAt = pr.UpdatedAt
		}
	}
	// 首次拿到该 PR 详情且存在失败检查时自动展开「检查」区，单条评论默认展开。
	if detail != nil && p.detailOpenedKey != prKey {
		p.detailOpenedKey = prKey
		if hasFailedChecks(detail.Checks) {
			p.checksOpen = true
		}
		if len(detail.Comments) == 1 {
			p.activityItemExp[commentEntryKey(detail.Comments[0], 0)] = true
		}
	}
	return &prDetailSnap{summary: curSummary, detail: detail, loading: loading, errText: errText, gen: gen}
}

func (p *Plugin) buildDetailPane(r ui.Reader[theme.Palette], key string, paneWidth float32, reducedFn func() bool) {
	detailMemo := ui.NewMemo(func() *prDetailSnap {
		_ = p.pageRevFn()
		return p.sampleDetailSnap(key)
	})
	activeTabFn := func() string {
		_ = p.pageRev.Get()
		if p.detailTab == "" {
			return "summary"
		}
		return p.detailTab
	}
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	reloadDetail := func() {
		p.loadPRDetailAsync(detailMemo.Peek().summary, true)
		p.bumpPage()
	}

	ui.Column().Key("pr-detail-pane-"+key).Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	).Children(func() {
		// 1. 详情顶栏（44px 常驻挂载）：摘要/代码 Tab + 刷新/浏览器打开/Agent 审查图标钮。
		ui.Row().Key("pr-detail-hdr-"+key).Style(
			s.NoShrink(true), s.Width(s.Fill), s.Height(44),
			s.Padding(0, theme.Space12), s.Gap(theme.Space4), s.Align(s.Center),
		).Children(func() {
			buildSubtlePillButton(r, "pr-tab-summary", prLocFn(locales.Messages.PrSectionSummary), func() bool { return activeTabFn() == "summary" }, func() {
				p.detailTab = "summary"
				p.bumpPage()
			})
			buildSubtlePillButton(r, "pr-tab-code", prLocFn(locales.Messages.PrTabCode), func() bool { return activeTabFn() == "code" }, func() {
				p.detailTab = "code"
				p.bumpPage()
			})
			ui.Spacer()
			action.IconButton(action.IconSpec{
				Key:        "pr-detail-reload-btn",
				Icon:       icons.RefreshCw,
				Label:      prLocFn(locales.Messages.PrReload),
				Tooltip:    prLocFn(locales.Messages.PrReload),
				Size:       26,
				IconSize:   13,
				Disabled:   func() bool { return detailMemo.Get().loading },
				ShrinkZero: true,
				OnClick:    reloadDetail,
			})
			ui.Show(func() bool { return detailMemo.Get().summary.WebURL != "" }, func() {
				action.IconButton(action.IconSpec{
					Key:        "pr-open-web-btn",
					Icon:       icons.ExternalLink,
					Label:      prLocFn(locales.Messages.PrOpenExternal),
					Tooltip:    prLocFn(locales.Messages.PrOpenExternal),
					Size:       26,
					IconSize:   13,
					ShrinkZero: true,
					OnClick:    func() { p.openURL(detailMemo.Peek().summary.WebURL) },
				})
			})
			action.IconButton(action.IconSpec{
				Key:        "pr-review-agent-btn",
				Icon:       icons.Bot,
				Label:      prLocFn(locales.Messages.PrReviewWithAgent),
				Tooltip:    prLocFn(locales.Messages.PrReviewWithAgent),
				Size:       26,
				IconSize:   13,
				ShrinkZero: true,
				OnClick: func() {
					st := detailMemo.Peek()
					p.handoffPRToAgent(prLocNow(), st.summary, st.detail, true)
				},
			})
		})

		ui.DynamicOn(func() string { return detailMemo.Get().errText }, func(errText string) {
			if errText == "" {
				return
			}
			ui.Row().Key("pr-detail-err-"+key).Style(
				s.NoShrink(true), s.Width(s.Fill),
				s.Margin(theme.Space4, theme.Space16, theme.Space8, theme.Space16),
				s.Padding(theme.Space8, theme.Space12), s.Gap(theme.Space8), s.Align(s.Center), s.BorderWidth(1),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.Line)) }),
			).Children(func() {
				ui.Text(errText).Style(s.FontSize(theme.FontCaption), s.TextColor(danger), s.Grow(1), s.MinWidth(0), s.LineHeight(1.4))
				action.Button(action.ButtonSpec{
					Key:     "pr-detail-retry-" + key,
					Label:   prLocFn(locales.Messages.CommonRetry),
					Tone:    action.ToneOutline,
					Size:    action.SizeXS,
					OnClick: reloadDetail,
				})
			})
		})

		type bodyKey struct {
			tab                string
			hasDetail, loading bool
			gen                int
		}
		ui.DynamicOn(func() bodyKey {
			st := detailMemo.Get()
			return bodyKey{activeTabFn(), st.detail != nil, st.loading, st.gen}
		}, func(bk bodyKey) {
			st := detailMemo.Peek()
			if bk.tab == "code" {
				if st.detail != nil {
					p.buildPRDiffSection(prLocNow(), key, st.detail.Diff, paneWidth, reducedFn)
					return
				}
				ui.Box().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(func() string {
						if bk.loading {
							return locales.PrRefreshing()
						}
						return locales.PrNoDiff()
					}).Style(s.FontSize(theme.FontSmall), s.TextColor(inkFaint))
				})
				return
			}
			p.buildSummaryView(r, key, st.summary, st.detail, bk.loading, reducedFn)
		})

		// 底部审查条常驻挂载，不随摘要/代码 Tab 或折叠开关重建失焦。
		p.buildReviewComposerBar(prLocNow(), detailMemo.Peek().summary)
	})
}

type activityEntry struct {
	key, kind, author, avatarURL, reviewState, sha, body string
	at                                                   time.Time
}

func commentEntryKey(cm forge.PRComment, idx int) string {
	if cm.ID != "" {
		return "c-" + cm.ID
	}
	return fmt.Sprintf("c-%d", idx)
}

func buildActivityEntries(m locales.Messages, pr forge.PRSummary, detail *forge.PRDetail) []activityEntry {
	var out []activityEntry
	if pr.Author != "" && !pr.CreatedAt.IsZero() {
		out = append(out, activityEntry{key: "opened", kind: "opened", author: pr.Author, at: pr.CreatedAt, body: m.PrActivityOpened(pr.Author)})
	}
	if detail != nil {
		for i, cm := range detail.Commits {
			out = append(out, activityEntry{
				key: fmt.Sprintf("k-%d", i), kind: "commit", author: cm.Author, sha: cm.SHA, body: cm.Headline, at: cm.CreatedAt,
			})
		}
		for i, cm := range detail.Comments {
			if cm.Kind == "system" {
				continue
			}
			out = append(out, activityEntry{
				key: commentEntryKey(cm, i), kind: "comment", author: cm.Author, avatarURL: cm.AuthorAvatar,
				reviewState: cm.ReviewState, body: cm.Body, at: cm.CreatedAt,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].at.IsZero() || out[j].at.IsZero() {
			return false
		}
		return out[i].at.Before(out[j].at)
	})
	return out
}

func (p *Plugin) buildActivityList(r ui.Reader[theme.Palette], prKey, baseURL string, entries []activityEntry, now time.Time, reducedFn func() bool) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	okCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })

	ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
		for _, ent := range entries {
			e := ent
			if e.kind == "opened" || e.kind == "commit" {
				ic, icCol := icons.GitCommit, inkFaint
				if e.kind == "opened" {
					ic, icCol = icons.GitPullRequest, okCol
				}
				ui.Row().Key("pr-ev-"+prKey+"-"+e.key).Style(
					s.Width(s.Fill), s.Padding(theme.Space4, theme.Space12), s.Gap(theme.Space10), s.Align(s.Center),
				).Children(func() {
					ui.Icon(ic).Style(s.Width(13), s.Height(13), s.TextColor(icCol), s.NoShrink(true))
					ui.Text(e.body).Style(s.FontSize(theme.FontSmall), s.TextColor(inkMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
					if e.kind == "commit" && e.author != "" {
						ui.Text(e.author).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true))
					}
					if e.sha != "" {
						ui.Text(e.sha).Style(s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true))
					}
					if !e.at.IsZero() {
						ui.Text(func() string { return kit.SessionAgeFor(locales.In(locales.ActiveLocale()), e.at, now) }).Style(
							s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true),
						)
					}
				})
				continue
			}

			hasBody := strings.TrimSpace(e.body) != ""
			openMemo := p.pageBoolMemo(func() bool { return p.activityItemExp[e.key] && hasBody })
			ui.Column().Key("pr-cmt-"+prKey+"-"+e.key).Style(
				s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.LineSoft)) }),
			).Children(func() {
				action.RowSurface(primitive.ClickableBoxSpec{
					Key:      "pr-cmt-hd-" + prKey + "-" + e.key,
					Label:    func() string { return e.author },
					Tone:     primitive.ToneBare,
					Radius:   primitive.RadiusBtn,
					Padding:  s.Padding(theme.Space8, theme.Space12),
					Expanded: openMemo.Get,
					OnClick: func() {
						if hasBody {
							p.activityItemExp[e.key] = !p.activityItemExp[e.key]
							p.bumpPage()
						}
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
							ui.DynamicOn(openMemo.Get, func(isOpen bool) {
								chev := icons.Chevron
								if isOpen {
									chev = icons.ChevronDown
								}
								ui.Icon(chev).Style(
									s.Width(12), s.Height(12), s.NoShrink(true),
									theme.StyleOf(r, func(cur theme.Palette) s.Attr {
										return s.Of(s.TextColor(cur.InkFaint), s.GroupHover(s.TextColor(cur.InkMuted)))
									}),
								)
							})
							p.buildAvatar(r, e.author, e.avatarURL, baseURL, 18)
							ui.Text(e.author).Style(s.FontSize(theme.FontSmall), s.TextColor(ink), s.SingleLine(true), s.NoShrink(true))
							if e.reviewState != "" {
								ui.Text(func() string { return prVerdictLabel(locales.In(locales.ActiveLocale()), e.reviewState) }).Style(
									s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true),
								)
							}
							ui.Show(func() bool { return !openMemo.Get() }, func() {
								ui.Text(func() string {
									if preview := firstBodyLine(e.body); preview != "" {
										return preview
									}
									return locales.PrActivityNoText()
								}).Style(s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
							})
							ui.Show(openMemo.Get, func() { ui.Spacer() })
							if !e.at.IsZero() {
								ui.Text(func() string { return kit.SessionAgeFor(locales.In(locales.ActiveLocale()), e.at, now) }).Style(
									s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true),
								)
							}
						})
					},
				})
				display.CollapseDynamic("pr-cmt-body-"+prKey+"-"+e.key, openMemo, reducedFn, func() {
					ui.Box().Style(s.Width(s.Fill), s.Padding(0, theme.Space12, theme.Space12, theme.Space12)).Children(func() {
						p.buildPRMarkdown(r, "pr-cmt-md-"+prKey+"-"+e.key, e.body)
					})
				})
			})
		}
	})
}

func hasFailedChecks(checks []forge.CheckItem) bool {
	for _, ch := range checks {
		if ch.Conclusion == forge.CheckFailure {
			return true
		}
	}
	return false
}

func firstBodyLine(body string) string {
	for _, line := range strings.Split(body, "\n") {
		cleaned := strings.TrimSpace(strings.TrimLeft(line, "#>-* \t"))
		if cleaned != "" {
			return cleaned
		}
	}
	return strings.TrimSpace(body)
}

func prVerdictLabel(m locales.Messages, st string) string {
	switch strings.ToUpper(st) {
	case "APPROVED":
		return m.PrVerdictApproved()
	case "CHANGES_REQUESTED":
		return m.PrActionRequestChanges()
	case "REQUESTED":
		return m.PrVerdictRequested()
	case "DISMISSED":
		return m.PrVerdictDismissed()
	default:
		return m.PrVerdictCommented()
	}
}
