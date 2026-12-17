# Plume 前后端架构演进 TODO

本清单配套 [架构评审与演进方案](ui-architecture-evolution.md)，按同一组字母对应方案章节。需求来自本次 UI/UX 框架评审，涵盖低耦合、高内聚、长期维护、设计模式、目录、过度封装及用户可见体验。这里记录每个改动的退出条件，日常协作仍按项目约定在云舟跟踪。

**2026-12-12 验收进度**　5 个阶段，26 项实现完成，26 项通过本次工程验证。人工验收 0/26。工程结果来自下方的阶段回归、整体验证及 macOS 指定入口实测。

## 开工顺序

- [x] 从 `main@df8a437d` 核对 L2 组件、L3 状态和装配代码、测试及实际交互，形成方案与 TODO 初稿。
- [x] 2026-12-12 执行 `git pull --ff-only origin main`，本地 `main`、`origin/main`、`FETCH_HEAD` 和 `git ls-remote` 实读均为 `df8a437d`。当时仅有两份新增文档，已跟踪文件与远端一致。
- [x] 按 `df8a437d` 复审源码位置、复现边界、依赖方向和目录容量。补充 `sessionctl → sessionops` 的依赖限制及回退条件，区分等值比较与仅订阅信号的代码。
- [x] 复审后核对 9 组、22 项和 12 个相对链接，完成脱敏检查。启动 A1，先验证旧版失败。

后续需求将范围扩展到前后端整体框架，每阶段均要复审和回归。原有 22 项保留，增加 4 项会话领域与持久化改造。复审发现的同源问题随原编号登记，避免维护第二份清单。

## 分阶段执行计划

1. **会话领域与 SQLite**。J1、C1、J2、J4。先固定关系语义和事务回滚行为，检查历史数据库、分叉、崩溃恢复、导出、删除与通知。
2. **跨窗口输入**。B1 至 B3。检查快照唯一写入点、窗口同步、异步附件、媒体回收和撤回保护。
3. **执行配置和界面边界**。J3、C2 至 C4、D1、E1、H1。核对模型解析、入队、重发、写入失败和装配方向。
4. **响应式更新与模态**。A2、A3、G1、G2。按生产入口验证合批通知和窗口所有权。
5. **组件与体验**。F1 至 F3、H2、I1 至 I3。按实际依赖删除转发、缩小上下文，回归多语、输入、颜色与布局。

每阶段先检查调用方及现有测试，改动后复审差异、跑定向回归和对应档位的工程验证，记录未覆盖项。缺陷用例要先在旧版失败。人工验收单独记录。

表中“实现”指生产入口与相应回归用例已落地，“工程”指通过对应验证并记录结果，“人工”由产品或使用者验收。`待` 为待办，三个状态分别更新。方案中的路径以 `internal/` 为根，`state`、`shell` 和各业务域简写以 `internal/app/` 为根。

## 实施清单

