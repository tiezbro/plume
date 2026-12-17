# Plume 架构简洁性与代码可读性治理技术实施方案

**目标是降低下一次修改、排错和验证的成本。** 从真实入口读代码，应当看得出谁决定业务规则、何时提交状态、失败后谁负责回收。每项改动必须减少一处重复维护，或消除一处需要靠猜测才能理解的行为。

## 1. 范围与执行顺序

设计基于 `2ba37ef4`（含[主壳职责收敛](Plume主壳职责收敛与宿主拆分技术实施方案.md)和[共享状态治理](Plume共享状态一致性收敛与写入门禁技术实施方案.md)的已落地提交）。实施前复查并行变更（当前工作区在 `2ba37ef4` 之上存在跨 `chat/composer/`、`desktop/{overlays,windows}/`、`shell/{sessionctl,wire*.go}`、`sidebar/{projects,sessions}/`、`state/` 与 `ui/engines/pluginsurface/` 的并行未提交改动，且已提前移除了 9 项零调用入口 `R001–R005`、`R103–R105`、`R111`；实施各批时须严格隔离、不覆盖并行工作，已由并行改动清掉的项按 `D002` 复核后直接记录已清除）。按下表顺序独立交付，每批同时处理生产入口、调用方、夹具和旧实现，且每批独立可编译通过。实施后保留本文及文末的核销证据。

| 顺序 | 用于复核的真实变化 | 完成后应该少维护什么 |
| --- | --- | --- |
| 一　删除失效代码 | 修改聊天窗格、面板、侧栏、Web 桥接、状态/动效或队列入口 | 只追踪有实际消费者的入口。`internal/app/**` 全域 162 个零消费者声明及级联私有实现（`R001–R162`）逐一核实并物理删除 |
| 二　合并重复规则 | 调整 SSH 标题、浏览器挂载、命令路由或回复用量 | 每条相同规则只有一个决定点，各入口仍自己决定权限和业务顺序；同步移除 9 个被替代的旧入口（`M001–M009`） |
| 三　厘清失败责任 | 改变新建视图回滚、子窗格补载、插件解绑或终端附着失败的处理 | 取得与释放能配对核查，失败分支调用同一份资源处置逻辑，消除漏入栈和半截写入 |
| 四　简化检查 | 修改 AST 检查器的构建方式或增加一条违规用例 | 编译与缓存只改一处，违规判断只维护规则和反例，移除违规额度管理 |

**实施边界**　沿用 [安全规则](spec/safety.md)、[规则路由](spec/index.md)、[注释规范](spec/comments.md)、[布局](spec/tech/architecture-layout.md)、[可读性](spec/tech/code-readability.md)和[并发规则](spec/tech/app-concurrency.md)。现有门禁、性能预算、插件隔离和共享状态写入所有权持续生效。插件视图在 `wire_builtin_views.go` 登记。会话列表全量发布仅在 `shell.Run` 与 `sessionctl.Controller.ReloadSessions`，插件写入通知经 `OnSessionWrite → RT.Dispatch → ApplyPluginSessionWrite`。

**收尾条件**　从每一处改动反推下一次需求。若仍需同步同样多的业务判断，又增加了调用者传参、状态来源或资源持有者，撤销这项额外设计。代码规模只用于定位问题，按真实维护成本验收，禁止把评分、字段数、拆文件数或删行数设为目标。每项清旧一次完成，禁止保留兼容别名、双路实现、转发壳、空文件和测试专用生产分支。

## 2. 删除失效代码

第 7.3a 节（`R001–R162`）列出第一批全部零消费者删除对象（第 7.3b 节 `M001–M009` 仍有现行调用方，随第二批规则合并一并删除，第一批严禁提前删改）。每项删除前仍用 `rg -n -w '符号名'` 复查仓库中实际引用，覆盖两模块、平台文件、生成代码、构建标签、测试、脚本与模板，再核对接口方法集、注册与动态查找。Go 允许未被调用的包级函数存在，编译成功本身无法证明一个声明可以删。若出现并行新增的消费者，先确认行为归属并迁移，尚有独立用途的项保留待核实并说明证据。只清理随声明失效的注释和导入。

- **聊天与文件链接**　沿 `sessionctl/session_attach.go`、`chat/transcript/view.go`、`chat/composer/view.go` 和 `chat/filelink/` 核对附件、文件签解析/悬停/右键菜单、模型、思考、审批和权限均按指定会话或窗格处理。保留真实使用的 `For` / `ForSession` / `ForCtx` 入口、运行态与正文交接、`checkSentPathExists` 以及包内清空文本和刷新扩展逻辑。清理 `chat/filelink`、`chat/tools`、`chat/running`、`chat/transcript` 及 `cards/` 下遗留的单屏包装与零调用辅助函数，同步修正 `chat/transcript/cards/regression_p4_test.go` 文件头中指向已删符号 `BuildRetryRowFor` 的过期描述。
- **Markdown**　先将 `chat_markdown_images_theme_test.go` 中最后一处 `configureMarkdownOptionsForSession` 调用迁至 `OptionsForSession`，使用真实 UI 上下文、原色板与 `KindReply`。清除失效的反推上下文、配置入口与 `openMarkdownFile`。保留 `OptionsForPane`、`bindMarkdownOptions`、图片缓存、思考主题和文档预览的独立远程图片策略。
- **会话、壳层与桌面**　切换事件由 `commitSessionSwitch` 发布，队列写入经 `persistQueueItemWithGen`。删除 `sessionctl`、`turnctl`、`turnhost`、`screenhost`、`appearancehost`、`pluginui` 和 `desktop/{bridge/web,media,updater}` 中的零调用入口时，核对原窗格确认框、会话标题、队列拒写、选区命中顺序、撤回提示、诊断记录截断、浏览器托管驱动与预览校验边界。
- **面板与侧栏**　清理 `panel/{files,frame,git,preview,terminal}` 在 `frame.Controller` 与 `LeafPanel` 单轨化后遗留的无调用包装，以及 `sidebar/{extensions/market,projects,rail,sessions}` 在极简两栏布局与市场页收敛后的失效顶栏/过滤/快捷入口。
- **共享状态与动效转发壳**　清理 `state/{anim,diagnostics,environment,extensions,kit,prefs,workflow}` 与 `state` 根包中随 L2 `atoms/layout`、`tokens/motion` 下沉和视图收敛而失去消费者的转发壳与死方法。删除 `state` 根包（Tier A 精确白名单）的两项短方法后，同步核对 `scripts/ci/lib/check_imports.py` 双向紧致边无过期残留。

## 3. 合并相同规则

### 3.1 SSH 通知和 Web 视图

1. [ssh.Host.PendingApprovals](internal/app/shell/pluginops/ssh/host.go) 只输出 `ID`、`SessionID` 和 `Title`。通知 ID 为 `ssh-apr-` 加审批 ID。标题使用去空白主机名，缺失时取去空白主机 ID。命令去首尾空白后超过 48 个 Unicode 码点才取前 47 个加省略号。原始命令和批准权留在审批服务。
2. [根包接线](internal/app/shell/plugin_slots_wire.go) 的 `PendingSSHApprovals` 返回 `(pageID string, items []stateplugins.NotificationItem)`，取 `ssh.RailBadgeTarget` 并复制三个展示字段。沿用现有导入边界。[NotificationItems](internal/app/shell/pluginops/actions/catalog_meta.go) 先收集定时通知，仅 SSH 启用且有等待项时补充本地化状态、颜色、优先级、未读和点击行为。读取到的 `pageID` 先 `strings.TrimSpace`：`onSSHPage` 必须满足 `pageID != "" && ActivePluginRailPage == pageID`，避免主窗位于普通对话视图（`ActivePluginRailPage == ""`）且 `pageID` 为空时误判为已读；`pageID` 非空时点击才关闭浮层并导航 SSH 页面。更新 `ssh/host_test.go` 与 `actions/media_pr_cards_test.go`，由真实槽位验证目标页，并覆盖普通对话视图下 `Unread == true` 与空 `pageID` 保护。
3. [web/native_deps.go](internal/app/shell/pluginops/web/native_deps.go) 的 `BuildPreviewCard`、`BuildPreviewPanel` 分别以非面板、面板模式调用 `SyncSurfaceMount`，直接复用 `previewViewDeps`。保留视图包装、存活句柄、用户手势和海报。`BuildBrowserPanel` 同步挂载后仅调用 `Host.browserPanelDeps(v)`，直接读取宿主依赖。
4. 浏览器会话池按标签所有者、视图会话、所属会话、活动会话的顺序定位，再经 `ResolveActor` 解析。首次绑定取初值，后续按原时机重读。将 [panel_reveal.go](internal/app/shell/pluginops/web/panel_reveal.go) 的实际实现归入 `NotifyBrowserPageMeta`，`web/host.go` 两处回调直接使用它。保留原生事件与局部刷新，验证后台标签、同池静音、检视取消和副窗归还。

### 3.2 命令结果与插件归属

[commands.go](internal/app/shell/pluginops/actions/commands.go) 的 `applyCommandExecResultOnUI` 继续按错误、提示词、面板、页面、输出提示的次序处理。自动发送和 Toast 元数据沿用类型化读取，保留既有字段匹配与错误处理语义。面板与页面共用一次对象解码，先保存 `action` 和 `pageId`，再调用可能修改载荷的面板处理器。`ApplyExternalCommandOpenPage(pluginID, action, pageID string)` 按原规则去空白并忽略大小写，仅接受显式 `open_page`，成功后才关闭浮层。同步迁移 `commands_test.go` 与 `plugin_runtime_wire_test.go`，原始 JSON 用正式命令结果入口验证。

[host_action.go](internal/app/shell/pluginops/actions/host_action.go) 与 [publish_url.go](internal/app/shell/pluginops/actions/publish_url.go) 共用一个包内函数，职责仅为去空白、限定裸槽位、校验 `ext:<pluginID>:<slot>` 归属。空执行者、空目标、越权和未注册目标都拒绝。保留以下差异。

- 普通命令面板的 `panelSlotId` 拒绝冒号及空白，仍先处理子代理、侧聊和协作子会话。`ResolvePanelKind` 查 `HasPanelKind`，`OpenHostRailPageIfRegistered` 拒绝兼具面板身份的页面，HostAction 页面分支按 `HasRailPage` 判断。权限、手势和设置页各走原入口。
- 仅实际执行的内置插件可自动发送。首次激活、热停用、实例换代及会话删除仍按原运行时和目标复核。离开原空白页后只追加到原草稿。元数据损坏不能扩大权限或丢弃独立有效文本。发送失败只提示一次并终止后续动作。

### 3.3 可读性上的局部改动

- [FinishReply](internal/app/shell/turnctl/turn_lifecycle.go) 合并成功与失败重复的 Toast 构造，以及孤儿与普通收尾重复的副窗、托盘刷新。保留各自触发条件，停轮通知先于待删除判断。待删除保留队列，孤儿只清原视图。重发、立即发送、普通队列、协作唤醒、后台通知、空闲压缩的优先级和提前返回按原流程。保留隐藏侧聊、静音和后台未完成时的通知暂扣。
- [ExpandingSearch](internal/ui/molecules/form/expanding_search.go) 将四布尔参数组合换成能直接读懂的操作。调用处分别表达展开、展开并聚焦、收起保词、清空并归焦。共用原有动画和信号。保词 Esc 且有查询时只退出焦点与浮层。核对选择、外部获焦、键盘、减动效和空闲停帧。
- [Chat](internal/core/llm/openai/openai_chat.go) 和 [Responses](internal/core/llm/openai/openai_responses.go) 只合并已组装回复的共同收尾，包括同一时刻的时间戳、空内容占位、用量四项合计、停止原因和错误消息。协议各自处理工具分片、推理、拒答、取消、重定向及重试。保留 `emitted`、`SentParams` 和首字时间。请求构造失败时 Chat 直接报错，Responses 仍先检查取消。

## 4. 明确资源交接与失败回滚

### 4.1 新建会话视图与摘要补载

12 个生产摘除调用中有 9 个在本次新建视图未被业务接受时执行相同的两步操作。在 [session_collections.go](internal/app/state/session_collections.go) 增加一个主线程方法 `(*App).DiscardNewSessionView(id string, view *SessionView)`，并同步更新该文件顶部核心入口注释、中文 GoDoc、[并发规则](spec/tech/app-concurrency.md) 与 [app_concurrency_ast.go.tmpl](scripts/ci/lib/app_concurrency_ast.go.tmpl) 诊断提示语。调用者使用 `EnsureSessionView` 当次返回的 `created` 判断所有权，为真时传入当次 ID 和原指针。方法保持与同文件 `DetachSessionView` 一致的空指针安全契约（`view == nil` 直接返回，`a == nil` 时仍先置位 `Disposed` 再由 `DetachSessionView` 安全短路）。

```go
func (a *App) DiscardNewSessionView(id string, view *SessionView) {
	if view == nil {
		return
	}
	view.Disposed = true
	a.DetachSessionView(id, view)
}
```

原实例即使已被替换也应标为已处置。只有登记仍指向它时才能摘除。禁止按 ID 重新取当前视图、直接写 `Views`、隐式删库或发布会话关闭事件。`created` 为假时由原调用者保留已有视图。是否失败、是否已受理、如何补偿由业务入口决定。下表也是逐项核销时的检查依据。

| 调用方（相对 `internal/app/shell/`） | 可以回滚的时点 | 仍归调用方的责任 |
| --- | --- | --- |
| `sessionctl/scheduled_status.go` | 首轮拒启 | 仅撤销本次插入或更新的摘要字段，保护后续改动 |
| `turnctl/send_session.go` | 消息被拒收 | 返回发送错误，草稿创建语义沿用原流程 |
| `turnctl/collab_queue.go` | 转交目标拒收 | 保留原消息和附件。目标已受理后清理失败只补清，禁止再次投递 |
| `turnhost/plan_mode.go` | 原有 `rollbackUI` 分支 | 复用既有视图时恢复原权限，报告、摘要和存储补偿按原顺序 |
| `pluginops/collab/subsessions.go` | 子会话拒启 | 返回原启动错误 |
| `pluginops/collab/host.go` | 无可用批次、批次投递失败两处 | 后者先 `RestoreHeld` 再回滚，已启动的视图继续运行 |
| `pluginops/capabilities/steward.go` | 代管消息被拒收 | 复核归属与授权，返回真实错误 |
| `pluginops/ssh/native_deps.go` | 插入摘要失败且确认该摘要仍不存在 | 保留先查已有会话的行为，返回原失败结果 |

另三处仍按独立生命周期执行。`session_nav.go` 在加载失败时核对原实例并显示错误。`session_remove.go` 正式删除先执行完整 `DisposeSessionView`。`pluginops/collab/host.go` 的 `onSubsessionDeletedUI` 只补偿尚未启动的视图。`DetachSessionView` 继续只按身份摘除。

