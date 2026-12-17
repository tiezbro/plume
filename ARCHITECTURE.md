# Plume 架构（MyGo 原生原子化架构）

Plume 现已全面切换为基于 Go 与 [MyGo](https://github.com/egoist/mygo) 的原生 GPU 渲染桌面架构并成为 `main` 默认基线：整个应用是单进程原生 Go 程序，无 Electron 或内嵌浏览器（原 Electron 实现保留在历史提交 `1f220b04`，如需追溯可执行 `git show 1f220b04:ARCHITECTURE.md`）。

全仓原子化分层架构与硬红线决策见 [docs/adr/0005-atomic-modular-architecture.md](docs/adr/0005-atomic-modular-architecture.md)，原生 UI/UX 五层原子封装与七大渲染子系统规范见 [docs/features/ui-ux-design-system.md](docs/features/ui-ux-design-system.md)，后端运行时内核、L0 统一持久化数据底座与纯血 MyGo 1.0 零双轨架构规范见 [docs/features/backend-data-and-pure-mygo10-architecture.md](docs/features/backend-data-and-pure-mygo10-architecture.md)，插件 v2 架构、Node/Go 双轨、双层 UI 与纯标准库契约子模块边界见 [docs/adr/0002-native-plugin-boundary.md](docs/adr/0002-native-plugin-boundary.md)、[docs/adr/0006-plugin-v2-architecture.md](docs/adr/0006-plugin-v2-architecture.md)、[docs/plugins/v2.md](docs/plugins/v2.md) 与 [docs/features/plugins-and-market.md](docs/features/plugins-and-market.md)。

## 架构关键决策

| 维度 | 旧 Electron 实现 | 现行 MyGo 原生架构 |
| --- | --- | --- |
| 进程模型 | 渲染、Agent、主进程三进程经 `@plume/rpc` 通信 | 单进程主体：Agent 主循环、后台任务、协作调度与文件/网络 I/O 均在 goroutine 执行，结果与审批经 `Window.Update` 回到主线程；外部第三方插件以独立子进程经宿主不可变 staging 与受控启动器运行 |
| 插件体系 | JS 插件同时侵入 Agent 与 React 渲染进程 | 纯契约同构双层分离：① **14** 个内置协作/工程/运维/效率插件后端全部归口 `internal/plugin/builtin/**`（零 `plume/internal/...` 依赖，消费 `pkg/pluginsdk` 经 `InMemoryTransport` 运行，彻底移除内嵌 `embed.FS` HTML 资产与通用 `host_native` 渲染器；`internal/plugin/builtin/documents` 保留为纯后端工具库；双会话分屏舞台与原生界面指令底座分别内建于 `desktop/stage` 与 `core/agent`）；复杂与专属原生界面归口 `internal/app/state/extensions/views/` 下 **13** 个原生视图叶子包，经主壳静态登记 **27** 个 `(PluginID, Slot, SlotID)` 原生视图绑定（含 `V15b` `plume.pull-requests/page_sidebar/pull-requests-sidebar` 与 `subagent-delivery` `plume.subagents/agent_delivery/subagent-delivery`），与保留声明式轻槽位（`session_mark`、`delete_note`、`environment_section`、`native_settings` 等，走 `pkg/uischema` + `pluginsurface`）按单槽单所有者排他协作；② `internal/plugin/runtime` 是全仓唯一的插件目录、热启停、设置 KV 与类型化生命周期（`PublishLifecycle`）事实源，`internal/app/shell/pluginui` 维护静态 `(PluginID, Slot, SlotID)` 绑定与 `ValidateBuiltinViewBindings` 双向核验、统一 `MountSeq`/`InstanceGeneration` 挂载表、宿主单次手势登记表及按版本与来源预编译的不可变槽位快照，`internal/app/state/extensions/plugins` 收敛为纯值 DTO 包；③ 外部插件采用纯标准库契约子模块 `pkg/` + `internal/plugin/host/` + `internal/plugin/launcher/`（不可变 staging 校验、注入类环境变量净化、单 PGID / Job Object 进程树回收）+ 零 GUI 外部执行引擎编排层 `internal/plugin/engine/` |
| 数据目录 | `~/.plume` | 独立 `~/.plume-mygo`（支持 `PLUME_MYGO_HOME` 覆盖），隔离 SQLite 会话库、0600 偏好队列、加密 Vault 密钥库、插件目录与 5MiB 轮转日志 |
| 模型配置 | 单独表单或 Magpie 插件 | 统一多服务商管理（Anthropic / OpenAI / Gemini / ChatGPT OAuth / 自定义端点）+ Magpie 双向网关编辑 + 共享 `modelpicker` 选择器 |
| 动效与滚动 | `motion.css` 与浏览器滚动 | 主题/动效统一经 `internal/ui/tokens/motion` 与 `internal/ui/tokens/theme` 门面封装（CI 强制防裸调）；全站滚动统一走 `internal/ui/atoms/layout.NativeScroll` 与 `AttachNativeListPhysics`（原生滚动物理 + 独立统一 Overlay 滚动块） |

## 目录全景（双模块共 231 个生产包：根 `plume` + 224 个 `internal/` 原子包 + 6 个 `pkg/` 契约包）

> 硬性工程红线：根目录仅 2 个 `.go` 文件；`internal/` 仅 5 个顶层大域；代码目录默认直接子目录扇出 **≤ 7**（仅精确非递归集合 `EXACT_RELAXED_FANOUT_DIRS` 放宽宽度：`internal/plugin/builtin` 及其 4 个显式分组目录、`internal/app/desktop`、`internal/app/panel`、`internal/app/settings/dialog`）；历史 `internal/app/shell/builtin` 已永久退役并由 CI 拦截回潮；全仓任意 Go 包手写生产 `.go` 文件数 **≤ 20**（零豁免）；所有手写生产 `.go` 文件 **≤ 650 行**（零压行 AST 违规）。

| 位置 | 层级 | 包数 | 职责与核心子包 |
| :--- | :---: | :---: | :--- |
| `main.go`、`automation_e2e.go` | L3 入口 | 1 | 极薄根目录入口（≤ 30 行，仅调 `shell.Run()`）与唯一 `-tags=e2e` 自动化构建桩；`resources/icon.png` 仅留安装包图标源 |
| `pkg/{pluginapi,uischema,pluginsdk,internal/*}` | L0 契约 | 6 | 独立纯标准库 Go 契约子模块（`module github.com/wJiaaa/plume/pkg`，`go 1.22.0`，含 `pluginapi`、`uischema`、`pluginsdk/{.,plugintest}`、`internal/{manifestcheck,strictjson}`，零第三方依赖与 cgo） |
| `internal/infra/` | L0 底座 | 16 | 零业务、零 GUI 基础设施原子层：`assets/`、`doctext/`、`locales/`、`netguard/`、`platform/{.,ota/{.,otagen},screencap}`（`platform` 11/20 生产文件，含下沉的 `cli_link.go` 使桌面主程序零 `esbuild`；`screencap` 为无状态 L0 原生抓屏与窗口枚举原语）、`redact/`、`storage/{actor,applog,atomicfile,jsonstore,prefs,sqlitedb,vault}` |
| `internal/core/` | L1 领域 | 48 | 零 GUI 核心业务领域层：`llm/{.,catalog,transfer,anthropic,openai,ops,images}`（7）、`providers/{.,magpie}`（2）、`workspace/{.,approval,filechanges,gitutil/{.,worktree},project/{.,scripts},resources,sandbox,scratch}`（10，含工作区脏路径追踪器 `WorkspaceDirtyTracker`）、`session/`（1，Schema v6 关系投影 + RO 无锁并发读）、`agent/{.,compaction,delivery,guard,prompt,workflow,tools/{.,ext,runtime},runtime/{bgjobs,diagnostics,hooks,lsp/{.,transport},mcp/{.,content,oauth,store,transport},wakeups,websearch}}`（21，根包内聚原生界面 `ui_help` 工具与 `NativeUIDiagnostics` 诊断钩子）、`commands/{.,market,memory,skills,symbols}`（5）、`skinstudio/{.,background}`（2） |
| `internal/plugin/` | L1/L3 插件 | 36 | 内置与外部原生插件微内核：`builtin/*`（15：14 个零内部依赖纯契约内置插件 + `documents` 纯后端工具库，全部零 GUI）、`engine/`（1，零 GUI 无头外部执行引擎编排与 4 动作同步屏障）、`host/*`（7，纯标准库 + 契约包）、`launcher/`（1，不可变 staging 启动、环境净化与进程树回收）、`runtime/*`（9，全仓唯一插件目录/启停/设置 KV/类型化生命周期事实源，含热重载与单轨受控启动器注入）、`harness/`（1）、`cli/{.,plume-plugin}`（2） |
| `internal/ui/` | L2 UI | 33 | 四级原子设计原生 UI 体系（零 `*app`、零业务依赖）：`tokens/{theme,motion,icons,codetheme}`（4）→ `atoms/{action,display,edgefade,feedback,layout/{.,viewport},mascot,primitive}`（8）→ `molecules/{agentplan/{.,status},codeview,diffstream,docgrid,form,overlay/{.,lightbox},table}`（9）→ `engines/{annotate,backdrop/{.,liquidglass},thinking,pluginsurface,richinput,nativeui,markdown/{.,diagram,tail,syntax,spans}}`（12；其中 `pluginsurface` 提供零 `pluginapi` 依赖的最终态 `pluginsurface.View`、`SurfaceID` 精确文档身份、6 元组草稿隔离与 5 参 `ActionCallback`，物理移除整页 `rich_diff_view`/`rich_gallery_view`） |
| `internal/app/state/` | L3 状态内核 | 24 | 共享状态内核与动作契约：`state`（主线程 `App` 零锁 + `Runtime` 并发隔离，建立 `App` → `WindowScope` → 持久 `PaneScope`/`ChatPane` 三级非重叠生命周期与每窗口/每窗格独立细粒度信号，持有强类型 `SplitStage` 与 `NativeUIDiags`；`App.Panels` 与 `state/panel_views.go` 已物理退场，零面板活资源句柄）、`anim`、`diagnostics`、`environment`、`extensions/{.,plugins}`（`plugins` 收敛为纯值 DTO 包）、`extensions/views/` 下 **13 个内置原生视图叶子包**（`collab/{review,sessions,sidechat,spawnsession,subagents}`、`vcs/{worktree,pullrequests}`、`ops/{image,ssh,usage}`、`web/{browser,preview}`、`scheduled`，目录根不建 Go 包，零互引、零互斥锁、零核心域/存储/网络/IO 直连，由 `scripts/ci/check_builtin_views.py` 机械强制，承接全部 **27** 个静态原生绑定）、`kit/{.,modelpicker,pane}`、`prefs`（`SavedPanelTab.RestoreBlob`/`SavedPanelState.ActiveKey` 单轨持久化与 `LoadPreferences` 边界一次性历史归一化）、`workflow`（轻量身份契约 `PanelOwnerKey`/`PanelTabRef` 与叶子生命周期接口 `LeafPanel`） |
| `internal/app/panel/` | L3 右侧面板 | 9 | `frame.Controller`（主线程零锁，纳入并发 AST 守护）唯一掌管面板布局、页签生命周期、拖拽松手单点落盘与契约面板 `MountSeq` 重挂；6 个零互引原生叶子面板包（`terminal`、`files`、`preview`、`git`、`plan`、`skinstudio`）各自按 `TabRef.ID` 自治持有活资源并统一实现 `LeafPanel`（`Restore`/`Snapshot`/`SetVisible`/`Dispose`）；`frame/{.,diagnostics,startpane}` 单向组合 5 个页签叶子，`skinstudio` 由 `shell` 经 `LeafPanel` 注入 |
| `internal/app/settings/` | L3 设置中心 | 14 | `providers`、`appearance`、`storage`、`commands` → `catalog` → `models` → `dialog/{.,defaultmodels,hooks,memory,personalization,plugins,scripts,searchindex}` |
| `internal/app/desktop/` | L3 桌面宿主 | 10 | `annotate`、`bridge/{.,web}`、`media`、`onboarding`、`overlays/{.,environment}`、`stage`（内建双会话分屏舞台与顶行渲染）、`updater`、`windows`（独立会话副窗与纯身份化 `PanelPopoutWindow`，仅持 `WindowID`、`PanelTabRef` 与 OS 窗口句柄，经窄回调与 `frame.Controller` 协同 `Detach`/`Dock`/`MountSeq` 跨窗移交） |
| `internal/app/sidebar/` | L3 侧栏与市场 | 6 | `sessions` → `projects` → `rail/{.,meters}` + `extensions/{.,market}` |
| `internal/app/chat/` | L3 对话引擎 | 8 | 无环 DAG：`filelink`、`modelmenu` → `markdown` → `tools` → `running` → `composer` → `transcript/{.,cards}` |
| `internal/app/shell/` | L3 应用主壳 | 15 | 唯一全仓组合根与宿主分层：`shell` 根包收敛为 12 个生产文件（仅保留启动/退出、构造/注入、主窗组合、`wire_builtin_views.go` 唯一 27 项内置原生视图静态注册与全局 LIFO 生命周期）；`pluginops/` 容器目录（无 Go 文件）下设 5 个零互引、零互斥锁的插件宿主叶子包（`capabilities` 纯后端/桌面/Steward 与单次提交 `Bind`、`actions` 动作路由/命令提及缓存/PR/图库/用量导出、`collab` 角色策略/父子协作/任务投影/`Scheduled` 定时调度、`ssh` 租约与复用 `pluginui.Manager` 的终端挂载、`web` `deskweb.Service`/单顶栏浏览器控制器/预览/元素检视轮询）；`appearancehost`（外观与壁纸缓存）；`pluginui/{.,nativeslots}`（静态 `(PluginID, Slot, SlotID)` 绑定与 `ValidateBuiltinViewBindings` 双向核验、统一 `MountSeq`/`InstanceGeneration` 挂载表、宿主单次手势登记表、不可变槽位快照、受管终端 PTY 读泵与外置隔离 HTML WebView 宿主，私有 `RWMutex` 锁外调 WebView/RPC）；`screenhost`（跨线程有状态原生采屏与热键服务）；`sessionctl`（会话导航/草稿/归档恢复/删除收尾/工作树异步）；`turnctl`（消息受理/队列/轮次/编辑器直调与 Diff 评论统一投递）；`turnhost/{.,marketops,sessionops}`（Agent 运行环境/工作目录准备与写库/媒体解析/只读面板快照） |
| `scripts/ci/`、`.github/workflows/` | 工程治理 | — | 并发静态红线（含 Darwin/Linux/Windows 三端并发采集与 Tier A/B 两级默认拒绝依赖门禁 `check-imports.sh`、内置原生视图清旧与直接导入隔离门禁 `check_builtin_views.py`、以及共用 `lib/run_ast_checker.sh` 构建的 `check-code-readability.sh` R1–R5、`check-ui-composition.sh` U1–U7 与 `check-backend-contracts.sh` B1–B7 零豁免 AST 门禁）、`shell` 多进程分片、`race-changed.sh` 定向竞态与仓库外 SDK 反例 |

## 严格单向无环依赖边界（由 `scripts/ci/check-imports.sh` 机械强制）

```text
L3 入口与主壳装配：
plume (main.go + automation_e2e.go)
  └──→ internal/app/shell (唯一组合根，12 生产文件，严禁直引 plugin/host 或 pkg/pluginsdk)
        ├──→ internal/app/shell/pluginops/{capabilities,actions,collab,ssh,web}
        │         (5 个零互引、零互斥锁宿主叶子，容器目录无 Go 文件；17 条同域 DAG 边单向指向 pluginui/sessionctl/turnctl/turnhost{,/sessionops}，严禁反向引用根包)
        ├──→ internal/app/shell/{appearancehost,pluginui/{.,nativeslots},screenhost,sessionctl,turnctl,turnhost/{.,marketops,sessionops}}
        ├──→ internal/app/{panel,settings,desktop,sidebar,chat}/*
        │         (五大垂直业务域彼此零横向 import，生产结构体零 state.App 持有，仅消费窄子状态与 *WindowScope/*PaneScope；跨域回调由 shell/wire*.go 装配到各域 Host)
        ├──→ internal/app/state/{.,anim,diagnostics,environment,extensions/{.,plugins,views/*},kit/*,prefs,workflow}
        │         (extensions/views/* 含 13 个内置原生视图叶子包，零互引、零互斥锁、仅直引 MyGo/ui/locales/P:pluginapi 与纯计算标准库，由 check_builtin_views.py 强制隔离)
        ├──→ internal/plugin/{engine,runtime} ──→ internal/plugin/{host/*,launcher} ──→ P/{pluginapi,uischema}
        │         └──→ internal/ui/engines/pluginsurface ──→ L2 atoms/molecules/tokens, P/uischema
        ├──→ L2 UI 四级原子体系 (33 包，零 *app、零业务依赖，严格 tokens < atoms < molecules < engines)：
        │         tokens/{theme,motion,icons,codetheme}
        │         atoms/{action,display,edgefade,feedback,layout/{.,viewport},mascot,primitive}
        │         molecules/{agentplan/{.,status},codeview,diffstream,docgrid,form,overlay/{.,lightbox},table}
        │         engines/{annotate,backdrop/{.,liquidglass},thinking,pluginsurface,richinput,nativeui,markdown/{.,diagram,tail,syntax,spans}}
        ├──→ L1 核心领域与内置插件内核 (全部零 GUI 依赖)：
        │         core/{llm/*,providers/*,workspace/*,session,agent/*,commands/*,skinstudio/*}
        │         plugin/builtin/{collab/*,documents,ops/*,scheduled,vcs/*,web/*}
        └──→ L0 基础设施与契约底座 (零业务、零 GUI)：
                  infra/{assets,doctext,locales,netguard,platform/*,redact,storage/{actor,applog,atomicfile,jsonstore,prefs,sqlitedb,vault}}
                  P (github.com/wJiaaa/plume/pkg: pluginapi, uischema, pluginsdk/*, internal/* — 6 包纯标准库零 cgo)
```

- **两级默认拒绝依赖门禁与三端校验**（`scripts/ci/check-imports.sh` 在 Darwin/Linux/Windows 三端并发采集根模块、`pkg/`、`internal/plugin/host/...` 与普通/`-tags=e2e` 桌面构建）：
  - **Tier A（精确白名单 + 双向紧致）**：覆盖 `pkg/**`、`plume`、`internal/plugin/{host,launcher}/**`、`internal/infra/**`、`internal/ui/**` 与 `internal/app/state` 根包，拦截未授权边、幽灵包与过期未用边。
  - **Tier B（默认拒绝显式规则 + 同域 DAG）**：未知包与已永久退役的 `internal/app/shell/builtin/...` 直接拒绝；对 `core/**`、`plugin/{builtin,engine,harness,cli,runtime}/**`、`app/state/*`、`app/{chat,desktop,panel,settings,sidebar,shell}/**` 按显式允许目标域集合默认拒绝其余边，保留 `settings`/`chat`/`sidebar`/`desktop`/`panel`/`shell` 同域无环 DAG，并对 `APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS`（14 个纯契约内置插件包）执行双向紧致集合校验。
- 任何包不得反向引用根 `plume`；除根 `main.go` 外，任何包不得反向引用 `internal/app/shell`；应用层严禁直引 `internal/plugin/host` 或 `pkg/pluginsdk`。
- **桌面端零 `esbuild`**：`DefaultDataDir` 与 `EnsureCLILink` 已下沉至 L0 `internal/infra/platform/cli_link.go`，三端普通与 `-tags=e2e` 桌面构建严禁直接或传递引入 `github.com/evanw/esbuild`。
- `internal/infra/**`、`internal/core/**`、`internal/plugin/builtin/**`、`internal/plugin/engine/**`、`internal/plugin/host/**`、`internal/plugin/launcher/**`、`internal/plugin/cli/**` 严禁依赖 `mygo/ui`、`mygo/markdown`、`mygo/shader`（仅白名单 SQLite 包允许 `mygo/plugins/sqlite`、`infra/locales` 允许 `mygo/i18n`）。
- `internal/ui/**` 严格单向递增（`tokens → atoms → molecules → engines`），与 `internal/plugin/host` 和 `pkg/pluginsdk` 编译期隔离。

## 主窗口状态归属

| 状态 | 写入边界 | 约束 |
| :--- | :--- | :--- |
| 活跃会话 | 导航或分屏先绑定窗格，`App.CommitActiveSession` 再同步 `CurrentID` 和 `Runtime.CurrentSessionID()` | ID 变化才通知插件。点击、拖放、提交可切焦，后台定向写入不切焦。 |
| 输入草稿 | `sessionctl.ApplyComposerDraft` 将空 ID 解析为活跃会话；`App.UpdateSessionDraft` 统一提交快照、同步窗口并通知。切换前 `SavePaneDraft`，重新绑定后 `RestorePaneDraft` | `DraftTarget` 区分会话和项目空白页，异步附件沿用发起时的目标。读取与追加优先主窗可见窗格，其次独立窗、已保存快照。附件和引文不共享切片。`/clear` 只清理来源会话。 |
| 面板 | `panel/frame.Controller` 唯一掌管面板布局、生命周期（`ActivateScope`/`AdoptDraft`/`Open`/`Select`/`Close`/`Detach`/`Dock`/`DeleteSession`/`ReconcileCatalog`）与拖拽松手单点落盘；六大零互引原生叶子面板按 `TabRef.ID` 自治持有活资源并统一实现 `LeafPanel`；`desktop/windows` 的 `PanelPopoutWindow` 纯身份化，仅持 `WindowID`、`PanelTabRef` 与 OS 窗口句柄 | 运行期活句柄与持久化 `SavedPanelTab.RestoreBlob`/`ActiveKey` 彻底分离（`LoadPreferences` 读取边界一次性归一化历史扁平字段与 `ActiveIdx`）；`state.App.Panels` 与 `state/panel_views.go` 已物理退场；切换会话或隐藏经 `SetVisible(false)` 暂停轮询与媒体而不销毁后台终端，弹出/回停靠保持同一 `TabRef{ID, Key}` 并对跨窗契约面板递增 `MountSeq`，`*frame.Controller` 纳入 AST 并发所有权守护。 |
| 删除 | 侧栏和设置页保留各自的写库时序，经 `shell/sessionctl` 统一清理 | 关闭独立窗和处理分屏事件后再释放草稿，归档不取消运行中的轮次。 |
| 插件宿主与资源 | 组合根 `shell` 在发布内置目录前校验整批清单与视图，通过 `wirePluginRuntimeV2` 单次接线。具体运行态与资源分别由 `pluginops/{capabilities,actions,collab,ssh,web}`、`appearancehost`、`pluginui`、`screenhost` 各自唯一持有 | 重复调用 `wirePluginRuntimeV2` 先幂等摘除旧接线再注册新接线；启动或绑定中途失败按 LIFO 逆序回滚（`rollbackPluginUIManager`、`capabilities.Bind` 清理栈）；由 `newApp` 绑定唯一关停入口，依次关闭插件运行时、解除接线、关闭 UI 挂载管理器和设备宿主，重复关闭幂等。 |
| 设置 | `App.OpenSettings` / `CloseSettings` 管理浮层互斥和信号，`settings/dialog` 管理分组生命周期 | 命令、插件详情和项目脚本入口仍由对应分组初始化。 |
| 窗口与窗格浮层 | `App` 经 `MainWindow` / `EnsureWindow` / `DisposeWindow` 对称管理三类窗口（主窗 `main`、独立面板副窗、独立会话副窗）的 `WindowScope`，窗格经 `EnsurePane` / `DisposePane` 绑定持久 `PaneScope`/`ChatPane` | 窗口级 `CmdK`/`Confirms`/`Lightbox`/`EnvCard` 与窗格级 `ModelMenu`/补全/思考/权限/上下文弹层零重叠、各持独立细粒度信号；五大业务域生产结构体禁持具名/匿名 `state.App`，`*WindowScope`/`*PaneScope` 纳入 AST 并发所有权守护。 |

## 核心能力全景

- **多窗格与多窗口工作台**：侧栏导航与合体圆角卡片（侧栏、对话主区、双会话分屏、右侧多标签面板、双层插件 UI 槽位），窄窗口自动切换侧栏抽屉与上下堆叠面板；按 `App` → `WindowScope` → 持久 `PaneScope`/`ChatPane` 三级非重叠生命周期隔离主窗、独立会话副窗与独立面板副窗的浮层与响应式信号，独立会话窗复用主窗 `BuildChatPaneFor` / `BuildComposerFor` 与独立 `TranscriptViewport`，双分屏隔离焦点、模型菜单、补全与思考/权限/上下文弹层。
- **Agent 主循环与内置插件生态**：支持 200 步自愈、首轮 Prompt 冻结、步骤边界 Steer 插话、分档 90% 自动/手动上下文压缩、轨迹与请求体去重落库、7 类 `scheme://` 统一只读资源路由、Git/Worktree 全套防 RCE 隔离、文档预览远程图抗 SSRF、内建双会话分屏舞台与原生界面指令底座（`desktop/stage` + `core/agent`），以及 14 个可热启停内置插件（协作 `subagents`/`side-chat`/`spawn-session`/`sessions`/`review`/`scheduled` + 工程运维与体验 `worktree`/`pull-requests`/`browser`/`preview`/`ssh`/`usage`/`session-status-cards`/`image`；全局截屏等扩展已迁出至独立插件市场 `plume-plugins`）。
- **扩展生态与发布更新**：插件市场、Skills、MCP（含 OAuth 取消与世代防竞态、`.mcp.json` 变量槽）、Hooks 审批、长期记忆自动整理、LSP 与符号索引；目录热重载、v2 协议、Node/Go 双轨、单轨受控启动器、Ed25519 验签与 Steward 代管及 `plume-plugin` CLI；独立更新弹窗支持断点暂停/继续、多语更新日志与签名发布。
- **数据目录**：`~/.plume-mygo`（可用 `PLUME_MYGO_HOME` 覆盖），不读写旧 Electron 版的 `~/.plume`。

## 验证体系

- **L1 日常开发（5–15s）**：`make check-fast`（并行静态门禁 + 全仓 1 次 `mygo vet .` + 冒烟 + 改动子包增量单测）与 `make race-changed`（改动子包定向 `-race`）。
- **L2 跨大域 / 共享底座（10–30s）**：`make check-fast` + `make test` + `make race-changed`（改 `pkg/` 或 `internal/plugin/` 时补 `make check-sdk`）。
- **L3 合并 / 推送前（25–40s）**：`make check`（阶段 1 全静态门禁并发 + 阶段 2 双模块全量单测、`shell` 多进程分片并发与 Windows 一次性交叉编译）+ `make merge-parity`；大重构补全仓 `make race`、`make snapshots` 与 `GOFLAGS="" make build`。
