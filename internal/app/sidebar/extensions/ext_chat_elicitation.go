// ext_chat_elicitation.go 渲染对话区输入框上方的 MCP Elicitation 三出口表单卡：
// 动态渲染 string / enum / number / integer / boolean 平铺字段，全文本输入经 FocusBind 真失焦，
// 必填与格式错误内联展示，底部明确区分「取消(cancel) / 拒绝提供(decline) / 提交(accept)」三出口。
package extensions

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	extmarket "plume/internal/app/sidebar/extensions/market"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/mcp/content"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/atoms/display"
	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/molecules/form"
	"plume/internal/ui/tokens/theme"
)

// ElicitationHost 向 MCP Elicitation 三出口表单卡注入动效偏好、当前会话隔离标识与统一决议回调（零 *state.App 耦合）。
type ElicitationHost struct {
	Revision *ui.Signal[uint64]
	Reduced  bool
	Icons    Icons

	// FilterBySession 为 true 时，即使 CurrentSessionID 返回空（例如处于欢迎页）也启用会话隔离。
	FilterBySession  bool
	CurrentSessionID func() string
	OnSwitchSession  func(sessionID string)
	OnAnswer         func(req mcp.ElicitContext, ans mcp.ElicitAnswer) error
}

type elicitSignals struct {
	st    *stateext.ElicitationState
	rev   *ui.Signal[uint64]
	focus *ui.Signal[string]
}

var elicitBridge stateBridge[*stateext.ElicitationState, *elicitSignals]

func acquireElicitSignals(st *stateext.ElicitationState) *elicitSignals {
	return elicitBridge.acquire(st, func() *elicitSignals {
		st.EnsureInit()
		return &elicitSignals{st: st, rev: ui.NewSignal[uint64](0), focus: ui.NewSignal(st.FocusField)}
	})
}

func (e *elicitSignals) sync() {
	if e == nil || e.st == nil {
		return
	}
	e.focus.Set(e.st.FocusField)
	e.rev.Update(func(v uint64) uint64 { return v + 1 })
}

// SyncElicitationState 在外部宿主入队、切换或重置 ElicitationState 后同步推送至 1.0 信号图。
func SyncElicitationState(st *stateext.ElicitationState) {
	if st != nil {
		elicitBridge.forEach(st, func(sig *elicitSignals) { sig.sync() })
	}
}

