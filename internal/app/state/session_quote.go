// session_quote.go 管理会话草稿、划词引用、消息流和转录视口。
package state

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/workspace"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/engines/nativeui"
)

const (
	// TranscriptHoldDuration 在读者点开/收起内容后暂缓贴底跟随的窗口时长。
	TranscriptHoldDuration = 900 * time.Millisecond
	// TranscriptHoldAnimDuration 覆盖折叠展开 240ms 微动效与首尾布局补帧的锚定护航时长。
	TranscriptHoldAnimDuration = 320 * time.Millisecond
	// SelectionDoubleClickWait 双击松开后等待第三击的时间窗，避免三击先闪再弹引用浮条。
	SelectionDoubleClickWait = 320 * time.Millisecond
)

// RecordUnreadIfAway 在视口未钉在末尾窗口或滚离底部超过 8px 时累加未读计数，供「回到底部」提示点展示。
func (vp *TranscriptViewport) RecordUnreadIfAway() {
	if vp == nil {
		return
	}
	if vp.TurnAnchor.PendingScroll || vp.TurnAnchor.Gliding {
		return
	}
	atEnd := vp.ListEl != nil && vp.ListEl.AtEnd()
	if vp.Window.HasLater(vp.WindowTotalTurns) || (!atEnd && kit.ScrollMaxY(vp.ScrollState)-kit.ScrollY(vp.ScrollState) > 8) {
		vp.UnreadWhileAway++
	}
}

// ResetToLatest 将视口窗口恢复到末尾并重置滚底相关临时状态，供发送新消息、插话或回底时复用。
func (vp *TranscriptViewport) ResetToLatest() {
	if vp == nil {
		return
	}
	if vp.Window.End > 0 {
		// 从历史窗跳回最新时重置为动态默认窗口，避免把历史窗固定容量带回末尾。
		vp.Window.End = 0
		vp.Window.Size = 0
	}
	vp.PendingJumpMsgID, vp.PendingAnchorKey, vp.PendingScrollToEnd = 0, "", true
	vp.Returning, vp.UnreadWhileAway, vp.Slack = false, 0, 0
	vp.HoldUntil, vp.SlackHoldUntil = time.Time{}, time.Time{}
	vp.ClearTurnAnchor()
	if vp.ListEl != nil {
		vp.ListEl.ScrollToEnd()
	}
}

// HoldTranscript 在读者点开、收起转录里的一段时调用：接下来 TranscriptHoldDuration 内暂停贴底跟随，
// 并将可能缩减的高度暂垫至末尾空白 Slack，防止贴底收起时整页突然下掉。
func (vp *TranscriptViewport) HoldTranscript(now time.Time, shrinking float32) {
	if vp == nil {
		return
	}
	if vp.ListEl != nil {
		vp.ListEl.HoldPlace()
	}
	vp.HoldUntil = now.Add(TranscriptHoldDuration)
	if shrinking > 0 && kit.ScrollY(vp.ScrollState) > 0.5 {
		curY, curMax := kit.ScrollY(vp.ScrollState), kit.ScrollMaxY(vp.ScrollState)
		realDist := max(float32(0), curMax-curY-vp.Slack)
		if need := shrinking - realDist; need > 0.5 {
			vp.Slack += need
			if viewH := vp.SelQuote.ListRect.H; viewH > 0 && vp.Slack > viewH {
				vp.Slack = viewH
			}
			vp.SlackHoldUntil = now.Add(TranscriptHoldAnimDuration)
		}
	}
	if vp.OnHold != nil {
		vp.OnHold()
	}
}

// EnsureStream 惰性初始化并返回本消息的流式热路径信号组。
func (m *ChatMessage) EnsureStream() *StreamSignals {
	if m == nil {
		return nil
	}
	if m.Stream == nil {
		m.Stream = NewStreamSignals(m.Text, m.Thinking, m.Done)
	}
	return m.Stream
}

// SyncStream 将消息当前文本、思考与完成态推送到已挂载的流式信号（无挂载时零分配无开销）。
func (m *ChatMessage) SyncStream(bumpProgress bool) {
	if m != nil && m.Stream != nil {
		m.Stream.Sync(m.Text, m.Thinking, m.Done, bumpProgress)
	}
}

