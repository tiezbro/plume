# Plume 共享状态一致性收敛与写入门禁技术实施方案

**交付状态**　实施与全量复审已完成（基准 `HEAD=9d4fe9b9`）：共 213 项，**212/213 项已核销通过**，**1 项待核销**（`V012`：`PLUME_RACE_INCLUDE_SHELL=1 make race-changed` 全程 0 `DATA RACE`、18/19 包通过，仅 `./internal/app/shell` 中 2 个 120fps 8.33ms 帧预算基准因 TSan `-race` 插桩开销超时，普通构建下 1.35ms / 0.81ms 通过且原断言未放宽）。本文是长期维护的实施与验收依据。实施、复审、合入后均保留在仓库根目录。末尾每个复选框代表一项独立结论，全部通过才能签收。

## 1. 目标和范围

用户在主窗、分屏、独立窗和插件窗格看到同一份会话数据。创建、重载、转正、归档、删除、撤销和失败重试都遵守相同的身份与顺序规则。新增功能可以直接读取已有数据，修改已有状态时调用明确的业务操作。普通功能开发只需改所属模块及其真实调用方。

本轮保护 [state.App](internal/app/state/app.go) 的三个边界。`CurrentID` 继续由 `CommitActiveSession` 单点发布。`Sessions` 保护切片、成员顺序、摘要记录及其字段。`Views` 保护映射本身及每个 ID 对应的视图实例。`SessionView` 内部的加载、消息、轮次和界面状态由原有业务负责。`Draft` 是尚未转正的独立视图，空 ID 只通过项目草稿和当前窗格语义解析。

- `state.App` 持有唯一的 UI 数据。主线程可直接查找、遍历、取长度和读取字段。`FindSession`、`CurrentView`、`ActiveSessionID`、`DraftTarget` 等已有方法继续承担各自的语义。读取热路径不得为隔离目的复制整表。
- `state` 只处理内存集合的身份、顺序和局部变更。`sessionctl` 负责编排会话加载、切换、删除、草稿与窗口清理。`turnctl` 负责轮次、转正、发轮受理和队列。插件宿主保有协议、归属、权限及专属资源规则。`shell` 负责装配和启动。
- `SessionView.Queue`、`QueueOpGen` 与已受理待补存记录列入本轮关联审计和回归。队列的顺序与持久化由现有控制器维护。`Prefs`、`Signals`、视图内部字段和整个 `*state.App` 的引用数量均不作为新增硬门禁目标。`state.App` 中既有的单域私有 UI 状态字段（如 `SessionList.Shortcuts`、`Settings.ArchivedSelected`、`Workspace.ProjectPickerQuery` 等）不在本轮迁出范围，留待后续独立收敛；本轮聚焦 `CurrentID`、`Sessions`、`Views` 三个跨模块共享核心边界，新增 `state/session_collections.go` 独立承载受保护集合操作（`state` 根包 18→19/20）。
- 业务域沿用原有窄依赖与包间 DAG。`internal/app/{chat,desktop,panel,settings,sidebar}` 的生产结构体继续禁止持有完整 `state.App`。主线程用 `state.App`，后台只接收不可变值、存储和 `Runtime`，通过现有受控调度回主线程。
- 一次切换生产调用、测试、夹具和有效规范，物理删除被替代的实现、字段、参数、引用与失效依赖。零兼容壳、零存量豁免、零新增第三方依赖。接口数量按真实操作确定，禁止逐字段生成访问器、重复维护同一状态或让组合根转发同签名空方法。

### 新功能的固定判定顺序

| 新增需求 | 开发规则 | 机器结果 |
| --- | --- | --- |
| 搜索、分组、统计或展示共享数据 | 主线程直接读，排序时对结果切片排序 | 合法读取放行 |
| 新增会话操作 | 从已有控制器或业务入口发起，提交时复用第 2 节的内存操作 | 直接改受保护集合报错，调用既有操作放行 |
| 新增摘要字段 | 与其他摘要字段共用按 ID 修改规则，由业务入口维护持久化和刷新 | 按所属集合识别，新增字段自动受保护 |
| 单窗口、单模块状态 | 归所属视图或宿主，模块私有字段由 Go 可见性保护 | 同名独立字段放行 |
| 新增插件功能 | 遵守 [插件契约](spec/domain/plugin-system.md)，专属状态保存在插件或其宿主，使用已授权能力 | 走现有插件及导入门禁 |
| 确有跨模块共享需求的新字段 | 在变更中说明读者、维护入口、线程和失败恢复。涉及多个写入者且有一致性要求时，先在所属模块封装操作 | 对 `App` 新字段给出非阻断提醒。精确写入规则只随已确认的一致性约束和反例增加 |

## 2. 内存操作的唯一落点

代码路径从本节起以 `internal/app/` 为基准，其他路径显式写仓库相对路径。`state/app.go` 保留现有集合字段类型。新增 `state/session_collections.go` 集中以下紧密相关的集合操作，方法接收者均为 `*App`。先核查现有同语义入口，收敛后仅保留下表签名。`state/sidebar.go` 的 `FindSession` 和变更入口复用同一按 ID 定位逻辑。`state` 根包本次从 18 个手写生产文件增至 19 个，无需新增包。`internal/plugin/runtime/capext` 当前已达 20/20 生产文件上限且 `worktree_collab_subsessions.go` 为 648/650 行，本轮严禁在 `capext` 新建文件，M041 扩容须将可抽离辅助逻辑迁入同包既有文件 `worktree_collab_subsessions_collab.go`（395 行）；同时 `turn_runner.go`（621 行）、`pluginops/collab/subsessions.go`（620 行）、`state/app.go`（607 行）、`worktree_archive.go`（602 行）均贴近 650 行红线，改造中严控增量保证零超线。执行前依据实际工作区复核容量。

### 2.1 会话摘要

| 入口 | 调用者与契约 |
| --- | --- |
| `ReplaceSessionList(list []session.Summary)` | 仅 `shell.Run` 首次加载与 `sessionctl.Controller.ReloadSessions` 成功回包调用。接管 `Store.List` 返回的独占切片，空成功结果清空列表，按数据库返回顺序发布，调用方交接后不得再写。只更新摘要集合 |
| `InsertSessionSummary(sum session.Summary, index int) bool` | 仅接收非空真实 ID，支持 `0` 到 `len(Sessions)` 的插入位置。空 ID 或越界位置返回 false 且不修改集合。相同 ID 已存在时保留现有行、顺序和较新的业务字段，返回 false。普通创建、转正、分叉和协作插到首位，SSH 助手追加到末尾。调用方在进入前确定该 ID 来自成功创建或经过验证的存储记录 |
| `PatchSessionSummary(id string, change func(*session.Summary)) bool` | 仅修改命中行。回调同步作用于该行的独立副本，只改变本操作负责的字段。空 ID、缺失目标、空回调或改动 ID 均拒绝提交。返回值表示是否成功匹配并提交。禁止把行指针留给后台、异步闭包或其他对象 |
| `RemoveSessionSummaries(removed map[string]bool)` | 按现有删除集合稳定过滤，保留其他行相对顺序，清空移除后尾部引用。空集合、重复移除、缺失 ID 均安全。只删除值为 true 的键，单条回滚按 ID 复用同一入口 |
| `SessionListRevision() uint64` | 读取 `App` 私有的 `sessionListRevision`，仅供主线程异步快照复核。发布、插入、有效补丁与实际移除时在相应操作内递增，失败或未命中不推进 |

`Store.List` 按 `updated_at DESC, rowid DESC` 返回全部会话，含归档和隐藏项。数据库主键保证来源唯一。完整列表只来自成功的权威查询，单行回包一律按 ID 和业务字段合并。`session.Summary.Stop` 与 `SpawnedFromMeta` 为指针字段。每次补丁只复制命中的一行及两个非空指针所指的值，回调返回后不得持有或再改其内层值。只读副本中的指针按只读借用处理。回调禁止 I/O、发信号和重入集合操作。业务调用者在相关状态提交完毕后统一更新信号、托盘、面板或独立窗。

列表重读沿用 `reloadGeneration`、`selectionRevision` 和 `DBWriter` FIFO。发起时同时捕获列表修订号。回流时先判断请求仍为最新，再处理实际查询错误（查询出错时直接沿现有错误流报告并退出，不因修订号变化自动重排重读），最后核对选择和列表修订号。最新请求读到旧快照时只重排一次该请求的重读，多个已过期请求直接退出。重读再次按同一规则判定。`selectionRevision` 还覆盖新建会话已提交模型选择但尚未进入列表的时段。禁止热循环、后台直接读 UI 字段或仅比较切片长度。写队列拒收必须返回现有错误流。

### 2.2 会话视图

| 入口 | 调用者与契约 |
| --- | --- |
| `EnsureSessionView(id string) (view *SessionView, created bool)` | 加载、定时任务、计划交接、直接发送、协作、SSH 和 Steward 共用。拒绝空白 ID。命中活实例返回原指针和 false，保留加载、运行、队列、权限和草稿。已释放实例拒绝复用，返回 nil 和 false，由调用方中止本次操作。缺失时创建一次，初始化 `Id`、`GroupExpanded` 与 `QnavHovered=-1`，按需建 map |
| `AttachSessionView(id string, view *SessionView) bool` | `EnsureSessionView` 与草稿转正共用的真实登记原语。校验非空 ID、非 nil、未释放、`view.Id` 为空或与 ID 一致。同 ID 同指针幂等，同 ID 异指针拒绝替换。通过后绑定 `view.Id` 并登记，冲突时原视图与传入视图均不改变 |
| `DetachSessionView(id string, expected *SessionView) bool` | 仅在 `expected != nil` 且当前映射仍为该指针时摘除，重复或过期请求返回 false。调用者负责按生命周期处置该实例 |

唯一构造期特例为 `shell.newApp` 中 `state.App` 字面量的空 `Views` 映射。现有构造器仍保证初始映射可用。方法也支持无头场景中尚未分配的映射。`Loading`、`PermOverride`、通知和业务守卫由调用方设置。正式删除由 `sessionctl.Controller.DisposeSessionView` 完成取消、队列代际、审批、工作流、权限和事件清理，再按指针摘除。未被受理的临时视图只回收本次取得的资源，标记失效后按指针摘除，禁止向外误发正式关闭或删除事件。

### 2.3 能力和线程边界

- 表内存在某 ID 仅表明已载入。执行操作前仍由原入口校验插件启用、实例代际、挂载、Owner、父子关系、只读状态、审批和可用模型。来自插件的原始 ID 不能直接触发登记。
- 涉及视图的异步请求捕获目标 ID 和原实例指针，回主线程先核对身份及 `Disposed`。涉及项目、插件、工作树、选择或队列的回包再核对原有业务代际。换窗后仍写原目标，目标已删除或换代时释放本次资源。禁止用到达时的活动会话代替原目标。
- 不能持有上一次扫描的数组下标、元素地址或切片头跨越异步边界。读者需要最新列表时通过现有入口绑定 `func() []session.Summary`，在主线程取当前借用值。只有实际要修改或送入后台的结果才复制必要字段。
- 未受理的请求保留原输入、引用和附件。已受理后的持久化失败单独报告，重试只补尚未完成的步骤。错误沿现有 error、UI 错误或本地化提示流呈现。不得吞掉提交失败、伪造已落库状态或发送成功通知。


## 3. 按真实调用链迁移

### 3.1 启动、会话加载、切换与正式删除

| 生产位置 | 最终行为 |
| --- | --- |
| `shell/run.go · Run` | `Store.List` 成功才整体发布。失败保留已有状态并展示原错误。清理孤儿预设仅使用可信结果 |
| `shell/sessionctl/session_nav.go · ReloadSessions` | 按 2.1 复核请求与写入版本。成功发布后刷新侧栏、托盘和独立窗。禁止旧请求覆盖新选择、删后复活或吞掉并发新增 |
| 同文件 `ShowSession / applyLoadedSession` | 空 ID 走欢迎页。真实 ID 首次取得新视图才设置 `Loading` 并启动读取。回包在修改加载标记、错误提示或合并历史前校验指针。失败只摘除原加载实例。保留队列对账、`mergeLoadedQueue`、`PlanModeRev` 和上下文恢复 |
| `shell/sessionctl/session_remove.go · CleanupDeletedSessions` | 同一批真实删除 ID 去重。已由 `settled` 结清的协作状态只处理一次。逐实例处置、清审批、诊断、草稿和窗口，并同步清理 `sessionctl` 在途 `selectionWrites` 与 `sidebar/projects.Host` 的移动代际表后，通过现有侧栏入口一次移除摘要。只有当前会话在删除集合内才切回新对话，保持主窗、独立窗和历史游标一致 |
| `sidebar/sessions/sidebar_session_thread.go · removeDeletedSessions` | 延续代际清理、悬浮卡、折叠树和历史裁剪，由 `RemoveSessionSummaries` 完成列表过滤。无头调用和完整控制器调用复用该操作。归档同步归档状态、可见性及原有生命周期通知，活跃轮次继续执行 |

**删除与重读保序**　`sidebar_session_actions.go · deleteSessionWithOptions` 和 `sidebar_session_thread.go · deleteSessionTreeAsync` 保留用户确认后立即清理当前树、窗格和面板的交互。有库时在发出会触发重读的 UI 通知前把删除任务交给与 `ReloadSessions` 相同的 FIFO，拒收则退出并报告。主线程在同一回调内完成已受理操作的本地清理，写队列不得同步等待 UI。无头且存在 `DBWriter` 时（`!rt.HasDispatch()`）同样经 `DBWriter.Submit` + `rt.FlushDB()` 保序，不绕开写队列直跑。写任务只使用已捕获数据。删除前按原语义结清尚未在 UI 处理的磁盘子会话，回包只补清实际新增命中的 ID。数据库失败后重读并报告，删除工作目录、草稿临时资源和媒体回收只在对应删除成功后执行。无库路径按现有内存语义立即完成。`settings/storage/settings_storage.go` 的 `executePurgeSessions`、`deleteAllArchivedSessions` 与 `settings/storage/settings_storage_dialogs.go` 的 `confirmBatchDeleteArchivedSessions` 三条批量存储删除均须先停止命中轮次并统一经同一 `DBWriter` FIFO 串行写库（不再使用裸协程绕开队列）；队列拒收时复位 `StoragePurgeBusy / StorageRangeBusy / ArchivedClearBusy` 并报真实错误，不提前伪清 UI；按实际返回 ID 调用统一清理。三条清理均须覆盖删除前已经发起的重读（包括目标行已不在内存的情形），提交完成后（含 `deleteAllArchivedSessions` 成功与 `confirmBatchDeleteArchivedSessions` 无错路径）均调用 `ReloadSessions` 使在途旧快照失效。

