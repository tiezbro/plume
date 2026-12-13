// entry.go 定义 git 原子业务包的控制器视图壳、最小 Host 契约、对外公开入口与 Diff 行/段级评论状态桥接。
package git

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	envview "plume/internal/app/state/environment"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace/gitutil"
	"plume/internal/core/workspace/project"
	"plume/internal/infra/locales"
	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/tokens/theme"
)

// Host 定义 Git 面板与环境卡片提交弹窗所需的最小跨大域回调契约。
type Host struct {
	AppendComposerPrompt        func(prompt string)
	CreateAndSwitchGitBranch    func(cwd, target string)
	CreateTurnModel             func(model state.ComposerModel) agent.Model
	LoadBranchesFor             func(cwd string)
	OpenFilePreview             func(filePath string)
	PlumeEditorTheme            func(p theme.Palette, bg s.Color) *editor.Theme
	RefreshGitStatusFor         func(cwd string, force bool)
	ResolveComposerModelPricing func(model state.ComposerModel) *llm.ModelPricing
	RunOneshotText              func(
		ctx context.Context,
		model state.ComposerModel,
		sessionID, cwd, systemPrompt, userPrompt string,
	) (string, pluginapi.EngineTurnUsage, error)
	// SendDiffCommentsToAgent 将 Git 面板聚合的行内 Diff 评论投递给指定目标会话。
	// 该回调为宿主提供的通用会话投递契约，与 worktree 等内置插件解耦；
	// fromPopout 指示触发来源是否为独立弹出面板窗，未注入回调时面板回退到 AppendComposerPrompt。
	SendDiffCommentsToAgent func(sessionID, prompt string, fromPopout bool)
	SwitchGitBranch         func(cwd, target string)
	WindowSyncer            state.PanelWindowSyncer

	diffDrafts    map[string]*diffCommentDraft
	changesCaches map[int]*gitChangesCache
}

// gitChangesCache 缓存单个 Git 标签页改动视图的派生列表/紧凑目录树与历史视图的提交图布局，按 tab.Id 归属 Host 生命周期。
type gitChangesCache struct {
	rev             int
	count           int
	cwd             string
	stagedItems     []gitutil.DiffItem
	stagedAdded     int
	stagedRemoved   int
	unstagedItems   []gitutil.DiffItem
	unstagedAdded   int
	unstagedRemoved int
	stagedTree      *gitutil.TreeNode
	unstagedTree    *gitutil.TreeNode

	graphRev     int
	graphCount   int
	graphHeadSHA string
	graphRows    []gitutil.GraphRow
	graphWidths  []float32
}

// DisposeTabCache 释放指定 Git 标签页在 Host 中缓存的改动列表、目录树与提交图布局派生数据。
func DisposeTabCache(h *Host, tabID int) {
	if h == nil || h.changesCaches == nil {
		return
	}
	delete(h.changesCaches, tabID)
}

func (h *Host) orEmpty() *Host {
	if h == nil {
		return &Host{}
	}
	return h
}

type view struct {
	rt                 *state.Runtime
	signals            *kit.UISignals
	prefs              *state.Preferences
	panels             *state.PanelHostState
	workspace          *state.WorkspaceUIState
	mainWin            *state.WindowScope
	host               *Host
	currentID          func() string
	currentWindow      func() *state.WindowScope
	currentProject     func() *project.Project
	currentSessionCWD  func() string
	activeModel        func() (state.ComposerModel, bool)
	models             func() []state.ComposerModel
	closePanelAddMenu  func()
	dropActiveStartTab func()
	findPanelTabByKind func(state.PanelTabKind) *state.PanelTab
	findSession        func(string) (session.Summary, bool)
	insertPanelTab     func(*state.PanelTab)
	pushToast          func(ui.Toast)
	reduceMotion       func() bool
	resolvedCodeFont   func() string
	savePreferences    func()
}

