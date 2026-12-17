# Plume 主壳职责收敛与宿主拆分技术实施方案

<a id="retained-at-repo-root"></a>

## 重构目标与验收条件

以下三项必须同时达成。每条业务链按第 3 节实施，按第 4 节取证，按第 5 节核销。

1. **主壳收敛为唯一组合根。** `internal/app/shell` 根包只负责启动与退出、构造与注入、主窗组合、静态注册和全局生命周期。业务规则由对应控制器或宿主决定。仅调整某项业务规则时，应能在责任模块完成修改和单测，根包装配只随依赖契约变化。
2. **彻底清旧、零兼容壳。** 本次重构无需兼容被替换的历史代码、旧表和旧接口。一次切换全部生产调用方、测试与夹具，物理删除旧实现、入口、字段及失效依赖。严禁双轨转发或过渡适配壳。全仓追踪到最终执行点，每项行为只有一个实现，每份可变状态只有一个写入方。清旧范围与数据归属按第 3.6 节和 F、K、I、D、S 清单核对。
3. **克制与高内聚架构。** 从第一性原理出发，先确定谁作业务决定、谁写状态、谁取得并释放资源，再确定包和接口。按职责和变化原因组织代码，优先复用现有实现与数据类型。控制器编排用例，宿主管理资源，组合根通过构造注入连接两者。新增抽象必须对应当前调用方的实际需要，能直接调用就直接调用。验收时以独立测试、实际依赖和错误处理证明边界。

**使用约定**　这是长期保留的实施依据。正文给出最终行为和依赖，文末清单给出逐符号归属及验收证据。执行者从仓库根运行命令，逐项核销。实施完成后保留本文件、核销结果和脱敏证据索引。下文的主壳源码以 `internal/app/shell/` 为基准。`settings/providers`、`desktop/media` 等应用域路径以 `internal/app/` 为基准。

## 1. 最终结构与不可违反的边界

### 1.1 责任划分

| 责任模块 | 持有的状态和唯一决策 | 对外入口或交付结果 |
| --- | --- | --- |
| `shell` | 主窗、应用实例、各域 Host、顶层服务句柄、应用级取消与反注册 | `Run`、`newApp`、`wireHosts`、`bootstrapBuiltinPlugins`、`wirePluginRuntimeV2`、主窗口渲染和关闭 |
| `sessionctl` | 目标会话、窗格与草稿、归档恢复、删除收尾、工作树异步操作 | `Controller` 的导航、`ApplyComposerDraft`、`CleanupDeletedSessions`、`HandleWorktreeArchive`、`OnWorktreeCWDChanged` |
| `turnctl` | 消息受理、队列、轮次、编辑器提交、发送时权限和同步屏障 | `Controller.SendDiffCommentsToSession`、`SendToSession`、`SendMessageToViewWithDelivery`、`StartTurn` |
| `turnhost` | Agent 运行环境、审批、工具回调、子代理页签、面板上下文值类型 | 已有 `Host`、任务及审批入口，输出只读面板快照 |
| `turnhost/sessionops` | 会话数据操作、工作目录准备与写库、媒体解析 | `PrepareTurnWorkspace`、`PersistTurnWorkspaceCWD`、`PluginMediaStore` |
| `pluginui` | 视图挂载表、原生与 HTML 事件、手势、槽位、受管终端与 PTY 读泵 | `Manager`、`ExternalUIAdapter`，每个实例和资源各有唯一所有者 |
| `screenhost`、`appearancehost` | 分别管理桌面采集、快捷键和导出授权，以及主题、背景和外观状态 | 复用 `screenhost.Service` 和 `appearancehost.Host` |
| `pluginops/capabilities` | 后端能力集合、桌面能力注入、模型、Git、文件预览、代管与审批 | `NewBackend`、`Bind`、`ResolveFilePreviewPath`，对接 `capext.Deps` 和 `pluginruntime.HostServices` |
| `pluginops/actions` | HostAction、外部命令与提及、菜单投影、页面路由、PR 与图片动作 | `New`、`Host.Handle`、`Host.Publish`、`Host.OpenURL`、`Commands` |
| `pluginops/collab` | 子会话、角色工具策略、模型选择、父子队列协调、协作订阅和定时任务宿主 | `New`、`Host`、`RolePolicyStore`、`Scheduled`，接入已有协作中心及调度器 |
| `pluginops/ssh` | SSH 原生终端挂载代际、主题和字体、助手窗格及本地选择操作 | `New`、`Host.NativeDeps`、`Host.BuildTerminal`、`Host.Close` |
| `pluginops/web` | 浏览器、预览、标签页、检查任务、跨窗移交与回收 | `New`、`Host` 实现 `capext.WebHost`，提供 `SyncSurfaceMount`、`SnapshotBrowserPanelContext`、`Close` |

`pluginops/` 是第七个直接子目录，只作目录容器。五个叶子包各有内聚实现，不设置统一管理器。新构造函数只接收真实使用的依赖，返回所在包的具体宿主指针。构造期必须取得资源的入口同时返回 `error`，失败时逆序释放已取得的资源。纯值依赖直接构造。服务通过业务入口或已有 Host 函数字段协作。每个实例绑定自身依赖，禁止全局注册表、包级可变宿主和对根包 `*app` 的引用。

### 1.2 精确依赖图

下表只列新增的 Shell 同域有向边，包名均相对 `internal/app/shell`。在 [依赖门禁](scripts/ci/lib/check_imports.py) 的 `TIER_B_SAME_DOMAIN_DAG["app/shell"]` 登记这 17 条边。每条边须有实际直接导入和正例。跨域目标仍受现有 Tier A/B 约束。

| 来源 | 允许新增的直接目标 | 使用原因 |
| --- | --- | --- |
| 根包 | `pluginops/capabilities`、`pluginops/actions`、`pluginops/collab`、`pluginops/ssh`、`pluginops/web` | 构造实例、静态绑定、按序关闭 |
| `pluginops/capabilities` | `turnhost`、`turnhost/sessionops` | 审批与运行目录、插件媒体存储 |
| `pluginops/actions` | `pluginui`、`turnhost`、`turnhost/sessionops` | 槽位归属、已安装插件元数据、媒体授权 |
| `pluginops/collab` | `sessionctl`、`turnctl`、`turnhost` | 会话挂载、父子消息投递、子窗格与任务页签 |
| `pluginops/ssh` | `pluginui` | 受管终端和中继生命周期 |
| `pluginops/web` | `pluginui`、`turnhost`、`turnhost/sessionops` | 挂载身份、面板快照与计划模式、媒体存储 |

- 五个叶子包两两隔离。控制器、既有宿主、五大业务域及 `state` 禁止反向导入这些新包。`sessionctl` 只向下使用 `turnhost/sessionops`，需要执行发轮、运行时清理时绑定现有方法值。`turnctl` 可使用 `sessionctl`。禁止给同域 DAG 增加通配符、跨域例外或回添豁免。
- 由根包绑定文件预览解析、面板操作、发消息、任务跳转、目录授权等具体操作。回调参数只传目标 ID、当前请求所需的值和取消上下文。需要同步结果的操作返回结果和错误。提供者负责校验、执行和错误语义，装配点只绑定方法或完成必要的签名转换。
- `internal/plugin/runtime` 继续唯一管理插件目录、启停、实例代际、KV 和生命周期发布。`capext/sshhost` 管理 SSH 连接，`desktop/bridge/web` 管理网页驱动，`panel/frame.Controller` 管理标签和布局。公共 SDK、插件协议、数据库结构及权限范围维持现行契约。
- 单包手写生产文件最多 20 个，单文件最多 650 行，默认目录直接子目录最多 7 个。保留已有更严格门禁。新包具备中文包注释，导出接口注明调用线程、失败语义与资源所有者。UI 文案沿用 `internal/infra/locales`。

### 1.3 状态、并发与依赖注入

1. `app` 保存 `*actions.Host`、`*collab.Host`、`*ssh.Host`、`*web.Host` 及已存在的应用级句柄。能力绑定由 `capabilities.Bind` 返回幂等反注册函数。检查任务表、定时任务追踪、命令缓存、可见卡片、终端挂载状态分别归所属宿主。相同状态只有一个可写副本。
2. 主线程读取 `state.App`、`SessionView`、窗口和窗格。后台只使用启动前捕获的值、`state.Runtime` 及线程安全服务。后台任务绑定 `LifeCtx` 或所属实例的短生命周期，慢操作经 `Runtime.Spawn` 执行。结果用 `Dispatch`、`PostUI` 或所属 `ui.Context.Post` 提交，必须同步查询时使用有界 `CallUI` 并检查是否成功。
3. 以请求实际拥有的会话、窗格、任务、实例代际和 `MountSeq` 校验回调。目标已删除、换代、卸载或失去归属时释放刚取得的资源，丢弃迟到结果。主线程不等后台持锁回调，锁外调用窗口、RPC、通知和销毁函数。
4. `newApp` 先装配控制器与稳定的 Host，再创建插件运行时和挂载表。依赖 `extUI`、插件目录或设备的槽位在实例就绪后绑定到现有 Host，初始化前使用该槽位的原有空态。运行时重新绑定时解除旧订阅，再绑定新实例，避免方法值捕获空指针或已关闭对象。已被业务域引用的 Host 地址保持稳定。
5. 切换会话先绑定目标窗格，再通过 `CommitActiveSession` 同步主线程和后台快照。定向草稿更新不切换焦点，同一会话 ID 不重复发变更通知。后台识别会话使用捕获的目标或 `Runtime.CurrentSessionID()`。

## 2. 从现有入口到最终责任模块

表中每行覆盖一个源文件。全文件退出的路径在末尾 F 清单逐项核销。各符号的目标归属见 S 清单。相同入口的正常路径、失败路径、取消路径与清理函数一起迁移。每次迁移同时切换生产调用、测试夹具和断言，再物理删除原实现。

| 源文件 | 最终归属与调用方 | 核验入口 |
| --- | --- | --- |
| `app.go` | `newApp` 组合控制器与宿主。状态观察移至 capabilities，轮询表移至 web，任务追踪移至 collab，模型工厂归 providers | `TestWiringCompleteOnNewApp`、`TestSessionStatusObservationWaitingLifecycleAndInitialSnapshot` |
| `run.go` | 保留进程、窗口、协议和资源顺序。Git 和文件预览解析归 capabilities，由 actions 请求 | `TestHostActionOpenPanelFilePreviewAndPathGuard` |
| `view.go` | 保留主窗组合。面板元数据分别从 web 和 turnhost 获取，窗口从 appearancehost 取主题 | `TestActiveSessionFollowsSplitFocus`、`TestT1MultiWindowRootScopeAndToastHandoffIntegration` |
| `stage_view.go` | 保留舞台布局，角色策略和任务跳转归 collab，可见卡片与撤挂归 actions | `TestPlan10ScenarioCSubagentsLocalAndProviderNativeCapsuleAndDetailJump` |
| `runtime_ui.go` | 保留遮挡、焦点、应用事件分发。URL 与页面归 actions，会话转换归 sessionctl，外观归 appearancehost | `TestLayeredModalOcclusionForPluginUI`、`TestPublishTurnFinishedNotifiesSidebarDomain` |
| `shortcuts.go` | 保留主窗工具栏和快捷键注册。命令、提及、元数据归 actions，投递使用 turnctl 的实际受理结果 | `TestCollabM3M4SlashCommandsBtwAndReviewEndToEnd` |
| `wire.go` | 保留 Host 接线、窗口与浮层工厂。计划、定时任务、模型与子代理决策回归责任模块 | `TestWiringCompleteOnNewApp` |
| `wire_domains.go` | 保留设置、面板、侧栏 Host 构造。会话收尾归 sessionctl，投递归 turnctl，插件路由归 actions | `TestGitPanelDiffCommentsRouteMainWindowAndPopoutWithoutWorktreeCoupling` |
| `wire_desktop_chat.go` | 保留聊天 Host 构造和全局通知接线。任务投影归 collab，队列变更归 turnctl | `TestPlan10ScenarioBSideChatQuotePanelAndDispatchToParentQueue` |
| `plugin_runtime_wire.go` | 保留启动注册与最终接线。后端能力归 capabilities，动作归 actions，消息投递归 turnctl | `TestWirePluginBackendRuntimeWithoutStateApp`、`TestBuiltinViewBindings` |
| `plugin_slots_wire.go` | 保留各域槽位组装。使用 ExternalUIAdapter 方法，目录与通知投影归 actions，侧聊页签归 collab | `TestPluginV2AllEightUISlotsWiringAndSecurityGuards` |
| `collab_wire.go` | 协作中心及邀约归 collab，后端服务、审批与使用量归 capabilities | `TestCollabM2ApprovalBubblingClaimAndReleaseHeadless` |
| `plugin_capext_ops.go` | 后端与桌面能力归 capabilities，草稿动作归 actions，网页效果归 web | `TestBuildCapextDepsInjectsSanitizedAuditLog` |
| `wire_collab_subsessions.go` | 子会话能力、队列、策略和模型选择归 collab，静态注册回组合根 | `TestPlan10ScenarioASpawnSessionApproveWorktreeAndReportBack` |
| `wire_collab_worktree.go` | 工作树归 sessionctl 与 sessionops，定时任务归 collab.Scheduled，静态注册回组合根 | `TestPlan09WorktreeLifecyclePermissionDiffCommentsAndPluginDisabled` |
| `wire_device_ssh.go` | SSH 页面依赖及终端挂载归 ssh，持久终端实例和读泵归 pluginui | `TestSSHCustomSidebarFullShellE2EAndVisual` |
| `wire_device_surfaces.go` | PR、图片、图库、导出动作归 actions，媒体文件解析归 sessionops，删除订阅归 web | `TestPlan08ImageGenerateToolCardGalleryLightboxLineageAndAttachAuth` |
| `wire_device_web.go` | 网页宿主与视口归 web，通用发布分派归 actions，注册归组合根 | `TestWebPublishStaleGenerationAndMountSeqRejected` |
| `capext_web_browser.go` | 浏览器能力、网页控制和轮询归 web.Host | `TestWebInspectPollerExitsOnTabCloseAndInstanceStop` |
| `capext_web_preview.go` | 预览、会话池、媒体与状态回写归 web.Host | `TestWebSurfacesHeadlessEndToEnd` |
| `turnhost/browser_host_lifecycle.go` | 浏览器资源生命周期、草稿会话移交、快照采集归 web | `TestAdoptDraftMigratesPanelEvenWhenSwitchedAway` |
| `turnhost/browser_inline_tabs.go` | 页签状态、标题、通知合批和图标归 web | `TestOnPageTitleUpdatedNarrowsSignalsAndDeduplicates` |
| `turnhost/browser_startpage_host.go` | 起始页依赖、轮询身份校验及替换归 web | `TestWebInspectPollerExitsOnTabCloseAndInstanceStop` |
| `turnhost/browser_viewport_stack.go` | 视口栈、局部快照及会话池页面选择归 web | `TestWebSurfacesPoolCapsAnd120fpsChatScrollBudget` |

## 3. 按调用链实施

每个编号代表一次完整的责任切换。先在目标包固定可观察行为，切换所有调用点及测试后删除源声明。涉及互相依赖的构造与释放在同一变更内完成。任何一步完成时只允许一个生产实现。导入规则与首次使用它的代码一起落地。

### 3.1 Diff 评论与定向消息

**入口**　Git 面板的 `SendDiffCommentsToAgent` 和 Worktree 视图的 `ApplyDiffComments` 汇入 `turnctl.Controller.SendDiffCommentsToSession(sessionID, text string) error`。Git 面板负责格式化与评论计数，弹出窗发起时由窗口回调先聚焦主窗。Worktree 入口沿用必填目标校验，空内容、未知目标返回原错误。Git 入口的空会话 ID 在发起时解析为活动目标，空白页以项目草稿身份定位。

1. 用 `SnapshotSessionDraft` 读取已保存、可见窗格或独立会话窗的目标草稿。空白页检查文本、附件和引用。目标已有内容时用 `sessionctl.ApplyComposerDraft` 追加一次并保留原附件、引用与焦点。
2. 目标为空且需要打开会话时，先执行 `OpenSession`，再核对恢复后的目标身份与草稿。恢复出内容就追加。目标仍在加载或未成为可提交窗格时，把评论写入原目标草稿。禁止跨会话投递。
3. 空框投递在 `turnctl.Controller` 内直接调用 `t.SubmitComposer`。输入框的 `SubmitComposer` 字段供 UI 发起提交，绑定同一方法。沿用展开、撤销守卫、队列及 `setText` 清稿语义。异步完成须核对来源窗格、会话和草稿快照。同步与异步路径只在实际受理后清稿并提示一次，拒绝时保留输入。空目标、附件未就绪、会话切换和关闭窗口各有回归用例。
4. 插件的结构化消息入口使用 `turnctl.Controller.SendToSession(sessionID, text string, deliver commands.Delivery) (string, error)`。沿用模型、忙碌态、撤销锁、空白页创建与投递模式校验，以 `SendMessageToViewWithDelivery` 已有的 `bool` 为受理依据。拒绝时返回错误，受理后按现有规则生成轮次标识。清除通过消息数、队列长度或时间差推断成功的代码。
5. 父队列转交由 `turnctl` 在主线程以父会话 ID 和队列项 ID 独占受理。并发操作收到进行中错误。优先取当前视图中的原项，缺失时经 `DBWriter` 排在此前写入之后查询 SQLite，回主线程复核来源视图身份、加载状态与 `QueueOpGen`。核对父子归属、归档、模型和忙碌状态，保留附件与文件引用。目标拒收时保留来源，受理后撤下内存项和插话，再按原消息条件删库。等待可取消，已提交的清理继续执行。清理失败返回 `ErrTransferSourceCleanupFailed`，同一进程内只允许向原目标子会话发起的重试补清来源，禁止重发。补清前核对 ID、创建时间、文本、展示文本、附件和文件引用，保留复用 ID 的新消息与已受理待补存项。

### 3.2 会话、Worktree 与持久化

**入口**　侧栏和设置页继续共用 `SetSessionArchived`。保留现有入口的写库时机和失败回滚。将 `OnSessionArchivedOrDeleted` 的业务顺序交给 `sessionctl.Controller`。根包只注入窗口、舞台、运行时、屏障和插件通知回调。单次状态转换由同一控制器收尾，父子级联按会话去重。

| 操作 | 唯一执行链 | 失败和重入条件 |
| --- | --- | --- |
| 打开 | 绑定窗格、提交活动会话、恢复草稿、按现有 TTL 刷新工作树 | 重复打开不重复通知。后台定向写入不改变焦点 |
| 归档 | 保存草稿，保留活动轮次，关闭关联窗口和分屏，发布一次归档事件。后台调用 `DetachOnArchive`，用有效的活跃会话集执行 `AutoClean` | 工作树含未提交修改时保留目录。会话集查询失败时停止清理并报告，禁止用空集代替失败 |
| 取消归档 | 发送 `archived=false` 观察载荷，`HandleWorktreeArchive` 准备工作目录、按结果落库、提交 UI 更新 | 恢复事件不得再触发归档清理。恢复失败保留真实结果和错误，过期结果不得覆盖更新的归档决定 |
| 删除 | 先探测风险并完成确认，按原入口时序删除。`CleanupDeletedSessions` 释放视图、审批、任务绑定、窗口、草稿、屏障与运行资源。有效删除再触发工作树、调度和网页清理 | 取消确认保持资源。删除失败不得广播已删除。已完成的 `settled` 子会话跳过重复运行时清理 |
| 首轮与续聊 | `turnctl` 捕获会话和项目快照，后台准备工作目录，应用实际目录后重新计算项目权限，再启动 Agent | 初始化失败或取消阻断本轮。已有工作树的恢复、风险提示与续聊独立于插件启停 |

**工作目录提交契约**

- 唯一 `wt.Coordinator` 在启动时恢复持久状态，由 `sessionctl` 管理会话事件，`turnctl` 复用同一实例。宿主继续提供 `capext.NewCoordinatorWorktreeOps`。主线程忙碌态查询超时按忙碌处理。删除风险由协调器实时探测，其他插件删除说明按来源去重。
- `turnhost/sessionops` 复用 `wt.TurnWorkspaceRequest` 和 `wt.TurnWorkspaceResult`。两处目录准备、项目选择和落库统一为 `PrepareTurnWorkspace(ctx context.Context, coord *wt.Coordinator, store *session.Store, req wt.TurnWorkspaceRequest) (wt.TurnWorkspaceResult, *session.Summary, error)`。无目录变化时摘要为空。`PersistTurnWorkspaceCWD` 负责实际写入并返回写入错误，禁止把失败压缩为单个布尔值。
- 新建、恢复或回落产生有效新目录时，优先使用请求项目，其次采用工作树记录的项目。按现有 `MoveToProject`、`SetCWD` 语义提交；仅目录更新成功时使用库返回的真实项目。已生效的文件系统变化须完成对应写库收尾，沿用脱离本轮取消的提交上下文。独立保留准备错误和持久化错误，目录准备失败不能被一次成功写库掩盖。
- 工作树操作与会话库不共享事务。落库失败时保留已建立的工作树记录，禁止伪造摘要或盲删目录。按会话串行处理冲突操作，重试先从协调器与会话库重读，复用已有目录。回到 UI 后检查目标仍存在、归档意图仍有效，使用 `ReplaceSessionSummary` 更新已提交摘要，刷新真实目录和仓库根。仅活动会话触发当前工作区切换。
- `sessionctl` 沿用归档变更代际、会话 ID 和运行期上下文。工作树收回、探测、恢复及删除均有取消和超时出口。快速连续归档、恢复、删除后，内存、会话库、协调器和目录状态以最后一次有效操作为准。

### 3.3 协作、角色策略与定时任务

- `collab.New` 接收已有的会话与轮次控制器、运行时、任务账本及子窗格依赖。`Host` 负责邀约、会话归属、模型匹配、侧聊和子代理事件。父会话投递调用 `turnctl`，定向草稿调用 `sessionctl`。任务与标签绑定继续使用 `turnhost.SubagentTabBinder`，跟踪绑定的父会话和任务 ID。
- 每套运行时只构造一个 `RolePolicyStore`，同时供子会话创建、工具过滤与提示词 Hook 使用。组合根先将插件目录绑定到 Agent 注册表，`collab.Host.AttachRuntime` 组合内核已有过滤器与插件过滤器，最后统一安装角色策略。验收直接读取装配完成后的 `Agent.SessionToolFilter()`。保留基础过滤器、完整名与短名、拒绝优先、只读语义、专属会话 Owner 校验和工具例外。归属无法确认时拒绝专属操作。创建失败、删除及解除运行时绑定清理策略。按现有注册表生命周期管理同名 Hook，重复装配只生效一次。解除订阅时清空当前实例的策略并恢复对应的先前过滤器。
- `collab.Scheduled` 持有调度器句柄、启用态和运行会话索引，复用 `capext.ScheduledTaskScheduler` 的规则、存储及单次执行约束。启动、启停、轮次开始结束与会话删除各由一个入口处理。状态批量查询复用 `sessionctl.InspectScheduledSessions`，运行中、子任务、后台工作和待审批均计入忙碌态。
- 子会话和定时任务统一使用组合根注入的 `turns.StartTurn`。定时任务先解析绑定引擎、项目及模型，再创建记录、登记原因和运行引用，回主线程由 `sessionctl.StartScheduledSessionOnUI` 调用该方法。绑定引擎缺失立即报错。拒启或取消只回收本次新建的记录、视图、列表项和任务引用，清理失败单独报告。成功发轮后不得因迟到取消而删除该会话。
- 首轮结果只写回匹配任务。手动续聊不得覆盖定时结果。打开对应会话只标记匹配的未读失败。热停用时阻止新调度并等待现有调度循环停止。角色提示、任务错误、通知和待审批均走已有 UI 信号与文案。

