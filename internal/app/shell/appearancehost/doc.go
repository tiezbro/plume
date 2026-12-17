// Package appearancehost 提供主线程零锁的宿主外观协调器：封装 appearance.Service 主线程同步、
// 全通道 theme.SkinOverride 映射、主题解析器、统一外观操作（撤皮肤/切系统主题/重置全部外观）
// 以及跨主副窗共享的离屏壁纸烘焙缓存与绘制入口。
package appearancehost
