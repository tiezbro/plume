# Plume 四级原生 UI 原子体系与设计规范（`internal/ui/`）

本目录参考 [Satin](https://github.com/kittors/Satin) 的产品级视觉哲学与 **Atomic Design 四级原子设计** 构建，作为 Plume 桌面端与声明式插件 UI 共享的**唯一权威原生组件体系**（ADR-0005）。

---

## 一、四级原子目录铁律（严格单向递增，CI 强制）

> **完整设计系统与七大子系统封装蓝图**：五层单向拓扑、原语底座、双轨 SVG 与部件微动效、五级弹窗、Satin 表单与三级输入控件、双轨表格、流式 Markdown 与双声明式 UI 协议、Canvas 与纯 GPU 着色器管线的完整架构规范详见 [docs/features/ui-ux-design-system.md](../../docs/features/ui-ux-design-system.md)。

`internal/ui/` 下严格划分为 **4 个递增层级**，共 **33** 个原子包（`243` 个手写生产文件、`149` 个单测文件；单包均 ≤ 12 生产文件、单文件均 ≤ 650 行）：

| 层级 | 包路径 | 定位与职责 | 核心导出组件 |
| :--- | :--- | :--- | :--- |
| **L2-0 Tokens** | `tokens/theme/` | 唯一色彩/圆角/字阶/间距/高度令牌源、Hex 色彩工具、零重建窗口主题绑定、Oklab 插值与模态渲染效果 | `Palette`、`Compute`、`Mix`、`ParseHex`/`ParseHexOr`、`Bind`、`Reader`、`Peek`、`With`、`ThemedBox`、`Color`/`ColorOf`、`Style`/`StyleOf`、`Reduced`/`ReducedOf`、`HoverOf`、`RepaintOn`、`DialogMotionTrack`、`DialogScaleFadeEffect`、`AnimateToOrJump`、`AnimatePoseOrInstant` |
| **L2-0 Tokens** | `tokens/motion/` | 标准动效时长、Satin 缓动与弹簧规格、浮层锚点微缩、双沿差速轨迹与共享元素飞行解算 | `EdgeTrack`、`ComputeSeenPart`、`InterpolateFlightPose`、`InteractiveTransition`、`OverlayMenu`、`OverlayDialog`、`FieldFocusSpec` 等 |
| **L2-0 Tokens** | `tokens/icons/` | 统一 24×24 Lucide 单色线形 SVG 图标库（218 枚，stroke-width 1.85）、双主题多色品牌徽标（26 枚）与文件视觉映射 | `ArrowLeft`、`Search`、`Settings`、`BrandBadge`、`ResolveColoredToolBadge`、`FileLookFor` 等 |
| **L2-0 Tokens** | `tokens/codetheme/` | 19 款浅/深代码高亮主题与 WCAG AA 行内代码对比度引擎 | `SyntaxColors`、`SingleModeTheme`、`ReadableInk`、`ResolveInlineColors` |
| **L2-1 Atoms** | `atoms/primitive/` | 全站可点击交互状态机与表面/毛玻璃/聚焦环/文本元原语底座 | `ClickableBox`（13 `BoxTone` × 8 `RadiusToken` + `HostElement`）、`Surface`、`BackdropBlur`、`ApplyFocusRing`、`Text`（含 `Glide` 安全流光） |
| **L2-1 Atoms** | `atoms/action/` | 扁平动作按钮、纯图标按钮、复制反馈按钮、下拉旋转箭头、单选芯片与 **Lucide Animated** 部件级弹簧微动效（120 枚图标） | `Button`（9 色调 × 5 尺寸）、`IconButton`、`CopyButton`/`CopyPillButton`、`DropdownChevron`、`AnimatedIcon`/`AnimatedIconGroup`、`Chip` |
| **L2-1 Atoms** | `atoms/display/` | 实面卡片、徽标、智能体头像与叠堆、形象选择器、代码改动统计、内联芯片、分段进度条与平滑折叠 | `Card`、`Badge`、`AgentAvatar`、`AvatarPile`、`MascotPicker`、`DiffStat`、`DividerRow`、`InlineChips`、`SegmentedBar`、`Collapse` |
| **L2-1 Atoms** | `atoms/feedback/` | 空状态占位、轻量恢复/状态提示条、状态圆点、语义横幅与标准化 Toast 卡片 | `EmptyState`、`NoticeBar`、`StatusDot`、`Banner`、`ToastCard` |
| **L2-1 Atoms** | `atoms/layout/` (+`viewport`) | 全站原生滚动物理引擎（2 包）、橡皮筋横滑惯性、独立 Overlay 滚动块、分栏调宽器与纯几何可视窗口计算 | `NativeScroll`、`AttachNativeListPhysics`、`AttachNativeHorizontalPhysics`、`EdgeResizer`、`SplitPaneToggle`、`OverlayScrollbar`、`viewport.VisibleRange` |
| **L2-1 Atoms** | `atoms/edgefade/` | 纯 GPU Kage `ColorEffect` 四边预乘 Alpha 边缘渐隐与吸顶透明挖空原语（零 `ClipMask`） | `Spec`、`New`、`Attach`、`AttachVerticalScroll` |
| **L2-1 Atoms** | `atoms/mascot/` | Arc 四大家族（Pebble / Ghost / Cube / Pixel）× 7 连续表情态纯 GPU 矢量骨骼角色引擎（终态 `0fps` 停钟） | `View`、`Variant`、`State`、`Options`、`ResolveColors`、`BlendPose` |
| **L2-2 Molecules** | `molecules/form/` | Satin 零弹窗内联校验字段容器、单行输入、搜索框、草稿隔离数字框、液态分段器、开关、滑杆、下拉、颜色与日期区间选择 | `Field`、`TextField`、`SearchBox`、`PopoverSearchBar`、`NumberField`、`Switch`、`Segmented`、`Slider`、`Select`、`ColorField`、`DateRangePicker` |
| **L2-2 Molecules** | `molecules/overlay/` (+`lightbox`) | 三层零蒙版锚点浮层套件、上下拉/右键/命令补全菜单、模态与确认框，以及单层共享元素飞入看图灯箱（2 包） | `Popover`、`PopoverHost`、`PointerHoverGate`、`Dropdown`、`MenuItem`、`ContextMenu`、`CommandMenu`、`BindDialogHost`、`ModalDialog`、`ConfirmDialog`、`lightbox.View` |
| **L2-2 Molecules** | `molecules/table/` | 设置分组块、设置行、环境卡片行、0 竖线 + `tnum` + `ui.For` 零重建重排数据表格与横向滚动滑块 | `SectionBlock`、`SettingRow`、`EnvironmentRow`、`EnvironmentSplitRow`、`Table`、`HorizontalScrollThumb` |
| **L2-2 Molecules** | `molecules/docgrid/` | 百万格双向虚拟化只读办公文档与数据库网格（Excel/ODS/SQLite 多表标签切换、列宽缓存与截断统计条） | `Build`、`NewState`、`State`、`TableData`、`ComputeColumnWidths` |
| **L2-2 Molecules** | `molecules/codeview/` | 零内部滚动条的命令行执行卡片、工具输出卡片与代码框（紧凑截断预览 + 一键原地展开） | `ExecCard`、`OutputCard`、`CodeBox`、`ClipSpansForPreview`、`BuildExpandToggleBar` |
| **L2-2 Molecules** | `molecules/diffstream/` | 统一 Diff 视图工具栏、单文件增删统计行、行段评论栏与图片对比组件 | `Toolbar`、`FileItem`、`StatRow`、`CommentsBar`、`CommentComposer`、`ImageDiff` |
| **L2-2 Molecules** | `molecules/agentplan/` (+`status`) | Arc 6 态统一计划卡片（Draft 拖拽编辑 / Running 多步轨迹）与主会话多智能体灵动岛状态胶囊（2 包） | `agentplan.Card`、`status.StatusIsland` |
| **L2-3 Engines** | `engines/annotate/` | 双向像素映射 8 工具标注画布引擎（实时马赛克分块缓存、按需挂载行内文字框、纯 Go CJK 导出与撤销栈） | `Document`、`CanvasState`、`BuildCanvasWithOptions`、`ViewportMapping`、`ExportPNG` |
| **L2-3 Engines** | `engines/backdrop/` (+`liquidglass`) | 首页背景图 7 滤镜纯 Go 离屏烘焙缓存、GIF 动效保留、无偏色微噪点与 Kage 光学折射流光玻璃引擎（2 包） | `Cache`、`BakeEffect`、`BuildBackdropOverlay`、`DrawGrain`、`liquidglass.BuildEffectHost` |
| **L2-3 Engines** | `engines/thinking/` | 9 种 Mood 3D 球面点阵思考球几何投影与帧缓冲复用绘制引擎 | `ResolvePreset`、`BuildFrameInto`、`PaintFrameWithScratch` |
| **L2-3 Engines** | `engines/pluginsurface/` | 编译期隔离的插件 v2 原生轻槽位 60Hz 快照渲染引擎、本地草稿隔离与零 IPC `ToolLineRule` 求值器 | `State`、`NewState`、`SetSurfaces`、`EvalToolLine` |
| **L2-3 Engines** | `engines/richinput/` | 实时 Markdown 富文本对话输入器、Markdown↔`@` 胶囊双向编解码、双代际 IME 守卫、`:followup` 幽灵续写与 `2..8` 行增高 | `State`、`View`、`ParseMarkdownWithChips`、`SerializeMarkdown`、`InlineChip` |
| **L2-3 Engines** | `engines/nativeui/` | ```` ```ui ```` 22 类白名单组件声明式原生界面 DSL 解析求值器、8 项硬门限守卫与复制转 Markdown | `Render`、`BlockState`、`RenderOptions`、`RenderMarkdownForCopy` |
| **L2-3 Engines** | `engines/markdown/` (+4 子包) | 单 `ViewElement` 跨流式零闪白增量排版引擎（主包 + `diagram`/`tail`/`syntax`/`spans` 共 5 包，含纯离线 LaTeX 公式与 Mermaid 六类图表） | `View`、`Stream`、`StreamFrom`、`Options`、`diagram.RenderMath`、`diagram.RenderMermaid` |

---

## 二、严格单向无环依赖（`scripts/ci/check-imports.sh` 强制校验）

```text
Tier 0 · tokens (4)    : motion (0) | icons (0) | theme (-> motion) | codetheme (-> theme, infra/locales)
                             ▲
Tier 1 · atoms (8)     : layout/viewport (0) | edgefade (0) | mascot (-> theme)
                         primitive (-> motion, theme) | layout (-> primitive, motion, theme)
                         feedback (-> primitive, theme) | display (-> edgefade, mascot, primitive, motion, theme)
                         action (-> primitive, icons, theme)
                             ▲
Tier 2 · molecules (9) : overlay/lightbox (-> primitive, motion, theme) | table (-> layout, primitive, icons, motion, theme)
                         codeview (-> action, primitive, icons, motion, theme)
                         overlay (-> action, layout, primitive, icons, motion, theme)
                         form (-> action, primitive, overlay, icons, motion, theme)
                         docgrid (-> feedback, layout, primitive, table, icons, theme)
                         diffstream (-> action, primitive, form, icons, theme)
                         agentplan (-> action, display, layout, primitive, icons, theme) | agentplan/status (+mascot, motion)
                             ▲
Tier 3 · engines (12)  : thinking (0) | backdrop (0) | backdrop/liquidglass (-> theme)
                         annotate (-> primitive, icons, theme) | richinput (-> theme)
                         markdown/{tail (0), syntax (0), spans (-> syntax), diagram (-> theme), . (-> layout, spans, syntax, tail)}
                         nativeui (-> action, display, primitive, form, table, icons, theme)
                         pluginsurface (-> action, display, edgefade, layout, primitive, form, icons, motion, theme, pkg/uischema)
```

**三条架构红线**：
1. 严格满足 `tokens < atoms < molecules < engines` 单向依赖，任何下层包严禁反向导入上层包（CI 机械校验）。
2. 全部 `internal/ui/**` 原子包 **零 `*app` 耦合、零业务领域包（`core/*`）依赖**，且**严禁引用 `internal/plugin/host` 或 `pkg/pluginsdk`**。
3. 全部 `internal/ui/**` 包均纳入全深度 `mygo vet`、Windows 交叉编译校验（`make check`）与 `-race` 竞态校验（`make race`）。

---

## 三、对标 Satin 的 7 条视觉与交互铁律

1. **令牌唯一源**：颜色取自 `theme.Palette`，字号/字重/间距/控件高度取自 `theme.Font*` / `theme.Weight*` / `theme.Space*` / `theme.Height*`，禁止业务层硬编码 `#hex` 与魔法尺寸。
2. **颜色只表达状态**：`p.Ok` / `p.Warning` / `p.Danger` / `p.Accent` 只用于明确状态和主焦点，不做大面积彩色装饰块或渐变堆砌。
3. **主题过渡零撕裂与零重建（CI 强制）**：除 `internal/ui/tokens/theme/` 外，严禁裸写 `.Transition(...)`、`.Cache()`、`el.AnimateColor(...)`、`p.Dark` 布尔硬切或 `theme.DynamicPalette`；统一经 `theme.Bind` / `theme.Reader()` / `theme.ColorOf` / `theme.StyleOf` / `s.Palette.*`、`theme.HoverAttr` / `theme.HoverOf` / `theme.LiveHover`、`theme.MotionAttr` / `theme.ApplyMotion`、`theme.AnimateColorTo` 与连续 `cur.DarkMix` 驱动。
4. **全站统一原生滚动**：除 `atoms/layout/native_scroll*.go` 底层实现外，生产代码严禁裸写 `ui.Scroll(...)`；竖向容器统一走 `layout.NativeScroll` / `anim.NativeScroll`，虚拟列表统一挂 `layout.AttachNativeListPhysics` / `anim.AttachNativeListPhysics`，横向容器统一挂 `layout.AttachNativeHorizontalPhysics` / `anim.AttachNativeHorizontalPhysics`（仅真实触控板手势触发边界回弹，鼠标滚轮含平滑滚轮一律零回弹），内嵌编辑器与多行输入由应用层 `kit.GuardNestedEditorScroll` 防止外层抢跑与滚透。
5. **扁平克制与层级分明**：卡片只靠明度微阶差 + 1px 细边界定（无浮层阴影、悬停不上浮）；阴影仅用于浮层（`theme.LivePopoverShadow` / `kit.ApplyPopoverShadow`）与模态弹窗（`theme.LiveDialogShadow` / `kit.ApplyDialogShadow`）。
6. **键盘与无障碍内建**：所有动画控件必须接受 `reduced bool` 并走 `theme.AnimateToOrJump` / `theme.AnimatePoseOrInstant`（严禁传零时长 `ui.Animation{}`）；所有纯图标按钮提供清晰 `Label`；表单与浮层支持 Escape 退出。
7. **新增组件准入清单**：放对四级目录、单文件 ≤ 650 行、单包 ≤ 12 文件、附独立无头单测，跑通 `make check && make race` 后合入。
