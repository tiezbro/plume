// streaming.go 提供流式对话文字入场偏好的读取、归一化与写回辅助方法。
package prefs

import "plume/internal/ui/engines/markdown/syntax"

// ResolvedStreamText 返回归一化后的流式对话配置；未曾配置时返回默认推荐配置。
func (p Preferences) ResolvedStreamText() syntax.StreamTextConfig {
	if p.StreamText == nil {
		return syntax.DefaultStreamTextConfig()
	}
	return p.StreamText.Normalized()
}

// SetStreamText 将归一化后的流式对话配置写入偏好结构体（保留所有合法 0 值）。
func (p *Preferences) SetStreamText(cfg syntax.StreamTextConfig) {
	if p == nil {
		return
	}
	norm := cfg.Normalized()
	p.StreamText = &norm
}
