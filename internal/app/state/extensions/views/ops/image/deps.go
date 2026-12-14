// deps.go 定义 ops/image 原生视图包与宿主装配层之间的受控回调契约 Deps。
package image

import (
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// ActionOutcome 表示宿主执行 media_gallery.action 副作用后的投递结果类别。
type ActionOutcome uint8

const (
	// ActionOutcomeApplied 表示常规动作已应用（复制、保存、跳转会话等）。
	ActionOutcomeApplied ActionOutcome = iota
	// ActionOutcomeDirectSent 表示画廊改图已在空闲且无草稿的来源会话直接发送给模型。
	ActionOutcomeDirectSent
	// ActionOutcomeDrafted 表示内容仅以追加模式写回输入框草稿，未触发模型发送。
	ActionOutcomeDrafted
)

// Deps 封装宿主在装配期向 ops/image 原生视图（V17 画廊页与 V18 生图工具卡）注入的受控能力回调。
// 视图包通过这些窄回调复用宿主位图加载、批注编辑器、动作结果回写、灯箱归属同步与会话定位，不持有宿主状态或全局服务。
type Deps struct {
	// Bitmap 按 media:// 引用与目标最大边长同步读取已缓存位图及加载中状态（bmp==nil && !loading 表示加载失败或文件缺失）。
	Bitmap func(mediaRef string, maxSide int) (*ui.Bitmap, bool)
	// Annotate 为指定 media:// 引用打开宿主批注编辑器；用户保存后以受授权的新派生 mediaRef 回调 saved。
	Annotate func(mediaRef string, saved func(string))
	// ApplyResult 将 media_gallery.action 返回的宿主副作用交由宿主执行，并回报直发或仅写草稿等投递结果。
	ApplyResult func(pluginapi.MediaGalleryActionResponse) (ActionOutcome, error)
	// SetLightboxOwned 由 L2 lightbox.View 真实生命周期直接同步全局灯箱源图归属（传空串立即释放）。
	SetLightboxOwned func(mediaRef string)
	// LocateInSession 在「在对话中查看」打开目标会话后，向该会话对应生图工具卡定向投递 image.locate 滚动与闪烁定位。
	LocateInSession func(sessionID, callID, mediaRef string)
	// Flight 播放画廊缩略图与详情/灯箱之间的共享元素飞入（opening=true）或回飞（opening=false）动效（可选观测/测试钩子）。
	Flight func(key, mediaRef string, from, to ui.Rect, opening bool)
	// SaveMedia 为指定 media:// 引用唤起宿主受控另存为（原子写盘），供后端 download 校验通过后落地。
	SaveMedia func(mediaRef string) error
	// RevealMedia 在系统文件管理器中定位并显示指定 media:// 对应的媒体文件。
	RevealMedia func(mediaRef string) error
}
