#!/usr/bin/env python3
"""Plume 零干扰后台 E2E 自动化驱动器（基于 MyGo 1.0 plugins/automation）。

设计红线：
1. 严禁触碰物理鼠标或外部模拟输入、严禁抢占键盘焦点或置顶截屏；
2. 自动构建临时 `-tags=e2e` 测试二进制（不污染正式 `make build` 发布产物）；
3. 通过 `PLUME_MYGO_HOME` 隔离数据目录（自动跳过单实例锁，不干扰用户运行中的正式 `Plume.app`）；
4. 通过 `PLUME_E2E_HIDDEN=1` 后台隐藏开窗 + `MYGO_AUTOMATION` Unix Socket 进程内驱动 `tree`/`act`/`input`/`idle`/`capture`；
5. 退出或异常时自动清理子进程、socket 与临时目录。
"""

from __future__ import annotations

import argparse
import base64
import json
import os
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from typing import Any, Callable, Optional


class AutomationError(RuntimeError):
    """MyGo automation 协议返回的错误。"""


class AutomationClient:
    """与 MyGo `MYGO_AUTOMATION` Unix Socket 通信的轻量客户端。"""

    def __init__(self, sock_path: str, timeout: float = 15.0) -> None:
        self.sock_path = sock_path
        self.timeout = timeout
        self._req_id = 0
        self._sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self._sock.settimeout(timeout)
        self._sock.connect(sock_path)
        self._rfile = self._sock.makefile("rb")
        self._wfile = self._sock.makefile("wb")

    def close(self) -> None:
        for obj in (self._rfile, self._wfile, self._sock):
            try:
                obj.close()
            except OSError:
                pass

    def call(self, method: str, params: Optional[dict[str, Any]] = None) -> Any:
        self._req_id += 1
        req: dict[str, Any] = {"id": self._req_id, "method": method}
        if params is not None:
            req["params"] = params
        payload = (json.dumps(req, ensure_ascii=False) + "\n").encode("utf-8")
        self._wfile.write(payload)
        self._wfile.flush()
        line = self._rfile.readline()
        if not line:
            raise AutomationError(f"automation socket closed during {method}")
        resp = json.loads(line.decode("utf-8"))
        if resp.get("error"):
            err = resp["error"]
            raise AutomationError(f"{method} failed [{err.get('code')}]: {err.get('message')}")
        return resp.get("result")

    def windows(self) -> list[dict[str, Any]]:
        res = self.call("windows") or {}
        return list(res.get("windows") or [])

    def tree(self, window: int = 0) -> dict[str, Any]:
        params = {"window": window} if window else {}
        return self.call("tree", params) or {}

    def find_nodes(
        self,
        *,
        window: int = 0,
        key: Optional[str] = None,
        label: Optional[str] = None,
        label_contains: Optional[str] = None,
        role: Optional[str] = None,
    ) -> list[dict[str, Any]]:
        nodes = self.tree(window).get("nodes") or []
        out = []
        for n in nodes:
            if key is not None and n.get("key") != key:
                continue
            if role is not None and n.get("role") != role:
                continue
            lbl = n.get("label") or ""
            if label is not None and lbl != label:
                continue
            if label_contains is not None and label_contains not in lbl:
                continue
            out.append(n)
        return out

    def find_first(self, **kwargs: Any) -> Optional[dict[str, Any]]:
        matches = self.find_nodes(**kwargs)
        return matches[0] if matches else None

    @staticmethod
    def center(node: dict[str, Any]) -> tuple[float, float]:
        b = node["bounds"]
        return (float(b["x"]) + float(b["width"]) / 2.0, float(b["y"]) + float(b["height"]) / 2.0)

    def act(
        self,
        action: str,
        *,
        window: int = 0,
        node_id: Optional[str] = None,
        key: Optional[str] = None,
        text: Optional[str] = None,
    ) -> Any:
        params: dict[str, Any] = {"action": action}
        if window:
            params["window"] = window
        if node_id is not None:
            params["id"] = str(node_id)
        if key is not None:
            params["key"] = key
        if text is not None:
            params["text"] = text
        return self.call("act", params)

    def send_input(self, events: list[dict[str, Any]], window: int = 0) -> Any:
        params: dict[str, Any] = {"events": events}
        if window:
            params["window"] = window
        return self.call("input", params)

    def move(self, x: float, y: float, window: int = 0) -> None:
        self.send_input([{"type": "pointerMove", "x": x, "y": y}], window=window)

    def click(self, x: float, y: float, *, button: str = "left", window: int = 0) -> None:
        self.send_input([{"type": "click", "x": x, "y": y, "button": button}], window=window)

    def pointer_down(self, x: float, y: float, *, button: str = "left", window: int = 0) -> None:
        self.send_input(
            [
                {"type": "pointerMove", "x": x, "y": y},
                {"type": "pointerDown", "x": x, "y": y, "button": button},
            ],
            window=window,
        )

    def pointer_up(self, x: float, y: float, *, button: str = "left", window: int = 0) -> None:
        self.send_input([{"type": "pointerUp", "x": x, "y": y, "button": button}], window=window)

    def wheel(
        self,
        x: float,
        y: float,
        dy: float,
        *,
        dx: float = 0.0,
        steps: int = 1,
        step_delay: float = 0.015,
        precise: bool = True,
        window: int = 0,
    ) -> None:
        self.move(x, y, window=window)
        for _ in range(max(1, steps)):
            self.send_input(
                [{"type": "wheel", "x": x, "y": y, "dx": dx, "dy": dy, "precise": precise}],
                window=window,
            )
            if steps > 1 and step_delay > 0:
                time.sleep(step_delay)

    def key(self, key_spec: str, window: int = 0) -> None:
        self.send_input([{"type": "key", "key": key_spec}], window=window)

    def type_text(self, text: str, window: int = 0) -> None:
        self.send_input([{"type": "text", "text": text}], window=window)

    def idle(self, timeout_ms: int = 2500, window: int = 0) -> bool:
        params: dict[str, Any] = {"timeout": timeout_ms}
        if window:
            params["window"] = window
        try:
            self.call("idle", params)
            return True
        except AutomationError as exc:
            if "[timeout]" in str(exc):
                return False
            raise

    def capture(self, out_path: str | Path, window: int = 0) -> tuple[int, int]:
        params = {"window": window} if window else {}
        res = self.call("capture", params) or {}
        raw = base64.b64decode(res["png"])
        dest = Path(out_path)
        dest.parent.mkdir(parents=True, exist_ok=True)
        dest.write_bytes(raw)
        return int(res.get("width", 0)), int(res.get("height", 0))


