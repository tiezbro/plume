# Plume 前后端架构评审与演进方案

评审基线为 `main@df8a437d`，Go `1.27.4`，MyGo `v1.0.0-beta.10`。第 1 至 6 节保留基线评审和候选改动，实施后的边界与取舍见第 7 节。现行约束见 [ADR-0005](../adr/0005-atomic-modular-architecture.md)、[UI 设计系统](ui-ux-design-system.md) 和 [应用并发所有权](../../spec/tech/app-concurrency.md)。实施顺序和证据见 [配套 TODO](ui-architecture-todo.md)。

源码行号对应评审基线。`ui/` 相对 `internal/`，`state/`、`shell/` 和五个业务域相对 `internal/app/`。同一段中的文件名沿用前一个包路径。

## 1. 架构判断

Plume 已经把包之间的依赖方向管得很严。下一步最有价值的工作是明确每种状态由谁写、一次操作在哪里结束。以切换模型为例，菜单知道怎样写数据库，发送队列又要问菜单该用哪个模型。两者之间没有 Go 导入环，改一条执行策略却要同时理解菜单、会话、队列和装配代码。

本次按四个维度评估可维护性，等权均分 **7.5/10**。分数是基于以下样本的工程判断。交互证据来自无头渲染和隔离桌面实例，未做用户研究或跨平台帧率测量。

| 维度 | 评分 | 判断依据 |
| --- | ---: | --- |
| 模块边界 | 7 | L2 依赖方向清晰。L3 多个调用方可通过 `*state.App` 改写其他域的状态，后台调度依赖菜单包。 |
| 内聚与代码质量 | 7 | 原语有清晰的交互语义。草稿存取、模型索引和模态生命周期各有多份实现，部分文件承担互不相干的职责。 |
| 工程保障 | 9 | 三平台导入检查、无头交互和真实渲染测试覆盖了不少细节。仍需覆盖通知合批、入口差异和跨窗写入。 |
| 运行时与演进风险 | 7 | 焦点、滚动、过期回调已有防护。版本号合并能遗漏更新，跨窗写入依赖调用顺序。 |

### 取证口径

在 `darwin/arm64` 对 `GOWORK=off go list -f '{{.ImportPath}} {{len .GoFiles}} {{join .Imports " "}}' ./internal/app/... ./internal/ui/...` 的结果逐包计数。直接依赖按导入方包去重，项目内依赖只统计 `plume/` 前缀。源文件模式统计排除测试。下表是评审时的快照，不能据此推断运行时调用次数或耗时。

| 观察 | 实测 | 解释 |
| --- | ---: | --- |
| `internal/ui`、`internal/app` 生产包 | 33、86 | 其中分别有 10、33 个包在本平台有 12 个 `GoFiles`。移动职责前还须按 CI 的全平台手写文件口径复核。 |
| 直接依赖 `state`、`state/kit`、`state/anim` 的包 | 58、57、28 | 三组有交集。调整这里的通用能力影响面大。 |
| `state`、`shell` 直接导入的项目包 | 40、72 | 装配层天然需要知道很多实现。状态层同时被大量包依赖、又依赖大量包，更值得优先审查。 |
| 独占一行的匿名 `*state.App` 字段 | 30 处 | `rg -n '^\s*\*state\.App$' internal/app -g '!*_test.go'`。仅用来定位跨域读写入口。 |
| 组合门禁 U1 | 169 个文件、276 处 | 评审基线时期 `ui-composition-baseline.txt`（现已清零并物理删除）中 `shell` 66、`panel` 55、`chat` 46、`sidebar` 46、`settings` 32、`state` 21。U2 至 U7 为零。每处要结合行为判断。 |

**值得保留的设计**。`tokens → atoms → molecules → engines` 让控件和渲染引擎可以脱离应用初始化。`primitive.ClickableBox` 集中处理禁用、焦点、读屏、提示和悬停，`viewport` 提供纯几何计算。`state.App` 主线程独占、`Runtime` 处理后台任务、`shell` 显式接线这三条约束能限制并发风险。`internal/app/shell/regression_p8_zero_rebuild_test.go:47` 在长会话、非零滚动、输入框聚焦和菜单打开时逐帧检查主题切换，切语言也检查关键节点身份、焦点和滚动位置。未来拆包应保留这些可观察的保证。

## 2. 最先处理的正确性问题

