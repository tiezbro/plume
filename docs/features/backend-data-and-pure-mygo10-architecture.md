# Plume 后端内核、统一持久化数据层与纯血 MyGo 1.0 单轨架构规范

本文档是 Plume 原生桌面端（基于 Go `1.27.4`、独立契约子模块 `pkg` Go `1.22.0` 与 MyGo `v1.0.0-beta.8`）**后端运行时内核、L0 统一数据存储底座、零双轨状态与窗格契约、零旧世代兼容包袱、高可读模块封装及 CI AST 机械治理体系**的权威工程规格说明书，与前端视觉规范 [docs/features/ui-ux-design-system.md](./ui-ux-design-system.md) 共同构成全栈前后端双支柱单一事实源。

相关单一事实源与执行清单：
- **本规范配套逐项 TodoList（含总计/完成率仪表盘与强制同步规程）**：[需求 #016：后端内核、统一数据层与纯血 MyGo 1.0 单轨架构逐项 TodoList](../requirements/2026-12-10/016-20261210-2135-backend-data-and-pure-mygo10-single-track-todolist.md)（当前进度 **`120 / 120 · 100.0% · 已全部验收达成`**） · [需求总清单](../requirements/todolist.md)
- 原生 UI/UX 五层原子封装与七大渲染子系统规范：[docs/features/ui-ux-design-system.md](./ui-ux-design-system.md)
- 全仓原子化分层与目录硬红线：[ADR-0005](../adr/0005-atomic-modular-architecture.md) · [ARCHITECTURE.md](../../ARCHITECTURE.md)
- 插件沙箱边界与 v2 双模块契约：[ADR-0002](../adr/0002-native-plugin-boundary.md) · [ADR-0006](../adr/0006-plugin-v2-architecture.md) · [插件市场与 v2 生态](./plugins-and-market.md)
- 工程协作、分级验证与代码可读性规范：[AGENTS.md](../../AGENTS.md)
- 前置技术栈收口、去重与耦合审计档案：[需求 #011](../requirements/2026-12-10/011-20261210-0942-mygo10-cleanup-zero-compat-plan.md) · [需求 #012](../requirements/2026-12-10/012-20261210-0954-cohesive-abstractions-and-maintainability.md) · [需求 #014](../requirements/2026-12-10/014-20261210-1715-architecture-cohesion-coupling-deep-audit.md)

---

## 一、设计目标、全栈后端拓扑与实测现状账单

Plume 后端与数据层承载着多服务商 LLM 流式推理、200 步工具自愈循环、多智能体并发协作（子代理 / 侧边提问 / 派生会话 / 信件投递）、16 个可热启停内置插件、跨平台硬沙箱外部插件宿主、SQLite 会话/费用/诊断双数据库以及 20+ 类本地配置与密钥持久化存储。

为确保任何开发者或 AI 编程助手在阅读任意包时**「30 秒看懂职责边界、改一处规则只动一个包、绝无新旧两套写法并存」**，全栈后端与数据层围绕 **5 条核心工程铁律** 构建：

1. **彻底零双轨（Zero Dual-Track）**：严禁在任何结构体中并存 `Foo` 与 `FooFunc`/`FooFn`/`FooReader` 值/函数双轨；严禁在任何 `Host` 中并存 `Foo` 与 `FooFor` 主窗格/分屏双轨；严禁在内存领域模型中长期背负新旧两套持久化兼容字段。
2. **100% 纯血 MyGo 1.0 响应式状态驱动（零 0.1.x/0.10 过渡范式）**：彻底淘汰 MyGo 0.10 迁 1.0 过渡期的粗粒度 `kit.Domain*` 版本号轰炸 + `ui.DynamicOn` 整树重建模式；细粒度状态即 `*ui.Signal[T]` / `*ui.Memo[T]`，视图常驻挂载、属性原位响应。
3. **L0 物理持久化原语单一事实源**：所有 SQLite 数据库统一走 L0 `internal/infra/storage/sqlitedb` 双句柄 WAL 读写分离底座；所有 JSON/配置落盘统一走 L0 `internal/infra/storage/jsonstore` 与 `atomicfile.WritePrivate`（强制 `0600`、`fsync` 与 Windows 重命名退避重试）。
4. **高内聚子域句柄与最小组合式契约**：拒绝 35+ 字段平铺的万能 `Runtime`、59 字段跨线程混装的 `OverlayUIState` 与 50+ 回调平铺的巨型 `Host`；按单一变化原因聚合为内聚子句柄与 `≤ 12` 字段的嵌入式子契约。
5. **代码即文档与 CI AST 机械守卫**：`doc.go` 仅写包边界与不变量（严禁塞入结构体与业务逻辑），每个生产文件带 1–3 行中文职责头，所有约束编码进 `scripts/ci/check-backend-contracts.sh` Go AST 门禁机械阻断回潮。

### 1.1 全栈后端、数据层与纯 MyGo 1.0 状态桥接架构全景

```mermaid
flowchart TB
    subgraph CIGates["CI 机械治理层（Go AST 零豁免硬门禁）"]
        GImport["check-imports.sh<br/>13路三端并集零过期边"]
        GConc["check-app-concurrency.sh<br/>App零锁 · 协程禁触UI"]
        GRead["check-code-readability.sh<br/>≤650行 · R1-R5反压行"]
        GBack["check-backend-contracts.sh (新增)<br/>B1-B7 零双轨/统一落盘/纯净doc.go"]
    end

    subgraph L3Shell["L3 唯一装配壳与单轨窗格控制层（internal/app/shell · 29 包）"]
        ShellWire["shell/wire*.go · sessionctl · turnctl/engine · turnhost<br/>单一 pane.Target 贯穿（0 IsLegacyPrimaryPane · 0 FooFor）<br/>按子职责组合注入窄 Host 契约（每子契约 ≤ 12 字段）"]
        ShellBuiltin["shell/builtin/* (20包) · pluginui · screenhost<br/>L1 内置插件领域的纯 UI 适配层 · 统一 infra/locales 零硬编码文案"]
    end

    subgraph L3State["L3 状态与纯 MyGo 1.0 细粒度响应式层（internal/app/state · 13 包）"]
        AppMain["主线程独占 state.App（零 sync.Mutex）<br/>拆分内聚弹窗态：ModelMenuUI / CmdKUI / ConfirmDialogsUI / LightboxUI / PaneAnchorUI<br/>细粒度 *ui.Signal[T] 原位更新（淘汰 DomainAll 与粗粒度域轰炸）"]
        RT["并发执行中枢 state.Runtime（四子域高内聚只读句柄）<br/>1. UI: UIDispatcher + PopoutFocusTracker<br/>2. Data: DataHub (Sessions / Diagnostics / Prefs / MediaGC)<br/>3. Collab: delivery.Coordinator (内聚 6 大协作账本)<br/>4. Ext: ExtensionHub (BgJobs / Wakeups / Scripts / ExtBundle / Market)"]
    end

    subgraph L1Core["L1 零 GUI 核心领域与插件微内核层（internal/core 48 包 + internal/plugin 37 包）"]
        CoreLLM["core/llm (7包) & core/providers (2包)<br/>统一流式协议 · 工具参数规范化 · 零 Electron legacy_import 残留"]
        CoreAgent["core/agent (20包) & core/commands (5包)<br/>Kernel 200步循环 · 单一 UnifiedPlan · delivery.Coordinator<br/>bgjobs / diagnostics / hooks / lsp / mcp / wakeups / websearch"]
        CoreSess["core/session (Schema v6) & core/workspace (11包)<br/>单轨 Summary/Draft · 关系投影列 + RO() 零锁并发读<br/>路径安全 Containment · Git/Worktree 防 RCE · 7类 scheme:// 路由"]
        PluginSys["plugin/host (7包纯stdlib) · sandbox · runtime (8包) · builtin (18包)<br/>DenySandboxLauncher 生产硬隔离 · 60Hz uibatch 快照投递"]
    end

    subgraph L0Infra["L0 基础设施与统一存储引擎层（internal/infra 14 包 + pkg 6 包）"]
        StorageSQL["infra/storage/sqlitedb (新增)<br/>0700/0600 权限 · 标准 WAL PRAGMA · RW+RO 双句柄读写分离<br/>BaselineDDL 与 Migrations 解耦 · 原子 VACUUM INTO 热备"]
        StorageJSON["infra/storage/jsonstore (新增) + atomicfile + actor + prefs + vault<br/>泛型 Store[T] · 强制 fsync + Win 8次退避重命名 · 坏文件隔离备份<br/>加载边界单次 UpgradeRaw 归一化 · AES-GCM 密钥库"]
        InfraBase["infra/{locales, redact, netguard, doctext, platform, assets, applog}<br/>+ 独立纯标准库契约模块 pkg/{pluginapi, uischema, pluginsdk}"]
    end

    CIGates -.-> L3Shell
    L3Shell --> L3State
    L3Shell --> L1Core
    L3State --> L1Core
    L1Core --> L0Infra
```

### 1.2 非 UI 生产域 145 包全量实测盘点基线（基线 `13917496`）

基于对全仓 `223` 个生产包中除 L2 `internal/ui/`（`33` 包）与 L3 五大视图域（`45` 包）之外的 **145 个后端/数据/插件/状态/主壳包（1,075 个手写生产 `.go` 文件）** 加上 L3 交互契约层的全量 AST 扫描，当前待治理的精确基线如下：

| 类别 | 全仓 AST 实测基线数字 | 代表源码证据 | 目标终态 |
| :--- | :---: | :--- | :---: |
| **L3 结构体 `Value/Func` 双轨** | **18 个结构体 / 52 对** | `ext_hub_host.go` (`HubHost` 6 对)、`market_chrome.go` (`KindHeaderSpec` 8 对)、`defaultmodels/doc.go` (`Host` 8 对)、`trace_host.go` (6 对)、`tasks_host.go` (4 对) | **`0` 对** |
| **主窗格 / 分屏双轨** | **21 文件 27 处** `IsLegacyPrimaryPane` + **8 `Host` 10 对** `Foo/FooFor` | `composer.Host`、`transcript.Host`、`tools.Host`、`markdown.Host`、`overlays.Host`、`windows.Host` | **`0` 处 / `0` 对** |
| **持久化模型双轨与死结构** | `Preferences` **5 组**双轨 + `Summary` **1 组** + `UnifiedPlan.Report` 死结构 + **4 个** `*_legacy*.go` | `state/prefs/preferences.go`、`core/session/store.go:68`、`unified_plan_compat.go:138`、`core/providers/legacy_import*.go` | **内存模型 `0` 双轨** |
| **MyGo 0.10 粗粒度域轰炸** | `DomainAll` **1 处** + 9 域 **`758` 次 `Notify` / `569` 次 `Watch`** + **`526` 处 `DynamicOn`** | `kit/widgets.go:159-227`（其中 `DomainOverlays` 200 Watch / 259 Notify，`DomainSettings` 149 Watch / 176 Notify） | **`DomainAll=0`，热路径细粒度 Signal 化** |
| **UI 构建函数值传 `Palette`** | **10 处**构建辅助仍值传 `theme.Palette`（纯绘制/计算 140 处合法） | `chat_composer_strips.go`、`composer_attachments.go`、`sessioncards/decorate.go`、`codeview/{cards,surface}.go` | **UI 构建函数 `0` 值传** |
| **SQLite 引擎分裂与锁争用** | **4 包 15 文件**直引 `mygo/plugins/sqlite`；`sessions.db` 单连接全局互斥锁 | `core/session/{store,schema}.go`（读写共抢 `s.mu`、`idx_sessions_parent` 绑在 `migrateToV4`）vs `diagnostics/store.go`（双句柄） | **统一收口 `infra/storage/sqlitedb`** |
| **绕过 `atomicfile` 裸写盘** | 仅 **12 包**用 `atomicfile`；**23 处**配置/状态写盘仍裸调 `WriteFile/Rename` | `infra/storage/prefs/store.go:16-43`（漏 `fsync` 与 Win 重试）、`project.go`、`scripts/store.go`、`always_allow.go`、10 个内置插件 `store*.go` | **配置/状态存储 `100%` 走 `jsonstore`/`atomicfile`** |
| **L3 巨型 `Labels` 与越界 `doc.go`** | **6 个 L3 包**自建 60–88 字段中文 `Labels`；**31 个 `doc.go`** 含代码声明；**1 包 + 11 文件**缺头注释 | `settings/dialog/{searchindex,hooks,memory,scripts}/doc.go`、`panel/frame/diagnostics/doc.go`、`sidebar/extensions/doc.go` | **`0` 越界 `doc.go`、`100%` `infra/locales` 与注释全覆盖** |

---

## 二、L0 统一持久化数据底座设计（`internal/infra/storage` 七子包定型）

### 2.1 `internal/infra/storage` 目录容量与单向依赖设计

当前 `internal/infra/` 顶层直接子目录为 `7/7` 满额（`assets`、`doctext`、`locales`、`netguard`、`platform`、`redact`、`storage`），而 `internal/infra/storage/` 下仅有 **5 个子目录**（`actor`、`applog`、`atomicfile`、`prefs`、`vault`）。利用剩余 **2 个扇出槽位**（`5/7 → 7/7`），在不突破任何 ADR-0005 目录扇出红线的前提下，构建完整的 L0 存储原语矩阵：

| 子包路径（相对 `internal/infra/storage/`） | 允许的本仓依赖 | 核心职责与唯一事实源边界 |
| :--- | :--- | :--- |
| `atomicfile`（现役） | 零本仓依赖（纯标准库） | 同目录排他 `0600` 临时文件创建、`Write` + `Sync`、关闭与权限校验、Windows 8 次递增退避 `RenameWithRetry` 及失败清理 |
| `actor`（现役） | 零本仓依赖（纯标准库） | `SerialQueue`（FIFO 保序串行写盘队列，防并发后发先至）与 `LatestWorker[T]`（合并高频中间态仅执行最新快照，如 `MediaGC`） |
| `jsonstore`（**新增**） | `atomicfile`, `actor` | 泛型原子 JSON 文件存储 `Store[T]`：目录 `0700` 创建、加载边界 `UpgradeRaw` 单次归一化写回、损坏 JSON `.corrupt-<ts>.bak` 留证隔离、同步 `Save` 与保序异步 `SubmitSave` |
| `sqlitedb`（**新增**） | `atomicfile`（+ `mygo/plugins/sqlite`） | 统一 SQLite WAL 双句柄引擎 `Engine`：`0700/0600` 权限、标准 PRAGMA、写连接 `RW` + 独立只读连接 `RO`、声明式 `SchemaSpec`（基线 DDL 与历史迁移解耦）、升级前 `VACUUM INTO` 热备、16MiB WAL 自动 `TRUNCATE` 与强类型 `RowScanner` |
| `prefs`（重构收口） | `jsonstore`（或 `atomicfile` + `actor`） | `preferences.json` 路径契约与保序异步 `Writer`（彻底删除手写无 `fsync` 的 `os.CreateTemp + os.Rename`） |
| `vault`（现役） | `atomicfile` | 主密钥 `vault.key` 管理与 `credentials.json` AES-256-GCM 认证加密存储 |
| `applog`（现役） | `atomicfile`（重命名复用 `RenameWithRetry`） | 5MiB 大小轮转应用诊断日志写入器 |

### 2.2 `sqlitedb` 双句柄 WAL 读写分离引擎规范

业务包（如 `core/session`、`core/agent/runtime/diagnostics`）严禁各自重复拼装 `sqlite.Open`、手写 `PRAGMA` 字符串与 `asInt`/`asInt64` 类型断言，统一委托 `internal/infra/storage/sqlitedb`：

1. **双句柄物理隔离（零读锁争用）**：
   - **写句柄 `rw *sqlite.DB`**：由引擎内部 `writeMu sync.Mutex` 串行化保护，提供 `ExecWrite(ctx, fn)` 与 `Tx(ctx, stmts)`；每次写事务提交后按字节计数或周期轻量探测 `-wal` 体积，超过 `WALCheckpointThresholdBytes`（默认 `16MiB`）时自动执行 `PRAGMA wal_checkpoint(TRUNCATE)`。
   - **只读句柄 `ro *sqlite.DB`**：对非 `:memory:` 磁盘库自动以 `sqlite.OpenOptions{ReadOnly: true, BusyTimeout: 5 * time.Second}` 打开独立 WAL 读连接（内存库透明回退复用 `rw`），由 `lifeMu sync.RWMutex` 仅保护关库生命周期——**任意数量的主线程/后台读查询（`QueryRO`）可与流式写事务 100% 并发执行、零互斥阻塞**。
2. **基线 DDL 与增量迁移彻底解耦（根治结构债 `SD-5`）**：
   ```go
   // SchemaSpec 声明式定义单个 SQLite 数据库的最新完整基线结构与历史版本升级阶梯。
   type SchemaSpec struct {
       CurrentVersion int
       // BaselineDDL 包含最新版本的全部 CREATE TABLE 与全部 CREATE INDEX（新库一步到位，零迁移依赖）。
       BaselineDDL []string
       // Migrations 按 FromVersion 升序排列；仅当 0 < diskVersion < CurrentVersion 时先做 VACUUM INTO 热备再逐步执行。
       Migrations []MigrationStep
   }

   type MigrationStep struct {
       ToVersion int
       Apply     func(ctx context.Context, rw *sqlite.DB) error
   }
   ```
   - **全新空库（`diskVersion == 0` 且无既有表）**：直接执行 `BaselineDDL` 并置 `PRAGMA user_version = CurrentVersion`，不再绕道执行 `migrateToV4` 等历史补丁；哪怕未来彻底删空 `Migrations` 切片，新库表与索引也 100% 完整。
   - **未来高版本库（`diskVersion > CurrentVersion`）**：在未执行任何写 `PRAGMA` 前立即关闭并返回哨兵错误 `ErrSchemaTooNew`，保持磁盘字节零改动。
   - **旧版本磁盘库（`0 < diskVersion < CurrentVersion`）**：先调用 `VacuumIntoBackup` 生成 `<db>.v<ver>.bak` 完整快照，再顺序执行 `ToVersion > diskVersion` 的迁移步骤。
3. **统一行扫描辅助（`sqlitedb.Row`）**：提供零反射开销的 `Int(col)`、`Int64(col)`、`Float64(col)`、`String(col)`、`Bool(col)`，彻底消除 `session`、`diagnostics`、`documents` 中重复三遍的 `asInt`/`asInt64`/`asString`。

### 2.3 `sessions.db` Schema v6 关系投影与读路径无锁化

当前 `core/session/store.go` 的 `sessions` 表仅有 `(id, updated_at, summary, context, parent_id)`，其中 `ProjectID`、`Owner`、`Archived`、`Pinned`、`PinModel`、`Model` 全部藏在 `summary` JSON 文本中，且 `Store.List`、`readSummary`、`SpendSummary` 均与流式草稿刷盘共用 `s.mu.Lock()`。升级至 **Schema v6**（基于 `sqlitedb.Engine`）：

- **补齐高频过滤关系投影列**：在 `sessions` 表增加 `project_id TEXT NOT NULL DEFAULT ''`、`owner TEXT NOT NULL DEFAULT ''`、`archived INTEGER NOT NULL DEFAULT 0`、`pinned INTEGER NOT NULL DEFAULT 0`，并建立复合索引 `idx_sessions_list ON sessions(archived, pinned DESC, updated_at DESC)` 与 `idx_sessions_project ON sessions(project_id, updated_at DESC)`（与 `idx_sessions_parent` 一并写入 `BaselineDDL`）。
- **读路径全面切至 `engine.QueryRO`**：`List`、`GetSummary`、`Records`、`ReadContext`、`ListQueue`、`SpendSummary`、`Export` 全部通过独立 WAL 只读连接无锁查询并在锁外做 JSON 解码；仅 `CreateWithOptions`、`AppendRecord`、`UpdateDraft`、`Truncate` 等变更操作经 `engine.ExecWrite` 串行化，彻底消除高并发多智能体流式吐字期间切换会话或悬停侧栏的锁等待。

### 2.4 `jsonstore.Store[T]` 泛型持久化与全仓 23 处裸写盘收口清单

所有落盘于 `~/.plume-mygo`（`DataDir`）或项目 `.plume/` 配置目录的 JSON/配置文件，一律严禁手写 `os.WriteFile` 或缺省 `Sync()` 的 `os.CreateTemp + os.Rename`：

```go
// Options 配置单个类型安全 JSON 存储文件的原子落盘、加载升级与损坏保护策略。
type Options[T any] struct {
    Path       string
    Default    func() T
    // UpgradeRaw 可选：在首次读取到旧版字段时于字节级或结构级完成一次性迁移，返回 upgraded=true 时自动触发后台原子回写。
    UpgradeRaw func(raw []byte, out *T) (upgraded bool, err error)
    // Normalize 每次加载后与保存前执行的纯函数不变量归一化（如数值钳制、去重排序）。
    Normalize  func(*T)
    // BackupCorrupt 为 true 时遇到损坏 JSON 自动以 RenameWithRetry 隔离为 <path>.corrupt-<unixms>.bak 并返回明确错误或默认态。
    BackupCorrupt bool
    OnAsyncError  func(error)
}
```

- **必须全量收口至 `jsonstore` / `atomicfile` 的 23 处生产代码点**：
  1. `internal/infra/storage/prefs/store.go`（`preferences.json`：修复漏 `fsync` 与漏 Windows 重试）；
  2. `internal/infra/storage/applog/applog.go`（日志轮转改用 `atomicfile.RenameWithRetry`）；
  3. `internal/core/workspace/project/project.go`（`projects.json`）；
  4. `internal/core/workspace/project/scripts/store.go`（项目脚本配置）；
  5. `internal/core/workspace/gitutil/worktree/store.go`（Worktree 元数据）；
  6. `internal/core/workspace/filechanges/undo.go`（移除局部重复的 `retryWinBusy`，统一调 `atomicfile.RenameWithRetry`）；
  7. `internal/core/workspace/resources/builtin_scratch_artifact.go`；
  8. `internal/core/agent/always_allow.go`（`always-allow.json`）；
  9. `internal/core/agent/prompt/presets_session.go`（提示词预设与人设存储）；
  10. `internal/core/agent/workflow/plan.go`（计划文件持久化）；
  11. `internal/core/agent/runtime/mcp/content/documents.go`；
  12. `internal/core/commands/memory/memory_io.go`；
  13. `internal/core/commands/skills/skills_commands_crud.go`；
  14. `internal/core/skinstudio/store.go` & `background/background_io.go`（`skins.json` 与背景清单）；
  15. `internal/plugin/host/{process_staging.go, trust/local_trust.go}`；
  16. `internal/plugin/runtime/{extproviders/engines_catalog_cache.go, noderuntime/download.go, procstdio/spawn_paths.go}`；
  17. `internal/plugin/cli/{cli.go, cli_dev_link.go, cli_pack_install.go}`；
  18. 内置插件持久化层：`plugin/builtin/{scheduled/store_io.go, collab/subagents/store_io.go, collab/sidechat/bindings.go, collab/review/brief_store.go, vcs/pullrequests/store.go, ops/image/media.go, ops/ssh/store*.go, web/browser/settings.go, web/preview/store_io.go}`；
  19. 应用壳配置导出：`app/shell/{turnhost/runtime_extensions.go, screenhost/export_clipboard.go:195}`。
- **精确白名单（仅允许针对「用户工作区业务文件编辑/显式另存导出」保留受控文件 I/O）**：`core/workspace/fileops.go`、`core/agent/tools/tool_write_atomic.go`、`core/agent/runtime/lsp/workspace_edit.go`（但它们的跨平台重命名同样复用 `atomicfile.RenameWithRetry`），以及用户显式「导出文件到桌面/下载目录」与只读临时沙箱预览拷贝 `documents/sqlite.go`。

---

## 三、持久化数据「边界单次归一化、内存 100% 单轨」契约

历史数据向下兼容绝不能以「污染核心结构体、让所有业务读取器背负 `if new != "" { ... } else { fallbackOld }` 双轨分支」为代价。统一采用 **边界一次性升级（Boundary One-Shot Normalization）** 范式：

### 3.1 `preferences.json` 五组历史双轨字段彻底退场
在 `internal/app/state/prefs/` 新增独立解码升级文件 `preferences_upgrade.go`：仅在 `LoadPreferences` 反序列化阶段通过轻量 `legacyPreferencesOverlay` 一次性识别旧字段，将其折算填入现行唯一字段，并在 `upgraded == true` 时经 `PrefsWriter` 自动回写纯净新格式；**运行时 `Preferences` 结构体彻底删除以下 5 组历史双轨字段**：

| 拟删除的旧双轨字段 | 吸收后的唯一权威单轨字段 | 附带清理的旧兼容辅助 |
| :--- | :--- | :--- |
| `Accent int` + `AccentColor string` | `LightAccentColor` + `DarkAccentColor` | 删除 `Accent` 下标优先/回退三层判断链 |
| `UIFont string` | `LightUIFont` + `DarkUIFont` | 界面字体直接按明暗单轨读取 |
| `Contrast *float64` | `LightContrast` + `DarkContrast` | 删除 `ContrastValue()` 旧回退分支 |
| `CodeTheme string` | `CodeLightTheme` + `CodeDarkTheme` | 将 `tokens/codetheme.MapLegacy` 内收为升级期私有表，删除跨包公开 `MapLegacy` |
| `RetryEnabled *bool` + `RetryMaxAttempts int` | `RetryPolicy *llm.RetryPolicy` | `ResolvedRetryPolicy` 简化为 4 行零分支读取 |

### 3.2 会话、草稿与计划工作流模型单轨化
1. **`session.Summary` 血缘单轨化（`internal/core/session/store.go`）**：自定义或加载边界将旧顶层字符串 `"spawnedFrom": "<id>"` 自动吸收为 `SpawnedFromMeta: &SpawnedFromInfo{SessionID: id}`，从 `Summary` Go 结构体中**删除冗余字段 `SpawnedFrom string`**，确保内存只有 `ParentSessionID`（真子会话）、`SpawnedFromMeta`（顶层派生会话）、`ForkedFrom`（分叉来源）三条正交单轨。
2. **流式草稿块单轨化（`internal/core/session/draft_codec.go:84`）**：`llm.Content` 中思考正文已严格固定在 `Thinking` 字段，移除 `filterDraftBlocks` 中回退读取 `c.Text` 的旧过渡分支。
3. **计划模型死结构清理与文件正名（`core/agent/workflow` & `panel/plan` & `state/environment`）**：
   - 需求 `#010-B` 已彻底废除计划总报告 UI，但 `core/agent/workflow/unified_plan_compat.go:138` 与 `UnifiedPlan.Report` / `PlanReport` / `SynthesizePlanReport` 仍在后台合成与拷贝死数据——**彻底删除 `PlanReport` 相关类型、字段与合成函数**；
   - 将消息流工具结果解码收敛进 `unified_plan_codec.go`（替代含糊的 `unified_plan_compat.go`），内部业务流转只认唯一 `UnifiedPlan`；
   - 将 `internal/app/state/environment/registry/provider_legacy.go` 正名为 `provider_core.go`（`RegisterCoreProviders`），消除「现役核心分节被叫作 legacy」的误导命名；
   - 将 `internal/app/panel/plan/panel_plan_legacy.go` 精简收敛为纯计划原文/历史 Markdown 查看子视图 `panel_plan_markdown.go`。
4. **旧世代 Electron 导入模块退役（`core/providers/legacy_import*`）**：
   - Plume 原生 MyGo 架构使用独立 `~/.plume-mygo` 数据目录已稳定运行并成为唯一主干，净删 `internal/core/providers/{legacy_import.go, legacy_import_read.go}` 与 `internal/app/settings/providers/providers_legacy_dialog.go`（及对应孤立词条与 `Host` 接线），彻底切断与已归档 Electron 时代的跨代代码耦合。
5. **费用账本入参结构统一（`core/agent` ↔ `core/session`）**：
   - 消除 `core/agent/observe_spend.go:223`（26 字段 `agent.SpendRecord`）与 `core/session/spend.go:45`（25 字段 `session.SpendRecord`）的镜像双结构体拷贝：在 `core/session` 统一定义 `SpendRecord` 核心字段，在 `core/agent` 仅用窄包装 `TurnSpendInput{Record session.SpendRecord; StartedAt, FirstWordAt, FinishedAt int64; Pricing *llm.ModelPricing}` 组合嵌入，消除 20+ 同名字段手工逐一赋值。

---

## 四、清除 MyGo 0.10 过渡范式：100% 纯血 MyGo 1.0 响应式单轨

### 4.1 终结粗粒度 `kit.Domain*` 版本号轰炸，确立三级响应式粒度契约

全仓目前有 `758` 次 `Signals.Notify(kit.Domain*)` 与 `526` 处 `ui.DynamicOn`，这是从 MyGo 0.10 即时模式迁往 1.0 保留模式时留下的最大过渡痕迹。纯血 MyGo 1.0 严格区分三级更新机制：

| 状态变化类型 | 唯一允许的 MyGo 1.0 机制 | 严禁使用的 0.10 过渡反模式 |
| :--- | :--- | :--- |
| **1. 标量属性变化**（开关、文本、计数、高亮下标、展开布尔、加载态、尺寸） | 细粒度 `*ui.Signal[T]` / `*ui.Memo[T]` 直接喂给 `Style(s.Dynamic(...))`、`primitive.Text{Value: fn}`、`Checked(fn)`、`Disabled(fn)`（**0 节点销毁重建**） | 改普通 `struct` 字段后调 `Signals.Notify(DomainOverlays/DomainSettings)` 触发外层 `ui.DynamicOn` 重建整块面板 |
| **2. 条件显隐与同构列表增删重排** | `ui.Show(condFn, build)` / `ui.For(itemsMemo, keyFn, rowBuild)` + `ui.NewMemoFunc(..., slices.Equal)` 稳定化 | 在 `ui.DynamicOn(func() int { return a.Signals.Watch(DomainX) }, ...)` 里手写 `if` 或 `for` 循环每次推倒重挂 |
| **3. 异构视图种类（`Kind`）切换**（如面板 Tab 切从 `Terminal` 切到 `Git`、预览从 `Image` 切到 `DocGrid`） | `ui.DynamicOn(kindMemo.Get, ...)`——**键函数返回值只能是低基数结构身份（如 `TabKind`、`SessionID`）**，绝不能包含单调递增的 `uint64` 域版本号！ | 把 `rev := a.Signals.Watch(DomainPanel)` 塞进 `DynamicOn` 的 `key struct` 导致任何小改动都改变 key 强制卸载重挂整棵子树 |

**分步收敛硬指标**：
1. **立即彻底删除 `kit.DomainAll`**：消除全窗无差别广播；
2. **拆解头号重灾区 `DomainOverlays`（200 Watch / 259 Notify）**：为 `ModelMenu`、`CmdK`、`ContextPopover`、`EnvCard`、`ConfirmDialogs`、`SidebarHoverCard` 建立各自独立的局部 `*ui.Signal`（如 `OpenSig *ui.Signal[bool]`、`QuerySig *ui.Signal[string]`、`ActiveIdxSig *ui.Signal[int]`），做到打开/悬停/输入互不串扰；
3. **拆解二号重灾区 `DomainSettings`（149 Watch / 176 Notify）**：在 `SettingsUIState` 与 `Preferences` 变更入口提供按主题/字体/模型/快捷键分域的细粒度 `Memo`/`Signal`，在设置页点选单个开关时零整页重建。

### 4.2 L3 应用层 18 个结构体 / 52 对 `Foo / FooFunc` 双轨字段清零详表

对标 `#011 T3` 已完成的 L2 43 结构体零双轨标准，将 L3 `internal/app/` 残留的全部 **18 个结构体 / 52 对**静态值与函数并存字段一次性收敛为**单一入口**（凡挂载后可能随会话、项目、异步加载或偏好变化的数据一律只保留单一 `func() T` 字段并去掉冗余 `Func`/`Fn`/`Reader` 后缀，命名清爽统一）：

| 序号 | 源码文件与行号 | 结构体名 | 对数 | 待清零的全部双轨字段对（收敛为单一响应式字段） |
| :---: | :--- | :--- | :---: | :--- |
| 1 | `app/panel/frame/diagnostics/tasks_host.go:23` | `TasksHost` | `4` | `SessionID/Func`, `Jobs/Func`, `Subagents/Func`, `LoadError/Func` |
| 2 | `app/panel/frame/diagnostics/trace_host.go:21` | `TraceHost` | `6` | `SessionID/Func`, `SessionTitle/Func`, `PanelWidth/Func`, `Entries/Func`, `Loading/Func`, `LoadError/Func` |
| 3 | `app/panel/frame/startpane/doc.go:94` | `SectionItem` | `1` | `IconColor/IconColorFn` → 单一 `IconColor func(theme.Palette) s.Color` |
| 4 | `app/settings/commands/state.go:63` | `Host` | `1` | `Projects/ProjectsFn` |
| 5 | `app/settings/dialog/defaultmodels/doc.go:27` | `Host` | `8` | `ChatModels/Func`, `ImageModels/Func`, `EffectiveImageHint/Func`, `AutoTitleEnabled/Func`, `MemoryAvailable/Func`, `MemoryAutoEnabled/Func`, `SideChatEnabled/Func`, `Reduced/Func` |
| 6 | `app/settings/dialog/memory/doc.go:322` | `CommandDiagnosticsHost` | `1` | `WorkspaceDir/WorkspaceDirFunc` |
| 7 | `app/sidebar/extensions/ext_chat_elicitation.go:26` | `ElicitationHost` | `1` | `CurrentSessionID/CurrentSessionIDFunc` |
| 8 | `app/sidebar/extensions/ext_chat_hook_runs.go:27` | `HookRunsHost` | `1` | `Records/RecordsFunc` |
| 9 | `app/sidebar/extensions/ext_hub_host.go:28` | `RailNavHost` | `2` | `SettingsOpen/Func`, `ExtensionsBadge/Func` |
| 10 | `app/sidebar/extensions/ext_hub_host.go:144` | `HubHost` | `6` | `Projects/Func`, `SkillResult/Func`, `Connectors/Func`, `PluginSources/Func`, `PluginMeta/Func`, `StewardDisplayName/Func` |
| 11 | `app/sidebar/extensions/market/market_catalog.go:22` | `CatalogCallbacks` | `2` | `PluginSources/Func`, `PluginMeta/Func` |
| 12 | `app/sidebar/extensions/market/market_chrome.go:29` | `KindHeaderSpec` | `8` | `SearchPlaceholder/Func`, `Projects/Func`, `ShowRefresh/Func`, `ShowProject/Func`, `ShowAddSkill/Func`, `ShowAddConn/Func`, `ShowNewPlugin/Func`, `OutdatedCount/Func` |
| 13 | `app/sidebar/extensions/market/market_detail.go:22` | `DetailCallbacks` | `2` | `ActiveOrigin/Func`, `StewardDisplayName/Func` |
| 14 | `app/sidebar/extensions/market/market_grid_window.go:23` | `CardGridWindowSpec` | `3` | `Cols/Func`, `Count/Func`, `ViewHeight/Func` |
| 15 | `app/state/environment/state.go:382` | `Host` | `3` | `Prefs/Func`, `HasOpenSubMenu/Func`, `GitBranches/Func` |
| 16 | `app/state/extensions/plugins/contracts.go:40` | `StageHeaderSlot` | `1` | `CloseTip/CloseTipFunc` |
| 17 | `app/state/extensions/plugins/contracts.go:48` | `StagePaneTopRowReq` | `1` | `CloseTip/CloseTipFunc` |
| 18 | `app/state/extensions/plugins/contracts_v2_slots.go:18` | `RequestCardReq` | `1` | `ExtraCount/ExtraCountReader` |

### 4.3 UI 构建函数零值传 `theme.Palette` 与 `*ui.Context` 作用域纪律

1. **清零剩余 10 处值传 `theme.Palette` 的 UI 节点构建函数**：
   - **唯一边界**：纯值计算函数（如 `BuildPaletteCSS(p theme.Palette) string`、`buildSSHTerminalTheme(pal theme.Palette) terminal.Theme`、`RenderMermaid(src, p)` 离屏几何光栅、`dayCellAttr(p, ...)`）接收当帧 `theme.Palette` 快照完全合法；**任何挂载 `ui.Element` 节点的构建函数**严禁接收静态 `theme.Palette` 值或双传 `(r ui.Reader[theme.Palette], initP theme.Palette)`。
   - **定点清理**：改造 `chat/composer/{chat_composer_strips.go, composer_attachments.go}`（`buildComposerInlineChipsFor`、`buildInlineAttachmentChipsFor` 改用 `theme.Reader()`）、`shell/builtin/ops/sessioncards/decorate.go`（`buildApprovalDecoration`、`buildDoneDecoration` 改用 `theme.Reader()`）以及 `ui/molecules/codeview/{cards.go, surface.go}`（移除冗余 `initP theme.Palette` 双参，内部直接 `r.Peek()`）。
2. **`*ui.Context` 显式传递 vs `ui.Current()` 黄金准则**：
   - **必须显式持有/传递 `*ui.Context` 的 3 类场景**：① 窗口根部注册与销毁清理（`BindWindowScrollClaim(c)`、`BindLightboxWindowScope(c)`）；② 异步回调、定时器或 `OnCleanup` 卸载钩子需要回投原所属窗口 `c.Post(...)`（如 `richinput` 双代际 IME `detachView`）；③ `WallNow(c)` 测试虚拟时钟校准。
   - **同步视图构建子函数**：在同一活动窗口同步构建调用栈内，子函数直接使用 `ui.Current()`，不再在 5–6 层内部 UI 辅助函数签名首参机械透传 `c *ui.Context`。

---

## 五、统一窗格契约（`pane.Target`）与大域 `Host` 组合式解耦

### 5.1 终结主窗格 / 分屏双轨（清零 27 处 `IsLegacyPrimaryPane` 与 10 对 `Foo/FooFor`）

当前全仓存在 **21 个生产文件 / 27 处 `IsLegacyPrimaryPane`** 分支与 **8 个 `Host` / 10 对 `Foo` + `FooFor`** 成对回调（`SD-2`），根源在于早期只有单主窗格，后来叠加上双会话分屏与独立弹出会话窗（Popout Session Window）时保留了旧无参入口。

**单轨统一设计**：在 `internal/app/state/kit/pane` 定义轻量值对象 `Target`（或直接使用非空 `*pane.ChatPane`）：
- 主窗口左/主会话槽、主窗口右分屏槽、独立弹出会话窗在初始化时**全部绑定正式 `*pane.ChatPane` 实例**（主槽固定 `Kind: PanePrimary`，分屏槽 `Kind: PaneSplit`，独立窗 `Kind: PanePopout`），**不存在 `pane == nil` 的旧回退路径**。
- 彻底删除 `IsLegacyPrimaryPane` 辅助函数及其全部 21 个文件 27 处分支，并将以下 **8 个 `Host` 中的 10 对双轨方法**合并为单一带 `*pane.ChatPane`（或 `sessionID string`）参数的方法：
  1. `chat/composer.Host`：`TryPasteClipboardImage(For)`、`TogglePlanMode(For)`（2 对 → 2 单一方法）；
  2. `chat/transcript.Host`：`AttachFilePaths(For)`、`RequestRevertMessage(For)`（2 对 → 2 单一方法）；
  3. `chat/tools.Host`：`EffectivePermission(For)`（1 对 → 1 单一方法）；
  4. `chat/markdown.Host`：`SendChoiceCardMessage(For)`（1 对 → 1 单一方法）；
  5. `desktop/overlays.Host`：`RetryLastTurn(For)`（1 对 → 1 单一方法）；
  6. `desktop/bridge.Host`：`AttachFilePaths(For)`（1 对 → 1 单一方法）；
  7. `desktop/windows.Host`：`PanelTabLabel(For)`（1 对 → 1 单一方法）；
  8. `sidebar/projects.Host`：`OpenGitPanel(For)`（1 对 → 1 单一方法）。

### 5.2 巨型扁平 `Host` 按职责子契约组合化规范

为遵循 ADR-0005「五大垂直业务域零横向 `import`、由 `shell/wire*.go` 单向装配」，各域通过 `Host` 结构体注入外部能力。但当单个扁平 `Host` 超过 25 个字段时（当前共有 7 个 `Host` 达 32–58 字段），阅读接线与编写局部单测的认知负担急剧上升。

**组合式窄契约规则（每个子契约 `≤ 12` 字段）**：
- `sidebar/extensions.HubHost`（`58` 字段）→ 拆分为 `MarketOpsHost`、`SkillsOpsHost`、`MCPConnectorsHost`、`PluginsOpsHost`、`WorkspaceContextHost` 5 个内聚子结构体组合；
- `desktop/windows.Host`（`50` 字段）→ 拆分为 `SessionPopoutHost`、`PanelPopoutHost`、`WindowChromeHost`、`WindowToastHost` 4 个子结构体；
- `shell/builtin.Host`（`48` 字段）与 `shell/turnhost.Host`（`44` 字段）→ 按 `SessionOps`、`TurnOps`、`WorkspaceOps`、`OverlayOps`、`ExtensionOps` 分组嵌入；
- `desktop/overlays.Host`（`47` 字段）、`state/environment.Host`（`39` 字段）、`chat/composer.Host`（`32` 字段）→ 同样按 3–4 个正交职责子块分组，使得单元测试只需初始化被测子块（如 `Host{Clipboard: ...}`），`shell/wire*.go` 也按职责分函数清晰装配。

---

## 六、后端运行时中枢（`state.Runtime`）与主线程浮层态（`OverlayUIState`）高内聚重构

### 6.1 `state.Runtime` 四子域聚合解耦（`internal/app/state/agent_runtime.go`）

当前 `state.Runtime` 平铺 **42 个字段**、直接导入 **21 个包**，把 UI 线程派发锁、磁盘写队列、多智能体信件账本和插件市场客户端混在同一层级。重构为 **4 个高内聚、零循环依赖的只读子域句柄**：

1. **`Runtime.UI`（`*UIDispatcher`）**：独占管理 `ExpectAsyncDispatch`、`BindDispatch`、`Dispatch`、`PostUI`、`CallUI`、启动 FIFO 缓冲以及从 `OverlayUIState` 迁入的跨线程副窗焦点追踪器 `PopoutFocusTracker`（`sync.Map` + `atomic.Int32`）。
2. **`Runtime.Data`（`*DataHub`）**：集中持有 `DataDir`、`Store *session.Store`、`Diagnostics *diagnostics.Store`、`PrefsWriter *prefs.Writer`、`AlwaysAllow *agent.AlwaysAllowStore`、`PromptPresets *prompt.PresetStore`、`ScratchMgr`、`FileChanges`、`MediaGC` 以及通用串行写队列，统一在 `Close()` 阶段按依赖逆序排空刷盘。
3. **`Runtime.Collab`（`*delivery.Coordinator`，下沉至 `internal/core/agent/delivery`）**：将原本散露在 `state.Runtime` 顶层的 `CollabHub`、`TurnCauses`、`LetterLedger`、`SpawnedReports`、`ChildTasks`、`PeerPacer`、`Waiters` 7 个协作组件收口进 L1 `delivery.Coordinator` 单一高内聚领域对象——`app/state` 不再感知信件账本与子任务等待表的内部拼装细节。
4. **`Runtime.Ext`（`*ExtensionHub`）**：聚合 `BgJobs`、`Wakeups`、`Scripts`、`WorktreeInit`、`TermExec`、`ExtBundle`、`MarketClient/Store/AutoUpdater` 与 `Plugins` 注册表。

### 6.2 `state.OverlayUIState` 纯主线程化与五子域拆分（根治结构债 `SD-3`）

`internal/app/state/desktop.go:20` 的 `OverlayUIState`（当前 59 个字段）执行两步净化：
1. **线程所有权彻底纯净**：将 `focusedPopouts sync.Map` 与 `focusedPopoutCnt atomic.Int32` 迁入 `Runtime.UI.PopoutFocus`，使 `state.App` 及其所有子结构体 100% 成为纯主线程零同步原语结构（由 `check-app-concurrency.sh` 机械守护）。
2. **按浮层生命周期拆分为 5 个命名子结构体**：`ModelMenu ModelMenuUIState`、`CmdK CmdKUIState`、`Confirms ConfirmDialogsUIState`、`Lightbox LightboxUIState`、`EnvCard EnvCardUIState`，彻底终结在一张 59 字段大表里找弹窗开关的历史。

---

## 七、L3 本地化单一事实源：清零巨型静态 `Labels` 透传与硬编码中文

L2 `internal/ui/*` 组件通过窄 `Labels` 接收文案是为了严守「L2 零业务、零 `infra/locales` 依赖」红线；但 **L3 `internal/app/*` 本身就是消费 `internal/infra/locales` 的应用业务层**。审计发现 6 个 L3 业务包误搬了重型静态 `Labels` 模式，在各自 `doc.go` 中定义了 **60–88 个 `string` 字段的 `Labels` 结构体 + 纯中文硬编码 `DefaultLabels()`**，另有扩展中心硬编码中文与 `pickExtText` 内联双语分支（`#014 G5`）：

- **必须彻底清零并收归 `internal/infra/locales` 的 7 处 L3 落点**：
  1. `internal/app/settings/dialog/searchindex/doc.go`（`88` 字段静态 `Labels`）；
  2. `internal/app/panel/frame/diagnostics/doc.go`（`83` 字段静态 `Labels`）；
  3. `internal/app/settings/dialog/hooks/doc.go`（`73` 字段静态 `Labels`）；
  4. `internal/app/sidebar/extensions/doc.go`（`67` 字段静态 `Labels`）+ `ext_hub_host.go` / `ext_hub_plugins.go` 硬编码中文 + `ext_hub_server_dialog.go` 的 `pickExtText` 内联双语分支；
  5. `internal/app/settings/dialog/memory/doc.go`（`64` 字段静态 `Labels`）；
  6. `internal/app/settings/dialog/scripts/doc.go`（`60` 字段静态 `Labels`）；
  7. `internal/app/state/environment/registry/doc.go`（`36` 字段静态 `Labels`）。
- **收益一举三得**：① 全部中英双语词条纳入 `internal/infra/locales` 单一事实源并受 `go tool mygo i18n check` 占位符与缺词校验保护；② 直接使用 `locales.*` 响应式词条函数，切换中英文时 **100% 零节点树重建原位热更新**（根治切英文仍残留中文标题的缺陷）；③ 一次性削减 ~1,800 行样板结构体与 `Resolve()` 判空补默认值代码。

---

## 八、可读性、三级中文注释契约、`doc.go` 纯净度与容量水位线规范

好架构的终极检验标准是**「任何一个工程师打开任意目录和文件，不用全局搜索跳转十次就能轻松读懂逻辑」**。

### 8.1 三级中文注释与命名契约（代码即自解释文档）

1. **第一级 —— 包级 `doc.go` 纯净契约（`≤ 40` 行，零代码声明）**：
   - `doc.go` **只允许包含包级中文 GoDoc 注释与 `package <name>` 声明**，用 5–15 行清晰回答三个问题：**本包拥有什么核心决定？本包不负责什么（留给哪一层）？跨线程/持久化/零值有什么关键不变量？**
   - **严禁在 `doc.go` 中声明任何 `type`、`func`、`var`、`const`**。全仓当前检出的 **31 个含声明越界 `doc.go`** 必须全部迁入 `<领域>_<子职责>.go`（注意：对已处于 `12/12` 满额的 7 个包——`panel/frame/diagnostics`、`sidebar/extensions`、`core/agent/runtime/{hooks,websearch}`、`core/providers`、`core/workspace/approval`、`plugin/builtin/{documents,web/browser}`，必须将 `doc.go` 精简或与同职责 `types.go`/`entry.go` 合并，严禁突破 `≤ 12` 文件上限！）。
   - 补齐当前全仓唯一缺失紧邻包级 GoDoc 的 `internal/infra/storage/prefs`。
2. **第二级 —— 生产文件顶部职责头契约（1–3 行中文）**：
   - 每个手写生产 `.go` 文件第 1 行必须以 `// <filename>.go 负责/定义/实现...` 写明本文件的单一职责与核心入口；一次性补齐当前检出的 **11 个零顶部注释生产文件**（`updater.go`、`stream_pace.go`、`magpie/icon.go`、`locales/wrap.go`、`prefs/store.go`、`uibatch/ui_batch.go`、`markdown/syntax/{alert_icons,code_language,l10n,reveal}.go`、`tokens/theme/palette.go`）。
3. **第三级 —— 导出符号与复杂边界注释契约（写「为什么」而非复述「做什么」）**：
   - 所有跨包导出的类型、常量、函数与方法必须有以标识符开头的中文 GoDoc；
   - 涉及**锁与线程归属**（如「仅限 UI 主线程调用」或「可跨 goroutine 并发调用，写操作由内部队列串行化」）、**半开区间与单位**（如 `[start, end)`、像素 DIP vs 物理 px、毫秒 `UnixMilli`）、**失败原子性承诺**（如「返回 error 时磁盘原文件保持不变且临时文件已清理」）必须在定义处一次写清；禁止写 `// i 加 1` 这类废话注释。

### 8.2 低认知负荷代码风格与长函数/大测试拆解标准

- **主路径平直化（嵌套深度 `≤ 4` 层）**：统一采用早返回卫语句（Guard Clauses）先拦截空值、取消与错误，把核心业务决定放在最左缩进主干；针对 `plugin/builtin/documents/{ods,xlsx,ppt_html}.go` 与 `infra/doctext/{odf,xlsx}.go` 中嵌套达 7–8 层的 XML/BIFF 解析循环，按节点类型提取命名清晰的 `parseRow` / `parseCell` 纯函数。
- **函数颗粒度硬目标**：业务/算法/存储函数 **目标 `≤ 80` 行（硬上限 `≤ 140` 行）**，UI 布局构建函数 **目标 `≤ 120` 行（硬上限 `≤ 180` 行）**；优先拆解当前全仓 12 个 `≥ 300` 行的超长函数（如 `buildTranscriptItemsInternal`、`OverlayScrollbar`、`buildTaskCard`、`richinput.View`）。
- **拒绝多布尔位置参数**：凡包含 `≥ 2` 个 `bool` 或同类型位置参数的函数（如 `foo(id, true, false, true)`），一律封装具名 `Options` / `Spec` 结构体或语义枚举常量。
- **测试文件按场景分治（建议 `≤ 600` 行）**：将 `internal/app/shell/chat_alignment_test.go`（`3,277` 行）、`main_test.go`（`1,420` 行）、`composer_commands_test.go`（`1,150` 行）按独立业务场景拆分为 `*_test.go`（测试文件不计入单包 12 个生产文件配额，拆分零负担且报错秒定位）。

### 8.3 满载目录（`7/7`）与满载包（`12/12`）容量释放策略

针对当前 18 个 `7/7` 满扇出目录与 20+ 个 `12/12` 满文件包：
- **纵向内聚归组释放横向扇出**：例如 `internal/core/agent/runtime`（当前 `7/7`：`bgjobs`、`diagnostics`、`hooks`、`lsp`、`mcp`、`wakeups`、`websearch`）未来新增运行时子系统时，可将后台调度类（`bgjobs` + `wakeups`）归入子域或复用现有子包，绝不硬破 `≤ 7`；
- **消除薄包装与 `Labels` 巨石释放单包文件槽位**：清退 L3 巨型 `Labels` `doc.go`、退役 `legacy_import*.go` / `panel_plan_legacy.go` 并下沉通用原语后，`core/providers`、`panel/plan`、`panel/frame/diagnostics`、`sidebar/extensions` 等满载包自然腾出 1–2 个健康文件余量。

---

## 九、高性能与并发安全铁律（120FPS 零阻塞、零竞态、优雅关停）

1. **UI 主线程零阻塞 I/O 铁律**：主线程事件回调、响应式 `Memo`/`Watch` 计算与 `Draw`/`DrawOver` 阶段**严禁执行任何磁盘 `os.Stat` / `os.ReadFile`、SQLite 查询、子进程派生（`git` / `lsof`）或同步锁等待**；一切文件探测（如 `filelink`）、Git 状态刷新与 SQLite 读取统一在后台协程完成后经 `Runtime.UI.PostUI` 投递不可变快照更新细粒度 `Signal`。
2. **SQLite 吞吐与内存有界性**：
   - 高频流式场景（`diagnostics` 轨迹、流式草稿 `drafts`）坚持**内存增量合并 / LRU 内容哈希去重 + 后台有界批量事务落盘**（8 并发子智能体压测保持 `TotalAlloc ≤ 32MB`、缓存命中率 `≥ 99%`）；
   - 所有读查询走 `sqlitedb.Engine.QueryRO` 独立只读 WAL 连接，写事务绝不跨网络/跨 LLM 请求持有连接锁。
3. **`context.Context` 全链路取消与优雅关停四步序**：
   - L0 `sqlitedb`、L1 `core/*` 与 `plugin/*` 所有涉及磁盘、数据库、网络或子进程的公开方法第 1 参数必须为 `ctx context.Context`；需在请求取消后仍落盘收尾的停机状态显式使用 `context.WithoutCancel(ctx)` 并配超时上限。
   - `Runtime.Close` 严格固定四步关停序：**① 封闭 `UIDispatcher` 并唤醒所有阻塞中的 `CallUI` 返回 `false`（彻底根除主线程停泵后 AB-BA 死锁）→ ② 取消 `LifeCtx` 并限时等待活跃 Turn 协程收敛 → ③ 关闭 `Collab` 与外部插件宿主进程树 → ④ 按序排空 `MediaGC` / `PrefsWriter` / `Diagnostics` / `Sessions` 写队列并执行最终 `Close()`**。

---

## 十、后端与纯 MyGo 1.0 单轨 CI 机械门禁设计（`check-backend-contracts.sh`）

与 `check-ui-composition.sh` 完全同构，建立纯 Go AST 静态门禁套件，把本文档的后端、数据与单轨契约固化为本地 `make check-fast` 与云端 GitHub Actions 不可绕过的机械红线。

### 10.1 门禁文件布局

```text
scripts/ci/
├── check-backend-contracts.sh           # Shell 入口（支持 --self-test / --report / --report --summary-only）
└── lib/
    ├── run_ast_checker.sh               # 共享 AST 构建与缓存入口（0700 私有缓存或 mktemp -d）
    ├── backend_contracts_ast.go.tmpl    # 纯 Go AST 核心扫描内核（全仓零豁免严格检查）
    └── test_backend_contracts.py        # 独立单责正反例自测套件（含 from __future__ import annotations 兼容 Python 3.9+）
```

### 10.2 7 条 Go AST 核心检测规则（B1–B7）与精确白名单

| 编号 | Go AST 检测规则 | 扫描范围 | 精确白名单（唯一合法例外） | 现行强制状态 |
| :---: | :--- | :--- | :--- | :--- |
| **B1** | **零双轨结构体**：禁止任何 `struct` 同时含同名字段对 `X` + `XFunc`/`XFn`/`XReader`，或 `X` + `XFor` | `pkg/**`、`internal/**` 生产 `.go` | 无（全仓零豁免） | 全仓零豁免硬拦截 |
| **B2** | **零裸持久化写盘**：禁止直接调用 `os.WriteFile(` 或 `os.Rename(` 绕过 `infra/storage/{atomicfile,jsonstore}` | `internal/{infra,core,plugin,app}/**` 生产 `.go` | `infra/storage/atomicfile/**`、用户工作区文件操作（`core/workspace/fileops.go`、`tool_write_atomic.go`、`lsp/workspace_edit.go`）、显式用户导出与测试沙箱临时拷贝 `documents/sqlite.go` | 全仓零豁免硬拦截 |
| **B3** | **SQLite 唯一引擎底座**：禁止业务包直调 `sqlite.Open(` 或散写 `PRAGMA ` 字符串 | `internal/**` 生产 `.go` | `internal/infra/storage/sqlitedb/**`、`plugin/builtin/documents/sqlite.go`（只读外部办公库沙箱预览）、`plugin/builtin/web/browser/chrome_sync_darwin.go`（只读系统浏览器导入） | 全仓零豁免硬拦截 |
| **B4** | **零旧世代兼容符号**：禁止出现 `IsLegacyPrimaryPane`、`MapLegacy`、`PlanReport`、`SynthesizePlanReport`、`kit.DomainAll` 及 `legacy_import` | `internal/**` 生产 `.go` | 无（永久封禁回潮） | 全仓零豁免硬拦截 |
| **B5** | **`doc.go` 纯净度与包注释全覆盖**：每个生产包必须含紧邻 `package` 的中文 GoDoc；任何 `doc.go` 严禁包含 `type`/`func`/`var`/`const` 声明 | `pkg/**`、`internal/**` 生产 `.go` | 自动生成包（`// Code generated`） | 全仓零豁免硬拦截 |
| **B6** | **L3 本地化单一事实源**：禁止 `internal/app/**` 定义含 `≥ 15` 个 `string` 字段的静态 `Labels` 结构体或 `pickExtText` 内联双语函数绕过 `infra/locales` | `internal/app/**` 生产 `.go` | 无（L2 `internal/ui/**` 正常允许窄 `Labels`） | 全仓零豁免硬拦截 |
| **B7** | **UI 构建函数零值传 `Palette`**：禁止返回或挂载 `ui.Element` 的 `build*`/`render*`/`View*` 函数签名接收非 `Reader` 静态值参数 `theme.Palette` | `internal/{ui,app}/**` 生产 `.go`（排除 `tokens/theme/**`） | 纯离屏图像/CSS/终端色表计算函数（`RenderMermaid`、`BuildPaletteCSS`、`buildSSHTerminalTheme`、`buildMainBarSegments`、`buildCacheBarSegments`） | 全仓零豁免硬拦截 |

### 10.3 四级 CI 流水线标准挂接（与既有 8 大门禁并列为第 9 大门禁）
1. **`scripts/ci/check-fast.sh`**：识别 `check-backend-contracts.sh`、`run_ast_checker.sh`、`backend_contracts_ast.go.tmpl` 与 `test_backend_contracts.py` 变更标记 `backend_gate_touched=1`，并发区常驻执行 `check-backend-contracts`（触及门禁或共享构建器时并发跑 `--self-test`）。
2. **`scripts/ci/check.sh`**：阶段 1（`launch_p1`）固定并发执行 `check-backend-contracts` 与 `check-backend-contracts-selftest`，任一失败秒级阻断。
3. **`Makefile`**：新增 `check-backend-contracts` 目标并并入 `check-gates` 第 13 路并发协程。
4. **`.github/workflows/ci.yml`**：通过 `verify` Job（`PLUME_CHECK_FULL=1`、`PLUME_NO_CACHE=1`）自动生效，零额外 YAML 维护负担。

---

## 十一、新增或重构后端 / 数据 / 状态代码的 8 条准入 Checklist

1. **放对层级与存储底座**：物理文件与 SQLite 原语只放 L0 `infra/storage/{atomicfile,actor,jsonstore,sqlitedb,prefs,vault,applog}`；纯领域模型与业务规则放 L1 `core/*` 或 `plugin/builtin/*`（零 GUI 导入）；主线程界面态放 `state.App` 子结构体，跨协程协调放 `state.Runtime` 四大子句柄；跨域接线放 `shell/wire*.go`。
2. **零双轨字段与零双轨方法**：新增 `Spec` / `Options` / `Host` 每个语义只留 **1 个字段**（动态数据一律 `func() T` 且不带冗余 `Func` 后缀）；会话/窗格相关动作一律显式接收 `*pane.ChatPane` 或 `sessionID`，绝不写无参主窗格特判。
3. **纯血 MyGo 1.0 细粒度信号**：局部状态变更直接驱动细粒度 `*ui.Signal[T]` / `*ui.Memo[T]` 原位更新；`ui.DynamicOn` 仅用于低基数视图种类 `Kind` 切换，严禁把递增版本号塞入 `DynamicOn` key。
4. **持久化边界单次升级**：磁盘 schema 演进在 `sqlitedb.Migrations` 或 `jsonstore.Options.UpgradeRaw` 边界一次性完成，内存结构体只保留最新单轨定义；新增配置落盘一律走 `jsonstore.Store[T]`。
5. **SQLite 读写分离与无锁读**：所有只读查询走 `engine.QueryRO`，不在写事务锁内做网络请求、大段 JSON 格式化或跨模块回调。
6. **L3 文案直走 `infra/locales`**：`internal/app/**` 新增界面文案一律写入 `internal/infra/locales` 双语词表并以响应式函数绑定，严禁硬编码中文或自建大 `Labels` 透传表。
7. **遵守三级中文注释与纯净 `doc.go`**：包有 `doc.go`（`≤ 40` 行零声明），文件顶有 1–3 行职责说明，导出符号有含线程/错误契约的 GoDoc，函数嵌套 `≤ 4` 层、业务函数目标 `≤ 80` 行。
8. **先红后绿测试与并发验证**：所有 Go 命令带 `GOWORK=off`、测试带 `-trimpath=false`；涉及存储/并发/状态变更必跑受影响包 `go test -race -count=3` 与 `make check-fast`，确保零临时文件泄漏、失败保原数据完整。

---

## 十二、分批零风险实施路线与逐项 TodoList（联动需求 `#016`）

> **完整 120 项逐文件可勾选清单、实时总进度/百分比仪表盘与更新规程**已建档于：[需求 #016：后端内核、统一数据层与纯血 MyGo 1.0 单轨架构逐项 TodoList](../requirements/2026-12-10/016-20261210-2135-backend-data-and-pure-mygo10-single-track-todolist.md)，并已同步挂载至 [需求总清单](../requirements/todolist.md)。

按以下 **8 个正交可回退阶段（Phase A – Phase H）** 推进，任何时刻工作区均保持 `make check` 100% 绿灯：

1. **Phase A（规范与索引闭环 · `4/4` 已完成）**：落地本文档、同步 `AGENTS.md`（含修正 SQLite 真实 4 包白名单说明）与 `ARCHITECTURE.md` 顶导链接、建立 `#016` 120 项 TodoList 并登记总表。
2. **Phase B（新建 `check-backend-contracts.sh` 机械门禁 · `14` 项）**：落地 B1–B7 Go AST 扫描内核、Python 3.9+ 兼容自测套件、初始双向棘轮基线并挂入四级 CI 流水线，先锁死零增量劣化。
3. **Phase C（L0 `sqlitedb` + `jsonstore` 底座与全仓持久化收口 · `26` 项）**：建成 `infra/storage/{sqlitedb,jsonstore}`，修复 `prefs` 写盘，升级 `diagnostics.db` 与 `sessions.db`（Schema v6 投影列 + `RO()` 零锁读 + 基线 DDL 解耦），并将全仓 23 处裸写盘 100% 收口。
4. **Phase D（数据模型单轨化与旧世代兼容退役 · `10` 项）**：落地 `preferences.json` 边界升级并净删 5 组双轨字段与 `MapLegacy`；单轨化 `Summary.SpawnedFrom`、`draft_codec`、`UnifiedPlan`（净删 `PlanReport` 死代码）与 `SpendRecord`；下线旧 Electron `legacy_import*` 并归位 `*_legacy.go`。
5. **Phase E（L3 52 对双轨结构体清零与纯 MyGo 1.0 细粒度信号升级 · `22` 项）**：逐一清零 18 个 L3 结构体的 52 对 `Foo/FooFunc`，清零 10 处值传 `theme.Palette` UI 构建函数，清理冗余同步 `*ui.Context` 透传，删除 `DomainAll` 并将 `DomainOverlays`/`DomainSettings` 核心热路径升级为细粒度 `Signal` 原位更新。
6. **Phase F（`pane.Target` 单轨窗格契约 · `16` 项）**：统一主槽、分屏槽与独立弹出窗的 `*pane.ChatPane` 生命周期，清零全仓 21 文件 / 27 处 `IsLegacyPrimaryPane` 与 8 `Host` / 10 对 `Foo/FooFor`。
7. **Phase G（`Runtime` / `OverlayUIState` / 大 `Host` 解耦、L3 `locales` 收口与注释/`doc.go` 净化 · `24` 项）**：下沉 `delivery.Coordinator` 并将 `state.Runtime` 收敛为四大子句柄；拆分 `OverlayUIState`；组合化 7 个超 30 字段大 `Host`；将 7 处 L3 巨型 `Labels`/内联双语迁入 `infra/locales`；清零全部 31 个越界 `doc.go` 并补齐 100% 包/文件头中文注释。
8. **Phase H（棘轮归零、高并发压测与全量终验 · `4` 项）**：`backend-contracts-baseline.txt` 彻底清零启用全仓零豁免硬约束，跑通 `make check-full`、全仓 `make race`、10 会话并发读写 SQLite 基准、`TestPerf120FPSBudgetsGate`（4/4）与零干扰后台 Metal E2E 终验。
