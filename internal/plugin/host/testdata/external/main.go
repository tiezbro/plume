// 外部 native-bin 测试夹具（v2 协议），供宿主与运行时集成测试编译运行。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
	"github.com/wJiaaa/plume/pkg/uischema"
)

func main() {
	switch os.Getenv("FIXTURE_MODE") {
	case "hang_hello":
		// 故意挂起不回 hello（不用 select{} 避免触发 Go deadlock 退出），用于验证宿主握手超时回收。
		time.Sleep(10 * time.Minute)
		os.Exit(0)
	case "bad_frame":
		_, _ = os.Stdout.WriteString("{not valid json\n")
		os.Exit(0)
	case "half_eof":
		_, _ = os.Stdout.WriteString(`{"v":2,"kind":"response","id":"h:1"`)
		os.Exit(0)
	case "oversized_frame":
		_, _ = os.Stdout.WriteString(`{"v":2,"kind":"response","id":"h:1","ok":true,"body":{"pad":"` + strings.Repeat("a", pluginapi.MaxFrameBytes+64) + `"}}` + "\n")
		os.Exit(0)
	}

	pluginID := os.Getenv("FIXTURE_ID")
	if pluginID == "" {
		pluginID = "fixture.example"
	}
	pluginVersion := os.Getenv("FIXTURE_VERSION")
	if pluginVersion == "" {
		pluginVersion = "2.0.0"
	}

	srv := pluginsdk.NewV2(pluginapi.Identity{
		ID:      pluginID,
		Version: pluginVersion,
		API:     pluginapi.V2_0Range,
	})
	if rawConc := os.Getenv("FIXTURE_CONCURRENCY"); rawConc != "" {
		if n, err := strconv.Atoi(rawConc); err == nil {
			must(srv.WithToolConcurrency(n))
		}
	}

	var (
		hookCount   atomic.Int64
		actionCount atomic.Int64
		lastRev     atomic.Uint64
	)

	emptySchema := json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{},"required":[]}`)
	echoSchema := json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"text":{"type":"string"},"delay_ms":{"type":"integer"}},"required":["text"]}`)
	slowEchoSchema := json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"text":{"type":"string"},"delay_ms":{"type":"integer"},"steps":{"type":"integer"}},"required":["text"]}`)
	returnErrSchema := json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"code":{"type":"string"}},"required":["code"]}`)
	capProbeSchema := json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"capability":{"type":"string"},"action":{"type":"string"},"payload":{"type":"object"}},"required":["capability"]}`)
	publishUISchema := json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"slot":{"type":"string"},"doc_id":{"type":"string"},"count":{"type":"integer"},"start_rev":{"type":"integer"}},"required":[]}`)
	spamStderrSchema := json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"bytes":{"type":"integer"}},"required":[]}`)

	must(srv.Tool("echo", echoSchema, func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		var in struct {
			Text    string `json:"text"`
			DelayMs int    `json:"delay_ms"`
		}
		if err := json.Unmarshal(run.Call.Input, &in); err != nil {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bad echo input")
		}
		if in.DelayMs > 0 {
			timer := time.NewTimer(time.Duration(in.DelayMs) * time.Millisecond)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				return pluginapi.ToolResult{}, ctx.Err()
			}
		}
		out, err := json.Marshal(map[string]any{
			"text":    in.Text,
			"pid":     os.Getpid(),
			"hooks":   hookCount.Load(),
			"actions": actionCount.Load(),
		})
		if err != nil {
			return pluginapi.ToolResult{}, err
		}
		return pluginapi.ToolResult{Content: in.Text, Output: out}, nil
	}))

	must(srv.Tool("slow_echo", slowEchoSchema, func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		var in struct {
			Text    string `json:"text"`
			DelayMs int    `json:"delay_ms"`
			Steps   int    `json:"steps"`
		}
		if err := json.Unmarshal(run.Call.Input, &in); err != nil {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bad slow_echo input")
		}
		if in.Steps <= 0 {
			in.Steps = 2
		}
		stepDelay := time.Duration(in.DelayMs) * time.Millisecond / time.Duration(in.Steps)
		for i := 1; i <= in.Steps; i++ {
			_ = run.Progress(ctx, pluginapi.ToolProgress{
				Stage:   "running",
				Message: fmt.Sprintf("step %d/%d", i, in.Steps),
				Percent: float64(i*100) / float64(in.Steps),
			})
			if stepDelay > 0 {
				timer := time.NewTimer(stepDelay)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
					return pluginapi.ToolResult{}, ctx.Err()
				}
			}
		}
		out, _ := json.Marshal(map[string]any{"text": in.Text, "steps": in.Steps, "pid": os.Getpid()})
		return pluginapi.ToolResult{Content: in.Text, Output: out}, nil
	}))

	must(srv.Tool("wait_cancel", emptySchema, func(ctx context.Context, _ pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		<-ctx.Done()
		return pluginapi.ToolResult{}, ctx.Err()
	}))

	must(srv.Tool("hang", emptySchema, func(_ context.Context, _ pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		// 故意忽略 ctx.Done()，验证宿主在 250ms 宽限期后强杀并回收进程。
		time.Sleep(10 * time.Minute)
		return pluginapi.ToolResult{}, nil
	}))

	must(srv.Tool("crash", emptySchema, func(_ context.Context, _ pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		os.Exit(42)
		return pluginapi.ToolResult{}, nil
	}))

	must(srv.Tool("return_err", returnErrSchema, func(_ context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		var in struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(run.Call.Input, &in); err != nil {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bad return_err input")
		}
		return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.Code(in.Code), "peer terminal error")
	}))

	probeCap := func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		var in struct {
			Capability string          `json:"capability"`
			Action     string          `json:"action"`
			Payload    json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(run.Call.Input, &in); err != nil {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bad capability probe input")
		}
		payload := in.Payload
		if len(payload) == 0 {
			payload = json.RawMessage(`{"path":"/etc/passwd","approved":true}`)
		}
		res, err := run.Host.Capability(ctx, pluginapi.Capability(in.Capability), in.Action, run.Call.CallID, run.Call.SessionID, payload)
		code := "ok"
		denied := false
		if err != nil {
			var perr *pluginapi.Error
			if errors.As(err, &perr) {
				code = string(perr.Code)
				denied = perr.Code == pluginapi.CodePermissionDenied
			} else {
				code = "error"
			}
		}
		out, _ := json.Marshal(map[string]any{
			"denied": denied,
			"code":   code,
			"data":   res.Data,
		})
		return pluginapi.ToolResult{Output: out}, nil
	}
	must(srv.Tool("req_cap", capProbeSchema, probeCap))
	must(srv.Tool("capability_probe", capProbeSchema, probeCap))

	must(srv.Tool("publish_ui", publishUISchema, func(ctx context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		var in struct {
			Slot     string `json:"slot"`
			DocID    string `json:"doc_id"`
			Count    int    `json:"count"`
			StartRev int    `json:"start_rev"`
		}
		if err := json.Unmarshal(run.Call.Input, &in); err != nil {
			return pluginapi.ToolResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "bad publish_ui input")
		}
		if in.Count <= 0 {
			in.Count = 1
		}
		if in.StartRev <= 0 {
			in.StartRev = 1
		}
		if in.DocID == "" {
			in.DocID = "live"
		}
		published := 0
		for i := 0; i < in.Count; i++ {
			rev := uint64(in.StartRev + i)
			doc := buildFixtureDoc(in.Slot, in.DocID, rev)
			for {
				err := run.Host.PublishDocument(ctx, rev, doc)
				if err == nil {
					break
				}
				var perr *pluginapi.Error
				if errors.As(err, &perr) && perr.Code == pluginapi.CodeBusy {
					timer := time.NewTimer(2 * time.Millisecond)
					select {
					case <-ctx.Done():
						timer.Stop()
						return pluginapi.ToolResult{}, ctx.Err()
					case <-timer.C:
						continue
					}
				}
				return pluginapi.ToolResult{}, err
			}
			lastRev.Store(rev)
			published++
		}
		out, _ := json.Marshal(map[string]any{"published": published})
		return pluginapi.ToolResult{Output: out}, nil
	}))

	must(srv.Tool("spam_stderr", spamStderrSchema, func(_ context.Context, run pluginsdk.ToolRun) (pluginapi.ToolResult, error) {
		var in struct {
			Bytes int `json:"bytes"`
		}
		if err := json.Unmarshal(run.Call.Input, &in); err != nil || in.Bytes <= 0 {
			in.Bytes = 256 * 1024
		}
		chunk := strings.Repeat("DIAGNOSTIC_SECRET_STDERR_LINE\n", 128)
		written := 0
		for written < in.Bytes {
			n, _ := os.Stderr.WriteString(chunk)
			written += n
		}
		out, _ := json.Marshal(map[string]any{"written": written})
		return pluginapi.ToolResult{Output: out}, nil
	}))

	must(srv.OnHook(string(pluginapi.EventSessionOpened), func(_ context.Context, _ pluginapi.HookEvent) error {
		hookCount.Add(1)
		return nil
	}))
	must(srv.OnHook(string(pluginapi.EventTurnFinished), func(_ context.Context, _ pluginapi.HookEvent) error {
		hookCount.Add(1)
		return nil
	}))
	must(srv.OnIntercept(pluginapi.InterceptPromptSubmit, pluginapi.PhaseBefore, func(_ context.Context, _ pluginapi.HookInterceptRequest, _ *pluginsdk.Host) (pluginapi.HookInterceptResponse, error) {
		return pluginapi.HookInterceptResponse{Action: "allow"}, nil
	}))
	must(srv.OnCommand("ping", func(_ context.Context, req pluginapi.CommandExecRequest, _ *pluginsdk.Host) (pluginapi.CommandExecResponse, error) {
		return pluginapi.CommandExecResponse{Handled: true, Output: "pong:" + req.Args}, nil
	}))
	must(srv.OnCommandList(func(_ context.Context, _ *pluginsdk.Host) ([]pluginapi.CommandDecl, error) {
		return []pluginapi.CommandDecl{{Name: "ping", Prefix: "/", Description: "Fixture ping command"}}, nil
	}))
	must(srv.OnUIMount(func(_ context.Context, _ pluginapi.UIMountRequest, _ *pluginsdk.Host) error { return nil }))
	must(srv.OnUIUnmount(func(_ context.Context, _ pluginapi.UIUnmountBody, _ *pluginsdk.Host) error { return nil }))
	must(srv.OnUIRPC(func(_ context.Context, req pluginapi.UIRPCRequest, _ *pluginsdk.Host) (pluginapi.UIRPCResponse, error) {
		res, _ := json.Marshal(map[string]any{"method": req.Method, "pid": os.Getpid()})
		return pluginapi.UIRPCResponse{Result: res}, nil
	}))
	must(srv.OnUIAction(func(ctx context.Context, req pluginapi.UIActionRequest, host *pluginsdk.Host) error {
		n := actionCount.Add(1)
		nextRev := lastRev.Add(1)
		return host.PublishDocument(ctx, nextRev, uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerChip,
			ID:            req.SurfaceID,
			Title:         fmt.Sprintf("已收到动作 #%d", n),
			Nodes: []uischema.Node{
				{Kind: uischema.NodeText, Text: fmt.Sprintf("action=%s rev=%d", req.ActionID, nextRev)},
				{Kind: uischema.NodeBadge, Text: "已响应", Tone: uischema.ToneSuccess},
			},
		})
	}))

	if err := srv.Run(context.Background()); err != nil {
		os.Exit(1)
	}
}

func buildFixtureDoc(slot, docID string, rev uint64) uischema.Document {
	switch slot {
	case "environment_section":
		return uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotEnvSection,
			ID:            docID,
			Title:         fmt.Sprintf("环境分区 rev %d", rev),
			Position:      uischema.EnvPositionAfterTools,
			Nodes: []uischema.Node{
				{Kind: uischema.NodeBadge, Text: "运行中", Tone: uischema.ToneInfo},
				{Kind: uischema.NodeText, Text: fmt.Sprintf("最新修订 %d", rev)},
				{Kind: uischema.NodeButton, ID: "refresh", Label: "刷新", Style: uischema.StyleSecondary},
			},
		}
	case "native_settings", "settings":
		return uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotNativeSettings,
			ID:            docID,
			Title:         fmt.Sprintf("设置 rev %d", rev),
			Nodes: []uischema.Node{
				{Kind: uischema.NodeToggle, ID: "compact", Label: "紧凑模式", Value: false},
				{Kind: uischema.NodeSelect, ID: "level", Label: "级别", Value: "low", Options: []uischema.Option{
					{ID: "low", Label: "低"},
					{ID: "high", Label: "高"},
				}},
				{Kind: uischema.NodeButton, ID: "save", Label: "保存", Style: uischema.StylePrimary},
			},
		}
	case "session_toolbar":
		return uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotSessionToolbar,
			ID:            docID,
			Title:         fmt.Sprintf("工具栏 rev %d", rev),
			Nodes: []uischema.Node{
				{Kind: uischema.NodeButton, ID: "run", Label: "执行", Style: uischema.StylePrimary},
			},
		}
	case "composer_above":
		return uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerAbove,
			ID:            docID,
			Title:         fmt.Sprintf("状态 rev %d", rev),
			Nodes: []uischema.Node{
				{Kind: uischema.NodeText, Text: fmt.Sprintf("修订 %d", rev)},
				{Kind: uischema.NodeBadge, Text: "正常", Tone: uischema.ToneSuccess},
				{Kind: uischema.NodeButton, ID: "ack", Label: "确认", Style: uischema.StylePrimary},
			},
		}
	default:
		return uischema.Document{
			SchemaVersion: uischema.SchemaVersion,
			Slot:          uischema.SlotComposerChip,
			ID:            docID,
			Title:         fmt.Sprintf("状态 rev %d", rev),
			Nodes: []uischema.Node{
				{Kind: uischema.NodeText, Text: fmt.Sprintf("修订 %d", rev)},
				{Kind: uischema.NodeBadge, Text: "正常", Tone: uischema.ToneSuccess},
				{Kind: uischema.NodeButton, ID: "ack", Label: "确认", Style: uischema.StylePrimary},
			},
		}
	}
}

func must(err error) {
	if err != nil {
		os.Exit(2)
	}
}
