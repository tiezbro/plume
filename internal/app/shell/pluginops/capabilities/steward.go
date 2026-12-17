// steward.go 实现 Steward 独占代管运行时认领/停止绑定（Claim/Stop）、capext.StewardOps 受控写操作
// 以及隔离 HTML/原生视图的人工审批、问答与计划决议（严格守卫 must_ask_human、提权与数据目录红线）。
package capabilities

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	statewf "plume/internal/app/state/workflow"
	"plume/internal/core/agent"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext"
)

// StewardDeps 汇集构造 Steward 宿主所需的桌面状态、审批结算与工作区范围窄回调。
type StewardDeps struct {
	App                          *state.App
	TurnHost                     *turnhost.Host
	DataDir                      string
	StopSession                  func(sessionID string)
	DeliverBackgroundBatchToView func(view *state.SessionView, text string, meta *session.RecordDeliveryMeta) bool
	ResolveApproval              func(approvalID string, decision agent.ApprovalDecision)
	ScopeForSession              func(sessionID string) workspace.Scope
}

// Steward 统一管理插件独占代管运行时绑定（替代原 shell 根包函数字段 claimStewardFn/stopStewardFn）、
// capext.StewardOps 写操作与隔离视图人工请求决议。
// 内部仅通过 atomic.Pointer 维护当前绑定的 *pluginruntime.Runtime，零互斥锁。
type Steward struct {
	app      *state.App
	turnHost *turnhost.Host
	dataDir  string
	deps     StewardDeps
	pluginRT atomic.Pointer[pluginruntime.Runtime]
}

var _ capext.StewardOps = (*Steward)(nil)

var stewardApprovalDecisions = map[string]agent.ApprovalDecision{
	"once":       agent.DecisionAllowOnce,
	"allow_once": agent.DecisionAllowOnce,
	"reject":     agent.DecisionDeny,
	"deny":       agent.DecisionDeny,
}

// NewSteward 构造 Steward 代管宿主实例；可在插件运行时创建前构造，供组合根绑定稳定的 Claim/Stop 方法值。
func NewSteward(deps StewardDeps) *Steward {
	dataDir := strings.TrimSpace(deps.DataDir)
	if dataDir == "" && deps.App != nil {
		dataDir = ResolveAppDataDir(deps.App)
	}
	return &Steward{
		app:      deps.App,
		turnHost: deps.TurnHost,
		dataDir:  dataDir,
		deps:     deps,
	}
}

// AttachRuntime 将当前活跃的 *pluginruntime.Runtime 绑定至 Steward，接入横幅摘要回调与实时活动态查询，
// 并返回幂等的解绑函数（解绑时仅撤销本次绑定的运行时实例，绝不误清已替换的新运行时）。
func (s *Steward) AttachRuntime(pluginRT *pluginruntime.Runtime) func() {
	if s == nil || pluginRT == nil {
		return func() {}
	}
	s.pluginRT.Store(pluginRT)
	var detached atomic.Bool

	app := s.app
	var appRT *state.Runtime
	if app != nil {
		appRT = app.RT
	}

	pluginRT.SetStewardSummaryCallback(func(active bool, pluginID, displayName, relayNotice string) {
		if detached.Load() || appRT == nil {
			return
		}
		appRT.Dispatch(func() {
			if detached.Load() || app == nil {
				return
			}
			app.AgentRuntime.Steward = state.StewardBannerState{
				Active:      active,
				PluginID:    pluginID,
				DisplayName: displayName,
				RelayNotice: relayNotice,
			}
			app.Signals.Notify(kit.DomainChat, kit.DomainComposer, kit.DomainOverlays)
		})
	})

	var prevActiveFn func() bool
	hasPrevActiveFn := false
	if appRT != nil && appRT.Ext != nil {
		prevActiveFn = appRT.Ext.IsStewardActiveFn
		hasPrevActiveFn = true
		appRT.Ext.IsStewardActiveFn = func() bool {
			return pluginRT.StewardState().Active
		}
	}

	return func() {
		if !detached.CompareAndSwap(false, true) {
			return
		}
		s.pluginRT.CompareAndSwap(pluginRT, nil)
		pluginRT.SetStewardSummaryCallback(nil)
		if hasPrevActiveFn && appRT != nil && appRT.Ext != nil {
			appRT.Ext.IsStewardActiveFn = prevActiveFn
		}
	}
}