此外，[collab_child_panes.go](internal/app/shell/turnhost/collab_child_panes.go) 的 `CollabVerifyChildOwnership` 在 `fromStore` 补载分支中须先确保 `EnsureSessionView(sum.ID)` 成功再提交 `InsertSessionSummary(sum, 0)`（或拒绝时回滚本次插入），避免目标处于 `PendingDeletes` 被拒绝时向 `a.Sessions` 残留孤儿摘要，兑现其「绝不在校验失败时写入状态」的契约，并在 `TestCollabVerifyChildOwnershipU09` 中补充 `PendingDeletes` 回归断言。

### 4.2 插件装配与终端

- [wirePluginRuntimeV2](internal/app/shell/plugin_runtime_wire.go) 在本次装配内共用一段逆序清理。成功取得一项就记录其释放动作，失败时只回滚已取得的资源。除合并重复逆序循环外，同步补齐两处遗漏的资源配对：
  1. `appearancehost.BindPluginSurfaceMedia` 向 `a.PluginSurfaces` 写入 `SetImageResolver` 与 `SetFileImportTrigger`（捕获 `extUI.IsNativeSlotSurfaceAlive`）后，立即向 `cleanups` 登记配对解绑（将二者复位为 `nil`），避免失败回滚或解绑后残留指向已废 `extUI` 的闭包；
  2. `OnExternalEnginesBound` 回调内经 `applyExternalEngineBridge` 写入 `a.settings.providers.ExternalEngines` 的同时，即刻按当前实例指针登记清理动作（`if a.settings.providers.ExternalEngines == src { a.settings.providers.ExternalEngines = nil }`），不再延迟到 `capabilities.Bind` 返回之后登记，确保 `capabilities.Bind` 后半段失败回滚时同步清空且旧解绑句柄绝不误清重绑的新实例。
  保留先摘旧装配、成功才发布、按自身身份解绑和幂等保护。目录关闭先停止准入，再排空已准入的 MCP 任务，最后恢复能力钩子。
- [BuildTerminal](internal/app/shell/pluginops/ssh/terminal_mount.go) 的首帧和重显共用复用、报错与发起附着的判断。首帧用信号初值，跳过首次同步订阅。隐藏与卸载使在途结果失效，存活终端和滚屏历史归 `pluginui.Manager`。后台返回、UI 入场、实际绑定前保留代际、服务、租约和实例复检，仅 UI 读取可见性。
- 投递被拒或附件过期时释放本次附件。`terminal.New` 失败还须关闭借用读端。绑定前失效与 `BindHostedTerminal` 拒绝共用撤订、关闭新终端、按需释放附件的逻辑。绑定成功后由 Manager 负责。断开回调先标记 `detaching` 再停中继，清空信号前比较终端指针。

## 5. 让每项检查只承担它能证明的事情

### 5.1 编译器和行为测试

字段存在性、签名、方法集和未使用导入由生产构造点、调用点与已有接口赋值交给 Go 校验。保留接口满足性断言和用于负例的代码。移除仅用于占住导入的测试声明。

[buildNativeView](internal/app/shell/pluginui/native_views.go) 已通过具名字段构造 `pluginsurface.View`。删除 [stage1_consistency_test.go](internal/ui/engines/pluginsurface/stage1_consistency_test.go) 中手填字面量再读取同一批固定值的部分。保留 `TestViewContractFieldsAndZeroPluginAPIImport` 中的导入限制。[native_views_test.go](internal/app/shell/pluginui/native_views_test.go) 已通过真实挂载验证身份、尺寸、显示态、`ExtraCount` 和 `HostManagedMotion`，直接复用。检查一个类型正确却漏赋值的反例，确认已有断言能拦截。

可编译的空回调、带类型的空指针、插件来源、依赖方向、共享状态写入位置、线程与生命周期继续由现有装配测试、专项检查和行为测试保障。保留三平台导入检查、内置视图隔离、并发写入门禁、性能预算与对应反例。并发检查仅对涉及受保护符号的包执行写入分析，保留 `state.App` 新增共享字段提醒。导出函数的调用方和方法的接收者归属由代码评审核对。

### 5.2 清除四份空基线及额度机制

四份文件删除前已逐份核实有效条目为零。默认执行直接使用现有严格检查逻辑，保留生成头识别、扫描范围、报告所需计数及排序。文件规模上限 650 行，R1–R5、U1–U7、B1–B7 逐条生效。

1. [check-file-size.sh](scripts/ci/check-file-size.sh) 只向 [check_file_size.py](scripts/ci/lib/check_file_size.py) 传检查根目录。扫描须完整读取检查范围内的文件，并找到至少一个手写生产 Go 文件。遍历或读文件失败时报告出错路径，扫描失败或结果为空均退出 1。`check_file_size.py` 同步删除 `load_baseline`、`stale_baseline`/`cap` 分支及输出中「当前历史基线剩余」文案。可读性、UI、后端三个脚本与各自 `lib/*_ast.go.tmpl` 删除额度解析、生成、比较和收紧提示。清单列出的四份文件全部物理删除。
2. 三个 AST 入口保留默认检查、`--self-test`、`--report`、`--report --summary-only` 和帮助。违规退出 1，非法选项退出 2，报告模式只读。移除 `--update-baseline`、`--no-baseline` 及内部对应参数。历史环境变量和额度文件均无法放行违规。
3. 同步迁移 `test_code_readability.py`、`test_ui_composition.py` 和 `test_backend_contracts.py`。移除仅验证额度读写的用例。用匹配违规的旧额度验证检查仍按原规则报错。保留原有生成文件、白名单、空样本、语法错误、报告与缓存安全测试。`PLUME_CHECK_ROOT` 仍可指向隔离夹具。

### 5.3 四个 AST 入口共用构建逻辑

`scripts/ci/check-{app-concurrency,code-readability,ui-composition,backend-contracts}.sh` 各自维护选项、固定模板和自测。将重复的哈希、权限、编译、缓存与临时目录回收合入 `scripts/ci/lib/run_ast_checker.sh`。按原缓存名前缀隔离模板，通过参数数组执行检查器，透传输出与退出码。

- 保留模板内容哈希、属主、0700、普通文件和非符号链接检查。缓存不可信时使用进程私有临时目录。并发编译原子发布，失败清理本次产物。沿用 `GOWORK=off CGO_ENABLED=0 go build`。
- [check-fast.sh](scripts/ci/check-fast.sh) 和 [check.sh](scripts/ci/check.sh) 将 `scripts/ci/lib/run_ast_checker.sh` 加入改动检测分支，变化时同时触发四组 AST 自测。删除两脚本中三处已退役的 `*-baseline.txt` 路径匹配，以及 [check.sh](scripts/ci/check.sh) 中的 `env -u PLUME_UI_COMP_BASELINE` 环境清理。保留[提交钩子](.githooks/pre-commit)实际执行集合。`Makefile` 帮助移除四条棘轮基线说明，单包上限与[实际检查](scripts/ci/lib/check_package_layout.py)的 20 一致。
- 校正 `AGENTS.md`、[ARCHITECTURE.md](ARCHITECTURE.md)（移除 `check-backend-contracts.sh` 双向棘轮表述）、[.github/workflows/ci.yml](.github/workflows/ci.yml)（步骤名移除 `file-size ratchet`）、`spec/safety.md` 第 8 条与 `spec/tech/` 下 `code-readability.md`、`ui-design-system.md`、`backend-storage.md` 中的有效规则，核对 `spec/index.md`。按[文档规则](spec/tech/docs-governance.md)修正 `docs/features/` 下 `ui-ux-design-system.md`、`backend-data-and-pure-mygo10-architecture.md` 的现行指引及 `ui-architecture-evolution.md` 中指向删除文件的链接；[docs/adr/0003-engineering-standards-and-modularization.md](docs/adr/0003-engineering-standards-and-modularization.md) 等历史 ADR 记录及历史数据原样保留。

## 6. 验收与复核

### 6.1 单元和集成测试

每批先记录改前结果，再对同一输入复测。优先复用已有断言，缺少失败分支时才补最小用例。表中用例按名称核对实际执行记录，直接改动的包还要跑包内现有测试。跳过、未命中、超时、命令非零及未验证项保持未核销。同一版本的一份测试日志可以支撑多个检查项。

| 行为 | 已有测试入口 | 必须观察到的结果 |
| --- | --- | --- |
| 聊天与 Markdown | `TestAttachmentsPerSessionDraftAndInputHistory`、`TestDualPaneSameFrameMarkdownChoicesAndCallbacksIsolation`、`TestReplyVsDocumentRemoteImagePolicyAndSafeHTTPSFetch` | 切窗格后附件、草稿、回调、图片策略均属于原目标 |
| 模型、审批与搜索 | `TestModelMenuTriggerReclickTogglesClosedAndSplitPanes`、`TestPlanApprovalCardAndPermissionMenuReactiveLifecycle`、`TestExpandingSearchMorphKeyboardPanelAndZeroFPS` | 目标正确，四种搜索操作及保词 Esc 正确，动效结束可停帧 |
| SSH 通知 | `TestHostPendingApprovalsFormattingAndTruncation`、`TestCatalogNotificationsWorktreeWarningAndStartPane` | 47、48、49 个码点及缺主机名正确，标题跨层原样，普通对话页下 `Unread == true`、空 `pageID` 不误判已读、点击/取消/停用正确 |
| 命令和页面 | `TestCommandsApplyDataOpenPageAndMapEngine`、`TestCommandsAutoSubmitOriginGuard_A014`、`TestCrossPluginPageAndPanelHijackRejected` | 空载荷、错误类型、面板修改载荷、跨插件、失效目标均走预期分支，拒发后没有二次效果 |
| Web 视图 | `TestOnPageTitleUpdatedPanelControllerAndCloseIdempotency`、`TestWebInspectPollerExitsOnTabCloseAndInstanceStop`、`TestBrowserDraftAdoptContextSnapshotAndPoliteReveal` | 过继后会话池正确，后台标签只局部刷新，关闭标签后退出检视 |
| 协议收尾 | `TestOpenAIChatStreamTextThinkingToolsAndUsage`、`TestOpenAIResponsesStreamAndToolCalls`、`TestDualTrackRetryInfiniteHotReloadMidStreamResetAndIdleTimeout` | 本地协议夹具对比空流、工具分片、取消、失败及重试，消息顺序、用量与错误相同 |
| 视图身份与补载 | `TestSessionViewOwnershipAndDraftIsolation`、`TestU08StartScheduledSessionRollbackHeadShiftAndViewSwap`、`TestPlanHandoffU08CompensationModelSyncAndViewGeneration`、`TestCollabVerifyChildOwnershipU09` | 新建失败释放原实例、空指针安全、替换实例存活、既有视图可用；`PendingDeletes` 拒绝补载时不向 `Sessions` 残留孤儿摘要 |
| 跨宿主回滚 | `TestCollabSubsessionLifecycleCompensationAndWakeU09`、`TestStewardPostMessageValidationRejectionAndViewLifecycleU10`、`TestSSHAssistantStoreFailureDisposedReuseAndSendRejectU10` | 拒启、批次退回、越权和摘要冲突时只回滚本次取得的资源 |
| 消息交付 | `TestSendToSessionValidationDeliveryModesAndDirectAcceptance`、`TestU11QueueViewSwapPersistFailTransferAndTargetReject`、`TestA003TransferCollabQueueItemValidationAttachmentsAndCleanupRetry`、`TestConcurrentTransferConsumesQueueItemOnce` | 受理一次，清理重试保留同 ID 的新消息及不同附件，取消和写入失败可追踪 |
| 终态 | `TestFinishReplyNotifiesSidebarDomainAndClearsRunningWithBgJob`、`TestSideChatFinishDoesNotToastOrHijackMainStage`、`TestUndoWindowQueueSendNowAppendPumpAndRetryOrder` | 通知和续发顺序正确，副窗、托盘各按原路径刷新 |
| 终端 | `TestBuildTerminalStaleAttachAfterHideReshowDoesNotOverwriteNewConn`、`TestBuildTerminalOnDetachAndErrorRendering`、`TestTerminalRelayReattachZeroByteLossAndReleaseCleanup`、`TestTerminalRelayBlockedWriteInterruptedByStopCloseAndReborrow` | 迟到附件、投递失败、构造和绑定失败均只释放本次持有物，滚屏可恢复，无阻塞读写 |
| 组合根 | `TestCompositionRootDoubleWireAndCloseIdempotent`、`TestCompositionRootMidInitFailureLIFORollback`、`TestPluginSessionWriteSyncsDesktop`、`TestShellCompositionBoundary` | 失败逆序回滚清空 `PluginSurfaces` 媒体回调与 `ExternalEngines`，旧句柄不误清重绑实例，重复解绑幂等、会话通知单路，依赖边界成立 |
| 编译与真实装配 | `TestViewContractFieldsAndZeroPluginAPIImport`、`TestNativeViewCallSubscribeGestureAndHostEvents`、`TestAdapterRoutesBuiltinNativeSlotsExclusivelyWithoutDualProducer`、`TestAssertAllHostFieldsWiredRejectsNilAndTypedNilInterface` | 错签名编译失败，漏接线、错误来源和未传入的非零字段由行为断言拦截 |
| 存储集成 | `TestBuiltinViewRoundTrip/W01_SQLiteV6Cascade` | 在临时 SQLite 上验证实际关联行和级联结果，`PRAGMA foreign_key_check` 无返回行。另核对队列、KV、内存视图及写入失败的补偿 |

### 6.2 执行与通过标准

从仓库根目录执行。按[验证规程](spec/tech/verification-e2e.md)，每批运行 `GOWORK=off make check-fast`，改动状态、插件或并发时补 `GOWORK=off PLUME_RACE_INCLUDE_SHELL=1 make race-changed`，核对实际覆盖包。以下为定向命令及最终整合验证。已有同版完整日志可直接引用。按实际改动包替换定向命令中的包路径和用例名。并发场景按下面的 `-race -count=3` 形式复测。

```bash
GOWORK=off go test -trimpath=false -count=1 -v ./internal/app/chat/markdown
GOWORK=off go test -trimpath=false -race -count=3 -v -run '^(TestConcurrentTransferConsumesQueueItemOnce|TestU11QueueViewSwapPersistFailTransferAndTargetReject)$' ./internal/app/shell/turnctl
GOWORK=off make test-shell
GOWORK=off make check-sdk
GOWORK=off bash scripts/ci/check-imports.sh
GOWORK=off python3 scripts/ci/lib/test_imports.py
GOWORK=off bash scripts/ci/check-app-concurrency.sh --self-test
GOWORK=off bash scripts/ci/check-code-readability.sh --self-test
GOWORK=off bash scripts/ci/check-ui-composition.sh --self-test
GOWORK=off bash scripts/ci/check-backend-contracts.sh --self-test
GOWORK=off python3 scripts/ci/check_builtin_views.py --self-test
GOWORK=off python3 scripts/ci/check_builtin_views.py
git diff --check
```

