// about_release_notes.go 为「设置 › 关于」页提供当前版本更新日志的按语言切分与常驻展示卡片。
package storage

import (
	"regexp"
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state/kit"
	"plume/internal/infra/locales"
	"plume/internal/ui/engines/markdown"
	"plume/internal/ui/tokens/markdownstyle"
	"plume/internal/ui/tokens/theme"
)

var aboutEmbeddedNotes = map[string]string{
	"0.3.9": `<!-- lang:zh-Hans -->
### 对话界面垂直对齐与视觉细节修复
- **工具摘要胶囊与工具行光学居中**：修复工具调用胶囊与单条工具行内文字相对图标和容器整体偏下的问题，按当前字体的真实行框度量自动居中，并规整胶囊高度消除亚像素偏移。
- **增删行统计符号对齐**：调整工具胶囊句尾 ` + "`+N`" + ` / ` + "`−N`" + ` 中加减号的垂直位置，与同行数字保持同一视觉中线，不再下沉。
- **工具品牌徽章统一圆径与居中**：修复右侧重叠彩色徽章外框内空不足导致的整体下沉，并将全部工具品牌徽章统一为一致的正圆口径与居中重心。
- **正文行内文件引用图标对齐**：修正对话正文中文件链接左侧文档小图标的基线偏移，与同行中英文视觉中线齐平。

<!-- lang:en -->
### Chat Vertical Alignment & Visual Polish
- **Tool summary pill & row optical centering**: Fixed summary pill and tool-row labels sitting lower than adjacent icons by computing optical vertical alignment from active font metrics and snapping pill heights to integer pixels.
- **Diff sign alignment**: Aligned ` + "`+N`" + ` and ` + "`−N`" + ` signs vertically with their digits in tool call summaries without inflating line height.
- **Uniform circular tool badges**: Fixed overflow-induced downward shift in overlapping tool brand badge frames and standardized all tool badges to a consistent circular footprint and centered geometry.
- **Inline file-link icon alignment**: Adjusted inline file reference icon baseline offsets in chat Markdown so icons align cleanly with surrounding Latin and CJK text.`,
	"0.3.8": `<!-- lang:zh-Hans -->
### 插件安全与扩展能力
- **插件协议升级至 v2.6**：支持插件仅观察自身归属会话（` + "`owned`" + ` 作用域）并收紧多会话协作权限边界，提升第三方与内置扩展运行隔离性。
- **插件页面与侧栏完善**：补齐外部声明式侧栏视图自动挂载、页面卸载前状态落盘与更多扩展图标，减少插件页面切换丢状态问题。

### 工作树与交互稳定性
- **独立工作树安全边界**：要求在独立工作树中运行的会话，若检出失败不再静默回退到主工作目录，避免误改主分支文件。
- **插件页面逐出防卡顿**：将后台插件页面逐出前的落盘握手移至异步执行，消除关闭或切换页面时对主界面的阻塞。
- **会话与窗口状态收敛**：统一会话列表并发写入边界与多窗口、面板及资源回收清理链路，减少边界竞态与状态残留。

<!-- lang:en -->
### Plugin Security & Extensions
- **Plugin API v2.6**: Added ` + "`owned`" + ` session observation scopes and stricter multi-session permission boundaries to improve isolation across built-in and external plugins.
- **Plugin views & sidebars**: Added automatic mounting for external declarative page sidebars, pre-unmount state flushing, and additional extension icons to prevent lost view state when switching pages.

### Worktrees & Runtime Stability
- **Strict worktree isolation**: Sessions that require an isolated Git worktree no longer silently fall back to the main working directory when checkout fails, protecting files on the main workspace.
- **Non-blocking page eviction**: Moved plugin page pre-unmount flush handshakes off the UI thread so evicting or closing views never stalls the main interface.
- **Session & window state convergence**: Unified session-list write boundaries and multi-window/panel cleanup paths to eliminate edge-case races and leftover state.`,
	"0.3.7": `<!-- lang:zh-Hans -->
### 文档预览与界面体验
- **Word / PPT 预览升级**：全面提升 Word 与 PPT 预览排版保真度（主题色、样式、合并表格、图形与分页），长文档支持按视口懒渲染。
- **已归档聊天分组折叠**：「设置 › 已归档」支持按项目分组折叠与滚动贴顶标题栏，便于浏览大量历史会话。
- **外观体系与插件宿主整合**：移除旧版内置换肤工坊，统一收敛至新版外观底座（含全通道 WCAG 对比度校验、冷启动快照与壁纸协调），并完成主壳组合根收敛与插件五宿主拆分。
- **内置浏览器细节优化**：修复内置浏览器地址栏聚焦同步问题，补齐缩放按钮无障碍标签。

### 对话稳定性与定时任务修复
- **插话与撤销发送防丢**：修复外部引擎已受理插话在本地保存失败后重开消失或残留队列复活的问题，启动与重开会话自动原子对账恢复；修复文件撤销期间发送消息丢失草稿与队首任务的问题。
- **首轮停止与草稿隔离**：修复新对话首轮绑定会话时停止卡在生成中或失效接管迟发的问题；修复清空独立会话窗输入后残留草稿冲掉下次发送的问题；收紧发送时面板与浏览器上下文脱敏。
- **定时任务与配置迁移**：定时任务绑定单次执行代次，防止同会话追问覆盖调度结果并修复误报运行态；延后清理旧版插件设置，避免启动中断或部分失败导致配置丢失。
- **并发与同步修复**：修复目录变更时的 MCP 同步竞态、侧聊默认模型并发回写与删除会话时的冗余派发。

<!-- lang:en -->
### Document Preview & UI Experience
- **Word & PPT preview upgrades**: Improved layout fidelity for Word and PowerPoint previews (theme colors, styles, merged tables, shapes, and pagination) with viewport-based lazy rendering for long documents.
- **Collapsible archived groups**: Added per-project collapsible groups and sticky headers in **Settings › Archived** for easier browsing.
- **Unified appearance & plugin hosts**: Replaced the legacy built-in Skin Studio with a streamlined appearance core (WCAG contrast checks, cold-start snapshots, and wallpaper coordination), and split the shell into focused plugin hosts.
- **In-app browser polish**: Fixed address-bar focus synchronization and added accessibility labels for zoom buttons.

### Chat Stability & Scheduled Tasks
- **Protected steered messages & undo sends**: Preserved external-engine accepted steer messages when local persistence fails and reconciled them on startup or reopen; fixed losing drafts or queued head items while reverting files.
- **First-turn stop & draft isolation**: Fixed stopping during first-turn session binding getting stuck or firing stale handoffs; fixed cleared detached-window inputs being overwritten by stale drafts; tightened panel and browser context redaction on send.
- **Scheduled tasks & settings migration**: Bound each scheduled run to a single execution generation so follow-up messages never overwrite run results, fixed stale running states, and deferred legacy plugin-setting cleanup to prevent config loss.
- **Concurrency fixes**: Resolved MCP sync races on directory changes, concurrent default-model writes in side chat, and redundant dispatches when deleting sessions.`,
	"0.3.6": `<!-- lang:zh-Hans -->
### 阅读排版与 Markdown 渲染
- **新增「设置 › 阅读排版」**：内置通透（默认）、清雅、纯净、紧凑与自定义 5 套预设，支持实时浅/深与三场景预览、拖动草稿预览及折叠进阶参数。
- **全站统一排版与暖底保护**：统一接入对话、文档、气泡、思考区与更新日志；暖色皮肤行内代码按前景柔化并保障 >= 4.5:1 合成对比度。
- **代码块风格与外观收口**：支持顶栏卡片、悬浮极简、无框轻底、终端风格及空语言藏顶栏；「外观」页收口行内代码项并保留快捷入口。
- **换肤工坊与 AI 提示词**：皮肤清单新增可选 markdown 排版建议字段，补齐代码合成对比度校验、12 套内置皮肤微调与 AI 换肤提示词升级。

### 交互修复
- **更新浮层防误触**：下载中与已暂停态左侧按钮改为轻权重「关闭」，仅收起浮层不中断下载；取消下载保留在「设置 › 关于」与更新弹窗。
- **修复新发消息按钮消失**：新发用户消息落盘回填序号后，撤销、编辑与分支操作按钮原地响应式出现，不再需要切换会话或重启。

<!-- lang:en -->
### Reading & Markdown Typography
- **Reading & Typography settings**: Added 5 presets (Airy, Crisp, Minimal, Compact, Custom) with live preview, draft dragging, and advanced controls.
- **Unified rendering & contrast guard**: Unified chat, docs, bubbles, thinking, and release notes with warm-canvas tint softening and >= 4.5:1 contrast.
- **Code block styles & Appearance**: Added Card, Floating, Borderless, and Terminal styles; moved inline code styling behind a shortcut in Appearance.
- **Skin Studio & AI prompts**: Added optional markdown suggestions in skin manifests, code-token contrast checks, preset tuning, and updated AI prompts.

### Interaction Fixes
- **Safer update popover**: Changed Downloading/Paused popover cancel to a subtle Close button that keeps downloads running; cancel stays in About/dialog.
- **New message actions fix**: Revert, edit, and fork buttons now mount reactively after a newly sent user message persists its sequence number.`,
	"0.3.5": `<!-- lang:zh-Hans -->
### 更新胶囊与顶栏布局优化
- **自然宽度与紧凑文案**：取消顶栏更新胶囊的固定底宽，改为由图标与文字自然撑开并保持右缘贴齐；下载态文案升级为「下载中 65%」，搭配等宽数字彻底消除左右大片空白与刷新抖动。
- **右侧面板展开跟随主区**：macOS 下展开或拖拽右侧面板时，更新胶囊平滑跟随主对话区顶行最右端并停在竖直分隔线紧左侧，完整释放面板标签栏空间；面板最大化时自动回落至右上角开关紧左侧，布局变化时自动收起已展开浮层且不再误触发重开冷却。

### SSH 主机导入修复
- **修复导入本机 ~/.ssh/config 无反应**：修复结构化导入误跳过无明文密码主机（auto / key / agent）与漏传认证方式、私钥路径、口令及跳板机字段的问题，并补齐公式注入校验。
- **完善反馈与清理重复按钮**：接通宿主 Toast 提示与防连点状态，导入成功、无新主机、跳过或报错均给出清晰反馈（同步修复工作区错误未渲染的问题）；移除 SSH 侧栏空状态中多余的第二个「导入本机 ~/.ssh/config」按钮。

<!-- lang:en -->
### Update Pill & Top-Bar Polish
- **Natural width & compact copy**: Removed the fixed minimum width on the header update pill so it hugs its icon and text cleanly while staying right-aligned. Downloading now reads **Updating 65%** with tabular numerals, eliminating excess blank padding and jitter.
- **Follows main stage when panel opens**: On macOS, opening or resizing the right panel keeps the pill anchored to the trailing edge of the main chat top bar right beside the vertical divider, freeing panel tab space. Maximizing moves it back beside the toggle button, and open popovers dismiss without reopen cooldown.

### SSH Config Import Fixes
- **Fixed silent ~/.ssh/config import**: Stopped skipping passwordless hosts (auto / key / agent) during structured import, preserved auth type, key path, passphrase, and jump host fields, and extended formula-injection checks.
- **Clear feedback & cleaner empty state**: Wired toast feedback and double-click guards for import success, empty/skipped results, and errors (surfacing previously hidden workspace errors), and removed the duplicate **Import local ~/.ssh/config** button from the empty sidebar state.`,
	"0.3.4": `<!-- lang:zh-Hans -->
### 插件运行与外部引擎升级
- **单轨受控启动与干净升级**：外部插件统一收口至受控启动链路，按插件短名命名运行副本并自动清理升级遗留旧文件；模型目录改为首次安装拉取后按需手动刷新，避免后台反复探测。
- **外部引擎续聊与生命周期加固**：续聊时精准补发未受理的用户消息与附件且不重复生成气泡，隔离告警事件避免干扰续跑判断；完善插件启停、页面关闭与设备服务回收隔离，修复插件详情页首次打开配置与引擎区不刷新问题。

### 阅读排版与日常修复
- **全宽代码块顶栏与全套皮肤对比度**：优化行内代码胶囊比例、全宽代码块轻顶栏及全部内置皮肤字色对比度；精简「设置 › 关于」页，移除冗余运行环境展示项。
- **定时任务与内置浏览器修复**：统一定时任务调度规则与周期锚点，批量核对会话存在性并消除重复刷新；修复 macOS Chrome v124+ 未分区 Cookie 误判为分区导致同步为 0 的问题。

<!-- lang:en -->
### Plugin Runtime & External Engines
- **Unified controlled launch & clean upgrades**: Consolidated external plugins onto a single controlled launch path with short-name staging binaries and automatic stale-copy cleanup; engine model catalogs now load on first install and refresh manually on demand.
- **Resilient continuation & lifecycle isolation**: Continuation accurately replays unaccepted user prompts and attachments without duplicating bubbles while isolating warning events; hardened plugin/view/device teardown isolation and fixed external plugin detail tabs not refreshing on first open.

### Typography & Everyday Fixes
- **Full-width code block headers & skin contrast**: Refined inline code capsule proportions, full-width code block top bars, and text contrast across all built-in skins; simplified **Settings › About** by removing redundant runtime environment rows.
- **Scheduled tasks & in-app browser fixes**: Unified scheduled task rules and period anchors with batched session existence checks to eliminate redundant refreshes; fixed macOS Chrome v124+ unpartitioned cookies being misclassified as partitioned and syncing zero entries.`,
	"0.3.3": `<!-- lang:zh-Hans -->
### 更新交互与视觉精简
- **唯一更新入口**：移除侧栏左下角重复的「应用更新」圆钮，统一收敛至顶栏右上角更新胶囊与「设置 › 关于」。
- **胶囊稳宽与点击弹出**：取消按压缩放与悬停自动弹浮层，改为悬停柔和反馈与原生提示气泡、点击展开浮层（点下载后自动收起）；同语言同版本五态恒定宽度，数字刷新零抖动。
- **极简浮层与单行排版**：去除重复标题与冗余灰底横条，保留顶行版本演进与右齐「查看更新日志」；下载/暂停态采用细进度条与严格单行紧凑进度及操作按钮，长数字亦不换行。
- **顶栏防遮挡与深色对比度**：全平台顶栏加装外层裁剪护栏，消除分屏与面板展开下的双倍留白；优化双主题全态胶囊混色与深色进度条底槽，确保全态清晰易读。

### 发版流水线与下载指引
- **六平台 CI/CD 提速**：拆分轻量规划节点让三端打包与校验并行，macOS 双架构统一使用 Apple Silicon 运行器并复用预编译差分工具，移除冗余 zip 包并并行生成 DMG 与 OTA 产物。
- **新版 Release 下载指南**：按实际产物动态生成中英直链下载表、真实文件体积、系统架构识别方法与独立双语更新日志，同时保持 OTA 清单文案纯净。

<!-- lang:en -->
### Update UI & Visual Polish
- **Single update entry**: Removed the duplicate bottom-left sidebar update button, keeping the top-right update pill and **Settings › About** as the only entry points.
- **Stable-width pill & click-to-open**: Removed press scaling and hover-triggered popovers; hovering shows subtle tint feedback and a native tooltip while clicking toggles the popover (auto-closing on download). Width stays locked across all five states with tabular numerals.
- **Minimal single-line popover**: Dropped the redundant heading and gray banner, aligning **Release notes** flush with actions below. Downloading and paused states use a slim bar above a strict single-line transfer summary and buttons with zero wrapping.
- **Top-bar clipping & dark contrast**: Added structural clipping across macOS, Windows, and Linux headers, fixed double right padding in split/panel views, and tuned Oklab pill colors plus dark progress tracks for clear contrast across every state.

### Release Pipeline & Download Guide
- **Faster 6-platform CI/CD**: Split a lightweight plan job so builds run in parallel with verification, moved both macOS architectures to Apple Silicon runners with a prebuilt delta tool, removed redundant zip archives, and parallelized DMG and OTA generation.
- **Dynamic Release download guide**: Renders bilingual direct-download tables with verified file sizes, OS architecture tips, and split changelogs from actual artifacts while keeping OTA manifest notes clean.`,
	"0.3.2": `<!-- lang:zh-Hans -->
### 在线更新体验升级
- **顶栏更新胶囊与实时进度浮层**：下载态精简为轻量进度底槽与实时百分比（如 ` + "`42%`" + `），鼠标悬停胶囊即刻展开进度浮层，跨入浮层平滑保活不闪关；点击可固定展开以便暂停、继续或查看更新日志。
- **统一「重启后更新」与二次确认保护**：更新就绪后全站入口统一展示「重启后更新」，点击前必须经过二次确认弹窗；若检测到正在运行的 AI 对话、后台任务或活跃终端，会醒目提醒避免误中断。
- **标准 Markdown 更新日志**：独立更新弹窗与「设置 › 关于」页面全面升级为原生 Markdown 渲染，支持小标题、加粗、列表、行内代码与外链点击，并同步推送完整双语更新说明。

### 网络与细节优化
- **系统代理与弱网自愈**：OTA 检查与下载自动继承 macOS / Windows 系统代理设置，遇瞬时网络波动或失效代理时自动重试与安全直连回落；底层超时及网络报错统一转为清晰友好的中文提示。
- **设置页去重**：修复「设置 › 关于」检查更新时左侧版本号与右侧按钮同时显示「检查中」的重复提示。

<!-- lang:en -->
### Update Experience Upgrades
- **Top-bar update pill & live hover progress**: Downloading now shows a compact progress fill with live percentage (e.g. ` + "`42%`" + `). Hovering the pill smoothly opens the progress popover with a hover bridge so moving into the popover never flickers closed; clicking pins it for pause, resume, or changelog access.
- **Unified "Restart to Update" with confirmation guard**: Ready-to-apply actions across the app now consistently say **Restart to Update** and always ask for confirmation first, warning clearly when an active AI turn, background job, or live terminal is running.
- **Native Markdown release notes**: Both the standalone update dialog and **Settings › About** now render release notes with Plume's native Markdown engine (headings, bold, lists, inline code, and clickable links), backed by full bilingual release notes in OTA manifests.

### Networking & Polish
- **System proxy & resilient retries**: OTA manifest checks and downloads automatically follow macOS / Windows system proxy settings, retry transient failures, and safely fall back to direct connections when a stale proxy fails, while translating raw network/timeout errors into clear user-friendly messages.
- **About page cleanup**: Removed the duplicate "Checking for updates..." subtitle next to the version label while the button already indicates progress.`,
	"0.3.1": `<!-- lang:zh-Hans -->
- 跨平台 OTA 二进制增量更新与顶栏极简更新胶囊：macOS / Windows / Linux 全端接入 Ed25519 验签差分更新、断点续传与失败自动降级全量包，主窗口顶栏新增克制主题色更新胶囊与 320px 轻浮层（覆盖发现新版本、实时进度底槽、暂停/继续、失败一键重试与重启应用全态）。
- SSH 远程主机管理生产级升级：支持一键导入本机 ~/.ssh/config、四类认证与跳板机测试连接、双端 ssh-agent 与保活终端、SFTP 增强传输与 AI 运维助手 ssh_connect 闭环体验。
- 「自定义侧栏导航」浮层重做：取消静息态杂乱操作图标，升级为原位三区原生指针拖拽排序（顶部固定 / 快捷入口 / 更多）与键盘微调，并打磨全站深色柔和 Tooltip。
- 嵌入式审批/问答卡、流式特效崩溃与 Windows 沙箱加固：根治嵌入式窄侧栏多行审批/问答卡高度自激震荡跳动，修复 Pixel trail / Decode 流式文字特效遇 Markdown 标题时的主线程崩溃并新增 crash.log 崩溃堆栈落盘，完善 Windows 沙箱与完全访问免打扰体验。

<!-- lang:en -->
- Cross-platform signed delta OTA & header update pill: Ed25519-verified binary delta patching, resumable HTTP Range downloads, automatic full-archive fallback, and a restrained top-bar update pill with a 320px popover (available, live progress fill, pause/resume, error retry, and relaunch).
- Production-grade SSH host management: one-click ~/.ssh/config import, four auth modes with jump-host connection testing, cross-platform ssh-agent & keepalive terminals, SFTP enhancements, and AI ops assistant ssh_connect integration.
- Redesigned "Customize Sidebar" popover: clean idle rows without button clutter, native three-zone drag-and-drop reordering (Pinned / Shortcuts / More) with keyboard controls, and refined dark-surface tooltips.
- Stability & Windows sandbox hardening: eliminated approval/ask card height ping-pong in embedded child panes, fixed main-thread crash when rendering headings with Pixel trail / Decode stream effects plus crash.log persistence, and hardened Windows sandbox & Full Access workflows.`,
	"0.3.0": `<!-- lang:zh-Hans -->
- 全站滑块丝滑重构与全新「设置 › 交互动效」页：拖动滑块按像素连续跟手且拖动期零落盘，默认升级为原位零跳动的「清透」统一动效方案（内置清透/轻息/聚焦/瞬切 + 自定义），内置可互动微型工作台并支持皮肤插件声明推荐动效。
- 插件安全执行与多引擎协作升级：新增可信来源插件直跑授信与宿主统一权限裁决，补齐直跑登录环境、Plan 同会话续跑与协作模型覆盖，消除外部插件超限自激卡死并优化引擎目录缓存。
- 切页与阅读体验全面打磨：重设计骨架屏五态宽限交接与跨切页视图缓存，优化助手回复 Markdown 段落、标题、行内代码与表格排版，修正系统深色与自定义深色外圈层次。
- 对话流与浮层交互修复：优化浮动审批卡为纯浮层、消除空辅助槽虚占高与流式跟底滑行重置、修复灯箱左右切图重影与贴底展开折叠块标题跳动。

<!-- lang:en -->
- Silky sliders & new "Settings › Interaction Motion" page: pixel-smooth slider dragging with zero disk writes mid-drag, unified zero-jump "Clear" default motion preset (Clear / Breathe / Focus / Instant + Custom), live interactive mini-workspace preview, and declarative motion suggestions for skin plugins.
- Plugin trust & multi-engine collaboration upgrades: trusted direct-execution approval with unified host permission governance, direct-run login environment support, same-session Plan continuation, collab model overrides, runaway plugin loop protection, and optimized engine catalog caching.
- Smoother navigation & reading typography: redesigned five-state skeleton handoff with cross-page view caching, refined Markdown paragraph/heading/inline-code/table styling, and calibrated light/dark outer chrome contrast.
- Chat stream & overlay fixes: pure-overlay floating approval cards, eliminated empty auxiliary strip gap and follow-scroll animation resets, fixed lightbox slide ghosting and bottom-anchored collapsible header jumps.`,
	"0.2.0": `<!-- lang:zh-Hans -->
- 全新插件市场 Arc UI 体验：垂直三段式画廊卡片、全链路原生骨架屏 180ms 交叉淡出、浅色全圆角胶囊连体按钮组与展开式搜索推荐面板，支持重进页面静默增量刷新。
- 全内置能力升级为纯契约原生视图：拉取请求、定时任务、SSH 终端主机、内置浏览器、Web 预览、工作树、代码审查与父子会话协作全面接入统一微内核。
- 修复内置浏览器 about:blank 占位覆写、SPA 登录后地址栏不更新、窄分栏视口缩放闪跳及受阻审批横幅文案错误/重复堆叠/不自动清理问题。
- 全面加固弹窗与浮层暗幕防穿透护盾，根治 Windows 10 及全平台下弹窗、侧栏抽屉、看图器工具栏、Toast 与环境卡片点空白误关闭问题。

<!-- lang:en -->
- Redesigned Marketplace with Arc UI: three-band gallery cards, native 180ms cross-fade skeletons, pill button groups, expanding search with live suggestions, and silent incremental revalidation.
- Pure-contract native views across built-in plugins: pull requests, scheduled tasks, SSH terminals, in-app browser, web preview, worktrees, code review, and multi-session collaboration.
- Fixed in-app browser about:blank overwrites, stale SPA URL bars after login, narrow-pane viewport flicker, and approval banner messaging, deduplication, and auto-cleanup.
- Hardened backdrop click-through shields across modals, settings, sidebar drawer, lightbox toolbars, toasts, and floating environment cards on Windows 10 and all desktop platforms.`,
	"0.1.0": `<!-- lang:zh-Hans -->
- 原生 Go/MyGo 桌面界面，支持浅色与深色主题独立配色、自定义强调色与代码外观调节。
- 接入多模型供应商与 Magpie 双向网关管理，支持本地加密凭据存储与实时连接测速。
- 新增扩展中心（技能、MCP 连接器、OAuth 登录与取消、插件 .mcp.json 变量配置）与长期记忆自动整理。
- 内置应用内增量检查更新、下载进度反馈与独立更新对话窗口。

<!-- lang:en -->
- Native Go/MyGo desktop UI with independent light and dark theme presets, custom accents, and code typography controls.
- Multi-provider model management and bidirectional Magpie gateway editing with encrypted local credentials and connection tests.
- Extensions hub featuring skills, MCP connectors (including OAuth cancel and plugin .mcp.json variable slots), and automatic memory summarization.
- Built-in update checker with live download progress and a standalone update dialog.`,
}

