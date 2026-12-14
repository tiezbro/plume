// gallery_state.go 管理画廊视图的挂载级 UI 状态、异步 media_gallery.* RPC、
// 订阅事件分发（刷新、会话删除自动退出详情、回合启停同步）与改图完成自动切图协调。
package image

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/atoms/layout"
	"plume/internal/ui/engines/pluginsurface"
)

const (
	rpcMediaGalleryList   = pluginapi.MediaGalleryRPCList
	rpcMediaGalleryDetail = pluginapi.MediaGalleryRPCDetail
	rpcMediaGalleryAction = pluginapi.MediaGalleryRPCAction
	rpcImageGetPanelWidth = "image.get_panel_width"
	rpcImageSetPanelWidth = "image.set_panel_width"
	rpcImageDetailMeta    = "image.detail_meta"

	actionGalleryAttach           = "attach"
	actionGalleryCopy             = "copy"
	actionGalleryRecordAnnotation = "record_annotation"
	actionGalleryOpenSession      = "open_session"
	actionGalleryDownload         = "download"
	actionGalleryStopSession      = "stop_session"

	galleryNarrowBreakpoint float32 = 760
	galleryMaxContentWidth  float32 = 1320
	galleryAwaitEditTimeout         = 10 * time.Minute
	galleryPanelDefaultW    float32 = 340
	galleryPanelMinW        float32 = 280
	galleryPanelMaxW        float32 = 520
	galleryMaxFetchedItems          = 2000
	galleryLightboxMinScale float32 = 0.25
	galleryLightboxMaxScale float32 = 5.0
)

type panelWidthPayload struct {
	Width float32 `json:"width"`
}

type galleryInitContext struct {
	ItemID            string   `json:"itemId,omitempty"`
	OpenItemID        string   `json:"openItemId,omitempty"`
	MediaRef          string   `json:"mediaRef,omitempty"`
	PanelWidth        float32  `json:"panelWidth,omitempty"`
	RunningSessionIDs []string `json:"runningSessionIds,omitempty"`
}

type galleryEventPayload struct {
	SessionID         string   `json:"sessionId,omitempty"`
	ItemID            string   `json:"itemId,omitempty"`
	MediaRef          string   `json:"mediaRef,omitempty"`
	Running           *bool    `json:"running,omitempty"`
	RunningSessionIDs []string `json:"runningSessionIds,omitempty"`
}

// galleryState 持有单次 BuildGallery 挂载的全部 UI 主线程状态与信号（零互斥锁）。
type galleryState struct {
	view     pluginsurface.View
	deps     Deps
	ctx      *ui.Context
	disposed bool

	// 列表与详情权威数据（仅在 UI 主线程读写）。
	allItems      []pluginapi.MediaGalleryItem
	searchItems   []pluginapi.MediaGalleryItem
	useServerList bool
	listHasMore   bool
	emptyLibrary  bool
	loadingList   bool
	detail        *pluginapi.MediaGalleryDetailResponse
	detailMeta    map[string]galleryDetailMeta
	loadingDetail bool
	pendingOpenID string
	pendingRef    string

	// 防竞态世代号。
	listGen        uint64
	searchGen      uint64
	detailGen      uint64
	panelWidthGen  uint64
	panelWidthUser bool

	// 交互与表单状态。
	galleryScroll       *ui.ScrollState
	detailScroll        *ui.ScrollState
	searchQuery         string
	searchEl            ui.Element
	openItemID          string
	pendingDetailBack   bool
	panelWidth          float32
	persistedPanelWidth float32
	panelResizer        layout.EdgeResizerState
	detailBackEl        ui.Element
	stageEl             ui.Element
	editDraft           string
	editDraftVer        uint64
	editEl              ui.Element
	editSubmitting      bool
	markedMediaRef      string
	markedItemID        string
	markedVer           uint64
	awaitEditFromID     string
	awaitEditMarkedID   string
	awaitEditSince      time.Time
	runningSessions     map[string]bool

	// 详情与全屏灯箱动效状态。
	detailMotion galleryDetailMotion
	motionLoop   *ui.FrameLoop
	lb           galleryLightboxState

	// MyGo 1.0 响应式信号（仅 UI 主线程读写）。
	dataRevSig       *ui.Signal[uint64]
	detailRevSig     *ui.Signal[uint64]
	markedRevSig     *ui.Signal[uint64]
	runningRevSig    *ui.Signal[uint64]
	motionRevSig     *ui.Signal[uint64]
	searchQuerySig   *ui.Signal[string]
	openItemIDSig    *ui.Signal[string]
	editDraftSig     *ui.Signal[string]
	errorTextSig     *ui.Signal[string]
	panelWidthSig    *ui.Signal[float32]
	copiedPromptSig  *ui.Signal[bool]
	closingDetailSig *ui.Signal[bool]
	editFocusedSig   *ui.Signal[bool]
}

