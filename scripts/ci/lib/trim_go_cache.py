#!/usr/bin/env python3
"""并发安全的 Go 构建缓存（GOCACHE）与残留 TMPDIR/go-build* 裁剪器。

设计原则（与 Go 官方 cmd/go/internal/cache/cache.go 的 mtime 裁剪协议保持一致）：
1. Go 命中缓存时会在 mtime 超过 1 小时后 Chtimes 刷新 mtime，因此保留近 1 小时
   （PLUME_GOCACHE_PROTECT_MIN=60）内的新/热条目，既不干扰并发运行的 go/mygo 进程，也避免密集多会话把缓存堆到几十 GB；
2. 本地默认上限 12 GB（PLUME_GOCACHE_MAX_GB），超限时按 mtime 从旧到新 LRU 裁至 6 GB
   （PLUME_GOCACHE_TARGET_GB），并顺带清理超过 6 小时未动的孤立 TMPDIR/go-build*；
3. 自动模式（--auto）受 30 分钟节流 + 非阻塞文件锁保护，多代理并发零排队、常态耗时 <30ms，
   CI 环境或设 PLUME_GOCACHE_MAX_GB=0 时自动跳过。
"""

from __future__ import annotations

import argparse
from contextlib import contextmanager
import os
import shutil
import subprocess
import sys
import tempfile
import time
from typing import Iterator

try:
    import fcntl
except ImportError:  # Windows 等无 fcntl 平台降级为无锁
    fcntl = None

BYTES_PER_GB = 1024 * 1024 * 1024
SAMPLE_BUCKETS = 8
TOTAL_BUCKETS = 256


def _env_float(name: str, default: float) -> float:
    raw = os.environ.get(name, "").strip()
    if not raw:
        return default
    try:
        return float(raw)
    except ValueError:
        return default


def _format_bytes(num_bytes: int) -> str:
    if num_bytes >= BYTES_PER_GB:
        return f"{num_bytes / BYTES_PER_GB:.2f}GB"
    return f"{num_bytes / (1024 * 1024):.1f}MB"


def resolve_gocache(explicit: str | None) -> str:
    if explicit:
        return explicit
    env_val = os.environ.get("GOCACHE", "").strip()
    if env_val and env_val != "off":
        return env_val
    env = dict(os.environ)
    env["GOWORK"] = "off"
    proc = subprocess.run(
        ["go", "env", "GOCACHE"],
        env=env,
        capture_output=True,
        text=True,
        errors="replace",
        check=False,
    )
    val = proc.stdout.strip()
    if proc.returncode != 0 or not val or val == "off":
        return ""
    return val


@contextmanager
def _try_nonblocking_lock(lock_path: str) -> Iterator[bool]:
    if fcntl is None:
        yield True
        return
    fd = None
    try:
        fd = os.open(lock_path, os.O_CREAT | os.O_RDWR, 0o600)
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except OSError:
        if fd is not None:
            try:
                os.close(fd)
            except OSError:
                pass
        yield False
        return
    try:
        yield True
    finally:
        try:
            fcntl.flock(fd, fcntl.LOCK_UN)
        except OSError:
            pass
        try:
            os.close(fd)
        except OSError:
            pass


def _is_throttled(stamp_path: str, interval_sec: float, now: float) -> bool:
    if interval_sec <= 0:
        return False
    try:
        with open(stamp_path, "r", encoding="utf-8") as f:
            last_ts = float(f.read().strip())
    except (OSError, ValueError):
        return False
    return 0 <= (now - last_ts) < interval_sec


def _write_stamp(stamp_path: str, now: float) -> None:
    tmp_path = f"{stamp_path}.{os.getpid()}.tmp"
    try:
        with open(tmp_path, "w", encoding="utf-8") as f:
            f.write(f"{now:.3f}\n")
        os.replace(tmp_path, stamp_path)
    except OSError:
        try:
            os.unlink(tmp_path)
        except OSError:
            pass


def _dir_size_and_latest_mtime(path: str) -> tuple[int, float]:
    total = 0
    latest = 0.0
    try:
        st = os.lstat(path)
        latest = st.st_mtime
    except OSError:
        return 0, 0.0

    for root, dirs, files in os.walk(path):
        for d in dirs:
            dp = os.path.join(root, d)
            try:
                mt = os.lstat(dp).st_mtime
                if mt > latest:
                    latest = mt
            except OSError:
                pass
        for fn in files:
            fp = os.path.join(root, fn)
            try:
                fst = os.lstat(fp)
                total += fst.st_size
                if fst.st_mtime > latest:
                    latest = fst.st_mtime
            except OSError:
                pass
    return total, latest


