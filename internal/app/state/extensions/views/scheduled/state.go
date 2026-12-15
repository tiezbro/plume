// state.go 维护定时任务原生页的挂载实例级局部状态、RPC 协议结构体、
// 快照应用、脏草稿与焦点保护及高亮/防连点定时器管理（全主线程零互斥锁）。
package scheduled

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
)

const (
	rpcList        = "scheduled.list"
	rpcSave        = "scheduled.save"
	rpcRemove      = "scheduled.remove"
	rpcRunNow      = "scheduled.run_now"
	rpcMarkAllSeen = "scheduled.mark_all_seen"
	rpcOpenSession = "scheduled.open_session"

	topicScheduledChanged    = "scheduled.changed"
	gestureActionOpenSession = "openSession"

	focusLitDur    = 1200 * time.Millisecond
	runCooldownDur = 1500 * time.Millisecond
)

type timeMenuPart uint8

const (
	timePartHour timeMenuPart = iota
	timePartMinute
)

type openTimeMenu struct {
	taskID     string
	part       timeMenuPart
	justOpened bool
}

type pendingDelete struct {
	taskID   string
	taskName string
}

type sessionStatusItem struct {
	Exists bool   `json:"exists"`
	Status string `json:"status,omitempty"`
}

type snapshotPayload struct {
	Locale             string                       `json:"locale"`
	Tasks              []pluginapi.ScheduledTask    `json:"tasks"`
	UnseenFailureCount *int                         `json:"unseenFailureCount,omitempty"`
	ServerNowUnixMs    int64                        `json:"serverNowUnixMs,omitempty"`
	FocusTaskID        string                       `json:"focusTaskId,omitempty"`
	SessionStatus      map[string]sessionStatusItem `json:"sessionStatus,omitempty"`
	Task               *pluginapi.ScheduledTask     `json:"task,omitempty"`
	SessionID          string                       `json:"sessionId,omitempty"`
}

type queuedTaskEdit struct {
	apply func(cur pluginapi.ScheduledTask) (next pluginapi.ScheduledTask, changed bool, errMsg string)
	done  func(saved pluginapi.ScheduledTask, ok bool)
}

type taskCardDraft struct {
	taskID string

	nameSig                *ui.Signal[string]
	promptSig              *ui.Signal[string]
	kindSig                *ui.Signal[int]
	intervalSig            *ui.Signal[float64]
	scheduleRollbackRevSig *ui.Signal[uint64]
	enabledSig             *ui.Signal[bool]
	errSig                 *ui.Signal[string]
	focusSig               *ui.Signal[string]
	startingSig            *ui.Signal[bool]
	litSig                 *ui.Signal[bool]

	nameEl     ui.Element
	promptEl   ui.Element
	hourAnchor ui.Element
	minAnchor  ui.Element

	nameFocused   bool
	promptFocused bool
	nameDirty     bool
	promptDirty   bool
	saveInFlight  bool
	pendingEdits  []queuedTaskEdit

	syncedUpdatedAt int64
	startingUntil   time.Time
	litUntil        time.Time
	cancelStart     func()
	cancelLit       func()
	scrollInto      func()
}

func (d *taskCardDraft) stopTimers() {
	if d == nil {
		return
	}
	if d.cancelLit != nil {
		d.cancelLit()
		d.cancelLit = nil
	}
	if d.cancelStart != nil {
		d.cancelStart()
		d.cancelStart = nil
	}
}

type pageState struct {
	view     pluginsurface.View
	ctx      *ui.Context
	readCopy func() pageCopy
	scroll   *ui.ScrollState

	backendLocaleSig *ui.Signal[string]
	serverNowSig     *ui.Signal[int64]
	initialLoadedSig *ui.Signal[bool]
	loadingSig       *ui.Signal[bool]
	creatingSig      *ui.Signal[bool]
	deletingSig      *ui.Signal[bool]
	errorBannerSig   *ui.Signal[string]
	busyRevSig       *ui.Signal[uint64]
	dataRevSig       *ui.Signal[uint64]
	openTimeMenuSig  *ui.Signal[*openTimeMenu]
	confirmDeleteSig *ui.Signal[*pendingDelete]

	tasks         []pluginapi.ScheduledTask
	sessionStatus map[string]sessionStatusItem
	busyTaskIDs   map[string]int
	drafts        map[string]*taskCardDraft
	focusTaskID   string
	litTaskID     string
	litUntil      time.Time
	loadGen       uint64
	snapshotSeq   uint64
	reloadQueued  bool
	pendingAutoRd bool
	disposed      bool
}

