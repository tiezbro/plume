// chat_question_nav.go 负责对话时间分割线、历史提问导航和回到最新消息的入口。
package transcript

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

func (a *view) buildConversationTime(at, now time.Time) {
	if at.IsZero() {
		return
	}
	c, pal := ui.Current(), theme.Reader()
	ui.Row().Style(s.Width(s.Fill), s.Padding(8, 0), s.Justify(s.Center)).Children(func() {
		ui.Text(func() string { return FormatConversationTimeFor(locales.In(c.Locale()), at, now) }).Style(s.FontSize(12), s.TextColor(palFaint(pal)), s.FontFeatures("tnum"))
	})
}

func formatConversationTime(at, now time.Time) string {
	return FormatConversationTimeFor(locales.In(i18n.Locale()), at, now)
}

func FormatConversationTimeFor(m locales.Messages, at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	timePart := fmt.Sprintf("%d:%02d", at.Hour(), at.Minute())
	switch {
	case kit.SameCalendarDay(at, now):
		return m.ChatTimeToday(timePart)
	case kit.SameCalendarDay(at, now.AddDate(0, 0, -1)):
		return m.ChatTimeYesterday(timePart)
	case at.Year() != now.Year():
		return m.ChatDateWithYear(at, timePart)
	default:
		return m.ChatDateThisYear(at, timePart)
	}
}

type navQuestion struct {
	itemIdx, msgID, roundIdx int
	text, answer             string
}

func collectNavQuestions(items []state.TranscriptItem, messages []*state.ChatMessage) []navQuestion {
	return collectNavQuestionsFor(locales.In(i18n.Locale()), items, messages)
}

func truncateUTF8Runes(str string, maxRunes int) string {
	if len(str) <= maxRunes {
		return str
	}
	n := 0
	for i := range str {
		if n == maxRunes {
			return str[:i]
		}
		n++
	}
	return str
}

func collectNavQuestionsFor(msgs locales.Messages, items []state.TranscriptItem, messages []*state.ChatMessage) []navQuestion {
	itemIdxByMsgID := make(map[int]int, len(items))
	for idx, it := range items {
		if it.Kind == state.ItemUser && it.Msg != nil && !it.Msg.Steered {
			itemIdxByMsgID[it.Msg.Id] = idx
		}
	}
	var out []navQuestion
	for roundStart, roundIdx := 0, 0; roundStart < len(messages); roundIdx++ {
		roundEnd := roundStart + 1
		for roundEnd < len(messages) && !isRegularUserMsg(messages[roundEnd]) {
			roundEnd++
		}
		if u := messages[roundStart]; isHumanUserMsg(u) {
			ans := ""
			for k := roundStart + 1; k < roundEnd; k++ {
				if !messages[k].Mine {
					if t := strings.TrimSpace(messages[k].Text); t != "" {
						ans = t
					}
				}
			}
			itemIdx, ok := itemIdxByMsgID[u.Id]
			if !ok {
				itemIdx = -1
			}
			out = append(out, navQuestion{
				itemIdx: itemIdx, msgID: u.Id, roundIdx: roundIdx,
				text:   kit.MessagePreviewFallback(u.SpokenText(), u.Images, u.FileRefs, msgs),
				answer: truncateUTF8Runes(ans, 600),
			})
		}
		roundStart = roundEnd
	}
	return out
}

func jumpToNavQuestion(vp *state.TranscriptViewport, q navQuestion, totalRounds int, roundWeights []int, bumpWindow func()) {
	vp.Returning = false
	if vp.ListEl != nil {
		vp.ListEl.HoldPlace()
	}
	if q.itemIdx >= 0 {
		vp.PendingJumpMsgID = 0
		if vp.ListEl != nil {
			vp.ListEl.ScrollTo(q.itemIdx, s.Start)
		}
		return
	}
	if len(roundWeights) > 0 {
		vp.Window.RevealForWeights(q.roundIdx, roundWeights)
	} else {
		vp.Window.Reveal(q.roundIdx, totalRounds)
	}
	vp.PendingJumpMsgID = q.msgID
	if bumpWindow != nil {
		bumpWindow()
	}
}

