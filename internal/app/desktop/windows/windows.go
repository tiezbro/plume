// windows.go 提供独立弹出窗口默认工厂、跨线程安全聚焦查询与应用退出时的全局窗口收口。
package windows

import (
	"os"

	"github.com/egoist/mygo"

	"plume/internal/app/state"
)

// DefaultPopoutWindowFactory 构造原生独立弹出窗口句柄；在后台 E2E 模式下自动启用隐藏窗口。
func DefaultPopoutWindowFactory(opts mygo.WindowOptions) state.PopoutWindow {
	if os.Getenv("PLUME_E2E_HIDDEN") == "1" {
		opts.Hidden = true
	}
	return mygo.NewWindow(opts)
}

func (a *view) closeAllSessionTerminals() {
	if a == nil || !a.ready {
		return
	}
	disposeViaCloseTab := a.host.CloseAllPanels == nil
	a.closeAllPopoutWindows(disposeViaCloseTab)
	if a.host.CloseAllPanels != nil {
		a.host.CloseAllPanels()
	}
}
