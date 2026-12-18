// panel_git_history.go 渲染对齐 Electron HistoryView 与 CommitGraph 的提交历史列表、分支曲线图谱及展开提交 Diff。
package git

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const (
	gitCommitRowHeight float32 = 46
	GitGraphLaneWidth  float32 = 13
	gitGraphStrokeW    float32 = 1.5
	gitGraphOpacity    float32 = 0.85
)

func (a *view) loadGitHistory(st *TabState, force bool) {
	if st == nil || st.disposed || !st.Status.IsRepo || st.Status.Root == "" || (!force && (st.HistoryLoaded || st.HistoryLoading)) {
		return
	}
	st.HistoryGen++
	gen, root := st.HistoryGen, st.Status.Root
	update := a.app.RT.DispatchFn()
	if update == nil {
		st.HistoryLoading = false
		return
	}
	st.HistoryLoading = true
	tabCtx := a.tabLifeCtx(st)
	go func() {
		commits, err := gitutil.Log(tabCtx, root, 80)
		update(func() {
			if st.disposed || st.HistoryGen != gen {
				return
			}
			st.HistoryLoading, st.HistoryLoaded = false, true
			if err != nil {
				st.Commits = nil
			} else {
				st.Commits = commits
			}
			st.CommitsRev++
			a.app.Signals.Notify(kit.DomainPanel)
			if err == nil {
				a.notifyPopoutWindows()
			}
		})
	}()
}

func (a *view) toggleGitHistoryCommit(st *TabState, sha string) {
	if st == nil || st.disposed || !st.Status.IsRepo || st.Status.Root == "" {
		return
	}
	st.EnsureMaps()
	if st.ExpandedCommit == sha {
		st.ExpandedCommit, st.CommitFiles, st.CommitFilesLoading = "", nil, false
		a.app.Signals.Notify(kit.DomainPanel)
		return
	}
	st.ExpandedCommit, st.CommitFiles = sha, nil
	st.CommitOpenFiles, st.CommitFilesGen = map[string]bool{}, st.CommitFilesGen+1
	update := a.app.RT.DispatchFn()
	if update == nil {
		st.CommitFilesLoading = false
		a.app.Signals.Notify(kit.DomainPanel)
		return
	}
	st.CommitFilesLoading = true
	a.app.Signals.Notify(kit.DomainPanel)
	gen, root, tabCtx := st.CommitFilesGen, st.Status.Root, a.tabLifeCtx(st)
	go func() {
		files, err := gitutil.CommitFiles(tabCtx, root, sha)
		update(func() {
			if st.disposed || st.CommitFilesGen != gen || st.ExpandedCommit != sha {
				return
			}
			st.CommitFilesLoading = false
			if err != nil {
				st.CommitFiles = nil
			} else {
				st.CommitFiles = files
			}
			a.app.Signals.Notify(kit.DomainPanel)
			if err == nil {
				a.notifyPopoutWindows()
			}
		})
	}()
}

func (a *view) toggleGitCommitFile(st *TabState, sha string, ch gitutil.RefFileChange) {
	st.EnsureMaps()
	key := "c:" + sha + ":" + ch.Path
	if st.CommitOpenFiles[ch.Path] {
		delete(st.CommitOpenFiles, ch.Path)
		a.app.Signals.Notify(kit.DomainPanel)
		return
	}
	st.CommitOpenFiles[ch.Path] = true
	fileCopy := ch
	a.loadGitDiffCacheEntry(st, key, ch.Path, func(ctx context.Context, root string) (gitutil.FileDiffDetail, error) {
		return gitutil.CommitFileDiffDetail(ctx, root, sha, fileCopy)
	})
	a.app.Signals.Notify(kit.DomainPanel)
}

type gitCommitFilesKey struct {
	loading    bool
	gen, count int
}

type gitHistoryListKey struct {
	loading    bool
	rev, count int
	loc        string
}

func (a *view) ensureGitGraphCache(st *TabState) ([]gitutil.GraphRow, []float32) {
	if st == nil || len(st.Commits) == 0 {
		return nil, nil
	}
	cache := &st.changesCache
	headSHA := st.Commits[0].SHA
	if cache.graphRev != st.CommitsRev || cache.graphCount != len(st.Commits) ||
		cache.graphHeadSHA != headSHA || len(cache.graphRows) != len(st.Commits) ||
		len(cache.graphWidths) != len(st.Commits) {
		cache.graphRows = gitutil.BuildCommitGraph(st.Commits)
		cache.graphWidths = gitutil.CommitGraphWidths(cache.graphRows, GitGraphLaneWidth)
		cache.graphRev = st.CommitsRev
		cache.graphCount = len(st.Commits)
		cache.graphHeadSHA = headSHA
	}
	return cache.graphRows, cache.graphWidths
}

