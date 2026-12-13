#!/usr/bin/env python3
"""Plume 静态资源与包内图标 100% 无损瘦身工具。

职责范围：
1. 像素级 100% 无损重编码仓库 PNG 资产（resources/icon.png、internal/infra/assets/**/*.png）：
   - 剥离不影响渲染的编辑器冗余块（eXIf / iTXt / tEXt / zTXt / pHYs / tIME 等）；
   - 自动尝试无损色彩类型降维（全不透明 RGBA -> RGB、纯灰度 -> Gray/GrayAlpha、<=256 色 -> PLTE+tRNS）；
   - 遍历多种 PNG 扫描线滤波器与 zlib level=9 压缩策略（若本机已安装 oxipng 则同步竞选更优输出）；
   - 写回前强制将候选 PNG 完整解码回 8-bit RGBA 字节流，逐字节断言与原图像素 100% 一致，再原子替换。
2. 无损精简厂商 SVG（internal/infra/assets/brands/*.svg）：
   - 移除 XML 注释与标签间冗余空白，严格保留 <svg 起始与 </svg> 结尾。
3. 同步生成确定性 Gzip 模型目录（internal/core/llm/catalog/catalogdata/model-catalog.json.gz）：
   - 使用 gzip level=9 且固定 mtime=0 生成可复现归档，并回读断言解压字节与 model-catalog.json 完全相等。
4. 构建后处理支持（--bundle-resources <Contents/Resources>）：
   - 对 macOS AppIcon.icns 内部嵌套的各分辨率 PNG 子块执行像素级无损重编码并原子重组 icns 容器。
"""

from __future__ import annotations

import argparse
from concurrent.futures import ProcessPoolExecutor, ThreadPoolExecutor
import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import zlib

if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")

PNG_SIG = b"\x89PNG\r\n\x1a\n"
ICNS_MAGIC = b"icns"


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def atomic_write(target: Path, data: bytes) -> None:
    st_mode = target.stat().st_mode if target.exists() else 0o644
    fd, tmp_name = tempfile.mkstemp(prefix=f".{target.name}.", dir=str(target.parent))
    tmp_path = Path(tmp_name)
    try:
        with os.fdopen(fd, "wb") as f:
            f.write(data)
            f.flush()
            os.fsync(f.fileno())
        os.chmod(tmp_path, st_mode & 0o777)
        os.replace(tmp_path, target)
    except Exception:
        tmp_path.unlink(missing_ok=True)
        raise


def _paeth(a: int, b: int, c: int) -> int:
    p = a + b - c
    pa = abs(p - a)
    pb = abs(p - b)
    pc = abs(p - c)
    if pa <= pb and pa <= pc:
        return a
    if pb <= pc:
        return b
    return c


