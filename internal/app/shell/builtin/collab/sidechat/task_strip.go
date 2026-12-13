// task_strip.go 实现对齐 Electron TaskStrip 的轻量化无边框回执行（含排队态立即执行/撤回回填/移除与失败中断态重试/移除）。
package sidechat

import (
	"context"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/core/agent/delivery"
	"plume/internal/infra/locales"
	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/icons"
	"plume/internal/ui/tokens/theme"
)

const recentCompletedTasksKept = 3

func (p *Plugin) isTaskDismissed(taskID string) bool {
	return p.dismissedTasks[taskID]
}

func (p *Plugin) dismissTask(taskID string) {
	if strings.TrimSpace(taskID) == "" {
		return
	}
	if p.dismissedTasks == nil {
		p.dismissedTasks = map[string]bool{}
	}
	p.dismissedTasks[taskID] = true
	p.notifyDomains(kit.DomainPanel)
}

func isInterruptedCancel(tk delivery.ChildTask) bool {
	return tk.Status == delivery.ChildTaskCancelled && (tk.CancelledBy == "stop" || tk.CancelledBy == "parent_stop")
}

func (p *Plugin) visibleChildTasks(childID string) []delivery.ChildTask {
	if p.app == nil || p.app.RT.Collab.ChildTasks() == nil || childID == "" {
		return nil
	}
	all := p.app.RT.Collab.ChildTasks().ListForChild(childID)
	if len(all) == 0 {
		return nil
	}

	var recentDone []delivery.ChildTask
	var active []delivery.ChildTask
	for _, tk := range all {
		if p.isTaskDismissed(tk.ID) {
			continue
		}
		switch tk.Status {
		case delivery.ChildTaskQueued, delivery.ChildTaskRunning:
			active = append(active, tk)
		case delivery.ChildTaskDone, delivery.ChildTaskFailed:
			recentDone = append(recentDone, tk)
		case delivery.ChildTaskCancelled:
			if isInterruptedCancel(tk) {
				recentDone = append(recentDone, tk)
			}
		}
	}
	if len(recentDone) > recentCompletedTasksKept {
		recentDone = recentDone[len(recentDone)-recentCompletedTasksKept:]
	}
	shown := make([]delivery.ChildTask, 0, len(recentDone)+len(active))
	shown = append(shown, recentDone...)
	shown = append(shown, active...)
	return shown
}

// buildTaskStrip 在侧边聊天转录与输入框之间渲染无边框、无底色的极简回执行（对齐 Electron TaskStrip.tsx）：
// 仅保留最近 3 条已收场（完成/失败/随主会话中断）+ 全部排队/运行中任务，操作按钮仅在悬停时显露。
func (p *Plugin) buildTaskStrip(m locales.Messages, parentID, childID string) {
	if p.app == nil || p.app.RT.Collab.ChildTasks() == nil || childID == "" {
		return
	}
	r := theme.Reader()
	readTr := readSideMessages(currentUIContext(), m)
	revSig := p.mountUISignal()
	taskIDsMemo := ui.NewMemoFunc(func() []string {
		_ = revSig.Get()
		_ = p.app.Signals.Watch(kit.DomainPanel)
		shown := p.visibleChildTasks(childID)
		if len(shown) == 0 {
			return nil
		}
		ids := make([]string, len(shown))
		for i, tk := range shown {
			ids[i] = tk.ID
		}
		return ids
	}, slices.Equal)

	ui.Show(func() bool { return len(taskIDsMemo.Get()) > 0 }, func() {
		// 对齐 Electron side-chat.css `.plume-side-tasks-list`：窄栏铺满、宽栏按 ChatMaxWidth 居中，左右 8px、底 4px。
		ui.Row().Key("sidechat-taskstrip-"+childID).Style(
			s.Width(s.Fill), s.NoShrink(true), s.Justify(s.Center),
		).Children(func() {
			ui.Column().Style(
				s.Grow(1), s.MinWidth(0), s.MaxWidth(p.app.ChatMaxWidth()),
				s.Padding(0, theme.Space8, theme.Space4, theme.Space8), s.Gap(1),
			).Children(func() {
				ui.For(taskIDsMemo, func(id string) string { return id }, func(taskID string) {
					p.buildTaskStripRow(r, readTr, revSig, parentID, childID, taskID)
				})
			})
		})
	})
}

type taskStripSnap struct {
	task  delivery.ChildTask
	found bool
}

func (p *Plugin) findVisibleTask(childID, taskID string) (delivery.ChildTask, bool) {
	for _, tk := range p.visibleChildTasks(childID) {
		if tk.ID == taskID {
			return tk, true
		}
	}
	return delivery.ChildTask{}, false
}

