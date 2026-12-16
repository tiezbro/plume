---
name: plume-plugin
description: 编写、校验、测试并本地安装 Plume v2 插件（默认 TypeScript/Node + 隔离 HTML 视图，同时支持 Go 原生二进制与原生轻槽位），覆盖 manifest.json v2、@plumeai/plugin-sdk、window.plume 与 plume-plugin CLI 全闭环。
---

# Plume 插件 v2 开发技能（`$plume-plugin`）

你正在协助用户在 **Plume 原生桌面端插件体系 v2** 下从零设计、编写、测试、构建并本地安装一个插件。所有插件均严格遵循 **纯 v2 协议**（`manifestVersion: 2`、`api: { major: 2, minMinor: 0, maxMinor: 0 }`），严禁使用任何旧版协议或旧版配置格式。

## 1. 轨道选型：默认 TypeScript / Node + HTML，按需选用 Go 原生二进制

| 维度 | 轨道 A：TypeScript / Node + HTML（**默认推荐**） | 轨道 B：Go 原生二进制（高性能 / 闭源） |
| --- | --- | --- |
| `manifest.runtime` | `"node"` | `"native-bin"` |
| 后端 SDK | `@plumeai/plugin-sdk`（纯 TS + Node 24 ESM，零运行时第三方依赖） | `github.com/wJiaaa/plume/pkg`（`pluginapi` / `pluginsdk` / `uischema`，Go ≥ 1.22，零第三方依赖、零 cgo） |
| 交付产物 | 单文件 ESM `dist/index.mjs`（≤ 32 MiB）+ 可选静态 `ui/` | `bin/<os>-<arch>/plugin`（Windows 为 `plugin.exe`，≤ 256 MiB） |
| 跨平台分发 | 一份产物直接运行于 macOS / Linux / Windows，用户无需装 Go 或本机 Node | 需为每个目标平台分别构建并在 `artifacts` 登记 SHA-256 |
| 单元测试 | `@plumeai/plugin-sdk/testing`（`createTestHarness` 内存流假宿主） | `github.com/wJiaaa/plume/pkg/pluginsdk/plugintest`（`plugintest.New` 内存管道假宿主） |

> 除非用户明确要求 Go 二进制、重度 CPU 计算或闭源分发，**默认一律采用 TypeScript / Node + HTML（`runtime: "node"`）轨道**。

---

## 2. 目录布局与 `manifest.json` v2 模板

插件根目录名**必须精确等于 `manifest.id`**（反向域名格式，如 `com.example.weather`，严禁占用保留命名空间 `plume.*`，目录内严禁任何符号链接）：

```text
<plugin-id>/
├── manifest.json            # manifestVersion: 2，<= 128 KiB，严格 UTF-8 无重复键
├── dist/index.mjs           # runtime="node" 必需，单文件打包 ESM，<= 32 MiB
├── dist/build.json          # {"sdkVersion":"2.0.0", ...} 构建元信息
├── ui/                      # 可选：隔离 HTML 视图静态资产（须全部登记到 uiAssets 白名单）
│   ├── index.html
│   └── app.js / app.css
├── bin/<os>-<arch>/plugin   # runtime="native-bin" 必需
├── skills/                  # 可选：随插件附带的 Agent 技能
├── .mcp.json                # 可选：随插件附带的受管 MCP 连接器
├── icon.png                 # 可选：<= 2 MiB
└── README.md                # 建议提供：安装说明与权限说明
```

### 2.1 TypeScript / Node（`runtime: "node"`）最小 `manifest.json`

```json
{
  "manifestVersion": 2,
  "id": "com.example.hello",
  "version": "0.1.0",
  "displayName": "Hello Plume",
  "description": "演示 TypeScript/Node 后端工具与隔离 HTML 面板的 Plume v2 插件。",
  "api": { "major": 2, "minMinor": 0, "maxMinor": 0 },
  "runtime": "node",
  "artifacts": {
    "any": {
      "path": "dist/index.mjs",
      "sha256": "<64位小写hex>"
    }
  },
  "uiAssets": [
    { "path": "ui/index.html", "sha256": "<64位小写hex>" }
  ],
  "activation": { "mode": "onDemand" },
  "tools": [
    {
      "name": "hello_fetch",
      "title": "Hello Fetch",
      "description": "调用受控网络代理拉取示例数据并返回摘要。",
      "readOnly": true,
      "inputSchema": {
        "type": "object",
        "additionalProperties": false,
        "properties": {
          "query": { "type": "string", "description": "查询关键词" }
        },
        "required": ["query"]
      }
    }
  ],
  "capabilities": [
    { "name": "settings.read", "reason": "读取插件配置" },
    { "name": "net.fetch", "domains": ["api.example.com"], "reason": "访问外部只读接口" }
  ],
  "uiSlots": [
    { "kind": "panel", "id": "main-panel", "title": "Hello 面板", "entry": "ui/index.html" }
  ]
}
```

