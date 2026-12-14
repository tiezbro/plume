// server.go 实现 plume.pull-requests 纯 v2 契约插件服务端装配（NewServer / ContractSpec）、设置交互与多槽位发布。
package pullrequests

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

type pluginServer struct {
	service *Service

	readyOnce sync.Once
	readyCh   chan struct{}

	// 锁序：actionMu（串行化设置页表单变更）-> opMu（保护 locale/formState/revs 与递增 ui.publish）。
	// 严禁在持有 opMu 期间调用远程网络请求（Verify / RefreshAll）。
	actionMu sync.Mutex
	opMu     sync.Mutex

	host               *pluginsdk.Host
	locale             string
	lastCWD            string
	form               settingsFormState
	envMounted         bool
	startPanePublished bool
	revs               map[string]uint64
}

// NewServer 构造发行身份参数化的多平台拉取请求纯契约插件服务端与对应 v2 清单。
func NewServer(id pluginapi.Identity) (*pluginsdk.Server, pluginapi.Manifest) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	srv := pluginsdk.New(normID)

	ps := &pluginServer{
		service: NewService(time.Now),
		readyCh: make(chan struct{}),
		locale:  srv.Locale(),
		form:    settingsFormState{Platform: PlatformGitHub},
		revs:    make(map[string]uint64),
	}

	// 以下注册在未启动的新 Server 上仅校验静态非空回调与预校验 Schema，恒定成功。
	_ = srv.OnStarted(ps.handleStarted)
	_ = srv.Tool(ToolReadPullRequest, readPRInputSchema, ps.handleReadPRTool)
	_ = srv.OnUIMount(ps.handleUIMount)
	_ = srv.OnUIAction(ps.handleUIAction)
	_ = srv.OnUIRPC(ps.handleUIRPC)
	_ = srv.OnLocaleChanged(ps.handleLocaleChanged)

	return srv, manifest
}

// ContractSpec 返回供应用壳层零 pluginsdk 导入装配的内置契约插件清单与双向流运行器。
// 每次调用 RunStream 均构造独立 Server 实例，确保热停用后重启用时状态与 revision 重新收敛。
func ContractSpec(id pluginapi.Identity) (pluginapi.Manifest, func(context.Context, io.Reader, io.Writer) error) {
	normID := normalizeIdentity(id)
	manifest := buildManifest(normID)
	return manifest, func(ctx context.Context, in io.Reader, out io.Writer) error {
		srv, _ := NewServer(normID)
		return srv.RunStream(ctx, in, out)
	}
}

func (s *pluginServer) handleStarted(ctx context.Context, host *pluginsdk.Host) {
	s.readyOnce.Do(func() {
		defer close(s.readyCh)

		// 启动阶段仅从插件 KV 恢复账号元数据与已读签名，不主动解密令牌或阻塞等待外网请求。
		_ = s.service.Load(ctx, host)

		s.opMu.Lock()
		s.host = host
		if host != nil {
			s.locale = host.Locale()
		}
		// 初始设置文档若遇连接关闭或尚未挂载，会在后续 ui.mount / ui.action 中重新发布。
		_ = s.publishSettingsLocked(ctx, host)
		s.opMu.Unlock()
	})
}