用 `PLUME_CHECK_ROOT` 在临时夹具比较改前严格模式和改后默认检查。规则、文件、行号和错误类别一致，650 行通过，651 行失败。行数检查遇到无效根目录、空扫描、目录遍历或文件读取错误时必须退出 1。在四份基线原路径分别放入空文件或含历史额度的文件，合规样例须通过，违规样例即使注入历史环境变量也须按原规则报错。验证四组自测的变更触发、缓存命中、不安全缓存回退、并发冷启动和编译失败清理。正式命令退出 0，负例须按预期原因失败。保留原帧预算，竞态构建下的预算失败仍记失败。

合入或推送前集中执行一次 `GOWORK=off make check` 和 `GOWORK=off make merge-parity`。因本方案涉及 10 余个既有 `*_test.go` 的占位清理/旧入口迁移且四批合计改动超过 20 个生产 Go 文件，非 `--strict` 模式下 `make merge-parity` 输出 `WARN [测试断言保护]` 与 `WARN [规模提醒]` 属预期提醒（退出码仍为 0）；核销时须逐行确认被删测试行全部落在清单授权范围内、零削弱既有防回归断言（若跑 `--strict` 须在人工核对后再以 `PLUME_ALLOW_TEST_EDIT=1` 放行并记录核对结论）。

### 6.3 隐藏原生窗口与真实 WebView

按 `AGENTS.md` 按需触发原则，第一至四批分批推进期间不跑后台 E2E；仅在整合后的最终候选版本涉及真实挂载、焦点、副窗和 WebView 时集中执行一次 [builtin_views.py](scripts/e2e/builtin_views.py) 完整套件。复用 [bg_driver.py](scripts/e2e/bg_driver.py) 和隔离的 `-tags=e2e` 二进制。证据目录建在仓库外，成功创建后再执行下一行。只使用合成数据和隔离服务。

```bash
PLUME_UI_EVIDENCE="$(mktemp -d "${TMPDIR:-/tmp}/plume-readability-e2e.XXXXXX")"
GOWORK=off PLUME_E2E_HIDDEN=1 python3 scripts/e2e/builtin_views.py --suite all --out "${PLUME_UI_EVIDENCE:?}"
```

- `report.json` 和 `summary.md` 记录总状态 `PASS`，实际主副窗均不可见。原生视图 27/27 正负例通过，非 Web 页面 WebView 数为 0。矩阵 5/5，宽窄布局、主题、减动效、语言和键盘切换通过，`draft_isolated` 与 `draft_restored` 为 true。
- 浏览器 6/6，包含真实前进后退、标签操作、缩放、检视、弹窗回写和分离回收。`server_audit.json` 与报告共同证明拒绝后 `/restricted` 请求为 0，批准后至少 1，其他来源 `/forbidden` 始终为 0。
- 预览 3/3，卡片接管到面板、调整还原与发送、副窗归还。`target_user_delta=1`，`other_user_delta=0`，返回原生页 WebView 数为 0。逐项核对 PNG 可解码、尺寸和 SHA-256 前 16 位，抽查交接画面与焦点状态。系统输入法候选窗 `T07-M` 仅按独立实测记录，隐藏自动化报告保留 `PENDING_MANUAL_SIGN_OFF`。

## 7. 原子级可核销清单

每项确认后在行尾附 `相对证据路径#断言或命令`。删除项附代码差异和剩余引用核对结果。行为项引用第 6 节相应日志。`R`、`M`、`C` 组的应用路径相对 `internal/app/`。`B` 组中 `internal/` 开头的路径相对仓库根，其余相对 `internal/app/shell/`。

### 7.1 实施前核对

- [x] D001 记录 HEAD（基准 `2ba37ef4`）、工作区既有并行差异（涉及 `chat/composer/`、`desktop/{overlays,windows}/`、`shell/{sessionctl,wire*.go}`、`sidebar/{projects,sessions}/`、`state/`、`ui/engines/pluginsurface/` 及 `scripts/ci/lib/test_app_concurrency.py`，实施中严禁覆盖或回滚）与本批测试基线结果，区分既有失败。 —— 证据：`§8.1#git rev-parse HEAD=2ba37ef4; Phase 0 并行 53 项与改前 check-fast/markdown 基线已留存`
- [x] D002 核对第 7.3a 节全部声明的接口、构建标签、脚本和实际引用，先迁移仍在调用的夹具。 —— 证据：`§8.1#162 项全仓 rg 核对 0 隐式接口/构建标签冲突; internal/app/chat/markdown/chat_markdown_images_theme_test.go#OptionsForSession`
- [x] D003 确认四份额度文件零条目，留存严格检查的正反例结果。 —— 证据：`§8.3#四份基线核实 0 有效条目; D003 隔离夹具 8/8 改前严格模式锚点已留存`

### 7.2 物理删除的文件、历史依赖与数据核对

- [x] F001 删除 `scripts/ci/file-size-baseline.txt`。 —— 证据：`scripts/ci/file-size-baseline.txt#git diff +0/-2 物理删除(exists=false)`
- [x] F002 删除 `scripts/ci/code-readability-baseline.txt`。 —— 证据：`scripts/ci/code-readability-baseline.txt#git diff +0/-4 物理删除(exists=false)`
- [x] F003 删除 `scripts/ci/ui-composition-baseline.txt`。 —— 证据：`scripts/ci/ui-composition-baseline.txt#git diff +0/-4 物理删除(exists=false)`
- [x] F004 删除 `scripts/ci/backend-contracts-baseline.txt`。 —— 证据：`scripts/ci/backend-contracts-baseline.txt#git diff +0/-4 物理删除(exists=false)`
- [x] F005 删除文件行数检查的额度参数、`load_baseline`、`stale_baseline`/`cap` 分支及历史额度文案，拒绝空扫描和读取失败。 —— 证据见 `scripts/ci/lib/check_file_size.py` 与 §8.3 行数检查。
- [x] F006 删除可读性模板与入口的基线读写、比较和 `PLUME_READABILITY_BASELINE` 依赖。 —— 证据：`scripts/ci/check-code-readability.sh`、`scripts/ci/lib/code_readability_ast.go.tmpl#旧基线与 PLUME_READABILITY_BASELINE 0 命中`、`§8.3#四套 AST 自测`
- [x] F007 删除 UI 模板与入口的基线读写、比较、`PLUME_UI_COMP_BASELINE` 依赖及 `check.sh` 中的 `env -u PLUME_UI_COMP_BASELINE`。 —— 证据：`scripts/ci/check-ui-composition.sh`、`scripts/ci/lib/ui_composition_ast.go.tmpl`、`scripts/ci/check.sh#PLUME_UI_COMP_BASELINE 0 命中`、`§8.3#四套 AST 自测`
- [x] F008 删除后端模板与入口的基线读写、比较和 `PLUME_BACKEND_CONTRACTS_BASELINE` 依赖。 —— 证据：`scripts/ci/check-backend-contracts.sh`、`scripts/ci/lib/backend_contracts_ast.go.tmpl#PLUME_BACKEND_CONTRACTS_BASELINE 0 命中`、`§8.3#四套 AST 自测`
- [x] F009 删除三个入口的旧基线 CLI 选项、仅测试额度算法的夹具以及 `check-fast.sh`/`check.sh` 中的 `*-baseline.txt` 匹配项，保留真实违规反例。 —— 证据见 `scripts/ci/lib/test_{code_readability,ui_composition,backend_contracts}.py` 与 §8.3 隔离夹具。
- [x] F010 删除四个 AST 入口中复制的编译、缓存、权限和临时回收实现，合入 `scripts/ci/lib/run_ast_checker.sh`。 —— 证据见 `scripts/ci/check-{app-concurrency,code-readability,ui-composition,backend-contracts}.sh` 的调用与 §8.3 自测。
- [x] F011 核对旧表、旧列、旧索引和数据删除项均为 0，DDL、外键定义和库版本差异为空。 —— 证据：`internal/infra/storage/sqlitedb`、`internal/core/session#git diff 0 改动; 全仓 *.go diff SQLite DDL/外键/Schema 0 改动`（详见 `§8.2`）
- [x] F012 核对需移除的第三方模块、构建依赖与产品配置键均为 0，双模块依赖文件差异为空。 —— 证据：`go.mod`、`go.sum`、`pkg/go.mod`、`mygo.json#git diff 与 status 均为空(0 改动)`（详见 `§8.2`）

### 7.3a 第一批物理删除的全域失效声明（`internal/app/**`，共 162 项）