func (a *view) buildGitHistoryView(tabID int, st *TabState) {
	c, pal, panelRev := ui.Current(), theme.Reader(), a.app.Signals.Signal(kit.DomainPanel)
	if !st.HistoryLoaded && !st.HistoryLoading {
		c.Post(func() { a.loadGitHistory(st, false) })
	}
	sc := kit.EnsureScroll(&st.HistoryScroll)
	host := ui.Box().Key(fmt.Sprintf("git-hist-wrap-%d", tabID)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	hostSize := host.Size()
	canSplitMemo := ui.NewMemo(func() bool { return a.gitCanSplitWidth(hostSize.Get().Width) })

	host.Children(func() {
		ui.DynamicOn(func() gitHistoryListKey {
			_ = panelRev.Get()
			return gitHistoryListKey{loading: st.HistoryLoading && len(st.Commits) == 0, rev: st.CommitsRev, count: len(st.Commits), loc: c.Locale()}
		}, func(hk gitHistoryListKey) {
			m := locales.In(hk.loc)
			if hk.loading {
				ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text(m.CommonLoading()).Style(s.FontSize(12.5), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })))
				})
				return
			}
			if hk.count == 0 {
				kit.PanelPlaceholder(kit.PlaceholderSpec{
					Key:       fmt.Sprintf("git-hist-empty-%d", tabID),
					Icon:      icons.GitCommit,
					IconSize:  30,
					IconColor: pal.Peek().InkFaint,
					Title:     func() string { return m.GitHistoryNoCommits() },
					Subtitle:  func() string { return m.GitHistoryAfterCommit() },
					SubColor:  pal.Peek().InkMuted,
					SubSize:   13,
					Gap:       8,
				})
				return
			}

			rows, widths := a.ensureGitGraphCache(st)
			now := c.Now()
			layout.NativeScroll(fmt.Sprintf("git-hist-scroll-%d", tabID), sc, layout.NativeScrollOptions{
				TopInset: 4, BottomInset: func() float32 { return 4 },
			}, func() {
				ui.Column().Key(fmt.Sprintf("git-hist-list-%d", tabID)).Style(s.Width(s.Fill), s.Padding(4, 6, 10, 6)).Children(func() {
					for idx, row := range rows {
						a.buildGitCommitRow(tabID, st, row, widths[idx], canSplitMemo.Get, now, m)
					}
				})
			}).Style(s.Width(s.Fill), s.Height(s.Fill))
			buildGitScrollFades(fmt.Sprintf("git-hist-fade-%d", tabID), sc, hostSize, pal, func() bool {
				_ = panelRev.Get()
				return len(st.CommitOpenFiles) == 0
			})
		})
	})
}