### A. 浮层和设置的版本比较丢失信息

`internal/app/state/kit/widgets.go:200` 每次 `Notify` 递增对应域版本。`internal/app/state/desktop.go:431` 用异或把浮层、设置、面板三个版本压成一个整数，`internal/app/state/app.go:208` 对设置和浮层做了类似处理。MyGo 的 `ui.Watch` 只在计算结果不相等时执行回调。多个域在一次事件中分别前进，最终结果仍可能相等。

| 输入，按浮层、设置、面板排列 | 比较结果 | 观察 |
| --- | --- | --- |
| `(0,0,0) → (1,0,0)` | `0 → 1` | 对照组中重试字段、信号和视图一起变为真。 |
| `(0,0,0) → (2,1,0)` | `0 → 0`，因为 `2 XOR (1 << 1) = 0` | 同一事件里调用两次浮层通知和一次设置通知。字段为真，`RetryConfirm` 仍为假，确认视图未挂载。 |
| `(4,0,0) → (6,1,0)` | `4 → 4` | 主壳无头测试调用真实 `RetryTurnFromTodo` 并在同一批追加一次浮层和设置通知，重试标题未出现。 |

前两行通过 `ui.NewTester` 和现有桥接方法验证。第三行人为构造了合批条件，使用 `shell/wire_desktop_chat.go:139` 的回调及 `desktop/overlays/app_overlays.go:219` 的显示条件。普通单次点击的对照组通过。该证据能确定漏通知的机制，线上出现频率未知。

用固定长度数组逐项比较各域版本，沿用 `internal/app/shell/view.go:68` 的写法，保留首帧跳过和细粒度信号的差量更新。先覆盖浮层和设置两个公共桥，再分别审查 `settings/dialog/settings_default_models.go:185`、`desktop/overlays/overlays_lightbox.go:142`、`shell/builtin/scheduled/runtime.go:122`、`shell/builtin/vcs/worktree/ui_signals.go:33` 和 `:47`。先判断结果用于等值比较还是仅用于建立订阅。后者如果丢弃返回值，就没有这个碰撞问题。

**后续边界**。主窗浮层、独立窗、模型菜单、命令面板和侧栏悬停卡都调用 `WatchOverlaysDomainBridge`。见 `desktop/overlays/app_overlays.go:101`、`:263`，`chat/modelmenu/model_menu_view.go:25`，`desktop/overlays/overlays_cmdk.go:20`，`sidebar/sessions/sidebar_session_card.go:365`。先计数同一窗口每次变更实际触发的同步次数，再决定是否上移到窗口根。独立挂载测试与副窗各自需要有效的订阅生命周期。单次比较修复和订阅归属调整分开交付。

## 3. 业务所有权与设计模式

### B. 草稿的权威数据与窗口编辑状态混在一起

`state/app.go:53` 的 `App.Drafts` 和 `:84` 的 `SessionUIEntry.Draft` 都可写。`state/chat.go:95` 将主窗格绑定到主输入容器，两者存在别名关系。独立窗和分屏还需要独立的光标、预编辑、滚动和输入句柄。直接把所有窗格指向同一个编辑器会破坏这些行为。

| 入口 | 现有责任 | 需要守住的差异 |
| --- | --- | --- |
| `shell/sessionctl/session_draft.go:35`、`:43`、`:69` | 主窗构造键、保存两处、恢复时决定优先级 | 有会话用会话 ID，空白页按项目区分；恢复需要重置历史游标和芯片。 |
| `shell/builtin/splitview/actions.go:266`、`:315`、`:338` | 分屏插件再次实现保存和恢复 | 同一会话仅切换焦点时保留活输入；调用使用窗格的 `SessionID`。 |
| `desktop/windows/windows_session_sync.go:33`、`:129`、`:185` | 副窗双向复制、媒体合并、标记更新来源、唤醒窗口 | 未提供媒体和明确清空媒体不同。过早通知会让另一窗提前消费 pending 状态。 |
| `shell/sessionctl/session_attach.go:108`、`desktop/media/attachments_media.go:200` | 异步附件完成后查找草稿，媒体回收遍历 `Drafts` | 移除旧集合时遗漏这些读写者，可能产生悬挂的加载态或错误的媒体保留集合。 |
| `shell/turnhost/sessionops/session_actions.go:81`、`:183` 和 `session_revert.go:158` | 撤回前保存快照，失败时有条件恢复 | 新编辑必须胜过旧回调。恢复逻辑要保护同数量不同内容的附件和引文。 |