- [x] R001 删除 `chat/composer/entry.go` 的 `AttachPendingAttachments`（当前工作区并行改动已移除，实施时复核确认即核销）。 —— 证据：`internal/app/chat/composer/entry.go#AttachPendingAttachments`（Phase 0 并行已删，目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R002 删除 `chat/composer/entry.go` 的 `OpenSentAttachmentTarget`（当前工作区并行改动已移除，实施时复核确认即核销）。 —— 证据：`internal/app/chat/composer/entry.go#OpenSentAttachmentTarget`（Phase 0 并行已删，目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R003 删除 `chat/composer/entry.go` 的 `ClearComposerTextOnly`（当前工作区并行改动已移除，实施时复核确认即核销）。 —— 证据：`internal/app/chat/composer/entry.go#ClearComposerTextOnly`（Phase 0 并行已删，目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R004 删除 `chat/composer/entry.go` 的 `RefreshLocalExtensions`（当前工作区并行改动已移除，实施时复核确认即核销）。 —— 证据：`internal/app/chat/composer/entry.go#RefreshLocalExtensions`（Phase 0 并行已删，目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R005 删除 `chat/composer/composer_attachments.go` 的 `checkAttachmentPathExists`（当前工作区并行改动已移除，实施时复核确认即核销）。 —— 证据：`internal/app/chat/composer/composer_attachments.go#checkAttachmentPathExists`（Phase 0 并行已删，目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R006 删除 `chat/modelmenu/entry.go` 的 `BuildModelTrigger`。 —— 证据：`internal/app/chat/modelmenu/entry.go#BuildModelTrigger`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R007 删除 `chat/modelmenu/entry.go` 的 `ComposerModelTriggerLabel`。 —— 证据：`internal/app/chat/modelmenu/entry.go#ComposerModelTriggerLabel`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R008 删除 `chat/modelmenu/model_menu.go` 的 `composerModelTriggerLabel`。 —— 证据：`internal/app/chat/modelmenu/model_menu.go#composerModelTriggerLabel`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R009 删除 `chat/running/entry.go` 的 `BuildThinkingTrigger`。 —— 证据：`internal/app/chat/running/entry.go#BuildThinkingTrigger`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R010 删除 `chat/running/entry.go` 的 `BuildRunningIndicator`。 —— 证据：`internal/app/chat/running/entry.go#BuildRunningIndicator`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R011 删除 `chat/running/entry.go` 的 `BuildRunningIndicatorLive`。 —— 证据：`internal/app/chat/running/entry.go#BuildRunningIndicatorLive`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R012 删除 `chat/tools/entry.go` 的 `BuildApprovalBanner`。 —— 证据：`internal/app/chat/tools/entry.go#BuildApprovalBanner`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R013 删除 `chat/tools/entry.go` 的 `BuildPermissionTrigger`。 —— 证据：`internal/app/chat/tools/entry.go#BuildPermissionTrigger`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R014 删除 `chat/tools/entry.go` 的 `BuildPlanApprovalCard`。 —— 证据：`internal/app/chat/tools/entry.go#BuildPlanApprovalCard`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R015 删除 `chat/markdown/entry.go` 的 `ConfigureMarkdownOptions`。 —— 证据：`internal/app/chat/markdown/entry.go#ConfigureMarkdownOptions`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R016 删除 `chat/markdown/entry.go` 的 `ConfigureMarkdownOptionsForPane`。 —— 证据：`internal/app/chat/markdown/entry.go#ConfigureMarkdownOptionsForPane`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R017 删除 `chat/markdown/entry.go` 的 `ConfigureMarkdownOptionsForSession`。 —— 证据：`internal/app/chat/markdown/entry.go#ConfigureMarkdownOptionsForSession`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R018 删除 `chat/markdown/entry.go` 的 `ThinkingMarkdownTheme`。 —— 证据：`internal/app/chat/markdown/entry.go#ThinkingMarkdownTheme`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R019 删除 `chat/markdown/chat_markdown_options.go` 的 `configureMarkdownOptions`。 —— 证据：`internal/app/chat/markdown/chat_markdown_options.go#configureMarkdownOptions`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R020 删除 `chat/markdown/chat_markdown_options.go` 的 `configureMarkdownOptionsForPane`。 —— 证据：`internal/app/chat/markdown/chat_markdown_options.go#configureMarkdownOptionsForPane`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R021 删除 `chat/markdown/chat_markdown_options.go` 的 `configureMarkdownOptionsForSession`。 —— 证据：`internal/app/chat/markdown/chat_markdown_options.go#configureMarkdownOptionsForSession`（目标声明 0、diff `-` 命中、全仓 0 命中；`internal/app/chat/markdown/chat_markdown_images_theme_test.go` 已迁至 `OptionsForSession`）
- [x] R022 删除 `chat/markdown/chat_markdown_options.go` 的 `inferOptsContext`。 —— 证据：`internal/app/chat/markdown/chat_markdown_options.go#inferOptsContext`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R023 删除 `shell/sessionctl/session_draft.go` 的 `NotifySessionSwitched`。 —— 证据：`internal/app/shell/sessionctl/session_draft.go#NotifySessionSwitched`（目标声明 0、diff `-` 命中、全仓 0 命中；保留 `session_draft.go` 并行 `DiscardDraft`）
- [x] R024 删除 `shell/turnctl/queue_persist.go` 的 `PersistQueueItem`。 —— 证据：`internal/app/shell/turnctl/queue_persist.go#PersistQueueItem`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R025 删除 `shell/screenhost/geometry.go` 的 `allSelHandles`。 —— 证据：`internal/app/shell/screenhost/geometry.go#allSelHandles`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R026 删除 `shell/turnhost/revert_files.go` 的 `currentUILocale`。 —— 证据：`internal/app/shell/turnhost/revert_files.go#currentUILocale`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R027 删除 `shell/turnhost/runtime_jobs.go` 的 `TruncateDiagnosticsAfter`。 —— 证据：`internal/app/shell/turnhost/runtime_jobs.go#TruncateDiagnosticsAfter`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R028 删除 `shell/sessionctl/session_draft.go` 的 `ClearSessionConfirmModals`。 —— 证据：`internal/app/shell/sessionctl/session_draft.go#ClearSessionConfirmModals`（目标声明 0、diff `-` 命中、全仓 0 命中；保留 `session_draft.go` 并行 `DiscardDraft`）
- [x] R029 删除 `shell/sessionctl/controller.go` 的 `CurrentTitle`。 —— 证据：`internal/app/shell/sessionctl/controller.go#CurrentTitle`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R030 删除 `chat/filelink/entry.go` 的 `BuildFileRefPreviewTooltip`。 —— 证据：`internal/app/chat/filelink/entry.go#BuildFileRefPreviewTooltip`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R031 删除 `chat/filelink/entry.go` 的 `BuildMarkdownLinkContextMenu`。 —— 证据：`internal/app/chat/filelink/entry.go#BuildMarkdownLinkContextMenu`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R032 删除 `chat/filelink/entry.go` 的 `IsMessageQuietForFuzzyFileRefFor`。 —— 证据：`internal/app/chat/filelink/entry.go#IsMessageQuietForFuzzyFileRefFor`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R033 删除 `chat/filelink/entry.go` 的 `WorkspaceResolveRevision`。 —— 证据：`internal/app/chat/filelink/entry.go#WorkspaceResolveRevision`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R034 删除 `chat/filelink/chat_markdown_file_link.go` 的 `workspaceResolveRevision`。 —— 证据：`internal/app/chat/filelink/chat_markdown_file_link.go#workspaceResolveRevision`（目标声明 0、diff `-` 命中，目标包 `chat/filelink` 0 残留（仅 `chat/markdown` 结构体同名私有字段））
- [x] R035 删除 `chat/filelink/chat_markdown_file_menu.go` 的 `buildFileRefPreviewTooltip`。 —— 证据：`internal/app/chat/filelink/chat_markdown_file_menu.go#buildFileRefPreviewTooltip`（目标声明 0、diff `-` 命中，目标包 `chat/filelink` 0 残留（仅 `chat/markdown` 结构体同名私有字段））
- [x] R036 删除 `chat/filelink/chat_markdown_file_menu.go` 的 `buildMarkdownLinkContextMenu`。 —— 证据：`internal/app/chat/filelink/chat_markdown_file_menu.go#buildMarkdownLinkContextMenu`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R037 删除 `chat/filelink/chat_markdown_file_resolve.go` 的 `fuzzyFileRefWindow`。 —— 证据：`internal/app/chat/filelink/chat_markdown_file_resolve.go#fuzzyFileRefWindow`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R038 删除 `chat/filelink/chat_markdown_files.go` 的 `touchedWorkspacePaths`。 —— 证据：`internal/app/chat/filelink/chat_markdown_files.go#touchedWorkspacePaths`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R039 删除 `chat/filelink/chat_markdown_files.go` 的 `resolveWorkspaceFileRefUncached`。 —— 证据：`internal/app/chat/filelink/chat_markdown_files.go#resolveWorkspaceFileRefUncached`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R040 删除 `chat/filelink/chat_markdown_index_scan.go` 的 `UnregisterContext`。 —— 证据：`internal/app/chat/filelink/chat_markdown_index_scan.go#UnregisterContext`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R041 删除 `chat/markdown/chat_markdown_actions.go` 的 `openMarkdownFile`。 —— 证据：`internal/app/chat/markdown/chat_markdown_actions.go#openMarkdownFile`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R042 删除 `chat/running/chat_running_metrics.go` 的 `runningStageStatus`。 —— 证据：`internal/app/chat/running/chat_running_metrics.go#runningStageStatus`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R043 删除 `chat/running/welcome.go` 的 `GreetingForName`。 —— 证据：`internal/app/chat/running/welcome.go#GreetingForName`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R044 删除 `chat/tools/entry.go` 的 `PendingPlanApprovalForSession`。 —— 证据：`internal/app/chat/tools/entry.go#PendingPlanApprovalForSession`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R045 删除 `chat/tools/entry.go` 的 `HasPendingApprovalForCurrent`。 —— 证据：`internal/app/chat/tools/entry.go#HasPendingApprovalForCurrent`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R046 删除 `chat/tools/chat_tools_approval.go` 的 `hasPendingApprovalForCurrent`。 —— 证据：`internal/app/chat/tools/chat_tools_approval.go#hasPendingApprovalForCurrent`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R047 删除 `chat/tools/chat_tools_approval.go` 的 `pendingPlanApprovalForSession`。 —— 证据：`internal/app/chat/tools/chat_tools_approval.go#pendingPlanApprovalForSession`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R048 删除 `chat/tools/chat_tools_diff.go` 的 `formatDurationMs`。 —— 证据：`internal/app/chat/tools/chat_tools_diff.go#formatDurationMs`（目标声明 0、diff `-` 命中，目标包 `chat/tools` 0 残留（仅 `sidebar/extensions` 独立私有函数））
- [x] R049 删除 `chat/tools/chat_tools_swap.go` 的 `ActiveHumanRequestKindForCurrent`。 —— 证据：`internal/app/chat/tools/chat_tools_swap.go#ActiveHumanRequestKindForCurrent`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R050 删除 `chat/transcript/entry.go` 的 `BuildThinkingBlockFor`。 —— 证据：`internal/app/chat/transcript/entry.go#BuildThinkingBlockFor`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R051 删除 `chat/transcript/chat_question_nav.go` 的 `formatConversationTime`。 —— 证据：`internal/app/chat/transcript/chat_question_nav.go#formatConversationTime`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R052 删除 `chat/transcript/chat_question_nav.go` 的 `collectNavQuestions`。 —— 证据：`internal/app/chat/transcript/chat_question_nav.go#collectNavQuestions`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R053 删除 `chat/transcript/cards/compaction_row.go` 的 `BuildRetryRowFor`（同步清理 `chat/transcript/cards/regression_p4_test.go` 文件头过期提及）。 —— 证据：`internal/app/chat/transcript/cards/compaction_row.go#BuildRetryRowFor`（目标声明 0、diff `-` 命中、全仓 0 命中；同步清理 `internal/app/chat/transcript/cards/regression_p4_test.go:1` 过期注释）
- [x] R054 删除 `chat/transcript/cards/delivery_row.go` 的 `FormatTurnStatsBadge`。 —— 证据：`internal/app/chat/transcript/cards/delivery_row.go#FormatTurnStatsBadge`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R055 删除 `chat/transcript/cards/delivery_row.go` 的 `HoverColor`。 —— 证据：`internal/app/chat/transcript/cards/delivery_row.go#HoverColor`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R056 删除 `chat/transcript/cards/delivery_row.go` 的 `palIcon`。 —— 证据：`internal/app/chat/transcript/cards/delivery_row.go#palIcon`（目标声明 0、diff `-` 命中，目标包 `chat/transcript/cards` 0 残留（仅 `chat/composer`、`chat/tools` 独立私有函数））
- [x] R057 删除 `chat/transcript/cards/delivery_row.go` 的 `palIconMuted`。 —— 证据：`internal/app/chat/transcript/cards/delivery_row.go#palIconMuted`（目标声明 0、diff `-` 命中，目标包 `chat/transcript/cards` 0 残留（仅 `chat/composer` 独立私有函数））
- [x] R058 删除 `desktop/bridge/web/browser_driver.go` 的 `SetAgentThinking`。 —— 证据：`internal/app/desktop/bridge/web/browser_driver.go#SetAgentThinking`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R059 删除 `desktop/bridge/web/browser_guard.go` 的 `SetDriver`。 —— 证据：`internal/app/desktop/bridge/web/browser_guard.go#SetDriver`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R060 删除 `desktop/bridge/web/browser_guard.go` 的 `SetRevokeCallbacks`。 —— 证据：`internal/app/desktop/bridge/web/browser_guard.go#SetRevokeCallbacks`（目标声明 0、diff `-` 命中、全仓 0 命中；级联清理 `browser_lifecycle.go` 死回调分支）
- [x] R061 删除 `desktop/bridge/web/browser_manager.go` 的 `PrepareOpenTabWithLease`。 —— 证据：`internal/app/desktop/bridge/web/browser_manager.go#PrepareOpenTabWithLease`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R062 删除 `desktop/bridge/web/browser_manager_ops.go` 的 `ReloadTabHandle`。 —— 证据：`internal/app/desktop/bridge/web/browser_manager_ops.go#ReloadTabHandle`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R063 删除 `desktop/bridge/web/browser_manager_ops.go` 的 `UpdateViewportNonBlocking`。 —— 证据：`internal/app/desktop/bridge/web/browser_manager_ops.go#UpdateViewportNonBlocking`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R064 删除 `desktop/bridge/web/browser_manager_ops.go` 的 `IsTurnActive`。 —— 证据：`internal/app/desktop/bridge/web/browser_manager_ops.go#IsTurnActive`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R065 删除 `desktop/bridge/web/browser_manager_ops.go` 的 `LastPopupLoginResult`。 —— 证据：`internal/app/desktop/bridge/web/browser_manager_ops.go#LastPopupLoginResult`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R066 删除 `desktop/bridge/web/browser_page_media.go` 的 `SyncViewportLayout`。 —— 证据：`internal/app/desktop/bridge/web/browser_page_media.go#SyncViewportLayout`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R067 删除 `desktop/bridge/web/browser_policy.go` 的 `ResolveOmniboxInput`。 —— 证据：`internal/app/desktop/bridge/web/browser_policy.go#ResolveOmniboxInput`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R068 删除 `desktop/bridge/web/browser_policy.go` 的 `ValidateLocalHTMLPath`。 —— 证据：`internal/app/desktop/bridge/web/browser_policy.go#ValidateLocalHTMLPath`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R069 删除 `desktop/bridge/web/browser_policy.go` 的 `hasExplicitScheme`。 —— 证据：`internal/app/desktop/bridge/web/browser_policy.go#hasExplicitScheme`（目标声明 0、diff `-` 命中，目标包 `desktop/bridge/web` 0 残留（仅 `plugin/builtin/web/browser/policy.go` 独立私有函数））
- [x] R070 删除 `desktop/bridge/web/browser_policy.go` 的 `looksLikeHostOrLoopback`。 —— 证据：`internal/app/desktop/bridge/web/browser_policy.go#looksLikeHostOrLoopback`（目标声明 0、diff `-` 命中，目标包 `desktop/bridge/web` 0 残留（仅 `startpane/model.go`、`browser/policy.go` 独立私有函数））
- [x] R071 删除 `desktop/bridge/web/preview_validate.go` 的 `StripScriptsForDraft`。 —— 证据：`internal/app/desktop/bridge/web/preview_validate.go#StripScriptsForDraft`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R072 删除 `desktop/bridge/web/preview_validate.go` 的 `ExtractPartialStringField`。 —— 证据：`internal/app/desktop/bridge/web/preview_validate.go#ExtractPartialStringField`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R073 删除 `desktop/bridge/web/preview_validate.go` 的 `ResolveDebouncedWidth`。 —— 证据：`internal/app/desktop/bridge/web/preview_validate.go#ResolveDebouncedWidth`（目标声明 0、diff `-` 命中、全仓 0 命中；级联清理 `preview_host.go` 死类型 `resizeDebounceState`）
- [x] R074 删除 `desktop/media/decode_pool.go` 的 `mediaBitmap`。 —— 证据：`internal/app/desktop/media/decode_pool.go#mediaBitmap`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R075 删除 `desktop/updater/entry.go` 的 `CloseRelaunchConfirm`。 —— 证据：`internal/app/desktop/updater/entry.go#CloseRelaunchConfirm`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R076 删除 `panel/files/entry.go` 的 `RebindFilesPanel`。 —— 证据：`internal/app/panel/files/entry.go#RebindFilesPanel`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R077 删除 `panel/frame/entry.go` 的 `PrepareRestoredTracePanel`。 —— 证据：`internal/app/panel/frame/entry.go#PrepareRestoredTracePanel`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R078 删除 `panel/frame/entry.go` 的 `BuildPanelTopRow`。 —— 证据：`internal/app/panel/frame/entry.go#BuildPanelTopRow`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R079 删除 `panel/frame/entry.go` 的 `FinishPanelDrag`。 —— 证据：`internal/app/panel/frame/entry.go#FinishPanelDrag`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R080 删除 `panel/frame/entry.go` 的 `ResetPanelHeaderTransient`。 —— 证据：`internal/app/panel/frame/entry.go#ResetPanelHeaderTransient`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R081 删除 `panel/frame/panel.go` 的 `finishPanelDrag`。 —— 证据：`internal/app/panel/frame/panel.go#finishPanelDrag`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R082 删除 `panel/frame/panel_stacked.go` 的 `SingleStackedPanelHeight`。 —— 证据：`internal/app/panel/frame/panel_stacked.go#SingleStackedPanelHeight`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R083 删除 `panel/frame/startpane/builders.go` 的 `BuildFileItem`。 —— 证据：`internal/app/panel/frame/startpane/builders.go#BuildFileItem`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R084 删除 `panel/git/entry.go` 的 `GitSmallPillButton`。 —— 证据：`internal/app/panel/git/entry.go#GitSmallPillButton`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R085 删除 `panel/git/entry.go` 的 `RunEnvGitQuickAction`。 —— 证据：`internal/app/panel/git/entry.go#RunEnvGitQuickAction`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R086 删除 `panel/git/entry.go` 的 `SyncAfterEnvOrPanelGitMutation`。 —— 证据：`internal/app/panel/git/entry.go#SyncAfterEnvOrPanelGitMutation`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R087 删除 `panel/git/entry.go` 的 `RefreshGitPanel`。 —— 证据：`internal/app/panel/git/entry.go#RefreshGitPanel`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R088 删除 `panel/git/entry.go` 的 `ToggleGitChangeFile`。 —— 证据：`internal/app/panel/git/entry.go#ToggleGitChangeFile`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R089 删除 `panel/git/panel_git.go` 的 `gitSmallPillButton`。 —— 证据：`internal/app/panel/git/panel_git.go#gitSmallPillButton`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R090 删除 `panel/git/panel_git_sync.go` 的 `formatGitStatCount`。 —— 证据：`internal/app/panel/git/panel_git_sync.go#formatGitStatCount`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R091 删除 `panel/preview/entry.go` 的 `LoadFilePreview`。 —— 证据：`internal/app/panel/preview/entry.go#LoadFilePreview`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R092 删除 `panel/terminal/entry.go` 的 `RestartTab`。 —— 证据：`internal/app/panel/terminal/entry.go#RestartTab`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R093 删除 `panel/terminal/panel_terminal_exec.go` 的 `RunWithExit`。 —— 证据：`internal/app/panel/terminal/panel_terminal_exec.go#RunWithExit`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R094 删除 `shell/appearancehost/backdrop_runtime.go` 的 `ApplyGlobalBackgroundFile`。 —— 证据：`internal/app/shell/appearancehost/backdrop_runtime.go#ApplyGlobalBackgroundFile`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R095 删除 `shell/pluginui/adapter_slots.go` 的 `BuildWelcomeLine`。 —— 证据：`internal/app/shell/pluginui/adapter_slots.go#BuildWelcomeLine`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R096 删除 `shell/pluginui/adapter_slots.go` 的 `BuildDeleteNote`。 —— 证据：`internal/app/shell/pluginui/adapter_slots.go#BuildDeleteNote`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R097 删除 `shell/pluginui/surface_guards.go` 的 `RegisterSurfaceOverlayGuard`。 —— 证据：`internal/app/shell/pluginui/surface_guards.go#RegisterSurfaceOverlayGuard`（目标声明 0、diff `-` 命中、全仓 0 命中；级联清理 `pluginui/{lifecycle,manager,surface_guards}.go` 守卫死代码）
- [x] R098 删除 `shell/pluginui/theme_sync.go` 的 `HasHTMLSurface`。 —— 证据：`internal/app/shell/pluginui/theme_sync.go#HasHTMLSurface`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R099 删除 `sidebar/extensions/market/market_chrome.go` 的 `BuildBreadcrumbs`。 —— 证据：`internal/app/sidebar/extensions/market/market_chrome.go#BuildBreadcrumbs`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R100 删除 `sidebar/extensions/market/market_filters.go` 的 `BuildTabFilterBar`。 —— 证据：`internal/app/sidebar/extensions/market/market_filters.go#BuildTabFilterBar`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R101 删除 `sidebar/extensions/market/market_filters.go` 的 `ShelfIconFor`。 —— 证据：`internal/app/sidebar/extensions/market/market_filters.go#ShelfIconFor`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R102 删除 `sidebar/extensions/market/market_grid.go` 的 `TintForName`。 —— 证据：`internal/app/sidebar/extensions/market/market_grid.go#TintForName`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R103 删除 `sidebar/projects/entry.go` 的 `GitStatusForCWD`（当前工作区并行改动已移除，实施时复核确认即核销）。 —— 证据：`internal/app/sidebar/projects/entry.go#GitStatusForCWD`（Phase 0 并行已删，目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R104 删除 `sidebar/projects/entry.go` 的 `EnsureWorkspaceGitStatusFor`（当前工作区并行改动已移除，实施时复核确认即核销）。 —— 证据：`internal/app/sidebar/projects/entry.go#EnsureWorkspaceGitStatusFor`（Phase 0 并行已删，目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R105 删除 `sidebar/projects/entry.go` 的 `EnsureWorkspaceConfigFor`（当前工作区并行改动已移除，实施时复核确认即核销）。 —— 证据：`internal/app/sidebar/projects/entry.go#EnsureWorkspaceConfigFor`（Phase 0 并行已删，目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R106 删除 `sidebar/rail/entry.go` 的 `BuildTopToolbar`。 —— 证据：`internal/app/sidebar/rail/entry.go#BuildTopToolbar`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R107 删除 `sidebar/rail/entry.go` 的 `BuildTopToolbarControls`。 —— 证据：`internal/app/sidebar/rail/entry.go#BuildTopToolbarControls`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R108 删除 `sidebar/rail/entry.go` 的 `buildTopToolbar`。 —— 证据：`internal/app/sidebar/rail/entry.go#buildTopToolbar`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R109 删除 `sidebar/rail/entry.go` 的 `buildTopToolbarControls`。 —— 证据：`internal/app/sidebar/rail/entry.go#buildTopToolbarControls`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R110 删除 `sidebar/rail/sidebar_shortcuts_catalog.go` 的 `resolvedPinnedShortcuts`。 —— 证据：`internal/app/sidebar/rail/sidebar_shortcuts_catalog.go#resolvedPinnedShortcuts`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R111 删除 `sidebar/sessions/entry.go` 的 `SessionIsActivelyRunningOrWaiting`（当前工作区并行改动已移除，实施时复核确认即核销）。 —— 证据：`internal/app/sidebar/sessions/entry.go#SessionIsActivelyRunningOrWaiting`（Phase 0 并行已删，目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R112 删除 `state/anim/brand_mark.go` 的 `ArcPressPose`。 —— 证据：`internal/app/state/anim/brand_mark.go#ArcPressPose`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R113 删除 `state/anim/brand_mark.go` 的 `ArcPressAnim`。 —— 证据：`internal/app/state/anim/brand_mark.go#ArcPressAnim`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R114 删除 `state/anim/image_flight.go` 的 `GalleryChromeState`。 —— 证据：`internal/app/state/anim/image_flight.go#GalleryChromeState`（目标声明 0、diff `-` 命中、全仓 0 命中；随 R114–R116 级联清理 `imageFlightEpsilon`）
- [x] R115 删除 `state/anim/image_flight.go` 的 `TransformedImageRect`。 —— 证据：`internal/app/state/anim/image_flight.go#TransformedImageRect`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R116 删除 `state/anim/image_flight.go` 的 `PaintFlightImage`。 —— 证据：`internal/app/state/anim/image_flight.go#PaintFlightImage`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R117 删除 `state/anim/motion.go` 的 `FadeRevealAttr`。 —— 证据：`internal/app/state/anim/motion.go#FadeRevealAttr`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R118 删除 `state/anim/motion_reveal.go` 的 `PlumeCollapseTransition`。 —— 证据：`internal/app/state/anim/motion_reveal.go#PlumeCollapseTransition`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R119 删除 `state/anim/motion_reveal.go` 的 `PlumeCollapsibleBlock`。 —— 证据：`internal/app/state/anim/motion_reveal.go#PlumeCollapsibleBlock`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R120 删除 `state/anim/motion_scroll.go` 的 `PlumeScrollbarStyle`。 —— 证据：`internal/app/state/anim/motion_scroll.go#PlumeScrollbarStyle`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R121 删除 `state/anim/motion_scroll.go` 的 `PlumeSubtleScrollbarStyle`。 —— 证据：`internal/app/state/anim/motion_scroll.go#PlumeSubtleScrollbarStyle`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R122 删除 `state/anim/motion_scroll.go` 的 `PlumeScrollThumb`。 —— 证据：`internal/app/state/anim/motion_scroll.go#PlumeScrollThumb`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R123 删除 `state/anim/motion_scroll.go` 的 `PaintVerticalEdgeFade`。 —— 证据：`internal/app/state/anim/motion_scroll.go#PaintVerticalEdgeFade`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R124 删除 `state/anim/motion_scroll.go` 的 `PaintVerticalEdgeFadeDynamic`。 —— 证据：`internal/app/state/anim/motion_scroll.go#PaintVerticalEdgeFadeDynamic`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R125 删除 `state/anim/motion_scroll_text.go` 的 `PlumeScrollTextStyled`。 —— 证据：`internal/app/state/anim/motion_scroll_text.go#PlumeScrollTextStyled`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R126 删除 `state/anim/motion_scroll_text.go` 的 `lerpColorSRGB`。 —— 证据：`internal/app/state/anim/motion_scroll_text.go#lerpColorSRGB`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R127 删除 `state/anim/motion_swap.go` 的 `PlumeSwapContent`。 —— 证据：`internal/app/state/anim/motion_swap.go#PlumeSwapContent`（目标声明 0、diff `-` 命中、全仓 0 命中；同步修正 `internal/app/chat/running/handoff.go` 注释提及）
- [x] R128 删除 `state/anim/motion_swap.go` 的 `PlumeSwapTextContinuous`。 —— 证据：`internal/app/state/anim/motion_swap.go#PlumeSwapTextContinuous`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R129 删除 `state/diagnostics/trace_state.go` 的 `HasActiveFilters`。 —— 证据：`internal/app/state/diagnostics/trace_state.go#HasActiveFilters`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R130 删除 `state/environment/card.go` 的 `buildGroup`。 —— 证据：`internal/app/state/environment/card.go#buildGroup`（目标声明 0、diff `-` 命中，目标包 `state/environment` 0 残留（仅 `state/extensions/views/collab/subagents/settings_page.go` 独立方法））
- [x] R131 删除 `state/environment/section.go` 的 `IsSessionScopedSection`。 —— 证据：`internal/app/state/environment/section.go#IsSessionScopedSection`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R132 删除 `state/extensions/extensions_elicitation_queue.go` 的 `HasActiveForSession`。 —— 证据：`internal/app/state/extensions/extensions_elicitation_queue.go#HasActiveForSession`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R133 删除 `state/extensions/extensions_filters.go` 的 `ReadOnlyManaged`。 —— 证据：`internal/app/state/extensions/extensions_filters.go#ReadOnlyManaged`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R134 删除 `state/extensions/extensions_filters.go` 的 `IsExternalManaged`。 —— 证据：`internal/app/state/extensions/extensions_filters.go#IsExternalManaged`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R135 删除 `state/extensions/extensions_hub_modals.go` 的 `IsCollectionExpanded`。 —— 证据：`internal/app/state/extensions/extensions_hub_modals.go#IsCollectionExpanded`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R136 删除 `state/extensions/extensions_hub_modals.go` 的 `ToggleCollectionExpanded`。 —— 证据：`internal/app/state/extensions/extensions_hub_modals.go#ToggleCollectionExpanded`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R137 删除 `state/extensions/extensions_hub_modals.go` 的 `SetOAuthCancel`。 —— 证据：`internal/app/state/extensions/extensions_hub_modals.go#SetOAuthCancel`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R138 删除 `state/extensions/extensions_hub_modals.go` 的 `CloseSkillEditor`。 —— 证据：`internal/app/state/extensions/extensions_hub_modals.go#CloseSkillEditor`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R139 删除 `state/extensions/extensions_market_state.go` 的 `IsInstalledView`。 —— 证据：`internal/app/state/extensions/extensions_market_state.go#IsInstalledView`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R140 删除 `state/extensions/extensions_market_state.go` 的 `IconFor`。 —— 证据：`internal/app/state/extensions/extensions_market_state.go#IconFor`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R141 删除 `state/extensions/plugins/manifest.go` 的 `IsValidBuiltinID`。 —— 证据：`internal/app/state/extensions/plugins/manifest.go#IsValidBuiltinID`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R142 删除 `state/extensions/views/collab/sidechat/deps.go` 的 `peekShown`。 —— 证据：`internal/app/state/extensions/views/collab/sidechat/deps.go#peekShown`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R143 删除 `state/extensions/views/collab/sidechat/deps.go` 的 `palAccent`。 —— 证据：`internal/app/state/extensions/views/collab/sidechat/deps.go#palAccent`（目标声明 0、diff `-` 命中，目标包 `state/extensions/views/collab/sidechat` 0 残留（仅 `chat/composer`、`chat/tools` 独立私有函数））
- [x] R144 删除 `state/extensions/views/collab/spawnsession/types.go` 的 `currentTimeNow`。 —— 证据：`internal/app/state/extensions/views/collab/spawnsession/types.go#currentTimeNow`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R145 删除 `state/extensions/views/collab/subagents/round_grouping.go` 的 `OrderRosterTasks`。 —— 证据：`internal/app/state/extensions/views/collab/subagents/round_grouping.go#OrderRosterTasks`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R146 删除 `state/extensions/views/collab/subagents/round_grouping.go` 的 `AssignRoleAvatars`。 —— 证据：`internal/app/state/extensions/views/collab/subagents/round_grouping.go#AssignRoleAvatars`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R147 删除 `state/extensions/views/ops/ssh/workspace_events.go` 的 `RequestRefresh`。 —— 证据：`internal/app/state/extensions/views/ops/ssh/workspace_events.go#RequestRefresh`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R148 删除 `state/kit/modelpicker/trigger.go` 的 `BuildBrandIcon`。 —— 证据：`internal/app/state/kit/modelpicker/trigger.go#BuildBrandIcon`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R149 删除 `state/kit/pane/composer_media.go` 的 `EnsureKeyVersion`。 —— 证据：`internal/app/state/kit/pane/composer_media.go#EnsureKeyVersion`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R150 删除 `state/kit/pane/layout_metrics.go` 的 `IsApprovalExiting`。 —— 证据：`internal/app/state/kit/pane/layout_metrics.go#IsApprovalExiting`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R151 删除 `state/kit/pane/pane.go` 的 `IsSplitSlot`。 —— 证据：`internal/app/state/kit/pane/pane.go#IsSplitSlot`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R152 删除 `state/kit/pane/pane.go` 的 `OtherPane`。 —— 证据：`internal/app/state/kit/pane/pane.go#OtherPane`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R153 删除 `state/kit/settings_kit.go` 的 `SettingsReactiveSectionBlock`。 —— 证据：`internal/app/state/kit/settings_kit.go#SettingsReactiveSectionBlock`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R154 删除 `state/kit/settings_kit.go` 的 `SettingsReactiveRow`。 —— 证据：`internal/app/state/kit/settings_kit.go#SettingsReactiveRow`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R155 删除 `state/kit/settings_kit.go` 的 `SettingsReactiveRowIcon`。 —— 证据：`internal/app/state/kit/settings_kit.go#SettingsReactiveRowIcon`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R156 删除 `state/kit/settings_kit.go` 的 `FormatSentAt`。 —— 证据：`internal/app/state/kit/settings_kit.go#FormatSentAt`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R157 删除 `state/prefs/preferences_plugins.go` 的 `SetWorktreeForProject`。 —— 证据：`internal/app/state/prefs/preferences_plugins.go#SetWorktreeForProject`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R158 删除 `state/prefs/sidebar_shortcuts.go` 的 `ResetSidebarTopNav`。 —— 证据：`internal/app/state/prefs/sidebar_shortcuts.go#ResetSidebarTopNav`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R159 删除 `state/prefs/sidebar_shortcuts.go` 的 `ResetSidebarShortcuts`。 —— 证据：`internal/app/state/prefs/sidebar_shortcuts.go#ResetSidebarShortcuts`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] R160 删除 `state/session.go` 的 `ReplyPrefix`。 —— 证据：`internal/app/state/session.go#ReplyPrefix`（目标声明 0、diff `-` 命中、全仓 0 命中；`check-imports.sh` 复核 `state` Tier A 0 过期边）
- [x] R161 删除 `state/sidebar.go` 的 `HasSessionOverlay`。 —— 证据：`internal/app/state/sidebar.go#HasSessionOverlay`（目标声明 0、diff `-` 命中、全仓 0 命中；`check-imports.sh` 复核 `state` Tier A 0 过期边）
- [x] R162 删除 `state/workflow/unified_plan_ops.go` 的 `SetReportExpanded`。 —— 证据：`internal/app/state/workflow/unified_plan_ops.go#SetReportExpanded`（目标声明 0、diff `-` 命中、全仓 0 命中）

