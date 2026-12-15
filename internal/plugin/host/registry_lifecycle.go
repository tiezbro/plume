// 宿主级回调注册、用户启停（SetUserEnabled）、依赖门控（SetWaitingDeps）、服务冲突诊断、本地信任审批与动态工具同步。
package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/host/trust"
)

// SetCapabilityRouter 动态绑定或替换受控能力下游路由器（经宿主 capgate 统一鉴权与限流）。
func (h *Host) SetCapabilityRouter(r capgate.Router) { storeCallback(h, &h.capRouter, r) }

// SetToolsSyncCallback 注册插件运行期 tools.sync 动态工具变更回调（显式携带触发实例代际 instanceGen）。
func (h *Host) SetToolsSyncCallback(fn func(pluginID string, instanceGen uint64, tools []pluginapi.ToolDef)) {
	storeCallback(h, &h.onToolsSync, fn)
}

// SetHostActionCallback 注册插件 ui.host_action 宿主界面动作回调。
func (h *Host) SetHostActionCallback(fn func(ctx context.Context, pluginID string, req pluginapi.UIHostActionRequest) (json.RawMessage, error)) {
	storeCallback(h, &h.onHostAction, fn)
}

// SetUIHTMLPublishCallback 注册插件视图增量事件推送回调（由宿主附带真实实例代际标签）。
func (h *Host) SetUIHTMLPublishCallback(fn func(pluginID, instanceGeneration string, body pluginapi.UIPublishBody)) {
	storeCallback(h, &h.onUIHTMLPublish, fn)
}

// SetServiceCallCallback 注册跨插件命名服务调用路由器回调。
func (h *Host) SetServiceCallCallback(fn func(ctx context.Context, caller capgate.CallerIdentity, req pluginapi.ServiceCallRequest) (pluginapi.ServiceCallResponse, error)) {
	storeCallback(h, &h.onServiceCall, fn)
}

// SetProviderChangedCallback 注册插件模型供应商源变更通知回调。
func (h *Host) SetProviderChangedCallback(fn func(pluginID string, body pluginapi.ProviderChangedBody)) {
	storeCallback(h, &h.onProviderChanged, fn)
}

// SetStateSyncCallback 注册插件 state.sync 状态同步回调。
func (h *Host) SetStateSyncCallback(fn func(pluginID string, body pluginapi.StateSyncBody)) {
	storeCallback(h, &h.onStateSync, fn)
}

// SetDiagnosticCallback 注册宿主后台诊断告警回调（用于本地信任库异常、常驻自启失败与服务冲突诊断）。
func (h *Host) SetDiagnosticCallback(fn func(op, pluginID string, err error)) {
	storeCallback(h, &h.onDiagnostic, fn)
}

// SetInstanceStoppedCallback 注册按单调数值代际触发的插件实例停止回调（在释放全部宿主锁后精确触发一次）。
func (h *Host) SetInstanceStoppedCallback(fn func(pluginID string, instanceGen uint64)) {
	storeCallback(h, &h.onInstanceStopped, fn)
}

// SetCatalogChangedCallback 注册插件目录快照与运行健康阶段跃迁通知回调（始终在释放全部宿主锁后触发）。
func (h *Host) SetCatalogChangedCallback(fn func()) {
	storeCallback(h, &h.onCatalogChanged, fn)
}

func (h *Host) notifyCatalogChanged() {
	if h == nil || h.closed.Load() {
		return
	}
	if cb := loadCallback(&h.cbMu, &h.onCatalogChanged); cb != nil {
		cb()
	}
}

func (h *Host) refreshCatalogAfterStateChange() {
	if h == nil || h.closed.Load() {
		return
	}
	h.mu.Lock()
	if h.closed.Load() {
		h.mu.Unlock()
		return
	}
	h.rebuildCatalogLocked()
	h.mu.Unlock()
	h.notifyCatalogChanged()
}

// SetNodeBinaryResolver 注入托管 Node 可执行文件解析器（透传启动 ctx 供 Node 轨插件按需下载并填充 LaunchPolicy.NodeBinaryPath）。
func (h *Host) SetNodeBinaryResolver(fn func(context.Context) (string, error)) {
	storeCallback(h, &h.nodeBinaryResolver, fn)
}

