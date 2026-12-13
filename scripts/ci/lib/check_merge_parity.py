#!/usr/bin/env python3
"""协作合并对齐体检护栏（Merge Parity Gate）：
自动扫描待推送/工作区改动中的 4 类高危协作信号：
1. 既有 *_test.go 文件的删改行（防合并冲突时反改队友防回归测试）
2. 默认偏好与主题色板关键常量变更（preferences.go / palette.go）
3. 单次改动规模过大提醒（默认阈值 20 个生产文件，建议小步早推）
4. 与远端基准分支近期提交（默认最近 8 笔）的热改文件重叠提醒
"""

import argparse
import os
import re
import subprocess
import sys
from collections import defaultdict


DEFAULT_SENTINEL_FILES = {
    "internal/app/state/prefs/preferences.go",
    "internal/app/state/kit/layout.go",
    "internal/ui/tokens/theme/palette.go",
    "internal/app/shell/runtime_ui.go",
}

DEFAULT_SENTINEL_PATTERNS = re.compile(
    r"[Dd]efaultPreferences|[Pp]rojectSortMode|[Dd]iffWrapEnabled|[Tt]hinkingEffort|WindowTint|[Cc]ontentWideMaxWidth|Alpha\("
)


def run_git(repo: str, *args: str) -> tuple[int, str]:
    proc = subprocess.run(
        ["git", *args],
        cwd=repo,
        capture_output=True,
        text=True,
        check=False,
    )
    return proc.returncode, proc.stdout


def collect_diff(repo: str, base_ref: str) -> tuple[str, list[tuple[str, str]], str]:
    """收集相对 merge-base(base_ref, HEAD) 到当前工作区的完整变更文件与 unified diff。"""
    code, mb = run_git(repo, "merge-base", base_ref, "HEAD")
    compare_target = mb.strip() if code == 0 and mb.strip() else "HEAD"
    label = f"{base_ref}..working-tree" if compare_target != "HEAD" else "HEAD..working-tree"

    _, ns_out = run_git(repo, "diff", "--name-status", compare_target)
    files: list[tuple[str, str]] = []
    for line in ns_out.splitlines():
        if not line.strip():
            continue
        parts = line.split("\t")
        status = parts[0]
        path = parts[-1]
        files.append((status, path))

    _, untracked = run_git(repo, "ls-files", "--others", "--exclude-standard")
    for line in untracked.splitlines():
        if line.strip():
            files.append(("A", line.strip()))

    _, diff_text = run_git(repo, "diff", "-U0", compare_target)
    return label, files, diff_text


def parse_removed_lines_by_file(diff_text: str) -> dict[str, list[str]]:
    """提取每个被修改或整文件删除的文件中真实删除/改写的非空非注释代码行。"""
    removed: dict[str, list[str]] = defaultdict(list)
    cur_file = ""
    prev_old_file = ""
    for line in diff_text.splitlines():
        if line.startswith("--- a/"):
            prev_old_file = line[len("--- a/") :].strip()
            continue
        if line.startswith("--- "):
            prev_old_file = ""
            continue
        if line.startswith("+++ b/"):
            cur_file = line[len("+++ b/") :].strip()
            continue
        if line.startswith("+++ /dev/null"):
            cur_file = prev_old_file
            continue
        if line.startswith("@@ "):
            continue
        if cur_file and line.startswith("-") and not line.startswith("---"):
            body = line[1:].strip()
            if body and not body.startswith("//") and not body.startswith("/*") and not body.startswith("*"):
                removed[cur_file].append(body)
    return removed


def parse_changed_lines_for_file(diff_text: str, target: str) -> list[str]:
    """提取指定文件的 +/- 变更行用于默认值哨兵审查。"""
    out: list[str] = []
    cur_file = ""
    for line in diff_text.splitlines():
        if line.startswith("+++ b/"):
            cur_file = line[len("+++ b/") :].strip()
            continue
        if cur_file != target:
            continue
        if (line.startswith("+") and not line.startswith("+++")) or (
            line.startswith("-") and not line.startswith("---")
        ):
            out.append(line)
    return out


def collect_recent_remote_hotfiles(repo: str, base_ref: str, limit: int = 8) -> dict[str, list[str]]:
    """收集远端基准分支最近 N 笔提交改动过的文件，用于冲突热区提示。"""
    code, out = run_git(
        repo,
        "log",
        f"-n{limit}",
        "--pretty=format:COMMIT:%h %an | %s",
        "--name-only",
        base_ref,
    )
    if code != 0:
        return {}
    hot: dict[str, list[str]] = defaultdict(list)
    cur_commit = ""
    for line in out.splitlines():
        s = line.strip()
        if not s:
            continue
        if s.startswith("COMMIT:"):
            cur_commit = s[len("COMMIT:") :]
            continue
        if cur_commit and len(hot[s]) < 2:
            hot[s].append(cur_commit)
    return hot


