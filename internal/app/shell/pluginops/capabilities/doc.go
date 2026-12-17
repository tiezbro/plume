// Package capabilities 承接 Plume 插件高阶能力宿主（纯后端能力集合、桌面 UI 能力叠加、
// Steward 代管与人工请求决议、文件预览路径安全解析、只读 Git 代理、会话状态观察、
// 外部智能体引擎模型投影以及启动期历史插件偏好与种子数据读取），统一对接 capext.Deps 与 pluginruntime.HostServices。
//
// 依赖边界：
//   - 纯后端构造入口 NewBackend 严禁依赖 *state.App 或任何原生窗口，仅消费 *state.Runtime、*pluginruntime.Runtime、*session.Store、数据目录与 *providers.Registry；
//   - 同域仅单向导入 internal/app/shell/turnhost 与 internal/app/shell/turnhost/sessionops；
//   - 严禁导入五大垂直业务域（chat/desktop/panel/settings/sidebar）、internal/ui/**、internal/plugin/builtin/** 与 shell 根包，跨模块协作一律经显式窄回调注入；
//   - 全包严禁新增 sync.Mutex / sync.RWMutex / sync.Cond，并发态仅使用主线程独占、atomic 或线程安全下层服务。
package capabilities
