// native_child_session.go 实现按 (UISlotPanel/UISlotPage, NativeViewChildSession) 注册的通用宿主原生视图渲染器，
// 零 WebView 与零 PluginID 硬编码：支持多标签条、头栏徽章与动作、上下横幅、ModeChild 交互聊天复用、
// provider_native/readonly_detail 只读活动与产物卡片及空态交互，全部文案走 locales、配色全走 theme.Reader()。
package pluginui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/chat/transcript"
	"plume/internal/app/state"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

// ChildSessionEngineMeta 描述外部执行引擎面向 child_session 原生视图展示的动态名称与图标（零硬编码品牌）。
type ChildSessionEngineMeta struct {
	DisplayName string
	Icon        string
}

// ChildSessionNativeDeps 汇集 NativeViewChildSession（"child_session"）通用宿主原生视图渲染器所需的可选依赖。
type ChildSessionNativeDeps struct {
	App               *state.App
	TranscriptHost    *transcript.Host
	ResolveEngineMeta func(provider string) (ChildSessionEngineMeta, bool)
	BuildChildPane    func(nvCtx NativeViewContext, view pluginapi.ChildSessionViewState, opts transcript.ChildPaneOptions)
	OnDispatchAction  func(nvCtx NativeViewContext, actionID string, payload map[string]any)
}

// RegisterChildSessionNativeViews 向 Manager 注册 (UISlotPanel, NativeViewChildSession) 与
// (UISlotPage, NativeViewChildSession) 通用宿主原生视图渲染器（零 PluginID 硬编码、零 WebView 实例）。
func RegisterChildSessionNativeViews(mgr *Manager, deps ChildSessionNativeDeps) {
	if mgr == nil {
		return
	}
	var sharedPane *transcript.ChildPane
	if deps.BuildChildPane == nil && deps.App != nil {
		sharedPane = transcript.NewChildPane(deps.TranscriptHost)
	}
	renderer := func(nvCtx NativeViewContext) { renderNativeChildSession(nvCtx, deps, sharedPane) }
	mgr.RegisterNativeView(NativeViewKey{Slot: pluginapi.UISlotPanel, Kind: pluginapi.NativeViewChildSession}, renderer)
	mgr.RegisterNativeView(NativeViewKey{Slot: pluginapi.UISlotPage, Kind: pluginapi.NativeViewChildSession}, renderer)
}

type childSessionView struct {
	r         ui.Reader[theme.Palette]
	viewKey   string
	nvCtx     NativeViewContext
	deps      ChildSessionNativeDeps
	pane      *transcript.ChildPane
	stateMemo ui.Reader[pluginapi.ChildSessionViewState]
	scroll    *ui.ScrollState
}

func renderNativeChildSession(nvCtx NativeViewContext, deps ChildSessionNativeDeps, sharedPane *transcript.ChildPane) {
	viewKey := "native-child-" + sanitizeSurfaceSegment(nvCtx.SurfaceID)
	if pid := strings.TrimSpace(nvCtx.PaneID); pid != "" {
		viewKey = sanitizeSurfaceSegment(pid) + "-" + viewKey
	}
	payloadSeq := ui.NewSignal(uint64(0))
	if nvCtx.Manager != nil {
		mgr, sid := nvCtx.Manager, nvCtx.SurfaceID
		payloadSeq = ui.NewSignal(mgr.NativeViewPayloadSeq(sid))
		ui.OnCleanup(mgr.watchUI(ui.Current(), func() {
			// 仅当当前表面实时载荷序号递增时推进本地信号，零分配跳过无关视图推送。
			if seq := mgr.NativeViewPayloadSeq(sid); seq != 0 && seq != payloadSeq.Peek() {
				payloadSeq.Set(seq)
			}
		}))
	}
	v := &childSessionView{
		r: theme.Reader(), viewKey: viewKey, nvCtx: nvCtx, deps: deps, pane: sharedPane, scroll: ui.NewScrollState(),
		stateMemo: ui.NewMemoFunc(func() pluginapi.ChildSessionViewState {
			_ = payloadSeq.Get()
			return resolveChildSessionViewState(nvCtx)
		}, func(a, b pluginapi.ChildSessionViewState) bool { return reflect.DeepEqual(a, b) }),
	}
	rootAttrs := []s.Attr{s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip), s.Background(v.color(func(cur theme.Palette) s.Color { return cur.Shell }))}
	if nvCtx.Width > 0 {
		rootAttrs = append(rootAttrs, s.Width(nvCtx.Width))
	}
	if nvCtx.Height > 0 {
		rootAttrs = append(rootAttrs, s.Height(nvCtx.Height))
	}
	ui.Column().Key(viewKey).Style(rootAttrs...).Children(func() {
		v.buildTabBar()
		v.buildHeader()
		v.buildDynamicBanners(viewKey+"-top-banners", false)
		v.buildBody()
	})
}

