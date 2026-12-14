// view.go 定义内置原生插件视图的最终态 L2 统一视图输入契约 View（零 pluginapi 依赖）。
package pluginsurface

import (
	"encoding/json"
	"time"

	"github.com/egoist/mygo/ui"
)

// View 是宿主向内置原生插件视图传入的唯一只读展示与受控交互契约。
// 身份字段由宿主按已提交挂载填入，展示输入通过响应式 Reader 驱动且不触发重挂，
// 交互回调绑定当前挂载生命周期并在对应 UI 线程执行。
type View struct {
	// 身份
	PluginID           string
	SlotID             string
	SurfaceID          string
	InstanceGeneration string
	SessionID          string
	OwnerSessionID     string
	PaneID             string
	WindowID           string
	MountSeq           uint64
	TabID              int

	// 展示
	Width          ui.Reader[float32]
	Height         ui.Reader[float32]
	Shown          ui.Reader[bool]
	Popout         bool
	InitialContext json.RawMessage

	// 仅请求卡使用（非空时消费，严禁序列化跨进程）
	ExtraCount        func() int
	ExpiresAt         time.Time
	HostManagedMotion bool

	// 交互
	Call      func(method string, args json.RawMessage, done func(json.RawMessage, error))
	Subscribe func(receive func(topic string, payload json.RawMessage)) func()
	Gesture   func(actionID, targetID string) (string, error)
}
