// server.go 实现 plume.scheduled 纯契约插件的 v2 服务端装配（NewServer / ContractSpec）、
// 启动与事件驱动状态同步、Cmd+K 命令执行、原生轻槽位交互与页面未读失败角标同步。
package scheduled

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type scheduledService struct {
	clock func() time.Time
	loc   *time.Location

	readyOnce sync.Once
	readyCh   chan struct{}

	// 锁序：pubMu（串行化递增 revision 的 ui.publish 与 setBadge 同步）-> mu（保护内存快照字段）。
	// 严禁在持有 mu 或 pubMu 期间调用 host.Wakeups() / host.Sessions()。
	pubMu sync.Mutex
	mu    sync.Mutex

	host                *pluginsdk.Host
	locale              string
	tasks               []pluginapi.ScheduledTask
	hostSessionStatuses map[string]pluginapi.ScheduledTaskSessionStatus
	unseenCount         int
	serverNowMs         int64
	focusTaskID         string
	notifiedFailures    map[string]string // taskID -> 失败指纹，防止重复弹窗提醒
	revs                map[string]uint64
	mountedPages        map[string]mountedPageSurface // surfaceID -> 已挂载 UISlotPage 身份
	lastBadgeCount      int
	hasBadgeSynced      bool
}

// NewServer 构造发行身份参数化的定时任务纯契约服务端与对应 v2 清单。
// 当 id.ID 为空时默认使用 PluginID（"plume.scheduled"），非空时原样保留调用方发行身份。
func NewServer(id pluginapi.Identity) (*pluginsdk.Server, pluginapi.Manifest) {
	return newServerWithClock(id, time.Now, time.Local)
}

// ContractSpec 返回便于应用壳层零 pluginsdk 依赖注册内置契约插件的清单与流入口。
// 每次流启动构造独立 Server 实例，避免热停用重启时残留旧 revision 或缓存。
func ContractSpec(id pluginapi.Identity) (pluginapi.Manifest, func(context.Context, io.Reader, io.Writer) error) {
	norm := normalizeIdentity(id)
	manifest, err := BuildManifest(norm)
	if err != nil {
		panic("scheduled: build manifest failed: " + err.Error())
	}
	run := func(ctx context.Context, in io.Reader, out io.Writer) error {
		srv, _ := NewServer(norm)
		return srv.RunStream(ctx, in, out)
	}
	return manifest, run
}

func newServerWithClock(id pluginapi.Identity, clock func() time.Time, loc *time.Location) (*pluginsdk.Server, pluginapi.Manifest) {
	norm := normalizeIdentity(id)
	manifest, err := BuildManifest(norm)
	if err != nil {
		panic("scheduled: build manifest failed: " + err.Error())
	}
	if clock == nil {
		clock = time.Now
	}
	if loc == nil {
		loc = time.Local
	}

	srv := pluginsdk.New(norm)
	svc := &scheduledService{
		clock:            clock,
		loc:              loc,
		readyCh:          make(chan struct{}),
		locale:           srv.Locale(),
		notifiedFailures: make(map[string]string),
		revs:             make(map[string]uint64),
		mountedPages:     make(map[string]mountedPageSurface),
	}

	// 以下注册在新构造且未启动的 Server 上仅校验静态非空回调，恒定成功。
	_ = srv.OnStarted(svc.handleStarted)
	_ = srv.OnUIMount(svc.handleUIMount)
	_ = srv.OnUIUnmount(svc.handleUIUnmount)
	_ = srv.OnUIAction(svc.handleUIAction)
	_ = srv.OnUIRPC(svc.handleUIRPC)
	_ = srv.OnCommandList(svc.handleCommandList)
	_ = srv.OnCommand(cmdOpenPage, svc.handleOpenPageCommand)
	_ = srv.OnCommand(cmdCheckDue, svc.handleCheckDueCommand)
	_ = srv.OnHook(string(pluginapi.EventTurnFinished), svc.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventSessionDeleted), svc.handleHookEvent)
	_ = srv.OnHook(string(pluginapi.EventSessionOpened), svc.handleHookEvent)
	_ = srv.OnSessionEvent(svc.handleSessionEvent)
	_ = srv.OnLocaleChanged(svc.handleLocaleChanged)

	return srv, manifest
}

func (s *scheduledService) now() time.Time {
	return s.clock().In(s.loc)
}

