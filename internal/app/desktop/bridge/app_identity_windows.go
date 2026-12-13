//go:build windows

// app_identity_windows.go 在窗口、通知和任务栏初始化前设置与安装快捷方式一致的进程身份。
package bridge

import (
	"fmt"
	"log"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

func init() {
	// 进程级身份必须先于 UI 初始化设置，避免任务栏先按可执行路径分组。
	if err := setWindowsApplicationID("ai.plume.app"); err != nil {
		log.Printf("initialize Windows application identity warning: %v", err)
	}
}

func setWindowsApplicationID(id string) error {
	value, err := windows.UTF16PtrFromString(id)
	if err != nil {
		return fmt.Errorf("encode AppUserModelID: %w", err)
	}
	setID := windows.NewLazySystemDLL("shell32.dll").NewProc("SetCurrentProcessExplicitAppUserModelID")
	if err := setID.Find(); err != nil {
		return fmt.Errorf("resolve SetCurrentProcessExplicitAppUserModelID: %w", err)
	}
	result, _, _ := setID.Call(uintptr(unsafe.Pointer(value)))
	runtime.KeepAlive(value)
	// 此 API 返回 HRESULT，GetLastError 不适用于判断成功或失败。
	if int32(uint32(result)) < 0 {
		return fmt.Errorf("SetCurrentProcessExplicitAppUserModelID failed: HRESULT 0x%08x", uint32(result))
	}
	return nil
}