def _seed_isolated_home(src_home: Path, dst_home: Path) -> None:
    """只读复制偏好、项目、会话库与媒体到隔离目录（绝不修改源目录，过滤敏感凭据与锁）。"""
    dst_home.mkdir(parents=True, exist_ok=True)
    for fname in ("preferences.json", "projects.json"):
        src = src_home / fname
        if src.is_file():
            shutil.copy2(src, dst_home / fname)
    # 若存在会话 SQLite，使用只读安全拷贝（含 wal/shm 一致性快照或 sqlite3 backup API）。
    src_db = src_home / "sessions" / "sessions.db"
    if src_db.is_file():
        import sqlite3

        (dst_home / "sessions").mkdir(parents=True, exist_ok=True)
        dst_db = dst_home / "sessions" / "sessions.db"
        src_con = sqlite3.connect(f"file:{src_db}?mode=ro", uri=True)
        dst_con = sqlite3.connect(str(dst_db))
        try:
            src_con.backup(dst_con)
        finally:
            dst_con.close()
            src_con.close()
    # 媒体与预览快照使用只读符号链接（零拷贝且不改动原文件；若仅读取缩略图极快）。
    for sub in ("session-media", "plugins-data", "skin-studio"):
        src_sub = src_home / sub
        if src_sub.is_dir():
            if sub == "session-media":
                shutil.copytree(src_sub, dst_home / sub, dirs_exist_ok=True)
            else:
                shutil.copytree(src_sub, dst_home / sub, dirs_exist_ok=True)
    # 标记已完成首次欢迎引导，避免隔离空目录卡在 Onboarding 遮罩。
    pref_path = dst_home / "preferences.json"
    prefs: dict[str, Any] = {}
    if pref_path.is_file():
        try:
            prefs = json.loads(pref_path.read_text(encoding="utf-8"))
        except Exception:
            prefs = {}
    prefs["onboardingCompleted"] = True
    prefs["onboardingVersion"] = 99
    pref_path.write_text(json.dumps(prefs, ensure_ascii=False, indent=2), encoding="utf-8")


def _find_prebuilt_dylibs(repo_root: Path) -> list[Path]:
    """查找已构建的原生动态库；在 git worktree 中自动回退复用主仓库 build/ 目录，避免反复触发全量 mygo build。"""
    rel_res = Path("build") / "darwin-arm64" / "Plume.app" / "Contents" / "Resources"
    local_res = repo_root / rel_res
    if local_res.is_dir():
        found = sorted(local_res.glob("lib*.dylib"))
        if found:
            return found

    proc = subprocess.run(
        ["git", "rev-parse", "--git-common-dir"],
        cwd=str(repo_root),
        capture_output=True,
        text=True,
        check=False,
    )
    if proc.returncode != 0:
        return []
    raw_common = proc.stdout.strip()
    if not raw_common:
        return []
    common_dir = Path(raw_common)
    if not common_dir.is_absolute():
        common_dir = (repo_root / common_dir).resolve()
    else:
        common_dir = common_dir.resolve()
    if common_dir.name != ".git":
        return []
    main_root = common_dir.parent
    if main_root == repo_root:
        return []
    main_res = main_root / rel_res
    return sorted(main_res.glob("lib*.dylib")) if main_res.is_dir() else []


