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
	"sync/atomic"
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
	opsssh "plume/internal/plugin/builtin/ops/ssh"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext/sshhost"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

const (
	sshAssistantPaneID = "ssh-ops-assistant"
	sshRailBadgeTarget = "ext:" + opsssh.PluginID + ":" + opsssh.RailPageID
)

// registerSSHContractPlugin 将 plume.ssh 纯契约内置插件注册进微内核运行时。
func registerSSHContractPlugin(rt *pluginruntime.Runtime) error {
	if rt == nil {
		return nil
	}
	manifest, run := opsssh.ContractSpec(pluginapi.Identity{ID: opsssh.PluginID, Version: "1.0.0"})
	return rt.RegisterBuiltinContractPlugin(pluginruntime.BuiltinContractSpec{Manifest: manifest, RunStream: run})
}

// ensureSSHHost 幂等初始化主壳特权 SSH 宿主服务，并按租约向活跃挂载的原生视图定向投递审批、指标、传输与断连实时事件（I32）。
// 使用 atomic.Pointer.CompareAndSwap 发布单例，零互斥锁、零后台惰性写竞态，未挂载时绝不缓存待执行指令。
func (a *app) ensureSSHHost(dataDir string) *sshhost.Service {
	if a == nil {
		return nil
	}
	if existing := a.sshHost.Load(); existing != nil {
		return existing
	}
	dir := cmp.Or(strings.TrimSpace(dataDir), resolveAppDataDir(&a.App))
	svc, err := sshhost.NewServiceWithHostEvents(dir, sshhost.HostEventSink{
		DefaultPluginID: opsssh.PluginID,
		Emit:            a.dispatchSSHHostEvent,
		OnBadgeChange: func(pending int) {
			if a.pluginUIMgr != nil {
				a.pluginUIMgr.SetSlotBadge(opsssh.PluginID, sshRailBadgeTarget, pending)
			}
		},
		OnReleaseRelay: func(pluginID, connectionID string) {
			if a.pluginUIMgr != nil {
				a.pluginUIMgr.ReleaseTerminalRelay(pluginID, connectionID)
			}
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
	norm := lease.Normalized()
	pid := norm.PluginID
	if a == nil || a.pluginUIMgr == nil || pid == "" {
		return
	}
	mgr := a.pluginUIMgr
	if norm.InstanceGen > 0 {
		if rt := a.pluginRT.Load(); rt != nil && rt.InstanceGen(pid) != norm.InstanceGen {
			return
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	wantGenTag := norm.InstanceTag()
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
	settingsRev := ui.NewSignal(uint64(0))
	var unsubSettings func()
	if v.Subscribe != nil {
		unsubSettings = v.Subscribe(func(topic string, _ json.RawMessage) {
			if topic == "terminal_session.settings_updated" {
				settingsRev.Set(settingsRev.Peek() + 1)
			}
		})
	}
	ui.OnCleanup(func() {
		if unsubSettings != nil {
			unsubSettings()
		}
		clear(activeTerms)
		assistantPane.ReleaseAll()
	})
	return viewsssh.Deps{
		BuildTerminal: func(connectionID string) {
			a.buildSSHNativeTerminal(mgr, v, pluginID, connectionID, activeTerms, settingsRev)
		},
		BuildAssistant: func(headerSlot, emptySlot, aboveComposerSlot func()) {
			sid := a.ensureSSHAssistantSession()
			if sid == "" {
				return
			}
			assistantPane.Build(&a.App, chattranscript.ChildPaneOptions{
				PaneID:            sshAssistantPaneID,
				SessionID:         sid,
				Popout:            v.Popout,
				Placeholder:       locales.SshAssistantPlaceholder(),
				HeaderSlot:        headerSlot,
				EmptySlot:         emptySlot,
				AboveComposerSlot: aboveComposerSlot,
				ClaimApprovals:    true,
			})
		},
		CaptureTerminalTail: func(connectionID string, maxLines int) string {
			curTerm := activeTerms[strings.TrimSpace(connectionID)]
			if curTerm == nil {
				return ""
			}
			var store *sshhost.Store
			if svc := a.sshHost.Load(); svc != nil {
				store = svc.Store()
			}
			return sshhost.TrimAndRedactTerminalTail(store, curTerm.Text(), maxLines)
		},
		SendAssistantPrompt: func(text string) bool {
			return a.sendSSHAssistantPrompt(assistantPane, text)
		},
		PickLocalPaths: func(opts viewsssh.LocalPathPickOptions, done func([]string, error)) {
			a.pickSSHLocalPathsAsyncWithCtx(pageCtx, pluginID, opts, done)
		},
		AuthorizeDroppedFiles: func(paths []string) ([]string, error) {
			svc, err := a.requireSSHHost()
			if err != nil {
				return nil, err
			}
			return svc.AuthorizeLocalFiles(pluginID, paths)
		},
		ExportTemplate: func(absDir string, done func(string, error)) {
			if done == nil {
				return
			}
			svc, err := a.requireSSHHost()
			if err != nil {
				done("", err)
				return
			}
			lease, appRT := a.sshLease(pluginID), a.RT
			spawnSSH(appRT, func() {
				out, exportErr := svc.ExportTemplateToAuthorizedDir(lease, absDir, "ssh-hosts-template.xlsx")
				postToUI(pageCtx, appRT, true, func() { done(out, exportErr) })
			})
		},
		PrepareBatch: func(hostIDs []string, command string) (viewsssh.BatchSnapshot, error) {
			svc, err := a.requireSSHHost()
			if err != nil {
				return viewsssh.BatchSnapshot{}, err
			}
			raw, err := svc.PrepareBatchJSON(a.sshLease(pluginID), hostIDs, command)
			if err != nil {
				return viewsssh.BatchSnapshot{}, err
			}
			var dst viewsssh.BatchSnapshot
			return dst, json.Unmarshal(raw, &dst)
		},
		ExecuteBatch: func(snap viewsssh.BatchSnapshot, done func([]viewsssh.BatchResult, error)) {
			if done == nil {
				return
			}
			svc, err := a.requireSSHHost()
			if err != nil {
				done(nil, err)
				return
			}
			rawSnap, err := json.Marshal(snap)
			if err != nil {
				done(nil, err)
				return
			}
			lease, lifeCtx, appRT := a.sshLease(pluginID), a.sshLifeCtx(), a.RT
			spawnSSH(appRT, func() {
				rawRes, execErr := svc.ExecuteBatchJSON(lifeCtx, lease, rawSnap)
				var out []viewsssh.BatchResult
				if len(rawRes) > 0 {
					_ = json.Unmarshal(rawRes, &out)
				}
				postToUI(pageCtx, appRT, true, func() { done(out, execErr) })
			})
		},
		NotifyToast: func(text string, isError bool) {
			kind := ""
			if isError {
				kind = "error"
			}
			a.PushToast(ui.Toast{Title: text, Type: kind})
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
// 显隐切换与控件卸载仅关闭本地管道读端以保活唯一 PTY 读泵；主题与字号通过 ui.Watch 增量热同步（零重建终端）。
func (a *app) buildSSHNativeTerminal(
	mgr *pluginui.Manager, v pluginsurface.View, pluginID, connectionID string,
	activeTerms map[string]*terminal.Terminal, settingsRev *ui.Signal[uint64],
) {
	c := ui.Current()
	r := theme.Reader()
	termSig := ui.NewSignal[*terminal.Terminal](nil)
	errSig := ui.NewSignal[string]("")
	fontMemo := ui.NewMemo(func() sshFontSpec {
		_ = a.Signals.Watch(kit.DomainSettings)
		_ = a.Signals.Watch(kit.DomainPlugins)
		if settingsRev != nil {
			_ = settingsRev.Get()
		}
		return a.sshTerminalFont(pluginID)
	})

	var (
		att           *sshhost.TerminalAttachment
		term          *terminal.Terminal
		unsubDetach   func()
		localDetached *atomic.Bool
		attachGen     uint64
		unmounted     bool
	)

	isShown := func() bool { return v.Shown == nil || v.Shown.Peek() }
	detachLocal := func(notify bool) {
		attachGen++
		curAtt, curTerm, curUnsub, curFlag := att, term, unsubDetach, localDetached
		att, term, unsubDetach, localDetached = nil, nil, nil, nil
		if curFlag != nil {
			curFlag.Store(true)
		}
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
		curAtt.SafeDetach()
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
		if svc.IsSessionDisconnected(connectionID) {
			return
		}
		lease, appRT, lifeCtx := a.sshLease(pluginID), a.RT, a.sshLifeCtx()

		go func() {
			nextAtt, err := svc.AttachTerminal(lifeCtx, lease, connectionID)
			postToUI(c, appRT, false, func() {
				if unmounted || attachGen != gen || !isShown() {
					nextAtt.SafeDetach()
					return
				}
				if err != nil || nextAtt == nil || nextAtt.PTY == nil {
					nextAtt.SafeDetach()
					if err != nil && !svc.IsSessionDisconnected(connectionID) {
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
				detachedFlag := &atomic.Bool{}
				th := buildSSHTerminalTheme(r)
				relayConn := mgr.BorrowTerminalRelay(pluginID, connectionID, nextAtt.PTY)
				nextTerm, termErr := terminal.New(terminal.Options{
					Conn:          relayConn,
					Font:          fontMemo.Peek().terminalFont(),
					Theme:         th,
					DarkTheme:     th,
					Padding:       terminal.Padding{X: 8, Y: 6},
					PaddingColor:  terminal.PaddingExtend,
					NoExitMessage: true,
					OnExit: func(code int) {
						if detachedFlag.Load() {
							return
						}
						if ec, ok := nextAtt.PTY.ExitCode(); ok {
							code = ec
						}
						svc.MarkSessionDisconnected(connectionID, code)
						mgr.ReleaseTerminalRelay(pluginID, connectionID)
					},
				})
				if termErr != nil {
					if relayConn != nil {
						// 显式关闭借出的管道读端，避免 runPTYRelay 向无消费读端的管道阻塞或泄漏。
						_ = relayConn.Close()
					}
					nextAtt.SafeDetach()
					errSig.Set(termErr.Error())
					return
				}
				att, term, localDetached = nextAtt, nextTerm, detachedFlag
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
	ui.Watch(r.Get, func(_, _ theme.Palette) {
		if term != nil {
			th := buildSSHTerminalTheme(r)
			term.SetTheme(th, th)
		}
	})
	ui.Watch(fontMemo.Get, func(next, _ sshFontSpec) {
		if term != nil {
			term.SetFont(next.terminalFont())
		}
	})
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

func (a *app) sshLease(pluginID string) sshhost.Lease {
	lease := sshhost.Lease{PluginID: pluginID}
	if rt := a.pluginRT.Load(); rt != nil {
		lease.InstanceGen = rt.InstanceGen(pluginID)
	}
	return lease
}

func spawnSSH(appRT *state.Runtime, fn func()) {
	if appRT != nil {
		appRT.Spawn(fn)
		return
	}
	go fn()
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
			Owner: opsssh.AssistantOwnerID, Model: modelID, Title: "SSH Ops Assistant",
		}); err == nil {
			created = sum
		}
	}
	if created.ID == "" {
		now := time.Now().UnixMilli()
		created = session.Summary{
			ID: fmt.Sprintf("ssh-ops-%d", now), Owner: opsssh.AssistantOwnerID,
			Model: modelID, Title: "SSH Ops Assistant", CreatedAt: now, UpdatedAt: now,
		}
	}
	a.Sessions = append(a.Sessions, created)
	a.ensureSSHAssistantView(created.ID)
	return created.ID
}

func (a *app) requireSSHHost() (*sshhost.Service, error) {
	if a == nil {
		return nil, errors.New("host app unavailable")
	}
	svc := a.sshHost.Load()
	if svc == nil {
		return nil, errors.New("ssh host service unavailable")
	}
	return svc, nil
}

func (a *app) ensureSSHAssistantView(sid string) *state.SessionView {
	if a == nil || sid == "" {
		return nil
	}
	if a.Views == nil {
		a.Views = map[string]*state.SessionView{}
	}
	v := a.Views[sid]
	if v == nil {
		v = &state.SessionView{Id: sid}
		a.Views[sid] = v
	}
	return v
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

type sshFontSpec struct {
	family string
	size   float32
}

func (f sshFontSpec) terminalFont() terminal.Font {
	return terminal.Font{Family: f.family, Size: f.size, LineHeight: 1.2}
}

func (a *app) sshTerminalFont(pluginID string) sshFontSpec {
	fam := cmp.Or(strings.TrimSpace(a.ResolvedCodeFont()), "monospace")
	sz := a.Prefs.CodeFontSizeValue()
	if rt := a.pluginRT.Load(); rt != nil {
		if raw, ok, err := rt.ReadPluginStoreKey(pluginID, opsssh.SettingsKVKey); err == nil && ok {
			if kvSz, valid := opsssh.ParseSettingsFontSize(raw); valid {
				sz = kvSz
			}
		}
	}
	if sz <= 0 {
		sz = float32(opsssh.DefaultTerminalFontSize)
	}
	return sshFontSpec{family: fam, size: sz}
}

// buildSSHTerminalTheme 按 theme.Reader() 与连续 DarkMix 派生 16 色终端色板。
func buildSSHTerminalTheme(r ui.Reader[theme.Palette]) *terminal.Theme {
	c := viewsssh.BuildTerminalPaletteColors(r)
	return &terminal.Theme{
		Background: c.Background, Foreground: c.Foreground,
		Cursor: c.Cursor, CursorText: c.CursorText, Selection: c.Selection,
		Palette: c.Palette,
	}
}

// pickSSHLocalPathAsync 在后台协程弹出系统选择器并登记单次手势授权路径，经 RT.Dispatch 回主线程回调（严禁调 ui.Current()）。
func (a *app) pickSSHLocalPathAsync(pluginID string, directory bool, done func(string, error)) {
	a.pickSSHLocalPathsAsyncWithCtx(nil, pluginID, viewsssh.LocalPathPickOptions{Directory: directory}, func(paths []string, err error) {
		if len(paths) == 0 {
			done("", err)
			return
		}
		done(paths[0], err)
	})
}

func (a *app) pickSSHLocalPathsAsyncWithCtx(c *ui.Context, pluginID string, opts viewsssh.LocalPathPickOptions, done func([]string, error)) {
	if done == nil {
		return
	}
	svc, err := a.requireSSHHost()
	if err != nil {
		done(nil, err)
		return
	}
	dlg := a.Host.OpenFileDialog
	title := cmp.Or(strings.TrimSpace(opts.Title), locales.SshSftpUpload())
	missingErr := "file dialog unavailable"
	if opts.Directory {
		dlg = a.Host.OpenDirDialog
		title = cmp.Or(strings.TrimSpace(opts.Title), locales.SshSftpDownload())
		missingErr = "directory dialog unavailable"
	}
	if dlg == nil {
		done(nil, errors.New(missingErr))
		return
	}
	dlgOpts := mygo.OpenDialogOptions{Title: title, Directory: opts.Directory, Multiple: !opts.Directory && opts.Multiple}
	if !opts.Directory && len(opts.Extensions) > 0 {
		dlgOpts.Filters = []mygo.FileFilter{{Name: cmp.Or(strings.TrimSpace(opts.FilterName), "Files"), Extensions: opts.Extensions}}
	}
	appRT := a.RT
	spawnSSH(appRT, func() {
		paths, err := dlg(dlgOpts)
		if err != nil {
			postToUI(c, appRT, true, func() { done(nil, err) })
			return
		}
		authorized, authErr := svc.AuthorizeLocalPaths(pluginID, opts.Directory, paths)
		postToUI(c, appRT, true, func() { done(authorized, authErr) })
	})
}
