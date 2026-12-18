#!/usr/bin/env python3
"""scripts/ci/lib/check_imports.py 两级默认拒绝依赖门禁与三端独立断言单元测试。"""

from __future__ import annotations

import contextlib
import io
import json
import os
import sys
import tempfile
import unittest
from unittest import mock

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import check_imports as ci


class TestTwoTierImportRules(unittest.TestCase):
    def test_cross_layer_negative_cases(self):
        cases = [
            ("plume/internal/core/workspace", "plume/internal/ui/tokens/theme"),
            ("plume/internal/core/workspace", "plume/internal/plugin/host"),
            ("plume/internal/app/panel/git", "plume/internal/app/chat/composer"),
            ("plume/internal/plugin/runtime", "plume/internal/ui/tokens/theme"),
            ("plume/internal/plugin/runtime/capext", "plume/internal/ui/engines/pluginsurface"),
            ("plume/internal/app/shell", "plume/internal/plugin/host"),
            ("plume/internal/app/shell", "plume/internal/plugin/cli"),
            ("plume/internal/app/state/kit", "plume/internal/app/panel/git"),
        ]
        for src, dst in cases:
            with self.subTest(edge=f"{src} -> {dst}"):
                errs = ci.check_dependency_edge(src, dst)
                self.assertTrue(errs, f"期望拒绝跨层/越界边 {src} -> {dst}，但被放行")

    def test_non_cyclic_same_domain_negative_cases(self):
        cases = [
            ("plume/internal/app/settings/providers", "plume/internal/app/settings/storage"),
            ("plume/internal/app/settings/providers", "plume/internal/app/settings/catalog"),
            ("plume/internal/app/settings/providers", "plume/internal/app/settings/dialog"),
            ("plume/internal/app/settings/dialog/memory", "plume/internal/app/settings/dialog/hooks"),
            ("plume/internal/app/panel/git", "plume/internal/app/panel/frame/startpane"),
            ("plume/internal/app/panel/git", "plume/internal/app/panel/terminal"),
            ("plume/internal/app/chat/filelink", "plume/internal/app/chat/markdown"),
            ("plume/internal/app/desktop/windows", "plume/internal/app/desktop/stage"),
            ("plume/internal/app/desktop/stage", "plume/internal/app/desktop/overlays"),
            ("plume/internal/app/desktop/overlays", "plume/internal/app/desktop/stage"),
            ("plume/internal/app/shell/sessionctl", "plume/internal/app/shell/turnctl"),
            ("plume/internal/app/shell/pluginui", "plume/internal/app/shell/screenhost"),
            ("plume/internal/plugin/builtin/ops/image", "plume/internal/plugin/builtin/ops/ssh"),
        ]
        for src, dst in cases:
            with self.subTest(edge=f"{src} -> {dst}"):
                errs = ci.check_dependency_edge(src, dst)
                self.assertTrue(errs, f"期望拒绝同域越界/非循环同域边 {src} -> {dst}，但被放行")

    def test_unknown_and_unlisted_packages_fail_by_default(self):
        errs = ci.check_dependency_edge("plume/internal/unknown/foo", "plume/internal/infra/locales")
        self.assertTrue(errs)
        self.assertIn("未知或未分类", errs[0])

        errs_dst = ci.check_dependency_edge("plume/internal/core/workspace", "plume/internal/unknown/bar")
        self.assertTrue(errs_dst)

        errs_tier_a = ci.check_dependency_edge("plume/internal/infra/unlisted", "plume/internal/infra/locales")
        self.assertTrue(errs_tier_a)
        self.assertIn("Tier A", errs_tier_a[0])

        pkg_errs, _ = ci.check_package_object(
            {
                "ImportPath": "plume/internal/unknown/foo",
                "Module": {"Path": "plume"},
                "GoFiles": ["foo.go"],
                "Imports": ["plume/internal/infra/locales"],
            },
            "plume",
        )
        self.assertTrue(pkg_errs)

    def test_tier_a_and_tier_b_positive_cases(self):
        cases = [
            # Tier A 精确白名单边
            ("plume", "plume/internal/app/shell"),
            ("plume/internal/infra/platform", "plume/internal/infra/storage/atomicfile"),
            ("plume/internal/ui/engines/pluginsurface", f"{ci.P}/uischema"),
            ("plume/internal/app/state", "plume/internal/app/state/kit"),
            ("plume/internal/app/state", "plume/internal/ui/engines/nativeui"),
            ("plume/internal/plugin/host", "plume/internal/plugin/host/capgate"),
            # Tier B 合法跨层边与最小精确例外
            ("plume/internal/core/workspace", "plume/internal/infra/locales"),
            ("plume/internal/app/panel/git", "plume/internal/app/state"),
            ("plume/internal/app/panel/git", "plume/internal/ui/tokens/theme"),
            ("plume/internal/plugin/runtime", "plume/internal/ui/engines/pluginsurface"),
            ("plume/internal/app/shell", "plume/internal/app/panel/git"),
            # Tier B 合法同域 DAG 边
            ("plume/internal/app/settings/dialog", "plume/internal/app/settings/dialog/memory"),
            ("plume/internal/app/settings/models", "plume/internal/app/settings/catalog"),
            ("plume/internal/app/settings/catalog", "plume/internal/app/settings/providers"),
            ("plume/internal/app/panel/frame", "plume/internal/app/panel/git"),
            ("plume/internal/app/panel/frame", "plume/internal/app/panel/frame/startpane"),
            ("plume/internal/app/chat/transcript", "plume/internal/app/chat/composer"),
            ("plume/internal/app/desktop/stage", "plume/internal/app/desktop/windows"),
            ("plume/internal/app/desktop/windows", "plume/internal/app/desktop/overlays"),
            ("plume/internal/app/sidebar/rail", "plume/internal/app/sidebar/projects"),
        ]
        for src, dst in cases:
            with self.subTest(edge=f"{src} -> {dst}"):
                errs = ci.check_dependency_edge(src, dst)
                self.assertEqual(errs, [], f"期望放行合法边 {src} -> {dst}，却报错: {errs}")

    def test_matrix_and_same_domain_dag_invariants(self):
        # Tier A 精确白名单严禁残留任何 Tier B 包。
        for pkg in ci.ALLOWED_MATRIX:
            cls = ci.classify_package(pkg)
            self.assertIsNotNone(cls, f"ALLOWED_MATRIX 中存在未分类包: {pkg}")
            self.assertEqual(cls[0], "A", f"ALLOWED_MATRIX 中不应保留 Tier B 包: {pkg}")

        # 所有同域 DAG 规则严格无环。
        for domain, dag in ci.TIER_B_SAME_DOMAIN_DAG.items():
            nodes = set(dag.keys())
            for targets in dag.values():
                nodes.update(t for t in targets if not t.endswith("/*"))
            color: dict[str, int] = {}

            def dfs(node: str) -> None:
                color[node] = 1
                for nxt in sorted(nodes):
                    if ci.is_same_domain_allowed(domain, node, nxt):
                        state = color.get(nxt, 0)
                        self.assertNotEqual(state, 1, f"同域 DAG {domain} 出现环路: {node} -> {nxt}")
                        if state == 0:
                            dfs(nxt)
                color[node] = 2

            for node in sorted(nodes):
                if color.get(node, 0) == 0:
                    dfs(node)

    def test_plugin_engine_boundary_and_zero_gui(self):
        self.assertTrue(ci.is_zero_gui_package("plume/internal/plugin/engine"))
        self.assertEqual(ci.classify_package("plume/internal/plugin/engine"), ("B", "plugin/engine", ""))

        positive = [
            ("plume/internal/plugin/engine", f"{ci.P}/pluginapi"),
            ("plume/internal/plugin/engine", "plume/internal/core/agent"),
            ("plume/internal/plugin/engine", "plume/internal/core/llm"),
            ("plume/internal/plugin/engine", "plume/internal/core/session"),
            ("plume/internal/plugin/engine", "plume/internal/core/workspace"),
            ("plume/internal/plugin/engine", "plume/internal/plugin/harness"),
            ("plume/internal/plugin/engine", "plume/internal/plugin/runtime"),
            ("plume/internal/app/shell", "plume/internal/plugin/engine"),
            ("plume/internal/app/shell/turnctl", "plume/internal/plugin/engine"),
            ("plume/internal/app/state", f"{ci.P}/pluginapi"),
        ]
        for src, dst in positive:
            with self.subTest(positive=f"{src} -> {dst}"):
                errs = ci.check_dependency_edge(src, dst)
                self.assertEqual(errs, [], f"期望放行合法边 {src} -> {dst}，却报错: {errs}")

        negative = [
            ("plume/internal/plugin/engine", "plume/internal/infra/storage/actor"),
            ("plume/internal/plugin/engine", "plume/internal/app/state"),
            ("plume/internal/plugin/engine", "plume/internal/app/state/workflow"),
            ("plume/internal/plugin/engine", "plume/internal/app/shell/pluginui"),
            ("plume/internal/plugin/engine", "plume/internal/app/shell/turnhost/sessionops"),
            ("plume/internal/plugin/engine", "plume/internal/ui/tokens/theme"),
            ("plume/internal/plugin/engine", "github.com/egoist/mygo"),
            ("plume/internal/plugin/engine", "github.com/egoist/mygo/ui"),
            ("plume/internal/plugin/engine", "plume/internal/plugin/host"),
            ("plume/internal/app/state", "plume/internal/plugin/engine"),
            ("plume/internal/app/chat/composer", "plume/internal/plugin/engine"),
        ]
        for src, dst in negative:
            with self.subTest(negative=f"{src} -> {dst}"):
                errs = ci.check_dependency_edge(src, dst)
                self.assertTrue(errs, f"期望拒绝越界/GUI 边 {src} -> {dst}，但被放行")

    def test_capext_sshhost_boundary_and_zero_gui(self):
        sshhost = "plume/internal/plugin/runtime/capext/sshhost"
        self.assertTrue(ci.is_zero_gui_package(sshhost))
        self.assertEqual(ci.classify_package(sshhost), ("B", "plugin/runtime", "capext/sshhost"))

        positive = [
            ("plume/internal/plugin/runtime/capext", sshhost),
            ("plume/internal/app/shell", sshhost),
            (sshhost, f"{ci.P}/pluginapi"),
            (sshhost, "plume/internal/infra/storage/atomicfile"),
            (sshhost, "plume/internal/infra/storage/vault"),
            (sshhost, "plume/internal/infra/redact"),
        ]
        for src, dst in positive:
            with self.subTest(positive=f"{src} -> {dst}"):
                errs = ci.check_dependency_edge(src, dst)
                self.assertEqual(errs, [], f"期望放行合法边 {src} -> {dst}，却报错: {errs}")

        negative = [
            (sshhost, "plume/internal/plugin/runtime"),
            (sshhost, "plume/internal/plugin/runtime/capext"),
            (sshhost, "plume/internal/plugin/runtime/capimpl"),
            (sshhost, "plume/internal/plugin/runtime/extproviders"),
            (sshhost, "plume/internal/app/state"),
            (sshhost, "plume/internal/app/shell"),
            (sshhost, "plume/internal/ui/tokens/theme"),
            (sshhost, "plume/internal/ui/engines/pluginsurface"),
            (sshhost, f"{ci.P}/pluginsdk"),
            (sshhost, "github.com/egoist/mygo"),
            (sshhost, "github.com/egoist/mygo/ui"),
            ("plume/internal/plugin/runtime", sshhost),
            ("plume/internal/plugin/builtin/ops/ssh", sshhost),
        ]
        for src, dst in negative:
            with self.subTest(negative=f"{src} -> {dst}"):
                errs = ci.check_dependency_edge(src, dst)
                self.assertTrue(errs, f"期望拒绝越界/逆向/GUI 边 {src} -> {dst}，但被放行")

    def test_capext_scheduled_boundary_and_zero_gui(self):
        sched = "plume/internal/plugin/runtime/capext/scheduled"
        self.assertTrue(ci.is_zero_gui_package(sched))
        self.assertEqual(ci.classify_package(sched), ("B", "plugin/runtime", "capext/scheduled"))

        positive = [
            ("plume/internal/plugin/runtime/capext", sched),
            ("plume/internal/app/shell/pluginops/collab", sched),
            (sched, f"{ci.P}/pluginapi"),
            (sched, "plume/internal/infra/storage/jsonstore"),
        ]
        for src, dst in positive:
            with self.subTest(positive=f"{src} -> {dst}"):
                errs = ci.check_dependency_edge(src, dst)
                self.assertEqual(errs, [], f"期望放行合法边 {src} -> {dst}，却报错: {errs}")

        negative = [
            (sched, "plume/internal/plugin/runtime"),
            (sched, "plume/internal/plugin/runtime/capext"),
            (sched, "plume/internal/plugin/runtime/capimpl"),
            (sched, "plume/internal/app/state"),
            (sched, "plume/internal/app/shell"),
            (sched, "github.com/egoist/mygo/ui"),
            ("plume/internal/plugin/builtin/scheduled", sched),
        ]
        for src, dst in negative:
            with self.subTest(negative=f"{src} -> {dst}"):
                errs = ci.check_dependency_edge(src, dst)
                self.assertTrue(errs, f"期望拒绝越界/逆向/GUI 边 {src} -> {dst}，但被放行")

    def test_retired_shell_builtin_permanently_forbidden(self):
        # 1. TIER_B_SAME_DOMAIN_DAG["app/shell"] 严禁残留 builtin 节点或边。
        shell_dag = ci.TIER_B_SAME_DOMAIN_DAG["app/shell"]
        self.assertNotIn("builtin", shell_dag)
        for src, targets in shell_dag.items():
            for t in targets:
                self.assertFalse(
                    t == "builtin" or t.startswith("builtin/"),
                    f"app/shell 同域 DAG 仍残留已退役 builtin 目标: {src} -> {t}",
                )

        # 2. classify_package 永久拒绝 internal/app/shell/builtin 及其任意子包。
        retired_pkgs = (
            "plume/internal/app/shell/builtin",
            "plume/internal/app/shell/builtin/ops/demo",
        )
        for pkg in retired_pkgs:
            self.assertIsNone(ci.classify_package(pkg), f"已退役包不应被归类放行: {pkg}")
            pkg_errs, _ = ci.check_package_object(
                {
                    "ImportPath": pkg,
                    "Module": {"Path": "plume"},
                    "GoFiles": ["legacy.go"],
                    "Imports": [],
                },
                "plume",
            )
            self.assertTrue(pkg_errs, f"已退役包 {pkg} 存在时必须明确拦截")
            self.assertIn("已永久退役", pkg_errs[0])

        # 3. 任何壳层或外部包导入已退役目录，或已退役目录自身发出任意导入边，均必须被明确拦截。
        forbidden_edges = [
            ("plume/internal/app/shell", "plume/internal/app/shell/builtin"),
            ("plume/internal/app/shell", "plume/internal/app/shell/builtin/ops/demo"),
            ("plume/internal/app/shell/turnctl", "plume/internal/app/shell/builtin"),
            ("plume/internal/app/shell/sessionctl", "plume/internal/app/shell/builtin"),
            ("plume/internal/app/shell/builtin", "plume/internal/app/shell/builtin/ops/demo"),
            ("plume/internal/app/shell/builtin/ops/demo", "plume/internal/infra/locales"),
            ("plume/internal/plugin/engine", "plume/internal/app/shell/builtin"),
        ]
        for src, dst in forbidden_edges:
            with self.subTest(edge=f"{src} -> {dst}"):
                errs = ci.check_dependency_edge(src, dst)
                self.assertTrue(errs, f"期望永久拦截已退役 shell/builtin 边 {src} -> {dst}")
                self.assertIn("已永久退役", errs[0])

    def test_desktop_bridge_web_boundary(self):
        web_pkg = "plume/internal/app/desktop/bridge/web"
        self.assertEqual(ci.classify_package(web_pkg), ("B", "app/desktop", "bridge/web"))
        self.assertFalse(ci.is_zero_gui_package(web_pkg))

        positive = [
            ("plume/internal/app/shell", web_pkg),
            (web_pkg, "plume/internal/infra/storage/atomicfile"),
            (web_pkg, "plume/internal/infra/storage/jsonstore"),
            (web_pkg, "plume/internal/infra/storage/sqlitedb"),
            (web_pkg, "plume/internal/infra/storage/actor"),
            (web_pkg, "plume/internal/core/workspace"),
            (web_pkg, "plume/internal/core/agent/runtime/websearch"),
            (web_pkg, "plume/internal/app/state/kit"),
            (web_pkg, "github.com/egoist/mygo"),
        ]
        for src, dst in positive:
            with self.subTest(positive=f"{src} -> {dst}"):
                errs = ci.check_dependency_edge(src, dst)
                self.assertEqual(errs, [], f"期望放行合法边 {src} -> {dst}，却报错: {errs}")

        negative = [
            (web_pkg, "plume/internal/app/shell"),
            (web_pkg, "plume/internal/plugin/host"),
            (web_pkg, f"{ci.P}/pluginsdk"),
            (web_pkg, "plume/internal/plugin/builtin/web/browser"),
            (web_pkg, "plume/internal/plugin/builtin/web/preview"),
            (web_pkg, "plume/internal/app/panel/git"),
            (web_pkg, "plume/internal/app/desktop/bridge"),
            (web_pkg, "plume/internal/app/desktop/stage"),
            (web_pkg, "github.com/egoist/mygo/plugins/sqlite"),
            ("plume/internal/app/chat/composer", web_pkg),
            ("plume/internal/app/panel/git", web_pkg),
            ("plume/internal/plugin/builtin/web/browser", web_pkg),
        ]
        for src, dst in negative:
            with self.subTest(negative=f"{src} -> {dst}"):
                errs = ci.check_dependency_edge(src, dst)
                self.assertTrue(errs, f"期望拒绝非法/越界边 {src} -> {dst}，但被放行")

    def test_panel_frame_and_six_leaves_zero_mutual_imports(self):
        frame_pkg = "plume/internal/app/panel/frame"
        frame_subs = (
            "plume/internal/app/panel/frame/startpane",
            "plume/internal/app/panel/frame/diagnostics",
        )
        direct_leaves = (
            "plume/internal/app/panel/terminal",
            "plume/internal/app/panel/files",
            "plume/internal/app/panel/preview",
            "plume/internal/app/panel/git",
            "plume/internal/app/panel/plan",
        )

        # 1. panel/frame 可单向组合 5 个直连页签叶子及其 frame/* 子包；shell 可装配全部 5 叶子与 panel/frame。
        for dst in (*direct_leaves, *frame_subs):
            with self.subTest(frame_positive=f"{frame_pkg} -> {dst}"):
                self.assertEqual(ci.check_dependency_edge(frame_pkg, dst), [])
        for dst in (frame_pkg, *direct_leaves):
            with self.subTest(shell_positive=f"shell -> {dst}"):
                self.assertEqual(ci.check_dependency_edge("plume/internal/app/shell", dst), [])

        # 2. 五个叶子面板包彼此严格零互引（20 条有向边全拒）。
        for src in direct_leaves:
            for dst in direct_leaves:
                if src == dst:
                    continue
                with self.subTest(leaf_cross=f"{src} -> {dst}"):
                    errs = ci.check_dependency_edge(src, dst)
                    self.assertTrue(errs, f"期望拒绝叶子面板横向互引 {src} -> {dst}")
                    self.assertIn("禁止横向互引或反引框架", errs[0])

        # 3. 五个叶子面板严禁反引 panel/frame 或 frame/*；frame/* 子包同样禁止反引框架、互引或直引叶子。
        for leaf in direct_leaves:
            for dst in (frame_pkg, *frame_subs):
                with self.subTest(leaf_reverse=f"{leaf} -> {dst}"):
                    errs = ci.check_dependency_edge(leaf, dst)
                    self.assertTrue(errs, f"期望拒绝叶子反引框架 {leaf} -> {dst}")
                    self.assertIn("禁止横向互引或反引框架", errs[0])
        for sub in frame_subs:
            for dst in (frame_pkg, *direct_leaves, *(s for s in frame_subs if s != sub)):
                with self.subTest(sub_forbidden=f"{sub} -> {dst}"):
                    errs = ci.check_dependency_edge(sub, dst)
                    self.assertTrue(errs, f"期望拒绝 frame 子包越界边 {sub} -> {dst}")

        # 4. 保持只降不升：panel 域禁横引其他业务域。
        for src in (frame_pkg, *direct_leaves):
            for other_dom in (
                "plume/internal/app/chat/composer",
                "plume/internal/app/desktop/windows",
                "plume/internal/app/settings/dialog",
                "plume/internal/app/sidebar/rail",
            ):
                with self.subTest(domain_cross=f"{src} -> {other_dom}"):
                    self.assertTrue(ci.check_dependency_edge(src, other_dom))


