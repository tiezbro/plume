// native_terminal_session.go 实现通用宿主原生视图 terminal_session（兼 terminal）的直连终端、虚拟列表、审批、TOFU、指标与生命周期管理。
package pluginui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/action"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const revHosts, revConn, revTerm, revBanner, revMetrics, revSFTP = 0, 1, 2, 3, 4, 5

// TerminalConn 抽象适配 mygo/plugins/terminal.Options.Conn 的直连交互终端读写与尺寸同步契约。
type TerminalConn interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
}

// TerminalAttachment 承载面向宿主原生终端控件的单条直连 PTY 绑定句柄与解绑回调。
type TerminalAttachment struct {
	ConnectionID, HostName, User, Addr string
	PTY                                TerminalConn
	Done                               <-chan struct{}
	OnDetach                           func(func()) func()
	Detach                             func()
}

// TerminalSurfaceDeps 为 terminal_session 通用宿主原生渲染器注入窄宿主回调（零 PluginID 硬编码）。
type TerminalSurfaceDeps struct {
	AttachTerminal              func(ctx context.Context, pluginID, connectionID string) (*TerminalAttachment, error)
	PickLocalFile, PickLocalDir func(pluginID string) (string, error)
	TerminalFont                func() (family string, size float32)
	WindowFocused               func() bool
	CopyText, OpenSession       func(string)
}

// RegisterTerminalNativeView 按通用 (UISlotPage/UISlotPanel, NativeViewTerminalSession/NativeViewTerminal) 注册原生直连终端视图。
func RegisterTerminalNativeView(m *Manager, deps TerminalSurfaceDeps) {
	if m != nil {
		fn := func(c NativeViewContext) { renderNativeTerminalSession(deps, c) }
		for _, sl := range []pluginapi.UISlotKind{pluginapi.UISlotPage, pluginapi.UISlotPanel} {
			m.RegisterNativeView(NativeViewKey{Slot: sl, Kind: pluginapi.NativeViewTerminalSession}, fn)
			m.RegisterNativeView(NativeViewKey{Slot: sl, Kind: pluginapi.NativeViewTerminal}, fn)
		}
	}
}

type termVisKey struct {
	v, f bool
	cid  string
}
type termPublishEvent struct {
	HostKeyUnknown           *pluginapi.SSHTrustHostKeyRequest `json:"hostKeyUnknown,omitempty"`
	ClearTofu                bool                              `json:"clearTofu,omitempty"`
	Session                  *pluginapi.SSHConnectionRef       `json:"session,omitempty"`
	ActiveConnectionID       string                            `json:"activeConnectionId,omitempty"`
	DisconnectedConnectionID string                            `json:"disconnectedConnectionId,omitempty"`
	ConnectionID             string                            `json:"connectionId,omitempty"`
	Transfer                 *pluginapi.SSHTransferView        `json:"transfer,omitempty"`
	Hosts                    *[]pluginapi.SSHHostView          `json:"hosts,omitempty"`
	Sessions                 *[]pluginapi.SSHConnectionRef     `json:"sessions,omitempty"`
	Approvals                *[]pluginapi.SSHApprovalView      `json:"approvals,omitempty"`
	Transfers                *[]pluginapi.SSHTransferView      `json:"transfers,omitempty"`
	Metrics                  *pluginapi.SSHMetricsSnapshot     `json:"metrics,omitempty"`
	MetricsPaused            *bool                             `json:"metricsPaused,omitempty"`
	SFTPRefresh              bool                              `json:"sftpRefresh,omitempty"`
	Refresh                  bool                              `json:"refresh,omitempty"`
}

// termSessionVM 保存 terminal_session 视图的 UI 线程私有状态（零互斥锁，后台异步经 goGen + c.Post 回写）。
type termSessionVM struct {
	h                                            richAsyncHost
	deps                                         TerminalSurfaceDeps
	r                                            ui.Reader[theme.Palette]
	kp, boundConnID, attachErr, initHostID       string
	rev                                          [6]*ui.Signal[uint64]
	sftpOpenSig                                  *ui.Signal[bool]
	st                                           pluginapi.TerminalSessionStateResponse
	sftp                                         pluginapi.SSHFileListResponse
	approvalEd                                   map[string]*ui.Signal[string]
	hidden, unmounted                            bool
	tofu                                         *pluginapi.SSHTrustHostKeyRequest
	att                                          *TerminalAttachment
	unsubDetach                                  func()
	term                                         *terminal.Terminal
	stateGen, attachGen, sftpGen, lastPayloadSeq uint64
}

var termFillAttrs = []s.Attr{s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)}