def decode_png_to_rgba(data: bytes) -> tuple[int, int, bytes] | None:
    """将标准 8-bit 非隔行 PNG 解码为规范 (width, height, rgba_bytes)；不支持的特殊位深返回 None。"""
    if len(data) < 33 or data[:8] != PNG_SIG:
        return None
    pos = 8
    ihdr = None
    plte = None
    trns = None
    idat = bytearray()
    saw_iend = False
    while pos + 8 <= len(data):
        ln, ctype = struct.unpack(">I4s", data[pos : pos + 8])
        end = pos + 8 + ln
        if end + 4 > len(data):
            return None
        cdata = data[pos + 8 : end]
        want_crc = struct.unpack(">I", data[end : end + 4])[0]
        if (zlib.crc32(ctype + cdata) & 0xFFFFFFFF) != want_crc:
            return None
        pos = end + 4
        if ctype == b"IHDR":
            if len(cdata) != 13:
                return None
            ihdr = struct.unpack(">IIBBBBB", cdata)
        elif ctype == b"PLTE":
            plte = cdata
        elif ctype == b"tRNS":
            trns = cdata
        elif ctype == b"IDAT":
            idat.extend(cdata)
        elif ctype == b"IEND":
            saw_iend = True
            break
    if ihdr is None or not saw_iend or not idat:
        return None
    w, h, bit_depth, color_type, comp, filt, interlace = ihdr
    if w <= 0 or h <= 0 or bit_depth != 8 or comp != 0 or filt != 0 or interlace != 0:
        return None
    bpp_map = {0: 1, 2: 3, 3: 1, 4: 2, 6: 4}
    if color_type not in bpp_map:
        return None
    if color_type == 3 and (plte is None or len(plte) == 0 or len(plte) % 3 != 0):
        return None

    bpp = bpp_map[color_type]
    stride = w * bpp
    try:
        raw = zlib.decompress(bytes(idat))
    except zlib.error:
        return None
    if len(raw) != h * (1 + stride):
        return None

    recon = bytearray(h * stride)
    for y in range(h):
        row_start = y * (1 + stride)
        ft = raw[row_start]
        src_off = row_start + 1
        dst_off = y * stride
        prev_off = (y - 1) * stride
        if ft == 0:
            recon[dst_off : dst_off + stride] = raw[src_off : src_off + stride]
        elif ft == 1:
            for i in range(stride):
                a = recon[dst_off + i - bpp] if i >= bpp else 0
                recon[dst_off + i] = (raw[src_off + i] + a) & 0xFF
        elif ft == 2:
            if y == 0:
                recon[dst_off : dst_off + stride] = raw[src_off : src_off + stride]
            else:
                for i in range(stride):
                    recon[dst_off + i] = (raw[src_off + i] + recon[prev_off + i]) & 0xFF
        elif ft == 3:
            for i in range(stride):
                a = recon[dst_off + i - bpp] if i >= bpp else 0
                b = recon[prev_off + i] if y > 0 else 0
                recon[dst_off + i] = (raw[src_off + i] + ((a + b) >> 1)) & 0xFF
        elif ft == 4:
            for i in range(stride):
                a = recon[dst_off + i - bpp] if i >= bpp else 0
                b = recon[prev_off + i] if y > 0 else 0
                c = recon[prev_off + i - bpp] if (y > 0 and i >= bpp) else 0
                recon[dst_off + i] = (raw[src_off + i] + _paeth(a, b, c)) & 0xFF
        else:
            return None

    px_count = w * h
    rgba = bytearray(px_count * 4)
    if color_type == 6:
        rgba[:] = recon
    elif color_type == 2:
        rgba[0::4] = recon[0::3]
        rgba[1::4] = recon[1::3]
        rgba[2::4] = recon[2::3]
        rgba[3::4] = b"\xff" * px_count
    elif color_type == 0:
        rgba[0::4] = recon
        rgba[1::4] = recon
        rgba[2::4] = recon
        rgba[3::4] = b"\xff" * px_count
    elif color_type == 4:
        g = recon[0::2]
        al = recon[1::2]
        rgba[0::4] = g
        rgba[1::4] = g
        rgba[2::4] = g
        rgba[3::4] = al
    elif color_type == 3:
        assert plte is not None
        n_pal = len(plte) // 3
        pal_r = plte[0::3]
        pal_g = plte[1::3]
        pal_b = plte[2::3]
        pal_a = [trns[i] if (trns and i < len(trns)) else 255 for i in range(n_pal)]
        for idx in range(px_count):
            pi = recon[idx]
            if pi >= n_pal:
                return None
            base = idx * 4
            rgba[base] = pal_r[pi]
            rgba[base + 1] = pal_g[pi]
            rgba[base + 2] = pal_b[pi]
            rgba[base + 3] = pal_a[pi]
    return w, h, bytes(rgba)


def _make_png_chunk(ctype: bytes, payload: bytes) -> bytes:
    crc = zlib.crc32(ctype + payload) & 0xFFFFFFFF
    return struct.pack(">I4s", len(payload), ctype) + payload + struct.pack(">I", crc)


