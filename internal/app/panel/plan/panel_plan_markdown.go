// panel_plan_markdown.go 实现计划面板的纯 Markdown 原文查看与等批态划线评论子视图，
// 在无结构化统一计划或用户显式点击「查看计划原文」时展示。
package plan

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/theme"
)

type planBodyKey struct {
	loading    bool
	showSource bool
	docDir     string
}

func (a *view) syncPlanMetadata(st *TabState) (*state.PendingApproval, *statewf.PlanReviewState, int) {
	if st == nil {
		return nil, nil, 0
	}
	if a.viewFor != nil {
		if v := a.viewFor(st.SessionID); v != nil {
			st.Plans = collectApprovedPlansCached(a.agentRuntime, v)
		}
	}
	pending := pendingPlanForSession(a.agentRuntime, st.SessionID)
	totalChoices := len(st.Plans)
	if pending != nil {
		totalChoices++
	}
	var rev *statewf.PlanReviewState
	if a.agentRuntime != nil {
		a.agentRuntime.Workflow.EnsureInit()
		if st.RequestID != "" {
			rev = a.agentRuntime.Workflow.PlanReviews[st.RequestID]
			// 审批已结束或取消时清零陈旧 RequestID，让多计划下拉准确高亮当前已批计划。
			if rev == nil && (pending == nil || pending.Req.ID != st.RequestID) {
				st.RequestID = ""
			}
		}
	}
	return pending, rev, totalChoices
}

func (a *view) buildMarkdownPlanPane(
	tabID int,
	revTick func() uint64,
	extMenuOpen *ui.Signal[bool],
	extMenuEl *ui.Element,
	mdOpts *markdown.Options,
	mdTextSig, selectedQuote, quoteInput, noteInput *ui.Signal[string],
	lastAutoQuote *string,
	bump func(),
	onBackUnified func(),
) {
	c := ui.Current()
	pal := theme.Reader()

	a.buildPlanToolbar(tabID, revTick, extMenuOpen, extMenuEl, bump, onBackUnified)

	bodyKey := func() planBodyKey {
		_ = revTick()
		st := a.host.tabState(tabID)
		if st == nil {
			return planBodyKey{}
		}
		docDir := ""
		if st.FilePath != "" {
			docDir = filepath.Dir(st.FilePath)
		}
		return planBodyKey{
			loading:    st.Loading && strings.TrimSpace(st.Markdown) == "",
			showSource: st.ShowSource,
			docDir:     docDir,
		}
	}

	ui.DynamicOn(bodyKey, func(k planBodyKey) {
		st := a.host.tabState(tabID)
		if st == nil {
			return
		}
		if k.loading {
			ui.Box().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text(locales.CommonLoading).Style(
					s.FontSize(12.5), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.InkFaint })),
				)
			})
			return
		}
		if k.showSource {
			ui.DynamicOn(mdTextSig.Get, func(md string) {
				buf := editor.NewBuffer(md)
				if lang := editor.LanguageFor("plan.md"); lang != nil {
					buf.SetLanguage(lang)
				}
				curP := pal.Peek()
				ed := &editor.State{
					Buffer:          buf,
					ReadOnly:        true,
					SoftWrap:        true,
					NoScrollPastEnd: true,
					Font:            editor.Font{Family: a.resolvedCodeFont(), Size: a.prefs.CodeFontSizeValue()},
					LineHeight:      a.prefs.CodeLineHeightValue(),
				}
				if a.host.PlumeEditorTheme != nil {
					ed.Theme = a.host.PlumeEditorTheme(curP, curP.Shell)
				}
				firstSrcSync := true
				type srcStyleKey struct {
					p        theme.Palette
					settings uint64
				}
				ui.Watch(func() srcStyleKey {
					return srcStyleKey{p: pal.Get(), settings: a.signals.Watch(kit.DomainSettings)}
				}, func(cur, _ srcStyleKey) {
					if firstSrcSync {
						firstSrcSync = false
						return
					}
					ed.Font = editor.Font{Family: a.resolvedCodeFont(), Size: a.prefs.CodeFontSizeValue()}
					ed.LineHeight = a.prefs.CodeLineHeightValue()
					if a.host.PlumeEditorTheme != nil {
						ed.Theme = a.host.PlumeEditorTheme(cur.p, cur.p.Shell)
					}
					ed.Refresh()
				})
				kit.EditorView(ed).Key(fmt.Sprintf("plan-src-%d", tabID)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
			})
			return
		}

		themeFn := a.host.DocumentMarkdownTheme
		if themeFn == nil {
			themeFn = a.host.ReplyMarkdownTheme
		}
		if themeFn != nil {
			mdOpts.Theme = func() *markdown.Theme { return themeFn(pal.Get()) }
		}
		mdOpts.WrapCode = true
		mdOpts.ShareSelection = true
		mdOpts.Reveal = nil
		if a.host.ConfigureDocumentMarkdownOptions != nil {
			a.host.ConfigureDocumentMarkdownOptions(mdOpts, pal.Peek(), k.docDir, mdTextSig.Peek())
			firstMD := true
			ui.Watch(mdTextSig.Get, func(next, _ string) {
				if firstMD {
					firstMD = false
					return
				}
				a.host.ConfigureDocumentMarkdownOptions(mdOpts, pal.Peek(), k.docDir, next)
			})
		}

		var docEl ui.Element
		syncSelection := func() {
			sel := extractSelectedPlanQuote(docEl)
			if sel != selectedQuote.Peek() {
				selectedQuote.Set(sel)
			}
			if sel != "" && sel != *lastAutoQuote {
				quoteInput.Set(sel)
				*lastAutoQuote = sel
			} else if sel == "" {
				*lastAutoQuote = ""
			}
		}

		prepMemo := ui.NewMemo(func() *markdown.PreparedDocument {
			src := mdTextSig.Get()
			if len(src) < 8*1024 {
				return nil
			}
			if prep := markdown.PrepareDocument(src, parser.Default|parser.ExtDollarMath, 8*1024, 12, 4); prep != nil && prep.ChunkCount() > 1 {
				return prep
			}
			return nil
		})
		ui.DynamicOn(prepMemo.Get, func(prep *markdown.PreparedDocument) {
			if prep != nil {
				scrollSt := st.ScrollState()
				docEl = ui.Box().Key(fmt.Sprintf("plan-doc-list-wrap-%d", tabID)).
					Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).
					Selectable()
				docEl.OnPointer(func(ev ui.PointerEvent) {
					if ev.Kind == ui.PointerRelease {
						c.Post(syncSelection)
					}
				})
				docEl.OnKey(func(ui.KeyEvent) bool {
					c.Post(syncSelection)
					return false
				})
				docEl.Children(func() {
					indices := make([]int, prep.ChunkCount())
					for i := range indices {
						indices[i] = i
					}
					listEl := ui.List(indices, func(i int) int { return i }, func(i int, _ ui.ListRow) {
						topPad, botPad := float32(20), float32(0)
						if i > 0 {
							var mdTheme *markdown.Theme
							if mdOpts.Theme != nil {
								mdTheme = ui.Untrack(mdOpts.Theme)
							}
							topPad = prep.ChunkTopGap(i, mdTheme)
						}
						if i == prep.ChunkCount()-1 {
							botPad = 24
						}
						ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
							ui.Box().Key(fmt.Sprintf("plan-chunk-wrap-%d-%d", tabID, i)).Style(
								s.Grow(1), s.MinWidth(0), s.MaxWidth(896), s.Padding(topPad, 24, botPad, 24),
							).Children(func() {
								markdown.ViewChunk(prep, i, mdOpts).Key(fmt.Sprintf("plan-md-%d-c%d", tabID, i))
							})
						})
					}).RowStyle(s.Of(s.Radius(0), s.Padding(0)))
					listEl.Key(fmt.Sprintf("plan-md-list-%d", tabID)).
						TrackScroll(scrollSt).Scrollbars(false).
						Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Height(s.Fill))
					layout.AttachNativeListPhysics(fmt.Sprintf("plan-scroll-%d", tabID), docEl, listEl.Element, scrollSt, layout.NativeScrollOptions{
						TopInset: 6, BottomInset: func() float32 { return 6 },
					})
				})
				return
			}
			layout.NativeScroll(fmt.Sprintf("plan-scroll-%d", tabID), st.ScrollState(), layout.NativeScrollOptions{
				TopInset: 6, BottomInset: func() float32 { return 6 },
			}, func() {
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
					docEl = ui.Box().Key(fmt.Sprintf("plan-doc-wrap-%d", tabID)).
						Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(896), s.Padding(20, 24)).
						Selectable()
					docEl.OnPointer(func(ev ui.PointerEvent) {
						if ev.Kind == ui.PointerRelease {
							c.Post(syncSelection)
						}
					})
					docEl.OnKey(func(ui.KeyEvent) bool {
						c.Post(syncSelection)
						return false
					})
					docEl.Children(func() {
						markdown.View(mdTextSig, mdOpts).Key(fmt.Sprintf("plan-md-%d", tabID))
					})
				})
			})
		})
	})

	ui.Show(func() bool {
		_ = revTick()
		st := a.host.tabState(tabID)
		if st == nil || st.ShowSource || (st.Loading && strings.TrimSpace(st.Markdown) == "") {
			return false
		}
		_, rev, _ := a.syncPlanMetadata(st)
		return rev != nil
	}, func() {
		a.buildPlanReviewCommentBar(tabID, revTick, selectedQuote, quoteInput, noteInput, bump)
	})
}

