# 内置浏览器可视化自动化与插件可控化规格

本文档定义 Plume 内置浏览器插件（`plume.browser`）的可视化自动化交互、操作期间独占锁定、批量流水线提速、对话流实时播报以及热停用（不可卸载、可禁用）的完整产品与技术规格。

---

## 1. 产品目标与核心定位

当用户要求 AI 在网页中完成一项任务（访问站点、检索后台、填表、点击、验证页面效果等）时：

1. **内置优先**：在内置浏览器插件启用状态下，AI 优先通过内置浏览器执行任务。用户可在右侧浏览器面板查看操作过程。
2. **可见的虚拟光标**：在网页顶层隔离层中渲染专属 AI 虚拟光标，随点击、悬停、移动、输入、拖拽、滚动平滑滑行并给出清晰反馈，绝不抢占系统物理鼠标与窗口焦点。
3. **操作期间双层锁定与安全兜底**：AI 接管浏览器执行期间，用户暂时无法误操作网页与当前浏览器工具栏，直到 AI 操作完毕自动恢复控制；同时提供一键“停止 AI 并接管”以及遇到登录/验证码墙时自动临时解锁等 5 类防卡死兜底。
4. **迅速连贯的操作体验**：支持单次下发多步流水线（`steps`）与智能条件等待（`wait_for`），消除热路径重复通信损耗，兼顾清晰轨迹与快速完成。
5. **对话流专属浏览器图标与实时播报**：聊天上下文中将 5 个浏览器工具统一归类，配备明暗双主题彩色浏览器徽标，运行期流光播报当前步骤，完成后自动聚合成简洁摘要胶囊并支持直达右侧浏览器面板。
6. **内置不可卸载、可随时停用**：`plume.browser` 保持内置插件身份（默认启用、无卸载入口），开放 `CanDisable: true` 支持在「设置 › 插件」热停用与热恢复。

---

## 2. 插件身份与热启停契约

- **插件标识**：`plume.browser`（L1 纯领域层位于 `internal/plugin/builtin/web/browser/`，L3 桌面宿主适配器位于 `internal/app/shell/builtin/web/browser/`）。
- **Manifest 策略**：`DefaultEnabled: true`、`CanDisable: true`、来源为 `SourceBuiltin`（不可卸载，设置页展示启停开关）。
- **停用（Disabled）退场闭环**：
  1. 触发 `Deactivate()`：取消插件运行上下文、停止 Chrome Cookie 同步与元素检查轮询、销毁全部会话的 WebView 句柄并吊销 `plume-local://` 令牌、释放所有会话操作锁态。
  2. 同步关闭主窗与独立窗中已打开的 `browser` 类型面板标签，刷新面板持久化状态。
  3. Agent 工具注册表下线 `browser_open` / `browser_act` / `browser_tabs` / `browser_viewport` / `browser_screenshot` 及优先使用内置浏览器的系统提示词钩子。
  4. 联网搜索与页面抓取自动解绑 WebView 渲染后端（回落至常规 HTTP 抓取）；聊天内点击外链自动回落至系统默认浏览器。
- **重新启用（Enabled）**：热激活工具、钩子、面板贡献与外链分流，无需重启应用。

---

## 3. AI 优先调度与自动展板联动

- **系统提示词引导（`internal/plugin/builtin/web/browser/skill_browser.md`）**：
  - 仅在 `plume.browser` 启用时注入；明确指示 AI 在处理需要打开网页、登录查看、点击表单、验证前端渲染或交互的请求时，优先使用内置浏览器，而非退回命令行抓取或要求用户手工点击。
  - 引导 AI 对连续确定动作优先组合 `browser_act(steps: [...])` 与 `wait_for`，减少大模型往返等待。
- **自动展板规则**：
  - 当前会话的 AI 打开或操作网页时，若右侧面板已收起或停留在起始页，宿主自动展开浏览器。用户正在查看其他面板时，浏览器在后台打开。已有独立浏览器弹窗时，宿主直接刷新弹窗。
  - 用户主动关闭浏览器面板后，本轮后续操作只刷新网页状态。
  - 后台非当前活跃会话的 AI 操作不强行切换或抢占主窗当前正在查看的会话面板。
- `browser_open` 接收 `{"url":"https://example.com","viewport":"mobile"}` 时，插件将视口转换为 `WebBrowserOpenRequest` 的可选字段 `"viewport":{"preset":"mobile"}`。宿主先应用 390 × 844 的移动视口，再读取首份快照。省略该字段时沿用标签页或宿主的默认视口。
- 地址栏和 `/open` 提交关键词时，浏览器使用起始页当前选中的搜索引擎，包括用户添加的自定义模板。

---

## 4. 网页内虚拟光标与事件兼容性

全部网页内视觉层与 DOM 自动化桥接通过独立内嵌脚本（`preload_overlay.js` + `preload.js`）在 WebView 初始化时注入（`PreloadAllFrames: true`）：

