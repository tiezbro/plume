// terminal_mount.go 实现受管直连 SSH 终端视图挂载（BuildTerminal）、可见性与代际防竞态回收（A016）、
// 以及终端字体（FontSpec/TerminalFont）和主题色板（BuildTerminalTheme）的增量热同步。
package ssh

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/shell/pluginui"
	viewsssh "plume/internal/app/state/extensions/views/ops/ssh"
	"plume/internal/app/state/kit"
	opsssh "plume/internal/plugin/builtin/ops/ssh"
	pluginruntime "plume/internal/plugin/runtime"
	"plume/internal/plugin/runtime/capext/sshhost"
	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

// FontSpec 描述受管 SSH 原生终端的字体族与字号配置。
type FontSpec struct {
	Family string
	Size   float32
}

// TerminalFont 将 FontSpec 转换为 mygo/plugins/terminal 所需的字体规格（固定行高 1.2）。
func (f FontSpec) TerminalFont() terminal.Font {
	return terminal.Font{Family: f.Family, Size: f.Size, LineHeight: 1.2}
}

// TerminalFont 解析指定插件当前生效的受管终端字体规格（优先插件 KV 字号，回退全局代码字号与默认字号）。
// 涉及读取 App 偏好，须在 UI 主线程调用。
func (h *Host) TerminalFont(pluginID string) FontSpec {
	fam := "monospace"
	var sz float32
	if h != nil && h.app != nil {
		fam = cmp.Or(strings.TrimSpace(h.app.ResolvedCodeFont()), "monospace")
		sz = h.app.Prefs.CodeFontSizeValue()
	}
	if h != nil && h.pluginRT != nil {
		if rt := h.pluginRT(); rt != nil {
			if raw, ok, err := rt.ReadPluginStoreKey(pluginID, opsssh.SettingsKVKey); err == nil && ok {
				if kvSz, valid := opsssh.ParseSettingsFontSize(raw); valid {
					sz = kvSz
				}
			}
		}
	}
	if sz <= 0 {
		sz = float32(opsssh.DefaultTerminalFontSize)
	}
	return FontSpec{Family: fam, Size: sz}
}

// BuildTerminalTheme 按 theme.Reader() 与连续 DarkMix 派生 16 色原生终端色板。
func BuildTerminalTheme(r ui.Reader[theme.Palette]) *terminal.Theme {
	c := viewsssh.BuildTerminalPaletteColors(r)
	return &terminal.Theme{
		Background: c.Background,
		Foreground: c.Foreground,
		Cursor:     c.Cursor,
		CursorText: c.CursorText,
		Selection:  c.Selection,
		Palette:    c.Palette,
	}
}

// terminalAttach 统一包装 sshhost.TerminalAttachment 与包内确定性测试桩，封装幂等无重入死锁解绑与退出码读取。
type terminalAttach struct {
	pty      pluginui.TerminalConn
	exitCode func() (int, bool)
	onDetach func(func()) func()
	detach   func()
	detached atomic.Bool
}

func (a *terminalAttach) safeDetach() {
	if a == nil {
		return
	}
	// 使用 atomic.Bool 替代 sync.Once，避免 onDetach -> ReleaseTerminalRelay -> release -> safeDetach 重入死锁。
	if !a.detached.CompareAndSwap(false, true) {
		return
	}
	if a.detach != nil {
		a.detach()
	}
}

func (a *terminalAttach) registerDetach(fn func()) func() {
	if a == nil || a.onDetach == nil {
		return func() {}
	}
	return a.onDetach(fn)
}

func defaultAttachTerminal(
	ctx context.Context,
	svc *sshhost.Service,
	lease sshhost.Lease,
	connectionID string,
) (*terminalAttach, error) {
	if svc == nil {
		return nil, ErrServiceUnavailable
	}
	att, err := svc.AttachTerminal(ctx, lease, connectionID)
	if err != nil {
		return nil, err
	}
	if att == nil || att.PTY == nil {
		att.SafeDetach()
		return nil, sshhost.ErrPTYUnavailable
	}
	return &terminalAttach{
		pty:      att.PTY,
		exitCode: att.PTY.ExitCode,
		onDetach: att.OnDetach,
		detach:   att.SafeDetach,
	}, nil
}