// HoldTranscript 在主视口点开或收起内容时暂缓贴底跟随。
func (v *SessionView) HoldTranscript(now time.Time, shrinking float32) {
	if v == nil {
		return
	}
	v.TranscriptViewport.HoldTranscript(now, shrinking)
}

// TranscriptViewportFor 返回目标窗格渲染消息流应使用的视口状态：独立会话窗独占 sw.Viewport，其余使用 view.TranscriptViewport。
func (a *App) TranscriptViewportFor(cp *ChatPane, view *SessionView) *TranscriptViewport {
	if cp != nil && cp.IsPopout() && a != nil {
		if sw := a.PopoutWindowForPane(cp.ID); sw != nil {
			return &sw.Viewport
		}
	}
	if view != nil {
		return &view.TranscriptViewport
	}
	return nil
}

// HoldTranscriptFor 按目标窗格在对应视口上暂缓贴底跟随，避免双窗同开同一会话时相互干扰。
func (a *App) HoldTranscriptFor(cp *ChatPane, view *SessionView, now time.Time, shrinking float32) {
	if vp := a.TranscriptViewportFor(cp, view); vp != nil {
		vp.HoldTranscript(now, shrinking)
	}
}

// RecordUnreadIfAwayForSession 同时对主视口与正在展示该会话的独立会话窗视口记录离底未读计数。
func (a *App) RecordUnreadIfAwayForSession(view *SessionView) {
	if view == nil {
		return
	}
	view.RecordUnreadIfAway()
	if a != nil && view.Id != "" && a.SessionWindows != nil {
		if sw := a.SessionWindows[view.Id]; sw != nil {
			sw.Viewport.RecordUnreadIfAway()
		}
	}
}

// ResetTranscriptToLatestForSession 同时将主视口与同会话独立窗口的转录视口恢复至末尾最新位置。
func (a *App) ResetTranscriptToLatestForSession(view *SessionView) {
	if view == nil {
		return
	}
	view.TranscriptViewport.ResetToLatest()
	if a != nil && view.Id != "" && a.SessionWindows != nil {
		if sw := a.SessionWindows[view.Id]; sw != nil {
			sw.Viewport.ResetToLatest()
		}
	}
}

const (
	// replyChunkMinBytes 与 replyChunkMinBlocks 控制长回复拆块阈值：
	// 短中回复继续保持单视图渲染，仅长回复拆为多行以摊薄单帧排版成本。
	ReplyChunkMinBytes     = 2500
	ReplyChunkMinBlocks    = 8
	ReplyChunkTargetWeight = 2
)

// SpokenText 返回供用户气泡展示、复制、编辑与导航的正文；用户消息优先 DisplayText 并兜底剥离附件块。
func (m *ChatMessage) SpokenText() string {
	if m == nil {
		return ""
	}
	if !m.Mine {
		return m.Text
	}
	return kit.UserSpokenText(m.Text, m.DisplayText)
}

// ExtractFileAttachmentRefs 从待发送附件列表中提取非图片文件元数据，供落盘、气泡芯片与环境卡片展示。
func ExtractFileAttachmentRefs(atts []PendingAttachment) []llm.FileAttachment {
	if len(atts) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(atts))
	var refs []llm.FileAttachment
	for _, att := range atts {
		if att.IsImage {
			continue
		}
		p := strings.TrimSpace(att.SourcePath)
		if p != "" {
			p = filepath.Clean(p)
			if _, dup := seen[p]; dup {
				continue
			}
			seen[p] = struct{}{}
		}
		name := strings.TrimSpace(att.Name)
		if name == "" && p != "" {
			name = filepath.Base(p)
		}
		if name == "" && p == "" {
			continue
		}
		refs = append(refs, llm.FileAttachment{
			Name: name, Label: att.Label, Path: p, Kind: string(att.Kind), MediaType: att.MediaType,
			Truncated: att.Truncated, TotalChars: att.TotalChars, Bodiless: att.Bodiless, ImageOnly: att.ImageOnly,
		})
	}
	return refs
}

// replyChunkReady 判断一条回复是否可以安全走块级虚拟化：
// 历史消息加载即完成（streamed=false）立刻可拆；本轮流式回复须等收尾淡入全部结束后才切换。
func (m *ChatMessage) ReplyChunkReady() bool {
	if m == nil || !m.Done || m.Pace != nil {
		return false
	}
	return !m.Streamed || m.ReplyRevealedOnce
}

