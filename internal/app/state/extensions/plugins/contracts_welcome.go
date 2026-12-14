// contracts_welcome.go 定义左侧栏导航入口槽位枚举（RailNavSlot、RailNavPlacement）及纯归一化辅助函数。
package plugins

// RailNavSlot 表示侧栏两大自定义导航入口槽位：顶部横向胶囊栏与新对话下方快捷列表。
type RailNavSlot string

const (
	// RailNavSlotTopBar 表示入口一（「新对话」上方横向胶囊图标导航栏）。
	RailNavSlotTopBar RailNavSlot = "top_bar"
	// RailNavSlotShortcutList 表示入口二（「新对话」下方纵向快捷功能列表）。
	RailNavSlotShortcutList RailNavSlot = "shortcut_list"
)

// RailNavPlacement 表示插件页面声明允许挂载的导航入口策略（空值等同 any）。
type RailNavPlacement string

const (
	// RailNavPlacementAny 允许用户自由分配到入口一或入口二（全局互斥不重复）。
	RailNavPlacementAny RailNavPlacement = "any"
	// RailNavPlacementTopBar 唯一入口位置：仅允许出现在入口一（顶部横向胶囊导航栏）。
	RailNavPlacementTopBar RailNavPlacement = "top_bar"
	// RailNavPlacementShortcutList 唯一入口位置：仅允许出现在入口二（新对话下方快捷列表）。
	RailNavPlacementShortcutList RailNavPlacement = "shortcut_list"
)

// NormalizedRailNavPlacement 将空值或未知值归一化为标准 RailNavPlacement。
func NormalizedRailNavPlacement(p RailNavPlacement) RailNavPlacement {
	switch p {
	case RailNavPlacementTopBar, RailNavPlacementShortcutList:
		return p
	default:
		return RailNavPlacementAny
	}
}

// AllowsSlot 报告该入口策略是否允许页面挂载到目标导航槽位。
func (p RailNavPlacement) AllowsSlot(slot RailNavSlot) bool {
	switch NormalizedRailNavPlacement(p) {
	case RailNavPlacementTopBar:
		return slot == RailNavSlotTopBar
	case RailNavPlacementShortcutList:
		return slot == RailNavSlotShortcutList
	default:
		return slot == RailNavSlotTopBar || slot == RailNavSlotShortcutList
	}
}

// EffectiveRailNavDefaultSlot 综合入口策略与默认槽位声明，返回该插件页面偏好的默认落点（未指定时返回空）。
func EffectiveRailNavDefaultSlot(p RailNavPlacement, def RailNavSlot) RailNavSlot {
	switch NormalizedRailNavPlacement(p) {
	case RailNavPlacementTopBar:
		return RailNavSlotTopBar
	case RailNavPlacementShortcutList:
		return RailNavSlotShortcutList
	default:
		if def == RailNavSlotTopBar || def == RailNavSlotShortcutList {
			return def
		}
		return ""
	}
}
