//go:build windows

// mkfifo_windows_test.go 提供 Windows 平台命名管道辅助桩。
package sshhost

import "errors"

func mkfifoForTest(string, uint32) error {
	return errors.New("mkfifo unsupported on windows")
}