const scheduledCacheKey = "scheduled-page"

type scheduledSnapshot struct {
	loaded        bool
	locale        string
	tasks         []pluginapi.ScheduledTask
	sessionStatus map[string]sessionStatusItem
}

func newPageState(v pluginsurface.View, c *ui.Context) *pageState {
	initLocale := ""
	initLoaded := v.Call == nil
	initTasks := []pluginapi.ScheduledTask{}
	initStatus := map[string]sessionStatusItem{}
	if v.Cache != nil && v.Cache.Load != nil {
		if raw, ok := v.Cache.Load(scheduledCacheKey); ok {
			if snap, ok := raw.(scheduledSnapshot); ok && snap.loaded {
				initLoaded = true
				initLocale = snap.locale
				initTasks = slices.Clone(snap.tasks)
				if len(snap.sessionStatus) > 0 {
					initStatus = maps.Clone(snap.sessionStatus)
				}
			}
		}
	}
	backendLocale := ui.NewSignal(initLocale)
	initialFocus := parseInitialFocusTaskID(v.InitialContext)
	return &pageState{
		view:             v,
		ctx:              c,
		readCopy:         makeCopyReader(c, backendLocale),
		scroll:           ui.NewScrollState(),
		backendLocaleSig: backendLocale,
		serverNowSig:     ui.NewSignal(int64(0)),
		initialLoadedSig: ui.NewSignal(initLoaded),
		loadingSig:       ui.NewSignal(false),
		creatingSig:      ui.NewSignal(false),
		deletingSig:      ui.NewSignal(false),
		errorBannerSig:   ui.NewSignal(""),
		busyRevSig:       ui.NewSignal(uint64(0)),
		dataRevSig:       ui.NewSignal(uint64(0)),
		openTimeMenuSig:  ui.NewSignal[*openTimeMenu](nil),
		confirmDeleteSig: ui.NewSignal[*pendingDelete](nil),
		tasks:            initTasks,
		sessionStatus:    initStatus,
		busyTaskIDs:      make(map[string]int),
		drafts:           make(map[string]*taskCardDraft),
		focusTaskID:      initialFocus,
		pendingAutoRd:    v.Shown == nil || v.Shown.Peek(),
	}
}

func (st *pageState) saveCacheSnapshot() {
	if st == nil || st.view.Cache == nil || st.view.Cache.Save == nil || !st.initialLoadedSig.Peek() {
		return
	}
	st.view.Cache.Save(scheduledCacheKey, scheduledSnapshot{
		loaded:        true,
		locale:        st.backendLocaleSig.Peek(),
		tasks:         slices.Clone(st.tasks),
		sessionStatus: maps.Clone(st.sessionStatus),
	})
}

func (st *pageState) isPageShown() bool {
	return st.view.Shown == nil || st.view.Shown.Peek()
}

func parseInitialFocusTaskID(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var in struct {
		FocusTaskID string `json:"focusTaskId,omitempty"`
	}
	if err := json.Unmarshal(trimmed, &in); err != nil {
		return ""
	}
	return strings.TrimSpace(in.FocusTaskID)
}

func (st *pageState) now() time.Time {
	if ms := st.serverNowSig.Peek(); ms > 0 {
		return time.UnixMilli(ms).In(time.Local)
	}
	if st.ctx != nil {
		return st.ctx.Now()
	}
	return time.Now()
}

func (st *pageState) ctxNow() time.Time {
	if st.ctx != nil {
		return st.ctx.Now()
	}
	return time.Now()
}

func (st *pageState) currentCopy() pageCopy {
	return ui.Untrack(st.readCopy)
}

func (st *pageState) dispose() {
	st.saveCacheSnapshot()
	st.disposed = true
	for _, d := range st.drafts {
		d.stopTimers()
	}
}

func (st *pageState) isTaskBusy(taskID string) bool {
	return st.busyTaskIDs[taskID] > 0
}

func (st *pageState) beginTaskBusy(taskID string) {
	st.busyTaskIDs[taskID]++
	st.busyRevSig.Set(st.busyRevSig.Peek() + 1)
}

func (st *pageState) endTaskBusy(taskID string) {
	if st.busyTaskIDs[taskID] <= 1 {
		delete(st.busyTaskIDs, taskID)
	} else {
		st.busyTaskIDs[taskID]--
	}
	st.busyRevSig.Set(st.busyRevSig.Peek() + 1)
}