func (a *view) buildPlanMarkdownBlock(key string, mdSig *ui.Signal[string], docDir string) {
	pal := theme.Reader()
	resolveMDTheme := func(cur theme.Palette) *markdown.Theme {
		if a.host.DocumentMarkdownTheme != nil {
			return a.host.DocumentMarkdownTheme(cur)
		}
		if a.host.ReplyMarkdownTheme != nil {
			return a.host.ReplyMarkdownTheme(cur)
		}
		return &markdown.Theme{
			FontSize: theme.FontCaption,
			Text:     cur.Ink,
			Muted:    cur.InkMuted,
			Link:     cur.Accent,
			Strong:   cur.Ink,
		}
	}
	opts := &markdown.Options{
		WrapCode:       true,
		ShareSelection: true,
		Theme:          func() *markdown.Theme { return resolveMDTheme(pal.Get()) },
	}
	if a.host.ConfigureDocumentMarkdownOptions != nil {
		a.host.ConfigureDocumentMarkdownOptions(opts, pal.Peek(), docDir, mdSig.Peek())
		firstMD := true
		ui.Watch(mdSig.Get, func(next, _ string) {
			if !firstMD {
				a.host.ConfigureDocumentMarkdownOptions(opts, pal.Peek(), docDir, next)
			}
			firstMD = false
		})
	}
	firstPal := true
	theme.WatchOn(pal, func(cur, _ theme.Palette) {
		if !firstPal {
			if a.host.ConfigureDocumentMarkdownOptions != nil {
				a.host.ConfigureDocumentMarkdownOptions(opts, cur, docDir, mdSig.Peek())
			}
		}
		firstPal = false
	})
	ui.Box().Key(key+"-box").Style(s.Width(s.Fill), s.MinWidth(0)).Selectable().Children(func() {
		markdown.View(mdSig, opts).Key(key)
	})
}