func (s *scheduledService) waitReady(ctx context.Context) error {
	select {
	case <-s.readyCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *scheduledService) bindHost(host *pluginsdk.Host) *pluginsdk.Host {
	s.mu.Lock()
	defer s.mu.Unlock()
	if host != nil {
		s.host = host
		if loc := strings.TrimSpace(host.Locale()); loc != "" {
			s.locale = loc
		}
	}
	return s.host
}

func (s *scheduledService) currentLocale(host *pluginsdk.Host) string {
	s.mu.Lock()
	loc := s.locale
	s.mu.Unlock()
	if strings.TrimSpace(loc) != "" {
		return pluginapi.NormalizeLocale(loc)
	}
	if host != nil {
		return pluginapi.NormalizeLocale(host.Locale())
	}
	return pluginapi.LocaleZhHans
}

func (s *scheduledService) handleStarted(ctx context.Context, host *pluginsdk.Host) {
	s.readyOnce.Do(func() {
		defer close(s.readyCh)

		targetHost := s.bindHost(host)
		// 启动期拉取快照以初始化已存在失败指纹并首推轻槽位与页面角标；能力未就绪时回落空列表不阻塞启动。
		tasks, unseen, nowMs, statuses, err := s.fetchTasks(ctx, targetHost)
		if err != nil {
			tasks = nil
			unseen = 0
			nowMs = s.now().UnixMilli()
			statuses = nil
		}
		_, _ = s.replaceSnapshot(tasks, unseen, nowMs, statuses, true, true)
		_ = s.syncNativeUIAndBadge(ctx, targetHost, false)
	})
}

func (s *scheduledService) handleUIMount(ctx context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	targetHost := s.bindHost(host)
	if req.Kind == pluginapi.UISlotPage {
		s.registerMountedPage(req)
	}
	changed := false
	if tasks, unseen, nowMs, statuses, err := s.fetchTasks(ctx, targetHost); err == nil {
		_, changed = s.replaceSnapshot(tasks, unseen, nowMs, statuses, true, false)
	}
	switch req.Kind {
	case pluginapi.UISlotNativeSettings, pluginapi.UISlotComposerAbove:
		if err := s.syncNativeUIAndBadge(ctx, targetHost, false); err != nil {
			return err
		}
		if changed {
			s.notifyMountedPagesChanged(ctx, targetHost)
		}
		return nil
	case pluginapi.UISlotPage:
		return s.syncNativeUIAndBadge(ctx, targetHost, false)
	default:
		return nil
	}
}

func (s *scheduledService) handleLocaleChanged(ctx context.Context, locale string, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	targetHost := s.bindHost(host)
	s.mu.Lock()
	s.locale = pluginapi.NormalizeLocale(locale)
	s.mu.Unlock()
	return s.syncNativeUIAndBadge(ctx, targetHost, true)
}

func (s *scheduledService) handleCommandList(ctx context.Context, host *pluginsdk.Host) ([]pluginapi.CommandDecl, error) {
	if err := s.waitReady(ctx); err != nil {
		return nil, err
	}
	targetHost := s.bindHost(host)
	if tasks, unseen, nowMs, statuses, err := s.fetchTasks(ctx, targetHost); err == nil {
		_, _ = s.replaceSnapshot(tasks, unseen, nowMs, statuses, true, false)
	}
	s.mu.Lock()
	snap := append([]pluginapi.ScheduledTask(nil), s.tasks...)
	s.mu.Unlock()
	return buildCommandDecls(s.currentLocale(targetHost), snap), nil
}

func (s *scheduledService) handleOpenPageCommand(ctx context.Context, _ pluginapi.CommandExecRequest, _ *pluginsdk.Host) (pluginapi.CommandExecResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	// 因为 command.exec 线协议不携带交互手势令牌且宿主已禁止伪造固定令牌，
	// 所以直接通过 CommandExecResponse.Data 返回页面路由意图，由宿主命令入口打开定时任务独立页。
	data, err := json.Marshal(map[string]any{
		"action": actionOpenPage,
		"pageId": RailPageID,
	})
	if err != nil {
		return pluginapi.CommandExecResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "encode open page command response failed")
	}
	return pluginapi.CommandExecResponse{
		Handled: true,
		Data:    data,
	}, nil
}

