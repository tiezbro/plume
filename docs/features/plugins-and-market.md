# 插件市场、插件体系 v2 生态与自动更新（MyGo 原生版）

本文档记录 Plume MyGo 原生桌面端的插件体系 v2、全新 v2 插件市场、Node/Go 双轨与双层 UI 生态、开发者 CLI、运行日志与全平台发布更新体系。架构决策与协议细节见 [ADR-0006](../adr/0006-plugin-v2-architecture.md) 与 [插件体系 v2 规范](../plugins/v2.md)。

## 1. 全新 v2 插件市场与统一发现

- **v2 市场索引协议（`registryVersion: 2`）与抗 SSRF 缓存**（`internal/core/commands/market`）：已彻底移除旧版 Electron 市场 `plume-plugins/marketplace.json` 与 `package.json` 插件兼容分支，市场统一按 v2 索引协议收录三类原生兼容产物：技能合集（`kind: "skill"`）、MCP 连接器（`kind: "connector"`）以及 v2 插件（`kind: "plugin"`，携带 `runtime: "node" | "native-bin"`、`protocolVersion: 2`、Ed25519 签名包地址、SHA-256、权限摘要与 `prompts`）。公网目录仅放行 HTTPS 与全球单播公网 IP，经 `netip` 语义网段校验与自定义 `DialContext` DNS 解析后 IP 复核阻断回环/私网/链路本地/IPv4-mapped IPv6/`*.localhost` 及 DNS Rebinding（仅在显式配置本机回环目录地址时允许本机回环调试），内置 5 分钟内存缓存、256 项容量上限与断网保旧兜底。
- **真实 PNG 图标并发加载与语义兜底**：拉取目录后并发（上限 8 路，带 `iconFlights` 去重与失败负缓存）下载验证全部条目的 `assets/<id>/icon.png` 并经 `ui.DecodeBitmap` 解码渲染为 40px（卡片）/ 56px（详情）圆角图标；本机已安装技能合集、v2 插件与市场连接器（编辑配置后完整保留 `Plugin` / `ManagedBy` 元数据）统一渲染真图标，强制刷新或缓存失效时清理失败负缓存与旧本地图；无自定义 `icon.png` 的本地技能自动按语义匹配内嵌设计师 PNG 图标，仅最终缺失或损坏时回退单色首字母标记。
- **连接器托管与 OAuth 取消**：支持 `.mcp.json` 插件托管连接器的独立启停与卡片内 `${NAME}` 占位符变量填写/替换/清除；OAuth 授权流支持即时取消，并经递增世代号（`gen`）隔离取消后立即重连的旧协程回调防竞态。
- **统一四级发现、完整安装与市场交互闭环**：
  - 由 `pluginhost.Host` 统一按「内置 > `PLUME_PLUGIN_PATHS` > `<DataDir>/local-plugins` > `<DataDir>/plugins`」四级优先级扫描外部插件并记录 `Origin` 与被遮蔽副本 `Shadows`；校验 SHA-256 与字节长度后，经纯 Go 防路径穿越/防软链 `tar.gz` 原子换名安装 `skill`、`connector` 与 v2 `plugin`；
  - 「插件市场 › 插件」页头「新建插件」提供下拉菜单，包含「让 Agent 写一个」（直达新对话预填 `$plume-plugin`）与「从本地上传」（安装至 `<DataDir>/local-plugins/<id>` 并触发本地权限审阅与指纹锁定）；卸载本地副本自动恢复被遮蔽的市场副本；
  - 已安装卡片与详情页支持读取 `dist/build.json` 对比宿主 SDK 版本并展示温和的新/旧版本提示（不阻断加载）、安全展示插件根目录内 README 相对路径图片（限 PNG/JPEG/GIF/WebP/SVG ≤ 5 MiB、禁软链穿越）、展示 `observe: "all"` 权限标签与 Steward 独占代管确认开关；
  - 「设置 › 插件」开放外部插件启停开关、内联 HTML 设置区或 `uischema` 轻表单以及错误码/SDK 版本展开诊断；
  - 后台 30 分钟空闲自动更新调度器（绑 `context.Context`、`time.Ticker`）与「全部更新」快捷按钮。

## 2. Node/Go 双轨运行、双层 UI、三端 OS 沙箱与 Steward 代管