// SessionNativeUIStates 缓存单个会话从 SQLite 加载的原生界面块持久状态与运行期内存态。
type SessionNativeUIStates struct {
	Raw     map[string]json.RawMessage
	Live    map[string]*nativeui.BlockState
	Loaded  bool
	Loading bool
}

// SettledReplyDoc 返回或惰性构建缓存的 PreparedDocument；不足切分阈值时返回 nil。
func (m *ChatMessage) SettledReplyDoc() *markdown.PreparedDocument {
	return m.SettledReplyDocFor(m.Text)
}

// SettledReplyDocFor 针对指定展示文本（如已剥离 :followup 后的正文）返回或惰性构建缓存的 PreparedDocument。
func (m *ChatMessage) SettledReplyDocFor(src string) *markdown.PreparedDocument {
	if !m.ReplyChunkReady() || len(src) < ReplyChunkMinBytes {
		return nil
	}
	if m.ReplyChunks == nil || m.ReplyChunksText != src {
		m.ReplyChunks = markdown.PrepareDocument(src, parser.Default|parser.ExtDollarMath, ReplyChunkMinBytes, ReplyChunkMinBlocks, ReplyChunkTargetWeight)
		m.ReplyChunksText = src
	}
	if m.ReplyChunks.ChunkCount() <= 1 {
		return nil
	}
	return m.ReplyChunks
}

// selectionQuoteSnapshot 用于在根观察器先收起、浮条自身观察器紧接着命中时同步恢复锚点，
// 避免浮条首次渲染当帧 Bounds 尚未提交时被误判为点击外部。
type SelectionQuoteSnapshot struct {
	HasAnchor, Dismissed                     bool
	AnchorLocalX, AnchorTopDocY, AnchorSpanH float32
	ReadyAt                                  time.Time
}

// SelectionQuoteState 跟踪消息流划词「引用到输入框」浮条的指针锚点与显隐生命周期。
type SelectionQuoteState struct {
	ListRect                                 ui.Rect
	CardWidth                                float32
	ClickingCard, Pressing, HasAnchor        bool
	Dismissed, KeyboardPending               bool
	PrevSnapshot                             SelectionQuoteSnapshot
	Clicks                                   int
	DownMods                                 ui.Modifiers
	DownLocalX, DownDocY                     float32
	AnchorLocalX, AnchorTopDocY, AnchorSpanH float32
	ReadyAt                                  time.Time
	LastQuote                                string
	Tick                                     *ui.Signal[uint64]
}

// EnsureTick 惰性返回局部划词状态变化信号，避免每次鼠标按下/松手轰炸全局 DomainOverlays。
func (s *SelectionQuoteState) EnsureTick() *ui.Signal[uint64] {
	if s.Tick == nil {
		s.Tick = ui.NewSignal[uint64](0)
	}
	return s.Tick
}

// Bump 递增局部划词状态版本号，仅通知本会话划词浮条。
func (s *SelectionQuoteState) Bump() {
	if s != nil && s.Tick != nil {
		s.Tick.Set(s.Tick.Peek() + 1)
	}
}

func (s *SelectionQuoteState) Dismiss() {
	s.Pressing = false
	s.ClickingCard = false
	s.HasAnchor = false
	s.KeyboardPending = false
	s.Dismissed = true
	s.ReadyAt = time.Time{}
}

func (s *SelectionQuoteState) Reset() {
	s.Dismiss()
	s.Dismissed, s.LastQuote = false, ""
}

