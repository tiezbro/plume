#!/usr/bin/env python3
"""独立单责正反例夹具自测矩阵：验证 scripts/ci/check-code-readability.sh 的 R1–R5 AST 规则、
零豁免严格检查、CLI 校验与共享构建器安全缓存/并发冷启动精确生效且零误报。"""

from __future__ import annotations

import concurrent.futures
import os
import shutil
import stat
import subprocess
import sys
import tempfile
import time


def write_file(root: str, rel: str, content: str) -> None:
    full = os.path.join(root, rel)
    os.makedirs(os.path.dirname(full), exist_ok=True)
    with open(full, "w", encoding="utf-8") as f:
        f.write(content)


def run_gate(
    repo_root: str,
    check_root: str,
    args: list[str] | None = None,
    extra_env: dict[str, str] | None = None,
) -> tuple[int, str, str]:
    script = os.path.join(repo_root, "scripts/ci/check-code-readability.sh")
    env = os.environ.copy()
    env["PLUME_CHECK_ROOT"] = check_root
    env.pop("PLUME_READABILITY_BASELINE", None)
    if extra_env:
        env.update(extra_env)
    cmd = ["bash", script] + (args or [])
    proc = subprocess.run(cmd, capture_output=True, text=True, env=env, cwd=repo_root)
    return proc.returncode, proc.stdout, proc.stderr


