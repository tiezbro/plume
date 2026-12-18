// composer_attachments.go 实现主输入框内联附件芯片的编号、光标插入、增删双向联动、Cmd+Z 撤销恢复与语言切换同步。
package composer

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/richinput"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const composerDefaultLineHeight float32 = 20.0 / 14.0

func resolveAttachmentKind(att state.PendingAttachment) kit.AttachmentKind {
	if att.Kind != "" {
		return att.Kind
	}
	if att.IsFolder {
		return kit.AttachmentKindFolder
	}
	if att.IsImage {
		return kit.AttachmentKindImage
	}
	return kit.DetectAttachmentKind(att.Name, att.MediaType)
}

func relabelPendingAttachments(atts []state.PendingAttachment, m locales.Messages) {
	seen := make(map[kit.AttachmentKind]int, len(atts))
	for i := range atts {
		kind := resolveAttachmentKind(atts[i])
		atts[i].Kind = kind
		seen[kind]++
		atts[i].Label = kit.AttachmentDisplayName(atts[i].Name, kind, seen[kind], m)
	}
}

func ensureAttachmentLabelsFor(atts []state.PendingAttachment, m locales.Messages) {
	need := false
	for i := range atts {
		if atts[i].Kind == "" || atts[i].Label == "" {
			need = true
			break
		}
	}
	if !need {
		return
	}
	seen := make(map[kit.AttachmentKind]int, len(atts))
	for i := range atts {
		kind := resolveAttachmentKind(atts[i])
		atts[i].Kind = kind
		seen[kind]++
		if atts[i].Label == "" {
			atts[i].Label = kit.AttachmentDisplayName(atts[i].Name, kind, seen[kind], m)
		}
	}
}

func (a *view) buildInlineAttachmentChipsFor(draft *pane.ComposerDraftState, m locales.Messages) []richinput.InlineChip {
	if draft == nil || len(draft.Attachments) == 0 {
		return nil
	}
	p := theme.Reader().Peek()
	ensureAttachmentLabelsFor(draft.Attachments, m)
	chips := make([]richinput.InlineChip, len(draft.Attachments))
	for i, att := range draft.Attachments {
		ic, col := kit.AttachmentIconAndColor(att.Name, att.Kind, p)
		chips[i] = richinput.InlineChip{ID: att.Id, Label: att.Label, Icon: ic, IconColor: col, Muted: att.Bodiless}
	}
	return chips
}

func (a *view) composerChipMetrics(cardW float32) (availW, fontSize, lineH float32) {
	fontSize = a.app.Prefs.FontSizeValue()
	if fontSize <= 0 {
		fontSize = 14
	}
	lineH = composerDefaultLineHeight
	if cardW > 36 {
		availW = cardW - 36
	}
	return availW, fontSize, lineH
}

func hasImageAttachments(atts []state.PendingAttachment) bool {
	for _, att := range atts {
		if att.IsImage {
			return true
		}
	}
	return false
}

func syncInsertedChipSetFor(draft *pane.ComposerDraftState) {
	draft.SyncInsertedChips()
}

// attachPendingAttachmentsFor 为目标窗格新追加的一批附件续编同门类占位名，并在输入框光标处同步落下原子内联芯片。
func (a *view) attachPendingAttachmentsFor(cp *pane.ChatPane, added []state.PendingAttachment, locale string) {
	if len(added) == 0 {
		return
	}
	pc := a.composerBinding(cp)
	draft := pc.draft
	if locale == "" {
		locale = draft.AttachmentChips.LastLocale
	}
	if locale == "" {
		locale = i18n.Locale()
	}
	m := locales.In(locale)
	ensureAttachmentLabelsFor(draft.Attachments, m)

	// 已有附件的 Label 保持不变，只从已有同门类数量继续给新附件起名，避免打乱正文中现有标记。
	seen := make(map[kit.AttachmentKind]int, len(draft.Attachments)+len(added))
	for _, att := range draft.Attachments {
		seen[resolveAttachmentKind(att)]++
	}
	p := theme.Compute(false, theme.AccentBlue, 0)
	newChips := make([]richinput.InlineChip, len(added))
	if draft.AttachmentChips.Inserted == nil {
		draft.AttachmentChips.Inserted = map[string]bool{}
	}
	for i := range added {
		kind := resolveAttachmentKind(added[i])
		added[i].Kind = kind
		seen[kind]++
		if added[i].Label == "" {
			added[i].Label = kit.AttachmentDisplayName(added[i].Name, kind, seen[kind], m)
		}
		draft.Attachments = append(draft.Attachments, added[i])
		draft.AttachmentChips.Inserted[added[i].Id] = true
		ic, col := kit.AttachmentIconAndColor(added[i].Name, kind, p)
		newChips[i] = richinput.InlineChip{ID: added[i].Id, Label: added[i].Label, Icon: ic, IconColor: col, Muted: added[i].Bodiless}
	}
	_, fontSize, lineH := a.composerChipMetrics(0)
	draft.ComposerField.InsertChipsAtCaret(newChips, 0, fontSize, lineH, &draft.Input)
	draft.AttachmentChips.LastLocale = locale
	draft.AttachmentChips.Version++
	a.syncDraftCrossWindow(pc)
	a.app.Signals.Notify(kit.DomainComposer)
}

