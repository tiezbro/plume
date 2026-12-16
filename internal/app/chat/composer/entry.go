// entry.go 定义 composer 原子业务包的控制器视图壳与对外公开入口。
package composer

import (
	"math"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/chat/modelmenu"
	chatrun "plume/internal/app/chat/running"
	chattools "plume/internal/app/chat/tools"
	"plume/internal/app/chat/transcript/cards"
	"plume/internal/app/state"
	"plume/internal/app/state/anim"
	stateplugins "plume/internal/app/state/extensions/plugins"
	"plume/internal/app/state/kit"
	"plume/internal/app/state/kit/pane"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/ui/tokens/theme"
)

// ChromeHost 封装输入框嵌入的子域宿主、顶底栏扩展槽与设置入口回调（10 字段）。
type ChromeHost struct {
	ModelMenu                   *modelmenu.Host
	Running                     *chatrun.Host
	Tools                       *chattools.Host
	Cards                       *cards.Host
	BuildSetupStatusBar         func()
	BuildComposerExtWidgets     func()
	BuildComposerWorkspaceBar   func()
	EffectivePermissionLabelFor func(m locales.Messages, cwd string) string
	OpenCommandsSettings        func()
	SelectSettingsProvider      func(id string)
}

// MediaHost 封装输入框附件、剪贴板贴图、引文移除与补全数据源回调（8 字段）。
type MediaHost struct {
	AddAttachmentsFromDialog func(cp *pane.ChatPane)
	TryPasteClipboardImage   func(cp *pane.ChatPane) bool
	RemoveQuote              func(id string)
	MediaThumbBitmapState    func(path string, maxSide int) (*ui.Bitmap, bool)
	OpenFilePreview          func(path string)
	CopyImageToClipboard     func(path string) error
	CurrentScopeRoots        func() []string
	EngineSlashCommands      func(agentID, cwd string) []commands.Entry
}

// SessionSyncHost 封装输入框跨窗口草稿同步、会话跳转、计划模式与快捷键转发回调。
type SessionSyncHost struct {
	NotifyPopoutWindows      func()
	ShowSession              func(id string)
	OpenSession              func(id string)
	FocusPane                func(target *state.ChatPane)
	DisposeSessionView       func(v *state.SessionView)
	SyncSessionWindowDraft   func(sessionID string)
	PushDraftToSessionWindow func(sessionID, text string)
	TogglePlanMode           func(cp *pane.ChatPane)
	HandleGlobalKey          func(mods ui.Modifiers, key ui.Key) bool
}

// TurnQueueHost 封装输入框消息提交、停机控制与待发队列重排操作回调（10 字段）。
type TurnQueueHost struct {
	SubmitComposer                func(raw string, later bool, setText func(string))
	SubmitPopoutComposer          func(sessionID, raw string, later bool, setText func(string))
	SendMessageToViewWithDelivery func(
		v *state.SessionView, allowCreate bool, raw string,
		atts []state.PendingAttachment, qs []state.DraftQuote,
		deliver commands.Delivery, later bool,
	) bool
	StopCurrent             func()
	StopSession             func(sessionID string)
	MoveQueueItem           func(v *state.SessionView, itemID string, delta int)
	PromoteQueueItemToSteer func(v *state.SessionView, itemID string)
	SendQueueItemNow        func(v *state.SessionView, itemID string)
	RemoveQueueItem         func(v *state.SessionView, itemID string)
	EditQueueItem           func(v *state.SessionView, itemID string)
}

// PluginSlotsHost 封装输入框上方扩展槽、工具栏项、提示条、@提及、斜杠/美元命令与排队动作的插件窄回调契约。
type PluginSlotsHost struct {
	ComposerAboveSignature func() string
	BuildComposerAbove     func(locales.Messages, stateplugins.ComposerAboveReq)
	BuildComposerItems     func(sessionID string) bool
	HasComposerHint        func(sessionID string) bool
	BuildComposerHint      func(sessionID string) bool
	HasMentionProviders    func() bool
	MentionRevision        func() uint64
	MentionItems           func(stateplugins.MentionQuery, locales.Messages) []stateplugins.MentionItem
	HasCommandProviders    func() bool
	SlashCommands          func(locales.Messages) []commands.Entry
	ExecuteSlashCommand    func(sessionID, name, args string) bool
	DollarCommands         func(locales.Messages) []commands.Entry
	ExecuteDollarCommand   func(sessionID, name, args string) bool
	QueueActions           func(stateplugins.QueueActionReq, locales.Messages) []stateplugins.QueueActionItem
}

