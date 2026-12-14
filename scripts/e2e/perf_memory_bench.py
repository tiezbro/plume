#!/usr/bin/env python3
"""Plume T10（三版本自动化帧工作耗时）与 T11（3×20 轮内存与资源回收 + 进程级 RSS/Private/FD）总控基准驱动。

设计契约（严格对齐《Plume内置插件原生界面恢复与声明式迁移技术实施方案》第 7.3 与 9.4 节）：
1. 三版本同机、同构建模式、同合成数据对照：行为基线（c9e681b7）、Plan 14 实施前基线（6dc16f93）与交付版（HEAD）；
2. 历史基线仅在 `/tmp/plume-bench-wt-*` 只读临时 `git worktree add --detach` 中执行，try/finally + atexit + 信号兜底强制清理，绝不污染主工作区；
3. 零干扰后台进程采集：复用 `scripts/e2e/bg_driver.py`（`PLUME_E2E_HIDDEN=1`、隔离 `PLUME_MYGO_HOME`、复用主仓预编译 `.dylib`），绝不抢鼠标、绝不抢焦点；
4. 缺数据严禁填 0：任何基线缺失对应场景或系统内存指标不可取得时统一记录 `null` 并附带 `baseline_note` / `error`；
5. 全部产物输出到 `--out` 指定的仓外目录（拒绝写入仓库内路径），并显式声明 `T10-M` 真实 120Hz 前台呈现须由真机前台人工签收。
"""

from __future__ import annotations

import argparse
import atexit
import json
import os
import platform
import secrets
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Optional

# 允许从仓库根或任意目录直接调用本脚本时正确导入同目录 bg_driver。
SCRIPT_DIR = Path(__file__).resolve().parent
REPO_ROOT = SCRIPT_DIR.parents[1]
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

from bg_driver import BackgroundPlumeSession  # noqa: E402

ALL_T10_SCENARIOS = [
    "scroll_1000_items",
    "terminal_high_freq_resize",
    "gallery_1000_thumbs_zoom",
    "toolcards_1000_single_update",
    "pr_diff_200_files_lazy",
    "subsession_streaming_update",
    "browser_url_edit_bg_nav",
    "preview_tweak_slider",
    "menu_panel_session_hot_disable",
]

HEAVY_T10_SCENARIOS = {
    "scroll_1000_items",
    "terminal_high_freq_resize",
    "gallery_1000_thumbs_zoom",
}

BUDGET_FRAME_MS = 8.33
MIN_T10_ROUNDS = 3
# 同口径旧版基线尾部劣化判定阈值：
# 1. HEAD P99 超出 8.33ms 预算且劣于基线 15% + 0.5ms 时判败；
# 2. HEAD P99 虽未超 8.33ms 但达到基线 2.0x + 2.0ms 以上时判败；
# 3. HEAD >8.33ms% 超出基线 1.0 个百分点时判败。
BASELINE_P99_BUDGET_RATIO = 1.15
BASELINE_P99_BUDGET_ABS_MS = 0.5
BASELINE_P99_UNDER_BUDGET_RATIO = 2.0
BASELINE_P99_UNDER_BUDGET_ABS_MS = 2.0
BASELINE_OVER_PCT_ABS_TOL = 1.0

T10M_DECLARATION = (
    "T10 自动化基准仅在无头/后台隔离环境采集主线程单帧 CPU/布局/绘制工作耗时与纯本地零同步 IPC；"
    "因 macOS PLUME_E2E_HIDDEN=1 隐藏窗会被系统限帧且非 ProMotion 显示器仅 60Hz，"
    "真实 120Hz 前台屏幕实际呈现帧率、GPU 耗时与连续掉帧率（T10-M）留待真机前台可视窗口人工签收，"
    "严禁拿隐藏窗限帧或无头单帧成绩替代 120fps 前台呈现结论。"
)

_ACTIVE_WORKTREES: dict[Path, Path] = {}


def _cleanup_worktree(repo_root: Path, wt_dir: Path) -> None:
    """尽最大努力安全移除临时 git worktree 并清理磁盘残留。"""
    try:
        subprocess.run(
            ["git", "worktree", "remove", "--force", str(wt_dir)],
            cwd=str(repo_root),
            capture_output=True,
            text=True,
            check=False,
        )
    except Exception:
        pass
    shutil.rmtree(wt_dir, ignore_errors=True)
    try:
        subprocess.run(
            ["git", "worktree", "prune"],
            cwd=str(repo_root),
            capture_output=True,
            text=True,
            check=False,
        )
    except Exception:
        pass
    _ACTIVE_WORKTREES.pop(wt_dir, None)


def _cleanup_all_worktrees() -> None:
    for wt_dir, repo_root in list(_ACTIVE_WORKTREES.items()):
        _cleanup_worktree(repo_root, wt_dir)


atexit.register(_cleanup_all_worktrees)


def _handle_signal(signum: int, _frame: Any) -> None:
    _cleanup_all_worktrees()
    sys.exit(128 + signum)


for _sig in (signal.SIGINT, signal.SIGTERM):
    try:
        signal.signal(_sig, _handle_signal)
    except Exception:
        pass


class TemporaryWorktree:
    """只读隔离临时 git worktree 上下文管理器，退出时强制移除并 prune。"""

    def __init__(self, repo_root: Path, commit: str) -> None:
        self.repo_root = repo_root.resolve()
        self.commit = commit.strip()
        self.resolved_sha = ""
        self.path: Optional[Path] = None

    def __enter__(self) -> "TemporaryWorktree":
        rev = subprocess.run(
            ["git", "rev-parse", "--verify", f"{self.commit}^{{commit}}"],
            cwd=str(self.repo_root),
            capture_output=True,
            text=True,
            check=False,
        )
        if rev.returncode != 0:
            raise RuntimeError(f"无法解析基线提交 {self.commit}: {rev.stderr.strip()}")
        self.resolved_sha = rev.stdout.strip()
        short = self.resolved_sha[:8]
        token = secrets.token_hex(4)
        wt_dir = Path("/tmp") / f"plume-bench-wt-{short}-{token}"
        add = subprocess.run(
            ["git", "worktree", "add", "--detach", str(wt_dir), self.resolved_sha],
            cwd=str(self.repo_root),
            capture_output=True,
            text=True,
            check=False,
        )
        if add.returncode != 0:
            shutil.rmtree(wt_dir, ignore_errors=True)
            raise RuntimeError(f"创建临时 worktree 失败 ({self.commit}): {add.stderr.strip()}")
        self.path = wt_dir
        _ACTIVE_WORKTREES[wt_dir] = self.repo_root
        return self

    def __exit__(self, _exc_type: Any, _exc: Any, _tb: Any) -> None:
        if self.path is not None:
            _cleanup_worktree(self.repo_root, self.path)
            self.path = None


def _ensure_outside_repo(out_dir: Path, repo_root: Path) -> Path:
    resolved_out = out_dir.expanduser().resolve()
    resolved_repo = repo_root.resolve()
    try:
        resolved_out.relative_to(resolved_repo)
    except ValueError:
        return resolved_out
    raise SystemExit(
        f"ERROR: --out 必须指向仓库外的证据目录，禁止写入仓库内部路径: {resolved_out}"
    )


def _run_cmd_text(cmd: list[str], cwd: Optional[Path] = None, timeout: float = 15.0) -> tuple[int, str, str]:
    try:
        proc = subprocess.run(
            cmd,
            cwd=str(cwd) if cwd else None,
            capture_output=True,
            text=True,
            timeout=timeout,
            check=False,
        )
        return proc.returncode, proc.stdout.strip(), proc.stderr.strip()
    except Exception as exc:
        return -1, "", str(exc)


def collect_machine_meta(repo_root: Path, mode: str, quick: bool, baselines: list[str]) -> dict[str, Any]:
    """采集同机可比环境元信息（遵循 benchmark-checklist：记录机型、核数、负载、Go/MyGo 版本与构建口径）。"""
    _, go_ver, _ = _run_cmd_text(["go", "version"])
    _, uptime_out, _ = _run_cmd_text(["uptime"])
    _, head_sha, _ = _run_cmd_text(["git", "rev-parse", "HEAD"], cwd=repo_root)
    _, head_short, _ = _run_cmd_text(["git", "rev-parse", "--short", "HEAD"], cwd=repo_root)
    _, chip_model, _ = _run_cmd_text(["sysctl", "-n", "machdep.cpu.brand_string"])
    _, mem_bytes_raw, _ = _run_cmd_text(["sysctl", "-n", "hw.memsize"])
    mem_bytes = int(mem_bytes_raw) if mem_bytes_raw.isdigit() else None

    mygo_version = None
    go_mod = repo_root / "go.mod"
    if go_mod.is_file():
        for line in go_mod.read_text(encoding="utf-8", errors="replace").splitlines():
            stripped = line.strip()
            if stripped.startswith("github.com/egoist/mygo "):
                parts = stripped.split()
                if len(parts) >= 2:
                    mygo_version = parts[1]
                    break

    return {
        "generated_at": datetime.now(timezone.utc).isoformat(),
        "mode": mode,
        "quick_mode": quick,
        "baselines_requested": baselines,
        "head_commit": head_sha,
        "head_short": head_short,
        "os": platform.platform(),
        "machine": platform.machine(),
        "cpu_model": chip_model or None,
        "cpu_count": os.cpu_count(),
        "memory_bytes": mem_bytes,
        "uptime": uptime_out or None,
        "go_version": go_ver or None,
        "mygo_version": mygo_version,
        "build_profile": {
            "go_work": "off",
            "go_test_flags": ["-trimpath=false", "-count=1"],
            "e2e_tags": "e2e",
            "e2e_hidden": True,
            "viewport_logical": "1440x900 (T10 shell) / 1280x820 (PR/Gallery) / 720x760 (Browser/Preview)",
        },
        "t10m_manual_signoff": {
            "status": "pending_manual_120hz_foreground_signoff",
            "required": True,
            "declaration": T10M_DECLARATION,
        },
    }


def _collect_process_tree_pids(root_pid: int) -> list[dict[str, Any]]:
    """通过 ps 读取进程表并返回以 root_pid 为根的全部活跃进程树节点。"""
    rc, out, _ = _run_cmd_text(["ps", "-axo", "pid=,ppid=,rss=,vsz=,comm=,args="], timeout=10.0)
    if rc != 0 or not out:
        return []
    rows: list[dict[str, Any]] = []
    children_map: dict[int, list[dict[str, Any]]] = {}
    by_pid: dict[int, dict[str, Any]] = {}
    for line in out.splitlines():
        parts = line.strip().split(None, 5)
        if len(parts) < 5:
            continue
        try:
            pid = int(parts[0])
            ppid = int(parts[1])
            rss_kib = int(parts[2])
            vsz_kib = int(parts[3])
        except ValueError:
            continue
        comm = parts[4]
        args = parts[5] if len(parts) > 5 else comm
        item = {
            "pid": pid,
            "ppid": ppid,
            "rss_bytes": rss_kib * 1024,
            "vsz_bytes": vsz_kib * 1024,
            "comm": comm,
            "args": args,
        }
        by_pid[pid] = item
        children_map.setdefault(ppid, []).append(item)

    if root_pid not in by_pid:
        return []
    stack = [root_pid]
    seen: set[int] = set()
    while stack:
        cur = stack.pop(0)
        if cur in seen:
            continue
        seen.add(cur)
        node = by_pid.get(cur)
        if node is not None:
            rows.append(node)
        for ch in children_map.get(cur, []):
            stack.append(ch["pid"])
    return rows


def _classify_process(node: dict[str, Any], root_pid: int) -> str:
    if node["pid"] == root_pid:
        return "host"
    text = f"{node.get('comm', '')} {node.get('args', '')}".lower()
    if any(tok in text for tok in ("webkit", "webcontent", "com.apple.webkit", "safari")):
        return "web_content"
    return "plugin_child"


def _sample_lsof_fd_count(pid: int) -> tuple[Optional[int], Optional[str]]:
    rc, out, err = _run_cmd_text(["lsof", "-n", "-P", "-p", str(pid)], timeout=10.0)
    if rc != 0:
        return None, err or f"lsof exited {rc}"
    lines = [ln for ln in out.splitlines() if ln.strip()]
    if len(lines) <= 1:
        return None, "lsof returned no file descriptor rows"
    # 第一行为表头，仅计入真实文件描述符（排除纯 mmap txt 映射行，单独按 FD 列判断数字或 cwd/rtd/pipe/sock）。
    fd_count = 0
    for ln in lines[1:]:
        cols = ln.split()
        if len(cols) < 4:
            continue
        fd_col = cols[3]
        if fd_col and (fd_col[0].isdigit() or fd_col in ("cwd", "rtd", "kqueue")):
            fd_count += 1
    return fd_count, None


