// backend_sessions.go 实现 Backend 的会话查询/等待/报告、用量账本扫描、文件变更追踪、
// 同伴运行态查询，以及纯后端模式下对需桌面 UI 操作的显式不可用返回。
package capabilities

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"plume/internal/core/agent/delivery"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/filechanges"
	"plume/internal/plugin/runtime/capext"
)

func (b *Backend) createSessionRecord(ctx context.Context, params json.RawMessage) (session.Summary, string, string, error) {
	if b == nil || b.store == nil {
		return session.Summary{}, "", "", errors.New("session store unavailable")
	}
	var in struct {
		session.CreateOptions
		Prompt string
	}
	if len(params) > 0 && json.Unmarshal(params, &in) != nil {
		return session.Summary{}, "", "", errors.New("invalid launch session params")
	}
	title := strings.TrimSpace(in.Title)
	in.Title = title
	in.TitleEdited = title != ""
	// Steward 身份必须取自宿主网关注入的可信上下文，绝不信任客户端载荷中的伪造声明。
	in.Steward = capext.SessionStewardFromContext(ctx)
	in.AllowReportWithoutToolCall = false
	sum, err := b.store.CreateWithOptions(ctx, in.CreateOptions)
	return sum, strings.TrimSpace(in.Prompt), in.Steward, err
}

// LaunchSession 在持久化会话库创建新会话记录；纯后端模式下若请求附带立即发送的 prompt，
// 返回新建记录与 ErrUIControllerUnavailable，由调用方感知需要桌面会话控制器发轮。
func (b *Backend) LaunchSession(ctx context.Context, params json.RawMessage) (any, error) {
	sum, prompt, _, err := b.createSessionRecord(ctx, params)
	if err == nil && prompt != "" {
		return sum, ErrUIControllerUnavailable
	}
	return sum, err
}

