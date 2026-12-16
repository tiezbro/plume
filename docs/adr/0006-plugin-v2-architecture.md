# ADR-0006：Plume 插件体系 v2、Node/Go 双轨、双层 UI 与受控进程启动器

- 状态：已采纳并修订（全面取代 v1/v1.1 协议与旧版 Electron 市场；后续修订移除了外部插件 OS 硬沙箱层、`execution` 双轨字段与 `trusted-local.json` 授权表，统一收敛为单轨 `internal/plugin/launcher` 受控启动器 + 本地/开发目录无签名默认信任）
- 关联决策：修订 [ADR-0002（原生插件化微内核与双模块边界）](0002-native-plugin-boundary.md)，承接 [ADR-0005（全仓原子化分层架构与低耦合高内聚目录规范）](0005-atomic-modular-architecture.md)
- 适用范围：Plume 原生桌面端（`module plume`）、独立纯标准库契约子模块（`module github.com/wJiaaa/plume/pkg`）、TypeScript SDK（`@plumeai/plugin-sdk`）、`plume-plugin` CLI 与 v2 插件市场生态

## 背景与演进动因

ADR-0002 建立的双模块隔离与三道安全防线为 Plume 原生桌面端奠定了外部插件的工程基座，但早期 v1/v1.1 原型在推进完整插件生态时暴露了五类结构性瓶颈：

1. **单一原生二进制门槛过高**：仅支持各平台预编译二进制，开发者发布需覆盖多平台交叉编译，终端用户在零 Go 工具链机器上也无法让 Agent 现场生成、构建并热加载插件。
2. **协议与宿主能力残缺**：单进程单并发槽导致阻塞工具会卡死钩子与界面；`capability.request` 全部硬编码拒绝；外部工具未打通主循环 `agent.Registry`；缺少同步洋葱层拦截、跨插件依赖拓扑与完整会话能力。
3. **纯声明式 UI 表达力不足**：将一切插件界面压缩在右侧窄栏的极简受限控件内，无法承载活动栏独立页、多标签工作面板、富交互设置页、大型工具卡、文档预览器或自定义代码块。
4. **跨平台 OS 沙箱未闭环**：Linux 在禁止子进程时缺少内嵌 seccomp 过滤，Windows 缺少 AppContainer 隔离边界，正式 Keyring 默认空表亦未建立本地插件显式授权轨道。
5. **旧协议与旧 Electron 市场历史包袱**：继续维持 v1/v1.1 协议与旧 `plume-plugins/marketplace.json` / `package.json` 兼容分支，将在清单解析、线协议编解码、UI Schema、信任校验与市场安装全链路引入长期双轨复杂度与旧实现残留。

因此，本决策一次性定型 **Plume 插件体系 v2**，在不牺牲宿主稳定性与 OS 级安全边界的前提下，补齐双轨运行时、双层 UI、四通道并发协议、能力网关与三端硬沙箱，并彻底清场 v1 协议与旧 Electron 市场。

## 定型决策

### 1. 彻底废除 v1/v1.1 协议与旧 Electron 市场兼容

- **不兼容 v1/v1.1 协议，不保留过渡兼容层**：全面废除 `manifestVersion: 1`、`V1Range`、`V1_1Range`、签名域 `plume.plugin.manifest.v1\x00`、旧版单并发槽传输路径及 v1 封闭平面参数/UI Schema。宿主与 `pkg/` 契约子模块统一仅接受 **v2**（`manifestVersion: 2`、`api: {major: 2, minMinor: 0, maxMinor: 0}`、线协议 `v: 2`、签名域 `plume.plugin.manifest.v2\x00`）。
- **彻底脱离旧版 Electron 插件市场**：全面移除对旧 `plume-plugins/marketplace.json` 与 Electron `package.json` 插件包的解析与放行逻辑；建立全新 v2 市场索引协议（`registryVersion: 2`），仅收录三类原生兼容产物：技能合集（`kind: "skill"`）、MCP 连接器（`kind: "connector"`）与 v2 插件（`kind: "plugin"`）。
- **清理旧 Electron 路径残留**：系统提示词、工具链与运行期路径一律按当前运行期 `DataDir` 动态解析（默认 `~/.plume-mygo` 与 `~/.plume-mygo/bin/plume-plugin`，支持 `PLUME_MYGO_HOME` 覆盖），不再在提示词或默认插件发现路径中硬编码旧 `~/.plume`。

### 2. 保持不变的 ADR-0002 与 ADR-0005 核心红线

