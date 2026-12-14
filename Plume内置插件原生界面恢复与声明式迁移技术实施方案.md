# Plume 内置插件原生界面恢复与声明式迁移技术实施方案

本文是实施和验收依据，实施完成后保留在项目根目录。执行者按文末清单核销，交付时保留实际结论、测试名和证据索引。未运行、被跳过、缺少环境或只通过静态检查的项目一律留空。

## 1. 交付范围

**本次交付完整恢复 12 个内置插件的界面与交互。** 行为基准为 `c9e681b7` 的实际产品、`internal/app/shell/builtin/` 下的实现及测试。接线基准为已落盘 `Plan 14` 的 `main@6dc16f93` 契约微内核，具体调用方以该提交为准。`usage` 作为另一个内置 HTML 入口同步完成原生化，单独验收。`session-status-cards` 已有声明式会话装饰和设置，纳入回归。内置契约插件总数为 14。

1. 内置插件的复杂 UI 由各插件独立的 Go 前端包直接调用 `mygo/ui` 和 Plume 原生组件，随桌面应用编译。已能完整表达交互的槽位使用 `pkg/uischema` 与 `pluginsurface`。一个槽位实例只有一个渲染所有者。
2. 插件后端继续由 `internal/plugin/runtime` 统一管理。内置走 `RegisterBuiltinContractPlugin` 和 `InMemoryTransport`，外置走经验证的独立 OS 沙箱进程和 LF-JSON。UI 不持有后端服务对象。启用、停用、能力授权、工作区、调度、账本和数据写入各有唯一所有者。
3. 内置插件的页面、设置、菜单、抽屉、工具栏、卡片、导航和审批控件全部由 MyGo 绘制。Browser 和 Preview 仅在展示目标网页或预览制品时使用受控网页视口。该视口内的页面不可访问插件 UI Bridge。
4. 交付以旧版操作结果、连续交互状态、视觉、资源释放和性能共同判定。逐项移植行为断言，禁止仅凭页面能打开、控件数量或代码行数核销。涉及权限的行为同时满足现行安全约束。
5. 后续全量声明化按第 8 节独立核销。本次实现只引入下文已列出的实际依赖、字段和动作。所有切换均一次替换同一槽位的生产者、消费者、测试和注册，物理清除被替代的实现。禁止运行时切换开关、并行注册、失败后转发、旧字段别名和隐藏的第二套页面。

## 2. 工程边界与代码位置

下表中的短路径只用于定位仓库文件。插件目录使用同一相对路径，例如 `vcs/worktree`。

| 位置 | 唯一职责 | 可见依赖 |
|---|---|---|
| `internal/plugin/builtin/` | 业务状态、工具、命令、生命周期、RPC 处理、声明式文档、类型化业务结果 | 标准库和现有 `pkg` 契约，禁止 GUI 与 `plume/internal` |
| `internal/app/state/extensions/views/` | 每个内置插件自己的原生视图、局部交互状态、布局、键盘与动效 | MyGo、`internal/ui`、`internal/infra/locales`、`pkg/pluginapi` 和标准库的纯计算部分 |
| `internal/ui/engines/pluginsurface/` | 声明式控件、文档身份、草稿与通用视图输入类型 | 现有 L2 依赖和 `pkg/uischema`，无插件名、业务 RPC、数据库、L3 导入 |
| `internal/app/shell/pluginui/` | 目录投影、槽位匹配、挂载与回收、受限调用、事件和错误投递 | 复用 `Manager`、`ExternalUIAdapter`、`RuntimeFacade`，不导入具体前端包 |
| `internal/app/shell/` | 在已有 `plugin_runtime_wire.go`、`plugin_slots_wire.go`、`wire_*.go` 绑定插件和宿主能力 | 唯一同时知道具体内置插件身份、前端构造函数和宿主资源的位置 |
| `internal/app/state/extensions/plugins/` | 保持为跨域槽位请求与展示值类型 | 不注册插件、不持有活动视图 |

`views/` 是扩展自身的视图子树。目录根不建 Go 包。按 `collab/{review,sessions,sidechat,spawnsession,subagents}`、`vcs/{worktree,pullrequests}`、`ops/{image,ssh,usage}`、`web/{browser,preview}`、`scheduled` 建 13 个叶子包。每包按页面、卡片、弹层、事件与视图状态拆文件，内容少时合并相近职责。所有视图状态由挂载实例持有。禁止在 `state.App` 增设插件字段、在包级缓存窗口指针或在可持久化偏好中存控件。

目录选择依据为 `internal/app` 已达 7 个直接子目录，`shell` 和 `shell/pluginui` 已各有 20 个生产文件（其中 `shell` 现有 `wire_collab_*`、`wire_device_web.go`、`plugin_runtime_wire.go`、`wire_domains.go` 已达 616–640 行，仅余 10–34 行余量；实施时波次 1 起即先做文件/行数预算核查，并随每个业务切片同步删除旧 `host_native` 接线腾出行数，余量充足的 `wire_device_surfaces.go`（350 行）与 `wire_device_ssh.go`（288 行）承接对应装配，严守 ≤ 20 文件与 ≤ 650 行）。`app/shell → app/state/*`、`app/state/* → ui、infra、pkg:pluginapi` 已由 `scripts/ci/lib/check_imports.py` 允许；由于 `check_imports.py` 对 `app/state/*` 默认放行 `CORE_DOMAINS` 与全部 `infra`，`views/` 的更窄依赖边界（仅校验视图包的**直接导入**，避免误伤传递依赖 `pluginsurface → uischema`：硬拦截直接导入 `internal/core/*`、`internal/infra/storage/*`、`internal/infra/netguard`、`internal/infra/platform` 及 `os`/`net`/`os/exec`/`syscall` 等 IO 标准库）由新增门禁 `scripts/ci/check_builtin_views.py` 经 `go list`/AST 机械强制。视图叶子禁止横引、导入 `app/state` 根包或其他 `app/state/*`、业务域、`shell`、`plugin/*`、`pkg/pluginsdk`、`pkg/uischema`，且严禁新增 `sync.Mutex`/`sync.RWMutex` 并须配齐包级 GoDoc 注释。需要 `modelpicker`、`anim`、`transcript` 的位置，由装配端提供窄回调。视图包不持有 `*App`、`*Runtime`、`*Manager`、全局服务定位器或任意文件、网络、命令执行入口。进程内原生代码按可信发行代码管理，目录规则只约束工程依赖，实际权限仍由宿主服务裁决。

复用 `internal/ui/{tokens,atoms,molecules,engines}`。保留 `internal/app/state/kit/modelpicker`、`internal/app/state/anim/image_flight.go`、`internal/app/chat/transcript`、`internal/ui/molecules/diffstream` 的实现所有权。视图内的颜色、字号、间距、圆角、阴影、动效和文案使用现有主题与本地化入口。每包最多 20 个手写生产文件，每文件最多 650 行，默认直接子目录最多 7 个。不得增加白名单、豁免、基线额度或压行绕过检查。

## 3. 生产主链路

### 3.1 目录、路由与启停

1. `RegisterBuiltinContractPlugins` 及分组注册函数提供后端 `ContractSpec`。鉴于 `S/run.go` 先执行 `initPluginUIManager`、再注册内置清单，装配流程分为两步：`initPluginUIManager` 先将第 5 节明确列出的视图函数一次性登记到 `Manager`（重复键、空函数立即报错返回），待 `RegisterBuiltinContractPlugins` 完成全部内置清单注册后统一调用 `ValidateBuiltinViewBindings(catalog) error` 核验清单缺槽、类型不符与多生产者并沿启动链显式返回错误，禁止覆盖已有键。绑定表仅保存函数和键，不创建页面、启动插件或保存运行状态。
2. `wirePluginRuntimeV2` 由 Runtime 目录填充 `ExternalSlotEntry.Origin`、`PluginID`、`Generation`、`EnabledOrder`、`Slot`。`Origin` 取自已验证的发现结果。`buildSlotCatalogCache` 在编译快照时检查来源、启用状态、槽位类型和 ID，计算指纹时覆盖来源、代际和全部路由相关声明。清单、启用顺序或来源改变后使目录、导航、卡片匹配和设置缓存一起失效。
3. `Origin == "builtin"` 且精确命中静态键的槽位，由匹配函数挂载（`Entry == ""` 在内置可信目录内合法，保持公共结构校验 `Manifest.Validate()` 兼容 `host/inproc.go` 复用路径）。声明式槽位走文档校验与 `pluginsurface`。命令、提及、链接、开始页及选择区动作走各自已有入口。内置可挂载页面或卡片缺少绑定时报告注册错误。对任何外置来源（含 `OriginMarket`/`OriginLocal`/`OriginEnvPath`）发现的同名同槽插件，绝不查找或绑定内置视图函数：在项目尚未正式上线且无存量外置市场包的阶段，直接物理移除 `host_native`/`NativeViewKind`，将外置空入口大页/面板/设置/工具卡/请求卡拒载规则落在 `ParseManifest` 及外置发现、安装校验边界（避免误伤 `inproc.go` 的内置清单校验）；外置受支持的 HTML 入口必须有明确 `Entry`、受验资产与隔离协议，外置轻槽位按 `uischema` 校验。现有 `internal/plugin/runtime/portability_*_test.go` 与 `contract_portability_test.go` 按所在切片同步调整为验证「后端能力、工具、命令、事件、已声明化轻槽位与官方签名沙箱接替」（仓外打包夹具按依赖成对移除尚未声明化的空入口页面及绑定该 `pageId` 的专属侧栏如 `ops/ssh` 的 `page_sidebar`，避免触发 `unknown pageId`，并同步调整挂载断言），同时补充反例断言外置包携带无入口大页或废弃 `host_native`/`nativeView` 被明确拒载。验签、`SandboxLauncher`、`DenySandboxLauncher`、跨页拒绝和能力网关均执行现行校验。
4. 先做宿主保护判定，再做插件槽位匹配。`chat/tools/entry.go` 的受保护审批由核心独占，Steward 代管时禁止永久许可。普通请求卡只有匹配、挂载和处理成功才接管。无匹配时核心负责自身工具和审批的正常呈现。已接管的插件槽位加载失败时显示局部错误与明确重试入口，禁止执行其它渲染器或重复提交业务动作。
5. 只有进入可见视图或已有业务依赖需要时才冷启动。热停用按顺序撤销可达入口、使在途结果失效、解除订阅与视图、释放宿主资源，最后清除本代缓存。重新启用重新读取目录和业务状态。`SetOnPluginDisabledCallback` 与实例停止回调都必须幂等，旧代回调不可清理新代。

### 3.2 身份与时序

| 标识 | 来源与用途 | 失效条件 |
|---|---|---|
| `PluginID + Slot + SlotID` | 静态函数与清单匹配键，`Slot` 使用 `pluginapi.UISlotKind` | 来源、清单或启用状态改变 |
| `Generation` | `CatalogSnapshot` 给出的目录版本，只用于发现与缓存 | 目录替换 |
| `InstanceGeneration` | 宿主实际接受挂载的 `runningInstance.instanceGenTag`，文档路径已有 `PublishedDocument.Generation` | 退出、崩溃、重启 |
| `SurfaceID` | 宿主为逻辑实例分配的稳定 ID，绑定插件、槽位、会话、窗格、标签或卡片业务 ID | 实例真正销毁 |
| `MountSeq` | 宿主对此表面的单调挂载序号，移窗也递增，受 `MaxSafeInt` 限制 | 新挂载、移窗、卸载 |
| `Revision` | 同一个文档或同一挂载事件流的正整数版本 | 同一作用域内收到更高版本 |
| 控件键 | 当前视图范围内的稳定业务 ID 和控件类型 | 节点移除、类型改变或所属对象改变 |

同一会话在两个窗格出现时，控件树、焦点、弹层、选择和未提交草稿独立。不同工具调用用 `CallID`，不同请求用 `RequestID`，面板用稳定 `TabID`，列表用业务主键。有效的同一标签移窗沿用逻辑 `SurfaceID`，更新 `WindowID` 与 `MountSeq`，按现有窗口所有权移交资源。新开副本独立分配身份。禁止截断或清洗后用可能碰撞的字符串作为唯一键。沿用宿主现有表面 ID 约束，长键由宿主生成不透明短 ID 并保留结构化对应关系。不得解析 UI 文案推断业务身份。

**冷启动接线**。`EnsureNativeViewMounted` 先登记待挂载实例，随后异步 `Runtime.MountUI → Host.MountUI → beginSurfaceMount → transport.MountUI → commitSurfaceMount`。修复 `host/registry_actions.go` 将过期挂载视为成功且忽略 `commitSurfaceMount` 布尔结果的行为：仅提交成功时返回实际实例代际，提交被拒或过期返回明确错误。挂载期间插件可以先发首个事件，按实际代际和序号暂存，提交成功后只交付匹配事件。提交失败、已卸载或已有更高序号时释放暂存和上下文。UI 在挂载成功前只显示可无副作用绘制的内容。挂载态 `InvokeUIRPC` 直接在 `Host` 按 `(pluginID, instanceGen, mountSeq)` 定位已匹配的活动实例执行，禁止触发 `host/registry_dispatch.go` 冷启动下一代。挂载回执、RPC 第一条指令执行前、宿主能力提交前和 UI 回写时分别核对所属实例。

`pkg/pluginsdk/peer_dispatch_ui.go` 的 `execUIMount` 遇到未注册处理器会返回 `CodeUnsupported`；因生产卸载走 `host/transport/transport_ops.go` 的 `sendNotify` 且 `execUIUnmount` 对缺省处理器静默返回，须逐插件登记并测试完整生命周期。`ops/image` 和 `ops/usage` 补齐挂载与卸载，`review`、`scheduled`、`pullrequests` 补齐卸载。处理器校验本插件的槽位、序号和所属会话，注销该表面的订阅与在途工作。已注册的插件同步修改 `switch`，移除被接管槽位的文档发布。`W35` 验收须从冷态实际收到挂载成功（禁止吞掉 `CodeUnsupported`），并通过插件侧实际卸载计数与订阅/在途工作释放断言卸载生效。

**更新与撤销**。后台只操作不可变输入、业务结果和可取消上下文。`c.Post` 或 `RT.Dispatch` 回到对应 UI 线程，再核对身份和最新查询序号。`ui.OnCleanup` 注销事件、定时器、快捷键、动画和焦点作用域。`UnmountNativeView` 只拆除精确匹配的挂载。清理方在锁内摘除记录，在锁外取消、通知、解绑或销毁。卸载前已提交的写操作由业务所有者完成，重开页从权威状态重读。超时后先查实际结果，禁止自动重放合并、派单、审批、评论、运行任务或保存凭据。

### 3.3 三种消息及动作边界

| 路径 | 生产者 → 消费者 | 约束 |
|---|---|---|
| 业务调用 | 视图局部动作 → 绑定的 `Call` → `Runtime.InvokeUIRPC` → `Host.InvokeUIRPC` → `transport` → 插件 `OnUIRPC` → `pluginsdk.Host` → 能力网关 → 业务所有者 | `Method` 对应本插件现有方法或第 9 节列明的私有方法。宿主填入来源、表面、会话和有效挂载信息，用户输入只进入类型化参数。返回业务结果或错误 |
| 视图通知 | 后端 `PublishUI` → `transport_inbound_notify.go` → `process.go` → Runtime 事件回调 → `Manager` → 活动视图 | 校验声明、授权、大小、来源、代际、序号、主题和目标。原生定向事件必带有效 `SurfaceID`。授权服务广播仅能作为重新查询信号，禁止以空 ID 广播业务数据 |
| 声明式文档 | `PublishUI` → 严格解码 → `UIBatch` → `Runtime.deliverSnapshot` → `SetSurfaces` → MyGo → `ActionCallback` → `Runtime.OnAction` → `DispatchActionForGeneration` → `SendUIAction` → `OnUIAction` | 读写使用同一原始表面标识、会话和文档 ID。仅接受屏幕上按下时的动作和修订。事件值按文档校验，宿主填入 `UIActionRequest.SessionID` 和真实 `SurfaceID` |

