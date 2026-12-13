# 开发循环

计划、实现、交付自查按需读取对应章节，仅检查与本次改动相关的条目。纯解释、诊断或调研任务不因此进入实施阶段；局部小改不强制补齐全部计划栏目。常驻红线见 [`safety.md`](./safety.md)，注释与本地化见 [`comments.md`](./comments.md)，路由见 [`index.md`](./index.md)。

## 计划

动手前确认：

- 用户目标、验收方式与授权边界（排查/咨询只交结论；修复缺陷默认先复现定位）。
- 命中的 `domain/` 与 `tech/` rule（标 `⚠️` 的关键面必须动手前读完）。
- 相似包、L2 现有原语（`internal/ui/{tokens,atoms,molecules}`）、L0 存储原语（`atomicfile`/`jsonstore`/`sqlitedb`）与 `state` 现有契约，确认优先复用而非另起炉灶。
- 变更落点是否符合分层边界（不越级依赖、不跨 L3 大域横向 `import`、不把逻辑堆回 `internal/app/shell`）。

多步或跨模块改动时，在回复中给出简短计划并说清与本次改动相关的层面：

- 改动落点与包/文件结构（确认不突破单包 ≤ 12 文件、目录扇出 ≤ 7、单文件 ≤ 650 行）。
- 依赖与数据流（入口、数据源、跨层契约、受影响调用方与兼容性）。
- 状态与线程边界（主线程 `state.App`、并发 `state.Runtime`、后台协程取消与 `c.Post` 回主线程）。
- 验证档位（默认日常轻量闭环；是否需要回归测试与定向 `-race`；默认不跑全量 `make check` 与后台 E2E，留到推送前统一跑一次）。

## 实现

- 编写或修改代码前先读 [`comments.md`](./comments.md)，确保新包有纯净 `doc.go`、文件有顶部职责注释、导出符号有中文 GoDoc、L3 文案走 `internal/infra/locales`。
- 修改 `pkg/`、`internal/infra/`、`internal/ui/`、`internal/app/state/`、公共常量或默认偏好前，先全局搜索全部调用方。
- 严格先复用再封装再拆文件：文件接近 650 行时优先抽取重复逻辑到 `internal/ui/`、`internal/app/state/kit` 或包内 helper，再按清晰语义拆文件，绝不压行或使用 `*_part2.go` 命名。
- 缺陷修复遵循「先复现定位 → 补先红后绿回归测试 → 修根因 → 复测通过」；UI 视觉/浮层/暗黑缺陷补真渲染回归测试。
- 保持工作区干净：不顺手重构无关代码、不回滚用户已有未提交改动、不留调试残留与临时文件。

## 交付

1. **变更与规则回读**：
   - 运行 `git diff --stat` 确认改动严格落在本次需求范围内，无未追踪临时产物。
   - 用 `git diff --name-only` 对照 [`index.md`](./index.md) 的 `触发文件` 列，确认所有命中的 rule 已读取并满足检查点（已读且未变动的无需重复读）。
2. **按两档验证**（完整细则见 [`tech/verification-e2e.md`](./tech/verification-e2e.md)，严禁日常任务或并行子会话越级跑全量或默认 E2E）：
   - **纯文档 / 规范 / 文案微调**：核对内容、相对链接、敏感词脱敏与 `git diff --check`，不强跑程序测试或构建（改动 `docs/` 时核对只读归档边界与零敏感信息）。
   - **日常默认档（2–8s，开发 / 多会话 / Swarm 子任务统一用此档）**：`make check-fast`（全量静态/AST 规范红线 + 全仓 `mygo vet .` & `i18n` + 改动子包增量单测）；改并发/插件/状态时补 `make race-changed`（或 `bash scripts/ci/check-fast.sh --race`）。**禁止**在此阶段各自跑 `make check`、`make check-full`、`make race` 或默认后台 E2E。
   - **推送 / 合并主干前（集中执行 1 次）**：`make check` + `make merge-parity`；Swarm 多分支并行全部合入主干后也只统一执行这一次。
   - **后台 E2E（按需）**：仅用户明确要求，或改动触及无头单测无法覆盖的原生窗口/焦点/渲染交互时按需执行 `scripts/e2e/bg_driver.py`。
3. **如实汇报交付**：写清做了什么、改动文件、实际执行的验证命令与结果、跳过或未验证项及原因；如产生新的长期约束，写入最窄 rule 并同步 [`index.md`](./index.md)。若改动关联云舟任务且用户要求提交，按 `.agents/skills/plume-flows-ship` 同步完成提交登记、验收评论与关单闭环。
