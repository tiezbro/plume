// approval.go 实现按插件租约隔离的远端命令强制人工审批状态机、ApprovalRecord 历史锁定与 Service.RunCommand 四重二次核验。
package sshhost

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

const maxRetainedApprovalRecords = 512

type approvalOutcome struct {
	decision ApprovalDecision
	record   ApprovalRecord
}

type pendingApproval struct {
	req ApprovalRequest
	ch  chan approvalOutcome
}

// ApprovalGate 管理远端命令执行的强制人工审批队列，与任意自动权限模式完全隔离。
// 每条审批单锁定完整身份字段与批准后的 FinalCommand，并支持按连接、租约或插件一键拒绝滞留单。
type ApprovalGate struct {
	mu          sync.Mutex
	order       []string
	pending     map[string]*pendingApproval
	records     map[string]ApprovalRecord
	recordOrder []string
	onChange    func()
	clock       func() time.Time
}

// NewApprovalGate 构造强制人工审批门禁状态机。
func NewApprovalGate(onChange func()) *ApprovalGate {
	return &ApprovalGate{
		pending:  map[string]*pendingApproval{},
		records:  map[string]ApprovalRecord{},
		onChange: onChange,
		clock:    time.Now,
	}
}

// SetOnChange 更新审批队列变更通知回调（回调总在锁外触发）。
func (g *ApprovalGate) SetOnChange(fn func()) {
	g.mu.Lock()
	g.onChange = fn
	g.mu.Unlock()
}

// Pending 返回按入队顺序排列的全部待批远端命令请求副本。
func (g *ApprovalGate) Pending() []ApprovalRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]ApprovalRequest, 0, len(g.order))
	for _, id := range g.order {
		if item := g.pending[id]; item != nil {
			out = append(out, item.req)
		}
	}
	return out
}

// PendingForLease 返回按入队顺序排列的归属指定租约的待批请求副本。
func (g *ApprovalGate) PendingForLease(lease Lease) []ApprovalRequest {
	if !lease.Valid() {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]ApprovalRequest, 0, len(g.order))
	for _, id := range g.order {
		if item := g.pending[id]; item != nil && item.req.Lease.Matches(lease) {
			out = append(out, item.req)
		}
	}
	return out
}

// PendingCount 返回当前等待人工审批的命令总数。
func (g *ApprovalGate) PendingCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.order)
}

// Record 查询指定审批 ID 对应的不可变审批记录快照（含批准锁定的 FinalCommand）。
func (g *ApprovalGate) Record(approvalID string) (ApprovalRecord, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	rec, ok := g.records[strings.TrimSpace(approvalID)]
	return rec, ok
}

// Request 提交一条强制审批单并阻塞等待人工裁决或 ctx 取消，返回最终决策与锁定的 ApprovalRecord。
func (g *ApprovalGate) Request(ctx context.Context, req ApprovalRequest) (ApprovalDecision, ApprovalRecord, error) {
	return g.requestWithGuard(ctx, req, nil)
}

func (g *ApprovalGate) requestWithGuard(
	ctx context.Context,
	req ApprovalRequest,
	afterEnqueue func(approvalID string) (rejectReason string, cleanup func()),
) (ApprovalDecision, ApprovalRecord, error) {
	req.Lease = req.Lease.Normalized()
	req.ProposedCommand = strings.TrimSpace(req.ProposedCommand)
	req.FinalCommand = ""
	if strings.TrimSpace(req.ApprovalID) == "" {
		req.ApprovalID = "sshapr-" + randomShortHex()
	}
	if req.CreatedAt == 0 {
		req.CreatedAt = g.now().UnixMilli()
	}

	entry := &pendingApproval{
		req: req,
		ch:  make(chan approvalOutcome, 1),
	}
	initRec := newApprovalRecord(req, ApprovalPending)

	g.mu.Lock()
	g.pending[req.ApprovalID] = entry
	g.order = append(g.order, req.ApprovalID)
	g.storeRecordLocked(initRec)
	notify := g.onChange
	g.mu.Unlock()

	rejectedEarly := false
	if afterEnqueue != nil {
		reason, cleanup := afterEnqueue(req.ApprovalID)
		if cleanup != nil {
			defer cleanup()
		}
		if reason != "" {
			rejectedEarly = true
			g.DenyByID(req.ApprovalID, reason)
		}
	}
	if !rejectedEarly && notify != nil {
		notify()
	}

	select {
	case out := <-entry.ch:
		return out.decision, out.record, nil
	case <-ctx.Done():
		g.mu.Lock()
		_, stillPending := g.pending[req.ApprovalID]
		if stillPending {
			delete(g.pending, req.ApprovalID)
			g.order = slices.DeleteFunc(g.order, func(id string) bool { return id == req.ApprovalID })
			rec := g.records[req.ApprovalID]
			rec.Status = ApprovalCanceled
			rec.RejectReason = ctx.Err().Error()
			rec.ResolvedAt = g.now().UnixMilli()
			g.records[req.ApprovalID] = rec
			cb := g.onChange
			g.mu.Unlock()
			if cb != nil {
				cb()
			}
			return ApprovalDecision{Approved: false, RejectReason: ctx.Err().Error()}, rec, ctx.Err()
		}
		rec := g.records[req.ApprovalID]
		g.mu.Unlock()
		return ApprovalDecision{Approved: false, RejectReason: ctx.Err().Error()}, rec, ctx.Err()
	}
}