func newGalleryState(v pluginsurface.View, deps Deps, c *ui.Context) *galleryState {
	initW := galleryPanelDefaultW
	running := make(map[string]bool)
	var initOpenID, initMediaRef string
	var initCtx galleryInitContext
	if decodeJSON(v.InitialContext, &initCtx) {
		if validPanelWidth(initCtx.PanelWidth) {
			initW = clampPanelWidth(initCtx.PanelWidth, galleryPanelMaxW)
		}
		initOpenID = firstNonEmpty(initCtx.OpenItemID, initCtx.ItemID)
		initMediaRef = strings.TrimSpace(initCtx.MediaRef)
		for _, sid := range initCtx.RunningSessionIDs {
			if clean := strings.TrimSpace(sid); clean != "" {
				running[clean] = true
			}
		}
	}
	return &galleryState{
		view:                v,
		deps:                deps,
		ctx:                 c,
		emptyLibrary:        true,
		detailMeta:          make(map[string]galleryDetailMeta),
		pendingOpenID:       initOpenID,
		pendingRef:          initMediaRef,
		galleryScroll:       ui.NewScrollState(),
		detailScroll:        ui.NewScrollState(),
		panelWidth:          initW,
		persistedPanelWidth: initW,
		runningSessions:     running,
		lb:                  newGalleryLightboxState(),
		dataRevSig:          ui.NewSignal[uint64](0),
		detailRevSig:        ui.NewSignal[uint64](0),
		markedRevSig:        ui.NewSignal[uint64](0),
		runningRevSig:       ui.NewSignal[uint64](0),
		motionRevSig:        ui.NewSignal[uint64](0),
		searchQuerySig:      ui.NewSignal(""),
		openItemIDSig:       ui.NewSignal(""),
		editDraftSig:        ui.NewSignal(""),
		errorTextSig:        ui.NewSignal(""),
		panelWidthSig:       ui.NewSignal(initW),
		copiedPromptSig:     ui.NewSignal(false),
		closingDetailSig:    ui.NewSignal(false),
		editFocusedSig:      ui.NewSignal(false),
	}
}

func (st *galleryState) dispose() {
	st.disposed = true
	st.listGen++
	st.searchGen++
	st.detailGen++
	st.panelWidthGen++
	if st.lb.cancelCopy != nil {
		st.lb.cancelCopy()
		st.lb.cancelCopy = nil
	}
	if st.motionLoop != nil {
		st.motionLoop.Stop()
		st.motionLoop = nil
	}
	st.detailMotion.reset()
	st.lb.flight.Reset()
	st.lb.slide.Reset()
	st.syncLightboxOwner("")
}

func (st *galleryState) syncLightboxOwner(mediaRef string) {
	if st != nil && st.deps.SetLightboxOwned != nil {
		st.deps.SetLightboxOwned(strings.TrimSpace(mediaRef))
	}
}

func (st *galleryState) now() time.Time {
	if st.ctx != nil {
		return st.ctx.Now()
	}
	return time.Now()
}

func bumpRev(sig *ui.Signal[uint64]) {
	if sig != nil {
		sig.Set(sig.Peek() + 1)
	}
}

func setSignalIfChanged[T comparable](sig *ui.Signal[T], v T) {
	if sig != nil && sig.Peek() != v {
		sig.Set(v)
	}
}

func (st *galleryState) setError(msg string) {
	setSignalIfChanged(st.errorTextSig, strings.TrimSpace(msg))
}

func (st *galleryState) setSearchQuery(q string) {
	st.searchQuery = q
	setSignalIfChanged(st.searchQuerySig, q)
	if st.listHasMore {
		st.loadSearchList(q)
	} else if st.useServerList {
		st.useServerList = false
		st.searchItems = nil
		bumpRev(st.dataRevSig)
	}
}