// SetUserEnabled 按用户意图启用或停用指定外部插件。
// 停用时立即切换为 StateDisabledByUser、撤销在途启动、优雅回收运行进程并同步刷新目录与 Steward 状态。
func (h *Host) SetUserEnabled(_ context.Context, pluginID string, enabled bool) error {
	if h == nil || h.closed.Load() {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "plugin id is required")
	}

	var (
		toCancels []context.CancelFunc
		toStop    []*runningInstance
	)

	h.mu.Lock()
	if h.closed.Load() {
		h.mu.Unlock()
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	ep := h.externals[id]
	if ep == nil {
		h.mu.Unlock()
		return pluginapi.NewError(pluginapi.CodeNotFound, "plugin not found")
	}

	ep.mu.Lock()
	ep.lastStartErr = nil
	if !enabled {
		ep.userDisabled = true
		collectAndClearRunningLocked(ep, &toCancels, &toStop)
		ep.resetDynamicToolsLocked()
		if ep.current != nil && !ep.current.Disabled() {
			ep.state = StateDisabledByUser
		}
	} else {
		ep.userDisabled = false
		if ep.state == StateDisabledByUser {
			ep.state = ep.idleFallbackStateLocked()
		}
	}
	ep.mu.Unlock()

	h.rebuildCatalogLocked()
	h.mu.Unlock()

	if !enabled {
		h.stopInstances(toCancels, nil, toStop)
		if h.uiBatch != nil {
			h.uiBatch.InvalidatePlugin(id, "")
		}
		h.reconcileStewardAfterRefresh()
	}
	h.notifyCatalogChanged()
	return nil
}

// SetWaitingDeps 设置或解除插件的跨插件命名服务依赖等待状态（StateWaitingDeps）。
func (h *Host) SetWaitingDeps(pluginID string, waiting bool, reason string) {
	if h == nil || h.closed.Load() {
		return
	}
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return
	}

	var (
		toCancels []context.CancelFunc
		toStop    []*runningInstance
	)

	h.mu.Lock()
	if h.closed.Load() {
		h.mu.Unlock()
		return
	}
	ep := h.externals[id]
	if ep == nil {
		h.mu.Unlock()
		return
	}

	trimmedReason := strings.TrimSpace(reason)
	ep.mu.Lock()
	prevWaiting := ep.waitingDeps
	prevReason := ep.waitingDepsWhy
	prevState := ep.state
	ep.waitingDeps = waiting
	ep.waitingDepsWhy = trimmedReason
	if waiting {
		ep.lastStartErr = nil
		collectAndClearRunningLocked(ep, &toCancels, &toStop)
		ep.resetDynamicToolsLocked()
		if ep.current != nil && !ep.current.Disabled() && !ep.userDisabled {
			ep.state = StateWaitingDeps
		}
	} else if ep.state == StateWaitingDeps {
		ep.state = ep.idleFallbackStateLocked()
	}
	changed := prevWaiting != ep.waitingDeps ||
		prevReason != ep.waitingDepsWhy ||
		prevState != ep.state ||
		len(toCancels) > 0 ||
		len(toStop) > 0
	ep.mu.Unlock()

	// 因为依赖等待状态与实例均未变化，所以跳过无意义的目录重建与全量通知，避免 reconcileServices 循环放大回调风暴。
	if !changed {
		h.mu.Unlock()
		return
	}
	h.rebuildCatalogLocked()
	h.mu.Unlock()

	if waiting {
		h.stopInstances(toCancels, toStop, nil)
		h.reconcileStewardAfterRefresh()
		if trimmedReason != "" && trimmedReason != prevReason {
			h.reportDiagnostic("waiting_deps", id, errors.New(trimmedReason))
		}
	}
	h.notifyCatalogChanged()
}

// SetServiceConflict 记录或清除跨插件命名服务冲突诊断（diagnostic 为空时清除该服务的历史冲突记录），并上报宿主诊断告警。
func (h *Host) SetServiceConflict(serviceName, diagnostic string) {
	if h == nil || h.closed.Load() {
		return
	}
	svc := strings.TrimSpace(serviceName)
	if svc == "" {
		return
	}
	diag := strings.TrimSpace(diagnostic)

	changed := false
	h.mu.Lock()
	if !h.closed.Load() {
		if h.serviceConflicts == nil {
			h.serviceConflicts = make(map[string]string)
		}
		if diag == "" {
			delete(h.serviceConflicts, svc)
		} else if h.serviceConflicts[svc] != diag {
			h.serviceConflicts[svc] = diag
			changed = true
		}
	}
	h.mu.Unlock()

	if diag != "" && changed {
		h.reportDiagnostic("service_conflict", svc, errors.New(diag))
	}
}

