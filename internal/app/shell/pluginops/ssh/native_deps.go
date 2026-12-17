// native_deps.go 装配 SSH 独立页原生视图回调（NativeDeps）、右侧运维助手会话与投递，
// 以及遵循 CallUI 主线程边界与并发安全的本地文件/目录选择器手势授权入口。
package ssh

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
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	viewsssh "plume/internal/app/state/extensions/views/ops/ssh"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
	opsssh "plume/internal/plugin/builtin/ops/ssh"
	"plume/internal/plugin/runtime/capext/sshhost"
	"plume/internal/ui/engines/pluginsurface"
)

// NativeDeps 构造注入 viewsssh.BuildPage 的受控回调集合，并绑定当前页面的设置订阅与助手窗格卸载清理。
// 须在 UI 主线程的页面渲染上下文中调用。
func (h *Host) NativeDeps(v pluginsurface.View) viewsssh.Deps {
	pluginID := cmp.Or(strings.TrimSpace(v.PluginID), opsssh.PluginID)
	pageCtx := ui.Current()
	var assistantPane AssistantPane
	if h != nil && h.newAssistantPane != nil {
		assistantPane = h.newAssistantPane()
	}
	settingsRev := ui.NewSignal(uint64(0))
	var pageUnmounted atomic.Bool
	var unsubSettings func()
	if v.Subscribe != nil {
		unsubSettings = v.Subscribe(func(topic string, _ json.RawMessage) {
			if topic == "terminal_session.settings_updated" {
				settingsRev.Set(settingsRev.Peek() + 1)
			}
		})
	}
	ui.OnCleanup(func() {
		pageUnmounted.Store(true)
		if unsubSettings != nil {
			unsubSettings()
		}
		if assistantPane.ReleaseAll != nil {
			assistantPane.ReleaseAll()
		}
	})
	return viewsssh.Deps{
		BuildTerminal: func(connectionID string) {
			h.BuildTerminal(h.manager(), v, pluginID, connectionID, settingsRev)
		},
		BuildAssistant: func(headerSlot, emptySlot, aboveComposerSlot func()) {
			if h == nil || h.closed.Load() || assistantPane.Build == nil {
				return
			}
			sid := h.ensureAssistantSession()
			if sid == "" {
				return
			}
			assistantPane.Build(AssistantPaneOptions{
				PaneID:            AssistantPaneID,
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
			mgr := h.manager()
			if mgr == nil {
				return ""
			}
			curTerm := mgr.GetHostedTerminal(pluginID, connectionID)
			if curTerm == nil {
				return ""
			}
			var store *sshhost.Store
			if svc := h.Service(); svc != nil {
				store = svc.Store()
			}
			return sshhost.TrimAndRedactTerminalTail(store, curTerm.Text(), maxLines)
		},
		SendAssistantPrompt: func(text string) bool {
			return h.sendAssistantPrompt(assistantPane, text)
		},
		PickLocalPaths: func(opts viewsssh.LocalPathPickOptions, done func([]string, error)) {
			h.PickLocalPathsAsync(pageCtx, pluginID, opts, func(paths []string, err error) {
				if pageUnmounted.Load() {
					return
				}
				if done != nil {
					done(paths, err)
				}
			})
		},
		AuthorizeDroppedFiles: func(paths []string) ([]string, error) {
			svc, err := h.requireService()
			if err != nil {
				return nil, err
			}
			return svc.AuthorizeLocalFiles(pluginID, paths)
		},
		ExportTemplate: func(absDir string, done func(string, error)) {
			if done == nil {
				return
			}
			svc, err := h.requireService()
			if err != nil {
				done("", err)
				return
			}
			lease := h.Lease(pluginID)
			appRT := h.rt
			lifeCtx := h.lifeCtx()
			closedFlag := &h.closed
			spawn(appRT, func() {
				if closedFlag.Load() || lifeCtx.Err() != nil {
					postToUI(pageCtx, appRT, true, func() {
						if !pageUnmounted.Load() {
							done("", closedOrCtxErr(closedFlag.Load(), lifeCtx))
						}
					})
					return
				}
				out, exportErr := svc.ExportTemplateToAuthorizedDir(lease, absDir, "ssh-hosts-template.xlsx")
				postToUI(pageCtx, appRT, true, func() {
					if !pageUnmounted.Load() {
						done(out, exportErr)
					}
				})
			})
		},
		PrepareBatch: func(hostIDs []string, command string) (viewsssh.BatchSnapshot, error) {
			svc, err := h.requireService()
			if err != nil {
				return viewsssh.BatchSnapshot{}, err
			}
			raw, err := svc.PrepareBatchJSON(h.Lease(pluginID), hostIDs, command)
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
			svc, err := h.requireService()
			if err != nil {
				done(nil, err)
				return
			}
			rawSnap, err := json.Marshal(snap)
			if err != nil {
				done(nil, err)
				return
			}
			lease := h.Lease(pluginID)
			lifeCtx := h.lifeCtx()
			appRT := h.rt
			closedFlag := &h.closed
			spawn(appRT, func() {
				if closedFlag.Load() || lifeCtx.Err() != nil {
					postToUI(pageCtx, appRT, true, func() {
						if !pageUnmounted.Load() {
							done(nil, closedOrCtxErr(closedFlag.Load(), lifeCtx))
						}
					})
					return
				}
				rawRes, execErr := svc.ExecuteBatchJSON(lifeCtx, lease, rawSnap)
				var out []viewsssh.BatchResult
				if len(rawRes) > 0 {
					// 若服务端返回了部分脱敏结果则尽力反序列化展示，错误仍由 execErr 原样透传。
					_ = json.Unmarshal(rawRes, &out)
				}
				postToUI(pageCtx, appRT, true, func() {
					if !pageUnmounted.Load() {
						done(out, execErr)
					}
				})
			})
		},
		NotifyToast: func(text string, isError bool) {
			if h == nil || h.app == nil {
				return
			}
			kind := ""
			if isError {
				kind = "error"
			}
			h.app.PushToast(ui.Toast{Title: text, Type: kind})
		},
		CopyText: func(text string) error {
			if h == nil || h.app == nil || h.app.Host.WriteClipboardText == nil {
				return errors.New("clipboard writer unavailable")
			}
			h.app.Host.WriteClipboardText(text)
			return nil
		},
	}
}

var sshAssistantStandaloneSeq atomic.Uint64

// ensureAssistantSession 惰性创建或复用 plume.ssh 专属独立 AI 运维助手隐藏会话（Owner="plume.ssh"，绝不进主侧栏）。
// 仅复用未归档且视图仍存活的助手会话；存在持久化存储但建库失败时直接报真实错误并返回空 ID，严禁伪造内存记录。
func (h *Host) ensureAssistantSession() string {
	if h == nil || h.app == nil || h.closed.Load() {
		return ""
	}
	for _, sess := range h.app.Sessions {
		if sess.Owner != opsssh.AssistantOwnerID || sess.Archived {
			continue
		}
		if v, _ := h.app.EnsureSessionView(sess.ID); v != nil {
			return sess.ID
		}
	}
	modelID := ""
	if m, ok := h.app.ActiveModel(); ok {
		modelID = m.Id
	}
	var created session.Summary
	if h.rt != nil && h.rt.Data != nil && h.rt.Data.Store != nil {
		sum, err := h.rt.Data.Store.CreateWithOptions(h.lifeCtx(), session.CreateOptions{
			Owner: opsssh.AssistantOwnerID,
			Model: modelID,
			Title: "SSH Ops Assistant",
		})
		if err != nil {
			log.Printf("plume: create ssh ops assistant session failed: %v", err)
			h.app.PushToast(ui.Toast{Title: locales.AppHistoryUpdateFailedToast(err.Error()), Type: "error"})
			return ""
		}
		created = sum
	} else {
		now := time.Now().UnixMilli()
		created = session.Summary{
			ID:        fmt.Sprintf("ssh-ops-%d-%d", now, sshAssistantStandaloneSeq.Add(1)),
			Owner:     opsssh.AssistantOwnerID,
			Model:     modelID,
			Title:     "SSH Ops Assistant",
			CreatedAt: now,
			UpdatedAt: now,
		}
	}
	view, createdView := h.app.EnsureSessionView(created.ID)
	if view == nil {
		return ""
	}
	if !h.app.InsertSessionSummary(created, len(h.app.Sessions)) {
		if _, exists := h.app.FindSession(created.ID); !exists {
			if createdView {
				view.Disposed = true
				h.app.DetachSessionView(created.ID, view)
			}
			return ""
		}
	}
	return created.ID
}

func (h *Host) sendAssistantPrompt(cp AssistantPane, msgText string) bool {
	if h == nil || h.app == nil || h.closed.Load() || strings.TrimSpace(msgText) == "" {
		return false
	}
	sid := h.ensureAssistantSession()
	if sid == "" {
		return false
	}
	view, _ := h.app.EnsureSessionView(sid)
	if view == nil {
		return false
	}
	sent := false
	if h.sendToAssistantView != nil {
		sent = h.sendToAssistantView(view, msgText, commands.DeliveryDefault)
	}
	drafted := false
	if !sent && cp.Pane != nil {
		if p := cp.Pane(AssistantPaneID); p != nil && p.Composer != nil {
			p.Composer.Input = msgText
			p.Composer.PendingDraft = msgText
			p.Composer.PendingDraftSet = true
			h.app.Signals.Notify(kit.DomainComposer)
			drafted = true
		}
	}
	if (sent || drafted) && cp.FocusComposer != nil {
		cp.FocusComposer(AssistantPaneID)
	}
	return sent || drafted
}

// PickLocalPathAsync 在受控后台协程弹出系统文件或目录选择器并登记单次手势授权路径，经 RT.Dispatch 回主线程回调。
// 可从后台协程安全调用（严禁调用 ui.Current()，读取宿主选择器回调经 CallUI 回到主线程，弹出对话框始终在后台执行）。
func (h *Host) PickLocalPathAsync(pluginID string, directory bool, done func(string, error)) {
	if done == nil {
		return
	}
	h.PickLocalPathsAsync(nil, pluginID, viewsssh.LocalPathPickOptions{Directory: directory}, func(paths []string, err error) {
		if len(paths) == 0 {
			done("", err)
			return
		}
		done(paths[0], err)
	})
}

// PickLocalPathsAsync 在受控后台协程弹出系统单选/多选文件或目录选择器，并在用户确认后登记宿主手势授权路径。
// 当 c 非空时视为已在主线程直接读取对话框回调；当 c 为空时经 RT.CallUI 短暂回主线程读取对话框回调，严禁阻塞 UI 线程。
func (h *Host) PickLocalPathsAsync(
	c *ui.Context,
	pluginID string,
	opts viewsssh.LocalPathPickOptions,
	done func([]string, error),
) {
	if done == nil {
		return
	}
	svc, err := h.requireService()
	if err != nil {
		done(nil, err)
		return
	}
	title := cmp.Or(strings.TrimSpace(opts.Title), locales.SshSftpUpload())
	missingErr := "file dialog unavailable"
	if opts.Directory {
		title = cmp.Or(strings.TrimSpace(opts.Title), locales.SshSftpDownload())
		missingErr = "directory dialog unavailable"
	}
	dlgOpts := mygo.OpenDialogOptions{
		Title:     title,
		Directory: opts.Directory,
		Multiple:  !opts.Directory && opts.Multiple,
	}
	if !opts.Directory && len(opts.Extensions) > 0 {
		dlgOpts.Filters = []mygo.FileFilter{{
			Name:       cmp.Or(strings.TrimSpace(opts.FilterName), "Files"),
			Extensions: opts.Extensions,
		}}
	}

	app := h.app
	appRT := h.rt
	lifeCtx := h.lifeCtx()
	closedFlag := &h.closed

	// c != nil 说明当前位于 UI 渲染/事件主线程，可直接读取对话框句柄避免在主线程上重入 CallUI。
	if c != nil {
		dlg := resolveLocalDialog(app, opts.Directory)
		if dlg == nil {
			done(nil, errors.New(missingErr))
			return
		}
		spawn(appRT, func() {
			runLocalDialogAndAuthorize(c, appRT, lifeCtx, closedFlag, svc, pluginID, opts.Directory, dlg, dlgOpts, done)
		})
		return
	}

	spawn(appRT, func() {
		if closedFlag.Load() || lifeCtx.Err() != nil {
			done(nil, closedOrCtxErr(closedFlag.Load(), lifeCtx))
			return
		}
		var dlg func(mygo.OpenDialogOptions) ([]string, error)
		if app != nil {
			// 因为后台协程严禁直接访问主线程 *state.App 字段，所以经有界 CallUI 仅读取对话框函数指针并立即退出主线程。
			if !appRT.CallUI(lifeCtx, func() {
				dlg = resolveLocalDialog(app, opts.Directory)
			}) {
				done(nil, closedOrCtxErr(closedFlag.Load(), lifeCtx))
				return
			}
		}
		if dlg == nil {
			postToUI(nil, appRT, true, func() { done(nil, errors.New(missingErr)) })
			return
		}
		runLocalDialogAndAuthorize(nil, appRT, lifeCtx, closedFlag, svc, pluginID, opts.Directory, dlg, dlgOpts, done)
	})
}

func resolveLocalDialog(app *state.App, directory bool) func(mygo.OpenDialogOptions) ([]string, error) {
	if app == nil {
		return nil
	}
	if directory {
		return app.Host.OpenDirDialog
	}
	return app.Host.OpenFileDialog
}

func runLocalDialogAndAuthorize(
	c *ui.Context,
	appRT *state.Runtime,
	lifeCtx context.Context,
	closedFlag *atomic.Bool,
	svc *sshhost.Service,
	pluginID string,
	directory bool,
	dlg func(mygo.OpenDialogOptions) ([]string, error),
	dlgOpts mygo.OpenDialogOptions,
	done func([]string, error),
) {
	paths, err := dlg(dlgOpts)
	if err != nil {
		postToUI(c, appRT, true, func() { done(nil, err) })
		return
	}
	if closedFlag.Load() || lifeCtx.Err() != nil {
		postToUI(c, appRT, true, func() { done(nil, closedOrCtxErr(closedFlag.Load(), lifeCtx)) })
		return
	}
	authorized, authErr := svc.AuthorizeLocalPaths(pluginID, directory, paths)
	postToUI(c, appRT, true, func() { done(authorized, authErr) })
}

func closedOrCtxErr(closed bool, ctx context.Context) error {
	if closed {
		return sshhost.ErrServiceClosed
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return context.Canceled
}