var (
	aboutLangCommentRe = regexp.MustCompile(`(?i)^\s*<!--\s*(?:lang\s*:\s*)?(zh(?:-hans|-cn|-sg)?|en(?:-[a-z]+)?)\s*-->\s*$`)
	aboutLangHeadingRe = regexp.MustCompile(`(?i)^\s*#{1,3}\s*(中文|简体中文|更新日志|更新说明|zh-hans|zh|english|changelog|what's changed|release notes|en)\s*$`)
)

// SelectAboutReleaseNotes 按当前界面语言（zh-Hans / en）切分双语更新说明。
func SelectAboutReleaseNotes(raw, locale string) string {
	text := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if text == "" {
		return ""
	}
	wantZh := isZhLocale(locale)
	if sec, ok := splitAboutNotesByRe(text, aboutLangCommentRe, wantZh, 1); ok {
		return sec
	}
	if sec, ok := splitAboutNotesByRe(text, aboutLangHeadingRe, wantZh, 2); ok {
		return sec
	}
	if sec, ok := splitAboutNotesByRule(text, wantZh); ok {
		return sec
	}
	return stripAboutLangComments(text)
}

// CurrentVersionAboutNotes 返回当前运行版本对应界面语言的更新日志文本。
func CurrentVersionAboutNotes(version, locale string) string {
	clean := strings.TrimPrefix(strings.TrimSpace(version), "v")
	raw := aboutEmbeddedNotes[clean]
	if raw == "" {
		raw = aboutEmbeddedNotes["0.3.9"]
	}
	return SelectAboutReleaseNotes(raw, locale)
}

