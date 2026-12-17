#!/usr/bin/env python3
"""为 MyGo beta.13 应用语言统计与安装器补丁，并复用内容哈希缓存避免击穿 GOCACHE。

设计原则：
1. 按 MyGo 版本、module Sum 与两份 patch 的 SHA-256 生成确定性缓存目录
   （~/.cache/plume-mygo-patched/<ver>-<hash>/），用 OS 文件锁 + 原子替换只解压打补丁一次；
2. 保证 `-replace=github.com/egoist/mygo=<固定路径>` 跨会话、跨 worktree 恒定不变，
   配合项目强制要求的 `-trimpath=false` 彻底恢复 Go 编译与测试缓存命中；
3. 每次调用仍只把轻量的 plume.mod/plume.sum 写在进程隔离临时目录中，互不干扰。
"""

from __future__ import annotations

import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import zipfile

try:
    import fcntl
except ImportError:  # Windows 等无 fcntl 平台降级为无锁原子替换
    fcntl = None

MYGO_MODULE = "github.com/egoist/mygo"
EXPECTED_VERSION = "v1.0.0-beta.13"


def _resolve_patch_cache_root() -> Path:
    xdg = os.environ.get("XDG_CACHE_HOME", "").strip()
    if xdg:
        candidate = Path(xdg) / "plume-mygo-patched"
    else:
        home = os.environ.get("HOME", "").strip()
        if home and os.path.isdir(home) and os.access(home, os.W_OK):
            candidate = Path(home) / ".cache" / "plume-mygo-patched"
        else:
            uid = os.getuid() if hasattr(os, "getuid") else 0
            candidate = Path(tempfile.gettempdir()) / f"plume-mygo-patched-{uid}"
    try:
        candidate.mkdir(mode=0o700, parents=True, exist_ok=True)
        return candidate
    except OSError:
        uid = os.getuid() if hasattr(os, "getuid") else 0
        fallback = Path(tempfile.gettempdir()) / f"plume-mygo-patched-{uid}"
        fallback.mkdir(mode=0o700, parents=True, exist_ok=True)
        return fallback


def _read_patch_lf(path: Path) -> bytes:
    # Windows 默认 core.autocrlf=true 会将 .patch 检出为 CRLF，而 Go 模块 zip 内源码为 LF，
    # 统一归一化为 LF 保证三端缓存键一致且 git apply 恒定成功。
    return path.read_bytes().replace(b"\r\n", b"\n")


def _compute_cache_key(version: str, mod_sum: str, patches: list[Path]) -> str:
    h = hashlib.sha256()
    h.update(version.encode("utf-8"))
    h.update(b"\0")
    h.update(mod_sum.encode("utf-8"))
    for p in patches:
        h.update(b"\0")
        h.update(p.name.encode("utf-8"))
        h.update(b"\0")
        h.update(_read_patch_lf(p))
    return f"{version}-{h.hexdigest()[:16]}"


def _ensure_patched_source(module: dict, patches: list[Path]) -> Path:
    version = module["Version"]
    cache_root = _resolve_patch_cache_root()
    key = _compute_cache_key(version, str(module.get("Sum", "")), patches)
    target_dir = cache_root / key
    ready_marker = target_dir / ".ready"
    source_dir = target_dir / (MYGO_MODULE + "@" + version)

    if ready_marker.is_file() and source_dir.is_dir():
        return source_dir

    lock_path = cache_root / f"{key}.lock"
    lock_fd = None
    try:
        if fcntl is not None:
            lock_fd = os.open(str(lock_path), os.O_CREAT | os.O_RDWR, 0o600)
            fcntl.flock(lock_fd, fcntl.LOCK_EX)

        # 双重检查：等待期间其它并发会话可能已完成准备。
        if ready_marker.is_file() and source_dir.is_dir():
            return source_dir

        stage_dir = Path(tempfile.mkdtemp(prefix=f".stage-{key}-", dir=str(cache_root)))
        try:
            # 使用 go.sum 验证过的原始归档。保留模块版本目录供 MyGo 发现其原生依赖清单。
            with zipfile.ZipFile(module["Zip"]) as archive:
                archive.extractall(stage_dir)
            stage_source = stage_dir / (MYGO_MODULE + "@" + version)
            lf_patches: list[str] = []
            for idx, p in enumerate(patches):
                lf_patch = stage_dir / f".patch-{idx}-{p.name}"
                lf_patch.write_bytes(_read_patch_lf(p))
                lf_patches.append(str(lf_patch))
            subprocess.run(
                ["git", "apply", "--whitespace=nowarn", *lf_patches],
                cwd=stage_source,
                check=True,
            )
            for lp in lf_patches:
                Path(lp).unlink(missing_ok=True)
            (stage_dir / ".ready").write_text(key + "\n", encoding="utf-8")

            if target_dir.exists():
                shutil.rmtree(target_dir, ignore_errors=True)
            os.replace(stage_dir, target_dir)
        except BaseException:
            shutil.rmtree(stage_dir, ignore_errors=True)
            raise
    finally:
        if lock_fd is not None:
            try:
                fcntl.flock(lock_fd, fcntl.LOCK_UN)
            except OSError:
                pass
            try:
                os.close(lock_fd)
            except OSError:
                pass

    return source_dir


def prepare_module(root: Path) -> Path:
    env = dict(os.environ, GOWORK="off")
    module = json.loads(subprocess.check_output(["go", "mod", "download", "-json", MYGO_MODULE], env=env))
    if module["Version"] != EXPECTED_VERSION or "Replace" in module:
        raise SystemExit("MyGo 依赖已变化，请复核跨线程语言回归并移除或更新 mygo-locale.patch")

    script_dir = Path(__file__).resolve().parent
    patches = [
        script_dir / "mygo-locale.patch",
        script_dir / "mygo-windows.patch",
    ]
    source = _ensure_patched_source(module, patches)

    modfile = root / "plume.mod"
    shutil.copyfile("go.mod", modfile)
    shutil.copyfile("go.sum", modfile.with_suffix(".sum"))
    subprocess.run(
        ["go", "mod", "edit", f"-modfile={modfile}", f"-replace={MYGO_MODULE}={source}"],
        env=env,
        check=True,
    )
    return modfile


def main() -> int:
    env = dict(os.environ, GOWORK="off")
    with tempfile.TemporaryDirectory(prefix="plume-mygo-") as tmp:
        modfile = prepare_module(Path(tmp).resolve())
        command = sys.argv[1:]
        if command[:2] in (["go", "test"], ["go", "build"]):
            # 测试还会编译独立的插件模块，不能让它继承 Plume 的 go.mod。
            command.insert(2, f"-modfile={modfile}")
        else:
            # MyGo CLI 内部还会启动子 go 命令。
            env["GOFLAGS"] = f'{env.get("GOFLAGS", "")} "-modfile={modfile}"'.strip()
        return subprocess.run(command, env=env).returncode


if __name__ == "__main__":
    sys.exit(main())