def make_clean_fixture(root: str) -> None:
    """构造覆盖全部 R1–R5 合法惯用法与豁免场景的洁净正例仓库。"""
    svg_long = (
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor">'
        '<path d="M1 2 L3 4 L5 6 L7 8 L9 10 L11 12 L13 14 L15 16 L17 18 L19 20 L21 22 L23 24 '
        'M2 1 L4 3 L6 5 L8 7 L10 9 L12 11 L14 13 L16 15 L18 17 L20 19 L22 21 L24 23"/>'
        "</svg>"
    )
    prompt_long = (
        "这是一段故意超过两百个字符的系统提示词与用户说明文案，用于验证 R1 有效逻辑行宽计算会准确把长度大于三十二字符的字符串字面量折算为固定十六字符，绝不误报文案、SVG 与 SQL。"
        " Additional english context to make the string literal well beyond 240 runes."
    )
    url_comment = (
        "// 参考规范文档：https://example.com/very/long/documentation/path/that/exceeds/"
        "two/hundred/characters/and/must/be/stripped/before/measuring/effective/line/width/"
        "so/comments/and/urls/never/trigger/false/positives"
    )

    write_file(
        root,
        "internal/clean/clean_v2.go",
        f"""package clean

{url_comment}

const inlineSVG = `{svg_long}`

const systemPrompt = "{prompt_long}"

const multiLineSQL = `
SELECT id, title, updated_at, workspace_path, model_id, token_input, token_output, cache_read_tokens, cache_write_tokens, estimated_cost_usd
FROM sessions
WHERE archived = 0 AND workspace_path != '' AND updated_at > 1700000000 AND status IN ('idle', 'running', 'waiting_approval', 'completed')
ORDER BY updated_at DESC
`

/* 跨行块注释中也可能包含超过两百字符的说明文本与示例 URL：https://example.com/block/comment/very/long/line/with/lots/of/explanation/that/should/never/count/towards/effective/line/width/at/all */

type Palette struct {{
	InkFaint string
}}

func fetchMulti() (int, int, int, int, error) {{
	return 1, 2, 3, 4, nil
}}

func useColor(fn func(Palette) string) string {{
	return fn(Palette{{InkFaint: "#888"}})
}}

func renderText(label, font, size, color string) string {{
	return label + font + size + color
}}

func GoodExamples(p Palette) string {{
	// 1. 合法多返回值函数调用（len(Rhs) == 1，天然豁免 R2）
	a, b, c, d, err := fetchMulti()
	if err != nil {{
		return ""
	}}
	// 2. 合法成对变量与极短全零初始化（豁免 R2）
	x, y := a+1, b+2
	p1, p2, p3, p4 := 0, 0, 0, 0
	m1, m2, m3 := 1, 2, 3
	_ = x + y + p1 + p2 + p3 + p4 + m1 + m2 + m3 + c + d

	// 3. 合法短单行闭包与标准 150-179 字符行内单个简短取色闭包（整行 158 字符，豁免 R3）
	shortFn := func() string {{ return "ok" }}
	_ = shortFn()
	_ = renderText("loading-status-label-text", "Inter-UI-Regular", "font-caption-12", useColor(func(cur Palette) string {{ return cur.InkFaint }})) + p.InkFaint

	// 3b. 179 字符边界行（< 180，不触发 R1）
	_ = renderText("alpha-segment", "beta-segment", "gamma-segment", "delta-segment") + renderText("epsilon-seg", "zeta-seg", "eta-seg", "theta-seg") + "123456789012345678901234567"

	// 4. 合法多行多语句闭包（豁免 R3/R4）
	multiLineFn := func() int {{
		v := 1
		v += 2
		return v
	}}
	_ = multiLineFn()

	// 5. 合法控制流分号（for/if/switch 初始化分号，豁免 R4）
	sum := 0
	for i := 0; i < 5; i++ {{
		sum += i
	}}
	if v := sum; v > 0 {{
		sum = v
	}}
	switch k := sum; k {{
	case 10:
		sum = 10
	default:
		sum = 0
	}}

	// 6. 合法行尾超长注释（剥离注释后仅 14 字符，豁免 R1）
	_ = inlineSVG // https://example.com/inline/trailing/comment/very/long/url/should/be/removed/completely/from/effective/line/length/check/1234567890
	return systemPrompt + multiLineSQL
}}
""",
    )

    # 合法文件名白名单正例（平台架构、版本、帧率、UI 交互词组）
    for rel, pkg in [
        ("internal/clean/arch_386.go", "clean"),
        ("internal/clean/arch_amd64.go", "clean"),
        ("internal/clean/arch_arm64.go", "clean"),
        ("internal/clean/os_darwin.go", "clean"),
        ("internal/clean/os_windows.go", "clean"),
        ("internal/clean/os_unix.go", "clean"),
        ("internal/clean/anim_120fps.go", "clean"),
        ("internal/clean/v3_codec.go", "clean"),
        ("internal/clean/sidebar_show_more.go", "clean"),
        ("internal/clean/sidebar_nav_more.go", "clean"),
    ]:
        write_file(root, rel, f"package {pkg}\n")

    # 合法跳过的测试文件、testdata、vendor、机器生成文件（故意放压行与坏命名验证不会被误扫）
    write_file(
        root,
        "internal/clean/bad_part2_test.go",
        """package clean

func helperTest() {
	a := 1; b := 2; c := 3
	x1, x2, x3, x4 := veryLongCallNameOne(1), veryLongCallNameTwo(2), veryLongCallNameThree(3), veryLongCallNameFour(4)
	_ = a + b + c + x1 + x2 + x3 + x4
}
""",
    )
    write_file(
        root,
        "internal/clean/testdata/fixture_part2.go",
        "package testdata\nfunc f() { a := 1; b := 2; _ = a + b }\n",
    )
    write_file(
        root,
        "vendor/thirdparty/lib_extra.go",
        "package thirdparty\nfunc f() { a := 1; b := 2; _ = a + b }\n",
    )
    write_file(
        root,
        "internal/clean/catalog_gen.go",
        """// Code generated by i18n-gen. DO NOT EDIT.

package clean

func genFunc() { a := 1; b := 2; c := 3; d := 4; e := 5; f := 6; g := 7; _ = a + b + c + d + e + f + g }
""",
    )


