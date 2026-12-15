// launch_select.go 承载外部插件单点启动器分流选择（系统沙箱 vs 受信任直跑）、运行目录准备与外部子进程拉起。
package pluginhost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/transport"
	"plume/internal/plugin/host/trust"
)

func effectiveCandidateExecution(cand *trust.DiscoveredPlugin) pluginapi.ExecutionMode {
	if cand == nil {
		return ""
	}
	if cand.Execution != "" {
		return cand.Execution
	}
	return cand.Manifest.EffectiveExecution()
}

// selectLauncherFor 根据候选插件已核验的执行模式与直跑授权状态返回唯一合法启动器。
// 内置契约插件在进程内运行（返回 nil, nil）；声明 ExecutionDirect 且 DirectAuthorized==true 时返回 directLauncher，
// 声明 ExecutionDirect 但未获直跑授权时严格 fail-closed 返回 CodeUntrusted（绝不静默降级至沙箱）；
// 沙箱模式返回 launcher；目标启动器缺失或不可用时返回 CodeIsolationUnavailable。
func (h *Host) selectLauncherFor(cand *trust.DiscoveredPlugin) (SandboxLauncher, *pluginapi.Error) {
	if h == nil || cand == nil {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "plugin candidate is unavailable")
	}
	if cand.Origin == OriginBuiltin {
		return nil, nil
	}
	execMode := effectiveCandidateExecution(cand)
	switch execMode {
	case pluginapi.ExecutionDirect:
		if !cand.DirectAuthorized {
			// 因为声明直跑但未获官方签名或本地完整指纹批准的插件绝不可静默降级为沙箱，所以直接拒绝。
			return nil, pluginapi.NewError(pluginapi.CodeUntrusted, "direct execution is not authorized")
		}
		if h.directLauncher == nil || !h.directLauncher.Available() {
			return nil, pluginapi.NewError(pluginapi.CodeIsolationUnavailable, "trusted direct launcher is unavailable")
		}
		return h.directLauncher, nil
	case pluginapi.ExecutionSandbox:
		if h.launcher == nil || !h.launcher.Available() {
			return nil, pluginapi.NewError(pluginapi.CodeIsolationUnavailable, "OS isolation backend is unavailable")
		}
		return h.launcher, nil
	default:
		return nil, pluginapi.NewError(pluginapi.CodeInvalidManifest, fmt.Sprintf("unsupported execution mode %q", execMode))
	}
}

// launcherAvailableFor 报告当前宿主是否具备运行候选插件 cand 所需的合法启动通道。
func (h *Host) launcherAvailableFor(cand *trust.DiscoveredPlugin) bool {
	if h == nil || cand == nil {
		return false
	}
	if cand.Origin == OriginBuiltin {
		return true
	}
	_, err := h.selectLauncherFor(cand)
	return err == nil
}

