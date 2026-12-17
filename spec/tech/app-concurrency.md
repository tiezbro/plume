# L3 应用解耦与并发所有权

本规范约束 `internal/app/**` 五大垂直业务域的解耦边界与主线程/后台协程并发所有权，由 `scripts/ci/check-app-concurrency.sh`（8 条 Go AST 硬规则，零盲区）与 `scripts/ci/check-imports.sh` 强制保障。

## 开发准则

### 1. 五大垂直域解耦与单轨 `Host`

- `internal/app/{panel,settings,desktop,sidebar,chat}/**` 五大垂直业务域严禁横向 `import`（且 `panel/*` 六个叶子面板包彼此零互引，仅 `panel/frame` 单向组合）。
- 跨大域联动统一经各包最小显式单轨 `Host` 子契约由 `internal/app/shell/wire*.go` 装配；严禁新增 `Foo/FooFunc` 或 `Foo/FooFor` 双轨字段，严禁回添 `Bus` 文件/类型。
- 业务实现落入对应垂直域原子包，共享状态落入 `internal/app/state`，通用无状态辅助落入 `internal/app/state/kit`，严禁把业务逻辑堆回 `internal/app/shell` 根包。
- **主壳宿主资源与回调唯一所有权（零互斥锁）**：`internal/app/shell/pluginops/{capabilities,actions,collab,ssh,web}` 属于 `internal/app/**`，严禁新增任何 `sync.Mutex`/`sync.RWMutex` 或扩大 `allowedStructMutexFields` 白名单；跨线程可见句柄统一使用 `atomic`/`sync.Map` 或下层线程安全服务，UI 状态变更统一经受控调度器回到主线程：
  - `capabilities`：独占插件纯后端/桌面能力装配、`Steward` 认领与停止状态、以及单次提交 `Bind` 的 LIFO 清理栈。解绑时从注册表删除本次引擎监听，并拦截已入队的回调。
  - `actions`：独占命令/提及缓存（按单调 `gen` 屏蔽迟到结果）、可见卡片/代码块追踪、HostAction 路由与 PR/图库/用量导出动作。异步执行捕获发起时的 `state.DraftTarget`，回写核对插件身份、启停代际与实例代际。
  - `collab`：独占单实例 `RolePolicyStore`、`TaskProjection` 与 `Scheduled`（调度器句柄、启用态与运行索引），并串行合并侧聊默认模型异步同步。接入工具注册表后，由协作宿主统一组合基础、插件与角色过滤器，解绑恢复原过滤器。
  - `ssh`：独占 `sshhost.Service` 租约与连接生命周期，受管终端 PTY 读泵继续完全委托 `pluginui.Manager`；
  - `web`：独占 `deskweb.Service`、`BrowserPanelController` 与按指针精确 `CompareAndDelete` 的元素检视轮询表；
  - 组合根 `shell` 的 `wirePluginRuntimeV2` 重复接线先幂等摘除旧接线，并确保目录变更触发的后台 MCP 同步先排空退出再还原 `rt.Ext` 钩子；控制器内部严禁经组合根或 UI 回调绕回自身执行同一操作。
  - 父队列转交在 UI 线程按父会话和队列项 ID 独占受理，读库后复核视图与操作代际。受理后清理失败只能补清原消息，数据库读写经同一条 FIFO 保序。

### 2. 主线程零锁与后台协程隔离（8 条 AST 硬规则）

所有 `internal/app/**` 生产与测试代码必须遵守：