// BuildElicitationCard 渲染当前活跃的 MCP Elicitation 三出口表单卡；无活跃请求时零渲染，跨会话时仅显示轻提示防止串显。
func BuildElicitationCard(st *stateext.ElicitationState, host ElicitationHost) {
	if st == nil {
		return
	}
	st.EnsureInit()
	lc := extmarket.NewLiveColors()
	sig := acquireElicitSignals(st)
	extmarket.WatchExternalRevision(host.Revision, sig.sync)
	ic := host.Icons.Resolve()

	type cardKey struct {
		hasActive bool
		token     uint64
		otherSess bool
	}
	ui.DynamicOn(func() cardKey {
		_ = sig.rev.Get()
		curSID := ""
		if host.CurrentSessionID != nil {
			curSID = host.CurrentSessionID()
		}
		if st.Active == nil {
			return cardKey{}
		}
		other := (host.FilterBySession || curSID != "") && st.Active.SessionID != "" && st.Active.SessionID != curSID
		return cardKey{hasActive: true, token: st.ActiveToken(), otherSess: other}
	}, func(ck cardKey) {
		if !ck.hasActive || st.Active == nil {
			return
		}
		req := *st.Active
		title := firstNonEmpty(req.ServerName, req.ServerID, "MCP 连接器")
		if ck.otherSess {
			buildOtherSessionElicitNotice(lc, sig, st, title, req.SessionID, host, ic)
			return
		}

		cardFocus := ui.NewSignal(st.FocusField)
		ui.Watch(cardFocus.Get, func(cur, _ string) { st.FocusField = cur })
		extmarket.WatchAfterInit(sig.focus.Get, func(cur string) { cardFocus.Set(cur) })

		activeToken := ck.token
		resolve := func(ans mcp.ElicitAnswer) {
			if st.Submitting || st.ActiveToken() != activeToken {
				return
			}
			st.Submitting = true
			var err error
			if host.OnAnswer != nil {
				err = host.OnAnswer(req, ans)
			} else if st.OnResolve != nil {
				err = st.OnResolve(ans)
			}
			st.Submitting = false
			if err != nil {
				st.SubmitError = err.Error()
				sig.sync()
				return
			}
			st.Close()
			sig.sync()
		}
		submittingFn := extmarket.OnRev(sig.rev, func() bool { return st.Submitting })
		queuedCountFn := extmarket.OnRev(sig.rev, func() int { return st.QueuedCount })
		hasSubmitErrFn := extmarket.OnRev(sig.rev, func() bool { return st.SubmitError != "" })
		submitErrFn := extmarket.OnRev(sig.rev, func() string { return st.SubmitError })

		ui.Column().Key("ext-elicit-card").Style(
			s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
			theme.StyleOf(lc.R, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RCard), s.Background(cur.Float), s.BorderColor(cur.Ink.Alpha(theme.Lerp(0.11, 0.15, cur.DarkMix))))
			}),
		).Children(func() {
			ui.Row().Key("ext-elicit-head").Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(10, 14, 4, 14), s.Gap(theme.Space8), s.Align(s.Center)).Children(func() {
				ui.Icon(ic.Connectors).Style(
					s.Width(15), s.Height(15),
					s.TextColor(theme.ColorOf(lc.R, func(cur theme.Palette) s.Color { return cur.Icon })),
					s.NoShrink(true),
				)
				ui.Textf("%s 请求补充信息", title).Style(
					s.FontSize(theme.FontControl), s.FontWeight(s.Weight(theme.WeightSemibold)),
					s.TextColor(lc.Ink), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
				)
				ui.DynamicOn(queuedCountFn, func(cnt int) {
					if cnt > 0 {
						display.Badge(display.BadgeSpec{
							Text: func() string { return fmt.Sprintf("+%d 排队", cnt) },
							Tone: display.BadgeNeutral,
						})
					}
				})
			})
			layout.NativeScroll("ext-elicit-scroll", st.ScrollState(), layout.NativeScrollOptions{
				MaxHeight: 280, GuardNested: true, TopInset: 2, BottomInset: func() float32 { return 2 },
			}, func() {
				ui.Column().Key("ext-elicit-body").Style(s.Width(s.Fill), s.Padding(2, 14, 6, 14), s.Gap(theme.Space10)).Children(func() {
					if msg := strings.TrimSpace(req.Request.Message); msg != "" {
						ui.Text(msg).Style(s.FontSize(theme.FontControl), s.LineHeight(1.45), s.TextColor(lc.Ink))
					}
					ui.Textf("提交后的内容将发送给连接器「%s」。", title).Style(s.FontSize(theme.FontLabel), s.TextColor(lc.InkFaint))
					for _, field := range req.Request.Fields {
						buildElicitationField(lc, st, sig, cardFocus, field)
					}
					ui.Show(hasSubmitErrFn, func() {
						ui.Text(submitErrFn).Style(s.FontSize(theme.FontCaption), s.TextColor(lc.Danger))
					})
				})
			})
			ui.Row().Key("ext-elicit-actions").Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(4, 14, 10, 14), s.Gap(theme.Space6), s.Align(s.Center)).Children(func() {
				action.Button(action.ButtonSpec{
					Key:        "ext-elicit-cancel",
					Label:      locales.ExtElicitCancel,
					Tone:       action.ToneGhost,
					Size:       action.SizeMD,
					Pill:       true,
					FontWeight: theme.WeightMedium,
					Disabled:   submittingFn,
					OnClick: func() {
						resolve(st.CancelAnswer())
					},
				})
				ui.Spacer()
				action.Button(action.ButtonSpec{
					Key:        "ext-elicit-decline",
					Label:      locales.ExtElicitDecline,
					Icon:       ic.Close,
					IconSize:   12.5,
					Tone:       action.ToneOutline,
					Size:       action.SizeMD,
					Pill:       true,
					FontWeight: theme.WeightMedium,
					Disabled:   submittingFn,
					OnClick: func() {
						resolve(st.DeclineAnswer())
					},
				})
				action.Button(action.ButtonSpec{
					Key:        "ext-elicit-accept",
					Label:      locales.ExtElicitSubmit,
					Icon:       ic.Check,
					IconSize:   12.5,
					Tone:       action.TonePrimary,
					Size:       action.SizeMD,
					Pill:       true,
					FontWeight: theme.WeightMedium,
					Disabled:   submittingFn,
					OnClick: func() {
						ans, ok := st.TryAccept()
						if !ok {
							sig.sync()
							return
						}
						resolve(ans)
					},
				})
			})
		})
	})
}