func (p *Plugin) buildTaskStripRow(r ui.Reader[theme.Palette], readTr func() sideMessages, revSig *ui.Signal[uint64], parentID, childID, taskID string) {
	snapMemo := ui.NewMemo(func() taskStripSnap {
		_ = revSig.Get()
		_ = p.app.Signals.Watch(kit.DomainPanel)
		tk, ok := p.findVisibleTask(childID, taskID)
		return taskStripSnap{task: tk, found: ok}
	})
	titleFn := func() string {
		tk := snapMemo.Get().task
		if title := strings.TrimSpace(tk.Title); title != "" {
			return title
		}
		return strings.TrimSpace(tk.Instruction)
	}
	tipFn := func() string {
		tk := snapMemo.Get().task
		_, _, stText := taskRowMeta(tk.Status, theme.Palette{}, readTr())
		tip := titleFn() + "\n\n" + stText
		if errStr := strings.TrimSpace(tk.Error); errStr != "" {
			tip += ": " + errStr
		}
		return tip
	}

	row := ui.Row().Key("sidechat-task-row-"+taskID).Group().Style(
		s.Width(s.Fill), s.Align(s.Center),
		s.Padding(theme.Space4, theme.Space6), s.Gap(theme.Space6),
		s.Background(s.Transparent),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(s.Radius(cur.RSM), s.Hover(s.Background(cur.CardHover)))
		}),
		theme.HoverOf(r),
	).Tooltip(tipFn)

	row.Children(func() {
		ui.DynamicOn(func() delivery.ChildTaskStatus { return snapMemo.Get().task.Status }, func(st delivery.ChildTaskStatus) {
			ic, _, _ := taskRowMeta(st, theme.Palette{}, sideMessages{})
			ui.Icon(ic).Style(
				s.Width(12), s.Height(12), s.NoShrink(true),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
					_, col, _ := taskRowMeta(st, cur, sideMessages{})
					return col
				})),
			)
		})
		ui.Text(titleFn).Style(
			s.FontSize(theme.FontLabel), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })),
			s.SingleLine(true), s.Grow(1), s.MinWidth(0),
		)

		ui.Show(func() bool { return snapMemo.Get().task.Status == delivery.ChildTaskQueued }, func() {
			buildTaskHoverIconBtn(r, "sidechat-task-runnow-"+taskID, icons.Play, func() string { return readTr().RunNowTaskTooltip() }, func() {
				if sn := snapMemo.Peek(); sn.found {
					p.runDispatchedTaskNow(parentID, sn.task)
				}
			})
			buildTaskHoverIconBtn(r, "sidechat-task-withdraw-"+taskID, icons.Undo, func() string { return readTr().CancelTaskTooltip() }, func() {
				if sn := snapMemo.Peek(); sn.found {
					p.withdrawDispatchedTask(parentID, sn.task)
				}
			})
			buildTaskHoverIconBtn(r, "sidechat-task-remove-"+taskID, icons.Close, func() string { return readTr().RemoveTaskTooltip() }, func() {
				p.cancelDispatchedTask(parentID, taskID)
				p.dismissTask(taskID)
			})
		})
		ui.Show(func() bool {
			tk := snapMemo.Get().task
			return tk.Status == delivery.ChildTaskFailed || isInterruptedCancel(tk)
		}, func() {
			buildTaskHoverIconBtn(r, "sidechat-task-retry-"+taskID, icons.RotateCcw, func() string { return readTr().RetryTaskTooltip() }, func() {
				if sn := snapMemo.Peek(); sn.found {
					p.retryDispatchedTask(parentID, sn.task)
				}
			})
			buildTaskHoverIconBtn(r, "sidechat-task-dismiss-"+taskID, icons.Close, func() string { return readTr().RemoveTaskTooltip() }, func() {
				p.dismissTask(taskID)
			})
		})
	})
}

func buildTaskHoverIconBtn(r ui.Reader[theme.Palette], key string, icon *ui.SVG, labelFn func() string, onClick func()) {
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        key,
		Label:      labelFn,
		Tooltip:    labelFn,
		Tone:       primitive.ToneBare,
		Radius:     primitive.RadiusXS,
		Width:      18,
		Height:     18,
		Justify:    s.Center,
		ShrinkZero: true,
		ExtraStyle: []s.Attr{
			s.Opacity(0),
			s.GroupHover(s.Opacity(1)),
			s.GroupFocusWithin(s.Opacity(1)),
			theme.StyleOf(r, func(cur theme.Palette) s.Attr {
				return s.Of(
					s.Hover(s.Background(cur.Elevated), s.Opacity(1)),
					s.Focused(s.Background(cur.Elevated), s.Opacity(1)),
				)
			}),
			theme.HoverOf(r),
		},
		OnClick: onClick,
		Children: func(_ primitive.InteractiveState) {
			ui.Icon(icon).Style(s.Width(11), s.Height(11), s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.InkMuted })))
		},
	})
}

func (p *Plugin) cancelDispatchedTask(parentID, taskID string) {
	if p.app == nil {
		return
	}
	if p.app.RT.Collab.ChildTasks() != nil {
		p.app.RT.Collab.ChildTasks().Cancel(taskID, "user")
	}
	if p.app.RT.Data.Store != nil && strings.TrimSpace(parentID) != "" {
		_ = p.app.RT.Data.Store.RemoveQueueItem(context.Background(), parentID, taskID)
	}
	if v := p.app.Views[parentID]; v != nil {
		if p.shellHost.RemoveQueueItem != nil {
			p.shellHost.RemoveQueueItem(v, taskID)
		} else {
			kept := v.Queue[:0]
			for _, it := range v.Queue {
				if it.ID != taskID {
					kept = append(kept, it)
				}
			}
			v.Queue = kept
			v.QueueOpGen++
		}
	}
}