**方案**。从 `state` 现有 `SessionDraft` 和 `SessionUIEntry` 出发，先集中读取、写入、清空和遍历四种操作。保留旧读取优先级，`Drafts` 命中空条目时也应覆盖另一处旧值，见 `state/state_test.go:151`。保存原始正文与判断侧栏是否显示草稿标记分开，后者会忽略纯空白。会话键、项目空白键和空串暂存槽分别建用例，确认各自的创建、转正和清理时机。

**实施复审**。合入 `3a4535cf` 后，`state.App` 用私有的 `drafts` 集合按 `DraftTarget` 存取唯一快照。会话 ID 与项目空白页独立寻址，异步文件选择和图片加载固定原来的目标。`SavedDraft` 返回切片副本，空内容删除对应键，纯空白按原文保存。`EnsureSessionPanel` 将面板放在 `Panels.SessionPanels`，清空输入独立于面板生命周期。

`SnapshotSessionDraft` 优先读取活窗格，`UpdateSessionDraft` 定向同步并通知。`SavePaneDraft` 与 `RestorePaneDraft` 负责切换，独立窗通过 `SessionDraft.SyncToPane` 保留局部交互状态。`DraftPanes` 列出主窗、分屏、子窗格及存活独立窗，附件完成按原目标及占位符更新，媒体回收也检查这些窗格。`CommitActiveSession` 在绑定窗格后统一发布活跃会话，定向提交草稿无需切换焦点。

### C. 模型菜单成为会话执行策略的入口

**从界面向下看**。`chat/modelmenu/entry.go:19` 的 `Host` 只有五项，但 `:35` 嵌入整个 `*state.App`。`model_menu_view.go:235` 选择模型后进入 `session_model_memory.go:310`，判断引擎锁、确认重发、决定是否写全局下标。`:240` 再改会话摘要、维护写入世代、提交数据库队列并处理失败。`model_switch_resend.go:78` 还负责取消后重发、截断、上下文刷新和附件恢复。

**从执行端向上看**。`shell/turnctl/queue_scheduler.go:232` 和 `:296` 引用菜单包校验引擎与选模型，`turn_runner.go:231` 通过菜单取思考档位，`turn_lifecycle.go:254` 让菜单执行重发。`shell/sessionctl/controller.go:26` 和 `shell/turnctl/controller.go:43` 都保存菜单 `Host`。业务规则、视图生命周期和写入失败恢复有不同的变更原因。

**建议采用依赖倒置，按使用者收窄能力**。

1. 把会话模型解析与引擎约束提取为值输入、值输出的策略。显式传目标会话、项目覆盖、父会话、草稿、偏好和模型目录。保留激活会话回退、非激活隔离、引擎不可用时拒绝静默替换。首个落点可用 `shell/sessionctl` 中独立文件，由 `shell` 向菜单注入查询和选择动作。`shell/sessionctl/session_nav.go:11` 已导入 `shell/turnhost/sessionops`，因此 `sessionops` 的 `RetryLastTurnFor` 等入口改收会话模型查询函数，由上层绑定，避免反向导入 `sessionctl`。同理，`chat/modelmenu` 只能通过 `Host` 使用壳层能力。
2. 由会话协调层持有选择命令和按会话区分的写入世代。现存 `DBWriter` 保序、过期结果过滤、失败重载都要保留。`state/kit/pane/composer_state.go:118` 中的持久化世代目前和位图缓存同处一组，迁移时随写入所有者移动。回调只对仍匹配的目标生效。
3. `turnctl` 承接重发编排。`shell/turnhost/sessionops/session_revert.go:206` 的普通重试先裁内存、失败回滚，切模型重发在持久化成功后裁剪。先复用两者的存储和截断后清理步骤，保留各自时序、无持久化分支、文件附件和旧轮收敛条件。
4. `chat/modelmenu` 保留搜索、锚点、高亮、选择意图和确认展示。确认时按稳定模型 ID 再查目录，避免列表换序。菜单传目标会话与窗格身份，模型下标只在当前列表内使用。