// WaitSession 阻塞等待目标会话在 DeliveryBus 上转入空闲状态或达到超时后，返回会话摘要报告。
func (b *Backend) WaitSession(ctx context.Context, sid string, timeout time.Duration) (any, error) {
	if _, hasDL := ctx.Deadline(); !hasDL && timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if b != nil && b.rt != nil && b.rt.Agent != nil {
		done := make(chan struct{})
		b.rt.Agent.DeliveryBus().OnIdle(sid, func() { close(done) })
		select {
		case <-done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return b.ReportSession(ctx, sid)
}

// ReportSession 从持久化会话库与 DeliveryBus 汇总目标会话的标题、运行态、计划模式、消息数与最新回复摘要。
func (b *Backend) ReportSession(ctx context.Context, sid string) (any, error) {
	if b == nil || b.store == nil {
		return nil, errors.New("session store unavailable")
	}
	sum, err := b.store.Get(ctx, sid)
	var msgs []llm.Message
	if err == nil {
		msgs, err = b.store.Messages(ctx, sid)
	}
	if err != nil {
		return nil, err
	}
	lastReply := ""
	status := "idle"
	for i := len(msgs) - 1; i >= 0 && lastReply == ""; i-- {
		if msgs[i].Role == llm.RoleAssistant {
			lastReply = strings.TrimSpace(msgs[i].Text())
		}
	}
	if b.rt != nil && b.rt.Agent != nil {
		status = string(b.rt.Agent.DeliveryBus().State(sid))
	}
	ctxRec, _ := b.store.Context(ctx, sid)
	return map[string]any{
		"sessionId":    sum.ID,
		"title":        sum.Title,
		"status":       status,
		"planMode":     ctxRec.PlanMode,
		"running":      status == string(delivery.StateRunning) || status == string(delivery.StateBackground),
		"messageCount": len(msgs),
		"lastReply":    lastReply,
	}, nil
}

// ListModels 返回纯后端模式下 ProviderRegistry 中全部已启用供应商的模型只读摘要列表。
func (b *Backend) ListModels(_ context.Context) (any, error) {
	out := make([]map[string]any, 0)
	if b != nil && b.provReg != nil {
		for _, p := range b.provReg.Providers() {
			if !p.Enabled {
				continue
			}
			for _, m := range p.Models {
				out = append(out, map[string]any{
					"id":               p.ID + "/" + m.ModelID,
					"providerId":       p.ID,
					"modelId":          m.ModelID,
					"name":             cmp.Or(m.Name, m.ModelID),
					"provider":         cmp.Or(p.Name, p.ID),
					"contextTokens":    m.ContextWindow,
					"supportsThinking": m.SupportsThinking,
					"supportsImages":   m.SupportsImages,
					"supportsTools":    m.SupportsTools,
				})
			}
		}
	}
	return out, nil
}

// SteerSession 在独立纯后端模式下无桌面会话控制器，固定返回 ErrUIControllerUnavailable。
func (*Backend) SteerSession(context.Context, string, string) error {
	return ErrUIControllerUnavailable
}

// DraftSession 在独立纯后端模式下无桌面输入框草稿控制器，固定返回 ErrUIControllerUnavailable。
func (*Backend) DraftSession(context.Context, string, string) error {
	return ErrUIControllerUnavailable
}

// SendSession 在独立纯后端模式下无桌面会话发送控制器，固定返回 ErrUIControllerUnavailable。
func (*Backend) SendSession(context.Context, string, string) (string, error) {
	return "", ErrUIControllerUnavailable
}

// StopSession 在独立纯后端模式下无桌面轮次控制器，固定返回 ErrUIControllerUnavailable。
func (*Backend) StopSession(context.Context, string) error {
	return ErrUIControllerUnavailable
}

// CompactSession 在独立纯后端模式下无桌面压缩控制器，固定返回 ErrUIControllerUnavailable。
func (*Backend) CompactSession(context.Context, string, string) (any, error) {
	return nil, ErrUIControllerUnavailable
}

// StartSession 在独立纯后端模式下无桌面会话控制器，固定返回 ErrUIControllerUnavailable。
func (*Backend) StartSession(context.Context, string, string) (any, error) {
	return nil, ErrUIControllerUnavailable
}

// ListProjects 在独立纯后端模式下无桌面项目列表状态，固定返回 ErrUIControllerUnavailable。
func (*Backend) ListProjects(context.Context) (any, error) {
	return nil, ErrUIControllerUnavailable
}

// PendingApproval 在独立纯后端模式下无桌面待审批队列，固定返回 ErrUIControllerUnavailable。
func (*Backend) PendingApproval(context.Context, string) (any, error) {
	return nil, ErrUIControllerUnavailable
}

// Complete 在独立纯后端模式下不持有桌面直连模型配置，返回 ErrNoModelConfigured。
func (*Backend) Complete(context.Context, capext.ModelCompleteRequest) (capext.ModelCompleteResponse, error) {
	return capext.ModelCompleteResponse{}, ErrNoModelConfigured
}

// GenerateImage 在独立纯后端模式下不持有桌面生图模型端点，返回 ErrNoImageModelConfigured。
func (*Backend) GenerateImage(context.Context, capext.ModelImageRequest) (capext.ModelImageResponse, error) {
	return capext.ModelImageResponse{}, ErrNoImageModelConfigured
}

func parseUsageMs(raw string, unixSec int64) int64 {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UnixMilli()
	}
	return max(int64(0), unixSec) * 1000
}

// ScanUsage 从会话库 spend 账本按时间窗与分页游标扫描用量明细并返回脱敏统计响应。
func (b *Backend) ScanUsage(ctx context.Context, req capext.UsageScanRequest) (json.RawMessage, error) {
	if b == nil || b.store == nil {
		return nil, errors.New("session store unavailable")
	}
	sinceMs := parseUsageMs(req.SinceRFC, req.SinceUnix)
	untilMs := parseUsageMs(req.UntilRFC, req.UntilUnix)
	recs, err := b.store.QuerySpend(ctx, sinceMs, untilMs)
	if err != nil {
		return nil, err
	}
	return capext.BuildUsageScanResponse(recs, req)
}

func (b *Backend) collectChanges(ctx context.Context, sid string) (session.Summary, filechanges.Summary, error) {
	if b == nil || b.rt == nil || b.rt.Data == nil || b.rt.Data.FileChanges == nil || b.store == nil {
		return session.Summary{}, filechanges.Summary{}, errors.New("file changes unavailable")
	}
	sum, err := b.store.Get(ctx, sid)
	var msgs []llm.Message
	if err == nil {
		msgs, err = b.store.Messages(ctx, sid)
	}
	if err != nil {
		return sum, filechanges.Summary{}, err
	}
	var refs []*llm.FileChangeRef
	for _, m := range msgs {
		for _, res := range m.ToolResults() {
			if res.Changes != nil {
				refs = append(refs, res.Changes)
			}
		}
	}
	return sum, b.rt.Data.FileChanges.CollectTurnSummary(sid, sum.CWD, refs), nil
}

// List 返回指定会话已记录的全部文件变更摘要列表。
func (b *Backend) List(ctx context.Context, sid string) (any, error) {
	_, summary, err := b.collectChanges(ctx, sid)
	return summary.Files, err
}

// Include 捕获目标文件当前磁盘内容并登记至指定会话的文件变更追踪记录中。
func (b *Backend) Include(_ context.Context, sid, path string) error {
	if b == nil || b.rt == nil || b.rt.Data == nil || b.rt.Data.FileChanges == nil || b.rt.Data.FileChanges.Store == nil {
		return errors.New("file changes unavailable")
	}
	release, cur, stat, warn, err := b.rt.Data.FileChanges.CaptureBeforeToolWrite(path, b.dataDir)
	if err != nil {
		return err
	}
	defer release()
	if warn != "" {
		return errors.New(warn)
	}
	if cur == nil {
		return os.ErrNotExist
	}
	_, err = b.rt.Data.FileChanges.Store.Record(sid, path, nil, cur, filechanges.SourceCommand, nil, stat)
	return err
}

// Revert 在纯后端模式下撤销指定会话中与目标路径匹配的已记录文件变更。
func (b *Backend) Revert(ctx context.Context, sid, path string) error {
	return b.revertWithRunningCWDs(ctx, sid, path, nil)
}

func (b *Backend) revertWithRunningCWDs(ctx context.Context, sid, path string, running []string) error {
	sum, summary, err := b.collectChanges(ctx, sid)
	if err != nil {
		return err
	}
	want := workspace.Canonical(path)
	var ids []string
	for _, f := range summary.Files {
		if workspace.Canonical(f.Path) == want || f.Path == path {
			ids = append(ids, f.ChangeIDs...)
		}
	}
	if len(ids) == 0 {
		return fmt.Errorf("no recorded file changes for %q", path)
	}
	_, err = b.rt.Data.FileChanges.UndoFiles(sid, sum.CWD, ids, running)
	return err
}

// LiveStatuses 从后台 DeliveryBus 查询一组同伴会话的实时运行状态。
func (b *Backend) LiveStatuses(_ context.Context, sessionIDs []string) map[string]capext.PeerLiveInfo {
	out := make(map[string]capext.PeerLiveInfo, len(sessionIDs))
	if b != nil && b.rt != nil && b.rt.Agent != nil {
		bus := b.rt.Agent.DeliveryBus()
		for _, sid := range sessionIDs {
			if st := bus.State(sid); st == delivery.StateRunning || st == delivery.StateBackground {
				out[sid] = capext.PeerLiveInfo{Running: true}
			}
		}
	}
	return out
}

// DeliverLetter 返回 handled=false 令能力网关默认回落至 Deps.CollabHub 与 Deps.LetterLedger 投递同伴来信。
func (*Backend) DeliverLetter(_ context.Context, _ delivery.PeerLetter) (bool, error) {
	return false, nil
}

// OnLetterSent 在纯后端模式下为空实现，桌面模式由 Desktop 覆盖以通知聊天信号域刷新。
func (*Backend) OnLetterSent(_ delivery.PeerLetter, _ delivery.LetterReceipt) {}