### 3.4 插件能力、命令与动作

**能力装配**　`capabilities.NewBackend(BackendDeps)` 构造一次后端。依赖限于 `*state.Runtime`、插件运行时、会话库、数据目录与 Provider 注册表。后端持有后台任务、唤醒、媒体、Git、资源、使用量、变更和会话查询的真实实现，可独立于主窗启动。只有桌面操作才取得 UI 依赖。

1. `capabilities.Bind` 接收后端和本次运行环境已经构造好的能力集合，绑定扩展能力、宿主服务、动态 MCP、注册表和存储删除订阅，返回幂等清理函数。外部引擎监听按每次订阅的独立身份从注册表移除，并拦截已入队的旧回调。通过真实引擎绑定错误验证逆序回收。每次运行时绑定只提交一次完整的 `BindExtendedCapabilities` 和 `BindHostServices`。桌面能力直接使用构造好的后端实例和现有接口方法集，消除逐次重建与同签名转发。后端独立运行时，依赖窗口的请求返回明确的不可用错误。
2. `capabilities.Desktop` 在受控 UI 调度中读取待审批和活动会话，执行真实的会话操作。`Steward` 核对插件、目标会话、请求 ID、权限与允许的决定集合。必须人工确认的审批保留人工边界。重复答复、撤回、跨会话、无调度器和上下文取消均不得产生成功响应。
3. `actions.Host.Handle(ctx, pluginID, act)` 负责现有 HostAction 契约校验与路由。先校验动作及调用者，再核对目标所属插件、槽位、当前启用状态与手势。标题、角标、未读等沿用线程安全元数据入口，避免同步 UI RPC 相互等待。窗口操作经主线程。打开插件面板和侧栏页都校验完整归属，禁止跨插件目标。
4. `actions.Commands` 持有命令与提及缓存、请求代际和目录失效逻辑，统一斜杠、美元命令、CmdK 与提及入口。目录变化使命令与提及缓存失效。命令执行前固定 `state.DraftTarget` 和插件身份，返回时复核运行时、执行者、启停代际、实例代际和目标会话。仅允许内置执行者请求自动提交。空白页在同一项目仍处于活动态时可自动提交，切换项目或会话后改为追加到原项目草稿。其余提示追加到原目标，保留已有输入、附件、引文和焦点。页面与面板跳转受所有权约束。
5. `actions` 负责 PR 项目匹配、临时工作区、交接、图库编辑、附件、定位、复制、保存、揭示与用量导出。`ResolveFilePreviewPath` 按原会话工作区、授权附加目录和临时区解析路径，校验字符、父目录段、符号链接及真实落点。媒体使用 `ValidateAuthorizedMediaRef` 与 `PluginMediaStore`，读前核身份、读时限长。取消选择、无权限、路径失效和写入失败均不得返回成功或丢失原草稿。
6. `actions.Host.Publish` 验证真实实例代际后交给 `pluginui.Manager` 的原生和 HTML 分发。网页事件再校验能力、目标与挂载身份，调用根包注入的 web 方法值。保留已有允许的未挂载控制事件集合。关闭标签分别通知对应的子代理、浏览器和通用外置视图清理入口。

**跨包注入表**　下列操作复用已有函数签名或协议类型。每行左侧持有调用点，根包在构造时连接右侧的方法值。叶子只看到该操作需要的参数和结果。

| 调用方 | 注入来源 | 完成条件 |
| --- | --- | --- |
| actions 的文件预览 | `capabilities.ResolveFilePreviewPath` 与现有面板预览入口 | 先解析真实路径并授权，随后打开面板 |
| actions 的目录选择 | `screenhost.Service.AllowExportDir` 与 SSH 服务的 `AuthorizeLocalDir` | 只对操作所属插件和用户选中目录生效 |
| actions 的投递、草稿与协作面板 | `turnctl.Controller.SendToSession`、`sessionctl.Controller.ApplyDraftToTarget`、collab 的面板操作 | 使用实际执行插件身份和发起会话，失败向原请求回报 |
| actions 的网页发布 | web 的浏览器表面处理入口 | 传递已核验的实例代际、表面、挂载序号、事件和内容 |
| capabilities 的桌面能力 | 根包构造的 `capext.Deps` 各操作字段、真实服务和 UI 回调 | Backend 只持有后台依赖，Desktop 覆盖需要 UI 的操作，状态与服务实例各一份 |
| collab 的父队列 | 同一运行时的 `capext.SessionOps` 及 turnctl 的队列方法 | 先准备 SessionOps，再建协作操作集，最后统一 Bind；避免循环构造 |
| ssh 与 web 的会话操作 | 已绑定的会话导航、只读查询、消息投递和主线程调度方法 | 服务关闭后拒绝新任务，调用方取得可区分的取消与失败结果 |

### 3.5 SSH、浏览器和预览

| 生命周期节点 | 责任与后置条件 |
| --- | --- |
| SSH 挂载 | `ssh.Host` 只在视图可见且连接有效时发起挂载。复用 `pluginui.Manager` 中按插件和连接标识保存的终端。异步返回核对挂载代际、实例与可见性。重复到达、构造失败或视图已卸载时释放本次取得的附件与管道 |
| SSH 重挂与断开 | 页面卸载清理页面订阅、助手窗格与迟到回调，存活连接继续由 Manager 持有。断开、撤销租约或关闭宿主时停止读泵、解绑并释放终端。重挂保留输出、字体与主题状态。助手使用所属会话，终端尾部走已有脱敏入口 |
| 网页初始化 | `web.New` 绑定现有 `deskweb.Service`、浏览器控制器、Manager、运行时与会话存储，统一持有检查任务表。注册协议早于首次导航。现有浏览器驱动测试入口随实现迁至 web |
| 浏览器操作 | 真实会话与代理映射到既有工作区会话池。打开、导航、标签、视口、截图与操作均校验租约、站点授权和会话归属。拒绝或取消时目标无请求，审批只对所授权的范围生效。用户固定和主动收起状态按会话池隔离 |
| 草稿与发轮 | `web.Host.AdoptDraftPanel` 先交接面板，再迁移会话池和页签映射。`SnapshotBrowserPanelContext` 直接返回 `[]turnhost.BrowserPanelTabSnapshot`，停用时返回空。turnctl 直接消费该值类型并保留 URL 脱敏，不再逐字段复制同型快照 |
| 检查与跨窗口 | `pluginui.Manager` 唯一分配 `MountSeq`。每次检查绑定会话、实例代际、表面与序号。新任务替换旧任务时按身份取消，旧任务收尾不能删除新项。弹出或回嵌沿用标签身份并更新挂载，关闭标签、删除会话、停用、换代或退出均释放对应资源 |
| 预览 | 预览卡片、面板与弹窗共享同一快照身份。保存参数、重置、发送与剪贴板写入均核对目标、只读及计划模式。落盘错误不得伪造成功，过期视图不得写回新会话。关闭后页面、监听器和任务归零 |

### 3.6 注册、数据导入与关停

**注册与装配**　`bootstrapBuiltinPlugins` 先完成设置导入，再由 `initPluginUIManager` 通过 `wire_builtin_views.go` 登记 27 个 `(PluginID, Slot, SlotID)` 与真实渲染函数。`RegisterBuiltinContractPlugins` 收集 14 份内置清单，提交前将现有内置目录和待登记清单一并交给 `ValidateBuiltinViewBindings` 双向核验，覆盖停用项。重复键、缺键、错误来源及重复生产者使校验失败。外部插件不得取得同名内置视图。`Host.RegisterInProcessPlugin` 先校验整批清单，锁外读取启停偏好，提交锁内复核 ID 冲突。整批成功后统一发布并同步一次，冲突时保留原实例和目录。登记成功后才取得 SSH、WebView 和采屏服务。

**一次性数据导入**　`state/prefs` 负责偏好读取，`capabilities` 只在启动或插件首次激活时接入历史数据。`capabilities.LoadStartupSeeds` 读取三个可选源文件，缺失可跳过，其他读取错误返回启动入口。`capabilities.ImportStartupPluginSettings` 经 `Runtime.ImportLegacyPluginSettings` 统一导入插件偏好，插件首次激活时使用已有解析器。范围包括会话状态卡、Review、Spawn Session、Side Chat 的偏好、Side Chat 的 `bindings.json` 和 `marks.json` 及图库的 `image-gallery/index.json`。已有 KV 优先。全部待导入偏好确认落库后方可消费缓存并保存偏好。部分失败保留待导入数据，重试不得覆盖期间用户已修改的 KV。保留用户数据源文件。运行期只读写当前插件存储，禁止回读、双写或调用已退役接口。

**会话数据库**　采用现行 [Schema](internal/core/session/schema.go)。会话删除由存储层级联 `records`、`queue`、`media_refs`、`drafts`、`native_ui_states`，再由 `drafts` 级联 `draft_chunks`。保留 `spend` 账本，保留仍被其他会话引用的媒体。归档只变更状态。外键与实际行数分别验收。数据库版本、表、列和索引变更数均为 0。

**启动与关停**　根包先声明异步 UI 调度模式，再接入可能回调 UI 的服务。装配错误沿启动入口显示。关闭失败实例并解绑 UI、动作与设备，停止插件调度，跳过该实例的启动和目录监听，保留主窗与普通对话入口。目录刷新、模型重建、外观同步、挂载重算与通知合批各有一个负责模块。退出按 `Runtime.Close` 的顺序停止 UI 回流、唤醒等待方、取消后台上下文并收敛轮次。`newApp` 统一绑定 `ShutdownPlugins`。先关闭插件运行时以完成租约撤销，再解除接线并关闭 UI 管理器，最后关闭设备宿主与调度器。撤销订阅和关闭均可重复调用。写队列完成排空后最后关闭 SQLite。关闭期间不得重新创建宿主。

## 4. 测试、机器门禁与真实浏览器验收

### 4.1 执行纪律

以下命令用于实施代码后的验收。从仓库根执行，每条命令单独检查退出码。每个检查记录基线提交、变更范围、命令、实际执行的用例、失败原因和脱敏证据位置。每次修复后重跑原失败场景。基线已有失败单独记录，目标场景仍须通过。所有手工 Go 命令显式设置 `GOWORK=off`，`go test` 必带 `-trimpath=false`。

- 实施前锁定工作区当前版本，保存受影响包与关键用例的测试基线。清单里的源符号按“包、接收者、名称”定位。工作区若新增职责，先补齐其调用方、归属和同级验收项。保留并行工作中的外观、协议和 UI 变更。
- 每条调用链一次切换。先检索所有读写方、方法值、结构体字面量、运行期注册、反注册、测试与夹具。原私有单测随实现迁往目标包，跨域行为测试继续经过真实组合根。保留原断言强度和失败路径；禁止测试专用生产入口、空断言、跳过和降低阈值。
- 新逻辑在最窄目标包验证。使用临时 Git 工作区、临时 SQLite、隔离插件存储、可控时钟与已有伪服务。并发用通道、明确屏障和有界等待。UI 测试推进虚拟时钟，要求 `Untracked()`、`StaticEffects()` 均为空。清单中标为“新增”的场景可并入现有用例，每项独立断言。

### 4.2 自动化验证命令

**单元与集成**　每次执行刚修改的目标包。五个叶子包落地后运行下面的组合，根包使用已有多进程分片。用例筛选时核对实际名称和通过数，零匹配、跳过目标或只完成编译均不得核销。

```bash
GOWORK=off go test -trimpath=false -count=1 ./internal/app/shell/pluginops/... ./internal/app/shell/sessionctl ./internal/app/shell/turnctl ./internal/app/shell/turnhost/... ./internal/app/shell/pluginui ./internal/app/shell/screenhost ./internal/app/shell/appearancehost
GOWORK=off go test -trimpath=false -count=1 ./internal/app/panel/git ./internal/app/sidebar/sessions ./internal/app/state ./internal/app/state/prefs ./internal/core/session ./internal/core/workspace/gitutil/worktree
GOWORK=off go test -trimpath=false -count=1 ./internal/plugin/runtime ./internal/plugin/runtime/capimpl ./internal/plugin/runtime/capext ./internal/plugin/runtime/capext/sshhost ./internal/plugin/builtin/ops/image ./internal/plugin/builtin/collab/sidechat ./internal/app/desktop/bridge/web
GOWORK=off go test -trimpath=false -count=1 ./internal/app/desktop/bridge ./internal/plugin/host ./internal/plugin/runtime/extproviders
GOWORK=off make check-sdk
GOWORK=off make test-shell
```

**架构与竞态**　在 [导入反例测试](scripts/ci/lib/test_imports.py) 中覆盖新增边、叶子互引、反向引用、未登记边、已退役目录和跨层导入。复用三平台生产包并集，断言 pluginops 下只有五个叶子包、容器无 Go 文件、每条新增边都实际使用。原有门禁与反例一并通过。Shell 根包默认会被增量竞态脚本排除，必须显式纳入，核对日志中的真实包列表。

```bash
GOWORK=off make check-fast
GOWORK=off PLUME_RACE_INCLUDE_SHELL=1 make race-changed
GOWORK=off bash scripts/ci/check-package-layout.sh
GOWORK=off bash scripts/ci/check-imports.sh
GOWORK=off python3 scripts/ci/lib/test_imports.py
GOWORK=off bash scripts/ci/check-app-concurrency.sh
GOWORK=off python3 scripts/ci/check_builtin_views.py
```

遇到已提交变更导致增量范围为空时，按真实变更包显式执行 `GOWORK=off go test -trimpath=false -race -count=3` 并在命令末附上对应包路径。预期无竞态、死锁、超时、重复注册与残留挂载。最终合入或推送前按仓库规则集中执行一次 `GOWORK=off make check` 和 `GOWORK=off make merge-parity`，核对被删除及迁移的测试、默认偏好和并行工作差异。

### 4.3 旧位置清零检查

以下命令直接读取文末 F 和 S 清单。检查对象是生产源码，覆盖物理路径、顶层函数、具名接收者方法、类型、常量和变量。按原包扫描全部生产文件，移动到同包其他文件仍会报错。扫描只核验原位置，目标行为另以单测和集成测试证明。检查表不依赖复选框状态。