func (v *childSessionView) color(pick func(theme.Palette) s.Color) func() s.Color {
	return theme.ColorOf(v.r, pick)
}
func (v *childSessionView) icon(ic *ui.SVG, sz float32, pick func(theme.Palette) s.Color) {
	ui.Icon(ic).Style(s.Width(sz), s.Height(sz), s.NoShrink(true), s.TextColor(v.color(pick)))
}
func (v *childSessionView) dot(key string, pick func(theme.Palette) s.Color) {
	ui.Box().Key(key).Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Background(v.color(pick)))
}
func (v *childSessionView) onStateSig(sigFn func(pluginapi.ChildSessionViewState) string, render func(pluginapi.ChildSessionViewState)) {
	ui.DynamicOn(func() string { return sigFn(v.stateMemo.Get()) }, func(sig string) {
		if sig != "" {
			render(v.stateMemo.Peek())
		}
	})
}
func (v *childSessionView) cardSurface(smallRadius bool, bg, border func(theme.Palette) s.Color) s.Attr {
	return theme.StyleOf(v.r, func(cur theme.Palette) s.Attr {
		rad := cur.RCard
		if smallRadius {
			rad = cur.RSM
		}
		return s.Of(s.Radius(rad), s.Background(bg(cur)), s.BorderColor(border(cur)))
	})
}
func (v *childSessionView) payload(st pluginapi.ChildSessionViewState, tab *pluginapi.ChildSessionTabItem) map[string]any {
	out := map[string]any{
		"surfaceId": v.nvCtx.SurfaceID, "tabId": st.ActiveTabID,
		"sessionId": st.SessionID, "taskId": st.TaskID, "parentSessionId": st.ParentSessionID,
	}
	if tab != nil {
		out["tabId"], out["sessionId"], out["taskId"] = tab.ID, tab.SessionID, tab.TaskID
	}
	return out
}
func (v *childSessionView) dispatch(actionID string, payload map[string]any) {
	actID := strings.TrimSpace(actionID)
	if actID == "" {
		return
	}
	if v.deps.OnDispatchAction != nil {
		v.deps.OnDispatchAction(v.nvCtx, actID, payload)
		return
	}
	if v.nvCtx.Manager == nil || !v.nvCtx.Manager.HasRuntime() {
		return
	}
	sid, _ := payload["sessionId"].(string)
	sid = firstNonEmptyStr(sid, v.nvCtx.SessionID)
	v.nvCtx.Manager.InvokeStaticSlot(v.nvCtx.PluginID, v.nvCtx.DisplayName, firstNonEmptyStr(v.nvCtx.SlotID, string(v.nvCtx.Slot)), v.nvCtx.Slot, actID, sid, payload)
}

