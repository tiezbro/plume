# 插件体系 v2、插件市场与受控启动器

Plume 采用纯契约内置插件与外部插件同构 v2（Node/Go 双轨、双层 UI、四通道并发协议、单轨受控进程启动器）架构（ADR-0002、ADR-0006）。外部插件来源验真、不可变 staging 受控启动与能力授权三道防线严格正交，任何修改不得削弱其中任一道。

## 开发准则

### 1. 纯 v2 协议与市场（零历史兼容层）

- 宿主与 `pkg/` 契约子模块统一仅接受 **v2**（`manifestVersion: 2`、线协议 `v: 2`、签名域 `plume.plugin.manifest.v2\x00`），严禁回添 v1/v1.1 协议或旧 Electron 市场（`marketplace.json` / `package.json` 插件）兼容分支。
- 市场索引协议固定为 `registryVersion: 2`，仅收录 `skill`、`connector`、`plugin` 三类原生兼容产物；公网目录拉取必须经过抗 SSRF 校验（仅 HTTPS + 全球单播公网 IP + DNS 解析后复核），解包严格防路径穿越与软链逃逸。
- 运行期插件路径与 `plume-plugin` 入口链接统一由 L0 `internal/infra/platform/cli_link.go`（`DefaultDataDir`、`EnsureCLILink`）按当前 `DataDir` 动态解析（默认 `~/.plume-mygo`，支持 `PLUME_MYGO_HOME`），严禁硬编码旧 `~/.plume`。

### 2. 三道安全防线（生产硬红线）

- **单轨受控进程启动器（`internal/plugin/launcher`）**：
  - 全部外部插件统一经 `ProcessLauncher.Launch` 启动，不再区分 `"sandbox"` / `"direct"` 执行模式，清单中遗留 `"execution"` 字段在 `ParseManifest` 边界直接拒载；未注入启动器时默认使用拒绝型 `DenyProcessLauncher`（在首条指令前返回 `isolation_unavailable`、零 PID）。
  - 启动前宿主只执行私有只读 staging 中经 SHA-256 核验的不可变产物，强制剥离 `DYLD_*`/`LD_*`/`NODE_OPTIONS`/`BASH_ENV`/`ENV`/`IFS` 等注入类环境变量并补齐回环 `NO_PROXY`，通过 Unix 单进程组（Linux 附 `Pdeathsig`）/ Windows `KILL_ON_JOB_CLOSE` Job Object 原子回收整棵子进程树。
- **来源与完整性校验**：
  - 四级发现优先级：内置 > `PLUME_PLUGIN_PATHS` > `<DataDir>/local-plugins` > `<DataDir>/plugins`，保留 `Origin` 与 `Shadows` 遮蔽回落。
  - 市场轨道（`OriginMarket`，`<DataDir>/plugins`）强制校验正式发行 Ed25519 Keyring 与不可复活吊销表，严禁内嵌 RFC 8032 或测试公钥；开发未签名开关仅在 `-tags plumeplugindev` 且 `PLUME_ALLOW_UNSIGNED_PLUGINS=1` 时生效。
  - 本地轨道（`OriginLocal`，`<DataDir>/local-plugins`）与环境变量开发轨道（`OriginEnvPath`，`PLUME_PLUGIN_PATHS`）无 `manifest.sig` 时经完整清单校验、防软链常规文件校验与产物/UI 资产 SHA-256 核验后默认信任并支持无感热重载，不再维护 `trusted-local.json` 授权表；**若目录中存在 `manifest.sig` 则强制走严格 Ed25519 验签，坏签名在任何模式下绝不当作未签放行**。
- **能力网关与 Steward 代管护栏**：
  - 所有宿主能力统一经 `internal/plugin/host/capgate` 的 `CapabilityRouter` 裁决，插件无权自报审批；6 大分阶段洋葱拦截钩子必须保持 `readOnly` 单向收紧、数据目录保护与 `ToolOutput.changes` 完整性。
  - Steward 独占代管会话期间，界面常驻代管标识与一键「停止代管」，前后端双重硬拦截「以后不再问 / 总是允许」及权限向上提权。

### 3. Node/Go 双轨后端与双层 UI

