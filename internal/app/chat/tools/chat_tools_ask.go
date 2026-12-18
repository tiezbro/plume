// chat_tools_ask.go 渲染 ask_user 默认 5 分钟非审批单选/多选问答卡（紧凑无分隔线浮卡、数字键帽/多选勾选、无缝自定义行与 1–9/0/Esc/Enter 快捷键）。
package tools

import (
	"fmt"
	"maps"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type askCardState struct {
	selected                *ui.Signal[map[int]bool]
	customOn, customFocused *ui.Signal[bool]
	customText, focusTarget *ui.Signal[string]
	customInput             ui.Element
	scroll                  *ui.ScrollState
	draft                   *askCardDraft
}

func (st *askCardState) toggleOption(idx int, isMulti bool) {
	cur := st.selected.Peek()
	next := make(map[int]bool, len(cur)+1)
	if isMulti {
		maps.Copy(next, cur)
		if next[idx] {
			delete(next, idx)
		} else {
			next[idx] = true
		}
		st.selected.Set(next)
		st.draft.selected = next
		return
	}
	next[idx] = true
	st.selected.Set(next)
	st.customOn.Set(false)
	st.focusTarget.Set("")
	st.draft.selected, st.draft.customOn = next, false
}

func (st *askCardState) selectCustom(isMulti, toggleOffIfMulti bool) {
	if isMulti && toggleOffIfMulti && st.customOn.Peek() {
		st.customOn.Set(false)
		st.focusTarget.Set("")
		st.draft.customOn = false
		return
	}
	st.customOn.Set(true)
	st.draft.customOn = true
	if !isMulti {
		st.selected.Set(map[int]bool{})
		st.draft.selected = map[int]bool{}
	}
	st.focusTarget.Set("custom")
}

func (a *view) buildAskUserCardFor(cp *state.ChatPane, pa *state.PendingApproval, readExtra func() int) {
	ap := pa.AskPayload
	if ap == nil {
		return
	}
	c, pal := ui.Current(), theme.Reader()
	reqID := pa.Req.ID
	collapsedPtr := a.paneCollapsedApprovalPtr(cp)
	collapsedSig := ui.NewSignal(collapsedPtr != nil && *collapsedPtr == reqID)
	expiryReader := approvalExpirySignal(pa.ExpiresAt)
	draft := a.host.askDraft(c, reqID, ap)
	st := &askCardState{
		selected: ui.NewSignalFunc(maps.Clone(draft.selected), maps.Equal), customOn: ui.NewSignal(draft.customOn),
		customFocused: ui.NewSignal(false), customText: ui.NewSignal(draft.customText), focusTarget: ui.NewSignal(""), scroll: ui.NewScrollState(), draft: draft,
	}
	ui.Watch(st.customText.Get, func(v, _ string) { draft.customText = v })
	isMulti := ap.SelectionMode == "multi"
	submitAnswer := func() {
		if pa.Answering || a.host.ResolveAskUser == nil {
			return
		}
		if reply, ok := buildAskReplyValues(ap, st.selected.Peek(), st.customOn.Peek(), st.customText.Peek(), isMulti); ok {
			delete(a.host.askDrafts, reqID)
			a.host.ResolveAskUser(reqID, reply)
		}
	}
	canSubmitMemo := ui.NewMemo(func() bool {
		_, ok := buildAskReplyValues(ap, st.selected.Get(), st.customOn.Get(), st.customText.Get(), isMulti)
		return ok
	})
	card := ui.Column().Key(paneScopedKey(cp, "ask-card-"+reqID))
	styleComposerFloatCard(card, locales.AskUserCardTitle)
	openReader := func() bool { return !collapsedSig.Get() }
	card.Children(func() {
		a.buildAskHeader(cp, reqID, strings.TrimSpace(ap.Question), isMulti, readExtra, expiryReader, collapsedSig, collapsedPtr, pa.Answering, pal)
		anim.PlumeCollapsibleBlockOnSurface(paneScopedKey(cp, "ask-collapse-"+reqID), openReader, a.app.ReduceMotion(), pal.Peek().Float, func() {
			if strings.TrimSpace(ap.ActionURL) != "" {
				ui.Box().Style(s.Width(s.Fill), s.Padding(2, 16, 4, 16)).Children(func() { buildAskActionURLRow(cp, a, pa) })
			}
			if len(ap.Options) > 0 {
				winSize := c.Size()
				maxScrollLen := func() s.Length {
					return s.Px(clampApprovalCardScrollMaxH(winSize.Get().Height, cp, 240, ap.AllowCustomInput))
				}
				scrollWrap := layout.NativeScroll(paneScopedKey(cp, "ask-scroll-"+reqID), st.scroll, layout.NativeScrollOptions{
					FitContent: true, GuardNested: true, TopInset: 2,
					BottomInset:    func() float32 { return 4 },
					EdgeFadeColor:  func() s.Color { return pal.Get().Float },
					EdgeFadeHeight: 18,
					OnScrollElement: func(sc ui.Element) {
						sc.Style(s.MaxHeight(maxScrollLen))
					},
				}, func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(2, 8, 6, 8), s.Gap(2)).Children(func() {
						for idx, opt := range ap.Options {
							a.buildAskOptionRow(cp, reqID, idx, opt, isMulti, st, pal)
						}
					})
				})
				scrollWrap.Style(s.MaxHeight(maxScrollLen))
			}
			if ap.AllowCustomInput {
				if len(ap.Options) > 0 {
					ui.Box().Style(
						s.Width(s.Fill), s.Height(1), s.Margin(2, 12, 2, 12),
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Background(cur.LineSoft) }),
					)
				}
				a.buildAskCustomRow(cp, reqID, len(ap.Options), isMulti, st, pal, submitAnswer)
			}
			a.buildAskFooter(cp, reqID, pa, ap, st, canSubmitMemo, pal, submitAnswer)
		})
		// MyGo 1.0 ui.Shortcut 命中即消费按键截断 IME：必须通过响应式门控在任意输入框获焦或弹层开启时整组卸载。
		canConsumeMemo := ui.NewMemo(func() bool {
			_, _ = a.app.Signals.Watch(kit.DomainLayout), a.app.Signals.Watch(kit.DomainOverlays)
			_, _ = card.FocusWithin(), c.Root().FocusWithin()
			customFocused := st.customFocused.Get() || st.focusTarget.Get() == "custom" || (st.customInput != (ui.Element{}) && st.customInput.Focused())
			return !collapsedSig.Get() && !customFocused && a.canConsumeHumanCardShortcutForPane(cp) && !c.FocusTakesText()
		})
		ui.Show(canConsumeMemo, func() { a.registerAskCardShortcuts(reqID, ap, st, isMulti, submitAnswer) })
	})
}

