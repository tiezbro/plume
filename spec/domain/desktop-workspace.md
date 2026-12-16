# 桌面工作区布局、多窗面板与在线增量更新

本规范记录主窗口极简布局的防回退边界、多窗格与右侧面板组织约束，以及应用在线自动更新与二进制差分增量更新（OTA）的安全与发版流水线红线。

## 开发准则

### 1. 无左侧活动栏极简两栏布局（防回退）

- 主窗口已刻意移除最左侧 48px 竖直图标活动栏（`app-rail`），主布局保持无 Rail 极简两栏：柔和顶栏（左上 `[侧栏] [←] [→] [🔍]`）+ 左侧栏 + 独立悬浮圆角主卡片，窄窗口自动切换侧栏抽屉与上下堆叠面板。
- 未经用户明确要求，严禁将旧 48px 活动栏外壳重新加回主窗口。
- 固定入口归属不得漂移：
  - **全局搜索 / 命令面板**：窗口顶栏左上角 `🔍` 与快捷键 `⌘K` / `Ctrl+K`（原活动栏独立页如扩展市场、拉取请求、定时任务、画廊、SSH 主机、换肤工坊均经命令面板或对应设置入口可达）。
  - **全局设置**：固定置底于侧栏左下角（`sidebar-footer`，常驻侧栏与窄窗抽屉均可见，支持 `⌘,` / `Ctrl+,`）；更新提示统一收口于窗口顶栏右上角更新胶囊与「设置 › 关于」，不在侧栏底栏重复放置更新按钮。
- 底层 `RailPageContributor`、`ExtensionsHub`、`SkinStudio`、通知数据源与命令面板保持完整可用，不因移除外壳而破坏插件独立页渲染能力。

### 2. 多窗口、双分屏与右侧面板隔离

- **三级非重叠生命周期（`App` → `WindowScope` → 持久 `PaneScope`/`ChatPane`）**：根 `state.App` 仅保留跨窗口进程共享状态（已物理移除旧全局 `Overlays` 单例与无窗口作用域的 `App.CloseTransientPopovers()`）；窗口与窗格瞬态 UI 均落到单一真实所有者：
  - **窗口级 `state.WindowScope`**：对称覆盖主窗口（`MainWindowID = "main"`，经 `MainWindow()` 获取且与进程同寿）、独立面板副窗（`PanelWindowID`，`windows_panel.go`）与独立会话副窗（`SessionWindowID`，`windows_session.go`），建窗与关窗对称调用 `EnsureWindow` 与 `DisposeWindow` / `DisposeWindowIf` 杜绝残留。独占窗口级 `CmdK`、`Confirms`、`Lightbox`、`EnvCard`/`EnvRuntime`、通知与文件候选浮层、每窗口独立响应式信号（`OverlaySignals` / `BindOverlaysDomainBridge`）及仅限本窗的 `CloseTransientPopovers()`，确保单窗 `Escape` 与浮层开关绝不跨窗误关。
  - **持久窗格级 `state.PaneScope` / `ChatPane`**：按 `paneID` 持久存活于所属 `WindowScope`（经 `EnsurePane` 复用、收起分屏时 `DisposePane` 回收，绝不在每帧渲染时临时新建），独占 `ModelMenu`、自动补全（`ChatPane.Composer.Ac`）、思考档位（`ThinkingOpen`）、权限菜单（`PermOpen`）、上下文弹层（`ContextOpen`）、输入框焦点态及每窗格独立响应式信号（`PaneSignals`），保障主窗左右双分屏与独立会话副窗的菜单、锚点与焦点完全隔离。
- 独立会话副窗必须复用主窗 `BuildChatPaneFor` / `BuildComposerFor`，显式传递该副窗的 `*state.WindowScope` 与持久 `*state.PaneScope`，并持有独立的 `TranscriptViewport` 与 `theme.Bind(palRes)` 响应式主题绑定。
- **`panel/frame.Controller` 与六大叶子面板 `LeafPanel` 运行态自治**：`internal/app/panel/frame.Controller`（主线程零锁，纳入 AST 并发所有权守护）唯一掌管右侧面板容器布局、页签外壳与生命周期（`ActivateScope`、`AdoptDraft`、`Open`、`Select`、`Close`、`Detach`、`Dock`、`DeleteSession`、`ReconcileCatalog`）；`internal/app/panel/{terminal,files,preview,git,plan,skinstudio}` 六个叶子面板包彼此零 `import`，各自在包内按 `TabRef.ID` 自治持有活资源并统一实现 `internal/app/state/workflow.LeafPanel`（`Restore`、`Snapshot`、`SetVisible`、`Dispose`）。切换或隐藏时经 `SetVisible(false)` 暂停轮询与媒体解码、关闭或删会话时经 `Dispose(tabID)` 彻底释放 PTY、文件 watcher、媒体播放器、位图与 `DiffState`；`panel/frame` 单向组合前 5 个页签叶子，`skinstudio` 由 `shell` 经 `LeafPanel` 注入，跨垂直业务域联动经最小 `Host` 子契约由 `shell/wire*.go` 装配。
- **运行期句柄与 `RestoreBlob` 持久化分离及单一写 Owner 落盘**：`internal/app/state/workflow` 定义纯值 `PanelOwnerKey{WindowID, PaneID, SessionID}`（新对话草稿经 `AdoptDraft` 原地平滑过户）与纯身份 `PanelTabRef{ID, Kind, Owner, Key}`（严禁携带任何活资源句柄）；持久化结构 `SavedPanelTab{Key, Kind, Owner, Title, RestoreVersion, RestoreBlob json.RawMessage}` 与 `SavedPanelState.ActiveKey` 由 `prefs.LoadPreferences` 在读取边界一次性归一化历史扁平字段与 `ActiveIdx`。拖拽调宽过程中严禁写盘，松手与布局变更统一由 `frame.Controller` 单点调用叶子 `Snapshot` 落盘。
- **多窗弹出/回停靠 `MountSeq` 移交与零 `state.App.Panels` 红线**：`desktop/windows` 的 `PanelPopoutWindow` 纯身份化，仅持有 `WindowID`、`PanelTabRef` 与 OS 窗口句柄，经窄回调与 `frame.Controller` 协同弹出（`Detach`）、回停靠（`Dock`）与关窗释放；弹出与回停靠保持同一 `TabRef{ID, Key}` 以确保终端与编辑器活状态零中断，契约面板跨窗移交或延迟就绪重挂时递增 `MountSeq` 使旧窗口回调失效。`state.App.Panels` 与 `state/panel_views.go` 已物理退场，严禁向 `internal/app/state` 回添混合式面板运行态或活资源字段。