func (a *view) buildGitCommitRow(tabID int, st *TabState, row gitutil.GraphRow, graphW float32, canSplitFn func() bool, now time.Time, m locales.Messages) {
	pal, panelRev := theme.Reader(), a.app.Signals.Signal(kit.DomainPanel)
	commit := row.Commit
	expandedMemo := ui.NewMemo(watchRev(panelRev, func() bool { return st.ExpandedCommit == commit.SHA }))
	ui.Column().Key(fmt.Sprintf("git-cm-wrap-%d-%s", tabID, commit.SHA)).Style(s.Width(s.Fill)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
			gBox := ui.Box().Style(s.Width(graphW), s.Height(gitCommitRowHeight), s.NoShrink(true)).Draw(func(painter *ui.Painter, r ui.Rect) {
				drawGitCommitGraphRow(painter, r, row, pal.Peek())
			})
			theme.RepaintOn(gBox, pal)

			rel := formatGitRelativeTime(commit.Date, now, m)
			meta := commit.Author
			if rel != "" {
				meta = commit.Author + " · " + rel
			}
			faintCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:        fmt.Sprintf("git-cm-row-%d-%s", tabID, commit.SHA),
				Label:      func() string { return commit.Subject },
				Tone:       primitive.ToneGhost,
				Radius:     primitive.RadiusBtn,
				Height:     gitCommitRowHeight,
				Padding:    s.Padding(0, 6),
				Expanded:   expandedMemo.Get,
				ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0)},
				OnClick:    func() { a.toggleGitHistoryCommit(st, commit.SHA) },
				Children: func(primitive.InteractiveState) {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text(commit.Subject).Style(
								s.FontSize(13), s.SingleLine(true),
								s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ink })),
							)
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
								ui.Text(commit.ShortSHA).Style(s.Font("monospace"), s.FontSize(11.5), s.TextColor(faintCol), s.SingleLine(true), s.NoShrink(true))
								ui.Text(meta).Style(s.FontSize(11.5), s.TextColor(faintCol), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
							})
						})
						if len(commit.Refs) > 0 {
							ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(4)).Children(func() {
								for i := range min(2, len(commit.Refs)) {
									ref := commit.Refs[i]
									ui.Box().Style(
										s.MaxWidth(132), s.Padding(1, 5), s.BorderWidth(1),
										theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
											return s.Of(s.Radius(cur.RSM), s.Background(cur.Shell.MixOklab(cur.Card, 0.70)), s.BorderColor(cur.Line))
										}),
									).Tooltip(ref).Children(func() {
										ui.Text(ref).Style(
											s.FontSize(11.5), s.SingleLine(true),
											s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkMuted })),
										)
									})
								}
							})
						}
					})
				},
			})
		})

		ui.Show(expandedMemo.Get, func() {
			ui.Row().Key(fmt.Sprintf("git-cm-exp-%d-%s", tabID, commit.SHA)).Style(s.Width(s.Fill), s.Align(s.Stretch)).Children(func() {
				tgBox := ui.Box().Style(s.Width(graphW), s.NoShrink(true)).Draw(func(painter *ui.Painter, r ui.Rect) {
					drawGitCommitThroughGraph(painter, r, row, pal.Peek())
				})
				theme.RepaintOn(tgBox, pal)
				ui.Column().Style(
					s.Grow(1), s.MinWidth(0), s.Margin(2, 4, 8, 6), s.BorderWidth(1), s.Overflow(s.Clip),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RBtn), s.BorderColor(cur.LineSoft)) }),
				).Children(func() {
					ui.DynamicOn(func() gitCommitFilesKey {
						_ = panelRev.Get()
						return gitCommitFilesKey{loading: st.CommitFilesLoading, gen: st.CommitFilesGen, count: len(st.CommitFiles)}
					}, func(cfk gitCommitFilesKey) {
						switch {
						case cfk.loading:
							ui.Box().Style(s.Width(s.Fill), s.Padding(12), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
								ui.Text(locales.CommonLoading).Style(s.FontSize(12), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })))
							})
						case cfk.count == 0:
							ui.Box().Style(s.Width(s.Fill), s.Padding(16, 12), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
								ui.Text(locales.GitHistoryNoFiles).Style(s.FontSize(12.5), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })))
							})
						default:
							keyPrefix := "c:" + commit.SHA + ":"
							for _, f := range st.CommitFiles {
								fc := f
								a.buildGitDiffFileItem(gitDiffFileItemSpec{
									tabID:      tabID,
									st:         st,
									item:       refFileDiffItem(keyPrefix, fc),
									openFn:     watchRev(panelRev, func() bool { return st.CommitOpenFiles[fc.Path] }),
									indent:     10,
									showDir:    true,
									canSplitFn: canSplitFn,
									onToggle: func() {
										a.toggleGitCommitFile(st, commit.SHA, fc)
									},
								})
							}
						}
					})
				})
			})
		})
	})
}

func gitGraphLaneColor(index int, p theme.Palette) s.Color {
	cols := [6]s.Color{p.Accent, p.Ok, p.Violet, p.Warning, p.Danger, p.InkMuted}
	return cols[index%len(cols)]
}

func drawGitVerticalLine(painter *ui.Painter, x, y1, y2 float32, col s.Color) {
	if y2 <= y1 {
		return
	}
	painter.Fill(ui.Rect{X: x - gitGraphStrokeW*0.5, Y: y1, W: gitGraphStrokeW, H: y2 - y1}, col, 0)
}

func drawGitGraphCurve(painter *ui.Painter, x1, y1, x2, y2 float32, col s.Color) {
	if x1 == x2 {
		drawGitVerticalLine(painter, x1, y1, y2, col)
		return
	}
	mx := (x1 + x2) * 0.5
	my := (y1 + y2) * 0.5
	dy := y2 - y1
	path := (&ui.Path{}).MoveTo(x1, y1).
		QuadTo(x1, y1+dy*0.45, mx, my).
		QuadTo(x2, y2-dy*0.45, x2, y2)
	painter.StrokePath(path, gitGraphStrokeW, col)
}

