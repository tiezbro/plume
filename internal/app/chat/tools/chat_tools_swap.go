// chat_tools_swap.go 把工具组标题、工具行的说法画成一格会换句的文字（对齐旧 Plume ToolGroup 的 SwapText + LabelWords + Marks）。
package tools

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

// toolMarks 是句尾的记号：失败、人按的停、取消，和改了几行。
type toolMarks struct {
	status         string
	added, removed int
}

func toolMarkStatusText(m locales.Messages, status string) string {
	switch status {
	case "failed":
		return m.ToolStatusFailed()
	case "stopped":
		return m.ToolStatusStopped()
	case "denied":
		return m.ToolStatusCanceled()
	case "unanswered":
		return m.ToolStatusNoAnswer()
	default:
		return ""
	}
}

// toolMarkSpans 对齐旧 Marks：和标签同字号，每个记号左边空 6px（.tool-mark），−N 紧跟 +N 时只空 4px（ml-1）。
func toolMarkSpans(m locales.Messages, p theme.Palette, marks toolMarks, fontSize float32) []ui.Span {
	var spans []ui.Span
	add := func(text string, col s.Color, padLeft float32, tnum bool) {
		attrs := []s.Attr{s.FontSize(fontSize), s.TextColor(col), s.Padding(0, 0, 0, padLeft)}
		if tnum {
			attrs = append(attrs, s.FontFeatures("tnum"))
		}
		spans = append(spans, ui.Span{Text: text, Style: s.Of(attrs...)})
	}
	if stText := toolMarkStatusText(m, marks.status); stText != "" {
		col := p.InkFaint
		if marks.status == "failed" {
			col = p.Danger
		}
		add(stText, col, 6, false)
	}
	if marks.added > 0 {
		add("+"+strconv.Itoa(marks.added), p.Ok, 6, true)
	}
	if marks.removed > 0 {
		gap := float32(6)
		if marks.added > 0 {
			gap = 4
		}
		add("−"+strconv.Itoa(marks.removed), p.Danger, gap, true)
	}
	return spans
}

func toolMarkSignLift(c *ui.Context, fontSize float32, isMinus bool) float32 {
	if fontSize <= 0 {
		return 0
	}
	// 显式中文主字体（如 PingFang SC）的 Unicode 减号（U+2212）已自带数字中线对齐；
	// 系统/西文主字体下行框顶部留白偏高，加号与减号默认对齐小写 x-height，须单独微抬至数字中线。
	if isMinus && anim.OpticalSingleLineShiftY(c, fontSize) <= fontSize*0.03 {
		return 0
	}
	return fontSize * 0.075
}

func renderToolMarkRuns(c *ui.Context, pal ui.Reader[theme.Palette], read func() toolMarks, fontSize float32) {
	ui.Show(func() bool { return read().status != "" }, func() {
		ui.Text(func() string {
			return toolMarkStatusText(locales.In(c.Locale()), read().status)
		}).Style(
			s.FontSize(fontSize),
			s.Padding(0, 0, 0, 6),
			s.TextColor(func() s.Color {
				cur := pal.Get()
				if read().status == "failed" {
					return cur.Danger
				}
				return cur.InkFaint
			}),
		)
	})
	ui.Show(func() bool { return read().added > 0 }, func() {
		okCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Ok })
		ui.Text("+").Style(
			s.FontSize(fontSize), s.FontFeatures("tnum"), s.TextColor(okCol), s.Padding(0, 0, 0, 6),
			s.Dynamic(func() s.Attr {
				_ = c.Theme()
				if lift := toolMarkSignLift(c, fontSize, false); lift > 0 {
					return s.Y(-lift)
				}
				return s.Attr{}
			}),
		)
		ui.Text(func() string { return strconv.Itoa(read().added) }).Style(
			s.FontSize(fontSize), s.FontFeatures("tnum"), s.TextColor(okCol),
		)
	})
	ui.Show(func() bool { return read().removed > 0 }, func() {
		dangerCol := theme.ColorOf(pal, func(cur theme.Palette) s.Color { return cur.Danger })
		ui.Text("−").Style(
			s.FontSize(fontSize), s.FontFeatures("tnum"), s.TextColor(dangerCol),
			s.Dynamic(func() s.Attr {
				_ = c.Theme()
				gap := float32(6)
				if read().added > 0 {
					gap = 4
				}
				pad := s.Padding(0, 0, 0, gap)
				if lift := toolMarkSignLift(c, fontSize, true); lift > 0 {
					return s.Of(pad, s.Y(-lift))
				}
				return pad
			}),
		)
		ui.Text(func() string { return strconv.Itoa(read().removed) }).Style(
			s.FontSize(fontSize), s.FontFeatures("tnum"), s.TextColor(dangerCol),
		)
	})
}
func toolLabelSpans(lbl ToolCallLabel, verbCol, subjectCol, noteCol s.Color, fontSize float32) []ui.Span {
	spans := make([]ui.Span, 0, 3)
	if lbl.Verb != "" {
		spans = append(spans, ui.Span{Text: lbl.Verb, Style: s.Of(s.FontSize(fontSize), s.FontFeatures("tnum"), s.TextColor(verbCol))})
	}
	if lbl.Subject != "" {
		spans = append(spans, ui.Span{Text: " " + lbl.Subject, Style: s.Of(s.FontSize(fontSize), s.FontFeatures("tnum"), s.TextColor(subjectCol))})
	}
	if lbl.Note != "" {
		spans = append(spans, ui.Span{Text: " " + lbl.Note, Style: s.Of(s.FontSize(fontSize), s.FontFeatures("tnum"), s.TextColor(noteCol))})
	}
	return spans
}

