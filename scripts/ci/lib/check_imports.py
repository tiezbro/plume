#!/usr/bin/env python3
"""校验 Plume 双模块生产包直接导入白名单（含跨平台三端并集双向紧致校验）、纯标准库传递依赖、外部夹具与 e2e 标签隔离。"""

import argparse
import json
import sys

P = "github.com/wJiaaa/plume/pkg"
SDK_PKGS = {
    f"{P}/internal/manifestcheck",
    f"{P}/internal/strictjson",
    f"{P}/pluginapi",
    f"{P}/uischema",
    f"{P}/pluginsdk",
    f"{P}/pluginsdk/plugintest",
}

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
    "plume/internal/app/chat/composer": {
        "plume/internal/app/chat/modelmenu",
        "plume/internal/app/chat/running",
        "plume/internal/app/chat/tools",
        "plume/internal/app/chat/transcript/cards",
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/enginecaps",
        "plume/internal/app/state/kit/pane",
        "plume/internal/core/agent/runtime/mcp",
        "plume/internal/core/commands",
        "plume/internal/core/commands/skills",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/engines/nativeui",
        "plume/internal/ui/engines/richinput",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/chat/filelink": {
        "plume/internal/app/state",
        "plume/internal/app/state/kit",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/gitutil",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/engines/markdown",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/chat/markdown": {
        "plume/internal/app/chat/filelink",
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/workspace",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/engines/markdown",
        "plume/internal/ui/engines/markdown/diagram",
        "plume/internal/ui/engines/nativeui",
        "plume/internal/ui/molecules/table",
        "plume/internal/ui/tokens/codetheme",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/chat/modelmenu": {
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/enginecaps",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/layout/viewport",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/chat/running": {
        "plume/internal/app/chat/modelmenu",
        "plume/internal/app/chat/tools",
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/workflow",
        "plume/internal/infra/assets",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/chat/tools": {
        "plume/internal/app/chat/markdown",
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/modelpicker",
        "plume/internal/app/state/workflow",
        "plume/internal/core/agent",
        "plume/internal/core/agent/runtime/bgjobs",
        "plume/internal/core/agent/runtime/wakeups",
        "plume/internal/core/workspace",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/molecules/codeview",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/chat/transcript": {
        "plume/internal/app/chat/composer",
        "plume/internal/app/chat/markdown",
        "plume/internal/app/chat/running",
        "plume/internal/app/chat/tools",
        "plume/internal/app/chat/transcript/cards",
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/pane",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/session",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/engines/markdown",
        "plume/internal/ui/engines/nativeui",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/chat/transcript/cards": {
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/workflow",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace/filechanges",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/molecules/agentplan",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/desktop/annotate": {
        "plume/internal/app/desktop/media",
        "plume/internal/app/state",
        "plume/internal/app/state/kit",
        "plume/internal/infra/locales",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/engines/annotate",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/desktop/bridge": {
        "plume/internal/app/state",
        "plume/internal/app/state/kit",
        "plume/internal/core/session",
        "plume/internal/infra/assets",
        "plume/internal/infra/locales",
        "plume/internal/plugin/runtime",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/desktop/media": {
        "plume/internal/app/state",
        "plume/internal/app/state/kit",
        "plume/internal/core/llm",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/scratch",
        "plume/internal/infra/doctext",
        "plume/internal/infra/locales",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/ui/engines/richinput",
    },
    "plume/internal/app/desktop/onboarding": {
        "plume/internal/app/state",
        "plume/internal/app/state/kit",
        "plume/internal/infra/assets",
        "plume/internal/infra/locales",
        "plume/internal/ui/engines/backdrop/liquidglass",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/desktop/overlays": {
        "plume/internal/app/desktop/annotate",
        "plume/internal/app/desktop/media",
        "plume/internal/app/desktop/overlays/environment",
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/environment",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/workflow",
        "plume/internal/core/agent/runtime/bgjobs",
        "plume/internal/core/agent/runtime/wakeups",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace/filechanges",
        "plume/internal/core/workspace/gitutil",
        "plume/internal/core/workspace/project/scripts",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/engines/markdown",
        "plume/internal/ui/molecules/diffstream",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/molecules/overlay/lightbox",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/desktop/overlays/environment": {
        "plume/internal/app/state/environment",
        "plume/internal/core/agent/runtime/bgjobs",
        "plume/internal/core/agent/runtime/wakeups",
        "plume/internal/core/workspace/project/scripts",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/molecules/table",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/desktop/updater": {
        "plume/internal/app/state",
        "plume/internal/app/state/kit",
        "plume/internal/infra/locales",
        "plume/internal/infra/platform/ota",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/desktop/windows": {
        "plume/internal/app/desktop/bridge",
        "plume/internal/app/desktop/overlays",
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/kit",
        "plume/internal/core/commands",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/panel/files": {
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/kit",
        "plume/internal/core/workspace",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/panel/frame": {
        "plume/internal/app/panel/files",
        "plume/internal/app/panel/frame/diagnostics",
        "plume/internal/app/panel/frame/startpane",
        "plume/internal/app/panel/git",
        "plume/internal/app/panel/plan",
        "plume/internal/app/panel/preview",
        "plume/internal/app/panel/terminal",
        "plume/internal/app/state",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/core/agent/runtime/bgjobs",
        "plume/internal/core/agent/runtime/diagnostics",
        "plume/internal/core/llm",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/edgefade",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/panel/frame/startpane": {
        "plume/internal/app/state",
        "plume/internal/app/state/workflow",
        "plume/internal/core/agent/runtime/bgjobs",
        "plume/internal/core/agent/runtime/wakeups",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace/gitutil",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/panel/frame/diagnostics": {
        "plume/internal/app/state/diagnostics",
        "plume/internal/core/agent/runtime/bgjobs",
        "plume/internal/core/agent/runtime/diagnostics",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/panel/git": {
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/environment",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/enginecaps",
        "plume/internal/core/agent",
        "plume/internal/core/llm",
        "plume/internal/core/llm/ops",
        "plume/internal/core/session",
        "plume/internal/core/workspace/gitutil",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/diffstream",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
        f"{P}/pluginapi",
    },
    "plume/internal/app/panel/plan": {
        "plume/internal/app/state",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/workflow",
        "plume/internal/core/agent/workflow",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/engines/markdown",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/panel/preview": {
        "plume/internal/app/state",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/workflow",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/filechanges",
        "plume/internal/infra/locales",
        "plume/internal/plugin/builtin/documents",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/engines/markdown",
        "plume/internal/ui/molecules/diffstream",
        "plume/internal/ui/molecules/docgrid",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/panel/skinstudio": {
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/kit",
        "plume/internal/core/skinstudio",
        "plume/internal/core/skinstudio/background",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/engines/backdrop",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/panel/terminal": {
        "plume/internal/app/state",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/core/agent/runtime/bgjobs",
        "plume/internal/core/workspace",
        "plume/internal/infra/locales",
        "plume/internal/infra/platform",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/settings/appearance": {
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/kit",
        "plume/internal/core/skinstudio/background",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/molecules/table",
        "plume/internal/ui/tokens/codetheme",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/settings/catalog": {
        "plume/internal/app/settings/providers",
        "plume/internal/app/state",
        "plume/internal/app/state/kit",
        "plume/internal/core/llm",
        "plume/internal/core/llm/catalog",
        "plume/internal/core/llm/transfer",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/settings/commands": {
        "plume/internal/core/commands",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/settings/dialog": {
        "plume/internal/app/settings/appearance",
        "plume/internal/app/settings/commands",
        "plume/internal/app/settings/dialog/defaultmodels",
        "plume/internal/app/settings/dialog/hooks",
        "plume/internal/app/settings/dialog/memory",
        "plume/internal/app/settings/dialog/personalization",
        "plume/internal/app/settings/dialog/plugins",
        "plume/internal/app/settings/dialog/scripts",
        "plume/internal/app/settings/dialog/searchindex",
        "plume/internal/app/settings/models",
        "plume/internal/app/settings/providers",
        "plume/internal/app/settings/storage",
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/diagnostics",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/modelpicker",
        "plume/internal/core/agent",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/commands",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace/project",
        "plume/internal/core/workspace/project/scripts",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/settings/dialog/defaultmodels": {
        "plume/internal/app/state/kit/modelpicker",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/settings/dialog/hooks": {
        "plume/internal/core/agent/runtime/hooks",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/settings/dialog/memory": {
        "plume/internal/core/commands",
        "plume/internal/core/commands/memory",
        "plume/internal/core/commands/skills",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/settings/dialog/personalization": {
        "plume/internal/core/agent/prompt",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/settings/dialog/plugins": {
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/settings/dialog/scripts": {
        "plume/internal/app/state/diagnostics",
        "plume/internal/core/workspace/project/scripts",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/settings/dialog/searchindex": {
        "plume/internal/core/agent/runtime/lsp",
        "plume/internal/core/agent/runtime/websearch",
        "plume/internal/core/commands/symbols",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/settings/models": {
        "plume/internal/app/settings/catalog",
        "plume/internal/app/settings/providers",
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/kit",
        "plume/internal/core/llm",
        "plume/internal/core/llm/catalog",
        "plume/internal/core/providers",
        "plume/internal/core/providers/magpie",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/settings/providers": {
        f"{P}/pluginapi",
        "plume/internal/app/state",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/enginecaps",
        "plume/internal/core/agent",
        "plume/internal/core/llm",
        "plume/internal/core/llm/catalog",
        "plume/internal/core/llm/ops",
        "plume/internal/core/llm/transfer",
        "plume/internal/core/providers",
        "plume/internal/core/providers/magpie",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/settings/storage": {
        "plume/internal/app/state",
        "plume/internal/app/state/kit",
        "plume/internal/infra/assets",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell": {
        "plume/internal/core/agent/runtime/mcp/store",
        "plume/internal/core/agent/workflow",
        "plume/internal/app/chat/composer",
        "plume/internal/app/chat/filelink",
        "plume/internal/app/chat/markdown",
        "plume/internal/app/chat/modelmenu",
        "plume/internal/app/chat/running",
        "plume/internal/app/chat/tools",
        "plume/internal/app/chat/transcript",
        "plume/internal/app/desktop/annotate",
        "plume/internal/app/desktop/bridge",
        "plume/internal/app/desktop/media",
        "plume/internal/app/desktop/onboarding",
        "plume/internal/app/desktop/overlays",
        "plume/internal/app/desktop/updater",
        "plume/internal/app/desktop/windows",
        "plume/internal/app/panel/files",
        "plume/internal/app/panel/frame",
        "plume/internal/app/panel/git",
        "plume/internal/app/panel/plan",
        "plume/internal/app/panel/preview",
        "plume/internal/app/panel/skinstudio",
        "plume/internal/app/panel/terminal",
        "plume/internal/app/settings/appearance",
        "plume/internal/app/settings/dialog",
        "plume/internal/app/settings/models",
        "plume/internal/app/settings/providers",
        "plume/internal/app/settings/storage",
        "plume/internal/app/shell/builtin",
        "plume/internal/app/shell/pluginui",
        "plume/internal/app/shell/screenhost",
        "plume/internal/app/shell/sessionctl",
        "plume/internal/app/shell/turnctl",
        "plume/internal/app/shell/turnctl/engine",
        "plume/internal/app/shell/turnhost",
        "plume/internal/app/shell/turnhost/sessionops",
        "plume/internal/app/sidebar/projects",
        "plume/internal/app/sidebar/rail",
        "plume/internal/app/sidebar/sessions",
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/enginecaps",
        "plume/internal/app/state/kit/pane",
        "plume/internal/app/state/workflow",
        "plume/internal/core/agent",
        "plume/internal/core/agent/delivery",
        "plume/internal/core/agent/tools",
        "plume/internal/core/commands",
        "plume/internal/core/commands/market",
        "plume/internal/core/llm",
        "plume/internal/core/llm/anthropic",
        "plume/internal/core/llm/images",
        "plume/internal/core/llm/ops",
        "plume/internal/core/providers",
        "plume/internal/core/providers/magpie",
        "plume/internal/core/session",
        "plume/internal/core/skinstudio",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/filechanges",
        "plume/internal/core/workspace/gitutil",
        "plume/internal/core/workspace/project",
        "plume/internal/core/workspace/sandbox",
        "plume/internal/infra/locales",
        "plume/internal/infra/platform",
        "plume/internal/infra/storage/applog",
        "plume/internal/plugin/cli",
        "plume/internal/plugin/runtime",
        "plume/internal/plugin/runtime/capext",
        "plume/internal/plugin/runtime/extproviders",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/engines/pluginsurface",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
        f"{P}/pluginapi",
        f"{P}/uischema",
    },
    "plume/internal/app/shell/builtin": {
        "plume/internal/app/shell/builtin/childchat",
        "plume/internal/app/shell/builtin/collab/review",
        "plume/internal/app/shell/builtin/collab/sessions",
        "plume/internal/app/shell/builtin/collab/sidechat",
        "plume/internal/app/shell/builtin/collab/spawnsession",
        "plume/internal/app/shell/builtin/collab/subagents",
        "plume/internal/app/shell/builtin/ops/image",
        "plume/internal/app/shell/builtin/ops/nativeui",
        "plume/internal/app/shell/builtin/ops/sessioncards",
        "plume/internal/app/shell/builtin/ops/ssh",
        "plume/internal/app/shell/builtin/ops/usage",
        "plume/internal/app/shell/builtin/scheduled",
        "plume/internal/app/shell/builtin/splitview",
        "plume/internal/app/shell/builtin/vcs/pullrequests",
        "plume/internal/app/shell/builtin/vcs/worktree",
        "plume/internal/app/shell/builtin/web/browser",
        "plume/internal/app/shell/builtin/web/preview",
        "plume/internal/app/state",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/core/agent",
        "plume/internal/core/commands",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace/project/scripts",
        "plume/internal/infra/locales",
        "plume/internal/plugin/builtin/collab/subagents/native",
        "plume/internal/plugin/runtime",
        "plume/internal/plugin/runtime/extproviders",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/childchat": {
        "plume/internal/app/chat/composer",
        "plume/internal/app/chat/transcript",
        "plume/internal/app/state",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/pane",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/collab/review": {
        "plume/internal/app/state",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/core/agent",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/commands",
        "plume/internal/core/session",
        "plume/internal/infra/locales",
        "plume/internal/plugin/builtin/collab/review",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/collab/sessions": {
        "plume/internal/app/state",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/core/agent",
        "plume/internal/core/agent/delivery",
        "plume/internal/core/agent/guard",
        "plume/internal/core/commands",
        "plume/internal/core/session",
        "plume/internal/infra/locales",
        "plume/internal/plugin/builtin/collab/sessions",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/collab/sidechat": {
        "plume/internal/app/shell/builtin/childchat",
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/enginecaps",
        "plume/internal/app/state/kit/modelpicker",
        "plume/internal/core/agent",
        "plume/internal/core/agent/delivery",
        "plume/internal/core/commands",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/infra/locales",
        "plume/internal/plugin/builtin/collab/sidechat",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/collab/spawnsession": {
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/environment",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/modelpicker",
        "plume/internal/core/agent",
        "plume/internal/core/agent/delivery",
        "plume/internal/core/commands",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace/gitutil/worktree",
        "plume/internal/core/workspace/project/scripts",
        "plume/internal/infra/locales",
        "plume/internal/plugin/builtin/collab/spawnsession",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/molecules/table",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/collab/subagents": {
        "plume/internal/app/shell/builtin/childchat",
        "plume/internal/app/shell/builtin/collab/subagents/nativeview",
        "plume/internal/app/state",
        "plume/internal/app/state/environment",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/enginecaps",
        "plume/internal/app/state/kit/modelpicker",
        "plume/internal/core/agent",
        "plume/internal/core/agent/guard",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/commands",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace/resources",
        "plume/internal/infra/locales",
        "plume/internal/plugin/builtin/collab/subagents",
        "plume/internal/plugin/builtin/collab/subagents/native",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/mascot",
        "plume/internal/ui/molecules/agentplan/status",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/collab/subagents/nativeview": {
        f"{P}/pluginapi",
        "plume/internal/app/state/kit/pane",
        "plume/internal/plugin/builtin/collab/subagents",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/ops/sessioncards": {
        "plume/internal/app/state",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/infra/locales",
        "plume/internal/plugin/builtin/ops/sessioncards",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/ops/image": {
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/core/agent",
        "plume/internal/core/commands",
        "plume/internal/core/llm",
        "plume/internal/core/llm/images",
        "plume/internal/infra/locales",
        "plume/internal/plugin/builtin/ops/image",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/ops/nativeui": {
        "plume/internal/app/state",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/core/agent",
        "plume/internal/core/session",
        "plume/internal/infra/locales",
        "plume/internal/plugin/builtin/ops/nativeui",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/ops/ssh": {
        "plume/internal/app/shell/builtin/childchat",
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/core/agent",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/commands",
        "plume/internal/core/session",
        "plume/internal/infra/locales",
        "plume/internal/infra/redact",
        "plume/internal/plugin/builtin/ops/ssh",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/edgefade",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/ops/usage": {
        "plume/internal/app/state",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/core/session",
        "plume/internal/infra/locales",
        "plume/internal/plugin/builtin/ops/usage",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/scheduled": {
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/enginecaps",
        "plume/internal/core/agent/delivery",
        "plume/internal/core/commands",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/infra/locales",
        "plume/internal/plugin/builtin/scheduled",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/splitview": {
        "plume/internal/app/desktop/windows",
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/pane",
        "plume/internal/infra/locales",
        "plume/internal/plugin/builtin/splitview",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/vcs/pullrequests": {
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/environment",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/core/agent",
        "plume/internal/core/commands",
        "plume/internal/infra/locales",
        "plume/internal/infra/storage/vault",
        "plume/internal/plugin/builtin/vcs/pullrequests",
        "plume/internal/plugin/builtin/vcs/pullrequests/forge",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/edgefade",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/engines/markdown",
        "plume/internal/ui/molecules/diffstream",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/vcs/worktree": {
        "plume/internal/app/state",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/core/session",
        "plume/internal/core/workspace/gitutil",
        "plume/internal/core/workspace/gitutil/worktree",
        "plume/internal/core/workspace/project/scripts",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/web/browser": {
        "plume/internal/app/shell/builtin/web/capture",
        "plume/internal/app/state",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/core/agent",
        "plume/internal/core/agent/runtime/websearch",
        "plume/internal/core/commands",
        "plume/internal/infra/locales",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/plugin/builtin/web/browser",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/builtin/web/capture": set(),
    "plume/internal/app/shell/builtin/web/preview": {
        "plume/internal/app/shell/builtin/web/capture",
        "plume/internal/app/state",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/core/agent",
        "plume/internal/core/agent/tools/ext",
        "plume/internal/core/commands",
        "plume/internal/infra/locales",
        "plume/internal/plugin/builtin/web/preview",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/pluginui": {
        f"{P}/pluginapi",
        f"{P}/uischema",
        "plume/internal/app/state/environment",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/engines/pluginsurface",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/screenhost": {
        f"{P}/pluginapi",
        "plume/internal/infra/locales",
        "plume/internal/infra/platform/screencap",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/plugin/runtime/capext",
        "plume/internal/ui/engines/annotate",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/sessionctl": {
        "plume/internal/app/chat/composer",
        "plume/internal/app/chat/tools",
        "plume/internal/app/desktop/media",
        "plume/internal/app/desktop/windows",
        "plume/internal/app/shell/builtin",
        "plume/internal/app/shell/turnhost/sessionops",
        "plume/internal/app/sidebar/projects",
        "plume/internal/app/sidebar/sessions",
        "plume/internal/app/state",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/pane",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace/project",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/shell/turnctl": {
        f"{P}/pluginapi",
        "plume/internal/app/chat/composer",
        "plume/internal/app/desktop/media",
        "plume/internal/app/desktop/windows",
        "plume/internal/app/settings/providers",
        "plume/internal/app/shell/builtin",
        "plume/internal/app/shell/sessionctl",
        "plume/internal/app/shell/turnctl/engine",
        "plume/internal/app/shell/turnhost",
        "plume/internal/app/shell/turnhost/sessionops",
        "plume/internal/app/sidebar/projects",
        "plume/internal/app/sidebar/sessions",
        "plume/internal/app/state",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/enginecaps",
        "plume/internal/core/agent",
        "plume/internal/core/agent/delivery",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/commands",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/filechanges",
        "plume/internal/core/workspace/project",
        "plume/internal/infra/locales",
    },
    "plume/internal/app/shell/turnctl/engine": {
        f"{P}/pluginapi",
        "plume/internal/app/shell/builtin",
        "plume/internal/app/shell/turnhost/sessionops",
        "plume/internal/app/state",
        "plume/internal/app/state/kit/enginecaps",
        "plume/internal/app/state/workflow",
        "plume/internal/core/agent",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/filechanges",
        "plume/internal/plugin/harness",
        "plume/internal/plugin/runtime",
        "plume/internal/plugin/runtime/extproviders",
        "plume/internal/plugin/runtime/mcpbridge",
    },
    "plume/internal/app/shell/turnhost": {
        "plume/internal/app/chat/filelink",
        "plume/internal/app/chat/tools",
        "plume/internal/app/desktop/media",
        "plume/internal/app/desktop/windows",
        "plume/internal/app/panel/terminal",
        "plume/internal/app/shell/turnhost/marketops",
        "plume/internal/app/shell/turnhost/sessionops",
        "plume/internal/app/sidebar/extensions",
        "plume/internal/app/sidebar/projects",
        "plume/internal/app/state",
        "plume/internal/app/state/environment",
        "plume/internal/app/state/extensions",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/enginecaps",
        "plume/internal/app/state/workflow",
        "plume/internal/core/agent",
        "plume/internal/core/agent/runtime/bgjobs",
        "plume/internal/core/agent/runtime/diagnostics",
        "plume/internal/core/agent/runtime/hooks",
        "plume/internal/core/agent/runtime/mcp",
        "plume/internal/core/agent/runtime/mcp/store",
        "plume/internal/core/agent/runtime/wakeups",
        "plume/internal/core/agent/tools/ext",
        "plume/internal/core/agent/tools/runtime",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/commands",
        "plume/internal/core/commands/market",
        "plume/internal/core/commands/memory",
        "plume/internal/core/commands/skills",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace/filechanges",
        "plume/internal/core/workspace/project/scripts",
        "plume/internal/infra/locales",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/ui/tokens/theme",
        f"{P}/pluginapi",
    },
    "plume/internal/app/shell/turnhost/marketops": {
        "plume/internal/app/state",
        "plume/internal/app/state/extensions",
        "plume/internal/core/agent/runtime/mcp/store",
        "plume/internal/core/commands/market",
        "plume/internal/core/commands/skills",
        "plume/internal/infra/locales",
    },
    "plume/internal/app/shell/turnhost/sessionops": {
        "plume/internal/app/chat/tools",
        "plume/internal/app/desktop/media",
        "plume/internal/app/desktop/windows",
        "plume/internal/app/state",
        "plume/internal/app/state/kit",
        "plume/internal/core/agent",
        "plume/internal/core/agent/delivery",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace/scratch",
        "plume/internal/infra/locales",
    },
    "plume/internal/app/sidebar/extensions": {
        "plume/internal/app/sidebar/extensions/market",
        "plume/internal/app/state/extensions",
        "plume/internal/core/agent/runtime/hooks",
        "plume/internal/core/agent/runtime/mcp",
        "plume/internal/core/agent/runtime/mcp/content",
        "plume/internal/core/agent/runtime/mcp/oauth",
        "plume/internal/core/agent/runtime/mcp/store",
        "plume/internal/core/commands/market",
        "plume/internal/core/commands/skills",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/sidebar/extensions/market": {
        "plume/internal/app/state/extensions",
        "plume/internal/core/commands/market",
        "plume/internal/infra/assets",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/engines/markdown",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/sidebar/projects": {
        "plume/internal/app/sidebar/sessions",
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/kit",
        "plume/internal/core/agent",
        "plume/internal/core/session",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/gitutil",
        "plume/internal/core/workspace/project",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/sidebar/rail": {
        "plume/internal/app/sidebar/extensions",
        "plume/internal/app/sidebar/projects",
        "plume/internal/app/sidebar/rail/meters",
        "plume/internal/app/sidebar/sessions",
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/core/session",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/edgefade",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/sidebar/rail/meters": {
        "plume/internal/app/state",
        "plume/internal/app/state/kit",
        "plume/internal/infra/locales",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/sidebar/sessions": {
        "plume/internal/app/state",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/core/llm",
        "plume/internal/core/llm/catalog",
        "plume/internal/core/session",
        "plume/internal/core/workspace/project",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/state": {
        "plume/internal/core/agent/runtime/mcp/store",
        "plume/internal/app/state/anim",
        "plume/internal/app/state/diagnostics",
        "plume/internal/app/state/environment",
        "plume/internal/app/state/extensions",
        "plume/internal/app/state/extensions/plugins",
        "plume/internal/app/state/kit",
        "plume/internal/app/state/kit/enginecaps",
        "plume/internal/app/state/kit/pane",
        "plume/internal/app/state/prefs",
        "plume/internal/app/state/workflow",
        "plume/internal/core/agent",
        "plume/internal/core/agent/delivery",
        "plume/internal/core/agent/guard",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/agent/runtime/bgjobs",
        "plume/internal/core/agent/runtime/diagnostics",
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
        "plume/internal/core/skinstudio",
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
        "plume/internal/ui/engines/pluginsurface",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/state/anim": {
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/engines/thinking",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/state/diagnostics": {
        "plume/internal/core/agent/runtime/bgjobs",
        "plume/internal/core/agent/runtime/diagnostics",
        "plume/internal/core/workspace/project/scripts",
    },
    "plume/internal/app/state/environment": {
        "plume/internal/core/workspace/gitutil",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/molecules/table",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/state/extensions": {
        f"{P}/pluginapi",
        "plume/internal/core/agent/runtime/hooks",
        "plume/internal/core/agent/runtime/mcp",
        "plume/internal/core/agent/runtime/mcp/content",
        "plume/internal/core/agent/runtime/mcp/store",
        "plume/internal/core/commands/market",
        "plume/internal/core/commands/memory",
        "plume/internal/core/commands/skills",
    },
    "plume/internal/app/state/extensions/plugins": {
        "plume/internal/app/state/environment",
        "plume/internal/core/agent",
        "plume/internal/core/commands",
        "plume/internal/infra/locales",
    },
    "plume/internal/app/state/kit": {
        "plume/internal/core/commands",
        "plume/internal/core/llm",
        "plume/internal/infra/assets",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/feedback",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/engines/richinput",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/molecules/table",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/state/kit/enginecaps": {
        f"{P}/pluginapi",
        "plume/internal/app/state/kit/pane",
    },
    "plume/internal/app/state/kit/modelpicker": {
        "plume/internal/app/state/anim",
        "plume/internal/app/state/kit",
        "plume/internal/infra/locales",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/layout/viewport",
        "plume/internal/ui/molecules/overlay",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/state/kit/pane": {
        f"{P}/pluginapi",
        "plume/internal/app/state/kit",
        "plume/internal/core/commands",
        "plume/internal/core/llm",
        "plume/internal/infra/locales",
        "plume/internal/ui/engines/markdown",
        "plume/internal/ui/engines/richinput",
        "plume/internal/ui/tokens/codetheme",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/state/prefs": {
        "plume/internal/app/state/environment",
        "plume/internal/app/state/kit",
        "plume/internal/core/agent",
        "plume/internal/core/llm",
        "plume/internal/core/workspace/project",
        "plume/internal/infra/locales",
        "plume/internal/infra/storage/prefs",
        "plume/internal/ui/tokens/codetheme",
        "plume/internal/ui/tokens/theme",
    },
    "plume/internal/app/state/workflow": {
        "plume/internal/core/agent/workflow",
        "plume/internal/core/llm",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/filechanges",
    },
    "plume/internal/core/agent": {
        "plume/internal/core/agent/compaction",
        "plume/internal/core/agent/delivery",
        "plume/internal/core/agent/guard",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/agent/runtime/bgjobs",
        "plume/internal/core/agent/runtime/diagnostics",
        "plume/internal/core/agent/runtime/wakeups",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/llm",
        "plume/internal/core/llm/catalog",
        "plume/internal/core/session",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/approval",
        "plume/internal/core/workspace/filechanges",
        "plume/internal/core/workspace/resources",
        "plume/internal/core/workspace/scratch",
        "plume/internal/infra/locales",
        "plume/internal/infra/redact",
        "plume/internal/infra/storage/jsonstore",
    },
    "plume/internal/core/agent/compaction": {
        "plume/internal/core/agent/workflow",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace/scratch",
    },
    "plume/internal/core/agent/delivery": {
        "plume/internal/core/llm",
        "plume/internal/core/session",
    },
    "plume/internal/core/agent/guard": {
        "plume/internal/core/llm",
        "plume/internal/infra/locales",
    },
    "plume/internal/core/agent/prompt": {
        "plume/internal/core/llm",
        "plume/internal/infra/locales",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/core/agent/runtime/bgjobs": {
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/sandbox",
        "plume/internal/core/workspace/scratch",
        "plume/internal/infra/redact",
    },
    "plume/internal/core/agent/runtime/diagnostics": {
        "plume/internal/infra/redact",
        "plume/internal/infra/storage/sqlitedb",
    },
    "plume/internal/core/agent/runtime/hooks": {
        "plume/internal/core/agent/runtime/diagnostics",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/sandbox",
        "plume/internal/infra/redact",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/core/agent/runtime/lsp": {
        "plume/internal/core/agent/runtime/lsp/transport",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/approval",
        "plume/internal/core/workspace/gitutil",
        "plume/internal/core/workspace/sandbox",
        "plume/internal/infra/redact",
    },
    "plume/internal/core/agent/runtime/lsp/transport": set(),
    "plume/internal/core/agent/runtime/mcp": {
        "plume/internal/core/agent/runtime/mcp/content",
        "plume/internal/core/agent/runtime/mcp/oauth",
        "plume/internal/core/agent/runtime/mcp/store",
        "plume/internal/core/agent/runtime/mcp/transport",
        "plume/internal/core/llm",
        "plume/internal/core/workspace/resources",
        "plume/internal/core/workspace/sandbox",
        "plume/internal/core/workspace/scratch",
        "plume/internal/infra/storage/vault",
    },
    "plume/internal/core/agent/runtime/mcp/content": {
        "plume/internal/core/commands",
        "plume/internal/core/workspace/scratch",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/core/agent/runtime/mcp/oauth": {
        "plume/internal/infra/netguard",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/infra/storage/vault",
    },
    "plume/internal/core/agent/runtime/mcp/store": {
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/infra/storage/vault",
    },
    "plume/internal/core/agent/runtime/mcp/transport": {
        "plume/internal/core/workspace/sandbox",
        "plume/internal/infra/netguard",
        "plume/internal/infra/redact",
    },
    "plume/internal/core/agent/runtime/wakeups": set(),
    "plume/internal/core/agent/runtime/websearch": {
        "plume/internal/core/workspace/scratch",
        "plume/internal/infra/netguard",
        "plume/internal/infra/redact",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/infra/storage/vault",
    },
    "plume/internal/core/agent/tools": {
        "plume/internal/core/agent",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/agent/runtime/bgjobs",
        "plume/internal/core/agent/tools/runtime",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/llm",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/approval",
        "plume/internal/core/workspace/resources",
        "plume/internal/infra/doctext",
        "plume/internal/infra/locales",
    },
    "plume/internal/core/agent/tools/ext": {
        "plume/internal/core/agent",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/agent/runtime/diagnostics",
        "plume/internal/core/agent/runtime/hooks",
        "plume/internal/core/agent/runtime/lsp",
        "plume/internal/core/agent/runtime/mcp",
        "plume/internal/core/agent/runtime/websearch",
        "plume/internal/core/commands/market",
        "plume/internal/core/commands/memory",
        "plume/internal/core/commands/skills",
        "plume/internal/core/commands/symbols",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/approval",
        "plume/internal/core/workspace/resources",
        "plume/internal/core/workspace/scratch",
        "plume/internal/infra/redact",
        "plume/internal/infra/storage/vault",
    },
    "plume/internal/core/agent/tools/runtime": {
        "plume/internal/core/agent",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/agent/runtime/bgjobs",
        "plume/internal/core/agent/runtime/wakeups",
        "plume/internal/core/llm",
        "plume/internal/core/workspace/approval",
        "plume/internal/core/workspace/filechanges",
        "plume/internal/core/workspace/sandbox",
        "plume/internal/infra/locales",
    },
    "plume/internal/core/agent/workflow": {
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/core/commands": set(),
    "plume/internal/core/commands/market": {
        "plume/internal/core/agent/runtime/mcp/store",
        "plume/internal/core/commands/skills",
        "plume/internal/core/workspace/resources",
        "plume/internal/infra/netguard",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/core/commands/memory": {
        "plume/internal/infra/redact",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/core/commands/skills": {
        "plume/internal/core/commands",
        "plume/internal/core/workspace/resources",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/core/commands/symbols": set(),
    "plume/internal/core/llm": {
        "plume/internal/infra/locales",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/core/llm/anthropic": {
        "plume/internal/core/llm",
        "plume/internal/infra/locales",
    },
    "plume/internal/core/llm/catalog": {
        "plume/internal/core/llm",
    },
    "plume/internal/core/llm/images": {
        "plume/internal/infra/netguard",
    },
    "plume/internal/core/llm/openai": {
        "plume/internal/core/llm",
        "plume/internal/infra/locales",
    },
    "plume/internal/core/llm/ops": {
        "plume/internal/core/llm",
        "plume/internal/core/llm/anthropic",
        "plume/internal/core/llm/openai",
    },
    "plume/internal/core/llm/transfer": {
        "plume/internal/core/llm",
    },
    "plume/internal/core/providers": {
        "plume/internal/core/llm",
        "plume/internal/core/llm/catalog",
        "plume/internal/core/providers/magpie",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/infra/storage/vault",
    },
    "plume/internal/core/providers/magpie": {
        "plume/internal/infra/locales",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/core/session": {
        "plume/internal/core/llm",
        "plume/internal/infra/locales",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/infra/storage/sqlitedb",
    },
    "plume/internal/core/skinstudio": {
        f"{P}/uischema",
        "plume/internal/core/agent",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/llm",
        "plume/internal/core/skinstudio/background",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/core/skinstudio/background": {
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/core/workspace": {
        "plume/internal/infra/locales",
    },
    "plume/internal/core/workspace/approval": {
        "plume/internal/core/workspace",
        "plume/internal/infra/locales",
    },
    "plume/internal/core/workspace/filechanges": {
        "plume/internal/core/llm",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/gitutil",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/core/workspace/gitutil": {
        "plume/internal/infra/locales",
        "plume/internal/infra/platform",
    },
    "plume/internal/core/workspace/gitutil/worktree": {
        "plume/internal/core/workspace/gitutil",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/core/workspace/project": {
        "plume/internal/infra/locales",
        "plume/internal/infra/storage/jsonstore",
    },
    "plume/internal/core/workspace/project/scripts": {
        "plume/internal/core/agent/runtime/bgjobs",
        "plume/internal/infra/locales",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/core/workspace/resources": {
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/scratch",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/core/workspace/sandbox": {
        "plume/internal/core/workspace",
        "plume/internal/infra/locales",
    },
    "plume/internal/core/workspace/scratch": {
        "plume/internal/core/workspace",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/infra/assets": set(),
    "plume/internal/infra/doctext": set(),
    "plume/internal/infra/locales": set(),
    "plume/internal/infra/netguard": set(),
    "plume/internal/infra/platform": set(),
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
    "plume/internal/plugin/builtin/collab/review": {
        "plume/internal/core/agent",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/llm",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/scratch",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/plugin/builtin/collab/sessions": {
        "plume/internal/core/agent",
        "plume/internal/core/agent/delivery",
        "plume/internal/core/agent/guard",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace/gitutil",
    },
    "plume/internal/plugin/builtin/collab/sidechat": {
        "plume/internal/core/agent",
        "plume/internal/core/agent/delivery",
        "plume/internal/core/agent/guard",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace/gitutil",
        "plume/internal/infra/storage/jsonstore",
    },
    "plume/internal/plugin/builtin/collab/spawnsession": {
        "plume/internal/core/agent",
        "plume/internal/core/agent/delivery",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace/gitutil",
        "plume/internal/core/workspace/gitutil/worktree",
    },
    "plume/internal/plugin/builtin/collab/subagents": {
        "plume/internal/core/agent",
        "plume/internal/core/agent/delivery",
        "plume/internal/core/agent/guard",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/llm",
        "plume/internal/core/workspace/resources",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/plugin/builtin/collab/subagents/native": {
        "plume/internal/plugin/builtin/collab/subagents",
    },
    "plume/internal/plugin/builtin/documents": {
        "plume/internal/infra/doctext",
    },
    "plume/internal/plugin/builtin/ops/image": {
        "plume/internal/core/agent",
        "plume/internal/core/llm",
        "plume/internal/core/llm/images",
        "plume/internal/core/workspace/approval",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/plugin/builtin/ops/nativeui": {
        "plume/internal/core/agent",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/agent/tools/ext",
        "plume/internal/core/llm",
    },
    "plume/internal/plugin/builtin/ops/sessioncards": set(),
    "plume/internal/plugin/builtin/ops/ssh": {
        "plume/internal/core/agent",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/llm",
        "plume/internal/infra/redact",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/infra/storage/vault",
    },
    "plume/internal/plugin/builtin/ops/usage": {
        "plume/internal/core/session",
    },
    "plume/internal/plugin/builtin/scheduled": {
        "plume/internal/infra/storage/jsonstore",
    },
    "plume/internal/plugin/builtin/splitview": set(),
    "plume/internal/plugin/builtin/vcs/pullrequests": {
        "plume/internal/core/agent",
        "plume/internal/core/llm",
        "plume/internal/core/workspace/gitutil",
        "plume/internal/infra/redact",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/infra/storage/vault",
        "plume/internal/plugin/builtin/vcs/pullrequests/forge",
    },
    "plume/internal/plugin/builtin/vcs/pullrequests/forge": {
        "plume/internal/infra/netguard",
        "plume/internal/infra/redact",
    },
    "plume/internal/plugin/builtin/web/browser": {
        "plume/internal/core/agent",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/llm",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/approval",
        "plume/internal/infra/storage/jsonstore",
    },
    "plume/internal/plugin/builtin/web/preview": {
        "plume/internal/core/agent",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/llm",
        "plume/internal/core/workspace",
        "plume/internal/infra/storage/jsonstore",
    },
    "plume/internal/plugin/cli": {
        f"{P}/pluginapi",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/plugin/host/trust",
    },
    "plume/internal/plugin/cli/plume-plugin": {
        "plume/internal/plugin/cli",
    },
    "plume/internal/plugin/harness": {
        "plume/internal/core/agent",
        "plume/internal/core/agent/compaction",
        "plume/internal/core/agent/delivery",
        "plume/internal/core/agent/guard",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/agent/runtime/diagnostics",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/infra/locales",
        "plume/internal/infra/redact",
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
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/plugin/host/uibatch": {
        f"{P}/uischema",
    },
    "plume/internal/plugin/runtime": {
        "plume/internal/core/agent/runtime/mcp",
        "plume/internal/core/agent/runtime/mcp/oauth",
        "plume/internal/core/agent/runtime/mcp/store",
        "plume/internal/core/agent/runtime/mcp/transport",
        "plume/internal/infra/netguard",
        f"{P}/pluginapi",
        f"{P}/uischema",
        "plume/internal/core/agent",
        "plume/internal/core/providers",
        "plume/internal/infra/storage/vault",
        "plume/internal/plugin/host",
        "plume/internal/plugin/host/capgate",
        "plume/internal/plugin/host/services",
        "plume/internal/plugin/runtime/agentbridge",
        "plume/internal/plugin/runtime/capext",
        "plume/internal/plugin/runtime/capimpl",
        "plume/internal/plugin/runtime/extproviders",
        "plume/internal/plugin/runtime/mcpbridge",
        "plume/internal/plugin/runtime/noderuntime",
        "plume/internal/plugin/runtime/procstdio",
        "plume/internal/plugin/sandbox",
        "plume/internal/ui/engines/pluginsurface",
    },
    "plume/internal/plugin/runtime/agentbridge": {
        f"{P}/pluginapi",
        "plume/internal/core/agent",
        "plume/internal/core/agent/prompt",
        "plume/internal/core/llm",
    },
    "plume/internal/plugin/runtime/capext": {
        f"{P}/pluginapi",
        "plume/internal/core/llm",
        "plume/internal/core/session",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/resources",
        "plume/internal/infra/redact",
        "plume/internal/plugin/host/capgate",
        "plume/internal/plugin/runtime/capimpl",
        "plume/internal/plugin/runtime/extproviders",
    },
    "plume/internal/plugin/runtime/capimpl": {
        f"{P}/pluginapi",
        "plume/internal/core/agent",
        "plume/internal/core/agent/workflow",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/approval",
        "plume/internal/core/workspace/filechanges",
        "plume/internal/core/workspace/sandbox",
        "plume/internal/core/workspace/scratch",
        "plume/internal/infra/netguard",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/infra/storage/vault",
        "plume/internal/plugin/host/capgate",
    },
    "plume/internal/plugin/runtime/extproviders": {
        f"{P}/pluginapi",
        "plume/internal/core/llm",
        "plume/internal/core/providers",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/plugin/runtime/procstdio",
    },
    "plume/internal/plugin/runtime/mcpbridge": {
        "plume/internal/core/agent/runtime/mcp/store",
        "plume/internal/core/agent/runtime/mcp/transport",
        "plume/internal/plugin/runtime/procstdio",
        f"{P}/pluginapi",
        "plume/internal/core/agent",
        "plume/internal/core/llm",
        "plume/internal/core/workspace/resources",
    },
    "plume/internal/plugin/runtime/noderuntime": {
        "plume/internal/infra/netguard",
        "plume/internal/infra/storage/atomicfile",
    },
    "plume/internal/plugin/runtime/procstdio": {
        f"{P}/pluginapi",
        "plume/internal/core/workspace",
        "plume/internal/core/workspace/sandbox",
        "plume/internal/infra/redact",
        "plume/internal/infra/storage/atomicfile",
        "plume/internal/plugin/host/capgate",
    },
    "plume/internal/plugin/sandbox": {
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
        "plume/internal/ui/atoms/action",
        "plume/internal/ui/atoms/display",
        "plume/internal/ui/atoms/edgefade",
        "plume/internal/ui/atoms/layout",
        "plume/internal/ui/atoms/primitive",
        "plume/internal/ui/molecules/form",
        "plume/internal/ui/tokens/icons",
        "plume/internal/ui/tokens/motion",
        "plume/internal/ui/tokens/theme",
        f"{P}/uischema",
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
    "plume/internal/ui/tokens/motion": set(),
    "plume/internal/ui/tokens/theme": {
        "plume/internal/ui/tokens/motion",
    },
}

DOMAIN_OR_BASE = {
    "plume/internal/core/agent",
    "plume/internal/core/agent/compaction",
    "plume/internal/core/agent/delivery",
    "plume/internal/core/agent/guard",
    "plume/internal/core/agent/prompt",
    "plume/internal/core/agent/runtime/bgjobs",
    "plume/internal/core/agent/runtime/diagnostics",
    "plume/internal/core/agent/runtime/hooks",
    "plume/internal/core/agent/runtime/lsp",
    "plume/internal/core/agent/runtime/lsp/transport",
    "plume/internal/core/agent/runtime/mcp",
    "plume/internal/core/agent/runtime/mcp/content",
    "plume/internal/core/agent/runtime/mcp/oauth",
    "plume/internal/core/agent/runtime/mcp/store",
    "plume/internal/core/agent/runtime/mcp/transport",
    "plume/internal/core/agent/runtime/wakeups",
    "plume/internal/core/agent/runtime/websearch",
    "plume/internal/core/agent/tools",
    "plume/internal/core/agent/tools/ext",
    "plume/internal/core/agent/tools/runtime",
    "plume/internal/core/agent/workflow",
    "plume/internal/core/commands",
    "plume/internal/core/commands/market",
    "plume/internal/core/commands/memory",
    "plume/internal/core/commands/skills",
    "plume/internal/core/commands/symbols",
    "plume/internal/core/llm",
    "plume/internal/core/llm/anthropic",
    "plume/internal/core/llm/catalog",
    "plume/internal/core/llm/images",
    "plume/internal/core/llm/openai",
    "plume/internal/core/llm/ops",
    "plume/internal/core/llm/transfer",
    "plume/internal/core/providers",
    "plume/internal/core/providers/magpie",
    "plume/internal/core/session",
    "plume/internal/core/skinstudio",
    "plume/internal/core/skinstudio/background",
    "plume/internal/core/workspace",
    "plume/internal/core/workspace/approval",
    "plume/internal/core/workspace/filechanges",
    "plume/internal/core/workspace/gitutil",
    "plume/internal/core/workspace/gitutil/worktree",
    "plume/internal/core/workspace/project",
    "plume/internal/core/workspace/project/scripts",
    "plume/internal/infra/storage/actor",
    "plume/internal/infra/storage/prefs",
    "plume/internal/infra/storage/vault",
    "plume/internal/core/workspace/resources",
    "plume/internal/core/workspace/sandbox",
    "plume/internal/core/workspace/scratch",
    "plume/internal/infra/assets",
    "plume/internal/infra/doctext",
    "plume/internal/infra/locales",
    "plume/internal/infra/netguard",
    "plume/internal/infra/platform",
    "plume/internal/infra/platform/ota",
    "plume/internal/infra/platform/ota/otagen",
    "plume/internal/infra/platform/screencap",
    "plume/internal/infra/redact",
    "plume/internal/infra/storage/applog",
    "plume/internal/infra/storage/atomicfile",
    "plume/internal/infra/storage/jsonstore",
    "plume/internal/infra/storage/prefs",
    "plume/internal/infra/storage/sqlitedb",
    "plume/internal/infra/storage/vault",
    "plume/internal/plugin/builtin/collab/review",
    "plume/internal/plugin/builtin/collab/sessions",
    "plume/internal/plugin/builtin/collab/sidechat",
    "plume/internal/plugin/builtin/collab/spawnsession",
    "plume/internal/plugin/builtin/collab/subagents",
    "plume/internal/plugin/builtin/collab/subagents/native",
    "plume/internal/plugin/builtin/documents",
    "plume/internal/plugin/builtin/ops/image",
    "plume/internal/plugin/builtin/ops/nativeui",
    "plume/internal/plugin/builtin/ops/sessioncards",
    "plume/internal/plugin/builtin/ops/ssh",
    "plume/internal/plugin/builtin/ops/usage",
    "plume/internal/plugin/builtin/scheduled",
    "plume/internal/plugin/builtin/splitview",
    "plume/internal/plugin/builtin/vcs/pullrequests",
    "plume/internal/plugin/builtin/vcs/pullrequests/forge",
    "plume/internal/plugin/builtin/web/browser",
    "plume/internal/plugin/builtin/web/preview",
    "plume/internal/plugin/cli",
    "plume/internal/plugin/cli/plume-plugin",
    "plume/internal/plugin/harness",
    "plume/internal/plugin/host",
    "plume/internal/plugin/host/capgate",
    "plume/internal/plugin/host/services",
    "plume/internal/plugin/host/steward",
    "plume/internal/plugin/host/transport",
    "plume/internal/plugin/host/trust",
    "plume/internal/plugin/host/uibatch",
    "plume/internal/plugin/runtime/agentbridge",
    "plume/internal/plugin/runtime/capext",
    "plume/internal/plugin/runtime/capimpl",
    "plume/internal/plugin/runtime/extproviders",
    "plume/internal/plugin/runtime/mcpbridge",
    "plume/internal/plugin/runtime/noderuntime",
    "plume/internal/plugin/runtime/procstdio",
    "plume/internal/plugin/sandbox",
}


def parse_json_stream(path: str):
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


def is_project_import(imp: str) -> bool:
    return imp == "plume" or imp.startswith("plume/") or imp == P or imp.startswith(P + "/")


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


def parse_args(argv):
    parser = argparse.ArgumentParser(
        description="校验 Plume 双模块生产包直接导入白名单（含跨平台三端并集双向紧致校验）、纯标准库传递依赖、外部夹具与 e2e 标签隔离。"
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
    parser.add_argument(
        "--extra-root-json",
        action="append",
        default=[],
        help="附加平台（如 linux / windows）的根模块 go list -json ./... 输出文件，可重复指定。",
    )
    parser.add_argument(
        "--extra-e2e-root-json",
        action="append",
        default=[],
        help="附加平台（如 linux / windows）的根包 -tags=e2e -json . 输出文件，可重复指定。",
    )
    parser.add_argument(
        "--no-strict-matrix",
        action="store_true",
        help="跳过 ALLOWED_MATRIX 反向过期边与幽灵包校验（仅用于局部诊断，默认强制开启）。",
    )
    return parser.parse_args(argv)


def main(argv=None) -> int:
    args = parse_args(sys.argv[1:] if argv is None else argv)

    errors = []
    seen_errors = set()

    def add_error(msg: str) -> None:
        if msg not in seen_errors:
            seen_errors.add(msg)
            errors.append(msg)

    root_json_paths = [args.root_json, *args.extra_root_json]
    root_pkg_sets = []
    all_lists_nonempty = True
    for path in root_json_paths:
        pkgs = parse_json_stream(path)
        if not pkgs:
            add_error(f"根模块列表未返回任何 Go 包: {path}")
            all_lists_nonempty = False
        root_pkg_sets.append(pkgs)

    pkg_pkgs = parse_json_stream(args.pkg_json)
    if not pkg_pkgs:
        add_error("pkg/ 模块未返回任何 Go 包")
        all_lists_nonempty = False

    seen_sdk = set()
    seen_pkgs = set()
    actual_union = {}
    pkg_failed = set()

    def check_package_list(pkgs, expected_mod):
        for obj in pkgs:
            imp_path = obj.get("ImportPath", "")
            mod = (obj.get("Module") or {}).get("Path", "")
            go_files = obj.get("GoFiles") or []
            imports = obj.get("Imports") or []
            seen_pkgs.add(imp_path)

            pkg_err = False

            def pkg_error(msg: str) -> None:
                nonlocal pkg_err
                pkg_err = True
                add_error(msg)

            if mod != expected_mod:
                pkg_error(f"包 {imp_path} 所属 module={mod!r} 与预期 {expected_mod!r} 不符")
            if not go_files:
                pkg_error(f"包 {imp_path} 不含任何生产 GoFiles")
            if imp_path not in ALLOWED_MATRIX:
                pkg_error(f"未列入生产依赖白名单的包: {imp_path}")
                pkg_failed.add(imp_path)
                continue
            if expected_mod == P:
                seen_sdk.add(imp_path)

            allow = ALLOWED_MATRIX[imp_path]
            proj_used = actual_union.setdefault(imp_path, set())

            for dep in imports:
                if dep == "plume":
                    pkg_error(f"{imp_path} 禁止反向依赖根包 plume")
                    continue
                if dep == "plume/internal/app/shell" and imp_path != "plume":
                    pkg_error(f"{imp_path} 禁止反向依赖桌面主壳包 plume/internal/app/shell")
                    continue
                if dep.startswith("plume/internal/app/shell/") and not (
                    imp_path == "plume/internal/app/shell" or imp_path.startswith("plume/internal/app/shell/")
                ):
                    pkg_error(f"{imp_path} 禁止反向依赖桌面壳子包: {dep}")
                    continue
                if imp_path.startswith("plume/internal/app/") and (
                    dep == "plume/internal/plugin/host"
                    or dep.startswith("plume/internal/plugin/host/")
                    or dep == f"{P}/pluginsdk"
                    or dep.startswith(f"{P}/pluginsdk/")
                ):
                    pkg_error(f"应用层包 {imp_path} 禁止直引 plugin/host 或 pluginsdk（须经 plugin/runtime）: {dep}")
                    continue
                biz_domains = {"panel", "settings", "desktop", "sidebar", "chat"}
                if imp_path.startswith("plume/internal/app/") and dep.startswith("plume/internal/app/"):
                    src_dom = imp_path.split("/")[3] if len(imp_path.split("/")) > 3 else ""
                    dst_dom = dep.split("/")[3] if len(dep.split("/")) > 3 else ""
                    if src_dom == "state" and dst_dom in (biz_domains | {"shell"}):
                        pkg_error(f"状态底座包 {imp_path} 禁止反向依赖业务域或壳层: {dep}")
                        continue
                    if src_dom in biz_domains and dst_dom in biz_domains and src_dom != dst_dom:
                        pkg_error(f"垂直业务域横向越界互引（ADR-0005 须经显式 Host 结构体由 shell 装配）: {imp_path} -> {dep}")
                        continue
                    if src_dom == "panel" and dst_dom == "panel" and imp_path != "plume/internal/app/panel/frame":
                        pkg_error(f"面板叶子原子包禁止横向互引（仅 panel/frame 可组合子面板）: {imp_path} -> {dep}")
                        continue
                if dep == P:
                    pkg_error(f"{imp_path} 禁止直接引用无子包根路径 {P}")
                    continue
                if imp_path.startswith("plume/internal/ui/"):
                    if dep.startswith("plume/internal/app/") or dep.startswith("plume/internal/core/"):
                        pkg_error(f"UI 包 {imp_path} 严禁依赖应用层或业务领域包: {dep}")
                        continue
                    if (
                        dep == "plume/internal/plugin/host"
                        or dep.startswith("plume/internal/plugin/host/")
                        or dep == f"{P}/pluginsdk"
                        or dep.startswith(f"{P}/pluginsdk/")
                    ):
                        pkg_error(f"UI 包 {imp_path} 严禁引用 pluginhost 或 pluginsdk: {dep}")
                        continue
                    ui_ranks = {"tokens": 0, "atoms": 1, "molecules": 2, "engines": 3}
                    src_tier = imp_path.split("/")[3] if len(imp_path.split("/")) > 3 else ""
                    if dep.startswith("plume/internal/ui/"):
                        dst_tier = dep.split("/")[3] if len(dep.split("/")) > 3 else ""
                        if src_tier in ui_ranks and dst_tier in ui_ranks and ui_ranks[src_tier] < ui_ranks[dst_tier]:
                            pkg_error(f"UI 四级原子单向约束违例（{src_tier} 禁止反向依赖 {dst_tier}）: {imp_path} -> {dep}")
                            continue
                if is_project_import(dep):
                    proj_used.add(dep)
                    if dep not in allow:
                        pkg_error(f"越层或未允许的本地/契约依赖: {imp_path} -> {dep}")
                is_zero_gui_pkg = imp_path in DOMAIN_OR_BASE or imp_path.startswith(
                    (
                        "plume/internal/infra/",
                        "plume/internal/core/",
                        "plume/internal/plugin/harness",
                        "plume/internal/plugin/host",
                        "plume/internal/plugin/builtin/",
                    )
                )
                if is_zero_gui_pkg and is_forbidden_ui_import(dep):
                    pkg_error(f"领域/基础包 {imp_path} 禁止依赖 UI/动效库: {dep}")
                if dep == "github.com/egoist/mygo/plugins/sqlite" or dep.startswith("github.com/egoist/mygo/plugins/sqlite/"):
                    allowed_sqlite_pkgs = {
                        "plume/internal/infra/storage/sqlitedb",
                        "plume/internal/plugin/builtin/documents",
                        "plume/internal/plugin/builtin/web/browser",
                    }
                    if imp_path not in allowed_sqlite_pkgs:
                        pkg_error(f"包 {imp_path} 禁止直引 SQLite（须经 plume/internal/infra/storage/sqlitedb）: {dep}")
                if (imp_path == "plume/internal/plugin/host" or imp_path.startswith("plume/internal/plugin/host/")) and dep.startswith(
                    "github.com/egoist/mygo"
                ):
                    pkg_error(f"{imp_path} 禁止依赖桌面/图形库: {dep}")

            if pkg_err:
                pkg_failed.add(imp_path)

    for root_pkgs in root_pkg_sets:
        check_package_list(root_pkgs, "plume")
    check_package_list(pkg_pkgs, P)

    if seen_sdk != SDK_PKGS:
        add_error(f"pkg/ 公开包集合不匹配: got={sorted(seen_sdk)} want={sorted(SDK_PKGS)}")

    # 校验 pkg/ 传递依赖全为标准库（除三个 P/*），且公共包本身无 CgoFiles。
    pkg_deps = parse_json_stream(args.pkg_deps)
    if not pkg_deps:
        add_error("pkg/ 传递依赖列表为空")
    for obj in pkg_deps:
        ip = obj.get("ImportPath", "")
        is_std = bool(obj.get("Standard", False))
        cgo_files = obj.get("CgoFiles") or []
        if ip in SDK_PKGS:
            if cgo_files:
                add_error(f"公共契约包 {ip} 禁止包含 CgoFiles: {cgo_files}")
        elif not is_std:
            add_error(f"pkg/ 模块引入了非标准库依赖: {ip}")

    # 校验 pkg/ 的 go list -m all 仅有自身。
    with open(args.pkg_mods, "r", encoding="utf-8") as f:
        mods = [line.strip() for line in f if line.strip()]
    if mods != [P]:
        add_error(f"pkg/ 的 go list -m all 只能包含 [{P}]，实际为: {mods}")

    # 校验 internal/plugin/host 传递依赖只含自身子包、纯标准库原语 atomicfile、P/pluginapi、P/uischema 与标准库、无 cgo。
    host_deps = parse_json_stream(args.host_deps)
    allowed_host_nonstd = {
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
    }
    for obj in host_deps:
        ip = obj.get("ImportPath", "")
        is_std = bool(obj.get("Standard", False))
        cgo_files = obj.get("CgoFiles") or []
        if ip in allowed_host_nonstd:
            if cgo_files:
                add_error(f"{ip} 禁止包含 CgoFiles: {cgo_files}")
        elif not is_std:
            add_error(f"plume/internal/plugin/host 引入了未允许的非标准库传递依赖: {ip}")

    # 校验外部夹具模块依赖仅含自身、P/* 与标准库，无应用/UI/cgo。
    fixture_deps = parse_json_stream(args.fixture_deps)
    if not fixture_deps:
        add_error("外部夹具依赖列表为空")
    allowed_fixture_nonstd = {"example.invalid/plume-fixture"} | SDK_PKGS
    found_fixture_root = False
    for obj in fixture_deps:
        ip = obj.get("ImportPath", "")
        is_std = bool(obj.get("Standard", False))
        cgo_files = obj.get("CgoFiles") or []
        if ip == "example.invalid/plume-fixture":
            found_fixture_root = True
        if ip in allowed_fixture_nonstd:
            if cgo_files:
                add_error(f"外部夹具相关包 {ip} 禁止包含 CgoFiles: {cgo_files}")
        elif not is_std:
            add_error(f"外部夹具引入了未允许的非标准库依赖: {ip}")
    if not found_fixture_root:
        add_error("外部夹具模块名必须为 example.invalid/plume-fixture")

    # 校验干净 GOFLAGS 下根包依赖：无夹具、无 pluginsdk、无 automation；-tags=e2e 恰有 1 份 automation。
    with open(args.clean_deps, "r", encoding="utf-8") as f:
        clean_deps = [line.strip() for line in f if line.strip()]
    with open(args.e2e_deps, "r", encoding="utf-8") as f:
        e2e_deps = [line.strip() for line in f if line.strip()]

    for forbidden in (
        "example.invalid/plume-fixture",
        f"{P}/pluginsdk",
        "github.com/egoist/mygo/plugins/automation",
    ):
        if forbidden in clean_deps:
            add_error(f'干净 GOFLAGS="" 构建的根包依赖中禁止包含 {forbidden}')

    auto_count = sum(1 for d in e2e_deps if d == "github.com/egoist/mygo/plugins/automation")
    if auto_count != 1:
        add_error(f"-tags=e2e 下 github.com/egoist/mygo/plugins/automation 期望计数为 1，实际为 {auto_count}")

    for forbidden in ("example.invalid/plume-fixture", f"{P}/pluginsdk"):
        if forbidden in e2e_deps:
            add_error(f"-tags=e2e 构建的根包传递依赖中同样禁止包含 {forbidden}")

    e2e_root_paths = [args.e2e_root_json, *args.extra_e2e_root_json]
    allowed_e2e_direct = {
        "plume/internal/app/shell",
        "github.com/egoist/mygo/plugins/automation",
    }
    for e2e_path in e2e_root_paths:
        e2e_root_pkgs = parse_json_stream(e2e_path)
        if len(e2e_root_pkgs) != 1 or e2e_root_pkgs[0].get("ImportPath") != "plume":
            add_error(f"-tags=e2e 下根包元信息异常 ({e2e_path}): {e2e_root_pkgs!r}")
        else:
            for dep in e2e_root_pkgs[0].get("Imports") or []:
                if dep not in allowed_e2e_direct:
                    add_error(f"-tags=e2e 下根包 plume 禁止新增直接依赖 {dep}（仅允许 {sorted(allowed_e2e_direct)}）")
                if is_project_import(dep):
                    actual_union.setdefault("plume", set()).add(dep)

    # 反向紧致校验（默认强制）：拦截已不存在的幽灵包与三端并集+e2e 均未使用的过期允许边。
    if not args.no_strict_matrix and all_lists_nonempty:
        for ghost in sorted(set(ALLOWED_MATRIX) - seen_pkgs):
            add_error(f"ALLOWED_MATRIX 存在已删除/不存在的幽灵包（请移除）: {ghost}")
        for pkg in sorted(ALLOWED_MATRIX):
            if pkg not in seen_pkgs:
                continue
            stale = sorted(ALLOWED_MATRIX[pkg] - actual_union.get(pkg, set()))
            for dep in stale:
                pkg_failed.add(pkg)
                add_error(f"ALLOWED_MATRIX 存在过期未用允许边（三端并集+e2e 均未使用，请移除）: {pkg} -> {dep}")

    for imp_path in sorted(seen_pkgs):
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

    strict_note = "且 0 过期边" if not args.no_strict_matrix else "（已跳过反向紧致校验）"
    print(
        f"check-imports: 已核对 {len(seen_pkgs)} 个双模块生产包（{len(root_json_paths)} 平台并集）、外部夹具及 e2e 标签隔离，全部符合依赖白名单{strict_note}。"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