### 7.3b 第二批随规则合并物理删除的旧入口（共 9 项）

- [x] M001 删除 `shell/pluginops/web/native_deps.go` 的 `NewPreviewCardDeps`。 —— 证据：`internal/app/shell/pluginops/web/native_deps.go#NewPreviewCardDeps`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] M002 删除 `shell/pluginops/web/native_deps.go` 的 `NewPreviewPanelDeps`。 —— 证据：`internal/app/shell/pluginops/web/native_deps.go#NewPreviewPanelDeps`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] M003 删除 `shell/pluginops/web/native_deps.go` 的 `Host.NewBrowserPanelDeps`。 —— 证据：`internal/app/shell/pluginops/web/native_deps.go#Host.NewBrowserPanelDeps`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] M004 删除 `shell/pluginops/web/native_deps.go` 的包函数 `NewBrowserPanelDeps`。 —— 证据：`internal/app/shell/pluginops/web/native_deps.go#NewBrowserPanelDeps`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] M005 删除 `shell/pluginops/web/native_deps.go` 的 `BrowserPanelDepsOptions`。 —— 证据：`internal/app/shell/pluginops/web/native_deps.go#BrowserPanelDepsOptions`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] M006 删除 `shell/pluginops/web/panel_reveal.go` 的 `onBrowserPageMeta`。 —— 证据：`internal/app/shell/pluginops/web/panel_reveal.go#onBrowserPageMeta`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] M007 删除 `shell/pluginops/actions/host.go` 的 `SSHApprovalNotice`。 —— 证据：`internal/app/shell/pluginops/actions/host.go#SSHApprovalNotice`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] M008 删除 `shell/plugin_slots_wire.go` 的 `pendingSSHApprovalNotices`。 —— 证据：`internal/app/shell/plugin_slots_wire.go#pendingSSHApprovalNotices`（目标声明 0、diff `-` 命中、全仓 0 命中）
- [x] M009 删除 `shell/pluginops/actions/commands.go` 的 `ApplyExternalCommandData`。 —— 证据：`internal/app/shell/pluginops/actions/commands.go#ApplyExternalCommandData`（目标声明 0、diff `-` 命中、全仓 0 命中）

