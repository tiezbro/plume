# Plume 原生 UI/UX 设计系统、五层原子封装与全子系统架构规范

本文档是 Plume 原生桌面端（基于 Go 与 MyGo `v1.0.0-beta.11` GPU 渲染引擎）**UI/UX 视觉令牌、动效物理参数、五层单向原子拓扑、组件组合范式与七大核心渲染子系统**的权威工程规格说明书。

相关单一事实源与执行清单：
- [前后端架构演进 TODO 与分阶段回归记录](ui-architecture-todo.md)
- 全仓分层与目录硬红线：[ADR-0005](../adr/0005-atomic-modular-architecture.md)
- 工程协作、CI 门禁与 MyGo 1.0 运行时契约：[AGENTS.md](../../AGENTS.md)
- L2 `internal/ui/` 包级目录速查：[internal/ui/README.md](../../internal/ui/README.md)
- 插件 v2 双层 UI 与沙箱边界：[插件市场与 v2 生态](./plugins-and-market.md)
- [前后端架构评审与演进方案](ui-architecture-evolution.md)

---

## 一、系统定位与五层单向拓扑全景

Plume 摒弃了传统桌面/Web 前端「业务状态与视图模板强耦合、主题/语言切换重建整棵组件树」的做法，建立在 **五层单向原子拓扑（`L0 MyGo Runtime → L2-0 Tokens → L2-1 Atoms → L2-2 Molecules → L2-3 Engines → L3 App Kit & Host`）** 与 **保留元素树加细粒度信号（Retained + Signals）** 模型之上。

整套 UI/UX 封装围绕三个不可妥协的工程目标展开：
1. **高聚合、零业务耦合**：`internal/ui/` 下全部 **33 个原子包（243 个手写生产 `.go` 文件、149 个测试文件）** 保持 **零 `*state.App`、零 `internal/core/*`、零 `internal/plugin/host`、零 `pkg/pluginsdk` 依赖**；除 `tokens/codetheme` 读取代码主题词条外，L2 全系零 `infra/locales` 导入，所有可本地化文案均由 `Labels` / `Spec` 结构体或响应式 `func() string` 闭包注入。
2. **零节点树销毁重建**：明暗主题平滑过渡、自定义皮肤切换、中英语言热切换与系统「减弱动态效果（Reduce Motion）」变更全程**不销毁重建任何组件节点**，仅驱动细粒度样式信号求值或画布局部 `el.Repaint()`。
3. **纯 GPU 120FPS 硬件合成与终态 `0fps` 节电**：严禁触发 CPU 蒙版光栅化（`Element.Mask` / `ClipPath`）与 Metal `waitLast()` 管线停顿；连续动画按物理状态申请帧率，一旦落定立即停止续帧降至 `0fps`。

### 1.1 五层单向依赖与子系统全景架构图

```mermaid
flowchart TB
    subgraph Guardrails["全局四条底层工程契约（CI AST 门禁机械守卫）"]
        G1["1. 三态数据分离<br/>App领域态 · 局部State · Now时钟"]
        G2["2. Oklab 连续主题<br/>DarkMix∈[0,1] 零重建混色"]
        G3["3. 零 ClipMask 铁律<br/>双/三层圆角Clip + 纯GPU着色器"]
        G4["4. 动态帧率与停钟<br/>60/30/25/24fps 按需 · 终态0fps"]
    end

    subgraph L3["L3 业务 UI 装配与套件胶水层（internal/app/* · 唯一接触 *state.App 与 infra/locales）"]
        L3Kit["state/kit (+enginecaps/modelpicker/pane)<br/>EditorView(Untrack) · DiffView(唯一Dynamic)<br/>GuardNestedEditorScroll · 多窗格编辑器克隆"]
        L3Anim["state/anim (12文件)<br/>面板折叠编排 · 呼吸点/思考球/转圈器<br/>列表与横向滚动物理包装"]
        L3Host["desktop/overlays · chat/markdown · settings/dialog · desktop/overlays/environment<br/>单向注入 Spec/Labels/Hooks · 三级 Escape 路由<br/>多窗口 Toast 归属 · 凭据脱敏 · 5区注册制环境卡片"]
    end

    subgraph L2E["L2-3 自洽渲染引擎层（internal/ui/engines · 12 包 / 107 生产文件 · 跨帧有状态子系统）"]
        EMd["markdown + diagram/spans/syntax/tail (5包·39文件)<br/>单 ViewElement 流式零闪白 · blockRow 增量 Diff<br/>纯离线 LaTeX 公式与 Mermaid 六类图表"]
        ERich["richinput (12文件)<br/>richtext 内核 · Markdown↔@胶囊双向编解码<br/>双代际 IME 守卫 · 2..8行自适应增高"]
        EAnn["annotate (12文件)<br/>ViewportMapping 双向像素映射 · 8 标注工具<br/>马赛克分块缓存 + 按需绝对定位 TextAreaBase"]
        ENative["nativeui (12文件) & pluginsurface (12文件)<br/>ui 块 22 类白名单原生组件 & 8 项硬门限<br/>pkg/uischema 60Hz 快照投影 & 零 IPC ToolLine"]
        EBack["backdrop + liquidglass (2包·13文件)<br/>7 滤镜纯 Go 离屏烘焙缓存 · GIF 保动效叠加<br/>无偏色微噪点 Grain & 实时光学折射玻璃"]
        EThink["thinking (7文件)<br/>9 种情绪态 3D 球面点阵思考球"]
    end

    subgraph L2M["L2-2 分子复合控件层（internal/ui/molecules · 9 包 / 59 生产文件 · 标准复合控件与浮层）"]
        MForm["form (12文件 · Satin 表单)<br/>Field 内联报错零弹窗 · TextField/Search/NumberDraft<br/>Select · Switch · Segmented(EdgeTrack) · DateRange"]
        MOver["overlay (11文件) & overlay/lightbox (3文件)<br/>Popover 三层零蒙版底座 → Dropdown/Menu/CommandMenu<br/>ModalDialog/Confirm · ComputeSeenPart 共享元素灯箱"]
        MTbl["table (5文件) & docgrid (3文件)<br/>table: 零竖线 · tnum · rowIndexMap+ui.For 零重建<br/>docgrid: 多表标签栏 + 列宽缓存 + 双向虚拟化切片"]
        MCode["codeview (5文件) & diffstream (4文件)<br/>ExecCard / OutputCard / CodeBox / ImageDiff<br/>默认紧凑截断预览 + 原地展开（零内部滚动条）"]
        MPlan["agentplan (9文件) & agentplan/status (7文件)<br/>Arc 6 态整卡弹簧收展计划树 · 拖拽/原地编辑 · 灵动岛胶囊"]
    end

    subgraph L2A["L2-1 原语与原子层（internal/ui/atoms · 8 包 / 54 生产文件 · 交互状态机与最小视觉单元）"]
        APrim["primitive (5文件 · 核心交互基座)<br/>ClickableBox (13 BoxTone × 8 RadiusToken)<br/>Surface · BackdropBlur · FocusRing · Text(含安全扫光)"]
        AAct["action (9文件)<br/>Button(9色调×5尺寸) · IconButton · Chip · Copy<br/>DropdownChevron · AnimatedIconGroup(120图标分层弹簧)"]
        ADisp["display (12文件) & feedback (4文件)<br/>AgentAvatar(16色) · MascotPicker · Collapse · DiffStat<br/>EmptyState · NoticeBar · Banner · ToastCard"]
        ALay["layout (12文件) + layout/viewport (1文件)<br/>NativeScroll · 橡皮筋横滑物理阻尼 · ResizeScrollAnchor"]
        AGpu["edgefade (1文件) & mascot (10文件)<br/>Kage ColorEffect 四边预乘Alpha渐隐 + TopClear<br/>Pebble/Ghost/Cube/Pixel 四家族 × 7态 0fps停钟"]
    end

    subgraph L2T["L2-0 设计令牌层（internal/ui/tokens · 4 包 / 23 生产文件 · 零组件依赖的视觉与时间常数）"]
        TTheme["theme (11文件)<br/>11档字阶 · 10档间距 · 7档高度 · 7档圆角<br/>Palette · DarkMix Oklab · DialogMotionTrack · GPU effects"]
        TMotion["motion (7文件)<br/>14档时长 · 11条Satin缓动曲线 · StripColorLag<br/>OverlayMenu/Dialog · EdgeTrack · FlightPose"]
        TIcons["icons (3文件)<br/>218 单色线形 SVG (24×24/1.85px)<br/>26 双主题 BrandBadge · FileLook"]
        TCode["codetheme (2文件)<br/>19 款浅/深语法高亮色板<br/>WCAG AA 行内对比度"]
    end

    subgraph L0["L0 MyGo v1.0.0-beta.11 原生 GPU 渲染与响应式运行时底座"]
        MyGo["Retained 保留元素树 · Signals/Memo/Watch · 双遍布局引擎(Pass-1/Pass-2 Placer) · Metal Painter & Kage Shader · 原生无障碍与 IME"]
    end

    Guardrails -.-> L3
    L3 --> L2E
    L2E --> L2M
    L2M --> L2A
    L2A --> L2T
    L2T --> L0
```

### 1.2 全量 33 个 `internal/ui/` 原子包与文件矩阵（对标最新源码）

三平台导入矩阵覆盖 **227 个双模块生产 Go 包**。 `internal/ui/` 严格遵守「目录扇出 `≤ 7`、单包手写生产文件 `≤ 12`、单文件 `≤ 650` 行」硬红线：

