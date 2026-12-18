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
	if a.app.RT == nil {
		if strings.TrimSpace(a.app.DataDir) != "" {
			return corescripts.NewStore(a.app.DataDir)
		}
		return nil
	}
	if a.app.RT.Ext.Scripts == nil && strings.TrimSpace(a.app.DataDir) != "" {
		a.app.RT.Ext.Scripts = corescripts.NewStore(a.app.DataDir)
	}
	return a.app.RT.Ext.Scripts
}

func (a *view) deactivateScriptsSettings() {
	a.app.AgentRuntime.ScriptsSettings.ResetOverlays()
	scriptssettings.Notify(&a.app.AgentRuntime.ScriptsSettings)
}

func (a *view) openScriptsSettings(projectID string) {
	if pid := strings.TrimSpace(projectID); pid != "" {
		a.app.AgentRuntime.ScriptsSettings.SelectProject(pid)
	} else if pr := a.app.ProjectForSession(a.app.CurrentID); pr != nil {
		a.app.AgentRuntime.ScriptsSettings.SelectProject(pr.ID)
	} else {
		a.app.AgentRuntime.ScriptsSettings.SelectGlobal()
	}
	scriptssettings.Notify(&a.app.AgentRuntime.ScriptsSettings)
	a.app.OpenSettings(state.SecScripts)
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
		if pr := a.app.ProjectForSession(a.app.CurrentID); pr != nil {
			pid = pr.ID
		}
	}
	list, _ := store.EffectiveForProject(pid)
	for _, sc := range list {
		if sc.ID == sid {
			a.app.AgentRuntime.ScriptsSettings.Editor.OpenEdit(sc)
			scriptssettings.Notify(&a.app.AgentRuntime.ScriptsSettings)
			a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
			return
		}
	}
}

func (a *view) scriptsSettingsHost() scriptssettings.Host {
	choices := make([]statediag.ProjectChoice, 0, len(a.app.Projects))
	for _, pr := range a.app.Projects {
		choices = append(choices, statediag.ProjectChoice{
			ID:       pr.ID,
			Name:     pr.Name,
			RootPath: pr.Path,
		})
	}
	return scriptssettings.Host{
		Store:    a.ensureScriptsStore(),
		Projects: choices,
		Reduced:  a.app.ReduceMotion(),
		OnChanged: func() {
			a.app.Signals.Notify(kit.DomainSettings)
		},
	}
}

func (a *view) buildScriptsSettingsPage() {
	scriptssettings.BuildPage(&a.app.AgentRuntime.ScriptsSettings, a.scriptsSettingsHost())
}

func (a *view) buildScriptsSettingsOverlays() {
	active := ui.NewMemo(func() bool {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return a.app.Settings.SettingsOpen && a.app.Settings.SettingsSection == state.SecScripts
	})
	ui.DynamicOn(active.Get, func(on bool) {
		if !on {
			return
		}
		scriptssettings.BuildOverlays(&a.app.AgentRuntime.ScriptsSettings, a.scriptsSettingsHost())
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
		_ = a.app.Signals.Watch(kit.DomainSettings)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		_ = a.app.Signals.Watch(kit.DomainComposer)
		bar := &a.app.AgentRuntime.SetupBar
		if !bar.Active || (bar.SessionID != "" && bar.SessionID != a.app.CurrentID) {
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
		bar := &a.app.AgentRuntime.SetupBar
		scriptssettings.BuildSetupStatusBar(bar, scriptssettings.Icons{}, c.Now())
	})
}
