// Package image 提供 plume.image AI 生图与画廊纯契约插件实现：
// 仅依赖 Go 1.22 标准库与 pkg/{pluginapi,pluginsdk,uischema}，零 internal 包与第三方依赖；
// 包含纯标准库图片魔数与尺寸解析（含 WebP VP8/VP8L/VP8X）、插件 KV 画廊谱系存储、
// 衍生家族图与排版算法、image_generate 工具及 media_gallery 原生视图 RPC 服务端（NewServer / ContractSpec）。
package image