def _sample_macos_footprint(pid: int) -> dict[str, Any]:
    """通过 macOS `footprint -j` 采集单个进程的 Physical Footprint、Dirty/Private 与共享内存口径。"""
    if shutil.which("footprint") is None:
        return {
            "physical_footprint_bytes": None,
            "private_dirty_bytes": None,
            "shared_clean_bytes": None,
            "shared_dirty_bytes": None,
            "compressed_bytes": None,
            "error": "footprint binary not available on this platform",
        }
    tmp_fd, tmp_path_str = tempfile.mkstemp(prefix="plume-fp-", suffix=".json", dir="/tmp")
    os.close(tmp_fd)
    tmp_path = Path(tmp_path_str)
    try:
        rc, _, err = _run_cmd_text(
            ["footprint", "-f", "bytes", "-j", str(tmp_path), "-p", str(pid)],
            timeout=15.0,
        )
        if rc != 0 or not tmp_path.is_file() or tmp_path.stat().st_size == 0:
            return {
                "physical_footprint_bytes": None,
                "private_dirty_bytes": None,
                "shared_clean_bytes": None,
                "shared_dirty_bytes": None,
                "compressed_bytes": None,
                "error": err or f"footprint failed with exit code {rc}",
            }
        data = json.loads(tmp_path.read_text(encoding="utf-8", errors="replace"))
        procs = data.get("processes") or []
        target = None
        for p in procs:
            if int(p.get("pid", -1)) == pid:
                target = p
                break
        if target is None and procs:
            target = procs[0]
        if not isinstance(target, dict):
            return {
                "physical_footprint_bytes": None,
                "private_dirty_bytes": None,
                "shared_clean_bytes": None,
                "shared_dirty_bytes": None,
                "compressed_bytes": None,
                "error": "footprint json missing process entry",
            }
        footprint_val = target.get("footprint")
        dirty_total = 0
        shared_clean = 0
        shared_dirty = 0
        compressed = 0
        has_cat = False
        cats = target.get("categories") or {}
        if isinstance(cats, dict):
            for cat in cats.values():
                if not isinstance(cat, dict):
                    continue
                has_cat = True
                dirty_total += int(cat.get("dirty") or 0)
                shared_clean += int(cat.get("clean") or 0)
                shared_dirty += int(cat.get("reclaimable") or 0)
                compressed += int(cat.get("swapped") or 0)
        return {
            "physical_footprint_bytes": int(footprint_val) if footprint_val is not None else None,
            "private_dirty_bytes": dirty_total if has_cat else None,
            "shared_clean_bytes": shared_clean if has_cat else None,
            "shared_dirty_bytes": shared_dirty if has_cat else None,
            "compressed_bytes": compressed if has_cat else None,
            "error": None,
        }
    except Exception as exc:
        return {
            "physical_footprint_bytes": None,
            "private_dirty_bytes": None,
            "shared_clean_bytes": None,
            "shared_dirty_bytes": None,
            "compressed_bytes": None,
            "error": str(exc),
        }
    finally:
        tmp_path.unlink(missing_ok=True)


def sample_process_tree_memory(root_pid: int, phase_label: str) -> dict[str, Any]:
    """按宿主 / 外置插件子进程 / WebKit 网页内容进程分组采集 RSS、Footprint/Private、共享去重与 FD。"""
    nodes = _collect_process_tree_pids(root_pid)
    groups: dict[str, list[dict[str, Any]]] = {
        "host": [],
        "plugin_child": [],
        "web_content": [],
    }
    for n in nodes:
        role = _classify_process(n, root_pid)
        fp = _sample_macos_footprint(n["pid"])
        fd_count, fd_err = _sample_lsof_fd_count(n["pid"])
        groups[role].append(
            {
                "pid": n["pid"],
                "ppid": n["ppid"],
                "comm": n["comm"],
                "rss_bytes": n["rss_bytes"],
                "vsz_bytes": n["vsz_bytes"],
                "physical_footprint_bytes": fp["physical_footprint_bytes"],
                "private_dirty_bytes": fp["private_dirty_bytes"],
                "shared_clean_bytes": fp["shared_clean_bytes"],
                "shared_dirty_bytes": fp["shared_dirty_bytes"],
                "compressed_bytes": fp["compressed_bytes"],
                "footprint_error": fp["error"],
                "fd_count": fd_count,
                "fd_error": fd_err,
            }
        )

    def summarize_group(items: list[dict[str, Any]], empty_note: str) -> dict[str, Any]:
        if not items:
            # 缺进程时不伪造 0 字节，统一以 null 表达无对应活跃进程并说明原因。
            return {
                "process_count": 0,
                "rss_bytes": None,
                "physical_footprint_bytes": None,
                "private_dirty_bytes": None,
                "shared_clean_bytes": None,
                "fd_count": None,
                "note": empty_note,
                "processes": [],
            }
        rss_sum = sum(int(x["rss_bytes"]) for x in items if x["rss_bytes"] is not None)
        fp_vals = [int(x["physical_footprint_bytes"]) for x in items if x["physical_footprint_bytes"] is not None]
        priv_vals = [int(x["private_dirty_bytes"]) for x in items if x["private_dirty_bytes"] is not None]
        shared_vals = [int(x["shared_clean_bytes"]) for x in items if x["shared_clean_bytes"] is not None]
        fd_vals = [int(x["fd_count"]) for x in items if x["fd_count"] is not None]
        return {
            "process_count": len(items),
            "rss_bytes": rss_sum,
            "physical_footprint_bytes": sum(fp_vals) if len(fp_vals) == len(items) else None,
            "private_dirty_bytes": sum(priv_vals) if len(priv_vals) == len(items) else None,
            "shared_clean_bytes": sum(shared_vals) if len(shared_vals) == len(items) else None,
            "fd_count": sum(fd_vals) if len(fd_vals) == len(items) else None,
            "note": None,
            "processes": items,
        }

    host_sum = summarize_group(groups["host"], "host process exited before sampling")
    plugin_sum = summarize_group(
        groups["plugin_child"],
        "内置纯契约插件运行于进程内 InMemoryTransport，未派生常驻外置测试子进程",
    )
    web_sum = summarize_group(
        groups["web_content"],
        "当前采样窗口未拉起独立 WKWebView 网页内容子进程（内置插件界面零 WebView）",
    )

    # 共享内存去重口径单列：RSS 包含多进程重复计入的共享动态库与页缓存，Footprint 仅计进程独占物理足迹。
    rss_raw_total = sum(
        v for v in (host_sum["rss_bytes"], plugin_sum["rss_bytes"], web_sum["rss_bytes"]) if v is not None
    )
    fp_parts = [
        v
        for v in (
            host_sum["physical_footprint_bytes"],
            plugin_sum["physical_footprint_bytes"],
            web_sum["physical_footprint_bytes"],
        )
        if v is not None
    ]
    shared_clean_parts = [
        v
        for v in (
            host_sum["shared_clean_bytes"],
            plugin_sum["shared_clean_bytes"],
            web_sum["shared_clean_bytes"],
        )
        if v is not None
    ]

    return {
        "phase": phase_label,
        "sampled_at": datetime.now(timezone.utc).isoformat(),
        "host": host_sum,
        "plugin_child": plugin_sum,
        "web_content": web_sum,
        "shared_memory_dedup": {
            "rss_sum_including_shared_bytes": rss_raw_total if nodes else None,
            "unique_physical_footprint_sum_bytes": sum(fp_parts) if fp_parts else None,
            "shared_clean_observed_bytes": sum(shared_clean_parts) if shared_clean_parts else None,
            "methodology": (
                "RSS（ps -o rss）含共享框架/动态库重复计数；macOS footprint Physical Footprint 仅计独占脏页与压缩页，"
                "作为可取得私有内存与共享内存去重对照口径单列。"
            ),
        },
        "gpu_texture_note": (
            "隐藏窗后台进程不附带 Metal Instruments 纹理计数探针；GPU 纹理与 120Hz 呈现耗时归属 T10-M 真机前台签收。"
        ),
    }


def run_e2e_process_memory_probe(work_repo: Path, version_label: str, quick: bool) -> dict[str, Any]:
    """拉起隔离 `-tags=e2e` 后台隐藏进程，执行一致交互轨迹并采集宿主/插件/网页进程 RSS、Private 与 FD。"""
    t0 = time.monotonic()
    result: dict[str, Any] = {
        "version": version_label,
        "status": "ok",
        "error": None,
        "phases": {},
        "interaction_summary": {},
    }
    try:
        with BackgroundPlumeSession(
            work_repo,
            hidden=True,
            keep_tmp=False,
            ready_timeout=30.0,
        ) as sess:
            assert sess.proc is not None and sess.client is not None
            pid = sess.proc.pid
            cli = sess.client
            wid = sess.window_id

            cli.idle(timeout_ms=2500, window=wid)
            result["phases"]["after_boot_idle"] = sample_process_tree_memory(pid, "after_boot_idle")

            # 执行一致的基础桌面交互轨迹：采集控件树、模拟滚动与窗口空闲收敛（零抢鼠标、零抢焦点）。
            nodes = cli.tree(wid).get("nodes") or []
            wheel_steps = 8 if quick else 30
            cli.wheel(200.0, 360.0, -48.0, steps=wheel_steps, step_delay=0.01, window=wid)
            cli.wheel(200.0, 360.0, 48.0, steps=wheel_steps, step_delay=0.01, window=wid)
            cli.idle(timeout_ms=2500, window=wid)
            result["interaction_summary"] = {
                "window_id": wid,
                "a11y_node_count": len(nodes),
                "wheel_steps_each_dir": wheel_steps,
            }
            result["phases"]["after_interaction_settle"] = sample_process_tree_memory(
                pid, "after_interaction_settle"
            )
    except Exception as exc:
        result["status"] = "error"
        result["error"] = str(exc)
    result["elapsed_ms"] = round((time.monotonic() - t0) * 1000.0, 2)
    return result


