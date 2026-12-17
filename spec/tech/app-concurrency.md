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
5. **`state.App` 形状、业务域禁持、核心共享字段写入边界与新增字段提醒**：
   - **形状与业务域禁持**：`state.App` 严禁匿名嵌入及回添 `Bus` 文件或类型。`internal/app/{chat,desktop,panel,settings,sidebar}/**` 五大垂直业务域的生产结构体（含具名 `struct` 与函数内联匿名 `struct`）严禁通过匿名嵌入或具名字段持有 `state.App` / `*state.App`（含 import 别名与包内类型别名），须改为显式窄子状态与 `*state.WindowScope` / `*state.PaneScope`（`internal/app/shell/**`、`internal/app/state/**`、`*_test.go` 及普通函数参数不受限）。
   - **六项核心共享字段单点写入边界**（仅对生产代码生效，测试夹具不受限；缺失 `state.App` 或任一受保护字段直接报错）：
     - `App.CurrentID`：仅允许 `internal/app/state` 的 `(*App).CommitActiveSession` 对当前接收者赋值。调用方先绑定目标窗格再提交会话；后台只读 `Runtime.CurrentSessionID()`；同 ID 不重复通知插件，定向更新草稿不得切焦。
     - `App.Draft` 的视图指针只允许 `CreateDraftView` 和 `DetachDraftView` 写入。转正及拒启回滚须按实例摘除，主动丢弃通过 `DiscardDraftView` 先摘除再释放。业务域只持有所需操作，禁止持有 `&a.Draft`。
     - `App.History` 与 `App.HistoryIdx` 通过 `PushHistory`、`StepHistory`、`ReplaceCurrentHistory` 和 `RemoveHistorySessions` 维护。导航按钮通过 `CanStepHistory` 复用实际跳转规则。禁止在外部修改历史切片、借用地址或单独推进游标。
     - `SessionView.Queue` 由 `turnctl` 负责入队、编辑和出队。草稿转正先校验视图归属并提交待发快照，受理后再发布正式会话和投递插话。拒收保留原队列与代际，已受理的编辑落库失败按视图实例和代际复核后对账。由 `go test` 中的草稿接管、投递和队列回归用例校验。
     - `App.Sessions`：仅允许 `internal/app/state` 的 `(*App).ReplaceSessionList`、`InsertSessionSummary`、`PatchSessionSummary`、`RemoveSessionSummaries` 修改当前接收者的切片与摘要字段；其中 `(*App).ReplaceSessionList` 的生产直接调用仅限 `internal/app/shell.Run` 与 `internal/app/shell/sessionctl.(*Controller).ReloadSessions`，且严禁作为方法值或方法表达式传递/缓存。禁止在其余位置整表赋值、字面量初始化、取址（`&a.Sessions` / `&a.Sessions[i]` / `&a.Sessions[i].Field`）、索引/字段写入（含后续动态新增的 `session.Summary` 字段）、调用 `Summary` 指针接收者方法（如 `UnmarshalJSON`），或以 `append` 首参、`copy` 目的、`clear`、`slices.{Delete,DeleteFunc,Insert,Replace,Compact,CompactFunc,Reverse,Sort,SortFunc,SortStableFunc}`、`sort.{Slice,SliceStable}` 等原地修改。
     - `App.Views`：仅允许 `internal/app/state` 的 `(*App).AttachSessionView`（登记与按需空初始化）、`(*App).DetachSessionView`（`delete` 按实例摘除），以及 `internal/app/shell.newApp` 构造期空 `Views: map[string]*state.SessionView{}` 字面量（`EnsureSessionView` 复用 `AttachSessionView`，新建拒受回滚通过 `DiscardNewSessionView` 处置并复用 `DetachSessionView`）。禁止在其余位置重绑、非空初始化、按键写入、直接 `delete`/`clear` 或 `maps.{Copy,DeleteFunc,Insert}` 原地修改；`v := a.Views[id]` 后操作 `v.Loading` 等视图内部字段仍按主线程与业务规则放行。
   - **合法读取与别名覆盖边界**：主线程直接读取、`len`、比较、遍历、`session.Summary` 值接收者方法（`IsChild` / `SessionKind` / `SpawnOriginID` / `ParentID` / `TopLevelAncestor` / `IsSubsession`）、`copy` 来源、`append([]session.Summary(nil), a.Sessions...)` 展开源、`slices.Clone`/`maps.Clone` 独立副本排序/修改、独立同名结构体（含引用外部包字段）、同名遮蔽与重绑定局部变量、以及同包纯只读辅助函数均直接放行。AST + `go/types` 精确覆盖函数内别名链、解引用、类型别名、保留底层存储的类型转换、子切片、闭包捕获、分支汇合、以及仓库同包 `sessions()`/`views()` 读回调、借用字段与同包写辅助函数（带递归已访守卫）；普通同名函数、值接收者、嵌套匿名闭包、授权方法内写其他 `*App` 实例均不继承授权。跨包间接借用、容器再包装、嵌套指针（如 `Summary.Stop` / `SpawnedFromMeta`）写入、反射与 `unsafe` 列入人工评审，严禁借此绕过所有权。
   - **`state.App` 新增共享字段提醒（非阻断）**：当扫描根本身为 Git 顶层时，对比当前与基线（本地为 `HEAD`，`CI` 非空为 `HEAD^1`，可用 `PLUME_APP_FIELD_BASE_REF` 覆写）的 `internal/app/state/app.go` 具名字段集合，对新增或改名后的字段向 `stdout` 输出 `WARN [APP_FIELD]`（不影响退出码 0，也不掩盖硬违规；非 Git 夹具静默跳过）。
   - **跨窗共享状态**：会话窗和面板窗统一经 `state.App.EnqueuePopoutToast` 与 `DrainPopoutToasts` 管理提示，计数与代次由 `state` 私有持有，外部通过 `ToastCount` 读取。丢弃未转正的草稿统一调用 `sessionctl.Controller.DiscardDraft`。主窗和独立窗提交规则的回归入口为 `TestComposerSubmitGuardsAcrossWindows`。
