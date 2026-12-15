// exec_approval_eval.go 实现统一审批契约的结构化裁决引擎（confirm/read/write/bash/network × Enforcement）与零信任 MCP 校验。
package capimpl

import (
	"path/filepath"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent"
	"plume/internal/core/workspace"
	"plume/internal/core/workspace/approval"
	"plume/internal/plugin/host/capgate"
)

type approvalEval struct {
	denied       bool
	denyReason   string
	needAsk      bool
	mustAskHuman bool
	allowAlways  bool
	subject      string
	reason       string
	isEscalation bool
}

func (r *Router) isMCPVerifiedBypass(req capgate.Request, binding CallBinding, tc *agent.ToolContext, in pluginapi.ApproveRequest) bool {
	if !in.MCPVerified || strings.TrimSpace(in.MCPConnection) == "" || in.ForceHuman || in.Escalate {
		return false
	}
	if req.Capability == pluginapi.CapApprovalAskLayer {
		return false
	}
	// 仅非文件/非命令/非网络/非权限扩展的 confirm 审批允许经引擎活跃 mcpbridge 路由免除重复外层弹窗。
	if in.Op != pluginapi.ApproveOpConfirm {
		return false
	}
	if strings.TrimSpace(binding.EngineID) == "" || req.Caller.InstanceGen == 0 {
		return false
	}
	if len(cleanApprovalPaths(in.Paths)) > 0 || strings.TrimSpace(in.Command) != "" || strings.TrimSpace(in.DiffPath) != "" {
		return false
	}
	if isPermissionExtensionRequest(in) {
		return false
	}
	sessionID := firstNonEmpty(binding.SessionID, req.SessionID)
	turnID := firstNonEmpty(tc.TurnID, req.CallID)
	return r.hasActiveMCPTurnRoute(req.Caller.PluginID, req.Caller.InstanceGen, sessionID, turnID)
}

func isPermissionExtensionRequest(in pluginapi.ApproveRequest) bool {
	for _, raw := range []string{in.Action, in.ToolName} {
		low := strings.ToLower(strings.TrimSpace(raw))
		if low == "process.escalate" || low == "escalate" || strings.Contains(low, "permission") {
			return true
		}
	}
	return false
}

func evaluateStructuredApproval(scope workspace.Scope, tc *agent.ToolContext, caller capgate.CallerIdentity, in pluginapi.ApproveRequest) (approvalEval, error) {
	perm := approval.NormalizeMode(approval.PermissionMode(tc.Permission))
	switch in.Op {
	case pluginapi.ApproveOpConfirm:
		return evaluateConfirmApproval(scope, perm, caller, in)
	case pluginapi.ApproveOpRead:
		return evaluateReadApproval(scope, perm, in), nil
	case pluginapi.ApproveOpWrite:
		return evaluateWriteApproval(scope, perm, tc.EffectiveReadOnly, in), nil
	case pluginapi.ApproveOpBash:
		return evaluateBashApproval(scope, perm, tc.EffectiveReadOnly, in), nil
	case pluginapi.ApproveOpNetwork:
		return evaluateNetworkApproval(scope, perm, in), nil
	default:
		return approvalEval{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "approval.request requires valid op")
	}
}

func evaluateConfirmApproval(scope workspace.Scope, perm approval.PermissionMode, caller capgate.CallerIdentity, in pluginapi.ApproveRequest) (approvalEval, error) {
	if firstNonEmpty(in.Title, in.Action, in.Description) == "" {
		return approvalEval{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "approval.request requires title or description")
	}
	out := approvalEval{
		needAsk:      true,
		mustAskHuman: in.ForceHuman || in.Escalate,
		isEscalation: in.Escalate,
		reason:       firstNonEmpty(in.Reason, in.Description),
	}
	for _, raw := range cleanApprovalPaths(in.Paths) {
		resolved := resolveApprovalPath(scope.CWD, in.CWD, raw)
		if rDec := approval.EvaluateRead(scope, resolved, perm); rDec.MustAskHuman {
			out.mustAskHuman = true
			out.reason = firstNonEmpty(out.reason, rDec.Reason)
		}
	}
	if !out.mustAskHuman && in.AllowAlways && strings.TrimSpace(in.Subject) != "" && !caller.StewardActive {
		out.allowAlways = true
		out.subject = strings.TrimSpace(in.Subject)
	}
	return out, nil
}