```bash
GOWORK=off python3 - <<'PY'
from pathlib import Path
import re
import subprocess

root = Path('internal/app/shell')
doc = Path('Plume主壳职责收敛与宿主拆分技术实施方案.md').read_text(encoding='utf-8')
files = re.findall(r'^- \[[ xX]\] F\d+ `([^`]+)`', doc, re.M)
old = re.findall(r'^- \[[ xX]\] S\d+ `([^`]+)`', doc, re.M)
if len(files) != 13 or len(set(files)) != 13 or len(old) != 549 or len(set(old)) != 549:
    raise SystemExit('清单缺项或重复')
errors = [str(root / path) for path in files if (root / path).exists() or (root / path).is_symlink()]
for package, folder in [('shell', root), ('turnhost', root / 'turnhost')]:
    sources = [p for p in folder.glob('*.go') if not p.name.endswith('_test.go')]
    if not sources:
        raise SystemExit(f'缺少生产包 {package}')
    for path in sources:
        code = subprocess.check_output(['gofmt', str(path)], text=True)
        group = False
        for line in code.splitlines():
            if line in ('type (', 'const (', 'var ('):
                group = True
                continue
            if line == ')':
                group = False
            fn = re.match(r'^func (?:\((?:\w+ )?\*?(\w+)\) )?(\w+)', line)
            decl = re.match(r'^\t(\w+)\s+' if group else r'^(?:type|const|var) (\w+)', line)
            if fn:
                name = '.'.join(x for x in fn.groups() if x)
            elif decl:
                name = decl[1]
            else:
                continue
            if package + '.' + name in old:
                errors.append(f'{path} {package}.{name}')
if errors:
    raise SystemExit('旧位置残留\n' + '\n'.join(errors))
print('旧路径和原包声明残留均为 0')
PY
```

对字段和依赖再做结构校验。使用标准库 `go/parser`、`go/ast` 在根包回归测试 `TestShellCompositionBoundary` 中检查 D 清单列出的原结构体字段及 I 清单的原包导入。按导入路径判断，覆盖别名和嵌入字段。在导入自测中捕获根包回引，在 AST 测试中检查导出的旧实现别名。代码评审核对新叶子是否复制了全量应用对象，核对装配闭包是否混入业务判断、授权或资源循环。以同包换文件、反向导入和清单漏项作为失败反例，在隔离夹具中验证。

### 4.4 真实浏览器、预览和原生界面

使用 [内置视图验收脚本](scripts/e2e/builtin_views.py) 与 [后台驱动](scripts/e2e/bg_driver.py)。在支持 MyGo 原生 WebView 的 macOS 环境执行。由脚本编译当前工作区的临时 `-tags=e2e` 二进制，使用隔离数据目录、本机测试服务和隐藏窗口。只使用进程内自动化及窗口自身的真实帧采集。禁止接管前台鼠标、焦点和系统屏幕截图。

```bash
PLUME_UI_EVIDENCE="$(mktemp -d -t plume-shell-e2e)"
GOWORK=off PLUME_E2E_HIDDEN=1 python3 scripts/e2e/builtin_views.py --suite all --out "${PLUME_UI_EVIDENCE:?}"
```

命令必须退出 0。每次新建证据目录，保留 `report.json`、`server_audit.json`、`summary.md` 和报告引用的 PNG。只在仓库外保存原始证据。检查 `suite=all`、`hidden=true`、`boot_probe.visible=false`、总结果与以下四套结果均为 `PASS`。

| 套件 | 必须观察到的结果 |
| --- | --- |
| `views` | `total_entries=expected_entries=passed=27`、`failed=0`。逐 ID 核对插件、槽位、槽位 ID，正反例均通过。非网页业务视图 `non_web_webview_zero=true` |
| `matrix` | 明暗、宽窄、减弱动效、语言、键盘与草稿五项通过。报告中的 `T07_M_manual_ime_signoff` 按真实状态记录，自动化只证明预编辑单测和后台键盘检查 |
| `browser` | 六项步骤均通过。A 来源页面和 `/api/loaded` 有真实请求；导航、标签、收藏、缩放、视口、检查和弹窗回写生效。拒绝 B 时 `/restricted` 命中 0，随后明确批准才有请求，越界 `/forbidden` 全程 0。副窗隐藏、回嵌后销毁，关闭后 WebView 为 0 |
| `preview` | 三项步骤均通过。真实页面注册 `window.plume.tweak`，修改后 DOM 与状态改变，重置恢复初值。发送到测试模型且聊天库有对应记录。弹出与回嵌隔离，返回原生页面时 WebView 为 0 |

按步骤核对 `passed`、`details`、前后帧和审计事件的时间顺序。隐藏窗口的可访问性树可能缺少网页节点，载入以真实 HTTP 请求和页面回报共同证明。仅首帧探活、仅无头测试、报告缺步骤、空审计日志、进程提前退出或复用旧证据均判未通过。失败后保留失败证据，修复并在全新目录重跑完整套件。

<a id="signoff-summary"></a>

### 4.5 核销汇总与回归证据

重构基线为 `5658a62b25fbc9f1e37ce810f9e171d00774d5c7`。清单共 **856 项，853 项已核销，J046、G012、G013 待核销**。仓库外证据目录为 `plume-shell-fix.tiKVzH4obU`，以下文件名相对该目录。各项按顶层测试计数，分组之间存在重复用例。

| 核对对象 | 结果与复查入口 |
| --- | --- |
| 根包与依赖 | 根包由 20 个生产文件、12,944 行收敛至 12 个文件、4,507 行。五个 `pluginops` 叶子共 44 个生产文件，单文件上限 650 行。`pluginui` 20 个生产文件。后续按业务调整需要改动的根包文件数跟踪职责回流。 |
| 清旧与机器门禁 | 第 4.3 节检查 13 个旧文件和 549 个旧声明，原位置残留均为 0。`fast8.log` 中 `make check-fast` 通过，布局检查 230 个原子包，导入核对 231 个双模块生产包、20 项自测，应用并发门禁 111 项自测，内置视图 14 份清单、27 项绑定、33 项自测。`sdk5.log` 中 `make check-sdk` 离线冷构建及 12 项反例通过。 |
| 五个审查反例 | `before.log` 和 `pr8.log` 分别记录修复前、修复后各三轮。策略实际生效、转交唯一受理、空白页命令回填、监听移除和注册失败回滚由 15 次失败变为 15 次通过。仓库内的长期回归入口见下表。 |
| 单元与集成 | `suite8.log` 实跑 103 项全部通过，含 Shell 根包 48 项和 `TestBuiltinViewRoundTrip/W01_SQLiteV6Cascade` 的删除前后外键检查。`mp8.log` 覆盖 29 个包，858 项通过。`TestRealSkinStudioNativeBinIntegration` 因外置换肤工坊二进制和清单未配置而跳过。`web7.log` 的标题通知及检视轮询共 24 次通过。 |
| 定向竞态 | `rt7.log` 记录 81 项三轮 243 次通过，含根包 48 项。`core8.log` 的 11 个包三轮通过 885 次，显式启用 `PLUME_MEASURE_SCHEDULED=1` 后 `schedperf.log` 补测三轮通过。定时任务与装配相关回归 `r8.log` 三轮 78 次通过。 |
| 隐藏窗口 | `e2e8/report.json`、`e2e8/server_audit.json`、`e2e8/summary.md` 同次运行通过。`hidden=true`，主窗探针不可见，视图 27/27、矩阵 5/5、浏览器 6/6、预览 3/3。核对 47 条审计事件、77 张 PNG 的有效性、大小与报告记录的 SHA-256 前 16 位。拒绝期间受限请求为 0，授权后有请求，越界请求全程为 0。浏览器和预览退出时 WebView 均为 0。人工输入法签核为 `PENDING_MANUAL_SIGN_OFF`。 |

| 对应清单 | 必须复查的回归断言 |
| --- | --- |
| A003 | `TestConcurrentTransferConsumesQueueItemOnce` 的两个请求在首次派发前都已进入 UI 队列，最后只有一次发轮。`TestA003TransferCollabQueueItemValidationAttachmentsAndCleanupRetry` 覆盖写盘失败、纯数据库来源与同 ID 不同附件的替换。 |
| A008、A019 | `TestCompositionRootDoubleWireAndCloseIdempotent` 直接读取第二次接线后的内核过滤器，旧解绑对新接线无影响，最终解绑恢复基础策略。 |
| A011 | `TestChangedHubUnsubscribeOnlyOwnRegistration` 确认同一回调的两个订阅可独立删除。`TestBindSingleCommitIdempotentUnbindAndMidwayRollback` 从引擎绑定失败路径验证订阅和能力回收。 |
| A014 | `TestCommandsAutoSubmitOriginGuard_A014` 覆盖外部来源、空白页切会话、切项目及停用后的迟到结果。 |
| A020 | `TestInProcessRegistrationBatchAtomic` 覆盖批内重复、已有 ID 冲突、重试成功与只通知一次。`TestCompositionRootMidInitFailureLIFORollback` 核对原目录、设备服务、管理器和错误。 |

**待核销项**

- J046 的原换肤工坊用例已随外观迁移移除。`appearancehost` 单测通过，原集成场景仍缺对应验收。
- G012 的 `shard7.log` 记录 `make test-shell` 退出 2。`TestPhase3CSteeredQueueClearedOnStopAndTurnEndNoDuplicateSend` 与 `TestLongReplyChunkVirtualizationAndStreamingPromotion` 所在分片达到 5 分钟超时，`TestComposerBusyDeliverySteerVsFollowUpAndCmdEnter` 报出「第 1 轮未启动」。三个用例均已在上述基线单独复现。
- G013 的 `race5.log` 记录显式纳入 Shell 根包的 `make race-changed` 退出 2。根模块 46 个改动包中 45 个通过，根包出现同一首轮启动失败并在长回复用例达到 10 分钟超时。日志中无 `WARNING: DATA RACE`。合入与推送阶段的全量门禁另行执行。

## 5. 原子级可核销清单

每项对应一条可复查结论。勾选时在行末追加证据索引，格式为 `｜证据：相对路径或报告名#用例或步骤`，同一报告可被多项引用。删除项同时要求目标行为通过和旧位置清零。未执行、失败、跳过、证据不完整均保留空框。顺序按第 3 节的责任链推进，清单按核验对象排列。

### 5.1 必须物理删除的旧文件

以 `internal/app/shell/` 为基准。F 项通过条件为路径和同名软链接均不存在，仓库引用改为新位置，原有测试随行为保全。

- [x] F001 `capext_web_browser.go` 已删除。｜证据：wave4/gates_r2/zero_residue.log#F001
- [x] F002 `capext_web_preview.go` 已删除。｜证据：wave4/gates_r2/zero_residue.log#F002
- [x] F003 `collab_wire.go` 已删除。｜证据：wave4/gates_r2/zero_residue.log#F003
- [x] F004 `plugin_capext_ops.go` 已删除。｜证据：wave4/gates_r2/zero_residue.log#F004
- [x] F005 `wire_collab_subsessions.go` 已删除。｜证据：wave4/gates_r2/zero_residue.log#F005
- [x] F006 `wire_collab_worktree.go` 已删除。｜证据：wave4/gates_r2/zero_residue.log#F006
- [x] F007 `wire_device_ssh.go` 已删除。｜证据：wave4/gates_r2/zero_residue.log#F007
- [x] F008 `wire_device_surfaces.go` 已删除。｜证据：wave4/gates_r2/zero_residue.log#F008
- [x] F009 `wire_device_web.go` 已删除。｜证据：wave4/gates_r2/zero_residue.log#F009
- [x] F010 `turnhost/browser_host_lifecycle.go` 已删除。｜证据：wave4/gates_r2/zero_residue.log#F010
- [x] F011 `turnhost/browser_inline_tabs.go` 已删除。｜证据：wave4/gates_r2/zero_residue.log#F011
- [x] F012 `turnhost/browser_startpage_host.go` 已删除。｜证据：wave4/gates_r2/zero_residue.log#F012
- [x] F013 `turnhost/browser_viewport_stack.go` 已删除。｜证据：wave4/gates_r2/zero_residue.log#F013

### 5.2 旧表、存储字段与数据一致性

- [x] K001 旧数据库表物理删除集合为空，确认本次 DDL 与删表操作均为 0。｜证据：wave4/gates/checklist_audit.txt#K001-zero-ddl
- [x] K002 旧持久化列和索引删除集合为空，核对 Schema 版本。｜证据：wave4/gates_r2/shell_targeted_race.log#TestBuiltinViewRoundTrip/W01_SQLiteV6Cascade
- [x] K003 `PRAGMA foreign_key_check` 在临时会话库删除前后均返回 0 行。｜证据：wave4/gates_r2/shell_targeted_race.log#TestBuiltinViewRoundTrip/W01_SQLiteV6Cascade
- [x] K004 删除会话后关联 `records` 行数为 0。｜证据：wave4/gates_r2/shell_targeted_race.log#TestBuiltinViewRoundTrip/W01_SQLiteV6Cascade
- [x] K005 删除会话后关联 `queue` 行数为 0。｜证据：wave4/gates_r2/shell_targeted_race.log#TestBuiltinViewRoundTrip/W01_SQLiteV6Cascade
- [x] K006 删除会话后关联 `media_refs` 行数为 0，其他会话的共享引用可读。｜证据：wave4/gates/unit_group2.log#TestDeleteTreeCascadeMediaRefCountKeepSpendAndTreeQueries
- [x] K007 删除会话后关联 `drafts` 行数为 0。｜证据：wave4/gates_r2/shell_targeted_race.log#TestBuiltinViewRoundTrip/W01_SQLiteV6Cascade
- [x] K008 删除草稿后关联 `draft_chunks` 行数为 0。｜证据：wave4/gates_r2/shell_targeted_race.log#TestBuiltinViewRoundTrip/W01_SQLiteV6Cascade
- [x] K009 删除会话后关联 `native_ui_states` 行数为 0。｜证据：wave4/gates_r2/shell_targeted_race.log#TestBuiltinViewRoundTrip/W01_SQLiteV6Cascade
- [x] K010 删除及截断后 `spend` 账本金额、条数和归属符合原契约。｜证据：wave4/gates/unit_group2.log#TestSpendLedger34ColumnsSurvivesDeleteAndTruncate
- [x] K011 归档和恢复不触发删除级联。｜证据：wave4/gates_r2/shell_targeted_race.log#TestCollabM2DeleteTreeAndArchiveCascade
- [x] K012 插件偏好先确认 KV 写入再消费源缓存。｜证据：wave4/gates_r2/race_core_3x.log#capabilities
- [x] K013 导入中断或部分失败后重启可重试，期间修改过的 KV 保留。｜证据：wave4/gates_r2/shell_targeted_race.log#TestPlan13LegacyPluginSettingsMigrationAndDiskStripping
- [x] K014 Side Chat 绑定及标记只在目标缺失时导入。｜证据：wave4/gates/unit_group3.log#TestSettingsOneTimeSeedMigrationAndRPCs
- [x] K015 图库种子仅首次空 KV 生效，已有记录保持优先。｜证据：wave4/gates/unit_group3.log#TestLegacySeedOneTimeMigrationAndKVPrecedence
- [x] K016 正常运行时设置读取仅使用当前 KV，移除 `sideChatDefaultModel` 对历史偏好的二次读取。｜证据：wave4/gates_r2/race_core_3x.log#TestSideChatDefaultModelReadsOnlyCurrentKVNeverLegacyPrefs
- [x] K017 历史偏好、图库、绑定和标记源文件均排除在代码清旧操作之外。｜证据：wave4/audit/audit_report.md#G017

### 5.3 旧依赖、状态与字段

I 项核对根包全部生产文件的直接导入，D 项核对原结构体声明及读写方。保留顶层的 `worktreeCoord` 单实例句柄。新的宿主句柄使用 `actions`、`collab`、`ssh`、`web`，内部表和运行状态不得回流。

- [x] I001 `plume/internal/plugin/runtime/capext/sshhost` 的根包导入已删除，SSH 服务由 ssh 持有。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] I002 `plume/internal/core/workspace/gitutil` 的根包导入已删除，Git 操作归 capabilities 和 actions。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] I003 `plume/internal/core/agent/prompt` 的根包导入已删除，角色 Hook 归 collab。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] I004 `plume/internal/plugin/runtime/extproviders` 的根包导入已删除，命令与模型投影归 actions 和 capabilities。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary

- [x] D001 `app.startTurnFn` 已移除，定时任务所需的唯一 StartTurn 方法值由构造时注入。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] D002 `app.cmdBridge` 已移除，actions.Commands 持有命令和提及缓存。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] D003 `app.sshHost` 已移除，ssh.Host 持有 SSH 服务与租约。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] D004 `app.webHost` 已移除，web.Host 持有 deskweb.Service。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] D005 `app.webInspectCancels` 已移除，web.Host 持有检查任务索引。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] D006 `panelHosts.browserCtrl` 已移除，web.Host 持有 BrowserPanelController。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] D007 `app.visiblePluginCards` 已移除，actions 管理各窗可见卡片集合。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] D008 `app.frameVisibleCodeBlocks` 已移除，actions 管理逐帧可见代码块。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] D009 `app.scheduledSched` 已移除，collab.Scheduled 持有调度器。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] D010 `app.scheduledEnabled` 已移除，collab.Scheduled 持有启用态。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] D011 `app.scheduledRunning` 已移除，collab.Scheduled 持有运行索引。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] D012 `app.buildBackdropLayer` 已移除，使用 appearancehost.BuildBackdropLayer 的绑定方法。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] D013 `app.claimStewardFn` 已移除，由 capabilities.Steward 绑定当前运行时的认领能力。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] D014 `app.stopStewardFn` 已移除，由 capabilities.Steward 绑定当前运行时的停止能力。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary

### 5.4 旧声明逐项清零与唯一归属

每行第一项是须从原包删除的完整声明名，含方法接收者。右侧给出唯一承接模块或确切方法。只列包名时，行为在该包内实现，保留必要的接口方法名，私有实现按目标职责命名。直连表示调用方直接使用已有方法，合入表示并入已有操作，分解表示按列明的各自职责移交。禁止在原位置留下别名、空实现、复制的状态和仅转发的函数。`actions`、`capabilities`、`collab`、`ssh`、`web` 均指 `pluginops/` 下的相应包。静态槽位常量归并登记时直接使用内置插件已有常量或在注册点写入确切键，移除原私有常量。

<details>
<summary>app.go · 19 项</summary>

- [x] S001 `shell.app.startTurn` → 直连 `turnctl.Controller.StartTurn`。｜证据：wave4/gates_r2/zero_residue.log#S001;wave4/gates_r2/race_core_3x.log
- [x] S002 `shell.anthropicModel` → 迁入 `settings/providers`。｜证据：wave4/gates_r2/zero_residue.log#S002;wave4/gates_r2/race_core_3x.log
- [x] S003 `shell.app.startPluginSessionStatusObserver` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S003;wave4/gates_r2/race_core_3x.log
- [x] S004 `shell.app.collectSessionStatusSnaps` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S004;wave4/gates_r2/race_core_3x.log
- [x] S005 `shell.webInspectPollerEntry` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S005;wave4/gates_r2/race_core_3x.log
- [x] S006 `shell.app.cancelWebInspectPoller` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S006;wave4/gates_r2/race_core_3x.log
- [x] S007 `shell.app.cancelWebInspectPollersMatching` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S007;wave4/gates_r2/race_core_3x.log
- [x] S008 `shell.webInspectEntryMeta` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S008;wave4/gates_r2/race_core_3x.log
- [x] S009 `shell.app.cancelWebInspectPollerIfMatching` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S009;wave4/gates_r2/race_core_3x.log
- [x] S010 `shell.app.cancelWebInspectPollersByPluginBefore` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S010;wave4/gates_r2/race_core_3x.log
- [x] S011 `shell.app.cancelWebInspectPollersByInstance` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S011;wave4/gates_r2/race_core_3x.log
- [x] S012 `shell.app.bindWebInspectPoller` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S012;wave4/gates_r2/race_core_3x.log
- [x] S013 `shell.app.cancelWebInspectPollersBySurface` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S013;wave4/gates_r2/race_core_3x.log
- [x] S014 `shell.app.cancelAllWebInspectPollers` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S014;wave4/gates_r2/race_core_3x.log
- [x] S015 `shell.app.pushErrorToast` → 迁入 `actions` 的主线程错误提示。｜证据：wave4/gates_r2/zero_residue.log#S015;wave4/gates_r2/race_core_3x.log
- [x] S016 `shell.app.pickUsageExportDir` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S016;wave4/gates_r2/race_core_3x.log
- [x] S017 `shell.app.isScheduledSessionTracked` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S017;wave4/gates_r2/race_core_3x.log
- [x] S018 `shell.app.scheduledSessionLiveStateOnUI` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S018;wave4/gates_r2/race_core_3x.log
- [x] S019 `shell.app.inspectScheduledTaskSessions` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S019;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>run.go · 15 项</summary>

- [x] S020 `shell.uiDispatchErr` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S020;wave4/gates_r2/race_core_3x.log
- [x] S021 `shell.marshalHostActionJSON` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S021;wave4/gates_r2/race_core_3x.log
- [x] S022 `shell.capextGitOps` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S022;wave4/gates_r2/race_core_3x.log
- [x] S023 `shell.capextGitOps.Status` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S023;wave4/gates_r2/race_core_3x.log
- [x] S024 `shell.capextGitOps.Log` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S024;wave4/gates_r2/race_core_3x.log
- [x] S025 `shell.capextGitOps.Diff` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S025;wave4/gates_r2/race_core_3x.log
- [x] S026 `shell.app.resolveHostFilePreviewPath` → 迁入 `capabilities.ResolveFilePreviewPath`。｜证据：wave4/gates_r2/zero_residue.log#S026;wave4/gates_r2/race_core_3x.log
- [x] S027 `shell.app.hostScratchBaseDir` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S027;wave4/gates_r2/race_core_3x.log
- [x] S028 `shell.hasParentDirSegment` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S028;wave4/gates_r2/race_core_3x.log
- [x] S029 `shell.joinSafeRelativePreviewPath` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S029;wave4/gates_r2/race_core_3x.log
- [x] S030 `shell.isSafePathWithinAny` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S030;wave4/gates_r2/race_core_3x.log
- [x] S031 `shell.relPathWithin` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S031;wave4/gates_r2/race_core_3x.log
- [x] S032 `shell.resolveExistingSymlinkPath` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S032;wave4/gates_r2/race_core_3x.log
- [x] S033 `shell.resolveSymlinkTargetStrict` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S033;wave4/gates_r2/race_core_3x.log
- [x] S034 `shell.expandFirstExistingSymlink` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S034;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>stage_view.go · 20 项</summary>

- [x] S035 `shell.collabRolePolicyHookName` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S035;wave4/gates_r2/race_core_3x.log
- [x] S036 `shell.app.recordVisiblePluginCodeBlock` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S036;wave4/gates_r2/race_core_3x.log
- [x] S037 `shell.app.syncVisiblePluginCards` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S037;wave4/gates_r2/race_core_3x.log
- [x] S038 `shell.hasVisibleCardElsewhere` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S038;wave4/gates_r2/race_core_3x.log
- [x] S039 `shell.collabRolePolicyStore` → 迁入 `collab.RolePolicyStore`。｜证据：wave4/gates_r2/zero_residue.log#S039;wave4/gates_r2/race_core_3x.log
- [x] S040 `shell.collabRolePolicyStore.Apply` → 迁入 `collab.RolePolicyStore`。｜证据：wave4/gates_r2/zero_residue.log#S040;wave4/gates_r2/race_core_3x.log
- [x] S041 `shell.collabRolePolicyStore.Clear` → 迁入 `collab.RolePolicyStore`。｜证据：wave4/gates_r2/zero_residue.log#S041;wave4/gates_r2/race_core_3x.log
- [x] S042 `shell.collabRolePolicyStore.ApplyErr` → 合入 `collab.RolePolicyStore.Apply`。｜证据：wave4/gates_r2/zero_residue.log#S042;wave4/gates_r2/race_core_3x.log
- [x] S043 `shell.collabRolePolicyStore.ClearErr` → 合入 `collab.RolePolicyStore.Clear`。｜证据：wave4/gates_r2/zero_residue.log#S043;wave4/gates_r2/race_core_3x.log
- [x] S044 `shell.collabRolePolicyStore.Lookup` → 迁入 `collab.RolePolicyStore`。｜证据：wave4/gates_r2/zero_residue.log#S044;wave4/gates_r2/race_core_3x.log
- [x] S045 `shell.collabRolePolicyStore.WrapToolFilter` → 迁入 `collab.RolePolicyStore`。｜证据：wave4/gates_r2/zero_residue.log#S045;wave4/gates_r2/race_core_3x.log
- [x] S046 `shell.matchesPolicyToolList` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S046;wave4/gates_r2/race_core_3x.log
- [x] S047 `shell.rolePolicyPromptHook` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S047;wave4/gates_r2/race_core_3x.log
- [x] S048 `shell.rolePolicyPromptHook.StaticPromptSections` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S048;wave4/gates_r2/race_core_3x.log
- [x] S049 `shell.rolePolicyPromptHook.DynamicPromptSections` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S049;wave4/gates_r2/race_core_3x.log
- [x] S050 `shell.collabRolePolicyStore.AgentHook` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S050;wave4/gates_r2/race_core_3x.log
- [x] S051 `shell.collabOwnerScopedToolAllowed` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S051;wave4/gates_r2/race_core_3x.log
- [x] S052 `shell.collabModelHarnessID` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S052;wave4/gates_r2/race_core_3x.log
- [x] S053 `shell.app.toggleSubagentPanel` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S053;wave4/gates_r2/race_core_3x.log
- [x] S054 `shell.app.handleCollabPanelShortcuts` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S054;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>runtime_ui.go · 19 项</summary>

- [x] S055 `shell.app.syncPopoutPanelsForCWD` → 迁入 `sessionctl`。｜证据：wave4/gates_r2/zero_residue.log#S055;wave4/gates_r2/race_core_3x.log
- [x] S056 `shell.app.setGateway` → 迁入 `settings/providers`。｜证据：wave4/gates_r2/zero_residue.log#S056;wave4/gates_r2/race_core_3x.log
- [x] S057 `shell.app.resolvedDarkTarget` → 迁入 `appearancehost`。｜证据：wave4/gates_r2/zero_residue.log#S057;wave4/gates_r2/race_core_3x.log
- [x] S058 `shell.app.setThemeSource` → 迁入 `appearancehost`。｜证据：wave4/gates_r2/zero_residue.log#S058;wave4/gates_r2/race_core_3x.log
- [x] S059 `shell.app.setWindowVibrancy` → 迁入 `appearancehost`。｜证据：wave4/gates_r2/zero_residue.log#S059;wave4/gates_r2/race_core_3x.log
- [x] S060 `shell.app.setFontSmoothingPreference` → 迁入 `appearancehost`。｜证据：wave4/gates_r2/zero_residue.log#S060;wave4/gates_r2/race_core_3x.log
- [x] S061 `shell.validateSafeExternalURL` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S061;wave4/gates_r2/race_core_3x.log
- [x] S062 `shell.app.defaultOpenExternalURL` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S062;wave4/gates_r2/race_core_3x.log
- [x] S063 `shell.app.renderBackdropLayer` → 直连 `appearancehost.BuildBackdropLayer`。｜证据：wave4/gates_r2/zero_residue.log#S063;wave4/gates_r2/race_core_3x.log
- [x] S064 `shell.app.resolveActiveRailPageID` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S064;wave4/gates_r2/race_core_3x.log
- [x] S065 `shell.app.openURL` → 合入 `actions.Host.OpenURL`。｜证据：wave4/gates_r2/zero_residue.log#S065;wave4/gates_r2/race_core_3x.log
- [x] S066 `shell.app.routeOpenURL` → 合入 `actions.Host.OpenURL`。｜证据：wave4/gates_r2/zero_residue.log#S066;wave4/gates_r2/race_core_3x.log
- [x] S067 `shell.normalizeHookOutcome` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S067;wave4/gates_r2/race_core_3x.log
- [x] S068 `shell.app.publishSessionLifecycle` → 迁入 `sessionctl`。｜证据：wave4/gates_r2/zero_residue.log#S068;wave4/gates_r2/race_core_3x.log
- [x] S069 `shell.app.publishSidebarSessionLifecycle` → 迁入 `sessionctl`。｜证据：wave4/gates_r2/zero_residue.log#S069;wave4/gates_r2/race_core_3x.log
- [x] S070 `shell.app.publishSessionArchiveOrDelete` → 迁入 `sessionctl`。｜证据：wave4/gates_r2/zero_residue.log#S070;wave4/gates_r2/race_core_3x.log
- [x] S071 `shell.app.collectStartPanePlugins` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S071;wave4/gates_r2/race_core_3x.log
- [x] S072 `shell.app.openRailPage` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S072;wave4/gates_r2/race_core_3x.log
- [x] S073 `shell.app.openPluginSlot` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S073;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>shortcuts.go · 27 项</summary>

