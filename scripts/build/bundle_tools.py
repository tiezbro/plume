#!/usr/bin/env python3
"""准备并校验六平台随包搜索工具及固定版本 JS/TS 语言服务，供本地打包与 Release 共用。"""

import argparse
import hashlib
import io
import json
import os
from pathlib import Path, PurePosixPath
import shutil
import stat
import struct
import tarfile
import tempfile
import urllib.request
import zipfile

RG_VERSION = "16.0.0"
RG_TARGETS = {
    "darwin/arm64": ("aarch64-apple-darwin", "5a145656d5067144001bfce6648767fd3254599aa736f1ffdb7fb907760b8ca1"),
    "darwin/amd64": ("x86_64-apple-darwin", "aa9183b0e0bfac03c5818895ad18b75001c402d230063898abfe5a58cd413caa"),
    "windows/arm64": ("aarch64-pc-windows-msvc", "3302ede09745d33ca2b287bf3c6434c54cb35c3b408a7d3a265939961add5a1a"),
    "windows/amd64": ("x86_64-pc-windows-msvc", "f418ae83e63046a94a7b5f3a44bf3a169f66e689164856ecee02547131c73931"),
    "linux/arm64": ("aarch64-unknown-linux-musl", "374f1886be881e8e8683d7107278f7af1b6017fda75eb97de71f5783f42b0110"),
    "linux/amd64": ("x86_64-unknown-linux-musl", "54268ab4643c00a290a29b0086066d64b3f56236dd805ec64629a86f9bd29fd0"),
}
JS_PACKAGES = {
    "typescript-language-server": ("5.1.3", "d2c9caee7fe712144adcc9439d85f2a2751a5c10efc21e63f6ac2ccc337d310c", "8eaddc85daeb2fc61e52583e806af0c5b5a629f338e32fc066062bf8a911daea"),
    "typescript": ("5.9.3", "10e108c9cf7d5f2879053dff18515fb405abf2ccef63eaaf017d9c571687a1d3", "9ec25028586fd4b54795662b11223062d7712cc75a1dba7605640572689044f6"),
}
# 仅保留运行时所需中/英诊断资源与全部标准库/许可证，裁剪 _tsc.js、sourcemap、API .d.ts 及多余语种，三端合计减少 ~11.85 MiB。
JS_KEEP_DIAG_LOCALES = frozenset({"zh-cn"})
JS_PRUNE_FILES = {
    "typescript-language-server": frozenset({"CHANGELOG.md", "README.md"}),
    "typescript": frozenset({
        "lib/_tsc.js",
        "lib/tsc.js",
        "bin/tsc",
        "lib/typescript.d.ts",
        "lib/tsserverlibrary.d.ts",
        "README.md",
        "SECURITY.md",
    }),
}


def should_include_js_file(package_name, rel_posix):
    if rel_posix in JS_PRUNE_FILES.get(package_name, ()):
        return False
    if package_name == "typescript-language-server" and rel_posix.endswith(".map"):
        return False
    if package_name == "typescript":
        parts = rel_posix.split("/")
        if len(parts) == 3 and parts[0] == "lib" and parts[2] == "diagnosticMessages.generated.json":
            return parts[1] in JS_KEEP_DIAG_LOCALES
    return True


