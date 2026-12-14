// dispatch_actions.go 实现任务交办确认卡的派单提交（sidechat.dispatch_action）、
// 目标会话跳转（sidechat.open_session）、初始载荷解码、增量合并与去向默认态映射。
package sidechat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/icons"
)

func (c *dispatchController) submitDispatch(att dispatchAttempt) {
	if !c.mounted || c.busyDestSig.Peek() != "" {
		return
	}
	cur := c.detailsSig.Peek()
	if cur.Destination != "" && cur.Status != "failed" {
		return
	}
	if c.view.Call == nil {
		return
	}
	c.busyDestSig.Set(att.destKey)
	c.errTextSig.Set("")
	c.effortOpenSig.Set(false)
	attCopy := att
	c.lastAttempt = &attCopy

	payload := map[string]any{
		"action":          att.action,
		"callId":          cur.CallID,
		"taskId":          cur.TaskID,
		"parentSessionId": firstNonEmpty(cur.ParentID, c.view.OwnerSessionID),
		"childSessionId":  firstNonEmpty(cur.ChildID, c.view.SessionID),
		"title":           cur.Title,
		"instruction":     cur.Instruction,
		"reportBack":      att.reportBack,
	}
	if att.target != "" {
		payload["target"] = att.target
	}
	if att.model != "" {
		payload["model"] = att.model
	}
	if att.effort != "" {
		payload["thinkingEffort"] = att.effort
	}
	if c.view.Gesture != nil {
		target := firstNonEmpty(cur.TaskID, cur.CallID, c.view.SurfaceID)
		if tok, err := c.view.Gesture(rpcDispatchAction, target); err == nil && tok != "" {
			payload["gestureToken"] = tok
		}
	}

	c.view.Call(rpcDispatchAction, marshalJSON(payload), func(raw json.RawMessage, err error) {
		if !c.mounted {
			return
		}
		c.busyDestSig.Set("")
		if err != nil {
			c.errTextSig.Set(err.Error())
			return
		}
		var res dispatchActionResult
		// 部分后端或精简应答仅返回 ok/taskId，缺失可选字段时按默认映射补全。
		_ = decodeJSON(raw, &res)
		if errMsg := firstNonEmpty(res.ErrorText, res.Error); errMsg != "" && !res.OK {
			c.errTextSig.Set(errMsg)
			return
		}
		c.errTextSig.Set("")
		c.lastAttempt = nil

		next := c.detailsSig.Peek()
		if res.TaskID != "" {
			next.TaskID = strings.TrimSpace(res.TaskID)
		}
		if res.QueueItemID != "" {
			next.QueueItemID = strings.TrimSpace(res.QueueItemID)
		}
		if res.Status != "" {
			next.Status = strings.ToLower(strings.TrimSpace(res.Status))
		} else {
			next.Status = defaultStatusForAction(att.action)
		}
		if res.Destination != "" {
			next.Destination = strings.ToLower(strings.TrimSpace(res.Destination))
		} else {
			next.Destination = defaultDestinationForAction(att.action)
		}
		if res.TargetSessionID != "" {
			next.TargetSessionID = strings.TrimSpace(res.TargetSessionID)
		} else if att.target != "" {
			next.TargetSessionID = att.target
		} else if next.Destination == "main" {
			next.TargetSessionID = next.ParentID
		} else if next.Destination == "here" {
			next.TargetSessionID = next.ChildID
		}
		if res.TargetTitle != "" {
			next.TargetTitle = strings.TrimSpace(res.TargetTitle)
		} else if att.targetTitle != "" {
			next.TargetTitle = att.targetTitle
		}
		next.ErrorText = ""
		c.detailsSig.Set(next)
	})
}

func (c *dispatchController) openTargetSession(targetSessionID string) {
	sid := strings.TrimSpace(targetSessionID)
	if !c.mounted || sid == "" || c.view.Call == nil {
		return
	}
	payload := map[string]any{
		"sessionId":       sid,
		"targetSessionId": sid,
		"parentSessionId": firstNonEmpty(c.detailsSig.Peek().ParentID, c.view.OwnerSessionID),
	}
	if c.view.Gesture != nil {
		tok, err := c.view.Gesture("openPanel", "side-chat")
		if err != nil {
			c.errTextSig.Set(fmt.Sprintf("%v", err))
			return
		}
		if tok != "" {
			payload["gestureToken"] = tok
		}
	}
	c.errTextSig.Set("")
	c.view.Call(rpcOpenSession, marshalJSON(payload), func(_ json.RawMessage, err error) {
		if !c.mounted {
			return
		}
		if err != nil {
			c.errTextSig.Set(err.Error())
		}
	})
}