- **纯 v2 协议、Node/Go 双轨与能力网关**：全面切换至 `manifestVersion: 2`（签名域 `plume.plugin.manifest.v2\x00`、四通道并发线协议 `v: 2`、标准 JSON Schema 富工具结果、6 大分阶段洋葱拦截钩子、跨插件 `provides`/`inject` 服务拓扑与 12 类 `CapabilityRouter` 原语），不再兼容 v1/v1.1 协议。支持两条后端轨道：
  - **托管 Node 轨道（`runtime: "node"`）**：宿主按需下载经官方 SHA-256 校验的单一固定版本 Node 至 `<DataDir>/runtimes/node-<ver>/`，仅在 OS 沙箱内运行不可变单文件 `dist/index.mjs`（默认 `--jitless`，禁止 `node_modules` 与 `.node`），一份产物跨 macOS/Linux/Windows 且零 Go 工具链即可现场生成热加载；
  - **Go 原生二进制轨道（`runtime: "native-bin"`）**：沿用纯标准库 `pkg/pluginsdk` v2 与 `pkg/pluginsdk/plugintest`，适合低内存常驻服务、重计算或闭源分发。
- **双层 UI 宿主（内置原生视图 + 外置隔离 HTML WebView + 原生轻槽位）**：
  - **内置原生视图与排他绑定**（`internal/app/state/extensions/views/` + `internal/app/shell/pluginui`）：14 个纯契约内置插件零内嵌 HTML 资产，27 个复杂/专属槽位归口 13 个原生视图叶子包（由主壳静态登记 `(PluginID, Slot, SlotID)` 绑定并经 `ValidateBuiltinViewBindings` 双向核验），保留轻槽位走声明式渲染，单槽单所有者；
  - **隔离 HTML 视图层**（`internal/app/shell/pluginui`，仅服务外置插件）：外置插件的大块交互页面（`page`、`panel`、`settings`、`tool_card`、`request_card`、`code_block`、`document_viewer`、`agent_delivery`、`conversation_card`，须具非空 `entry` 与受验 `uiAssets`；空入口与已退役 `host_native`/`nativeView` 在 `ParseManifest` 与发现边界直接拒载）在独立临时会话、`Untrusted: true` 的 `mygo.WebView` 中经 `plume-plugin-ui://` 内存协议渲染，强制校验 `mygo.CallerPage` 归属、清单 `uiAssets` SHA-256 白名单、统一 `MountSeq`/`InstanceGeneration` 代际与严格 CSP，由宿主注入实时主题 CSS 变量与 `window.plume` Bridge（敏感动作校验单次手势登记表签发的 `gestureToken`），并受单窗对话流卡片上限（默认 4）、全局面板/独立页 LRU 上限（默认 6）与弹窗遮挡规则管控；
  - **原生轻槽位层**（`internal/ui/engines/pluginsurface` + `nativeui`）：高频微控件（`toolLine`、`skin`、`replyTransform`、`composerItem`/`composerChip`/`composerAbove`、`sessionToolbar`、`turnFooter`、`replyAction`、`environmentSection`、`sessionMark` 等）与纯 Go 可选 `uischema` 表单零 WebView 开销，经清单本地求值或 60Hz `UIBatch` 不可变快照由 MyGo 原生绘制，统一携带精确 `SurfaceID`、6 元组草稿隔离与 5 参 `ActionCallback` 修订核验。
- **三端硬 OS 沙箱与双轨信任**（`internal/plugin/sandbox`、`internal/plugin/host/trust`）：
  - **macOS**：Seatbelt (`sandbox-exec`) 最小权限策略，覆盖 `native-bin` 与托管 Node（对解释器与脚本祖先链放行精确 `literal` 元数据、默认 `--jitless`），仅放行 staged 产物、专属 `TempDir` 与 `<DataDir>/plugin-data/<id>`，阻断敏感 XPC/Mach 服务（含 `com.apple.system.opendirectoryd`、`com.apple.system.DirectoryService`、`com.apple.cfprefsd` 与 `apple.cfprefs.` POSIX SHM）、`/private/etc/passwd`、`/Users` 与 `/private/var/folders` 枚举，默认禁网络与禁子进程；
  - **Linux**：`bubblewrap` (`bwrap --unshare-all --die-with-parent`) 最小动态库只读挂载配合零 cgo 内嵌静态 seccomp-bpf 过滤器，阻断高危系统调用；
  - **Windows**：纯 Go 零 cgo **AppContainer SID + Restricted Token + Job Object**（`KILL_ON_JOB_CLOSE`、内存上限、`ActiveProcessLimit=1`、零 `INTERNET_CLIENT` 能力）；
  - **Fail-Closed 与双轨信任**：任一平台缺失可用隔离后端一律在启动前返回 `isolation_unavailable`（零 PID），绝不降级裸 `exec.Command`；市场包强制校验正式发行 Ed25519 Keyring（不可复活吊销表，绝不内嵌 RFC 8032 或测试公钥），本地上传/开发包经用户显式权限审阅并原子写入 `<DataDir>/trusted-local.json`，非开发热重载模式下文件篡改立即挂起复审。
