#!/usr/bin/env python3
"""根据实际打包产物目录动态生成面向用户的 GitHub Release 正文（中英双语下载指南 + 更新日志 + 折叠 OTA/CLI 区）。

注意：本脚本仅用于生成 GitHub Release 页面正文（release-body.md），绝不修改 OTA 清单 JSON 中的 release_notes 字段，
确保应用内「查看更新日志」只展示纯粹的更新说明。
"""

from __future__ import annotations

import argparse
import os
from pathlib import Path
import re


def fmt_mb(path: Path) -> str:
    sz = path.stat().st_size
    if sz < 1_000_000:
        return f"{max(0.1, sz / 1_000):.1f} KB"
    return f"{sz / 1_000_000:.1f} MB"


def link_for(base_url: str, name: str) -> str:
    return f"[`{name}`]({base_url}/{name})"


def split_bilingual_notes(raw: str) -> tuple[str, str]:
    text = raw.replace("\r\n", "\n").strip()
    if not text:
        return "", ""
    zh_lines: list[str] = []
    en_lines: list[str] = []
    other_lines: list[str] = []
    cur = ""
    for line in text.splitlines():
        if re.match(r"(?i)^\s*<!--\s*lang\s*:\s*zh(?:-hans|-cn|-sg)?\s*-->\s*$", line):
            cur = "zh"
            continue
        if re.match(r"(?i)^\s*<!--\s*lang\s*:\s*en(?:-[a-z]+)?\s*-->\s*$", line):
            cur = "en"
            continue
        if cur == "zh":
            zh_lines.append(line)
        elif cur == "en":
            en_lines.append(line)
        else:
            other_lines.append(line)
    zh = "\n".join(zh_lines).strip()
    en = "\n".join(en_lines).strip()
    if not zh and not en:
        return "\n".join(other_lines).strip(), ""
    return zh, en


def find_first(files: dict[str, Path], pattern: str) -> tuple[str, Path] | None:
    rx = re.compile(pattern)
    for name in sorted(files):
        if rx.fullmatch(name):
            return name, files[name]
    return None


def build_zh_download_section(files: dict[str, Path], base_url: str) -> str:
    rows: list[str] = []
    has_macos = False

    def add(system: str, arch: str, item: tuple[str, Path] | None, tip: str) -> bool:
        if not item:
            return False
        name, path = item
        rows.append(f"| {system} | {arch} | {link_for(base_url, name)} | {fmt_mb(path)} | {tip} |")
        return True

    if add("macOS", "Apple 芯片（M1 / M2 / M3 / M4，**推荐**）", find_first(files, r"plume-.*-arm64\.dmg"), "左上角 ` › 关于本机` 芯片显示 `Apple M...`（2020 年后绝大多数 Mac）"):
        has_macos = True
    if add("macOS", "Intel 芯片", find_first(files, r"plume-.*-amd64\.dmg"), "左上角 ` › 关于本机` 处理器显示 `Intel`"):
        has_macos = True

    add("Windows", "64 位常规电脑（Intel / AMD，**首选**）", find_first(files, r"plume-setup-.*-amd64\.exe"), "`设置 › 系统 › 系统信息 › 系统类型` 为「基于 x64 的处理器」")
    add("Windows", "64 位 ARM 电脑（骁龙本 / Surface ARM）", find_first(files, r"plume-setup-.*-arm64\.exe"), "系统类型为「基于 ARM 的处理器」")

    add("Linux", "Ubuntu / Debian（x86_64）", find_first(files, r"plume_.*_amd64\.deb"), "`uname -m` 输出 `x86_64`")
    add("Linux", "Ubuntu / Debian（ARM64）", find_first(files, r"plume_.*_arm64\.deb"), "`uname -m` 输出 `aarch64`")
    add("Linux", "Fedora / RHEL / openSUSE（x86_64）", find_first(files, r"plume-.*\.x86_64\.rpm"), "`uname -m` 输出 `x86_64`")
    add("Linux", "Fedora / RHEL / openSUSE（ARM64）", find_first(files, r"plume-.*\.aarch64\.rpm"), "`uname -m` 输出 `aarch64`")
    add("Linux", "其他发行版 / 便携解压（x86_64）", find_first(files, r"plume-.*-linux-amd64\.tar\.gz"), "`uname -m` 输出 `x86_64`")
    add("Linux", "其他发行版 / 便携解压（ARM64）", find_first(files, r"plume-.*-linux-arm64\.tar\.gz"), "`uname -m` 输出 `aarch64`")

    if not rows:
        return ""
    lines = [
        "## 📥 如何下载（按电脑系统选择）",
        "",
        "| 系统 | 适用机型 / 发行版 | 下载链接 | 大小 | 如何确认自己的版本 |",
        "| :--- | :--- | :--- | ---: | :--- |",
        *rows,
    ]
    if has_macos:
        lines.extend(["", "> **macOS 安装**：双击打开 `.dmg`，将 `Plume.app` 拖入「应用程序（Applications）」即可。"])
    return "\n".join(lines)