func (v *childSessionView) buildTabBar() {
	v.onStateSig(func(st pluginapi.ChildSessionViewState) string {
		if len(st.Tabs) == 0 && !st.AllowAddTab {
			return ""
		}
		return childJSONSig([]any{st.ActiveTabID, st.AllowAddTab, st.AddTabActionID, st.SelectTabActionID, st.CloseTabActionID, st.Tabs})
	}, func(st pluginapi.ChildSessionViewState) {
		ui.Row().Key(v.viewKey+"-tabs").Style(
			s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Padding(theme.Space4, theme.Space8),
			s.Gap(theme.Space4), s.BorderWidth(0, 0, 1, 0), s.Overflow(s.Clip), s.BorderColor(v.color(palLineSoft)),
		).Children(func() {
			for idx, item := range st.Tabs {
				tab := item
				tabKey := fmt.Sprintf("%s-tab-%d-%s", v.viewKey, idx, sanitizeSurfaceSegment(tab.ID))
				v.buildTabChip(tabKey, st, tab, tab.ID != "" && tab.ID == st.ActiveTabID)
			}
			if st.AllowAddTab {
				childMiniIconBtn(v.viewKey+"-tab-add", icons.Plus, locales.PanelAddLabel, theme.HeightXS, 13, nil, func() {
					cur := v.stateMemo.Peek()
					v.dispatch(firstNonEmptyStr(cur.AddTabActionID, "child_session.add_tab"), v.payload(cur, nil))
				})
			}
		})
	})
}
func (v *childSessionView) buildTabChip(tabKey string, st pluginapi.ChildSessionViewState, tab pluginapi.ChildSessionTabItem, active bool) {
	tone, txtColor := primitive.ToneGhost, palMuted
	if active {
		tone, txtColor = primitive.ToneSubtle, palInk
	}
	title := firstNonEmptyStr(tab.Title, tab.ID)
	ui.Row().Key(tabKey+"-wrap").Style(s.Align(s.Center), s.Gap(theme.Space2), s.NoShrink(true)).Children(func() {
		primitive.ClickableBox(primitive.ClickableBoxSpec{
			Key: tabKey, Label: func() string { return title }, Tone: tone, Radius: primitive.RadiusSM,
			MinHeight: theme.HeightXS, Padding: s.Padding(theme.Space2, theme.Space8), Align: s.Center,
			OnClick: func() {
				v.dispatch(firstNonEmptyStr(st.SelectTabActionID, "child_session.select_tab"), v.payload(st, &tab))
			},
			Children: func(_ primitive.InteractiveState) {
				ui.Row().Style(s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
					if tab.State != "" || tab.Tone != "" || tab.WaitingApproval {
						v.dot(tabKey+"-dot", func(cur theme.Palette) s.Color { return childTabDotColor(cur, tab) })
					}
					if ic := resolveActionIcon(tab.Icon); ic != nil {
						v.icon(ic, 12, palMuted)
					}
					ui.Text(title).Style(s.FontSize(theme.FontCaption), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(150), s.TextColor(v.color(txtColor)))
					if tab.Unread {
						v.dot(tabKey+"-unread", func(cur theme.Palette) s.Color { return cur.Accent })
					}
				})
			},
		})
		if tab.Closable {
			childMiniIconBtn(tabKey+"-close", icons.Close, func() string { return locales.PanelCloseTabLabel(title) }, 20, 11, nil, func() {
				v.dispatch(firstNonEmptyStr(st.CloseTabActionID, "child_session.close_tab"), v.payload(st, &tab))
			})
		}
	})
}
func (v *childSessionView) buildHeader() {
	v.onStateSig(func(st pluginapi.ChildSessionViewState) string {
		if isChildSessionEmpty(st) || (strings.TrimSpace(st.Title) == "" && strings.TrimSpace(st.Subtitle) == "" &&
			st.State == "" && strings.TrimSpace(st.Provider) == "" && len(st.Badges) == 0 && len(st.HeaderActions) == 0) {
			return ""
		}
		return childJSONSig([]any{st.Title, st.Subtitle, st.Icon, st.Provider, st.State, st.Badges, st.HeaderActions})
	}, func(st pluginapi.ChildSessionViewState) {
		engMeta := resolveChildEngineMeta(v.deps, st.Provider)
		hdrIcon := resolveActionIcon(firstNonEmptyStr(st.Icon, engMeta.Icon, v.nvCtx.Icon))
		if hdrIcon == nil {
			hdrIcon = resolveSlotIcon(firstNonEmptyStr(st.Icon, v.nvCtx.Icon))
		}
		subtitle := firstNonEmptyStr(st.Subtitle, engMeta.DisplayName)
		ui.Row().Key(v.viewKey+"-hdr").Style(
			s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Padding(theme.Space8, theme.Space10),
			s.Gap(theme.Space8), s.BorderWidth(0, 0, 1, 0), s.BorderColor(v.color(palLineSoft)),
		).Children(func() {
			ui.Box().Style(s.Width(24), s.Height(24), s.BorderWidth(1), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				v.cardSurface(true, func(cur theme.Palette) s.Color { return cur.Elevated }, palLineSoft)).Children(func() { v.icon(hdrIcon, 13, palMuted) })
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
					if title := strings.TrimSpace(st.Title); title != "" {
						ui.Text(title).Key(v.viewKey+"-hdr-title").Style(s.FontSize(theme.FontSmall), s.FontWeight(theme.WeightSemibold),
							s.TextColor(v.color(palInk)), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
					}
					if st.State != "" {
						stVal := st.State
						childMicroBadge(v.viewKey+"-hdr-state", func() string { return childTaskStateLabel(stVal) }, childTaskStateMap[stVal].tone)
					}
					for idx, b := range st.Badges {
						if lbl := strings.TrimSpace(b.Label); lbl != "" {
							txt := lbl
							childMicroBadge(fmt.Sprintf("%s-hdr-badge-%d", v.viewKey, idx), func() string { return txt }, parseSummaryBadgeTone(b.Tone))
						}
					}
				})
				if subtitle != "" {
					ui.Text(subtitle).Key(v.viewKey+"-hdr-sub").Style(s.FontSize(theme.FontLabel), s.SingleLine(true), s.Ellipsis("…"), s.TextColor(v.color(palFaint)))
				}
			})
			for idx, act := range st.HeaderActions {
				v.buildAction(fmt.Sprintf("%s-hdr-act-%d", v.viewKey, idx), st, act, "")
			}
		})
	})
}