| 层级 | 包路径（相对 `internal/ui/`） | 生产 / 测试文件 | 允许的本仓依赖（`check-imports.sh`） | 核心职责与代表导出 |
| :--- | :--- | :---: | :--- | :--- |
| **L2-0** | `tokens/theme` | `11 / 7` | `tokens/motion` | 字阶/间距/高度/圆角令牌、`Palette`、`DarkMix` Oklab 混色、`ParseHex`/`ParseHexOr`、窗口 `Bind`/`ThemedBox`、`DialogMotionTrack`、`DialogScaleFadeEffect` |
| **L2-0** | `tokens/motion` | `7 / 3` | 零本仓依赖 | 14 档时长、11 条 Satin 曲线、`StripColorLag`、`OverlayMenu`/`OverlayDialog`、`InteractiveTransition`、`EdgeTrack`、`FlightPose` |
| **L2-0** | `tokens/icons` | `3 / 3` | 零本仓依赖 | `218` 枚 `24×24` `1.85px` 单色 `currentColor` SVG、`26` 枚双主题 `BrandBadge`、`ResolveColoredToolBadge`、`FileLookFor` |
| **L2-0** | `tokens/codetheme` | `2 / 1` | `tokens/theme`, `infra/locales` | 浅/深代码高亮主题、`SyntaxColors`、`SingleModeTheme`、`ResolveInlineColors`、`ContrastRatioHex` |
| **L2-1** | `atoms/primitive` | `5 / 3` | `tokens/{motion,theme}` | `ClickableBox`（13 `BoxTone` × 8 `RadiusToken` + `HostElement`）、`Surface`、`BackdropBlur`、`ApplyFocusRing`、`Text`（含安全流光扫光） |
| **L2-1** | `atoms/action` | `9 / 4` | `atoms/primitive`, `tokens/{icons,theme}` | `Button`（9 色调 × 5 尺寸）、`IconButton`、`Chip`、`CopyButton`/`CopyPillButton`、`DropdownChevron`、`AnimatedIcon`/`AnimatedIconGroup` |
| **L2-1** | `atoms/display` | `12 / 9` | `atoms/{mascot,primitive}`, `tokens/{motion,theme}` | `Card`、`Badge`、`AgentAvatar`/`AvatarPile`、`MascotPicker`、`DiffStat`、`DividerRow`、`InlineChips`、`SegmentedBar`、`Collapse` |
| **L2-1** | `atoms/feedback` | `4 / 4` | `atoms/primitive`, `tokens/theme` | `EmptyState`、`NoticeBar`（轻量恢复/状态提示条）、`StatusDot`、`Banner`、`ToastCard` |
| **L2-1** | `atoms/layout` | `12 / 8` | `atoms/primitive`, `tokens/{motion,theme}` | `NativeScroll`、`AttachNativeListPhysics`、`AttachNativeHorizontalPhysics`、`ResizeScrollAnchor`、`EdgeResizer`、`SplitPaneToggle`、`OverlayScrollbar` |
| **L2-1** | `atoms/layout/viewport` | `1 / 1` | 零依赖纯几何算法 | `ClampScrollY`、`VisibleRange`、`ScrollOffsetForRow`（供虚拟列表与网格共用） |
| **L2-1** | `atoms/mascot` | `10 / 2` | `tokens/theme` | Pebble / Ghost / Cube / Pixel 四大家族 × 7 连续表情态、`420ms` 融合、视线追踪弹簧、`56px` 紧凑构图、终态 `0fps` 停钟 |
| **L2-1** | `atoms/edgefade` | `1 / 1` | 零本仓依赖（直调 `mygo/ui/shader`） | Kage `ColorEffect` 四边预乘 Alpha 渐隐 + `TopClear` 吸顶挖空、`Attach`、`AttachVerticalScroll` |
| **L2-2** | `molecules/form` | `12 / 6` | `atoms/{action,primitive}`, `molecules/overlay`, `tokens/{icons,motion,theme}` | `Field`、`TextField`、`SearchBox`、`PopoverSearchBar`、`NumberField`+`CommitNumberDraft`、`Select`、`Switch`、`Segmented`、`Slider`、`ColorField`、`DateRangePicker` |
| **L2-2** | `molecules/overlay` | `11 / 13` | `atoms/{action,layout,primitive}`, `tokens/{icons,motion,theme}` | `Popover`、`PopoverHost`、`PointerHoverGate`、`Dropdown`、`MenuItem`/`MenuItemShell`、`ContextMenu`、`CommandMenu`、`BindDialogHost`、`ModalDialog`、`ConfirmDialog` |
| **L2-2** | `molecules/overlay/lightbox` | `3 / 1` | `atoms/primitive`, `tokens/{motion,theme}` | `Trigger`、`CaptureOrigin`、`FlightController`、`View`（单层连续进度共享元素图片灯箱） |
| **L2-2** | `molecules/table` | `5 / 4` | `atoms/{layout,primitive}`, `tokens/{icons,motion,theme}` | `Table`（0 竖线 + `tnum` + `ui.For` 零重建）、`HorizontalScrollThumb`、`SectionBlock`、`SettingRow`、`EnvironmentRow`/`EnvironmentSplitRow` |
| **L2-2** | `molecules/docgrid` | `3 / 1` | `atoms/{feedback,layout,primitive}`, `molecules/table`, `tokens/{icons,theme}` | `Build`、`State`、`ComputeColumnWidths`、`VisibleRange`（Excel/ODS/SQLite 多表双向虚拟化只读网格） |
| **L2-2** | `molecules/codeview` | `5 / 1` | `atoms/{action,primitive}`, `tokens/{icons,motion,theme}` | `ExecCard`、`OutputCard`、`CodeBox`、`ClipSpansForPreview`、`TokenizeShell`/`TokenizeJSON`（零内部滚动条原地展开） |
| **L2-2** | `molecules/diffstream` | `4 / 3` | `atoms/{action,primitive}`, `molecules/form`, `tokens/{icons,theme}` | `Toolbar`、`FileItem`、`StatRow`、`CommentsBar`/`CommentComposer`、`ImageDiff` |
| **L2-2** | `molecules/agentplan` | `9 / 9` | `atoms/{action,display,layout,primitive}`, `tokens/{icons,theme}` | `Card`（整卡弹簧收展 / Draft 拖拽编辑 / Running 多步轨迹 / 6 态矢量图标 / 单步耗时） |
| **L2-2** | `molecules/agentplan/status` | `7 / 6` | `atoms/{action,display,layout,mascot,primitive}`, `tokens/{icons,motion,theme}` | `StatusIsland`（主会话多智能体灵动岛胶囊、呼吸点阵与悬停上拉面板） |
| **L2-3** | `engines/markdown` | `12 / 28` | `atoms/layout`, `engines/markdown/{spans,syntax,tail}` | `View`、`Stream`、`StreamFrom`、`PrepareDocument`、`CodeBlockView`、`LocalFileImages`（单实例流式增量排版主引擎） |
| **L2-3** | `engines/markdown/diagram` | `12 / 1` | `tokens/theme` | `RenderMath`（纯离线 LaTeX 数学公式排版）、`ParseMermaid`/`RenderMermaid`（6 类 Mermaid 图表原生渲染） |
| **L2-3** | `engines/markdown/spans` | `5 / 1` | `engines/markdown/syntax` | `Builder`、`Para`、`Piece`、`AppendCodeSpan`、`ChunkFading`（行内富文本跨度构建） |
| **L2-3** | `engines/markdown/syntax` | `8 / 3` | 零本仓依赖 | `CodeLanguage`、`ParseHTMLDetails`/`ParseHTMLContainer`、`SplitFilePathAndLine`、`Reveal`、`AlertIcon` |
| **L2-3** | `engines/markdown/tail` | `2 / 1` | 零依赖纯字符串容错 | `CompleteStreamTail`（流式末尾未闭合代码块/粗体/行内公式的零闪烁补全） |
| **L2-3** | `engines/nativeui` | `12 / 2` | `atoms/{action,display,primitive}`, `molecules/{form,table}`, `tokens/{icons,theme}` | ```` ```ui ```` 声明式 DSL 解析、安全表达式求值、8 项硬门限校验、22 类白名单原生组件渲染与复制转 Markdown |
| **L2-3** | `engines/pluginsurface` | `12 / 7` | `pkg/uischema`, `atoms/{action,display,edgefade,layout,primitive}`, `molecules/form`, `tokens/{icons,motion,theme}` | `State`、`SetSurfaces`（60Hz 不可变轻槽位投影）、本地草稿隔离、`EvalToolLine` 零 IPC 工具行求值 |
| **L2-3** | `engines/richinput` | `12 / 8` | `tokens/theme` | `View`、`State`、`ParseMarkdownWithChips`/`SerializeMarkdown`、`:followup` 幽灵续写、`ActiveMarkdownSyntaxHint` |
| **L2-3** | `engines/annotate` | `12 / 3` | `atoms/primitive`, `tokens/{icons,theme}` | `BuildCanvasWithOptions`、`ViewportMapping`、8 标注工具、马赛克缓存、就地文本编辑、`ExportPNG`/`ExportRegionPNG` |
| **L2-3** | `engines/backdrop` | `3 / 1` | 零本仓依赖 | `Cache`、`BakeEffect`（7 种背景图滤镜纯 Go 离屏烘焙）、`PreservesAnimation`、`DrawGrain` 无偏色磨砂微噪点 |
| **L2-3** | `engines/backdrop/liquidglass` | `10 / 2` | `tokens/theme` | Kage 光学折射透镜/波前/氛围辉光着色器、`BuildEffectHost`、`BuildSlideToConfirm` |
| **L2-3** | `engines/thinking` | `7 / 2` | 零本仓依赖 | `ResolvePreset`、`BuildFrameInto`、`PaintFrameWithScratch`（9 种情绪态 3D 球面点阵思考球） |

---

## 二、贯穿全栈的四条底层工程契约与代码范式

### 2.1 三态分离的数据所有权契约
任何 UI 组件严禁把持久化领域状态、瞬态交互信号与物理动画帧时钟混杂在同一结构中：
- **领域持久化态（L3 `state.App` / `state.Runtime`）**：会话消息树、模型配置、工作区 Git 状态等仅存于 L3，经只读快照结构体或闭包（`func() T`）单向喂入 L2。
- **组件瞬态交互态（显式 `State` 结构体或 `*ui.Signal[T]`）**：滚动偏移（`*ui.ScrollState`）、表格页签与列宽缓存（`docgrid.State`）、标注拖拽撤销栈（`annotate.CanvasState`）、数字编辑草稿（`number_draft.go`）由调用方显式持有或组件局部信号托管，切主题/切语言时原位保留。
- **连续物理动画时钟（`Draw` 阶段 `painter.Now()`）**：如 `Segmented` 的双沿差速滑块（`motion.EdgeTrack`）、`Mascot` 姿态融合、`primitive.Text` 安全扫光与 `Lightbox` 共享元素飞行，一律在 `Draw` 回调内基于 `painter.Now()` 采样相对布局坐标（`LayoutBounds()`），免疫离屏缓存、父容器 `Pose` 缩放与异步布局重排。

### 2.2 零重建响应式主题与多语言契约
- **连续 `DarkMix` Oklab 插值**：窗口根部通过 `theme.Bind(palRes)` 绑定响应式色板（同步驱动 `c.SetThemes` 让 `s.Palette.*` 零重建插值）；局部嵌套预览/无头单测作用域使用 `theme.With(p, ...)` / `theme.ThemedBox(p, ...)`，延迟生成的 `ui.List` / `ui.Show` / `ui.For` 子树自动继承局部作用域色板。
- **4 阶量化降频（`theme.QuantizedDarkMix`）**：针对会触发整块重排或重新词法高亮的重组件（Markdown 排版、原生 `ui.Theme`），按 `0 / 0.25 / 0.5 / 0.75 / 1` 五点量化步进，兼顾顺滑视觉与极低 CPU 开销。
- **严禁裸写布尔硬切与值传 `Palette`**：所有组件构建函数只通过 `r := theme.Reader()` + `theme.ColorOf` / `theme.StyleOf` / `s.Palette.*` 取色；`Draw` 回调内用 `r.Peek()` 读取并外挂 `theme.RepaintOn(el, r)`（严禁在 `Draw` 中调 `r.Get()`）。

```go
// 正确：零重建响应式取色 + Oklab 连续插值 + 主题期自动清洗 Colors 滞后
r := theme.Reader()
box := ui.Box().Style(
    theme.HoverOf(r),
    theme.StyleOf(r, func(cur theme.Palette) s.Attr {
        bg := cur.Danger.Alpha(theme.Lerp(0.10, 0.16, cur.DarkMix))
        return s.Of(s.Radius(cur.RBtn), s.Background(bg), s.TextColor(cur.Danger))
    }),
)