1. **禁止外挂 UI 指针 `map`**：严禁在包级以 UI 指针（含 import 别名、命名 map 类型与嵌套结构体包装键，覆盖 `*state.WindowScope` / `*state.PaneScope` / `*frame.Controller`）建外挂 `map`，严禁在全文件任意位置以顶层 UI 宿主指针（`*state.App`、`*frame.Controller`、`*stateplugins.Registry`，含导入/类型别名与嵌套结构体包装键）声明 `map`（包级函数值内的局部非禁键 `map` 除外）。
2. **禁止白名单外私加锁**：覆盖全 `internal/app/**`（含 `state` 与 `shell` 子包；已退役的 `state/extensions/plugins/registry.go` 已从白名单物理移除，文件级锁白名单收紧至 8 个），主线程状态收敛在 `state.App` 及 UI 视图（**零互斥锁**），并发状态收敛在 `state.Runtime`；严禁白名单外私加 `sync.Mutex`/`sync.RWMutex`（含类型别名、多字段同声明、`new(sync.Mutex)`）、严禁 `uiMu`/`prefsMu`/`syncersMu` 或新增包级锁。跨线程宿主服务（`pluginui.Manager`、`screenhost.Service`）采用精确结构体私有字段白名单（逐文件、结构体名、非导出字段名与锁类型严格匹配，禁止目录通配、导出字段、匿名嵌入及包级/局部锁）。
3. **禁止 `sync.Cond`**：严禁声明 `sync.Cond` 值/指针或调用 `sync.NewCond`；异步队列与串行化统一使用 `internal/infra/storage/actor`。
4. **后台协程严禁越界碰 UI 状态**：后台 `go func`、`Spawn`、`AfterFunc` 沿调用链（含局部闭包、同包函数与方法接收者）严禁在受控 UI 调度器回调（`RT.Dispatch` / `Window.Update` / `c.Post`）之外读写 `*state.App`、`*state.SessionView`、`*state.WindowScope`、`*state.PaneScope`、`*frame.Controller`（`panel/frame.Controller`）等主线程 UI 状态（含窄 `view` 与包装结构体持有或嵌入的作用域/控制器指针字段）或调用其 UI 方法与 `Prefs().Load`/`Save`；慢 I/O 放后台，状态变更统一经受控调度器回到主线程。
5. **`state.App` 形状、业务域禁持与写入边界**：`state.App` 严禁匿名嵌入及回添 `Bus` 文件或类型。`internal/app/{chat,desktop,panel,settings,sidebar}/**` 五大垂直业务域的生产结构体（含具名 `struct` 与函数内联匿名 `struct`）严禁通过匿名嵌入或具名字段持有 `state.App` / `*state.App`（含 import 别名与包内类型别名），须改为显式窄子状态与 `*state.WindowScope` / `*state.PaneScope`（`internal/app/shell/**`、`internal/app/state/**`、`*_test.go` 及普通函数参数不受限）。生产代码只允许 `(*App).CommitActiveSession` 写 `App.CurrentID`，禁止在其他位置直接赋值、字面量初始化或取址；测试夹具不受限。调用方先绑定目标窗格，再提交会话；后台只读 `Runtime.CurrentSessionID()`。同 ID 不重复通知插件，定向更新草稿不得切焦。
6. **禁止回添已退役桥接符号**：生产与测试严禁回添 `ensureBus`、`EnsureCollabRuntime`、`RenderPopout`。
7. **禁止回添旧测试壳**：严禁回添 `shell/compat_*_test.go`、`compat_bridge_*`、`compat_state_*` 文件及 `shell/*_test.go` 裸 `&app{}`。
8. **`DispatchFn()` 必须逐点判空**：调用 `DispatchFn()` 前必须在当前作用域与控制流上显式判空，严禁直接链调 `DispatchFn()()` 或用 `HasDispatch`/同名遮蔽掩盖。

## 检查点

- 改动 `internal/app/**` 未引入五大业务域间横向 `import`，未在五大业务域生产结构体中引入具名或匿名 `state.App` 字段，未把新逻辑直接塞进 `internal/app/shell`。
- 后台协程均在启动前捕获 `c := ui.Current()`（或受控调度器）并通过 `c.Post` / `Window.Update` 回到主线程修改 UI 状态，并支持取消或忽略过期回调（如递增世代号 `gen`/`OpGen`）。
- 校验命令：`bash scripts/ci/check-app-concurrency.sh`、`PLUME_RACE_INCLUDE_SHELL=1 make race-changed`；改动 `check-app-concurrency.sh` 本身时补跑 `--self-test`。

## 事实来源

- `scripts/ci/check-app-concurrency.sh`、`scripts/ci/lib/app_concurrency_ast.go.tmpl`
- `internal/app/state/`、`internal/app/shell/wire*.go`
- `docs/features/backend-data-and-pure-mygo10-architecture.md`（第五、六、九章）
- 相关 rule：[`architecture-layout.md`](./architecture-layout.md)、[`mygo-runtime.md`](./mygo-runtime.md)、[`verification-e2e.md`](./verification-e2e.md)
