//go:build windows

// process_windows.go 实现 Windows 平台外部插件的挂起创建、Job Object 绑定与整树原子回收。
package launcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	pluginhost "plume/internal/plugin/host"
)

func platformAvailable() bool { return true }

// safeJobHandle 以互斥锁保证 Windows Job Object 的 AssignProcess、Terminate 与 Close
// 严格互斥且仅关闭一次，杜绝 Double-CloseHandle 与句柄复用 UAF。
type safeJobHandle struct {
	mu     sync.Mutex
	handle windows.Handle
	closed bool
}

func (j *safeJobHandle) AssignProcess(proc windows.Handle) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed || j.handle == 0 {
		return errors.New("Windows Job Object handle is closed")
	}
	return windows.AssignProcessToJobObject(j.handle, proc)
}

func (j *safeJobHandle) Terminate(exitCode uint32) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed || j.handle == 0 {
		return nil
	}
	return windows.TerminateJobObject(j.handle, exitCode)
}

func (j *safeJobHandle) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed || j.handle == 0 {
		return nil
	}
	j.closed = true
	h := j.handle
	j.handle = 0
	return windows.CloseHandle(h)
}

// newWindowsJob 创建启用 KILL_ON_JOB_CLOSE 与禁异常弹窗的匿名 Job Object，
// 保证插件或宿主退场时由内核原子终止整棵后代进程树。
func newWindowsJob() (*safeJobHandle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE |
		windows.JOB_OBJECT_LIMIT_DIE_ON_UNHANDLED_EXCEPTION
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		// 配置失败时释放刚创建的匿名 Job Object 句柄，防止内核句柄泄漏。
		_ = windows.CloseHandle(job)
		return nil, err
	}
	return &safeJobHandle{handle: job}, nil
}

func launchProcess(ctx context.Context, spec launchSpec) (pluginhost.Child, error) {
	job, err := newWindowsJob()
	if err != nil {
		return nil, fmt.Errorf("create Windows Job Object: %w", err)
	}
	child, err := launchWindowsChild(ctx, spec, job)
	if err != nil {
		// 启动失败路径由宿主关闭未交接的 Job Object 句柄，忽略重复关闭错误。
		_ = job.Close()
		return nil, err
	}
	return child, nil
}

func closeOSFiles(files ...*os.File) {
	for _, f := range files {
		if f != nil {
			// 管道清理阶段忽略重复关闭错误。
			_ = f.Close()
		}
	}
}

func createStdioPipes() (pipes [6]*os.File, err error) {
	for i := 0; i < 6; i += 2 {
		r, w, perr := os.Pipe()
		if perr != nil {
			closeOSFiles(pipes[:i]...)
			return pipes, perr
		}
		pipes[i], pipes[i+1] = r, w
	}
	return pipes, nil
}

// buildWindowsEnvBlock 按 CREATE_UNICODE_ENVIRONMENT 要求对环境变量去重、
// 按键名大小写不敏感排序并编码为双 NUL 终止 UTF-16 环境块。
func buildWindowsEnvBlock(env []string) ([]uint16, error) {
	byKey := make(map[string]string, len(env))
	for _, kv := range env {
		if strings.IndexByte(kv, 0) >= 0 {
			continue
		}
		if k, _, ok := strings.Cut(kv, "="); ok && strings.TrimSpace(k) != "" {
			byKey[strings.ToUpper(k)] = kv
		}
	}
	if len(byKey) == 0 {
		return []uint16{0, 0}, nil
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	block := make([]uint16, 0, len(keys)*32+1)
	for _, k := range keys {
		u, err := windows.UTF16FromString(byKey[k])
		if err != nil {
			return nil, fmt.Errorf("encode env entry: %w", err)
		}
		block = append(block, u...)
	}
	return append(block, 0), nil
}

func launchWindowsChild(ctx context.Context, spec launchSpec, job *safeJobHandle) (*windowsChild, error) {
	p, err := createStdioPipes()
	if err != nil {
		return nil, fmt.Errorf("create stdio pipes: %w", err)
	}
	stdinR, stdinW := p[0], p[1]
	stdoutR, stdoutW := p[2], p[3]
	stderrR, stderrW := p[4], p[5]

	childClosed := false
	succeeded := false
	closeChildEnds := func() {
		if !childClosed {
			childClosed = true
			closeOSFiles(stdinR, stdoutW, stderrW)
		}
	}
	defer func() {
		closeChildEnds()
		if !succeeded {
			closeOSFiles(stdinW, stdoutR, stderrR)
		}
	}()

	childHandles := []windows.Handle{
		windows.Handle(stdinR.Fd()),
		windows.Handle(stdoutW.Fd()),
		windows.Handle(stderrW.Fd()),
	}
	for _, h := range childHandles {
		if err := windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			return nil, fmt.Errorf("mark stdio handle inheritable: %w", err)
		}
	}

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, fmt.Errorf("initialize ProcThreadAttributeList: %w", err)
	}
	defer attrList.Delete()

	var pinner runtime.Pinner
	defer pinner.Unpin()
	pinner.Pin(&childHandles[0])
	if err := attrList.Update(
		windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
		unsafe.Pointer(&childHandles[0]),
		uintptr(len(childHandles))*unsafe.Sizeof(childHandles[0]),
	); err != nil {
		return nil, fmt.Errorf("attach stdio handle list: %w", err)
	}

	argv := make([]string, 0, 1+len(spec.args))
	argv = append(argv, spec.exePath)
	argv = append(argv, spec.args...)
	cmdLine := windows.ComposeCommandLine(argv)

	appPtr, err := windows.UTF16PtrFromString(spec.exePath)
	if err != nil {
		return nil, fmt.Errorf("encode executable path: %w", err)
	}
	cmdUTF16, err := windows.UTF16FromString(cmdLine)
	if err != nil {
		return nil, fmt.Errorf("encode command line: %w", err)
	}
	dirPtr, err := windows.UTF16PtrFromString(spec.workDir)
	if err != nil {
		return nil, fmt.Errorf("encode working directory: %w", err)
	}
	envBlock, err := buildWindowsEnvBlock(spec.env)
	if err != nil {
		return nil, err
	}

	si := windows.StartupInfoEx{
		StartupInfo: windows.StartupInfo{
			Cb:        uint32(unsafe.Sizeof(windows.StartupInfoEx{})),
			Flags:     windows.STARTF_USESTDHANDLES,
			StdInput:  childHandles[0],
			StdOutput: childHandles[1],
			StdErr:    childHandles[2],
		},
		ProcThreadAttributeList: attrList.List(),
	}
	var pi windows.ProcessInformation
	const flags = windows.EXTENDED_STARTUPINFO_PRESENT |
		windows.CREATE_SUSPENDED |
		windows.CREATE_NO_WINDOW |
		windows.CREATE_UNICODE_ENVIRONMENT
	createErr := windows.CreateProcess(appPtr, &cmdUTF16[0], nil, nil, true, flags, &envBlock[0], dirPtr, &si.StartupInfo, &pi)
	runtime.KeepAlive(si)
	runtime.KeepAlive(appPtr)
	runtime.KeepAlive(cmdUTF16)
	runtime.KeepAlive(dirPtr)
	runtime.KeepAlive(envBlock)
	runtime.KeepAlive(childHandles)
	closeChildEnds()
	if createErr != nil {
		return nil, fmt.Errorf("CreateProcessW: %w", createErr)
	}

	abortSpawn := func(cause error) error {
		// 中止挂起态进程创建时依次终止 Job、进程并释放线程/进程句柄，清理阶段忽略已退出错误。
		_ = job.Terminate(1)
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		return cause
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, abortSpawn(ctx.Err())
	}
	// 先将挂起态进程原子绑定到 Job Object 再 ResumeThread，杜绝恢复前派生逃逸子进程的竞态窗口。
	if err := job.AssignProcess(pi.Process); err != nil {
		return nil, abortSpawn(fmt.Errorf("AssignProcessToJobObject: %w", err))
	}
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		return nil, abortSpawn(fmt.Errorf("ResumeThread: %w", err))
	}
	// 主线程已恢复，不再需要持有线程句柄。
	_ = windows.CloseHandle(pi.Thread)
	succeeded = true
	return &windowsChild{
		pid:        int(pi.ProcessId),
		stdin:      stdinW,
		stdout:     stdoutR,
		stderr:     stderrR,
		procHandle: pi.Process,
		job:        job,
	}, nil
}