1. **纯标准库对外契约子模块**：`pkg/go.mod`（`module github.com/wJiaaa/plume/pkg`，最低 Go `1.22.0`）继续保持零第三方依赖、零 cgo、零图形库引用、无 `replace`/`tool`；所有 Go 命令显式 `GOWORK=off`，严禁提交 `go.work`。
2. **三道安全防线严格正交**：
   - **单轨受控进程启动与清理**：`ProcessLauncher.Launch`（`internal/plugin/launcher`）为启动外部插件子进程的唯一入口，仅执行宿主私有只读 staging 校验产物、净化注入类环境变量并由单 PGID / Job Object 原子回收整棵子进程树；未注入可用启动器时默认拒绝（`DenyProcessLauncher`，返回 `isolation_unavailable`、零 PID）。
   - **来源与完整性校验**：市场插件强制 Ed25519 签名与内置不可复活吊销表；本地目录（`<DataDir>/local-plugins`）与 `PLUME_PLUGIN_PATHS` 无签名时经完整清单校验与 SHA-256 完整性核验默认信任；坏签名在任何模式下均绝不当作未签放行。
   - **能力授权裁决**：所有宿主能力请求统一在 `CapabilityRouter` 边界按清单声明与运行态授权校验，插件无权自报审批、绕过提权确认或越权读写。
3. **原子分层与主线程零阻塞 IPC**：严格执行 ADR-0005 目录扇出 ≤ 7、全仓任意单包手写生产文件 ≤ 12、单文件 ≤ 400 行硬红线；`internal/plugin/host` 保持零 GUI / 零 `agent` / 零 `session` 依赖；`internal/ui/*` 保持零 `plugin/host` 与 `pkg/pluginsdk` 依赖；主窗口绘制帧内严禁阻塞等待插件 RPC。

### 3. 对 ADR-0002 的两项受控修订

#### 修订一：后端运行轨道扩展（`native-bin` + 托管单文件 `node` 双轨）

修订 ADR-0002「外部插件仅允许独立原生可执行文件」的限制，形成共享同一套 v2 stdio 线协议的双轨后端：

- **轨道 A：`runtime: "node"`（TypeScript / Node 主力外部生态）**
  - **托管单一版本运行时**：宿主按需下载经过官方 SHA-256 校验的单一固定版本 Node 二进制至 `<DataDir>/runtimes/node-<ver>/`，仅在安装或开发 Node 插件时拉取，不拖大基础安装包，绝不依赖用户 `$PATH` 中的随机 Node。
  - **不可变单文件产物**：仅允许运行清单 `artifacts["any"]` 声明并经 SHA-256 核验的单文件 ESM 产物 `dist/index.mjs`（≤ 32 MiB），严禁加载散落 `node_modules` 与平台相关 C++ `.node` 原生扩展。
  - **受控进程启动**：同样以独立子进程经 `ProcessLauncher` 从不可变 staging 运行（绝不嵌入主进程 JS 引擎）。一份构建产物直接跨 macOS、Linux、Windows 运行，终端用户零 Go 编译器即可现场由 Agent 生成、测试并热加载。
- **轨道 B：`runtime: "native-bin"`（Go 原生二进制轨道）**
  - 延续纯 Go 标准库 `pkg/pluginsdk` 与新增内存测试套件 `pkg/pluginsdk/plugintest`，按平台键 `artifacts["<os>-<arch>"]` 分发不可变原生二进制（≤ 256 MiB），适合低内存常驻服务、系统级计算与闭源原生分发。

#### 修订二：页面渲染轨道扩展（隔离 HTML WebView + 原生轻槽位双层 UI）

修订 ADR-0002「外部插件仅允许四种受限 `uischema` 表面、禁止一切 HTML/CSS/JS」的限制，按屏幕密度与交互复杂度拆分为双层 UI，绝不向 Go 主渲染树注入第三方代码：

