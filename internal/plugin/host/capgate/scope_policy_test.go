package capgate

import (
	"encoding/json"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
)

func TestSessionOwnedScopeAccessControl(t *testing.T) {
	caller := CallerIdentity{
		PluginID: "dev.example.bots",
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapSessionsRead, Scope: "owned"},
			{Name: pluginapi.CapSessionsWrite, Scope: "owned-lifecycle"},
			{Name: pluginapi.CapSessionsSubsession, Scope: "owned-readonly"},
		},
	}
	allowed := [][2]string{
		{string(pluginapi.CapSessionsRead), "models"},
		{string(pluginapi.CapSessionsRead), "projects"},
		{string(pluginapi.CapSessionsRead), "get"},
		{string(pluginapi.CapSessionsRead), "messages"},
		{string(pluginapi.CapSessionsRead), "approval"},
		{string(pluginapi.CapSessionsWrite), "stop"},
		{string(pluginapi.CapSessionsWrite), "archive"},
		{string(pluginapi.CapSessionsSubsession), "launch"},
		{string(pluginapi.CapSessionsSubsession), "start"},
		{string(pluginapi.CapSessionsSubsession), "wait"},
		{string(pluginapi.CapSessionsSubsession), "report"},
		{string(pluginapi.CapSessionsSubsession), "list_tools"},
	}
	for _, tc := range allowed {
		if err := CheckAccess(caller, pluginapi.Capability(tc[0]), tc[1], json.RawMessage(`{}`)); err != nil {
			t.Fatalf("expected %s/%s allowed, got %v", tc[0], tc[1], err)
		}
	}
	denied := [][2]string{
		{string(pluginapi.CapSessionsRead), "list"},
		{string(pluginapi.CapSessionsRead), "jobs"},
		{string(pluginapi.CapSessionsWrite), "delete"},
		{string(pluginapi.CapSessionsWrite), "send"},
		{string(pluginapi.CapSessionsWrite), "create"},
		{string(pluginapi.CapSessionsSubsession), "spawn"},
		{string(pluginapi.CapSessionsSubsession), "register_task"},
		{string(pluginapi.CapSessionsSubsession), "report_back"},
	}
	for _, tc := range denied {
		if err := CheckAccess(caller, pluginapi.Capability(tc[0]), tc[1], json.RawMessage(`{}`)); err == nil {
			t.Fatalf("expected %s/%s denied under owned scope", tc[0], tc[1])
		}
	}
	badScope := CallerIdentity{
		PluginID:     "dev.example.bots",
		Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapSessionsRead, Scope: "wild"}},
	}
	if err := CheckAccess(badScope, pluginapi.CapSessionsRead, "get", nil); err == nil {
		t.Fatal("expected unknown scope denied fail-closed")
	}
}
