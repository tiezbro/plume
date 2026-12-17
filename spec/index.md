# Plume spec 路由

`index.md` 是选择 rule 的唯一路由表，加载边界以根目录 [`AGENTS.md`](../AGENTS.md) 为准。代码开发、代码评审、排障先读 [`safety.md`](./safety.md)；编写或修改代码前必须读取 [`comments.md`](./comments.md)（不以是否计划改动注释为条件），评审注释时也必须读取。计划、实现、交付自查按需读取 [`loop.md`](./loop.md) 对应章节。

## 怎么判断命中

- 功能迭代、重构或评审涉及职责划分、共享逻辑或新增抽象时，按 [设计与评审](./loop.md#设计与评审) 比较实际维护成本。
- 看业务对象、安全边界或防回退产品形态，命中 `domain/`。
- 看改动文件路径、代码层、CI 门禁或技术机制，命中 `tech/`。
- `触发文件（files）` 提供强候选；结合实际改动的语义和受影响调用方确定必读集合。`⚠️` 表示高危核心契约或强门禁面，命中时**动手前先读**。
- 一次任务可命中多篇 rule；**只读命中的，禁止整目录预读，不递归展开「相关 rule」链接**（被链接规则须独立命中才加载）。

新增、删除或重命名 rule 时必须同步本表。

## 业务域（domain/）

| rule | 何时读（when） | 触发文件（files） |
| :--- | :--- | :--- |
| [plugin-system](./domain/plugin-system.md) ⚠️ | 内置/外部插件、双轨启停归属、插件市场 v2、Node/Go 双轨、`plume-plugin-ui://` 隔离 WebView、`pluginops/*` 五叶子宿主、`wire_builtin_views.go` 原生绑定、`screenhost` 原生宿主服务、原生轻槽位、受控进程启动器（`launcher`）、签名信任、能力网关、Steward 代管、`plume-plugin` CLI | `pkg/**`、`internal/plugin/**`、`internal/core/commands/market/**`、`internal/ui/engines/pluginsurface/**`、`internal/app/state/extensions/{plugins,views}/**`、`internal/app/shell/wire_builtin_views.go`、`internal/app/shell/pluginops/**`、`internal/app/shell/pluginui/**`、`internal/app/shell/screenhost/**`、`internal/app/shell/builtin/**`、`internal/app/sidebar/extensions/**`、`internal/app/settings/dialog/plugins/**` |
| [desktop-workspace](./domain/desktop-workspace.md) | 主窗无左侧 Rail 极简两栏布局防回退、多窗口与双会话分屏、右侧 6 叶子面板零互引、应用在线自动更新与二进制差分增量更新（OTA）、发布打包顺序 | `internal/app/sidebar/rail/**`、`internal/app/panel/**`、`internal/app/desktop/windows/**`、`internal/app/desktop/updater/**`、`internal/app/settings/storage/**`、`internal/infra/platform/ota/**`、`mygo.json`、`.github/workflows/release.yml` |

## 技术事实（tech/）

| rule | 何时读（when） | 触发文件（files） |
| :--- | :--- | :--- |
| [architecture-layout](./tech/architecture-layout.md) ⚠️ | 新增包/目录、调整跨包 import、修改根入口或 `resources/`、改动 `pkg/` 契约子模块、排查两级默认拒绝依赖门禁（Tier A/B、三端与桌面禁 `esbuild`）或目录扇出（含精确放宽集合）/单包上限门禁 | `main.go`、`automation_e2e.go`、`go.mod`、`pkg/**`、`resources/**`、`internal/**`（新增包或跨层依赖时）、`scripts/ci/check-imports.sh`、`scripts/ci/lib/check_imports.py`、`scripts/ci/check-package-layout.sh`、`scripts/ci/lib/check_package_layout.py` |
| [code-readability](./tech/code-readability.md) | 新增/重构 Go 生产文件、接近 650 行上限、拆分文件/包、文件命名、排查 AST 反压行门禁（R1–R5） | `internal/**/*.go`、`pkg/**/*.go`、`scripts/ci/check-file-size.sh`、`scripts/ci/check-code-readability.sh` |
| [backend-storage](./tech/backend-storage.md) ⚠️ | L0/L1 后端领域代码、配置/JSON 原子落盘（B2）、SQLite 读写与 Schema（B3）、结构体契约与去双轨/去旧符号（B1/B4）、错误处理与后台时钟 | `internal/infra/**`、`internal/core/**`、`internal/plugin/builtin/**`、`internal/plugin/host/**`、`scripts/ci/check-backend-contracts.sh` |
| [app-concurrency](./tech/app-concurrency.md) ⚠️ | L3 桌面应用状态、五大业务域跨界联动、`Host` 契约、`state.App.{CurrentID,Sessions,Views,Draft,History,HistoryIdx}` 单点写入边界与 `ReplaceSessionList` 权威发布、`state.App` 新增字段提醒（`WARN [APP_FIELD]`）、主线程零锁 vs `state.Runtime` 并发隔离、锁/协程/DispatchFn 门禁（8 规则） | `internal/app/**`、`scripts/ci/check-app-concurrency.sh` |
| [ui-design-system](./tech/ui-design-system.md) ⚠️ | L2 原子 UI 组件、新建交互按钮/表单/浮层/表格/滚动区、Satin 视觉约束、U1–U7 零豁免 UI 组合门禁 | `internal/ui/**`、`internal/app/{chat,desktop,panel,settings,sidebar,shell}/**`、`scripts/ci/check-ui-composition.sh` |
| [mygo-runtime](./tech/mygo-runtime.md) ⚠️ | 主题色板绑定与明暗插值、悬停/出入场动效、零重建 i18n、MyGo v1.0.0-beta.13 信号/`Watch`/`OnFrame`/`List`/减弱动效/Overlay/Tooltip/Modal/快捷键/拖拽/托盘 | `internal/ui/**`、`internal/app/**`、`internal/infra/locales/**`、`scripts/ci/check-theme-transitions.sh`、`scripts/ci/check-mygo-pitfalls.sh` |
| [verification-e2e](./tech/verification-e2e.md) | 编写或修改测试、修 Bug 补先红后绿回归、并发 `-race`、无头视觉快照、按需后台 E2E、日常/推送前两档验证、合并前 Merge Parity 检查 | `**/*_test.go`、`scripts/e2e/**`、`scripts/ci/**`、`Makefile` |
| [docs-governance](./tech/docs-governance.md) | 新建/编辑 `docs/` 文档、ADR 取号与单一事实源边界（任务追踪统一走云舟）、公开提交零敏感信息自检 | `docs/**`、`ARCHITECTURE.md`、`CONTRIBUTING.md`、`README.md` |