func (st *pageState) taskByID(taskID string) (pluginapi.ScheduledTask, bool) {
	for _, item := range st.tasks {
		if item.ID == taskID {
			return item, true
		}
	}
	return pluginapi.ScheduledTask{}, false
}

func scheduleKindIdx(kind string) int {
	if kind == pluginapi.ScheduledTaskKindInterval {
		return 1
	}
	return 0
}

func (st *pageState) ensureDraft(task pluginapi.ScheduledTask) *taskCardDraft {
	if d, ok := st.drafts[task.ID]; ok && d != nil {
		return d
	}
	now := st.ctxNow()
	initialLit := st.focusTaskID == task.ID || (st.litTaskID == task.ID && now.Before(st.litUntil))
	d := &taskCardDraft{
		taskID:                 task.ID,
		nameSig:                ui.NewSignal(task.Name),
		promptSig:              ui.NewSignal(task.Prompt),
		kindSig:                ui.NewSignal(scheduleKindIdx(task.Kind)),
		intervalSig:            ui.NewSignal(float64(clampIntervalMinutes(task.IntervalMinutes))),
		scheduleRollbackRevSig: ui.NewSignal(uint64(0)),
		enabledSig:             ui.NewSignal(task.Enabled),
		errSig:                 ui.NewSignal(""),
		focusSig:               ui.NewSignal(""),
		startingSig:            ui.NewSignal(false),
		litSig:                 ui.NewSignal(initialLit),
		syncedUpdatedAt:        task.UpdatedAt,
	}
	st.drafts[task.ID] = d
	return d
}

func (st *pageState) syncDraftFromTask(task pluginapi.ScheduledTask, d *taskCardDraft) {
	if d == nil {
		return
	}
	// 因为后台刷新期间用户可能正在卡片内输入或持有未提交脏草稿，所以只同步非聚焦且干净的字段。
	if !d.nameFocused && !d.nameDirty && d.nameSig.Peek() != task.Name {
		d.nameSig.Set(task.Name)
	}
	if !d.promptFocused && !d.promptDirty && d.promptSig.Peek() != task.Prompt {
		d.promptSig.Set(task.Prompt)
	}
	if !st.isTaskBusy(task.ID) {
		if k := scheduleKindIdx(task.Kind); d.kindSig.Peek() != k {
			d.kindSig.Set(k)
		}
		if mins := float64(clampIntervalMinutes(task.IntervalMinutes)); d.intervalSig.Peek() != mins {
			d.intervalSig.Set(mins)
		}
		if d.enabledSig.Peek() != task.Enabled {
			d.enabledSig.Set(task.Enabled)
		}
	}
	d.syncedUpdatedAt = task.UpdatedAt
}

func rollbackScheduleDraft(d *taskCardDraft, cur pluginapi.ScheduledTask) {
	if d == nil {
		return
	}
	if k := scheduleKindIdx(cur.Kind); d.kindSig.Peek() != k {
		d.kindSig.Set(k)
	}
	if mins := float64(clampIntervalMinutes(cur.IntervalMinutes)); d.intervalSig.Peek() != mins {
		d.intervalSig.Set(mins)
	}
	// 因为同步报错或聚焦提交时 NumberField 内部文本草稿不会随同帧往返的 intervalSig 重写，
	// 所以递增回滚版本以刷新间隔控件显示。
	if d.scheduleRollbackRevSig != nil {
		d.scheduleRollbackRevSig.Set(d.scheduleRollbackRevSig.Peek() + 1)
	}
}

