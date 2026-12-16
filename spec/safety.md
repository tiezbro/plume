# 项目开发红线

代码开发、代码评审、排障任务先读这一页，再按 [`index.md`](./index.md) 加载命中的 `domain/` 与 `tech/` 规则。编写或修改代码前必须读取 [`comments.md`](./comments.md)（不以是否计划改动注释为条件），评审注释时也必须读取。不涉及代码修改的解释、文案或文档维护只读直接相关资料。

1. **密钥与隐私零入库**：不读取、打印或记录 `.env`、私钥、API Key/Token、Cookie 或用户真实会话数据；严禁把本机路径（`/Users/...`、`C:\Users\...`）、内网 IP/域名或未脱敏个人样本写入代码、测试或 `docs/`。仓库内只允许出现 Ed25519 公钥与占位符（`example.com` / `${token}`）。
2. **工作区与 Git 边界**：不回滚或覆盖用户已有改动；未经用户明确要求，禁止执行 `git reset --hard`、`git checkout --`、强推、改写历史、`commit` 或 `push`。合并队友或远端提交前必须先理解其改动意图，严禁为解决冲突而削弱或删除既有防回归测试断言。
3. **双模块与构建契约**：所有 Go 命令显式设置 `GOWORK=off`，严禁提交 `go.work`；所有 `go test` 显式携带 `-trimpath=false`（保障 MyGo 1.0 调用点身份稳定）。独立契约子模块 `pkg/` 必须保持纯 Go 标准库、零第三方依赖、零 cgo、无 `replace`/`tool`。
4. **插件来源验真、单轨受控启动与能力边界**：外部插件统一经 `ProcessLauncher.Launch`（`internal/plugin/launcher`）启动，未注入可用启动器时默认拒绝（`DenyProcessLauncher`，零 PID 返回 `isolation_unavailable`）；仅执行宿主私有只读 staging 校验产物、强制净化 `DYLD_*`/`LD_*`/`NODE_OPTIONS`/`BASH_ENV`/`ENV`/`IFS` 等注入类环境变量并补齐回环 `NO_PROXY`，通过 Unix 单进程组（Linux 附 `Pdeathsig`）/ Windows `KILL_ON_JOB_CLOSE` Job Object 原子回收整棵子进程树。市场轨道（`<DataDir>/plugins`）强制 Ed25519 验签与不可复活吊销表，本地目录（`<DataDir>/local-plugins`）与 `PLUME_PLUGIN_PATHS` 无签名时经完整清单与 SHA-256 完整性核验默认信任，**坏签名在任何模式下绝不当作未签放行**。
5. **错误与并发底线**：文件读写、进程清理、桌面桥接与用户交互不得静默吞错（无故 `_ = fn(...)`）；后台协程必须绑定 `context.Context` 或显式停止通道，轮询使用 `time.Ticker` + `<-ctx.Done()`，避免裸 `time.Sleep`。
6. **零干扰后台 E2E（按需触发，默认不跑）**：日常任务与并行子会话默认不跑后台 E2E；仅按需或用户明确要求时执行，且严禁使用 `CGEvent`、`osascript`、`cliclick`、前台窗口置顶或屏幕区域截屏抢占用户鼠标与焦点，统一使用独立临时 `-tags=e2e` 二进制配合 `scripts/e2e/bg_driver.py` 与隔离 `PLUME_MYGO_HOME`。
7. **公共资产先查引用**：修改 `pkg/`、`internal/infra/`、`internal/ui/`、`internal/app/state/`、公共常量或默认偏好前，先搜索全部调用方并核对受影响边界；扩展时不悄悄破坏既有语义。
8. **双向棘轮只降不升**：CI 已清零基线（650 行文件规模、AST 反压行、后端单轨契约 B1–B7、U2–U7）严禁新增任何违规或回添豁免；尚存双向棘轮基线（如 `ui-composition-baseline.txt`）只降不升，清零或删文件须同步收紧基线。
9. **简单优先与零双轨**：不为未出现的需求新增抽象、配置、兜底或双轨兼容字段（如 `Foo/FooFunc`、`*_legacy*.go`）；能通过复用 L2 原语或现有路径解决时，不另造第二套实现。
10. **关键实现面动手前必读**：[`index.md`](./index.md) 标有 `⚠️` 的 rule 对应强 CI 门禁或高危架构边界，改动命中其 `files` 列时必须在修改代码前先读完对应规则。