### 7.4 物理删除的重复逻辑与占位

- [x] C001 从 `ssh.PendingApprovalItem` 删除 `ApprovalID`、`HostID`、`HostName`、`ProposedCommand`、`PageID`。 —— 证据：`internal/app/shell/pluginops/ssh/host.go#L60-64 仅留 ID/SessionID/Title; 5 字段 0 残留`、`§8.3#TestHostPendingApprovalsFormattingAndTruncation`
- [x] C002 删除通知层的命令截断、标题与 ID 拼接、页面键字面量，并补齐非空 `pageID` 比较与跳转守卫。 —— 证据：`internal/app/shell/pluginops/actions/catalog_meta.go#L341-369 去截断拼接/硬编码并补非空 pageID 守卫`、`§8.3#TestCatalogNotificationsWorktreeWarningAndStartPane`
- [x] C003 删除浏览器选项中从未注入的 `SyncMount` 及分支。 —— 证据：`internal/app/shell/pluginops/web/native_deps.go#SyncMount 0 命中, L82 browserPanelDeps`、`§8.3#TestBrowserPanelDepsPoolPriorityDynamicRereadAndMuteGuard`
- [x] C004 删除 `ApplyExternalCommandOpenPage` 的原始 JSON 签名和重复载荷解析。 —— 证据：`internal/app/shell/pluginops/actions/commands.go#L474 3参签名`、`internal/app/shell/plugin_runtime_wire_test.go#L1345-1352`、`§8.3#TestCommandsApplyDataOpenPageAndMapEngine`
- [x] C005 删除 `host_action.go`、`publish_url.go` 中重复的目标归属键拼接。 —— 证据：`internal/app/shell/pluginops/actions/host_action.go#L326 qualifyOwnedExtTarget`、`publish_url.go#L193 共用`、`§8.3#TestCrossPluginPageAndPanelHijackRejected`
- [x] C006 删除两个 OpenAI 协议的重复回复收尾计算。 —— 证据：`internal/core/llm/openai/openai_compat.go#L17 finalizeOpenAIReply`、`openai_chat.go#L193`、`openai_responses.go#L108`、`§8.3#TestFinalizeOpenAIReplyAndRequestBuildCancelParity`
- [x] C007 删除 `FinishReply` 重复的 Toast 构造和副窗、托盘刷新。 —— 证据：`internal/app/shell/turnctl/turn_lifecycle.go#L269 refreshPopoutAndTray, L369/L473 共用`、`§8.3#TestFinishReplyNotifiesSidebarDomainAndClearsRunningWithBgJob`
- [x] C008 删除 `ExpandingSearch` 四布尔参数组合及其调用。 —— 证据：`internal/ui/molecules/form/expanding_search.go#setExpanded 0 命中, L269-278 四语义操作`、`§8.3#TestExpandingSearchMorphKeyboardPanelAndZeroFPS`
- [x] C009 删除 `wirePluginRuntimeV2` 的重复逆序释放循环，并补齐 `BindPluginSurfaceMedia` 媒体回调与 `OnExternalEnginesBound` 外部引擎桥接的逆序清理配对。 —— 证据：`internal/app/shell/plugin_runtime_wire.go#L199 runCleanups, L244-245/L331-332 逆序清零`、`§8.3#TestCompositionRootMidInitFailureLIFORollback`
- [x] C010 删除 SSH 终端首帧与重显重复判断、绑定前失败的重复释放代码。 —— 证据：`internal/app/shell/pluginops/ssh/terminal_mount.go#L173 resolveMount, L303 abortBind`、`§8.3#TestBuildTerminalReshowAndBindRejectionCleanup`
- [x] C011 删除 `stage1_consistency_test.go` 自构造并读回常量的片段，保留文件导入约束。 —— 证据：`internal/ui/engines/pluginsurface/stage1_consistency_test.go#git diff +0/-32, 保留 L18-35 零 pluginapi 约束`、`§8.3#TestViewContractFieldsAndZeroPluginAPIImport`
- [x] C012 删除 `chat/transcript/approval_ghost_drag_regression_test.go` 的 `strings.TrimSpace` 占位声明，清理失效导入。 —— 证据：`internal/app/chat/transcript/approval_ghost_drag_regression_test.go#git diff +0/-3, 占位与导入 0 残留`
- [x] C013 删除 `chat/transcript/agent_status_016_regression_test.go` 的 `pane.PrimaryID` 占位声明，清理失效导入。 —— 证据：`internal/app/chat/transcript/agent_status_016_regression_test.go#git diff +0/-3, 占位与导入 0 残留`
- [x] C014 删除 `desktop/updater/header_update_test.go` 的 `strings.TrimSpace` 占位声明，清理失效导入。 —— 证据：`internal/app/desktop/updater/header_update_test.go#git diff +0/-3, 占位与导入 0 残留`
- [x] C015 删除 `shell/turnctl/engine_step_split_test.go` 的 `llm.Content{}` 占位声明，清理失效导入。 —— 证据：`internal/app/shell/turnctl/engine_step_split_test.go#git diff +0/-3, 占位与导入 0 残留`
- [x] C016 删除 `shell/splitview_e2e_test.go` 的 `session.Summary` 占位声明，清理失效导入。 —— 证据：`internal/app/shell/splitview_e2e_test.go#git diff +0/-4, 占位与导入 0 残留`
- [x] C017 删除 `shell/unified_plan_006_e2e_test.go` 的 `s.Px` 占位声明，清理失效导入。 —— 证据：`internal/app/shell/unified_plan_006_e2e_test.go#git diff +0/-4, s.Px 占位与 style 导入 0 残留`
- [x] C018 删除 `shell/unified_plan_006_e2e_test.go` 的 `strings.Contains` 占位声明，保留真实调用和导入。 —— 证据：`internal/app/shell/unified_plan_006_e2e_test.go#删占位, 保留 L16 strings 导入与 L525 真实 strings.Contains`

### 7.5 逐处核销新建视图回滚与补载原子性

- [x] B001 `internal/app/state/session_collections.go` 统一处置原指针并按实例摘除，覆盖空指针安全、同 ID 替换和重复处置，并同步文件头注释、GoDoc、并发规则与 AST 诊断提示。 —— 证据：`internal/app/state/session_collections.go#L179-181 DiscardNewSessionView`、`session_collections_test.go`、`spec/tech/app-concurrency.md`、`scripts/ci/lib/app_concurrency_ast.go.tmpl`、`§8.3#TestSessionViewOwnershipAndDraftIsolation & app-concurrency 210/210`
- [x] B002 `sessionctl/scheduled_status.go` 拒启保留后续摘要改动。 —— 证据：`internal/app/shell/sessionctl/scheduled_status.go#L81 DiscardNewSessionView`、`§8.3#TestU08StartScheduledSessionRollbackHeadShiftAndViewSwap`
- [x] B003 `turnctl/send_session.go` 发送被拒时保留既有视图。 —— 证据：`internal/app/shell/turnctl/send_session.go#L69 DiscardNewSessionView`、`§8.3#TestSendToSessionValidationDeliveryModesAndDirectAcceptance`
- [x] B004 `turnctl/collab_queue.go` 目标拒收保留原消息。 —— 证据：`internal/app/shell/turnctl/collab_queue.go#L277 DiscardNewSessionView`、`§8.3#TestU11QueueViewSwapPersistFailTransferAndTargetReject & TestConcurrentTransferConsumesQueueItemOnce`
- [x] B005 `turnhost/plan_mode.go` 保留权限、报告及存储补偿。 —— 证据：`internal/app/shell/turnhost/plan_mode.go#L220 DiscardNewSessionView（保留并行改动）`、`§8.3#TestPlanHandoffU08CompensationModelSyncAndViewGeneration`
- [x] B006 `pluginops/collab/subsessions.go` 返回原拒启错误。 —— 证据：`internal/app/shell/pluginops/collab/subsessions.go#L277 DiscardNewSessionView`、`§8.3#TestCollabSubsessionLifecycleCompensationAndWakeU09`
- [x] B007 `pluginops/collab/host.go` 空批次回滚本次新建视图。 —— 证据：`internal/app/shell/pluginops/collab/host.go#L379 DiscardNewSessionView`、`§8.3#TestCollabSubsessionLifecycleCompensationAndWakeU09`
- [x] B008 `pluginops/collab/host.go` 投递失败先恢复批次再回滚。 —— 证据：`internal/app/shell/pluginops/collab/host.go#L396 DiscardNewSessionView`、`§8.3#TestCollabSubsessionLifecycleCompensationAndWakeU09`
- [x] B009 `pluginops/capabilities/steward.go` 代管拒绝保持失败语义。 —— 证据：`internal/app/shell/pluginops/capabilities/steward.go#L277 DiscardNewSessionView`、`§8.3#TestStewardPostMessageValidationRejectionAndViewLifecycleU10`
- [x] B010 `pluginops/ssh/native_deps.go` 摘要冲突时核实现存记录。 —— 证据：`internal/app/shell/pluginops/ssh/native_deps.go#L269 DiscardNewSessionView`、`§8.3#TestSSHAssistantStoreFailureDisposedReuseAndSendRejectU10`
- [x] B011 复核加载失败、正式删除和已启动子会话的独立生命周期。 —— 证据：`internal/app/shell/sessionctl/session_nav.go#L328`、`session_remove.go#L34`、`pluginops/collab/host.go#L419 均保留 DetachSessionView`
- [x] B012 `turnhost/collab_child_panes.go` 的 `CollabVerifyChildOwnership` 先确认视图可用（非 `PendingDeletes`）再插入摘要，避免校验失败时残留已写入摘要。 —— 证据：`internal/app/shell/turnhost/collab_child_panes.go#L146-150 先 EnsureSessionView 后 InsertSessionSummary`、`collab_child_panes_test.go`、`§8.3#TestCollabVerifyChildOwnershipU09`

### 7.6 业务行为与集成证据

- [x] A001 窗格目标、Markdown 图片策略和双窗格回调隔离通过。 —— 证据：`§8.3#TestAttachmentsPerSessionDraftAndInputHistory + TestDualPaneSameFrameMarkdownChoicesAndCallbacksIsolation + TestReplyVsDocumentRemoteImagePolicyAndSafeHTTPSFetch PASS`
- [x] A002 模型切换、权限、审批卡和运行指示交接通过。 —— 证据：`§8.3#TestModelMenuTriggerReclickTogglesClosedAndSplitPanes + TestPlanApprovalCardAndPermissionMenuReactiveLifecycle PASS`
- [x] A003 SSH 标题只生成一次，普通对话页下未读与空 `pageID` 守卫、通知顺序、点击、取消和热停用通过。 —— 证据：`§8.3#TestHostPendingApprovalsFormattingAndTruncation + TestCatalogNotificationsWorktreeWarningAndStartPane PASS`
- [x] A004 卡片和面板共用预览构造，浏览器会话池、媒体、标签刷新与检视回收通过。 —— 证据：`§8.3#TestOnPageTitleUpdatedPanelControllerAndCloseIdempotency + TestBrowserPanelDepsPoolPriorityDynamicRereadAndMuteGuard + TestWebInspectPollerExitsOnTabCloseAndInstanceStop + TestBrowserDraftAdoptContextSnapshotAndPoliteReveal PASS`
- [x] A005 命令共用面板与页面载荷，原目标、执行者、权限及失败路径通过。 —— 证据：`§8.3#TestCommandsApplyDataOpenPageAndMapEngine + TestCommandsAutoSubmitOriginGuard_A014 + TestCrossPluginPageAndPanelHijackRejected PASS`
- [x] A006 搜索四种操作、保词 Esc、键盘与空闲停帧通过。 —— 证据：`§8.3#TestExpandingSearchMorphKeyboardPanelAndZeroFPS PASS`
- [x] A007 两种流协议的内容、用量、重试和取消回归通过。 —— 证据：`§8.3#TestOpenAIChatStreamTextThinkingToolsAndUsage + TestOpenAIResponsesStreamAndToolCalls + TestDualTrackRetryInfiniteHotReloadMidStreamResetAndIdleTimeout + TestFinalizeOpenAIReplyAndRequestBuildCancelParity PASS`
- [x] A008 终态通知、续发优先级与后台任务交接通过。 —— 证据：`§8.3#TestFinishReplyNotifiesSidebarDomainAndClearsRunningWithBgJob + TestSideChatFinishDoesNotToastOrHijackMainStage + TestUndoWindowQueueSendNowAppendPumpAndRetryOrder PASS`
- [x] A009 插件回滚清空 `PluginSurfaces` 媒体回调与 `ExternalEngines`，重复装配、旧句柄不误清重绑实例与单路会话写入通过。 —— 证据：`§8.3#TestCompositionRootDoubleWireAndCloseIdempotent + TestCompositionRootMidInitFailureLIFORollback + TestPluginSessionWriteSyncsDesktop + TestShellCompositionBoundary PASS`
- [x] A010 终端附着失败、换代、重入释放及中继恢复通过。 —— 证据：`§8.3#TestBuildTerminalStaleAttachAfterHideReshowDoesNotOverwriteNewConn + TestBuildTerminalOnDetachAndErrorRendering + TestBuildTerminalReshowAndBindRejectionCleanup + TestTerminalRelayReattachZeroByteLossAndReleaseCleanup + TestTerminalRelayBlockedWriteInterruptedByStopCloseAndReborrow PASS`
- [x] A011 临时库外键、级联行、KV 和视图状态一致。 —— 证据：`§8.3#TestBuiltinViewRoundTrip/W01_SQLiteV6Cascade PASS（SchemaVersion=6, 6 子表 ON DELETE CASCADE 清零, PRAGMA foreign_key_check=0）`