func renderNativeTerminalSession(deps TerminalSurfaceDeps, nvCtx NativeViewContext) {
	r, h := theme.Reader(), newRichAsyncHost(RichSurfaceDeps{CopyText: deps.CopyText}, nvCtx)
	c := func(fn func(theme.Palette) s.Color) func() s.Color { return theme.ColorOf(r, fn) }
	ink, muted := c(func(p theme.Palette) s.Color { return p.Ink }), c(func(p theme.Palette) s.Color { return p.InkMuted })
	danger, line := c(func(p theme.Palette) s.Color { return p.Danger }), c(func(p theme.Palette) s.Color { return p.LineSoft })
	shell, card := c(func(p theme.Palette) s.Color { return p.Shell }), c(func(p theme.Palette) s.Color { return p.Card })
	vm := &termSessionVM{
		h: h, deps: deps, r: r, kp: "nts-" + sanitizeSurfaceSegment(nvCtx.SurfaceID),
		sftpOpenSig: ui.NewSignal(false), approvalEd: map[string]*ui.Signal[string]{},
		rev: [6]*ui.Signal[uint64]{ui.NewSignal(uint64(0)), ui.NewSignal(uint64(0)), ui.NewSignal(uint64(0)), ui.NewSignal(uint64(0)), ui.NewSignal(uint64(0)), ui.NewSignal(uint64(0))},
	}
	var ic struct{ ConnectionID, HostID string }
	if len(nvCtx.InitialContext) > 0 && json.Unmarshal(nvCtx.InitialContext, &ic) == nil {
		if vm.st.ActiveConnectionID = ic.ConnectionID; ic.ConnectionID == "" {
			vm.initHostID = ic.HostID
		}
	}
	// 卸载时立即解绑直连 PTY、关闭终端仿真器并经独立短超时异步上报不可见态以暂停远端指标轮询。
	ui.OnCleanup(func() {
		vm.unmounted = true
		vm.detachTerminal()
		if raw, err := json.Marshal(pluginapi.TerminalSessionVisibilityRequest{ConnectionID: vm.st.ActiveConnectionID}); h.hasRT && err == nil {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), unmountRPCTimeout)
				defer cancel()
				req := pluginapi.UIRPCRequest{SurfaceID: h.nvCtx.SurfaceID, Method: pluginapi.TerminalSessionRPCVisibility, SessionID: h.nvCtx.SessionID, Args: raw}
				// 卸载后尽力通知暂停指标轮询，调用方不再消费返回结果。
				_, _ = h.mgr.invokeMountedUIRPC(ctx, h.nvCtx.PluginID, req)
			}()
		}
	})
	if h.mgr != nil {
		vm.lastPayloadSeq = h.mgr.NativeViewPayloadSeq(nvCtx.SurfaceID)
		ui.OnCleanup(h.mgr.watchUI(h.c, func() {
			if raw, seq, ok := h.mgr.NativeViewPayload(nvCtx.SurfaceID); ok && seq != 0 && seq != vm.lastPayloadSeq {
				vm.lastPayloadSeq = seq
				vm.applyPublishPayload(raw)
			}
		}))
	}
	vm.loadState()
	ui.Watch(func() termVisKey {
		v, _ := !h.c.WindowHidden().Get(), vm.rev[revConn].Get()
		return termVisKey{v: v, f: v && h.c.WindowActive().Get() && (deps.WindowFocused == nil || deps.WindowFocused()), cid: vm.st.ActiveConnectionID}
	}, func(cur, _ termVisKey) {
		vm.hidden = !cur.v
		vm.callRPC(pluginapi.TerminalSessionRPCVisibility, pluginapi.TerminalSessionVisibilityRequest{Visible: cur.v, Focused: cur.f, ConnectionID: cur.cid}, nil, nil)
		if !cur.v {
			vm.detachTerminal()
		}
		vm.syncConn("", false)
	})
	ui.Watch(func() string {
		cur, font := r.Get(), resolveTermFont(deps)
		return fmt.Sprintf("%.2f:%v:%v:%s:%.1f:%d", kit.QuantizedDarkMix(cur.DarkMix), cur.Shell, cur.Ink, font.Family, font.Size, vm.rev[revTerm].Get())
	}, func(_, _ string) {
		if vm.term != nil {
			th := buildNativeTerminalTheme(r)
			vm.term.SetTheme(th, th)
			vm.term.SetFont(resolveTermFont(deps))
		}
	})
	cardLine := []s.Attr{s.Background(card), s.BorderWidth(0, 0, 1, 0), s.BorderColor(line)}
	sidePane := []s.Attr{s.Height(s.Fill), s.NoShrink(true), s.MinHeight(0), s.Background(card), s.BorderColor(line)}
	ui.Row().Key(vm.kp + "-root").Style(append(slices.Clone(termFillAttrs), s.Background(shell))...).Children(func() {
		hostsMemo := ui.NewMemoFunc(func() [][2]string {
			_, _ = vm.rev[revHosts].Get(), vm.rev[revConn].Get()
			return mapSlice(vm.st.Hosts, func(h pluginapi.SSHHostView) [2]string {
				lbl := fmt.Sprintf("%s %s@%s", h.Name, h.User, h.Address)
				if slices.ContainsFunc(vm.st.Sessions, func(ss pluginapi.SSHConnectionRef) bool { return ss.HostID == h.ID && ss.Connected }) {
					lbl = "● " + lbl
				}
				return [2]string{h.ID, lbl}
			})
		}, slices.Equal)
		ui.List(hostsMemo, func(r [2]string) string { return r[0] }, func(row [2]string, _ ui.ListRow) {
			microText(row[1], ink, s.Height(34), s.Padding(theme.Space6, theme.Space8)).
				Key(vm.kp + "-host-" + sanitizeSurfaceSegment(row[0])).OnClick(func() { vm.selectHost(row[0]) })
		}).RowHeight(36).Key(vm.kp + "-hosts-list").Style(append(slices.Clone(sidePane), s.Width(220), s.BorderWidth(0, 1, 0, 0))...)
		ui.Column().Key(vm.kp + "-center").Style(termFillAttrs...).Children(func() {
			barRow(vm.kp+"-topbar", 36, func() {
				ui.DynamicOn(vm.rev[revConn].Get, func(_ uint64) {
					for _, ss := range vm.st.Sessions {
						cid, seg := ss.ConnectionID, sanitizeSurfaceSegment(ss.ConnectionID)
						lbl := firstNonEmptyStr(ss.HostName, ss.Addr, cid)
						termBtn(vm.kp+"-tab-btn-"+seg, func() string { return lbl }, nil, action.ToneGhost, func() { vm.syncConn(cid, true) })
						termBtn(vm.kp+"-tab-close-"+seg, locales.SshHostDisconnect, icons.Close, action.ToneGhost, func() {
							if vm.boundConnID == cid {
								vm.detachTerminal()
							}
							vm.h.mgr.releaseTermRelay(vm.h.nvCtx.PluginID, cid)
							vm.callRPC(pluginapi.TerminalSessionRPCDisconnect, pluginapi.SSHDisconnectRequest{ConnectionID: cid}, nil, func() {
								vm.st.Sessions = slices.DeleteFunc(vm.st.Sessions, func(s pluginapi.SSHConnectionRef) bool { return s.ConnectionID == cid })
								if vm.st.ActiveConnectionID == cid {
									vm.st.ActiveConnectionID = ""
								}
								vm.bump(revConn)
							})
						})
					}
				})
				ui.Box().Style(s.Grow(1))
				termBtn(vm.kp+"-sftp-toggle", locales.SshTermSFTP, icons.FolderOpen, action.ToneOutline, func() {
					if vm.sftpOpenSig.Set(!vm.sftpOpenSig.Peek()); vm.sftpOpenSig.Peek() {
						vm.loadSFTP(vm.st.ActiveConnectionID, vm.sftp.Path)
					}
				})
			}, s.BorderWidth(0, 0, 1, 0), s.BorderColor(line))
			ui.DynamicOn(vm.rev[revBanner].Get, func(_ uint64) {
				if vm.tofu != nil {
					req := *vm.tofu
					barRow(vm.kp+"-tofu", 34, func() {
						microText(func() string {
							return fmt.Sprintf("%s  %s (%s) %s", locales.SshTofuTitle(), req.Addr, req.KeyType, req.Fingerprint)
						}, danger, s.Font("monospace"))
						termBtn(vm.kp+"-tofu-trust", locales.SshTofuTrust, nil, action.TonePrimary, func() {
							vm.callRPC(pluginapi.TerminalSessionRPCTrustHostKey, req, nil, func() { vm.connectHost(req.HostID) })
						})
						termBtn(vm.kp+"-tofu-cancel", locales.CommonCancel, nil, action.ToneOutline, func() {
							vm.tofu = nil
							vm.bump(revBanner)
						})
					}, cardLine...)
				}
				for _, apr := range vm.st.Approvals {
					aid, seg := apr.ApprovalID, sanitizeSurfaceSegment(apr.ApprovalID)
					if edSig := vm.approvalEd[aid]; edSig != nil {
						resolve := func(ok bool, cmd, why string) {
							req := pluginapi.SSHApprovalResolveRequest{ApprovalID: aid, Approved: ok, EditedCommand: cmd, RejectReason: why}
							vm.callRPC(pluginapi.TerminalSessionRPCResolveApproval, req, nil, func() {
								vm.setApprovals(slices.DeleteFunc(vm.st.Approvals, func(a pluginapi.SSHApprovalView) bool { return a.ApprovalID == aid }))
							})
						}
						barRow(vm.kp+"-apr-"+seg, 34, func() {
							microText(fmt.Sprintf("%s (%s@%s) %s", apr.HostName, apr.User, apr.Addr, apr.Fingerprint), danger, s.Font("monospace"))
							ui.TextInputBase(edSig).Key(vm.kp+"-apr-in-"+seg).Label(locales.SshApprovalCommandLabel).Style(s.Grow(1), s.MinWidth(0), s.Height(26),
								s.Padding(0, theme.Space6), s.Font("monospace"), s.FontSize(theme.FontCaption), s.BorderWidth(1), s.Background(shell), s.BorderColor(line), s.TextColor(ink))
							termBtn(vm.kp+"-apr-ok-"+seg, locales.SshApprovalApprove, nil, action.TonePrimary, func() { resolve(true, edSig.Peek(), "") })
							termBtn(vm.kp+"-apr-no-"+seg, locales.SshApprovalReject, nil, action.ToneOutline, func() { resolve(false, "", "rejected by operator") })
						}, cardLine...)
					}
				}
			})
			ui.DynamicOn(func() string {
				_, _ = vm.rev[revConn].Get(), vm.rev[revTerm].Get()
				ss := vm.findSession(vm.st.ActiveConnectionID)
				return fmt.Sprintf("%s\x00%s\x00%t\x00%t", vm.st.ActiveConnectionID, vm.attachErr, vm.term != nil, ss != nil && ss.Connected)
			}, func(_ string) {
				if cid := vm.st.ActiveConnectionID; cid == "" {
					microText(locales.SshTermEmpty, muted, s.Padding(theme.Space16), s.FontSize(theme.FontCaption)).Key(vm.kp + "-empty")
				} else {
					barRow(vm.kp+"-metrics", 26, func() {
						microText(func() string {
							_, _ = vm.rev[revConn].Get(), vm.rev[revMetrics].Get()
							if vm.st.MetricsPaused {
								return cid + "  " + locales.SshMetricsPaused()
							} else if ss := vm.findSession(cid); ss != nil && ss.Metrics != nil {
								m := ss.Metrics
								return fmt.Sprintf("%s@%s  CPU %.1f%% MEM %.0f/%.0fM DISK %.0f/%.0fG NET ↓%.0f ↑%.0fK/s",
									ss.User, ss.Addr, m.CPUPercent, float64(m.MemUsedBytes)/(1<<20), float64(m.MemTotalBytes)/(1<<20),
									float64(m.DiskUsedBytes)/(1<<30), float64(m.DiskTotalBytes)/(1<<30), max(0.0, m.NetRxBps)/1024, max(0.0, m.NetTxBps)/1024)
							}
							return cid + "  CPU --"
						}, muted)
					}, cardLine...)
					seg := sanitizeSurfaceSegment(cid)
					if vm.attachErr != "" {
						microText(vm.attachErr, danger, s.Padding(theme.Space12), s.FontSize(theme.FontCaption)).Key(vm.kp + "-term-err-" + seg)
					} else if vm.term != nil {
						terminal.View(vm.term).Key(vm.kp + "-term-view-" + seg).Style(termFillAttrs...)
					}
					if ss := vm.findSession(cid); ss != nil && !ss.Connected {
						barRow(vm.kp+"-disc-"+seg, 32, func() {
							microText(locales.SshHostDisconnect, danger, s.FontSize(theme.FontCaption))
							termBtn(vm.kp+"-reconnect", locales.SshHostReconnect, icons.RefreshCw, action.ToneOutline, func() { vm.connectHost(ss.HostID) })
						})
					}
				}
			})
		})
		ui.Show(vm.sftpOpenSig.Get, func() {
			filesMemo := ui.NewMemoFunc(func() []pluginapi.SSHFileEntry { return revRead(vm.rev[revSFTP], &vm.sftp.Items) }, slices.Equal)
			ui.Column().Key(vm.kp + "-sftp-drawer").Style(append(slices.Clone(sidePane), s.Width(280), s.Overflow(s.Clip), s.BorderWidth(0, 0, 0, 1))...).Children(func() {
				barRow(vm.kp+"-sftp-hdr", 34, func() {
					microText(func() string { return firstNonEmptyStr(revRead(vm.rev[revSFTP], &vm.sftp.Path), "/") }, ink, s.Font("monospace"))
					termBtn(vm.kp+"-sftp-up", locales.SshSftpUp, icons.CornerLeftUp, action.ToneGhost, func() {
						vm.loadSFTP(vm.st.ActiveConnectionID, path.Dir(firstNonEmptyStr(vm.sftp.Path, "/")))
					})
					termBtn(vm.kp+"-sftp-upload", locales.SshSftpUpload, nil, action.ToneOutline, func() { vm.startTransfer(true, "") })
				}, cardLine...)
				ui.List(filesMemo, func(r pluginapi.SSHFileEntry) string { return r.Path }, func(item pluginapi.SSHFileEntry, _ ui.ListRow) {
					barRow(vm.kp+"-file-"+sanitizeSurfaceSegment(item.Path), 28, func() {
						if item.IsDir {
							microText(item.Name+"/", ink).OnClick(func() { vm.loadSFTP(vm.st.ActiveConnectionID, item.Path) })
						} else {
							microText(item.Name, ink)
							termBtn(vm.kp+"-dl-"+sanitizeSurfaceSegment(item.Name), locales.SshSftpDownload, nil, action.ToneOutline, func() { vm.startTransfer(false, item.Path) })
						}
					})
				}).RowHeight(28).Key(vm.kp+"-sftp-list").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
				ui.DynamicOn(vm.rev[revSFTP].Get, func(_ uint64) {
					for _, x := range vm.st.Transfers {
						seg := sanitizeSurfaceSegment(x.TransferID)
						barRow(vm.kp+"-xf-"+seg, 24, func() {
							microText(fmt.Sprintf("%s %s (%d/%d %s)", x.Direction, path.Base(x.RemotePath), x.BytesDone, x.TotalBytes, x.State), muted)
							if x.State == "pending" || x.State == "running" {
								termBtn(vm.kp+"-xf-cancel-"+seg, locales.CommonCancel, nil, action.ToneOutline, func() {
									vm.callRPC(pluginapi.TerminalSessionRPCSFTPCancel, pluginapi.SSHCancelTransferRequest{TransferID: x.TransferID}, nil, func() { vm.loadState() })
								})
							}
						})
					}
				})
			})
		})
	})
}
func loadPaged[R any](vm *termSessionVM, gen *uint64, method string, req func(int) any, step func(*R, R, int) (int, bool), apply func(R)) {
	if vm.h.hasRT {
		*gen++
		vm.h.goGen(gen, *gen, func() func() {
			var all R
			for p, off := 0, 0; p < 10 && vm.h.lifeCtx.Err() == nil; p++ {
				var r R
				if err := vm.h.rpc(method, req(off), &r); err != nil {
					return nil
				}
				if off == 0 {
					all = r
				}
				n, more := step(&all, r, off)
				if off += n; !more || n == 0 {
					break
				}
			}
			return func() { apply(all) }
		})
	}
}
func (vm *termSessionVM) loadState() {
	cid := vm.st.ActiveConnectionID
	loadPaged(vm, &vm.stateGen, pluginapi.TerminalSessionRPCState, func(off int) any {
		return pluginapi.TerminalSessionStateRequest{ConnectionID: cid, Offset: off, Limit: pluginapi.MaxViewListLimit}
	}, func(all *pluginapi.TerminalSessionStateResponse, r pluginapi.TerminalSessionStateResponse, off int) (int, bool) {
		if off > 0 {
			all.Hosts = append(all.Hosts, r.Hosts...)
		}
		return len(r.Hosts), off+len(r.Hosts) < all.TotalHosts
	}, func(all pluginapi.TerminalSessionStateResponse) {
		if all.ActiveConnectionID == "" {
			if old := vm.st.ActiveConnectionID; old != "" && slices.ContainsFunc(all.Sessions, func(s pluginapi.SSHConnectionRef) bool { return s.ConnectionID == old }) {
				all.ActiveConnectionID = old
			} else if len(all.Sessions) > 0 {
				all.ActiveConnectionID = all.Sessions[0].ConnectionID
			}
		}
		vm.st = all
		if ss := vm.findSession(vm.boundConnID); vm.boundConnID != "" && (ss == nil || !ss.Connected || vm.st.ActiveConnectionID == "") {
			vm.detachTerminal()
		}
		vm.setApprovals(all.Approvals)
		vm.bump(revHosts, revConn, revMetrics, revSFTP)
		if hid := vm.initHostID; hid != "" {
			vm.initHostID = ""
			vm.selectHost(hid)
		} else {
			vm.syncConn("", false)
		}
	})
}
func (vm *termSessionVM) loadSFTP(connID, remotePath string) {
	if connID != "" {
		loadPaged(vm, &vm.sftpGen, pluginapi.TerminalSessionRPCSFTPList, func(off int) any {
			return pluginapi.SSHFileListRequest{ConnectionID: connID, Path: remotePath, Offset: off, Limit: pluginapi.MaxViewListLimit}
		}, func(all *pluginapi.SSHFileListResponse, r pluginapi.SSHFileListResponse, off int) (int, bool) {
			if off > 0 {
				all.Items = append(all.Items, r.Items...)
			}
			return len(r.Items), r.HasMore
		}, func(all pluginapi.SSHFileListResponse) {
			vm.sftp, vm.sftp.Path = all, firstNonEmptyStr(all.Path, remotePath, "/")
			vm.bump(revSFTP)
		})
	}
}
func (vm *termSessionVM) applyPublishPayload(raw json.RawMessage) {
	var ev termPublishEvent
	if json.Unmarshal(raw, &ev) == nil {
		var b []int
		if ev.HostKeyUnknown != nil || ev.ClearTofu {
			vm.tofu, b = ev.HostKeyUnknown, append(b, revBanner)
		}
		if ev.Hosts != nil {
			vm.st.Hosts, b = *ev.Hosts, append(b, revHosts)
		}
		if ev.Sessions != nil {
			vm.st.Sessions, b = *ev.Sessions, append(b, revConn)
		}
		if ev.Session != nil {
			upsertItem(vm, &vm.st.Sessions, *ev.Session, func(c pluginapi.SSHConnectionRef) string { return c.ConnectionID }, revConn)
		}
		if cid := ev.DisconnectedConnectionID; cid != "" {
			if vm.boundConnID == cid {
				vm.detachTerminal()
			}
			vm.h.mgr.releaseTermRelay(vm.h.nvCtx.PluginID, cid)
			if ss := vm.findSession(cid); ss != nil {
				ss.Connected, b = false, append(b, revConn)
			}
		}
		if ev.ActiveConnectionID != "" {
			vm.syncConn(ev.ActiveConnectionID, true)
		}
		if ev.Approvals != nil {
			vm.setApprovals(*ev.Approvals)
		}
		if ev.Transfers != nil {
			vm.st.Transfers, b = *ev.Transfers, append(b, revSFTP)
		} else if ev.Transfer != nil {
			upsertItem(vm, &vm.st.Transfers, *ev.Transfer, func(t pluginapi.SSHTransferView) string { return t.TransferID }, revSFTP)
		}
		if ss := vm.findSession(firstNonEmptyStr(ev.ConnectionID, vm.st.ActiveConnectionID)); ev.Metrics != nil && ss != nil {
			ss.Metrics, b = ev.Metrics, append(b, revMetrics)
		}
		if ev.MetricsPaused != nil {
			vm.st.MetricsPaused, b = *ev.MetricsPaused, append(b, revMetrics)
		}
		vm.bump(b...)
		if ev.SFTPRefresh && vm.sftpOpenSig.Peek() {
			vm.loadSFTP(firstNonEmptyStr(ev.ConnectionID, vm.st.ActiveConnectionID), vm.sftp.Path)
		}
		if ev.Refresh {
			vm.loadState()
		}
	}
}
func (vm *termSessionVM) selectHost(hostID string) {
	if i := slices.IndexFunc(vm.st.Sessions, func(ss pluginapi.SSHConnectionRef) bool { return ss.HostID == hostID && ss.Connected }); i >= 0 {
		vm.syncConn(vm.st.Sessions[i].ConnectionID, true)
	} else {
		vm.connectHost(hostID)
	}
}
func (vm *termSessionVM) syncConn(cid string, reloadSFTP bool) {
	if cid != "" {
		vm.st.ActiveConnectionID = cid
		vm.bump(revConn)
	}
	if cid = vm.st.ActiveConnectionID; !vm.hidden && cid != "" {
		if ss := vm.findSession(cid); ss != nil && ss.Connected && vm.boundConnID != cid {
			vm.ensureTerminalAttached(cid)
		}
		if reloadSFTP && vm.sftpOpenSig.Peek() {
			vm.loadSFTP(cid, "")
		}
	}
}
func (vm *termSessionVM) connectHost(hostID string) {
	if hostID != "" {
		var resp pluginapi.SSHConnectResponse
		vm.callRPC(pluginapi.TerminalSessionRPCConnect, pluginapi.SSHConnectRequest{HostID: hostID, Cols: 100, Rows: 30}, &resp, func() {
			if resp.HostKeyUnknown {
				vm.tofu = &pluginapi.SSHTrustHostKeyRequest{HostID: hostID, Addr: resp.Addr, KeyType: resp.KeyType, Fingerprint: resp.Fingerprint}
			} else {
				vm.tofu = nil
				upsertItem(vm, &vm.st.Sessions, resp.Session, func(c pluginapi.SSHConnectionRef) string { return c.ConnectionID }, revConn)
				vm.syncConn(resp.Session.ConnectionID, true)
			}
			vm.bump(revBanner)
		})
	}
}
func (vm *termSessionVM) ensureTerminalAttached(connID string) {
	if vm.deps.AttachTerminal != nil && connID != "" && !vm.unmounted && !vm.hidden && vm.boundConnID != connID {
		vm.detachTerminal()
		vm.boundConnID, vm.attachGen = connID, vm.attachGen+1
		vm.h.goGen(&vm.attachGen, vm.attachGen, func() func() {
			att, err := vm.deps.AttachTerminal(vm.h.lifeCtx, vm.h.nvCtx.PluginID, connID)
			return func() {
				if err == nil && att != nil && att.PTY != nil && !vm.unmounted && !vm.hidden && vm.st.ActiveConnectionID == connID {
					th, font := buildNativeTerminalTheme(vm.r), resolveTermFont(vm.deps)
					onDetach := func() {
						// OnDetach/OnExit 可能在后台线程触发，须经 c.Post 切回 UI 线程安全解绑并回收托管读泵。
						vm.h.c.Post(func() {
							if !vm.unmounted && vm.att == att {
								vm.detachTerminal()
								vm.h.mgr.releaseTermRelay(vm.h.nvCtx.PluginID, connID)
								if ss := vm.findSession(connID); ss != nil {
									ss.Connected = false
								}
								vm.bump(revConn)
							}
						})
					}
					var term *terminal.Terminal
					if term, err = terminal.New(terminal.Options{
						Conn: vm.h.mgr.borrowTermRelay(vm.h.nvCtx.PluginID, connID, att.PTY), Font: font, Theme: th, DarkTheme: th,
						Padding: terminal.Padding{X: 8, Y: 6}, PaddingColor: terminal.PaddingExtend, NoExitMessage: true, OnExit: func(_ int) { onDetach() },
					}); err == nil {
						vm.att, vm.term, vm.boundConnID, vm.attachErr = att, term, connID, ""
						if att.OnDetach != nil {
							vm.unsubDetach = att.OnDetach(onDetach)
						}
						vm.bump(revTerm)
						return
					}
				}
				vm.boundConnID = ""
				if att != nil && att.Detach != nil {
					att.Detach()
				}
				if err != nil {
					vm.attachErr = err.Error()
					vm.bump(revTerm)
				}
			}
		})
	}
}
func (vm *termSessionVM) detachTerminal() {
	vm.attachGen++
	att, term, unsub := vm.att, vm.term, vm.unsubDetach
	had := term != nil || att != nil || vm.boundConnID != "" || vm.attachErr != ""
	vm.unsubDetach, vm.term, vm.att = nil, nil, nil
	vm.boundConnID, vm.attachErr = "", ""
	if unsub != nil {
		unsub()
	}
	if term != nil {
		// 解绑销毁阶段尽力关闭终端仿真器（仅关闭局部管道读端，不关闭底层 SSH PTY）。
		_ = term.Close()
	}
	if att != nil && att.Detach != nil {
		att.Detach()
	}
	if had && !vm.unmounted {
		vm.bump(revTerm)
	}
}
func (vm *termSessionVM) startTransfer(upload bool, remotePath string) {
	pick, method := vm.deps.PickLocalDir, pluginapi.TerminalSessionRPCSFTPDownload
	if upload {
		pick, method = vm.deps.PickLocalFile, pluginapi.TerminalSessionRPCSFTPUpload
	}
	if cid := vm.st.ActiveConnectionID; vm.h.hasRT && cid != "" && pick != nil {
		pid, dir := vm.h.nvCtx.PluginID, firstNonEmptyStr(vm.sftp.Path, "/")
		// 后台弹窗拾取本地路径，避免在主线程 OnClick 阻塞冻结响应式刷新并保留完整错误上报。
		vm.h.goGen(nil, 0, func() func() {
			if p, err := pick(pid); err != nil {
				vm.h.mgr.reportError(pid, err)
			} else if p != "" {
				var req any = pluginapi.SSHDownloadRequest{ConnectionID: cid, RemotePath: remotePath, LocalDir: p}
				if upload {
					req = pluginapi.SSHUploadRequest{ConnectionID: cid, LocalPath: p, RemoteDir: dir}
				}
				var view pluginapi.SSHTransferView
				if err := vm.h.rpc(method, req, &view); err != nil {
					vm.h.mgr.reportError(pid, err)
				} else {
					return func() {
						upsertItem(vm, &vm.st.Transfers, view, func(t pluginapi.SSHTransferView) string { return t.TransferID }, revSFTP)
					}
				}
			}
			return nil
		})
	}
}
func (vm *termSessionVM) callRPC(method string, req, dst any, onOK func()) {
	if vm.h.hasRT {
		vm.h.goGen(nil, 0, func() func() {
			if err := vm.h.rpc(method, req, dst); err != nil {
				vm.h.mgr.reportError(vm.h.nvCtx.PluginID, err)
				return nil
			}
			return onOK
		})
	}
}
func (vm *termSessionVM) bump(ks ...int) {
	for _, k := range ks {
		bumpRev(vm.rev[k])
	}
}
func barRow(key string, h float32, body func(), extra ...s.Attr) ui.Element {
	attrs := append([]s.Attr{s.Width(s.Fill), s.Height(h), s.Padding(0, theme.Space8), s.Gap(theme.Space6), s.Align(s.Center), s.NoShrink(true)}, extra...)
	return ui.Row().Key(key).Style(attrs...).Children(body)
}
func microText[T ui.StringValue](txt T, col func() s.Color, extra ...s.Attr) ui.Element {
	return ui.Text(txt).Style(append([]s.Attr{s.FontSize(theme.FontMicro), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(col)}, extra...)...)
}
func (vm *termSessionVM) findSession(connID string) *pluginapi.SSHConnectionRef {
	if i := slices.IndexFunc(vm.st.Sessions, func(ss pluginapi.SSHConnectionRef) bool { return ss.ConnectionID == connID }); i >= 0 {
		return &vm.st.Sessions[i]
	}
	return nil
}
func upsertItem[T any](vm *termSessionVM, list *[]T, item T, idOf func(T) string, revKey int) {
	id := idOf(item)
	if id == "" {
		return
	}
	if i := slices.IndexFunc(*list, func(cur T) bool { return idOf(cur) == id }); i >= 0 {
		(*list)[i] = item
	} else {
		*list = append(*list, item)
	}
	vm.bump(revKey)
}
func (vm *termSessionVM) setApprovals(list []pluginapi.SSHApprovalView) {
	vm.st.Approvals = list
	next := make(map[string]*ui.Signal[string], len(list))
	for _, a := range list {
		if next[a.ApprovalID] = vm.approvalEd[a.ApprovalID]; next[a.ApprovalID] == nil {
			next[a.ApprovalID] = ui.NewSignal(a.Command)
		}
	}
	vm.approvalEd = next
	vm.bump(revBanner)
}
func termBtn(key string, label func() string, icon *ui.SVG, tone action.ButtonTone, onClick func()) {
	action.Button(action.ButtonSpec{Key: key, Label: label, Icon: icon, Tone: tone, Size: action.SizeXS, OnClick: onClick})
}

