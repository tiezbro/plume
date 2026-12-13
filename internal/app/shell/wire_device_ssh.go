// wire_device_ssh.go 装配轨道二纯契约内置插件 plume.ssh、特权宿主引擎 sshhost.Service
// 与通用原生终端视图 terminal_session，核心入口为 registerSSHContractPlugin、ensureSSHHost 与 wireDeviceTerminalNativeView。
package shell

import (
	"cmp"
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	opsssh "plume/internal/plugin/builtin/ops/ssh"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext/sshhost"
)

const sshDialogLookupTimeout = 3 * time.Second

// registerSSHContractPlugin 将 plume.ssh 纯契约内置插件注册进微内核运行时。
func registerSSHContractPlugin(rt *pluginruntime.Runtime) error {
	if rt == nil {
		return nil
	}
	manifest, run := opsssh.ContractSpec(pluginapi.Identity{
		ID:      opsssh.PluginID,
		Version: "1.0.0",
	})
	return rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{
		Manifest:  manifest,
		RunStream: run,
	})
}

// ensureSSHHost 幂等初始化主壳特权 SSH 宿主服务，并按租约 PluginID 推送审批、指标与传输实时事件。
// 使用 atomic.Pointer.CompareAndSwap 发布单例，零互斥锁、零后台惰性写竞态，且通知回调零 PluginID 硬编码。
func (a *app) ensureSSHHost(dataDir string) *sshhost.Service {
	if a == nil {
		return nil
	}
	if existing := a.sshHost.Load(); existing != nil {
		return existing
	}
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = strings.TrimSpace(a.DataDir)
	}
	if dir == "" && a.RT != nil && a.RT.Data != nil {
		dir = strings.TrimSpace(a.RT.Data.DataDir)
	}

	var svc *sshhost.Service
	var err error
	svc, err = sshhost.NewService(sshhost.ServiceOptions{
		DataDir: dir,
		OnApprovalChange: func() {
			if svc == nil || a.pluginUIMgr == nil {
				return
			}
			for _, pid := range collectSSHApprovalEventPlugins(svc) {
				a.pluginUIMgr.DispatchNativeViewEvent(pid, "", "approvals", map[string]any{
					"refresh": true,
				})
			}
		},
		OnMetricsUpdate: func(connectionID string, _ sshhost.MetricsSnapshot) {
			if svc == nil || a.pluginUIMgr == nil {
				return
			}
			ls, ok := svc.Pool().Get(connectionID)
			if !ok || ls == nil {
				return
			}
			pid := ls.Lease.Normalized().PluginID
			if pid == "" {
				return
			}
			a.pluginUIMgr.DispatchNativeViewEvent(pid, "", "metrics", map[string]any{
				"refresh": true,
			})
		},
		OnTransferUpdate: func(snap sshhost.TransferSnapshot) {
			if a.pluginUIMgr == nil {
				return
			}
			pid := snap.Lease.Normalized().PluginID
			if pid == "" {
				return
			}
			payload := map[string]any{
				"transfer": sshTransferSnapToView(snap),
			}
			if snap.State == sshhost.TransferCompleted && snap.Direction == sshhost.TransferUpload {
				payload["connectionId"] = snap.ConnectionID
				payload["sftpRefresh"] = true
			}
			a.pluginUIMgr.DispatchNativeViewEvent(pid, "", "transfer", payload)
		},
	})
	if err != nil {
		log.Printf("sshhost init warning: %v", err)
		return nil
	}
	if !a.sshHost.CompareAndSwap(nil, svc) {
		svc.Close()
		return a.sshHost.Load()
	}
	lifeCtx := context.Background()
	if a.RT != nil && a.RT.LifeCtx != nil {
		lifeCtx = a.RT.LifeCtx
	}
	svc.StartMetrics(lifeCtx)
	return svc
}

func collectSSHApprovalEventPlugins(svc *sshhost.Service) []string {
	if svc == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var ids []string
	add := func(lease sshhost.Lease) {
		pid := lease.Normalized().PluginID
		if pid == "" {
			return
		}
		if _, dup := seen[pid]; dup {
			return
		}
		seen[pid] = struct{}{}
		ids = append(ids, pid)
	}
	if gate := svc.Gate(); gate != nil {
		for _, req := range gate.Pending() {
			add(req.Lease)
		}
	}
	if pool := svc.Pool(); pool != nil {
		for _, snap := range pool.ListSnapshots() {
			add(snap.Lease)
		}
	}
	return ids
}

func sshTransferSnapToView(snap sshhost.TransferSnapshot) pluginapi.SSHTransferView {
	return pluginapi.SSHTransferView{
		TransferID:    snap.TransferID,
		ConnectionID:  snap.ConnectionID,
		Direction:     string(snap.Direction),
		RemotePath:    snap.RemotePath,
		LocalPath:     snap.LocalPath,
		BytesDone:     max(int64(0), snap.BytesDone),
		TotalBytes:    max(int64(0), snap.TotalBytes),
		State:         string(snap.State),
		Error:         snap.Error,
		UpdatedAtUnix: max(int64(0), snap.UpdatedAtUnix),
	}
}