| 编号 | 顺序与依赖 | 改动范围和完成条件 | 实现 | 工程 | 人工 |
| --- | --- | --- | :---: | :---: | :---: |
| A1 | 首批 | `state/desktop.go`、`state/app.go`。浮层和设置桥按完整域版本比较。先保留单域对照，再验证合批碰撞、恢复关闭、首帧和无关域静默。 | 完成 | 通过 | 待 |
| A2 | A1 后 | 核对默认模型、灯箱、定时任务、工作树、审核面板和拉取请求的值比较点，覆盖方法值传参、组合键、宽度和主题单独变化。 | 完成 | 通过 | 待 |
| A3 | A1 后 | 核对主窗、独立窗、模型菜单、Cmd+K 和侧栏的桥接挂载。实测每批同步次数、关闭后订阅数和窗口间影响，再决定哪些订阅可归并。 | 完成 | 通过 | 待 |
| B1 | A1 后 | `state/session_quote.go`、`sessionctl/session_draft.go`。私有快照以 `DraftTarget` 定位会话或项目，统一复制、保存和清空，面板独立存活。 | 完成 | 通过 | 待 |
| B2 | B1 后 | `shell/builtin/splitview`、`desktop/windows`、`chat/composer`。主窗、分屏、副窗通过同一提交入口合并媒体与引文。窗格独立保留 IME、光标、历史、芯片和 pending 来源。 | 完成 | 通过 | 待 |
| B3 | B2 后 | 迁移撤回、归档删除、异步附件、媒体回收和内置插件的读写与遍历。核实所有调用方后移除重复存储，面板由 `EnsureSessionPanel` 独立维护。 | 完成 | 通过 | 待 |
| C1 | 独立小步 | 将后代会话遍历从 `chat/modelmenu/model_switch_resend.go` 归还会话关系调用方，移除 `shell/wire_domains.go` 中对应绕行。空根、环、重复和原有顺序都要测试。 | 完成 | 通过 | 待 |
| C2 | C1 后 | 从 `modelmenu` 提取模型、思考档位、外部引擎可用性策略。菜单、发送、队列和继续执行经 `state.App` 查询目标会话，壳层注入项目配置 `ProjectModelOverrideFor`。检查导入方向和脱离菜单的策略测试。 | 完成 | 通过 | 待 |
| C3 | C2 后 | 写入世代和持久化归会话协调层。保留内存即时反馈、`DBWriter` 写入顺序、失败恢复及过期结果过滤。菜单退出存储调度。 | 完成 | 通过 | 待 |
| C4 | C3 后 | 重发归 `turnctl`，复用 `turnhost/sessionops` 截断流程。覆盖无持久化、取消旧轮、附件、写失败、目标关闭、再次改选、引擎重置一次、截断后引擎移除时保留待发消息。 | 完成 | 通过 | 待 |
| D1 | 独立小步 | “无模型 → 添加供应商”改成设置域动作，由壳层接线。比对设置内入口和菜单入口的离页清理、子弹窗、关闭和焦点。 | 完成 | 通过 | 待 |
| E1 | 与 C2 错开 | 先共用搜索归一化和同名判定，再评估分组及可达行索引。保留主菜单收藏与引擎锁、共享选择器的跟随默认与孤立已选项。 | 完成 | 通过 | 待 |
| F1 | 独立小步 | `state/prefs` 颜色转换直接使用 `tokens/theme`，移除多余的表单依赖。覆盖简写、大小写、无效输入和历史偏好升级。 | 完成 | 通过 | 待 |
| F2 | F1 后按组件迁移 | 先清理按钮、浮层和滚动的无行为转发。核对调用方后删除对应别名，保留默认文案、跟底策略和编辑器挂载隔离。迁移 U7 时同步更新唯一例外与反例。 | 完成 | 通过 | 待 |
| F3 | F2 后 | 分离 `widgets.go` 内域信号、消息信号和视图组件，按真实消费者安置 `helpers.go` 的功能。提交前列出实际移除的依赖边并检查环。 | 完成 | 通过 | 待 |
| G1 | A1 后 | 让 `kit` 旧弹窗测试命中生产绑定。先迁 Cmd+K，再迁换肤与设置预热。三处共用遮罩、首绘、退出和焦点宿主，清理重复计时器并同步文档。 | 完成 | 通过 | 待 |
| G2 | A3 后 | 以重试确认为试点，合并目标会话、窗格和开关的提交。统一派生主副窗挂载条件，分别验证暗幕、导航、遮挡和 Escape 策略。 | 完成 | 通过 | 待 |
| H1 | 与 C、D 接线错开 | 将输入框宿主契约移出队列条文件，把舞台视图中的会话同步和计划接线归位。验证每个回调只注册一次，窗口关闭后无残留。 | 完成 | 通过 | 待 |
| H2 | 独立评估 | 以环境卡片 Jobs 为试点，缩窄 `ProviderContext` 的依赖。先解除运行时对渲染类型的持有，再迁移视图。保留插件顺序、窄窗悬浮、宽窗停靠与隐藏恢复。 | 完成 | 通过 | 待 |
| I1 | 按入口小批处理 | 先核对面板标题按钮和侧栏普通按钮，迁入已有原语时保住悬停、按下、焦点、禁用、提示和读屏。每批同步下调 U1 实际消除的条目。 | 完成 | 通过 | 待 |
| I2 | 独立体验修复 | 侧栏右键、更多、自定义、移动及移除动作全部接入 `locales`。复核短英文标题的实测宽度，保持固定槽位、切页动效和长标题收缩。 | 完成 | 通过 | 待 |
| I3 | 独立体验修复 | 对强调与危险底色分别确定前景，核对明暗主题、自定义色、悬停和按下。普通启用态小字目标对比度至少 4.5∶1，记录皮肤覆盖规则。 | 完成 | 通过 | 待 |
| J1 | 与 C1 同批 | 会话领域统一后代和顶层归属遍历。覆盖派生、分叉、真子会话、独立插件、缺失父级、归档和环。 | 完成 | 通过 | 待 |
| J2 | J1 后 | 合并创建、分叉、导出和五种更新的摘要投影。验证数据库上下文、投影列、原始 JSON、迁移和事务。 | 完成 | 通过 | 待 |
| J3 | C2 前 | 首轮创建同时持久化模型、档位与引擎。模拟模型、自动标题、撤回与列表重读的异步结果交错，分别验证界面投影和数据库值。 | 完成 | 通过 | 待 |
| J4 | J2 后 | 复核截断失败的原子性。注入媒体引用重建失败，断言消息、草稿、上下文和通知均与事务结果一致，重试成功。 | 完成 | 通过 | 待 |

## 验收场景与现有测试入口

