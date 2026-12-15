// exec_approval.go 实现沙箱命令授权入口（process.exec / process.escalate）、强命名空间隔离审批（approval.request）与 30 分钟非审批提问（human.request）。
package capimpl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/agent"
	"plume/internal/core/agent/workflow"
	"plume/internal/core/workspace/approval"
	"plume/internal/core/workspace/sandbox"
	"plume/internal/plugin/host/capgate"
)

const humanRequestMaxBudget = 30 * time.Minute

type execRequest struct {
	Command       string            `json:"command"`
	Args          []string          `json:"args,omitempty"`
	CWD           string            `json:"cwd,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	TimeoutMs     int               `json:"timeoutMs,omitempty"`
	RecordChanges bool              `json:"recordChanges,omitempty"`
	Reason        string            `json:"reason,omitempty"`
	Description   string            `json:"description,omitempty"`
}

type execResult struct {
	ExitCode int    `json:"exitCode"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	TimedOut bool   `json:"timedOut,omitempty"`
}

type humanReqPayload struct {
	Kind             string          `json:"kind,omitempty"`
	Title            string          `json:"title,omitempty"`
	Question         string          `json:"question,omitempty"`
	Placeholder      string          `json:"placeholder,omitempty"`
	Options          json.RawMessage `json:"options,omitempty"`
	SelectionMode    string          `json:"selectionMode,omitempty"`
	AllowCustomInput bool            `json:"allowCustomInput,omitempty"`
	AllowSkip        bool            `json:"allowSkip,omitempty"`
	Multiline        bool            `json:"multiline,omitempty"`
	Payload          json.RawMessage `json:"payload,omitempty"`
	ActionURL        string          `json:"actionUrl,omitempty"`
	ActionLabel      string          `json:"actionLabel,omitempty"`
}

type humanRespResult struct {
	Answered bool            `json:"answered"`
	Answer   string          `json:"answer,omitempty"`
	Answers  []string        `json:"answers,omitempty"`
	Skipped  bool            `json:"skipped,omitempty"`
	Declined bool            `json:"declined,omitempty"`
	Expired  bool            `json:"expired,omitempty"`
	Payload  json.RawMessage `json:"payload,omitempty"`
}

func (r *Router) handleProcessExec(ctx context.Context, req capgate.Request, isEscalate bool) (json.RawMessage, error) {
	binding, err := r.resolveCallBinding(req)
	if err != nil {
		return nil, err
	}
	tc := cloneToolContextForRequest(binding.ToolCtx, req.CallID, "")
	if !isSafePluginID(req.Caller.PluginID) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid caller pluginId")
	}
	var in execRequest
	if err := decodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	fullCmd := buildShellCommand(in.Command, in.Args)
	if fullCmd == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "process.exec requires command")
	}
	cwd, err := resolveExecCWD(tc.Scope, in.CWD, isEscalate)
	if err != nil {
		return nil, err
	}

	dec := approval.EvaluateBash(tc.Scope, fullCmd, approval.PermissionMode(tc.Permission), tc.EffectiveReadOnly, isEscalate, in.Reason)
	if dec.Denied {
		return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, dec.DenyMessage)
	}

	// 提权执行强制走人工审批且禁用 AllowAlways（绝不允许自动放行或跨命名空间放行）。
	needAsk := dec.NeedAsk || isEscalate
	allowAlways := dec.AllowAlways && !dec.MustAskHuman && !isEscalate && !req.Caller.StewardActive
	subject := dec.Subject
	if !allowAlways {
		subject = ""
	}
	if needAsk {
		title := "确认执行插件命令"
		if isEscalate {
			title = "确认提权执行插件命令"
		}
		reason := firstNonEmpty(dec.Reason, in.Reason, "插件请求执行受控命令")
		approved, aErr := tc.Approve(ctx, agent.ApprovalRequest{
			ToolName:     string(req.Capability),
			Title:        title,
			Summary:      firstNonEmpty(in.Description, fullCmd),
			Reason:       reason,
			Detail:       fullCmd,
			Subject:      subject,
			Plugin:       agent.FormatPluginGrantNamespace(req.Caller.PluginID, binding.EngineID),
			AllowAlways:  allowAlways,
			IsEscalation: isEscalate,
			MustAskHuman: dec.MustAskHuman || isEscalate,
		})
		if aErr != nil {
			return nil, mapApproveError(ctx, aErr)
		}
		if !approved {
			return nil, pluginapi.NewError(pluginapi.CodePermissionDenied, "command execution denied by user")
		}
	}

	effectiveDataDir := firstNonEmpty(tc.Scope.DataDir, r.dataDir)
	policy := sandbox.Policy{
		Mode:          sandbox.Mode(dec.Sandbox),
		WorkspaceRoot: tc.Scope.CWD,
		ScratchDirs:   tc.Scope.ScratchDirs,
		DataDir:       effectiveDataDir,
	}
	return r.runSandboxedCommand(ctx, tc, req.SessionID, policy, fullCmd, cwd, in)
}