- [x] S074 `shell.extCmdSnapshot` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S074;wave4/gates_r2/race_core_3x.log
- [x] S075 `shell.extMentionSnapshot` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S075;wave4/gates_r2/race_core_3x.log
- [x] S076 `shell.extMentionReq` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S076;wave4/gates_r2/race_core_3x.log
- [x] S077 `shell.externalCommandMentionBridge` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S077;wave4/gates_r2/race_core_3x.log
- [x] S078 `shell.externalCommandMentionBridge.invalidate` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S078;wave4/gates_r2/race_core_3x.log
- [x] S079 `shell.externalCommandMentionBridge.hasCommandProviders` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S079;wave4/gates_r2/race_core_3x.log
- [x] S080 `shell.externalCommandMentionBridge.hasMentionProviders` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S080;wave4/gates_r2/race_core_3x.log
- [x] S081 `shell.externalCommandMentionBridge.mentionRevision` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S081;wave4/gates_r2/race_core_3x.log
- [x] S082 `shell.externalCommandMentionBridge.hasCommand` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S082;wave4/gates_r2/race_core_3x.log
- [x] S083 `shell.externalCommandMentionBridge.listCommands` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S083;wave4/gates_r2/race_core_3x.log
- [x] S084 `shell.externalCommandMentionBridge.filterCommands` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S084;wave4/gates_r2/race_core_3x.log
- [x] S085 `shell.externalCommandMentionBridge.SlashCommands` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S085;wave4/gates_r2/race_core_3x.log
- [x] S086 `shell.externalCommandMentionBridge.DollarCommands` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S086;wave4/gates_r2/race_core_3x.log
- [x] S087 `shell.externalCommandMentionBridge.CmdKEntries` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S087;wave4/gates_r2/race_core_3x.log
- [x] S088 `shell.externalCommandMentionBridge.HandleGlobalShortcut` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S088;wave4/gates_r2/race_core_3x.log
- [x] S089 `shell.externalCommandMentionBridge.ExecuteSlashCommand` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S089;wave4/gates_r2/race_core_3x.log
- [x] S090 `shell.externalCommandMentionBridge.ExecuteDollarCommand` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S090;wave4/gates_r2/race_core_3x.log
- [x] S091 `shell.externalCommandMentionBridge.matchAndExecute` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S091;wave4/gates_r2/race_core_3x.log
- [x] S092 `shell.externalCommandMentionBridge.executeExternalCommand` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S092;wave4/gates_r2/race_core_3x.log
- [x] S093 `shell.app.applyExternalCommandOpenPage` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S093;wave4/gates_r2/race_core_3x.log
- [x] S094 `shell.externalCommandMentionBridge.MentionItems` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S094;wave4/gates_r2/race_core_3x.log
- [x] S095 `shell.app.inspectLocalPluginDir` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S095;wave4/gates_r2/race_core_3x.log
- [x] S096 `shell.app.pluginDetailMeta` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S096;wave4/gates_r2/race_core_3x.log
- [x] S097 `shell.app.installedPluginMetaMap` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S097;wave4/gates_r2/race_core_3x.log
- [x] S098 `shell.sendViewSnap` → 改用 `turnctl.Controller.SendMessageToViewWithDelivery` 的受理结果。｜证据：wave4/gates_r2/zero_residue.log#S098;wave4/gates_r2/race_core_3x.log
- [x] S099 `shell.snapshotSendView` → 改用 `turnctl.Controller.SendMessageToViewWithDelivery` 的受理结果。｜证据：wave4/gates_r2/zero_residue.log#S099;wave4/gates_r2/race_core_3x.log
- [x] S100 `shell.sendViewSnap.accepted` → 改用 `turnctl.Controller.SendMessageToViewWithDelivery` 的受理结果。｜证据：wave4/gates_r2/zero_residue.log#S100;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>wire.go · 8 项</summary>

- [x] S101 `shell.app.openPlanPanel` → 迁入 `turnhost`。｜证据：wave4/gates_r2/zero_residue.log#S101;wave4/gates_r2/race_core_3x.log
- [x] S102 `shell.app.resolveComposerModelPricing` → 迁入 `settings/providers`。｜证据：wave4/gates_r2/zero_residue.log#S102;wave4/gates_r2/race_core_3x.log
- [x] S103 `shell.mapEngineSlashCommands` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S103;wave4/gates_r2/race_core_3x.log
- [x] S104 `shell.app.copyMediaImageToClipboard` → 直连 `desktop/media.CopyMediaImageToClipboard`。｜证据：wave4/gates_r2/zero_residue.log#S104;wave4/gates_r2/race_core_3x.log
- [x] S105 `shell.app.syncDeliveryReviewSummary` → 迁入 `turnhost`。｜证据：wave4/gates_r2/zero_residue.log#S105;wave4/gates_r2/race_core_3x.log
- [x] S106 `shell.app.subagentChildLiveMeta` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S106;wave4/gates_r2/race_core_3x.log
- [x] S107 `shell.app.evalScheduledSessionLive` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S107;wave4/gates_r2/race_core_3x.log
- [x] S108 `shell.app.newWindowThemeResolver` → 直连 `appearancehost.NewThemeResolver`。｜证据：wave4/gates_r2/zero_residue.log#S108;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>wire_domains.go · 14 项</summary>

- [x] S109 `shell.app.runOneshotText` → 迁入 `turnctl`。｜证据：wave4/gates_r2/zero_residue.log#S109;wave4/gates_r2/race_core_3x.log
- [x] S110 `shell.app.engineSlashCommands` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S110;wave4/gates_r2/race_core_3x.log
- [x] S111 `shell.app.bindExternalEngineModels` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S111;wave4/gates_r2/race_core_3x.log
- [x] S112 `shell.app.bindAgentRegistryModels` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S112;wave4/gates_r2/race_core_3x.log
- [x] S113 `shell.app.makeSyncOpenPanelsWithBarrier` → 迁入 `turnctl`。｜证据：wave4/gates_r2/zero_residue.log#S113;wave4/gates_r2/race_core_3x.log
- [x] S114 `shell.app.executeDeliveryUndoWithBarrier` → 直连 `turnhost.ExecuteDeliveryUndo`。｜证据：wave4/gates_r2/zero_residue.log#S114;wave4/gates_r2/race_core_3x.log
- [x] S115 `shell.app.executeRevertWithFilesWithBarrier` → 直连 `turnhost.ExecuteRevertWithFiles`。｜证据：wave4/gates_r2/zero_residue.log#S115;wave4/gates_r2/race_core_3x.log
- [x] S116 `shell.app.notifyWorkspaceMutated` → 迁入 `sessionctl`。｜证据：wave4/gates_r2/zero_residue.log#S116;wave4/gates_r2/race_core_3x.log
- [x] S117 `shell.app.notifyBranchWorkspaceMutated` → 迁入 `sessionctl`。｜证据：wave4/gates_r2/zero_residue.log#S117;wave4/gates_r2/race_core_3x.log
- [x] S118 `shell.app.worktreeDeleteWarning` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S118;wave4/gates_r2/race_core_3x.log
- [x] S119 `shell.app.sendDiffCommentsToSession` → 迁入 `turnctl.Controller.SendDiffCommentsToSession`。｜证据：wave4/gates_r2/zero_residue.log#S119;wave4/gates_r2/race_core_3x.log
- [x] S120 `shell.app.handleCollabOpenPanelAction` → 合入 `actions.Host.Handle`。｜证据：wave4/gates_r2/zero_residue.log#S120;wave4/gates_r2/race_core_3x.log
- [x] S121 `shell.webPayloadStr` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S121;wave4/gates_r2/race_core_3x.log
- [x] S122 `shell.webPayloadBool` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S122;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>wire_desktop_chat.go · 27 项</summary>

- [x] S123 `shell.app.refreshPlugins` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S123;wave4/gates_r2/race_core_3x.log
- [x] S124 `shell.app.onPluginUninstalled` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S124;wave4/gates_r2/race_core_3x.log
- [x] S125 `shell.collabModelPickerOptions` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S125;wave4/gates_r2/race_core_3x.log
- [x] S126 `shell.app.collabPreviewFile` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S126;wave4/gates_r2/race_core_3x.log
- [x] S127 `shell.app.collabOpenSession` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S127;wave4/gates_r2/race_core_3x.log
- [x] S128 `shell.app.collabEngineMeta` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S128;wave4/gates_r2/race_core_3x.log
- [x] S129 `shell.app.collabDraftInParent` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S129;wave4/gates_r2/race_core_3x.log
- [x] S130 `shell.isSubagentCapsuleRecord` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S130;wave4/gates_r2/race_core_3x.log
- [x] S131 `shell.ledgerTaskProjectionAdapter` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S131;wave4/gates_r2/race_core_3x.log
- [x] S132 `shell.app.newCollabTaskProjection` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S132;wave4/gates_r2/race_core_3x.log
- [x] S133 `shell.app.selectedSubagentTaskID` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S133;wave4/gates_r2/race_core_3x.log
- [x] S134 `shell.app.setSelectedSubagentTaskID` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S134;wave4/gates_r2/race_core_3x.log
- [x] S135 `shell.app.subagentSettingsCatalog` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S135;wave4/gates_r2/race_core_3x.log
- [x] S136 `shell.app.sendCollabQueueItemNow` → 迁入 `turnctl`。｜证据：wave4/gates_r2/zero_residue.log#S136;wave4/gates_r2/race_core_3x.log
- [x] S137 `shell.findQueueItemCopy` → 迁入 `turnctl`。｜证据：wave4/gates_r2/zero_residue.log#S137;wave4/gates_r2/race_core_3x.log
- [x] S138 `shell.app.transferCollabQueueItem` → 迁入 `turnctl`。｜证据：wave4/gates_r2/zero_residue.log#S138;wave4/gates_r2/race_core_3x.log
- [x] S139 `shell.ledgerTaskProjectionAdapter.ledger` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S139;wave4/gates_r2/race_core_3x.log
- [x] S140 `shell.ledgerTaskProjectionAdapter.Version` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S140;wave4/gates_r2/race_core_3x.log
- [x] S141 `shell.ledgerTaskProjectionAdapter.ListTasks` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S141;wave4/gates_r2/race_core_3x.log
- [x] S142 `shell.ledgerTaskProjectionAdapter.Subscribe` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S142;wave4/gates_r2/race_core_3x.log
- [x] S143 `shell.app.invokeCollabUIRPCAsync` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S143;wave4/gates_r2/race_core_3x.log
- [x] S144 `shell.app.applyExternalCommandData` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S144;wave4/gates_r2/race_core_3x.log
- [x] S145 `shell.app.handleCollabSubsessionOpenPanelAction` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S145;wave4/gates_r2/race_core_3x.log
- [x] S146 `shell.app.openSubagentTask` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S146;wave4/gates_r2/race_core_3x.log
- [x] S147 `shell.app.stopSubagentTask` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S147;wave4/gates_r2/race_core_3x.log
- [x] S148 `shell.app.openSideChatSession` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S148;wave4/gates_r2/race_core_3x.log
- [x] S149 `shell.app.closeCollabSubsessionPanelsOnUI` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S149;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>plugin_runtime_wire.go · 6 项</summary>

- [x] S150 `shell.app.syncPanelWebMount` → 合入 `web.Host.SyncSurfaceMount`。｜证据：wave4/gates_r2/zero_residue.log#S150;wave4/gates_r2/race_core_3x.log
- [x] S151 `shell.pluginBackendWireDeps` → 迁入 `capabilities.BackendDeps`。｜证据：wave4/gates_r2/zero_residue.log#S151;wave4/gates_r2/race_core_3x.log
- [x] S152 `shell.wirePluginBackendRuntime` → 合入 `capabilities.Bind`。｜证据：wave4/gates_r2/zero_residue.log#S152;wave4/gates_r2/race_core_3x.log
- [x] S153 `shell.app.handlePluginHostAction` → 迁入 `actions.Host.Handle`。｜证据：wave4/gates_r2/zero_residue.log#S153;wave4/gates_r2/race_core_3x.log
- [x] S154 `shell.app.sendToSessionOnUI` → 迁入 `turnctl.Controller.SendToSession`。｜证据：wave4/gates_r2/zero_residue.log#S154;wave4/gates_r2/race_core_3x.log
- [x] S155 `shell.app.resolveHostPanelKind` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S155;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>plugin_slots_wire.go · 43 项</summary>

- [x] S156 `shell.builtinPluginPresentation` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S156;wave4/gates_r2/race_core_3x.log
- [x] S157 `shell.builtinPluginMeta` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S157;wave4/gates_r2/race_core_3x.log
- [x] S158 `shell.mapPluginStatus` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S158;wave4/gates_r2/race_core_3x.log
- [x] S159 `shell.mapPluginOverview` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S159;wave4/gates_r2/race_core_3x.log
- [x] S160 `shell.app.pluginCatalog` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S160;wave4/gates_r2/race_core_3x.log
- [x] S161 `shell.app.pluginEnginesFor` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S161;wave4/gates_r2/race_core_3x.log
- [x] S162 `shell.app.pluginEnginesFrom` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S162;wave4/gates_r2/race_core_3x.log
- [x] S163 `shell.app.isPluginEnabled` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S163;wave4/gates_r2/race_core_3x.log
- [x] S164 `shell.app.setPluginEnabled` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S164;wave4/gates_r2/race_core_3x.log
- [x] S165 `shell.app.combineSessionToolFilter` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S165;wave4/gates_r2/race_core_3x.log
- [x] S166 `shell.app.hasPluginSettings` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S166;wave4/gates_r2/race_core_3x.log
- [x] S167 `shell.app.buildPluginSettings` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S167;wave4/gates_r2/race_core_3x.log
- [x] S168 `shell.app.cleanupPluginRequestCard` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S168;wave4/gates_r2/race_core_3x.log
- [x] S169 `shell.app.hasPluginSlashCommand` → 直连 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S169;wave4/gates_r2/race_core_3x.log
- [x] S170 `shell.app.executePluginSlashCommand` → 直连 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S170;wave4/gates_r2/race_core_3x.log
- [x] S171 `shell.app.hasPluginDollarCommand` → 直连 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S171;wave4/gates_r2/race_core_3x.log
- [x] S172 `shell.app.executePluginDollarCommand` → 直连 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S172;wave4/gates_r2/race_core_3x.log
- [x] S173 `shell.app.mergedCmdKEntries` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S173;wave4/gates_r2/race_core_3x.log
- [x] S174 `shell.app.sidebarSessionMenuItems` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S174;wave4/gates_r2/race_core_3x.log
- [x] S175 `shell.app.matchToolCard` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S175;wave4/gates_r2/race_core_3x.log
- [x] S176 `shell.app.buildToolCard` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S176;wave4/gates_r2/race_core_3x.log
- [x] S177 `shell.app.matchDeliveryRow` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S177;wave4/gates_r2/race_core_3x.log
- [x] S178 `shell.app.buildDeliveryRow` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S178;wave4/gates_r2/race_core_3x.log
- [x] S179 `shell.app.matchRequestCard` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S179;wave4/gates_r2/race_core_3x.log
- [x] S180 `shell.app.buildRequestCard` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S180;wave4/gates_r2/race_core_3x.log
- [x] S181 `shell.app.cleanupRequestCard` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S181;wave4/gates_r2/race_core_3x.log
- [x] S182 `shell.app.hasWelcomeLine` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S182;wave4/gates_r2/race_core_3x.log
- [x] S183 `shell.app.currentWelcomeLine` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S183;wave4/gates_r2/race_core_3x.log
- [x] S184 `shell.app.refreshWelcomeLine` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S184;wave4/gates_r2/race_core_3x.log
- [x] S185 `shell.app.pluginPanelSpecs` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S185;wave4/gates_r2/race_core_3x.log
- [x] S186 `shell.app.hasPluginPanelKind` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S186;wave4/gates_r2/race_core_3x.log
- [x] S187 `shell.app.buildPluginPanelOverlays` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S187;wave4/gates_r2/race_core_3x.log
- [x] S188 `shell.app.pluginRailPages` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S188;wave4/gates_r2/race_core_3x.log
- [x] S189 `shell.app.pluginSettingsNavEntries` → 直连 `pluginui.ExternalUIAdapter`。｜证据：wave4/gates_r2/zero_residue.log#S189;wave4/gates_r2/race_core_3x.log
- [x] S190 `shell.app.mergedNotificationItems` → 迁入 `actions.Host.NotificationItems`。｜证据：wave4/gates_r2/zero_residue.log#S190;wave4/gates_r2/race_core_3x.log
- [x] S191 `shell.app.handleSideChatOpenPanelAction` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S191;wave4/gates_r2/race_core_3x.log
- [x] S192 `shell.isBareSideChatTabKey` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S192;wave4/gates_r2/race_core_3x.log
- [x] S193 `shell.parseSideChatPanelTabID` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S193;wave4/gates_r2/race_core_3x.log
- [x] S194 `shell.app.closeHostPanelTarget` → 合入 `actions.Host.ClosePanel`。｜证据：wave4/gates_r2/zero_residue.log#S194;wave4/gates_r2/race_core_3x.log
- [x] S195 `shell.app.closeHostPanelTargetWithPayload` → 合入 `actions.Host.ClosePanel`。｜证据：wave4/gates_r2/zero_residue.log#S195;wave4/gates_r2/race_core_3x.log
- [x] S196 `shell.buildExternalCmdKEntry` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S196;wave4/gates_r2/race_core_3x.log
- [x] S197 `shell.normalizeCommandToastType` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S197;wave4/gates_r2/race_core_3x.log
- [x] S198 `shell.externalCommandMentionBridge.isBuiltinPlugin` → 迁入 `actions.Commands`。｜证据：wave4/gates_r2/zero_residue.log#S198;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>capext_web_browser.go · 14 项</summary>

- [x] S199 `shell.capextWebHost.resolveBrowserSession` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S199;wave4/gates_r2/race_core_3x.log
- [x] S200 `shell.capextWebHost.BrowserOpen` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S200;wave4/gates_r2/race_core_3x.log
- [x] S201 `shell.capextWebHost.BrowserAct` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S201;wave4/gates_r2/race_core_3x.log
- [x] S202 `shell.capextWebHost.BrowserTabs` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S202;wave4/gates_r2/race_core_3x.log
- [x] S203 `shell.toDeskViewport` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S203;wave4/gates_r2/race_core_3x.log
- [x] S204 `shell.capextWebHost.BrowserViewport` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S204;wave4/gates_r2/race_core_3x.log
- [x] S205 `shell.capextWebHost.BrowserScreenshot` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S205;wave4/gates_r2/race_core_3x.log
- [x] S206 `shell.capextWebHost.BrowserSettings` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S206;wave4/gates_r2/race_core_3x.log
- [x] S207 `shell.capextWebHost.BrowserLinkRoute` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S207;wave4/gates_r2/race_core_3x.log
- [x] S208 `shell.app.handleBrowserSurfacePublishEvent` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S208;wave4/gates_r2/race_core_3x.log
- [x] S209 `shell.app.stopBrowserInspectForAgent` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S209;wave4/gates_r2/race_core_3x.log
- [x] S210 `shell.app.resolveBrowserPendingApproval` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S210;wave4/gates_r2/race_core_3x.log
- [x] S211 `shell.app.runWebControlUI` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S211;wave4/gates_r2/race_core_3x.log
- [x] S212 `shell.app.startWebInspectPoller` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S212;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>capext_web_preview.go · 38 项</summary>

- [x] S213 `shell.capextWebHost` → 迁入 `web.Host`。｜证据：wave4/gates_r2/zero_residue.log#S213;wave4/gates_r2/race_core_3x.log
- [x] S214 `shell.app.capextWebHost` → 合入 `web.New`。｜证据：wave4/gates_r2/zero_residue.log#S214;wave4/gates_r2/race_core_3x.log
- [x] S215 `shell.capextWebHost.service` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S215;wave4/gates_r2/race_core_3x.log
- [x] S216 `shell.toDeskWebLease` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S216;wave4/gates_r2/race_core_3x.log
- [x] S217 `shell.capextWebHost.panelSurfaceID` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S217;wave4/gates_r2/race_core_3x.log
- [x] S218 `shell.capextWebHost.activeSessionID` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S218;wave4/gates_r2/race_core_3x.log
- [x] S219 `shell.capextWebHost.savePNGMedia` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S219;wave4/gates_r2/race_core_3x.log
- [x] S220 `shell.mapWebHostErr` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S220;wave4/gates_r2/race_core_3x.log
- [x] S221 `shell.capextWebHost.RevokeLease` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S221;wave4/gates_r2/race_core_3x.log
- [x] S222 `shell.capextWebHost.IsLeaseRevoked` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S222;wave4/gates_r2/race_core_3x.log
- [x] S223 `shell.capextWebHost.PreviewCreate` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S223;wave4/gates_r2/race_core_3x.log
- [x] S224 `shell.capextWebHost.PreviewGet` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S224;wave4/gates_r2/race_core_3x.log
- [x] S225 `shell.capextWebHost.PreviewList` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S225;wave4/gates_r2/race_core_3x.log
- [x] S226 `shell.capextWebHost.PreviewSetTweaks` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S226;wave4/gates_r2/race_core_3x.log
- [x] S227 `shell.capextWebHost.PreviewCapture` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S227;wave4/gates_r2/race_core_3x.log
- [x] S228 `shell.capextWebHost.PreviewDrainDirty` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S228;wave4/gates_r2/race_core_3x.log
- [x] S229 `shell.capextWebHost.PreviewControl` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S229;wave4/gates_r2/race_core_3x.log
- [x] S230 `shell.capextWebHost.PreviewDeleteSession` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S230;wave4/gates_r2/race_core_3x.log
- [x] S231 `shell.toAPIPreviewArtifactWithHost` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S231;wave4/gates_r2/race_core_3x.log
- [x] S232 `shell.toAPIPreviewArtifact` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S232;wave4/gates_r2/race_core_3x.log
- [x] S233 `shell.fromAPITweakSchema` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S233;wave4/gates_r2/race_core_3x.log
- [x] S234 `shell.toAPIBrowserTab` → 直连 `web.ToAPIBrowserTab`。｜证据：wave4/gates_r2/zero_residue.log#S234;wave4/gates_r2/race_core_3x.log
- [x] S235 `shell.toAPIBrowserOpenResp` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S235;wave4/gates_r2/race_core_3x.log
- [x] S236 `shell.toAPIDialogs` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S236;wave4/gates_r2/race_core_3x.log
- [x] S237 `shell.toDeskActRequest` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S237;wave4/gates_r2/race_core_3x.log
- [x] S238 `shell.buildActFailResp` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S238;wave4/gates_r2/race_core_3x.log
- [x] S239 `shell.toAPIBrowserSettings` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S239;wave4/gates_r2/race_core_3x.log
- [x] S240 `shell.app.resolveWebSessionCWD` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S240;wave4/gates_r2/race_core_3x.log
- [x] S241 `shell.app.isWebSessionReadOnly` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S241;wave4/gates_r2/race_core_3x.log
- [x] S242 `shell.isWebSessionSummaryReadOnly` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S242;wave4/gates_r2/race_core_3x.log
- [x] S243 `shell.app.isSessionReadOnlyOnUI` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S243;wave4/gates_r2/race_core_3x.log
- [x] S244 `shell.app.sendWebPreviewMessage` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S244;wave4/gates_r2/race_core_3x.log
- [x] S245 `shell.app.writeWebClipboardImage` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S245;wave4/gates_r2/race_core_3x.log
- [x] S246 `shell.app.callWebUISync` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S246;wave4/gates_r2/race_core_3x.log
- [x] S247 `shell.app.adoptDraftPanel` → 迁入 `web.Host.AdoptDraftPanel`。｜证据：wave4/gates_r2/zero_residue.log#S247;wave4/gates_r2/race_core_3x.log
- [x] S248 `shell.app.snapshotBrowserPanelContext` → 迁入 `web.Host.SnapshotBrowserPanelContext`。｜证据：wave4/gates_r2/zero_residue.log#S248;wave4/gates_r2/race_core_3x.log
- [x] S249 `shell.app.onBrowserTurnStarted` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S249;wave4/gates_r2/race_core_3x.log
- [x] S250 `shell.app.onBrowserSessionDeleted` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S250;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>collab_wire.go · 44 项</summary>

