// 进程内内置契约插件的 InMemoryTransport（双 io.Pipe）、规格校验注册、Refresh 合并与嵌入 UI 资产只读查询。
package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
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
	UIFiles   fs.FS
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
			UIFiles:   spec.UIFiles,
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

// BuiltinUIAssetsFS 返回已启用内置契约插件的只读嵌入 UI 文件系统与已核验资产清单。
// 仅当插件存在、为 OriginBuiltin、未禁用/未停用/未等待依赖且绑定了 UIFiles 时返回 ok=true。
func (h *Host) BuiltinUIAssetsFS(pluginID string) (fs.FS, []pluginapi.AssetDigest, bool) {
	if h == nil || h.closed.Load() {
		return nil, nil, false
	}
	id := strings.TrimSpace(pluginID)
	if id == "" {
		return nil, nil, false
	}

	h.mu.RLock()
	if h.closed.Load() {
		h.mu.RUnlock()
		return nil, nil, false
	}
	rec := h.builtinSpecs[id]
	ep := h.externals[id]
	if rec == nil || rec.spec.UIFiles == nil || ep == nil {
		h.mu.RUnlock()
		return nil, nil, false
	}
	ep.mu.Lock()
	cand := ep.current
	ok := cand != nil &&
		cand.Origin == OriginBuiltin &&
		!cand.Disabled() &&
		!ep.userDisabled &&
		!ep.waitingDeps
	var assets []pluginapi.AssetDigest
	if ok {
		assets = cloneAssetDigests(cand.Manifest.UIAssets)
	}
	ep.mu.Unlock()
	h.mu.RUnlock()
	if !ok {
		return nil, nil, false
	}
	return rec.spec.UIFiles, assets, true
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

	var uiDigest string
	if spec.UIFiles != nil {
		assets, digest, err := collectBuiltinUIAssets(spec.UIFiles, m.UIAssets)
		if err != nil {
			return pluginapi.Manifest{}, trust.DiscoveredPlugin{}, err
		}
		m.UIAssets = assets
		uiDigest = digest
	} else if len(m.UIAssets) > 0 {
		uiDigest = aggregateAssetDigests(m.UIAssets)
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

	gen := "builtin:" + manifestSHA
	if uiDigest != "" {
		gen += ":" + uiDigest
	}

	tmpl := trust.DiscoveredPlugin{
		DirName:        m.ID,
		DirPath:        "",
		Origin:         OriginBuiltin,
		ID:             m.ID,
		Manifest:       m,
		ManifestSHA256: manifestSHA,
		UIAssetsDigest: uiDigest,
		Generation:     gen,
	}
	return m, tmpl, nil
}

func collectBuiltinUIAssets(fsys fs.FS, declared []pluginapi.AssetDigest) ([]pluginapi.AssetDigest, string, error) {
	if len(declared) == 0 {
		return walkBuiltinUIAssets(fsys)
	}
	if len(declared) > pluginapi.MaxUIAssetsPerManifest {
		return nil, "", pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("uiAssets exceeds %d items", pluginapi.MaxUIAssetsPerManifest))
	}

	seen := make(map[string]struct{}, len(declared))
	verified := make([]pluginapi.AssetDigest, 0, len(declared))
	var totalBytes int64
	for _, asset := range declared {
		if !pluginapi.IsSafeRelativePath(asset.Path) || !strings.HasPrefix(asset.Path, "ui/") {
			return nil, "", pluginapi.NewError(pluginapi.CodeUntrusted, fmt.Sprintf("uiAsset path %q must be a safe relative path under ui/", asset.Path))
		}
		if _, dup := seen[asset.Path]; dup {
			return nil, "", pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("duplicate uiAsset path %q", asset.Path))
		}
		seen[asset.Path] = struct{}{}
		if asset.Size < 0 || asset.Size > pluginapi.MaxUIAssetsTotalBytes {
			return nil, "", pluginapi.NewError(pluginapi.CodeInvalidManifest, "uiAsset size out of bounds")
		}

		remaining := int64(pluginapi.MaxUIAssetsTotalBytes) - totalBytes
		if remaining < 0 {
			return nil, "", pluginapi.NewError(pluginapi.CodeInvalidManifest, "uiAssets total size exceeds 32 MiB limit")
		}
		actualHex, actualSize, err := hashBuiltinFSAsset(fsys, asset.Path, remaining)
		if err != nil {
			return nil, "", err
		}
		totalBytes += actualSize
		if totalBytes > pluginapi.MaxUIAssetsTotalBytes {
			return nil, "", pluginapi.NewError(pluginapi.CodeInvalidManifest, "uiAssets total size exceeds 32 MiB limit")
		}
		if asset.Size > 0 && actualSize != asset.Size {
			return nil, "", pluginapi.NewError(pluginapi.CodeUntrusted, fmt.Sprintf("uiAsset %q size mismatch", asset.Path))
		}
		if asset.SHA256 != "" && actualHex != asset.SHA256 {
			return nil, "", pluginapi.NewError(pluginapi.CodeUntrusted, fmt.Sprintf("uiAsset %q sha256 mismatch", asset.Path))
		}
		verified = append(verified, pluginapi.AssetDigest{
			Path:   asset.Path,
			SHA256: actualHex,
			Size:   actualSize,
		})
	}
	sort.Slice(verified, func(i, j int) bool { return verified[i].Path < verified[j].Path })
	return verified, aggregateAssetDigests(verified), nil
}