6. **禁止回添已退役桥接符号**：生产与测试严禁回添 `ensureBus`、`EnsureCollabRuntime`、`RenderPopout`。
7. **禁止回添旧测试壳**：严禁回添 `shell/compat_*_test.go`、`compat_bridge_*`、`compat_state_*` 文件及 `shell/*_test.go` 裸 `&app{}`。
8. **`DispatchFn()` 必须逐点判空**：调用 `DispatchFn()` 前必须在当前作用域与控制流上显式判空，严禁直接链调 `DispatchFn()()` 或用 `HasDispatch`/同名遮蔽掩盖。

### 3. Rule 5 读写正反例速查

| 场景 | 合法写法（放行） | 禁止写法（拦截） |
| :--- | :--- | :--- |
| 列表读取与排序 | `list := slices.Clone(a.Sessions); sort.Slice(list, ...)` 或 `for _, s := range a.Sessions { _ = s.IsChild() }` | `sort.Slice(a.Sessions, ...)`、`sub := a.Sessions[1:]; slices.Reverse(sub)` |
| 摘要字段变更 | `a.PatchSessionSummary(id, func(s *session.Summary) { s.Pinned = true })` | `a.Sessions[i].Pinned = true`、`&a.Sessions[i]`、`a.Sessions[i].UnmarshalJSON(raw)` |
| 列表增删与全量发布 | `a.InsertSessionSummary(sum, 0)`、`a.RemoveSessionSummaries(removed)`；全量发布仅在 `shell.Run` / `sessionctl.(*Controller).ReloadSessions` 调 `a.ReplaceSessionList(list)` | `_ = append(a.Sessions, sum)`、`slices.DeleteFunc(a.Sessions, ...)`、其他入口调用或取 `a.ReplaceSessionList` 方法值 |
| 视图登记、摘除与内部状态 | `v, _ := a.EnsureSessionView(id); v.Loading = true`、`a.AttachSessionView(id, v)`、`a.DetachSessionView(id, v)`、`a.DiscardNewSessionView(id, v)` | `a.Views[id] = v`、`delete(a.Views, id)`、`clear(a.Views)`、`maps.Copy(a.Views, src)` |

## 检查点

- 改动 `internal/app/**` 未引入五大业务域间横向 `import`，未在五大业务域生产结构体中引入具名或匿名 `state.App` 字段，未把新逻辑直接塞进 `internal/app/shell`。
- 后台协程均在启动前捕获 `c := ui.Current()`（或受控调度器）并通过 `c.Post` / `Window.Update` 回到主线程修改 UI 状态，并支持取消或忽略过期回调（如递增世代号 `gen`/`OpGen`）。
- 生产代码修改 `state.App.{CurrentID,Sessions,Views,Draft,History,HistoryIdx}` 全部经 `internal/app/state` 唯一授权原语提交；新增 `state.App` 共享字段若触发 `WARN [APP_FIELD]`，须确认读者、所属模块、写入规则与失败恢复。
- 校验命令：`GOWORK=off bash scripts/ci/check-app-concurrency.sh`、`PLUME_RACE_INCLUDE_SHELL=1 make race-changed`；改动门禁脚本或模板时补跑 `GOWORK=off bash scripts/ci/check-app-concurrency.sh --self-test`。

## 事实来源

- `scripts/ci/check-app-concurrency.sh`、`scripts/ci/lib/app_concurrency_ast.go.tmpl`
- `internal/app/state/`、`internal/app/shell/wire*.go`
- `docs/features/backend-data-and-pure-mygo10-architecture.md`（第五、六、九章）
- 相关 rule：[`architecture-layout.md`](./architecture-layout.md)、[`mygo-runtime.md`](./mygo-runtime.md)、[`verification-e2e.md`](./verification-e2e.md)