// SyncBannerFromRuntime 须在主线程调用：立即拉取当前插件运行时的 Steward 状态同步至横幅，
// 防止主窗口创建前完成的代管切换在首帧丢失。
func (s *Steward) SyncBannerFromRuntime() {
	if s == nil || s.app == nil {
		return
	}
	rt := s.pluginRT.Load()
	if rt == nil {
		return
	}
	if st := rt.StewardState(); st.Active {
		s.app.AgentRuntime.Steward = state.StewardBannerState{
			Active:      st.Active,
			PluginID:    st.PluginID,
			DisplayName: st.DisplayName,
			RelayNotice: st.RelayNotice(),
		}
	}
}

// Claim 授权指定插件独占代管当前宿主会话；未绑定运行时返回明确错误。
func (s *Steward) Claim(pluginID string) error {
	if s == nil {
		return errors.New("plugin runtime unavailable")
	}
	rt := s.pluginRT.Load()
	if rt == nil {
		return errors.New("plugin runtime unavailable")
	}
	_, err := rt.ClaimSteward(pluginID)
	return err
}

// Stop 立即收回当前所有插件的会话代管权；未绑定运行时则在主线程直接清空横幅态。
func (s *Steward) Stop() {
	if s == nil {
		return
	}
	if rt := s.pluginRT.Load(); rt != nil {
		rt.StopSteward()
		return
	}
	if s.app != nil {
		s.app.AgentRuntime.Steward = state.StewardBannerState{}
	}
}

func (s *Steward) ui(ctx context.Context, fn func() error) (err error) {
	if s == nil || s.app == nil || s.app.RT == nil {
		return ErrUIControllerUnavailable
	}
	if !s.app.RT.CallUI(ctx, func() { err = fn() }) {
		return UIDispatchErr(ctx)
	}
	return err
}

func (s *Steward) resolvedDataDir() string {
	if s == nil {
		return ""
	}
	if s.dataDir != "" {
		return s.dataDir
	}
	return ResolveAppDataDir(s.app)
}

func (s *Steward) approvalScope(sessionID string) workspace.Scope {
	var scope workspace.Scope
	if s != nil && s.deps.ScopeForSession != nil {
		scope = s.deps.ScopeForSession(sessionID)
	} else if s != nil && s.app != nil {
		scope.CWD = strings.TrimSpace(s.app.SessionCWD(sessionID))
		if proj := s.app.ProjectForSession(sessionID); proj != nil {
			scope.ExtraRoots = proj.ExtraFolders()
		}
	}
	if s != nil && s.app != nil {
		if sum, ok := s.app.FindSession(sessionID); ok && sum.RequireWorktree {
			scope.ExtraRoots = nil
		}
	}
	scope.DataDir = cmp.Or(strings.TrimSpace(scope.DataDir), s.resolvedDataDir())
	return scope
}

// StopSession 在主线程中止目标会话正在运行的轮次。
func (s *Steward) StopSession(ctx context.Context, _, sid string) error {
	return s.ui(ctx, func() error {
		if s.deps.StopSession == nil {
			return ErrUIControllerUnavailable
		}
		s.deps.StopSession(sid)
		return nil
	})
}

func stewardPostResult(posted bool, sid, pid, turnID string) map[string]any {
	return map[string]any{
		"posted":    posted,
		"sessionId": sid,
		"pluginId":  pid,
		"turnId":    turnID,
	}
}