func (s *pluginServer) waitReady(ctx context.Context) error {
	select {
	case <-s.readyCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *pluginServer) effectiveHost(host *pluginsdk.Host) *pluginsdk.Host {
	if host != nil {
		return host
	}
	s.opMu.Lock()
	h := s.host
	s.opMu.Unlock()
	return h
}

func (s *pluginServer) currentLocale(host *pluginsdk.Host) string {
	s.opMu.Lock()
	loc := s.locale
	s.opMu.Unlock()
	if loc == "" && host != nil {
		loc = host.Locale()
	}
	return loc
}

func (s *pluginServer) handleUIMount(ctx context.Context, req pluginapi.UIMountRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	targetHost := s.effectiveHost(host)
	cwd := extractCWDFromContext(req.Context)
	if cwd != "" {
		s.opMu.Lock()
		s.lastCWD = cwd
		s.opMu.Unlock()
	}

	switch req.Kind {
	case pluginapi.UISlotNativeSettings:
		s.opMu.Lock()
		defer s.opMu.Unlock()
		if s.host == nil && targetHost != nil {
			s.host = targetHost
		}
		return s.publishSettingsLocked(ctx, targetHost)

	case pluginapi.UISlotEnvironmentSection:
		s.service.QueryRepoHead(ctx, targetHost, cwd)
		s.opMu.Lock()
		defer s.opMu.Unlock()
		if s.host == nil && targetHost != nil {
			s.host = targetHost
		}
		s.envMounted = true
		return s.publishEnvSectionLocked(ctx, targetHost)

	case pluginapi.UISlotStartPaneItem:
		if cwd != "" {
			s.service.QueryRepoHead(ctx, targetHost, cwd)
		}
		s.opMu.Lock()
		defer s.opMu.Unlock()
		if s.host == nil && targetHost != nil {
			s.host = targetHost
		}
		return s.publishStartPaneLocked(ctx, targetHost)

	case pluginapi.UISlotPage:
		if cwd != "" {
			s.service.QueryRepoHead(ctx, targetHost, cwd)
		}
		return nil
	default:
		return nil
	}
}

func (s *pluginServer) handleLocaleChanged(ctx context.Context, locale string, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	targetHost := s.effectiveHost(host)
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.host == nil && targetHost != nil {
		s.host = targetHost
	}
	s.locale = locale
	if err := s.publishSettingsLocked(ctx, targetHost); err != nil {
		return err
	}
	if s.envMounted {
		_ = s.publishEnvSectionLocked(ctx, targetHost)
	}
	if s.startPanePublished {
		_ = s.publishStartPaneLocked(ctx, targetHost)
	}
	return nil
}

func (s *pluginServer) handleUIAction(ctx context.Context, req pluginapi.UIActionRequest, host *pluginsdk.Host) error {
	if err := s.waitReady(ctx); err != nil {
		return err
	}
	targetHost := s.effectiveHost(host)

	var (
		ev    uischema.ActionEvent
		hasEv bool
	)
	if len(bytes.TrimSpace(req.Payload)) > 0 {
		decoded, err := pluginsdk.DecodeUIActionEvent(req)
		if err != nil {
			if req.ActionID != actionOpenPRPage && req.ActionID != actionOpenEnvPR {
				return err
			}
		} else {
			ev = decoded
			hasEv = true
		}
	}

	if hasEv && ev.Slot == uischema.SlotNativeSettings && ev.DocumentID == settingsSlotID {
		return s.handleSettingsUIAction(ctx, ev, targetHost)
	}

	actionID := strings.TrimSpace(req.ActionID)
	if hasEv && strings.TrimSpace(ev.ActionID) != "" {
		actionID = strings.TrimSpace(ev.ActionID)
	}
	if actionID == actionOpenPRPage || actionID == actionOpenEnvPR ||
		(hasEv && (ev.Slot == uischema.SlotEnvSection || ev.Slot == uischema.SlotStartPaneItem)) {
		gesture := ""
		if hasEv {
			gesture = strings.TrimSpace(ev.GestureToken)
		} else if len(bytes.TrimSpace(req.Payload)) > 0 {
			var direct struct {
				GestureToken string `json:"gestureToken,omitempty"`
			}
			if json.Unmarshal(req.Payload, &direct) == nil {
				gesture = strings.TrimSpace(direct.GestureToken)
			}
		}
		return s.openPullRequestsPage(ctx, targetHost, gesture)
	}
	return nil
}

func (s *pluginServer) handleSettingsUIAction(ctx context.Context, ev uischema.ActionEvent, host *pluginsdk.Host) error {
	s.actionMu.Lock()
	defer s.actionMu.Unlock()

	loc := s.currentLocale(host)
	txt := textsForLocale(loc)
	actID := strings.TrimSpace(ev.ActionID)

	switch {
	case actID == ctrlFormPlatform:
		platRaw, _ := readStringVal(ev.Values, ctrlFormPlatform)
		plat := Platform(strings.TrimSpace(platRaw))
		if !ValidPlatform(plat) {
			plat = PlatformGitHub
		}
		s.opMu.Lock()
		s.form.Platform = plat
		if s.form.EditingID == "" {
			s.form.BaseURL = MetaFor(plat).DefaultBaseURL
		}
		s.form.StatusMsg = ""
		err := s.publishSettingsLocked(ctx, host)
		s.opMu.Unlock()
		return err

	case actID == actionCancelEdit:
		s.opMu.Lock()
		s.form = settingsFormState{Platform: PlatformGitHub}
		err := s.publishSettingsLocked(ctx, host)
		s.opMu.Unlock()
		return err

	case actID == actionSaveAcct:
		return s.handleSaveAccountAction(ctx, ev.Values, host, txt)

	case actID == actionRefreshPRs:
		s.service.RefreshAll(ctx, host)
		s.opMu.Lock()
		s.form.StatusMsg = txt.refreshedNotice
		s.form.StatusTone = uischema.ToneSuccess
		err := s.publishAllSurfacesLocked(ctx, host)
		s.opMu.Unlock()
		return err

	case strings.HasPrefix(actID, prefixToggleAcct):
		suffix := strings.TrimPrefix(actID, prefixToggleAcct)
		acct, ok := s.findAccountByControlSuffix(suffix)
		if !ok {
			return pluginapi.NewError(pluginapi.CodeNotFound, "account not found")
		}
		nextEnabled, hasBool := readBoolVal(ev.Values, actID)
		if !hasBool {
			nextEnabled = !acct.Enabled
		}
		if _, err := s.service.Store().SetEnabled(ctx, host, acct.ID, nextEnabled); err != nil {
			return s.publishSettingsError(ctx, host, err.Error())
		}
		if !nextEnabled {
			s.service.InvalidateAccountCache(acct.ID)
		}
		s.opMu.Lock()
		s.form.StatusMsg = ""
		err := s.publishAllSurfacesLocked(ctx, host)
		s.opMu.Unlock()
		return err

	case strings.HasPrefix(actID, prefixEditAcct):
		suffix := strings.TrimPrefix(actID, prefixEditAcct)
		acct, ok := s.findAccountByControlSuffix(suffix)
		if !ok {
			return pluginapi.NewError(pluginapi.CodeNotFound, "account not found")
		}
		s.opMu.Lock()
		// 编辑态仅填充非敏感元数据，绝不填充或读取明文令牌。
		s.form = settingsFormState{
			EditingID: acct.ID,
			Platform:  acct.Platform,
			BaseURL:   acct.BaseURL,
			Label:     acct.Label,
		}
		err := s.publishSettingsLocked(ctx, host)
		s.opMu.Unlock()
		return err

	case strings.HasPrefix(actID, prefixDeleteAcct):
		suffix := strings.TrimPrefix(actID, prefixDeleteAcct)
		acct, ok := s.findAccountByControlSuffix(suffix)
		if !ok {
			return pluginapi.NewError(pluginapi.CodeNotFound, "account not found")
		}
		if err := s.service.Store().Delete(ctx, host, acct.ID); err != nil {
			return s.publishSettingsError(ctx, host, err.Error())
		}
		s.service.InvalidateAccountCache(acct.ID)
		s.opMu.Lock()
		if s.form.EditingID == acct.ID {
			s.form = settingsFormState{Platform: PlatformGitHub}
		}
		s.form.StatusMsg = txt.deletedNotice
		s.form.StatusTone = uischema.ToneSuccess
		err := s.publishAllSurfacesLocked(ctx, host)
		s.opMu.Unlock()
		return err
	}
	return nil
}

func (s *pluginServer) handleSaveAccountAction(
	ctx context.Context,
	values map[string]json.RawMessage,
	host *pluginsdk.Host,
	txt prTexts,
) error {
	s.opMu.Lock()
	editingID := s.form.EditingID
	curPlat := s.form.Platform
	s.opMu.Unlock()

	platStr, _ := readStringVal(values, ctrlFormPlatform)
	plat := Platform(strings.TrimSpace(platStr))
	if !ValidPlatform(plat) {
		plat = curPlat
	}
	if !ValidPlatform(plat) {
		plat = PlatformGitHub
	}
	baseURL, _ := readStringVal(values, ctrlFormBaseURL)
	label, _ := readStringVal(values, ctrlFormLabel)
	token, _ := readStringVal(values, ctrlFormToken)

	enabled := true
	if editingID != "" {
		if existing, ok := s.service.Store().Get(editingID); ok {
			enabled = existing.Enabled
		}
	}

	draft := AccountDraft{
		ID:       editingID,
		Platform: plat,
		BaseURL:  strings.TrimSpace(baseURL),
		Token:    strings.TrimSpace(token),
		Label:    strings.TrimSpace(label),
		Enabled:  enabled,
	}

	// VerifyAndSaveAccount 在锁外发起网络 Verify 验真，失败时仅展示脱敏提示并保留非敏感表单值。
	if _, err := s.service.VerifyAndSaveAccount(ctx, host, draft); err != nil {
		s.opMu.Lock()
		s.form = settingsFormState{
			EditingID:  editingID,
			Platform:   plat,
			BaseURL:    draft.BaseURL,
			Label:      draft.Label,
			StatusMsg:  RedactText(err.Error(), draft.Token),
			StatusTone: uischema.ToneDanger,
		}
		pubErr := s.publishSettingsLocked(ctx, host)
		s.opMu.Unlock()
		return pubErr
	}

	s.opMu.Lock()
	s.form = settingsFormState{
		Platform:   PlatformGitHub,
		StatusMsg:  txt.savedNotice,
		StatusTone: uischema.ToneSuccess,
	}
	err := s.publishAllSurfacesLocked(ctx, host)
	s.opMu.Unlock()
	return err
}

func (s *pluginServer) publishSettingsError(ctx context.Context, host *pluginsdk.Host, msg string) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.form.StatusMsg = RedactText(msg)
	s.form.StatusTone = uischema.ToneDanger
	return s.publishSettingsLocked(ctx, host)
}