可以先拆出会话树遍历。删除会话时，`sidebar/sessions/sidebar_session_actions.go:70` 经 `shell/wire_domains.go:285` 调到 `chat/modelmenu/model_switch_resend.go:211` 枚举后代。该函数只需要会话摘要和根 ID。把纯遍历放到已有会话关系逻辑附近，优先由 `sidebar/sessions` 自己调用，保留顺序、去重和环保护。这样一次删除确认直接少经过菜单和一层接线。

### D. `Host` 分组后仍可绕过职责边界

空目录的“添加供应商”入口在 `chat/modelmenu/model_menu_view.go:345` 直接写 `SettingsSection`、`SettingsOpen`、`SettingsModels` 并通知两个域。设置自身的 `settings/dialog/settings_commands.go:29` 还管理滚动归零、颜色选择器、日期选择器和离开子页的清理。新增一个离页动作时，这两个入口需要分别检查。

建议设置域提供一个“打开模型设置并添加供应商”的动作，由 `shell/wire_desktop_chat.go:74` 注入。先按来源核对是否应关闭已有浮层、重置滚动、保留草稿以及关闭后焦点归属，再由设置域统一执行。菜单只决定关闭自身和请求跳转。一般原则是读数据用所需快照，执行跨域操作用接收方定义的动作。`Host` 的价值用调用方能否脱离完整应用测试来判断。

### E. 两套模型选择器重复了公共算法

`chat/modelmenu/model_menu_cache.go:147` 和 `state/kit/modelpicker/catalog.go:25` 使用相同搜索归一化规则，两个包还分别实现品牌分桶、同名冲突检测、可选行索引和高亮钳制。`settings/dialog/defaultmodels/overlays.go:27` 等五个入口使用共享选择器，计划卡也走 `chat/tools/chat_tools_detail.go:440`。主菜单另有收藏、项目覆盖、引擎锁和数字快捷键，共享选择器独有跟随默认、失效已选项以及完整 ID 搜索。

优先共享纯算法。先从归一化和同名判定入手，再看可达行计算是否值得合并。保留 `ui/atoms/layout/viewport` 现有几何能力。`model_menu_cache.go:21` 在创建搜索索引时回写 `a.Models` 的派生字段，迁移时由索引持有派生数据，模型目录只提供输入。按相同输入比对公共结果，同时固定收藏重复出现、空选项、无分组、失效模型和搜索命中差异。避免把两套界面压进一个带大量开关的 `Spec`。

## 4. 组件、门面与目录

### F. `state/kit` 和 `state/anim` 的转发成本

| 处理 | 证据和理由 |
| --- | --- |
| 直接用已有 L2 入口 | `state/kit/widgets.go:65`、`:80` 直接转发图标和按钮，`state/kit/overlay.go:101`、`:116` 直接转发浮层和下拉，`state/anim/motion_scroll.go:73` 直接转发滚动。`chat/transcript/chat_message_footer.go:309`、`:346` 在同一文件使用两种入口，`state/kit/t3_popover_alias_test.go:14` 还要维护别名一致性。 |
| 先移除一个明确的反向语义依赖 | `state/prefs/preferences_upgrade.go:44`、`preferences_appearance.go:121` 为颜色规范化引入 `form`，而 `ui/molecules/form/color_field.go:14`、`:19` 只是转发 `ui/tokens/theme/hex.go`。偏好可直接复用已有颜色纯函数，锁住历史格式和非法值行为。 |
| 保留应用策略 | `widgets.go:85` 的复制文案、`:316` 的跟底滚动、`overlay.go:146` 的搜索清除文案和 `:258` 的取消文案有应用语义。`overlay.go:273` 起的编辑器挂载隔离与 `anim/motion.go:324` 的气泡到达策略也有独立行为。 |
| 收窄变化范围 | `widgets.go:159`、`:233` 在控件文件中定义全局域与消息信号。`helpers.go:175`、`:363`、`:471` 混放图像检查、流式 JSON 和多窗订阅。先查消费者，把只服务一个功能的逻辑归还该功能。通用信号可下沉到 `state/kit` 下独立叶包，前提是能删除实际依赖边。 |