func (v *childSessionView) buildDynamicBanners(keyPrefix string, aboveComposer bool) {
	v.onStateSig(func(st pluginapi.ChildSessionViewState) string {
		list := st.TopBanners
		if aboveComposer {
			list = st.AboveComposerBanners
		}
		if len(list) == 0 {
			return ""
		}
		return childJSONSig(list)
	}, func(st pluginapi.ChildSessionViewState) {
		list := st.TopBanners
		if aboveComposer {
			list = st.AboveComposerBanners
		}
		ui.Column().Key(keyPrefix).Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(theme.Space6, theme.Space10), s.Gap(theme.Space6)).Children(func() {
			for idx, item := range list {
				b, bTone := item, parseSummaryBadgeTone(item.Tone)
				bKey, borderFn := fmt.Sprintf("%s-%d-%s", keyPrefix, idx, sanitizeSurfaceSegment(b.ID)), palLineSoft
				if bTone != display.BadgeNeutral {
					borderFn = func(cur theme.Palette) s.Color { return summaryToneColor(cur, bTone).Alpha(0.55) }
				}
				ui.Row().Key(bKey).Style(s.Width(s.Fill), s.BorderWidth(1), s.Align(s.Center), s.Padding(theme.Space6, theme.Space8), s.Gap(theme.Space8),
					v.cardSurface(true, palCard, borderFn)).Children(func() {
					if ic := resolveActionIcon(b.Icon); ic != nil {
						v.icon(ic, 13, func(cur theme.Palette) s.Color { return summaryToneColor(cur, bTone) })
					}
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						if title := strings.TrimSpace(b.Title); title != "" {
							ui.Text(title).Style(s.FontSize(theme.FontCaption), s.FontWeight(theme.WeightMedium), s.TextColor(v.color(palInk)))
						}
						if txt := strings.TrimSpace(b.Text); txt != "" {
							ui.Text(txt).Style(s.FontSize(theme.FontLabel), s.LineHeight(1.4), s.TextColor(v.color(palMuted)))
						}
					})
					for aIdx, act := range b.Actions {
						v.buildAction(fmt.Sprintf("%s-act-%d", bKey, aIdx), st, act, b.ID)
					}
					if disID := strings.TrimSpace(b.DismissID); disID != "" {
						childMiniIconBtn(bKey+"-dismiss", icons.Close, locales.CommonDismissToast, 20, 11, nil, func() {
							p := v.payload(st, nil)
							p["bannerId"], p["dismissId"] = b.ID, disID
							v.dispatch(disID, p)
						})
					}
				})
			}
		})
	})
}

