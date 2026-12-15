// manager.go 管理受控子进程全生命周期、按 (pluginID, instanceGen) 代际所有权强隔离、双层并发配额与 capgate.Handler 能力路由适配。
package procstdio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/capgate"
)

const (
	// DefaultMaxPerPlugin 为单个插件允许同时活跃的受控子进程默认上限。
	DefaultMaxPerPlugin = 8
	// DefaultMaxGlobal 为全宿主允许同时活跃的受控子进程默认上限。
	DefaultMaxGlobal = 24
)

// Config 配置通用受控子进程管道引擎的宿主数据目录、并发配额与流式通知回调。
// 当同时配置 OnInstanceEvent 与 OnEvent 时，优先通过 OnInstanceEvent 投递带单调代际号的事件。
type Config struct {
	DataDir         string
	MaxPerPlugin    int
	MaxGlobal       int
	OnEvent         func(pluginID string, ev pluginapi.ProcessStdioEvent)
	OnInstanceEvent func(pluginID string, instanceGen uint64, ev pluginapi.ProcessStdioEvent)
}

// KillResult 描述终止受控子进程后的退出证明载荷。
type KillResult struct {
	OK       bool `json:"ok"`
	Exited   bool `json:"exited"`
	ExitCode int  `json:"exitCode,omitempty"`
}

type instanceKey struct {
	pluginID string
	gen      uint64
}

type managedEntry struct {
	proc *managedProc
	gen  uint64
}

// Manager 统一管理所有插件按 (pluginID, instanceGen) 代际隔离的受控长生命周期子进程，并实现 capgate.Handler 接入能力网关。
type Manager struct {
	cfg Config
	seq atomic.Uint64

	mu            sync.Mutex
	closed        bool
	procs         map[string]managedEntry
	pendingByInst map[instanceKey]int
	pluginEpoch   map[string]uint64
	instanceEpoch map[instanceKey]uint64
}

var _ capgate.Handler = (*Manager)(nil).HandleCapability

// New 构造受控子进程管道引擎管理器。
func New(cfg Config) *Manager {
	cfg.DataDir = strings.TrimSpace(cfg.DataDir)
	if cfg.MaxPerPlugin <= 0 {
		cfg.MaxPerPlugin = DefaultMaxPerPlugin
	}
	if cfg.MaxGlobal <= 0 {
		cfg.MaxGlobal = DefaultMaxGlobal
	}
	return &Manager{
		cfg:           cfg,
		procs:         make(map[string]managedEntry),
		pendingByInst: make(map[instanceKey]int),
		pluginEpoch:   make(map[string]uint64),
		instanceEpoch: make(map[instanceKey]uint64),
	}
}

// Resolve 探测白名单内可执行文件的本机路径、指纹与环境诊断信息。
func (m *Manager) Resolve(req ResolveRequest) (ResolveResult, error) {
	return Resolve(req)
}

// Spawn 在双层并发配额与安全沙箱护栏下按 (pluginID, ctx.InstanceGen) 代际归属拉起受控子进程并开始保序流式转发。
func (m *Manager) Spawn(ctx context.Context, pluginID string, req SpawnRequest) (SpawnResult, error) {
	return m.spawn(ctx, pluginID, req, nil)
}

// SpawnWithEvents 供可信宿主协议适配器复用同一配额、隔离与回收通道，并独占接收该进程的输出事件。
func (m *Manager) SpawnWithEvents(ctx context.Context, pluginID string, req SpawnRequest, onEvent func(string, pluginapi.ProcessStdioEvent)) (SpawnResult, error) {
	return m.spawn(ctx, pluginID, req, onEvent)
}

