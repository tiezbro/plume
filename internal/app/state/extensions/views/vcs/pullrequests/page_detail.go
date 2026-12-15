// page_detail.go 渲染拉取请求右侧详情壳层（44px 极简顶栏、摘要/代码切换、错误重试条、底部评审条接入）与活动时间线组件。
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
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type prDetailSnap struct {
	summary pluginapi.DiffWorkspaceItem
	detail  *pluginapi.DiffWorkspaceDetailResponse
	meta    *prWSDetailMetaResp
	loading bool
	errText string
	gen     uint64
	metaGen uint64
}

func buildEmptyDetailPane(r ui.Reader[theme.Palette]) {
	ui.Column().Key("pr-detail-empty").Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	).Children(func() {
		ui.Box().Style(s.Width(s.Fill), s.Height(44), s.NoShrink(true))
		ui.Box().Style(
			s.Grow(1), s.Width(s.Fill), s.Padding(theme.Space24), s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Text(prWSLocFn(locales.Messages.PrSelectHintTitle)).Style(
				s.FontSize(theme.FontSmall),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				s.TextAlign(s.Center),
			)
		})
	})
}

func (ws *prWorkspaceState) sampleDetailSnap(itemID string) *prDetailSnap {
	pr, _ := ws.itemByID(itemID)
	ent := ws.details[itemID]
	var (
		loading bool
		errText string
		detail  *pluginapi.DiffWorkspaceDetailResponse
		meta    *prWSDetailMetaResp
		gen     uint64
		metaGen uint64
	)
	if ent != nil {
		loading = ent.loading
		errText = ent.errText
		detail = ent.detail
		meta = ent.meta
		gen = ent.gen
		metaGen = ent.metaGen
	}
	curSummary := pr
	if detail != nil && (detail.Item.Number > 0 || detail.Item.Title != "") {
		curSummary = mergeSummaryMeta(pr, detail.Item)
	}
	if curSummary.ID == "" {
		curSummary.ID = itemID
	}
	return &prDetailSnap{
		summary: curSummary,
		detail:  detail,
		meta:    meta,
		loading: loading,
		errText: errText,
		gen:     gen,
		metaGen: metaGen,
	}
}

func (ws *prWorkspaceState) loadDetailMeta(
	itemID string,
	item pluginapi.DiffWorkspaceItem,
	gen uint64,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	disposed func() bool,
) {
	if callFn == nil {
		return
	}
	req, ok := prWSBuildDetailMetaReq(itemID, item)
	if !ok {
		return
	}
	callFn(prRPCDetailMeta, prWSMarshalArgs(req), func(raw json.RawMessage, err error) {
		if (disposed != nil && disposed()) || err != nil {
			return
		}
		cur := ws.details[itemID]
		if cur == nil || cur.gen != gen {
			return
		}
		resp, decErr := prWSDecodeJSON[prWSDetailMetaResp](raw)
		if decErr != nil {
			return
		}
		cur.meta = &resp
		cur.metaGen++
		ws.bump()
	})
}

func mergeSummaryMeta(base, det pluginapi.DiffWorkspaceItem) pluginapi.DiffWorkspaceItem {
	out := det
	if out.ID == "" {
		out.ID = base.ID
	}
	if out.Repo == "" {
		out.Repo = base.Repo
	}
	if out.Number == 0 {
		out.Number = base.Number
	}
	if out.UpdatedAtUnix == 0 {
		out.UpdatedAtUnix = base.UpdatedAtUnix
	}
	if out.URL == "" {
		out.URL = base.URL
	}
	if len(base.Meta) > 0 {
		merged := make(map[string]string, len(base.Meta)+len(det.Meta))
		for k, v := range base.Meta {
			merged[k] = v
		}
		for k, v := range det.Meta {
			if v != "" {
				merged[k] = v
			}
		}
		out.Meta = merged
	}
	return out
}