`CurrentID` 的写入始终经过 `CommitActiveSession`，后台快照先于 `OnSessionChanged` 发布。`state.App.drafts` 的读写继续经过 `DraftTarget / SavedDraft / SaveDraft / UpdateSessionDraft`。删除某个会话时只清该目标，保留其他项目空白页、其他窗格和仍有引用的媒体。

### 3.2 侧栏、项目与摘要字段修改

在 `sidebar/sessions/entry.go` 和 `sidebar/projects/entry.go` 的 `newView` 中，将 `sessions *[]session.Summary` 切换为主线程实时借用函数，将 `a.PatchSessionSummary` 方法值绑定为 `patchSummary`。删除集合操作只注入实际使用的 sessions 视图。原有 `findSession` 用于按 ID 只读查询。读取结果供同时构建的菜单和回包使用时，回包重新按 ID 定位。消费端删除所有 `*a.sessions` 解引用、取址和切片回写。`desktop/media/entry.go` 同步将直接缓存的 `views map[string]*state.SessionView` 切换为 `views func() map[string]*state.SessionView`。禁止把组装时的切片头或映射头长期保存在宿主中。

| 入口 | 仅允许合并的内容及副作用 |
| --- | --- |
| `sidebar/sessions/sidebar_session.go`、`sidebar_session_tree.go`、`sidebar_session_thread.go`、`sidebar_session_actions.go` | 列表与树读取主线程现值。分组后只排序独立结果，维护签名缓存、隐藏项和当前活动标记 |
| `sidebar_session_actions.go · setSessionPinned / setSessionUnreadWithToast / setSessionArchived` | 乐观更新与确认回包各自只写 `Pinned`、`Unread`、`Archived`。归档先读取原值及项目。保持 `pinnedGen / unreadGen / archivedGen`、子树广播、归档恢复与原来的通知范围 |
| `submitSessionRenameFor / ApplyAutoTitle`、`shell/turnctl/engine_bridge.go · ApplyEngineSessionTitle` | 手动改名只设置 `Title / TitleEdited` 并增加按 ID 代际（删除时清理）。晚到的自动标题（含 `StartAutoTitleAsync`、`StartEngineAutoTitleAsync` 与 `applyStreamedEngineSessionTitle`）仅在当前行未手动编辑时更新 `Title`，`ApplyEngineSessionTitle` 的视图身份校验统一收紧为 `a.Views[sid] != view`（不因 `a.Views == nil` 短路放行）。保留输入框、托盘和侧栏反馈 |
| `stopSessionSteward` | 增加按 ID 代际（删除时清理），成功后仅合并 `Steward`，拦截删除或重新认领后的迟到回包，保留模型、标题、未读及当前活动状态 |
| `sidebar/projects/projects_popovers.go`、`projects_workspace.go` | 读取当前项目下会话。移动前拒绝运行中的会话及其子会话。只提交 `ProjectID` 和实际改变的 `CWD`，移出项目保留原目录。移项写入经同一 `DBWriter` FIFO，在 `projects.Host` 维护按 ID 移动代际并由 `CleanupDeletedSessions` 联动清理，使用提交目标和最新移动意图拒收同会话旧回包。失败按真实存储重读，刷新工作区前复核活动 ID |
| `shell/sessionctl/session_selection.go`、`chat/modelmenu/entry.go` | `SaveSelection` 按值取旧行，`enqueueSelection` 使用值与存在标志。保留模型与档位两套确认顺序、拒绝提交错误与 `AwaitModelWrite`。`CleanupDeletedSessions` 同步清理在途 `selectionWrites`，避免删后回包误报错误或触发切换。`ModelChange.Apply` 只作用于局部补丁。模型和 `HarnessID` 成对写回，思考档位独立确认。模型选择菜单在无持久化宿主时也用同一补丁入口 |
| `shell/turnhost/sessionops/session_revert.go · ApplyTruncatedHistory`、`shell/turnhost/revert_files.go` | 只合并 `MessageCount / Stop / UpdatedAt`，同步原视图上下文并对 `view.LastStop` 做 `*session.TurnStop` 独立值拷贝，保留等待期间的改名、模型、项目和侧栏属性 |

`sidebar/sessions/entry.go · submitSessionDBWrite` 必须向调用方报告 `DBWriter.Submit` 拒收；存在 `DBWriter` 时无头同步路径（`!rt.HasDispatch()`）同样经 `DBWriter` + `rt.FlushDB()` 保序，仅在无 `DBWriter` 时按无队列路径处理。置顶、未读、归档、重命名和停止代管在拒收时走各自的失败收尾。仅对本次仍有效的乐观变更恢复旧值，或者在串行队列可用时重读。重命名释放 `Saving`。提交成功后已发生的新操作由对应代际保护。删除项不接受字段补丁，失败回包也不可创建摘要。已有接口不具备代际标志时，只给确有并发写入的业务操作增加按 ID 的版本号，放在对应宿主，删除时清理。通知由发起动作或成功回包唯一负责，迁移 `patchSessionSummary` 时逐项保留原有的 `DomainSidebar` 刷新，避免同一阶段重复发布。

### 3.3 工作树和聊天目录

- `shell/turnctl/controller.go · prepareTurnWorkspaceForTurn` 与 `shell/sessionctl/worktree_archive.go` 的恢复回包仅合并实际落库的 `ProjectID / CWD`。保留 `PrepareTurnWorkspace` 的真实返回值、归档代际、模型权限重算、活动工作区及目录通知。项目已切换、会话删除或重新归档后，旧回包不得覆盖新的归属。
- 将 `shell/turnctl/chat_workspace.go` 与 `shell/turnhost/delivery_undo.go` 中重复的目录补写条件归入 `shell/turnhost/sessionops/session_state.go · ApplyPersistedChatWorkspace`。仅当会话仍存在、未归属项目、原 CWD 为空、目标非空且存储已确认时写入，返回是否实际写入。两处调用分别保留原有通知职责。
- `finalizeTurnChatWorkspace` 返回已持久化目录与错误。`shell/turnctl/turn_runner.go` 消费错误，`persistSessionChatWorkspaceOnTouch` 同样处理实际读盘与写库失败。空目录按现有生命周期回收。错误时不发布虚假 CWD，已完成的模型回复只结清一次。竞争写入项目归属时应在存储串行写入临界区内复核空目录条件，复用 `internal/core/session/export.go` 的摘要更新机制，普通 `SetCWD` 仍用于显式切换目录。两条自动补写路径调用同一个条件更新入口 `Store.SetChatWorkspaceIfEmpty(ctx context.Context, sessionID, cwd string) (Summary, bool, error)`。复用 `internal/core/session/store.go` 中 `updateSummary` 的 `ExecWrite`、`readSummaryOn` 与 `updateSummaryStatement` 机制，只有前置条件成立才执行 UPDATE，保持 JSON 和关系投影同步。已存在目录或已有项目时返回原摘要、false 和 nil，目标缺失和读写错误向上返回。`chat_workspace_test.go` 同步接收新结果并覆盖被拒分支。

### 3.4 创建、发轮、补载与回滚

每条创建路径分别记录本次是否新增摘要、是否新增视图、实例指针和需恢复的旧值。失败按获得资源的逆序补偿。删除持久记录只允许创建方针对本次未受理的新建 ID 发起。数据库补偿用脱离已取消请求、具备独立超时的上下文，失败连同主错误报告并触发可用的权威重读。创建成功后的 UI 补载按 ID 去重，旧补载不得复活已确认删除的会话。

| 生产位置 | 受理和补偿规则 |
| --- | --- |
| `shell/turnctl/turn_lifecycle.go · adoptDraftForTurn / adoptDraft` | 用原草稿指针登记正式 ID，保留待发项、插话顺序、计划模式、浏览器池和面板过继。先复核生命周期与 ID 冲突，再提交。已接管同一指针的重复调用无二次落盘或开窗。已切走时只接管原目标，主窗当前 ID 为空且仍属于原草稿时才替换历史空槽。取消与 UI 提交互斥，旧回调不能删已归属其他活实例的记录 |
| `shell/turnhost/sessionops/session_actions.go · ForkAtMessageFor` | 存储分叉成功后仅登记一次，保留预设继承、分叉事件、目标打开和附件恢复。任何失败或 `lifeCtx` 取消退出路径均须复位 `win.Confirms.ForkingSession` 并提示；若来源会话视图已释放/已删除或分叉目标已被删除则丢弃晚到 UI 登记，对来源已删场景用独立超时上下文回收刚生成的孤儿分叉记录，删库失败报告并触发重读 |
| `shell/sessionctl/scheduled_status.go · StartScheduledSessionOnUI` | 复用已存在视图。新行插首位，已有行记录原值并只应用本次启动需要的字段。拒启按 ID 撤销本次新增，已有行只恢复本次仍在生效的字段。保留 `ErrUndoBusy`。取消发生在启动受理后时保留会话与运行引用 |
| `shell/turnhost/plan_mode.go · BuildPlanSessionLauncher` | 继承来源权限、引擎与模型，缺失绑定即报错。保留取消与 UI 提交的原子竞争。受理过程中所有查找按 ID，仅在 `startTurn` 受理成功后执行主窗切换/发布 `OpenSession`（避免拒启前提前改写历史、面板作用域、源草稿或误发 `session.opened`）；若仍发生切换后回滚则同步撤销本次视图、摘要、权限和 `SpawnedReports` 登记，恢复来源窗格、草稿、历史与活动快照（新活动目标优先）。实际模型与引擎落库改经 `DBWriter` 串行调用 `SetModelThinkingAndHarness` 并检查错误；已发轮后同步失败只报告与对账 |
| `shell/turnctl/send_session.go · SendToSession` | 原有空目标解析、模型和忙碌守卫通过后才取得视图，拒收仅摘除本次新建实例。使用真实受理结果返回 |
| `shell/turnctl/collab_queue.go · deliverCollabQueueItem` | 校验父子关系、归档、目标模型和视图可用性后复用相同的视图登记。未受理保留来源与附件，受理后再清来源。相同父会话和队列项只受理一次，清理失败随后只补清原消息，保护复用 ID 的新消息 |
| `shell/pluginops/collab/subsessions.go · BindCapextDeps / StartSubsessionTurn`、`host.go · WakeCollabSessionOnUI`、`shell/turnctl/queue_scheduler.go · DeliverBackgroundBatchToView` | 创建回调与首帧补载共用 ID 去重。已有子会话不接受过期整行覆盖。将 `DeliverBackgroundBatchToView`（含 `StewardDeps` 及 `shell/plugin_slots_wire.go` 装配）改为返回 `bool` 透传 `sendMessageToViewWithDeliveryCore` 真实受理结果，并在 `sendMessageToViewWithDeliveryCore` 补齐 `view.Disposed` 拦截。启动或唤醒复用同一视图，拒启按真实返回值归还批次并标记 `Disposed` 后 `DetachSessionView` 摘除本次临时取得的视图。`OnSessionDeleted` 是创建补偿回调，按本次创建 ID 清理，不能重复触发正式用户删除链；主线程回调先查 `v := a.Views[sid]`，仅当 `v != nil` 且未启动活跃轮次（`v.Cancel == nil`）时先置 `v.Disposed = true` 再调 `DetachSessionView(sid, v)`，禁止无条件强摘已运行的活视图（若已存在活跃轮次则拒绝误摘并留待对账）。`internal/plugin/runtime/capext/worktree_collab_subsessions.go · Launch` 的建库补偿须区分删库成功和失败，保留原错误码及补偿错误，删除失败时对账；严禁在已满额（20/20）的 `capext` 新建文件，可抽离辅助迁入同包 `worktree_collab_subsessions_collab.go`（395 行）以守住 650 行红线 |
| `shell/turnhost/collab_child_panes.go`、`shell/pluginops/collab/native_deps.go` | `CollabVerifyChildOwnership` 在任何状态写入前验证实际父会话和来源插件归属，延续 `allowRebind` 的父目标集合和受信任务账本语义：当 `v.PluginID` 为 `plume.side-chat` 时要求会话归属 `plume.side-chat`；为 `plume.subagents` 时要求会话归属 `plume.subagents` 或命中有效 `TaskLedger` 归属记录且拒绝明确归属其他插件（如 `plume.ssh`、`plume.side-chat`）的会话；无头夹具 `v.PluginID` 为空时仍校验真实父会话且拒绝显式归属冲突。存储命中且通过校验后才补齐摘要和视图。账本不能凭空生成数据库摘要。核对真实插件发起、委托与侧聊路径的 Owner 语义，以原能力授权的会话归属为准，不能将展示插件 ID 直接等同于执行者。去掉跨层 `ensureView` 回调，保留首次渲染、侧聊引用及子智能体审批冒泡 |
| `shell/pluginops/ssh/native_deps.go · ensureAssistantSession / sendAssistantPrompt` | 复用 SSH Owner 的隐藏助手，首次创建追加到末尾。无存储的独立宿主沿用内存会话契约。有存储而创建失败时报告错误，禁止伪造成功记录。拒绝发轮时保留原助手窗格草稿及焦点，区分已处理事件和实际发轮 |
| `shell/pluginops/capabilities/steward.go · PostMessage` | 延续能力授权、代管归属和 UI 调度。非法目标、失效宿主或不可用视图拒绝投递，消费 `DeliverBackgroundBatchToView` 真实 `bool` 返回值：被拒时返回真实错误（`posted: false`）并对本次临时新建视图标记 `Disposed` 后 `DetachSessionView`，合法请求保留来源标记。审批必须人工确认的边界继续由原审批入口执行 |

### 3.5 存储与关联资源

