// server.go 实现 plume.sessions 纯 v2 契约插件服务端（NewServer / ContractSpec）：
// 承载 list_sessions / read_session / send_message 工具、InterceptModelContext 静态提示词注入、
// send-message-card 实时回执刷新、open_session 会话跳转与 native_settings 统计面板发布。
package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

const settingsQueryTimeout = 5 * time.Second

type sentLetterRecord struct {
	LetterID    string
	FromSession string
	ToSession   string
	ToLabel     string
	ToName      string
	Preview     string
	Body        string
	Fate        string
	Reason      string
}

type mountedCardState struct {
	SurfaceID string
	SlotID    string
	SessionID string
	Ctx       mountCardContext
}

type sessionsService struct {
	readyOnce sync.Once
	readyCh   chan struct{}

	// 锁序约定：publishMu（串行化同表面递增加版本号与 ui.publish）-> mu（短持保护内存状态表）；
	// 所有宿主往返请求（PeerSessions / HostAction）必须在锁外执行，避免双向 RPC 死锁。
	publishMu sync.Mutex
	mu        sync.Mutex

	host           *pluginsdk.Host
	locale         string
	settingsActive bool
	sentOrder      []string
	sentCache      map[string]sentLetterRecord
	mountedCards   map[string]mountedCardState
	revs           map[string]uint64
}

// NewServer 构造发行身份参数化的 plume.sessions 纯契约插件服务端与对应 v2 清单。
func NewServer(id pluginapi.Identity) (*pluginsdk.Server, pluginapi.Manifest) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	srv := pluginsdk.New(normID)

	svc := &sessionsService{
		readyCh:      make(chan struct{}),
		locale:       srv.Locale(),
		sentCache:    make(map[string]sentLetterRecord),
		mountedCards: make(map[string]mountedCardState),
		revs:         make(map[string]uint64),
	}

	// 以下注册项均使用静态有效标识符与非空回调，在未启动的新 Server 上恒定成功。
	_ = srv.OnStarted(svc.handleStarted)
	_ = srv.Tool(ToolListSessions, listSessionsSchema, svc.handleListSessions)
	_ = srv.Tool(ToolReadSession, readSessionSchema, svc.handleReadSession)
	_ = srv.Tool(ToolSendMessage, sendMessageSchema, svc.handleSendMessage)
	_ = srv.OnIntercept(pluginapi.InterceptModelContext, pluginapi.PhaseBefore, svc.handleModelContextIntercept)
	_ = srv.OnUIMount(svc.handleUIMount)
	_ = srv.OnUIUnmount(svc.handleUIUnmount)
	_ = srv.OnUIRPC(svc.handleUIRPC)
	_ = srv.OnLocaleChanged(svc.handleLocaleChanged)
	_ = srv.OnHook(string(pluginapi.EventTurnFinished), svc.handleLifecycleHook)
	_ = srv.OnHook(string(pluginapi.EventSessionDeleted), svc.handleLifecycleHook)
	_ = srv.OnHook(string(pluginapi.EventSessionArchived), svc.handleLifecycleHook)

	return srv, manifest
}

// ContractSpec 返回便于应用壳层零 pluginsdk 导入装配的内置契约插件清单与双向流运行器。
// 每次调用运行器都会构造独立 Server 实例，确保热停用后重启用时 revision 与缓存重新收敛。
func ContractSpec(id pluginapi.Identity) (pluginapi.Manifest, func(context.Context, io.Reader, io.Writer) error) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	return manifest, func(ctx context.Context, in io.Reader, out io.Writer) error {
		srv, _ := NewServer(normID)
		return srv.RunStream(ctx, in, out)
	}
}

func (s *sessionsService) handleStarted(ctx context.Context, host *pluginsdk.Host) {
	s.readyOnce.Do(func() {
		defer close(s.readyCh)

		s.mu.Lock()
		s.host = host
		if host != nil {
			s.locale = host.Locale()
		}
		s.settingsActive = true
		s.mu.Unlock()

		// 启动初期若宿主尚未就绪或未开放回执查询，降级发布零统计设置文档，避免阻塞握手后的初始化。
		_ = s.refreshAndPublishSettings(ctx, host)
	})
}