# 历史基线（c9e681b7 / 6dc16f93）同口径无业务入侵 Go 帧耗时与回收探针模板（仅写入临时 /tmp worktree）。
_BASELINE_GO_PROBE_TEMPLATE = r"""// z_perf_baseline_probe_test.go 是 perf_memory_bench.py 在只读临时 worktree 中生成的同口径性能与内存探针。
package shell

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/ui/atoms/layout"
__DIFFSTREAM_IMPORT__	"plume/internal/ui/tokens/theme"
)

const (
	baseBudgetFrameMS       = 8.33
	baseMaxStoredSamples    = 200_000
	baseHeavyBaseDuration   = 30 * time.Second
	baseRegularBaseDuration = 6 * time.Second
)

type baseSlowFrame struct {
	FrameIndex int     `json:"frame_index"`
	Phase      string  `json:"phase"`
	WorkMS     float64 `json:"work_ms"`
}

type baseRoundMetrics struct {
	Round               int             `json:"round"`
	Frames              int             `json:"frames"`
	SampledFrames       int             `json:"sampled_frames"`
	DurationMS          float64         `json:"duration_ms"`
	IdleBaselineP50MS   float64         `json:"idle_baseline_p50_ms"`
	IdleBaselineP95MS   float64         `json:"idle_baseline_p95_ms"`
	P50MS               float64         `json:"p50_ms"`
	P95MS               float64         `json:"p95_ms"`
	P99MS               float64         `json:"p99_ms"`
	MaxMS               float64         `json:"max_ms"`
	Over833Count        int             `json:"over_8_33ms_count"`
	Over833Pct          float64         `json:"over_8_33ms_pct"`
	SlowestFrames       []baseSlowFrame `json:"slowest_frames"`
	InputToVisibleP95MS float64         `json:"input_to_visible_p95_ms"`
	RPCCalls            int64           `json:"rpc_calls"`
	RPCBytes            int64           `json:"rpc_bytes"`
	LocalSyncIPCCount   int64           `json:"local_sync_ipc_count"`
	BudgetPass          bool            `json:"budget_pass"`
	BaselineNote        string          `json:"baseline_note,omitempty"`
}

type baseScenarioReport struct {
	Scenario         string             `json:"scenario"`
	Category         string             `json:"category"`
	FullMode         bool               `json:"full_mode"`
	TargetDurationMS float64            `json:"target_duration_ms"`
	MinFrames        int                `json:"min_frames"`
	Rounds           []baseRoundMetrics `json:"rounds"`
	MedianP50MS      *float64           `json:"median_p50_ms"`
	MedianP95MS      *float64           `json:"median_p95_ms"`
	MedianP99MS      *float64           `json:"median_p99_ms"`
	WorstMaxMS       *float64           `json:"worst_max_ms"`
	WorstOver833Pct  *float64           `json:"worst_over_8_33ms_pct"`
	TotalLocalSync   *int64             `json:"total_local_sync_ipc_count"`
	AllRoundsPass    *bool              `json:"all_rounds_pass"`
	BaselineNote     string             `json:"baseline_note,omitempty"`
}

type baseT10Output struct {
	Version      string               `json:"version"`
	GeneratedAt  string               `json:"generated_at"`
	GoVersion    string               `json:"go_version"`
	FullMode     bool                 `json:"full_mode"`
	Scale        float64              `json:"duration_scale"`
	BudgetMS     float64              `json:"budget_frame_ms"`
	Scenarios    []baseScenarioReport `json:"scenarios"`
}

type baseT11Sample struct {
	Label            string `json:"label"`
	Group            int    `json:"group"`
	CumulativeRounds int    `json:"cumulative_rounds"`
	HeapAllocBytes   uint64 `json:"heap_alloc_bytes"`
	HeapInuseBytes   uint64 `json:"heap_inuse_bytes"`
	HeapObjects      uint64 `json:"heap_objects"`
	TotalAllocDelta  uint64 `json:"total_alloc_delta"`
	NumGC            uint32 `json:"num_gc"`
	Goroutines       int    `json:"goroutines"`
	FDCount          *int   `json:"fd_count"`
}

type baseT11Output struct {
	Version              string          `json:"version"`
	GeneratedAt          string          `json:"generated_at"`
	FullMode             bool            `json:"full_mode"`
	Groups               int             `json:"groups"`
	RoundsPerGroup       int             `json:"rounds_per_group"`
	IdleFluctuationBytes uint64          `json:"idle_fluctuation_bytes"`
	Baseline             baseT11Sample   `json:"baseline"`
	GroupSamples         []baseT11Sample `json:"group_samples"`
	BaselineNote         string          `json:"baseline_note"`
}

type basePTYConn struct {
	chunks    chan []byte
	closed    atomic.Bool
	closeCh   chan struct{}
	remainder []byte
}

func newBasePTYConn() *basePTYConn {
	return &basePTYConn{chunks: make(chan []byte, 256), closeCh: make(chan struct{})}
}

func (p *basePTYConn) feed(data []byte) {
	if p.closed.Load() || len(data) == 0 {
		return
	}
	cp := append([]byte(nil), data...)
	select {
	case p.chunks <- cp:
	default:
		select {
		case <-p.chunks:
		default:
		}
		select {
		case p.chunks <- cp:
		default:
		}
	}
}

func (p *basePTYConn) Read(dst []byte) (int, error) {
	if len(p.remainder) > 0 {
		n := copy(dst, p.remainder)
		p.remainder = p.remainder[n:]
		return n, nil
	}
	select {
	case <-p.closeCh:
		return 0, io.EOF
	case chunk := <-p.chunks:
		n := copy(dst, chunk)
		if n < len(chunk) {
			p.remainder = chunk[n:]
		}
		return n, nil
	}
}

func (p *basePTYConn) Write(src []byte) (int, error) { return len(src), nil }
func (p *basePTYConn) Resize(_, _ int) error         { return nil }
func (p *basePTYConn) Close() error {
	if p.closed.CompareAndSwap(false, true) {
		close(p.closeCh)
	}
	return nil
}

func baseRoundMS(v float64) float64 { return math.Round(v*1000) / 1000 }

func basePct(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	pos := q * float64(len(sorted)-1)
	lo, hi := int(math.Floor(pos)), int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	return sorted[lo] + (sorted[hi]-sorted[lo])*(pos-float64(lo))
}

func baseCountFDs() *int {
	for _, dir := range []string{"/dev/fd", "/proc/self/fd"} {
		entries, err := os.ReadDir(dir)
		if err == nil {
			n := max(0, len(entries)-1)
			return &n
		}
	}
	return nil
}

func baseMakePNG(w, h int, c color.RGBA) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{R: uint8((int(c.R) + x*3) & 0xFF), G: uint8((int(c.G) + y*5) & 0xFF), B: c.B, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func baseWriteJSON(t *testing.T, outDir, name string, v any) {
	t.Helper()
	if strings.TrimSpace(outDir) == "" {
		return
	}
	_ = os.MkdirAll(outDir, 0o755)
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	if err := os.WriteFile(filepath.Join(outDir, name), append(raw, '\n'), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func baseRunScenario(
	name, category string, heavy bool, scale float64, note string,
	warmup func(int), idle func(), step func(int) (string, bool),
) baseScenarioReport {
	rounds := 3
	warmupN := 24
	idleN := 60
	var targetDur time.Duration
	minFrames := 600
	if heavy {
		targetDur = time.Duration(float64(baseHeavyBaseDuration) * scale)
		minFrames = max(600, int(math.Round(1800*scale)))
	} else {
		targetDur = time.Duration(float64(baseRegularBaseDuration) * scale)
		minFrames = max(600, int(math.Round(600*scale)))
	}
	if scale < 1.0 {
		minFrames = max(60, int(math.Round(600*scale)))
		warmupN = 8
		idleN = 16
	}
	if warmup != nil {
		warmup(warmupN)
	}
	idleSamples := make([]float64, 0, idleN)
	for range idleN {
		t0 := time.Now()
		idle()
		idleSamples = append(idleSamples, float64(time.Since(t0).Nanoseconds())/1e6)
	}
	slices.Sort(idleSamples)
	idleP50 := basePct(idleSamples, 0.50)
	idleP95 := basePct(idleSamples, 0.95)

	rep := baseScenarioReport{
		Scenario:         name,
		Category:         category,
		FullMode:         true,
		TargetDurationMS: baseRoundMS(float64(targetDur.Nanoseconds()) / 1e6),
		MinFrames:        minFrames,
		Rounds:           make([]baseRoundMetrics, 0, rounds),
		BaselineNote:     note,
	}
	var p50s, p95s, p99s []float64
	var worstMax, worstOver float64
	allPass := true
	for r := 1; r <= rounds; r++ {
		samples := make([]float64, 0, min(minFrames, baseMaxStoredSamples))
		visSamples := make([]float64, 0, min(minFrames, baseMaxStoredSamples))
		slowest := make([]baseSlowFrame, 0, 6)
		totalFrames := 0
		visFrames := 0
		over833 := 0
		maxMS := 0.0
		rng := uint64(0x9e3779b97f4a7c15)
		start := time.Now()
		for idx := 0; ; idx++ {
			t0 := time.Now()
			phase, hasInput := step(idx)
			ms := float64(time.Since(t0).Nanoseconds()) / 1e6
			totalFrames++
			if ms > baseBudgetFrameMS {
				over833++
			}
			if ms > maxMS {
				maxMS = ms
			}
			if len(samples) < baseMaxStoredSamples {
				samples = append(samples, ms)
			} else {
				rng += 0x9e3779b97f4a7c15
				z := (rng ^ (rng >> 30)) * 0xbf58476d1ce4e5b9
				z = (z ^ (z >> 27)) * 0x94d049bb133111eb
				slot := int((z ^ (z >> 31)) % uint64(totalFrames))
				if slot < baseMaxStoredSamples {
					samples[slot] = ms
				}
			}
			if hasInput {
				visFrames++
				if len(visSamples) < baseMaxStoredSamples {
					visSamples = append(visSamples, ms)
				} else {
					rng += 0x9e3779b97f4a7c15
					z := (rng ^ (rng >> 30)) * 0xbf58476d1ce4e5b9
					z = (z ^ (z >> 27)) * 0x94d049bb133111eb
					slot := int((z ^ (z >> 31)) % uint64(visFrames))
					if slot < baseMaxStoredSamples {
						visSamples[slot] = ms
					}
				}
			}
			if len(slowest) < 5 || ms > slowest[len(slowest)-1].WorkMS {
				slowest = append(slowest, baseSlowFrame{FrameIndex: idx, Phase: phase, WorkMS: baseRoundMS(ms)})
				slices.SortFunc(slowest, func(a, b baseSlowFrame) int {
					if a.WorkMS > b.WorkMS {
						return -1
					}
					if a.WorkMS < b.WorkMS {
						return 1
					}
					return a.FrameIndex - b.FrameIndex
				})
				if len(slowest) > 5 {
					slowest = slowest[:5]
				}
			}
			if totalFrames >= minFrames && time.Since(start) >= targetDur {
				break
			}
		}
		elapsed := time.Since(start)
		slices.Sort(samples)
		slices.Sort(visSamples)
		p50 := baseRoundMS(basePct(samples, 0.50))
		p95 := baseRoundMS(basePct(samples, 0.95))
		p99 := baseRoundMS(basePct(samples, 0.99))
		visP95 := baseRoundMS(basePct(visSamples, 0.95))
		overPct := 0.0
		if totalFrames > 0 {
			overPct = math.Round((float64(over833)/float64(totalFrames))*10000) / 100
		}
		pass := p95 <= baseBudgetFrameMS
		if !pass {
			allPass = false
		}
		rep.Rounds = append(rep.Rounds, baseRoundMetrics{
			Round:               r,
			Frames:              totalFrames,
			SampledFrames:       len(samples),
			DurationMS:          baseRoundMS(float64(elapsed.Nanoseconds()) / 1e6),
			IdleBaselineP50MS:   baseRoundMS(idleP50),
			IdleBaselineP95MS:   baseRoundMS(idleP95),
			P50MS:               p50,
			P95MS:               p95,
			P99MS:               p99,
			MaxMS:               baseRoundMS(maxMS),
			Over833Count:        over833,
			Over833Pct:          overPct,
			SlowestFrames:       slowest,
			InputToVisibleP95MS: visP95,
			BudgetPass:          pass,
			BaselineNote:        note,
		})
		p50s = append(p50s, p50)
		p95s = append(p95s, p95)
		p99s = append(p99s, p99)
		if maxMS > worstMax {
			worstMax = maxMS
		}
		if overPct > worstOver {
			worstOver = overPct
		}
	}
	slices.Sort(p50s)
	slices.Sort(p95s)
	slices.Sort(p99s)
	mp50 := baseRoundMS(basePct(p50s, 0.50))
	mp95 := baseRoundMS(basePct(p95s, 0.50))
	mp99 := baseRoundMS(basePct(p99s, 0.50))
	wMax := baseRoundMS(worstMax)
	wOver := worstOver
	zeroSync := int64(0)
	rep.MedianP50MS = &mp50
	rep.MedianP95MS = &mp95
	rep.MedianP99MS = &mp99
	rep.WorstMaxMS = &wMax
	rep.WorstOver833Pct = &wOver
	rep.TotalLocalSync = &zeroSync
	rep.AllRoundsPass = &allPass
	return rep
}

func baseMissingScenario(name, category, reason string) baseScenarioReport {
	return baseScenarioReport{
		Scenario:     name,
		Category:     category,
		FullMode:     true,
		Rounds:       nil,
		BaselineNote: reason,
	}
}

func TestPerfBaselineProbeT10(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("PLUME_PERF_OUT"))
	ver := strings.TrimSpace(os.Getenv("PLUME_PERF_VERSION"))
	if ver == "" {
		ver = "baseline"
	}
	scale := 1.0
	if raw := strings.TrimSpace(os.Getenv("PLUME_PERF_DURATION_SCALE")); raw != "" {
		if parsed, err := strconv.ParseFloat(raw, 64); err == nil && parsed > 0 {
			scale = parsed
		}
	}
	filter := map[string]bool{}
	if raw := strings.TrimSpace(os.Getenv("PLUME_PERF_SCENARIOS")); raw != "" {
		for _, p := range strings.Split(raw, ",") {
			if n := strings.TrimSpace(p); n != "" {
				filter[n] = true
			}
		}
	}
	want := func(name string) bool { return len(filter) == 0 || filter[name] }

	out := baseT10Output{
		Version:     ver,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		GoVersion:   runtime.Version(),
		FullMode:    true,
		Scale:       scale,
		BudgetMS:    baseBudgetFrameMS,
	}

	if want("scroll_1000_items") {
		h := newHarness(t)
		h.app.setGateway(testGateway)
		h.app.SidebarOpen = true
		h.tester.Resize(1440, 900)
		now := time.Now().UnixMilli()
		sums := make([]session.Summary, 1000)
		for i := range sums {
			sums[i] = session.Summary{ID: fmt.Sprintf("b-sess-%04d", i), Title: fmt.Sprintf("基线会话 #%04d", i), MessageCount: 3, UpdatedAt: now - int64(i)*60_000}
		}
		h.app.Sessions = sums
		h.app.CurrentID = sums[0].ID
		h.app.Views[sums[0].ID] = &state.SessionView{Id: sums[0].ID}
		h.app.Signals.Notify(kit.DomainSidebar, kit.DomainChat)
		h.settle()
		pt := ui.Point{X: 130, Y: 420}
		out.Scenarios = append(out.Scenarios, baseRunScenario(
			"scroll_1000_items", "heavy_30s", true, scale,
			fmt.Sprintf("基线 %s 侧栏 1,000 条真实会话连续滚轮滚动", ver),
			func(n int) { for range n { h.tester.Frame() } },
			func() { h.tester.Frame() },
			func(idx int) (string, bool) {
				if idx%5 == 4 {
					h.tester.Frame()
					return "sidebar_scroll_coast_frame", false
				}
				dy := float32(48)
				if (idx/120)%2 == 1 {
					dy = -48
				}
				h.tester.Wheel(pt, 0, dy, true, 0)
				return "sidebar_wheel_scroll", true
			},
		))
	}

	if want("terminal_high_freq_resize") {
		pty := newBasePTYConn()
		defer pty.Close()
		term, err := terminal.New(terminal.Options{Conn: pty, ShellIntegration: false, Theme: &terminal.Theme{}, DarkTheme: &terminal.Theme{}})
		if err != nil {
			out.Scenarios = append(out.Scenarios, baseMissingScenario("terminal_high_freq_resize", "heavy_30s", fmt.Sprintf("基线 %s terminal.New 失败: %v", ver, err)))
		} else {
			defer term.Close()
			pal := theme.Compute(true, theme.AccentBlue, 0.5)
			pal.Reduced = true
			palSig := ui.NewSignal(pal)
			tt := ui.NewTester(func() {
				theme.Bind(palSig)
				terminal.View(term).Key("base-term").Style(s.Width(s.Fill), s.Height(s.Fill))
			}, 1440, 900)
			defer tt.Close()
			tt.Frame()
			sizes := [][2]float32{{1440, 900}, {1280, 820}, {1120, 740}, {1360, 860}}
			out.Scenarios = append(out.Scenarios, baseRunScenario(
				"terminal_high_freq_resize", "heavy_30s", true, scale,
				fmt.Sprintf("基线 %s 同能力 MyGo terminal.View 高频 ANSI 输出并发 Resize", ver),
				func(n int) { for range n { pty.feed([]byte("warmup\r\n")); tt.Frame() } },
				func() { tt.Frame() },
				func(idx int) (string, bool) {
					pty.feed([]byte(fmt.Sprintf("\x1b[36m[base %06d]\x1b[0m line output ok\r\n", idx)))
					if idx%8 == 0 {
						sz := sizes[(idx/8)%len(sizes)]
						tt.Resize(sz[0], sz[1])
						return "terminal_stream_and_resize", true
					}
					tt.Frame()
					return "terminal_stream_output", false
				},
			))
		}
	}

	if want("gallery_1000_thumbs_zoom") {
		rawPNGs := make([][]byte, 16)
		for i := range rawPNGs {
			rawPNGs[i] = baseMakePNG(64, 48, color.RGBA{R: uint8(30 + i*13), G: uint8(70 + i*9), B: uint8(190 - i*7), A: 255})
		}
		scroll := ui.NewScrollState()
		zoomSig := ui.NewSignal(float32(1.0))
		cache := map[int]*ui.Bitmap{}
		pal := theme.Compute(false, theme.AccentBlue, 0.5)
		pal.Reduced = false
		palSig := ui.NewSignal(pal)
		tt := ui.NewTester(func() {
			theme.Bind(palSig)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				layout.NativeScroll("base-gallery-scroll", scroll, layout.NativeScrollOptions{}, func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						for row := range 250 {
							ui.Row().Key(fmt.Sprintf("gr-%d", row)).Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
								for col := range 4 {
									idx := row*4 + col
									bmp := cache[idx%16]
									if bmp == nil {
										if img, err := png.Decode(bytes.NewReader(rawPNGs[idx%16])); err == nil {
											bmp = ui.NewBitmap(img)
											cache[idx%16] = bmp
										}
									}
									if bmp != nil {
										ui.Image(bmp).Style(
											s.Width(func() s.Length { return s.Px(120 * zoomSig.Get()) }),
											s.Height(func() s.Length { return s.Px(90 * zoomSig.Get()) }),
										)
									}
								}
							})
						}
					})
				})
			})
		}, 1280, 820)
		defer tt.Close()
		tt.Frame()
		pt := ui.Point{X: 640, Y: 420}
		out.Scenarios = append(out.Scenarios, baseRunScenario(
			"gallery_1000_thumbs_zoom", "heavy_30s", true, scale,
			fmt.Sprintf("基线 %s 实施前同能力 1,000 缩略图 PNG 解码、滚轮滚动与缩放", ver),
			func(n int) { for range n { tt.Frame() } },
			func() { tt.Frame() },
			func(idx int) (string, bool) {
				if idx%20 == 0 {
					if (idx/20)%2 == 0 {
						zoomSig.Set(1.25)
					} else {
						zoomSig.Set(1.0)
					}
					tt.Frame()
					return "gallery_zoom_toggle", true
				}
				if idx%5 == 4 {
					tt.Frame()
					return "gallery_steady_frame", false
				}
				dy := float32(96)
				if (idx/60)%2 == 1 {
					dy = -96
				}
				tt.Wheel(pt, 0, dy, true, 0)
				return "gallery_scroll_decode", true
			},
		))
	}

	if want("toolcards_1000_single_update") {
		h := newHarness(t)
		h.app.setGateway(testGateway)
		h.app.SidebarOpen = false
		h.tester.Resize(1440, 900)
		now := time.Now()
		msgs := make([]*state.ChatMessage, 0, 51)
		msgs = append(msgs, &state.ChatMessage{Id: 1, Seq: 1, Mine: true, Text: "基线 1000 工具卡", Done: true, CreatedAt: now})
		var targetCard *state.ToolCallEntry
		var targetMsg *state.ChatMessage
		for m := range 50 {
			calls := make([]*state.ToolCallEntry, 0, 20)
			for k := range 20 {
				idx := m*20 + k
				tc := &state.ToolCallEntry{
					Id: fmt.Sprintf("bc-%04d", idx), Name: "read", Status: "done",
					Summary: fmt.Sprintf("pkg/m_%04d.go", idx), Done: true,
					Input: json.RawMessage(fmt.Sprintf(`{"path":"pkg/m_%04d.go"}`, idx)),
					Result: "ok",
				}
				calls = append(calls, tc)
				if idx == 999 {
					tc.Done, tc.Pending, tc.Expanded, tc.Name = false, true, true, "bash"
					targetCard = tc
				}
			}
			cm := &state.ChatMessage{
				Id: m + 2, Seq: m + 2, Text: fmt.Sprintf("batch %d", m),
				ToolCalls: calls, ToolsExpanded: m == 49, Done: m != 49, CreatedAt: now,
			}
			if m == 49 {
				cm.Stream = state.NewStreamSignals(cm.Text, "", false)
				targetMsg = cm
			}
			msgs = append(msgs, cm)
		}
		sid := "base-toolcards-1000"
		h.app.Sessions = []session.Summary{{ID: sid, Title: "1000 工具卡", MessageCount: len(msgs), UpdatedAt: now.UnixMilli()}}
		h.app.CurrentID = sid
		h.app.Views[sid] = &state.SessionView{Id: sid, Messages: msgs}
		h.app.Signals.Notify(kit.DomainChat, kit.DomainSidebar)
		h.settle()
		out.Scenarios = append(out.Scenarios, baseRunScenario(
			"toolcards_1000_single_update", "regular_5_10s", false, scale,
			fmt.Sprintf("基线 %s 对话流 1,000 张工具卡单卡更新", ver),
			func(n int) { for range n { h.tester.Frame() } },
			func() { h.tester.Frame() },
			func(idx int) (string, bool) {
				if idx%5 == 4 {
					h.tester.Frame()
					return "toolcards_steady_frame", false
				}
				targetCard.DurationMs = int64((idx + 1) * 8)
				targetCard.LiveOutput = fmt.Sprintf("step=%05d ok\n", idx)
				targetMsg.Stream.Sync(targetMsg.Text, "", false, true)
				h.tester.Frame()
				return "single_toolcard_update", true
			},
		))
	}

	if want("pr_diff_200_files_lazy") {
__PR_DIFF_BODY__
	}

	if want("subsession_streaming_update") {
		h := newHarness(t)
		h.app.setGateway(testGateway)
		h.tester.Resize(1240, 760)
		now := time.Now()
		sm := &state.ChatMessage{Id: 2, Seq: 2, Text: "流式：", Done: false, Streamed: true, Stream: state.NewStreamSignals("流式：", "", false), CreatedAt: now}
		sid := "base-stream-sess"
		h.app.Sessions = []session.Summary{{ID: sid, Title: "基线流式对话", MessageCount: 2, UpdatedAt: now.UnixMilli()}}
		h.app.CurrentID = sid
		h.app.Views[sid] = &state.SessionView{Id: sid, Messages: []*state.ChatMessage{{Id: 1, Seq: 1, Mine: true, Text: "开始", Done: true, CreatedAt: now}, sm}}
		h.app.Signals.Notify(kit.DomainChat, kit.DomainSidebar)
		h.settle()
		var sb strings.Builder
		out.Scenarios = append(out.Scenarios, baseRunScenario(
			"subsession_streaming_update", "regular_5_10s", false, scale,
			fmt.Sprintf("基线 %s 同能力对话流高频 StreamSignals 增量更新", ver),
			func(n int) { for range n { h.tester.Frame() } },
			func() { h.tester.Frame() },
			func(idx int) (string, bool) {
				if idx%5 == 4 {
					h.tester.Frame()
					return "subsession_steady_frame", false
				}
				if sb.Len() > 8192 {
					sb.Reset()
				}
				sb.WriteString(fmt.Sprintf("- token %04d\n", idx))
				sm.Text = sb.String()
				sm.Stream.Sync(sm.Text, "", false, true)
				h.tester.Frame()
				return "subsession_stream_chunk", true
			},
		))
	}

	if want("browser_url_edit_bg_nav") {
		out.Scenarios = append(out.Scenarios, baseMissingScenario(
			"browser_url_edit_bg_nav", "regular_5_10s",
			fmt.Sprintf("基线 %s 无独立声明式/受控原生 views/web/browser 面板入口（按 §7.3 缺数据留空为 null，不填 0）", ver),
		))
	}

	if want("preview_tweak_slider") {
		out.Scenarios = append(out.Scenarios, baseMissingScenario(
			"preview_tweak_slider", "regular_5_10s",
			fmt.Sprintf("基线 %s 无独立受控原生 views/web/preview 滑条调参面板入口（按 §7.3 缺数据留空为 null，不填 0）", ver),
		))
	}

	if want("menu_panel_session_hot_disable") {
		h := newHarness(t)
		h.app.setGateway(testGateway)
		h.tester.Resize(1440, 900)
		s1 := seedTestSession(t, h, "基线会话 A", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "A"}}, Timestamp: time.Now().UnixMilli()}})
		s2 := seedTestSession(t, h, "基线会话 B", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "B"}}, Timestamp: time.Now().UnixMilli()}})
		h.app.sessions.OpenSession(s1.ID)
		h.applyUntil("基线 s1", func() bool { return h.app.CurrentID == s1.ID })
		h.settle()
		out.Scenarios = append(out.Scenarios, baseRunScenario(
			"menu_panel_session_hot_disable", "regular_5_10s", false, scale,
			fmt.Sprintf("基线 %s 双会话切换与主窗交互渲染（无新契约插件热停用链路）", ver),
			func(n int) { for range n { h.tester.Frame() } },
			func() { h.tester.Frame() },
			func(idx int) (string, bool) {
				if idx%20 == 0 {
					next := s2.ID
					if h.app.CurrentID == s2.ID {
						next = s1.ID
					}
					h.app.sessions.OpenSession(next)
					for {
						select {
						case fn := <-h.updates:
							fn()
						default:
							goto doneDrain
						}
					}
				doneDrain:
					h.tester.Frame()
					return "session_switch", true
				}
				h.tester.Frame()
				return "shell_steady_frame", false
			},
		))
	}

	baseWriteJSON(t, outDir, "baseline_t10_raw.json", out)
}

func TestPerfBaselineProbeT11(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("PLUME_PERF_OUT"))
	ver := strings.TrimSpace(os.Getenv("PLUME_PERF_VERSION"))
	if ver == "" {
		ver = "baseline"
	}
	groups := 3
	if raw := strings.TrimSpace(os.Getenv("PLUME_PERF_T11_GROUPS")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			groups = v
		}
	}
	rounds := 20
	if raw := strings.TrimSpace(os.Getenv("PLUME_PERF_T11_ROUNDS")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			rounds = v
		}
	}

	h := newHarness(t)
	h.app.setGateway(testGateway)
	h.tester.Resize(1280, 820)
	s1 := seedTestSession(t, h, "T11 基线会话 1", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "1"}}, Timestamp: time.Now().UnixMilli()}})
	s2 := seedTestSession(t, h, "T11 基线会话 2", []llm.Message{{Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: "2"}}, Timestamp: time.Now().UnixMilli()}})
	h.settle()

	var prevTotal uint64
	sample := func(label string, g, cum int) baseT11Sample {
		h.tester.Frame()
		runtime.GC()
		runtime.GC()
		debug.FreeOSMemory()
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		delta := uint64(0)
		if prevTotal > 0 && ms.TotalAlloc >= prevTotal {
			delta = ms.TotalAlloc - prevTotal
		}
		prevTotal = ms.TotalAlloc
		return baseT11Sample{
			Label:            label,
			Group:            g,
			CumulativeRounds: cum,
			HeapAllocBytes:   ms.HeapAlloc,
			HeapInuseBytes:   ms.HeapInuse,
			HeapObjects:      ms.HeapObjects,
			TotalAllocDelta:  delta,
			NumGC:            ms.NumGC,
			Goroutines:       runtime.NumGoroutine(),
			FDCount:          baseCountFDs(),
		}
	}

	cycle := func(i int) {
		if i%2 == 0 {
			h.app.sessions.OpenSession(s1.ID)
		} else {
			h.app.sessions.OpenSession(s2.ID)
		}
		for {
			select {
			case fn := <-h.updates:
				fn()
			default:
				goto drained
			}
		}
	drained:
		h.tester.Frame()
	}

	cycle(0)
	cycle(1)
	b1 := sample("idle_1", 0, 0)
	b2 := sample("idle_2", 0, 0)
	base := sample("baseline", 0, 0)
	fluct := max(b1.HeapAllocBytes, max(b2.HeapAllocBytes, base.HeapAllocBytes)) -
		min(b1.HeapAllocBytes, min(b2.HeapAllocBytes, base.HeapAllocBytes))

	out := baseT11Output{
		Version:              ver,
		GeneratedAt:          time.Now().UTC().Format(time.RFC3339),
		FullMode:             true,
		Groups:               groups,
		RoundsPerGroup:       rounds,
		IdleFluctuationBytes: fluct,
		Baseline:             base,
		BaselineNote:         fmt.Sprintf("基线 %s 同口径 Go 堆/GC/Goroutine/FD 3×20 轮回收波动区间参照", ver),
	}
	cum := 0
	for g := 1; g <= groups; g++ {
		for range rounds {
			cum++
			cycle(cum)
		}
		out.GroupSamples = append(out.GroupSamples, sample(fmt.Sprintf("group_%d", g), g, cum))
	}
	baseWriteJSON(t, outDir, "baseline_t11_raw.json", out)
}
"""


