//go:build !windows

// mkfifo_unix_test.go 提供 Unix 平台创建命名管道的测试辅助函数。
package sshhost

import "syscall"

func mkfifoForTest(path string, mode uint32) error {
	return syscall.Mkfifo(path, mode)
}