func (v *childSessionView) buildBody() {
	v.onStateSig(func(st pluginapi.ChildSessionViewState) string {
		if isChildSessionEmpty(st) {
			return "empty"
		}
		return childJSONSig([]any{
			isChildSessionReadOnlyDetail(st), firstNonEmptyStr(st.PaneID, v.nvCtx.PaneID, v.viewKey),
			strings.TrimSpace(st.SessionID), st.ReadOnly, st.SteerMode, st.ComposerDisabled,
			st.ReadOnlyModelBadge, st.Popout, st.ClaimApprovals, st.Placeholder,
		})
	}, func(st pluginapi.ChildSessionViewState) {
		if isChildSessionEmpty(st) {
			v.buildEmpty(v.viewKey + "-empty")
			return
		}
		if isChildSessionReadOnlyDetail(st) {
			v.buildReadOnlyDetail(v.viewKey + "-detail")
			return
		}
		paneID := firstNonEmptyStr(st.PaneID, v.nvCtx.PaneID, v.viewKey)
		opts := transcript.ChildPaneOptions{
			PaneID: paneID, SessionID: strings.TrimSpace(st.SessionID), Width: v.nvCtx.Width,
			ReadOnly: st.ReadOnly, SteerMode: st.SteerMode, ComposerDisabled: st.ComposerDisabled,
			ReadOnlyModelBadge: st.ReadOnlyModelBadge, ModelBadgeTip: st.ModelBadgeTip, Popout: st.Popout,
			Placeholder: st.Placeholder, ClaimApprovals: st.ClaimApprovals,
			AboveComposerSlot: func() { v.buildDynamicBanners(v.viewKey+"-above-composer", true) },
		}
		if st.EmptyTitle != "" || st.EmptyDescription != "" || len(st.EmptyActions) > 0 {
			opts.EmptySlot = func() { v.buildEmpty(v.viewKey + "-pane-empty") }
		}
		if v.deps.BuildChildPane != nil {
			v.deps.BuildChildPane(v.nvCtx, st, opts)
		} else if v.pane != nil && v.deps.App != nil {
			ui.OnCleanup(func() { v.pane.Release(paneID) })
			v.pane.Build(v.deps.App, opts)
		} else {
			ui.Column().Key(v.viewKey+"-fallback-chat").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
				if opts.EmptySlot != nil {
					opts.EmptySlot()
				}
				opts.AboveComposerSlot()
			})
		}
	})
}

func (v *childSessionView) buildEmpty(key string) {
	feedback.EmptyState(feedback.EmptySpec{
		Key: key, Icon: resolveSlotIcon(firstNonEmptyStr(v.stateMemo.Peek().Icon, v.nvCtx.Icon)),
		Title: func() string {
			return firstNonEmptyStr(v.stateMemo.Get().EmptyTitle, v.nvCtx.Title, locales.PanelTasksTitle())
		},
		Subtitle: func() string { return firstNonEmptyStr(v.stateMemo.Get().EmptyDescription, locales.PanelTasksDesc()) },
		Actions: func() {
			v.onStateSig(func(cur pluginapi.ChildSessionViewState) string {
				if len(cur.EmptyActions) == 0 {
					return ""
				}
				return childJSONSig(cur.EmptyActions)
			}, func(cur pluginapi.ChildSessionViewState) {
				ui.Row().Key(key+"-acts").Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(theme.Space8), s.Wrap(true)).Children(func() {
					for idx, act := range cur.EmptyActions {
						v.buildAction(fmt.Sprintf("%s-act-%d", key, idx), cur, act, "")
					}
				})
			})
		},
	})
}