`internal/core/session/schema.go` 维持当前 v6。业务主键为 `sessions.id`，`parent_id` 的父子语义由现有会话树删除逻辑负责。真实删除后 `records`、`queue`、`media_refs`、`drafts`、`native_ui_states` 按会话外键级联，`draft_chunks` 跟随 `drafts` 删除。保留 `spend` 账本和其他会话的媒体引用。归档、加载失败、窗口关闭、拒收既有会话均不得触发会话级联删除。磁盘提交失败保留可恢复的本地状态并报告，已提交删除不得被晚到的选择、工作树、标题或重读回包恢复。


## 4. 写入门禁与新增字段提醒

扩展 [现有并发门禁](scripts/ci/check-app-concurrency.sh) 的 **Rule 5**，规则组数仍为 8。使用 [Go AST 检查器](scripts/ci/lib/app_concurrency_ast.go.tmpl) 与 [独立夹具](scripts/ci/lib/test_app_concurrency.py)。沿用 `pre-commit`、`make check-fast` 和 `make check` 接线、缓存及隔离根目录机制。本轮保留完整 4.1 强制判定（含同包读回调与辅助函数追踪）与 4.2 非阻断新增字段提醒，同时严格限定在 4.1(6) 边界内控制单文件增量；后续若在 Rule 5 之外继续扩展重型静态分析，须将检查器改为多文件模板目录编译而非继续堆叠单文件。规则与示例同步到 [并发规范](spec/tech/app-concurrency.md) 和 [规则索引](spec/index.md)。

### 4.1 强制判定

1. 在 `inspectStateAppStruct` 收集三个真实字段的声明位置。将 `currentIDTargets / checkCurrentIDWrites` 合并到同一次写入检查中，原 `CurrentID` 的诊断、例外范围及反例逐个保留。生产 `App` 或三项受保护字段缺失时明确报错，独立正例夹具须具备三项声明。生产文件按现有扫描范围覆盖 `internal/app/**`，不按当前平台丢弃其他平台源文件。仅本条跳过 `_test.go`，原测试结构门禁继续执行。
2. 先用 AST 找候选，再复用 `appImports` 和 `go/types`。每个候选包一次取 `Uses / Defs / Selections / Types`，字段按声明位置归属，局部标识符按对象身份追踪。现有导入器除 `internal/app` 外额外只读索引 `plume/internal/core/session`（使其解析 `session.Summary` 的字段、6 个值方法与指针接收者方法，如 `UnmarshalJSON`，不将其作为违规扫描目标），消除 `App.Sessions` 元素退化为 `types.Invalid` 导致的指针/值方法分辨盲区，仍不依赖其余第三方或外部包均可解析。部分类型不可用时沿基表达式找到已确认的 `App` 字段，内置调用按实际对象、标准库函数（`slices / sort / maps` 等）按真实导入路径与选择器解析。无法确认的疑似受保护写入报文件、位置与原因；对已能确认接收者并非 `state.App` 的独立结构体同名字段（即便其字段类型引用外部包），直接放行且不误报为未解析写入。独立结构体的同名字段要有放行证据。
3. 授权精确到包、指针接收者、方法及其接收者对象。`CurrentID` 只允许 `(*App).CommitActiveSession`。`Sessions` 只允许第 2.1 节四个变更方法写对应该接收者的字段。`Views` 只允许 `AttachSessionView` 登记及按需初始化、`DetachSessionView` 删除，以及 2.2 所述 `newApp` 空字面量。`EnsureSessionView` 复用登记原语。普通同名函数、其他接收者、嵌套匿名函数、其他 App 对象均不能继承授权。检查 `ReplaceSessionList` 的生产调用点，限制在两个权威发布入口，包括方法值取得。任何生产写入不得按整个文件或包豁免。
4. 检查普通、复合、多目标、`range` 左值、`++/--`、字段初始化、取址、索引和成员路径。`Sessions` 的切片重绑、索引替换、字段写入、`&a.Sessions`、`&a.Sessions[i]`、对受保护元素调用可修改它的指针方法都要拦截。`Views` 的映射重绑、元素登记、删除、整体清空都要拦截。`v := a.Views[id]` 后操作 `v.Loading` 等视图字段仍按既有主线程与业务规则检查。
5. 追踪同函数赋值、短声明、括号、解引用、类型别名、可保留底层存储的转换、子切片、闭包捕获和分支汇合。局部别名在真实重绑定后按新来源更新，同名遮蔽按作用域区分。`append` 的首参、`copy` 的目的、`delete / clear` 的集合，以及 `slices.Delete / DeleteFunc / Insert / Replace / Compact / CompactFunc / Reverse / Sort / SortFunc / SortStableFunc`、`sort.Slice / SliceStable`、`maps.Copy / DeleteFunc` 等原地操作按实际写入位置识别。`copy` 的来源、`append` 的只读展开参数、`slices.Clone / maps.Clone` 的独立外层及新建集合可合法使用。浅复制仍共享的指针按只读借用处理。
6. 对仓库已有的 `sessions() / views()` 读回调、借用字段和直接将集合传给同包辅助函数的路径，按结构体字段对象、原赋值表达式与同包函数体确认来源，覆盖被调方原地改写。复用现有同包调用与闭包解析，给递归访问设置已访集合。不能按名称全局封禁 `sessions` 或 `views`。不承诺通用跨包间接调用、反射、`unsafe` 或任意接口的全程序别名证明。跨包借用、容器再包装和嵌套指针写入列入人工变更审查，禁止通过它们绕过所有权。复现出新绕行时增加独立反例再精确收紧。
7. 拦截信息含仓库相对文件、行列、真实字段、操作与推荐方法。例如 `state.App.Views 禁止直接 delete，请通过 DetachSessionView 按实例摘除，正式删除由 CleanupDeletedSessions 编排`。同一违规去重，输出稳定排序。既有错误退出码、空扫描保护、缓存安全和 `PLUME_CHECK_ROOT` 隔离测试全部保留。

### 4.2 新增共享字段提示

- 用同一检查器解析当前 `state.App` 声明及 Git 对照版本的 `internal/app/state/app.go`，以具名字段集合差集为准，逐个展开多字段声明。切换判定以 `CI` 环境变量为准：`CI` 为空（本地扫描与提交钩子）以 `HEAD` 对工作树；`CI` 非空（提交态 CI）以 `HEAD^1`（支持显式基线环境变量覆写以覆盖多提交推送场景）对本次检出。同步为 `.github/workflows/ci.yml` 的 `verify` 任务 `actions/checkout@v4` 补齐 `fetch-depth: 0`（与同文件 `macos-race` 及 `release.yml` 一致），避免默认浅克隆导致 `HEAD^1` 恒不可用。使用 Git 只读命令（显式 `-C` 扫描根）按参数读取固定路径，仅在扫描根本身是 Git 仓库顶层时比较；非 Git 临时夹具静默跳过 Git 对比，不向常规自测刷噪音。提示只描述实际扫描的两份源码差异。新字段、改名后的新名称各提示一次，字段移动行号、排序、注释、删除不提示。
- 固定将 `WARN [APP_FIELD]`、新增字段名、相对位置及核对提醒（真实读者、所属模块、写入规则和失败恢复）输出至 `stdout`。提示不影响成功退出码，也不能掩盖硬错误。限定读取上述单个 Git 文件。扫描根为 Git 顶层但缺少对照对象（如空仓或浅克隆）时输出提示不可用的原因，继续执行完整硬门禁。独立夹具只使用自身输入，不得回读开发者工作区。新增规则自测用内存中的前后源码验证差集，可在隔离测试仓库验证 Git 集成。
- `scripts/ci/check-fast.sh` 和 `scripts/ci/check.sh` 沿用成功任务日志。`.githooks/pre-commit` 在现有并发任务回收处仅为成功的 `check-concurrency` 输出匹配的 `WARN [APP_FIELD]` 行（筛选命令带 `|| true` 兼容 `set -euo pipefail`，无匹配时成功）。复用已有任务结果，禁止重复扫描。保持所有失败传播与默认触发范围。

### 4.3 门禁反例与正例

`test_app_concurrency.py` 的最小夹具按真实跨包结构在 `internal/core/session` 声明 `Summary`（含只读值方法与指针接收者方法），并在 `state.App` 补齐 `Sessions` 与三项受保护字段。下列组内每种语法单独编号、独立运行。反例只包含一个故意越界点。反例必须因预期字段和操作触发，语法错误、错误包、错误规则、空扫描和构建失败均不能充当命中。

| 组 | 必须覆盖 |
| --- | --- |
| R5 会话列表 | 整表、元素、`Pinned`、动态新增的摘要字段、对受保护元素调用指针方法、取址、`range`、多赋值、`append`、覆盖式 `copy`、`clear`、子切片重排、`slices.DeleteFunc`、标准库重命名导入 |
| R5 视图表 | 非空初始化、重绑、按键插入、覆盖、`delete`、`clear`、`maps.Copy` 目的、局部 map 别名、闭包捕获的别名 |
| R5 来源 | 嵌入提升、显式 `.App`、接收者别名、链式局部别名、分支汇合、返回借用集合的读回调、同包写辅助函数、伪造同名方法、授权函数中的其他接收者、未解析疑似写入 |
| R5 合法路径 | 真实授权操作、空构造、读取、调用 `Summary` 值方法、遍历、比较、`len`、同名独立结构、同名遮蔽、局部重绑、独立结果排序、复制源、视图内部字段、插件私有集合、只读辅助函数 |
| 字段提醒 | 单字段、多字段、改名、重排、无差异、缺少历史对象、`CI` 切 `HEAD^1`、非 Git 隔离夹具静默跳过、提醒与硬错误并存，核对可见文本（`stdout`）和退出码 |

## 5. 验收执行规程

### 5.1 先取证，后实施

1. 以实施时的工作树为准，记录提交、已有未提交差异与未跟踪宿主文件。按 [项目入口](AGENTS.md) 读取命中规范。对照本表用 `rg` 复扫富文本之外的全部 Go 文件与脚本模板，核对新增调用者、方法值、测试夹具和跨包借用。遇到并行重命名按实际符号追踪，保留既有工作。
2. 复现每个目标缺陷。业务反例先证明旧路径会丢状态、重复登记或误清。新增 AST 反例先证明能命中预期差异。记录原有门禁自测用例全集与失败列表。重点对照 `TestPhase3CSteeredQueueClearedOnStopAndTurnEndNoDuplicateSend`、`TestLongReplyChunkVirtualizationAndStreamingPromotion` 和 `TestComposerBusyDeliverySteerVsFollowUpAndCmdEnter`，以实施时重跑结果为准；不设历史失败豁免（`V011 / Z005` 仍须全绿），实跑中任何失败均须先定位根因并修复，否则对应清单项保持未勾选且不得签收。用隔离数据、通道屏障、受控 UI 调度和有界等待。禁止降低断言、延长超时掩盖竞态或以最后一次通过抹掉失败记录。
3. 在同一工作区完成集合操作、全部调用者、测试和门禁的单次切换。执行清旧扫描，再跑包测试、机器门禁、竞态和隐藏 E2E。每项记录相对证据名、实际用例、退出码、断言观测值和对应源码版本。证据存仓库外，本文只保存脱敏索引。

### 5.2 单元和集成

下列为必须具备的场景。新增断言优先追加到对应包现有测试文件，复用现有 harness 与真实临时 SQLite。每个编号至少有一个可单独定位的 Go 测试或命名子测试，文末登记用例全名。已有用例必须实际命中并保留原断言。

| 编号 | 必须证明的行为 |
| --- | --- |
| U01 | `state` 列表接管、空成功结果、首尾插入、重复 ID、空 ID、失效位置、缺行补丁、改 ID 被拒、嵌套指针隔离、批量稳定删除及修订号 |
| U02 | `state` nil map、新建、同指针重复、异指针冲突、ID 不匹配、失效对象、过期摘除、重复摘除与草稿空 ID 隔离 |
| U03 | `sessionctl` 旧重读与新增、删除、置顶及模型写入交错，只有最新快照发布。读取失败、写队列关闭、选择失败、重读过程中切换窗格，旧回包不能污染新状态 |
| U04 | 侧栏及项目字段相互交错，置顶、未读、归档、标题、停止代管、移动与模型回包互不覆盖。模拟队列拒收、数据库失败和连续两次移动。检查界面最终值、库内值、提示、刷新范围与次数 |
| U05 | `sessionctl` 新旧视图交错加载。旧成功、旧失败、已释放、队列并入、计划模式变化、正式删除、归档、无头清理及重复回调逐一断言 |
| U06 | 自动聊天目录补写和项目移动交错，数据库内按条件写入。写失败、非空原目录、空目录、目标已删及工作树恢复迟到均不得伪造归属 |
| U07 | `turnctl` 草稿转正、换项目、换窗、重复回包、取消、原指针冲突、待发与插话只持久化一次。拒绝发送只清新实例，原输入和已有视图保留 |
| U08 | 定时任务与计划交接分别注入缺少模型、拒启、列表首位变化、目标视图换代和受理前后取消。核对旧摘要、权限、活动窗格、报告追踪、运行引用及数据库孤儿数 |
| U09 | 协作创建、首帧补载、启动、失败补偿和删除交错。错父、错 Owner、旧实例、停用、只读及越权目标均零越界修改。有效侧聊和子智能体的审批归属正确 |
| U10 | SSH 助手复用、无库宿主、真实建库失败和拒收留稿。Steward 合法批次来源、无效会话、无调度器、人工审批不可越权 |
| U11 | 队列在视图替换、落库失败、并发转交、迟到回滚、同 ID 新消息及目标拒收下不重复投递。核对 `QueueOpGen`、附件、文件引用和底层队列 |
| U12 | 同一临时库建立父子、独立会话、共享媒体、草稿块和账本。归档前后及删除前后 `PRAGMA foreign_key_check` 均为零行，`user_version=6`。删除后逐表按目标 ID 计数为零，保留会话与账本结果正确。注入删除失败后可对账及重试 |

按仓库根目录执行。以 `-json` 的 `Package / Test / Action` 核对命中、跳过和失败。每次捕获原命令退出码。命令里的 `./internal/app/shell/turnhost/...` 含 `sessionops`，`pluginops/...` 含五个宿主。

