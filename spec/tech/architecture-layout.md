# 架构分层、目录布局与依赖边界

Plume 采用双模块原子化分层架构（ADR-0005），所有目录规模与跨包 `import` 均由 `scripts/ci/check-package-layout.sh` 与 `scripts/ci/check-imports.sh`（Darwin/Linux/Windows 三端并发采集 + Tier A/B 两级默认拒绝依赖门禁）机械强制，历史豁免基线已全部清零。

## 开发准则

### 1. 双模块与薄根入口

- **双模块隔离（严禁提交 `go.work`）**：
  - 根模块 `module plume`（Go `1.27.4`）承载桌面端与全部 `internal/*` 原子包。
  - 独立契约子模块 `pkg/go.mod`（`module github.com/wJiaaa/plume/pkg`，Go `1.22.0`）必须保持**纯 Go 标准库、零第三方依赖、零 cgo、无 `replace`/`tool`**。
  - 所有 Go 命令必须显式设置 `GOWORK=off`。
- **极薄根目录**：仓库根目录仅允许存在 `main.go`（≤ 30 行，仅调用 `shell.Run()`）与 `automation_e2e.go`（≤ 15 行，`-tags=e2e` 构建桩），严禁在根目录平铺任何其他业务或测试 `.go` 文件。
- **资产目录洁净**：`resources/` 仅保留应用安装包图标源（`icon.png`）；所有运行期 UI 图片与厂商 SVG 一律放 `internal/infra/assets/` 并经 `//go:embed` 嵌入。

### 2. 目录扇出与单包硬上限

- 根目录外所有 Go 源码必须落在 `internal/` 或 `pkg/`，禁止新建其他顶层 Go 目录。
- `internal/` 顶层仅保留 **5 个大域**：`infra/`（L0 底座）、`core/`（L1 核心业务领域）、`plugin/`（L1/L3 插件微内核）、`ui/`（L2 四级原生 UI 原子体系）、`app/`（L3 垂直业务原子应用）。`internal/` 与 `internal/app/` 根目录严禁平铺 `.go` 文件。
- **目录扇出默认红线 ≤ 7（仅精确非递归集合放宽宽度）**：`internal/` 与 `pkg/` 下任意非叶子代码目录的直接子目录数默认不得超过 **7 个**；仅 `scripts/ci/lib/check_package_layout.py` 中的 `EXACT_RELAXED_FANOUT_DIRS` 精确非递归放宽宽度，限于 `internal/plugin/builtin` 及其 4 个显式分组目录（`collab`/`ops`/`vcs`/`web`）、`internal/app/desktop`、`internal/app/panel`、`internal/app/settings/dialog`（不递归放宽其下未登记子目录）。
- **永久禁止回潮已退役目录**：`internal/app/shell/builtin` 历史旧式内置插件目录已永久退役，`check_package_layout.py` 与 `check_imports.py` 双重拦截该目录或其下任意 Go 文件/包重新出现或被任何包导入；新内置插件统一走 `internal/plugin/builtin` 纯契约轨道。
- **全仓单包上限 ≤ 20（零豁免）**：全仓任意单个 Go 包（含 `internal/app/shell`）手写生产 `.go` 文件数不得超过 **20 个**（单文件上限 ≤ 650 行；仅自动排除包声明前带 `// Code generated .* DO NOT EDIT.` 的机器生成文件）。

### 3. 两级默认拒绝依赖门禁与单向边界