def _filter_row_single(row: bytes, prev: bytes, bpp: int, ft: int) -> bytearray:
    stride = len(row)
    buf = bytearray(stride)
    if ft == 0:
        buf[:] = row
    elif ft == 1:
        buf[:bpp] = row[:bpp]
        for i in range(bpp, stride):
            buf[i] = (row[i] - row[i - bpp]) & 0xFF
    elif ft == 2:
        for i in range(stride):
            buf[i] = (row[i] - prev[i]) & 0xFF
    elif ft == 3:
        for i in range(stride):
            a = row[i - bpp] if i >= bpp else 0
            buf[i] = (row[i] - ((a + prev[i]) >> 1)) & 0xFF
    elif ft == 4:
        for i in range(stride):
            a = row[i - bpp] if i >= bpp else 0
            c = prev[i - bpp] if i >= bpp else 0
            buf[i] = (row[i] - _paeth(a, prev[i], c)) & 0xFF
    return buf


def _build_filtered_streams(raw_pixels: bytes, w: int, h: int, bpp: int, allow_filters: bool) -> list[bytes]:
    stride = w * bpp
    if not allow_filters:
        out0 = bytearray(h * (1 + stride))
        for y in range(h):
            off = y * (1 + stride)
            out0[off] = 0
            out0[off + 1 : off + 1 + stride] = raw_pixels[y * stride : (y + 1) * stride]
        return [bytes(out0)]

    fixed_outs = {ft: bytearray(h * (1 + stride)) for ft in (0, 1, 2, 4)}
    minsum_out = bytearray(h * (1 + stride))
    zero_prev = bytes(stride)

    for y in range(h):
        row = raw_pixels[y * stride : (y + 1) * stride]
        prev = raw_pixels[(y - 1) * stride : y * stride] if y > 0 else zero_prev
        off = y * (1 + stride)

        best_ft = 0
        best_buf = None
        best_score = None
        for ft in (0, 1, 2, 3, 4):
            buf = _filter_row_single(row, prev, bpp, ft)
            if ft in fixed_outs:
                dst = fixed_outs[ft]
                dst[off] = ft
                dst[off + 1 : off + 1 + stride] = buf
            score = sum(v if v < 128 else 256 - v for v in buf)
            if best_score is None or score < best_score:
                best_score = score
                best_ft = ft
                best_buf = buf

        assert best_buf is not None
        minsum_out[off] = best_ft
        minsum_out[off + 1 : off + 1 + stride] = best_buf

    return [bytes(fixed_outs[0]), bytes(fixed_outs[1]), bytes(fixed_outs[2]), bytes(fixed_outs[4]), bytes(minsum_out)]