普通文档按现有 `UIBatch` 合批，允许同目标完整快照取最新。卡片和子对话通知发送可独立消费的完整业务快照。不同主题、任务、传输和连接分别处理。SSH 指标可按连接合并，审批、传输终态、断连、撤销和任务完成必须有序处理或重新读取权威集合。通知拥塞、缺序或无效时停止应用不完整状态，按相同实例重查，禁止无限队列。插件 RPC、编码、磁盘和网络 IO 不进入逐帧布局、滚动或输入处理。视图发起写操作前显示忙碌状态，通过异步完成回调解除。

`quote`、`queue`、菜单动作属于已声明的命令型槽位。由目录快照携带真实槽位和源会话，校验后统一走 `fireAction → Manager.InvokeStaticSlot → slot.invoke`。禁止伪造 `Revision=1` 的文档动作。用户手势由宿主 `Manager.Gesture` 在真实点击或键盘确认时签发，并在宿主单次登记表中绑定 `(token → pluginID, instanceGeneration, mountSeq, actionID, targetID, expiresAt)`（移除 `M/gesture.go` 接受载荷自带令牌或临时随机生成的后门，以及 `runtime/ui_bridge.go` 仅判非空的弱校验）；UI 调用传入令牌后由宿主动作派发端与敏感能力执行端按登记表核验身份与目标并单次消费，过期、错插件、错代际或复用一律拒绝。对跨源访问、导出、剪贴板、敏感设置和终端连接在服务端再次鉴权。

### 3.4 声明式复用与编辑一致性

1. `UIBatch` 键包含插件、实际实例代际、原始 `surfaceId`、会话和文档 ID。补齐 `host/transport/transport_inbound_notify.go` 与 `host/registry_actions.go` 对真实 `SlotID` 的规范化、保存与回传，明确区分 `SlotKind` 与 `SlotID`（禁止以 `docID` 或槽位类型替代真实 `SlotID`）。现有 `session:<sessionId>:<key>` 作用域只接受完整有效格式。格式错误时拒绝，禁止扩大成全局可见。`Disabled && len(Nodes)==0` 的会话清空在本代内记住最后修订，防止迟到发布复活。注销后回收记录，表面配额和字节预算覆盖保留状态。
2. `pluginsurface` 的查找、渲染、草稿、设置页、侧栏、Popover 和提交路径统一使用同一文档身份。草稿再区分本地挂载实例。删除按插件和文档名取首个、取最高版本或借用当前活动会话的逻辑。页面与侧栏分别以 `SlotID`、`PageID` 精确关联。
3. `mountScopedSurfaceList` 保留稳定结构。`surfaceKeyPrefix` 移除数据修订号，`buildNodesWithMode` 对可交互节点使用 `ID`，可重排的容器使用稳定的 `Key`。纯静态无状态装饰可用固定结构位置。`ui.ForStore` 或 `ui.For` 的稳定 ID 列表配合独立 Signal 更新属性。仅结构变化增删对应子树。禁止用整文档 `ui.DynamicOn(docRev.Get, ...)` 重建全部输入控件。
4. `syncDraft` 以字段 ID 和类型协调值。干净字段跟随发布值，脏字段和输入法组合文本保留本地值。提交捕获字段编辑序号和值，成功回执只清除仍与该次提交相同的字段，失败保留草稿和定位错误。清空只发生于明确重置、成功提交对应版本、字段移除、对象切换或实例销毁。虚拟列表行离开视口不等于所属编辑器销毁。密码、令牌和私钥输入只在对应安全控件内短暂存在，成功、取消、卸载立即清空。
5. 在按下与释放之间替换文档时拒绝原点击。新点击必须读取最新已绘制版本，禁止由陈旧闭包提交或把旧点击改投到新动作。焦点、光标、选区、IME、悬停、菜单、拖拽、滚动锚点、动画时钟全部在本地处理。关闭浮层按栈恢复原焦点，切换对象或所属窗口销毁时清除失效锚点。
6. 保持当前文档 64 KiB、128 节点、深度 8、64 个控件、32 个选项、每插件 8 份文档和总缓存 1 MiB 的边界。大集合由现有分页 RPC 和 MyGo 虚拟列表按可见范围取数，取消过时的页请求。测试覆盖恰好上限、超一、空集合、分页末尾、筛选后越界和卸载后配额回收。

## 4. 持久化、权限与失败语义

`internal/core/session/schema.go` 的 `sessions.db` 当前为 v6。此次 UI 改造的 DDL、迁移脚本、表和外键增删集合均为空。原生控件树与交互对象只驻留当前视图。`native_ui_states` 归聊天交互块使用。数据库结构核验通过临时库的 `PRAGMA user_version`、`foreign_key_list`、`foreign_key_check` 和真实删除事务完成，读写使用应用自己的 Store。

| 实际数据 | 所有者与一致性要求 |
|---|---|
| `sessions.id` | `records.session_id`、`queue.session_id`、`media_refs.session_id`、`drafts.session_id`、`native_ui_states.session_id` 均指向它并级联删除。`draft_chunks.session_id` 指向 `drafts.session_id` 并级联删除。归档、关窗不得当作永久删除 |
| `spend.session_id` | 独立费用账本，允许空值且无会话外键。删会话后统计和导出保留费用，缺失标题以可识别的已删除会话状态呈现 |
| 插件 KV、角色、协作和工作树 | 插件独立 `store.json`、`TaskLedger`、父队列与工作树协调器各自写入。跨存储 ID 属业务引用。删除、截断、归档由现有生命周期事件驱动，视图重开时重新校验目标。只有所有者可清理孤立数据 |
| 定时任务 | `capext.ScheduledTaskStore` 的 `plugins/plume.scheduled/tasks.json` 与 `ScheduledTaskScheduler` 管理任务、单飞和最近执行结果。关页不终止调度。会话不存在时禁止跳到当前会话 |
| PR、SSH | PR 的 `accounts`、`read_state` 和 `SealedTokenKey` 分离，账号验证通过再提交。SSH 的 `ssh-hosts.vault`、主机指纹、连接、审批和传输由 `sshhost` 持有。所有读模型只含安全展示值 |
| 图片、浏览器和预览 | 图片 `image-gallery/index.json` 与分块记录由图片 Store 管理，媒体引用由宿主授权解析。网页、制品、窗口、连接、句柄和临时授权使用现有资源服务。删除会话后拒绝旧引用，保留其它会话仍使用的资源 |

跨存储写入遵循现有所有者的事务、原子写和补偿规则。先验证目标和权限，再提交，成功后发布。遇到部分失败时明确区分写入失败和提交后刷新失败，后者重新查询并展示已提交结果。多次点击、超时重试和乱序回执只产生一次业务副作用。日志、测试夹具、快照与证据使用合成数据，禁止记录凭据、真实会话、用户路径或真实网页个人信息。

## 5. 逐插件实现合同

表内 `插件` 列使用 `internal/plugin/builtin/` 和 `internal/app/state/extensions/views/` 共享的相对目录。每一行对应一个唯一绑定键，函数名为新视图包导出入口。槽位名来自实际 `manifest.go`，不根据页面标题生成。原生承载的 `native_settings`、`composer_chip`、`composer_above`、`page_sidebar` 仍保留原位置与排序，停止为同一键发布表单文档。

| 编号 | 插件 | `Slot / SlotID` | 前端入口 | 交互验收 |
|---|---|---|---|---|
| V01 | `vcs/worktree` | `composer_chip / worktree_chip` | `BuildChip` | 项目勾选、分支与基线状态、冲突文件、禁用原因、同步、中止、合并、定位、清错。两会话独立开菜单，切焦后操作原目标 |
| V02 | `vcs/worktree` | `native_settings / settings` | `BuildSettings` | 根目录、拉取、自动清理、保留数、管理列表、移除与清理确认、脏树保护、Diff 评论回填 |
| V03 | `scheduled` | `page / scheduled` | `BuildPage` | 列表、创建、编辑、启停、每日和间隔、立即运行、删除、失败提醒、已读、打开执行会话。后台刷新保持当前编辑 |
| V04 | `collab/review` | `tool_card / review-brief-card` | `BuildBrief` | 摘要、文件、计划信息、展开和预览，命令与审查强度在重启后有效 |
| V05 | `collab/sessions` | `tool_card / send-message-card` | `BuildReceipt` | 排队、暂存、送达、已回复、未送达，失败原因、会话跳转、分屏与目标焦点 |
| V06 | `collab/spawnsession` | `request_card / offer-request` | `BuildOffer` | 请求数、到期、撤销、拒绝、永不询问、忙碌保护，进入和退出动画只有一个驱动方 |
| V07 | `collab/spawnsession` | `tool_card / spawn-tool-card` | `BuildToolCard` | 流式标题、提案、交接、工作树继承、模型与思考强度、启动重试、回跳 |
| V08 | `collab/spawnsession` | `composer_above / spawn-composer-above` | `BuildComposer` | 提示和关联子任务按会话呈现，确认或忽略后清理，已显示的同一请求不重复决策 |
| V09 | `collab/sidechat` | `panel / side-chat` | `BuildPanel` | 多标签、空态、未读、独立输入、任务条、引用、队列移交、关闭确认、快捷键跟随当前窗格 |
| V10 | `collab/sidechat` | `tool_card / dispatch-task-card` | `BuildDispatch` | 逐一覆盖旧版四种派单去向、目标选择、模型选择、重复点击、跳转和失败恢复 |
| V11 | `collab/sidechat` | `native_settings / settings` | `BuildSettings` | 默认模型、跟随主会话、关闭确认偏好和保存反馈 |
| V12 | `collab/subagents` | `panel / subagents` | `BuildPanel` | 分组和筛选、空态、详情、活动流、停止、头像和真透明渐隐。多轮自动打开尊重手动关闭 |
| V13 | `collab/subagents` | `tool_card / subagent-task-card` | `BuildTask` | MCP 和引擎原生任务、状态与结果跳转。无本地子会话的任务只读，不显示无效停止动作 |
| V13b | `collab/subagents` | `agent_delivery / subagent-delivery` | `BuildDelivery` | 子智能体单条/批量回报投递行（`c9e681b7` 1:1 复刻），覆盖完成/失败项展示、汇总与跳转面板 |
| V14 | `collab/subagents` | `native_settings / settings` | `BuildSettings` | 内置、用户、工作区作用域，覆盖、编辑、草稿、删除、恢复、工具策略、模型与思考强度 |
| V15 | `vcs/pullrequests` | `page / pull-requests` | `BuildPage` | 账户、平台、仓库和状态筛选，未读、检查、评论、按文件懒加载 Diff、评审、代理交接、跳转。自动选中不消耗未读 |
| V15b | `vcs/pullrequests` | `page_sidebar / pull-requests-sidebar` | `BuildSidebar` / `BuildSidebarWithDeps` | PR 独立左侧主侧栏（`c9e681b7` 1:1 复刻），覆盖刷新/设置胶囊、保焦搜索、三态筛选、多账号与分组列表，消除双侧栏 |
| V16 | `vcs/pullrequests` | `native_settings / settings` | `BuildAccounts` / `BuildAccountsWithDeps` | 添加、编辑、验证、启停、删除账户，失败保留普通草稿，凭据零回显 |
| V17 | `ops/image` | `page / gallery` | `BuildGallery` | 按日分组、筛选、等高排版、缩略图飞入回飞、谱系节点与连线、灯箱、缩放、批注、编辑发送与停止、面板宽度持久化 |
| V18 | `ops/image` | `tool_card / image-card` | `BuildCard` | 多图进度、重试、说明、悬停工具、打开指定图片、复制、批注、附加和错误态 |
| V19 | `ops/ssh` | `page / ssh` | `BuildPage` | 保存和导入主机、连接、指纹确认、终端、会话切换、审批、指标、SFTP 抽屉、上传下载、改名、删除和取消 |
| V20 | `ops/ssh` | `page_sidebar / ssh-hosts` | `BuildSidebar` | 搜索、收藏、分组折叠、菜单、选中、连接指示和键盘导航。主机树只出现一列 |
| V21 | `web/preview` | `tool_card / preview-card` | `BuildCard` | 流式草稿、海报、宽度自适应、激活、移动到面板并释放原挂载 |
| V22 | `web/preview` | `panel / preview-panel` | `BuildPanel` | 参数控件、防抖、重置、发送改动、失焦暂停、恢复、副窗移交和错误恢复 |
| V23 | `web/browser` | `panel / browser-panel` | `BuildPanel` | 标签、地址栏、历史、收藏、页面缩放、视口、检视卡、跨源审批、弹窗回写、休眠恢复、弹出与回嵌 |
| V24 | `web/browser` | `native_settings / browser-settings` | `BuildSettings` | 默认打开策略、缩放、搜索引擎与自定义地址、书签管理、配置选择、同步确认和清理确认 |
| V25 | `ops/usage` | `settings / usage` | `BuildSettings` | 区间、供应商、查询、指标、分组、费用和时延统计、堆叠图、明细、热力图、空态和 CSV 导出 |

**保留的声明式及命令入口**。`review/settings`、`sessions/settings`、`scheduled/{settings,alert}`、`spawn-session/{settings,started-sessions}`、`ssh/settings`、`pull-requests/env-pr`、`worktree/delete_note`、`session-status-cards` 的会话装饰和设置继续由各自原有契约负责。删除确认框以 `session.deleteNote` 的目标会话结果为准，同一位置只能有一份提示。开始页的 `review-intent`、`side-chat-tabs`、`subagents-tasks`、`start-pr`、`start-image`、`browser-links`、`preview-artifacts`，以及 `ask-side-chat`、`open-in-side-chat`、`subagents-mentions`、`browser-link-opener` 全部沿真实注册入口验收。命令面板、斜杠命令、菜单、环境区、用户关闭守卫和未读标记必须跟随启停及语言变化。

**本轮不开放设置槽位声明化快捷通道**。为保持 `pkg/uischema` 公共契约克制、避免 Stage 1 扩张原语拖慢关键路径，本次全部 **27** 个静态原生入口（`V01`–`V25`，含 1:1 复刻增补的 `V13b` `plume.subagents/agent_delivery/subagent-delivery` 与 `V15b` `plume.pull-requests/page_sidebar/pull-requests-sidebar`）统一由 13 个原生视图叶子包完整恢复；跨插件通用声明式原语沉淀按第 8 节独立推进。

### 5.1 关键接线细则

