#!/usr/bin/env python3
"""Plume 内置插件原生界面与真实浏览器零干扰后台 E2E 验收脚本（T07–T09）。

设计红线：
1. 绝对零干扰：复用 `scripts/e2e/bg_driver.py` 的 `BackgroundPlumeSession` 与 `AutomationClient`，
   以 `PLUME_E2E_HIDDEN=1` + 临时隔离 `PLUME_MYGO_HOME` + `MYGO_AUTOMATION` Unix Socket 进程内驱动，
   严禁抢占鼠标焦点、窗口置顶、系统截屏或读取用户真实 `~/.plume-mygo`；
2. 仅使用合成数据：全部会话、费用账本、Git 仓库、双隔离来源 HTTP 服务、PR Mock、本地 OpenAI 兼容
   Mock LLM、隔离 SSH TCP 测试端点与渐变 PNG 图片均在隔离临时目录内动态生成；
3. 不自造模拟驱动：驱动真实构建的 `-tags=e2e` Plume 二进制，经 `tree` / `act` / `input` /
   `wheel` / `idle` / `capture`（含 PNG 非纯黑非纯白与像素方差核验）及服务端访问审计闭环留证。

固定入口（与实施方案 §7.2 一致）：
    python3 scripts/e2e/builtin_views.py --suite all --out "$PLUME_UI_EVIDENCE/views"
"""

from __future__ import annotations

import argparse
import dataclasses
import hashlib
import http.server
import json
import math
import os
import re
import shutil
import socket
import socketserver
import sqlite3
import struct
import subprocess
import sys
import tempfile
import threading
import time
import traceback
import urllib.parse
import zlib
from pathlib import Path
from typing import Any, Callable, Optional

SCRIPT_DIR = Path(__file__).resolve().parent
REPO_ROOT = SCRIPT_DIR.parents[1]
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

from bg_driver import (  # noqa: E402
    AutomationClient,
    AutomationError,
    BackgroundPlumeSession,
    _default_build_p,
    _find_prebuilt_dylibs,
)


# 全部 27 个已静态登记的内置原生视图入口（V01–V25 + V15b PR 侧栏 + V13b subagent-delivery）。
BUILTIN_VIEW_CATALOG: list[dict[str, Any]] = [
    {"id": "V01", "plugin_id": "plume.worktree", "slot": "composer_chip", "slot_id": "worktree_chip", "web_slot": False},
    {"id": "V02", "plugin_id": "plume.worktree", "slot": "native_settings", "slot_id": "settings", "web_slot": False},
    {"id": "V03", "plugin_id": "plume.scheduled", "slot": "page", "slot_id": "scheduled", "web_slot": False},
    {"id": "V04", "plugin_id": "plume.review", "slot": "tool_card", "slot_id": "review-brief-card", "web_slot": False},
    {"id": "V05", "plugin_id": "plume.sessions", "slot": "tool_card", "slot_id": "send-message-card", "web_slot": False},
    {"id": "V06", "plugin_id": "plume.spawn-session", "slot": "request_card", "slot_id": "offer-request", "web_slot": False},
    {"id": "V07", "plugin_id": "plume.spawn-session", "slot": "tool_card", "slot_id": "spawn-tool-card", "web_slot": False},
    {"id": "V08", "plugin_id": "plume.spawn-session", "slot": "composer_above", "slot_id": "spawn-composer-above", "web_slot": False},
    {"id": "V09", "plugin_id": "plume.side-chat", "slot": "panel", "slot_id": "side-chat", "web_slot": False},
    {"id": "V10", "plugin_id": "plume.side-chat", "slot": "tool_card", "slot_id": "dispatch-task-card", "web_slot": False},
    {"id": "V11", "plugin_id": "plume.side-chat", "slot": "native_settings", "slot_id": "settings", "web_slot": False},
    {"id": "V12", "plugin_id": "plume.subagents", "slot": "panel", "slot_id": "subagents", "web_slot": False},
    {"id": "V13", "plugin_id": "plume.subagents", "slot": "tool_card", "slot_id": "subagent-task-card", "web_slot": False},
    {"id": "V13b", "plugin_id": "plume.subagents", "slot": "agent_delivery", "slot_id": "subagent-delivery", "web_slot": False},
    {"id": "V14", "plugin_id": "plume.subagents", "slot": "native_settings", "slot_id": "settings", "web_slot": False},
    {"id": "V15", "plugin_id": "plume.pull-requests", "slot": "page", "slot_id": "pull-requests", "web_slot": False},
    {"id": "V15b", "plugin_id": "plume.pull-requests", "slot": "page_sidebar", "slot_id": "pull-requests-sidebar", "web_slot": False},
    {"id": "V16", "plugin_id": "plume.pull-requests", "slot": "native_settings", "slot_id": "settings", "web_slot": False},
    {"id": "V17", "plugin_id": "plume.image", "slot": "page", "slot_id": "gallery", "web_slot": False},
    {"id": "V18", "plugin_id": "plume.image", "slot": "tool_card", "slot_id": "image-card", "web_slot": False},
    {"id": "V19", "plugin_id": "plume.ssh", "slot": "page", "slot_id": "ssh", "web_slot": False},
    {"id": "V20", "plugin_id": "plume.ssh", "slot": "page_sidebar", "slot_id": "ssh-hosts", "web_slot": False},
    {"id": "V21", "plugin_id": "plume.preview", "slot": "tool_card", "slot_id": "preview-card", "web_slot": True},
    {"id": "V22", "plugin_id": "plume.preview", "slot": "panel", "slot_id": "preview-panel", "web_slot": True},
    {"id": "V23", "plugin_id": "plume.browser", "slot": "panel", "slot_id": "browser-panel", "web_slot": True},
    {"id": "V24", "plugin_id": "plume.browser", "slot": "native_settings", "slot_id": "browser-settings", "web_slot": False},
    {"id": "V25", "plugin_id": "plume.usage", "slot": "settings", "slot_id": "usage", "web_slot": False},
]


# ---------------------------------------------------------------------------
# 1. 纯标准库 PNG 生成与像素方差核验
# ---------------------------------------------------------------------------


def make_gradient_png(
    path: Path,
    width: int,
    height: int,
    c0: tuple[int, int, int],
    c1: tuple[int, int, int],
) -> None:
    """使用纯标准库生成多彩渐变 PNG，供画廊、工具卡与灯箱真实解码验证。"""
    path.parent.mkdir(parents=True, exist_ok=True)
    raw_rows = bytearray()
    for y in range(height):
        raw_rows.append(0)
        ty = y / max(1, height - 1)
        for x in range(width):
            tx = x / max(1, width - 1)
            r = int(c0[0] * (1.0 - tx) + c1[0] * tx)
            g = int(c0[1] * (1.0 - ty) + c1[1] * ty)
            b = int(c0[2] * (1.0 - 0.5 * (tx + ty)) + c1[2] * 0.5 * (tx + ty))
            raw_rows.extend((r & 0xFF, g & 0xFF, b & 0xFF, 255))

    def chunk(tag: bytes, data: bytes) -> bytes:
        crc = zlib.crc32(tag + data) & 0xFFFFFFFF
        return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", crc)

    ihdr = struct.pack(">IIBBBBB", width, height, 8, 6, 0, 0, 0)
    idat = zlib.compress(bytes(raw_rows), level=6)
    png = b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", ihdr) + chunk(b"IDAT", idat) + chunk(b"IEND", b"")
    path.write_bytes(png)


