# Plume 工程与协作入口（AGENTS.md）

本文件是 Plume 仓库面向**人类开发者与 AI 编程助手**的精简入口，仅保留每次会话都需要生效的高频约束；详细红线、分层规则、CI 门禁与验证细则按需从 [`spec/`](spec/README.md) 渐进加载。

## 1) 快速必读（MUST）

- **[MUST] 云舟（Flows）协作与闭环**：
  - **独立 Profile**：本仓库关联独立 profile `plume`，所有 `flows-cli` 命令或脚本前显式附加 `FLOWS_CLI_PROFILE=plume`，不使用默认 profile 或指向其他站点的 `flows-mcp`。
  - **项目级 Skill 优先**：云舟建单、描述、子任务、Todo、标签、评论与关单优先遵循 `.agents/skills/plume-flows-{authoring,lifecycle,ship}`。
  - **提交与收尾联动**：未经用户要求不私自 `commit`/`push`，但**一旦用户要求提交与云舟任务关联的代码，须同步走完 `plume-flows-ship` 的短人话完成评论、Todo 勾选与关单闭环**（本项目不在云舟登记关联 Git 提交）。
- **[MUST] 语言与术语**：日常交流、计划、评审、提交信息、注释与文档使用简体中文；代码标识符、命令、路径、协议字段与错误原文保持原样，UI 文案统一走 `internal/infra/locales`。
- **[MUST] 双模块与 Go 参数**：所有 Go 命令显式设置 `GOWORK=off`，严禁提交 `go.work`；所有 `go test` 显式携带 `-trimpath=false`。
- **[MUST] 密钥与隐私脱敏**：不读取、打印或记录 `.env`、私钥、令牌；严禁将本机路径（`/Users/...`、`C:\Users\...`）、内网地址、真实会话或私有数据写入代码与 `docs/`。
- **[MUST] 工作区与 Git 安全**：不覆盖或回滚用户已有改动；未经用户明确要求，禁止破坏性 Git 操作（`reset --hard`、`checkout --`、强推）或私自 `commit`/`push`。
- **[MUST] 零干扰后台 E2E**：端到端交互验证与截图严禁使用 `CGEvent`、`osascript`、`cliclick`、前台置顶或屏幕截屏抢占用户鼠标与焦点；统一使用 `-tags=e2e` 配合 `scripts/e2e/bg_driver.py`。

## 2) Spec 渐进加载约定（MUST）

- 代码开发、代码评审、排障任务先读 [`spec/safety.md`](spec/safety.md)，再按 [`spec/index.md`](spec/index.md) 根据任务语义与改动路径选择命中的 `domain/` 与 `tech/` 规则；标 `⚠️` 的关键实现面在动手修改前必读。
- **编写或修改代码前、以及评审注释时，必须读取 [`spec/comments.md`](spec/comments.md)**（不以是否计划改动注释为条件）。
- 计划、实现、交付自查按需读取 [`spec/loop.md`](spec/loop.md) 对应章节。
- **按需加载是硬边界**：只读命中的 rule，禁止整目录预读，不递归展开正文中的「相关 rule」链接（被链接规则须独立命中才读）。
- 不涉及代码改动的解释、文案或文档维护只读直接相关资料（修改 `docs/` 时读 [`spec/tech/docs-governance.md`](spec/tech/docs-governance.md)）。

## 3) 项目结构速览

Plume 是基于 Go `1.27.4` 与 MyGo `v1.0.0-beta.12` 的单进程原生 GPU 渲染桌面应用（完整原子化分层架构与依赖图见 [`ARCHITECTURE.md`](ARCHITECTURE.md)）：

- `main.go`、`automation_e2e.go`、`resources/icon.png`：极薄根入口（≤ 30 / ≤ 15 行）与唯一安装包图标源。
- `pkg/`：独立纯 Go 标准库契约子模块（`module github.com/wJiaaa/plume/pkg`，Go `1.22.0`，零第三方、零 cgo）。
- `internal/infra/`（L0）：零业务、零 GUI 基础设施底座（资源、多语、网络防 SSRF、平台/OTA、统一存储）。
- `internal/core/`（L1）：零 GUI 核心业务领域（LLM、Provider、工作区、SQLite 会话、Agent 主循环、命令/市场、换肤）。
- `internal/plugin/`（L1/L3）：内置插件内核、外部插件 v2 宿主、三端零 cgo 硬 OS 沙箱、运行时桥接与 `plume-plugin` CLI。
- `internal/ui/`（L2）：四级原子设计原生 UI 体系（`tokens → atoms → molecules → engines`，零 `*app`、零业务依赖）。
- `internal/app/`（L3）：共享状态内核 `state/` + 五大零横向互引业务域（`panel`/`settings`/`desktop`/`sidebar`/`chat`）+ 唯一装配主壳 `shell/`。
- `spec/` 与 `docs/`：`spec/` 存放精炼可执行的长期规范卡片；`docs/` 归档 ADR、长篇架构蓝图与插件协议（日常缺陷、需求与优化统一在云舟建单追踪）；私有草稿放 `/notes/`。

## 4) 分级并发验证策略（禁止小改动越级跑全量）

所有校验脚本均并发执行并隔离临时目录、默认复用 Go 缓存，支持多代理/多终端并发运行（禁止强加 `-p 1` 或加锁排队）。完整命令速查、测试纪律、后台 E2E 与 Merge Parity 细则见 [`spec/tech/verification-e2e.md`](spec/tech/verification-e2e.md)。

| 档位 | 适用场景 | 必跑命令 | 目标耗时 |
| :--- | :--- | :--- | :--- |
| **L1 日常默认档** | 单模块实现、UI 微调、常规 Bug 修复 | `make check-fast`（改并发/插件/状态补 `make race-changed`） | 5–15s |
| **L2 跨大域 / 共享底座** | 改动 `pkg/`、`internal/infra/`、`internal/core/`、`internal/app/state/`、`internal/ui/tokens/` | `make check-fast` + `make test` + `make race-changed`（触及 `pkg/`/`internal/plugin/`/`scripts/ci/` 补 `make check-sdk`） | 10–30s |
| **L3 合并 / 推送 PR 前** | 最终合入、提 PR、发布前收口 | `make check` + `make merge-parity` | 25–40s |

- 日常子任务跑完 L1（必要时 L2）即可交付，不要习惯性串联 `check-fast` → `check` → 全仓 `make race`。
- 小范围纯文档、规范或文案修改只核对内容、链接、脱敏与 `git diff`，不强跑编译测试。

## 5) 维护约定

- 本文件定位为高频入口，优先保持精炼；长期、细颗粒度规则写入 [`spec/`](spec/README.md) 最窄 rule 并同步 [`spec/index.md`](spec/index.md)。
- 可由 CI 机械强制的规则须在对应 `spec/` 中注明校验脚本与命令（合并/推送全量门禁由 `bash scripts/ci/check.sh` 兜底）。