def build_en_download_section(files: dict[str, Path], base_url: str) -> str:
    rows: list[str] = []

    def add(system: str, target: str, item: tuple[str, Path] | None) -> None:
        if not item:
            return
        name, path = item
        rows.append(f"| {system} | {target} | {link_for(base_url, name)} | {fmt_mb(path)} |")

    add("macOS", "Apple Silicon (M1–M4, **recommended**)", find_first(files, r"plume-.*-arm64\.dmg"))
    add("macOS", "Intel", find_first(files, r"plume-.*-amd64\.dmg"))
    add("Windows", "64-bit x64 (Intel / AMD, **recommended**)", find_first(files, r"plume-setup-.*-amd64\.exe"))
    add("Windows", "64-bit ARM64 (Snapdragon / Surface ARM)", find_first(files, r"plume-setup-.*-arm64\.exe"))
    add("Linux", "Debian / Ubuntu (`.deb` x64)", find_first(files, r"plume_.*_amd64\.deb"))
    add("Linux", "Debian / Ubuntu (`.deb` arm64)", find_first(files, r"plume_.*_arm64\.deb"))
    add("Linux", "Fedora / RHEL / openSUSE (`.rpm` x86_64)", find_first(files, r"plume-.*\.x86_64\.rpm"))
    add("Linux", "Fedora / RHEL / openSUSE (`.rpm` aarch64)", find_first(files, r"plume-.*\.aarch64\.rpm"))
    add("Linux", "Portable archive (`.tar.gz` x64)", find_first(files, r"plume-.*-linux-amd64\.tar\.gz"))
    add("Linux", "Portable archive (`.tar.gz` arm64)", find_first(files, r"plume-.*-linux-arm64\.tar\.gz"))

    if not rows:
        return ""
    return "\n".join([
        "### How to Download",
        "",
        "> Already using Plume? Update in-app from the top-right pill or **Settings › About** — no manual download needed.",
        "",
        "| OS | Architecture / Distro | File | Size |",
        "| :--- | :--- | :--- | ---: |",
        *rows,
    ])


def build_advanced_section(files: dict[str, Path], base_url: str) -> str:
    cli_items = [(n, files[n]) for n in sorted(files) if n.startswith("plume-plugin-")]
    has_sha = "SHA256SUMS" in files
    patch_count = sum(1 for n in files if n.endswith(".patch"))
    zst_count = sum(1 for n in files if n.endswith(".tar.zst"))
    manifest_count = sum(1 for n in files if n.startswith("update-") and n.endswith(".json"))

    if not (cli_items or has_sha or patch_count or zst_count or manifest_count):
        return ""

    lines = [
        "<details>",
        "<summary>⚙️ 自动更新文件、开发者 CLI 与校验和（普通用户无需手动下载）</summary>",
        "",
        "下方 Assets 列表中的以下文件仅供 Plume 应用内自动增量更新使用，**普通用户请勿手动下载**：",
        f"- `*.patch`（{patch_count} 个）：历史版本到本版本的二进制差分补丁。",
        f"- `*.tar.zst`（{zst_count} 个）：OTA 增量更新基线与全量回退包。",
        f"- `update-*.json`（{manifest_count} 个）：Ed25519 签名的更新清单。",
    ]
    if has_sha:
        lines.extend(["", f"- **SHA-256 校验和**：{link_for(base_url, 'SHA256SUMS')}（{fmt_mb(files['SHA256SUMS'])}）"])
    if cli_items:
        lines.extend(["", "**插件开发者 CLI（`plume-plugin`）**："])
        for name, path in cli_items:
            lines.append(f"- {link_for(base_url, name)}（{fmt_mb(path)}）")
    lines.extend(["", "</details>"])
    return "\n".join(lines)


def render(artifacts_dir: Path, repo: str, tag: str, raw_notes: str) -> str:
    files = {p.name: p for p in artifacts_dir.iterdir() if p.is_file()} if artifacts_dir.is_dir() else {}
    base_url = f"https://github.com/{repo}/releases/download/{tag}"
    zh_notes, en_notes = split_bilingual_notes(raw_notes)

    sections: list[str] = [
        "> [!TIP]\n> **已安装 Plume 的用户无需手动下载**，直接在应用右上角点击更新胶囊或前往「设置 › 关于」即可在线增量更新。",
    ]
    if zh_dl := build_zh_download_section(files, base_url):
        sections.append(zh_dl)
    if zh_notes:
        sections.append("## 📝 更新日志\n\n" + zh_notes)
    if en_notes or files:
        en_parts: list[str] = ["---", "", "## English"]
        if en_dl := build_en_download_section(files, base_url):
            en_parts.extend(["", en_dl])
        if en_notes:
            en_parts.extend(["", "### Release Notes", "", en_notes])
        sections.append("\n".join(en_parts))
    if adv := build_advanced_section(files, base_url):
        sections.append(adv)

    return "\n\n".join(s.strip() for s in sections if s.strip()) + "\n"


def main() -> None:
    parser = argparse.ArgumentParser(description="Render GitHub Release body Markdown.")
    parser.add_argument("--artifacts-dir", required=True)
    parser.add_argument("--repo", required=True)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--out", required=True)
    args = parser.parse_args()

    body = render(Path(args.artifacts_dir), args.repo.strip(), args.tag.strip(), os.environ.get("RELEASE_NOTES", ""))
    Path(args.out).write_text(body, encoding="utf-8")


if __name__ == "__main__":
    main()