### 3. 在线自动更新与二进制差分增量更新（OTA）

- **分层落位**：L0 `internal/infra/platform/ota`（纯标准库 + `klauspost/compress/zstd` + `crypto/ed25519`，零 GUI，严守 `internal/infra` 7/7 满额扇出）+ L3 `internal/app/desktop/updater` + `.github/workflows/release.yml`。
- **零信任验签与公钥隔离**：清单文件与合成后的最终可执行包体均须通过内置 Ed25519 公钥验签，拒绝任何未签名、降级（除非用户显式切渠道确认）或哈希不匹配产物；仓库与 `mygo.json` 只允许保存 Ed25519 公钥，私钥严格仅存于受保护 CI Secrets 或离线签名机。
- **原子替换与无缝降级**：
  - 下载支持 HTTP `Range` + `ETag`/`If-Range` 断点续传与 `atomicfile` 原子落盘；暂停/取消使用递增 `OpGen` 世代号隔离旧协程竞态且保留断点不误报错误。
  - 本地基线指纹不匹配或 `.patch` 下载/合成校验失败时，必须自动零感回退至全量包流式续传。
  - 安装替换期须备份同卷 `.prev` / `.old` 原子切换，严禁原位半写覆盖；任一步骤失败保持原运行目录完整可启动。
- **发版定型顺序红线**：`.github/workflows/release.yml` 采用轻量 `plan`（`ubuntu-latest`）与 `verify` / 6 端打包并行、`publish` 汇总门禁结构；macOS 双架构均在 `macos-latest`（Apple Silicon）构建且仅分发 `.dmg`（不再产出冗余 `darwin-*.zip`）。必须严格按「编译主程序 + `plume-plugin` → 组装完整 Bundle → 执行 `slim_macos_app.sh` 瘦身 → 最终代码签名 → 冻结最终分发包」定型后，**最后一步**才生成 OTA 清单与多版本滚动差分补丁（DMG 打包与 OTA 生成可基于只读定型包并行执行），严禁在生成清单后二次修改包体破坏哈希与签名。

## 检查点

- 改动侧栏或顶栏后未意外恢复 48px 左侧图标活动栏，未丢失顶栏搜索、侧栏左下角设置入口及 `⌘K` 各独立页跳转。
- 改动右侧面板未引入 6 个叶子面板包间横向引用，未向 `internal/app/state` 回添 `App.Panels`、`state/panel_views.go` 或混合式面板活资源字段，且叶子 `SetVisible(false)` / `Dispose(tabID)` 与 `frame.Controller` 松手单点落盘保持完整。
- 改动更新器或 `release.yml` 后，验签、断点续传、失败自动降级全量、同卷原子替换及包体定型后再签清单的顺序全部保持完整；`mygo.json` 无私钥或测试公钥。
- 校验命令：`make check-fast`；涉及更新器并发状态补 `make race-changed`。

## 事实来源

- `internal/app/state/scopes.go`、`internal/app/state/workflow/panel_contract.go`、`internal/app/state/prefs/preferences.go`、`internal/app/sidebar/rail/`、`internal/app/panel/`、`internal/app/desktop/{windows,updater,overlays}/`
- `internal/infra/platform/ota/`、`mygo.json`、`.github/workflows/release.yml`
- `docs/features/removed-left-rail-features.md`、`docs/features/online-incremental-update.md`、`ARCHITECTURE.md`
- 相关 rule：[`../tech/app-concurrency.md`](../tech/app-concurrency.md)、[`../tech/ui-design-system.md`](../tech/ui-design-system.md)、[`../tech/backend-storage.md`](../tech/backend-storage.md)