### 7.7 门禁与最终验收

- [x] G001 类型错误由 Go 拒绝，真实挂载、导入、漏接线和越权反例仍能失败。 —— 证据：`§8.3#TestViewContractFieldsAndZeroPluginAPIImport + TestNativeViewCallSubscribeGestureAndHostEvents + TestAdapterRoutesBuiltinNativeSlotsExclusivelyWithoutDualProducer + TestAssertAllHostFieldsWiredRejectsNilAndTypedNilInterface PASS`
- [x] G002 650 行边界及 R、U、B 规则前后对照通过。合规样例在旧基线文件存在时通过，历史额度和环境变量无法抵消违规。 —— 证据见 §8.3 行数检查与隔离夹具。
- [x] G003 共享构建实现验证缓存权限、并发发布、失败回收及退出码。 —— 证据见 `scripts/ci/lib/test_code_readability.py` 与 §8.3 四套 AST 自测。
- [x] G004 快速与全量入口均识别共享脚本改动，四组 AST 自测通过。 —— 证据见 `scripts/ci/check-fast.sh`、`scripts/ci/check.sh` 的变更检测分支与 §8.3 四套 AST 自测。
- [x] G005 同步现行规则、执行指引、`ARCHITECTURE.md`、`.github/workflows/ci.yml` 与 `Makefile` 帮助，确认历史 ADR 原样保留并检查失效链接。 —— 证据：`AGENTS.md`、`ARCHITECTURE.md`、`spec/{safety,index,tech/{code-readability,ui-design-system,backend-storage}}.md`、`docs/features/{ui-ux-design-system,backend-data-and-pure-mygo10-architecture,ui-architecture-evolution}.md`、`Makefile`、`.github/workflows/ci.yml#同步完成, docs/adr/ 0 改动, 旧链接/脱敏 0 违规`
- [x] G006 `make check-fast` 通过，定向补齐第 6.1 节中未覆盖的包和用例。 —— 证据：`§8.3#GOWORK=off make check-fast EXIT=0; §6.1 全部 44/44 + 3 新增用例实测 PASS`
- [ ] G007 `PLUME_RACE_INCLUDE_SHELL=1 make race-changed` 与定向三次竞态验证通过。 —— 未勾选（按 §6.2 诚实口径）：`4/4 定向 -race -count=3 PASS（0 DATA RACE）`；`PLUME_RACE_INCLUDE_SHELL=1 make race-changed` 53 包 **0 DATA RACE**（52/53 PASS），但 `./internal/app/shell` 2 项 120FPS 帧预算用例（`TestPlan10ScenarioEThousandSubtasksPartialRefreshAnd120FPS` P95=9.66ms、`TestPlan13All14PlusExternal120FPSFrameBudget` P95=9.55ms）在 Go `-race` 仪器化下超 8.33ms 致命令退出 2（正常非 `-race` 构建在 `make test-shell`/`make check` 全绿，单跑 P95 分别 1.45ms / 0.52ms），详见 `§8.4`
- [x] G008 `make test-shell` 通过，核对第 6.1 节中 Shell 根包用例均有记录。 —— 证据：`§8.3#GOWORK=off make test-shell EXIT=0（550 tests, 3 shards; 覆盖 §6.1 全部 shell 根包用例）`
- [x] G009 `make check-sdk` 通过。 —— 证据：`§8.3#GOWORK=off make check-sdk EXIT=0`
- [x] G010 三平台导入检查与自测通过（含 `state` 根包 Tier A 双向紧致复核）。 —— 证据：`§8.3#check-imports.sh EXIT=0（231 双模块包 3 平台并集, state Tier A 0 过期边）+ test_imports.py 20/20 PASS`
- [x] G011 内置视图检查与自测通过，14 份清单与 27 项登记一致。 —— 证据：`§8.3#check_builtin_views.py EXIT=0（2090 生产文件, 14 清单, 27 绑定）+ --self-test 33/33 PASS`
- [x] G012 隐藏主副窗，内置视图 27/27、交互矩阵 5/5，单列 `T07-M` 实测状态。 —— 证据：`§8.5#<e2e-out>/report.json#hidden=true, views 27/27（非 Web 页 WebView=0）, matrix 5/5（draft_isolated=true, draft_restored=true）PASS; 单列 T07-M=PENDING_MANUAL_SIGN_OFF（待人工前台输入法签收）`
- [x] G013 浏览器 6/6，审计证明跨源拒绝和批准结果正确。 —— 证据：`§8.5#<e2e-out>/report.json & server_audit.json#browser 6/6 PASS, 拒后 /restricted=0, 批后 ≥1, /forbidden=0, final_webview_count=0`
- [x] G014 预览 3/3，目标记录增量和 WebView 回收符合预期。 —— 证据：`§8.5#<e2e-out>/report.json#preview 3/3 PASS, target_user_delta=1, other_user_delta=0, native_page_webview_count=0`
- [x] G015 核对报告、审计日志和 PNG 证据，附脱敏索引。 —— 证据：`§8.5#report.json/summary.md/server_audit.json 核验通过, 77/77 PNG 完整解码 OK + 交接画面抽查正常（脱敏索引见 §8.5）`
- [x] G016 独立复核最终差异与实际减少的维护点，`git diff --check` 通过，`make merge-parity` 逐行核对清单内测试改动无削弱防回归断言，保留本文和证据。 —— 证据：`§8.2–§8.3#make check EXIT=0, git diff --check EXIT=0, make merge-parity EXIT=0（41 份测试文件 13+13+15 逐行核对 0 削弱断言）`

---

## 8. 核销证据与脱敏索引

本节汇总四批治理完成后的只读差异盘点、最终整合验收与隐藏原生窗口 E2E 脱敏证据（对应第 7 节 **242 项 `[x]` 已核销** + **1 项 `[ ]` 诚实保留未勾选**，合计 **243 项**）。所有路径均已脱敏为仓库相对路径或逻辑占位符（`<e2e-out>`），零本机绝对路径与敏感信息。

### 8.1 基线与并行在途改动保护结论

- **基准 HEAD**：`2ba37ef4aafc76139fc1218c7d9e8f7141bed8e1`（`2ba37ef4`）。
- **Phase 0 并行在途改动（53 项）完好性**：改前基线记录的 50 项已追踪改动（`49 M` + `1 D`）与 3 项未追踪文件（`Plume主壳职责收敛与宿主拆分技术实施方案.md`、`Plume架构简洁性与代码可读性治理技术实施方案.md`、`internal/ui/engines/pluginsurface/render_select.go`）**53/53 全部保留、零丢失/零回滚**：
  - **41 项纯并行追踪文件**：四批全程零触碰；
  - **2 项 D001 既有 `[gofmt]` 失败修复文件**：`internal/app/shell/wire.go`、`internal/app/sidebar/projects/entry.go` 仅对齐 `gofmt`，原有并行逻辑未动；
  - **7 项并行 + 治理叠加重叠文件**：`internal/app/shell/sessionctl/session_draft.go`（保留并行 `DiscardDraft`）、`internal/app/shell/turnhost/plan_mode.go`（保留并行 `ExecuteSlashPlanFor` 收紧）、`scripts/ci/check-app-concurrency.sh`、`scripts/ci/lib/app_concurrency_ast.go.tmpl`、`scripts/ci/lib/test_app_concurrency.py`、`spec/tech/app-concurrency.md`、`spec/index.md`，已核对并行改动和本次门禁的职责边界；
  - **外部并行伴随单行**：`docs/features/ui-architecture-todo.md` 存在 `+1/-1`（L121 补注 `composer_async_regression_test.go` 替代用例），非本轮 G005 改动，已原样保留。

### 8.2 四批治理改动规模、零改动核验与 650 行上限

- **工作区总计**：`git status -s` 共 **219 项**（`215` 项已追踪改动：`210 M` + `5 D`，`+2757/-4941`，净 `-2184` 行；`4` 项未追踪文件）；全仓 `git diff --check` **EXIT=0**。
- **四批治理实施时的改动范围**共 172 文件（165 净增 + 7 重叠）。以下分批统计记录各批完成时的差异。共享构建入口 `scripts/ci/lib/run_ast_checker.sh` 当前权限为 `0755`。
  - **Batch 1（98 净增 + `session_draft.go`）**：`+57/-1507`（净 `-1450`），清零 R001–R162（162 项失效声明，其中 9 项由 Phase 0 并行先移除；153 项全仓代码 0 命中，9 项仅其他独立包私有同名符号）与 C012–C018 占位，并清理对应级联死代码/注释。
  - **Batch 2（22 文件）**：`+737/-389`，清零 M001–M009（9/9 全仓代码 0 命中）并收拢 C001–C008 重复逻辑，同步补充单测覆盖。
  - **Batch 3（15 净增 + 4 重叠）**：`+480/-93`，落地 `(*App).DiscardNewSessionView` 与 B001–B012 全链路原子性改造、C009–C010 逆序清理/终端挂载收拢，同步更新并发规范与 AST 自测。
  - **Batch 4（30 净增 + 2 重叠）**：`+467/-1719` + `run_ast_checker.sh`，物理删除 F001–F004 四份退役基线，完成 F005–F010 零豁免严格检查/共享构建器/三套 AST 自测迁移、C011 清理与 G005 文档/规范同步（`docs/adr/` 0 改动）。
- **零改动与硬上限核实**：
  - **F011（SQLite DDL/Schema/外键）**：`internal/infra/storage/sqlitedb`、`internal/core/session` 及全仓存储路径 diff 为空；全仓 `*.go` diff 关键词扫描无任何 SQLite DDL/外键/版本改动（唯一 `SchemaVersion` 命中为 `pluginsurface/atomic_render_test.go` 的 `uischema.SchemaVersion`）。
  - **F012（双模块依赖与产品配置）**：`go.mod`、`go.sum`、`pkg/go.mod`、`mygo.json` 差异与状态均为空。
  - **650 行硬上限**：全仓 **2078** 份手写生产 `.go`（含本轮修改/新增的 **147** 份生产 `.go`）**0 份超限**（全仓最高 650 行 `internal/app/chat/transcript/chat_transcript.go`，本轮改动最高 646 行 `internal/app/shell/pluginui/manager.go`）。

### 8.3 §6.1–6.2 关键命令实测与 `merge-parity` 逐行审计

本次门禁调整已复测行数检查、隔离夹具、`make check-fast`、四套 AST 自测及 `git diff --check`。其余命令列出四批实施时的验收记录。

| 验收项 | 执行命令（均带 `GOWORK=off`） | 退出码 | 实测结果摘要 |
| :--- | :--- | ---: | :--- |
| D003 改前与改后对照 | `PLUME_CHECK_ROOT=<fixture>` 下运行行数、可读性、UI 和后端检查 | 预期 `0` / `1` | 四份基线删除前均为 0 有效条目。实施时 8/8 与原严格模式一致，R1–R5、U1–U7、B1–B7 的文件、行号和规则一致 |
| 行数检查 | `bash scripts/ci/check-file-size.sh` | 预期 `0` / `1` | 隔离场景 10/10 符合预期。650 行通过，651 行失败。空目录、仅测试文件、测试与生成文件并存、额外包含排除目录、根路径缺失、根路径指向文件、Go 文件读取失败、部分目录无权访问均退出 1 |
| 隔离夹具 | `PLUME_CHECK_ROOT=<fixture>` 下运行行数与四套 AST 检查 | 预期 `0` / `1` / `2` | 原路径出现空文件或匹配历史额度的文件时，合规样例均通过。超限、R4、U1、B2、并发违规均按原规则失败，注入历史环境变量后报错一致。三个入口的两个旧 CLI 选项均退出 2 |
| 日常快检与共享脚本联动 | `make check-fast` | `0` | `run_ast_checker.sh` 改动自动同时触发全部 4 套 AST `--self-test` 全绿 + 全静态门禁 + `mygo vet` + `i18n` + 改动包单测 + `TestRegressionSmoke` 全 PASS |
| 四套 AST 自测 | `make check-fast` 触发四个入口各自的 `--self-test` | `0` | 并发 209、可读性 35、UI 34、后端 40，共 **318 项**全部通过。并发检查覆盖 8 条硬规则、175 个独立反例与 10 个共享字段提醒用例。共享构建器覆盖 0700 权限、属主、软链回退、并发冷启动和失败清理 |
| 内置原生视图与自测 | `python3 scripts/ci/check_builtin_views.py [--self-test]` | `0` | 自测 33/33 PASS；主检 2090 生产文件、13 视图包/142 文件、14 清单、27 绑定全一致 |
| 三平台导入门禁与自测 | `bash scripts/ci/check-imports.sh` & `python3 scripts/ci/lib/test_imports.py` | `0` | 231 双模块生产包（Tier A 66 + Tier B 165，3 平台并集）全部合规且 Tier A 0 过期边；自测 20/20 PASS |
| SDK 契约子模块校验 | `make check-sdk` | `0` | `pkg/` 零第三方子模块门禁与单测全 PASS |
| Markdown 与 Shell 分片全测 | `go test -trimpath=false -count=1 -v ./internal/app/chat/markdown` & `make test-shell` | `0` | `chat/markdown` 19 顶层 + 4 子用例 PASS；`make test-shell` 550 用例（3 shards）全 PASS |
| §6.1 全量行为回归 | 各包 `go test -trimpath=false -count=1 -v -run ...` | `0` | §6.1 全部 **44/44** 用例（含 `TestBuiltinViewRoundTrip/W01_SQLiteV6Cascade` 6 子表级联与 `PRAGMA foreign_key_check=0`）+ 3 项新增边界用例均实测 `=== RUN` + `PASS` |
| 定向 4 组竞态复测 | 4 组 `go test -trimpath=false -race -count=3 -v`（`turnctl`/`pluginops/ssh`/`pluginui`/`shell`） | `0` | 4/4 组全部 PASS，**0 DATA RACE** |
| 改动包含壳层竞态（G007） | `PLUME_RACE_INCLUDE_SHELL=1 make race-changed` | `2` | 覆盖 53 包 **0 DATA RACE**（52/53 PASS）；仅 `./internal/app/shell` 2 项既有 120FPS 帧预算用例在 `-race` 仪器化下超 8.33ms，诚实保留 G007 未勾选（见 §8.4） |
| 全量合并前检查 | `make check` & `git diff --check` | `0` | 双模块全量门禁、无头测试与 Windows 交叉编译全 PASS；空白/冲突标记 0 错误 |
| Merge Parity 审计 | `make merge-parity` | `0` | 41 份 `WARN [测试断言保护]` 文件分类核实：13 份属 `origin/main..HEAD` 已提交历史、13 份属 Phase 0 并行在途、15 份属本轮四批授权清单（逐行核对均为清单内占位删除、旧签名迁移、已删字段断言替换或新增测试，**零削弱既有防回归断言**） |