func newView(a *state.App, h *Host) *view {
	if a == nil {
		return &view{host: h.orEmpty()}
	}
	return &view{
		rt:                 a.RT,
		signals:            &a.Signals,
		prefs:              &a.Prefs,
		panels:             &a.Panels,
		workspace:          &a.Workspace,
		mainWin:            a.MainWindow(),
		host:               h.orEmpty(),
		currentID:          func() string { return a.CurrentID },
		currentWindow:      a.CurrentWindow,
		currentProject:     a.CurrentProject,
		currentSessionCWD:  a.CurrentSessionCWD,
		activeModel:        a.ActiveModel,
		models:             func() []state.ComposerModel { return a.Models },
		closePanelAddMenu:  a.ClosePanelAddMenu,
		dropActiveStartTab: a.DropActiveStartTab,
		findPanelTabByKind: a.FindPanelTabByKind,
		findSession:        a.FindSession,
		insertPanelTab:     a.InsertPanelTab,
		pushToast:          a.PushToast,
		reduceMotion:       a.ReduceMotion,
		resolvedCodeFont:   a.ResolvedCodeFont,
		savePreferences:    a.SavePreferences,
	}
}

func (a *view) changesCacheFor(tab *state.PanelTab) *gitChangesCache {
	// 因为 tab.Id <= 0（如未分配 ID 的临时渲染）共用键 0 会互相覆盖并造成残留，所以改用局部临时缓存不写入 map。
	if a.host == nil || tab == nil || tab.Id <= 0 {
		return &gitChangesCache{}
	}
	if a.host.changesCaches == nil {
		a.host.changesCaches = map[int]*gitChangesCache{}
	}
	if cache, ok := a.host.changesCaches[tab.Id]; ok && cache != nil {
		return cache
	}
	cache := &gitChangesCache{}
	a.host.changesCaches[tab.Id] = cache
	return cache
}

// watchRev 构造先订阅修订信号再读取派生值的响应式闭包，消除面板各视图重复的修订订阅样板。
func watchRev[T any](sig ui.Reader[uint64], read func() T) func() T {
	return func() T {
		_ = sig.Get()
		return read()
	}
}

func (a *view) gitBusyReader(st *state.GitPanelState) func() bool {
	return watchRev(a.signals.Signal(kit.DomainPanel), func() bool {
		return st.Busy
	})
}

func (a *view) watchOverlayBool(read func() bool) func() bool {
	return func() bool {
		_ = a.signals.Watch(kit.DomainOverlays)
		return read()
	}
}

func (a *view) onOverlayAction(mutate func()) func() {
	return func() {
		mutate()
		a.signals.Notify(kit.DomainOverlays)
	}
}

// BuildEnvCommitDialogOverlay 渲染环境卡片触发的 Git 提交说明弹窗浮层。
func BuildEnvCommitDialogOverlay(a *state.App, h *Host) {
	newView(a, h).buildEnvCommitDialogOverlay()
}

// BuildGitPane 渲染右侧面板 Git 标签页（含改动/历史/分支三视图与对应弹窗浮层）。
func BuildGitPane(a *state.App, h *Host, tab *state.PanelTab) {
	newView(a, h).buildGitPane(tab)
}

// GitSmallPillButton 保留给审批条等已有调用方复用的紧凑卡片按钮。
func GitSmallPillButton(a *state.App, key, label string, disabled bool, onClick func()) {
	newView(a, nil).gitSmallPillButton(key, label, disabled, onClick)
}

// HasMainGitDialog 报告主窗口 Git 面板或环境卡片提交弹窗是否存在打开的模态框。
func HasMainGitDialog(a *state.App) bool {
	return newView(a, nil).hasMainGitDialog()
}

// OpenGitPanel 打开当前会话工作区的 Git 面板。
func OpenGitPanel(a *state.App, h *Host) {
	newView(a, h).openGitPanel()
}

// OpenGitPanelFor 打开指定工作区目录的 Git 面板。
func OpenGitPanelFor(a *state.App, h *Host, cwd string) {
	newView(a, h).openGitPanelFor(cwd)
}

// OpenEnvCommitDialog 为指定工作区打开环境卡片的 Git 提交弹窗。
func OpenEnvCommitDialog(a *state.App, h *Host, cwd string) {
	newView(a, h).openEnvCommitDialog(cwd)
}

// PopulateEnvironmentGitHost 填充环境卡片 Git 区域的仓库状态、分支与快捷操作宿主回调。
func PopulateEnvironmentGitHost(a *state.App, h *Host, host *envview.Host, cwd string) {
	newView(a, h).populateEnvironmentGitHost(host, cwd)
}

// RunEnvGitQuickAction 执行环境卡片中的单步 Git 快捷动作（提交/拉取/推送等）。
func RunEnvGitQuickAction(a *state.App, h *Host, cwd string, action envview.GitActionKind) {
	newView(a, h).runEnvGitQuickAction(cwd, action)
}