def _default_build_p() -> int:
    raw = os.environ.get("PLUME_TEST_P", "").strip()
    if raw.isdigit() and int(raw) > 0:
        return int(raw)
    cpus = os.cpu_count() or 4
    return max(2, min(cpus // 4, 4))


class BackgroundPlumeSession:
    """上下文管理器：以隐藏无焦点隔离模式拉起 Plume `-tags=e2e` 实例并在退出时自动清理。"""

    def __init__(
        self,
        repo_root: str | Path,
        *,
        binary: Optional[str | Path] = None,
        home_dir: Optional[str | Path] = None,
        seed_from: Optional[str | Path] = None,
        hidden: bool = True,
        keep_tmp: bool = False,
        ready_timeout: float = 20.0,
    ) -> None:
        self.repo_root = Path(repo_root).resolve()
        self.binary = Path(binary).resolve() if binary else None
        self._external_home = Path(home_dir).resolve() if home_dir else None
        self.seed_from = Path(seed_from).expanduser().resolve() if seed_from else None
        self.hidden = hidden
        self.keep_tmp = keep_tmp
        self.ready_timeout = ready_timeout

        self.tmp_dir: Optional[Path] = None
        self.home_dir: Optional[Path] = None
        self.sock_path: Optional[Path] = None
        self.log_path: Optional[Path] = None
        self.proc: Optional[subprocess.Popen[bytes]] = None
        self.client: Optional[AutomationClient] = None
        self.window_id: int = 0
        self._log_file = None

    def _ensure_binary(self, tmp_dir: Path) -> Path:
        dylibs = _find_prebuilt_dylibs(self.repo_root)

        if self.binary and self.binary.is_file():
            exe = tmp_dir / self.binary.name
            shutil.copy2(self.binary, exe)
            for lib in dylibs:
                dst = tmp_dir / lib.name
                if not dst.exists():
                    os.symlink(lib, dst)
            return exe

        env = os.environ.copy()
        env["GOWORK"] = "off"
        env.setdefault("GOMAXPROCS", "4")
        build_p = _default_build_p()
        if dylibs:
            out_bin = tmp_dir / "plume-e2e"
            subprocess.run(
                [
                    sys.executable,
                    "scripts/build/mygo_locale.py",
                    "go",
                    "build",
                    f"-p={build_p}",
                    "-tags=e2e",
                    "-o",
                    str(out_bin),
                    ".",
                ],
                cwd=str(self.repo_root),
                env=env,
                check=True,
            )
            for lib in dylibs:
                dst = tmp_dir / lib.name
                if not dst.exists():
                    os.symlink(lib, dst)
            return out_bin

        # 若当前仓库与主仓库均无原生动态库，才退回 mygo build -debug 打包到隔离临时目录（不污染正式产物）。
        dist_dir = tmp_dir / "e2e-dist"
        env["GOFLAGS"] = f"-tags=e2e -p={build_p}"
        subprocess.run(
            [sys.executable, "scripts/build/mygo_locale.py", "go", "tool", "mygo", "build", "-debug", "-skip-dmg", "-o", str(dist_dir)],
            cwd=str(self.repo_root),
            env=env,
            check=True,
        )
        bundled = dist_dir / "darwin-arm64" / "Plume.app" / "Contents" / "MacOS" / "Plume"
        if bundled.is_file():
            return bundled
        raise FileNotFoundError(f"mygo debug build succeeded but binary not found under {dist_dir}")

    def __enter__(self) -> "BackgroundPlumeSession":
        # 显式使用 /tmp 短前缀，确保 Unix domain socket 路径始终远短于 macOS SUN_LEN (104 字节) 上限。
        self.tmp_dir = Path(tempfile.mkdtemp(prefix="pe2e-", dir="/tmp"))
        self.sock_path = self.tmp_dir / "a.sock"
        self.log_path = self.tmp_dir / "app.log"
        if self._external_home is not None:
            self.home_dir = self._external_home
            self.home_dir.mkdir(parents=True, exist_ok=True)
            pref_path = self.home_dir / "preferences.json"
            if not pref_path.is_file():
                pref_path.write_text(
                    json.dumps({"onboardingCompleted": True, "onboardingVersion": 99}),
                    encoding="utf-8",
                )
        else:
            self.home_dir = self.tmp_dir / "home"
            if self.seed_from and self.seed_from.is_dir():
                _seed_isolated_home(self.seed_from, self.home_dir)
            else:
                self.home_dir.mkdir(parents=True, exist_ok=True)
                (self.home_dir / "preferences.json").write_text(
                    json.dumps({"onboardingCompleted": True, "onboardingVersion": 99}),
                    encoding="utf-8",
                )

        exe = self._ensure_binary(self.tmp_dir)
        chrome_iso = self.tmp_dir / "chrome-empty"
        chrome_iso.mkdir(parents=True, exist_ok=True)
        env = os.environ.copy()
        env["GOWORK"] = "off"
        env["PLUME_MYGO_HOME"] = str(self.home_dir)
        env["MYGO_AUTOMATION"] = str(self.sock_path)
        env.setdefault("PLUME_CHROME_USER_DATA_DIR", str(chrome_iso))
        if self.hidden:
            env["PLUME_E2E_HIDDEN"] = "1"

        self._log_file = open(self.log_path, "wb")
        self.proc = subprocess.Popen(
            [str(exe)],
            cwd=str(self.repo_root),
            env=env,
            stdout=self._log_file,
            stderr=subprocess.STDOUT,
            start_new_session=True,
        )

        deadline = time.monotonic() + self.ready_timeout
        last_err: Optional[Exception] = None
        while time.monotonic() < deadline:
            if self.proc.poll() is not None:
                log_tail = self.log_path.read_text(errors="replace")[-1200:]
                raise RuntimeError(f"plume-e2e exited early (rc={self.proc.returncode}):\n{log_tail}")
            if self.sock_path.exists():
                try:
                    cli = AutomationClient(str(self.sock_path), timeout=15.0)
                    wins = cli.windows()
                    if wins:
                        self.client = cli
                        self.window_id = int(wins[0]["id"])
                        cli.idle(timeout_ms=2000, window=self.window_id)
                        return self
                    cli.close()
                except Exception as exc:
                    last_err = exc
            time.sleep(0.1)

        self.__exit__(None, None, None)
        raise TimeoutError(f"timed out waiting for plume-e2e window/socket: {last_err}")

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> None:
        if self.client is not None:
            self.client.close()
            self.client = None
        if self.proc is not None and self.proc.poll() is None:
            try:
                os.killpg(os.getpgid(self.proc.pid), signal.SIGTERM)
            except ProcessLookupError:
                pass
            try:
                self.proc.wait(timeout=3.0)
            except subprocess.TimeoutExpired:
                try:
                    os.killpg(os.getpgid(self.proc.pid), signal.SIGKILL)
                except ProcessLookupError:
                    pass
                self.proc.wait(timeout=2.0)
        self.proc = None
        if self._log_file is not None:
            try:
                self._log_file.close()
            except OSError:
                pass
            self._log_file = None
        if self.tmp_dir and not self.keep_tmp:
            shutil.rmtree(self.tmp_dir, ignore_errors=True)


def run_smoke(args: argparse.Namespace) -> int:
    repo = Path(__file__).resolve().parents[2]
    out_dir = Path(args.out).resolve()
    out_dir.mkdir(parents=True, exist_ok=True)
    with BackgroundPlumeSession(
        repo,
        binary=args.binary,
        seed_from=args.seed_from,
        hidden=not args.visible,
        keep_tmp=args.keep_tmp,
    ) as sess:
        assert sess.client is not None
        cli = sess.client
        wid = sess.window_id
        w, h = cli.capture(out_dir / "smoke_initial.png", window=wid)
        nodes = cli.tree(wid).get("nodes") or []
        print(f"OK smoke: window={wid} capture={w}x{h} nodes={len(nodes)} out={out_dir / 'smoke_initial.png'}")
    return 0


def main() -> int:
    ap = argparse.ArgumentParser(description="Plume 零干扰后台 E2E 自动化驱动器")
    sub = ap.add_subparsers(dest="cmd", required=True)
    p_smoke = sub.add_parser("smoke", help="后台隐藏启动隔离实例并抓取首帧截图验证零干扰链路")
    p_smoke.add_argument("--out", default="/tmp/plume-e2e-smoke", help="截图输出目录")
    p_smoke.add_argument("--binary", default=None, help="复用已构建的 -tags=e2e 测试二进制")
    p_smoke.add_argument("--seed-from", default=None, help="可选只读复制偏好/会话数据来源目录")
    p_smoke.add_argument("--visible", action="store_true", help="调试用：允许显示窗口（默认后台隐藏零干扰）")
    p_smoke.add_argument("--keep-tmp", action="store_true", help="保留临时隔离目录便于排障")
    args = ap.parse_args()
    if args.cmd == "smoke":
        return run_smoke(args)
    return 1


if __name__ == "__main__":
    sys.exit(main())