// insertClipboardMessageFor 将从剪贴板解码出的 Plume 图文消息插入目标窗格当前光标/选区：
// 纯图片消息复用 attachPendingAttachmentsFor；图文混排按当前草稿剩余同门类序号续编并单趟重写占位符，避免与既有芯片重名碰撞。
func (a *view) insertClipboardMessageFor(cp *pane.ChatPane, text string, added []state.PendingAttachment, oldLabels []string, locale string) {
	if len(added) == 0 {
		return
	}
	if strings.TrimSpace(text) == "" {
		a.attachPendingAttachmentsFor(cp, added, locale)
		return
	}
	pc := a.composerBinding(cp)
	draft := pc.draft
	if locale == "" {
		locale = draft.AttachmentChips.LastLocale
	}
	if locale == "" {
		locale = i18n.Locale()
	}
	m := locales.In(locale)
	ensureAttachmentLabelsFor(draft.Attachments, m)

	seen := make(map[kit.AttachmentKind]int, len(draft.Attachments)+len(added))
	for _, att := range draft.Attachments {
		seen[resolveAttachmentKind(att)]++
	}
	p := theme.Compute(false, theme.AccentBlue, 0)
	newChips := make([]richinput.InlineChip, len(added))
	if draft.AttachmentChips.Inserted == nil {
		draft.AttachmentChips.Inserted = map[string]bool{}
	}
	for i := range added {
		kind := resolveAttachmentKind(added[i])
		added[i].Kind = kind
		seen[kind]++
		added[i].Label = kit.AttachmentDisplayName(added[i].Name, kind, seen[kind], m)
		draft.Attachments = append(draft.Attachments, added[i])
		draft.AttachmentChips.Inserted[added[i].Id] = true
		ic, col := kit.AttachmentIconAndColor(added[i].Name, kind, p)
		newChips[i] = richinput.InlineChip{ID: added[i].Id, Label: added[i].Label, Icon: ic, IconColor: col, Muted: added[i].Bodiless}
	}
	rewritten := rewritePastedChipPlaceholders(text, oldLabels, newChips)
	_, fontSize, lineH := a.composerChipMetrics(0)
	draft.ComposerField.InsertMarkdownWithChipsAtCaret(rewritten, newChips, 0, fontSize, lineH, &draft.Input)
	draft.AttachmentChips.LastLocale = locale
	draft.AttachmentChips.Version++
	// 若本次粘贴覆盖了选区内原有芯片，立即对账卸载被覆盖附件并原地顺延编号。
	a.reconcileAttachmentsFromEditorFor(locale, pc, 0)
	a.syncDraftCrossWindow(pc)
	a.app.Signals.Notify(kit.DomainComposer)
}

func rewritePastedChipPlaceholders(text string, oldLabels []string, newChips []richinput.InlineChip) string {
	oldChips := make([]richinput.InlineChip, 0, len(newChips))
	for i, ch := range newChips {
		lbl := ""
		if i < len(oldLabels) {
			lbl = strings.TrimSpace(oldLabels[i])
		}
		if lbl == "" {
			lbl = ch.Label
		}
		if lbl != "" {
			oldChips = append(oldChips, richinput.InlineChip{ID: strconv.Itoa(i), Label: lbl})
		}
	}
	placed := make([]bool, len(newChips))
	hits := richinput.ScanChipPlaceholders(text, oldChips)
	var body strings.Builder
	cursor := 0
	for _, hit := range hits {
		body.WriteString(text[cursor:hit.Start])
		if idx, err := strconv.Atoi(hit.Chip.ID); err == nil && idx >= 0 && idx < len(newChips) {
			body.WriteString(richinput.PlaceholderFor(newChips[idx].Label))
			placed[idx] = true
		} else {
			body.WriteString(text[hit.Start:hit.End])
		}
		cursor = hit.End
	}
	body.WriteString(text[cursor:])
	rewritten := body.String()

	var missing strings.Builder
	for i, ch := range newChips {
		if placed[i] {
			continue
		}
		missing.WriteString(richinput.PlaceholderFor(ch.Label))
	}
	if missing.Len() == 0 {
		return rewritten
	}
	if rewritten == "" {
		return missing.String()
	}
	firstRune, _ := utf8.DecodeRuneInString(rewritten)
	if !unicode.IsSpace(firstRune) && firstRune != '【' {
		missing.WriteByte(' ')
	}
	missing.WriteString(rewritten)
	return missing.String()
}