- **Worktree**。`wire_domains.go` 传入实际窗格和会话。菜单操作绑定原会话，管理页全局挂载，操作目标取选中记录的会话并由后端验证仍在受管列表。`get_config` 与 `list` 分别读取配置和受管项，`status` 返回 Git 探测状态。确认后重新检查运行中、冲突、脏树、基线、路径归属和对象是否存在。用户切换会话不能改变已打开确认框的对象。`worktree_chip` 挂载由统一管理器负责。
- **Scheduled 与 Usage**。在删除资产前先列出两者 `ui/app.js` 的所有可见操作、空态、筛选和错误路径，用 Go 视图测试固化。Scheduled 业务时钟取现有调度器，接入任务变化及回合完成通知。`notifyAndSyncScheduled` 触发已有提醒刷新时，已挂载页面同时按自身身份重读 `scheduled.list`，不再借用对提醒槽位的重复 `MountUI` 作为刷新操作。Usage 从 `usage.query` 使用完整 `Report`，导出复用相同筛选和用户授权的目录。用户取消选择目录时不写文件。统计结果禁止通过遍历当前会话重算费用。
- **聊天卡片**。从 `ToolCardReq`、`RequestCardReq` 读取工具、输入、详情、结果和状态，明确定向到原始 `PaneID`、`WindowID`、`CallID` 或 `RequestID`。请求计数为本地响应式读取，`HostManagedMotion` 为真时仅由外层驱动出入场。收据按 `LetterID`，提案按 `ProposalID`，派单与子代理按 `TaskID` 更新。多张同名工具卡不可共享草稿。真实手势进入已校验的宿主动作。父会话撤回、截断、删除后从 `TaskLedger` 和队列读取取消结果。`M/adapter_terminal.go` 的请求卡结算清理与 `M/adapter_slots.go` 的关闭守卫统一查询真实挂载记录（同时覆盖原生实例与 HTML 实例），按 `SurfaceID + MountSeq` 精确回收。
- **子对话**。`wire_collab_subsessions.go` 在持有宿主资料的位置创建现有 `transcript.ChildPane`。向视图提供经父子关系验证的绘制回调。原生视图只组织标签、任务、工具条和编辑器。任务状态与子会话存在性分别处理。切换子会话保存各自滚动锚点和草稿。模型选择器与主聊天复用同一实现，按窗口、窗格、视图、控件分别持有 `modelpicker.State`。`panel.beforeClose` 关闭守卫统一经挂载表识别原生实例。
- **PR 与图片**。PR 对每个账户、仓库、PR、文件和补丁版本隔离缓存，折叠文件不构造编辑器。`diffstream.DiffStateCache` 按需取得与释放。评审发送时冻结提交快照，失败或提交期间更新的草稿均可找回。图片布局按容器实际宽度、图片比例和本地日计算，保留 `Family` 和完整 `Edges`，由前端使用 MyGo 绘制关系。打开灯箱记录源矩形，关闭时重新测量目标，目标已虚拟卸载时使用现有淡出动效。编辑框有焦点时正确处理灯箱快捷键。批注由宿主产生受授权的派生媒体引用，保存成功再登记谱系。
- **SSH**。侧栏与页面由同一工作区视图实例管理选中连接，通过 `terminal_session.state` 和定向变化通知刷新。`terminal_session.*` 只传控制数据。终端使用 `sshhost` 直连的 `PTYConn` 和 `terminal.View`，复用已验证的连接租约。隐藏、控件卸载、断开、停用分别处理。每条连接只有一个读取所有者，移交时核查字节连续性。传输按任务 ID 定向，取消后迟到进度不可覆盖终态。指纹变化、拒绝授权和连接失败有明确错误及恢复入口。
- **Browser 与 Preview**。复用 `internal/app/desktop/bridge/web`、`wire_device_web.go`、`capext_web_browser.go`、`capext_web_preview.go`。明确 `Manager` 为唯一单调 `MountSeq` 分配方，`S/runtime_ui.go` 与 `internal/app/desktop/bridge/web/service.go`（含移窗路径）全部消费同一最终序号，严禁网页服务再次自增 `+1`。`S/wire_device_web.go` 打开浏览器或预览面板后的首次动作绑定本次挂载成功回执，严禁早于挂载提交发 RPC；同步修正 `capext_web_browser.go:563` 的检视回写。按插件、会话、资源、窗口、挂载校验真实视口。切窗时撤销旧回调与旧手势。弹窗关闭只回写正确的打开者，重新执行导航策略。网页加载、标题、图标和进度变更不能重建正在编辑的地址栏。提供受控视口绘制函数，禁止前端取得任意页面工厂或可执行任意脚本的句柄。

## 6. 施工顺序与核销规则（零兼容壳、零短板 4 阶段并行拓扑）

全过程严守两条铁律：**① 彻底清旧、零兼容壳**（不保留双注册签名、不建过渡适配文件、不留运行期开关）；**② 杜绝单点木桶短板**（每个实施智能体工作量硬封顶在约 1,500–3,500 行 / 单独立包或重插件半包，全部在主工作区文件严格互斥目录并行以复用热 Go 缓存，大阶段审核拆成双路只读 Auditor 并行）。每一大步均按「并行实施 → 独立只读审核 → 修复缺陷 → 门禁全绿 → 本地提交」闭环后开启下一阶段。

1. **Stage 0：并行预热（不改生产代码）**。基于 `main@6dc16f93` 干净工作区并行派 2 个轻节点：`W0-A` 从 `c9e681b7` 一次性提取 **189 个实际测试函数**（含根包 `builtin_test.go` 15 个 URL 路由/删除提示/芯片行为测试，另单列 `web/browser/search_runner_test.go:20` 的 1 个 `TestMain`）按 13 个插件分组落盘至仓外映射表，供 Stage 2 各节点直接对照核销；`W0-B` 核定 `shell`/`pluginui`/`pluginsurface`/`pkg` 文件数与 650 行精确余量表。
2. **Stage 1：纯净运行时底座与身份/草稿加固（4 路均衡并行 → `Audit-1` → 修复 → Commit 1）**。本阶段不动旧 `native_*.go` 的 `NativeViewKind` 注册表、不造双轨适配壳，只一次落盘下游 13 个视图包共同依赖的最终态接口与纯加固项：
   - `W1-A`（`L/pluginsurface`）：新增最终态 `L.View`（`I03`–`I05`，零 `pluginapi` 导入）；落地 `I16`–`I18`（`Surface.SurfaceID`、`StartPaneEntry.SurfaceID`、5 参 `ActionCallback`、`SubmitActionForRevision`、`mountID` 草稿隔离、清 `start_pane.go` 伪手势）。
   - `W1-B`（`pkg/` + `sdk/ts`）：落地 `I15` 协议侧 `UIPublishBody.MountSeq`（Go 编解码、Go SDK `PublishUI` 与 TS 协议/单测）。
   - `W1-C`（`host/` + `runtime/`）：落地 `I12`–`I17` 宿主与运行时侧（`MountUI` 返真实 `instanceGenTag` 并修 `registry_actions.go` 过期提交报错、`UnmountUI`/`InvokeUIRPC` 强制代际+序号且挂载 RPC 禁冷启动、`transport_inbound_notify.go` 保留透传真实 `SlotID`、`UIBatch` 精确键、`state_resources.go` 独立保留外置 HTML `state.sync`、`ui_bridge.go` 对接 5 参动作与手势校验）。
   - `W1-D`（`M/pluginui` + `S` 调用方 + `bridge/web/service.go`）：同步 `I01`、`I12`–`I15`、`I19`、`I31`、`D33`；落地宿主单次手势登记表（清 `M/gesture.go` 载荷自带/随机兜底）；统一关闭守卫与请求卡清理覆盖原生实例；确立 `Manager` 为唯一 `MountSeq` 分配方（消除 `bridge/web/service.go` 二次 `+1`）；同步更新受改签影响的 `S` 测试与替身。
   - 审核通过后跑 `make check-fast && make race-changed && (cd sdk/ts && npm test)` 提交 Commit 1。
3. **Stage 2A：原生视图前半（8 路均衡并行 → 双路并行 `Audit-2A-1`/`2A-2` → 修复 → Commit 2）**。各 Worker 仅写独占目录、直接跑本包 `GOWORK=off go test -trimpath=false`（不触发占槽脚本），6,090 行的 `subagents` 拆为两半并行；仅建新叶子包并补齐纯增量后端生命周期（`I30` `OnUIMount/Unmount`、`worktree.changed`/`scheduled.changed`），绝不发双轨事件：
   - `W2-01`：`V/vcs/worktree`（`V01`–`V02`）+ `B/vcs/worktree` 补 `worktree.changed`/`OnUIUnmount`；
   - `W2-02`：`V/scheduled`（`V03`，先固化 `ui/app.js` 全路径行为）+ `B/scheduled` 补 `scheduled.changed`/`OnUIUnmount`；
   - `W2-03`：`V/ops/usage`（`V25`，先固化 `ui/app.js` 全部图表/筛选/CSV 导出）+ `B/ops/usage` 补 `OnUIMount/Unmount`；
   - `W2-04`：`V/collab/review`（`V04`）+ `V/collab/sessions`（`V05`）+ 两包补 `OnUIUnmount`；
   - `W2-05`：`V/collab/spawnsession`（`V06`–`V08`）；
   - `W2-06`：`V/collab/sidechat`（`V09`–`V11`）；
   - `W2-07a`：`V/collab/subagents` 面板与卡片文件组（`V12`–`V13`）；
   - `W2-07b`：`V/collab/subagents` 角色设置文件组（`V14`）。
   - 双路只读审核对照 `c9e681b7` 核查 0 降级、零锁、≤ 650 行与包注释，修复后跑 `make check-fast` 提交 Commit 2。
4. **Stage 2B：原生视图后半（9 路均衡并行 → 双路并行 `Audit-2B-1`/`2B-2` → 修复 → Commit 3）**。4 个超 4,200 行的重插件全部按主工作区与独立设置/侧栏/卡片拆为互斥两路并行，单 Worker 严格封顶 1,500–3,500 行：
   - `W2-08a`：`V/vcs/pullrequests` 主页与按需 Diff 文件组（`V15`）；
   - `W2-08b`：`V/vcs/pullrequests` 账户页文件组（`V16`）+ `B/vcs/pullrequests` 补 `I25`（`pr.accounts.*` + `VerifyAndSaveAccount` 同平台同源核对 + `HasToken`）与 `OnUIUnmount`；
   - `W2-09a`：`V/ops/image` 画廊/灯箱/谱系/批注文件组（`V17`）；
   - `W2-09b`：`V/ops/image` 工具卡文件组（`V18`）+ `B/ops/image` 补 `I26`（`image.get/set_panel_width` 且持久化成功后再改内存）与 `OnUIMount/Unmount`；
   - `W2-10a`：`V/ops/ssh` 主页/终端/SFTP 文件组（`V19`）；
   - `W2-10b`：`V/ops/ssh` 单列主机树侧栏文件组（`V20`）；
   - `W2-11`：`V/web/preview`（`V21`–`V22`）；
   - `W2-12a`：`V/web/browser` 浏览器主面板文件组（`V23`）；
   - `W2-12b`：`V/web/browser` 设置页文件组（`V24`）+ `B/web/browser` 补 `I26`（`browser.settings` 私有 RPC）。
   - 双路只读审核修复后跑 `make check-fast` 提交 Commit 3。
5. **Stage 3：一次性原子切换与彻底物理清旧（零兼容壳！3.1 两路并行 → 3.2 四路并行 → 双路 `Audit-3A`/`3B` → 修复 → Commit 4）**。25 个新视图已全部就位，在单个阶段内彻底清除 `D01`–`D39`、零过渡文件：
   - **Step 3.1（核心协议与 `pluginui` 一次性切新删旧，2 路并行）**：
     * `W3-A`（`pkg/pluginapi` + `sdk/ts` + `host/` + `runtime/`）：一次核销 `D17`–`D19`、`D31`–`D32`（含 `sdk/ts/src/views_device{,_ssh,_web}.ts`）、`D39`（`services_wire.go`，保留外置 HTML `state.sync`）、`I21`（外置空 `Entry` 拒载落在 `ParseManifest` 与外置发现边界）。
     * `W3-B`（`M/pluginui` + `L/pluginsurface` 删旧 + `check_imports.py` 删过期边）：物理删除 `D01`–`D09`（7 个 `M/native_*.go` + 2 个 `L/rich_*_view.go`），迁出 `TerminalConn` 到 `pluginui/terminal_host.go`，一次收口 `I02`–`I03` 最终签名与 `ValidateBuiltinViewBindings(catalog) error`，核销 `D29`–`D30`（`pluginui` 侧）、`D34`、`D39`（`theme_sync.go`）。
   - **Step 3.2（主壳 25 入口装配、13 插件后端删旧与 `D35` 测试迁移，4 路均衡并行）**：
     * `W3-C`（`S/wire_collab_worktree.go` + `B/{vcs/worktree,scheduled,ops/usage}` + `portability_worktree_scheduled_test.go` + `contract_portability_test.go`）：接入 `V01`–`V03`，核销 `D10`–`D16`、`D20`–`D21`（含 `mountWorktreeChip` 直接调用）、`D38`（提醒重复挂载）、`I20`、`I24`、`W07`–`W09`。
     * `W3-D`（`S/{wire_collab_subsessions,wire_desktop_chat}.go` + `B/collab/*` + `portability_{review_sessions,collab}_test.go`）：接入 `V04`–`V14`，核销 `D22`–`D23`、`D27`–`D28`（5 协作插件 `SummaryCard` 改发 `card.updated`）、`D30`、`D38`（`spawnsession`）、`I07`–`I08`、`I22`–`I23`、`I28`、`W10`–`W20`。
     * `W3-E`（`S/{wire_device_surfaces,wire_device_ssh}.go` + `B/{vcs/pullrequests,ops/image,ops/ssh}` + `portability_{pr_image,ssh}_test.go`）：接入 `V15`–`V20`，核销 `D24`–`D25`、`D30`、`I09`、`I10`（SSH）、`I27`、`I32`（SSH 定向投递）、`W21`–`W26`（SSH 仓外夹具成对移除页面与 `page_sidebar`）。
     * `W3-F`（`S/{wire_device_web,capext_web_browser,plugin_runtime_wire,run}.go` + `S/*_test.go` + `B/web/*` + `portability_web_test.go`）：接入 `V21`–`V25`（含 `Usage` 装配），在 `S/run.go` 注册完内置清单后调用 `ValidateBuiltinViewBindings(catalog) error`，核销 `D26`、`D30`、`D39`（空 ID 过滤特例）、`wire_device_web.go:293`、`capext_web_browser.go:563` 检视回写、打开面板绑定挂载回执、`I10`（Usage）、`I11`、`I32`（Web 定向投递）、`W27`–`W31` 及外置无入口大页/`host_native` 拒载反例。
   - 双路审核（`Audit-3A` 查 `D01`–`D39` 清零与零兼容壳；`Audit-3B` 对抗查权限/手势/挂载竞态与 `W01`–`W35`）修复后跑 `make check-fast && make race-changed && make check-sdk && (cd sdk/ts && npm test)` 提交 Commit 4。
6. **Stage 4：新门禁、真实 E2E/性能验收、文档同步与联合终审（3 路并行 → `Audit-4` + `codex` 联合终审 → 修复 → Commit 5）**。
   - `W4-A`：落地 `scripts/ci/check_builtin_views.py`（含反例自测并接入 `check-fast.sh`/`check.sh`）与 `TestBuiltinViewBindings`、`TestBuiltinViewRoundTrip`、`W01`–`W02` 数据库核验（`T03`–`T05`）。
   - `W4-B`：落地并实跑 `scripts/e2e/builtin_views.py`（25 入口正反场景、真实双来源浏览器回路、Preview 调参移窗）与 `T10`/`T11` 三版本对比自动化帧工作耗时与 3×20 轮内存/资源回收（证据放仓外 `$PLUME_UI_EVIDENCE`）。
   - `W4-C`：同步 `I29` 文档与示例，核对 189 旧测试 + 1 `TestMain` 映射表并回填文末 `D/W/I/T` 证据勾选。
   - 启动 `Audit-4` + `codex` 只读联合终审（去除极端 case、优化建议后定点修复），集中执行全过程唯一一次 `make check && make merge-parity` 与 `bg_driver.py smoke` + `builtin_views.py --suite all`，提交 Commit 5（保留本文；`T07-M`/`T10-M` 按真机前台人工签收口径单列）。

## 7. 验收执行规程

### 7.1 单元、集成与机器门禁