_BASELINE_PR_DIFF_WITH_CACHE = r"""		cache := diffstream.NewDiffStateCache(diffstream.DiffStateCacheOptions{})
		openIdx := ui.NewSignal(0)
		scroll := ui.NewScrollState()
		pal := theme.Compute(false, theme.AccentBlue, 0.5)
		pal.Reduced = true
		palSig := ui.NewSignal(pal)
		tt := ui.NewTester(func() {
			theme.Bind(palSig)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				layout.NativeScroll("base-pr-scroll", scroll, layout.NativeScrollOptions{}, func() {
					ui.DynamicOn(openIdx.Get, func(cur int) {
						ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
							for i := range 200 {
								fp := fmt.Sprintf("pkg/file_%03d.go", i)
								ui.Text(fp).Key(fp)
								if i == cur {
									ds, _ := cache.GetOrBuild(fp, "v1", func() (diffstream.DiffSource, bool) {
										return diffstream.DiffSource{
											FilePath: fp,
											OldText:  fmt.Sprintf("package mod\nvar old_%03d = 1\n", i),
											NewText:  fmt.Sprintf("package mod\nvar next_%03d = 2\n", i),
										}, true
									})
									if ds != nil {
										ds.Font, ds.LineHeight = editor.Font{Family: "monospace", Size: 12.5}, 1.45
										kit.DiffView(ds).Key("base-dv-"+fp).Style(s.Width(s.Fill))
									}
								}
							}
						})
					})
				})
			})
		}, 1280, 820)
		defer tt.Close()
		tt.Frame()
		pt := ui.Point{X: 640, Y: 420}
		out.Scenarios = append(out.Scenarios, baseRunScenario(
			"pr_diff_200_files_lazy", "regular_5_10s", false, scale,
			fmt.Sprintf("基线 %s 同能力 200 文件 diffstream.DiffStateCache 按需构建与滚动", ver),
			func(n int) { for range n { tt.Frame() } },
			func() { tt.Frame() },
			func(idx int) (string, bool) {
				if idx%40 == 0 {
					openIdx.Set((idx / 40) % 5)
					tt.Frame()
					return "pr_diff_toggle_file", true
				}
				if idx%40 >= 37 {
					tt.Frame()
					return "pr_diff_settle_frame", false
				}
				dy := float32(72)
				if idx%40 > 18 {
					dy = -96
				}
				tt.Wheel(pt, 0, dy, true, 0)
				return "pr_diff_scroll", true
			},
		))"""

