#!/usr/bin/env python3
"""在一次命令的私有依赖副本应用 MyGo beta.12 的语言统计和安装器修正。"""

import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import zipfile


def prepare_module(root: Path) -> Path:
    env = dict(os.environ, GOWORK="off")
    name = "github.com/egoist/mygo"
    module = json.loads(subprocess.check_output(["go", "mod", "download", "-json", name], env=env))
    if module["Version"] != "v1.0.0-beta.12" or "Replace" in module:
        raise SystemExit("MyGo 依赖已变化，请复核跨线程语言回归并移除或更新 mygo-locale.patch")

    # 使用 go.sum 验证过的原始归档。保留模块版本目录供 MyGo 发现其原生依赖清单。
    with zipfile.ZipFile(module["Zip"]) as archive:
        archive.extractall(root)
    source = root / (name + "@" + module["Version"])
    patch = Path(__file__).resolve().with_name("mygo-locale.patch")
    subprocess.run(["git", "apply", str(patch), str(patch.with_name("mygo-windows.patch"))], cwd=source, check=True)

    modfile = root / "plume.mod"
    shutil.copyfile("go.mod", modfile)
    shutil.copyfile("go.sum", modfile.with_suffix(".sum"))
    subprocess.run(["go", "mod", "edit", f"-modfile={modfile}", f"-replace={name}={source}"], env=env, check=True)
    return modfile


def main():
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