// wireDeviceTerminalNativeView 将通用 terminal_session / terminal 宿主原生终端视图接入 pluginUIMgr。
func (a *app) wireDeviceTerminalNativeView() {
	if a == nil || a.pluginUIMgr == nil {
		return
	}
	pluginui.RegisterTerminalNativeView(a.pluginUIMgr, a.deviceTerminalSurfaceDeps())
}

// deviceTerminalSurfaceDeps 构造零 PluginID 硬编码的原生直连终端宿主回调集合。
func (a *app) deviceTerminalSurfaceDeps() pluginui.TerminalSurfaceDeps {
	return pluginui.TerminalSurfaceDeps{
		AttachTerminal: func(ctx context.Context, pluginID, connectionID string) (*pluginui.TerminalAttachment, error) {
			// AttachTerminal 由 terminal_session 后台协程触发，仅读取原子指针句柄，不碰 *state.App。
			svc := a.sshHost.Load()
			if svc == nil {
				return nil, errors.New("ssh host service unavailable")
			}
			lease := sshhost.Lease{PluginID: strings.TrimSpace(pluginID)}
			if rt := a.pluginRT.Load(); rt != nil && lease.PluginID != "" {
				lease.InstanceGen = rt.InstanceGen(lease.PluginID)
			}
			att, err := svc.AttachTerminal(ctx, lease, connectionID)
			if err != nil {
				return nil, err
			}
			return &pluginui.TerminalAttachment{
				ConnectionID: att.ConnectionID,
				HostName:     att.Snapshot.Name,
				User:         att.Snapshot.User,
				Addr:         att.Snapshot.Addr,
				PTY:          att.PTY,
				Done:         att.Done,
				OnDetach:     att.OnDetach,
				Detach:       att.Detach,
			}, nil
		},
		PickLocalFile: func(pluginID string) (string, error) {
			return a.pickSSHLocalPath(pluginID, false)
		},
		PickLocalDir: func(pluginID string) (string, error) {
			return a.pickSSHLocalPath(pluginID, true)
		},
		TerminalFont: func() (string, float32) {
			a.Signals.Watch(kit.DomainSettings)
			fam := a.ResolvedCodeFont()
			if sz := a.Prefs.CodeFontSizeValue(); sz > 0 {
				return fam, sz
			}
			return fam, 13
		},
		WindowFocused: a.hasAnyWindowFocused,
		CopyText: func(text string) {
			if a.Host.WriteClipboardText != nil {
				a.Host.WriteClipboardText(text)
			}
		},
		OpenSession: func(sid string) {
			if a.sessions != nil {
				a.sessions.OpenSession(sid)
			}
		},
	}
}

// pickSSHLocalPath 由 terminal_session 后台协程触发：先经 RT.CallUI 安全读取主线程对话框句柄与标题，
// 再在 CallUI 之外弹出系统选择器并向已初始化的 sshHost 登记单次手势授权路径。
func (a *app) pickSSHLocalPath(pluginID string, directory bool) (string, error) {
	if a == nil {
		return "", errors.New("host app unavailable")
	}
	svc := a.sshHost.Load()
	if svc == nil {
		return "", errors.New("ssh host service unavailable")
	}
	var dlg func(mygo.OpenDialogOptions) ([]string, error)
	var title string
	readDialog := func() {
		if directory {
			dlg = a.Host.OpenDirDialog
			title = locales.SshSftpDownload()
			return
		}
		dlg = a.Host.OpenFileDialog
		title = locales.SshSftpUpload()
	}
	if rt := a.RT; rt != nil && rt.HasDispatch() {
		ctx, cancel := context.WithTimeout(cmp.Or(rt.LifeCtx, context.Background()), sshDialogLookupTimeout)
		defer cancel()
		if !rt.CallUI(ctx, readDialog) {
			return "", uiDispatchErr(ctx)
		}
	} else {
		readDialog()
	}
	if dlg == nil {
		if directory {
			return "", errors.New("directory dialog unavailable")
		}
		return "", errors.New("file dialog unavailable")
	}
	paths, err := dlg(mygo.OpenDialogOptions{
		Title:     title,
		Directory: directory,
	})
	if err != nil {
		return "", err
	}
	if len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
		return "", nil
	}
	picked := paths[0]
	if directory {
		if err := svc.AuthorizeLocalDir(pluginID, picked); err != nil {
			return "", err
		}
		return picked, nil
	}
	if err := svc.AuthorizeLocalFile(pluginID, picked); err != nil {
		return "", err
	}
	return picked, nil
}