// SyncAfterEnvOrPanelGitMutation 在环境卡片或 Git 面板完成写操作后同步双端仓库状态。
func SyncAfterEnvOrPanelGitMutation(a *state.App, h *Host, cwd string) {
	newView(a, h).syncAfterEnvOrPanelGitMutation(cwd)
}

// RefreshGitPanel 触发 Git 面板状态与子仓/工作树信息的异步刷新。
func RefreshGitPanel(a *state.App, h *Host, st *state.GitPanelState) {
	newView(a, h).refreshGitPanel(st)
}

// ToggleGitChangeFile 展开或折叠单个改动文件并按需异步加载 Diff。
func ToggleGitChangeFile(a *state.App, h *Host, st *state.GitPanelState, ch gitutil.FileChange, staged bool) {
	newView(a, h).toggleGitChangeFile(st, ch, staged)
}

// --- 行级 Diff 评论状态桥接 ---

const (
	diffCommentScopeStaged   = "staged::"
	diffCommentScopeUnstaged = "unstaged::"
)

func scopedDiffCommentPath(itemKey, rawPath string) string {
	clean := filepath.ToSlash(strings.TrimSpace(rawPath))
	if clean == "" || strings.HasPrefix(clean, diffCommentScopeStaged) || strings.HasPrefix(clean, diffCommentScopeUnstaged) {
		return clean
	}
	if strings.HasPrefix(itemKey, "s:") {
		return diffCommentScopeStaged + clean
	}
	if strings.HasPrefix(itemKey, "u:") {
		return diffCommentScopeUnstaged + clean
	}
	return clean
}

func cleanDiffCommentPath(storedPath string) string {
	if p, ok := strings.CutPrefix(storedPath, diffCommentScopeStaged); ok {
		return p
	}
	if p, ok := strings.CutPrefix(storedPath, diffCommentScopeUnstaged); ok {
		return p
	}
	return storedPath
}

func listScopedDiffComments(repoRoot, itemKey, rawPath string) []diffstream.DiffComment {
	scoped := scopedDiffCommentPath(itemKey, rawPath)
	out := gitDiffComments.ListForFile(repoRoot, scoped)
	if strings.HasPrefix(itemKey, "u:") && scoped != filepath.ToSlash(strings.TrimSpace(rawPath)) {
		out = append(out, gitDiffComments.ListForFile(repoRoot, rawPath)...)
	}
	return out
}

var gitDiffComments = diffstream.NewCommentStore()

// DiffCommentStore 返回按仓库 root 隔离的内存 Diff 评论仓库（供回归单测与内部联动使用）。
func DiffCommentStore() *diffstream.CommentStore { return gitDiffComments }

// CountDiffCommentsInPrompt 统计格式化 Diff 评论提示词中形如 (N) `path:line` 的评论条数。
// 空白提示词返回 0；非空但未包含编号评论行时返回 1，供宿主直投回调展示条数提示复用。
func CountDiffCommentsInPrompt(prompt string) int {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return 0
	}
	count := 0
	for _, line := range strings.Split(trimmed, "\n") {
		if isDiffCommentPromptHeader(strings.TrimSuffix(line, "\r")) {
			count++
		}
	}
	if count == 0 {
		return 1
	}
	return count
}

func isDiffCommentPromptHeader(line string) bool {
	if !strings.HasPrefix(line, "(") {
		return false
	}
	i := 1
	for i < len(line) && line[i] >= '0' && line[i] <= '9' {
		i++
	}
	if i == 1 || !strings.HasPrefix(line[i:], ") `") {
		return false
	}
	rest := line[i+len(") `"):]
	end := strings.IndexByte(rest, '`')
	if end <= 0 {
		return false
	}
	loc := rest[:end]
	colon := strings.LastIndexByte(loc, ':')
	return colon > 0 && colon < len(loc)-1
}

type diffCommentDraft struct {
	repoRoot   string
	itemKey    string
	path       string
	side       diffstream.CommentSide
	startLine  int // 1-based
	endLine    int // 1-based
	editingID  string
	textSig    *ui.Signal[string]
	input      ui.Element
	needsFocus bool
}

func (d *diffCommentDraft) ensureTextSig(initial string) *ui.Signal[string] {
	if d.textSig == nil {
		d.textSig = ui.NewSignal(initial)
	}
	return d.textSig
}

