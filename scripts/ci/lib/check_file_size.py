#!/usr/bin/env python3
"""生产 Go 文件 650 行全仓零豁免硬红线门禁。"""

import os
import re
import sys

MAX_LINES = 650
SKIP_DIRS = {".git", ".mygo", "build", "node_modules", "vendor", ".agents", "testdata"}
RE_GENERATED = re.compile(r"^// Code generated .* DO NOT EDIT\.$")


def is_generated_go_file(path: str) -> bool:
    """按 Go 官方约定识别包声明前的标准代码生成头，避免把机器生成词表计入手写行数红线。"""
    with open(path, "r", encoding="utf-8", errors="ignore") as f:
        for line in f:
            stripped = line.rstrip("\r\n")
            if RE_GENERATED.match(stripped):
                return True
            if stripped.startswith("package "):
                return False
    return False


def raise_walk_error(error: OSError) -> None:
    raise error


def scan_prod_go_files(root: str) -> tuple[dict[str, int], list[str]]:
    result: dict[str, int] = {}
    skipped_generated: list[str] = []
    for dirpath, dirnames, filenames in os.walk(root, onerror=raise_walk_error):
        dirnames[:] = sorted(d for d in dirnames if d not in SKIP_DIRS)
        for name in sorted(filenames):
            if not name.endswith(".go") or name.endswith("_test.go"):
                continue
            full = os.path.join(dirpath, name)
            rel = os.path.relpath(full, root).replace(os.sep, "/")
            if is_generated_go_file(full):
                skipped_generated.append(rel)
                continue
            with open(full, "r", encoding="utf-8", errors="ignore") as f:
                result[rel] = sum(1 for _ in f)
    return result, skipped_generated


def main() -> int:
    if len(sys.argv) != 2:
        print("FAIL: 用法: check_file_size.py <repo-root>", file=sys.stderr)
        return 2

    root = sys.argv[1]
    try:
        files, skipped_generated = scan_prod_go_files(root)
    except OSError as error:
        print(f"FAIL: 扫描生产 Go 文件失败：{error}", file=sys.stderr)
        return 1
    if not files:
        print(f"FAIL: {root} 下未发现手写生产 Go 文件（拒绝空扫描误绿）", file=sys.stderr)
        return 1

    errors: list[str] = []
    for rel, lines in sorted(files.items()):
        if lines <= MAX_LINES:
            continue
        errors.append(
            f"{rel}: {lines} 行超过硬上限 {MAX_LINES} 行（禁止新增超限生产文件，请按单一职责拆分）"
        )

    if errors:
        for e in errors:
            print(f"FAIL: {e}", file=sys.stderr)
        print(
            f"check-file-size: 共发现 {len(errors)} 处违反单文件 ≤ {MAX_LINES} 行规范。",
            file=sys.stderr,
        )
        return 1

    gen_note = f"，跳过 {len(skipped_generated)} 个标准自动生成文件" if skipped_generated else ""
    print(
        f"OK  check-file-size: 已检查 {len(files)} 个手写生产 Go 文件{gen_note}（硬上限 {MAX_LINES} 行，全部 0 违规）。"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
