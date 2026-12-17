// diff_comments.go 统一承接 Git 面板与 Worktree 视图的 Diff 评论投递，
// 负责目标校验、已有草稿追加、切会话后恢复草稿复核以及经控制器自身 SubmitComposer 链路的空框直投。
package turnctl

import (
	"errors"
	"strings"

	"github.com/egoist/mygo/ui"

	panelgit "plume/internal/app/panel/git"
	"plume/internal/app/state"
	"plume/internal/infra/locales"
)

// SendDiffCommentsToSession 将格式化后的 Diff 评论投递到指定会话（空 sessionID 按活动目标与欢迎页项目草稿解析）。
// 已有草稿或切会话后恢复出草稿时仅追加一次并保留原附件、引文与焦点；目标仍在加载或未成为当前可提交窗格时写入原目标草稿，
// 严禁跨会话投递；空框直投直接走本控制器 SubmitComposer 链路，确认受理后才清稿并推送一次成功提示。
func (t *Controller) SendDiffCommentsToSession(sessionID, text string) error {
	if t == nil || t.App == nil || t.Sessions == nil {
		return errors.New("turn controller unavailable")
	}
	body := strings.TrimSpace(text)
	if body == "" {
		return errors.New("prompt is required")
	}
	a := t.App
	rawSID := strings.TrimSpace(sessionID)
	if rawSID != "" {
		if _, ok := a.FindSession(rawSID); !ok && a.Views[rawSID] == nil {
			return errors.New("target session not found")
		}
	}
	sid := rawSID
	if sid == "" {
		sid = strings.TrimSpace(a.ActiveSessionID())
	}
	count := panelgit.CountDiffCommentsInPrompt(body)
	appendDraft := func(targetSID string) {
		t.Sessions.ApplyComposerDraft(targetSID, body, true, nil)
		a.PushToast(ui.Toast{Title: locales.GitP8CommentsAppendedToast(count), Type: "info"})
	}

	if hasDiffCommentTargetDraft(a, sid) {
		appendDraft(sid)
		return nil
	}

	if sid != "" && sid != strings.TrimSpace(a.ActiveSessionID()) {
		t.Sessions.OpenSession(sid)
		// 切会话后先复核恢复出的草稿，避免把已有草稿会话误判为空框而直接发出。
		if hasDiffCommentTargetDraft(a, sid) {
			appendDraft(sid)
			return nil
		}
	}

	if !isDiffCommentTargetSubmitReady(a, sid) {
		// 目标仍在加载或未成为当前可提交窗格（含隐藏子会话被折回父会话）时，回写原目标草稿并严禁跨会话投递。
		appendDraft(sid)
		return nil
	}

	activeComposer := a.ActivePane().EnsureComposer()
	setText := func(next string) {
		activeComposer.Input = next
		activeComposer.PendingDraft = next
		activeComposer.PendingDraftSet = true
	}
	onAccepted := func() {
		a.PushToast(ui.Toast{Title: locales.GitP8CommentsSentToast(count), Type: "success"})
	}
	// 直接走本控制器内部提交链路，严禁经 t.ChatComposer.SubmitComposer 绕回自身。
	if t.submitComposerWithCallback(body, false, setText, onAccepted) == composerSubmitRejected {
		return errors.New("target session rejected diff comments submission")
	}
	return nil
}

// ApplyWorktreeDiffComments 是 Worktree 原生视图入口：要求显式非空 sessionID 与文本，校验后统一复用 SendDiffCommentsToSession。
func (t *Controller) ApplyWorktreeDiffComments(sessionID, text string) error {
	sid := strings.TrimSpace(sessionID)
	body := strings.TrimSpace(text)
	if sid == "" || body == "" {
		return errors.New("sessionId and prompt are required")
	}
	return t.SendDiffCommentsToSession(sid, body)
}

func hasDiffCommentTargetDraft(a *state.App, targetSID string) bool {
	if a == nil {
		return false
	}
	if a.SnapshotSessionDraft(targetSID).HasContent() {
		return true
	}
	if targetSID == "" {
		if active := a.ActivePane(); active != nil {
			comp := active.EnsureComposer()
			if strings.TrimSpace(comp.Input) != "" || len(comp.Attachments) > 0 || len(comp.Quotes) > 0 {
				return true
			}
		}
	}
	return false
}

func isDiffCommentTargetSubmitReady(a *state.App, sid string) bool {
	if a == nil {
		return false
	}
	activePane := a.ActivePane()
	if activePane == nil || activePane.IsChild() {
		return false
	}
	if strings.TrimSpace(a.ActiveSessionID()) != sid || strings.TrimSpace(a.CurrentID) != sid {
		return false
	}
	curView := a.CurrentView()
	if sid != "" {
		return curView != nil && curView.Id == sid && !curView.Loading && !curView.Disposed && !curView.Truncating
	}
	return curView == nil || (!curView.Loading && !curView.Disposed && !curView.Truncating)
}