func (st *galleryState) setEditDraft(text string) {
	st.editDraft = text
	st.editDraftVer++
	setSignalIfChanged(st.editDraftSig, text)
}

func (st *galleryState) setOpenItemID(id string) {
	clean := strings.TrimSpace(id)
	st.openItemID = clean
	setSignalIfChanged(st.openItemIDSig, clean)
}

func (st *galleryState) setMarkedMedia(mediaRef, itemID string) {
	st.markedMediaRef = strings.TrimSpace(mediaRef)
	st.markedItemID = strings.TrimSpace(itemID)
	st.markedVer++
	bumpRev(st.markedRevSig)
}

func (st *galleryState) clearMarkedMedia() {
	if st.markedMediaRef == "" && st.markedItemID == "" {
		return
	}
	st.markedMediaRef = ""
	st.markedItemID = ""
	st.markedVer++
	bumpRev(st.markedRevSig)
}

func (st *galleryState) clearDetailTransient() {
	st.clearMarkedMedia()
	setSignalIfChanged(st.copiedPromptSig, false)
}

func (st *galleryState) isSessionRunning(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	return sid != "" && st.runningSessions[sid]
}

func (st *galleryState) findItemByID(id string) (pluginapi.MediaGalleryItem, bool) {
	target := strings.TrimSpace(id)
	if target == "" {
		return pluginapi.MediaGalleryItem{}, false
	}
	if st.detail != nil {
		if st.detail.Item.ID == target || st.detail.Item.MediaRef == target {
			return st.detail.Item, true
		}
		for _, member := range st.detail.Family {
			if member.ID == target || member.MediaRef == target {
				return member, true
			}
		}
	}
	for _, list := range [][]pluginapi.MediaGalleryItem{st.allItems, st.searchItems} {
		for _, it := range list {
			if it.ID == target || it.MediaRef == target {
				return it, true
			}
		}
	}
	return pluginapi.MediaGalleryItem{}, false
}

func (st *galleryState) callRPC(method string, payload any, done func(json.RawMessage, error)) {
	if st.view.Call == nil {
		return
	}
	args := marshalJSON(payload)
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	st.view.Call(method, args, func(raw json.RawMessage, err error) {
		if st.disposed || done == nil {
			return
		}
		done(raw, err)
	})
}

func (st *galleryState) loadList(refresh bool) {
	if st.view.Call == nil {
		return
	}
	st.listGen++
	gen := st.listGen
	st.loadingList = true
	st.setError("")
	bumpRev(st.dataRevSig)
	st.fetchListPage(gen, refresh, 0, "", nil)
}

func (st *galleryState) fetchListPage(
	gen uint64,
	refresh bool,
	offset int,
	cursor string,
	acc []pluginapi.MediaGalleryItem,
) {
	req := pluginapi.MediaGalleryListRequest{
		Offset:  offset,
		Limit:   pluginapi.MaxViewListLimit,
		Cursor:  cursor,
		Refresh: refresh && offset == 0 && cursor == "",
	}
	st.callRPC(rpcMediaGalleryList, req, func(raw json.RawMessage, err error) {
		if gen != st.listGen {
			return
		}
		if err != nil {
			st.loadingList = false
			st.setError(err.Error())
			bumpRev(st.dataRevSig)
			return
		}
		var resp pluginapi.MediaGalleryListResponse
		if !decodeJSON(raw, &resp) {
			st.loadingList = false
			bumpRev(st.dataRevSig)
			return
		}
		merged := append(acc, resp.Items...)
		if resp.HasMore && len(resp.Items) > 0 && len(merged) < galleryMaxFetchedItems {
			nextOffset := resp.Offset + len(resp.Items)
			if resp.NextCursor != "" {
				nextOffset = 0
			}
			st.fetchListPage(gen, false, nextOffset, resp.NextCursor, merged)
			return
		}
		st.loadingList = false
		st.allItems = merged
		clear(st.detailMeta)
		st.listHasMore = resp.HasMore
		st.emptyLibrary = resp.EmptyLibrary || len(merged) == 0
		st.useServerList = false
		st.searchItems = nil
		st.reconcileAfterListRefresh()
		bumpRev(st.dataRevSig)
	})
}