func (s *scheduledService) handleCheckDueCommand(ctx context.Context, _ pluginapi.CommandExecRequest, host *pluginsdk.Host) (pluginapi.CommandExecResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	targetHost := s.bindHost(host)
	res, err := s.runCheckDue(ctx, targetHost, true)
	if err != nil {
		return pluginapi.CommandExecResponse{}, err
	}
	txt := textsForLocale(s.currentLocale(targetHost))
	msg := txt.formatCheckResult(res.Triggered)
	data, err := json.Marshal(res)
	if err != nil {
		return pluginapi.CommandExecResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "encode check due response failed")
	}
	return pluginapi.CommandExecResponse{
		Handled: true,
		Output:  msg,
		Data:    data,
	}, nil
}

func (s *scheduledService) handleUIAction(ctx context.Context, req pluginapi.UIActionRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	targetHost := s.bindHost(host)
	var (
		ev    uischema.ActionEvent
		hasEv bool
	)
	if len(bytes.TrimSpace(req.Payload)) > 0 {
		decoded, err := pluginsdk.DecodeUIActionEvent(req)
		if err == nil {
			ev = decoded
			hasEv = true
		} else if strings.TrimSpace(req.ActionID) == "" {
			return err
		}
	}

	actionID := strings.TrimSpace(req.ActionID)
	gestureToken := ""
	if hasEv {
		if id := strings.TrimSpace(ev.ActionID); id != "" {
			actionID = id
		}
		gestureToken = strings.TrimSpace(ev.GestureToken)
	}

	switch actionID {
	case actionAlertLook:
		return s.handleAlertLookAction(ctx, targetHost, gestureToken)
	case actionAlertDismiss:
		return s.handleMarkAllSeenAction(ctx, targetHost)
	case actionOpenPage:
		return s.openScheduledPage(ctx, targetHost, gestureToken, "")
	case actionCheckDue:
		_, err := s.runCheckDue(ctx, targetHost, true)
		return err
	default:
		return nil
	}
}

func (s *scheduledService) handleAlertLookAction(ctx context.Context, host *pluginsdk.Host, gestureToken string) error {
	if host == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	// 先校验手势令牌，避免无合法交互凭据时误清除未查看失败状态。
	if strings.TrimSpace(gestureToken) == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "open scheduled page requires non-empty gestureToken")
	}
	s.mu.Lock()
	unseen := sortUnseenFailures(s.tasks)
	focusID := ""
	if len(unseen) > 0 {
		focusID = unseen[0].ID
	}
	s.focusTaskID = focusID
	s.mu.Unlock()

	if err := s.markAllSeenAndSync(ctx, host, focusID != ""); err != nil {
		return err
	}
	return s.openScheduledPage(ctx, host, gestureToken, focusID)
}

func (s *scheduledService) handleMarkAllSeenAction(ctx context.Context, host *pluginsdk.Host) error {
	return s.markAllSeenAndSync(ctx, host, false)
}

func (s *scheduledService) markAllSeenAndSync(ctx context.Context, host *pluginsdk.Host, forceNotify bool) error {
	if host == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	res, err := host.Wakeups().SaveTask(ctx, pluginapi.ScheduledTaskSaveRequest{MarkAllSeen: true})
	if err != nil {
		return err
	}
	_, changed, err := s.refreshAndSync(ctx, host, false)
	if err != nil {
		return err
	}
	if forceNotify || res.MarkedCount > 0 || changed {
		s.notifyMountedPagesChanged(ctx, host)
	}
	return nil
}

func (s *scheduledService) handleHookEvent(ctx context.Context, ev pluginapi.HookEvent) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	return s.handleLifecycleEvent(ctx, string(ev.Name), ev.SessionID)
}

func (s *scheduledService) handleSessionEvent(ctx context.Context, ev pluginapi.SessionEventBody) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	switch ev.Event {
	case string(pluginapi.EventTurnFinished),
		string(pluginapi.EventSessionDeleted),
		string(pluginapi.EventSessionOpened):
		return s.handleLifecycleEvent(ctx, ev.Event, ev.SessionID)
	default:
		return nil
	}
}