_BASELINE_PR_DIFF_LEGACY_EDITOR = r"""		diffCache := make(map[string]*editor.DiffState, 8)
		getOrBuildDiff := func(fp string, i int) *editor.DiffState {
			if ds, ok := diffCache[fp]; ok {
				return ds
			}
			oldBuf := editor.NewBuffer(fmt.Sprintf("package mod\nvar old_%03d = 1\n", i))
			newBuf := editor.NewBuffer(fmt.Sprintf("package mod\nvar next_%03d = 2\n", i))
			if lang := editor.LanguageFor(filepath.Base(fp)); lang != nil {
				oldBuf.SetLanguage(lang)
				newBuf.SetLanguage(lang)
			}
			ds := &editor.DiffState{
				Old:          oldBuf,
				New:          newBuf,
				Inline:       editor.DiffInlineWordAlt,
				Indicators:   editor.DiffBars,
				ContextLines: 3,
				FitContent:   true,
				Font:         editor.Font{Family: "monospace", Size: 12.5},
				LineHeight:   1.45,
			}
			diffCache[fp] = ds
			return ds
		}
		openIdx := ui.NewSignal(0)
		scroll := ui.NewScrollState()
		pal := theme.Compute(false, theme.AccentBlue, 0.5)
		pal.Reduced = true
		palSig := ui.NewSignal(pal)
		tt := ui.NewTester(func() {
			theme.Bind(palSig)
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				layout.NativeScroll("base-pr-scroll", scroll, layout.NativeScrollOptions{}, func() {
					ui.DynamicOn(openIdx.Get, func(cur int) {
						ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
							for i := range 200 {
								fp := fmt.Sprintf("pkg/file_%03d.go", i)
								ui.Text(fp).Key(fp)
								if i == cur {
									if ds := getOrBuildDiff(fp, i); ds != nil {
										kit.DiffView(ds).Key("base-dv-"+fp).Style(s.Width(s.Fill))
									}
								}
							}
						})
					})
				})
			})
		}, 1280, 820)
		defer tt.Close()
		tt.Frame()
		pt := ui.Point{X: 640, Y: 420}
		out.Scenarios = append(out.Scenarios, baseRunScenario(
			"pr_diff_200_files_lazy", "regular_5_10s", false, scale,
			fmt.Sprintf("基线 %s 尚无 diffstream.DiffStateCache，采用同能力 200 文件 editor.DiffState 按需构建与滚动对照", ver),
			func(n int) { for range n { tt.Frame() } },
			func() { tt.Frame() },
			func(idx int) (string, bool) {
				if idx%40 == 0 {
					openIdx.Set((idx / 40) % 5)
					tt.Frame()
					return "pr_diff_toggle_file", true
				}
				if idx%40 >= 37 {
					tt.Frame()
					return "pr_diff_settle_frame", false
				}
				dy := float32(72)
				if idx%40 > 18 {
					dy = -96
				}
				tt.Wheel(pt, 0, dy, true, 0)
				return "pr_diff_scroll", true
			},
		))"""


def _render_baseline_probe_source(wt_dir: Path) -> str:
    """按目标历史基线 worktree 实际 API 渲染同口径 Go 探针源码。"""
    has_diff_cache = (
        wt_dir / "internal" / "ui" / "molecules" / "diffstream" / "state_cache.go"
    ).is_file()
    diff_import = '\t"plume/internal/ui/molecules/diffstream"\n' if has_diff_cache else ""
    pr_body = _BASELINE_PR_DIFF_WITH_CACHE if has_diff_cache else _BASELINE_PR_DIFF_LEGACY_EDITOR
    return (
        _BASELINE_GO_PROBE_TEMPLATE
        .replace("__DIFFSTREAM_IMPORT__", diff_import)
        .replace("__PR_DIFF_BODY__", pr_body)
    )


def _run_go_test_phase(
    cwd: Path,
    env: dict[str, str],
    test_regex: str,
    log_path: Path,
    timeout_sec: int,
    label: str,
) -> tuple[Optional[str], str]:
    """在独立干净的 `go test` 子进程中执行单个基准阶段（T10 或 T11），确保跨阶段零堆/全局缓存污染。"""
    cmd = [
        "go",
        "test",
        "-trimpath=false",
        "-v",
        "-count=1",
        f"-timeout={timeout_sec}s",
        "-run",
        test_regex,
        "./internal/app/shell",
    ]
    try:
        proc = subprocess.run(
            cmd,
            cwd=str(cwd),
            env=env,
            capture_output=True,
            text=True,
            timeout=timeout_sec + 60,
            check=False,
        )
    except Exception as exc:
        err_msg = f"{label} go test execution error: {exc}"
        log_text = err_msg + "\n"
        log_path.write_text(log_text, encoding="utf-8")
        return err_msg, log_text
    log_text = proc.stdout + "\n--- STDERR ---\n" + proc.stderr
    log_path.write_text(log_text, encoding="utf-8")
    if proc.returncode != 0:
        return f"{label} go test failed (rc={proc.returncode}), see {log_path}", log_text
    return None, log_text


def run_head_go_bench(
    repo_root: Path,
    raw_dir: Path,
    *,
    mode: str,
    quick: bool,
    scenarios: Optional[str],
    timeout_sec: int,
) -> tuple[Optional[dict[str, Any]], Optional[dict[str, Any]], Optional[str]]:
    """在 HEAD 执行内置 builtin_views_perf_bench_test.go 并读取落盘的原始 T10/T11 JSON。

    当 mode == "all" 时先后启动两个独立干净的 `go test` 子进程（先 T10 后 T11），
    避免 T10 长期压测后的全局缓存与 Go runtime span 污染 T11 内存回收基线，且两进程均须 rc == 0。
    """
    raw_dir.mkdir(parents=True, exist_ok=True)
    base_env = os.environ.copy()
    base_env["GOWORK"] = "off"
    base_env["PLUME_PERF_BENCH"] = "1"
    base_env["PLUME_PERF_OUT"] = str(raw_dir)
    if quick:
        base_env["PLUME_PERF_DURATION_SCALE"] = "0.02"
        base_env["PLUME_PERF_T11_GROUPS"] = "3"
        base_env["PLUME_PERF_T11_ROUNDS"] = "2"
    else:
        base_env["PLUME_PERF_DURATION_SCALE"] = "1.0"
        base_env["PLUME_PERF_T11_GROUPS"] = "3"
        base_env["PLUME_PERF_T11_ROUNDS"] = "20"
    if scenarios:
        base_env["PLUME_PERF_SCENARIOS"] = scenarios

    t10_path = raw_dir / "head_t10_raw.json"
    t11_path = raw_dir / "head_t11_raw.json"
    # 清理上次遗留的原始 JSON，避免编译/运行失败时误读陈旧成功数据。
    t10_path.unlink(missing_ok=True)
    t11_path.unlink(missing_ok=True)

    errors: list[str] = []
    combined_logs: list[str] = []
    if mode in ("all", "t10"):
        t10_env = dict(base_env, PLUME_PERF_MODE="t10")
        phase_err, phase_log = _run_go_test_phase(
            repo_root,
            t10_env,
            "^TestBuiltinViewsPerfT10$",
            raw_dir / "head_t10_go_test.log",
            timeout_sec,
            "HEAD/T10",
        )
        combined_logs.append("=== PHASE: HEAD/T10 ===\n" + phase_log)
        if phase_err:
            errors.append(phase_err)

    if mode in ("all", "t11"):
        t11_env = dict(base_env, PLUME_PERF_MODE="t11")
        phase_err, phase_log = _run_go_test_phase(
            repo_root,
            t11_env,
            "^TestBuiltinViewsMemoryAndResourceReclaim$",
            raw_dir / "head_t11_go_test.log",
            timeout_sec,
            "HEAD/T11",
        )
        combined_logs.append("=== PHASE: HEAD/T11 ===\n" + phase_log)
        if phase_err:
            errors.append(phase_err)

    (raw_dir / "head_go_test.log").write_text("\n".join(combined_logs), encoding="utf-8")

    t10_data: Optional[dict[str, Any]] = None
    t11_data: Optional[dict[str, Any]] = None
    try:
        if mode in ("all", "t10") and t10_path.is_file():
            t10_data = json.loads(t10_path.read_text(encoding="utf-8"))
        if mode in ("all", "t11") and t11_path.is_file():
            t11_data = json.loads(t11_path.read_text(encoding="utf-8"))
    except Exception as exc:
        errors.append(f"HEAD raw JSON parse error: {exc}")
    err = "; ".join(errors) if errors else None
    return t10_data, t11_data, err