// 错误：严禁值传 Palette、if p.Dark 布尔硬切、裸调 s.Transition 或在 Draw 内调用 r.Get()
// if p.Dark { bg = s.Hex("#2a1a1b") } else { bg = s.Hex("#fff0f0") }
// el.Style(s.Transition(...))
```

- **零 `langInBody` 语言热切换**：挂载期构建函数体**严禁直接调用 `c.Locale()` 或 `i18n.Locale()`**（否则置位 MyGo `e.langInBody = true` 导致切语言全树重建）；所有多语言文案必须包在 `func() string`、`ui.NewMemo`、`ui.Watch` 或 `ui.DynamicOn` 键函数中读取。
- **减弱动效实时热响应与防零值退化**：严禁缓存静态 `p.Reduced`；统一通过 `theme.Reduced()` / `theme.ReducedOf(r)` 订阅。MyGo 零值 `ui.Animation{}` 会退化为 **500ms 默认弹簧**，瞬切必须走 `theme.AnimateToOrJump`、`theme.JumpOrAnimate`、`theme.AnimatePoseOrInstant` 或 `motion.OverlayAnim(enter, reduced)`（后者在 `reduced == true` 时显式返回 `ui.Animation{Duration: -1}`）。

### 2.3 零 `ClipMask` 硬件合成与离屏纹理纪律
- **零 `Element.Mask` / 零 `ClipPath`**：所有圆角容器、弹窗、灯箱、吉祥物与边缘渐隐严禁挂载 CPU 遮罩，确保真机 Metal 采样 `clipMasker == 0 / waitLast == 0`。需要同时具备「外阴影/微缩放」与「内容圆角裁剪」时，必须拆分为**外层无裁剪承载阴影/变换 + 内层 `s.Overflow(s.Clip)` 硬件圆角裁剪**的双层或三层结构。
- **禁裸调 `el.Cache()`**：明暗主题渐变过渡期间，裸 `el.Cache()` 会导致每帧失效重建离屏纹理反而劣化帧率，由 `scripts/ci/check-theme-transitions.sh` 机械拦截。

### 2.4 动态帧率调度与终态 `0fps` 停钟契约
自绘连续动画禁止启动后台永动 `Ticker` 或无条件 `painter.RepaintNext()`；必须按当前状态向渲染器申请精确帧率并在落定后归零停钟：

| 自绘动画子系统 | 运行帧率策略 | 归零停钟条件（`0fps`） |
| :--- | :--- | :--- |
| `atoms/mascot`（四大家族） | 活跃/融合态 `60fps`；待命呼吸 `24fps`；Pixel 复古步进 `25fps`（`40ms` 步进） | 进入 `Done / Error / Stopped` 且 `420ms` 融合完成、`Static/Paused` 或 `ReduceMotion` |
| `atoms/primitive.Text`（安全流光） | 扫光开启时 `30fps`（周期 `1800ms`）；波段未命中可见宽 `spanW` 时零着色器直绘 | `Glide() == false` 或 `ReduceMotion == true` |
| `molecules/form.Segmented` | 双沿差速推进期续帧 | 前导/尾随双沿抵达目标 `LayoutBounds()` 收敛误差内 |
| `molecules/overlay/lightbox` | 共享元素飞行与暗幕同步推进期续帧 | 展开落位 `1×`、回正完毕或回飞关闭完成 |

---

## 三、设计令牌体系详表（`tokens/theme`、`tokens/motion`、`tokens/codetheme`）

所有 `internal/ui/*` 组件与 `internal/app/*` 界面严禁散落魔法数字或硬编码 `#hex` 色值，全部视觉节奏与动效参数必须从 `tokens/*` 唯一事实源读取。

### 3.1 排版字阶、间距刻度、控件高度与同心圆角阶梯（`tokens/theme/tokens.go` & `palette.go`）

**字阶刻度（11 档，字重仅用三档 `WeightRegular 400` / `WeightMedium 500` / `WeightSemibold 600`，避免滥用 700/800）**：

| 常量名 | 像素值 | 典型应用场景 |
| :--- | :---: | :--- |
| `theme.FontDisplay` | `24` | 启动欢迎大标题、空状态主展示头 |
| `theme.FontH1` | `20` | 设置页/工作台一级标题 |
| `theme.FontH2` | `16` | 面板主标题、大弹窗标题 |
| `theme.FontH3` | `14.5` | 分区小节主标题 |
| `theme.FontTitle` | `14` | 卡片标题、弹层标题、`Button SizeXL` |
| `theme.FontBody` | `13.5` | 对话正文、常规阅读内容 |
| `theme.FontControl` | `13` | 表单输入、下拉选项、`Button SizeLG`、菜单项 |
| `theme.FontSmall` | `12.5` | 次级列表、`Button SizeMD`、紧凑项 |
| `theme.FontCaption` | `12` | 表单 `Hint`/报错说明、计时器、辅助元数据 |
| `theme.FontLabel` | `11.5` | 细标签、`Button SizeXS/SM`、快捷键键帽 |
| `theme.FontMicro` | `10.5` | 微角标、密集数字徽章 |

**间距刻度（4px 主阶梯；16 以下保留 2px 档仅用于控件内部紧凑排版）**：
`Space2 (2)` · `Space4 (4)` · `Space6 (6)` · `Space8 (8)` · `Space10 (10)` · `Space12 (12)` · `Space16 (16)` · `Space20 (20)` · `Space24 (24)` · `Space32 (32)`；外加卡片内衬基准 `CardInset = 4`。

**控件高度档位（7 档统一垂直节奏）**：

| 常量名 | 高度（px） | 适用控件 |
| :--- | :---: | :--- |
| `theme.HeightXS` | `22` | 紧凑标签、内联小药丸、`Button SizeXS` |
| `theme.HeightSM` | `24` | 行内微型动作钮、紧凑分段器、`Button SizeSM` |
| `theme.HeightCompact` | `26` | 芯片选项、紧凑表单项 |
| `theme.HeightMD` | `28` | 常规工具栏/面板/表格内按钮与搜索框、`Button SizeMD` |
| `theme.HeightDefault` | `30` | 常规表单输入框、分段器、审批按钮、`Button SizeLG` |
| `theme.HeightForm` | `32` | 弹窗标准输入框、主导航图标按钮 |
| `theme.HeightLG` | `34` | 弹窗底部主操作按钮、浮层搜索条、`Button SizeXL` |

**同心圆角阶梯（严格随容器高度匹配，宁克制不臃肿）**：

| `Palette` 字段 | `primitive.RadiusToken` | 像素值 | 嵌套关系与使用红线 |
| :--- | :--- | :---: | :--- |
| `p.RXS` | `RadiusXS` | `6` | 微标签、状态徽章、小角标、行内短条（**禁用于卡片外框**） |
| `p.RSM` | `RadiusSM` | `8` | 小图标钮、紧凑列表行、卡片内小操作钮（**禁用于大弹窗**） |
| `p.RBtn`（`CornerRadius`） | `RadiusBtn` | `10` | 标准按钮、单行输入框、浮层菜单同心行（`PopoverRowRadius() = RCard - CardInset = 10px`） |
| `p.RCard` | `RadiusCard` | `14` | 内嵌业务卡片（Agent Plan、展开态灵动岛、审批浮卡、侧边面板卡、菜单浮层） |
| `p.RDialog` | `RadiusDialog` | `18` | 全屏大模态弹窗（设置、`Cmd+K`、换肤工坊、确认窗）与底部多行主输入框外框（**禁用于矮卡片**） |
| `p.RBubble` | — | `18` | 用户消息气泡（与 `RDialog` 齐平，避免气泡比大窗更圆） |
| `p.RPill` | `RadiusPill` | `999` | 全胶囊（**仅限高度 `≤ 28px` 的极矮药丸标签、工具胶囊与主次胶囊按钮**） |

### 3.2 `Palette` 语义色阶与唯一色值源（`tokens/theme/palette.go` & `tokens.go`）
Plume 遵循 **Satin 去 AI 味视觉纪律**：界面以中性灰阶明度微阶差建立层次，颜色只表达语义状态；普通卡片零阴影且悬停不上浮，阴影仅用于 `ShadowPopover` 与 `ShadowDialog`。
- **表面层级（7 阶）**：`WindowBg` / `WindowTint`（开启 macOS `VibrancyHUD` 时明暗过渡期经 `WindowOuterColor` 钟形正弦包络 `sin(π·DarkMix)*0.72` 柔和缓冲底层 `NSVisualEffectView` 瞬切）→ `Shell`（浅 `#ffffff` / 深 `#191919`）→ `Sidebar` / `SidebarSurface` → `Card` → `CardHover` → `Elevated` → `Float`（浮层/菜单表面）；另设 `Input`、`BubbleUserBg`、`ComposerTray`、`CodeBg`、`InlineCodeBg`。
- **分割线（3 阶）**：`LineSoft`（极轻行内线）< `Line`（常规边界/表行 `1px` 横线）< `LineFloat`（浮层外框高对比细边）。
- **前景与图标（5 阶）**：`Ink`（主文案）> `Icon`（`80%` 混合主交互图标色，悬停统一提亮至 `Ink`）> `InkMuted`（`72%` 次级文案）> `IconMuted`（`64%` 装饰/折叠图标）> `InkFaint`（`54%~56%` 占位符/禁态）。
- **状态与语义色（唯一色源）**：5 预设强调色 `AccentBlue (#339cff)`、`AccentViolet (#8b5cf6)`、`AccentEmerald (#10b981)`、`AccentAmber (#f59e0b)`、`AccentRose (#f43f5e)`；状态色 `Ok`、`Warning`、`Danger`、`Violet` 及 `Chart2/3/5`；扩展语义色统一走 `FolderIconColor(darkMix)`、`FileExtColor(ext, p)`、`AttachmentKindColor(kind, p)` 与 `ContextSegmentColor(key, p)`（涵盖 `messages`、`tools`、`memoryFiles`、`skills`、`systemPrompt`、`subagents`、`plugins`、`mcpTools`）。

### 3.3 全站动效时长、11 条缓动曲线与颜色滞后清洗（`tokens/motion`）

**14 档标准时长常量（`curves.go` & `overlay_motion.go`）**：

| 常量 | 时长 | 对应交互语义 |
| :--- | :---: | :--- |
| `DurationOverlayCrispOut` | `75ms` | 高频补全菜单（`/`、`@`、`$`）原位极速退场 |
| `DurationOverlayOut` / `DurationOverlayCrispIn` | `110ms` | 标准浮层原位微缩退场 / 高频补全菜单极速入场 |
| `DurationInstant` | `120ms` | 悬停色、按压微缩即时反馈（`InteractiveHoverSpec` / `InteractivePressSpec`） |
| `DurationSmallOut` | `140ms` | 小型元素退场（Tooltip、勾选、小徽标） |
| `DurationOverlayIn` / `OverlayDialogOutMs` | `150ms` | 标准浮层原位微缩入场 / 模态对话框退场 |
| `DurationSmall` | `180ms` | 输入框聚焦描边（`InteractiveFocusSpec`）、Toast、小型元素入场 |
| `DurationMediumOut` | `190ms` | 中型抽屉/面板退场（短约 1/3） |
| `OverlayDialogInMs` / `DurationLightboxReset` | `220ms` | 模态对话框原位微缩入场 / 灯箱缩放平移态回正至 `1×` |
| `DurationLightboxBack` / `DurationLightboxBackdrop` | `260ms` | 灯箱原位回飞关闭 / 灯箱暗幕同步淡变；`SwitchOvershootAnim` 圆钮弹动 |
| `DurationSpring` / `DurationMedium` | `270ms / 280ms` | 弹簧过冲反馈 / 中型对话框与抽屉展开 |
| `DurationLightboxOpen` | `340ms` | 灯箱从原位可见区非线性飞出展开 |
| `DurationLarge` | `400ms` | 大型整页切换、全屏工作台切换 |
| `DurationStagger` | `40ms` | 列表子元素错峰延迟间隔 |

**11 条标准缓动曲线（精确参数）**：

| 曲线名 | 数学定义 | 适用场景 |
| :--- | :--- | :--- |
| `EaseOut` | `cubic-bezier(0, 0, 0.58, 1)` | 进入、悬停、按下与常规展开 |
| `EaseOutStrong` | `cubic-bezier(0.22, 1, 0.36, 1)` | 小件落定、容器内错峰子元素、常规弹窗 |
| `EaseIn` | `cubic-bezier(0.42, 0, 1, 1)` | **仅用于退场离开**（加速收走不拖沓） |
| `EaseInOut` | `cubic-bezier(0.42, 0, 0.58, 1)` | 留在屏上的换位与尺寸过渡 |
| `EaseOvershoot` | `cubic-bezier(0.34, 1.56, 0.64, 1)` | 小型确认反馈（Toast、Switch 圆钮、TagPop、勾选） |
| `EaseOpen` | `cubic-bezier(0.32, 0.72, 0, 1)` | 抽屉、侧边栏、卡片详情收展 |
| `EaseSpring` | 11 关键帧分段线性过冲表 | 拖拽或滑动松手后的弹性回弹 |
| `EaseLinear` | `f(t) = t` | **仅用于**旋转加载与匀速进度条 |
| `SatinOpen` | `cubic-bezier(0.2, 0.9, 0.3, 1.0)` | 菜单 `150ms` 原位微缩入场、对话框 `220ms` 入场、灯箱 `340ms` 展开（丝滑零回弹） |
| `SatinBack` | `cubic-bezier(0.26, 0.68, 0.3, 1.0)` | 灯箱 `260ms` 原位回飞（起手轻柔不突跳、落地干脆） |
| `SatinInOut` | `cubic-bezier(0.4, 0.0, 0.2, 1.0)` | 灯箱 `220ms` 缩放/平移态回正至 `1×` |

**触感微缩放与颜色滞后清洗（`StripColorLag`）**：
- 按压缩放分三档：列表行 `InteractiveRowPressScale = 0.985`、标准按钮 `InteractiveButtonPressScale = 0.97`、图标钮与通用按钮 `theme.PressScaleDown = 0.94`（松手 `280ms` 弹簧 `Bounce = 0.06`）。
- 当全局处于明暗 Oklab 渐变期（`cur.Animating == true`），`motion.SanitizeSpec(sp, cur.Animating)` 自动调用 `StripColorLag` 剥离 `Colors` 与 `Shadow` 过渡（若原 `Transition` 标志全空则先显式展开 `Opacity/Radius/Pose/ClipInset` 防止 MyGo 默认全量开启），避免局部控件的颜色过渡与全局主题插值叠出双动画拖尾；组件一律经 `theme.HoverOf(r)` / `theme.HoverWithOf(r, sp)` / `theme.MotionAttr(sp)` 调用，严禁裸写 `ui.Animate` 或 `s.Transition`。

---

## 四、底层交互元原语与动作原子体系（`atoms/primitive` & `atoms/action`）

### 4.1 统一交互基座 `primitive.ClickableBox`
`internal/ui/atoms/primitive/clickable_box.go` 是全站可点击控件的单一状态机底座，所有按钮、菜单项、选项行、芯片与可点击卡片行均应优先组合它，杜绝散落手写 `ui.ButtonBase` 五态样板。

**13 种 `BoxTone` 语义色调矩阵（全部经 `ResolveBoxColors` 基于 `DarkMix` 连续求值）**：

| `BoxTone` | 常态底色 / 描边 / 前景 | Hover / Press 底色 | Highlighted（Active/Selected） | Disabled 表现 | 典型用途 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `ToneGhost` | 透明 / 无 / `Ink` | `CardHover` / `Elevated` | `CardHover` | 透明 / `InkFaint` | 菜单项、列表行、轻按钮 |
| `ToneSoft` | `Card` / 无 / `Ink` | `CardHover` / `Elevated` | `CardHover` | `Card` / `InkFaint` | 柔和填充按钮、快捷芯片 |
| `ToneCard` | `Card` / `Line` / `Ink` | `CardHover` / `Elevated` | `CardHover` + `LineFloat` | 透明 / `LineSoft` / `InkFaint` | 下拉触发器（`Select`）、卡片按钮 |
| `ToneSecondary` | `CardHover` / 无 / `Ink` | `Elevated` / `Elevated` | `Elevated` | `Card` / `InkFaint` | 弹窗次操作钮 |
| `ToneOutline` | 透明 / `Line` / `Ink` | `CardHover` / `Elevated` | `CardHover` + `LineFloat` | 透明 / `LineSoft` / `InkFaint` | 常规边框次按钮 |
| `TonePrimary` | `Ink` / 无 / `Shell` | `Ink 88%` / `Ink 78%` | 同常态 | `CardHover` / `InkFaint` | 主操作按钮（单区域至多 1 个） |
| `ToneAccent` | `Accent` / 无 / `ReadableInk` 优先采用 `OnAccent` | 向提高对比度的一端混合 10% / 20% | 同常态 | `CardHover` / `InkFaint` | 特定强调动作、插件主按钮 |
| `ToneDanger` | `Danger` / 无 / `ReadableInk` 按危险底色选黑或白 | 向提高对比度的一端混合 10% / 20% | 同常态 | `CardHover` / `InkFaint` | 不可逆危险确认主按钮 |
| `ToneDangerGhost` | 透明 / 无 / `Danger` | `Danger 10%→16%` / `16%→24%` | `HoverBg` | 透明 / `InkFaint` | 危险右键/下拉菜单项 |
| `ToneDangerOutline` | 透明 / `Danger 42%` / `Danger` | `Danger 8%→14%` / `14%→22%` | `HoverBg` | 透明 / `LineSoft` / `InkFaint` | 危险描边按钮（如重置/清空） |
| `ToneSubtle` | 透明 / 无 / `InkMuted` | `CardHover` / `Elevated` + `Ink` | `Elevated` + `Ink` | 透明 / `InkFaint` | 侧栏导航项、工具条轻切换钮 |
| `ToneActiveAccent` | 透明 / 无 / `Ink` | `CardHover` / `Elevated` | `AccentDim` + `Accent` | 透明 / `InkFaint` | 选中态高亮强调项 |
| `ToneBare` | 透明 / 无 / `Ink` | 无（纯透明零填充） | 无（纯透明） | 透明 / `InkFaint` | 缩略图灯箱触发器、通栏命令项、外层托管悬停底的行内点击热区 |

`ToneAccent` 和 `ToneDanger` 的启用态小字以 **4.5∶1** 为最低对比度。`filledBoxColors` 将带透明度的底色先合成到 `Shell`，在常态、悬停、按下时保持同一前景。强调按钮只采用不透明且达到阈值的皮肤前景，其余情况由 `theme.ReadableInk` 选择对比度更高的黑色或白色。

**关键工程不变量**：
1. **无障碍选中态避坑**：选中态统一映射到 `btn.Checked(spec.Selected)`，**严禁调用 MyGo `Element.Selected(...)`**（否则框架会强刷系统默认蓝色底色覆盖 Satin 灰阶五态）。
2. **四路防重影 `Tooltip` 契约**：`Tooltip != nil` 时按返回值显示（返回 `""` 即抑制，绝不回退 `Label`）；仅当 `Tooltip == nil && TooltipFallbackLabel == true`（纯图标钮场景）时才回退 `Label`；常规带文字按钮零重影提示。
3. **浮层锚点禁微缩**：凡作为浮层/下拉触发器的按钮（`HasExpanded: true` 或 `Expanded != nil`），自动关闭 `PressScale`，避免按下瞬间触发器微缩导致锚定菜单抖动。
4. **零信号联动与 `InteractiveState` 透传**：自动挂载 `btn.Group()`（驱动内部 `AnimatedIconGroup` 零信号弹簧）与 `ApplyFocusRing`，向 `Children(st InteractiveState)` 传入实时响应的 `Palette`、`Fg`、`IconColor`、`Hovered`、`Active`、`Selected`、`Disabled`。
5. **外部宿主节点原位复用（`HostElement`）**：传入 `HostElement func() ui.Element` 且返回非空节点时（如 `ui.ToastViewportBase` 注入的动作/关闭按钮），直接复用该宿主节点挂载焦点环、无障碍角色与响应式配色，无需退回裸写 `ui.ButtonBase`。

```go
// 标准组合范例：ClickableBox + AnimatedIconGroup + primitive.Text
primitive.ClickableBox(primitive.ClickableBoxSpec{
    Key:        "open-settings",
    Label:      func() string { return t("settings.open") },
    Tone:       primitive.ToneSubtle,
    Radius:     primitive.RadiusSM,
    Height:     theme.HeightMD,
    Padding:    s.Padding(0, theme.Space8),
    Gap:        theme.Space6,
    PressScale: motion.InteractiveButtonPressScale,
    OnClick:    onOpen,
    Children: func(st primitive.InteractiveState) {
        action.AnimatedIconGroup("open-settings-ico", icons.Settings, 14, s.Color{})
        primitive.Text(primitive.TextSpec{
            Value:      func() string { return t("settings.open") },
            Size:       primitive.SizeControl,
            Color:      st.Fg,
            SingleLine: true,
            Grow:       true,
        })
    },
})
```

### 4.2 表面、毛玻璃、文本与聚焦环原语（`Surface` / `BackdropBlur` / `Text` / `FocusRing`）
- **`primitive.Surface`**：整合 6 种 `SurfaceTone`（`Transparent`、`Card`、`Float`、`Elevated`、`Notice`、`Glass`）× 7 种 `BorderTone`（`None`、`Soft`、`Line`、`Float`、`Accent`、`Warning`、`Danger`）× 3 档 `SurfaceShadow`（`None`、`Popover`、`Dialog`），支持 `Row`/`Column` 主轴与可选 `Clip`（注意：外层含缩放动画的变换框严禁开启 `Clip`）。
- **`primitive.BackdropBlur`**：封装 4 档毛玻璃半径——`BlurNone (0px)`、`BlurSubtle (8px)`（内嵌工具条/提示条）、`BlurMedium (16px)`（下拉菜单/浮层）、`BlurStrong (24px)`（全屏模态/灯箱工具条）。GPU 可用时经 `theme.DrawFrostedSurfaceOpacity` 绘制实时光学模糊，软件/无头模式平滑回退实底 `Fallback`，零 CPU `ClipMask`。
- **`primitive.Text`**：整合 7 档 `TextSize`（`Micro 10.5` → `Title 14` + 默认 `Body 13.5`）、`FontSans`/`FontMono`、10 种 `TextTone`、`TabularNums`（`tnum` 计数零抖动）。开启 `SingleLine: true` 时自动叠加 `SingleLine + Ellipsis("…") + Shrink(1) + MinWidth(0) + Overflow(Clip)` 彻底防溢出；配置 `Glide func() bool` 时自动切换至安全截断单行流光渲染（内嵌 Kage 着色器 `safeGlideShader` + `FitSingleLineEllipsis` 二分宽度拟合 + `30fps / 1800ms` 周期 + 软件逐字着色降级 + `ReduceMotion` 静默停钟）。
- **`primitive.ApplyFocusRing`**：默认 `Offset = 1.5px`，颜色为 `Accent.Alpha(Lerp(0.45, 0.58, DarkMix))`，随主题切换热更新；输入框等自定义轮廓控件复用 `FocusVisibleAttr(r)`。

### 4.3 动作原子矩阵（`atoms/action`）
- **`action.Button`**：基于 `ClickableBox` 封装 **9 种 `ButtonTone`**（`Outline`、`Card`、`Soft`、`Secondary`、`Primary`、`Accent`、`Danger`、`DangerOutline`、`Ghost`）× **5 档 `ButtonSize`**：

| `ButtonSize` | 高度 | 水平内边距（常规 / Pill） | 字号 / 字重 | 圆角 | 图标尺寸 / 间距 |
| :--- | :---: | :---: | :---: | :---: | :---: |
| `SizeXS` | `22` | `8 / 10` | `11.5 / Regular` | `RadiusSM (8)` | `12 / 4` |
| `SizeSM` | `24` | `8 / 10` | `11.5 / Regular` | `RadiusSM (8)` | `12 / 4` |
| `SizeMD`（默认） | `28` | `10 (Card:12) / 12` | `12.5 / Regular (Card:Medium)` | `RadiusBtn (10)` | `13.5 / 6` |
| `SizeLG` | `30` | `12 / 14` | `13 / Medium` | `RadiusBtn (10)` | `14 / 5` |
| `SizeXL` | `34` | `16 / 16` | `14 / Medium` | `RadiusBtn (10)` | `14 / 6` |

- 同包还提供 `IconButton`（自动开启 `TooltipFallbackLabel: true`）、`Chip`、`CopyButton` / `CopyPillButton`（定时勾选反馈与重入防抖）以及全站下拉触发器共用的 `DropdownChevron`（`0° ↔ 180°` 对称平滑旋转箭头）。

---

## 五、双轨 SVG 矢量资产与部件级动态图标体系（`tokens/icons` & `AnimatedIcon`）

全系统**严禁使用 Emoji 充当界面图标**，所有矢量资产在编译期经 `ui.MustParseSVG` 解析校验，按用途严格分为双轨：

1. **轨道 A —— 单色语义线形库（`tokens/icons/icons.go`，218 枚）**：
   - 统一采用 `24×24` 视口、`stroke="currentColor"`、`stroke-width="1.85"`、圆角端点与连接（`stroke-linecap="round" stroke-linejoin="round"`），覆盖导航箭头、通用增删改查、文件/Git/终端、AI 对话、安全权限与系统设置 8 大分组，随宿主 `TextColor` 零开销实时变色。
2. **轨道 B —— 明暗双主题多色品牌与文件徽标（`brand_badges.go` 26 枚 + `file_look.go`）**：
   - 面向对话流工具聚合胶囊、网页来源域名与代码技术栈，`BrandBadge{ID, Name, Light, Dark}` 保留官方多色矢量填充（不叠加单色 `TextColor`），为 GitHub、Google、StackOverflow、Wikipedia、Python、Web、Search、Terminal、MCP、Todo、Skill 等提供浅/深独立高对比底盘；由 `ResolveColoredToolBadge(toolName, path, command, hintText)` 按工具名、扩展名、Shell 命令前缀（`git`/`go`/`psql`/`docker`/`pytest`/`cargo` 等）或 URL 域名智能匹配。
3. **零信号绑定的部件级弹簧微动效（`atoms/action/animated_icon*.go`，覆盖 120 枚图标）**：
   - 参考 Lucide Animated 物理拆解，将 **120 枚**高频图标（分布在 `animated_icon_layers_{core,ui,ext}.go`）按真实机械部件拆分为共享 `24×24` 坐标系的多层子 `*ui.SVG`（静息态与单层静态图标像素级完全重合）。
   - **`.Group()` + `s.GroupHover` 零信号联动**：`AnimatedIconGroup(key, icon, size, fg)` 依托 MyGo 1.0 原生 `s.GroupHover(s.Pose(pose))` + `ui.Animate` 响应最近祖先 `.Group()` 容器悬停，**零额外 `Signal`、零 `OnHover` 回调**，驱动各部件绕独立枢轴 `Origin` 执行三档克制弹簧（`260ms Bounce 0.22` / `310ms Bounce 0.28` / `320ms Bounce 0.14`）；未定义专属分层的图标自动走轻浮微缩兜底（`Y: -0.6, Scale: 1.06`）。
   - **尺寸自适应与无障碍静默**：`scaleIconMotionPose` 按 `size / 16`（钳制在 `[0.72, 1.25]`）等比缩放位移幅度，保证 `11px` 迷你按钮与 `24px` 大图标手感一致；开启 `ReduceMotion` 时响应式剥离 `hoverAttr` 退回静态绘制。

---

## 六、五级弹窗与浮层体系（`molecules/overlay`、`lightbox`、`tokens/theme`、`desktop/overlays`）

Plume 将所有脱离常规文档流的弹出界面严格划分为 **5 大类别**，彻底统一几何裁剪、动效曲线、模态锁与焦点/快捷键优先级：

| 弹窗类别 | 核心实现包与入口 | 空间锚定与裁剪层级 | 进退场动效规格 | 模态锁与关闭/快捷键纪律 |
| :--- | :--- | :--- | :--- | :--- |
| **1. 锚定浮层族**（上下拉/右键/指令面板） | `molecules/overlay`：`Popover`、`PopoverHost` → `Dropdown`、`ContextMenu`、`CommandMenu` | `ui.AttachTo` 锚定触发器或坐标点；`panel -> motionWrap -> card` 三层单链零 `ClipMask` | `MotionStandard` `150ms SatinOpen` (`0.97→1.0`) / `110ms EaseIn` (`1.0→0.985`)；高频补全 `MotionCrisp` `110ms/75ms`；严格 `dx=0, dy=0` | 非模态；`card.OnPressOutside` + `card.OverlayShortcut(Escape)`；`PointerHoverGate` 防首帧假悬停 |
| **2. 标准轻量模态窗** | `molecules/overlay`：`ModalDialog`、`ConfirmDialog` | 全屏暗幕居中；外层 `host` 无裁剪缩放 + 内层 `card` `RDialog(18)+Clip` | `OverlayDialog` `220ms` (`Scale 0.96→1.0`) / `150ms` (`1.0→0.975`) + `OverlayBackdrop` (`200ms/160ms`) | 挂载期 `.Modal()`；**仅用 `backdrop.OnPress` 点外关闭**（禁叠 `card.OnPressOutside` 防点击上层 Toast 误关） |
| **3. 常驻重型模态工作台**（设置 / `Cmd+K` / 皮肤工坊） | `molecules/overlay`：`BindDialogHost` → `DialogHost.Build` / `BindCard` | 业务宿主持有轨迹，打开和退场期保留子树；设置页独立透明预热，磨砂遮罩恒定模糊半径 `radius=4` | 遮罩仅插值整层 `Opacity`（防 Metal `int32(radius)` 截断跳档）；面板微缩淡变（稳态 `Effect(nil)`） | 宿主在退场 `leaving=true`（`t=0ms`）瞬间释放 `layerModal` 让底层立即可点，并区分键鼠归还焦点 |
| **4. 全屏共享元素灯箱** | `molecules/overlay/lightbox`：`Trigger`、`FlightController`、`View` | `ComputeSeenPart` 实时解算源缩略图在滚动视口中的可见裁切框 | 单层连续 `t∈[0,1]` 飞行：展开 `340ms SatinOpen` / 收起 `260ms SatinBack` / 缩放归位 `220ms SatinInOut` | 支持飞行中途反向打断、`1×` 单击原位回飞关闭、抵达帧同帧恢复源缩略图零白闪 |
| **5. 非阻塞通知与底部审批坞** | `atoms/feedback.ToastCard` + `desktop/overlays`（`overlays_toast.go` / 审批浮卡） | 顶部居中 `ui.ToastViewportBase`（按多窗口 `WindowID` 归属投递）与输入框上方停靠坞 | `ToastSpec` (`380ms EaseOvershoot` 入 / `200ms EaseIn` 出) + 同 ID 计数合并；审批/追问卡受控延迟卸载播完退场 | 非阻塞底层输入；`infra/redact` 自动脱敏凭据；**Toast 内严禁挂 `.Tooltip()`** 防消失后残留幽灵气泡 |

### 6.1 锚定菜单与按钮的同源组合机制
- **弹层壳全量复用 `overlay.Popover`**：表单 `Select`、`DateRangePicker`、对话输入框 `/`·`@`·`$` `CommandMenu`、全局 `ContextMenu` 与常规 `Dropdown`，底层全部委托给 `overlay.Popover`。
- **`panel -> motionWrap -> card` 三层单链原理**：
  1. `panel`（外层无裁剪）：承载 `ui.AttachTo` 位置锚定与入场动效（自动继承翻边原点 `AnchorOriginAligned(side, crossAlign)`）；
  2. `motionWrap`（中层无裁剪）：独占退场缩放，在挂载期锁定 `(enterSide, spec.Align)` 原点，彻底根治退场次帧 `AttachedPlacement` 重算导致的菜单跳动，并在 `leaveLayer` 期间保留子节点文字避免白壳；
  3. `card`（内层硬件裁剪）：独占 `RCard (14px)` 圆角、`1px` `LineFloat` 描边、`ShadowPopover` 与 `Overflow(Clip)`，零 CPU `ClipMask`。
- **菜单项与按钮同源**：菜单项（`MenuItem` / `MenuItemShell` / `Dropdown` 行）与 `action.Button` 共享 `primitive.ResolveBoxColors` 五态色阶、`ApplyFocusRing` 与同心内缩圆角 `PopoverRowRadius() = RCard - CardInset = 10px`，额外叠加 `PointerHoverGate`（打开首帧鼠标静止不抢键盘高亮，真实指针位移后才接管悬停）与右侧固定宽度勾选槽 `MenuCheckSlotWidth`。

### 6.2 全站三级 `Escape` 消费优先级链
全仓生产代码**严禁使用 `.OnShortcut(0, ui.KeyEscape, ...)`**（由门禁归零守护），统一按由内向外的三级模型消费，绝不误伤外层状态：
1. **第 1 级（聚焦输入控件 `OnKey`）**：清空行内编辑/搜索草稿、取消预编辑或失焦退出编辑态。
2. **第 2 级（顶层活动浮层 `card.OverlayShortcut(0, ui.KeyEscape, ...)`）**：按 Overlay 栈顶后进先出，先关模态窗内嵌的 `Select`/`Popover`，再关外层 `ModalDialog` 或 `Lightbox`。
3. **第 3 级（主工作区受控 `ui.Show` 门控的 `ui.Shortcut`）**：仅当无任何活动浮层遮挡时，路由给中止流式生成、收起右侧详情面板或退出多选态。

---

## 七、Satin 表单容器与三级分流输入控件体系

### 7.1 表单容器与离散/连续选择器（`molecules/form`）
- **零弹窗内联校验容器（`form.Field`）**：接收 `FieldSpec{Key, Label, Required, Hint, Error func() string, Gap}` 与 `control func()`。底部经响应式 `ui.Show(func() bool { return spec.Error() != "" }, ...)` 在 `s.Palette.Danger` 错误说明与 `cur.InkFaint` 常规 `Hint` 之间原地切换，恪守 Satin「报错贴字段下方内联展示、绝不弹窗打断心流」铁律。
- **液态双沿差速分段器（`form.Segmented` / `SegmentedOptions`）**：基于原生 `ui.SegmentedBase`（自带 `RoleRadioGroup`/`RoleRadio` 无障碍语义及方向键/`Home`/`End` 导航），图标自动走 `action.AnimatedIconGroup`。选中滑块在 `track.Draw` 中读取 `segs[cur].LayoutBounds()` 相对坐标，由 `motion.EdgeTrack` 驱动前导沿快探、尾随沿阻尼收拢并伴随轻微 `scaleY` 液态拉伸，浅/深主题经 `DarkMix` 自动切换微阴影与高光细边。
- **完整选择器族**：`Switch`（`260ms EaseOvershoot` 圆钮弹动）、`Slider`、`Select`（`ClickableBox(ToneCard)` + `DropdownChevron` + `overlay.Dropdown`）、`ColorField`（色块预览 + `#RRGGBB` 等宽十六进制校验输入）与 `DateRangePicker`（双步起止点选、区间悬停高亮与快捷预设日历 `date_range_calendar.go`）。

### 7.2 按编辑复杂度严格分流的三级文本输入体系

| 维度 | Tier 1：分子级标准单行输入 | Tier 2：引擎级富文本对话输入器 | Tier 3：应用套件级代码与 Diff 编辑器 |
| :--- | :--- | :--- | :--- |
| **所在包与入口** | `molecules/form`：`TextField`、`SearchBox`、`PopoverSearchBar`、`NumberField` | `engines/richinput`：`View`、`State` | `app/state/kit`：`EditorView`、`DiffView`（`overlay.go`）+ `scroll_lock.go` |
| **底层 MyGo 内核** | `ui.InputBase` | `richtext.Editor` + `richtext.Document` | `editor.View` (`*editor.State`) / `editor.DiffView` (`*editor.DiffState`) |
| **核心封装职责** | 共用 `buildInputFrameAttrs`（`s.FocusWithin` 驱动 `180ms EaseOut` 聚焦描边、`Invalid` 危险红边）、`ui.Show` 响应式清空钮、原生剪切板右键菜单；`NumberField` 经 `number_draft.go` 隔离编辑期合法草稿串（允许中途单独输入 `-` 或 `.`）与失焦/回车步进钳制落盘值 | Markdown 与内联 `@` 文件/图片胶囊（`chipLinkPrefix` 占位协议）双向无损编解码（`ParseMarkdownWithChips` / `SerializeMarkdown`）、URL/提及实时着色、`:followup` 幽灵续写提示层、活跃 Markdown 语法提示角标、`MinLines=2..MaxLines=8` 自适应高度 | 完整语法高亮编辑、行号槽标记、双栏/行内 Diff 审阅、行段选区评论挂载，以及多窗格（主窗 + 分屏 + 独立弹出窗）共享 `*editor.Buffer` 的并发挂载隔离 |
| **焦点、IME 与框架边界防护** | 清空后自动回调 `input.Focus()` 保持连续输入；支持 `OnSubmit` 与 `OnEscape` | ① `viewGen + imeGen` 双代际令牌确保折叠或关窗时安全卸除 IME 预编辑态；② 用 `ui.Watch(ed.Focused)` 监听焦点，严禁覆写单槽 `ed.OnFocus`；③ 自适应行高测量放 `DrawOver` + `c.Post` 推迟更新防布局抖动 | ① **语言切换隔离屏障**：`EditorView` 包裹 `ui.Untrack`、`DiffView` 包裹全仓唯一生产 `ui.Dynamic`（拦截 `d.eds[i].mount -> c.Locale()` 防置位整窗 `e.langInBody`）；② **`GuardNestedEditorScroll`**：在 Pass-1 预判位移增量拦截同波触界惯性滚轮，解决 Pass-2 `Placer` 滚透外层难题；③ **`AcquireEditorState` / `AcquireDiffState`**：单窗格零拷贝复用，多窗格并发自动克隆并在卸载时回写滚动偏移 |

---

## 八、双轨表格体系与零内滚条代码审阅卡片

### 8.1 双轨表格分子：按「交互设置」与「海量只读数据」正交拆分
- **轨道 A —— 声明式业务交互表格（`molecules/table`）**：
  - 面向设置页列表、模型/快捷键映射及环境变量编辑（`EnvironmentRow` / `EnvironmentSplitRow` / `SectionBlock` / `SettingRow`）。
  - 恪守 Satin 表格铁律：**0 竖向分割线**、表头柔和底色区分、行间 `1px` 细横线（`Dividers(s.Rule{Width: 1, Color: s.Palette.Border})`）、数值列自动开启 `s.FontFeatures("tnum")` 等宽数字右对齐。
  - **零重建行重排机制**：内部通过 `ui.NewMemoFunc(..., slices.Equal)` 构造稳定 `rowItems`，再配合 `ui.NewMemoFunc(..., maps.Equal)` 维护 `rowIndexMap` 喂给 `ui.For`；增删行或拖拽重排时已挂载行元素零销毁重建，点击回调经 `ui.Untrack(indexOf)` 恒定命中最新行下标。
  - **横向橡皮筋物理惯性**：传入 `Scroll: *ui.ScrollState` 时自动挂载 `layout.AttachNativeHorizontalPhysics`（仅真实触控板手势触发边界 `LivePose` 回弹，普通鼠标滚轮零回弹）与悬停显现的自绘 `HorizontalScrollThumb`。
- **轨道 B —— 百万格只读虚拟化数据网格（`molecules/docgrid`）**：
  - 面向右侧预览面板高速查看 `XLSX / XLSB / XLS / ODS` 电子表格与 `SQLite` 多表/视图。
  - 顶部工作表/数据表标签栏常驻不重建；切页时 `st.SetActiveTab(idx)` 归零双向滚动并经 `resolveColWidths` 命中列宽缓存（`ComputeColumnWidths`）；主视口纵横双向均按 `VisibleRange` 窗口切片虚拟化渲染，底部状态栏以 `tnum` 汇报总行数、行列截断提示与只读徽标，文案全量经 `docgrid.Labels` 注入。

### 8.2 代码、终端输出与流式 Diff 卡片（`molecules/codeview` & `diffstream`）
- `codeview`（`ExecCard`、`OutputCard`、`CodeBox`）与 `diffstream`（`Toolbar`、`FileItem`、`StatRow`、`ImageDiff`、行内评论编辑器）统一遵循**「对话流卡片零内部嵌套滚动条」**铁律：超长命令或输出先经 `ClipSpansForPreview` 按真实行数、视觉折行与字符预算安全截断为紧凑预览，底部提供 `BuildExpandToggleBar` 原地展开或收起，彻底杜绝滚屏时指针落入代码块被内层滚动条卡住。

---

## 九、流式 Markdown 引擎与双声明式原生 UI 协议

### 9.1 流式 Markdown 增量排版引擎（`engines/markdown` + 4 子包 + `app/chat/markdown`）
1. **单 `ViewElement` 跨阶段无缝保留**：消息从流式吐字到完成落盘始终复用同一保留节点；`Stream` / `StreamFrom` 内部维护 `initialShown` 前缀守卫，切段或续流时绝不清空已显示文本引起白闪。
2. **块级增量 Diff（`blockKey + r.ver`）**：`PrepareDocument` 将 Markdown 切分为带确定性身份的块级 `ViewChunk`；流式追加 Token 时，上方已闭合块保持原挂载零重排，仅增量刷新末尾活跃块（末尾未闭合围栏、粗体或公式由零依赖子包 `markdown/tail.CompleteStreamTail` 实时容错闭合）。
3. **纯离线原生公式、图表与语法引擎（零 WebView 开销）**：
   - `markdown/spans` 与 `markdown/syntax` 负责行内富文本跨度、GitHub Alert 语义图标、受控 HTML `<details>` 折叠块解析与文件路径行号提取（`SplitFilePathAndLine`）。
   - `markdown/diagram` 纯离线在内存中完成 **LaTeX 数学公式**（分式、根式、矩阵、大型运算符、上下标精确字形排版）与 **Mermaid 六类图表**（Flowchart、Sequence、Class、ER、Pie、Gantt）的解析、几何布局、LRU 缓存与矢量绘制，并随 `theme.Palette` 实时响应明暗配色。
4. **虚拟列表跨行缓存与跨块原生拖选**：同一会话窗格经 `ShareImageCache` 跨虚拟行共享缩放解码位图缓存（文档预览远程图默认关闭并带抗 SSRF 守卫），经 `ShareSelection` 支持跨段落、跨代码块连续涂抹选区与 `Cmd+Shift+C` 一键复制还原原始 Markdown。
5. **L3 宿主扩展钩子分流与多窗格选项隔离（`app/chat/markdown`）**：L2 引擎只暴露纯净 `Options` 钩子；L3 `chat_markdown_options.go` 按窗格或显式 `(cwd, sessionID, msgID)` 隔离装配回调（杜绝双分屏同帧串位），路由本地代码路径至 `FileLink`、图片至 `OpenImage`（飞入 `Lightbox`）、拦截末尾 ```` ```choices ```` 渲染交互决策卡，并将 ```` ```ui ```` 围栏委托给 `engines/nativeui`。

### 9.2 双声明式原生 UI 引擎（`engines/nativeui` & `engines/pluginsurface`）
- **模型对话内嵌界面引擎 `engines/nativeui`（```` ```ui ```` DSL）**：
  - **22 类白名单原生组件**：布局（`Card`、`Stack`、`Row`、`Grid`、`Tabs`、`Tab`、`Each`、`Divider`）、展示（`Text`、`Heading`、`Stat`、`Badge`、`Callout`、`Progress`、`Table`、`Chart`）、受控交互（`Input`、`Select`、`Choice`、`Toggle`、`Slider`、`Button`），底层全部复用 L2 `atoms/{action,display}` 与 `molecules/{form,table}`。
  - **零注入与 8 项硬门限**：`forbiddenProps` 硬拒 `innerHTML`、`onclick`、`script`、`href`、`src`、`style` 等一切脚本或外部资源注入属性；安全表达式求值器强制校验 `MaxSourceBytes (256KiB)`、`MaxTotalNodes (4000)`、`MaxNestDepth (32)`、`MaxEachItems (200)`、`MaxTableRows (500)`、`MaxTableCols (30)`、`MaxChartPoints (500)`、`MaxChartSeries (6)` 八大硬门限——任一越界一律整块安全退回源码并生成 `Diagnostic`；复制消息时经 `RenderMarkdownForCopy` 自动降级为可读 Markdown。
- **插件 v2 原生轻槽位引擎 `engines/pluginsurface`（消费 `pkg/uischema`）**：
  - 仅依赖纯标准库契约包 `pkg/uischema` 与 L2 `tokens/atoms/molecules`（与 `plugin/host` 和 `pkg/pluginsdk` 编译期彻底隔离）。
  - `State.SetSurfaces` 接收宿主 60Hz 合批器投递的不可变快照，按 `Priority + Owner + Document.ID` 稳定排序构建槽位索引（`environment_section`、`native_settings`、`page_sidebar`、输入框周边轻槽位等），独立托管插件表单草稿态（插件退出或换代自动回收，绝不污染 `preferences.json`），并提供 `EvalToolLine` 零 IPC 本地工具行摘要求值器。

---

## 十、Canvas 混合自绘、程序化运动学与纯 GPU 着色器管线

### 10.1 双向坐标映射的像素/矢量混合标注画布（`engines/annotate`）
- **一套画布适配双场景**：`BuildCanvasWithOptions` 通过 `ViewportMapping{ImgRect, Scale}` 提供 `ScreenToImage` / `ImageToScreen` 双向等比坐标转换——缺省按 `ComputeViewportMapping` 居中 `Contain` 适配看图标注弹窗；传入外部 `opts.Viewport` 与 `HideBackdrop: true` 时无缝复用为全屏截屏原地选区标注层。
- **8 工具实时批绘与马赛克分块缓存**：画笔（平滑贝塞尔拟合）、实心箭头、直线、矩形、真椭圆、自动重排步骤序号标（`ToolStep`）、多行文字（`ToolText`）与实时原图马赛克笔刷（`ToolMosaic`，基于 `mosaicCacheKey{block, gx, gy}` 缓存原图 `*image.NRGBA` 采样均值并绘制悬停落点圈），所有图元在 `canvas.Draw` 内经 `painter.Clip` 一次性矢量绘制。
- **按需挂载原生行内文字编辑器**：选中或新建 `ToolText` 图元时，`renderInlineTextEditor` 经 `ui.DynamicOn(selTextID.Get)` 按需挂载绝对定位的原生 `ui.TextAreaBase`，屏幕坐标、缩放字号 `fs`、内边距与自动折行高度随 `doc.Rev()`、`textDraftSig` 和 `canvasSize` 实时同步，支持系统 IME、`Cmd/Ctrl+Enter` 提交与点击空白归档；导出时由 `Composite` / `ExportPNG` 结合纯 Go CJK 文本光栅器按原图 `1:1` 真实像素无损合成。

### 10.2 程序化矢量运动学与情绪点阵（`atoms/mascot` & `engines/thinking`）
- **Arc 四大家族矢量 Mascot（`atoms/mascot`）**：完整实现 `VariantPebble`（软卵石 + 双层错位暗面 + 伴生双星）、`VariantGhost`（圆顶幽灵 + 三次 Hermite 3 波裙摆 + 灵体漩涡与悬浮钢笔）、`VariantCube`（真 3D 等距投影圆角凸包立方体 + Oklab 三面受光 + 2D 仿射贴脸）与 `VariantPixel`（严格 `24×24` 整数像素复古 CRT 机器人 + `40ms` 步进时钟）。
  - 支持 `idle / listening / thinking / writing / done / error / stopped` 7 连续表情态，任意切态经 `420ms` `BlendPose` 无缝融合；悬停时临界阻尼弹簧驱动眼球视线追随鼠标；画布 `< 56px`（`CompactThreshold`）切入大眼去地线紧凑构图；全程复用栈外 `reusablePath ui.Path` 零 GC 分配绘制，终态定格后严格停钟。
- **9 情绪 3D 点阵思考球（`engines/thinking`）**：提供 9 种 Mood 球面点阵几何投影与帧缓冲复用（`PaintFrameWithScratch`），零外部纹理资源依赖。

### 10.3 纯 GPU 片段着色器与离屏背景烘焙（`atoms/edgefade` & `engines/backdrop`）
- **纯 GPU 预乘 Alpha 边缘渐隐原语（`atoms/edgefade`）**：
  - 内嵌 Kage 片段着色器 `edgeFadeShader` 在 GPU 片段阶段直接对离屏预乘 RGBA 纹理乘以四边 Hermite `smoothstep`（`u*u*(3 - 2*u)`）衰减系数，并支持 `TopClear` 顶部吸顶区透明挖空；在 macOS `VibrancyHUD` 毛玻璃、自定义壁纸与任意明暗表面上均做到**零叠白、零色差、零输入拦截**。
  - `Spec.Quantized()` 按 `0.5 DIP` 粒度量化（`≤ 0.5` 归零）消除亚像素滚动重绘；列表到顶/底无需渐隐时 `Attach` 自动执行 `el.Effect(nil)` 卸除离屏层；无头/软件环境 `PaintEffect` 自动切入设备像素整数边界切分路径——中段安全区整块 `1:1` 零采样直贴，仅对渐隐边带按 `1px` 条带叠加 Alpha。
- **7 滤镜离屏烘焙与光学折射玻璃（`engines/backdrop` & `liquidglass`）**：
  - `backdrop.BakeEffect` 在后台纯 Go 离屏将静态背景图（上限 `1280px`）烘焙为 `Dither`（`4×4` Bayer 有序抖动融合 35% 原色）、`ASCII`（`6×8` 8 阶点阵字符密度图）、`Halftone`（`6×6` 印刷半调圆网点）或 `Haze`（双遍可分离盒式柔雾）并置入 LRU 缓存；`None / Scanlines / Grid` 通过 `PreservesAnimation` 保留 GIF 原始动效仅叠加上层纹理，并辅以 `DrawGrain` 无偏色微噪点消除色带。
  - `backdrop/liquidglass` 通过透镜折射、波前过渡与余弦色板辉光 Kage 着色器承载滑动确认与主题波前切换。

---

## 十一、横向基础设施：滚动物理、展示反馈、计划卡与注册制环境卡片

### 11.1 原生滚动物理与阅读锚点防漂移（`atoms/layout` & `layout/viewport`）
- **全站统一滚动入口**：生产代码严禁裸写 `ui.Scroll(...)`；竖向容器统一走 `layout.NativeScroll`，虚拟列表挂载 `AttachNativeListPhysics`，横向容器挂载 `AttachNativeHorizontalPhysics`（仅真实触控板手势触发边界橡皮筋回弹，普通/平滑鼠标滚轮严格零回弹），叠加悬浮渐隐 `OverlayScrollbar` / `VerticalScrollThumb`。
- **分栏调宽零漂移锁定器（`ResizeScrollAnchor`）**：拖拽 `EdgeResizer` 或缩放窗口导致长文本重折行时，配合 `ui.List.HoldRow` 在宽度变化（`> 0.5px`）期间锁定视口顶部可见行（或跨越 `56px` 阈值后的首个完整行）定距偏移，实现阅读位置 `0.0px` 窜动，用户真实滚屏后自动解锁。
- **纯几何可视窗口内核（`layout/viewport`）**：提供零 GUI 依赖的 `ClampScrollY`、`VisibleRange` 与 `ScrollOffsetForRow`。

### 11.2 信息展示与状态反馈原子（`atoms/display` & `atoms/feedback`）
- **16 色防撞脸角色头像与选择器（`display`）**：`AssignAvatars` / `DistinctAvatarVariant` 为多并发子智能体确定性分配不撞色的四家族造型与 16 色盘；`AvatarPile` 无外圈脏边叠堆头像簇；`MascotPicker` 提供 `56px` 7 态预览舞台 + 4 大家族卡片 + 16 色盘组合选择；同包还提供 `Collapse`（零 `ClipMask` 临界阻尼高度折叠）、`InlineChips`、`DiffStat` 与 `SegmentedBar`。
- **克制分级状态反馈（`feedback`）**：空列表走 `EmptyState`；会话停机恢复或轻量提醒走 `NoticeBar`；区块级告警走 `Banner`；跨窗口瞬时通知走 `ToastCard`；在线/运行指示走 `StatusDot`。

### 11.3 统一 Agent Plan 卡片与多智能体灵动岛（`molecules/agentplan` & `agentplan/status`）
- **单实例原地无缝变形与整卡弹簧收展计划卡（`agentplan.Card`）**：打通计划草案（`Draft`）与执行进度（`Running / Paused / Failed`）为同一常驻保留卡片实例。`morphAnim` 以 `220ms EasePlumeOut` 驱动 `Draft(0) ↔ Exec(1)` 原地 `0.0px` 变形；顶栏左侧热区与右侧独立旋转箭头（`180° ↔ 0°`）控制整卡主体临界阻尼弹簧折叠，与可选 `primitive.ClickableBox` 渲染的「详情」按钮独立热区互不抢点；展开态保持清爽单行步骤列表不叠二级抽屉；顶栏右侧模型名与 `tnum` 计数垂直滚词交叉淡变；Draft 态支持步骤拖拽排序、`Alt+↑↓`、原地编辑与 `+ Add step`；长列表执行 `idx >= 3` 时温和自动滚入活跃/失败步并保留上方 2 行上下文；全步完成后经临界阻尼弹簧平滑收拢为 `0.0px` 自动退场。
- **多智能体状态灵动岛（`agentplan/status.StatusIsland`）**：置于对话正文下方、操作栏上方，收起态展示运行中置顶 `Mascot` 簇、`3×2` 六点呼吸脉冲点阵与 `tnum` 计时；展开时锚定胶囊正上方弹出极简 `Popover` 列表，主对话文档流高度与上下文位移严格 `0.0px`。

### 11.4 L3 注册制会话环境卡片引擎（`desktop/overlays/environment`）
- **插件化分节注册契约（`SectionProvider`）**：会话右上角环境卡片采用注册制 `Registry` 编排（内置 `QuickPanels`、传统 5 节、`Scripts`、`Subagents`、`SideQuestions`、`Jobs`、`Wakeups`、`Skills`、`Compactions`），按 `PlaceHead → PlaceVCS → PlaceBackground → PlaceOutput → PlaceFoot` 五区与 `Order()` 稳定排序生成 `SectionSnapshot`。
- 注册表与提供器由 `desktop/overlays` 的 `Host` 持有。`state/environment` 保存共享卡片状态和脚本运行摘要，后台 `ExtensionHub` 只保留任务、调度等运行时服务。Jobs 提供器消费独立 `JobsContext`，按目标会话绑定详情、停止和端点打开动作。
- **收起态零主体挂载提醒与子浮层托管**：卡片收起时 `BuildToggle` / `CollectAttention` 仅遍历未隐藏分节提取轻量 `Attention` 短语点亮顶栏圆点，无需挂载完整子树；展开态复用 `molecules/table` 的 `EnvironmentRow` / `EnvironmentSplitRow`，脚本与插件扩展子菜单由 `BuildOverlays` 经 `ui.Show` + `RuntimeState.Version()` 按需挂载 `overlay.Popover` 并统一接入 `HasOpenSubMenu` 防误关门控。

---

## 十二、CI 机械治理体系建设全方案与存量收口路线

光靠文档约定无法阻止后续高频迭代中的架构腐化与样式回潮。Plume 采用「**文档定义事实源（本文档）→ 协作入口强引用（`AGENTS.md §3.1`）→ 本地/云端四级 CI 机械门禁（`scripts/ci/` + `.github/workflows/ci.yml`）→ 全仓零豁免严格拦截**」四步闭环，把 UI/UX 规范直接编码成不可绕过的自动化红线。

### 12.1 现役四级 CI 执行流水线全景

全仓 CI 遵循「**本地快反馈、合并全兜底、云端无缓存 + 真机竞态、多代理进程隔离（`mktemp -d`）零排队**」四级架构：

```mermaid
flowchart LR
    H["0. Pre-push 本地钩子<br/>make install-hooks<br/>(scripts/ci/install-hooks.sh)"]
    L1["1. L1 开发极速闭环 (5–15s)<br/>make check-fast<br/>全部静态门禁 + mygo vet/i18n<br/>+ 条件 Smoke + 改动包单测全并行"]
    L2["2. L2 跨大域/底座闭环 (10–30s)<br/>make check-fast + make test<br/>+ make race-changed (+ check-sdk)"]
    L3["3. L3 合并/PR 全量门禁 (25–40s)<br/>make check + make merge-parity<br/>阶段1: 静态门禁+自测+SDK 并行快失败<br/>阶段2: 双模块测试+shell分片+Win交叉编译"]
    GH["4. GitHub Actions 云端终审<br/>.github/workflows/ci.yml<br/>Job1 verify (ubuntu-latest, 无缓存全检)<br/>Job2 macos-race (macos-latest, make race)"]

    H --> L1 --> L2 --> L3 --> GH
```

- **现役云端工作流（`.github/workflows/ci.yml`）**：
  - **`verify`（`ubuntu-latest`）**：强制 `GOWORK=off`、`GOMAXPROCS=2`、`PLUME_CHECK_FULL=1`、`PLUME_NO_CACHE=1`，执行 `bash scripts/ci/check.sh`（阶段 1 全静态门禁 + AST 门禁 `--self-test` + `check-plugin-sdk.sh` 离线 SDK 反例校验；阶段 2 全量无头单测 + `shell` 多进程分片 `run_sharded_test.py` + `GOOS=windows GOARCH=amd64` 生产与测试目标一次性交叉编译）。
  - **`macos-race`（`macos-latest`）**：强制 `GOWORK=off`、`PLUME_NO_CACHE=1`，执行全仓 `make race`（覆盖 `pkg` 与全部 `internal/*` 含所有 `shell/*` 子包）。

### 12.2 现役静态门禁矩阵与规则覆盖映射

| 规范红线 | 现役门禁入口与内核实现 | 检查方式 | 当前状态 |
| :--- | :--- | :--- | :---: |
| L2 零 `*app`/`core`/`plugin/host` 依赖与四级单向递增 | `scripts/ci/check-imports.sh` → `lib/check_imports.py` | `go list -json` 依赖图白名单矩阵 | 零豁免已强制 |
| 目录扇出 `≤ 7`、单包手写生产文件 `≤ 12`、薄根入口 | `scripts/ci/check-package-layout.sh` → `lib/check_package_layout.py` | 文件系统拓扑扫描 | 零豁免已强制 |
| 手写生产文件 `≤ 650` 行（自动豁免 `Code generated`） | `scripts/ci/check-file-size.sh` → `lib/check_file_size.py` | 行数严格扫描 | 零豁免强制 |
| 5 条 AST 反压行与可读性规则（R1–R5） | `scripts/ci/check-code-readability.sh` → `lib/code_readability_ast.go.tmpl` | Go AST 分析 + `test_code_readability.py` 自测 | 零豁免强制 |
| 禁裸 `Transition` / 裸 `el.Cache()` / `p.Dark` 硬切 / 值传 `Palette` | `scripts/ci/check-theme-transitions.sh` → `lib/check_theme_transitions.py` | 源码词法/正则扫描 | 0 违规已强制 |
| MyGo 1.0 信号、Draw 禁 `Get`、零重建语言、Toast 禁 Tooltip、三级 Escape | `scripts/ci/check-mygo-pitfalls.sh` → `lib/check_mygo_pitfalls.py` + `go tool mygo vet .` | 源码规则 + 官方 `uivet` 静态分析 | 0 违规已强制 |
| 主线程 `state.App` 零互斥锁 / 并发态收敛 `state.Runtime` | `scripts/ci/check-app-concurrency.sh` → `lib/app_concurrency_ast.go.tmpl` | Go AST 分析 + `test_app_concurrency.py` 自测 | 已强制 |
| i18n 词条完整性与占位符一致 | `go tool mygo i18n check` | MyGo 官方 i18n 校验器 | 已强制 |
| UI 组合铁律（裸 `ButtonBase`/裸 `style.Hex`/裸 `Scroll`/`ClipMask`/Emoji/裸 `Dynamic`） | `scripts/ci/check-ui-composition.sh` → `lib/ui_composition_ast.go.tmpl`（见 §12.3） | Go AST 分析 + `test_ui_composition.py` 自测 | U1–U7 全仓零豁免 |
| `ALLOWED_MATRIX` 过期冗余边防回潮 | `scripts/ci/check-imports.sh` → `lib/check_imports.py`（见 §12.4） | 13 路三端并集反向差集校验（默认强制） | 已强制上线（三端并集 0 过期边） |

---

### 12.3 UI/UX 组合规范 CI 门禁详细设计（`check-ui-composition.sh`）

为将本文档的组件封装铁律升级为不可绕过的机械门禁，按 Plume 现役门禁统一范式建设独立脚本套件：

#### 文件布局（严格对齐 `scripts/ci/` 既有约定）
```text
scripts/ci/
├── check-ui-composition.sh              # Shell 入口（支持 --self-test / --report / --report --summary-only）
└── lib/
    ├── run_ast_checker.sh               # 共享 AST 构建与缓存入口（0700 私有缓存或 mktemp -d）
    ├── ui_composition_ast.go.tmpl       # 纯 Go AST 核心扫描内核（全仓零豁免严格检查）
    └── test_ui_composition.py           # 独立单责正反例自测套件（兼容 Python 3.9+）
```

#### 7 条核心检测规则（U1–U7）与精确白名单设计

| 编号 | 检测规则 | 扫描范围 | 精确白名单（唯一合法例外） | 当前状态 |
| :---: | :--- | :--- | :--- | :--- |
| **U1** | 严禁新增裸 `ui.ButtonBase(`（必须组合 `primitive.ClickableBox` 或 `action.Button`） | `internal/ui/**`、`internal/app/**` 生产 `.go` | `internal/ui/atoms/primitive/clickable_box.go`、`internal/ui/engines/markdown/image.go`（独立 `markdown.Theme` 零 `tokens/theme` 耦合） | 全仓 `0` 命中，零豁免硬拦截 |
| **U2** | 严禁裸调 `style.Hex(...)` / `s.Hex(...)`（同时拦截字面量与动态变量；静态色值归 `tokens/theme`，动态解析走 `theme.ParseHex` / `ParseHexOr`） | `internal/ui/**`、`internal/app/**` 生产 `.go` | `internal/ui/tokens/{theme,codetheme,icons}/**`、`internal/ui/atoms/mascot/**`、`internal/ui/engines/markdown/syntax/theme.go`（零本仓依赖离线语法色板） | 存量 `9` 文件已随 `#015 E1` 全量清零，现全仓 `0` 命中零豁免硬拦截 |
| **U3** | 严禁裸调 `ui.Scroll(`（必须使用 `atoms/layout.NativeScroll`） | `internal/ui/**`、`internal/app/**` 生产 `.go` | `internal/ui/atoms/layout/**` | 全仓 `0` 命中，零豁免硬拦截 |
| **U4** | 严禁 CPU 蒙版 `.Mask(` / `ClipPath(`（零 `ClipMask` 铁律） | `internal/ui/**`、`internal/app/**` 生产 `.go` | 无（全仓零豁免） | 存量 `ClipPath` 已随 `#015 E2` 改纯矢量半平面裁剪清零，现全仓 `0` 命中零豁免硬拦截 |
| **U5** | 严禁对 `ui.Element` 链调 `.Selected(1-arg)`（必须用 `.Checked(` 防覆盖 Satin 灰阶） | `internal/ui/**`、`internal/app/**` 生产 `.go` | 仅匹配 `ui.Element` 链与元素变量调用，自动排除 `spec.Selected()` 等 0 参回调与非元素 getter | 存量已随 `#015 D7` 迁入 `ClickableBox` 清零，现全仓 `0` 命中零豁免硬拦截 |
| **U6** | 严禁在 UI 图标/按钮字面量中嵌入 Emoji（Unicode `U+1F300..U+1FAFF` / `U+2600..U+27BF`） | `internal/ui/**` 生产 `.go`（排除注释） | `engines/markdown/syntax/**`、`engines/markdown/diagram/math_symbols.go`（LaTeX 数学花色符号） | 实测白名单外 `0` 命中，直接零豁免硬拦截 |
| **U7** | 严禁新增裸 `ui.Dynamic(`（必须用 `ui.DynamicOn` / `ui.Show` / `s.Dynamic`） | `internal/**` 生产 `.go` | `internal/app/state/kit/overlay.go`（全仓唯一 `DiffView` 语言隔离屏障） | 实测 `0` 命中，直接零豁免硬拦截 |

#### 零豁免严格模式

1. **默认严格零豁免**：移除旧基线更新/绕过选项与环境变量，默认检查即执行全仓零豁免 U1–U7 校验；白名单外任意违规均退出 `1`，非法选项退出 `2`，`--report` 保持只读退出 `0`。
2. **自测门禁（`--self-test`）**：`test_ui_composition.py` 构造临时 Go 源码夹具覆盖 U1–U7 全部正反例、旧选项/环境变量不可绕过及共享构建器安全缓存回退；修改脚本或 `run_ast_checker.sh` 时由 `check-fast.sh` 自动触发，并在 `check.sh` 阶段 1 每次必跑。

---

### 12.4 导入依赖矩阵紧致化增强（`check_imports.py` 防陈旧边回潮）

针对 `#014 G3` 发现的 `ALLOWED_MATRIX` 存在 43 个包 / 125 条过期未用允许边问题，建议在 `scripts/ci/check-imports.sh` + `lib/check_imports.py` 补齐**跨平台三端并集双向差集校验**：
1. **正向校验（现有）**：实际 `import` 集合 `actual` 中出现任何不在 `ALLOWED_MATRIX[pkg]` 内的边 → FAIL（防越层依赖）。
2. **反向校验（新增 · 三端并集防云端不一致）**：在 `check-imports.sh` 中并发采集 `GOOS=darwin`、`GOOS=linux`、`GOOS=windows` 三端 `go list -json ./...`（及根包 `-tags=e2e`）的项目内导入并集 `actual_union`，再计算 `stale = ALLOWED_MATRIX[pkg] - actual_union`；若存在 `stale` 边直接 FAIL 并输出可删除清单，既杜绝 macOS 本地通过而 GitHub Actions（`ubuntu-latest`）失败的平台差异，又确保一旦解耦成功，历史依赖边永久封死不可回流。

---

### 12.5 接入全仓 CI 流水线的标准挂接清单

新建或升级任意静态门禁脚本后，按以下 **4 个接点**一次性接入，确保本地、多代理并发、PR 与云端完全同构：

1. **接入 `scripts/ci/check-fast.sh`（L1 开发极速闭环）**：
   - 在变更文件检测 `case "$f"` 中新增该脚本、`lib/run_ast_checker.sh` 及其 `lib/` 文件的命中标记 `ui_comp_gate_touched=1`；
   - 在并发启动区追加 `launch_task "check-ui-composition" bash scripts/ci/check-ui-composition.sh`，命中改动时同步并行追加 `launch_task "check-ui-composition-selftest" bash scripts/ci/check-ui-composition.sh --self-test`；
   - 在输出汇总 `case "$name"` 中将 `check-ui-composition|check-ui-composition-selftest` 纳入日志透出。
2. **接入 `scripts/ci/check.sh`（L3 合并/云端全量门禁）**：
   - 在阶段 1（`launch_p1` 并发区）固定加入 `check-ui-composition` 与 `check-ui-composition-selftest`，阶段 1 任一门禁失败即快速中止、跳过阶段 2 耗时单测与交叉编译。
3. **接入 `Makefile` 与 Pre-push 钩子**：
   - 保持 `make check-fast` / `make check` / `make check-full` 透传上述脚本，无需开发者记忆额外命令；开发者执行一次 `make install-hooks` 后，本地 `git push` 自动受护。
4. **云端 `.github/workflows/ci.yml` 零额外配置自动生效**：
   - 因为 `verify` Job 直接调用 `bash scripts/ci/check.sh` 且开启 `PLUME_CHECK_FULL=1` 与 `PLUME_NO_CACHE=1`，凡挂入 `check.sh` 阶段 1 的门禁自动成为 GitHub PR 必过检查项。

---

### 12.6 视觉回归、真渲染与零干扰后台 E2E 验证层

静态 AST 门禁守住代码结构，视觉与交互手感则由三层自动化验证兜底：
1. **无头单测与逐像素断言（L1/L2）**：所有 L2 组件必须在 `CGO_ENABLED=0 GOWORK=off go test -trimpath=false` 下可独立无头运行；涉及圆角裁剪、阴影、`edgefade` 渐隐与暗黑插值的改动须附逐像素或离屏缓冲断言。
2. **常驻真渲染冒烟与 8 屏快照（`TestRegressionSmoke` & `make snapshots`）**：触及 `internal/app/*`、`internal/ui/*`、`assets` 或 `locales` 时，`check-fast.sh` 自动并发拉起 `TestRegressionSmoke`；需要肉眼对比全界面明暗视觉时执行 `make snapshots` 输出 8 屏拼图。
3. **零干扰后台 Metal E2E 交互验证（`scripts/e2e/bg_driver.py`）**：
   - 严禁使用 `CGEvent`、`osascript`、`cliclick` 或前台窗口截屏抢占用户鼠标与焦点；
   - 统一编译临时 `-tags=e2e` 二进制配合 `PLUME_MYGO_HOME`（隔离数据目录）、`PLUME_E2E_HIDDEN=1`（后台隐藏窗）与 `MYGO_AUTOMATION` Unix Socket，由 `bg_driver.py` 进程内驱动 `tree` / `act` / `input` / `wheel` / `idle` / `capture`（`w.CapturePage()` 抓真实 Metal 帧 PNG），实现 **0 抢鼠标、0 抢焦点、0 污染本机数据** 的端到端回归。

---

### 12.7 新增或修改 UI 组件的 8 条准入 Checklist
1. **放对层级**：纯常数/色板/静态 SVG 放 `tokens/*`；单一交互原语或单职责微件放 `atoms/*`；标准表单/表格/弹窗组合放 `molecules/*`；带复杂跨帧解析、自绘画布或外部 DSL 的子系统放 `engines/*`；接触 `*state.App` 或 `infra/locales` 的装配逻辑放 `internal/app/*`。
2. **严守容量与可读性红线**：目录扇出 `≤ 7`，单包手写生产文件 `≤ 12`，单文件 `≤ 650` 行，零 AST 压行违规。
3. **优先组合 `atoms/primitive`**：一切可点击块、菜单行、芯片、卡片行优先组合 `primitive.ClickableBox` + `primitive.Text` + `action.AnimatedIconGroup`，不重复手写 `ui.ButtonBase` 五态变色。
4. **主题零重建**：只读 `theme.Reader()` 与连续 `cur.DarkMix` Oklab 插值，使用 `theme.HoverOf` / `theme.MotionAttr`，零裸 `Transition`、零裸 `el.Cache()`、零 `p.Dark` 布尔硬切。
5. **多语言零重建**：`internal/ui/` 组件经 `Labels` 或 `func() string` 接收文案；应用层绝不在挂载构建体内直调 `c.Locale()`。
6. **浮层与快捷键合规**：锚点菜单一律走 `overlay.Popover` 三层零蒙版底座；模态窗点外关闭不叠写双重监听；`Escape` 严格接入三级消费链；Toast 内禁挂 `.Tooltip()`；全站禁 Emoji 当图标。
7. **滚动与动画节电**：滚动容器走 `layout.NativeScroll` 及对应物理辅助（嵌套编辑器挂 `kit.GuardNestedEditorScroll`）；对话卡片内禁嵌独立滚动条；连续动画响应 `ReduceMotion` 瞬切并在稳态 `0fps` 停钟。
8. **独立无头测试**：新增 L2 组件必须附带零外部状态依赖的无头单测（显式携带 `GOWORK=off` 与 `-trimpath=false`），涉及像素/遮罩/暗黑过渡的改动须补逐像素或真渲染回归断言。

### 12.8 历史收口记录（需求 `#014` / `#015`，共 73 项）

以下数据记录当时的验收结果。本轮组件迁移与回归见 [架构演进 TODO](ui-architecture-todo.md)。

1. **已上线 `check-ui-composition.sh` 双向棘轮门禁（Phase B / `#014 M1`）**：落地 U1–U7 Go AST 门禁（其中 U2 全量拦截字面量与动态变量裸调 `style.Hex(...)`）、`ui-composition-baseline.txt` 与 39 项 `--self-test`（兼容 macOS 默认 Python 3.9+），并接入 `check-fast.sh` / `check.sh` / `Makefile` / GitHub Actions 四级流水线。
2. **已上线三端并集导入矩阵反向紧致（Phase C / `#014 G3`）**：升级 `check-imports.sh` + `check_imports.py` 为 13 路三端并发并集默认强制校验，一次性清零 42 包 / 123 条历史冗余允许边，永久封死已解耦依赖。
3. **已完成全部 33 个 L2 裸 `ui.ButtonBase` 文件收口（Phase D / `#014 G1`）**：先在 `D0` 补齐 `ClickableBox` 的 `ToneBare` 与 `HostElement`，再分 D1–D7 全量迁移 33 个 L2 文件（`markdown/image.go` 收口无主题辅助列入白名单，`nativeui/render_layout.go` 清零全仓 U5 末项），实现 L2 `internal/ui/**` U1 与全仓 U5 双归零。
4. **已完成色值/遮罩/流光收口与全量终验（Phase E–F）**：9 文件 `#hex` 收归 `tokens/theme`（稳守 `12/12`、`markdown/syntax/theme.go` 零依赖入 U2 白名单）清零 U2，`settings_appearance_theme_cards.go` 改纯矢量半平面裁剪清零 U4，`primitive.Text.Glide` 彻底替代 `PlumeGlideText` 与 `Hooks.ActiveTitle`；基线收紧至 `169 / 276`（仅存 L3 `internal/app/` 存量 U1，L2 U1 及全仓 U2–U7 全部零豁免硬约束），全量 `make check`、`make race-changed`（36/36）、`TestPerf120FPSBudgetsGate`（4/4）、`make snapshots`（8 屏）与后台 Metal E2E 全部 PASS。
