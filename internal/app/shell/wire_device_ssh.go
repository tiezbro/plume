// wire_device_ssh.go 装配轨道二纯契约内置插件 plume.ssh、特权宿主引擎 sshhost.Service、
// I32 宿主定向实时事件投递以及 SSH 原生主页/侧栏入口（V19/V20）与受管直连终端视图。
package shell

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	chattranscript "plume/internal/app/chat/transcript"
	"plume/internal/app/shell/pluginui"
	"plume/internal/app/state"
	viewsssh "plume/internal/app/state/extensions/views/ops/ssh"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	"plume/internal/infra/redact"
	opsssh "plume/internal/plugin/builtin/ops/ssh"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext/sshhost"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

const sshAssistantPaneID = "ssh-ops-assistant"

// registerSSHContractPlugin 将 plume.ssh 纯契约内置插件注册进微内核运行时。
func registerSSHContractPlugin(rt *pluginruntime.Runtime) error {
	if rt == nil {
		return nil
	}
	manifest, run := opsssh.ContractSpec(pluginapi.Identity{ID: opsssh.PluginID, Version: "1.0.0"})
	return rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: manifest, RunStream: run})
}

// ensureSSHHost 幂等初始化主壳特权 SSH 宿主服务，并按租约向活跃挂载的原生视图定向投递审批、指标与传输实时事件（I32）。
// 使用 atomic.Pointer.CompareAndSwap 发布单例，零互斥锁、零后台惰性写竞态，未挂载时绝不缓存待执行指令。
func (a *app) ensureSSHHost(dataDir string) *sshhost.Service {
	if a == nil {
		return nil
	}
	if existing := a.sshHost.Load(); existing != nil {
		return existing
	}
	dir := cmp.Or(strings.TrimSpace(dataDir), resolveAppDataDir(&a.App))

	var svc *sshhost.Service
	var err error
	svc, err = sshhost.NewService(sshhost.ServiceOptions{
		DataDir: dir,
		OnApprovalChange: func() {
			if svc == nil {
				return
			}
			leases := collectSSHApprovalEventLeases(svc)
			if len(leases) == 0 {
				// 最后一个待批命令消解且当前无活跃连接时，仍须向已挂载页面下发清空事件以消除残留审批横幅。
				a.dispatchSSHHostEvent(sshhost.Lease{PluginID: opsssh.PluginID}, "approvals", map[string]any{
					"approvals": []pluginapi.SSHApprovalView{},
					"refresh":   true,
				})
				return
			}
			for _, lease := range leases {
				a.dispatchSSHHostEvent(lease, "approvals", map[string]any{
					"refresh": true,
				})
			}
		},
		OnMetricsUpdate: func(connectionID string, snap sshhost.MetricsSnapshot) {
			if svc == nil {
				return
			}
			ls, ok := svc.Pool().Get(connectionID)
			if !ok || ls == nil {
				return
			}
			a.dispatchSSHHostEvent(ls.Lease, "metrics", map[string]any{
				"connectionId": connectionID,
				"metrics":      sshMetricsSnapToView(snap),
			})
		},
		OnTransferUpdate: func(snap sshhost.TransferSnapshot) {
			payload := map[string]any{
				"transfer": sshTransferSnapToView(snap),
			}
			if snap.State == sshhost.TransferCompleted && snap.Direction == sshhost.TransferUpload {
				payload["connectionId"] = snap.ConnectionID
				payload["sftpRefresh"] = true
			}
			a.dispatchSSHHostEvent(snap.Lease, "transfer", payload)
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
	svc.StartMetrics(a.sshLifeCtx())
	return svc
}

// dispatchSSHHostEvent 将 SSH 宿主实时事件定向投递到匹配当前租约与实例代际的活跃原生页表面；
// 未挂载或实例已换代时直接丢弃，严禁广播或离线缓存待执行指令。
func (a *app) dispatchSSHHostEvent(lease sshhost.Lease, event string, payload any) {
	if a == nil {
		return
	}
	mgr := a.pluginUIMgr
	norm := lease.Normalized()
	pid := norm.PluginID
	if mgr == nil || pid == "" {
		return
	}
	if norm.InstanceGen > 0 {
		if rt := a.pluginRT.Load(); rt != nil && rt.InstanceGen(pid) != norm.InstanceGen {
			return
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	wantGenTag := ""
	if norm.InstanceGen > 0 {
		wantGenTag = fmt.Sprintf("inst:%s:%d", pid, norm.InstanceGen)
	}
	for _, surf := range mgr.ActiveNativeSurfaces(pid) {
		if surf.Slot != pluginapi.UISlotPage {
			continue
		}
		if wantGenTag != "" && surf.InstanceGeneration != "" && surf.InstanceGeneration != wantGenTag {
			continue
		}
		mgr.DispatchHostNativeViewEvent(surf.SurfaceID, surf.SlotID, event, raw)
	}
}

func collectSSHApprovalEventLeases(svc *sshhost.Service) []sshhost.Lease {
	if svc == nil {
		return nil
	}
	type leaseKey struct {
		pluginID    string
		instanceGen uint64
	}
	seen := make(map[leaseKey]struct{})
	var leases []sshhost.Lease
	add := func(lease sshhost.Lease) {
		norm := lease.Normalized()
		if norm.PluginID == "" {
			return
		}
		k := leaseKey{pluginID: norm.PluginID, instanceGen: norm.InstanceGen}
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		leases = append(leases, norm)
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
	return leases
}

func sshMetricsSnapToView(snap sshhost.MetricsSnapshot) pluginapi.SSHMetricsSnapshot {
	return pluginapi.SSHMetricsSnapshot{
		CPUPercent:     snap.CPUPercent,
		MemUsedBytes:   snap.MemUsedBytes,
		MemTotalBytes:  snap.MemTotalBytes,
		DiskUsedBytes:  snap.DiskUsedBytes,
		DiskTotalBytes: snap.DiskTotalBytes,
		NetRxBps:       snap.NetRxBps,
		NetTxBps:       snap.NetTxBps,
		UpdatedAt:      snap.UpdatedAt,
		Err:            snap.Err,
	}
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

// registerSSHNativeViews 向 pluginui.Manager 注册 SSH 独立页（V19）与 SSH 主机侧栏（V20）静态原生视图入口。
func (a *app) registerSSHNativeViews(mgr *pluginui.Manager) error {
	if a == nil || mgr == nil {
		return pluginui.ErrManagerClosed
	}
	return errors.Join(
		mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: opsssh.PluginID, Slot: pluginapi.UISlotPage, SlotID: opsssh.RailPageID}, func(v pluginsurface.View) {
			viewsssh.BuildPage(v, a.sshNativeDeps(mgr, v))
		}),
		mgr.RegisterNativeView(pluginui.NativeViewKey{PluginID: opsssh.PluginID, Slot: pluginapi.UISlotPageSidebar, SlotID: opsssh.SidebarSlotID}, viewsssh.BuildSidebar),
	)
}

func (a *app) sshNativeDeps(mgr *pluginui.Manager, v pluginsurface.View) viewsssh.Deps {
	pluginID := cmp.Or(strings.TrimSpace(v.PluginID), opsssh.PluginID)
	pageCtx := ui.Current()
	// activeTerms 与 assistantPane 均由当前挂载页在 UI 主线程独占访问，卸载时随 OnCleanup 自动回收。
	activeTerms := map[string]*terminal.Terminal{}
	assistantPane := chattranscript.NewChildPane(&a.chat.transcript)
	ui.OnCleanup(func() {
		clear(activeTerms)
		assistantPane.ReleaseAll()
	})
	return viewsssh.Deps{
		BuildTerminal: func(connectionID string) {
			a.buildSSHNativeTerminal(mgr, v, pluginID, connectionID, activeTerms)
		},
		BuildAssistant: func(headerSlot, emptySlot func()) {
			sid := a.ensureSSHAssistantSession()
			if sid == "" {
				return
			}
			assistantPane.Build(&a.App, chattranscript.ChildPaneOptions{
				PaneID:         sshAssistantPaneID,
				SessionID:      sid,
				Popout:         v.Popout,
				Placeholder:    locales.SshAssistantPlaceholder(),
				HeaderSlot:     headerSlot,
				EmptySlot:      emptySlot,
				ClaimApprovals: true,
			})
		},
		CaptureTerminalTail: func(connectionID string, maxLines int) string {
			return a.captureSSHTerminalTailRedacted(activeTerms[strings.TrimSpace(connectionID)], maxLines)
		},
		SendAssistantPrompt: func(text string) bool {
			return a.sendSSHAssistantPrompt(assistantPane, text)
		},
		PickLocalPath: func(directory bool, done func(string, error)) {
			a.pickSSHLocalPathAsyncWithCtx(pageCtx, pluginID, directory, done)
		},
		CopyText: func(text string) error {
			if a.Host.WriteClipboardText == nil {
				return errors.New("clipboard writer unavailable")
			}
			a.Host.WriteClipboardText(text)
			return nil
		},
	}
}

// buildSSHNativeTerminal 在视图容器内绑定受管直连 SSH 终端。
// 显隐切换与控件卸载仅关闭本地管道读端以保活唯一 PTY 读泵；仅在连接断开或租约撤销时释放托管读泵。
func (a *app) buildSSHNativeTerminal(mgr *pluginui.Manager, v pluginsurface.View, pluginID, connectionID string, activeTerms map[string]*terminal.Terminal) {
	c := ui.Current()
	r := theme.Reader()
	termSig := ui.NewSignal[*terminal.Terminal](nil)
	errSig := ui.NewSignal[string]("")

	var (
		att         *sshhost.TerminalAttachment
		term        *terminal.Terminal
		unsubDetach func()
		attachGen   uint64
		unmounted   bool
	)

	isShown := func() bool {
		return v.Shown == nil || v.Shown.Peek()
	}

	detachLocal := func(notify bool) {
		attachGen++
		curAtt, curTerm, curUnsub := att, term, unsubDetach
		att, term, unsubDetach = nil, nil, nil
		if curTerm != nil && activeTerms[connectionID] == curTerm {
			delete(activeTerms, connectionID)
		}
		if curUnsub != nil {
			curUnsub()
		}
		if curTerm != nil {
			// 仅关闭本地中继管道读端，绝不关闭底层 SSH PTY。
			_ = curTerm.Close()
		}
		if curAtt != nil && curAtt.Detach != nil {
			curAtt.Detach()
		}
		if notify && !unmounted {
			termSig.Set(nil)
			errSig.Set("")
		}
	}

	attach := func() {
		if unmounted || !isShown() || strings.TrimSpace(connectionID) == "" || term != nil {
			return
		}
		detachLocal(false)
		attachGen++
		gen := attachGen

		svc := a.sshHost.Load()
		if svc == nil {
			errSig.Set("ssh host service unavailable")
			return
		}
		rt := a.pluginRT.Load()
		appRT := a.RT
		lifeCtx := a.sshLifeCtx()
		th := buildSSHTerminalTheme(r)
		font := a.sshTerminalFont()

		go func() {
			lease := sshhost.Lease{PluginID: pluginID}
			if rt != nil {
				lease.InstanceGen = rt.InstanceGen(pluginID)
			}
			nextAtt, err := svc.AttachTerminal(lifeCtx, lease, connectionID)
			postToUI(c, appRT, false, func() {
				if unmounted || attachGen != gen || !isShown() {
					if nextAtt != nil && nextAtt.Detach != nil {
						nextAtt.Detach()
					}
					return
				}
				if err != nil || nextAtt == nil || nextAtt.PTY == nil {
					if nextAtt != nil && nextAtt.Detach != nil {
						nextAtt.Detach()
					}
					if err != nil {
						errSig.Set(err.Error())
					}
					return
				}
				onRemoteDetach := func() {
					postToUI(c, appRT, false, func() {
						if !unmounted && att == nextAtt {
							detachLocal(true)
							mgr.ReleaseTerminalRelay(pluginID, connectionID)
						}
					})
				}
				relayConn := mgr.BorrowTerminalRelay(pluginID, connectionID, nextAtt.PTY)
				nextTerm, termErr := terminal.New(terminal.Options{
					Conn:          relayConn,
					Font:          font,
					Theme:         th,
					DarkTheme:     th,
					Padding:       terminal.Padding{X: 8, Y: 6},
					PaddingColor:  terminal.PaddingExtend,
					NoExitMessage: true,
					OnExit:        func(_ int) { onRemoteDetach() },
				})
				if termErr != nil {
					if relayConn != nil {
						// 显式关闭借出的管道读端，避免 runPTYRelay 向无消费读端的管道阻塞或泄漏。
						_ = relayConn.Close()
					}
					if nextAtt.Detach != nil {
						nextAtt.Detach()
					}
					errSig.Set(termErr.Error())
					return
				}
				att = nextAtt
				term = nextTerm
				activeTerms[connectionID] = nextTerm
				unsubDetach = nextAtt.OnDetach(onRemoteDetach)
				errSig.Set("")
				termSig.Set(nextTerm)
			})
		}()
	}

	if isShown() {
		attach()
	}
	if v.Shown != nil {
		ui.Watch(v.Shown.Get, func(shown, _ bool) {
			if shown {
				attach()
				return
			}
			detachLocal(true)
		})
	}
	ui.OnCleanup(func() {
		unmounted = true
		detachLocal(false)
	})

	ui.DynamicOn(func() string {
		return fmt.Sprintf("%p\x00%s", termSig.Get(), errSig.Get())
	}, func(_ string) {
		if msg := errSig.Peek(); msg != "" {
			ui.Text(msg).Key("ssh-term-err-"+connectionID).Style(
				s.Padding(theme.Space12),
				s.FontSize(theme.FontCaption),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
			)
			return
		}
		if curTerm := termSig.Peek(); curTerm != nil {
			terminal.View(curTerm).Key("ssh-term-native-"+connectionID).Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0),
			)
		}
	})
}

func (a *app) sshLifeCtx() context.Context {
	if a != nil && a.RT != nil && a.RT.LifeCtx != nil {
		return a.RT.LifeCtx
	}
	return context.Background()
}

// ensureSSHAssistantSession 惰性创建或复用 plume.ssh 专属独立 AI 运维助手隐藏会话（Owner="plume.ssh"，绝不进主侧栏）。
func (a *app) ensureSSHAssistantSession() string {
	if a == nil {
		return ""
	}
	for _, sess := range a.Sessions {
		if sess.Owner == opsssh.AssistantOwnerID {
			a.ensureSSHAssistantView(sess.ID)
			return sess.ID
		}
	}
	modelID := ""
	if m, ok := a.ActiveModel(); ok {
		modelID = m.Id
	}
	var created session.Summary
	if a.RT != nil && a.RT.Data != nil && a.RT.Data.Store != nil {
		if sum, err := a.RT.Data.Store.CreateWithOptions(a.sshLifeCtx(), session.CreateOptions{
			Owner: opsssh.AssistantOwnerID,
			Model: modelID,
			Title: "SSH Ops Assistant",
		}); err == nil {
			created = sum
		}
	}
	if created.ID == "" {
		now := time.Now().UnixMilli()
		created = session.Summary{
			ID:        fmt.Sprintf("ssh-ops-%d", now),
			Owner:     opsssh.AssistantOwnerID,
			Model:     modelID,
			Title:     "SSH Ops Assistant",
			CreatedAt: now,
			UpdatedAt: now,
		}
	}
	a.Sessions = append(a.Sessions, created)
	a.ensureSSHAssistantView(created.ID)
	return created.ID
}

func (a *app) ensureSSHAssistantView(sid string) *state.SessionView {
	if a == nil || sid == "" {
		return nil
	}
	if a.Views == nil {
		a.Views = map[string]*state.SessionView{}
	}
	if v := a.Views[sid]; v != nil {
		return v
	}
	v := &state.SessionView{Id: sid}
	a.Views[sid] = v
	return v
}

// captureSSHTerminalTailRedacted 采集当前活跃终端末 maxLines 行文本，并依次执行 SSH 主机密文库与通用凭据脱敏。
func (a *app) captureSSHTerminalTailRedacted(term *terminal.Terminal, maxLines int) string {
	if term == nil {
		return ""
	}
	raw := strings.ReplaceAll(term.Text(), "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	excerpt := strings.TrimSpace(strings.Join(lines, "\n"))
	if excerpt == "" {
		return ""
	}
	if svc := a.sshHost.Load(); svc != nil && svc.Store() != nil {
		excerpt = svc.Store().RedactHostSecrets(excerpt)
	}
	return redact.Text(excerpt)
}

func (a *app) sendSSHAssistantPrompt(cp *chattranscript.ChildPane, msgText string) bool {
	if a == nil || strings.TrimSpace(msgText) == "" {
		return false
	}
	sid := a.ensureSSHAssistantSession()
	if sid == "" {
		return false
	}
	view := a.ensureSSHAssistantView(sid)
	if a.turns != nil && view != nil {
		a.turns.SendMessageToViewWithDelivery(view, false, msgText, nil, nil, commands.DeliveryDefault, false)
	} else if cp != nil {
		if p := cp.Pane(sshAssistantPaneID); p != nil {
			p.Composer.Input = msgText
			p.Composer.PendingDraft = msgText
			p.Composer.PendingDraftSet = true
			a.Signals.Notify(kit.DomainComposer)
		}
	}
	if cp != nil {
		cp.FocusComposer(sshAssistantPaneID)
	}
	return true
}

func postToUI(c *ui.Context, rt *state.Runtime, fallbackDirect bool, fn func()) {
	if c != nil {
		c.Post(fn)
		return
	}
	if rt != nil && rt.HasDispatch() {
		rt.Dispatch(fn)
		return
	}
	if fallbackDirect {
		fn()
	}
}

func (a *app) sshTerminalFont() terminal.Font {
	fam := cmp.Or(strings.TrimSpace(a.ResolvedCodeFont()), "monospace")
	sz := a.Prefs.CodeFontSizeValue()
	if sz <= 0 {
		sz = 13
	}
	return terminal.Font{Family: fam, Size: sz, LineHeight: 1.2}
}

// buildSSHTerminalTheme 按 theme.Reader() 与连续 DarkMix 派生 16 色终端色板。
func buildSSHTerminalTheme(r ui.Reader[theme.Palette]) *terminal.Theme {
	p := r.Peek()
	mix := kit.QuantizedDarkMix(p.DarkMix)
	cyan := theme.AccentBlue.MixOklab(theme.AccentEmerald, 0.50)
	bright := func(c s.Color) s.Color { return c.MixOklab(p.Ink, theme.Lerp(0.14, 0.22, mix)) }
	return &terminal.Theme{
		Background: p.Shell,
		Foreground: p.Ink,
		Cursor:     p.Ink,
		CursorText: p.Shell,
		Selection:  p.Ink.Alpha(theme.Lerp(0.12, 0.16, mix)),
		Palette: [16]s.Color{
			p.Shell.MixOklab(p.Ink, 0.22), p.Danger, p.Ok, p.Warning,
			theme.AccentBlue, theme.AccentViolet, cyan, p.InkMuted,
			p.InkFaint, bright(p.Danger), bright(p.Ok), bright(p.Warning),
			bright(theme.AccentBlue), bright(theme.AccentViolet), bright(cyan), p.Ink,
		},
	}
}

// pickSSHLocalPathAsync 在后台协程弹出系统选择器并登记单次手势授权路径，经 RT.Dispatch 回主线程回调（严禁调 ui.Current()）。
func (a *app) pickSSHLocalPathAsync(pluginID string, directory bool, done func(string, error)) {
	a.pickSSHLocalPathAsyncWithCtx(nil, pluginID, directory, done)
}

func (a *app) pickSSHLocalPathAsyncWithCtx(c *ui.Context, pluginID string, directory bool, done func(string, error)) {
	if done == nil {
		return
	}
	if a == nil {
		done("", errors.New("host app unavailable"))
		return
	}
	svc := a.sshHost.Load()
	if svc == nil {
		done("", errors.New("ssh host service unavailable"))
		return
	}
	dlg := a.Host.OpenFileDialog
	title := locales.SshSftpUpload()
	missingErr := "file dialog unavailable"
	authPath := svc.AuthorizeLocalFile
	if directory {
		dlg = a.Host.OpenDirDialog
		title = locales.SshSftpDownload()
		missingErr = "directory dialog unavailable"
		authPath = svc.AuthorizeLocalDir
	}
	if dlg == nil {
		done("", errors.New(missingErr))
		return
	}
	appRT := a.RT
	runPick := func() {
		paths, err := dlg(mygo.OpenDialogOptions{Title: title, Directory: directory})
		if err != nil {
			postToUI(c, appRT, true, func() { done("", err) })
			return
		}
		if len(paths) == 0 || strings.TrimSpace(paths[0]) == "" {
			postToUI(c, appRT, true, func() { done("", nil) })
			return
		}
		picked := paths[0]
		if authErr := authPath(pluginID, picked); authErr != nil {
			postToUI(c, appRT, true, func() { done("", authErr) })
			return
		}
		postToUI(c, appRT, true, func() { done(picked, nil) })
	}
	if appRT != nil {
		appRT.Spawn(runPick)
	} else {
		go runPick()
	}
}