def run_baseline_go_bench(
    wt_dir: Path,
    version_label: str,
    raw_dir: Path,
    *,
    mode: str,
    quick: bool,
    scenarios: Optional[str],
    timeout_sec: int,
) -> tuple[Optional[dict[str, Any]], Optional[dict[str, Any]], Optional[str]]:
    """在只读临时 worktree 中注入无业务入侵探针文件执行同口径 Go 基准，完成后立即删除临时文件。

    当 mode == "all" 时同样以两个独立干净的 `go test` 子进程分别运行 T10 与 T11，两进程均须 rc == 0。
    """
    raw_dir.mkdir(parents=True, exist_ok=True)
    probe_file = wt_dir / "internal" / "app" / "shell" / "z_perf_baseline_probe_test.go"
    probe_file.write_text(_render_baseline_probe_source(wt_dir), encoding="utf-8")
    try:
        base_env = os.environ.copy()
        base_env["GOWORK"] = "off"
        base_env["PLUME_PERF_OUT"] = str(raw_dir)
        base_env["PLUME_PERF_VERSION"] = version_label
        if quick:
            base_env["PLUME_PERF_DURATION_SCALE"] = "0.02"
            base_env["PLUME_PERF_T11_GROUPS"] = "3"
            base_env["PLUME_PERF_T11_ROUNDS"] = "2"
        else:
            base_env["PLUME_PERF_DURATION_SCALE"] = "1.0"
            base_env["PLUME_PERF_T11_GROUPS"] = "3"
            base_env["PLUME_PERF_T11_ROUNDS"] = "20"
        if scenarios:
            base_env["PLUME_PERF_SCENARIOS"] = scenarios

        t10_path = raw_dir / "baseline_t10_raw.json"
        t11_path = raw_dir / "baseline_t11_raw.json"
        t10_path.unlink(missing_ok=True)
        t11_path.unlink(missing_ok=True)

        errors: list[str] = []
        combined_logs: list[str] = []
        if mode in ("all", "t10"):
            phase_err, phase_log = _run_go_test_phase(
                wt_dir,
                base_env,
                "^TestPerfBaselineProbeT10$",
                raw_dir / f"{version_label}_t10_go_test.log",
                timeout_sec,
                f"baseline {version_label}/T10",
            )
            combined_logs.append(f"=== PHASE: baseline {version_label}/T10 ===\n" + phase_log)
            if phase_err:
                errors.append(phase_err)

        if mode in ("all", "t11"):
            phase_err, phase_log = _run_go_test_phase(
                wt_dir,
                base_env,
                "^TestPerfBaselineProbeT11$",
                raw_dir / f"{version_label}_t11_go_test.log",
                timeout_sec,
                f"baseline {version_label}/T11",
            )
            combined_logs.append(f"=== PHASE: baseline {version_label}/T11 ===\n" + phase_log)
            if phase_err:
                errors.append(phase_err)

        (raw_dir / f"{version_label}_go_test.log").write_text("\n".join(combined_logs), encoding="utf-8")

        t10_data: Optional[dict[str, Any]] = None
        t11_data: Optional[dict[str, Any]] = None
        try:
            if mode in ("all", "t10") and t10_path.is_file():
                t10_data = json.loads(t10_path.read_text(encoding="utf-8"))
            if mode in ("all", "t11") and t11_path.is_file():
                t11_data = json.loads(t11_path.read_text(encoding="utf-8"))
        except Exception as exc:
            errors.append(f"baseline {version_label} raw JSON parse error: {exc}")
        err = "; ".join(errors) if errors else None
        return t10_data, t11_data, err
    finally:
        probe_file.unlink(missing_ok=True)


def _index_scenarios(t10_raw: Optional[dict[str, Any]]) -> dict[str, dict[str, Any]]:
    if not isinstance(t10_raw, dict):
        return {}
    out: dict[str, dict[str, Any]] = {}
    for item in t10_raw.get("scenarios") or []:
        if isinstance(item, dict) and item.get("scenario"):
            out[str(item["scenario"])] = item
    return out


def _is_number(val: Any) -> bool:
    return isinstance(val, (int, float)) and not isinstance(val, bool)


def build_t10_comparison(
    versions_order: list[str],
    t10_by_version: dict[str, Optional[dict[str, Any]]],
    scenarios_list: list[str],
) -> list[dict[str, Any]]:
    """生成逐场景三版本横向对照记录（含逐轮 8.33ms/零同步IPC 与旧版 P99/>8.33ms% 劣化判定；缺数据统一为 null）。"""
    indexed = {ver: _index_scenarios(t10_by_version.get(ver)) for ver in versions_order}
    rows: list[dict[str, Any]] = []
    for name in scenarios_list:
        per_ver: dict[str, Any] = {}
        for ver in versions_order:
            sc = indexed.get(ver, {}).get(name)
            if not sc:
                per_ver[ver] = {
                    "median_p50_ms": None,
                    "median_p95_ms": None,
                    "median_p99_ms": None,
                    "worst_max_ms": None,
                    "worst_over_8_33ms_pct": None,
                    "total_local_sync_ipc_count": None,
                    "all_rounds_pass": None,
                    "rounds_count": 0,
                    "rounds_p95_ms": [],
                    "rounds_p99_ms": [],
                    "rounds_over_8_33ms_pct": [],
                    "rounds_local_sync_ipc_count": [],
                    "rounds_budget_pass": [],
                    "work_verified": None,
                    "baseline_note": "该版本未产出此场景数据（null，严禁填 0）",
                }
            else:
                rounds = sc.get("rounds") or []
                per_ver[ver] = {
                    "median_p50_ms": sc.get("median_p50_ms"),
                    "median_p95_ms": sc.get("median_p95_ms"),
                    "median_p99_ms": sc.get("median_p99_ms"),
                    "worst_max_ms": sc.get("worst_max_ms"),
                    "worst_over_8_33ms_pct": sc.get("worst_over_8_33ms_pct"),
                    "total_local_sync_ipc_count": sc.get("total_local_sync_ipc_count"),
                    "all_rounds_pass": sc.get("all_rounds_pass"),
                    "rounds_count": len(rounds),
                    "rounds_p95_ms": [r.get("p95_ms") for r in rounds if isinstance(r, dict)],
                    "rounds_p99_ms": [r.get("p99_ms") for r in rounds if isinstance(r, dict)],
                    "rounds_over_8_33ms_pct": [
                        r.get("over_8_33ms_pct") for r in rounds if isinstance(r, dict)
                    ],
                    "rounds_local_sync_ipc_count": [
                        r.get("local_sync_ipc_count") for r in rounds if isinstance(r, dict)
                    ],
                    "rounds_budget_pass": [
                        r.get("budget_pass") for r in rounds if isinstance(r, dict)
                    ],
                    "work_verified": sc.get("work_verified"),
                    "baseline_note": sc.get("baseline_note"),
                }

        head_sc = indexed.get("HEAD", {}).get(name)
        head_rec = per_ver.get("HEAD") or {}
        per_round_failures: list[str] = []
        if not head_sc:
            per_round_verdict = "missing"
            per_round_failures.append("HEAD 未产出该场景原始数据")
        else:
            head_rounds = [r for r in (head_sc.get("rounds") or []) if isinstance(r, dict)]
            if not head_rounds:
                per_round_verdict = "missing"
                per_round_failures.append("HEAD 该场景轮次数组为空")
            else:
                if len(head_rounds) < MIN_T10_ROUNDS:
                    per_round_failures.append(
                        f"轮次不足（要求 ≥ {MIN_T10_ROUNDS}，实际 {len(head_rounds)}）"
                    )
                for idx, rnd in enumerate(head_rounds, start=1):
                    r_label = rnd.get("round", idx)
                    r_frames = rnd.get("frames")
                    r_p95 = rnd.get("p95_ms")
                    r_sync = rnd.get("local_sync_ipc_count")
                    r_pass = rnd.get("budget_pass")
                    r_errs: list[str] = []
                    if not _is_number(r_frames) or r_frames <= 0:
                        r_errs.append(f"frames={r_frames}")
                    if not _is_number(r_p95) or float(r_p95) > BUDGET_FRAME_MS:
                        r_errs.append(f"p95={r_p95}ms > {BUDGET_FRAME_MS}ms")
                    if not isinstance(r_sync, int) or isinstance(r_sync, bool) or r_sync != 0:
                        r_errs.append(f"local_sync_ipc={r_sync} != 0")
                    if r_pass is not True:
                        r_errs.append(f"budget_pass={r_pass}")
                    if r_errs:
                        per_round_failures.append(f"R{r_label}({', '.join(r_errs)})")
                if head_sc.get("all_rounds_pass") is not True:
                    per_round_failures.append("raw.all_rounds_pass != true")
                per_round_verdict = "pass" if not per_round_failures else "fail"

        # 对比所有存在同口径可比旧版基线的场景，核对 P99 与 >8.33ms% 是否存在明显劣化。
        baseline_checks: dict[str, dict[str, Any]] = {}
        baseline_failures: list[str] = []
        head_p99 = head_rec.get("median_p99_ms")
        head_over = head_rec.get("worst_over_8_33ms_pct")
        for bver in versions_order:
            if bver == "HEAD":
                continue
            brec = per_ver.get(bver) or {}
            base_p99 = brec.get("median_p99_ms")
            base_over = brec.get("worst_over_8_33ms_pct")
            if not _is_number(base_p99) or not _is_number(base_over):
                baseline_checks[bver] = {
                    "comparable": False,
                    "verdict": "n/a",
                    "reasons": [],
                    "note": brec.get("baseline_note") or "基线缺少同口径 P99 / >8.33ms% 数据",
                }
                continue
            if not _is_number(head_p99) or not _is_number(head_over):
                reason = f"相对 {bver} 无法核对：HEAD 缺少 P99 或 >8.33ms% 数据"
                baseline_checks[bver] = {
                    "comparable": True,
                    "verdict": "fail",
                    "reasons": [reason],
                }
                baseline_failures.append(reason)
                continue

            hp99 = float(head_p99)
            bp99 = float(base_p99)
            hover = float(head_over)
            bover = float(base_over)
            p99_delta = round(hp99 - bp99, 4)
            over_delta = round(hover - bover, 4)

            reasons: list[str] = []
            p99_regressed = (
                hp99 > BUDGET_FRAME_MS
                and hp99 > bp99 * BASELINE_P99_BUDGET_RATIO + BASELINE_P99_BUDGET_ABS_MS
            ) or (
                hp99 > bp99 * BASELINE_P99_UNDER_BUDGET_RATIO + BASELINE_P99_UNDER_BUDGET_ABS_MS
            )
            if p99_regressed:
                reasons.append(
                    f"P99 相对 {bver} 明显劣化（HEAD {hp99:.3f}ms vs {bver} {bp99:.3f}ms, {p99_delta:+.3f}ms）"
                )
            if hover > bover + BASELINE_OVER_PCT_ABS_TOL:
                reasons.append(
                    f">8.33ms% 相对 {bver} 明显劣化（HEAD {hover:.2f}% vs {bver} {bover:.2f}%, {over_delta:+.2f}pp）"
                )

            b_verdict = "fail" if reasons else "pass"
            baseline_checks[bver] = {
                "comparable": True,
                "verdict": b_verdict,
                "head_p99_ms": hp99,
                "base_p99_ms": bp99,
                "p99_delta_ms": p99_delta,
                "head_over_8_33ms_pct": hover,
                "base_over_8_33ms_pct": bover,
                "over_8_33ms_pct_delta": over_delta,
                "reasons": reasons,
            }
            baseline_failures.extend(reasons)

        if any(chk["verdict"] == "fail" for chk in baseline_checks.values()):
            baseline_compare_verdict = "fail"
        elif any(chk["comparable"] for chk in baseline_checks.values()):
            baseline_compare_verdict = "pass"
        else:
            baseline_compare_verdict = "n/a"

        if per_round_verdict == "missing":
            verdict = "missing"
        elif per_round_verdict == "pass" and baseline_compare_verdict != "fail":
            verdict = "pass"
        else:
            verdict = "fail"

        rows.append(
            {
                "scenario": name,
                "category": "heavy_30s" if name in HEAVY_T10_SCENARIOS else "regular_5_10s",
                "versions": per_ver,
                "per_round_verdict": per_round_verdict,
                "per_round_failures": per_round_failures,
                "baseline_compare": baseline_checks,
                "baseline_compare_verdict": baseline_compare_verdict,
                "baseline_failures": baseline_failures,
                "head_budget_verdict": verdict,
            }
        )
    return rows


