// Package memory 实现「设置 › 个性化 › 记忆」管理页。
//
// 职责边界与不变量：
//   - 本包位于 internal/app/settings/dialog/memory，严格遵守 ADR-0005，零横向依赖 panel/desktop/sidebar/chat；
//   - 界面文案统一来自 internal/infra/locales，支持运行期零重建双语热切换。
package memory