func (p *externalPlugin) prepareLaunchDirs(
	callerCtx, callCtx, startCtx context.Context,
	startDone chan struct{},
	isProbe bool,
) (childTmp, pluginDataDir string, perr *pluginapi.Error) {
	h := p.host
	tmpBase := filepath.Join(h.cfg.StagingDir, ".tmp")
	if err := os.MkdirAll(tmpBase, 0o700); err != nil {
		p.finishOwnedStart(startDone, isProbe, fmt.Sprintf("tmp:%s:%d", p.id, h.clock.Now().UnixNano()))
		return "", "", pluginapi.NewError(pluginapi.CodeHandlerError, fmt.Sprintf("failed to create isolated temp base dir: %v", err))
	}
	childTmp, err := os.MkdirTemp(tmpBase, "run-*")
	if err != nil {
		p.finishOwnedStart(startDone, isProbe, fmt.Sprintf("tmp:%s:%d", p.id, h.clock.Now().UnixNano()))
		return "", "", pluginapi.NewError(pluginapi.CodeHandlerError, "failed to create isolated temp dir")
	}
	if h.cfg.DataDir != "" {
		pluginDataDir = filepath.Join(h.cfg.DataDir, "plugin-data", p.id)
		if err := os.MkdirAll(pluginDataDir, 0o700); err != nil {
			_ = os.RemoveAll(childTmp)
			p.finishOwnedStart(startDone, isProbe, fmt.Sprintf("datadir:%s:%d", p.id, h.clock.Now().UnixNano()))
			return "", "", pluginapi.NewError(pluginapi.CodeHandlerError, fmt.Sprintf("failed to create plugin data dir: %v", err))
		}
	}
	if errors.Is(callerCtx.Err(), context.Canceled) {
		_ = os.RemoveAll(childTmp)
		p.finishOwnedStart(startDone, isProbe, "")
		return "", "", pluginapi.NewError(pluginapi.CodeCancelled, "request cancelled before launch")
	}
	if h.closed.Load() || startCtx.Err() != nil {
		_ = os.RemoveAll(childTmp)
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			p.finishOwnedStart(startDone, isProbe, fmt.Sprintf("dl:%s:%d", p.id, h.clock.Now().UnixNano()))
			return "", "", pluginapi.NewError(pluginapi.CodeDeadlineExceeded, "startup deadline exceeded")
		}
		p.finishOwnedStart(startDone, isProbe, "")
		return "", "", pluginapi.NewError(pluginapi.CodeProcessExited, "plugin startup aborted")
	}
	return childTmp, pluginDataDir, nil
}

func (p *externalPlugin) launchExternalProcess(
	callerCtx, callCtx, startCtx context.Context,
	snap trust.DiscoveredPlugin,
	img VerifiedImage,
	childTmp, pluginDataDir, nodeBinPath string,
	startDone chan struct{},
	isProbe bool,
) (Child, *pluginapi.Error) {
	h := p.host
	launcher, selErr := h.selectLauncherFor(&snap)
	if selErr != nil {
		_ = os.RemoveAll(childTmp)
		p.finishOwnedStart(startDone, isProbe, "")
		return nil, selErr
	}
	memMB := pluginapi.DefaultMemoryMB
	if snap.Manifest.Limits != nil && snap.Manifest.Limits.MaxMemoryMB > 0 {
		memMB = snap.Manifest.Limits.MaxMemoryMB
		if memMB > pluginapi.MaxMemoryMB {
			memMB = pluginapi.MaxMemoryMB
		}
	}

	h.launchAttempts.Add(1)
	child, err := launcher.Launch(startCtx, img, LaunchPolicy{
		PluginID:       p.id,
		Generation:     img.Generation,
		Runtime:        img.Runtime,
		TempDir:        childTmp,
		PluginDataDir:  pluginDataDir,
		NodeBinaryPath: nodeBinPath,
		Locale:         h.CurrentLocale(),
		MaxMemoryBytes: int64(memMB) * 1024 * 1024,
		MaxOpenFiles:   128,
		AllowNetwork:   false,
		AllowSubprocs:  false,
	})
	if err == nil {
		return child, nil
	}
	_ = os.RemoveAll(childTmp)
	if errors.Is(callerCtx.Err(), context.Canceled) {
		p.finishOwnedStart(startDone, isProbe, "")
		return nil, pluginapi.NewError(pluginapi.CodeCancelled, "launch cancelled by caller")
	}
	if h.closed.Load() {
		p.finishOwnedStart(startDone, isProbe, "")
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "host closed during launch")
	}
	if startCtx.Err() != nil && callCtx.Err() == nil {
		p.finishOwnedStart(startDone, isProbe, "")
		return nil, pluginapi.NewError(pluginapi.CodeProcessExited, "plugin startup aborted")
	}
	perr := transport.ToHostPluginErr(err, pluginapi.CodeIsolationUnavailable)
	if perr.Code == pluginapi.CodeIsolationUnavailable || perr.Code == pluginapi.CodeUntrusted || perr.Code == pluginapi.CodeInvalidManifest {
		p.finishOwnedStart(startDone, isProbe, "")
		return nil, perr
	}
	p.finishOwnedStart(startDone, isProbe, fmt.Sprintf("launch:%s:%d", p.id, h.clock.Now().UnixNano()))
	return nil, perr
}
