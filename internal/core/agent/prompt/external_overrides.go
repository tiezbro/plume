// external_overrides.go 实现面向外部执行引擎的自定义/覆写预设过滤与用户个性化提示词导出，
// 确保仅导出用户自建或覆写的预设、自定义指令与非默认语气，绝不把 Plume 内置默认系统预设重复灌给外部引擎。
package prompt

import "strings"

// ExternalUserPromptInput 汇聚面向外部执行引擎导出的用户自定义覆写项（不含 Plume 内置默认预设）。
type ExternalUserPromptInput struct {
	Persona            *Persona
	CustomInstructions string
	Tone               Tone
}

// CustomOrOverriddenForRequest 返回会话为外部引擎锁定的身份与准则。
func (s *PresetStore) CustomOrOverriddenForRequest(sessionID, parentID string, persist bool) (Persona, bool) {
	if s == nil {
		return Persona{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.resolveForRequestLocked(sessionID, parentID, persist).External
	return p, p.Identity != ""
}

// ExternalUserPromptForRequest 按会话冻结语义仅导出用户自建或覆写的预设、自定义指令与非默认语气；
// 若用户未做任何自定义覆写且保持默认语气，返回空字符串。
func (s *PresetStore) ExternalUserPromptForRequest(sessionID, parentID string, persist bool, customInstructions string, tone Tone) string {
	var personaPtr *Persona
	if p, ok := s.CustomOrOverriddenForRequest(sessionID, parentID, persist); ok {
		personaPtr = &p
	}
	return BuildExternalUserPrompt(ExternalUserPromptInput{
		Persona:            personaPtr,
		CustomInstructions: customInstructions,
		Tone:               tone,
	})
}

// ToneDirectiveForExternal 返回面向外部执行引擎的非默认语气指令；默认 friendly 或空值返回空字符串。
func ToneDirectiveForExternal(tone Tone) string {
	norm := Tone(strings.ToLower(strings.TrimSpace(string(tone))))
	if norm == "" || norm == ToneFriendly {
		return ""
	}
	if norm == ToneProfessional {
		return "Tone and Style: Maintain a neutral, professional, matter-of-fact tone. Explain specialized terms when the reader needs them."
	}
	return toneRules[norm]
}

// BuildExternalUserPrompt 将用户自定义/覆写预设、全局自定义指令与非默认语气拼装为紧凑的外部引擎系统提示词增量。
func BuildExternalUserPrompt(in ExternalUserPromptInput) string {
	var parts []string
	if in.Persona != nil {
		id := strings.TrimSpace(in.Persona.Identity)
		g := strings.TrimSpace(in.Persona.Guidelines)
		if id != "" || g != "" {
			var block strings.Builder
			block.WriteString("<user_persona>\n")
			if id != "" {
				block.WriteString(id)
			}
			if g != "" {
				if id != "" {
					block.WriteString("\n\n")
				}
				block.WriteString("Guidelines:\n")
				block.WriteString(g)
			}
			block.WriteString("\n</user_persona>")
			parts = append(parts, block.String())
		}
	}
	if custom := strings.TrimSpace(in.CustomInstructions); custom != "" {
		parts = append(parts, "<global_user_instructions>\nUser's personal instructions:\n"+custom+"\n</global_user_instructions>")
	}
	if directive := ToneDirectiveForExternal(in.Tone); directive != "" {
		parts = append(parts, directive)
	}
	return strings.Join(parts, "\n\n")
}
