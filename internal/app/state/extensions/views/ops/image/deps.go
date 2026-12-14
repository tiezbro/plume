// deps.go 定义 ops/image 原生视图包与宿主装配层之间的受控回调契约 Deps。
package image

import (
	"github.com/egoist/mygo/ui"
	"github.com/wJiaaa/plume/pkg/pluginapi"
)

// Deps 封装宿主在装配期向 ops/image 原生视图（V17 画廊页与 V18 生图工具卡）注入的受控能力回调。
// 视图包通过这些窄回调复用宿主位图加载、批注编辑器、动作结果回写与共享元素飞入动效，不持有宿主状态或全局服务。
type Deps struct {
	// Bitmap 按 media:// 引用与目标最大边长同步读取已缓存位图；未命中时返回 nil 并由宿主异步加载后驱动重绘。
	Bitmap func(mediaRef string, maxSide int) *ui.Bitmap
	// Annotate 为指定 media:// 引用打开宿主批注编辑器；用户保存后以受授权的新派生 mediaRef 回调 saved。
	Annotate func(mediaRef string, saved func(string))
	// ApplyResult 将 media_gallery.action 返回的宿主副作用（草稿附加、剪贴板复制、会话跳转、错误/提示反馈等）交由宿主执行。
	ApplyResult func(pluginapi.MediaGalleryActionResponse) error
	// Flight 播放画廊缩略图与详情/灯箱之间的共享元素飞入（opening=true）或回飞（opening=false）动效。
	Flight func(key, mediaRef string, from, to ui.Rect, opening bool)
	// SaveMedia 为指定 media:// 引用唤起宿主受控另存为（原子写盘），供后端 download 校验通过后落地。
	SaveMedia func(mediaRef string) error
	// RevealMedia 在系统文件管理器中定位并显示指定 media:// 对应的媒体文件。
	RevealMedia func(mediaRef string) error
}
