# Plume spec

`spec/` 是 Plume 面向 AI 编程助手与人类开发者的**渐进式长期工程规范入口**，用来回答：

- 这类改动在 Plume 里必须遵守哪些硬红线与架构契约。
- 动手前应该按需加载哪几篇最小规则集。
- 交付前应该按哪些检查点与 CI 门禁自查。

这里不记录一次性任务方案、长篇架构蓝图或缺陷流水账。长篇架构决策、能力蓝图与插件协议归档在 `docs/`（新缺陷与新需求统一在云舟建单），本地私有草稿放已忽略的 `/notes/`。

## 目录

- `safety.md`：代码开发、代码评审、排障前必读的全仓常驻红线。
- `comments.md`：编写或修改代码前、以及评审注释时必读的注释与本地化规范。
- `index.md`：按业务域、技术机制和触发文件选择 rule 的唯一路由表。
- `loop.md`：计划、实现与交付自查循环（按当前阶段按需读取）。
- `domain/`：插件生态、桌面工作区布局与更新等业务域不变量。
- `tech/`：分层布局、可读性、后端存储、并发所有权、UI 设计系统、MyGo 1.0 运行时、测试验证与文档治理等技术规则。

当前仓库不维护 `scenario/`；具体页面形态、浮层交互与布局防回退归入对应的 `domain/` 或 `tech/` rule。

## 怎么加载

1. 代码开发、代码评审、排障任务先读 `safety.md`；编写或修改代码前必须读取 `comments.md`（不以是否计划改动注释为条件），评审注释时也必须读取。
2. 根据任务动作、涉及的业务对象与改动路径，按 `index.md` 选择命中的 rule。
3. 做计划、实现或交付检查时，只读 `loop.md` 对应章节。
4. **只读命中的 rule；禁止整目录预读，不递归展开参考链接**（正文中的「相关 rule」仅在独立命中时才读取）。
5. 纯解释、文案或文档维护任务不自动遍历开发规则，只读取直接相关资料（修改 `docs/` 时读 `tech/docs-governance.md`）。

一次任务可以同时命中多篇 rule。例如：

- **修复聊天面板滚动与悬停高亮问题**：`safety.md` + `comments.md` + `tech/ui-design-system.md` + `tech/mygo-runtime.md` + `tech/app-concurrency.md`。
- **新增外部插件能力或改插件启动器/信任校验**：`safety.md` + `comments.md` + `domain/plugin-system.md` + `tech/architecture-layout.md` + `tech/backend-storage.md`。
- **修改本地持久化或 SQLite 会话投影**：`safety.md` + `comments.md` + `tech/backend-storage.md` + `tech/verification-e2e.md`。

## `spec/` 与 `docs/` 的分工

| 目录 | 定位 | 写法要求 |
| :--- | :--- | :--- |
| `spec/` | Agent 执行期按需加载的规则卡片 | 简明、可执行、可机械检查，聚焦红线、检查点与事实来源路径 |
| `docs/` | 长期文档归档（`adr/`、`features/`、`plugins/`；`issues/` 与 `requirements/` 为历史只读） | 完整背景、权衡过程、架构蓝图与协议详表 |

当 `spec/` 规则依赖长篇背景或协议详表时，在「事实来源」里给出对应 `docs/` 与源码路径，不在 `spec/` 中大段复写。

## 怎么维护

- 新增、删除或重命名 rule 时必须同步更新 `index.md`。
- 新 rule 只放 `domain/` 或 `tech/`；顶层只放全局入口文件，不放一次性任务记录。
- rule 只写长期有效、可复用、可检查的约定；规则由 CI 脚本机械保障时，务必标注对应校验命令。
- 严禁写入本机路径、凭据、内网地址或未脱敏私有数据。
