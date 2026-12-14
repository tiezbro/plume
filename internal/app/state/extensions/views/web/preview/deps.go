// deps.go 定义 V21（BuildCard）与 V22（BuildPanel）所需的受控宿主桌面回调契约 Deps。
package preview

import "github.com/egoist/mygo/ui"

// Deps 为交互网页预览原生视图注入受控宿主能力回调。
// 前端严禁持有任意页面工厂或可执行脚本的底层句柄，仅允许按受权 resourceID 绘制受控视口、
// 探测跨窗应用焦点态、获取缓存静帧海报位图以及向宿主上报原生真实用户手势。
type Deps struct {
	BuildViewport    func(resourceID string)
	WebViewAvailable func() bool
	HasLiveHandle    func(snapshotID string) bool
	Focused          func() bool
	Poster           func(snapshotID string) *ui.Bitmap
	MarkGesture      func(snapshotID string)
}