func (s *pluginServer) findAccountByControlSuffix(suffix string) (AccountView, bool) {
	for _, acct := range s.service.Store().List() {
		if accountControlSuffix(acct.ID) == suffix || acct.ID == suffix {
			return acct, true
		}
	}
	return AccountView{}, false
}

func (s *pluginServer) openPullRequestsPage(ctx context.Context, host *pluginsdk.Host, gestureToken string) error {
	token := strings.TrimSpace(gestureToken)
	if token == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "open pull requests page requires non-empty gestureToken")
	}
	if host == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host transport is not initialized")
	}
	return host.HostAction(ctx, uischema.HostAction{
		Kind:         uischema.HostActionOpenPanel,
		Target:       RailPageID,
		GestureToken: token,
	})
}

func (s *pluginServer) publishAllSurfacesLocked(ctx context.Context, host *pluginsdk.Host) error {
	if err := s.publishSettingsLocked(ctx, host); err != nil {
		return err
	}
	if s.envMounted {
		_ = s.publishEnvSectionLocked(ctx, host)
	}
	_ = s.publishStartPaneLocked(ctx, host)
	return nil
}

func (s *pluginServer) publishSettingsLocked(ctx context.Context, host *pluginsdk.Host) error {
	if host == nil {
		return nil
	}
	doc := buildSettingsDocument(s.locale, s.service.Store().List(), s.form)
	return s.publishDocLocked(ctx, host, settingsSlotID, settingsSlotID, doc)
}

