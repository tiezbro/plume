// 进程内内置契约插件的 InMemoryTransport（双 io.Pipe）、规格校验注册与 Refresh 合并。
package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/trust"
)

// InProcessPluginSpec 描述在宿主进程内经 InMemoryTransport（双 io.Pipe）运行的内置契约插件规格。
type InProcessPluginSpec struct {
	Manifest  pluginapi.Manifest
	RunStream func(ctx context.Context, in io.Reader, out io.Writer) error
}

type builtinSpecRecord struct {
	spec     InProcessPluginSpec
	template trust.DiscoveredPlugin
}

type emptyReadCloser struct{}

func (emptyReadCloser) Read(_ []byte) (int, error) { return 0, io.EOF }
func (emptyReadCloser) Close() error               { return nil }

// inProcChild 通过双 io.Pipe 在进程内适配 transport.Child，复用宿主完整 v2 协议与关闭等待机制。
type inProcChild struct {
	stdin    *io.PipeWriter
	stdout   *io.PipeReader
	stderr   io.ReadCloser
	childIn  *io.PipeReader
	childOut *io.PipeWriter
	cancel   context.CancelFunc
	killOnce sync.Once
	done     chan struct{}
	waitErr  error
}

func startInProcChild(
	parentCtx context.Context,
	runStream func(ctx context.Context, in io.Reader, out io.Writer) error,
) *inProcChild {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	runCtx, cancel := context.WithCancel(parentCtx)
	childIn, hostStdin := io.Pipe()
	hostStdout, childOut := io.Pipe()

	c := &inProcChild{
		stdin:    hostStdin,
		stdout:   hostStdout,
		stderr:   emptyReadCloser{},
		childIn:  childIn,
		childOut: childOut,
		cancel:   cancel,
		done:     make(chan struct{}),
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				c.waitErr = fmt.Errorf("in-process plugin panic: %v", r)
			}
			// 因为宿主读循环可能正阻塞在 stdout.Read，所以必须在关闭 done 前先关闭双端管道以触发 EOF。
			_ = childOut.Close()
			_ = childIn.Close()
			cancel()
			close(c.done)
		}()
		c.waitErr = runStream(runCtx, childIn, childOut)
	}()
	return c
}

func (c *inProcChild) PID() int              { return 0 }
func (c *inProcChild) Stdin() io.WriteCloser { return c.stdin }
func (c *inProcChild) Stdout() io.ReadCloser { return c.stdout }
func (c *inProcChild) Stderr() io.ReadCloser { return c.stderr }
func (c *inProcChild) Wait() error {
	<-c.done
	return c.waitErr
}
func (c *inProcChild) Kill() error {
	c.killOnce.Do(func() {
		c.cancel()
		// 幂等关闭双端管道，确保阻塞在 Read/Write 的 RunStream 协程能立即退出。
		_ = c.stdin.Close()
		_ = c.childIn.Close()
		_ = c.childOut.Close()
		_ = c.stdout.Close()
	})
	return nil
}