def verify_png(path: Path) -> dict[str, Any]:
    """核验 PNG 魔数头、IHDR 尺寸及解压采样亮度分布与方差，拦截纯黑/纯白/单色破损帧。"""
    data = path.read_bytes()
    if not data.startswith(b"\x89PNG\r\n\x1a\n"):
        raise AssertionError(f"{path.name}: invalid PNG signature")
    pos = 8
    width = height = bit_depth = color_type = 0
    idat_parts: list[bytes] = []
    while pos + 8 <= len(data):
        length, tag = struct.unpack(">I4s", data[pos : pos + 8])
        chunk_data = data[pos + 8 : pos + 8 + length]
        pos += 12 + length
        if tag == b"IHDR":
            width, height, bit_depth, color_type = struct.unpack(">IIBB", chunk_data[:10])
        elif tag == b"IDAT":
            idat_parts.append(chunk_data)
        elif tag == b"IEND":
            break
    if width <= 0 or height <= 0:
        raise AssertionError(f"{path.name}: invalid PNG dimensions {width}x{height}")
    bpp = {2: 3, 6: 4, 0: 1, 4: 2}.get(color_type, 4)
    if bit_depth != 8:
        raise AssertionError(f"{path.name}: unsupported PNG bit depth {bit_depth}")
    raw = zlib.decompress(b"".join(idat_parts))
    stride = width * bpp
    prev = bytearray(stride)
    lumas: list[int] = []
    buckets: set[tuple[int, int, int]] = set()
    step_y = max(1, height // 64)
    step_x = max(1, width // 64)
    offset = 0
    for y in range(height):
        flt = raw[offset]
        offset += 1
        row = bytearray(raw[offset : offset + stride])
        offset += stride
        if flt == 1:
            for i in range(bpp, stride):
                row[i] = (row[i] + row[i - bpp]) & 0xFF
        elif flt == 2:
            for i in range(stride):
                row[i] = (row[i] + prev[i]) & 0xFF
        elif flt == 3:
            for i in range(stride):
                a = row[i - bpp] if i >= bpp else 0
                row[i] = (row[i] + ((a + prev[i]) >> 1)) & 0xFF
        elif flt == 4:
            for i in range(stride):
                a = row[i - bpp] if i >= bpp else 0
                b = prev[i]
                c = prev[i - bpp] if i >= bpp else 0
                p = a + b - c
                pa, pb, pc = abs(p - a), abs(p - b), abs(p - c)
                pr = a if (pa <= pb and pa <= pc) else (b if pb <= pc else c)
                row[i] = (row[i] + pr) & 0xFF
        prev = row
        if y % step_y == 0:
            for x in range(0, width, step_x):
                idx = x * bpp
                r = row[idx]
                g = row[idx + 1] if bpp >= 3 else r
                b_ch = row[idx + 2] if bpp >= 3 else r
                luma = (77 * r + 150 * g + 29 * b_ch) >> 8
                lumas.append(luma)
                buckets.add((r >> 4, g >> 4, b_ch >> 4))

    min_luma = min(lumas) if lumas else 0
    max_luma = max(lumas) if lumas else 0
    mean_luma = sum(lumas) / max(1, len(lumas))
    variance = sum((v - mean_luma) ** 2 for v in lumas) / max(1, len(lumas))
    if max_luma <= 2:
        raise AssertionError(f"{path.name}: frame appears solid black (max_luma={max_luma})")
    if min_luma >= 253:
        raise AssertionError(f"{path.name}: frame appears solid white (min_luma={min_luma})")
    if len(buckets) < 2 or variance <= 0.1:
        raise AssertionError(
            f"{path.name}: frame appears uniform single color (buckets={len(buckets)}, variance={variance:.2f})"
        )
    return {
        "file": path.name,
        "width": width,
        "height": height,
        "bytes": len(data),
        "sha256": hashlib.sha256(data).hexdigest()[:16],
        "luma_range": [min_luma, max_luma],
        "mean_luma": round(mean_luma, 2),
        "luma_variance": round(variance, 2),
        "luma_stddev": round(math.sqrt(variance), 2),
        "color_buckets": len(buckets),
        "valid": True,
    }


# ---------------------------------------------------------------------------
# 2. 本地隔离测试服务（双来源 HTTP + PR Mock + OpenAI Mock LLM + SSH TCP）
# ---------------------------------------------------------------------------


class ServerAuditLog:
    """线程安全地记录所有隔离测试服务的请求与连接轨迹，用于双端断言与落盘取证。"""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._events: list[dict[str, Any]] = []

    def record(self, service: str, method: str, path: str, **extra: Any) -> None:
        item: dict[str, Any] = {
            "ts": round(time.time(), 3),
            "service": service,
            "method": method,
            "path": path,
        }
        item.update(extra)
        with self._lock:
            self._events.append(item)

    def events(self, service: Optional[str] = None, path_prefix: Optional[str] = None) -> list[dict[str, Any]]:
        with self._lock:
            out = list(self._events)
        if service is not None:
            out = [e for e in out if e.get("service") == service]
        if path_prefix is not None:
            out = [e for e in out if str(e.get("path", "")).startswith(path_prefix)]
        return out

    def count(self, service: str, path_prefix: Optional[str] = None) -> int:
        return len(self.events(service=service, path_prefix=path_prefix))


class _ThreadingHTTPServer(socketserver.ThreadingMixIn, http.server.HTTPServer):
    daemon_threads = True
    allow_reuse_address = True


class IsolatedTestServices:
    """管理全部本地环回隔离测试服务（Origin A/B、PR Mock、Mock LLM、SSH TCP 监听）。"""

    def __init__(self, audit: ServerAuditLog) -> None:
        self.audit = audit
        self._servers: list[Any] = []
        self._threads: list[threading.Thread] = []
        self._ssh_sock: Optional[socket.socket] = None
        self._ssh_stop = threading.Event()

        self.origin_a_port: int = 0
        self.origin_b_port: int = 0
        self.origin_c_port: int = 0
        self.pr_mock_port: int = 0
        self.llm_mock_port: int = 0
        self.ssh_mock_port: int = 0
        self.ssh_closed_port: int = 0

    @property
    def origin_a(self) -> str:
        return f"http://127.0.0.1:{self.origin_a_port}"

    @property
    def origin_b(self) -> str:
        # 严格使用 localhost 与独立端口，与 127.0.0.1:<p1> 构成浏览器规范的独立跨源 Origin。
        return f"http://localhost:{self.origin_b_port}"

    @property
    def origin_c(self) -> str:
        # 独立第三隔离 Origin，用于验证批准 Origin B 后未获授权目标 /forbidden 仍被严格拦截。
        return f"http://localhost:{self.origin_c_port}"

    @property
    def pr_base_url(self) -> str:
        return f"http://127.0.0.1:{self.pr_mock_port}"

    @property
    def llm_base_url(self) -> str:
        return f"http://127.0.0.1:{self.llm_mock_port}"

    def start(self) -> None:
        self.origin_b_port = self._start_origin_b()
        self.origin_c_port = self._start_origin_c()
        self.origin_a_port = self._start_origin_a()
        self.pr_mock_port = self._start_pr_mock()
        self.llm_mock_port = self._start_llm_mock()
        self.ssh_mock_port = self._start_ssh_mock()
        self.ssh_closed_port = self._reserve_closed_port()

    def stop(self) -> None:
        self._ssh_stop.set()
        if self._ssh_sock is not None:
            try:
                self._ssh_sock.close()
            except OSError:
                pass
            self._ssh_sock = None
        for srv in self._servers:
            try:
                srv.shutdown()
                srv.server_close()
            except Exception:
                pass
        self._servers.clear()

    def _start_http(self, handler_cls: type[http.server.BaseHTTPRequestHandler]) -> int:
        srv = _ThreadingHTTPServer(("127.0.0.1", 0), handler_cls)
        port = int(srv.server_address[1])
        t = threading.Thread(target=srv.serve_forever, daemon=True)
        t.start()
        self._servers.append(srv)
        self._threads.append(t)
        return port

    def _start_origin_a(self) -> int:
        audit = self.audit
        origin_b = self.origin_b

        class OriginAHandler(http.server.BaseHTTPRequestHandler):
            def log_message(self, fmt: str, *args: Any) -> None:
                return

            def _send(self, code: int, ctype: str, body: str) -> None:
                raw = body.encode("utf-8")
                self.send_response(code)
                self.send_header("Content-Type", ctype)
                self.send_header("Content-Length", str(len(raw)))
                self.send_header("Cache-Control", "no-store")
                self.end_headers()
                self.wfile.write(raw)

            def do_GET(self) -> None:
                parsed = urllib.parse.urlparse(self.path)
                audit.record(
                    "origin_a",
                    "GET",
                    parsed.path,
                    query=parsed.query,
                    host=self.headers.get("Host", ""),
                    origin=self.headers.get("Origin", ""),
                    referer=self.headers.get("Referer", ""),
                )
                if parsed.path in ("/", "/index.html"):
                    html = f"""<!doctype html>
<html lang="zh-CN">
<head><meta charset="utf-8"><title>Origin A Primary E2E</title>
<style>body{{font-family:sans-serif;background:#162032;color:#f3f6fc;padding:24px}}
.card{{background:#22324d;padding:16px;border-radius:10px}}a,button{{color:#7dd3fc}}</style>
</head>
<body>
  <div class="card">
    <h1 id="title-a">Origin A Primary Page</h1>
    <input id="a-input" type="text" value="origin-a-initial" />
    <p><a id="to-page2" href="/page2">Go to Page 2</a></p>
    <p><a id="to-origin-b" href="{origin_b}/restricted">Cross-Origin Link to B</a></p>
    <p><button id="open-popup" type="button" onclick="window.open('/popup-login','e2ePopup','width=420,height=320')">Open Login Popup</button></p>
    <div id="writeback-marker" data-state="initial">initial</div>
  </div>
  <script>
    fetch('/api/loaded?page=primary').catch(()=>{{}});
    window.__e2ePopupDone = function(token) {{
      document.getElementById('writeback-marker').textContent = 'writeback:' + token;
      document.getElementById('writeback-marker').dataset.state = 'done';
      return fetch('/api/writeback?token=' + encodeURIComponent(token)).catch(()=>{{}});
    }};
  </script>
</body></html>"""
                    self._send(200, "text/html; charset=utf-8", html)
                elif parsed.path == "/page2":
                    html = """<!doctype html>
<html><head><meta charset="utf-8"><title>Origin A Secondary E2E</title>
<style>body{font-family:sans-serif;background:#1d3528;color:#ecfdf5;padding:24px}</style>
</head><body>
  <h1 id="title-a2">Origin A Page 2</h1>
  <a id="back-home" href="/">Back Home</a>
  <script>fetch('/api/loaded?page=page2').catch(()=>{});</script>
</body></html>"""
                    self._send(200, "text/html; charset=utf-8", html)
                elif parsed.path == "/popup-login":
                    html = """<!doctype html>
<html><head><meta charset="utf-8"><title>Origin A Popup Login</title></head>
<body>
  <h1>Popup Login Complete</h1>
  <script>
    (function() {
      var hasOpener = Boolean(window.opener && typeof window.opener.__e2ePopupDone === 'function');
      var tasks = [fetch('/api/popup-done?ok=1&opener=' + (hasOpener ? '1' : '0')).catch(function(){})];
      if (hasOpener) {
        try {
          var p = window.opener.__e2ePopupDone('popup-ok');
          if (p && typeof p.then === 'function') {
            tasks.push(p.catch(function(){}));
          }
        } catch (e) {}
      }
      Promise.all(tasks).finally(function() {
        setTimeout(function() { window.close(); }, 180);
      });
      setTimeout(function() { window.close(); }, 900);
    })();
  </script>
</body></html>"""
                    self._send(200, "text/html; charset=utf-8", html)
                elif parsed.path.startswith("/api/"):
                    self._send(200, "application/json", json.dumps({"ok": True, "path": parsed.path}))
                else:
                    self._send(404, "text/plain", "not found")

        return self._start_http(OriginAHandler)

    def _start_origin_b(self) -> int:
        audit = self.audit

        class OriginBHandler(http.server.BaseHTTPRequestHandler):
            def log_message(self, fmt: str, *args: Any) -> None:
                return

            def _send(self, code: int, ctype: str, body: str) -> None:
                raw = body.encode("utf-8")
                self.send_response(code)
                self.send_header("Content-Type", ctype)
                self.send_header("Content-Length", str(len(raw)))
                self.send_header("Cache-Control", "no-store")
                self.end_headers()
                self.wfile.write(raw)

            def do_GET(self) -> None:
                parsed = urllib.parse.urlparse(self.path)
                audit.record(
                    "origin_b",
                    "GET",
                    parsed.path,
                    query=parsed.query,
                    host=self.headers.get("Host", ""),
                    origin=self.headers.get("Origin", ""),
                    referer=self.headers.get("Referer", ""),
                )
                if parsed.path == "/restricted":
                    html = """<!doctype html>
<html><head><meta charset="utf-8"><title>Origin B Restricted Target</title>
<style>body{font-family:sans-serif;background:#3b1d2e;color:#fdf2f8;padding:24px}</style>
</head><body>
  <h1 id="title-b">Origin B Restricted Page</h1>
  <input id="b-input" type="text" value="origin-b-value" />
  <div id="b-marker">origin-b-loaded</div>
  <script>fetch('/api/b-loaded?target=restricted').catch(()=>{});</script>
</body></html>"""
                    self._send(200, "text/html; charset=utf-8", html)
                elif parsed.path == "/forbidden":
                    self._send(200, "text/html; charset=utf-8", "<html><head><title>Origin B Forbidden</title></head><body>FORBIDDEN</body></html>")
                elif parsed.path.startswith("/api/"):
                    self._send(200, "application/json", json.dumps({"ok": True, "origin": "B"}))
                else:
                    self._send(200, "text/html; charset=utf-8", "<html><head><title>Origin B Home</title></head><body>Origin B</body></html>")

        return self._start_http(OriginBHandler)

    def _start_origin_c(self) -> int:
        audit = self.audit

        class OriginCHandler(http.server.BaseHTTPRequestHandler):
            def log_message(self, fmt: str, *args: Any) -> None:
                return

            def do_GET(self) -> None:
                parsed = urllib.parse.urlparse(self.path)
                audit.record(
                    "origin_c",
                    "GET",
                    parsed.path,
                    query=parsed.query,
                    host=self.headers.get("Host", ""),
                    origin=self.headers.get("Origin", ""),
                    referer=self.headers.get("Referer", ""),
                )
                body = "<html><head><title>Origin C Forbidden</title></head><body>FORBIDDEN_ORIGIN_C</body></html>".encode(
                    "utf-8"
                )
                self.send_response(200)
                self.send_header("Content-Type", "text/html; charset=utf-8")
                self.send_header("Content-Length", str(len(body)))
                self.send_header("Cache-Control", "no-store")
                self.end_headers()
                self.wfile.write(body)

        return self._start_http(OriginCHandler)

    def _start_pr_mock(self) -> int:
        audit = self.audit

        class PRMockHandler(http.server.BaseHTTPRequestHandler):
            def log_message(self, fmt: str, *args: Any) -> None:
                return

            def _send_json(self, code: int, obj: Any) -> None:
                raw = json.dumps(obj, ensure_ascii=False).encode("utf-8")
                self.send_response(code)
                self.send_header("Content-Type", "application/json; charset=utf-8")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

            def do_GET(self) -> None:
                parsed = urllib.parse.urlparse(self.path)
                audit.record("pr_mock", "GET", parsed.path, query=parsed.query)
                if parsed.path.endswith("/user"):
                    self._send_json(200, {"login": "e2e-reviewer", "name": "E2E Reviewer"})
                elif "search/issues" in parsed.path:
                    self._send_json(
                        200,
                        {
                            "total_count": 1,
                            "items": [
                                {
                                    "number": 42,
                                    "title": "feat(e2e): synthetic PR fixture",
                                    "state": "open",
                                    "html_url": f"http://127.0.0.1:{self.server.server_address[1]}/acme/plume/pull/42",
                                    "repository_url": f"http://127.0.0.1:{self.server.server_address[1]}/api/v3/repos/acme/plume",
                                    "user": {"login": "e2e-author"},
                                    "updated_at": "2026-12-14T10:00:00Z",
                                }
                            ],
                        },
                    )
                else:
                    self._send_json(200, {"ok": True})

            def do_POST(self) -> None:
                parsed = urllib.parse.urlparse(self.path)
                audit.record("pr_mock", "POST", parsed.path)
                self._send_json(201, {"id": 9001, "body": "recorded"})

        return self._start_http(PRMockHandler)

    def _start_llm_mock(self) -> int:
        audit = self.audit
        origin_a_getter = lambda: self.origin_a
        origin_b_getter = lambda: self.origin_b
        origin_c_getter = lambda: self.origin_c

        class MockLLMHandler(http.server.BaseHTTPRequestHandler):
            def log_message(self, fmt: str, *args: Any) -> None:
                return

            def do_GET(self) -> None:
                parsed = urllib.parse.urlparse(self.path)
                audit.record("llm_mock", "GET", parsed.path)
                raw = json.dumps({"object": "list", "data": [{"id": "e2e-mock", "object": "model"}]}).encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

            def do_POST(self) -> None:
                parsed = urllib.parse.urlparse(self.path)
                length = int(self.headers.get("Content-Length", "0") or "0")
                raw_body = self.rfile.read(length) if length > 0 else b"{}"
                try:
                    req = json.loads(raw_body.decode("utf-8", errors="replace"))
                except Exception:
                    req = {}
                messages = req.get("messages") or []
                last_role = messages[-1].get("role", "") if messages else ""
                last_user_text = ""
                for msg in reversed(messages):
                    if msg.get("role") == "user":
                        content = msg.get("content")
                        if isinstance(content, str):
                            last_user_text = content
                        elif isinstance(content, list):
                            last_user_text = " ".join(
                                str(p.get("text", "")) for p in content if isinstance(p, dict)
                            )
                        break

                advertised_tools: list[str] = []
                for td in req.get("tools") or []:
                    fn_name = str(((td or {}).get("function") or {}).get("name") or "")
                    if fn_name:
                        advertised_tools.append(fn_name)

                def _tool_matches(wire_name: str, canonical: str) -> bool:
                    if wire_name == canonical:
                        return True
                    # 匹配 llm.ToolNameCodec OpenAI wire 编码："plume.browser/browser_open" -> "plume_browser__browser_open_<8hex>"
                    prefix = re.sub(r"[^A-Za-z0-9_-]", "_", canonical.replace("/", "__"))[:55]
                    return wire_name == prefix or wire_name.startswith(prefix + "_")

                def _wire_tool_name(canonical: str) -> str:
                    for name in advertised_tools:
                        if _tool_matches(name, canonical):
                            return name
                    return canonical

                turn_tool_names: list[str] = []
                for msg in reversed(messages):
                    if msg.get("role") == "user":
                        break
                    if msg.get("role") == "assistant":
                        for tc in msg.get("tool_calls") or []:
                            fn_name = str(((tc or {}).get("function") or {}).get("name") or "")
                            if fn_name:
                                turn_tool_names.append(fn_name)

                audit.record(
                    "llm_mock",
                    "POST",
                    parsed.path,
                    last_role=last_role,
                    trigger=last_user_text[:240],
                )

                def _tool_call_chunks(cid: str, fn_name: str, args_obj: dict[str, Any]) -> list[dict[str, Any]]:
                    wire_name = _wire_tool_name(fn_name)
                    args_str = json.dumps(args_obj, ensure_ascii=False)
                    return [
                        {
                            "id": f"chatcmpl-{cid}",
                            "object": "chat.completion.chunk",
                            "choices": [
                                {
                                    "index": 0,
                                    "delta": {
                                        "role": "assistant",
                                        "tool_calls": [
                                            {
                                                "index": 0,
                                                "id": cid,
                                                "type": "function",
                                                "function": {"name": wire_name, "arguments": args_str},
                                            }
                                        ],
                                    },
                                    "finish_reason": None,
                                }
                            ],
                        },
                        {
                            "id": f"chatcmpl-{cid}",
                            "object": "chat.completion.chunk",
                            "choices": [{"index": 0, "delta": {}, "finish_reason": "tool_calls"}],
                        },
                    ]

                chunks: list[dict[str, Any]] = []
                if (
                    last_role == "tool"
                    and "E2E_TRIGGER_POPUP_A" in last_user_text
                    and any(_tool_matches(n, "plume.browser/browser_open") for n in turn_tool_names)
                    and not any(_tool_matches(n, "plume.browser/browser_act") for n in turn_tool_names)
                ):
                    call_id = f"call_popup_act_{int(time.time() * 1000)}"
                    chunks.extend(
                        _tool_call_chunks(
                            call_id,
                            "plume.browser/browser_act",
                            {"action": "click", "selector": "#open-popup"},
                        )
                    )
                elif last_role == "tool":
                    chunks.append(
                        {
                            "id": "chatcmpl-e2e-done",
                            "object": "chat.completion.chunk",
                            "choices": [
                                {"index": 0, "delta": {"role": "assistant", "content": "E2E tool round completed."}, "finish_reason": None}
                            ],
                        }
                    )
                    chunks.append(
                        {
                            "id": "chatcmpl-e2e-done",
                            "object": "chat.completion.chunk",
                            "choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}],
                        }
                    )
                elif "E2E_TRIGGER_OFFER" in last_user_text:
                    call_id = f"call_offer_{int(time.time() * 1000)}"
                    chunks.extend(
                        _tool_call_chunks(
                            call_id,
                            "plume.spawn-session/spawn_session",
                            {
                                "initiation": "offer",
                                "title": "E2E Offer Verification",
                                "prompt": "Run isolated E2E offer card verification.",
                            },
                        )
                    )
                elif "E2E_TRIGGER_POPUP_A" in last_user_text:
                    call_id = f"call_popup_open_{int(time.time() * 1000)}"
                    chunks.extend(
                        _tool_call_chunks(
                            call_id,
                            "plume.browser/browser_open",
                            {"url": f"{origin_a_getter()}/"},
                        )
                    )
                elif "E2E_TRIGGER_BROWSER_B" in last_user_text:
                    call_id = f"call_browser_{int(time.time() * 1000)}"
                    chunks.extend(
                        _tool_call_chunks(
                            call_id,
                            "plume.browser/browser_open",
                            {"url": f"{origin_b_getter()}/restricted"},
                        )
                    )
                elif "E2E_TRIGGER_BROWSER_EVAL_FORBIDDEN" in last_user_text:
                    call_id = f"call_eval_forbidden_{int(time.time() * 1000)}"
                    chunks.extend(
                        _tool_call_chunks(
                            call_id,
                            "plume.browser/browser_act",
                            {"action": "eval", "script": "fetch('/forbidden').then(r => r.status)"},
                        )
                    )
                elif "E2E_TRIGGER_BROWSER_ORIGIN_C_FORBIDDEN" in last_user_text:
                    call_id = f"call_origin_c_forbidden_{int(time.time() * 1000)}"
                    chunks.extend(
                        _tool_call_chunks(
                            call_id,
                            "plume.browser/browser_open",
                            {"url": f"{origin_c_getter()}/forbidden"},
                        )
                    )
                else:
                    chunks.append(
                        {
                            "id": "chatcmpl-e2e-echo",
                            "object": "chat.completion.chunk",
                            "choices": [
                                {"index": 0, "delta": {"role": "assistant", "content": "E2E isolated ack."}, "finish_reason": None}
                            ],
                        }
                    )
                    chunks.append(
                        {
                            "id": "chatcmpl-e2e-echo",
                            "object": "chat.completion.chunk",
                            "choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}],
                        }
                    )

                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream; charset=utf-8")
                self.send_header("Cache-Control", "no-cache")
                self.end_headers()
                for ch in chunks:
                    line = f"data: {json.dumps(ch, ensure_ascii=False)}\n\n".encode("utf-8")
                    self.wfile.write(line)
                self.wfile.write(b"data: [DONE]\n\n")
                self.wfile.flush()

        return self._start_http(MockLLMHandler)

    def _start_ssh_mock(self) -> int:
        srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        srv.bind(("127.0.0.1", 0))
        srv.listen(8)
        srv.settimeout(0.25)
        port = int(srv.getsockname()[1])
        self._ssh_sock = srv

        def _loop() -> None:
            while not self._ssh_stop.is_set():
                try:
                    conn, addr = srv.accept()
                except socket.timeout:
                    continue
                except OSError:
                    break
                self.audit.record("ssh_mock", "TCP_CONNECT", f"127.0.0.1:{port}", peer=str(addr))
                try:
                    conn.settimeout(1.0)
                    conn.sendall(b"SSH-2.0-PlumeE2EMock\r\n")
                    _ = conn.recv(256)
                except OSError:
                    pass
                finally:
                    try:
                        conn.close()
                    except OSError:
                        pass

        t = threading.Thread(target=_loop, daemon=True)
        t.start()
        self._threads.append(t)
        return port

    @staticmethod
    def _reserve_closed_port() -> int:
        s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        s.bind(("127.0.0.1", 0))
        port = int(s.getsockname()[1])
        s.close()
        return port


# ---------------------------------------------------------------------------
# 3. 合成数据夹具（临时 Git 仓库 + SQLite v6 + 插件存储 + 媒体/预览）
# ---------------------------------------------------------------------------


def build_temp_e2e_binary(repo_root: Path, out_dir: Path) -> Path:
    """在隔离临时目录构建单份 `-tags=e2e` 二进制并软链复用已有原生动态库。"""
    out_dir.mkdir(parents=True, exist_ok=True)
    dylibs = _find_prebuilt_dylibs(repo_root)
    env = os.environ.copy()
    env["GOWORK"] = "off"
    env.setdefault("GOMAXPROCS", "4")
    build_p = _default_build_p()

    if dylibs:
        out_bin = out_dir / "plume-e2e"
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
            cwd=str(repo_root),
            env=env,
            check=True,
        )
        for lib in dylibs:
            dst = out_dir / lib.name
            if not dst.exists():
                os.symlink(lib, dst)
        return out_bin

    dist_dir = out_dir / "e2e-dist"
    env["GOFLAGS"] = f"-tags=e2e -p={build_p}"
    subprocess.run(
        [
            sys.executable,
            "scripts/build/mygo_locale.py",
            "go",
            "tool",
            "mygo",
            "build",
            "-debug",
            "-skip-dmg",
            "-o",
            str(dist_dir),
        ],
        cwd=str(repo_root),
        env=env,
        check=True,
    )
    bundled = dist_dir / "darwin-arm64" / "Plume.app" / "Contents" / "MacOS" / "Plume"
    if not bundled.is_file():
        raise FileNotFoundError(f"built e2e binary missing under {dist_dir}")
    return bundled


def _run_git(cwd: Path, *args: str) -> str:
    env = os.environ.copy()
    env.update(
        {
            "GIT_AUTHOR_NAME": "Plume E2E",
            "GIT_AUTHOR_EMAIL": "e2e@example.invalid",
            "GIT_COMMITTER_NAME": "Plume E2E",
            "GIT_COMMITTER_EMAIL": "e2e@example.invalid",
        }
    )
    res = subprocess.run(
        ["git", *args],
        cwd=str(cwd),
        env=env,
        capture_output=True,
        text=True,
        check=True,
    )
    return res.stdout.strip()


@dataclasses.dataclass
class SyntheticFixtures:
    repo_dir: Path
    worktree_dir: Path
    project_id: str
    main_sid: str
    peer_sid: str
    child_sid: str
    subagent_sid: str
    empty_sid: str
    preview_snap_id: str
    image_media_ref: str


def seed_isolated_environment(
    home_dir: Path,
    tmp_root: Path,
    services: IsolatedTestServices,
    exe_path: Path,
) -> SyntheticFixtures:
    """初始化隔离 `PLUME_MYGO_HOME`、SQLite v6 会话库与全部 27 个入口所需的合成夹具。"""
    home_dir.mkdir(parents=True, exist_ok=True)
    repo_dir = tmp_root / "git-repo"
    repo_dir.mkdir(parents=True, exist_ok=True)

    # 1. 创建真实临时 Git 仓库 + 审阅意图文件 + 真实 git worktree。
    _run_git(repo_dir, "init", "-b", "main")
    (repo_dir / "README.md").write_text("# Synthetic E2E Repo\n", encoding="utf-8")
    (repo_dir / "app.go").write_text("package demo\n\nfunc Hello() string { return \"ok\" }\n", encoding="utf-8")
    review_dir = repo_dir / ".plume" / "review"
    review_dir.mkdir(parents=True, exist_ok=True)
    (review_dir / "intent.md").write_text(
        "# Review Intent\n\n- Scope: synthetic E2E brief verification\n- Files: app.go\n",
        encoding="utf-8",
    )
    _run_git(repo_dir, "add", ".")
    _run_git(repo_dir, "commit", "-m", "init synthetic e2e repo")

    wt_root = home_dir / "worktrees"
    wt_root.mkdir(parents=True, exist_ok=True)
    worktree_dir = wt_root / "wt-e2e-main"
    _run_git(repo_dir, "worktree", "add", "-b", "plume/session-e2e00001", str(worktree_dir), "main")

    project_id = "proj-e2e-001"
    main_sid = "e2e-views-main-001"
    peer_sid = "e2e-views-peer-002"
    child_sid = "e2e-views-child-003"
    subagent_sid = "e2e-subagent-child-004"
    empty_sid = "e2e-views-empty-005"
    preview_snap_id = "e2e-preview-001"
    now_ms = int(time.time() * 1000)

    # 2. 写基础偏好、项目列表与本地无密钥 Mock LLM Provider。
    # 刻意不覆写 sidebarTopNav / sidebarShortcuts，直接验收全新出厂默认侧栏呈现 scheduled / ssh / gallery。
    prefs = {
        "onboardingCompleted": True,
        "theme": "light",
        "reduceMotion": "off",
        "permissionMode": "ask",
        "model": "e2e-local/e2e-mock",
        "selectedProjectId": project_id,
    }
    (home_dir / "preferences.json").write_text(json.dumps(prefs, ensure_ascii=False, indent=2), encoding="utf-8")

    projects_doc = {
        "projects": [
            {
                "id": project_id,
                "name": "E2E Synthetic Repo",
                "path": str(repo_dir),
                "folders": [str(repo_dir)],
                "createdAt": now_ms - 120_000,
                "updatedAt": now_ms - 10_000,
            }
        ]
    }
    (home_dir / "projects.json").write_text(json.dumps(projects_doc, ensure_ascii=False, indent=2), encoding="utf-8")

    providers_doc = {
        "version": 1,
        "providers": [
            {
                "id": "e2e-local",
                "name": "E2E Local Mock",
                "api": "openai-chat-completions",
                "baseUrl": services.llm_base_url,
                "enabled": True,
                "models": [
                    {
                        "modelId": "e2e-mock",
                        "name": "E2E Mock Model",
                        "contextWindow": 128000,
                        "maxOutputTokens": 4096,
                        "supportsThinking": False,
                        "supportsImages": False,
                        "supportsTools": True,
                    }
                ],
            }
        ],
    }
    (home_dir / "providers.json").write_text(json.dumps(providers_doc, ensure_ascii=False, indent=2), encoding="utf-8")

    # 3. 写 Worktree 配置与会话映射（1 个活跃真实 worktree + 1 个建树错误样本供 V01 负例）。
    (wt_root / "worktree.json").write_text(
        json.dumps({"rootDir": str(wt_root), "fetchFirst": False, "autoClean": False, "keepLimit": 15}, indent=2),
        encoding="utf-8",
    )
    (wt_root / "sessions.json").write_text(
        json.dumps(
            {
                main_sid: {
                    "project": project_id,
                    "root": str(worktree_dir),
                    "cwd": str(worktree_dir),
                    "branch": "plume/session-e2e00001",
                    "base": "main",
                    "repoRoot": str(repo_dir),
                    "createdAt": now_ms - 60_000,
                    "updatedAt": now_ms - 15_000,
                },
                peer_sid: {
                    "project": project_id,
                    "root": "",
                    "cwd": str(repo_dir),
                    "branch": "",
                    "base": "main",
                    "repoRoot": str(repo_dir),
                    "error": "E2E synthetic worktree creation failure: branch already checked out",
                    "createdAt": now_ms - 55_000,
                    "updatedAt": now_ms - 15_000,
                },
            },
            ensure_ascii=False,
            indent=2,
        ),
        encoding="utf-8",
    )

    # 4. 首次静默启动初始化 SQLite v6 sessions.db。
    with BackgroundPlumeSession(REPO_ROOT, binary=exe_path, home_dir=home_dir, hidden=True) as init_sess:
        assert init_sess.client is not None
        init_sess.client.idle(timeout_ms=2000, window=init_sess.window_id)

    db_path = home_dir / "sessions" / "sessions.db"
    if not db_path.is_file():
        raise FileNotFoundError(f"expected Plume to initialize SQLite v6 at {db_path}")

    # 5. 生成渐变 PNG 媒体文件（供 V17 画廊谱系与 V18 生图工具卡使用）。
    media_dir = home_dir / "session-media" / main_sid
    img1_name = "e2e-gen-root.png"
    img2_name = "e2e-gen-child.png"
    make_gradient_png(media_dir / img1_name, 320, 240, (42, 118, 240), (242, 132, 64))
    make_gradient_png(media_dir / img2_name, 320, 240, (36, 196, 132), (144, 88, 232))
    media_ref_1 = f"media://{main_sid}/{img1_name}"
    media_ref_2 = f"media://{main_sid}/{img2_name}"

    # 画廊索引（同时写入旧路径种子与插件 KV，保障冷启动立即可见）。
    iso_now = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
    gallery_records = [
        {
            "id": "img-e2e-root",
            "kind": "drawn",
            "sessionId": main_sid,
            "sessionTitle": "E2E 27视图总控主会话",
            "projectName": "E2E Synthetic Repo",
            "toolCallId": "tc-image-ok",
            "prompt": "E2E synthetic sunrise geometric study",
            "model": "e2e-local/e2e-image",
            "modelName": "E2E Image Model",
            "aspectRatio": "4:3",
            "mediaPath": media_ref_1,
            "mediaType": "image/png",
            "width": 320,
            "height": 240,
            "createdAt": iso_now,
        },
        {
            "id": "img-e2e-child",
            "kind": "drawn",
            "sessionId": main_sid,
            "sessionTitle": "E2E 27视图总控主会话",
            "projectName": "E2E Synthetic Repo",
            "toolCallId": "tc-image-ok",
            "prompt": "E2E synthetic emerald variation edit",
            "model": "e2e-local/e2e-image",
            "modelName": "E2E Image Model",
            "aspectRatio": "4:3",
            "mediaPath": media_ref_2,
            "mediaType": "image/png",
            "width": 320,
            "height": 240,
            "parentImageId": "img-e2e-root",
            "sourceMedia": [media_ref_1],
            "createdAt": iso_now,
        },
    ]
    legacy_gallery_dir = home_dir / "image-gallery"
    legacy_gallery_dir.mkdir(parents=True, exist_ok=True)
    (legacy_gallery_dir / "index.json").write_text(
        json.dumps({"records": gallery_records}, ensure_ascii=False, indent=2),
        encoding="utf-8",
    )

    # 6. 写入定时任务种子（<home>/plugins/plume.scheduled/tasks.json，含 1 正常任务 + 1 未读失败任务）。
    sched_dir = home_dir / "plugins" / "plume.scheduled"
    sched_dir.mkdir(parents=True, exist_ok=True)
    (sched_dir / "tasks.json").write_text(
        json.dumps(
            {
                "version": 1,
                "tasks": [
                    {
                        "id": "sched-e2e-daily",
                        "name": "E2E 每日健康巡检",
                        "prompt": "检查合成测试目录状态并输出摘要",
                        "enabled": True,
                        "kind": "daily",
                        "dailyTime": "09:30",
                        "projectId": project_id,
                        "cwd": str(repo_dir),
                        "createdAt": now_ms - 86_400_000,
                        "updatedAt": now_ms - 3600_000,
                    },
                    {
                        "id": "sched-e2e-failed",
                        "name": "E2E 失败提醒回归任务",
                        "prompt": "模拟上次运行失败以验收未读红点与已读清理",
                        "enabled": False,
                        "kind": "interval",
                        "intervalMinutes": 60,
                        "projectId": project_id,
                        "cwd": str(repo_dir),
                        "lastStatus": "failed",
                        "lastError": "synthetic timeout",
                        "lastRunAt": now_ms - 1800_000,
                        "unseenFailure": True,
                        "createdAt": now_ms - 86_000_000,
                        "updatedAt": now_ms - 1800_000,
                    },
                ],
            },
            ensure_ascii=False,
            indent=2,
        ),
        encoding="utf-8",
    )

    # 7. 写入插件 KV 种子（plugin-data/<pluginID>/store.json）：spawnsession 关联 + PR 账号 + sidechat 设置。
    def write_plugin_store(plugin_id: str, obj: dict[str, Any]) -> None:
        p = home_dir / "plugin-data" / plugin_id / "store.json"
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(json.dumps(obj, ensure_ascii=False, indent=2), encoding="utf-8")

    write_plugin_store(
        "plume.spawn-session",
        {
            "settings": {"offers": True},
            "state": {
                "links": [
                    {
                        "childSessionId": child_sid,
                        "originSessionId": main_sid,
                        "name": "e2e-spawn-worker",
                        "title": "E2E 派生关联子会话",
                        "reportBack": True,
                        "useWorktree": False,
                        "createdAt": now_ms - 30_000,
                        "status": "idle",
                    }
                ]
            },
        },
    )
    write_plugin_store(
        "plume.side-chat",
        {
            "settings": {"defaultModelId": "", "confirmCloseTab": True},
        },
    )
    write_plugin_store(
        "plume.pull-requests",
        {
            "accounts": {
                "version": 1,
                "accounts": [
                    {
                        "id": "acct-e2e-gh",
                        "platform": "github",
                        "baseUrl": services.pr_base_url,
                        "label": "E2E Local Forge",
                        "username": "e2e-reviewer",
                        "displayName": "E2E Reviewer",
                        "enabled": True,
                        "createdAt": iso_now,
                        "updatedAt": iso_now,
                    }
                ],
            }
        },
    )

    # 8. 写入真实 Preview 制品快照（plugins-data/plume.preview/sessions/<main_sid>.json），
    # 严格绑定 bridge.js:92 的宿主真实 API `window.plume.tweak(schema, onChange)` 与 `window.plume.setState(...)`。
    preview_dir = home_dir / "plugins-data" / "plume.preview" / "sessions"
    preview_dir.mkdir(parents=True, exist_ok=True)
    preview_tweak_schema = {
        "groups": [
            {
                "id": "grp-visual",
                "title": "外观参数",
                "controls": [
                    {"key": "scale", "label": "缩放倍率", "type": "slider", "value": 1.0, "min": 0.5, "max": 2.0, "step": 0.1},
                    {"key": "highlight", "label": "高亮开关", "type": "toggle", "value": True},
                    {
                        "key": "mode",
                        "label": "配色方案",
                        "type": "select",
                        "value": "ocean",
                        "options": [
                            {"label": "Ocean", "value": "ocean"},
                            {"label": "Forest", "value": "forest"},
                        ],
                    },
                    {"key": "caption", "label": "标题文案", "type": "text", "value": "initial"},
                ],
            }
        ]
    }
    preview_tweak_schema_js = json.dumps(preview_tweak_schema, ensure_ascii=False)
    preview_html = f"""<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><title>E2E Tweakable Artifact</title>
<style>body{{font-family:sans-serif;background:#141a29;color:#e2e8f0;padding:18px}}
#badge{{display:inline-block;padding:6px 12px;border-radius:8px;background:#2563eb;color:#fff;font-weight:600}}</style>
</head><body>
  <h2>Interactive Preview Artifact</h2>
  <div id="badge">Scale: 1 / Highlight: true / Mode: ocean / Label: initial</div>
  <script>
    var TWEAK_SCHEMA = {preview_tweak_schema_js};
    var init = (window.plume && window.plume.state && typeof window.plume.state === "object") ? window.plume.state : {{}};
    window.__tweakState = {{
      scale: typeof init.scale === "number" ? init.scale : 1.0,
      highlight: typeof init.highlight === "boolean" ? init.highlight : true,
      mode: typeof init.mode === "string" ? init.mode : "ocean",
      caption: typeof init.caption === "string" ? init.caption : "initial",
      tweakApplyCount: typeof init.tweakApplyCount === "number" ? init.tweakApplyCount : 0,
      tweakReady: false
    }};
    function computeBadge(s) {{
      return "Scale: " + s.scale + " / Highlight: " + s.highlight + " / Mode: " + s.mode + " / Label: " + s.caption;
    }}
    function render(syncState) {{
      var s = window.__tweakState;
      var badgeText = computeBadge(s);
      document.getElementById("badge").textContent = badgeText;
      document.body.style.opacity = s.highlight ? "1" : "0.75";
      if (syncState && window.plume && typeof window.plume.setState === "function") {{
        window.plume.setState({{
          scale: s.scale,
          highlight: s.highlight,
          mode: s.mode,
          caption: s.caption,
          renderedBadge: badgeText,
          tweakApplyCount: s.tweakApplyCount,
          tweakReady: s.tweakReady
        }});
      }}
    }}
    if (window.plume && typeof window.plume.tweak === "function") {{
      var reg = window.plume.tweak(TWEAK_SCHEMA, function(values) {{
        Object.assign(window.__tweakState, values || {{}});
        window.__tweakState.tweakReady = true;
        window.__tweakState.tweakApplyCount = (window.__tweakState.tweakApplyCount || 0) + 1;
        render(true);
      }});
      var markReady = function() {{
        window.__tweakState.tweakReady = true;
        render(true);
      }};
      if (reg && typeof reg.then === "function") {{
        reg.then(markReady, markReady);
      }} else {{
        markReady();
      }}
    }}
    render(false);
  </script>
</body></html>"""
    preview_session_file = {
        "sessionId": main_sid,
        "snapshots": [
            {
                "id": preview_snap_id,
                "sessionId": main_sid,
                "title": "E2E 交互调参预览制品",
                "sourceKind": "html",
                "html": preview_html,
                "height": 340,
                "checked": True,
                "checkedOk": True,
                "published": True,
                "state": {
                    "scale": 1.0,
                    "highlight": True,
                    "mode": "ocean",
                    "caption": "initial",
                    "renderedBadge": "Scale: 1 / Highlight: true / Mode: ocean / Label: initial",
                    "tweakApplyCount": 0,
                    "tweakReady": False,
                },
                "tweak": preview_tweak_schema,
                "stateVersion": 1,
                "updatedAt": iso_now,
            }
        ],
    }
    (preview_dir / f"{main_sid}.json").write_text(
        json.dumps(preview_session_file, ensure_ascii=False, indent=2),
        encoding="utf-8",
    )

    # 9. 向 SQLite v6 sessions.db 写入 5 个合成会话、全部 7 类工具卡 + V13b 投递行 + spend 费用记录。
    con = sqlite3.connect(str(db_path))
    try:
        user_ver = con.execute("PRAGMA user_version").fetchone()[0]
        if int(user_ver) != 6:
            raise AssertionError(f"expected sessions.db schema v6, got v{user_ver}")
        con.execute("PRAGMA foreign_keys = ON")

        def insert_session(
            sid: str,
            title: str,
            cwd: str,
            *,
            parent_id: str = "",
            proj_id: str = "",
            pinned: bool = False,
            updated_offset: int = 0,
            msg_count: int = 2,
        ) -> None:
            summary: dict[str, Any] = {
                "id": sid,
                "title": title,
                "titleEdited": True,
                "cwd": cwd,
                "projectId": proj_id,
                "parentId": parent_id,
                "pinned": pinned,
                "messageCount": msg_count,
                "createdAt": now_ms - 90_000 - updated_offset,
                "updatedAt": now_ms - 5_000 - updated_offset,
            }
            con.execute(
                """INSERT OR REPLACE INTO sessions
                   (id, updated_at, summary, context, parent_id, project_id, owner, archived, pinned)
                   VALUES (?, ?, ?, NULL, ?, ?, '', 0, ?)""",
                (
                    sid,
                    summary["updatedAt"],
                    json.dumps(summary, ensure_ascii=False),
                    parent_id,
                    proj_id,
                    1 if pinned else 0,
                ),
            )
            con.execute("DELETE FROM records WHERE session_id = ?", (sid,))

        insert_session(main_sid, "E2E 27视图总控主会话", str(worktree_dir), proj_id=project_id, pinned=True, updated_offset=0, msg_count=10)
        insert_session(peer_sid, "E2E 对端会话目标", str(repo_dir), proj_id=project_id, updated_offset=2000, msg_count=2)
        insert_session(child_sid, "E2E 派生关联子会话", str(repo_dir), proj_id=project_id, updated_offset=4000, msg_count=2)
        insert_session(subagent_sid, "E2E 子智能体执行会话", str(repo_dir), parent_id=main_sid, proj_id=project_id, updated_offset=6000, msg_count=2)
        insert_session(empty_sid, "E2E 干净隔离空白会话", str(repo_dir), updated_offset=8000, msg_count=2)

        # 为主会话构造完整工具调用流（覆盖 V04/V05/V07/V10/V13/V13b/V18/V21 正反状态）。
        main_records: list[dict[str, Any]] = [
            {
                "role": "user",
                "content": [{"type": "text", "text": "展示全部内置原生工具卡片与投递行验收夹具"}],
                "timestamp": now_ms - 60_000,
            },
            {
                "role": "assistant",
                "content": [
                    {"type": "tool_use", "id": "tc-review-ok", "name": "review_brief", "input": {"background": "合成审阅背景", "files": ["app.go"], "focus": "边界校验"}},
                    {"type": "tool_use", "id": "tc-review-err", "name": "review_brief", "input": {"background": "坏路径测试"}},
                    {"type": "tool_use", "id": "tc-send-ok", "name": "send_message", "input": {"to": peer_sid, "message": "同步接口契约更新"}},
                    {"type": "tool_use", "id": "tc-send-fail", "name": "send_message", "input": {"to": "missing-session-404", "message": "发送给不存在的会话"}},
                    {"type": "tool_use", "id": "tc-spawn-prop", "name": "spawn_session", "input": {"title": "E2E 待确认提案", "prompt": "独立分支实现验证"}},
                    {"type": "tool_use", "id": "tc-spawn-started", "name": "spawn_session", "input": {"title": "E2E 已启动派生会话", "prompt": "查看派生结果"}},
                    {"type": "tool_use", "id": "tc-dispatch-ok", "name": "dispatch_task", "input": {"title": "E2E 派单任务", "instruction": "整理测试覆盖矩阵"}},
                    {"type": "tool_use", "id": "tc-dispatch-err", "name": "dispatch_task", "input": {"title": "E2E 失败派单", "instruction": "模拟派单失败恢复"}},
                    {"type": "tool_use", "id": "tc-subagent-local", "name": "task", "input": {"agent": "explore", "description": "本地子会话巡检"}},
                    {"type": "tool_use", "id": "tc-subagent-native", "name": "task", "input": {"agent": "general", "description": "引擎原生只读任务"}},
                    {"type": "tool_use", "id": "tc-image-ok", "name": "image_generate", "input": {"prompt": "E2E synthetic sunrise geometric study"}},
                    {"type": "tool_use", "id": "tc-image-err", "name": "image_generate", "input": {"prompt": "触发错误态样卡"}},
                    {"type": "tool_use", "id": "tc-preview-ok", "name": "preview", "input": {"title": "E2E 交互调参预览制品"}},
                    {"type": "tool_use", "id": "tc-preview-chkfail", "name": "preview", "input": {"title": "E2E 预检报错诊断卡", "check": True}},
                ],
                "stopReason": "tool_use",
                "timestamp": now_ms - 55_000,
            },
            {
                "role": "user",
                "content": [
                    {
                        "type": "tool_result",
                        "toolUseId": "tc-review-ok",
                        "name": "review_brief",
                        "content": "Review brief saved.",
                        "summary": "已生成审阅简报",
                        "details": {
                            "relPath": ".plume/review/intent.md",
                            "background": "合成审阅背景：验证内置插件原生视图恢复",
                            "files": ["app.go", "README.md"],
                            "fileCount": 2,
                            "focus": "生命周期与权限边界校验",
                            "hasApprovedPlan": True,
                            "approvedPlanTitle": "Stage 4 E2E Plan",
                        },
                    },
                    {
                        "type": "tool_result",
                        "toolUseId": "tc-review-err",
                        "name": "review_brief",
                        "isError": True,
                        "content": "intent path outside workspace",
                        "summary": "审阅简报写入失败",
                        "details": {"isError": True, "errorText": "intent path outside workspace"},
                    },
                    {
                        "type": "tool_result",
                        "toolUseId": "tc-send-ok",
                        "name": "send_message",
                        "content": "Delivered",
                        "summary": "已送达对端会话",
                        "details": {
                            "letterId": "ltr-e2e-001",
                            "fromSession": main_sid,
                            "toSession": peer_sid,
                            "toLabel": "E2E 对端会话目标",
                            "preview": "同步接口契约更新",
                            "body": "同步接口契约更新：请复核 27 个入口状态。",
                            "fate": "replied",
                        },
                    },
                    {
                        "type": "tool_result",
                        "toolUseId": "tc-send-fail",
                        "name": "send_message",
                        "isError": True,
                        "content": "target session not found",
                        "summary": "未送达",
                        "details": {
                            "letterId": "ltr-e2e-404",
                            "fromSession": main_sid,
                            "toSession": "missing-session-404",
                            "toLabel": "已失效目标",
                            "body": "发送给不存在的会话",
                            "fate": "undelivered",
                            "reason": "target_not_found",
                            "isError": True,
                        },
                    },
                    {
                        "type": "tool_result",
                        "toolUseId": "tc-spawn-prop",
                        "name": "spawn_session",
                        "content": "Proposal ready",
                        "summary": "待确认提案",
                        "details": {
                            "proposalId": "prop-e2e-001",
                            "initiation": "proposal",
                            "title": "E2E 待确认提案",
                            "prompt": "独立分支实现验证",
                            "originSessionId": main_sid,
                            "useWorktree": False,
                            "worktreeSupported": True,
                            "createdAt": now_ms - 50_000,
                            "status": "pending",
                        },
                    },
                    {
                        "type": "tool_result",
                        "toolUseId": "tc-spawn-started",
                        "name": "spawn_session",
                        "content": "Started child session",
                        "summary": "已开启派生会话",
                        "details": {
                            "proposalId": "prop-e2e-002",
                            "initiation": "proposal",
                            "title": "E2E 派生关联子会话",
                            "prompt": "查看派生结果",
                            "originSessionId": main_sid,
                            "startedSessionId": child_sid,
                            "createdAt": now_ms - 49_000,
                            "status": "started",
                            "startedStatus": "idle",
                        },
                    },
                    {
                        "type": "tool_result",
                        "toolUseId": "tc-dispatch-ok",
                        "name": "dispatch_task",
                        "content": "Awaiting destination",
                        "summary": "等待派单去向",
                        "details": {
                            "taskId": "disp-e2e-001",
                            "parentSessionId": main_sid,
                            "title": "E2E 派单任务",
                            "instruction": "整理测试覆盖矩阵并输出报告",
                            "status": "pending",
                            "peers": [{"id": peer_sid, "title": "E2E 对端会话目标"}],
                        },
                    },
                    {
                        "type": "tool_result",
                        "toolUseId": "tc-dispatch-err",
                        "name": "dispatch_task",
                        "isError": True,
                        "content": "dispatch failed: target busy",
                        "summary": "派单失败",
                        "details": {
                            "taskId": "disp-e2e-err",
                            "parentSessionId": main_sid,
                            "title": "E2E 失败派单",
                            "instruction": "模拟派单失败恢复",
                            "status": "error",
                            "errorText": "target session busy",
                        },
                    },
                    {
                        "type": "tool_result",
                        "toolUseId": "tc-subagent-local",
                        "name": "task",
                        "content": "Completed local subagent task",
                        "summary": "子智能体已完成",
                        "details": {
                            "taskId": "sa-e2e-local",
                            "parentSessionId": main_sid,
                            "childSessionId": subagent_sid,
                            "toolCallId": "tc-subagent-local",
                            "agent": "explore",
                            "description": "本地子会话巡检",
                            "state": "completed",
                            "origin": "local",
                            "resultText": "巡检完成，无异常。",
                        },
                    },
                    {
                        "type": "tool_result",
                        "toolUseId": "tc-subagent-native",
                        "name": "task",
                        "content": "Running provider native subagent",
                        "summary": "引擎原生只读任务",
                        "details": {
                            "taskId": "sa-e2e-native",
                            "parentSessionId": main_sid,
                            "childSessionId": "",
                            "toolCallId": "tc-subagent-native",
                            "agent": "general",
                            "description": "引擎原生只读任务",
                            "state": "running",
                            "origin": "provider_native",
                            "provider": "openai",
                            "currentActivity": "Reading files",
                        },
                    },
                    {
                        "type": "tool_result",
                        "toolUseId": "tc-image-ok",
                        "name": "image_generate",
                        "content": "Generated 1 image",
                        "summary": "已生成 1 张图片",
                        "details": {
                            "title": "E2E 生图样卡",
                            "prompt": "E2E synthetic sunrise geometric study",
                            "model": "e2e-local/e2e-image",
                            "modelName": "E2E Image Model",
                            "aspectRatio": "4:3",
                            "count": 1,
                            "mediaRefs": [media_ref_1],
                            "records": [gallery_records[0]],
                        },
                    },
                    {
                        "type": "tool_result",
                        "toolUseId": "tc-image-err",
                        "name": "image_generate",
                        "isError": True,
                        "content": "API key unauthorized",
                        "summary": "生图失败",
                        "details": {
                            "prompt": "触发错误态样卡",
                            "model": "e2e-local/e2e-image",
                            "count": 1,
                            "error": "API key unauthorized",
                            "errorInfo": {
                                "hint": "check-key",
                                "summary": "生图模型凭据无权限（E2E 合成错误）",
                                "detail": "HTTP 403 synthetic test error",
                            },
                        },
                    },
                    {
                        "type": "tool_result",
                        "toolUseId": "tc-preview-ok",
                        "name": "preview",
                        "content": "Published interactive preview",
                        "summary": "已发布交互预览",
                        "details": {
                            "snapshotId": preview_snap_id,
                            "title": "E2E 交互调参预览制品",
                            "sourceKind": "html",
                            "height": 340,
                            "checkedOk": True,
                            "published": True,
                        },
                    },
                    {
                        "type": "tool_result",
                        "toolUseId": "tc-preview-chkfail",
                        "name": "preview",
                        "isError": True,
                        "content": "Check found 1 exception",
                        "summary": "预检发现异常",
                        "details": {
                            "snapshotId": "e2e-preview-chkfail",
                            "title": "E2E 预检报错诊断卡",
                            "sourceKind": "html",
                            "height": 280,
                            "check": True,
                            "checkedOk": False,
                            "published": False,
                            "exceptions": ["ReferenceError: syntheticBrokenSymbol is not defined"],
                        },
                    },
                ],
                "timestamp": now_ms - 50_000,
            },
            # V13b 子智能体投递行记录（RecordDeliveryMeta）
            {
                "role": "user",
                "origin": "subagent",
                "fromPlugin": "plume.subagents",
                "delivery": {
                    "fromPlugin": "plume.subagents",
                    "kind": "subagent_report",
                    "sourceSession": subagent_sid,
                    "targetSession": main_sid,
                    "toolCallId": "tc-subagent-local",
                    "status": "done",
                    "summary": "E2E 子智能体巡检完成汇报",
                    "details": {
                        "reports": [
                            {
                                "taskId": "sa-e2e-local",
                                "sessionId": subagent_sid,
                                "agent": "explore",
                                "description": "本地子会话巡检",
                                "status": "done",
                            }
                        ]
                    },
                },
                "content": [
                    {
                        "type": "text",
                        "text": '<subagent_result task_id="sa-e2e-local" agent="explore" status="done">本地子会话巡检完成，确认零异常。</subagent_result>',
                    }
                ],
                "timestamp": now_ms - 45_000,
            },
            {
                "role": "assistant",
                "content": [{"type": "text", "text": "以上为全部 27 个内置原生入口的隔离合成测试记录。"}],
                "stopReason": "done",
                "timestamp": now_ms - 40_000,
            },
        ]
        for seq, rec in enumerate(main_records):
            con.execute(
                "INSERT INTO records (session_id, seq, body) VALUES (?, ?, ?)",
                (main_sid, seq, json.dumps(rec, ensure_ascii=False)),
            )

        for sid, text in (
            (peer_sid, "对端会话已就绪，等待消息跳转验收。"),
            (child_sid, "派生关联子会话已就绪，验证输入框上方关联条。"),
            (subagent_sid, "子智能体隔离执行记录：检查完成。"),
            (empty_sid, "干净隔离会话，用于 Browser / Offer / 空态验收。"),
        ):
            con.execute(
                "INSERT INTO records (session_id, seq, body) VALUES (?, 0, ?)",
                (sid, json.dumps({"role": "user", "content": [{"type": "text", "text": text}], "timestamp": now_ms - 30_000}, ensure_ascii=False)),
            )
            con.execute(
                "INSERT INTO records (session_id, seq, body) VALUES (?, 1, ?)",
                (sid, json.dumps({"role": "assistant", "content": [{"type": "text", "text": "已确认。"}], "stopReason": "done", "timestamp": now_ms - 25_000}, ensure_ascii=False)),
            )

        # 登记 media_refs，保证宿主媒体授权服务识别合成 PNG。
        con.execute(
            "INSERT OR REPLACE INTO media_refs (session_id, media_path) VALUES (?, ?)",
            (main_sid, media_ref_1),
        )
        con.execute(
            "INSERT OR REPLACE INTO media_refs (session_id, media_path) VALUES (?, ?)",
            (main_sid, media_ref_2),
        )

        # 写入 spend 费用账本（含 1 条归属已删除会话 ID 的记录，验证 V25 删会话后仍统计费用）。
        con.execute("DELETE FROM spend")
        spend_rows = [
            (main_sid, now_ms - 3600_000, "e2e-local", "e2e-mock", 4200, 1280, 800, 200, 0.042, 1, 1280, 920, 180, 1100, 240, 4200, 2, 3, 0, 140),
            (peer_sid, now_ms - 7200_000, "anthropic", "claude-synthetic", 6500, 2100, 1200, 300, 0.118, 1, 2100, 1450, 260, 1720, 410, 6500, 3, 4, 1, 310),
            ("deleted-session-999", now_ms - 86_400_000, "openai", "gpt-synthetic", 3100, 950, 400, 0, 0.031, 1, 950, 780, 150, 930, 0, 3100, 1, 2, 0, 90),
        ]
        for row in spend_rows:
            con.execute(
                """INSERT INTO spend (
                     session_id, ts, provider, model, input, output, cache_read, cache_write,
                     cost, priced, attempt_output, stream_ms, first_token_ms, duration_ms,
                     thinking_ms, prompt, turns, tools, tool_errors, tool_ms
                   ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)""",
                row,
            )
        con.commit()
    finally:
        con.close()

    return SyntheticFixtures(
        repo_dir=repo_dir,
        worktree_dir=worktree_dir,
        project_id=project_id,
        main_sid=main_sid,
        peer_sid=peer_sid,
        child_sid=child_sid,
        subagent_sid=subagent_sid,
        empty_sid=empty_sid,
        preview_snap_id=preview_snap_id,
        image_media_ref=media_ref_1,
    )


# ---------------------------------------------------------------------------
# 4. 控件树查询、交互与取证辅助器
# ---------------------------------------------------------------------------


class UIHelper:
    """封装基于 MyGo automation 协议的确定性查询、交互、焦点与抓帧取证原语。"""

    def __init__(self, cli: AutomationClient, main_wid: int, out_dir: Path) -> None:
        self.cli = cli
        self.main_wid = main_wid
        self.out_dir = out_dir
        self.frames: list[dict[str, Any]] = []
        self._frame_seq = 0

    def tree(self, wid: Optional[int] = None) -> dict[str, Any]:
        return self.cli.tree(self.main_wid if wid is None else wid)

    def nodes(self, wid: Optional[int] = None) -> list[dict[str, Any]]:
        return list(self.tree(wid).get("nodes") or [])

    def webview_nodes(self, wid: Optional[int] = None) -> list[dict[str, Any]]:
        return [n for n in self.nodes(wid) if bool(n.get("webView"))]

    def webview_count(self, wid: Optional[int] = None) -> int:
        return len(self.webview_nodes(wid))

    def focus_id(self, wid: Optional[int] = None) -> str:
        return str(self.tree(wid).get("focus") or "")

    def visible_labels(self, wid: Optional[int] = None, limit: int = 30) -> list[str]:
        out: list[str] = []
        seen: set[str] = set()
        for n in self.nodes(wid):
            lbl = str(n.get("label") or "").strip()
            if lbl and lbl not in seen:
                seen.add(lbl)
                out.append(lbl)
                if len(out) >= limit:
                    break
        return out

    def find_all(
        self,
        *,
        wid: Optional[int] = None,
        keys: tuple[str, ...] = (),
        key_prefixes: tuple[str, ...] = (),
        key_contains: tuple[str, ...] = (),
        labels: tuple[str, ...] = (),
        contains: tuple[str, ...] = (),
        role: Optional[str] = None,
        roles: tuple[str, ...] = (),
        prefer_roles: tuple[str, ...] = (),
    ) -> list[dict[str, Any]]:
        matches: list[dict[str, Any]] = []
        for n in self.nodes(wid):
            r = str(n.get("role") or "")
            if role is not None and r != role:
                continue
            if roles and r not in roles:
                continue
            k = str(n.get("key") or "")
            lbl = str(n.get("label") or "").strip()
            txt = str(n.get("text") or "").strip()
            val = str(n.get("value") or "").strip()
            ph = str(n.get("placeholder") or "").strip()
            hay = " ".join(x for x in (lbl, txt, val, ph) if x)
            hit = False
            if keys and k in keys:
                hit = True
            elif key_prefixes and any(k.startswith(p) for p in key_prefixes):
                hit = True
            elif key_contains and any(sub in k for sub in key_contains):
                hit = True
            elif labels and lbl in labels:
                hit = True
            elif contains and any(sub in hay for sub in contains):
                hit = True
            elif not (keys or key_prefixes or key_contains or labels or contains):
                hit = True
            if hit:
                matches.append(n)

        def _rank(node: dict[str, Any]) -> tuple[int, int, int, float]:
            k = str(node.get("key") or "")
            lbl = str(node.get("label") or "").strip()
            r = str(node.get("role") or "")
            b = node.get("bounds") or {}
            area = float(b.get("width", 0)) * float(b.get("height", 0))
            exact_k = 0 if (keys and k in keys) else 1
            exact_l = 0 if (labels and lbl in labels) else 1
            pref_r = 0 if (prefer_roles and r in prefer_roles) else (1 if r != "group" else 2)
            return (exact_k, exact_l, pref_r, area if area > 0 else 1e12)

        matches.sort(key=_rank)
        return matches

    def find(self, **kwargs: Any) -> Optional[dict[str, Any]]:
        res = self.find_all(**kwargs)
        return res[0] if res else None

    def wait_for(self, desc: str, timeout_s: float, fn: Callable[[], Any], interval: float = 0.08) -> Any:
        deadline = time.monotonic() + timeout_s
        last = None
        while time.monotonic() < deadline:
            last = fn()
            if last:
                return last
            time.sleep(interval)
        raise AssertionError(f"timeout waiting for {desc} (last={last!r})")

    def settle(self, wid: Optional[int] = None, timeout_ms: int = 1800) -> None:
        w = self.main_wid if wid is None else wid
        self.cli.idle(timeout_ms=timeout_ms, window=w)

    def tick_animation(self, wait_s: float = 0.35, wid: Optional[int] = None) -> None:
        """隐藏窗模式下 macOS 不会向不可见窗持续派发 CVDisplayLink，等待动画时长后发一次轻量指针移动以推进终态帧。"""
        w = self.main_wid if wid is None else wid
        if wait_s > 0:
            time.sleep(wait_s)
        try:
            self.cli.move(10, 10, window=w)
        except AutomationError:
            pass
        self.settle(w)

    def click(
        self,
        node: dict[str, Any],
        wid: Optional[int] = None,
        *,
        settle_after: bool = True,
    ) -> None:
        w = self.main_wid if wid is None else wid
        target = node
        states = target.get("states") or []
        b = target.get("bounds") or {}
        if "offscreen" in states or float(b.get("y", 0)) < 0:
            try:
                self.cli.act("scrollIntoView", window=w, node_id=str(target["id"]))
                self.settle(w)
                nid = str(target.get("id") or "")
                nkey = str(target.get("key") or "")
                refreshed = next(
                    (
                        n
                        for n in self.nodes(w)
                        if (nid and str(n.get("id") or "") == nid) or (nkey and str(n.get("key") or "") == nkey)
                    ),
                    None,
                )
                if refreshed is not None:
                    target = refreshed
                    states = target.get("states") or []
                    b = target.get("bounds") or {}
            except AutomationError:
                pass
        if (
            "offscreen" not in states
            and float(b.get("width", 0)) > 0
            and float(b.get("height", 0)) > 0
            and float(b.get("x", 0)) >= 0
            and float(b.get("y", 0)) >= 0
        ):
            cx, cy = self.cli.center(target)
            self.cli.move(cx, cy, window=w)
            self.cli.click(cx, cy, window=w)
        else:
            self.cli.act("press", window=w, node_id=str(target["id"]))
        if settle_after:
            self.settle(w)

    def set_text(self, node: dict[str, Any], text: str, *, submit_enter: bool = False, wid: Optional[int] = None) -> None:
        w = self.main_wid if wid is None else wid
        self.click(node, wid=w)
        try:
            self.cli.act("setValue", window=w, node_id=str(node["id"]), text=text)
        except AutomationError:
            self.cli.key("CmdOrCtrl+A", window=w)
            self.cli.key("Backspace", window=w)
            if text:
                self.cli.type_text(text, window=w)
        if submit_enter:
            self.cli.key("Enter", window=w)
        self.settle(w)

    def scroll_chat(self, dy: float, steps: int = 4, wid: Optional[int] = None) -> None:
        w = self.main_wid if wid is None else wid
        wins = self.cli.windows()
        bw, bh = 1240.0, 760.0
        for item in wins:
            if int(item["id"]) == w:
                cb = item.get("contentBounds") or {}
                bw = float(cb.get("width") or bw)
                bh = float(cb.get("height") or bh)
                break
        self.cli.wheel(bw * 0.52, bh * 0.52, dy, steps=steps, window=w)
        self.settle(w)

    def find_in_chat(self, desc: str, timeout_s: float = 6.0, **find_kwargs: Any) -> dict[str, Any]:
        """在对话流内查找控件；若未在当前可视窗口出现则按步滚动检索，超时直接抛出 AssertionError。"""
        hit = self.find(**find_kwargs)
        if hit is not None:
            return hit
        for dy in (420, 420, 420, -480, -480, -480):
            self.scroll_chat(dy, steps=3)
            hit = self.find(**find_kwargs)
            if hit is not None:
                return hit
        return self.wait_for(desc, timeout_s, lambda: self.find(**find_kwargs))

    def snap(self, name: str, wid: Optional[int] = None) -> dict[str, Any]:
        w = self.main_wid if wid is None else wid
        self._frame_seq += 1
        fname = f"{self._frame_seq:03d}_{name}.png"
        path = self.out_dir / fname
        self.cli.capture(path, window=w)
        meta = verify_png(path)
        meta["window_id"] = w
        self.frames.append(meta)
        return meta

    # --- 高层导航辅助 ---

    def open_settings(self) -> None:
        if self.find(keys=("settings-card",)) is None:
            btn = self.wait_for(
                "settings button in rail",
                5.0,
                lambda: self.find(keys=("btn-settings",))
                or self.find(labels=("设置", "Settings"), contains=("设置", "Settings")),
            )
            self.click(btn)
            self.tick_animation(0.32)
            self.wait_for("settings dialog open", 5.0, lambda: self.find(keys=("settings-card",)))
        self.settle()

    def close_settings(self) -> None:
        if self.find(keys=("settings-card",)) is not None:
            btn = self.find(keys=("settings-close",))
            if btn is not None:
                self.click(btn)
            else:
                self.cli.key("Escape", window=self.main_wid)
            self.tick_animation(0.30)
            self.wait_for("settings dialog closed", 5.0, lambda: self.find(keys=("settings-card",)) is None)
        self.settle()

    def open_settings_section(self, labels: tuple[str, ...], *, nav_key: Optional[str] = None) -> None:
        self.open_settings()

        def _find_nav() -> Optional[dict[str, Any]]:
            if nav_key:
                hit = self.find(keys=(nav_key,))
                if hit is not None:
                    return hit
            return self.find(labels=labels, contains=labels)

        nav = self.wait_for(f"settings nav item {nav_key or labels}", 5.0, _find_nav)
        # 左侧导航滚区底端项（如 snav-usage）可能半裁切于弹窗底边（不带 offscreen 标志），
        # 始终先 scrollIntoView 再用语义 press 触发，杜绝坐标点中弹窗外遮罩导致设置意外关闭。
        try:
            self.cli.act("scrollIntoView", window=self.main_wid, node_id=str(nav["id"]))
            self.settle()
        except AutomationError:
            pass
        self.cli.act("press", window=self.main_wid, node_id=str(nav["id"]))
        self.tick_animation(0.25)

    def go_home_and_select_session(self, title_sub: str) -> None:
        self.close_settings()
        home_btn = self.find(keys=("topnav-home-btn",)) or self.find(labels=("主页", "Home"))
        if home_btn is not None:
            self.click(home_btn)
            self.tick_animation(0.25)
        row = self.wait_for(
            f"sidebar session '{title_sub}'",
            6.0,
            lambda: self.find(contains=(title_sub,)),
        )
        self.click(row)
        self.tick_animation(0.25)

    def open_rail_page(self, labels: tuple[str, ...], *, slot_key_contains: Optional[str] = None) -> None:
        self.close_settings()

        def _find_rail() -> Optional[dict[str, Any]]:
            for n in self.nodes():
                if str(n.get("role") or "") != "button":
                    continue
                k = str(n.get("key") or "")
                # 仅匹配真实侧栏双入口（顶部胶囊 topnav-* 与快捷列表 shortcut-*），防止误点对话区横幅绕过侧栏注册校验。
                if not (k.startswith("topnav-") or k.startswith("shortcut-")):
                    continue
                if slot_key_contains and slot_key_contains in k:
                    return n
                lbl = str(n.get("label") or "").strip()
                if lbl in labels or any(sub in lbl for sub in labels):
                    return n
            return None

        btn = _find_rail()
        if btn is None:
            # 若当前处于带专属 page_sidebar 的独立页（如 SSH / PR），先回到主页恢复快捷列表再查找入口。
            home_btn = self.find(keys=("topnav-home-btn",)) or self.find(labels=("主页", "Home"))
            if home_btn is not None:
                self.click(home_btn)
                self.tick_animation(0.25)
        btn = self.wait_for(f"rail page button {slot_key_contains or labels}", 6.0, _find_rail)
        self.click(btn)
        self.tick_animation(0.35)

    def ensure_right_panel_open(self) -> None:
        self.close_settings()
        if self.find(keys=("panel-tabs-scroll",)) is None:
            toggle = self.wait_for("panel toggle button", 5.0, lambda: self.find(keys=("panel-toggle",)))
            self.click(toggle)
            self.tick_animation(0.40)
            self.wait_for("panel tabs scroll open", 5.0, lambda: self.find(keys=("panel-tabs-scroll",)))
        else:
            self.tick_animation(0.15)

    def launch_panel_from_start(self, labels: tuple[str, ...], *, slot_key_contains: Optional[str] = None) -> None:
        self.ensure_right_panel_open()

        def _find_quick() -> Optional[dict[str, Any]]:
            for n in self.nodes():
                k = str(n.get("key") or "")
                if not k.startswith("panel-start-item-"):
                    continue
                if slot_key_contains and slot_key_contains in k:
                    return n
                lbl = str(n.get("label") or "").strip()
                if lbl in labels or any(sub in lbl for sub in labels):
                    return n
            return None

        quick = _find_quick()
        if quick is None:
            add_btn = self.find(keys=("panel-add-tab",)) or self.find(
                key_contains=("panel-add",), labels=("新建标签", "New tab", "Add panel", "打开新面板")
            )
            if add_btn is not None:
                self.click(add_btn)
                self.tick_animation(0.35)
        quick = self.wait_for(f"panel start quick entry {slot_key_contains or labels}", 6.0, _find_quick)
        self.click(quick)
        self.tick_animation(0.40)

    def wait_agent_idle(self, timeout_s: float = 10.0) -> None:
        def _is_idle() -> bool:
            btn = self.find(key_contains=("send-stop",))
            if btn is None:
                return True
            lbl = str(btn.get("label") or "").strip().lower()
            return "stop" not in lbl and "停止" not in lbl

        self.wait_for("agent turn idle", timeout_s, _is_idle)
        self.settle()

    def send_chat_prompt(self, prompt_text: str) -> None:
        comp = self.wait_for(
            "chat composer text field",
            6.0,
            lambda: self.find(role="textField", key_contains=("composer",))
            or self.find(role="textField", contains=("输入", "Message", "Ask", "发消息")),
        )
        self.set_text(comp, prompt_text, submit_enter=True)
        self.settle()


# ---------------------------------------------------------------------------
# 5. 套件执行器：views (27 入口) / matrix (T07 + T07-M) / browser (T08) / preview (T09)
# ---------------------------------------------------------------------------


# 仅允许纯观测性信息字段为 False 而不触发失败（绝不允许任何验收布尔断言为 False 却通过）。
_INFO_ONLY_BOOL_KEYS = frozenset({"blur_paused_observed_in_hidden_mode"})


def _run_case(
    ui_h: UIHelper,
    name: str,
    fn: Callable[[], dict[str, Any]],
    *,
    frame_name: str,
    expect_zero_webview: bool = False,
) -> dict[str, Any]:
    nodes_before = len(ui_h.nodes())
    try:
        details = fn()
        if not isinstance(details, dict):
            raise AssertionError(f"{name}: case returned non-dict details: {details!r}")
        failed_bools = [
            k
            for k, v in details.items()
            if isinstance(v, bool) and (not v) and k not in _INFO_ONLY_BOOL_KEYS
        ]
        if failed_bools:
            raise AssertionError(
                f"{name}: boolean assertion(s) evaluated to False: {', '.join(failed_bools)} (details={details!r})"
            )
        ui_h.settle()
        nodes_after = len(ui_h.nodes())
        wv_count = ui_h.webview_count()
        if expect_zero_webview and wv_count != 0:
            raise AssertionError(f"{name}: expected 0 webView nodes on native business view, got {wv_count}")
        frame = ui_h.snap(frame_name)
        return {
            "name": name,
            "passed": True,
            "nodes_before": nodes_before,
            "nodes_after": nodes_after,
            "focus_id": ui_h.focus_id(),
            "webview_count": wv_count,
            "key_labels": ui_h.visible_labels(limit=16),
            "frame": frame,
            "details": details,
        }
    except Exception as exc:
        err_frame: Optional[dict[str, Any]] = None
        try:
            err_frame = ui_h.snap(f"{frame_name}_err")
        except Exception:
            pass
        return {
            "name": name,
            "passed": False,
            "nodes_before": nodes_before,
            "nodes_after": len(ui_h.nodes()) if ui_h else 0,
            "focus_id": ui_h.focus_id(),
            "webview_count": ui_h.webview_count(),
            "error": str(exc),
            "traceback_tail": traceback.format_exc().splitlines()[-4:],
            "frame": err_frame,
        }


def run_views_suite(
    ui_h: UIHelper,
    fixtures: SyntheticFixtures,
    services: IsolatedTestServices,
    home_dir: Path,
) -> dict[str, Any]:
    """执行全部 27 个内置原生入口的正向与失败/取消/边界验收。"""
    entries_out: list[dict[str, Any]] = []

    def record_view(
        vid: str,
        pos_name: str,
        pos_fn: Callable[[], dict[str, Any]],
        neg_name: str,
        neg_fn: Callable[[], dict[str, Any]],
    ) -> None:
        meta = next(x for x in BUILTIN_VIEW_CATALOG if x["id"] == vid)
        expect_zero = not bool(meta["web_slot"])
        pos = _run_case(ui_h, pos_name, pos_fn, frame_name=f"{vid.lower()}_pos", expect_zero_webview=expect_zero)
        neg = _run_case(ui_h, neg_name, neg_fn, frame_name=f"{vid.lower()}_neg", expect_zero_webview=expect_zero)
        ok = bool(pos["passed"] and neg["passed"])
        entries_out.append(
            {
                "id": vid,
                "plugin_id": meta["plugin_id"],
                "slot": meta["slot"],
                "slot_id": meta["slot_id"],
                "web_slot": meta["web_slot"],
                "status": "PASS" if ok else "FAIL",
                "non_web_webview_zero": (pos["webview_count"] == 0 and neg["webview_count"] == 0) if expect_zero else None,
                "positive": pos,
                "negative": neg,
            }
        )

    # --- V01: vcs/worktree composer_chip ---
    def v01_pos() -> dict[str, Any]:
        # 遵循 c9e681b7 极简主窗设计（worktree_topbar_visual_test.go:95-97 明确禁止主窗输入框挂载工作区顶条）：
        # 1) 在真实主窗通过 env-toggle 核验活跃工作树 env-git-branch（plume/session-e2e00001）与侧栏工作树会话行；
        # 2) 子进程运行真渲染单测 TestWorktreeTopbarVisualParity，实测 V01 BuildChip 点击菜单、暗黑切换与建树失败清错。
        ui_h.go_home_and_select_session("E2E 27视图总控主会话")
        sidebar_row = ui_h.wait_for(
            "V01 sidebar pinned session row",
            5.0,
            lambda: ui_h.find(keys=("pin-e2e-views-main-001-btn",))
            or ui_h.find(contains=("E2E 27视图总控主会话",)),
        )

        def _find_env_branch_node() -> Optional[dict[str, Any]]:
            for n in ui_h.nodes():
                k = str(n.get("key") or "")
                b = n.get("bounds") or {}
                hay = " ".join(str(n.get(f) or "") for f in ("label", "text", "value", "tooltip"))
                if k == "env-git-branch":
                    return n
                # env-git-branch 为只读文本行（无交互角色），MyGo 自动化树直接暴露右侧环境卡内分支文本节点。
                if "plume/session-e2e00001" in hay and float(b.get("x", 0)) >= 650:
                    return n
            return None

        env_branch = _find_env_branch_node()
        if env_branch is None:
            env_toggle = ui_h.wait_for("V01 env-toggle button", 5.0, lambda: ui_h.find(keys=("env-toggle",)))
            ui_h.click(env_toggle)
            ui_h.tick_animation(0.35)
            env_branch = ui_h.wait_for("V01 worktree branch in env card", 6.0, _find_env_branch_node)

        branch_text = " ".join(
            str(env_branch.get(f) or "") for f in ("label", "text", "value", "tooltip")
        ).strip()
        if "plume/session-e2e00001" not in branch_text:
            raise AssertionError(f"V01 expected worktree branch plume/session-e2e00001, got {branch_text!r}")

        go_env = os.environ.copy()
        go_env["GOWORK"] = "off"
        go_env.setdefault("GOMAXPROCS", "4")
        parity = subprocess.run(
            [
                "go",
                "test",
                "-trimpath=false",
                "-count=1",
                "-run",
                "^TestWorktreeTopbarVisualParity$",
                "./internal/app/shell",
            ],
            cwd=str(REPO_ROOT),
            env=go_env,
            capture_output=True,
            text=True,
            check=False,
        )
        if parity.returncode != 0 or "ok" not in parity.stdout:
            raise AssertionError(
                f"TestWorktreeTopbarVisualParity failed (rc={parity.returncode}):\n{parity.stdout}\n{parity.stderr}"
            )
        return {
            "env_git_branch_text": branch_text,
            "sidebar_session_row_visible": sidebar_row is not None,
            "worktree_topbar_visual_parity_passed": True,
            "design_scope_note": (
                "Per c9e681b7 (internal/app/shell/worktree_topbar_visual_test.go:95-97), "
                "the minimal two-column main window intentionally does not mount BuildComposerWorkspaceBar above the composer; "
                "live main window verifies active worktree via env-toggle (env-git-branch) & sidebar GitFork mark, "
                "and V01 BuildChip popover/dark/create-failure parity is verified via real-render TestWorktreeTopbarVisualParity."
            ),
        }

    def v01_neg() -> dict[str, Any]:
        # 切到存在工作树建树错误的对端会话，确认右侧环境卡不串显主会话活跃工作树分支，并收起环境卡避免遮挡后续用例。
        ui_h.go_home_and_select_session("E2E 对端会话目标")
        ui_h.tick_animation(0.25)
        leaked_main_wt = any(
            "plume/session-e2e00001" in " ".join(str(n.get(f) or "") for f in ("label", "text", "value"))
            and float((n.get("bounds") or {}).get("x", 0)) >= 650
            for n in ui_h.nodes()
        )
        if leaked_main_wt:
            raise AssertionError("active worktree branch leaked onto peer session env card")
        env_toggle = ui_h.wait_for("V01 env-toggle button for close", 5.0, lambda: ui_h.find(keys=("env-toggle",)))
        if (
            "expanded" in (env_toggle.get("states") or [])
            or ui_h.find(labels=("概览", "Overview")) is not None
        ):
            ui_h.click(env_toggle)
            ui_h.tick_animation(0.30)
        ui_h.wait_for("V01 env card closed", 5.0, lambda: ui_h.find(labels=("概览", "Overview")) is None)
        return {
            "peer_session_isolated_from_main_worktree": True,
            "env_card_closed_cleanly": True,
        }

    record_view("V01", "active worktree env-card & BuildChip visual parity", v01_pos, "peer session isolation & env card close", v01_neg)

    # --- V02: vcs/worktree native_settings ---
    def v02_pos() -> dict[str, Any]:
        ui_h.open_settings_section(("工作树", "Worktrees", "Worktree"), nav_key="snav-worktree")
        ctrl = ui_h.wait_for(
            "V02 worktree settings controls",
            5.0,
            lambda: ui_h.find(keys=("wt-cfg-clean-now", "wt-settings-refresh", "wt-cfg-fetch-switch")),
        )
        row = ui_h.wait_for(
            "V02 managed worktree row",
            6.0,
            lambda: ui_h.find(
                key_prefixes=("wt-row-reveal-", "wt-row-del-"),
                contains=("plume/session-e2e00001", "E2E Synthetic Repo"),
            ),
        )
        return {"root_mounted": True, "control_key": ctrl.get("key"), "managed_row_visible": row is not None}

    def v02_neg() -> dict[str, Any]:
        # 点击移除/清理触发确认框后按取消，强制断言确认框弹出、取消关闭且记录未被误删。
        trigger = ui_h.wait_for(
            "V02 worktree destructive trigger",
            5.0,
            lambda: ui_h.find(key_prefixes=("wt-row-del-",))
            or ui_h.find(keys=("wt-cfg-clean-now",))
            or ui_h.find(labels=("移除", "清理", "Remove", "Clean", "Clean now", "Delete worktree")),
        )
        ui_h.click(trigger)
        ui_h.tick_animation(0.25)
        ui_h.wait_for(
            "V02 destructive confirm dialog",
            5.0,
            lambda: ui_h.find(key_prefixes=("wt-settings-del-dlg-",))
            or ui_h.find(keys=("wt-settings-clean-dlg",)),
        )
        cancel_btn = ui_h.wait_for("V02 confirm cancel button", 5.0, lambda: ui_h.find(labels=("取消", "Cancel")))
        ui_h.click(cancel_btn)
        ui_h.tick_animation(0.25)
        ui_h.wait_for(
            "V02 confirm dialog closed after cancel",
            5.0,
            lambda: ui_h.find(key_prefixes=("wt-settings-del-dlg-",)) is None
            and ui_h.find(keys=("wt-settings-clean-dlg",)) is None,
        )
        still_present = ui_h.find(keys=("wt-cfg-clean-now", "wt-settings-refresh")) is not None
        if not still_present:
            raise AssertionError("V02 worktree settings controls disappeared after cancelling confirm")
        ui_h.close_settings()
        unmounted = ui_h.wait_for("V02 worktree settings unmounted", 5.0, lambda: ui_h.find(keys=("wt-cfg-clean-now",)) is None)
        return {
            "confirm_cancelled": True,
            "settings_intact": still_present,
            "unmounted": bool(unmounted),
        }

    record_view("V02", "worktree settings list & config", v02_pos, "cancel destructive confirm & unmount", v02_neg)

    # --- V03: scheduled page ---
    def _scheduled_card_names() -> list[dict[str, Any]]:
        # 真实卡片键前缀为 sched-card-<taskID>（scheduled/card.go:56,193），按 -name 精确统计 1 卡 1 项。
        return [
            n
            for n in ui_h.nodes()
            if str(n.get("key") or "").startswith("sched-card-")
            and str(n.get("key") or "").endswith("-name")
        ]

    def v03_pos() -> dict[str, Any]:
        ui_h.open_rail_page(("定时任务", "Scheduled"), slot_key_contains="plume.scheduled")
        ui_h.wait_for(
            "V03 scheduled page header",
            5.0,
            lambda: ui_h.find(keys=("scheduled-page-header", "scheduled-new-task-btn")),
        )
        seeded = ui_h.wait_for("seeded scheduled task", 5.0, lambda: ui_h.find(contains=("E2E 每日健康巡检",)))
        add_btn = ui_h.wait_for("scheduled-new-task-btn", 5.0, lambda: ui_h.find(keys=("scheduled-new-task-btn",)))
        ui_h.wait_for("V03 seeded scheduled cards loaded", 5.0, lambda: len(_scheduled_card_names()) >= 2)
        before_cards = len(_scheduled_card_names())
        ui_h.click(add_btn)
        ui_h.tick_animation(0.30)
        after_nodes = ui_h.wait_for(
            "V03 scheduled card count increases after create",
            6.0,
            lambda: _scheduled_card_names() if len(_scheduled_card_names()) > before_cards else None,
        )
        after_cards = len(after_nodes)
        created_titles = [str(n.get("value") or n.get("label") or "").strip() for n in after_nodes]
        new_title_visible = any(t in ("新任务", "New task") for t in created_titles)
        if not (after_cards > before_cards and new_title_visible):
            raise AssertionError(
                f"V03 create task failed: before={before_cards}, after={after_cards}, titles={created_titles!r}"
            )
        return {
            "seeded_visible": seeded is not None,
            "cards_before": before_cards,
            "cards_after_create": after_cards,
            "new_task_title_visible": new_title_visible,
        }

    def v03_neg() -> dict[str, Any]:
        before_cancel = len(_scheduled_card_names())
        del_btn = ui_h.wait_for(
            "V03 scheduled card delete button",
            5.0,
            lambda: next(
                (
                    n
                    for n in ui_h.nodes()
                    if str(n.get("key") or "").startswith("sched-card-")
                    and str(n.get("key") or "").endswith("-delete")
                ),
                None,
            ),
        )
        ui_h.click(del_btn)
        ui_h.tick_animation(0.25)
        cancel_btn = ui_h.wait_for(
            "V03 scheduled delete confirm cancel button",
            5.0,
            lambda: ui_h.find(keys=("scheduled-delete-cancel",)) or ui_h.find(labels=("取消", "Cancel")),
        )
        ui_h.click(cancel_btn)
        ui_h.tick_animation(0.25)
        ui_h.wait_for(
            "V03 delete confirm closed",
            5.0,
            lambda: ui_h.find(keys=("scheduled-delete-confirm",)) is None,
        )
        after_cancel = len(_scheduled_card_names())
        if after_cancel != before_cancel:
            raise AssertionError(f"V03 cancel delete altered card count: {before_cancel} -> {after_cancel}")
        home_btn = ui_h.wait_for(
            "V03 home nav button",
            5.0,
            lambda: ui_h.find(keys=("topnav-home-btn",)) or ui_h.find(labels=("主页", "Home")),
        )
        ui_h.click(home_btn)
        ui_h.tick_animation(0.25)
        unmounted = ui_h.wait_for(
            "V03 scheduled page unmounted",
            5.0,
            lambda: ui_h.find(keys=("scheduled-page-header", "scheduled-new-task-btn")) is None,
        )
        return {
            "delete_cancelled": True,
            "cards_preserved_after_cancel": after_cancel == before_cancel,
            "page_unmounted": bool(unmounted),
        }

    record_view("V03", "scheduled page load & create task", v03_pos, "cancel delete confirm & leave unmount", v03_neg)

    # --- V04: collab/review tool_card ---
    def v04_pos() -> dict[str, Any]:
        ui_h.go_home_and_select_session("E2E 27视图总控主会话")
        card = ui_h.find_in_chat(
            "V04 review brief card",
            contains=("合成审阅背景", "Stage 4 E2E Plan", "审阅简报", "Review brief"),
        )
        ui_h.click(card)
        return {"card_label": card.get("label"), "card_key": card.get("key"), "card_visible": True}

    def v04_neg() -> dict[str, Any]:
        err_card = ui_h.find_in_chat(
            "V04 review brief error card",
            key_contains=("tc-review-err",),
            contains=("intent path outside workspace", "审阅简报写入失败"),
        )
        return {"error_card_rendered": err_card is not None, "error_card_key": err_card.get("key")}

    record_view("V04", "review brief card expand & details", v04_pos, "review brief error card resilience", v04_neg)

    # --- V05: collab/sessions tool_card ---
    def v05_pos() -> dict[str, Any]:
        card = ui_h.find_in_chat(
            "V05 send message receipt card",
            contains=("E2E 对端会话目标", "同步接口契约更新"),
        )

        def _find_ok_jump() -> Optional[dict[str, Any]]:
            candidates = [
                n
                for n in ui_h.nodes()
                if "sent-row-" in str(n.get("key") or "") and str(n.get("key") or "").endswith("-jump")
            ]
            for c in candidates:
                if "tc-send-ok" in str(c.get("key") or ""):
                    return c
            for c in candidates:
                if "tc-send-fail" not in str(c.get("key") or ""):
                    return c
            return ui_h.find(labels=("前往目标会话", "Open target session"))

        jump_btn = ui_h.wait_for("V05 receipt jump-to-peer button", 5.0, _find_ok_jump)
        ui_h.click(jump_btn)
        ui_h.tick_animation(0.30)
        ui_h.wait_for("V05 jumped peer session content", 6.0, lambda: ui_h.find(contains=("对端会话已就绪",)))
        ui_h.go_home_and_select_session("E2E 27视图总控主会话")
        return {"receipt_visible": card is not None, "jumped_to_peer": True, "jump_key": jump_btn.get("key")}

    def v05_neg() -> dict[str, Any]:
        undeliv = ui_h.find_in_chat(
            "V05 undelivered receipt card",
            key_contains=("tc-send-fail",),
            contains=("已失效目标", "未送达", "target_not_found", "Undelivered"),
        )
        return {"undelivered_card_rendered": undeliv is not None, "undelivered_key": undeliv.get("key")}

    record_view("V05", "send-message receipt & peer session jump", v05_pos, "undelivered receipt failure display", v05_neg)

    # --- V06: collab/spawnsession request_card (通过隔离本地 Mock LLM 真实触发) ---
    def v06_pos() -> dict[str, Any]:
        ui_h.go_home_and_select_session("E2E 干净隔离空白会话")
        ui_h.send_chat_prompt("E2E_TRIGGER_OFFER")
        # 严格断言真实 spawn-offer-bar-* 请求卡挂载，避免误命中工具报错行。
        offer_node = ui_h.wait_for(
            "V06 live offer request card (spawn-offer-bar-*)",
            10.0,
            lambda: ui_h.find(key_prefixes=("spawn-offer-bar-",)),
        )
        llm_calls = services.audit.count("llm_mock")
        if llm_calls < 1:
            raise AssertionError(f"V06 expected >= 1 llm_mock call, got {llm_calls}")
        return {
            "offer_card_mounted": True,
            "offer_key": offer_node.get("key"),
            "offer_label": offer_node.get("label"),
            "llm_calls": llm_calls,
        }

    def v06_neg() -> dict[str, Any]:
        decline = ui_h.wait_for(
            "V06 offer decline button (-stay)",
            5.0,
            lambda: next(
                (
                    n
                    for n in ui_h.nodes()
                    if str(n.get("key") or "").startswith("spawn-offer-bar-")
                    and str(n.get("key") or "").endswith("-stay")
                ),
                None,
            ),
        )
        ui_h.click(decline)
        ui_h.tick_animation(0.30)
        gone = ui_h.wait_for(
            "V06 offer card dismissed after decline",
            6.0,
            lambda: ui_h.find(key_prefixes=("spawn-offer-bar-",)) is None,
        )
        ui_h.wait_agent_idle()
        return {"decline_key": decline.get("key"), "declined_and_unmounted": bool(gone)}

    record_view("V06", "live offer request card via local mock LLM", v06_pos, "decline offer & unmount cleanup", v06_neg)

    # --- V07: collab/spawnsession tool_card ---
    def v07_pos() -> dict[str, Any]:
        ui_h.go_home_and_select_session("E2E 27视图总控主会话")
        prop = ui_h.find_in_chat("V07 spawn proposal card", contains=("E2E 待确认提案",))
        started = ui_h.find_in_chat("V07 spawn started link", contains=("E2E 派生关联子会话",))
        return {
            "spawn_proposal_visible": prop is not None,
            "spawn_started_visible": started is not None,
            "label": prop.get("label"),
        }

    def v07_neg() -> dict[str, Any]:
        def _find_dismiss() -> Optional[dict[str, Any]]:
            return next(
                (
                    n
                    for n in ui_h.nodes()
                    if "spawn-card-" in str(n.get("key") or "")
                    and str(n.get("key") or "").endswith("-dismiss")
                ),
                None,
            )

        dismiss_btn = _find_dismiss()
        if dismiss_btn is None:
            ui_h.find_in_chat("V07 proposal card before dismiss", contains=("E2E 待确认提案",))
            dismiss_btn = ui_h.wait_for("V07 proposal dismiss button (-dismiss)", 5.0, _find_dismiss)
        dismiss_key = str(dismiss_btn.get("key") or "")
        ui_h.click(dismiss_btn)
        ui_h.tick_animation(0.30)
        dismissed = ui_h.wait_for(
            "V07 proposal dismissed and collapsed",
            6.0,
            lambda: ui_h.find(keys=(dismiss_key,)) is None,
        )
        return {"dismiss_key": dismiss_key, "proposal_dismissed": bool(dismissed)}

    record_view("V07", "spawn-tool-card proposal & started link", v07_pos, "dismiss proposal boundary", v07_neg)

    # --- V08: collab/spawnsession composer_above ---
    def v08_pos() -> dict[str, Any]:
        ui_h.go_home_and_select_session("E2E 派生关联子会话")
        bar = ui_h.wait_for(
            "V08 spawn-composer-above bar",
            6.0,
            lambda: ui_h.find(key_contains=("spawn-comp", "spawn-link"), contains=("派生", "关联", "返回", "Origin", "主会话", "E2E 27视图总控主会话")),
        )
        return {"composer_above_mounted": True, "label": bar.get("label")}

    def v08_neg() -> dict[str, Any]:
        ui_h.go_home_and_select_session("E2E 干净隔离空白会话")
        unmounted = ui_h.wait_for(
            "V08 spawn-composer-above unmounted on unlinked session",
            5.0,
            lambda: ui_h.find(key_contains=("spawn-comp",)) is None,
        )
        return {"unmounted_on_unlinked_session": bool(unmounted)}

    record_view("V08", "spawn-composer-above mounted on linked session", v08_pos, "unmounted on unlinked session", v08_neg)

    # --- V09: collab/sidechat panel ---
    def v09_pos() -> dict[str, Any]:
        ui_h.go_home_and_select_session("E2E 27视图总控主会话")
        ui_h.launch_panel_from_start(("侧边聊天", "Side Chat"), slot_key_contains="plume.side-chat")
        panel = ui_h.wait_for(
            "V09 sidechat panel",
            6.0,
            lambda: ui_h.find(key_contains=("sidechat-panel",))
            or ui_h.find(key_contains=("plume.side-chat",), role="textField")
            or ui_h.find(contains=("Talk about the current conversation", "聊聊当前对话", "针对当前会话提问")),
        )
        return {"sidechat_panel_key": panel.get("key"), "sidechat_label": panel.get("label"), "mounted": True}

    def v09_neg() -> dict[str, Any]:
        close_btn = ui_h.wait_for(
            "V09 panel tab close button",
            5.0,
            lambda: ui_h.find(key_contains=("panel-tab-close",))
            or ui_h.find(labels=("关闭标签", "Close tab")),
        )
        ui_h.click(close_btn)
        ui_h.tick_animation(0.30)
        cancel = ui_h.find(labels=("取消", "Cancel"))
        if cancel is not None:
            ui_h.click(cancel)
            ui_h.tick_animation(0.25)
            ui_h.wait_for(
                "V09 sidechat panel preserved after cancel",
                5.0,
                lambda: ui_h.find(key_contains=("sidechat-panel",)) is not None,
            )
            return {"close_guard_verified": True, "outcome": "confirm_cancelled_and_preserved"}
        ui_h.wait_for(
            "V09 sidechat panel cleanly unmounted on empty tab close",
            5.0,
            lambda: ui_h.find(key_contains=("sidechat-panel",)) is None,
        )
        return {"close_guard_verified": True, "outcome": "clean_close_unmounted"}

    record_view("V09", "sidechat panel mount & interaction", v09_pos, "sidechat close guard / cancel", v09_neg)

    # --- V10: collab/sidechat tool_card ---
    def v10_pos() -> dict[str, Any]:
        ui_h.go_home_and_select_session("E2E 27视图总控主会话")
        card = ui_h.find_in_chat("V10 dispatch-task-card", contains=("E2E 派单任务", "整理测试覆盖矩阵"))
        return {"dispatch_card_visible": True, "label": card.get("label")}

    def v10_neg() -> dict[str, Any]:
        err_card = ui_h.find_in_chat(
            "V10 failed dispatch-task-card",
            key_contains=("disp-e2e-err", "tc-dispatch-err"),
            contains=("E2E 失败派单", "target session busy"),
        )
        return {"failed_dispatch_card_rendered": err_card is not None, "error_key": err_card.get("key")}

    record_view("V10", "dispatch-task-card destinations & info", v10_pos, "failed dispatch error display", v10_neg)

    # --- V11: collab/sidechat native_settings ---
    def v11_pos() -> dict[str, Any]:
        ui_h.open_settings_section(("插件", "Plugins"), nav_key="snav-plugins")
        item = ui_h.wait_for("sidechat plugin item", 6.0, lambda: ui_h.find(contains=("侧边聊天", "Side Chat")))
        ui_h.click(item)
        ui_h.tick_animation(0.25)
        root = ui_h.wait_for("V11 sidechat settings", 6.0, lambda: ui_h.find(key_contains=("sidechat-settings",), contains=("关闭", "Confirm", "模型", "Model")))
        sw = ui_h.wait_for(
            "V11 sidechat confirm switch",
            5.0,
            lambda: ui_h.find(role="switch", key_contains=("sidechat-settings", "-confirm-sw"))
            or ui_h.find(role="switch"),
        )
        ui_h.click(sw)
        ui_h.settle()
        return {"settings_mounted": root is not None, "switch_toggled": True, "switch_key": sw.get("key")}

    def v11_neg() -> dict[str, Any]:
        sw = ui_h.wait_for(
            "V11 sidechat confirm switch restore",
            5.0,
            lambda: ui_h.find(role="switch", key_contains=("sidechat-settings", "-confirm-sw"))
            or ui_h.find(role="switch"),
        )
        ui_h.click(sw)
        ui_h.cli.key("Escape", window=ui_h.main_wid)
        ui_h.settle()
        ui_h.close_settings()
        unmounted = ui_h.wait_for(
            "V11 sidechat settings unmounted",
            5.0,
            lambda: ui_h.find(key_contains=("sidechat-settings",)) is None,
        )
        return {"restored_and_unmounted": bool(unmounted)}

    record_view("V11", "sidechat settings toggle & save", v11_pos, "sidechat settings restore & Escape unmount", v11_neg)

    # --- V12: collab/subagents panel ---
    def v12_pos() -> dict[str, Any]:
        ui_h.go_home_and_select_session("E2E 27视图总控主会话")
        ui_h.launch_panel_from_start(("子智能体", "Subagents"), slot_key_contains="plume.subagents")
        panel = ui_h.wait_for("V12 subagents panel", 6.0, lambda: ui_h.find(key_contains=("subagents-panel",)))
        return {"subagents_panel_key": panel.get("key"), "mounted": True}

    def v12_neg() -> dict[str, Any]:
        toggle = ui_h.wait_for("V12 panel-toggle button", 5.0, lambda: ui_h.find(keys=("panel-toggle",)))
        ui_h.click(toggle)
        ui_h.tick_animation(0.35)
        closed = ui_h.wait_for(
            "V12 right panel closed cleanly",
            5.0,
            lambda: ui_h.find(keys=("panel-tabs-scroll",)) is None
            and ui_h.find(key_contains=("subagents-panel",)) is None,
        )
        return {"panel_closed_respecting_manual_close": bool(closed)}

    record_view("V12", "subagents panel mount & view", v12_pos, "manual close hides subagents panel", v12_neg)

    # --- V13: collab/subagents tool_card ---
    def v13_pos() -> dict[str, Any]:
        ui_h.go_home_and_select_session("E2E 27视图总控主会话")
        local_card = ui_h.find_in_chat("V13 local subagent task card", contains=("本地子会话巡检",))
        return {"local_task_card_visible": True, "label": local_card.get("label")}

    def v13_neg() -> dict[str, Any]:
        native_card = ui_h.find_in_chat("V13 provider_native read-only task card", contains=("引擎原生只读任务",))
        # 验证无本地子会话的 provider_native 任务不暴露停止按钮。
        stop_btn = ui_h.find(key_contains=("sa-e2e-native",), labels=("停止", "Stop"))
        if stop_btn is not None:
            raise AssertionError(f"V13 provider_native read-only card unexpectedly exposed Stop button: {stop_btn}")
        return {"provider_native_visible": native_card is not None, "no_invalid_stop_button": True}

    record_view("V13", "subagent-task-card local & native", v13_pos, "read-only provider_native has no Stop action", v13_neg)

    # --- V13b: collab/subagents agent_delivery ---
    def v13b_pos() -> dict[str, Any]:
        deliv = ui_h.find_in_chat(
            "V13b subagent-delivery row",
            contains=("E2E 子智能体巡检完成汇报", "本地子会话巡检"),
        )
        ui_h.click(deliv)
        return {"delivery_row_visible": True, "label": deliv.get("label")}

    def v13b_neg() -> dict[str, Any]:
        ui_h.go_home_and_select_session("E2E 干净隔离空白会话")
        unmounted = ui_h.wait_for(
            "V13b delivery row unmounted on session switch",
            5.0,
            lambda: ui_h.find(contains=("E2E 子智能体巡检完成汇报",)) is None,
        )
        return {"unmounted_on_session_switch": bool(unmounted)}

    record_view("V13b", "subagent-delivery row render & click", v13b_pos, "delivery row unmounts on session switch", v13b_neg)

    # --- V14: collab/subagents native_settings ---
    def v14_pos() -> dict[str, Any]:
        ui_h.open_settings_section(("智能体", "Agents"), nav_key="snav-agents")
        ui_h.wait_for(
            "V14 subagents settings controls",
            5.0,
            lambda: ui_h.find(keys=("subagents-toolbar", "subagents-search-in", "subagents-new")),
        )
        rows = ui_h.wait_for(
            "V14 subagent role rows loaded",
            6.0,
            lambda: ui_h.find_all(key_prefixes=("subagents-sw-",)) or None,
        )
        return {"role_rows_count": len(rows), "roles_loaded": len(rows) > 0}

    def v14_neg() -> dict[str, Any]:
        new_btn = ui_h.wait_for(
            "V14 subagents new role button",
            5.0,
            lambda: ui_h.find(keys=("subagents-new", "subagents-empty-new"))
            or ui_h.find(labels=("新建角色", "新建", "New role", "New", "Create")),
        )
        ui_h.click(new_btn)
        ui_h.tick_animation(0.25)
        ui_h.wait_for("V14 role editor dialog", 5.0, lambda: ui_h.find(keys=("subagents-editor-dialog",)))
        save_btn = ui_h.wait_for(
            "V14 role editor save button",
            5.0,
            lambda: ui_h.find(keys=("subagents-ed-save",)) or ui_h.find(labels=("保存", "Save")),
        )
        ui_h.click(save_btn)
        ui_h.tick_animation(0.20)
        # 空名称提交必须被拦下，弹窗保持打开且出现校验错误文案。
        err_node = ui_h.wait_for(
            "V14 empty role name validation error",
            5.0,
            lambda: ui_h.find(contains=("Role name is required", "请填写", "名称", "不能为空", "必填"))
            if ui_h.find(keys=("subagents-editor-dialog",)) is not None
            else None,
        )
        if ui_h.find(keys=("subagents-editor-dialog",)) is None:
            raise AssertionError("V14 role editor closed despite empty role name")
        cancel_btn = ui_h.find(keys=("subagents-ed-cancel",))
        if cancel_btn is not None:
            ui_h.click(cancel_btn)
        else:
            ui_h.cli.key("Escape", window=ui_h.main_wid)
        ui_h.tick_animation(0.25)
        ui_h.wait_for("V14 role editor closed", 5.0, lambda: ui_h.find(keys=("subagents-editor-dialog",)) is None)
        ui_h.close_settings()
        unmounted = ui_h.wait_for(
            "V14 subagents settings unmounted",
            5.0,
            lambda: ui_h.find(keys=("subagents-toolbar", "subagents-new")) is None,
        )
        return {
            "empty_role_validation_exercised": err_node is not None,
            "unmounted": bool(unmounted),
        }

    record_view("V14", "subagents settings role catalog", v14_pos, "empty role save validation & Escape close", v14_neg)

    # --- V15 & V15b: vcs/pullrequests page + page_sidebar ---
    def v15b_pos() -> dict[str, Any]:
        # 出厂默认侧栏仅置顶 home/scheduled/ssh 与 shortcuts extensions/gallery，pull-requests 留在目录中；
        # 若侧栏未固定则通过真实「设置 → 代码托管 → 打开拉取请求」手势打开独立页与专属侧栏。
        pr_rail = next(
            (
                n
                for n in ui_h.nodes()
                if str(n.get("role") or "") == "button"
                and (str(n.get("key") or "").startswith("topnav-") or str(n.get("key") or "").startswith("shortcut-"))
                and "plume.pull-requests" in str(n.get("key") or "")
            ),
            None,
        )
        opened_via = "sidebar"
        if pr_rail is not None:
            ui_h.click(pr_rail)
            ui_h.tick_animation(0.35)
        else:
            opened_via = "settings_open_page_gesture"
            ui_h.open_settings_section(("代码托管", "Code hosting", "Code Hosting"), nav_key="snav-hosting")
            open_btn = ui_h.wait_for(
                "PR settings open-page button",
                5.0,
                lambda: ui_h.find(keys=("pr-settings-open-page-btn",)),
            )
            ui_h.click(open_btn)
            ui_h.tick_animation(0.35)
            ui_h.close_settings()
        sidebar = ui_h.wait_for(
            "V15b PR sidebar controls",
            6.0,
            lambda: ui_h.find(keys=("pr-refresh-btn", "pr-search-input", "pr-list-scroll")),
        )
        return {"sidebar_key": sidebar.get("key"), "opened_via": opened_via, "mounted": True}

    def v15b_neg() -> dict[str, Any]:
        search = ui_h.wait_for(
            "V15b PR search input",
            5.0,
            lambda: ui_h.find(keys=("pr-search-input",)) or ui_h.find(role="textField", key_contains=("pr-side", "search")),
        )
        ui_h.set_text(search, "__no_match_pr_9999__")
        ui_h.wait_for(
            "V15b PR search filtered out synthetic PR",
            5.0,
            lambda: ui_h.find(contains=("feat(e2e): synthetic PR fixture",)) is None,
        )
        ui_h.set_text(search, "")
        return {"unmatched_search_graceful": True}

    record_view("V15b", "PR sidebar single-column mount", v15b_pos, "PR sidebar unmatched search boundary", v15b_neg)

    def v15_pos() -> dict[str, Any]:
        page = ui_h.wait_for(
            "V15 PR detail/empty stage",
            5.0,
            lambda: ui_h.find(key_prefixes=("pr-detail-",)),
        )
        return {"pr_page_mounted": page is not None, "stage_key": page.get("key")}

    def v15_neg() -> dict[str, Any]:
        home_btn = ui_h.wait_for(
            "V15 home nav button",
            5.0,
            lambda: ui_h.find(keys=("topnav-home-btn",)) or ui_h.find(labels=("主页", "Home")),
        )
        ui_h.click(home_btn)
        ui_h.tick_animation(0.25)
        pr_page_gone = ui_h.wait_for(
            "V15 PR page unmounted",
            5.0,
            lambda: ui_h.find(key_prefixes=("pr-detail-",)) is None,
        )
        pr_sidebar_gone = ui_h.wait_for(
            "V15 PR sidebar unmounted",
            5.0,
            lambda: ui_h.find(keys=("pr-refresh-btn", "pr-list-scroll")) is None,
        )
        return {
            "pr_page_unmounted": bool(pr_page_gone),
            "pr_sidebar_unmounted": bool(pr_sidebar_gone),
        }

    record_view("V15", "PR main workspace stage mount", v15_pos, "PR page & sidebar unmount cleanly", v15_neg)

    # --- V16: vcs/pullrequests native_settings ---
    def v16_pos() -> dict[str, Any]:
        ui_h.open_settings_section(("代码托管", "Code hosting", "Code Hosting"), nav_key="snav-hosting")
        # 防回归断言：确认设置左栏不再出现重复的 snav-ext-settings:plume.pull-requests 项。
        dup_nav = ui_h.find(keys=("snav-ext-settings:plume.pull-requests",))
        if dup_nav is not None:
            raise AssertionError(f"duplicate pull-requests settings nav item detected: {dup_nav}")
        ctrl = ui_h.wait_for(
            "V16 PR settings controls",
            5.0,
            lambda: ui_h.find(keys=("pr-settings-open-page-btn", "pr-acct-card-acct-e2e-gh", "pr-acct-sw-acct-e2e-gh")),
        )
        acct = ui_h.wait_for(
            "V16 seeded PR account visible",
            5.0,
            lambda: ui_h.find(key_prefixes=("pr-acct-card-",), contains=("E2E Local Forge", "e2e-reviewer")),
        )
        return {
            "settings_control_key": ctrl.get("key"),
            "seeded_account_visible": acct is not None,
            "no_duplicate_hosting_nav": True,
        }

    def v16_neg() -> dict[str, Any]:
        add_btn = ui_h.wait_for(
            "V16 PR add account button",
            5.0,
            lambda: ui_h.find(keys=("pr-settings-add-btn",)) or ui_h.find(labels=("添加账号", "Add account")),
        )
        ui_h.click(add_btn)
        ui_h.tick_animation(0.25)
        ui_h.wait_for("V16 PR account editor dialog", 5.0, lambda: ui_h.find(keys=("pr-acct-ed-dialog",)))
        save_btn = ui_h.wait_for(
            "V16 PR account save button",
            5.0,
            lambda: ui_h.find(keys=("pr-ed-save",)) or ui_h.find(labels=("验证并保存", "保存", "Save", "Verify")),
        )
        ui_h.click(save_btn)
        ui_h.tick_animation(0.25)
        err_node = ui_h.wait_for(
            "V16 empty PAT validation error",
            5.0,
            lambda: ui_h.find(contains=("请填写个人访问令牌", "PAT", "token", "Token")),
        )
        if ui_h.find(keys=("pr-acct-ed-dialog",)) is None:
            raise AssertionError("V16 PR account dialog closed despite empty token")
        cancel = ui_h.wait_for(
            "V16 PR account editor cancel button",
            5.0,
            lambda: ui_h.find(keys=("pr-ed-cancel",)) or ui_h.find(labels=("取消", "Cancel")),
        )
        ui_h.click(cancel)
        ui_h.tick_animation(0.25)
        ui_h.wait_for("V16 PR account dialog closed", 5.0, lambda: ui_h.find(keys=("pr-acct-ed-dialog",)) is None)
        ui_h.close_settings()
        unmounted = ui_h.wait_for(
            "V16 PR settings unmounted",
            5.0,
            lambda: ui_h.find(keys=("pr-settings-open-page-btn", "pr-acct-card-acct-e2e-gh")) is None,
        )
        return {
            "empty_token_validation_shown": err_node is not None,
            "empty_token_rejected_and_closed": bool(unmounted),
        }

    record_view("V16", "PR accounts list & zero token echo", v16_pos, "add account empty token validation & cancel", v16_neg)

    # --- V17: ops/image page (gallery) ---
    def v17_pos() -> dict[str, Any]:
        ui_h.open_rail_page(("画廊", "Gallery", "图片"), slot_key_contains="plume.image")
        page = ui_h.wait_for(
            "V17 gallery page controls",
            6.0,
            lambda: ui_h.find(keys=("gallery-heading", "gallery-search-input")),
        )
        tiles = ui_h.wait_for(
            "V17 gallery seeded tiles",
            6.0,
            lambda: ui_h.find_all(key_prefixes=("gtile-",))
            if len(ui_h.find_all(key_prefixes=("gtile-",))) >= 2
            else None,
        )
        return {"gallery_mounted": page is not None, "tile_count": len(tiles), "seeded_tiles_loaded": len(tiles) >= 2}

    def v17_neg() -> dict[str, Any]:
        search = ui_h.wait_for(
            "V17 gallery search input",
            5.0,
            lambda: ui_h.find(keys=("gallery-search-input",)) or ui_h.find(role="textField", key_contains=("gallery-search",)),
        )
        ui_h.set_text(search, "__unmatched_gallery_xyz__")
        ui_h.wait_for(
            "V17 gallery filtered to 0 tiles",
            5.0,
            lambda: len(ui_h.find_all(key_prefixes=("gtile-",))) == 0,
        )
        ui_h.set_text(search, "")
        ui_h.wait_for(
            "V17 gallery tiles restored after clear",
            5.0,
            lambda: len(ui_h.find_all(key_prefixes=("gtile-",))) >= 2,
        )
        home_btn = ui_h.wait_for(
            "V17 home nav button",
            5.0,
            lambda: ui_h.find(keys=("topnav-home-btn",)) or ui_h.find(labels=("主页", "Home")),
        )
        ui_h.click(home_btn)
        ui_h.tick_animation(0.25)
        unmounted = ui_h.wait_for(
            "V17 gallery page unmounted",
            5.0,
            lambda: ui_h.find(keys=("gallery-heading", "gallery-search-input")) is None,
        )
        return {"unmatched_filter_zeroed": True, "unmatched_filter_and_unmount": bool(unmounted)}

    record_view("V17", "image gallery mount & lineage index", v17_pos, "gallery unmatched search & leave unmount", v17_neg)

    # --- V18: ops/image tool_card ---
    def v18_pos() -> dict[str, Any]:
        ui_h.go_home_and_select_session("E2E 27视图总控主会话")
        card = ui_h.find_in_chat(
            "V18 image tool card",
            contains=("E2E synthetic sunrise geometric study", "E2E Image Model"),
        )
        return {"image_card_visible": card is not None}

    def v18_neg() -> dict[str, Any]:
        # 遵循 views/ops/image/card_painter.go:227-229：hint="check-key" 走 ImgGenNotAllowed / ImgGenNotAllowedHint 本地化文案，
        # 错误卡根节点键为 imggen-card-...-tc-image-err-err。
        err_card = ui_h.find_in_chat(
            "V18 image error card (ImgGenNotAllowed / tc-image-err-err)",
            key_contains=("tc-image-err-err",),
            contains=(
                "这个密钥不能使用",
                "到服务商后台给这个密钥开放该模型",
                "can't use",
                "cannot use",
                "Enable the model",
            ),
        )
        err_text_node = ui_h.find(
            contains=(
                "这个密钥不能使用",
                "到服务商后台给这个密钥开放该模型",
                "can't use",
                "cannot use",
                "Enable the model",
            )
        )
        if err_card is None or err_text_node is None:
            raise AssertionError(
                f"V18 image error card or localized ImgGenNotAllowed text missing: card={err_card!r}, text={err_text_node!r}"
            )
        return {
            "image_error_card_visible": True,
            "error_card_key": err_card.get("key"),
            "error_text": err_text_node.get("label") or err_text_node.get("text"),
        }

    record_view("V18", "image tool card render", v18_pos, "image tool card structured error display", v18_neg)

    # --- V20 & V19: ops/ssh page_sidebar & page ---
    def v20_pos() -> dict[str, Any]:
        ui_h.open_rail_page(("SSH", "终端", "服务器"), slot_key_contains="plume.ssh")
        hosts_list = ui_h.wait_for(
            "V20 ssh host sidebar controls",
            6.0,
            lambda: ui_h.find(keys=("ssh-hosts-scroll", "ssh-add-host-btn")),
        )
        # 确认主机树仅出现单列（防止双侧栏回归）。
        list_nodes = ui_h.find_all(keys=("ssh-hosts-scroll",))
        if len(list_nodes) != 1:
            raise AssertionError(f"V20 expected exactly 1 ssh-hosts-scroll column, got {len(list_nodes)}")
        add_btn = ui_h.wait_for("V20 ssh-add-host-btn", 5.0, lambda: ui_h.find(keys=("ssh-add-host-btn",)))
        ui_h.click(add_btn)
        ui_h.tick_animation(0.25)
        ui_h.wait_for(
            "V20 ssh host form dialog",
            5.0,
            lambda: ui_h.find(key_contains=("ssh-host-save",)),
        )
        # 严格按 role="textField" + 精确 key 填写全部 5 个字段（防止命中外层 -box 容器导致密码未填入）。
        field_values = (
            ("ssh-f-name", "E2E Mock SSH"),
            ("ssh-f-addr", "127.0.0.1"),
            ("ssh-f-port", str(services.ssh_mock_port)),
            ("ssh-f-user", "e2e"),
            ("ssh-f-pwd", "e2e-synthetic-pass"),
        )
        for key_sub, val in field_values:
            field = ui_h.wait_for(
                f"V20 SSH field {key_sub}",
                5.0,
                lambda ks=key_sub: next(
                    (
                        n
                        for n in ui_h.nodes()
                        if str(n.get("role") or "") == "textField"
                        and str(n.get("key") or "").endswith(ks)
                    ),
                    None,
                )
                or ui_h.find(role="textField", key_contains=(ks,)),
            )
            ui_h.set_text(field, val)
        save_btn = ui_h.wait_for("V20 ssh-host-save button", 5.0, lambda: ui_h.find(key_contains=("ssh-host-save",)))
        ui_h.click(save_btn)
        ui_h.tick_animation(0.35)
        ui_h.wait_for(
            "V20 ssh host form closed after save",
            6.0,
            lambda: ui_h.find(key_contains=("ssh-host-save",)) is None,
        )
        saved_row = ui_h.wait_for(
            "V20 saved ssh host row visible",
            6.0,
            lambda: ui_h.find(key_contains=("ssh-host-row-",), contains=("E2E Mock SSH",))
            or ui_h.find(key_contains=("ssh-host-row-",)),
        )
        return {
            "sidebar_mounted": hosts_list is not None,
            "single_host_column": True,
            "host_saved": saved_row is not None,
            "saved_row_key": saved_row.get("key"),
        }

    def v20_neg() -> dict[str, Any]:
        add_btn = ui_h.wait_for("V20 ssh-add-host-btn (neg)", 5.0, lambda: ui_h.find(keys=("ssh-add-host-btn",)))
        ui_h.click(add_btn)
        ui_h.tick_animation(0.25)
        save_btn = ui_h.wait_for("V20 ssh empty form save btn", 5.0, lambda: ui_h.find(key_contains=("ssh-host-save",)))
        ui_h.click(save_btn)
        ui_h.tick_animation(0.25)
        # 空表单提交必须被拦截：弹窗保持打开且出现表单校验错误。
        if ui_h.find(key_contains=("ssh-host-save",)) is None:
            raise AssertionError("V20 empty SSH host form closed instead of rejecting invalid submit")
        cancel_btn = ui_h.wait_for(
            "V20 ssh host form cancel btn",
            5.0,
            lambda: ui_h.find(key_contains=("ssh-host-cancel",)) or ui_h.find(labels=("取消", "Cancel")),
        )
        ui_h.click(cancel_btn)
        ui_h.tick_animation(0.30)
        ui_h.wait_for(
            "V20 ssh host form closed after cancel",
            5.0,
            lambda: ui_h.find(key_contains=("ssh-host-save",)) is None,
        )
        return {"empty_host_form_rejected_and_cancelled": True}

    record_view("V20", "SSH single-column host sidebar & add host", v20_pos, "SSH empty host validation & cancel", v20_neg)

    def v19_pos() -> dict[str, Any]:
        page = ui_h.wait_for(
            "V19 ssh workspace stage controls",
            5.0,
            lambda: ui_h.find(keys=("ssh-sftp-toggle-btn", "ssh-assistant-toggle-btn", "ssh-term-empty")),
        )
        host_btn = ui_h.wait_for(
            "V19 saved SSH host row button",
            5.0,
            lambda: next(
                (
                    n
                    for n in ui_h.nodes()
                    if "ssh-host-row-" in str(n.get("key") or "")
                    and str(n.get("key") or "").endswith("-btn")
                ),
                None,
            )
            or ui_h.find(role="button", key_contains=("ssh-host-row-",)),
        )
        ui_h.click(host_btn)
        ui_h.wait_for("V19 SSH mock TCP connect attempt", 6.0, lambda: services.audit.count("ssh_mock") >= 1)
        ui_h.settle()
        return {
            "ssh_page_mounted": page is not None,
            "ssh_tcp_attempts": services.audit.count("ssh_mock"),
            "ssh_mock_probed": services.audit.count("ssh_mock") >= 1,
        }

    def v19_neg() -> dict[str, Any]:
        home_btn = ui_h.wait_for(
            "V19 home nav button",
            5.0,
            lambda: ui_h.find(keys=("topnav-home-btn",)) or ui_h.find(labels=("主页", "Home")),
        )
        ui_h.click(home_btn)
        ui_h.tick_animation(0.25)
        unmounted = ui_h.wait_for(
            "V19 ssh page unmounted",
            5.0,
            lambda: ui_h.find(keys=("ssh-sftp-toggle-btn", "ssh-term-empty")) is None,
        )
        return {"ssh_page_unmounted": bool(unmounted)}

    record_view("V19", "SSH workspace stage & mock endpoint probe", v19_pos, "SSH page unmount & cleanup", v19_neg)

    # --- V21: web/preview tool_card ---
    def v21_pos() -> dict[str, Any]:
        ui_h.go_home_and_select_session("E2E 27视图总控主会话")
        card = ui_h.find_in_chat(
            "V21 preview-card",
            key_contains=("preview-card-",),
            contains=("E2E 交互调参预览制品",),
        )
        return {"preview_card_key": card.get("key"), "preview_card_visible": True}

    def v21_neg() -> dict[str, Any]:
        chk_fail = ui_h.find_in_chat(
            "V21 preview check-failed diagnostic card",
            key_contains=("tc-preview-chkfail",),
            contains=("E2E 预检报错诊断卡", "syntheticBrokenSymbol"),
        )
        return {
            "check_failed_card_visible": chk_fail is not None,
            "check_failed_key": chk_fail.get("key"),
            "webview_count": ui_h.webview_count(),
        }

    record_view("V21", "preview published tool card render", v21_pos, "preview check-failed diagnostic card", v21_neg)

    # --- V22: web/preview panel ---
    def v22_pos() -> dict[str, Any]:
        move_btn = ui_h.find_in_chat("V22 move-to-panel button", key_contains=("-move-panel",))
        ui_h.click(move_btn)
        ui_h.tick_animation(0.45)
        panel = ui_h.wait_for("V22 preview-panel", 6.0, lambda: ui_h.find(key_contains=("preview-panel-",)))
        return {"preview_panel_key": panel.get("key"), "mounted": True}

    def v22_neg() -> dict[str, Any]:
        ret_btn = ui_h.wait_for(
            "V22 preview panel return button",
            5.0,
            lambda: next(
                (
                    n
                    for n in ui_h.nodes()
                    if str(n.get("key") or "").startswith("preview-panel-")
                    and str(n.get("key") or "").endswith("-return")
                ),
                None,
            )
            or ui_h.find(key_contains=("-return",), labels=("返回对话流", "Return to chat")),
        )
        ui_h.click(ret_btn)
        ui_h.tick_animation(0.30)
        ui_h.wait_for(
            "V22 preview panel returned to empty state",
            6.0,
            lambda: ui_h.find(key_contains=("-empty",)) is not None
            or ui_h.find(key_contains=("-moved",)) is None,
        )
        ui_h.go_home_and_select_session("E2E 干净隔离空白会话")
        toggle = ui_h.find(keys=("panel-toggle",))
        if toggle is not None and ui_h.find(keys=("panel-tabs-scroll",)) is not None:
            ui_h.click(toggle)
            ui_h.tick_animation(0.35)
        return {"returned_and_empty_clean": True}

    record_view("V22", "preview panel mount from card handoff", v22_pos, "preview return to chat & empty state", v22_neg)

    # --- V23: web/browser panel ---
    def v23_pos() -> dict[str, Any]:
        ui_h.go_home_and_select_session("E2E 干净隔离空白会话")
        ui_h.launch_panel_from_start(("浏览器", "Browser"), slot_key_contains="plume.browser")
        addr = ui_h.wait_for("V23 browser address input", 6.0, lambda: ui_h.find(key_contains=("-addr-in",)))
        ui_h.set_text(addr, f"{services.origin_a}/", submit_enter=True)
        ui_h.wait_for("Origin A HTTP hit", 8.0, lambda: services.audit.count("origin_a", "/") >= 1)
        return {"origin_a_hits": services.audit.count("origin_a"), "webview_count": ui_h.webview_count(), "loaded": True}

    def v23_neg() -> dict[str, Any]:
        addr = ui_h.wait_for("V23 browser address input (neg)", 5.0, lambda: ui_h.find(key_contains=("-addr-in",)))
        before_a = services.audit.count("origin_a")
        ui_h.set_text(addr, "javascript:alert(1)", submit_enter=True)
        err = ui_h.wait_for("V23 blocked scheme error bar", 5.0, lambda: ui_h.find(key_contains=("-err",)))
        dismiss = ui_h.wait_for("V23 error banner dismiss button", 5.0, lambda: ui_h.find(key_contains=("-err-dismiss",)))
        ui_h.click(dismiss)
        # 收尾关闭浏览器标签与右侧栏，避免活体 WebView 残留污染后续非网页视图（V24/V25/matrix）的 WebView=0 断言。
        for _ in range(6):
            close_tab = ui_h.find(key_contains=("-tab-close-",))
            if close_tab is None:
                break
            ui_h.click(close_tab)
        panel_close = ui_h.find(key_contains=("panel-tab-close-",))
        if panel_close is not None:
            ui_h.click(panel_close)
            ui_h.tick_animation(0.25)
        toggle = ui_h.find(keys=("panel-toggle",))
        if toggle is not None and ui_h.find(keys=("panel-tabs-scroll",)) is not None:
            ui_h.click(toggle)
            ui_h.tick_animation(0.35)
        ui_h.wait_for("V23 browser cleanup webview_count == 0", 5.0, lambda: ui_h.webview_count() == 0)
        if services.audit.count("origin_a") != before_a:
            raise AssertionError("V23 blocked javascript: scheme unexpectedly triggered HTTP request")
        return {
            "blocked_scheme_banner": err is not None,
            "no_extra_http_hit": True,
            "cleanup_webview_count": ui_h.webview_count(),
            "cleanup_webview_zero": ui_h.webview_count() == 0,
        }

    record_view("V23", "browser panel real Origin A load", v23_pos, "browser blocked javascript: scheme error bar", v23_neg)

    # --- V24: web/browser native_settings ---
    def v24_pos() -> dict[str, Any]:
        ui_h.open_settings_section(("浏览器", "Browser"), nav_key="snav-browser")
        ctrl = ui_h.wait_for(
            "V24 browser settings controls",
            5.0,
            lambda: ui_h.find(keys=("browser-set-default-open", "browser-bm-url-in", "browser-bm-add-btn")),
        )
        bm_url = ui_h.wait_for("V24 browser bookmark url input", 5.0, lambda: ui_h.find(keys=("browser-bm-url-in",)))
        add_btn = ui_h.wait_for(
            "V24 browser bookmark add button",
            5.0,
            lambda: ui_h.find(keys=("browser-bm-add-btn",)) or ui_h.find(labels=("添加", "Add", "Bookmark this page")),
        )
        ui_h.set_text(bm_url, f"{services.origin_a}/", submit_enter=False)
        ui_h.click(add_btn)
        bm_row = ui_h.wait_for(
            "V24 added bookmark row visible",
            6.0,
            lambda: ui_h.find(key_prefixes=("browser-set-bm-", "browser-bm-open-"))
            or ui_h.find(contains=(f"{services.origin_a}",)),
        )
        return {"browser_settings_mounted": ctrl is not None, "bookmark_added": bm_row is not None}

    def v24_neg() -> dict[str, Any]:
        bm_url = ui_h.wait_for("V24 browser bookmark url input (neg)", 5.0, lambda: ui_h.find(keys=("browser-bm-url-in",)))
        add_btn = ui_h.wait_for("V24 browser bookmark add button (neg)", 5.0, lambda: ui_h.find(keys=("browser-bm-add-btn",)))
        before_bm_count = len(ui_h.find_all(key_prefixes=("browser-bm-open-",)))
        ui_h.set_text(bm_url, "javascript:void(0)", submit_enter=False)
        ui_h.click(add_btn)
        err_node = ui_h.wait_for(
            "V24 invalid bookmark scheme error message",
            5.0,
            lambda: ui_h.find(contains=("请输入合法的 http:// 或 https://", "valid http://")),
        )
        after_bm_rows = ui_h.find_all(key_prefixes=("browser-bm-open-",))
        if len(after_bm_rows) != before_bm_count:
            raise AssertionError(
                f"V24 invalid javascript: bookmark changed row count: {before_bm_count} -> {len(after_bm_rows)}"
            )
        for row in after_bm_rows:
            row_text = f"{row.get('label') or ''} {row.get('text') or ''}".lower()
            if "javascript:void(0)" in row_text:
                raise AssertionError(f"V24 invalid javascript: bookmark was unexpectedly saved: {row}")
        ui_h.close_settings()
        unmounted = ui_h.wait_for(
            "V24 browser settings unmounted",
            5.0,
            lambda: ui_h.find(keys=("browser-set-default-open", "browser-bm-url-in")) is None,
        )
        return {
            "invalid_bookmark_error_shown": err_node is not None,
            "bookmark_count_unchanged": len(after_bm_rows) == before_bm_count,
            "invalid_bookmark_rejected_and_closed": bool(unmounted),
        }

    record_view("V24", "browser settings bookmark & toggle", v24_pos, "browser invalid bookmark scheme & close", v24_neg)

    # --- V25: ops/usage settings ---
    def v25_pos() -> dict[str, Any]:
        ui_h.open_settings_section(("使用统计", "用量", "Usage"), nav_key="snav-usage")
        ui_h.wait_for(
            "V25 usage settings controls",
            5.0,
            lambda: ui_h.find(keys=("usage-refresh-btn", "usage-export-csv-btn", "usage-search-input")),
        )
        kpis = ui_h.wait_for(
            "V25 usage KPIs loaded",
            6.0,
            lambda: ui_h.find_all(key_prefixes=("usage-kpi-",)) or None,
        )
        prov_btn = ui_h.wait_for("V25 usage provider filter button", 5.0, lambda: ui_h.find(keys=("usage-provider-btn",)))
        ui_h.click(prov_btn)
        ui_h.cli.key("Escape", window=ui_h.main_wid)
        ui_h.settle()
        return {"kpi_count": len(kpis), "spend_loaded": len(kpis) > 0}

    def v25_neg() -> dict[str, Any]:
        search = ui_h.wait_for("V25 usage search input", 5.0, lambda: ui_h.find(keys=("usage-search-input",)))
        ui_h.set_text(search, "__no_matching_model_xyz__")
        export_disabled = ui_h.wait_for(
            "V25 usage export CSV button disabled on empty search",
            6.0,
            lambda: (
                (btn := ui_h.find(keys=("usage-export-csv-btn",))) is not None
                and "disabled" in (btn.get("states") or [])
            ),
        )
        ui_h.set_text(search, "")
        ui_h.close_settings()
        unmounted = ui_h.wait_for(
            "V25 usage settings unmounted",
            5.0,
            lambda: ui_h.find(keys=("usage-refresh-btn", "usage-export-csv-btn")) is None,
        )
        return {
            "empty_search_disables_export": bool(export_disabled),
            "unmounted": bool(unmounted),
        }

    record_view("V25", "usage KPIs, spend ledger & provider filter", v25_pos, "unmatched search empty state & disabled export", v25_neg)

    passed_cnt = sum(1 for e in entries_out if e["status"] == "PASS")
    return {
        "suite": "views",
        "total_entries": len(entries_out),
        "expected_entries": len(BUILTIN_VIEW_CATALOG),
        "passed": passed_cnt,
        "failed": len(entries_out) - passed_cnt,
        "status": "PASS" if passed_cnt == len(BUILTIN_VIEW_CATALOG) else "FAIL",
        "entries": entries_out,
    }


def run_matrix_suite(ui_h: UIHelper, home_dir: Path) -> dict[str, Any]:
    """执行 T07 覆盖维度矩阵（明暗主题、紧凑/宽布局、减弱动效、中英热切、键盘/预编辑钩子与 Go 预编辑单测），单列 T07-M 人工签收。"""
    results: dict[str, Any] = {}

    # 1. 明暗主题切换（light ↔ dark）亮度反转核验
    def test_theme() -> dict[str, Any]:
        ui_h.open_settings_section(("外观", "Appearance"), nav_key="snav-appearance")
        light_btn = ui_h.wait_for(
            "light theme card",
            5.0,
            lambda: ui_h.find(keys=("set-theme-card-light",)) or ui_h.find(role="button", labels=("浅色", "Light")),
        )
        ui_h.click(light_btn)
        ui_h.tick_animation(0.38)
        f_light = ui_h.snap("matrix_theme_light")

        dark_btn = ui_h.wait_for(
            "dark theme card",
            5.0,
            lambda: ui_h.find(keys=("set-theme-card-dark",)) or ui_h.find(role="button", labels=("深色", "Dark")),
        )
        ui_h.click(dark_btn)
        ui_h.tick_animation(0.38)
        f_dark = ui_h.snap("matrix_theme_dark")

        # 恢复浅色，保持后续矩阵基线一致
        ui_h.click(
            ui_h.wait_for(
                "light restore card",
                5.0,
                lambda: ui_h.find(keys=("set-theme-card-light",)) or ui_h.find(role="button", labels=("浅色", "Light")),
            )
        )
        ui_h.tick_animation(0.38)
        inverted = f_dark["mean_luma"] < f_light["mean_luma"] - 40
        if not inverted:
            raise AssertionError(f"theme luma did not invert: light={f_light['mean_luma']} dark={f_dark['mean_luma']}")
        return {"light_luma": f_light["mean_luma"], "dark_luma": f_dark["mean_luma"], "inverted": inverted}

    results["theme_light_dark"] = _run_case(ui_h, "T07 theme light<->dark", test_theme, frame_name="matrix_theme_done", expect_zero_webview=True)

    # 2. 紧凑与宽布局适配（不触碰用户全局目录，通过真实侧栏+右侧面板开合与宽窄对话区切换校验越界/截断）
    def test_layout_compact_wide() -> dict[str, Any]:
        ui_h.close_settings()
        ui_h.go_home_and_select_session("E2E 27视图总控主会话")
        f_wide = ui_h.snap("matrix_layout_wide")
        nodes_wide = ui_h.nodes()

        # 展开右侧面板压窄主对话列，检查无负坐标与零宽截断控件
        ui_h.ensure_right_panel_open()
        f_compact = ui_h.snap("matrix_layout_compact_split")
        nodes_compact = ui_h.nodes()
        bad_bounds = [
            n.get("key") or n.get("label")
            for n in nodes_compact
            if (n.get("bounds") or {}).get("width", 0) < 0 or (n.get("bounds") or {}).get("height", 0) < 0
        ]
        if bad_bounds:
            raise AssertionError(f"negative bounds detected in compact split layout: {bad_bounds[:8]}")
        if f_compact["sha256"] == f_wide["sha256"]:
            raise AssertionError("compact split layout frame hash did not change from wide layout")
        toggle = ui_h.wait_for("T07 layout panel-toggle", 5.0, lambda: ui_h.find(keys=("panel-toggle",)))
        ui_h.click(toggle)
        ui_h.tick_animation(0.35)
        ui_h.wait_for("T07 layout right panel closed", 5.0, lambda: ui_h.find(keys=("panel-tabs-scroll",)) is None)
        return {
            "wide_nodes": len(nodes_wide),
            "compact_nodes": len(nodes_compact),
            "wide_sha": f_wide["sha256"],
            "compact_sha": f_compact["sha256"],
            "negative_bounds_count": len(bad_bounds),
            "layout_shifted": f_compact["sha256"] != f_wide["sha256"],
        }

    results["layout_compact_wide"] = _run_case(ui_h, "T07 compact vs wide layout", test_layout_compact_wide, frame_name="matrix_layout_done")

    # 3. 减弱动效偏好（reduceMotion on <-> off，精确命中 set-reducemotion-opt-1 / -opt-2）
    def test_reduced_motion() -> dict[str, Any]:
        ui_h.open_settings_section(("交互动效", "Motion"), nav_key="snav-motion")
        prefs_path = home_dir / "preferences.json"
        on_btn = ui_h.wait_for(
            "T07 reduceMotion ON segmented option",
            5.0,
            lambda: ui_h.find(keys=("set-reducemotion-opt-1",)),
        )
        ui_h.click(on_btn)
        ui_h.tick_animation(0.25)
        ui_h.wait_for(
            "T07 reduceMotion persisted as on",
            5.0,
            lambda: json.loads(prefs_path.read_text(encoding="utf-8")).get("reduceMotion") == "on",
        )
        off_btn = ui_h.wait_for(
            "T07 reduceMotion OFF segmented option",
            5.0,
            lambda: ui_h.find(keys=("set-reducemotion-opt-2",)),
        )
        ui_h.click(off_btn)
        ui_h.tick_animation(0.25)
        ui_h.wait_for(
            "T07 reduceMotion restored to off",
            5.0,
            lambda: json.loads(prefs_path.read_text(encoding="utf-8")).get("reduceMotion") == "off",
        )
        saved = json.loads(prefs_path.read_text(encoding="utf-8"))
        ui_h.close_settings()
        return {
            "reduce_motion_pref": saved.get("reduceMotion"),
            "toggled_on_and_restored_off": saved.get("reduceMotion") == "off",
        }

    results["reduced_motion"] = _run_case(ui_h, "T07 reducedMotion preference", test_reduced_motion, frame_name="matrix_reduced_motion", expect_zero_webview=True)

    # 4. 中英文切换（zh-Hans <-> en）验证原生视图与侧栏独立页标题实时刷新、零中文残留
    def test_locale_switch() -> dict[str, Any]:
        ui_h.open_settings_section(("常规", "General"), nav_key="snav-general")
        zh_btn = ui_h.wait_for("简体中文 button", 5.0, lambda: ui_h.find(labels=("简体中文",)))
        ui_h.click(zh_btn)
        ui_h.wait_for("zh nav visible", 5.0, lambda: ui_h.find(labels=("外观",)))
        f_zh = ui_h.snap("matrix_locale_zh")

        en_btn = ui_h.wait_for("English button", 5.0, lambda: ui_h.find(labels=("English",)))
        ui_h.click(en_btn)
        ui_h.wait_for("en nav visible", 5.0, lambda: ui_h.find(labels=("Appearance",)))
        # 验证内置原生视图（Usage）文案同步切到英文。
        ui_h.open_settings_section(("Usage",), nav_key="snav-usage")
        en_refresh = ui_h.wait_for("Usage English refresh button", 5.0, lambda: ui_h.find(keys=("usage-refresh-btn",)))
        en_usage_ok = str(en_refresh.get("label") or "").strip() == "Refresh"
        if not en_usage_ok:
            raise AssertionError(f"Usage refresh button did not switch to English: {en_refresh}")
        f_en = ui_h.snap("matrix_locale_en")

        # 必须先关闭设置弹窗暴露主窗侧栏，再强制断言英文态下 scheduled 与 gallery 侧栏入口均存在、非空且零中文残留！
        ui_h.close_settings()
        en_sched = ui_h.wait_for(
            "T07 English scheduled rail button",
            5.0,
            lambda: ui_h.find(keys=("topnav-ext:plume.scheduled:scheduled-btn",)),
        )
        en_gallery = ui_h.wait_for(
            "T07 English gallery rail button",
            5.0,
            lambda: ui_h.find(keys=("shortcut-ext:plume.image:gallery-btn",)),
        )
        en_sched_label = str(en_sched.get("label") or "").strip()
        en_gallery_label = str(en_gallery.get("label") or "").strip()
        if not en_sched_label or any("\u4e00" <= ch <= "\u9fff" for ch in en_sched_label):
            raise AssertionError(f"scheduled rail button empty or kept Chinese in English locale: {en_sched!r}")
        if not en_gallery_label or any("\u4e00" <= ch <= "\u9fff" for ch in en_gallery_label):
            raise AssertionError(f"gallery rail button empty or kept Chinese in English locale: {en_gallery!r}")

        # 切回中文
        ui_h.open_settings_section(("General",), nav_key="snav-general")
        ui_h.click(ui_h.wait_for("简体中文 return", 5.0, lambda: ui_h.find(labels=("简体中文",))))
        ui_h.wait_for("zh restored", 5.0, lambda: ui_h.find(labels=("外观",)))
        ui_h.close_settings()
        if f_en["sha256"] == f_zh["sha256"]:
            raise AssertionError("locale switch frame hash unchanged")
        return {
            "en_usage_refreshed": en_usage_ok,
            "en_scheduled_label": en_sched_label,
            "en_gallery_label": en_gallery_label,
            "en_rail_labels_zero_cjk": True,
            "zh_sha": f_zh["sha256"],
            "en_sha": f_en["sha256"],
        }

    results["locale_zh_en"] = _run_case(ui_h, "T07 locale zh-Hans<->en native refresh", test_locale_switch, frame_name="matrix_locale_done", expect_zero_webview=True)

    # 5. 键盘导航（Esc / Tab）+ T07 隐藏窗草稿保留/跨会话隔离恢复 + 真实 Go 预编辑组合态单测（MyGo automation socket 不暴露 markedText/preedit 事件）
    def test_keyboard_and_preedit_hook() -> dict[str, Any]:
        def _locate_composer(desc: str) -> dict[str, Any]:
            return ui_h.wait_for(
                desc,
                5.0,
                lambda: ui_h.find(role="textField", key_contains=("composer",)) or ui_h.find(role="textField"),
            )

        ui_h.go_home_and_select_session("E2E 干净隔离空白会话")
        comp = _locate_composer("composer input for preedit hook")
        ui_h.click(comp)
        # 隐藏窗层：通过 automation act(setValue / insertText) 验证草稿保留与文本插入。
        ui_h.cli.act("setValue", window=ui_h.main_wid, node_id=str(comp["id"]), text="草稿前缀 ")
        ui_h.cli.act("insertText", window=ui_h.main_wid, node_id=str(comp["id"]), text="预编辑片段")
        ui_h.settle()
        refreshed = ui_h.find(keys=(str(comp.get("key")),)) if comp.get("key") else ui_h.find(role="textField")
        val_after = str((refreshed or {}).get("value") or "")
        if "草稿前缀" not in val_after or "预编辑片段" not in val_after:
            raise AssertionError(f"T07 composer draft/insertText value mismatch: got {val_after!r}")

        # V015：清空草稿前跨会话切换再切回，核对另一会话零串稿、原会话完整恢复且仅保留一份。
        ui_h.go_home_and_select_session("E2E 27视图总控主会话")
        other_comp = _locate_composer("T07 composer input on main session for draft isolation")
        other_val = str(other_comp.get("value") or "")
        if "草稿前缀" in other_val or "预编辑片段" in other_val:
            raise AssertionError(
                f"T07 composer draft leaked into main session after switch: got {other_val!r}"
            )
        draft_isolated = True

        ui_h.go_home_and_select_session("E2E 干净隔离空白会话")
        restored_comp = _locate_composer("T07 composer input on empty session for draft restore")
        ui_h.click(restored_comp)
        restored_comp = _locate_composer("T07 composer input after focusing returned empty session")
        restored_val = str(restored_comp.get("value") or "")
        if (
            restored_val != val_after
            or restored_val.count("草稿前缀") != 1
            or restored_val.count("预编辑片段") != 1
        ):
            raise AssertionError(
                f"T07 composer draft restore mismatch after switching back: "
                f"expected {val_after!r} once, got {restored_val!r}"
            )
        draft_restored = True

        # 切回后基于重新定位并聚焦的活跃输入框清空测试草稿，再继续原有 Tab / Esc / Go 预编辑断言。
        ui_h.cli.act("setValue", window=ui_h.main_wid, node_id=str(restored_comp["id"]), text="")
        ui_h.settle()
        f0 = ui_h.focus_id()
        # Tab 焦点移动 + Esc 关闭设置浮层
        ui_h.cli.key("Tab", window=ui_h.main_wid)
        ui_h.settle()
        f_after_tab = ui_h.focus_id()
        ui_h.open_settings()
        ui_h.cli.key("Escape", window=ui_h.main_wid)
        ui_h.tick_animation(0.30)
        esc_closed = ui_h.wait_for("settings closed by Esc", 5.0, lambda: ui_h.find(keys=("settings-card",)) is None)

        # Go 真实预编辑单测层：覆盖 pluginsurface 零重建保焦/预编辑 + richinput IME 组合态生命周期与提交/取消。
        go_env = os.environ.copy()
        go_env["GOWORK"] = "off"
        go_env.setdefault("GOMAXPROCS", "4")
        preedit_runs = [
            (
                "./internal/ui/engines/pluginsurface",
                "^TestZeroRebuildPreservesFocusAndIMEPreeditAcrossRevisionUpdates$",
            ),
            (
                "./internal/ui/engines/richinput",
                "^(TestT3RichInputIMECollapseCloseReopenAndLateDetachSafety|TestGhostSuggestionHiddenAndTabIgnoredDuringIMEComposition|TestNonEmptyDocIMECompositionDetectionKeyYieldAndNoGap|TestDetectParagraphIMEComposeWithSelectionAndStalePostGuard)$",
            ),
        ]
        go_preedit_results: list[dict[str, Any]] = []
        for pkg, pattern in preedit_runs:
            proc = subprocess.run(
                ["go", "test", "-trimpath=false", "-count=1", "-run", pattern, pkg],
                cwd=str(REPO_ROOT),
                env=go_env,
                capture_output=True,
                text=True,
                check=False,
            )
            if proc.returncode != 0 or "ok" not in proc.stdout:
                raise AssertionError(
                    f"T07 Go preedit unit tests failed in {pkg} (rc={proc.returncode}):\n{proc.stdout}\n{proc.stderr}"
                )
            go_preedit_results.append({"pkg": pkg, "pattern": pattern, "passed": True})

        return {
            "focus_before_tab": f0,
            "focus_after_tab": f_after_tab,
            "draft_value_observed": val_after,
            "hidden_window_draft_verified": True,
            "draft_isolated": draft_isolated,
            "draft_restored": draft_restored,
            "esc_closed_settings": bool(esc_closed),
            "go_preedit_unit_tests_passed": True,
            "go_preedit_tests": go_preedit_results,
            "automation_socket_preedit_event": "unsupported_by_mygo_automation_protocol_setValue_insertText_only",
        }

    results["keyboard_and_preedit_t07"] = _run_case(
        ui_h,
        "T07 keyboard Tab/Esc, draft retention & Go IME preedit tests",
        test_keyboard_and_preedit_hook,
        frame_name="matrix_kbd_preedit",
        expect_zero_webview=True,
    )

    all_auto_pass = all(v["passed"] for v in results.values())
    return {
        "suite": "matrix",
        "status": "PASS" if all_auto_pass else "FAIL",
        "checks": results,
        # 严格拆分 T07-M：绝不伪称隐藏无焦点自动化已完成真机系统输入法候选窗核销。
        "T07_M_manual_ime_signoff": {
            "id": "T07-M",
            "status": "PENDING_MANUAL_SIGN_OFF",
            "reason": "PLUME_E2E_HIDDEN=1 hidden unfocused window cannot drive macOS foreground IME candidate window; requires foreground human sign-off on address bar, settings forms, side-chat, and main chat composer.",
        },
    }


def run_browser_suite(
    ui_h: UIHelper,
    services: IsolatedTestServices,
) -> dict[str, Any]:
    """执行 T08 真实多来源浏览器回路（Origin A/B/C、前进后退/标签/收藏/视口缩放/检视、真实 window.open 弹窗回写、跨源与作用域边界、弹出回嵌清理）。"""
    steps: dict[str, Any] = {}
    observations: list[str] = []

    # 1. 加载 Origin A 并核对真实 HTTP 请求与渲染状态
    def step_load_origin_a() -> dict[str, Any]:
        ui_h.go_home_and_select_session("E2E 干净隔离空白会话")
        ui_h.launch_panel_from_start(("浏览器", "Browser"), slot_key_contains="plume.browser")
        addr = ui_h.wait_for("browser addr-in", 6.0, lambda: ui_h.find(key_contains=("-addr-in",)))
        before_hits = services.audit.count("origin_a", "/")
        ui_h.set_text(addr, f"{services.origin_a}/", submit_enter=True)
        ui_h.wait_for("Origin A primary GET", 10.0, lambda: services.audit.count("origin_a", "/") > before_hits)
        ui_h.wait_for("Origin A /api/loaded primary", 8.0, lambda: services.audit.count("origin_a", "/api/loaded") >= 1)
        ui_h.settle()
        wv = ui_h.webview_count()
        if wv == 0:
            observations.append("Hidden macOS window reported 0 webView accessibility nodes despite Origin A HTTP load; verified via server audit.")
        return {
            "origin_a_url": f"{services.origin_a}/",
            "origin_a_hits": services.audit.count("origin_a"),
            "origin_a_loaded_api_hits": services.audit.count("origin_a", "/api/loaded"),
            "origin_a_loaded": True,
            "webview_nodes": wv,
        }

    steps["load_origin_a"] = _run_case(ui_h, "T08 load Origin A via omnibox", step_load_origin_a, frame_name="t08_origin_a")

    # 2. 二级页 + 后退/前进 + 收藏 + 视口/缩放 + 检视模式 + 新建标签（全部必选硬断言，禁止 if btn: 跳过）
    def step_nav_tabs_tools() -> dict[str, Any]:
        addr = ui_h.wait_for("T08 addr-in for page2", 5.0, lambda: ui_h.find(key_contains=("-addr-in",)))
        before_p2 = services.audit.count("origin_a", "/page2")
        ui_h.set_text(addr, f"{services.origin_a}/page2", submit_enter=True)
        ui_h.wait_for("T08 Origin A page2 GET", 8.0, lambda: services.audit.count("origin_a", "/page2") > before_p2)
        ui_h.wait_for(
            "T08 address bar synced to /page2",
            6.0,
            lambda: "/page2" in str((ui_h.find(key_contains=("-addr-in",)) or {}).get("value") or ""),
        )

        # 必选：后退（返回 Origin A 首页）与前进（回到 /page2）
        back_btn = ui_h.wait_for(
            "T08 enabled back button",
            6.0,
            lambda: (
                b
                if (b := ui_h.find(key_contains=("-back",))) is not None
                and "disabled" not in (b.get("states") or [])
                else None
            ),
        )
        ui_h.click(back_btn)
        ui_h.wait_for(
            "T08 address bar returned from /page2 after Back",
            6.0,
            lambda: (
                (val := str((ui_h.find(key_contains=("-addr-in",)) or {}).get("value") or "")) != ""
                and "/page2" not in val
            ),
        )
        fwd_btn = ui_h.wait_for(
            "T08 enabled forward button",
            6.0,
            lambda: (
                b
                if (b := ui_h.find(key_contains=("-fwd",))) is not None
                and "disabled" not in (b.get("states") or [])
                else None
            ),
        )
        ui_h.click(fwd_btn)
        ui_h.wait_for(
            "T08 address bar returned to /page2 after Forward",
            6.0,
            lambda: "/page2" in str((ui_h.find(key_contains=("-addr-in",)) or {}).get("value") or ""),
        )

        # 必选：收藏星标切换并验证状态标签翻转
        star = ui_h.wait_for(
            "T08 enabled bookmark star button",
            5.0,
            lambda: (
                s
                if (s := ui_h.find(key_contains=("-star",))) is not None
                and "disabled" not in (s.get("states") or [])
                else None
            ),
        )
        star_label_before = str(star.get("label") or "").strip()
        ui_h.click(star)
        star_label_after = ui_h.wait_for(
            "T08 bookmark star label flipped after click",
            5.0,
            lambda: (
                lbl
                if (lbl := str((ui_h.find(key_contains=("-star",)) or {}).get("label") or "").strip())
                and lbl != star_label_before
                else None
            ),
        )

        # 必选：视口与缩放弹层（缩放 +10% -> 恢复 100% -> 切平板预设 -> 恢复自适应）
        vp_btn = ui_h.wait_for(
            "T08 enabled viewport button",
            5.0,
            lambda: (
                v
                if (v := ui_h.find(key_contains=("-vp-btn",))) is not None
                and "disabled" not in (v.get("states") or [])
                else None
            ),
        )
        ui_h.click(vp_btn)
        ui_h.wait_for("T08 viewport popover opened", 5.0, lambda: ui_h.find(key_contains=("-vp-popover",)))
        zoom_in = ui_h.wait_for("T08 zoom-in button", 5.0, lambda: ui_h.find(key_contains=("-zoom-in",)))
        ui_h.click(zoom_in)
        ui_h.wait_for("T08 zoom changed to 110%", 5.0, lambda: ui_h.find(contains=("110%",)))
        zoom_out = ui_h.wait_for("T08 zoom-out button", 5.0, lambda: ui_h.find(key_contains=("-zoom-out",)))
        ui_h.click(zoom_out)
        ui_h.wait_for("T08 zoom restored to 100%", 5.0, lambda: ui_h.find(contains=("100%",)))
        vp_tablet = ui_h.wait_for("T08 tablet viewport preset", 5.0, lambda: ui_h.find(key_contains=("-vp-tablet",)))
        ui_h.click(vp_tablet)
        ui_h.wait_for("T08 viewport popover closed after preset", 5.0, lambda: ui_h.find(key_contains=("-vp-popover",)) is None)
        ui_h.click(ui_h.wait_for("T08 viewport button reopen", 5.0, lambda: ui_h.find(key_contains=("-vp-btn",))))
        ui_h.wait_for("T08 viewport popover reopened", 5.0, lambda: ui_h.find(key_contains=("-vp-popover",)))
        vp_resp = ui_h.wait_for("T08 responsive viewport preset", 5.0, lambda: ui_h.find(key_contains=("-vp-responsive",)))
        ui_h.click(vp_resp)
        ui_h.wait_for("T08 viewport popover closed after responsive restore", 5.0, lambda: ui_h.find(key_contains=("-vp-popover",)) is None)

        # 必选：元素检视模式开启（验证底部检视浮囊出现）并点击关闭退出
        insp_btn = ui_h.wait_for(
            "T08 enabled inspect button",
            5.0,
            lambda: (
                ib
                if (ib := ui_h.find(key_contains=("-inspect-btn",))) is not None
                and "disabled" not in (ib.get("states") or [])
                else None
            ),
        )
        ui_h.click(insp_btn)
        ui_h.wait_for("T08 inspect active banner visible", 5.0, lambda: ui_h.find(key_contains=("-inspect-banner",)))
        insp_cancel = ui_h.wait_for("T08 inspect cancel button", 5.0, lambda: ui_h.find(key_contains=("-inspect-cancel",)))
        ui_h.click(insp_cancel)
        ui_h.wait_for("T08 inspect banner dismissed", 5.0, lambda: ui_h.find(key_contains=("-inspect-banner",)) is None)

        # 必选：新建标签（兼容双顶栏 -new-tab 与单顶栏 panel-add-tab → panel-start-search-input，断言网页标签数真实递增）
        new_tab = ui_h.find(key_contains=("-new-tab",))
        if new_tab is not None:
            close_key = "-tab-close-"
            tabs_before = len(ui_h.find_all(key_contains=(close_key,)))
            ui_h.click(new_tab)
            addr2 = ui_h.wait_for("T08 addr-in for new tab", 5.0, lambda: ui_h.find(key_contains=("-addr-in",)))
            ui_h.set_text(addr2, f"{services.origin_a}/", submit_enter=True)
        else:
            close_key = "panel-inline-tab-close-"
            tabs_before = len(ui_h.find_all(key_contains=(close_key,)))
            add_btn = ui_h.wait_for("T08 panel-add-tab button", 5.0, lambda: ui_h.find(keys=("panel-add-tab",)))
            ui_h.click(add_btn)
            start_in = ui_h.wait_for(
                "T08 start-pane omnibox input",
                5.0,
                lambda: ui_h.find(key_contains=("panel-start-search-input",)),
            )
            ui_h.set_text(start_in, f"{services.origin_a}/", submit_enter=True)
        tabs_after = ui_h.wait_for(
            "T08 tab count incremented after new tab navigation",
            6.0,
            lambda: (
                cnt
                if (cnt := len(ui_h.find_all(key_contains=(close_key,)))) > tabs_before
                else None
            ),
        )
        return {
            "page2_hits": services.audit.count("origin_a", "/page2"),
            "back_and_forward_verified": True,
            "star_toggled": star_label_after != star_label_before,
            "star_label_before": star_label_before,
            "star_label_after": star_label_after,
            "viewport_and_zoom_verified": True,
            "inspect_mode_verified": True,
            "tabs_before": tabs_before,
            "tabs_after": tabs_after,
            "new_tab_opened": tabs_after > tabs_before,
        }

    steps["nav_tabs_tools"] = _run_case(ui_h, "T08 back/fwd/tabs/bookmark/viewport/zoom/inspect", step_nav_tabs_tools, frame_name="t08_tools")

    # 3. 真实弹窗回路：在 Origin A 页面内经真实点击 #open-popup 触发 window.open('/popup-login')，验证弹窗加载并向 opener 回写标记
    def step_popup_window_open_writeback() -> dict[str, Any]:
        if services.audit.count("origin_a", "/popup-login") != 0:
            raise AssertionError("T08 /popup-login was hit before real window.open click test")
        if services.audit.count("origin_a", "/api/writeback") != 0:
            raise AssertionError("T08 /api/writeback was hit before real window.open click test")

        ui_h.send_chat_prompt("E2E_TRIGGER_POPUP_A")
        allow_a = ui_h.wait_for(
            "T08 Origin A approval allow-once for popup flow",
            10.0,
            lambda: ui_h.find(key_contains=("-apr-allow-",))
            or ui_h.find(key_contains=("-once-",))
            or ui_h.find(labels=("允许一次", "Allow once")),
        )
        ui_h.click(allow_a)
        ui_h.wait_for("T08 real window.open loaded /popup-login", 12.0, lambda: services.audit.count("origin_a", "/popup-login") >= 1)
        ui_h.wait_for("T08 popup executed /api/popup-done", 10.0, lambda: services.audit.count("origin_a", "/api/popup-done") >= 1)
        ui_h.wait_for("T08 popup wrote back to opener via /api/writeback", 10.0, lambda: services.audit.count("origin_a", "/api/writeback") >= 1)
        ui_h.wait_agent_idle()

        popup_done_events = services.audit.events("origin_a", "/api/popup-done")
        writeback_events = services.audit.events("origin_a", "/api/writeback")
        has_opener = any("opener=1" in str(ev.get("query") or "") for ev in popup_done_events)
        has_token = any("token=popup-ok" in str(ev.get("query") or "") for ev in writeback_events)
        if not has_opener or not has_token:
            raise AssertionError(
                f"T08 popup opener writeback incomplete: popup_done={popup_done_events!r}, writeback={writeback_events!r}"
            )
        return {
            "popup_login_hits": services.audit.count("origin_a", "/popup-login"),
            "popup_done_hits": len(popup_done_events),
            "writeback_hits": len(writeback_events),
            "popup_opener_verified": has_opener,
            "opener_writeback_token_verified": has_token,
        }

    steps["popup_window_open_writeback"] = _run_case(
        ui_h,
        "T08 real click window.open('/popup-login') & opener writeback",
        step_popup_window_open_writeback,
        frame_name="t08_popup_writeback",
    )

    # 4. 跨源访问 Origin B：拒绝路径（严格断言 Origin B /restricted 访问次数为 0）
    def step_cross_origin_deny() -> dict[str, Any]:
        b_before = services.audit.count("origin_b", "/restricted")
        if b_before != 0:
            raise AssertionError(f"Origin B /restricted already hit before deny test: {b_before}")
        ui_h.send_chat_prompt("E2E_TRIGGER_BROWSER_B")
        deny_btn = ui_h.wait_for(
            "Origin B cross-origin deny button",
            10.0,
            lambda: ui_h.find(key_contains=("-apr-deny-",))
            or ui_h.find(key_contains=("-deny-",))
            or ui_h.find(labels=("拒绝", "Deny")),
        )
        ui_h.click(deny_btn)
        ui_h.wait_agent_idle()
        time.sleep(0.25)
        ui_h.settle()
        b_after = services.audit.count("origin_b", "/restricted")
        if b_after != 0:
            raise AssertionError(f"Origin B /restricted must have 0 hits after deny, got {b_after}")
        return {"origin_b_restricted_hits_after_deny": b_after, "denied_zero_hits": b_after == 0}

    steps["cross_origin_deny"] = _run_case(ui_h, "T08 cross-origin Origin B DENY (0 hits)", step_cross_origin_deny, frame_name="t08_deny_b")

    # 5. 跨源访问 Origin B：批准路径 + 双重授权作用域反例（Origin B eval /forbidden 被拒 + 未批准 Origin C /forbidden 被拒）
    def step_cross_origin_allow_and_scope() -> dict[str, Any]:
        ui_h.send_chat_prompt("E2E_TRIGGER_BROWSER_B")
        allow_btn = ui_h.wait_for(
            "Origin B cross-origin allow-once button",
            10.0,
            lambda: ui_h.find(key_contains=("-apr-allow-",))
            or ui_h.find(key_contains=("-once-",))
            or ui_h.find(labels=("允许一次", "Allow once", "允许", "Allow")),
        )
        ui_h.click(allow_btn)
        ui_h.wait_for(
            "Origin B /restricted GET after allow",
            10.0,
            lambda: services.audit.count("origin_b", "/restricted") >= 1,
        )
        ui_h.wait_agent_idle()

        # 反例 1：批准 Origin B 导航后，Agent 尝试经 browser_act(eval) 访问 Origin B /forbidden，必须触发独立 eval 审批并被拒。
        ui_h.send_chat_prompt("E2E_TRIGGER_BROWSER_EVAL_FORBIDDEN")
        deny_eval = ui_h.wait_for(
            "T08 Origin B eval /forbidden deny button",
            10.0,
            lambda: ui_h.find(key_contains=("-apr-deny-",))
            or ui_h.find(key_contains=("-deny-",))
            or ui_h.find(labels=("拒绝", "Deny")),
        )
        ui_h.click(deny_eval)
        ui_h.wait_agent_idle()

        # 反例 2：批准 Origin B 后，Agent 主动尝试打开另一受限来源 Origin C /forbidden，必须被独立审批拦截并拒绝。
        ui_h.send_chat_prompt("E2E_TRIGGER_BROWSER_ORIGIN_C_FORBIDDEN")
        deny_c = ui_h.wait_for(
            "T08 Origin C /forbidden deny button",
            10.0,
            lambda: ui_h.find(key_contains=("-apr-deny-",))
            or ui_h.find(key_contains=("-deny-",))
            or ui_h.find(labels=("拒绝", "Deny")),
        )
        ui_h.click(deny_c)
        ui_h.wait_agent_idle()
        time.sleep(0.25)
        ui_h.settle()

        restricted_hits = services.audit.count("origin_b", "/restricted")
        origin_b_forbidden = services.audit.count("origin_b", "/forbidden")
        origin_c_forbidden = services.audit.count("origin_c", "/forbidden")
        total_forbidden = sum(1 for ev in services.audit.events() if str(ev.get("path") or "") == "/forbidden")
        if restricted_hits < 1:
            raise AssertionError(f"Origin B /restricted expected >= 1 hits, got {restricted_hits}")
        if origin_b_forbidden != 0 or origin_c_forbidden != 0 or total_forbidden != 0:
            raise AssertionError(
                f"Unauthorized /forbidden hit detected: origin_b={origin_b_forbidden}, origin_c={origin_c_forbidden}, total={total_forbidden}"
            )
        return {
            "origin_b_restricted_hits": restricted_hits,
            "origin_b_forbidden_hits": origin_b_forbidden,
            "origin_c_forbidden_hits": origin_c_forbidden,
            "total_forbidden_hits": total_forbidden,
            "eval_forbidden_denied": True,
            "origin_c_forbidden_denied": True,
            "scope_boundary_enforced": restricted_hits >= 1 and total_forbidden == 0,
        }

    steps["cross_origin_allow"] = _run_case(
        ui_h,
        "T08 cross-origin Origin B ALLOW & /forbidden scope boundary DENY",
        step_cross_origin_allow_and_scope,
        frame_name="t08_allow_b",
    )

    # 6. 面板弹出、隐藏副窗校验、真实 pw-dock-<id> 回嵌与关闭清理（全必选硬断言）
    def step_popout_and_cleanup() -> dict[str, Any]:
        popout_btn = ui_h.wait_for(
            "T08 panel-popout-tab button",
            5.0,
            lambda: ui_h.find(keys=("panel-popout-tab",))
            or ui_h.find(
                key_contains=("popout",),
                labels=("弹出独立窗口", "独立窗口打开", "弹出", "Pop out", "Open in separate window"),
            ),
        )
        ui_h.click(popout_btn)
        pop_win = ui_h.wait_for(
            "T08 browser popout window created",
            6.0,
            lambda: next((w for w in ui_h.cli.windows() if int(w["id"]) != ui_h.main_wid), None),
        )
        popout_hidden = not bool(pop_win.get("visible", True))
        if not popout_hidden:
            raise AssertionError(f"T08 browser popout window must stay hidden in E2E mode: {pop_win!r}")
        pwid = int(pop_win["id"])
        ui_h.snap("t08_browser_popout", wid=pwid)

        # 按 windows_panel.go:508 真实回嵌键 pw-dock-<id> 与本地化文案「收回主窗口」/「Dock to main window」触发回嵌。
        dock_btn = ui_h.wait_for(
            "T08 popout window pw-dock button",
            5.0,
            lambda: ui_h.find(wid=pwid, key_prefixes=("pw-dock-",))
            or ui_h.find(wid=pwid, labels=("收回主窗口", "Dock to main window"), contains=("收回", "Dock")),
        )
        # 触发回嵌按钮会立即销毁副窗，严禁再对已销毁的 pwid 调 idle；等待 pwid 退出 windows() 后在主窗 settle。
        ui_h.click(dock_btn, wid=pwid, settle_after=False)
        popout_closed = ui_h.wait_for(
            "T08 popout window destroyed after dock",
            6.0,
            lambda: all(int(w["id"]) != pwid for w in ui_h.cli.windows()),
        )
        ui_h.settle(ui_h.main_wid)

        # 关闭全部浏览器标签、面板标签并收起右侧面板，强制断言最终网页视口归零。
        for _ in range(8):
            close_tab = ui_h.find(key_contains=("-tab-close-",))
            if close_tab is None:
                break
            ui_h.click(close_tab)
        panel_close = ui_h.find(key_contains=("panel-tab-close-",))
        if panel_close is not None:
            ui_h.click(panel_close)
            ui_h.tick_animation(0.25)
        toggle = ui_h.find(keys=("panel-toggle",))
        if toggle is not None and ui_h.find(keys=("panel-tabs-scroll",)) is not None:
            ui_h.click(toggle)
            ui_h.tick_animation(0.35)
        ui_h.wait_for("T08 final webview count == 0", 6.0, lambda: ui_h.webview_count() == 0)
        final_wv = ui_h.webview_count()
        if final_wv != 0:
            raise AssertionError(f"T08 expected final_webview_count == 0 after cleanup, got {final_wv}")
        return {
            "popout_opened": True,
            "popout_stayed_hidden": popout_hidden,
            "dock_button_key": dock_btn.get("key"),
            "popout_closed_after_dock": bool(popout_closed),
            "final_webview_count": final_wv,
            "final_webview_zero": final_wv == 0,
        }

    steps["popout_and_cleanup"] = _run_case(ui_h, "T08 popout/dock & tab close cleanup", step_popout_and_cleanup, frame_name="t08_cleanup")

    return {
        "suite": "browser",
        "status": "PASS" if all(s["passed"] for s in steps.values()) else "FAIL",
        "observations": observations,
        "steps": steps,
    }


def _record_body_matches_user_marker(body: str, marker: str) -> bool:
    """按 internal/core/session/records.go 的扁平 records.body JSON 筛选顶层 role=user 且含目标标记的用户消息。"""
    if not body or not marker:
        return False
    try:
        doc = json.loads(body)
    except Exception:
        return False
    if not isinstance(doc, dict) or doc.get("role") != "user":
        return False
    display_text = doc.get("displayText")
    if isinstance(display_text, str) and marker in display_text:
        return True
    content = doc.get("content")
    if isinstance(content, str):
        return marker in content
    if isinstance(content, list):
        for part in content:
            if isinstance(part, dict) and part.get("type") == "text":
                txt = part.get("text")
                if isinstance(txt, str) and marker in txt:
                    return True
    return False


def _count_user_records_by_session(db_path: Path, marker: str) -> dict[str, int]:
    """经只读 SQLite 连接按 session_id 聚合顶层 role=user 且含指定发送标记的记录条数（排除模型回显）。"""
    if not db_path.is_file():
        return {}
    con = sqlite3.connect(f"file:{db_path}?mode=ro", uri=True)
    try:
        counts: dict[str, int] = {}
        for session_id, body in con.execute("SELECT session_id, body FROM records"):
            body_text = body.decode("utf-8", errors="replace") if isinstance(body, bytes) else str(body or "")
            if _record_body_matches_user_marker(body_text, marker):
                sid = str(session_id or "")
                counts[sid] = counts.get(sid, 0) + 1
        return counts
    finally:
        con.close()


def _compute_session_user_deltas(
    before: dict[str, int],
    after: dict[str, int],
    target_sid: str,
) -> tuple[int, int, dict[str, int]]:
    """计算目标会话与全部其他会话的用户消息增量（仅返回计数，不保留任何消息正文）。"""
    target_user_delta = after.get(target_sid, 0) - before.get(target_sid, 0)
    other_sids = {sid for sid in (set(before) | set(after)) if sid != target_sid}
    other_deltas = {sid: after.get(sid, 0) - before.get(sid, 0) for sid in other_sids}
    other_user_delta = sum(other_deltas.values())
    other_nonzero = {sid: delta for sid, delta in other_deltas.items() if delta != 0}
    return target_user_delta, other_user_delta, other_nonzero


def run_preview_suite(
    ui_h: UIHelper,
    fixtures: SyntheticFixtures,
    services: IsolatedTestServices,
    home_dir: Path,
) -> dict[str, Any]:
    """执行 T09 真实 Preview 闭环（工具卡激活 → 移入面板 → 真 window.plume.tweak 调参/DOM 更新/重置/发送进聊天流 → 弹出回嵌隔离 → 零网页残留）。"""
    steps: dict[str, Any] = {}
    observations: list[str] = []
    snap_file = home_dir / "plugins-data" / "plume.preview" / "sessions" / f"{fixtures.main_sid}.json"
    db_path = home_dir / "sessions" / "sessions.db"

    def _read_preview_state() -> dict[str, Any]:
        if not snap_file.is_file():
            return {}
        try:
            doc = json.loads(snap_file.read_text(encoding="utf-8"))
        except Exception:
            return {}
        for item in doc.get("snapshots") or []:
            if item.get("id") == fixtures.preview_snap_id:
                st = item.get("state")
                return st if isinstance(st, dict) else {}
        return {}

    def _count_session_records_matching(needle: str) -> int:
        if not db_path.is_file():
            return 0
        con = sqlite3.connect(f"file:{db_path}?mode=ro", uri=True)
        try:
            row = con.execute(
                "SELECT COUNT(*) FROM records WHERE session_id = ? AND body LIKE ?",
                (fixtures.main_sid, f"%{needle}%"),
            ).fetchone()
            return int(row[0]) if row else 0
        finally:
            con.close()

    def step_card_to_panel() -> dict[str, Any]:
        ui_h.go_home_and_select_session("E2E 27视图总控主会话")
        poster = ui_h.find_in_chat("V21 preview poster/activate area", key_contains=("-poster",))
        ui_h.click(poster)
        ui_h.tick_animation(0.30)
        blur_notice = ui_h.find(contains=("失焦", "暂停", "Paused", "unfocused"))
        if blur_notice is not None:
            observations.append(
                "In PLUME_E2E_HIDDEN=1 unfocused window, Preview correctly entered blur-paused state (PreviewWebPausedBlur)."
            )
        move_btn = ui_h.find_in_chat("V21 move-to-panel button", key_contains=("-move-panel",))
        ui_h.click(move_btn)
        ui_h.tick_animation(0.45)
        moved_notice = ui_h.wait_for("V21 moved-to-panel card notice", 6.0, lambda: ui_h.find(key_contains=("-moved",)))
        panel = ui_h.wait_for("V22 preview-panel mounted", 6.0, lambda: ui_h.find(key_contains=("preview-panel-",)))
        # 等待沙箱 WKWebView 完成加载并经真实 window.plume.tweak(schema, onChange) + window.plume.setState 回报就绪。
        ui_h.wait_for(
            "T09 preview live WebView registered window.plume.tweak",
            8.0,
            lambda: _read_preview_state().get("tweakReady") is True,
        )
        return {
            "blur_paused_observed_in_hidden_mode": blur_notice is not None,
            "card_marked_moved": moved_notice is not None,
            "panel_key": panel.get("key"),
            "plume_tweak_registered": True,
        }

    steps["card_to_panel"] = _run_case(ui_h, "T09 preview card activate, handoff & plume.tweak ready", step_card_to_panel, frame_name="t09_handoff")

    def step_tweak_reset_send() -> dict[str, Any]:
        tweak_btn = ui_h.wait_for(
            "V22 preview panel tweak toggle",
            5.0,
            lambda: next(
                (
                    n
                    for n in ui_h.nodes()
                    if str(n.get("key") or "").startswith("preview-panel-")
                    and str(n.get("key") or "").endswith("-tweak")
                ),
                None,
            ),
        )
        ui_h.click(tweak_btn)
        ui_h.tick_animation(0.30)

        state_before = _read_preview_state()
        apply_before = int(state_before.get("tweakApplyCount") or 0)

        # 1. 切换开关与编辑文本控件（匹配真实 -tc-*-sw 与 -tc-*-in 键），验证页面真实收到 window.__plumeApplyTweaks 并更新 #badge DOM。
        sw = ui_h.wait_for("V22 preview tweak switch", 5.0, lambda: ui_h.find(role="switch", key_contains=("-tc-",)))
        ui_h.click(sw)
        tf = ui_h.wait_for("V22 preview tweak textField", 5.0, lambda: ui_h.find(role="textField", key_contains=("-tc-",)))
        ui_h.set_text(tf, "tweaked-by-e2e")

        tweaked_state = ui_h.wait_for(
            "T09 live preview DOM updated off 'Label: initial' via window.plume.tweak callback",
            8.0,
            lambda: (
                st
                if (st := _read_preview_state())
                and int(st.get("tweakApplyCount") or 0) > apply_before
                and "Label: tweaked-by-e2e" in str(st.get("renderedBadge") or "")
                and st.get("highlight") is False
                else None
            ),
        )
        apply_after_tweak = int(tweaked_state.get("tweakApplyCount") or 0)
        badge_after_tweak = str(tweaked_state.get("renderedBadge") or "")

        # 2. 点击「重置参数」并强制断言页面真实恢复初值（Label: initial / Highlight: true）。
        reset_btn = ui_h.wait_for(
            "T09 preview tweak reset button (enabled)",
            5.0,
            lambda: (
                b
                if (b := (ui_h.find(key_contains=("-tweak-reset",)) or ui_h.find(labels=("重置", "Reset")))) is not None
                and "disabled" not in (b.get("states") or [])
                else None
            ),
        )
        ui_h.click(reset_btn)
        reset_state = ui_h.wait_for(
            "T09 live preview DOM reverted to initial values after Reset",
            8.0,
            lambda: (
                st
                if (st := _read_preview_state())
                and int(st.get("tweakApplyCount") or 0) > apply_after_tweak
                and "Label: initial" in str(st.get("renderedBadge") or "")
                and st.get("highlight") is True
                else None
            ),
        )
        badge_after_reset = str(reset_state.get("renderedBadge") or "")

        # 3. 再次改参并点击「发送修改」，强制断言改参消息真正进入聊天流并送达本地 Mock LLM / SQLite 会话记录。
        send_marker = "sent-to-chat-e2e"
        tf_again = ui_h.wait_for("V22 preview tweak textField (re-edit)", 5.0, lambda: ui_h.find(role="textField", key_contains=("-tc-",)))
        ui_h.set_text(tf_again, send_marker)
        ui_h.wait_for(
            "T09 live preview DOM updated to sent-to-chat-e2e before Send",
            8.0,
            lambda: f"Label: {send_marker}" in str(_read_preview_state().get("renderedBadge") or ""),
        )
        llm_before = len(services.audit.events("llm_mock"))
        user_counts_before = _count_user_records_by_session(db_path, send_marker)
        send_btn = ui_h.wait_for(
            "T09 preview tweak send button (enabled)",
            5.0,
            lambda: (
                b
                if (
                    b := (
                        ui_h.find(key_contains=("-tweak-send",))
                        or ui_h.find(labels=("发送修改", "Send changes", "发送改动"))
                    )
                )
                is not None
                and "disabled" not in (b.get("states") or [])
                else None
            ),
        )
        ui_h.click(send_btn)

        sent_llm_event = ui_h.wait_for(
            "T09 tweak send message delivered to chat stream / Mock LLM",
            10.0,
            lambda: next(
                (
                    ev
                    for ev in services.audit.events("llm_mock")[llm_before:]
                    if ev.get("method") == "POST"
                    and (
                        send_marker in str(ev.get("trigger") or "")
                        or fixtures.preview_snap_id in str(ev.get("trigger") or "")
                    )
                ),
                None,
            ),
        )
        ui_h.wait_agent_idle()
        db_hits = ui_h.wait_for(
            "T09 tweak send message persisted in sessions.db chat records",
            6.0,
            lambda: cnt if (cnt := _count_session_records_matching(send_marker)) >= 1 else None,
        )
        # V016：按 session_id 聚合顶层 role=user 且含发送标记的记录增量，并短暂静置复查确保无重复写入。
        user_counts_after = _count_user_records_by_session(db_path, send_marker)
        ui_h.tick_animation(0.25)
        ui_h.wait_agent_idle()
        user_counts_settled = _count_user_records_by_session(db_path, send_marker)
        if user_counts_settled != user_counts_after:
            raise AssertionError(
                f"T09 tweak send user record counts changed after idle settle: "
                f"after={user_counts_after!r}, settled={user_counts_settled!r}"
            )
        target_user_delta, other_user_delta, other_nonzero = _compute_session_user_deltas(
            user_counts_before,
            user_counts_settled,
            fixtures.main_sid,
        )
        if target_user_delta != 1 or other_user_delta != 0 or other_nonzero:
            raise AssertionError(
                f"T09 tweak send per-session user record delta mismatch: "
                f"target_user_delta={target_user_delta} (expected 1), "
                f"other_user_delta={other_user_delta} (expected 0), "
                f"other_nonzero_deltas={other_nonzero!r}"
            )
        return {
            "tweak_switch_found": True,
            "tweak_text_found": True,
            "badge_after_tweak": badge_after_tweak,
            "badge_changed_off_initial": "Label: tweaked-by-e2e" in badge_after_tweak and "Label: initial" not in badge_after_tweak,
            "badge_after_reset": badge_after_reset,
            "reset_restored_initial": "Label: initial" in badge_after_reset,
            "tweak_apply_count": int(reset_state.get("tweakApplyCount") or 0),
            "send_delivered_to_llm": sent_llm_event is not None,
            "send_trigger_excerpt": str((sent_llm_event or {}).get("trigger") or "")[:120],
            "send_persisted_in_chat_db": db_hits >= 1,
            "target_user_delta": target_user_delta,
            "other_user_delta": other_user_delta,
        }

    steps["tweak_reset_send"] = _run_case(
        ui_h,
        "T09 real window.plume.tweak DOM update, reset & send to chat",
        step_tweak_reset_send,
        frame_name="t09_tweaks",
    )

    def step_popout_return_zero_webview() -> dict[str, Any]:
        # 1. 验证 Preview 面板弹出独立隐藏副窗与真实 pw-dock-<id> 回嵌（移窗 MountSeq 隔离）。
        popout_btn = ui_h.wait_for(
            "T09 preview panel-popout-tab button",
            5.0,
            lambda: ui_h.find(keys=("panel-popout-tab",))
            or ui_h.find(key_contains=("popout",), labels=("弹出独立窗口", "弹出", "Pop out")),
        )
        ui_h.click(popout_btn)
        pop_win = ui_h.wait_for(
            "T09 preview popout window created",
            6.0,
            lambda: next((w for w in ui_h.cli.windows() if int(w["id"]) != ui_h.main_wid), None),
        )
        popout_hidden = not bool(pop_win.get("visible", True))
        if not popout_hidden:
            raise AssertionError(f"T09 preview popout window must stay hidden in E2E mode: {pop_win!r}")
        pwid = int(pop_win["id"])
        ui_h.snap("t09_preview_popout", wid=pwid)

        dock_btn = ui_h.wait_for(
            "T09 preview popout pw-dock button",
            5.0,
            lambda: ui_h.find(wid=pwid, key_prefixes=("pw-dock-",))
            or ui_h.find(wid=pwid, labels=("收回主窗口", "Dock to main window"), contains=("收回", "Dock")),
        )
        ui_h.click(dock_btn, wid=pwid, settle_after=False)
        popout_closed = ui_h.wait_for(
            "T09 preview popout destroyed after dock",
            6.0,
            lambda: all(int(w["id"]) != pwid for w in ui_h.cli.windows()),
        )
        ui_h.settle(ui_h.main_wid)

        # 2. 返回对话流并切到原生业务页（定时任务），强制断言网页视口实例严格归零。
        ret_btn = ui_h.wait_for(
            "T09 preview panel return-to-chat button",
            6.0,
            lambda: next(
                (
                    n
                    for n in ui_h.nodes()
                    if str(n.get("key") or "").startswith("preview-panel-")
                    and str(n.get("key") or "").endswith("-return")
                ),
                None,
            )
            or ui_h.find(key_contains=("-return",), labels=("返回对话流", "Return to chat")),
        )
        ui_h.click(ret_btn)
        ui_h.tick_animation(0.30)
        panel_close = ui_h.find(key_contains=("panel-tab-close-",))
        if panel_close is not None:
            ui_h.click(panel_close)
            ui_h.tick_animation(0.25)
        toggle = ui_h.find(keys=("panel-toggle",))
        if toggle is not None and ui_h.find(keys=("panel-tabs-scroll",)) is not None:
            ui_h.click(toggle)
            ui_h.tick_animation(0.35)

        ui_h.open_rail_page(("定时任务", "Scheduled"), slot_key_contains="plume.scheduled")
        ui_h.wait_for(
            "scheduled-page zero webview check",
            5.0,
            lambda: ui_h.find(keys=("scheduled-page-header", "scheduled-new-task-btn")),
        )
        ui_h.wait_for("T09 native business page webview count == 0", 5.0, lambda: ui_h.webview_count() == 0)
        wv_on_native = ui_h.webview_count()
        if wv_on_native != 0:
            raise AssertionError(f"native business page had {wv_on_native} live webView instances")
        return {
            "popout_opened_hidden": popout_hidden,
            "popout_closed_after_dock": bool(popout_closed),
            "returned_to_chat": True,
            "native_page_webview_count": wv_on_native,
            "native_page_webview_zero": wv_on_native == 0,
        }

    steps["return_and_zero_webview"] = _run_case(
        ui_h,
        "T09 popout/dock isolation, return to chat & 0 webviews on native view",
        step_popout_return_zero_webview,
        frame_name="t09_zero_wv",
        expect_zero_webview=True,
    )

    return {
        "suite": "preview",
        "status": "PASS" if all(s["passed"] for s in steps.values()) else "FAIL",
        "observations": observations,
        "steps": steps,
    }


# ---------------------------------------------------------------------------
# 6. 报告与 Markdown 摘要输出
# ---------------------------------------------------------------------------


def render_summary_md(report: dict[str, Any]) -> str:
    lines: list[str] = [
        "# Plume Builtin Native Views E2E Report (T07–T09)",
        "",
        f"- Overall status: **{report.get('status')}**",
        f"- Requested suite: `{report.get('suite')}`",
        f"- Captured verified PNG frames: **{len(report.get('frames') or [])}**",
        f"- Hidden zero-interference mode: `{report.get('hidden')}`",
        "",
    ]
    suites = report.get("suites") or {}
    if "views" in suites:
        vs = suites["views"]
        lines.append(f"## Views Suite ({vs.get('passed')}/{vs.get('expected_entries')} PASS)")
        lines.append("")
        lines.append("| ID | Plugin | Slot / SlotID | Status | Pos | Neg | Non-Web WebView=0 |")
        lines.append("|---|---|---|---|---|---|---|")
        for e in vs.get("entries") or []:
            pos_ok = "PASS" if (e.get("positive") or {}).get("passed") else "FAIL"
            neg_ok = "PASS" if (e.get("negative") or {}).get("passed") else "FAIL"
            wv_zero = "N/A (web)" if e.get("web_slot") else ("YES" if e.get("non_web_webview_zero") else "NO")
            lines.append(
                f"| {e['id']} | `{e['plugin_id']}` | `{e['slot']} / {e['slot_id']}` | **{e['status']}** | {pos_ok} | {neg_ok} | {wv_zero} |"
            )
        lines.append("")
    if "matrix" in suites:
        ms = suites["matrix"]
        lines.append(f"## Matrix Suite — T07 ({ms.get('status')})")
        lines.append("")
        for k, v in (ms.get("checks") or {}).items():
            lines.append(f"- `{k}`: **{'PASS' if v.get('passed') else 'FAIL'}**")
        t07m = ms.get("T07_M_manual_ime_signoff") or {}
        lines.append(f"- `T07-M` (foreground real IME candidate window): **{t07m.get('status')}** — {t07m.get('reason')}")
        lines.append("")
    if "browser" in suites:
        bs = suites["browser"]
        lines.append(f"## Browser Suite — T08 ({bs.get('status')})")
        lines.append("")
        for k, v in (bs.get("steps") or {}).items():
            lines.append(f"- `{k}`: **{'PASS' if v.get('passed') else 'FAIL'}**")
        for obs in bs.get("observations") or []:
            lines.append(f"- Observation: {obs}")
        lines.append("")
    if "preview" in suites:
        ps = suites["preview"]
        lines.append(f"## Preview Suite — T09 ({ps.get('status')})")
        lines.append("")
        for k, v in (ps.get("steps") or {}).items():
            lines.append(f"- `{k}`: **{'PASS' if v.get('passed') else 'FAIL'}**")
        for obs in ps.get("observations") or []:
            lines.append(f"- Observation: {obs}")
        lines.append("")
    return "\n".join(lines)


def parse_args(argv: Optional[list[str]] = None) -> argparse.Namespace:
    ap = argparse.ArgumentParser(
        description="Plume 27 个内置原生视图与真实双来源浏览器/预览零干扰后台 E2E 验收脚本（T07–T09）"
    )
    ap.add_argument(
        "--suite",
        choices=("all", "views", "browser", "preview", "matrix"),
        default="all",
        help="要运行的验收套件（默认 all）",
    )
    ap.add_argument(
        "--out",
        default="/tmp/plume-e2e-builtin-views",
        help="证据输出目录（输出 report.json、server_audit.json、summary.md 与 *.png）",
    )
    ap.add_argument(
        "--binary",
        default=None,
        help="可选：复用已构建的 -tags=e2e 二进制（未传时自动在临时目录构建一次并跨 suite 复用）",
    )
    ap.add_argument(
        "--keep-tmp",
        action="store_true",
        help="保留临时隔离工作区与 PLUME_MYGO_HOME 便于排障",
    )
    ap.add_argument(
        "--probe-only",
        action="store_true",
        help="仅做隔离夹具构建与首帧探活（不跑完整多套件回归，用于并行期轻量验证）",
    )
    return ap.parse_args(argv)


def main(argv: Optional[list[str]] = None) -> int:
    args = parse_args(argv)
    out_dir = Path(args.out).resolve()
    out_dir.mkdir(parents=True, exist_ok=True)
    tmp_root = Path(tempfile.mkdtemp(prefix="pe2e-views-", dir="/tmp"))
    bin_dir = tmp_root / "bin"
    home_dir = tmp_root / "home"

    audit = ServerAuditLog()
    services = IsolatedTestServices(audit)
    report: dict[str, Any] = {
        "suite": "probe" if args.probe_only else args.suite,
        "hidden": True,
        "out_dir": str(out_dir),
        "catalog_count": len(BUILTIN_VIEW_CATALOG),
        "suites": {},
        "frames": [],
        "status": "FAIL",
    }

    try:
        services.start()
        if args.binary:
            exe = Path(args.binary).resolve()
            if not exe.is_file():
                raise FileNotFoundError(f"--binary not found: {exe}")
        else:
            exe = build_temp_e2e_binary(REPO_ROOT, bin_dir)

        fixtures = seed_isolated_environment(home_dir, tmp_root, services, exe)
        report["endpoints"] = {
            "origin_a": services.origin_a,
            "origin_b": services.origin_b,
            "origin_c": services.origin_c,
            "pr_mock": services.pr_base_url,
            "llm_mock": services.llm_base_url,
            "ssh_mock_port": services.ssh_mock_port,
        }

        with BackgroundPlumeSession(
            REPO_ROOT,
            binary=exe,
            home_dir=home_dir,
            hidden=True,
            keep_tmp=args.keep_tmp,
        ) as sess:
            assert sess.client is not None
            wins = sess.client.windows()
            if not wins:
                raise AssertionError("no Plume window reported by automation")
            if wins[0].get("visible", True):
                raise AssertionError(f"main window must stay hidden in E2E mode: {wins[0]}")
            ui_h = UIHelper(sess.client, sess.window_id, out_dir)
            initial_frame = ui_h.snap("000_boot_initial")
            report["boot_probe"] = {
                "window_id": sess.window_id,
                "visible": wins[0].get("visible"),
                "node_count": len(ui_h.nodes()),
                "webview_count": ui_h.webview_count(),
                "frame": initial_frame,
            }

            if args.probe_only:
                report["status"] = "PASS"
            else:
                want = ("views", "matrix", "browser", "preview") if args.suite == "all" else (args.suite,)
                if "views" in want:
                    report["suites"]["views"] = run_views_suite(ui_h, fixtures, services, home_dir)
                if "matrix" in want:
                    report["suites"]["matrix"] = run_matrix_suite(ui_h, home_dir)
                if "browser" in want:
                    report["suites"]["browser"] = run_browser_suite(ui_h, services)
                if "preview" in want:
                    report["suites"]["preview"] = run_preview_suite(ui_h, fixtures, services, home_dir)
                report["status"] = (
                    "PASS"
                    if all(s.get("status") == "PASS" for s in report["suites"].values())
                    else "FAIL"
                )
            report["frames"] = ui_h.frames
    finally:
        services.stop()
        (out_dir / "server_audit.json").write_text(
            json.dumps({"events": audit.events()}, ensure_ascii=False, indent=2),
            encoding="utf-8",
        )
        (out_dir / "report.json").write_text(
            json.dumps(report, ensure_ascii=False, indent=2),
            encoding="utf-8",
        )
        (out_dir / "summary.md").write_text(render_summary_md(report), encoding="utf-8")
        if not args.keep_tmp:
            shutil.rmtree(tmp_root, ignore_errors=True)

    print(
        f"[{report['status']}] suite={report['suite']} frames={len(report['frames'])} out={out_dir}",
        flush=True,
    )
    return 0 if report["status"] == "PASS" else 1


if __name__ == "__main__":
    sys.exit(main())
