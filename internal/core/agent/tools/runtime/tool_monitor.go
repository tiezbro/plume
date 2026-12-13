// tool_monitor.go 实现顶层会话专属 monitor 流式监视工具：1s 首批/10s 最小间隔/4000 字尾窗/单行 1000 字 ANSI 清洗与 max_events/idle_timeout 自停。
package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"plume/internal/core/agent"
	"plume/internal/core/agent/prompt"
	"plume/internal/core/agent/runtime/bgjobs"
	"plume/internal/core/llm"
	"plume/internal/infra/locales"
)

type monitorTool struct {
	deps Deps
}

// ReadOnly 返回 false，启动后台监视器会派生持续运行的子进程。
func (monitorTool) ReadOnly() bool { return false }

// TopLevelOnly 返回 true，仅允许顶层会话挂载长期后台流式监视器。
func (monitorTool) TopLevelOnly() bool { return true }

// Meta 返回 monitor 工具的系统提示词元信息。
func (monitorTool) Meta() prompt.ToolMeta {
	return prompt.ToolMeta{Name: "monitor", Kind: prompt.ToolKindWatch, Plugin: "plume.tools", Builtin: true}
}

// Definition 返回 monitor 工具的 JSON Schema 定义。
func (monitorTool) Definition() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name: "monitor",
		Description: "Run a long-lived streaming watcher command (`tail -f`, build/test watch mode, continuous log stream) and deliver filtered new output lines as background messages while it runs. " +
			"Not for one-shot delayed checks (use schedule_wakeup), scheduled/recurring polling (use cron_create), or normal background builds (use bash with run_in_background=true). " +
			"Filter output inside the command with line-buffering (`grep --line-buffered`, `sed -u`). Top-level conversations only.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command":     map[string]any{"type": "string", "description": "Long-lived command to watch; stdout and stderr lines are ANSI-cleaned and batched."},
				"description": map[string]any{"type": "string", "description": "Plain-language summary of what this monitor watches."},
				"max_events": map[string]any{
					"type":        "integer",
					"description": fmt.Sprintf("Auto-stop after this many cleaned lines (%d..%d, default %d).", bgjobs.MonitorMinMaxEvents, bgjobs.MonitorMaxMaxEvents, bgjobs.MonitorDefaultMaxEvents),
				},
				"idle_timeout": map[string]any{
					"type": "integer",
					"description": fmt.Sprintf(
						"Auto-stop after this many milliseconds without output (%d..%d, default %d).",
						bgjobs.MonitorMinIdleTimeout/time.Millisecond,
						bgjobs.MonitorMaxIdleTimeout/time.Millisecond,
						bgjobs.MonitorDefaultIdleTimeout/time.Millisecond,
					),
				},
				"idle_timeout_sec": map[string]any{
					"type":        "integer",
					"description": "Optional idle timeout in seconds (1..3600, default 600; alias for idle_timeout).",
				},
			},
			"required": []string{"command"},
		},
	}
}

// Execute 启动流式监视命令并将其输出事件按聚批策略回报至当前会话。
func (t monitorTool) Execute(ctx context.Context, tc *agent.ToolContext, input json.RawMessage) agent.ToolOutput {
	var args struct {
		Command        string `json:"command"`
		Description    string `json:"description"`
		MaxEvents      int    `json:"max_events"`
		IdleTimeoutMS  int    `json:"idle_timeout"`
		IdleTimeoutSec int    `json:"idle_timeout_sec"`
	}
	if err := json.Unmarshal(input, &args); err != nil || strings.TrimSpace(args.Command) == "" {
		return agent.ToolOutput{Content: "缺少 command 参数", IsError: true, Summary: locales.ToolSummaryInvalidArgs("monitor")}
	}
	if tc == nil || !tc.IsTopLevel {
		return agent.ToolOutput{
			Content: "monitor is only available in top-level conversations (sub-sessions and detached sidechats cannot receive background monitor deliveries). Use bash with run_in_background=true and bash_output instead.",
			IsError: true,
			Summary: "monitor 仅限顶层会话使用",
		}
	}

	mgr := t.deps.resolveBgJobs(tc)
	if mgr == nil {
		return agent.ToolOutput{Content: "后台任务管理器不可用，无法启动 monitor。", IsError: true, Summary: locales.ToolSummaryStartCmdFailed()}
	}

	policy, denied := AuthorizeCommand(ctx, tc, "monitor", args.Command, args.Description, false, "")
	if denied != nil {
		return *denied
	}

	rawIdle := time.Duration(0)
	if args.IdleTimeoutMS > 0 {
		rawIdle = time.Duration(args.IdleTimeoutMS) * time.Millisecond
	} else if args.IdleTimeoutSec > 0 {
		rawIdle = time.Duration(args.IdleTimeoutSec) * time.Second
	}
	maxEvents, idleTimeout := bgjobs.ClampMonitorLimits(args.MaxEvents, rawIdle)

	label := CommandLabel(args.Description, args.Command)
	relBg, bgErr := acquireBackgroundMutation(tc, args.Command)
	if bgErr != nil {
		return StartCommandError(bgErr, label)
	}
	snap, err := mgr.Launch(bgjobs.LaunchRequest{
		SessionID:       tc.SessionID,
		ToolCallID:      tc.CallID,
		Kind:            bgjobs.KindMonitor,
		Command:         args.Command,
		Description:     strings.TrimSpace(args.Description),
		CWD:             tc.Scope.CWD,
		Policy:          policy,
		TopLevelDeliver: true,
		MaxEvents:       maxEvents,
		IdleTimeout:     idleTimeout,
		GatherDelay:     bgjobs.MonitorGatherDelay,
		MinInterval:     bgjobs.MonitorMinInterval,
	})
	if err != nil {
		if relBg != nil {
			relBg()
		}
		return StartCommandError(err, label)
	}
	trackBackgroundMutation(mgr, tc.SessionID, snap.ID, relBg)

	det, _ := json.Marshal(map[string]any{
		"kind":        "monitor",
		"id":          snap.ID,
		"jobId":       snap.ID,
		"command":     args.Command,
		"maxEvents":   maxEvents,
		"idleTimeout": int(idleTimeout / time.Millisecond),
		"outputPath":  snap.LogPath,
		"logAddress":  snap.LogAddress,
	})
	msg := fmt.Sprintf(
		"Started monitor %s. Keep working: new output lines are ANSI-cleaned (max %d chars/line) and delivered in batches "+
			"(%ds initial gather, at least %ds between batches, keeping the newest %d chars). "+
			"It auto-stops after %d events or %ds without output (or when the user presses Stop). "+
			"Stop it early with bash_output({ job_id: %q, kill: true }).",
		snap.ID,
		bgjobs.MonitorLineMaxChars,
		int(bgjobs.MonitorGatherDelay/time.Second),
		int(bgjobs.MonitorMinInterval/time.Second),
		bgjobs.MonitorDeliveryMaxChars,
		maxEvents,
		int(idleTimeout/time.Second),
		snap.ID,
	)
	return agent.ToolOutput{
		Content: msg,
		Summary: fmt.Sprintf("已启动监视：%s", label),
		Details: det,
	}
}
