// export_test.go 仅在测试编译期暴露 Host 持有的非导出子页强类型状态，供 dialog_test 黑盒测试读取与断言。
package dialog

import (
	"plume/internal/app/settings/dialog/defaultmodels"
	memset "plume/internal/app/settings/dialog/memory"
	persview "plume/internal/app/settings/dialog/personalization"
)

// DefaultModelsStateForTest 返回绑定在 h 上的默认模型页强类型状态，仅供同域测试使用。
func DefaultModelsStateForTest(h *Host) *defaultmodels.State {
	return h.defaultModelsState()
}

// PersonalizationStateForTest 返回绑定在 h 上的个性化页强类型状态，仅供同域测试使用。
func PersonalizationStateForTest(h *Host) *persview.State {
	return h.personalizationState()
}

// MemoryStateForTest 返回绑定在 h 上的记忆页强类型状态，仅供同域测试使用。
func MemoryStateForTest(h *Host) *memset.State {
	return h.memoryState()
}