// BuildTerminal 在当前视图容器内挂载受管直连 SSH 终端（须在 UI 主线程调用）。
// 底层 *terminal.Terminal 常驻托管于 pluginui.Manager，切标签与切页卸载视图不关闭存活终端以完整保留滚屏历史与 PTY 消费；
// 当视图隐藏/卸载、挂载代际变更、插件实例换代或宿主关闭后，任何迟到返回的终端附件都会立即释放且绝不覆盖或干扰新连接。
func (h *Host) BuildTerminal(
	mgr *pluginui.Manager,
	v pluginsurface.View,
	pluginID, connectionID string,
	settingsRev *ui.Signal[uint64],
) {
	if h == nil {
		return
	}
	if mgr == nil {
		mgr = h.manager()
	}
	pid := cmp.Or(strings.TrimSpace(pluginID), opsssh.PluginID)
	connID := strings.TrimSpace(connectionID)
	c := ui.Current()
	r := theme.Reader()
	var (
		attachGen atomic.Uint64
		unmounted atomic.Bool
	)
	isShown := func() bool { return v.Shown == nil || v.Shown.Peek() }

	fontMemo := ui.NewMemo(func() FontSpec {
		if h.app != nil {
			_ = h.app.Signals.Watch(kit.DomainSettings)
			_ = h.app.Signals.Watch(kit.DomainPlugins)
		}
		if settingsRev != nil {
			_ = settingsRev.Get()
		}
		return h.TerminalFont(pid)
	})

	applyVisualStyle := func(curTerm *terminal.Terminal) {
		if curTerm == nil {
			return
		}
		th := BuildTerminalTheme(r)
		curTerm.SetTheme(th, th)
		curTerm.SetFont(fontMemo.Peek().TerminalFont())
	}

	// 因为 MyGo 构建阶段严禁同步写本作用域新建的 Signal（OwnedWrites），所以首帧可立即判定的复用终端或同步错误作为信号初值注入。
	var (
		initTerm        *terminal.Terminal
		initErr         string
		needAsyncAttach bool
	)
	if isShown() && connID != "" {
		switch {
		case h.closed.Load():
			initErr = sshhost.ErrServiceClosed.Error()
		case mgr == nil:
			initErr = pluginui.ErrManagerClosed.Error()
		default:
			h.mountedPlugins.Store(pid, struct{}{})
			if existing := mgr.GetHostedTerminal(pid, connID); existing != nil {
				applyVisualStyle(existing)
				initTerm = existing
			} else if svc := h.Service(); svc == nil {
				initErr = ErrServiceUnavailable.Error()
			} else if !svc.IsSessionDisconnected(connID) {
				needAsyncAttach = true
			}
		}
	}

	termSig := ui.NewSignal[*terminal.Terminal](initTerm)
	errSig := ui.NewSignal[string](initErr)

	startAsyncAttach := func(svc *sshhost.Service) {
		if svc == nil || mgr == nil {
			return
		}
		gen := attachGen.Add(1)
		lease := h.Lease(pid)
		appRT := h.rt
		lifeCtx := h.lifeCtx()
		closedFlag := &h.closed
		svcPtr := &h.svc
		pluginRTFn := h.pluginRT
		attachFn := h.attachTerminalFn
		if attachFn == nil {
			attachFn = defaultAttachTerminal
		}

		isStale := func() bool {
			return isAttachStale(
				closedFlag,
				&unmounted,
				&attachGen,
				gen,
				lifeCtx,
				svcPtr,
				svc,
				pluginRTFn,
				pid,
				lease,
			)
		}

		spawn(appRT, func() {
			nextAtt, err := attachFn(lifeCtx, svc, lease, connID)
			// 后台首道防线：若在途期间已卸载、换代、撤销或关闭，直接释放旧附件与底层绑定，避免多余主线程投递。
			if isStale() {
				nextAtt.safeDetach()
				return
			}
			posted := postToUI(c, appRT, false, func() {
				if isStale() || !isShown() {
					nextAtt.safeDetach()
					return
				}
				if existing := mgr.GetHostedTerminal(pid, connID); existing != nil {
					nextAtt.safeDetach()
					applyVisualStyle(existing)
					errSig.Set("")
					termSig.Set(existing)
					return
				}
				if err != nil || nextAtt == nil || nextAtt.pty == nil {
					nextAtt.safeDetach()
					if err != nil && !svc.IsSessionDisconnected(connID) {
						errSig.Set(err.Error())
					}
					return
				}
				th := BuildTerminalTheme(r)
				relayConn := mgr.BorrowTerminalRelay(pid, connID, nextAtt.pty)
				nextTerm, termErr := terminal.New(terminal.Options{
					Conn:          relayConn,
					Font:          fontMemo.Peek().TerminalFont(),
					Theme:         th,
					DarkTheme:     th,
					Padding:       terminal.Padding{X: 8, Y: 6},
					PaddingColor:  terminal.PaddingExtend,
					NoExitMessage: true,
					OnExit: func(code int) {
						if nextAtt.exitCode != nil {
							if ec, ok := nextAtt.exitCode(); ok {
								code = ec
							}
						}
						if svc != nil {
							svc.MarkSessionDisconnected(connID, code)
						}
						mgr.ReleaseTerminalRelay(pid, connID)
					},
				})
				if termErr != nil {
					if relayConn != nil {
						// 终端构造失败时立即关闭新借用的读端管道，避免读泵悬空阻塞。
						_ = relayConn.Close()
					}
					nextAtt.safeDetach()
					errSig.Set(termErr.Error())
					return
				}
				var detaching atomic.Bool
				var unsubDetach func()
				unsubDetach = nextAtt.registerDetach(func() {
					// 先置位 detaching 再停中继，防止 BindHostedTerminal.release 回调重入底层 sshhost.TerminalAttachment.unbindOnce 导致死锁。
					detaching.Store(true)
					mgr.ReleaseTerminalRelay(pid, connID)
					postToUI(c, appRT, false, func() {
						if !unmounted.Load() && termSig.Peek() == nextTerm {
							termSig.Set(nil)
						}
					})
				})
				if isStale() || !isShown() || mgr.GetHostedTerminal(pid, connID) != nil {
					if unsubDetach != nil {
						unsubDetach()
					}
					// 绑定前复检失败说明已有新连接或已失活，同步关闭新建终端并释放旧附件。
					_ = nextTerm.Close()
					if !detaching.Load() {
						nextAtt.safeDetach()
					}
					return
				}
				if !mgr.BindHostedTerminal(pid, connID, nextTerm, func() {
					if unsubDetach != nil {
						unsubDetach()
					}
					if !detaching.Load() {
						nextAtt.safeDetach()
					}
				}) {
					if unsubDetach != nil {
						unsubDetach()
					}
					// Manager 已关闭或读泵已停，关闭新建终端与旧附件以防泄漏。
					_ = nextTerm.Close()
					if !detaching.Load() {
						nextAtt.safeDetach()
					}
					return
				}
				errSig.Set("")
				termSig.Set(nextTerm)
			})
			if !posted {
				// UI 调度不可用或已关停时同步回收异步返回的附件，防止泄漏。
				nextAtt.safeDetach()
			}
		})
	}

	attach := func() {
		if unmounted.Load() || !isShown() || connID == "" {
			return
		}
		if h.closed.Load() {
			errSig.Set(sshhost.ErrServiceClosed.Error())
			return
		}
		if mgr == nil {
			errSig.Set(pluginui.ErrManagerClosed.Error())
			return
		}
		h.mountedPlugins.Store(pid, struct{}{})
		if existing := mgr.GetHostedTerminal(pid, connID); existing != nil {
			applyVisualStyle(existing)
			errSig.Set("")
			termSig.Set(existing)
			return
		}
		svc := h.Service()
		if svc == nil {
			errSig.Set(ErrServiceUnavailable.Error())
			return
		}
		if svc.IsSessionDisconnected(connID) {
			return
		}
		startAsyncAttach(svc)
	}

	if needAsyncAttach {
		startAsyncAttach(h.Service())
	}
	if v.Shown != nil {
		firstShown := true
		ui.Watch(v.Shown.Get, func(shown, _ bool) {
			// 因为 MyGo ui.Watch 首帧会同步回调一次且初始可见态已由上方处理，所以跳过首帧避免重复发起 AttachTerminal。
			if firstShown {
				firstShown = false
				return
			}
			if shown {
				attach()
				return
			}
			// 视图隐藏时递增挂载代际，使隐藏前仍在途的异步附着在返回时立即自释，绝不覆盖后续重显的新连接。
			attachGen.Add(1)
		})
	}
	firstTheme := true
	ui.Watch(r.Get, func(_, _ theme.Palette) {
		// 因为初始样式已在挂载/复用时同步，跳过 ui.Watch 首帧回调避免重复设置主题。
		if firstTheme {
			firstTheme = false
			return
		}
		if curTerm := termSig.Peek(); curTerm != nil {
			th := BuildTerminalTheme(r)
			curTerm.SetTheme(th, th)
		}
	})
	firstFont := true
	ui.Watch(fontMemo.Get, func(next, _ FontSpec) {
		// 因为初始字号已在挂载/复用时同步，跳过 ui.Watch 首帧回调避免重复设置字体。
		if firstFont {
			firstFont = false
			return
		}
		if curTerm := termSig.Peek(); curTerm != nil {
			curTerm.SetFont(next.TerminalFont())
		}
	})
	ui.OnCleanup(func() {
		unmounted.Store(true)
		attachGen.Add(1)
	})

	ui.DynamicOn(func() string {
		return fmt.Sprintf("%p\x00%s", termSig.Get(), errSig.Get())
	}, func(_ string) {
		if msg := errSig.Peek(); msg != "" {
			ui.Text(msg).Key("ssh-term-err-"+connID).Style(
				s.Padding(theme.Space12),
				s.FontSize(theme.FontCaption),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
			)
			return
		}
		if curTerm := termSig.Peek(); curTerm != nil {
			var viewEl ui.Element
			terminal.View(curTerm).Key("ssh-term-native-"+connID).Ref(&viewEl).Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Grow(1),
				s.MinHeight(0),
			)
			if c != nil {
				c.Post(func() {
					if !unmounted.Load() && viewEl.Valid() {
						viewEl.Focus()
					}
				})
			}
		}
	})
}

func isAttachStale(
	closedFlag *atomic.Bool,
	unmounted *atomic.Bool,
	attachGen *atomic.Uint64,
	wantGen uint64,
	lifeCtx context.Context,
	svcPtr *atomic.Pointer[sshhost.Service],
	wantSvc *sshhost.Service,
	pluginRTFn func() *pluginruntime.Runtime,
	pluginID string,
	lease sshhost.Lease,
) bool {
	if closedFlag.Load() || unmounted.Load() || attachGen.Load() != wantGen {
		return true
	}
	if lifeCtx != nil && lifeCtx.Err() != nil {
		return true
	}
	if wantSvc != nil {
		if svcPtr.Load() != wantSvc || wantSvc.IsLeaseRevoked(lease) {
			return true
		}
	}
	if lease.InstanceGen > 0 && pluginRTFn != nil {
		if rt := pluginRTFn(); rt != nil && rt.InstanceGen(pluginID) != lease.InstanceGen {
			return true
		}
	}
	return false
}