行数检查的空扫描回归用例，在仓库根目录运行。

```bash
(
    set -eu
    fixture=$(mktemp -d)
    trap 'rm -rf "$fixture"' EXIT
    export PLUME_CHECK_ROOT="$fixture"
    rc=0
    bash scripts/ci/check-file-size.sh 2>"$fixture/error.log" || rc=$?
    test "$rc" -eq 1
    grep -Fq '未发现手写生产 Go 文件' "$fixture/error.log"
    printf 'package example\n' > "$fixture/example.go"
    bash scripts/ci/check-file-size.sh
)
```

### 8.4 未勾选与人工签收项诚实说明（G007 与 `T07-M`）

1. **G007 保持 `- [ ]`（按 §6.2 诚实口径不放宽帧预算）**：
   - 定向 4 组 `-race -count=3`（`turnctl` / `pluginops/ssh` / `pluginui` / `shell`）4/4 全 PASS，`PLUME_RACE_INCLUDE_SHELL=1 make race-changed` 覆盖 53 包全仓 **`WARNING: DATA RACE` = 0**（52/53 包 PASS）。
   - 唯一导致 `make race-changed` 返回 `EXIT=2` 的是 `./internal/app/shell` 下 2 项既有 120FPS 帧预算用例在 Go `-race` 仪器化开销下的耗时超 `8.33ms` 上限：
     - `TestPlan10ScenarioEThousandSubtasksPartialRefreshAnd120FPS`：`-race` 下 `p50=4.79ms p95=9.66ms max=22.15ms`（非 `-race` 在 `make test-shell`/`make check` 全 PASS，单跑 `p50=0.28ms p95=1.45ms max=1.95ms`）；
     - `TestPlan13All14PlusExternal120FPSFrameBudget`：`-race` 下 `P50=5.45ms P95=9.55ms Max=11.17ms`（非 `-race` 在 `make test-shell`/`make check` 全 PASS，单跑 `P50=0.17ms P95=0.52ms Max=1.33ms`）。
   - 遵循 §6.2「保留原帧预算，竞态构建下的预算失败仍记失败」，不修改预算阈值、不勾选 G007，将此事实交由后续收尾或人工合入评审拍板。
2. **`T07-M` 保持 `PENDING_MANUAL_SIGN_OFF`（G012 已标注）**：
   - `PLUME_E2E_HIDDEN=1` 隐身无焦点窗口无法触发 macOS 前台系统输入法候选窗；按 §6.3 约定保留 `T07-M=PENDING_MANUAL_SIGN_OFF`，待人工在前台地址栏、设置表单、侧聊与主对话输入框完成真实 IME 候选窗实测签收。

### 8.5 隐藏原生窗口与真实 WebView E2E 脱敏证据索引（§6.3，G012–G015）

- **命令与退出码**：`GOWORK=off PLUME_E2E_HIDDEN=1 python3 scripts/e2e/builtin_views.py --suite all --out "<e2e-out>"` → **`EXIT=0`**（`[PASS] suite=all frames=77`）。
- **脱敏产物清单**：`<e2e-out>/report.json`、`<e2e-out>/summary.md`、`<e2e-out>/server_audit.json` 及 77 张验证 PNG。
- **套件与审计关键结论**：
  - **总状态与隐身**：`status="PASS"`、`hidden=true`（主副窗全程不可见，`popout_stayed_hidden=true`、`popout_opened_hidden=true`）。
  - **Views（27/27 PASS）**：V01–V25（含 V13b、V15b）正负例全通过，所有非 Web 页面 `non_web_webview_zero=true`。
  - **Matrix（5/5 PASS）**：`theme_light_dark`（`light_luma=241.99` / `dark_luma=38.04` / `inverted=true`）、`layout_compact_wide`（`negative_bounds_count=0` / `layout_shifted=true`）、`reduced_motion`（`toggled_on_and_restored_off=true`）、`locale_zh_en`（`en_rail_labels_zero_cjk=true`）、`keyboard_and_preedit_t07`（`draft_isolated=true` / `draft_restored=true` / `esc_closed_settings=true` / `go_preedit_unit_tests_passed=true`）；`T07-M` 状态为 **`PENDING_MANUAL_SIGN_OFF`**。
  - **Browser（6/6 PASS）**：`load_origin_a`、`nav_tabs_tools`、`popup_window_open_writeback`（`popup_login_hits=1` / `popup_done_hits=1` / `writeback_hits=1`）、`cross_origin_deny`、`cross_origin_allow`、`popout_and_cleanup` 全通过；`server_audit.json` 与 `report.json` 证实拒后 `/restricted` 命中 `0` 次、批准后命中 `≥ 1` 次（步骤内 1 次，全审计 3 次）、其他来源 `/forbidden` 命中 `0` 次、归还后 `final_webview_count=0`。
  - **Preview（3/3 PASS）**：`card_to_panel`（`card_marked_moved=true` / `plume_tweak_registered=true`）、`tweak_reset_send`（`target_user_delta=1` / `other_user_delta=0` / `send_persisted_in_chat_db=true`）、`return_and_zero_webview`（`returned_to_chat=true` / `native_page_webview_count=0`）全通过。
  - **目视抽查**：已核验 `<e2e-out>/072_t08_browser_popout.png`、`<e2e-out>/074_t09_handoff.png`、`<e2e-out>/076_t09_preview_popout.png`，交接画面、副窗栏位与焦点态均正常。

#### 全部 77 张 PNG 脱敏完整性索引（77/77 通过魔数、IHDR、CRC-32 与 zlib IDAT 完整解码）

| 相对文件名（`<e2e-out>/`） | 尺寸 | 字节数 | SHA-256 前 16 位 | 解码校验 |
| :--- | :---: | ---: | :--- | :---: |
| `001_000_boot_initial.png` | `2480x1520` | 232590 | `41bd92678dcb9ae7` | `OK` |
| `002_v01_pos.png` | `2480x1520` | 353528 | `be331f74ccb8e0d3` | `OK` |
| `003_v01_neg.png` | `2480x1520` | 248053 | `90698369246f5d98` | `OK` |
| `004_v02_pos.png` | `2480x1520` | 357896 | `19045b999b1057f5` | `OK` |
| `005_v02_neg.png` | `2480x1520` | 247995 | `f1627a85e083509c` | `OK` |
| `006_v03_pos.png` | `2480x1520` | 306981 | `9f89a23169410732` | `OK` |
| `007_v03_neg.png` | `2480x1520` | 249317 | `c2df6644dac72384` | `OK` |
| `008_v04_pos.png` | `2480x1520` | 359568 | `1f03bf40a2e32c3b` | `OK` |
| `009_v04_neg.png` | `2480x1520` | 360376 | `19e19ae557ab7f3b` | `OK` |
| `010_v05_pos.png` | `2480x1520` | 313834 | `8ee0309571f1ed55` | `OK` |
| `011_v05_neg.png` | `2480x1520` | 313774 | `b1570ad05f8c2c31` | `OK` |
| `012_v06_pos.png` | `2480x1520` | 297545 | `8d81477e99a203d6` | `OK` |
| `013_v06_neg.png` | `2480x1520` | 261961 | `c5d578e71077e86f` | `OK` |
| `014_v07_pos.png` | `2480x1520` | 312932 | `248e3e1aae7b37ac` | `OK` |
| `015_v07_neg.png` | `2480x1520` | 332808 | `bdd4c7c7acf3d8ad` | `OK` |
| `016_v08_pos.png` | `2480x1520` | 261023 | `9b06ff0d56d07446` | `OK` |
| `017_v08_neg.png` | `2480x1520` | 275244 | `45e8e3f60666e9d2` | `OK` |
| `018_v09_pos.png` | `2480x1520` | 334286 | `6ddf6580fc007d15` | `OK` |
| `019_v09_neg.png` | `2480x1520` | 313211 | `4ca327800e8d4288` | `OK` |
| `020_v10_pos.png` | `2480x1520` | 313039 | `120c98365fddebbd` | `OK` |
| `021_v10_neg.png` | `2480x1520` | 312898 | `792635557829d473` | `OK` |
| `022_v11_pos.png` | `2480x1520` | 476508 | `92dee789989993be` | `OK` |
| `023_v11_neg.png` | `2480x1520` | 569426 | `da50f5c0a483a3eb` | `OK` |
| `024_v12_pos.png` | `2480x1520` | 352996 | `f0462a6e5978340c` | `OK` |
| `025_v12_neg.png` | `2480x1520` | 312926 | `613b0cf6b0ab831e` | `OK` |
| `026_v13_pos.png` | `2480x1520` | 313032 | `7b0983cb2670f1d4` | `OK` |
| `027_v13_neg.png` | `2480x1520` | 312895 | `6fe790038eabc0c3` | `OK` |
| `028_v13b_pos.png` | `2480x1520` | 296041 | `ae01d4f126f5a26e` | `OK` |
| `029_v13b_neg.png` | `2480x1520` | 275260 | `4bff29912a5795e3` | `OK` |
| `030_v14_pos.png` | `2480x1520` | 348921 | `24b24a97192f8abb` | `OK` |
| `031_v14_neg.png` | `2480x1520` | 276050 | `4cd4dd0626769ef6` | `OK` |
| `032_v15b_pos.png` | `2480x1520` | 157073 | `6174c7e9b6e178d4` | `OK` |
| `033_v15b_neg.png` | `2480x1520` | 157155 | `52067341b3c27f91` | `OK` |
| `034_v15_pos.png` | `2480x1520` | 158324 | `be46850901443035` | `OK` |
| `035_v15_neg.png` | `2480x1520` | 275729 | `7fcf8c94be18b3f1` | `OK` |
| `036_v16_pos.png` | `2480x1520` | 284626 | `8da1a52441c09d62` | `OK` |
| `037_v16_neg.png` | `2480x1520` | 276050 | `4cd4dd0626769ef6` | `OK` |
| `038_v17_pos.png` | `2480x1520` | 215173 | `b431f06e113b7da5` | `OK` |
| `039_v17_neg.png` | `2480x1520` | 275567 | `7df813370b76cba3` | `OK` |
| `040_v18_pos.png` | `2480x1520` | 314138 | `8e1f1e005b9b62c6` | `OK` |
| `041_v18_neg.png` | `2480x1520` | 313846 | `e462d8e372562835` | `OK` |
| `042_v20_pos.png` | `2480x1520` | 222396 | `a59279b4839f8a8e` | `OK` |
| `043_v20_neg.png` | `2480x1520` | 222396 | `a59279b4839f8a8e` | `OK` |
| `044_v19_pos.png` | `2480x1520` | 239754 | `39ac9b5415a6ac3e` | `OK` |
| `045_v19_neg.png` | `2480x1520` | 307633 | `2394e922f0c3f5dd` | `OK` |
| `046_v21_pos.png` | `2480x1520` | 307540 | `ba067abb966f29ce` | `OK` |
| `047_v21_neg.png` | `2480x1520` | 307457 | `676262a18fcbaee8` | `OK` |
| `048_v22_pos.png` | `2480x1520` | 375482 | `9738fd5c58e8d647` | `OK` |
| `049_v22_neg.png` | `2480x1520` | 294339 | `3bb41a9260d576e3` | `OK` |
| `050_v23_pos.png` | `2480x1520` | 299823 | `91cc3fb7772cccb4` | `OK` |
| `051_v23_neg.png` | `2480x1520` | 335157 | `232318a64859d808` | `OK` |
| `052_v24_pos.png` | `2480x1520` | 382934 | `98eabbd82bceed10` | `OK` |
| `053_v24_neg.png` | `2480x1520` | 335182 | `3753403fbe329481` | `OK` |
| `054_v25_pos.png` | `2480x1520` | 357866 | `72628c614f58d320` | `OK` |
| `055_v25_neg.png` | `2480x1520` | 335182 | `3753403fbe329481` | `OK` |
| `056_matrix_theme_light.png` | `2480x1520` | 342139 | `57727efb4cef2c71` | `OK` |
| `057_matrix_theme_dark.png` | `2480x1520` | 320873 | `4262410bad7b76fa` | `OK` |
| `058_matrix_theme_done.png` | `2480x1520` | 342046 | `6720f0d548da8106` | `OK` |
| `059_matrix_layout_wide.png` | `2480x1520` | 346621 | `13ced9fff18603ca` | `OK` |
| `060_matrix_layout_compact_split.png` | `2480x1520` | 346362 | `bbadb764ae7726ad` | `OK` |
| `061_matrix_layout_done.png` | `2480x1520` | 315475 | `edea39b7fe4bfc87` | `OK` |
| `062_matrix_reduced_motion.png` | `2480x1520` | 315130 | `e9752e17676f0dfa` | `OK` |
| `063_matrix_locale_zh.png` | `2480x1520` | 384455 | `79c118771a7e0f9f` | `OK` |
| `064_matrix_locale_en.png` | `2480x1520` | 335361 | `23ba52d1044b6cff` | `OK` |
| `065_matrix_locale_done.png` | `2480x1520` | 315830 | `204d7cfbd055d425` | `OK` |
| `066_matrix_kbd_preedit.png` | `2480x1520` | 336645 | `61e262a3daac1840` | `OK` |
| `067_t08_origin_a.png` | `2480x1520` | 297200 | `8d893703725f299c` | `OK` |
| `068_t08_tools.png` | `2480x1520` | 298524 | `29cfcf9335718994` | `OK` |
| `069_t08_popup_writeback.png` | `2480x1520` | 306363 | `97382f2803186c2b` | `OK` |
| `070_t08_deny_b.png` | `2480x1520` | 302672 | `e6dddc5d80d3ac85` | `OK` |
| `071_t08_allow_b.png` | `2480x1520` | 308696 | `47265059a366b5d8` | `OK` |
| `072_t08_browser_popout.png` | `1440x1120` | 64098 | `241e977eaaeab268` | `OK` |
| `073_t08_cleanup.png` | `2480x1520` | 295020 | `f8ab9f2bead8c52d` | `OK` |
| `074_t09_handoff.png` | `2480x1520` | 373180 | `187718af2af7b122` | `OK` |
| `075_t09_tweaks.png` | `2480x1520` | 417742 | `0eab0f5a205d3661` | `OK` |
| `076_t09_preview_popout.png` | `1440x1120` | 92304 | `92194ac1c989af82` | `OK` |
| `077_t09_zero_wv.png` | `2480x1520` | 304870 | `a3192e8eeb0a8167` | `OK` |
