// workspace_state.go 维护同窗口 BuildSidebar（V15b）与 BuildPage（V15）共享的无锁工作区状态、
// PR 列表/详情/单文件补丁异步 RPC 调度与防乱序世代控制。
package pullrequests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/molecules/diffstream"
	"plume/internal/ui/tokens/theme"
)

// prWorkspaceState 归属单个窗口在 UI 主线程独占访问，协调 BuildSidebar 与 BuildPage 的共享状态（零互斥锁）。
type prWorkspaceState struct {
	key  string
	refs int

	revSig          *ui.Signal[uint64]
	patchRevSig     *ui.Signal[uint64]
	filterQuerySig  *ui.Signal[string]
	reloadDetailSig *ui.Signal[uint64]

	items             []pluginapi.DiffWorkspaceItem
	accounts          []prWSAccountView
	accountsKnown     bool
	accountsLoading   bool
	accountErrors     map[string]string
	listLoading       bool
	listLoaded        bool
	listErr           string
	emptyHint         string
	lastFetchedAt     time.Time
	listGen           uint64
	accountsGen       uint64
	selectedID        string
	listFilter        string
	filterAccount     string
	filterPlatform    string
	filterRepo        string
	filterState       string
	detailTab         string
	detailOpenedKey   string
	summaryOpen       bool
	checksOpen        bool
	activityOpen      bool
	diffSplit         bool
	diffWrap          bool
	groupCollapsed    map[prWSGroup]bool
	activityItemExp   map[string]bool
	highlightUntil    map[string]time.Time
	details           map[string]*prWSDetailEntry
	detailGen         uint64
	diffCache         *diffstream.DiffStateCache
	diffCacheFromDeps bool
	diffPatches       map[string]*prWSPatchEntry
	diffMounts        map[string]*prWSDiffMountGroup
	diffLayoutSlots   map[*editor.DiffState]*prWSDiffLayoutSlot
	draftsByPR        map[string]*prWSReviewDraft
	pendingConfirm    *prWSReviewSnapshot
	settingsErr       string
	lastNetworkErr    bool
	pageMountSeq      uint64
	sidebarMountSeq   uint64
	periodicSeq       uint64
	periodicCancel    func()
	periodicSources   map[uint64]prPeriodicSource

	applyResult    func(pluginapi.DiffWorkspaceActionResponse) error
	handoffToAgent func(HandoffRequest)
	editorTheme    func(theme.Palette) *editor.Theme
	pageCall       func(method string, args json.RawMessage, done func(json.RawMessage, error))
	sidebarCall    func(method string, args json.RawMessage, done func(json.RawMessage, error))
	cache          *pluginsurface.ViewCache
	cacheHydrated  bool
}

const prWorkspaceCacheKey = "pr-ws"

type prWorkspaceSnapshot struct {
	accountsKnown bool
	accounts      []prWSAccountView
	accountErrors map[string]string
	listLoaded    bool
	items         []pluginapi.DiffWorkspaceItem
	emptyHint     string
	lastFetchedAt time.Time
	selectedID    string
}

// prWorkspaces 按窗口键字符串索引活动工作区实例（仅在 UI 主线程读写，refs 归零时由 ui.OnCleanup 立即回收）。
var prWorkspaces = map[string]*prWorkspaceState{}

func prWSWindowKey(v pluginsurface.View, ic prWSInitContext) string {
	if k := strings.TrimSpace(ic.WorkspaceKey); k != "" {
		return k
	}
	if w := strings.TrimSpace(v.WindowID); w != "" {
		return w
	}
	return "main"
}

func prWSParseInitContext(raw json.RawMessage) prWSInitContext {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return prWSInitContext{}
	}
	var ic prWSInitContext
	_ = json.Unmarshal(trimmed, &ic)
	return ic
}