| 主题 | 必验场景 | 可复用的测试 |
| --- | --- | --- |
| A | 首帧、单次、同批多个域、连续再关闭、相同值静默。浮层 `(0,0,0) → (2,1,0)`，设置按设置和浮层顺序 `(0,0) → (2,1)`。 | `TestOverlaysFineGrainedModelMenuAndCmdKZeroCrossRebuild`、`TestOverlaysFineGrainedHoverCardContextAndEnvCardZeroCrossRebuild`、`TestBatchedDomainNotificationsShowRetryDialog`。 |
| B | 空正文、纯空白、仅附件、仅引文、同数量替换、不同项目空白页、关闭再开、切换时附件晚到、失败后保留新编辑。 | `TestSessionDraftHasContentAndAppLookup`、`TestDraftIsolationBySessionAndProject`、`TestClearSessionWindowInputClearsMediaAndPushSyncsSameLengthReplacement`、`TestRollbackRevertedDraftProtectsModifiedAttachmentsAndQuotes`。 |
| C、D | 激活与非激活窗格、确认期间切会话或目录换序、快速 A→B、写入失败、外部引擎移除、无供应商时跳转。 | `TestFastModelAndThinkingSwitchPersistsFinalSelectionInOrder`、`TestSplitPaneConfirmModelSwitchResendDoesNotCorruptOtherActivePaneModelIdx`、`TestAllTruncateFromPathsResetExternalEngineSession`、`TestSharedSendAndDequeueRefuseFallbackOnRemovedExternalEngine`。 |
| E、F | 空列表、失效选择、同名不同供应商、搜索、折叠和键盘可达行。迁移原语时比对语言切换、编辑器和滚动行为。 | `TestModelPickerEntryLongListKeyboardScrollSearchAndOrphan`、`TestModelMenuEntryKeyboardScrollSearchCollapseAndFavorites`、`TestP8RootZeroRebuildPreservesFocusMenuAndScrollAcrossThemeAndLocale`。 |
| G、H | 预热、首绘较慢、退场重开、键鼠关闭、子弹窗拦截、窗口隔离、减弱动效；环境卡片任务提醒和分区隐藏。 | `TestDialogMotionOpenSmoothStartAndHeavyFirstFrameNoPrematureCutoff`、`TestCmdKOverlayMatchesLegacyPlumeMotionAndFocusReturn`、`TestPopoutSameSessionDualWindowViewportAndEnvCardIsolation`、`TestRegistryJobsAttentionExcludesDevServerAndIncludesMonitor`。 |
| I | 真实入口切换 `zh-Hans` 和 `en`，主栏及窄窗抽屉，键盘与指针，明暗主题和自定义色。核对实际显示文本和可访问名称。 | `TestPanelTabCloseButtonHoverBackgroundAndTooltip`、`TestPanelMaximizeButtonHoverTriggersIconAnimationAndTooltip`、`TestSidebarEnglishOverflowMenusAndCompactDrawer`、`TestFilledButtonRenderedTextAndInteractionContrast`。 |
| J | 真父级与派生来源、原始摘要和上下文、媒体引用失败、模型与标题双向交错、关闭后的订阅者。 | `TestTruncateRollsBackOnMediaFailureAndCanRetry`、`TestNewSessionPersistsEngineWithFirstModel`、`TestLateAutoTitlePreservesNewerSessionFields`、`TestStoreLifecycleHooksCancelAndRelease`。 |

## 工程验证记录

评审基线已执行 `GOWORK=off make check-fast`、`GOWORK=off go test -trimpath=false -count=1 ./internal/ui/...`（33 包，751 项），以及选定的应用层和主壳测试。后台桌面实例使用 `scripts/e2e/bg_driver.py`、独立空数据目录与 `MYGO_LOCALE=en` 复核侧栏。临时组合通知探针暴露 A1，原有测试通过和新反例失败可以同时成立。

### A1 公共桥合批通知

回归用例在 [主壳浮层测试](../../internal/app/shell/overlays_fine_grained_signal_test.go) 中，通过 `ui.Context.Post` 把多次通知放在同一 UI 事件里。渲染走 `BuildGlobalOverlaysLive`，重试走 `RetryTurnFromTodo`。测试主动安排通知次序，验证桥接与弹窗之间的行为。