func (st *galleryState) loadSearchList(query string) {
	q := strings.TrimSpace(query)
	if q == "" {
		st.searchGen++
		st.useServerList = false
		st.searchItems = nil
		bumpRev(st.dataRevSig)
		return
	}
	if st.view.Call == nil {
		return
	}
	st.searchGen++
	gen := st.searchGen
	req := pluginapi.MediaGalleryListRequest{Query: q, Limit: pluginapi.MaxViewListLimit}
	st.callRPC(rpcMediaGalleryList, req, func(raw json.RawMessage, err error) {
		if gen != st.searchGen {
			return
		}
		if err != nil {
			st.setError(err.Error())
			return
		}
		var resp pluginapi.MediaGalleryListResponse
		if !decodeJSON(raw, &resp) {
			return
		}
		st.searchItems = resp.Items
		st.useServerList = true
		bumpRev(st.dataRevSig)
	})
}

func (st *galleryState) reconcileAfterListRefresh() {
	if st.pendingOpenID != "" || st.pendingRef != "" {
		targetID, targetRef := st.pendingOpenID, st.pendingRef
		st.pendingOpenID, st.pendingRef = "", ""
		for _, it := range st.allItems {
			if (targetID != "" && it.ID == targetID) || (targetRef != "" && it.MediaRef == targetRef) {
				st.openDetailSettled(it.ID)
				break
			}
		}
	}
	st.reconcileAwaitEdit()
	if st.openItemID != "" {
		if _, exists := st.findItemByID(st.openItemID); !exists {
			st.closeDetailImmediate()
			return
		}
		st.loadDetail(st.openItemID)
	}
}

func (st *galleryState) loadDetail(itemID string) {
	cleanID := strings.TrimSpace(itemID)
	if cleanID == "" || st.view.Call == nil {
		return
	}
	st.detailGen++
	gen := st.detailGen
	st.loadingDetail = true
	st.loadDetailMeta(cleanID, gen)
	st.callRPC(rpcMediaGalleryDetail, pluginapi.MediaGalleryDetailRequest{ItemID: cleanID}, func(raw json.RawMessage, err error) {
		if gen != st.detailGen {
			return
		}
		st.loadingDetail = false
		if err != nil {
			st.setError(err.Error())
			bumpRev(st.detailRevSig)
			return
		}
		var resp pluginapi.MediaGalleryDetailResponse
		if !decodeJSON(raw, &resp) || strings.TrimSpace(resp.Item.ID) == "" {
			bumpRev(st.detailRevSig)
			return
		}
		st.detail = &resp
		st.loadFamilyMeta(resp.Family, cleanID, gen)
		if st.openItemID != "" && st.openItemID != resp.Item.ID && st.openItemID == resp.Item.MediaRef {
			st.setOpenItemID(resp.Item.ID)
		}
		bumpRev(st.detailRevSig)
	})
}

func (st *galleryState) reconcileAwaitEdit() {
	if st.awaitEditFromID == "" {
		return
	}
	if st.now().Sub(st.awaitEditSince) > galleryAwaitEditTimeout {
		st.awaitEditFromID, st.awaitEditMarkedID, st.awaitEditSince = "", "", time.Time{}
		return
	}
	sinceUnix := st.awaitEditSince.Unix()
	var best pluginapi.MediaGalleryItem
	found := false
	for _, it := range st.allItems {
		if !isDrawnItem(it) || it.CreatedAtUnix < sinceUnix || it.ID == st.awaitEditFromID {
			continue
		}
		derived := slices.Contains(it.ParentIDs, st.awaitEditFromID) ||
			(st.awaitEditMarkedID != "" && slices.Contains(it.ParentIDs, st.awaitEditMarkedID))
		if !derived {
			continue
		}
		if !found || compareItemEarliest(it, best) < 0 {
			best = it
			found = true
		}
	}
	if !found {
		return
	}
	fromID := st.awaitEditFromID
	st.awaitEditFromID, st.awaitEditMarkedID, st.awaitEditSince = "", "", time.Time{}
	if st.openItemID == fromID {
		st.openDetailSettled(best.ID)
	}
}