// PostMessage 在主线程以带来源标注的 steward 批次向目标会话投递消息。
// 校验目标会话与视图有效并消费真实受理结果，被拒时回收本次临时新建视图并返回 posted=false 与真实错误。
func (s *Steward) PostMessage(ctx context.Context, pid, sid, text, notice string) (any, error) {
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return stewardPostResult(false, sid, pid, ""), fmt.Errorf("session id is required: %w", os.ErrInvalid)
	}
	if strings.TrimSpace(text) == "" {
		return stewardPostResult(false, sid, pid, ""), fmt.Errorf("message text is required: %w", os.ErrInvalid)
	}
	if s == nil || s.app == nil || s.app.RT == nil {
		return stewardPostResult(false, sid, pid, ""), ErrUIControllerUnavailable
	}
	body := text
	if n := strings.TrimSpace(notice); n != "" {
		body = "[" + n + "]\n" + text
	}
	hasStore := s.app.RT.Data != nil && s.app.RT.Data.Store != nil
	if hasStore {
		sum, err := s.app.RT.Data.Store.Get(ctx, sid)
		if err != nil {
			return stewardPostResult(false, sid, pid, ""), err
		}
		if sum.Archived {
			return stewardPostResult(false, sid, pid, ""), fmt.Errorf("session %q is archived: %w", sid, os.ErrPermission)
		}
	}
	var turnID string
	err := s.ui(ctx, func() error {
		if s.deps.DeliverBackgroundBatchToView == nil {
			return ErrUIControllerUnavailable
		}
		if sum, found := s.app.FindSession(sid); found {
			if sum.Archived {
				return fmt.Errorf("session %q is archived: %w", sid, os.ErrPermission)
			}
		} else if !hasStore && len(s.app.Sessions) > 0 {
			return fmt.Errorf("session %q not found: %w", sid, os.ErrNotExist)
		}
		v, created := s.app.EnsureSessionView(sid)
		if v == nil {
			return fmt.Errorf("session view %q unavailable: %w", sid, os.ErrInvalid)
		}
		if !s.deps.DeliverBackgroundBatchToView(v, body, &session.RecordDeliveryMeta{
			Kind:       "steward",
			FromPlugin: pid,
		}) {
			if created {
				s.app.DiscardNewSessionView(sid, v)
			}
			return errors.New("steward message delivery rejected")
		}
		turnID = fmt.Sprintf("turn-%s-%d", sid, time.Now().UnixNano())
		return nil
	})
	return stewardPostResult(err == nil, sid, pid, turnID), err
}

// RespondApproval 核验代管插件对审批项的决定：仅放行 allow_once/deny，
// 严格校验会话归属、请求类型与重复答复，并对提权、must_ask_human 与数据目录写审批硬拦截返回 os.ErrPermission。
func (s *Steward) RespondApproval(ctx context.Context, pid, sid, approvalID, decision string) error {
	cleanID := strings.TrimSpace(approvalID)
	if cleanID == "" {
		return fmt.Errorf("approval id is required: %w", os.ErrInvalid)
	}
	dec, ok := stewardApprovalDecisions[strings.ToLower(strings.TrimSpace(decision))]
	if !ok {
		return fmt.Errorf("steward approval only allows allow_once/deny, got %q: %w", decision, os.ErrPermission)
	}
	return s.ui(ctx, func() error {
		if s.deps.ResolveApproval == nil {
			return ErrUIControllerUnavailable
		}
		pa := findPendingApproval(s.app.AgentRuntime.Approvals, sid, cleanID)
		if pa == nil || pa.Answering {
			return fmt.Errorf("approval %q not found: %w", cleanID, os.ErrNotExist)
		}
		if pa.Kind != "" && pa.Kind != statewf.RequestKindApproval {
			return fmt.Errorf("request %q is not an approval request: %w", cleanID, os.ErrPermission)
		}
		if s.IsProtectedPluginApproval(pa) {
			return fmt.Errorf("steward cannot approve escalation or protected data-dir request: %w", os.ErrPermission)
		}
		if pa.Req.RecordAnswerer != nil {
			pa.Req.RecordAnswerer(pid)
		}
		s.deps.ResolveApproval(cleanID, dec)
		return nil
	})
}