func (s *SelectionQuoteState) ObserveRootInput(ev ui.InputEvent, now time.Time, scrollY, lineH float32) {
	switch ev.Kind {
	case ui.InputPointerDown:
		s.PrevSnapshot = SelectionQuoteSnapshot{
			HasAnchor: s.HasAnchor, AnchorLocalX: s.AnchorLocalX, AnchorTopDocY: s.AnchorTopDocY,
			AnchorSpanH: s.AnchorSpanH, ReadyAt: s.ReadyAt, Dismissed: s.Dismissed,
		}
		s.ClickingCard, s.Pressing, s.HasAnchor, s.KeyboardPending = false, false, false, false
		s.ReadyAt, s.Dismissed = time.Time{}, true
	case ui.InputPointerUp:
		if s.ClickingCard {
			s.ClickingCard = false
			return
		}
		if !s.Pressing || ev.Button != 0 {
			return
		}
		s.Pressing = false
		if ev.Canceled || s.ListRect.W <= 0 || s.ListRect.H <= 0 {
			return
		}
		upLocalX := ev.X - s.ListRect.X
		upLocalY := ev.Y - s.ListRect.Y
		upDocY := upLocalY + scrollY
		dx := upLocalX - s.DownLocalX
		dy := upDocY - s.DownDocY
		dragged := dx*dx+dy*dy >= 16
		shiftSelect := s.DownMods&ui.Shift != 0
		if !dragged && s.Clicks < 2 && !shiftSelect {
			// 普通单击不会新建文本选区，避免点到消息流里的按钮后误把旧选区浮条重新弹出来。
			s.HasAnchor = false
			s.Dismissed = true
			return
		}
		if lineH <= 0 {
			lineH = 22.4
		}
		topDocY := min(s.DownDocY, upDocY) - lineH*0.55
		botDocY := max(s.DownDocY, upDocY) + lineH*0.55
		anchorX := upLocalX
		if dragged {
			anchorX = (s.DownLocalX + upLocalX) / 2
		}
		s.AnchorLocalX = min(max(anchorX, 0), s.ListRect.W)
		s.AnchorTopDocY = max(float32(0), topDocY)
		s.AnchorSpanH = max(lineH*1.1, botDocY-topDocY)
		s.HasAnchor = true
		s.Dismissed = false
		if s.Clicks == 2 && !dragged {
			s.ReadyAt = now.Add(SelectionDoubleClickWait)
		} else {
			s.ReadyAt = time.Time{}
		}
	}
}

func (s *SelectionQuoteState) ObserveListInput(ev ui.InputEvent, scrollY float32) bool {
	switch ev.Kind {
	case ui.InputPointerDown:
		if ev.Button == 0 && !s.ClickingCard {
			s.Pressing = true
			s.Dismissed = false
			s.KeyboardPending = false
			s.HasAnchor = false
			s.Clicks = ev.Clicks
			s.DownMods = ev.Mods
			s.DownLocalX = ev.X
			s.DownDocY = ev.Y + scrollY
			s.ReadyAt = time.Time{}
			return true
		}
	case ui.InputKeyDown:
		if ev.Mods&ui.Shift != 0 || (ev.Mods == ui.Cmd && ev.Key == ui.KeyA) {
			s.KeyboardPending = true
			return true
		}
	case ui.InputCommand:
		if ev.Text == "selectAll" {
			s.KeyboardPending = true
			return true
		}
	}
	return false
}
func (s *SelectionQuoteState) ObserveCardInput(ev ui.InputEvent) {
	if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
		s.HasAnchor = s.PrevSnapshot.HasAnchor
		s.AnchorLocalX = s.PrevSnapshot.AnchorLocalX
		s.AnchorTopDocY = s.PrevSnapshot.AnchorTopDocY
		s.AnchorSpanH = s.PrevSnapshot.AnchorSpanH
		s.ReadyAt = s.PrevSnapshot.ReadyAt
		s.Dismissed = s.PrevSnapshot.Dismissed
		s.ClickingCard = true
	}
}
func (a *App) ChatWorkspaceRoot() string {
	return workspace.ResolveChatWorkspaceRoot(a.Prefs.ChatWorkspaceRoot, a.DataDir)
}
func (a *App) IsChatWorkspacePath(path string) bool {
	return workspace.IsChatWorkspacePathFast(a.Prefs.ChatWorkspaceRoot, a.DataDir, path)
}

// StreamSignals 承载单条流式助手消息的高频热路径细粒度信号，
// 使模型逐 token 输出仅重绘当前 Markdown/Thinking 视图，不影响侧栏、面板与历史消息。
type StreamSignals struct {
	Text     *ui.Signal[string]
	Thinking *ui.Signal[string]
	Done     *ui.Signal[bool]
	Progress *ui.Signal[uint64]
}

// NewStreamSignals 按当前快照初始化单条消息的流式响应式信号组。
func NewStreamSignals(text, thinking string, done bool) *StreamSignals {
	return &StreamSignals{
		Text:     ui.NewSignal(text),
		Thinking: ui.NewSignal(thinking),
		Done:     ui.NewSignal(done),
		Progress: ui.NewSignal[uint64](0),
	}
}

