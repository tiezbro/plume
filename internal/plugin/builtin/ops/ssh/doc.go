// Package ssh 实现 plume.ssh SSH/SFTP 运维台纯契约插件。
// 本包严格兼容 Go 1.22，零 plume/internal/ 与零第三方依赖，仅使用 Go 标准库与
// github.com/wJiaaa/plume/pkg/{pluginapi,pluginsdk,uischema}；所有主机凭据、TOFU 建连、
// 强制人工审批、指标监控与 SFTP 传输均经 CapSSH（ops.ssh）受控能力委托宿主特权引擎执行。
package ssh
