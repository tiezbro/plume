// session_model_memory.go 实现窗格模型与思考档位选择、引擎锁检查和切换确认。
package modelmenu

import (
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

func (a *view) paneSessionID(cp *state.ChatPane) string {
	if cp != nil {
		return cp.SessionID
	}
	return a.app.ActiveSessionID()
}

// modelIndexForPane 返回指定聊天窗格当前应生效的模型下标。
func (a *view) modelIndexForPane(cp *state.ChatPane) int {
	return a.app.ModelIndexForSession(a.paneSessionID(cp))
}

// modelForPane 按目标聊天窗格解析应展示与使用的模型。
func (a *view) modelForPane(cp *state.ChatPane) (state.ComposerModel, bool) {
	idx := a.modelIndexForPane(cp)
	models := a.app.Models
	if idx < 0 || idx >= len(models) {
		return state.ComposerModel{}, false
	}
	return models[idx], true
}

func (a *view) thinkingEffortForPane(cp *state.ChatPane) llm.ThinkingEffort {
	return a.app.ThinkingEffortForSession(a.paneSessionID(cp))
}

func (a *view) sessionIsConnectingOrRetrying(sessionID string) bool {
	view := a.app.Draft
	if sessionID != "" {
		view = a.app.Views[sessionID]
	}
	if view == nil || view.Cancel == nil || len(view.Messages) == 0 {
		return false
	}
	last := view.Messages[len(view.Messages)-1]
	if last.Mine || last.Done {
		return false
	}
	return last.Retry != nil || (last.Text == "" && last.Thinking == "" && len(last.ToolCalls) == 0)
}

// saveSelection 将持久化交给会话控制器；单独挂载菜单时只应用内存选择。
func (a *view) saveSelection(id string, change session.ModelChange) bool {
	if a.host.SaveSelection != nil {
		return a.host.SaveSelection(id, change)
	}
	a.app.PatchSessionSummary(id, change.Apply)
	return true
}

func (a *view) selectModel(id string, index int, active bool) bool {
	chosen := a.app.Models[index]
	if id == "" {
		a.app.Composer.DraftModelID = chosen.Id
	} else if !a.saveSelection(id, session.ModelChange{Model: chosen.Id, HarnessID: chosen.EngineMeta().HarnessID(), UpdateHarness: true}) {
		return false
	}
	if active {
		a.app.ModelIdx = index
	}
	return true
}

// chooseModel 为当前激活窗格选择模型。
func (a *view) chooseModel(index int) {
	a.chooseModelForPane(a.app.ActivePane(), index)
}

// chooseModelForPane 为指定窗格所绑定的会话选择模型：
// - 在空白页选择：若首句正在连接/等重试弹确认重发，否则仅记为草稿临时选择（不改全局默认）；
// - 在已有会话选择：若正连接/等待重试弹确认重发，否则记入该会话独立模型，且仅在命中激活窗格时同步全局 ModelIdx。
func (a *view) chooseModelForPane(cp *state.ChatPane, index int) {
	models := a.app.Models
	if index < 0 || index >= len(models) {
		return
	}
	targetSID := a.paneSessionID(cp)
	curIdx := a.app.ModelIndexForSession(targetSID)
	chosen := models[index]
	// 已有消息的会话禁止跨外部执行引擎切换，避免割裂黑盒引擎的原生会话与工具账本。
	if !a.sessionEngineLockFor(targetSID).Allows(chosen) {
		return
	}
	if curIdx != index && a.sessionIsConnectingOrRetrying(targetSID) {
		win := a.app.WindowForPane(cp)
		win.Confirms.ModelSwitch = &state.ModelSwitchConfirmState{
			SessionID: targetSID,
			ModelIdx:  index,
			ModelID:   chosen.Id,
			ModelName: chosen.Name,
		}
		paneID := ""
		if cp != nil {
			paneID = cp.ID
		}
		win.SetConfirmTarget(paneID, targetSID)
		win.SyncConfirmDialogSignals()
		a.app.Signals.Notify(kit.DomainOverlays)
		return
	}
	a.selectModel(targetSID, index, cp == nil || a.app.IsActivePane(cp))
	a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) chooseThinkingEffortForCurrent(nextEffort llm.ThinkingEffort) {
	a.chooseThinkingEffortForPane(a.app.ActivePane(), nextEffort)
}

func (a *view) chooseThinkingEffortForPane(cp *state.ChatPane, nextEffort llm.ThinkingEffort) {
	targetSID := a.paneSessionID(cp)
	// 记录用户最近一次显式选择的档位：新会话未显式指定时继承它，实现跨会话记忆。
	a.app.LastChosenThinkingEffort = string(nextEffort)
	if targetSID == "" {
		a.app.Composer.DraftThinkingEffort = string(nextEffort)
		a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
		return
	}
	a.saveSelection(targetSID, session.ModelChange{ThinkingEffort: string(nextEffort)})
	a.app.Signals.Notify(kit.DomainComposer, kit.DomainOverlays)
}