- [x] S251 `shell.app.wireCollabHub` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S251;wave4/gates_r2/race_core_3x.log
- [x] S252 `shell.app.invokeRunningPluginUIRPC` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S252;wave4/gates_r2/race_core_3x.log
- [x] S253 `shell.app.callUISync` → 直连 `state.Runtime.CallUI`。｜证据：wave4/gates_r2/zero_residue.log#S253;wave4/gates_r2/race_core_3x.log
- [x] S254 `shell.app.stopCollabSessionSync` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S254;wave4/gates_r2/race_core_3x.log
- [x] S255 `shell.app.sendCollabParentSync` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S255;wave4/gates_r2/race_core_3x.log
- [x] S256 `shell.app.ensureCollabSessionViewOnUI` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S256;wave4/gates_r2/race_core_3x.log
- [x] S257 `shell.app.findModelByIDOrModelID` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S257;wave4/gates_r2/race_core_3x.log
- [x] S258 `shell.app.resolveTopLevelSpawnModel` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S258;wave4/gates_r2/race_core_3x.log
- [x] S259 `shell.app.onSpawnOfferPending` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S259;wave4/gates_r2/race_core_3x.log
- [x] S260 `shell.app.onSpawnOfferResolved` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S260;wave4/gates_r2/race_core_3x.log
- [x] S261 `shell.app.wakeCollabSessionOnUI` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S261;wave4/gates_r2/race_core_3x.log
- [x] S262 `shell.capextBackendHost.hostServices` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S262;wave4/gates_r2/race_core_3x.log
- [x] S263 `shell.capextBackendHost.queryStoredPlan` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S263;wave4/gates_r2/race_core_3x.log
- [x] S264 `shell.capextBackendHost.createSessionRecord` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S264;wave4/gates_r2/race_core_3x.log
- [x] S265 `shell.capextBackendHost.LaunchSession` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S265;wave4/gates_r2/race_core_3x.log
- [x] S266 `shell.capextBackendHost.WaitSession` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S266;wave4/gates_r2/race_core_3x.log
- [x] S267 `shell.capextBackendHost.ReportSession` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S267;wave4/gates_r2/race_core_3x.log
- [x] S268 `shell.capextBackendHost.ListModels` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S268;wave4/gates_r2/race_core_3x.log
- [x] S269 `shell.errUIControllerUnavailable` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S269;wave4/gates_r2/race_core_3x.log
- [x] S270 `shell.capextBackendHost.SteerSession` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S270;wave4/gates_r2/race_core_3x.log
- [x] S271 `shell.capextBackendHost.DraftSession` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S271;wave4/gates_r2/race_core_3x.log
- [x] S272 `shell.capextBackendHost.SendSession` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S272;wave4/gates_r2/race_core_3x.log
- [x] S273 `shell.capextBackendHost.StopSession` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S273;wave4/gates_r2/race_core_3x.log
- [x] S274 `shell.capextBackendHost.CompactSession` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S274;wave4/gates_r2/race_core_3x.log
- [x] S275 `shell.capextBackendHost.StartSession` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S275;wave4/gates_r2/race_core_3x.log
- [x] S276 `shell.capextBackendHost.ListProjects` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S276;wave4/gates_r2/race_core_3x.log
- [x] S277 `shell.capextBackendHost.PendingApproval` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S277;wave4/gates_r2/race_core_3x.log
- [x] S278 `shell.capextBackendHost.Complete` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S278;wave4/gates_r2/race_core_3x.log
- [x] S279 `shell.capextBackendHost.GenerateImage` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S279;wave4/gates_r2/race_core_3x.log
- [x] S280 `shell.parseUsageMs` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S280;wave4/gates_r2/race_core_3x.log
- [x] S281 `shell.capextBackendHost.ScanUsage` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S281;wave4/gates_r2/race_core_3x.log
- [x] S282 `shell.capextBackendHost.collectChanges` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S282;wave4/gates_r2/race_core_3x.log
- [x] S283 `shell.capextBackendHost.List` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S283;wave4/gates_r2/race_core_3x.log
- [x] S284 `shell.capextBackendHost.Include` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S284;wave4/gates_r2/race_core_3x.log
- [x] S285 `shell.capextBackendHost.Revert` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S285;wave4/gates_r2/race_core_3x.log
- [x] S286 `shell.capextBackendHost.revertWithRunningCWDs` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S286;wave4/gates_r2/race_core_3x.log
- [x] S287 `shell.capextBackendHost.LiveStatuses` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S287;wave4/gates_r2/race_core_3x.log
- [x] S288 `shell.capextBackendHost.DeliverLetter` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S288;wave4/gates_r2/race_core_3x.log
- [x] S289 `shell.capextBackendHost.OnLetterSent` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S289;wave4/gates_r2/race_core_3x.log
- [x] S290 `shell.capextHost.LiveStatuses` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S290;wave4/gates_r2/race_core_3x.log
- [x] S291 `shell.app.resolvePluginUIRequest` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S291;wave4/gates_r2/race_core_3x.log
- [x] S292 `shell.app.resolvePluginApprovalDecision` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S292;wave4/gates_r2/race_core_3x.log
- [x] S293 `shell.app.isProtectedPluginApproval` → 迁入 `capabilities`。｜证据：wave4/gates_r2/zero_residue.log#S293;wave4/gates_r2/race_core_3x.log
- [x] S294 `shell.parseHostBadgeCount` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S294;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>plugin_capext_ops.go · 57 项</summary>

- [x] S295 `shell.capextBackendHost` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S295;wave4/gates_r2/race_core_3x.log
- [x] S296 `shell.newCapextBackendHost` → 迁入 `capabilities.NewBackend`。｜证据：wave4/gates_r2/zero_residue.log#S296;wave4/gates_r2/race_core_3x.log
- [x] S297 `shell.capextBackendHost.buildCapextDeps` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S297;wave4/gates_r2/race_core_3x.log
- [x] S298 `shell.formatOptionalUTC` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S298;wave4/gates_r2/race_core_3x.log
- [x] S299 `shell.capextBackendHost.ListJobs` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S299;wave4/gates_r2/race_core_3x.log
- [x] S300 `shell.capextBackendHost.StopJob` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S300;wave4/gates_r2/race_core_3x.log
- [x] S301 `shell.capextBackendHost.JobOutput` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S301;wave4/gates_r2/race_core_3x.log
- [x] S302 `shell.capextBackendHost.ScratchDir` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S302;wave4/gates_r2/race_core_3x.log
- [x] S303 `shell.capextBackendHost.ListWakeups` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S303;wave4/gates_r2/race_core_3x.log
- [x] S304 `shell.capextBackendHost.ScheduleWakeup` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S304;wave4/gates_r2/race_core_3x.log
- [x] S305 `shell.capextBackendHost.CancelWakeup` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S305;wave4/gates_r2/race_core_3x.log
- [x] S306 `shell.app.bindPluginExtendedCapabilities` → 合入 `capabilities.Bind`。｜证据：wave4/gates_r2/zero_residue.log#S306;wave4/gates_r2/race_core_3x.log
- [x] S307 `shell.app.bindPluginExtendedCapabilitiesWithRoleStore` → 合入 `capabilities.Bind`。｜证据：wave4/gates_r2/zero_residue.log#S307;wave4/gates_r2/race_core_3x.log
- [x] S308 `shell.app.buildCapextDeps` → 合入 `capabilities.Bind`。｜证据：wave4/gates_r2/zero_residue.log#S308;wave4/gates_r2/race_core_3x.log
- [x] S309 `shell.app.buildCapextDepsWithRoleStore` → 合入 `capabilities.Bind`。｜证据：wave4/gates_r2/zero_residue.log#S309;wave4/gates_r2/race_core_3x.log
- [x] S310 `shell.capextHost` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S310;wave4/gates_r2/race_core_3x.log
- [x] S311 `shell.capextHost.backend` → 直连 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S311;wave4/gates_r2/race_core_3x.log
- [x] S312 `shell.capextHost.ui` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S312;wave4/gates_r2/race_core_3x.log
- [x] S313 `shell.capextHost.runUI` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S313;wave4/gates_r2/race_core_3x.log
- [x] S314 `shell.capextHost.ListJobs` → 直连 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S314;wave4/gates_r2/race_core_3x.log
- [x] S315 `shell.capextHost.StopJob` → 直连 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S315;wave4/gates_r2/race_core_3x.log
- [x] S316 `shell.capextHost.JobOutput` → 直连 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S316;wave4/gates_r2/race_core_3x.log
- [x] S317 `shell.capextHost.ScratchDir` → 直连 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S317;wave4/gates_r2/race_core_3x.log
- [x] S318 `shell.capextHost.ListWakeups` → 直连 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S318;wave4/gates_r2/race_core_3x.log
- [x] S319 `shell.capextHost.ScheduleWakeup` → 直连 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S319;wave4/gates_r2/race_core_3x.log
- [x] S320 `shell.capextHost.CancelWakeup` → 直连 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S320;wave4/gates_r2/race_core_3x.log
- [x] S321 `shell.capextHost.ScanUsage` → 直连 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S321;wave4/gates_r2/race_core_3x.log
- [x] S322 `shell.capextHost.List` → 直连 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S322;wave4/gates_r2/race_core_3x.log
- [x] S323 `shell.capextHost.Include` → 直连 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S323;wave4/gates_r2/race_core_3x.log
- [x] S324 `shell.capextHost.Revert` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S324;wave4/gates_r2/race_core_3x.log
- [x] S325 `shell.capextHost.DeliverLetter` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S325;wave4/gates_r2/race_core_3x.log
- [x] S326 `shell.capextHost.OnLetterSent` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S326;wave4/gates_r2/race_core_3x.log
- [x] S327 `shell.capextBackendHost.listTools` → 迁入 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S327;wave4/gates_r2/race_core_3x.log
- [x] S328 `shell.capextHost.SteerSession` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S328;wave4/gates_r2/race_core_3x.log
- [x] S329 `shell.capextHost.DraftSession` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S329;wave4/gates_r2/race_core_3x.log
- [x] S330 `shell.capextHost.SendSession` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S330;wave4/gates_r2/race_core_3x.log
- [x] S331 `shell.capextHost.StopSession` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S331;wave4/gates_r2/race_core_3x.log
- [x] S332 `shell.capextHost.CompactSession` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S332;wave4/gates_r2/race_core_3x.log
- [x] S333 `shell.capextHost.ListProjects` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S333;wave4/gates_r2/race_core_3x.log
- [x] S334 `shell.capextHost.LaunchSession` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S334;wave4/gates_r2/race_core_3x.log
- [x] S335 `shell.capextHost.StartSession` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S335;wave4/gates_r2/race_core_3x.log
- [x] S336 `shell.capextHost.WaitSession` → 直连 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S336;wave4/gates_r2/race_core_3x.log
- [x] S337 `shell.capextHost.ReportSession` → 直连 `capabilities.Backend`。｜证据：wave4/gates_r2/zero_residue.log#S337;wave4/gates_r2/race_core_3x.log
- [x] S338 `shell.capextHost.ListModels` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S338;wave4/gates_r2/race_core_3x.log
- [x] S339 `shell.capextHost.PendingApproval` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S339;wave4/gates_r2/race_core_3x.log
- [x] S340 `shell.capextHost.Complete` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S340;wave4/gates_r2/race_core_3x.log
- [x] S341 `shell.capextHost.GenerateImage` → 迁入 `capabilities.Desktop`。｜证据：wave4/gates_r2/zero_residue.log#S341;wave4/gates_r2/race_core_3x.log
- [x] S342 `shell.capextStewardOps` → 迁入 `capabilities.Steward`。｜证据：wave4/gates_r2/zero_residue.log#S342;wave4/gates_r2/race_core_3x.log
- [x] S343 `shell.capextStewardOps.StopSession` → 迁入 `capabilities.Steward`。｜证据：wave4/gates_r2/zero_residue.log#S343;wave4/gates_r2/race_core_3x.log
- [x] S344 `shell.capextStewardOps.PostMessage` → 迁入 `capabilities.Steward`。｜证据：wave4/gates_r2/zero_residue.log#S344;wave4/gates_r2/race_core_3x.log
- [x] S345 `shell.stewardApprovalDecisions` → 迁入 `capabilities.Steward`。｜证据：wave4/gates_r2/zero_residue.log#S345;wave4/gates_r2/race_core_3x.log
- [x] S346 `shell.capextStewardOps.RespondApproval` → 迁入 `capabilities.Steward`。｜证据：wave4/gates_r2/zero_residue.log#S346;wave4/gates_r2/race_core_3x.log
- [x] S347 `shell.capextStewardOps.AnswerHuman` → 迁入 `capabilities.Steward`。｜证据：wave4/gates_r2/zero_residue.log#S347;wave4/gates_r2/race_core_3x.log
- [x] S348 `shell.findPendingApproval` → 迁入 `capabilities.Steward`。｜证据：wave4/gates_r2/zero_residue.log#S348;wave4/gates_r2/race_core_3x.log
- [x] S349 `shell.app.handleDraftInSessionHostAction` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S349;wave4/gates_r2/race_core_3x.log
- [x] S350 `shell.resolveAuthorizedAttachMediaPaths` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S350;wave4/gates_r2/race_core_3x.log
- [x] S351 `shell.app.applyWebSurfaceActionEffects` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S351;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>wire_collab_subsessions.go · 18 项</summary>

- [x] S352 `shell.reviewBriefCardSlotID` → 归并登记 `wire_builtin_views.go`。｜证据：wave4/gates_r2/zero_residue.log#S352;wave4/gates_r2/race_core_3x.log
- [x] S353 `shell.registerCollabSubsessionContractPlugins` → 归并登记 `RegisterBuiltinContractPlugins`。｜证据：wave4/gates_r2/zero_residue.log#S353;wave4/gates_r2/race_core_3x.log
- [x] S354 `shell.app.registerCollabNativeViews` → 归并登记 `wire_builtin_views.go`。｜证据：wave4/gates_r2/zero_residue.log#S354;wave4/gates_r2/race_core_3x.log
- [x] S355 `shell.collabPickerReq` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S355;wave4/gates_r2/race_core_3x.log
- [x] S356 `shell.app.newCollabPickerRenderer` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S356;wave4/gates_r2/race_core_3x.log
- [x] S357 `shell.app.spawnModelPicker` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S357;wave4/gates_r2/race_core_3x.log
- [x] S358 `shell.app.sideChatModelPicker` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S358;wave4/gates_r2/race_core_3x.log
- [x] S359 `shell.app.subagentsModelPicker` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S359;wave4/gates_r2/race_core_3x.log
- [x] S360 `shell.app.resolveSpawnThinking` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S360;wave4/gates_r2/race_core_3x.log
- [x] S361 `shell.app.bindCollabSubsessionCapextDeps` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S361;wave4/gates_r2/race_core_3x.log
- [x] S362 `shell.app.newCollabParentQueueOps` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S362;wave4/gates_r2/race_core_3x.log
- [x] S363 `shell.app.startCollabSubsessionTurn` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S363;wave4/gates_r2/race_core_3x.log
- [x] S364 `shell.app.resolveCollabTurnModelOnUI` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S364;wave4/gates_r2/race_core_3x.log
- [x] S365 `shell.app.attachCollabSubsessionsRuntime` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S365;wave4/gates_r2/race_core_3x.log
- [x] S366 `shell.readSideChatSettingsFromStore` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S366;wave4/gates_r2/race_core_3x.log
- [x] S367 `shell.app.sideChatDefaultModel` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S367;wave4/gates_r2/race_core_3x.log
- [x] S368 `shell.app.setSideChatDefaultModel` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S368;wave4/gates_r2/race_core_3x.log
- [x] S369 `shell.app.handleSubagentPanelToggle` → 迁入 `collab`。｜证据：wave4/gates_r2/zero_residue.log#S369;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>wire_collab_worktree.go · 33 项</summary>

- [x] S370 `shell.scheduledRailPageKey` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S370;wave4/gates_r2/race_core_3x.log
- [x] S371 `shell.worktreeProbeRefreshTTL` → 迁入 `sessionctl`。｜证据：wave4/gates_r2/zero_residue.log#S371;wave4/gates_r2/race_core_3x.log
- [x] S372 `shell.logCollabErr` → 并入各调用点的错误处理。｜证据：wave4/gates_r2/zero_residue.log#S372;wave4/gates_r2/race_core_3x.log
- [x] S373 `shell.app.initCollabWorktreeServices` → 分解 `sessionctl` 的工作树初始化及 `collab.Scheduled` 的构造。｜证据：wave4/gates_r2/zero_residue.log#S373;wave4/gates_r2/race_core_3x.log
- [x] S374 `shell.app.captureScheduledNewTaskEnv` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S374;wave4/gates_r2/race_core_3x.log
- [x] S375 `shell.app.closeCollabWorktreeServices` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S375;wave4/gates_r2/race_core_3x.log
- [x] S376 `shell.registerCollabWorktreeContractPlugins` → 归并登记 `RegisterBuiltinContractPlugins`。｜证据：wave4/gates_r2/zero_residue.log#S376;wave4/gates_r2/race_core_3x.log
- [x] S377 `shell.app.registerWorktreeScheduledNativeViews` → 归并登记 `wire_builtin_views.go`。｜证据：wave4/gates_r2/zero_residue.log#S377;wave4/gates_r2/race_core_3x.log
- [x] S378 `shell.app.revealWorktreePath` → 迁入 `sessionctl`。｜证据：wave4/gates_r2/zero_residue.log#S378;wave4/gates_r2/race_core_3x.log
- [x] S379 `shell.app.applyWorktreeDiffComments` → 合入 `turnctl.Controller.SendDiffCommentsToSession`。｜证据：wave4/gates_r2/zero_residue.log#S379;wave4/gates_r2/race_core_3x.log
- [x] S380 `shell.app.pickWorktreeRootDir` → 迁入 `sessionctl`。｜证据：wave4/gates_r2/zero_residue.log#S380;wave4/gates_r2/race_core_3x.log
- [x] S381 `shell.app.archiveWorktreeSession` → 迁入 `sessionctl`。｜证据：wave4/gates_r2/zero_residue.log#S381;wave4/gates_r2/race_core_3x.log
- [x] S382 `shell.app.bindCollabWorktreeCapextDeps` → 分解 `sessionctl` 的 `WorktreeOps` 与 `collab.Scheduled` 的 `ScheduledOps`。｜证据：wave4/gates_r2/zero_residue.log#S382;wave4/gates_r2/race_core_3x.log
- [x] S383 `shell.app.activeSessionIDsForWorktree` → 迁入 `sessionctl`。｜证据：wave4/gates_r2/zero_residue.log#S383;wave4/gates_r2/race_core_3x.log
- [x] S384 `shell.app.attachCollabWorktreeRuntime` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S384;wave4/gates_r2/race_core_3x.log
- [x] S385 `shell.app.onCollabWorktreePluginDisabled` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S385;wave4/gates_r2/race_core_3x.log
- [x] S386 `shell.app.syncScheduledSchedulerState` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S386;wave4/gates_r2/race_core_3x.log
- [x] S387 `shell.app.applyScheduledEnabledState` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S387;wave4/gates_r2/race_core_3x.log
- [x] S388 `shell.app.probeWorktreeAsync` → 迁入 `sessionctl`。｜证据：wave4/gates_r2/zero_residue.log#S388;wave4/gates_r2/race_core_3x.log
- [x] S389 `shell.app.onCollabWorktreeTurnFinished` → 分解 `sessionctl` 工作树事件与 `collab.Scheduled` 任务事件。｜证据：wave4/gates_r2/zero_residue.log#S389;wave4/gates_r2/race_core_3x.log
- [x] S390 `shell.app.onCollabWorktreeSessionOpened` → 分解 `sessionctl` 工作树事件与 `collab.Scheduled` 任务事件。｜证据：wave4/gates_r2/zero_residue.log#S390;wave4/gates_r2/race_core_3x.log
- [x] S391 `shell.app.onCollabWorktreeSessionDeleted` → 分解 `sessionctl` 工作树事件与 `collab.Scheduled` 任务事件。｜证据：wave4/gates_r2/zero_residue.log#S391;wave4/gates_r2/race_core_3x.log
- [x] S392 `shell.app.spawnWorktreeOp` → 直连 `state.Runtime.Spawn` 和操作上下文。｜证据：wave4/gates_r2/zero_residue.log#S392;wave4/gates_r2/race_core_3x.log
- [x] S393 `shell.app.handleWorktreeSessionArchived` → 迁入 `sessionctl.Controller.HandleWorktreeArchive`。｜证据：wave4/gates_r2/zero_residue.log#S393;wave4/gates_r2/race_core_3x.log
- [x] S394 `shell.app.onWorktreeCWDChanged` → 迁入 `sessionctl.Controller.OnWorktreeCWDChanged`。｜证据：wave4/gates_r2/zero_residue.log#S394;wave4/gates_r2/race_core_3x.log
- [x] S395 `shell.app.notifyAndSyncScheduled` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S395;wave4/gates_r2/race_core_3x.log
- [x] S396 `shell.shellScheduledTurnHost` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S396;wave4/gates_r2/race_core_3x.log
- [x] S397 `shell.shellScheduledTurnHost.IsSessionBusy` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S397;wave4/gates_r2/race_core_3x.log
- [x] S398 `shell.shellScheduledTurnHost.LaunchScheduledTask` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S398;wave4/gates_r2/race_core_3x.log
- [x] S399 `shell.shellScheduledTurnHost.OnTasksChanged` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S399;wave4/gates_r2/race_core_3x.log
- [x] S400 `shell.app.scheduledNotificationItems` → 迁入 `collab.Scheduled`。｜证据：wave4/gates_r2/zero_residue.log#S400;wave4/gates_r2/race_core_3x.log
- [x] S401 `shell.parseHostBool` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S401;wave4/gates_r2/race_core_3x.log
- [x] S402 `shell.pluginCatalogEntry` → 直连 `plugin/runtime` 目录快照查询。｜证据：wave4/gates_r2/zero_residue.log#S402;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>wire_device_ssh.go · 22 项</summary>