func (m *Manager) spawn(ctx context.Context, pluginID string, req SpawnRequest, onEvent func(string, pluginapi.ProcessStdioEvent)) (SpawnResult, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return SpawnResult{}, err
	}
	if strings.TrimSpace(pluginID) == "" {
		return SpawnResult{}, pluginapi.NewError(pluginapi.CodePermissionDenied, "caller pluginId is required")
	}

	gen, _ := capgate.InstanceGenFromContext(ctx)
	key := instanceKey{pluginID: pluginID, gen: gen}
	startPluginEpoch, startInstEpoch, err := m.reserveQuota(key)
	if err != nil {
		return SpawnResult{}, err
	}
	slotReleased := false
	defer func() {
		if !slotReleased {
			m.mu.Lock()
			m.decrementPendingLocked(key)
			m.mu.Unlock()
		}
	}()

	prep, err := prepareSpawn(req, m.cfg.DataDir)
	if err != nil {
		return SpawnResult{}, err
	}
	emit := m.cfg.OnEvent
	if m.cfg.OnInstanceEvent != nil {
		emit = func(id string, ev pluginapi.ProcessStdioEvent) { m.cfg.OnInstanceEvent(id, gen, ev) }
	}
	if onEvent != nil {
		emit = onEvent
	}
	procID := fmt.Sprintf("proc-%d", m.seq.Add(1))
	proc, outR, errR, err := startManagedProc(prep, procID, pluginID, emit)
	if err != nil {
		return SpawnResult{}, err
	}

	m.mu.Lock()
	committed := !m.closed && m.pluginEpoch[pluginID] == startPluginEpoch && m.instanceEpoch[key] == startInstEpoch
	m.decrementPendingLocked(key)
	if committed {
		m.procs[proc.id] = managedEntry{proc: proc, gen: gen}
	}
	m.mu.Unlock()
	slotReleased = true
	proc.startStreamPumps(outR, errR)
	if !committed {
		go proc.reap(nil, false)
		proc.terminate(true)
		return SpawnResult{}, pluginapi.NewError(pluginapi.CodeProcessExited, "process manager closed during spawn")
	}

	go proc.reap(func(id string) {
		m.mu.Lock()
		delete(m.procs, id)
		m.mu.Unlock()
	}, true)
	return SpawnResult{ProcID: procID, PID: proc.pid, ResolvedCwd: prep.resolvedCwd, TempDir: prep.tempDir}, nil
}

// Write 校验 (pluginID, ctx.InstanceGen) 所有权后向指定受控子进程 stdin 串行写入单块 Base64 数据。
func (m *Manager) Write(ctx context.Context, pluginID, procID, dataBase64 string) (WriteResult, error) {
	proc, err := m.requireOwnedProc(ctx, pluginID, procID, "write")
	if err != nil {
		return WriteResult{}, err
	}
	return proc.writeStdin(ctx, dataBase64)
}

// CloseStdin 校验 (pluginID, ctx.InstanceGen) 所有权后幂等关闭指定受控子进程的 stdin 管道。
func (m *Manager) CloseStdin(ctx context.Context, pluginID, procID string) error {
	proc, err := m.requireOwnedProc(ctx, pluginID, procID, "close_stdin")
	if err != nil {
		return err
	}
	proc.closeStdin()
	return nil
}

// Kill 校验 (pluginID, ctx.InstanceGen) 所有权后终止指定受控子进程树，并等待真实退出与清理完成。
func (m *Manager) Kill(ctx context.Context, pluginID, procID string, force bool) (KillResult, error) {
	proc, err := m.requireOwnedProc(ctx, pluginID, procID, "kill")
	if err != nil {
		return KillResult{}, err
	}
	proc.terminate(force)
	return KillResult{OK: true, Exited: true, ExitCode: proc.finalExitCode()}, nil
}

// CloseInstance 仅强杀并等待指定 (pluginID, instanceGen) 代际名下的受控子进程退出，绝不干扰同插件其他代际。
func (m *Manager) CloseInstance(pluginID string, instanceGen uint64) {
	if strings.TrimSpace(pluginID) == "" {
		return
	}
	key := instanceKey{pluginID: pluginID, gen: instanceGen}
	m.terminateMatching(func() {
		if m.pendingByInst[key] > 0 {
			m.instanceEpoch[key]++
		}
	}, func(e managedEntry) bool { return e.proc.pluginID == pluginID && e.gen == instanceGen })
}