```bash
GOWORK=off go test -trimpath=false -count=1 -json ./internal/app/state ./internal/app/chat/modelmenu ./internal/app/sidebar/sessions ./internal/app/sidebar/projects ./internal/app/settings/storage ./internal/core/session
GOWORK=off go test -trimpath=false -count=1 -json ./internal/app/shell/sessionctl ./internal/app/shell/turnctl ./internal/app/shell/turnhost/... ./internal/app/shell/pluginops/... ./internal/plugin/runtime/capext
GOWORK=off go test -trimpath=false -count=1 -json -run '^(TestSidebarMenuRenameUnreadCopyArchiveDelete|TestSessionMoveKeepsCWDBlocksRunningArchiveKeepsRunningAndDeleteDescendants|TestPerSessionModelAndEffortMemoryRetrySwitchConfirmAndCmdKProject|TestDeleteAllArchivedCleansPopoutPanelsAndCancelsRunning|TestScheduledTaskUndoRejectionCleansEmptySessionAndPreservesFastFail|TestCollabM2DeleteTreeAndArchiveCascade|TestCollabM2ApprovalBubblingClaimAndReleaseHeadless|TestPlan09WorktreeLifecyclePermissionDiffCommentsAndPluginDisabled|TestPlan10ScenarioBSideChatQuotePanelAndDispatchToParentQueue|TestBrowserDraftAdoptContextSnapshotAndPoliteReveal|TestPanelBrowserContextSendDraftAdoptAndSwitchedAway|TestPluginLifecycleBoundaryReloadDisableReEnableAndExit|TestBuiltinViewRoundTrip|TestProtectedApprovalAndStewardBlockMustAskHuman|TestStewardRespondApprovalBlocksEscalationAndDataDir)$' ./internal/app/shell
GOWORK=off make test-shell
```

根包筛选要求 15 个顶层用例全部 PASS，全部子场景完成。分片全量另计，任何分片超时或失败均保留未勾选。UI 用例在现有检查点验证 `Untracked()`、`StaticEffects()` 为空，并保持既有帧预算。附加回归锚点见清单。新增改动包必须加入实际执行范围。

### 5.3 机器门禁与竞态

```bash
GOWORK=off bash scripts/ci/check-app-concurrency.sh --self-test
GOWORK=off bash scripts/ci/check-app-concurrency.sh
GOWORK=off bash scripts/ci/check-package-layout.sh
GOWORK=off bash scripts/ci/check-imports.sh
GOWORK=off bash scripts/ci/check-backend-contracts.sh
GOWORK=off python3 scripts/ci/check_builtin_views.py
GOWORK=off make check-fast
GOWORK=off PLUME_RACE_INCLUDE_SHELL=1 make race-changed
GOWORK=off go test -trimpath=false -race -count=3 -json ./internal/app/state ./internal/app/chat/modelmenu ./internal/app/sidebar/sessions ./internal/app/sidebar/projects ./internal/app/shell/sessionctl ./internal/app/shell/turnctl ./internal/app/shell/turnhost/... ./internal/app/shell/pluginops/... ./internal/core/session ./internal/plugin/runtime/capext
```

门禁全部退出 0，硬违规为 0。反例精确命中，原有正反例完整保留。确认实际日志含 Shell 根包和受影响包。增量范围为空或缺包时显式补跑相同范围。将 5.2 根包筛选命令的 `-count=1` 替换为 `-race -count=3` 单独运行，要求 45 次顶层 PASS，无竞态、死锁、超时或漏测。对性能用例单独留存普通构建测量。合入、推送或提 PR 前按仓库规则集中执行一次 `GOWORK=off make check` 与 `GOWORK=off make merge-parity`。未进入该阶段时不提前核销合入项。

### 5.4 真实浏览器、预览及会话交互

在支持 MyGo WebView 的 macOS 环境使用 [builtin_views.py](scripts/e2e/builtin_views.py) 和 [bg_driver.py](scripts/e2e/bg_driver.py)。从本次工作树编译 `-tags=e2e`，只使用临时 `PLUME_MYGO_HOME`、合成会话、隔离测试服务和隐藏窗口。所有交互经进程内驱动，采集窗口自身帧。禁止前台抢焦点、系统按键注入、系统截图及复用个人数据。

扩展现有两处断言并把结果写入各自 `details`，沿用四套验收入口与现有步骤数量。

1. `run_matrix_suite` 的 `keyboard_and_preedit_t07` 在清空测试草稿前，用 `go_home_and_select_session` 从“E2E 干净隔离空白会话”切到“E2E 27视图总控主会话”，再切回。每次重新定位活跃输入框，核对另一个会话未出现原测试文本、原会话恢复完整文本且仅一份。确认切回后重新定位并聚焦当前输入框，清理测试输入并继续原有键盘断言。记录 `draft_isolated` 和 `draft_restored`。此处两个夹具均有 ID，真正的空 ID 项目草稿由 U07 和集成用例验证。
2. `run_preview_suite` 的 `tweak_reset_send` 使用现有合成发送标记。操作前后在只读连接中按 `session_id` 聚合对应的用户消息，按 `internal/core/session/records.go` 的扁平 `records.body` JSON 筛选顶层 `role=user` 且含本次发送标记的记录，排除模型回显。`fixtures.main_sid` 增量为 1，所有其他会话增量为 0。保留模拟模型命中及聊天库检查，记录 `target_user_delta` 和 `other_user_delta`。报告仅写计数，不存正文。发送完成后确认后台任务空闲并复查无重复写入。

```bash
PLUME_STATE_EVIDENCE="$(mktemp -d -t plume-state-e2e)"
GOWORK=off PLUME_E2E_HIDDEN=1 python3 scripts/e2e/builtin_views.py --suite all --out "${PLUME_STATE_EVIDENCE:?}"
```

命令退出 0，`report.json` 的 `suite=all`、`hidden=true`、`boot_probe.visible=false`、总结果及所有套件为 `PASS`。每个步骤必须存在并通过，核对 `server_audit.json` 里的真实请求顺序、`summary.md`、报告引用的各帧文件、有效标志、尺寸及 SHA-256。每次失败保留证据，下次使用全新目录。

| 套件 | 硬断言 |
| --- | --- |
| `views` | `total_entries=expected_entries=passed=27`、`failed=0`，核对 27 个唯一插件与槽位组合的正反例，非网页视图 WebView 数为零 |
| `matrix` | 主题、布局、减弱动效、语言、键盘五项通过。两项新增草稿布尔值均为 true。`T07_M_manual_ime_signoff` 单独记录真实状态，隐藏窗口只核销自动化部分 |
| `browser` | 六步通过。来源 A 页面和 `/api/loaded` 有请求，导航、标签、收藏、缩放、视口与检视正常，弹窗回写生效。拒绝阶段 `/restricted` 为 0，明确允许后可命中。所有来源 `/forbidden` 全程为 0。弹出窗保持隐藏，回嵌销毁，最终 WebView 为 0 |
| `preview` | 三步通过。真实网页注册 `window.plume.tweak`，调参改变 DOM，重置恢复原值，发送命中测试模型且目标入库增量精确。副窗回嵌后销毁，返回原生页 WebView 为 0 |

### 5.5 清旧核对与签收口径

静态清旧需同时满足声明消失、引用消失、最终行为已验证。只扫源码、夹具与有效规范，长期保留的实施文档可出现待删除的标识符。执行下列检索，前两条预期无匹配，`rg` 退出 1。读取或语法错误计失败。第三条输出必须逐处核对生产调用者，别名和方法值以 AST 检查与人工追踪为准。

```bash
rg -n 'EnsureSessionViewOnUI|ensureCollabSessionViewOnUI|ensureAssistantView|\b[Rr]eplaceSessionSummary\b|\bpatchSessionSummary\b|applyPersistedChatWorkspaceOnUI|&[[:alnum:]_.]+[.]Sessions\b' internal/app -g '*.go' -g '!**/*_test.go'
rg -n '\b(currentIDTargets|checkCurrentIDWrites|currentIDField)\b' scripts/ci/lib/app_concurrency_ast.go.tmpl
rg -n '\b(ReplaceSessionList|InsertSessionSummary|PatchSessionSummary|RemoveSessionSummaries|EnsureSessionView|AttachSessionView|DetachSessionView|SessionListRevision|ApplyPersistedChatWorkspace|SetChatWorkspaceIfEmpty)\b' internal -g '*.go'
```

签收前按以下顺序反向追踪。检索未命中仅能证明相应拼写消失，每条路径还需要运行时证据。

| 从结果反推 | 必须排除的反例 | 对应证据 |
| --- | --- | --- |
| 删除后列表与磁盘一致 | 删除前开始的重读晚于删除完成，旧列表复活目标或丢失新行 | U03、U05、U12 |
| 同一会话只有一个活视图 | 首帧补载与创建回调交错，旧加载失败误删新视图 | U02、U05、U09 |
| 发轮受理准确 | 取消晚于受理、拒启前列表重排、失败补偿遇到数据库错误 | U07、U08、U11 |
| 改动只落在原目标 | 回流期间移动项目、停止代管、修改标题或切换窗格 | U04、U06、U10、E2E matrix 和 preview |
| 未授权路径零副作用 | 错父、错误宿主归属、旧代际触发视图挂载、越权审批 | U09、U10、E2E browser |
| 新功能按自然方式扩展 | 搜索和独立集合误报，新增摘要字段或局部别名越界写漏报 | 4.3 独立夹具、G 组 |

对照实施前工作树核实所有删除项。复查 `git diff --check`、`git diff --stat` 和未跟踪文件，确认项目现有变更完整。按下列清单原地核销，每项追加 `｜证据：相对报告名#用例或步骤`。同一报告允许多条精确引用。未执行、失败、被跳过、零匹配或证据缺失的条目留空并在行末写明原因。收尾时核对每个编号唯一，分别给出总数、通过数、待核销数。本文永久留存。

## 6. 原子级可核销清单

共 213 项。F 组 24 项，S 组 14 项，M 组 48 项，G 组 23 项，U 组 12 项，T 组 40 项，J 组 15 项，V 组 29 项，Z 组 8 项。U 组对应第 5.2 节新增场景，T、J 组是必须保留且逐个核对的现有测试。

### 6.1 必须物理删除的旧文件、旧表与旧依赖

- [x] F001 旧生产文件删除集合为 ∅。逐个核对 3.1 至 3.4 中保留其他职责的文件，所有被替代实现从原处物理删除。｜证据：evidence/audit-static.md#F001；evidence/z004-final-diff.txt#diff-stat
- [x] F002 旧测试及脚本文件删除集合为 ∅。核对所有受影响夹具已迁移、原行为断言有对应测试。｜证据：evidence/audit-static.md#F002；evidence/z004-final-diff.txt#diff-stat
- [x] F003 旧数据库表删除集合为 ∅。核对无删表脚本、无新表及无历史数据清理任务。｜证据：evidence/audit-static.md#F003；evidence/v009-group1.json#TestU12SQLiteIntegrityArchiveDeleteFailureAndRetry
- [x] F004 旧持久列、外键和索引删除集合为 ∅。核对 `CurrentSchemaVersion`、DDL 与迁移链差异为零。｜证据：evidence/audit-static.md#F004；evidence/v009-group1.json#TestU12SQLiteIntegrityArchiveDeleteFailureAndRetry
- [x] F005 旧 Go 模块依赖删除集合为 ∅。核对双模块清单、校验和文件及包依赖边，零新增第三方依赖。｜证据：evidence/audit-static.md#F005；evidence/v005-imports.txt#check-imports
- [x] F006 删除 `sidebar/sessions` 对 `&a.Sessions` 和 `*[]session.Summary` 的可写借用。｜证据：evidence/audit-static.md#F006；evidence/z001-z003-rg.txt#Z001；evidence/wave2-domain-migrator-review.md#F006
- [x] F007 删除 `sidebar/projects` 对 `&a.Sessions` 和 `*[]session.Summary` 的可写借用。｜证据：evidence/audit-static.md#F007；evidence/z001-z003-rg.txt#Z001；evidence/wave2-domain-migrator-review.md#F007
- [x] F008 删除 `sidebar/sessions.view.patchSessionSummary` 原始行指针写入实现。｜证据：evidence/audit-static.md#F008；evidence/z001-z003-rg.txt#Z001；evidence/wave2-domain-migrator-review.md#F008
- [x] F009 删除 `sidebar/sessions.view.replaceSessionSummary` 整行替换实现。｜证据：evidence/audit-static.md#F009；evidence/z001-z003-rg.txt#Z001；evidence/wave2-domain-migrator-review.md#F009
- [x] F010 删除 `sidebar/sessions.ReplaceSessionSummary` 导出入口和所有调用。｜证据：evidence/audit-static.md#F010；evidence/z001-z003-rg.txt#Z001；evidence/wave2-domain-migrator-review.md#F010
- [x] F011 删除 `sidebar/projects.view.replaceSessionSummary` 字段及其装配闭包。｜证据：evidence/audit-static.md#F011；evidence/z001-z003-rg.txt#Z001；evidence/wave2-domain-migrator-review.md#F011
- [x] F012 删除 `sessionctl.Controller.sessionRow` 返回底层元素地址的实现及全部调用。｜证据：evidence/audit-static.md#F012；evidence/wave2-session-turn-review.md#F012
- [x] F013 删除 `turnctl.applyPersistedChatWorkspaceOnUI` 和 `delivery_undo.go` 重复的原地 CWD 写循环。｜证据：evidence/audit-static.md#F013；evidence/z001-z003-rg.txt#Z001；evidence/wave2-session-turn-review.md#F013；evidence/wave2-plugin-host-review.md#F013
- [x] F014 删除 `turnctl.Controller.ensureCollabSessionViewOnUI` 及其调用。｜证据：evidence/audit-static.md#F014；evidence/z001-z003-rg.txt#Z001；evidence/wave2-session-turn-review.md#F014
- [x] F015 删除 `collab.Host.EnsureSessionViewOnUI` 及其调用。｜证据：evidence/audit-static.md#F015；evidence/z001-z003-rg.txt#Z001；evidence/wave2-plugin-host-review.md#F015
- [x] F016 删除 `ssh.Host.ensureAssistantView` 及其调用。｜证据：evidence/audit-static.md#F016；evidence/z001-z003-rg.txt#Z001；evidence/wave2-plugin-host-review.md#F016
- [x] F017 删除 `mountOwnedChildPane / CollabVerifyChildOwnership` 的 `ensureView` 参数和内部转发。｜证据：evidence/audit-static.md#F017；evidence/wave2-plugin-host-review.md#F017
- [x] F018 删除 `CollabSideChatChildPair / CollabSubagentChildBuilder` 的 `ensureView` 参数与两处原生依赖闭包。｜证据：evidence/audit-static.md#F018；evidence/wave2-plugin-host-review.md#F018
- [x] F019 删除 `plan_mode.go` 两处按首行回滚和按首行修改模型的逻辑。｜证据：evidence/audit-static.md#F019；evidence/wave2-plugin-host-review.md#F019
- [x] F020 删除 `currentIDTargets` 和 `checkCurrentIDWrites` 独立扫描路径，原检查合入同一规则。｜证据：evidence/audit-static.md#F020；evidence/z001-z003-rg.txt#Z002；evidence/wave1-ast-gate-review.md#F020
- [x] F021 删除 `currentIDField` 单字段追踪成员，三个声明位置统一采集。｜证据：evidence/audit-static.md#F021；evidence/z001-z003-rg.txt#Z002；evidence/wave1-ast-gate-review.md#F021
- [x] F022 删除 `sessionctl/scheduled_status.go` 中仅供原列表搜索与删除使用的 `slices` 导入。｜证据：evidence/audit-static.md#F022；evidence/wave2-session-turn-review.md#F022
- [x] F023 删除 `turnhost/collab_child_panes.go` 中仅供原有的子会话查重使用的 `slices` 导入。｜证据：evidence/audit-static.md#F023；evidence/wave2-plugin-host-review.md#F023
- [x] F024 删除迁移后未使用的 import、方法值、测试辅助及不再真实存在的许可边。核对无同名兼容文件、类型别名、旧签名转发及备用实现。｜证据：evidence/audit-static.md#F024；evidence/v005-imports.txt#check-imports；evidence/v006-backend-contracts.txt#check-backend-contracts