func (v *childSessionView) buildReadOnlyDetail(key string) {
	ui.Column().Key(key).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		layout.NativeScroll(key+"-scroll", v.scroll, layout.NativeScrollOptions{}, func() {
			v.onStateSig(func(st pluginapi.ChildSessionViewState) string {
				return childJSONSig([]any{st.Title, st.State, st.Provider, st.Prompt, st.CurrentActivity, st.ResultText, st.ErrorText, st.ActivityLog, st.YieldWarnings, string(st.Yielded)})
			}, func(st pluginapi.ChildSessionViewState) {
				engMeta := resolveChildEngineMeta(v.deps, st.Provider)
				ui.Column().Key(key+"-content").Style(s.Width(s.Fill), s.Padding(theme.Space12, theme.Space12), s.Gap(theme.Space10)).Children(func() {
					if prompt := strings.TrimSpace(st.Prompt); prompt != "" {
						v.buildDetailCard(key+"-prompt", icons.CornerRightDown, st.Title, locales.PanelTasksTitle, palLineSoft, func() {
							v.detailText(key+"-prompt-txt", prompt, false, palInk)
						})
					}
					if st.State.IsActive() || len(st.ActivityLog) > 0 || strings.TrimSpace(st.CurrentActivity) != "" || strings.TrimSpace(st.Provider) != "" {
						actIcon := resolveActionIcon(engMeta.Icon)
						if actIcon == nil {
							actIcon = icons.ListTodo
						}
						v.buildDetailCard(key+"-activity", actIcon, engMeta.DisplayName, locales.PanelTasksTitle, palLineSoft, func() {
							curAct := strings.TrimSpace(st.CurrentActivity)
							if len(st.ActivityLog) == 0 && curAct == "" && st.State.IsActive() {
								ui.Text(locales.CommonLoading).Style(s.FontSize(theme.FontLabel), s.TextColor(v.color(palMuted)))
								return
							}
							for idx, line := range st.ActivityLog {
								v.detailText(fmt.Sprintf("%s-log-%d", key, idx), line, true, palMuted)
							}
							if curAct != "" && (len(st.ActivityLog) == 0 || strings.TrimSpace(st.ActivityLog[len(st.ActivityLog)-1]) != curAct) {
								v.detailText(key+"-cur-act", curAct, true, palInk)
							}
						})
					}
					if strings.TrimSpace(st.ResultText) != "" || len(bytes.TrimSpace(st.Yielded)) > 0 || len(st.YieldWarnings) > 0 {
						v.buildDetailCard(key+"-result", icons.CheckCircle, "", locales.ContextOutput, palLineSoft, func() {
							if res := strings.TrimSpace(st.ResultText); res != "" {
								v.detailText(key+"-res-text", res, false, palInk)
							}
							if pretty := formatYieldedJSON(st.Yielded); pretty != "" {
								v.detailText(key+"-yielded", pretty, true, palMuted)
							}
							for wIdx, warn := range st.YieldWarnings {
								v.detailText(fmt.Sprintf("%s-warn-%d", key, wIdx), "• "+warn, false, func(cur theme.Palette) s.Color { return cur.Warning })
							}
						})
					}
					if errTxt := strings.TrimSpace(st.ErrorText); errTxt != "" {
						danger := func(cur theme.Palette) s.Color { return cur.Danger }
						v.buildDetailCard(key+"-err", icons.TriangleAlert, "", locales.NotifyStatusFailed, danger, func() {
							v.detailText(key+"-err-txt", errTxt, false, danger)
						})
					}
				})
			})
		})
		v.buildDynamicBanners(key+"-footer-banners", true)
	})
}

func (v *childSessionView) buildDetailCard(key string, ic *ui.SVG, title string, fallback func() string, border func(theme.Palette) s.Color, body func()) {
	ui.Column().Key(key).Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Padding(theme.Space8, theme.Space12),
		s.Gap(theme.Space6), v.cardSurface(false, palCard, border),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space6)).Children(func() {
			if ic != nil {
				v.icon(ic, 13, palFaint)
			}
			hs := []s.Attr{s.FontSize(theme.FontLabel), s.FontWeight(theme.WeightMedium), s.SingleLine(true), s.TextColor(v.color(palFaint))}
			if t := strings.TrimSpace(title); t != "" {
				ui.Text(t).Style(hs...)
			} else {
				ui.Text(fallback).Style(hs...)
			}
		})
		body()
	})
}

func (v *childSessionView) detailText(key, text string, mono bool, pick func(theme.Palette) s.Color) {
	attrs := []s.Attr{s.FontSize(theme.FontCaption), s.LineHeight(1.45), s.TextColor(v.color(pick))}
	if mono {
		attrs = append(attrs, s.Font("monospace"), s.FontSize(theme.FontLabel))
	}
	ui.Text(text).Key(key).Style(attrs...).Selectable()
}

