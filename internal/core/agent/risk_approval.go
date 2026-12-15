// risk_approval.go 统一命令风险评估、只读 Shell 判定、受保护审批识别与 tool.approve 洋葱审批执行链。
package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"plume/internal/core/workspace"
	"plume/internal/core/workspace/approval"
)

// CommandRisk 描述对一条 shell 命令的风险判定。
type CommandRisk = approval.CommandRisk

// AssessCommand 评估一条 shell 命令在默认受限模式下的风险（任何档位对密钥和 Plume 数据目录均强拦截）。
func AssessCommand(command string, scope workspace.Scope) CommandRisk {
	return AssessCommandFor(command, scope, PermissionAuto)
}

// AssessCommandFor 按权限档位评估 shell 命令风险（经 approval 双语法与包装器递归引擎统一判定）。
func AssessCommandFor(command string, scope workspace.Scope, perm PermissionMode) CommandRisk {
	return approval.AssessCommand(command, scope, approval.PermissionMode(NormalizePermissionMode(perm)))
}

// IsCompoundCommand 判断命令是否包含管道、重定向、后台符或子 Shell 等复合语法。
func IsCompoundCommand(command string) bool {
	return approval.IsCompoundCommand(command)
}

// IsReadOnlyCommand 判定一条命令是否为纯只读（单一权威入口，与 IsReadOnlyShellCommand 同源）。
func IsReadOnlyCommand(command string) bool {
	return approval.IsReadOnlyCommand(command)
}

func expandShellHomePrefix(tok, homeDir string) string {
	return approval.ExpandShellHomePrefix(tok, homeDir)
}

// CommandWriteTargets 提取 shell 命令中明确声明的写目标绝对路径。
func CommandWriteTargets(command, cwd string) []string {
	return approval.CommandWriteTargets(command, cwd)
}

// CommandWritesDataDir 判断命令行是否明确向 Plume 数据目录执行写/改/删操作。
func CommandWritesDataDir(command string, scope workspace.Scope) bool {
	return approval.CommandWritesDataDir(command, scope)
}

// IsReadOnlyShellCommand 判断 Shell 命令串是否仅执行安全只读操作（与 IsReadOnlyCommand 共用同一引擎）。
func IsReadOnlyShellCommand(cmd string) bool {
	if strings.TrimSpace(cmd) == "" {
		return false
	}
	return approval.IsReadOnlyCommand(cmd)
}

