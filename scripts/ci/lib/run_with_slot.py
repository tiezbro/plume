#!/usr/bin/env python3
"""本机多会话校验排队槽（基于 OS 内核 fcntl.flock，零残留锁文件）。

设计原则：
1. 解决多终端 / 多 AI 会话同时触发 Go 编译、测试与门禁把本机打满的问题；
2. 采用统一 N 槽位模型（默认 PLUME_LOCK_SLOTS=2）：
   - shared 模式（check-fast / race-changed）：占任意 1 槽，最多 2 个轻量校验并行；
   - exclusive 模式（check）：按升序 0..N-1 占满全部槽位，保证重型全量校验独占本机，
     且升序加锁与 shared 不持锁等待的性质从结构上杜绝死锁；
3. CI 环境、PLUME_NO_LOCK=1 或嵌套调用（PLUME_SLOT_HELD=1）自动直通，不削弱 CI 且不递归卡死；
4. 使用 OS 内核文件锁，进程被 SIGTERM/SIGKILL 终止后由内核自动回收槽位，不留僵尸锁。
"""

from __future__ import annotations

import argparse
import os
import signal
import subprocess
import sys
import tempfile
import time
from pathlib import Path

try:
    import fcntl
except ImportError:  # Windows 等无 fcntl 平台自动直通
    fcntl = None


def _resolve_lock_dir() -> Path:
    base = os.environ.get("XDG_CACHE_HOME", "").strip()
    if base:
        candidate = Path(base) / "plume-ci-locks"
    else:
        home = os.environ.get("HOME", "").strip()
        if home and os.path.isdir(home) and os.access(home, os.W_OK):
            candidate = Path(home) / ".cache" / "plume-ci-locks"
        else:
            uid = os.getuid() if hasattr(os, "getuid") else 0
            candidate = Path(tempfile.gettempdir()) / f"plume-ci-locks-{uid}"
    try:
        candidate.mkdir(mode=0o700, parents=True, exist_ok=True)
        return candidate
    except OSError:
        uid = os.getuid() if hasattr(os, "getuid") else 0
        fallback = Path(tempfile.gettempdir()) / f"plume-ci-locks-{uid}"
        fallback.mkdir(mode=0o700, parents=True, exist_ok=True)
        return fallback


def _open_slot_fd(lock_dir: Path, idx: int) -> int:
    path = lock_dir / f"verify-slot-{idx}.lock"
    return os.open(str(path), os.O_CREAT | os.O_RDWR, 0o600)


def _close_fds(fds: list[int]) -> None:
    for fd in reversed(fds):
        try:
            if fcntl is not None:
                fcntl.flock(fd, fcntl.LOCK_UN)
        except OSError:
            pass
        try:
            os.close(fd)
        except OSError:
            pass


def _acquire_shared(lock_dir: Path, slots: int, label: str) -> list[int]:
    notified = False
    while True:
        for idx in range(slots):
            fd = _open_slot_fd(lock_dir, idx)
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                return [fd]
            except OSError:
                try:
                    os.close(fd)
                except OSError:
                    pass
        if not notified:
            print(
                f"==> [local-queue] 本机已有 {slots} 个校验在运行，[{label}] 排队等待空闲槽位"
                "（可设 PLUME_NO_LOCK=1 跳过排队）...",
                flush=True,
            )
            notified = True
        time.sleep(0.25)


def _acquire_exclusive(lock_dir: Path, slots: int, label: str) -> list[int]:
    # 始终按 0..slots-1 升序获取全部槽位，与 shared 模式的非阻塞单槽获取组合天然无环、无死锁。
    fds: list[int] = []
    notified = False
    try:
        for idx in range(slots):
            fd = _open_slot_fd(lock_dir, idx)
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except OSError:
                if not notified:
                    print(
                        f"==> [local-queue] 等待本机其它校验释放槽位后再启动全量 [{label}]"
                        "（可设 PLUME_NO_LOCK=1 跳过排队）...",
                        flush=True,
                    )
                    notified = True
                fcntl.flock(fd, fcntl.LOCK_EX)
            fds.append(fd)
        return fds
    except BaseException:
        _close_fds(fds)
        raise


def _run_child(cmd: list[str]) -> int:
    env = os.environ.copy()
    env["PLUME_SLOT_HELD"] = "1"
    proc = subprocess.Popen(cmd, env=env)

    def _forward(signum: int, _frame: object) -> None:
        if proc.poll() is None:
            try:
                proc.send_signal(signum)
            except OSError:
                pass

    prev_int = signal.signal(signal.SIGINT, _forward)
    prev_term = signal.signal(signal.SIGTERM, _forward)
    try:
        return proc.wait()
    finally:
        signal.signal(signal.SIGINT, prev_int)
        signal.signal(signal.SIGTERM, prev_term)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Run a local verification script under a bounded OS file-lock slot.")
    parser.add_argument("--mode", choices=("shared", "exclusive"), default="shared")
    parser.add_argument("--label", default="verify")
    parser.add_argument("--slots", type=int, default=0, help="Override slot count (default: PLUME_LOCK_SLOTS or 2)")
    parser.add_argument("cmd", nargs=argparse.REMAINDER)
    args = parser.parse_args(argv)

    cmd = list(args.cmd)
    if cmd and cmd[0] == "--":
        cmd = cmd[1:]
    if not cmd:
        sys.stderr.write("FAIL: run_with_slot.py 缺少待执行命令\n")
        return 2

    if (
        fcntl is None
        or os.environ.get("CI")
        or os.environ.get("PLUME_NO_LOCK") == "1"
        or os.environ.get("PLUME_SLOT_HELD") == "1"
    ):
        return _run_child(cmd)

    slots = args.slots
    if slots <= 0:
        env_slots = os.environ.get("PLUME_LOCK_SLOTS", "").strip()
        slots = int(env_slots) if env_slots.isdigit() and int(env_slots) > 0 else 2
    slots = max(1, min(slots, 8))

    lock_dir = _resolve_lock_dir()
    fds: list[int] = []
    try:
        if args.mode == "exclusive":
            fds = _acquire_exclusive(lock_dir, slots, args.label)
        else:
            fds = _acquire_shared(lock_dir, slots, args.label)
        return _run_child(cmd)
    finally:
        _close_fds(fds)


if __name__ == "__main__":
    sys.exit(main())
