//go:build !windows

// proc_unix.go 为 Unix 子进程提供独立进程组隔离与取消时整组强杀清理。
package platform

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// ConfigureProcessGroup 为受控子进程设置独立进程组与 Cancel/WaitDelay，
// 确保 context 取消或超时时同步回收其派生的全部子孙进程（如 git-remote-https/ssh），防止管道挂死。
func ConfigureProcessGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = 2 * time.Second
	}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		return err
	}
}
