//go:build windows

// proc_windows.go 在 Windows 平台以纯 Go 零 cgo 实现隐藏控制台、Job Object（KILL_ON_JOB_CLOSE）及 taskkill /T /F 进程树清理。
package sandbox

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func configureProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
	cmd.WaitDelay = 2 * time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		// 兜底经 taskkill /T /F 强杀整个子进程树；若进程已退出忽略错误。
		killCmd := exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
		killCmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: windows.CREATE_NO_WINDOW,
		}
		_ = killCmd.Run()
		return cmd.Process.Kill()
	}
}

type procHandle struct {
	mu     sync.Mutex
	job    windows.Handle
	closed bool
}

// Close 并发安全且幂等地关闭 Windows Job Object 内核句柄。
func (h *procHandle) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if !h.closed && h.job != 0 {
		h.closed = true
		_ = windows.CloseHandle(h.job)
	}
	h.mu.Unlock()
}

// Kill 并发安全地终止 Windows Job Object 及其内全部子进程，无 Job 时回退杀主进程。
func (h *procHandle) Kill(cmd *exec.Cmd, force bool) error {
	if h != nil {
		h.mu.Lock()
		if !h.closed && h.job != 0 {
			_ = windows.TerminateJobObject(h.job, 1)
			h.closed = true
			_ = windows.CloseHandle(h.job)
		}
		h.mu.Unlock()
	}
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if force {
		killCmd := exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
		killCmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: windows.CREATE_NO_WINDOW,
		}
		_ = killCmd.Run()
	}
	return cmd.Process.Kill()
}

// startWithProcessTree 启动进程后立即将其纳入带 JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE 的 Job Object，
// 保证超时、取消或宿主退出时整个子孙进程树立即回收无孤儿进程残留（经互斥锁保护杜绝并发 Use-After-Close 句柄竞态）。
func startWithProcessTree(cmd *exec.Cmd) (*procHandle, error) {
	job, jobErr := createKillOnCloseJob()
	h := &procHandle{
		job:    job,
		closed: jobErr != nil || job == 0,
	}
	if !h.closed {
		origCancel := cmd.Cancel
		cmd.Cancel = func() error {
			// 在同一互斥锁内先终止作业树再标记并关闭句柄，彻底消除与 AssignProcessToJobObject / Close 的并发 UAF。
			h.mu.Lock()
			if !h.closed && h.job != 0 {
				_ = windows.TerminateJobObject(h.job, 1)
				h.closed = true
				_ = windows.CloseHandle(h.job)
			}
			h.mu.Unlock()
			if origCancel != nil {
				return origCancel()
			}
			return nil
		}
	}
	if err := cmd.Start(); err != nil {
		h.Close()
		if cmd.SysProcAttr != nil && cmd.SysProcAttr.Token != 0 && isWindowsTokenStartFailure(err) {
			return nil, fmt.Errorf("%w (windows restricted start: %v)", ErrUnavailable, err)
		}
		return nil, err
	}
	if cmd.Process != nil && !h.closed {
		if ph, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid)); err == nil {
			h.mu.Lock()
			if !h.closed && h.job != 0 {
				_ = windows.AssignProcessToJobObject(h.job, ph)
			}
			h.mu.Unlock()
			_ = windows.CloseHandle(ph)
		}
	}
	return h, nil
}

func createKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("create job object: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("set job limit: %w", err)
	}
	return job, nil
}

func isWindowsTokenStartFailure(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	switch errno {
	case syscall.ERROR_ACCESS_DENIED,
		syscall.Errno(windows.ERROR_PRIVILEGE_NOT_HELD),
		syscall.Errno(windows.ERROR_BAD_IMPERSONATION_LEVEL),
		syscall.Errno(windows.ERROR_INVALID_HANDLE):
		return true
	default:
		return false
	}
}
