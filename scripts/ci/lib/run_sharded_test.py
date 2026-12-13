#!/usr/bin/env python3
"""将大型单包（如 internal/app/shell）编译一次测试二进制后，按独立 OS 进程多路分片并发执行。

设计原则：
1. 每次调用使用独立 tempfile.TemporaryDirectory，多终端/多代理同时运行零文件冲突、不排队；
2. 每个分片是独立 OS 进程，完全规避同进程包级全局状态/环境变量冲突，无需修改业务测试代码；
3. 按轮转均匀切分全部顶层 Test/Example 用例，保证 100% 覆盖、零遗漏、零重复。
"""

import argparse
import concurrent.futures
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time


def default_shards() -> int:
    env_val = os.environ.get("PLUME_SHELL_SHARDS", "").strip()
    if env_val.isdigit() and int(env_val) > 0:
        return int(env_val)
    cpus = os.cpu_count() or 2
    if os.environ.get("CI"):
        return max(1, min(cpus, 2))
    return max(2, min(cpus // 4, 4))


def default_compile_p() -> int:
    env_val = os.environ.get("PLUME_TEST_P", "").strip()
    if env_val.isdigit() and int(env_val) > 0:
        return int(env_val)
    cpus = os.cpu_count() or 2
    if os.environ.get("CI"):
        return max(1, min(cpus, 2))
    return max(2, min(cpus // 4, 4))


def run_shard(
    idx: int,
    bin_path: str,
    pkg_dir: str,
    names: list[str],
    timeout: str,
    env: dict[str, str],
) -> tuple[int, int, float, int, str, str]:
    pattern = "^(" + "|".join(re.escape(n) for n in names) + ")$"
    cmd = [
        bin_path,
        "-test.count=1",
        f"-test.timeout={timeout}",
        "-test.run",
        pattern,
    ]
    t0 = time.monotonic()
    proc = subprocess.run(cmd, cwd=pkg_dir, env=env, capture_output=True, text=True, errors="replace")
    return idx, len(names), time.monotonic() - t0, proc.returncode, proc.stdout, proc.stderr


def main() -> int:
    parser = argparse.ArgumentParser(description="Compile once and run Go package tests in parallel process shards.")
    parser.add_argument("package", help="Go package pattern, e.g. ./internal/app/shell")
    parser.add_argument("--shards", type=int, default=default_shards(), help="Number of parallel OS process shards")
    parser.add_argument("--compile-p", type=int, default=default_compile_p(), help="Max parallel compile jobs for go test -c")
    parser.add_argument("--timeout", default="5m", help="Per-shard test timeout")
    parser.add_argument("--cgo", default="0", help="CGO_ENABLED value (default: 0)")
    parser.add_argument("--race", action="store_true", help="Enable -race (forces CGO_ENABLED=1)")
    args = parser.parse_args()

    env = dict(os.environ)
    env["GOWORK"] = "off"
    env["CGO_ENABLED"] = "1" if args.race else args.cgo

    # 定位包目录，确保测试读取相对路径（testdata 等）与 go test 行为完全一致。
    dir_proc = subprocess.run(
        ["go", "list", "-f", "{{.Dir}}", args.package],
        env=env,
        capture_output=True,
        text=True,
        errors="replace",
    )
    if dir_proc.returncode != 0 or not dir_proc.stdout.strip():
        sys.stderr.write(f"FAIL: 无法解析包目录 {args.package}: {dir_proc.stderr}\n")
        return 1
    pkg_dir = dir_proc.stdout.strip().splitlines()[0]

    with tempfile.TemporaryDirectory(prefix="plume-shard-test-") as tmp_dir:
        bin_path = os.path.join(tmp_dir, "pkg.test")
        compile_p = max(1, args.compile_p)
        build_cmd = ["go", "test", "-trimpath=false", f"-p={compile_p}", "-c", "-o", bin_path]
        if args.package == "./internal/app/shell":
            # SQLite 原生库清单在测试运行时读取，依赖副本必须活到最后一个分片退出。
            sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "build"))
            from mygo_locale import prepare_module

            modfile = prepare_module(Path(tmp_dir).resolve())
            build_cmd.extend([f"-modfile={modfile}", "-tags=plume_mygo"])
        if args.race:
            build_cmd.append("-race")
        build_cmd.append(args.package)

        t_compile = time.monotonic()
        build_proc = subprocess.run(build_cmd, env=env, capture_output=True, text=True, errors="replace")
        compile_sec = time.monotonic() - t_compile
        if build_proc.returncode != 0:
            sys.stderr.write(f"FAIL: 编译测试二进制失败 ({args.package}):\n")
            if build_proc.stdout:
                sys.stderr.write(build_proc.stdout)
            if build_proc.stderr:
                sys.stderr.write(build_proc.stderr)
            return build_proc.returncode

        if not os.path.exists(bin_path):
            print(f"OK  {args.package} 无测试文件，跳过。")
            return 0

        list_proc = subprocess.run(
            [bin_path, "-test.list", "^(Test|Example)"],
            cwd=pkg_dir,
            env=env,
            capture_output=True,
            text=True,
            errors="replace",
        )
        if list_proc.returncode != 0:
            sys.stderr.write(f"FAIL: 列出测试用例失败 ({args.package}):\n{list_proc.stderr}\n")
            return list_proc.returncode

        tests = [line.strip() for line in list_proc.stdout.splitlines() if line.strip()]
        if not tests:
            print(f"OK  {args.package} 无可执行测试用例。")
            return 0

        shard_count = max(1, min(args.shards, len(tests)))
        buckets = [tests[i::shard_count] for i in range(shard_count)]
        buckets = [b for b in buckets if b]

        t_run = time.monotonic()
        shard_env = dict(env)
        if not os.environ.get("CI") and not os.environ.get("GOMAXPROCS"):
            shard_env["GOMAXPROCS"] = "2"
        results = []
        with concurrent.futures.ThreadPoolExecutor(max_workers=len(buckets)) as pool:
            futs = [
                pool.submit(run_shard, idx, bin_path, pkg_dir, bucket, args.timeout, shard_env)
                for idx, bucket in enumerate(buckets)
            ]
            for fut in concurrent.futures.as_completed(futs):
                results.append(fut.result())
        run_sec = time.monotonic() - t_run
        results.sort(key=lambda item: item[0])

        failed = [item for item in results if item[3] != 0]
        if failed:
            for idx, cnt, dt, rc, out, err in failed:
                sys.stderr.write(
                    f"FAIL: {args.package} shard-{idx} ({cnt} tests, {dt:.2f}s, exit={rc})\n"
                )
                if out:
                    sys.stderr.write(out)
                if err:
                    sys.stderr.write(err)
            return 1

        print(
            f"OK  {args.package} ({len(tests)} tests, {len(buckets)} shards parallel, "
            f"compile {compile_sec:.1f}s + run {run_sec:.1f}s)"
        )
        return 0


if __name__ == "__main__":
    sys.exit(main())