- 基线 `df8a437d` 加入新用例后执行 `GOWORK=off go test -trimpath=false -count=1 -run '^TestBatchedDomainNotifications' -v ./internal/app/shell`。单域对照通过。浮层两次加设置一次、浮层四次加面板一次均未挂载确认框。设置两次加浮层一次时仍为 `open=false`、`section=general`。
- [设置桥](../../internal/app/state/app.go#L202) 和 [浮层桥](../../internal/app/state/desktop.go#L472) 改为比较完整版本数组。执行 `GOWORK=off go test -trimpath=false -count=3 -run '^(TestBatchedDomainNotifications.*|TestOverlaysFineGrained.*|TestSettingsOverlayInteractionsParity|TestPopoutSameSessionDualWindowViewportAndEnvCardIsolation|TestP8RootZeroRebuildPreservesFocusMenuAndScrollAcrossThemeAndLocale)$' ./internal/app/shell`，三轮共 30 项通过。检查重试标题、挂载次数、模型设置焦点、Escape 关闭及信号诊断。
- `GOWORK=off PLUME_FAST_BASE=origin/main make check-fast` 通过，含真实渲染冒烟。`GOWORK=off PLUME_FAST_BASE=origin/main make race-changed` 覆盖 `state` 并通过。另执行 `GOWORK=off go test -trimpath=false -race -count=3 -run '^TestBatchedDomainNotifications' ./internal/app/shell`，三轮共 15 项通过。
- 首轮全量测试在插件相关进程处长时间等待，已中止。三个相关包独立重跑 82 项通过，`GOWORK=off GOFLAGS='-trimpath=false -timeout=180s' make test` 双模块全量重跑通过。首轮等待原因尚未确认。
- 自动验证平台为 `darwin/arm64`。人工验收可从会话重试打开确认框，按 Escape 关闭，再从设置进入模型页，检查焦点和关闭后输入框恢复。合批碰撞由测试确定性触发，日常操作出现频率未知。

### A2 基线消费位置与复核结论

| 路径 | 比较发生在哪里 | 复核结果 |
| --- | --- | --- |
| 默认模型 | `settings/dialog/settings_default_models.go:184` 的 `ui.Watch` | 已复现模型版本两次与输入域一次抵消，改为完整三元版本。 |
| 图片灯箱 | `desktop/overlays/overlays_lightbox.go:142` 的值进入 `ui/molecules/overlay/lightbox/lightbox_view.go:402` 的 `stageKey` | 同批更新时原图完成后仍显示 327px 缩略图，修复后为 180px 原图。 |
| 定时任务 | `shell/builtin/scheduled/page.go:93`、`card.go:330` 将 `watchUI` 传给 `ui.Watch` | 直接丢弃返回值的调用只订阅信号。两处方法值参与比较，旧版不再高亮已有卡片，也无法清除失效跳转。改为比较局部和插件域两个版本。 |
| 工作树 | `shell/builtin/vcs/worktree/settings_page.go:45` 的 `ui.Watch` 及 `composer_menu.go:68` 的菜单键 | 旧版既会漏掉菜单结果，也会漏掉未聚焦的目录更新。设置与菜单分别比较局部和对应域版本，保留编辑中的数量。 |
| 审核面板 | `panel/preview/panel_review.go` 的 `buildReviewDiffBody` | 旧版遗漏换行，单独变窄或切主题也不刷新。比较面板、设置、可分栏条件和完整色板。 |
| 拉取请求 | `shell/builtin/vcs/pullrequests/page_diff.go` 的 `buildPRDiffFileBody` | 旧版合批后分栏与换行均未生效。比较页面、设置与色板，保持并发窗格副本同步。 |

### 第一阶段 · 会话关系和持久化

- `core/session` 提供 `TopLevelAncestor` 和 `DescendantIDs`。侧栏、主舞台和通知共用遍历，入口自行决定缺失或归档祖先如何展示。侧栏删除确认无需经过模型菜单。`DeleteTree` 的删除范围仍由数据库真父级决定。
- 创建、导出、分叉复用插入投影，属性更新、追加、编辑、截断和恢复复用更新投影。截断读取保留消息一次，更新上下文并重建媒体索引后一起提交。
- `GOWORK=off go test -trimpath=false -count=1 -run TestTruncateRollsBackOnMediaFailureAndCanRetry ./internal/core/session` 在旧实现通过 SQLite 触发器让媒体写入失败，返回错误后原有两条消息仅剩一条，草稿丢失、上下文改变。修复后 `-count=3` 验证回滚、重试和通知通过。会话、侧栏、浮层、会话操作与模型菜单五包共 119 项通过。

第一轮 `check-fast` 和 6 包 `race-changed` 通过。环境重启后下载 Go 工具链曾中断，恢复并校验版本后重跑。`make test` 首次重跑遇到主壳包 240 秒超时、`uibatch` 超时及 `mcpbridge` 的 `tools/list` P95 4.68ms 超过 3ms。保留阈值复验，最终结果见下。

### 第二阶段 · 跨窗口输入和面板恢复

- `TestAsyncImageUpdatesSavedDraftAndLiveWindow` 在旧版观察到主窗加载完毕，独立窗和重新恢复的草稿仍为 `Loading=true`。`TestActiveDraftMediaKeepsUnsavedWindowUntilClosed` 在旧版观察到独立窗独占图片缺席。改为按占位符 ID 更新各窗格和已存快照，媒体保留集一起遍历这些入口。标注、内置插件、撤回与分屏不再维护第二份草稿。最终合入上游的私有 `drafts` 与 `Panels.SessionPanels`，移除 `SessionUIEntry`。
- `GOWORK=off go test -trimpath=false -count=3 -run 'Draft|AsyncImageUpdates|TestSmokeSplitSeam|TestClearSessionWindowInput'` 覆盖 `shell`、`chat/composer`、`state`、`desktop/windows`、`desktop/media`、`shell/sessionctl`、`shell/turnhost/sessionops`、`sidebar/rail`、`shell/turnhost`，9 包通过。快检首次在 12 张 2K 内联图派发耗时 121ms 时失败，单独复测与快检重跑通过，19 包改动竞态通过。
- `TestPopoutSessionAndPanelWindows` 单跑 15 轮通过，整包时报告 `OwnedWrites`。原版和迁移版都有该现象。追踪到相邻 `TestPerSessionPanelPersistence` 的第二个应用在后台直接执行 UI 回调且没有关闭。`GOWORK=off go test -trimpath=false -race -count=3 -run '^(TestPerSessionPanelPersistence|TestPopoutSessionAndPanelWindows)$' ./internal/app/shell` 先报预览写入竞态，复用主线程调度、等待加载并关闭第二实例后通过。双模块全量中 Bash 后台接管时序及插件 Node 进程曾失败，单独复测分别通过，最终工作区验证另记。
- 复审 B3 时从侧栏执行删除和归档。`TestSidebarDeleteDiscardsDirtyPopoutBeforeClosing` 在旧版观察到独立窗把已删草稿写回主窗，`DomainComposer` 从 0 增至 1。`TestSidebarDeleteAndArchiveKeepOnlyExpectedSplitDrafts` 在删除左、右非焦点窗格时均重建已删草稿。修复后副窗、分屏、侧栏三包三轮共 48 项通过，普通关闭及归档仍保存输入。`TestSessionHasDraftAttachmentsIsolation` 先复现副分屏引文未阻止压缩，再验证当前窗格、旧快照和跨屏焦点切换。

### 第三阶段 · 执行配置与装配

- 旧版 `TestModelWriteDoesNotReplaceConcurrentSessionFields` 丢失新标题、置顶和未读。`TestRetryAndContinueRejectRemovedEngineBeforeTruncation` 观察到目标引擎已移除仍进入截断和续跑。`TestModelMenuProviderEntryClearsPreviousSettings` 在模型菜单打开后清空目录，点击添加供应商仍留有上页浮层，首次 Escape 关闭顺序异常。三项均在新实现通过。
- `state.App.ModelForSession` 与 `ResolveSessionModel` 共用模型解析和引擎校验。会话写入、重发、设置跳转分别由 `sessionctl`、`turnctl`、`settings/dialog` 承接。`sessionctl`、`turnctl`、`turnhost`、`turnhost/sessionops` 四条到模型菜单的直接依赖已删除。`sessionops` 可经现有 `state.App` 查询，避免反向导入。模型菜单用独立索引保存品牌与搜索词。会话同步在 `wireHosts` 装配，面板与引擎回调离开舞台渲染文件。
- 三轮目标测试含写入拒绝、模型与档位快切、确认时换序、序号晚到、外部引擎重置和卸载拦截。`GOWORK=off go test -trimpath=false -race -count=2 -run 'TestModelWriteDoesNotReplaceConcurrentSessionFields|TestRetryAndContinueRejectRemovedEngineBeforeTruncation|TestFastModelAndThinkingSwitchPersistsFinalSelectionInOrder|TestAllTruncateFromPathsResetExternalEngineSession' ./internal/app/shell ./internal/app/shell/turnctl ./internal/app/shell/sessionctl` 通过。模型缓存首次迁移后独立挂载的虚拟列表未初始化索引，改为从真实消费入口取得缓存，菜单、共享选择器和会话协调器三包各三轮通过。

#### 第三阶段复审与故障回归

| 入口 | 旧实现的实际结果 | 实施与验证 |
| --- | --- | --- |
| 直接发送、异步展开、自动出队 | 引擎卸载后仍派发，主窗或独立窗输入、附件或引文会丢失。 | `TestRemovedEngineKeepsComposerAndPendingQueue`、`TestAsyncExpansionKeepsInputWhenBoundEngineDisappears`（现由 `turnctl.TestAsyncComposerSendRechecksOrigin/引擎卸载` 覆盖）、`TestSubmitSessionWindowComposerAsyncAbortsOnAttachmentOrQuoteChange` 验证目标、已编辑内容和待发队列。主窗、副窗、会话及轮次控制器四包三轮通过。 |
| 选择写入、旧轮收尾与重发 | SQLite 触发器仅拒绝新模型写入时，先收失败回包和先结束旧轮均导致历史剩 0 条、引擎重置 1 次并启动新轮。改选后过期请求也会重发。 | `TestModelResendWaitsForCommittedSelection` 验证三种次序。`TestFailedSelectionRestoresLastCommitAndKeepsOtherFields` 在首次成功后关闭存储，失败时恢复最近成功的模型及档位并保留新标题。`TestModelResendPreservesPayloadWhenTargetDisappearsAfterTruncate` 验证已截断后失去引擎时的队列落盘。首次修复误拦未绑定的旧会话，`TestComposerQueueOrderStoppedConsecutiveSteerAndResend` 连续失败三次。按稳定 ID 与绑定分别核对后，五包三轮通过。 |
| 会话首轮、标题、撤回与列表刷新 | 新建的外部引擎会话只写了模型，`HarnessID` 为空。普通撤回和带文件预演的撤回、两种自动标题回包都覆盖了更新的字段。列表刷新读到旧模型和档位，晚到的刷新还会覆盖新列表。 | `TestNewSessionPersistsEngineWithFirstModel`、`TestRevertPreservesNewerSessionFields`、`TestLateAutoTitlePreservesNewerSessionFields` 验证首次落盘、部分字段合并及手动命名。`TestReloadSessions` 前缀用例覆盖选择未完成、已完成、倒序回包与增删变化。`sessionctl` 与 `sessionops` 三轮 72 项通过。 |
| 应用关闭与插件停用 | 重复绑定后删除会话触发两次引擎清理，应用关闭后复用同一存储仍触发一次，旧扩展的工作区也被清理。 | `TestBindSessionSyncHasRuntimeLifetime`、`TestExtensionsStoreHookEndsWithRuntime`、`TestStoreLifecycleHooksCancelAndRelease`、`TestRuntimeCloseReleasesSubscriptionsExactlyOnce` 验证单次接线、独立订阅保留、并发关闭与注销释放。生命周期相关六包三轮 39 项通过。 |

复测命令包括 `GOWORK=off go test -trimpath=false -count=3 -run 'Test.*(Resend|Revert|Truncat|NewSessionPersistsEngine|AutoTitle|DraftAttachments|ImagePluginResolveModelAndSessionMetaZeroRace)' ./internal/app/shell/turnctl ./internal/app/shell/turnhost ./internal/app/shell/turnhost/sessionops ./internal/app/shell/builtin/ops/image ./internal/app/shell`。该组五包通过。

### 第四阶段 · 响应式更新与模态

- `TestDefaultModelsHostSyncKeepsBatchedDomainVersions`、`TestLightboxKeepsBatchedDomainAndBitmapVersions`、`TestWorktreeMenuKeepsBatchedDomainVersions` 先复现上表场景，修复后通过。`TestGlobalOverlayBridgeRunsOncePerBatchAndCleansUp` 记录同批原来同步 3 次，改后 1 次、卸载后 0 次。`TestOverlayBridgeWindowsKeepIndependentLifetimes` 与 `TestStandaloneCmdKBridgeReleasesWithComponent` 覆盖两个窗口和独立挂载。
- `GOWORK=off go test -trimpath=false -count=3 -run '^Test(Scheduled|WorktreeSettings|WorktreeMenu)KeepsBatchedDomainVersions$' ./internal/app/shell/builtin/scheduled ./internal/app/shell/builtin/vcs/worktree` 三轮通过。局部版本 2→4、域版本 4→7 时，旧值与新值都被算成 10。定时任务两个跳转、工作树设置在修改前均失败。
- `GOWORK=off go test -trimpath=false -count=3 -run 'TestReviewDiffUpdatesForBatchWidthAndTheme|TestPRDiffKeepsBatchedDomainVersions|TestP8PRDiffUsesAcquireDiffState|TestReviewPaneFileItemRightClick' ./internal/app/panel/preview ./internal/app/shell/builtin/vcs/pullrequests` 三轮通过。旧版两个 Diff 视图均漏掉同批页面两次与设置一次的通知，审核面板还遗漏独立的宽度及主题输入。
- Cmd+K、换肤工坊和设置预热共用 `overlay.BindDialogHost`、`Build` 和 `BindCard`。`TestDialogBindingSlowFirstPaintPreservesStart` 在旧绑定得到首帧进度 0.5310679，改为绑定生产宿主后连续三轮通过。`TestDialogHostIsolatesWindowsAndCancelsTimers` 覆盖窗口隔离和退场停钟。`overlay`、`theme`、`kit`、新环境注册表、`overlays`、`settings/dialog`、`skinstudio` 七包共 230 项通过。
- `RetryConfirmState` 以单个请求指针同时表达开关、会话和窗格。旧版从第一会话发起后导航到第二会话，会错误重试第二会话。独立窗的确认也会阻塞主窗。新用例覆盖确认目标、窗口归属、按键关闭、遮罩、底层输入、标题按钮恢复和插件遮挡。

### 第五阶段 · 组件和交互

- F1 将偏好升级、颜色解析统一到 `tokens/theme`。F2 用 `action`、`overlay` 和 `layout` 直接替换无行为的按钮、弹层和原生滚动转发。`kit` 保留本地化文案、跟底滚动和编辑器隔离。编辑器入口位置沿用原路径。`TestT3PopoverDropdownAndMenuItemBoundaries` 及应用菜单点击用例覆盖新消费路径。
- F3 将域信号与窗口订阅放入 `kit/signals.go`，单消息信号归 `state/session_quote.go`。图片检查进入 Git 面板，JSON 前缀解析归 `commands_helpers.go`。`state/kit`、`state`、`panel/git` 三包 103 项、转录流式 9 项、主壳设置和多窗 17 项通过。消息和多窗订阅 `-race -count=3` 共 9 项通过。图片覆盖 8000²、8000×8001 和 64000×1000。
- H2 将注册表和提供器移至 `desktop/overlays/environment`，`overlays.Host` 持有注册表。Jobs 试点覆盖目标会话、停止中防重复、历史预览、空值、端点优先级、任务提醒、隐藏恢复、多语和宿主隔离。其他提供器的上下文、`state/environment` 的卡片、Git 和引用基础绘制仍可进一步收窄。
- I1 面板标题和侧栏按钮移除 12 处裸按钮，环境卡片另移除 4 处，U1 从 276 降至 260。`TestPanelHeaderKeyboardActionsAndLocaleSwitch` 验证 Space、Enter、焦点和关闭目标。保留长按拖拽入口。I2 英文右键二级面板从中文改为英文，`Home` 旧净宽 34.40px，小于同参数测量值 36.53px，已改用 `ui.Shape`。`TestSidebarEnglishOverflowMenusAndCompactDrawer` 覆盖 920px 和 600px。隔离的后台原生应用使用 `MYGO_LOCALE=en` 和空数据目录，右击 `Home`、进入 `Customize sidebar navigation`，核对 `Move down Scheduled`、`Move to shortcuts SSH Hosts`、`Remove from top navigation Scheduled` 三个无障碍名称。减弱动效下检查稳态截图，`Home` 全文及二级菜单均显示英文，Escape 关闭后确认面板消失并释放进程。
- I3 旧版蓝底白字 2.861∶1、暗色危险底白字 3.375∶1。`TestFilledButtonTextContrastAcrossThemesAndSkins`、`TestSkinAccentForegroundPreservesReadableOverride` 和 `TestFilledButtonRenderedTextAndInteractionContrast` 覆盖明暗、自定义色、皮肤和 12.5px 真渲染取样。`GOWORK=off go test -trimpath=false -count=3 ./internal/app/sidebar/rail ./internal/app/panel/frame ./internal/app/state/prefs ./internal/ui/atoms/primitive ./internal/ui/tokens/theme ./internal/ui/molecules/form` 共 474 项通过。后补用例和样式调整也通过对应包复测。

## 集成验证与交付

用户追加要求为再次拉取远端、把本轮全部代码推送到 `main`，并安装、重启对应的本地版本。交付按同一份清单核对。

| 交付项 | 核对依据 |
| --- | --- |
| 拉取并保留工作区 | 首次 `git pull --ff-only origin main` 确认基线为 `df8a437d`。验证期间 `main` 两次前进，依次合入 `f935f68e` 和 `02654c66`。保留上游附件解析、编辑器预热、MyGo `v1.0.0-beta.11`、模型触发器再次点击关闭、活跃会话门禁和浏览器性能改动。 |
| 提交前复审 | 逐项核对原始要求、A1 至 J4 共 26 项、测试入口和文档链接。两轮整合分别处理 2 个和 36 个冲突文件。编辑器信号落在 `kit/signals.go`，发送及队列共用附件围栏解析，分屏草稿和删除采用上游定位与清理入口。 |
| 合并回归 | 使用 `GOWORK=off go test -trimpath=false -count=3` 按入口筛选，20 包通过。重点包括 `TestActiveSessionFollowsSplitFocus`、`TestModelMenuTriggerReclickTogglesClosedAndSplitPanes`、`TestEnvironmentCardRefreshesOpenEditorMenu`、`TestAsyncImageFollowsProjectDraft` 与 `TestClearingDraftPreservesSessionPanel`。另对 15 个关键包带 `-race -count=3` 复测通过。 |
| L3 合入验证 | `GOWORK=off GOFLAGS=-trimpath=false PLUME_FAST_BASE=origin/main make check` 通过，含 SDK 反例、主壳 443 项五分片测试、其余双模块测试及 Windows 交叉编译。`GOWORK=off GOFLAGS=-trimpath=false make race` 与 `GOWORK=off PLUME_FAST_BASE=origin/main make race-changed` 通过。最终 U1 为 159 个文件、259 处。 |
| 变更对账 | `GOWORK=off PLUME_PARITY_BASE=origin/main make merge-parity` 完成。检查提示 213 个生产 Go 文件的规模及既有测试改动。已核对模态生命周期用例迁移、删除别名后的原语交互覆盖、宿主与多窗测试接线及重叠路径。中英文原词条均保留。 |
| 推送及本地安装验收 | 以推送回执、`git ls-remote` 实读、本地及跟踪分支提交号、干净工作区共同确认。由该提交构建 macOS 主程序和插件 CLI，核对签名、程序摘要、进程来源、原数据目录和可见主窗口。实际提交号与运行结果随交付回执记录。 |

### 合入上游前的分阶段工程验证

复核基线 `main@df8a437d`，环境为 `darwin/arm64`、Go `1.27.4`、MyGo `v1.0.0-beta.10`。本次使用 [仓库 L2 验证档位](../../spec/tech/verification-e2e.md)。各阶段补充的故障与交互用例纳入同一轮整体验证。

| 检查 | 命令或范围 | 结果 |
| --- | --- | --- |
| 静态门禁与冒烟 | `GOWORK=off PLUME_FAST_BASE=origin/main make check-fast` | 通过。56 个改动子包，主壳真渲染冒烟通过。三平台并集 227 个生产包，0 条过期依赖。U1 剩余 160 个文件、260 处，U2 至 U7 均为 0。 |
| 双模块全量 | `GOWORK=off GOFLAGS='-trimpath=false -timeout=600s' make test` | 通过。224 个包返回 `ok`，其中 141 个复用 Go 缓存。另 3 个包没有测试文件。主壳整包本轮运行 81.925 秒。 |
| 改动包竞态 | `GOWORK=off PLUME_FAST_BASE=origin/main make race-changed` | 通过。脚本列出 56 个包，默认跳过主壳根包，下面另行覆盖。 |
| 关键链路竞态 | `GOWORK=off go test -trimpath=false -race -count=3 -run …`，范围见下 | 17 个包全部通过，包含主壳根包内的多窗、设置、重试、队列和模型交错用例。 |
| SDK 隔离 | `GOWORK=off make check-sdk` | 离线代理上的消费者冷构建和 12 项仓库外反例通过。 |
| 原生桌面 | `GOWORK=off MYGO_LOCALE=en`，后台驱动使用 `-tags=e2e` 构建并自动退出 | 空数据主窗、右键菜单、自定义导航、三项读屏名称和 Escape 已复测。 |

关键链路竞态可按以下命令重跑。

```bash
GOWORK=off go test -trimpath=false -race -count=3 \
  -run 'Test.*(RetryConfirmation|RetryBackdrop|RetryCaption|OverlayBridge|StandaloneCmdK|KeepsBatchedDomain|ReviewDiffUpdatesForBatchWidthAndTheme|OverlaysFineGrained|BatchedDomainNotifications|PopoutHeaderMenuLightboxAndConfirmDialogs|QueueAutoDrainAndSendNow|ModelMenuProviderEntryClearsPreviousSettings|ModelWriteDoesNotReplaceConcurrentSessionFields|PerSessionPanelPersistence|PopoutSessionAndPanelWindows|ModelResend|ModelSwitchResend|RevertPreservesNewerSessionFields|NewSessionPersistsEngine|FailedSelection|ReloadSessions|LateAutoTitle|AsyncExpansionKeeps|SubmitSessionWindowComposerAsyncAborts|RemovedEngineKeeps|RetryAndContinueReject|SidebarDelete|SessionPopoutClose|SessionHasDraftAttachmentsIsolation|BindSessionSync|RuntimeCloseReleasesSubscriptions|StoreLifecycle|ExtensionsStoreHook|ImagePluginResolveModelAndSessionMetaZeroRace)' \
  ./internal/app/desktop/overlays ./internal/app/desktop/bridge ./internal/app/settings/dialog \
  ./internal/app/shell/builtin/vcs/worktree ./internal/app/shell/builtin/scheduled \
  ./internal/app/shell/builtin/vcs/pullrequests ./internal/app/panel/preview ./internal/app/shell \
  ./internal/app/shell/turnhost ./internal/app/shell/turnctl ./internal/app/shell/sessionctl \
  ./internal/app/chat/composer ./internal/app/desktop/windows ./internal/app/shell/builtin/splitview \
  ./internal/app/state ./internal/app/shell/builtin/ops/image ./internal/core/session
```

快检曾在 `TestImagePluginResolveModelAndSessionMetaZeroRace` 同轮六个读取者上返回空配置。测试的虚拟 UI 循环原先只在队列空闲时创建模型和会话。调整为每次处理回调前在 UI 线程写入夹具，继续验证并发读取。该问题在原代码单跑 330 轮未再次出现，保留首次快检失败记录和调整后的竞态结果。性能相关复测沿用原有阈值。

### 人工验收入口

- **A、G、I**　主窗和独立窗分别打开重试，切换会话后检查目标、遮挡、键盘关闭和焦点归还。切主题、缩窄审核面板，核对分栏与换行。切换中英文，检查右键、更多、移动、移除及读屏名称。
- **B、C、D、E**　主窗、分屏和独立窗交替输入附件与引文，切换、归档和删除会话。选择模型、快速调整档位、进入供应商设置，核对队列和历史。涉及删除请使用临时测试会话。
- **F、H、J**　多窗查看同一份 Diff，确认滚动和编辑器状态隔离。切换任务卡片停靠、隐藏及插件启停，检查退出后资源释放。对测试会话执行撤回、分叉、导出，再打开核对模型、消息和附件。

Windows、Linux 原生界面和真实外部供应商服务尚未人工验收。后台桌面覆盖上述侧栏入口，多窗、故障注入、主题和数据持久化主要通过 Go 测试与 MyGo 真渲染回归。其他环境提供器收窄、需要特殊拖拽命中的按钮保留为后续演进边界。
