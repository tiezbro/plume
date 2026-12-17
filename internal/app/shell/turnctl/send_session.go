// send_session.go 提供面向插件与内部命令的定向会话消息发送、一次性文本推理以及带分支同步屏障的面板工作区同步闭包。
package turnctl

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	setproviders "plume/internal/app/settings/providers"
	"plume/internal/app/shell/turnhost"
	"plume/internal/app/state"
	"plume/internal/core/agent"
	"plume/internal/core/commands"
	"plume/internal/core/llm"
	"plume/internal/core/session"
)

// SendToSession 在 UI 主线程按指定投递模式向目标会话发送结构化文本消息；
// 直接消费 SendMessageToViewWithDelivery 返回的受理布尔结果（不再靠消息数或队列长度猜测），
// 拒绝时返回明确错误，受理后按既有规则返回 turn-<sid>-<id> 轮次标识。
func (t *Controller) SendToSession(sessionID, text string, deliver commands.Delivery) (string, error) {
	if t == nil || t.App == nil || t.App.RT == nil || t.App.RT.Agent == nil || isRuntimeClosed(t.App.RT) {
		return "", errors.New("turn controller unavailable")
	}
	if strings.TrimSpace(text) == "" {
		return "", errors.New("message text must not be empty")
	}
	switch deliver {
	case commands.DeliveryDefault, commands.DeliverySteer, commands.DeliveryFollowUp:
	default:
		return "", fmt.Errorf("unsupported delivery mode %q", deliver)
	}

	a := t.App
	sid := strings.TrimSpace(sessionID)
	allowCreate := sid == ""
	var (
		v           *state.SessionView
		createdView bool
	)
	if sid == "" {
		sid = a.CurrentID
		v = a.CurrentView()
	} else {
		v = a.Views[sid]
	}

	if _, ok := a.ModelForSession(sid); !ok {
		return "", errors.New("no available model for target session")
	}
	if fc := a.AgentRuntime.Workflow.FileChanges; (v != nil && (v.Disposed || v.Loading || v.Truncating || v.Compacting)) ||
		(fc != nil && fc.Lock.IsUndoing()) {
		return "", errors.New("target session is busy and cannot accept message")
	}
	if sid != "" && v == nil {
		if a.Views == nil {
			a.Views = map[string]*state.SessionView{}
		}
		v = &state.SessionView{Id: sid, GroupExpanded: map[string]bool{}, QnavHovered: -1}
		a.Views[sid] = v
		createdView = true
	}

	if !t.SendMessageToViewWithDelivery(v, allowCreate, text, nil, nil, deliver, deliver == commands.DeliveryFollowUp) {
		if createdView && a.Views[sid] == v {
			delete(a.Views, sid)
		}
		return "", errors.New("target session rejected message delivery")
	}
	if v == nil && allowCreate {
		v = a.Draft
	}
	viewID := sid
	if v != nil {
		viewID = cmp.Or(v.Id, sid)
		if len(v.Messages) > 0 {
			return fmt.Sprintf("turn-%s-%d", viewID, v.Messages[len(v.Messages)-1].Id), nil
		}
	}
	return fmt.Sprintf("turn-%s-%d", viewID, time.Now().UnixNano()), nil
}

// RunOneshotText 经统一 TurnEngine 执行单次文本生成并返回文本、用量与错误；
// 非外部引擎分支通过 Runtime.CallUI 切回主线程构造模型与计费快照，外部引擎直接走 Runner。
func (t *Controller) RunOneshotText(
	ctx context.Context,
	model state.ComposerModel,
	sessionID, cwd, systemPrompt, userPrompt string,
) (string, pluginapi.EngineTurnUsage, error) {
	if t == nil || t.App == nil {
		return "", pluginapi.EngineTurnUsage{}, errors.New("turn controller unavailable")
	}
	ctx = cmp.Or(ctx, context.Background())
	a := t.App
	var (
		store     *session.Store
		turnAgent *agent.Kernel
	)
	if a.RT != nil {
		if a.RT.Data != nil {
			store = a.RT.Data.Store
		}
		turnAgent = a.RT.Agent
	}
	var (
		turnModel agent.Model
		pricing   *llm.ModelPricing
	)
	if !model.EngineMeta().IsExternalEngine() {
		if !a.RT.CallUI(ctx, func() {
			turnModel = setproviders.CreateTurnModel(a, model)
			pricing = t.resolveModelPricing(model)
		}) {
			return "", pluginapi.EngineTurnUsage{}, cmp.Or(ctx.Err(), errors.New("ui thread unavailable"))
		}
	}
	eng := t.TurnEngineFor(model, store, turnAgent, turnModel, pricing, nil)
	return eng.RunOneshotText(ctx, sessionID, cwd, model.ModelID, systemPrompt, userPrompt)
}

// MakeSyncOpenPanelsWithBarrier 构造带分支变更探测与会话同步屏障联动的面板工作区同步回调；须在主线程调用。
// 检测到当前会话工作区 Git 分支切换时触发 notifyBranchMutated（未注入时默认通过 SyncBarrier 上报 .git/HEAD 变更）。
func (t *Controller) MakeSyncOpenPanelsWithBarrier(
	syncPanels func(bool),
	notifyBranchMutated func(string),
) func(bool) {
	lastBranch := map[string]string{}
	return func(force bool) {
		if syncPanels != nil {
			syncPanels(force)
		}
		if t == nil || t.App == nil {
			return
		}
		a := t.App
		cwd := a.CurrentSessionCWD()
		if cur := a.Workspace.BranchCache[cwd].Current; cwd != "" && cur != "" {
			if prev, seen := lastBranch[cwd]; seen && prev != cur {
				if notifyBranchMutated != nil {
					notifyBranchMutated(cwd)
				} else if b := t.SyncBarrier(); b != nil {
					b.OnWorkspaceMutated(cwd, ".git/HEAD")
				}
			}
			lastBranch[cwd] = cur
		}
		turnhost.OnWorkspaceOrSessionChanged(a, a.CurrentID, cwd)
	}
}