- **第一层：隔离 HTML 视图层（`plume-plugin-ui://` 安全 WebView 宿主）**
  - **适用大块交互槽位**：`page`（活动栏独立页）、`panel`（右侧多标签面板）、`settings`（设置与市场详情配置区）、`tool_card`（自定义大型工具卡）、`request_card`（等人回答表单卡）、`code_block`（自定义围栏代码块）、`document_viewer`（只读文档预览器）、`agent_delivery` 与 `conversation_card`。
  - **完整安全隔离链**：复用 `internal/app/shell/builtin/web/preview` 已验证的隔离模式，每个视图使用 `mygo.NewEphemeralSession()`、`Untrusted: true`、`DevTools: mygo.DevToolsDisabled`（仅开发模式且用户显式打开检查时允许）；先强绑定 `*mygo.Page` 与 `surfaceId` 再加载 `plume-plugin-ui://<pluginId>/<surfaceId>/<entry>`；协议处理器强校验 `mygo.CallerPage(r.Context())` 归属、仅放行清单 `uiAssets` 中经 SHA-256 核验并暂存到不可变 staging 的静态资源（单包 ≤ 32 MiB）、下发严格 CSP 禁止外域脚本与弹窗。
  - **宿主桥接与主题同步**：通过桥接脚本向 HTML 注入当前 `theme.Palette` 的实时 `:root` CSS 变量与 `window.plume` API（经 `/__plume_bridge` POST 异步通信，敏感宿主动作校验短期 `gestureToken`），主窗换肤或切换明暗时主动推送同步。
  - **实例上限与遮挡管控**：单窗对话流卡片活跃 WebView 设硬上限（默认 4，超出或滚出视口回收并退回静态占位），面板/独立页设全局 LRU 上限（默认 6），窗口关闭/停用立即 `Destroy()` 与 `UnbindPage()`；主窗打开模态弹窗时沿用 WebView 顶层遮挡协调规则。
- **第二层：原生轻槽位层（零 WebView 开销）**
  - **适用高频微控件与零 HTML 轻表单**：`toolLine`、`skin`、`replyTransform`（纯清单本地求值，零 IPC）；`composerItem` / `composerChip` / `composerAbove`、`sessionToolbar`、`turnFooter`、`replyAction`、`environmentSection`、`sessionMark`、`welcomeLine`、`composerHint`、`deleteNote`（经 60Hz `UIBatch` 推送不可变轻快照由 MyGo 原生绘制）；不想写 HTML 的纯 Go 插件亦可在 `settings`/`panel` 等处选用 `pkg/uischema` 原生声明式组件（统一复用 `internal/ui/engines/nativeui` AST，消除两套原生组件实现）。

### 4. 核心架构定型：协议、能力网关、发现信任与受控进程启动

1. **统一四级发现源与来源信任**：
   - 由 `pluginhost.Host` 统一扫描外部插件，优先级从高到低为：内置插件 > `PLUME_PLUGIN_PATHS` > `<DataDir>/local-plugins` > `<DataDir>/plugins`，记录 `Origin` 与被遮蔽列表 `Shadows`，移除高优先级副本后幂等回落。
   - **市场轨道（`OriginMarket`）**：强制校验 `manifest.sig`（签名域 `plume.plugin.manifest.v2\x00` + `manifest.json` 原始字节），生产发版通过受控构建注入正式离线 Ed25519 公钥，严格禁止测试公钥与吊销复活。
   - **本地与开发路径轨道（`OriginLocal` `<DataDir>/local-plugins`、`OriginEnvPath` `PLUME_PLUGIN_PATHS`）**：提供 `manifest.sig` 时走严格 Ed25519 验签（坏签绝不回退）；无签名时在完成 v2 清单解析、防软链与产物/UI 资产 SHA-256 核验后直接默认信任放行并支持无感热更新，不再维护 `trusted-local.json`，仍全程受不可变 staging、受控启动器与能力网关约束。
2. **四通道有界并发线协议（v2）**：
   - 保持 `stdin`/`stdout` 单行 UTF-8 JSON 帧，单帧上限提升至 `1 MiB`（单次工具/能力 JSON 载荷 ≤ `256 KiB`、深度 ≤ `16`，大媒体走 `media://` / `artifact://` 引用）。
   - 彻底移除单并发槽，改为四条独立配额通道（控制、工具、同步钩子、界面与事件），双向对称限流，保留精准 `cancel` 与 128 条 tombstone 吸收。
   - 保留 16 个核心错误码并新增 `dependency_missing`（不可重试）与 `quota_exceeded`（可重试），共 18 个稳定错误码。
