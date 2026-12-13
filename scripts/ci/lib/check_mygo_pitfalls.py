#!/usr/bin/env python3
"""校验 MyGo v1.0.0-beta.8 十七类已实证高频 API 误用与真机回归陷阱，机械阻断复发。"""

import os
import re
import sys


_RE_GO_COMMENT_OR_STRING = re.compile(
    r"//[^\n]*|/\*[\s\S]*?(?:\*/|\Z)|`[^`]*(?:`|\Z)|\"(?:\\[\s\S]|[^\"\\])*(?:\"|\Z)|'(?:\\[\s\S]|[^'\\])*(?:'|\Z)"
)


def _blank_preserving_newlines(match: re.Match) -> str:
    text = match.group(0)
    if "\n" not in text:
        return " " * len(text)
    return "\n".join(" " * len(part) for part in text.split("\n"))


def strip_go_comments_and_strings(src: str) -> str:
    """保留行号，清空 Go 注释与字符串字面量，防止注释或文案引发误报（单次 C 正则扫描）。"""
    return _RE_GO_COMMENT_OR_STRING.sub(_blank_preserving_newlines, src)


def collect_prod_go_files(base: str):
    """收集根包与 internal/ 下所有手写生产 .go 文件（跳过测试与生成文件）。"""
    files = []
    for name in sorted(os.listdir(base)):
        if name.endswith(".go") and not name.endswith("_test.go"):
            full = os.path.join(base, name)
            if os.path.isfile(full):
                files.append((name, full))
    internal_root = os.path.join(base, "internal")
    if os.path.isdir(internal_root):
        for dirpath, dirnames, filenames in os.walk(internal_root):
            dirnames[:] = sorted(d for d in dirnames if d not in {"testdata", ".git", "build", ".mygo", "vendor", "node_modules"})
            for name in sorted(filenames):
                if name.endswith(".go") and not name.endswith("_test.go"):
                    full = os.path.join(dirpath, name)
                    rel = os.path.relpath(full, base).replace(os.sep, "/")
                    files.append((rel, full))
    return files


def is_ui_file(rel: str) -> bool:
    return (
        ("/" not in rel)
        or rel.startswith("internal/app/")
        or rel.startswith("internal/ui/")
    )