def main() -> int:
    if len(sys.argv) != 2:
        print("用法: test_code_readability.py <repo_root>", file=sys.stderr)
        return 2
    repo_root = os.path.abspath(sys.argv[1])
    t0 = time.monotonic()
    failures: list[str] = []
    passed = 0

    def record_pass(_label: str) -> None:
        nonlocal passed
        passed += 1

    # 1. 洁净正例全通过测试（默认严格模式 & --report）
    pos_tmp = tempfile.mkdtemp(prefix="plume-readability-pos-")
    try:
        make_clean_fixture(pos_tmp)
        for label, args in [
            ("POS-clean-default", []),
            ("POS-clean-report", ["--report", "--summary-only"]),
        ]:
            rc, out, err = run_gate(repo_root, pos_tmp, args)
            if rc != 0:
                failures.append(f"[{label}] 期望正例通过却失败 (rc={rc}):\nstdout={out}\nstderr={err}")
            else:
                record_pass(label)
    finally:
        shutil.rmtree(pos_tmp, ignore_errors=True)

    # 2. CLI 参数校验测试（含已退役基线参数拒绝）
    cli_cases = [
        ("CLI-help", ["--help"], 0, "用法:"),
        ("CLI-short-help", ["-h"], 0, "用法:"),
        ("CLI-unknown-flag", ["--bogus"], 2, "未知参数"),
        ("CLI-retired-update-baseline", ["--update-baseline"], 2, "未知参数"),
        ("CLI-retired-no-baseline", ["--no-baseline"], 2, "未知参数"),
        ("CLI-mutual-exclusive", ["--report", "--self-test"], 2, "选项互斥"),
        ("CLI-summary-without-report", ["--summary-only"], 2, "--summary-only 仅支持配合 --report"),
    ]
    cli_tmp = tempfile.mkdtemp(prefix="plume-readability-cli-")
    try:
        make_clean_fixture(cli_tmp)
        for name, args, expect_rc, expect_substr in cli_cases:
            rc, out, err = run_gate(repo_root, cli_tmp, args)
            combined = out + err
            if rc != expect_rc or expect_substr not in combined:
                failures.append(
                    f"[{name}] 期望 rc={expect_rc} 且含 {expect_substr!r}，实际 rc={rc}\nout={out}\nerr={err}"
                )
            else:
                record_pass(name)
    finally:
        shutil.rmtree(cli_tmp, ignore_errors=True)

    # 3. 安全缓存回退、符号链接拦截、并发冷启动与二次缓存命中测试
    fb_tmp = tempfile.mkdtemp(prefix="plume-readability-fb-")
    try:
        make_clean_fixture(fb_tmp)

        # 3a. 0777 不可信缓存目录回退私密临时目录正常执行
        unsafe_cache = os.path.join(fb_tmp, "unsafe_xdg")
        os.makedirs(os.path.join(unsafe_cache, "plume-ci-ast"), exist_ok=True)
        os.chmod(os.path.join(unsafe_cache, "plume-ci-ast"), 0o777)
        rc, out, err = run_gate(repo_root, fb_tmp, [], {"XDG_CACHE_HOME": unsafe_cache})
        if rc != 0:
            failures.append(f"[SAFE-cache-fallback] 安全回退执行失败 (rc={rc}):\n{err}")
        else:
            record_pass("SAFE-cache-fallback")

        # 3b. 符号链接缓存目录不可信回退正常执行
        sym_xdg = os.path.join(fb_tmp, "sym_xdg")
        real_target = os.path.join(fb_tmp, "sym_target")
        os.makedirs(sym_xdg, exist_ok=True)
        os.makedirs(real_target, mode=0o700, exist_ok=True)
        os.symlink(real_target, os.path.join(sym_xdg, "plume-ci-ast"))
        rc, out, err = run_gate(repo_root, fb_tmp, [], {"XDG_CACHE_HOME": sym_xdg})
        if rc != 0:
            failures.append(f"[SAFE-cache-symlink] 软链缓存回退执行失败 (rc={rc}):\n{err}")
        else:
            record_pass("SAFE-cache-symlink")

        # 3c. 洁净独立 XDG_CACHE_HOME 并发冷启动原子发布与二次缓存命中
        cold_xdg = os.path.join(fb_tmp, "cold_xdg")
        os.makedirs(cold_xdg, mode=0o700, exist_ok=True)
        with concurrent.futures.ThreadPoolExecutor(max_workers=3) as pool:
            futs = [
                pool.submit(run_gate, repo_root, fb_tmp, [], {"XDG_CACHE_HOME": cold_xdg})
                for _ in range(3)
            ]
            results = [f.result() for f in futs]
        if any(r[0] != 0 for r in results):
            failures.append(f"[CACHE-concurrent-cold] 并发冷启动失败: {results}")
        else:
            cache_dir = os.path.join(cold_xdg, "plume-ci-ast")
            bins = [
                n for n in os.listdir(cache_dir)
                if n.startswith("code-readability-ast-") and not n.endswith(".tmp")
            ] if os.path.isdir(cache_dir) else []
            if len(bins) != 1:
                failures.append(f"[CACHE-concurrent-cold] 期望原子产出唯一缓存二进制，实际: {bins}")
            else:
                bin_path = os.path.join(cache_dir, bins[0])
                st_before = os.lstat(bin_path)
                if stat.S_ISLNK(st_before.st_mode) or (stat.S_IMODE(st_before.st_mode) & 0o077) != 0:
                    failures.append(
                        f"[CACHE-concurrent-cold] 缓存二进制权限或类型不安全: mode={oct(st_before.st_mode)}"
                    )
                else:
                    record_pass("CACHE-concurrent-cold")
                    rc2, out2, err2 = run_gate(repo_root, fb_tmp, [], {"XDG_CACHE_HOME": cold_xdg})
                    st_after = os.lstat(bin_path)
                    if rc2 != 0 or st_after.st_ino != st_before.st_ino:
                        failures.append(
                            f"[CACHE-hit] 二次缓存命中失败或发生重建: rc={rc2} ino={st_before.st_ino}->{st_after.st_ino} err={err2}"
                        )
                    else:
                        record_pass("CACHE-hit")

        # 3d. 编译失败清理：损坏源码模板触发构建失败时必须返回非 0 且缓存目录无 build.* 或半成品残留
        fail_xdg = os.path.join(fb_tmp, "fail_xdg")
        os.makedirs(fail_xdg, mode=0o700, exist_ok=True)
        bad_tmpl = os.path.join(fb_tmp, "broken_ast.go.tmpl")
        with open(bad_tmpl, "w", encoding="utf-8") as tf:
            tf.write("package main\nfunc main( {\n")
        fail_env = os.environ.copy()
        fail_env["XDG_CACHE_HOME"] = fail_xdg
        runner = os.path.join(repo_root, "scripts/ci/lib/run_ast_checker.sh")
        fail_proc = subprocess.run(
            ["bash", runner, "broken-ast", bad_tmpl, "-root", fb_tmp],
            capture_output=True,
            text=True,
            env=fail_env,
            cwd=repo_root,
        )
        fail_cache_dir = os.path.join(fail_xdg, "plume-ci-ast")
        leftovers = os.listdir(fail_cache_dir) if os.path.isdir(fail_cache_dir) else []
        if fail_proc.returncode == 0 or leftovers:
            failures.append(
                f"[CACHE-build-fail-cleanup] 编译失败应退出非 0 且清理缓存目录残留: rc={fail_proc.returncode} leftovers={leftovers}"
            )
        else:
            record_pass("CACHE-build-fail-cleanup")
    finally:
        shutil.rmtree(fb_tmp, ignore_errors=True)

    # 4. 防空扫描误绿守卫
    empty_tmp = tempfile.mkdtemp(prefix="plume-readability-empty-")
    try:
        rc, out, err = run_gate(repo_root, empty_tmp)
        if rc == 0 or "拒绝空扫描误绿" not in err:
            failures.append(f"[GUARD-empty-scan] 期望拒绝空扫描误绿，实际 rc={rc} err={err}")
        else:
            record_pass("GUARD-empty-scan")
    finally:
        shutil.rmtree(empty_tmp, ignore_errors=True)

    # 5. R1–R5 独立单责反例矩阵
    neg_cases: list[tuple[str, str, str, str, str, list[str]]] = [
        (
            "R1a-long-logic-line",
            "internal/bad/r1_logic.go",
            """package bad

func call(a, b, c, d, e, f, g, h, i, j int) int {
	return a + b + c + d + e + f + g + h + i + j
}

func badR1(firstValue, secondValue, thirdValue, fourthValue, fifthValue, sixthValue int) int {
	return call(firstValue+secondValue, secondValue+thirdValue, thirdValue+fourthValue, fourthValue+fifthValue, fifthValue+sixthValue, sixthValue+firstValue, firstValue*2, secondValue*3, thirdValue*4, fourthValue*5)
}
""",
            "[R1]",
            "internal/bad/r1_logic.go:8",
            [],
        ),
        (
            "R1b-long-even-after-string-collapse",
            "internal/bad/r1_mixed.go",
            """package bad

func fmtMany(a string, b, c, d, e, f, g, h, i int) int { return b + c + d + e + f + g + h + i }

func badR1Mixed(alphaCounter, betaCounter, gammaCounter, deltaCounter, epsilonCounter int) int {
	return fmtMany("this-is-a-long-string-that-collapses-to-16-chars-only-in-effective-width", alphaCounter+betaCounter, betaCounter+gammaCounter, gammaCounter+deltaCounter, deltaCounter+epsilonCounter, alphaCounter*2, betaCounter*3, gammaCounter*4, deltaCounter*5)
}
""",
            "[R1]",
            "internal/bad/r1_mixed.go:6",
            [],
        ),
        (
            "R2a-four-vars-ge90",
            "internal/bad/r2_four.go",
            """package bad

func makeVal(n int) int { return n }

func badR2Four() int {
	firstSignal, secondSignal, thirdSignal, fourthSignal := makeVal(10), makeVal(20), makeVal(30), makeVal(40)
	return firstSignal + secondSignal + thirdSignal + fourthSignal
}
""",
            "[R2]",
            "internal/bad/r2_four.go:6",
            [],
        ),
        (
            "R2b-three-vars-ge120",
            "internal/bad/r2_three.go",
            """package bad

func computeSomething(name string, n int) int { return len(name) + n }

func badR2Three() int {
	leftColumnWidth, rightColumnWidth, centerPaneHeight := computeSomething("left-pane", 1), computeSomething("right-pane", 2), computeSomething("center-pane", 3)
	return leftColumnWidth + rightColumnWidth + centerPaneHeight
}
""",
            "[R2]",
            "internal/bad/r2_three.go:6",
            [],
        ),
        (
            "R2c-assign-eq-four-fields",
            "internal/bad/r2_assign.go",
            """package bad

type stateBox struct{ alpha, beta, gamma, delta int }

func badR2Assign(st *stateBox) {
	st.alpha, st.beta, st.gamma, st.delta = st.alpha+100, st.beta+200, st.gamma+300, st.delta+400
}
""",
            "[R2]",
            "internal/bad/r2_assign.go:6",
            [],
        ),
        (
            "R3a-multi-stmt-funclit",
            "internal/bad/r3_multi.go",
            """package bad

func run(fn func()) { fn() }

func badR3Multi() {
	count := 0
	run(func() { count++; count += 2 })
}
""",
            "[R3]",
            "internal/bad/r3_multi.go:7",
            ["[R4]"],  # 单行 FuncLit 归口 R3，不得重复双计 R4
        ),
        (
            "R3b-two-closures-ge150",
            "internal/bad/r3_pair.go",
            """package bad

func showWhen(cond func() bool, render func()) {
	if cond() {
		render()
	}
}

func badR3Pair(activePanelReady, secondaryPaneVisible bool, drawPanelWithHeader func(bool)) {
	// 整行 161 字符（>= 150 且 < 180），同行堆两个单行内联闭包，精确触发 R3（不触发 R1）
	showWhen(func() bool { return activePanelReady && secondaryPaneVisible && drawPanelWithHeader != nil }, func() { drawPanelWithHeader(secondaryPaneVisible) })
}
""",
            "[R3]",
            "internal/bad/r3_pair.go:11",
            ["[R1]"],
        ),
        (
            "R3c-long-closure-ge150",
            "internal/bad/r3_long.go",
            """package bad

func filterAny(items []int, pred func(int) bool) bool {
	for _, it := range items {
		if pred(it) {
			return true
		}
	}
	return false
}

func badR3Long(activeItems []int, minThreshold, maxThreshold int) bool {
	return filterAny(activeItems, func(candidateValue int) bool { return candidateValue >= minThreshold && candidateValue <= maxThreshold && candidateValue%2 == 0 })
}
""",
            "[R3]",
            "internal/bad/r3_long.go:13",
            [],
        ),
        (
            "R4a-block-semicolon",
            "internal/bad/r4_block.go",
            """package bad

func badR4Block() int {
	a := 1; b := 2
	return a + b
}
""",
            "[R4]",
            "internal/bad/r4_block.go:4",
            [],
        ),
        (
            "R4b-funcdecl-oneline",
            "internal/bad/r4_func.go",
            """package bad

type holder struct{ n int }

func (h *holder) reset() { h.n = 0; h.n++ }
""",
            "[R4]",
            "internal/bad/r4_func.go:5",
            [],
        ),
        (
            "R4c-case-semicolon",
            "internal/bad/r4_case.go",
            """package bad

func badR4Case(v int) int {
	out := 0
	switch v {
	case 1:
		out = 1; out++
	}
	return out
}
""",
            "[R4]",
            "internal/bad/r4_case.go:7",
            [],
        ),
        (
            "R5a-part2-name",
            "internal/bad/handler_part2.go",
            "package bad\n",
            "[R5]",
            "internal/bad/handler_part2.go:1",
            [],
        ),
        (
            "R5b-part2-with-platform-suffix",
            "internal/bad/handler_part2_darwin.go",
            "package bad\n",
            "[R5]",
            "internal/bad/handler_part2_darwin.go:1",
            [],
        ),
        (
            "R5c-extra-name",
            "internal/bad/helpers_extra.go",
            "package bad\n",
            "[R5]",
            "internal/bad/helpers_extra.go:1",
            [],
        ),
        (
            "R5d-more-name",
            "internal/bad/panel_more.go",
            "package bad\n",
            "[R5]",
            "internal/bad/panel_more.go:1",
            [],
        ),
        (
            "R5e-numeric-suffix-name",
            "internal/bad/chat_2.go",
            "package bad\n",
            "[R5]",
            "internal/bad/chat_2.go:1",
            [],
        ),
    ]

    for name, rel, content, expect_rule, expect_loc, forbid_substrs in neg_cases:
        tmp = tempfile.mkdtemp(prefix=f"plume-readability-{name}-")
        try:
            make_clean_fixture(tmp)
            write_file(tmp, rel, content)
            rc, out, err = run_gate(repo_root, tmp)
            if rc == 0:
                failures.append(f"[NEG {name}] 期望拦截失败却放行! stdout={out}")
            elif expect_rule not in err or expect_loc not in err:
                failures.append(
                    f"[NEG {name}] 未同时命中 {expect_rule!r} 与 {expect_loc!r}；实际 stderr:\n{err}"
                )
            else:
                bad_forbid = [f for f in forbid_substrs if f in err]
                if bad_forbid:
                    failures.append(f"[NEG {name}] 出现不应同时触发的规则 {bad_forbid}；stderr:\n{err}")
                else:
                    record_pass(f"NEG {name}")
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    # 6. 零豁免严格拦截、历史环境变量无效与语法错误拒绝
    strict_tmp = tempfile.mkdtemp(prefix="plume-readability-strict-")
    try:
        make_clean_fixture(strict_tmp)
        write_file(
            strict_tmp,
            "internal/legacy/crammed.go",
            """package legacy

func twoBad() int {
	a := 1; b := 2
	c := 3; d := 4
	return a + b + c + d
}
""",
        )

        # 6a. 原基线额度可匹配的违规样本在默认严格模式下必须拦截（exit 1）
        rc, out, err = run_gate(repo_root, strict_tmp)
        if rc != 1 or "internal/legacy/crammed.go:4 [R4]" not in err:
            failures.append(f"[STRICT-reject-legacy] 期望默认严格拒绝，实际 rc={rc} err={err}")
        else:
            record_pass("STRICT-reject-legacy")

        # 6b. 注入历史环境变量 PLUME_READABILITY_BASELINE 指向匹配基线仍必须拦截（exit 1）
        fake_base = os.path.join(strict_tmp, "fake-baseline.txt")
        with open(fake_base, "w", encoding="utf-8") as bf:
            bf.write("internal/legacy/crammed.go 2 R1=0 R2=0 R3=0 R4=2 R5=0\n")
        rc, out, err = run_gate(repo_root, strict_tmp, [], {"PLUME_READABILITY_BASELINE": fake_base})
        if rc != 1 or "internal/legacy/crammed.go:4 [R4]" not in err:
            failures.append(f"[STRICT-env-ignored] 历史环境变量不得放行违规，实际 rc={rc} err={err}")
        else:
            record_pass("STRICT-env-ignored")
        os.remove(fake_base)

        # 6c. --report 保持只读诊断退出 0 并输出汇总
        rc, out, err = run_gate(repo_root, strict_tmp, ["--report"])
        if rc != 0 or "全仓可读性与反压行扫描汇总" not in out:
            failures.append(f"[STRICT-report] 期望 --report 返回 0 且含汇总，实际 rc={rc} out={out} err={err}")
        else:
            record_pass("STRICT-report")

        # 6d. 语法错误文件必须报错退出非 0
        os.remove(os.path.join(strict_tmp, "internal/legacy/crammed.go"))
        write_file(strict_tmp, "internal/legacy/broken.go", "package legacy\nfunc broken( {\n")
        rc, out, err = run_gate(repo_root, strict_tmp)
        if rc == 0:
            failures.append(f"[GUARD-syntax-error] 语法错误文件应拒绝通过，实际 rc=0 out={out}")
        else:
            record_pass("GUARD-syntax-error")
    finally:
        shutil.rmtree(strict_tmp, ignore_errors=True)

    elapsed = time.monotonic() - t0
    if failures:
        for f in failures:
            print(f"FAIL: {f}", file=sys.stderr)
        return 1

    print(
        f"OK  check-code-readability --self-test: 2 正例 + {len(cli_cases)} 参数校验 + "
        f"5 缓存安全/并发冷启动/失败清理 + 1 防空扫描守卫 + {len(neg_cases)} 独立单责反例 + 4 严格模式/语法错误用例"
        f"（共 {passed} 项）全部精确通过（{elapsed:.2f}s）！"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
