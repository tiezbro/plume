# Plume 工程与协作入口（AGENTS.md）

本文件是 Plume 仓库面向**人类开发者与 AI 编程助手**的精简入口，仅保留每次会话都需要生效的高频约束；详细红线、分层规则、CI 门禁与验证细则按需从 [`spec/`](spec/README.md) 渐进加载。

## 1) 快速必读（MUST）

- **[MUST] 架构治理以降低维护成本为首要目标**。遵循第一性原理，保持克制和高内聚，拒绝过度设计。让同一条业务规则尽量只需改一处，不为提高架构评分或美化统计指标发起重构。具体取舍见 [设计与评审](spec/loop.md#设计与评审)。
- **[MUST] 云舟（Flows）协作与闭环**：
  - **独立 Profile**：本仓库关联独立 profile `plume`，所有 `flows-cli` 命令或脚本前显式附加 `FLOWS_CLI_PROFILE=plume`，不使用默认 profile 或指向其他站点的 `flows-mcp`。
  - **项目级 Skill 优先**：云舟建单、描述、子任务、Todo、标签、评论与关单优先遵循 `.agents/skills/plume-flows-{authoring,lifecycle,ship}`。
  - **提交与收尾联动**：未经用户要求不私自 `commit`/`push`，但**一旦用户要求提交与云舟任务关联的代码，须同步走完 `plume-flows-ship` 的短人话完成评论、Todo 勾选与关单闭环**（本项目不在云舟登记关联 Git 提交）。
- **[MUST] 语言与术语**：日常交流、计划、评审、提交信息、注释与文档使用简体中文；代码标识符、命令、路径、协议字段与错误原文保持原样，UI 文案统一走 `internal/infra/locales`。
- **[MUST] 双模块与 Go 参数**：所有 Go 命令显式设置 `GOWORK=off`，严禁提交 `go.work`；所有 `go test` 显式携带 `-trimpath=false`。
- **[MUST] 密钥与隐私脱敏**：不读取、打印或记录 `.env`、私钥、令牌；严禁将本机路径（`/Users/...`、`C:\Users\...`）、内网地址、真实会话或私有数据写入代码与 `docs/`。
- **[MUST] 工作区与 Git 安全**：不覆盖或回滚用户已有改动；未经用户明确要求，禁止破坏性 Git 操作（`reset --hard`、`checkout --`、强推）或私自 `commit`/`push`。
- **[MUST] 架构防腐化与插件优先（CI 盲区硬约束）**：
  - **新功能默认走纯契约插件**：除非缺少它应用无法启动或无法完成核心对话主链路，否则新功能默认按 `pkg/pluginsdk` 走纯契约插件（内置与市场同构）；严禁绕开旧插件上限把本该独立的新功能塞进 `internal/app/{chat,desktop,panel,settings,sidebar,shell}`，确需进核心须先说明原因并经用户确认。
  - **门禁、白名单与存量上限只降不升**：未经用户明确批准，严禁上调 `maxLegacyBuiltinPlugins` / `maxLegacyContributorInterfaces` 等冻结上限、恢复按文件分配违规额度的机制、放宽 `scripts/ci/lib/check_imports.py` 白名单，或削弱既有门禁与防回归断言。
  - **克制扩张 `pkg/pluginapi` 与 `pkg/uischema`**：新增公共能力或协议字段前，须确认具备跨 `≥ 2` 个不同插件的通用复用价值；单插件专属状态、交互与定制逻辑留在插件自身 WebView 或私有存储中，不为单一功能污染公共契约。
  - **严禁绕过提交与日常门禁**：本地 `.githooks/pre-commit` 已前置 9 项轻量静态/AST 规范门禁，严禁擅自使用 `git commit --no-verify` 绕过钩子或跳过日常 `make check-fast` 校验。
- **[MUST] 零干扰后台 E2E（按需触发，默认不跑）**：日常开发、常规修复与多会话 / Swarm 并行节点**默认不跑后台 E2E**；仅当用户明确要求或改动触及无头单测无法覆盖的原生窗口/渲染交互时才按需执行，且严禁使用 `CGEvent`、`osascript`、`cliclick`、前台置顶或屏幕截屏抢占用户鼠标与焦点，统一使用 `-tags=e2e` 配合 `scripts/e2e/bg_driver.py`。

## 2) Spec 渐进加载约定（MUST）

- 代码开发、代码评审、排障任务先读 [`spec/safety.md`](spec/safety.md)，再按 [`spec/index.md`](spec/index.md) 根据任务语义与改动路径选择命中的 `domain/` 与 `tech/` 规则；标 `⚠️` 的关键实现面在动手修改前必读。
- **编写或修改代码前、以及评审注释时，必须读取 [`spec/comments.md`](spec/comments.md)**（不以是否计划改动注释为条件）。
- 计划、实现、交付自查按需读取 [`spec/loop.md`](spec/loop.md) 对应章节。
- **按需加载是硬边界**：只读命中的 rule，禁止整目录预读，不递归展开正文中的「相关 rule」链接（被链接规则须独立命中才读）。
- 不涉及代码改动的解释、文案或文档维护只读直接相关资料（修改 `docs/` 时读 [`spec/tech/docs-governance.md`](spec/tech/docs-governance.md)）。

## 3) 项目结构速览

Plume 是基于 Go `1.27.4` 与 MyGo `v1.0.0-beta.13` 的单进程原生 GPU 渲染桌面应用（完整原子化分层架构与依赖图见 [`ARCHITECTURE.md`](ARCHITECTURE.md)）：

- `main.go`、`automation_e2e.go`、`resources/icon.png`：极薄根入口（≤ 30 / ≤ 15 行）与唯一安装包图标源。
- `pkg/`：独立纯 Go 标准库契约子模块（`module github.com/wJiaaa/plume/pkg`，Go `1.22.0`，零第三方、零 cgo）。
- `internal/infra/`（L0）：零业务、零 GUI 基础设施底座（资源、多语、网络防 SSRF、平台/OTA、统一存储）。
- `internal/core/`（L1）：零 GUI 核心业务领域（LLM、Provider、工作区、SQLite 会话、Agent 主循环、命令/市场、换肤）。
- `internal/plugin/`（L1/L3）：内置插件内核、外部插件 v2 宿主、受控进程启动器（`launcher`）、运行时桥接与 `plume-plugin` CLI。
- `internal/ui/`（L2）：四级原子设计原生 UI 体系（`tokens → atoms → molecules → engines`，零 `*app`、零业务依赖）。
- `internal/app/`（L3）：共享状态内核 `state/` + 五大零横向互引业务域（`panel`/`settings`/`desktop`/`sidebar`/`chat`）+ 唯一装配主壳 `shell/`。
- `spec/` 与 `docs/`：`spec/` 存放精炼可执行的长期规范卡片；`docs/` 归档 ADR、长篇架构蓝图与插件协议（日常缺陷、需求与优化统一在云舟建单追踪）；私有草稿放 `/notes/`。

## 4) 两档验证与本机多会话降载策略（仅推送前跑全量）

所有校验脚本均隔离临时目录、复用 Go 缓存，并在本机内置并发上限与跨会话排队槽（轻门禁最多 2 槽共享、全量 `make check` 独占 1 槽，支持 `PLUME_NO_LOCK=1` 绕过；CI 自动直通）。完整细则、测试纪律、按需后台 E2E 与 Merge Parity 见 [`spec/tech/verification-e2e.md`](spec/tech/verification-e2e.md)。

| 档位 | 适用场景 | 必跑命令 | 目标耗时 |
| :--- | :--- | :--- | :--- |
| **日常默认档** | 所有常规功能、UI 微调、Bug 修复、多会话并行与 Swarm 子任务 | `make check-fast`（改并发/插件/状态补 `make race-changed`） | 2–8s |
| **推送前全量档** | 最终合入主干、推送代码（`git push`）或提 PR 前，集中跑 **1 次** | `make check` + `make merge-parity` | 25–50s |

- **禁止越级与重复全量**：日常开发、单任务收尾、以及 Swarm / 多会话并行中的各个子 worker 只跑日常默认档（已覆盖全部 9 项静态/AST 规范红线、全仓 `mygo vet .` & `i18n` 与改动子包单测），**禁止**各自跑 `make check`、`make check-full`、`make race` 或默认后台 E2E；多分支并行等合入主干准备推送前统一跑一次全量即可。
- 小范围纯文档、规范或文案修改只核对内容、链接、脱敏与 `git diff`，不强跑编译测试。

## 5) 维护约定

- 本文件定位为高频入口，优先保持精炼；长期、细颗粒度规则写入 [`spec/`](spec/README.md) 最窄 rule 并同步 [`spec/index.md`](spec/index.md)。
- 可由 CI 机械强制的规则须在对应 `spec/` 中注明校验脚本与命令（合并/推送全量门禁由 `bash scripts/ci/check.sh` 兜底）。
