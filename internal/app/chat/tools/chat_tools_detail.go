// chat_tools_detail.go 渲染工具调用展开详情、路径顶栏、一体化命令执行卡、只读代码/Diff 预览与输出卡。
package tools

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	chatmd "plume/internal/app/chat/markdown"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/modelpicker"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/codeview"
	"plume/internal/ui/molecules/overlay"
	"plume/internal/ui/tokens/theme"
)

type toolDetailSnap struct {
	hasDiff, done, isErr         bool
	diffLen, resultLen, inputLen int
	bgStatus, effStatus, locale  string
}

func (a *view) buildLiveOutputBox(key string, tc *state.ToolCallEntry, codeFont string, codeSize float32, maxRunes int, pal ui.Reader[theme.Palette]) {
	c := ui.Current()
	liveMemo := ui.NewMemo(func() string {
		_ = a.Signals.Watch(kit.DomainChat)
		raw := tc.LiveOutput
		if maxRunes > 0 && len(raw) > maxRunes {
			if rs := []rune(raw); len(rs) > maxRunes {
				return string(rs[:maxRunes])
			}
		}
		return raw
	})
	ui.Show(func() bool { return liveMemo.Get() != "" }, func() {
		ui.Column().Key(key).Style(
			s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip),
			theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
				return s.Of(s.Radius(cur.RBtn), s.BorderColor(codeview.CardBorder(cur)), s.Background(codeview.CardSurface(cur, nil)))
			}),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 6, 0, 10), s.Align(s.Center)).Children(func() {
				ui.Text(func() string { return codeviewLabelsForLocale(c.Locale()).Output }).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(palFaint(pal)))
				ui.Spacer()
				kit.CopyPillButton(kit.CopyPillSpec{
					Key:      key + "-copy",
					Label:    locales.ToolCopyOutput,
					Text:     func() string { return tc.LiveOutput },
					Height:   22,
					FontSize: 11.5,
					IconSize: 12,
				})
			})
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(theme.ColorOf(pal, codeview.SectionDivider)))
			ui.Box().Style(s.Width(s.Fill), s.Padding(8, 12)).Children(func() {
				ui.Text(liveMemo.Get).Style(s.Width(s.Fill), s.Font(codeFont), s.FontSize(codeSize), s.LineHeight(1.48), s.TextColor(palMuted(pal))).Selectable()
			})
		})
	})
}