### 6.2 集合与并发边界

- [x] S001 在 `state/app.go` 定义主线程私有列表修订号并明确两个集合的借用语义。｜证据：evidence/audit-static.md#S001；evidence/wave1-core-state-review.md#S001；evidence/v003-ast-scan.txt#WARN-APP_FIELD-sessionListRevision
- [x] S002 在 `state/session_collections.go` 落地 `ReplaceSessionList`，只接管可信完整列表。｜证据：evidence/audit-static.md#S002；evidence/v009-group1.json#TestSessionSummaryCollectionsAndRevision
- [x] S003 落地 `InsertSessionSummary`，按 ID 去重并遵守调用方指定的位置。｜证据：evidence/audit-static.md#S003；evidence/v009-group1.json#TestSessionSummaryCollectionsAndRevision
- [x] S004 落地 `PatchSessionSummary`，校验身份且隔离嵌套引用。｜证据：evidence/audit-static.md#S004；evidence/wave1-core-state-review.md#Pointer-Isolation；evidence/v009-group1.json#TestSessionSummaryCollectionsAndRevision
- [x] S005 落地 `RemoveSessionSummaries`，稳定过滤且释放尾部引用。｜证据：evidence/audit-static.md#S005；evidence/v009-group1.json#TestSessionSummaryCollectionsAndRevision
- [x] S006 落地 `SessionListRevision` 并逐项核对修订推进条件。｜证据：evidence/audit-static.md#S006；evidence/v009-group1.json#TestSessionSummaryCollectionsAndRevision
- [x] S007 `FindSession` 与变更入口共用按 ID 定位逻辑，读取不泄露底层行地址。｜证据：evidence/audit-static.md#S007；evidence/v009-group1.json#TestSessionSummaryCollectionsAndRevision
- [x] S008 落地 `AttachSessionView`，冲突不替换现有实例。｜证据：evidence/audit-static.md#S008；evidence/v009-group1.json#TestSessionViewOwnershipAndDraftIsolation
- [x] S009 落地 `EnsureSessionView`，查找、新建、默认值和所有权返回值正确。｜证据：evidence/audit-static.md#S009；evidence/v009-group1.json#TestSessionViewOwnershipAndDraftIsolation
- [x] S010 落地 `DetachSessionView`，按 ID 与指针双重核对。｜证据：evidence/audit-static.md#S010；evidence/v009-group1.json#TestSessionViewOwnershipAndDraftIsolation
- [x] S011 核对 `shell.newApp` 空映射初始化的唯一例外和无头 nil map 行为。｜证据：evidence/audit-static.md#S011；evidence/wave2-session-turn-review.md#S011；evidence/v002-ast-selftest.txt#R5q12-views-nonempty-init-in-newapp
- [x] S012 核对 `CommitActiveSession` 发布顺序和所有调用，`CurrentID` 硬约束完整。｜证据：evidence/audit-static.md#S012；evidence/v003-ast-scan.txt#check-app-concurrency
- [x] S013 核对空会话、草稿转正、分屏、独立窗口和 `DraftTarget` 项目身份。｜证据：evidence/audit-static.md#S013；evidence/v009-group1.json#TestSessionViewOwnershipAndDraftIsolation；evidence/v009-group2.json#TestU07DraftAdoptConflictIdempotenceAndSendRejection
- [x] S014 核对全部异步回调只捕获必要值，主线程提交前复核目标、代际和运行时生命周期。｜证据：evidence/audit-static.md#S014；evidence/v013-race-3x.json#18-pkgs-0-race

### 6.3 生产入口逐项迁移

- [x] M001 `shell.Run` 启动读取成功才发布列表，读取失败走真实错误流。｜证据：evidence/wave2-session-turn-review.md#shell-run；evidence/audit-static.md#ReplaceSessionList；evidence/v011-test-shell.txt#549-tests
- [x] M002 `ReloadSessions` 复核重读代际、查询错误（出错即报告退出，不自动重排）、选择修订和列表修订，拒收明确报错。｜证据：evidence/wave2-session-turn-review.md#session_nav；evidence/v009-group2.json#TestU03SessionReloadSelectionInterleaveAndFailure
- [x] M003 `ShowSession` 只为首次加载登记视图并启动后台读取。｜证据：evidence/wave2-session-turn-review.md#session_nav；evidence/v009-group2.json#TestU05SessionViewLoadLifecycleDeleteArchiveAndHeadless
- [x] M004 `applyLoadedSession` 拦截过期成功与失败回包，按实例摘除失败视图。｜证据：evidence/wave2-session-turn-review.md#session_nav；evidence/v009-group2.json#TestApplyLoadedSessionIgnoresDisposedView；evidence/v009-group2.json#TestU05SessionViewLoadLifecycleDeleteArchiveAndHeadless
- [x] M005 `CleanupDeletedSessions` 去重、释放和摘除真实删除的视图，并同步清理 `selectionWrites` 与 `SidebarProj` 移动代际。｜证据：evidence/wave2-session-turn-review.md#session_remove；evidence/v009-group2.json#TestCleanupDeletedSessions；evidence/v009-group2.json#TestU05SessionViewLoadLifecycleDeleteArchiveAndHeadless
- [x] M006 `removeDeletedSessions` 保留历史、折叠、悬浮和代际清理，只过滤一次集合。｜证据：evidence/wave2-domain-migrator-review.md#M006；evidence/v009-group1.json#TestU04SidebarDBWriterRejectionFailureRecoveryAndStaleGens
- [x] M007 `deleteSessionWithOptions / deleteSessionTreeAsync` 核对立即清理、磁盘额外子项、失败重读、删除期间快照竞争和工作区清理顺序。｜证据：evidence/audit-static.md#M007；evidence/wave2-domain-migrator-review.md#M007；evidence/v009-group1.json#TestU04SidebarDeleteTreeFIFODiskChildrenAndHeadlessSerialization；evidence/v011-test-shell.txt#549-tests
- [x] M008 `settings/storage` 的 `executePurgeSessions`、`deleteAllArchivedSessions` 与 `settings_storage_dialogs.go · confirmBatchDeleteArchivedSessions` 三条清理统一走 `DBWriter` FIFO，拒收复位忙碌态，经实际返回 ID 收尾并提交后失效在途旧重读。｜证据：evidence/wave2-domain-migrator-review.md#M008；evidence/v009-group1.json#TestU04StorageThreeBatchDeletePathsFIFOAndReloadInvalidation；evidence/v009-group1.json#TestU04StorageThreeBatchDeletePathsDBWriterRejectionResetsBusyFlags
- [x] M009 `sidebar/sessions/entry.go` 绑定当前列表、修改和删除方法值。｜证据：evidence/wave2-domain-migrator-review.md#M009；evidence/audit-static.md#F006
- [x] M010 `sidebar_session.go` 两处只读遍历获取当前列表。｜证据：evidence/wave2-domain-migrator-review.md#M010；evidence/v003-ast-scan.txt#check-app-concurrency
- [x] M011 `sidebar_session_tree.go` 取当前列表，排序只改独立结果。｜证据：evidence/wave2-domain-migrator-review.md#M011；evidence/v003-ast-scan.txt#check-app-concurrency
- [x] M012 `sidebar_session_thread.go` 子树收集及归档确认使用当前列表与局部补丁。｜证据：evidence/wave2-domain-migrator-review.md#M012；evidence/v009-group1.json#TestU04SidebarFieldInterleavingNoOverwriteAndNotifyCounts
- [x] M013 `submitSessionDBWrite` 反馈拒收并核对所有调用者的失败收尾，无头有 `DBWriter` 时经 `DBWriter` + `FlushDB` 保序。｜证据：evidence/audit-static.md#M013；evidence/v009-group1.json#TestU04SidebarDBWriterRejectionFailureRecoveryAndStaleGens；evidence/v009-group1.json#TestU04SidebarDeleteTreeFIFODiskChildrenAndHeadlessSerialization
- [x] M014 `setSessionPinned` 乐观值、确认、拒收和失败只处理置顶属性。｜证据：evidence/wave2-domain-migrator-review.md#M014；evidence/v009-group1.json#TestU04SidebarFieldInterleavingNoOverwriteAndNotifyCounts；evidence/v009-group1.json#TestU04SidebarDBWriterRejectionFailureRecoveryAndStaleGens
- [x] M015 `setSessionUnreadWithToast` 只处理未读属性与匹配反馈。｜证据：evidence/wave2-domain-migrator-review.md#M015；evidence/v009-group1.json#TestU04SidebarFieldInterleavingNoOverwriteAndNotifyCounts；evidence/v009-group1.json#TestU04SidebarDBWriterRejectionFailureRecoveryAndStaleGens
- [x] M016 `setSessionArchived` 保持归档通知、子树处理和运行中会话的生命周期。｜证据：evidence/wave2-domain-migrator-review.md#M016；evidence/v009-group1.json#TestArchiveAndDeleteFallbackPublishEventsWithoutDoubleEmit；evidence/v009-group1.json#TestArchiveClearsCurrentSessionWithoutStoppingTurn
- [x] M017 `submitSessionRenameFor` 同步及异步路径仅合并标题和手改标记，补齐按 ID 代际并在删除时清理。｜证据：evidence/wave2-domain-migrator-review.md#M017；evidence/v009-group1.json#TestU04SidebarFieldInterleavingNoOverwriteAndNotifyCounts；evidence/v009-group1.json#TestU04SidebarDBWriterRejectionFailureRecoveryAndStaleGens
- [x] M018 `ApplyAutoTitle` 与 `turnctl/engine_bridge.go · ApplyEngineSessionTitle` 尊重手动标题和等待期间的其他修改，视图身份校验不因 nil map 短路。｜证据：evidence/wave2-domain-migrator-review.md#M018；evidence/wave2-session-turn-review.md#engine_bridge；evidence/v009-group2.json#TestLateAutoTitlePreservesNewerSessionFields
- [x] M019 `stopSessionSteward` 补齐按 ID 代际并在删除时清理，成功只合并代管归属并刷新原目标。｜证据：evidence/wave2-domain-migrator-review.md#M019；evidence/v009-group1.json#TestU04SidebarFieldInterleavingNoOverwriteAndNotifyCounts；evidence/v009-group1.json#TestU04SidebarDBWriterRejectionFailureRecoveryAndStaleGens
- [x] M020 `sidebar/projects/entry.go` 绑定当前列表和摘要补丁。｜证据：evidence/wave2-domain-migrator-review.md#M020；evidence/audit-static.md#F007
- [x] M021 `projects_popovers.go` 项目菜单读取当前列表。｜证据：evidence/wave2-domain-migrator-review.md#M021；evidence/v003-ast-scan.txt#check-app-concurrency
- [x] M022 `projects_workspace.go` 项目移动与归档遍历迁移，保留 CWD、忙碌拒绝及连续移动顺序。｜证据：evidence/wave2-domain-migrator-review.md#M022；evidence/v009-group1.json#TestU04ProjectMoveConsecutiveInterleavedRejectionAndFailure；evidence/v010-shell-j15.json#TestSessionMoveKeepsCWDBlocksRunningArchiveKeepsRunningAndDeleteDescendants
- [x] M023 `SaveSelection / enqueueSelection` 捕获旧值，成功提交后才执行乐观修改。｜证据：evidence/wave2-session-turn-review.md#session_selection；evidence/v009-group2.json#TestU03SessionReloadSelectionInterleaveAndFailure
- [x] M024 `finishSelection` 独立确认模型与档位，拒绝过期回包并完成重发守卫。｜证据：evidence/wave2-session-turn-review.md#session_selection；evidence/v009-group2.json#TestFastModelAndThinkingSwitchPersistsFinalSelectionInOrder；evidence/v009-group2.json#TestFailedSelectionRestoresLastCommitAndKeepsOtherFields
- [x] M025 `chat/modelmenu/entry.go` 通过相同摘要入口应用 `ModelChange`。｜证据：evidence/wave2-domain-migrator-review.md#M025；evidence/v009-group1.json#TestU04ModelMenuFallbackUsesPatchSessionSummaryAndPreservesOtherFields
- [x] M026 `ApplyTruncatedHistory`（含 `revert_files.go` 调用方）只更新截断相关字段及原视图上下文，对 `view.LastStop` 做值拷贝。｜证据：evidence/wave1-core-state-review.md#Pointer-Isolation；evidence/wave2-plugin-host-review.md#M026；evidence/v009-group2.json#TestApplyTruncatedHistoryPatchesSummaryAndClonesStop
- [x] M027 `prepareTurnWorkspaceForTurn` 只合并已确认的工作目录和项目。｜证据：evidence/wave2-session-turn-review.md#M027；evidence/v009-group2.json#TestU06ChatWorkspaceConditionalPersistAndWorktreeStaleReject
- [x] M028 `worktree_archive.go` 恢复回流复核操作代际、是否删除和归档意图。｜证据：evidence/wave2-session-turn-review.md#worktree_archive；evidence/v009-group2.json#TestHandleWorktreeArchiveRapidArchiveRestoreDeletePreventsStaleResurrection；evidence/v009-group2.json#TestU06WorktreeArchiveLateRestoreGuardsProjectSwitchAndFields
- [x] M029 `Store.SetChatWorkspaceIfEmpty` 在存储写临界区内复核空项目和空目录再写。｜证据：evidence/wave1-core-state-review.md#Storage-Rollback；evidence/v009-group1.json#TestSetChatWorkspaceIfEmptyAndConcurrentMoveRace
- [x] M030 `sessionops.ApplyPersistedChatWorkspace` 统一内存条件与成功标志。｜证据：evidence/wave1-core-state-review.md#M030；evidence/v009-group2.json#TestApplyPersistedChatWorkspace
- [x] M031 `finalizeTurnChatWorkspace / runTurnInBackground` 处理持久化错误并正确结清回复。｜证据：evidence/wave2-session-turn-review.md#chat_workspace；evidence/v009-group2.json#TestU06ChatWorkspaceConditionalPersistAndWorktreeStaleReject
- [x] M032 `chat_workspace_test.go` 切换返回值及 `sessionops` 的共享目录操作，保留空目录回收和成功落库断言。｜证据：evidence/wave2-session-turn-review.md#M032；evidence/v009-group2.json#TestTurnChatWorkspacePreparePersistAndEmptyCleanup
- [x] M033 `persistSessionChatWorkspaceOnTouch` 使用同一条件更新并按实际变化通知。｜证据：evidence/wave2-plugin-host-review.md#M033；evidence/v009-group2.json#TestPersistSessionChatWorkspaceOnTouchM033
- [x] M034 `adoptDraftForTurn / adoptDraft` 接管同一指针，队列、面板、历史与窗格只迁移一次。｜证据：evidence/wave2-session-turn-review.md#adoptDraft；evidence/v009-group2.json#TestU07DraftAdoptConflictIdempotenceAndSendRejection；evidence/v009-group2.json#TestAdoptDraftPersistsPendingQueueAndReplacesHistory
- [x] M035 `ForkAtMessageFor` 分叉登记、预设、草稿和失败/`lifeCtx` 取消收尾正确，来源已删时丢弃 UI 登记并回收孤儿记录。｜证据：evidence/wave1-core-state-review.md#M035；evidence/v009-group2.json#TestForkAtMessageForConvergenceAndOrphanCleanup
- [x] M036 `StartScheduledSessionOnUI` 记录本次新建资源并按 ID 回滚。｜证据：evidence/wave2-session-turn-review.md#scheduled_status；evidence/v009-group2.json#TestU08StartScheduledSessionRollbackHeadShiftAndViewSwap
- [x] M037 `BuildPlanSessionLauncher` 响应取消、权限继承与模型绑定（经 `DBWriter` 落盘查错），发轮受理后再切换主窗，拒启无残余视图、历史、草稿、面板与报告登记。｜证据：evidence/wave2-plugin-host-review.md#M037；evidence/v009-group2.json#TestPlanHandoffU08CompensationModelSyncAndViewGeneration
- [x] M038 `SendToSession` 拒收时只撤回临时新建视图。｜证据：evidence/wave2-session-turn-review.md#send_session；evidence/v009-group2.json#TestSendToSessionValidationDeliveryModesAndDirectAcceptance；evidence/v009-group2.json#TestU07DraftAdoptConflictIdempotenceAndSendRejection
- [x] M039 `deliverCollabQueueItem` 保留父子验证、受理和只补清语义。｜证据：evidence/wave2-session-turn-review.md#collab_queue；evidence/v009-group2.json#TestA003TransferCollabQueueItemValidationAttachmentsAndCleanupRetry；evidence/v009-group2.json#TestU11QueueViewSwapPersistFailTransferAndTargetReject
- [x] M040 `collab.BindCapextDeps` 创建成功、缺失补载与 `OnSessionDeleted` 创建补偿按同一身份规则处理（仅对 `v.Cancel == nil` 的未启轮视图先置 `Disposed` 再 `DetachSessionView`）。｜证据：evidence/wave2-plugin-host-review.md#M040；evidence/audit-static.md#DetachSessionView；evidence/v009-group2.json#TestCollabSubsessionLifecycleCompensationAndWakeU09
- [x] M041 `capext.DefaultCollabSubsessionCoordinator.Launch` 保留 LIFO、真实补偿错误及存储一致性，不新增 `capext` 文件（辅助迁入 `worktree_collab_subsessions_collab.go`）且全文件 ≤ 650 行。｜证据：evidence/wave1-core-state-review.md#M041；evidence/audit-static.md#capext-20-20；evidence/v009-group2.json#TestCollabSubsessionLaunchDeleteRollbackFailurePreservesErrorAndReconciles
- [x] M042 `StartSubsessionTurn`、`WakeCollabSessionOnUI` 与 `DeliverBackgroundBatchToView`（返回 `bool`、拦 `Disposed`）复用并检查目标视图，拒启摘除临时新建视图。｜证据：evidence/wave2-session-turn-review.md#DeliverBackgroundBatchToView；evidence/wave2-plugin-host-review.md#M042；evidence/v009-group2.json#TestCollabSubsessionLifecycleCompensationAndWakeU09
- [x] M043 `CollabVerifyChildOwnership` 先按精确 `Owner` 规则核实父会话与插件归属再补载，拒绝路径不污染主状态。｜证据：evidence/wave2-plugin-host-review.md#M043；evidence/v009-group2.json#TestCollabVerifyChildOwnershipU09
- [x] M044 `collab/native_deps.go` 侧聊和子智能体均使用最终窗格构造签名。｜证据：evidence/wave2-plugin-host-review.md#M044；evidence/audit-static.md#F018
- [x] M045 `ssh/native_deps.go` 登记及复用隐藏助手，区分独立宿主、落库失败与发送拒收。｜证据：evidence/wave2-plugin-host-review.md#M045；evidence/v009-group2.json#TestSSHAssistantStoreFailureDisposedReuseAndSendRejectU10；evidence/v009-group2.json#TestHostNativeDepsAssistantSessionPromptCleanupAndExport
- [x] M046 `capabilities.Steward.PostMessage` 复用视图入口、消费 `DeliverBackgroundBatchToView` 真实受理结果并在拒收时摘除临时视图，保留真实授权和错误反馈。｜证据：evidence/wave2-plugin-host-review.md#M046；evidence/v009-group2.json#TestStewardPostMessageValidationRejectionAndViewLifecycleU10；evidence/v009-group2.json#TestStewardBoundariesClaimStopAndRequestResolution
- [x] M047 核对 `Queue` 在加载、释放、转正、协作同步、调度、持久化与回滚时的每个写入点，记录对应业务入口与代际条件。｜证据：evidence/audit-static.md#M047；evidence/v009-group2.json#TestU11QueueViewSwapPersistFailTransferAndTargetReject
- [x] M048 将 `desktop/media/entry.go` 切为 `views` 闭包读，核对 `desktop/media`、`desktop/overlays`、`desktop/bridge`、`panel/frame`、`panel/files`、`settings`、`chat` 无集合回写和热路径整表复制。｜证据：evidence/audit-static.md#M048；evidence/wave2-domain-migrator-review.md#M048；evidence/v009-group1.json#TestU04MediaReadsLiveViewsClosureAfterMapInitAndDetach

