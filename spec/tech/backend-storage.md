# 后端内核、统一存储与单轨契约

本规范覆盖 L0 `internal/infra/**`、L1 `internal/core/**`、内置插件内核与插件宿主的数据持久化、单轨结构与后台可靠性红线，由 `scripts/ci/check-backend-contracts.sh`（B1–B7 零豁免严格检查）机械强制。

## 开发准则

### 1. 纯后端边界与统一数据目录

- **L0/L1 与 `plugin/host` 零 GUI 依赖**：严禁引入 `mygo/ui`、`mygo/markdown`、`mygo/shader`（仅 `infra/locales` 允许 `mygo/i18n`，仅受控 SQLite 白名单允许 `mygo/plugins/sqlite`）。
- **独立数据目录**：统一使用 `~/.plume-mygo`（支持 `PLUME_MYGO_HOME` 覆盖），隔离 SQLite 会话库、0600 偏好队列、加密 Vault 密钥库、插件目录与运行日志；严禁在代码或默认发现路径中读写旧 Electron 版 `~/.plume`。
- **运行日志规范**：持久化日志统一经 `internal/infra/storage/applog`（`<DataDir>/logs/plume.log`，超 5 MiB 原子轮转、拒符号链接目标、转义内部 `\r`/`\n` 防日志注入）。

### 2. 后端与纯血单轨契约（B1–B4，零豁免）

- **B1 零双轨结构体**：禁止 `pkg/**`、`internal/**` 任意 `struct` 存在同名双轨字段对 `X` + `XFunc`/`XFn`/`XReader` 或 `X` + `XFor`（全仓零白名单）。持久化数据在读入边界单次归一化，内存全程保持单轨。
- **B2 零裸持久化写盘**：禁止 `internal/{infra,core,plugin,app}/**` 裸调 `os.WriteFile(` 或 `os.Rename(`；所有配置、缓存与 JSON 持久化统一经 `internal/infra/storage/{atomicfile,jsonstore}` 原子落盘（精确白名单仅限 `atomicfile` 自身、用户工作区文件操作、用户显式另存导出与 `documents/sqlite.go` 预览沙箱拷贝）。
- **B3 SQLite 唯一引擎底座**：禁止 `internal/**` 散调 `sqlite.Open(` 或散写 `PRAGMA` SQL，统一收归 L0 `internal/infra/storage/sqlitedb`（精确白名单仅限 `infra/storage/sqlitedb/**`、`plugin/builtin/documents/sqlite.go`、`plugin/builtin/web/browser/chrome_sync_darwin.go`；会话与诊断均复用 `sqlitedb`，保持 Schema v6 关系投影与只读无锁并发读边界）。
- **B4 零旧世代兼容符号与文件**：严禁回添 `IsLegacyPrimaryPane`、`MapLegacy`、`PlanReport`、`SynthesizePlanReport`、`DomainAll` 及 `*_legacy*.go` / `legacy_import*` 文件。

> 注：同脚本的 B5（纯净 `doc.go` 与包注释全覆盖）与 B6（L3 禁大 `Labels`/内联双语）见 [`../comments.md`](../comments.md)；B7（UI 构建函数零值传 `theme.Palette`）见 [`mygo-runtime.md`](./mygo-runtime.md)。

### 3. 错误处理、并发与网络防护

- **禁止静默吞掉关键错误**：文件读写、进程清理、桌面桥接与用户交互操作不得无故 `_ = fn(...)`；用户触发失败须反馈 Toast 或清晰提示，后台清理失败须记录诊断信息或向上传播；确属无害忽略须附简短原因注释。
- **可取消协程与时钟**：后台 goroutine 必须绑定 `context.Context` 或显式停止通道，确保窗口或进程退出时完全回收无泄漏；周期轮询使用 `time.Ticker` 配合 `select <-ctx.Done()`，避免裸 `time.Sleep`。
- **外链与文件安全**：所有远程图片/目录抓取遵循 `internal/infra/netguard` 抗 SSRF 约束（校验公网单播 IP 与 DNS 解析后复核），解包与本地文件读取严格防路径穿越与软链逃逸。

## 检查点

- 新增持久化写盘全部经 `atomicfile` / `jsonstore`，新增 SQLite 连接经 `sqlitedb`，未引入裸 `os.WriteFile` / `os.Rename` / `sqlite.Open` / 散落 `PRAGMA`。
- 新增结构体无 `Foo/FooFunc`、`Foo/FooFor` 双轨字段，无遗留 `*_legacy*.go` 文件或兼容符号。
- 新增后台协程均有明确退出路径，无静默吞错或裸 `time.Sleep` 轮询。
- 校验命令：`make check-backend-contracts`、`make race-changed`。

## 事实来源

- `scripts/ci/check-backend-contracts.sh`、`scripts/ci/lib/run_ast_checker.sh`
- `internal/infra/storage/{actor,applog,atomicfile,jsonstore,prefs,sqlitedb,vault}`
- `internal/core/session/`、`internal/infra/netguard/`
- `docs/features/backend-data-and-pure-mygo10-architecture.md`
- 相关 rule：[`architecture-layout.md`](./architecture-layout.md)、[`app-concurrency.md`](./app-concurrency.md)、[`../comments.md`](../comments.md)