func aboutNotesMarkdownTheme(p theme.Palette) *markdown.Theme {
	winTh := ui.LightTheme()
	if p.DarkMix >= 0.5 {
		winTh = ui.DarkTheme()
	}
	th := markdown.DefaultTheme(winTh)
	th.FontSize = 12.5
	th.LineHeight = 1.55
	th.Text = p.InkMuted
	th.Strong = p.Ink
	th.StrongWeight = int(theme.WeightSemibold)
	th.Muted = p.InkFaint
	th.Link = p.Accent
	inlineSurf := markdownstyle.ResolveCompactInlineSurface(p)
	th.Code = inlineSurf.Foreground
	th.CodeBackground = inlineSurf.Background
	th.HideCodeBackground = inlineSurf.HideBackground
	th.CodePaddingX = inlineSurf.PaddingX
	th.CodeRadius = inlineSurf.Radius
	th.CodeRadiusExplicit = inlineSurf.RadiusExplicit
	th.CodeSize = 0.88
	th.InlineCodeMargin = inlineSurf.Margin
	th.InlineCodeInheritBold = inlineSurf.InheritBold
	th.BlockSpacing = 0.55
	th.ItemSpacing = 0.3
	th.ListIndent = 1.35
	th.QuoteBar = p.Line
	th.QuoteBarWidth = 2
	th.QuoteText = p.InkMuted
	th.Rule = p.LineSoft
	th.CodeBlockBackground = p.Card
	th.CodeBlockBorder = p.LineSoft
	th.Headings = [6]markdown.HeadingStyle{
		{Size: 1.12, Weight: int(theme.WeightSemibold), Color: p.Ink, Top: 0.7, Bottom: 0.3, LineHeight: 1.35},
		{Size: 1.06, Weight: int(theme.WeightSemibold), Color: p.Ink, Top: 0.65, Bottom: 0.25, LineHeight: 1.35},
		{Size: 1.0, Weight: int(theme.WeightSemibold), Color: p.Ink, Top: 0.55, Bottom: 0.2, LineHeight: 1.35},
		{Size: 1.0, Weight: int(theme.WeightMedium), Color: p.Ink, Top: 0.45, Bottom: 0.15, LineHeight: 1.35},
		{Size: 0.96, Weight: int(theme.WeightMedium), Color: p.InkMuted, Top: 0.4, Bottom: 0.15, LineHeight: 1.35},
		{Size: 0.94, Weight: int(theme.WeightMedium), Color: p.InkMuted, Top: 0.35, Bottom: 0.15, LineHeight: 1.35},
	}
	return th
}