// Resolve 提交人工批准（含可选编辑后的最终命令）或拒绝决策，并锁定不可变 ApprovalRecord。
func (g *ApprovalGate) Resolve(approvalID string, dec ApprovalDecision) bool {
	id := strings.TrimSpace(approvalID)
	g.mu.Lock()
	entry := g.pending[id]
	if entry == nil {
		g.mu.Unlock()
		return false
	}
	outcome, notify := g.resolveEntryLocked(id, entry, dec)
	g.mu.Unlock()

	select {
	case entry.ch <- outcome:
	default:
	}
	if notify != nil {
		notify()
	}
	return true
}

// ResolveForLease 在锁内原子校验待批审批单归属指定租约后再提交裁决，跨租约或跨世代越权返回 ErrLeaseMismatch。
func (g *ApprovalGate) ResolveForLease(lease Lease, approvalID string, dec ApprovalDecision) (bool, error) {
	norm := lease.Normalized()
	if !norm.Valid() {
		return false, ErrInvalidLease
	}
	id := strings.TrimSpace(approvalID)
	g.mu.Lock()
	entry := g.pending[id]
	if entry == nil {
		if rec, existed := g.records[id]; existed && !rec.Lease.Matches(norm) {
			g.mu.Unlock()
			return false, ErrLeaseMismatch
		}
		g.mu.Unlock()
		return false, nil
	}
	if !entry.req.Lease.Matches(norm) {
		g.mu.Unlock()
		return false, ErrLeaseMismatch
	}
	outcome, notify := g.resolveEntryLocked(id, entry, dec)
	g.mu.Unlock()

	select {
	case entry.ch <- outcome:
	default:
	}
	if notify != nil {
		notify()
	}
	return true, nil
}

func (g *ApprovalGate) resolveEntryLocked(id string, entry *pendingApproval, dec ApprovalDecision) (approvalOutcome, func()) {
	delete(g.pending, id)
	g.order = slices.DeleteFunc(g.order, func(cur string) bool { return cur == id })

	rec := newApprovalRecord(entry.req, ApprovalDenied)
	rec.ResolvedAt = g.now().UnixMilli()
	if dec.Approved {
		finalCmd := strings.TrimSpace(dec.EditedCommand)
		if finalCmd == "" {
			finalCmd = strings.TrimSpace(entry.req.ProposedCommand)
		}
		if finalCmd == "" {
			dec.Approved = false
			dec.RejectReason = "empty command"
			rec.Status = ApprovalDenied
			rec.RejectReason = dec.RejectReason
		} else {
			dec.EditedCommand = finalCmd
			rec.FinalCommand = finalCmd
			rec.Status = ApprovalApproved
		}
	} else {
		rec.Status = ApprovalDenied
		rec.RejectReason = strings.TrimSpace(dec.RejectReason)
	}
	g.storeRecordLocked(rec)
	return approvalOutcome{decision: dec, record: rec}, g.onChange
}

// DenyByID 拒绝并唤醒指定审批 ID 的待批单（若已被处理则幂等返回 0）。
func (g *ApprovalGate) DenyByID(approvalID, reason string) int {
	id := strings.TrimSpace(approvalID)
	if id == "" {
		return 0
	}
	return g.denyMatching(func(e *pendingApproval) bool {
		return e.req.ApprovalID == id
	}, reason)
}

// DenyAll 拒绝并唤醒全部滞留的审批请求，避免服务关闭时后台协程泄漏。
func (g *ApprovalGate) DenyAll(reason string) int {
	return g.denyMatching(func(*pendingApproval) bool { return true }, reason)
}