// RegisterInProcessPlugin 将编译期内置契约插件登记至不可变 builtinSpecs 表，并立即合入宿主目录。
// 后续任意次 Refresh() 都会持久合并该表且恒优先遮蔽同名磁盘插件。
func (h *Host) RegisterInProcessPlugin(spec InProcessPluginSpec) error {
	if h == nil || h.closed.Load() {
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	manifest, tmpl, err := validateAndBuildInProcessTemplate(h.cfg.HostAPI, spec)
	if err != nil {
		return err
	}
	id := manifest.ID

	h.mu.RLock()
	if h.closed.Load() {
		h.mu.RUnlock()
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	_, alreadyExternal := h.externals[id]
	_, alreadyBuiltin := h.builtinSpecs[id]
	h.mu.RUnlock()
	if alreadyBuiltin {
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("in-process plugin %q is already registered", id))
	}

	// 因为 InitialEnabledFn 属于外部回调，所以必须在释放全部宿主锁后查询，避免重入或锁序冲突。
	initDisabled := false
	if !alreadyExternal && h.cfg.InitialEnabledFn != nil {
		initDisabled = !h.cfg.InitialEnabledFn(id)
	}

	rec := &builtinSpecRecord{
		spec: InProcessPluginSpec{
			Manifest:  manifest,
			RunStream: spec.RunStream,
		},
		template: tmpl,
	}

	var (
		toCancels   []context.CancelFunc
		toForceKill []*runningInstance
	)

	h.mu.Lock()
	if h.closed.Load() {
		h.mu.Unlock()
		return pluginapi.NewError(pluginapi.CodeProcessExited, "host is closed")
	}
	if _, dup := h.builtinSpecs[id]; dup {
		h.mu.Unlock()
		return pluginapi.NewError(pluginapi.CodeInvalidArgument, fmt.Sprintf("in-process plugin %q is already registered", id))
	}
	h.builtinSpecs[id] = rec

	cand := cloneDiscoveredPlugin(rec.template)
	if existing, ok := h.externals[id]; ok {
		existing.mu.Lock()
		if existing.current != nil && existing.current.Origin != OriginBuiltin {
			cand.Shadows = appendShadow(cand.Shadows, existing.current)
		}
		collectAndClearRunningLocked(existing, &toCancels, &toForceKill)
		existing.current = cand
		existing.stagedImage = nil
		existing.lastStartErr = nil
		existing.hasDynamicTools = false
		existing.dynamicTools = nil
		existing.tools, existing.toolAliases = toolMapsFromCand(cand)
		existing.events = eventMap(cand)
		existing.state = existing.idleFallbackStateLocked()
		existing.mu.Unlock()
	} else {
		tools, aliases := toolMapsFromCand(cand)
		ep := &externalPlugin{
			id:           id,
			host:         h,
			userDisabled: initDisabled,
			current:      cand,
			tools:        tools,
			toolAliases:  aliases,
			events:       eventMap(cand),
			breaker:      newCircuitBreaker(h.cfg.CircuitWindow, h.cfg.CircuitOpenDuration, h.cfg.CircuitThreshold),
		}
		ep.state = ep.idleFallbackStateLocked()
		h.externals[id] = ep
	}

	h.rebuildCatalogLocked()
	h.mu.Unlock()

	if len(toCancels) > 0 || len(toForceKill) > 0 {
		h.stopInstances(toCancels, nil, toForceKill)
		h.reconcileStewardAfterRefresh()
	}
	h.notifyCatalogChanged()
	return nil
}

func validateAndBuildInProcessTemplate(
	hostAPI pluginapi.VersionRange,
	spec InProcessPluginSpec,
) (pluginapi.Manifest, trust.DiscoveredPlugin, error) {
	if spec.RunStream == nil {
		return pluginapi.Manifest{}, trust.DiscoveredPlugin{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "in-process plugin RunStream is required")
	}

	m := cloneManifest(spec.Manifest)
	if m.Runtime == "" {
		m.Runtime = pluginapi.RuntimeNativeBin
	}
	if m.ManifestVersion != pluginapi.ManifestVersion {
		return pluginapi.Manifest{}, trust.DiscoveredPlugin{}, pluginapi.NewError(pluginapi.CodeInvalidManifest, "manifestVersion must be 2")
	}
	if !pluginapi.ValidRuntimeKind(m.Runtime) {
		return pluginapi.Manifest{}, trust.DiscoveredPlugin{}, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("unsupported runtime %q", m.Runtime))
	}
	if err := (pluginapi.Identity{ID: m.ID, Version: m.Version, API: m.API}).Validate(); err != nil {
		return pluginapi.Manifest{}, trust.DiscoveredPlugin{}, err
	}
	if _, err := pluginapi.Negotiate(hostAPI, m.API); err != nil {
		return pluginapi.Manifest{}, trust.DiscoveredPlugin{}, err
	}

	// 内置契约插件彻底零 HTML 静态 UI 资产；若清单声明 uiAssets 或任意槽位声明静态 HTML entry/presentation，一律拒载。
	if len(m.UIAssets) > 0 {
		return pluginapi.Manifest{}, trust.DiscoveredPlugin{}, pluginapi.NewError(pluginapi.CodeInvalidManifest, "builtin in-process plugin must not declare static uiAssets")
	}
	for _, s := range m.UISlots {
		if s.Entry != "" || s.Presentation == pluginapi.PresentationHTML {
			return pluginapi.Manifest{}, trust.DiscoveredPlugin{}, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("builtin uiSlot %q must not declare static HTML entry or presentation", s.ID))
		}
	}

	// 因为内置契约插件合法占用 plume.* 且无需磁盘 Artifacts，所以用占位外域 ID 与占位产物复用 pluginapi.Manifest.Validate 的全部 v2.2 语义校验。
	valManifest := m
	if pluginapi.IsBuiltinNamespace(valManifest.ID) {
		valManifest.ID = "b." + strings.TrimPrefix(valManifest.ID, "plume.")
	}
	valManifest.Runtime = pluginapi.RuntimeNativeBin
	valManifest.Artifacts = map[string]pluginapi.Artifact{
		"linux-amd64": {
			Path:   "bin/linux-amd64/plugin",
			SHA256: strings.Repeat("0", 64),
			Size:   1,
		},
	}
	if err := valManifest.Validate(); err != nil {
		return pluginapi.Manifest{}, trust.DiscoveredPlugin{}, err
	}

	rawManifest, err := json.Marshal(m)
	if err != nil {
		return pluginapi.Manifest{}, trust.DiscoveredPlugin{}, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("marshal builtin manifest: %v", err))
	}
	sum := sha256.Sum256(rawManifest)
	manifestSHA := hex.EncodeToString(sum[:])

	tmpl := trust.DiscoveredPlugin{
		DirName:        m.ID,
		DirPath:        "",
		Origin:         OriginBuiltin,
		ID:             m.ID,
		Manifest:       m,
		ManifestSHA256: manifestSHA,
		Generation:     "builtin:" + manifestSHA,
	}
	return m, tmpl, nil
}

