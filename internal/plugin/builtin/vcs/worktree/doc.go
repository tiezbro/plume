// Package worktree 提供 plume.worktree 受管 Git 工作树纯契约插件实现：
// 仅依赖 Go 标准库与 pkg/{pluginapi,pluginsdk,uischema}，零内部包导入；
// 经 CapWorktree 驱动工作树配置、托管列表分页视图、输入框工作树芯片、脏树删除提示及合并/同步/清理动作闭环。
package worktree