func acquirePRWorkspace(key, initQuery string) *prWorkspaceState {
	if ws, ok := prWorkspaces[key]; ok && ws != nil {
		ws.refs++
		return ws
	}
	ws := &prWorkspaceState{
		key:             key,
		refs:            1,
		revSig:          ui.NewSignal(uint64(0)),
		patchRevSig:     ui.NewSignal(uint64(0)),
		filterQuerySig:  ui.NewSignal(strings.TrimSpace(initQuery)),
		reloadDetailSig: ui.NewSignal(uint64(0)),
		accountErrors:   map[string]string{},
		listFilter:      "all",
		detailTab:       "summary",
		summaryOpen:     true,
		diffWrap:        true,
		groupCollapsed:  map[prWSGroup]bool{},
		activityItemExp: map[string]bool{},
		highlightUntil:  map[string]time.Time{},
		details:         map[string]*prWSDetailEntry{},
		diffPatches:     map[string]*prWSPatchEntry{},
		diffMounts:      map[string]*prWSDiffMountGroup{},
		diffLayoutSlots: map[*editor.DiffState]*prWSDiffLayoutSlot{},
		draftsByPR:      map[string]*prWSReviewDraft{},
	}
	prWorkspaces[key] = ws
	return ws
}

func (ws *prWorkspaceState) hydrateCache(cache *pluginsurface.ViewCache) {
	if ws == nil || cache == nil {
		return
	}
	ws.cache = cache
	if ws.cacheHydrated || ws.accountsKnown || ws.listLoaded || cache.Load == nil {
		return
	}
	ws.cacheHydrated = true
	raw, ok := cache.Load(prWorkspaceCacheKey)
	if !ok {
		return
	}
	snap, ok := raw.(prWorkspaceSnapshot)
	if !ok {
		return
	}
	ws.accountsKnown = snap.accountsKnown
	ws.accounts = slices.Clone(snap.accounts)
	if len(snap.accountErrors) > 0 {
		ws.accountErrors = maps.Clone(snap.accountErrors)
	}
	ws.listLoaded = snap.listLoaded
	ws.items = slices.Clone(snap.items)
	ws.emptyHint = snap.emptyHint
	ws.lastFetchedAt = snap.lastFetchedAt
	if ws.selectedID == "" {
		ws.selectedID = snap.selectedID
	}
}

func (ws *prWorkspaceState) saveCacheSnapshot() {
	if ws == nil || ws.cache == nil || ws.cache.Save == nil || (!ws.accountsKnown && !ws.listLoaded) {
		return
	}
	ws.cache.Save(prWorkspaceCacheKey, prWorkspaceSnapshot{
		accountsKnown: ws.accountsKnown,
		accounts:      slices.Clone(ws.accounts),
		accountErrors: maps.Clone(ws.accountErrors),
		listLoaded:    ws.listLoaded,
		items:         slices.Clone(ws.items),
		emptyHint:     ws.emptyHint,
		lastFetchedAt: ws.lastFetchedAt,
		selectedID:    ws.selectedID,
	})
}

func releasePRWorkspace(ws *prWorkspaceState) {
	if ws == nil {
		return
	}
	ws.refs--
	if ws.refs > 0 {
		return
	}
	ws.saveCacheSnapshot()
	ws.stopPeriodicTimer()
	clear(ws.periodicSources)
	if ws.diffCache != nil {
		ws.diffCache.Clear()
		ws.diffCache = nil
	}
	clear(ws.diffPatches)
	clear(ws.diffMounts)
	clear(ws.diffLayoutSlots)
	clear(ws.details)
	delete(prWorkspaces, ws.key)
}

func (ws *prWorkspaceState) ensureDiffCache(deps Deps) *diffstream.DiffStateCache {
	if deps.NewDiffCache != nil && !ws.diffCacheFromDeps {
		if ws.diffCache != nil {
			ws.diffCache.Clear()
		}
		if c := deps.NewDiffCache(); c != nil {
			ws.diffCache = c
			ws.diffCacheFromDeps = true
		}
	}
	if ws.diffCache == nil {
		ws.diffCache = diffstream.NewDiffStateCache(diffstream.DiffStateCacheOptions{})
	}
	return ws.diffCache
}

func (ws *prWorkspaceState) bump() {
	if ws == nil || ws.revSig == nil {
		return
	}
	ws.revSig.Set(ws.revSig.Peek() + 1)
}

func (ws *prWorkspaceState) bumpPatch() {
	if ws == nil || ws.patchRevSig == nil {
		return
	}
	ws.patchRevSig.Set(ws.patchRevSig.Peek() + 1)
}