type toolWordsState struct {
	swapKey, plain string
	glide          bool
	words          []ui.Span
	marks          toolMarks
}

// toolWordsSwap 画工具标题或工具行的那句话。swapKey 换了才交叉淡入淡出，同一 swapKey 内字变长只缓宽度。
func toolWordsSwap(key string, read func() toolWordsState, fontSize float32, reduced bool, fadeBg func() s.Color) {
	c := ui.Current()
	pal := theme.Reader()
	baseStyle := s.Of(s.FontSize(fontSize), s.FontFeatures("tnum"))
	opticalMargin := anim.OpticalSingleLineMarginAttr(c, fontSize)
	swapKeyMemo := ui.NewMemo(func() string { return read().swapKey })
	widthMemo := ui.NewMemo(func() float32 {
		st := read()
		markSpans := toolMarkSpans(locales.In(c.Locale()), theme.Palette{}, st.marks, fontSize)
		if st.glide {
			w := c.ShapeText(st.plain, baseStyle, 0).Width
			if len(markSpans) > 0 {
				w += c.ShapeRichText(markSpans, baseStyle, 0).Width
			}
			return w
		}
		all := append(append(make([]ui.Span, 0, len(st.words)+len(markSpans)), st.words...), markSpans...)
		if len(all) == 0 {
			return 0
		}
		return c.ShapeRichText(all, baseStyle, 0).Width
	})
	initSt := ui.Untrack(read)
	initH := anim.OpticalSingleLineBoxHeight(c, fontSize, initSt.plain)
	anim.PlumeSwapContentOnBg(key, swapKeyMemo, widthMemo, initH, anim.SwapStyleSwap, reduced, fadeBg, func(moving ui.Reader[bool]) {
		snap := ui.Untrack(read)
		same := func() toolWordsState {
			if cur := read(); cur.swapKey == snap.swapKey && (strings.TrimSpace(cur.plain) != "" || len(cur.words) > 0) {
				snap = cur
				return cur
			}
			return snap
		}
		readMarks := func() toolMarks { return same().marks }
		hasMarks := func() bool {
			mk := same().marks
			return mk.status != "" || mk.added > 0 || mk.removed > 0
		}
		ui.DynamicOn(func() bool { return same().glide }, func(isGlide bool) {
			if isGlide {
				primitive.Text(primitive.TextSpec{
					Value:         func() string { return same().plain },
					FontSize:      fontSize,
					Color:         palFaint(pal),
					GlideLitColor: palInk(pal),
					TabularNums:   true,
					SingleLine:    true,
					Glide:         func() bool { return !reduced },
					ExtraStyle:    []s.Attr{opticalMargin},
				})
				ui.Show(hasMarks, func() {
					ui.RichText(func() {
						renderToolMarkRuns(c, pal, readMarks, fontSize)
					}).Style(s.FontSize(fontSize), s.FontFeatures("tnum"), s.NoWrap(true), s.NoShrink(true), opticalMargin)
				})
				return
			}
			// 将主文案与句尾状态/增删行记号合入同一 RichText 段落：
			// 1. 显式设置段落自身 FontSize，避免继承默认主题字号导致行框偏高与基线下沉；
			// 2. +/− 符号以独立 posed run 抬升至数字中线，既不撑高行框又保持整句连贯可读。
			ui.RichText(func() {
				ui.Spans(func() []ui.Span { return same().words })
				renderToolMarkRuns(c, pal, readMarks, fontSize)
			}).Style(
				s.FontSize(fontSize),
				s.FontFeatures("tnum"),
				opticalMargin,
				s.Dynamic(func() s.Attr {
					if moving.Get() {
						return s.NoWrap(true)
					}
					return s.Of(s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
				}),
			)
		})
	})
}
func toolSwapKey(prefix string, live bool, lbl ToolCallLabel) string {
	key := prefix + ":done"
	if live {
		key = prefix + ":now"
	}
	if lbl.Note != "" {
		key += ":note"
	}
	return key
}

func (a *view) activeBgJobForCall(sessionID string, tc *state.ToolCallEntry) (bgjobs.JobSnapshot, bool) {
	if snap, ok := a.bgJobSnapshotForCall(sessionID, tc); ok && (snap.Status == bgjobs.StatusRunning || snap.Status == bgjobs.StatusStopping) {
		return snap, true
	}
	return bgjobs.JobSnapshot{}, false
}
func (a *view) bgJobSnapshotForCall(sessionID string, tc *state.ToolCallEntry) (bgjobs.JobSnapshot, bool) {
	if tc == nil || !tc.Done || a.rt == nil || a.rt.Ext == nil || a.rt.Ext.BgJobs == nil {
		return bgjobs.JobSnapshot{}, false
	}
	if tc.Name == "bash" || tc.Name == "monitor" {
		return a.rt.Ext.BgJobs.JobByToolCall(sessionID, tc.Id)
	}
	if tc.Name == "bash_output" {
		jobID := cmp.Or(strings.TrimSpace(ExtractToolJSONString(tc.Details, "jobId")), strings.TrimSpace(ExtractToolJSONString(tc.EffectiveInput(), "job_id")))
		for _, snap := range a.rt.Ext.BgJobs.List(sessionID) {
			if jobID != "" && snap.ID == jobID {
				return snap, true
			}
		}
	}
	return bgjobs.JobSnapshot{}, false
}

// effectiveToolCallStatus 计算工具调用最终展示状态标记（补齐 monitor / 后台命令 / 定时唤醒取消后的「已停止」标记）。
func (a *view) effectiveToolCallStatus(sessionID string, tc *state.ToolCallEntry) string {
	if tc == nil {
		return ""
	}
	if tc.Status != "" || !tc.Done {
		return tc.Status
	}
	if extractToolJSONBool(tc.Details, "cancelled") {
		return "stopped"
	}
	if snap, ok := a.bgJobSnapshotForCall(sessionID, tc); ok && snap.Status == bgjobs.StatusStopped {
		return "stopped"
	}
	canon := canonicalBuiltinToolName(tc.Name)
	if (canon == "cron_create" || canon == "schedule_wakeup") && a.rt != nil && a.rt.Ext != nil && a.rt.Ext.Wakeups != nil && a.rt.Ext.Wakeups.IsCallDropped(sessionID, tc.Id) {
		return "stopped"
	}
	return ""
}

func (a *view) buildSingleBgJobBadge(cp *state.ChatPane, groupKey string, snap bgjobs.JobSnapshot, fallbackStart time.Time) {
	c, pal, stopping := ui.Current(), theme.Reader(), snap.Status == bgjobs.StatusStopping
	labelFn := func() string {
		m := locales.In(c.Locale())
		lbl := m.BgJobStatusRunning()
		if stopping {
			lbl = m.BgJobStatusStopping()
		}
		if sum := strings.TrimSpace(snap.Description); sum != "" {
			return lbl + " · " + sum
		}
		if snap.PID > 0 {
			return fmt.Sprintf("%s · PID %d", lbl, snap.PID)
		}
		return lbl
	}
	fgFn := theme.ColorOf(pal, func(cur theme.Palette) s.Color {
		if stopping {
			return cur.Warning
		}
		return cur.Accent
	})
	startAt := snap.StartedAt
	if startAt.IsZero() {
		startAt = fallbackStart
	}
	elapsedReader := elapsedClockSignal(startAt)
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:     paneScopedKey(cp, "toolgrp-bgbadge-"+groupKey),
		Label:   labelFn,
		Tone:    primitive.ToneBare,
		Radius:  primitive.RadiusSM,
		Height:  20,
		Padding: s.Padding(0, 7),
		ExtraStyle: []s.Attr{
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				bg := cur.AccentDim
				if stopping {
					bg = cur.Warning.Alpha(0.14)
				}
				return s.Of(s.Background(bg), s.Hover(s.Background(bg.Alpha(0.85))), theme.HoverAttr(cur.Animating))
			}),
		},
		OnClick: func() {
			if a.host.OpenTasksPanel != nil {
				a.host.OpenTasksPanel(snap.ID)
			}
		},
		Children: func(_ primitive.InteractiveState) {
			ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
				ui.Text(labelFn).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(fgFn), s.SingleLine(true))
				ui.Show(func() bool { return elapsedReader.Get() != "" }, func() {
					ui.Text(elapsedReader.Get).Style(s.FontSize(11), s.FontFeatures("tnum"), s.TextColor(func() s.Color { return fgFn().Alpha(0.85) }), s.SingleLine(true))
				})
			})
		},
	})
}