func walkBuiltinUIAssets(fsys fs.FS) ([]pluginapi.AssetDigest, string, error) {
	seen := make(map[string]struct{})
	var (
		verified   []pluginapi.AssetDigest
		totalBytes int64
	)
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("walk builtin ui files: %v", walkErr))
		}
		if p == "." || d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return pluginapi.NewError(pluginapi.CodeUntrusted, fmt.Sprintf("builtin ui asset %q is not a regular file", p))
		}
		if !pluginapi.IsSafeRelativePath(p) {
			return pluginapi.NewError(pluginapi.CodeUntrusted, fmt.Sprintf("builtin ui asset path %q is unsafe", p))
		}
		assetPath := p
		if !strings.HasPrefix(assetPath, "ui/") {
			assetPath = "ui/" + assetPath
		}
		if _, dup := seen[assetPath]; dup {
			return pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("duplicate builtin ui asset %q", assetPath))
		}
		seen[assetPath] = struct{}{}
		if len(verified) >= pluginapi.MaxUIAssetsPerManifest {
			return pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("uiAssets exceeds %d items", pluginapi.MaxUIAssetsPerManifest))
		}
		remaining := int64(pluginapi.MaxUIAssetsTotalBytes) - totalBytes
		if remaining < 0 {
			return pluginapi.NewError(pluginapi.CodeInvalidManifest, "uiAssets total size exceeds 32 MiB limit")
		}
		actualHex, actualSize, herr := hashFSFileBounded(fsys, p, remaining)
		if herr != nil {
			return herr
		}
		totalBytes += actualSize
		if totalBytes > pluginapi.MaxUIAssetsTotalBytes {
			return pluginapi.NewError(pluginapi.CodeInvalidManifest, "uiAssets total size exceeds 32 MiB limit")
		}
		verified = append(verified, pluginapi.AssetDigest{
			Path:   assetPath,
			SHA256: actualHex,
			Size:   actualSize,
		})
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	sort.Slice(verified, func(i, j int) bool { return verified[i].Path < verified[j].Path })
	return verified, aggregateAssetDigests(verified), nil
}

func hashBuiltinFSAsset(fsys fs.FS, assetPath string, maxBytes int64) (string, int64, error) {
	sum, size, err := hashFSFileBounded(fsys, assetPath, maxBytes)
	if err == nil {
		return sum, size, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", 0, err
	}
	trimmed := strings.TrimPrefix(assetPath, "ui/")
	if trimmed == assetPath || trimmed == "" {
		return "", 0, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("builtin ui asset %q not found", assetPath))
	}
	sum, size, err = hashFSFileBounded(fsys, trimmed, maxBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", 0, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("builtin ui asset %q not found", assetPath))
		}
		return "", 0, err
	}
	return sum, size, nil
}

func hashFSFileBounded(fsys fs.FS, rel string, maxBytes int64) (string, int64, error) {
	f, err := fsys.Open(rel)
	if err != nil {
		return "", 0, err
	}
	defer func() {
		// 只读文件系统句柄关闭失败不影响已计算的完整性摘要。
		_ = f.Close()
	}()
	fi, err := f.Stat()
	if err != nil {
		return "", 0, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("stat builtin ui asset %q: %v", rel, err))
	}
	if !fi.Mode().IsRegular() {
		return "", 0, pluginapi.NewError(pluginapi.CodeUntrusted, fmt.Sprintf("builtin ui asset %q is not a regular file", rel))
	}
	if fi.Size() < 0 || fi.Size() > maxBytes {
		return "", 0, pluginapi.NewError(pluginapi.CodeInvalidManifest, "uiAssets total size exceeds 32 MiB limit")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxBytes+1))
	if err != nil {
		return "", 0, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("read builtin ui asset %q: %v", rel, err))
	}
	if n > maxBytes {
		return "", 0, pluginapi.NewError(pluginapi.CodeInvalidManifest, "uiAssets total size exceeds 32 MiB limit")
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func aggregateAssetDigests(assets []pluginapi.AssetDigest) string {
	if len(assets) == 0 {
		return ""
	}
	sorted := cloneAssetDigests(assets)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	agg := sha256.New()
	for _, item := range sorted {
		_, _ = agg.Write([]byte(item.Path))
		_, _ = agg.Write([]byte{0})
		_, _ = agg.Write([]byte(item.SHA256))
		_, _ = agg.Write([]byte{'\n'})
	}
	return hex.EncodeToString(agg.Sum(nil))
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