func decodeInitialDispatch(v pluginsurface.View) (dispatchDetails, dispatchToolContext) {
	var toolCtx dispatchToolContext
	var det dispatchDetails

	trimmed := bytes.TrimSpace(v.InitialContext)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		// InitialContext 既可能是 ToolCardContext 封装也可能是扁平 DispatchCardDetails，允许部分字段缺省。
		_ = json.Unmarshal(trimmed, &toolCtx)
		if len(bytes.TrimSpace(toolCtx.Details)) > 0 {
			_ = json.Unmarshal(toolCtx.Details, &det)
		} else {
			_ = json.Unmarshal(trimmed, &det)
		}
		if len(toolCtx.Peers) > 0 && len(det.Peers) == 0 {
			det.Peers = toolCtx.Peers
		}
		if len(toolCtx.SpawnedSessions) > 0 && len(det.SpawnedSessions) == 0 {
			det.SpawnedSessions = toolCtx.SpawnedSessions
		}
		if len(bytes.TrimSpace(toolCtx.Input)) > 0 {
			var in struct {
				Title       string `json:"title"`
				Instruction string `json:"instruction"`
				Direct      bool   `json:"direct"`
			}
			if json.Unmarshal(toolCtx.Input, &in) == nil {
				if det.Title == "" {
					det.Title = strings.TrimSpace(in.Title)
				}
				if det.Instruction == "" {
					det.Instruction = strings.TrimSpace(in.Instruction)
				}
				if det.Mode == "" {
					if in.Direct {
						det.Mode = "direct"
					} else {
						det.Mode = "card"
					}
				}
			}
		}
	}

	det.normalize()
	if det.CallID == "" {
		det.CallID = strings.TrimSpace(toolCtx.CallID)
	}
	if det.ChildID == "" {
		det.ChildID = firstNonEmpty(toolCtx.SessionID, v.SessionID)
	}
	if det.ParentID == "" {
		det.ParentID = strings.TrimSpace(v.OwnerSessionID)
	}
	if det.Mode == "direct" && det.Destination == "" {
		det.Destination = "main"
		if det.TargetSessionID == "" {
			det.TargetSessionID = det.ParentID
		}
	}
	return det, toolCtx
}

func mergeDispatchDetails(prev, next dispatchDetails) dispatchDetails {
	out := next
	if out.Mode == "" {
		out.Mode = prev.Mode
	}
	if out.CallID == "" {
		out.CallID = prev.CallID
	}
	if out.TaskID == "" {
		out.TaskID = prev.TaskID
	}
	if out.QueueItemID == "" {
		out.QueueItemID = prev.QueueItemID
	}
	if out.ParentID == "" {
		out.ParentID = prev.ParentID
	}
	if out.ChildID == "" {
		out.ChildID = prev.ChildID
	}
	if out.Title == "" {
		out.Title = prev.Title
	}
	if out.Instruction == "" {
		out.Instruction = prev.Instruction
	}
	if out.TargetTitle == "" && out.TargetSessionID == prev.TargetSessionID {
		out.TargetTitle = prev.TargetTitle
	}
	if len(out.Peers) == 0 {
		out.Peers = prev.Peers
	}
	if len(out.SpawnedSessions) == 0 {
		out.SpawnedSessions = prev.SpawnedSessions
	}
	if len(out.Targets) == 0 {
		out.Targets = prev.Targets
	}
	return out
}

func resolveDestIcon(dest, status string) *ui.SVG {
	switch dest {
	case "existing":
		return icons.Repeat
	case "new":
		return icons.SquarePen
	case "here":
		return icons.MessageCircle
	default:
		if status == "dismissed" || status == "stopped" || status == "cancelled" {
			return icons.XCircle
		}
		return icons.Forward
	}
}

func defaultDestinationForAction(act string) string {
	switch act {
	case "peer", "existing":
		return "existing"
	case "new", "new_session":
		return "new"
	case "here", "do_here":
		return "here"
	default:
		return "main"
	}
}

func defaultStatusForAction(act string) string {
	switch act {
	case "peer", "existing", "send":
		return "sent"
	case "new", "new_session", "here", "do_here":
		return "running"
	case "dismiss", "ignore":
		return "dismissed"
	default:
		return "queued"
	}
}