func buildDetailPane(
	r ui.Reader[theme.Palette],
	c *ui.Context,
	ws *prWorkspaceState,
	v pluginsurface.View,
	deps Deps,
	itemID string,
	widthFn func() float32,
	reducedFn func() bool,
	isDisposed func() bool,
) {
	detailScroll := ui.NewScrollState()
	codeScroll := ui.NewScrollState()

	detailMemo := ui.NewMemo(func() *prDetailSnap {
		_ = ws.revSig.Get()
		return ws.sampleDetailSnap(itemID)
	})
	activeTabFn := func() string {
		_ = ws.revSig.Get()
		if ws.detailTab == "" {
			return "summary"
		}
		return ws.detailTab
	}
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	danger := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })
	reloadDetail := func() {
		ws.loadDetail(itemID, true, v.Call, isDisposed)
	}

	ui.Column().Key("pr-detail-pane-"+itemID).Style(
		s.Grow(1), s.MinWidth(0), s.Height(s.Fill),
		s.Background(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Shell })),
	).Children(func() {
		// 1. 详情顶栏（44px 常驻挂载）：摘要/代码 Tab + 刷新/浏览器打开/Agent 审查图标钮。
		ui.Row().Key("pr-detail-hdr-"+itemID).Style(
			s.NoShrink(true), s.Width(s.Fill), s.Height(44),
			s.Padding(0, theme.Space12), s.Gap(theme.Space4), s.Align(s.Center),
		).Children(func() {
			buildSubtlePillButton(
				r, "pr-tab-summary", prWSLocFn(locales.Messages.PrSectionSummary),
				func() bool { return activeTabFn() == "summary" },
				func() {
					ws.detailTab = "summary"
					ws.bump()
				},
			)
			buildSubtlePillButton(
				r, "pr-tab-code", prWSLocFn(locales.Messages.PrTabCode),
				func() bool { return activeTabFn() == "code" },
				func() {
					ws.detailTab = "code"
					ws.bump()
				},
			)
			ui.Spacer()
			action.IconButton(action.IconSpec{
				Key:        "pr-detail-reload-btn",
				Icon:       icons.RefreshCw,
				Label:      prWSLocFn(locales.Messages.PrReload),
				Tooltip:    prWSLocFn(locales.Messages.PrReload),
				Size:       26,
				IconSize:   13,
				Disabled:   func() bool { return detailMemo.Get().loading },
				ShrinkZero: true,
				OnClick:    reloadDetail,
			})
			ui.Show(func() bool { return detailMemo.Get().summary.URL != "" }, func() {
				action.IconButton(action.IconSpec{
					Key:        "pr-open-web-btn",
					Icon:       icons.ExternalLink,
					Label:      prWSLocFn(locales.Messages.PrOpenExternal),
					Tooltip:    prWSLocFn(locales.Messages.PrOpenExternal),
					Size:       26,
					IconSize:   13,
					ShrinkZero: true,
					OnClick: func() {
						ws.openExternalPRURL(itemID, detailMemo.Peek().summary.URL, v.Call, isDisposed)
					},
				})
			})
			action.IconButton(action.IconSpec{
				Key:        "pr-review-agent-btn",
				Icon:       icons.Bot,
				Label:      prWSLocFn(locales.Messages.PrReviewWithAgent),
				Tooltip:    prWSLocFn(locales.Messages.PrReviewWithAgent),
				Size:       26,
				IconSize:   13,
				ShrinkZero: true,
				OnClick: func() {
					ws.handoffPRToAgent(itemID, true, v.Call, isDisposed)
				},
			})
		})

		ui.DynamicOn(func() string { return detailMemo.Get().errText }, func(errText string) {
			if errText == "" {
				return
			}
			ui.Row().Key("pr-detail-err-"+itemID).Style(
				s.NoShrink(true), s.Width(s.Fill),
				s.Margin(theme.Space4, theme.Space16, theme.Space8, theme.Space16),
				s.Padding(theme.Space8, theme.Space12), s.Gap(theme.Space8), s.Align(s.Center), s.BorderWidth(1),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.Line))
				}),
			).Children(func() {
				ui.Text(errText).Style(
					s.FontSize(theme.FontCaption), s.TextColor(danger), s.Grow(1), s.MinWidth(0), s.LineHeight(1.4),
				)
				action.Button(action.ButtonSpec{
					Key:     "pr-detail-retry-" + itemID,
					Label:   prWSLocFn(locales.Messages.CommonRetry),
					Tone:    action.ToneOutline,
					Size:    action.SizeXS,
					OnClick: reloadDetail,
				})
			})
		})

		type bodyKey struct {
			tab       string
			hasDetail bool
			loading   bool
			gen       uint64
			metaGen   uint64
		}
		ui.DynamicOn(func() bodyKey {
			st := detailMemo.Get()
			return bodyKey{
				tab:       activeTabFn(),
				hasDetail: st.detail != nil,
				loading:   st.loading,
				gen:       st.gen,
				metaGen:   st.metaGen,
			}
		}, func(bk bodyKey) {
			st := detailMemo.Peek()
			if bk.tab == "code" {
				if st.detail != nil {
					buildPRDiffSection(r, c, ws, v, deps, itemID, st.detail, codeScroll, widthFn, isDisposed)
					return
				}
				if bk.loading {
					ui.Box().Style(s.Grow(1), s.Width(s.Fill), s.Padding(theme.Space8, theme.Space20)).Children(func() {
						buildPRDetailBodySkeleton(r, "pr-diff-sk-"+itemID, theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.LineSoft }))
					})
					return
				}
				ui.Box().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(locales.PrNoDiff).Style(s.FontSize(theme.FontSmall), s.TextColor(inkFaint))
				})
				return
			}
			buildSummaryView(
				r, c, ws, v.Call, itemID, st.summary, st.detail, st.meta,
				bk.loading, detailScroll, reducedFn, isDisposed,
			)
		})

		// 底部审查条常驻挂载，不随摘要/代码 Tab 或折叠开关重建失焦。
		buildReviewComposerBar(r, c, ws, itemID, detailMemo)
	})
}