// buildNativeTerminalTheme 按 theme.Reader() 与连续 DarkMix 派生 16 色终端色板，零静态 theme.Palette 值参数。
func buildNativeTerminalTheme(r ui.Reader[theme.Palette]) *terminal.Theme {
	p := r.Peek()
	mix, cyan := kit.QuantizedDarkMix(p.DarkMix), theme.AccentBlue.MixOklab(theme.AccentEmerald, 0.50)
	br := func(c s.Color) s.Color { return c.MixOklab(p.Ink, theme.Lerp(0.14, 0.22, mix)) }
	return &terminal.Theme{
		Background: p.Shell, Foreground: p.Ink, Cursor: p.Ink, CursorText: p.Shell, Selection: p.Ink.Alpha(theme.Lerp(0.12, 0.16, mix)),
		Palette: [16]s.Color{
			p.Shell.MixOklab(p.Ink, 0.22), p.Danger, p.Ok, p.Warning, theme.AccentBlue, theme.AccentViolet, cyan, p.InkMuted,
			p.InkFaint, br(p.Danger), br(p.Ok), br(p.Warning), br(theme.AccentBlue), br(theme.AccentViolet), br(cyan), p.Ink,
		},
	}
}
func resolveTermFont(deps TerminalSurfaceDeps) terminal.Font {
	f, z := "", float32(0)
	if deps.TerminalFont != nil {
		f, z = deps.TerminalFont()
	}
	if z <= 0 {
		z = 13
	}
	return terminal.Font{Family: firstNonEmptyStr(f, "monospace"), Size: z, LineHeight: 1.2}
}