func (s *sessionsService) waitReady(ctx context.Context) error {
	select {
	case <-s.readyCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *sessionsService) currentHost(fallback *pluginsdk.Host) *pluginsdk.Host {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fallback != nil {
		if s.host == nil {
			s.host = fallback
		}
		return fallback
	}
	return s.host
}

func (s *sessionsService) currentLocale(host *pluginsdk.Host) string {
	s.mu.Lock()
	loc := s.locale
	s.mu.Unlock()
	if loc != "" {
		return loc
	}
	if host != nil {
		return host.Locale()
	}
	return pluginapi.LocaleZhHans
}

func (s *sessionsService) recordSentLetter(rec sentLetterRecord) {
	id := strings.TrimSpace(rec.LetterID)
	if id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, exists := s.sentCache[id]; exists {
		rec.FromSession = firstNonEmpty(rec.FromSession, prev.FromSession)
		rec.ToSession = firstNonEmpty(rec.ToSession, prev.ToSession)
		rec.ToLabel = firstNonEmpty(rec.ToLabel, prev.ToLabel)
		rec.ToName = firstNonEmpty(rec.ToName, prev.ToName)
		rec.Preview = firstNonEmpty(rec.Preview, prev.Preview)
		rec.Body = firstNonEmpty(rec.Body, prev.Body)
		rec.Fate = firstNonEmpty(rec.Fate, prev.Fate)
		rec.Reason = firstNonEmpty(rec.Reason, prev.Reason)
		s.sentCache[id] = rec
		return
	}
	s.sentCache[id] = rec
	s.sentOrder = append(s.sentOrder, id)
	for len(s.sentOrder) > FatesKept {
		oldest := s.sentOrder[0]
		s.sentOrder = s.sentOrder[1:]
		delete(s.sentCache, oldest)
	}
}

func (s *sessionsService) lookupSentLetter(letterID string) (sentLetterRecord, bool) {
	id := strings.TrimSpace(letterID)
	if id == "" {
		return sentLetterRecord{}, false
	}
	s.mu.Lock()
	rec, ok := s.sentCache[id]
	s.mu.Unlock()
	return rec, ok
}

// --- 同步拦截器：InterceptModelContext ---

func (s *sessionsService) handleModelContextIntercept(
	ctx context.Context,
	req pluginapi.HookInterceptRequest,
	host *pluginsdk.Host,
) (pluginapi.HookInterceptResponse, error) {
	if host == nil || strings.TrimSpace(req.SessionID) == "" {
		return pluginapi.HookInterceptResponse{}, nil
	}

	var input struct {
		Sections []PromptSection `json:"sections"`
	}
	if raw := bytes.TrimSpace(req.Payload); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &input); err != nil {
			// 非预期载荷时按空历史段继续补丁，避免因宿主扩展字段格式差异阻断上下文注入。
			input.Sections = nil
		}
	}

	resp, err := host.PeerSessions().List(ctx, pluginapi.PeerListRequest{Linked: true})
	if err != nil {
		// 子会话或已归档会话被宿主拒绝 CapSessionPeer 时静默让渡，绝不阻断正常对话回合。
		return pluginapi.HookInterceptResponse{}, nil
	}

	patch, changed := buildModelContextPatch(resp, input.Sections)
	if !changed {
		return pluginapi.HookInterceptResponse{}, nil
	}
	rawPatch, err := json.Marshal(patch)
	if err != nil {
		return pluginapi.HookInterceptResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "marshal model.context patch failed")
	}
	return pluginapi.HookInterceptResponse{Patch: rawPatch}, nil
}

// --- UI 挂载、卸载、RPC、事件与语言切换 ---

func (s *sessionsService) handleUIMount(ctx context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	targetHost := s.currentHost(host)

	switch {
	case req.Kind == pluginapi.UISlotNativeSettings || req.SlotID == SettingsSlotID:
		s.mu.Lock()
		s.settingsActive = true
		s.mu.Unlock()
		return s.refreshAndPublishSettings(ctx, targetHost)

	case req.Kind == pluginapi.UISlotToolCard || req.SlotID == SendMessageCardSlotID:
		cardCtx := parseMountCardContext(req.Context)
		if cardCtx.FromSession == "" {
			cardCtx.FromSession = strings.TrimSpace(req.SessionID)
		}
		if cached, ok := s.lookupSentLetter(cardCtx.LetterID); ok {
			cardCtx = mergeMountWithCache(cardCtx, cached)
		}
		slotID := firstNonEmpty(req.SlotID, SendMessageCardSlotID)
		state := mountedCardState{
			SurfaceID: req.SurfaceID,
			SlotID:    slotID,
			SessionID: strings.TrimSpace(req.SessionID),
			Ctx:       cardCtx,
		}
		s.mu.Lock()
		s.mountedCards[req.SurfaceID] = state
		s.mu.Unlock()

		return s.refreshAndPublishCard(ctx, targetHost, state)

	default:
		return nil
	}
}

func (s *sessionsService) handleUIUnmount(_ context.Context, body pluginapi.UIUnmountBody, _ *pluginsdk.Host) error {
	sid := strings.TrimSpace(body.SurfaceID)
	if sid == "" {
		return nil
	}
	s.mu.Lock()
	delete(s.mountedCards, sid)
	s.mu.Unlock()
	return nil
}