func (st *galleryState) runGalleryAction(
	itemID, actionID string,
	params map[string]string,
	onSuccess func(pluginapi.MediaGalleryActionResponse),
	onDone ...func(),
) {
	finish := func() {
		if len(onDone) > 0 && onDone[0] != nil {
			onDone[0]()
		}
	}
	if st.view.Call == nil || strings.TrimSpace(itemID) == "" || strings.TrimSpace(actionID) == "" {
		finish()
		return
	}
	st.setError("")
	req := pluginapi.MediaGalleryActionRequest{
		ItemID:   strings.TrimSpace(itemID),
		ActionID: strings.TrimSpace(actionID),
		Params:   params,
	}
	st.callRPC(rpcMediaGalleryAction, req, func(raw json.RawMessage, err error) {
		finish()
		if err != nil {
			st.setError(err.Error())
			return
		}
		var resp pluginapi.MediaGalleryActionResponse
		if !decodeJSON(raw, &resp) {
			return
		}
		if !resp.OK {
			if msg := strings.TrimSpace(resp.Message); msg != "" {
				st.setError(msg)
			}
			return
		}
		if onSuccess != nil {
			onSuccess(resp)
		}
		if resp.Refresh {
			st.loadList(true)
		}
	})
}

func (st *galleryState) applyHostResult(resp pluginapi.MediaGalleryActionResponse) (ActionOutcome, bool) {
	if st.deps.ApplyResult == nil {
		return ActionOutcomeApplied, true
	}
	outcome, err := st.deps.ApplyResult(resp)
	if err != nil {
		st.setError(err.Error())
		return ActionOutcomeApplied, false
	}
	return outcome, true
}

func (st *galleryState) handleEvent(topic string, payload json.RawMessage) {
	if st.disposed {
		return
	}
	var ev galleryEventPayload
	_ = decodeJSON(payload, &ev)
	switch strings.ToLower(strings.TrimSpace(topic)) {
	case "gallery.updated", "media_gallery.updated", "media_gallery.changed", "image.updated":
		st.loadList(true)
	case "session.deleted", "session_deleted":
		if sid := strings.TrimSpace(ev.SessionID); sid != "" {
			delete(st.runningSessions, sid)
			bumpRev(st.runningRevSig)
			if cur, ok := st.findItemByID(st.openItemID); ok && strings.TrimSpace(cur.SessionID) == sid {
				st.closeDetailImmediate()
			}
			// 同步剔除已删会话条目并向后端重查权威列表，保证详情自动退出与画廊即时刷新。
			st.allItems = slices.DeleteFunc(append([]pluginapi.MediaGalleryItem(nil), st.allItems...), func(it pluginapi.MediaGalleryItem) bool {
				return strings.TrimSpace(it.SessionID) == sid
			})
			if len(st.allItems) == 0 {
				st.emptyLibrary = true
			}
			bumpRev(st.dataRevSig)
		}
		st.loadList(true)
	case "turn.started", "session.turn_started", "session.running":
		if sid := strings.TrimSpace(ev.SessionID); sid != "" {
			st.runningSessions[sid] = true
			bumpRev(st.runningRevSig)
		}
	case "turn.finished", "session.turn_finished", "session.idle", "turn.stopped":
		if sid := strings.TrimSpace(ev.SessionID); sid != "" {
			delete(st.runningSessions, sid)
			bumpRev(st.runningRevSig)
		}
		if st.awaitEditFromID != "" {
			st.loadList(true)
		}
	case "session.state", "running_sessions":
		if ev.Running != nil && strings.TrimSpace(ev.SessionID) != "" {
			sid := strings.TrimSpace(ev.SessionID)
			if *ev.Running {
				st.runningSessions[sid] = true
			} else {
				delete(st.runningSessions, sid)
			}
			bumpRev(st.runningRevSig)
			return
		}
		clear(st.runningSessions)
		for _, sid := range ev.RunningSessionIDs {
			if clean := strings.TrimSpace(sid); clean != "" {
				st.runningSessions[clean] = true
			}
		}
		bumpRev(st.runningRevSig)
	case "gallery.open", "media_gallery.open":
		if target := firstNonEmpty(ev.ItemID, ev.MediaRef); target != "" {
			if it, ok := st.findItemByID(target); ok {
				st.openDetailSettled(it.ID)
			} else {
				st.pendingOpenID = strings.TrimSpace(ev.ItemID)
				st.pendingRef = strings.TrimSpace(ev.MediaRef)
				st.loadList(true)
			}
		}
	}
}