func (a *view) diffDraftFor(repoRoot string) *diffCommentDraft {
	if a.host == nil || a.host.diffDrafts == nil || repoRoot == "" {
		return nil
	}
	return a.host.diffDrafts[repoRoot]
}

func (a *view) setDiffDraftFor(repoRoot string, d *diffCommentDraft) {
	if a.host == nil || repoRoot == "" {
		return
	}
	if d == nil {
		delete(a.host.diffDrafts, repoRoot)
		return
	}
	if a.host.diffDrafts == nil {
		a.host.diffDrafts = map[string]*diffCommentDraft{}
	}
	a.host.diffDrafts[repoRoot] = d
}

func (a *view) clearDiffDraftForState(st *state.GitPanelState) {
	if st == nil || a.host == nil || len(a.host.diffDrafts) == 0 {
		return
	}
	if root := filepath.Clean(strings.TrimSpace(st.Status.Root)); root != "" && root != "." {
		delete(a.host.diffDrafts, root)
	}
	if cwd := filepath.Clean(strings.TrimSpace(st.Cwd)); cwd != "" && cwd != "." {
		delete(a.host.diffDrafts, cwd)
	}
}

func splitDiffTextLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	return lines
}

func buildDiffCommentExcerpt(entry *state.GitDiffEntry, side diffstream.CommentSide, start1, end1 int) (anchorText string, excerpt []string) {
	if entry == nil {
		return "", nil
	}
	src := entry.NewText
	if side == diffstream.CommentSideOld {
		src = entry.OldText
	}
	lines := splitDiffTextLines(src)
	if len(lines) == 0 {
		return "", nil
	}
	sLine := max(1, min(start1, len(lines)))
	eLine := max(sLine, min(end1, len(lines)))
	prefix := side.Prefix()
	excerpt = make([]string, 0, eLine-sLine+1)
	for ln := sLine; ln <= eLine; ln++ {
		excerpt = append(excerpt, prefix+lines[ln-1])
	}
	return lines[eLine-1], excerpt
}

func toCommentSide(side editor.DiffSide) diffstream.CommentSide {
	if side == editor.DiffOld {
		return diffstream.CommentSideOld
	}
	return diffstream.CommentSideNew
}

func toEditorSide(side diffstream.CommentSide) editor.DiffSide {
	if side == diffstream.CommentSideOld {
		return editor.DiffOld
	}
	return editor.DiffNew
}

