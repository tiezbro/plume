// session_access.go 负责会话工作目录查询、只读/计划模式 fail-closed 校验、
// 预览定向发消息、剪贴板图片写入与受控 UI 同步回流辅助。
package web

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	deskweb "plume/internal/app/desktop/bridge/web"
	"plume/internal/app/shell/turnhost"
	"plume/internal/core/commands"
	"plume/internal/core/session"
)

// ResolveSessionCWD 通过线程安全的 SQLite 会话存储解析会话工作目录，避免在同步路径中重入 CallUI 死锁。
func (h *Host) ResolveSessionCWD(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || h == nil || h.deps.RT == nil || h.deps.RT.Data == nil || h.deps.RT.Data.Store == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), WebReadOnlyTimeout)
	defer cancel()
	sess, err := h.deps.RT.Data.Store.Get(ctx, sid)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(sess.CWD)
}

// IsSessionReadOnly 遵循 fail-closed 原则判定目标会话是否只读或处于计划模式：
// 优先通过线程安全的 SQLite 会话存储校验存在性、归档/子会话与 PlanMode，避免重入 CallUI 死锁；
// 无持久化存储时回落 UI 线程检查，任意缺失、错误或调度失败均按只读拦截。
func (h *Host) IsSessionReadOnly(sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || h == nil || h.deps.RT == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(cmp.Or(h.deps.RT.LifeCtx, context.Background()), WebReadOnlyTimeout)
	defer cancel()
	if h.deps.RT.Data != nil && h.deps.RT.Data.Store != nil {
		sess, err := h.deps.RT.Data.Store.Get(ctx, sid)
		if err != nil || IsWebSessionSummaryReadOnly(sess) {
			return true
		}
		rec, cErr := h.deps.RT.Data.Store.Context(ctx, sid)
		return cErr != nil || rec.PlanMode
	}
	readOnly := true
	ok := h.deps.RT.CallUI(ctx, func() {
		if h.deps.App == nil || h.deps.App.Views[sid] == nil ||
			turnhost.IsSessionPlanMode(h.deps.App, sid) || h.isSessionReadOnlyOnUI(sid) {
			return
		}
		readOnly = false
	})
	if !ok {
		return true
	}
	return readOnly
}

// IsWebSessionSummaryReadOnly 判断会话摘要是否属于归档或子会话等只读类别。
func IsWebSessionSummaryReadOnly(sum session.Summary) bool {
	return sum.Archived || sum.IsChild() || sum.IsSubsession()
}

func (h *Host) isSessionReadOnlyOnUI(sessionID string) bool {
	if h == nil || h.deps.App == nil {
		return true
	}
	return slices.ContainsFunc(h.deps.App.Sessions, func(sum session.Summary) bool {
		return sum.ID == sessionID && IsWebSessionSummaryReadOnly(sum)
	})
}

func (h *Host) sendWebPreviewMessage(ctx context.Context, sessionID, text string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" || h == nil || h.deps.RT == nil || h.deps.SendSessionMessage == nil {
		return deskweb.ErrSendReadOnly
	}
	if h.deps.RT.Data != nil && h.deps.RT.Data.Store != nil {
		if sess, err := h.deps.RT.Data.Store.Get(ctx, sid); err == nil && IsWebSessionSummaryReadOnly(sess) {
			return deskweb.ErrSendReadOnly
		}
		if rec, err := h.deps.RT.Data.Store.Context(ctx, sid); err == nil && rec.PlanMode {
			return deskweb.ErrSendReadOnly
		}
	}
	var sendErr error
	if !h.deps.RT.CallUI(ctx, func() {
		if h.deps.App == nil {
			sendErr = deskweb.ErrSendReadOnly
			return
		}
		v := h.deps.App.Views[sid]
		if v == nil || turnhost.IsSessionPlanMode(h.deps.App, sid) || h.isSessionReadOnlyOnUI(sid) {
			sendErr = deskweb.ErrSendReadOnly
			return
		}
		h.deps.SendSessionMessage(v, text, commands.DeliveryDefault)
	}) {
		return uiDispatchErr(ctx)
	}
	return sendErr
}

func (h *Host) writeWebClipboardImage(pngBytes []byte) error {
	if len(pngBytes) == 0 || h == nil {
		return nil
	}
	var writeImg func([]byte) error
	if h.deps.RT != nil && h.deps.RT.HasDispatch() {
		ctx, cancel := context.WithTimeout(cmp.Or(h.deps.RT.LifeCtx, context.Background()), clipboardLookupTimeout)
		defer cancel()
		if !h.deps.RT.CallUI(ctx, func() {
			if h.deps.App != nil {
				writeImg = h.deps.App.Host.WriteClipboardImage
			}
		}) {
			return uiDispatchErr(ctx)
		}
	} else if h.deps.App != nil {
		writeImg = h.deps.App.Host.WriteClipboardImage
	}
	if writeImg == nil {
		return errors.New("clipboard image writer unavailable")
	}
	return writeImg(pngBytes)
}

func (h *Host) callWebUISync(fn func()) {
	if fn == nil {
		return
	}
	if h != nil && h.deps.RT != nil && h.deps.RT.HasDispatch() {
		ctx, cancel := context.WithTimeout(cmp.Or(h.deps.RT.LifeCtx, context.Background()), WebReadOnlyTimeout)
		defer cancel()
		// 最佳努力同步回流，宿主关闭或超时的情况由调用方状态校验兜底。
		_ = h.deps.RT.CallUI(ctx, fn)
		return
	}
	fn()
}

func (h *Host) runWebControlUI(fn func()) {
	if fn == nil {
		return
	}
	if h != nil && h.deps.RT != nil {
		h.deps.RT.PostUI(fn)
		return
	}
	fn()
}

func uiDispatchErr(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.New("ui dispatch unavailable")
}