// AnswerHuman 核验会话归属与请求类型后，以代管插件身份回复待处理的问答或计划审批请求（强制剥离 EnableAuto）。
func (s *Steward) AnswerHuman(ctx context.Context, pid, sid, reqID string, answer json.RawMessage) error {
	cleanID := strings.TrimSpace(reqID)
	if cleanID == "" {
		return fmt.Errorf("human request id is required: %w", os.ErrInvalid)
	}
	return s.ui(ctx, func() error {
		target := findPendingApproval(s.app.AgentRuntime.Approvals, sid, cleanID)
		if target == nil || target.Answering {
			return fmt.Errorf("human request %q not found: %w", cleanID, os.ErrNotExist)
		}
		switch target.Kind {
		case statewf.RequestKindPlan:
			var r statewf.PlanReply
			if err := json.Unmarshal(answer, &r); err != nil {
				return err
			}
			// 因为 Steward 绝不允许将受控会话提权为自动执行模式，所以此处强制归零 EnableAuto。
			r.EnableAuto = false
			target.AnsweredBy = pid
			turnhost.ResolvePlanApproval(s.app, s.turnHost, cleanID, r)
			return nil
		case statewf.RequestKindQuestion:
			var r statewf.AskUserReply
			if err := json.Unmarshal(answer, &r); err != nil || (r.Answer == nil && !r.Skipped && !r.Declined) {
				if err = json.Unmarshal(answer, &r.Answer); err != nil {
					return err
				}
			}
			target.AnsweredBy = pid
			turnhost.ResolveAskUser(s.app, s.turnHost, cleanID, r)
			return nil
		default:
			return fmt.Errorf("request %q is not a human question or plan request: %w", cleanID, os.ErrPermission)
		}
	})
}

// ResolvePluginUIRequest 统一处理隔离 HTML 视图经 window.plume.resolveRequest 提交的人工审批、问答与计划决议。
// 全程经受控 UI 调度器执行，严格校验调用方 pluginID/surfaceID 归属，拦阻重复答复、跨插件越权、
// 受限/外部归属会话的外部 Bridge 裁决，以及 Steward 代管期间的 allowAuto/always_allow 提权。
func (s *Steward) ResolvePluginUIRequest(
	ctx context.Context,
	pluginID, surfaceID, requestID, decision string,
	payload json.RawMessage,
) (json.RawMessage, error) {
	pid := strings.TrimSpace(pluginID)
	surfID := strings.TrimSpace(surfaceID)
	reqID := strings.TrimSpace(requestID)
	if s == nil || s.app == nil || s.app.RT == nil {
		return nil, errors.New("host runtime unavailable")
	}
	if reqID == "" {
		return nil, errors.New("requestId is required")
	}
	if err := s.ui(ctx, func() error {
		if pid == "" || surfID == "" {
			return fmt.Errorf("pluginId and surfaceId are required: %w", os.ErrPermission)
		}
		if strings.HasPrefix(surfID, "ext:") {
			suffix, owned := strings.CutPrefix(surfID, "ext:"+pid+":")
			if !owned || strings.TrimSpace(suffix) == "" {
				return fmt.Errorf("surface %q does not belong to plugin %q: %w", surfID, pid, os.ErrPermission)
			}
		}
		pa := findPendingApproval(s.app.AgentRuntime.Approvals, "", reqID)
		if pa == nil || pa.Answering {
			return fmt.Errorf("request %q not found: %w", reqID, os.ErrNotExist)
		}
		if !s.canPluginResolvePendingRequest(pid, pa) {
			return fmt.Errorf("plugin %q is not authorized to resolve request %q: %w", pid, reqID, os.ErrPermission)
		}
		dec := strings.ToLower(strings.TrimSpace(decision))
		trimmed := bytes.TrimSpace(payload)
		switch pa.Kind {
		case "", statewf.RequestKindApproval:
			if s.deps.ResolveApproval == nil {
				return ErrUIControllerUnavailable
			}
			resolved, err := s.ResolvePluginApprovalDecision(pa, dec, trimmed)
			if err != nil {
				return err
			}
			s.deps.ResolveApproval(reqID, resolved)
			return nil
		case statewf.RequestKindQuestion:
			r := statewf.AskUserReply{Declined: dec == "decline"}
			if !r.Declined && len(trimmed) > 0 && (json.Unmarshal(trimmed, &r) != nil || (r.Answer == nil && !r.Skipped && !r.Declined)) {
				if err := json.Unmarshal(trimmed, &r.Answer); err != nil {
					return err
				}
			}
			turnhost.ResolveAskUser(s.app, s.turnHost, reqID, r)
			return nil
		case statewf.RequestKindPlan:
			r := statewf.PlanReply{Declined: dec == "decline"}
			if !r.Declined {
				if len(trimmed) > 0 && json.Unmarshal(trimmed, &r) != nil {
					return errors.New("invalid plan reply payload")
				}
				if dec == "allowauto" {
					r.Accept = true
					r.EnableAuto = true
				} else if !r.Declined && !r.Accept && strings.TrimSpace(r.Feedback) == "" {
					r.Accept = true
				}
				if r.EnableAuto && s.app.IsSessionStewardActive(pa.Req.SessionID) {
					return fmt.Errorf("steward active: allowAuto is forbidden: %w", os.ErrPermission)
				}
			}
			turnhost.ResolvePlanApproval(s.app, s.turnHost, reqID, r)
			return nil
		default:
			return fmt.Errorf("unsupported request kind %q", pa.Kind)
		}
	}); err != nil {
		return nil, err
	}
	b, err := json.Marshal(map[string]any{
		"ok":        true,
		"requestId": reqID,
		"decision":  decision,
	})
	return json.RawMessage(b), err
}