func questionWindowBounds(total, center int) (start, end int) {
	size := min(questionNavLimit, total)
	start = max(0, min(total-size, center-size/2))
	return start, start + size
}

type qnavRangeKey struct{ start, end, total int }

// buildQuestionNavFor 位于对话列左侧（<520px 贴 0px，>=520px 距左 12px）、最多 15 道放大镜波浪刻痕 + 悬停单问预览卡。
func (a *view) buildQuestionNavFor(
	view *state.SessionView,
	cp *pane.ChatPane,
	readSnap func() transcriptSnap,
	readPaneW func() float32,
	scrollSt *ui.ScrollState,
	bumpWindow func(), bottomInset func() float32,
) {
	c, pal := ui.Current(), theme.Reader()
	vp := a.transcriptViewportFor(cp, view)
	readRed := a.reducedReader(pal)
	readMsgs := localeMsgsReader(c)
	questionsMemo := ui.NewMemoFunc(func() []navQuestion {
		sn := readSnap()
		userCount := 0
		for _, msg := range view.Messages {
			if isHumanUserMsg(msg) {
				if userCount++; userCount >= 2 {
					break
				}
			}
		}
		if userCount < 2 {
			return nil
		}
		if qs := collectNavQuestionsFor(readMsgs(), sn.items, view.Messages); len(qs) >= 2 {
			return qs
		}
		return nil
	}, nil)

	ui.Show(func() bool { return len(questionsMemo.Get()) >= 2 }, func() {
		railHovered, qnavHovered := ui.NewSignal(false), ui.NewSignal(-1)
		qnavCenter, qnavEngaged := ui.NewSignal(vp.QnavCenter), ui.NewSignal(vp.QnavEngaged)
		qnavDismissed, qnavKeyboard := ui.NewSignal(vp.QnavDismissed), ui.NewSignal(vp.QnavKeyboard)
		setState := func(kb, eng, dis bool, hov, ctr int) {
			vp.QnavKeyboard = kb
			vp.QnavEngaged = eng
			vp.QnavDismissed = dis
			vp.QnavHovered = hov
			vp.QnavCenter = ctr
			qnavKeyboard.Set(kb)
			qnavEngaged.Set(eng)
			qnavDismissed.Set(dis)
			qnavHovered.Set(hov)
			qnavCenter.Set(ctr)
		}

		activePosMemo := ui.NewMemo(func() int {
			qs, sn := questionsMemo.Get(), readSnap()
			_ = scrollSt.Y()
			if len(qs) == 0 {
				return 0
			}
			firstVis := 0
			if vp.ListEl != nil {
				firstVis, _ = vp.ListEl.Visible()
			}
			visRound := firstVisibleTranscriptRound(sn.items, firstVis)
			if visRound < 0 {
				visRound = sn.startRound
			}
			pos := sort.Search(len(qs), func(i int) bool { return qs[i].roundIdx > visRound }) - 1
			if pos < 0 {
				pos = 0
			}
			return pos
		})
		ui.Watch(func() [2]int { return [2]int{len(questionsMemo.Get()), activePosMemo.Get()} }, func(v, _ [2]int) {
			vp.QnavLastCount = v[0]
			if !qnavEngaged.Peek() {
				vp.QnavCenter = v[1]
				qnavCenter.Set(v[1])
			}
		})

		nav := ui.Box().Key(paneScopedKey(cp, "question-nav-rail")).Style(
			s.Position(s.Absolute), s.Top(12), s.Bottom(func() s.Length { return s.Px(bottomInset()) }), s.Width(28), s.Justify(s.Center), s.ZIndex(20),
			s.Left(func() s.Length {
				if readPaneW() >= 520 {
					return s.Px(12)
				}
				return s.Px(0)
			}),
		).PassThrough(true).Role(ui.RoleGroup).Label(func() string { return readMsgs().ChatQuestionNavLabel() })

		nav.Children(func() {
			var rail ui.Element
			railVis := func() bool { return railHovered.Get() || (qnavKeyboard.Get() && rail.Valid() && rail.FocusWithin()) }
			railAlpha := anim.AnimateToOrJump(func() float32 {
				hov := railHovered.Get()
				kb := qnavKeyboard.Get() && rail.Valid() && rail.FocusWithin()
				return anim.FadeRevealOpacity(hov || kb)
			}, anim.HoverFadeAnimation(), readRed)
			rail = ui.Column().Key(paneScopedKey(cp, "qnav-rail")).Style(
				s.Width(s.Fill), s.Align(s.Start), ui.LiveOpacity(railAlpha),
			).OnHover(func(in bool) {
				railHovered.Set(in)
				if !in && !(qnavKeyboard.Peek() && rail.FocusWithin()) {
					setState(false, false, false, -1, qnavCenter.Peek())
				}
			})

			jumpKey := func(delta int) {
				qs := ui.Untrack(questionsMemo.Get)
				if len(qs) == 0 {
					return
				}
				sn := ui.Untrack(readSnap)
				next := min(len(qs)-1, max(0, qnavHovered.Peek())+1)
				if delta < 0 {
					next = max(0, max(qnavHovered.Peek(), qnavCenter.Peek())-1)
				}
				setState(true, true, false, next, next)
				jumpToNavQuestion(vp, qs[next], sn.totalRounds, sn.roundWeights, bumpWindow)
			}
			rail.OnShortcut(0, ui.KeyUp, func() { jumpKey(-1) }).OnShortcut(0, ui.KeyDown, func() { jumpKey(+1) })

			rangeMemo := ui.NewMemo(func() qnavRangeKey {
				qs := questionsMemo.Get()
				st, ed := questionWindowBounds(len(qs), qnavCenter.Get())
				return qnavRangeKey{st, ed, len(qs)}
			})
			winStepBtn := func(key string, icon *ui.SVG, labelFn func() string, delta int) {
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:     paneScopedKey(cp, key),
					Label:   labelFn,
					Tone:    primitive.ToneBare,
					Width:   28,
					Height:  14,
					Padding: s.Padding(0, 0, 0, 6),
					OnClick: func() {
						rk := rangeMemo.Peek()
						next := min(rk.total-1, max(0, qnavCenter.Peek()+delta))
						vp.QnavEngaged, vp.QnavCenter = true, next
						qnavEngaged.Set(true)
						qnavCenter.Set(next)
					},
					Children: func(_ primitive.InteractiveState) {
						ui.Icon(icon).Style(s.Width(10), s.Height(10), s.TextColor(palFaint(pal)))
					},
				})
			}

			rail.Children(func() {
				ui.Show(func() bool { return rangeMemo.Get().start > 0 && railVis() }, func() {
					winStepBtn("qnav-prev-win", icons.ChevronUp, func() string { return readMsgs().ChatQuestionNavEarlier() }, -3)
				})
				ui.DynamicOn(rangeMemo.Get, func(rk qnavRangeKey) {
					qs := ui.Untrack(questionsMemo.Get)
					for slot := 0; slot < rk.end-rk.start && rk.start+slot < len(qs); slot++ {
						at := rk.start + slot
						q := qs[at]
						barW := anim.AnimateToOrJump(func() float32 {
							hov := qnavHovered.Get()
							if hov >= 0 {
								if d := max(at-hov, hov-at); d < 4 {
									return float32(24 - d*5)
								}
							} else if at == activePosMemo.Get() {
								return 12
							}
							return 6
						}, ui.Animation{Duration: 150 * time.Millisecond, Ease: anim.EasePlumeOut}, func() bool { return readRed() || qnavDismissed.Get() })
						primitive.ClickableBox(primitive.ClickableBoxSpec{
							Key:     paneScopedKey(cp, fmt.Sprintf("qnav-mark-%d", q.msgID)),
							Label:   func() string { return readMsgs().ChatQuestionNavJump(at+1, q.text) },
							Tone:    primitive.ToneBare,
							Width:   28,
							Height:  12,
							Padding: s.Padding(0, 0, 0, 6),
							OnHover: func(in bool) {
								if in {
									dis := qnavDismissed.Peek()
									if at != qnavHovered.Peek() {
										dis = false
									}
									setState(false, true, dis, at, qnavCenter.Peek())
								}
							},
							OnClick: func() {
								sn, curQs := ui.Untrack(readSnap), ui.Untrack(questionsMemo.Get)
								targetQ := q
								if at < len(curQs) {
									targetQ = curQs[at]
								}
								setState(false, true, true, qnavHovered.Peek(), qnavCenter.Peek())
								jumpToNavQuestion(vp, targetQ, sn.totalRounds, sn.roundWeights, bumpWindow)
							},
							Children: func(_ primitive.InteractiveState) {
								ui.Box().Key(paneScopedKey(cp, fmt.Sprintf("qnav-bar-%d", q.msgID))).Style(
									s.Height(2), s.Radius(1), s.Width(func() s.Length { return s.Px(barW.Get()) }),
									s.Background(func() s.Color {
										cur := pal.Get()
										if qnavHovered.Get() == at {
											return cur.Ink
										}
										if at == activePosMemo.Get() {
											return cur.InkMuted
										}
										return cur.InkFaint.Alpha(0.40)
									}),
								)
							},
						})
					}
				})
				showNextWin := func() bool {
					rk := rangeMemo.Get()
					return rk.end < rk.total && railVis()
				}
				ui.Show(showNextWin, func() {
					winStepBtn("qnav-next-win", icons.ChevronDown, func() string { return readMsgs().ChatQuestionNavLater() }, +3)
				})
				type qnavPrev struct {
					ok            bool
					text, excerpt string
					topY, cardW   float32
				}
				previewMemo := ui.NewMemo(func() qnavPrev {
					rk, hov, qs := rangeMemo.Get(), qnavHovered.Get(), questionsMemo.Get()
					if qnavDismissed.Get() || hov < rk.start || hov >= rk.end || hov >= len(qs) {
						return qnavPrev{}
					}
					pq, slot := qs[hov], hov-rk.start
					topY := max(float32(-24), min(float32((rk.end-rk.start)*12-80), float32(slot*12-24)))
					cardW := min(float32(320), max(float32(180), readPaneW()-60))
					return qnavPrev{
						ok:      true,
						text:    pq.text,
						excerpt: markdownExcerpt(pq.answer),
						topY:    topY,
						cardW:   cardW,
					}
				})
				ui.Show(func() bool { return previewMemo.Get().ok }, func() {
					card := theme.ApplyMotion(ui.Column().Key(paneScopedKey(cp, "qnav-preview")).Style(
						s.Position(s.Absolute), s.Left(36), s.Padding(12), s.Gap(4), s.BorderWidth(1), s.ZIndex(30),
						s.Top(func() s.Length { return s.Offset(previewMemo.Get().topY) }), s.Width(func() s.Length { return s.Px(previewMemo.Get().cardW) }),
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RCard), s.Background(cur.Float), s.BorderColor(cur.Line), theme.DialogShadowAttr(cur.DarkMix))
						}),
					), motion.PopoverSpec()).IgnoreInput(true)
					card.Children(func() {
						ui.Text(func() string { return previewMemo.Get().text }).Style(
							s.FontSize(13.5),
							s.FontWeight(theme.WeightMedium),
							s.LineHeight(1.45),
							s.TextColor(palInk(pal)),
							s.MaxLines(2),
						)
						ui.Show(func() bool { return previewMemo.Get().excerpt != "" }, func() {
							ui.Text(func() string { return previewMemo.Get().excerpt }).Style(s.FontSize(13), s.LineHeight(1.5), s.TextColor(palMuted(pal)), s.MaxLines(3))
						})
					})
				})
			})
		})
	})
}