func (a *view) buildComposerChipCopyDataFor(pc paneComposer, plain string, chipIDs []string, msgs locales.Messages) (transfer.Data, bool) {
	if a.host.BuildMessageClipboardData == nil || len(chipIDs) == 0 {
		return transfer.Data{}, false
	}
	var imgs []llm.Content
	for _, id := range chipIDs {
		att, ok := findAttachmentByID(pc.draft.Attachments, id)
		if !ok || !att.IsImage || att.Loading || strings.TrimSpace(att.MediaPath) == "" {
			continue
		}
		imgs = append(imgs, llm.Content{
			Type:       "image",
			MediaType:  att.MediaType,
			Path:       att.MediaPath,
			Name:       att.Name,
			Label:      att.Label,
			SourcePath: att.SourcePath,
		})
	}
	if len(imgs) == 0 {
		return transfer.Data{}, false
	}
	return a.host.BuildMessageClipboardData(plain, imgs, nil, "", msgs)
}

// reconcileAttachmentsFromEditorFor 仅在用户主动编辑目标窗格输入框时触发：
// 撤销带回已卸芯片从暂存池捞回；已落位芯片消失则卸载并重编剩余同门类序号。
func (a *view) reconcileAttachmentsFromEditorFor(locale string, pc paneComposer, cardW float32) {
	draft := pc.draft
	if len(draft.Attachments) == 0 && len(draft.AttachmentChips.Detached) == 0 {
		return
	}
	m := locales.In(locale)
	present := draft.ComposerField.PresentChipIDs()
	presentSet := make(map[string]bool, len(present))
	for _, id := range present {
		presentSet[id] = true
	}

	activeByID := make(map[string]state.PendingAttachment, len(draft.Attachments))
	for _, att := range draft.Attachments {
		activeByID[att.Id] = att
	}

	changed := false
	var restored []state.PendingAttachment
	for _, id := range present {
		if _, active := activeByID[id]; active {
			continue
		}
		if det, ok := draft.AttachmentChips.Detached[id]; ok {
			restored = append(restored, det)
			delete(draft.AttachmentChips.Detached, id)
			activeByID[id] = det
			changed = true
		}
	}

	var next []state.PendingAttachment
	if len(restored) > 0 {
		addedSet := make(map[string]bool, len(activeByID))
		for _, id := range present {
			if att, ok := activeByID[id]; ok && !addedSet[id] {
				next = append(next, att)
				addedSet[id] = true
			}
		}
		for _, att := range draft.Attachments {
			if addedSet[att.Id] {
				continue
			}
			if draft.AttachmentChips.Inserted[att.Id] {
				stashDetachedAttachmentFor(draft, att)
				continue
			}
			next = append(next, att)
			addedSet[att.Id] = true
		}
	} else {
		next = make([]state.PendingAttachment, 0, len(draft.Attachments))
		for _, att := range draft.Attachments {
			if draft.AttachmentChips.Inserted[att.Id] && !presentSet[att.Id] {
				stashDetachedAttachmentFor(draft, att)
				changed = true
				continue
			}
			next = append(next, att)
		}
	}

	syncInsertedChipSetFor(draft)
	if !changed {
		return
	}
	relabelPendingAttachments(next, m)
	draft.Attachments = next
	draft.AttachmentChips.Version++
	availW, fontSize, lineH := a.composerChipMetrics(cardW)
	chips := a.buildComposerInlineChipsFor(draft, m)
	draft.ComposerField.SyncChipsInDoc(chips, false, availW, fontSize, lineH, &draft.Input)
	a.syncDraftCrossWindow(pc)
	a.app.Signals.Notify(kit.DomainComposer)
}