- **Shadow DOM 样式隔离**：虚拟光标、双环点击波纹、防误触拦截罩与元素选取柔光选框统一挂载于封闭 Shadow DOM 根节点（`z-index: 2147483647`），不受宿主网页 CSS 干扰，也不污染宿主 DOM 查询与正文提取；自动检测浅色页/深色页背景并反色适配。
- **自然圆润虚拟光标与思考态切换**：
  - **操作态**：圆润饱满的深黑/纯白描边（深色页自动反色为柔和银灰）无尾柄矢量指针，并排居中随行一枚全圆角深炭黑（深色页自动反色为浅灰白）短文案胶囊，贴近视口边缘自动翻边防截断；
  - **思考态**：页面加载完成或两轮工具调用思考间隙，指针平滑淡变为 **2×2 四圆点呼吸脉冲阵列**，随行胶囊实时递增 `思考中 (Xs)…` / `Thinking (Xs)…`，不再僵停；
  - **自然滑行与轻盈点击反馈**：无任何虚线或轨迹划线，通过 `requestAnimationFrame` 二次贝塞尔轻微弧度缓入缓出滑向目标；点击瞬间呈现光标轻按回弹与通透双环淡蓝紫涟漪波纹；
  - **元素选取（Inspect）同步升级**：网页内选取框托管于封闭 Shadow DOM，具备 `1.5px` 柔和描边、`6px` 圆角、平滑尺寸/位置追踪微动效、紧凑防溢出元素尺寸标签与点击选中轻脉冲；面板内去掉冗长原始 HTML 源码块与厚重徽标，统一改为底部居中单行轻盈圆角浮囊。
- **动作集扩展与现代框架兼容**：
  - `browser_act` 扩展支持 `move`、`drag`、`wait_for` 与批量 `steps`；
  - `hover` / `move` / `click` / `drag` 派发完整 `pointer*` 与 `mouse*` 事件链（含坐标、按键与冒泡标志）；
  - `type` 使用原生 `HTMLInputElement.prototype` / `HTMLTextAreaElement.prototype` 的 `value` setter 与 `contenteditable` 兼容写入，触发 `InputEvent`、`input` 与 `change`，适配 React / Vue 受控表单；
  - `press` 补充常见按键默认行为（如输入框内 `Enter` 触发表单提交、`Escape` 失焦）。

---

## 5. 操作期间双层锁定与 5 类防卡死自动解锁

### 5.1 锁定状态模型（按会话隔离）

- 领域层 `Manager` 为每个会话维护 `AgentLockState`（`Locked bool`、`TabID string`、`ActionLabel string`、`StepIndex int`、`StepTotal int`、`UpdatedAt time.Time`），全程由 `m.mu` 保护，锁内严禁调用 `PageHandle`，状态变更回调异步通知 UI 与目标页面。

### 5.2 双层防误触拦截

1. **网页内隔离拦截层（WebView 内）**：
   - 锁定时开启全视口透明防误触拦截罩（不叠灰膜、不加厚重蓝框或重复顶条），在捕获阶段静默屏蔽物理点击、右键菜单、滚轮、拖拽、文字选中与键盘输入；
   - 状态信息完全收束于光标随行药丸胶囊（操作态简短动作 / 思考态实时计时），保持网页画面极致清爽通透；
   - AI 内部执行 `elementFromPoint` 命中与事件派发时毫秒级穿透遮罩本身，确保精准命中底层目标而不误伤遮挡检测逻辑。
2. **浏览器外壳工具栏锁定与底部极简「停止」胶囊（MyGo 原生壳层）**：
   - 顶部工具栏保持单行干净无额外横幅；会话锁定时，地址栏、前进、后退、刷新、新建/切换/关闭标签、视口预设、元素检查、开发者工具与外部打开按钮统一柔和置灰禁用；
   - 浏览器视口底部正中平滑浮起一枚极简红底全圆角胶囊 **「■ 停止」**（带柔和浮起投影与弹入淡出微动效，一键调用会话停止回调中断当前轮次并瞬间解锁）；
   - Plume 主窗口聊天滚动、切换其他会话与停止按钮始终保持完全可用。

### 5.3 5 种强制自动解锁时机（零永久锁死）

1. **本轮 AI 正常完成**：`EventTurnFinished` 触发自动释放锁态并同步解除网页遮罩与工具栏禁用。
2. **停止 / 取消 / 异常终止**：`ctx.Done()`、用户点击「停止并接管」或工具链路中止时立即解锁。
3. **触发登录墙 / 验证墙（`wall: "sign-in" | "verification"`）**：检测到需要人工登录或通过人机验证时，**自动临时解锁**并清除网页拦截罩，方便用户直接在内置浏览器里输入凭据或完成验证。
4. **关闭标签 / 删除会话**：`CloseTab` 或 `OnSessionDeleted` 时同步清理对应会话/标签锁态。
5. **停用插件**：`Deactivate` 时全量清理锁态并销毁句柄。