// Host 组合 composer 包所需的正交跨业务域子契约与插件窄槽位契约。
type Host struct {
	ChromeHost
	MediaHost
	SessionSyncHost
	TurnQueueHost
	PluginSlotsHost
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

// syncDraftCrossWindow 根据窗格归属执行主窗与独立会话窗的双向草稿同步。
func (a *view) syncDraftCrossWindow(pc paneComposer) {
	sid := pc.sid()
	if sid == "" {
		return
	}
	if pc.cp.IsPopout() {
		if a.host.SyncSessionWindowDraft != nil {
			a.host.SyncSessionWindowDraft(sid)
			a.signals.Notify(kit.DomainComposer)
		}
		return
	}
	if a.host.PushDraftToSessionWindow != nil {
		a.host.PushDraftToSessionWindow(sid, pc.draft.Input)
		if sw := a.sessionWindows()[sid]; sw != nil && !sw.Closing {
			a.signals.Notify(kit.DomainComposer)
		}
	}
}
func (a *view) openAttachmentsDialogFor(pc paneComposer) {
	if a.host.AddAttachmentsFromDialog != nil {
		a.host.AddAttachmentsFromDialog(pc.cp)
	}
}
func (a *view) tryPasteClipboardImageFor(pc paneComposer) bool {
	if a.host.TryPasteClipboardImage != nil {
		return a.host.TryPasteClipboardImage(pc.cp)
	}
	return false
}

func (a *view) hasModelForPane(pc paneComposer) bool {
	if pc.cp != nil && pc.cp.IsPrimary() && !a.composer.Panes.IsSplit() {
		_, ok := a.activeModel()
		return ok
	}
	_, ok := a.modelForPane(pc.cp)
	return ok
}

func (a *view) submitComposerForPane(pc paneComposer, targetView *state.SessionView, later bool) {
	sid := pc.sid()
	if a.guardUnsupportedCompactFor(sid, pc.draft.Input) {
		return
	}
	if pc.cp.IsPopout() {
		if a.host.SubmitPopoutComposer != nil {
			a.host.SubmitPopoutComposer(sid, pc.draft.Input, later, func(s string) { pc.draft.ComposerField.SetMarkdown(s, &pc.draft.Input) })
		}
		return
	}
	if !pc.cp.IsChild() {
		if a.host.FocusPane != nil {
			a.host.FocusPane(pc.cp)
		}
		if a.host.SubmitComposer != nil {
			if pc.draft.ComposerLastCentered && (strings.TrimSpace(pc.draft.Input) != "" || len(pc.draft.Attachments) > 0 || len(pc.draft.Quotes) > 0) {
				pc.draft.ComposerFlightPending = true
			}
			a.host.SubmitComposer(pc.draft.Input, later, func(s string) { pc.draft.ComposerField.SetMarkdown(s, &pc.draft.Input) })
		}
		return
	}
	raw := pc.draft.Input
	if pc.cp.Child.ComposerDisabled || (strings.TrimSpace(raw) == "" && len(pc.draft.Attachments) == 0 && len(pc.draft.Quotes) == 0) || pc.draft.HasLoadingAttachments() {
		return
	}
	clearDraft := func() {
		pc.draft.ComposerField.SetMarkdown("", &pc.draft.Input)
		pc.draft.Attachments, pc.draft.Quotes, pc.draft.QuotePreviewID = nil, nil, ""
		pc.draft.AttachmentChips.Reset()
		pc.draft.QuoteChips.Reset()
		pc.ac.Open, pc.ac.Items, pc.ac.SlashWasActive = false, nil, false
		*pc.histCursor, pc.draft.InputHistoryBackup = -1, ""
		a.signals.Notify(kit.DomainComposer, kit.DomainOverlays)
	}
	if inv, ok := commands.ParseInvocation(strings.TrimSpace(raw)); ok {
		slashHit := inv.Trigger == '/' && a.host.ExecuteSlashCommand != nil && a.host.ExecuteSlashCommand(sid, inv.Name, inv.Rest)
		dollarHit := inv.Trigger == '$' && a.host.ExecutePluginDollarCommand(sid, inv.Name, inv.Rest)
		if slashHit || dollarHit {
			clearDraft()
			return
		}
	}
	if targetView == nil || targetView.Loading || targetView.Disposed || targetView.Truncating {
		return
	}
	if targetView.Compacting {
		a.pushToast(ui.Toast{Title: locales.CompactInProgressSendError(), Type: "error"})
		return
	}
	if (pc.cp.Child.SteerMode && targetView.Cancel == nil) || a.host.SendMessageToViewWithDelivery == nil || !a.canSubmitToSession(sid) {
		return
	}
	atts, qs := append([]state.PendingAttachment(nil), pc.draft.Attachments...), append([]state.DraftQuote(nil), pc.draft.Quotes...)
	deliver := commands.Delivery("")
	if pc.cp.Child.SteerMode {
		deliver, later = commands.DeliverySteer, false
	}
	if a.host.SendMessageToViewWithDelivery(targetView, false, raw, atts, qs, deliver, later) {
		clearDraft()
	}
}

// ApplyScannedLocalExtensions 将后台扫描得到的本地命令与技能写回当前上下文缓存。
func ApplyScannedLocalExtensions(a *state.App, extKey string, cmds []commands.DiskCommand, skills []state.LocalSkill) {
	newView(a, nil).applyScannedLocalExtensions(extKey, cmds, skills)
}

// ApplySessionProjectForClear 在 /clear 新建会话时继承原会话的项目归属。
func ApplySessionProjectForClear(a *state.App, sessionID string) {
	newView(a, nil).applySessionProjectForClear(sessionID)
}
func BuildAutocompleteItems(a *state.App, h *Host, m locales.Messages, trig state.ComposerTrigger, now time.Time) []state.AcItem {
	v := newView(a, h)
	return v.buildAutocompleteItemsFor(v.composerBinding(a.ActivePane()), m, trig, now)
}
func BuildComposer(a *state.App, h *Host, centered bool) {
	newView(a, h).buildComposerFor(centered, a.ActivePane())
}

// BuildComposerFor 为指定 ChatPane 渲染会话与键隔离的底部输入框卡片（含插件扩展槽与子窗格精简）。
func BuildComposerFor(a *state.App, h *Host, cp *pane.ChatPane) {
	newView(a, h).buildComposerFor(false, cp)
}

// BuildComposerCenteredFor 为指定 ChatPane 渲染居中欢迎页或底部停靠形态的输入框卡片。
func BuildComposerCenteredFor(a *state.App, h *Host, centered bool, cp *pane.ChatPane) {
	newView(a, h).buildComposerFor(centered, cp)
}

// BuildComposerAutocompletePopover 在主窗口当前激活窗格挂载输入框自动补全浮层（委托至 BuildComposerAutocompletePopoverFor）。
func BuildComposerAutocompletePopover(a *state.App, h *Host) {
	BuildComposerAutocompletePopoverFor(a, h, a.MainWindow(), a.ActivePaneScope())
}

// BuildComposerAutocompletePopoverFor 为指定窗口与持久窗格作用域挂载独立输入框自动补全浮层，确保分屏与副窗互不串扰。
func BuildComposerAutocompletePopoverFor(a *state.App, h *Host, win *state.WindowScope, ps *state.PaneScope) {
	newView(a, h).buildComposerAutocompletePopoverFor(win, ps)
}
func CaptureComposerExpandSnapshot(a *state.App, raw string) (ComposerExpandSnapshot, bool) {
	return newView(a, nil).captureComposerExpandSnapshotForSession(a.CurrentID, raw)
}
func ClearComposerDraft(a *state.App, h *Host, setText func(string)) {
	newView(a, h).clearComposerDraft(setText)
}

// ClearComposerTextOnly 仅清空输入框文本与自动补全态，保留附件与引用。
func ClearComposerTextOnly(a *state.App, h *Host, setText func(string)) {
	newView(a, h).clearComposerTextOnly(setText)
}
func CurrentContextUsage(a *state.App, h *Host) (state.ContextUsageInfo, bool) {
	return newView(a, h).currentContextUsage()
}

// ContextUsageForSession 返回指定会话的上下文窗口用量与多色分段明细（供主窗与独立窗复用）。
func ContextUsageForSession(a *state.App, h *Host, sessionID string) (state.ContextUsageInfo, bool) {
	return newView(a, h).contextUsageForSession(sessionID)
}
func EnsureLocalExtensionsLoaded(a *state.App, h *Host) { newView(a, h).ensureLocalExtensionsLoaded() }
func EnsureWorkspaceFilesLoaded(a *state.App, h *Host)  { newView(a, h).ensureWorkspaceFilesLoaded() }

// FinishAsyncComposerSend 在主窗口异步命令展开完成后精准解除发起端 Expanding 并校验完整草稿后发送。
func FinishAsyncComposerSend(
	a *state.App,
	h *Host,
	originAc *state.ComposerAutocompleteState,
	extKey, targetID string,
	targetView *state.SessionView,
	initialInput string,
	atts []state.PendingAttachment,
	qs []state.DraftQuote,
	later bool,
	res ComposerExpandResult,
) {
	newView(a, h).finishAsyncComposerSend(originAc, extKey, targetID, targetView, initialInput, atts, qs, later, res)
}

// HandleAutocompleteKey 处理主输入框激活时的自动补全键盘导航与确认事件。
func HandleAutocompleteKey(a *state.App, h *Host, key ui.Key, mods ui.Modifiers) bool {
	return newView(a, h).handleAutocompleteKeyFor(newView(a, h).composerBinding(a.ActivePane()), key, mods)
}

// ApplyAutocompleteFromClick 将点击选中的自动补全项应用到输入框或直接执行内置命令。
func ApplyAutocompleteFromClick(a *state.App, h *Host, item state.AcItem) {
	v := newView(a, h)
	v.applyAutocompleteFromClickFor(v.composerBinding(a.CurrentWindow().AnchorPane()), item)
}

// ActiveCommandArgHint 返回当前输入斜杠命令的参数提示（名称、提示文案与是否命中）。
func ActiveCommandArgHint(a *state.App, h *Host, m locales.Messages) (string, string, bool) {
	v := newView(a, h)
	return v.activeCommandArgHintFor(m, v.composerBinding(a.ActivePane()))
}
func InvalidateAutocompleteCaches(a *state.App) {
	newView(a, nil).invalidateAutocompleteCaches()
}

// RefreshLocalExtensions 刷新当前工作区与全局目录的自定义命令与技能缓存。
func RefreshLocalExtensions(a *state.App, h *Host, force bool) {
	newView(a, h).refreshLocalExtensions(force)
}

// ApplyCompletionInsert 替换输入框中的补全区间并返回新文本与光标位置。
func ApplyCompletionInsert(text string, startRune, endRune int, baseInsert string) (next string, cursorRunes int) {
	return applyCompletionInsert(text, startRune, endRune, baseInsert)
}

// AttachPendingAttachments 为新追加的一批附件编号并在主输入框光标处落下内联芯片。
func AttachPendingAttachments(a *state.App, h *Host, added []state.PendingAttachment, locale string) {
	newView(a, h).attachPendingAttachmentsFor(a.ActivePane(), added, locale)
}

// AttachPendingAttachmentsFor 为指定 ChatPane 追加附件编号并在光标处落下内联芯片。
func AttachPendingAttachmentsFor(a *state.App, h *Host, cp *pane.ChatPane, added []state.PendingAttachment, locale string) {
	newView(a, h).attachPendingAttachmentsFor(cp, added, locale)
}

// OpenSentAttachmentTarget 执行已发消息内联附件芯片的左键打开或预览动作（默认当前会话工作区）。
func OpenSentAttachmentTarget(a *state.App, h *Host, target kit.SentAttachment, onPreviewImage func()) {
	newView(a, h).openSentAttachmentTargetFor(a.CurrentID, target, onPreviewImage)
}

// OpenSentAttachmentTargetFor 执行指定会话已发消息内联附件芯片的左键打开或预览动作。
func OpenSentAttachmentTargetFor(a *state.App, h *Host, sessionID string, target kit.SentAttachment, onPreviewImage func()) {
	newView(a, h).openSentAttachmentTargetFor(sessionID, target, onPreviewImage)
}

// BuildSentAttachmentContextMenu 构建已发消息附件芯片的只读右键菜单（与输入框同源，无剪切/移除项）。
func BuildSentAttachmentContextMenu(a *state.App, h *Host, target kit.SentAttachment, onPreviewImage func(), menu *ui.Menu) {
	newView(a, h).buildSentAttachmentContextMenu(target, onPreviewImage, nil, menu)
}
func palInk(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Ink })
}
func palMuted(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.InkMuted })
}
func palFaint(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.InkFaint })
}
func palIcon(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Icon })
}
func palIconMuted(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.IconMuted })
}
func palAccent(r ui.Reader[theme.Palette]) func() s.Color {
	return theme.ColorOf(r, func(p theme.Palette) s.Color { return p.Accent })
}
func (a *view) composerSessionRole(pc paneComposer) (isSubsession, isSidechat bool) {
	if sid := pc.sid(); sid != "" {
		if sum, ok := a.findSession(sid); ok {
			return sum.SessionKind() != session.SessionKindTop || (pc.cp != nil && pc.cp.IsChild()), strings.TrimSpace(sum.Owner) == "plume.side-chat"
		}
	}
	if pc.cp != nil && pc.cp.IsChild() {
		return true, strings.HasPrefix(strings.ToLower(pc.cp.ID), "sidechat")
	}
	return false, false
}