func (st *pageState) applySnapshot(raw json.RawMessage, isList bool, optimisticRunSID string) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return
	}
	var snap snapshotPayload
	if err := json.Unmarshal(raw, &snap); err != nil {
		st.errorBannerSig.Set(err.Error())
		return
	}
	if loc := strings.TrimSpace(snap.Locale); loc != "" && st.backendLocaleSig.Peek() != loc {
		st.backendLocaleSig.Set(loc)
	}
	if snap.ServerNowUnixMs > 0 {
		st.serverNowSig.Set(snap.ServerNowUnixMs)
	}

	tasks := snap.Tasks
	if tasks == nil {
		tasks = st.tasks
	} else {
		tasks = append([]pluginapi.ScheduledTask(nil), tasks...)
	}

	unseen := 0
	if snap.UnseenFailureCount != nil {
		unseen = *snap.UnseenFailureCount
	} else {
		for _, item := range tasks {
			if item.UnseenFailure {
				unseen++
			}
		}
	}

	if snap.SessionStatus != nil {
		cp := make(map[string]sessionStatusItem, len(snap.SessionStatus))
		for k, v := range snap.SessionStatus {
			cp[k] = v
		}
		st.sessionStatus = cp
	} else if optimisticRunSID != "" {
		next := make(map[string]sessionStatusItem, len(st.sessionStatus)+1)
		for k, v := range st.sessionStatus {
			next[k] = v
		}
		next[optimisticRunSID] = sessionStatusItem{Exists: true, Status: pluginapi.ScheduledTaskStatusRunning}
		st.sessionStatus = next
	}

	present := make(map[string]pluginapi.ScheduledTask, len(tasks))
	for _, item := range tasks {
		present[item.ID] = item
		if d := st.drafts[item.ID]; d != nil {
			st.syncDraftFromTask(item, d)
		}
	}
	for id, d := range st.drafts {
		if _, ok := present[id]; !ok {
			d.stopTimers()
			delete(st.drafts, id)
		}
	}
	if menu := st.openTimeMenuSig.Peek(); menu != nil {
		if cur, ok := present[menu.taskID]; !ok || cur.Kind != pluginapi.ScheduledTaskKindDaily {
			st.openTimeMenuSig.Set(nil)
		}
	}

	if fid := strings.TrimSpace(snap.FocusTaskID); fid != "" {
		st.focusTaskID = fid
	}
	if st.focusTaskID != "" {
		if _, ok := present[st.focusTaskID]; !ok {
			st.focusTaskID = ""
		}
	}

	st.tasks = tasks
	st.saveCacheSnapshot()
	st.dataRevSig.Set(st.dataRevSig.Peek() + 1)

	if st.focusTaskID != "" {
		st.activateFocusHighlight(st.focusTaskID)
	}

	// 仅在页面实际可见（首次可见进入或隐藏后切回可见）时自动标记未查看失败为已查看（清活动栏角标，卡片仍保留 LastError），
	// 防止宿主以 Shown=false 预挂载时提前消费角标。
	if isList && st.pendingAutoRd && st.isPageShown() {
		st.pendingAutoRd = false
		if unseen > 0 {
			st.markAllSeen(false)
		}
	}
}

func (st *pageState) activateFocusHighlight(taskID string) {
	if taskID == "" {
		return
	}
	now := st.ctxNow()
	st.litTaskID = taskID
	st.litUntil = now.Add(focusLitDur)
	for id, d := range st.drafts {
		if id != taskID && d.litSig.Peek() {
			d.litSig.Set(false)
		}
	}
	d := st.drafts[taskID]
	if d == nil {
		// 卡片尚未挂载（如刚新建），保留 focusTaskID 交由下一帧 buildTaskCard 挂载时执行滚入与定时熄灭。
		st.focusTaskID = taskID
		return
	}
	st.focusTaskID = ""
	d.litUntil = st.litUntil
	d.litSig.Set(true)
	st.scheduleCardLitOff(d, focusLitDur)
	if d.scrollInto != nil {
		d.scrollInto()
	}
}

func (st *pageState) scheduleCardLitOff(d *taskCardDraft, rem time.Duration) {
	if d == nil {
		return
	}
	if d.cancelLit != nil {
		d.cancelLit()
		d.cancelLit = nil
	}
	if rem <= 0 {
		d.litSig.Set(false)
		if st.litTaskID == d.taskID {
			st.litTaskID = ""
			st.litUntil = time.Time{}
		}
		return
	}
	if st.ctx == nil {
		return
	}
	d.cancelLit = st.ctx.After(rem, func() {
		d.cancelLit = nil
		if st.disposed {
			return
		}
		if st.litTaskID == d.taskID && !st.ctxNow().Before(st.litUntil) {
			st.litTaskID = ""
			st.litUntil = time.Time{}
		}
		d.litSig.Set(false)
	})
}

func (st *pageState) scheduleCardStartOff(d *taskCardDraft, rem time.Duration) {
	if d == nil {
		return
	}
	if d.cancelStart != nil {
		d.cancelStart()
		d.cancelStart = nil
	}
	if rem <= 0 {
		d.startingUntil = time.Time{}
		d.startingSig.Set(false)
		return
	}
	if st.ctx == nil {
		return
	}
	d.cancelStart = st.ctx.After(rem, func() {
		d.cancelStart = nil
		if st.disposed {
			return
		}
		d.startingUntil = time.Time{}
		d.startingSig.Set(false)
	})
}