def download(url, digest, cache):
    archive = cache / digest
    if archive.is_file() and hashlib.sha256(archive.read_bytes()).hexdigest() == digest:
        return archive.read_bytes()
    request = urllib.request.Request(url, headers={"User-Agent": "Plume-build"})
    with urllib.request.urlopen(request, timeout=120) as response:
        data = response.read(128 * 1024 * 1024 + 1)
    if len(data) > 128 * 1024 * 1024 or hashlib.sha256(data).hexdigest() != digest:
        raise ValueError(f"archive SHA-256/size mismatch for {url}")
    cache.mkdir(parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile(dir=cache, delete=False) as temporary:
        temporary.write(data)
        temporary_path = Path(temporary.name)
    os.replace(temporary_path, archive)
    return data


def archive_files(data, zipped=False):
    files = {}
    if zipped:
        with zipfile.ZipFile(io.BytesIO(data)) as archive:
            for entry in archive.infolist():
                mode = entry.external_attr >> 16
                if stat.S_ISLNK(mode):
                    raise ValueError(f"archive symlink {entry.filename}")
                if not entry.is_dir():
                    files[entry.filename] = archive.read(entry)
    else:
        with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as archive:
            for entry in archive:
                if entry.isdir():
                    continue
                if not entry.isfile():
                    raise ValueError(f"archive special entry {entry.name}")
                files[entry.name] = archive.extractfile(entry).read()
    for name in files:
        path = PurePosixPath(name)
        if path.is_absolute() or ".." in path.parts or "\\" in name:
            raise ValueError(f"unsafe archive path {name}")
    return files


def verify_arch(path, platform):
    data = path.read_bytes()
    goos, arch = platform.split("/")
    if goos == "darwin":
        if data[:4] != b"\xcf\xfa\xed\xfe":
            raise ValueError(f"expected single-architecture Mach-O in {path}")
        machine = struct.unpack_from("<I", data, 4)[0]
        expected = {"amd64": 0x1000007, "arm64": 0x100000C}[arch]
    elif goos == "windows":
        if data[:2] != b"MZ":
            raise ValueError(f"expected PE in {path}")
        offset = struct.unpack_from("<I", data, 0x3C)[0]
        if data[offset:offset + 4] != b"PE\0\0":
            raise ValueError(f"invalid PE header in {path}")
        machine = struct.unpack_from("<H", data, offset + 4)[0]
        expected = {"amd64": 0x8664, "arm64": 0xAA64}[arch]
    else:
        if data[:6] != b"\x7fELF\x02\x01":
            raise ValueError(f"expected little-endian ELF64 in {path}")
        machine = struct.unpack_from("<H", data, 18)[0]
        expected = {"amd64": 62, "arm64": 183}[arch]
    if machine != expected:
        raise ValueError(f"architecture mismatch in {path}: {machine:#x}, expected {expected:#x}")


def tree_digest(root):
    # 按逐段 POSIX 字节序排序，与 Go filepath.WalkDir 在三端的遍历顺序严格一致，
    # 避免 WindowsPath 大小写不敏感排序把 LICENSE 与 lib/ 顺序颠倒。
    entries = []
    for path in root.rglob("*"):
        if path.is_symlink():
            raise ValueError(f"bundled tool symlink {path}")
        if path.is_file():
            entries.append((path.relative_to(root).as_posix(), path))
    digest = hashlib.sha256()
    for relative, path in sorted(entries, key=lambda item: item[0].split("/")):
        sha = hashlib.sha256(path.read_bytes()).hexdigest()
        digest.update(f"{relative}\0{sha}\n".encode())
    return digest.hexdigest()


def tools_root(output):
    if output.name == "MacOS" and output.parent.name == "Contents":
        return output.parent / "Resources" / "tools"
    return output / "tools"


def verify(output, platform):
    extension = ".exe" if platform.startswith("windows/") else ""
    for name in ("rg", "plume-plugin"):
        path = output / (name + extension)
        if path.is_symlink() or not path.is_file():
            raise ValueError(f"missing bundled executable {path}")
        verify_arch(path, platform)
    root = tools_root(output) / "typescript" / "node_modules"
    for name, (version, _, digest) in JS_PACKAGES.items():
        package = root / name
        if tree_digest(package) != digest:
            raise ValueError(f"incomplete or modified {name}@{version}")
        if json.loads((package / "package.json").read_text())["version"] != version:
            raise ValueError(f"incorrect bundled {name} version")
    print(f"OK bundled tools {platform}, ripgrep {RG_VERSION}, TypeScript 5.9.3, language server 5.1.3")


def stage(output, platform, cli, cache):
    target, digest = RG_TARGETS[platform]
    extension = ".zip" if platform.startswith("windows/") else ".tar.gz"
    url = f"https://github.com/BurntSushi/ripgrep/releases/download/{RG_VERSION}/ripgrep-{RG_VERSION}-{target}{extension}"
    files = archive_files(download(url, digest, cache), extension == ".zip")
    binary_name = "rg.exe" if extension == ".zip" else "rg"
    binaries = [value for name, value in files.items() if PurePosixPath(name).name == binary_name]
    if len(binaries) != 1:
        raise ValueError("ripgrep archive must contain exactly one binary")
    output.mkdir(parents=True, exist_ok=True)
    (output / binary_name).write_bytes(binaries[0])
    (output / binary_name).chmod(0o755)
    cli_name = "plume-plugin.exe" if extension == ".zip" else "plume-plugin"
    shutil.copy2(cli, output / cli_name)
    (output / cli_name).chmod(0o755)
    root = tools_root(output) / "typescript" / "node_modules"
    for name, (version, digest, _) in JS_PACKAGES.items():
        package = root / name
        if package.exists():
            shutil.rmtree(package)
        url = f"https://registry.npmjs.org/{name}/-/{name}-{version}.tgz"
        for relative, data in archive_files(download(url, digest, cache)).items():
            parts = PurePosixPath(relative).parts
            if not parts or parts[0] != "package":
                raise ValueError(f"unexpected npm archive entry {relative}")
            rel_posix = PurePosixPath(*parts[1:]).as_posix()
            if not should_include_js_file(name, rel_posix):
                continue
            destination = package.joinpath(*parts[1:])
            destination.parent.mkdir(parents=True, exist_ok=True)
            destination.write_bytes(data)
    # 许可证随包保留，满足 rg 的 MIT/Unlicense 及两份 npm 包的许可证要求。
    licenses = tools_root(output) / "licenses" / "ripgrep"
    licenses.mkdir(parents=True, exist_ok=True)
    for name, data in files.items():
        if PurePosixPath(name).name in ("COPYING", "LICENSE-MIT", "UNLICENSE"):
            (licenses / PurePosixPath(name).name).write_bytes(data)
    verify(output, platform)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=("stage", "verify"))
    parser.add_argument("--platform", required=True, choices=RG_TARGETS)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--cli", type=Path)
    parser.add_argument("--cache", type=Path, default=Path(tempfile.gettempdir()) / "plume-build-downloads")
    args = parser.parse_args()
    if args.command == "stage":
        if args.cli is None:
            parser.error("stage requires --cli")
        stage(args.out, args.platform, args.cli, args.cache)
    else:
        verify(args.out, args.platform)


if __name__ == "__main__":
    main()