func (ws *prWorkspaceState) hasOverlay() bool {
	return ws != nil && ws.pendingConfirm != nil
}

func (ws *prWorkspaceState) applyInitFilters(ic prWSInitContext) {
	if f := strings.TrimSpace(ic.Filter); f != "" && ws.listFilter == "all" {
		ws.listFilter = prWSNormalizeListFilter(f)
	}
	if a := strings.TrimSpace(ic.AccountID); a != "" && ws.filterAccount == "" {
		ws.filterAccount = a
	}
	if p := strings.TrimSpace(ic.Platform); p != "" && ws.filterPlatform == "" {
		ws.filterPlatform = strings.ToLower(p)
	}
	if r := strings.TrimSpace(ic.Repo); r != "" && ws.filterRepo == "" {
		ws.filterRepo = r
	}
	if st := strings.TrimSpace(ic.State); st != "" && ws.filterState == "" {
		ws.filterState = strings.ToLower(st)
	}
	if t := strings.TrimSpace(ic.Tab); t == "summary" || t == "code" {
		ws.detailTab = t
	}
	if sel := prWSFirstNonEmpty(ic.SelectItemID, ic.ItemID); sel != "" && ws.selectedID == "" {
		ws.selectedID = sel
	}
}

func (ws *prWorkspaceState) setFilterQuery(q string) {
	if ws.filterQuerySig.Peek() != q {
		ws.filterQuerySig.Set(q)
	}
	ws.bump()
}

func (ws *prWorkspaceState) itemByID(id string) (pluginapi.DiffWorkspaceItem, bool) {
	for _, it := range ws.items {
		if it.ID == id {
			return it, true
		}
	}
	return pluginapi.DiffWorkspaceItem{}, false
}

// selectPR 切换当前选中 PR：仅用户显式点击（markRead=true）才发送 mark_read 消耗未读，
// 首屏自动选中（markRead=false）严禁清除未读状态。
func (ws *prWorkspaceState) selectPR(
	itemID string,
	markRead bool,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	disposed func() bool,
) {
	itemID = strings.TrimSpace(itemID)
	if itemID == "" {
		return
	}
	changed := ws.selectedID != itemID
	ws.selectedID = itemID
	if changed {
		ws.detailOpenedKey = ""
		ws.summaryOpen = true
		ws.checksOpen = false
		ws.activityOpen = false
		clear(ws.activityItemExp)
	}
	if markRead {
		if it, ok := ws.itemByID(itemID); ok && it.Unread {
			ws.markPRRead(itemID, callFn, disposed)
		}
	}
	ws.bump()
}

func (ws *prWorkspaceState) markPRRead(
	itemID string,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	disposed func() bool,
) {
	ws.setItemUnreadLocal(itemID, false)
	if callFn == nil {
		return
	}
	req := pluginapi.DiffWorkspaceActionRequest{
		ItemID:   itemID,
		ActionID: prActionMarkRead,
	}
	callFn(pluginapi.DiffWorkspaceRPCAction, prWSMarshalArgs(req), func(raw json.RawMessage, err error) {
		if disposed != nil && disposed() {
			return
		}
		if err != nil {
			// 标记已读失败时恢复未读点，确保与服务端权威状态一致。
			ws.setItemUnreadLocal(itemID, true)
			ws.bump()
			return
		}
		if resp, decErr := prWSDecodeJSON[pluginapi.DiffWorkspaceActionResponse](raw); decErr == nil && resp.Unread != nil {
			ws.setItemUnreadLocal(itemID, *resp.Unread)
			ws.bump()
		}
	})
}

func (ws *prWorkspaceState) setItemUnreadLocal(itemID string, unread bool) {
	for i := range ws.items {
		if ws.items[i].ID == itemID {
			ws.items[i].Unread = unread
		}
	}
	if ent := ws.details[itemID]; ent != nil && ent.detail != nil {
		ent.detail.Item.Unread = unread
	}
}