func (a *view) approvalClaimed(sessionID string) bool {
	return a != nil && sessionID != "" && a.rt != nil && a.rt.Collab != nil && a.rt.Collab.ApprovalClaims != nil && a.rt.Collab.ApprovalClaims.IsClaimed(sessionID)
}
func (a *view) isUnclaimedDirectChildApproval(parentSID, reqSID string) bool {
	if a == nil || a.findSession == nil || parentSID == "" || reqSID == "" || parentSID == reqSID || a.approvalClaimed(reqSID) {
		return false
	}
	child, ok := a.findSession(reqSID)
	return ok && child.IsSubsession() && child.ParentID() == parentSID
}
func (a *view) isUnopenableStandaloneApproval(reqSID string) bool {
	if a == nil || a.findSession == nil || reqSID == "" || a.approvalClaimed(reqSID) {
		return false
	}
	sum, ok := a.findSession(reqSID)
	return ok && !sum.IsSubsession() && strings.TrimSpace(sum.Owner) != ""
}
func (a *view) approvalJumpTarget(reqSID string) string {
	if a != nil && a.findSession != nil && reqSID != "" {
		if sum, ok := a.findSession(reqSID); ok && sum.IsSubsession() && sum.ParentID() != "" {
			return sum.ParentID()
		}
	}
	return reqSID
}
func (a *view) approvalSourceLabel(paneSID, reqSID string) string {
	if reqSID == "" || reqSID == paneSID {
		return ""
	}
	if a != nil && a.findSession != nil {
		if sum, ok := a.findSession(reqSID); ok {
			return cmp.Or(strings.TrimSpace(sum.Title), reqSID)
		}
	}
	return reqSID
}