func (a *view) buildAskHeader(
	cp *state.ChatPane,
	reqID, headline string,
	isMulti bool,
	readExtra func() int,
	expiryReader ui.Reader[string],
	collapsedSig *ui.Signal[bool],
	collapsedPtr *string,
	disabled bool,
	pal ui.Reader[theme.Palette],
) {
	c := ui.Current()
	readMsgs := func() locales.Messages { return locales.In(c.Locale()) }
	openReader := func() bool { return !collapsedSig.Get() }
	toggleCollapse := func() {
		next := !collapsedSig.Peek()
		if collapsedPtr != nil {
			if *collapsedPtr = ""; next {
				*collapsedPtr = reqID
			}
		}
		collapsedSig.Set(next)
		a.app.Signals.Notify(kit.DomainOverlays)
	}
	hdrHovered, toggleHovered := ui.NewSignal(false), ui.NewSignal(false)
	caretCol := cardChevronColor(pal, func() bool { return hdrHovered.Get() || toggleHovered.Get() })
	metaStyle := approvalCardMetaStyle(pal)

	ui.Column().Key(paneScopedKey(cp, "ask-head-wrap-"+reqID)).Style(s.Width(s.Fill), s.Gap(4), s.Dynamic(func() s.Attr {
		if collapsedSig.Get() {
			return s.Padding(9, 12, 9, 16)
		}
		return s.Padding(10, 12, 4, 16)
	})).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Dynamic(func() s.Attr {
			if collapsedSig.Get() {
				return s.Align(s.Center)
			}
			return s.Align(s.Start)
		})).Children(func() {
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:        paneScopedKey(cp, "ask-head-"+reqID),
				Label:      func() string { return readMsgs().AskUserCardTitle() },
				Tone:       primitive.ToneBare,
				Align:      s.Stretch,
				Expanded:   openReader,
				ExtraStyle: []s.Attr{s.Grow(1), s.MinWidth(0)},
				OnHover:    hdrHovered.Set,
				OnClick:    toggleCollapse,
				Children: func(_ primitive.InteractiveState) {
					ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Dynamic(func() s.Attr {
						if collapsedSig.Get() {
							return s.Align(s.Center)
						}
						return s.Align(s.Start)
					})).Children(func() {
						ui.Icon(icons.CircleHelp).Style(s.Width(15), s.Height(15), s.TextColor(palIcon(pal)), s.NoShrink(true), s.When(openReader, s.Margin(2, 0, 0, 0)))
						ui.Text(func() string {
							if headline != "" {
								return headline
							}
							return readMsgs().AskUserCardTitle()
						}).Style(
							s.FontSize(theme.FontBody), s.FontWeight(theme.WeightMedium), s.LineHeight(1.4),
							s.TextColor(palInk(pal)), s.Grow(1), s.MinWidth(0),
							s.When(collapsedSig.Get, s.SingleLine(true)),
						)
					})
				},
			})
			ui.Row().Style(s.NoShrink(true), s.Gap(2), s.Align(s.Center)).Children(func() {
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:        paneScopedKey(cp, "ask-toggle-"+reqID),
					Tone:       primitive.ToneGhost,
					Radius:     primitive.RadiusSM,
					Width:      22,
					Height:     22,
					Justify:    s.Center,
					ShrinkZero: true,
					Label: func() string {
						if collapsedSig.Get() {
							return readMsgs().ApprovalExpandCard()
						}
						return readMsgs().ApprovalCollapseCard()
					},
					Expanded: openReader,
					OnHover:  toggleHovered.Set,
					OnClick:  toggleCollapse,
					Children: func(_ primitive.InteractiveState) {
						anim.RotatingChevron(openReader, 13, caretCol.Get, 0, a.app.ReduceMotion())
					},
				})
				dismissFn := func() string { return readMsgs().AskUserDismissButton() }
				action.IconButton(action.IconSpec{
					Key:      paneScopedKey(cp, "ask-decline-"+reqID),
					Icon:     icons.Close,
					Label:    dismissFn,
					Tooltip:  dismissFn,
					Size:     22,
					IconSize: 13,
					Disabled: func() bool { return disabled },
					OnClick: func() {
						if a.host.ResolveAskUser != nil {
							delete(a.host.askDrafts, reqID)
							a.host.ResolveAskUser(reqID, statewf.AskUserReply{Declined: true})
						}
					},
				})
			})
		})
		// 将多选标签、队列计数与失效倒计时下沉至标题下方独立紧凑副行，避免窄侧栏下挤压标题成竖条。
		ui.Show(func() bool {
			return isMulti || (readExtra != nil && readExtra() > 0) || (expiryReader != nil && expiryReader.Get() != "")
		}, func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 23), s.Gap(6), s.Align(s.Center), s.Wrap(true)).Children(func() {
				if isMulti {
					ui.Box().Style(s.Padding(1, 6), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
						theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RPill), s.Background(cur.Ink.Alpha(theme.Lerp(0.05, 0.09, cur.DarkMix))))
						})).Children(func() {
						ui.Text(func() string {
							return readMsgs().AskUserMultiBadge()
						}).Style(s.FontSize(11), s.FontWeight(theme.WeightMedium), s.TextColor(palMuted(pal)), s.SingleLine(true))
					})
				}
				renderExtraCountMetaText(readExtra, func(n int) string { return fmt.Sprintf("1/%d", n+1) }, metaStyle)
				renderExpiryMetaText(expiryReader, metaStyle)
			})
		})
	})
}