func (a *view) buildToolCallDetail(sessionID, itemKey string, tc *state.ToolCallEntry, cwd string) {
	c, pal := ui.Current(), theme.Reader()
	codeFont, codeSize := a.ResolvedCodeFont(), max(float32(11.5), a.Prefs.CodeFontSizeValue()-1)
	reduced := a.ReduceMotion() || ui.Untrack(theme.ReducedOf(pal))
	const maxOutputRunes = 20000

	// 移出 liveLen 避免流式每块实时输出销毁重建整个卡片；正文通过 ui.Text(func() string) 原地更新。
	// 将 c.Locale() 纳入 snapMemo，确保展开态详情与标签随语言往返原位刷新且不在挂载体读语言。
	snapMemo := ui.NewMemo(func() toolDetailSnap {
		_, bgSt := a.Signals.Watch(kit.DomainChat), ""
		if bg, ok := a.bgJobSnapshotForCall(sessionID, tc); ok {
			bgSt = string(bg.Status)
		}
		return toolDetailSnap{
			hasDiff: tc.DiffPath != "" && (tc.DiffOld != "" || tc.DiffNew != ""), done: tc.Done, isErr: tc.IsRealFailure(),
			diffLen: len(tc.DiffOld) + len(tc.DiffNew), resultLen: len(tc.Result), inputLen: len(tc.EffectiveInput()),
			bgStatus: bgSt, effStatus: a.effectiveToolCallStatus(sessionID, tc), locale: c.Locale(),
		}
	})
	renderRunningLive := func(boxKey string, m locales.Messages) {
		a.buildLiveOutputBox(boxKey, tc, codeFont, codeSize, maxOutputRunes, pal)
		ui.Text(runningElapsedSignal(m, tc.StartedAt).Get).Style(s.FontSize(12), s.TextColor(palFaint(pal)), s.FontFeatures("tnum"))
	}
	ui.Column().Key(itemKey+"-detail").Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.DynamicOn(snapMemo.Get, func(sn toolDetailSnap) {
			m, lb := locales.In(sn.locale), codeviewLabelsForLocale(sn.locale)
			curP, rawInput := pal.Peek(), tc.EffectiveInput()
			codeTheme := chatmd.ReplyMarkdownTheme(a.App, curP).CodeColors
			if sn.hasDiff {
				a.buildToolDiffCard(itemKey, tc, cwd, codeFont, codeSize, m, pal)
				return
			}
			if tc.Name == "read" && a.tryBuildToolReadCard(itemKey, tc, cwd, codeFont, codeSize, reduced, lb, pal) {
				return
			}
			if tc.Name == "bash" || tc.Name == "monitor" {
				cmd := tc.EnsureParsedArgs().Command
				if cmd == "" {
					cmd = ExtractToolJSONString(rawInput, "command")
				}
				bgNotice, bgNoticeCol := a.bgJobTerminalStatusNotice(sessionID, tc, curP)
				spec := codeview.ExecCardSpec{
					Key: itemKey + "-exec", Command: cmd, IsError: tc.IsRealFailure(), Running: !tc.Done,
					NoticeText: bgNotice, NoticeColor: bgNoticeCol, MaxRunes: maxOutputRunes,
					FontFamily: codeFont, FontSize: codeSize, CodeTheme: codeTheme, Reduced: reduced, Labels: lb,
				}
				if !tc.Done {
					codeview.ExecCard(spec)
					renderRunningLive(itemKey+"-execlive", m)
					return
				}
				if tc.Result != "" {
					spec.Output, spec.HasOutput = tc.Result, true
				} else {
					spec.StatusText, spec.StatusColor = a.emptyResultStatusText(sessionID, m, tc), curP.InkFaint
				}
				codeview.ExecCard(spec)
				return
			}
			if !a.buildSpecializedToolMetaRows(sessionID, itemKey, tc, m) &&
				tc.Name != "read" && tc.Name != "bg_delivery" && !isRedundantLSPathInput(tc.Name, rawInput) &&
				len(rawInput) > 0 && string(bytes.TrimSpace(rawInput)) != "{}" {
				a.buildJSONCodeBox(itemKey+"-args", rawInput, false)
			}
			if bgStatusText, bgStatusCol := a.bgJobTerminalStatusNotice(sessionID, tc, curP); bgStatusText != "" {
				ui.Text(bgStatusText).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(bgStatusCol))
			}
			if !tc.Done {
				renderRunningLive(itemKey+"-liveout", m)
				return
			}
			if tc.Result != "" {
				codeview.OutputCard(codeview.OutputCardSpec{
					Key: itemKey + "-out", Raw: tc.Result, ToolHint: tc.Name, IsError: tc.IsRealFailure(),
					MaxRunes: maxOutputRunes, FontFamily: codeFont, FontSize: codeSize, CodeTheme: codeTheme, Reduced: reduced, Labels: lb,
				})
				return
			}
			ui.Text(func() string { return a.emptyResultStatusText(sessionID, locales.In(c.Locale()), tc) }).Style(s.FontSize(12), s.TextColor(palFaint(pal)))
		})
	})
}

func (a *view) editorCardStyle(pal ui.Reader[theme.Palette]) s.Attr {
	return theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
		bg := chatmd.PlumeEditorTheme(a.App, cur, codeview.CardSurface(cur, nil)).Background
		return s.Of(s.Radius(cur.RBtn), s.BorderColor(codeview.CardBorder(cur)), s.Background(bg))
	})
}

func (a *view) buildToolDiffCard(itemKey string, tc *state.ToolCallEntry, cwd, codeFont string, codeSize float32, m locales.Messages, pal ui.Reader[theme.Palette]) {
	if tc.DiffState == nil {
		tc.DiffState, tc.DiffFits, tc.DiffTruncated = buildInlineDiffStateWithClamp(tc.DiffPath, tc.DiffOld, tc.DiffNew)
	}
	applyDiffTheme := func(cur theme.Palette) {
		tc.DiffState.Indicators = a.Prefs.DiffIndicators()
		tc.DiffState.Theme = chatmd.PlumeEditorTheme(a.App, cur, codeview.CardSurface(cur, nil))
		tc.DiffState.Font = editor.Font{Family: codeFont, Size: codeSize}
		tc.DiffState.LineHeight = a.Prefs.CodeLineHeightValue()
	}
	applyDiffTheme(pal.Peek())
	ds := kit.AcquireDiffState(itemKey, tc.DiffState)
	if theme.IsBound() {
		ui.Watch(pal.Get, func(cur, _ theme.Palette) {
			applyDiffTheme(cur)
			ds.Theme = tc.DiffState.Theme
			ds.Refresh()
		})
	}
	ui.Column().Key(itemKey+"-diffcard").Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip), a.editorCardStyle(pal),
	).Children(func() {
		a.buildToolCardFileHeader(itemKey+"-diffhdr", kit.RelativeDisplayPath(cwd, tc.DiffPath), tc.DiffPath, tc.DiffNew, m)
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(theme.ColorOf(pal, codeview.SectionDivider)))
		ui.Box().Key(itemKey+"-diffbox").Style(s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
			kit.DiffView(ds).Key(itemKey + "-diff").Style(s.Width(s.Fill))
		})
	})
	if tc.DiffTruncated > 0 {
		ui.Text(func() string { return locales.ToolDiffTruncatedNotice(tc.DiffTruncated) }).Style(s.FontSize(11.5), s.TextColor(palFaint(pal)))
	}
}