func (r *Router) handleApprovalRequest(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	binding, err := r.resolveCallBinding(req)
	if err != nil {
		return nil, err
	}
	if !isSafePluginID(req.Caller.PluginID) {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid caller pluginId")
	}
	var in pluginapi.ApproveRequest
	if err := decodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	if err := pluginapi.ValidateApproveRequest(in); err != nil {
		return nil, err
	}

	tcCopy := cloneToolContextForRequest(binding.ToolCtx, req.CallID, in.RequestID)
	if r.isMCPVerifiedBypass(req, binding, tcCopy, in) {
		return marshalJSON(pluginapi.ApproveResult{Decision: pluginapi.ApproveDecisionAutoAllowed})
	}

	scope := tcCopy.Scope
	if strings.TrimSpace(scope.DataDir) == "" && r.dataDir != "" {
		scope.DataDir = r.dataDir
	}
	eval, err := evaluateStructuredApproval(scope, tcCopy, req.Caller, in)
	if err != nil {
		return nil, err
	}
	if eval.denied {
		return marshalJSON(pluginapi.ApproveResult{
			Decision: pluginapi.ApproveDecisionPolicyDeny,
			Reason:   eval.denyReason,
		})
	}
	if !eval.needAsk {
		return marshalJSON(pluginapi.ApproveResult{Decision: pluginapi.ApproveDecisionAutoAllowed})
	}

	title := firstNonEmpty(in.Title, in.Action, string(in.Op))
	summary := firstNonEmpty(in.Description, in.Command, firstNonEmpty(in.Paths...), title)
	reason := firstNonEmpty(eval.reason, in.Reason, in.Description)
	detail := firstNonEmpty(in.Command, strings.Join(cleanApprovalPaths(in.Paths), "\n"), strings.TrimSpace(string(in.Details)))
	mustAsk := eval.mustAskHuman || in.ForceHuman
	subject := strings.TrimSpace(eval.subject)
	allowAlways := eval.allowAlways && subject != "" && !mustAsk && !eval.isEscalation && !req.Caller.StewardActive && !tcCopy.DisableAlwaysAllow
	if !allowAlways {
		subject = ""
	}
	// 硬安全不变量：由宿主从权威绑定上下文构造 pluginID[/engineID] 命名空间，绝不采信插件伪造字段。
	grantNS := agent.FormatPluginGrantNamespace(req.Caller.PluginID, binding.EngineID)
	dec, aErr := tcCopy.ApproveDecision(ctx, agent.ApprovalRequest{
		ToolName:     firstNonEmpty(in.ToolName, in.Action, string(req.Capability)),
		Title:        title,
		Summary:      summary,
		Reason:       reason,
		Detail:       detail,
		DiffPath:     in.DiffPath,
		DiffOld:      in.DiffOld,
		DiffNew:      in.DiffNew,
		Subject:      subject,
		Plugin:       grantNS,
		AllowAlways:  allowAlways,
		IsEscalation: eval.isEscalation,
		MustAskHuman: mustAsk,
	})
	if aErr != nil {
		return nil, mapApproveError(ctx, aErr)
	}
	outDec := pluginapi.ApproveDecisionDenied
	switch dec {
	case agent.DecisionAlwaysAllow:
		outDec = pluginapi.ApproveDecisionAlwaysAllow
	case agent.DecisionAllowOnce:
		outDec = pluginapi.ApproveDecisionAllowOnce
	}
	return marshalJSON(pluginapi.ApproveResult{Decision: outDec})
}

