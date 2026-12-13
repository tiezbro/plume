// settings_scripts.go 承载「设置 › 代码与版本控制 › 项目脚本」页及工作树初始化等待条的宿主接线。
package dialog

import (
	"strings"

	"github.com/egoist/mygo/ui"

	scriptssettings "plume/internal/app/settings/dialog/scripts"
	"plume/internal/app/state"
	statediag "plume/internal/app/state/diagnostics"
	"plume/internal/app/state/kit"
	corescripts "plume/internal/core/workspace/project/scripts"
)

func (a *view) ensureScriptsStore() *corescripts.Store {
	if a.rt == nil {
		if strings.TrimSpace(*a.dataDir) != "" {
			return corescripts.NewStore(*a.dataDir)
		}
		return nil
	}
	if a.rt.Ext.Scripts == nil && strings.TrimSpace(*a.dataDir) != "" {
		a.rt.Ext.Scripts = corescripts.NewStore(*a.dataDir)
	}
	return a.rt.Ext.Scripts
}

func (a *view) deactivateScriptsSettings() {
	a.agentRuntime.ScriptsSettings.ResetOverlays()
	scriptssettings.Notify(&a.agentRuntime.ScriptsSettings)
}

func (a *view) openScriptsSettings(projectID string) {
	if pid := strings.TrimSpace(projectID); pid != "" {
		a.agentRuntime.ScriptsSettings.SelectProject(pid)
	} else if pr := a.projectForSession(a.currentID()); pr != nil {
		a.agentRuntime.ScriptsSettings.SelectProject(pr.ID)
	} else {
		a.agentRuntime.ScriptsSettings.SelectGlobal()
	}
	scriptssettings.Notify(&a.agentRuntime.ScriptsSettings)
	a.openSettings(state.SecScripts)
}

func (a *view) openScriptEditor(projectID, scriptID string) {
	a.openScriptsSettings(projectID)
	sid := strings.TrimSpace(scriptID)
	if sid == "" {
		return
	}
	store := a.ensureScriptsStore()
	if store == nil {
		return
	}
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		if pr := a.projectForSession(a.currentID()); pr != nil {
			pid = pr.ID
		}
	}
	list, _ := store.EffectiveForProject(pid)
	for _, sc := range list {
		if sc.ID == sid {
			a.agentRuntime.ScriptsSettings.Editor.OpenEdit(sc)
			scriptssettings.Notify(&a.agentRuntime.ScriptsSettings)
			a.signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			return
		}
	}
}

func (a *view) scriptsSettingsHost() scriptssettings.Host {
	choices := make([]statediag.ProjectChoice, 0, len(a.projects()))
	for _, pr := range a.projects() {
		choices = append(choices, statediag.ProjectChoice{
			ID:       pr.ID,
			Name:     pr.Name,
			RootPath: pr.Path,
		})
	}
	return scriptssettings.Host{
		Store:    a.ensureScriptsStore(),
		Projects: choices,
		Reduced:  a.reduceMotion(),
		OnChanged: func() {
			a.signals.Notify(kit.DomainSettings)
		},
	}
}

func (a *view) buildScriptsSettingsPage() {
	scriptssettings.BuildPage(&a.agentRuntime.ScriptsSettings, a.scriptsSettingsHost())
}

func (a *view) buildScriptsSettingsOverlays() {
	active := ui.NewMemo(func() bool {
		_ = a.signals.Watch(kit.DomainSettings)
		_ = a.signals.Watch(kit.DomainOverlays)
		return a.settings.SettingsOpen && a.settings.SettingsSection == state.SecScripts
	})
	ui.DynamicOn(active.Get, func(on bool) {
		if !on {
			return
		}
		scriptssettings.BuildOverlays(&a.agentRuntime.ScriptsSettings, a.scriptsSettingsHost())
	})
}

func (a *view) buildSetupStatusBar() {
	c := ui.Current()
	type setupBarKey struct {
		active     bool
		sessionID  string
		scriptName string
		tabID      string
		startedAt  int64
		hasOpen    bool
	}
	ui.DynamicOn(func() setupBarKey {
		_ = a.signals.Watch(kit.DomainSettings)
		_ = a.signals.Watch(kit.DomainOverlays)
		_ = a.signals.Watch(kit.DomainComposer)
		bar := &a.agentRuntime.SetupBar
		if !bar.Active || (bar.SessionID != "" && bar.SessionID != a.currentID()) {
			return setupBarKey{}
		}
		return setupBarKey{
			active:     true,
			sessionID:  bar.SessionID,
			scriptName: bar.ScriptName,
			tabID:      bar.TabID,
			startedAt:  bar.StartedAt.UnixNano(),
			hasOpen:    bar.OnOpenTerminal != nil,
		}
	}, func(k setupBarKey) {
		if !k.active {
			return
		}
		bar := &a.agentRuntime.SetupBar
		scriptssettings.BuildSetupStatusBar(bar, scriptssettings.Icons{}, c.Now())
	})
}