func evaluateReadApproval(scope workspace.Scope, perm approval.PermissionMode, in pluginapi.ApproveRequest) approvalEval {
	paths := cleanApprovalPaths(in.Paths)
	incomplete := len(paths) == 0 || in.PathsTruncated > 0 || (in.PathsComplete != nil && !*in.PathsComplete)
	var out approvalEval
	var grantRoot string
	mixedRoots := false
	askSubject := ""
	canAlways := true

	for _, raw := range paths {
		resolved := resolveApprovalPath(scope.CWD, in.CWD, raw)
		dec := approval.EvaluateRead(scope, resolved, perm)
		root := approval.ReadGrantRoot(dec.Path)
		if grantRoot == "" {
			grantRoot = root
		} else if root == "" || root != grantRoot {
			mixedRoots = true
		}
		if dec.Denied {
			out.denied = true
			out.denyReason = firstNonEmpty(out.denyReason, dec.DenyMessage)
		}
		if dec.NeedAsk {
			out.needAsk = true
			out.reason = firstNonEmpty(out.reason, dec.Reason)
			if dec.MustAskHuman {
				out.mustAskHuman = true
				canAlways = false
			} else if !dec.AllowAlways || dec.Subject == "" {
				canAlways = false
			} else if askSubject == "" {
				askSubject = dec.Subject
			} else if askSubject != dec.Subject {
				canAlways = false
			}
		}
	}
	if incomplete && perm != approval.PermissionFull {
		out.needAsk = true
		canAlways = false
		out.reason = firstNonEmpty(out.reason, in.Reason, in.Description, "无法完整确认待读取路径")
	}
	if out.needAsk && canAlways && !incomplete && (!mixedRoots || len(paths) == 1) && askSubject != "" {
		out.allowAlways = true
		out.subject = askSubject
	}
	if in.Enforcement == pluginapi.EnforcementNativeAutoEscalated && perm == approval.PermissionAuto {
		out.needAsk = true
		out.allowAlways = false
		out.subject = ""
		out.reason = firstNonEmpty(out.reason, in.Reason, in.Description, "外部执行引擎主动上报读审批回调，须人工确认")
	}
	if in.ForceHuman || in.Escalate {
		out.needAsk = true
		out.mustAskHuman = true
		out.isEscalation = in.Escalate
		out.allowAlways = false
		out.subject = ""
	}
	return out
}

func evaluateWriteApproval(scope workspace.Scope, perm approval.PermissionMode, readOnly bool, in pluginapi.ApproveRequest) approvalEval {
	if readOnly {
		return approvalEval{
			denied:     true,
			denyReason: approval.EvaluateWrite(scope, "", perm, true).DenyMessage,
		}
	}
	paths := cleanApprovalPaths(in.Paths)
	incomplete := len(paths) == 0 || in.PathsTruncated > 0 || (in.PathsComplete != nil && !*in.PathsComplete)
	var out approvalEval
	askSubject := ""
	canAlways := true

	for _, raw := range paths {
		resolved := resolveApprovalPath(scope.CWD, in.CWD, raw)
		dec := approval.EvaluateWrite(scope, resolved, perm, false)
		if dec.Denied {
			out.denied = true
			out.denyReason = firstNonEmpty(out.denyReason, dec.DenyMessage)
			continue
		}
		if dec.NeedAsk {
			out.needAsk = true
			out.reason = firstNonEmpty(out.reason, dec.Reason)
			if dec.MustAskHuman {
				out.mustAskHuman = true
				canAlways = false
			} else if !dec.AllowAlways || dec.Subject == "" {
				canAlways = false
			} else if askSubject == "" {
				askSubject = dec.Subject
			} else if askSubject != dec.Subject {
				canAlways = false
			}
		}
	}
	if out.denied {
		return out
	}
	if incomplete {
		out.needAsk = true
		out.mustAskHuman = true
		out.isEscalation = in.Escalate
		out.allowAlways = false
		out.subject = ""
		out.reason = firstNonEmpty(out.reason, in.Reason, in.Description, "待写入路径列表为空或被截断，须人工确认")
		return out
	}
	if out.needAsk && canAlways && !out.mustAskHuman && askSubject != "" {
		out.allowAlways = true
		out.subject = askSubject
	}
	if in.Enforcement == pluginapi.EnforcementNativeAutoEscalated && perm == approval.PermissionAuto {
		out.needAsk = true
		out.allowAlways = false
		out.subject = ""
		out.reason = firstNonEmpty(out.reason, in.Reason, in.Description, "外部执行引擎主动上报写审批回调，须人工确认")
	}
	if in.ForceHuman || in.Escalate {
		out.needAsk = true
		out.mustAskHuman = true
		out.isEscalation = in.Escalate
		out.allowAlways = false
		out.subject = ""
	}
	return out
}