func (r *Router) handleHumanRequest(ctx context.Context, req capgate.Request) (json.RawMessage, error) {
	binding, err := r.resolveCallBinding(req)
	if err != nil {
		return nil, err
	}
	tc := cloneToolContextForRequest(binding.ToolCtx, req.CallID, "")
	if tc.HumanRequester == nil {
		return nil, pluginapi.NewError(pluginapi.CodeUnsupported, "human request channel unavailable")
	}
	var in humanReqPayload
	if err := decodePayload(req.Payload, &in); err != nil {
		return nil, err
	}
	title := firstNonEmpty(in.Title, in.Question)
	if title == "" {
		return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "human.request requires question or title")
	}
	if err := pluginapi.ValidateAskHumanAction(in.ActionURL, in.ActionLabel); err != nil {
		return nil, err
	}
	kind := workflow.HumanKindQuestion
	if strings.EqualFold(strings.TrimSpace(in.Kind), string(workflow.HumanKindPlan)) {
		kind = workflow.HumanKindPlan
	}
	payload, err := buildHumanRequestPayload(req.Payload, in, kind, title)
	if err != nil {
		return nil, err
	}

	askCtx, cancel := context.WithTimeout(ctx, humanRequestMaxBudget)
	defer cancel()

	resp, err := tc.AskHuman(askCtx, workflow.HumanRequest{
		SessionID: firstNonEmpty(tc.SessionID, req.SessionID),
		CallID:    firstNonEmpty(tc.CallID, req.CallID),
		Kind:      kind,
		Title:     title,
		Payload:   payload,
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, capgate.ContextError(ctx)
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(askCtx.Err(), context.DeadlineExceeded) {
			return marshalJSON(humanRespResult{Answered: false, Expired: true})
		}
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "human.request failed: "+err.Error())
	}

	out := humanRespResult{
		Declined: resp.Declined,
		Expired:  resp.Expired,
		Payload:  cloneRaw(resp.Payload),
	}
	if len(bytes.TrimSpace(resp.Payload)) > 0 {
		applyHumanPayloadReply(&out, resp.Payload)
	}
	out.Answered = !out.Declined && !out.Expired && !out.Skipped
	return marshalJSON(out)
}

func buildHumanRequestPayload(rawReq json.RawMessage, in humanReqPayload, kind workflow.HumanRequestKind, title string) (json.RawMessage, error) {
	base := in.Payload
	if len(bytes.TrimSpace(base)) == 0 {
		base = cloneRaw(rawReq)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(base, &obj); err != nil || obj == nil {
		if in.ActionURL != "" || in.ActionLabel != "" {
			return nil, pluginapi.NewError(pluginapi.CodeInvalidArgument, "human.request payload must be a JSON object")
		}
		return base, nil
	}
	nestedURL, err := decodeOptionalJSONString(obj, "actionUrl")
	if err != nil {
		return nil, err
	}
	nestedLabel, err := decodeOptionalJSONString(obj, "actionLabel")
	if err != nil {
		return nil, err
	}
	if err := pluginapi.ValidateAskHumanAction(nestedURL, nestedLabel); err != nil {
		return nil, err
	}
	changed := false
	if in.ActionURL != "" {
		encoded, err := json.Marshal(in.ActionURL)
		if err != nil {
			return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "failed to encode human.request actionUrl")
		}
		obj["actionUrl"] = encoded
		changed = true
	}
	if in.ActionLabel != "" {
		encoded, err := json.Marshal(in.ActionLabel)
		if err != nil {
			return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "failed to encode human.request actionLabel")
		}
		obj["actionLabel"] = encoded
		changed = true
	}
	if kind == workflow.HumanKindQuestion {
		if rawQ, hasQ := obj["question"]; !hasQ || len(bytes.TrimSpace(rawQ)) == 0 || bytes.Equal(bytes.TrimSpace(rawQ), []byte(`""`)) {
			if encoded, err := json.Marshal(title); err == nil {
				obj["question"] = encoded
				changed = true
			}
		}
		optCount := 0
		if rawOpts, hasOpts := obj["options"]; hasOpts {
			norm, count, optChanged := normalizeHumanOptions(rawOpts)
			optCount = count
			if optChanged {
				obj["options"] = norm
				changed = true
			}
		} else if len(bytes.TrimSpace(in.Options)) > 0 {
			norm, count, _ := normalizeHumanOptions(in.Options)
			optCount = count
			if len(norm) > 0 {
				obj["options"] = norm
				changed = true
			}
		}
		if optCount == 0 || in.AllowCustomInput {
			obj["allowCustomInput"] = json.RawMessage("true")
			changed = true
		}
		if strings.EqualFold(strings.TrimSpace(in.SelectionMode), "multi") {
			obj["selectionMode"] = json.RawMessage(`"multi"`)
			changed = true
		}
		if in.AllowSkip {
			obj["allowSkip"] = json.RawMessage("true")
			changed = true
		}
	}
	if !changed {
		return base, nil
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return nil, pluginapi.NewError(pluginapi.CodeHandlerError, "failed to encode human.request payload")
	}
	return out, nil
}

func decodeOptionalJSONString(obj map[string]json.RawMessage, key string) (string, error) {
	raw, exists := obj[key]
	if !exists {
		return "", nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "human.request "+key+" must be a string")
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", pluginapi.NewError(pluginapi.CodeInvalidArgument, "human.request "+key+" must be a string")
	}
	return s, nil
}
