// Package hooks 实现「设置 › 钩子」管理页：支持全局/项目作用域切换、
// 项目待审核内容指纹计数提示、按生命周期事件分组展示已配置钩子与信任审核，以及新建/编辑钩子模态弹窗。
//
// 职责边界与不变量：
//   - 本包位于 internal/app/settings/dialog/hooks，严格遵守 ADR-0005，零横向依赖 panel/desktop/sidebar/chat；
//   - 界面文案统一来自 internal/infra/locales，支持运行期零重建双语热切换。
package hooks