func (s *pluginServer) publishEnvSectionLocked(ctx context.Context, host *pluginsdk.Host) error {
	if host == nil {
		return nil
	}
	snap := s.service.Snapshot()
	repoHead := s.service.LastRepoHead()

	var matched *PRSummary
	repoCount := 0
	if repoHead.OriginURL != "" {
		if pr, ok := MatchAuthoredPRForRepo(snap.Items, repoHead.OriginURL, repoHead.Branch); ok {
			cp := pr
			matched = &cp
		}
		for i := range snap.Items {
			pr := snap.Items[i]
			if MatchRemoteToPR(repoHead.OriginURL, pr.BaseURL, pr.RepoFullName) {
				repoCount++
				if matched == nil {
					cp := pr
					matched = &cp
				}
			}
		}
	}
	doc := buildEnvSectionDocument(s.locale, matched, repoCount)
	return s.publishDocLocked(ctx, host, envSlotID, envSlotID, doc)
}

func (s *pluginServer) publishStartPaneLocked(ctx context.Context, host *pluginsdk.Host) error {
	if host == nil {
		return nil
	}
	snap := s.service.Snapshot()
	unread := 0
	for _, it := range snap.Items {
		if s.service.Store().IsUnread(it) {
			unread++
		}
	}
	item, ok := buildStartPaneItem(s.locale, snap.Items, unread, s.service.LastRepoHead())
	if !ok {
		if !s.startPanePublished {
			return nil
		}
		s.startPanePublished = false
		return s.clearStartPaneLocked(ctx, host)
	}
	s.revs[startPaneSlotID]++
	if err := host.PublishStartPaneItem(ctx, s.revs[startPaneSlotID], item); err != nil {
		return err
	}
	s.startPanePublished = true
	return nil
}

func (s *pluginServer) clearStartPaneLocked(ctx context.Context, host *pluginsdk.Host) error {
	txt := textsForLocale(s.locale)
	doc := uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotStartPaneItem,
		ID:            startPaneSlotID,
		Disabled:      true,
		StartPaneItem: &uischema.StartPaneItem{
			ID:           startPaneSlotID,
			Kind:         startPaneKindPR,
			Title:        txt.startPaneTitle,
			TargetSlotID: RailPageID,
		},
	}
	return s.publishDocLocked(ctx, host, startPaneSlotID, string(uischema.SlotStartPaneItem), doc)
}

func (s *pluginServer) publishDocLocked(
	ctx context.Context,
	host *pluginsdk.Host,
	surfaceID, slotID string,
	doc uischema.Document,
) error {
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
	s.revs[doc.ID]++
	return host.PublishUI(ctx, pluginapi.UIPublishBody{
		SurfaceID: surfaceID,
		SlotID:    slotID,
		Revision:  s.revs[doc.ID],
		Document:  rawDoc,
	})
}

func extractCWDFromContext(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ""
	}
	var obj struct {
		CWD string `json:"cwd,omitempty"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return ""
	}
	return strings.TrimSpace(obj.CWD)
}