// ClosePlugin 强杀并等待指定插件全部代际名下的受控子进程树退出，回收全部临时目录。
func (m *Manager) ClosePlugin(pluginID string) {
	if strings.TrimSpace(pluginID) == "" {
		return
	}
	m.terminateMatching(func() { m.pluginEpoch[pluginID]++ }, func(e managedEntry) bool { return e.proc.pluginID == pluginID })
}

// CloseAll 关闭管理器并并发强杀回收全宿主所有活跃子进程树与临时目录。
func (m *Manager) CloseAll() {
	m.terminateMatching(func() { m.closed = true }, func(managedEntry) bool { return true })
}

func (m *Manager) terminateMatching(mutateLocked func(), match func(managedEntry) bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	mutateLocked()
	var targets []*managedProc
	for _, e := range m.procs {
		if match(e) {
			targets = append(targets, e.proc)
		}
	}
	m.mu.Unlock()
	terminateBatch(targets)
}

// ActiveCount 返回指定插件全部代际当前活跃的子进程总数；pluginID 为空时返回全局活跃总数。
func (m *Manager) ActiveCount(pluginID string) int { return m.countProcs(pluginID, 0, false) }

// ActiveCountForGeneration 返回指定 (pluginID, instanceGen) 代际当前活跃的受控子进程数。
func (m *Manager) ActiveCountForGeneration(pluginID string, instanceGen uint64) int {
	return m.countProcs(pluginID, instanceGen, true)
}

func (m *Manager) countProcs(pluginID string, gen uint64, filterGen bool) int {
	if m == nil || (filterGen && pluginID == "") {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.countProcsLocked(pluginID, gen, filterGen)
}

func (m *Manager) countProcsLocked(pluginID string, gen uint64, filterGen bool) int {
	if pluginID == "" && !filterGen {
		return len(m.procs)
	}
	n := 0
	for _, e := range m.procs {
		if e.proc.pluginID == pluginID && (!filterGen || e.gen == gen) {
			n++
		}
	}
	return n
}

// HandleCapability 实现 capgate.Handler，按 (pluginID, instanceGen) 隔离分发 process.stdio 的 5 个动作；
// 对经 capability 网关发起的外部插件 spawn 强制执行宿主隔离策略，拒绝 sandboxMode="none" 逃逸。
func (m *Manager) HandleCapability(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	if m == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "process.stdio manager is nil")
	}
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	pluginID := strings.TrimSpace(req.Caller.PluginID)
	if pluginID == "" {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "caller pluginId is required")
	}
	if req.Caller.InstanceGen > 0 {
		ctx = capgate.WithInstanceGen(ctx, req.Caller.InstanceGen)
	}

	type procActionReq struct {
		ProcID     string `json:"procId"`
		DataBase64 string `json:"dataBase64"`
		Force      bool   `json:"force,omitempty"`
	}
	switch req.Action {
	case "resolve":
		return runJSONAction(req.Payload, func(in ResolveRequest) (ResolveResult, error) {
			hints, err := checkCallerBinaryGrant(req.Caller, in.Binary)
			if err != nil {
				return ResolveResult{}, err
			}
			in.SearchHints = hints
			return m.Resolve(in)
		})
	case "spawn":
		return runJSONAction(req.Payload, func(in SpawnRequest) (SpawnResult, error) {
			hints, err := checkCallerBinaryGrant(req.Caller, in.Binary)
			if err != nil {
				return SpawnResult{}, err
			}
			if err := enforceCapabilitySpawnIsolation(req.Caller, &in); err != nil {
				return SpawnResult{}, err
			}
			in.SearchHints = hints
			return m.Spawn(ctx, pluginID, in)
		})
	case "write":
		return runJSONAction(req.Payload, func(in procActionReq) (WriteResult, error) { return m.Write(ctx, pluginID, in.ProcID, in.DataBase64) })
	case "close_stdin":
		return runJSONAction(req.Payload, func(in procActionReq) (map[string]bool, error) {
			return map[string]bool{"ok": true}, m.CloseStdin(ctx, pluginID, in.ProcID)
		})
	case "kill":
		return runJSONAction(req.Payload, func(in procActionReq) (KillResult, error) { return m.Kill(ctx, pluginID, in.ProcID, in.Force) })
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("unknown process.stdio action %q", req.Action))
	}
}

