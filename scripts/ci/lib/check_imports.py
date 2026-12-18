#!/usr/bin/env python3
"""校验 Plume 双模块两级默认拒绝依赖门禁（Tier A 精确白名单 + 双向紧致；Tier B 显式跨域规则 + 同域 DAG）及三端传递依赖与 e2e 隔离。"""

from __future__ import annotations

import argparse
import json
import os
import sys

P = "github.com/wJiaaa/plume/pkg"
ESBUILD_PREFIX = "github.com/evanw/esbuild"
AUTOMATION_PKG = "github.com/egoist/mygo/plugins/automation"
FIXTURE_ROOT = "example.invalid/plume-fixture"
RETIRED_SHELL_BUILTIN_PREFIX = "plume/internal/app/shell/builtin"
PLUGINOPS_PREFIX = "plume/internal/app/shell/pluginops"
PLUGINOPS_LEAVES = frozenset({
    "pluginops/capabilities",
    "pluginops/actions",
    "pluginops/collab",
    "pluginops/ssh",
    "pluginops/web",
})
PLUGINOPS_LEAF_PKGS = frozenset(f"plume/internal/app/shell/{rel}" for rel in PLUGINOPS_LEAVES)
# 实施方案 L001-L017 规定的 17 条 Shell 同域新增有向边（相对 plume/internal/app/shell）。
PLUGINOPS_REQUIRED_EDGES: tuple[tuple[str, str], ...] = (
    ("plume/internal/app/shell", "plume/internal/app/shell/pluginops/capabilities"),
    ("plume/internal/app/shell", "plume/internal/app/shell/pluginops/actions"),
    ("plume/internal/app/shell", "plume/internal/app/shell/pluginops/collab"),
    ("plume/internal/app/shell", "plume/internal/app/shell/pluginops/ssh"),
    ("plume/internal/app/shell", "plume/internal/app/shell/pluginops/web"),
    ("plume/internal/app/shell/pluginops/capabilities", "plume/internal/app/shell/turnhost"),
    ("plume/internal/app/shell/pluginops/capabilities", "plume/internal/app/shell/turnhost/sessionops"),
    ("plume/internal/app/shell/pluginops/actions", "plume/internal/app/shell/pluginui"),
    ("plume/internal/app/shell/pluginops/actions", "plume/internal/app/shell/turnhost"),
    ("plume/internal/app/shell/pluginops/actions", "plume/internal/app/shell/turnhost/sessionops"),
    ("plume/internal/app/shell/pluginops/collab", "plume/internal/app/shell/sessionctl"),
    ("plume/internal/app/shell/pluginops/collab", "plume/internal/app/shell/turnctl"),
    ("plume/internal/app/shell/pluginops/collab", "plume/internal/app/shell/turnhost"),
    ("plume/internal/app/shell/pluginops/ssh", "plume/internal/app/shell/pluginui"),
    ("plume/internal/app/shell/pluginops/web", "plume/internal/app/shell/pluginui"),
    ("plume/internal/app/shell/pluginops/web", "plume/internal/app/shell/turnhost"),
    ("plume/internal/app/shell/pluginops/web", "plume/internal/app/shell/turnhost/sessionops"),
)

SDK_PKGS = frozenset({
    f"{P}/internal/manifestcheck",
    f"{P}/internal/strictjson",
    f"{P}/pluginapi",
    f"{P}/uischema",
    f"{P}/pluginsdk",
    f"{P}/pluginsdk/plugintest",
})

ALLOWED_HOST_NONSTD = frozenset({
    "plume/internal/infra/storage/atomicfile",
    "plume/internal/plugin/host",
    "plume/internal/plugin/host/capgate",
    "plume/internal/plugin/host/services",
    "plume/internal/plugin/host/steward",
    "plume/internal/plugin/host/transport",
    "plume/internal/plugin/host/trust",
    "plume/internal/plugin/host/uibatch",
    f"{P}/internal/manifestcheck",
    f"{P}/internal/strictjson",
    f"{P}/pluginapi",
    f"{P}/uischema",
})

ALLOWED_SQLITE_PKGS = frozenset({
    "plume/internal/infra/storage/sqlitedb",
    "plume/internal/plugin/builtin/documents",
})

ALLOWED_E2E_DIRECT = frozenset({
    "plume/internal/app/shell",
    AUTOMATION_PKG,
})