func buildApprovalSourceBadge(key, label string) {
	if label = strings.TrimSpace(label); label == "" {
		return
	}
	c, pal := ui.Current(), theme.Reader()
	ui.Box().Key(key).Style(
		s.Height(18), s.Padding(0, 6), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr { return s.Of(s.Radius(cur.RSM), s.Background(cur.AccentDim)) }),
	).Children(func() {
		ui.Text(func() string {
			return locales.In(c.Locale()).ApprovalFromSource(label)
		}).Style(s.FontSize(11), s.FontWeight(500), s.TextColor(palAccent(pal)), s.SingleLine(true))
	})
}

// collectPaneApprovals 按窗格归属收集当前应展示的审批请求（父窗格自动冒泡未被认领的直接子会话审批），
// 并过滤已被 ChildPane 认领或已在其他可见分屏中展示的审批以避免误报「其他会话待审批」。
func (a *view) collectPaneApprovals(cp *state.ChatPane, sid string, isActive bool) (current []*state.PendingApproval, other *state.PendingApproval) {
	isChild, isPopout := cp != nil && cp.IsChild(), cp != nil && cp.IsPopout()
	visibleIDs := a.composer.Panes.VisibleSessionIDs()
	for _, pa := range a.agentRuntime.Approvals {
		reqSID := pa.Req.SessionID
		belongsHere := (reqSID == "" && !isPopout && (!a.composer.Panes.IsSplit() || isActive)) ||
			(reqSID != "" && reqSID == sid) ||
			(!isChild && a.isUnclaimedDirectChildApproval(sid, reqSID)) ||
			(!isChild && !isPopout && (!a.composer.Panes.IsSplit() || isActive) && a.isUnopenableStandaloneApproval(reqSID))
		if belongsHere {
			if pa.Kind == statewf.RequestKindPlan && pa.PlanPayload != nil {
				// 主窗格本会话计划由对话流 ItemTodoCard 承接（严禁浮于输入框上方）；
				// 仅子窗格与未认领直接子会话冒泡保留浮动审批卡兜底，防止子会话无审批入口。
				if isChild || (reqSID != "" && reqSID != sid) {
					current = append(current, pa)
				}
			} else {
				current = append(current, pa)
			}
		} else if !isChild && !isPopout && other == nil && reqSID != "" && reqSID != sid &&
			!a.approvalClaimed(reqSID) && !slices.Contains(visibleIDs, reqSID) && !slices.Contains(visibleIDs, a.approvalJumpTarget(reqSID)) {
			other = pa
		}
	}
	return current, other
}