func drawGitCommitGraphRow(painter *ui.Painter, r ui.Rect, row gitutil.GraphRow, p theme.Palette) {
	laneX := func(lane int) float32 {
		return r.X + float32(lane)*GitGraphLaneWidth + GitGraphLaneWidth*0.5
	}
	midY := r.Y + r.H*0.5

	for _, line := range row.Through {
		drawGitVerticalLine(painter, laneX(line.Lane), r.Y, r.Y+r.H, gitGraphLaneColor(line.Colour, p).Alpha(gitGraphOpacity))
	}
	nodeX := laneX(row.Lane)
	nodeCol := gitGraphLaneColor(row.Colour, p)
	drawGitVerticalLine(painter, nodeX, r.Y, midY, nodeCol.Alpha(gitGraphOpacity))

	for _, mLine := range row.Merges {
		drawGitGraphCurve(painter, laneX(mLine.Lane), r.Y, nodeX, midY, gitGraphLaneColor(mLine.Colour, p).Alpha(gitGraphOpacity))
	}
	for _, oLine := range row.Out {
		drawGitGraphCurve(painter, nodeX, midY, laneX(oLine.Lane), r.Y+r.H, gitGraphLaneColor(oLine.Colour, p).Alpha(gitGraphOpacity))
	}

	// 合并提交画空心圆，普通提交画实心圆（painter.Border 为内描边，外扩半线宽以对齐原居中描边直径）。
	const dotR float32 = 3.5
	const outerR float32 = dotR + gitGraphStrokeW*0.5
	dotRect := ui.Rect{X: nodeX - dotR, Y: midY - dotR, W: dotR * 2, H: dotR * 2}
	strokeRect := ui.Rect{X: nodeX - outerR, Y: midY - outerR, W: outerR * 2, H: outerR * 2}
	fillCol := nodeCol
	if len(row.Commit.Parents) > 1 {
		fillCol = p.Shell
	}
	painter.Fill(dotRect, fillCol, dotR)
	painter.Border(strokeRect, nodeCol, gitGraphStrokeW, outerR)
}

func drawGitCommitThroughGraph(painter *ui.Painter, r ui.Rect, row gitutil.GraphRow, p theme.Palette) {
	var seen [64]bool
	var colByLane [64]int
	var overflow map[int]int
	maxLane := -1
	record := func(lane, colour int) {
		if lane >= 0 && lane < len(seen) {
			seen[lane] = true
			colByLane[lane] = colour
			if lane > maxLane {
				maxLane = lane
			}
			return
		}
		if overflow == nil {
			overflow = map[int]int{}
		}
		overflow[lane] = colour
	}
	for _, line := range row.Through {
		record(line.Lane, line.Colour)
	}
	for _, line := range row.Out {
		record(line.Lane, line.Colour)
	}
	for lane := 0; lane <= maxLane; lane++ {
		if !seen[lane] {
			continue
		}
		x := r.X + float32(lane)*GitGraphLaneWidth + GitGraphLaneWidth*0.5
		drawGitVerticalLine(painter, x, r.Y, r.Y+r.H, gitGraphLaneColor(colByLane[lane], p).Alpha(gitGraphOpacity))
	}
	for lane, colour := range overflow {
		x := r.X + float32(lane)*GitGraphLaneWidth + GitGraphLaneWidth*0.5
		drawGitVerticalLine(painter, x, r.Y, r.Y+r.H, gitGraphLaneColor(colour, p).Alpha(gitGraphOpacity))
	}
}

func commitGenUnavailableReason(locale, kind, engineName string) string {
	isEn := strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en")
	switch kind {
	case "no_oneshot":
		if isEn {
			return fmt.Sprintf("External engine %q does not support oneshot text generation and no direct API model is configured.", engineName)
		}
		return fmt.Sprintf("当前外部引擎 %q 不支持纯文本提交说明生成，且未配置直连模型，请手动填写。", engineName)
	case "no_bridge":
		if isEn {
			return "Oneshot text bridge is unavailable and no direct API model is configured."
		}
		return "外部引擎纯文本生成通道未就绪，且未配置直连模型，请手动填写。"
	default:
		if isEn {
			return "No direct API model or oneshot-capable external engine is available. Enter a commit message manually."
		}
		return "未配置可用直连模型，且当前未选中支持纯文本生成的外部引擎，请手动填写。"
	}
}

func recordCommitOneshotSpend(
	ctx context.Context,
	ag *agent.Kernel,
	sessionID string,
	cfg state.ComposerModel,
	pricing *llm.ModelPricing,
	usage pluginapi.EngineTurnUsage,
	startedAt int64,
) {
	if ag == nil || strings.TrimSpace(sessionID) == "" || usage.InputTokens+usage.OutputTokens+usage.CacheReadTokens+usage.CacheWriteTokens <= 0 {
		return
	}
	nowMs, turns := time.Now().UnixMilli(), 1
	_ = ag.RecordSpend(ctx, agent.TurnSpendInput{
		Record: session.SpendRecord{
			SessionID:  sessionID,
			Timestamp:  nowMs,
			Provider:   cmp.Or(strings.TrimSpace(cfg.AgentID), strings.TrimSpace(cfg.ProviderID)),
			Model:      cfg.ModelID,
			Input:      max(0, usage.InputTokens),
			Output:     max(0, usage.OutputTokens),
			CacheRead:  max(0, usage.CacheReadTokens),
			CacheWrite: max(0, usage.CacheWriteTokens),
			Turns:      &turns,
		},
		StartedAt:  startedAt,
		FinishedAt: nowMs,
		Pricing:    pricing,
	})
}