func (a *view) tryBuildToolReadCard(
	itemKey string,
	tc *state.ToolCallEntry,
	cwd, codeFont string,
	codeSize float32,
	reduced bool,
	lb codeview.Labels,
	pal ui.Reader[theme.Palette],
) bool {
	m, resolved := locales.In(ui.Untrack(ui.Current().Locale)), tc.EnsureParsedArgs().Path
	if resolved != "" && !filepath.IsAbs(resolved) && cwd != "" {
		resolved = filepath.Join(cwd, resolved)
	}
	if resolved != "" && (!tc.Done || tc.IsError || tc.Result == "") {
		a.buildToolPathHeader(itemKey+"-readpath", kit.RelativeDisplayPath(cwd, resolved), resolved, m)
	}
	if !tc.Done || tc.IsError || tc.Result == "" {
		return false
	}
	if !tc.ReadEdParsed {
		tc.ReadEdParsed = true
		if code, _, note, ok := ParseReadToolOutput(tc.Result); ok {
			buf := editor.NewBuffer(code)
			if lang := editor.LanguageFor(filepath.Base(resolved)); lang != nil {
				buf.SetLanguage(lang)
			}
			tc.ReadEdFits = true
			tc.ReadEdTailNote = note
			tc.ReadEdState = &editor.State{
				Buffer: buf, ReadOnly: true, SoftWrap: true, LineNumbers: editor.LineNumbersOn,
				NoFolding: true, NoActiveLine: true, NoScrollPastEnd: true, FitContent: true,
			}
		}
	}
	if tc.ReadEdState == nil {
		if resolved != "" {
			a.buildToolPathHeader(itemKey+"-readpath", kit.RelativeDisplayPath(cwd, resolved), resolved, m)
		}
		return false
	}
	curPal := pal.Peek()
	tc.ReadEdState.Theme = chatmd.PlumeEditorTheme(a.App, curPal, codeview.CardSurface(curPal, nil))
	tc.ReadEdState.Font = editor.Font{Family: codeFont, Size: codeSize}
	tc.ReadEdState.LineHeight = a.Prefs.CodeLineHeightValue()

	const readPreviewLines = 16
	totalLines := tc.ReadEdState.Buffer.LineCount()
	canFold := totalLines > readPreviewLines
	readExpanded := ui.NewSignal(false)
	var previewState *editor.State
	if canFold {
		lines := strings.SplitN(tc.ReadEdState.Buffer.String(), "\n", readPreviewLines+1)
		buf := editor.NewBuffer(strings.Join(lines[:min(readPreviewLines, len(lines))], "\n"))
		if lang := editor.LanguageFor(filepath.Base(resolved)); lang != nil {
			buf.SetLanguage(lang)
		}
		previewState = &editor.State{
			Buffer: buf, ReadOnly: true, SoftWrap: true, LineNumbers: editor.LineNumbersOn,
			NoFolding: true, NoActiveLine: true, NoScrollPastEnd: true, FitContent: true,
			Theme: tc.ReadEdState.Theme, Font: tc.ReadEdState.Font, LineHeight: tc.ReadEdState.LineHeight,
		}
	}
	if theme.IsBound() {
		ui.Watch(pal.Get, func(cur, _ theme.Palette) {
			th := chatmd.PlumeEditorTheme(a.App, cur, codeview.CardSurface(cur, nil))
			tc.ReadEdState.Theme = th
			tc.ReadEdState.Refresh()
			kit.SyncEditorClones(tc.ReadEdState)
			if previewState != nil {
				previewState.Theme = th
				previewState.Refresh()
			}
		})
	}
	ui.Column().Key(itemKey+"-readcard").Style(
		s.Width(s.Fill), s.BorderWidth(1), s.Overflow(s.Clip), a.editorCardStyle(pal),
	).Children(func() {
		if resolved != "" {
			a.buildToolCardFileHeader(itemKey+"-readhdr", kit.RelativeDisplayPath(cwd, resolved), resolved, tc.ReadEdState.Buffer.String(), m)
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(theme.ColorOf(pal, codeview.SectionDivider)))
		}
		ui.Box().Key(itemKey+"-readbox").Style(s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
			if !canFold {
				kit.EditorView(kit.AcquireEditorState(itemKey, tc.ReadEdState)).Key(itemKey + "-readview").Style(s.Width(s.Fill))
				return
			}
			ui.DynamicOn(readExpanded.Get, func(exp bool) {
				if !exp && previewState != nil {
					kit.EditorView(kit.AcquireEditorState(itemKey+"-preview", previewState)).Key(itemKey + "-readview-preview").Style(s.Width(s.Fill))
					return
				}
				kit.EditorView(kit.AcquireEditorState(itemKey, tc.ReadEdState)).Key(itemKey + "-readview").Style(s.Width(s.Fill))
			})
		})
		if canFold {
			expandLabel := fmt.Sprintf(lb.ExpandAllFmt, totalLines)
			codeview.BuildExpandToggleBar(itemKey+"-read-toggle", func() string {
				if readExpanded.Get() {
					return lb.Collapse
				}
				return expandLabel
			}, readExpanded, true, reduced, func() { readExpanded.Set(!readExpanded.Peek()) })
		}
	})
	if tc.ReadEdTailNote != "" {
		ui.Text(tc.ReadEdTailNote).Style(s.FontSize(12), s.TextColor(palFaint(pal)))
	}
	return true
}