def main() -> int:
    root = sys.argv[1]
    checked_files = collect_prod_go_files(root)
    violations = []

    re_use_theme = re.compile(r"\.UseTheme\(")
    re_zero_anim_call = re.compile(r"\.(?:AnimateTo|AnimatePose|ScrollTo)\([^)\n]*ui\.Animation\{\s*\}")
    re_zero_duration_anim = re.compile(r"ui\.Animation\{[^}\n]*\bDuration\s*:\s*0\b")
    re_has_spring = re.compile(r"\bSpring\s*:")
    re_anim_or_instant = re.compile(r"\b[Aa]nimOrInstant\b")
    re_tooltip = re.compile(r"\.Tooltip\(")
    re_drag_call = re.compile(r"\.Dragged\(")
    re_drag_sq_delta = re.compile(r"\bdx\s*\*\s*dx\s*\+\s*dy\s*\*\s*dy\b")
    re_backdrop_hint = re.compile(r"\bbackdropPressed\b|\bbackdrop\b|BackdropFade\(")
    re_pressed_outside = re.compile(r"\.(?:PressedOutside|OnPressOutside)\(")
    re_tray_cfg = re.compile(r"mygo\.Tray(?:Options|Config)\b")
    re_tray_menu = re.compile(r"\bMenu\s*:")
    re_tray_onclick = re.compile(r"\b(?:tray|tr)\w*\.OnClick\(|NewTray\([^)]*\)\.OnClick\(")
    re_drag_ended = re.compile(r"\.DragEnded\(")
    re_press_canceled = re.compile(r"\.PressCanceled\(")
    re_raw_style_color = re.compile(r"(?<!\])\b(?:s|style)\.Color\{[^}\n]+\}")
    re_neg_inset_px = re.compile(r"\b(?:s|style)\.(?:Left|Top|Right|Bottom)\(\s*(?:s|style)\.Px\(\s*-")
    re_ctx_set_theme = re.compile(r"\b(?:c|ctx)\.SetTheme\(")
    re_el_size_get = re.compile(r"\b([A-Za-z_][A-Za-z0-9_]*)\.Size\(\)\.Get\(\)")
    re_dynamic_palette = re.compile(r"\btheme\.(?:DynamicPalette|ResolveReader)\b|\bui\.DynamicOn\(\s*(?:pal|palRes|palette)\w*\.Get\b")
    re_on_shortcut_esc = re.compile(r"\.OnShortcut\(\s*0\s*,\s*ui\.KeyEscape\b")
    re_signals_notify = re.compile(r"\.Signals\.Notify\(")
    re_draw_rects = re.compile(r"(?:ProjRects|SessRects|TopNavRects|ItemRects)\s*\[")
    re_win_invalidate = re.compile(r"\b(?:win|inv|a\.w)\.Invalidate\(\)")
    re_static_reduced = re.compile(r"(?:^|[^A-Za-z0-9_.])(?:p|pal|palette)\.Reduced\b")

    toast_files = {"internal/app/desktop/overlays/overlays_toast.go", "internal/ui/atoms/feedback/toast_card.go"}

    for rel, full in checked_files:
        with open(full, "r", encoding="utf-8") as f:
            raw = f.read()
        stripped = strip_go_comments_and_strings(raw)
        raw_lines = raw.splitlines()
        stripped_lines = stripped.splitlines()

        ui_scope = is_ui_file(rel)
        in_theme_pkg = rel == "internal/ui/tokens/theme" or rel.startswith("internal/ui/tokens/theme/")
        last_drag_call_line = -999
        last_backdrop_line = -999
        last_draw_line = -999
        last_effect_line = -999

        for lineno, line in enumerate(stripped_lines, start=1):
            raw_line = raw_lines[lineno - 1].strip() if lineno - 1 < len(raw_lines) else ""

            # 规则 1：带 View 的终端严禁调 UseTheme（会被 terminal/view.go 每帧覆写回默认浅色）
            if ui_scope and re_use_theme.search(line):
                violations.append(
                    f"{rel}:{lineno}: 禁止对带 terminal.View 的终端调用 UseTheme(...)，请设置 Options.DarkTheme 并调用 SetTheme(light, dark) | {raw_line}"
                )

            # 规则 2：严禁向 AnimateTo/AnimatePose/ScrollTo 传零时长动画或使用 AnimOrInstant（MyGo 会静默退化为 500ms Smooth 弹簧）
            if ui_scope:
                if re_zero_anim_call.search(line):
                    violations.append(
                        f"{rel}:{lineno}: 禁止向 AnimateTo/AnimatePose/ScrollTo 传零值 ui.Animation{{}}（MyGo 会退化为 500ms 弹簧），请改用 AnimateToOrJump / AnimatePoseOrInstant 或直接设 ScrollState.Y | {raw_line}"
                    )
                if re_zero_duration_anim.search(line) and not re_has_spring.search(line):
                    violations.append(
                        f"{rel}:{lineno}: 禁止构造无 Spring 且 Duration: 0 的 ui.Animation（MyGo 会退化为 500ms 弹簧），瞬切请用 Jump 或直接设静态 Pose | {raw_line}"
                    )
                if re_anim_or_instant.search(line):
                    violations.append(
                        f"{rel}:{lineno}: 禁止定义或调用 AnimOrInstant/animOrInstant（零时长不会瞬切），请改用 AnimateToOrJump / AnimatePoseOrInstant | {raw_line}"
                    )

            # 规则 3：Toast 位于 coreOverlay 内部，严禁嵌套 Tooltip
            if rel in toast_files and re_tooltip.search(line):
                violations.append(
                    f"{rel}:{lineno}: Toast 位于 coreOverlay 内部，禁止调用 .Tooltip(...) 触发嵌套 Overlay | {raw_line}"
                )

            # 规则 4：Dragged() 返回单帧位移增量，严禁在 Dragged() 上下文内对单帧 dx,dy 做平方距离阈值判断
            if ui_scope and re_drag_call.search(line):
                last_drag_call_line = lineno
            if ui_scope and (lineno - last_drag_call_line) <= 12 and re_drag_sq_delta.search(line):
                violations.append(
                    f"{rel}:{lineno}: 禁止对 Dragged() 单帧增量做 dx*dx+dy*dy 阈值判定，必须累计位移并用指针坐标命中可见行 Bounds | {raw_line}"
                )

            # 规则 5：全屏暗幕模态窗已有 backdrop 时严禁使用 PressedOutside/OnPressOutside（防点击上层 Toast 误关弹窗；仅扫去注释代码）
            if ui_scope and re_backdrop_hint.search(line):
                last_backdrop_line = lineno
            if ui_scope and (lineno - last_backdrop_line) <= 180 and re_pressed_outside.search(line):
                violations.append(
                    f"{rel}:{lineno}: 存在全屏暗幕 backdrop 时禁止使用 PressedOutside/OnPressOutside，请改用 backdrop.OnPress 避免点击上层 Toast 误关弹窗 | {raw_line}"
                )

            # 规则 8（MyGo 1.0）：严禁裸写 s.Color{R:...} 字面量（防 0.x uint8 0..255 结构体残余，请用 style.RGB/RGBA/Hex）
            if ui_scope and re_raw_style_color.search(line):
                violations.append(
                    f"{rel}:{lineno}: 禁止裸写 style.Color{{...}} 非零字面量，请统一使用 style.RGB/RGBA/Hex 或 theme.Palette 语义色 | {raw_line}"
                )

            # 规则 9（MyGo 1.0）：严禁向 s.Left/Top/Right/Bottom 传负像素 s.Px(-...)，视觉偏移请改用 s.X/s.Y 或 Margin
            if ui_scope and re_neg_inset_px.search(line):
                violations.append(
                    f"{rel}:{lineno}: 禁止向 s.Left/Top/Right/Bottom 传入负值 s.Px(-...)，视觉偏移请使用 s.X/s.Y 或 s.Margin | {raw_line}"
                )

            # 规则 10（MyGo 1.0）：严禁调用 Context.SetTheme(...) 锁死单主题覆盖系统外观
            if ui_scope and re_ctx_set_theme.search(line):
                violations.append(
                    f"{rel}:{lineno}: 禁止调用 c.SetTheme(...) 锁死单主题覆盖系统外观，请交由 theme.Resolver 与响应式 Palette 驱动 | {raw_line}"
                )

            # 规则 11（MyGo 1.0）：严禁直接连调非 Context 元素的 el.Size().Get()（每次调用会分配新测量订阅），应先在构建期绑定 sz := el.Size()
            if ui_scope:
                for m in re_el_size_get.finditer(line):
                    if m.group(1) not in {"c", "ctx"}:
                        violations.append(
                            f"{rel}:{lineno}: 禁止直接连调 {m.group(1)}.Size().Get()（重复分配测量信号），请在构建期绑定 sz := {m.group(1)}.Size() 再读 sz.Get() | {raw_line}"
                        )

            # 规则 12（MyGo 1.0 零重建主题）：严禁在生产 UI 中重新引入 theme.DynamicPalette / theme.ResolveReader 或以 palRes.Get 驱动 ui.DynamicOn 全树重建
            if ui_scope and not in_theme_pkg and re_dynamic_palette.search(line):
                violations.append(
                    f"{rel}:{lineno}: 禁止使用 theme.DynamicPalette / theme.ResolveReader 或以 palRes.Get 驱动 ui.DynamicOn 重建子树，请用 theme.Bind + theme.Reader() + theme.ColorOf/StyleOf/s.Palette.* | {raw_line}"
                )

            # 规则 13（MyGo 1.0 三层快捷键）：生产 UI 严禁使用 .OnShortcut(0, ui.KeyEscape, ...)（依赖子树焦点易漏判），请改用 OverlayShortcut 或 ui.Show 门控的 ui.Shortcut
            if ui_scope and re_on_shortcut_esc.search(line):
                violations.append(
                    f"{rel}:{lineno}: 禁止使用 .OnShortcut(0, ui.KeyEscape, ...)，浮层请改用 .OverlayShortcut(0, ui.KeyEscape, ...) 或 ui.Show 门控的 ui.Shortcut | {raw_line}"
                )

            # 规则 14（MyGo 1.0 禁止 Effect 内直接写通知信号）：严禁在 ui.Effect 同步体内直接调 Signals.Notify(...)，请改用 ui.Watch 回调或 c.Post
            if ui_scope and "ui.Effect(" in line:
                last_effect_line = lineno
            if ui_scope and (lineno - last_effect_line) <= 6 and re_signals_notify.search(line):
                window_ctx = "\n".join(stripped_lines[max(0, lineno - 7):lineno])
                if "Post(" not in window_ctx:
                    violations.append(
                        f"{rel}:{lineno}: 禁止在 ui.Effect 同步体内直接调用 Signals.Notify(...)（触发 OwnedWrites），请改用 ui.Watch 回调或 c.Post | {raw_line}"
                    )

            # 规则 15（MyGo 1.0 渲染期零副作用）：严禁在 .Draw/.DrawOver 回调中写回 *Rects[...] 命中缓存，请改用 Element.Bounds()
            if ui_scope and (".Draw(" in line or ".DrawOver(" in line):
                last_draw_line = lineno
            if ui_scope and (lineno - last_draw_line) <= 12 and re_draw_rects.search(line):
                violations.append(
                    f"{rel}:{lineno}: 禁止在 .Draw/.DrawOver 渲染回调中写回 *Rects[...] 缓存，请改用稳定句柄与 Element.Bounds() | {raw_line}"
                )

            # 规则 16（MyGo 1.0 细粒度重绘）：生产 UI 严禁调全窗 win.Invalidate()，请改用响应式信号或目标元素 el.Repaint()
            if ui_scope and re_win_invalidate.search(line):
                violations.append(
                    f"{rel}:{lineno}: 禁止调用全窗 Invalidate() 强刷整窗，请改用响应式信号或目标元素 el.Repaint() | {raw_line}"
                )

            # 规则 17（MyGo 1.0 动态减弱动效）：生产 UI 严禁读取静态 p.Reduced / pal.Reduced，请改用 theme.Reduced() / theme.ReducedOf(r) / a.ReduceMotion()
            if ui_scope and not in_theme_pkg and re_static_reduced.search(line):
                violations.append(
                    f"{rel}:{lineno}: 禁止读取静态 p.Reduced，请改用响应式的 theme.Reduced() / theme.ReducedOf(r) / a.ReduceMotion() | {raw_line}"
                )

        # 规则 6（文件级）：带 Menu 的托盘不得注册 Tray.OnClick（MyGo 契约仅无 Menu 时生效且破坏 Linux AppIndicator）
        if re_tray_cfg.search(stripped) and re_tray_menu.search(stripped) and re_tray_onclick.search(stripped):
            violations.append(
                f"{rel}: mygo.TrayOptions/TrayConfig 已配置 Menu 时禁止注册 Tray.OnClick(...)（MyGo 契约仅无 Menu 时触发）"
            )

        # 规则 7（文件级）：凡使用状态化 DragEnded() 拖拽交互的文件必须配套处理 PressCanceled() 清态防卡死
        if ui_scope and re_drag_ended.search(stripped) and not re_press_canceled.search(stripped):
            violations.append(
                f"{rel}: 使用 DragEnded() 的状态化拖拽必须配套处理 PressCanceled() 清理拖拽态，防止失焦/弹窗打断后永久卡死"
            )

    if violations:
        for v in violations:
            print(f"FAIL: {v}", file=sys.stderr)
        print(
            f"check-mygo-pitfalls: 共发现 {len(violations)} 处违反 MyGo API 契约与防回归门禁的问题。",
            file=sys.stderr,
        )
        return 1

    print(
        f"OK  check-mygo-pitfalls: 已检查 {len(checked_files)} 个生产文件，零 MyGo 高危 API 陷阱违规。"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