func stashDetachedAttachmentFor(draft *pane.ComposerDraftState, att state.PendingAttachment) {
	if draft.AttachmentChips.Detached == nil {
		draft.AttachmentChips.Detached = map[string]state.PendingAttachment{}
	}
	draft.AttachmentChips.Detached[att.Id] = att
}

// detachAttachmentFor 从顶部图片条 × 或芯片右键「移除」卸下指定附件，同步删除正文芯片并重编剩余序号。
func (a *view) detachAttachmentFor(locale string, pc paneComposer, cardW float32, id string) {
	if id == "" {
		return
	}
	draft := pc.draft
	next := make([]state.PendingAttachment, 0, len(draft.Attachments))
	removed := false
	for _, att := range draft.Attachments {
		if att.Id == id {
			stashDetachedAttachmentFor(draft, att)
			delete(draft.AttachmentChips.Inserted, id)
			removed = true
			continue
		}
		next = append(next, att)
	}
	if !removed {
		return
	}
	m := locales.In(locale)
	relabelPendingAttachments(next, m)
	draft.Attachments = next
	draft.AttachmentChips.Version++
	availW, fontSize, lineH := a.composerChipMetrics(cardW)
	chips := a.buildComposerInlineChipsFor(draft, m)
	draft.ComposerField.SyncChipsInDoc(chips, true, availW, fontSize, lineH, &draft.Input)
	syncInsertedChipSetFor(draft)
	a.syncDraftCrossWindow(pc)
	a.app.Signals.Notify(kit.DomainComposer)
}

// syncAttachmentLocaleOnChangeFor 在界面语言切换时重算自动编号占位名并原地改写正文芯片。
func (a *view) syncAttachmentLocaleOnChangeFor(loc string, pc paneComposer, cardW float32) {
	draft := pc.draft
	if loc == "" || loc == draft.AttachmentChips.LastLocale {
		return
	}
	prev := draft.AttachmentChips.LastLocale
	draft.AttachmentChips.LastLocale = loc
	if prev == "" || len(draft.Attachments) == 0 {
		return
	}
	m := locales.In(loc)
	relabelPendingAttachments(draft.Attachments, m)
	draft.AttachmentChips.Version++
	availW, fontSize, lineH := a.composerChipMetrics(cardW)
	chips := a.buildComposerInlineChipsFor(draft, m)
	draft.ComposerField.SyncChipsInDoc(chips, false, availW, fontSize, lineH, &draft.Input)
	a.syncDraftCrossWindow(pc)
}

func findAttachmentByID(atts []state.PendingAttachment, id string) (state.PendingAttachment, bool) {
	for _, att := range atts {
		if att.Id == id {
			return att, true
		}
	}
	return state.PendingAttachment{}, false
}
func (a *view) checkSentPathExists(m locales.Messages, label, name, srcPath string) bool {
	if strings.TrimSpace(srcPath) == "" {
		return false
	}
	if _, err := os.Stat(srcPath); err != nil {
		if label == "" {
			label = name
		}
		a.app.PushToast(ui.Toast{Title: m.ChatAttachmentGoneToast(label), Type: "warning"})
		return false
	}
	return true
}

func (a *view) appendPluginDollarCommandItems(out []state.AcItem, m locales.Messages, q string) []state.AcItem {
	if a.host.DollarCommands == nil {
		return out
	}
	for _, entry := range a.host.DollarCommands(m) {
		_, hitName := acMatchScore(q, entry.Name)
		_, hitDesc := acMatchScore(q, entry.Description)
		if q != "" && !hitName && !hitDesc {
			continue
		}
		subtitle := entry.Description
		if entry.ArgumentHint != "" && subtitle != "" {
			subtitle = entry.ArgumentHint + " · " + subtitle
		} else if subtitle == "" {
			subtitle = entry.ArgumentHint
		}
		out = append(out, state.AcItem{
			Id: "ext-dollar-" + entry.Source + "-" + entry.Name, GroupKey: "custom", Group: m.CmdGroupCustom(),
			Kind: state.AcKindCommand, Title: "$" + entry.Name, Subtitle: subtitle,
			Badge: entry.Source, Insert: "$" + entry.Name, CommandName: entry.Name, Icon: icons.Terminal,
		})
	}
	return out
}

func composerLivePlaceholderFor(m locales.Messages, running bool, cp *pane.ChatPane, cardW float32) string {
	return composerPlaceholderWithApprovalFor(m, running, false, cp, cardW)
}

