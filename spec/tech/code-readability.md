# 文件规模、命名与可读性规范

本规范防止大泥球与「为卡行数恶意压行/机械碎拆」两种极端，由 `scripts/ci/check-file-size.sh` 与 `scripts/ci/check-code-readability.sh` 全仓零豁免强制检查。

## 开发准则

### 1. 文件行数硬上限（零豁免）

- 所有手写生产 `.go` 文件不得超过 **650 行**（含注释与空行）；仅按 Go 官方约定自动豁免包声明前带 `// Code generated .* DO NOT EDIT.` 标记的机器生成文件（如 `internal/infra/locales/catalog_gen.go`）。
- `check-file-size.sh` 必须完整扫描检查目录并找到至少一个手写生产 Go 文件。目录遍历失败、文件读取失败或扫描结果为空时退出 `1`。
- 测试文件建议控制在 **600 行以内**，按场景拆分独立测试文件。

### 2. 五条 AST 反压行红线（零豁免）

以下规则豁免注释/URL、`> 32` 字符字符串/SVG/提示词字面量、多返回值 `v, ok, err := fn()` 与自动生成文件。

- **R1 严禁超长压缩逻辑行**：剔除注释并将 `> 32` 字符字符串字面量折算为 16 字符后，有效逻辑宽度严禁 `≥ 180` 字符（推荐舒适行宽 `≤ 120–140` 字符）。
- **R2 严禁无关多变量并排挤单行赋值**：严禁将多个无关变量、信号或初始化挤入单条 `:=` / `=` 语句（`≥ 4` 独立项且有效宽 `≥ 90`，或 `3` 独立项且有效宽 `≥ 120`；成对坐标 `x, y := ...`、短归零与多返回值调用豁免）。
- **R3 严禁复杂结构体字面量或内联闭包强压单行**：严禁将含 `≥ 2` 条语句、或超长/同行堆叠的内联 `func(...) { ... }` 闭包强压成单行（短小 `func() string { return x }` 与单行 `theme.ColorOf` 取色回调豁免）。
- **R4 严禁单行显式分号拼多条语句与删逻辑空行**：严禁在同一代码块（函数体/分支/`case`）内用显式 `;` 单行硬拼多条独立语句，严禁为省行数删除逻辑分段空行（合法 `for`/`if`/`switch` 初始化分号豁免）。
- **R5 严禁无语义机械碎拆命名**：严禁产出 `*_part2.go`、`*_extra.go`、`*_more.go`、`*_[0-9]+.go` 等无业务语义的文件名（合法平台/架构/版本后缀如 `_darwin`/`_386`/`_v2`/`_120fps` 与语义交互名 `*_show_more.go` 豁免）。

### 3. 膨胀时的正确解法、函数高内聚与命名

- **先降重封装、再语义拆解**：当文件自然排版接近 650 行时，**第一优先级**是抽提跨模块或同包重复模式与通用 helper 到 L2 `internal/ui/`、`internal/app/state/kit` 或包内公共封装；**第二优先级**才是按清晰业务子职责语义化拆文件或拆包。
- **函数规模与落位**：业务逻辑/算法函数目标 **≤ 80 行**，UI 布局构建函数目标 **≤ 120 行**，嵌套深度不超过 4 层；新增共享状态归 `internal/app/state`，通用无状态展示辅助归 `internal/app/state/kit`，新交互域归 `internal/app/<domain>/<atom>`，严禁把业务逻辑堆回 `internal/app/shell`。
- **命名即位置**：各原子包统一按 `<领域前缀>_<子职责>.go` 命名（如 `panel_git_diff_item.go`、`settings_models_fetch.go`、`chat_tools_approval.go`、`tool_bash.go`）。
- **低认知负荷风格**：统一 `gofmt -s` 格式；避免 `≥ 2` 个位置布尔参数（改用具名 `Options`/`Spec`）。

## 检查点

- 改动后的生产 `.go` 文件均 ≤ 650 行，未通过压行、塞分号或删空行勉强压线。
- 新增文件名准确表达业务子职责，无 `*_part2` / `*_extra` / `*_more` 等机械后缀。
- 校验命令：`make check-size`、`make check-readability`、`gofmt -l . pkg`。

## 事实来源

- `scripts/ci/check-file-size.sh`、`scripts/ci/lib/check_file_size.py`
- `scripts/ci/check-code-readability.sh`、`scripts/ci/lib/run_ast_checker.sh`
- 相关 rule：[`architecture-layout.md`](./architecture-layout.md)、[`../comments.md`](../comments.md)