- **Node 轨道（`runtime: "node"`）**：只运行宿主按官方 SHA-256 托管的固定版本 Node + 单文件不可变 ESM `dist/index.mjs`（≤ 32 MiB），默认 `--jitless`，严禁散落 `node_modules` 或 `.node` 原生扩展，不依赖用户 `$PATH` 中的随机 Node。
- **Go 轨道（`runtime: "native-bin"`）与 14 个纯契约内置插件**：消费纯标准库 `pkg/pluginsdk` v2 与 `pkg/pluginsdk/plugintest`（≤ 256 MiB）。全部 14 个纯契约内置插件后端均归口 `internal/plugin/builtin/**` 并登记于 `APPROVED_BUILTIN_CONTRACT_PLUGIN_PKGS`（`collab/{review,sessions,sidechat,spawnsession,subagents}`、`ops/{image,sessioncards,ssh,usage}`、`scheduled`、`vcs/{pullrequests,worktree}`、`web/{browser,preview}`，由 `check_imports.py` 双向紧致校验；`internal/plugin/builtin/documents` 保留为不导入 `pkg/pluginsdk` 的纯后端文档工具库），零 `plume/internal/...` 依赖，在宿主内经 `RegisterBuiltinContractPlugin`（纯 `InMemoryTransport`，彻底移除内嵌 `embed.FS` HTML UI 资产）运行，内置清单省略 `presentation`/`entry` 且严禁携带静态 UI 资产；复制至仓库外独立模块注入非保留发行身份后可零源码改动直接作为外部二进制经 `ProcessLauncher` 运行；应用壳层 `internal/app/**` 严禁直引 `pkg/pluginsdk`，统一经 `ContractSpec` 包装与 `internal/plugin/runtime` 装配，历史旧式目录 `internal/app/shell/builtin/` 已永久退役并由 CI 禁止回潮。
- **内置原生视图双层承载与隔离 HTML 视图层（`internal/app/state/extensions/views/` + `internal/app/shell/pluginui`）**：
  - **内置原生视图与排他绑定**：14 个内置插件的 **27** 个复杂/专属槽位（覆盖 `V01`–`V25` 及 `V15b` `plume.pull-requests/page_sidebar/pull-requests-sidebar`、`V13b` `plume.subagents/agent_delivery/subagent-delivery`）归口 `internal/app/state/extensions/views/` 下 **13** 个原生视图叶子包；`internal/app/shell/wire_builtin_views.go` 是全部 27 项静态原生绑定的**唯一生产登记点**（各视图的 `New*Deps` 工厂留在对应 `pluginops/*` 叶子包内），主壳在启动期一次性静态登记 `(PluginID, Slot, SlotID)` 绑定，将待登记清单与已有内置目录合并交给 `ValidateBuiltinViewBindings` 双向核验（禁缺槽、禁重复、禁错来源、禁多生产者）。宿主验证整批清单并在提交锁内复核 ID 冲突，成功后一次发布目录，失败保留原目录和原实例；保留的声明式轻槽位（`session_mark`、`delete_note`、`environment_section` 与轻量 `native_settings` 等）继续走 `pluginsurface`，同槽位严格单所有者排他渲染。已彻底物理清除内嵌 `embed.FS` HTML 资产及退役的通用整页渲染器（`native_*`、`host_native`、`nativeView`、`NativeViewKind`）；外置来源（`market`/`local`/`env`）绝不命中内置视图函数，且外置插件声明废弃字段或空入口的第一层槽位在 `ParseManifest` 与发现/安装边界直接拒载。
  - **主壳插件宿主五叶子分工（`internal/app/shell/pluginops/*`）**：主壳组合根不再直接堆砌插件业务逻辑，按职责拆分为 5 个零互引、零互斥锁的宿主叶子：`capabilities`（独立无窗口 `NewBackend` + 桌面叠加 `NewDesktop` + 单次原子 `Bind` + `Steward` + 启动期只读种子导入）、`actions`（HostAction/URL/发布路由、命令与提及代际缓存、可见卡片、PR/图库/用量导出）、`collab`（角色策略、父子协作、任务投影与 `Scheduled` 定时任务宿主）、`ssh`（SSH 租约/服务与复用 `pluginui.Manager` 的受管终端）、`web`（`deskweb.Service`、单顶栏浏览器控制器、预览读写守卫与元素检视轮询）。
  - **统一挂载表、手势登记与外置隔离 HTML**：`pluginui.Manager` 是全仓唯一单调 `MountSeq` 分配方，统一维护原生与外置 HTML 实例的 `(PluginID, InstanceGeneration, SurfaceID, MountSeq)` 挂载生命周期与宿主管控的单次手势登记表（绑六元组 `(pluginID, instanceGeneration, surfaceID, mountSeq, actionID, targetID)`，30s TTL，移除载荷自带与随机兜底）；外置 HTML 视图采用独立 `mygo.NewEphemeralSession()`、`Untrusted: true`，先强绑定 `*mygo.Page` 与 `surfaceId` 再加载 `plume-plugin-ui://`，严格校验 `mygo.CallerPage` 归属、`OpenUIAsset` 仅服务外置已验证 staging 静态资产与 CSP，严守单窗对话流卡片活跃 WebView 上限（默认 4）与面板/独立页全局 LRU 上限（默认 6），关闭/停用立即取消在途挂载并执行 `Destroy()` + `UnbindPage()`。`Manager` 内部状态表 `st` 由非导出私有 `mu sync.RWMutex` 保护（精确结构体字段白名单），读路径返回副本或不可变实例指针，严禁持锁调用 WebView、`LoadURL`、`Destroy()`、RPC、外部回调或 `uiNotif.Notify()`；宿主 `plugin/host` 通过单调 `surfaceSeq` 与真实 `instanceGenTag` 围栏防止迟到 `MountUI` 滞留或跨代串投。`pluginui` 维护按 `CatalogVersion` 与 `Origin` 预编译的不可变槽位快照索引（含 `invalidationSeq` 防并发回写），经窄 `Host` 契约直供五大业务域消费。
