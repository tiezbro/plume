// Package sshhost 提供 Plume 插件运行时专用的特权 SSH/SFTP/PTY/审批/监控宿主引擎（零 GUI、零 *state.App）。
//
// 本包负责加密主机库（兼容 <DataDir>/ssh-hosts.vault）、纯 Go 安全 Excel 模板导入导出、
// 严格 TOFU 连接池、原生终端直连 PTYConn、按插件租约隔离的强制命令审批与发前二次核验、
// 手势授权本地路径守卫、有界节流后台 SFTP 流式传输，以及可失焦暂停的主机指标轮询。
// 依赖严格限定为 Go 标准库、golang.org/x/crypto/ssh、pkg/pluginapi 与 internal/infra/{redact,storage/{atomicfile,vault}}。
package sshhost