func (s *scheduledService) handleLifecycleEvent(ctx context.Context, eventName, sessionID string) error {
	targetHost := s.bindHost(nil)
	if targetHost == nil {
		return nil
	}

	// 用户直接打开失败任务的关联会话时，同步将该条任务的未查看失败标为已查看。
	markedAny := false
	if eventName == string(pluginapi.EventSessionOpened) {
		if sid := strings.TrimSpace(sessionID); sid != "" {
			if tasks, _, _, _, err := s.fetchTasks(ctx, targetHost); err == nil {
				for _, item := range tasks {
					if item.UnseenFailure && strings.TrimSpace(item.LastSessionID) == sid {
						if res, err := targetHost.Wakeups().SaveTask(ctx, pluginapi.ScheduledTaskSaveRequest{
							Task:     pluginapi.ScheduledTask{ID: item.ID},
							MarkSeen: true,
						}); err == nil && res.MarkedCount > 0 {
							markedAny = true
						}
					}
				}
			}
		}
	}

	notifyNewFailures := eventName == string(pluginapi.EventTurnFinished)
	_, changed, err := s.refreshAndSync(ctx, targetHost, notifyNewFailures)
	if err != nil {
		return err
	}
	if markedAny || changed || eventName == string(pluginapi.EventSessionDeleted) {
		s.notifyMountedPagesChanged(ctx, targetHost)
	}
	return nil
}