def optimize_png_bytes(orig: bytes, oxipng_bin: str | None = None) -> bytes:
    """对单张 PNG 字节流执行 100% 像素级无损重编码；若无法缩减则原样返回。"""
    dec = decode_png_to_rgba(orig)
    if dec is None:
        return orig
    w, h, rgba = dec
    best = orig
    px_count = w * h

    alphas = rgba[3::4]
    all_opaque = alphas == (b"\xff" * px_count)
    r_ch = rgba[0::4]
    g_ch = rgba[1::4]
    b_ch = rgba[2::4]
    all_gray = (r_ch == g_ch) and (r_ch == b_ch)

    reps: list[tuple[int, int, bytes, bytes]] = []
    if all_gray and all_opaque:
        reps.append((0, 1, r_ch, b""))
    elif all_gray:
        ga = bytearray(px_count * 2)
        ga[0::2] = r_ch
        ga[1::2] = alphas
        reps.append((4, 2, bytes(ga), b""))

    if all_opaque:
        rgb = bytearray(px_count * 3)
        rgb[0::3] = r_ch
        rgb[1::3] = g_ch
        rgb[2::3] = b_ch
        reps.append((2, 3, bytes(rgb), b""))
    else:
        reps.append((6, 4, rgba, b""))

    if px_count <= 512 * 512:
        uniq: dict[bytes, int] = {}
        can_pal = True
        for i in range(0, len(rgba), 4):
            c = rgba[i : i + 4]
            if c not in uniq:
                if len(uniq) >= 256:
                    can_pal = False
                    break
                uniq[c] = 1
        if can_pal and uniq:
            colors = sorted(uniq.keys(), key=lambda c: (c[3] == 255, c[3], c[0], c[1], c[2]))
            cmap = {c: idx for idx, c in enumerate(colors)}
            plte = b"".join(c[:3] for c in colors)
            trns_vals = [c[3] for c in colors]
            while trns_vals and trns_vals[-1] == 255:
                trns_vals.pop()
            extra = _make_png_chunk(b"PLTE", plte)
            if trns_vals:
                extra += _make_png_chunk(b"tRNS", bytes(trns_vals))
            idx_px = bytes(cmap[rgba[i : i + 4]] for i in range(0, len(rgba), 4))
            reps.append((3, 1, idx_px, extra))

    iend = _make_png_chunk(b"IEND", b"")
    strategies = (zlib.Z_DEFAULT_STRATEGY, zlib.Z_FILTERED, zlib.Z_RLE)
    for ctype, bpp, px, extra in reps:
        ihdr = _make_png_chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, ctype, 0, 0, 0))
        streams = _build_filtered_streams(px, w, h, bpp, allow_filters=(ctype != 3))
        for fbytes in streams:
            for st in strategies:
                co = zlib.compressobj(9, zlib.DEFLATED, 15, 9, st)
                z = co.compress(fbytes) + co.flush()
                cand = PNG_SIG + ihdr + extra + _make_png_chunk(b"IDAT", z) + iend
                if len(cand) < len(best):
                    best = cand

    if oxipng_bin:
        with tempfile.NamedTemporaryFile(suffix=".png", delete=False) as tf:
            tf.write(best)
            tmp_p = Path(tf.name)
        try:
            subprocess.run(
                [oxipng_bin, "-o", "4", "--strip", "all", "-q", str(tmp_p)],
                check=False,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
            oxi_bytes = tmp_p.read_bytes()
            if len(oxi_bytes) < len(best) and decode_png_to_rgba(oxi_bytes) == (w, h, rgba):
                best = oxi_bytes
        finally:
            tmp_p.unlink(missing_ok=True)

    if best is not orig:
        verify = decode_png_to_rgba(best)
        if verify != (w, h, rgba):
            raise RuntimeError("PNG 无损校验失败：重编码后 RGBA 像素与原图不一致")
    return best


def optimize_icns_bytes(orig: bytes, oxipng_bin: str | None = None) -> bytes:
    """无损重编码 macOS .icns 容器内所有 PNG 子块并保持非 PNG 块原样。"""
    if len(orig) < 16 or orig[:4] != ICNS_MAGIC:
        return orig
    total_len = struct.unpack(">I", orig[4:8])[0]
    if total_len != len(orig):
        return orig

    pos = 8
    chunks: list[tuple[bytes, bytes]] = []
    changed = False
    while pos + 8 <= len(orig):
        ctype, clen = struct.unpack(">4sI", orig[pos : pos + 8])
        if clen < 8 or pos + clen > len(orig):
            return orig
        payload = orig[pos + 8 : pos + clen]
        pos += clen
        if ctype == b"TOC ":
            # 若存在旧目录偏移表且后续块长度变化，剔除可选 TOC 块以防偏移失配。
            continue
        if payload.startswith(PNG_SIG):
            opt_png = optimize_png_bytes(payload, oxipng_bin=oxipng_bin)
            if len(opt_png) < len(payload):
                payload = opt_png
                changed = True
        chunks.append((ctype, payload))

    if pos != len(orig) or not changed:
        return orig

    body = bytearray()
    for ctype, payload in chunks:
        body.extend(struct.pack(">4sI", ctype, 8 + len(payload)))
        body.extend(payload)
    rebuilt = ICNS_MAGIC + struct.pack(">I", 8 + len(body)) + bytes(body)
    return rebuilt if len(rebuilt) < len(orig) else orig


_RE_SVG_COMMENT = re.compile(r"<!--.*?-->", re.DOTALL)
_RE_SVG_PROLOG = re.compile(r"^\s*<\?xml[^>]*\?>\s*", re.IGNORECASE)
_RE_SVG_INTERTAG_WS = re.compile(r">\s+<")
_RE_SVG_MULTI_WS = re.compile(r"[ \t\r\n]{2,}")


def optimize_svg_bytes(orig: bytes) -> bytes:
    """无损清理 SVG 注释与标签间空白，严格保持 <svg 前缀与 </svg> 后缀。"""
    try:
        text = orig.decode("utf-8")
    except UnicodeDecodeError:
        return orig
    cleaned = _RE_SVG_PROLOG.sub("", text)
    cleaned = _RE_SVG_COMMENT.sub("", cleaned)
    cleaned = _RE_SVG_INTERTAG_WS.sub("><", cleaned)
    cleaned = _RE_SVG_MULTI_WS.sub(" ", cleaned).strip()
    if not cleaned.startswith("<svg") or not cleaned.endswith("</svg>"):
        return orig
    out = cleaned.encode("utf-8")
    return out if len(out) < len(orig) else orig


def deterministic_gzip_bytes(raw: bytes) -> bytes:
    """生成 mtime=0 的确定性最高压缩率 Gzip 字节流并回读校验。"""
    gz = gzip.compress(raw, compresslevel=9, mtime=0)
    if gzip.decompress(gz) != raw:
        raise RuntimeError("Gzip 无损回读校验失败")
    return gz


def _worker_optimize_file(task: tuple[str, str, str | None]) -> tuple[str, int, int, bytes | None]:
    kind, path_str, oxipng_bin = task
    raw = Path(path_str).read_bytes()
    if kind == "png":
        opt = optimize_png_bytes(raw, oxipng_bin=oxipng_bin)
    elif kind == "svg":
        opt = optimize_svg_bytes(raw)
    elif kind == "icns":
        opt = optimize_icns_bytes(raw, oxipng_bin=oxipng_bin)
    else:
        return path_str, len(raw), len(raw), None
    if len(opt) < len(raw):
        return path_str, len(raw), len(opt), opt
    return path_str, len(raw), len(raw), None


def load_cache(cache_path: Path) -> dict[str, str]:
    if not cache_path.is_file():
        return {}
    try:
        obj = json.loads(cache_path.read_text(encoding="utf-8"))
        if isinstance(obj, dict):
            return {str(k): str(v) for k, v in obj.items()}
    except Exception:
        pass
    return {}


def save_cache(cache_path: Path, mapping: dict[str, str]) -> None:
    cache_path.parent.mkdir(parents=True, exist_ok=True)
    atomic_write(cache_path, (json.dumps(mapping, indent=2, sort_keys=True) + "\n").encode("utf-8"))


def _run_parallel_tasks(
    tasks: list[tuple[str, str, str | None]],
    max_workers: int,
) -> list[tuple[str, int, int, bytes | None]]:
    if len(tasks) <= 1 or max_workers <= 1:
        return [_worker_optimize_file(t) for t in tasks]
    try:
        with ProcessPoolExecutor(max_workers=max_workers) as pool:
            return list(pool.map(_worker_optimize_file, tasks))
    except (PermissionError, OSError):
        # 受限沙箱禁用 POSIX SemLock 时，自动降级为线程池（zlib 释放 GIL 仍可并发压缩）。
        with ThreadPoolExecutor(max_workers=max_workers) as pool:
            return list(pool.map(_worker_optimize_file, tasks))


def optimize_repo_assets(repo_root: Path, check_only: bool = False) -> int:
    oxipng_bin = shutil.which("oxipng")
    cache_path = repo_root / ".mygo" / "asset-opt-cache.json"
    known_hashes = load_cache(cache_path)
    updated_hashes = dict(known_hashes)

    candidates: list[tuple[str, Path]] = []
    res_icon = repo_root / "resources" / "icon.png"
    if res_icon.is_file():
        candidates.append(("png", res_icon))

    assets_dir = repo_root / "internal" / "infra" / "assets"
    if assets_dir.is_dir():
        for p in sorted(assets_dir.rglob("*")):
            if not p.is_file():
                continue
            if p.suffix.lower() == ".png":
                candidates.append(("png", p))
            elif p.suffix.lower() == ".svg":
                candidates.append(("svg", p))

    tasks: list[tuple[str, str, str | None]] = []
    total_before = 0
    total_after = 0
    changed_files: list[tuple[str, int, int]] = []

    for kind, path in candidates:
        rel = path.relative_to(repo_root).as_posix()
        raw = path.read_bytes()
        digest = sha256_bytes(raw)
        if known_hashes.get(rel) == digest:
            total_before += len(raw)
            total_after += len(raw)
            continue
        tasks.append((kind, str(path), oxipng_bin))

    if tasks:
        workers = min(len(tasks), max(1, min(4, os.cpu_count() or 2)))
        results = _run_parallel_tasks(tasks, workers)
        for path_str, before_sz, after_sz, new_bytes in results:
            p = Path(path_str)
            rel = p.relative_to(repo_root).as_posix()
            total_before += before_sz
            total_after += after_sz
            if new_bytes is not None:
                changed_files.append((rel, before_sz, after_sz))
                if not check_only:
                    atomic_write(p, new_bytes)
                    updated_hashes[rel] = sha256_bytes(new_bytes)
            else:
                updated_hashes[rel] = sha256_bytes(p.read_bytes())

    # 同步并校验 model-catalog.json -> model-catalog.json.gz
    catalog_json = repo_root / "internal" / "core" / "llm" / "catalog" / "catalogdata" / "model-catalog.json"
    catalog_gz = repo_root / "internal" / "core" / "llm" / "catalog" / "catalogdata" / "model-catalog.json.gz"
    catalog_drift = False
    if catalog_json.is_file():
        raw_json = catalog_json.read_bytes()
        want_gz = deterministic_gzip_bytes(raw_json)
        cur_gz = catalog_gz.read_bytes() if catalog_gz.is_file() else b""
        if cur_gz != want_gz:
            catalog_drift = True
            changed_files.append(
                (
                    catalog_gz.relative_to(repo_root).as_posix(),
                    len(cur_gz) if cur_gz else len(raw_json),
                    len(want_gz),
                )
            )
            if not check_only:
                atomic_write(catalog_gz, want_gz)

    if not check_only and tasks:
        save_cache(cache_path, updated_hashes)

    if check_only:
        if changed_files or catalog_drift:
            print("FAIL: 检测到可进一步无损瘦身或未同步的静态资产（请运行 make optimize-assets）：", file=sys.stderr)
            for rel, b_sz, a_sz in changed_files:
                print(f"  - {rel}: {b_sz} -> {a_sz} bytes", file=sys.stderr)
            return 1
        print(f"OK  optimize-assets --check: 全仓 {len(candidates)} 项图片/SVG 与 model-catalog.json.gz 已处于无损最简状态。")
        return 0

    if changed_files:
        saved = sum(b - a for _, b, a in changed_files)
        print(f"OK  optimize-assets: 已无损更新 {len(changed_files)} 项静态资产（净省 {saved / 1024:.1f} KiB）：")
        for rel, b_sz, a_sz in changed_files:
            print(f"  - {rel}: {b_sz / 1024:.1f} KiB -> {a_sz / 1024:.1f} KiB")
    else:
        print(f"OK  optimize-assets: 全仓 {len(candidates)} 项静态资产与 model-catalog.json.gz 均已是无损最优状态。")
    return 0


def optimize_bundle_resources(res_dir: Path) -> int:
    if not res_dir.is_dir():
        print(f"FAIL: 未找到包资源目录: {res_dir}", file=sys.stderr)
        return 1
    oxipng_bin = shutil.which("oxipng")
    tasks: list[tuple[str, str, str | None]] = []
    for p in sorted(res_dir.iterdir()):
        if not p.is_file():
            continue
        suf = p.suffix.lower()
        if suf == ".png":
            tasks.append(("png", str(p), oxipng_bin))
        elif suf == ".icns":
            tasks.append(("icns", str(p), oxipng_bin))

    if not tasks:
        return 0

    workers = min(len(tasks), max(1, min(4, os.cpu_count() or 2)))
    results = _run_parallel_tasks(tasks, workers)

    saved_total = 0
    for path_str, before_sz, after_sz, new_bytes in results:
        if new_bytes is not None:
            p = Path(path_str)
            atomic_write(p, new_bytes)
            saved_total += before_sz - after_sz
            print(f"  [bundle-asset] {p.name}: {before_sz / 1024:.1f} KiB -> {after_sz / 1024:.1f} KiB")
    return 0


def run_self_test() -> int:
    # 1. 验证 RGBA / 不透明 RGB / 索引色 PNG 像素级 100% 无损往返
    w, h = 32, 32
    rgba = bytearray(w * h * 4)
    for y in range(h):
        for x in range(w):
            idx = (y * w + x) * 4
            rgba[idx] = (x * 7) & 0xFF
            rgba[idx + 1] = (y * 11) & 0xFF
            rgba[idx + 2] = ((x + y) * 5) & 0xFF
            rgba[idx + 3] = 0 if (x + y) % 5 == 0 else 255
    ihdr = _make_png_chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 6, 0, 0, 0))
    raw_rows = bytearray()
    for y in range(h):
        raw_rows.append(0)
        raw_rows.extend(rgba[y * w * 4 : (y + 1) * w * 4])
    uncompressed_idat = zlib.compress(bytes(raw_rows), 1)
    bloated_png = (
        PNG_SIG
        + ihdr
        + _make_png_chunk(b"tEXt", b"Software\x00TestSuitePadding" * 20)
        + _make_png_chunk(b"IDAT", uncompressed_idat)
        + _make_png_chunk(b"IEND", b"")
    )
    opt_png = optimize_png_bytes(bloated_png)
    assert len(opt_png) < len(bloated_png), "PNG 应被无损压缩且剥离 tEXt 冗余块"
    assert decode_png_to_rgba(opt_png) == (w, h, bytes(rgba)), "PNG 重编码后像素必须逐字节相等"

    # 2. 验证 ICNS 嵌套 PNG 子块重组
    icns_payload = struct.pack(">4sI", b"ic07", 8 + len(bloated_png)) + bloated_png
    bloated_icns = ICNS_MAGIC + struct.pack(">I", 8 + len(icns_payload)) + icns_payload
    opt_icns = optimize_icns_bytes(bloated_icns)
    assert len(opt_icns) < len(bloated_icns), "ICNS 内嵌 PNG 子块应被无损压缩"
    assert struct.unpack(">I", opt_icns[4:8])[0] == len(opt_icns), "ICNS 总长字段必须精确匹配"

    # 3. 验证 SVG 无损精简保持边界
    svg_in = b'<?xml version="1.0"?>\n<!-- comment -->\n<svg viewBox="0 0 10 10">\n  <path d="M0 0"/>\n</svg>\n'
    svg_out = optimize_svg_bytes(svg_in)
    assert svg_out.startswith(b"<svg") and svg_out.endswith(b"</svg>") and len(svg_out) < len(svg_in)

    # 4. 验证确定性 Gzip
    sample_json = b'{"schema":3,"providers":[{"id":"openai"}]}' * 50
    gz1 = deterministic_gzip_bytes(sample_json)
    gz2 = deterministic_gzip_bytes(sample_json)
    assert gz1 == gz2 and gzip.decompress(gz1) == sample_json

    print("OK  optimize_assets.py --self-test: PNG / ICNS / SVG / Gzip 四项无损往返自测全部通过。")
    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description="Plume 静态资源与包内图标 100% 无损瘦身工具")
    parser.add_argument("--repo-root", default=None, help="指定仓库根目录（默认自动定位）")
    parser.add_argument("--check", action="store_true", help="只读校验是否所有静态资产已处于无损最优状态")
    parser.add_argument("--bundle-resources", default=None, help="对指定 .app/Contents/Resources 目录执行包内图标无损优化")
    parser.add_argument("--self-test", action="store_true", help="运行内置无损往返单元测试")
    args = parser.parse_args()

    if args.self_test:
        return run_self_test()
    if args.bundle_resources:
        return optimize_bundle_resources(Path(args.bundle_resources))

    if args.repo_root:
        repo_root = Path(args.repo_root).resolve()
    else:
        repo_root = Path(__file__).resolve().parents[2]
    return optimize_repo_assets(repo_root, check_only=args.check)


if __name__ == "__main__":
    sys.exit(main())
