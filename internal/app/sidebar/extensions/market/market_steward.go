// market_steward.go 实现插件详情页 Steward 独占代管区块、权限判定、「试试这样问」快捷提示词及安全本地 README 渲染。
package market

import (
	"fmt"
	"os"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	stateext "plume/internal/app/state/extensions"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/feedback"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

type stewardViewSnap struct {
	holder      string
	statusTone  display.BadgeTone
	installed   bool
	isCurrent   bool
	otherActive bool
	disabled    bool
}

func buildDetailStewardSection(st *stateext.HubState, sig *HubSignals, entry coremarket.Entry, installedFn func() bool, cb DetailCallbacks) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.InkMuted })
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.InkFaint })
	warnCol := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.Warning })

	snapMemo := ui.NewMemo(func() stewardViewSnap {
		_ = sig.Rev.Get()
		installed := installedFn != nil && installedFn()
		activeID := ""
		if cb.StewardActivePluginID != nil {
			activeID = cb.StewardActivePluginID()
		}
		displayName := ""
		if cb.StewardDisplayName != nil {
			displayName = cb.StewardDisplayName()
		}
		isCurrent := activeID != "" && activeID == entry.ID
		otherActive := activeID != "" && !isCurrent
		holder := ""
		statusTone := display.BadgeNeutral
		if isCurrent {
			statusTone = display.BadgeWarning
		} else if otherActive {
			holder = displayName
			if holder == "" {
				holder = activeID
			}
			statusTone = display.BadgeInfo
		}
		disabled := (!installed && !isCurrent) || (!isCurrent && cb.OnClaimSteward == nil) || (isCurrent && cb.OnStopSteward == nil)
		return stewardViewSnap{
			holder:      holder,
			statusTone:  statusTone,
			installed:   installed,
			isCurrent:   isCurrent,
			otherActive: otherActive,
			disabled:    disabled,
		}
	})

	ui.Row().Key("market-detail-steward").Style(
		style.Width(style.Fill), style.Padding(theme.Space12, theme.Space16), style.Gap(theme.Space12),
		style.BorderWidth(1), style.Align(style.Center),
		theme.StyleOf(r, func(cur theme.Palette) style.Attr {
			return style.Of(style.Radius(cur.RCard), style.Background(cur.Card), style.BorderColor(cur.LineSoft))
		}),
	).Children(func() {
		ui.Icon(icons.ShieldAlert).Style(style.Width(18), style.Height(18), style.TextColor(warnCol), style.NoShrink(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(theme.Space4)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Align(style.Center), style.Gap(theme.Space6)).Children(func() {
				ui.Text(locales.ExtStewardSectionTitle).Style(style.FontSize(marketFontLabel), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(ink))
				ui.DynamicOn(func() display.BadgeTone {
					return snapMemo.Get().statusTone
				}, func(tone display.BadgeTone) {
					display.Badge(display.BadgeSpec{
						Key: "market-detail-steward-status",
						Text: func() string {
							s := snapMemo.Get()
							if s.isCurrent {
								return locales.ExtStewardStatusCurrent()
							}
							if s.otherActive {
								return locales.ExtStewardStatusHeldBy(s.holder)
							}
							return locales.ExtStewardStatusOff()
						},
						Tone: tone,
						Dot:  true,
					})
				})
			})
			ui.Text(locales.ExtStewardSecurityNotice).
				Style(style.FontSize(theme.FontCaption), style.LineHeight(1.45), style.TextColor(inkMuted))
			ui.Show(func() bool {
				s := snapMemo.Get()
				return !s.installed && !s.isCurrent
			}, func() {
				ui.Text(locales.ExtStewardInstallFirstHint).Style(style.FontSize(theme.FontCaption), style.TextColor(inkFaint))
			})
		})
		buildStewardSwitch(
			"market-detail-steward-switch",
			func() string {
				if snapMemo.Get().isCurrent {
					return locales.ExtStewardStopLabel()
				}
				return locales.ExtStewardStartLabel()
			},
			func() bool { return snapMemo.Get().isCurrent },
			func() bool { return snapMemo.Get().disabled },
			func() {
				cur := snapMemo.Peek()
				if cur.disabled {
					return
				}
				if cur.isCurrent {
					if cb.OnStopSteward != nil {
						cb.OnStopSteward()
						st.ActionError = ""
						st.ActionNotice = locales.In(locales.ActiveLocale()).ExtStewardStoppedNotice()
						sig.SyncFromState()
					}
					return
				}
				st.OpenStewardConfirm(entry.ID, entry.Name)
				sig.SyncFromState()
			},
		)
	})
}