func (v *childSessionView) buildAction(btnKey string, st pluginapi.ChildSessionViewState, act pluginapi.ChildSessionAction, bannerID string) {
	actID := strings.TrimSpace(act.ID)
	if actID == "" {
		return
	}
	onClick := func() {
		p := v.payload(st, nil)
		p["actionId"] = actID
		if bannerID != "" {
			p["bannerId"] = bannerID
		}
		v.dispatch(actID, p)
	}
	var disabledFn func() bool
	if act.Disabled {
		disabledFn = func() bool { return true }
	}
	ic := resolveActionIcon(act.Icon)
	if lbl := strings.TrimSpace(act.Label); lbl != "" {
		var tipFn func() string
		if t := strings.TrimSpace(act.Tooltip); t != "" {
			tipFn = func() string { return t }
		}
		action.Button(action.ButtonSpec{
			Key: btnKey, Label: func() string { return lbl }, Tooltip: tipFn, Icon: ic,
			Tone: childActionButtonTone(act), Size: action.SizeSM, Disabled: disabledFn, OnClick: onClick,
		})
	} else if ic != nil {
		tip := firstNonEmptyStr(act.Tooltip, actID)
		childMiniIconBtn(btnKey, ic, func() string { return tip }, theme.HeightXS, 13, disabledFn, onClick)
	}
}

func childMicroBadge(key string, text func() string, tone display.BadgeTone) {
	display.Badge(display.BadgeSpec{Key: key, Text: text, Tone: tone, FontSize: theme.FontMicro})
}
func childMiniIconBtn(key string, ic *ui.SVG, label func() string, size, iconSize float32, disabled func() bool, onClick func()) {
	action.IconButton(action.IconSpec{Key: key, Icon: ic, Label: label, Tooltip: label, Size: size, IconSize: iconSize, ShrinkZero: true, Disabled: disabled, OnClick: onClick})
}
func resolveChildSessionViewState(nvCtx NativeViewContext) pluginapi.ChildSessionViewState {
	var live json.RawMessage
	if nvCtx.Manager != nil {
		live, _, _ = nvCtx.Manager.NativeViewPayload(nvCtx.SurfaceID)
	}
	var st pluginapi.ChildSessionViewState
	fromPayload := false
	for _, raw := range [3]json.RawMessage{live, nvCtx.InitialContext, nvCtx.Details} {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var env map[string]json.RawMessage
		if json.Unmarshal(trimmed, &env) == nil {
			for _, k := range [2]string{"childSession", "state"} {
				if sub := bytes.TrimSpace(env[k]); len(sub) > 0 && sub[0] == '{' && json.Unmarshal(sub, &st) == nil {
					fromPayload = true
					break
				}
			}
		}
		if fromPayload || json.Unmarshal(trimmed, &st) == nil {
			fromPayload = true
			break
		}
	}
	if !fromPayload && st.SessionID == "" {
		st.SessionID = strings.TrimSpace(nvCtx.SessionID)
	}
	if len(st.Tabs) > 0 && st.ActiveTabID == "" {
		st.ActiveTabID = st.Tabs[0].ID
	}
	explicitReadOnly := strings.EqualFold(strings.TrimSpace(st.Mode), pluginapi.ChildSessionModeReadOnlyDetail) ||
		st.Origin == pluginapi.CollabTaskOriginProviderNative
	for _, tab := range st.Tabs {
		if st.ActiveTabID != "" && tab.ID == st.ActiveTabID {
			if st.SessionID == "" && !explicitReadOnly {
				st.SessionID = strings.TrimSpace(tab.SessionID)
			}
			st.Title = firstNonEmptyStr(st.Title, tab.Title)
			if st.State == "" {
				st.State = tab.State
			}
			break
		}
	}
	if !isChildSessionEmpty(st) {
		st.Title = firstNonEmptyStr(st.Title, nvCtx.Title, nvCtx.DisplayName)
	}
	return st
}
func isChildSessionReadOnlyDetail(st pluginapi.ChildSessionViewState) bool {
	return strings.EqualFold(strings.TrimSpace(st.Mode), pluginapi.ChildSessionModeReadOnlyDetail) ||
		st.Origin == pluginapi.CollabTaskOriginProviderNative || (strings.TrimSpace(st.SessionID) == "" && !isChildSessionEmpty(st))
}
func isChildSessionEmpty(st pluginapi.ChildSessionViewState) bool {
	return strings.TrimSpace(st.SessionID) == "" && strings.TrimSpace(st.TaskID) == "" && len(st.Tabs) == 0 &&
		strings.TrimSpace(st.Prompt) == "" && strings.TrimSpace(st.CurrentActivity) == "" && len(st.ActivityLog) == 0 &&
		strings.TrimSpace(st.ResultText) == "" && strings.TrimSpace(st.ErrorText) == "" &&
		len(bytes.TrimSpace(st.Yielded)) == 0 && len(st.YieldWarnings) == 0
}
func resolveChildEngineMeta(deps ChildSessionNativeDeps, provider string) ChildSessionEngineMeta {
	raw := strings.TrimSpace(provider)
	if raw == "" {
		return ChildSessionEngineMeta{}
	}
	var meta ChildSessionEngineMeta
	if deps.ResolveEngineMeta != nil {
		meta, _ = deps.ResolveEngineMeta(raw)
	}
	if strings.TrimSpace(meta.DisplayName) == "" {
		parts := strings.Fields(strings.NewReplacer("-", " ", "_", " ", "/", " ").Replace(raw))
		for i, p := range parts {
			runes := []rune(p)
			parts[i] = strings.ToUpper(string(runes[:1])) + string(runes[1:])
		}
		meta.DisplayName = strings.Join(parts, " ")
	}
	return meta
}