func composerDraftMatches(d *pane.ComposerDraftState, wantText string, wantAtts []state.PendingAttachment, wantQuotes []state.DraftQuote) bool {
	curText := d.Input
	if d.PendingDraftSet {
		curText = d.PendingDraft
	}
	return curText == wantText && slices.Equal(d.Attachments, wantAtts) && state.DraftQuotesEqual(d.Quotes, wantQuotes)
}

const (
	composerAuxSpringDur   = 150 * time.Millisecond
	composerAuxFadeInDur   = 130 * time.Millisecond
	composerAuxFadeInStart = float32(0.20)
)

// buildComposerAuxSlot 收拢底部常驻输入框上方的跨会话辅助条（HandedOffStrip、底部停靠计划卡、内联待办与排队消息条）：
// - 无辅助条时严格 0px 占位不引入空白缝隙；
// - 跨会话切换时旧卡同步卸载零残影，槽高沿 150ms 临界阻尼弹簧平滑收放，新辅助条伴随 130ms 轻淡入；
// - ReduceMotion 启用时严格 0ms 单帧到位，同会话交互走原生流式布局不受二次延迟。
func (a *view) buildComposerAuxSlot(
	pc paneComposer,
	pal ui.Reader[theme.Palette],
	centered, isChild bool,
	currentView func() *state.SessionView,
	resolveOuterW func() float32,
) {
	c := ui.Current()
	readRed := a.reducedReader(pal)
	auxSpring := ui.Animation{
		Spring:    ui.SpringOptions{Duration: composerAuxSpringDur, Bounce: 0},
		NonMotion: true,
	}
	fadeSpec := ui.Animation{Duration: composerAuxFadeInDur, Ease: anim.EasePlumeOut, NonMotion: true}

	type auxSessKey struct {
		sv       *state.SessionView
		sid, loc string
	}
	viewKeyMemo := ui.NewMemo(func() auxSessKey {
		a.watchDomains(kit.DomainChat, kit.DomainLayout)
		if sv := currentView(); sv != nil {
			return auxSessKey{sv: sv, sid: pc.sid(), loc: c.Locale()}
		}
		return auxSessKey{}
	})
	queueViewMemo := ui.NewMemo(func() *state.SessionView {
		a.watchDomains(kit.DomainChat, kit.DomainLayout)
		return currentView()
	})
	suppressTodo := func() bool { return a.approvalBannerSuppressesInlineCard(pc.cp) }
	type auxFlags struct{ handedOff, planOrTodo, queue bool }
	auxFlagsMemo := ui.NewMemo(func() auxFlags {
		ho, pt, q := a.composerAuxFlags(pc, centered, isChild, currentView, suppressTodo)
		return auxFlags{ho, pt, q}
	})
	hasAuxMemo := ui.NewMemo(func() bool {
		f := auxFlagsMemo.Get()
		return f.handedOff || f.planOrTodo || f.queue
	})

	auxHeightAnim := ui.NewAnimated(float32(0), auxSpring)
	auxFadeAnim := ui.NewAnimated(float32(1), fadeSpec)
	auxSpringActive := ui.NewSignal(false)
	var innerSize ui.Reader[ui.Size]
	lastAuxH := float32(0)
	lastSpringTarget := float32(-1)
	prevSpringCur := float32(-1)
	springWaitLayout := false

	settleLoop := ui.OnFrame(func(_ ui.Frame) bool {
		if !auxSpringActive.Peek() {
			pc.cp.AuxSlotAnimating = false
			return false
		}
		target := float32(0)
		if innerSize != nil {
			target = max(float32(0), innerSize.Peek().Height)
		}
		if springWaitLayout {
			springWaitLayout = false
			lastSpringTarget = target
			prevSpringCur = auxHeightAnim.Peek()
			if ui.Untrack(readRed) {
				auxHeightAnim.Jump(target)
			} else {
				auxHeightAnim.Animate(target, auxSpring)
			}
			return true
		}
		if math.Abs(float64(target-lastSpringTarget)) > 0.5 {
			lastSpringTarget = target
			prevSpringCur = auxHeightAnim.Peek()
			if ui.Untrack(readRed) {
				auxHeightAnim.Jump(target)
			} else {
				auxHeightAnim.Animate(target, auxSpring)
			}
			return true
		}
		cur := auxHeightAnim.Peek()
		velSmall := prevSpringCur >= 0 && math.Abs(float64(cur-prevSpringCur)) <= 0.15
		prevSpringCur = cur
		if velSmall && math.Abs(float64(cur-target)) <= 0.5 {
			lastAuxH = target
			auxSpringActive.Set(false)
			pc.cp.AuxSlotAnimating = false
			if pc.cp.DockSnapPending {
				pc.cp.DockSnapPending = false
				h := pc.cp.EnsureComposerDockH().Peek()
				c.Post(func() { pc.cp.CompleteDockSnap(h) })
			}
			return false
		}
		return true
	})
	settleLoop.Stop()
	ui.OnCleanup(func() {
		settleLoop.Stop()
		pc.cp.AuxSlotAnimating = false
	})

	initKey := ui.Untrack(viewKeyMemo.Get)
	lastSV, lastSID := initKey.sv, initKey.sid
	firstSessWatch := true
	ui.Watch(viewKeyMemo.Get, func(cur, _ auxSessKey) {
		if firstSessWatch {
			firstSessWatch = false
			return
		}
		switched := cur.sv != nil && lastSV != nil && cur.sv != lastSV && cur.sid != lastSID
		lastSV, lastSID = cur.sv, cur.sid
		if !switched {
			return
		}
		if ui.Untrack(readRed) {
			auxSpringActive.Set(false)
			pc.cp.AuxSlotAnimating = false
			auxFadeAnim.Jump(1)
			return
		}
		startH := lastAuxH
		if auxSpringActive.Peek() {
			startH = auxHeightAnim.Peek()
		}
		if startH <= 0.5 && !ui.Untrack(hasAuxMemo.Get) {
			auxHeightAnim.Jump(0)
			auxSpringActive.Set(false)
			pc.cp.AuxSlotAnimating = false
			auxFadeAnim.Jump(1)
			return
		}
		auxHeightAnim.Jump(startH)
		lastSpringTarget = startH
		springWaitLayout = true
		auxSpringActive.Set(true)
		pc.cp.AuxSlotAnimating = true
		auxFadeAnim.Jump(composerAuxFadeInStart)
		auxFadeAnim.Animate(1, fadeSpec)
		settleLoop.Start()
	})

	colWFn := pc.cp.MainColWidthReader(resolveOuterW)

	slot := ui.Box().Key(pc.scoped("composer-aux-slot"))
	slot.Children(func() {
		// 因为 InlineRelayFade 即使无内容也保留 0px 占位盒，所以 inner 不能设 Gap(8)（否则会引入 8px 虚空并触发切会话跳变），
		// 改按 0 帧同步的 auxFlagsMemo 仅在多个可见辅助条并存时补 8px 间距。
		inner := ui.Column().Key(pc.scoped("composer-aux-inner")).Style(
			s.Width(s.Fill),
			ui.LiveOpacity(auxFadeAnim),
			s.Dynamic(func() s.Attr {
				if !auxSpringActive.Get() || readRed() {
					return s.Attr{}
				}
				return s.Of(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0))
			}),
		)
		innerSize = inner.Size()
		inner.Children(func() {
			if !centered {
				ui.DynamicOn(viewKeyMemo.Get, func(k auxSessKey) {
					if k.sv == nil {
						return
					}
					if !isChild {
						ui.Box().Key(pc.scoped("handed-off-wrap")).Style(s.Width(s.Fill), s.Shrink(0), s.Dynamic(func() s.Attr {
							if f := auxFlagsMemo.Get(); f.handedOff && f.planOrTodo {
								return s.Margin(0, 0, 8, 0)
							}
							return s.Attr{}
						})).Children(func() {
							a.buildHandedOffStripForSession(locales.In(k.loc), pc.cp.ID, k.sid)
						})
						anim.InlineRelayFade(
							pc.scoped("plan-dock-relay"),
							suppressTodo,
							func() bool { return a.hasDockedPlanForPane(pc.cp, k.sv) },
							readRed,
							func() { a.buildDockedComposerPlanLive(k.sv, suppressTodo) },
						)
					}
					anim.InlineRelayFade(
						pc.scoped("todo-inline-relay"),
						suppressTodo,
						func() bool { return a.hasOpenSessionTodos(k.sv) },
						readRed,
						func() {
							a.buildInlineTodoCardLive(k.sv, colWFn, suppressTodo)
						},
					)
				})
			}
			ui.Box().Key(pc.scoped("queue-slot-wrap")).Style(s.Width(s.Fill), s.Shrink(0), s.Dynamic(func() s.Attr {
				if f := auxFlagsMemo.Get(); f.queue && (f.handedOff || f.planOrTodo) {
					return s.Margin(8, 0, 0, 0)
				}
				return s.Attr{}
			})).Children(func() {
				ui.DynamicOn(queueViewMemo.Get, func(sv *state.SessionView) {
					if sv != nil {
						a.buildSessionQueueSlotFor(sv, pc)
					}
				})
			})
		})
	})

	slot.Style(
		s.Width(s.Fill),
		s.Dynamic(func() s.Attr {
			if auxSpringActive.Get() && !readRed() {
				h := max(float32(0), auxHeightAnim.Get())
				mb := min(float32(8), h)
				return s.Of(s.Overflow(s.Clip), s.Height(s.Px(h)), s.Margin(0, 0, mb, 0))
			}
			if hasAuxMemo.Get() {
				return s.Margin(0, 0, 8, 0)
			}
			return s.Attr{}
		}),
	)

	if innerSize != nil {
		ui.Watch(func() float32 {
			return innerSize.Get().Height
		}, func(h, _ float32) {
			if !auxSpringActive.Peek() {
				lastAuxH = max(float32(0), h)
				return
			}
			target := max(float32(0), h)
			springWaitLayout = false
			if math.Abs(float64(target-lastSpringTarget)) > 0.5 {
				lastSpringTarget = target
				if ui.Untrack(readRed) {
					auxHeightAnim.Jump(target)
				} else {
					auxHeightAnim.Animate(target, auxSpring)
				}
			}
		})
	}
}