- [x] S403 `shell.sshAssistantPaneID` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S403;wave4/gates_r2/race_core_3x.log
- [x] S404 `shell.sshRailBadgeTarget` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S404;wave4/gates_r2/race_core_3x.log
- [x] S405 `shell.registerSSHContractPlugin` → 归并登记 `RegisterBuiltinContractPlugins`。｜证据：wave4/gates_r2/zero_residue.log#S405;wave4/gates_r2/race_core_3x.log
- [x] S406 `shell.app.ensureSSHHost` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S406;wave4/gates_r2/race_core_3x.log
- [x] S407 `shell.app.dispatchSSHHostEvent` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S407;wave4/gates_r2/race_core_3x.log
- [x] S408 `shell.app.registerSSHNativeViews` → 归并登记 `wire_builtin_views.go`。｜证据：wave4/gates_r2/zero_residue.log#S408;wave4/gates_r2/race_core_3x.log
- [x] S409 `shell.app.sshNativeDeps` → 迁入 `ssh.Host.NativeDeps`。｜证据：wave4/gates_r2/zero_residue.log#S409;wave4/gates_r2/race_core_3x.log
- [x] S410 `shell.app.buildSSHNativeTerminal` → 迁入 `ssh.Host.BuildTerminal`。｜证据：wave4/gates_r2/zero_residue.log#S410;wave4/gates_r2/race_core_3x.log
- [x] S411 `shell.app.sshLifeCtx` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S411;wave4/gates_r2/race_core_3x.log
- [x] S412 `shell.app.sshLease` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S412;wave4/gates_r2/race_core_3x.log
- [x] S413 `shell.spawnSSH` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S413;wave4/gates_r2/race_core_3x.log
- [x] S414 `shell.app.ensureSSHAssistantSession` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S414;wave4/gates_r2/race_core_3x.log
- [x] S415 `shell.app.requireSSHHost` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S415;wave4/gates_r2/race_core_3x.log
- [x] S416 `shell.app.ensureSSHAssistantView` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S416;wave4/gates_r2/race_core_3x.log
- [x] S417 `shell.app.sendSSHAssistantPrompt` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S417;wave4/gates_r2/race_core_3x.log
- [x] S418 `shell.postToUI` → 合入 `ssh` 的 `UI` 调度点。｜证据：wave4/gates_r2/zero_residue.log#S418;wave4/gates_r2/race_core_3x.log
- [x] S419 `shell.sshFontSpec` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S419;wave4/gates_r2/race_core_3x.log
- [x] S420 `shell.sshFontSpec.terminalFont` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S420;wave4/gates_r2/race_core_3x.log
- [x] S421 `shell.app.sshTerminalFont` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S421;wave4/gates_r2/race_core_3x.log
- [x] S422 `shell.buildSSHTerminalTheme` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S422;wave4/gates_r2/race_core_3x.log
- [x] S423 `shell.app.pickSSHLocalPathAsync` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S423;wave4/gates_r2/race_core_3x.log
- [x] S424 `shell.app.pickSSHLocalPathsAsyncWithCtx` → 迁入 `ssh`。｜证据：wave4/gates_r2/zero_residue.log#S424;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>wire_device_surfaces.go · 30 项</summary>

- [x] S425 `shell.clipboardLookupTimeout` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S425;wave4/gates_r2/race_core_3x.log
- [x] S426 `shell.prSettingsSlotID` → 归并登记 `wire_builtin_views.go`。｜证据：wave4/gates_r2/zero_residue.log#S426;wave4/gates_r2/race_core_3x.log
- [x] S427 `shell.imageGallerySlotID` → 归并登记 `wire_builtin_views.go`。｜证据：wave4/gates_r2/zero_residue.log#S427;wave4/gates_r2/race_core_3x.log
- [x] S428 `shell.imageCardSlotID` → 归并登记 `wire_builtin_views.go`。｜证据：wave4/gates_r2/zero_residue.log#S428;wave4/gates_r2/race_core_3x.log
- [x] S429 `shell.registerDeviceSurfaceContractPlugins` → 归并登记 `RegisterBuiltinContractPlugins`。｜证据：wave4/gates_r2/zero_residue.log#S429;wave4/gates_r2/race_core_3x.log
- [x] S430 `shell.resolveAppDataDir` → 合入 `capabilities` 的启动数据读取。｜证据：wave4/gates_r2/zero_residue.log#S430;wave4/gates_r2/race_core_3x.log
- [x] S431 `shell.app.registerDeviceSurfacesAndSSHNativeViews` → 归并登记 `wire_builtin_views.go`。｜证据：wave4/gates_r2/zero_residue.log#S431;wave4/gates_r2/race_core_3x.log
- [x] S432 `shell.app.pullRequestsNativeDeps` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S432;wave4/gates_r2/race_core_3x.log
- [x] S433 `shell.app.applyPullRequestsActionResult` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S433;wave4/gates_r2/race_core_3x.log
- [x] S434 `shell.app.handoffPRToAgentOnHost` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S434;wave4/gates_r2/race_core_3x.log
- [x] S435 `shell.matchLocalPRProjectID` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S435;wave4/gates_r2/race_core_3x.log
- [x] S436 `shell.preparePRTempWorkspace` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S436;wave4/gates_r2/race_core_3x.log
- [x] S437 `shell.app.imageNativeDeps` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S437;wave4/gates_r2/race_core_3x.log
- [x] S438 `shell.app.newImageLightboxOwnerSync` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S438;wave4/gates_r2/race_core_3x.log
- [x] S439 `shell.app.dispatchImageCardLocate` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S439;wave4/gates_r2/race_core_3x.log
- [x] S440 `shell.app.watchImageGalleryRunningSessions` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S440;wave4/gates_r2/race_core_3x.log
- [x] S441 `shell.app.pushActionResultToast` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S441;wave4/gates_r2/race_core_3x.log
- [x] S442 `shell.app.applyImageNativeActionResult` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S442;wave4/gates_r2/race_core_3x.log
- [x] S443 `shell.app.applyImageNativeActionOutcome` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S443;wave4/gates_r2/race_core_3x.log
- [x] S444 `shell.app.applyGalleryEditAction` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S444;wave4/gates_r2/race_core_3x.log
- [x] S445 `shell.app.hasKnownSession` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S445;wave4/gates_r2/race_core_3x.log
- [x] S446 `shell.app.saveAuthorizedDeviceMediaImage` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S446;wave4/gates_r2/race_core_3x.log
- [x] S447 `shell.app.revealAuthorizedDeviceMediaImage` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S447;wave4/gates_r2/race_core_3x.log
- [x] S448 `shell.app.copyAuthorizedDeviceMediaImage` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S448;wave4/gates_r2/race_core_3x.log
- [x] S449 `shell.resolveAuthorizedDeviceMediaFile` → 合入 `turnhost/sessionops.PluginMediaStore` 的授权读取。｜证据：wave4/gates_r2/zero_residue.log#S449;wave4/gates_r2/race_core_3x.log
- [x] S450 `shell.readBoundedDeviceMediaBytes` → 合入 `turnhost/sessionops.PluginMediaStore` 的授权读取。｜证据：wave4/gates_r2/zero_residue.log#S450;wave4/gates_r2/race_core_3x.log
- [x] S451 `shell.copyAuthorizedDeviceMediaImageWithWriter` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S451;wave4/gates_r2/race_core_3x.log
- [x] S452 `shell.app.openDevicePullRequestSlot` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S452;wave4/gates_r2/race_core_3x.log
- [x] S453 `shell.app.openHostRailPageIfRegistered` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S453;wave4/gates_r2/race_core_3x.log
- [x] S454 `shell.app.attachDeviceWebRuntime` → 合入 `web.Host` 的搜索运行器与 `Store.OnDeleted` 订阅。｜证据：wave4/gates_r2/zero_residue.log#S454;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>wire_device_web.go · 31 项</summary>

- [x] S455 `shell.webPanelRPCTimeout` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S455;wave4/gates_r2/race_core_3x.log
- [x] S456 `shell.webReadOnlyTimeout` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S456;wave4/gates_r2/race_core_3x.log
- [x] S457 `shell.webWaitStableLimit` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S457;wave4/gates_r2/race_core_3x.log
- [x] S458 `shell.registerWebContractPlugins` → 归并登记 `RegisterBuiltinContractPlugins`。｜证据：wave4/gates_r2/zero_residue.log#S458;wave4/gates_r2/race_core_3x.log
- [x] S459 `shell.app.ensureWebHost` → 合入 `web.New`。｜证据：wave4/gates_r2/zero_residue.log#S459;wave4/gates_r2/race_core_3x.log
- [x] S460 `shell.app.ensureWebHostWithDriver` → 合入 `web.New`。｜证据：wave4/gates_r2/zero_residue.log#S460;wave4/gates_r2/race_core_3x.log
- [x] S461 `shell.app.onBrowserPageMeta` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S461;wave4/gates_r2/race_core_3x.log
- [x] S462 `shell.app.hasEnabledPluginCapability` → 迁入 `actions`。｜证据：wave4/gates_r2/zero_residue.log#S462;wave4/gates_r2/race_core_3x.log
- [x] S463 `shell.app.webPanelSurfaceID` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S463;wave4/gates_r2/race_core_3x.log
- [x] S464 `shell.app.dispatchWebHostNativeEvent` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S464;wave4/gates_r2/race_core_3x.log
- [x] S465 `shell.app.handlePluginHTMLPublishEvent` → 分解 `actions.Host.Publish` 与 `web` 的网页事件处理。｜证据：wave4/gates_r2/zero_residue.log#S465;wave4/gates_r2/race_core_3x.log
- [x] S466 `shell.app.hasMountedPluginSurface` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S466;wave4/gates_r2/race_core_3x.log
- [x] S467 `shell.app.allowUnmountedBrowserControlEvent` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S467;wave4/gates_r2/race_core_3x.log
- [x] S468 `shell.webPayloadMap` → 直连 `web.WebPayloadMap`。｜证据：wave4/gates_r2/zero_residue.log#S468;wave4/gates_r2/race_core_3x.log
- [x] S469 `shell.abortWebInspectEntry` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S469;wave4/gates_r2/race_core_3x.log
- [x] S470 `shell.app.revokeWebPluginBefore` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S470;wave4/gates_r2/race_core_3x.log
- [x] S471 `shell.app.syncBrowserSearchRunner` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S471;wave4/gates_r2/race_core_3x.log
- [x] S472 `shell.app.closeWebHost` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S472;wave4/gates_r2/race_core_3x.log
- [x] S473 `shell.app.webLease` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S473;wave4/gates_r2/race_core_3x.log
- [x] S474 `shell.app.registerWebAndUsageNativeViews` → 归并登记 `wire_builtin_views.go`。｜证据：wave4/gates_r2/zero_residue.log#S474;wave4/gates_r2/race_core_3x.log
- [x] S475 `shell.app.syncWebSurfaceMount` → 合入 `web.Host.SyncSurfaceMount`。｜证据：wave4/gates_r2/zero_residue.log#S475;wave4/gates_r2/race_core_3x.log
- [x] S476 `shell.app.buildWebViewport` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S476;wave4/gates_r2/race_core_3x.log
- [x] S477 `shell.app.webPreviewPosterBitmap` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S477;wave4/gates_r2/race_core_3x.log
- [x] S478 `shell.app.wrapWebSurfaceView` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S478;wave4/gates_r2/race_core_3x.log
- [x] S479 `shell.app.openBrowserPanel` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S479;wave4/gates_r2/race_core_3x.log
- [x] S480 `shell.app.revealBrowserPanelPolite` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S480;wave4/gates_r2/race_core_3x.log
- [x] S481 `shell.app.startBrowserNewBlankTab` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S481;wave4/gates_r2/race_core_3x.log
- [x] S482 `shell.app.openBrowserOmnibox` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S482;wave4/gates_r2/race_core_3x.log
- [x] S483 `shell.app.openPreviewArtifact` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S483;wave4/gates_r2/race_core_3x.log
- [x] S484 `shell.app.dispatchWebSurfaceActionAsync` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S484;wave4/gates_r2/race_core_3x.log
- [x] S485 `shell.app.cleanupPanelTab` → 分解 `web`、`turnhost` 及 `pluginui` 各自的标签清理。｜证据：wave4/gates_r2/zero_residue.log#S485;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>turnhost/browser_host_lifecycle.go · 15 项</summary>

- [x] S486 `turnhost.ResolveBrowserWorkspacePool` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S486;wave4/gates_r2/race_core_3x.log
- [x] S487 `turnhost.CleanupBrowserPanelTab` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S487;wave4/gates_r2/race_core_3x.log
- [x] S488 `turnhost.HasOtherVisibleBrowserSurface` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S488;wave4/gates_r2/race_core_3x.log
- [x] S489 `turnhost.hasOtherLiveBrowserPanel` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S489;wave4/gates_r2/race_core_3x.log
- [x] S490 `turnhost.RevealBrowserPanelForAgent` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S490;wave4/gates_r2/race_core_3x.log
- [x] S491 `turnhost.MigrateDraftBrowserSession` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S491;wave4/gates_r2/race_core_3x.log
- [x] S492 `turnhost.migrateStringBoolMap` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S492;wave4/gates_r2/race_core_3x.log
- [x] S493 `turnhost.migrateStringStringMap` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S493;wave4/gates_r2/race_core_3x.log
- [x] S494 `turnhost.SnapshotBrowserTabsForContext` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S494;wave4/gates_r2/race_core_3x.log
- [x] S495 `turnhost.SaveBrowserScreenshotToFile` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S495;wave4/gates_r2/race_core_3x.log
- [x] S496 `turnhost.ShouldNotifyBrowserPanelMeta` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S496;wave4/gates_r2/race_core_3x.log
- [x] S497 `turnhost.RunBrowserActSteps` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S497;wave4/gates_r2/race_core_3x.log
- [x] S498 `turnhost.ApplyBrowserSettingsMutation` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S498;wave4/gates_r2/race_core_3x.log
- [x] S499 `turnhost.SyncWebHostSurfaceMount` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S499;wave4/gates_r2/race_core_3x.log
- [x] S500 `turnhost.BuildInspectCaptureParams` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S500;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>turnhost/browser_inline_tabs.go · 30 项</summary>

- [x] S501 `turnhost.browserUIWatcher` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S501;wave4/gates_r2/race_core_3x.log
- [x] S502 `turnhost.BrowserUINotifier` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S502;wave4/gates_r2/race_core_3x.log
- [x] S503 `turnhost.BrowserUINotifier.Version` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S503;wave4/gates_r2/race_core_3x.log
- [x] S504 `turnhost.BrowserUINotifier.Watch` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S504;wave4/gates_r2/race_core_3x.log
- [x] S505 `turnhost.BrowserUINotifier.Notify` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S505;wave4/gates_r2/race_core_3x.log
- [x] S506 `turnhost.BrowserUINotifier.drainWatcher` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S506;wave4/gates_r2/race_core_3x.log
- [x] S507 `turnhost.BrowserUINotifier.Clear` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S507;wave4/gates_r2/race_core_3x.log
- [x] S508 `turnhost.BrowserPanelController` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S508;wave4/gates_r2/race_core_3x.log
- [x] S509 `turnhost.NewBrowserPanelController` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S509;wave4/gates_r2/race_core_3x.log
- [x] S510 `turnhost.BrowserPanelController.Notifier` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S510;wave4/gates_r2/race_core_3x.log
- [x] S511 `turnhost.BrowserPanelController.NotifyLocal` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S511;wave4/gates_r2/race_core_3x.log
- [x] S512 `turnhost.BrowserPanelController.Clear` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S512;wave4/gates_r2/race_core_3x.log
- [x] S513 `turnhost.BrowserPanelController.BindPanelTabSession` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S513;wave4/gates_r2/race_core_3x.log
- [x] S514 `turnhost.BrowserPanelController.IsUserPinnedTab` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S514;wave4/gates_r2/race_core_3x.log
- [x] S515 `turnhost.BrowserPanelController.SetUserPinnedTab` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S515;wave4/gates_r2/race_core_3x.log
- [x] S516 `turnhost.BrowserPanelController.ClearUserDismissed` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S516;wave4/gates_r2/race_core_3x.log
- [x] S517 `turnhost.BrowserPanelController.MarkUserDismissed` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S517;wave4/gates_r2/race_core_3x.log
- [x] S518 `turnhost.BrowserPanelController.ShouldNotifyPanelTitleChanged` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S518;wave4/gates_r2/race_core_3x.log
- [x] S519 `turnhost.BrowserPanelController.OnSessionDeleted` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S519;wave4/gates_r2/race_core_3x.log
- [x] S520 `turnhost.BrowserPanelTabMeta` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S520;wave4/gates_r2/race_core_3x.log
- [x] S521 `turnhost.resolveBrowserSessionForPanelTab` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S521;wave4/gates_r2/race_core_3x.log
- [x] S522 `turnhost.browserTabFavicon` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S522;wave4/gates_r2/race_core_3x.log
- [x] S523 `turnhost.closeInlineBrowserTab` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S523;wave4/gates_r2/race_core_3x.log
- [x] S524 `turnhost.isBareHTTPURL` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S524;wave4/gates_r2/race_core_3x.log
- [x] S525 `turnhost.cleanBrowserHost` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S525;wave4/gates_r2/race_core_3x.log
- [x] S526 `turnhost.formatBrowserTabDisplayTitle` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S526;wave4/gates_r2/race_core_3x.log
- [x] S527 `turnhost.formatInlineTabLabel` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S527;wave4/gates_r2/race_core_3x.log
- [x] S528 `turnhost.formatBrowserTabBadge` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S528;wave4/gates_r2/race_core_3x.log
- [x] S529 `turnhost.formatBrowserTabTooltip` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S529;wave4/gates_r2/race_core_3x.log
- [x] S530 `turnhost.browserAgentPhaseText` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S530;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>turnhost/browser_startpage_host.go · 7 项</summary>

- [x] S531 `turnhost.NewBrowserStartPageDeps` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S531;wave4/gates_r2/race_core_3x.log
- [x] S532 `turnhost.WebInspectPollerMeta` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S532;wave4/gates_r2/race_core_3x.log
- [x] S533 `turnhost.CompareAndInstallWebInspectPoller` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S533;wave4/gates_r2/race_core_3x.log
- [x] S534 `turnhost.CancelWebInspectPollerIfMatching` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S534;wave4/gates_r2/race_core_3x.log
- [x] S535 `turnhost.CancelWebInspectPollersMatching` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S535;wave4/gates_r2/race_core_3x.log
- [x] S536 `turnhost.WebPayloadMap` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S536;wave4/gates_r2/race_core_3x.log
- [x] S537 `turnhost.IsInspectPollerIdentityValid` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S537;wave4/gates_r2/race_core_3x.log

</details>

<details>
<summary>turnhost/browser_viewport_stack.go · 12 项</summary>

- [x] S538 `turnhost.maxPersistentBrowserWebViews` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S538;wave4/gates_r2/race_core_3x.log
- [x] S539 `turnhost.persistentBrowserWebViewEntry` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S539;wave4/gates_r2/race_core_3x.log
- [x] S540 `turnhost.browserWebViewPage` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S540;wave4/gates_r2/race_core_3x.log
- [x] S541 `turnhost.BrowserPanelDepsOptions` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S541;wave4/gates_r2/race_core_3x.log
- [x] S542 `turnhost.NewBrowserPanelDeps` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S542;wave4/gates_r2/race_core_3x.log
- [x] S543 `turnhost.sampleBrowserLocalSnapshot` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S543;wave4/gates_r2/race_core_3x.log
- [x] S544 `turnhost.browserTabErrorState` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S544;wave4/gates_r2/race_core_3x.log
- [x] S545 `turnhost.toAPIPopupLoginView` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S545;wave4/gates_r2/race_core_3x.log
- [x] S546 `turnhost.ToAPIBrowserTab` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S546;wave4/gates_r2/race_core_3x.log
- [x] S547 `turnhost.ToAPIAgentLock` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S547;wave4/gates_r2/race_core_3x.log
- [x] S548 `turnhost.BuildBrowserPersistentWebViewStack` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S548;wave4/gates_r2/race_core_3x.log
- [x] S549 `turnhost.selectPersistentBrowserWebViews` → 迁入 `web`。｜证据：wave4/gates_r2/zero_residue.log#S549;wave4/gates_r2/race_core_3x.log

</details>

### 5.5 组合根与最终接口

- [x] R001 `app.go` 只组合主窗状态、稳定的 Host 和顶层服务句柄，后台裁剪交给对应运行时。｜证据：wave4/audit/audit_report.md#G014;wave4/audit_r2/audit_r2.md#R001
- [x] R002 `run.go` 负责启动、协议注册和退出，保留 `deskweb.RegisterProtocols`。｜证据：wave4/audit/audit_report.md#G014;wave4/audit_r2/audit_r2.md#R002
- [x] R003 `view.go` 从实际所有者读取面板快照和主题，维持多窗布局。｜证据：wave4/audit/audit_report.md#G014;wave4/audit_r2/audit_r2.md#R003
- [x] R004 `stage_view.go` 只组织分屏舞台、标题与窗格绘制。｜证据：wave4/audit/audit_report.md#G014;wave4/audit_r2/audit_r2.md#R004
- [x] R005 `runtime_ui.go` 的事件入口只发布事件并调用对应模块的生命周期方法。｜证据：wave4/audit/audit_report.md#G014;wave4/audit_r2/audit_r2.md#R005
- [x] R006 `shortcuts.go` 只负责窗口快捷键与工具栏接线。｜证据：wave4/audit/audit_report.md#G014;wave4/audit_r2/audit_r2.md#R006
- [x] R007 `wire.go` 完成控制器与桌面依赖注入，删除各调用方清空后无用途的 bind 函数。｜证据：wave4/audit/audit_report.md#G014;wave4/audit_r2/audit_r2.md#R007
- [x] R008 `wire_domains.go` 完成设置、面板及侧栏接线，普通终端继续使用 `terminal.New`。｜证据：wave4/audit/audit_report.md#G014;wave4/audit_r2/audit_r2.md#R008
- [x] R009 `wire_desktop_chat.go` 绑定输入框、对话与运行时通知。｜证据：wave4/audit/audit_report.md#G014;wave4/audit_r2/audit_r2.md#R009
- [x] R010 `plugin_runtime_wire.go` 完成启动、后端接入和退出反注册。｜证据：wave4/audit/audit_report.md#G014;wave4/audit_r2/audit_r2.md#R010
- [x] R011 `plugin_slots_wire.go` 只组装槽位，所有命令和视图回调绑定到实际实例。｜证据：wave4/audit/audit_report.md#G014;wave4/audit_r2/audit_r2.md#R011
- [x] R012 `wire_builtin_views.go` 成为 27 项声明的唯一生产位置。｜证据：wave4/audit/audit_report.md#G014;wave4/audit_r2/audit_r2.md#R012

- [x] N001 仅创建 `pluginops/` 容器及规定的五个叶子，确认目录扇出与各包容量符合门禁。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N001
- [x] N002 `capabilities.NewBackend` 无窗口、无 `*state.App` 依赖即可构造。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N002
- [x] N003 `capabilities.Bind` 对同一运行时只绑定一次完整能力并幂等解注册。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N003
- [x] N004 `actions.New` 创建独立动作路由和命令缓存，退出取消在途工作。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N004
- [x] N005 `collab.New` 绑定唯一角色策略、父子协作和调度宿主，退出撤销 Hook 与订阅。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N005
- [x] N006 `ssh.New` 复用 Manager 终端所有权并正确关闭。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N006
- [x] N007 `web.New` 绑定页面服务、标签控制器和存储订阅并正确关闭。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N007
- [x] N008 `turnctl.Controller.SendDiffCommentsToSession` 统一两个 Diff 入口。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N008
- [x] N009 `turnctl.Controller.SendToSession` 直接采用已有受理结果。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N009
- [x] N010 `sessionctl.Controller.HandleWorktreeArchive` 统一会话归档意图。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N010
- [x] N011 `sessionctl.Controller.OnWorktreeCWDChanged` 只向有效目标提交目录变化。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N011
- [x] N012 `sessionops.PrepareTurnWorkspace` 一次返回准备结果、可选摘要和错误。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N012
- [x] N013 `sessionops.PersistTurnWorkspaceCWD` 区分目录未变和实际写入错误。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N013
- [x] N014 `turnctl` 直接消费 `turnhost.BrowserPanelTabSnapshot`，清除原浏览器快照类型别名。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N014
- [x] N015 删除原包内所有已失去调用方的接线与重复数据转换，编译期接口断言随实现迁移。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N015
- [x] N016 去除所有只为维持原私有测试调用的生产入口，断言在新所有者上生效。｜证据：wave4/gates_r2/race_core_3x.log;wave4/audit_r2/audit_r2.md#N016