### 2.2 Go 原生二进制（`runtime: "native-bin"`）关键差异

- `runtime` 填 `"native-bin"`；
- `artifacts` 按平台键（如 `"darwin-arm64"`、`"darwin-amd64"`、`"linux-amd64"`、`"windows-amd64"`）登记 `bin/<os>-<arch>/plugin`（Windows 为 `.exe`）与对应 SHA-256；
- `go.mod` 固定 `go 1.22.0` 起步、执行所有 Go 命令时显式设置 `GOWORK=off` 与 `CGO_ENABLED=0`。

---

## 3. 最小代码模板

### 3.1 TypeScript / Node 后端（`src/index.ts`）

```ts
import { pathToFileURL } from "node:url";
import { definePlugin, PluginError } from "@plumeai/plugin-sdk";

const plugin = definePlugin({
  id: "com.example.hello",
  version: "0.1.0",
  setup(ctx) {
    ctx.tool<{ query: string }>("hello_fetch", {
      async run(input, run) {
        if (!input.query) {
          throw new PluginError("invalid_argument", "query is required");
        }
        await run.progress("正在请求接口...");
        const resp = await run.fetch({
          url: `https://api.example.com/search?q=${encodeURIComponent(input.query)}`,
        });
        return { content: await resp.text() };
      },
    });

    ctx.onUIRPC("ping", async (args) => ({ ok: true, echo: args }));
  },
});

export default plugin;

// 作为独立产物 dist/index.mjs 启动时挂载 stdio 协议循环（避免测试导入时自动阻塞 stdin）。
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  void plugin.run();
}
```

### 3.2 隔离 HTML 视图（`ui/index.html`）

```html
<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8" />
  <style>
    body {
      margin: 0; padding: 16px;
      background: var(--plume-bg); color: var(--plume-ink);
      font-family: var(--plume-font-sans);
    }
    .card {
      background: var(--plume-card); border: 1px solid var(--plume-line);
      border-radius: var(--plume-radius); padding: 12px;
    }
    button {
      background: var(--plume-accent); color: #fff; border: none;
      border-radius: 6px; padding: 6px 12px; cursor: pointer;
    }
  </style>
</head>
<body>
  <div class="card">
    <p id="status">就绪</p>
    <button id="btn">调用后端</button>
  </div>
  <script>
    document.getElementById("btn").addEventListener("click", async () => {
      const res = await window.plume.remote.call("ping", { at: Date.now() });
      document.getElementById("status").textContent = JSON.stringify(res);
      await window.plume.notify({ message: "调用成功", level: "success" });
    });
  </script>
</body>
</html>
```

### 3.3 Go 原生后端与 `plugintest` 闭环

详见参考文档 `references/go-sdk.md`；TS SDK 完整 API 与 `createTestHarness` 示例见 `references/ts-sdk.md`。

---

## 4. 双层 UI 选型原则

1. **第一层：隔离 HTML 视图（`plume-plugin-ui://`）**
   - 适用槽位：`page`、`panel`、`settings`、`tool_card`、`request_card`、`code_block`、`document_viewer`、`agent_delivery`、`conversation_card`。
   - 必须使用 `:root` 实时主题 CSS 变量（`--plume-bg`、`--plume-card`、`--plume-ink`、`--plume-ink-muted`、`--plume-accent`、`--plume-line`、`--plume-dark`），禁止硬编码浅/暗固定背景色。
   - 所有跨边界交互通过 `window.plume` Bridge（`remote.call`、`settings`、`store`、`sessionStore`、`session`、`notify`、`openPanel`/`closePanel`、`openSession`、`openExternal`、`draftInSession`、`send`、`mediaUrl`、`resize`、`request.*`）；严禁引入外域 CDN 脚本（CSP 仅放行 `'self'`）。