func (s *sessionsService) handleUIRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	if err := s.waitReady(ctx); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}
	switch strings.TrimSpace(req.Method) {
	case rpcMethodOpenSession:
		return s.handleOpenSessionRPC(ctx, req, s.currentHost(host))
	default:
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeNotFound, fmt.Sprintf("unknown ui rpc method %q", req.Method))
	}
}

func (s *sessionsService) handleOpenSessionRPC(
	ctx context.Context,
	req pluginapi.UIRPCRequest,
	host *pluginsdk.Host,
) (pluginapi.UIRPCResponse, error) {
	var args struct {
		SessionID       string `json:"sessionId"`
		TargetSessionID string `json:"targetSessionId"`
		Target          string `json:"target"`
		GestureToken    string `json:"gestureToken"`
	}
	if raw := bytes.TrimSpace(req.Args); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		if err := json.Unmarshal(raw, &args); err != nil {
			return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid open_session args")
		}
	}

	targetID := firstNonEmpty(args.SessionID, args.TargetSessionID, args.Target)
	if targetID == "" {
		s.mu.Lock()
		if mounted, ok := s.mountedCards[req.SurfaceID]; ok {
			targetID = strings.TrimSpace(mounted.Ctx.ToSession)
		}
		s.mu.Unlock()
	}
	if targetID == "" {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "open_session requires target sessionId")
	}

	if host == nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	if err := host.HostAction(ctx, uischema.HostAction{
		Kind:         uischema.HostActionOpenSession,
		Target:       targetID,
		GestureToken: strings.TrimSpace(args.GestureToken),
	}); err != nil {
		return pluginapi.UIRPCResponse{}, err
	}

	encoded, err := json.Marshal(map[string]any{
		"ok":        true,
		"sessionId": targetID,
	})
	if err != nil {
		return pluginapi.UIRPCResponse{}, pluginapi.NewError(pluginapi.CodeHandlerError, "encode open_session response failed")
	}
	return pluginapi.UIRPCResponse{Result: encoded}, nil
}

func (s *sessionsService) handleLifecycleHook(ctx context.Context, _ pluginapi.HookEvent) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	host := s.currentHost(nil)
	if host == nil {
		return nil
	}
	s.refreshAllMountedCards(ctx, host)

	s.mu.Lock()
	active := s.settingsActive
	s.mu.Unlock()
	if active {
		// 异步生命周期钩子的统计刷新属尽力而为，失败留待下次挂载或事件触发时重试。
		_ = s.refreshAndPublishSettings(ctx, host)
	}
	return nil
}

func (s *sessionsService) handleLocaleChanged(ctx context.Context, locale string, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	targetHost := s.currentHost(host)

	s.mu.Lock()
	s.locale = pluginapi.NormalizeLocale(locale)
	active := s.settingsActive
	s.mu.Unlock()

	if active {
		if err := s.refreshAndPublishSettings(ctx, targetHost); err != nil {
			return err
		}
	}
	s.refreshAllMountedCards(ctx, targetHost)
	return nil
}

