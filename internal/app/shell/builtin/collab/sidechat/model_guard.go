// model_guard.go 实现侧边聊天模型与外部引擎绑定的严格解析与缺失拦截，防止外部插件卸载后静默回退到其他收费模型。
package sidechat

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/core/session"
)

func sideChatModelHarnessID(m state.ComposerModel) string {
	if !m.EngineMeta().IsExternalEngine() {
		return ""
	}
	return cmp.Or(strings.TrimSpace(m.AgentID), strings.TrimSpace(m.PluginID), strings.TrimSpace(m.ProviderID))
}

func findSideChatModel(a *state.App, wantModel, wantHarness string) (state.ComposerModel, bool) {
	wantModel, wantHarness = strings.TrimSpace(wantModel), strings.TrimSpace(wantHarness)
	if a == nil || len(a.Models) == 0 {
		return state.ComposerModel{}, false
	}
	if wantHarness != "" {
		for _, m := range a.Models {
			if sideChatModelHarnessID(m) == wantHarness && (wantModel == "" || m.Id == wantModel || m.ModelID == wantModel) {
				return m, true
			}
		}
		if wantModel == "" {
			for _, m := range a.Models {
				if sideChatModelHarnessID(m) == wantHarness {
					return m, true
				}
			}
		}
		return state.ComposerModel{}, false
	}
	if wantModel == "" {
		return state.ComposerModel{}, false
	}
	if idx := a.ModelIndexByID(wantModel); idx >= 0 {
		return a.Models[idx], true
	}
	for _, m := range a.Models {
		if m.ModelID == wantModel {
			return m, true
		}
	}
	return state.ComposerModel{}, false
}

func (p *Plugin) resolveModelForNewSideChat(parent session.Summary) (modelID, harnessID string, err error) {
	prefModel := strings.TrimSpace(p.prefs.DefaultModelID)
	if prefModel != "" {
		if p.app != nil {
			m, ok := findSideChatModel(p.app, prefModel, "")
			if !ok {
				return "", "", fmt.Errorf("sidechat: default model/engine %q is unavailable; refusing silent fallback", prefModel)
			}
			return m.Id, sideChatModelHarnessID(m), nil
		}
		return prefModel, "", nil
	}
	wantModel, wantHarness := strings.TrimSpace(parent.Model), strings.TrimSpace(parent.HarnessID)
	if wantHarness != "" || wantModel != "" {
		if p.app != nil {
			m, ok := findSideChatModel(p.app, wantModel, wantHarness)
			if !ok {
				return "", "", fmt.Errorf("sidechat: bound engine/model (harness=%q model=%q) is unavailable; refusing silent fallback", wantHarness, wantModel)
			}
			return m.Id, cmp.Or(sideChatModelHarnessID(m), wantHarness), nil
		}
		return wantModel, wantHarness, nil
	}
	if p.app != nil {
		if m, ok := p.app.ActiveModel(); ok {
			return m.Id, sideChatModelHarnessID(m), nil
		}
	}
	return "", "", nil
}

func (p *Plugin) resolveModelForDispatch(chosenModel string, parent session.Summary) (modelID, harnessID string, err error) {
	chosenModel = strings.TrimSpace(chosenModel)
	if chosenModel != "" {
		if p.app != nil {
			m, ok := findSideChatModel(p.app, chosenModel, "")
			if !ok {
				return "", "", fmt.Errorf("sidechat: selected model/engine %q is unavailable; refusing silent fallback", chosenModel)
			}
			return m.Id, sideChatModelHarnessID(m), nil
		}
		return chosenModel, "", nil
	}
	return p.resolveModelForNewSideChat(parent)
}

func (p *Plugin) validateSessionModelForSend(sessionID string) error {
	if p == nil || p.app == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	sum, ok := p.lookupSessionUI(sessionID)
	if !ok {
		return nil
	}
	wantModel, wantHarness := strings.TrimSpace(sum.Model), strings.TrimSpace(sum.HarnessID)
	if wantHarness == "" && wantModel == "" {
		return nil
	}
	if _, found := findSideChatModel(p.app, wantModel, wantHarness); !found {
		return fmt.Errorf("sidechat: session bound engine/model (harness=%q model=%q) is unavailable; refusing silent fallback", wantHarness, wantModel)
	}
	return nil
}

func (p *Plugin) notifyErrorToast(msg string) {
	if p == nil || p.app == nil || strings.TrimSpace(msg) == "" {
		return
	}
	p.app.PushToast(ui.Toast{Title: msg, Type: "error"})
}