type prWSTimelineEntry struct {
	key         string
	kind        string
	author      string
	reviewState string
	sha         string
	body        string
	at          time.Time
}

func prWSCommentEntryKey(cm pluginapi.DiffWorkspaceComment, idx int) string {
	if cm.ID != "" {
		return "c-" + cm.ID
	}
	return fmt.Sprintf("c-%d", idx)
}

func prWSItemCreatedAt(item pluginapi.DiffWorkspaceItem, meta *prWSDetailMetaResp) time.Time {
	if meta != nil && meta.CreatedAtUnix > 0 {
		return time.Unix(meta.CreatedAtUnix, 0)
	}
	if raw := strings.TrimSpace(item.Meta["createdAtUnix"]); raw != "" {
		if sec, err := strconv.ParseInt(raw, 10, 64); err == nil && sec > 0 {
			return time.Unix(sec, 0)
		}
	}
	return time.Time{}
}

type prWSCommitMeta struct {
	SHA       string `json:"sha"`
	Headline  string `json:"headline"`
	Author    string `json:"author"`
	CreatedAt int64  `json:"createdAtUnix"`
}

func buildPRTimelineEntries(
	m locales.Messages,
	pr pluginapi.DiffWorkspaceItem,
	detail *pluginapi.DiffWorkspaceDetailResponse,
	meta *prWSDetailMetaResp,
) []prWSTimelineEntry {
	var out []prWSTimelineEntry
	createdAt := prWSItemCreatedAt(pr, meta)
	if pr.Author != "" && !createdAt.IsZero() {
		out = append(out, prWSTimelineEntry{
			key:    "opened",
			kind:   "opened",
			author: pr.Author,
			at:     createdAt,
			body:   m.PrActivityOpened(pr.Author),
		})
	}
	if meta != nil && len(meta.Commits) > 0 {
		for i, cm := range meta.Commits {
			var at time.Time
			if cm.CreatedAtUnix > 0 {
				at = time.Unix(cm.CreatedAtUnix, 0)
			}
			out = append(out, prWSTimelineEntry{
				key:    fmt.Sprintf("k-%d", i),
				kind:   "commit",
				author: cm.Author,
				sha:    prWSShortSHA(cm.SHA),
				body:   prWSCommitHeadline(cm.Message),
				at:     at,
			})
		}
	} else if rawCommits := strings.TrimSpace(pr.Meta["commits"]); rawCommits != "" {
		var commits []prWSCommitMeta
		if json.Unmarshal([]byte(rawCommits), &commits) == nil {
			for i, cm := range commits {
				var at time.Time
				if cm.CreatedAt > 0 {
					at = time.Unix(cm.CreatedAt, 0)
				}
				out = append(out, prWSTimelineEntry{
					key:    fmt.Sprintf("k-%d", i),
					kind:   "commit",
					author: cm.Author,
					sha:    prWSShortSHA(cm.SHA),
					body:   prWSCommitHeadline(cm.Headline),
					at:     at,
				})
			}
		}
	}
	if detail != nil {
		for i, cm := range detail.Comments {
			var at time.Time
			if cm.CreatedAtUnix > 0 {
				at = time.Unix(cm.CreatedAtUnix, 0)
			}
			reviewState := ""
			if meta != nil && cm.ID != "" {
				reviewState = strings.TrimSpace(meta.CommentReviewStates[cm.ID])
			}
			out = append(out, prWSTimelineEntry{
				key:         prWSCommentEntryKey(cm, i),
				kind:        "comment",
				author:      cm.Author,
				reviewState: reviewState,
				body:        cm.Body,
				at:          at,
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

func buildActivityList(
	r ui.Reader[theme.Palette],
	ws *prWorkspaceState,
	prKey string,
	entries []prWSTimelineEntry,
	now time.Time,
	reducedFn func() bool,
) {
	ink := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkFaint })
	okCol := theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Ok })

	ui.Column().Style(s.Width(s.Fill), s.Gap(theme.Space6)).Children(func() {
		for _, ent := range entries {
			e := ent
			if e.kind == "opened" || e.kind == "commit" {
				ic := icons.GitCommit
				icCol := inkFaint
				if e.kind == "opened" {
					ic = icons.GitPullRequest
					icCol = okCol
				}
				ui.Row().Key("pr-ev-"+prKey+"-"+e.key).Style(
					s.Width(s.Fill), s.Padding(theme.Space4, theme.Space12), s.Gap(theme.Space10), s.Align(s.Center),
				).Children(func() {
					ui.Icon(ic).Style(s.Width(13), s.Height(13), s.TextColor(icCol), s.NoShrink(true))
					ui.Text(e.body).Style(
						s.FontSize(theme.FontSmall), s.TextColor(inkMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
					)
					if e.kind == "commit" && e.author != "" {
						ui.Text(e.author).Style(
							s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true),
						)
					}
					if e.sha != "" {
						ui.Text(e.sha).Style(
							s.Font("monospace"), s.FontSize(theme.FontCaption), s.TextColor(inkFaint),
							s.SingleLine(true), s.NoShrink(true),
						)
					}
					if !e.at.IsZero() {
						ui.Text(func() string {
							return prWSSessionAge(locales.In(locales.ActiveLocale()), e.at, now)
						}).Style(
							s.FontSize(theme.FontCaption), s.TextColor(inkFaint), s.SingleLine(true), s.NoShrink(true),
						)
					}
				})
				continue
			}

			hasBody := strings.TrimSpace(e.body) != ""
			openMemo := ui.NewMemo(func() bool {
				_ = ws.revSig.Get()
				return ws.activityItemExp[e.key] && hasBody
			})
			ui.Column().Key("pr-cmt-"+prKey+"-"+e.key).Style(
				s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
				theme.StyleOf(r, func(cur theme.Palette) s.Attr {
					return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.LineSoft))
				}),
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
							ws.activityItemExp[e.key] = !ws.activityItemExp[e.key]
							ws.bump()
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
							prWSInitialAvatar(r, e.author, 18)
							ui.Text(e.author).Style(
								s.FontSize(theme.FontSmall), s.TextColor(ink), s.SingleLine(true), s.NoShrink(true),
							)
							if e.reviewState != "" {
								ui.Text(func() string {
									return prWSVerdictLabel(locales.In(locales.ActiveLocale()), e.reviewState)
								}).Style(
									s.FontSize(theme.FontCaption), s.TextColor(inkFaint),
									s.SingleLine(true), s.NoShrink(true),
								)
							}
							ui.Show(func() bool { return !openMemo.Get() }, func() {
								ui.Text(func() string {
									if preview := prWSFirstBodyLine(e.body); preview != "" {
										return preview
									}
									return locales.PrActivityNoText()
								}).Style(
									s.FontSize(theme.FontCaption), s.TextColor(inkFaint),
									s.SingleLine(true), s.Grow(1), s.MinWidth(0),
								)
							})
							ui.Show(openMemo.Get, func() { ui.Spacer() })
							if !e.at.IsZero() {
								ui.Text(func() string {
									return prWSSessionAge(locales.In(locales.ActiveLocale()), e.at, now)
								}).Style(
									s.FontSize(theme.FontCaption), s.TextColor(inkFaint),
									s.SingleLine(true), s.NoShrink(true),
								)
							}
						})
					},
				})
				display.CollapseDynamic("pr-cmt-body-"+prKey+"-"+e.key, openMemo, reducedFn, func() {
					ui.Box().Style(
						s.Width(s.Fill), s.Padding(0, theme.Space12, theme.Space12, theme.Space12),
					).Children(func() {
						buildPRMarkdown(r, ws, "pr-cmt-md-"+prKey+"-"+e.key, e.body)
					})
				})
			})
		}
	})
}