func (a *view) buildBackToLatestButton(
	cp *pane.ChatPane,
	vp *state.TranscriptViewport,
	listEl *ui.ListElement[state.TranscriptItem, string],
	scrollSt *ui.ScrollState,
	readSnap func() transcriptSnap,
	bumpWindow func(),
	readRed func() bool,
	readMsgs func() locales.Messages,
	pal ui.Reader[theme.Palette],
	readDockW func() float32,
	bottom s.Attr,
) {
	boundSID := paneSessionID(cp, nil)
	away := func() bool {
		a.watchDomains(kit.DomainOverlays, kit.DomainPlugins)
		if paneSessionID(cp, nil) != boundSID {
			return false
		}
		if a.approvalBannerSuppressesInlineCard(cp) {
			return false
		}
		if readSnap().hasLater {
			return true
		}
		return !listEl.AtEnd() && scrollSt.MaxY()-scrollSt.Y() > backToLatestThreshold && !vp.Returning
	}
	ui.Row().Key(paneScopedKey(cp, "scroll-bottom-wrap")).Style(
		s.Position(s.Absolute),
		s.Left(0),
		s.Right(func() s.Length { return s.Px(safeDockWidth(readDockW)) }),
		bottom,
		s.Height(32),
		s.Justify(s.Center),
		s.ZIndex(30),
	).PassThrough(true).Children(func() {
		ui.Show(away, func() {
			hasUnread := func() bool {
				a.watchDomains(kit.DomainChat)
				return vp.UnreadWhileAway > 0
			}
			tip := func() string {
				if hasUnread() {
					return readMsgs().ChatScrollNewContent()
				}
				return readMsgs().ChatScrollLatest()
			}
			goToLatest := func() {
				if ui.Untrack(readSnap).hasLater {
					vp.ResetToLatest()
				} else {
					vp.UnreadWhileAway = 0
					vp.PendingJumpMsgID = 0
					vp.PendingAnchorKey = ""
					vp.Window.Latest()
					a.returnToBottom(vp, ui.Current().Now(), ui.Untrack(readRed))
				}
				bumpWindow()
			}
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:          paneScopedKey(cp, "scroll-bottom"),
				Label:        func() string { return readMsgs().ChatScrollBottomLabel() },
				Tooltip:      tip,
				Tone:         primitive.ToneBare,
				Width:        32,
				Height:       32,
				CustomRadius: 16,
				Justify:      s.Center,
				OnClick:      goToLatest,
				ExtraStyle: []s.Attr{
					s.BorderWidth(1),
					s.Shadow(s.BoxShadow{Y: 20, Blur: 25, Spread: -5, Color: s.RGBA(0, 0, 0, 0.05)}, s.BoxShadow{Y: 8, Blur: 10, Spread: -6, Color: s.RGBA(0, 0, 0, 0.05)}),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						return s.Of(s.Background(cur.Float), s.BorderColor(cur.LineSoft), s.Hover(s.BorderColor(cur.Ink.Alpha(0.15))))
					}),
					theme.MotionAttr(anim.BackToLatestTransition()),
				},
				Children: func(button primitive.InteractiveState) {
					ui.Icon(icons.ArrowDown).Style(s.Width(14), s.Height(14), theme.HoverOf(pal), s.TextColor(func() s.Color {
						cur := pal.Get()
						if button.Hovered() {
							return cur.Ink
						}
						return cur.InkMuted
					}))
					ui.Show(hasUnread, func() {
						ui.Box().Style(s.Position(s.Absolute), s.Top(5), s.Right(5), s.Width(6), s.Height(6), s.Radius(3), s.Background(palAccent(pal))).IgnoreInput(true)
					})
				},
			})
		})
	})
}

func markdownExcerpt(src string) string {
	if src == "" {
		return ""
	}
	var out []string
	inFence := false
	for _, rawLine := range strings.Split(src, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence = !inFence
			continue
		}
		if line == "" || inFence {
			continue
		}
		if strings.HasPrefix(line, "|") {
			if strings.Trim(line, "|:- \t") == "" {
				continue
			}
			line = strings.Join(strings.Fields(strings.ReplaceAll(line, "|", " ")), " ")
		}
		for strings.HasPrefix(line, "#") || strings.HasPrefix(line, ">") {
			line = strings.TrimSpace(line[1:])
		}
		for _, prefix := range []string{"- [ ] ", "- [x] ", "- [X] ", "- ", "* ", "+ "} {
			if strings.HasPrefix(line, prefix) {
				line = strings.TrimSpace(line[len(prefix):])
				break
			}
		}
		if line = strings.TrimSpace(strings.NewReplacer("**", "", "__", "", "~~", "", "`", "").Replace(line)); line != "" {
			if out = append(out, line); len(out) >= 4 {
				break
			}
		}
	}
	return strings.Join(out, " ")
}