func askChoiceAttr(p theme.Palette, selected bool) s.Attr {
	d := p.DarkMix
	if selected {
		return s.Of(
			s.Radius(p.RBtn),
			theme.HoverAttr(p.Animating),
			s.Background(p.Ink.Alpha(theme.Lerp(0.055, 0.10, d))),
			s.BorderWidth(1),
			s.BorderColor(p.Ink.Alpha(theme.Lerp(0.11, 0.17, d))),
		)
	}
	return s.Of(
		s.Radius(p.RBtn),
		theme.HoverAttr(p.Animating),
		s.Background(s.Transparent),
		s.BorderWidth(1),
		s.BorderColor(s.Transparent),
		s.Hover(s.Background(p.Ink.Alpha(theme.Lerp(0.035, 0.06, d)))),
	)
}

func renderAskKeycap(pal ui.Reader[theme.Palette], digit string, isMulti bool, selected ui.Reader[bool], topMargin float32) {
	showCheck := func() bool { return isMulti && selected.Get() }
	attrs := []s.Attr{
		s.Width(18), s.Height(18), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Dynamic(func() s.Attr {
			cur, sel := pal.Get(), selected.Get()
			if isMulti && sel {
				return s.Of(s.Background(cur.Ink), s.BorderWidth(0))
			}
			bg := cur.Ink.Alpha(theme.Lerp(0.055, 0.10, cur.DarkMix))
			if sel {
				bg = cur.Ink.Alpha(theme.Lerp(0.12, 0.18, cur.DarkMix))
			}
			if isMulti {
				return s.Of(s.Background(bg), s.BorderWidth(1), s.BorderColor(cur.Ink.Alpha(theme.Lerp(0.11, 0.18, cur.DarkMix))))
			}
			return s.Background(bg)
		}),
	}
	if topMargin > 0 {
		attrs = append(attrs, s.Margin(topMargin, 0, 0, 0))
	}
	ui.Box().Style(attrs...).Children(func() {
		ui.Show(showCheck, func() {
			ui.Icon(icons.Check).Style(s.Width(11), s.Height(11), s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Shell })))
		})
		ui.Show(func() bool { return !showCheck() }, func() {
			ui.Text(digit).Style(s.FontSize(11), s.FontWeight(theme.WeightMedium), s.FontFeatures("tnum"), s.SingleLine(true), s.TextColor(func() s.Color {
				if cur := pal.Get(); selected.Get() {
					return cur.Ink
				} else {
					return cur.InkMuted
				}
			}))
		})
	})
}