var childTaskStateMap = map[pluginapi.CollabTaskState]struct {
	label func() string
	tone  display.BadgeTone
}{
	pluginapi.CollabTaskStateQueued:  {locales.ChatPaused, display.BadgeWarning},
	pluginapi.CollabTaskStateRunning: {locales.NotifyStatusRunning, display.BadgeInfo},
	pluginapi.CollabTaskStateDone:    {locales.CommonDone, display.BadgeSuccess},
	pluginapi.CollabTaskStateFailed:  {locales.NotifyStatusFailed, display.BadgeDanger},
	pluginapi.CollabTaskStateStopped: {locales.SessionExportStopped, display.BadgeNeutral},
}
var childActionTones = map[string]action.ButtonTone{"primary": action.TonePrimary, "accent": action.TonePrimary, "danger": action.ToneDanger, "error": action.ToneDanger}

func childTaskStateLabel(st pluginapi.CollabTaskState) string {
	if meta, ok := childTaskStateMap[st]; ok && meta.label != nil {
		return meta.label()
	}
	return string(st)
}
func childTabDotColor(cur theme.Palette, tab pluginapi.ChildSessionTabItem) s.Color {
	if tab.WaitingApproval {
		return cur.Warning
	}
	if strings.TrimSpace(tab.Tone) != "" {
		return summaryToneColor(cur, parseSummaryBadgeTone(tab.Tone))
	}
	return summaryToneColor(cur, childTaskStateMap[tab.State].tone)
}
func childActionButtonTone(act pluginapi.ChildSessionAction) action.ButtonTone {
	if tone, ok := childActionTones[strings.ToLower(strings.TrimSpace(act.Tone))]; ok {
		return tone
	}
	if act.Active {
		return action.ToneSecondary
	}
	return action.ToneOutline
}
func formatYieldedJSON(raw json.RawMessage) string {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 {
		var buf bytes.Buffer
		if json.Indent(&buf, trimmed, "", "  ") == nil {
			return buf.String()
		}
		return string(trimmed)
	}
	return ""
}
func childJSONSig(val any) string {
	raw, _ := json.Marshal(val)
	return string(raw)
}
func palInk(p theme.Palette) s.Color      { return p.Ink }
func palMuted(p theme.Palette) s.Color    { return p.InkMuted }
func palFaint(p theme.Palette) s.Color    { return p.InkFaint }
func palLineSoft(p theme.Palette) s.Color { return p.LineSoft }
func palCard(p theme.Palette) s.Color     { return p.Card }