def evaluate_overall_verdict(
    *,
    mode: str,
    baselines: list[str],
    versions_order: list[str],
    scenarios_list: list[str],
    skip_e2e_proc: bool,
    t10_versions: dict[str, dict[str, Any]],
    t11_versions: dict[str, dict[str, Any]],
    comparison: list[dict[str, Any]],
) -> tuple[bool, Optional[bool], Optional[bool], list[str]]:
    """综合校验 HEAD、全部基线、进程内存探针与全部请求场景，返回 (overall_pass, head_t10_pass, head_t11_pass, failure_reasons)。"""
    reasons: list[str] = []

    head_t10_ver = t10_versions.get("HEAD") or {}
    head_t11_ver = t11_versions.get("HEAD") or {}
    head_err = head_t10_ver.get("error") or head_t11_ver.get("error")
    if head_err:
        reasons.append(f"[HEAD] Go 基准执行失败: {head_err}")

    head_t10_pass: Optional[bool] = None
    if mode in ("all", "t10"):
        h_t10 = head_t10_ver.get("go_bench")
        t10_ok = head_err is None
        if not isinstance(h_t10, dict):
            t10_ok = False
            reasons.append("[HEAD/T10] 未产出有效 head_t10_raw.json")
        elif h_t10.get("all_scenarios_pass") is not True:
            t10_ok = False
            reasons.append("[HEAD/T10] raw.all_scenarios_pass 为 false")

        if not scenarios_list:
            t10_ok = False
            reasons.append("[T10] 请求的场景列表为空")

        comp_by_name = {row["scenario"]: row for row in comparison}
        for sc_name in scenarios_list:
            row = comp_by_name.get(sc_name)
            if not row:
                t10_ok = False
                reasons.append(f"[T10/{sc_name}] 缺失对照结果")
                continue
            if row.get("per_round_verdict") != "pass":
                t10_ok = False
                detail = "; ".join(row.get("per_round_failures") or ["未通过逐轮校验"])
                reasons.append(f"[T10/{sc_name}] 逐轮预算失败: {detail}")
            if row.get("baseline_compare_verdict") == "fail":
                t10_ok = False
                detail = "; ".join(row.get("baseline_failures") or ["相对旧版基线劣化"])
                reasons.append(f"[T10/{sc_name}] 旧版对照失败: {detail}")
        head_t10_pass = t10_ok

    head_t11_pass: Optional[bool] = None
    if mode in ("all", "t11"):
        h_t11 = head_t11_ver.get("go_reclaim")
        t11_ok = head_err is None
        if not isinstance(h_t11, dict):
            t11_ok = False
            reasons.append("[HEAD/T11] 未产出有效 head_t11_raw.json")
        else:
            if h_t11.get("pass") is not True:
                t11_ok = False
                fmsg = h_t11.get("failure_reason") or "raw.pass 为 false"
                reasons.append(f"[HEAD/T11] 内存与资源回收未通过: {fmsg}")
            if h_t11.get("monotonic_heap_growth") is True:
                t11_ok = False
                reasons.append("[HEAD/T11] 检测到堆严格单调增长 (monotonic_heap_growth=true)")
            if len(h_t11.get("group_samples") or []) < 3:
                t11_ok = False
                reasons.append(
                    f"[HEAD/T11] 回收分组采样不足（期望 ≥ 3，实际 {len(h_t11.get('group_samples') or [])}）"
                )
        head_t11_pass = t11_ok

    # 校验所有请求的基线版本均无编译/执行错误且产出所需原始 JSON。
    for base_ref in baselines:
        b_t10_ver = t10_versions.get(base_ref) or {}
        b_t11_ver = t11_versions.get(base_ref) or {}
        b_err = b_t10_ver.get("error") or b_t11_ver.get("error")
        if b_err:
            reasons.append(f"[基线 {base_ref}] 编译或执行失败: {b_err}")
        if mode in ("all", "t10") and not isinstance(b_t10_ver.get("go_bench"), dict):
            reasons.append(f"[基线 {base_ref}] 未产出有效 baseline_t10_raw.json")
        if mode in ("all", "t11") and not isinstance(b_t11_ver.get("go_reclaim"), dict):
            reasons.append(f"[基线 {base_ref}] 未产出有效 baseline_t11_raw.json")

    # 校验未传 --skip-e2e-proc 时，所有版本进程内存探针均为 status == "ok" 且采集到宿主 RSS。
    if mode in ("all", "t11") and not skip_e2e_proc:
        for ver in versions_order:
            pm = (t11_versions.get(ver) or {}).get("process_memory")
            if not isinstance(pm, dict) or pm.get("status") != "ok":
                status = pm.get("status") if isinstance(pm, dict) else "missing"
                err = pm.get("error") if isinstance(pm, dict) else "未运行进程内存探针"
                reasons.append(f"[{ver}/E2E进程内存] 探针失败 (status={status}): {err}")
                continue
            settle = (pm.get("phases") or {}).get("after_interaction_settle") or {}
            host_rss = (settle.get("host") or {}).get("rss_bytes")
            if host_rss is None:
                reasons.append(f"[{ver}/E2E进程内存] 交互静置后未采集到宿主 RSS")

    return len(reasons) == 0, head_t10_pass, head_t11_pass, reasons


def _fmt_ms(val: Optional[float]) -> str:
    return "N/A (null)" if val is None else f"{val:.3f} ms"


def _fmt_pct(val: Optional[float]) -> str:
    return "N/A (null)" if val is None else f"{val:.2f}%"


def _fmt_mib(val: Optional[int]) -> str:
    if val is None:
        return "N/A (null)"
    return f"{val / (1024 * 1024):.2f} MiB"


def _fmt_int(val: Optional[int]) -> str:
    return "N/A (null)" if val is None else str(val)


def _fmt_verdict(verdict: Optional[str]) -> str:
    v = (verdict or "inconclusive").lower()
    if v == "pass":
        return "**PASS**"
    if v == "n/a":
        return "N/A"
    return f"**{v.upper()} ❌**"


def _fmt_rounds_p95(vals: list[Any]) -> str:
    if not vals:
        return "N/A (null)"
    parts = [f"{float(v):.3f}" if _is_number(v) else "null" for v in vals]
    return " / ".join(parts) + " ms"


def render_summary_markdown(
    meta: dict[str, Any],
    versions_order: list[str],
    t10_report: dict[str, Any],
    t11_report: dict[str, Any],
    *,
    overall_pass: bool = True,
    failure_reasons: Optional[list[str]] = None,
) -> str:
    """渲染人类可读的 Markdown 对比报告，附带逐轮/基线对照判定与显式 T10-M 真机签收声明。"""
    reasons = failure_reasons or []
    lines: list[str] = []
    lines.append("# Plume T10 / T11 三版本性能与内存回收验收报告")
    lines.append("")
    lines.append(f"**总体门禁结论**：{'**PASS**' if overall_pass else '**FAIL ❌**'}")
    if reasons:
        lines.append("")
        lines.append("**失败/阻断项列表**：")
        for r in reasons:
            lines.append(f"- ❌ {r}")
    lines.append("")
    lines.append("## 1. 运行环境与可比口径")
    lines.append("")
    lines.append(f"- **生成时间（UTC）**：`{meta.get('generated_at')}`")
    lines.append(f"- **交付版本（HEAD）**：`{meta.get('head_short')}` (`{meta.get('head_commit')}`)")
    lines.append(f"- **对比版本序列**：`{'` vs `'.join(versions_order)}`")
    lines.append(f"- **运行模式**：`mode={meta.get('mode')}`，`quick={meta.get('quick_mode')}`")
    lines.append(f"- **宿主机与系统**：`{meta.get('os')}` / `{meta.get('cpu_model') or meta.get('machine')}`（`{meta.get('cpu_count')}` cores）")
    lines.append(f"- **运行前系统负载（uptime）**：`{meta.get('uptime')}`")
    lines.append(f"- **Go / MyGo 版本**：`{meta.get('go_version')}` / `mygo {meta.get('mygo_version')}`")
    lines.append("- **缺数据原则**：基线缺少对应原生入口或系统工具无权采样时一律记录 `null`（显示为 `N/A (null)`）并附 `baseline_note`，绝不填 `0`。")
    lines.append(
        f"- **旧版尾部劣化判定口径**：存在可比基线时，若 HEAD P99 > `{BUDGET_FRAME_MS}ms` 且 > `基线×{BASELINE_P99_BUDGET_RATIO}+{BASELINE_P99_BUDGET_ABS_MS}ms`，"
        f"或 HEAD P99 > `基线×{BASELINE_P99_UNDER_BUDGET_RATIO}+{BASELINE_P99_UNDER_BUDGET_ABS_MS}ms`，"
        f"或 HEAD `>8.33ms%` > `基线+{BASELINE_OVER_PCT_ABS_TOL:.1f}pp`，标红判败。"
    )
    lines.append("")

    lines.append("## 2. T10 自动化帧工作耗时三版本对照（预算：每轮 P95 ≤ 8.33 ms，纯本地同步 IPC = 0，旧版 P99/>8.33ms% 无明显劣化）")
    lines.append("")
    if meta.get("mode") == "t11" and not (t10_report.get("comparison") or []):
        lines.append("- 当前运行模式为 `mode=t11`，未执行 T10 帧耗时采集。")
        lines.append("")
    else:
        header_cols = ["场景", "档位"]
        for ver in versions_order:
            header_cols.extend([f"{ver} P50", f"{ver} P95", f"{ver} P99", f"{ver} >8.33ms%"])
        header_cols.extend(
            [
                "HEAD 逐轮 P95",
                "HEAD 本地同步 IPC",
                "逐轮判定",
                "旧版 P99/>8.33% 对照",
                "综合判定",
                "异常/基线说明",
            ]
        )
        lines.append("| " + " | ".join(header_cols) + " |")
        lines.append("| " + " | ".join(["---"] * len(header_cols)) + " |")

        for row in t10_report.get("comparison") or []:
            cells = [f"`{row['scenario']}`", row["category"]]
            notes: list[str] = []
            for ver in versions_order:
                rec = (row.get("versions") or {}).get(ver) or {}
                cells.extend(
                    [
                        _fmt_ms(rec.get("median_p50_ms")),
                        _fmt_ms(rec.get("median_p95_ms")),
                        _fmt_ms(rec.get("median_p99_ms")),
                        _fmt_pct(rec.get("worst_over_8_33ms_pct")),
                    ]
                )
                if ver != "HEAD" and rec.get("baseline_note"):
                    notes.append(f"{ver}: {rec['baseline_note']}")
            for fail_msg in row.get("per_round_failures") or []:
                notes.append(f"❌ {fail_msg}")
            for fail_msg in row.get("baseline_failures") or []:
                notes.append(f"❌ {fail_msg}")
            head_rec = (row.get("versions") or {}).get("HEAD") or {}
            cells.append(_fmt_rounds_p95(head_rec.get("rounds_p95_ms") or []))
            cells.append(_fmt_int(head_rec.get("total_local_sync_ipc_count")))
            cells.append(_fmt_verdict(row.get("per_round_verdict")))
            cells.append(_fmt_verdict(row.get("baseline_compare_verdict")))
            cells.append(_fmt_verdict(row.get("head_budget_verdict")))
            cells.append("; ".join(notes) if notes else "-")
            lines.append("| " + " | ".join(cells) + " |")
        lines.append("")

    # 汇总 HEAD 最慢帧阶段分析。
    lines.append("### HEAD 失败帧 / 最慢前 5 帧阶段分析")
    lines.append("")
    head_t10 = (t10_report.get("versions") or {}).get("HEAD") or {}
    head_raw = head_t10.get("go_bench") or {}
    if head_raw.get("scenarios"):
        for sc in head_raw["scenarios"]:
            rounds = sc.get("rounds") or []
            if not rounds:
                continue
            worst_round = max(rounds, key=lambda r: r.get("max_ms") or 0.0)
            top_frames = worst_round.get("slowest_frames") or []
            top_desc = ", ".join(
                f"#{f['frame_index']}({f['phase']}={f['work_ms']:.3f}ms)" for f in top_frames[:5]
            )
            lines.append(
                f"- `{sc['scenario']}`（最慢轮 R{worst_round['round']}，Max={_fmt_ms(worst_round.get('max_ms'))}）：{top_desc or '无记录'}"
            )
    else:
        lines.append("- 未采集到 HEAD T10 原始帧数据。")
    lines.append("")

    lines.append("## 3. T11 内存与资源回收对照（3 组 × 20 轮 + 进程级 RSS / Footprint / FD）")
    lines.append("")
    lines.append("### 3.1 后台 `-tags=e2e` 进程级内存与共享内存去重口径（交互静置后）")
    lines.append("")
    lines.append("| 版本 | 宿主 RSS | 宿主 Footprint (Private) | 宿主 FD | 外置插件子进程数 / RSS | 网页内容子进程数 / RSS | 共享去重总 Footprint | 状态 |")
    lines.append("| --- | --- | --- | --- | --- | --- | --- | --- |")
    for ver in versions_order:
        vrec = (t11_report.get("versions") or {}).get(ver) or {}
        pm = vrec.get("process_memory") or {}
        settle = (pm.get("phases") or {}).get("after_interaction_settle") or {}
        host = settle.get("host") or {}
        plug = settle.get("plugin_child") or {}
        web = settle.get("web_content") or {}
        dedup = settle.get("shared_memory_dedup") or {}
        plug_str = f"{plug.get('process_count', 0)} / {_fmt_mib(plug.get('rss_bytes'))}"
        web_str = f"{web.get('process_count', 0)} / {_fmt_mib(web.get('rss_bytes'))}"
        status = pm.get("status") or "skipped"
        if pm.get("error"):
            status = f"{status}: {pm['error'][:80]}"
        lines.append(
            f"| `{ver}` | {_fmt_mib(host.get('rss_bytes'))} | {_fmt_mib(host.get('physical_footprint_bytes'))} | "
            f"{_fmt_int(host.get('fd_count'))} | {plug_str} | {web_str} | "
            f"{_fmt_mib(dedup.get('unique_physical_footprint_sum_bytes'))} | {status} |"
        )
    lines.append("")

    lines.append("### 3.2 Go 堆与宿主资源 3 组 × 20 轮回收曲线")
    lines.append("")
    for ver in versions_order:
        vrec = (t11_report.get("versions") or {}).get(ver) or {}
        go_rec = vrec.get("go_reclaim")
        if isinstance(go_rec, dict) and "pass" in go_rec:
            verdict_txt = "**PASS**" if go_rec.get("pass") else "**FAIL ❌**"
            fluct_txt = _fmt_mib(go_rec.get("idle_fluctuation_bytes"))
            tol_txt = _fmt_mib(go_rec.get("heap_tolerance_bytes"))
            mono_txt = str(bool(go_rec.get("monotonic_heap_growth"))).lower()
            extra = f"，原因：`{go_rec['failure_reason']}`" if go_rec.get("failure_reason") else ""
            lines.append(
                f"- `{ver}` 回收判定：{verdict_txt}（空闲波动={fluct_txt}，收紧容差={tol_txt}，monotonic={mono_txt}{extra}）"
            )
    lines.append("")
    lines.append("| 版本 | 采样点 | HeapAlloc | HeapObjects | Goroutines | FD | ActiveSurfaces | ActiveSubs | PTYReaders | WebBindings | ActiveTimers | ActiveLeases | DestroyedReachable |")
    lines.append("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |")
    for ver in versions_order:
        vrec = (t11_report.get("versions") or {}).get(ver) or {}
        go_rec = vrec.get("go_reclaim")
        if not isinstance(go_rec, dict):
            lines.append(f"| `{ver}` | N/A | N/A (null) | N/A (null) | N/A (null) | N/A (null) | N/A (null) | N/A (null) | N/A (null) | N/A (null) | N/A (null) | N/A (null) | N/A (null) |")
            continue
        samples = []
        if isinstance(go_rec.get("baseline"), dict):
            samples.append(go_rec["baseline"])
        samples.extend(go_rec.get("group_samples") or [])
        for sp in samples:
            lines.append(
                f"| `{ver}` | `{sp.get('label')}` | {_fmt_mib(sp.get('heap_alloc_bytes'))} | "
                f"{_fmt_int(sp.get('heap_objects'))} | {_fmt_int(sp.get('goroutines'))} | {_fmt_int(sp.get('fd_count'))} | "
                f"{_fmt_int(sp.get('active_surfaces'))} | {_fmt_int(sp.get('active_subscriptions'))} | "
                f"{_fmt_int(sp.get('pty_readers'))} | {_fmt_int(sp.get('web_bindings'))} | "
                f"{_fmt_int(sp.get('active_timers'))} | {_fmt_int(sp.get('active_leases'))} | "
                f"{_fmt_int(sp.get('destroyed_reachable_views'))} |"
            )
    lines.append("")

    lines.append("## 4. T10-M 真实 120Hz 前台屏幕呈现签收声明（不可由自动化替代）")
    lines.append("")
    lines.append(f"> **显式声明**：{T10M_DECLARATION}")
    lines.append("")
    lines.append("- [ ] **T10-M 真机前台 120Hz 签收**：待在配备 ProMotion / 120Hz 前台可视窗口的真机上对 `scroll_1000_items`、`terminal_high_freq_resize`、`gallery_1000_thumbs_zoom` 单独采集真实屏幕呈现帧率、GPU 耗时与连续掉帧率后人工补录签收。")
    lines.append("")
    return "\n".join(lines)