`state/kit/editors.go` 管理外部编辑器探测和启动，和 MyGo 编辑器视图挂载是两个职责。若移走 `DiffView`，须同时迁移 [U7 唯一例外](../../scripts/ci/lib/ui_composition_ast.go.tmpl#L278)、[反例测试](../../scripts/ci/lib/test_ui_composition.py#L129) 和规范。移动后删除原路径例外。

### G. 模态宿主与窗口路由需要两个不同的边界

**L2 生命周期**。`ui/tokens/theme/dialog_backdrop.go:16` 管定时器、首绘和挂载，`:110` 创建模态节点并归还焦点。设置 `settings/dialog/settings.go:43`、命令面板 `desktop/overlays/overlays_cmdk.go:25` 和换肤 `panel/skinstudio/panel_skin_studio.go:96` 各自拼接遮罩重绘、退出门控及卡片特效。`state/kit/overlay.go:181` 还有一套仅在 `kit_test.go:124` 找到调用的实现，它的计时器直接 `Sample`，生产实现先 `Status` 再决定是否采样，首绘语义已经不同。

建议在 `ui/molecules/overlay` 内提供常驻模态宿主，负责挂载、首绘、退场、遮罩、重开与焦点。`theme` 保留色板、插值和渲染效果，业务页保留关闭条件、快捷键和内容。命令面板先迁，换肤次之，带预热和子弹窗的设置最后迁。将旧测试中的行为断言转到生产入口后清理重复绑定。同步核对 [运行时规范](../../spec/tech/mygo-runtime.md) 第 46 行旧守卫组合和 [设计系统](ui-ux-design-system.md) 第 372 行 `kit.DialogOverlayMotion` 的引用。

**L3 路由**。`desktop/overlays/entry.go:27` 列出构建回调，`app_overlays.go:206`、`:314` 决定主副窗挂载，`desktop/bridge/desktop_winbuttons.go:18`、`:36` 决定暗幕与导航阻塞，`shell/runtime_ui.go:51` 判断遮挡，`state/app.go:527` 关闭临时层。各自回答的问题不同。以重试确认为例，让业务动作一次确定目标窗格、会话和开关，主副窗从同一目标派生显示条件。保留暗幕、阻塞导航、WebView 遮挡和可被 Escape 消费的独立策略，使用同一份场景表核对。现有显式挂载顺序有意义，继续由壳层决定。

### H. 目录名与实际职责偏离

| 当前落点 | 问题 | 建议落点与约束 |
| --- | --- | --- |
| `app/chat/composer/composer_queue_strip.go:34` | 四组宿主契约共 36 个字段藏在队列条文件里，涉及媒体、模型、导航和发送。 | 在 `composer` 内按实际调用组组织契约，优先归入现有 `entry.go` 或相应功能文件。队列条只接收所需动作，避免给每个按钮建接口。 |
| `app/shell/stage_view.go:485`、`:489`、`:529` | 舞台渲染文件末尾还有引擎构造、截断同步和计划面板回调。`wire_domains.go:338` 从侧栏装配启动会话同步。 | 由 `wireHosts` 显式安排一次性同步初始化。提交给引擎的生命周期逻辑归 `turnctl`，面板回调归 `wire_domains.go`。迁移时核对初始化先后、回调捕获和重复注册。 |
| `app/shell/wire.go:46` | `bind0` 至 `bindVar1` 共 20 种参数、宿主和返回值组合。读者要解码名字才能追踪一个动作。 | 高频简单绑定可保留。新签名优先用已有控制器方法值。带参数投影、目标解析或错误策略的动作用具名函数。 |
| `app/state/environment/card.go:49`、`registry/registry.go:131` | 状态目录中绘制卡片，注册表的 `ProviderContext` 同时暴露脚本、任务、插件、唤醒和子会话。 | 保留注册表的排序、替换和关注提示。先把 `provider_jobs.go:43` 的任务数据与动作投影收窄。确认依赖后将渲染和提供器放到 `desktop/overlays` 子包，`state/environment` 保留可共享状态和纯值。 |
| `app/state/kit/pane/composer_state.go:19` | 共享正文、输入句柄、欢迎动画与编辑历史同处一个结构，`:80`、`:91` 以整体复制或互换传递。 | 逐字段区分跟随会话的内容、跟随窗格的交互、跟随窗口的资源。先对换位和活输入加断言，再缩小复制集合。 |

环境卡片迁移有前提。`desktop/overlays/environment_registry.go:21` 通过 `RT.Ext` 保存注册表，`state/chat.go:328` 还按窗格选择状态。先将纯状态和注册表装配分开，消除 `state` 对待迁视图类型的引用，再移动渲染实现。跨域复用者通过 `Host` 获取构建动作。否则会产生 `state → desktop` 反向导入。

### I. 设计系统要覆盖真实入口

1. **键鼠行为**。历史修复 `a5fc3122` 同时改了 `panel/frame/panel_header.go:338` 和 `panel_header_tabs.go:323`，独立注册悬停再挂底部提示曾覆盖回调。`ui/atoms/primitive/clickable_box.go:319` 已合并处理这组状态。优先迁移普通图标按钮。拖动、命中区和退出期间的特殊按钮保留明确的交互契约，按渲染回归验收。
2. **多语入口**。隔离原生实例 `MYGO_LOCALE=en`，右击 `Home` 再进入侧栏自定义，实际显示“自定义侧栏导航”“下移 Scheduled”。见 `sidebar/rail/sidebar_shortcuts_picker.go:113`、`:199`、`:378` 和 `sidebar_nav_more.go:38`。首页还观察到 `Home` 显示为 `Ho…`。`sidebar/rail/entry.go:363` 按字符估宽，`:384` 以最宽项保障固定槽位。复核字体和动画落定后的宽度，采用与实际文字相同的测量参数，保留切换时槽位稳定。多语验证覆盖菜单、二级面板、工具提示和读屏名称。
3. **对比度**。`ui/tokens/theme/palette.go:145`、`:199` 的普通色板使用白色 `OnAccent`，`ui/atoms/primitive/clickable_box.go:90`、`:95` 将它同时用于强调和危险按钮。按相对亮度公式，白字配默认 `#339CFF` 约 **2.86∶1**，配暗色危险底 `#F2555A` 约 **3.38∶1**。`settings/storage/settings_about_update.go:109` 的更新按钮使用 `SizeMD`，对应 `12.5` 字号。建议以普通文本 **4.5∶1** 为可读性目标，分别按实际背景选择前景色，覆盖自定义皮肤和悬停合成色。数值来自色板计算，未覆盖所有渲染像素。

## 5. 迁移方式与评审标准

先修可复现的丢更新，再沿跨窗草稿和模型执行两条业务链移动所有权。每次迁移只改变一个负责决策的入口。用旧行为测试固定输入、目标、输出和失败恢复，切换调用方后再删旧路径。目录调整单独审查，避免文件移动掩盖行为变化。

按当前目录容量，首选 `state/session.go`、`shell/sessionctl`、`shell/turnctl`、`ui/molecules/overlay` 等已有位置。`app`、`app/state` 和 `app/chat` 的直接子目录均已达 7 个，`state`、`state/kit`、`shell`、`tokens/theme` 的生产文件均已达 12 个。新增包前核对全平台实际依赖和 [导入矩阵](../../scripts/ci/lib/check_imports.py#L2378)。`shell` 子包只能由壳层体系引用。业务域经 `Host` 获取能力，`state` 不能导入业务域，L2 不能引用 L3。拆出一个目录必须能说明它获得了哪项决策权、消除了哪条依赖或重复实现。

| 未来变更 | 预期只需改动 | 如何证明边界有效 |
| --- | --- | --- |
| 给草稿增加一种内容 | 会话快照、编辑器投影和对应展示 | 分屏插件、媒体回收和窗口同步都使用同一组快照操作，新增字段的跨窗往返测试通过。 |
| 调整项目默认模型优先级 | 模型解析策略及其表驱动用例 | 菜单、直接发送、队列和继续执行对同一目标返回相同模型，调度器对菜单包的直接依赖消失。 |
| 新增一个常驻弹窗 | 业务内容、关闭条件及明确的挂载位置 | 复用统一宿主的首绘、续帧、退场与焦点测试，业务页无需创建定时器和模态焦点锚点。 |

回退时以单个入口为单位恢复原调用和测试。涉及存储所有权时先核对新旧读取结果，再移除旧写入；只有确认没有分散写入者后才删除旧字段。用同一组场景复测回退结果，尤其检查带附件的草稿和截断失败后的会话。

## 6. 会话内核、存储与执行边界

### J. 让桌面端和后端共享业务语义

本轮沿两个方向复审。用户动作经过视图、协调器、领域对象到达 SQLite，异步结果经过提交队列和主线程调度返回当前会话。任何一层都要能判断自己有权修改哪些数据。详见 [后端与存储现行契约](backend-data-and-pure-mygo10-architecture.md)。

| 变更点 | 基线证据 | 目标与回归边界 |
| --- | --- | --- |
| J1 会话关系 | `core/session/store.go:132` 的 `ParentID` 同时描述真父级、派生来源和分叉。`:148` 写入 SQLite 的 `parent_id` 只表达真父级。侧栏、通知和主舞台还各自向上遍历。 | `core/session` 负责关系遍历和环保护，界面决定如何处理缺失与归档。确认框可展示完整派生链，数据库 `DeleteTree` 保持只处理根和直接真子会话。 |
| J2 摘要投影 | 创建、分叉、单会话导出、属性修改、追加、编辑、截断、崩溃恢复分别序列化摘要和组织投影列，散落在 `store.go`、`records.go`、`export_sqlite.go`、`draft_codec.go`。 | 会话存储提供插入和更新语句的唯一构造入口。事务仍由调用方持有。普通更新保留上下文，截断在同一事务中显式写入保留的上下文或空值。保留迁移时的旧库回填和原错误包装。 |
| J3 模型与会话属性 | `core/session/export.go:109` 和 `chat/modelmenu/session_model_memory.go:240` 分别应用字段更新。`sidebar/sessions/entry.go:97` 返回整份快照时可能覆盖另一个尚未落盘的属性。 | 由会话领域定义模型、思考档位和引擎的局部变更语义。将主线程的乐观更新与 SQL 更新对齐，成功回调只合并自己负责的字段，交错更新保留标题、置顶和未读。 |
| J4 重发与删除后的资源 | `core/session/records.go:268`、`core/session/media_refs.go:73` 涉及消息、上下文、草稿、媒体引用和提交后通知。 | 复核故障发生在事务各阶段时的数据状态。投影、媒体和记录需要共同提交，内存清理及外部引擎重置需在成功后执行。用故障注入检验回滚和重试。 |

`core/session` 的流式回复恢复草稿保存已生成内容，`app/state` 的输入草稿保存用户待发内容。两者的恢复、清理和保留期不同。共享字段只能复用纯值逻辑，禁止互相覆盖。插件生命周期继续通过现有运行时桥接；外部执行引擎的绑定、截断通知和热停用分别从发送、排队和重试入口验证。


## 7. 实施后的职责与复审

| 变化 | 现在由谁决定 | 后续修改入口 |
| --- | --- | --- |
| 会话来源链和真子关系 | `core/session` 定义遍历、判环和 SQLite 投影。通知、侧栏和主舞台决定是否接受归档祖先。 | 新增关系类型时一起检查 `ParentID`、`storedParentID` 和 `DeleteTree`，用分叉、独立插件和真子会话分别验证。 |
| 记录截断 | `core/session` 在一个事务里提交记录、草稿、摘要、上下文和媒体引用。普通撤回、重试与切模型重发复用 `sessionops.truncateHistory`。涉及文件回退时由文件管理器持有撤销锁与失败补偿。 | 四条路径复用 `ApplyTruncatedHistory`，只合并计数、停止原因、更新时间和上下文。新增关联表时加入同一组事务语句，再对最后一条写入做失败注入。 |
| 用户输入 | `state` 负责存储键、快照拷贝、恢复和存活窗格范围。`desktop/windows` 处理窗口间正文和媒体投影，调用方负责通知。 | 普通关闭和归档保存草稿。删除时副窗放弃未提交的输入，分屏收拢只保存存活会话。压缩、撤回从目标窗格读取当前正文与媒体。 |
| 模型选择 | `state` 对目标会话应用项目配置、父级、偏好和目录，`enginecaps` 校验执行引擎。首轮 `CreateWithOptions` 同时写入项目、模型、引擎和思考档位。 | `sessionctl` 将模型和引擎一起提交，档位独立更新。选择与列表读取在 `DBWriter` 排队，读取后发生改选就重新读取，过期刷新回包丢弃。自动标题仅更新未手动编辑的标题。 |
| 切模型重发 | 菜单确认稳定 ID 并记录消息身份。`turnctl` 等待旧轮结束与选择提交，核对当前视图、模型、消息和回填的序号。 | 写入失败或用户已另选模型时保留历史。未绑定模型的旧会话仍允许指定目录中的合法目标。截断成功后重新核对目标，若引擎已移除或启动受阻，原文、图像和文件进入待发队首。 |
| 跨域跳转和装配 | `settings/dialog.OpenProviderSettings` 复用设置离页清理。`wireHosts` 一次性接线，`wire_domains.go` 持有面板回调。输入框四组契约集中在 `composer/entry.go`。 | 会话库的删除、截断订阅返回取消函数。`Runtime.OnClose` 承担应用关闭时的清理，支持热停用的插件还在停用时释放订阅。已经开始执行的回调可完成。 |
| 选择器和组件 | `kit` 共用模型词归一化和跨供应商重名判定。品牌和搜索词由菜单索引持有。按钮、锚点浮层、菜单项和原生滚动直接使用 `ui/atoms/action`、`ui/molecules/overlay`、`ui/atoms/layout`。 | 收藏重复行、失效选项和跟随默认的可选行语义不同，两套行布局各自维护。复制和清空的本地化默认值、跟底策略、编辑器挂载隔离仍由应用层提供。 |
| 响应式和模态 | 窗口根负责公共浮层桥，独立组件单独订阅。`overlay.DialogHost` 负责首绘、续帧、退出和焦点。重试请求一次携带会话与窗格。 | 增加版本输入时用可比较组合值。单纯订阅可分别读取各信号。模态的挂载、导航、遮挡和键盘策略共用窗口归属，仍可独立决定行为。 |
| 环境卡片 | 主壳通过 `desktop/overlays` 宿主拥有注册表，提供器和注册表迁至其 `environment` 子包。Jobs 使用任务、端点和动作投影。 | 本轮按 Jobs 试点收窄依赖。其他提供器仍消费较宽的 `ProviderContext`，共享卡片、Git 和引用基础绘制留在 `state/environment`。 |

### 依赖变化

下表用 `scripts/ci/lib/check_imports.py` 的三平台生产包并集对照 `df8a437d` 和合入 `02654c66` 后的工作区。仅统计从 `internal/app` 各包出发的直接导入，每对包计一次。`check-fast` 同时检查实际引用与白名单中的过期边。

| 被引用的包或层 | 基线 | 实施后 | 对后续变更的意义 |
| --- | ---: | ---: | --- |
| `chat/modelmenu` | 7 | 3 | `sessionctl`、`turnctl`、`turnhost`、`turnhost/sessionops` 可以独立调整执行策略。 |
| `sidebar/sessions` | 7 | 5 | `turnhost` 和 `turnhost/sessionops` 在撤回后只合并历史字段。 |
| 环境提供器注册表 | 3 | 1 | 注册表从 `state/environment/registry` 移到 `desktop/overlays/environment`，由父包独占。 |
| `state`、`state/kit`、`state/anim` | 58、57、28 | 58、57、28 | 共享状态依赖面仍然很大。后续应优先限制调用方可改写的字段。 |
| 整个 `internal/ui` | 410 | 457 | 包含远端附件与视图重构新增的依赖。删除无行为转发后，组件消费者直接依赖原语。修改公共组件签名会触及更多包。 |

### 复审结论与边界

- **按变化原因决定是否增加共享入口**。`state/prefs` 直接使用 `tokens/theme` 的颜色解析。多窗编辑器仍需要挂载隔离和副本同步，继续由 `kit` 管理。审核面板与拉取请求的 Diff 分别保留可分栏条件和业务设置，版本与主题完整参与比较。
- **聚合状态仍有成本**。会话查询复用已有 `state.App` 和目标会话快照，项目覆盖通过装配函数提供。该选择减少了反向依赖和跨域转发，仍需在主线程读取。异步任务只接收已确定的会话、模型和参数。今后若后台也需要独立查询，再按实际调用场景抽取值对象。
- **界面体验有明确验收范围**。支持简体中文、英文和窄抽屉中的自定义导航。标题宽度按实际渲染字体测量并缓存，切页按固定槽位布局。强调与危险实底按钮按各自背景计算前景。皮肤指定前景满足 4.5∶1 时沿用，否则择优取黑或白。透明底先合成到 Shell，悬停和按下分别向提高对比度的一侧混合 10% 和 20%。长按拖拽和特殊命中区保留独立实现。
- **测试范围**。回归证据按阶段记录在 [实施清单](ui-architecture-todo.md)。包测试与无头交互验证都属于工程验证。原生桌面观测覆盖当前平台指定入口，其他平台的导入检查只能证明静态依赖关系。
