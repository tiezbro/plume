// model_resend.go 负责旧轮收敛之后按稳定模型 ID 截断并重发完整用户消息。
package turnctl

import (
	"slices"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/app/shell/turnhost/sessionops"
	"plume/internal/app/state"
)

// resendModel 只允许未绑定模型的旧会话使用请求中的显式选择，已改选的会话拒绝过期请求。
func (t *Controller) resendModel(id, requested string) (state.ComposerModel, bool) {
	a := t.App
	if requested == "" {
		return a.ModelForSession(id)
	}
	row, _ := a.FindSession(id)
	if row.Model != "" && row.Model != requested || id == "" && a.Composer.DraftModelID != "" && a.Composer.DraftModelID != requested {
		return state.ComposerModel{}, false
	}
	idx := a.ModelIndexByID(requested)
	model, err := pluginapi.ResolveBoundModel(a.Models, idx, row.HarnessID, row.Model, row.Owner)
	return model, err == nil && model.Id == requested
}

// ExecuteModelResend 保留原消息和附件直至持久化成功，已经关闭或删除的目标不启动新轮。
func (t *Controller) ExecuteModelResend(view *state.SessionView, req *state.PendingModelResend) {
	a := t.App
	if view == nil || req == nil || view.Disposed || view.Cancel != nil || view.Compacting || view.Truncating {
		return
	}
	if view.Id != "" && a.Views[view.Id] != view || view.Id == "" && a.Draft != view {
		return
	}
	// 旧轮可以早于模型写入结束。确认写入成功后，再次检查视图、消息和引擎的当前归属。
	if t.Sessions.AwaitModelWrite(view.Id, func(saved bool) {
		view.Truncating = false
		if saved {
			t.ExecuteModelResend(view, req)
		}
	}) {
		view.Truncating = true
		return
	}
	model, ok := t.resendModel(view.Id, req.ModelID)
	if !ok {
		return
	}
	for i := len(view.Messages) - 1; i >= 0; i-- {
		msg := view.Messages[i]
		if !msg.Mine || req.MsgID != 0 && msg.Id != req.MsgID {
			continue
		}
		seq := req.Seq
		if seq < 0 {
			seq = msg.Seq
		}
		refs := slices.Clone(msg.FileRefs)
		resume := func() {
			if i >= len(view.Messages) || view.Messages[i] != msg {
				return
			}
			view.Messages = view.Messages[:i]
			// 截断已经提交。等待期间若引擎被卸载、目标改变或发轮被拒，原消息连同附件回到待发队首。
			if current, available := t.resendModel(view.Id, model.Id); available {
				t.StartTurn(view, req.Text, req.Images, false, current, refs...)
			}
			if view.Cancel == nil {
				t.PrependToQueue(view, sessionops.NewQueueItem(req.Text, req.Images, refs...))
			}
		}
		if view.Id == "" || a.RT == nil || a.RT.Data == nil || a.RT.Data.Store == nil || seq < 0 {
			resume()
			return
		}
		sessionops.TruncateForResend(a, view, seq, resume)
		return
	}
}