func buildStewardSwitch(key string, labelFn func() string, checkedFn, disabledFn func() bool, onToggle func()) {
	r := theme.Reader()
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:          key,
		Label:        labelFn,
		Tone:         primitive.ToneBare,
		CustomRadius: 11,
		Width:        38,
		Height:       22,
		Padding:      style.Padding(3),
		Disabled:     disabledFn,
		ExtraStyle: []style.Attr{
			theme.StyleOf(r, func(cur theme.Palette) style.Attr {
				checked := checkedFn()
				disabled := disabledFn()
				bg := cur.Line
				if checked {
					bg = cur.Warning
				}
				parts := []style.Attr{style.Background(bg), theme.HoverAttr(cur.Animating)}
				if !disabled {
					parts = append(parts, style.Hover(style.Background(bg.Alpha(0.86))))
				} else {
					parts = append(parts, style.Opacity(0.42))
				}
				return style.Of(parts...)
			}),
		},
		OnClick: onToggle,
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(
				style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center),
				style.Dynamic(func() style.Attr {
					if checkedFn() {
						return style.Justify(style.End)
					}
					return style.Justify(style.Start)
				}),
			).Children(func() {
				ui.Box().Style(
					style.Width(16), style.Height(16), style.Radius(8),
					style.Background(theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.Shell })),
				)
			})
		},
	})
}

// BuildStewardConfirmDialog 渲染开启 Steward 独占代管前的二次确认弹窗，强制告知安全边界。
func BuildStewardConfirmDialog(st *stateext.HubState, onClaim func(pluginID string) error) {
	if st == nil {
		return
	}
	r := theme.Reader()
	sig, _ := AcquireHubSignals(st)
	type stewardConfirmKey struct {
		pid  string
		lang string
	}
	ui.Show(func() bool { return strings.TrimSpace(sig.StewardConfirmID.Get()) != "" }, func() {
		ui.DynamicOn(func() stewardConfirmKey {
			return stewardConfirmKey{
				pid:  strings.TrimSpace(sig.StewardConfirmID.Get()),
				lang: locales.ActiveLocale(),
			}
		}, func(ck stewardConfirmKey) {
			if ck.pid == "" {
				return
			}
			pid := ck.pid
			name := st.StewardConfirmName
			if name == "" {
				name = pid
			}
			msgs := locales.In(ck.lang)
			overlay.ConfirmDialog(overlay.ConfirmDialogSpec{
				BackdropKey:  "market-steward-confirm-backdrop",
				DialogKey:    "market-steward-confirm-dialog",
				Label:        msgs.ExtStewardConfirmAria(),
				Width:        460,
				Icon:         icons.ShieldAlert,
				IconColor:    r.Peek().Warning,
				Title:        msgs.ExtStewardConfirmTitle(name),
				Detail:       msgs.ExtStewardConfirmDetail(),
				CancelKey:    "market-steward-confirm-cancel",
				CancelLabel:  locales.ExtCancel,
				ConfirmKey:   "market-steward-confirm-ok",
				ConfirmLabel: msgs.ExtStewardConfirmOk(),
				ConfirmTone:  overlay.DialogToneDanger,
				OnCancel: func() {
					st.CloseStewardConfirm()
					sig.SyncFromState()
				},
				OnConfirm: func() {
					st.CloseStewardConfirm()
					if onClaim == nil {
						sig.SyncFromState()
						return
					}
					if err := onClaim(pid); err != nil {
						st.ActionError = err.Error()
						sig.SyncFromState()
						return
					}
					st.ActionError = ""
					st.ActionNotice = locales.In(locales.ActiveLocale()).ExtStewardClaimedNotice(name)
					sig.SyncFromState()
				},
			})
		})
	})
}

func detailHasObserveAll(entry coremarket.Entry, observeScope string) bool {
	if strings.EqualFold(strings.TrimSpace(observeScope), "all") {
		return true
	}
	for _, raw := range entry.Permissions {
		norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), " ", ""))
		if norm == "observe:all" || norm == "observe=all" || norm == "session.observe" || norm == "sessions.observe" {
			return true
		}
	}
	return false
}

func detailHasManageSessions(entry coremarket.Entry, manageScope string) bool {
	if strings.EqualFold(strings.TrimSpace(manageScope), "sessions") {
		return true
	}
	for _, raw := range entry.Permissions {
		norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), " ", ""))
		if norm == "manage:sessions" || norm == "manage=sessions" || norm == "session.manage" || norm == "sessions.manage" || norm == "steward" {
			return true
		}
	}
	return false
}

// SafeReadmeImageLoader 构造受控的本地插件 README 相对路径图片加载器：
// 严格经 coremarket.ResolveSafeReadmeImage 校验路径边界、禁止软链、限制格式与 5MiB 上限后解码为原生图像。
func SafeReadmeImageLoader(pluginDir string) func(rawURL string) (ui.ImageSource, error) {
	dir := strings.TrimSpace(pluginDir)
	if dir == "" {
		return nil
	}
	return func(rawURL string) (ui.ImageSource, error) {
		rel := strings.TrimSpace(rawURL)
		if rel == "" || strings.Contains(rel, "://") || strings.HasPrefix(rel, "data:") {
			return nil, os.ErrNotExist
		}
		if idx := strings.IndexAny(rel, "?#"); idx >= 0 {
			rel = rel[:idx]
		}
		raw, mimeType, err := coremarket.ResolveSafeReadmeImage(dir, rel)
		if err != nil {
			return nil, err
		}
		if mimeType == "image/svg+xml" {
			return ui.ParseSVG(raw)
		}
		return ui.DecodeBitmap(raw)
	}
}