### 6.4 门禁实现、反例与新功能验证

- [x] G001 `check-app-concurrency.sh` 更新 Rule 5 用途说明，复用当前构建缓存、退出码与隔离根目录。｜证据：evidence/wave1-ast-gate-review.md#G001；evidence/v002-ast-selftest.txt#SEC-unsafe-cache-fallback
- [x] G002 `app_concurrency_ast.go.tmpl` 对三个字段一次定位、单包一次类型检查、`appImports` 额外只读索引 `internal/core/session` 区分值方法与指针方法，原 `CurrentID` 诊断与命中范围完整。｜证据：evidence/wave1-ast-gate-review.md#G002；evidence/v002-ast-selftest.txt#POS-R5-reads-value-methods-iter-cmp-len；evidence/v002-ast-selftest.txt#R5p05-sessions-elem-ptr-method
- [x] G003 补齐 `test_app_concurrency.py` 的跨包 `internal/core/session.Summary` 与状态夹具，保留每条原有正反例。｜证据：evidence/v002-ast-selftest.txt#209-cases-PASS；evidence/wave1-ast-gate-review.md#G003
- [x] G004 核对授权到方法和接收者对象，伪造同名方法、嵌套函数和其他对象不能写。｜证据：evidence/v002-ast-selftest.txt#R5r12-origin-forged-plain-func；evidence/v002-ast-selftest.txt#R5r18-origin-nested-closure-in-authorized；evidence/v002-ast-selftest.txt#R5r19-origin-other-receiver-in-authorized；evidence/v002-ast-selftest.txt#R5r20-origin-forged-value-recv-commit
- [x] G005 核对 `ReplaceSessionList` 的生产调用和方法值只出现在两处权威入口。｜证据：evidence/v002-ast-selftest.txt#R5r14-origin-replace-list-unauthorized-call；evidence/v002-ast-selftest.txt#R5r15-origin-replace-list-method-value；evidence/audit-static.md#ReplaceSessionList
- [x] G006 逐例验证整表、索引、字段、复合赋值、多赋值、range、初始化、取址及指针修改。｜证据：evidence/v002-ast-selftest.txt#R5p01-R5p12
- [x] G007 逐例验证视图表新增、覆盖、删除、清空和非空初始化。｜证据：evidence/v002-ast-selftest.txt#R5q01-R5q13
- [x] G008 逐例验证追加、复制目的、原地过滤、排序、替换、去重和 map 写入。｜证据：evidence/v002-ast-selftest.txt#R5p13-R5p24；evidence/v002-ast-selftest.txt#R5q07-R5q08
- [x] G009 逐例验证别名链、解引用、提升字段、切片共享、闭包捕获和分支汇合。｜证据：evidence/v002-ast-selftest.txt#R5r01-R5r05；evidence/v002-ast-selftest.txt#R5r21-R5r28
- [x] G010 逐例验证同包借用回调和辅助函数越界写入。｜证据：evidence/v002-ast-selftest.txt#R5r06-R5r11
- [x] G011 逐例验证独立同名类型、作用域遮蔽、别名重绑和复制结果可正常修改。｜证据：evidence/v002-ast-selftest.txt#POS-R5-independent-same-name-struct-and-external-fields；evidence/v002-ast-selftest.txt#POS-R5-shadowing-and-local-rebind；evidence/v002-ast-selftest.txt#POS-R5-independent-copy-sort-and-sources
- [x] G012 逐例验证合法读取、只读函数、视图内部状态和所有授权写入。｜证据：evidence/v002-ast-selftest.txt#POS-R5-reads-value-methods-iter-cmp-len；evidence/v002-ast-selftest.txt#POS-R5-view-internal-fields-and-plugin-private；evidence/v002-ast-selftest.txt#POS-R5-readonly-helpers-and-callbacks
- [x] G013 核对未解析写入、空扫描、缺字段与缺包时的明确诊断，确保无静默放行。｜证据：evidence/v002-ast-selftest.txt#GUARD-empty-internal-app；evidence/v002-ast-selftest.txt#GUARD-missing-state-views；evidence/v002-ast-selftest.txt#R5r16-R5r17
- [x] G014 核对错误包含字段、操作、相对文件行列和真实修复入口，输出排序及去重稳定。｜证据：evidence/v002-ast-selftest.txt#R5q05-views-delete；evidence/wave1-ast-gate-review.md#G014
- [x] G015 验证新增摘要字段的写入自动受保护，新增读取功能无须登记或改门禁。｜证据：evidence/v002-ast-selftest.txt#R5p22-sessions-dynamic-new-summary-field；evidence/v002-ast-selftest.txt#POS-R5-reads-value-methods-iter-cmp-len
- [x] G016 验证新增独立模块私有状态与普通局部 UI 字段自然通过。｜证据：evidence/v002-ast-selftest.txt#POS-R5-view-internal-fields-and-plugin-private；evidence/v002-ast-selftest.txt#POS-R5-independent-same-name-struct-and-external-fields
- [x] G017 验证 `App` 新字段、改名、多字段声明、重排、缺少历史对象、`CI` 切 `HEAD^1` 与非 Git 夹具静默跳过的提示行为（固定 `stdout`）。｜证据：evidence/v002-ast-selftest.txt#FIELD-single-added-to-FIELD-non-git-silent-skip
- [x] G018 验证新增字段提醒和硬违规同现时，硬错误仍返回非零。｜证据：evidence/v002-ast-selftest.txt#FIELD-warn-and-hard-error-coexist
- [x] G019 核对 `.githooks/pre-commit` 成功日志中的字段提醒可见（无匹配不失败），失败日志与拦截行为完整。｜证据：evidence/wave1-ast-gate-review.md#G019
- [x] G020 核对 `check-fast.sh`、`check.sh` 与 `.github/workflows/ci.yml`（`verify` 补齐 `fetch-depth: 0`）均展示提醒，夹具与真实仓库相互隔离。｜证据：evidence/v008-check-fast.txt#WARN-APP_FIELD；evidence/z005-make-check.txt#WARN-APP_FIELD；evidence/wave1-ast-gate-review.md#G020
- [x] G021 同步 `spec/tech/app-concurrency.md` 的责任范围、执行命令、读写正反例及别名覆盖边界。｜证据：evidence/wave1-ast-gate-review.md#G021；evidence/audit-static.md#Wave1-spec
- [x] G022 同步 `spec/index.md` 的 Rule 5 路由描述。｜证据：evidence/wave1-ast-gate-review.md#G022；evidence/audit-static.md#Wave1-spec
- [x] G023 人工复审跨包借用、嵌套指针、动态调用与新功能扩展，逐项给出检索证据。｜证据：evidence/audit-static.md#G023

### 6.5 新增场景与存量断言