- **三端并发依赖检查**：`scripts/ci/check-imports.sh` 对根模块、`pkg/`（直接与传递）、`internal/plugin/host/...`（传递）与桌面普通/`-tags=e2e` 构建全量执行 Darwin/Linux/Windows 三端并发采集，每平台独立校验非空输出、退出码、E2E `automation == 1` 与零 `github.com/evanw/esbuild`。
- **Tier A（精确白名单 + 双向紧致）**：覆盖 `pkg/**`、`plume`、`internal/plugin/{host,launcher}/**`、`internal/infra/**`、`internal/ui/**` 与 `internal/app/state` 根包；必须与三端并集+E2E 实际导入双向紧致一致，拦截未授权边、幽灵包与过期未用边。
- **Tier B（默认拒绝显式规则 + 同域 DAG + 纯契约内置白名单双向紧致）**：未知包与已永久退役的 `plume/internal/app/shell/builtin/...` 直接 FAIL；对 `internal/core/**`、`internal/plugin/{builtin,engine,harness,cli,runtime}/**`、`internal/app/state/*`、`internal/app/{chat,desktop,panel,settings,sidebar,shell}/**` 按显式声明的允许目标域集合默认拒绝其余边，并保留 `settings`/`chat`/`sidebar`/`desktop`/`panel`/`shell` 同域无环 DAG；对 `APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS`（14 个纯契约内置插件包）执行双向紧致集合校验——正向拦截任何未批准 `plume/internal/**` 包直接导入 `pkg/pluginsdk`，反向强制白名单每项实际存在于仓库且直接导入 `pkg/pluginsdk`（零幽灵包、零过期残留，与不导入 `pkg/pluginsdk` 的 `internal/plugin/builtin/documents` 精确区分）。
- 任何包不得反向引用根包 `plume`；除根 `main.go` 外，任何包不得反向引用 `plume/internal/app/shell`。
- **L0/L1 与 `plugin/host` 零 GUI 依赖**：`internal/infra/**`、`internal/core/**`、`internal/plugin/{builtin,host,launcher,cli}/**` 严禁引用 `mygo/ui`、`mygo/markdown`、`mygo/shader`（仅 `infra/locales` 允许 `mygo/i18n`，仅受控 SQLite 白名单允许 `mygo/plugins/sqlite`）。
- **无状态 L0 原语与跨线程有状态宿主分层**：无状态跨平台抓屏与窗口枚举原语归属 L0 `internal/infra/platform/screencap`；面向外部插件的跨线程有状态原生桌面交互宿主服务（热键、采集覆盖窗/贴图窗、导出目录）归属 L3 `internal/app/shell/screenhost`，不得混层。
- **L2 UI 四级单向递增**：`internal/ui/tokens` → `atoms` → `molecules` → `engines` 严禁逆向依赖，且全系零 `*app`、零业务领域包、零 `plugin/host` 与 `pkg/pluginsdk` 依赖（仅 `tokens/codetheme` 允许 `infra/locales`，`engines/pluginsurface` 允许 `pkg/uischema`）。
- **L3 垂直业务域零横向互引**：`internal/app/{panel,settings,desktop,sidebar,chat}/**` 五大业务域彼此禁止横向 `import`（且 `panel/*` 叶子面板包零互引，仅 `panel/frame` 单向组合）；跨大域联动统一经最小显式单轨 `Host` 子契约由 `internal/app/shell/wire*.go` 装配。
- **主壳组合根与 `pluginops/*` 五叶子精确同域 DAG（17 边 + 最小跨域边界）**：`internal/app/shell` 根包仅作为唯一组合根，不得再直接导入 `capext/sshhost`、`core/workspace/gitutil`、`core/agent/prompt` 或 `plugin/runtime/extproviders`。`internal/app/shell/pluginops/` 为纯容器目录（严禁放 `.go` 文件），其下仅允许 5 个零互引叶子包（`capabilities`、`actions`、`collab`、`ssh`、`web`），禁止出现第六叶子或反向引用根包；`scripts/ci/lib/check_imports.py` 精确登记并双向核验全部 **17 条同域 DAG 边**：
  - 根 → `pluginops/{capabilities,actions,collab,ssh,web}`（5 边）；
  - `pluginops/capabilities` → `turnhost`、`turnhost/sessionops`（2 边；且 `capabilities.NewBackend` 严禁依赖 `*state.App` 或任何窗口）；
  - `pluginops/actions` → `pluginui`、`turnhost`、`turnhost/sessionops`（3 边）；
  - `pluginops/collab` → `sessionctl`、`turnctl`、`turnhost`（3 边）；
  - `pluginops/ssh` → `pluginui`（1 边）；
  - `pluginops/web` → `pluginui`、`turnhost`、`turnhost/sessionops`（3 边）。
  五个叶子的跨域导入按 `PLUGINOPS_ALLOWED_TARGET_DOMAINS` 与 `PLUGINOPS_EXACT_CROSS_DOMAIN_ALLOW` 收窄至各自最小集合，三平台生产包并集必须同时校验容器无 Go 文件、恰好 5 叶子且 17 边全量实际消费（零死边）。
- **应用层插件隔离与桌面禁 `esbuild`**：`internal/app/**` 与根包 `plume` 严禁直引 `internal/plugin/host`、`pkg/pluginsdk` 或 `internal/plugin/cli`，外部插件统一经 `internal/plugin/runtime` 装配，CLI 入口链接统一走 L0 `internal/infra/platform/cli_link.go`（`DefaultDataDir`/`EnsureCLILink`）；三端桌面普通与 `-tags=e2e` 构建均严禁包含 `github.com/evanw/esbuild`。
- **E2E 构建隔离**：常规 `GOFLAGS=""` 构建严禁包含 `github.com/egoist/mygo/plugins/automation`，仅 `-tags=e2e` 恰引入一份。

## 检查点

- 新增子目录前核对父目录是否位于 `EXACT_RELAXED_FANOUT_DIRS` 或已达默认 `7/7` 上限（例如 `internal/infra` 已满额，新底座子包须落在已有子域如 `platform/` 或 `storage/` 下）。
- 新增生产文件前核对所在包当前生产 `.go` 文件数是否已达 `20/20`（如 `internal/infra/platform` 现为 `11/20`）；达上限时按清晰子职责拆包。
- 新增跨包 `import` 或新建包后：Tier A 包同步更新 `scripts/ci/lib/check_imports.py` 精确白名单并核对无过期边；Tier B 包确认符合显式目标域规则与同域无环 DAG，且未触碰未知包拦截或桌面禁 `esbuild`。
- 校验命令：`make check-layout`、`bash scripts/ci/check-imports.sh`、`python3 scripts/ci/lib/test_imports.py`、`GOWORK=off go test -trimpath=false -run=TestShellCompositionBoundary ./internal/app/shell`；改动 `pkg/` 时补跑 `make check-sdk`。

## 事实来源

- `scripts/ci/check-package-layout.sh`、`scripts/ci/lib/check_package_layout.py`
- `scripts/ci/check-imports.sh`、`scripts/ci/lib/check_imports.py`、`scripts/ci/lib/test_imports.py`
- `ARCHITECTURE.md`、`docs/adr/0005-atomic-modular-architecture.md`
- 相关 rule：[`code-readability.md`](./code-readability.md)、[`app-concurrency.md`](./app-concurrency.md)、[`../domain/plugin-system.md`](../domain/plugin-system.md)