func (s *scheduledService) runCheckDue(ctx context.Context, host *pluginsdk.Host, notify bool) (pluginapi.ScheduledTaskCheckDueResponse, error) {
	if host == nil {
		return pluginapi.ScheduledTaskCheckDueResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	res, err := host.Wakeups().CheckDue(ctx)
	if err != nil {
		return pluginapi.ScheduledTaskCheckDueResponse{}, err
	}
	now := s.now()
	enriched := enrichTasksNextRun(res.Tasks, now)
	res.Tasks = enriched
	unseen := res.UnseenFailureCount
	if unseen == 0 {
		_, _, unseen = countTaskStats(enriched)
		res.UnseenFailureCount = unseen
	}
	newFailures, changed := s.replaceSnapshot(enriched, unseen, now.UnixMilli(), nil, false, false)
	if err := s.syncNativeUIAndBadge(ctx, host, false); err != nil {
		return pluginapi.ScheduledTaskCheckDueResponse{}, err
	}
	if res.Triggered > 0 || changed {
		s.notifyMountedPagesChanged(ctx, host)
	}
	if notify {
		txt := textsForLocale(s.currentLocale(host))
		kind := "info"
		if res.Triggered > 0 {
			kind = "success"
		}
		_ = host.HostAction(ctx, uischema.HostAction{
			Kind: uischema.HostActionNotify,
			Payload: map[string]any{
				"type":  kind,
				"title": txt.formatCheckResult(res.Triggered),
			},
		})
	}
	s.notifyFailureTasks(ctx, host, newFailures)
	return res, nil
}

func (s *scheduledService) fetchTasks(
	ctx context.Context,
	host *pluginsdk.Host,
) ([]pluginapi.ScheduledTask, int, int64, map[string]pluginapi.ScheduledTaskSessionStatus, error) {
	if host == nil {
		return nil, 0, s.now().UnixMilli(), nil, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	resp, err := host.Wakeups().ListTasks(ctx)
	if err != nil {
		return nil, 0, s.now().UnixMilli(), nil, err
	}
	now := s.now()
	nowMs := resp.ServerNowUnixMs
	if nowMs > 0 {
		now = time.UnixMilli(nowMs).In(s.loc)
	} else {
		nowMs = now.UnixMilli()
	}
	tasks := enrichTasksNextRun(resp.Tasks, now)
	unseen := resp.UnseenFailureCount
	if _, _, computed := countTaskStats(tasks); computed != unseen {
		unseen = computed
	}
	return tasks, unseen, nowMs, resp.SessionStatuses, nil
}

func (s *scheduledService) refreshAndSync(ctx context.Context, host *pluginsdk.Host, notifyNewFailures bool) ([]pluginapi.ScheduledTask, bool, error) {
	tasks, unseen, nowMs, statuses, err := s.fetchTasks(ctx, host)
	if err != nil {
		return nil, false, err
	}
	newFailures, changed := s.replaceSnapshot(tasks, unseen, nowMs, statuses, true, !notifyNewFailures)
	if err := s.syncNativeUIAndBadge(ctx, host, false); err != nil {
		return tasks, changed, err
	}
	if notifyNewFailures {
		s.notifyFailureTasks(ctx, host, newFailures)
	}
	return tasks, changed, nil
}

func (s *scheduledService) replaceSnapshot(
	tasks []pluginapi.ScheduledTask,
	unseen int,
	nowMs int64,
	hostStatuses map[string]pluginapi.ScheduledTaskSessionStatus,
	updateHostStatuses bool,
	suppressNotify bool,
) ([]pluginapi.ScheduledTask, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	changed := s.unseenCount != unseen || !scheduledTasksBizEqual(s.tasks, tasks)

	cp := make([]pluginapi.ScheduledTask, len(tasks))
	copy(cp, tasks)
	s.tasks = cp
	s.unseenCount = unseen
	s.serverNowMs = nowMs
	if updateHostStatuses {
		if hostStatuses == nil {
			s.hostSessionStatuses = nil
		} else {
			cloned := make(map[string]pluginapi.ScheduledTaskSessionStatus, len(hostStatuses))
			for k, v := range hostStatuses {
				cloned[k] = v
			}
			s.hostSessionStatuses = cloned
		}
	}

	activeUnseen := make(map[string]string)
	var newlyFailed []pluginapi.ScheduledTask
	for _, item := range cp {
		if !item.UnseenFailure {
			continue
		}
		fp := fmt.Sprintf("%d|%s|%s", item.LastRunAt, item.LastSessionID, item.LastError)
		activeUnseen[item.ID] = fp
		if prev, seen := s.notifiedFailures[item.ID]; !seen || prev != fp {
			if !suppressNotify {
				newlyFailed = append(newlyFailed, item)
			}
		}
	}
	s.notifiedFailures = activeUnseen
	return newlyFailed, changed
}

func (s *scheduledService) notifyFailureTasks(ctx context.Context, host *pluginsdk.Host, failed []pluginapi.ScheduledTask) {
	if host == nil || len(failed) == 0 {
		return
	}
	txt := textsForLocale(s.currentLocale(host))
	for _, item := range failed {
		// 通知为非致命提醒，单条投递失败不中断后续状态同步。
		_ = host.HostAction(ctx, uischema.HostAction{
			Kind: uischema.HostActionNotify,
			Payload: map[string]any{
				"type":  "error",
				"title": txt.notifyFailedTitle,
				"body":  txt.formatFailureLine(item),
			},
		})
	}
}

func (s *scheduledService) syncNativeUIAndBadge(ctx context.Context, host *pluginsdk.Host, forceBadge bool) error {
	if host == nil {
		return nil
	}
	s.pubMu.Lock()
	defer s.pubMu.Unlock()

	s.mu.Lock()
	locale := s.locale
	tasks := append([]pluginapi.ScheduledTask(nil), s.tasks...)
	unseen := s.unseenCount
	needBadge := forceBadge || !s.hasBadgeSynced || s.lastBadgeCount != unseen
	s.mu.Unlock()

	if locale == "" {
		locale = host.Locale()
	}

	alertDoc := buildAlertDocument(locale, tasks)
	if err := s.publishDocLocked(ctx, host, alertDoc); err != nil {
		return err
	}
	settingsDoc := buildSettingsDocument(locale, tasks)
	if err := s.publishDocLocked(ctx, host, settingsDoc); err != nil {
		return err
	}
	if needBadge {
		if err := host.HostAction(ctx, uischema.HostAction{
			Kind:   uischema.HostActionSetBadge,
			Target: RailPageID,
			Payload: map[string]any{
				"count": unseen,
			},
		}); err != nil {
			return err
		}
		s.mu.Lock()
		s.lastBadgeCount = unseen
		s.hasBadgeSynced = true
		s.mu.Unlock()
	}
	return nil
}

func (s *scheduledService) publishDocLocked(ctx context.Context, host *pluginsdk.Host, doc uischema.Document) error {
	if host == nil {
		return nil
	}
	if err := doc.Validate(); err != nil {
		return err
	}
	rawDoc, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if len(rawDoc) > uischema.MaxDocumentBytes {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "ui document exceeds 64 KiB limit")
	}
	s.mu.Lock()
	s.revs[doc.ID]++
	rev := s.revs[doc.ID]
	s.mu.Unlock()

	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: doc.ID,
		SlotID:    string(doc.Slot),
		Revision:  rev,
		Document:  rawDoc,
	})
}

func (s *scheduledService) openScheduledPage(ctx context.Context, host *pluginsdk.Host, gestureToken, focusTaskID string) error {
	if host == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	token := strings.TrimSpace(gestureToken)
	if token == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "open scheduled page requires non-empty gestureToken")
	}
	payload := map[string]any{
		"pageId":   RailPageID,
		"slotKind": string(pluginapi.UISlotPage),
	}
	if fid := strings.TrimSpace(focusTaskID); fid != "" {
		payload["focusTaskId"] = fid
	}
	return host.HostAction(ctx, uischema.HostAction{
		Kind:         uischema.HostActionOpenPanel,
		Target:       RailPageID,
		Payload:      payload,
		GestureToken: token,
	})
}