func (a *view) buildToolCardFileHeader(key, shownPath, openPath, copyText string, m locales.Messages) {
	ui.Row().Key(key).Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 6, 0, 8), s.Gap(6), s.Align(s.Center)).Children(func() {
		a.buildToolPathHeader(key+"-path", shownPath, openPath, m)
		ui.Spacer()
		if copyText != "" {
			kit.CopyPillButton(kit.CopyPillSpec{
				Key:      key + "-copy",
				Label:    func() string { return m.ToolCopyOutput() },
				Text:     func() string { return copyText },
				Height:   22,
				FontSize: 11.5,
				IconSize: 12,
			})
		}
	})
}

func (a *view) buildToolPathHeader(key, shownPath, openPath string, m locales.Messages) {
	pal := theme.Reader()
	btn := ui.ButtonBase().Key(key).Style(
		s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), s.Height(22), s.Padding(0, 5),
		s.Align(s.Center), s.Cursor(theme.ControlCursor()), s.Shrink(1), s.MinWidth(0), s.Background(s.Transparent),
		theme.StyleOf(pal, func(cur theme.Palette) s.Attr {
			hoverBg := cur.Ink.Alpha(theme.Lerp(0.06, 0.10, cur.DarkMix))
			return s.Of(
				s.Radius(cur.RSM),
				s.TextColor(cur.InkMuted),
				s.Hover(s.Background(hoverBg), s.TextColor(cur.Ink)),
				theme.HoverAttr(cur.Animating),
			)
		}),
	).Label(m.ToolOpenFileLabel(shownPath)).Tooltip(m.ToolOpenInPreviewTooltip())
	btn.Children(func() {
		ui.Text(shownPath).Style(s.Font("monospace"), s.FontSize(11.5), s.SingleLine(true)).TruncateMiddle()
	})
	btn.OnClick(func() {
		if a.host.OpenFilePreview != nil {
			a.host.OpenFilePreview(openPath)
		}
	})
}

func (a *view) buildSnippetCodeBox(key, raw string, isShell, softFill bool, maxH float32) {
	curP := theme.Reader().Peek()
	codeview.CodeBox(codeview.CodeBoxSpec{
		Key: key, Raw: raw, IsShell: isShell, IsJSON: !isShell, SoftFill: softFill, MaxHeight: maxH,
		FontFamily: a.ResolvedCodeFont(), FontSize: max(float32(11.5), a.Prefs.CodeFontSizeValue()-1),
		CodeTheme: chatmd.ReplyMarkdownTheme(a.App, curP).CodeColors, Reduced: a.ReduceMotion() || curP.Reduced,
		Labels: codeviewLabelsForLocale(ui.Untrack(ui.Current().Locale)),
	})
}
func (a *view) buildCommandCodeBox(key, cmd string, softFill bool) {
	a.buildSnippetCodeBox(key, cmd, true, softFill, 0)
}
func (a *view) buildJSONCodeBox(key string, raw json.RawMessage, softFill bool) {
	if src := strings.TrimSpace(string(raw)); src != "" && src != "{}" {
		a.buildSnippetCodeBox(key, src, false, softFill, 160)
	}
}