// DenyForConnection 拒绝并唤醒指向指定 SSH 连接 ID 的全部滞留审批单。
func (g *ApprovalGate) DenyForConnection(connectionID, reason string) int {
	cid := strings.TrimSpace(connectionID)
	if cid == "" {
		return 0
	}
	return g.denyMatching(func(e *pendingApproval) bool {
		return e.req.ConnectionID == cid
	}, reason)
}

// DenyForLease 拒绝并唤醒归属指定插件租约的全部滞留审批单。
func (g *ApprovalGate) DenyForLease(lease Lease, reason string) int {
	if !lease.Valid() {
		return 0
	}
	return g.denyMatching(func(e *pendingApproval) bool {
		return e.req.Lease.Matches(lease)
	}, reason)
}

// DenyForPlugin 拒绝并唤醒归属指定插件（任意世代）的全部滞留审批单。
func (g *ApprovalGate) DenyForPlugin(pluginID, reason string) int {
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return 0
	}
	return g.denyMatching(func(e *pendingApproval) bool {
		return e.req.Lease.Normalized().PluginID == pid
	}, reason)
}

// LeasesForPlugin 返回当前滞留审批队列中属于指定插件的全部租约。
func (g *ApprovalGate) LeasesForPlugin(pluginID string) []Lease {
	pid := strings.TrimSpace(pluginID)
	if pid == "" {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	seen := map[Lease]struct{}{}
	var out []Lease
	for _, e := range g.pending {
		if e == nil {
			continue
		}
		nl := e.req.Lease.Normalized()
		if nl.PluginID != pid {
			continue
		}
		if _, dup := seen[nl]; dup {
			continue
		}
		seen[nl] = struct{}{}
		out = append(out, nl)
	}
	return out
}

func (g *ApprovalGate) denyMatching(match func(*pendingApproval) bool, reason string) int {
	cleanReason := strings.TrimSpace(reason)
	if cleanReason == "" {
		cleanReason = "approval canceled"
	}
	g.mu.Lock()
	type wakeItem struct {
		entry *pendingApproval
		rec   ApprovalRecord
	}
	var toWake []wakeItem
	kept := make([]string, 0, len(g.order))
	nowMs := g.now().UnixMilli()
	for _, id := range g.order {
		e := g.pending[id]
		if e != nil && match(e) {
			delete(g.pending, id)
			rec := newApprovalRecord(e.req, ApprovalDenied)
			rec.RejectReason = cleanReason
			rec.ResolvedAt = nowMs
			g.storeRecordLocked(rec)
			toWake = append(toWake, wakeItem{entry: e, rec: rec})
		} else if e != nil {
			kept = append(kept, id)
		}
	}
	g.order = kept
	notify := g.onChange
	g.mu.Unlock()

	for _, item := range toWake {
		select {
		case item.entry.ch <- approvalOutcome{
			decision: ApprovalDecision{Approved: false, RejectReason: cleanReason},
			record:   item.rec,
		}:
		default:
		}
	}
	if len(toWake) > 0 && notify != nil {
		notify()
	}
	return len(toWake)
}

func (g *ApprovalGate) now() time.Time {
	if g.clock != nil {
		return g.clock()
	}
	return time.Now()
}

func (g *ApprovalGate) storeRecordLocked(rec ApprovalRecord) {
	if _, existed := g.records[rec.ApprovalID]; !existed {
		g.recordOrder = append(g.recordOrder, rec.ApprovalID)
	}
	g.records[rec.ApprovalID] = rec
	// 仅淘汰已终结的旧记录，确保内存有界且绝不丢弃在途待批记录。
	for len(g.recordOrder) > maxRetainedApprovalRecords {
		evicted := false
		for i, oldID := range g.recordOrder {
			if _, isPending := g.pending[oldID]; isPending {
				continue
			}
			delete(g.records, oldID)
			g.recordOrder = append(g.recordOrder[:i], g.recordOrder[i+1:]...)
			evicted = true
			break
		}
		if !evicted {
			break
		}
	}
}

func newApprovalRecord(req ApprovalRequest, status ApprovalStatus) ApprovalRecord {
	return ApprovalRecord{
		ApprovalID:      req.ApprovalID,
		CallID:          req.CallID,
		Lease:           req.Lease,
		SessionID:       req.SessionID,
		ConnectionID:    req.ConnectionID,
		HostID:          req.HostID,
		HostName:        req.HostName,
		User:            req.User,
		Addr:            req.Addr,
		Fingerprint:     req.Fingerprint,
		ProposedCommand: req.ProposedCommand,
		FinalCommand:    req.FinalCommand,
		CreatedAt:       req.CreatedAt,
		Status:          status,
	}
}

// PendingApprovals 列出归属指定租约的全部待批命令请求。
func (s *Service) PendingApprovals(lease Lease) ([]ApprovalRequest, error) {
	normLease, err := s.requireActiveLease(lease)
	if err != nil {
		return nil, err
	}
	return s.gate.PendingForLease(normLease), nil
}

// ResolveApproval 提交操作员对指定审批单的批准（含编辑后命令）或拒绝决策。
func (s *Service) ResolveApproval(approvalID string, dec ApprovalDecision) bool {
	return s.gate.Resolve(approvalID, dec)
}

// ResolveApprovalForLease 在锁内原子校验调用租约有效、未撤销且归属该待批单后再提交裁决。
func (s *Service) ResolveApprovalForLease(lease Lease, approvalID string, dec ApprovalDecision) (bool, error) {
	normLease, err := s.requireActiveLease(lease)
	if err != nil {
		return false, err
	}
	return s.gate.ResolveForLease(normLease, approvalID, dec)
}

// ApprovalRecord 查询指定审批单的不可变记录快照。
func (s *Service) ApprovalRecord(approvalID string) (ApprovalRecord, bool) {
	return s.gate.Record(approvalID)
}

// RunCommand 在目标活跃连接上执行单条远端命令。
// 每次调用均强制经由 ApprovalGate 人工审批，执行前严格执行四重二次核验（租约、连接、主机库身份指纹、最终编辑命令）。
func (s *Service) RunCommand(ctx context.Context, req RunCommandRequest) (RunCommandResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	normLease, err := s.requireActiveLease(req.Lease)
	if err != nil {
		return RunCommandResult{Status: "denied", Error: err.Error()}, err
	}
	connID := strings.TrimSpace(req.ConnectionID)
	proposedCmd := strings.TrimSpace(req.Command)
	if connID == "" || proposedCmd == "" {
		return RunCommandResult{Status: "error", Error: "connectionId and command are required"}, ErrInvalidArgument
	}
	if s.gate == nil {
		return RunCommandResult{Status: "denied", Error: ErrApprovalUnavailable.Error()}, ErrApprovalUnavailable
	}

	ls, err := s.requireLiveSession(normLease, connID)
	if err != nil {
		return RunCommandResult{Status: "error", Error: err.Error()}, err
	}
	beforeSnap := ls.Snapshot()

	dec, rec, reqErr := s.requestCommandApproval(ctx, normLease, ls, beforeSnap, ApprovalRequest{
		CallID:          strings.TrimSpace(req.CallID),
		Lease:           normLease,
		SessionID:       strings.TrimSpace(req.SessionID),
		ConnectionID:    beforeSnap.ConnectionID,
		HostID:          beforeSnap.HostID,
		HostName:        beforeSnap.Name,
		User:            beforeSnap.User,
		Addr:            beforeSnap.Addr,
		Fingerprint:     beforeSnap.Fingerprint,
		ProposedCommand: proposedCmd,
	})
	baseRes := RunCommandResult{
		Approval:        rec,
		ConnectionID:    beforeSnap.ConnectionID,
		HostID:          beforeSnap.HostID,
		HostName:        beforeSnap.Name,
		User:            beforeSnap.User,
		Addr:            beforeSnap.Addr,
		Fingerprint:     beforeSnap.Fingerprint,
		ProposedCommand: s.redactText(proposedCmd),
	}
	if reqErr != nil {
		baseRes.Status = "stopped"
		baseRes.Error = s.redactText(reqErr.Error())
		return baseRes, reqErr
	}
	if !dec.Approved {
		reason := strings.TrimSpace(dec.RejectReason)
		if reason == "" {
			reason = ErrApprovalDenied.Error()
		}
		baseRes.Status = "denied"
		baseRes.Error = s.redactText(reason)
		if s.IsLeaseRevoked(normLease) {
			return baseRes, fmt.Errorf("%w: %w (%s)", ErrLeaseRevoked, ErrApprovalDenied, reason)
		}
		return baseRes, fmt.Errorf("%w: %s", ErrApprovalDenied, reason)
	}

	// 发前四重二次核验：租约未撤销且匹配、连接仍在线且归属同租约、活跃会话与主机库身份指纹未漂移、最终命令严格匹配锁定记录。
	live, finalCmd, verifyErr := s.verifyApprovedExecution(normLease, rec)
	if verifyErr != nil {
		baseRes.Status = "denied"
		baseRes.Error = s.redactText(verifyErr.Error())
		return baseRes, verifyErr
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultExecTimeout
	}
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	outcome := live.Exec(execCtx, finalCmd, req.MaxBytes)
	baseRes.ExecutedCommand = s.redactText(finalCmd)
	baseRes.Output = outcome.Output
	baseRes.ExitCode = outcome.ExitCode
	baseRes.Unknown = outcome.Unknown
	baseRes.UnknownWhy = outcome.UnknownWhy
	baseRes.Truncated = outcome.Truncated
	baseRes.DurationMS = outcome.DurationMS

	switch {
	case outcome.Unknown:
		baseRes.Status = "unknown"
		if outcome.Err != nil {
			baseRes.Error = s.redactText(outcome.Err.Error())
		} else {
			baseRes.Error = outcome.UnknownWhy
		}
	case outcome.Err != nil:
		baseRes.Status = "error"
		baseRes.Error = s.redactText(outcome.Err.Error())
	case outcome.ExitCode != 0:
		baseRes.Status = "error"
		baseRes.Error = fmt.Sprintf("exit code %d", outcome.ExitCode)
	default:
		baseRes.Status = "ok"
	}
	return baseRes, nil
}

func (s *Service) requestCommandApproval(
	ctx context.Context,
	normLease Lease,
	ls *LiveSession,
	beforeSnap SessionSnapshot,
	req ApprovalRequest,
) (ApprovalDecision, ApprovalRecord, error) {
	return s.gate.requestWithGuard(ctx, req, func(approvalID string) (string, func()) {
		if s.IsLeaseRevoked(normLease) {
			return "plugin lease revoked", nil
		}
		// 因为等待审批期间远端可能掉线或连接被主动关闭，所以先订阅 OnClose 再复核租约与会话状态，彻底闭环 TOCTOU 窗口。
		unsub := ls.OnClose(func() {
			s.gate.DenyByID(approvalID, "ssh connection closed")
		})
		if s.IsLeaseRevoked(normLease) {
			unsub()
			return "plugin lease revoked", nil
		}
		live, ok := s.pool.Get(beforeSnap.ConnectionID)
		if !ok || live != ls || !ls.Snapshot().Connected {
			unsub()
			return "ssh connection closed", nil
		}
		return "", unsub
	})
}

func (s *Service) verifyApprovedExecution(reqLease Lease, rec ApprovalRecord) (*LiveSession, string, error) {
	// (1) 核验租约未撤销且与请求、审批记录严格匹配。
	if s.IsLeaseRevoked(reqLease) || s.IsLeaseRevoked(rec.Lease) {
		return nil, "", ErrLeaseRevoked
	}
	if !rec.Lease.Matches(reqLease) {
		return nil, "", ErrLeaseMismatch
	}

	// (2) 核验连接仍活跃且归属同租约。
	live, ok := s.pool.Get(rec.ConnectionID)
	if !ok {
		return nil, "", fmt.Errorf("%w: connection %s gone", ErrIdentityChanged, rec.ConnectionID)
	}
	if !live.Lease.Matches(rec.Lease) {
		return nil, "", ErrLeaseMismatch
	}
	cur := live.Snapshot()
	if !cur.Connected {
		return nil, "", fmt.Errorf("%w: connection %s disconnected", ErrIdentityChanged, rec.ConnectionID)
	}

	// (3) 核验活跃会话与加密主机库的 (HostID, User, Addr, Fingerprint) 与审批快照一致。
	if cur.HostID != rec.HostID || cur.User != rec.User || cur.Addr != rec.Addr || cur.Fingerprint != rec.Fingerprint {
		return nil, "", fmt.Errorf("%w: live session identity or fingerprint changed", ErrIdentityChanged)
	}
	if s.store != nil {
		pub, exists := s.store.GetPublic(rec.HostID)
		if !exists {
			return nil, "", fmt.Errorf("%w: host %s removed from store", ErrIdentityChanged, rec.HostID)
		}
		if pub.User != rec.User || pub.Endpoint() != rec.Addr {
			return nil, "", fmt.Errorf("%w: host target changed in store", ErrIdentityChanged)
		}
		if rec.Fingerprint != "" && pub.Fingerprint != rec.Fingerprint {
			return nil, "", fmt.Errorf("%w: known host fingerprint changed", ErrIdentityChanged)
		}
	}

	// (4) 核验远端实际执行文本严格等于审批锁定的非空 FinalCommand。
	stored, hasRec := s.gate.Record(rec.ApprovalID)
	finalCmd := strings.TrimSpace(rec.FinalCommand)
	if !hasRec || stored.Status != ApprovalApproved || finalCmd == "" || stored.FinalCommand != finalCmd {
		return nil, "", fmt.Errorf("%w: final command does not match approved record", ErrApprovalInvalid)
	}
	return live, finalCmd, nil
}