在仓库根运行下列定向测试。所有 Go 命令使用 `GOWORK=off`，所有 `go test` 显式使用 `-trimpath=false`。`pkg` 是独立模块，使用 `-C pkg`。对本次变更涉及的其他包追加定向测试。单测禁止固定睡眠等待异步状态。

```sh
GOWORK=off go test -trimpath=false ./internal/app/state/extensions/views/... ./internal/ui/engines/pluginsurface ./internal/app/shell/pluginui
GOWORK=off go test -trimpath=false ./internal/plugin/builtin/... ./internal/plugin/host/... ./internal/plugin/runtime/... ./internal/core/session
GOWORK=off go -C pkg test -trimpath=false ./pluginapi ./uischema ./pluginsdk/...
GOWORK=off go test -trimpath=false ./internal/app/shell -run 'TestBuiltinView|TestPluginSlot|TestPluginRuntime'
node --test sdk/ts/test/*.test.mjs
make check-fast
make race-changed
make check-sdk
bash scripts/ci/check-imports.sh
python3 scripts/ci/lib/test_imports.py
python3 scripts/ci/check_builtin_views.py
```

`check_builtin_views.py` 是本次新增门禁，接入现有 `scripts/ci/check-fast.sh` 和 `scripts/ci/check.sh` 的公共检查段，避免重复执行。按实际生产文件和 Go **直接导入**关系/AST 检查三类硬约束：① 文末删除清单（D01–D39 对应旧文件、退役符号与旧引用清零）；② `internal/app/state/extensions/views/...` 严格直接依赖隔离（补齐 `check_imports.py` 对 `app/state/*` 的盲区，且只检直接导入避免误伤 `pluginsurface → uischema`：硬拦截直接导入 `internal/core/*`、`internal/infra/storage/*`、`internal/infra/netguard`、`internal/infra/platform`、`app/state` 根包、其他 `app/state/*`、业务域、`shell`、`plugin/*`、`pkg/pluginsdk`、`pkg/uischema` 以及 `os`/`net`/`os/exec`/`syscall` 等 IO 标准库）；③ 每个清单槽位的排他性。槽位和运行行为由 `TestBuiltinViewBindings`、`TestBuiltinViewRoundTrip` 等真实 Go 测试断言，脚本不得通过匹配函数名来替代执行。新增脚本必须有反例自测，缺少目录、零测试、空样本、跳过、重复键、遗漏消费者、越界导入和旧入口残留均返回非零。历史测试映射使用交付时从基准提取的清单审核，日常门禁不得依赖本地存在历史提交。

集成测试从应用实际装配建立 Runtime、临时 Store、内置清单和界面。经用户入口触发，断言请求与回执的身份、后端状态、再读、真实视图变化及副作用次数。可在网络服务和系统设备边界使用隔离的可控测试服务。仅调用导出 `Build` 函数或直接插入 `Manager` 载荷只能证明组件行为。测试输出必须有各目标用例的实际执行记录，`[no tests to run]` 不通过。准备合并或推送时由主会话集中运行一次 `make check` 和 `make merge-parity`，保存结果，禁止削弱原有断言。

### 7.2 真实桌面与浏览器端到端

按 `spec/tech/verification-e2e.md` 使用隔离的 `-tags=e2e` 二进制、临时 `PLUME_MYGO_HOME` 和 `PLUME_E2E_HIDDEN=1`。新增场景脚本复用 `scripts/e2e/bg_driver.py` 的 `BackgroundPlumeSession`、`AutomationClient`，在独立测试目录中准备合成会话、临时 Git 仓库、可控 PR 服务、测试 SSH 服务和网页制品。只通过 `tree`、`act`、`input`、`wheel`、`idle` 和 `capture` 驱动应用。断言基于可访问语义、实际显示内容、服务端可观测结果和 `CapturePage()` 帧。禁止接管前台输入、系统截屏和读取用户工作目录。`$PLUME_UI_EVIDENCE` 由执行者设为仓库外新建的本次证据目录。

```sh
python3 scripts/e2e/bg_driver.py smoke --out "$PLUME_UI_EVIDENCE/smoke"
python3 scripts/e2e/builtin_views.py --suite all --out "$PLUME_UI_EVIDENCE/views"
```

第二条为本次新增脚本的固定入口。每个 V 编号至少一个真实正向场景和一个失败或撤销场景。场景记录操作前后控件树、焦点、选区、可见行、关键帧、业务端回执及卸载计数。关键画面同时覆盖明暗主题、紧凑和宽窗口、正常和减弱动效、中英文。相同环境下对照基准帧和状态轨迹，动态时间等非稳定区域单独标明。验收要求无缺失操作、遮挡、截断、错窗、错误聚焦、重复提交或意外重建。**输入法组合态采用双层口径拆分核销**：后台自动化层（`T07`）通过普通文本注入与组合态事件钩子（`SetMarkedText`/预编辑提交取消）验证草稿隔离与不重建行为；真实系统输入法候选窗联调无法在 `PLUME_E2E_HIDDEN=1` 无焦点隐藏窗下自动驱动（且 `AGENTS.md` 严禁 `CGEvent` 抢焦点），单独记为前台真机人工签收项（`T07-M`），严禁以普通字符注入伪称完成真实输入法核销。

**真实浏览器回路**。在测试可达且符合正式导航策略的两个隔离来源准备可识别标题、可编辑文本、链接、弹窗、回写标记和可调预览制品。驱动 Plume 的 Browser 原生地址栏加载目标页，核对真实浏览器引擎渲染结果、来源服务访问记录及页面动作返回值。执行新标签、切换、后退、前进、收藏、缩放、视口、检视选取、跨源拒绝与批准、弹窗关闭、移窗和关闭。拒绝路径必须无受限访问，批准只覆盖预期目标。Preview 从工具结果卡进入，修改参数并验证页面实际内容变化、重置和发送，移窗后旧页面回写无效。原生窗口抓帧未包含独立网页层时，再取得受控网页服务的实际页面捕获和页面状态。禁止用模拟驱动、静态海报、独立打开 HTML 文件或仅运行普通网页浏览器代替此链路。环境缺少真实渲染、权限边界或测试服务时列为阻塞。

### 7.3 性能与内存

使用同机、同分辨率和缩放、相同构建模式和合成数据，分别对比行为基线（`c9e681b7`）、实施前版本（`Plan 14` 提交）和交付版本。**性能验收按「自动化帧工作耗时（`T10`）」与「真机 120Hz 前台呈现签收（`T10-M`）」双层口径分别记录**：
- **自动化帧工作耗时（`T10`，可完全无干扰自动执行）**：先预热并记录空闲基线，常规连续交互场景每轮稳定运行 **5–10 秒（≥ 600 帧）× 3 轮**（其中 1,000 项滚动、终端高频输出与画廊缩放等 3 个高负载代表场景跑满 **30 秒 × 3 轮**）。记录主线程帧工作耗时 P50/P95/P99、最慢帧、超过 8.33 ms 的比例、输入到可见反馈时延、调用次数和传输字节。要求连续交互每轮 P95 帧工作耗时不超过 8.33 ms，P99 与超预算比例不劣于同机旧版对应场景；纯本地输入、悬停、滚动与动画无同步 IPC；不得只用平均帧率核销。
- **真实 120Hz 前台屏幕呈现签收（`T10-M`，真机前台人工签收）**：因 macOS `PLUME_E2E_HIDDEN=1` 隐藏窗会被系统限帧且非 ProMotion 外接屏仅 60Hz，真实实际呈现帧率、GPU 耗时与连续掉帧率须在真机 120Hz 前台可视窗口单独采样签收，严禁拿隐藏窗限帧数据或离屏成绩宣称实测达到 120fps。

场景包括 1,000 项列表连续滚动、1,000 张缩略图含真实解码、1,000 张工具卡单卡变更、200 文件按需 Diff、终端高频输出同时调整尺寸、子对话流式更新、地址栏编辑时后台导航、画廊飞行动画和预览滑条。分别覆盖菜单打开、开关面板、切会话和插件热停用。连续交互每轮 P95 帧工作耗时不超过 8.33 ms，P99 与漏呈现比例不劣于同机旧版对应场景。纯本地输入、悬停、滚动与动画无同步 IPC。不得只用平均帧率核销。

采集宿主、外置测试子进程和网页内容进程各自的常驻内存、可取得的私有内存、Go 活跃堆、分配量、GC、纹理和句柄数量。共享内存去重口径单列。完成预热后分 3 组各执行 20 次挂载、交互、卸载、停用和重启，按相同静置窗口、缓存条件及 GC 状态比较。活动表面、订阅、PTY 读取者、网页绑定、计时器和资源租约回到预期基数，缓存满足现有上限。以旧版重复运行波动区间为参照，交付版稳态和峰值超出上界须给出归因并处理。三组回收后仍单调增长且超出空闲波动区间，或仍有可达的已销毁视图，判失败。缺少对应的旧版页面时使用实施前同能力场景并标明基准。缺数据不得填零。

## 8. 后续全量声明化的完成条件

以第 5 节的单个槽位为迁移单位。先将两个以上独立插件共同需要的既有组件行为映射到 `pkg/uischema` 和 `pluginsurface`，插件在自己的目录用强类型组合维护布局与动作。按基础控件与复合选择器、弹层与抽屉、虚拟集合、复杂工作区和动效的实际依赖顺序覆盖。终端、Diff、网页视口、子对话、图片批注由宿主原生组件接受受权资源引用，逐帧处理留在本地。插件私有规则与布局留在插件。

每次替换前先在本文登记该批组件、字段及两个实际使用者，补齐严格校验、Go/TS 一致性及实际入口回归，再将一个槽位的清单、生产者和渲染入口一次切到声明式，删除对应静态绑定、专用 Go 页面和失去消费者的回调。小文档沿用快照局部更新，长列表复用现有业务分页。以相同输入轨迹、视觉、错误、权限和性能标准验收内置与独立沙箱版本。只有所有业务页面均由契约描述、静态业务绑定和专用视图包归零、最后一个用户消失的接口已删，才可核销全量声明化。本次原生恢复和后续全量声明化分别报告结果。

## 9. 原子级可核销清单

核销格式为勾选后在该行追加 `证据：测试包/用例或报告相对路径`。下列 `S` 指 `internal/app/shell/`，`M` 指 `internal/app/shell/pluginui/`，`B` 指 `internal/plugin/builtin/`，`L` 指 `internal/ui/engines/pluginsurface/`，`V` 指 `internal/app/state/extensions/views/`。`V01` 至 `V25` 逐一对应第 5 节。文件删除必须能从最终文件树和生产引用同时证明，迁移后的测试保留原行为断言。

### 9.1 必须物理删除的文件、依赖、数据与接口