// mergeDiscoveredWithBuiltins 将磁盘候选与不可变 builtinSpecs 合并：同 ID 内置恒优先并保留被遮蔽磁盘来源记录。
func mergeDiscoveredWithBuiltins(
	disk []*trust.DiscoveredPlugin,
	builtins map[string]*builtinSpecRecord,
) []*trust.DiscoveredPlugin {
	if len(builtins) == 0 {
		return disk
	}
	byID := make(map[string]*trust.DiscoveredPlugin, len(disk)+len(builtins))
	for id, rec := range builtins {
		if rec == nil {
			continue
		}
		byID[id] = cloneDiscoveredPlugin(rec.template)
	}
	for _, cand := range disk {
		if cand == nil {
			continue
		}
		if existing, shadowed := byID[cand.ID]; shadowed {
			existing.Shadows = appendShadow(existing.Shadows, cand)
			continue
		}
		byID[cand.ID] = cand
	}
	out := make([]*trust.DiscoveredPlugin, 0, len(byID))
	for _, cand := range byID {
		out = append(out, cand)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func appendShadow(shadows []string, cand *trust.DiscoveredPlugin) []string {
	if cand == nil {
		return shadows
	}
	if cand.DirPath != "" || cand.Origin != "" {
		shadows = append(shadows, string(cand.Origin)+":"+cand.DirPath)
	}
	if len(cand.Shadows) > 0 {
		shadows = append(shadows, cand.Shadows...)
	}
	return shadows
}

func cloneDiscoveredPlugin(src trust.DiscoveredPlugin) *trust.DiscoveredPlugin {
	cp := src
	cp.Shadows = slices.Clone(src.Shadows)
	cp.Manifest = cloneManifest(src.Manifest)
	return &cp
}

func cloneManifest(m pluginapi.Manifest) pluginapi.Manifest {
	cp := m
	if len(m.Artifacts) > 0 {
		cp.Artifacts = make(map[string]pluginapi.Artifact, len(m.Artifacts))
		for k, v := range m.Artifacts {
			cp.Artifacts[k] = v
		}
	} else {
		cp.Artifacts = nil
	}
	cp.UIAssets = cloneAssetDigests(m.UIAssets)
	cp.Inject = slices.Clone(m.Inject)
	cp.Provides = slices.Clone(m.Provides)
	cp.Tools = cloneToolDefs(m.Tools)
	cp.Events = slices.Clone(m.Events)
	cp.Interceptors = slices.Clone(m.Interceptors)
	cp.Commands = slices.Clone(m.Commands)
	cp.Resources = slices.Clone(m.Resources)
	cp.Engines = cloneEngineDecls(m.Engines)
	cp.Capabilities = cloneCapabilityGrants(m.Capabilities)
	cp.UISlots = cloneUISlots(m.UISlots)
	if m.Limits != nil {
		lim := *m.Limits
		cp.Limits = &lim
	}
	return cp
}