func (a *view) waitingApprovalForPane(pc paneComposer) bool {
	if a == nil || a.app == nil {
		return false
	}
	a.watchDomains(kit.DomainOverlays, kit.DomainChat)
	if chattools.ApprovalBannerSuppressesInlineCard(a.app, pc.cp) {
		return true
	}
	if len(a.app.AgentRuntime.Approvals) == 0 {
		return false
	}
	sid := pc.sid()
	for _, pa := range a.app.AgentRuntime.Approvals {
		if pa != nil && pa.Kind == statewf.RequestKindPlan && (pa.Req.SessionID == "" || (sid != "" && pa.Req.SessionID == sid)) {
			return true
		}
	}
	return false
}

func composerPlaceholderFor(m locales.Messages, running bool, cp *pane.ChatPane) string {
	return composerPlaceholderWithApprovalFor(m, running, false, cp, 0)
}

func composerPlaceholderWithApprovalFor(m locales.Messages, running, waitingApproval bool, cp *pane.ChatPane, cardW float32) string {
	if cp != nil && cp.Child.SteerMode && cp.Composer.PlaceholderOverride != "" {
		return cp.Composer.PlaceholderOverride
	}
	if waitingApproval {
		return m.ChatComposerPlaceholderApproval()
	}
	if running {
		if (cp == nil || !cp.Child.SteerMode) && cardW > 0 && cardW < 460 {
			return m.ChatComposerPlaceholderSteerCompact()
		}
		return m.ChatComposerPlaceholderSteerFull()
	}
	if cp != nil && cp.Composer.PlaceholderOverride != "" {
		return cp.Composer.PlaceholderOverride
	}
	return m.ChatComposerPlaceholder()
}

func (a *view) previewImageAttachmentFor(paneID string, atts []state.PendingAttachment, att state.PendingAttachment) {
	var lb []state.LightboxImage
	idx := -1
	for _, item := range atts {
		if !item.IsImage {
			continue
		}
		if item.Id == att.Id {
			idx = len(lb)
		}
		lb = append(lb, state.LightboxImage{Title: item.Name, Path: item.MediaPath, FromBubble: true})
	}
	if idx >= 0 {
		a.app.OpenImageLightboxFor(paneID, lb, idx)
	}
}
func (a *view) buildDisabledComposerInput(pc paneComposer, placeholder string, fontSize, lineH float32) {
	ui.Box().Key(pc.scoped("composer-input-disabled")).Style(s.Width(s.Fill), s.MinHeight(max(float32(56), lineH*2+24)), s.Padding(12, 16), s.Opacity(0.55)).Children(func() {
		ui.Text(placeholder).Style(s.FontSize(fontSize), s.LineHeight(lineH/max(1, fontSize)), s.TextColor(palFaint(theme.Reader())))
	})
}
func fallbackComposerCardW(outerW, maxW float32, centered, narrowPad bool, compEl *ui.Element) float32 {
	switch {
	case narrowPad:
		return min(maxW, max(float32(0), outerW-32))
	case centered && outerW > 0:
		return min(maxW, max(float32(0), outerW-48))
	case centered && compEl != nil && compEl.Valid():
		return compEl.Bounds().W
	case outerW > 0:
		pl, pr := kit.ChatColumnInsets(outerW, maxW)
		return min(maxW, max(float32(0), outerW-pl-pr))
	default:
		return 0
	}
}

func (a *view) isPathInWorkspaceFor(sid, target string) bool {
	if target == "" {
		return false
	}
	if cwd := a.app.SessionCWD(sid); cwd != "" && pathWithinDir(target, cwd) {
		return true
	}
	if proj := a.app.ProjectForSession(sid); proj != nil {
		for _, extra := range proj.ExtraFolders() {
			if pathWithinDir(target, extra) {
				return true
			}
		}
	}
	return false
}
func pathWithinDir(target, dir string) bool {
	absDir, err1 := filepath.Abs(dir)
	absTarget, err2 := filepath.Abs(target)
	if err1 != nil || err2 != nil {
		return false
	}
	if real, err := filepath.EvalSymlinks(absDir); err == nil && real != "" {
		absDir = real
	}
	if real, err := filepath.EvalSymlinks(absTarget); err == nil && real != "" {
		absTarget = real
	}
	rel, err := filepath.Rel(filepath.Clean(absDir), filepath.Clean(absTarget))
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}