func evaluateBashApproval(scope workspace.Scope, perm approval.PermissionMode, readOnly bool, in pluginapi.ApproveRequest) approvalEval {
	cmd := strings.TrimSpace(in.Command)
	if cmd == "" {
		if readOnly {
			return approvalEval{denied: true, denyReason: approval.EvaluateBash(scope, "", perm, true, in.Escalate, in.Reason).DenyMessage}
		}
		return approvalEval{
			needAsk:      true,
			mustAskHuman: true,
			isEscalation: in.Escalate,
			reason:       firstNonEmpty(in.Reason, in.Description, "命令内容为空，须人工确认"),
		}
	}

	evalCmd := cmd
	customCWD := false
	if rawCWD := strings.TrimSpace(in.CWD); rawCWD != "" {
		absCWD := workspace.ExpandAndAbs(scope.CWD, rawCWD)
		if absCWD != "" && !workspace.SameFilePath(scope.CWD, absCWD) {
			// 通过前置 cd -- 仅作命令内相对路径解析基准，防 "-" 开头目录名被当选项跳过，且绝不改写 scope.CWD 工作区根。
			evalCmd = "cd -- " + quoteShellToken(absCWD) + " && " + cmd
			customCWD = true
		}
	}
	dec := approval.EvaluateBash(scope, evalCmd, perm, readOnly, in.Escalate, in.Reason)
	if dec.Denied {
		return approvalEval{denied: true, denyReason: dec.DenyMessage}
	}
	out := approvalEval{
		needAsk:      dec.NeedAsk,
		mustAskHuman: dec.MustAskHuman,
		allowAlways:  dec.AllowAlways && !dec.MustAskHuman && !customCWD,
		subject:      dec.Subject,
		reason:       dec.Reason,
		isEscalation: in.Escalate && (perm != approval.PermissionFull || readOnly),
	}

	isRO := approval.IsReadOnlyCommand(cmd)
	pathsNeedAsk := false
	pathsDisallowAlways := false
	for _, raw := range cleanApprovalPaths(in.Paths) {
		resolved := resolveApprovalPath(scope.CWD, in.CWD, raw)
		rDec := approval.EvaluateRead(scope, resolved, perm)
		if rDec.NeedAsk {
			pathsNeedAsk = true
			if rDec.MustAskHuman || !out.needAsk {
				out.needAsk = true
				out.reason = firstNonEmpty(out.reason, rDec.Reason)
			}
			if rDec.MustAskHuman || !rDec.AllowAlways {
				pathsDisallowAlways = true
			}
		}
		if rDec.MustAskHuman {
			out.mustAskHuman = true
		}
		if !isRO {
			wDec := approval.EvaluateWrite(scope, resolved, perm, readOnly)
			if wDec.Denied {
				return approvalEval{denied: true, denyReason: wDec.DenyMessage}
			}
			if wDec.NeedAsk {
				pathsNeedAsk = true
				out.needAsk = true
				out.reason = firstNonEmpty(out.reason, wDec.Reason)
				if wDec.MustAskHuman || !wDec.AllowAlways {
					pathsDisallowAlways = true
				}
			}
			if wDec.MustAskHuman {
				out.mustAskHuman = true
			}
		}
	}
	if in.PathsTruncated > 0 || (in.PathsComplete != nil && !*in.PathsComplete) {
		if !isRO || perm != approval.PermissionFull {
			pathsNeedAsk = true
			pathsDisallowAlways = true
			out.needAsk = true
			if !isRO {
				out.mustAskHuman = true
			}
			out.reason = firstNonEmpty(out.reason, in.Reason, in.Description, "命令关联路径被截断或不完整，须人工确认")
		}
	}
	if out.mustAskHuman || pathsDisallowAlways {
		out.allowAlways = false
		out.subject = ""
	}

	unsandboxedTightened := false
	switch in.Enforcement {
	case "", pluginapi.EnforcementUnsandboxed:
		if perm == approval.PermissionAuto && !isRO {
			if !out.needAsk {
				unsandboxedTightened = true
			}
			out.needAsk = true
			out.reason = firstNonEmpty(out.reason, in.Reason, in.Description, "外部执行引擎无工作区写沙箱，非只读命令须人工确认")
		}
	case pluginapi.EnforcementNativeAutoEscalated:
		if perm == approval.PermissionAuto {
			out.needAsk = true
			out.allowAlways = false
			out.subject = ""
			out.reason = firstNonEmpty(out.reason, in.Reason, in.Description, "外部执行引擎主动上报审批回调，须人工确认")
		}
	}
	canAutoBashAlways := unsandboxedTightened &&
		!out.mustAskHuman && !dec.Risk.Risky && !customCWD &&
		!pathsNeedAsk && !pathsDisallowAlways && out.subject == ""
	if canAutoBashAlways && approval.CanAllowAlwaysCommand(cmd) {
		out.allowAlways = true
		out.subject = "bash:" + cmd
	}
	if in.ForceHuman {
		out.needAsk = true
		out.mustAskHuman = true
		out.allowAlways = false
		out.subject = ""
	}
	return out
}

