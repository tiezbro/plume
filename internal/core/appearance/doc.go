// Package appearance 提供 Plume 宿主本体的薄外观底座：第三方静态皮肤清单注册表、
// 单槽运行时外观覆写状态机、全通道色板 WCAG 对比度安全校验、冷启动快照原子持久化以及统一壁纸引用协调。
// 本包位于 L1 核心领域层，零 GUI 依赖，除 infra 存储原语与 pkg/uischema 皮肤清单解析外不依赖其他业务域。
package appearance