func (a *view) paneApprovalExtraCount(cp *state.ChatPane) int {
	if a == nil || a.agentRuntime == nil || len(a.agentRuntime.Approvals) <= 1 {
		return 0
	}
	sid, isActive := a.paneSessionID(cp), a.isActivePane(cp)
	current, _ := a.collectPaneApprovals(cp, sid, isActive)
	return max(0, len(current)-1)
}

func approvalExpirySignal(expiresAt time.Time) ui.Reader[string] {
	if expiresAt.IsZero() {
		return ui.NewSignal("")
	}
	sample := func(now time.Time) (string, time.Duration) {
		rem := expiresAt.Sub(now)
		if rem <= 0 {
			return "", 0
		}
		wait := rem % time.Second
		if wait <= 0 {
			wait = time.Second
		}
		secs := int(rem.Seconds())
		return fmt.Sprintf("%d:%02d", secs/60, secs%60), wait
	}
	initVal, wait := sample(ui.Current().Now())
	clock := startTickerSignal(initVal, wait, sample)
	return ui.NewMemo(func() string {
		left := clock.Get()
		if left == "" {
			return ""
		}
		return locales.ApprovalExpiresIn(left)
	})
}

func (a *view) isHumanCardPaneActive(cp *state.ChatPane) bool {
	if cp == nil {
		return true
	}
	if cp.IsChild() {
		return cp.PaneHandle != (ui.Element{}) && cp.PaneHandle.FocusWithin()
	}
	return a.isActivePane(cp)
}
func (a *view) canConsumeHumanCardShortcutForPane(cp *state.ChatPane) bool {
	return a.isHumanCardPaneActive(cp) && (cp == nil || !cp.EnsureApprovalExiting().Peek()) && (a.host.HasModalBackdropOpen == nil || !a.host.HasModalBackdropOpen()) &&
		(a.host.HasAnyOverlayOpen == nil || !a.host.HasAnyOverlayOpen()) &&
		(a.composer.InputHandle == (ui.Element{}) || !a.composer.InputHandle.Focused()) &&
		(cp == nil || cp.Composer.InputHandle == (ui.Element{}) || !cp.Composer.InputHandle.Focused()) &&
		(a.host.PanelFocusWithin == nil || !a.host.PanelFocusWithin())
}

// ActiveHumanRequestWaitingForSession 返回指定会话队首待响应请求类型及可选自定义等待文案（供运行行展示）。
func ActiveHumanRequestWaitingForSession(a *state.App, sessionID string) (statewf.HumanRequestKind, string) {
	if a == nil {
		return "", ""
	}
	for _, pa := range a.AgentRuntime.Approvals {
		if pa.Req.SessionID == "" || pa.Req.SessionID == sessionID {
			return cmp.Or(pa.Kind, statewf.RequestKindApproval), strings.TrimSpace(pa.WaitingText)
		}
	}
	return "", ""
}

// ActiveHumanRequestKindForSession 返回指定会话队首待响应请求类型（审批 / 问答 / 计划 / 另开会话询问），供主窗与独立会话窗隔离使用。
func ActiveHumanRequestKindForSession(a *state.App, sessionID string) statewf.HumanRequestKind {
	kind, _ := ActiveHumanRequestWaitingForSession(a, sessionID)
	return kind
}

// HasActiveHumanCardForCurrent 报告当前会话是否正展开（未折叠）ask_user、submit_plan 或活跃的 MCP Elicitation 交互卡（阻止全局 Esc 抢跑停机）。
func HasActiveHumanCardForCurrent(a *state.App) bool {
	if a == nil {
		return false
	}
	if active := a.AgentRuntime.Elicitation.Active; active != nil && active.SessionID == a.CurrentID {
		return true
	}
	activePane := a.ActivePane()
	for _, pa := range a.AgentRuntime.Approvals {
		if pa.Req.SessionID == "" || pa.Req.SessionID == a.CurrentID {
			collapsed := pa.Req.ID != "" && activePane != nil && pa.Req.ID == activePane.CollapsedApprovalID
			return pa.Kind == statewf.RequestKindPlan || (pa.Kind == statewf.RequestKindQuestion && !collapsed)
		}
	}
	return false
}

type groupBadgeSig struct {
	ids string
	ws  int
}