- **原生轻槽位层（`internal/ui/engines/pluginsurface`）**：提供零 `pluginapi` 依赖的内置原生视图输入契约 `pluginsurface.View`，同时承载声明式轻槽位（清单本地求值或 60Hz `UIBatch` 不可变快照），渲染帧、滚动与流式输出严禁阻塞等待插件 RPC。声明式文档统一携带精确 `SurfaceID` 与真实 `SlotID`，草稿按 6 元组 `(owner, generation, surfaceID, sessionID, docID, mountID)` 隔离并维护编辑序列，动作派发统一走 5 参 `ActionCallback(owner, generation, surfaceID, sessionID, ev)` 与绘制修订核验；已物理移除整页 `rich_diff_view`/`rich_gallery_view`。侧栏会话行装饰统一收归 `session_mark` 原生轻槽位（`Document.SessionMark` + L2 `pluginsurface.SessionRowDecoration`），`sidebar/rail` 直读 `PluginSurfaceStore` 按当前 `theme.Palette` 原生渲染。（注：对话内 ```` ```ui ```` 交互块与 `:followup` 指令底座已内聚入 `internal/core/agent` + `internal/ui/engines/nativeui`，由 `Prefs.IsNativeUIEnabled()` 与 `RuntimeConfig.NativeUIEnabled()` 直接受控，不再作为内置插件挂载。）
- **插件目录、启停、设置 KV、启动期一次导入与生命周期单一事实源**：14 个纯契约内置插件与外部插件的目录快照（`CatalogSnapshot`、`CatalogVersion`、`Origin == "builtin"` 保留内置归类）、热启停（`SetPluginEnabled`）、动态 MCP、运行资源、工具可用性、插件设置 KV（各插件独立 `store.json`）及类型化生命周期事件分发（`PublishLifecycle(ctx, pluginapi.HookEvent)`，经校验与默认值补全后单入口同步推送观察流并有界异步转发至 `Host.Emit`）**唯一归口 `internal/plugin/runtime`**。历史偏好与历史种子文件（`<dataDir>/image-gallery/index.json`、`<dataDir>/plugins/<id>/{bindings,marks}.json`）仅在启动边界经 `capabilities.{LoadStartupSeeds,ImportStartupPluginSettings}` 只读一次性导入插件 KV（已有 KV 始终优先不被覆盖，全部导入确认写入成功后再消费内存偏好缓存并写盘剥离旧字段，且永不删除用户历史源文件）；**正常运行时（如 `collab.Host.SideChatDefaultModel`）仅直读当前插件 KV，严禁二次回读历史偏好**。`internal/app/state/extensions/plugins` 收敛为纯值 DTO 包，外部实例关闭回调校验 `instanceGen` 后回收宿主资源。
- **跨线程原生桌面宿主服务（`internal/app/shell/screenhost`）**：`screenhost.Service` 是面向外部插件的跨线程有状态原生宿主服务（统一管理全局热键、采集覆盖窗/贴图窗与用户授权导出目录，区别于无状态 L0 原生抓屏与窗口枚举原语 `internal/infra/platform/screencap`）；所有 `HotkeyBinder` 操作经 `PostUI` 主线程串行执行，`shortcutMu` 仅短持保护内存表，导出目录经单一私有 `exportMu` 原子写盘成功后再提交内存；`files.export/save` 同时支持 `mediaRef` 图片与 `contentBase64` 白名单安全数据扩展名（`.csv`/`.tsv`/`.json`/`.txt`/`.md`）原子落盘。

### 4. 分层依赖边界

- 独立契约子模块 `pkg/`（`pluginapi`、`uischema`、`pluginsdk/{.,plugintest}`、`internal/*`）必须保持纯 Go 标准库、零第三方、零 cgo、无 `replace`/`tool`。
- **单插件私有交互走插件私有 `ui.rpc`，公共契约严格守住跨 `≥ 2` 插件准入门槛**：仅单一插件使用的探测、配置预填或私有表单动作（如 `plume.ssh` 的 `ssh.test_host`、`ssh.ui_prefs`）统一通过该插件自带的 `ui.rpc` 承接，严禁在 `pkg/pluginapi`、`pkg/uischema` 或通用动作字段（如 `DraftText`）里为单插件塞入私有字段或 JSON 偷渡；新增公共能力或协议字段须先证明跨 `≥ 2` 个不同插件的通用复用价值。
- `internal/plugin/host/**` 严禁引用 `mygo/ui`、`internal/core/agent`、`internal/core/session`、`internal/app/**` 或 `pkg/pluginsdk`。
- `internal/app/**` 与根包严禁直引 `internal/plugin/host`、`pkg/pluginsdk` 或 `internal/plugin/cli`，外部插件统一经 `internal/plugin/runtime` 装配；桌面普通与 `-tags=e2e` 构建在三端均严禁直接或传递引入 `github.com/evanw/esbuild`。
- `internal/app/state/extensions/views/**`（13 个内置原生视图叶子包，目录根不建 Go 包）仅允许直接导入 MyGo、`internal/ui/**`、`internal/infra/locales`、`pkg/pluginapi` 及纯计算标准库，严禁直接导入 `internal/core/**`、`internal/infra/{storage,netguard,platform}/**`、`internal/app/state`（根包或其他子包）、五大业务域、`internal/app/shell`、`internal/plugin/**`、`pkg/pluginsdk`、`pkg/uischema` 或 IO 标准库（`os`/`net`/`os/exec`/`syscall` 等），严禁叶子包横向互引或新增 `sync.Mutex`/`sync.RWMutex`，由 `scripts/ci/check_builtin_views.py` 机械强制。

## 检查点

- 改动 `pkg/` 或 `internal/plugin/` 后已验证离线冷构建与外部反例门禁：`make check-sdk`。
- 改动内置原生视图、槽位绑定或清旧边界后，确认 27 项内置原生绑定双向一致、零退役符号残留且 `views/` 直接导入隔离全绿：`python3 scripts/ci/check_builtin_views.py`（改门禁脚本时同步跑 `--self-test`）。
- 改动进程启动器、信任验签、能力网关、HTML Bridge 或 Steward 后，受影响子包 `make race-changed` 全绿，且否定测试（环境注入净化、进程树回收、跨页 403、坏签拒载、提权拦截）保持完整。
- 校验命令：`make check-sdk`、`bash scripts/ci/check-imports.sh`、`python3 scripts/ci/check_builtin_views.py`、`make race-changed`。

## 事实来源

- `pkg/{pluginapi,uischema,pluginsdk}`、`internal/plugin/{builtin,host,launcher,runtime,harness,cli}`
- `internal/core/commands/market/`、`internal/ui/engines/{pluginsurface,nativeui}`、`internal/app/state/extensions/{plugins,views}/`、`internal/app/shell/{wire_builtin_views.go,pluginops/*,pluginui,screenhost}/`、`internal/infra/platform/{cli_link.go,screencap/}`、`scripts/ci/check_builtin_views.py`
- `docs/adr/0002-native-plugin-boundary.md`、`docs/adr/0006-plugin-v2-architecture.md`
- `docs/plugins/v2.md`、`docs/features/plugins-and-market.md`
- 相关 rule：[`../tech/architecture-layout.md`](../tech/architecture-layout.md)、[`../tech/backend-storage.md`](../tech/backend-storage.md)、[`../safety.md`](../safety.md)