type windowsChild struct {
	pid                   int
	stdin, stdout, stderr *os.File
	procMu                sync.Mutex
	procHandle            windows.Handle
	procClosed            bool
	job                   *safeJobHandle
	waitOnce              sync.Once
	waitErr               error
}

func (c *windowsChild) PID() int              { return c.pid }
func (c *windowsChild) Stdin() io.WriteCloser { return c.stdin }
func (c *windowsChild) Stdout() io.ReadCloser { return c.stdout }
func (c *windowsChild) Stderr() io.ReadCloser { return c.stderr }

func (c *windowsChild) Kill() error {
	var jobErr, procErr error
	if c.job != nil {
		jobErr = c.job.Terminate(1)
	}
	c.procMu.Lock()
	if !c.procClosed && c.procHandle != 0 {
		procErr = windows.TerminateProcess(c.procHandle, 1)
		if procErr != nil {
			if ev, werr := windows.WaitForSingleObject(c.procHandle, 0); (werr == nil && ev == windows.WAIT_OBJECT_0) || (c.job != nil && jobErr == nil) {
				// 进程已退出或 Job Object 已成功下发终止，忽略退场瞬间的 ERROR_ACCESS_DENIED。
				procErr = nil
			}
		}
	}
	c.procMu.Unlock()
	if jobErr != nil && procErr != nil {
		return fmt.Errorf("terminate job (%v) and process (%v)", jobErr, procErr)
	}
	if procErr != nil {
		return procErr
	}
	return jobErr
}

func (c *windowsChild) Wait() error {
	c.waitOnce.Do(func() {
		c.procMu.Lock()
		h, closed := c.procHandle, c.procClosed
		c.procMu.Unlock()
		var waitErr error
		if !closed && h != 0 {
			ev, err := windows.WaitForSingleObject(h, windows.INFINITE)
			switch {
			case err != nil:
				waitErr = fmt.Errorf("WaitForSingleObject: %w", err)
			case ev != windows.WAIT_OBJECT_0:
				waitErr = fmt.Errorf("WaitForSingleObject returned unexpected event %d", ev)
			default:
				var exitCode uint32
				if err := windows.GetExitCodeProcess(h, &exitCode); err != nil {
					waitErr = fmt.Errorf("GetExitCodeProcess: %w", err)
				} else if exitCode != 0 {
					waitErr = fmt.Errorf("process exited with status %d", exitCode)
				}
			}
			c.procMu.Lock()
			if !c.procClosed && c.procHandle == h {
				c.procClosed, c.procHandle = true, 0
				// 进程句柄已完成等待回收，忽略重复关闭错误。
				_ = windows.CloseHandle(h)
			}
			c.procMu.Unlock()
		}
		if c.job != nil {
			// 子进程已退出，释放关联的匿名 Job Object 句柄。
			_ = c.job.Close()
		}
		c.waitErr = waitErr
	})
	return c.waitErr
}