// Sync 将文本、思考与完成态增量同步到信号，并按需递增局部进度修订号。
func (st *StreamSignals) Sync(text, thinking string, done bool, bumpProgress bool) {
	if st == nil {
		return
	}
	if st.Text != nil && st.Text.Peek() != text {
		st.Text.Set(text)
	}
	if st.Thinking != nil && st.Thinking.Peek() != thinking {
		st.Thinking.Set(thinking)
	}
	if st.Done != nil && st.Done.Peek() != done {
		st.Done.Set(done)
	}
	if bumpProgress && st.Progress != nil {
		st.Progress.Set(st.Progress.Peek() + 1)
	}
}

// SessionDraft 保存某个会话输入框里未发出的草稿状态，切换会话不丢。
type SessionDraft struct {
	Text        string
	Attachments []PendingAttachment
	Quotes      []DraftQuote
}

func (draft SessionDraft) clone() SessionDraft {
	draft.Attachments = slices.Clone(draft.Attachments)
	draft.Quotes = slices.Clone(draft.Quotes)
	return draft
}

// SelectDraftProject 切换新对话项目；留在空白页时先按旧项目保存，再按新项目恢复并重置临时模型选择。
func (a *App) SelectDraftProject(projectID string) {
	if a.Prefs.SelectedProjectID == projectID {
		return
	}
	if a.CurrentID != "" {
		a.Prefs.SelectedProjectID = projectID
		a.ResetDraftModelSelection()
		return
	}
	active := a.ActivePane()
	a.SavePaneDraft(active)
	a.Prefs.SelectedProjectID = projectID
	active.BumpSessionEpoch()
	a.RestorePaneDraft(active)
	a.ResetDraftModelSelection()
	a.Signals.Notify(kit.DomainComposer, kit.DomainSidebar, kit.DomainChat)
}

// DraftTarget 固定草稿所属的会话或项目空白页，异步回调不再依赖当前选择。
type DraftTarget struct {
	SessionID string
	projectID string
}

// DraftTarget 将空会话 ID 绑定到当前项目，非空 ID 与项目无关。
func (a *App) DraftTarget(sessionID string) DraftTarget {
	if sessionID == "" {
		return DraftTarget{projectID: a.Prefs.SelectedProjectID}
	}
	return DraftTarget{SessionID: sessionID}
}

// SaveSessionDraft 保存指定会话或当前项目空白页的快照。
func (a *App) SaveSessionDraft(sessionID string, draft SessionDraft) {
	a.SaveDraft(a.DraftTarget(sessionID), draft)
}

// SaveDraft 保存已定位目标的独立快照，空草稿释放对应的存储槽。
func (a *App) SaveDraft(target DraftTarget, draft SessionDraft) {
	if draft.Text == "" && len(draft.Attachments) == 0 && len(draft.Quotes) == 0 {
		delete(a.drafts, target)
		return
	}
	if a.drafts == nil {
		a.drafts = make(map[DraftTarget]SessionDraft)
	}
	a.drafts[target] = draft.clone()
}

// SavedSessionDraft 返回上次保存的草稿，供窗格重新绑定时恢复。
func (a *App) SavedSessionDraft(sessionID string) SessionDraft {
	return a.SavedDraft(a.DraftTarget(sessionID))
}

// SavedDraft 返回已定位目标的独立快照。
func (a *App) SavedDraft(target DraftTarget) SessionDraft {
	return a.drafts[target].clone()
}

// SavedDraftCount 返回已保存的草稿数，供侧栏缓存使用。
func (a *App) SavedDraftCount() int {
	return len(a.drafts)
}

// SavePaneDraft 在窗格重新绑定前保存正在编辑的内容。
func (a *App) SavePaneDraft(target *ChatPane) {
	composer := target.EnsureComposer()
	a.SaveSessionDraft(target.SessionID, SessionDraft{Text: composer.Input, Attachments: composer.Attachments, Quotes: composer.Quotes})
}

// RestorePaneDraft 恢复窗格绑定的会话，丢弃上一会话尚未消费的编辑器指令。
func (a *App) RestorePaneDraft(target *ChatPane) {
	draft := a.SavedSessionDraft(target.SessionID)
	composer := target.EnsureComposer()
	composer.InputHistoryCursor = -1
	composer.InputHistoryBackup = ""
	composer.QuotePreviewID = ""
	composer.AttachmentChips.Reset()
	composer.QuoteChips.Reset()
	composer.PendingDraft = ""
	composer.PendingDraftSet = false
	composer.PendingDraftFromPopout = false
	composer.PendingDraftFromMain = false
	composer.PendingFocusEnd = false
	composer.Input = draft.Text
	composer.Attachments = draft.Attachments
	composer.Quotes = draft.Quotes
}