func (a *view) buildAskOptionRow(cp *state.ChatPane, reqID string, i int, o statewf.AskUserOption, isMulti bool, st *askCardState, pal ui.Reader[theme.Palette]) {
	pickedMemo := ui.NewMemo(func() bool { return st.selected.Get()[i] })
	action.RowSurface(primitive.ClickableBoxSpec{
		Key:      paneScopedKey(cp, fmt.Sprintf("ask-opt-%s-%d", reqID, i)),
		Label:    func() string { return o.Label },
		Tone:     primitive.ToneBare,
		Radius:   primitive.RadiusBtn,
		Padding:  s.Padding(5, 7),
		Selected: pickedMemo.Get,
		ExtraStyle: []s.Attr{
			s.Dynamic(func() s.Attr { return askChoiceAttr(pal.Get(), pickedMemo.Get()) }),
		},
		OnClick: func() { st.toggleOption(i, isMulti) },
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Width(s.Fill), s.Gap(9), s.Align(s.Start)).Children(func() {
				renderAskKeycap(pal, fmt.Sprintf("%d", i+1), isMulti, pickedMemo, 1)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(o.Label).Style(s.FontSize(theme.FontControl), s.LineHeight(1.4), s.TextColor(palInk(pal)), s.Dynamic(func() s.Attr {
						if pickedMemo.Get() {
							return s.FontWeight(theme.WeightMedium)
						}
						return s.FontWeight(theme.WeightRegular)
					}))
					if o.Description != "" {
						ui.Text(o.Description).Style(s.FontSize(theme.FontLabel), s.LineHeight(1.35), s.TextColor(palMuted(pal)))
					}
				})
				if o.Recommended {
					ui.Box().Style(s.Margin(1, 0, 0, 0), s.Padding(1, 6), s.NoShrink(true), theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
						return s.Of(s.Radius(cur.RPill), s.Background(cur.Accent.Alpha(theme.Lerp(0.10, 0.18, cur.DarkMix))))
					})).Children(func() {
						ui.Text(locales.AskUserRecommendedBadge).Style(s.FontSize(11), s.FontWeight(theme.WeightMedium), s.SingleLine(true),
							s.TextColor(theme.ColorOf(pal, func(cur theme.Palette) s.Color {
								return cur.Accent.Mix(s.RGB(255, 255, 255), theme.Lerp(0, 0.28, cur.DarkMix))
							})))
					})
				}
				if !isMulti {
					ui.Show(pickedMemo, func() {
						ui.Box().Style(s.Margin(3, 2, 0, 0), s.NoShrink(true)).Children(func() {
							ui.Icon(icons.Check).Style(s.Width(13), s.Height(13), s.TextColor(palMuted(pal)))
						})
					})
				}
			})
		},
	})
}