// buildSpecializedToolMetaRows 为协作工具、定时唤醒工具与外部插件 ToolLineRule 渲染可读的结构化键值对详情。
func (a *view) buildSpecializedToolMetaRows(sessionID, itemKey string, tc *state.ToolCallEntry, m locales.Messages) bool {
	raw := tc.EffectiveInput()
	var rows []detailKVRow
	add := func(label, val string) {
		if v := strings.TrimSpace(val); v != "" {
			rows = append(rows, detailKVRow{label: label, value: v})
		}
	}
	switch tc.Name {
	case "read_main_chat":
		add("检索词", ExtractToolJSONString(raw, "query"))
		add("方向", ExtractToolJSONString(raw, "start"))
		if ret, ok := extractToolJSONInt(tc.Details, "returned"); ok {
			tot, _ := extractToolJSONInt(tc.Details, "totalMatches")
			add("返回条数", fmt.Sprintf("%d / %d", ret, tot))
		}
	case "control_main":
		add("动作", ExtractToolJSONString(raw, "action"))
		if extractToolJSONBool(raw, "discardPlan") {
			add("清理计划", "是")
		}
		if q, ok := extractToolJSONInt(tc.Details, "queuedCount"); ok {
			add("排队消息", fmt.Sprintf("%d 条", q))
		}
		if pending, ok := extractToolJSONInt(tc.Details, "pendingChildTasks"); ok && pending > 0 {
			add("待返回子任务", fmt.Sprintf("%d 个", pending))
		}
	case "send_to_session":
		add("目标会话", cmp.Or(ExtractToolJSONString(tc.Details, "toTitle"), ExtractToolJSONString(raw, "to")))
		add("投递状态", ExtractToolJSONString(tc.Details, "fate"))
		add("消息内容", ExtractToolJSONString(raw, "message"))
	case "cron_create", "schedule_wakeup", "cron_delete", "cron_list":
		add("任务编号", ExtractToolJSONString(raw, "id"))
		add("规则", ExtractToolJSONString(raw, "cron"))
		add("原因", ExtractToolJSONString(raw, "reason"))
		add("指令", ExtractToolJSONString(raw, "prompt"))
		if sec, ok := extractToolJSONInt(raw, "delay_seconds"); ok && sec > 0 {
			add("延迟", formatDelaySecondsZH(sec))
		}
		if a.effectiveToolCallStatus(sessionID, tc) == "stopped" {
			add("状态", "已停止")
		}
	default:
		for _, f := range EvalToolExpandFields(m, tc) {
			if val := strings.TrimSpace(f.Value); val != "" {
				rows = append(rows, detailKVRow{strings.TrimSpace(f.Label), val, strings.ToLower(strings.TrimSpace(f.Kind))})
			}
		}
		if len(rows) == 0 {
			return false
		}
	}
	if len(rows) > 0 {
		a.renderToolMetaKVCard(itemKey, rows)
	}
	return true
}

func (a *view) buildPlanHandoffModelMenu(st *planCardState) {
	opts := make([]modelpicker.Option, 0, len(a.Models))
	for _, mdl := range a.Models {
		if id := strings.TrimSpace(mdl.Id); id != "" {
			opts = append(opts, modelpicker.Option{
				ID:       id,
				ModelID:  strings.TrimSpace(mdl.ModelID),
				Name:     strings.TrimSpace(mdl.Name),
				Provider: strings.TrimSpace(mdl.Provider),
				Window:   strings.TrimSpace(mdl.Window),
			})
		}
	}
	closeMenu := func() {
		st.rev.ModelMenuOpen = false
		st.mp.Close()
		st.notify(a)
	}
	modelpicker.BuildPopover(st.mp, modelpicker.Spec{
		Key:            paneScopedKey(st.cp, "plan-handoff-model-menu-"+st.reqID),
		Label:          func() string { return st.readMsgs().PlanHandoffModelAria() },
		PlainRowLabel:  true,
		AnchorOverride: &st.rev.ModelBtnHandle,
		ColumnHandle:   paneColumnHandle(a.App, st.cp),
		SelectedID: func() string {
			_ = st.revTick.Get()
			return st.rev.HandoffModel
		},
		Options:            func() []modelpicker.Option { return opts },
		FollowDefaultLabel: func() string { return st.readMsgs().PlanHandoffSameModel() },
		Placement:          overlay.PlacementTop,
		Align:              overlay.AlignEnd,
		Reduced:            st.reduced,
		OnSelect: func(modelID string) {
			st.rev.HandoffModel = strings.TrimSpace(modelID)
			closeMenu()
		},
		OnClose: closeMenu,
	})
}