def parse_args(argv: Optional[list[str]] = None) -> argparse.Namespace:
    ap = argparse.ArgumentParser(
        description="Plume T10（三版本自动化帧工作耗时）与 T11（3×20 轮内存/资源回收 + 进程级 RSS/Private/FD）对照基准驱动",
    )
    ap.add_argument(
        "--out",
        required=True,
        help="仓外证据输出目录（例如 $PLUME_UI_EVIDENCE/perf；严禁指向仓库内路径）",
    )
    ap.add_argument(
        "--mode",
        choices=("all", "t10", "t11"),
        default="all",
        help="执行模式：all（默认，同时跑 T10 与 T11）、t10 或 t11",
    )
    ap.add_argument(
        "--baselines",
        default="c9e681b7,6dc16f93",
        help="逗号分隔的历史对比基线 commit 列表（默认 c9e681b7,6dc16f93；传空串则仅测 HEAD）",
    )
    ap.add_argument(
        "--quick",
        action="store_true",
        default=False,
        help="自检短轮次模式（默认关闭；正式验收严禁开启，需 100%% 跑满 §7.3 足时轮次）",
    )
    ap.add_argument(
        "--scenarios",
        default=None,
        help="可选逗号分隔的 T10 场景过滤（默认覆盖全部 9 个场景）",
    )
    ap.add_argument(
        "--skip-e2e-proc",
        action="store_true",
        default=False,
        help="可选跳过后台 -tags=e2e 进程级内存采集（默认执行完整进程 RSS/Footprint/FD 采集）",
    )
    ap.add_argument(
        "--timeout-sec",
        type=int,
        default=3600,
        help="单个版本 Go 基准执行超时时间（秒，默认 3600）",
    )
    return ap.parse_args(argv)


def main(argv: Optional[list[str]] = None) -> int:
    args = parse_args(argv)
    out_dir = _ensure_outside_repo(Path(args.out), REPO_ROOT)
    out_dir.mkdir(parents=True, exist_ok=True)
    raw_root = out_dir / "raw"
    raw_root.mkdir(parents=True, exist_ok=True)

    baselines = [b.strip() for b in (args.baselines or "").split(",") if b.strip()]
    versions_order = [*baselines, "HEAD"]
    scenarios_list = list(ALL_T10_SCENARIOS)
    if args.scenarios is not None and args.scenarios.strip():
        wanted: list[str] = []
        for raw_sc in args.scenarios.split(","):
            name = raw_sc.strip()
            if name and name not in wanted:
                wanted.append(name)
        known = [s for s in ALL_T10_SCENARIOS if s in wanted]
        unknown = [s for s in wanted if s not in ALL_T10_SCENARIOS]
        scenarios_list = known + unknown

    meta = collect_machine_meta(REPO_ROOT, args.mode, args.quick, baselines)

    t10_versions: dict[str, dict[str, Any]] = {}
    t11_versions: dict[str, dict[str, Any]] = {}
    t10_raw_map: dict[str, Optional[dict[str, Any]]] = {}

    # 1. 逐个在只读隔离临时 worktree 中执行历史基线采集，退出上下文即强制清理。
    for base_ref in baselines:
        print(f"[bench] 准备隔离临时 worktree 基线: {base_ref}", flush=True)
        ver_raw_dir = raw_root / base_ref
        try:
            with TemporaryWorktree(REPO_ROOT, base_ref) as wt:
                assert wt.path is not None
                b_t10, b_t11, b_err = run_baseline_go_bench(
                    wt.path,
                    base_ref,
                    ver_raw_dir,
                    mode=args.mode,
                    quick=args.quick,
                    scenarios=args.scenarios,
                    timeout_sec=args.timeout_sec,
                )
                proc_mem = None
                if args.mode in ("all", "t11") and not args.skip_e2e_proc:
                    proc_mem = run_e2e_process_memory_probe(wt.path, base_ref, args.quick)
                t10_raw_map[base_ref] = b_t10
                t10_versions[base_ref] = {
                    "commit": wt.resolved_sha,
                    "go_bench": b_t10,
                    "error": b_err,
                }
                t11_versions[base_ref] = {
                    "commit": wt.resolved_sha,
                    "go_reclaim": b_t11,
                    "process_memory": proc_mem,
                    "error": b_err,
                }
        except Exception as exc:
            t10_raw_map[base_ref] = None
            t10_versions[base_ref] = {"commit": base_ref, "go_bench": None, "error": str(exc)}
            t11_versions[base_ref] = {
                "commit": base_ref,
                "go_reclaim": None,
                "process_memory": None,
                "error": str(exc),
            }

    # 2. 执行交付版 HEAD 采集。
    print("[bench] 执行交付版 HEAD 基准采集", flush=True)
    head_raw_dir = raw_root / "head"
    h_t10, h_t11, h_err = run_head_go_bench(
        REPO_ROOT,
        head_raw_dir,
        mode=args.mode,
        quick=args.quick,
        scenarios=args.scenarios,
        timeout_sec=args.timeout_sec,
    )
    head_proc_mem = None
    if args.mode in ("all", "t11") and not args.skip_e2e_proc:
        head_proc_mem = run_e2e_process_memory_probe(REPO_ROOT, "HEAD", args.quick)
    t10_raw_map["HEAD"] = h_t10
    t10_versions["HEAD"] = {
        "commit": meta["head_commit"],
        "go_bench": h_t10,
        "error": h_err,
    }
    t11_versions["HEAD"] = {
        "commit": meta["head_commit"],
        "go_reclaim": h_t11,
        "process_memory": head_proc_mem,
        "error": h_err,
    }

    comparison = (
        build_t10_comparison(versions_order, t10_raw_map, scenarios_list)
        if args.mode in ("all", "t10")
        else []
    )
    overall_pass, head_t10_pass, head_t11_pass, failure_reasons = evaluate_overall_verdict(
        mode=args.mode,
        baselines=baselines,
        versions_order=versions_order,
        scenarios_list=scenarios_list,
        skip_e2e_proc=args.skip_e2e_proc,
        t10_versions=t10_versions,
        t11_versions=t11_versions,
        comparison=comparison,
    )

    t10_report = {
        "meta": meta,
        "versions_order": versions_order,
        "requested_scenarios": scenarios_list,
        "versions": t10_versions,
        "comparison": comparison,
        "head_pass": head_t10_pass,
        "overall_pass": overall_pass,
        "failure_reasons": failure_reasons,
    }
    t11_report = {
        "meta": meta,
        "versions_order": versions_order,
        "versions": t11_versions,
        "head_pass": head_t11_pass,
        "overall_pass": overall_pass,
        "failure_reasons": failure_reasons,
    }

    (out_dir / "t10_report.json").write_text(
        json.dumps(t10_report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
    )
    (out_dir / "t11_report.json").write_text(
        json.dumps(t11_report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
    )
    summary_md = render_summary_markdown(
        meta,
        versions_order,
        t10_report,
        t11_report,
        overall_pass=overall_pass,
        failure_reasons=failure_reasons,
    )
    (out_dir / "perf_summary.md").write_text(summary_md, encoding="utf-8")

    print(f"[bench] 报告已写入仓外目录: {out_dir}", flush=True)
    print(f"  - {out_dir / 't10_report.json'}", flush=True)
    print(f"  - {out_dir / 't11_report.json'}", flush=True)
    print(f"  - {out_dir / 'perf_summary.md'}", flush=True)

    if not overall_pass:
        print("[bench] 总体门禁 FAIL:", file=sys.stderr, flush=True)
        for reason in failure_reasons:
            print(f"  - {reason}", file=sys.stderr, flush=True)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