func (p *Plugin) runDispatchedTaskNow(parentID string, tk delivery.ChildTask) {
	if p.app == nil || strings.TrimSpace(parentID) == "" {
		return
	}
	v := p.ensureSessionView(parentID)
	if p.shellHost.SendQueueItemNow != nil && v != nil {
		p.shellHost.SendQueueItemNow(v, tk.ID)
		if p.app.RT.Collab.ChildTasks() != nil {
			p.app.RT.Collab.ChildTasks().MarkRunning(tk.ID)
		}
		return
	}
	if p.app.RT.Data.Store != nil {
		_ = p.app.RT.Data.Store.RemoveQueueItem(context.Background(), parentID, tk.ID)
	}
	if v != nil {
		kept := v.Queue[:0]
		for _, it := range v.Queue {
			if it.ID != tk.ID {
				kept = append(kept, it)
			}
		}
		v.Queue = kept
		v.QueueOpGen++
	}
	if p.app.RT.Collab.ChildTasks() != nil {
		p.app.RT.Collab.ChildTasks().MarkRunning(tk.ID)
	}
	text := strings.TrimSpace(tk.Instruction)
	if text == "" {
		text = strings.TrimSpace(tk.Title)
	}
	if text != "" {
		p.sendToSessionView(parentID, text, nil, nil)
	}
	p.notifyDomains(kit.DomainPanel, kit.DomainChat)
}

func (p *Plugin) withdrawDispatchedTask(parentID string, tk delivery.ChildTask) {
	p.cancelDispatchedTask(parentID, tk.ID)
	draft := strings.TrimSpace(tk.Instruction)
	if draft == "" {
		draft = strings.TrimSpace(tk.Title)
	}
	if draft == "" || strings.TrimSpace(tk.ChildID) == "" {
		p.notifyDomains(kit.DomainPanel)
		return
	}
	if paneID := p.paneIDForSideSession(tk.ChildID); paneID != "" {
		if cp := p.childPane.Pane(paneID); cp != nil {
			cp.SessionID = tk.ChildID
			cp.Composer.Input = draft
			cp.Composer.PendingDraft = draft
			cp.Composer.PendingDraftSet = true
			cp.Composer.PendingFocus = true
			cp.Composer.PendingFocusEnd = true
			if cp.Composer.InputHandle != (ui.Element{}) {
				cp.Composer.InputHandle.Focus()
			}
		}
	}
	p.notifyDomains(kit.DomainPanel, kit.DomainComposer)
}

func (p *Plugin) paneIDForSideSession(sideID string) string {
	sid := strings.TrimSpace(sideID)
	if sid == "" {
		return ""
	}
	p.mu.RLock()
	bs := p.bindings
	p.mu.RUnlock()
	for panelTabID, bindingTabID := range p.panelTabBindings {
		if bs != nil {
			if b, ok := bs.Get(bindingTabID); ok && b.SideID() == sid {
				return sideChatPaneID(panelTabID)
			}
		}
	}
	if p.app != nil {
		if active := p.app.ActivePanelTab(); active != nil && p.sideIDForPanelTab(active.Id) == sid {
			return sideChatPaneID(active.Id)
		}
	}
	return ""
}

func (p *Plugin) retryDispatchedTask(parentID string, tk delivery.ChildTask) {
	if p.app == nil || strings.TrimSpace(parentID) == "" {
		return
	}
	p.dismissTask(tk.ID)
	inst := strings.TrimSpace(tk.Instruction)
	if inst == "" {
		if p.shellHost.ContinueSession != nil {
			p.shellHost.ContinueSession(parentID)
		}
		return
	}
	ctrl := &appParentController{plugin: p}
	item, err := ctrl.EnqueueFromChild(context.Background(), parentID, tk.ChildID, tk.Title, inst)
	if err != nil {
		return
	}
	p.app.RT.Collab.ChildTasks().Enqueue(delivery.ChildTask{
		ID:          item.ID,
		ParentID:    parentID,
		ChildID:     tk.ChildID,
		Title:       tk.Title,
		Instruction: inst,
		Status:      delivery.ChildTaskQueued,
	})
}

func taskRowMeta(st delivery.ChildTaskStatus, cur theme.Palette, tr sideMessages) (*ui.SVG, s.Color, string) {
	switch st {
	case delivery.ChildTaskRunning:
		return icons.RefreshCw, cur.InkMuted, tr.TaskStatusRunning()
	case delivery.ChildTaskDone:
		return icons.Check, cur.Ok, tr.TaskStatusDone()
	case delivery.ChildTaskFailed:
		return icons.TriangleAlert, cur.Danger, tr.TaskStatusFailed()
	case delivery.ChildTaskCancelled:
		return icons.Close, cur.InkFaint, tr.TaskStatusCancelled()
	default:
		return icons.Clock, cur.InkFaint, tr.TaskStatusQueued()
	}
}
