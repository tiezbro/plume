# Plume

Plume 是一款基于 Go 与 [MyGo](https://github.com/egoist/mygo) 构建的原生 GPU 渲染 AI 编程与对话桌面应用。整个主体采用单进程原生二进制形态，不依赖 Electron 或内嵌浏览器，同时通过独立纯标准库契约子模块 `pkg/` 与跨平台 OS 沙箱为外部原生插件提供强隔离扩展能力。

---

## 核心特性

- **原生 GPU 渲染、原生滚动、首页背景与丝滑主题体系**：基于 MyGo GPU 绘制与 Oklab 连续色彩插值实现全界面 `190ms` 零滞后明暗切换、浅/深色独立强调色与字体配置、9 种 Mood 单色点阵思考球、换肤工坊与首页背景 7 滤镜/磨砂质感（`ZIndex(-1)` 底层挂载保 GIF 动效）、毛玻璃窗口缓冲与「减少动态效果」适配；全站竖向滚动与虚拟列表统一接入 `NativeScroll` / `AttachNativeListPhysics`（原生滚动中段直通、边界橡皮筋回弹、内嵌输入防穿透锁与独立统一 Overlay 滚动块，生产代码零裸 `ui.Scroll`）。
- **原生双语国际化、Markdown 富排版与原生界面引擎**：内置 `internal/infra/locales/`（简体中文 / English 编译期强类型访问器，接入 `mygo i18n check` 门禁）、深度定制 `internal/ui/engines/markdown/`（流式尾部语法补全、纯 Go 离线矢量数学公式与 Mermaid 图表、本机/抗 SSRF 文档图片预览）、`internal/ui/engines/nativeui/`（```` ```ui ```` 22 原生交互组件与 SQLite Schema v5 持久化）与 `internal/ui/engines/richinput/`（实时 Markdown 富文本输入、`:followup` 幽灵建议与内联附件芯片）。
- **多步编程 Agent、计划/问答与工作区安全边界**：内置读写/搜索/命令/回忆/计划/提问工具集，支持 200 步自愈循环、Prompt 首轮冻结、运行中步骤边界插话（Steer）、90% 上下文自动/手动分段压缩与诊断轨迹记录；提供 `ask_user` 问答卡、计划模式与右侧计划面板（划线评论双向同步）、按回合文件交付回退（Undo/Revert）、符号链接防逃逸、Git/Worktree 全套防恶意协议/合并驱动/filter/hook RCE 隔离、macOS Seatbelt fail-closed 沙箱及三档权限审批流。
- **后台运行时、环境卡片与全能多面板工作台**：支持一次性后台命令/长驻监控、定时唤醒（`schedule_wakeup`）、项目脚本管理与端口发现、右上角宽屏并排/窄屏悬浮环境卡片；右侧多标签面板涵盖原生终端、虚拟化项目文件树与搜索、代码/多媒体与零 cgo Office（XLSX/XLS/ODS/DOCX/PPTX）/SQLite 只读预览、虚拟化 Git Diff（图片 Diff、行/段级评论、`$HOME` 风险防护与 Worktree 全生命周期）、内置浏览器、交互网页预览、计划/审核/诊断面板与 AI 换肤工坊，支持按会话持久化、窄窗自动底部堆叠以及独立会话窗与弹出面板窗。
- **内置可热启停插件生态（Phase 7–9 全量完结）**：内置协作与分屏 7 插件（`subagents`、`side-chat`、`spawn-session`、`sessions`、`review`、`scheduled`、`split-view`）+ 工程与运维插件（`worktree`、`pull-requests` 4 平台拉取请求、`native-ui` 原生界面块、`browser` 内置浏览器与 Chrome Cookie 同步、`preview` 回复内交互网页、`ssh` 三栏 SSH/SFTP 运维台与 AI 助手、`usage` 使用统计与 `spend` 账本分析、`session-status-cards` 会话状态卡、`image` 生图与画廊），均支持热启停与自动清理；全局截屏等扩展已迁出至独立插件市场 `plume-plugins`。
- **插件市场、MCP 连接器与插件体系 v2 生态**：统一「插件市场」支持 v2 在线目录（抗 SSRF、真实 PNG 图标并发流式解码与语义兜底）、本地插件上传与热重载、Skills / MCP 连接器（含 `.mcp.json` 启停、`${NAME}` 变量配置与可取消 OAuth 登录）/ Hooks / 长期记忆自动整理 / LSP / 符号索引；外部插件通过纯标准库 `pkg/`（`pluginapi` / `uischema` / `pluginsdk`）、Node 24 / Go 双轨运行时、双层 UI 槽位、Ed25519 验签、macOS Seatbelt / Linux `bwrap`+seccomp / Windows AppContainer+Job Object 三端硬沙箱、Steward 代管与 `plume-plugin` CLI 接入；内置应用内独立更新模态弹窗（下载/暂停/继续/取消、多语日志与一键重启）。

---

## 目录结构与模块地图（ADR-0005 全仓原子化分层）

全仓严格执行 **5 个顶层大域、任意目录扇出 ≤ 7、单文件 ≤ 650 行、零横向耦合**。单包生产文件上限见[架构规范](spec/tech/architecture-layout.md#2-目录扇出与单包硬上限)。包数、子包清单和依赖图以 [架构文档](ARCHITECTURE.md) 及 `make check-layout`、`bash scripts/ci/check-imports.sh` 为准。

```text
plume/
├── main.go                          极薄进程入口（≤ 30 行，仅调用 internal/app/shell.Run）
├── automation_e2e.go                唯一 -tags=e2e 自动化构建桩（干净发布版零引入）
├── resources/icon.png               应用安装包图标源（运行期 UI 资产一律在 internal/infra/assets）
├── internal/
│   ├── infra/                       L0 资源、多语、平台、网络与存储
│   ├── core/                        L1 会话、模型、智能体、命令和工作区
│   ├── plugin/                      L1/L3 插件内核、宿主、沙箱、运行时和 CLI
│   ├── ui/                          L2 tokens → atoms → molecules → engines
│   └── app/                         L3 共享状态、五大业务域与应用主壳
│       ├── state/                   主线程 App 与后台 Runtime
│       ├── panel/                   右侧面板与工作台
│       ├── settings/                设置中心
│       ├── desktop/                 桌面宿主、浮层与独立窗
│       ├── sidebar/                 侧栏、项目与扩展中心
│       ├── chat/                    聊天记录、输入框与工具卡片
│       └── shell/                   Host 装配、会话与轮次编排、内置插件适配
├── pkg/                             L0 独立纯标准库契约子模块（github.com/wJiaaa/plume/pkg）
├── scripts/ci/                      并发双模块 CI 门禁（含 ADR-0005 目录布局、多进程分片与 12 项仓库外反例）
├── docs/                            架构决策记录（ADR-0001~0005）、原生插件协议与插件市场/沙箱专题文档
├── ARCHITECTURE.md                  完整四层与垂直原子包架构说明
└── AGENTS.md                        工程规范、代码红线与开发/AI 协作手册
```

---

## 环境要求与快速开始

### 环境要求

- **Go**：`1.27.4`（与 `go.mod` 及 `mygo v1.0.0-beta.10` 工具链对齐；独立契约子模块 `pkg/` 兼容 Go `1.22.0+`）
- **操作系统**：macOS `13.0+`（主力开发与打包平台；CI 同时在 Linux 跑全量无头单测并校验 Windows 交叉编译，发布工作流支持 macOS arm64/x64 与 Windows amd64/arm64）
- **模型网关与服务商**：启动后可在「设置 › 模型」中连接 Magpie 网关或配置 Anthropic / OpenAI / Gemini / ChatGPT OAuth / 自定义端点（本地数据目录独立存放于 `~/.plume-mygo`，可通过 `PLUME_MYGO_HOME` 覆盖）。

### 常用开发命令

项目提供统一 [Makefile](Makefile) 入口（内部固定 `GOWORK=off` 避免双模块工作区污染）：

```bash
# 查看全部可用命令
make help

# 开发模式启动桌面端
make dev

# 构建 macOS 原生应用包（build/darwin-arm64/Plume.app）与插件 CLI（build/plume-plugin）
make build
make build-plugin-cli

# L1 日常开发极速并发闭环（5–15s：静态门禁 + 全仓 mygo vet + 冒烟 + 改动子包单测）
make check-fast
make race-changed

# L2 跨模块无头单元测试（并发且复用 Go 缓存）/ shell 分片并发全测
make test
make test-shell

# L3 合并/推送前全量并发门禁（含 shell 多进程分片 + Windows 交叉编译）与合并对齐体检
make check
make merge-parity
make check-full   # 强制无缓存 + 必跑离线 SDK 反例（与 CI 100% 一致）

# 全仓竞态校验 / 视觉快照 / 离线 SDK 反例 / 静态门禁
make race
make snapshots
make check-sdk
make fmt
make vet
make check-gates
```

---

## 工程规范与质量门禁

所有贡献与迭代均需遵守 [AGENTS.md](AGENTS.md) 与 [CONTRIBUTING.md](CONTRIBUTING.md) 定义的硬性工程规范，并由 [scripts/ci/check.sh](scripts/ci/check.sh) 自动校验：

1. **薄根入口与原子目录硬红线（ADR-0005）**：仓库根目录仅允许 `main.go`（≤ 30 行）与 `automation_e2e.go`（≤ 15 行）、`resources/` 仅留安装包图标源、`internal/` 仅 5 个顶层大域、全仓任意目录扇出 ≤ 7。单包手写生产文件上限见[架构规范](spec/tech/architecture-layout.md#2-目录扇出与单包硬上限)，由 `scripts/ci/check-package-layout.sh` 强制校验，无历史豁免。
2. **单文件规模红线（100% 达标）**：全仓库所有手写生产 Go 文件均严格控制在 **≤ 650 行**（由 `scripts/ci/check-file-size.sh` 强制守护，仅按 Go 官方约定豁免 `// Code generated ... DO NOT EDIT.` 机器生成文件，历史基线已清零）。
3. **严格自底向上单向依赖边界**：由 `scripts/ci/check-imports.sh` 强制校验双模块全部生产包白名单、领域/平台包零 GUI 依赖、UI 四级原子单向递增且零 `*app`/零业务/零 `plugin/host` 依赖、`internal/app` 五大垂直业务域零横向耦合、`pkg/` 纯标准库零 cgo 以及 `-tags=e2e` 隔离。
4. **主题过渡零撕裂与 MyGo 防坑门禁**：UI 生产代码（`internal/app/**` 与 `internal/ui/**`，除 `internal/ui/tokens/theme/`）禁止裸调 `Element.Transition(...)`、`Element.Cache()`、`Element.AnimateColor(...)` 或 `p.Dark` 布尔硬切，且严禁已实证 MyGo API 陷阱（由 `check-theme-transitions.sh` 与 `check-mygo-pitfalls.sh` 强制校验）。
5. **多语言与离线 SDK 契约校验**：`mygo i18n check` 校验中英双语词表参数/复数完备性；`scripts/ci/check-plugin-sdk.sh` 在临时 `file://` Go module proxy 中做空缓存冷构建并并发验证 12 项违禁反例。

---

## 文档导航

- [internal/ui/README.md](internal/ui/README.md)：UI 四级原子组件分录、原生滚动体系、设计 Token 与新增准入清单
- [ARCHITECTURE.md](ARCHITECTURE.md)：系统架构、生产包目录全景、双模块依赖图与核心能力清单
- [AGENTS.md](AGENTS.md)：面向开发者与 AI 代理的代码规范、封装约束与 L1/L2/L3 验证工作流红线
- [CONTRIBUTING.md](CONTRIBUTING.md)：贡献指南、提交规范与 PR 自检清单
- [docs/features/plugins-and-market.md](docs/features/plugins-and-market.md)：插件市场、跨平台 OS 沙箱、Steward 代管、CLI 与自动更新规范
- [docs/plugins/v2.md](docs/plugins/v2.md)：Plume 插件体系 v2 协议、Node/Go 双轨与双层 UI 规范
- [docs/adr/0006-plugin-v2-architecture.md](docs/adr/0006-plugin-v2-architecture.md)：插件体系 v2、Node/Go 双轨、双层 UI 与三端硬沙箱决策
- [docs/adr/0002-native-plugin-boundary.md](docs/adr/0002-native-plugin-boundary.md)：原生插件微内核与双模块安全边界决策
- [docs/adr/0003-engineering-standards-and-modularization.md](docs/adr/0003-engineering-standards-and-modularization.md)：单文件 400 行红线与工程门面决策（历史演进基础）
- [docs/adr/0004-thin-root-and-layered-governance.md](docs/adr/0004-thin-root-and-layered-governance.md)：薄根入口与目录治理历史阶段决策（已被 ADR-0005 取代）
- [docs/adr/0005-atomic-modular-architecture.md](docs/adr/0005-atomic-modular-architecture.md)：全仓原子化分层架构与低耦合高内聚目录规范（现行权威）
