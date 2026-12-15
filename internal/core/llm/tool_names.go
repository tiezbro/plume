// tool_names.go 统一模型和 MCP 的工具名编码，在单次请求内保留规范名与 wire 名的双向映射。
package llm

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// MaxWireToolNameLen 是 OpenAI 与 Anthropic 工具名的共同 ASCII 字节上限。
const MaxWireToolNameLen = 64

func isWireToolNameChar(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-'
}

// IsValidWireToolName 判断工具名能否原样用于模型工具声明和历史调用。
func IsValidWireToolName(name string) bool {
	if len(name) == 0 || len(name) > MaxWireToolNameLen {
		return false
	}
	for _, r := range name {
		if !isWireToolNameChar(r) {
			return false
		}
	}
	return true
}

// ToolNameCodec 保存一次请求的只读工具名映射，供声明、历史回放和响应解码共用。
type ToolNameCodec struct {
	canonicalToWire map[string]string
	wireToCanonical map[string]string
}

// NewToolNameCodec 按工具声明、助手历史调用的顺序收集规范名，包含本轮已停用的历史工具。
func NewToolNameCodec(tools []ToolDefinition, history []Message) *ToolNameCodec {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	for _, message := range history {
		if message.Role != RoleAssistant {
			continue
		}
		for _, part := range message.Content {
			if part.Type == "tool_use" {
				names = append(names, part.Name)
			}
		}
	}
	return NewToolNameCodecFromNames(names)
}

// NewToolNameCodecFromNames 为每个非空规范名分配唯一的 wire 名。
func NewToolNameCodecFromNames(names []string) *ToolNameCodec {
	codec := &ToolNameCodec{
		canonicalToWire: make(map[string]string, len(names)),
		wireToCanonical: make(map[string]string, len(names)),
	}
	// 合法名称先占位，避免插件转码抢占已有名称、改变工具声明的缓存前缀。
	for _, name := range names {
		if IsValidWireToolName(name) {
			codec.canonicalToWire[name] = name
			codec.wireToCanonical[name] = name
		}
	}
	for _, name := range names {
		if name == "" || codec.canonicalToWire[name] != "" {
			continue
		}
		wire := hashedWireToolName(name, codec.wireToCanonical)
		codec.canonicalToWire[name] = wire
		codec.wireToCanonical[wire] = name
	}
	return codec
}

func hashedWireToolName(name string, used map[string]string) string {
	const hashBytes = 4
	const maxPrefix = MaxWireToolNameLen - 1 - 2*hashBytes
	var cleaned strings.Builder
	for _, r := range name {
		switch {
		case isWireToolNameChar(r):
			cleaned.WriteByte(byte(r))
		case r == '/':
			cleaned.WriteString("__")
		default:
			cleaned.WriteByte('_')
		}
		if cleaned.Len() >= maxPrefix {
			break
		}
	}
	prefix := cleaned.String()
	if prefix == "" {
		prefix = "tool"
	}
	prefix = prefix[:min(len(prefix), maxPrefix)]
	for attempt := 0; ; attempt++ {
		input := name
		if attempt > 0 {
			input += "\x00" + strconv.Itoa(attempt)
		}
		digest := sha256.Sum256([]byte(input))
		wire := prefix + "_" + hex.EncodeToString(digest[:hashBytes])
		if used[wire] == "" {
			return wire
		}
	}
}

// Encode 返回规范名对应的 wire 名，空名保留为空，nil 接收者或未登记名称按单名规则编码。
func (c *ToolNameCodec) Encode(canonical string) string {
	if c != nil {
		if wire, ok := c.canonicalToWire[canonical]; ok {
			return wire
		}
	}
	if canonical == "" || IsValidWireToolName(canonical) {
		return canonical
	}
	return hashedWireToolName(canonical, nil)
}

// Decode 还原请求内的规范名，nil 接收者或未知名称原样返回输入。
func (c *ToolNameCodec) Decode(wire string) string {
	if c != nil {
		if canonical, ok := c.wireToCanonical[wire]; ok {
			return canonical
		}
	}
	return wire
}