func (ws *prWorkspaceState) loadAccounts(
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	disposed func() bool,
) {
	if callFn == nil {
		return
	}
	ws.accountsGen++
	gen := ws.accountsGen
	ws.accountsLoading = true
	callFn(prRPCAccountsList, json.RawMessage(`{}`), func(raw json.RawMessage, err error) {
		if (disposed != nil && disposed()) || gen != ws.accountsGen {
			return
		}
		ws.accountsLoading = false
		if err != nil {
			// 兼容未实现 pr.accounts.list 的纯 diff_workspace 替身，不展示误报错误。
			return
		}
		resp, decErr := prWSDecodeJSON[prWSAccountsListResp](raw)
		if decErr != nil {
			return
		}
		ws.accounts = resp.Accounts
		ws.accountsKnown = true
		clear(ws.accountErrors)
		for k, v := range resp.AccountErrors {
			if msg := strings.TrimSpace(v); msg != "" {
				ws.accountErrors[k] = msg
			}
		}
		if resp.FetchedAtUnix > 0 {
			fetched := time.Unix(resp.FetchedAtUnix, 0)
			if fetched.After(ws.lastFetchedAt) {
				ws.lastFetchedAt = fetched
			}
		}
		ws.lastNetworkErr = ws.listErr != "" || len(ws.accountErrors) > 0
		ws.saveCacheSnapshot()
		ws.bump()
	})
}

func (ws *prWorkspaceState) loadList(
	refresh bool,
	now time.Time,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	disposed func() bool,
) {
	ws.loadListPages(refresh, now, callFn, disposed)
}

func (ws *prWorkspaceState) loadDetail(
	itemID string,
	force bool,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	disposed func() bool,
) {
	itemID = strings.TrimSpace(itemID)
	if itemID == "" || callFn == nil {
		return
	}
	if !force {
		if existing := ws.details[itemID]; existing != nil && (existing.loading || existing.detail != nil) {
			return
		}
	}
	if force {
		ws.invalidatePRDiffState(itemID)
	}
	ws.detailGen++
	gen := ws.detailGen
	ws.details[itemID] = &prWSDetailEntry{loading: true, gen: gen}
	ws.bump()

	req := pluginapi.DiffWorkspaceDetailRequest{
		ItemID:  itemID,
		Refresh: force,
	}
	callFn(pluginapi.DiffWorkspaceRPCDetail, prWSMarshalArgs(req), func(raw json.RawMessage, err error) {
		if disposed != nil && disposed() {
			return
		}
		cur := ws.details[itemID]
		if cur == nil || cur.gen != gen {
			return
		}
		cur.loading = false
		if err != nil {
			cur.errText = err.Error()
			ws.bump()
			return
		}
		resp, decErr := prWSDecodeJSON[pluginapi.DiffWorkspaceDetailResponse](raw)
		if decErr != nil {
			cur.errText = decErr.Error()
			ws.bump()
			return
		}
		if resp.Item.ID == "" {
			resp.Item.ID = itemID
		}
		cur.detail = &resp
		cur.errText = ""
		ws.loadDetailMeta(itemID, resp.Item, gen, callFn, disposed)

		// 首次打开该 PR 详情时：有失败检查自动展开「检查」区，单条评论默认展开。
		if ws.selectedID == itemID && ws.detailOpenedKey != itemID {
			ws.detailOpenedKey = itemID
			if prWSHasFailedChecks(resp.Checks) {
				ws.checksOpen = true
			}
			if len(resp.Comments) == 1 {
				ws.activityItemExp[prWSCommentEntryKey(resp.Comments[0], 0)] = true
			}
		}
		ws.bump()
	})
}

func (ws *prWorkspaceState) invalidatePRDiffState(itemID string) {
	prefix := itemID + "\x00"
	for fk := range ws.diffPatches {
		if strings.HasPrefix(fk, prefix) {
			delete(ws.diffPatches, fk)
		}
	}
	if ws.diffCache != nil {
		ws.diffCache.InvalidatePrefix(ws.prCachePrefix(itemID))
	}
}

func (ws *prWorkspaceState) prCachePrefix(itemID string) string {
	acct, repo, num := "", "", 0
	if ent := ws.details[itemID]; ent != nil && ent.detail != nil {
		acct = strings.TrimSpace(ent.detail.Item.Meta["accountId"])
		repo = strings.ToLower(strings.TrimSpace(ent.detail.Item.Repo))
		num = ent.detail.Item.Number
	} else if it, ok := ws.itemByID(itemID); ok {
		acct = strings.TrimSpace(it.Meta["accountId"])
		repo = strings.ToLower(strings.TrimSpace(it.Repo))
		num = it.Number
	}
	return fmt.Sprintf("%s\x00%s\x00#%d\x00%s\x00", acct, repo, num, itemID)
}