class TestPerPlatformTransitiveChecks(unittest.TestCase):
    def test_clean_and_e2e_deps_reject_esbuild_on_any_platform(self):
        for plat in ("darwin", "linux", "windows"):
            clean_errs = ci.check_clean_deps(
                ["fmt", "plume/internal/app/shell", "github.com/evanw/esbuild/pkg/api"],
                plat,
            )
            self.assertTrue(clean_errs)
            self.assertIn("esbuild", clean_errs[0])
            self.assertIn(plat, clean_errs[0])

            e2e_errs = ci.check_e2e_deps(
                ["fmt", ci.AUTOMATION_PKG, "github.com/evanw/esbuild/pkg/api"],
                plat,
            )
            self.assertTrue(e2e_errs)
            self.assertIn("esbuild", e2e_errs[0])
            self.assertIn(plat, e2e_errs[0])

        self.assertEqual(ci.check_clean_deps(["fmt", "plume/internal/app/shell"], "windows"), [])
        self.assertEqual(ci.check_e2e_deps(["fmt", ci.AUTOMATION_PKG], "linux"), [])

    def test_approved_builtin_contract_plugin_sdk_whitelist(self):
        approved_pkg = "plume/internal/plugin/builtin/demo/contract"
        unapproved_pkg = "plume/internal/plugin/builtin/demo/legacy"
        sdk = f"{ci.P}/pluginsdk"
        api = f"{ci.P}/pluginapi"
        ui_schema = f"{ci.P}/uischema"

        # 白名单为空时：内置包导入 pluginsdk 与桌面/E2E 传递依赖中的 pluginsdk 均必须拦截。
        with mock.patch.object(ci, "APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS", frozenset()):
            self.assertTrue(ci.check_dependency_edge(approved_pkg, sdk))
            for plat in ("darwin", "linux", "windows"):
                self.assertTrue(ci.check_clean_deps(["fmt", sdk], plat))
                self.assertTrue(ci.check_e2e_deps(["fmt", ci.AUTOMATION_PKG, sdk], plat))

        # 仅当目标内置包进入白名单时，允许其直引 pluginsdk/pluginapi/uischema，并放行桌面/E2E 传递依赖中的 pluginsdk。
        with mock.patch.object(ci, "APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS", frozenset({approved_pkg})):
            for dep in (sdk, api, ui_schema):
                self.assertEqual(ci.check_dependency_edge(approved_pkg, dep), [])

            # 未入白名单的内置包、plugin/host、internal/app、internal/ui 仍严禁直引 pluginsdk。
            for forbidden_src in (
                unapproved_pkg,
                "plume/internal/plugin/host",
                "plume/internal/app/shell",
                "plume/internal/app/settings/dialog",
                "plume/internal/ui/atoms/action",
            ):
                self.assertTrue(
                    ci.check_dependency_edge(forbidden_src, sdk),
                    f"期望拒绝 {forbidden_src} -> {sdk}",
                )

            # 即使白名单包也禁止引用 plugintest、plugin/host 或 GUI 库。
            self.assertTrue(ci.check_dependency_edge(approved_pkg, f"{ci.P}/pluginsdk/plugintest"))
            self.assertTrue(ci.check_dependency_edge(approved_pkg, "plume/internal/plugin/host"))
            self.assertTrue(ci.check_dependency_edge(approved_pkg, "github.com/egoist/mygo/ui"))

            # 桌面/E2E 传递依赖放行 pluginsdk，但仍拦截 fixture、esbuild 与非 e2e 的 automation。
            for plat in ("darwin", "linux", "windows"):
                self.assertEqual(ci.check_clean_deps(["fmt", sdk], plat), [])
                self.assertEqual(ci.check_e2e_deps(["fmt", ci.AUTOMATION_PKG, sdk], plat), [])
                self.assertTrue(ci.check_clean_deps(["fmt", sdk, ci.FIXTURE_ROOT], plat))
                self.assertTrue(ci.check_clean_deps(["fmt", sdk, ci.AUTOMATION_PKG], plat))
                self.assertTrue(ci.check_clean_deps(["fmt", sdk, "github.com/evanw/esbuild/pkg/api"], plat))
                self.assertTrue(ci.check_e2e_deps(["fmt", ci.AUTOMATION_PKG, sdk, ci.FIXTURE_ROOT], plat))
                self.assertTrue(
                    ci.check_e2e_deps(["fmt", ci.AUTOMATION_PKG, sdk, "github.com/evanw/esbuild/pkg/api"], plat)
                )

        # 非 internal/plugin/builtin/** 包即便被误填入白名单，也绝不能绕过 host/app/ui 禁引 pluginsdk 红线。
        with mock.patch.object(
            ci,
            "APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS",
            frozenset({"plume/internal/plugin/host", "plume/internal/app/shell", "plume/internal/ui/atoms/action"}),
        ):
            self.assertTrue(ci.check_dependency_edge("plume/internal/plugin/host", sdk))
            self.assertTrue(ci.check_dependency_edge("plume/internal/app/shell", sdk))
            self.assertTrue(ci.check_dependency_edge("plume/internal/ui/atoms/action", sdk))

    def test_registered_builtin_contract_plugins(self):
        sdk = f"{ci.P}/pluginsdk"
        api = f"{ci.P}/pluginapi"
        ui_schema = f"{ci.P}/uischema"
        expected = frozenset({
            "plume/internal/plugin/builtin/collab/review",
            "plume/internal/plugin/builtin/collab/sessions",
            "plume/internal/plugin/builtin/collab/sidechat",
            "plume/internal/plugin/builtin/collab/spawnsession",
            "plume/internal/plugin/builtin/collab/subagents",
            "plume/internal/plugin/builtin/ops/image",
            "plume/internal/plugin/builtin/ops/sessioncards",
            "plume/internal/plugin/builtin/ops/ssh",
            "plume/internal/plugin/builtin/ops/usage",
            "plume/internal/plugin/builtin/scheduled",
            "plume/internal/plugin/builtin/vcs/pullrequests",
            "plume/internal/plugin/builtin/vcs/worktree",
            "plume/internal/plugin/builtin/web/browser",
            "plume/internal/plugin/builtin/web/preview",
        })
        self.assertEqual(ci.APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS, expected)
        for pkg in sorted(expected):
            for dep in (sdk, api, ui_schema):
                self.assertEqual(ci.check_dependency_edge(pkg, dep), [])
            self.assertTrue(ci.check_dependency_edge(pkg, f"{ci.P}/pluginsdk/plugintest"))
            self.assertTrue(ci.check_dependency_edge(pkg, "plume/internal/plugin/host"))
            self.assertTrue(ci.check_dependency_edge(pkg, "plume/internal/plugin/runtime/capext/sshhost"))
            self.assertTrue(ci.check_dependency_edge(pkg, "plume/internal/app/desktop/bridge/web"))
            self.assertTrue(ci.check_dependency_edge(pkg, "plume/internal/infra/locales"))
            self.assertTrue(ci.check_dependency_edge(pkg, "plume/internal/infra/storage/vault"))
            self.assertTrue(ci.check_dependency_edge(pkg, "plume/internal/core/session"))
            self.assertTrue(ci.check_dependency_edge(pkg, "plume/internal/app/shell"))
            self.assertTrue(ci.check_dependency_edge(pkg, "github.com/egoist/mygo/ui"))
            self.assertTrue(ci.check_dependency_edge(pkg, "github.com/egoist/mygo/plugins/sqlite"))
        # 未登记的非纯契约内置包仍严禁直引 pluginsdk。
        self.assertTrue(ci.check_dependency_edge("plume/internal/plugin/builtin/documents", sdk))
        self.assertTrue(ci.check_dependency_edge("plume/internal/plugin/builtin/unlisted/legacy", sdk))

    def test_builtin_contract_plugin_pkgs_bidirectional_tightness(self):
        sdk = f"{ci.P}/pluginsdk"
        api = f"{ci.P}/pluginapi"

        # 精确匹配 14 个纯契约内置包（+ 纯后端工具库 documents 与 pkg/pluginsdk/plugintest）必须 PASS。
        base_seen = set(ci.APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS) | {
            "plume/internal/plugin/builtin/documents",
            f"{ci.P}/pluginsdk/plugintest",
        }
        base_union = {pkg: {sdk} for pkg in ci.APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS}
        base_union["plume/internal/plugin/builtin/documents"] = set()
        base_union[f"{ci.P}/pluginsdk/plugintest"] = {sdk, api}

        errs_ok, failed_ok = ci.check_builtin_contract_plugin_pkgs(base_seen, base_union)
        self.assertEqual(errs_ok, [])
        self.assertEqual(failed_ok, set())

        # 反向 1：缺少实际包（幽灵条目）-> FAIL。
        missing_pkg = "plume/internal/plugin/builtin/ops/usage"
        errs_ghost, _ = ci.check_builtin_contract_plugin_pkgs(base_seen - {missing_pkg}, base_union)
        self.assertTrue(errs_ghost)
        self.assertIn("幽灵包", errs_ghost[0])
        self.assertIn(missing_pkg, errs_ghost[0])

        # 反向 2：包存在但未导入 pkg/pluginsdk（过期残留条目）-> FAIL。
        stale_pkg = "plume/internal/plugin/builtin/scheduled"
        stale_union = {k: set(v) for k, v in base_union.items()}
        stale_union[stale_pkg] = {api}
        errs_stale, failed_stale = ci.check_builtin_contract_plugin_pkgs(base_seen, stale_union)
        self.assertTrue(errs_stale)
        self.assertIn("过期残留", errs_stale[0])
        self.assertIn(stale_pkg, errs_stale[0])
        self.assertIn(stale_pkg, failed_stale)

        # 正向：仓库新增未批准导入 pkg/pluginsdk 的 internal 包 -> FAIL。
        extra_pkg = "plume/internal/plugin/builtin/extra"
        extra_seen = base_seen | {extra_pkg}
        extra_union = {k: set(v) for k, v in base_union.items()}
        extra_union[extra_pkg] = {sdk}
        errs_extra, failed_extra = ci.check_builtin_contract_plugin_pkgs(extra_seen, extra_union)
        self.assertTrue(errs_extra)
        self.assertIn("APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS", errs_extra[0])
        self.assertIn(extra_pkg, errs_extra[0])
        self.assertIn(extra_pkg, failed_extra)

    def test_e2e_deps_require_exact_one_automation(self):
        errs_zero = ci.check_e2e_deps(["fmt", "plume/internal/app/shell"], "linux")
        self.assertTrue(errs_zero)
        self.assertIn("期望计数为 1", errs_zero[0])

        errs_two = ci.check_e2e_deps(["fmt", ci.AUTOMATION_PKG, ci.AUTOMATION_PKG], "windows")
        self.assertTrue(errs_two)
        self.assertIn("期望计数为 1", errs_two[0])

    def test_host_deps_nonempty_per_platform(self):
        errs_empty = ci.check_host_deps([], "windows")
        self.assertTrue(errs_empty)
        self.assertIn("为空", errs_empty[0])
        self.assertIn("windows", errs_empty[0])

        errs_ok = ci.check_host_deps(
            [
                {"ImportPath": "plume/internal/plugin/host", "Standard": False},
                {"ImportPath": "fmt", "Standard": True},
            ],
            "windows",
        )
        self.assertEqual(errs_ok, [])

    def test_pkg_deps_pure_stdlib_per_platform(self):
        errs_empty = ci.check_pkg_deps([], "linux")
        self.assertTrue(errs_empty)

        errs_nonstd = ci.check_pkg_deps(
            [
                {"ImportPath": f"{ci.P}/pluginapi", "Standard": False},
                {"ImportPath": "golang.org/x/sys/windows", "Standard": False},
            ],
            "windows",
        )
        self.assertTrue(errs_nonstd)
        self.assertIn("windows", errs_nonstd[0])

    def test_main_enforces_single_platform_failure_in_three_os_run(self):
        with tempfile.TemporaryDirectory() as tmp:
            def write_json_stream(name: str, objs: list[dict]) -> str:
                path = os.path.join(tmp, name)
                with open(path, "w", encoding="utf-8") as f:
                    for obj in objs:
                        f.write(json.dumps(obj) + "\n")
                return path

            def write_lines(name: str, lines: list[str]) -> str:
                path = os.path.join(tmp, name)
                with open(path, "w", encoding="utf-8") as f:
                    f.write("\n".join(lines) + ("\n" if lines else ""))
                return path

            root_objs = [
                {
                    "ImportPath": pkg,
                    "Module": {"Path": "plume"},
                    "GoFiles": ["a.go"],
                    "Imports": sorted(deps),
                }
                for pkg, deps in sorted(ci.ALLOWED_MATRIX.items())
                if pkg not in ci.SDK_PKGS
            ] + [
                {
                    "ImportPath": pkg,
                    "Module": {"Path": "plume"},
                    "GoFiles": ["server.go"],
                    "Imports": [f"{ci.P}/pluginsdk"],
                }
                for pkg in sorted(ci.APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS)
            ] + [
                {
                    "ImportPath": "plume/internal/plugin/builtin/documents",
                    "Module": {"Path": "plume"},
                    "GoFiles": ["docs.go"],
                    "Imports": [],
                }
            ]
            pkg_objs = [
                {
                    "ImportPath": pkg,
                    "Module": {"Path": ci.P},
                    "GoFiles": ["a.go"],
                    "Imports": sorted(deps),
                }
                for pkg, deps in sorted(ci.ALLOWED_MATRIX.items())
                if pkg in ci.SDK_PKGS
            ]
            pkg_deps_objs = [{"ImportPath": p, "Standard": False} for p in sorted(ci.SDK_PKGS)] + [
                {"ImportPath": "fmt", "Standard": True}
            ]
            host_deps_objs = [
                {"ImportPath": "plume/internal/plugin/host", "Standard": False},
                {"ImportPath": "fmt", "Standard": True},
            ]
            fixture_deps_objs = [
                {"ImportPath": ci.FIXTURE_ROOT, "Standard": False},
                {"ImportPath": f"{ci.P}/pluginsdk", "Standard": False},
                {"ImportPath": "fmt", "Standard": True},
            ]
            e2e_root_objs = [
                {
                    "ImportPath": "plume",
                    "Module": {"Path": "plume"},
                    "GoFiles": ["main.go", "automation_e2e.go"],
                    "Imports": ["plume/internal/app/shell", ci.AUTOMATION_PKG],
                }
            ]

            for plat in ("darwin", "linux", "windows"):
                write_json_stream(f"root-pkgs-{plat}.json", root_objs)
                write_json_stream(f"pkg-pkgs-{plat}.json", pkg_objs)
                write_json_stream(f"pkg-deps-{plat}.json", pkg_deps_objs)
                write_json_stream(f"pluginhost-deps-{plat}.json", host_deps_objs)
                write_lines(f"root-clean-deps-{plat}.txt", ["fmt", "plume/internal/app/shell"])
                write_lines(f"root-e2e-deps-{plat}.txt", ["fmt", ci.AUTOMATION_PKG])
                write_json_stream(f"root-e2e-{plat}.json", e2e_root_objs)

            pkg_mods = write_lines("pkg-mods.txt", [ci.P])
            fixture_deps = write_json_stream("fixture-deps.json", fixture_deps_objs)

            argv = [
                os.path.join(tmp, "root-pkgs-darwin.json"),
                os.path.join(tmp, "pkg-pkgs-darwin.json"),
                os.path.join(tmp, "pkg-deps-darwin.json"),
                pkg_mods,
                os.path.join(tmp, "pluginhost-deps-darwin.json"),
                fixture_deps,
                os.path.join(tmp, "root-clean-deps-darwin.txt"),
                os.path.join(tmp, "root-e2e-deps-darwin.txt"),
                os.path.join(tmp, "root-e2e-darwin.json"),
                "--extra-root-json", os.path.join(tmp, "root-pkgs-linux.json"),
                "--extra-root-json", os.path.join(tmp, "root-pkgs-windows.json"),
                "--extra-pkg-json", os.path.join(tmp, "pkg-pkgs-linux.json"),
                "--extra-pkg-json", os.path.join(tmp, "pkg-pkgs-windows.json"),
                "--extra-pkg-deps", os.path.join(tmp, "pkg-deps-linux.json"),
                "--extra-pkg-deps", os.path.join(tmp, "pkg-deps-windows.json"),
                "--extra-host-deps", os.path.join(tmp, "pluginhost-deps-linux.json"),
                "--extra-host-deps", os.path.join(tmp, "pluginhost-deps-windows.json"),
                "--extra-clean-deps", os.path.join(tmp, "root-clean-deps-linux.txt"),
                "--extra-clean-deps", os.path.join(tmp, "root-clean-deps-windows.txt"),
                "--extra-e2e-deps", os.path.join(tmp, "root-e2e-deps-linux.txt"),
                "--extra-e2e-deps", os.path.join(tmp, "root-e2e-deps-windows.txt"),
                "--extra-e2e-root-json", os.path.join(tmp, "root-e2e-linux.json"),
                "--extra-e2e-root-json", os.path.join(tmp, "root-e2e-windows.json"),
            ]

            buf_out, buf_err = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(buf_out), contextlib.redirect_stderr(buf_err):
                rc_ok = ci.main(argv)
            self.assertEqual(rc_ok, 0, f"三端全合法用例应返回 0，stderr={buf_err.getvalue()}")

            # 仅让 windows 端 clean_deps 混入 esbuild，确认按平台独立拦截。
            write_lines("root-clean-deps-windows.txt", ["fmt", "github.com/evanw/esbuild/pkg/api"])
            buf_out, buf_err = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(buf_out), contextlib.redirect_stderr(buf_err):
                rc_bad = ci.main(argv)
            self.assertEqual(rc_bad, 1)
            self.assertIn("[windows]", buf_err.getvalue())
            self.assertIn("esbuild", buf_err.getvalue())

            # 恢复 clean_deps，仅让 linux 端 host_deps 为空，确认单平台空输出拦截。
            write_lines("root-clean-deps-windows.txt", ["fmt", "plume/internal/app/shell"])
            write_json_stream("pluginhost-deps-linux.json", [])
            buf_out, buf_err = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(buf_out), contextlib.redirect_stderr(buf_err):
                rc_empty_host = ci.main(argv)
            self.assertEqual(rc_empty_host, 1)
            self.assertIn("[linux]", buf_err.getvalue())
            self.assertIn("为空", buf_err.getvalue())

            # 恢复 host_deps，仅让 windows 端 e2e_deps 缺少 automation，确认单平台计数断言拦截。
            write_json_stream("pluginhost-deps-linux.json", host_deps_objs)
            write_lines("root-e2e-deps-windows.txt", ["fmt", "plume/internal/app/shell"])
            buf_out, buf_err = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(buf_out), contextlib.redirect_stderr(buf_err):
                rc_bad_auto = ci.main(argv)
            self.assertEqual(rc_bad_auto, 1)
            self.assertIn("[windows]", buf_err.getvalue())
            self.assertIn("期望计数为 1", buf_err.getvalue())

            # 恢复 e2e_deps，若三端均缺失任一 APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS，main() 必须双向紧致拦截。
            write_lines("root-e2e-deps-windows.txt", ["fmt", ci.AUTOMATION_PKG])
            missing_contract = "plume/internal/plugin/builtin/ops/usage"
            trimmed_root = [o for o in root_objs if o["ImportPath"] != missing_contract]
            for plat in ("darwin", "linux", "windows"):
                write_json_stream(f"root-pkgs-{plat}.json", trimmed_root)
            buf_out, buf_err = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(buf_out), contextlib.redirect_stderr(buf_err):
                rc_ghost_contract = ci.main(argv)
            self.assertEqual(rc_ghost_contract, 1)
            self.assertIn("幽灵包", buf_err.getvalue())
            self.assertIn(missing_contract, buf_err.getvalue())

    def test_derive_from_json_mode_matches_explicit_assertions(self):
        with tempfile.TemporaryDirectory() as tmp:
            def write_json_stream(name: str, objs: list[dict]) -> str:
                path = os.path.join(tmp, name)
                with open(path, "w", encoding="utf-8") as f:
                    for obj in objs:
                        f.write(json.dumps(obj) + "\n")
                return path

            def write_lines(name: str, lines: list[str]) -> str:
                path = os.path.join(tmp, name)
                with open(path, "w", encoding="utf-8") as f:
                    f.write("\n".join(lines) + ("\n" if lines else ""))
                return path

            root_objs = [
                {
                    "ImportPath": pkg,
                    "Module": {"Path": "plume"},
                    "GoFiles": ["a.go"],
                    "Imports": sorted(deps),
                    **({"Deps": ["fmt", "plume/internal/app/shell"]} if pkg == "plume" else {}),
                }
                for pkg, deps in sorted(ci.ALLOWED_MATRIX.items())
                if pkg not in ci.SDK_PKGS
            ] + [
                {
                    "ImportPath": pkg,
                    "Module": {"Path": "plume"},
                    "GoFiles": ["server.go"],
                    "Imports": [f"{ci.P}/pluginsdk"],
                }
                for pkg in sorted(ci.APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS)
            ] + [
                {
                    "ImportPath": "plume/internal/plugin/builtin/documents",
                    "Module": {"Path": "plume"},
                    "GoFiles": ["docs.go"],
                    "Imports": [],
                }
            ]
            pkg_deps_objs = [
                {
                    "ImportPath": pkg,
                    "Module": {"Path": ci.P},
                    "Standard": False,
                    "GoFiles": ["a.go"],
                    "Imports": sorted(ci.ALLOWED_MATRIX[pkg]),
                }
                for pkg in sorted(ci.SDK_PKGS)
            ] + [{"ImportPath": "fmt", "Standard": True}]
            host_deps_objs = [
                {"ImportPath": "plume/internal/plugin/host", "Standard": False},
                {"ImportPath": "fmt", "Standard": True},
            ]
            fixture_deps_objs = [
                {"ImportPath": ci.FIXTURE_ROOT, "Standard": False},
                {"ImportPath": f"{ci.P}/pluginsdk", "Standard": False},
                {"ImportPath": "fmt", "Standard": True},
            ]
            e2e_root_objs = [
                {
                    "ImportPath": "plume",
                    "Module": {"Path": "plume"},
                    "GoFiles": ["main.go", "automation_e2e.go"],
                    "Imports": ["plume/internal/app/shell", ci.AUTOMATION_PKG],
                    "Deps": ["fmt", "plume/internal/app/shell", ci.AUTOMATION_PKG],
                }
            ]

            for plat in ("darwin", "linux", "windows"):
                write_json_stream(f"root-pkgs-{plat}.json", root_objs)
                write_json_stream(f"pkg-deps-{plat}.json", pkg_deps_objs)
                write_json_stream(f"pluginhost-deps-{plat}.json", host_deps_objs)
                write_json_stream(f"root-e2e-{plat}.json", e2e_root_objs)

            pkg_mods = write_lines("pkg-mods.txt", [ci.P])
            fixture_deps = write_json_stream("fixture-deps.json", fixture_deps_objs)

            argv = [
                os.path.join(tmp, "root-pkgs-darwin.json"),
                "-",
                os.path.join(tmp, "pkg-deps-darwin.json"),
                pkg_mods,
                os.path.join(tmp, "pluginhost-deps-darwin.json"),
                fixture_deps,
                "-",
                "-",
                os.path.join(tmp, "root-e2e-darwin.json"),
                "--derive-from-json",
                "--extra-root-json", os.path.join(tmp, "root-pkgs-linux.json"),
                "--extra-root-json", os.path.join(tmp, "root-pkgs-windows.json"),
                "--extra-pkg-deps", os.path.join(tmp, "pkg-deps-linux.json"),
                "--extra-pkg-deps", os.path.join(tmp, "pkg-deps-windows.json"),
                "--extra-host-deps", os.path.join(tmp, "pluginhost-deps-linux.json"),
                "--extra-host-deps", os.path.join(tmp, "pluginhost-deps-windows.json"),
                "--extra-e2e-root-json", os.path.join(tmp, "root-e2e-linux.json"),
                "--extra-e2e-root-json", os.path.join(tmp, "root-e2e-windows.json"),
            ]

            buf_out, buf_err = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(buf_out), contextlib.redirect_stderr(buf_err):
                rc_ok = ci.main(argv)
            self.assertEqual(rc_ok, 0, f"--derive-from-json 三端合法用例应返回 0，stderr={buf_err.getvalue()}")

            # 验证派生模式下 windows clean_deps 混入 esbuild 同样被拦截。
            bad_win_root = [
                ({**o, "Deps": ["fmt", "github.com/evanw/esbuild/pkg/api"]} if o["ImportPath"] == "plume" else o)
                for o in root_objs
            ]
            write_json_stream("root-pkgs-windows.json", bad_win_root)
            buf_out, buf_err = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(buf_out), contextlib.redirect_stderr(buf_err):
                rc_bad = ci.main(argv)
            self.assertEqual(rc_bad, 1)
            self.assertIn("[windows]", buf_err.getvalue())
            self.assertIn("esbuild", buf_err.getvalue())

    def test_pluginops_dag_and_cross_domain_boundaries(self):
        # G002: 17 条正向新增同域边（L001-L017）逐条通过。
        self.assertEqual(len(ci.PLUGINOPS_REQUIRED_EDGES), 17)
        for src, dst in ci.PLUGINOPS_REQUIRED_EDGES:
            with self.subTest(positive_edge=f"{src} -> {dst}"):
                self.assertEqual(ci.check_dependency_edge(src, dst), [])

        # G003: 五个叶子两两互引（20 条边）全部被拒。
        leaves = sorted(ci.PLUGINOPS_LEAF_PKGS)
        self.assertEqual(len(leaves), 5)
        for src in leaves:
            for dst in leaves:
                if src == dst:
                    continue
                with self.subTest(leaf_mutual=f"{src} -> {dst}"):
                    errs = ci.check_dependency_edge(src, dst)
                    self.assertTrue(errs, f"期望拒绝叶子互引 {src} -> {dst}")

        # G004: 反向依赖、根包回引、未登记同域边、容器含 Go 文件、第六叶子与跨域越界全部被拒。
        reverse_and_back = [
            ("plume/internal/app/shell/turnhost", "plume/internal/app/shell/pluginops/capabilities"),
            ("plume/internal/app/shell/turnhost/sessionops", "plume/internal/app/shell/pluginops/capabilities"),
            ("plume/internal/app/shell/pluginui", "plume/internal/app/shell/pluginops/actions"),
            ("plume/internal/app/shell/pluginui", "plume/internal/app/shell/pluginops/ssh"),
            ("plume/internal/app/shell/pluginui", "plume/internal/app/shell/pluginops/web"),
            ("plume/internal/app/shell/sessionctl", "plume/internal/app/shell/pluginops/collab"),
            ("plume/internal/app/shell/turnctl", "plume/internal/app/shell/pluginops/collab"),
            ("plume/internal/app/panel/git", "plume/internal/app/shell/pluginops/actions"),
            ("plume/internal/app/state", "plume/internal/app/shell/pluginops/capabilities"),
            # 根包回引
            ("plume/internal/app/shell/pluginops/capabilities", "plume/internal/app/shell"),
            ("plume/internal/app/shell/pluginops/actions", "plume/internal/app/shell"),
            ("plume/internal/app/shell/pluginops/collab", "plume/internal/app/shell"),
            ("plume/internal/app/shell/pluginops/ssh", "plume/internal/app/shell"),
            ("plume/internal/app/shell/pluginops/web", "plume/internal/app/shell"),
            # 未登记同域边
            ("plume/internal/app/shell/pluginops/capabilities", "plume/internal/app/shell/pluginui"),
            ("plume/internal/app/shell/pluginops/capabilities", "plume/internal/app/shell/sessionctl"),
            ("plume/internal/app/shell/pluginops/capabilities", "plume/internal/app/shell/turnctl"),
            ("plume/internal/app/shell/pluginops/actions", "plume/internal/app/shell/sessionctl"),
            ("plume/internal/app/shell/pluginops/actions", "plume/internal/app/shell/turnctl"),
            ("plume/internal/app/shell/pluginops/collab", "plume/internal/app/shell/pluginui"),
            ("plume/internal/app/shell/pluginops/ssh", "plume/internal/app/shell/turnhost"),
            ("plume/internal/app/shell/pluginops/ssh", "plume/internal/app/shell/sessionctl"),
            ("plume/internal/app/shell/pluginops/web", "plume/internal/app/shell/turnctl"),
            ("plume/internal/app/shell/pluginops/web", "plume/internal/app/shell/sessionctl"),
            # 五叶子最小跨域越界反例
            ("plume/internal/app/shell/pluginops/capabilities", "plume/internal/app/panel/git"),
            ("plume/internal/app/shell/pluginops/capabilities", "plume/internal/app/desktop/windows"),
            ("plume/internal/app/shell/pluginops/capabilities", "plume/internal/app/settings/providers"),
            ("plume/internal/app/shell/pluginops/actions", "plume/internal/app/chat/composer"),
            ("plume/internal/app/shell/pluginops/actions", "plume/internal/app/panel/frame"),
            ("plume/internal/app/shell/pluginops/actions", "plume/internal/app/settings/dialog"),
            ("plume/internal/app/shell/pluginops/actions", "plume/internal/app/sidebar/rail"),
            ("plume/internal/app/shell/pluginops/actions", "plume/internal/app/desktop/windows"),
            ("plume/internal/app/shell/pluginops/collab", "plume/internal/app/desktop/windows"),
            ("plume/internal/app/shell/pluginops/collab", "plume/internal/app/panel/frame"),
            ("plume/internal/app/shell/pluginops/collab", "plume/internal/app/settings/dialog"),
            ("plume/internal/app/shell/pluginops/collab", "plume/internal/app/chat/composer"),
            ("plume/internal/app/shell/pluginops/ssh", "plume/internal/app/chat/transcript"),
            ("plume/internal/app/shell/pluginops/ssh", "plume/internal/app/desktop/windows"),
            ("plume/internal/app/shell/pluginops/ssh", "plume/internal/app/panel/terminal"),
            ("plume/internal/app/shell/pluginops/ssh", "plume/internal/plugin/builtin/web/browser"),
            ("plume/internal/app/shell/pluginops/web", "plume/internal/app/chat/tools"),
            ("plume/internal/app/shell/pluginops/web", "plume/internal/app/panel/frame"),
            ("plume/internal/app/shell/pluginops/web", "plume/internal/app/settings/dialog"),
            ("plume/internal/app/shell/pluginops/web", "plume/internal/app/sidebar/sessions"),
            ("plume/internal/app/shell/pluginops/web", "plume/internal/app/desktop/windows"),
            ("plume/internal/app/shell/pluginops/web", "plume/internal/plugin/builtin/ops/ssh"),
            # 容器包与未登记第六叶子
            ("plume/internal/app/shell/pluginops", "plume/internal/infra/locales"),
            ("plume/internal/app/shell", "plume/internal/app/shell/pluginops"),
            ("plume/internal/app/shell/pluginops/extra", "plume/internal/infra/locales"),
            ("plume/internal/app/shell", "plume/internal/app/shell/pluginops/extra"),
        ]
        for src, dst in reverse_and_back:
            with self.subTest(forbidden_edge=f"{src} -> {dst}"):
                errs = ci.check_dependency_edge(src, dst)
                self.assertTrue(errs, f"期望拒绝越界边 {src} -> {dst}")

        # 合法跨域边正例
        cross_positive = [
            ("plume/internal/app/shell/pluginops/capabilities", "plume/internal/app/state"),
            ("plume/internal/app/shell/pluginops/actions", "plume/internal/app/desktop/media"),
            ("plume/internal/app/shell/pluginops/collab", "plume/internal/app/chat/transcript"),
            ("plume/internal/app/shell/pluginops/ssh", "plume/internal/plugin/builtin/ops/ssh"),
            ("plume/internal/app/shell/pluginops/web", "plume/internal/app/desktop/bridge/web"),
        ]
        for src, dst in cross_positive:
            with self.subTest(cross_positive=f"{src} -> {dst}"):
                self.assertEqual(ci.check_dependency_edge(src, dst), [])

        # 三平台并集不变量：全部 5 叶子 + 17 条边齐全通过；缺边、容器含 Go 文件、第六叶子均失败。
        full_seen = {"plume/internal/app/shell", *ci.PLUGINOPS_LEAF_PKGS}
        full_union: dict[str, set[str]] = {}
        for src, dst in ci.PLUGINOPS_REQUIRED_EDGES:
            full_union.setdefault(src, set()).add(dst)
        errs_ok, _ = ci.check_pluginops_union_invariants(full_seen, full_union, require_wired=True)
        self.assertEqual(errs_ok, [])

        errs_container, _ = ci.check_pluginops_union_invariants(full_seen | {ci.PLUGINOPS_PREFIX}, full_union, require_wired=True)
        self.assertTrue(errs_container)

        errs_extra, _ = ci.check_pluginops_union_invariants(full_seen | {"plume/internal/app/shell/pluginops/sixth"}, full_union, require_wired=True)
        self.assertTrue(errs_extra)

        missing_edge_union = {k: set(v) for k, v in full_union.items()}
        missing_edge_union["plume/internal/app/shell/pluginops/ssh"].discard("plume/internal/app/shell/pluginui")
        errs_unused, _ = ci.check_pluginops_union_invariants(full_seen, missing_edge_union, require_wired=True)
        self.assertTrue(errs_unused)


def run_cli() -> int:
    suite = unittest.defaultTestLoader.loadTestsFromModule(sys.modules[__name__])
    result = unittest.TextTestRunner(verbosity=0, stream=io.StringIO()).run(suite)
    if not result.wasSuccessful():
        for test, tb in result.failures + result.errors:
            print(f"FAIL: {test}\n{tb}", file=sys.stderr)
        return 1
    print(f"OK  check-imports 单元测试通过（{result.testsRun} 个测试项）")
    return 0


if __name__ == "__main__":
    sys.exit(run_cli())