func (a *view) buildAboutNotesMarkdown(key, body string) {
	r := theme.Reader()
	var onLink func(string)
	if a.appHost != nil && a.appHost.OpenURL != nil {
		openURL := a.appHost.OpenURL
		onLink = func(raw string) { _ = openURL(raw, "", true) }
	}
	opts := &markdown.Options{
		Theme:  func() *markdown.Theme { return aboutNotesMarkdownTheme(r.Get()) },
		OnLink: onLink,
	}
	ui.Box().Key(key).Style(s.Width(s.Fill)).Children(func() {
		markdown.View(body, opts)
	})
}

func (a *view) buildCurrentVersionNotesSection(m locales.Messages, curVersion, locale string) {
	notes := CurrentVersionAboutNotes(curVersion, locale)
	if notes == "" {
		return
	}
	sectionTitle := m.SettingsAboutCurrentNotesSection(strings.TrimPrefix(strings.TrimSpace(curVersion), "v"))
	kit.SettingsSectionBlock(sectionTitle, func() {
		ui.Column().Key("about-current-release-notes").Style(s.Width(s.Fill), s.Padding(12, 16), s.Gap(6)).Children(func() {
			a.buildAboutNotesMarkdown("about-current-release-notes-md", notes)
		})
	})
}

func isZhLocale(locale string) bool {
	low := strings.ToLower(strings.TrimSpace(locale))
	return low == "" || strings.HasPrefix(low, "zh")
}