- **热重载与 `plugin://` 只读资源**（`internal/plugin/runtime/watcher.go`、`internal/core/commands/market/market_resource.go`）：窗口启动前确保创建 `<DataDir>/plugins` 与 `<DataDir>/local-plugins`，通过 `mygo.WatchFiles` 递归监听上述目录与 `PLUME_PLUGIN_PATHS`（绑定 `Runtime.Close` 生命周期），经 200ms 防抖合批自动触发 `Host.Refresh()`；`plugin://` 协议统一接入 `resources.Router` 并经 `resources.ReadOnly` 剥离写权，支持按四级优先级列举与有界读取插件内文档（512 KiB 有界读 + O(1) UTF-8 截断边界回退）。
- **v2 Steward 代管会话**：通过 v2 受控能力 `session.observe.all`（`observe: "all"`）与独占 `session.manage`（`manage: "sessions"`）支持跨会话观察与受限代管；需用户在插件详情页显式确认授权后激活，代管期间会话顶部常驻「由 X 代管转话（未核实）」与一键「停止代管」按钮，前后端双重硬拦截「以后不再问 / 总是允许」（审批卡片、`resolveApproval`、`BuildApprover`、`OnToggleToolAlwaysAllow`、`ResolvePlanApproval`、`OnPlanApproved`）以及权限模式向上提权（`requestPermissionModeChange`、`confirmEnableFullAccess` 仅允许收紧降权）。

## 3. 双轨开发者工具链、`plume-plugin` CLI 与宿主运行日志

- **双语 SDK 与测试框架**：提供纯 TypeScript 零宿主依赖 `@plumeai/plugin-sdk`（后端逻辑 + 前端 `window.plume` 类型 + 内存假宿主测试）与纯 Go 标准库 `pkg/pluginsdk` v2 + `pkg/pluginsdk/plugintest`，均可脱离桌面窗口独立完成自动化测试。
- **`plume-plugin` CLI 与内置 `$plume-plugin` 技能**（`internal/plugin/cli` + `internal/plugin/cli/plume-plugin`）：纯 Go 零 cgo 实现 `init`、`check`、`test`、`build`、`sign`、`pack`、`install`、`dev`、`link` 9 个子命令，支持 TS/Node + HTML（默认）与 Go 原生二进制两种模板；应用启动时自动在 `<DataDir>/bin/plume-plugin`（默认 `~/.plume-mygo/bin/plume-plugin`，Windows 为 `.cmd`）生成入口，系统提示词按运行期 `DataDir` 动态生成路径；内置完整双轨 `$plume-plugin` 技能支撑 Agent 现场编写、验证与热加载插件。
- **运行日志轮转**（`internal/infra/storage/applog`）：持久化到 `<DataDir>/logs/plume.log`，支持启动与运行期超 5 MiB 原子轮转为 `plume.log.1`，拒绝符号链接目标、转义内部 `\r`/`\n` 防日志注入，并显式过滤 `webview` 网页内控制台报错。

## 4. 全平台发布 CI、双套应用图标与自动更新

- **自动更新完备化与独立更新弹窗**（`internal/app/desktop/updater`）：支持下载暂停（递增 `OpGen` 世代号隔离旧协程竞态，保留断点进度至 `UpdatePaused` 且不误报错误）/继续/取消、按当前语言（`zh-Hans` / `en`，空 Locale 默认回退 `zh-Hans`）截选多语更新日志章节（跳过 Markdown 围栏代码块且仅在多语结构时截选）、活动栏 28px 阶段着色圆点（可更新/下载中强调色、暂停琥珀色、就绪绿色），以及点击活动栏圆点直开的独立应用内更新模态弹窗（`dialog.go`，统一消费 `theme.Palette` 与 `layout.NativeScroll`，完整覆盖下载、暂停、继续、取消、失败重试与立即重启）。
- **双套应用图标**：安装包源图标 `resources/icon.png`（≥512×512 PNG）与运行期界面/托盘/欢迎页图标 `internal/infra/assets/{logo.png,welcome-mark.png,tray.png,tray-template.png}` 独立分离并由自动化单测守护。
- **全平台 Release Workflow**（`.github/workflows/release.yml`）与 `mygo.json`：顶层最小权限 `contents: read`（仅 `publish` 阶段赋 `contents: write`）；在 `v*` / `pkg/v*` 标签上执行全量 CI + `pkg` 离线冷构建 + 禁止 RFC 8032 公钥门禁；构建 macOS arm64/x64 签名公证 DMG/ZIP 与 Windows amd64/arm64 NSIS、捆绑 `plume-plugin` CLI 与按官方真实 SHA-256 校验的 `ripgrep 16.0.0` 原生四平台二进制、核验精确 `lipo -archs` 与 Windows PE `Machine` 字段、生成 bsdiff 增量与 `SHA256SUMS`。正式发版前通过离线 `go tool mygo keygen` 生成专用 Ed25519 公钥并配置到 `mygo.json` 的 `updates` 段。