func (a *view) buildAskCustomRow(cp *state.ChatPane, reqID string, optCount int, isMulti bool, st *askCardState, pal ui.Reader[theme.Palette], submitAnswer func()) {
	readMsgs, digit := func() locales.Messages { return locales.In(ui.Current().Locale()) }, "0"
	if optCount < 9 {
		digit = fmt.Sprintf("%d", optCount+1)
	}
	ui.OnCleanup(func() { st.customFocused.Set(false) })
	ui.Box().Style(s.Width(s.Fill), s.Padding(0, 8, 0, 8)).Children(func() {
		ui.Row().Key(paneScopedKey(cp, "ask-custom-"+reqID)).Style(
			s.Width(s.Fill), s.Padding(5, 7), s.Gap(9), s.Align(s.Center), s.Dynamic(func() s.Attr { return askChoiceAttr(pal.Get(), st.customOn.Get()) }),
		).Children(func() {
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:        paneScopedKey(cp, "ask-other-lbl-"+reqID),
				Label:      func() string { return readMsgs().AskUserOtherLabel() },
				Tone:       primitive.ToneBare,
				ShrinkZero: true,
				OnClick:    func() { st.selectCustom(isMulti, true) },
				Children: func(_ primitive.InteractiveState) {
					ui.Row().Style(s.Gap(9), s.Align(s.Center)).Children(func() {
						renderAskKeycap(pal, digit, isMulti, st.customOn, 0)
						ui.Text(func() string { return readMsgs().AskUserOtherLabel() }).Style(s.FontSize(theme.FontControl), s.SingleLine(true), s.Dynamic(func() s.Attr {
							cur := pal.Get()
							if st.customOn.Get() {
								return s.Of(s.FontWeight(theme.WeightMedium), s.TextColor(cur.Ink))
							}
							return s.Of(s.FontWeight(theme.WeightRegular), s.TextColor(cur.InkMuted))
						}))
					})
				},
			})
			ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(22), s.Align(s.Center)).Children(func() {
				inp := ui.TextInputBase(st.customText).Placeholder(func() string { return readMsgs().AskUserCustomPlaceholder() }).OnTextKey(func(k ui.TextKey) bool {
					if k.Key == ui.KeyEnter && k.Mods == 0 {
						st.customText.Set(k.Text())
						submitAnswer()
						return true
					}
					if k.Key == ui.KeyEscape && k.Mods == 0 {
						st.focusTarget.Set("")
						return true
					}
					return false
				})
				inp.Key(paneScopedKey(cp, "ask-custom-in-"+reqID)).Style(s.Width(s.Fill), s.FontSize(theme.FontControl),
					theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.TextColor(cur.Ink), s.PlaceholderColor(cur.InkFaint)) }),
				).Ref(&st.customInput).FocusBind(st.focusTarget, "custom").ContextMenu(func(menu *ui.Menu) { menu.EditItems() }).OnFocus(func(focused bool) {
					st.customFocused.Set(focused)
					if focused && !st.customOn.Peek() {
						st.selectCustom(isMulti, false)
					}
				})
			})
		})
	})
}