# 经批准的纯契约内置插件包白名单（仅限 plume/internal/plugin/builtin/**，双向紧致校验）：
# 正向：仓库中任何直接导入 pkg/pluginsdk 的 plume/internal/** 包必须属于本白名单；
# 反向：白名单每项必须实际存在于 seen_pkgs 且在三端并集中直接导入 pkg/pluginsdk（零幽灵包、零过期残留）；
# 放行白名单包直引 pkg/{pluginsdk,pluginapi,uischema}，并在非空时放行桌面普通/E2E 传递依赖中的 pkg/pluginsdk。
APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS: frozenset[str] = frozenset({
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

BIZ_DOMAINS = frozenset({"panel", "settings", "desktop", "sidebar", "chat"})
UI_TIER_RANKS = {"tokens": 0, "atoms": 1, "molecules": 2, "engines": 3}

# Tier A 精确白名单（反向紧致校验范围）：仅覆盖共享底座、公开契约、根入口、插件宿主/沙箱、L2 UI 与 state 根包。
ALLOWED_MATRIX = {
    f"{P}/internal/manifestcheck": {
        f"{P}/internal/strictjson",
    },
    f"{P}/internal/strictjson": set(),
    f"{P}/pluginapi": {
        f"{P}/internal/manifestcheck",
        f"{P}/internal/strictjson",
    },
    f"{P}/pluginsdk": {
        f"{P}/internal/manifestcheck",
        f"{P}/pluginapi",
        f"{P}/uischema",
    },
    f"{P}/pluginsdk/plugintest": {
        f"{P}/pluginapi",
        f"{P}/pluginsdk",
        f"{P}/uischema",
    },
    f"{P}/uischema": {
        f"{P}/internal/strictjson",
    },
    "plume": {
        "plume/internal/app/shell",
    },
    "plume/internal/app/state": {
        f"{P}/pluginapi",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/diagnostics",
        "plume/internal/app/state/environment",
        "plume/internal/app/state/extensions",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/pane",
        "plume/internal/app/state/prefs",
        "plume/internal/app/state/workflow",
        "plume/internal/core/agent",
        "plume/internal/core/agent/delivery",
        "plume/internal/core/agent/guard",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/agent/runtime/bgjobs",
        "plume/internal/core/agent/runtime/diagnostics",
        "plume/internal/core/agent/runtime/mcp/store",
        "plume/internal/core/agent/runtime/wakeups",
        "plume/internal/core/agent/tools/ext",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/commands/market",
        "plume/internal/core/llm",
        "plume/internal/core/llm/catalog",
        "plume/internal/core/llm/transfer",
        "plume/internal/core/providers",
        "plume/internal/core/providers/magpie",
        "plume/internal/core/session",
        "plume/internal/core/appearance",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/filechanges",
        "plume/internal/core/workspace/gitutil",
        "plume/internal/core/workspace/project",
        "plume/internal/core/workspace/project/scripts",
        "plume/internal/core/workspace/scratch",
        "plume/internal/infra/locales",
        "plume/internal/infra/storage/actor",
        "plume/internal/infra/storage/prefs",
        "plume/internal/ui/engines/markdown",
        "plume/internal/ui/engines/nativeui",
        "plume/internal/ui/engines/pluginsurface",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/infra/assets": set(),
    "plume/internal/infra/doctext": set(),
    "plume/internal/infra/locales": set(),
    "plume/internal/infra/netguard": set(),
    "plume/internal/infra/platform": {
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/infra/platform/ota": {
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/infra/storage/jsonstore",
    },
    "plume/internal/infra/platform/ota/otagen": {
        "plume/internal/infra/platform/ota",
    },
    "plume/internal/infra/platform/screencap": set(),
    "plume/internal/infra/redact": set(),
    "plume/internal/infra/storage/actor": set(),
    "plume/internal/infra/storage/applog": {
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/infra/storage/atomicfile": set(),
    "plume/internal/infra/storage/jsonstore": {
        "plume/internal/infra/storage/actor",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/infra/storage/prefs": {
        "plume/internal/infra/storage/actor",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/infra/storage/sqlitedb": {
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/infra/storage/vault": {
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/plugin/host": {
        f"{P}/pluginapi",
        f"{P}/uischema",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/plugin/host/capgate",
        "plume/internal/plugin/host/steward",
        "plume/internal/plugin/host/transport",
        "plume/internal/plugin/host/trust",
        "plume/internal/plugin/host/uibatch",
    },
    "plume/internal/plugin/host/capgate": {
        f"{P}/pluginapi",
    },
    "plume/internal/plugin/host/services": {
        f"{P}/pluginapi",
        "plume/internal/plugin/host/capgate",
    },
    "plume/internal/plugin/host/steward": {
        f"{P}/pluginapi",
    },
    "plume/internal/plugin/host/transport": {
        f"{P}/pluginapi",
        f"{P}/uischema",
        "plume/internal/plugin/host/capgate",
        "plume/internal/plugin/host/uibatch",
    },
    "plume/internal/plugin/host/trust": {
        f"{P}/pluginapi",
    },
    "plume/internal/plugin/host/uibatch": {
        f"{P}/uischema",
    },
    "plume/internal/plugin/launcher": {
        f"{P}/pluginapi",
        "plume/internal/plugin/host",
    },
    "plume/internal/ui/atoms/action": {
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/atoms/display": {
        "plume/internal/ui/atoms/edgefade",
        "plume/internal/ui/atoms/mascot",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/atoms/edgefade": set(),
    "plume/internal/ui/atoms/feedback": {
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/atoms/layout": {
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/atoms/layout/viewport": set(),
    "plume/internal/ui/atoms/mascot": {
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/atoms/primitive": {
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/engines/annotate": {
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/engines/backdrop": set(),
    "plume/internal/ui/engines/backdrop/liquidglass": {
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/engines/markdown": {
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/engines/markdown/spans",
        "plume/internal/ui/engines/markdown/syntax",
        "plume/internal/ui/engines/markdown/tail",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/engines/markdown/diagram": {
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/engines/markdown/spans": {
        "plume/internal/ui/engines/markdown/syntax",
    },
    "plume/internal/ui/engines/markdown/syntax": set(),
    "plume/internal/ui/engines/markdown/tail": set(),
    "plume/internal/ui/engines/nativeui": {
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/table",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/engines/pluginsurface": {
        f"{P}/uischema",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/edgefade",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/engines/richinput": {
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/engines/thinking": set(),
    "plume/internal/ui/molecules/agentplan": {
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/molecules/agentplan/status": {
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/mascot",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/molecules/codeview": {
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/molecules/diffstream": {
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/molecules/docgrid": {
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/molecules/table",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/molecules/form": {
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/molecules/overlay": {
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/molecules/overlay/lightbox": {
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/molecules/table": {
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/tokens/codetheme": {
        "plume/internal/infra/locales",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/tokens/icons": set(),
    "plume/internal/ui/tokens/markdownstyle": {
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/ui/tokens/motion": set(),
    "plume/internal/ui/tokens/theme": {
        "plume/internal/ui/tokens/motion",
    },
}

CORE_DOMAINS = frozenset({
    "core/agent",
    "core/commands",
    "core/llm",
    "core/providers",
    "core/session",
    "core/appearance",
    "core/workspace",
})

# Tier B 默认拒绝显式跨域允许目标域集合（未列入的目标域一律拒绝）。
TIER_B_ALLOWED_TARGET_DOMAINS: dict[str, frozenset[str]] = {
    "core/llm": frozenset({"infra"}),
    "core/session": frozenset({"infra", "core/llm"}),
    "core/providers": frozenset({"infra", "core/llm"}),
    "core/workspace": frozenset({"infra"}),
    "core/commands": frozenset({"infra", "core/workspace"}),
    "core/agent": frozenset({"infra", "core/llm", "core/session", "core/workspace", "core/commands"}),
    "core/appearance": frozenset({"infra"}),
    "plugin/builtin": frozenset({"infra"}) | CORE_DOMAINS,
    "plugin/engine": frozenset({
        "pkg:pluginapi",
        "core/agent",
        "core/llm",
        "core/session",
        "core/workspace",
        "plugin/harness",
        "plugin/runtime",
    }),
    "plugin/harness": frozenset({"infra"}) | CORE_DOMAINS,
    "plugin/cli": frozenset({"infra", "pkg:pluginapi"}),
    "plugin/runtime": frozenset({
        "infra",
        "pkg:pluginapi",
        "pkg:uischema",
        "plugin/host",
        "plugin/launcher",
    }) | CORE_DOMAINS,
    "app/state/*": frozenset({"infra", "ui", "pkg:pluginapi"}) | CORE_DOMAINS,
    "app/chat": frozenset({"infra", "ui", "app/state", "app/state/*"}) | CORE_DOMAINS,
    "app/desktop": frozenset({"infra", "ui", "app/state", "app/state/*"}) | CORE_DOMAINS,
    "app/panel": frozenset({"infra", "ui", "app/state", "app/state/*", "pkg:pluginapi"}) | CORE_DOMAINS,
    "app/settings": frozenset({"infra", "ui", "app/state", "app/state/*", "pkg:pluginapi"}) | CORE_DOMAINS,
    "app/sidebar": frozenset({"infra", "ui", "app/state", "app/state/*"}) | CORE_DOMAINS,
    "app/shell": frozenset({
        "infra",
        "ui",
        "app/state",
        "app/state/*",
        "app/chat",
        "app/desktop",
        "app/panel",
        "app/settings",
        "app/sidebar",
        "pkg:pluginapi",
        "pkg:uischema",
        "plugin/builtin",
        "plugin/engine",
        "plugin/harness",
        "plugin/runtime",
    }) | CORE_DOMAINS,
}

# Tier B 最小精确跨界例外（避免为单点真实依赖放开整个目标域，例如禁止放开 plugin/runtime -> ui/**）。
TIER_B_EXACT_CROSS_DOMAIN_ALLOW: frozenset[tuple[str, str]] = frozenset({
    ("plume/internal/core/workspace/filechanges", "plume/internal/core/llm"),
    ("plume/internal/core/workspace/project/scripts", "plume/internal/core/agent/runtime/bgjobs"),
    ("plume/internal/core/commands/market", "plume/internal/core/agent/runtime/mcp/store"),
    ("plume/internal/core/appearance", f"{P}/uischema"),
    ("plume/internal/plugin/cli", "plume/internal/plugin/host/trust"),
    ("plume/internal/plugin/runtime", "plume/internal/ui/engines/pluginsurface"),
    ("plume/internal/app/desktop/bridge", "plume/internal/plugin/runtime"),
    ("plume/internal/app/panel/preview", "plume/internal/plugin/builtin/documents"),
})

# 五个 pluginops/* 叶子的最小跨域目标域集合（严格收窄于根包 app/shell，禁止继承五大垂直业务域全量导入权）。
PLUGINOPS_ALLOWED_TARGET_DOMAINS: dict[str, frozenset[str]] = {
    "pluginops/capabilities": frozenset({
        "infra",
        "pkg:pluginapi",
        "pkg:uischema",
        "plugin/runtime",
        "app/state",
        "app/state/*",
    }) | CORE_DOMAINS,
    "pluginops/actions": frozenset({
        "infra",
        "ui",
        "pkg:pluginapi",
        "pkg:uischema",
        "plugin/runtime",
        "app/state",
        "app/state/*",
    }) | CORE_DOMAINS,
    "pluginops/collab": frozenset({
        "infra",
        "ui",
        "pkg:pluginapi",
        "pkg:uischema",
        "plugin/runtime",
        "app/state",
        "app/state/*",
    }) | CORE_DOMAINS,
    "pluginops/ssh": frozenset({
        "infra",
        "ui",
        "core/workspace",
        "core/session",
        "core/commands",
        "pkg:pluginapi",
        "plugin/runtime",
        "app/state",
    }),
    "pluginops/web": frozenset({
        "infra",
        "ui",
        "core/session",
        "core/workspace",
        "core/commands",
        "pkg:pluginapi",
        "pkg:uischema",
        "plugin/runtime",
        "app/state",
    }),
}

# 五个 pluginops/* 叶子按最小需要放行的精确跨域包白名单（绝不放开整个垂直业务域或全量 builtin）。
PLUGINOPS_EXACT_CROSS_DOMAIN_ALLOW: dict[str, frozenset[str]] = {
    "pluginops/capabilities": frozenset(),
    "pluginops/actions": frozenset({
        "plume/internal/app/desktop/media",
        "plume/internal/app/desktop/bridge/web",
        "plume/internal/plugin/builtin/ops/image",
        "plume/internal/plugin/builtin/ops/usage",
        "plume/internal/plugin/builtin/vcs/pullrequests",
        "plume/internal/plugin/builtin/vcs/worktree",
    }),
    "pluginops/collab": frozenset({
        "plume/internal/app/chat/transcript",
        "plume/internal/plugin/engine",
        "plume/internal/plugin/builtin/collab/review",
        "plume/internal/plugin/builtin/collab/sessions",
        "plume/internal/plugin/builtin/collab/sidechat",
        "plume/internal/plugin/builtin/collab/spawnsession",
        "plume/internal/plugin/builtin/collab/subagents",
        "plume/internal/plugin/builtin/scheduled",
    }),
    "pluginops/ssh": frozenset({
        "plume/internal/plugin/builtin/ops/ssh",
        "plume/internal/app/state/extensions/views/ops/ssh",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/pane",
    }),
    "pluginops/web": frozenset({
        "plume/internal/app/desktop/bridge/web",
        "plume/internal/plugin/builtin/web/browser",
        "plume/internal/plugin/builtin/web/preview",
        "plume/internal/app/state/extensions/views/web/browser",
        "plume/internal/app/state/extensions/views/web/preview",
        "plume/internal/app/state/extensions/browserdata",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/prefs",
        "plume/internal/app/state/workflow",
    }),
}

# Tier B 同域 DAG 显式规则（默认拒绝未声明的同域边，严禁同域全联通或反向/叶子横引）。
# 键为域内相对路径（域根包用 ""），值为允许依赖的同域目标相对路径（"foo/*" 仅允许单向下探 foo/ 子目录）。
TIER_B_SAME_DOMAIN_DAG: dict[str, dict[str, frozenset[str]]] = {
    "core/llm": {
        "ops": frozenset({"", "anthropic", "openai"}),
        "anthropic": frozenset({""}),
        "catalog": frozenset({""}),
        "openai": frozenset({""}),
        "transfer": frozenset({""}),
    },
    "core/session": {},
    "core/providers": {
        "": frozenset({"magpie"}),
    },
    "core/appearance": {
        "": frozenset({"background"}),
    },
    "core/commands": {
        "market": frozenset({"skills"}),
        "skills": frozenset({""}),
    },
    "core/workspace": {
        "approval": frozenset({""}),
        "filechanges": frozenset({"", "gitutil"}),
        "gitutil/worktree": frozenset({"gitutil"}),
        "resources": frozenset({"", "scratch"}),
        "sandbox": frozenset({""}),
        "scratch": frozenset({""}),
    },
    "core/agent": {
        "tools": frozenset({"", "prompt", "workflow", "runtime/bgjobs", "tools/runtime"}),
        "tools/ext": frozenset({
            "",
            "prompt",
            "runtime/diagnostics",
            "runtime/hooks",
            "runtime/lsp",
            "runtime/mcp",
            "runtime/websearch",
        }),
        "tools/runtime": frozenset({"", "prompt", "runtime/bgjobs", "runtime/wakeups"}),
        "": frozenset({
            "compaction",
            "delivery",
            "guard",
            "prompt",
            "workflow",
            "runtime/bgjobs",
            "runtime/diagnostics",
            "runtime/wakeups",
        }),
        "compaction": frozenset({"workflow"}),
        "runtime/hooks": frozenset({"runtime/diagnostics"}),
        "runtime/lsp": frozenset({"runtime/lsp/transport"}),
        "runtime/mcp": frozenset({
            "runtime/mcp/content",
            "runtime/mcp/oauth",
            "runtime/mcp/store",
            "runtime/mcp/transport",
        }),
    },
    "plugin/builtin": {},
    "plugin/engine": {},
    "plugin/harness": {},
    "plugin/cli": {
        "plume-plugin": frozenset({""}),
    },
    "plugin/runtime": {
        "": frozenset({
            "agentbridge",
            "capext",
            "capimpl",
            "extproviders",
            "mcpbridge",
            "noderuntime",
            "procstdio",
        }),
        "capext": frozenset({"capext/sshhost", "capext/appearancehost", "capext/scheduled", "capimpl", "extproviders"}),
        "capext/sshhost": frozenset(),
        "capext/appearancehost": frozenset({"capimpl"}),
        "capext/scheduled": frozenset(),
        "mcpbridge": frozenset({"procstdio"}),
    },
    "app/state/*": {
        "extensions/plugins": frozenset({"environment"}),
        "kit/modelpicker": frozenset({"anim", "kit"}),
        "kit/pane": frozenset({"kit"}),
        "prefs": frozenset({"environment", "kit"}),
    },
    "app/chat": {
        "transcript": frozenset({"composer", "running", "tools", "markdown", "transcript/cards"}),
        "composer": frozenset({"running", "tools", "modelmenu", "transcript/cards"}),
        "running": frozenset({"tools", "modelmenu"}),
        "tools": frozenset({"markdown"}),
        "markdown": frozenset({"filelink"}),
    },
    "app/desktop": {
        "stage": frozenset({"windows"}),
        "windows": frozenset({"bridge", "overlays"}),
        "overlays": frozenset({"annotate", "media", "overlays/*"}),
        "annotate": frozenset({"media"}),
    },
    "app/panel": {
        "frame": frozenset({"files", "git", "plan", "preview", "terminal", "frame/*"}),
    },
    "app/settings": {
        "dialog": frozenset({"dialog/*", "models", "providers", "appearance", "storage", "commands"}),
        "models": frozenset({"catalog", "providers"}),
        "catalog": frozenset({"providers"}),
    },
    "app/sidebar": {
        "rail": frozenset({"rail/*", "extensions", "projects", "sessions"}),
        "projects": frozenset({"sessions"}),
        "extensions": frozenset({"extensions/*"}),
    },
    "app/shell": {
        "": frozenset({
            "appearancehost",
            "pluginops/actions",
            "pluginops/capabilities",
            "pluginops/collab",
            "pluginops/ssh",
            "pluginops/web",
            "pluginui",
            "screenhost",
            "sessionctl",
            "turnctl",
            "turnhost",
            "turnhost/sessionops",
        }),
        "pluginops/capabilities": frozenset({"turnhost", "turnhost/sessionops"}),
        "pluginops/actions": frozenset({"pluginui", "turnhost", "turnhost/sessionops"}),
        "pluginops/collab": frozenset({"sessionctl", "turnctl", "turnhost"}),
        "pluginops/ssh": frozenset({"pluginui"}),
        "pluginops/web": frozenset({"pluginui", "turnhost", "turnhost/sessionops"}),
        "pluginui": frozenset({"pluginui/nativeslots"}),
        "turnctl": frozenset({
            "sessionctl",
            "turnhost",
            "turnhost/sessionops",
        }),
        "sessionctl": frozenset({"turnhost/sessionops"}),
        "turnhost": frozenset({"turnhost/marketops", "turnhost/sessionops"}),
    },
}


def is_retired_shell_builtin_package(pkg: str) -> bool:
    """判定包路径是否落入已永久退役的旧式内置插件目录 plume/internal/app/shell/builtin/...。"""
    return pkg == RETIRED_SHELL_BUILTIN_PREFIX or pkg.startswith(RETIRED_SHELL_BUILTIN_PREFIX + "/")


def classify_package(pkg: str) -> tuple[str, str, str] | None:
    """将项目包路径归类为 (tier, domain, rel_path)；未匹配任何已知域或属已退役目录则返回 None（默认拒绝）。"""
    if is_retired_shell_builtin_package(pkg):
        return None
    if pkg == "plume":
        return ("A", "root", "")
    if pkg == f"{P}/pluginapi":
        return ("A", "pkg:pluginapi", "")
    if pkg == f"{P}/uischema":
        return ("A", "pkg:uischema", "")
    if pkg == f"{P}/pluginsdk" or pkg.startswith(f"{P}/pluginsdk/"):
        return ("A", "pkg:pluginsdk", pkg[len(P) + 1:])
    if pkg.startswith(f"{P}/internal/"):
        return ("A", "pkg:internal", pkg[len(P) + 1:])
    if pkg == "plume/internal/app/state":
        return ("A", "app/state", "")
    if pkg.startswith("plume/internal/infra/"):
        return ("A", "infra", pkg[len("plume/internal/infra/"):])
    if pkg.startswith("plume/internal/ui/"):
        return ("A", "ui", pkg[len("plume/internal/ui/"):])
    if pkg == "plume/internal/plugin/host" or pkg.startswith("plume/internal/plugin/host/"):
        return ("A", "plugin/host", pkg[len("plume/internal/plugin/host"):].lstrip("/"))
    if pkg == "plume/internal/plugin/launcher" or pkg.startswith("plume/internal/plugin/launcher/"):
        return ("A", "plugin/launcher", pkg[len("plume/internal/plugin/launcher"):].lstrip("/"))

    for sub in ("agent", "appearance", "commands", "llm", "providers", "session", "workspace"):
        base = f"plume/internal/core/{sub}"
        if pkg == base or pkg.startswith(base + "/"):
            return ("B", f"core/{sub}", pkg[len(base):].lstrip("/"))
    if pkg.startswith("plume/internal/plugin/builtin/"):
        return ("B", "plugin/builtin", pkg[len("plume/internal/plugin/builtin/"):])
    for sub in ("engine", "harness", "cli", "runtime"):
        base = f"plume/internal/plugin/{sub}"
        if pkg == base or pkg.startswith(base + "/"):
            return ("B", f"plugin/{sub}", pkg[len(base):].lstrip("/"))
    if pkg.startswith("plume/internal/app/state/"):
        return ("B", "app/state/*", pkg[len("plume/internal/app/state/"):])
    for dom in ("chat", "desktop", "panel", "settings", "sidebar"):
        base = f"plume/internal/app/{dom}/"
        if pkg.startswith(base):
            return ("B", f"app/{dom}", pkg[len(base):])
    if pkg == "plume/internal/app/shell":
        return ("B", "app/shell", "")
    if pkg == PLUGINOPS_PREFIX:
        return None
    if pkg.startswith(PLUGINOPS_PREFIX + "/"):
        rel = pkg[len("plume/internal/app/shell/"):]
        if rel not in PLUGINOPS_LEAVES:
            return None
        return ("B", "app/shell", rel)
    if pkg.startswith("plume/internal/app/shell/"):
        return ("B", "app/shell", pkg[len("plume/internal/app/shell/"):])
    return None


def is_project_import(imp: str) -> bool:
    return imp == "plume" or imp.startswith("plume/") or imp == P or imp.startswith(P + "/")


def is_esbuild_import(imp: str) -> bool:
    return imp == ESBUILD_PREFIX or imp.startswith(ESBUILD_PREFIX + "/")


def is_forbidden_ui_import(imp: str) -> bool:
    if imp == "github.com/egoist/mygo":
        return True
    for pref in (
        "github.com/egoist/mygo/ui",
        "github.com/egoist/mygo/markdown",
        "github.com/egoist/mygo/shader",
    ):
        if imp == pref or imp.startswith(pref + "/"):
            return True
    return False


def is_zero_gui_package(imp_path: str) -> bool:
    """判定该包是否属于零 GUI 领域/基础设施层（plugin/runtime 根包因承载表面宿主适配器除外，其子包全覆盖）。"""
    return (
        imp_path.startswith("plume/internal/infra/")
        or imp_path.startswith("plume/internal/core/")
        or imp_path.startswith("plume/internal/plugin/builtin/")
        or imp_path == "plume/internal/plugin/cli"
        or imp_path.startswith("plume/internal/plugin/cli/")
        or imp_path == "plume/internal/plugin/engine"
        or imp_path.startswith("plume/internal/plugin/engine/")
        or imp_path == "plume/internal/plugin/harness"
        or imp_path.startswith("plume/internal/plugin/harness/")
        or imp_path == "plume/internal/plugin/host"
        or imp_path.startswith("plume/internal/plugin/host/")
        or imp_path == "plume/internal/plugin/launcher"
        or imp_path.startswith("plume/internal/plugin/launcher/")
        or imp_path.startswith("plume/internal/plugin/runtime/")
    )


def is_pluginops_cross_domain_allowed(src_rel: str, dep: str, dst_domain: str) -> bool:
    """校验 pluginops/* 叶子包的最小跨域导入边界。"""
    if dst_domain in PLUGINOPS_ALLOWED_TARGET_DOMAINS.get(src_rel, frozenset()):
        return True
    return dep in PLUGINOPS_EXACT_CROSS_DOMAIN_ALLOW.get(src_rel, frozenset())


def check_pluginops_union_invariants(
    seen_pkgs: set[str],
    actual_union: dict[str, set[str]],
    require_wired: bool = False,
) -> tuple[list[str], set[str]]:
    """复用三平台生产包并集校验 pluginops 仅含五个叶子包、容器无 Go 文件、且 17 条新增边均实际使用。"""
    errs: list[str] = []
    failed_pkgs: set[str] = set()
    pluginops_seen = {
        p for p in seen_pkgs
        if p == PLUGINOPS_PREFIX or p.startswith(PLUGINOPS_PREFIX + "/")
    }
    if PLUGINOPS_PREFIX in pluginops_seen:
        failed_pkgs.add(PLUGINOPS_PREFIX)
        errs.append(f"容器目录 {PLUGINOPS_PREFIX} 禁止包含 Go 生产文件")
    extra_leaves = sorted(p for p in pluginops_seen if p != PLUGINOPS_PREFIX and p not in PLUGINOPS_LEAF_PKGS)
    for extra in extra_leaves:
        failed_pkgs.add(extra)
        errs.append(f"pluginops 下仅允许五个规定叶子包，发现未登记包: {extra}")

    root_imports_pluginops = any(
        d.startswith(PLUGINOPS_PREFIX + "/") for d in actual_union.get("plume/internal/app/shell", set())
    )
    if not (require_wired or root_imports_pluginops):
        return errs, failed_pkgs

    for leaf in sorted(PLUGINOPS_LEAF_PKGS - pluginops_seen):
        errs.append(f"pluginops 缺少规定叶子包: {leaf}")
    for src, dst in PLUGINOPS_REQUIRED_EDGES:
        if dst not in actual_union.get(src, set()):
            failed_pkgs.add(src)
            errs.append(f"pluginops 规定新增边未实际使用（请核对直接导入）: {src} -> {dst}")
    return errs, failed_pkgs
def is_same_domain_allowed(domain: str, src_rel: str, dst_rel: str) -> bool:
    """检查同域 DAG 是否允许 src_rel -> dst_rel（默认拒绝）。"""
    if src_rel == dst_rel:
        return False
    allowed = TIER_B_SAME_DOMAIN_DAG.get(domain, {}).get(src_rel, frozenset())
    if dst_rel in allowed:
        return True
    for pat in allowed:
        if pat.endswith("/*") and dst_rel.startswith(pat[:-1]):
            return True
    return False


def is_approved_builtin_contract_dep(imp_path: str, dep: str) -> bool:
    """判定经批准的纯契约内置插件包（仅限 internal/plugin/builtin/**）是否允许直引契约与 SDK 包。"""
    return (
        imp_path.startswith("plume/internal/plugin/builtin/")
        and imp_path in APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS
        and dep in (f"{P}/pluginsdk", f"{P}/pluginapi", f"{P}/uischema")
    )


def check_dependency_edge(imp_path: str, dep: str) -> list[str]:
    """校验单条直接导入边（覆盖全局红线、Tier A 精确白名单、Tier B 默认拒绝与同域 DAG、第三方库红线）。"""
    errs: list[str] = []
    if is_retired_shell_builtin_package(imp_path):
        return [
            f"禁止存在已永久退役的旧式内置插件包（须走 plume/internal/plugin/builtin 纯契约轨道）: {imp_path}"
        ]
    src_cls = classify_package(imp_path)
    if src_cls is None:
        return [f"未知或未分类生产包（默认拒绝）: {imp_path}"]
    src_tier, src_domain, src_rel = src_cls
    if src_tier == "A" and imp_path not in ALLOWED_MATRIX:
        return [f"未列入 Tier A 精确生产依赖白名单的包: {imp_path}"]

    if is_retired_shell_builtin_package(dep):
        errs.append(
            f"{imp_path} 禁止导入已永久退役的旧式内置插件包（须走 plume/internal/plugin/builtin 纯契约轨道）: {dep}"
        )
        return errs

    if dep == "plume":
        errs.append(f"{imp_path} 禁止反向依赖根包 plume")
        return errs
    if dep == "plume/internal/app/shell" and imp_path != "plume":
        errs.append(f"{imp_path} 禁止反向依赖桌面主壳包 plume/internal/app/shell")
        return errs
    if dep.startswith("plume/internal/app/shell/") and not (
        imp_path == "plume/internal/app/shell" or imp_path.startswith("plume/internal/app/shell/")
    ):
        errs.append(f"{imp_path} 禁止反向依赖桌面壳子包: {dep}")
        return errs
    if imp_path.startswith("plume/internal/app/") and (
        dep == "plume/internal/plugin/host"
        or dep.startswith("plume/internal/plugin/host/")
        or dep == f"{P}/pluginsdk"
        or dep.startswith(f"{P}/pluginsdk/")
    ):
        errs.append(f"应用层包 {imp_path} 禁止直引 plugin/host 或 pluginsdk（须经 plugin/runtime）: {dep}")
        return errs
    if imp_path.startswith("plume/internal/app/") and dep.startswith("plume/internal/app/"):
        src_dom = imp_path.split("/")[3] if len(imp_path.split("/")) > 3 else ""
        dst_dom = dep.split("/")[3] if len(dep.split("/")) > 3 else ""
        if src_dom == "state" and dst_dom in (BIZ_DOMAINS | {"shell"}):
            errs.append(f"状态底座包 {imp_path} 禁止反向依赖业务域或壳层: {dep}")
            return errs
        if src_dom in BIZ_DOMAINS and dst_dom in BIZ_DOMAINS and src_dom != dst_dom:
            errs.append(f"垂直业务域横向越界互引（ADR-0005 须经显式 Host 结构体由 shell 装配）: {imp_path} -> {dep}")
            return errs
        if src_dom == "panel" and dst_dom == "panel" and imp_path != "plume/internal/app/panel/frame":
            errs.append(f"面板叶子原子包禁止横向互引或反引框架（仅 panel/frame 可组合子面板）: {imp_path} -> {dep}")
            return errs
    if dep == P:
        errs.append(f"{imp_path} 禁止直接引用无子包根路径 {P}")
        return errs
    if imp_path.startswith("plume/internal/ui/"):
        if dep.startswith("plume/internal/app/") or dep.startswith("plume/internal/core/"):
            errs.append(f"UI 包 {imp_path} 严禁依赖应用层或业务领域包: {dep}")
            return errs
        if (
            dep == "plume/internal/plugin/host"
            or dep.startswith("plume/internal/plugin/host/")
            or dep == f"{P}/pluginsdk"
            or dep.startswith(f"{P}/pluginsdk/")
        ):
            errs.append(f"UI 包 {imp_path} 严禁引用 pluginhost 或 pluginsdk: {dep}")
            return errs
        if dep.startswith("plume/internal/ui/"):
            src_ui_tier = imp_path.split("/")[3] if len(imp_path.split("/")) > 3 else ""
            dst_ui_tier = dep.split("/")[3] if len(dep.split("/")) > 3 else ""
            if (
                src_ui_tier in UI_TIER_RANKS
                and dst_ui_tier in UI_TIER_RANKS
                and UI_TIER_RANKS[src_ui_tier] < UI_TIER_RANKS[dst_ui_tier]
            ):
                errs.append(
                    f"UI 四级原子单向约束违例（{src_ui_tier} 禁止反向依赖 {dst_ui_tier}）: {imp_path} -> {dep}"
                )
                return errs

    if (
        imp_path.startswith("plume/internal/plugin/builtin/")
        and imp_path in APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS
        and dep.startswith("plume/internal/")
    ):
        errs.append(f"纯契约内置插件包 {imp_path} 禁止依赖任何内部包 plume/internal/...: {dep}")
        return errs

    if is_project_import(dep):
        if src_tier == "A":
            if dep not in ALLOWED_MATRIX[imp_path]:
                errs.append(f"Tier A 精确白名单禁止的依赖: {imp_path} -> {dep}")
        else:
            dst_cls = classify_package(dep)
            if dst_cls is None:
                errs.append(f"Tier B 目标包未知或未分类（默认拒绝）: {imp_path} -> {dep}")
            else:
                _, dst_domain, dst_rel = dst_cls
                if src_domain == dst_domain:
                    if not is_same_domain_allowed(src_domain, src_rel, dst_rel):
                        errs.append(f"Tier B 同域 DAG 禁止的依赖（{src_domain}）: {imp_path} -> {dep}")
                elif src_domain == "app/shell" and src_rel in PLUGINOPS_LEAVES:
                    if not is_pluginops_cross_domain_allowed(src_rel, dep, dst_domain):
                        errs.append(
                            f"pluginops 叶子最小跨域边界拒绝（{src_rel} -> {dst_domain}）: {imp_path} -> {dep}"
                        )
                elif (
                    (imp_path, dep) not in TIER_B_EXACT_CROSS_DOMAIN_ALLOW
                    and not is_approved_builtin_contract_dep(imp_path, dep)
                ):
                    allowed_domains = TIER_B_ALLOWED_TARGET_DOMAINS.get(src_domain, frozenset())
                    if dst_domain not in allowed_domains:
                        errs.append(
                            f"Tier B 跨层/跨域默认拒绝（{src_domain} -> {dst_domain}）: {imp_path} -> {dep}"
                        )

    if is_zero_gui_package(imp_path) and is_forbidden_ui_import(dep):
        errs.append(f"领域/基础包 {imp_path} 禁止依赖 UI/动效库: {dep}")
    if dep == "github.com/egoist/mygo/plugins/sqlite" or dep.startswith("github.com/egoist/mygo/plugins/sqlite/"):
        if imp_path not in ALLOWED_SQLITE_PKGS:
            errs.append(f"包 {imp_path} 禁止直引 SQLite（须经 plume/internal/infra/storage/sqlitedb）: {dep}")
    if (imp_path == "plume/internal/plugin/host" or imp_path.startswith("plume/internal/plugin/host/")) and dep.startswith(
        "github.com/egoist/mygo"
    ):
        errs.append(f"{imp_path} 禁止依赖桌面/图形库: {dep}")

    return errs


def check_package_object(obj: dict, expected_mod: str) -> tuple[list[str], set[str]]:
    """校验单个 go list -json 包对象，返回 (错误列表, 本包引用的项目内依赖集合)。"""
    imp_path = obj.get("ImportPath", "")
    mod = (obj.get("Module") or {}).get("Path", "")
    go_files = obj.get("GoFiles") or []
    imports = obj.get("Imports") or []

    errs: list[str] = []
    proj_used: set[str] = set()

    if mod != expected_mod:
        errs.append(f"包 {imp_path} 所属 module={mod!r} 与预期 {expected_mod!r} 不符")
    if not go_files:
        errs.append(f"包 {imp_path} 不含任何生产 GoFiles")

    if is_retired_shell_builtin_package(imp_path):
        errs.append(
            f"禁止存在已永久退役的旧式内置插件包（须走 plume/internal/plugin/builtin 纯契约轨道）: {imp_path}"
        )
        return errs, proj_used

    src_cls = classify_package(imp_path)
    if src_cls is None:
        errs.append(f"未知或未分类生产包（默认拒绝）: {imp_path}")
        return errs, proj_used
    if src_cls[0] == "A" and imp_path not in ALLOWED_MATRIX:
        errs.append(f"未列入 Tier A 精确生产依赖白名单的包: {imp_path}")
        return errs, proj_used

    for dep in imports:
        if is_project_import(dep):
            proj_used.add(dep)
        errs.extend(check_dependency_edge(imp_path, dep))

    return errs, proj_used


def check_pkg_deps(dep_objs: list[dict], platform: str) -> list[str]:
    """按平台校验 pkg/ 传递依赖全为标准库（除 SDK_PKGS），且公共契约包无 CgoFiles。"""
    errs: list[str] = []
    if not dep_objs:
        return [f"[{platform}] pkg/ 传递依赖列表为空"]
    for obj in dep_objs:
        ip = obj.get("ImportPath", "")
        is_std = bool(obj.get("Standard", False))
        cgo_files = obj.get("CgoFiles") or []
        if ip in SDK_PKGS:
            if cgo_files:
                errs.append(f"[{platform}] 公共契约包 {ip} 禁止包含 CgoFiles: {cgo_files}")
        elif not is_std:
            errs.append(f"[{platform}] pkg/ 模块引入了非标准库依赖: {ip}")
    return errs


def check_host_deps(dep_objs: list[dict], platform: str) -> list[str]:
    """按平台校验 internal/plugin/host/... 传递依赖非空、无 cgo 且仅含允许的非标准库集合与标准库。"""
    errs: list[str] = []
    if not dep_objs:
        return [f"[{platform}] internal/plugin/host 传递依赖列表为空"]
    for obj in dep_objs:
        ip = obj.get("ImportPath", "")
        is_std = bool(obj.get("Standard", False))
        cgo_files = obj.get("CgoFiles") or []
        if ip in ALLOWED_HOST_NONSTD:
            if cgo_files:
                errs.append(f"[{platform}] {ip} 禁止包含 CgoFiles: {cgo_files}")
        elif not is_std:
            errs.append(f"[{platform}] plume/internal/plugin/host 引入了未允许的非标准库传递依赖: {ip}")
    return errs


def check_fixture_deps(dep_objs: list[dict]) -> list[str]:
    """校验外部夹具模块依赖仅含自身、P/* 与标准库，无应用/UI/cgo。"""
    errs: list[str] = []
    if not dep_objs:
        return ["外部夹具依赖列表为空"]
    allowed_fixture_nonstd = {FIXTURE_ROOT} | SDK_PKGS
    found_fixture_root = False
    for obj in dep_objs:
        ip = obj.get("ImportPath", "")
        is_std = bool(obj.get("Standard", False))
        cgo_files = obj.get("CgoFiles") or []
        if ip == FIXTURE_ROOT:
            found_fixture_root = True
        if ip in allowed_fixture_nonstd:
            if cgo_files:
                errs.append(f"外部夹具相关包 {ip} 禁止包含 CgoFiles: {cgo_files}")
        elif not is_std:
            errs.append(f"外部夹具引入了未允许的非标准库依赖: {ip}")
    if not found_fixture_root:
        errs.append(f"外部夹具模块名必须为 {FIXTURE_ROOT}")
    return errs


def check_clean_deps(deps: list[str], platform: str) -> list[str]:
    """按平台校验桌面普通构建（GOFLAGS=\"\"）传递依赖非空且不含夹具、未批准 pluginsdk、automation 或 esbuild。"""
    errs: list[str] = []
    if not deps:
        return [f'[{platform}] 干净 GOFLAGS="" 构建的根包传递依赖列表为空']
    forbidden_list = [FIXTURE_ROOT, AUTOMATION_PKG]
    if not APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS:
        forbidden_list.append(f"{P}/pluginsdk")
    for forbidden in forbidden_list:
        if forbidden in deps:
            errs.append(f'[{platform}] 干净 GOFLAGS="" 构建的根包依赖中禁止包含 {forbidden}')
    for dep in deps:
        if is_esbuild_import(dep):
            errs.append(f'[{platform}] 干净 GOFLAGS="" 构建的根包依赖中禁止包含 esbuild: {dep}')
    return errs


def check_e2e_deps(deps: list[str], platform: str) -> list[str]:
    """按平台校验桌面 E2E 构建（-tags=e2e）传递依赖恰含 1 份 automation，且不含夹具、未批准 pluginsdk 或 esbuild。"""
    errs: list[str] = []
    if not deps:
        return [f"[{platform}] -tags=e2e 构建的根包传递依赖列表为空"]
    auto_count = sum(1 for d in deps if d == AUTOMATION_PKG)
    if auto_count != 1:
        errs.append(f"[{platform}] -tags=e2e 下 {AUTOMATION_PKG} 期望计数为 1，实际为 {auto_count}")
    forbidden_list = [FIXTURE_ROOT]
    if not APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS:
        forbidden_list.append(f"{P}/pluginsdk")
    for forbidden in forbidden_list:
        if forbidden in deps:
            errs.append(f"[{platform}] -tags=e2e 构建的根包传递依赖中同样禁止包含 {forbidden}")
    for dep in deps:
        if is_esbuild_import(dep):
            errs.append(f"[{platform}] -tags=e2e 构建的根包传递依赖中同样禁止包含 esbuild: {dep}")
    return errs


def check_e2e_root_packages(objs: list[dict], platform: str) -> tuple[list[str], set[str]]:
    """按平台校验 -tags=e2e 下根包 plume 的直接导入边界，返回 (错误列表, 项目内直接导入集合)。"""
    errs: list[str] = []
    proj_used: set[str] = set()
    if len(objs) != 1 or objs[0].get("ImportPath") != "plume":
        errs.append(f"[{platform}] -tags=e2e 下根包元信息异常: {objs!r}")
        return errs, proj_used
    for dep in objs[0].get("Imports") or []:
        if dep not in ALLOWED_E2E_DIRECT:
            errs.append(
                f"[{platform}] -tags=e2e 下根包 plume 禁止新增直接依赖 {dep}（仅允许 {sorted(ALLOWED_E2E_DIRECT)}）"
            )
        if is_project_import(dep):
            proj_used.add(dep)
    return errs, proj_used


def check_builtin_contract_plugin_pkgs(
    seen_pkgs: set[str],
    actual_union: dict[str, set[str]],
) -> tuple[list[str], set[str]]:
    """对 APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS 执行双向紧致集合校验。

    正向：仓库中任何直接导入 github.com/wJiaaa/plume/pkg/pluginsdk 的 plume/internal/** 包必须属于白名单；
    反向：白名单中登记的每个包必须实际存在于 seen_pkgs（零幽灵包）且在 actual_union[pkg] 中直接导入 pkg/pluginsdk（零过期残留）。
    """
    sdk_pkg = f"{P}/pluginsdk"
    errs: list[str] = []
    failed_pkgs: set[str] = set()

    for pkg in sorted(seen_pkgs):
        if not pkg.startswith("plume/internal/"):
            continue
        deps = actual_union.get(pkg, set())
        imports_sdk = sdk_pkg in deps or any(d.startswith(sdk_pkg + "/") for d in deps)
        if imports_sdk and pkg not in APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS:
            failed_pkgs.add(pkg)
            errs.append(
                f"未列入 APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS 的内部包禁止直接导入 {sdk_pkg}: {pkg}"
            )

    for pkg in sorted(APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS):
        if not pkg.startswith("plume/internal/plugin/builtin/"):
            failed_pkgs.add(pkg)
            errs.append(
                f"APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS 仅允许登记 plume/internal/plugin/builtin/** 包: {pkg}"
            )
            continue
        if pkg not in seen_pkgs:
            errs.append(
                f"APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS 存在已删除/不存在的幽灵包（请移除）: {pkg}"
            )
            continue
        if sdk_pkg not in actual_union.get(pkg, set()):
            failed_pkgs.add(pkg)
            errs.append(
                f"APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS 存在过期残留条目（未实际导入 {sdk_pkg}，请移除）: {pkg}"
            )

    return errs, failed_pkgs


def check_tier_a_strict_matrix(
    seen_pkgs: set[str],
    actual_union: dict[str, set[str]],
) -> tuple[list[str], set[str]]:
    """对 Tier A 精确白名单执行反向紧致校验，拦截已不存在的幽灵包与三端+e2e 均未使用的过期允许边。"""
    errs: list[str] = []
    failed_pkgs: set[str] = set()
    for ghost in sorted(set(ALLOWED_MATRIX) - seen_pkgs):
        errs.append(f"ALLOWED_MATRIX 存在已删除/不存在的幽灵包（请移除）: {ghost}")
    for pkg in sorted(ALLOWED_MATRIX):
        if pkg not in seen_pkgs:
            continue
        stale = sorted(ALLOWED_MATRIX[pkg] - actual_union.get(pkg, set()))
        for dep in stale:
            failed_pkgs.add(pkg)
            errs.append(f"ALLOWED_MATRIX 存在过期未用允许边（三端并集+e2e 均未使用，请移除）: {pkg} -> {dep}")
    return errs, failed_pkgs


def parse_json_stream(path: str) -> list[dict]:
    with open(path, "r", encoding="utf-8") as f:
        text = f.read()
    dec = json.JSONDecoder()
    idx = 0
    n = len(text)
    objs = []
    while idx < n:
        while idx < n and text[idx].isspace():
            idx += 1
        if idx >= n:
            break
        obj, end = dec.raw_decode(text, idx)
        objs.append(obj)
        idx = end
    return objs


def read_lines(path: str) -> list[str]:
    with open(path, "r", encoding="utf-8") as f:
        return [line.strip() for line in f if line.strip()]


def infer_platform_label(path: str) -> str:
    base = os.path.basename(path).lower()
    for plat in ("darwin", "linux", "windows"):
        if plat in base:
            return plat
    return os.path.basename(path)


def parse_args(argv):
    parser = argparse.ArgumentParser(
        description="校验 Plume 双模块两级默认拒绝依赖门禁、三端纯标准库与桌面构建传递依赖、外部夹具及 e2e 标签隔离。"
    )
    parser.add_argument("root_json")
    parser.add_argument("pkg_json")
    parser.add_argument("pkg_deps")
    parser.add_argument("pkg_mods")
    parser.add_argument("host_deps")
    parser.add_argument("fixture_deps")
    parser.add_argument("clean_deps")
    parser.add_argument("e2e_deps")
    parser.add_argument("e2e_root_json")
    parser.add_argument("--extra-root-json", action="append", default=[], help="附加平台的根模块 go list -json ./... 输出。")
    parser.add_argument("--extra-pkg-json", action="append", default=[], help="附加平台的 pkg/ go list -json ./... 输出。")
    parser.add_argument("--extra-pkg-deps", action="append", default=[], help="附加平台的 pkg/ go list -deps -json ./... 输出。")
    parser.add_argument("--extra-host-deps", action="append", default=[], help="附加平台的 internal/plugin/host/... 传递依赖输出。")
    parser.add_argument("--extra-clean-deps", action="append", default=[], help="附加平台的根包普通构建 go list -deps . 输出。")
    parser.add_argument("--extra-e2e-deps", action="append", default=[], help="附加平台的根包 -tags=e2e go list -deps . 输出。")
    parser.add_argument("--extra-e2e-root-json", action="append", default=[], help="附加平台的根包 -tags=e2e -json . 输出。")
    parser.add_argument(
        "--derive-from-json",
        action="store_true",
        help="直接从 root_json / pkg_deps / e2e_root_json 派生 pkg_json、clean_deps 与 e2e_deps，免去重复 go list。",
    )
    parser.add_argument(
        "--no-strict-matrix",
        action="store_true",
        help="跳过 Tier A ALLOWED_MATRIX 反向过期边与幽灵包校验（仅用于局部诊断，默认强制开启）。",
    )
    return parser.parse_args(argv)


def main(argv=None) -> int:
    args = parse_args(sys.argv[1:] if argv is None else argv)

    errors: list[str] = []
    seen_errors: set[str] = set()

    def add_error(msg: str) -> None:
        if msg not in seen_errors:
            seen_errors.add(msg)
            errors.append(msg)

    root_json_paths = [args.root_json, *args.extra_root_json]
    pkg_json_paths = [args.pkg_json, *args.extra_pkg_json]
    pkg_deps_paths = [args.pkg_deps, *args.extra_pkg_deps]
    host_deps_paths = [args.host_deps, *args.extra_host_deps]
    clean_deps_paths = [args.clean_deps, *args.extra_clean_deps]
    e2e_deps_paths = [args.e2e_deps, *args.extra_e2e_deps]
    e2e_root_paths = [args.e2e_root_json, *args.extra_e2e_root_json]

    seen_pkgs: set[str] = set()
    actual_union: dict[str, set[str]] = {}
    pkg_failed: set[str] = set()
    all_lists_nonempty = True

    def process_package_list(objs: list[dict], expected_mod: str, platform: str) -> set[str]:
        found: set[str] = set()
        for obj in objs:
            imp_path = obj.get("ImportPath", "")
            found.add(imp_path)
            seen_pkgs.add(imp_path)
            pkg_errs, proj_used = check_package_object(obj, expected_mod)
            actual_union.setdefault(imp_path, set()).update(proj_used)
            if pkg_errs:
                pkg_failed.add(imp_path)
                for err in pkg_errs:
                    add_error(f"[{platform}] {err}")
        return found

    for path in root_json_paths:
        plat = infer_platform_label(path)
        pkgs = parse_json_stream(path)
        if not pkgs:
            add_error(f"[{plat}] 根模块列表未返回任何 Go 包: {path}")
            all_lists_nonempty = False
        else:
            process_package_list(pkgs, "plume", plat)
            if args.derive_from_json:
                root_obj = next((o for o in pkgs if o.get("ImportPath") == "plume"), None)
                derived_clean = (list(root_obj.get("Deps") or []) + ["plume"]) if root_obj else []
                for err in check_clean_deps(derived_clean, plat):
                    add_error(err)

    if not args.derive_from_json:
        for path in pkg_json_paths:
            plat = infer_platform_label(path)
            pkg_objs = parse_json_stream(path)
            if not pkg_objs:
                add_error(f"[{plat}] pkg/ 模块未返回任何 Go 包: {path}")
                all_lists_nonempty = False
            else:
                seen_sdk = process_package_list(pkg_objs, P, plat)
                if seen_sdk != SDK_PKGS:
                    add_error(f"[{plat}] pkg/ 公开包集合不匹配: got={sorted(seen_sdk)} want={sorted(SDK_PKGS)}")

    for path in pkg_deps_paths:
        plat = infer_platform_label(path)
        pkg_deps_objs = parse_json_stream(path)
        if args.derive_from_json:
            pkg_objs = [o for o in pkg_deps_objs if (o.get("Module") or {}).get("Path") == P]
            if not pkg_objs:
                add_error(f"[{plat}] pkg/ 模块未返回任何 Go 包: {path}")
                all_lists_nonempty = False
            else:
                seen_sdk = process_package_list(pkg_objs, P, plat)
                if seen_sdk != SDK_PKGS:
                    add_error(f"[{plat}] pkg/ 公开包集合不匹配: got={sorted(seen_sdk)} want={sorted(SDK_PKGS)}")
        for err in check_pkg_deps(pkg_deps_objs, plat):
            add_error(err)

    mods = read_lines(args.pkg_mods)
    if mods != [P]:
        add_error(f"pkg/ 的 go list -m all 只能包含 [{P}]，实际为: {mods}")

    for path in host_deps_paths:
        plat = infer_platform_label(path)
        for err in check_host_deps(parse_json_stream(path), plat):
            add_error(err)

    for err in check_fixture_deps(parse_json_stream(args.fixture_deps)):
        add_error(err)

    if not args.derive_from_json:
        for path in clean_deps_paths:
            plat = infer_platform_label(path)
            for err in check_clean_deps(read_lines(path), plat):
                add_error(err)

        for path in e2e_deps_paths:
            plat = infer_platform_label(path)
            for err in check_e2e_deps(read_lines(path), plat):
                add_error(err)

    for path in e2e_root_paths:
        plat = infer_platform_label(path)
        e2e_objs = parse_json_stream(path)
        e2e_errs, proj_used = check_e2e_root_packages(e2e_objs, plat)
        for err in e2e_errs:
            add_error(err)
        if proj_used:
            actual_union.setdefault("plume", set()).update(proj_used)
        if args.derive_from_json:
            if len(e2e_objs) == 1 and e2e_objs[0].get("ImportPath") == "plume":
                derived_e2e = list(e2e_objs[0].get("Deps") or []) + ["plume"]
            else:
                derived_e2e = []
            for err in check_e2e_deps(derived_e2e, plat):
                add_error(err)

    if all_lists_nonempty:
        contract_errs, contract_failed = check_builtin_contract_plugin_pkgs(seen_pkgs, actual_union)
        pkg_failed.update(contract_failed)
        for err in contract_errs:
            add_error(err)
        pluginops_errs, pluginops_failed = check_pluginops_union_invariants(
            seen_pkgs, actual_union, require_wired=("plume/internal/app/shell" in seen_pkgs)
        )
        pkg_failed.update(pluginops_failed)
        for err in pluginops_errs:
            add_error(err)
        if not args.no_strict_matrix:
            strict_errs, strict_failed = check_tier_a_strict_matrix(seen_pkgs, actual_union)
            pkg_failed.update(strict_failed)
            for err in strict_errs:
                add_error(err)

    tier_a_count = 0
    tier_b_count = 0
    for imp_path in sorted(seen_pkgs):
        cls = classify_package(imp_path)
        if cls is not None:
            if cls[0] == "A":
                tier_a_count += 1
            else:
                tier_b_count += 1
        if imp_path in pkg_failed:
            continue
        proj_used = sorted(actual_union.get(imp_path, set()))
        if proj_used:
            print(f"OK  {imp_path} -> {' '.join(proj_used)}")
        else:
            print(f"OK  {imp_path} -> (无项目内依赖)")

    if errors:
        for e in errors:
            print(f"FAIL: {e}", file=sys.stderr)
        print(f"check-imports: 共发现 {len(errors)} 处依赖违规。", file=sys.stderr)
        return 1

    strict_note = "且 Tier A 0 过期边" if not args.no_strict_matrix else "（已跳过 Tier A 反向紧致校验）"
    print(
        f"check-imports: 已核对 {len(seen_pkgs)} 个双模块生产包"
        f"（Tier A 精确白名单 {tier_a_count} 个 + Tier B 默认拒绝规则 {tier_b_count} 个，{len(root_json_paths)} 平台并集）、"
        f"外部夹具及 e2e 标签隔离，全部符合依赖白名单{strict_note}。"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
