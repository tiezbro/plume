//go:build !windows

// direct_unix.go 实现 Unix 平台可信直跑插件的单进程组启动（Linux 附加 Pdeathsig）与整树原子强杀回收。
package sandbox

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"sync"
	"syscall"

	pluginhost "plume/internal/plugin/host"
)

func directPlatformAvailable() bool { return true }

func configureDirectSysProcAttr(cmd *exec.Cmd) {
	attr := &syscall.SysProcAttr{Setpgid: true}
	if runtime.GOOS == "linux" {
		// Linux 侧附加 Pdeathsig，宿主异常崩溃时由内核向插件投递 SIGKILL；
		// 本文件跨 Unix 复用（macOS 的 syscall.SysProcAttr 无该字段），按字段名反射赋值以保证多端编译。
		if field := reflect.ValueOf(attr).Elem().FieldByName("Pdeathsig"); field.IsValid() && field.CanSet() {
			field.SetInt(int64(syscall.SIGKILL))
		}
	}
	cmd.SysProcAttr = attr
}

func launchDirectProcess(ctx context.Context, spec directLaunchSpec) (pluginhost.Child, error) {
	cmd := exec.Command(spec.exePath, spec.args...)
	cmd.Dir = spec.workDir
	cmd.Env = spec.env
	configureDirectSysProcAttr(cmd)

	// pgMu 串行化进程组强杀与 Wait 后的兜底清扫，避免并发 Kill/Wait 竞态或向已回收复用的 PGID 误发信号。
	var (
		pgMu   sync.Mutex
		pgid   int
		reaped bool
	)

	killPG := func(pid int) error {
		pgMu.Lock()
		defer pgMu.Unlock()
		if reaped {
			return nil
		}
		return killUnixProcessGroup(pid, cmd.Process)
	}

	afterStart := func(pid int) error {
		pgMu.Lock()
		pgid = pid
		pgMu.Unlock()
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}

	closeFn := func() {
		pgMu.Lock()
		defer pgMu.Unlock()
		if !reaped && pgid > 0 {
			// 插件主进程先行崩溃或退出时，清扫共享进程组内仍存活的孙子进程；进程组已空时忽略 ESRCH。
			_ = killUnixProcessGroup(pgid, nil)
			reaped = true
		}
	}

	return startWithPipes(cmd, killPG, afterStart, closeFn)
}

func killUnixProcessGroup(pgid int, proc *os.Process) error {
	if pgid <= 0 {
		if proc != nil {
			if err := proc.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				return err
			}
		}
		return nil
	}
	// 先发送 SIGSTOP 冻结整个进程组防逃逸派生，再发送 SIGKILL 原子回收插件及全部共享 PGID 后代。
	// 目标进程组已退场时内核返回 ESRCH，属正常竞态可直接忽略。
	_ = syscall.Kill(-pgid, syscall.SIGSTOP)
	err := syscall.Kill(-pgid, syscall.SIGKILL)
	if err != nil && !errors.Is(err, syscall.ESRCH) {
		if proc != nil {
			if pErr := proc.Kill(); pErr != nil && !errors.Is(pErr, os.ErrProcessDone) {
				return pErr
			}
			return nil
		}
		return err
	}
	return nil
}