func askCardDefaultOptionLabel(ap *statewf.AskUserPayload) string {
	if ap == nil {
		return ""
	}
	if ap.DefaultOptionIndex != nil {
		idx := *ap.DefaultOptionIndex
		if idx >= 0 && idx < len(ap.Options) {
			return strings.TrimSpace(ap.Options[idx].Label)
		}
	}
	for _, opt := range ap.Options {
		if opt.Recommended {
			if lbl := strings.TrimSpace(opt.Label); lbl != "" {
				return lbl
			}
		}
	}
	return ""
}

// clampApprovalCardScrollMaxH 按窗格挂载模式为审批卡与问答卡计算滚动区高度上限：
// 独立悬浮宿主（FloatingApprovalHost）直接依据底部 composer-dock 总高；
// 嵌入式子会话（!FloatingApprovalHost）的卡片位于 composer-dock 内部，必须改读不含自身的纯输入卡高度
// ComposerCardH，从数据流拓扑上彻底杜绝「卡片增高 → dockH 增高 → 上限骤降 → 卡片塌缩」自激震荡。
func clampApprovalCardScrollMaxH(winH float32, cp *state.ChatPane, ceiling float32, hasCustomRow bool) float32 {
	if cp != nil && cp.FloatingApprovalHost {
		return clampFloatingCardScrollMaxH(winH, cp.EnsureComposerDockH(), ceiling, hasCustomRow)
	}
	effH := winH
	var cardSig *ui.Signal[float32]
	if cp != nil {
		cardSig = cp.EnsureComposerCardH()
		if cp.StageH > 0 && (effH <= 0 || cp.StageH < effH) {
			effH = cp.StageH
		}
	}
	return clampFloatingCardScrollMaxHWithExtra(effH, cardSig, 28, ceiling, hasCustomRow)
}

// clampFloatingCardScrollMaxH 根据窗口高度与底部输入停靠区动态计算悬浮审批/问答卡滚动区上限，
// 防止较矮窗口下卡片顶部标题、倒计时与关闭按钮被顶出顶栏之外。
func clampFloatingCardScrollMaxH(winH float32, dockSig *ui.Signal[float32], ceiling float32, hasCustomRow bool) float32 {
	return clampFloatingCardScrollMaxHWithExtra(winH, dockSig, 0, ceiling, hasCustomRow)
}

func clampFloatingCardScrollMaxHWithExtra(winH float32, dockSig *ui.Signal[float32], extraDock float32, ceiling float32, hasCustomRow bool) float32 {
	if winH <= 0 {
		return ceiling
	}
	dockH := float32(116)
	if dockSig != nil {
		if measured := dockSig.Get(); measured > 0.5 {
			dockH = measured + extraDock
		}
	}
	// 预留顶栏（~44px）+ 卡片标题/底栏与安全边距；含自定义输入行时额外留出 42px。
	reserve := float32(210)
	if hasCustomRow {
		reserve += 42
	}
	avail := winH - dockH - reserve
	if avail >= ceiling {
		return ceiling
	}
	return max(float32(84), avail)
}

