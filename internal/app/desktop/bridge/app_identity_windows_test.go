//go:build windows

package bridge

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWindowsProcessApplicationIdentityInitializedBeforeUI(t *testing.T) {
	getID := windows.NewLazySystemDLL("shell32.dll").NewProc("GetCurrentProcessExplicitAppUserModelID")
	if err := getID.Find(); err != nil {
		t.Fatal(err)
	}
	var value *uint16
	result, _, _ := getID.Call(uintptr(unsafe.Pointer(&value)))
	if int32(uint32(result)) < 0 {
		t.Fatalf("process identity missing before UI initialization: HRESULT 0x%08x", uint32(result))
	}
	if value == nil {
		t.Fatal("process identity returned no value")
	}
	defer windows.NewLazySystemDLL("ole32.dll").NewProc("CoTaskMemFree").Call(uintptr(unsafe.Pointer(value)))
	if got := windows.UTF16PtrToString(value); got != "ai.plume.app" {
		t.Fatalf("process AppUserModelID=%q, want ai.plume.app", got)
	}
}