func splitAboutNotesByRe(text string, re *regexp.Regexp, wantZh bool, minMarkers int) (string, bool) {
	lines := strings.Split(text, "\n")
	var zhLines, enLines []string
	cur := ""
	found := 0
	for _, line := range lines {
		if m := re.FindStringSubmatch(line); len(m) >= 2 {
			low := strings.ToLower(strings.TrimSpace(m[1]))
			if strings.HasPrefix(low, "zh") || low == "中文" || low == "简体中文" || low == "更新日志" || low == "更新说明" {
				cur = "zh"
			} else {
				cur = "en"
			}
			found++
			continue
		}
		if cur == "zh" {
			zhLines = append(zhLines, line)
		} else if cur == "en" {
			enLines = append(enLines, line)
		}
	}
	if found < minMarkers {
		return "", false
	}
	zh := strings.TrimSpace(strings.Join(zhLines, "\n"))
	en := strings.TrimSpace(strings.Join(enLines, "\n"))
	if wantZh && zh != "" {
		return zh, true
	}
	if !wantZh && en != "" {
		return en, true
	}
	if zh != "" {
		return zh, true
	}
	if en != "" {
		return en, true
	}
	return "", false
}

func stripAboutLangComments(text string) string {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if aboutLangCommentRe.MatchString(line) {
			continue
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func splitAboutNotesByRule(text string, wantZh bool) (string, bool) {
	lines := strings.Split(text, "\n")
	sepIdx := -1
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if t == "---" || t == "***" {
			sepIdx = i
			break
		}
	}
	if sepIdx <= 0 || sepIdx >= len(lines)-1 {
		return "", false
	}
	left := strings.TrimSpace(strings.Join(lines[:sepIdx], "\n"))
	right := strings.TrimSpace(strings.Join(lines[sepIdx+1:], "\n"))
	leftCJK := hasAboutCJK(left)
	rightCJK := hasAboutCJK(right)
	if left == "" || right == "" || leftCJK == rightCJK {
		return "", false
	}
	if wantZh {
		if leftCJK {
			return left, true
		}
		return right, true
	}
	if !leftCJK {
		return left, true
	}
	return right, true
}

func hasAboutCJK(str string) bool {
	for _, r := range str {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}