func (a *view) buildAskFooter(
	cp *state.ChatPane,
	reqID string,
	pa *state.PendingApproval,
	ap *statewf.AskUserPayload,
	st *askCardState,
	canSubmit ui.Reader[bool],
	pal ui.Reader[theme.Palette],
	submitAnswer func(),
) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(2, 12, 9, 16), s.Gap(8), s.Align(s.Center)).Children(func() {
		footerHintStyle := s.Of(
			s.FontSize(theme.FontLabel), s.LineHeight(1.35),
			s.TextColor(palFaint(pal)), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
		)
		if ap.AllowSkip && ap.DefaultOptionIndex != nil && *ap.DefaultOptionIndex >= 0 && *ap.DefaultOptionIndex < len(ap.Options) {
			defLbl := ap.Options[*ap.DefaultOptionIndex].Label
			ui.Text(func() string { return locales.AskUserSkipWithDefault(defLbl) }).Style(footerHintStyle)
		} else if defLbl := askCardDefaultOptionLabel(ap); defLbl != "" {
			ui.Text(func() string { return locales.AskUserTimeoutDefault(defLbl) }).Style(footerHintStyle)
		} else {
			ui.Text(locales.AskUserTimeoutAuto).Style(footerHintStyle)
		}
		if ap.AllowSkip {
			action.Button(action.ButtonSpec{Key: paneScopedKey(cp, "ask-skip-"+reqID),
				Label:      locales.AskUserSkipButton,
				Tone:       action.ToneGhost,
				Size:       action.SizeMD,
				Pill:       true,
				FontWeight: theme.WeightMedium,
				Disabled:   func() bool { return pa.Answering },
				OnClick: func() {
					if a.host.ResolveAskUser != nil {
						a.host.ResolveAskUser(reqID, statewf.AskUserReply{Skipped: true})
					}
				}})
		}
		action.Button(action.ButtonSpec{Key: paneScopedKey(cp, "ask-submit-"+reqID),
			TrailingIcon: icons.CornerDownLeft,
			IconSize:     12.5,
			Label: func() string {
				if st.customOn.Get() {
					return locales.AskUserSendButton()
				}
				return locales.AskUserSubmitButton()
			},
			Tone:       action.TonePrimary,
			Size:       action.SizeMD,
			Pill:       true,
			FontWeight: theme.WeightMedium,
			Disabled:   func() bool { return pa.Answering || !canSubmit.Get() },
			OnClick:    submitAnswer})
	})
}

func (a *view) registerAskCardShortcuts(reqID string, ap *statewf.AskUserPayload, st *askCardState, isMulti bool, submitAnswer func()) {
	keys := []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9}
	maxDigit := len(ap.Options)
	if ap.AllowCustomInput && maxDigit < len(keys) {
		maxDigit++
	}
	for idx := range min(maxDigit, len(keys)) {
		i := idx
		ui.Shortcut(0, keys[i], func() {
			if i < len(ap.Options) {
				st.toggleOption(i, isMulti)
			} else if ap.AllowCustomInput && i == len(ap.Options) {
				st.selectCustom(isMulti, false)
			}
		})
	}
	if ap.AllowCustomInput {
		ui.Shortcut(0, ui.Key0, func() { st.selectCustom(isMulti, false) })
	}
	ui.Shortcut(0, ui.KeyEscape, func() {
		if a.host.ResolveAskUser != nil {
			a.host.ResolveAskUser(reqID, statewf.AskUserReply{Skipped: ap.AllowSkip, Declined: !ap.AllowSkip})
		}
	})
	ui.Shortcut(0, ui.KeyEnter, submitAnswer)
}