// ServiceConflicts 返回当前记录的跨插件命名服务冲突诊断只读快照副本（serviceName -> 诊断说明）。
func (h *Host) ServiceConflicts() map[string]string {
	if h == nil {
		return map[string]string{}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make(map[string]string, len(h.serviceConflicts))
	for svc, diag := range h.serviceConflicts {
		out[svc] = diag
	}
	return out
}

// LocalTrustApproveOptions 描述用户批准本地或开发路径插件指纹信任时的模式选项与防 TOCTOU 快照。
// AllowDirect 与 DevMode 互斥；Expected* 非空字段须与当前候选目录及三份摘要严格一致，防止审阅后被掉包。
type LocalTrustApproveOptions struct {
	DevMode          bool
	AllowDirect      bool
	ExpectedDir      string
	ExpectedManifest string
	ExpectedArtifact string
	ExpectedUIAssets string
}

// ApproveLocalTrust 在用户显式审阅权限与指纹后将本地/开发插件写入 trusted-local.json 并刷新目录使其就绪。
func (h *Host) ApproveLocalTrust(ctx context.Context, pluginID string, opts LocalTrustApproveOptions) error {
	if h == nil || h.closed.Load() {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	if h.localTrust == nil {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "local trust store is not configured")
	}
	if opts.AllowDirect && opts.DevMode {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "direct execution cannot be combined with devMode")
	}
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "plugin id is required")
	}

	h.mu.RLock()
	ep := h.externals[id]
	h.mu.RUnlock()
	if ep == nil {
		return pluginapi.NewError(pluginapi.CodeNotFound, "plugin not found")
	}

	ep.mu.Lock()
	cand := ep.current
	if cand == nil {
		ep.mu.Unlock()
		return pluginapi.NewError(pluginapi.CodeNotFound, "plugin candidate not found")
	}
	snap := *cand
	ep.mu.Unlock()

	if snap.Origin != OriginLocal && snap.Origin != OriginEnvPath {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "local trust approval only applies to local or env plugins")
	}
	if snap.Manifest.ID == "" || snap.ManifestSHA256 == "" {
		code := snap.DisabledCode
		if code == "" {
			code = pluginapi.CodeUntrusted
		}
		return pluginapi.NewError(code, "plugin manifest failed validation and cannot be approved")
	}
	if snap.Manifest.EffectiveExecution() == pluginapi.ExecutionDirect && !opts.AllowDirect {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "direct execution plugin requires explicit AllowDirect approval")
	}

	artifactSHA := snap.ArtifactSHA256
	if artifactSHA == "" {
		_, sha, err := trust.VerifyArtifactFile(snap.DirPath, snap.Manifest)
		if err != nil {
			return err
		}
		artifactSHA = sha
	}
	uiDigest := snap.UIAssetsDigest
	if uiDigest == "" && len(snap.Manifest.UIAssets) > 0 {
		d, err := trust.VerifyUIAssets(snap.DirPath, snap.Manifest.UIAssets)
		if err != nil {
			return err
		}
		uiDigest = d
	}
	if err := verifyLocalApproveSnapshot(snap.DirPath, snap.ManifestSHA256, artifactSHA, uiDigest, opts); err != nil {
		return err
	}

	granted := make([]string, 0, len(snap.Manifest.Capabilities))
	for _, cg := range snap.Manifest.Capabilities {
		granted = append(granted, string(cg.Name))
	}
	rec := trust.LocalTrustRecord{
		PluginID:       snap.ID,
		OriginDir:      snap.DirPath,
		ManifestSHA256: snap.ManifestSHA256,
		ArtifactSHA256: artifactSHA,
		UIAssetsDigest: uiDigest,
		DevMode:        opts.DevMode,
		AllowDirect:    opts.AllowDirect,
		GrantedCaps:    granted,
		ApprovedAt:     h.clock.Now().UTC().Format(time.RFC3339),
	}
	if err := h.localTrust.Approve(rec); err != nil {
		return err
	}
	_, err := h.Refresh(ctx)
	return err
}

func verifyLocalApproveSnapshot(dirPath, manifestSHA, artifactSHA, uiDigest string, opts LocalTrustApproveOptions) error {
	if wantDir := strings.TrimSpace(opts.ExpectedDir); wantDir != "" && !sameLocalApproveDir(wantDir, dirPath) {
		return pluginapi.NewError(pluginapi.CodeUntrusted, trust.LocalTrustReasonDigestChanged)
	}
	if wantMan := strings.TrimSpace(opts.ExpectedManifest); wantMan != "" && !strings.EqualFold(wantMan, manifestSHA) {
		return pluginapi.NewError(pluginapi.CodeUntrusted, trust.LocalTrustReasonDigestChanged)
	}
	if wantArt := strings.TrimSpace(opts.ExpectedArtifact); wantArt != "" && !strings.EqualFold(wantArt, artifactSHA) {
		return pluginapi.NewError(pluginapi.CodeUntrusted, trust.LocalTrustReasonDigestChanged)
	}
	if wantUI := strings.TrimSpace(opts.ExpectedUIAssets); wantUI != "" && !strings.EqualFold(wantUI, uiDigest) {
		return pluginapi.NewError(pluginapi.CodeUntrusted, trust.LocalTrustReasonDigestChanged)
	}
	return nil
}