// ResolvePluginApprovalDecision 须在主线程调用：解析插件视图提交的审批决定，
// 对受保护审批（must_ask_human/提权/数据目录）拦截放行，并在 Steward 代管期或未允许常驻授权时阻断 always_allow。
func (s *Steward) ResolvePluginApprovalDecision(
	pa *state.PendingApproval,
	dec string,
	trimmed []byte,
) (agent.ApprovalDecision, error) {
	if len(trimmed) > 0 && (dec == "" || dec == "answer") {
		var body map[string]string
		if json.Unmarshal(trimmed, &body) == nil && strings.TrimSpace(body["decision"]) != "" {
			dec = strings.ToLower(strings.TrimSpace(body["decision"]))
		}
	}
	switch dec {
	case "decline", "deny", "reject":
		return agent.DecisionDeny, nil
	case "answer", "allow_once", "once", "":
		if s.IsProtectedPluginApproval(pa) {
			return agent.DecisionDeny, fmt.Errorf("protected approval cannot be approved by plugin: %w", os.ErrPermission)
		}
		return agent.DecisionAllowOnce, nil
	case "allowauto", "always_allow", "always":
		stewardActive := s != nil && s.app != nil && pa != nil && s.app.IsSessionStewardActive(pa.Req.SessionID)
		if stewardActive || s.IsProtectedPluginApproval(pa) || pa == nil || !pa.Req.AllowAlways {
			return agent.DecisionDeny, fmt.Errorf("always_allow is forbidden for this approval: %w", os.ErrPermission)
		}
		return agent.DecisionAlwaysAllow, nil
	default:
		return agent.DecisionDeny, fmt.Errorf("unsupported approval decision %q", dec)
	}
}

// IsProtectedPluginApproval 须在主线程调用：判定目标审批是否触及提权、must_ask_human 或 Plume 数据目录写保护红线。
func (s *Steward) IsProtectedPluginApproval(pa *state.PendingApproval) bool {
	if pa == nil || pa.Req.IsEscalation || pa.Req.MustAskHuman {
		return true
	}
	scope := s.approvalScope(pa.Req.SessionID)
	isEsc, isDataDir := agent.IsProtectedApproval(scope, pa.Req)
	return isEsc || isDataDir
}

func (s *Steward) canPluginResolvePendingRequest(pluginID string, pa *state.PendingApproval) bool {
	if s == nil || s.app == nil || pa == nil || pluginID == "" {
		return false
	}
	reqSID := strings.TrimSpace(pa.Req.SessionID)
	if reqSID == "" {
		return true
	}
	sum, ok := s.app.FindSession(reqSID)
	if !ok {
		return true
	}
	owner := strings.TrimSpace(sum.Owner)
	if sum.Restricted {
		// 受限会话的审批、问答与计划严禁经外部插件 Bridge 裁决，必须由宿主原生待办卡由用户亲自完成。
		return false
	}
	if owner == "" {
		return true
	}
	if !strings.HasPrefix(owner, "plume.") {
		return false
	}
	return strings.EqualFold(owner, pluginID)
}

func findPendingApproval(list []*state.PendingApproval, sid, id string) *state.PendingApproval {
	for _, pa := range list {
		if pa != nil && pa.Req.ID == id && (sid == "" || pa.Req.SessionID == sid) {
			return pa
		}
	}
	return nil
}
