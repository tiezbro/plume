# UI 四级原子设计系统与组合规范

`internal/ui/` 是 Plume 桌面端与插件原生 UI 共享的唯一权威组件体系，采用 Satin 视觉哲学与四级原子设计（ADR-0005），由 `scripts/ci/check-ui-composition.sh`（U1–U7 零豁免强制检查）与 `scripts/ci/check-imports.sh` 机械守护。

## 开发准则

### 1. 四级原子层级与零业务依赖

- 通用 UI 组件与纯视觉引擎按原子级别归入 `internal/ui/{tokens,atoms,molecules,engines}/`：
  - `tokens/`（`theme`、`motion`、`icons`、`codetheme`）→ `atoms/`（`primitive`、`action`、`display`、`feedback`、`layout`、`edgefade`、`mascot`）→ `molecules/`（`form`、`overlay`、`table`、`codeview`、`diffstream`、`docgrid`、`agentplan`）→ `engines/`（`markdown`、`nativeui`、`pluginsurface`、`richinput`、`thinking`、`annotate`、`backdrop`）。
- 严禁逆向依赖；全系零 `*app`、零业务领域包、零 `plugin/host` 与 `pkg/pluginsdk` 依赖（仅 `tokens/codetheme` 允许 `infra/locales`，`engines/pluginsurface` 允许 `pkg/uischema`）。
- 严禁在业务包内重复手搓通用控件或硬编码 `#hex` 色值；新增通用 UI 组件必须零 Emoji 图标并附独立无头单测。

### 2. 底层原语组合优先

- **可点击交互控件**：一切新增可点击块、按钮、菜单项、芯片与交互行必须优先组合 `atoms/primitive.ClickableBox`（13 `BoxTone` × 8 `RadiusToken`）+ `primitive.Text`（单行截断/安全扫光）+ `atoms/action.AnimatedIconGroup`（或既有 `atoms/action.Button` / `IconButton` / `Chip`），严禁重复手写 `ui.ButtonBase` 五态变色。
- **容器与表面**：优先使用 `primitive.Surface` / `BackdropBlur`；边缘渐隐使用 `atoms/edgefade` 纯 GPU Kage `ColorEffect`（零 `ClipMask`）。
- **锚定浮层与菜单**：上下拉、右键菜单、命令补全及内嵌于模态窗的浮层一律复用 `molecules/overlay.Popover` 三层零 `ClipMask` 底座。
- **表单与滚动**：表单校验统一走 `molecules/form.Field` 内联展示；滚动容器统一走 `atoms/layout.NativeScroll` 及 `AttachNativeListPhysics` / `AttachNativeHorizontalPhysics`；**对话流卡片内严禁嵌套独立滚动条**。

### 3. Satin 去 AI 味视觉原则

- 颜色只表达语义状态；普通卡片无浮层阴影且悬停不上浮（阴影仅用于 Popover 与 Dialog）。
- 表格遵循 0 竖线 + 1px 行横线 + `tnum` 等宽数字。
- 字阶、间距、高度、圆角统一取自 `internal/ui/tokens/theme/tokens.go` 与 `Palette`；动效时长与缓动统一取自 `internal/ui/tokens/motion/`，稳态必须 `0fps` 停钟。

### 4. UI 组合门禁（U1–U7，`check-ui-composition.sh`）

全仓零豁免强制检查（任何白名单外违规即 FAIL）：

- **U1 禁止裸 `ui.ButtonBase(`**：范围 `internal/{ui,app}/**`（白名单仅 `atoms/primitive/clickable_box.go`、`engines/markdown/image.go`）。
- **U2 禁止硬编码 `style.Hex("...")`**：范围 `internal/{ui,app}/**`（白名单仅 `tokens/{theme,codetheme,icons}/**`、`atoms/mascot/**`、`engines/markdown/syntax/theme.go`）。
- **U3 禁止裸 `ui.Scroll(`**：范围 `internal/{ui,app}/**`（唯一白名单 `internal/ui/atoms/layout/**`）。
- **U4 禁止 `.Mask(` 与 `ClipPath(`**：范围 `internal/{ui,app}/**`（零白名单，严格零 `ClipMask`）。
- **U5 禁止对 `ui.Element` 链调用 `.Selected(1-arg)`**：范围 `internal/{ui,app}/**`（排除 0 参回调与非元素 getter）。
- **U6 禁止 `internal/ui/**` 字符串字面量嵌入 Emoji**：自动排除注释（白名单仅 `markdown/syntax/**`、`markdown/diagram/math_symbols.go`）。
- **U7 禁止裸 `ui.Dynamic(`**：范围 `internal/**`（唯一白名单 `internal/app/state/kit/overlay.go`；改用 `ui.DynamicOn`、`s.Dynamic` 或 `ui.Show`）。

## 检查点

- 新增按钮、菜单项、滚动区、浮层、表单均组合既有 L2 原语，未引入裸 `ButtonBase` / `Scroll` / `Mask` / `Dynamic` / `style.Hex`。
- 对话流卡片未嵌套独立滚动条；表格无竖线装饰；普通卡片无静止阴影或悬停上浮。
- 校验命令：`make check-ui-composition`；涉及视觉外观/浮层/暗黑渲染的改动补跑真渲染回归测试与按需 `make snapshots`。

## 事实来源

- `scripts/ci/check-ui-composition.sh`、`scripts/ci/lib/run_ast_checker.sh`
- `internal/ui/README.md`、`internal/ui/tokens/theme/tokens.go`
- `docs/features/ui-ux-design-system.md`
- 相关 rule：[`mygo-runtime.md`](./mygo-runtime.md)、[`architecture-layout.md`](./architecture-layout.md)、[`verification-e2e.md`](./verification-e2e.md)
