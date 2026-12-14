package transport

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"github.com/wJiaaa/plume/pkg/uischema"
	"plume/internal/plugin/host/uibatch"
)

func TestHandleUIPublishExtractsSessionScopeFromSurfaceID(t *testing.T) {
	batch := uibatch.NewUIBatch(uibatch.UIBatchConfig{
		Deliver:     func(fn func()) { fn() },
		MinInterval: time.Nanosecond,
	})
	defer batch.Close()

	tr := &HostTransport{
		cb: Callbacks{
			PluginID:       "com.plumeai.pi",
			DisplayName:    "Pi Coding Agent",
			Generation:     "gen-1",
			AllowUIPublish: true,
			UIBatch:        batch,
		},
	}

	docRaw, err := json.Marshal(uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotComposerAbove,
		ID:            "pi-ext-widget",
		Title:         "Pi",
		Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "Step 1/3"}},
	})
	if err != nil {
		t.Fatalf("marshal doc: %v", err)
	}
	pubRaw, err := json.Marshal(pluginapi.UIPublishBody{
		SurfaceID: "session:sess-42:pi-ext-widget",
		SlotID:    "custom-composer-slot",
		Revision:  1,
		Document:  docRaw,
	})
	if err != nil {
		t.Fatalf("marshal publish: %v", err)
	}
	tr.handleUIPublish(pubRaw)

	snap := batch.Snapshot()
	if len(snap) != 1 {
		t.Fatalf("snapshot len = %d, want 1", len(snap))
	}
	if snap[0].SessionID != "sess-42" {
		t.Fatalf("SessionID = %q, want sess-42", snap[0].SessionID)
	}
	if snap[0].SurfaceID != "session:sess-42:pi-ext-widget" {
		t.Fatalf("SurfaceID = %q, want session:sess-42:pi-ext-widget", snap[0].SurfaceID)
	}
	if snap[0].SlotID != "custom-composer-slot" {
		t.Fatalf("SlotID = %q, want custom-composer-slot", snap[0].SlotID)
	}
	if snap[0].Document.ID != "pi-ext-widget" {
		t.Fatalf("Document.ID = %q, want pi-ext-widget", snap[0].Document.ID)
	}
}

func TestHandleUIPublishRejectsMalformedSessionScopeAndPreservesMountSeq(t *testing.T) {
	batch := uibatch.NewUIBatch(uibatch.UIBatchConfig{
		Deliver:     func(fn func()) { fn() },
		MinInterval: time.Nanosecond,
	})
	defer batch.Close()

	drops := 0
	var gotEvents []pluginapi.UIPublishBody
	tr := &HostTransport{
		cb: Callbacks{
			PluginID:        "com.plumeai.pi",
			DisplayName:     "Pi Coding Agent",
			Generation:      "gen-1",
			AllowUIPublish:  true,
			UIBatch:         batch,
			OnUIDrop:        func() { drops++ },
			OnUIHTMLPublish: func(body pluginapi.UIPublishBody) { gotEvents = append(gotEvents, body) },
		},
	}

	docRaw, err := json.Marshal(uischema.Document{
		SchemaVersion: uischema.SchemaVersion,
		Slot:          uischema.SlotComposerAbove,
		ID:            "pi-ext-widget",
		Title:         "Pi",
		Nodes:         []uischema.Node{{Kind: uischema.NodeText, Text: "Step 1/3"}},
	})
	if err != nil {
		t.Fatalf("marshal doc: %v", err)
	}

	for _, badSurface := range []string{"session:", "session:abc", "session::widget", "session:abc:"} {
		pubRaw, merr := json.Marshal(pluginapi.UIPublishBody{
			SurfaceID: badSurface,
			SlotID:    "slot-1",
			Revision:  1,
			Document:  docRaw,
		})
		if merr != nil {
			t.Fatalf("marshal bad publish %q: %v", badSurface, merr)
		}
		tr.handleUIPublish(pubRaw)
	}
	if snap := batch.Snapshot(); len(snap) != 0 {
		t.Fatalf("malformed session: scopes must be rejected without downgrading to global, got %+v", snap)
	}
	if drops != 4 {
		t.Fatalf("expected 4 drops for malformed session: scopes, got %d", drops)
	}

	evRaw, err := json.Marshal(pluginapi.UIPublishBody{
		SurfaceID: "panel-1",
		SlotID:    "panel-slot",
		MountSeq:  7,
		Revision:  3,
		Event:     "state.updated",
		Payload:   json.RawMessage(`{"ok":true}`),
	})
	if err != nil {
		t.Fatalf("marshal event publish: %v", err)
	}
	tr.handleUIPublish(evRaw)
	if len(gotEvents) != 1 || gotEvents[0].MountSeq != 7 || gotEvents[0].SurfaceID != "panel-1" || gotEvents[0].SlotID != "panel-slot" {
		t.Fatalf("expected MountSeq=7 and real SurfaceID/SlotID preserved, got %+v", gotEvents)
	}
}