### 5.6 精确依赖边

每条边同时核对直接导入、DAG 精确登记和机器正例。路径相对主壳，根表示 `package shell`。

- [x] L001 根 → `pluginops/capabilities`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L001
- [x] L002 根 → `pluginops/actions`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L002
- [x] L003 根 → `pluginops/collab`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L003
- [x] L004 根 → `pluginops/ssh`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L004
- [x] L005 根 → `pluginops/web`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L005
- [x] L006 `pluginops/capabilities` → `turnhost`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L006
- [x] L007 `pluginops/capabilities` → `turnhost/sessionops`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L007
- [x] L008 `pluginops/actions` → `pluginui`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L008
- [x] L009 `pluginops/actions` → `turnhost`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L009
- [x] L010 `pluginops/actions` → `turnhost/sessionops`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L010
- [x] L011 `pluginops/collab` → `sessionctl`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L011
- [x] L012 `pluginops/collab` → `turnctl`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L012
- [x] L013 `pluginops/collab` → `turnhost`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L013
- [x] L014 `pluginops/ssh` → `pluginui`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L014
- [x] L015 `pluginops/web` → `pluginui`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L015
- [x] L016 `pluginops/web` → `turnhost`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L016
- [x] L017 `pluginops/web` → `turnhost/sessionops`。｜证据：wave4/gates_r2/imports.log;wave4/gates_r2/test_imports.log#L017

### 5.7 生产调用与状态流

- [x] P001 Git 主窗入口改绑统一投递，保留格式和计数。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P001
- [x] P002 Git 弹出窗入口在投递前处理主窗焦点。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P002
- [x] P003 Worktree 视图入口完成显式会话校验并传播错误。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P003
- [x] P004 编辑器提交保留原始文本、附件、引文与异步结果的身份检查。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P004
- [x] P005 `SendSession`、父会话投递与内置命令消费同一消息受理结果。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P005
- [x] P006 侧栏归档调用会话控制器，设置页共用同一入口。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P006
- [x] P007 取消归档只发布 `archived=false` 观察载荷并触发一次恢复。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P007
- [x] P008 删除树与批量清理复用 `CleanupDeletedSessions`，已结清的会话不重复处理。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P008
- [x] P009 工作树首轮、续聊、恢复三处接入统一准备与持久化路径。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P009
- [x] P010 工作树删除告警保留协调器探测与其他来源补充说明。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P010
- [x] P011 任务首轮、续聊、热启停与删除通知全部接入同一调度实例。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P011
- [x] P012 父子会话的工具过滤与提示词使用同一份角色策略。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P012
- [x] P013 受保护审批与代管答复统一核验会话、请求和授权。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P013
- [x] P014 命令、提及和 CmdK 只消费当前代际结果。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P014
- [x] P015 PR 交接校验目标项目和会话归属。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P015
- [x] P016 图库定位、编辑与附件验证绑定当前媒体来源。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P016
- [x] P017 目录选择和用量导出只在授权成功后返回路径。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P017
- [x] P018 SSH 助手及终端操作只访问当前租约和目标连接。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P018
- [x] P019 浏览器、预览和网页事件共享当前实例与挂载校验。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P019
- [x] P020 页面卸载、插件停用、换代、会话删除和应用退出均解除对应订阅。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P020
- [x] P021 `app.close` 与 `Runtime.Close` 在提前退出、正常退出及重复关闭时均完成逆序释放。｜证据：wave4/audit/audit_report.md#G015;wave4/audit_r2/audit_r2.md;wave4/gates_r2/shell_targeted_race.log#P021

### 5.8 原生视图静态绑定

逐条核对清单、`wire_builtin_views.go` 及 `views.entries` 三方一致，且正反例均通过。ID 与 `scripts/e2e/builtin_views.py` 对齐。

- [x] V01 `plume.worktree` · `composer_chip` · `worktree_chip`。｜证据：wave4/gates_r2/builtin_views.log#V01;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V02 `plume.worktree` · `native_settings` · `settings`。｜证据：wave4/gates_r2/builtin_views.log#V02;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V03 `plume.scheduled` · `page` · `scheduled`。｜证据：wave4/gates_r2/builtin_views.log#V03;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V04 `plume.review` · `tool_card` · `review-brief-card`。｜证据：wave4/gates_r2/builtin_views.log#V04;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V05 `plume.sessions` · `tool_card` · `send-message-card`。｜证据：wave4/gates_r2/builtin_views.log#V05;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V06 `plume.spawn-session` · `request_card` · `offer-request`。｜证据：wave4/gates_r2/builtin_views.log#V06;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V07 `plume.spawn-session` · `tool_card` · `spawn-tool-card`。｜证据：wave4/gates_r2/builtin_views.log#V07;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V08 `plume.spawn-session` · `composer_above` · `spawn-composer-above`。｜证据：wave4/gates_r2/builtin_views.log#V08;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V09 `plume.side-chat` · `panel` · `side-chat`。｜证据：wave4/gates_r2/builtin_views.log#V09;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V10 `plume.side-chat` · `tool_card` · [collabsidechat.DispatchCardSlotID](internal/plugin/builtin/collab/sidechat/manifest.go)。｜证据：wave4/gates_r2/builtin_views.log#V10;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V11 `plume.side-chat` · `native_settings` · `settings`。｜证据：wave4/gates_r2/builtin_views.log#V11;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V12 `plume.subagents` · `panel` · `subagents`。｜证据：wave4/gates_r2/builtin_views.log#V12;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V13 `plume.subagents` · `tool_card` · [collabsubagents.ToolCardSlotID](internal/plugin/builtin/collab/subagents/manifest.go)。｜证据：wave4/gates_r2/builtin_views.log#V13;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V13b `plume.subagents` · `agent_delivery` · `subagent-delivery`。｜证据：wave4/gates_r2/builtin_views.log#V13b;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V14 `plume.subagents` · `native_settings` · `settings`。｜证据：wave4/gates_r2/builtin_views.log#V14;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V15 `plume.pull-requests` · `page` · `pull-requests`。｜证据：wave4/gates_r2/builtin_views.log#V15;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V15b `plume.pull-requests` · `page_sidebar` · `pull-requests-sidebar`。｜证据：wave4/gates_r2/builtin_views.log#V15b;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V16 `plume.pull-requests` · `native_settings` · `settings`。｜证据：wave4/gates_r2/builtin_views.log#V16;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V17 `plume.image` · `page` · `gallery`。｜证据：wave4/gates_r2/builtin_views.log#V17;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V18 `plume.image` · `tool_card` · `image-card`。｜证据：wave4/gates_r2/builtin_views.log#V18;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V19 `plume.ssh` · `page` · `ssh`。｜证据：wave4/gates_r2/builtin_views.log#V19;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V20 `plume.ssh` · `page_sidebar` · `ssh-hosts`。｜证据：wave4/gates_r2/builtin_views.log#V20;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V21 `plume.preview` · `tool_card` · `preview-card`。｜证据：wave4/gates_r2/builtin_views.log#V21;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V22 `plume.preview` · `panel` · `preview-panel`。｜证据：wave4/gates_r2/builtin_views.log#V22;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V23 `plume.browser` · `panel` · `browser-panel`。｜证据：wave4/gates_r2/builtin_views.log#V23;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V24 `plume.browser` · `native_settings` · `browser-settings`。｜证据：wave4/gates_r2/builtin_views.log#V24;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views
- [x] V25 `plume.usage` · `settings` · `usage`。｜证据：wave4/gates_r2/builtin_views.log#V25;plume-shell-fix.tiKVzH4obU/e2e8/report.json#views

### 5.9 测试调用、夹具与原断言

- [x] T001 把工作树准备测试和原全部调用点改到新返回值，保留取消与失败结果检查。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T001
- [x] T002 `plan09_ui_acceptance_test.go` 从 Git 面板发起操作，用现有测试模型和会话记录核对空框只投递一次、已有草稿只追加且无新投递、弹出窗正确切焦。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T002
- [x] T003 将 `scheduled_undo_guard_test.go` 的拒启夹具迁至调度宿主注入点。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T003
- [x] T004 将 `scheduled_e2e_test.go` 的模型和发轮拦截迁至调度宿主注入点。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T004
- [x] T005 将 `scheduled_schedule_parity_test.go` 的时钟与发轮夹具迁至调度宿主注入点。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T005
- [x] T006 将 `plan09_ui_acceptance_test.go` 的定时任务夹具迁至调度宿主注入点。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T006
- [x] T007 将 `plugin_runtime_wire_test.go` 中无窗口后端测试改用独立后端构造与绑定。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T007
- [x] T008 将 `plugin_capext_ops_test.go` 中的模型和审计夹具改为目标能力集合。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T008
- [x] T009 将 `plugin_steward_regression_test.go` 的直接绑定改为正式能力装配。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T009
- [x] T010 将 `plan08_ui_acceptance_test.go` 的 PR 和图库测试接入同一正式装配。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T010
- [x] T011 将 `capext_web_browser_test.go` 的浏览器私有断言随实现迁往 web。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T011
- [x] T012 将 `web_surfaces_e2e_test.go` 的驱动、池和检查任务引用改为实际 web 实例。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T012
- [x] T013 将 `t01_legacy_parity_test.go` 的跨模块行为断言接入新入口，内部单测跟随责任包。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T013
- [x] T014 将 `sidebar_page_sidebar_e2e_test.go` 的 SSH 夹具接入 ssh 宿主。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T014
- [x] T015 更新面板快照的结构体字面量和回调类型，移除调用方对原浏览器类型别名的引用。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T015
- [x] T016 保留 `builtin_views_bindings_test.go` 的静态绑定与完备性断言。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T016
- [x] T017 保留 `builtin_views_roundtrip_test.go` 的视图往返断言。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T017
- [x] T018 核对 `builtin_views_perf_bench_test.go` 的运行时装配、目录来源与清理。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T018
- [x] T019 全仓复查 S、D 清单中所有方法值、字面量、接口断言、生产和测试引用，确认无遗漏。｜证据：wave4/gates_r2/shell_targeted_race.log;wave4/gates_r2/race_core_3x.log#T019

### 5.10 单元与模块回归

用例名是检索键。核对原断言、正式调用链和对应测试输出。

- [x] U001 `TestApplyComposerDraftAppendsToSameSourceAsSnapshot` 验证读取和追加指向相同草稿。｜证据：wave4/gates/unit_group1.log#TestApplyComposerDraftAppendsToSameSourceAsSnapshot
- [x] U002 `TestDraftIsolationBySessionAndProject` 验证会话和项目空白页相互隔离。｜证据：wave4/gates/unit_group1.log#TestDraftIsolationBySessionAndProject
- [x] U003 `TestAsyncImageUpdatesSavedDraftAndLiveWindow` 验证异步附件写到原草稿与原窗口。｜证据：wave4/gates/unit_group1.log#TestAsyncImageUpdatesSavedDraftAndLiveWindow
- [x] U004 `TestGitPanelDiffCommentsRouteMainWindowAndPopoutWithoutWorktreeCoupling` 验证Git 面板主窗与弹窗都能独立投递。｜证据：wave4/gates/unit_group2.log#TestGitPanelDiffCommentsRouteMainWindowAndPopoutWithoutWorktreeCoupling
- [x] U005 `TestQueueWriteFailureRollbacksToAuthoritativeSnapshot` 验证队列写入失败恢复权威快照。｜证据：wave4/gates/unit_group1.log#TestQueueWriteFailureRollbacksToAuthoritativeSnapshot
- [x] U006 `TestQueueDequeueBumpsOpGenPreventsStaleRollbackResurrection` 验证迟到写回不会恢复已经发出的队列项。｜证据：wave4/gates/unit_group1.log#TestQueueDequeueBumpsOpGenPreventsStaleRollbackResurrection
- [x] U007 `TestUndoWindowPreservesDraftAndAsyncExpandThenRetriesOnce` 验证撤销窗口保留输入且只重试一次。｜证据：wave4/gates/unit_group1.log#TestUndoWindowPreservesDraftAndAsyncExpandThenRetriesOnce
- [x] U008 `TestPrepareTurnWorkspaceCreatePersistAndRestore` 验证新建、落库、恢复后的工作目录一致。｜证据：wave4/gates/unit_group1.log#TestPrepareTurnWorkspaceCreatePersistAndRestore
- [x] U009 `TestPrepareTurnWorkspaceNeverSwallowsErrorsOrCancel` 验证建树和初始化失败、取消均返回真实结果。｜证据：wave4/gates/unit_group1.log#TestPrepareTurnWorkspaceNeverSwallowsErrorsOrCancel
- [x] U010 `TestTurnCtlPrepareWorktreeCreateAndPermissionRecompute` 验证按最终目录重算权限。｜证据：wave4/gates/unit_group1.log#TestTurnCtlPrepareWorktreeCreateAndPermissionRecompute
- [x] U011 `TestTurnCtlPrepareWorktreeAbortsOnInitCreateOrCancel` 验证初始化失败或取消时阻断发轮。｜证据：wave4/gates/unit_group1.log#TestTurnCtlPrepareWorktreeAbortsOnInitCreateOrCancel
- [x] U012 `TestCoordinator_ArchiveRestoreFallbackAndInitPropagation` 验证恢复、回落及初始化语义一致。｜证据：wave4/gates/unit_group2.log#TestCoordinator_ArchiveRestoreFallbackAndInitPropagation
- [x] U013 `TestArchiveAndDeleteFallbackPublishEventsWithoutDoubleEmit` 验证归档和删除事件均只发布一次。｜证据：wave4/gates/unit_group2.log#TestArchiveAndDeleteFallbackPublishEventsWithoutDoubleEmit
- [x] U014 `TestArchiveClearsCurrentSessionWithoutStoppingTurn` 验证归档释放焦点且运行中轮次自然收尾。｜证据：wave4/gates/unit_group2.log#TestArchiveClearsCurrentSessionWithoutStoppingTurn
- [x] U015 `TestSessionDeleteDialogCoordinatorDirtyWorktreeWhenPluginDisabled` 验证插件停用时仍提示脏工作树。｜证据：wave4/gates/unit_group2.log#TestSessionDeleteDialogCoordinatorDirtyWorktreeWhenPluginDisabled
- [x] U016 `TestInspectScheduledSessionsCoversSubagentsApprovalsArchivedDeletedPaginationAndDuplicates` 验证批量忙碌态含子会话和待审批。｜证据：wave4/gates/unit_group1.log#TestInspectScheduledSessionsCoversSubagentsApprovalsArchivedDeletedPaginationAndDuplicates
- [x] U017 `TestInspectScheduledSessionsCanceledCtxAndSingleBatchParity` 验证取消查询和单批结果符合原契约。｜证据：wave4/gates/unit_group1.log#TestInspectScheduledSessionsCanceledCtxAndSingleBatchParity
- [x] U018 `TestPluginMediaStoreSessionNamespaceSecurityAndRange` 验证媒体命名空间和范围读取正确。｜证据：wave4/gates/unit_group1.log#TestPluginMediaStoreSessionNamespaceSecurityAndRange
- [x] U019 `TestSanitizePanelURLMasksCredentialsSensitiveQueryAndLocalScheme` 验证面板上下文 URL 已脱敏。｜证据：wave4/gates/unit_group1.log#TestSanitizePanelURLMasksCredentialsSensitiveQueryAndLocalScheme
- [x] U020 `TestAdoptDraftMigratesPanelEvenWhenSwitchedAway` 验证切换后草稿仍移交给正确会话。｜证据：wave4/gates_r2/race_core_3x.log#TestAdoptDraftMigratesPanelEvenWhenSwitchedAway
- [x] U021 `TestTerminalRelayReattachZeroByteLossAndReleaseCleanup` 验证终端重挂无输出丢失且最终释放。｜证据：wave4/gates/unit_group1.log#TestTerminalRelayReattachZeroByteLossAndReleaseCleanup
- [x] U022 `TestTerminalRelayBlockedWriteInterruptedByStopCloseAndReborrow` 验证阻塞写入在停止时可退出并重新挂载。｜证据：wave4/gates/unit_group1.log#TestTerminalRelayBlockedWriteInterruptedByStopCloseAndReborrow
- [x] U023 `TestClearNativeMountsIsolatesInstanceGenerationAndTerminalRelays` 验证按实例释放挂载和终端。｜证据：wave4/gates/unit_group1.log#TestClearNativeMountsIsolatesInstanceGenerationAndTerminalRelays
- [x] U024 `TestDispatchHTMLPublishEventRejectsStaleGenerationAndMountSeq` 验证HTML 拒绝旧代际和旧挂载序号。｜证据：wave4/gates/unit_group1.log#TestDispatchHTMLPublishEventRejectsStaleGenerationAndMountSeq
- [x] U025 `TestRuntimeCallUICloseBeforeWorkerWakePreventsLateExecution` 验证关闭后迟到任务不执行。｜证据：wave4/gates/unit_group2.log#TestRuntimeCallUICloseBeforeWorkerWakePreventsLateExecution
- [x] U026 `TestRuntimeCloseReleasesSubscriptionsExactlyOnce` 验证重复关闭只释放一次。｜证据：wave4/gates/unit_group2.log#TestRuntimeCloseReleasesSubscriptionsExactlyOnce
- [x] U027 `TestRuntimeStoreKVAndImportLegacyPluginSettings` 验证导入遵守现有 KV 优先。｜证据：wave4/gates/unit_group3.log#TestRuntimeStoreKVAndImportLegacyPluginSettings
- [x] U028 `TestLoadPreferencesExtractsAndStripsMultipleLegacyPluginSettings` 验证偏好在消费后才清理。｜证据：wave4/gates/unit_group2.log#TestLoadPreferencesExtractsAndStripsMultipleLegacyPluginSettings
- [x] U029 `TestLegacySeedOneTimeMigrationAndKVPrecedence` 验证图库首次导入幂等。｜证据：wave4/gates/unit_group3.log#TestLegacySeedOneTimeMigrationAndKVPrecedence
- [x] U030 `TestSettingsOneTimeSeedMigrationAndRPCs` 验证侧聊首次导入与运行期设置一致。｜证据：wave4/gates/unit_group3.log#TestSettingsOneTimeSeedMigrationAndRPCs
- [x] U031 `TestDeleteTreeCascadeMediaRefCountKeepSpendAndTreeQueries` 验证级联、媒体引用和账本保留。｜证据：wave4/gates/unit_group2.log#TestDeleteTreeCascadeMediaRefCountKeepSpendAndTreeQueries
- [x] U032 `TestBatchDeleteCascadesChildrenAndFiresOnDeleted` 验证批量删除子会话及回调完整。｜证据：wave4/gates/unit_group2.log#TestBatchDeleteCascadesChildrenAndFiresOnDeleted
- [x] U033 `TestSpendLedger34ColumnsSurvivesDeleteAndTruncate` 验证费用记录在删除和截断后保留。｜证据：wave4/gates/unit_group2.log#TestSpendLedger34ColumnsSurvivesDeleteAndTruncate

### 5.11 跨模块集成

保留通过整个应用验证的行为。独立后端用例单独证明无窗口运行能力。