3. **能力网关、六大洋葱拦截钩子与服务拓扑**：
   - `internal/plugin/host/capgate` 定义抽象 `CapabilityRouter` 接口，由 `internal/plugin/runtime` 桥接至 `agent`、`session`、`vault`、`llm`、`workspace` 与 `market`，覆盖 12 类本体原语（含 `FileStamp` 乐观 CAS 写文件、HKDF `vault.PluginVault` 子密钥隔离、域名白名单 + SSRF 校验的 `net.fetch`、Steward 独占代管硬安全拦截）。
   - 同步拦截采用**分阶段洋葱模型**（`before` 正序进入 + 核心执行 + `after` 逆序退出，按 `order` 排序）覆盖 `prompt.submit`、`model.context`、`tool.approve`、`tool.execute`、`step.end`、`context.compact`，消除跨进程嵌套重入死锁并强制保护提权审批、`readOnly` 单向收紧、数据目录保护与 `ToolOutput.changes` 完整性。
   - 宿主维护跨插件 `provides`/`inject` 有向依赖图与扩展状态机（补充 `DisabledByUser`、`WaitingDeps`、`Idle`、`Draining`、`CircuitOpen`），支持 `onDemand` 懒启动回收与配额受控的 `onStartup` 常驻激活。
4. **单轨受控进程启动器（`internal/plugin/launcher`）**：
   - 外部插件进程自身不再套用 Seatbelt / `bwrap`+seccomp / AppContainer OS 沙箱（该层维护复杂度高且阻碍外部 CLI/工具链插件协作），统一收敛为单轨 `ProcessLauncher`：
   - 仅允许执行宿主私有只读 staging 中经 SHA-256 核验的产物，强制剥离 `DYLD_*`/`LD_*`/`NODE_OPTIONS`/`BASH_ENV`/`ENV`/`IFS` 等注入类环境变量并补齐回环 `NO_PROXY`。
   - Unix 通过独立进程组（`Setpgid: true`，Linux 附 `Pdeathsig`）加 `SIGSTOP`/`SIGKILL` 原子回收整棵子进程树；Windows 通过挂起创建 + `KILL_ON_JOB_CLOSE` Job Object 回收整棵进程树。
   - 隔离 HTML WebView（`plume-plugin-ui://`）、Vault HKDF 按插件密钥隔离、能力网关、Steward 护栏以及内置 Agent 命令沙箱保持独立不变。

### 5. 分层包架构与依赖矩阵（严格遵守 ADR-0005）

```text
pkg/                                        ← 独立纯 Go 标准库契约子模块（零第三方、零 cgo）
├── pluginapi/                              ← v2 清单/帧/错误码/标准 JSON Schema 校验
├── uischema/                               ← v2 原生轻槽位声明树/动作/toolLine 规则
└── pluginsdk/{.,plugintest}                ← Go v2 服务端并发 SDK 与内存假宿主单测套件

internal/plugin/
├── host/{.,transport,trust,uibatch,capgate,services}  ← L1 微内核（5 子包 ≤ 7，零 GUI/agent/session）
├── launcher/                               ← L1 单轨受控进程启动器（不可变 staging、环境净化与进程树回收）
├── runtime/                                ← L3 装配桥接（ExternalAgentBridge/CapabilityRouter实装/UIBatch/热重载/托管Node）
└── cli/{.,plume-plugin}                    ← 开发者 CLI（TS+HTML 与 Go 双轨脚手架/检查/测试/打包/签名）

internal/ui/engines/
├── nativeui/                               ← L2 统一原生 AST 渲染引擎（Markdown ui 块 + 插件 uischema）
└── pluginsurface/                          ← L2 原生轻槽位容器（零 plugin/host 与 pluginsdk 依赖）

internal/app/shell/builtin/pluginui/        ← L3 plume-plugin-ui:// 内存协议、WebView 生命周期与 Bridge
```

- `internal/plugin/host/**` 严禁引用 `mygo/ui`、`internal/core/agent`、`internal/core/session`、`internal/app/**` 或 `pkg/pluginsdk`。
- `internal/ui/**` 严禁引用 `internal/plugin/host`、`internal/plugin/runtime`、`internal/app/**` 或 `pkg/pluginsdk`。
- `internal/app/**` 严禁直引 `internal/plugin/host` 或 `pkg/pluginsdk`，统一经 `internal/plugin/runtime` 装配。

## 验收与强制门禁

本架构按 M0–M6 分阶段落地，每一阶段交付均须满足：

- 静态结构与依赖门禁：`scripts/ci/check-package-layout.sh`、`check-file-size.sh`、`check-imports.sh`、`check-theme-transitions.sh`、`check-mygo-pitfalls.sh` 全部绿灯；
- 独立契约冷构建门禁：`make check-sdk` 在临时离线代理下冷构建外部 Go 消费者及全部依赖反例测试通过；
- 安全与并发实测：受影响子包 `go test -race` 全绿；受控启动器覆盖环境注入净化与跨平台进程树零残留回收；HTML `plume-plugin-ui://` 跨页越权桥接一律返回 403；Steward 禁止「以后不再问」与提权拦截回归测试全绿。