def resolve_default_base(repo: str) -> str:
    env_base = os.environ.get("PLUME_PARITY_BASE", "").strip()
    if env_base:
        return env_base
    for candidate in ("origin/main", "origin/mygo", "origin/HEAD"):
        code, _ = run_git(repo, "rev-parse", "--verify", "--quiet", candidate)
        if code == 0:
            return candidate
    return "origin/main"


def main() -> int:
    parser = argparse.ArgumentParser(description="Plume 协作合并对齐体检护栏")
    parser.add_argument("repo", help="仓库根目录")
    parser.add_argument("--base", default=None)
    parser.add_argument("--strict", action="store_true", help="对既有测试删改直接返回非零阻断")
    parser.add_argument("--max-files", type=int, default=int(os.environ.get("PLUME_MAX_PR_FILES", "20")))
    args = parser.parse_args()
    if not args.base:
        args.base = resolve_default_base(args.repo)

    label, files, diff_text = collect_diff(args.repo, args.base)
    if not files:
        print(f"OK  check-merge-parity ({label}): 当前无待检改动。")
        return 0

    removed_by_file = parse_removed_lines_by_file(diff_text)
    prod_go_files = [p for _, p in files if p.endswith(".go") and not p.endswith("_test.go")]
    existing_test_edits = [
        (p, removed_by_file.get(p, []))
        for st, p in files
        if p.endswith("_test.go") and not st.startswith("A") and removed_by_file.get(p)
    ]

    warnings = 0
    blockers = 0

    print(f"==> Merge Parity 体检范围：{label}（总文件 {len(files)} 个，生产 Go 文件 {len(prod_go_files)} 个）")

    # 1. 既有测试删改保护
    if existing_test_edits:
        print("WARN [测试断言保护] 检测到对既有 *_test.go 文件原有代码行的删改（严禁为解决冲突而反改队友防回归测试）：")
        for path, lines in existing_test_edits:
            print(f"  - {path}（删改 {len(lines)} 行）")
            for sample in lines[:4]:
                print(f"      - {sample}")
            if len(lines) > 4:
                print(f"      ... 其余 {len(lines) - 4} 行省略")
        if args.strict and os.environ.get("PLUME_ALLOW_TEST_EDIT") != "1":
            blockers += 1
            print(
                "FAIL: --strict 模式下禁止未确认删改既有测试；请复核确认并非反改队友断言后，用 PLUME_ALLOW_TEST_EDIT=1 放行。",
                file=sys.stderr,
            )
        else:
            warnings += 1

    # 2. 默认偏好与主题色板哨兵
    sentinel_hits = []
    for _, path in files:
        if path in DEFAULT_SENTINEL_FILES:
            changed = parse_changed_lines_for_file(diff_text, path)
            matched = [ln for ln in changed if DEFAULT_SENTINEL_PATTERNS.search(ln)]
            if matched:
                sentinel_hits.append((path, matched))
    if sentinel_hits:
        warnings += 1
        print("WARN [默认偏好哨兵] 检测到存量默认值或主题关键配置变更，请确认未误覆写队友既定偏好：")
        for path, matched in sentinel_hits:
            print(f"  - {path}")
            for ln in matched[:6]:
                print(f"      {ln}")

    # 3. 变更规模护栏
    if len(prod_go_files) > args.max_files:
        warnings += 1
        print(
            f"WARN [规模提醒] 本次改动 {len(prod_go_files)} 个生产 Go 文件（建议阈值 <= {args.max_files}），"
            "建议拆分为更小里程碑尽早合并推送以降低冲突风险。"
        )

    # 4. 队友近期热改文件重叠检测
    hotfiles = collect_recent_remote_hotfiles(args.repo, args.base, limit=8)
    overlaps = [(p, hotfiles[p]) for _, p in files if p in hotfiles]
    if overlaps:
        print(f"INFO [热区对账] 以下 {len(overlaps)} 个文件也在 {args.base} 最近 8 笔提交中被改动，推送前请重点核对合并意图：")
        for path, commits in overlaps[:12]:
            print(f"  - {path}  <-- {'; '.join(commits)}")
        if len(overlaps) > 12:
            print(f"  ... 其余 {len(overlaps) - 12} 个文件省略")

    if blockers > 0:
        return 1

    if warnings == 0:
        print("OK  check-merge-parity: 零高危测试删改、零默认偏好冲突、变更规模健康。")
    else:
        print(f"OK  check-merge-parity: 体检完成（发现 {warnings} 类需人工留意的提醒，详见上方列表）。")
    return 0


if __name__ == "__main__":
    sys.exit(main())
