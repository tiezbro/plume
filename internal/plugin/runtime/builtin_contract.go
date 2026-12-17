// builtin_contract.go 向应用壳层暴露内置契约插件注册入口，屏蔽内部 plugin/host 与 pluginsdk 依赖。
package pluginruntime

import (
	"context"
	"io"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	pluginhost "plume/internal/plugin/host"
)

// BuiltinContractSpec 描述由 shell 注册进插件微内核的内置契约插件规格，不暴露 plugin/host 或 pluginsdk 类型。
type BuiltinContractSpec struct {
	Manifest  pluginapi.Manifest
	RunStream func(ctx context.Context, in io.Reader, out io.Writer) error
}

// RegisterBuiltinContractPlugin 将编译期内置契约插件一次登记进插件微内核，整批成功后只同步一次目录及运行子系统。
func (rt *Runtime) RegisterBuiltinContractPlugin(specs ...BuiltinContractSpec) error {
	if rt == nil || rt.host == nil {
		return pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	plugins := make([]pluginhost.InProcessPluginSpec, len(specs))
	for i, spec := range specs {
		plugins[i] = pluginhost.InProcessPluginSpec(spec)
	}
	if err := rt.withHostCatalogSuppressed(true, func() error {
		return rt.host.RegisterInProcessPlugin(plugins...)
	}); err != nil {
		return err
	}
	rt.syncSubsystems()
	return nil
}
