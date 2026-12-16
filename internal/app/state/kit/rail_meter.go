// rail_meter.go 定义侧栏/顶栏插件环形配额指示器的悬停详情卡状态（主线程独占，零互斥锁）。
package kit

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// RailMeterPopoverState 记录侧栏/顶栏环形配额指示器的悬停与弹出详情卡状态（主线程独占，零锁）。
type RailMeterPopoverState struct {
	HoveredID, ShownID, Suppressed string
	HoverSince, LeaveSince         time.Time
	Handles                        map[string]ui.Element
	TopRight                       bool
	VisibleCount                   int
}