func (a *view) wireGitDiffComments(tabID int, st *state.GitPanelState, item gitutil.DiffItem, entry *state.GitDiffEntry, ds *editor.DiffState) {
	if ds == nil {
		return
	}
	root := filepath.Clean(strings.TrimSpace(st.Status.Root))
	if root == "" {
		return
	}
	clearSel := func() {
		ds.SetSelectedLines(editor.DiffLineRange{}, false)
		if entry != nil && entry.DiffState != nil && entry.DiffState != ds {
			entry.DiffState.SetSelectedLines(editor.DiffLineRange{}, false)
		}
		ds.Refresh()
		if entry != nil && entry.DiffState != nil {
			kit.SyncDiffClones(entry.DiffState)
		}
	}
	openDraft := func(r editor.DiffLineRange) {
		lo, hi := min(r.Start, r.End), max(r.Start, r.End)
		a.setDiffDraftFor(root, &diffCommentDraft{
			repoRoot: root, itemKey: item.Key, path: item.Path,
			side: toCommentSide(r.Side), startLine: lo + 1, endLine: hi + 1,
			textSig: ui.NewSignal(""), needsFocus: true,
		})
		a.signals.Notify(kit.DomainPanel)
	}
	ds.LineSelection, ds.OnLineSelection = true, openDraft
	ds.OnGutterButton = func(r editor.DiffLineRange) {
		if sel, ok := ds.SelectedLines(); ok && sel.Side == r.Side && r.Start >= sel.Start && r.Start <= sel.End {
			openDraft(sel)
			return
		}
		openDraft(r)
	}
	comments, draft := listScopedDiffComments(root, item.Key, item.Path), a.diffDraftFor(root)
	hasDraft := draft != nil && draft.itemKey == item.Key && draft.repoRoot == root
	if len(comments) == 0 && !hasDraft {
		ds.Annotations, ds.RenderAnnotation = nil, nil
		return
	}

	commentByID := make(map[string]diffstream.DiffComment, len(comments))
	anns := make([]editor.DiffAnnotation, 0, len(comments)+1)
	for _, cm := range comments {
		commentByID[cm.ID] = cm
		if hasDraft && draft.editingID == cm.ID {
			continue
		}
		lines := max(1, strings.Count(cm.Body, "\n")+1)
		anns = append(anns, editor.DiffAnnotation{
			Side: toEditorSide(cm.Side), Line: max(0, cm.EndLine-1),
			Height: float32(46 + lines*19), Key: "cm:" + cm.ID,
		})
	}
	if hasDraft {
		anns = append(anns, editor.DiffAnnotation{
			Side: toEditorSide(draft.side), Line: max(0, draft.endLine-1),
			Height: 126, Key: "draft:" + item.Key,
		})
	}
	ds.Annotations = anns
	renderAnnotation := func(ann editor.DiffAnnotation, m locales.Messages) {
		keyStr, _ := ann.Key.(string)
		if strings.HasPrefix(keyStr, "draft:") && hasDraft {
			sig := draft.ensureTextSig("")
			rng := diffstream.DiffComment{StartLine: draft.startLine, EndLine: draft.endLine}.LineRangeLabel()
			diffstream.CommentComposer(diffstream.CommentComposerSpec{
				Key: fmt.Sprintf("git-dc-ed-%d-%s", tabID, item.Key), RangeLabel: rng,
				Draft: sig, InputRef: &draft.input,
				Placeholder: m.GitP8CommentPlaceholder(), CancelLabel: m.GitP8CommentCancel(), SaveLabel: m.GitP8CommentSave(),
				OnCancel: func() {
					a.setDiffDraftFor(root, nil)
					clearSel()
					a.signals.Notify(kit.DomainPanel)
				},
				OnSave: func() {
					body := strings.TrimSpace(sig.Peek())
					if body == "" {
						return
					}
					if draft.editingID != "" {
						gitDiffComments.Update(root, draft.editingID, body)
					} else {
						anchor, excerpt := buildDiffCommentExcerpt(entry, draft.side, draft.startLine, draft.endLine)
						storedPath := scopedDiffCommentPath(item.Key, item.Path)
						gitDiffComments.Add(root, diffstream.DiffComment{
							Path: storedPath, Side: draft.side, StartLine: draft.startLine, EndLine: draft.endLine,
							AnchorKey:  diffstream.BuildRowKey(storedPath, draft.side, draft.endLine, anchor),
							AnchorText: anchor, Excerpt: excerpt, Body: body,
						})
					}
					a.setDiffDraftFor(root, nil)
					clearSel()
					a.signals.Notify(kit.DomainPanel)
				},
			})
			if draft.needsFocus {
				draft.needsFocus = false
				ui.Current().Post(func() {
					if draft.input.Valid() {
						draft.input.Focus()
					}
				})
			}
			return
		}
		if id, ok := strings.CutPrefix(keyStr, "cm:"); ok {
			cm, found := commentByID[id]
			if !found {
				return
			}
			diffstream.CommentCard(diffstream.CommentCardSpec{
				Key: fmt.Sprintf("git-dc-card-%d-%s", tabID, cm.ID), RangeLabel: cm.LineRangeLabel(),
				Body: cm.Body, Stale: cm.Stale, StaleLabel: m.GitP8CommentStale(),
				EditTip: m.GitP8CommentEdit(), DeleteTip: m.GitP8CommentDelete(),
				OnEdit: func() {
					a.setDiffDraftFor(root, &diffCommentDraft{
						repoRoot: root, itemKey: item.Key, path: cleanDiffCommentPath(cm.Path),
						side: cm.Side, startLine: cm.StartLine, endLine: cm.EndLine,
						editingID: cm.ID, textSig: ui.NewSignal(cm.Body), needsFocus: true,
					})
					a.signals.Notify(kit.DomainPanel)
				},
				OnDelete: func() {
					gitDiffComments.Delete(root, cm.ID)
					a.signals.Notify(kit.DomainPanel)
				},
			})
		}
	}
	ds.RenderAnnotation = func(ann editor.DiffAnnotation) {
		// 批注文案经 diffstream 组件转进子体，无法被认领为绑定：以语言为键只重建这一条批注。
		ui.DynamicOn(ui.Current().Locale, func(loc string) { renderAnnotation(ann, locales.In(loc)) })
	}
}