// IsShellEnvAssign 判断词元是否为合法的前导环境变量赋值（如 KEY=val）。
func IsShellEnvAssign(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := tok[i]
		if !(c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (i > 0 && c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

// ToolReadOnlyForCall 判定单次工具调用是否只读：优先按 InputAwareReadOnlyTool 依据具体入参判定，否则回退 tool.ReadOnly()。
func ToolReadOnlyForCall(tool Tool, input json.RawMessage) bool {
	if tool == nil {
		return false
	}
	if aware, ok := tool.(InputAwareReadOnlyTool); ok {
		return aware.ReadOnlyForInput(input)
	}
	return tool.ReadOnly()
}

// IsAllowedInPlanReadOnly 计划只读模式下采用严格显式白名单：仅允许只读工具调用、bash（内嵌只读沙箱）与工作流编排工具，封杀一切写工具及第三方变更工具。
func IsAllowedInPlanReadOnly(name string, tool Tool, input json.RawMessage) bool {
	if ToolReadOnlyForCall(tool, input) {
		return true
	}
	switch name {
	case "bash", "bash_output", "todo_write", "ask_user", "submit_plan":
		return true
	default:
		return false
	}
}

// DefaultApprovalHookOrder 是本体人工审批卡（plume.approval）在 tool.approve 洋葱链中的默认排序位次。
const DefaultApprovalHookOrder = 1000

// ToolApproveDecision 描述 tool.approve before 钩子对当前审批请求的建议裁决。
type ToolApproveDecision string

// ToolApprovePass 等常量定义工具执行前风险拦截钩子返回的审批裁决。
const (
	ToolApprovePass  ToolApproveDecision = ""
	ToolApproveAllow ToolApproveDecision = "allow"
	ToolApproveDeny  ToolApproveDecision = "deny"
	ToolApproveAsk   ToolApproveDecision = "ask"
)

// ToolApproveInput 承载 tool.approve before 阶段的审批上下文与硬安全保护标记。
type ToolApproveInput struct {
	SessionID      string          `json:"sessionId,omitempty"`
	TurnID         string          `json:"turnId,omitempty"`
	CallID         string          `json:"callId,omitempty"`
	CWD            string          `json:"cwd,omitempty"`
	PermissionMode PermissionMode  `json:"permissionMode,omitempty"`
	ReadOnly       bool            `json:"readOnly,omitempty"`
	Request        ApprovalRequest `json:"request"`
	IsEscalation   bool            `json:"isEscalation,omitempty"`
	IsDataDirWrite bool            `json:"isDataDirWrite,omitempty"`
	Protected      bool            `json:"protected,omitempty"`
}

// ToolApproveResult 描述 tool.approve before 钩子的建议裁决与补充风险说明（只可追加，绝不覆盖原 Reason/Detail）。
type ToolApproveResult struct {
	Decision     ToolApproveDecision
	AppendReason string
	AppendDetail string
	DenyReason   string
}

// ToolApproveOutcome 承载 tool.approve after 阶段可观察的最终审批结论。
type ToolApproveOutcome struct {
	SessionID      string           `json:"sessionId,omitempty"`
	TurnID         string           `json:"turnId,omitempty"`
	CallID         string           `json:"callId,omitempty"`
	Request        ApprovalRequest  `json:"request"`
	Approved       bool             `json:"approved"`
	Decision       ApprovalDecision `json:"decision,omitempty"`
	Source         string           `json:"source,omitempty"`
	IsEscalation   bool             `json:"isEscalation,omitempty"`
	IsDataDirWrite bool             `json:"isDataDirWrite,omitempty"`
	Error          string           `json:"error,omitempty"`
}

// IsProtectedApproval 按默认受限模式判定审批请求是否属于不可被任何外层钩子放行的提权请求或写 Plume 数据目录操作。
func IsProtectedApproval(scope workspace.Scope, req ApprovalRequest) (isEscalation bool, isDataDirWrite bool) {
	return IsProtectedApprovalFor(scope, PermissionAuto, false, req)
}

// IsProtectedApprovalFor 按实际权限档与计划只读态判定审批请求是否受硬保护，与 approval.EvaluateBash 语义保持 100% 一致：
// 在非只读 PermissionFull 档下，bash/monitor 携带 escalate=true 若未命中硬红线（DataDir/密钥/持久化后门）不视为提权保护；
// 外部插件特权能力 process.escalate 与写 Plume 数据目录在任意档位始终受硬保护。
func IsProtectedApprovalFor(scope workspace.Scope, perm PermissionMode, readOnly bool, req ApprovalRequest) (isEscalation bool, isDataDirWrite bool) {
	isEscalation = req.IsEscalation
	var input map[string]any
	if len(req.ToolInput) > 0 {
		_ = json.Unmarshal(req.ToolInput, &input)
	}
	permNorm := approval.PermissionMode(NormalizePermissionMode(perm))
	escalateArg := approvalBoolArg(input, "escalate")
	if escalateArg && (permNorm != approval.PermissionFull || readOnly) {
		isEscalation = true
	}
	name := strings.TrimSpace(req.ToolName)
	if strings.EqualFold(name, "process.escalate") {
		isEscalation = true
	}
	if name == "bash" || name == "monitor" {
		cmd := approvalStrArg(input, "command", "cmd")
		if cmd == "" {
			cmd = strings.TrimSpace(req.Detail)
		}
		if cmd != "" {
			if approval.EvaluateBash(scope, cmd, permNorm, readOnly, escalateArg, "").MustAskHuman {
				isEscalation = true
			}
			if CommandWritesDataDir(cmd, scope) {
				isDataDirWrite = true
			}
		}
	}
	if strings.TrimSpace(scope.DataDir) != "" {
		candidates := []string{req.DiffPath, approvalStrArg(input, "path", "file", "filePath", "file_path", "target", "destination")}
		if name != "bash" && name != "monitor" {
			candidates = append(candidates, req.Detail)
		}
		for _, raw := range candidates {
			if isProtectedDataDirTarget(scope, raw) {
				isDataDirWrite = true
				break
			}
		}
		if CommandWritesDataDir(req.Detail, scope) {
			isDataDirWrite = true
		}
	}
	return isEscalation, isDataDirWrite
}

func isSessionScopedApprovalSubject(subject string) bool {
	return strings.HasPrefix(strings.TrimSpace(subject), "browser:eval:")
}

func isProtectedDataDirTarget(scope workspace.Scope, raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if strings.TrimSpace(scope.DataDir) == "" || trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "scratch://") {
		if len(scope.ScratchDirs) == 0 {
			return false
		}
		rel := strings.TrimLeft(strings.TrimPrefix(trimmed, "scratch://"), "/")
		base := scope.ScratchDirs[0]
		target := filepath.Clean(filepath.Join(base, filepath.FromSlash(rel)))
		return !workspace.WithinOrIs(base, target)
	}
	abs := workspace.ExpandAndAbs(scope.CWD, trimmed)
	if workspace.IsScratchPath(scope.ScratchDirs, abs) {
		return false
	}
	return workspace.IsDataDirPath(scope.DataDir, abs) || workspace.CheckWrite(scope, trimmed).IsDataDir
}

func approvalStrArg(input map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := input[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func approvalBoolArg(input map[string]any, keys ...string) bool {
	for _, k := range keys {
		switch v := input[k].(type) {
		case bool:
			if v {
				return true
			}
		case string:
			if s := strings.TrimSpace(v); strings.EqualFold(s, "true") || s == "1" {
				return true
			}
		case float64:
			if v != 0 {
				return true
			}
		}
	}
	return false
}

func appendPreservingOriginal(orig, cur, extra string) string {
	out := cur
	if orig != "" && !strings.Contains(out, orig) {
		if out == "" {
			out = orig
		} else {
			out = orig + "\n" + out
		}
	}
	if add := strings.TrimSpace(extra); add != "" {
		if out == "" {
			return add
		}
		return out + "\n" + add
	}
	return out
}

func (tc *ToolContext) approveDecisionWithHooks(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error) {
	if tc == nil {
		return DecisionDeny, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if req.ID == "" {
		req.ID = newApprovalID()
	}
	if req.SessionID == "" {
		req.SessionID = tc.SessionID
	}
	if req.CallID == "" {
		req.CallID = tc.CallID
	}
	if len(req.ToolInput) == 0 && len(tc.CurrentToolInput) > 0 {
		req.ToolInput = append(json.RawMessage(nil), tc.CurrentToolInput...)
	}

	origReason, origDetail := req.Reason, req.Detail
	isEsc, isDataWrite := IsProtectedApprovalFor(tc.Scope, tc.Permission, tc.EffectiveReadOnly, req)
	// 因为 MustAskHuman 代表宿主裁决的强制人审红线（与提权语义解耦），所以并入 protected 阻断前置钩子自动放行与永久授权。
	protected := isEsc || isDataWrite || req.MustAskHuman
	noAlways := protected || tc.DisableAlwaysAllow
	sessionScoped := isSessionScopedApprovalSubject(req.Subject)
	req.IsEscalation = isEsc
	if noAlways {
		req.AllowAlways = false
	}

	hooks := tc.effectiveHooks()
	var preHooks, postHooks []Hook
	for _, h := range hooks {
		if h.BeforeToolApprove == nil {
			continue
		}
		if h.Order < DefaultApprovalHookOrder {
			preHooks = append(preHooks, h)
		} else {
			postHooks = append(postHooks, h)
		}
	}
	makeIn := func() ToolApproveInput {
		reqCopy := req
		if len(req.ToolInput) > 0 {
			reqCopy.ToolInput = append(json.RawMessage(nil), req.ToolInput...)
		}
		return ToolApproveInput{
			SessionID: tc.SessionID, TurnID: tc.TurnID, CallID: req.CallID,
			CWD: tc.Scope.CWD, PermissionMode: tc.Permission, ReadOnly: tc.EffectiveReadOnly,
			Request: reqCopy, IsEscalation: isEsc, IsDataDirWrite: isDataWrite, Protected: protected,
		}
	}
	finish := func(approved bool, dec ApprovalDecision, source string, retErr error) (ApprovalDecision, error) {
		outcome := ToolApproveOutcome{
			SessionID: tc.SessionID, TurnID: tc.TurnID, CallID: req.CallID, Request: req,
			Approved: approved, Decision: dec, Source: source, IsEscalation: isEsc, IsDataDirWrite: isDataWrite,
		}
		if retErr != nil {
			outcome.Error = retErr.Error()
		}
		for i := len(hooks) - 1; i >= 0; i-- {
			if hooks[i].AfterToolApprove != nil {
				_ = hooks[i].AfterToolApprove(ctx, outcome)
			}
		}
		if source != "always_allow" {
			observeApproval(tc, req, approved, retErr)
		}
		return dec, retErr
	}

	preDec := ToolApprovePass
	for _, h := range preHooks {
		res, err := h.BeforeToolApprove(ctx, makeIn())
		if err != nil {
			continue
		}
		req.Reason = appendPreservingOriginal(origReason, req.Reason, res.AppendReason)
		req.Detail = appendPreservingOriginal(origDetail, req.Detail, res.AppendDetail)
		switch res.Decision {
		case ToolApproveDeny:
			return finish(false, DecisionDeny, "hook", nil)
		case ToolApproveAsk:
			preDec = ToolApproveAsk
		case ToolApproveAllow:
			if !protected && preDec != ToolApproveAsk {
				preDec = ToolApproveAllow
			}
		}
	}

	approved, dec, source, appErr := false, DecisionDeny, "", error(nil)
	switch {
	case !noAlways && !sessionScoped && preDec != ToolApproveAsk && tc.hasAlwaysAllow(req):
		approved, dec, source = true, DecisionAlwaysAllow, "always_allow"
	case !protected && preDec == ToolApproveAllow:
		approved, dec, source = true, DecisionAllowOnce, "hook"
	case tc.approver == nil:
		source = "unavailable"
	default:
		dec, appErr = tc.approver(ctx, req)
		if appErr != nil {
			dec, source = DecisionDeny, "error"
		} else if dec == DecisionAlwaysAllow || dec == DecisionAllowOnce {
			if dec == DecisionAlwaysAllow && (noAlways || !req.AllowAlways || strings.TrimSpace(req.Subject) == "") {
				dec = DecisionAllowOnce
			}
			approved, source = true, "human"
		} else {
			dec, source = DecisionDeny, "human"
		}
	}

	// Order >= 1000 的内层钩子在本体 plume.approval 之后执行：可补充记录或收紧为 deny，绝不可翻盘人工 deny 或放行受保护请求。
	for _, h := range postHooks {
		res, err := h.BeforeToolApprove(ctx, makeIn())
		if err != nil {
			continue
		}
		req.Reason = appendPreservingOriginal(origReason, req.Reason, res.AppendReason)
		req.Detail = appendPreservingOriginal(origDetail, req.Detail, res.AppendDetail)
		if res.Decision == ToolApproveDeny && approved {
			approved, dec, source = false, DecisionDeny, "hook"
		}
	}
	if approved && dec == DecisionAlwaysAllow && !noAlways && !sessionScoped && source == "human" {
		tc.saveAlwaysAllow(req)
	}
	return finish(approved, dec, source, appErr)
}