- [x] J001 `TestWiringCompleteOnNewApp` 验证初始化 Host 完整可用。｜证据：wave4/gates_r2/shell_targeted_race.log#TestWiringCompleteOnNewApp
- [x] J002 `TestAssertAllHostFieldsWiredRejectsNilAndTypedNilInterface` 验证空依赖及带类型的空接口仍被检出。｜证据：wave4/gates_r2/shell_targeted_race.log#TestAssertAllHostFieldsWiredRejectsNilAndTypedNilInterface
- [x] J003 `TestActiveSessionFollowsSplitFocus` 验证焦点、主窗、运行时和插件看到同一会话。｜证据：wave4/gates_r2/shell_targeted_race.log#TestActiveSessionFollowsSplitFocus
- [x] J004 `TestT1MultiWindowRootScopeAndToastHandoffIntegration` 验证多窗作用域与提示归属正确。｜证据：wave4/gates_r2/shell_targeted_race.log#TestT1MultiWindowRootScopeAndToastHandoffIntegration
- [x] J005 `TestPlan09WorktreeLifecyclePermissionDiffCommentsAndPluginDisabled` 验证工作树全流程、停用续聊、评论投递。｜证据：wave4/gates_r2/shell_targeted_race.log#TestPlan09WorktreeLifecyclePermissionDiffCommentsAndPluginDisabled
- [x] J006 `TestFirstTurnRespectsWorktreeInitialization` 验证首轮等待工作树初始化。｜证据：wave4/gates_r2/shell_targeted_race.log#TestFirstTurnRespectsWorktreeInitialization
- [x] J007 `TestIsSessionRunningAsync_FailClosedOnTimeoutOrCancel` 验证无法确认空闲时拒绝危险操作。｜证据：wave4/gates_r2/shell_targeted_race.log#TestIsSessionRunningAsync_FailClosedOnTimeoutOrCancel
- [x] J008 `TestDeleteAllArchivedCleansPopoutPanelsAndCancelsRunning` 验证批量删除释放关联窗口和任务。｜证据：wave4/gates_r2/shell_targeted_race.log#TestDeleteAllArchivedCleansPopoutPanelsAndCancelsRunning
- [x] J009 `TestCollabM2DeleteTreeAndArchiveCascade` 验证父子会话归档和删除完整。｜证据：wave4/gates_r2/shell_targeted_race.log#TestCollabM2DeleteTreeAndArchiveCascade
- [x] J010 `TestCollabM2ApprovalBubblingClaimAndReleaseHeadless` 验证审批归属和释放正确。｜证据：wave4/gates_r2/shell_targeted_race.log#TestCollabM2ApprovalBubblingClaimAndReleaseHeadless
- [x] J011 `TestPlan10ScenarioASpawnSessionApproveWorktreeAndReportBack` 验证派生会话、审批、工作树与回报闭环。｜证据：wave4/gates_r2/shell_targeted_race.log#TestPlan10ScenarioASpawnSessionApproveWorktreeAndReportBack
- [x] J012 `TestPlan10ScenarioBSideChatQuotePanelAndDispatchToParentQueue` 验证侧聊、引文、面板与父队列一致。｜证据：wave4/gates_r2/shell_targeted_race.log#TestPlan10ScenarioBSideChatQuotePanelAndDispatchToParentQueue
- [x] J013 `TestPlan10ScenarioCSubagentsLocalAndProviderNativeCapsuleAndDetailJump` 验证子代理来源、任务投影和跳转一致。｜证据：wave4/gates_r2/shell_targeted_race.log#TestPlan10ScenarioCSubagentsLocalAndProviderNativeCapsuleAndDetailJump
- [x] J014 `TestScheduledTaskUndoRejectionCleansEmptySessionAndPreservesFastFail` 验证拒启撤销空记录与引用。｜证据：wave4/gates_r2/shell_targeted_race.log#TestScheduledTaskUndoRejectionCleansEmptySessionAndPreservesFastFail
- [x] J015 `TestScheduledM5HotDisableAutoExitAndDualThemes` 验证热停用与页面退出正确。｜证据：wave4/gates_r2/shell_targeted_race.log#TestScheduledM5HotDisableAutoExitAndDualThemes
- [x] J016 `TestScheduledTaskRefusesSilentFallbackWhenBoundExternalEngineRemoved` 验证绑定模型缺失明确失败。｜证据：wave4/gates_r2/shell_targeted_race.log#TestScheduledTaskRefusesSilentFallbackWhenBoundExternalEngineRemoved
- [x] J017 `TestScheduledFollowUpTurnsDoNotOverwriteScheduledResult` 验证手动续聊不改写任务结果。｜证据：wave4/gates_r2/shell_targeted_race.log#TestScheduledFollowUpTurnsDoNotOverwriteScheduledResult
- [x] J018 `TestPlan09ScheduledColdStartGuardVirtualClockSingleFlightAndNotifications` 验证单次调度与失败通知正确。｜证据：wave4/gates_r2/shell_targeted_race.log#TestPlan09ScheduledColdStartGuardVirtualClockSingleFlightAndNotifications
- [x] J019 `TestWirePluginBackendRuntimeWithoutStateApp` 验证独立后端无 UI 依赖。｜证据：wave4/gates_r2/shell_targeted_race.log#TestWirePluginBackendRuntimeWithoutStateApp
- [x] J020 `TestWirePluginBackendRuntimeUsageScanFullFieldsAndPagination` 验证用量字段与分页完整。｜证据：wave4/gates_r2/shell_targeted_race.log#TestWirePluginBackendRuntimeUsageScanFullFieldsAndPagination
- [x] J021 `TestHostPlanServiceUsesStoredPlanAndOpensPanel` 验证读取计划并打开对应面板。｜证据：wave4/gates_r2/shell_targeted_race.log#TestHostPlanServiceUsesStoredPlanAndOpensPanel
- [x] J022 `TestProtectedApprovalAndStewardBlockMustAskHuman` 验证受保护请求仍要求人工确认。｜证据：wave4/gates_r2/shell_targeted_race.log#TestProtectedApprovalAndStewardBlockMustAskHuman
- [x] J023 `TestStewardRespondApprovalBlocksEscalationAndDataDir` 验证代管遵循原权限。｜证据：wave4/gates_r2/shell_targeted_race.log#TestStewardRespondApprovalBlocksEscalationAndDataDir
- [x] J024 `TestHostActionOpenPanelFilePreviewAndPathGuard` 验证文件预览只允许有效目标。｜证据：wave4/gates_r2/shell_targeted_race.log#TestHostActionOpenPanelFilePreviewAndPathGuard
- [x] J025 `TestCrossPluginPageAndPanelHijackRejected` 验证跨插件页面与面板调用被拒。｜证据：wave4/gates_r2/shell_targeted_race.log#TestCrossPluginPageAndPanelHijackRejected
- [x] J026 `TestBuildCapextDepsInjectsSanitizedAuditLog` 验证审计记录完成脱敏。｜证据：wave4/gates_r2/shell_targeted_race.log#TestBuildCapextDepsInjectsSanitizedAuditLog
- [x] J027 `TestPlan08PRLargeDiffLazyBuildAndAgentHandoffFence` 验证PR 懒构建与目标切换隔离。｜证据：wave4/gates_r2/shell_targeted_race.log#TestPlan08PRLargeDiffLazyBuildAndAgentHandoffFence
- [x] J028 `TestPlan08ImageGenerateToolCardGalleryLightboxLineageAndAttachAuth` 验证图库谱系、灯箱与附件授权一致。｜证据：wave4/gates_r2/shell_targeted_race.log#TestPlan08ImageGenerateToolCardGalleryLightboxLineageAndAttachAuth
- [x] J029 `TestSessionStatusObservationWaitingLifecycleAndInitialSnapshot` 验证初始快照与等待态通知正确。｜证据：wave4/gates_r2/shell_targeted_race.log#TestSessionStatusObservationWaitingLifecycleAndInitialSnapshot
- [x] J030 `TestPlan13LegacyPluginSettingsMigrationAndDiskStripping` 验证中断、部分失败、用户改写后重启验证通过。｜证据：wave4/gates_r2/shell_targeted_race.log#TestPlan13LegacyPluginSettingsMigrationAndDiskStripping
- [x] J031 `TestPlan13SettingsPluginsAll14HotToggleMatrix` 验证14 个内置插件完整启停矩阵。｜证据：wave4/gates_r2/shell_targeted_race.log#TestPlan13SettingsPluginsAll14HotToggleMatrix
- [x] J032 `TestPluginLifecycleBoundaryReloadDisableReEnableAndExit` 验证重载、停用、重新启用、退出无资源残留。｜证据：wave4/gates_r2/shell_targeted_race.log#TestPluginLifecycleBoundaryReloadDisableReEnableAndExit
- [x] J033 `TestPluginV2AllEightUISlotsWiringAndSecurityGuards` 验证插件应用槽位及权限判断正确。｜证据：wave4/gates_r2/shell_targeted_race.log#TestPluginV2AllEightUISlotsWiringAndSecurityGuards
- [x] J034 `TestBuiltinViewBindings` 验证注册全集完整。｜证据：wave4/gates_r2/shell_targeted_race.log#TestBuiltinViewBindings
- [x] J035 `TestBuiltinViewRoundTrip` 验证全部视图往返有效。｜证据：wave4/gates_r2/shell_targeted_race.log#TestBuiltinViewRoundTrip
- [x] J036 `TestSSHCustomSidebarFullShellE2EAndVisual` 验证SSH 侧栏与主壳交互正确。｜证据：wave4/gates_r2/shell_targeted_race.log#TestSSHCustomSidebarFullShellE2EAndVisual
- [x] J037 `TestDeviceSSHHostPickLocalPathCallUIAndRaceSafety` 验证文件选择在正确线程执行。｜证据：wave4/gates_r2/shell_targeted_race.log#TestDeviceSSHHostPickLocalPathCallUIAndRaceSafety
- [x] J038 `TestWebSurfacesHeadlessEndToEnd` 验证浏览器与预览宿主集成正确。｜证据：wave4/gates_r2/shell_targeted_race.log#TestWebSurfacesHeadlessEndToEnd
- [x] J039 `TestWebPublishStaleGenerationAndMountSeqRejected` 验证迟到发布被拒。｜证据：wave4/gates_r2/shell_targeted_race.log#TestWebPublishStaleGenerationAndMountSeqRejected
- [x] J040 `TestWebInspectPollerExitsOnTabCloseAndInstanceStop` 验证标签关闭和实例停止终止检查。｜证据：plume-shell-fix.tiKVzH4obU/web7.log#TestWebInspectPollerExitsOnTabCloseAndInstanceStop，wave4/gates_r2/shell_targeted_race.log#TestWebInspectPollerExitsOnTabCloseAndInstanceStop
- [x] J041 `TestWebSurfacesPoolCapsAnd120fpsChatScrollBudget` 验证页面池上限与滚动预算符合已有断言。｜证据：wave4/gates_r2/shell_targeted_race.log#TestWebSurfacesPoolCapsAnd120fpsChatScrollBudget
- [x] J042 `TestLayeredModalOcclusionForPluginUI` 验证浮层遮挡正确。｜证据：wave4/gates_r2/shell_targeted_race.log#TestLayeredModalOcclusionForPluginUI
- [x] J043 `TestPublishTurnFinishedNotifiesSidebarDomain` 验证轮次结束刷新侧栏。｜证据：wave4/gates_r2/shell_targeted_race.log#TestPublishTurnFinishedNotifiesSidebarDomain
- [x] J044 `TestOnPageTitleUpdatedNarrowsSignalsAndDeduplicates` 验证网页标题变化按域去重。｜证据：plume-shell-fix.tiKVzH4obU/web7.log#TestOnPageTitleUpdatedNarrowsSignalsAndDeduplicates，wave4/gates_r2/shell_targeted_race.log#TestOnPageTitleUpdatedNarrowsSignalsAndDeduplicates
- [x] J045 `TestCollabM3M4SlashCommandsBtwAndReviewEndToEnd` 验证协作命令路径通畅。｜证据：wave4/gates_r2/shell_targeted_race.log#TestCollabM3M4SlashCommandsBtwAndReviewEndToEnd
- [ ] J046 `TestSkinStudioModalGalleryApplySaveImportRemoveAndAI` 验证外观宿主与换肤工坊联动正常。（未勾选：外观迁移已移除本用例，见第 4.5 节）

### 5.12 必须覆盖的边界与失败注入

复用可证明相同条件的现有断言，缺口在最窄的责任包补充。

- [x] A001 turnctl 注入拒绝提交，确认无虚假受理，原有输入、附件和引文完整。｜证据：wave4/gates_r2/race_core_3x.log#TestA001RejectedSubmitNeverFalselyAcceptsAndPreservesDraft
- [x] A002 turnctl 在目标切换后恢复出草稿，评论只追加一次。｜证据：wave4/gates_r2/race_core_3x.log#TestA002TargetSwitchRestoredDraftAppendsOnceAndLoadingNeverCrossDelivers
- [x] A003 turnctl 在目标受理后模拟来源清理失败，重试只清理来源。｜证据：plume-shell-fix.tiKVzH4obU/suite8.log#TestConcurrentTransferConsumesQueueItemOnce，wave4/gates_r2/race_core_3x.log#TestA003TransferCollabQueueItemValidationAttachmentsAndCleanupRetry
- [x] A004 sessionctl 快速归档、恢复和删除同一会话，迟到结果不能复活窗口或覆盖新目录。｜证据：wave4/gates_r2/race_core_3x.log#TestHandleWorktreeArchiveRapidArchiveRestoreDeletePreventsStaleResurrection
- [x] A005 sessionops 模拟工作树已建但目录写库失败，错误可见，重试复用同一工作树。｜证据：wave4/gates_r2/race_core_3x.log#TestPrepareTurnWorkspacePersistFailureAndRetryReusesWorktree
- [x] A006 sessionops 模拟活跃会话查询失败，自动清理未执行。｜证据：wave4/gates_r2/race_core_3x.log#TestHandleWorktreeArchiveAbortsAutoCleanWhenActiveQueryFails
- [x] A007 collab 子会话启动失败，角色策略、任务引用及订阅全部撤销。｜证据：wave4/gates_r2/race_core_3x.log#TestSubsessionLaunchFailureRollbackAndAttachRuntimeDetach
- [x] A008 collab 核对角色完整名、短名、拒绝优先与只读例外。｜证据：plume-shell-fix.tiKVzH4obU/suite8.log#TestCompositionRootDoubleWireAndCloseIdempotent，wave4/gates_r2/race_core_3x.log#TestRolePolicyStoreMatchDenyPriorityAndReadOnlyExceptions
- [x] A009 collab 模拟 Owner 缺失或查询失败，专属工具被拒绝。｜证据：wave4/gates_r2/race_core_3x.log#TestRolePolicyStoreOwnerScopedToolsFailClosed
- [x] A010 collab 取消定时任务与发轮成功同时发生，已启动会话未被误删。｜证据：wave4/gates_r2/race_core_3x.log#TestScheduledLaunchCancelRaceDoesNotDeleteStartedSession
- [x] A011 capabilities 构造中途失败，已登记订阅和能力完成回收。｜证据：plume-shell-fix.tiKVzH4obU/suite8.log#TestChangedHubUnsubscribeOnlyOwnRegistration，wave4/gates_r2/race_core_3x.log#TestBindSingleCommitIdempotentUnbindAndMidwayRollback
- [x] A012 capabilities 独立后端调用桌面操作，返回明确不可用错误。｜证据：wave4/gates_r2/race_core_3x.log#TestNewBackendWithoutWindowAndDesktopOpErrors
- [x] A013 actions 在目录失效后收到旧命令或提及结果，缓存保持最新版本。｜证据：wave4/gates_r2/race_core_3x.log#TestCommandsInvalidateDropsStaleAsyncCommandFetch_A013
- [x] A014 actions 外部来源请求自动发送，只写入原目标草稿。｜证据：plume-shell-fix.tiKVzH4obU/r8.log#TestCommandsAutoSubmitOriginGuard_A014，wave4/gates_r2/race_core_3x.log#TestCommandsAutoSubmitOriginGuard_A014
- [x] A015 actions 导出授权失败，无成功提示和未授权文件。｜证据：wave4/gates_r2/race_core_3x.log#TestHostPickDirectoryAndUsageExportAuthFailure_A015
- [x] A016 ssh 在隐藏或换代后收到终端附件，释放旧附件且不影响新连接。｜证据：wave4/gates_r2/race_core_3x.log#TestBuildTerminalStaleAttachAfterInstanceGenChangeReleasedWithoutTouchingNew
- [x] A017 web 模拟旧检查任务迟到退出，新任务仍存活。｜证据：wave4/gates_r2/race_core_3x.log#TestInspectPollerLateExitNeverDeletesReplacement
- [x] A018 web 验证只读和计划模式阻断预览写操作。｜证据：wave4/gates_r2/race_core_3x.log#TestPreviewReadOnlyAndPlanModeBlockWrites
- [x] A019 组合根重复装配再关闭，同一删除事件只有一个处理者，每份资源只释放一次。｜证据：plume-shell-fix.tiKVzH4obU/r8.log#TestCompositionRootDoubleWireAndCloseIdempotent，wave4/gates_r2/shell_targeted_race.log#TestCompositionRootDoubleWireAndCloseIdempotent
- [x] A020 组合根中途初始化失败，已启动模块逆序清理且错误到达启动入口。｜证据：plume-shell-fix.tiKVzH4obU/suite8.log#TestInProcessRegistrationBatchAtomic，wave4/gates_r2/shell_targeted_race.log#TestCompositionRootMidInitFailureLIFORollback

### 5.13 机器门禁与竞态

- [x] G001 `TestShellCompositionBoundary` 检查原字段、导入和已退役类型，隔离反例能使测试失败。｜证据：wave4/gates_r2/shell_targeted_race.log#TestShellCompositionBoundary
- [x] G002 `test_imports.py` 的 17 条正向边逐条通过。｜证据：wave4/gates_r2/test_imports.log#17-positive-edges
- [x] G003 `test_imports.py` 的五个叶子两两互引反例全部被拒。｜证据：wave4/gates_r2/test_imports.log#pluginops-pairwise-deny
- [x] G004 反向依赖、根包回引及未登记依赖反例全部被拒。｜证据：wave4/gates_r2/test_imports.log#reverse-and-unlisted-deny
- [x] G005 `check-imports.sh` 三平台实际依赖并集与新增边一致，普通与 E2E 隔离通过。｜证据：wave4/gates_r2/imports.log#3-platforms-and-e2e
- [x] G006 `check-package-layout.sh` 验证容器、包容量和目录扇出。｜证据：wave4/gates_r2/layout.log#adr-0005
- [x] G007 `check-app-concurrency.sh` 通过既有 AST 检查。｜证据：wave4/gates_r2/concurrency.log#8-ast-rules
- [x] G008 `check_builtin_views.py` 验证 14 份清单和 27 项绑定。｜证据：wave4/gates_r2/builtin_views.log#14-manifests-27-bindings
- [x] G009 第 4.3 节清零检查退出 0，完整记录旧路径与旧符号残留为 0。｜证据：wave4/gates_r2/zero_residue.log#zero-residue
- [x] G010 `make check-fast` 通过格式、静态门禁、国际化、MyGo 检查和改动包测试。｜证据：plume-shell-fix.tiKVzH4obU/fast8.log，wave4/gates_r2/check_fast.log#exit-0
- [x] G011 第 4.2 节单元测试组合全部通过，确认无目标包零匹配。｜证据：plume-shell-fix.tiKVzH4obU/mp8.log，wave4/gates/unit_group1-3.log#26-pkgs-exit-0
- [ ] G012 `make test-shell` 所有分片通过，无目标用例跳过。（未勾选：三个重构前已复现的失败，见第 4.5 节及 shard7.log）
- [ ] G013 增量竞态检查覆盖 Shell 根包和受影响子包，检查日志中实际测试范围。（未勾选：纳入根包时首轮启动失败且长回复用例超时，见第 4.5 节及 race5.log）
- [x] G014 对照产品调用链审查 Shell 剩余闭包，逐项排除业务决策、状态复制与资源循环回流。｜证据：wave4/audit/audit_report.md#G014
- [x] G015 从每个生产入口追踪到最终执行点，同一操作只有一套业务决策逻辑，旧实现改名或移包后重复存在也判失败。｜证据：wave4/audit_r2/audit_r2.md#G015
- [x] G016 核对生产调用、测试与夹具均直接使用最终接口，旧签名、转发壳和备用调用路径残留为 0。｜证据：wave4/audit_r2/audit_r2.md#G016
- [x] G017 在旧数据仍存在且当前 KV 已更新的场景验证运行期只读写当前存储。｜证据：wave4/audit/audit_report.md#G017
- [x] G018 检查每个新增接口、类型和构造参数，逐项指出实际消费方和承担的职责，删除无实际用途的抽象。｜证据：wave4/audit_r2/audit_r2.md#G018
- [x] G019 核对每份迁移状态的写入位置，确保只有一个责任模块能修改该状态。｜证据：wave4/audit/audit_report.md#G019
- [x] G020 核对每类资源的取得、失败回收与正常释放由同一责任模块管理。｜证据：wave4/audit/audit_report.md#G020
- [x] G021 每个新宿主包均有脱离完整主壳的单测，可独立定位其负责的业务或资源生命周期错误。｜证据：wave4/audit/audit_report.md#G021
- [x] G022 核对控制器内部调用路径，禁止经组合根或 UI 回调绕回自身执行同一操作。｜证据：wave4/audit/audit_report.md#G022

### 5.14 真实浏览器与原生界面

下列 matrix 项对应 `suites.matrix.checks`，browser 和 preview 项分别对应各自的 `steps`。

- [x] E001 `--suite all` 使用本次构建的临时二进制，隔离主窗与副窗始终隐藏。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#suite-all-hidden
- [x] E002 `views` 报告为 27/27，全部正反例及非网页视图零 WebView 断言通过。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#views-27-of-27
- [x] E003 `matrix.theme_light_dark` 明暗切换正确。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#matrix.theme_light_dark
- [x] E004 `matrix.layout_compact_wide` 窄宽布局正确。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#matrix.layout_compact_wide
- [x] E005 `matrix.reduced_motion` 减弱动效正确。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#matrix.reduced_motion
- [x] E006 `matrix.locale_zh_en` 语言切换正确。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#matrix.locale_zh_en
- [x] E007 `matrix.keyboard_and_preedit_t07` 键盘、草稿与预编辑单测通过，人工 IME 项按报告原样登记。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#matrix.keyboard_and_preedit_t07(T07_M_manual_ime_signoff=PENDING_MANUAL_SIGN_OFF)
- [x] E008 `browser.load_origin_a` 审计确认页面与加载回报。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#browser.load_origin_a;server_audit.json
- [x] E009 `browser.nav_tabs_tools` 导航、标签、收藏、视口、缩放和检查通过。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#browser.nav_tabs_tools
- [x] E010 `browser.popup_window_open_writeback` 真实弹窗与 opener 回写均已验证。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#browser.popup_window_open_writeback;server_audit.json
- [x] E011 `browser.cross_origin_deny` 拒绝后目标请求数为 0。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#browser.cross_origin_deny;server_audit.json
- [x] E012 `browser.cross_origin_allow` 授权范围内请求成功，越界请求总数为 0。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#browser.cross_origin_allow;server_audit.json
- [x] E013 `browser.popout_and_cleanup` 回嵌销毁副窗，最终网页视图数为 0。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#browser.popout_and_cleanup
- [x] E014 `preview.card_to_panel` 卡片向面板移交且网页 API 已就绪。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#preview.card_to_panel
- [x] E015 `preview.tweak_reset_send` 调参、重置和发送均有页面、模型及会话库证据。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#preview.tweak_reset_send
- [x] E016 `preview.return_and_zero_webview` 弹出回嵌后原生页网页视图数为 0。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/report.json#preview.return_and_zero_webview
- [x] E017 核对 `report.json`、`server_audit.json`、`summary.md` 和所有引用帧来自同一次完整通过的运行。｜证据：plume-shell-fix.tiKVzH4obU/e2e8/summary.md#77-valid-pngs

### 5.15 架构同步与收尾

- [x] Z001 同步 `ARCHITECTURE.md` 的组合根、包清单、依赖图与生命周期说明。｜证据：ARCHITECTURE.md#shell-pluginops-sync
- [x] Z002 同步 `spec/tech/architecture-layout.md` 的精确依赖边和对应检查命令。｜证据：spec/tech/architecture-layout.md#17-dag-edges
- [x] Z003 同步 `spec/tech/app-concurrency.md` 的宿主资源和回调所有权。｜证据：spec/tech/app-concurrency.md#pluginops-ownership
- [x] Z004 同步 `spec/domain/plugin-system.md` 的原生绑定、宿主分工与数据导入边界。｜证据：spec/domain/plugin-system.md#builtin-views-and-pluginops
- [x] Z005 核对 `spec/index.md` 对新宿主路径的规则路由。｜证据：spec/index.md#plugin-system-route
- [x] Z006 核对最终 diff 中变更与清单双向对应，既有用户改动及测试断言均有归属。｜证据：wave4/audit/audit_report.md#baseline-diff-check;wave5/make_merge_parity.log#exit-0
- [x] Z007 记录根包文件、行数及后续变更频率的观察口径，验收依据为职责、清旧与测试结果。｜证据：wave4/audit_r2/audit_r2.md#shell-root-12-files-4538-lines
- [x] Z008 核对全部编号与脱敏证据，未通过项保持未勾选。｜证据：Plume主壳职责收敛与宿主拆分技术实施方案.md#signoff-summary
- [x] Z009 保留根目录《Plume主壳职责收敛与宿主拆分技术实施方案.md》及核销结果。｜证据：Plume主壳职责收敛与宿主拆分技术实施方案.md#retained-at-repo-root