func (s *sessionsService) refreshAllMountedCards(ctx context.Context, host *pluginsdk.Host) {
	if host == nil {
		return
	}
	s.mu.Lock()
	if len(s.mountedCards) == 0 {
		s.mu.Unlock()
		return
	}
	keys := make([]string, 0, len(s.mountedCards))
	for k := range s.mountedCards {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	cards := make([]mountedCardState, 0, len(keys))
	for _, k := range keys {
		cards = append(cards, s.mountedCards[k])
	}
	s.mu.Unlock()

	for _, card := range cards {
		// 单张卡片刷新失败不阻断其余已挂载发信回执卡片的更新。
		_ = s.refreshAndPublishCard(ctx, host, card)
	}
}

func (s *sessionsService) refreshAndPublishCard(ctx context.Context, host *pluginsdk.Host, state mountedCardState) error {
	if host == nil {
		return nil
	}
	cardCtx := state.Ctx
	if cardCtx.LetterID != "" {
		res, err := host.PeerSessions().Receipts(ctx, pluginapi.PeerReceiptsRequest{
			SessionID: state.SessionID,
			LetterIDs: []string{cardCtx.LetterID},
		})
		if err == nil {
			for _, rec := range res.Receipts {
				if strings.TrimSpace(rec.LetterID) == cardCtx.LetterID {
					cardCtx.FromSession = firstNonEmpty(rec.FromSession, cardCtx.FromSession)
					cardCtx.ToSession = firstNonEmpty(rec.ToSession, cardCtx.ToSession)
					cardCtx.ToLabel = firstNonEmpty(rec.ToLabel, cardCtx.ToLabel)
					cardCtx.ToName = firstNonEmpty(rec.ToName, cardCtx.ToName)
					cardCtx.Preview = firstNonEmpty(rec.Preview, cardCtx.Preview)
					if f := strings.TrimSpace(rec.Fate); f != "" {
						cardCtx.Fate = f
					}
					cardCtx.Reason = strings.TrimSpace(rec.Reason)
					s.recordSentLetter(sentLetterRecord{
						LetterID:    cardCtx.LetterID,
						FromSession: cardCtx.FromSession,
						ToSession:   cardCtx.ToSession,
						ToLabel:     cardCtx.ToLabel,
						ToName:      cardCtx.ToName,
						Preview:     cardCtx.Preview,
						Body:        cardCtx.Body,
						Fate:        cardCtx.Fate,
						Reason:      cardCtx.Reason,
					})
					break
				}
			}
		}
	}

	s.mu.Lock()
	if _, stillMounted := s.mountedCards[state.SurfaceID]; stillMounted {
		state.Ctx = cardCtx
		s.mountedCards[state.SurfaceID] = state
	}
	locale := s.locale
	s.mu.Unlock()

	if locale == "" {
		locale = host.Locale()
	}

	det := buildSendDetailsAndCard(locale, sendCardInput{
		LetterID:    cardCtx.LetterID,
		FromSession: cardCtx.FromSession,
		ToSession:   cardCtx.ToSession,
		ToLabel:     cardCtx.ToLabel,
		ToName:      cardCtx.ToName,
		InputTo:     cardCtx.InputTo,
		Preview:     cardCtx.Preview,
		Body:        cardCtx.Body,
		Fate:        cardCtx.Fate,
		Reason:      cardCtx.Reason,
		IsError:     cardCtx.IsError,
		ErrorText:   firstNonEmpty(cardCtx.Result, cardCtx.Summary),
	})
	rawPayload, err := json.Marshal(det)
	if err != nil {
		return err
	}

	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	s.mu.Lock()
	s.revs[state.SurfaceID]++
	rev := s.revs[state.SurfaceID]
	s.mu.Unlock()

	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: state.SurfaceID,
		SlotID:    state.SlotID,
		Revision:  rev,
		Event:     summaryCardUpdateEvt,
		Payload:   rawPayload,
	})
}

func (s *sessionsService) refreshAndPublishSettings(ctx context.Context, host *pluginsdk.Host) error {
	if host == nil {
		return nil
	}
	// 因为 pluginsdk 会从 ctx 的 callScope 自动回填单会话 SessionID/CallID，
	// 所以设置页全局活跃回执汇总必须脱离父 ctx 的 callScope（同时保留取消传播与超时上限），
	// 确保发出 req.SessionID=="" && req.CallID=="" 的插件级全局查询。
	qCtx, cancelQuery := detachedGlobalQueryContext(ctx, settingsQueryTimeout)
	defer cancelQuery()

	var stats ReceiptStats
	if res, err := host.PeerSessions().Receipts(qCtx, pluginapi.PeerReceiptsRequest{Limit: FatesKept}); err == nil {
		stats = computeReceiptStats(res.Receipts)
	}

	locale := s.currentLocale(host)
	doc := buildSettingsDocument(locale, stats)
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

	s.publishMu.Lock()
	defer s.publishMu.Unlock()

	s.mu.Lock()
	s.revs[SettingsSlotID]++
	rev := s.revs[SettingsSlotID]
	s.mu.Unlock()

	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: SettingsSlotID,
		SlotID:    SettingsSlotID,
		Revision:  rev,
		Document:  rawDoc,
	})
}

func detachedGlobalQueryContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	qCtx, cancel := context.WithTimeout(context.Background(), timeout)
	if parent == nil {
		return qCtx, cancel
	}
	if parent.Err() != nil {
		cancel()
		return qCtx, cancel
	}
	stop := context.AfterFunc(parent, cancel)
	return qCtx, func() {
		stop()
		cancel()
	}
}

func mergeMountWithCache(cur mountCardContext, cached sentLetterRecord) mountCardContext {
	cur.FromSession = firstNonEmpty(cur.FromSession, cached.FromSession)
	cur.ToSession = firstNonEmpty(cur.ToSession, cached.ToSession)
	cur.ToLabel = firstNonEmpty(cur.ToLabel, cached.ToLabel)
	cur.ToName = firstNonEmpty(cur.ToName, cached.ToName)
	cur.Preview = firstNonEmpty(cur.Preview, cached.Preview)
	cur.Body = firstNonEmpty(cur.Body, cached.Body)
	cur.Fate = firstNonEmpty(cur.Fate, cached.Fate)
	cur.Reason = firstNonEmpty(cur.Reason, cached.Reason)
	return cur
}