- [x] U01 列表与修订号全部断言通过。｜证据：evidence/v009-group1.json#TestSessionSummaryCollectionsAndRevision；evidence/v009-v010-anchor-index.md#U01
- [x] U02 视图实例与所有权全部断言通过。｜证据：evidence/v009-group1.json#TestSessionViewOwnershipAndDraftIsolation；evidence/v009-v010-anchor-index.md#U02
- [x] U03 重读与选择交错全部断言通过。｜证据：evidence/v009-group2.json#TestU03SessionReloadSelectionInterleaveAndFailure；evidence/v009-v010-anchor-index.md#U03
- [x] U04 侧栏和项目字段并发、拒收及恢复全部断言通过。｜证据：evidence/v009-group1.json#TestU04SidebarFieldInterleavingNoOverwriteAndNotifyCounts；evidence/v009-group1.json#TestU04SidebarDBWriterRejectionFailureRecoveryAndStaleGens；evidence/v009-group1.json#TestU04SidebarDeleteTreeFIFODiskChildrenAndHeadlessSerialization；evidence/v009-group1.json#TestU04ProjectMoveConsecutiveInterleavedRejectionAndFailure；evidence/v009-group1.json#TestU04StorageThreeBatchDeletePathsFIFOAndReloadInvalidation；evidence/v009-group1.json#TestU04StorageThreeBatchDeletePathsDBWriterRejectionResetsBusyFlags；evidence/v009-group1.json#TestU04ModelMenuFallbackUsesPatchSessionSummaryAndPreservesOtherFields；evidence/v009-group1.json#TestU04MediaReadsLiveViewsClosureAfterMapInitAndDetach
- [x] U05 加载、正式清理和归档生命周期全部断言通过。｜证据：evidence/v009-group2.json#TestU05SessionViewLoadLifecycleDeleteArchiveAndHeadless；evidence/v009-v010-anchor-index.md#U05
- [x] U06 目录条件写入与工作树迟到回流全部断言通过。｜证据：evidence/v009-group1.json#TestSetChatWorkspaceIfEmptyAndConcurrentMoveRace；evidence/v009-group2.json#TestApplyPersistedChatWorkspace；evidence/v009-group2.json#TestPersistSessionChatWorkspaceOnTouchM033；evidence/v009-group2.json#TestU06ChatWorkspaceConditionalPersistAndWorktreeStaleReject；evidence/v009-group2.json#TestU06WorktreeArchiveLateRestoreGuardsProjectSwitchAndFields
- [x] U07 草稿转正、切换和拒收全部断言通过。｜证据：evidence/v009-group2.json#TestU07DraftAdoptConflictIdempotenceAndSendRejection；evidence/v009-v010-anchor-index.md#U07
- [x] U08 定时启动与计划交接补偿全部断言通过。｜证据：evidence/v009-group2.json#TestU08StartScheduledSessionRollbackHeadShiftAndViewSwap；evidence/v009-group2.json#TestPlanHandoffU08CompensationModelSyncAndViewGeneration
- [x] U09 协作补载、权限及补偿全部断言通过。｜证据：evidence/v009-group2.json#TestCollabVerifyChildOwnershipU09；evidence/v009-group2.json#TestCollabSubsessionLifecycleCompensationAndWakeU09；evidence/v009-group2.json#TestCollabSubsessionLaunchDeleteRollbackFailurePreservesErrorAndReconciles
- [x] U10 SSH 与 Steward 的成功、错误和拒绝场景通过。｜证据：evidence/v009-group2.json#TestSSHAssistantStoreFailureDisposedReuseAndSendRejectU10；evidence/v009-group2.json#TestStewardPostMessageValidationRejectionAndViewLifecycleU10
- [x] U11 队列并发、代际与附件完整性全部断言通过。｜证据：evidence/v009-group2.json#TestU11QueueViewSwapPersistFailTransferAndTargetReject；evidence/v009-v010-anchor-index.md#U11
- [x] U12 临时库外键、逐表行数、账本和失败重试全部断言通过。｜证据：evidence/v009-group1.json#TestU12SQLiteIntegrityArchiveDeleteFailureAndRetry；evidence/v009-v010-anchor-index.md#U12

### 6.6 存量单元与集成锚点，逐条核销

- [x] T001 `TestReloadSessionsPreservesNewerSelectionsAndRefreshesOtherFields` 实际执行并通过。｜证据：evidence/v009-group2.json#TestReloadSessionsPreservesNewerSelectionsAndRefreshesOtherFields；evidence/v009-v010-anchor-index.md#T001
- [x] T002 `TestReloadSessionsKeepsLatestRequestedSnapshot` 实际执行并通过。｜证据：evidence/v009-group2.json#TestReloadSessionsKeepsLatestRequestedSnapshot；evidence/v009-v010-anchor-index.md#T002
- [x] T003 `TestReloadSessionsReadsAfterPendingSelectionWrites` 实际执行并通过。｜证据：evidence/v009-group2.json#TestReloadSessionsReadsAfterPendingSelectionWrites；evidence/v009-v010-anchor-index.md#T003
- [x] T004 `TestFastModelAndThinkingSwitchPersistsFinalSelectionInOrder` 实际执行并通过。｜证据：evidence/v009-group2.json#TestFastModelAndThinkingSwitchPersistsFinalSelectionInOrder；evidence/v009-v010-anchor-index.md#T004
- [x] T005 `TestFailedSelectionRestoresLastCommitAndKeepsOtherFields` 实际执行并通过。｜证据：evidence/v009-group2.json#TestFailedSelectionRestoresLastCommitAndKeepsOtherFields；evidence/v009-v010-anchor-index.md#T005
- [x] T006 `TestApplyLoadedSessionIgnoresDisposedView` 实际执行并通过。｜证据：evidence/v009-group2.json#TestApplyLoadedSessionIgnoresDisposedView；evidence/v009-v010-anchor-index.md#T006
- [x] T007 `TestApplyLoadedSessionMergesConcurrentQueueAndRespectsPlanModeRev` 实际执行并通过。｜证据：evidence/v009-group2.json#TestApplyLoadedSessionMergesConcurrentQueueAndRespectsPlanModeRev；evidence/v009-v010-anchor-index.md#T007
- [x] T008 `TestCleanupDeletedSessions` 实际执行并通过。｜证据：evidence/v009-group2.json#TestCleanupDeletedSessions；evidence/v009-v010-anchor-index.md#T008
- [x] T009 `TestOnSessionArchivedOrDeletedUniqueExecutionChain` 实际执行并通过。｜证据：evidence/v009-group2.json#TestOnSessionArchivedOrDeletedUniqueExecutionChain；evidence/v009-v010-anchor-index.md#T009
- [x] T010 `TestHandleWorktreeArchiveRapidArchiveRestoreDeletePreventsStaleResurrection` 实际执行并通过。｜证据：evidence/v009-group2.json#TestHandleWorktreeArchiveRapidArchiveRestoreDeletePreventsStaleResurrection；evidence/v009-v010-anchor-index.md#T010
- [x] T011 `TestArchiveAndDeleteFallbackPublishEventsWithoutDoubleEmit` 实际执行并通过。｜证据：evidence/v009-group1.json#TestArchiveAndDeleteFallbackPublishEventsWithoutDoubleEmit；evidence/v009-v010-anchor-index.md#T011
- [x] T012 `TestArchiveClearsCurrentSessionWithoutStoppingTurn` 实际执行并通过。｜证据：evidence/v009-group1.json#TestArchiveClearsCurrentSessionWithoutStoppingTurn；evidence/v009-v010-anchor-index.md#T012
- [x] T013 `TestLateAutoTitlePreservesNewerSessionFields` 实际执行并通过。｜证据：evidence/v009-group2.json#TestLateAutoTitlePreservesNewerSessionFields；evidence/v009-v010-anchor-index.md#T013
- [x] T014 `TestTurnChatWorkspacePreparePersistAndEmptyCleanup` 实际执行并通过。｜证据：evidence/v009-group2.json#TestTurnChatWorkspacePreparePersistAndEmptyCleanup；evidence/v009-v010-anchor-index.md#T014
- [x] T015 `TestPrepareTurnWorkspacePersistFailureAndRetryReusesWorktree` 实际执行并通过。｜证据：evidence/v009-group2.json#TestPrepareTurnWorkspacePersistFailureAndRetryReusesWorktree；evidence/v009-v010-anchor-index.md#T015
- [x] T016 `TestDraftIsolationBySessionAndProject` 实际执行并通过。｜证据：evidence/v009-group2.json#TestDraftIsolationBySessionAndProject；evidence/v009-v010-anchor-index.md#T016
- [x] T017 `TestUpdateSessionDraftMirrorsPopoutWithoutTakingFocus` 实际执行并通过。｜证据：evidence/v009-group1.json#TestUpdateSessionDraftMirrorsPopoutWithoutTakingFocus；evidence/v009-v010-anchor-index.md#T017
- [x] T018 `TestAdoptDraftPersistsPendingQueueAndReplacesHistory` 实际执行并通过。｜证据：evidence/v009-group2.json#TestAdoptDraftPersistsPendingQueueAndReplacesHistory；evidence/v009-v010-anchor-index.md#T018
- [x] T019 `TestAdoptDraftPlanModeNotClearedByDisposedOrReplacedDraft` 实际执行并通过。｜证据：evidence/v009-group2.json#TestAdoptDraftPlanModeNotClearedByDisposedOrReplacedDraft；evidence/v009-v010-anchor-index.md#T019
- [x] T020 `TestFirstTurnInvalidatedAdoptDoesNotMutateReplacedOrDisposedDraft` 实际执行并通过。｜证据：evidence/v009-group2.json#TestFirstTurnInvalidatedAdoptDoesNotMutateReplacedOrDisposedDraft；evidence/v009-v010-anchor-index.md#T020
- [x] T021 `TestFirstTurnAdoptTimeoutFailsCleanlyWithoutRunningTools` 实际执行并通过。｜证据：evidence/v009-group2.json#TestFirstTurnAdoptTimeoutFailsCleanlyWithoutRunningTools；evidence/v009-v010-anchor-index.md#T021
- [x] T022 `TestFirstTurnStopAfterDraftAdoptFinishesOnceAndKeepsSession` 实际执行并通过。｜证据：evidence/v009-group2.json#TestFirstTurnStopAfterDraftAdoptFinishesOnceAndKeepsSession；evidence/v009-v010-anchor-index.md#T022
- [x] T023 `TestSendToSessionValidationDeliveryModesAndDirectAcceptance` 实际执行并通过。｜证据：evidence/v009-group2.json#TestSendToSessionValidationDeliveryModesAndDirectAcceptance；evidence/v009-v010-anchor-index.md#T023
- [x] T024 `TestBuildPlanSessionLauncherWritesSpawnedFromMetaAndReportBack` 实际执行并通过。｜证据：evidence/v009-group2.json#TestBuildPlanSessionLauncherWritesSpawnedFromMetaAndReportBack；evidence/v009-v010-anchor-index.md#T024
- [x] T025 `TestPlanSessionLauncherCancelTimingAtomicOwnership` 实际执行并通过。｜证据：evidence/v009-group2.json#TestPlanSessionLauncherCancelTimingAtomicOwnership；evidence/v009-v010-anchor-index.md#T025
- [x] T026 `TestPlanHandoffInheritsExternalEngineModelAndApprovalTier` 实际执行并通过。｜证据：evidence/v009-group2.json#TestPlanHandoffInheritsExternalEngineModelAndApprovalTier；evidence/v009-v010-anchor-index.md#T026
- [x] T027 `TestPlanHandoffRefusesSilentFallbackWhenExternalEngineUninstalled` 实际执行并通过。｜证据：evidence/v009-group2.json#TestPlanHandoffRefusesSilentFallbackWhenExternalEngineUninstalled；evidence/v009-v010-anchor-index.md#T027
- [x] T028 `TestScheduledLaunchCancelRaceDoesNotDeleteStartedSession` 实际执行并通过。｜证据：evidence/v009-group2.json#TestScheduledLaunchCancelRaceDoesNotDeleteStartedSession；evidence/v009-v010-anchor-index.md#T028
- [x] T029 `TestSubsessionLaunchFailureRollbackAndAttachRuntimeDetach` 实际执行并通过。｜证据：evidence/v009-group2.json#TestSubsessionLaunchFailureRollbackAndAttachRuntimeDetach；evidence/v009-v010-anchor-index.md#T029
- [x] T030 `TestRolePolicyStoreOwnerScopedToolsFailClosed` 实际执行并通过。｜证据：evidence/v009-group2.json#TestRolePolicyStoreOwnerScopedToolsFailClosed；evidence/v009-v010-anchor-index.md#T030
- [x] T031 `TestHostNativeDepsAssistantSessionPromptCleanupAndExport` 实际执行并通过。｜证据：evidence/v009-group2.json#TestHostNativeDepsAssistantSessionPromptCleanupAndExport；evidence/v009-v010-anchor-index.md#T031
- [x] T032 `TestStewardBoundariesClaimStopAndRequestResolution` 实际执行并通过。｜证据：evidence/v009-group2.json#TestStewardBoundariesClaimStopAndRequestResolution；evidence/v009-v010-anchor-index.md#T032
- [x] T033 `TestQueueWriteFailureRollbacksToAuthoritativeSnapshot` 实际执行并通过。｜证据：evidence/v009-group2.json#TestQueueWriteFailureRollbacksToAuthoritativeSnapshot；evidence/v009-v010-anchor-index.md#T033
- [x] T034 `TestQueueWriteFailureOrphanViewDoesNotPolluteActiveDeliveryBus` 实际执行并通过。｜证据：evidence/v009-group2.json#TestQueueWriteFailureOrphanViewDoesNotPolluteActiveDeliveryBus；evidence/v009-v010-anchor-index.md#T034
- [x] T035 `TestQueueDequeueBumpsOpGenPreventsStaleRollbackResurrection` 实际执行并通过。｜证据：evidence/v009-group2.json#TestQueueDequeueBumpsOpGenPreventsStaleRollbackResurrection；evidence/v009-v010-anchor-index.md#T035
- [x] T036 `TestA003TransferCollabQueueItemValidationAttachmentsAndCleanupRetry` 实际执行并通过。｜证据：evidence/v009-group2.json#TestA003TransferCollabQueueItemValidationAttachmentsAndCleanupRetry；evidence/v009-v010-anchor-index.md#T036
- [x] T037 `TestConcurrentTransferConsumesQueueItemOnce` 实际执行并通过。｜证据：evidence/v009-group2.json#TestConcurrentTransferConsumesQueueItemOnce；evidence/v009-v010-anchor-index.md#T037
- [x] T038 `TestBatchDeleteCascadesChildrenAndFiresOnDeleted` 实际执行并通过。｜证据：evidence/v009-group1.json#TestBatchDeleteCascadesChildrenAndFiresOnDeleted；evidence/v009-v010-anchor-index.md#T038
- [x] T039 `TestDeleteTreeCascadeMediaRefCountKeepSpendAndTreeQueries` 实际执行并通过。｜证据：evidence/v009-group1.json#TestDeleteTreeCascadeMediaRefCountKeepSpendAndTreeQueries；evidence/v009-v010-anchor-index.md#T039
- [x] T040 `TestSpendLedger34ColumnsSurvivesDeleteAndTruncate` 实际执行并通过。｜证据：evidence/v009-group1.json#TestSpendLedger34ColumnsSurvivesDeleteAndTruncate；evidence/v009-v010-anchor-index.md#T040