2. **第二层：原生轻槽位（零 WebView 开销）**
   - 高频微控件一律使用零 WebView 原生轻槽位：`tool_line`（零 IPC 工具行摘要）、`skin`、`reply_transform`、`composer_item`、`composer_chip`、`composer_above`、`session_toolbar`、`turn_footer`、`reply_action`、`environment_section`、`session_mark`、`welcome_line`、`composer_hint`、`delete_note`、`session_menu_item`、`queue_action`、`quote_action`、`mentions`，以及 Go 轨道可选的 `pkg/uischema` 声明式原生表单。

---

## 5. 必须遵守的协议与安全红线

1. **绝不向 `stdout` 写日志**：`stdout` 专用于单行紧凑 LF JSON-RPC v2 帧（单帧 ≤ 1 MiB、JSON 深度 ≤ 16），所有调试输出必须走 `ctx.log(...)` 或 `stderr`。
2. **优先走宿主受控能力网关**：外部插件由宿主经不可变 staging 与环境净化受控启动；对外 HTTP(S) 请求建议优先声明 `net.fetch` 及精确域名白名单并经 `run.fetch(...)` 发起，自动复用宿主抗 SSRF、脱敏与统一代理策略。
3. **工作区文件乐观 CAS**：写工作区文件必须走 `run.workspace.fileReadLock(path)` 获取 `stamp` 后再 `run.workspace.fileCommit({ path, content, expectedStamp: stamp })`，避免跨进程竞态覆盖。
4. **敏感凭据加密存储**：API Token 等密钥必须经 `run.secrets.seal` 加密后存入 `settings`，使用时经 `run.secrets.unseal` 解密，严禁明文落盘。
5. **最小权限原则**：`capabilities` 仅声明实际需要的能力与域名；默认使用 `activation: { mode: "onDemand" }`，仅在跨会话观察、供应商源或后台守护任务时申请 `onStartup`。

---

## 6. `plume-plugin` CLI 开发闭环

Plume 启动时会自动在动态数据目录 `<DataDir>/bin/plume-plugin` 生成可执行入口（默认 `~/.plume-mygo/bin/plume-plugin`，若环境变量 `PLUME_MYGO_HOME` 已设置则为 `$PLUME_MYGO_HOME/bin/plume-plugin`，Windows 为 `.cmd`）。

按以下顺序完成开发与验收闭环：

1. **初始化脚手架**：
   - TS/Node 轨道：创建 `<plugin-id>/` 目录（含 `manifest.json`、`package.json`、`src/index.ts`、`ui/`、`test/`），或使用 `<DataDir>/bin/plume-plugin init --id <plugin-id> <dir>`。
   - Go 轨道：`<DataDir>/bin/plume-plugin init --id <plugin-id> --name "<显示名>" <dir>`（本地离线开发可传 `--sdk-replace <plume-repo>/pkg`）。
2. **先跑内存假宿主测试**：
   - TS/Node 轨道：使用 `@plumeai/plugin-sdk/testing` 的 `createTestHarness` 验证工具主路径、未授权能力返回 `permission_denied`、CAS 冲突与取消信号（`node --test`）。
   - Go 轨道：`<DataDir>/bin/plume-plugin test .`（基于 `pkg/pluginsdk/plugintest`）。
3. **打包不可变产物并回写 SHA-256**：
   - TS/Node 轨道：将后端打包为单文件 ESM `dist/index.mjs`（零散落 `node_modules`、零原生 `.node` 扩展），计算 `dist/index.mjs` 与每个 `ui/` 文件的 SHA-256 写入 `manifest.json` 的 `artifacts.any` 与 `uiAssets`，并写入 `dist/build.json`（含 `{"sdkVersion":"2.0.0"}`）。
   - Go 轨道：`<DataDir>/bin/plume-plugin build .`（零 cgo 构建并自动回写 `manifest.json` 与 `dist/build.json`）。
4. **严格静态校验**：
   - `<DataDir>/bin/plume-plugin check .`（核验 `manifest.json` v2 Schema、产物与 `uiAssets` SHA-256、`dist/build.json` 与目录无软链）。
5. **本地安装与热加载验证**：
   - `<DataDir>/bin/plume-plugin install .`（原子安装至 `<DataDir>/local-plugins/<id>`；本地目录无签名时经清单与 SHA-256 校验默认信任，自动热加载生效）。
   - 迭代调试可使用 `<DataDir>/bin/plume-plugin dev .` 或 `export PLUME_PLUGIN_PATHS="<绝对路径>"`。
   - 准备公开发布到市场时再使用 `<DataDir>/bin/plume-plugin sign` 与 `<DataDir>/bin/plume-plugin pack`。