func evaluateNetworkApproval(scope workspace.Scope, perm approval.PermissionMode, in pluginapi.ApproveRequest) approvalEval {
	var out approvalEval
	for _, raw := range cleanApprovalPaths(in.Paths) {
		resolved := resolveApprovalPath(scope.CWD, in.CWD, raw)
		if rDec := approval.EvaluateRead(scope, resolved, perm); rDec.MustAskHuman {
			out.needAsk = true
			out.mustAskHuman = true
			out.reason = firstNonEmpty(out.reason, rDec.Reason)
		}
	}
	if cmd := strings.TrimSpace(in.Command); cmd != "" {
		if risk := approval.AssessCommand(cmd, scope, perm); risk.MustAskHuman {
			out.needAsk = true
			out.mustAskHuman = true
			out.reason = firstNonEmpty(out.reason, risk.Reason)
		}
	}
	if in.ForceHuman || in.Escalate {
		out.needAsk = true
		out.mustAskHuman = true
		out.isEscalation = in.Escalate
		return out
	}
	if out.mustAskHuman {
		return out
	}
	if perm == approval.PermissionFull {
		return out
	}
	out.needAsk = true
	out.reason = firstNonEmpty(in.Reason, in.Description)
	if in.AllowAlways && strings.TrimSpace(in.Subject) != "" {
		out.allowAlways = true
		out.subject = strings.TrimSpace(in.Subject)
	}
	return out
}

func cleanApprovalPaths(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// resolveApprovalPath 以独立 inCWD 解析相对路径且绝不改写 scope.CWD；
// 保持原始相对段不提前消去 ".."，确保下游软链逃逸与工作区 .env 判定与内置 Agent 完全同源。
func resolveApprovalPath(scopeCWD, inCWD, rawPath string) string {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || strings.TrimSpace(inCWD) == "" {
		return trimmed
	}
	if filepath.IsAbs(trimmed) || trimmed == "~" || strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
		return trimmed
	}
	if len(trimmed) >= 3 && trimmed[1] == ':' && (trimmed[2] == '\\' || trimmed[2] == '/') {
		return trimmed
	}
	base := workspace.ExpandAndAbs(scopeCWD, inCWD)
	if base == "" {
		return trimmed
	}
	return strings.TrimRight(base, `/\`) + string(filepath.Separator) + strings.TrimLeft(trimmed, `/\`)
}
