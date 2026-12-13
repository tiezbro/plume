// builtin_contract.go 向应用壳层暴露内置契约插件注册入口，屏蔽内部 plugin/host 与 pluginsdk 依赖。
package pluginruntime

import (
	"context"
	"io"
	"io/fs"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	pluginhost "plume/internal/plugin/host"
)

// BuiltinContractSpec 描述由 shell 注册进插件微内核的内置契约插件规格，不暴露 plugin/host 或 pluginsdk 类型。
type BuiltinContractSpec struct {
	Manifest  pluginapi.Manifest
	RunStream func(ctx context.Context, in io.Reader, out io.Writer) error
	UIFiles   fs.FS
}

// RegisterBuiltinContractPlugin 将编译期内置契约插件注册进插件微内核，并立即同步目录与全部运行子系统。
func (rt *Runtime) RegisterBuiltinContractPlugin(spec BuiltinContractSpec) error {
	if rt == nil || rt.host == nil {
		return pluginapi.NewError(pluginapi.CodeNotFound, "plugin runtime unavailable")
	}
	if err := rt.host.RegisterInProcessPlugin(pluginhost.InProcessPluginSpec{
		Manifest:  spec.Manifest,
		RunStream: spec.RunStream,
		UIFiles:   spec.UIFiles,
	}); err != nil {
		return err
	}
	rt.syncSubsystems()
	return nil
}