func prWSFirstBodyLine(body string) string {
	for _, line := range strings.Split(body, "\n") {
		cleaned := strings.TrimSpace(strings.TrimLeft(line, "#>-* \t"))
		if cleaned != "" {
			return cleaned
		}
	}
	return strings.TrimSpace(body)
}

// attachNestedDiffScrollGuard 在 Pass 1 截获固定高度 DiffView 触界连滚与惯性帧，防止滚动立即穿透外层容器。
func attachNestedDiffScrollGuard(c *ui.Context, box ui.Element, scrollY func() float64) {
	if scrollY == nil {
		return
	}
	const idleGap = 220 * time.Millisecond
	var (
		lastPos     float64
		posInit     bool
		lockDir     int
		lastEventAt time.Time
	)
	nowFn := func() time.Time {
		if c != nil {
			return c.Now()
		}
		return time.Now()
	}
	box.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
		p := scrollY()
		if !posInit {
			lastPos = p
			posInit = true
			return
		}
		if d := p - lastPos; d > 0.5 {
			lockDir = 1
			lastEventAt = nowFn()
			lastPos = p
		} else if d < -0.5 {
			lockDir = -1
			lastEventAt = nowFn()
			lastPos = p
		}
	})
	box.OnScroll(func(ev ui.ScrollEvent) bool {
		if ev.DY == 0 || (ev.Mods&ui.Shift != 0 && ev.DX == 0) {
			return false
		}
		dir := 1
		if ev.DY < 0 {
			dir = -1
		}
		now := nowFn()
		p := scrollY()
		if dir < 0 && p <= 0.5 && lockDir == -1 && now.Sub(lastEventAt) < idleGap {
			lastEventAt = now
			return true
		}
		lockDir = dir
		lastEventAt = now
		return false
	})
}
