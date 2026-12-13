// plugin_mcp_regression_test.go 验证启用插件连接器加载、变量、冲突及停用回收的生产入口。
package turnhost

import (
	"path/filepath"
	"testing"
	"time"

	"plume/internal/app/state"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/mcp/store"
	"plume/internal/infra/storage/atomicfile"
)

func TestPluginMCPDiscoveryAndIndependentState(t *testing.T) {
	dataDir, pluginDir := t.TempDir(), t.TempDir()
	rt := state.NewRuntime(state.RuntimeOptions{DataDir: dataDir})
	t.Cleanup(func() { rt.Close(time.Second, nil, nil) })
	s := &state.App{RT: rt, DataDir: dataDir}
	InitExtensionsRuntime(s, nil, nil)
	t.Cleanup(func() { CloseExtensionsRuntime(s) })
	raw := []byte(`{"mcpServers":{"fixture":{"command":"/usr/bin/false","env":{"ACCESS":"${ACCESS}"}},"Manual":{"command":"/usr/bin/false"}}}`)
	if err := atomicfile.WritePrivate(filepath.Join(pluginDir, ".mcp.json"), raw); err != nil {
		t.Fatal(err)
	}
	enabled := true
	rt.Ext.PluginMCPDirs = func() []store.PluginDir {
		if !enabled {
			return nil
		}
		return []store.PluginDir{{Name: "com.example.fixture", Dir: pluginDir}}
	}
	cfg := store.ConfigFile{Servers: []store.ServerConfig{{ID: "manual", Name: "manual", Transport: store.TransportStdio, Command: "/usr/bin/false"}}}
	if err := writeUserMCPConfig(s, userMCPConfigPath(s), cfg); err != nil {
		t.Fatal(err)
	}
	_, _, servers := loadMCPConfigs(s)
	if len(servers) != 1 || servers[0].Name != "fixture" || servers[0].ManagedBy != mcp.ManagedByPlugin {
		t.Fatalf("自动加载及冲突规则错误 %+v", servers)
	}
	id := servers[0].ID
	if vars := buildServerVarViews(servers[0]); len(vars) != 1 || vars[0].Name != "ACCESS" {
		t.Fatalf("未暴露占位变量 %+v", vars)
	}
	if err := mutateMCPServerConfig(s, id, func(srv *mcp.ServerConfig) { srv.Enabled = false }); err != nil {
		t.Fatal(err)
	}
	val := "synthetic-value"
	if err := savePluginMCPVars(s, id, []mcp.VarDraft{{Name: "ACCESS", Value: &val}}); err != nil {
		t.Fatal(err)
	}
	_, _, servers = loadMCPConfigs(s)
	if len(servers) != 1 || servers[0].Enabled || servers[0].Env["ACCESS"] != val {
		t.Fatalf("独立状态未叠加 %+v", servers)
	}
	if got := store.ResolveServer(servers[0], nil).Env["ACCESS"]; got != val {
		t.Fatalf("变量未应用 %q", got)
	}
	if vars := buildServerVarViews(servers[0]); len(vars) != 1 || vars[0].Name != "ACCESS" {
		t.Fatalf("填参后变量入口消失 %+v", vars)
	}
	enabled = false
	SyncMCPServersForApp(s, false)
	user, _, servers := loadMCPConfigs(s)
	if len(servers) != 0 || len(user.Servers) != 1 || user.Servers[0].ID != "manual" {
		t.Fatalf("停用回收影响手动配置 %+v %+v", user.Servers, servers)
	}
	enabled = true
	_, _, servers = loadMCPConfigs(s)
	if len(servers) != 1 || servers[0].Enabled {
		t.Fatalf("重新启用丢失独立开关 %+v", servers)
	}
}