func buildElicitationField(lc extmarket.LiveColors, st *stateext.ElicitationState, sig *elicitSignals, cardFocus *ui.Signal[string], f content.FormField) {
	errCodeFn := func() string {
		_ = sig.rev.Get()
		if st.TriedSubmit {
			return st.Errors[f.Name]
		}
		return ""
	}

	ui.Column().Key("ext-elicit-f-"+f.Name).Style(s.Width(s.Fill), s.Gap(theme.Space4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space4)).Children(func() {
			ui.Text(firstNonEmpty(f.Label, f.Name)).Style(s.FontSize(theme.FontControl), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(lc.Ink))
			if f.Required {
				ui.Text("*").Style(s.FontSize(theme.FontControl), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(lc.Danger))
			}
			if hint := elicitFieldConstraintHint(f); hint != "" {
				ui.Text(hint).Style(s.FontSize(theme.FontLabel), s.TextColor(lc.InkFaint))
			}
		})
		if desc := strings.TrimSpace(f.Description); desc != "" {
			ui.Text(desc).Style(s.FontSize(theme.FontCaption), s.LineHeight(1.4), s.TextColor(lc.InkMuted))
		}

		switch {
		case f.Type == "boolean":
			checked, _ := st.Values[f.Name].(bool)
			swSig := ui.NewSignal(checked)
			extmarket.SyncSignalOnRev(sig.rev, swSig, func() bool {
				v, _ := st.Values[f.Name].(bool)
				return v
			})
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(theme.Space8)).Children(func() {
				form.Switch("ext-elicit-bool-"+f.Name, f.Label, swSig, func(next bool) {
					st.SetBool(f.Name, next)
					sig.sync()
				})
				ui.Text(func() string {
					if swSig.Get() {
						return "开启"
					}
					return "关闭"
				}).Style(s.FontSize(theme.FontCaption), s.TextColor(lc.InkMuted))
			})
		case f.Type == "string" && len(f.Options) > 0:
			ui.Row().Key("ext-elicit-enum-"+f.Name).Style(s.Width(s.Fill), s.Wrap(true), s.Gap(theme.Space6)).Children(func() {
				for _, opt := range f.Options {
					o := opt
					action.Chip(action.ChipSpec{
						Key:    fmt.Sprintf("ext-elicit-opt-%s-%s", f.Name, o.Value),
						Label:  o.Label,
						Accent: true,
						Selected: extmarket.OnRev(sig.rev, func() bool {
							cur, _ := st.Values[f.Name].(string)
							return cur == o.Value
						}),
						OnClick: func() {
							st.SetOption(f.Name, o.Value)
							sig.sync()
						},
					})
				}
			})
		default:
			buildElicitationTextInput(lc, st, sig, cardFocus, f, func() bool { return errCodeFn() != "" })
		}

		ui.Show(func() bool { return errCodeFn() != "" }, func() {
			ui.Text(func() string { return elicitProblemText(f, errCodeFn()) }).Style(s.FontSize(theme.FontCaption), s.TextColor(lc.Danger))
		})
	})
}

func buildElicitationTextInput(
	lc extmarket.LiveColors,
	st *stateext.ElicitationState,
	sig *elicitSignals,
	cardFocus *ui.Signal[string],
	f content.FormField,
	invalidFn func() bool,
) {
	valSig := ui.NewSignal(st.TextDrafts[f.Name])
	extmarket.SyncSignalOnRev(sig.rev, valSig, func() string { return st.TextDrafts[f.Name] })
	placeholder := "请输入" + f.Label
	switch f.Format {
	case "email":
		placeholder = "name@example.com"
	case "uri":
		placeholder = "https://example.com"
	case "date":
		placeholder = "YYYY-MM-DD"
	case "date-time":
		placeholder = "2026-12-04T10:30:00Z"
	}
	if f.Type == "integer" {
		placeholder = "请输入整数"
	} else if f.Type == "number" {
		placeholder = "请输入数字"
	}

	ui.Row().Key("ext-elicit-box-"+f.Name).Style(
		s.Width(s.Fill), s.Height(theme.HeightDefault), s.Padding(0, theme.Space8), s.Align(s.Center), s.BorderWidth(1),
		theme.StyleOf(lc.R, func(cur theme.Palette) s.Attr {
			border := cur.Line
			if invalidFn() {
				border = cur.Danger
			}
			return s.Of(
				s.Background(cur.Input), s.BorderColor(border), s.Radius(cur.RBtn),
				s.Hover(s.BorderColor(cur.InkFaint.Alpha(0.55))),
				s.FocusWithin(s.BorderColor(cur.Accent.Alpha(0.55))),
				theme.HoverAttr(cur.Animating),
			)
		}),
	).Children(func() {
		inStyle := []s.Attr{s.PlaceholderColor(lc.InkFaint), s.FontSize(theme.FontControl), s.TextColor(lc.Ink), s.Grow(1), s.MinWidth(0)}
		if f.Type == "number" || f.Type == "integer" {
			inStyle = append(inStyle, s.Font("monospace"))
		}
		ui.TextInputBase(valSig).
			Placeholder(placeholder).
			OnChange(func() { st.SetTextDraft(f.Name, valSig.Peek()) }).
			OnTextKey(func(k ui.TextKey) bool {
				if k.Mods == 0 && k.Key == ui.KeyEscape {
					st.BlurField()
					cardFocus.Set("")
					sig.focus.Set("")
					return true
				}
				return false
			}).
			Key("ext-elicit-in-"+f.Name).
			Ref(st.HandleFor(f.Name)).
			FocusBind(cardFocus, stateext.FocusTagForField(f.Name)).
			Label(f.Label).
			Style(inStyle...).
			Disabled(extmarket.OnRev(sig.rev, func() bool { return st.Submitting })).
			ContextMenu(func(menu *ui.Menu) { menu.EditItems() })
	})
}

