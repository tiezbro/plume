// session_steward_regression_test.go 验证单会话归属来自可信调用身份且受管理授权约束。
package capext

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

type launchStewardOps struct {
	fakeSessionOps
	owner string
}

func (f *launchStewardOps) LaunchSession(ctx context.Context, _ json.RawMessage) (any, error) {
	f.owner = SessionStewardFromContext(ctx)
	return map[string]string{"sessionId": "managed"}, nil
}

func TestSessionStewardLaunchUsesTrustedCaller(t *testing.T) {
	ops := &launchStewardOps{}
	router := capimpl.New(capimpl.Config{})
	registerSessionHandlers(router, Deps{SessionOps: ops})
	caller := capgate.CallerIdentity{PluginID: "com.example.real", Manage: pluginapi.StewardManageSessions, Capabilities: []pluginapi.CapabilityGrant{{Name: pluginapi.CapSessionManage}}}
	if _, err := invokeSess(t, router, caller, pluginapi.CapSessionsSubsession, "launch", "", map[string]string{"Steward": "com.example.forged"}); err != nil {
		t.Fatal(err)
	}
	if ops.owner != caller.PluginID {
		t.Fatalf("归属采用载荷 %q", ops.owner)
	}
	caller.Capabilities = nil
	if _, err := invokeSess(t, router, caller, pluginapi.CapSessionsSubsession, "launch", "", map[string]string{"Steward": "com.example.real"}); err == nil {
		t.Fatal("未授权代管仍可创建")
	}
	caller.Manage = pluginapi.StewardManageNone
	if _, err := invokeSess(t, router, caller, pluginapi.CapSessionsSubsession, "launch", "", map[string]string{"Steward": "com.example.real"}); err == nil {
		t.Fatal("管理范围缺失仍可创建")
	}
}