// MainDraftPane 定位主窗口内的编辑窗格；空白页仅匹配当前空白窗格。
func (a *App) MainDraftPane(sessionID string) *ChatPane {
	if active := a.ActivePane(); active.SessionID == sessionID {
		return active
	}
	if sessionID == "" {
		return nil
	}
	if target := a.Composer.Panes.PaneForSession(sessionID); target != nil {
		return target
	}
	for _, child := range a.Composer.VisibleChildPanes {
		if child != nil && child.SessionID == sessionID {
			return child
		}
	}
	return nil
}

// DraftPane 让读取与追加使用同一编辑源，主窗不可见时才取独立窗。
func (a *App) DraftPane(target DraftTarget) *ChatPane {
	if target != a.DraftTarget(target.SessionID) {
		return nil
	}
	if main := a.MainDraftPane(target.SessionID); main != nil {
		return main
	}
	if window := a.SessionWindows[target.SessionID]; window != nil && !window.Closing {
		return window.EnsurePane()
	}
	return nil
}

// SnapshotSessionDraft 优先读取正在编辑的窗格，否则读取已保存的快照。
func (a *App) SnapshotSessionDraft(sessionID string) SessionDraft {
	target := a.DraftTarget(sessionID)
	editor := a.DraftPane(target)
	if editor == nil {
		return a.SavedDraft(target)
	}
	composer := editor.EnsureComposer()
	return SessionDraft{Text: composer.Input, Attachments: composer.Attachments, Quotes: composer.Quotes}.clone()
}

// UpdateSessionDraft 提交定向写入，同步快照、主窗和独立窗后再通知，不切换焦点。
func (a *App) UpdateSessionDraft(sessionID string, draft SessionDraft) {
	a.SaveSessionDraft(sessionID, draft)
	if target := a.MainDraftPane(sessionID); target != nil {
		composer := target.EnsureComposer()
		composer.Input = draft.Text
		composer.PendingDraft = draft.Text
		composer.PendingDraftSet = true
		composer.PendingDraftFromPopout = false
		composer.PendingFocusEnd = true
		composer.Attachments = slices.Clone(draft.Attachments)
		composer.Quotes = slices.Clone(draft.Quotes)
	}
	a.SessionWindows[sessionID].SyncDraft(draft)
	a.Signals.Notify(kit.DomainComposer, kit.DomainSidebar)
}

// VisitDraftMediaPaths 在主线程收集所有草稿持有的媒体，避免后台回收仍在编辑的原图。
func (a *App) VisitDraftMediaPaths(visit func(string)) {
	collect := func(attachments []PendingAttachment) {
		for _, attachment := range attachments {
			if attachment.MediaPath != "" {
				visit(attachment.MediaPath)
			}
		}
	}
	for _, draft := range a.drafts {
		collect(draft.Attachments)
	}
	for _, target := range a.DraftPanes() {
		if target != nil {
			collect(target.EnsureComposer().Attachments)
		}
	}
}

// HasContent 判断侧栏是否显示草稿标记，纯空白正文仍可保存。
func (d SessionDraft) HasContent() bool {
	return strings.TrimSpace(d.Text) != "" || len(d.Attachments) > 0 || len(d.Quotes) > 0
}

// HasSessionDraft 判断已保存的会话草稿是否含正文、附件或引文。
func (a *App) HasSessionDraft(sessionID string) bool {
	return a != nil && sessionID != "" && a.drafts[a.DraftTarget(sessionID)].HasContent()
}

// DraftQuotesEqual 按顺序比较两份草稿引用切片的语义内容（Id、Text、From）是否完全一致。
// 仅比较草稿持久化与跨窗同步关心的业务字段，刻意忽略运行期 UI 句柄 Handle 与待插入标记 PendingInsert；
// nil 切片与长度为 0 的空切片均表示无引用，视为相等。
func DraftQuotesEqual(a, b []DraftQuote) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Id != b[i].Id || a[i].Text != b[i].Text || a[i].From != b[i].From {
			return false
		}
	}
	return true
}