- [x] D01 删除 `M/native_summary_card.go`，各业务卡片直接消费工具详情。 证据：文件已物理删除，`rg` 全仓零引用
- [x] D02 删除 `M/native_summary_card_model.go`，移除摘要卡动作猜测、别名解析和宿主业务跳转推断。 证据：文件已物理删除，`rg` 全仓零引用
- [x] D03 删除 `M/native_child_session.go`，子对话绘制交给已有 `transcript.ChildPane`，页头和任务 UI 分属 V09、V12。 证据：文件已物理删除；`V/collab/sidechat/panel.go`、`V/collab/subagents/panel.go`
- [x] D04 删除 `M/native_rich_surfaces.go`，移出通用可取消调用，PR 视图与 Diff 业务归 V15。 证据：文件已物理删除；`V/vcs/pullrequests/page.go`、`V/vcs/pullrequests/sidebar.go`
- [x] D05 删除 `M/native_media_gallery.go`，图片界面归 V17、V18。 证据：文件已物理删除；`V/ops/image/gallery.go`、`V/ops/image/card.go`
- [x] D06 删除 `M/native_terminal_session.go`，终端挂接租约和绘制分别归宿主与 V19。 证据：文件已物理删除；`M/terminal_host.go`、`V/ops/ssh/page.go`
- [x] D07 删除 `M/native_web_surface.go`，网页视口资源留在受控服务，外围界面归 V21 至 V24。 证据：文件已物理删除；`V/web/{preview,browser}/`、`internal/app/desktop/bridge/web/`
- [x] D08 删除 `L/rich_diff_view.go`，将仍被使用的纯组件提取到现有相应组件包，清除整页 `RenderDiffWorkspace`。 证据：文件已物理删除，`RenderDiffWorkspace` 全仓零引用
- [x] D09 删除 `L/rich_gallery_view.go`，清除整页 `RenderMediaGallery` 和专用工具卡构造器。 证据：文件已物理删除，`RenderMediaGallery` 全仓零引用
- [x] D10 删除 `B/scheduled/ui/index.html`。 证据：文件已物理删除
- [x] D11 删除 `B/scheduled/ui/app.js`。 证据：文件已物理删除
- [x] D12 删除 `B/scheduled/ui/styles.css` 及空 `ui/` 目录。 证据：`internal/plugin/builtin/scheduled/ui/` 目录已物理删除
- [x] D13 删除 `B/ops/usage/ui/index.html`。 证据：文件已物理删除
- [x] D14 删除 `B/ops/usage/ui/app.js`。 证据：文件已物理删除
- [x] D15 删除 `B/ops/usage/ui/styles.css` 及空 `ui/` 目录。 证据：`internal/plugin/builtin/ops/usage/ui/` 目录已物理删除
- [x] D16 删除两插件 `embeddedUI`、`//go:embed ui/*`、`UIFiles()`、`computeEmbeddedUIAssets`、`PageSlotEntry`、`SettingsSlotEntry`、专属摘要生成与 `embed`、`io/fs` 等失去用途的导入。 证据：`B/scheduled/{manifest,server}.go`、`B/ops/usage/{manifest,server}.go`，`rg` 全仓 0 命中
- [x] D17 从 `pluginruntime.BuiltinContractSpec`、`pluginhost.InProcessPluginSpec`、注册调用和测试夹具删除 `UIFiles`，内置清单清除对应 `Entry` 和 `UIAssets`。 证据：`rg "\bUIFiles\b" internal/plugin/{runtime,host} internal/app/shell` 0 命中
- [x] D18 删除 `host/inproc.go` 的 `BuiltinUIAssetsFS`、`collectBuiltinUIAssets`、`walkBuiltinUIAssets`、`hashBuiltinFSAsset`、`hashFSFileBounded`、`aggregateAssetDigests` 及内置资产分支。内置规格发现静态 UI 资产时报错。 证据：`internal/plugin/host/inproc.go`，`rg` 全部退役符号 0 命中
- [x] D19 删除 `Runtime.OpenUIAsset`、`RuntimeFacade.OpenUIAsset` 和 `M/theme_sync.go` 的内置 FS 分支。`BridgeReceiver.OpenUIAsset` 与 `Manager.OpenUIAsset` 只服务外置已验证的 staging 资源。 证据：`M/theme_sync.go:268`、`M/protocol_fs_assets_test.go:199`（`TestManagerOpenUIAssetReadsVerifiedExternalStagedFile`）
- [x] D20 删除 `B/vcs/worktree/ui_docs.go`。移除 `ui_session_docs.go` 的 `chipDisplayState`、芯片构造、徽标、提示与清空函数，保留删除风险判定和提示。 证据：`B/vcs/worktree/ui_docs.go` 已物理删除、`chipDisplayState` 0 命中；`B/vcs/worktree/ui_session_docs.go` 仅保留 `delete_note`
- [x] D21 删除 Worktree 的 `pageBindings`、表单分页、`execTurnPage`、`publishSettings`、`publishSessionChipFromCache`、`clearSessionChip` 和基于活跃会话的写目标回退。删除 `S` 的 `worktreeChipMounted`、`ensureWorktreeComposerChipMounted`、`mountWorktreeChip` 及 `S/wire_collab_worktree.go:232,403` 等全部直接调用。 证据：`rg` 全部退役符号 0 命中；`B/vcs/worktree/events_unmount_test.go:380`
- [x] D22 删除 `B/collab/sidechat/ui_settings.go` 及其表单发布、选项映射与失效调用，保留设置读写方法。 证据：`B/collab/sidechat/ui_settings.go` 已物理删除，`B/collab/sidechat/server_test.go:109`
- [x] D23 删除 `B/collab/subagents/ui_settings.go`、`settingsViewState`、`handleSettingsAction`、旧控件映射和 `publishSettings` 调用，保留角色读写和策略校验。 证据：`B/collab/subagents/ui_settings.go` 已物理删除，`B/collab/subagents/ui_mentions_test.go:328`
- [x] D24 删除 `B/vcs/pullrequests/ui_docs.go` 中账户表单、`settingsFormState`、账号控件后缀映射和 `server.go` 对应设置表单动作、发布与缓存，保留环境区和开始页。 证据：`settingsFormState` 0 命中；`B/vcs/pullrequests/ui_slots_test.go:105`
- [x] D25 删除 `B/ops/ssh/ui_docs.go` 中主机侧栏文档、分页行及关联数据，删除 `ui_actions.go` 中侧栏动作、主机映射和发布调用。保留独立的 SSH 偏好设置文档。 证据：`B/ops/ssh/rpc_sidebar_test.go:607`（`TestNativePageAndSidebarMountSeqEventDeliveryAndZeroLegacySidebarDoc`）、`B/ops/ssh/server_test.go:663`
- [x] D26 删除 `B/web/browser/settings_doc.go` 和 `settings_actions.go` 中表单构造、控件 ID、哈希映射及发布。必要的输入校验、设置缓存和授权操作迁入 `browser.settings` 后清除空文件。 证据：两文件均已物理删除；`B/web/browser/settings_rpc_test.go:56`
- [x] D27 删除 `B/collab/spawnsession/ui_documents.go` 的 `buildOfferComposerDocument`、`buildLinkedComposerDocument` 和对应按钮绑定。`ui_slots.go` 的输入区刷新改发完整业务状态，设置和环境区继续发文档。 证据：两退役函数 0 命中；`B/collab/spawnsession/ui_prompt_test.go:52,299`
- [x] D28 删除五个协作插件内 `SummaryCard` 系列展示类型、`summaryCard` 嵌套字段、构建函数和 `summary_card.updated` 生产消费。保留第 9.3 节指定的业务详情，检查工具输出、实时更新和夹具。 证据：生产代码 0 命中，仅保留反例断言（`B/collab/review/server_test.go:313`、`B/collab/sessions/server_test.go:434`、`B/collab/sidechat/server_test.go:723`）
- [x] D29 删除 `M/native_views.go` 的 `registerBuiltinNativeViews`、按 `Slot + Kind` 注册与查找的函数和通用整页渲染表。删除 `M/adapter*.go` 的 `renderHostNativeView` 及对应分支，保留统一挂载生命周期。 证据：两退役符号 0 命中；`M/native_views.go`、`M/native_views_test.go:97,376`
- [x] D30 删除 `RegisterRichNativeViews`、`RegisterChildSessionNativeViews`、`RegisterTerminalNativeView`、`RegisterWebSurfaceNativeView` 的全部调用及承载业务视图的依赖结构。删除 `ChildSessionNativeDeps.App`、`TranscriptHost` 直传。 证据：`rg` 全部 5 符号在 `internal/app/` 0 命中
- [x] D31 删除 `PresentationHostNative`、`UISlotDecl.NativeView`、`NativeViewKind`、`ValidNativeViewKind`、`isDeviceNativeViewKind`、枚举 `summary_card/diff/gallery/child_session/terminal/web_surface/diff_workspace/media_gallery/terminal_session` 的视图选择含义、`ChildSessionViewState.ViewKind`。保留同名业务 RPC、数据类型与能力常量。 证据：`pkg/pluginapi/`、`internal/`、`sdk/ts/` 生产代码 0 命中，`pkg/pluginapi/native_and_peer_test.go` 反例验证
- [x] D32 清除 Go 严格解码、JSON Schema、TS 类型和导出（含 `sdk/ts/src/views_device.ts:12`、`views_device_ssh.ts:20`、`views_device_web.ts:27` 视图原型导出常量）、`S/wire_device_web.go:293` 的 `webPanelSurfaceID` 读取、示例、测试夹具及文档中对应旧声明（保留同名业务 RPC 常量）。`host_native` 和 `nativeView` 仅能在拒绝测试、门禁与删除记录出现。声明这些旧接口或携带无 `Entry` 大页的外置包在 `ParseManifest`/发现/安装校验明确失败。 证据：`pkg/pluginapi/{manifest.go,manifest_validate.go,manifest-v2.schema.json}`、`sdk/ts/src/views_device*.ts`、`internal/plugin/host/trust/discovery_test.go:431`、`internal/plugin/runtime/local_inspect_test.go:152`、`internal/plugin/runtime/portability_web_test.go:3417`
- [x] D33 删除 `DispatchAction` 的模糊目标查找、`UIBatch.LookupCurrent`、无实例或无修订的提交入口、`draftKey(owner,docID)`、按最大版本选会话和手工构造的占位 `Revision`、伪手势（含 `M/gesture.go` 接受载荷自带令牌或随机兜底与 `L/start_pane.go` 伪手势）。物理删除 `S/plugin_runtime_wire.go` 的 `dispatchExternalSlotAction`、`ExternalUIAdapterConfig.OnSlotAction` 和 `fireAction` 的备用路径。 证据：`rg` 退役符号 0 命中；`L/stage1_consistency_test.go:67,132,214`、`M/stage1_hardening_test.go:36`
- [x] D34 删除 `nativePayloads[surfaceID]` 单槽覆盖式业务投递、无目标业务广播、失去消费者的 `NativeViewPayload` 和 `NativeViewPayloadSeq` 查询（Stage 3.1 随 7 个旧原生文件一次物理清除）。原生业务事件走同一受时序约束的订阅入口。 证据：`rg` 全部 3 符号在 `internal/app/shell` 0 命中；`M/native_views.go`、`M/manager.go:508`
- [x] D35 按所属阶段同步迁移测试与替身：Stage 1 更新 `S/plugin_integration_test.go`、`S/plan10_ui_acceptance_test.go` 等改签调用方；Stage 3.1/3.2 随一次性切换同步迁移 `M/native_*_test.go`、`L/rich_surfaces_test.go`、`M/protocol_fs_assets_test.go` 有效断言并删净旧夹具，同时更新 `contract_portability_test.go`（含内嵌仓外源码）与 6 个 `internal/plugin/runtime/portability_*_test.go`（移除已删 `SummaryCard`/`ViewKind` 断言、按依赖成对剔除空入口页面及其专属侧栏如 `ops/ssh` 的 `page_sidebar` 并调整挂载断言），补齐外置包携带无入口大页及 `host_native`/`nativeView` 的拒载反例。拒绝、资源与性能反例须在新入口逐项可运行。 证据：`M/native_views_test.go`、`M/protocol_fs_assets_test.go`、`internal/plugin/runtime/contract_portability_test.go`、`internal/plugin/runtime/portability_*_test.go`（含 `portability_web_test.go:3417` `TestPortabilityWebRejectsEmptyEntryAndRetiredHostNative`）
- [x] D36 确认待删除 SQL 表、列、索引、外键、迁移文件和持久化用户记录的集合均为空。核验 `sessions.db` v6、工作树、调度、账本、媒体、凭据与插件 KV 不含这批已删除视图专用数据库对象。禁止以清旧名义清库或清空用户目录。 证据：`internal/core/session/schema.go:19`（`CurrentSchemaVersion = 6`，DDL 零新增/删除视图专用表列）
- [x] D37 保证退役的 `internal/app/shell/builtin/`、`internal/app/state/extensions/plugins/registry.go`、副本、旧构造函数别名和双写分支均不存在。清除新增死代码、失效依赖边与对应基线项。 证据：两路径均物理不存在，`scripts/ci/check-imports.sh` 拦截回潮
- [x] D38 删除 `B/collab/spawnsession/manifest.go` 的 `ProposalCardSlotID`、`rpcProposalStart`、`rpcSessionOpen` 和对应解析分支。清单只使用 V07 的真实提案工具槽。删除 `S/wire_collab_worktree.go` 中以重复挂载提醒来刷新的调用。 证据：`rg` 3 退役符号 0 命中；`S/wire_collab_worktree.go:512` 改用 `DispatchHostNativeViewEvent("scheduled.changed")`
- [x] D39 删除 `internal/plugin/runtime/services_wire.go` 中把通知拆成 `surfaceID,topic,payload any` 的 `SetUIHTMLPublishEventCallback` 转发和 `M/theme_sync.go` 中 HTML 事件再投给原生视图的调用。`state.sync` 只送现有外置页面订阅方。删除 `S/wire_device_web.go` 中为避免覆盖原生状态而设的空 ID 过滤特例。 证据：`SetUIHTMLPublishEventCallback` 0 命中；`internal/plugin/runtime/services_wire.go:231`、`internal/plugin/runtime/stage1_runtime_regression_test.go:139`、`S/wire_device_web.go:246,258`

### 9.2 数据、业务所有者、传输和真实 UI 接线