func buildOtherSessionElicitNotice(lc extmarket.LiveColors, sig *elicitSignals, st *stateext.ElicitationState, title, targetSessionID string, host ElicitationHost, ic Icons) {
	ui.Row().Key("ext-elicit-other-session").Style(
		s.Width(s.Fill), s.Padding(theme.Space8, theme.Space12), s.Gap(theme.Space8), s.Align(s.Center), s.BorderWidth(1), lc.CardBox(),
	).Children(func() {
		ui.Icon(ic.Connectors).Style(s.Width(14), s.Height(14), s.TextColor(lc.Accent), s.NoShrink(true))
		ui.Text(func() string {
			_ = sig.rev.Get()
			msg := fmt.Sprintf("其他会话有来自「%s」的待补充信息请求", title)
			if st.QueuedCount > 0 {
				return fmt.Sprintf("%s（另有 %d 条排队）", msg, st.QueuedCount)
			}
			return msg
		}).Style(s.FontSize(theme.FontSmall), s.TextColor(lc.InkMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		if host.OnSwitchSession != nil && strings.TrimSpace(targetSessionID) != "" {
			action.Button(action.ButtonSpec{
				Key:     "ext-elicit-goto-session",
				Label:   func() string { return "前往处理" },
				Tone:    action.ToneOutline,
				Size:    action.SizeSM,
				OnClick: func() { host.OnSwitchSession(targetSessionID) },
			})
		}
	})
}

func elicitFieldConstraintHint(f content.FormField) string {
	var parts []string
	if f.Format != "" {
		parts = append(parts, f.Format)
	}
	if f.Minimum != nil && f.Maximum != nil {
		parts = append(parts, fmt.Sprintf("[%g, %g]", *f.Minimum, *f.Maximum))
	} else if f.Minimum != nil {
		parts = append(parts, fmt.Sprintf("≥ %g", *f.Minimum))
	} else if f.Maximum != nil {
		parts = append(parts, fmt.Sprintf("≤ %g", *f.Maximum))
	}
	if f.MinLength != nil {
		parts = append(parts, fmt.Sprintf("至少 %d 字", *f.MinLength))
	}
	if f.MaxLength != nil {
		parts = append(parts, fmt.Sprintf("至多 %d 字", *f.MaxLength))
	}
	if len(parts) == 0 {
		return ""
	}
	return "（" + strings.Join(parts, "，") + "）"
}

func elicitProblemText(f content.FormField, code string) string {
	switch code {
	case "required":
		return "此项为必填项。"
	case "type":
		if f.Type == "integer" {
			return "请输入有效的整数。"
		}
		if f.Type == "number" {
			return "请输入有效的数字。"
		}
		return "输入类型不符合要求。"
	case "minimum":
		if f.Minimum != nil {
			return fmt.Sprintf("数值不能小于 %g。", *f.Minimum)
		}
		return "数值低于允许下限。"
	case "maximum":
		if f.Maximum != nil {
			return fmt.Sprintf("数值不能大于 %g。", *f.Maximum)
		}
		return "数值超过允许上限。"
	case "minLength":
		if f.MinLength != nil {
			return fmt.Sprintf("至少需要输入 %d 个字符。", *f.MinLength)
		}
		return "输入长度不足。"
	case "maxLength":
		if f.MaxLength != nil {
			return fmt.Sprintf("最多允许输入 %d 个字符。", *f.MaxLength)
		}
		return "输入超出最大长度。"
	case "format":
		return fmt.Sprintf("请填写符合 %s 格式的内容。", f.Format)
	case "option":
		return "请从候选选项中选择一项。"
	default:
		return "字段校验未通过：" + code
	}
}

func filterPluginSources(sources []coremarket.ResolvedPluginSource, query string) []coremarket.ResolvedPluginSource {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return sources
	}
	out := make([]coremarket.ResolvedPluginSource, 0, len(sources))
	for _, src := range sources {
		if strings.Contains(strings.ToLower(src.ID), needle) || strings.Contains(strings.ToLower(string(src.Origin)), needle) || strings.Contains(strings.ToLower(src.Dir), needle) {
			out = append(out, src)
		}
	}
	return out
}
