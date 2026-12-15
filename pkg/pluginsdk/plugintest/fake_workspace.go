// fake_workspace.go 实现虚拟工作区 CAS 文件系统、临时区、产物溢流及执行/审批/网络/会话/模型/媒体假后端。
package plugintest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/pluginsdk"
)

func (b *fakeBackend) makeStampLocked(content string) pluginsdk.FileStamp {
	b.clockNano++
	sum := sha256.Sum256([]byte(content))
	return pluginsdk.FileStamp{
		MtimeUnixNano: b.clockNano,
		Size:          int64(len(content)),
		SHA256:        hex.EncodeToString(sum[:]),
	}
}

func (b *fakeBackend) setWorkspaceFile(path, content string) pluginsdk.FileStamp {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.makeStampLocked(content)
	b.workspace[path] = virtualFile{content: content, stamp: st}
	return st
}

func (b *fakeBackend) handleWorkspace(ctx context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	switch req.Capability {
	case pluginapi.CapWorkspaceRead, pluginapi.CapWorkspaceFileLock:
		var in struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil || in.Path == "" {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace read requires path")
		}
		b.mu.Lock()
		vf, ok := b.workspace[in.Path]
		b.mu.Unlock()
		if !ok {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "workspace file not found")
		}
		return marshalCapData(pluginsdk.FileReadResult{Path: in.Path, Content: vf.content, Stamp: vf.stamp})

	case pluginapi.CapWorkspaceFileWrite:
		var in pluginsdk.FileCommitRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil || in.Path == "" {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace commit requires path")
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		cur, exists := b.workspace[in.Path]
		if !exists && !in.Create {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "workspace file not found")
		}
		if in.ExpectedStamp != nil && (!exists || cur.stamp != *in.ExpectedStamp) {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeBusy, "workspace file stamp conflict")
		}
		nextStamp := b.makeStampLocked(in.Content)
		b.workspace[in.Path] = virtualFile{content: in.Content, stamp: nextStamp}
		return marshalCapData(pluginsdk.FileCommitResult{Path: in.Path, Stamp: nextStamp})

	case pluginapi.CapScratchWrite:
		var in struct {
			Name    string `json:"name"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil || in.Name == "" {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "scratch.write requires name")
		}
		b.mu.Lock()
		b.scratch[in.Name] = in.Content
		b.mu.Unlock()
		return marshalCapData(map[string]string{"uri": "scratch://" + in.Name})

	case pluginapi.CapArtifactSpill:
		var in struct {
			Name     string `json:"name"`
			Content  string `json:"content"`
			MimeType string `json:"mimeType"`
		}
		if err := json.Unmarshal(req.Payload, &in); err != nil || in.Name == "" {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "artifact.spill requires name")
		}
		b.mu.Lock()
		sid := req.SessionID
		if _, exists := b.artifacts[in.Name]; !exists {
			if b.artifactCount[sid] >= maxArtifactsPerSess {
				b.mu.Unlock()
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeQuotaExceeded, "session artifact spill limit reached")
			}
			b.artifactCount[sid]++
		}
		b.artifacts[in.Name] = in.Content
		b.mu.Unlock()
		return marshalCapData(map[string]string{"uri": "artifact://" + in.Name})

	case pluginapi.CapWorkspaceGit:
		var in pluginsdk.GitRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil || in.Op == "" {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "workspace.git requires op")
		}
		b.mu.Lock()
		fn := b.gitFn
		b.mu.Unlock()
		if fn != nil {
			res, err := fn(ctx, in)
			if err != nil {
				return pluginapi.CapabilityResult{}, err
			}
			return marshalCapData(res)
		}
		if in.Op == "log" {
			return marshalCapData(pluginsdk.GitResult{
				Output:  "abc1234 initial commit\n",
				Branch:  "main",
				Entries: []json.RawMessage{json.RawMessage(`{"hash":"abc1234","subject":"initial commit"}`)},
			})
		}
		return marshalCapData(pluginsdk.GitResult{Branch: "main", Output: ""})
	default:
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported workspace capability")
	}
}

func (b *fakeBackend) handleExec(ctx context.Context, payload json.RawMessage) (pluginapi.CapabilityResult, error) {
	var in pluginsdk.ExecRequest
	if err := json.Unmarshal(payload, &in); err != nil || in.Command == "" {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "process.exec requires command")
	}
	b.mu.Lock()
	fn := b.execFn
	b.mu.Unlock()
	if fn == nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "no process.exec stub configured")
	}
	res, err := fn(ctx, in)
	if err != nil {
		return pluginapi.CapabilityResult{}, err
	}
	return marshalCapData(res)
}

func (b *fakeBackend) handleApprove(ctx context.Context, payload json.RawMessage) (pluginapi.CapabilityResult, error) {
	var in pluginsdk.ApproveRequest
	if err := json.Unmarshal(payload, &in); err != nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid approval.request payload")
	}
	if err := pluginapi.ValidateApproveRequest(in); err != nil {
		return pluginapi.CapabilityResult{}, err
	}
	b.mu.Lock()
	fn := b.approveFn
	b.mu.Unlock()
	if fn != nil {
		res, err := fn(ctx, in)
		if err != nil {
			return pluginapi.CapabilityResult{}, err
		}
		return marshalCapData(res)
	}
	return marshalCapData(pluginsdk.ApproveResult{Decision: pluginsdk.ApproveDecisionAllowOnce})
}

func (b *fakeBackend) handleAskHuman(ctx context.Context, payload json.RawMessage) (pluginapi.CapabilityResult, error) {
	var in pluginsdk.AskHumanRequest
	if err := json.Unmarshal(payload, &in); err != nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid human.request payload")
	}
	b.mu.Lock()
	fn := b.askHumanFn
	b.mu.Unlock()
	if fn != nil {
		res, err := fn(ctx, in)
		if err != nil {
			return pluginapi.CapabilityResult{}, err
		}
		return marshalCapData(res)
	}
	return marshalCapData(pluginsdk.AskHumanResult{Declined: true})
}

func (b *fakeBackend) handleFetch(ctx context.Context, payload json.RawMessage) (pluginapi.CapabilityResult, error) {
	var in pluginsdk.FetchRequest
	if err := json.Unmarshal(payload, &in); err != nil || in.URL == "" {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "net.fetch requires url")
	}
	b.mu.Lock()
	fn := b.fetchFn
	b.mu.Unlock()
	if fn == nil {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "no net.fetch stub configured")
	}
	res, err := fn(ctx, in)
	if err != nil {
		return pluginapi.CapabilityResult{}, err
	}
	return marshalCapData(res)
}

func (b *fakeBackend) handleSessions(req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch req.Capability {
	case pluginapi.CapSessionsRead:
		if req.Action == "get" {
			var in struct {
				SessionID string `json:"sessionId"`
			}
			if err := json.Unmarshal(req.Payload, &in); err != nil || in.SessionID == "" {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessions.get requires sessionId")
			}
			s, ok := b.sessions[in.SessionID]
			if !ok {
				return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "session not found")
			}
			return marshalCapData(map[string]any{"session": s})
		}
		list := make([]pluginsdk.SessionSummary, 0, len(b.sessions))
		for _, s := range b.sessions {
			list = append(list, s)
		}
		return marshalCapData(map[string]any{"sessions": list})
	case pluginapi.CapSessionsWrite:
		var in pluginsdk.SessionSendRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil || in.SessionID == "" || in.Text == "" {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "sessions.write requires sessionId and text")
		}
		if in.Draft {
			return marshalCapData(pluginsdk.SessionSendResult{OK: true, Drafted: true})
		}
		return marshalCapData(pluginsdk.SessionSendResult{OK: true, TurnID: "turn:1"})
	case pluginapi.CapSessionsSubsession:
		b.subsessionSeq++
		id := fmt.Sprintf("sub:%d", b.subsessionSeq)
		b.sessions[id] = pluginsdk.SessionSummary{ID: id, Status: "active"}
		return marshalCapData(map[string]string{"sessionId": id})
	default:
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported sessions capability")
	}
}

func (b *fakeBackend) handleModel(ctx context.Context, req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	switch req.Capability {
	case pluginapi.CapModelComplete:
		var in pluginsdk.ModelCompleteRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid model.complete payload")
		}
		b.mu.Lock()
		fn := b.modelCompleteFn
		b.mu.Unlock()
		if fn != nil {
			res, err := fn(ctx, in)
			if err != nil {
				return pluginapi.CapabilityResult{}, err
			}
			return marshalCapData(res)
		}
		return marshalCapData(pluginsdk.ModelCompleteResult{Text: "ok", Model: in.Model})
	case pluginapi.CapModelImage:
		var in pluginsdk.ImageGenRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil || in.Prompt == "" {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "model.image requires prompt")
		}
		sid := in.SessionID
		if sid == "" {
			sid = req.SessionID
		}
		if sid == "" {
			sid = "test-session"
		}
		return marshalCapData(pluginsdk.ImageGenResult{
			Images: []pluginsdk.GeneratedImage{{
				Ref:     "media://" + sid + "/img-1.png",
				Mime:    "image/png",
				Width:   1024,
				Height:  1024,
				Caption: in.Prompt,
			}},
		})
	case pluginapi.CapUsageScan:
		var in pluginsdk.UsageScanRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid usage.scan payload")
		}
		if in.Limit < 0 {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "usage.scan limit must be non-negative")
		}
		b.mu.Lock()
		fn := b.usageScanFn
		b.mu.Unlock()
		if fn != nil {
			res, err := fn(ctx, in)
			if err != nil {
				return pluginapi.CapabilityResult{}, err
			}
			return marshalCapData(res)
		}
		sid := in.SessionID
		if sid == "" {
			sid = req.SessionID
		}
		var records []pluginsdk.UsageSpendRecord
		if in.Cursor == "" {
			records = []pluginsdk.UsageSpendRecord{{
				ID:               1,
				SessionID:        sid,
				CreatedAtMS:      1767225600000,
				Provider:         "test-provider",
				Model:            "test-model",
				InputTokens:      100,
				OutputTokens:     50,
				CacheReadTokens:  20,
				CacheWriteTokens: 10,
				CostUSD:          0.0025,
				Priced:           true,
			}}
		}
		return marshalCapData(pluginsdk.UsageScanResult{
			InputTokens:      100,
			OutputTokens:     50,
			CacheReadTokens:  20,
			CacheWriteTokens: 10,
			Requests:         1,
			Entries:          1,
			TotalCost:        0.0025,
			Records:          records,
		})
	default:
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeUnsupported, "unsupported model capability")
	}
}

func (b *fakeBackend) handleMedia(req pluginapi.CapabilityRequest) (pluginapi.CapabilityResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if req.Action == "save" {
		var in pluginsdk.MediaSaveRequest
		if err := json.Unmarshal(req.Payload, &in); err != nil {
			return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "invalid media.save payload")
		}
		b.mediaSeq++
		uri := fmt.Sprintf("media://m%d", b.mediaSeq)
		obj := pluginsdk.MediaObject{URI: uri, MimeType: in.MimeType, DataBase64: in.DataBase64, Size: int64(len(in.DataBase64))}
		b.media[uri] = obj
		return marshalCapData(obj)
	}
	var in struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(req.Payload, &in); err != nil || in.URI == "" {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeInvalidArgument, "media.read requires uri")
	}
	obj, ok := b.media[in.URI]
	if !ok {
		return pluginapi.CapabilityResult{}, pluginapi.NewError(pluginapi.CodeNotFound, "media object not found")
	}
	return marshalCapData(obj)
}