- [x] W01 使用新建临时会话库验证版本 6，写入父会话、关联记录、媒体引用、队列、草稿块和交互块，永久删除后逐表断言级联，`foreign_key_check` 零行。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W01_SQLiteV6Cascade`）
- [x] W02 使用已初始化 v6 库重复启动和重开，确认无新增迁移。验证归档与关闭保留记录，删除会话后 `spend` 记录仍可统计和导出。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W02_SQLiteV6ReopenArchiveAndSpendRetention`）
- [x] W03 `run.go → RegisterBuiltinContractPlugins → Runtime.RegisterBuiltinContractPlugin → Host.RegisterInProcessPlugin → CatalogSnapshot` 启动 14 份可发现的契约规格，按需激活，真实装配检出全部 27 个静态键（V01–V25 + V13b `subagent-delivery` + V15b `pull-requests-sidebar`）且各一次。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W03_W04_CatalogCacheAndOriginIsolation`）、`S/builtin_views_bindings_test.go`（`TestBuiltinViewBindings`）、`S/plugin_runtime_wire_test.go`（`TestBootstrapBuiltinPluginsAndValidateBindings`）
- [x] W04 `initPluginUIManager → wirePluginRuntimeV2 → ExternalUIAdapter.catalogSnapshot → buildSlotCatalogCache` 对同 ID 异来源、停用、替换、重启、顺序变化分别验缓存与权限。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W03_W04_CatalogCacheAndOriginIsolation`）、`M/stage1_hardening_test.go`、`S/plan13_ui_acceptance_test.go`（`TestPlan13SettingsPluginsAll14HotToggleMatrix`）
- [x] W05 `sidebar/rail → BuildRailPage`、`BuildRailPageSidebar`、`settings/dialog → BuildPluginSettingsBody`、`panel/frame → BuildPanelBody` 全部经真实应用入口进入对应视图，导航、搜索、徽标及多窗可达。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W05_W06_ShellEntriesAndProtectedApproval`）、`S/sidebar_page_sidebar_e2e_test.go`（`TestSSHCustomSidebarFullShellE2EAndVisual`、`TestPullRequestsCustomSidebarFullShellE2E`）
- [x] W06 `chat/composer → BuildComposerChips/BuildComposerAbove`、`chat/transcript → BuildToolCard`、`chat/tools → BuildRequestCard` 在同窗分屏和副窗带齐作用域，验证受保护请求始终由核心处理。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W05_W06_ShellEntriesAndProtectedApproval`）、`M/stage1_hardening_test.go`、`V/vcs/worktree/chip_test.go`（`TestBuildChipDualSplitIsolationAndFocusBinding`）
- [x] W07 `worktree.json` 与项目 Git 状态 → 工作树协调器 → `capext/worktree_collab_ops.go` → `B/vcs/worktree/handlers.go` → `worktree.status/set_project_pick` → V01。双会话相同文档 ID 下点击非活跃会话，只有原目标改变。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W07_W08_WorktreeRoundTrip`）、`V/vcs/worktree/chip_test.go`（`TestBuildChipDualSplitIsolationAndFocusBinding`）、`S/t01_legacy_parity_test.go`（`TestIsSessionRunningAsync_FailClosedOnTimeoutOrCancel`）
- [x] W08 受管列表与配置 → Worktree 所有者 → `worktree.list/get_config/save_config/merge/sync/abort_sync/clean/remove/clear_error` → V02，确认、取消、并发中止、失败、删除提示和重开结果逐项验证。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W07_W08_WorktreeRoundTrip`）、`V/vcs/worktree/settings_test.go`（`TestBuildSettingsRemoveConfirmLocksTargetDirtyGuardCleanAndSwitchRollback`）、`S/plan09_ui_acceptance_test.go`（`TestPlan09WorktreeLifecyclePermissionDiffCommentsAndPluginDisabled`）
- [x] W09 `tasks.json → ScheduledTaskStore → ScheduledTaskScheduler → B/scheduled/rpc.go → scheduled.* → V03`。从界面创建、修改、运行，验证只启动一次回合，实际完成或失败回流 `alert`、徽标、已读和执行会话。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W09_ScheduledRoundTrip`）、`S/scheduled_e2e_test.go`（`TestScheduledM5SevenPluginsRailPageRunAlertAndNotifications`）、`S/t01_legacy_parity_test.go`（`TestOverlapGuardSubagentsBgJobsAndWaitingApprovalBadge`）、`S/plan09_ui_acceptance_test.go`（`TestPlan09ScheduledColdStartGuardVirtualClockSingleFlightAndNotifications`）
- [x] W10 `review/intent.md` 与审查设置 → `handleBriefTool`、`handleReviewCommand` → `BriefDetails`、开始页与文档 → V04，打开正确会话的预览并验证路径授权。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W10_W11_ReviewAndSessionsRoundTrip`）、`V/collab/review/brief_card_test.go`（`TestBuildBriefRenderPreviewErrorsAndDualThemes`）、`S/plan07_ui_acceptance_test.go`
- [x] W11 会话、消息与回执 → `capext/peer_sessions*.go` → `B/collab/sessions` → `SendMessageDetails`、`open_session` → V05，逐态断言目标与焦点。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W10_W11_ReviewAndSessionsRoundTrip`）、`V/collab/sessions/receipt_card_test.go`（`TestBuildReceiptFiveStatesExpandJumpSplitAndDualThemes`）、`S/plan07_ui_acceptance_test.go`
- [x] W12 `state`、`settings` 和原请求 → `B/collab/spawnsession` → `offer.accept/decline/never_ask/dismiss` → V06，超时、撤销和拒绝均无重复启动，排队数随宿主变化。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W12_W14_SpawnSessionRoundTrip`）、`V/collab/spawnsession/offer_view_test.go`（`TestOfferCardEnterExitMotionAndReactiveExtraCount`、`TestOfferCardHostManagedMotionZeroExitCollapse`）、`B/collab/spawnsession/ui_prompt_test.go`
- [x] W13 提案与子会话 → `launch.go`、`report.go` → `proposal.update_options/approve/dismiss` → V07，启动失败回收占用，重复确认仅有一条派生关系。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W12_W14_SpawnSessionRoundTrip`）、`V/collab/spawnsession/tool_card_view_test.go`（`TestToolCardWorktreeModelEffortBusyRetryAndHandOff`）、`B/collab/spawnsession/launch_report_test.go`（`TestProposalApprovalLaunchWorktreeFailureRollbackAndRetry`）、`S/plan10_ui_acceptance_test.go`
- [x] W14 `SpawnLink` 与活动询问 → `ui_slots.go` 的会话定向通知 → V08，验证父子跳转、状态清理及与 V06 的排他决策。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W12_W14_SpawnSessionRoundTrip`）、`V/collab/spawnsession/composer_view_test.go`（`TestComposerOfferFallbackFrostedCardCleanupAndV06Exclusivity`）、`B/collab/spawnsession/ui_prompt_test.go`（`TestComposerOfferEventRPCAndProposalDismissClear`）
- [x] W15 `bindings`、`marks` 与会话队列 → `B/collab/sidechat` → `child_session.state`、`slot.invoke`、`panel.beforeClose` → V09，真实选择区和队列动作均能进入正确子对话。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W15_W17_SideChatRoundTrip`）、`V/collab/sidechat/panel_interactions_test.go`（`TestPanelTaskStripActionsQuoteInjectionAndQueueHandoff`、`TestPanelCloseConfirmDialogEmptyDirectCloseAndDontAskPersistence`）、`S/collab_plugins_e2e_test.go`
- [x] W16 `delivery.TaskLedger` 与父队列 → `capext/worktree_collab_parent_queue.go` → `sidechat.dispatch_action` → V10，覆盖所有去向，截断和删除同步取消。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W15_W17_SideChatRoundTrip`）、`V/collab/sidechat/dispatch_card_test.go`（`TestDispatchCardFourDestinationsPeersModelEffortAndOpenSessionJump`）、`internal/plugin/runtime/capext/worktree_collab_parent_queue_test.go`（`TestParentQueueCascadeSideChatTruncatedPrecision`）、`S/plan10_ui_acceptance_test.go`（`TestPlan10ScenarioDParentTruncateCascadeClearsSubtasksAndQueue`）
- [x] W17 SideChat 设置 KV → `sidechat.get_settings/set_settings/set_default_model` → V11，保存后主界面更新，重启加载同值。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W15_W17_SideChatRoundTrip`）、`V/collab/sidechat/settings_test.go`（`TestSettingsLoadModelPickerFollowMainConfirmAndErrorRecovery`）
- [x] W18 子任务账本 → `B/collab/subagents/ui_panel.go` → `child_session.updated`、`subagents.select_task/stop_task` → V12，选择与停止仅影响目标任务。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W18_W20_SubagentsRoundTrip`）、`V/collab/subagents/panel_test.go`（`TestPanelLocalChildSessionPureSingleHeaderAndStop`）、`B/collab/subagents/ui_mentions_test.go`（`TestSingleInstancePanelRebindsOnSessionSwitchAndSelectTask`）
- [x] W19 任务快照 → `ui_cards.go` → `TaskToolDetails` → V13，验证本地子会话及 `provider_native` 两类来源，空子会话 ID 保持只读。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W18_W20_SubagentsRoundTrip`）、`V/collab/subagents/task_card_test.go`（`TestTaskCardMCPParsingAndCardUpdatedTaskIDFilter`、`TestTaskCardProviderNativeAndEmptyChildStrictlyReadOnly`）、`S/plan10_ui_acceptance_test.go`
- [x] W20 角色来源、用户 KV、工具策略 → `roles.go` 与 `ui_settings_crud.go` → `subagents.list_roles/save_role/delete_role/set_choice/set_disabled` → V14，保存后提及、面板、实际运行策略一致。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W18_W20_SubagentsRoundTrip`）、`V/collab/subagents/settings_page_test.go`（`TestSettingsScopeFilteringOverridesAndModelThinking`）、`V/collab/subagents/settings_editor_test.go`（`TestSettingsEditorCreateEditRestoreDeleteAndDrafts`）、`B/collab/subagents/ui_mentions_test.go`
- [x] W21 托管端与 `read_state` → `pullrequests.Service` → `diff_workspace.list/detail/patch/action` → V15。提交失败保留草稿，成功只清提交版本，重新加载确认托管端实际结果。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W21_W22_PullRequestsRoundTrip`）、`V/vcs/pullrequests/page_test.go`（`TestPageReviewIsolationConfirmFailurePreservesDraftAndAgentHandoff`）、`V/vcs/pullrequests/page_diff_test.go`（`TestDiffLazyLoadCollapsedNeverBuildsEditorAndCacheReleases`）、`S/sidebar_page_sidebar_e2e_test.go`（`TestPullRequestsCustomSidebarFullShellE2E`）
- [x] W22 `accounts`、密封凭据 → `VerifyAndSaveAccount`、`Store.SetEnabled/Delete` → `pr.accounts.*` → V16。验证失败、密封写入失败、删除与禁用后检查安全视图、凭据及缓存一致。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W21_W22_PullRequestsRoundTrip`）、`V/vcs/pullrequests/accounts_page_test.go`（`TestAccountsVerifyBeforeSaveZeroEchoAndDraftPreservation`）、`B/vcs/pullrequests/accounts_rpc_test.go`、`S/plan08_ui_acceptance_test.go`
- [x] W23 图片分块、媒体、谱系 → `ops/image.Store` → `media_gallery.list/detail/action`、`image.get_panel_width`、`image.set_panel_width` → V17，重开核对尺寸、关系边、关联会话和批注结果。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W23_W24_ImageRoundTrip`）、`V/ops/image/gallery_interactions_test.go`（`TestGalleryLineageTreeBranchesAndNodeSwitch`）、`B/ops/image/panel_width_lifecycle_test.go`、`S/plan08_ui_acceptance_test.go`（`TestPlan08ImageGenerateToolCardGalleryLightboxLineageAndAttachAuth`）
- [x] W24 生图工具结果 → `ops/image/tool.go` 与媒体授权服务 → V18 → 实际灯箱和草稿。失败无越权引用，删除原会话后不再显示已失效记录。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W23_W24_ImageRoundTrip`）、`V/ops/image/card_test.go`（`TestCardMultiLightboxChromeFlightPopoutIsolationAndFlashZeroShift`）、`V/ops/image/gallery_test.go`（`TestGalleryDetailOverlayKeyboardNavigationLightboxAndSessionDelete`）、`S/plan08_ui_acceptance_test.go`
- [x] W25 `ssh-hosts.vault` → `sshhost.Service` → `terminal_session.*` → V19。真实隔离 SSH 服务完成信任确认、连接、键入、窗口大小同步、SFTP 双向校验和取消、断开及租约撤销。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W25_W26_SSHRoundTrip`）、`V/ops/ssh/sftp_test.go`（`TestSFTPUploadDownloadPickLocalPathAndCancelLateProgressGuard`）、`M/terminal_host_test.go`（`TestTerminalRelayReattachZeroByteLossAndReleaseCleanup`）、`internal/plugin/runtime/capext/device_ssh_ops_test.go`（`TestCapSSHLeasePreCheckInFlightRollbackAndRevokeCleanup`）
- [x] W26 `sshhost.Store.ListPublic` 与连接状态 → `terminal_session.state/action` → V20，刷新不丢搜索焦点，侧栏和工作区选中同一连接，跨连接指标无串投。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W25_W26_SSHRoundTrip`）、`V/ops/ssh/sidebar_hosts_test.go`（`TestSidebarSearchPreservesFocusAcrossRefreshConnectThemeAndLocale`）、`S/sidebar_page_sidebar_e2e_test.go`（`TestSSHCustomSidebarFullShellE2EAndVisual`）、`internal/plugin/runtime/capext/sshhost/sftp_metrics_test.go`（`TestMetricsPollerPauseZeroPacketsAndResume`）
- [x] W27 预览工具与制品 → `capext_web_preview.go` → `web_surface.state` → V21。流式期无网页实例，激活后为真实制品，移交后旧卡片无活动页面。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W27_W30_PreviewAndBrowserRoundTrip`）、`V/web/preview/card_test.go`（`TestPreviewCardPosterActivationNoGestureAndLiveViewportGesture`）、`S/web_surfaces_e2e_test.go`、`$PLUME_UI_EVIDENCE/views/summary.md`（T09）
- [x] W28 制品与调参存储 → `desktop/bridge/web` → `web_surface.sync_mount/tweaks/action` → V22，页面实际值、发送内容、焦点暂停和重挂结果一致。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W27_W30_PreviewAndBrowserRoundTrip`）、`V/web/preview/panel_tweak_test.go`（`TestPreviewPanelBlurAndHiddenPauseResumeAndFocusedPopout`）、`S/t01_legacy_parity_test.go`（`TestPreviewCopyFullPageWritesClipboardAndRejectsMissingWriter`）、`$PLUME_UI_EVIDENCE/views/summary.md`（T09）
- [x] W29 浏览器资源和授权 → `capext_web_browser.go`、`web/browser/rpc_actions.go` → `link.open`、`web_surface.state/sync_mount/navigate/action` → V23。浏览、审批、检视、弹窗、标签和移窗走真实网页引擎。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W27_W30_PreviewAndBrowserRoundTrip`）、`S/web_surfaces_e2e_test.go`、`S/t01_legacy_parity_test.go`（`TestOnPageTitleUpdatedNarrowsSignalsAndDeduplicates`、`TestT1EnsureBrowserPopoutNotifiesPanelDomain`）、`$PLUME_UI_EVIDENCE/views/summary.md`（T08）
- [x] W30 受控浏览器设置 → `WebBrowser().Settings` → `browser.settings` → V24，验证偏好、书签、同步确认和取消，工具栏即时刷新。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W27_W30_PreviewAndBrowserRoundTrip`）、`V/web/browser/settings_test.go`（`TestBrowserSettingsChromeSyncConfirmCancelProfileRetryAndCleanup`）、`B/web/browser/settings_rpc_test.go`、`internal/app/desktop/bridge/web/browser_chrome_darwin_test.go`
- [x] W31 `spend` 与会话展示信息 → `ops/usage` 聚合 → `usage.query/exportCsv` → V25，独立计算夹具总数和费用，核对图表、CSV 行、编码、导出许可及取消。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W31_UsageRoundTrip`）、`V/ops/usage/usage_charts_test.go`、`V/ops/usage/usage_export_and_reactive_test.go`、`B/ops/usage/server_test.go`
- [x] W32 第 5 节所列声明式与命令入口逐一真实触发，`session-status-cards` 两个槽位单独回归。主页面、侧栏、输入区和设置区无重复、空白或不可达项。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W32_DeclarativeCommandsAndSessionStatusCards`）、`S/host_slots_test.go`（`TestHostSlotsSidebarMenuClickCmdKAndShortcuts`）、`M/adapter_p0_test.go`
- [x] W33 `PublishUI → UIBatch → Runtime.deliverSnapshot → pluginsurface → UIActionRequest` 原样返回目标身份，模拟同名不同会话、已失效修订和旧代操作，断言零错投。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W33_IdentityAndStaleActionZeroMisdelivery`）、`L/stage1_consistency_test.go`、`internal/plugin/host/transport/transport_session_scope_test.go`
- [x] W34 `MountUI → 通知 → ui.rpc → 业务提交 → 实际重读 → UnmountUI` 在挂载中断、停用重启、超时、取消、乱序、重挂、窗口关闭和退出时完整回收且无旧回写。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W34_W35_All27ColdStartMountRPCUnmountAndRaces`）、`M/stage1_hardening_test.go`、`internal/plugin/host/stage1_mount_rpc_regression_test.go`
- [x] W35 每个 V 编号以冷启动的真实 `pluginsdk.Server` 成功完成 `OnUIMount` 与 `OnUIUnmount`。逐个验证首个事件抢在回执前、挂载提交被拒、旧卸载晚于新挂载和首次打开失败后重试。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip/W34_W35_All27ColdStartMountRPCUnmountAndRaces` 含 4 组竞态与真卸载子测：`all_13_contract_specs_real_plugin_unmount_proof`、`early_event_before_mount_commit_buffers_and_delivers_in_order`、`rejected_mount_releases_and_retry_succeeds`、`stale_unmount_after_remount_never_tears_down_new_instance`）

### 9.3 新增与修改的接口、字段全集

本节列出本次交付的跨包接口及数据增删。已有 DTO 以源类型为唯一字段定义，直接使用或按其 JSON 字段严格解码。`string` 标识均为原始业务标识，时间单位沿用各 DTO。方法名中的点号是协议原文。删除签名和字段同时按 D01 至 D39 核销。包内临时变量、私有 UI Signal 和测试局部夹具不进入协议。

- [x] I01 `M.ExternalSlotEntry` 新增 `Origin string`，原 `Generation string` 仅代表目录代际。`catalogFingerprint` 纳入 `Origin`，删除 `Slot.NativeView` 输入。 证据：`M/types.go:120-128`、`M/stage1_hardening_test.go:549`
- [x] I02 `M.NativeViewKey` 最终字段为 `PluginID string`、`Slot pluginapi.UISlotKind`、`SlotID string`。`NativeViewRenderer` 为 `func(pluginsurface.View)`。`Manager.RegisterNativeView(key NativeViewKey, render NativeViewRenderer) error` 在 `initPluginUIManager` 阶段登记（重复键/空函数报错），待 `RegisterBuiltinContractPlugins` 完成后统一调用 `ValidateBuiltinViewBindings(catalog) error` 核验清单缺槽与类型匹配并返回错误链。`LookupNativeView(entry ExternalSlotEntry) (NativeViewRenderer, bool)` 校验可信来源后按键取函数（另提供 `HasNativeViewKey(key NativeViewKey) bool` 守护混合槽位单生产者）。禁止向插件导出注册方法（Stage 3.1 一次性切换并彻底清除旧 `NativeViewKind` 分支，零过渡双轨）。 证据：`M/native_views.go:26-200`、`M/native_views_test.go:97`
- [x] I03 `L.View` 的身份字段为 `PluginID, SlotID, SurfaceID, InstanceGeneration, SessionID, OwnerSessionID, PaneID, WindowID string`、`MountSeq uint64`、`TabID int`。宿主按已提交挂载填入，禁止由插件自报。`NativeViewContext` 只在 M 内作挂载输入，删除 `Kind`，保留原窗口资源信息在宿主端。 证据：`L/view.go:14-26`、`M/native_views.go:36-56`、`L/stage1_consistency_test.go:20`
- [x] I04 `L.View` 展示输入为 `Width, Height ui.Reader[float32]`、`Shown ui.Reader[bool]`、`Popout bool`、`InitialContext json.RawMessage`。`buildToolCardContext` 复用 `paneId,sessionId,callId,toolName,status,summary,result,partial,liveOutput,pending,done,isError,durationMs,input,details`，请求卡复用 `sessionId,requestId,callId,kind,toolName,title,summary,payload`，补齐 `PaneID,WindowID` 的本地绑定。尺寸和可见性变化不得作为重挂键。`L.View` 的 `ExtraCount func() int`、`ExpiresAt time.Time`、`HostManagedMotion bool` 仅供请求卡使用，禁止序列化函数。 证据：`L/view.go:28-38`、`L/stage1_consistency_test.go:20`、`V/collab/spawnsession/offer_view_test.go:109,198`
- [x] I05 `L.View` 调用字段为 `Call func(method string, args json.RawMessage, done func(json.RawMessage, error))`、`Subscribe func(receive func(topic string, payload json.RawMessage)) func()`、`Gesture func(actionID, targetID string) (string, error)`。调用上下文和取消归挂载所有，订阅返回注销函数，回调只在对应 UI 线程执行。宿主强制目标与方法权限，失败显式回传。`View` 无通用宿主对象和原始后端指针。 证据：`L/view.go:40-42`、`M/native_views_test.go:225`
- [x] I06 全部 27 个静态原生入口（`V01`–`V25` 含 1:1 复刻增补的 `V13b` `subagents.BuildDelivery` 与 `V15b` `pullrequests.BuildSidebar`/`BuildSidebarWithDeps`，另 `V16` 提供 `pullrequests.BuildAccounts`/`BuildAccountsWithDeps`）首参统一为 `v pluginsurface.View`，无宿主资源依赖时无其他参数，有依赖时仅加同包 `deps Deps`（或细分子页 `SidebarDeps`/`AccountsDeps`）。装配闭包只传实际使用字段。27 项注册在 `S/wire_collab_worktree.go`（3）、`S/wire_collab_subsessions.go`（12）、`S/wire_device_surfaces.go`（5）、`S/wire_device_ssh.go`（2）、`S/wire_device_web.go`（5）现有职责内完成，不在 M 内分派业务。 证据：`S/wire_collab_worktree.go:141`、`S/wire_collab_subsessions.go:96`、`S/wire_device_surfaces.go:90-114`、`S/wire_device_ssh.go:123-126`、`S/wire_device_web.go:437-457`、`S/plugin_runtime_wire_test.go:889`
- [x] I07 `collab/sidechat.Deps`：`ModelPicker func(ModelPickerOptions)`、`BuildChild func(childSessionID string, aboveComposer func())`、`AddChildQuote func(childSessionID, quoteText, fromLabel string) bool`；`collab/spawnsession.Deps`：`ModelPicker func(ModelPickerOptions)`、`ResolveThinking func(sessionID, modelID string) ModelThinkingInfo`；`collab/subagents.Deps`：`ModelPicker func(ModelPickerOptions)`、`BuildChild func(childSessionID string, cfg ChildPaneConfig)`、`EngineMeta func(provider string) (displayName, icon string, ok bool)`、`DraftInParent func(parentSessionID, text, toast string)`、`OnSelectedTask func(parentSessionID, taskID string)`、`SettingsCatalog func() SettingsCatalog`、`ChildLiveMeta func(childSessionID string) ChildLiveMeta`、`OnChildOverlayChange func(open bool)`（均在宿主装配期绑定当前视图及已验证父会话）。 证据：`V/collab/sidechat/deps.go:78-86`、`V/collab/spawnsession/deps.go:36-41`、`V/collab/subagents/deps.go:88-105`、`S/wire_collab_subsessions.go:97-118`
- [x] I08 `collab/review.Deps`：`Preview func(sessionID, relPath string) error`（受控文件预览）；`collab/sessions.Deps`：`OpenSession func(targetSessionID string, split bool) error`（窗格路由）；`vcs/worktree.Deps`：`Reveal func(sessionID string) error`、`RevealRoot func(sessionID string) error`、`NotifyError func(msg string)`、`UIFontSize func() float32`、`ApplyDiffComments func(sessionID, text string) error`、`PickRootDir func(done func(string, error))`、`ArchiveSession func(sessionID string) error`（均在已绑定回调内校验目标会话与权限）。 证据：`V/collab/review/brief_card_model.go:24-27`、`V/collab/sessions/receipt_card_model.go:21-24`、`V/vcs/worktree/deps.go:21-36`、`S/wire_collab_worktree.go`
- [x] I09 `vcs/pullrequests.Deps`：`NewDiffCache func() *diffstream.DiffStateCache`、`EditorTheme func(theme.Palette) *editor.Theme`、`ApplyResult func(pluginapi.DiffWorkspaceActionResponse) error`、`WindowFocused func() bool`、`HandoffToAgent func(HandoffRequest)`，另 `SidebarDeps{CloseDrawer func()}` 与 `AccountsDeps{AuthorizeVerifyHost func(baseURL string) func()}`；`ops/image.Deps`：`Bitmap func(mediaRef string, maxSide int) (*ui.Bitmap, bool)`、`Annotate func(mediaRef string, saved func(string))`、`ApplyResult func(pluginapi.MediaGalleryActionResponse) (ActionOutcome, error)`、`SetLightboxOwned func(mediaRef string)`、`LocateInSession func(sessionID, callID, mediaRef string)`、`Flight func(key, mediaRef string, from, to ui.Rect, opening bool)`、`SaveMedia func(mediaRef string) error`、`RevealMedia func(mediaRef string) error`。位图未命中异步加载，资源错误经当前视图反馈。 证据：`V/vcs/pullrequests/deps.go:28-39`、`V/vcs/pullrequests/workspace_refresh.go:20-29`、`V/ops/image/deps.go:23-40`、`S/wire_device_surfaces.go:88-130`
- [x] I10 `ops/ssh.Deps`：`BuildTerminal func(connectionID string)`、`BuildAssistant func(headerSlot, emptySlot, aboveComposerSlot func())`、`CaptureTerminalTail func(connectionID string, maxLines int) string`、`SendAssistantPrompt func(text string) bool`、`PickLocalPaths func(opts LocalPathPickOptions, done func([]string, error))`、`AuthorizeDroppedFiles func(paths []string) ([]string, error)`、`ExportTemplate func(absDir string, done func(string, error))`、`PrepareBatch func(hostIDs []string, command string) (BatchSnapshot, error)`、`ExecuteBatch func(snap BatchSnapshot, done func([]BatchResult, error))`、`NotifyToast func(text string, isError bool)`、`CopyText func(string) error`。`TerminalConn` 与 `TerminalAttachment` 留在 `M/terminal_host.go`（宿主终端挂载租约，禁入插件 RPC）。`ops/usage.Deps`：`PickExportDir func(done func(string, error))` 只返回已授权目录或取消结果。 证据：`V/ops/ssh/deps.go:58-82`、`V/ops/usage/settings.go:23-27`、`M/terminal_host.go`、`M/terminal_host_test.go:66`
- [x] I11 `web/browser.Deps`：`BuildViewport func(resourceID string)`、`WebViewAvailable func() bool`、`Focused func() bool`；`web/preview.Deps`：`BuildViewport func(resourceID string)`、`WebViewAvailable func() bool`、`HasLiveHandle func(snapshotID string) bool`、`Focused func() bool`、`Poster func(snapshotID string) *ui.Bitmap`、`MarkGesture func(snapshotID string)`。窗口工厂与 `SyncMount/LiveWebView/SetMounted` 封装于宿主回调，`PanelBodyReq.OwnerSessionID`、`Shown`、`WindowID` 与面板序号贯通。 证据：`V/web/browser/deps.go:58-65`、`V/web/preview/deps.go:9-16`、`S/wire_device_web.go:420-486`
- [x] I12 真实宿主挂载回执在 `Host.MountUI`、`Runtime.MountUI`、`RuntimeFacade.MountUI` 统一返回 `(json.RawMessage, string, error)`，第二项为实际 `instanceGenTag`，失败时为空。`transport.MountUI` 和外部 `ui.mount` 响应体沿用现有格式。所有调用点、接口实现和替身同步更新。 证据：`internal/plugin/host/registry_actions.go:37`、`internal/plugin/runtime/ui_bridge.go:41`、`M/types.go:145`、`internal/plugin/host/stage1_mount_rpc_regression_test.go:22`
- [x] I13 `M.nativeViewInstance` 增加 `instanceGeneration string`、`windowID, paneID string`，`M.surfaceInstance` 增加 `instanceGeneration string`。`Manager.UnmountNativeView(surfaceID string, mountSeq uint64, reason string) bool` 精确拆除指定挂载。`Host.UnmountUI`、`Runtime.UnmountUI`、`RuntimeFacade.UnmountUI` 统一为 `(ctx context.Context, pluginID, instanceGeneration string, body pluginapi.UIUnmountBody) error`，旧代和失效序号不能触达新实例。`SyncNativeViewMountSeq` 与移窗时的实际 `WindowID` 同步。所有本地挂载撤销与远端 `UIUnmountBody` 使用同序号。 证据：`M/types.go:153-166`、`internal/plugin/host/registry_actions.go:77`、`internal/plugin/runtime/ui_bridge.go:61`、`M/stage1_hardening_test.go:480`
- [x] I14 `Host.InvokeUIRPC`、`Runtime.InvokeUIRPC`、`RuntimeFacade.InvokeUIRPC` 的参数统一为 `(ctx context.Context, pluginID, instanceGeneration string, mountSeq uint64, req pluginapi.UIRPCRequest)`，结果沿用 `(pluginapi.UIRPCResponse,error)`。已挂载调用强制正序号与真实代际，执行前在选中的活动实例内核对。仅已声明的非挂载命令型调用可使用空代际与零序号，依据宿主调用来源与槽位白名单核准。`UIRPCRequest` 线字段仍为 `surfaceId,method,sessionId,args`。 证据：`internal/plugin/host/registry_actions.go:118`、`internal/plugin/runtime/ui_bridge.go:33`、`M/types.go:147`、`internal/plugin/host/stage1_mount_rpc_regression_test.go:22`
- [x] I15 `pluginapi.UIPublishBody` 新增 `MountSeq uint64`，JSON `mountSeq,omitempty`。定向原生通知回填 `UIMountRequest.MountSeq` 和正 `Revision`。同步 `pkg/pluginapi/wire_encode.go`、`wire_bodies.go` 的 `DecodeUIPublishBody`、Go SDK 的 `PublishUI`、`sdk/ts/src/protocol.ts` 的 `UIPublishBody.mountSeq?: number`、消息校验及边界测试。`process.go` 从真实实例添加代际。`pluginhost.Config.OnUIHTMLPublish`、`Host.onUIHTMLPublish`、`Host.SetUIHTMLPublishCallback` 与 `Runtime.SetUIHTMLPublishCallback` 回调统一为 `func(pluginID, instanceGeneration string, body pluginapi.UIPublishBody)`。原生目标直达 `Manager.DispatchNativeViewEvent(pluginID, instanceGeneration string, body pluginapi.UIPublishBody) bool`；同步更新 `runtime/state_resources.go` 为外置 HTML 保留独立的 `state.sync` 通知通道。 证据：`pkg/pluginapi/pluginapi_test.go:599`（`TestDecodeUIPublishBodyMountSeq`）、`internal/plugin/host/registry.go:107,228`、`internal/plugin/runtime/services_wire.go:231`、`M/manager.go:508`、`sdk/ts/src/protocol.ts`
- [x] I16 `UIBatch.PublishedDocument`、`pluginsurface.Surface` 与 `L/start_pane.go` 的 `StartPaneEntry` 增加 `SurfaceID string`（更新 `StartPaneItems` 查找与指纹）。`PublishForSession` 在 `generation` 后接收 `surfaceID, sessionID string`，`host/transport/transport_inbound_notify.go` 与 `host/registry_actions.go` 规范化、保存并回传真实 `SlotID`。`docKey` 增加 `surfaceID string`。`Lookup(pluginID,generation,surfaceID,sessionID,docID string) (PublishedDocument,bool)` 精确查找。`deliverSnapshot`、克隆、排序、清空与撤销传递同一身份。 证据：`internal/plugin/host/uibatch/ui_batch.go:23,197`、`internal/plugin/host/uibatch/session_scope.go:57`、`L/surface.go:18-26`、`L/stage1_consistency_test.go:67`、`internal/plugin/host/transport/transport_session_scope_test.go:69`
- [x] I17 `L.ActionCallback` 与 `Runtime.OnAction` 签名为 `func(owner,generation,surfaceID,sessionID string,event uischema.ActionEvent) error`。`Host.DispatchActionForGeneration` 首参再加 `ctx context.Context`。`State.SubmitActionForRevision` 输入为实际 `Surface`、`mountID string`、`actionID string`，使用 `Surface.Revision` 与已绘制快照核对。更新设置、侧栏、开始页、快捷键、按钮、控件提交、`adapter_terminal.go`、Runtime 初始化与测试。 证据：`L/surface.go:29`、`L/action.go:30`、`internal/plugin/host/registry_actions.go:209`、`L/stage1_consistency_test.go:67,548`
- [x] I18 草稿身份包含 `owner,generation,surfaceID,sessionID,docID,mountID string`。字段按 `ID + Kind` 索引，记录 `editSeq,submittedSeq uint64` 和 `dirty bool`。交互控件从当前已绘制快照读取动作。投递排队成功不代表保存成功，只有对应业务回执或已提交值的权威回显可清除脏标记。 证据：`L/draft.go:28-80`、`L/stage1_consistency_test.go:214,376,443`
- [x] I19 `M.ExternalUIAdapter` 的输入区入口携带 `sessionID,paneID,windowID string`，`ComposerAboveReq` 补齐 `WindowID string`，`BuildComposerChips` 及 `wire_domains.go` 上游同步传递。`BuildRailPage`、`BuildRailPageSidebar`、`BuildPluginSettingsBody` 和 `BuildPanelBody` 从所属窗口上下文填充当前目标，不使用主窗口推断副窗。 证据：`M/adapter_extra_slots.go:339,358`、`M/adapter.go:215,303`、`M/adapter_terminal.go:311`、`S/wire_domains.go:317`、`M/stage1_hardening_test.go:615`
- [x] I20 `scheduled`、`ops/usage` 的 `BuildManifest(id pluginapi.Identity) (pluginapi.Manifest,error)`，`ContractSpec(id pluginapi.Identity) (pluginapi.Manifest,func(context.Context,io.Reader,io.Writer) error)`。`usage.NewServer`、`usage.newServerWithClock` 移除 `fs.FS` 返回值，保留 `(*pluginsdk.Server,pluginapi.Manifest)`。更新内置注册和所有测试调用。 证据：`B/scheduled/{manifest,server}.go`、`B/ops/usage/server.go`、`B/scheduled/server_test.go:113`、`B/ops/usage/server_test.go:24,92`
- [x] I21 `pkg/pluginapi/{manifest.go,manifest_decode.go,manifest_validate.go,native_and_peer.go,views_device.go,views_device_ssh.go,collab_subsessions.go,manifest-v2.schema.json}`、`sdk/ts/src/{peer.ts,protocol.ts,collab_worktree.ts,views_device.ts,views_device_ssh.ts,views_device_web.ts}` 与 `S/wire_device_web.go` 同步 D31、D32（保留业务 RPC 常量）。`UISlotDecl.Presentation` 显式值仅允许 `html`；外置空入口大页拒载规则落在 `ParseManifest` 及外置发现、安装边界，保持 `Manifest.Validate()` 兼容 `host/inproc.go` 复用路径。内置原生绑定由可信目录与静态键决定，清单省略 `presentation,entry,nativeView`。 证据：`pkg/pluginapi/{manifest.go,manifest_validate.go}`、`pkg/pluginapi/native_and_peer_test.go:18`、`internal/plugin/host/trust/discovery_test.go:431`、`internal/plugin/runtime/local_inspect_test.go:152`
- [x] I22 五个协作插件的卡片事件统一为 `card.updated`，`payload` 为当前业务详情的完整 JSON。`BriefDetails`、`SendMessageDetails`、`SpawnToolDetails`、`HandOffToolDetails`、`offerCardPayload`、`DispatchCardDetails`、`TaskToolDetails` 删除 `SummaryCard`。通过清单工具名、槽位和请求种类解码，保留对应原类型其余字段。`ChildSessionViewState` 只删 `ViewKind`。主题、槽位、实体 ID 和序号不匹配时拒绝。 证据：`B/collab/review/server_test.go:872`、`B/collab/sessions/commands_sync_test.go:165`、`B/collab/sidechat/server_test.go:723`、`B/collab/spawnsession/ui_cards.go`、`B/collab/subagents/ui_mentions_test.go:106`
- [x] I23 `spawn-composer-above` 发布 `composer.updated`，字段 `offer?:offerCardPayload`、`link?:SpawnLink`、`worktree?:pluginapi.WorktreeStatusResponse`。无活动项发送空对象，选择操作以 `offerId` 或 `proposalId` 显式定位。`proposal.approve/update_options/dismiss` 与 `offer.accept/decline/never_ask/dismiss` 复用 `cardActionMeta`，移除重复方法别名 `proposal.start` 和 `session.open`，跳转统一 `open_session`。 证据：`B/collab/spawnsession/{ui_documents.go,ui_slots.go}`、`B/collab/spawnsession/ui_prompt_test.go:52,299`、`V/collab/spawnsession/composer_view_test.go:20,182`
- [x] I24 `worktree.status/list/get_config/save_config/set_project_pick/sync/abort_sync/merge/remove/clean/clear_error` 复用 `pkg/pluginapi/collab_worktree.go` 的字段和已有动作结果。会话级命令以 `req.SessionID` 绑定，管理页面以所选记录的 `sessionId` 定位，二者并存时必须相等。项目开关只使用 `projectId,enabled`。删除同义键、行下标映射和表单分页方法。新增 `worktree.changed` 作为重查信号，字段 `sessionId?:string,projectId?:string`，仅送达相关已挂载表面。 证据：`B/vcs/worktree/{manifest.go,lifecycle.go,actions.go}`、`B/vcs/worktree/events_unmount_test.go:25,216,249`
- [x] I25 PR 私有 `pr.accounts.list`、`pr.accounts.save`、`pr.accounts.set_enabled`、`pr.accounts.delete` 完整落地；`B/vcs/pullrequests/service.go` 的 `VerifyAndSaveAccount` 在编辑省略凭据取旧密封值前强制核对原账户存在、同平台且规范化来源（origin）一致；`AccountView` 显式带 `hasToken` JSON 标签且零凭据返回（另补充只读 `pr.detail_meta` 与带手势 `pr.open_settings`、`pr.accounts.changed` 事件）。 证据：`B/vcs/pullrequests/accounts_rpc_test.go:22,248,386`、`B/vcs/pullrequests/detail_meta_events_test.go:22,62,239`
- [x] I26 `browser.settings` 私有 RPC 严格复用 `WebBrowserSettingsRequest`/`WebBrowserSettingsResponse` 并覆盖全部 7 个 `op`；图片私有 `image.get_panel_width`/`image.set_panel_width` 落地于 `B/ops/image/server.go`，`Store.SetPanelWidth` 先持久化成功再提交内存。 证据：`B/web/browser/settings_rpc_test.go:56,219`、`B/ops/image/store.go:158`、`B/ops/image/panel_width_lifecycle_test.go:20`
- [x] I27 复用 `terminal_session.*`、`web_surface.*`、`diff_workspace.*`、`media_gallery.*`、`scheduled.*`、`usage.query/exportCsv` 的现有强类型请求响应，新私有业务方法仅在所属插件及其前端使用，未污染公共能力枚举。 证据：`pkg/pluginapi/views_device*.go`、`B/scheduled/rpc.go`、`B/ops/usage/server.go`、`B/ops/ssh/rpc_sidebar_test.go:317`
- [x] I28 `sidechat.*`、`slot.invoke`、`panel.beforeClose`、`subagents.*` 复用现有方法与角色 DTO，`InvokeStaticSlotSync → handleSlotInvokeRPC` 逐字段往返且删除后的私有业务分支零调用。 证据：`M/gesture.go:451`、`M/adapter_p0_test.go:144-232`、`B/collab/sidechat/handlers.go:210`、`B/collab/sidechat/server_test.go:210,336,608`
- [x] I29 逐项核对被修改的导出签名、结构字段、JSON 标签、SDK 类型、清单、运行时接口、测试替身、严格解码和对外文档；已同步更新 `ARCHITECTURE.md`、`spec/domain/plugin-system.md`、`docs/plugins/v2.md`、`docs/features/plugins-and-market.md`，并在本文第 5 节与 §9.3 补齐 27 项静态原生绑定、13 包全部实际 `Deps` 导出签名，以及本阶段新增跨包导出符号：`pluginui.Manager.SetOnPanelMetaInvalidate(fn func())`（面板标题变更仅刷面板域）、`bridge/web.EnvChromeUserDataDir`（Chrome 配置目录测试隔离变量）、`turnhost.SyncMCPServersForRuntime` / `turnhost.SyncMCPServersAsync`（并发安全/异步 MCP 连接池同步）、`state/prefs.SidebarShortcut{Scheduled,Gallery,SSH,PullRequests}`（规范为 `ext:<pluginID>:<slotID>` 及 `state` 导出别名）与 `ExternalUIAdapter.{RailPages,PanelSpecs}(m locales.Messages)` 双语标题投影。 证据：`ARCHITECTURE.md`、`spec/domain/plugin-system.md`、`docs/plugins/v2.md`、`docs/features/plugins-and-market.md`、`M/manager.go:192`、`internal/app/desktop/bridge/web/browser_settings.go:31`、`S/turnhost/extensions_mcp.go:125,141`、`internal/app/state/prefs/sidebar_shortcuts.go:14-21`
- [x] I30 补齐 `image,usage` 的 `OnUIMount` 以及 `image,usage,review,scheduled,pullrequests` 的 `OnUIUnmount`，签名沿用 `pkg/pluginsdk`；`scheduled.changed` 载荷 `{}` 仅在真实任务变更后推送，`scheduled.list` 纯读不触发新通知。 证据：`B/ops/image/panel_width_lifecycle_test.go:191`、`B/ops/usage/server_mount_test.go:19,156`、`B/collab/review/ui_lifecycle_test.go:14`、`B/scheduled/lifecycle_changed_test.go:51,222`、`B/vcs/pullrequests/accounts_rpc_test.go:461`
- [x] I31 更新 `M/{native_views,lifecycle,manager,gesture,slot_meta}.go`、`S/wire_desktop_chat.go`、`S/wire_collab_worktree.go` 及所有 `MountUI/UnmountUI/InvokeUIRPC` 调用方。`Manager.InvokeUIRPCSync` 接收与 I14 相同参数，异步工作捕获发起时身份；`slot.invoke` 等未挂载动作在发出前按已启用目录重新核对来源、插件、槽位与动作。 证据：`M/gesture.go:377,451`、`M/adapter_slots.go:73,143,179`、`M/stage1_hardening_test.go:36`
- [x] I32 `S/wire_device_ssh.go`（`dispatchSSHHostEvent`）与 `S/wire_device_web.go` 经 `Manager.DispatchHostNativeViewEvent(surfaceID, slotID, event, payload)` / `DispatchHostEventToSlot` 按当前活跃表面逐个定向投递，以真实运行代际与挂载状态校验，未挂载时不缓存待执行指令。 证据：`M/manager.go:559`、`M/surface_guards.go:337`、`S/wire_device_ssh.go:89,113`、`S/wire_device_web.go:246,258`、`S/plugin_runtime_wire_test.go:922`（`TestWebHostNativeEventDirectedDeliveryI32`）

### 9.4 可执行验收与最终交付

- [x] T01 旧基线 `c9e681b7` 实测 189 个实际测试函数（含根包 `builtin_test.go` 15 个）的行为映射零漏项（另单列 `web/browser/search_runner_test.go:20` 的 1 个 `TestMain`），当前架构反例零丢失，覆盖冻结后的全部原生入口与保留的声明式、命令入口。 证据：189/189（182 项 1:1 映射 + 7 项架构演进合并，0 缺口）+ 1 `TestMain` 全量核销，原 17 项缺口全部补齐于 `S/t01_legacy_parity_test.go`、`internal/app/desktop/bridge/web/t01_legacy_parity_test.go`、`internal/ui/molecules/agentplan/status/t01_selbar_parity_test.go`（并同步修复 `#10/#122/#164/#165` 生产回退），详见 `$PLUME_UI_EVIDENCE/../stage4_t01_189_reconciliation.md`
- [x] T02 第 7.1 节定向 Go 测试与四个 TS 测试文件实际运行，零失败、零意外跳过。新旧模块、真实 SDK 对端和严格解码负例均有执行记录。 证据：`GOWORK=off go test -trimpath=false` 全定向 Go 包（含 `pkg/` 三子包）与 `sdk/ts/test/{collab_worktree,sdk,views_device_ssh,views_device_web}.test.mjs`（`(cd sdk/ts && npm test)` 47/47 PASS）零失败、零意外跳过，并经 `make check` 全量实测验证
- [x] T03 `TestBuiltinViewBindings` 对 14 个清单执行精确绑定检查，拒绝缺失、重复、错误来源、未知槽位与双生产者。 证据：`S/builtin_views_bindings_test.go`（`TestBuiltinViewBindings` 覆验 14 清单 + 27 静态键及 `missing_mandatory_binding_rejected`、`duplicate_key_rejected_without_overwrite`、`wrong_origins_rejected`、`unknown_slot_kind_and_orphan_key_rejected`、`dual_producer_and_declarative_collision_rejected` 全 PASS）
- [x] T04 `TestBuiltinViewRoundTrip` 经真实装配与关联的存储和界面用例逐条覆盖 W01 至 W35，断言错误流、后端提交次数、目标视图结果、释放和重启后重读。 证据：`S/builtin_views_roundtrip_test.go`（`TestBuiltinViewRoundTrip` 全部 18 组主子测 + 4 组 W35 真卸载/竞态子测逐条覆盖 `W01`–`W35`，全 PASS）
- [x] T05 新增 `scripts/ci/check_builtin_views.py` 及反例自测，实际接入日常和合并门禁，删除残留、违规导入和空测试均能使脚本失败。 证据：`python3 scripts/ci/check_builtin_views.py --self-test`（33/33 PASS）、`python3 scripts/ci/check_builtin_views.py`（1926 生产文件 / 13 视图包 / 14 清单 / 27 绑定，0 违规），已接入 `scripts/ci/check-fast.sh` 与 `scripts/ci/check.sh`
- [x] T06 `make check-fast`、`make race-changed`、`make check-sdk`、`bash scripts/ci/check-imports.sh`、`python3 scripts/ci/lib/test_imports.py` 全部通过，零新增豁免、无竞态与反应式违规。 证据：`make check-fast`、`make race-changed`（12 改动包 + `pkg/pluginsdk` 零竞态 PASS）、`make check-sdk` & `(cd sdk/ts && npm test)`（47/47 PASS）、`bash scripts/ci/check-imports.sh`、`python3 scripts/ci/lib/test_imports.py`（19/19 PASS）全绿
- [x] T07 新增 `scripts/e2e/builtin_views.py` 并按第 7.2 节运行真实后台桌面场景（`PLUME_E2E_HIDDEN=1`），25 个入口的正向与失败用例逐项留证，键盘、组合态钩子、主题、语言、焦点和移窗均有实际结果。 证据：`scripts/e2e/bg_driver.py smoke`（2290x1758，29 节点 PASS）与 `scripts/e2e/builtin_views.py --suite all`（77 帧，27/27 视图正反例 PASS，非 Web 视图 WebView=0，T07 矩阵 5/5 PASS：明暗均值 243.66/36.58、紧凑/宽布局 0 越界、减弱动效、中英切换零 CJK 残留、键盘 Tab/Esc 与预编辑单测回归），详见 `$PLUME_UI_EVIDENCE/smoke` 与 `$PLUME_UI_EVIDENCE/views/summary.md`
- [ ] T07-M [前台真机人工签收] 在前台可视窗口使用真实系统输入法候选窗验证核心输入框（地址栏、审阅/设置表单、侧聊与主聊天草稿）组合态提交、取消与后台刷新不丢预编辑文本。
- [x] T08 Browser 真实页面、两来源批准与拒绝、检视、弹窗、标签、休眠和副窗回嵌通过。页面捕获、服务侧记录及可见状态吻合。 证据：`scripts/e2e/builtin_views.py --suite browser`（6/6 PASS：Origin A 地址栏加载与导航/收藏/缩放/视口/检视/多标签、弹窗登录回写 `writeback_hits=1`、跨源拒绝 0 命中、跨源批准后 Origin B `/restricted`=1 且 `/forbidden`=0、Origin C=0、弹出副窗与回嵌清零 WebView=0），详见 `$PLUME_UI_EVIDENCE/views/{summary.md,report.json,server_audit.json}`
- [x] T09 Preview 从工具结果到真实页面调参、发送、暂停与移窗通过。内置插件业务界面的网页实例数为零，仅内容视口存在有效网页绑定。 证据：`scripts/e2e/builtin_views.py --suite preview`（3/3 PASS：工具卡移交面板、真实 `window.plume.tweak` 调参 `tweak_apply_count=4`/重置恢复初值/发送改动入库并投递 LLM、弹出与回嵌后原生页 WebView=0），详见 `$PLUME_UI_EVIDENCE/views/{summary.md,report.json}`
- [x] T10 第 7.3 节自动化性能实测具备三版本对照、每项三轮原始数据（常规 5–10 秒 ≥ 600 帧、3 个高负载代表场景 30 秒）与失败帧分析，逐场景通过 8.33 ms 帧工作耗时预算及尾部指标。 证据：`S/builtin_views_perf_bench_test.go`（`TestBuiltinViewsPerfT10`）配合 `scripts/e2e/perf_memory_bench.py` 三版本（`c9e681b7` / `6dc16f93` / `HEAD`）足时实测 9/9 PASS（HEAD 最高中位 P95=1.427ms ≤ 8.33ms，全场景纯本地同步 IPC=0，旧版 P99 与 `>8.33ms%` 对照全通过），详见 `$PLUME_UI_EVIDENCE/perf/{perf_summary.md,t10_report.json}`
- [ ] T10-M [前台真机人工签收] 在真实 120Hz 前台可视窗口采集关键滚动/终端/画廊场景的实际呈现帧、GPU 耗时与连续掉帧率并签收。
- [x] T11 第 7.3 节内存和资源三组回收结果通过，报告分别记录宿主、插件、网页进程和 GPU 资源口径。 证据：`S/builtin_views_perf_bench_test.go`（`TestBuiltinViewsMemoryAndResourceReclaim`）配合 `scripts/e2e/perf_memory_bench.py --mode t11` 三版本正式实测 PASS（HEAD 3×20 轮收敛 `monotonic=false`、HeapAlloc 20.55→20.67 MiB 在 0.50 MiB 容差内、`DestroyedReachable=0`、Goroutines=114/FD=17/ActiveSurfaces=1/ActiveSubs=0/PTYReaders=0/WebBindings=0/ActiveTimers=1/ActiveLeases=0；后台静置宿主 RSS=193.75 MiB、去重 Footprint=204.77 MiB、FD=47，对比 `c9e681b7` 203.16 MiB / `6dc16f93` 205.19 MiB），详见 `$PLUME_UI_EVIDENCE/perf_t11/{perf_summary.md,t11_report.json}`
- [x] T12 合并前集中执行 `make check` 与 `make merge-parity`，核对最终差异、文档与证据，保留本文。仅 D、W、I 及全部自动化 T 项核销后报告自动化交付完成；`T07-M`、`T10-M` 按真机签收口径单独留空待人工补录，或于真机签收后一并闭环。 证据：`make check`（全 10 项静态/AST 门禁、`mygo vet .`、`mygo i18n check`、`pkg` 全量单测、217 非 shell 包 + 520 shell 分片单测 + Windows 双模块交叉编译，全 PASS）+ `make merge-parity`（PASS）+ `bg_driver.py smoke` & `builtin_views.py --suite all`（77 帧，27/27 PASS），仓外证据归档于 `$PLUME_UI_EVIDENCE/{smoke,views,perf,perf_t11}`；自动化项（D 39/39、W 35/35、I 32/32、自动化 T 12/12）全部核销，`T07-M`/`T10-M` 与 `F01`/`F02` 严格留空

### 9.5 后续全量声明化核销

- [ ] F01 后续每个已声明化的 V 编号在本文记录共享组件、实际复用方、字段、删除路径和内外置等价证据，对应原生专用入口在同次变更物理删除。
- [ ] F02 后续所有 V 编号均已声明化，静态业务绑定、专用 Go 页面、冗余回调和失效依赖归零，重新通过第 7 节整体验收后报告全量声明化完成。