func sameLocalApproveDir(want, got string) bool {
	cleanWant := filepath.Clean(strings.TrimSpace(want))
	cleanGot := filepath.Clean(strings.TrimSpace(got))
	if cleanWant == cleanGot {
		return true
	}
	realWant, err1 := filepath.EvalSymlinks(cleanWant)
	realGot, err2 := filepath.EvalSymlinks(cleanGot)
	return err1 == nil && err2 == nil && filepath.Clean(realWant) == filepath.Clean(realGot)
}

// RevokeLocalTrust 撤销指定本地/开发插件的指纹信任并立即刷新宿主回收其运行实例。
func (h *Host) RevokeLocalTrust(ctx context.Context, pluginID string) error {
	if h == nil || h.closed.Load() {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	if h.localTrust == nil {
		return pluginapi.NewError(pluginapi.CodePermissionDenied, "local trust store is not configured")
	}
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, "plugin id is required")
	}
	if err := h.localTrust.Revoke(id); err != nil {
		return err
	}
	_, err := h.Refresh(ctx)
	return err
}

func (h *Host) applyToolsSync(pluginID string, inst *runningInstance, tools []pluginapi.ToolDef) {
	if h == nil || h.closed.Load() || inst == nil {
		return
	}
	cloned := cloneToolDefs(tools)
	instanceGen := inst.instanceGen
	updated := false

	h.mu.Lock()
	if !h.closed.Load() {
		if ep := h.externals[pluginID]; ep != nil {
			ep.mu.Lock()
			if ep.activeInst == inst && !ep.userDisabled && !ep.waitingDeps {
				ep.dynamicTools = cloned
				ep.hasDynamicTools = true
				ep.tools, ep.toolAliases = buildToolMaps(cloned)
				updated = true
			}
			ep.mu.Unlock()
		}
		if updated {
			h.rebuildCatalogLocked()
		}
	}
	h.mu.Unlock()

	if !updated {
		return
	}
	h.notifyCatalogChanged()
	h.cbMu.RLock()
	cb := h.onToolsSync
	h.cbMu.RUnlock()
	if cb != nil {
		cb(pluginID, instanceGen, cloneToolDefs(cloned))
	}
}

// SendProcessStdioEvent 向当前活跃插件实例推送受控子进程 stdio 流式事件，未运行时返回 process_exited。
func (h *Host) SendProcessStdioEvent(pluginID string, ev pluginapi.ProcessStdioEvent) error {
	return h.SendProcessStdioEventToGeneration(pluginID, 0, ev)
}

// SendProcessStdioEventToGeneration 按 (pluginID, instanceGen) 精准投递受控子进程 stdio 事件（覆盖 activeInst 与 ep.retired）。
func (h *Host) SendProcessStdioEventToGeneration(pluginID string, instanceGen uint64, ev pluginapi.ProcessStdioEvent) error {
	ep, err := h.lookupExternal(pluginID)
	if err != nil {
		return err
	}
	ep.mu.Lock()
	var inst *runningInstance
	if instanceGen == 0 {
		if ep.state == StateReady && ep.activeInst != nil && ep.activeInst.transport != nil {
			inst = ep.activeInst
		}
	} else if ep.activeInst != nil && ep.activeInst.instanceGen == instanceGen && ep.activeInst.transport != nil {
		inst = ep.activeInst
	} else {
		for _, ri := range ep.retired {
			if ri.instanceGen == instanceGen && ri.transport != nil {
				inst = ri
				break
			}
		}
	}
	ep.mu.Unlock()
	if inst == nil {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "plugin instance is not running")
	}
	return inst.transport.SendProcessStdioEvent(ev)
}

func checkPreAbortedContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "request deadline already exceeded")
		}
		return pluginapi.NewError(pluginapi.CodeCancelled, "request context already cancelled")
	}
	return nil
}

// SetSessionStewardLookup 绑定可信单会话代管归属查询，外部传输同样经统一能力网关裁决。
func (h *Host) SetSessionStewardLookup(lookup func(context.Context, string, string) bool) {
	if h != nil && h.capGate != nil {
		h.capGate.SetSessionSteward(lookup)
	}
}
