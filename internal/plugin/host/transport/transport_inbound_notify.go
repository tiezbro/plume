// transport_inbound_notify.go 处理插件发往宿主的全部入站通知（cancel / tool.progress / tools.sync / provider.changed / state.sync / ui.publish / engine.turn_event）。
package transport

import (
	"encoding/json"
	"strings"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/plugin/host/uibatch"
)

func (t *HostTransport) handlePluginNotify(env pluginapi.Envelope) error {
	switch env.Op {
	case pluginapi.OpCancel:
		body, err := pluginapi.DecodeCancelBody(env.Body)
		if err != nil {
			return err
		}
		prefix, _, ok := pluginapi.ParseRequestID(body.RequestID)
		if !ok || prefix != 'p' {
			return pluginapi.NewError(pluginapi.CodeProtocolError, "plugin cancel notify may only cancel p: requests")
		}
		t.mu.Lock()
		cancel := t.inboundCaps[body.RequestID]
		t.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return nil

	case pluginapi.OpToolProgress:
		t.handleToolProgress(env.Body)
		return nil

	case pluginapi.OpToolsSync:
		body, err := pluginapi.DecodeToolsSync(env.Body)
		if err == nil && t.cb.OnToolsSync != nil {
			t.cb.OnToolsSync(body.Tools)
		}
		return nil

	case pluginapi.OpProviderChanged:
		var body pluginapi.ProviderChangedBody
		if err := decodeStrictBody(env.Body, &body, pluginapi.CodeInvalidArgument); err == nil && t.cb.OnProviderChanged != nil {
			t.cb.OnProviderChanged(body)
		}
		return nil

	case pluginapi.OpStateSync:
		body, err := pluginapi.DecodeStateSyncBody(env.Body)
		if err == nil && t.cb.OnStateSync != nil {
			t.cb.OnStateSync(body)
		}
		return nil

	case pluginapi.OpUIPublish:
		t.handleUIPublish(env.Body)
		return nil

	case pluginapi.OpEngineTurnEvent:
		t.handleEngineTurnEvent(env.Body)
		return nil

	default:
		return pluginapi.NewError(pluginapi.CodeProtocolError, "unexpected notify op from plugin")
	}
}

func (t *HostTransport) handleToolProgress(raw json.RawMessage) {
	prog, err := pluginapi.DecodeToolProgress(raw)
	if err != nil {
		return
	}
	t.mu.Lock()
	entry := t.toolCalls[prog.CallID]
	var (
		onProgress func(pluginapi.ToolProgress)
		renewCh    chan struct{}
	)
	if entry != nil {
		onProgress = entry.onProgress
		renewCh = entry.renewCh
	}
	t.mu.Unlock()

	if renewCh != nil {
		select {
		case renewCh <- struct{}{}:
		default:
		}
	}
	if onProgress != nil {
		onProgress(prog)
	}
}

func (t *HostTransport) handleUIPublish(raw json.RawMessage) {
	pub, err := pluginapi.DecodeUIPublishBody(raw)
	if err != nil {
		t.notifyUIDrop()
		return
	}
	pub.SurfaceID = strings.TrimSpace(pub.SurfaceID)
	pub.SlotID = strings.TrimSpace(pub.SlotID)
	handled := false
	if len(pub.Document) > 0 {
		handled = true
		if !t.cb.AllowUIPublish || t.cb.UIBatch == nil {
			t.notifyUIDrop()
		} else {
			doc, derr := uischema.DecodeDocument(pub.Document)
			sid, scopeOK := uibatch.ParseSessionScopeFromSurfaceID(pub.SurfaceID)
			if derr != nil || !scopeOK || !t.cb.UIBatch.PublishForSession(
				t.cb.PluginID, t.cb.DisplayName, t.cb.Generation,
				pub.SurfaceID, sid, pub.SlotID,
				pub.Revision, doc, len(pub.Document),
			) {
				t.notifyUIDrop()
			}
		}
	}
	if pub.Event != "" {
		handled = true
		if t.cb.OnUIHTMLPublish != nil {
			t.cb.OnUIHTMLPublish(pub)
		} else {
			t.notifyUIDrop()
		}
	}
	if !handled {
		t.notifyUIDrop()
	}
}

func (t *HostTransport) notifyUIDrop() {
	if t.cb.OnUIDrop != nil {
		t.cb.OnUIDrop()
	}
}