---

## 6. 迅速连贯操作提速机制

- **批量动作流水线（`browser_act.steps`）**：
  - 支持在一次 `browser_act` 调用中传入有序动作数组 `steps`（每项包含 `action`、`selector`、`text`、`x`、`y`、`toX`、`toY`、`toSelector`、`dx`、`dy`、`key`、`waitMs`、`timeoutMs`、`label`、`state` 等），顺序执行；
  - 每步完成后即时更新锁定状态条与虚拟光标目标；遇元素缺失、遮挡、未审批跨源跳转或触发验证墙即刻停步，精确返回已完成步数、失败步索引及现场快照。
- **智能条件等待（`wait_for`）**：
  - 支持等待 `selector` 出现/消失（`state: "visible" | "hidden" | "attached" | "detached"`）或页面包含指定 `text`，50ms 级轮询（上限 10 秒），条件就绪瞬间推进下一步。
- **热路径减耗**：
  - `mygoPage.SetAgentMode` 与锁态同步支持脏状态去重，避免每次 `ResolveHandle` 无条件多走一次 `pg.EvalContext` 跨线程往返；
  - `WaitStable` 在页面已停止加载且出现实质内容后缩短稳定确认窗口（连续 2 次 80ms 一致即可快速放行），减少动态网页空等。

---

## 7. 聊天上下文专属浏览器图标与实时聚合胶囊

- **专属彩色浏览器图标**：在 `internal/ui/tokens/icons/brand_badges.go` 新增明暗双主题 `BadgeBrowser`（圆润罗盘/浏览器窗体配色），并在 `internal/app/chat/tools/` 中将 5 个 `browser_*` 工具统一映射至 `icons.Compass` 与 `BadgeBrowser`（打开知名站点时保留站点徽标识别）。
- **单步人话实时播报**：
  - `browser_open`：`正在打开 example.com` / `打开了 example.com`
  - `browser_act`：按具体动作展示“正在点击「按钮名」”“正在输入「内容」”（涉及密码选择器或敏感字段自动脱敏为“正在输入密码”）“正在悬停… ”“正在拖拽…”“正在向下滚动页面”“正在等待页面元素就绪”“正在读取页面内容”“正在连续操作浏览器（N 步）”
  - `browser_tabs` / `browser_viewport` / `browser_screenshot`：分别展示标签管理、视口调整与截取页面文案。
- **多步自动聚合成单一胶囊**：
  - 将 5 个 `browser_*` 归入同一 `"browser"` 分类，使连续的打开、输入、点击、滚动、截图自动聚合为一颗可展开胶囊；
  - 运行中胶囊头实时流光滚动展示当前动作；完成后折叠为“浏览器操作 N 步”（如命中同一站点则附带站点徽标与来源信息），展开后逐行查看步骤详情，并可点击快捷按钮直达右侧内置浏览器面板。

---

## 8. 工程分层落点与验证门禁

- **分层落点（严守单包 ≤ 12 生产 `.go` 文件、单文件 ≤ 650 行与零横向跨域依赖）**：
  - L1 领域层：`internal/plugin/builtin/web/browser/`（`driver.go`、`manager.go`、`manager_ops.go`、`tools_schema.go`、`tools.go`、`skill_browser.md`）
  - L2 图标与本地化：`internal/ui/tokens/icons/brand_badges.go`、`internal/infra/locales/{zh-Hans,en}.json`（重新生成 `catalog_gen.go`）
  - L3 浏览器插件宿主：`internal/app/shell/builtin/web/browser/`（`plugin.go`、`panel.go`、`toolbar.go`、`commands.go`、`inspect_card.go`、`mygo_page.go`、`mygo_page_guard.go`、`preload.go`、`preload.js`、`preload_overlay.js`）与 `internal/app/shell/builtin/register.go`
  - L3 对话流工具展示：`internal/app/chat/tools/`（`chat_tools.go`、`chat_tools_label.go`、`chat_tools_diff.go`、`chat_tools_highlight.go`、`chat_tools_group.go`、`entry.go`）与 `internal/app/shell/wire*.go`（注入打开浏览器面板回调）
- **验证档位**：
  - L2 跨大域验证：`make check-fast`、`make test`、`make race-changed`、`make check-sdk`、`GOWORK=off CGO_ENABLED=0 go tool mygo i18n check`；
  - 专项回归测试：热停用与热恢复、5 类自动解锁不死锁、工具栏锁定态、`steps` 批量执行与遮挡短路、对话流浏览器图标与聚合胶囊渲染；
  - 零干扰后台 E2E（`-tags=e2e` + `scripts/e2e/bg_driver.py`）与截图核验，随后 `make build` 更新本地运行中的 `Plume.app`。
