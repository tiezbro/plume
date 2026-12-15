//go:build windows

// direct_windows.go 实现 Windows 平台可信直跑插件的挂起创建、Job Object 绑定与整树原子回收，
// 复用 sandbox_windows.go 与 appcontainer_windows.go 的管道、环境块与进程句柄封装。
package sandbox

import (
	"context"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"

	pluginhost "plume/internal/plugin/host"
)

func directPlatformAvailable() bool { return true }

// newWindowsDirectJob 创建仅启用 KILL_ON_JOB_CLOSE 与禁异常弹窗的匿名 Job Object。
// 与沙箱 Job 不同，直跑模式不施加 ActiveProcessLimit 与 256 MiB 内存硬限，以便可信引擎插件正常拉起外部 CLI，
// 同时保证插件或宿主退场时由内核原子终止整棵后代进程树。
func newWindowsDirectJob() (*safeJobHandle, error) {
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

func launchDirectProcess(ctx context.Context, spec directLaunchSpec) (pluginhost.Child, error) {
	job, err := newWindowsDirectJob()
	if err != nil {
		return nil, fmt.Errorf("create direct Windows Job Object: %w", err)
	}
	child, err := launchDirectWindowsChild(ctx, spec, job)
	if err != nil {
		// 启动失败路径由宿主关闭未交接的 Job Object 句柄，忽略重复关闭错误。
		_ = job.Close()
		return nil, err
	}
	return child, nil
}

func launchDirectWindowsChild(ctx context.Context, spec directLaunchSpec, job *safeJobHandle) (*windowsAppContainerChild, error) {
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
	return &windowsAppContainerChild{
		pid:        int(pi.ProcessId),
		stdin:      stdinW,
		stdout:     stdoutR,
		stderr:     stderrR,
		procHandle: pi.Process,
		job:        job,
	}, nil
}
