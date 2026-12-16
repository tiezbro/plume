// launch_select.go 承载外部插件启动器检查、运行目录准备与外部子进程拉起。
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

// selectLauncherFor 返回候选插件对应的外部子进程启动器。
// 内置契约插件在进程内运行（返回 nil, nil）；外部插件统一走 h.launcher，启动器缺失或不可用时返回 CodeIsolationUnavailable。
func (h *Host) selectLauncherFor(cand *trust.DiscoveredPlugin) (ProcessLauncher, *pluginapi.Error) {
	if h == nil || cand == nil {
		return nil, pluginapi.NewError(pluginapi.CodeNotFound, "plugin candidate is unavailable")
	}
	if cand.Origin == OriginBuiltin {
		return nil, nil
	}
	if h.launcher == nil || !h.launcher.Available() {
		return nil, pluginapi.NewError(pluginapi.CodeIsolationUnavailable, "plugin process launcher is unavailable")
	}
	return h.launcher, nil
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
	h.launchAttempts.Add(1)
	child, err := launcher.Launch(startCtx, img, LaunchPolicy{
		PluginID:       p.id,
		Generation:     img.Generation,
		Runtime:        img.Runtime,
		TempDir:        childTmp,
		PluginDataDir:  pluginDataDir,
		NodeBinaryPath: nodeBinPath,
		Locale:         h.CurrentLocale(),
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
