// Package ota 提供 Plume 跨平台在线自动更新与二进制差分增量更新（Online & Delta OTA）的 L0 基础设施。
//
// 本包仅依赖 Go 标准库、仓库既有压缩库（klauspost/compress/zstd）、零 GUI 系统代理包
// （github.com/egoist/mygo/netproxy）与 L0 原子持久化原语（internal/infra/storage/{atomicfile,jsonstore}），
// 严格保持零 GUI 依赖，覆盖以下核心能力：
//   - UpdateManifest 协议定义、SemVer 版本比较（防降级攻击）与 Ed25519 清单/产物双层验签；
//   - 跨平台确定性基线打包与哈希计算（统一 macOS .app、Windows 应用目录与 Linux 单二进制的基线指纹）；
//   - 纯 Go 二进制差分（BSDiff 字节减法流 + zstd 高压缩）生成与低内存流式合成校验；
//   - 基于 .part + .meta 的 HTTP Range / If-Range / ETag 断点续传与实时进度速率统计；
//   - 优先增量差分、失败零感无缝回退全量包续传的完整状态机编排；
//   - macOS / Windows / Linux 三端事务级原子安装替换、失败自愈回滚与热重启；
//   - 面向发版流水线的离线密钥生成、定型包归档、历史基线拉取与多版本滚动差分生成。
package ota