func (ws *prWorkspaceState) filePatchKey(itemID, filePath string) string {
	return itemID + "\x00" + filePath
}

func (ws *prWorkspaceState) fileCacheKey(itemID, filePath string) string {
	return ws.prCachePrefix(itemID) + filePath
}

func (ws *prWorkspaceState) isFileOpen(fk string) bool {
	ent := ws.diffPatches[fk]
	return ent != nil && ent.open
}

func (ws *prWorkspaceState) ensurePatchEntry(fk string) *prWSPatchEntry {
	ent := ws.diffPatches[fk]
	if ent == nil {
		ent = &prWSPatchEntry{}
		ws.diffPatches[fk] = ent
	}
	return ent
}

func (ws *prWorkspaceState) toggleFileOpen(
	prKey string,
	f pluginapi.DiffWorkspaceFile,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	isDisposed func() bool,
) {
	fk := ws.filePatchKey(prKey, f.Path)
	nextOpen := !ws.isFileOpen(fk)
	ws.setFileOpen(prKey, f, nextOpen, callFn, isDisposed)
	ws.bump()
}

func (ws *prWorkspaceState) setFileOpen(
	prKey string,
	f pluginapi.DiffWorkspaceFile,
	open bool,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	isDisposed func() bool,
) {
	fk := ws.filePatchKey(prKey, f.Path)
	ent := ws.ensurePatchEntry(fk)
	ent.open = open
	if !open || f.Binary || ent.resp.Binary {
		return
	}
	ver := prDiffFileVersion(f, ent)
	ck := ws.fileCacheKey(prKey, f.Path)
	if ws.diffCache != nil && ws.diffCache.Has(ck, ver) {
		return
	}
	if src, ready := prDiffSourceFor(f, ent); ready {
		if ws.diffCache != nil {
			ws.diffCache.GetOrBuild(ck, ver, func() (diffstream.DiffSource, bool) {
				return src, true
			})
		}
		return
	}
	if ent.loading || callFn == nil {
		return
	}
	ws.loadFilePatch(prKey, f, ent, callFn, isDisposed)
}

func (ws *prWorkspaceState) loadFilePatch(
	prKey string,
	f pluginapi.DiffWorkspaceFile,
	ent *prWSPatchEntry,
	callFn func(string, json.RawMessage, func(json.RawMessage, error)),
	isDisposed func() bool,
) {
	if callFn == nil || ent == nil {
		return
	}
	ent.gen++
	gen := ent.gen
	ent.loading = true
	ent.errText = ""
	req := pluginapi.DiffWorkspacePatchRequest{
		ItemID:   prKey,
		FilePath: f.Path,
		PatchRef: f.PatchRef,
		Version:  f.Version,
	}
	callFn(pluginapi.DiffWorkspaceRPCPatch, prWSMarshalArgs(req), func(raw json.RawMessage, err error) {
		if (isDisposed != nil && isDisposed()) || ent.gen != gen {
			return
		}
		ent.loading = false
		if err != nil {
			ent.errText = err.Error()
			ws.bumpPatch()
			return
		}
		resp, decErr := prWSDecodeJSON[pluginapi.DiffWorkspacePatchResponse](raw)
		if decErr != nil {
			ent.errText = decErr.Error()
			ws.bumpPatch()
			return
		}
		ent.resp = resp
		ent.loaded = true
		ent.errText = ""
		// 仅在文件仍处于展开态且非二进制时才按需构建 DiffState，确保折叠文件绝不构造编辑器。
		if ent.open && !resp.Binary && ws.diffCache != nil {
			ck := ws.fileCacheKey(prKey, f.Path)
			ver := prDiffFileVersion(f, ent)
			if src, ok := prDiffSourceFor(f, ent); ok {
				ws.diffCache.GetOrBuild(ck, ver, func() (diffstream.DiffSource, bool) {
					return src, true
				})
			}
		}
		ws.bumpPatch()
	})
}
