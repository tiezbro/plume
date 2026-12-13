# 测试纪律、后台 E2E、两档验证与合并对齐

Plume 的全部校验脚本均采用进程隔离临时目录（`mktemp -d`）、默认复用 Go 构建与测试缓存，并在**本机默认启用多会话并发限流与跨会话排队槽**（`scripts/ci/lib/run_with_slot.py`：轻门禁 `check-fast` / `race-changed` 共享最多 2 槽，重门禁 `check` 独占全部槽位；支持 `PLUME_NO_LOCK=1` 绕过；CI 环境自动直通不排队），避免多个 AI 会话或终端同时触发编译测试拖垮本机。

## 开发准则

### 1. 两档验证（日常超轻规范闭环 + 推送前集中全量）

| 档位 | 适用场景 | 必跑命令 | 目标耗时 | 说明 |
| :--- | :--- | :--- | :--- | :--- |
| **日常默认档** | 所有常规功能、UI 微调、Bug 修复、多会话并行与 Swarm 子任务 | `make check-fast`（改并发/插件/状态补 `make race-changed` 或 `bash scripts/ci/check-fast.sh --race`） | **2–8s** | `gofmt` + 全部 9 项静态/AST 规范红线 + 全仓 1 次 `mygo vet .` & `i18n` + 改动子包增量单测（限流低载、复用缓存）；仅直接改动 `internal/app/shell` 或 `main.go` 时自动跑真渲染冒烟 |
| **推送前全量档** | 最终合并主干、推送代码（`git push`）或提 PR 前，集中跑 **1 次** | `make check` + `make merge-parity` | **25–50s** | 阶段 1 全静态门禁限流并发（本地仅改 `scripts/ci/` 时跑对应自测，CI 与 `make check-full` 全量必跑）+ 阶段 2 双模块全量无头单测、`shell` 多进程分片 + 阶段 2b Windows 交叉编译；全仓 `make race` 常规由 GitHub CI `macos-race` 兜底 |

- **严禁日常越级跑全量**：日常开发、单任务收尾、以及 Swarm / 多会话并行中的各个子 worker **禁止**各自执行 `make check`、`make check-full`、`make race` 或默认后台 E2E；多分支并行须等合入主干准备推送前再统一跑一次 `make check` + `make merge-parity`。
- 仅在需要与 CI 100% 等价的无缓存严检（含全部 5 项门禁 `--self-test` 与 `check-plugin-sdk`）时运行 `make check-full`（或 `PLUME_NO_CACHE=1 make race`）。
- 纯文档、规范或文案微调只核对内容、链接与 `git diff`，不强跑编译测试。

### 2. 测试纪律与先红后绿回归

- **显式参数**：所有手跑 `go test` 命令必须显式设置 `GOWORK=off` 并携带 `-trimpath=false`。
- **测试无 Magic Sleep**：等待异步状态必须使用通道信号或有界条件轮询（`waitUntil` / `applyUntil`），严禁用固定 `time.Sleep` 猜测完成时间；UI 测试用 `ui.NewTester` + `Advance` 推进虚拟时钟，并核查 `tt.Untracked()` 与 `tt.StaticEffects()` 为空。
- **缺陷修复必带先红后绿回归测试**：
  - 补充在旧代码上稳定失败、在新代码上稳定通过的最小回归测试。
  - 并发修复对**受影响子包**跑通 `GOWORK=off go test -trimpath=false -race -count=3 ./<pkg>`，不必动辄全仓 `make race`。
  - 涉及像素外观、重叠、浮层或暗黑渲染的 UI 缺陷，必须补充真渲染回归测试（如 `internal/app/shell/regression_ui_smoke_test.go`）。

### 3. 零干扰后台 E2E 交互验证（按需触发，默认不跑）

- **按需触发边界**：日常任务、常规修复以及多会话 / Swarm 并行子任务**默认不跑后台 E2E**；仅当用户明确要求，或改动触及无头单测无法覆盖的原生窗口、焦点、多窗联动或真 Metal 渲染交互时才按需执行（多分支场景统一在合入主干后只跑一次）。
- **严禁抢占用户桌面**：所有端到端交互测试与截图核验严禁使用 `CGEvent`、`osascript`、`cliclick`、前台窗口置顶或屏幕区域截屏。
- **原生后台自动化引擎**：统一经独立临时 `-tags=e2e` 二进制（绝不污染正式 `make build` 发布产物；在 git worktree 下自动复用主仓库 `build/` 中已有 `.dylib`，避免重复触发全量 `mygo build -debug`）配合 `scripts/e2e/bg_driver.py`、`PLUME_MYGO_HOME` 隔离目录、`PLUME_E2E_HIDDEN=1` 与 `MYGO_AUTOMATION` Unix Socket 进程内驱动 `tree`/`act`/`input`/`wheel`/`idle`/`capture`（`w.CapturePage()` 抓真实 Metal 帧 PNG），实现 **0 抢鼠标、0 抢焦点、0 污染用户数据**。

### 4. 协作合并对齐（Merge Parity Gate）

- 合入远端或队友新提交前，先读完 `git log <base>..<theirs>` 逐条理解功能变更、刻意删除与默认偏好调整。
- **严禁为了解决合并冲突而反改、削弱或删除队友已有的防回归测试断言**；若双方产品意图存在真实冲突，必须先请用户拍板再落地。
- 合并完成准备推送前按模块核对 `git diff <theirs> HEAD`，确认未回退既有修复与默认偏好，并集中跑一次 `make check && make merge-parity`（动并发补 `make race-changed`，必要时再跑 `make build` 真机冒烟）。

## 常用命令速查

```bash
# 日常默认档：全部静态/AST 规范红线 + 全仓 mygo vet + 改动子包增量单测（2-8s，低载排队保护）
make check-fast

# 按需：改动子包定向竞态检测（2-10s；支持传包参数）
make race-changed

# 按需：双模块无头单元测试（复用 Go 缓存且限流）
make test

# 按需：仅跑 internal/app/shell 全量测试（多进程分片限流并发）
make test-shell

# 按需：离线 Go module proxy 冷构建 + 12 项外部依赖反例门禁（限流并发）
make check-sdk

# 推送/合入前集中全量门禁 + 无头单测 + Windows 交叉编译 + 合并对齐体检（仅推前跑 1 次）
make check
make merge-parity

# CI 等价全量无缓存严检 / 全仓竞态 / 原生打包
make check-full
make race
make build

# 按需（默认不跑）：8 屏无头视觉快照拼图 / 零干扰后台 E2E 冒烟 / 安装轻量 pre-push 钩子
make snapshots
python3 scripts/e2e/bg_driver.py smoke --out /tmp/plume-e2e-smoke
make install-hooks
```

## 检查点

- 新增或修改测试无固定 `time.Sleep`，且运行结果如实汇报（失败带输出、跳过明说跳过）。
- 日常交付已通过 `make check-fast`（改并发补 `make race-changed`）；最终推送前 `make check` 全绿、`make merge-parity` 经复核无误、`git status` 无未追踪临时产物。

## 事实来源

- `Makefile`、`scripts/ci/check-fast.sh`、`scripts/ci/check.sh`、`scripts/ci/race-changed.sh`、`scripts/ci/lib/run_with_slot.py`
- `scripts/ci/check-merge-parity.sh`、`scripts/ci/lib/check_merge_parity.py`
- `scripts/e2e/bg_driver.py`、`internal/app/shell/regression_ui_smoke_test.go`
- 相关 rule：[`../loop.md`](../loop.md)、[`../safety.md`](../safety.md)、[`mygo-runtime.md`](./mygo-runtime.md)