func (m *Manager) reserveQuota(key instanceKey) (uint64, uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return 0, 0, pluginapi.NewError(pluginapi.CodeProcessExited, "process.stdio manager is closed")
	}
	pendingGlobal, pendingPlugin := 0, 0
	for k, n := range m.pendingByInst {
		pendingGlobal += n
		if k.pluginID == key.pluginID {
			pendingPlugin += n
		}
	}
	if len(m.procs)+pendingGlobal >= m.cfg.MaxGlobal {
		return 0, 0, pluginapi.NewError(pluginapi.CodeBusy, "global process.stdio subprocess quota exceeded")
	}
	if m.countProcsLocked(key.pluginID, 0, false)+pendingPlugin >= m.cfg.MaxPerPlugin {
		return 0, 0, pluginapi.NewError(pluginapi.CodeBusy, "per-plugin process.stdio subprocess quota exceeded")
	}
	m.pendingByInst[key]++
	return m.pluginEpoch[key.pluginID], m.instanceEpoch[key], nil
}

func (m *Manager) decrementPendingLocked(key instanceKey) {
	if cur := m.pendingByInst[key]; cur > 1 {
		m.pendingByInst[key] = cur - 1
		return
	}
	delete(m.pendingByInst, key)
	delete(m.instanceEpoch, key)
}

func (m *Manager) requireOwnedProc(ctx context.Context, pluginID, procID, action string) (*managedProc, error) {
	if err := capgate.ContextError(ctx); err != nil {
		return nil, err
	}
	if procID == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "process.stdio "+action+" requires procId")
	}
	if strings.TrimSpace(pluginID) == "" {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "process not accessible")
	}
	gen, _ := capgate.InstanceGenFromContext(ctx)
	m.mu.Lock()
	entry, ok := m.procs[procID]
	m.mu.Unlock()
	// 缺失、跨插件与跨代际归属返回完全一致的权限错误，绝不泄露目标 procId 是否存在或归属谁。
	if !ok || entry.proc == nil || entry.proc.pluginID != pluginID || entry.gen != gen {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "process not accessible")
	}
	return entry.proc, nil
}

// enforceCapabilitySpawnIsolation 对经 capability 网关发起 process.stdio/spawn 的外部插件强制启用宿主隔离，
// 拒绝插件自传 sandboxMode="none" 绕过自身 OS 沙箱；宿主内部直调 Spawn/SpawnWithEvents 不经此路径。
func enforceCapabilitySpawnIsolation(_ capgate.CallerIdentity, req *SpawnRequest) error {
	if strings.EqualFold(strings.TrimSpace(req.SandboxMode), SandboxModeNone) {
		return pluginapi.NewError(
			pluginapi.CodePermissionDenied,
			`external plugins cannot disable process.stdio isolation with sandboxMode "none"`,
		)
	}
	req.RequireIsolation = true
	return nil
}

func checkCallerBinaryGrant(caller capgate.CallerIdentity, binary string) ([]pluginapi.BinarySearchHint, error) {
	if !pluginapi.IsValidAllowedBinaryName(binary) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("invalid or disallowed binary name %q", binary))
	}
	for _, g := range caller.Capabilities {
		if g.Name != pluginapi.CapProcessStdio {
			continue
		}
		if slices.ContainsFunc(g.Binaries, func(a string) bool { return strings.EqualFold(a, binary) }) {
			return slices.Clone(g.SearchHints), nil
		}
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, fmt.Sprintf("binary %q is not in process.stdio allowlist", binary))
	}
	return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "capability process.stdio is not granted")
}

func runJSONAction[Req any, Res any](raw json.RawMessage, fn func(Req) (Res, error)) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		trimmed = []byte("{}")
	}
	var in Req
	if err := json.Unmarshal(trimmed, &in); err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid capability payload: "+err.Error())
	}
	res, err := fn(in)
	if err != nil {
		return nil, err
	}
	b, merr := json.Marshal(res)
	if merr != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "failed to encode capability response")
	}
	return json.RawMessage(b), nil
}