def _scan_bucket(bucket_dir: str, protect_cutoff: float) -> tuple[int, list[tuple[float, int, str, bool]]]:
    total = 0
    candidates: list[tuple[float, int, str, bool]] = []
    try:
        it = os.scandir(bucket_dir)
    except OSError:
        return 0, candidates

    with it:
        for entry in it:
            name = entry.name
            if not (name.endswith("-a") or name.endswith("-d")):
                continue
            try:
                st = entry.stat(follow_symlinks=False)
            except OSError:
                continue
            is_dir = entry.is_dir(follow_symlinks=False)
            if is_dir:
                size, mtime = _dir_size_and_latest_mtime(entry.path)
            else:
                size, mtime = st.st_size, st.st_mtime
            total += size
            if mtime < protect_cutoff:
                candidates.append((mtime, size, entry.path, is_dir))
    return total, candidates


def trim_gocache(
    gocache_dir: str,
    max_bytes: int,
    target_bytes: int,
    protect_sec: float,
    *,
    now: float | None = None,
    allow_sample_skip: bool = True,
) -> tuple[int, int, int]:
    """按容量上限与热缓存保护窗口裁剪 GOCACHE。

    返回 (before_bytes, after_bytes, removed_entries)。
    若未超限或抽样快检已判定远低于上限，removed_entries 为 0。
    """
    if not gocache_dir or not os.path.isdir(gocache_dir) or max_bytes <= 0:
        return 0, 0, 0

    now_ts = time.time() if now is None else now
    protect_cutoff = now_ts - max(0.0, protect_sec)

    # 生产大缓存阈值（>=64MB）且允许快检时，先抽样 8/256 桶做毫秒级判断。
    if allow_sample_skip and max_bytes >= 64 * 1024 * 1024:
        sample_total = 0
        for idx in range(SAMPLE_BUCKETS):
            bucket_dir = os.path.join(gocache_dir, f"{idx:02x}")
            b_size, _ = _scan_bucket(bucket_dir, protect_cutoff)
            sample_total += b_size
        est_total = sample_total * (TOTAL_BUCKETS // SAMPLE_BUCKETS)
        if est_total < int(max_bytes * 0.85):
            return est_total, est_total, 0

    total_bytes = 0
    candidates: list[tuple[float, int, str, bool]] = []
    for idx in range(TOTAL_BUCKETS):
        bucket_dir = os.path.join(gocache_dir, f"{idx:02x}")
        b_size, b_cands = _scan_bucket(bucket_dir, protect_cutoff)
        total_bytes += b_size
        if b_cands:
            candidates.extend(b_cands)

    if total_bytes <= max_bytes:
        return total_bytes, total_bytes, 0

    target = min(max(0, target_bytes), max_bytes)
    candidates.sort(key=lambda item: item[0])

    remaining = total_bytes
    removed = 0
    for _mtime, size, path, is_dir in candidates:
        if remaining <= target:
            break
        try:
            if is_dir:
                shutil.rmtree(path)
            else:
                os.unlink(path)
            remaining -= size
            removed += 1
        except FileNotFoundError:
            remaining -= size
        except OSError:
            continue

    return total_bytes, max(0, remaining), removed


def trim_orphan_tmp_gobuild(
    tmp_dir: str,
    min_age_sec: float,
    *,
    now: float | None = None,
) -> tuple[int, int]:
    """清理 TMPDIR 中超过 min_age_sec 未被触碰的孤立 go-build* 目录。

    返回 (removed_dirs, freed_bytes)。
    """
    if not tmp_dir or not os.path.isdir(tmp_dir) or min_age_sec <= 0:
        return 0, 0

    now_ts = time.time() if now is None else now
    cutoff = now_ts - min_age_sec
    removed_dirs = 0
    freed_bytes = 0

    try:
        it = os.scandir(tmp_dir)
    except OSError:
        return 0, 0

    with it:
        for entry in it:
            if not entry.name.startswith("go-build"):
                continue
            if not entry.is_dir(follow_symlinks=False):
                continue
            try:
                top_mtime = entry.stat(follow_symlinks=False).st_mtime
            except OSError:
                continue
            if top_mtime >= cutoff:
                continue
            size, latest_mtime = _dir_size_and_latest_mtime(entry.path)
            if latest_mtime >= cutoff:
                continue
            try:
                shutil.rmtree(entry.path)
                removed_dirs += 1
                freed_bytes += size
            except OSError:
                continue

    return removed_dirs, freed_bytes


def run(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Trim Go build cache and orphaned TMPDIR/go-build* directories safely.")
    parser.add_argument("--auto", action="store_true", help="Auto mode (respects CI, throttle interval, and sample fast-path)")
    parser.add_argument("--force", action="store_true", help="Bypass throttle interval and sampling fast-path")
    parser.add_argument("--verbose", action="store_true", help="Print summary even when no files were removed")
    parser.add_argument("--max-gb", type=float, default=_env_float("PLUME_GOCACHE_MAX_GB", 12.0))
    parser.add_argument("--target-gb", type=float, default=_env_float("PLUME_GOCACHE_TARGET_GB", 6.0))
    parser.add_argument("--protect-min", type=float, default=_env_float("PLUME_GOCACHE_PROTECT_MIN", 60.0))
    parser.add_argument("--interval-min", type=float, default=_env_float("PLUME_GOCACHE_CHECK_INTERVAL_MIN", 30.0))
    parser.add_argument("--tmp-age-min", type=float, default=_env_float("PLUME_TMP_GOBUILD_AGE_MIN", 360.0))
    parser.add_argument("--gocache", default=None)
    parser.add_argument("--tmpdir", default=None)
    parser.add_argument("--stamp-dir", default=None)
    args = parser.parse_args(argv)

    if args.auto and not args.force:
        if os.environ.get("CI"):
            return 0
        if args.max_gb <= 0:
            return 0

    tmp_dir = args.tmpdir or os.environ.get("TMPDIR") or tempfile.gettempdir()
    stamp_dir = args.stamp_dir or tmp_dir
    stamp_path = os.path.join(stamp_dir, "plume-gocache-trim.stamp")
    lock_path = os.path.join(stamp_dir, "plume-gocache-trim.lock")

    now = time.time()
    if args.auto and not args.force and _is_throttled(stamp_path, args.interval_min * 60.0, now):
        return 0

    with _try_nonblocking_lock(lock_path) as acquired:
        if not acquired:
            return 0
        if args.auto and not args.force and _is_throttled(stamp_path, args.interval_min * 60.0, now):
            return 0

        gocache_dir = resolve_gocache(args.gocache)
        max_bytes = int(max(0.0, args.max_gb) * BYTES_PER_GB)
        target_bytes = int(max(0.0, args.target_gb) * BYTES_PER_GB)
        protect_sec = max(0.0, args.protect_min) * 60.0

        before, after, removed_cache = trim_gocache(
            gocache_dir,
            max_bytes,
            target_bytes,
            protect_sec,
            now=now,
            allow_sample_skip=not args.force,
        )
        removed_tmp_dirs, freed_tmp_bytes = trim_orphan_tmp_gobuild(
            tmp_dir,
            max(0.0, args.tmp_age_min) * 60.0,
            now=now,
        )
        _write_stamp(stamp_path, now)

    if removed_cache > 0 or removed_tmp_dirs > 0:
        parts = []
        if removed_cache > 0:
            parts.append(
                f"Go 缓存 {_format_bytes(before)} -> {_format_bytes(after)}"
                f"（移除 {removed_cache} 项，保留近 {int(args.protect_min)}m 热缓存）"
            )
        if removed_tmp_dirs > 0:
            parts.append(
                f"过期 TMPDIR/go-build* 清理 {removed_tmp_dirs} 个（释放 {_format_bytes(freed_tmp_bytes)}）"
            )
        print("NOTE 自动裁剪: " + "；".join(parts))
    elif args.verbose:
        print(
            f"OK  Go 缓存当前 {_format_bytes(before)}（上限 {args.max_gb:.1f}GB），"
            f"未发现超限或过期 TMPDIR/go-build*。"
        )
    return 0


if __name__ == "__main__":
    sys.exit(run())