### 6.7 Shell 真实装配集成，逐条核销

- [x] J001 `TestSidebarMenuRenameUnreadCopyArchiveDelete` 实际执行并通过。｜证据：evidence/v010-shell-j15.json#TestSidebarMenuRenameUnreadCopyArchiveDelete；evidence/v014-shell-j15-race-3x.json#3x-PASS
- [x] J002 `TestSessionMoveKeepsCWDBlocksRunningArchiveKeepsRunningAndDeleteDescendants` 实际执行并通过。｜证据：evidence/v010-shell-j15.json#TestSessionMoveKeepsCWDBlocksRunningArchiveKeepsRunningAndDeleteDescendants；evidence/v014-shell-j15-race-3x.json#3x-PASS
- [x] J003 `TestPerSessionModelAndEffortMemoryRetrySwitchConfirmAndCmdKProject` 实际执行并通过。｜证据：evidence/v010-shell-j15.json#TestPerSessionModelAndEffortMemoryRetrySwitchConfirmAndCmdKProject；evidence/v014-shell-j15-race-3x.json#3x-PASS
- [x] J004 `TestDeleteAllArchivedCleansPopoutPanelsAndCancelsRunning` 实际执行并通过。｜证据：evidence/v010-shell-j15.json#TestDeleteAllArchivedCleansPopoutPanelsAndCancelsRunning；evidence/v014-shell-j15-race-3x.json#3x-PASS
- [x] J005 `TestScheduledTaskUndoRejectionCleansEmptySessionAndPreservesFastFail` 实际执行并通过。｜证据：evidence/v010-shell-j15.json#TestScheduledTaskUndoRejectionCleansEmptySessionAndPreservesFastFail；evidence/v014-shell-j15-race-3x.json#3x-PASS
- [x] J006 `TestCollabM2DeleteTreeAndArchiveCascade` 实际执行并通过。｜证据：evidence/v010-shell-j15.json#TestCollabM2DeleteTreeAndArchiveCascade；evidence/v014-shell-j15-race-3x.json#3x-PASS
- [x] J007 `TestCollabM2ApprovalBubblingClaimAndReleaseHeadless` 实际执行并通过。｜证据：evidence/v010-shell-j15.json#TestCollabM2ApprovalBubblingClaimAndReleaseHeadless；evidence/v014-shell-j15-race-3x.json#3x-PASS
- [x] J008 `TestPlan09WorktreeLifecyclePermissionDiffCommentsAndPluginDisabled` 实际执行并通过。｜证据：evidence/v010-shell-j15.json#TestPlan09WorktreeLifecyclePermissionDiffCommentsAndPluginDisabled；evidence/v014-shell-j15-race-3x.json#3x-PASS
- [x] J009 `TestPlan10ScenarioBSideChatQuotePanelAndDispatchToParentQueue` 实际执行并通过。｜证据：evidence/v010-shell-j15.json#TestPlan10ScenarioBSideChatQuotePanelAndDispatchToParentQueue；evidence/v014-shell-j15-race-3x.json#3x-PASS
- [x] J010 `TestBrowserDraftAdoptContextSnapshotAndPoliteReveal` 实际执行并通过。｜证据：evidence/v010-shell-j15.json#TestBrowserDraftAdoptContextSnapshotAndPoliteReveal；evidence/v014-shell-j15-race-3x.json#3x-PASS
- [x] J011 `TestPanelBrowserContextSendDraftAdoptAndSwitchedAway` 实际执行并通过。｜证据：evidence/v010-shell-j15.json#TestPanelBrowserContextSendDraftAdoptAndSwitchedAway；evidence/v014-shell-j15-race-3x.json#3x-PASS
- [x] J012 `TestPluginLifecycleBoundaryReloadDisableReEnableAndExit` 实际执行并通过。｜证据：evidence/v010-shell-j15.json#TestPluginLifecycleBoundaryReloadDisableReEnableAndExit；evidence/v014-shell-j15-race-3x.json#3x-PASS
- [x] J013 `TestBuiltinViewRoundTrip` 实际执行并通过。｜证据：evidence/v010-shell-j15.json#TestBuiltinViewRoundTrip；evidence/v014-shell-j15-race-3x.json#3x-PASS
- [x] J014 `TestProtectedApprovalAndStewardBlockMustAskHuman` 实际执行并通过。｜证据：evidence/v010-shell-j15.json#TestProtectedApprovalAndStewardBlockMustAskHuman；evidence/v014-shell-j15-race-3x.json#3x-PASS
- [x] J015 `TestStewardRespondApprovalBlocksEscalationAndDataDir` 实际执行并通过。｜证据：evidence/v010-shell-j15.json#TestStewardRespondApprovalBlocksEscalationAndDataDir；evidence/v014-shell-j15-race-3x.json#3x-PASS

### 6.8 机器执行与浏览器证据

- [x] V001 已记录实施基准、工作区差异、实际命中的包与重构前反例。｜证据：evidence/v001-baseline.md#baseline；evidence/v001-pre-rg.txt#pre-rg；evidence/v001-pre-ast-selftest.txt#111-pass；evidence/v001-pre-ast-realscan.txt#62-hits；evidence/v001-pre-shell-3tests.json#3-pass
- [x] V002 `check-app-concurrency.sh --self-test` 原有及新增正反例全部按预期通过。｜证据：evidence/v002-ast-selftest.txt#209-cases-exit0
- [x] V003 `check-app-concurrency.sh` 真实扫描硬违规为零。｜证据：evidence/v003-ast-scan.txt#1605-files-0-violations-exit0
- [x] V004 `check-package-layout.sh` 通过文件数、目录扇出及布局约束。｜证据：evidence/v004-layout.txt#230-packages-exit0
- [x] V005 `check-imports.sh` 通过三平台导入墙与零过期边校验。｜证据：evidence/v005-imports.txt#231-packages-0-stale-exit0
- [x] V006 `check-backend-contracts.sh` 通过，无新增存储或后端基线。｜证据：evidence/v006-backend-contracts.txt#B1-B7-zero-exit0
- [x] V007 `check_builtin_views.py` 通过全部清单与绑定检查。｜证据：evidence/v007-builtin-views.txt#27-bindings-exit0
- [x] V008 `make check-fast` 退出 0，任何改动包都具备实际验证记录。｜证据：evidence/v008-check-fast.txt#check-fast-21-pkgs-exit0
- [x] V009 第 5.2 节两组包测试退出 0，所有目标测试已执行。｜证据：evidence/v009-group1.json#7-pkgs-187-tests；evidence/v009-group2.json#11-pkgs-294-tests；evidence/v009-v010-anchor-index.md#summary
- [x] V010 第 5.2 节 Shell 根包 15 个目标全部通过及零跳过。｜证据：evidence/v010-shell-j15.json#15-pass-0-skip；evidence/v009-v010-anchor-index.md#J001-J015
- [x] V011 `make test-shell` 全部分片退出 0。｜证据：evidence/v011-test-shell.txt#549-tests-3-shards-exit0
- [ ] V012 `PLUME_RACE_INCLUDE_SHELL=1 make race-changed` 退出 0，确认实际范围。｜未通过原因：实跑退出码 `rc=2`（全程 0 `DATA RACE`，18/19 包通过；仅 `./internal/app/shell` 中 2 个 120fps 8.33ms 帧预算基准因 TSan `-race` 插桩开销超预算，原断言未放宽：`TestPlan10ScenarioEThousandSubtasksPartialRefreshAnd120FPS` `-race` P95=11.77ms vs 普通构建 P95=1.35ms，`TestPlan13All14PlusExternal120FPSFrameBudget` `-race` P95=9.37ms vs 普通构建 P95=0.81ms），详见 evidence/v012-race-changed.txt#EXIT_CODE=2；evidence/v012-perf-normal-build.txt#EXIT_CODE=0
- [x] V013 第 5.3 节受影响包三轮定向竞态通过。｜证据：evidence/v013-race-3x.json#18-pkgs-1443-pass-0-race
- [x] V014 Shell 根包三轮筛选 45 次顶层通过。｜证据：evidence/v014-shell-j15-race-3x.json#45-pass-0-race
- [x] V015 `scripts/e2e/builtin_views.py` 追加跨会话草稿断言并写入报告。｜证据：evidence/v015-v016-review.md#V015；evidence/v017-v029-e2e-audit.md#V019；evidence/e2e/report.json#keyboard_and_preedit_t07
- [x] V016 `scripts/e2e/builtin_views.py` 追加发送前后逐会话用户记录增量并写入报告。｜证据：evidence/v015-v016-review.md#V016；evidence/v017-v029-e2e-audit.md#V026-V028；evidence/e2e/report.json#tweak_reset_send
- [x] V017 在隔离临时目录执行 `--suite all`，真实主窗隐藏、进程正常退出、总结果通过。｜证据：evidence/v017-e2e-run.txt#EXIT_CODE=0；evidence/v017-v029-e2e-audit.md#V017；evidence/e2e/report.json#boot_probe
- [x] V018 `views` 27 项正反例及非网页零 WebView 核对通过。｜证据：evidence/v017-v029-e2e-audit.md#V018；evidence/e2e/report.json#views
- [x] V019 `matrix` 五项通过，草稿隔离、恢复及人工输入法签收状态据实记录。｜证据：evidence/v017-v029-e2e-audit.md#V019；evidence/e2e/report.json#matrix
- [x] V020 `browser` 核对来源 A 页面加载和真实回报。｜证据：evidence/v017-v029-e2e-audit.md#load_origin_a；evidence/e2e/report.json#load_origin_a
- [x] V021 `browser` 核对导航、标签、收藏、视口、缩放和检视。｜证据：evidence/v017-v029-e2e-audit.md#nav_tabs_tools；evidence/e2e/report.json#nav_tabs_tools
- [x] V022 `browser` 核对弹窗登录回写。｜证据：evidence/v017-v029-e2e-audit.md#popup_window_open_writeback；evidence/e2e/report.json#popup_window_open_writeback
- [x] V023 `browser` 核对拒绝期间来源 B 受限请求为零。｜证据：evidence/v017-v029-e2e-audit.md#cross_origin_deny；evidence/e2e/report.json#cross_origin_deny
- [x] V024 `browser` 核对批准后的真实请求及全程越界请求为零。｜证据：evidence/v017-v029-e2e-audit.md#cross_origin_allow；evidence/e2e/report.json#cross_origin_allow
- [x] V025 `browser` 核对隐藏弹出、回嵌销毁和 WebView 清零。｜证据：evidence/v017-v029-e2e-audit.md#popout_and_cleanup；evidence/e2e/report.json#popout_and_cleanup
- [x] V026 `preview` 核对卡片转面板及真实网页注册。｜证据：evidence/v017-v029-e2e-audit.md#card_to_panel；evidence/e2e/report.json#card_to_panel
- [x] V027 `preview` 核对调参、重置、模型接收、目标增量 1 和其他会话增量 0。｜证据：evidence/v017-v029-e2e-audit.md#tweak_reset_send；evidence/e2e/report.json#tweak_reset_send
- [x] V028 `preview` 核对回嵌和原生页面零 WebView。｜证据：evidence/v017-v029-e2e-audit.md#return_and_zero_webview；evidence/e2e/report.json#return_and_zero_webview
- [x] V029 核对报告、审计事件、摘要和引用帧的完整性、顺序与哈希。｜证据：evidence/v017-v029-e2e-audit.md#V029；evidence/e2e/report.json#77-frames；evidence/e2e/server_audit.json#47-events；evidence/e2e/summary.md#summary

### 6.9 清旧与签收

- [x] Z001 第 5.5 节旧业务符号和行地址扫描无残留。｜证据：evidence/z001-z003-rg.txt#Z001-exit1；evidence/audit-static.md#Z001
- [x] Z002 第 5.5 节旧检查器路径扫描无残留。｜证据：evidence/z001-z003-rg.txt#Z002-exit1；evidence/audit-static.md#Z002
- [x] Z003 新入口生产调用与第 2 至 4 节逐条对应，无闲置接口或相同语义的多套写入。｜证据：evidence/z001-z003-rg.txt#Z003-exit0；evidence/audit-static.md#Z003
- [x] Z004 核对当前工作树的最终差异、未跟踪文件、格式、脱敏和文档链接。｜证据：evidence/z004-final-diff.txt#diff-check-desensitized；evidence/z007-z008-signoff-check.txt#Z004-desensitized
- [x] Z005 合入或推送前 `GOWORK=off make check` 完整通过。｜证据：evidence/z005-make-check.txt#ci-check-exit0
- [x] Z006 合入或推送前 `GOWORK=off make merge-parity` 完整通过。｜证据：evidence/z006-merge-parity.txt#check-merge-parity-exit0
- [x] Z007 逐项核对证据、唯一编号及统计数量，保留全部未完成原因。｜证据：evidence/z007-z008-signoff-check.txt#Z007-213-total-212-pass-1-pending
- [x] Z008 根目录永久保留《Plume共享状态一致性收敛与写入门禁技术实施方案.md》与核销结果。｜证据：evidence/z007-z008-signoff-check.txt#Z008-root-retained