func buildDetailPromptsSection(entry coremarket.Entry, onTry func(string)) {
	r := theme.Reader()
	ink := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.Ink })
	inkMuted := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.InkMuted })
	accent := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.Accent })
	ui.Column().Key("market-detail-prompts").Style(style.Width(style.Fill), style.Gap(theme.Space8)).Children(func() {
		ui.Text(locales.ExtMarketTryPromptsTitle).Style(style.FontSize(marketFontDetail), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(inkMuted))
		for i, pr := range entry.Prompts {
			promptText := strings.TrimSpace(pr)
			if promptText == "" {
				continue
			}
			action.CardSurface(primitive.ClickableBoxSpec{
				Key:       fmt.Sprintf("market-detail-prompt-%s-%d", entry.ID, i),
				Label:     func() string { return promptText },
				Tone:      primitive.ToneCard,
				Radius:    primitive.RadiusBtn,
				FillWidth: true,
				Align:     style.Center,
				Padding:   style.Padding(theme.Space10, theme.Space12+2),
				ExtraStyle: []style.Attr{
					theme.StyleOf(r, func(cur theme.Palette) style.Attr {
						return style.BorderColor(cur.LineSoft)
					}),
				},
				OnClick: func() { onTry(promptText) },
				Children: func(_ primitive.InteractiveState) {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(theme.Space8)).Children(func() {
						ui.Icon(icons.Sparkles).Style(style.Width(14), style.Height(14), style.TextColor(accent), style.NoShrink(true))
						ui.Text(promptText).Style(style.FontSize(marketFontLabel), style.TextColor(ink), style.Grow(1), style.MinWidth(0))
					})
				},
			})
		}
	})
}

func buildDetailReadmeSection(
	sig *HubSignals, entry coremarket.Entry, pluginDir string,
	readme string, loadingReadme bool, readmeErr string,
	readmeFn func() (string, bool, string), onOpenURL func(string),
) {
	r := theme.Reader()
	inkFaint := theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.InkFaint })
	ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Background(theme.ColorOf(r, func(cur theme.Palette) style.Color { return cur.LineSoft })))
	mdOpts := &markdown.Options{
		ImageScope: entry.ID + "@" + entry.Version + "@" + pluginDir,
		LoadImage:  SafeReadmeImageLoader(pluginDir),
		OnLink: func(raw string) {
			if onOpenURL != nil {
				onOpenURL(raw)
			}
		},
	}
	type readmeKey struct {
		body    string
		loading bool
		errText string
	}
	readKey := func() readmeKey {
		if readmeFn != nil {
			_ = sig.Rev.Get()
			b, l, e := readmeFn()
			return readmeKey{body: b, loading: l, errText: e}
		}
		return readmeKey{body: readme, loading: loadingReadme, errText: readmeErr}
	}
	renderBody := func(rk readmeKey) {
		if reason := strings.TrimSpace(rk.errText); reason != "" && strings.TrimSpace(rk.body) == "" {
			ui.Text(func() string { return locales.ExtMarketReadmeError(reason) }).Style(style.FontSize(marketFontDetail), style.TextColor(inkFaint))
			return
		}
		body := strings.TrimSpace(rk.body)
		if body == "" {
			body = strings.TrimSpace(entry.Description)
		}
		if body == "" {
			ui.Text(locales.ExtMarketNoMoreReadme).Style(style.FontSize(marketFontDetail), style.TextColor(inkFaint))
			return
		}
		markdown.View(body, mdOpts)
	}
	ui.Column().Key("market-detail-readme-"+entry.ID).Style(style.Width(style.Fill), style.Gap(theme.Space8)).Children(func() {
		if readmeFn == nil {
			if loadingReadme && strings.TrimSpace(readme) == "" {
				buildDetailReadmeSkeleton("market-detail-readme-sk-" + entry.ID)
				return
			}
			renderBody(readmeKey{body: readme, loading: loadingReadme, errText: readmeErr})
			return
		}
		feedback.SkeletonCrossFade(feedback.SkeletonCrossFadeSpec{
			Key: "market-detail-readme-cf-" + entry.ID,
			Loading: func() bool {
				rk := readKey()
				return rk.loading && strings.TrimSpace(rk.body) == ""
			},
			Skeleton: func() {
				buildDetailReadmeSkeleton("market-detail-readme-sk-" + entry.ID)
			},
			Content: func() {
				ui.DynamicOn(readKey, func(rk readmeKey) {
					renderBody(rk)
				})
			},
		})
	})
}

func buildDetailReadmeSkeleton(prefix string) {
	ui.Column().Key(prefix).Style(style.Width(style.Fill), style.Padding(theme.Space8, 0), style.Gap(theme.Space16)).Children(func() {
		feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-h1", Shape: feedback.SkeletonText, Width: style.Percent(42), Height: 18})
		feedback.SkeletonLines(prefix+"-p1", 4, 12, 9)
		feedback.Skeleton(feedback.SkeletonSpec{Key: prefix + "-code", Shape: feedback.SkeletonRect, Width: style.Fill, Height: 78, Radius: 8})
		feedback.SkeletonLines(prefix+"-p2", 3, 12, 9)
	})
}
